package compiler

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/actor"
)

const fullHedgeProgram = `fari 2
spawn conductor
spawn judge
spawn voices[3] as voice
spawn elders[3] as voice

when voice receives <say> host
when judge receives <say> host

ladder choir voices, elders

hedge solve(question) keep 2 depth 3
    round = send conductor to choir <say> $question
    takes = tally round within 5s
    marks = judge takes floor 40%
    match survivors marks | nobody marks | done marks | lead marks
        0 | _      | _      | _      -> escalate
        _ | >= 50% | _      | _      -> escalate
        _ | _      | >= 80% | _      -> grant top marks
        _ | _      | _      | >= 25% -> defer top marks
        _ | _      | _      | _      -> defer leaders marks
    end
recourse as why
    escalate "caller" because why
end

answer = solve("what is the plan")
`

func TestHedgeLoweringGofmtAndByteIdentical(t *testing.T) {
	if len(fari2Reserved) != 98 {
		t.Fatalf("expected 98 reserved keywords, got %d", len(fari2Reserved))
	}
	files, err := Generate([]byte(fullHedgeProgram))
	if err != nil {
		t.Fatalf("Generate(fullHedgeProgram): %v", err)
	}
	if !files.Actors {
		t.Fatal("expected Actors=true")
	}
	assertGofmtCanonical(t, "fullHedgeProgram", files.Go)
	goSrc := string(files.Go)
	for _, want := range []string{
		`var hostHandlers actor.HostHandlers`,
		`func runWithHosts(hosts actor.HostHandlers) error`,
		`func fari_hedge_solve(`,
		`s.SendGroupWithParent(`,
		`levelDeadline := time.Now().Add(`,
		`time.Until(levelDeadline)`,
		`s.TallyGroup(`,
		`actor.HedgeJudgeParentDigest(`,
		`s.SendWithParent(`,
		`actor.EvalHedgeMarks(`,
		`actor.ResolveHedgeLevel(`,
	} {
		if !strings.Contains(goSrc, want) {
			t.Errorf("generated Go missing %q", want)
		}
	}
	if !strings.Contains(string(files.Rust), "compile_error!") {
		t.Fatalf("expected Rust compile_error! stub, got:\n%s", files.Rust)
	}

	// Non-hedge plain Fari 2 actor program must emit zero hedge/ruling scaffolding.
	plain := "fari 2\nspawn a\nspawn b\nwhen b receives <say> as m\nreply <echo> $m\nend\nt = send a to b <say> \"hi\"\nawait t\n"
	plainOut, err := Generate([]byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	assertGofmtCanonical(t, "plain", plainOut.Go)
	for _, forbidden := range []string{"fari_hedge_", "fariRuling", "HedgeNode", "SendGroupWithParent", "hostHandlers"} {
		if strings.Contains(string(plainOut.Go), forbidden) {
			t.Fatalf("non-hedge Go unexpectedly emitted %q", forbidden)
		}
	}

	// Multi-call hedge with bare call, no recourse, no within, single-row match, custom judge, default keep=1.
	minimal := `fari 2
spawn conductor
spawn scorer
spawn voices[2] as voice
when voice receives <say> host
when scorer receives <say> host
ladder choir voices
hedge pick(q) depth 2
    r = send conductor to choir <say> $q
    ts = tally r
    ms = judge by scorer ts
    match survivors ms | nobody ms | done ms | lead ms
        _ | _ | _ | _ -> grant top ms
    end
end
a = pick("one")
pick("two")
expect a != ""
`
	minOut, err := Generate([]byte(minimal))
	if err != nil {
		t.Fatalf("Generate(minimal): %v", err)
	}
	assertGofmtCanonical(t, "minimal", minOut.Go)
	if !strings.Contains(string(minOut.Go), `fari_hedge_pick(s, []uint16{6, 15, 6, 14, 6, 5}, 0)`) ||
		!strings.Contains(string(minOut.Go), `fari_hedge_pick(s, []uint16{7, 4, 7, 7, 6, 15}, 2)`) {
		t.Fatalf("expected non-overlapping baseRound offsets 0 and 2:\n%s", minOut.Go)
	}
	if strings.Contains(string(minOut.Go), `levelDeadline`) || strings.Contains(string(minOut.Go), `"time"`) {
		t.Fatalf("minimal hedge without within unexpectedly emitted levelDeadline/time:\n%s", minOut.Go)
	}
}

func TestHedgeContextualKeywordsAndErrors(t *testing.T) {
	// All new words remain contextual in non-hedge fari 2 actor programs.
	ctxSrc := `fari 2
spawn caller
spawn ladder
spawn hedge
spawn judge
spawn keep
spawn floor
spawn survivors
spawn nobody
spawn done
spawn lead
spawn top
spawn leaders
when judge receives <say> as keep
    reply <echo> $keep
end
ladder = send caller to judge <say> "ok"
hedge = await ladder
floor = "hi"
survivors = 1
nobody = 2
done = 3
lead = 4
top = 5
leaders = 6
expect hedge == "ok"
`
	if _, err := Generate([]byte(ctxSrc)); err != nil {
		t.Fatalf("contextual keywords failed: %v", err)
	}

	// fari 1 allows contextual ladder ticket and rejects ladder/hedge declarations.
	f1Ctx := "fari 1\nspawn a\nspawn b\nwhen b receives <say> as m\nreply <echo> $m\nend\nladder = send a to b <say> \"ok\"\nawait ladder\n"
	if _, err := Generate([]byte(f1Ctx)); err != nil {
		t.Fatalf("fari 1 contextual ladder failed: %v", err)
	}

	longTicket := strings.Repeat("a", 58) // 58 + "__h0[0]" (7) = 65 > 64
	longJudge := strings.Repeat("b", 59)  // 59 + "__hj0" (5) = 64; "__hj10" (6) = 65 > 64

	cases := []struct {
		name string
		src  string
		want string
	}{
		{"fari1_ladder", "fari 1\nspawn a\nladder c a\n", "ladder requires fari 2"},
		{"fari1_hedge", "fari 1\nspawn a\nhedge h(q) depth 1\nend\n", "hedge requires fari 2"},
		{"fari3_ladder", "fari 3\nspawn v[2] as voice\nladder c v\n", "ladder requires fari 2"},
		{"fari3_hedge", "fari 3\nspawn a\nhedge h(q) depth 1\nend\n", "hedge requires fari 2"},
		{"ladder_unknown_pool", "fari 2\nspawn c\nladder ch missing\n", "unknown pool"},
		{"ladder_singleton", "fari 2\nspawn c\nladder ch c\n", "must be a declared actor pool"},
		{"ladder_dup_pool", "fari 2\nspawn v[2] as voice\nladder ch v, v\n", "duplicate pool"},
		{"ladder_trailing_comma", "fari 2\nspawn v[2] as voice\nladder ch v,\n", "expected pool name after ','"},
		{"ladder_missing_comma", "fari 2\nspawn v[2] as voice\nspawn e[2] as voice\nladder ch v e\n", "expected ','"},
		{"ladder_reserved_name", "fari 2\nspawn v[2] as voice\nladder match v\n", "reserved ladder name"},
		{"ladder_after_send", "fari 2\nspawn c\nspawn b\nspawn v[2] as voice\nwhen b receives <say> as m\nreply <echo> $m\nend\nt = send c to b <say> \"x\"\nawait t\nladder ch v\n", "before sending"},
		{"hedge_keep_zero", strings.Replace(fullHedgeProgram, "keep 2", "keep 0", 1), "keep must be at least 1"},
		{"hedge_depth_zero", strings.Replace(fullHedgeProgram, "depth 3", "depth 0", 1), "depth must be at least 1"},
		{"hedge_missing_depth", strings.Replace(fullHedgeProgram, "keep 2 depth 3", "keep 2", 1), "expected hedge"},
		{"hedge_teach_rejected", strings.Replace(fullHedgeProgram, "to choir <say>", "to choir <teach>", 1), "requires <say>"},
		{"hedge_bad_payload", strings.Replace(fullHedgeProgram, "$question", `"lit"`, 1), "must be $question"},
		{"hedge_non_ladder", strings.Replace(fullHedgeProgram, "to choir <say>", "to voices <say>", 1), "declared ladder"},
		{"hedge_floor_101", strings.Replace(fullHedgeProgram, "floor 40%", "floor 101%", 1), "exceeds 100%"},
		{"hedge_floor_no_pct", strings.Replace(fullHedgeProgram, "floor 40%", "floor 40", 1), "percent literal"},
		{"hedge_missing_wild", strings.Replace(fullHedgeProgram, "_ | _      | _      | _      -> defer leaders marks", "_ | _      | _      | >= 1% -> defer leaders marks", 1), "all wildcards"},
		{"hedge_after_wild", strings.Replace(fullHedgeProgram, "_ | _      | _      | _      -> defer leaders marks", "_ | _      | _      | _      -> defer leaders marks\n_ | _      | _      | _      -> deny", 1), "unreachable match row"},
		{"hedge_cell_pct_101", strings.Replace(fullHedgeProgram, ">= 80%", ">= 101%", 1), "exceeds 100%"},
		{"hedge_cell_surv_pct", strings.Replace(fullHedgeProgram, "0 | _", "0% | _", 1), "plain number"},
		{"hedge_cell_no_pct", strings.Replace(fullHedgeProgram, ">= 80%", ">= 80", 1), "requires percent"},
		{"hedge_bad_rhs", strings.Replace(fullHedgeProgram, "-> grant top marks", "-> grant marks", 1), "expected grant top"},
		{"hedge_empty_recourse", strings.Replace(fullHedgeProgram, `    escalate "caller" because why`, "", 1), "empty recourse block"},
		{"hedge_send_in_recourse", strings.Replace(fullHedgeProgram, `    escalate "caller" because why`, `    x = send conductor to judge <say> "no"`, 1), "not allowed inside hedge recourse"},
		{"hedge_missing_voice_handler", strings.Replace(fullHedgeProgram, "when voice receives <say> host\n", "", 1), "no say handler for voices"},
		{"hedge_missing_judge_handler", strings.Replace(fullHedgeProgram, "when judge receives <say> host\n", "", 1), "no say handler for judge"},
		{"hedge_missing_custom_judge", strings.Replace(fullHedgeProgram, "marks = judge takes", "marks = judge by nope takes", 1), "unknown judge actor"},
		{"hedge_empty_arg", strings.Replace(fullHedgeProgram, `"what is the plan"`, `""`, 1), "cannot be empty"},
		{"hedge_ticket_over_64", strings.ReplaceAll(fullHedgeProgram, "round", longTicket), "exceeds 64 bytes"},
		{"hedge_judge_ticket_over_64", strings.Replace(strings.Replace(strings.ReplaceAll(fullHedgeProgram, "round", longJudge), "keep 2 depth 3", "keep 2 depth 10", 1), "voices[3]", "voices[1]", 1), "exceeds 64 bytes"},
		{"hedge_tickets_over_65536", strings.Replace(fullHedgeProgram, "elders[3]", "elders[14000]", 1), "total actor tickets exceed 65536"},
		{"hedge_mailbox_over_512", strings.Replace(fullHedgeProgram, "keep 2 depth 3", "keep 513 depth 1", 1), "exceeding 512 outstanding messages"},
		{"hedge_work_over_4096", strings.Replace(strings.Replace(strings.Replace(fullHedgeProgram, "voices[3]", "voices[1]", 1), "elders[3]", "elders[1]", 1), "keep 2 depth 3", "keep 100 depth 10", 1), "expanded work exceeds 4096"},
		{"hedge_overflow", strings.Replace(fullHedgeProgram, "keep 2 depth 3", "keep 18446744073709551615 depth 18446744073709551615", 1), "overflows"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Generate([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: got err=%v, want substring %q", tc.name, err, tc.want)
			}
		})
	}

	// Mailbox depth exceeded by queued outer send + keep > 512.
	var sb strings.Builder
	sb.WriteString("fari 2\nspawn conductor\nspawn judge\nspawn voices[1] as voice\nwhen voice receives <say> host\nwhen judge receives <say> host\nladder choir voices\n")
	sb.WriteString("hedge solve(q) keep 512 depth 1\n    r = send conductor to choir <say> $q\n    ts = tally r\n    ms = judge ts\n    match survivors ms | nobody ms | done ms | lead ms\n        _ | _ | _ | _ -> grant top ms\n    end\nend\n")
	sb.WriteString("q0 = send conductor to judge <say> \"hold\"\n")
	sb.WriteString("ans = solve(\"go\")\nawait q0\n")
	if _, err := Generate([]byte(sb.String())); err == nil || !strings.Contains(err.Error(), "exceeding 512 outstanding messages") {
		t.Fatalf("expected queued+keep mailbox error, got %v", err)
	}
}

func buildAndRunHedgeTimed(t *testing.T, fariSrc, hostsGo string) (stdout, stderr string, elapsed time.Duration, err error) {
	t.Helper()
	files, gerr := Generate([]byte(fariSrc))
	if gerr != nil {
		t.Fatalf("Generate: %v", gerr)
	}
	assertGofmtCanonical(t, "generated-hedge", files.Go)
	wireDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, files.Go, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"build", "-mod=readonly", "-o", filepath.Join(dir, "bin"), mainPath}
	if hostsGo != "" {
		hp := filepath.Join(dir, "hosts.go")
		if err := os.WriteFile(hp, []byte(hostsGo), 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, hp)
	}
	build := exec.Command("go", args...)
	build.Dir = wireDir
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	if out, berr := build.CombinedOutput(); berr != nil {
		t.Fatalf("go build failed: %v\n%s\nsource:\n%s", berr, out, files.Go)
	}
	run := exec.Command(filepath.Join(dir, "bin"), "-json", "-timeout", "10s")
	var so, se bytes.Buffer
	run.Stdout = &so
	run.Stderr = &se
	start := time.Now()
	rerr := run.Run()
	return so.String(), se.String(), time.Since(start), rerr
}

