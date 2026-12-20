package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

type reply struct {
	Value uint64 `json:"value"`
	Flag  bool   `json:"flag"`
}

type runConfig struct {
	generator string
	seed      uint64
	budget    int
	outDir    string
	checkRef  func(trial) ([]reply, *finding)
	runNative func(trial, []reply) (*finding, error)
	stdout    io.Writer
	stderr    io.Writer
}

type runSummary struct {
	Generator   string   `json:"generator"`
	ModelSHA256 string   `json:"model_sha256"`
	Seed        uint64   `json:"seed"`
	Budget      int      `json:"budget"`
	Tested      int      `json:"tested"`
	Turns       int      `json:"turns"`
	Visits      [4]int   `json:"visits"`
	Mixed       [4]int   `json:"mixed"`
	Finding     *finding `json:"finding,omitempty"`
	Witness     string   `json:"witness,omitempty"`
}

type witnessSummary struct {
	Generator        string   `json:"generator"`
	ModelSHA256      string   `json:"model_sha256"`
	Seed             uint64   `json:"seed"`
	Budget           int      `json:"budget"`
	Trial            int      `json:"trial"`
	Arm              int      `json:"arm"`
	OriginalEvents   int      `json:"original_events"`
	MinimizedEvents  int      `json:"minimized_events"`
	OriginalFinding  *finding `json:"original_finding"`
	MinimizedFinding *finding `json:"minimized_finding"`
	Visits           [4]int   `json:"visits"`
	Mixed            [4]int   `json:"mixed"`
}

func main() {
	var seed uint64
	var budget int
	var outDir string
	generator := flag.String("generator", currentGenerator, "generator version (v1 for the original sweep, v2 for expanded coverage)")
	flag.Uint64Var(&seed, "seed", 1, "unsigned decimal seed for Cogito program synthesis")
	flag.IntVar(&budget, "budget", 16, "number of programs to check")
	flag.StringVar(&outDir, "out", "", "directory to write reproducible witness bundle on failure")
	flag.Parse()

	if budget <= 0 {
		fmt.Fprintf(os.Stderr, "faridiff: -budget must be positive, got %d\n", budget)
		os.Exit(2)
	}

	summary, err := run(runConfig{
		generator: *generator,
		seed:      seed,
		budget:    budget,
		outDir:    outDir,
		runNative: native,
		stdout:    os.Stdout,
		stderr:    os.Stderr,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "faridiff: %v\n", err)
		os.Exit(1)
	}
	if summary.Finding != nil {
		os.Exit(1)
	}
}

func interpret(src string, epoch uint64, events []event) ([]reply, error) {
	mod, err := fari4.CheckWithProfile([]byte(src), "sample.fari", spec.DefaultProfile())
	if err != nil {
		return nil, err
	}
	call := func(fn string, args ...interp.Value) (interp.Value, error) {
		res, err := interp.Eval(mod, fn, args, interp.DefaultConfig())
		if err != nil {
			return interp.Value{}, fmt.Errorf("interpret %s: %w", fn, err)
		}
		return res.Value, nil
	}
	state, err := call("initial", interp.UintVal(epoch))
	if err != nil {
		return nil, err
	}
	out := make([]reply, 0, len(events))
	for _, ev := range events {
		e := interp.RecordVal(map[string]interp.Value{
			"value": interp.UintVal(ev.Value),
			"flag":  interp.BoolVal(ev.Flag),
			"text":  interp.StringVal(ev.Text),
		})
		step, err := call("next_turn", state, e)
		if err != nil {
			return nil, err
		}
		state = step.Fields["state"]
		rep := step.Fields["reply"].Fields
		out = append(out, reply{
			Value: rep["value"].Uint,
			Flag:  rep["flag"].Bool,
		})
	}
	return out, nil
}

func referenceFailure(stage string, err error) *finding {
	class := "check"
	cause := err
	if wrapped := errors.Unwrap(err); wrapped != nil {
		class = "evaluation"
		cause = wrapped
	}
	if code, ok := spec.DiagCodeOf(cause); ok {
		class += "/" + string(code)
	}
	return &finding{Stage: stage, Backend: "interpreter", Class: class, Detail: err.Error()}
}

func hasBothDecisions(replies []reply) bool {
	var seenTrue, seenFalse bool
	for _, r := range replies {
		if r.Flag {
			seenTrue = true
		} else {
			seenFalse = true
		}
		if seenTrue && seenFalse {
			return true
		}
	}
	return false
}

