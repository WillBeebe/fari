package interp

import (
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func intConst(u uint64) *spec.IRConst {
	return &spec.IRConst{Kind: spec.ConstInt, Uint: u, Dim: spec.DimOne()}
}

func strConst(s string) *spec.IRConst {
	return &spec.IRConst{Kind: spec.ConstString, Str: s}
}

func boolConst(b bool) *spec.IRConst {
	return &spec.IRConst{Kind: spec.ConstBool, Bool: b}
}

func TestCheckedArithmetic_T03_13_T03_14(t *testing.T) {
	mod := &spec.ModuleIR{
		Module:  "arith",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "sub_underflow",
				Body: &spec.IRPrim{Op: "checked_sub", Args: []spec.ExprIR{intConst(0), intConst(1)}},
			},
			{
				Name: "div_zero",
				Body: &spec.IRPrim{Op: "checked_div", Args: []spec.ExprIR{intConst(4), intConst(0)}},
			},
			{
				Name: "add_overflow",
				Body: &spec.IRPrim{Op: "checked_add", Args: []spec.ExprIR{intConst(math.MaxUint64), intConst(1)}},
			},
			{
				Name: "mul_overflow",
				Body: &spec.IRPrim{Op: "checked_mul", Args: []spec.ExprIR{intConst(math.MaxUint64), intConst(2)}},
			},
			{
				Name: "pct_ok",
				Body: &spec.IRPrim{Op: "checked_percent", Args: []spec.ExprIR{intConst(3), intConst(4)}},
			},
		},
	}

	// T03-13: checked_sub(0,1) -> Err(Underflow)
	res, err := Eval(mod, "sub_underflow", nil, DefaultConfig())
	if err != nil {
		t.Fatalf("T03-13 unexpected error: %v", err)
	}
	if res.Provenance != ProvenanceSimulated || res.Value.Provenance != ProvenanceSimulated {
		t.Fatalf("expected simulated provenance, got %q / %q", res.Provenance, res.Value.Provenance)
	}
	if res.Value.Kind != ValCtor || res.Value.Variant != "Err" || len(res.Value.Elems) != 1 || res.Value.Elems[0].Variant != "Underflow" {
		t.Fatalf("T03-13 expected Err(Underflow), got %s", res.Value)
	}

	// T03-14: checked_div(4,0) -> Err(DivideByZero)
	res, err = Eval(mod, "div_zero", nil, DefaultConfig())
	if err != nil {
		t.Fatalf("T03-14 unexpected error: %v", err)
	}
	if res.Value.Kind != ValCtor || res.Value.Variant != "Err" || res.Value.Elems[0].Variant != "DivideByZero" {
		t.Fatalf("T03-14 expected Err(DivideByZero), got %s", res.Value)
	}

	// Overflow checks
	for _, fn := range []string{"add_overflow", "mul_overflow"} {
		res, err = Eval(mod, fn, nil, DefaultConfig())
		if err != nil {
			t.Fatalf("%s unexpected error: %v", fn, err)
		}
		if res.Value.Kind != ValCtor || res.Value.Variant != "Err" || res.Value.Elems[0].Variant != "Overflow" {
			t.Fatalf("%s expected Err(Overflow), got %s", fn, res.Value)
		}
	}

	// checked_percent(3, 4) -> Ok(75<percent>)
	res, err = Eval(mod, "pct_ok", nil, DefaultConfig())
	if err != nil {
		t.Fatalf("pct_ok unexpected error: %v", err)
	}
	if res.Value.Kind != ValCtor || res.Value.Variant != "Ok" || res.Value.Elems[0].Uint != 75 {
		t.Fatalf("pct_ok expected Ok(75), got %s", res.Value)
	}
}

func TestEncore_T04_13(t *testing.T) {
	// T04-13: encore 2 with three recoverable failures -> three attempts, handler once.
	mod := &spec.ModuleIR{
		Module:  "encore_test",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "retry_three",
				Body: &spec.IREncore{
					Retries: 2,
					Body: &spec.IRSeq{
						Steps: []spec.ExprIR{
							&spec.IRPrim{Op: "play_cue", Args: []spec.ExprIR{strConst("attempt")}},
							&spec.IRFail{Code: "net_err", Message: strConst("timeout")},
						},
					},
					ErrVar: "e",
					Handler: &spec.IRSeq{
						Steps: []spec.ExprIR{
							&spec.IRPrim{Op: "play_cue", Args: []spec.ExprIR{strConst("handled")}},
							&spec.IRVar{Name: "e"},
						},
					},
				},
			},
		},
	}

	res, err := Eval(mod, "retry_three", nil, DefaultConfig())
	if err != nil {
		t.Fatalf("T04-13 unexpected error: %v", err)
	}
	if res.Value.Kind != ValString || res.Value.Str != "net_err" {
		t.Fatalf("expected handler to return 'net_err', got %s", res.Value)
	}
	if res.Cost.Retries != 2 {
		t.Fatalf("expected 2 retries (3 attempts), got %d", res.Cost.Retries)
	}
	attempts, handled := 0, 0
	for _, ev := range res.Trace {
		if !ev.Simulated || ev.Provenance != ProvenanceSimulated {
			t.Fatalf("trace event missing simulated provenance: %+v", ev)
		}
		if ev.Kind == "play_cue" && ev.Message == `"attempt"` {
			attempts++
		}
		if ev.Kind == "play_cue" && ev.Message == `"handled"` {
			handled++
		}
	}
	if attempts != 3 || handled != 1 {
		t.Fatalf("T04-13 expected 3 attempts and 1 handler invocation, got attempts=%d handled=%d", attempts, handled)
	}
}

func TestUsingReverseOrderCleanupOnAllExits(t *testing.T) {
	mod := &spec.ModuleIR{
		Module:  "using_test",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "fail_with_two_usings",
				Body: &spec.IRUsing{
					Name:   "r1",
					Origin: "orig_r1",
					Value:  &spec.IRPrim{Op: "open_writer"},
					Body: &spec.IRUsing{
						Name:   "r2",
						Origin: "orig_r2",
						Value:  &spec.IRPrim{Op: "open_writer"},
						Body:   &spec.IRFail{Code: "boom"},
					},
				},
			},
		},
	}

	res, err := Eval(mod, "fail_with_two_usings", nil, DefaultConfig())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Exit.Tag != spec.ExitFail || res.FailCode != "boom" {
		t.Fatalf("expected fail:boom, got %s (%s)", res.Exit, res.FailCode)
	}
	if res.Cost.Cleanups != 2 {
		t.Fatalf("expected 2 cleanups, got %d", res.Cost.Cleanups)
	}
	if len(res.Trace) != 2 || res.Trace[0].Target != "r2" || res.Trace[1].Target != "r1" {
		t.Fatalf("expected reverse-order cleanup [r2, r1], got %+v", res.Trace)
	}
	if len(res.Audit.LiveLinear) != 0 {
		t.Fatalf("expected 0 live linear origins after using cleanup, got %v", res.Audit.LiveLinear)
	}
}

