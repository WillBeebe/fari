package harness

import (
	"os"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func runStepCase(t *testing.T, path, source, fn string) *DifferentialResult {
	t.Helper()
	compiled, diags := frontend.Compile(path, []byte(source))
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	opts := &RunOptions{Targets: []TargetKind{TargetEval, TargetGo, TargetOTP}}
	result, err := RunDifferentialCall(compiled.Program, fn, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Outcomes) != 3 {
		t.Fatalf("missing outcomes: %+v", result.Outcomes)
	}
	return result
}

// The call and the literal cost one step each in the evaluator. Generated
// targets have no aggregate evaluator meter. Keep that discrepancy visible.
func TestEvaluatorStepContract(t *testing.T) {
	const path = "testdata/step.fari"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tight := runStepCase(t, path, string(src), "available")
	ref := tight.Outcomes[0]
	if tight.Matched || tight.Repro == nil || ref.Status != OutcomeTrap || ref.TrapCode != "F5-EVAL-STEPS" || !strings.HasPrefix(ref.Error, "E-BUDGET") {
		t.Fatalf("expected a reproducible evaluator budget failure: %+v", tight)
	}
	exact := runStepCase(t, path, strings.Replace(string(src), "max_loop_steps 1", "max_loop_steps 2", 1), "available")
	if !exact.Matched || exact.Outcomes[0].Status != OutcomeOK || !sameValue(t, exact.EvalValue, eval.BoolVal(true)) {
		t.Fatalf("expected true at exactly two steps: %+v", exact)
	}
	for _, got := range tight.Outcomes[1:] {
		if reason := compareOutcomes(exact.Outcomes[0], got); reason != "" {
			t.Error(reason)
		}
	}
	wrong := exact.Outcomes[1]
	wrong.CanonicalDigest = "deliberately divergent"
	if compareOutcomes(exact.Outcomes[0], wrong) == "" {
		t.Error("accepted a divergent target")
	}
}

func TestEvaluatorStepsCannotMatchBounds(t *testing.T) {
	const src = `fari 5
export application slice_limit
profile name "small" max_loop_steps 1 max_alloc_bytes 4096 max_call_depth 8

export pure fn inverted() -> Utf8<0, 12>
    let start: UInt64 = 1u64
    str_scalar_slice("a", start, 0u64)
end
`
	// Evaluation stops before the slice. Generated targets reach the inverted
	// range. Reporting F5-BOUND for all three would give a false match.
	tight := runStepCase(t, "slice_limit.fari", src, "inverted")
	if tight.Matched || tight.Repro == nil || tight.Outcomes[0].TrapCode != "F5-EVAL-STEPS" {
		t.Fatalf("expected distinct traps: %+v", tight)
	}
	for _, o := range tight.Outcomes[1:] {
		if o.Status != OutcomeTrap || o.TrapCode != "F5-BOUND" {
			t.Fatalf("expected inverted range trap: %+v", o)
		}
	}
	normal := runStepCase(t, "slice_limit.fari", strings.Replace(src, "max_loop_steps 1", "max_loop_steps 64", 1), "inverted")
	if !normal.Matched || normal.Outcomes[0].TrapCode != "F5-BOUND" {
		t.Fatalf("expected actual bounds parity: %+v", normal)
	}
}

func TestStaticLoopLimit(t *testing.T) {
	const src = `fari 5
export application loop_limit
profile name "bounded" max_loop_steps 3 max_alloc_bytes 4096 max_call_depth 8

export pure fn count() -> Int64
    repeat max_iters 4 with i: Int64 = 0
        if i >= 3 then
            break i
        end
        continue(i + 1)
    end
end
`
	_, diags := frontend.Compile("loop_limit.fari", []byte(src))
	if !diags.HasCode(ir.ErrBound) {
		t.Fatalf("expected over-limit loop rejection, got %v", diags)
	}
	result := runStepCase(t, "loop_limit.fari", strings.Replace(src, "max_loop_steps 3", "max_loop_steps 128", 1), "count")
	if !result.Matched || result.Outcomes[0].Status != OutcomeOK || !sameValue(t, result.EvalValue, eval.Int64Val(3)) {
		t.Fatalf("bounded loop disagreed with expected count: %+v", result)
	}
}
