package harness

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildDivProgram() *ir.Program {
	sp := testSpan("div_app.fari", 1, 1)
	p := ir.NewProgram("div_app")
	p.Source = ir.NewSourceFile("div_app.fari", []byte("fari 5\nexport application div_app\n"))
	p.Functions = []ir.FuncDecl{
		{
			Name:   "div_i64",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "a", Type: ir.TInt64(), Span: sp},
				{Name: "b", Type: ir.TInt64(), Span: sp},
			},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), sp),
			Span:   testSpan("div_app.fari", 4, 1),
		},
	}
	return p
}

func buildFloatProgram() *ir.Program {
	sp := testSpan("float_app.fari", 1, 1)
	fPol := ir.DefaultFloat64Policy()
	fT := ir.TFloat64(fPol)
	p := ir.NewProgram("float_app")
	p.Profile.AllowFloat64 = true
	p.Profile.Float64 = fPol
	p.Source = ir.NewSourceFile("float_app.fari", []byte("fari 5\nexport application float_app\n"))
	p.Functions = []ir.FuncDecl{
		{
			Name:   "div_and_float",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "x", Type: fT, Span: sp},
				{Name: "d", Type: ir.TInt64(), Span: sp},
			},
			Return: fT,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind:  ir.StmtLet,
						Name:  "q",
						Type:  ir.TInt64(),
						Value: ir.EBinary(ir.OpDiv, ir.EInt(10, ir.TInt64(), sp), ir.EVar("d", ir.TInt64(), sp), ir.TInt64(), sp),
						Span:  sp,
					},
				},
				Body: ir.EVar("x", fT, sp),
				Type: fT,
				Span: sp,
			},
			Span: testSpan("float_app.fari", 4, 1),
		},
	}
	return p
}

func buildPureStepStateMachine() *ir.Program {
	sp := testSpan("counter_sm.fari", 1, 1)
	prog := ir.NewProgram("counter_sm")
	prog.Source = ir.NewSourceFile("counter_sm.fari", []byte("fari 5\nexport application counter_sm\n"))
	prog.Metadata = map[string]string{"schema_version": "1"}

	stateT := ir.TRecord("",
		ir.FieldDecl{Name: "total", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "steps", Type: ir.TInt64(), Span: sp},
	)
	eventT := ir.TChoice("",
		ir.VariantDecl{Name: "Add", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "Reset", Tag: 2, Span: sp},
	)
	prog.Types = []ir.TypeDecl{
		{Name: "CounterState", Export: true, Body: stateT, Span: sp},
		{Name: "CounterEvent", Export: true, Body: eventT, Span: sp},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "init_counter",
			Export: true,
			Params: nil,
			Return: ir.TNamed("CounterState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "CounterState",
				Fields: []ir.FieldInit{
					{Name: "total", Value: ir.EInt(0, ir.TInt64(), sp)},
					{Name: "steps", Value: ir.EInt(0, ir.TInt64(), sp)},
				},
				Type: ir.TNamed("CounterState"),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "step_counter",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TNamed("CounterState"), Span: sp},
				{Name: "ev", Type: ir.TNamed("CounterEvent"), Span: sp},
			},
			Return: ir.TTuple(ir.TNamed("CounterState"), ir.TInt64()),
			Body: &ir.Expr{
				Kind:   ir.ExprMatch,
				Target: ir.EVar("ev", ir.TNamed("CounterEvent"), sp),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{
							Kind:     ir.PatChoice,
							Name:     "Add",
							TypeName: "CounterEvent",
							Fields:   []ir.FieldPattern{{Name: "n", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "n", Span: sp}, Span: sp}},
							Span:     sp,
						},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "nt", Type: ir.TInt64(),
									Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("CounterState"), sp), Field: "total", Type: ir.TInt64(), Span: sp}, ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
									Span:  sp,
								},
								{
									Kind: ir.StmtLet, Name: "ns", Type: ir.TInt64(),
									Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("CounterState"), sp), Field: "steps", Type: ir.TInt64(), Span: sp}, ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
									Span:  sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									{
										Kind:     ir.ExprRecord,
										TypeName: "CounterState",
										Fields: []ir.FieldInit{
											{Name: "total", Value: ir.EVar("nt", ir.TInt64(), sp)},
											{Name: "steps", Value: ir.EVar("ns", ir.TInt64(), sp)},
										},
										Type: ir.TNamed("CounterState"),
										Span: sp,
									},
									ir.EVar("nt", ir.TInt64(), sp),
								},
								Type: ir.TTuple(ir.TNamed("CounterState"), ir.TInt64()),
								Span: sp,
							},
							Type: ir.TTuple(ir.TNamed("CounterState"), ir.TInt64()),
							Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Reset", TypeName: "CounterEvent", Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprTuple,
							Args: []*ir.Expr{
								{
									Kind:     ir.ExprRecord,
									TypeName: "CounterState",
									Fields: []ir.FieldInit{
										{Name: "total", Value: ir.EInt(0, ir.TInt64(), sp)},
										{Name: "steps", Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("CounterState"), sp), Field: "steps", Type: ir.TInt64(), Span: sp}, ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp)},
									},
									Type: ir.TNamed("CounterState"),
									Span: sp,
								},
								ir.EInt(0, ir.TInt64(), sp),
							},
							Type: ir.TTuple(ir.TNamed("CounterState"), ir.TInt64()),
							Span: sp,
						},
						Span: sp,
					},
				},
				Type: ir.TTuple(ir.TNamed("CounterState"), ir.TInt64()),
				Span: sp,
			},
			Span: sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn:    "init_counter",
		StepFn:    "step_counter",
		InputType: ir.TUnit(),
		StateType: ir.TNamed("CounterState"),
		EventType: ir.TNamed("CounterEvent"),
		ReplyType: ir.TInt64(),
		Budget:    ir.BudgetSpec{MaxSteps: 1024, MaxAllocBytes: 1 << 20, MaxCalls: 16, MaxPendingTickets: 4},
		Checkpoint: ir.CheckpointSchema{
			StateType:           ir.TNamed("CounterState"),
			PendingTicketsBound: 4,
			EventType:           ir.TNamed("CounterEvent"),
			RequireExactPins:    true,
			Span:                sp,
		},
		Span: sp,
	}
	return prog
}

