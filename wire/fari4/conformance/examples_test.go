package conformance

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

type ex_exampleSpec struct {
	file          string
	pkg           string
	pure          bool
	wantGlyphs    uint64
	wantProofs    bool
	wantLibSubstr string
	checkNoOptLib bool
	libDriverTest string
	playCheck     func(t *testing.T, src []byte, prof spec.Profile)
}

var ex_glyphRe = regexp.MustCompile(`<(?:[0-5][0-9]|6[0-3])>`)

func ex_countGlyphMatches(src []byte) uint64 {
	return uint64(len(ex_glyphRe.FindAllIndex(src, -1)))
}

func ex_sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func ex_parseWAVPCMSize(t *testing.T, wav []byte) uint64 {
	t.Helper()
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("invalid RIFF/WAVE header (len=%d)", len(wav))
	}
	var gotFmt, gotData bool
	var dataSize uint64
	off := 12
	for off+8 <= len(wav) {
		id := string(wav[off : off+4])
		sz := int(binary.LittleEndian.Uint32(wav[off+4 : off+8]))
		off += 8
		if sz < 0 || off+sz > len(wav) {
			t.Fatalf("truncated WAV chunk %q (size=%d, remaining=%d)", id, sz, len(wav)-off)
		}
		switch id {
		case "fmt ":
			if sz < 16 {
				t.Fatalf("short WAV fmt chunk: %d", sz)
			}
			audioFmt := binary.LittleEndian.Uint16(wav[off : off+2])
			channels := binary.LittleEndian.Uint16(wav[off+2 : off+4])
			sampleRate := binary.LittleEndian.Uint32(wav[off+4 : off+8])
			bitsPerSample := binary.LittleEndian.Uint16(wav[off+14 : off+16])
			if audioFmt != 1 || channels != 2 || sampleRate != 32000 || bitsPerSample != 16 {
				t.Fatalf("unexpected WAV format: fmt=%d ch=%d rate=%d bits=%d (want PCM 2ch 32000Hz 16-bit)",
					audioFmt, channels, sampleRate, bitsPerSample)
			}
			gotFmt = true
		case "data":
			dataSize = uint64(sz)
			gotData = true
		}
		off += sz
		if sz%2 == 1 && off < len(wav) {
			off++
		}
	}
	if !gotFmt || !gotData {
		t.Fatalf("WAV missing required chunks (fmt=%v, data=%v)", gotFmt, gotData)
	}
	return dataSize
}

func ex_buildFaric(t *testing.T, wireDir string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "faric")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/faric")
	cmd.Dir = wireDir
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/faric failed: %v\n%s", err, out)
	}
	return bin
}