func TestLiveOriginInvariants_DuplicateMoveAndLeak(t *testing.T) {
	// 1. Duplicate move fails immediately with F4-USE.
	dupMod := &spec.ModuleIR{
		Module:  "dup_move",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "dup",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IRTuple{
					Elems: []spec.ExprIR{
						&spec.IRMove{Name: "w", Origin: "w1"},
						&spec.IRMove{Name: "w", Origin: "w1"},
					},
				},
			},
		},
	}
	_, err := Eval(dupMod, "dup", []Value{LinearHandleVal("w1", "writer", "open", "")}, DefaultConfig())
	code, ok := spec.DiagCodeOf(err)
	if !ok || code != spec.ErrUse {
		t.Fatalf("expected F4-USE on duplicate move, got %v", err)
	}

	// 2. Leaked linear origin on return fails with F4-USE.
	leakMod := &spec.ModuleIR{
		Module:  "leak",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "leak_fn",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: intConst(42),
			},
		},
	}
	_, err = Eval(leakMod, "leak_fn", []Value{LinearHandleVal("w1", "writer", "open", "")}, DefaultConfig())
	code, ok = spec.DiagCodeOf(err)
	if !ok || code != spec.ErrUse {
		t.Fatalf("expected F4-USE on leaked linear origin, got %v", err)
	}

	// 3. Affine origin may be dropped cleanly.
	affineMod := &spec.ModuleIR{
		Module:  "affine",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "drop_affine",
				Args: []spec.ParamIR{{Name: "a"}},
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{
						&spec.IRDrop{Name: "a", Origin: "a1"},
						intConst(7),
					},
				},
			},
		},
	}
	res, err := Eval(affineMod, "drop_affine", []Value{AffineHandleVal("a1", "ans", "pending", "")}, DefaultConfig())
	if err != nil {
		t.Fatalf("expected affine drop to succeed, got %v", err)
	}
	if res.Value.Uint != 7 || len(res.Audit.Dropped) != 1 || res.Audit.Dropped[0] != "a1" {
		t.Fatalf("unexpected affine drop result: val=%s audit=%+v", res.Value, res.Audit)
	}
}

func TestTallyAndAny_T05_24_To_T05_27(t *testing.T) {
	mod := &spec.ModuleIR{
		Module:  "conv",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				// T05-24: any returns a verified empty refer -> Some("")
				Name: "any_empty_refer",
				Body: &spec.IRPrim{
					Op: "any",
					Args: []spec.ExprIR{
						&spec.IRList{Elems: []spec.ExprIR{strConst("")}},
					},
				},
			},
			{
				// T05-25: any deadline with no winner -> None
				Name: "any_none",
				Body: &spec.IRPrim{
					Op: "any",
					Args: []spec.ExprIR{
						&spec.IRList{Elems: []spec.ExprIR{
							&spec.IRCtor{Variant: "None"},
							&spec.IRCtor{Variant: "None"},
						}},
					},
				},
			},
			{
				// T05-26 & T05-27: 5 members: yes, yes, no, empty which, missing -> R=4, V=3
				Name: "tally_majority",
				Args: []spec.ParamIR{{Name: "q"}},
				Body: &spec.IRLet{
					Name: "t",
					Value: &spec.IRPrim{
						Op: "tally",
						Args: []spec.ExprIR{
							&spec.IRList{Elems: []spec.ExprIR{
								&spec.IRCtor{Variant: "Some", Args: []spec.ExprIR{strConst("yes")}},
								&spec.IRCtor{Variant: "Some", Args: []spec.ExprIR{strConst("yes")}},
								&spec.IRCtor{Variant: "Some", Args: []spec.ExprIR{strConst("no")}},
								&spec.IRCtor{Variant: "Some", Args: []spec.ExprIR{strConst("")}},
								&spec.IRCtor{Variant: "None"},
							}},
						},
					},
					Body: &spec.IRTuple{
						Elems: []spec.ExprIR{
							&spec.IRField{Target: &spec.IRVar{Name: "t"}, Field: "R"},
							&spec.IRField{Target: &spec.IRVar{Name: "t"}, Field: "V"},
							&spec.IRPrim{Op: "majority", Args: []spec.ExprIR{
								&spec.IRVar{Name: "t"}, strConst("yes"), &spec.IRVar{Name: "q"},
							}},
						},
					},
				},
			},
		},
	}

	// T05-24
	res, err := Eval(mod, "any_empty_refer", nil, DefaultConfig())
	if err != nil {
		t.Fatalf("T05-24 error: %v", err)
	}
	if res.Value.Kind != ValCtor || res.Value.Variant != "Some" || res.Value.Elems[0].Str != "" {
		t.Fatalf("T05-24 expected Some(\"\"), got %s", res.Value)
	}

	// T05-25
	res, err = Eval(mod, "any_none", nil, DefaultConfig())
	if err != nil {
		t.Fatalf("T05-25 error: %v", err)
	}
	if res.Value.Kind != ValCtor || res.Value.Variant != "None" {
		t.Fatalf("T05-25 expected None, got %s", res.Value)
	}

	// T05-26: R=4, V=3, majority(yes, 3) == true
	res, err = Eval(mod, "tally_majority", []Value{UintVal(3)}, DefaultConfig())
	if err != nil {
		t.Fatalf("T05-26 error: %v", err)
	}
	if res.Value.Elems[0].Uint != 4 || res.Value.Elems[1].Uint != 3 || !res.Value.Elems[2].Bool {
		t.Fatalf("T05-26 expected (4, 3, true), got %s", res.Value)
	}

	// T05-27: R=4, V=3, majority(yes, 4) == false
	res, err = Eval(mod, "tally_majority", []Value{UintVal(4)}, DefaultConfig())
	if err != nil {
		t.Fatalf("T05-27 error: %v", err)
	}
	if res.Value.Elems[2].Bool {
		t.Fatalf("T05-27 expected majority(yes, 4) == false, got %s", res.Value)
	}
}

func TestFrameSendAndEvalModule(t *testing.T) {
	f1 := "0000000000000000000000000000000000000000000000000000000000000001"
	f2 := "0000000000000000000000000000000000000000000000000000000000000002"
	mod := &spec.ModuleIR{
		Module:  "script",
		Profile: spec.DefaultProfile(),
		TopLevel: []spec.ExprIR{
			&spec.IRFrameSend{Circuit: "c1", Sender: "a", Kind: "say", Glyphs: []uint16{1, 2}, FrameID: f1},
			&spec.IRFrameSend{Circuit: "c1", Sender: "b", Kind: "which", Glyphs: []uint16{3}, Ref: f1, FrameID: f2},
			&spec.IRServe{Route: "/health", Value: strConst("ok")},
		},
	}

	res, err := EvalModule(mod, DefaultConfig())
	if err != nil {
		t.Fatalf("EvalModule error: %v", err)
	}
	if res.Cost.FramesSent != 2 {
		t.Fatalf("expected 2 frames sent, got %d", res.Cost.FramesSent)
	}
	if res.Served["/health"].Str != "ok" {
		t.Fatalf("expected served /health=ok, got %v", res.Served)
	}
	if len(res.Trace) != 3 {
		t.Fatalf("expected 3 trace events (2 frames + 1 serve), got %d", len(res.Trace))
	}

	// Invalid grammar sequence (say with 0 glyphs) must be rejected with F4-PROTOCOL.
	badMod := &spec.ModuleIR{
		Module:  "bad_script",
		Profile: spec.DefaultProfile(),
		TopLevel: []spec.ExprIR{
			&spec.IRFrameSend{Circuit: "c1", Sender: "a", Kind: "say", Glyphs: nil, FrameID: f1},
		},
	}
	_, err = EvalModule(badMod, DefaultConfig())
	code, ok := spec.DiagCodeOf(err)
	if !ok || code != spec.ErrProtocol {
		t.Fatalf("expected F4-PROTOCOL on empty say, got %v", err)
	}
}