func buildAndRunHedge(t *testing.T, fariSrc, hostsGo string) (stdout, stderr string, err error) {
	t.Helper()
	so, se, _, err := buildAndRunHedgeTimed(t, fariSrc, hostsGo)
	return so, se, err
}

const hostCommonHeader = `package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/WillBeebe/fari/wire/actor"
)

func encASCII(s string) []uint16 {
	out := make([]uint16, 2*len(s))
	for i := range len(s) {
		out[2*i] = uint16(s[i] >> 4)
		out[2*i+1] = uint16(s[i] & 0x0f)
	}
	return out
}

func decASCII(toks []uint16) string {
	b := make([]byte, len(toks)/2)
	for i := range b {
		b[i] = byte(toks[2*i]<<4 | toks[2*i+1])
	}
	return string(b)
}
`

func TestHedgeEndToEndExecution(t *testing.T) {
	t.Run("cli_fail_closed", func(t *testing.T) {
		_, se, err := buildAndRunHedge(t, fullHedgeProgram, "")
		if err == nil || !strings.Contains(se, "missing host handler") {
			t.Fatalf("expected fail-closed missing host handler, err=%v stderr=%s", err, se)
		}
	})

	t.Run("grant_host_and_multi_call", func(t *testing.T) {
		src := fullHedgeProgram + "expect answer == \"v1\"\nanswer2 = solve(\"second\")\nexpect answer2 == \"v1\"\n"
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = errors.New
var _ = fmt.Sprintf
var _ = strings.HasPrefix
var _ atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			return actor.Reply{Kind: "echo", Tokens: encASCII(fmt.Sprintf("v%d", in.Index)), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			ji, err := actor.DecodeHedgeJudgeRequest(in.Tokens)
			if err != nil {
				return actor.Reply{}, err
			}
			if len(ji.Takes) != 3 {
				return actor.Reply{}, fmt.Errorf("want 3 takes, got %d", len(ji.Takes))
			}
			toks, err := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
				Sound: []uint64{60, 95, 70}, Done: []uint64{50, 90, 60}, Nobody: 5, Lead: 25,
			})
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, err
		},
	}
}
`
		so, se, err := buildAndRunHedge(t, src, hosts)
		if err != nil {
			t.Fatalf("grant run failed: %v\nstderr:\n%s", err, se)
		}
		res, err := actor.DecodeResultsV1([]byte(so))
		if err != nil {
			t.Fatalf("DecodeResultsV1: %v", err)
		}
		if len(res) != 8 {
			t.Fatalf("got %d trace entries, want 8 (2 calls * (3 voices + 1 judge))", len(res))
		}
	})

	t.Run("grant_scripted_handlers", func(t *testing.T) {
		replyToks, err := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
			Sound: []uint64{90, 50}, Done: []uint64{85, 40}, Nobody: 5, Lead: 40,
		})
		if err != nil {
			t.Fatal(err)
		}
		var glyphs strings.Builder
		for _, tok := range replyToks {
			fmt.Fprintf(&glyphs, "<%02d>", tok)
		}
		src := fmt.Sprintf(`fari 2
