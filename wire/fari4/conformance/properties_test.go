package conformance

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/uses"
	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// ---------------------------------------------------------------------------
// Shared property helpers (all prefixed with prop_).
// ---------------------------------------------------------------------------

func prop_profile() spec.Profile {
	return spec.DefaultProfile()
}

func prop_evalCfg() interp.Config {
	cfg := interp.DefaultConfig()
	cfg.CheckInvariants = true
	return cfg
}

func prop_hexID(n uint64) string {
	return fmt.Sprintf("%064x", n)
}

func prop_checkAndVerify(t *testing.T, name, src string, prof spec.Profile) *spec.ModuleIR {
	t.Helper()
	mod, err := fari4.CheckWithProfile([]byte(src), name, prof)
	if err != nil {
		t.Fatalf("%s: CheckWithProfile failed unexpectedly: %v", name, err)
	}
	if err := fari4.VerifyModuleWithProfile(mod, prof); err != nil {
		t.Fatalf("%s: VerifyModuleWithProfile failed on freshly checked module: %v", name, err)
	}
	return mod
}

func prop_assertDiag(t *testing.T, ctx string, err error, wants ...spec.DiagCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected error %v, got nil", ctx, wants)
	}
	code, ok := spec.DiagCodeOf(err)
	if !ok {
		t.Fatalf("%s: expected diagnostic with code in %v, got non-Diag error: %v", ctx, wants, err)
	}
	for _, w := range wants {
		if code == w {
			return
		}
	}
	// Also inspect multi-diagnostic lists in case the target code is not first.
	if dl, ok := err.(spec.DiagList); ok {
		for _, d := range dl {
			for _, w := range wants {
				if d != nil && d.Code == w {
					return
				}
			}
		}
	}
	t.Fatalf("%s: expected diagnostic in %v, got %s (%v)", ctx, wants, code, err)
}

func prop_assertNormalOrReturn(t *testing.T, ctx string, res *interp.Result) {
	t.Helper()
	if res == nil {
		t.Fatalf("%s: nil interp.Result", ctx)
	}
	if res.Exit.Tag != spec.ExitNormal && res.Exit.Tag != spec.ExitReturn {
		t.Fatalf("%s: expected normal/return exit, got %s (fail=%q %q abort=%q)",
			ctx, res.Exit, res.FailCode, res.FailMsg, res.AbortReason)
	}
}

func prop_assertNoLiveLinear(t *testing.T, ctx string, res *interp.Result) {
	t.Helper()
	if len(res.Audit.LiveLinear) != 0 {
		t.Fatalf("%s: leaked live linear origins: %v", ctx, res.Audit.LiveLinear)
	}
}

func prop_runBounded(t *testing.T, timeout time.Duration, fn func()) {
	t.Helper()
	done := make(chan any, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- r
				return
			}
			done <- nil
		}()
		fn()
	}()
	select {
	case p := <-done:
		if p != nil {
			t.Fatalf("unexpected panic: %v", p)
		}
	case <-time.After(timeout):
		t.Fatalf("timed out after %v (non-terminating check)", timeout)
	}
}

func prop_big(m map[string]*big.Int, k string) *big.Int {
	if m == nil || m[k] == nil {
		return big.NewInt(0)
	}
	return new(big.Int).Set(m[k])
}

func prop_cloneBytes(b []byte) []byte {
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp
}

// ---------------------------------------------------------------------------
// 1. TestProp_TypePreservation (Chapter 10, property 1)
// ---------------------------------------------------------------------------

func TestProp_TypePreservation(t *testing.T) {
	prof := prop_profile()
	cfg := prop_evalCfg()

	t.Run("pure_record_and_choice", func(t *testing.T) {
		const src = `fari 4
choice Flag
    Off
    On
end

record Pair
    a : Bool
    b : Flag
end

refrain flip(x: Bool, f: Flag) -> Bool ! {}
    p = Pair { a: x, b: f }
    return match p.b
        Off -> p.a
        On  -> if p.a then false else true
    end
end
`
		mod := prop_checkAndVerify(t, "prop_pure_bool.fari", src, prof)
		flagID := prop_findChoiceID(t, mod, "Flag")
		for _, tc := range []struct {
			x    bool
			v    string
			tag  uint32
			want bool
		}{
			{false, "Off", 0, false},
			{true, "Off", 0, true},
			{false, "On", 1, true},
			{true, "On", 1, false},
		} {
			res, err := interp.Eval(mod, "flip", []interp.Value{interp.BoolVal(tc.x), interp.CtorVal(flagID, tc.v, tc.tag)}, cfg)
			if err != nil {
				t.Fatalf("flip(%v,%s) failed: %v", tc.x, tc.v, err)
			}
			prop_assertNormalOrReturn(t, "pure_record_and_choice", res)
			prop_assertNoLiveLinear(t, "pure_record_and_choice", res)
			if res.Value.Kind != interp.ValBool || res.Value.Bool != tc.want {
				t.Fatalf("flip(%v,%s) = %+v, want %v", tc.x, tc.v, res.Value, tc.want)
			}
			if res.Audit.StepChecks == 0 {
				t.Fatalf("flip(%v,%s): expected CheckInvariants StepChecks > 0", tc.x, tc.v)
			}
		}
	})

	t.Run("pure_range_arith", func(t *testing.T) {
		const src = `fari 4
record Pair
    a : Range<0,100>
    b : Range<0,100>
end

refrain combine(x: Range<0,100>, y: Range<0,100>) -> UInt ! {}
    p = Pair { a: x, b: y }
    return p.a + p.b + 1
end
`
		mod := prop_checkAndVerify(t, "prop_pure.fari", src, prof)
		for _, tc := range [][3]uint64{{0, 0, 1}, {1, 2, 4}, {42, 58, 101}, {100, 100, 201}} {
			res, err := interp.Eval(mod, "combine", []interp.Value{interp.UintVal(tc[0]), interp.UintVal(tc[1])}, cfg)
			if err != nil {
				t.Fatalf("combine(%d,%d) failed: %v", tc[0], tc[1], err)
			}
			prop_assertNormalOrReturn(t, "pure_range_arith", res)
			prop_assertNoLiveLinear(t, "pure_range_arith", res)
			if res.Value.Kind != interp.ValUint || res.Value.Uint != tc[2] {
				t.Fatalf("combine(%d,%d) = %+v, want uint %d", tc[0], tc[1], res.Value, tc[2])
			}
			if res.Audit.StepChecks == 0 {
				t.Fatalf("combine(%d,%d): expected CheckInvariants StepChecks > 0", tc[0], tc[1])
			}
		}
	})

	t.Run("branching", func(t *testing.T) {
		const src = `fari 4
choice Color
    Red
    Green
    Blue
end

decision weight(c: Color, boost: Bool) -> Range<0,20> ! {}
    return match c | boost
        Red   | true  -> 10
        Red   | false -> 1
        Green | true  -> 20
        Green | false -> 2
        Blue  | _     -> if boost then 15 else 3
    end
end
`
		mod := prop_checkAndVerify(t, "prop_branch.fari", src, prof)
		colorID := mod.Choices[0].ID
		cases := []struct {
			variant string
			tag     uint32
			boost   bool
			want    uint64
		}{
			{"Red", 0, true, 10},
			{"Red", 0, false, 1},
			{"Green", 1, true, 20},
			{"Green", 1, false, 2},
			{"Blue", 2, true, 15},
			{"Blue", 2, false, 3},
		}
		for _, tc := range cases {
			res, err := interp.Eval(mod, "weight", []interp.Value{
				interp.CtorVal(colorID, tc.variant, tc.tag),
				interp.BoolVal(tc.boost),
			}, cfg)
			if err != nil {
				t.Fatalf("weight(%s,%v) failed: %v", tc.variant, tc.boost, err)
			}
			prop_assertNormalOrReturn(t, "branching", res)
			prop_assertNoLiveLinear(t, "branching", res)
			if res.Value.Kind != interp.ValUint || res.Value.Uint != tc.want {
				t.Fatalf("weight(%s,%v) = %+v, want uint %d", tc.variant, tc.boost, res.Value, tc.want)
			}
			if res.Audit.StepChecks == 0 {
				t.Fatalf("weight(%s,%v): expected StepChecks > 0", tc.variant, tc.boost)
			}
		}
	})

	t.Run("recursive_bool", func(t *testing.T) {
		const src = `fari 4
refrain settle(b: Bool) -> Bool ! {} depth 3
    if b
        return settle(false)
    end
    return true
end
`
		mod := prop_checkAndVerify(t, "prop_rec_bool.fari", src, prof)
		for _, b := range []bool{false, true} {
			res, err := interp.Eval(mod, "settle", []interp.Value{interp.BoolVal(b)}, cfg)
			if err != nil {
				t.Fatalf("settle(%v) failed: %v", b, err)
			}
			prop_assertNormalOrReturn(t, "recursive_bool", res)
			prop_assertNoLiveLinear(t, "recursive_bool", res)
			if res.Value.Kind != interp.ValBool || !res.Value.Bool {
				t.Fatalf("settle(%v) = %+v, want true", b, res.Value)
			}
			if res.Audit.StepChecks == 0 {
				t.Fatalf("settle(%v): expected StepChecks > 0", b)
			}
		}
	})

	t.Run("recursive_range_arith", func(t *testing.T) {
		// D counts allowed body entries on a call chain (docs/fari4/03-bounds.md):
		// count_down(6) enters the body 7 times (6, 5, 4, 3, 2, 1, 0).
		const src = `fari 4
refrain count_down(n: Range<0,6>) -> Range<0,6> ! {} depth 7
    if n == 0
        return 0
    end
    return count_down(n - 1)
end
`
		mod := prop_checkAndVerify(t, "prop_rec.fari", src, prof)
		for n := uint64(0); n <= 6; n++ {
			res, err := interp.Eval(mod, "count_down", []interp.Value{interp.UintVal(n)}, cfg)
			if err != nil {
				t.Fatalf("count_down(%d) failed: %v", n, err)
			}
			prop_assertNormalOrReturn(t, "recursive_range_arith", res)
			prop_assertNoLiveLinear(t, "recursive_range_arith", res)
			if res.Value.Kind != interp.ValUint || res.Value.Uint != 0 {
				t.Fatalf("count_down(%d) = %+v, want 0", n, res.Value)
			}
			if res.Audit.StepChecks == 0 {
				t.Fatalf("count_down(%d): expected StepChecks > 0", n)
			}
		}
	})

	t.Run("handle", func(t *testing.T) {
		const src = `fari 4
refrain risky(should_fail: Bool) -> UInt ! {fail<boom>}
    if should_fail
        fail boom "bad"
    end
    return 7
end

refrain safe_call(should_fail: Bool) -> UInt ! {fail<boom>}
    encore 1
        return risky(should_fail)
    recourse as err
        return 99
    end
end
`
		mod := prop_checkAndVerify(t, "prop_handle.fari", src, prof)
		for _, tc := range []struct {
			fail bool
			want uint64
		}{{false, 7}, {true, 99}} {
			res, err := interp.Eval(mod, "safe_call", []interp.Value{interp.BoolVal(tc.fail)}, cfg)
			if err != nil {
				t.Fatalf("safe_call(%v) failed: %v", tc.fail, err)
			}
			prop_assertNormalOrReturn(t, "handle", res)
			prop_assertNoLiveLinear(t, "handle", res)
			if res.Value.Uint != tc.want {
				t.Fatalf("safe_call(%v) = %d, want %d", tc.fail, res.Value.Uint, tc.want)
			}
			if res.Audit.StepChecks == 0 {
				t.Fatalf("safe_call(%v): expected StepChecks > 0", tc.fail)
			}
		}
	})

	t.Run("stream", func(t *testing.T) {
		const src = `fari 4
opening = a <part><00><16>
whole = a <end><63> @opening
q = b <which> @whole
explanation = a <clarify> $whole @q
heard = b <echo> $explanation @explanation
expect heard == whole
`
		mod := prop_checkAndVerify(t, "prop_stream.fari", src, prof)
		_ = mod
		res, err := fari4.Play([]byte(src), "", prof)
		if err != nil {
			t.Fatalf("Play stream failed: %v", err)
		}
		prop_assertNormalOrReturn(t, "stream", res)
		prop_assertNoLiveLinear(t, "stream", res)
		if res.Audit.StepChecks == 0 {
			t.Fatalf("stream: expected CheckInvariants StepChecks > 0")
		}
		if res.Cost.FramesSent != 5 {
			t.Fatalf("stream: expected 5 frames sent, got %d", res.Cost.FramesSent)
		}
		if res.Provenance != interp.ProvenanceSimulated {
			t.Fatalf("stream: expected ProvenanceSimulated, got %q", res.Provenance)
		}
	})
}

// ---------------------------------------------------------------------------
// 2. TestProp_NoDuplicateUse (Chapter 10, property 2)
// ---------------------------------------------------------------------------

func prop_ticketType(id string) *spec.TTicket {
	return &spec.TTicket{
		Mesh:    "mesh1",
		ID:      id,
		From:    "a",
		To:      "b",
		Payload: &spec.TPrim{Kind: spec.PrimBool},
	}
}

func prop_permitType(scope spec.ScopeID) *spec.TPermit {
	return &spec.TPermit{
		Kind:     "WritePermit",
		Scope:    scope,
		Reusable: false,
		Audience: spec.PublicLabel(),
	}
}