func TestDepthBoundedRecursionAndFuel(t *testing.T) {
	depth := uint64(2)
	mod := &spec.ModuleIR{
		Module:  "rec",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name:        "countdown",
				Args:        []spec.ParamIR{{Name: "n"}},
				Depth:       &depth,
				IsRecursive: true,
				Fallback:    99,
				Body: &spec.IRPrim{
					Op: "add",
					Args: []spec.ExprIR{
						intConst(1),
						&spec.IRApply{FnName: "countdown", Args: []spec.ExprIR{&spec.IRVar{Name: "n"}}},
					},
				},
			},
		},
	}

	res, err := Eval(mod, "countdown", []Value{UintVal(5)}, DefaultConfig())
	if err != nil {
		t.Fatalf("countdown error: %v", err)
	}
	// D=2 counts allowed body entries on a call chain: entry 1 -> entry 2 -> depth 0 fallback (99).
	// Result: 1 + (1 + 99) = 101 (docs/fari4/03-bounds.md:76).
	if res.Value.Uint != 101 {
		t.Fatalf("expected 101, got %s", res.Value)
	}

	// Exhaust fuel budget with MaxSteps=2.
	cfg := DefaultConfig()
	cfg.MaxSteps = 2
	_, err = Eval(mod, "countdown", []Value{UintVal(5)}, cfg)
	code, ok := spec.DiagCodeOf(err)
	if !ok || code != spec.ErrBudget {
		t.Fatalf("expected F4-BUDGET on tight step limit, got %v", err)
	}
}

func TestCheckNonInterference(t *testing.T) {
	mod := &spec.ModuleIR{
		Module:  "ni",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				// Safe: ignores private input
				Name: "safe_fn",
				Args: []spec.ParamIR{{Name: "pub"}, {Name: "priv"}},
				Body: &spec.IRPrim{Op: "add", Args: []spec.ExprIR{&spec.IRVar{Name: "pub"}, intConst(1)}},
			},
			{
				// Leaky: early failure depends on private input
				Name: "leaky_fn",
				Args: []spec.ParamIR{{Name: "pub"}, {Name: "priv"}},
				Body: &spec.IRIf{
					Cond: &spec.IRVar{Name: "priv"},
					Then: &spec.IRFail{Code: "secret_fail"},
					Else: &spec.IRVar{Name: "pub"},
				},
			},
		},
	}

	niRes, err := CheckNonInterference(
		mod, "safe_fn",
		[]Value{UintVal(10)},
		[][]Value{{BoolVal(false)}, {BoolVal(true)}},
		DefaultConfig(),
	)
	if err != nil {
		t.Fatalf("safe_fn NI error: %v", err)
	}
	if !niRes.Holds {
		t.Fatalf("expected safe_fn to satisfy non-interference, got counterexample: %+v", niRes.Counterexample)
	}

	niRes, err = CheckNonInterference(
		mod, "leaky_fn",
		[]Value{UintVal(10)},
		[][]Value{{BoolVal(false)}, {BoolVal(true)}},
		DefaultConfig(),
	)
	if err != nil {
		t.Fatalf("leaky_fn NI error: %v", err)
	}
	if niRes.Holds || niRes.Counterexample == nil || niRes.Counterexample.Dimension != "exit" {
		t.Fatalf("expected leaky_fn to fail NI on exit dimension, got %+v", niRes)
	}
}