// checkReference evaluates Source and Control in the reference interpreter.
// It returns Source replies whenever Source succeeds so Cogito's bandit
// updates observe only reference-interpreter behavior, never native results.
func checkReference(t trial) ([]reply, *finding) {
	want, err := interpret(t.Source, t.Epoch, t.Events)
	if err != nil {
		return nil, referenceFailure("interp", err)
	}
	ctrl, err := interpret(t.Control, t.Epoch, t.Events)
	if err != nil {
		return want, referenceFailure("control", err)
	}
	for i, r := range want {
		if r != ctrl[i] {
			return want, &finding{
				Stage: "control", Backend: "interpreter", Class: "mismatch",
				Detail: fmt.Sprintf("source %v, control %v", r, ctrl[i]),
				Turn:   i + 1,
			}
		}
		if t.expected != nil && r != t.expected[i] {
			return want, &finding{
				Stage: "oracle", Backend: "interpreter", Class: "mismatch",
				Detail: fmt.Sprintf("source and control %v, independent evaluation %v", r, t.expected[i]),
				Turn:   i + 1,
			}
		}
	}
	return want, nil
}

func evaluateTrial(t trial, runNative func(trial, []reply) (*finding, error)) (*finding, error) {
	want, f := checkReference(t)
	if f != nil {
		return f, nil
	}
	return runNative(t, want)
}

func run(cfg runConfig) (runSummary, error) {
	if cfg.generator == "" {
		cfg.generator = currentGenerator
	}
	if cfg.generator != "v1" && cfg.generator != currentGenerator {
		return runSummary{}, fmt.Errorf("unsupported generator %q", cfg.generator)
	}
	if cfg.checkRef == nil {
		cfg.checkRef = checkReference
	}
	if cfg.runNative == nil {
		cfg.runNative = native
	}
	if cfg.stdout == nil {
		cfg.stdout = io.Discard
	}
	if cfg.stderr == nil {
		cfg.stderr = io.Discard
	}
	s := newSampler(cfg.seed)
	s.generator = cfg.generator
	summary := runSummary{
		Generator:   cfg.generator,
		ModelSHA256: fmt.Sprintf("%x", sha256.Sum256(weights)),
		Seed:        cfg.seed,
		Budget:      cfg.budget,
	}
	for i := 1; i <= cfg.budget; i++ {
		arm, prog, tr := s.generate()
		want, f := cfg.checkRef(tr)
		// Advisory boundary: Cogito updates strictly from the reference
		// interpreter's decisions. Native results never enter s.visits/s.mixed.
		if want != nil {
			s.visits[arm]++
			if hasBothDecisions(want) {
				s.mixed[arm]++
			}
		}
		if f == nil {
			var err error
			f, err = cfg.runNative(tr, want)
			if err != nil {
				return summary, fmt.Errorf("trial %d: %w", i, err)
			}
		}
		summary.Tested = i
		summary.Turns += len(tr.Events)
		summary.Visits = s.visits
		summary.Mixed = s.mixed
		if f != nil {
			summary.Finding = f
			_, minTr, minF := minimize(prog, tr, f, cfg.runNative)
			if cfg.outDir != "" {
				meta := witnessSummary{
					Generator:        summary.Generator,
					ModelSHA256:      summary.ModelSHA256,
					Seed:             cfg.seed,
					Budget:           cfg.budget,
					Trial:            i,
					Arm:              arm,
					OriginalEvents:   len(tr.Events),
					MinimizedEvents:  len(minTr.Events),
					OriginalFinding:  f,
					MinimizedFinding: minF,
					Visits:           s.visits,
					Mixed:            s.mixed,
				}
				if err := writeWitness(cfg.outDir, meta, tr, minTr); err != nil {
					return summary, fmt.Errorf("write witness: %w", err)
				}
				summary.Witness = cfg.outDir
			}
			fmt.Fprintf(cfg.stderr, "faridiff: FAILED seed=%d trial=%d/%d generator=%s model_sha256=%s stage=%s backend=%s class=%s turn=%d detail=%s\n",
				cfg.seed, i, cfg.budget, summary.Generator, summary.ModelSHA256, f.Stage, f.Backend, f.Class, f.Turn, f.Detail)
			if cfg.outDir != "" {
				fmt.Fprintf(cfg.stderr, "faridiff: witness written to %s (minimized stage=%s events=%d->%d)\n",
					cfg.outDir, minF.Stage, len(tr.Events), len(minTr.Events))
			}
			return summary, nil
		}
	}
	fmt.Fprintf(cfg.stdout, "faridiff: PASS seed=%d programs=%d turns=%d visits=%v mixed=%v generator=%s model_sha256=%s\n",
		summary.Seed, summary.Tested, summary.Turns, summary.Visits, summary.Mixed, summary.Generator, summary.ModelSHA256)
	return summary, nil
}

func exprSize(e expr) int {
	n := 1
	for _, k := range e.kids {
		n += exprSize(k)
	}
	return n
}

func exprCandidates(e expr) []expr {
	var out []expr
	// Try direct children first (largest reduction).
	out = append(out, e.kids...)
	// Try simplest leaf if not already flag.
	if e.op != "" || e.left != "flag" {
		out = append(out, expr{left: "flag"})
	}
	// Try shrinking each child recursively.
	for i, k := range e.kids {
		for _, sub := range exprCandidates(k) {
			nextKids := slices.Clone(e.kids)
			nextKids[i] = sub
			next := e
			next.kids = nextKids
			out = append(out, next)
		}
	}
	return out
}

