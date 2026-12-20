package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

func requireOTP(t *testing.T) {
	t.Helper()
	required := os.Getenv("FARI_REQUIRE_OTP") == "1"
	for _, tool := range []string{"go", "erl", "erlc"} {
		if _, err := exec.LookPath(tool); err != nil {
			if required {
				t.Fatalf("missing required tool %s: %v", tool, err)
			}
			t.Skipf("skipping native differential test: missing %s", tool)
		}
	}
}

func TestSamplerDeterministic(t *testing.T) {
	s1 := newSampler(42)
	s2 := newSampler(42)
	for i := 0; i < 8; i++ {
		arm1, p1, tr1 := s1.generate()
		arm2, p2, tr2 := s2.generate()
		if arm1 != arm2 || p1.names != p2.names || tr1.Source != tr2.Source || tr1.Control != tr2.Control || tr1.Epoch != tr2.Epoch || !slices.Equal(tr1.Events, tr2.Events) {
			t.Fatalf("trial %d: non-deterministic sampler output", i)
		}
		seen := map[string]bool{"updated": true, "initial": true, "next_turn": true, "len": true}
		for _, name := range p1.names {
			if seen[name] {
				t.Fatalf("trial %d: duplicate or reserved binder %q", i, name)
			}
			seen[name] = true
			toks, diag := syntax.Lex(spec.NewSourceFile("", []byte(name)), spec.DefaultProfile())
			if diag.HasErrors() || len(toks) != 2 || toks[0].Kind != spec.TokIdentLower {
				t.Fatalf("trial %d: invalid lowercase identifier %q", i, name)
			}
		}
	}
}