func TestProp_NoDuplicateUse(t *testing.T) {
	prof := prop_profile()
	deps := fari4.DefaultDeps()
	cfg := prop_evalCfg()
	sp := spec.Span{}

	t.Run("fresh_origins_and_aliases", func(t *testing.T) {
		ctx := uses.NewContext(spec.PublicLabel())
		o1 := ctx.Bind("t1", prop_ticketType("1"), "mesh1", "open", sp)
		o2 := ctx.Bind("t2", prop_ticketType("2"), "mesh1", "open", sp)
		o3 := ctx.Bind("p1", prop_permitType("seat1"), "seat1", "ready", sp)
		if o1 == o2 || o2 == o3 || o1 == o3 {
			t.Fatalf("expected distinct fresh origins, got %v, %v, %v", o1, o2, o3)
		}
		if !ctx.Alias("a1", "t1") {
			t.Fatalf("Alias(a1, t1) returned false")
		}
		if _, d := ctx.Inspect("p1", &spec.TPrim{Kind: spec.PrimBool}, sp); d != nil {
			t.Fatalf("Inspect on live affine permit failed: %v", d)
		}
		if _, d := ctx.Use("a1", sp, true); d != nil {
			t.Fatalf("first move via alias a1 failed: %v", d)
		}
		if _, d := ctx.Use("t1", sp, true); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("expected F4-USE moving original t1 after alias a1 consumed, got %v", d)
		}
		if _, d := ctx.Use("a1", sp, true); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("expected F4-USE moving alias a1 twice, got %v", d)
		}
		if _, d := ctx.Use("p1", sp, true); d != nil {
			t.Fatalf("first move of affine permit p1 failed: %v", d)
		}
		if _, d := ctx.Use("p1", sp, true); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("expected F4-USE moving affine permit p1 twice, got %v", d)
		}
		// Inspect after consume must fail too.
		if _, d := ctx.Inspect("p1", &spec.TPrim{Kind: spec.PrimBool}, sp); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("expected F4-USE inspecting consumed permit p1, got %v", d)
		}
	})

	t.Run("closures_capture_discipline", func(t *testing.T) {
		uc := uses.NewChecker()
		lin := spec.ResourceEntry{Origin: "o10", Binding: "t", Type: prop_ticketType("1"), Discipline: spec.UseLinear, Scope: "mesh1"}
		aff := spec.ResourceEntry{Origin: "o11", Binding: "p", Type: prop_permitType("seat1"), Discipline: spec.UseAffine, Scope: "seat1"}

		if d := uc.CheckClosureCapture(false, []spec.ResourceEntry{lin}, sp); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("reusable closure capturing linear ticket: want F4-USE, got %v", d)
		}
		if d := uc.CheckClosureCapture(false, []spec.ResourceEntry{aff}, sp); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("reusable closure capturing affine permit: want F4-USE, got %v", d)
		}
		if d := uc.CheckClosureCapture(true, []spec.ResourceEntry{lin}, sp); d != nil {
			t.Fatalf("once closure capturing linear ticket failed: %v", d)
		}
		if d := uc.CheckClosureCapture(true, []spec.ResourceEntry{aff}, sp); d != nil {
			t.Fatalf("once closure capturing affine permit failed: %v", d)
		}
		if d := uc.CheckClosureCapture(true, []spec.ResourceEntry{lin, lin}, sp); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("once closure capturing duplicate origin: want F4-USE, got %v", d)
		}
	})

	t.Run("branches_join", func(t *testing.T) {
		uc := uses.NewChecker()
		base := uses.NewContext(spec.PublicLabel())
		base.Bind("t", prop_ticketType("1"), "mesh1", "open", sp)
		base.Bind("p", prop_permitType("s1"), "s1", "ready", sp)

		// Asymmetric linear consumption must be rejected.
		b1 := base.Clone()
		b2 := base.Clone()
		if _, d := b1.Use("t", sp, true); d != nil {
			t.Fatalf("b1 use t failed: %v", d)
		}
		if _, d := uc.JoinExits(b1.ToExitState(spec.PublicLabel()), b2.ToExitState(spec.PublicLabel()), sp); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("asymmetric linear consumption across branches: want F4-USE, got %v", d)
		}

		// Symmetric linear consumption + asymmetric affine consumption succeeds and discharges affine.
		if _, d := b2.Use("t", sp, true); d != nil {
			t.Fatalf("b2 use t failed: %v", d)
		}
		if _, d := b1.Use("p", sp, true); d != nil {
			t.Fatalf("b1 use p failed: %v", d)
		}
		joined, d := uc.JoinExits(b1.ToExitState(spec.PublicLabel()), b2.ToExitState(spec.PublicLabel()), sp)
		if d != nil {
			t.Fatalf("symmetric linear + asymmetric affine join failed: %v", d)
		}
		for _, entry := range joined.Live {
			if entry.Origin == base.Bindings["p"] && !entry.Consumed {
				t.Fatalf("expected affine permit p to be consumed/dropped after asymmetric join, got live")
			}
			if entry.Origin == base.Bindings["t"] && !entry.Consumed {
				t.Fatalf("expected linear ticket t to be consumed after symmetric join, got live")
			}
		}
	})

	t.Run("try_failure_call_stage_and_using", func(t *testing.T) {
		ctx := uses.NewContext(spec.PublicLabel())
		o1 := ctx.Bind("t1", prop_ticketType("1"), "mesh1", "open", sp)
		stage := uses.NewCallStage(ctx, sp)
		if d := stage.EvalArg("t1", sp, true); d != nil {
			t.Fatalf("EvalArg(t1) failed: %v", d)
		}
		// Failing a later argument while t1 is staged without using/cleanup leaves t1 undischarged.
		if d := stage.FailArg("boom", &spec.TPrim{Kind: spec.PrimUnit}, false, sp); d == nil || d.Code != spec.ErrUse {
			t.Fatalf("expected F4-USE when later arg fails with undischarged staged linear ticket, got %v", d)
		}
		// With lexical using registration, cleanup runs exactly once in reverse order on failure.
		ctx2 := uses.NewContext(spec.PublicLabel())
		u1 := ctx2.Bind("t1", prop_ticketType("1"), "mesh1", "open", sp)
		u2 := ctx2.Bind("t2", prop_ticketType("2"), "mesh1", "open", sp)
		us := uses.NewUsingScope(ctx2)
		var order []spec.OriginID
		if _, d := us.Register(u1, func(id spec.OriginID) { order = append(order, id) }, sp); d != nil {
			t.Fatalf("Register u1 failed: %v", d)
		}
		if _, d := us.Register(u2, func(id spec.OriginID) { order = append(order, id) }, sp); d != nil {
			t.Fatalf("Register u2 failed: %v", d)
		}
		drained := us.Drain(sp)
		if len(drained) != 2 || drained[0] != u2 || drained[1] != u1 {
			t.Fatalf("expected reverse drain [%v, %v], got %v", u2, u1, drained)
		}
		if len(order) != 2 || order[0] != u2 || order[1] != u1 {
			t.Fatalf("expected reverse cleanup callbacks [%v, %v], got %v", u2, u1, order)
		}
		// Second drain must be a no-op (no double cleanup).
		if again := us.Drain(sp); len(again) != 0 {
			t.Fatalf("second Drain returned %v, want empty", again)
		}
		_ = o1
	})

	t.Run("mutated_duplicate_irmove", func(t *testing.T) {
		ticketTy := prop_ticketType("dup")
		// Baseline: single linear move id(t) -> t passes both Recheck and interp.
		okMod := &spec.ModuleIR{
			Module:  "prop_use_ok",
			Profile: prof,
			Refrains: []spec.RefrainIR{
				{
					Name:    "id_ticket",
					Args:    []spec.ParamIR{{Name: "t", Type: ticketTy}},
					Ret:     ticketTy,
					Effects: spec.PureEffects(),
					Body:    &spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
					Cost:    spec.ZeroCost(),
				},
			},
		}
		if diags := core.Recheck(okMod, deps, prof); len(diags) != 0 {
			t.Fatalf("baseline single-move id_ticket rejected by core.Recheck: %v", diags)
		}
		res, err := interp.Eval(okMod, "id_ticket", []interp.Value{interp.LinearHandleVal("param#t", "Ticket", "open", "mesh1")}, cfg)
		if err != nil {
			t.Fatalf("baseline single-move id_ticket failed in interp.Eval: %v", err)
		}
		prop_assertNormalOrReturn(t, "id_ticket", res)

		// Mutated: duplicate IRMove returning (t, t).
		pairTy := &spec.TTuple{Elems: []spec.Type{ticketTy, ticketTy}}
		dupMod := &spec.ModuleIR{
			Module:  "prop_use_dup",
			Profile: prof,
			Refrains: []spec.RefrainIR{
				{
					Name:    "dup_ticket",
					Args:    []spec.ParamIR{{Name: "t", Type: ticketTy}},
					Ret:     pairTy,
					Effects: spec.PureEffects(),
					Body: &spec.IRTuple{
						Elems: []spec.ExprIR{
							&spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
							&spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
						},
						Type: pairTy,
					},
					Cost: spec.ZeroCost(),
				},
			},
		}
		if diags := core.Recheck(dupMod, deps, prof); len(diags) == 0 {
			t.Fatalf("mutated duplicate IRMove was accepted by core.Recheck; expected F4-USE")
		} else {
			prop_assertDiag(t, "dup_ticket Recheck", diags, spec.ErrUse)
		}
		if _, err := interp.Eval(dupMod, "dup_ticket", []interp.Value{interp.LinearHandleVal("param#t", "Ticket", "open", "mesh1")}, cfg); err == nil {
			t.Fatalf("mutated duplicate IRMove was accepted by interp.Eval; expected runtime error")
		}

		// Mutated via alias: let a = move t in (move a, move t).
		aliasMod := &spec.ModuleIR{
			Module:  "prop_use_alias_dup",
			Profile: prof,
			Refrains: []spec.RefrainIR{
				{
					Name:    "alias_dup",
					Args:    []spec.ParamIR{{Name: "t", Type: ticketTy}},
					Ret:     pairTy,
					Effects: spec.PureEffects(),
					Body: &spec.IRLet{
						Name:   "a",
						Origin: "param#t",
						BindTy: ticketTy,
						Value:  &spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
						Body: &spec.IRTuple{
							Elems: []spec.ExprIR{
								&spec.IRMove{Name: "a", Origin: "param#t", Type: ticketTy},
								&spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
							},
							Type: pairTy,
						},
						Type: pairTy,
					},
					Cost: spec.ZeroCost(),
				},
			},
		}
		if diags := core.Recheck(aliasMod, deps, prof); len(diags) == 0 {
			t.Fatalf("mutated alias duplicate IRMove was accepted by core.Recheck; expected F4-USE")
		} else {
			prop_assertDiag(t, "alias_dup Recheck", diags, spec.ErrUse)
		}
		if _, err := interp.Eval(aliasMod, "alias_dup", []interp.Value{interp.LinearHandleVal("param#t", "Ticket", "open", "mesh1")}, cfg); err == nil {
			t.Fatalf("mutated alias duplicate IRMove was accepted by interp.Eval; expected runtime error")
		}
	})
}

// ---------------------------------------------------------------------------
// 3. TestProp_ValidPrefixDifferential (Chapter 10, property 3)
// ---------------------------------------------------------------------------

func TestProp_ValidPrefixDifferential(t *testing.T) {
	acts := []string{"say", "teach", "refer", "echo", "which", "clarify", "part", "end", "cancel"}
	peers := []string{"a", "b"}
	rng := rand.New(rand.NewSource(4042026))

	accepted := make(map[string]int, len(acts))
	rejected := make(map[string]int, len(acts))
	var seq uint64 = 1

	modes := []struct {
		name string
		lim  limits.Limits
		v1   bool
	}{
		{"v1", limits.V1, true},
		{"v0", limits.V0, false},
	}

	const tracesPerMode = 600 // 1,200 traces total (> 1,000)
	const maxSteps = 24

	for _, mode := range modes {
		for tr := 0; tr < tracesPerMode; tr++ {
			var st *sessions.StreamState
			var chk grammar.Checker
			if mode.v1 {
				st = sessions.NewStreamStateV1("c0")
				chk = grammar.NewCheckerV1()
			} else {
				st = sessions.NewStreamStateV0("c0")
				chk = grammar.Checker{}
			}

			var seenIDs []string
			var tailIDs []string
			var whichIDs []string

			steps := 1 + rng.Intn(maxSteps)
			for s := 0; s < steps; s++ {
				sender := peers[rng.Intn(len(peers))]
				kind := acts[rng.Intn(len(acts))]

				// Pick realistic count covering 0, small, frame boundary, and stream overflow probes.
				var n int
				switch rng.Intn(10) {
				case 0:
					n = 0
				case 1:
					n = mode.lim.FrameSymbols + 1
				case 2:
					n = mode.lim.FrameSymbols
				default:
					n = 1 + rng.Intn(16)
				}

				// Pick replyTo mixing valid targets, stale targets, empty, and unknown IDs.
				var replyTo string
				rPick := rng.Intn(10)
				switch {
				case rPick < 4 && (kind == "part" || kind == "end" || kind == "cancel") && len(tailIDs) > 0:
					replyTo = tailIDs[rng.Intn(len(tailIDs))]
				case rPick < 4 && kind == "clarify" && len(whichIDs) > 0:
					replyTo = whichIDs[rng.Intn(len(whichIDs))]
				case rPick < 6 && len(seenIDs) > 0 && kind != "say" && kind != "teach":
					replyTo = seenIDs[rng.Intn(len(seenIDs))]
				case rPick == 7 && len(seenIDs) > 0:
					replyTo = seenIDs[rng.Intn(len(seenIDs))]
				case rPick == 8:
					replyTo = prop_hexID(999999999 + uint64(rng.Intn(100)))
				default:
					replyTo = ""
				}

				// Bias valid payloads for zero-payload / non-empty acts so all 9 acts get accepted often.
				if rng.Intn(3) == 0 {
					switch kind {
					case "cancel":
						n = 0
					case "say", "teach", "refer", "echo", "which", "clarify", "part", "end":
						if n == 0 || n > mode.lim.FrameSymbols {
							n = 1 + rng.Intn(8)
						}
					}
					if kind == "say" || kind == "teach" {
						replyTo = ""
					}
				}

				seq++
				fid := prop_hexID(seq)
				req := spec.FrameStepReq{
					Circuit:    "c0",
					Sender:     sender,
					Kind:       kind,
					MinLen:     uint64(n),
					MaxLen:     uint64(n),
					RefCircuit: "c0",
					RefID:      replyTo,
					FrameID:    fid,
				}
				if replyTo == "" {
					req.RefCircuit = ""
				}

				_, absDiag := st.Step(req)
				concErr := chk.Accept(sender, kind, n, replyTo, fid)

				absOK := absDiag == nil
				concOK := concErr == nil
				if absOK != concOK {
					t.Fatalf("mode=%s trace=%d step=%d (%s %s n=%d replyTo=%q): divergence absOK=%v (%v) vs concOK=%v (%v)",
						mode.name, tr, s, sender, kind, n, replyTo, absOK, absDiag, concOK, concErr)
				}
				if absOK {
					accepted[kind]++
					seenIDs = append(seenIDs, fid)
					if kind == "part" {
						// Keep active tail IDs updated (retaining a few older ones too for stale probes).
						tailIDs = append(tailIDs, fid)
					} else if kind == "end" || kind == "cancel" {
						tailIDs = append(tailIDs, fid)
					}
					if kind == "which" {
						whichIDs = append(whichIDs, fid)
					}
				} else {
					rejected[kind]++
				}
			}

			// Verify Finish parity on every trace.
			absFin := st.Finish(spec.Span{})
			concFin := chk.Finish()
			if (absFin == nil) != (concFin == nil) {
				t.Fatalf("mode=%s trace=%d Finish divergence: abs=%v vs conc=%v", mode.name, tr, absFin, concFin)
			}
		}
	}

	for _, act := range acts {
		if accepted[act] == 0 {
			t.Fatalf("differential suite never exercised an accepted %q frame (rejected=%d)", act, rejected[act])
		}
		if rejected[act] == 0 {
			t.Fatalf("differential suite never exercised a rejected %q frame (accepted=%d)", act, accepted[act])
		}
	}
}