spawn conductor
spawn judge
spawn voices[2] as voice
when voice receives <say> as m
    if index == 0
        reply <echo> "winner"
    else
        reply <echo> "runner"
    end
end
when judge receives <say> as req
    reply <echo> %s
end
ladder choir voices
hedge solve(q) depth 1
    r = send conductor to choir <say> $q
    ts = tally r
    ms = judge ts floor 40%%
    match survivors ms | nobody ms | done ms | lead ms
        _ | _ | >= 80%% | _ -> grant top ms
        _ | _ | _      | _ -> deny
    end
end
ans = solve("go")
expect ans == "winner"
`, glyphs.String())
		so, se, err := buildAndRunHedge(t, src, "")
		if err != nil {
			t.Fatalf("scripted hedge failed: %v\nstderr:\n%s", err, se)
		}
		if _, err := actor.DecodeResultsV1([]byte(so)); err != nil {
			t.Fatalf("DecodeResultsV1: %v", err)
		}
	})

	t.Run("defer_top_to_depth2_grant", func(t *testing.T) {
		src := fullHedgeProgram + "expect answer == \"refined:seed1\"\n"
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = errors.New
var _ = fmt.Sprintf
var _ atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			prompt := decASCII(in.Tokens)
			if strings.HasPrefix(prompt, "seed") {
				return actor.Reply{Kind: "echo", Tokens: encASCII("refined:" + prompt), Line: 1}, nil
			}
			return actor.Reply{Kind: "echo", Tokens: encASCII(fmt.Sprintf("seed%d", in.Index)), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			ji, err := actor.DecodeHedgeJudgeRequest(in.Tokens)
			if err != nil {
				return actor.Reply{}, err
			}
			if strings.HasPrefix(ji.Takes[0].Text, "refined:") {
				toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
					Sound: []uint64{92, 60, 50}, Done: []uint64{88, 40, 30}, Nobody: 5, Lead: 35,
				})
				return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
			}
			toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
				Sound: []uint64{50, 75, 45}, Done: []uint64{40, 50, 30}, Nobody: 10, Lead: 30,
			})
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
		},
	}
}
`
		_, se, err := buildAndRunHedge(t, src, hosts)
		if err != nil {
			t.Fatalf("defer top failed: %v\nstderr:\n%s", err, se)
		}
	})

	t.Run("defer_leaders_beam_and_multi_grant_tiebreak", func(t *testing.T) {
		src := fullHedgeProgram + "expect answer == \"ok:b1\"\n"
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = errors.New
var _ atomic.Int64
var calls atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			p := decASCII(in.Tokens)
			if strings.HasPrefix(p, "b") {
				return actor.Reply{Kind: "echo", Tokens: encASCII("ok:" + p), Line: 1}, nil
			}
			return actor.Reply{Kind: "echo", Tokens: encASCII(fmt.Sprintf("b%d", in.Index)), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			ji, err := actor.DecodeHedgeJudgeRequest(in.Tokens)
			if err != nil {
				return actor.Reply{}, err
			}
			n := calls.Add(1)
			if n == 1 {
				// Lead 10 < 25 -> defer leaders (keep 2: b2 sound 70, b1 sound 65; b0 sound 50 dropped).
				toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
					Sound: []uint64{50, 65, 70}, Done: []uint64{30, 40, 45}, Nobody: 10, Lead: 10,
				})
				return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
			}
			// Both child rounds grant; b1 gets higher sound 95 than b2's 85.
			if strings.Contains(ji.Takes[0].Text, "b1") {
				toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
					Sound: []uint64{95, 50, 50}, Done: []uint64{90, 20, 20}, Nobody: 5, Lead: 50,
				})
				return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
			}
			toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
				Sound: []uint64{85, 50, 50}, Done: []uint64{90, 20, 20}, Nobody: 5, Lead: 50,
			})
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
		},
	}
}
`
		so, se, err := buildAndRunHedge(t, src, hosts)
		if err != nil {
			t.Fatalf("defer leaders failed: %v\nstderr:\n%s", err, se)
		}
		res, err := actor.DecodeResultsV1([]byte(so))
		if err != nil {
			t.Fatal(err)
		}
		// 1 root round + 2 beam child rounds = 3 * 4 = 12 exchanges.
		if len(res) != 12 {
			t.Fatalf("got %d trace entries, want 12", len(res))
		}
	})

	t.Run("escalate_ladder_and_zero_reply_skips_judge", func(t *testing.T) {
		src := fullHedgeProgram + "expect answer == \"elder0\"\n"
		hosts := hostCommonHeader + `