func ex_runFaricEnv(t *testing.T, faricBin string, extraEnv []string, args ...string) string {
	t.Helper()
	cmd := exec.Command(faricBin, args...)
	cmd.Env = append(append(os.Environ(), "GOPROXY=off"), extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("faric %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func ex_checkGoLibraryCompiles(t *testing.T, pkg string, genSrc []byte, driver string) {
	t.Helper()
	dir := t.TempDir()
	goMod := "module example.com/" + pkg + "\n\ngo 1.22\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pkg+".go"), genSrc, 0o644); err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	if driver != "" {
		if err := os.WriteFile(filepath.Join(dir, pkg+"_test.go"), []byte(driver), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd = exec.Command("go", "test", "-v", ".")
	} else {
		cmd = exec.Command("go", "build", ".")
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated Go library %q failed to compile/test: %v\n%s\n--- generated ---\n%s", pkg, err, out, genSrc)
	}
}

func ex_traceGlyphs(ev interp.TraceEvent) []uint16 {
	if len(ev.Glyphs) > 0 {
		return ev.Glyphs
	}
	if ev.Payload != nil {
		return ev.Payload.Glyphs
	}
	return nil
}

func ex_assertNormalSim(t *testing.T, label string, res *interp.Result, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: Play failed: %v", label, err)
	}
	if res == nil {
		t.Fatalf("%s: Play returned nil result", label)
	}
	if res.Provenance != interp.ProvenanceSimulated {
		t.Fatalf("%s: provenance = %q, want %q", label, res.Provenance, interp.ProvenanceSimulated)
	}
	if res.Exit.Tag != spec.ExitNormal {
		t.Fatalf("%s: exit = %v (code=%q), want ExitNormal", label, res.Exit, res.FailCode)
	}
	if len(res.Audit.LiveLinear) != 0 {
		t.Fatalf("%s: leaked linear origins: %v", label, res.Audit.LiveLinear)
	}
}

func ex_examples() []ex_exampleSpec {
	return []ex_exampleSpec{
		{
			file:          "guide.fari",
			pkg:           "exguide",
			pure:          true,
			wantGlyphs:    0,
			wantLibSubstr: "[50]Advice",
			checkNoOptLib: true,
			libDriverTest: `package exguide

import "testing"

func TestGuide(t *testing.T) {
	w, err := NewWork(RoleImplement, TierTrivial, false)
	if err != nil {
		t.Fatalf("NewWork: %v", err)
	}
	adv, err := Assignment(w)
	if err != nil {
		t.Fatalf("Assignment: %v", err)
	}
	if adv.Tag() != AdviceTagRecommend {
		t.Fatalf("tag = %v, want Recommend", adv.Tag())
	}
	if sc, ok := adv.RecommendScore(); !ok || sc != 25 {
		t.Fatalf("score = (%d, %v), want (25, true)", sc, ok)
	}
	if br, ok := adv.RecommendBrief(); !ok || br.String() != "Keep the edit local." {
		t.Fatalf("brief = (%q, %v), want Keep the edit local.", br.String(), ok)
	}
	if _, err := Assignment(Work{}); err == nil {
		t.Fatalf("expected error on zero-value Work{}")
	}
}
`,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				cases := []struct {
					role      string
					roleTag   uint32
					tier      string
					tierTag   uint32
					readOnly  bool
					wantScore uint64
					wantBrief string
				}{
					{"Design", 1, "Standard", 2, false, 90, "Define the constraint and its test."},
					{"Implement", 0, "Trivial", 1, false, 25, "Keep the edit local."},
					{"Implement", 0, "Critical", 4, true, 50, "Inspect and report."},
					{"Implement", 0, "Standard", 2, false, 50, "Protect the invariant."},
					{"Plan", 2, "Unspecified", 0, false, 50, "Test the riskiest assumption."},
					{"Research", 3, "Complex", 3, true, 50, "Compare the evidence."},
					{"Review", 4, "Standard", 2, true, 50, "Find a counterexample."},
				}
				for _, tc := range cases {
					w := interp.RecordVal(map[string]interp.Value{
						"role":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Role"}, tc.role, tc.roleTag),
						"tier":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Tier"}, tc.tier, tc.tierTag),
						"read_only": interp.BoolVal(tc.readOnly),
					})
					res, err := fari4.PlayWithArgs(src, "assignment", []interp.Value{w}, prof)
					ex_assertNormalSim(t, "guide/"+tc.role+"/"+tc.tier, res, err)
					if res.Value.Kind != interp.ValCtor || res.Value.Variant != "Recommend" || len(res.Value.Elems) != 2 {
						t.Fatalf("unexpected result: %+v", res.Value)
					}
					if res.Value.Elems[0].Uint != tc.wantScore || res.Value.Elems[1].Str != tc.wantBrief {
						t.Fatalf("got (%d, %q), want (%d, %q)",
							res.Value.Elems[0].Uint, res.Value.Elems[1].Str, tc.wantScore, tc.wantBrief)
					}
				}
			},
		},
		{
			file:       "clarify_trace.fari",
			pkg:        "exclarify",
			pure:       false,
			wantGlyphs: 3,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				res, err := fari4.Play(src, "", prof)
				ex_assertNormalSim(t, "clarify_trace", res, err)
				wantKinds := []string{"part", "end", "which", "clarify", "echo"}
				if len(res.Trace) != len(wantKinds) {
					t.Fatalf("trace len = %d, want %d: %+v", len(res.Trace), len(wantKinds), res.Trace)
				}
				for i, wk := range wantKinds {
					if res.Trace[i].Kind != "frame" || res.Trace[i].FrameKind != wk {
						t.Fatalf("trace[%d] = (Kind=%q, FrameKind=%q), want (\"frame\", %q)", i, res.Trace[i].Kind, res.Trace[i].FrameKind, wk)
					}
					if !res.Trace[i].Simulated || res.Trace[i].Provenance != interp.ProvenanceSimulated {
						t.Fatalf("trace[%d] missing simulated provenance: %+v", i, res.Trace[i])
					}
				}
				wantAssembled := []uint16{0, 16, 63}
				if got := ex_traceGlyphs(res.Trace[0]); !slices.Equal(got, []uint16{0, 16}) {
					t.Fatalf("part glyphs = %v, want [0 16]", got)
				}
				if got := ex_traceGlyphs(res.Trace[1]); !slices.Equal(got, []uint16{63}) {
					t.Fatalf("end glyphs = %v, want [63]", got)
				}
				if got := ex_traceGlyphs(res.Trace[3]); !slices.Equal(got, wantAssembled) {
					t.Fatalf("clarify glyphs = %v, want %v", got, wantAssembled)
				}
				if got := ex_traceGlyphs(res.Trace[4]); !slices.Equal(got, wantAssembled) {
					t.Fatalf("echo glyphs = %v, want %v", got, wantAssembled)
				}
			},
		},
		{
			file:       "attention.fari",
			pkg:        "exattention",
			pure:       true,
			wantGlyphs: 0,
			libDriverTest: `package exattention

import "testing"

func TestAttention(t *testing.T) {
	sAns, err := NewSummary(AttentionKindQuestionAnswered, "Should we proceed?")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Actionable(sAns); err != nil || got {
		t.Fatalf("QuestionAnswered = (%v, %v), want (false, nil)", got, err)
	}
	sPerm, err := NewSummary(AttentionKindPendingPermission, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Actionable(sPerm); err != nil || !got {
		t.Fatalf("PendingPermission = (%v, %v), want (true, nil)", got, err)
	}
	sOtherQ, err := NewSummary(AttentionKindOther, "Ready?")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Actionable(sOtherQ); err != nil || !got {
		t.Fatalf("Other(?) = (%v, %v), want (true, nil)", got, err)
	}
	sOtherNoQ, err := NewSummary(AttentionKindOther, "Done.")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Actionable(sOtherNoQ); err != nil || got {
		t.Fatalf("Other(.) = (%v, %v), want (false, nil)", got, err)
	}
	if _, err := Actionable(Summary{}); err == nil {
		t.Fatalf("expected error on zero-value Summary{}")
	}
	if _, err := NewTaskId([]byte("short")); err == nil {
		t.Fatalf("expected error on 5-byte TaskId")
	}
	tid, err := NewTaskId([]byte("0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewTaskId: %v", err)
	}
	task, err := NewTask(tid, sOtherQ)
	if err != nil {
		t.Fatalf("NewTask: %v", err)
	}
	rows := VisibleRows{task}
	if len(rows) != 1 || rows[0].Summary().Kind() != AttentionKindOther {
		t.Fatalf("unexpected VisibleRows: %+v", rows)
	}
}
`,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				cases := []struct {
					kind string
					tag  uint32
					body string
					want bool
				}{
					{"QuestionAnswered", 0, "Should we proceed?", false},
					{"PendingPermission", 1, "", true},
					{"Other", 2, "Ready?", true},
					{"Other", 2, "Done.", false},
				}
				for _, tc := range cases {
					s := interp.RecordVal(map[string]interp.Value{
						"kind": interp.CtorVal(spec.NominalID{Module: "main", Name: "AttentionKind"}, tc.kind, tc.tag),
						"body": interp.StringVal(tc.body),
					})
					res, err := fari4.PlayWithArgs(src, "actionable", []interp.Value{s}, prof)
					ex_assertNormalSim(t, "attention/"+tc.kind, res, err)
					if res.Value.Kind != interp.ValBool || res.Value.Bool != tc.want {
						t.Fatalf("actionable(%s, %q) = %+v, want %v", tc.kind, tc.body, res.Value, tc.want)
					}
				}
			},
		},
		{
			file:       "motif.fari",
			pkg:        "exmotif",
			pure:       false,
			wantGlyphs: 5,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				res, err := fari4.Play(src, "", prof)
				ex_assertNormalSim(t, "motif", res, err)
				wantKinds := []string{"say", "echo"}
				if len(res.Trace) != len(wantKinds) {
					t.Fatalf("trace len = %d, want %d: %+v", len(res.Trace), len(wantKinds), res.Trace)
				}
				for i, wk := range wantKinds {
					if res.Trace[i].Kind != "frame" || res.Trace[i].FrameKind != wk {
						t.Fatalf("trace[%d] = (Kind=%q, FrameKind=%q), want (\"frame\", %q)", i, res.Trace[i].Kind, res.Trace[i].FrameKind, wk)
					}
					if !res.Trace[i].Simulated || res.Trace[i].Provenance != interp.ProvenanceSimulated {
						t.Fatalf("trace[%d] missing simulated provenance: %+v", i, res.Trace[i])
					}
				}
				wantMotif := []uint16{0, 16, 31, 47, 63}
				if g0, g1 := ex_traceGlyphs(res.Trace[0]), ex_traceGlyphs(res.Trace[1]); !slices.Equal(g0, wantMotif) || !slices.Equal(g1, wantMotif) {
					t.Fatalf("motif glyphs = (%v, %v), want %v", g0, g1, wantMotif)
				}
			},
		},
		{
			file:       "requests.fari",
			pkg:        "exrequests",
			pure:       true,
			wantGlyphs: 0,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				idA := interp.BytesVal([]byte("0123456789abcdef"))
				idB := interp.BytesVal([]byte("fedcba9876543210"))
				ready := interp.CtorVal(spec.NominalID{Module: "main", Name: "Status"}, "Ready", 0)
				blocked := interp.CtorVal(spec.NominalID{Module: "main", Name: "Status"}, "Blocked", 1, interp.StringVal("waiting"))
				task := interp.RecordVal(map[string]interp.Value{"id": idA, "status": ready})
				blockedTask := interp.RecordVal(map[string]interp.Value{"id": idA, "status": blocked})

				resHelp, err := fari4.PlayWithArgs(src, "needs_help", []interp.Value{blockedTask}, prof)
				ex_assertNormalSim(t, "requests/needs_help", resHelp, err)
				if resHelp.Value.Kind != interp.ValBool || !resHelp.Value.Bool {
					t.Fatalf("needs_help(blocked) = %+v, want true", resHelp.Value)
				}

				resID, err := fari4.PlayWithArgs(src, "identity_of", []interp.Value{task}, prof)
				ex_assertNormalSim(t, "requests/identity_of", resID, err)
				if !bytes.Equal(resID.Value.Bytes, idA.Bytes) {
					t.Fatalf("identity_of = %+v, want %q", resID.Value, idA.Bytes)
				}

				reqStatus := interp.CtorVal(spec.NominalID{Module: "main", Name: "Request"}, "StatusOf", 0, idA)
				resStatus, err := fari4.PlayWithArgs(src, "answer", []interp.Value{reqStatus, task}, prof)
				ex_assertNormalSim(t, "requests/answer/StatusOf", resStatus, err)
				if resStatus.Value.Kind != interp.ValCtor || resStatus.Value.Variant != "Some" ||
					len(resStatus.Value.Elems) != 1 || resStatus.Value.Elems[0].Variant != "Ready" {
					t.Fatalf("answer(StatusOf) = %+v, want Some(Ready)", resStatus.Value)
				}

				reqReady := interp.CtorVal(spec.NominalID{Module: "main", Name: "Request"}, "IsReady", 1, idA)
				resReady, err := fari4.PlayWithArgs(src, "answer", []interp.Value{reqReady, task}, prof)
				ex_assertNormalSim(t, "requests/answer/IsReady", resReady, err)
				if resReady.Value.Kind != interp.ValCtor || resReady.Value.Variant != "Some" ||
					len(resReady.Value.Elems) != 1 || !resReady.Value.Elems[0].Bool {
					t.Fatalf("answer(IsReady) = %+v, want Some(true)", resReady.Value)
				}

				reqMiss := interp.CtorVal(spec.NominalID{Module: "main", Name: "Request"}, "IsReady", 1, idB)
				resMiss, err := fari4.PlayWithArgs(src, "answer", []interp.Value{reqMiss, task}, prof)
				ex_assertNormalSim(t, "requests/answer/miss", resMiss, err)
				if resMiss.Value.Kind != interp.ValCtor || resMiss.Value.Variant != "None" {
					t.Fatalf("answer(miss) = %+v, want None", resMiss.Value)
				}
			},
		},
		{
			file:       "ruling.fari",
			pkg:        "exruling",
			pure:       true,
			wantGlyphs: 0,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				cases := []struct {
					action       string
					tag          uint32
					approved     bool
					deferred     bool
					wantVerdict  string
					wantRecourse int
				}{
					{"Read", 0, false, false, "Grant", 0},
					{"Write", 1, true, false, "Grant", 0},
					{"Write", 1, false, true, "Defer", 1},
					{"Write", 1, false, false, "Deny", 1},
					{"Delete", 2, false, false, "Escalate", 2},
				}
				for _, tc := range cases {
					args := []interp.Value{
						interp.CtorVal(spec.NominalID{Module: "main", Name: "Action"}, tc.action, tc.tag),
						interp.BoolVal(tc.approved),
						interp.BoolVal(tc.deferred),
					}
					res, err := fari4.PlayWithArgs(src, "evaluate", args, prof)
					ex_assertNormalSim(t, "ruling/"+tc.action, res, err)
					if res.Value.Kind != interp.ValRecord {
						t.Fatalf("evaluate(%s) kind = %s, want Record (%+v)", tc.action, res.Value.Kind, res.Value)
					}
					v := res.Value.Fields["verdict"]
					if v.Kind != interp.ValCtor || v.Variant != tc.wantVerdict {
						t.Fatalf("evaluate(%s) verdict = %+v, want %s", tc.action, v, tc.wantVerdict)
					}
					rec := res.Value.Fields["recourse"]
					if len(rec.Elems) != tc.wantRecourse {
						t.Fatalf("evaluate(%s) recourse len = %d, want %d", tc.action, len(rec.Elems), tc.wantRecourse)
					}
					if res.Value.Fields["reason"].Str == "" {
						t.Fatalf("evaluate(%s) empty reason", tc.action)
					}
					switch tc.wantVerdict {
					case "Grant":
						if len(v.Elems) != 1 || !v.Elems[0].Bool {
							t.Fatalf("evaluate(%s) Grant payload = %+v, want [true]", tc.action, v.Elems)
						}
					case "Deny":
						if len(v.Elems) != 0 {
							t.Fatalf("evaluate(%s) Deny payload = %+v, want empty", tc.action, v.Elems)
						}
					case "Defer", "Escalate":
						if len(v.Elems) != 1 || v.Elems[0].Str == "" {
							t.Fatalf("evaluate(%s) %s payload = %+v, want non-empty Line", tc.action, tc.wantVerdict, v.Elems)
						}
					}
				}
			},
		},
		{
			file: "signal.fari",
			pkg:  "exsignal",
			pure: true,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				states := []string{"Quiet", "Heard", "Answered"}
				next := []string{"Heard", "Answered", "Answered"}
				for i, state := range states {
					value := interp.CtorVal(spec.NominalID{Module: "main", Name: "Signal"}, state, uint32(i))
					for _, reply := range []bool{false, true} {
						res, err := fari4.PlayWithArgs(src, "advance", []interp.Value{value, interp.BoolVal(reply)}, prof)
						ex_assertNormalSim(t, "signal/advance", res, err)
						want := state
						if reply {
							want = next[i]
						}
						if res.Value.Variant != want {
							t.Fatalf("advance(%s,%t) = %s, want %s", state, reply, res.Value.Variant, want)
						}
					}
				}
			},
		},
		{
			file:       "mirror_pair.fari",
			pkg:        "exmirror",
			pure:       true,
			wantGlyphs: 0,
			wantProofs: true,
			playCheck: func(t *testing.T, src []byte, prof spec.Profile) {
				empty := interp.ListVal()
				one := interp.ListVal(interp.UintVal(7))
				three := interp.ListVal(interp.UintVal(10), interp.UintVal(20), interp.UintVal(30))

				r0, err := fari4.PlayWithArgs(src, "pair", []interp.Value{empty}, prof)
				ex_assertNormalSim(t, "mirror_pair/pair(0)", r0, err)
				if r0.Value.Kind != interp.ValCtor || r0.Value.Variant != "None" {
					t.Fatalf("pair([]) = %+v, want None", r0.Value)
				}

				r1, err := fari4.PlayWithArgs(src, "pair", []interp.Value{one}, prof)
				ex_assertNormalSim(t, "mirror_pair/pair(1)", r1, err)
				if r1.Value.Kind != interp.ValCtor || r1.Value.Variant != "None" {
					t.Fatalf("pair([7]) = %+v, want None", r1.Value)
				}

				r3, err := fari4.PlayWithArgs(src, "pair", []interp.Value{three}, prof)
				ex_assertNormalSim(t, "mirror_pair/pair(3)", r3, err)
				if r3.Value.Kind != interp.ValCtor || r3.Value.Variant != "Some" || len(r3.Value.Elems) != 1 {
					t.Fatalf("pair([10,20,30]) = %+v, want Some((10,20))", r3.Value)
				}
				tup := r3.Value.Elems[0]
				if tup.Kind != interp.ValTuple || len(tup.Elems) != 2 || tup.Elems[0].Uint != 10 || tup.Elems[1].Uint != 20 {
					t.Fatalf("pair([10,20,30]) tuple = %+v, want (10,20)", tup)
				}

				rm, err := fari4.PlayWithArgs(src, "mirror", []interp.Value{interp.ListVal(interp.UintVal(1), interp.UintVal(2))}, prof)
				ex_assertNormalSim(t, "mirror_pair/mirror", rm, err)
				if rm.Value.Kind != interp.ValList || len(rm.Value.Elems) != 4 ||
					rm.Value.Elems[0].Uint != 1 || rm.Value.Elems[1].Uint != 2 ||
					rm.Value.Elems[2].Uint != 1 || rm.Value.Elems[3].Uint != 2 {
					t.Fatalf("mirror([1,2]) = %+v, want [1,2,1,2]", rm.Value)
				}

				rm0, err := fari4.PlayWithArgs(src, "mirror", []interp.Value{empty}, prof)
				ex_assertNormalSim(t, "mirror_pair/mirror(0)", rm0, err)
				if rm0.Value.Kind != interp.ValList || len(rm0.Value.Elems) != 0 {
					t.Fatalf("mirror([]) = %+v, want []", rm0.Value)
				}
			},
		},
	}
}