// ---------------------------------------------------------------------------
// 4. TestProp_BoundSufficiency (Chapter 10, property 4)
// ---------------------------------------------------------------------------

type prop_costObs struct {
	cum   int64
	delta int64
	peak  int64
	steps int64
	depth uint64
}

func prop_makeSummary(alloc, free, steps int64, depth uint64) spec.CostSummary {
	an := cost.NewAnalyzer()
	s := spec.ZeroCost()
	if alloc > 0 {
		s = an.Seq(s, cost.Alloc("bytes", alloc))
	}
	if free > 0 {
		s = an.Seq(s, cost.Free("bytes", free))
	}
	if steps > 0 {
		s = an.Seq(s, cost.Step("steps", steps))
	}
	s.Depth = depth
	return s
}

func prop_checkObsWithin(t *testing.T, ctx string, obs prop_costObs, pred spec.CostSummary) {
	t.Helper()
	if obs.cum > prop_big(pred.Cumulative, "bytes").Int64() {
		t.Fatalf("%s: actual cum bytes %d > predicted %s", ctx, obs.cum, prop_big(pred.Cumulative, "bytes"))
	}
	if obs.steps > prop_big(pred.Cumulative, "steps").Int64() {
		t.Fatalf("%s: actual steps %d > predicted %s", ctx, obs.steps, prop_big(pred.Cumulative, "steps"))
	}
	dLo := prop_big(pred.DeltaLow, "bytes").Int64()
	dHi := prop_big(pred.DeltaHigh, "bytes").Int64()
	if obs.delta < dLo || obs.delta > dHi {
		t.Fatalf("%s: actual delta bytes %d outside [%d, %d]", ctx, obs.delta, dLo, dHi)
	}
	if obs.peak > prop_big(pred.Peak, "bytes").Int64() {
		t.Fatalf("%s: actual peak bytes %d > predicted %s", ctx, obs.peak, prop_big(pred.Peak, "bytes"))
	}
	if obs.depth > pred.Depth {
		t.Fatalf("%s: actual depth %d > predicted %d", ctx, obs.depth, pred.Depth)
	}
}

func prop_max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func prop_maxu64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