func buildTrial(p program, epoch uint64, events []event) trial {
	return trial{
		Source:   p.render(false),
		Control:  p.render(true),
		Epoch:    epoch,
		Events:   slices.Clone(events),
		expected: p.body.replies(epoch, events),
	}
}

func minimize(origProg program, origTr trial, origF *finding, runNative func(trial, []reply) (*finding, error)) (program, trial, *finding) {
	bestProg := origProg
	bestTr := origTr
	bestF := origF

	check := func(p program, epoch uint64, events []event) (trial, *finding, bool) {
		cand := buildTrial(p, epoch, events)
		f, err := evaluateTrial(cand, runNative)
		if err != nil || !origF.sameFailure(f) {
			return trial{}, nil, false
		}
		return cand, f, true
	}

	// 1. Shrink expression tree until fixpoint.
	for {
		improved := false
		for _, candBody := range exprCandidates(bestProg.body) {
			if exprSize(candBody) > exprSize(bestProg.body) {
				continue
			}
			if exprSize(candBody) == exprSize(bestProg.body) && candBody.op == bestProg.body.op && candBody.left == bestProg.body.left && candBody.right == bestProg.body.right {
				continue
			}
			p := bestProg
			p.body = candBody
			if candTr, f, ok := check(p, bestTr.Epoch, bestTr.Events); ok {
				bestProg = p
				bestTr = candTr
				bestF = f
				improved = true
				break
			}
		}
		if !improved {
			break
		}
	}

	// 2. Canonicalize binder names one by one so any offending identifier stands out.
	for i := range bestProg.names {
		if bestProg.names[i] == canonical[i] {
			continue
		}
		if slices.Contains(bestProg.names[:], canonical[i]) {
			continue
		}
		p := bestProg
		p.names[i] = canonical[i]
		if candTr, f, ok := check(p, bestTr.Epoch, bestTr.Events); ok {
			bestProg = p
			bestTr = candTr
			bestF = f
		}
	}

	// 3. Zero epoch if irrelevant.
	if bestTr.Epoch != 0 {
		if candTr, f, ok := check(bestProg, 0, bestTr.Events); ok {
			bestTr = candTr
			bestF = f
		}
	}

	// 4. Shrink events list.
	if bestF.Turn > 0 && bestF.Turn < len(bestTr.Events) {
		if candTr, f, ok := check(bestProg, bestTr.Epoch, bestTr.Events[:bestF.Turn]); ok {
			bestTr = candTr
			bestF = f
		}
	}
	if len(bestTr.Events) > 0 {
		// Try empty event list directly (for emit/compile failures).
		if candTr, f, ok := check(bestProg, bestTr.Epoch, []event{}); ok {
			bestTr = candTr
			bestF = f
		}
	}
	for len(bestTr.Events) > 1 {
		improved := false
		// Try keeping just the last event first.
		if candTr, f, ok := check(bestProg, bestTr.Epoch, []event{bestTr.Events[len(bestTr.Events)-1]}); ok {
			bestTr = candTr
			bestF = f
			break
		}
		for i := 0; i < len(bestTr.Events); i++ {
			reduced := make([]event, 0, len(bestTr.Events)-1)
			reduced = append(reduced, bestTr.Events[:i]...)
			reduced = append(reduced, bestTr.Events[i+1:]...)
			if candTr, f, ok := check(bestProg, bestTr.Epoch, reduced); ok {
				bestTr = candTr
				bestF = f
				improved = true
				break
			}
		}
		if !improved {
			break
		}
	}

	return bestProg, bestTr, bestF
}

func writeWitness(outDir string, meta witnessSummary, orig, min trial) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	summaryBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	summaryBytes = append(summaryBytes, '\n')
	origTrace, err := marshalTrace(orig.Epoch, orig.Events)
	if err != nil {
		return err
	}
	minTrace, err := marshalTrace(min.Epoch, min.Events)
	if err != nil {
		return err
	}
	files := map[string][]byte{
		"summary.json":           summaryBytes,
		"original.fari":          []byte(orig.Source),
		"control.fari":           []byte(orig.Control),
		"original_trace.json":    append(origTrace, '\n'),
		"minimized.fari":         []byte(min.Source),
		"minimized_control.fari": []byte(min.Control),
		"minimized_trace.json":   append(minTrace, '\n'),
	}
	if goSrc, err := fari4.CompileAsyncGo([]byte(min.Source), "sample"); err == nil {
		files["minimized.go"] = goSrc
	}
	if erlSrc, err := fari4.CompileAsyncErlang([]byte(min.Source), "sample"); err == nil {
		files["minimized.erl"] = erlSrc
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(outDir, name), content, 0o644); err != nil {
			return err
		}
	}
	return nil
}