func TestExamples_Fari4(t *testing.T) {
	root := repoRoot(t)
	exDir := filepath.Join(root, "examples", "fari4")
	wireDir := filepath.Join(root, "wire")
	prof := defaultProf()
	faricBin := ex_buildFaric(t, wireDir)

	specs := ex_examples()
	if len(specs) != 8 {
		t.Fatalf("expected 8 example specs, got %d", len(specs))
	}
	entries, err := os.ReadDir(exDir)
	if err != nil {
		t.Fatalf("read %s: %v", exDir, err)
	}
	var gotFiles, wantFiles []string
	for _, ent := range entries {
		if !ent.IsDir() && filepath.Ext(ent.Name()) == ".fari" {
			gotFiles = append(gotFiles, ent.Name())
		}
	}
	for _, s := range specs {
		wantFiles = append(wantFiles, s.file)
	}
	sort.Strings(gotFiles)
	sort.Strings(wantFiles)
	if !slices.Equal(gotFiles, wantFiles) {
		t.Fatalf("examples/fari4/*.fari = %v, want %v", gotFiles, wantFiles)
	}

	for _, ex := range specs {
		ex := ex
		t.Run(ex.file, func(t *testing.T) {
			path := filepath.Join(exDir, ex.file)
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			wantDigest := ex_sha256Hex(src)

			// 1. CheckWithProfile + VerifyModule
			var mod *spec.ModuleIR
			t.Run("check_and_verify", func(t *testing.T) {
				var cerr error
				mod, cerr = fari4.CheckWithProfile(src, ex.file, prof)
				if cerr != nil {
					t.Fatalf("CheckWithProfile(%s): %v", ex.file, cerr)
				}
				if !mod.Admission.Admitted || !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
					t.Fatalf("admission incomplete: %+v", mod.Admission)
				}
				if mod.Interface.SourceDigest != wantDigest {
					t.Fatalf("SourceDigest = %q, want %q", mod.Interface.SourceDigest, wantDigest)
				}
				if mod.Interface.InterfaceDigest == "" {
					t.Fatalf("empty InterfaceDigest")
				}
				if ex.wantProofs && len(mod.Proofs) == 0 {
					t.Fatalf("expected generated ProofCert(s), got 0")
				}
				if verr := fari4.VerifyModule(mod); verr != nil {
					t.Fatalf("VerifyModule(%s): %v", ex.file, verr)
				}
			})

			// 2. FormatLossless round-trip
			t.Run("format_lossless", func(t *testing.T) {
				file, diags := syntax.Parse(src, ex.file, prof)
				if diags.HasErrors() {
					t.Fatalf("syntax.Parse(%s): %v", ex.file, diags.Err())
				}
				got := syntax.FormatLossless(file)
				if !bytes.Equal(got, src) {
					t.Fatalf("FormatLossless mismatch: got %d bytes, want %d bytes", len(got), len(src))
				}
			})

			// 3. WAV PCM exact size 512*(42+B-3G) and round-trip
			t.Run("wav_pcm_size", func(t *testing.T) {
				bLen := uint64(len(src))
				g := ex_countGlyphMatches(src)
				if g != ex.wantGlyphs {
					t.Fatalf("glyph matches G = %d, want %d", g, ex.wantGlyphs)
				}
				wantCells := 42 + bLen - 3*g
				wantPCM := 512 * wantCells
				wantMS := 4 * wantCells

				gotB, gotG, gotCells, gotPCM, gotMS := spelling.SourcePCMBytes(src)
				if gotB != bLen || gotG != g || gotCells != wantCells || gotPCM != wantPCM || gotMS != wantMS {
					t.Fatalf("SourcePCMBytes = (B=%d,G=%d,cells=%d,pcm=%d,ms=%d), want (B=%d,G=%d,cells=%d,pcm=%d,ms=%d)",
						gotB, gotG, gotCells, gotPCM, gotMS, bLen, g, wantCells, wantPCM, wantMS)
				}

				score, rerr := spelling.RenderSourceScore(src)
				if rerr != nil {
					t.Fatalf("RenderSourceScore: %v", rerr)
				}
				actualPCM := ex_parseWAVPCMSize(t, score.WAV)
				if actualPCM != wantPCM {
					t.Fatalf("WAV data chunk = %d bytes, want 512*(42+%d-3*%d) = %d", actualPCM, bLen, g, wantPCM)
				}
				recovered, serr := score.ReadSource()
				if serr != nil {
					t.Fatalf("ReadSource: %v", serr)
				}
				if !bytes.Equal(recovered, src) {
					t.Fatalf("WAV ReadSource byte mismatch: got %d bytes, want %d", len(recovered), len(src))
				}
			})

			// 4. Explain (text determinism + JSON round-trip)
			t.Run("explain", func(t *testing.T) {
				rep, eerr := fari4.Explain(src, ex.file, prof)
				if eerr != nil {
					t.Fatalf("Explain(%s): %v", ex.file, eerr)
				}
				if rep.SourceDigest != wantDigest {
					t.Fatalf("Explain SourceDigest = %q, want %q", rep.SourceDigest, wantDigest)
				}
				if rep.InterfaceDigest == "" {
					t.Fatalf("Explain empty InterfaceDigest")
				}
				if mod != nil && rep.InterfaceDigest != mod.Interface.InterfaceDigest {
					t.Fatalf("Explain InterfaceDigest = %q, want %q", rep.InterfaceDigest, mod.Interface.InterfaceDigest)
				}
				txt1 := fari4.FormatExplain(rep)
				txt2 := fari4.FormatExplain(rep)
				if txt1 != txt2 {
					t.Fatalf("FormatExplain is not deterministic")
				}
				if !strings.Contains(txt1, "source_digest: "+wantDigest) || !strings.Contains(txt1, "interface_digest: "+rep.InterfaceDigest) {
					t.Fatalf("FormatExplain missing digest fields:\n%s", txt1)
				}
				rawJSON, jerr := fari4.FormatExplainJSON(rep)
				if jerr != nil {
					t.Fatalf("FormatExplainJSON: %v", jerr)
				}
				var decoded spec.ExplainReport
				if uerr := json.Unmarshal(rawJSON, &decoded); uerr != nil {
					t.Fatalf("FormatExplainJSON invalid JSON: %v", uerr)
				}
				if decoded.SourceDigest != wantDigest || decoded.InterfaceDigest != rep.InterfaceDigest {
					t.Fatalf("Explain JSON round-trip mismatch: %+v", decoded)
				}
			})

			// 5. CompileGoLibrary (clean compile for pure examples; F4-TARGET + CompileGoExec for stream examples)
			t.Run("compile_go_library", func(t *testing.T) {
				opt := codegen.LibraryOptions{Package: ex.pkg, OptimizeTable: true}
				if !ex.pure {
					if _, cerr := fari4.CompileGoLibrary(src, opt, prof); cerr == nil {
						t.Fatalf("expected F4-TARGET for non-pure example %s", ex.file)
					} else if code, ok := spec.DiagCodeOf(cerr); !ok || code != spec.ErrTarget {
						t.Fatalf("expected F4-TARGET, got code=%q err=%v", code, cerr)
					}
					execSrc, eerr := fari4.CompileGoExec(src, prof)
					if eerr != nil {
						t.Fatalf("CompileGoExec(%s): %v", ex.file, eerr)
					}
					formatted, ferr := format.Source(execSrc)
					if ferr != nil || !bytes.Equal(execSrc, formatted) {
						t.Fatalf("CompileGoExec output not gofmt-canonical: err=%v", ferr)
					}
					if !bytes.Contains(execSrc, []byte(wantDigest)) {
						t.Fatalf("CompileGoExec missing source digest %s", wantDigest)
					}
					return
				}

				lib1, cerr := fari4.CompileGoLibrary(src, opt, prof)
				if cerr != nil {
					t.Fatalf("CompileGoLibrary(%s): %v", ex.file, cerr)
				}
				lib2, cerr := fari4.CompileGoLibrary(src, opt, prof)
				if cerr != nil {
					t.Fatalf("CompileGoLibrary(%s) #2: %v", ex.file, cerr)
				}
				if !bytes.Equal(lib1, lib2) {
					t.Fatalf("CompileGoLibrary(%s) output is not deterministic", ex.file)
				}
				formatted, ferr := format.Source(lib1)
				if ferr != nil || !bytes.Equal(lib1, formatted) {
					t.Fatalf("CompileGoLibrary output not gofmt-canonical: err=%v", ferr)
				}
				if !bytes.Contains(lib1, []byte("package "+ex.pkg)) || !bytes.Contains(lib1, []byte(wantDigest)) {
					t.Fatalf("CompileGoLibrary missing package %q or digest %s", ex.pkg, wantDigest)
				}
				if ex.wantLibSubstr != "" && !bytes.Contains(lib1, []byte(ex.wantLibSubstr)) {
					t.Fatalf("CompileGoLibrary(%s) missing expected %q", ex.file, ex.wantLibSubstr)
				}
				ex_checkGoLibraryCompiles(t, ex.pkg, lib1, ex.libDriverTest)
				if ex.checkNoOptLib {
					noOpt := opt
					noOpt.OptimizeTable = false
					libNoOpt, nerr := fari4.CompileGoLibrary(src, noOpt, prof)
					if nerr != nil {
						t.Fatalf("CompileGoLibrary(%s, OptimizeTable=false): %v", ex.file, nerr)
					}
					ex_checkGoLibraryCompiles(t, ex.pkg, libNoOpt, ex.libDriverTest)
				}
			})

			// 6. Play / PlayWithArgs
			t.Run("play", func(t *testing.T) {
				ex.playCheck(t, src, prof)
			})

			// 7. faric CLI: check, check -wav, check <wav>, check -o <from-wav>, check -o <copy>
			t.Run("faric_cli", func(t *testing.T) {
				tmp := t.TempDir()
				out := ex_runFaricEnv(t, faricBin, nil, "check", path)
				if !strings.Contains(out, "OK") {
					t.Fatalf("faric check output missing OK: %q", out)
				}

				wavPath := filepath.Join(tmp, strings.TrimSuffix(ex.file, ".fari")+".wav")
				ex_runFaricEnv(t, faricBin, nil, "check", "-wav", wavPath, path)
				wavBytes, rerr := os.ReadFile(wavPath)
				if rerr != nil {
					t.Fatalf("read %s: %v", wavPath, rerr)
				}
				wantPCM := 512 * (42 + uint64(len(src)) - 3*ex_countGlyphMatches(src))
				if gotPCM := ex_parseWAVPCMSize(t, wavBytes); gotPCM != wantPCM {
					t.Fatalf("faric -wav PCM size = %d, want %d", gotPCM, wantPCM)
				}

				ex_runFaricEnv(t, faricBin, nil, "check", wavPath)

				fromWav := filepath.Join(tmp, "from_wav.fari")
				ex_runFaricEnv(t, faricBin, nil, "check", "-o", fromWav, wavPath)
				if got, rerr := os.ReadFile(fromWav); rerr != nil || !bytes.Equal(got, src) {
					t.Fatalf("faric check -o from WAV mismatch: err=%v len=%d want=%d", rerr, len(got), len(src))
				}

				copyPath := filepath.Join(tmp, "copy.fari")
				ex_runFaricEnv(t, faricBin, nil, "check", "-o", copyPath, path)
				if got, rerr := os.ReadFile(copyPath); rerr != nil || !bytes.Equal(got, src) {
					t.Fatalf("faric check -o from .fari mismatch: err=%v len=%d want=%d", rerr, len(got), len(src))
				}

				if !ex.pure {
					runOut := ex_runFaricEnv(t, faricBin, []string{"FARI_WIRE=" + wireDir}, "run", "-target", "go", path)
					if !strings.Contains(runOut, wantDigest) {
						t.Fatalf("faric run -target go missing digest %s: %q", wantDigest, runOut)
					}
				}
			})
		})
	}
}