func TestTempOriginsAccounting_CaseOpenHandleEncoreOnce(t *testing.T) {
	finishW := func(name string) spec.ExprIR {
		return &spec.IRPrim{Op: "finish_writer", Args: []spec.ExprIR{&spec.IRMove{Name: name}}}
	}
	mod := &spec.ModuleIR{
		Module:  "temps",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "pure_helper",
				Args: []spec.ParamIR{{Name: "x"}},
				Body: &spec.IRPrim{Op: "add", Args: []spec.ExprIR{&spec.IRVar{Name: "x"}, intConst(1)}},
			},
			{
				// Caller holds live linear w while calling a pure helper refrain.
				Name: "call_helper_holding_linear",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IRSeq{Steps: []spec.ExprIR{
					&spec.IRApply{FnName: "pure_helper", Args: []spec.ExprIR{intConst(41)}},
					finishW("w"),
				}},
			},
			{
				// IRCase matching a moved linear Option<Writer>.
				Name: "case_option_writer",
				Args: []spec.ParamIR{{Name: "opt"}},
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRMove{Name: "opt"}},
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.VarPat{Name: "w"}}}},
							Body:     finishW("w"),
						},
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "None"}},
							Body:     &spec.IRConst{Kind: spec.ConstUnit},
						},
					},
				},
			},
			{
				// IRCase with guard on copyable sibling field while linear handle stays in tempOrigins.
				Name: "case_guarded_tuple",
				Args: []spec.ParamIR{{Name: "pair"}},
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRMove{Name: "pair"}},
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{&spec.VarPat{Name: "w"}, &spec.VarPat{Name: "n"}}}},
							Guard:    &spec.IRPrim{Op: ">", Args: []spec.ExprIR{&spec.IRVar{Name: "n"}, intConst(10)}},
							Body:     &spec.IRSeq{Steps: []spec.ExprIR{finishW("w"), intConst(1)}},
						},
						{
							Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{&spec.VarPat{Name: "w"}, &spec.VarPat{Name: "n"}}}},
							Body:     &spec.IRSeq{Steps: []spec.ExprIR{finishW("w"), intConst(2)}},
						},
					},
				},
			},
			{
				// IRCase wildcard discarding a linear handle must fail F4-USE.
				Name: "case_discard_linear",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRMove{Name: "w"}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{&spec.WildPat{}}, Body: intConst(0)},
					},
				},
			},
			{
				// IROpen unpacking an existential wrapping a linear handle.
				Name: "open_existential_writer",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IROpen{
					Target:  &spec.IRPack{Value: &spec.IRMove{Name: "w"}},
					Skolem:  "K",
					Binding: "uw",
					Body:    finishW("uw"),
				},
			},
			{
				// IRHandle binding a linear failPayload into ErrVar.
				Name: "handle_linear_payload",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IRHandle{
					Body:    &spec.IRFail{Code: "e", Payload: &spec.IRMove{Name: "w"}},
					ErrVar:  "errw",
					Handler: finishW("errw"),
				},
			},
			{
				// IREncore (Retries=0) binding a linear failPayload into ErrVar.
				Name: "encore_linear_payload",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IREncore{
					Retries: 0,
					Body:    &spec.IRFail{Code: "e", Payload: &spec.IRMove{Name: "w"}},
					ErrVar:  "errw",
					Handler: finishW("errw"),
				},
			},
			{
				// Once closure capturing a linear handle constructed inside a tuple before being bound & called.
				Name: "once_in_tuple",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IRLet{
					Name: "tup",
					Value: &spec.IRTuple{Elems: []spec.ExprIR{
						&spec.IRClosure{
							Once:     true,
							Captures: []spec.IRCapture{{Name: "w", Move: true}},
							Body:     finishW("w"),
						},
						intConst(7),
					}},
					Body: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRMove{Name: "tup"}},
						Arms: []spec.IRCaseArm{
							{
								Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{&spec.VarPat{Name: "f"}, &spec.VarPat{Name: "n"}}}},
								Body: &spec.IRSeq{Steps: []spec.ExprIR{
									&spec.IRApply{Callee: &spec.IRMove{Name: "f"}},
									&spec.IRVar{Name: "n"},
								}},
							},
						},
					},
				},
			},
			{
				// Calling a Once closure twice fails F4-USE.
				Name: "once_called_twice",
				Body: &spec.IRLet{
					Name:  "f",
					Value: &spec.IRClosure{Once: true, Body: intConst(1)},
					Body: &spec.IRSeq{Steps: []spec.ExprIR{
						&spec.IRApply{Callee: &spec.IRVar{Name: "f"}},
						&spec.IRApply{Callee: &spec.IRVar{Name: "f"}},
					}},
				},
			},
			{
				// Later arg failure with linear arg outside using fails F4-USE.
				Name: "apply_fail_leaks_linear",
				Args: []spec.ParamIR{{Name: "w"}},
				Body: &spec.IRHandle{
					Body: &spec.IRApply{
						FnName: "pure_helper",
						Args:   []spec.ExprIR{&spec.IRMove{Name: "w"}, &spec.IRFail{Code: "boom"}},
					},
					Handler: intConst(0),
				},
			},
			{
				// Later arg failure with linear arg inside using unwinds cleanly once.
				Name: "apply_fail_using_cleans",
				Body: &spec.IRHandle{
					Body: &spec.IRUsing{
						Name:  "w",
						Value: &spec.IRPrim{Op: "open_writer"},
						Body: &spec.IRApply{
							FnName: "pure_helper",
							Args:   []spec.ExprIR{&spec.IRMove{Name: "w"}, &spec.IRFail{Code: "boom"}},
						},
					},
					Handler: intConst(9),
				},
			},
		},
	}

	okCases := []struct {
		fn   string
		args []Value
	}{
		{"call_helper_holding_linear", []Value{LinearHandleVal("w1", "writer", "open", "")}},
		{"case_option_writer", []Value{SomeVal(LinearHandleVal("w1", "writer", "open", ""))}},
		{"case_option_writer", []Value{NoneVal()}},
		{"case_guarded_tuple", []Value{TupleVal(LinearHandleVal("w1", "writer", "open", ""), UintVal(5))}},
		{"open_existential_writer", []Value{LinearHandleVal("w1", "writer", "open", "")}},
		{"handle_linear_payload", []Value{LinearHandleVal("w1", "writer", "open", "")}},
		{"encore_linear_payload", []Value{LinearHandleVal("w1", "writer", "open", "")}},
		{"once_in_tuple", []Value{LinearHandleVal("w1", "writer", "open", "")}},
	}
	for _, tc := range okCases {
		res, err := Eval(mod, tc.fn, tc.args, DefaultConfig())
		if err != nil {
			t.Fatalf("%s unexpected error: %v", tc.fn, err)
		}
		if len(res.Audit.LiveLinear) != 0 {
			t.Fatalf("%s left live linear origins: %v", tc.fn, res.Audit.LiveLinear)
		}
		if tc.fn == "case_guarded_tuple" && res.Value.Uint != 2 {
			t.Fatalf("case_guarded_tuple expected 2, got %s", res.Value)
		}
		if tc.fn == "once_in_tuple" && res.Value.Uint != 7 {
			t.Fatalf("once_in_tuple expected 7, got %s", res.Value)
		}
	}

	res, err := Eval(mod, "apply_fail_using_cleans", nil, DefaultConfig())
	if err != nil || res.Value.Uint != 9 || res.Cost.Cleanups != 1 {
		t.Fatalf("apply_fail_using_cleans: res=%+v err=%v", res, err)
	}

	errCases := []struct {
		fn   string
		args []Value
	}{
		{"case_discard_linear", []Value{LinearHandleVal("w1", "writer", "open", "")}},
		{"once_called_twice", nil},
		{"apply_fail_leaks_linear", []Value{LinearHandleVal("w1", "writer", "open", "")}},
	}
	for _, tc := range errCases {
		_, err := Eval(mod, tc.fn, tc.args, DefaultConfig())
		if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrUse {
			t.Fatalf("%s expected F4-USE, got %v", tc.fn, err)
		}
	}
}

func TestCompositeOwnershipChecks(t *testing.T) {
	mod := &spec.ModuleIR{
		Module:  "comp",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{Name: "leak_pair", Args: []spec.ParamIR{{Name: "p"}}, Body: intConst(1)},
			{Name: "copy_pair", Args: []spec.ParamIR{{Name: "p"}}, Body: &spec.IRCopy{Name: "p"}},
			{Name: "drop_pair", Args: []spec.ParamIR{{Name: "p"}}, Body: &spec.IRSeq{Steps: []spec.ExprIR{&spec.IRDrop{Name: "p"}, intConst(1)}}},
			{
				Name: "fn_capture_pair",
				Args: []spec.ParamIR{{Name: "p"}},
				Body: &spec.IRClosure{Once: false, Captures: []spec.IRCapture{{Name: "p", Move: false}}, Body: intConst(1)},
			},
			{
				Name: "fn_move_capture_pair",
				Args: []spec.ParamIR{{Name: "p"}},
				Body: &spec.IRClosure{Once: false, Captures: []spec.IRCapture{{Name: "p", Move: true}}, Body: intConst(1)},
			},
			{
				Name: "double_var_pair",
				Args: []spec.ParamIR{{Name: "p"}},
				Body: &spec.IRTuple{Elems: []spec.ExprIR{&spec.IRVar{Name: "p"}, &spec.IRVar{Name: "p"}}},
			},
		},
	}

	linPair := func() Value { return TupleVal(LinearHandleVal("w1", "writer", "open", ""), UintVal(1)) }
	for _, fn := range []string{"leak_pair", "copy_pair", "drop_pair", "fn_capture_pair", "fn_move_capture_pair", "double_var_pair"} {
		_, err := Eval(mod, fn, []Value{linPair()}, DefaultConfig())
		if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrUse {
			t.Fatalf("%s expected F4-USE, got %v", fn, err)
		}
	}

	// Duplicate origin inside a single composite arg must fail F4-USE.
	dup := TupleVal(LinearHandleVal("w1", "writer", "open", ""), LinearHandleVal("w1", "writer", "open", ""))
	if _, err := Eval(mod, "leak_pair", []Value{dup}, DefaultConfig()); err == nil {
		t.Fatalf("expected F4-USE on duplicate origin inside composite arg")
	}

	// Mixed (affine, linear) pair drop must fail F4-USE.
	mixed := TupleVal(AffineHandleVal("a1", "ans", "pending", ""), LinearHandleVal("w1", "writer", "open", ""))
	if _, err := Eval(mod, "drop_pair", []Value{mixed}, DefaultConfig()); err == nil {
		t.Fatalf("expected F4-USE dropping mixed (affine, linear) tuple")
	}

	// Pure affine pair drop succeeds.
	aff := TupleVal(AffineHandleVal("a1", "ans", "pending", ""), UintVal(1))
	res, err := Eval(mod, "drop_pair", []Value{aff}, DefaultConfig())
	if err != nil || len(res.Audit.Dropped) != 1 || res.Audit.Dropped[0] != "a1" {
		t.Fatalf("expected affine pair drop to succeed, res=%+v err=%v", res, err)
	}
}