var _ = json.Marshal
var judgeCalls atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			if strings.HasPrefix(in.To, "voices[") {
				return actor.Reply{}, errors.New("voice unavailable")
			}
			return actor.Reply{Kind: "echo", Tokens: encASCII(fmt.Sprintf("elder%d", in.Index)), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			n := judgeCalls.Add(1)
			if n != 1 {
				return actor.Reply{}, fmt.Errorf("judge called %d times; 0-reply round must skip judge", n)
			}
			toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
				Sound: []uint64{96, 50, 50}, Done: []uint64{95, 20, 20}, Nobody: 2, Lead: 60,
			})
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
		},
	}
}
`
		so, se, err := buildAndRunHedge(t, src, hosts)
		if err != nil {
			t.Fatalf("escalate zero-reply failed: %v\nstderr:\n%s", err, se)
		}
		res, err := actor.DecodeResultsV1([]byte(so))
		if err != nil {
			t.Fatal(err)
		}
		// Root round: 0 verified replies, 0 judge calls. Tier 1 round: 3 elders + 1 judge = 4.
		if len(res) != 4 {
			t.Fatalf("got %d trace entries, want 4", len(res))
		}
	})

	t.Run("ladder_exhaustion_recourse", func(t *testing.T) {
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = errors.New
var _ = fmt.Sprintf
var _ = strings.HasPrefix
var _ atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			return actor.Reply{Kind: "echo", Tokens: encASCII("weak"), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			// Spoofed survivors:3, but sound all < 40% -> filtered to 0 -> escalate both rungs -> ladder exhausted.
			toks := actor.EncodeHedgeFrame([]byte(` + "`" + `{"sound":[10,20,30],"done":[90,90,90],"nobody":0,"lead":50,"survivors":3}` + "`" + `))
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
		},
	}
}
`
		_, se, err := buildAndRunHedge(t, fullHedgeProgram, hosts)
		if err == nil || !strings.Contains(se, "escalate caller") || !strings.Contains(se, "ladder exhausted") {
			t.Fatalf("expected escalate caller + ladder exhausted, err=%v stderr=%s", err, se)
		}
	})

	t.Run("depth_spent_returns_best_defer", func(t *testing.T) {
		src := strings.Replace(fullHedgeProgram, "keep 2 depth 3", "keep 2 depth 2", 1) + "expect answer == \"d2:b1\"\n"
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = errors.New
var _ atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			p := decASCII(in.Tokens)
			if strings.HasPrefix(p, "b") {
				return actor.Reply{Kind: "echo", Tokens: encASCII("d2:" + p), Line: 1}, nil
			}
			return actor.Reply{Kind: "echo", Tokens: encASCII(fmt.Sprintf("b%d", in.Index)), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			ji, _ := actor.DecodeHedgeJudgeRequest(in.Tokens)
			if strings.Contains(ji.Takes[0].Text, "d2:b1") {
				toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
					Sound: []uint64{72, 40, 40}, Done: []uint64{50, 20, 20}, Nobody: 10, Lead: 30,
				})
				return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
			}
			if strings.Contains(ji.Takes[0].Text, "d2:b2") {
				toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
					Sound: []uint64{55, 40, 40}, Done: []uint64{50, 20, 20}, Nobody: 10, Lead: 30,
				})
				return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
			}
			toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
				Sound: []uint64{40, 65, 70}, Done: []uint64{30, 30, 30}, Nobody: 10, Lead: 10,
			})
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
		},
	}
}
`
		_, se, err := buildAndRunHedge(t, src, hosts)
		if err != nil {
			t.Fatalf("depth-spent best defer failed: %v\nstderr:\n%s", err, se)
		}
	})

	t.Run("judge_error_and_out_of_range_recourse", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
			want string
		}{
			{"handler_error", `return actor.Reply{}, errors.New("judge offline")`, "judge offline"},
			{"out_of_range", `return actor.Reply{Kind: "echo", Tokens: actor.EncodeHedgeFrame([]byte("{\"sound\":[101,50,50]}")), Line: 2}, nil`, "out of 0..100 range"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				hosts := hostCommonHeader + fmt.Sprintf(`
