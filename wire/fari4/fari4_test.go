package fari4_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const modelGuideSrc = `fari 4

choice Role
    Implement
    Design
    Plan
    Research
    Review
end

choice Tier
    Unspecified
    Trivial
    Standard
    Complex
    Critical
end

record Work
    role      : Role
    tier      : Tier
    read_only : Bool
end

type Score = Range<0,100>
opaque Line = Utf8<1,1024> derives Data

choice Advice
    Recommend(score: Score, brief: Line)
    Decline(reason: Line)
end

decision assignment(w: Work) -> Advice ! {}
    return match w.role | w.tier | w.read_only
        Design    | _       | _     -> Recommend(90, line("Define the constraint and its test."))
        Implement | _       | true  -> Recommend(50, line("Inspect and report."))
        Implement | Trivial | false -> Recommend(25, line("Keep the edit local."))
        Implement | _       | false -> Recommend(50, line("Protect the invariant."))
        Plan      | _       | _     -> Recommend(50, line("Test the riskiest assumption."))
        Research  | _       | _     -> Recommend(50, line("Compare the evidence."))
        Review    | _       | _     -> Recommend(50, line("Find a counterexample."))
    end
end
`

const streamConversationSrc = `fari 4
opening = a <part><00><16>
whole = a <end><63> @opening
q = b <which> @whole
explanation = a <clarify> $whole @q
heard = b <echo> $explanation @explanation
expect heard == whole
`

func TestDefaultDeps(t *testing.T) {
	deps := fari4.DefaultDeps()
	if deps.Bounds == nil || deps.Uses == nil || deps.Sessions == nil || deps.Codecs == nil || deps.Cost == nil {
		t.Fatalf("DefaultDeps returned nil specialist(s): %+v", deps)
	}
}

func TestCheckAndVerifyModelGuide(t *testing.T) {
	if err := fari4.Check([]byte(modelGuideSrc)); err != nil {
		t.Fatalf("Check(modelGuideSrc) failed: %v", err)
	}

	prof := spec.DefaultProfile()
	mod, err := fari4.CheckWithProfile([]byte(modelGuideSrc), "guide.fari", prof)
	if err != nil {
		t.Fatalf("CheckWithProfile failed: %v", err)
	}
	if !mod.Admission.Admitted || !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
		t.Fatalf("expected admitted & rechecked module, got %+v", mod.Admission)
	}
	if mod.Interface.SourceDigest == "" || mod.Interface.InterfaceDigest == "" {
		t.Fatalf("expected non-empty digests in interface: %+v", mod.Interface)
	}

	if err := fari4.VerifyModule(mod); err != nil {
		t.Fatalf("VerifyModule failed on valid IR: %v", err)
	}

	// Comment-only edit changes exact SourceDigest while preserving InterfaceDigest (T09-04).
	withComment := "# leading comment that changes exact bytes\n" + modelGuideSrc
	mod2, err := fari4.CheckWithProfile([]byte(withComment), "guide.fari", prof)
	if err != nil {
		t.Fatalf("CheckWithProfile(withComment) failed: %v", err)
	}
	if mod2.Interface.SourceDigest == mod.Interface.SourceDigest {
		t.Fatalf("comment edit must change SourceDigest")
	}
	if mod2.Interface.InterfaceDigest != mod.Interface.InterfaceDigest {
		t.Fatalf("comment edit must preserve InterfaceDigest: %s != %s", mod2.Interface.InterfaceDigest, mod.Interface.InterfaceDigest)
	}

	// Tampered proof certificate must be rejected by VerifyModule with F4-PROOF.
	tampered := *mod
	tampered.Proofs = []spec.ProofCert{
		{
			ID:            "p_fake",
			Premises:      nil,
			Goal:          spec.CEq(spec.NatConst(0), spec.NatConst(1)),
			PremiseDigest: "deadbeef",
		},
	}
	if err := fari4.VerifyModule(&tampered); err == nil {
		t.Fatalf("expected VerifyModule to reject tampered ProofCert")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrProof {
		t.Fatalf("expected F4-PROOF on tampered ProofCert, got %v (code=%q)", err, code)
	}

	// Missing primitive table entry must be rejected by VerifyModuleWithProfile.
	stripped := spec.DefaultProfile()
	delete(stripped.Primitives, "line")
	if err := fari4.VerifyModuleWithProfile(mod, stripped); err == nil {
		t.Fatalf("expected VerifyModuleWithProfile to reject missing primitive work-table entry 'line'")
	}
}