func TestFrameSendStreamTailAndUsingNoDoubleClean(t *testing.T) {
	f1 := "0000000000000000000000000000000000000000000000000000000000000001"
	f2 := "0000000000000000000000000000000000000000000000000000000000000002"

	// Two-step IRSeq part -> end with NewTil/SpentTil must succeed without false-positive F4-USE.
	okMod := &spec.ModuleIR{
		Module:  "stream",
		Profile: spec.DefaultProfile(),
		TopLevel: []spec.ExprIR{
			&spec.IRFrameSend{Circuit: "c1", Sender: "a", Kind: "part", Glyphs: []uint16{1}, FrameID: f1, NewTil: "tail#1"},
			&spec.IRFrameSend{Circuit: "c1", Sender: "a", Kind: "end", Glyphs: []uint16{2}, Ref: f1, FrameID: f2, SpentTil: "tail#1"},
		},
	}
	res, err := EvalModule(okMod, DefaultConfig())
	if err != nil {
		t.Fatalf("part->end unexpected error: %v", err)
	}
	if len(res.Audit.LiveLinear) != 0 || len(res.Audit.Consumed) != 1 || res.Audit.Consumed[0] != "tail#1" {
		t.Fatalf("unexpected audit: %+v", res.Audit)
	}

	// Unclosed part with NewTil must fail F4-USE on module exit.
	leakMod := &spec.ModuleIR{
		Module:  "stream_leak",
		Profile: spec.DefaultProfile(),
		TopLevel: []spec.ExprIR{
			&spec.IRFrameSend{Circuit: "c1", Sender: "a", Kind: "part", Glyphs: []uint16{1}, FrameID: f1, NewTil: "tail#1"},
		},
	}
	if _, err := EvalModule(leakMod, DefaultConfig()); err == nil {
		t.Fatalf("expected F4-USE on unclosed stream tail")
	}

	// IRUsing must not double-clean an explicitly completed resource (04-resources.md:61).
	usingMod := &spec.ModuleIR{
		Module:  "using_done",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "explicit_finish",
				Body: &spec.IRUsing{
					Name:  "w",
					Value: &spec.IRPrim{Op: "open_writer"},
					Body:  &spec.IRPrim{Op: "finish_writer", Args: []spec.ExprIR{&spec.IRMove{Name: "w"}}},
				},
			},
			{
				Name: "inspect_then_finish",
				Body: &spec.IRUsing{
					Name:  "w",
					Value: &spec.IRPrim{Op: "open_writer"},
					Body: &spec.IRSeq{Steps: []spec.ExprIR{
						&spec.IRPrim{Op: "inspect", Args: []spec.ExprIR{&spec.IRVar{Name: "w"}}},
						&spec.IRPrim{Op: "finish_writer", Args: []spec.ExprIR{&spec.IRMove{Name: "w"}}},
					}},
				},
			},
		},
	}
	for _, fn := range []string{"explicit_finish", "inspect_then_finish"} {
		res, err := Eval(usingMod, fn, nil, DefaultConfig())
		if err != nil {
			t.Fatalf("%s error: %v", fn, err)
		}
		if res.Cost.Cleanups != 0 || len(res.Trace) != 0 {
			t.Fatalf("%s expected 0 cleanups and 0 trace events, got cleanups=%d trace=%+v", fn, res.Cost.Cleanups, res.Trace)
		}
	}
}

func TestDepthZeroFallbackAndLeftToRightApply(t *testing.T) {
	zero := uint64(0)
	mod := &spec.ModuleIR{
		Module:  "order",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name:     "d0",
				Args:     []spec.ParamIR{{Name: "x"}},
				Depth:    &zero,
				Fallback: 77,
				Body: &spec.IRSeq{Steps: []spec.ExprIR{
					&spec.IRPrim{Op: "play_cue", Args: []spec.ExprIR{strConst("should_not_run")}},
					intConst(1),
				}},
			},
			{
				Name: "ltr",
				Body: &spec.IRApply{
					Callee: &spec.IRSeq{Steps: []spec.ExprIR{
						&spec.IRPrim{Op: "play_cue", Args: []spec.ExprIR{strConst("callee")}},
						&spec.IRClosure{
							Params: []spec.ParamIR{{Name: "a"}, {Name: "b"}},
							Body:   &spec.IRPrim{Op: "add", Args: []spec.ExprIR{&spec.IRVar{Name: "a"}, &spec.IRVar{Name: "b"}}},
						},
					}},
					Args: []spec.ExprIR{
						&spec.IRSeq{Steps: []spec.ExprIR{
							&spec.IRPrim{Op: "play_cue", Args: []spec.ExprIR{strConst("arg1")}},
							intConst(10),
						}},
						&spec.IRSeq{Steps: []spec.ExprIR{
							&spec.IRPrim{Op: "play_cue", Args: []spec.ExprIR{strConst("arg2")}},
							intConst(20),
						}},
					},
				},
			},
		},
	}

	res, err := Eval(mod, "d0", []Value{UintVal(5)}, DefaultConfig())
	if err != nil || res.Value.Uint != 77 || len(res.Trace) != 0 {
		t.Fatalf("d0 expected fallback 77 with 0 body entries, res=%+v err=%v", res, err)
	}
	// Affine arg discarded cleanly on fallback.
	res, err = Eval(mod, "d0", []Value{AffineHandleVal("a1", "ans", "pending", "")}, DefaultConfig())
	if err != nil || res.Value.Uint != 77 {
		t.Fatalf("d0 affine expected 77, res=%+v err=%v", res, err)
	}
	// Linear arg rejected on fallback.
	if _, err := Eval(mod, "d0", []Value{LinearHandleVal("w1", "writer", "open", "")}, DefaultConfig()); err == nil {
		t.Fatalf("d0 linear expected F4-USE")
	}

	res, err = Eval(mod, "ltr", nil, DefaultConfig())
	if err != nil || res.Value.Uint != 30 {
		t.Fatalf("ltr expected 30, res=%+v err=%v", res, err)
	}
	if len(res.Trace) != 3 || res.Trace[0].Message != `"callee"` || res.Trace[1].Message != `"arg1"` || res.Trace[2].Message != `"arg2"` {
		t.Fatalf("expected left-to-right [callee, arg1, arg2], got %+v", res.Trace)
	}
}