func TestOriginalSweepReplay(t *testing.T) {
	// Computed with the original generator at 2992a41. This covers source,
	// canonical control, event order, and the adaptive sampler trajectory.
	h := sha256.New()
	summary, err := run(runConfig{
		generator: "v1", seed: 1, budget: 64,
		runNative: func(tr trial, _ []reply) (*finding, error) {
			return nil, json.NewEncoder(h).Encode(tr)
		},
	})
	if err != nil || summary.Finding != nil {
		t.Fatalf("replay: %v, %+v", err, summary.Finding)
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "91fce18168e8b117162daf064ccd4a3f45c7891cb10b5f29425bf940c2ad1a58" {
		t.Fatalf("seed 1 no longer reproduces the original sweep: %s", got)
	}
	if _, err := run(runConfig{generator: "unknown"}); err == nil {
		t.Fatal("unknown generator silently selected a different trajectory")
	}
}

func TestExpandedGenerator(t *testing.T) {
	// In v1, seed 10765 made the first helper's UInt parameter shadow len().
	s := newSampler(10765)
	seen := map[string]bool{}
	var visit func(expr)
	visit = func(e expr) {
		seen[e.op] = true
		for _, child := range e.kids {
			visit(child)
		}
	}
	for i := 0; i < 64; i++ {
		_, p, tr := s.generate()
		if _, f := checkReference(tr); f != nil {
			t.Fatalf("trial %d: %+v\n%s", i+1, f, tr.Source)
		}
		if slices.Contains(p.names[:], "len") || !slices.ContainsFunc(tr.Events, func(ev event) bool {
			return strings.IndexFunc(ev.Text, func(r rune) bool { return r > 127 }) >= 0
		}) {
			t.Fatalf("trial %d: reserved binder or missing Unicode probe", i+1)
		}
		visit(p.body)
	}
	for _, op := range []string{"guardAnd", "guardOr", "capture", "ordinal"} {
		if !seen[op] {
			t.Errorf("missing %s", op)
		}
	}
}

func TestIndependentOracleDetectsSharedError(t *testing.T) {
	p := program{names: canonical, body: expr{op: "==", left: "length", right: "2"}}
	tr := buildTrial(p, 7, []event{{Value: 99, Text: "é"}})
	if _, f := checkReference(tr); f != nil {
		t.Fatal(f)
	}
	// Simulate a shared byte-length error in both Fari spellings.
	tr.Source = strings.Replace(tr.Source, "== 2", "== 1", 1)
	tr.Control = tr.Source
	if _, f := checkReference(tr); f == nil || f.Stage != "oracle" || f.Turn != 1 {
		t.Fatalf("common-mode fault escaped: %+v", f)
	}
}

func TestReferenceAndControlMatch(t *testing.T) {
	p := program{
		names: [7]string{"choose", "prev", "ev", "ok", "cur", "st", "msg"},
		body: expr{
			op: "if",
			kids: []expr{
				{op: "match", left: "value", right: "42"},
				{left: "flag"},
				{
					op: "or",
					kids: []expr{
						{op: "and", kids: []expr{{op: ">=", left: "length", right: "2"}, {op: "<=", left: "old", right: "value"}}},
						{op: "not", kids: []expr{{op: "match", left: "old", right: "7"}}},
					},
				},
			},
		},
	}
	tr := buildTrial(p, 7, []event{
		{Value: 42, Flag: false, Text: "hello"},
		{Value: 42, Flag: true, Text: "hello"},
		{Value: 10, Flag: false, Text: "x"},
		{Value: 99, Flag: true, Text: "ok"},
	})
	want, f := checkReference(tr)
	if f != nil {
		t.Fatalf("unexpected reference/control finding: %+v\nsource:\n%s\ncontrol:\n%s", f, tr.Source, tr.Control)
	}
	if len(want) != len(tr.Events) {
		t.Fatalf("got %d replies, want %d", len(want), len(tr.Events))
	}
	if !hasBothDecisions(want) {
		t.Fatalf("expected both true and false decisions, got %v", want)
	}
}

func TestControlMismatchDetected(t *testing.T) {
	p := program{
		names: canonical,
		body:  expr{left: "flag"},
	}
	tr := trial{
		Source:  p.render(false),
		Control: strings.Replace(p.render(true), "return event0.flag", "return (not event0.flag)", 1),
		Epoch:   10,
		Events:  []event{{Value: 5, Flag: true, Text: "hi"}},
	}
	want, f := checkReference(tr)
	if len(want) != 1 || f == nil || f.Stage != "control" || f.Turn != 1 {
		t.Fatalf("expected control mismatch at turn 1, got want=%v finding=%+v", want, f)
	}
}

func TestAdvisoryBoundary(t *testing.T) {
	// Verify Cogito bandit updates (visits, mixed) depend solely on reference
	// interpreter outcomes and never observe native results.
	refOnly := func(tr trial) ([]reply, *finding) {
		// Deterministic reference replies based solely on tr.Events.
		out := make([]reply, len(tr.Events))
		cur := tr.Epoch
		for i, ev := range tr.Events {
			if ev.Flag && ev.Value%2 == 0 {
				cur = ev.Value
				out[i] = reply{Value: cur, Flag: true}
			} else {
				out[i] = reply{Value: cur, Flag: false}
			}
		}
		return out, nil
	}

	var nativeCalls int
	var seenSources []string
	res1, err := run(runConfig{
		seed:     3,
		budget:   10,
		checkRef: refOnly,
		runNative: func(tr trial, want []reply) (*finding, error) {
			nativeCalls++
			seenSources = append(seenSources, tr.Source)
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res1.Finding != nil || res1.Tested != 10 || nativeCalls != 10 {
		t.Fatalf("unexpected run result: %+v calls=%d", res1, nativeCalls)
	}

	// Independently replay the sampler updating strictly from reference replies.
	s := newSampler(3)
	for i := 0; i < 10; i++ {
		arm, _, tr := s.generate()
		if tr.Source != seenSources[i] {
			t.Fatalf("trial %d: generated source diverged from reference-only trajectory", i)
		}
		want, _ := refOnly(tr)
		s.visits[arm]++
		if hasBothDecisions(want) {
			s.mixed[arm]++
		}
	}
	if res1.Visits != s.visits || res1.Mixed != s.mixed {
		t.Fatalf("bandit state mismatch: got visits=%v mixed=%v, want visits=%v mixed=%v",
			res1.Visits, res1.Mixed, s.visits, s.mixed)
	}

	// Also verify with real checkReference on a clean trial (seed 5, trial 1).
	realRes, err := run(runConfig{
		seed:   5,
		budget: 1,
		runNative: func(tr trial, want []reply) (*finding, error) {
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if realRes.Finding != nil || realRes.Tested != 1 {
		t.Fatalf("expected clean real reference trial on seed 5 trial 1, got %+v", realRes)
	}
	totalVisits := realRes.Visits[0] + realRes.Visits[1] + realRes.Visits[2] + realRes.Visits[3]
	if totalVisits != 1 {
		t.Fatalf("expected 1 bandit visit from reference interpreter, got %v", realRes.Visits)
	}
}

func TestMinimizeAndWitnessBundle(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "witness")
	// Synthetic native fault: fail whenever an event has Flag==true.
	fault := func(tr trial, want []reply) (*finding, error) {
		for i, ev := range tr.Events {
			if ev.Flag && strings.Contains(tr.Source, "record State") {
				return &finding{
					Stage:  "reply",
					Detail: "synthetic divergence on flag=true",
					Turn:   i + 1,
				}, nil
			}
		}
		return nil, nil
	}
	var stdout, stderr bytes.Buffer
	res, err := run(runConfig{
		seed:      5,
		budget:    10,
		outDir:    outDir,
		runNative: fault,
		stdout:    &stdout,
		stderr:    &stderr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Finding == nil || res.Finding.Stage != "reply" {
		t.Fatalf("expected reply finding, got %+v", res)
	}
	if res.Witness != outDir {
		t.Fatalf("expected witness path %q, got %q", outDir, res.Witness)
	}

	for _, name := range []string{
		"summary.json",
		"original.fari",
		"control.fari",
		"original_trace.json",
		"minimized.fari",
		"minimized_control.fari",
		"minimized_trace.json",
		"minimized.go",
		"minimized.erl",
	} {
		b, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil || len(b) == 0 {
			t.Fatalf("expected non-empty witness file %s: err=%v len=%d", name, err, len(b))
		}
	}

	rawSummary, err := os.ReadFile(filepath.Join(outDir, "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta witnessSummary
	if err := json.Unmarshal(rawSummary, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Generator != currentGenerator || meta.ModelSHA256 != fmt.Sprintf("%x", sha256.Sum256(weights)) {
		t.Fatalf("incorrect replay metadata: %+v", meta)
	}
	if meta.MinimizedEvents != 1 {
		t.Fatalf("expected minimized events = 1, got %d (orig %d)", meta.MinimizedEvents, meta.OriginalEvents)
	}
	if meta.MinimizedFinding == nil || meta.MinimizedFinding.Stage != "reply" {
		t.Fatalf("unexpected minimized finding: %+v", meta.MinimizedFinding)
	}

	minSrc, err := os.ReadFile(filepath.Join(outDir, "minimized.fari"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(minSrc), "return event0.flag") {
		t.Fatalf("expected minimized body to shrink to canonical flag, got:\n%s", minSrc)
	}
	// Re-run minimized witness against fault to verify reproducibility.
	minCtrl, _ := os.ReadFile(filepath.Join(outDir, "minimized_control.fari"))
	minTraceRaw, _ := os.ReadFile(filepath.Join(outDir, "minimized_trace.json"))
	var minTrace struct {
		Epoch  uint64  `json:"epoch"`
		Events []event `json:"events"`
	}
	if err := json.Unmarshal(minTraceRaw, &minTrace); err != nil {
		t.Fatal(err)
	}
	reproTr := trial{
		Source:  string(minSrc),
		Control: string(minCtrl),
		Epoch:   minTrace.Epoch,
		Events:  minTrace.Events,
	}
	f, err := evaluateTrial(reproTr, fault)
	if err != nil || f == nil || f.Stage != "reply" {
		t.Fatalf("minimized witness did not reproduce: f=%+v err=%v", f, err)
	}
}

func TestMinimizePreservesBackendAndClass(t *testing.T) {
	p := program{names: canonical, body: expr{op: "not", kids: []expr{{left: "flag"}}}}
	tr := buildTrial(p, 1, []event{{Value: 1, Flag: true}})
	for _, tc := range []struct{ goText, otpText string }{
		{"1 true\n", "1 false\n"},  // OTP mismatch
		{"bad line\n", "1 true\n"}, // Go malformed reply
		{"", "1 true\n"},           // Go missing reply
	} {
		faults := func(tr trial, want []reply) (*finding, error) {
			if len(want) == 0 {
				return nil, nil
			}
			if strings.Contains(tr.Source, "not ") {
				return compare(want, "1 true\n", "1 false\n")
			}
			return compare(want, tc.goText, tc.otpText)
		}
		orig, err := evaluateTrial(tr, faults)
		if err != nil || orig == nil || orig.Backend != "go" || orig.Class != "mismatch" {
			t.Fatalf("expected Go mismatch: %+v, %v", orig, err)
		}
		_, reduced, f := minimize(p, tr, orig, faults)
		if !strings.Contains(reduced.Source, "not ") || f.Backend != "go" || f.Class != "mismatch" {
			t.Fatalf("minimizer switched failures: %+v -> %+v", orig, f)
		}
	}
}

func TestCompare(t *testing.T) {
	want := []reply{{Value: 10, Flag: true}, {Value: 10, Flag: false}}
	if f, err := compare(want, "10 true\n10 false\n", "10 true\n10 false\n"); err != nil || f != nil {
		t.Fatalf("expected match, got f=%+v err=%v", f, err)
	}
	if f, err := compare(nil, "", ""); err != nil || f != nil {
		t.Fatalf("expected empty match, got f=%+v err=%v", f, err)
	}
	if f, err := compare(want, "10 true\n99 false\n", "10 true\n10 false\n"); err != nil || f == nil || f.Stage != "reply" || f.Turn != 2 {
		t.Fatalf("expected turn 2 mismatch, got f=%+v err=%v", f, err)
	}
	if f, err := compare(want, "10 true\n", "10 true\n10 false\n"); err != nil || f == nil || f.Stage != "reply" {
		t.Fatalf("expected count mismatch finding, got f=%+v err=%v", f, err)
	}
	if f, err := compare(want, "10 true\nbad line\n", "10 true\n10 false\n"); err != nil || f == nil || f.Stage != "reply" {
		t.Fatalf("expected malformed line finding, got f=%+v err=%v", f, err)
	}
}

func TestNativeDifferential(t *testing.T) {
	requireOTP(t)
	p := program{
		names: canonical,
		body: expr{
			op: "if",
			kids: []expr{
				{op: "match", left: "value", right: "42"},
				{left: "flag"},
				{
					op: "or",
					kids: []expr{
						{op: "and", kids: []expr{{left: "flag"}, {op: ">=", left: "length", right: "2"}}},
						{op: "not", kids: []expr{{op: "<", left: "old", right: "value"}}},
					},
				},
			},
		},
	}
	tr := buildTrial(p, 7, []event{
		{Value: 42, Flag: false, Text: "hello"},
		{Value: 42, Flag: true, Text: "hello"},
		{Value: 99, Flag: true, Text: "ok"},
		{Value: 0, Flag: false, Text: ""},
		{Value: ^uint64(0), Flag: true, Text: "boundary"},
	})
	want, f := checkReference(tr)
	if f != nil {
		t.Fatalf("reference/control failed: %+v", f)
	}
	if !hasBothDecisions(want) {
		t.Fatalf("expected both true and false decisions in test trace, got %v", want)
	}
	f, err := native(tr, want)
	if err != nil {
		t.Fatalf("native execution error: %v", err)
	}
	if f != nil {
		t.Fatalf("unexpected native differential finding: %+v", f)
	}

	// Also verify native Go and OTP agree on a UTF-8 text match expression.
	textProg := program{
		names: canonical,
		body:  expr{op: "match", left: "text", right: `"hello"`},
	}
	textTr := buildTrial(textProg, 0, []event{
		{Value: 1, Flag: false, Text: "hello"},
		{Value: 2, Flag: true, Text: "world"},
		{Value: 3, Flag: false, Text: ""},
	})
	textWant, err := interpret(textTr.Source, textTr.Epoch, textTr.Events)
	if err != nil {
		t.Fatalf("interpret text match: %v", err)
	}
	if f, err := native(textTr, textWant); err != nil || f != nil {
		t.Fatalf("native text match failed: f=%+v err=%v", f, err)
	}
}

func TestStorageErrorsAreNotCounterexamples(t *testing.T) {
	for _, msg := range []string{"go: mapping output file failed: disk quota exceeded", "erlc: error writing file: No space left on device"} {
		if !isInfraErr(fmt.Errorf("compile: %s", msg)) {
			t.Fatal(msg)
		}
	}
	if isInfraErr(fmt.Errorf("sample.go: unexpected token")) {
		t.Fatal("compiler failure suppressed")
	}
}
