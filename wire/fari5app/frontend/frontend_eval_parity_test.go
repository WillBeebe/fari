package frontend_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestFrontendConcurrentOwnershipEvalParity(t *testing.T) {
	const src = `fari 5
export application concurrent_eval_parity

effect e
    kind await
    request Int64
    result Int64
    capability "e"
    max_calls 8
    max_request_bytes 32
    max_result_bytes 32
    deadline 500 ms
    delivery at_least_once_idempotent
    idempotent true
end

export fn single_race_mixed_if(c: Bool, x: Int64) -> Int64 ! {await, e}
    let tk: Ticket<e, Int64> = request e(x)
    let r: Int64 = race
        only -> do
            if c then
                cancel(tk)
                return 10i64
            end
            20i64
        end
    end
    cancel(tk)
    r
end

export fn single_quorum_both_arms(c: Bool, x: Int64) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await, e}
    let tk: Ticket<e, Int64> = request e(x)
    quorum 1
        only -> do
            if c then
                cancel(tk)
                return Ok([11i64])
            else
                cancel(tk)
                22i64
            end
        end
    end
end

export fn multi_race_local_mixed_and_roundtrip(c: Bool, x: Int64) -> Int64 ! {await, e}
    race
        a -> do
            let mut loc: Ticket<e, Int64> = request e(x)
            cancel(loc)
            loc = request e(x + 1i64)
            if c then
                cancel(loc)
                return 10i64
            end
            cancel(loc)
            20i64
        end
        b -> 30i64
    end
end

export fn single_quorum_roundtrip(x: Int64) -> Seq<Unit, 1, 1> ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    let q: Seq<Unit, 1, 1> = quorum 1
        only -> do
            cancel(tk)
            tk = request e(x + 1i64)
            ()
        end
    end
    cancel(tk)
    q
end
`

	compiled, diags := frontend.Compile("concurrent_eval_parity.fari", []byte(src))
	if diags.HasErrors() || compiled == nil || compiled.Program == nil {
		t.Fatalf("compile failed: %v", diags)
	}
	prog := compiled.Program

	evalOpts := func() *eval.EvalOptions {
		return &eval.EvalOptions{
			Capabilities: map[string]bool{"e": true},
			EffectStub: func(req eval.EffectRequest) (eval.Value, error) {
				return eval.Int64Val(req.Request.IntVal), nil
			},
		}
	}

	assertExactOnceCancels := func(t *testing.T, events []eval.OrchestrationEvent, wantTickets int) {
		t.Helper()
		counts := make(map[string]int)
		for _, ev := range events {
			if ev.Kind == "cancel" {
				counts[ev.Branch]++
			}
		}
		if len(counts) != wantTickets {
			t.Fatalf("expected %d distinct cancelled ticket(s), got %d (%v)", wantTickets, len(counts), counts)
		}
		for tid, n := range counts {
			if n != 1 {
				t.Fatalf("ticket %q cancelled %d times, want exactly 1", tid, n)
			}
		}
	}

	t.Run("single_race_mixed_if_true_exits_without_post_cancel", func(t *testing.T) {
		res, err := eval.EvalFunc(prog, "single_race_mixed_if", []eval.Value{eval.BoolVal(true), eval.Int64Val(1)}, evalOpts())
		if err != nil {
			t.Fatalf("EvalFunc failed: %v", err)
		}
		if res.Value.Kind != eval.ValInt || res.Value.IntVal != 10 {
			t.Fatalf("got %v, want 10", res.Value)
		}
		assertExactOnceCancels(t, res.Events, 1)
	})

	t.Run("single_race_mixed_if_false_runs_post_cancel_once", func(t *testing.T) {
		res, err := eval.EvalFunc(prog, "single_race_mixed_if", []eval.Value{eval.BoolVal(false), eval.Int64Val(1)}, evalOpts())
		if err != nil {
			t.Fatalf("EvalFunc failed: %v", err)
		}
		if res.Value.Kind != eval.ValInt || res.Value.IntVal != 20 {
			t.Fatalf("got %v, want 20", res.Value)
		}
		assertExactOnceCancels(t, res.Events, 1)
	})

	t.Run("single_quorum_both_arms_true_catches_return_into_err_once", func(t *testing.T) {
		res, err := eval.EvalFunc(prog, "single_quorum_both_arms", []eval.Value{eval.BoolVal(true), eval.Int64Val(1)}, evalOpts())
		if err != nil {
			t.Fatalf("EvalFunc failed: %v", err)
		}
		if res.Value.Kind != eval.ValResult || res.Value.IsOk {
			t.Fatalf("expected Result::Err when single-branch quorum catches return, got %v", res.Value)
		}
		assertExactOnceCancels(t, res.Events, 1)
	})

	t.Run("single_quorum_both_arms_false_returns_ok_once", func(t *testing.T) {
		res, err := eval.EvalFunc(prog, "single_quorum_both_arms", []eval.Value{eval.BoolVal(false), eval.Int64Val(1)}, evalOpts())
		if err != nil {
			t.Fatalf("EvalFunc failed: %v", err)
		}
		if res.Value.Kind != eval.ValResult || !res.Value.IsOk || res.Value.Inner == nil || len(res.Value.Inner.Elems) != 1 || res.Value.Inner.Elems[0].IntVal != 22 {
			t.Fatalf("expected Result::Ok([22]), got %v", res.Value)
		}
		assertExactOnceCancels(t, res.Events, 1)
	})

	t.Run("multi_race_local_mixed_and_roundtrip_both_paths", func(t *testing.T) {
		// When c=true, branch a cancels loc#1, reassigns loc#2, cancels loc#2, returns (caught by race), and branch b wins with 30.
		resTrue, err := eval.EvalFunc(prog, "multi_race_local_mixed_and_roundtrip", []eval.Value{eval.BoolVal(true), eval.Int64Val(5)}, evalOpts())
		if err != nil {
			t.Fatalf("EvalFunc(true) failed: %v", err)
		}
		if resTrue.Value.Kind != eval.ValInt || resTrue.Value.IntVal != 30 {
			t.Fatalf("c=true: got %v, want 30", resTrue.Value)
		}
		assertExactOnceCancels(t, resTrue.Events, 2)

		// When c=false, branch a cancels loc#1, reassigns loc#2, cancels loc#2, and wins with 20.
		resFalse, err := eval.EvalFunc(prog, "multi_race_local_mixed_and_roundtrip", []eval.Value{eval.BoolVal(false), eval.Int64Val(5)}, evalOpts())
		if err != nil {
			t.Fatalf("EvalFunc(false) failed: %v", err)
		}
		if resFalse.Value.Kind != eval.ValInt || resFalse.Value.IntVal != 20 {
			t.Fatalf("c=false: got %v, want 20", resFalse.Value)
		}
		assertExactOnceCancels(t, resFalse.Events, 2)
	})

	t.Run("single_quorum_roundtrip_cancels_both_tickets_once", func(t *testing.T) {
		res, err := eval.EvalFunc(prog, "single_quorum_roundtrip", []eval.Value{eval.Int64Val(7)}, evalOpts())
		if err != nil {
			t.Fatalf("EvalFunc failed: %v", err)
		}
		if res.Value.Kind != eval.ValSeq || len(res.Value.Elems) != 1 {
			t.Fatalf("expected 1-element Seq<Unit>, got %v", res.Value)
		}
		assertExactOnceCancels(t, res.Events, 2)
	})

	t.Run("eval_refuses_unsound_holes_1_2_3_programs", func(t *testing.T) {
		// Lowering without verification (Parse+Lower) produces raw IR; EvalFunc's built-in ir.Verify gate must reject all 3 holes.
		badCases := []struct {
			name string
			fn   string
			src  string
		}{
			{
				name: "hole1_all_div_match_affine",
				fn:   "bad",
				src: `fari 5
export application hole1_bad
fn use_af(a: affine Int64) -> Int64
    a
end
export fn bad(c: Bool, af: affine Int64) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await}
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> match c
            true -> do
                let _ = use_af(af)
                return Ok([1i64])
            end
            false -> do
                return Ok([2i64])
            end
        end
    end
    let _ = use_af(af)
    q
end
`,
			},
			{
				name: "hole2_quorum_mixed_if_linear",
				fn:   "bad",
				src: `fari 5
export application hole2_bad
effect e
    kind await
    request Int64
    result Int64
    capability "e"
    max_calls 4
    max_request_bytes 32
    max_result_bytes 32
    deadline 500 ms
    delivery at_least_once_idempotent
    idempotent true
end
export fn bad(c: Bool, x: Int64) -> Result<Seq<Int64, 1, 1>, Utf8<0, 32>> ! {await, e}
    let tk: Ticket<e, Int64> = request e(x)
    let q: Result<Seq<Int64, 1, 1>, Utf8<0, 32>> = quorum 1
        only -> do
            if c then
                cancel(tk)
                return Ok([1i64])
            end
            2i64
        end
    end
    cancel(tk)
    q
end
`,
			},
			{
				name: "hole3_multi_race_roundtrip_mut",
				fn:   "bad",
				src: `fari 5
export application hole3_bad
effect e
    kind await
    request Int64
    result Int64
    capability "e"
    max_calls 4
    max_request_bytes 32
    max_result_bytes 32
    deadline 500 ms
    delivery at_least_once_idempotent
    idempotent true
end
export fn bad(x: Int64) -> Unit ! {await, e}
    let mut tk: Ticket<e, Int64> = request e(x)
    let _ = race
        a -> do
            cancel(tk)
            tk = request e(x)
            ()
        end
        b -> ()
    end
    cancel(tk)
end
`,
			},
		}

		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				f, pDiags := frontend.Parse(tc.name+".fari", []byte(tc.src))
				if pDiags.HasErrors() {
					t.Fatalf("parse failed unexpectedly: %v", pDiags)
				}
				rawProg, lDiags := frontend.Lower(f)
				if !lDiags.HasCode(ir.ErrUse) {
					t.Fatalf("expected frontend.Lower to report F5-USE for %s, got %v", tc.name, lDiags)
				}
				if rawProg == nil {
					t.Fatalf("expected non-nil lowered IR for %s", tc.name)
				}
				_, err := eval.EvalFunc(rawProg, tc.fn, nil, evalOpts())
				if err == nil {
					t.Fatalf("expected EvalFunc to reject unsound %s, got nil error", tc.name)
				}
				evalErr, ok := err.(*eval.EvalError)
				if !ok || evalErr.Code != eval.ErrInvalidProgram || !evalErr.Diags.HasCode(ir.ErrUse) {
					t.Fatalf("expected ErrInvalidProgram with F5-USE for %s, got %v", tc.name, err)
				}
			})
		}
	})
}