func TestScopeEscapeAndPrimitives(t *testing.T) {
	f1 := "0000000000000000000000000000000000000000000000000000000000000001"
	f2 := "0000000000000000000000000000000000000000000000000000000000000002"
	mod := &spec.ModuleIR{
		Module:  "prims",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{Name: "escape_val", Args: []spec.ParamIR{{Name: "v"}}, Body: &spec.IRScope{Scope: "S1", Body: &spec.IRMove{Name: "v"}}},
			{
				Name: "escape_fail",
				Args: []spec.ParamIR{{Name: "v"}},
				Body: &spec.IRScope{Scope: "S1", Body: &spec.IRFail{Code: "e", Payload: &spec.IRMove{Name: "v"}}},
			},
			{
				Name: "scope_discharged",
				Args: []spec.ParamIR{{Name: "h"}},
				Body: &spec.IRScope{
					Scope: "S1",
					Body: &spec.IRSeq{Steps: []spec.ExprIR{
						&spec.IRPrim{Op: "finish_writer", Args: []spec.ExprIR{&spec.IRMove{Name: "h"}}},
						intConst(42),
					}},
				},
			},
			{
				Name: "scope_unanswered_which",
				Body: &spec.IRScope{
					Scope: "S1",
					Body: &spec.IRSeq{Steps: []spec.ExprIR{
						&spec.IRFrameSend{Circuit: "S1", Sender: "a", Kind: "say", Glyphs: []uint16{1}, FrameID: f1},
						&spec.IRFrameSend{Circuit: "S1", Sender: "b", Kind: "which", Ref: f1, FrameID: f2, NewAns: "ans#1"},
						intConst(5),
					}},
				},
			},
			{Name: "head_empty", Body: &spec.IRPrim{Op: "head", Args: []spec.ExprIR{&spec.IRList{}}}},
			{Name: "head_nonempty", Body: &spec.IRPrim{Op: "head", Args: []spec.ExprIR{&spec.IRList{Elems: []spec.ExprIR{intConst(10), intConst(20)}}}}},
			{Name: "first_of_empty", Body: &spec.IRPrim{Op: "first_of", Args: []spec.ExprIR{&spec.IRList{}}}},
			{
				Name: "append_lists",
				Body: &spec.IRPrim{Op: "append", Args: []spec.ExprIR{
					&spec.IRList{Elems: []spec.ExprIR{intConst(1), intConst(2)}},
					&spec.IRList{Elems: []spec.ExprIR{intConst(3), intConst(4)}},
				}},
			},
			{
				Name: "percent_of_t03_10",
				Body: &spec.IRPrim{Op: "percent_of", Args: []spec.ExprIR{
					&spec.IRConst{Kind: spec.ConstInt, Uint: 15, Dim: spec.DimBase(spec.DimBasePercent)},
					&spec.IRConst{Kind: spec.ConstInt, Uint: 11 * 1024 * 1024, Dim: spec.DimBase(spec.DimBaseBytes)},
				}},
			},
			{
				Name: "checked_percent_of_overflow",
				Body: &spec.IRPrim{Op: "checked_percent_of", Args: []spec.ExprIR{
					&spec.IRConst{Kind: spec.ConstInt, Uint: 200, Dim: spec.DimBase(spec.DimBasePercent)},
					&spec.IRConst{Kind: spec.ConstInt, Uint: math.MaxUint64, Dim: spec.DimOne()},
				}},
			},
			{
				Name: "percent_of_wide",
				Body: &spec.IRPrim{Op: "percent_of", Args: []spec.ExprIR{
					&spec.IRConst{Kind: spec.ConstInt, Uint: 50, Dim: spec.DimBase(spec.DimBasePercent)},
					&spec.IRConst{Kind: spec.ConstInt, Uint: math.MaxUint64, Dim: spec.DimOne()},
				}},
			},
			{
				Name: "dim_mismatch",
				Body: &spec.IRPrim{Op: "+", Args: []spec.ExprIR{
					&spec.IRConst{Kind: spec.ConstInt, Uint: 1, Dim: spec.DimBase(spec.DimBaseMS)},
					&spec.IRConst{Kind: spec.ConstInt, Uint: 1024, Dim: spec.DimBase(spec.DimBaseBytes)},
				}},
			},
			{
				Name: "checked_sub_dim_mismatch",
				Body: &spec.IRPrim{Op: "checked_sub", Args: []spec.ExprIR{
					&spec.IRConst{Kind: spec.ConstInt, Uint: 5, Dim: spec.DimBase(spec.DimBaseMS)},
					&spec.IRConst{Kind: spec.ConstInt, Uint: 1, Dim: spec.DimBase(spec.DimBaseBytes)},
				}},
			},
			{
				Name: "compose_patch",
				Args: []spec.ParamIR{{Name: "p1"}, {Name: "p2"}},
				Body: &spec.IRPrim{Op: "compose_patch", Args: []spec.ExprIR{&spec.IRVar{Name: "p1"}, &spec.IRVar{Name: "p2"}}},
			},
			{
				Name: "hedge_overflow",
				Body: &spec.IRPrim{Op: "plan_hedge", Args: []spec.ExprIR{intConst(math.MaxUint64), intConst(1), intConst(1)}},
			},
			{
				Name: "hedge_ok",
				Body: &spec.IRPrim{Op: "plan_hedge", Args: []spec.ExprIR{intConst(63), intConst(3), intConst(342)}},
			},
			{
				Name: "encore_max_uint64",
				Body: &spec.IREncore{
					Retries: math.MaxUint64,
					Body:    &spec.IRFail{Code: "e"},
					Handler: intConst(0),
				},
			},
			{
				Name: "unanimity_zero",
				Body: &spec.IRPrim{Op: "unanimity", Args: []spec.ExprIR{
					&spec.IRPrim{Op: "tally", Args: []spec.ExprIR{&spec.IRList{Elems: []spec.ExprIR{strConst("yes")}}}},
					strConst("yes"),
					intConst(0),
				}},
			},
		},
	}

	// Scope escape tests
	for _, v := range []Value{
		LinearHandleVal("h1", "writer", "open", "S1"),
		{Kind: ValPatch, Patch: &PatchData{Scope: "S1", From: "1", To: "2"}, Provenance: ProvenanceSimulated},
		TupleVal(UintVal(1), Value{Kind: ValPatch, Patch: &PatchData{Scope: "S1", From: "1", To: "2"}, Provenance: ProvenanceSimulated}),
		{Kind: ValTally, Tally: &TallyData{Round: "S1"}, Provenance: ProvenanceSimulated},
	} {
		for _, fn := range []string{"escape_val", "escape_fail"} {
			_, err := Eval(mod, fn, []Value{v}, DefaultConfig())
			if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrScope {
				t.Fatalf("%s(%s) expected F4-SCOPE, got %v", fn, v, err)
			}
		}
	}
	if res, err := Eval(mod, "scope_discharged", []Value{LinearHandleVal("h1", "writer", "open", "S1")}, DefaultConfig()); err != nil || res.Value.Uint != 42 {
		t.Fatalf("scope_discharged failed: res=%+v err=%v", res, err)
	}
	if res, err := Eval(mod, "scope_unanswered_which", nil, DefaultConfig()); err != nil || res.Value.Uint != 5 {
		t.Fatalf("scope_unanswered_which failed: res=%+v err=%v", res, err)
	}

	// head / first_of / append
	if res, err := Eval(mod, "head_empty", nil, DefaultConfig()); err != nil || res.Value.Variant != "None" {
		t.Fatalf("head_empty expected None, res=%+v err=%v", res, err)
	}
	if res, err := Eval(mod, "head_nonempty", nil, DefaultConfig()); err != nil || res.Value.Variant != "Some" || res.Value.Elems[0].Uint != 10 {
		t.Fatalf("head_nonempty expected Some(10), res=%+v err=%v", res, err)
	}
	if _, err := Eval(mod, "first_of_empty", nil, DefaultConfig()); err == nil {
		t.Fatalf("first_of_empty expected F4-BOUND")
	}
	if res, err := Eval(mod, "append_lists", nil, DefaultConfig()); err != nil || !res.Value.Equal(ListVal(UintVal(1), UintVal(2), UintVal(3), UintVal(4))) {
		t.Fatalf("append_lists expected [1,2,3,4], res=%+v err=%v", res, err)
	}

	// percent_of (T03-10) & wide intermediate
	res, err := Eval(mod, "percent_of_t03_10", nil, DefaultConfig())
	if err != nil || res.Value.Uint != 1730150 || !res.Value.Dim.Equal(spec.DimBase(spec.DimBaseBytes)) {
		t.Fatalf("T03-10 expected 1730150<bytes>, res=%+v err=%v", res, err)
	}
	if res, err := Eval(mod, "checked_percent_of_overflow", nil, DefaultConfig()); err != nil || res.Value.Variant != "Err" || res.Value.Elems[0].Variant != "Overflow" {
		t.Fatalf("checked_percent_of_overflow expected Err(Overflow), res=%+v err=%v", res, err)
	}
	if res, err := Eval(mod, "percent_of_wide", nil, DefaultConfig()); err != nil || res.Value.Uint != math.MaxUint64/2 {
		t.Fatalf("percent_of_wide expected MaxUint64/2, res=%+v err=%v", res, err)
	}

	// Dimension mismatch (T03-09)
	for _, fn := range []string{"dim_mismatch", "checked_sub_dim_mismatch"} {
		_, err := Eval(mod, fn, nil, DefaultConfig())
		if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrUnit {
			t.Fatalf("%s expected F4-UNIT, got %v", fn, err)
		}
	}

	// compose_patch (T07-10)
	p1 := Value{Kind: ValPatch, Patch: &PatchData{Scope: "S1", From: "1", To: "2"}, Provenance: ProvenanceSimulated}
	p3 := Value{Kind: ValPatch, Patch: &PatchData{Scope: "S1", From: "3", To: "4"}, Provenance: ProvenanceSimulated}
	if _, err := Eval(mod, "compose_patch", []Value{p1, p3}, DefaultConfig()); err == nil {
		t.Fatalf("T07-10 expected F4-SCOPE")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrScope {
		t.Fatalf("T07-10 expected F4-SCOPE, got %v", err)
	}

	// plan_hedge overflow & valid
	if _, err := Eval(mod, "hedge_overflow", nil, DefaultConfig()); err == nil {
		t.Fatalf("hedge_overflow expected F4-BOUND")
	}
	if res, err := Eval(mod, "hedge_ok", nil, DefaultConfig()); err != nil || res.Value.HedgePlan.Nodes != 1024 || res.Value.HedgePlan.Tickets != 65536 {
		t.Fatalf("hedge_ok expected 1024/65536, res=%+v err=%v", res, err)
	}

	// encore MaxUint64 must not wrap to 0 and skip body
	cfg := DefaultConfig()
	cfg.MaxSteps = 10
	if _, err := Eval(mod, "encore_max_uint64", nil, cfg); err == nil {
		t.Fatalf("encore_max_uint64 expected F4-BUDGET, not skipped body")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrBudget {
		t.Fatalf("encore_max_uint64 expected F4-BUDGET, got %v", err)
	}

	// unanimity quorum 0
	if _, err := Eval(mod, "unanimity_zero", nil, DefaultConfig()); err == nil {
		t.Fatalf("unanimity_zero expected F4-BOUND")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrBound {
		t.Fatalf("unanimity_zero expected F4-BOUND, got %v", err)
	}
}

func TestCheckNonInterference_GlyphsTargetAndTally(t *testing.T) {
	f1 := "0000000000000000000000000000000000000000000000000000000000000001"
	mod := &spec.ModuleIR{
		Module:  "ni_trace",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "leak_glyphs",
				Args: []spec.ParamIR{{Name: "priv"}},
				Body: &spec.IRIf{
					Cond: &spec.IRVar{Name: "priv"},
					Then: &spec.IRFrameSend{Circuit: "c1", Sender: "a", Kind: "say", Glyphs: []uint16{1}, FrameID: f1},
					Else: &spec.IRFrameSend{Circuit: "c1", Sender: "a", Kind: "say", Glyphs: []uint16{2}, FrameID: f1},
				},
			},
			{
				Name: "leak_target",
				Args: []spec.ParamIR{{Name: "priv"}},
				Body: &spec.IRIf{
					Cond: &spec.IRVar{Name: "priv"},
					Then: &spec.IRFrameSend{Circuit: "c1", Target: "r1", Sender: "a", Kind: "say", Glyphs: []uint16{1}, FrameID: f1},
					Else: &spec.IRFrameSend{Circuit: "c1", Target: "r2", Sender: "a", Kind: "say", Glyphs: []uint16{1}, FrameID: f1},
				},
			},
			{
				Name: "leak_tally_counts",
				Args: []spec.ParamIR{{Name: "priv"}},
				Body: &spec.IRIf{
					Cond: &spec.IRVar{Name: "priv"},
					Then: &spec.IRPrim{Op: "tally", Args: []spec.ExprIR{&spec.IRList{Elems: []spec.ExprIR{strConst("yes"), strConst("yes"), strConst("no")}}}},
					Else: &spec.IRPrim{Op: "tally", Args: []spec.ExprIR{&spec.IRList{Elems: []spec.ExprIR{strConst("yes"), strConst("no"), strConst("no")}}}},
				},
			},
		},
	}

	for _, tc := range []struct {
		fn  string
		dim string
	}{
		{"leak_glyphs", "trace"},
		{"leak_target", "trace"},
		{"leak_tally_counts", "return_value"},
	} {
		res, err := CheckNonInterference(mod, tc.fn, nil, [][]Value{{BoolVal(false)}, {BoolVal(true)}}, DefaultConfig())
		if err != nil {
			t.Fatalf("%s error: %v", tc.fn, err)
		}
		if res.Holds || res.Counterexample == nil || res.Counterexample.Dimension != tc.dim {
			t.Fatalf("%s expected NI failure on %q, got %+v", tc.fn, tc.dim, res)
		}
	}
}