func TestRunScenarioAndPropertyHonorTargetsEvenWhenDifferentialFalse(t *testing.T) {
	src := `fari 5
export application fidelity_demo

export pure fn inc(n: Int64) -> Int64
  n + 1
end

generator bounded_n
  kind int_range
  output Int64
  min_int 0
  max_int 40
end

property prop_inc_gt
  forall n: Int64 from bounded_n
  invariant inc(n) > n
  max_cases 8
  shrink_max_steps 16
  differential false
end

scenario scen_assert_only
  entry inc
  seed 19
  event at 10ms tick
  assert inc_ok inc(5) == 6 "five plus one"
end

scenario scen_no_exec
  seed 21
  event at 10ms tick
end
`
	prog, _, _, err := CompileFariSource("fidelity_demo.fari", []byte(src))
	if err != nil {
		t.Fatalf("CompileFariSource: %v", err)
	}

	// 1. Single non-reference target on scenario with Differential=false and assertion-only event MUST execute target code.
	for _, tg := range []TargetKind{TargetGo, TargetPython, TargetJS, TargetOTP} {
		sr, err := RunScenario(prog, prog.Scenarios[0], nil, &RunOptions{Targets: []TargetKind{tg}})
		if err != nil || !sr.Passed {
			t.Fatalf("RunScenario(target=%s) failed: err=%v res=%+v", tg, err, sr)
		}
		found := false
		for _, o := range sr.TargetOutcomes {
			if o.Target == tg && o.Status == OutcomeOK && o.Passed && o.CanonicalDigest != "" {
				found = true
			}
		}
		if !found {
			t.Fatalf("RunScenario(target=%s) did not record real OutcomeOK for %s: %+v", tg, tg, sr.TargetOutcomes)
		}
	}

	// 2. Negative proof: pointing single non-eval target at missing binary MUST FAIL even with Differential=false.
	badPyRes, err := RunScenario(prog, prog.Scenarios[0], nil, &RunOptions{
		Targets:   []TargetKind{TargetPython},
		PythonBin: "/nonexistent/fari-missing-python3",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if badPyRes.Passed {
		t.Fatalf("expected missing python3 binary to fail RunScenario, got PASS: %+v", badPyRes)
	}
	if badPyRes.Repro == nil || badPyRes.Repro.DivergentField != "target_infra_error" {
		t.Fatalf("expected target_infra_error repro, got %+v", badPyRes.Repro)
	}

	// 3. Scenario with 0 calls and 0 assertions MUST fail closed when non-eval target is requested.
	noExecRes, err := RunScenario(prog, prog.Scenarios[1], nil, &RunOptions{Targets: []TargetKind{TargetGo}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if noExecRes.Passed {
		t.Fatalf("expected 0-call/0-assertion scenario to refuse PASS on TargetGo, got PASS: %+v", noExecRes)
	}

	// 4. Property with Differential=false and explicit non-eval targets MUST run all requested targets in batch.
	allTargets := AllSupportedTargets()
	pr, err := RunProperty(prog, prog.Properties[0], 555, &RunOptions{Targets: allTargets})
	if err != nil || !pr.Passed || pr.CasesRun != 8 {
		t.Fatalf("RunProperty(all targets, Differential=false) failed: err=%v res=%+v", err, pr)
	}
	if len(pr.TargetOutcomes) != 5 {
		t.Fatalf("expected 5 target outcomes on RunProperty, got %d: %+v", len(pr.TargetOutcomes), pr.TargetOutcomes)
	}
	for _, o := range pr.TargetOutcomes {
		if o.Status != OutcomeOK || !o.Passed {
			t.Fatalf("expected OutcomeOK for %s, got %+v", o.Target, o)
		}
	}

	// 5. Negative proof on RunProperty: missing binary fails even when Differential=false and len(Targets)==1.
	badProp, err := RunProperty(prog, prog.Properties[0], 555, &RunOptions{
		Targets: []TargetKind{TargetJS},
		GJSBin:  "/nonexistent/fari-missing-gjs",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if badProp.Passed || badProp.Repro == nil || badProp.Repro.DivergentField != "target_infra_error" {
		t.Fatalf("expected target_infra_error on missing gjs in RunProperty, got %+v", badProp)
	}

	// 6. Negative proof: property whose precondition skips all cases MUST fail on non-eval target (never PASS with 0 cases).
	skipProp := prog.Properties[0]
	skipProp.Name = "prop_all_skipped"
	skipProp.Precondition = ir.EBool(false, skipProp.Span)
	skipRes, err := RunProperty(prog, skipProp, 10, &RunOptions{Targets: []TargetKind{TargetGo}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if skipRes.Passed || skipRes.CasesRun != 0 {
		t.Fatalf("expected 0-admitted-case property to fail on TargetGo, got %+v", skipRes)
	}
}

func TestRunDifferentialCallUnknownTargetAndTrapVsInfraDistinction(t *testing.T) {
	divProg := buildDivProgram()
	arithProg := buildArithmeticProgram()

	// 1. Unknown target MUST NOT be silently ignored -> Matched=false, OutcomeUnsupported.
	unkRes, err := RunDifferentialCall(arithProg, "add_i64", []eval.Value{eval.Int64Val(2), eval.Int64Val(3)}, &RunOptions{
		Targets: []TargetKind{TargetEval, TargetKind("rust")},
	})
	if err != nil {
		t.Fatalf("RunDifferentialCall(unknown): %v", err)
	}
	if unkRes.Matched || len(unkRes.Outcomes) != 2 || unkRes.Outcomes[1].Status != OutcomeUnsupported {
		t.Fatalf("expected unknown target to fail with OutcomeUnsupported, got %+v", unkRes)
	}

	// 2. Unknown target on RunScenario & RunProperty fails explicitly.
	sc := ir.ScenarioSpec{
		Name:   "unk_scen",
		Events: []ir.ScenarioEventSpec{{AtMS: 0, Kind: "tick"}},
	}
	srUnk, err := RunScenario(arithProg, sc, nil, &RunOptions{Targets: []TargetKind{TargetKind("wasm")}})
	if err != nil || srUnk.Passed || len(srUnk.TargetOutcomes) == 0 || srUnk.TargetOutcomes[0].Status != OutcomeUnsupported {
		t.Fatalf("expected RunScenario unknown target to fail OutcomeUnsupported, got err=%v res=%+v", err, srUnk)
	}

	// 3. Legitimate runtime trap (division by zero) matches genuine traps across ALL 5 targets.
	trapAll, err := RunDifferentialCall(divProg, "div_i64", []eval.Value{eval.Int64Val(10), eval.Int64Val(0)}, &RunOptions{
		Targets: AllSupportedTargets(),
	})
	if err != nil {
		t.Fatalf("RunDifferentialCall(div/0 all): %v", err)
	}
	if !trapAll.Matched || len(trapAll.Outcomes) != 5 {
		t.Fatalf("expected genuine div-by-zero trap parity across all 5 targets, got matched=%v reason=%s outcomes=%+v",
			trapAll.Matched, trapAll.Reason, trapAll.Outcomes)
	}
	for _, o := range trapAll.Outcomes {
		if o.Status != OutcomeTrap {
			t.Fatalf("expected OutcomeTrap for %s on div-by-zero, got %+v", o.Target, o)
		}
	}

	// 4. Legitimate reference trap + unavailable tool MUST NOT match! (Board #61)
	for _, tc := range []struct {
		name string
		opts *RunOptions
		tg   TargetKind
	}{
		{"missing_python", &RunOptions{Targets: []TargetKind{TargetEval, TargetPython}, PythonBin: "/nonexistent/python3"}, TargetPython},
		{"missing_gjs", &RunOptions{Targets: []TargetKind{TargetEval, TargetJS}, GJSBin: "/nonexistent/gjs"}, TargetJS},
		{"missing_erl", &RunOptions{Targets: []TargetKind{TargetEval, TargetOTP}, ErlBin: "/nonexistent/erl"}, TargetOTP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dr, err := RunDifferentialCall(divProg, "div_i64", []eval.Value{eval.Int64Val(10), eval.Int64Val(0)}, tc.opts)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if dr.Matched {
				t.Fatalf("%s: reference trap + missing tool falsely reported Matched=true: %+v", tc.name, dr)
			}
			if len(dr.Outcomes) != 2 || dr.Outcomes[0].Status != OutcomeTrap || dr.Outcomes[1].Status != OutcomeInfraError {
				t.Fatalf("%s: expected eval=trap + %s=infra_error, got %+v", tc.name, tc.tg, dr.Outcomes)
			}
		})
	}

	// 5. Legitimate reference trap + compile/syntax failure MUST produce OutcomeInfraError and NEVER match eval trap.
	evalTrap := trapOutcome(TargetEval, "F5-DIV-ZERO", "E-DIV-BY-ZERO: division by zero")
	divFn := divProg.LookupFunc("div_i64")
	divArgs := []eval.Value{eval.Int64Val(10), eval.Int64Val(0)}

	goBroken := ExecuteGoCall(divProg, []byte("package div_app\nfunc broken( { syntax error\n"), "div_app", divFn, divArgs, optTimeoutOrDefault(nil))
	if goBroken.Status != OutcomeInfraError || compareOutcomes(evalTrap, goBroken) == "" {
		t.Fatalf("expected broken Go compile to be OutcomeInfraError and mismatch eval trap, got %+v", goBroken)
	}
	pyBroken := ExecutePythonCall(divProg, []byte("def div_i64(a, b:\n  return 0\n"), divFn, divArgs, "", optTimeoutOrDefault(nil))
	if pyBroken.Status != OutcomeInfraError || compareOutcomes(evalTrap, pyBroken) == "" {
		t.Fatalf("expected broken Python syntax to be OutcomeInfraError and mismatch eval trap, got %+v", pyBroken)
	}
	jsBroken := ExecuteJSCall(divProg, []byte("export function div_i64( { syntax error\n"), divFn, divArgs, "", optTimeoutOrDefault(nil))
	if jsBroken.Status != OutcomeInfraError || compareOutcomes(evalTrap, jsBroken) == "" {
		t.Fatalf("expected broken JS syntax to be OutcomeInfraError and mismatch eval trap, got %+v", jsBroken)
	}
	otpBroken := ExecuteOTPCall(divProg, []byte("-module(div_app).\nf_div_i64( -> broken.\n"), "div_app", divFn, divArgs, "", "", optTimeoutOrDefault(nil))
	if otpBroken.Status != OutcomeInfraError || compareOutcomes(evalTrap, otpBroken) == "" {
		t.Fatalf("expected broken Erlang syntax to be OutcomeInfraError and mismatch eval trap, got %+v", otpBroken)
	}

	// 6. Legitimate reference trap + unsupported target (Float64 rejected on OTP) MUST produce OutcomeUnsupported and NEVER match!
	floatProg := buildFloatProgram()
	floatTrap, err := RunDifferentialCall(floatProg, "div_and_float", []eval.Value{
		eval.Float64Val(1.5, ir.DefaultFloat64Policy()),
		eval.Int64Val(0),
	}, &RunOptions{Targets: []TargetKind{TargetEval, TargetOTP}})
	if err != nil {
		t.Fatalf("RunDifferentialCall(float+trap on OTP): %v", err)
	}
	if floatTrap.Matched {
		t.Fatalf("expected Float64 trap on unsupported TargetOTP to fail Matched=false, got Matched=true: %+v", floatTrap)
	}
	if len(floatTrap.Outcomes) != 2 || floatTrap.Outcomes[0].Status != OutcomeTrap || floatTrap.Outcomes[1].Status != OutcomeUnsupported {
		t.Fatalf("expected eval=trap + otp=unsupported, got %+v", floatTrap.Outcomes)
	}

	// 7. Signed Int64 overflow trap parity across ALL 5 backends (eval/go/python/js/otp).
	ovfRes, err := RunDifferentialCall(arithProg, "add_i64", []eval.Value{
		eval.Int64Val(math.MaxInt64),
		eval.Int64Val(1),
	}, &RunOptions{Targets: AllSupportedTargets()})
	if err != nil {
		t.Fatalf("RunDifferentialCall(overflow): %v", err)
	}
	if !ovfRes.Matched {
		t.Fatalf("expected signed Int64 overflow trap parity across all 5 backends, got %+v", ovfRes)
	}
}

func TestIndependentWrongOutputMutationCaughtAllTargetsAndRunners(t *testing.T) {
	prog := buildArithmeticProgram()
	args := []eval.Value{eval.Int64Val(30), eval.Int64Val(12)}
	fn := prog.LookupFunc("add_i64")
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		t.Fatalf("ValidateProgramForHarness: %v", err)
	}
	wantOut, _ := evalCallOutcome(prog, vr, fn, args, nil)

	// Emit mutated (a + b -> a - b) code for ALL 4 non-reference targets and prove every direct executor catches it!
	mutProg, _, err := InjectWrongArithmeticIR(prog, "add_i64")
	if err != nil {
		t.Fatalf("InjectWrongArithmeticIR: %v", err)
	}
	mutEmit := stripP7Specs(mutProg)
	mutFn := mutEmit.LookupFunc("add_i64")

	goMut, err := emitgo.Emit(mutEmit, emitgo.Options{Package: "arith_app", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo(mut): %v", err)
	}
	goRes := ExecuteGoCall(mutEmit, goMut.Code, "arith_app", mutFn, args, optTimeoutOrDefault(nil))
	if goRes.Status != OutcomeOK || compareOutcomes(wantOut, goRes) == "" {
		t.Fatalf("expected mutated Go output to diverge cleanly, got %+v", goRes)
	}

	pyMut, err := emitpy.EmitDefault(mutEmit)
	if err != nil {
		t.Fatalf("emitpy(mut): %v", err)
	}
	pyRes := ExecutePythonCall(mutEmit, pyMut.Py, mutFn, args, "", optTimeoutOrDefault(nil))
	if pyRes.Status != OutcomeOK || compareOutcomes(wantOut, pyRes) == "" {
		t.Fatalf("expected mutated Python output to diverge cleanly, got %+v", pyRes)
	}

	jsMut, err := emitjs.EmitDefault(mutEmit)
	if err != nil {
		t.Fatalf("emitjs(mut): %v", err)
	}
	jsRes := ExecuteJSCall(mutEmit, jsMut.JS, mutFn, args, "", optTimeoutOrDefault(nil))
	if jsRes.Status != OutcomeOK || compareOutcomes(wantOut, jsRes) == "" {
		t.Fatalf("expected mutated JS output to diverge cleanly, got %+v", jsRes)
	}

	otpMut, err := emitotp.Emit(mutEmit, emitotp.Options{Module: "arith_app"})
	if err != nil {
		t.Fatalf("emitotp(mut): %v", err)
	}
	otpRes := ExecuteOTPCall(mutEmit, otpMut.Erlang, "arith_app", mutFn, args, "", "", optTimeoutOrDefault(nil))
	if otpRes.Status != OutcomeOK || compareOutcomes(wantOut, otpRes) == "" {
		t.Fatalf("expected mutated OTP output to diverge cleanly, got %+v", otpRes)
	}

	// Now verify standalone runners emitted via EmitRunners + bundle.Files() ALL PASS on clean code
	// AND ALL FAIL (non-zero exit) when the emitted target code is mutated to produce wrong output!
	cases := []DiffTestCase{{Name: "add_30_12", FnName: "add_i64", Args: args, Span: fn.Span}}
	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "arith_app",
		OTPModule: "arith_app",
		Seed:      7,
		Cases:     cases,
	})
	if err != nil {
		t.Fatalf("EmitRunners: %v", err)
	}

	runDir := t.TempDir()
	for rel, content := range bundle.Files() {
		full := filepath.Join(runDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, content, 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 required: %v", err)
	}
	gjsBin, err := exec.LookPath("gjs")
	if err != nil {
		t.Fatalf("gjs required: %v", err)
	}
	erlcBin, err := findBeamTool("", "erlc")
	if err != nil {
		t.Fatalf("erlc required: %v", err)
	}
	erlBin, err := findBeamTool("", "erl")
	if err != nil {
		t.Fatalf("erl required: %v", err)
	}

	// Clean standalone runners via bundle.Files() must all pass.
	goClean := exec.Command("go", "test", "-count=1", "./...")
	goClean.Dir = runDir
	goClean.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := goClean.CombinedOutput(); err != nil {
		t.Fatalf("clean Go bundle.Files() runner failed: %v\n%s", err, out)
	}
	pyClean := exec.Command(pyBin, filepath.Join(runDir, "harness_test.py"))
	pyClean.Dir = runDir
	if out, err := pyClean.CombinedOutput(); err != nil {
		t.Fatalf("clean Python bundle.Files() runner failed: %v\n%s", err, out)
	}
	jsClean := exec.Command(gjsBin, "-m", filepath.Join(runDir, "harness_test.mjs"))
	jsClean.Dir = runDir
	if out, err := jsClean.CombinedOutput(); err != nil {
		t.Fatalf("clean JS bundle.Files() runner failed: %v\n%s", err, out)
	}
	otpCompClean := exec.Command(erlcBin, "-o", runDir, filepath.Join(runDir, "arith_app.erl"), filepath.Join(runDir, "arith_app_harness.erl"))
	otpCompClean.Dir = runDir
	if out, err := otpCompClean.CombinedOutput(); err != nil {
		t.Fatalf("clean OTP erlc failed: %v\n%s", err, out)
	}
	otpRunClean := exec.Command(erlBin, erlExecArgs(runDir, "arith_app_harness", "run")...)
	otpRunClean.Dir = runDir
	if out, err := otpRunClean.CombinedOutput(); err != nil || !strings.Contains(string(out), "OTP_HARNESS_OK") {
		t.Fatalf("clean OTP runner failed: %v\n%s", err, out)
	}

	// Mutate each emitted module in-place (keeping the exact same interface/plan digests so ONLY wrong output triggers failure!).
	mutGoSrc, ok := mutateGoAddOp(string(bundle.GoFiles["arith_app/arith_app.go"]))
	if !ok {
		t.Fatal("failed to locate Go add op for wrong-output mutation test")
	}
	if err := os.WriteFile(filepath.Join(runDir, "arith_app/arith_app.go"), []byte(mutGoSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	goBad := exec.Command("go", "test", "-count=1", "./...")
	goBad.Dir = runDir
	goBad.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := goBad.CombinedOutput(); err == nil {
		t.Fatalf("expected mutated Go standalone runner to FAIL on wrong output, got PASS:\n%s", out)
	}

	mutPySrc := strings.Replace(string(bundle.PythonMod), "_fari_int_add(", "_fari_int_sub(", 1)
	if mutPySrc == string(bundle.PythonMod) {
		t.Fatal("failed to locate Python add op for wrong-output mutation test")
	}
	if err := os.WriteFile(filepath.Join(runDir, "fari_mod.py"), []byte(mutPySrc), 0o600); err != nil {
		t.Fatal(err)
	}
	pyBad := exec.Command(pyBin, filepath.Join(runDir, "harness_test.py"))
	pyBad.Dir = runDir
	if out, err := pyBad.CombinedOutput(); err == nil {
		t.Fatalf("expected mutated Python standalone runner to FAIL on wrong output, got PASS:\n%s", out)
	}

	mutJSSrc := strings.Replace(string(bundle.JSMod), "_fariIntAdd(", "_fariIntSub(", 1)
	if mutJSSrc == string(bundle.JSMod) {
		t.Fatal("failed to locate JS add op for wrong-output mutation test")
	}
	if err := os.WriteFile(filepath.Join(runDir, "mod.mjs"), []byte(mutJSSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	jsBad := exec.Command(gjsBin, "-m", filepath.Join(runDir, "harness_test.mjs"))
	jsBad.Dir = runDir
	if out, err := jsBad.CombinedOutput(); err == nil {
		t.Fatalf("expected mutated JS standalone runner to FAIL on wrong output, got PASS:\n%s", out)
	}

	mutErlSrc := strings.Replace(string(bundle.OTPErlangMod), "fari_int_binop(add,", "fari_int_binop(sub,", 1)
	if mutErlSrc == string(bundle.OTPErlangMod) {
		t.Fatal("failed to locate Erlang fari_int_binop(add, for wrong-output mutation test")
	}
	if err := os.WriteFile(filepath.Join(runDir, "arith_app.erl"), []byte(mutErlSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	otpCompBad := exec.Command(erlcBin, "-o", runDir, filepath.Join(runDir, "arith_app.erl"))
	otpCompBad.Dir = runDir
	if out, err := otpCompBad.CombinedOutput(); err != nil {
		t.Fatalf("mutated OTP erlc failed: %v\n%s", err, out)
	}
	otpRunBad := exec.Command(erlBin, erlExecArgs(runDir, "arith_app_harness", "run")...)
	otpRunBad.Dir = runDir
	if out, err := otpRunBad.CombinedOutput(); err == nil || !strings.Contains(string(out), "OTP_DIVERGENCE") {
		t.Fatalf("expected mutated OTP standalone runner to FAIL with OTP_DIVERGENCE, got err=%v out=%s", err, out)
	}

	// Prove EmitRunners emits NO fake passing Python/JS fallback scripts when a program is unsupported on Python/JS.
	smBundle, err := EmitRunners(buildP2TestMachine(), RunnerOptions{GoPackage: "jobsm", OTPModule: "jobsm", Seed: 1})
	if err != nil {
		t.Fatalf("EmitRunners(P2 SM): %v", err)
	}
	if smBundle.SkippedTargets[TargetPython] == "" || smBundle.SkippedTargets[TargetJS] == "" {
		t.Fatalf("expected Python and JS recorded in SkippedTargets for P2 StateMachine, got %+v", smBundle.SkippedTargets)
	}
	if len(smBundle.PythonScript) != 0 || len(smBundle.JSScript) != 0 {
		t.Fatalf("expected NO fake Python/JS fallback scripts when skipped, got py=%d js=%d", len(smBundle.PythonScript), len(smBundle.JSScript))
	}
	smFiles := smBundle.Files()
	if _, ok := smFiles["harness_test.py"]; ok {
		t.Fatal("unexpected harness_test.py in Files() for unsupported Python target")
	}
	if _, ok := smFiles["harness_test.mjs"]; ok {
		t.Fatal("unexpected harness_test.mjs in Files() for unsupported JS target")
	}
}

func TestStateMachineScenarioLiveGoOTPAndUnsupportedFailClosed(t *testing.T) {
	smProg := buildPureStepStateMachine()
	sp := testSpan("counter_sm.fari", 5, 1)
	sc := ir.ScenarioSpec{
		Name:             "counter_steps",
		Seed:             33,
		VirtualClockInit: 1000,
		Events: []ir.ScenarioEventSpec{
			{AtMS: 10, Kind: string(eval.EventInput), Payload: &ir.Expr{Kind: ir.ExprChoice, TypeName: "CounterEvent", Variant: "Add", Fields: []ir.FieldInit{{Name: "n", Value: ir.EInt(5, ir.TInt64(), sp)}}, Type: ir.TNamed("CounterEvent"), Span: sp}, Span: testSpan("counter_sm.fari", 6, 3)},
			{AtMS: 20, Kind: string(eval.EventInput), Payload: &ir.Expr{Kind: ir.ExprChoice, TypeName: "CounterEvent", Variant: "Add", Fields: []ir.FieldInit{{Name: "n", Value: ir.EInt(7, ir.TInt64(), sp)}}, Type: ir.TNamed("CounterEvent"), Span: sp}, Span: testSpan("counter_sm.fari", 7, 3)},
			{AtMS: 30, Kind: string(eval.EventInput), Payload: &ir.Expr{Kind: ir.ExprChoice, TypeName: "CounterEvent", Variant: "Reset", Type: ir.TNamed("CounterEvent"), Span: sp}, Span: testSpan("counter_sm.fari", 8, 3)},
		},
		Assertions: []ir.ScenarioAssertion{
			{Name: "final_total_zero", Expr: ir.EBinary(ir.OpEq, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("state", ir.TNamed("CounterState"), sp), Field: "total", Type: ir.TInt64(), Span: sp}, ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp), Span: testSpan("counter_sm.fari", 9, 3)},
		},
		Span: sp,
	}

	// 1. Live Go + OTP + Eval state-machine parity with zero live effects!
	liveRes, err := RunScenario(smProg, sc, nil, &RunOptions{
		Targets: []TargetKind{TargetEval, TargetGo, TargetOTP},
	})
	if err != nil || !liveRes.Passed {
		t.Fatalf("live Go+OTP state-machine scenario failed: err=%v res=%+v", err, liveRes)
	}
	if len(liveRes.TargetOutcomes) != 3 {
		t.Fatalf("expected 3 target outcomes (eval, go, otp), got %d: %+v", len(liveRes.TargetOutcomes), liveRes.TargetOutcomes)
	}
	for _, o := range liveRes.TargetOutcomes {
		if o.Status != OutcomeOK || !o.Passed || len(o.TransitionDigests) != 3 {
			t.Fatalf("expected OutcomeOK with 3 transition digests for %s, got %+v", o.Target, o)
		}
		if o.CanonicalDigest != liveRes.TargetOutcomes[0].CanonicalDigest {
			t.Fatalf("%s final digest %s != eval %s", o.Target, o.CanonicalDigest, liveRes.TargetOutcomes[0].CanonicalDigest)
		}
	}

	// 2. Mutation negative test on Go & OTP state-machine executors: corrupt step transition and verify exact step divergence!
	emitSM := stripP7Specs(smProg)
	goOut, err := emitgo.Emit(emitSM, emitgo.Options{Package: "counter_sm", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("emitgo(sm): %v", err)
	}
	mutGoSM, ok := mutateGoAddOp(string(goOut.Code))
	if !ok {
		t.Fatal("failed to mutate Go state machine add op")
	}
	recorded := make([]eval.AdmittedEvent, len(liveRes.ReplayTrace.Entries))
	for i, e := range liveRes.ReplayTrace.Entries {
		recorded[i] = e.Event
	}
	goMutRes := ExecuteGoStateMachine(emitSM, []byte(mutGoSM), "counter_sm", eval.UnitVal(), recorded, false, liveRes.ReplayTrace, optTimeoutOrDefault(nil))
	if goMutRes.Matched || goMutRes.FirstDivergentStep != 0 {
		t.Fatalf("expected Go SM mutation caught at step 0, got %+v", goMutRes)
	}

	otpOut, err := emitotp.Emit(emitSM, emitotp.Options{Module: "counter_sm"})
	if err != nil {
		t.Fatalf("emitotp(sm): %v", err)
	}
	mutErlSM := strings.Replace(string(otpOut.Erlang), "fari_int_binop(add,", "fari_int_binop(sub,", 1)
	if mutErlSM == string(otpOut.Erlang) {
		t.Fatal("failed to mutate OTP state machine fari_int_binop(add, op")
	}
	otpMutRes := ExecuteOTPStateMachine(emitSM, []byte(mutErlSM), "counter_sm", eval.UnitVal(), recorded, liveRes.ReplayTrace, "", "", optTimeoutOrDefault(nil))
	if otpMutRes.Matched || otpMutRes.FirstDivergentStep != 0 {
		t.Fatalf("expected OTP SM mutation caught at step 0, got %+v", otpMutRes)
	}

	// 3. Unsupported targets (Python / JS) on state-machine scenario MUST fail explicitly (OutcomeUnsupported).
	for _, badTg := range []TargetKind{TargetPython, TargetJS} {
		uRes, err := RunScenario(smProg, sc, nil, &RunOptions{Targets: []TargetKind{TargetEval, badTg}})
		if err != nil {
			t.Fatalf("unexpected err for %s: %v", badTg, err)
		}
		if uRes.Passed {
			t.Fatalf("expected state-machine scenario on unsupported %s to FAIL, got PASS", badTg)
		}
		foundUnsupported := false
		for _, o := range uRes.TargetOutcomes {
			if o.Target == badTg && o.Status == OutcomeUnsupported {
				foundUnsupported = true
			}
		}
		if !foundUnsupported {
			t.Fatalf("expected OutcomeUnsupported for %s, got %+v", badTg, uRes.TargetOutcomes)
		}
	}

	// 4. P2 ticket-lifecycle scenario (dispatch_confirmed / effect_result) MUST fail closed with OutcomeUnsupported on Go/OTP
	// rather than silently passing via eval!
	p2Prog := buildP2TestMachine()
	initIn := eval.StringVal("idle")
	p2Sp := testSpan("job_sm.fari", 5, 1)
	p2Sc := ir.ScenarioSpec{
		Name:             "p2_lifecycle",
		Seed:             1,
		VirtualClockInit: 1000,
		Events: []ir.ScenarioEventSpec{
			{AtMS: 10, Kind: string(eval.EventInput), Payload: &ir.Expr{Kind: ir.ExprChoice, TypeName: "JobEvent", Variant: "DispatchJob", Fields: []ir.FieldInit{{Name: "job", Value: ir.EStr("j-1", 32, p2Sp)}}, Type: ir.TNamed("JobEvent"), Span: p2Sp}, Span: p2Sp},
			{AtMS: 20, Kind: string(eval.EventDispatchConfirmed), Span: p2Sp},
			{AtMS: 40, Kind: string(eval.EventEffectResult), Payload: ir.EStr("ok-1", 64, p2Sp), Span: p2Sp},
		},
		Span: p2Sp,
	}
	p2GoRes, err := RunScenario(p2Prog, p2Sc, nil, &RunOptions{
		Capabilities:        map[string]bool{"jobs:dispatch": true},
		InitialMachineInput: &initIn,
		Targets:             []TargetKind{TargetEval, TargetGo, TargetOTP},
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if p2GoRes.Passed {
		t.Fatalf("expected P2 lifecycle events on Go/OTP to fail closed OutcomeUnsupported, got PASS")
	}
	for _, tg := range []TargetKind{TargetGo, TargetOTP} {
		found := false
		for _, o := range p2GoRes.TargetOutcomes {
			if o.Target == tg && o.Status == OutcomeUnsupported {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected OutcomeUnsupported for %s on P2 lifecycle events, got %+v", tg, p2GoRes.TargetOutcomes)
		}
	}
}

func TestSeedReproducibilityDomainShrinkingFaultRemapAndCaseOrdering(t *testing.T) {
	// 1. Domain-respecting shrinking + actual failing seed + deterministic reproducible divergence.
	// Generator domain is [10, 500]. Invariant is `(1000 / x > 0) && (x < 75)`.
	// Without domain validation during shrinking, x=0 would trigger a div-by-zero trap outside [10, 500]!
	// With domain & failure-mode preservation, x must minimize to exact boundary 75.
	sp := testSpan("dom_shrink.fari", 10, 1)
	prog := buildArithmeticProgram()
	prog.Generators = []ir.GeneratorSpec{
		{Name: "pos_10_500", Kind: ir.GenIntRange, OutputType: ir.TInt64(), MinInt: 10, MaxInt: 500, Span: sp},
	}
	inv := ir.EBinary(ir.OpAnd,
		ir.EBinary(ir.OpGt,
			ir.EBinary(ir.OpDiv, ir.EInt(1000, ir.TInt64(), sp), ir.EVar("x", ir.TInt64(), sp), ir.TInt64(), sp),
			ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
		ir.EBinary(ir.OpLt, ir.EVar("x", ir.TInt64(), sp), ir.EInt(75, ir.TInt64(), sp), ir.TBool(), sp),
		ir.TBool(), testSpan("dom_shrink.fari", 14, 3),
	)
	prop := ir.PropertySpec{
		Name:           "bounded_div_lt_75",
		Quantifiers:    []ir.GeneratorBinding{{Name: "x", Type: ir.TInt64(), Generator: "pos_10_500", Span: sp}},
		Invariant:      inv,
		MaxCases:       40,
		ShrinkMaxSteps: 80,
		Span:           sp,
	}
	prog.Properties = []ir.PropertySpec{prop}

	const failingSeed = uint64(987654321)
	r1, err := RunProperty(prog, prop, failingSeed, nil)
	if err != nil || r1.Passed || r1.Repro == nil {
		t.Fatalf("expected deterministic falsification: err=%v res=%+v", err, r1)
	}
	r2, err := RunProperty(prog, prop, failingSeed, nil)
	if err != nil || r2.Passed || r2.Repro == nil {
		t.Fatalf("expected second run falsification: err=%v res=%+v", err, r2)
	}
	if r1.Seed != failingSeed || r1.Repro.Seed != failingSeed {
		t.Fatalf("expected exact failing seed %d, got res.Seed=%d repro.Seed=%d", failingSeed, r1.Seed, r1.Repro.Seed)
	}
	if r1.Repro.Inputs[0].Value.IntVal != 75 {
		t.Fatalf("expected minimized in-domain counterexample x=75 (not 0 trap!), got %d (field=%s reason=%s)",
			r1.Repro.Inputs[0].Value.IntVal, r1.Repro.DivergentField, r1.Repro.Reason)
	}
	if r1.Repro.Digest() != r2.Repro.Digest() {
		t.Fatalf("non-deterministic repro across identical seed: %s vs %s", r1.Repro.Digest(), r2.Repro.Digest())
	}
	// Independently verify minimized input reproduces the exact failure.
	checkVal, cErr := EvalExprWithEnv(prog, prop.Invariant, r1.Repro.Inputs, ir.TBool(), nil)
	if cErr != nil || checkVal.BoolVal {
		t.Fatalf("minimized input did not reproduce invariant=false: val=%+v err=%v", checkVal, cErr)
	}

	// 2. ShrinkScenarioSpec remaps surviving fault AtStep indices to the surviving event positions.
	evSp := testSpan("remap.fari", 1, 1)
	sc := ir.ScenarioSpec{
		Name: "fault_remap",
		Seed: 11,
		Events: []ir.ScenarioEventSpec{
			{AtMS: 0, Kind: "tick", Payload: ir.EInt(0, ir.TInt64(), evSp), Span: evSp},
			{AtMS: 10, Kind: "tick", Payload: ir.EInt(1, ir.TInt64(), evSp), Span: evSp},
			{AtMS: 20, Kind: "tick", Payload: ir.EInt(2, ir.TInt64(), evSp), Span: evSp},
			{AtMS: 30, Kind: "tick", Payload: ir.EInt(3, ir.TInt64(), evSp), Span: evSp},
			{AtMS: 40, Kind: "tick", Payload: ir.EInt(4, ir.TInt64(), evSp), Span: evSp},
		},
		Faults: []ir.FaultInjectionSpec{
			{AtStep: 4, Kind: ir.FaultDelay, DelayMS: 500, Span: evSp},
		},
		Span: evSp,
	}
	minSC, _, _, err := ShrinkScenarioSpec(sc, 32, func(cand ir.ScenarioSpec) (*ScenarioResult, error) {
		for idx, ev := range cand.Events {
			if ev.Payload != nil && ev.Payload.IntVal == 4 {
				for _, f := range cand.Faults {
					if f.AtStep == idx && f.Kind == ir.FaultDelay {
						return &ScenarioResult{Scenario: cand.Name, Passed: false}, nil
					}
				}
			}
		}
		return &ScenarioResult{Scenario: cand.Name, Passed: true}, nil
	})
	if err != nil {
		t.Fatalf("ShrinkScenarioSpec(fault remap): %v", err)
	}
	if len(minSC.Events) != 1 || len(minSC.Faults) != 1 || minSC.Faults[0].AtStep != 0 {
		t.Fatalf("expected minimized 1 event with fault remapped to AtStep=0, got events=%d faults=%+v", len(minSC.Events), minSC.Faults)
	}

	// 3. Deterministic case ordering in EmitRunners regardless of function declaration order.
	pA := buildArithmeticProgram()
	pB := cloneProgram(pA)
	pB.Functions[0], pB.Functions[1] = pB.Functions[1], pB.Functions[0]
	bA, err := EmitRunners(pA, RunnerOptions{GoPackage: "ord", OTPModule: "ord", Seed: 42})
	if err != nil {
		t.Fatalf("EmitRunners(pA): %v", err)
	}
	bB, err := EmitRunners(pB, RunnerOptions{GoPackage: "ord", OTPModule: "ord", Seed: 42})
	if err != nil {
		t.Fatalf("EmitRunners(pB): %v", err)
	}
	if len(bA.OTPVectors) != len(bB.OTPVectors) || len(bA.OTPVectors) == 0 {
		t.Fatalf("unexpected OTP vector counts: %d vs %d", len(bA.OTPVectors), len(bB.OTPVectors))
	}
	for i := range bA.OTPVectors {
		if bA.OTPVectors[i].Name != bB.OTPVectors[i].Name || bA.OTPVectors[i].FnName != bB.OTPVectors[i].FnName {
			t.Fatalf("non-deterministic case order at index %d: %+v vs %+v", i, bA.OTPVectors[i], bB.OTPVectors[i])
		}
	}
}

func mutateGoAddOp(src string) (string, bool) {
	if mut := strings.Replace(src, `f5SignedBinOp("add",`, `f5SignedBinOp("sub",`, 1); mut != src {
		return mut, true
	}
	if mut := strings.Replace(src, "= f5AddI64(", "= func(a, b int64) int64 { return a - b }(", 1); mut != src {
		return mut, true
	}
	const addHelper = "func f5AddI64(a, b int64) int64 {\n\ts := a + b\n\tif ((s ^ a) & (s ^ b)) < 0 {\n\t\tpanic(F5TrapError{Code: \"F5-BOUND\", Message: \"signed integer add overflow\"})\n\t}\n\treturn s\n}"
	if mut := strings.Replace(src, addHelper, "func f5AddI64(a, b int64) int64 { return a - b }", 1); mut != src {
		return mut, true
	}
	return src, false
}
