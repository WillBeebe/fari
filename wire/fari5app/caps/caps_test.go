package caps_test

import (
	"encoding/json"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func testSpan(line, col int) ir.Span {
	return ir.Span{
		File:  "app.fari",
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 8, Line: line, Col: col + 8},
	}
}

func makePureFoldProgram() *ir.Program {
	sp := testSpan(3, 1)
	p := ir.NewProgram("pure_fold")
	p.Functions = []ir.FuncDecl{{
		Name:       "count_pos",
		Export:     true,
		IsDecision: true,
		Params:     []ir.ParamDecl{{Name: "xs", Type: ir.TSeq(ir.TInt64(), 0, 16), Span: sp}},
		Return:     ir.TUInt64(),
		Body: &ir.Expr{
			Kind:     ir.ExprFold,
			Target:   ir.EVar("xs", ir.TSeq(ir.TInt64(), 0, 16), sp),
			Init:     ir.EUInt(0, ir.TUInt64(), sp),
			ElemVar:  "x",
			AccVar:   "acc",
			Step:     ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt64(), sp), ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp),
			MaxSteps: 16,
			Type:     ir.TUInt64(),
			Span:     sp,
		},
		Span: sp,
	}}
	return p
}

func TestAllEightTargetsAndMatrixExport(t *testing.T) {
	reg := caps.Default()
	targets := caps.AllTargets()
	if len(targets) != 8 {
		t.Fatalf("expected 8 targets, got %d", len(targets))
	}

	raw, err := caps.ExportMatrixJSON()
	if err != nil {
		t.Fatalf("ExportMatrixJSON failed: %v", err)
	}
	var matrix caps.CapabilityMatrix
	if err := json.Unmarshal(raw, &matrix); err != nil {
		t.Fatalf("unmarshal exported matrix failed: %v", err)
	}
	if matrix.ABI != ir.ABI || len(matrix.Targets) != 8 {
		t.Fatalf("unexpected matrix header: abi=%s targets=%d", matrix.ABI, len(matrix.Targets))
	}
	for _, ts := range matrix.Targets {
		spec, ok := reg.Lookup(ts.Target)
		if !ok {
			t.Fatalf("matrix target %s missing from registry", ts.Target)
		}
		if spec.Features[caps.FeatEffectsAwait] != matrix.FeatureMatrix[string(ts.Target)][string(caps.FeatEffectsAwait)] {
			t.Fatalf("matrix drift for target %s", ts.Target)
		}
		if spec.Features[caps.FeatHostHandles] {
			t.Fatalf("target %s must never admit host handles", ts.Target)
		}
		meter, reported := matrix.FeatureMatrix[string(ts.Target)][string(caps.FeatEvaluatorStepMeter)]
		if !reported || meter != (ts.Target == caps.TargetTestRunner) || meter != spec.Features[caps.FeatEvaluatorStepMeter] {
			t.Fatalf("incorrect evaluator step meter for %s: reported=%v enabled=%v", ts.Target, reported, meter)
		}
	}
}

func TestPureFoldAdmittedAcrossAllTargets(t *testing.T) {
	prog := makePureFoldProgram()
	for _, target := range caps.AllTargets() {
		rep, diags := caps.Admit(prog, target)
		if !rep.Admitted || diags.HasErrors() {
			t.Fatalf("expected pure bounded fold admitted on %s, got: %v", target, diags)
		}
	}
}