func TestProp_BoundSufficiency(t *testing.T) {
	an := cost.NewAnalyzer()

	type op struct {
		alloc, free, steps int64
		depth              uint64
	}
	var ops []op
	for a := int64(0); a <= 3; a++ {
		for f := int64(0); f <= 3; f++ {
			for st := int64(0); st <= 2; st++ {
				for d := uint64(0); d <= 2; d++ {
					ops = append(ops, op{a, f, st, d})
				}
			}
		}
	}

	t.Run("chapter07_worked_example", func(t *testing.T) {
		// Allocate 48, release 32, allocate 40, release 56 -> C=88, Delta=0, Peak=56.
		s := an.Seq(cost.Alloc("bytes", 48), cost.Free("bytes", 32))
		s = an.Seq(s, cost.Alloc("bytes", 40))
		s = an.Seq(s, cost.Free("bytes", 56))
		if got := prop_big(s.Cumulative, "bytes").Int64(); got != 88 {
			t.Fatalf("cum = %d, want 88", got)
		}
		if got := prop_big(s.DeltaHigh, "bytes").Int64(); got != 0 {
			t.Fatalf("deltaHigh = %d, want 0", got)
		}
		if got := prop_big(s.DeltaLow, "bytes").Int64(); got != 0 {
			t.Fatalf("deltaLow = %d, want 0", got)
		}
		if got := prop_big(s.Peak, "bytes").Int64(); got != 56 {
			t.Fatalf("peak = %d, want 56", got)
		}
	})

	t.Run("seq_and_branch", func(t *testing.T) {
		// Subset to keep exhaustive pairwise iteration fast (~40*40 = 1600 pairs).
		var small []op
		for a := int64(0); a <= 3; a++ {
			for f := int64(0); f <= 3; f++ {
				for d := uint64(0); d <= 1; d++ {
					small = append(small, op{a, f, a + f, d})
				}
			}
		}
		for _, x := range small {
			sx := prop_makeSummary(x.alloc, x.free, x.steps, x.depth)
			ox := prop_costObs{
				cum:   x.alloc,
				delta: x.alloc - x.free,
				peak:  prop_max64(0, x.alloc),
				steps: x.steps,
				depth: x.depth,
			}
			for _, y := range small {
				sy := prop_makeSummary(y.alloc, y.free, y.steps, y.depth)
				oy := prop_costObs{
					cum:   y.alloc,
					delta: y.alloc - y.free,
					peak:  prop_max64(0, y.alloc),
					steps: y.steps,
					depth: y.depth,
				}
				// Seq: simulate live bytes relative to entry: 0 -> x.alloc -> x.delta -> x.delta+y.alloc -> x.delta+y.delta.
				seqPeak := prop_max64(0, x.alloc)
				seqPeak = prop_max64(seqPeak, ox.delta)
				seqPeak = prop_max64(seqPeak, ox.delta+y.alloc)
				seqPeak = prop_max64(seqPeak, ox.delta+oy.delta)
				seqObs := prop_costObs{
					cum:   ox.cum + oy.cum,
					delta: ox.delta + oy.delta,
					peak:  seqPeak,
					steps: ox.steps + oy.steps,
					depth: ox.depth + oy.depth,
				}
				prop_checkObsWithin(t, "seq", seqObs, an.Seq(sx, sy))

				// Branch: both x and y executions must lie within Branch(sx, sy).
				br := an.Branch(sx, sy)
				prop_checkObsWithin(t, "branch-left", ox, br)
				prop_checkObsWithin(t, "branch-right", oy, br)
			}
		}
	})

	t.Run("parallel", func(t *testing.T) {
		for _, x := range ops[:36] {
			sx := prop_makeSummary(x.alloc, x.free, x.steps, x.depth)
			for _, y := range ops[:36] {
				sy := prop_makeSummary(y.alloc, y.free, y.steps, y.depth)
				for sj := uint64(0); sj <= 2; sj++ {
					pred := an.Parallel(sx, sy, sj)
					// All 6 topological interleavings of (+xa, -xf) and (+ya, -yf).
					interleavings := [][4]int64{
						{x.alloc, -x.free, y.alloc, -y.free},
						{x.alloc, y.alloc, -x.free, -y.free},
						{x.alloc, y.alloc, -y.free, -x.free},
						{y.alloc, x.alloc, -x.free, -y.free},
						{y.alloc, x.alloc, -y.free, -x.free},
						{y.alloc, -y.free, x.alloc, -x.free},
					}
					for _, il := range interleavings {
						var live, peak int64
						for _, d := range il {
							live += d
							if live > peak {
								peak = live
							}
						}
						obs := prop_costObs{
							cum:   x.alloc + y.alloc,
							delta: live,
							peak:  peak,
							steps: x.steps + y.steps,
							depth: prop_maxu64(x.depth, y.depth) + sj,
						}
						prop_checkObsWithin(t, "parallel", obs, pred)
					}
				}
			}
		}
	})

	t.Run("loop", func(t *testing.T) {
		for a := int64(0); a <= 4; a++ {
			for f := int64(0); f <= 4; f++ {
				for st := int64(0); st <= 2; st++ {
					for d := uint64(0); d <= 2; d++ {
						body := prop_makeSummary(a, f, st, d)
						for n := uint64(0); n <= 5; n++ {
							pred := an.Loop(body, n)
							var live, peak, cum, steps int64
							for i := uint64(0); i < n; i++ {
								live += a
								cum += a
								peak = prop_max64(peak, live)
								live -= f
								peak = prop_max64(peak, live)
								steps += st
							}
							obs := prop_costObs{
								cum:   cum,
								delta: live,
								peak:  peak,
								steps: steps,
								depth: d * n,
							}
							prop_checkObsWithin(t, fmt.Sprintf("loop(a=%d,f=%d,n=%d)", a, f, n), obs, pred)
						}
					}
				}
			}
		}
	})

	t.Run("recursion", func(t *testing.T) {
		const capVal uint64 = 10000
		for local := uint64(0); local <= 4; local++ {
			for br := uint64(0); br <= 3; br++ {
				for depth := uint64(0); depth <= 5; depth++ {
					for fb := uint64(0); fb <= 4; fb++ {
						// Exact full recursion tree of depth D: internal levels 0..D-1 pay local,
						// leaves at level D pay fallback.
						var sim func(rem uint64) uint64
						sim = func(rem uint64) uint64 {
							if rem == 0 {
								return fb
							}
							total := local
							for i := uint64(0); i < br; i++ {
								total += sim(rem - 1)
							}
							return total
						}
						actual := sim(depth)
						got, fits := bounds.EvalRecursionBound(local, br, depth, fb, capVal)
						if actual > capVal {
							if fits {
								t.Fatalf("recursion(%d,%d,%d,%d): actual %d > cap %d yet fits=true (got %d)",
									local, br, depth, fb, actual, capVal, got)
							}
							continue
						}
						if fits && actual > got {
							t.Fatalf("recursion(%d,%d,%d,%d): actual %d > predicted bound %d",
								local, br, depth, fb, actual, got)
						}
					}
				}
			}
		}
	})

	t.Run("hedge", func(t *testing.T) {
		const capVal uint64 = 10000
		for arms := uint64(1); arms <= 6; arms++ {
			for keep := uint64(1); keep <= 5; keep++ {
				for depth := uint64(1); depth <= 6; depth++ {
					// Simulate frontier search: 1 root at level 1, retain at most `keep` per next level.
					frontier := uint64(1)
					var actualNodes, actualTickets uint64
					for lvl := uint64(1); lvl <= depth; lvl++ {
						actualNodes += frontier
						actualTickets += frontier * (arms + 1)
						next := frontier * arms
						if next > keep {
							next = keep
						}
						frontier = next
					}
					predNodes, predTickets, fits := bounds.EvalHedgeBound(arms, keep, depth, capVal)
					if actualTickets <= capVal && !fits {
						t.Fatalf("hedge(A=%d,K=%d,D=%d): expected fits=true (actualTickets=%d <= cap=%d)",
							arms, keep, depth, actualTickets, capVal)
					}
					if fits {
						if actualNodes > predNodes {
							t.Fatalf("hedge(A=%d,K=%d,D=%d): actualNodes %d > predNodes %d",
								arms, keep, depth, actualNodes, predNodes)
						}
						if actualTickets > predTickets {
							t.Fatalf("hedge(A=%d,K=%d,D=%d): actualTickets %d > predTickets %d",
								arms, keep, depth, actualTickets, predTickets)
						}
					}
				}
			}
		}
		// Chapter 08 worked witness: A=63, K=3, D=342 -> 1,024 nodes, 65,536 tickets.
		nodes, tickets, fits := bounds.EvalHedgeBound(63, 3, 342, 65536)
		if !fits || nodes != 1024 || tickets != 65536 {
			t.Fatalf("hedge(63,3,342) = (%d, %d, %v), want (1024, 65536, true)", nodes, tickets, fits)
		}
		if _, d := bounds.PlanHedge(63, 3, 342, 65535, spec.Span{}); d == nil {
			t.Fatalf("PlanHedge exceeding cap 65535 must fail")
		}
	})

	t.Run("mutated_proof_cert", func(t *testing.T) {
		prof := prop_profile()
		prover := bounds.NewProver()
		n := spec.NatVar("N")
		m := spec.NatVar("M")
		premises := []spec.Constraint{
			spec.CGeq(n, spec.NatConst(2)),
			spec.CGeq(m, spec.NatConst(3)),
		}
		goal := spec.CGeq(n.Add(m), spec.NatConst(5))
		cert, proved, diag := prover.Prove(premises, goal, prof, spec.Span{})
		if diag != nil || !proved {
			t.Fatalf("expected N>=2, M>=3 |- N+M>=5 to prove, got proved=%v diag=%v", proved, diag)
		}
		if d := bounds.VerifyProof(cert, prof); d != nil {
			t.Fatalf("valid ProofCert rejected: %v", d)
		}

		// 1. Mutate PremiseDigest.
		badDigest := cert
		badDigest.PremiseDigest = "0000000000000000000000000000000000000000000000000000000000000000"
		if badDigest.PremiseDigest == cert.PremiseDigest {
			badDigest.PremiseDigest = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
		}
		if d := bounds.VerifyProof(badDigest, prof); d == nil || d.Code != spec.ErrProof {
			t.Fatalf("mutated PremiseDigest: want F4-PROOF, got %v", d)
		}

		// 2. Mutate Goal to unproved stronger inequality.
		badGoal := cert
		badGoal.Goal = spec.CGeq(n.Add(m), spec.NatConst(50))
		if d := bounds.VerifyProof(badGoal, prof); d == nil || d.Code != spec.ErrProof {
			t.Fatalf("mutated Goal: want F4-PROOF, got %v", d)
		}

		// 3. Drop a premise.
		badPrem := cert
		badPrem.Premises = []spec.Constraint{premises[0]}
		if d := bounds.VerifyProof(badPrem, prof); d == nil || d.Code != spec.ErrProof {
			t.Fatalf("dropped Premise: want F4-PROOF, got %v", d)
		}

		// 4. Truncate Steps (and recompute nothing / mismatch).
		badSteps := cert
		badSteps.Steps = nil
		if d := bounds.VerifyProof(badSteps, prof); d == nil || d.Code != spec.ErrProof {
			t.Fatalf("emptied Steps: want F4-PROOF, got %v", d)
		}

		// 5. Negative StepCount and tampered Farkas weights.
		badNegCount := cert
		badNegCount.StepCount = -1
		if d := bounds.VerifyProof(badNegCount, prof); d == nil || d.Code != spec.ErrProof {
			t.Fatalf("negative StepCount: want F4-PROOF, got %v", d)
		}
		for si, st := range cert.Steps {
			if len(st.Weights) > 0 {
				stepsCopy := make([]spec.ProofStep, len(cert.Steps))
				copy(stepsCopy, cert.Steps)
				wCopy := append([]string(nil), st.Weights...)
				wCopy[0] = "999"
				stepsCopy[si].Weights = wCopy
				badW := cert
				badW.Steps = stepsCopy
				if d := bounds.VerifyProof(badW, prof); d == nil || d.Code != spec.ErrProof {
					t.Fatalf("mutated Steps[%d].Weights: want F4-PROOF, got %v", si, d)
				}
				break
			}
		}

		// 6. Tamper first step's conclusion when steps exist.
		if len(cert.Steps) > 0 {
			stepsCopy := make([]spec.ProofStep, len(cert.Steps))
			copy(stepsCopy, cert.Steps)
			stepsCopy[0].Conclusion = spec.CFalse()
			badStep := cert
			badStep.Steps = stepsCopy
			if d := bounds.VerifyProof(badStep, prof); d == nil || d.Code != spec.ErrProof {
				t.Fatalf("mutated Steps[0].Conclusion: want F4-PROOF, got %v", d)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// 5. TestProp_CompleteMatching (Chapter 10, property 5)
// ---------------------------------------------------------------------------

type prop_domKind uint8

const (
	prop_domBool prop_domKind = iota
	prop_domInt
	prop_domCtor
)

type prop_domVal struct {
	kind prop_domKind
	b    bool
	i    int64
	ctor string
	args []prop_domVal
}

func prop_enumColumn(col spec.CoverageColumn) []prop_domVal {
	if col.IsBool {
		return []prop_domVal{{kind: prop_domBool, b: false}, {kind: prop_domBool, b: true}}
	}
	if col.HasRange {
		lo := col.RangeLow.Int64()
		hi := col.RangeHigh.Int64()
		out := make([]prop_domVal, 0, hi-lo+1)
		for v := lo; v <= hi; v++ {
			out = append(out, prop_domVal{kind: prop_domInt, i: v})
		}
		return out
	}
	var out []prop_domVal
	for _, v := range col.Variants {
		if v.Impossible {
			continue
		}
		if len(v.SubColumns) == 0 {
			out = append(out, prop_domVal{kind: prop_domCtor, ctor: v.Name})
			continue
		}
		for _, prod := range prop_enumProduct(v.SubColumns) {
			out = append(out, prop_domVal{kind: prop_domCtor, ctor: v.Name, args: prod})
		}
	}
	return out
}

func prop_enumProduct(cols []spec.CoverageColumn) [][]prop_domVal {
	res := [][]prop_domVal{{}}
	for _, col := range cols {
		vals := prop_enumColumn(col)
		var next [][]prop_domVal
		for _, prefix := range res {
			for _, v := range vals {
				row := make([]prop_domVal, len(prefix)+1)
				copy(row, prefix)
				row[len(prefix)] = v
				next = append(next, row)
			}
		}
		res = next
	}
	return res
}

func prop_matchPat(p spec.Pattern, v prop_domVal) bool {
	if p == nil {
		return true
	}
	switch x := p.(type) {
	case *spec.WildPat, *spec.VarPat:
		return true
	case *spec.LitPat:
		switch e := x.Expr.(type) {
		case *spec.BoolLitExpr:
			return v.kind == prop_domBool && v.b == e.Value
		case *spec.IntLitExpr:
			n, err := strconv.ParseInt(e.Raw, 10, 64)
			return err == nil && v.kind == prop_domInt && v.i == n
		}
		return false
	case *spec.RangePat:
		if v.kind != prop_domInt {
			return false
		}
		loE, ok1 := x.Low.(*spec.IntLitExpr)
		hiE, ok2 := x.High.(*spec.IntLitExpr)
		if !ok1 || !ok2 {
			return false
		}
		lo, e1 := strconv.ParseInt(loE.Raw, 10, 64)
		hi, e2 := strconv.ParseInt(hiE.Raw, 10, 64)
		return e1 == nil && e2 == nil && v.i >= lo && v.i <= hi
	case *spec.CtorPat:
		if v.kind != prop_domCtor || v.ctor != x.Name || len(v.args) != len(x.Args) {
			return false
		}
		for i, a := range x.Args {
			if !prop_matchPat(a, v.args[i]) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func prop_matchRow(row spec.CoverageRow, tuple []prop_domVal) bool {
	if len(row.Patterns) != len(tuple) {
		return false
	}
	for i, p := range row.Patterns {
		if !prop_matchPat(p, tuple[i]) {
			return false
		}
	}
	return true
}

func prop_parseWitnessVal(s string) (prop_domVal, bool) {
	s = strings.TrimSpace(s)
	if s == "true" {
		return prop_domVal{kind: prop_domBool, b: true}, true
	}
	if s == "false" {
		return prop_domVal{kind: prop_domBool, b: false}, true
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return prop_domVal{kind: prop_domInt, i: n}, true
	}
	if lp := strings.IndexByte(s, '('); lp >= 0 && strings.HasSuffix(s, ")") {
		name := strings.TrimSpace(s[:lp])
		inner := s[lp+1 : len(s)-1]
		parts := prop_splitTopLevel(inner, ',')
		args := make([]prop_domVal, 0, len(parts))
		for _, pt := range parts {
			if strings.TrimSpace(pt) == "" {
				continue
			}
			av, ok := prop_parseWitnessVal(pt)
			if !ok {
				return prop_domVal{}, false
			}
			args = append(args, av)
		}
		return prop_domVal{kind: prop_domCtor, ctor: name, args: args}, true
	}
	if s != "" && s[0] >= 'A' && s[0] <= 'Z' {
		return prop_domVal{kind: prop_domCtor, ctor: s}, true
	}
	return prop_domVal{}, false
}

func prop_splitTopLevel(s string, sep byte) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		default:
			if s[i] == sep && depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func prop_parseWitnessTuple(w string, arity int) ([]prop_domVal, bool) {
	s := strings.TrimSpace(w)
	if arity == 1 {
		v, ok := prop_parseWitnessVal(s)
		if !ok {
			return nil, false
		}
		return []prop_domVal{v}, true
	}
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = s[1 : len(s)-1]
	}
	var parts []string
	if len(prop_splitTopLevel(s, '|')) == arity {
		parts = prop_splitTopLevel(s, '|')
	} else {
		parts = prop_splitTopLevel(s, ',')
	}
	if len(parts) != arity {
		return nil, false
	}
	out := make([]prop_domVal, arity)
	for i, pt := range parts {
		v, ok := prop_parseWitnessVal(pt)
		if !ok {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}

func prop_checkMatrixOracle(t *testing.T, name string, cols []spec.CoverageColumn, rows []spec.CoverageRow, prof spec.Profile) {
	t.Helper()
	res, diags := bounds.CheckCoverage(cols, rows, prof, spec.Span{})
	for _, d := range diags {
		if d.Code == spec.ErrLimit {
			t.Fatalf("%s: unexpected F4-LIMIT: %v", name, d)
		}
	}

	tuples := prop_enumProduct(cols)
	reached := make([]bool, len(rows))
	covered := 0
	for _, tup := range tuples {
		for ri, row := range rows {
			if prop_matchRow(row, tup) {
				reached[ri] = true
				if !row.Guarded {
					covered++
					break
				}
			}
		}
	}
	missing := len(tuples) - covered
	var wantShadowed []int
	for ri, r := range reached {
		if !r {
			wantShadowed = append(wantShadowed, ri)
		}
	}
	gotShadowed := append([]int(nil), res.ShadowedRows...)
	sort.Ints(gotShadowed)

	if res.TotalTuples != len(tuples) {
		t.Fatalf("%s: TotalTuples=%d, want %d", name, res.TotalTuples, len(tuples))
	}
	if res.Covered != covered {
		t.Fatalf("%s: Covered=%d, want %d (total=%d)", name, res.Covered, covered, len(tuples))
	}
	if res.MissingCount != missing {
		t.Fatalf("%s: MissingCount=%d, want %d", name, res.MissingCount, missing)
	}
	if res.Exhaustive != (missing == 0) {
		t.Fatalf("%s: Exhaustive=%v, want %v (missing=%d)", name, res.Exhaustive, missing == 0, missing)
	}
	if !reflect.DeepEqual(gotShadowed, wantShadowed) && !(len(gotShadowed) == 0 && len(wantShadowed) == 0) {
		t.Fatalf("%s: ShadowedRows=%v, want %v", name, gotShadowed, wantShadowed)
	}
	if missing > 0 && len(res.Witnesses) == 0 {
		t.Fatalf("%s: missing=%d but no uncovered witnesses reported", name, missing)
	}
	for _, w := range res.Witnesses {
		tup, ok := prop_parseWitnessTuple(w, len(cols))
		if !ok {
			t.Fatalf("%s: could not parse reported witness %q (arity=%d)", name, w, len(cols))
		}
		for ri, row := range rows {
			if !row.Guarded && prop_matchRow(row, tup) {
				t.Fatalf("%s: reported uncovered witness %q is actually matched by unguarded row %d", name, w, ri)
			}
		}
	}
}

func TestProp_CompleteMatching(t *testing.T) {
	prof := prop_profile()
	boolCol := spec.CoverageColumn{Name: "b", IsBool: true}
	choiceCol := spec.CoverageColumn{
		Name: "c",
		Variants: []spec.CoverageVariant{
			{Name: "A"},
			{Name: "B", Arity: 1, SubColumns: []spec.CoverageColumn{{Name: "x", IsBool: true}}},
			{Name: "C", Impossible: true},
		},
	}
	rangeCol := spec.CoverageColumn{
		Name:      "r",
		HasRange:  true,
		RangeLow:  big.NewInt(0),
		RangeHigh: big.NewInt(3),
	}

	// Structured cases.
	prop_checkMatrixOracle(t, "empty_bool", []spec.CoverageColumn{boolCol}, nil, prof)
	prop_checkMatrixOracle(t, "guarded_only", []spec.CoverageColumn{boolCol}, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.WildPat{}}, Guarded: true},
	}, prof)
	prop_checkMatrixOracle(t, "guarded_then_wild", []spec.CoverageColumn{boolCol}, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}}, Guarded: true},
		{Index: 1, Patterns: []spec.Pattern{&spec.WildPat{}}},
	}, prof)
	prop_checkMatrixOracle(t, "impossible_gadt_variant", []spec.CoverageColumn{choiceCol}, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.CtorPat{Name: "A"}}},
		{Index: 1, Patterns: []spec.Pattern{&spec.CtorPat{Name: "B", Args: []spec.Pattern{&spec.WildPat{}}}}},
	}, prof)
	prop_checkMatrixOracle(t, "range_split_complete", []spec.CoverageColumn{rangeCol}, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.RangePat{Low: &spec.IntLitExpr{Raw: "0"}, High: &spec.IntLitExpr{Raw: "1"}}}},
		{Index: 1, Patterns: []spec.Pattern{&spec.RangePat{Low: &spec.IntLitExpr{Raw: "2"}, High: &spec.IntLitExpr{Raw: "3"}}}},
		{Index: 2, Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.IntLitExpr{Raw: "2"}}}}, // shadowed
	}, prof)
	prop_checkMatrixOracle(t, "range_split_gap", []spec.CoverageColumn{rangeCol}, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.IntLitExpr{Raw: "0"}}}},
		{Index: 1, Patterns: []spec.Pattern{&spec.RangePat{Low: &spec.IntLitExpr{Raw: "2"}, High: &spec.IntLitExpr{Raw: "3"}}}},
	}, prof)

	// Chapter 08 5x5x2 guide matrix (complete and missing the 4th arm).
	roleCol := spec.CoverageColumn{
		Name: "role",
		Variants: []spec.CoverageVariant{
			{Name: "Implement"}, {Name: "Design"}, {Name: "Plan"}, {Name: "Research"}, {Name: "Review"},
		},
	}
	tierCol := spec.CoverageColumn{
		Name: "tier",
		Variants: []spec.CoverageVariant{
			{Name: "Unspecified"}, {Name: "Trivial"}, {Name: "Standard"}, {Name: "Complex"}, {Name: "Critical"},
		},
	}
	guideCols := []spec.CoverageColumn{roleCol, tierCol, boolCol}
	guideRows := []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Design"}, &spec.WildPat{}, &spec.WildPat{}}},
		{Index: 1, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Implement"}, &spec.WildPat{}, &spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}}},
		{Index: 2, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Implement"}, &spec.CtorPat{Name: "Trivial"}, &spec.LitPat{Expr: &spec.BoolLitExpr{Value: false}}}},
		{Index: 3, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Implement"}, &spec.WildPat{}, &spec.LitPat{Expr: &spec.BoolLitExpr{Value: false}}}},
		{Index: 4, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Plan"}, &spec.WildPat{}, &spec.WildPat{}}},
		{Index: 5, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Research"}, &spec.WildPat{}, &spec.WildPat{}}},
		{Index: 6, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Review"}, &spec.WildPat{}, &spec.WildPat{}}},
	}
	prop_checkMatrixOracle(t, "guide_complete_50", guideCols, guideRows, prof)
	guideMissing := append(append([]spec.CoverageRow(nil), guideRows[:3]...), guideRows[4:]...)
	for i := range guideMissing {
		guideMissing[i].Index = i
	}
	prop_checkMatrixOracle(t, "guide_missing_4", guideCols, guideMissing, prof)

	// 250 deterministic random finite matrices.
	rng := rand.New(rand.NewSource(1052026))
	randPat := func(col spec.CoverageColumn) spec.Pattern {
		if rng.Intn(4) == 0 {
			return &spec.WildPat{}
		}
		if col.IsBool {
			return &spec.LitPat{Expr: &spec.BoolLitExpr{Value: rng.Intn(2) == 1}}
		}
		if col.HasRange {
			lo := col.RangeLow.Int64()
			hi := col.RangeHigh.Int64()
			span := int(hi - lo + 1)
			a := lo + int64(rng.Intn(span))
			if rng.Intn(2) == 0 {
				return &spec.LitPat{Expr: &spec.IntLitExpr{Raw: strconv.FormatInt(a, 10)}}
			}
			b := lo + int64(rng.Intn(span))
			if a > b {
				a, b = b, a
			}
			return &spec.RangePat{
				Low:  &spec.IntLitExpr{Raw: strconv.FormatInt(a, 10)},
				High: &spec.IntLitExpr{Raw: strconv.FormatInt(b, 10)},
			}
		}
		v := col.Variants[rng.Intn(len(col.Variants))]
		var args []spec.Pattern
		for range v.SubColumns {
			if rng.Intn(3) == 0 {
				args = append(args, &spec.WildPat{})
			} else {
				args = append(args, &spec.LitPat{Expr: &spec.BoolLitExpr{Value: rng.Intn(2) == 1}})
			}
		}
		return &spec.CtorPat{Name: v.Name, Args: args}
	}
	pool := []spec.CoverageColumn{boolCol, choiceCol, rangeCol}
	for tc := 0; tc < 250; tc++ {
		ncols := 1 + rng.Intn(3)
		cols := make([]spec.CoverageColumn, ncols)
		for i := range cols {
			cols[i] = pool[rng.Intn(len(pool))]
		}
		nrows := rng.Intn(9)
		rows := make([]spec.CoverageRow, nrows)
		for ri := range rows {
			pats := make([]spec.Pattern, ncols)
			for ci := range pats {
				pats[ci] = randPat(cols[ci])
			}
			rows[ri] = spec.CoverageRow{
				Index:    ri,
				Patterns: pats,
				Guarded:  rng.Intn(5) == 0,
			}
		}
		prop_checkMatrixOracle(t, fmt.Sprintf("rand_%d", tc), cols, rows, prof)
	}
}

// ---------------------------------------------------------------------------
// 6. TestProp_NoImplicitDisclosure (Chapter 10, property 6)
// ---------------------------------------------------------------------------

func TestProp_NoImplicitDisclosure(t *testing.T) {
	prof := prop_profile()
	cfg := prop_evalCfg()

	t.Run("non_interference_holds", func(t *testing.T) {
		const src = `fari 4
refrain pub_only(pub_n: Range<0,100>, pub_flag: Bool, sec_flag: Bool @ {alice}, sec_n: Range<0,100> @ {alice}) -> Range<0,100> ! {}
    if pub_flag
        return pub_n
    end
    return 0
end
`
		mod := prop_checkAndVerify(t, "prop_ni_ok.fari", src, prof)
		privVariants := [][]interp.Value{
			{interp.BoolVal(false), interp.UintVal(0)},
			{interp.BoolVal(true), interp.UintVal(0)},
			{interp.BoolVal(false), interp.UintVal(42)},
			{interp.BoolVal(true), interp.UintVal(99)},
		}
		for _, pubN := range []uint64{0, 7, 100} {
			for _, pubFlag := range []bool{false, true} {
				ni, err := interp.CheckNonInterference(
					mod,
					"pub_only",
					[]interp.Value{interp.UintVal(pubN), interp.BoolVal(pubFlag)},
					privVariants,
					cfg,
				)
				if err != nil {
					t.Fatalf("CheckNonInterference(%d,%v) error: %v", pubN, pubFlag, err)
				}
				if !ni.Holds || ni.Counterexample != nil {
					t.Fatalf("CheckNonInterference(%d,%v) failed: counterexample=%+v", pubN, pubFlag, ni.Counterexample)
				}
				if ni.Runs != len(privVariants) {
					t.Fatalf("CheckNonInterference(%d,%v) runs=%d, want %d", pubN, pubFlag, ni.Runs, len(privVariants))
				}
			}
		}
	})

	t.Run("non_interference_oracle_catches_leak", func(t *testing.T) {
		// Return type is labeled @ {alice}, so statically allowed to depend on sec;
		// CheckNonInterference treats return value as an observable and must detect divergence.
		const src = `fari 4
refrain secret_echo(pub: Bool, sec: Bool @ {alice}) -> Bool @ {alice} ! {}
    return sec
end
`
		mod := prop_checkAndVerify(t, "prop_ni_secret_ret.fari", src, prof)
		ni, err := interp.CheckNonInterference(
			mod,
			"secret_echo",
			[]interp.Value{interp.BoolVal(true)},
			[][]interp.Value{{interp.BoolVal(false)}, {interp.BoolVal(true)}},
			cfg,
		)
		if err != nil {
			t.Fatalf("CheckNonInterference error: %v", err)
		}
		if ni.Holds || ni.Counterexample == nil {
			t.Fatalf("expected CheckNonInterference to detect divergence on secret_echo, got Holds=%v", ni.Holds)
		}
	})

	t.Run("implicit_flow_rejected_f4_flow", func(t *testing.T) {
		leaks := []struct {
			name string
			src  string
		}{
			{
				name: "branch_play_constant",
				src: `fari 4
refrain leak_play(sec: Bool @ {alice}) -> Unit ! {play}
    if sec
        play(0)
    end
    return ()
end
`,
			},
			{
				name: "branch_return_constant",
				src: `fari 4
refrain leak_ret(sec: Bool @ {alice}) -> UInt ! {}
    return if sec then 1 else 2
end
`,
			},
			{
				name: "early_return_fallthrough_sink",
				src: `fari 4
refrain leak_early(sec: Bool @ {alice}) -> Unit ! {play}
    if sec
        return ()
    end
    play(0)
    return ()
end
`,
			},
			{
				name: "publish_checksum_of_secret",
				src: `fari 4
refrain leak_pub(sec: UInt @ {alice}) -> Unit ! {publish}
    publish(checksum(sec))
    return ()
end
`,
			},
		}
		for _, tc := range leaks {
			t.Run(tc.name, func(t *testing.T) {
				_, err := fari4.CheckWithProfile([]byte(tc.src), tc.name+".fari", prof)
				prop_assertDiag(t, tc.name, err, spec.ErrFlow)
			})
		}
	})
}

// ---------------------------------------------------------------------------
// 7. TestProp_CodecLaws (Chapter 10, property 7)
// ---------------------------------------------------------------------------

func TestProp_CodecLaws(t *testing.T) {
	reg := spelling.NewRegistry()
	g16Ty := &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16}
	g64Ty := &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}
	tokTy := &spec.TPrim{Kind: spec.PrimToken}

	t.Run("exhaustive_64_glyphs", func(t *testing.T) {
		for g := 0; g < 64; g++ {
			gu := uint8(g)
			enc, err := reg.EncodePacked1(g64Ty, gu)
			if err != nil || len(enc) != 1 || enc[0] != gu {
				t.Fatalf("Glyph<64> encode(%d) = (%x, %v)", gu, enc, err)
			}
			dec, err := reg.DecodePacked1(g64Ty, enc)
			if err != nil || dec != gu {
				t.Fatalf("Glyph<64> decode(%x) = (%v, %v), want %d", enc, dec, err, gu)
			}
			tok, err := spelling.WidenGlyphToToken(gu)
			if err != nil {
				t.Fatalf("WidenGlyphToToken(%d) failed: %v", gu, err)
			}
			back, err := spelling.NarrowTokenToGlyph64(tok)
			if err != nil || back != gu {
				t.Fatalf("NarrowTokenToGlyph64(%d) = (%d, %v), want %d", tok, back, err, gu)
			}
			if g < 16 {
				n16, err := spelling.NarrowGlyph64ToGlyph16(gu)
				if err != nil || n16 != gu {
					t.Fatalf("NarrowGlyph64ToGlyph16(%d) = (%d, %v)", gu, n16, err)
				}
				w64, err := spelling.WidenGlyph16ToGlyph64(n16)
				if err != nil || w64 != gu {
					t.Fatalf("WidenGlyph16ToGlyph64(%d) = (%d, %v)", n16, w64, err)
				}
				e16, err := reg.EncodePacked1(g16Ty, gu)
				if err != nil || len(e16) != 1 {
					t.Fatalf("Glyph<16> encode(%d) = (%x, %v)", gu, e16, err)
				}
				d16, err := reg.DecodePacked1(g16Ty, e16)
				if err != nil || d16 != gu {
					t.Fatalf("Glyph<16> decode(%x) = (%v, %v)", e16, d16, err)
				}
				spelled := notation.Spell([]uint16{uint16(gu)})
				parsed, err := notation.Parse(spelled)
				if err != nil || len(parsed) != 1 || parsed[0] != uint16(gu) {
					t.Fatalf("notation round-trip(%d): spelled=%q parsed=%v err=%v", gu, spelled, parsed, err)
				}
				if _, err := notation.Frequency(uint16(gu)); err != nil {
					t.Fatalf("notation.Frequency(%d) failed: %v", gu, err)
				}
			} else {
				if _, err := spelling.NarrowGlyph64ToGlyph16(gu); err == nil {
					t.Fatalf("expected NarrowGlyph64ToGlyph16(%d) to fail", gu)
				}
				if _, err := reg.EncodePacked1(g16Ty, gu); err == nil {
					t.Fatalf("expected Glyph<16> encode(%d) to fail", gu)
				}
				if _, err := reg.DecodePacked1(g16Ty, []byte{gu}); err == nil {
					t.Fatalf("expected Glyph<16> decode(%d) to fail", gu)
				}
			}
		}
		for g := 64; g <= 255; g++ {
			gu := uint8(g)
			if _, err := reg.EncodePacked1(g64Ty, gu); err == nil {
				t.Fatalf("expected Glyph<64> encode(%d) to fail", gu)
			}
			if _, err := reg.DecodePacked1(g64Ty, []byte{gu}); err == nil {
				t.Fatalf("expected Glyph<64> decode(%d) to fail", gu)
			}
			if _, err := spelling.WidenGlyphToToken(gu); err == nil {
				t.Fatalf("expected WidenGlyphToToken(%d) to fail", gu)
			}
		}
	})

	t.Run("exhaustive_65536_tokens", func(t *testing.T) {
		for tv := 0; tv <= 65535; tv++ {
			tok := uint16(tv)
			enc, err := reg.EncodePacked1(tokTy, tok)
			if err != nil || len(enc) != 2 || binary.BigEndian.Uint16(enc) != tok {
				t.Fatalf("Token encode(%d) = (%x, %v)", tok, enc, err)
			}
			dec, err := reg.DecodePacked1(tokTy, enc)
			if err != nil || dec != tok {
				t.Fatalf("Token decode(%x) = (%v, %v), want %d", enc, dec, err, tok)
			}
			_, err64 := spelling.NarrowTokenToGlyph64(tok)
			if (err64 == nil) != (tv < 64) {
				t.Fatalf("NarrowTokenToGlyph64(%d): err=%v, want ok=%v", tok, err64, tv < 64)
			}
			_, err16 := spelling.NarrowTokenToGlyph16(tok)
			if (err16 == nil) != (tv < 16) {
				t.Fatalf("NarrowTokenToGlyph16(%d): err=%v, want ok=%v", tok, err16, tv < 16)
			}
		}
		allBytes := make([]byte, 256)
		for i := range allBytes {
			allBytes[i] = byte(i)
		}
		nib := spelling.BytesToNibbles(allBytes)
		back, err := spelling.NibblesToBytes(nib)
		if err != nil || !bytes.Equal(back, allBytes) {
			t.Fatalf("nibble round-trip over 0..255 failed: err=%v", err)
		}
		if _, err := spelling.NibblesToBytes(nib[:len(nib)-1]); err == nil {
			t.Fatalf("expected odd-length nibble slice to fail")
		}
		badNib := append([]uint16(nil), nib...)
		badNib[0] = 16
		if _, err := spelling.NibblesToBytes(badNib); err == nil {
			t.Fatalf("expected nibble symbol 16 to fail")
		}
	})

	t.Run("packed1_nested_and_mutations", func(t *testing.T) {
		choiceID := spec.NominalID{Module: "prop", Name: "Payload", Lineage: 1}
		recID := spec.NominalID{Module: "prop", Name: "Envelope", Lineage: 2}
		msTy := &spec.TQuantity{Dim: spec.DimBase(spec.DimBaseMS), Low: spec.NatConst(0), High: spec.NatConst(1000)}
		bytesDimTy := &spec.TQuantity{Dim: spec.DimBase(spec.DimBaseBytes), Low: spec.NatConst(0), High: spec.NatConst(1000)}
		asciiTy := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(8)}
		winTy := &spec.TSeq{Elem: spec.NewRange(spec.NatConst(10), spec.NatConst(20)), Low: spec.NatConst(0), High: spec.NatConst(3)}
		vecTy := &spec.TSeq{Elem: g64Ty, Low: spec.NatConst(2), High: spec.NatConst(2)}

		reg.RegisterChoice(spec.ChoiceDefIR{
			ID: choiceID,
			Variants: []spec.VariantIR{
				{Name: "Empty", Tag: 0},
				{Name: "Msg", Tag: 1, Fields: []spec.FieldIR{
					{Name: "text", Type: asciiTy, FieldID: 1},
					{Name: "items", Type: winTy, FieldID: 2},
				}},
			},
		})
		reg.RegisterRecord(spec.RecordDefIR{
			ID: recID,
			Fields: []spec.FieldIR{
				{Name: "flag", Type: &spec.TPrim{Kind: spec.PrimBool}, FieldID: 1},
				{Name: "delay", Type: msTy, FieldID: 2},
				{Name: "pair", Type: &spec.TTuple{Elems: []spec.Type{tokTy, vecTy}}, FieldID: 3},
				{Name: "opt", Type: &spec.TOption{Elem: &spec.TNominal{ID: choiceID}}, FieldID: 4},
				{Name: "res", Type: &spec.TResult{Ok: &spec.TRecord{Fields: []spec.RowField{
					{Name: "k", Type: spec.NewRange(spec.NatConst(0), spec.NatConst(5))},
				}}, Err: asciiTy}, FieldID: 5},
			},
		})

		envTy := &spec.TNominal{ID: recID}
		desc, diag := reg.DerivePacked1(envTy, "bytes", spec.Span{})
		if diag != nil {
			t.Fatalf("DerivePacked1(Envelope) failed: %v", diag)
		}
		if !desc.Canonical || desc.Digest == "" {
			t.Fatalf("expected canonical descriptor with non-empty digest, got %+v", desc)
		}

		// Dimension sensitivity: identical interval with ms vs bytes must produce distinct codec digests.
		dMS, d1 := reg.DerivePacked1(msTy, "bytes", spec.Span{})
		dBytes, d2 := reg.DerivePacked1(bytesDimTy, "bytes", spec.Span{})
		if d1 != nil || d2 != nil {
			t.Fatalf("DerivePacked1 quantity failed: %v / %v", d1, d2)
		}
		if dMS.Digest == dBytes.Digest {
			t.Fatalf("expected distinct Packed1 digests for ms vs bytes quantities, both %q", dMS.Digest)
		}

		sample := map[string]any{
			"flag":  true,
			"delay": uint64(250),
			"pair":  []any{uint16(0x1234), []any{uint8(7), uint8(63)}},
			"opt": spelling.ChoiceValue{
				Tag: 1,
				Fields: []any{
					spelling.ChoiceValue{
						Tag: 1,
						Fields: []any{
							[]byte("ok"),
							[]any{uint64(10), uint64(20)},
						},
					},
				},
			},
			"res": spelling.ChoiceValue{
				Tag:    0,
				Fields: []any{map[string]any{"k": uint64(3)}},
			},
		}
		enc, err := reg.EncodePacked1(envTy, sample)
		if err != nil {
			t.Fatalf("EncodePacked1(sample) failed: %v", err)
		}
		if uint64(len(enc)) < desc.MinUnits || uint64(len(enc)) > desc.MaxUnits {
			t.Fatalf("encoded length %d outside descriptor bounds [%d, %d]", len(enc), desc.MinUnits, desc.MaxUnits)
		}
		dec, err := reg.DecodePacked1(envTy, enc)
		if err != nil {
			t.Fatalf("DecodePacked1(sample) failed: %v", err)
		}
		reenc, err := reg.EncodePacked1(envTy, dec)
		if err != nil || !bytes.Equal(reenc, enc) {
			t.Fatalf("re-encode mismatch: err=%v orig=%x reenc=%x", err, enc, reenc)
		}

		// Truncation: every strict prefix must fail.
		for k := 0; k < len(enc); k++ {
			if _, err := reg.DecodePacked1(envTy, enc[:k]); err == nil {
				t.Fatalf("truncation at %d/%d was unexpectedly accepted", k, len(enc))
			}
		}
		// Trailing padding must fail.
		for _, pad := range [][]byte{{0x00}, {0xff}, {0x00, 0x00}} {
			if _, err := reg.DecodePacked1(envTy, append(prop_cloneBytes(enc), pad...)); err == nil {
				t.Fatalf("trailing padding %x was unexpectedly accepted", pad)
			}
		}
		// Non-canonical bool byte (first byte of Envelope).
		for _, b := range []byte{2, 3, 128, 255} {
			mut := prop_cloneBytes(enc)
			mut[0] = b
			if _, err := reg.DecodePacked1(envTy, mut); err == nil {
				t.Fatalf("non-canonical bool byte 0x%02x was accepted", b)
			}
		}
		// Invalid Option tag (offset 1 bool + 8 delay + 2 token + 2 vec = 13).
		badOpt := prop_cloneBytes(enc)
		badOpt[13] = 2
		if _, err := reg.DecodePacked1(envTy, badOpt); err == nil {
			t.Fatalf("invalid Option tag 2 was accepted")
		}
		// Invalid choice tag (offset 14).
		badChoice := prop_cloneBytes(enc)
		badChoice[14] = 5
		if _, err := reg.DecodePacked1(envTy, badChoice); err == nil {
			t.Fatalf("invalid choice tag 5 was accepted")
		}
		// Invalid length prefix on Ascii<1,8> (below min=1 and above max=8).
		if _, err := reg.DecodePacked1(asciiTy, []byte{0}); err == nil {
			t.Fatalf("Ascii<1,8> length 0 was accepted")
		}
		if _, err := reg.DecodePacked1(asciiTy, append([]byte{9}, bytes.Repeat([]byte{'a'}, 9)...)); err == nil {
			t.Fatalf("Ascii<1,8> length 9 was accepted")
		}
		// Non-printable ASCII byte rejected.
		if _, err := reg.DecodePacked1(asciiTy, []byte{1, 0x01}); err == nil {
			t.Fatalf("Ascii<1,8> control byte 0x01 was accepted")
		}
		// Out-of-range quantity rejected.
		for _, badV := range []uint64{9, 21} {
			buf := binary.BigEndian.AppendUint64([]byte{1}, badV)
			if _, err := reg.DecodePacked1(winTy, buf); err == nil {
				t.Fatalf("Range<10,20> value %d was accepted", badV)
			}
		}
		// Non-minimal varint rejected for length prefix and choice tag and helper.
		if _, _, err := spec.DecodeMinimalUvarint([]byte{0x80, 0x00}); err == nil {
			t.Fatalf("DecodeMinimalUvarint accepted non-minimal 0x80 0x00")
		}
		if _, err := reg.DecodePacked1(winTy, []byte{0x80, 0x00}); err == nil {
			t.Fatalf("DecodePacked1 accepted non-minimal varint length 0x80 0x00")
		}
		if _, err := reg.DecodePacked1(&spec.TNominal{ID: choiceID}, []byte{0x80, 0x00}); err == nil {
			t.Fatalf("DecodePacked1 accepted non-minimal varint tag 0x80 0x00")
		}
		// Static dimension mismatch rejected by checker.
		const badDimSrc = `fari 4
refrain want_ms(d: Quantity<ms,0,100>) -> Quantity<ms,0,100> ! {}
    return d
end
refrain bad(b: Quantity<bytes,0,100>) -> Quantity<ms,0,100> ! {}
    return want_ms(b)
end
`
		if _, err := fari4.CheckWithProfile([]byte(badDimSrc), "prop_bad_dim.fari", prop_profile()); err == nil {
			t.Fatalf("expected dimension mismatch bytes -> ms to be rejected")
		}
	})

	t.Run("preserved_reemit", func(t *testing.T) {
		rawSrc := []byte("fari 4\n# comment preserved verbatim\n\na <say><00>\n")
		toks, err := spelling.EncodeNectereGrammar(rawSrc)
		if err != nil {
			t.Fatalf("EncodeNectereGrammar failed: %v", err)
		}
		desc := spelling.NectereGrammarDescriptor(uint64(len(toks) + 16))
		pres, err := spelling.DecodePreservedGrammar(toks, desc)
		if err != nil {
			t.Fatalf("DecodePreservedGrammar failed: %v", err)
		}
		if !pres.Intact() {
			t.Fatalf("expected Preserved.Intact() == true")
		}
		if !bytes.Equal(pres.Value(), rawSrc) {
			t.Fatalf("Preserved.Value() mismatch: got %q want %q", pres.Value(), rawSrc)
		}
		re, err := pres.Reemit()
		if err != nil || !spelling.SameTokens(re, toks) {
			t.Fatalf("Preserved.Reemit() mismatch: err=%v len=%d/%d", err, len(re), len(toks))
		}
		// Mutating caller's input slice must not corrupt Preserved reemit.
		toksCopy := append([]uint16(nil), toks...)
		toks[0] ^= 1
		re2, err := pres.Reemit()
		if err != nil || !spelling.SameTokens(re2, toksCopy) {
			t.Fatalf("Preserved.Reemit() was aliased to caller buffer: err=%v", err)
		}
		// Invalid input (NUL high byte) rejected by DecodePreserved.
		if _, err := spelling.DecodePreserved([]uint16{0x0041}, desc, spelling.DecodeNectereGrammar); err == nil {
			t.Fatalf("expected NUL-high-byte grammar token to fail DecodePreserved")
		}
	})
}

// ---------------------------------------------------------------------------
// 8. TestProp_Quiescence (Chapter 10, property 8)
// ---------------------------------------------------------------------------

func TestProp_Quiescence(t *testing.T) {
	prof := prop_profile()
	sp := spec.Span{}

	t.Run("animation_deadline_bound", func(t *testing.T) {
		const deadline int64 = 1000
		anim, d := cost.NewAnimation("fade", deadline, 100, prof, sp)
		if d != nil {
			t.Fatalf("NewAnimation failed: %v", d)
		}
		if rd := anim.RequestChildRestart("child", sp); rd == nil {
			t.Fatalf("expected descendant restart to be rejected")
		}
		var fired int
		for now := int64(0); now < deadline; now += 250 {
			if anim.Step(now) {
				fired++
			}
		}
		if fired == 0 {
			t.Fatalf("expected animation to take at least one sample before deadline")
		}
		// Deadline is inclusive (nowNS > deadline stops); stepping past deadline stops permanently.
		if anim.Step(deadline + 1) {
			t.Fatalf("animation fired at t=%d past inclusive deadline %d", deadline+1, deadline)
		}
		if !anim.Stopped {
			t.Fatalf("expected animation Stopped=true at t=%d past deadline %d", deadline+1, deadline)
		}
		samplesAtStop := anim.Samples
		for now := deadline + 2; now <= deadline+10000; now += 137 {
			if anim.Step(now) {
				t.Fatalf("animation fired at t=%d past deadline %d", now, deadline)
			}
		}
		if anim.Samples != samplesAtStop {
			t.Fatalf("animation samples grew after stop: %d -> %d", samplesAtStop, anim.Samples)
		}
	})

	t.Run("animation_sample_cap_and_compact", func(t *testing.T) {
		anim, d := cost.NewAnimation("pulse", 1_000_000, 3, prof, sp)
		if d != nil {
			t.Fatalf("NewAnimation failed: %v", d)
		}
		for i := 0; i < 3; i++ {
			if !anim.Step(int64(i * 10)) {
				t.Fatalf("expected sample %d to execute", i)
			}
		}
		for now := int64(30); now <= 5000; now += 50 {
			if anim.Step(now) {
				t.Fatalf("animation exceeded sample cap 3 at t=%d", now)
			}
		}
		if !anim.Stopped || anim.Samples != 3 {
			t.Fatalf("expected Stopped=true Samples=3, got Stopped=%v Samples=%d", anim.Stopped, anim.Samples)
		}
		if _, cd := cost.NewAnimation("compact_anim", 100, 1, spec.CompactProfile(), sp); cd == nil || cd.Code != spec.ErrBudget {
			t.Fatalf("expected CompactProfile animation rejection with F4-BUDGET, got %v", cd)
		}
	})

	t.Run("surface_horizon_quiescence", func(t *testing.T) {
		s := cost.NewSurface("main", "A")
		gen := s.Generation
		// Coalescing burst A -> B -> A earns zero commits.
		if !s.Stage(gen, "B", cost.Rect{}) || !s.Stage(gen, "A", cost.Rect{}) {
			t.Fatalf("Stage failed on active surface")
		}
		if s.Tick(10) {
			t.Fatalf("expected zero commit for A->B->A burst")
		}
		if s.CommitCount != 0 {
			t.Fatalf("CommitCount=%d, want 0", s.CommitCount)
		}
		// Enqueue delayed replies up to horizon H=500.
		if !s.EnqueueDelayedReply(gen, 100, "B", cost.Rect{}) {
			t.Fatalf("EnqueueDelayedReply(100) failed")
		}
		if !s.EnqueueDelayedReply(gen, 300, "C", cost.Rect{}) {
			t.Fatalf("EnqueueDelayedReply(300) failed")
		}
		if !s.EnqueueDelayedReply(gen, 500, "D", cost.Rect{}) {
			t.Fatalf("EnqueueDelayedReply(500) failed")
		}
		for now := int64(20); now <= 500; now += 20 {
			s.Tick(now)
		}
		if s.Displayed != "D" {
			t.Fatalf("expected Displayed=%q at horizon, got %q", "D", s.Displayed)
		}
		commitsAtHorizon := s.CommitCount
		// Advance past horizon + 10000 with no external input: zero new commits, zero active handles.
		for now := int64(501); now <= 10500; now += 97 {
			if s.Tick(now) {
				t.Fatalf("unexpected commit at t=%d past horizon 500", now)
			}
		}
		if s.CommitCount != commitsAtHorizon {
			t.Fatalf("CommitCount grew past horizon: %d -> %d", commitsAtHorizon, s.CommitCount)
		}
		if s.ActiveHandles() != 0 {
			t.Fatalf("expected 0 active handles at quiescence, got %d", s.ActiveHandles())
		}
	})

	t.Run("detach_cancellation", func(t *testing.T) {
		s := cost.NewSurface("modal", "init")
		genBefore := s.Generation
		if !s.Stage(genBefore, "pending", cost.Rect{}) {
			t.Fatalf("Stage before Detach failed")
		}
		if !s.EnqueueDelayedReply(genBefore, 200, "late1", cost.Rect{}) {
			t.Fatalf("EnqueueDelayedReply(200) failed")
		}
		if !s.EnqueueDelayedReply(genBefore, 400, "late2", cost.Rect{}) {
			t.Fatalf("EnqueueDelayedReply(400) failed")
		}
		if s.ActiveHandles() == 0 {
			t.Fatalf("expected active handles before Detach")
		}
		s.Detach()
		if !s.Detached {
			t.Fatalf("expected Detached=true")
		}
		if s.Generation <= genBefore {
			t.Fatalf("expected Generation to advance on Detach: %d -> %d", genBefore, s.Generation)
		}
		if s.ActiveHandles() != 0 {
			t.Fatalf("expected 0 active handles immediately after Detach, got %d", s.ActiveHandles())
		}
		if s.Stage(genBefore, "stale", cost.Rect{}) || s.Stage(s.Generation, "after", cost.Rect{}) {
			t.Fatalf("Stage succeeded on detached surface")
		}
		if s.EnqueueDelayedReply(genBefore, 600, "stale") || s.EnqueueDelayedReply(s.Generation, 600, "after") {
			t.Fatalf("EnqueueDelayedReply succeeded on detached surface")
		}
		for now := int64(0); now <= 5000; now += 100 {
			if s.Tick(now) {
				t.Fatalf("detached surface committed at t=%d", now)
			}
		}
		if s.CommitCount != 0 || s.Displayed != "init" || s.ActiveHandles() != 0 {
			t.Fatalf("detached surface mutated: commits=%d displayed=%q handles=%d",
				s.CommitCount, s.Displayed, s.ActiveHandles())
		}
	})
}

// ---------------------------------------------------------------------------
// 9. TestProp_BackendAgreement (Chapter 10, property 9)
// ---------------------------------------------------------------------------

const prop_modelGuideSrc = `fari 4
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

const prop_multiVariantSrc = `fari 4
choice Role
    Implement
    Design
    Review
end

choice Mode
    Fast
    Safe
end

type Score = Range<0,100>
opaque Line = Utf8<1,1024> derives Data

choice Outcome
    Grant(score: Score, note: Line)
    Deny(reason: Line)
    Defer
end

decision decide(r: Role, m: Mode, allow: Bool) -> Outcome ! {}
    return match r | m | allow
        Design    | Safe | true  -> Grant(100, line("approved"))
        Design    | Fast | true  -> Grant(0, line("zero-score grant"))
        Design    | _    | false -> Deny(line("blocked"))
        Implement | _    | true  -> Grant(50, line("ok"))
        Implement | _    | false -> Defer
        Review    | Safe | _     -> Grant(80, line("review"))
        Review    | Fast | _     -> Deny(line("fast review denied"))
    end
end
`

func prop_findChoiceID(t *testing.T, mod *spec.ModuleIR, name string) spec.NominalID {
	t.Helper()
	for _, c := range mod.Choices {
		if c.ID.Name == name {
			return c.ID
		}
	}
	t.Fatalf("choice %q not found in module %q", name, mod.Module)
	return spec.NominalID{}
}

func TestProp_BackendAgreement(t *testing.T) {
	prof := prop_profile()
	cfg := prop_evalCfg()

	t.Run("model_guide_50_and_multi_variant", func(t *testing.T) {
		guideMod := prop_checkAndVerify(t, "guide.fari", prop_modelGuideSrc, prof)
		mvMod := prop_checkAndVerify(t, "multi.fari", prop_multiVariantSrc, prof)

		plain1, d := codegen.EmitGoLibrary(guideMod, codegen.LibraryOptions{Package: "guideplain", OptimizeTable: false})
		if d != nil {
			t.Fatalf("EmitGoLibrary(guideplain) failed: %v", d)
		}
		plain2, d := codegen.EmitGoLibrary(guideMod, codegen.LibraryOptions{Package: "guideplain", OptimizeTable: false})
		if d != nil {
			t.Fatalf("EmitGoLibrary(guideplain, repeat) failed: %v", d)
		}
		if !bytes.Equal(plain1, plain2) {
			t.Fatalf("EmitGoLibrary(guideplain) is non-deterministic")
		}
		tbl, d := codegen.EmitGoLibrary(guideMod, codegen.LibraryOptions{Package: "guidetbl", OptimizeTable: true})
		if d != nil {
			t.Fatalf("EmitGoLibrary(guidetbl) failed: %v", d)
		}
		mvPlain, d := codegen.EmitGoLibrary(mvMod, codegen.LibraryOptions{Package: "mvplain", OptimizeTable: false})
		if d != nil {
			t.Fatalf("EmitGoLibrary(mvplain) failed: %v", d)
		}
		mvTbl, d := codegen.EmitGoLibrary(mvMod, codegen.LibraryOptions{Package: "mvtbl", OptimizeTable: true})
		if d != nil {
			t.Fatalf("EmitGoLibrary(mvtbl) failed: %v", d)
		}

		tmp := t.TempDir()
		write := func(rel string, data []byte) {
			p := filepath.Join(tmp, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", p, err)
			}
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatalf("write %s: %v", p, err)
			}
		}
		write("go.mod", []byte("module propcheck\n\ngo 1.22\n"))
		write("guideplain/guide.go", plain1)
		write("guidetbl/guide.go", tbl)
		write("mvplain/multi.go", mvPlain)
		write("mvtbl/multi.go", mvTbl)

		const driver = `package main

import (
	"encoding/json"
	"fmt"
	"os"

	"propcheck/guideplain"
	"propcheck/guidetbl"
	"propcheck/mvplain"
	"propcheck/mvtbl"
)

type guideRow struct {
	Key     string ` + "`json:\"key\"`" + `
	Variant string ` + "`json:\"variant\"`" + `
	Score   uint64 ` + "`json:\"score\"`" + `
	Text    string ` + "`json:\"text\"`" + `
}

type report struct {
	GuidePlain []guideRow ` + "`json:\"guide_plain\"`" + `
	GuideTbl   []guideRow ` + "`json:\"guide_tbl\"`" + `
	MVPlain    []guideRow ` + "`json:\"mv_plain\"`" + `
	MVTbl      []guideRow ` + "`json:\"mv_tbl\"`" + `
}

func fail(msg string, args ...any) {
	fmt.Fprintf(os.Stderr, msg+"\n", args...)
	os.Exit(1)
}

func main() {
	// Zero-value tags must be rejected at the Go library boundary.
	if _, err := guideplain.NewWork(0, guideplain.TierUnspecified, false); err == nil {
		fail("expected zero Role tag to be rejected")
	}
	if _, err := guideplain.NewWork(guideplain.RoleImplement, 0, false); err == nil {
		fail("expected zero Tier tag to be rejected")
	}
	var zeroAdv guideplain.Advice
	if err := zeroAdv.Validate(); err == nil {
		fail("expected zero Advice to be rejected")
	}

	roleNames := []string{"Implement", "Design", "Plan", "Research", "Review"}
	tierNames := []string{"Unspecified", "Trivial", "Standard", "Complex", "Critical"}
	var rep report

	for ri, rn := range roleNames {
		for ti, tn := range tierNames {
			for _, ro := range []bool{false, true} {
				key := fmt.Sprintf("%s|%s|%v", rn, tn, ro)
				wp, err := guideplain.NewWork(guideplain.Role(ri+1), guideplain.Tier(ti+1), ro)
				if err != nil {
					fail("plain NewWork(%s): %v", key, err)
				}
				ap, err := guideplain.Assignment(wp)
				if err != nil {
					fail("plain Assignment(%s): %v", key, err)
				}
				rep.GuidePlain = append(rep.GuidePlain, unpackAdvicePlain(key, ap))

				wt, err := guidetbl.NewWork(guidetbl.Role(ri+1), guidetbl.Tier(ti+1), ro)
				if err != nil {
					fail("tbl NewWork(%s): %v", key, err)
				}
				at, err := guidetbl.Assignment(wt)
				if err != nil {
					fail("tbl Assignment(%s): %v", key, err)
				}
				rep.GuideTbl = append(rep.GuideTbl, unpackAdviceTbl(key, at))
			}
		}
	}

	mvRoles := []string{"Implement", "Design", "Review"}
	mvModes := []string{"Fast", "Safe"}
	for ri, rn := range mvRoles {
		for mi, mn := range mvModes {
			for _, allow := range []bool{false, true} {
				key := fmt.Sprintf("%s|%s|%v", rn, mn, allow)
				op, err := mvplain.Decide(mvplain.Role(ri+1), mvplain.Mode(mi+1), allow)
				if err != nil {
					fail("mvplain Decide(%s): %v", key, err)
				}
				rep.MVPlain = append(rep.MVPlain, unpackOutcomePlain(key, op))

				ot, err := mvtbl.Decide(mvtbl.Role(ri+1), mvtbl.Mode(mi+1), allow)
				if err != nil {
					fail("mvtbl Decide(%s): %v", key, err)
				}
				rep.MVTbl = append(rep.MVTbl, unpackOutcomeTbl(key, ot))
			}
		}
	}

	if err := json.NewEncoder(os.Stdout).Encode(rep); err != nil {
		fail("encode: %v", err)
	}
}

func unpackAdvicePlain(key string, a guideplain.Advice) guideRow {
	switch a.Tag() {
	case guideplain.AdviceTagRecommend:
		sc, _ := a.RecommendScore()
		br, _ := a.RecommendBrief()
		return guideRow{Key: key, Variant: "Recommend", Score: uint64(sc), Text: br.String()}
	case guideplain.AdviceTagDecline:
		rs, _ := a.DeclineReason()
		return guideRow{Key: key, Variant: "Decline", Text: rs.String()}
	default:
		fail("unexpected plain Advice tag %d", a.Tag())
		return guideRow{}
	}
}

func unpackAdviceTbl(key string, a guidetbl.Advice) guideRow {
	switch a.Tag() {
	case guidetbl.AdviceTagRecommend:
		sc, _ := a.RecommendScore()
		br, _ := a.RecommendBrief()
		return guideRow{Key: key, Variant: "Recommend", Score: uint64(sc), Text: br.String()}
	case guidetbl.AdviceTagDecline:
		rs, _ := a.DeclineReason()
		return guideRow{Key: key, Variant: "Decline", Text: rs.String()}
	default:
		fail("unexpected tbl Advice tag %d", a.Tag())
		return guideRow{}
	}
}

func unpackOutcomePlain(key string, o mvplain.Outcome) guideRow {
	switch o.Tag() {
	case mvplain.OutcomeTagGrant:
		sc, _ := o.GrantScore()
		nt, _ := o.GrantNote()
		return guideRow{Key: key, Variant: "Grant", Score: uint64(sc), Text: nt.String()}
	case mvplain.OutcomeTagDeny:
		rs, _ := o.DenyReason()
		return guideRow{Key: key, Variant: "Deny", Text: rs.String()}
	case mvplain.OutcomeTagDefer:
		return guideRow{Key: key, Variant: "Defer"}
	default:
		fail("unexpected mvplain Outcome tag %d", o.Tag())
		return guideRow{}
	}
}

func unpackOutcomeTbl(key string, o mvtbl.Outcome) guideRow {
	switch o.Tag() {
	case mvtbl.OutcomeTagGrant:
		sc, _ := o.GrantScore()
		nt, _ := o.GrantNote()
		return guideRow{Key: key, Variant: "Grant", Score: uint64(sc), Text: nt.String()}
	case mvtbl.OutcomeTagDeny:
		rs, _ := o.DenyReason()
		return guideRow{Key: key, Variant: "Deny", Text: rs.String()}
	case mvtbl.OutcomeTagDefer:
		return guideRow{Key: key, Variant: "Defer"}
	default:
		fail("unexpected mvtbl Outcome tag %d", o.Tag())
		return guideRow{}
	}
}
`
		write("main.go", []byte(driver))

		cmd := exec.Command("go", "run", ".")
		cmd.Dir = tmp
		cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("compiled Go library driver failed: %v\noutput:\n%s", err, string(out))
		}

		type row struct {
			Key     string `json:"key"`
			Variant string `json:"variant"`
			Score   uint64 `json:"score"`
			Text    string `json:"text"`
		}
		var rep struct {
			GuidePlain []row `json:"guide_plain"`
			GuideTbl   []row `json:"guide_tbl"`
			MVPlain    []row `json:"mv_plain"`
			MVTbl      []row `json:"mv_tbl"`
		}
		if err := json.Unmarshal(out, &rep); err != nil {
			t.Fatalf("unmarshal driver output: %v\nraw: %s", err, string(out))
		}
		if len(rep.GuidePlain) != 50 || len(rep.GuideTbl) != 50 {
			t.Fatalf("expected 50 guide rows, got plain=%d tbl=%d", len(rep.GuidePlain), len(rep.GuideTbl))
		}

		roleID := prop_findChoiceID(t, guideMod, "Role")
		tierID := prop_findChoiceID(t, guideMod, "Tier")
		roleNames := []string{"Implement", "Design", "Plan", "Research", "Review"}
		tierNames := []string{"Unspecified", "Trivial", "Standard", "Complex", "Critical"}
		idx := 0
		for ri, rn := range roleNames {
			for ti, tn := range tierNames {
				for _, ro := range []bool{false, true} {
					w := interp.RecordVal(map[string]interp.Value{
						"role":      interp.CtorVal(roleID, rn, uint32(ri)),
						"tier":      interp.CtorVal(tierID, tn, uint32(ti)),
						"read_only": interp.BoolVal(ro),
					})
					res, err := interp.Eval(guideMod, "assignment", []interp.Value{w}, cfg)
					if err != nil {
						t.Fatalf("interp.Eval(%s|%s|%v) failed: %v", rn, tn, ro, err)
					}
					prop_assertNormalOrReturn(t, "guide", res)
					got := prop_unpackInterpChoice(t, fmt.Sprintf("%s|%s|%v", rn, tn, ro), res.Value)
					if got != row(rep.GuidePlain[idx]) {
						t.Fatalf("guide plain mismatch at %s: interp=%+v go=%+v", got.Key, got, rep.GuidePlain[idx])
					}
					if got != row(rep.GuideTbl[idx]) {
						t.Fatalf("guide table mismatch at %s: interp=%+v go=%+v", got.Key, got, rep.GuideTbl[idx])
					}
					idx++
				}
			}
		}

		mvRoleID := prop_findChoiceID(t, mvMod, "Role")
		mvModeID := prop_findChoiceID(t, mvMod, "Mode")
		mvRoles := []string{"Implement", "Design", "Review"}
		mvModes := []string{"Fast", "Safe"}
		midx := 0
		for ri, rn := range mvRoles {
			for mi, mn := range mvModes {
				for _, allow := range []bool{false, true} {
					res, err := interp.Eval(mvMod, "decide", []interp.Value{
						interp.CtorVal(mvRoleID, rn, uint32(ri)),
						interp.CtorVal(mvModeID, mn, uint32(mi)),
						interp.BoolVal(allow),
					}, cfg)
					if err != nil {
						t.Fatalf("interp.Eval(decide %s|%s|%v) failed: %v", rn, mn, allow, err)
					}
					prop_assertNormalOrReturn(t, "mv", res)
					got := prop_unpackInterpChoice(t, fmt.Sprintf("%s|%s|%v", rn, mn, allow), res.Value)
					if got != row(rep.MVPlain[midx]) {
						t.Fatalf("mv plain mismatch at %s: interp=%+v go=%+v", got.Key, got, rep.MVPlain[midx])
					}
					if got != row(rep.MVTbl[midx]) {
						t.Fatalf("mv table mismatch at %s: interp=%+v go=%+v", got.Key, got, rep.MVTbl[midx])
					}
					midx++
				}
			}
		}
	})

	t.Run("simulated_receipt_cannot_pass_as_live", func(t *testing.T) {
		if d := spelling.CheckLiveReceipt(&spec.TSimulatedReceipt{Kind: "say"}, spec.Span{}); d == nil || d.Code != spec.ErrAuth {
			t.Fatalf("CheckLiveReceipt(TSimulatedReceipt): want F4-AUTH, got %v", d)
		}
		if d := spelling.CheckLiveReceipt(&spec.TDecodedEvent{Kind: "say"}, spec.Span{}); d == nil || d.Code != spec.ErrAuth {
			t.Fatalf("CheckLiveReceipt(TDecodedEvent): want F4-AUTH, got %v", d)
		}
		const src = `fari 4
refrain forge(r: SimulatedReceipt<say>) -> Bool ! {}
    return verify_receipt(r)
end
`
		_, err := fari4.CheckWithProfile([]byte(src), "prop_sim_receipt.fari", prof)
		prop_assertDiag(t, "SimulatedReceipt -> verify_receipt", err, spec.ErrAuth)

		res, err := fari4.Play([]byte("fari 4\na <say><00>\n"), "", prof)
		if err != nil {
			t.Fatalf("Play failed: %v", err)
		}
		if res.Provenance != interp.ProvenanceSimulated {
			t.Fatalf("expected ProvenanceSimulated, got %q", res.Provenance)
		}
	})
}