func TestFieldsAndFreezePrimitives_T01_08_T03_05(t *testing.T) {
	secret := spec.SetLabel("alice")
	mod := &spec.ModuleIR{
		Module:  "prims_fields_freeze",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name: "project_fields",
				Args: []spec.ParamIR{{Name: "rec"}},
				Body: &spec.IRPrim{Op: "fields", Args: []spec.ExprIR{&spec.IRVar{Name: "rec"}}},
			},
			{
				Name: "fields_arity",
				Body: &spec.IRPrim{Op: "fields", Args: nil},
			},
			{
				Name: "freeze_seq",
				Args: []spec.ParamIR{{Name: "xs"}},
				Body: &spec.IRPrim{Op: "freeze", Args: []spec.ExprIR{&spec.IRVar{Name: "xs"}}},
			},
			{
				Name: "open_frozen",
				Args: []spec.ParamIR{{Name: "xs"}},
				Body: &spec.IROpen{
					Target:  &spec.IRPrim{Op: "freeze", Args: []spec.ExprIR{&spec.IRVar{Name: "xs"}}},
					Skolem:  "K",
					Binding: "vx",
					Body:    &spec.IRPrim{Op: "len", Args: []spec.ExprIR{&spec.IRVar{Name: "vx"}}},
				},
			},
			{
				Name: "freeze_arity",
				Body: &spec.IRPrim{Op: "freeze", Args: nil},
			},
		},
	}

	// T01-08: fields returns structural ValRecord copying fields and preserving label/provenance.
	inRec := RecordVal(map[string]Value{
		"id":   UintVal(7),
		"done": BoolVal(true),
	}).WithLabel(secret)
	res, err := Eval(mod, "project_fields", []Value{inRec}, DefaultConfig())
	if err != nil {
		t.Fatalf("fields valid record error: %v", err)
	}
	if res.Value.Kind != ValRecord || !res.Value.Equal(inRec) {
		t.Fatalf("fields expected structural record %s, got %s", inRec, res.Value)
	}
	if !res.Value.Label.Equal(secret) {
		t.Fatalf("fields lost label: expected %s, got %s", secret, res.Value.Label)
	}
	if res.Value.Provenance != ProvenanceSimulated {
		t.Fatalf("fields expected ProvenanceSimulated, got %q", res.Value.Provenance)
	}
	res.Value.Fields["id"] = UintVal(999)
	if inRec.Fields["id"].Uint != 7 {
		t.Fatalf("fields aliased input record Fields map")
	}

	// T01-08 nearest exceptions: non-record arg and wrong arity fail with F4-TYPE.
	for _, bad := range []Value{ListVal(UintVal(1)), UintVal(1), StringVal("x")} {
		_, err := Eval(mod, "project_fields", []Value{bad}, DefaultConfig())
		if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrType {
			t.Fatalf("fields(%s) expected F4-TYPE, got %v", bad, err)
		}
	}
	if _, err := Eval(mod, "fields_arity", nil, DefaultConfig()); err == nil {
		t.Fatalf("fields_arity expected F4-TYPE")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrType {
		t.Fatalf("fields_arity expected F4-TYPE, got %v", err)
	}

	// T03-05: freeze wraps List and GlyphWord sequences in ValExistential with Nat witness and preserves label.
	xs := ListVal(BoolVal(true), BoolVal(false)).WithLabel(secret)
	res, err = Eval(mod, "freeze_seq", []Value{xs}, DefaultConfig())
	if err != nil {
		t.Fatalf("freeze list error: %v", err)
	}
	if res.Value.Kind != ValExistential || res.Value.Inner == nil {
		t.Fatalf("freeze expected ValExistential with non-nil Inner, got %+v", res.Value)
	}
	if res.Value.Witness.Kind.Tag != spec.KindNat || !res.Value.Witness.Nat.Equal(spec.NatConst(2)) {
		t.Fatalf("freeze expected Nat(2) witness, got %+v", res.Value.Witness)
	}
	if !res.Value.Inner.Equal(xs) {
		t.Fatalf("freeze inner mismatch: got %s, want %s", *res.Value.Inner, xs)
	}
	if !res.Value.Label.Equal(secret) || res.Value.Provenance != ProvenanceSimulated {
		t.Fatalf("freeze label/provenance mismatch: label=%s prov=%q", res.Value.Label, res.Value.Provenance)
	}

	word := GlyphWordVal([]uint16{1, 2, 3})
	res, err = Eval(mod, "freeze_seq", []Value{word}, DefaultConfig())
	if err != nil {
		t.Fatalf("freeze glyph word error: %v", err)
	}
	if res.Value.Kind != ValExistential || res.Value.Witness.Kind.Tag != spec.KindNat || !res.Value.Witness.Nat.Equal(spec.NatConst(3)) || !res.Value.Inner.Equal(word) {
		t.Fatalf("freeze glyph word unexpected value: %+v", res.Value)
	}

	// open(freeze(xs)) binds inner sequence cleanly.
	res, err = Eval(mod, "open_frozen", []Value{xs}, DefaultConfig())
	if err != nil || res.Value.Kind != ValUint || res.Value.Uint != 2 {
		t.Fatalf("open_frozen expected 2, res=%+v err=%v", res, err)
	}

	// T03-05 nearest exceptions: non-seq args (Bytes, String, Uint, Record) and wrong arity fail with F4-TYPE.
	for _, bad := range []Value{BytesVal([]byte("ab")), StringVal("ab"), UintVal(3), inRec} {
		_, err := Eval(mod, "freeze_seq", []Value{bad}, DefaultConfig())
		if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrType {
			t.Fatalf("freeze(%s) expected F4-TYPE, got %v", bad, err)
		}
	}
	if _, err := Eval(mod, "freeze_arity", nil, DefaultConfig()); err == nil {
		t.Fatalf("freeze_arity expected F4-TYPE")
	} else if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrType {
		t.Fatalf("freeze_arity expected F4-TYPE, got %v", err)
	}
}