var _ = json.Marshal
var _ = fmt.Sprintf
var _ = strings.HasPrefix
var _ atomic.Int64
var _ = errors.New
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			return actor.Reply{Kind: "echo", Tokens: encASCII("ok"), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			%s
		},
	}
}
`, tc.body)
				_, se, err := buildAndRunHedge(t, fullHedgeProgram, hosts)
				if err == nil || !strings.Contains(se, "escalate caller") || !strings.Contains(se, tc.want) {
					t.Fatalf("%s: expected escalate caller + %q, err=%v stderr=%s", tc.name, tc.want, err, se)
				}
			})
		}
	})

	t.Run("wire_fault_uncatchable_by_recourse", func(t *testing.T) {
		src := strings.Replace(fullHedgeProgram, `    escalate "caller" because why`, `    grant "fallback"`, 1)
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = fmt.Sprintf
var _ = strings.HasPrefix
var _ atomic.Int64
var _ = errors.New
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			return actor.Reply{Kind: "echo", Tokens: encASCII("ok"), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			return actor.Reply{Kind: "bogus", Tokens: encASCII("x"), Line: 2}, nil
		},
	}
}
`
		_, se, err := buildAndRunHedge(t, src, hosts)
		if err == nil {
			t.Fatalf("expected invalid reply kind fault to bypass recourse grant")
		}
		if !strings.Contains(se, "expected echo, refer or which reply") {
			t.Fatalf("unexpected stderr: %s", se)
		}
	})

	t.Run("single_ruling_outside_hedge", func(t *testing.T) {
		dupTop := fullHedgeProgram + "grant \"first\"\ndeny \"second\"\n"
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = errors.New
var _ = fmt.Sprintf
var _ = strings.HasPrefix
var _ atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			return actor.Reply{Kind: "echo", Tokens: encASCII("ok"), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
				Sound: []uint64{90, 50, 50}, Done: []uint64{90, 20, 20}, Nobody: 5, Lead: 40,
			})
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
		},
	}
}
`
		_, se, err := buildAndRunHedge(t, dupTop, hosts)
		if err == nil || !strings.Contains(se, "duplicate ruling") {
			t.Fatalf("expected duplicate ruling, err=%v stderr=%s", err, se)
		}
	})

	t.Run("shared_level_deadline_across_frontier", func(t *testing.T) {
		src := `fari 2