func prop_unpackInterpChoice(t *testing.T, key string, v interp.Value) struct {
	Key     string `json:"key"`
	Variant string `json:"variant"`
	Score   uint64 `json:"score"`
	Text    string `json:"text"`
} {
	t.Helper()
	out := struct {
		Key     string `json:"key"`
		Variant string `json:"variant"`
		Score   uint64 `json:"score"`
		Text    string `json:"text"`
	}{Key: key, Variant: v.Variant}
	switch len(v.Elems) {
	case 0:
	case 1:
		out.Text = v.Elems[0].Str
	case 2:
		out.Score = v.Elems[0].Uint
		out.Text = v.Elems[1].Str
	default:
		t.Fatalf("%s: unexpected choice arity %d (%+v)", key, len(v.Elems), v)
	}
	return out
}

// ---------------------------------------------------------------------------
// 10. TestProp_BoundedChecking (Chapter 10, property 10)
// ---------------------------------------------------------------------------

func prop_checkDeterministicReject(t *testing.T, name, src string, prof spec.Profile, wants ...spec.DiagCode) {
	t.Helper()
	var code1, code2 spec.DiagCode
	var msg1, msg2 string
	prop_runBounded(t, 5*time.Second, func() {
		_, err1 := fari4.CheckWithProfile([]byte(src), name, prof)
		prop_assertDiag(t, name+" (run 1)", err1, wants...)
		code1, _ = spec.DiagCodeOf(err1)
		msg1 = err1.Error()

		_, err2 := fari4.CheckWithProfile([]byte(src), name, prof)
		prop_assertDiag(t, name+" (run 2)", err2, wants...)
		code2, _ = spec.DiagCodeOf(err2)
		msg2 = err2.Error()
	})
	if code1 != code2 || msg1 != msg2 {
		t.Fatalf("%s: non-deterministic diagnostic across runs:\n  run1: %s %s\n  run2: %s %s", name, code1, msg1, code2, msg2)
	}
}