func TestFrameRefsScopedByCircuit(t *testing.T) {
	t.Run("same_target_distinct_circuits", func(t *testing.T) {
		mod := &spec.ModuleIR{
			Module:  "multi_circuit_refs",
			Profile: spec.DefaultProfile(),
			TopLevel: []spec.ExprIR{
				&spec.IRFrameSend{Circuit: "c1", Target: "msg", Sender: "a", Kind: "say", Glyphs: []uint16{1}},
				&spec.IRFrameSend{Circuit: "c2", Target: "msg", Sender: "a", Kind: "say", Glyphs: []uint16{2}},
				&spec.IRFrameSend{Circuit: "c1", Sender: "b", Kind: "which", Ref: "msg"},
				&spec.IRFrameSend{Circuit: "c2", Sender: "b", Kind: "which", Ref: "msg"},
			},
		}
		res, err := EvalModule(mod, DefaultConfig())
		if err != nil {
			t.Fatalf("EvalModule unexpected error: %v", err)
		}
		if res.Cost.FramesSent != 4 || len(res.Trace) != 4 {
			t.Fatalf("expected 4 frames sent, got frames=%d trace=%d", res.Cost.FramesSent, len(res.Trace))
		}
		if res.Trace[0].FrameID == res.Trace[1].FrameID {
			t.Fatalf("expected distinct FrameIDs across circuits, both got %q", res.Trace[0].FrameID)
		}
		if res.Trace[2].Circuit != "c1" || res.Trace[2].Ref != res.Trace[0].FrameID {
			t.Fatalf("c1 which resolved wrong ref: got %q, want %q", res.Trace[2].Ref, res.Trace[0].FrameID)
		}
		if res.Trace[3].Circuit != "c2" || res.Trace[3].Ref != res.Trace[1].FrameID {
			t.Fatalf("c2 which resolved wrong ref: got %q, want %q", res.Trace[3].Ref, res.Trace[1].FrameID)
		}
	})

	t.Run("cross_circuit_ref_rejected", func(t *testing.T) {
		mod := &spec.ModuleIR{
			Module:  "cross_circuit_ref",
			Profile: spec.DefaultProfile(),
			TopLevel: []spec.ExprIR{
				&spec.IRFrameSend{Circuit: "c1", Target: "msg", Sender: "a", Kind: "say", Glyphs: []uint16{1}},
				&spec.IRFrameSend{Circuit: "c2", Sender: "b", Kind: "echo", Ref: "msg"},
			},
		}
		_, err := EvalModule(mod, DefaultConfig())
		if code, ok := spec.DiagCodeOf(err); !ok || code != spec.ErrProtocol {
			t.Fatalf("expected F4-PROTOCOL on cross-circuit ref lookup, got %v", err)
		}
	})
}