func TestCheckStreamAndNegativeDiagnostics(t *testing.T) {
	if err := fari4.Check([]byte(streamConversationSrc)); err != nil {
		t.Fatalf("Check(streamConversationSrc) failed: %v", err)
	}

	cases := []struct {
		name string
		src  string
		want spec.DiagCode
	}{
		{
			name: "missing_case_F4_COVER",
			src: `fari 4
choice Role
    Implement
    Review
end
decision pick(r: Role) -> Bool
    return match r
        Implement -> true
    end
end
`,
			want: spec.ErrCover,
		},
		{
			name: "duplicate_clarify_F4_USE",
			src: `fari 4
m = a <say><01>
q = b <which> @m
c1 = a <clarify><02> @q
c2 = a <clarify><03> @q
`,
			want: spec.ErrUse,
		},
		{
			name: "unclosed_part_F4_USE",
			src: `fari 4
p = a <part><01>
`,
			want: spec.ErrUse,
		},
		{
			name: "unit_mismatch_F4_UNIT",
			src: `fari 4
refrain bad() -> UInt
    x = 500ms + 4KiB
    return 0
end
`,
			want: spec.ErrUnit,
		},
		{
			name: "syntax_error_F4_SYNTAX",
			src:  "fari 4\ntype bad_lower = Bool\n",
			want: spec.ErrSyntax,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := fari4.Check([]byte(tc.src))
			if err == nil {
				t.Fatalf("expected %s error, got nil", tc.want)
			}
			code, ok := spec.DiagCodeOf(err)
			if !ok || code != tc.want {
				t.Fatalf("expected %s, got code=%q err=%v", tc.want, code, err)
			}
		})
	}
}