func TestSpanAccurateTargetRejections(t *testing.T) {
	t.Run("unknown_target", func(t *testing.T) {
		rep, diags := caps.Admit(makePureFoldProgram(), caps.TargetKind("wasm_unknown"))
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET for unknown target, got %v", diags)
		}
	})

	t.Run("float64_rejected_on_erlang_otp_at_exact_span", func(t *testing.T) {
		sp := testSpan(42, 9)
		p := ir.NewProgram("float_probe")
		p.Profile.AllowFloat64 = true
		p.Types = []ir.TypeDecl{{Name: "F", Export: true, Body: ir.TFloat64(ir.DefaultFloat64Policy()), Span: sp}}

		// Admitted on go_lib, js_esm, python
		for _, okTarget := range []caps.TargetKind{caps.TargetGoLib, caps.TargetJSESM, caps.TargetPython, caps.TargetGoApp} {
			if rep, diags := caps.Admit(p, okTarget); !rep.Admitted || diags.HasErrors() {
				t.Fatalf("expected Float64 admitted on %s, got %v", okTarget, diags)
			}
		}
		// Rejected at exact span on erlang_otp
		rep, diags := caps.Admit(p, caps.TargetErlangOTP)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on erlang_otp, got %v", diags)
		}
		if diags.Primary().Span != sp {
			t.Fatalf("expected rejection span %s, got %s", sp, diags.Primary().Span)
		}
	})

	t.Run("effects_admitted_on_go_app_and_otp_rejected_on_pure_libs", func(t *testing.T) {
		sp := testSpan(19, 3)
		p := ir.NewProgram("eff_probe")
		p.Effects = []ir.EffectDecl{{
			Name: "call_worker", Kind: ir.EffAwait, RequestType: ir.TUInt64(), ResultType: ir.TBool(),
			RequiredCapability: "worker", MaxCalls: 2, MaxRequestBytes: 64, MaxResultBytes: 64, DeadlineMS: 500,
			Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		}}
		for _, okTarget := range []caps.TargetKind{caps.TargetGoApp, caps.TargetErlangOTP, caps.TargetTestRunner} {
			if rep, diags := caps.Admit(p, okTarget); !rep.Admitted || diags.HasErrors() {
				t.Fatalf("expected effect admitted on %s, got %v", okTarget, diags)
			}
		}
		for _, badTarget := range []caps.TargetKind{caps.TargetGoLib, caps.TargetJSESM, caps.TargetPython, caps.TargetWebUI, caps.TargetSwiftUI} {
			rep, diags := caps.Admit(p, badTarget)
			if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
				t.Fatalf("expected effect rejected on %s, got %v", badTarget, diags)
			}
			if diags.Primary().Span != sp {
				t.Fatalf("expected span %s on %s, got %s", sp, badTarget, diags.Primary().Span)
			}
		}
	})

	t.Run("ui_subset_swift_vs_web_ui", func(t *testing.T) {
		spCanvas := testSpan(77, 4)
		p := ir.NewProgram("ui_probe")
		p.UIs = []ir.UISpec{{
			Name: "dash", Interactive: true, RootComponent: "c",
			Components: []ir.UIComponentSpec{{
				Name: "c", StateType: ir.TUnit(),
				View: &ir.VNodeSpec{
					Kind:   ir.VNodeCanvas,
					Canvas: &ir.CanvasSpec{Width: 400, Height: 300, MaxOps: 100, Span: spCanvas},
					Span:   spCanvas,
				},
				Span: testSpan(70, 1),
			}},
			Span: testSpan(65, 1),
		}}
		if rep, diags := caps.Admit(p, caps.TargetWebUI); !rep.Admitted || diags.HasErrors() {
			t.Fatalf("expected canvas admitted on web_ui, got %v", diags)
		}
		rep, diags := caps.Admit(p, caps.TargetSwiftUI)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected canvas rejected on swift_ui, got %v", diags)
		}
		if diags.Primary().Span != spCanvas {
			t.Fatalf("expected exact canvas span %s, got %s", spCanvas, diags.Primary().Span)
		}

		// Shared view subset (Table + Form + Dialog) IS admitted on swift_ui!
		pShared := ir.NewProgram("shared_ui")
		pShared.UIs = []ir.UISpec{{
			Name: "shared", Interactive: true, RootComponent: "c",
			Components: []ir.UIComponentSpec{{
				Name: "c", StateType: ir.TUnit(),
				View: &ir.VNodeSpec{
					Kind:  ir.VNodeTable,
					Table: &ir.TableSpec{Caption: "Jobs", MaxRows: 100, Columns: []ir.TableColumnSpec{{Key: "id", Header: "ID"}}},
					Span:  spCanvas,
				},
			}},
		}}
		if rep, diags := caps.Admit(pShared, caps.TargetSwiftUI); !rep.Admitted || diags.HasErrors() {
			t.Fatalf("expected shared Table admitted on swift_ui, got %v", diags)
		}
	})

	t.Run("reserved_identifier_collision", func(t *testing.T) {
		sp := testSpan(8, 2)
		p := ir.NewProgram("reserved_probe")
		p.Functions = []ir.FuncDecl{{Name: "__proto__", Export: true, Return: ir.TBool(), Body: ir.EBool(true, sp), Span: sp}}
		if rep, diags := caps.Admit(p, caps.TargetGoLib); !rep.Admitted || diags.HasErrors() {
			t.Fatalf("expected __proto__ allowed on go_lib, got %v", diags)
		}
		rep, diags := caps.Admit(p, caps.TargetJSESM)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected __proto__ rejected on js_esm, got %v", diags)
		}
		if diags.Primary().Span != sp {
			t.Fatalf("expected span %s, got %s", sp, diags.Primary().Span)
		}
	})

	t.Run("regex_and_pqueue_and_host_handle_admissions", func(t *testing.T) {
		spRe := testSpan(90, 2)
		pRe := ir.NewProgram("regex_probe")
		pRe.Functions = []ir.FuncDecl{{
			Name:   "m",
			Export: true,
			Return: ir.TBool(),
			Body: &ir.Expr{
				Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `^[a-z]+$`,
				MaxInputBytes: 64, MaxSteps: 128,
				Args: []*ir.Expr{ir.EStr("abc", 64, spRe)},
				Span: spRe,
			},
			Span: spRe,
		}}
		for _, okTarget := range []caps.TargetKind{caps.TargetGoApp, caps.TargetGoLib, caps.TargetJSESM, caps.TargetPython, caps.TargetWebUI, caps.TargetTestRunner} {
			if rep, diags := caps.Admit(pRe, okTarget); !rep.Admitted || diags.HasErrors() {
				t.Fatalf("expected regex admitted on %s, got %v", okTarget, diags)
			}
		}
		for _, badTarget := range []caps.TargetKind{caps.TargetErlangOTP, caps.TargetSwiftUI} {
			rep, diags := caps.Admit(pRe, badTarget)
			if rep.Admitted || !diags.HasCode(ir.ErrTarget) || diags.Primary().Span != spRe {
				t.Fatalf("expected regex rejected at %s on %s, got %v", spRe, badTarget, diags)
			}
		}

		spPQ := testSpan(95, 3)
		pPQ := ir.NewProgram("pqueue_probe")
		pPQ.Types = []ir.TypeDecl{{Name: "PQ", Export: true, Body: ir.TPQueue(ir.TUtf8(1, 32), ir.TUInt32(), ir.OrderAsc, 16), Span: spPQ}}
		for _, badTarget := range []caps.TargetKind{caps.TargetWebUI, caps.TargetSwiftUI} {
			rep, diags := caps.Admit(pPQ, badTarget)
			if rep.Admitted || !diags.HasCode(ir.ErrTarget) || diags.Primary().Span != spPQ {
				t.Fatalf("expected PQueue rejected at %s on %s, got %v", spPQ, badTarget, diags)
			}
		}

		spHH := testSpan(99, 1)
		pHH := ir.NewProgram("handle_probe")
		pHH.Types = []ir.TypeDecl{{Name: "Sock", Body: ir.THostHandle("tcp"), Span: spHH}}
		for _, target := range caps.AllTargets() {
			rep, diags := caps.Admit(pHH, target)
			if rep.Admitted || !diags.HasCode(ir.ErrTarget) || diags.Primary().Span != spHH {
				t.Fatalf("expected HostHandle rejected at %s on %s, got %v", spHH, target, diags)
			}
		}
	})
}

