package hunt

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitwasm"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/harness"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestGeneratedProgramsCompileAndUseTheirArguments(t *testing.T) {
	total, valid, varied := 0, 0, 0
	seen := map[string]bool{}
	for seed := range uint64(12) {
		g := newGen(harness.NewRNG(seed+1), false)
		for i := range 25 {
			u := g.unit(fmt.Sprintf("t%d", i))
			total++
			prog, err := compile(g.decls, u.text())
			if err != nil {
				continue
			}
			valid++
			for _, op := range u.constructs() {
				seen[op] = true
			}
			in := inputs{prog: prog, rng: g.r}
			var calls [][]eval.Value
			for range callsPerUnit {
				var args []eval.Value
				for _, p := range prog.LookupFunc(u.entry.name).Params {
					args = append(args, in.value(p.Type, 0))
				}
				calls = append(calls, args)
			}
			if !constant(prog, calls, u.entry.name) {
				varied++
			}
		}
	}
	if valid*10 < total*8 {
		t.Errorf("only %d of %d functions compile", valid, total)
	}
	if varied*4 < valid {
		t.Errorf("only %d of %d functions depend on their arguments", varied, valid)
	}
	if len(seen) < 100 {
		t.Errorf("only %d constructs generated", len(seen))
	}
}

// planted is a backend that reverses nothing: every function containing
// reverse returns a wrong value, or, when broken, spoils its whole program.
func planted(broken bool) func(*ir.Program, []harness.BatchCallCase, *harness.RunOptions) ([]harness.BatchCaseResult, error) {
	return func(prog *ir.Program, cases []harness.BatchCallCase, opts *harness.RunOptions) ([]harness.BatchCaseResult, error) {
		results, err := harness.RunDifferentialBatch(prog, cases, &harness.RunOptions{Targets: []harness.TargetKind{harness.TargetEval}})
		if err != nil {
			return nil, err
		}
		bad := func(name string) bool {
			raw, _ := json.Marshal(prog.LookupFunc(name))
			return strings.Contains(string(raw), `"seq_reverse"`)
		}
		spoiled := false
		for _, f := range prog.Functions {
			spoiled = spoiled || broken && bad(f.Name)
		}
		for i := range results {
			r := &results[i]
			got := r.Outcomes[0]
			got.Target = opts.Targets[1]
			switch {
			case spoiled:
				got = harness.TargetOutcome{Target: got.Target, Status: harness.OutcomeInfraError, Error: "exit status 1\nx.go:1:2: undefined: reverse12"}
				r.Matched = false
			case !broken && got.Status == harness.OutcomeOK && bad(r.Case.FnName):
				got.ValueJSON, r.Matched = "wrong", false
			}
			r.Outcomes = append(r.Outcomes, got)
		}
		return results, nil
	}
}

func TestRunReducesAPlantedFault(t *testing.T) {
	for _, broken := range []bool{false, true} {
		opts := Options{Seed: 7, Programs: 4, Run: harness.RunOptions{Targets: []harness.TargetKind{harness.TargetGo, harness.TargetJS}}, compare: planted(broken)}
		rep := Run(context.Background(), opts, func(string, ...any) {})
		if len(rep.Findings) == 0 {
			t.Fatalf("broken=%v: nothing found\n%s", broken, rep.Text())
		}
		for _, f := range rep.Findings {
			if !slices.Contains(f.Constructs, "seq-reverse") || len(f.Constructs) > 2 || strings.Count(f.Source, "\n") > 25 {
				t.Errorf("broken=%v: not reduced: %v\n%s", broken, f.Constructs, f.File())
			}
			if targets := len(f.Targets); !broken && targets != 2 {
				t.Errorf("the same wrong value on 2 targets was reported for %d", targets)
			}
			if _, _, _, err := harness.CompileFariSource("f.fari", []byte(f.File())); err != nil {
				t.Errorf("reduced source does not compile: %v\n%s", err, f.File())
			}
		}
		again := Run(context.Background(), opts, func(string, ...any) {})
		if !reflect.DeepEqual(rep, again) {
			t.Errorf("broken=%v: the same seed gave a different report", broken)
		}
	}
}

func TestSimplerValuesReachAnEnd(t *testing.T) {
	prog, err := compile([]string{"export record R\n  a: Int8\n  b: Seq<Utf8<0, 8>, 0, 4>\nend\n"},
		"export pure fn f(a: R, b: Map<UInt8, Option<Int64>, 3>, c: Float64, d: Set<Int32, 3>) -> Unit\n()\nend\n")
	if err != nil {
		t.Fatal(err)
	}
	in := inputs{prog: prog, rng: harness.NewRNG(3)}
	for range 50 {
		for _, p := range prog.LookupFunc("f").Params {
			v := in.value(p.Type, 0)
			for steps := 0; ; steps++ {
				next := simpler(v)
				if len(next) == 0 {
					break
				}
				if steps > 2000 {
					t.Fatalf("%s never ends", show(v))
				}
				v = pick(in.rng, next[:min(3, len(next))])
			}
		}
	}
}

func TestNormalKeepsTheCause(t *testing.T) {
	a := normal("go test failed: exit status 1\n# x\nhunt/hunt.go:9:1: cannot use f5Peek(v_1, \"a\") (value of type F5[int]) as F5[F5[int], x] value")
	b := normal("go test failed: exit status 1\n# x\nhunt/hunt.go:77:3: cannot use f5Peek(v_22, \"bc\") (value of type F5[F5[x]]) as F5[y] value")
	if a != b || !strings.Contains(a, "Peek") {
		t.Errorf("%q and %q", a, b)
	}
}

func TestSmallProgramsStayWithinWebAssembly(t *testing.T) {
	total, compiled := 0, 0
	seen := map[string]bool{}
	for seed := range uint64(12) {
		g := newGen(harness.NewRNG(seed+1), true)
		for i := range 25 {
			u := g.unit(fmt.Sprintf("t%d", i))
			prog, err := compile(g.decls, u.text())
			if err != nil {
				continue
			}
			total++
			if _, err := emitwasm.Emit(prog, emitwasm.Options{}); err != nil {
				if total-compiled < 5 {
					t.Logf("declined: %v\n%s", err, u.text())
				}
				continue
			}
			compiled++
			for _, op := range u.constructs() {
				seen[op] = true
			}
		}
	}
	if total < 200 || compiled*20 < total*19 {
		t.Errorf("only %d of %d functions compile to WebAssembly", compiled, total)
	}
	if len(seen) < 60 {
		t.Errorf("only %d constructs compiled", len(seen))
	}
}

func TestOnlyWebAssemblyChangesTheProgramsOfASeed(t *testing.T) {
	four := []harness.TargetKind{harness.TargetGo, harness.TargetPython, harness.TargetJS, harness.TargetOTP}
	for _, tc := range []struct {
		targets   []harness.TargetKind
		odd, even bool
	}{
		{four, false, false},
		{append(slices.Clone(four), harness.TargetWasm), false, true},
		{[]harness.TargetKind{harness.TargetEval, harness.TargetWasm}, true, true},
	} {
		h := &hunter{opts: Options{Run: harness.RunOptions{Targets: tc.targets}}}
		if odd, even := h.small(7), h.small(8); odd != tc.odd || even != tc.even {
			t.Errorf("%v: small is %v for odd seeds and %v for even ones", tc.targets, odd, even)
		}
	}
}