func TestProp_BoundedChecking(t *testing.T) {
	prof := prop_profile()

	t.Run("deep_type_nesting_option_80", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("fari 4\ntype Deep = ")
		for i := 0; i < 80; i++ {
			b.WriteString("Option<")
		}
		b.WriteString("Bool")
		for i := 0; i < 80; i++ {
			b.WriteString(">")
		}
		b.WriteString("\n")
		prop_checkDeterministicReject(t, "deep_option.fari", b.String(), prof, spec.ErrLimit)
	})

	t.Run("deep_type_nesting_tuple_80", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("fari 4\ntype DeepT = ")
		for i := 0; i < 80; i++ {
			b.WriteString("(Bool, ")
		}
		b.WriteString("Bool")
		for i := 0; i < 80; i++ {
			b.WriteString(")")
		}
		b.WriteString("\n")
		prop_checkDeterministicReject(t, "deep_tuple.fari", b.String(), prof, spec.ErrLimit)
	})

	t.Run("binders_gt32_refrain", func(t *testing.T) {
		var params []string
		for i := 0; i < 40; i++ {
			params = append(params, fmt.Sprintf("A%d: Data", i))
		}
		src := fmt.Sprintf("fari 4\nrefrain many<%s>(x: A0) -> A0 ! {}\n    return x\nend\n", strings.Join(params, ", "))
		prop_checkDeterministicReject(t, "many_binders.fari", src, prof, spec.ErrLimit)
	})

	t.Run("binders_gt32_record", func(t *testing.T) {
		var params []string
		for i := 0; i < 36; i++ {
			params = append(params, fmt.Sprintf("A%d: Data", i))
		}
		src := fmt.Sprintf("fari 4\nrecord Many<%s>\n    x : A0\nend\n", strings.Join(params, ", "))
		prop_checkDeterministicReject(t, "many_rec_binders.fari", src, prof, spec.ErrLimit)
	})

	t.Run("cyclic_row_equation", func(t *testing.T) {
		// Unifying { a: Bool, ..R } with { ..R } requires adding field `a` into its own row tail R.
		const src = `fari 4
refrain bad_row<R: Row>(c: Bool, x: { a: Bool, ..R }, y: { ..R }) -> Bool ! {}
    z = if c then x else y
    return c
end
`
		prop_checkDeterministicReject(t, "cyclic_row.fari", src, prof, spec.ErrRow, spec.ErrLimit)
	})

	t.Run("cyclic_row_nested_occurs", func(t *testing.T) {
		const src = `fari 4
refrain self_row<R: Row>(c: Bool, x: { a: { ..R }, ..R }, y: { ..R }) -> Bool ! {}
    z = if c then x else y
    return c
end
`
		prop_checkDeterministicReject(t, "cyclic_row_nested.fari", src, prof, spec.ErrRow, spec.ErrLimit)
	})

	t.Run("cyclic_type_alias", func(t *testing.T) {
		const src = `fari 4
type CycA = { next: CycB }
type CycB = { next: CycA }
`
		prop_checkDeterministicReject(t, "cyclic_alias.fari", src, prof, spec.ErrLimit, spec.ErrRow, spec.ErrType, spec.ErrRecur)
	})

	t.Run("huge_row_equation", func(t *testing.T) {
		var f1, f2 []string
		for i := 0; i < 200; i++ {
			f1 = append(f1, fmt.Sprintf("a%d: Bool", i))
			f2 = append(f2, fmt.Sprintf("b%d: Bool", i))
		}
		src := fmt.Sprintf(
			"fari 4\nrefrain huge<R: Row>(c: Bool, x: { %s, ..R }, y: { %s, ..R }) -> Bool ! {}\n    z = if c then x else y\n    return c\nend\n",
			strings.Join(f1, ", "),
			strings.Join(f2, ", "),
		)
		prop_checkDeterministicReject(t, "huge_row.fari", src, prof, spec.ErrLimit, spec.ErrRow)
	})
}