spawn conductor
spawn judge
spawn voices[3] as voice

when voice receives <say> host
when judge receives <say> host

ladder choir voices

hedge solve(question) keep 3 depth 2
    round = send conductor to choir <say> $question
    takes = tally round within 200ms
    marks = judge takes floor 40%
    match survivors marks | nobody marks | done marks | lead marks
        0 | _      | _      | _      -> escalate
        _ | >= 50% | _      | _      -> escalate
        _ | _      | >= 80% | _      -> grant top marks
        _ | _      | _      | >= 25% -> defer top marks
        _ | _      | _      | _      -> defer leaders marks
    end
recourse as why
    escalate "caller" because why
end

answer = solve("plan")
expect answer == "ok:b1"
`
		hosts := hostCommonHeader + `
var _ = json.Marshal
var _ = errors.New
var _ atomic.Int64
func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			p := decASCII(in.Tokens)
			if strings.HasPrefix(p, "b") {
				// Depth 2: voice 2 hangs until canceled by the shared level deadline; voices 0 and 1 reply immediately.
				if in.Index == 2 {
					<-ctx.Done()
					return actor.Reply{}, ctx.Err()
				}
				return actor.Reply{Kind: "echo", Tokens: encASCII("ok:" + p), Line: 1}, nil
			}
			// Depth 1: all 3 voices return distinct seeds immediately.
			return actor.Reply{Kind: "echo", Tokens: encASCII(fmt.Sprintf("b%d", in.Index)), Line: 1}, nil
		},
		"judge/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			ji, err := actor.DecodeHedgeJudgeRequest(in.Tokens)
			if err != nil {
				return actor.Reply{}, err
			}
			if len(ji.Takes) == 3 {
				// Depth 1: defer leaders (all 3 -> keep 3 frontier rounds at depth 2).
				toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
					Sound: []uint64{60, 65, 70}, Done: []uint64{30, 40, 45}, Nobody: 10, Lead: 5,
				})
				return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
			}
			if len(ji.Takes) != 2 {
				return actor.Reply{}, fmt.Errorf("depth 2 expected 2 non-straggler takes, got %d", len(ji.Takes))
			}
			sound0 := uint64(85)
			if strings.Contains(ji.Takes[0].Text, "b1") {
				sound0 = 95
			}
			toks, _ := actor.EncodeHedgeMarks(actor.HedgeJudgeReply{
				Sound: []uint64{sound0, 50}, Done: []uint64{90, 20}, Nobody: 5, Lead: 50,
			})
			return actor.Reply{Kind: "echo", Tokens: toks, Line: 2}, nil
		},
	}
}
`
		so, se, elapsed, err := buildAndRunHedgeTimed(t, src, hosts)
		if err != nil {
			t.Fatalf("shared level deadline failed: %v\nstderr:\n%s", err, se)
		}
		// Depth 1: 3 voices + 1 judge = 4. Depth 2: 3 rounds * (2 fast voices + 1 judge) = 9. Total = 13.
		res, err := actor.DecodeResultsV1([]byte(so))
		if err != nil || len(res) != 13 {
			t.Fatalf("got %d trace entries (err=%v), want 13", len(res), err)
		}
		// Sequential 3 * 200ms would take >= 600ms; shared level deadline finishes around ~200ms.
		if elapsed >= 450*time.Millisecond {
			t.Fatalf("frontier rounds multiplied within deadline: elapsed=%v, want < 450ms", elapsed)
		}
	})
}