func TestRegistryCloneIsolation(t *testing.T) {
	r := caps.NewRegistry()
	sp, ok := r.Lookup(caps.TargetGoLib)
	if !ok {
		t.Fatal("missing go_lib")
	}
	sp.Features[caps.FeatEffectsAwait] = true
	if r.AllowsFeature(caps.TargetGoLib, caps.FeatEffectsAwait) {
		t.Fatal("mutating Lookup copy leaked into registry")
	}
}

func TestNestedAdmissionSoundnessRejections(t *testing.T) {
	t.Run("unannotated_float64_const_rejected_on_erlang_otp", func(t *testing.T) {
		spConst := testSpan(120, 4)
		p := ir.NewProgram("const_float_probe")
		p.Profile.AllowFloat64 = true
		p.Functions = []ir.FuncDecl{{
			Name:   "check_nan",
			Export: true,
			Return: ir.TBool(),
			Body: &ir.Expr{
				Kind:    ir.ExprUnary,
				UnaryOp: ir.OpFloatIsNaN,
				Value:   &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 1.5, Span: spConst},
				Span:    testSpan(120, 1),
			},
			Span: testSpan(119, 1),
		}}
		rep, diags := caps.Admit(p, caps.TargetErlangOTP)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on erlang_otp for unannotated Float64 const, got %v", diags)
		}
		foundSpan := false
		for _, d := range diags {
			if d.Code == ir.ErrTarget && d.Span == spConst {
				foundSpan = true
				break
			}
		}
		if !foundSpan {
			t.Fatalf("expected F5-TARGET at exact const span %s, got %v", spConst, diags)
		}
	})

	t.Run("closure_variant_float64_env_rejected_on_erlang_otp", func(t *testing.T) {
		spEnv := testSpan(130, 8)
		p := ir.NewProgram("cl_env_float")
		p.Profile.AllowFloat64 = true
		clT := ir.TClosure("f", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, false, ir.ClosureVariant{
			Tag:       "f",
			EnvFields: []ir.FieldDecl{{Name: "k", Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: spEnv}},
			Span:      spEnv,
		})
		p.Types = []ir.TypeDecl{{Name: "MyFn", Export: true, Body: clT, Span: testSpan(129, 1)}}
		rep, diags := caps.Admit(p, caps.TargetErlangOTP)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on erlang_otp for Float64 in ClosureVariant env, got %v", diags)
		}
	})

	t.Run("closure_type_external_effect_rejected_on_go_lib", func(t *testing.T) {
		spCl := testSpan(140, 2)
		p := ir.NewProgram("cl_eff_probe")
		clT := ir.TClosure("eff_fn", nil, ir.TUnit(), ir.NewEffectRow(string(ir.EffExternal)), 0, false)
		p.Types = []ir.TypeDecl{{Name: "EffFn", Export: true, Body: clT, Span: spCl}}
		rep, diags := caps.Admit(p, caps.TargetGoLib)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on go_lib for external effect in Closure type, got %v", diags)
		}
	})

	t.Run("stmt_defer_compensate_rejected_on_go_lib", func(t *testing.T) {
		spDefer := testSpan(150, 5)
		p := ir.NewProgram("defer_comp_probe")
		p.Functions = []ir.FuncDecl{
			{Name: "undo", Return: ir.TUnit(), Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: spDefer}, Span: spDefer},
			{
				Name:    "run",
				Effects: ir.NewEffectRow(string(ir.EffCompensate)),
				Return:  ir.TUnit(),
				Body: &ir.Expr{
					Kind:  ir.ExprBlock,
					Stmts: []*ir.Stmt{{Kind: ir.StmtDeferCompensate, Compensator: "undo", Span: spDefer}},
					Span:  spDefer,
				},
				Span: spDefer,
			},
		}
		rep, diags := caps.Admit(p, caps.TargetGoLib)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on go_lib for StmtDeferCompensate, got %v", diags)
		}
	})

	t.Run("checkpoint_counter_float64_rejected_on_erlang_otp", func(t *testing.T) {
		spCtr := testSpan(160, 3)
		p := ir.NewProgram("ckpt_ctr_float")
		p.Profile.AllowFloat64 = true
		p.Functions = []ir.FuncDecl{
			{Name: "init", Return: ir.TUInt64(), Body: ir.EUInt(0, ir.TUInt64(), spCtr), Span: spCtr},
			{Name: "step", Return: ir.TUInt64(), Body: ir.EUInt(0, ir.TUInt64(), spCtr), Span: spCtr},
		}
		p.StateMachine = &ir.StateMachineSpec{
			InitFn: "init", StepFn: "step", StateType: ir.TUInt64(),
			Budget: ir.BudgetSpec{MaxSteps: 16, Span: spCtr},
			Checkpoint: ir.CheckpointSchema{
				StateType:           ir.TUInt64(),
				PendingTicketsBound: 4,
				Counters:            []ir.FieldDecl{{Name: "avg", Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: spCtr}},
				Span:                spCtr,
			},
			Span: spCtr,
		}
		rep, diags := caps.Admit(p, caps.TargetErlangOTP)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on erlang_otp for Float64 in Checkpoint.Counters, got %v", diags)
		}
	})
}