func TestExplainReportAndFormatting(t *testing.T) {
	src := `fari 4
choice Flag
    On
    Off
end

refrain check_wait(f: Flag) -> Bool ! {}
    t = 500ms
    return match f
        On  -> true
        Off -> false
    end
end
`
	rep, err := fari4.Explain([]byte(src), "explain_demo.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	sum := sha256.Sum256([]byte(src))
	wantDigest := hex.EncodeToString(sum[:])
	if rep.SourceDigest != wantDigest {
		t.Fatalf("SourceDigest = %q, want %q", rep.SourceDigest, wantDigest)
	}
	if rep.InterfaceDigest == "" {
		t.Fatalf("expected non-empty InterfaceDigest")
	}
	if len(rep.Dimensions) == 0 {
		t.Fatalf("expected erased dimension entry for 500ms")
	}
	if _, ok := rep.InferredEffects["check_wait"]; !ok {
		t.Fatalf("expected inferred_effects for check_wait, got %+v", rep.InferredEffects)
	}
	if len(rep.CoverageSummaries) == 0 || !rep.CoverageSummaries[0].Exhaustive {
		t.Fatalf("expected exhaustive coverage summary, got %+v", rep.CoverageSummaries)
	}

	txt1 := fari4.FormatExplain(rep)
	txt2 := fari4.FormatExplain(rep)
	if txt1 != txt2 {
		t.Fatalf("FormatExplain is not deterministic")
	}
	for _, want := range []string{"module: explain_demo.fari", "source_digest: " + wantDigest, "dimensions:", "inferred_effects:", "coverage:"} {
		if !strings.Contains(txt1, want) {
			t.Fatalf("FormatExplain missing %q:\n%s", want, txt1)
		}
	}

	jBytes, err := fari4.FormatExplainJSON(rep)
	if err != nil {
		t.Fatalf("FormatExplainJSON failed: %v", err)
	}
	var decoded spec.ExplainReport
	if err := json.Unmarshal(jBytes, &decoded); err != nil {
		t.Fatalf("FormatExplainJSON produced invalid JSON: %v\n%s", err, jBytes)
	}
	if decoded.SourceDigest != wantDigest || decoded.InterfaceDigest != rep.InterfaceDigest {
		t.Fatalf("JSON round-trip mismatch: %+v", decoded)
	}

	// Legacy migration explain exposes source digest and acoustic PCM metrics.
	legacySrc := []byte("fari 1\nx = a <say><00>\n")
	legRep := fari4.ExplainLegacy(legacySrc, "legacy.fari")
	lSum := sha256.Sum256(legacySrc)
	if legRep.SourceDigest != hex.EncodeToString(lSum[:]) {
		t.Fatalf("ExplainLegacy digest mismatch: %+v", legRep)
	}
	if legRep.CostContributors["source_pcm_bytes"] == "" {
		t.Fatalf("ExplainLegacy missing source_pcm_bytes: %+v", legRep.CostContributors)
	}
}

func TestCompileGoLibraryAndTargetRejections(t *testing.T) {
	libSrc, err := fari4.CompileGoLibrary([]byte(modelGuideSrc), codegen.LibraryOptions{
		Package:       "guide",
		OptimizeTable: true,
	}, spec.DefaultProfile())
	if err != nil {
		t.Fatalf("CompileGoLibrary(modelGuideSrc) failed: %v", err)
	}
	formatted, err := format.Source(libSrc)
	if err != nil || !bytes.Equal(libSrc, formatted) {
		t.Fatalf("CompileGoLibrary output is not gofmt-canonical: err=%v", err)
	}
	if !bytes.Contains(libSrc, []byte("package guide")) {
		t.Fatalf("missing package guide header")
	}

	// Compile and run a driver test against the generated stdlib-only Go library.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/guide\n\ngo 1.22\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "guide.go"), libSrc, 0644); err != nil {
		t.Fatal(err)
	}
	driver := `package guide

import "testing"

func TestGeneratedAssignment(t *testing.T) {
	// Valid closed inputs constructed through NewWork succeed.
	w, err := NewWork(RoleImplement, TierTrivial, false)
	if err != nil {
		t.Fatalf("NewWork failed: %v", err)
	}
	adv, err := Assignment(w)
	if err != nil {
		t.Fatalf("Assignment(valid) failed: %v", err)
	}
	score, okScore := adv.RecommendScore()
	brief, okBrief := adv.RecommendBrief()
	if adv.Tag() != AdviceTagRecommend || !okScore || score != 25 || !okBrief || brief.String() != "Keep the edit local." {
		t.Fatalf("unexpected advice: tag=%v score=%d(%v) brief=%q(%v)", adv.Tag(), score, okScore, brief.String(), okBrief)
	}

	// Zero-value struct with unset 1-based choice tags must be rejected at boundary.
	if _, err := Assignment(Work{}); err == nil {
		t.Fatalf("expected boundary validation error for zero-value Work{}")
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "guide_test.go"), []byte(driver), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-v", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated library go test failed: %v\n%s\n--- generated ---\n%s", err, out, libSrc)
	}

	// Live stream effects must be rejected by TargetGoLibrary with F4-TARGET (T09-03).
	if _, err := fari4.CompileGoLibrary([]byte(streamConversationSrc), codegen.LibraryOptions{Package: "streamlib"}, spec.DefaultProfile()); err == nil {
		t.Fatalf("expected F4-TARGET for stream send in CompileGoLibrary")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET, got code=%q err=%v", code, err)
	}

	// CompileRust must fail honestly with F4-TARGET.
	if _, err := fari4.CompileRust([]byte(modelGuideSrc), spec.DefaultProfile()); err == nil {
		t.Fatalf("expected F4-TARGET from CompileRust")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET from CompileRust, got code=%q err=%v", code, err)
	}
}

func TestCompileGoExecAndPlay(t *testing.T) {
	// Pure and stream programs compile to gofmt-canonical Go executables.
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{"model_guide", modelGuideSrc, "package main"},
		{"stream_conversation", streamConversationSrc, "runStream()"},
	} {
		t.Run("exec_"+tc.name, func(t *testing.T) {
			goSrc, err := fari4.CompileGoExec([]byte(tc.src), spec.DefaultProfile())
			if err != nil {
				t.Fatalf("CompileGoExec(%s) failed: %v", tc.name, err)
			}
			formatted, err := format.Source(goSrc)
			if err != nil || !bytes.Equal(goSrc, formatted) {
				t.Fatalf("CompileGoExec(%s) output is not gofmt-canonical: err=%v", tc.name, err)
			}
			sum := sha256.Sum256([]byte(tc.src))
			digest := hex.EncodeToString(sum[:])
			if !bytes.Contains(goSrc, []byte(digest)) || !bytes.Contains(goSrc, []byte(tc.want)) {
				t.Fatalf("CompileGoExec(%s) missing digest or %q", tc.name, tc.want)
			}
		})
	}

	// Play stream conversation: simulated provenance, 5 frames, zero leaked linear origins.
	res, err := fari4.Play([]byte(streamConversationSrc), "", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("Play(streamConversationSrc) failed: %v", err)
	}
	if res.Provenance != interp.ProvenanceSimulated {
		t.Fatalf("expected ProvenanceSimulated, got %q", res.Provenance)
	}
	if len(res.Trace) != 5 {
		t.Fatalf("expected 5 frame trace events, got %d: %+v", len(res.Trace), res.Trace)
	}
	if len(res.Audit.LiveLinear) != 0 {
		t.Fatalf("expected zero leaked linear origins, got %v", res.Audit.LiveLinear)
	}

	// Play zero-arg decision with fnName == "" auto-selects the sole decision.
	zeroArgDec := `fari 4
decision allow() -> Bool ! {}
    return true
end
`
	resDec, err := fari4.Play([]byte(zeroArgDec), "", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("Play(zeroArgDec) failed: %v", err)
	}
	if resDec.Provenance != interp.ProvenanceSimulated || resDec.Value.Kind != interp.ValBool || !resDec.Value.Bool {
		t.Fatalf("unexpected zeroArgDec result: %+v", resDec)
	}

	// PlayWithArgs invokes assignment(Work) and matches the Go library result.
	workArg := interp.RecordVal(map[string]interp.Value{
		"role":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Role"}, "Implement", 0),
		"tier":      interp.CtorVal(spec.NominalID{Module: "main", Name: "Tier"}, "Trivial", 1),
		"read_only": interp.BoolVal(false),
	})
	resGuide, err := fari4.PlayWithArgs([]byte(modelGuideSrc), "assignment", []interp.Value{workArg}, spec.DefaultProfile())
	if err != nil {
		t.Fatalf("PlayWithArgs(assignment) failed: %v", err)
	}
	if resGuide.Provenance != interp.ProvenanceSimulated {
		t.Fatalf("expected simulated provenance, got %q", resGuide.Provenance)
	}
	if resGuide.Value.Kind != interp.ValCtor || resGuide.Value.Variant != "Recommend" || len(resGuide.Value.Elems) != 2 {
		t.Fatalf("unexpected assignment value: %+v", resGuide.Value)
	}
	if resGuide.Value.Elems[0].Uint != 25 || resGuide.Value.Elems[1].Str != "Keep the edit local." {
		t.Fatalf("unexpected assignment fields: %v", resGuide.Value.Elems)
	}

	// Failing expect exits with ExitFail while preserving preceding simulated trace.
	failingExpectSrc := `fari 4
m = a <say><01><02>
r = b <echo><03><04> @m
expect r == m
`
	resFail, err := fari4.Play([]byte(failingExpectSrc), "", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("Play(failingExpectSrc) returned runtime error instead of ExitFail: %v", err)
	}
	if resFail.Exit.Tag != spec.ExitFail || resFail.FailCode != "ExpectFailed" {
		t.Fatalf("expected ExitFail(ExpectFailed), got exit=%v code=%q", resFail.Exit, resFail.FailCode)
	}
	if len(resFail.Trace) != 2 {
		t.Fatalf("expected 2 trace frames before failing expect, got %d", len(resFail.Trace))
	}

	// Chapter 01 motif echo with declared input default works across Check, Play, and CompileGoExec.
	motifSrc := `fari 4
input motif : Word<64,1,5> = <00><16><31><47><63>
call = a <say> $motif
answer = b <echo> $call @call
expect answer == call
`
	if err := fari4.Check([]byte(motifSrc)); err != nil {
		t.Fatalf("Check(motifSrc) failed: %v", err)
	}
	resMotif, err := fari4.Play([]byte(motifSrc), "", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("Play(motifSrc) failed: %v", err)
	}
	if resMotif.Exit.Tag != spec.ExitNormal || len(resMotif.Trace) != 2 {
		t.Fatalf("unexpected motifSrc play outcome: exit=%v trace=%d", resMotif.Exit, len(resMotif.Trace))
	}
	if execSrc, err := fari4.CompileGoExec([]byte(motifSrc), spec.DefaultProfile()); err != nil {
		t.Fatalf("CompileGoExec(motifSrc) failed: %v", err)
	} else if !bytes.Contains(execSrc, []byte(`chk.Accept("a", "say", 5`)) {
		t.Fatalf("CompileGoExec(motifSrc) missing 5-symbol say check:\n%s", execSrc)
	}
}

func TestAllNinePackagesCrossWiring(t *testing.T) {
	// Exercise real bounds.Prover proof generation + VerifyProof replay in Recheck,
	// real sessions.Checker protocol + actor mesh admission, real spelling.Registry
	// codec + digest derivation, and real cost.Analyzer admission.
	src := `fari 4

protocol Ping roles caller worker
    Idle  caller -> worker say  Text<32>      Asked
    Asked worker -> caller echo Text<32> @ask Done
    terminal Done
end

pool workers threads 2

actor worker serial pool workers count 2
    when say msg
        _ = msg
    end
end

refrain safe_first<T: Data, N: Nat>(xs: Vec<T,N>) -> T where N >= 1
    return first_of(xs)
end
`
	mod, err := fari4.CheckWithProfile([]byte(src), "all_pkgs.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("CheckWithProfile(all_pkgs) failed: %v", err)
	}
	if !mod.Admission.Admitted || !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
		t.Fatalf("expected admitted+rechecked module, got %+v", mod.Admission)
	}
	if len(mod.Proofs) == 0 {
		t.Fatalf("expected at least one generated ProofCert for head(xs) where N >= 1")
	}
	if len(mod.Protocols) != 1 {
		t.Fatalf("expected 1 checked protocol, got %d", len(mod.Protocols))
	}
	if err := fari4.VerifyModule(mod); err != nil {
		t.Fatalf("VerifyModule(all_pkgs) failed: %v", err)
	}
}

func TestExplainDimensionsNominalFnExists(t *testing.T) {
	// End-to-end Explain on nominal record, choice, opaque, and higher-order Fn.
	src := `fari 4
opaque Delay = Quantity<ms, 1, 5000> derives Data

record Budget
    wait : Quantity<ms, 0, 10000>
    cap  : Quantity<bytes, 0, 65536>
end

choice Outcome
    Timed(latency: Delay)
    Idle
end

refrain transform(b: Budget, f: Fn(Quantity<ms, 0, 1000>) -> Quantity<bytes, 0, 4096>) -> Outcome ! {}
    _ = b
    _ = f
    return Idle
end
`
	rep, err := fari4.Explain([]byte(src), "dim_walk.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	wantKeys := map[string]string{
		"param:transform.b.wait":         "Quantity<ms,0,10000>",
		"param:transform.b.cap":          "Quantity<bytes,0,65536>",
		"param:transform.f.arg0":         "Quantity<ms,0,1000>",
		"param:transform.f.ret":          "Quantity<bytes,0,4096>",
		"return:transform.Timed.latency": "Quantity<ms,1,5000>",
	}
	for k, want := range wantKeys {
		if got := rep.Dimensions[k]; got != want {
			t.Errorf("Dimensions[%q] = %q, want %q (all=%v)", k, got, want, rep.Dimensions)
		}
	}

	// Direct ModuleIR check for TExists, generic TNominal<U: Dim, T: Data>, and recursive nominal cycle safety.
	msDim := spec.DimBase(spec.DimBaseMS)
	bytesDim := spec.DimBase(spec.DimBaseBytes)
	boxID := spec.NominalID{Module: "m", Name: "Box"}
	nodeID := spec.NominalID{Module: "m", Name: "Node"}
	mod := &spec.ModuleIR{
		Module: "m",
		Records: []spec.RecordDefIR{
			{
				ID: boxID,
				Params: []spec.Binder{
					{Name: "U", Kind: spec.Kind{Tag: spec.KindDim}},
					{Name: "T", Kind: spec.Kind{Tag: spec.KindData}},
				},
				Fields: []spec.FieldIR{
					{Name: "measured", Type: &spec.TQuantity{Dim: spec.DimVar("U"), Low: spec.NatConst(0), High: spec.NatConst(50)}},
					{Name: "payload", Type: &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				},
			},
			{
				// Self-referential nominal must terminate without infinite recursion.
				ID: nodeID,
				Fields: []spec.FieldIR{
					{Name: "dur", Type: &spec.TQuantity{Dim: msDim, Low: spec.NatConst(0), High: spec.NatConst(10)}},
					{Name: "next", Type: &spec.TOption{Elem: &spec.TNominal{ID: nodeID}}},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Name: "pack",
				Args: []spec.ParamIR{
					{
						Name: "box",
						Type: &spec.TNominal{
							ID: boxID,
							Args: []spec.StaticVal{
								{Kind: spec.Kind{Tag: spec.KindDim}, Dim: msDim},
								{Kind: spec.Kind{Tag: spec.KindData}, Type: &spec.TQuantity{Dim: bytesDim, Low: spec.NatConst(1), High: spec.NatConst(64)}},
							},
						},
					},
					{
						Name: "node",
						Type: &spec.TNominal{ID: nodeID},
					},
				},
				Ret: &spec.TExists{
					Binder: spec.Binder{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}},
					Body: &spec.TTuple{Elems: []spec.Type{
						&spec.TQuantity{Dim: msDim, Low: spec.NatConst(0), High: spec.NatVar("N")},
						&spec.TExists{
							Binder: spec.Binder{Name: "U", Kind: spec.Kind{Tag: spec.KindDim}},
							Body:   &spec.TQuantity{Dim: spec.DimVar("U"), Low: spec.NatConst(0), High: spec.NatConst(99)},
						},
					}},
				},
			},
		},
	}
	rep2 := fari4.ExplainModule(mod)
	wantKeys2 := map[string]string{
		"param:pack.box<U>":       "ms",
		"param:pack.box<T>":       "Quantity<bytes,1,64>",
		"param:pack.box.measured": "Quantity<ms,0,50>",
		"param:pack.box.payload":  "Quantity<bytes,1,64>",
		"param:pack.node.dur":     "Quantity<ms,0,10>",
		"return:pack.0":           "Quantity<ms,0,N>",
		"return:pack.1":           "Quantity<U,0,99>",
	}
	for k, want := range wantKeys2 {
		if got := rep2.Dimensions[k]; got != want {
			t.Errorf("ExplainModule Dimensions[%q] = %q, want %q (all=%v)", k, got, want, rep2.Dimensions)
		}
	}

	// Nested generic argument substitution: Outer<A> holds Box<ms, Option<A>> and
	// OuterDim<U> holds Box<U, Quantity<U, 0, 25>> so outer bindings survive inside Box's body.
	outerID := spec.NominalID{Module: "m", Name: "Outer"}
	outerDimID := spec.NominalID{Module: "m", Name: "OuterDim"}
	modNested := &spec.ModuleIR{
		Module: "m",
		Records: []spec.RecordDefIR{
			mod.Records[0], // Box<U: Dim, T: Data> { measured: Quantity<U,0,50>, payload: T }
			{
				ID:     outerID,
				Params: []spec.Binder{{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}},
				Fields: []spec.FieldIR{
					{
						Name: "boxed",
						Type: &spec.TNominal{
							ID: boxID,
							Args: []spec.StaticVal{
								{Kind: spec.Kind{Tag: spec.KindDim}, Dim: spec.DimOne()},
								{Kind: spec.Kind{Tag: spec.KindData}, Type: &spec.TOption{Elem: &spec.TVar{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}}},
							},
						},
					},
				},
			},
			{
				ID:     outerDimID,
				Params: []spec.Binder{{Name: "D", Kind: spec.Kind{Tag: spec.KindDim}}},
				Fields: []spec.FieldIR{
					{
						Name: "boxed",
						Type: &spec.TNominal{
							ID: boxID,
							Args: []spec.StaticVal{
								{Kind: spec.Kind{Tag: spec.KindDim}, Dim: spec.DimVar("D")},
								{Kind: spec.Kind{Tag: spec.KindData}, Type: &spec.TQuantity{Dim: spec.DimVar("D"), Low: spec.NatConst(0), High: spec.NatConst(25)}},
							},
						},
					},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Name: "nested",
				Args: []spec.ParamIR{
					{
						Name: "o",
						Type: &spec.TNominal{
							ID: outerID,
							Args: []spec.StaticVal{
								{Kind: spec.Kind{Tag: spec.KindData}, Type: &spec.TQuantity{Dim: msDim, Low: spec.NatConst(1), High: spec.NatConst(80)}},
							},
						},
					},
					{
						Name: "od",
						Type: &spec.TNominal{
							ID: outerDimID,
							Args: []spec.StaticVal{
								{Kind: spec.Kind{Tag: spec.KindDim}, Dim: bytesDim},
							},
						},
					},
				},
				Ret: &spec.TPrim{Kind: spec.PrimUnit},
			},
		},
	}
	rep3 := fari4.ExplainModule(modNested)
	wantKeys3 := map[string]string{
		"param:nested.o.boxed.payload":   "Quantity<ms,1,80>",
		"param:nested.od.boxed.measured": "Quantity<bytes,0,50>",
		"param:nested.od.boxed.payload":  "Quantity<bytes,0,25>",
	}
	for k, want := range wantKeys3 {
		if got := rep3.Dimensions[k]; got != want {
			t.Errorf("ExplainModule(nested) Dimensions[%q] = %q, want %q (all=%v)", k, got, want, rep3.Dimensions)
		}
	}
}
