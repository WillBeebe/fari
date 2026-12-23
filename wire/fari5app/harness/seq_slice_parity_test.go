package harness

import (
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// TestSeqSliceParityAll5Targets pins one seq_slice contract across eval, go, python, js and otp:
//   - indices past the end are clamped to the length, however large they are;
//   - an inverted range is a bounds failure, even when both indices are past the end;
//   - a Result output is Err when the slice is longer than Max or shorter than Min.
//
// A bounds failure is Err for a Result output and an F5-BOUND trap for a plain one.
func TestSeqSliceParityAll5Targets(t *testing.T) {
	sp := testSpan("seq_slice.fari", 1, 1)
	i64, u64 := ir.TInt64(), ir.TUInt64()
	seq4 := ir.TSeq(i64, 0, 4)
	checked := ir.TResult(ir.TSeq(i64, 1, 2), ir.TUnit())

	slice := func(out *ir.Type, start, end *ir.Expr) *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice,
			Target: ir.EVar("s", seq4, sp), Args: []*ir.Expr{start, end},
			Type: out, Span: sp,
		}
	}
	seqParam := ir.ParamDecl{Name: "s", Type: seq4, Span: sp}
	rangeParams := []ir.ParamDecl{seqParam, {Name: "a", Type: u64, Span: sp}, {Name: "b", Type: u64, Span: sp}}
	a, b := ir.EVar("a", u64, sp), ir.EVar("b", u64, sp)

	prog := ir.NewProgram("seq_slice_app")
	prog.Source = ir.NewSourceFile("seq_slice.fari", []byte("fari 5\nexport application seq_slice_app\n"))
	prog.Functions = []ir.FuncDecl{
		{Name: "plain", Export: true, Params: rangeParams, Return: seq4, Body: slice(seq4, a, b), Span: sp},
		{Name: "checked", Export: true, Params: rangeParams, Return: checked, Body: slice(checked, a, b), Span: sp},
		// The shape used to keep a bounded log: a constant window over a list that may be shorter.
		{Name: "window", Export: true, Params: []ir.ParamDecl{seqParam}, Return: seq4,
			Body: slice(seq4, ir.EUInt(1, u64, sp), ir.EUInt(4, u64, sp)), Span: sp},
	}

	seq := func(vs ...int64) eval.Value {
		elems := make([]eval.Value, len(vs))
		for i, v := range vs {
			elems[i] = eval.Int64Val(v)
		}
		return eval.SeqVal(4, elems...)
	}
	call := func(name, fn string, s eval.Value, rng ...uint64) BatchCallCase {
		args := []eval.Value{s}
		for _, v := range rng {
			args = append(args, eval.UInt64Val(v))
		}
		return BatchCallCase{Name: name, FnName: fn, Args: args, Span: sp}
	}
	ok := func(vs ...int64) eval.Value { return eval.ResultOk(seq(vs...)) }
	bad := eval.ResultErr(eval.UnitVal())
	const boundTrap = "F5-BOUND"

	tests := []struct {
		call BatchCallCase
		want any // an eval.Value, or the trap code as a string
	}{
		{call("plain_inside", "plain", seq(10, 20, 30, 40), 1, 3), seq(20, 30)},
		{call("plain_empty_range", "plain", seq(10, 20), 1, 1), seq()},
		{call("plain_end_past_len", "plain", seq(10, 20, 30), 1, 99), seq(20, 30)},
		{call("plain_both_past_len", "plain", seq(10, 20), 5, 10), seq()},
		{call("plain_end_above_2_53", "plain", seq(10, 20), 0, 1<<53+1), seq(10, 20)},
		{call("plain_end_above_int64", "plain", seq(10, 20), 0, math.MaxUint64), seq(10, 20)},
		{call("plain_both_above_int64", "plain", seq(10, 20), math.MaxUint64-1, math.MaxUint64), seq()},
		{call("plain_inverted", "plain", seq(10, 20, 30), 3, 1), boundTrap},
		{call("plain_inverted_past_len", "plain", seq(10, 20), 9, 5), boundTrap},
		{call("plain_inverted_above_2_53", "plain", seq(10, 20), 1<<53+1, 1<<53), boundTrap},

		{call("checked_inside", "checked", seq(10, 20, 30, 40), 1, 3), ok(20, 30)},
		{call("checked_end_past_len", "checked", seq(10, 20, 30), 1, 99), ok(20, 30)},
		{call("checked_over_max", "checked", seq(10, 20, 30, 40), 0, 3), bad},
		{call("checked_under_min", "checked", seq(10, 20), 1, 1), bad},
		{call("checked_under_min_after_clamp", "checked", seq(10, 20), 5, 10), bad},
		{call("checked_inverted", "checked", seq(10, 20, 30), 3, 1), bad},
		{call("checked_inverted_past_len", "checked", seq(10, 20), 9, 5), bad},

		{call("window_full", "window", seq(10, 20, 30, 40)), seq(20, 30, 40)},
		{call("window_short", "window", seq(10, 20)), seq(20)},
		{call("window_empty", "window", seq()), seq()},
	}
	cases := make([]BatchCallCase, len(tests))
	for i, tc := range tests {
		cases[i] = tc.call
	}
	results, err := RunDifferentialBatch(prog, cases, &RunOptions{Targets: AllSupportedTargets()})
	if err != nil {
		t.Fatalf("RunDifferentialBatch(seq_slice): %v", err)
	}
	if len(results) != len(tests) {
		t.Fatalf("expected %d results, got %d", len(tests), len(results))
	}
	for i, tc := range tests {
		t.Run(tc.call.Name, func(t *testing.T) { checkParity(t, results[i], tc.want) })
	}
}

func sameValue(t *testing.T, got, want eval.Value) bool {
	t.Helper()
	same, err := eval.EqualValue(got, want)
	if err != nil {
		t.Fatalf("compare %+v with %+v: %v", got, want, err)
	}
	return same
}