// ---------------------------------------------------------------------------
// 11. TestProp_EvidenceTampering (negative evidence tampering)
// ---------------------------------------------------------------------------

func TestProp_EvidenceTampering(t *testing.T) {
	prof := prop_profile()

	t.Run("type_return_annotation", func(t *testing.T) {
		const src = `fari 4
refrain flag() -> Bool ! {}
    return true
end
`
		mod := prop_checkAndVerify(t, "tamper_ret.fari", src, prof)
		mod.Refrains[0].Ret = spec.NewUInt()
		if err := fari4.VerifyModule(mod); err == nil {
			t.Fatalf("VerifyModule accepted tampered RefrainIR.Ret (Bool -> UInt)")
		}
	})

	t.Run("type_proof_cert", func(t *testing.T) {
		const src = `fari 4
refrain widen<N: Nat>(x: Range<0,N>) -> Range<0,100> ! {} where N <= 100
    return x
end
`
		mod := prop_checkAndVerify(t, "tamper_proof.fari", src, prof)
		if len(mod.Proofs) == 0 {
			// Attach a real verified ProofCert if this widening was discharged without recording one.
			prover := bounds.NewProver()
			n := spec.NatVar("N")
			cert, ok, d := prover.Prove([]spec.Constraint{spec.CLeq(n, spec.NatConst(10))}, spec.CLeq(n, spec.NatConst(20)), prof, spec.Span{})
			if d != nil || !ok {
				t.Fatalf("failed to generate proof cert: ok=%v d=%v", ok, d)
			}
			cert.ID = "p_synth"
			mod.Proofs = append(mod.Proofs, cert)
			if err := fari4.VerifyModule(mod); err != nil {
				t.Fatalf("VerifyModule rejected valid attached proof cert: %v", err)
			}
		}
		mod.Proofs[0].PremiseDigest = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		err := fari4.VerifyModule(mod)
		prop_assertDiag(t, "tampered ProofCert PremiseDigest", err, spec.ErrProof)

		mod2 := prop_checkAndVerify(t, "tamper_proof2.fari", src, prof)
		if len(mod2.Proofs) == 0 {
			prover := bounds.NewProver()
			n := spec.NatVar("N")
			cert, _, _ := prover.Prove([]spec.Constraint{spec.CLeq(n, spec.NatConst(10))}, spec.CLeq(n, spec.NatConst(20)), prof, spec.Span{})
			cert.ID = "p_synth"
			mod2.Proofs = append(mod2.Proofs, cert)
		}
		mod2.Proofs[0].Steps = nil
		err2 := fari4.VerifyModule(mod2)
		prop_assertDiag(t, "tampered ProofCert Steps", err2, spec.ErrProof)
	})

	t.Run("usage_drop_linear", func(t *testing.T) {
		ticketTy := prop_ticketType("tamp")
		mod := &spec.ModuleIR{
			Module:  "tamper_use",
			Profile: prof,
			Refrains: []spec.RefrainIR{
				{
					Name:    "consume",
					Args:    []spec.ParamIR{{Name: "t", Type: ticketTy}},
					Ret:     ticketTy,
					Effects: spec.PureEffects(),
					Body:    &spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
					Cost:    spec.ZeroCost(),
				},
			},
		}
		if err := fari4.VerifyModule(mod); err != nil {
			t.Fatalf("baseline usage module rejected: %v", err)
		}
		// Replace IRMove with IRDrop on linear ticket.
		mod.Refrains[0].Ret = &spec.TPrim{Kind: spec.PrimUnit}
		mod.Refrains[0].Body = &spec.IRDrop{Name: "t", Origin: "param#t", Type: ticketTy}
		err := fari4.VerifyModule(mod)
		prop_assertDiag(t, "tampered IRDrop on linear ticket", err, spec.ErrUse)
	})

	t.Run("usage_duplicate_move", func(t *testing.T) {
		ticketTy := prop_ticketType("tamp2")
		pairTy := &spec.TTuple{Elems: []spec.Type{ticketTy, ticketTy}}
		mod := &spec.ModuleIR{
			Module:  "tamper_use_dup",
			Profile: prof,
			Refrains: []spec.RefrainIR{
				{
					Name:    "dup",
					Args:    []spec.ParamIR{{Name: "t", Type: ticketTy}},
					Ret:     pairTy,
					Effects: spec.PureEffects(),
					Body: &spec.IRTuple{
						Elems: []spec.ExprIR{
							&spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
							&spec.IRMove{Name: "t", Origin: "param#t", Type: ticketTy},
						},
						Type: pairTy,
					},
					Cost: spec.ZeroCost(),
				},
			},
		}
		err := fari4.VerifyModule(mod)
		prop_assertDiag(t, "tampered duplicate IRMove", err, spec.ErrUse)
	})

	t.Run("codec_descriptor_digest", func(t *testing.T) {
		const src = `fari 4
refrain use_codec() -> Bool ! {}
    c = derive_packed1::<Bool>()
    return true
end
`
		mod := prop_checkAndVerify(t, "tamper_codec.fari", src, prof)
		if len(mod.CodecDescs) == 0 {
			t.Fatalf("expected derive_packed1 module to populate mod.CodecDescs")
		}
		mod.CodecDescs[0].Digest = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		if err := fari4.VerifyModule(mod); err == nil {
			t.Errorf("VerifyModule accepted tampered CodecDescs[0].Digest (expected rejection)")
		}
	})

	t.Run("codec_descriptor_bounds_and_desc_id", func(t *testing.T) {
		const src = `fari 4
refrain use_codec() -> Bool ! {}
    c = derive_packed1::<Bool>()
    return true
end
`
		mod := prop_checkAndVerify(t, "tamper_codec_bounds.fari", src, prof)
		if len(mod.CodecDescs) == 0 {
			t.Fatalf("expected mod.CodecDescs to be populated")
		}
		mod.CodecDescs[0].MinUnits = 999
		mod.CodecDescs[0].MaxUnits = 1
		if err := fari4.VerifyModule(mod); err == nil {
			t.Errorf("VerifyModule accepted inverted tampered CodecDescs[0] bounds [999, 1] (expected rejection)")
		}

		mod2 := prop_checkAndVerify(t, "tamper_codec_id.fari", src, prof)
		if prop_tamperAllCodecDescID(mod2.Refrains[0].Body, "forged-codec-digest-id") == 0 {
			t.Fatalf("expected TCodec node in derive_packed1 body")
		}
		if err := fari4.VerifyModule(mod2); err == nil {
			t.Errorf("VerifyModule accepted consistently forged TCodec.DescID on derive_packed1 IRPrim/IRLet (expected rejection)")
		}
	})

	t.Run("cost_inflated_steps", func(t *testing.T) {
		const src = `fari 4
opaque Line = Utf8<1,1024> derives Data
refrain work(b: Bool) -> Bool ! {}
    x = line("alpha")
    y = line("beta")
    if b
        return true
    end
    return false
end
`
		mod := prop_checkAndVerify(t, "tamper_cost_hi.fari", src, prof)
		if mod.Refrains[0].Cost.Cumulative == nil {
			mod.Refrains[0].Cost.Cumulative = map[string]*big.Int{}
		}
		mod.Refrains[0].Cost.Cumulative["steps"] = big.NewInt(999_999_999)
		err := fari4.VerifyModule(mod)
		prop_assertDiag(t, "inflated cost steps", err, spec.ErrBudget)
	})

	t.Run("cost_understated_steps", func(t *testing.T) {
		const src = `fari 4
opaque Line = Utf8<1,1024> derives Data
refrain work(b: Bool) -> Bool ! {}
    x = line("alpha")
    y = line("beta")
    if b
        return true
    end
    return false
end
`
		mod := prop_checkAndVerify(t, "tamper_cost_lo.fari", src, prof)
		orig := prop_big(mod.Refrains[0].Cost.Cumulative, "steps").Int64()
		if orig <= 0 {
			t.Fatalf("expected positive static step cost for work(), got %d", orig)
		}
		mod.Refrains[0].Cost.Cumulative["steps"] = big.NewInt(0)
		mod.Refrains[0].Cost.Depth = 0
		if err := fari4.VerifyModule(mod); err == nil {
			t.Errorf("VerifyModule accepted understated Cost.Cumulative[steps]=0 (was %d); expected rejection", orig)
		}
	})

	t.Run("cost_recursive_depth_mismatch", func(t *testing.T) {
		const src = `fari 4
refrain settle(b: Bool) -> Bool ! {} depth 3
    if b
        return settle(false)
    end
    return true
end
`
		mod := prop_checkAndVerify(t, "tamper_cost_rec.fari", src, prof)
		forgedDepth := uint64(20)
		mod.Refrains[0].Depth = &forgedDepth
		mod.Refrains[0].LocalCost = 999_999
		if err := fari4.VerifyModule(mod); err == nil {
			t.Errorf("VerifyModule accepted tampered recursive Depth=20 / LocalCost=999999 with unchanged small Cost; expected rejection")
		}
	})
}

func prop_tamperAllCodecDescID(expr spec.ExprIR, forged string) int {
	if expr == nil {
		return 0
	}
	n := 0
	if tc, ok := spec.Deref(expr.IRType()).(*spec.TCodec); ok {
		tc.DescID = forged
		n++
	}
	switch x := expr.(type) {
	case *spec.IRLet:
		if tc, ok := spec.Deref(x.BindTy).(*spec.TCodec); ok {
			tc.DescID = forged
			n++
		}
		n += prop_tamperAllCodecDescID(x.Value, forged)
		n += prop_tamperAllCodecDescID(x.Body, forged)
	case *spec.IRSeq:
		for _, s := range x.Steps {
			n += prop_tamperAllCodecDescID(s, forged)
		}
	case *spec.IRReturn:
		n += prop_tamperAllCodecDescID(x.Value, forged)
	}
	return n
}
