package harness

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestGen3FloatPrecisionZeroSignAndMutationCatch(t *testing.T) {
	sp := testSpan("gen3_float.fari", 1, 1)
	pol := ir.DefaultFloat64Policy()
	f64 := ir.TFloat64(pol)
	fval := func(x float64) eval.Value { return eval.Float64Val(x, pol) }

	prog := ir.NewProgram("gen3_float")
	prog.Profile.AllowFloat64 = true
	prog.Profile.Float64 = pol
	prog.Source = ir.NewSourceFile("gen3_float.fari", []byte("fari 5\nexport application gen3_float\n"))
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "id_f64",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "x", Type: f64, Span: sp}},
			Return:  f64,
			Body:    ir.EVar("x", f64, sp),
			Span:    sp,
		},
		{
			Name:    "add_f64",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params: []ir.ParamDecl{
				{Name: "a", Type: f64, Span: sp},
				{Name: "b", Type: f64, Span: sp},
			},
			Return: f64,
			Body: &ir.Expr{
				Kind:  ir.ExprBinary,
				BinOp: ir.OpAdd,
				Left:  ir.EVar("a", f64, sp),
				Right: ir.EVar("b", f64, sp),
				Type:  f64,
				Span:  sp,
			},
			Span: sp,
		},
	}

	opts := &RunOptions{Targets: []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS}}

	// 1. Exact IEEE-754 parity on 0.1 + 0.2, 1.5000001, 1e6, +0.0, and -0.0 across eval/go/python/js.
	addRes, err := RunDifferentialCall(prog, "add_f64", []eval.Value{fval(0.1), fval(0.2)}, opts)
	if err != nil {
		t.Fatalf("RunDifferentialCall(add_f64) error: %v", err)
	}
	if !addRes.Matched || len(addRes.Outcomes) != 4 {
		t.Fatalf("expected 0.1+0.2 exact IEEE-754 parity across eval/go/python/js: matched=%v reason=%s outcomes=%+v",
			addRes.Matched, addRes.Reason, addRes.Outcomes)
	}
	if !strings.Contains(addRes.Outcomes[0].ValueJSON, "0.30000000000000004") {
		t.Fatalf("expected full IEEE-754 precision for 0.1+0.2, got %s", addRes.Outcomes[0].ValueJSON)
	}

	r15, err := RunDifferentialCall(prog, "id_f64", []eval.Value{fval(1.5)}, opts)
	if err != nil || !r15.Matched {
		t.Fatalf("id_f64(1.5) failed: err=%v res=%+v", err, r15)
	}
	r15000001, err := RunDifferentialCall(prog, "id_f64", []eval.Value{fval(1.5000001)}, opts)
	if err != nil || !r15000001.Matched {
		t.Fatalf("id_f64(1.5000001) failed: err=%v res=%+v", err, r15000001)
	}
	if r15.Outcomes[0].CanonicalDigest == r15000001.Outcomes[0].CanonicalDigest {
		t.Fatalf("1.5 and 1.5000001 must produce distinct canonical digests")
	}

	r1e6, err := RunDifferentialCall(prog, "id_f64", []eval.Value{fval(1e6)}, opts)
	if err != nil || !r1e6.Matched {
		t.Fatalf("id_f64(1e6) failed: err=%v res=%+v", err, r1e6)
	}

	rPos0, err := RunDifferentialCall(prog, "id_f64", []eval.Value{fval(0.0)}, opts)
	if err != nil || !rPos0.Matched {
		t.Fatalf("id_f64(+0.0) failed: err=%v res=%+v", err, rPos0)
	}
	rNeg0, err := RunDifferentialCall(prog, "id_f64", []eval.Value{fval(math.Copysign(0, -1))}, opts)
	if err != nil || !rNeg0.Matched {
		t.Fatalf("id_f64(-0.0) failed: err=%v res=%+v", err, rNeg0)
	}
	if rPos0.Outcomes[0].CanonicalDigest == rNeg0.Outcomes[0].CanonicalDigest {
		t.Fatalf("+0.0 and -0.0 must produce distinct canonical digests (got %s vs %s)",
			rPos0.Outcomes[0].ValueJSON, rNeg0.Outcomes[0].ValueJSON)
	}

	// 2. Standalone runners (Go, Python, JS) must PASS on 0.1+0.2, 1.5000001, 1e6, and -0.0,
	//    and FAIL when Python returns 1.5000001 instead of 1.5 or +0.0 instead of -0.0.
	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen3float",
		Targets:   []TargetKind{TargetGo, TargetPython, TargetJS},
		Cases: []DiffTestCase{
			{Name: "add_01_02", FnName: "add_f64", Args: []eval.Value{fval(0.1), fval(0.2)}, Span: sp},
			{Name: "id_15", FnName: "id_f64", Args: []eval.Value{fval(1.5)}, Span: sp},
			{Name: "id_15000001", FnName: "id_f64", Args: []eval.Value{fval(1.5000001)}, Span: sp},
			{Name: "id_1e6", FnName: "id_f64", Args: []eval.Value{fval(1e6)}, Span: sp},
			{Name: "id_neg0", FnName: "id_f64", Args: []eval.Value{fval(math.Copysign(0, -1))}, Span: sp},
		},
	})
	if err != nil {
		t.Fatalf("EmitRunners(gen3_float) error: %v", err)
	}
	if len(bundle.SkippedTargets) != 0 {
		t.Fatalf("EmitRunners(gen3_float) skipped=%v", bundle.SkippedTargets)
	}

	runStandaloneGo(t, bundle.GoFiles)
	runStandalonePy(t, bundle.PythonMod, bundle.PythonScript)
	runStandaloneJS(t, bundle.JSMod, bundle.JSScript)

	// Negative test: mutate Python module so id_f64 returns 1.5000001 for 1.5 -> standalone Python runner MUST FAIL.
	mutPyMod := strings.Replace(string(bundle.PythonMod), "return x", "return 1.5000001 if x == 1.5 else x", 1)
	if mutPyMod == string(bundle.PythonMod) {
		t.Fatalf("failed to mutate Python id_f64 body")
	}
	pyMutDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pyMutDir, "fari_mod.py"), []byte(mutPyMod), 0o600)
	_ = os.WriteFile(filepath.Join(pyMutDir, "runner.py"), bundle.PythonScript, 0o600)
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 required: %v", err)
	}
	if out, runErr := exec.Command(pyBin, filepath.Join(pyMutDir, "runner.py")).CombinedOutput(); runErr == nil {
		t.Fatalf("expected mutated Python float (1.5 -> 1.5000001) to FAIL standalone runner, got PASS:\n%s", out)
	}

	// Negative test: mutate Python module so -0.0 becomes +0.0 -> standalone Python runner MUST FAIL.
	mutZeroMod := strings.Replace(string(bundle.PythonMod), "return x", "return 0.0 if x == 0.0 else x", 1)
	pyZeroDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pyZeroDir, "fari_mod.py"), []byte(mutZeroMod), 0o600)
	_ = os.WriteFile(filepath.Join(pyZeroDir, "runner.py"), bundle.PythonScript, 0o600)
	if out, runErr := exec.Command(pyBin, filepath.Join(pyZeroDir, "runner.py")).CombinedOutput(); runErr == nil {
		t.Fatalf("expected mutated Python zero sign (-0.0 -> +0.0) to FAIL standalone runner, got PASS:\n%s", out)
	}
}

func TestGen3StateMachineReplyAndReplyKindParityAndMutations(t *testing.T) {
	sp := testSpan("gen3_sm_reply.fari", 1, 1)
	stT := ir.TNamed("CntState")
	evT := ir.TNamed("CntEv")
	repT := ir.TNamed("CntRep")
	pairT := ir.TTuple(stT, repT)
	errT := ir.TUtf8(0, 64)
	stepRetT := ir.TResult(pairT, errT)

	prog := ir.NewProgram("gen3_sm_reply")
	prog.Source = ir.NewSourceFile("gen3_sm_reply.fari", []byte("fari 5\nexport application gen3_sm_reply\n"))
	prog.Metadata = map[string]string{"schema_version": "1"}
	prog.Types = []ir.TypeDecl{
		{
			Name:   "CntState",
			Export: true,
			Body: &ir.Type{
				Kind:   ir.TypeRecord,
				Fields: []ir.FieldDecl{{Name: "val", Type: ir.TInt64(), Span: sp}},
			},
			Span: sp,
		},
		{
			Name:   "CntEv",
			Export: true,
			Body: &ir.Type{
				Kind:   ir.TypeRecord,
				Fields: []ir.FieldDecl{{Name: "delta", Type: ir.TInt64(), Span: sp}},
			},
			Span: sp,
		},
		{
			Name:   "CntRep",
			Export: true,
			Body: &ir.Type{
				Kind: ir.TypeRecord,
				Fields: []ir.FieldDecl{
					{Name: "new_val", Type: ir.TInt64(), Span: sp},
					{Name: "tag_note", Type: ir.TUtf8(0, 32), Span: sp},
				},
			},
			Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "init_cnt",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return:  stT,
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "CntState",
				Fields:   []ir.FieldInit{{Name: "val", Value: ir.EVar("seed", ir.TInt64(), sp), Span: sp}},
				Type:     stT,
				Span:     sp,
			},
			Span: sp,
		},
		{
			Name:    "step_cnt",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params: []ir.ParamDecl{
				{Name: "st", Type: stT, Span: sp},
				{Name: "ev", Type: evT, Span: sp},
			},
			Return: stepRetT,
			Body: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: &ir.Expr{
					Kind:  ir.ExprBinary,
					BinOp: ir.OpLt,
					Left:  &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("ev", evT, sp), Field: "delta", Type: ir.TInt64(), Span: sp},
					Right: ir.EInt(0, ir.TInt64(), sp),
					Type:  ir.TBool(),
					Span:  sp,
				},
				Then: &ir.Expr{
					Kind:  ir.ExprResultErr,
					Value: ir.EStr("neg_delta", 64, sp),
					Type:  stepRetT,
					Span:  sp,
				},
				Else: &ir.Expr{
					Kind: ir.ExprLet,
					Name: "nv",
					Type: stepRetT,
					Value: &ir.Expr{
						Kind:  ir.ExprBinary,
						BinOp: ir.OpAdd,
						Left:  &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", stT, sp), Field: "val", Type: ir.TInt64(), Span: sp},
						Right: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("ev", evT, sp), Field: "delta", Type: ir.TInt64(), Span: sp},
						Type:  ir.TInt64(),
						Span:  sp,
					},
					Body: &ir.Expr{
						Kind: ir.ExprResultOk,
						Value: &ir.Expr{
							Kind: ir.ExprTuple,
							Args: []*ir.Expr{
								{
									Kind:     ir.ExprRecord,
									TypeName: "CntState",
									Fields:   []ir.FieldInit{{Name: "val", Value: ir.EVar("nv", ir.TInt64(), sp), Span: sp}},
									Type:     stT,
									Span:     sp,
								},
								{
									Kind:     ir.ExprRecord,
									TypeName: "CntRep",
									Fields: []ir.FieldInit{
										{Name: "new_val", Value: ir.EVar("nv", ir.TInt64(), sp), Span: sp},
										{Name: "tag_note", Value: ir.EStr("ok_step", 32, sp), Span: sp},
									},
									Type: repT,
									Span: sp,
								},
							},
							Type: pairT,
							Span: sp,
						},
						Type: stepRetT,
						Span: sp,
					},
					Span: sp,
				},
				Type: stepRetT,
				Span: sp,
			},
			Span: sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		StateType: stT,
		InputType: ir.TInt64(),
		EventType: evT,
		ReplyType: repT,
		InitFn:    "init_cnt",
		StepFn:    "step_cnt",
		Budget:    ir.BudgetSpec{MaxSteps: 64, MaxAllocBytes: 1 << 20, MaxCalls: 8, MaxPendingTickets: 4},
		Checkpoint: ir.CheckpointSchema{
			StateType:           stT,
			PendingTicketsBound: 4,
			EventType:           evT,
			RequireExactPins:    true,
			Span:                sp,
		},
		Span: sp,
	}

	sc := ir.ScenarioSpec{
		Name: "sm_reply_parity",
		Events: []ir.ScenarioEventSpec{
			{
				AtMS: 10,
				Kind: string(eval.EventInput),
				Payload: &ir.Expr{
					Kind:     ir.ExprRecord,
					TypeName: "CntEv",
					Fields:   []ir.FieldInit{{Name: "delta", Value: ir.EInt(5, ir.TInt64(), sp), Span: sp}},
					Type:     evT,
					Span:     sp,
				},
				Span: sp,
			},
			{
				AtMS: 20,
				Kind: string(eval.EventInput),
				Payload: &ir.Expr{
					Kind:     ir.ExprRecord,
					TypeName: "CntEv",
					Fields:   []ir.FieldInit{{Name: "delta", Value: ir.EInt(-1, ir.TInt64(), sp), Span: sp}},
					Type:     evT,
					Span:     sp,
				},
				Span: sp,
			},
			{
				AtMS: 30,
				Kind: string(eval.EventInput),
				Payload: &ir.Expr{
					Kind:     ir.ExprRecord,
					TypeName: "CntEv",
					Fields:   []ir.FieldInit{{Name: "delta", Value: ir.EInt(3, ir.TInt64(), sp), Span: sp}},
					Type:     evT,
					Span:     sp,
				},
				Span: sp,
			},
		},
		Span: sp,
	}

	// 1. Clean baseline MUST pass on eval, go, otp (including terminal reply AND Result::Err failed reply).
	initVal := eval.Int64Val(10)
	res, err := RunScenario(prog, sc, nil, &RunOptions{
		Targets:             []TargetKind{TargetEval, TargetGo, TargetOTP},
		InitialMachineInput: &initVal,
	})
	if err != nil || !res.Passed || len(res.TargetOutcomes) != 3 {
		t.Fatalf("clean SM reply scenario failed: err=%v res=%+v", err, res)
	}

	// Build eval ReplayTrace for direct Go/OTP reply mutation tests.
	recorded := []eval.AdmittedEvent{
		{Seq: 1, Kind: eval.EventInput, TimestampMS: 10, Payload: eval.RecordVal("CntEv", eval.NamedValue{Name: "delta", Value: eval.Int64Val(5)})},
		{Seq: 2, Kind: eval.EventInput, TimestampMS: 20, Payload: eval.RecordVal("CntEv", eval.NamedValue{Name: "delta", Value: eval.Int64Val(-1)})},
		{Seq: 3, Kind: eval.EventInput, TimestampMS: 30, Payload: eval.RecordVal("CntEv", eval.NamedValue{Name: "delta", Value: eval.Int64Val(3)})},
	}
	mach, err := eval.Init(prog, initVal, nil)
	if err != nil {
		t.Fatalf("eval.Init: %v", err)
	}
	cp, err := mach.Checkpoint()
	if err != nil {
		t.Fatalf("eval.Checkpoint: %v", err)
	}
	evalTrace, mm, err := eval.Replay(prog, cp, recorded, nil)
	if err != nil || mm != nil {
		t.Fatalf("eval.Replay: err=%v mm=%+v", err, mm)
	}

	// 2. Mutate Go SM code: right state, WRONG reply value -> ExecuteGoStateMachine MUST fail on reply_value.
	gOut, err := emitgo.Emit(prog, emitgo.Options{Package: "gen3smreply", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("emitgo: %v", err)
	}
	badGoReply := strings.Replace(string(gOut.Code), `"ok_step"`, `"WRONG_REPLY"`, 1)
	if badGoReply == string(gOut.Code) {
		t.Fatalf("failed to mutate Go reply literal")
	}
	goBadRepRes := ExecuteGoStateMachine(prog, []byte(badGoReply), "gen3smreply", initVal, recorded, false, evalTrace, 30*time.Second)
	if goBadRepRes.Matched || goBadRepRes.DivergentField != "reply_value" || goBadRepRes.FirstDivergentStep != 0 {
		t.Fatalf("expected Go wrong reply mutation to fail at step 0 field=reply_value, got %+v", goBadRepRes)
	}

	// 3. Mutate Go SM code: right state & reply, WRONG ReplyKind ("provisional" instead of "terminal") -> MUST fail on reply_kind.
	badGoKind := strings.Replace(string(gOut.Code), `"terminal"`, `"provisional"`, 1)
	if badGoKind == string(gOut.Code) {
		t.Fatalf("failed to mutate Go ReplyKind literal")
	}
	goBadKindRes := ExecuteGoStateMachine(prog, []byte(badGoKind), "gen3smreply", initVal, recorded, false, evalTrace, 30*time.Second)
	if goBadKindRes.Matched || goBadKindRes.DivergentField != "reply_kind" || goBadKindRes.FirstDivergentStep != 0 {
		t.Fatalf("expected Go wrong ReplyKind mutation to fail at step 0 field=reply_kind, got %+v", goBadKindRes)
	}

	// 4. Mutate OTP SM code: right state, WRONG reply value -> ExecuteOTPStateMachine MUST fail on reply_value.
	oOut, err := emitotp.Emit(prog, emitotp.Options{Module: "gen3_sm_reply"})
	if err != nil {
		t.Fatalf("emitotp: %v", err)
	}
	badOTPReply := strings.Replace(string(oOut.Erlang), `<<"ok_step">>`, `<<"WRONG_OTP_REPLY">>`, 1)
	if badOTPReply == string(oOut.Erlang) {
		t.Fatalf("failed to mutate OTP reply literal")
	}
	otpBadRepRes := ExecuteOTPStateMachine(prog, []byte(badOTPReply), "gen3_sm_reply", initVal, recorded, evalTrace, "", "", 30*time.Second)
	if otpBadRepRes.Matched || otpBadRepRes.DivergentField != "reply_value" || otpBadRepRes.FirstDivergentStep != 0 {
		t.Fatalf("expected OTP wrong reply mutation to fail at step 0 field=reply_value, got %+v", otpBadRepRes)
	}
}

func TestGen3StandaloneGoRunnerTrapCodeMismatchFails(t *testing.T) {
	sp := testSpan("gen3_go_trap.fari", 1, 1)
	prog := buildDivProgram()

	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen3gotrap",
		Targets:   []TargetKind{TargetGo},
		Cases: []DiffTestCase{
			{Name: "div_by_zero", FnName: "div_i64", Args: []eval.Value{eval.Int64Val(10), eval.Int64Val(0)}, Span: sp},
		},
	})
	if err != nil || len(bundle.SkippedTargets) != 0 {
		t.Fatalf("EmitRunners(gen3_go_trap): err=%v skipped=%v", err, bundle.SkippedTargets)
	}

	// Clean standalone Go runner MUST pass.
	runStandaloneGo(t, bundle.GoFiles)

	// Mutate emitted Go division-by-zero panic into an arithmetic overflow trap -> standalone Go runner MUST FAIL.
	mutFiles := make(map[string][]byte, len(bundle.GoFiles))
	mutated := false
	for rel, raw := range bundle.GoFiles {
		s := string(raw)
		if strings.HasSuffix(rel, "gen3gotrap.go") && strings.Contains(s, "division by zero") {
			s = strings.ReplaceAll(s, "division by zero", "integer overflow")
			mutated = true
		}
		mutFiles[rel] = []byte(s)
	}
	if !mutated {
		t.Fatalf("failed to locate division by zero message in emitted Go file")
	}
	goDir := t.TempDir()
	for rel, content := range mutFiles {
		full := filepath.Join(goDir, rel)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, content, 0o600)
	}
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = goDir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		t.Fatalf("expected mutated Go standalone runner (F5-ARITH-OVERFLOW vs F5-DIV-ZERO) to FAIL, got PASS:\n%s", out)
	}
	if !strings.Contains(string(out), "trap code mismatch") {
		t.Fatalf("expected 'trap code mismatch' in Go standalone runner failure, got:\n%s", out)
	}
}

func TestGen3StandaloneRunnersNeverSilentlySkipCases(t *testing.T) {
	sp := testSpan("gen3_skips.fari", 1, 1)
	effProg := ir.NewProgram("gen3_skips")
	effProg.Source = ir.NewSourceFile("gen3_skips.fari", []byte("fari 5\nexport application gen3_skips\n"))
	effProg.Effects = []ir.EffectDecl{
		{
			Name:               "ping_host",
			Kind:               ir.EffExternal,
			RequestType:        ir.TInt64(),
			ResultType:         ir.TInt64(),
			RequiredCapability: "net:ping",
			MaxCalls:           4,
			MaxRequestBytes:    64,
			MaxResultBytes:     64,
			DeadlineMS:         1000,
			Delivery:           ir.DeliveryAtMostOnce,
			Span:               sp,
		},
	}
	effProg.Functions = []ir.FuncDecl{
		{
			Name:    "pure_ok",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body:    ir.EVar("x", ir.TInt64(), sp),
			Span:    sp,
		},
		{
			Name:    "private_pure",
			Export:  false,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body:    ir.EVar("x", ir.TInt64(), sp),
			Span:    sp,
		},
		{
			Name:    "effectful_fn",
			Export:  true,
			Effects: ir.NewEffectRow("ping_host"),
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body:    ir.EVar("x", ir.TInt64(), sp),
			Span:    sp,
		},
	}

	// A. Effectful case MUST NOT be silently skipped on any target.
	bEff, err := EmitRunners(effProg, RunnerOptions{
		GoPackage: "gen3skips",
		OTPModule: "gen3_skips",
		Cases: []DiffTestCase{
			{Name: "pure_case", FnName: "pure_ok", Args: []eval.Value{eval.Int64Val(1)}, Span: sp},
			{Name: "eff_case", FnName: "effectful_fn", Args: []eval.Value{eval.Int64Val(2)}, Span: sp},
		},
	})
	if err != nil {
		t.Fatalf("EmitRunners(effectful): %v", err)
	}
	for _, tg := range []TargetKind{TargetGo, TargetPython, TargetJS, TargetOTP} {
		if msg := bEff.SkippedTargets[tg]; !strings.Contains(strings.ToLower(msg), "effectful") {
			t.Fatalf("expected target %s in SkippedTargets with effectful reason, got %q", tg, msg)
		}
	}
	if len(bEff.GoFiles) != 0 || len(bEff.PythonScript) != 0 || len(bEff.JSScript) != 0 || len(bEff.OTPRunnerErl) != 0 {
		t.Fatalf("expected zero runner scripts emitted when effectful case cannot run, got files=%v", bEff.Files())
	}

	// B. Unexported case MUST NOT be silently skipped on Go, JS, or OTP.
	pureOnlyProg := ir.NewProgram("gen3_unexported")
	pureOnlyProg.Source = ir.NewSourceFile("gen3_unexported.fari", []byte("fari 5\nexport application gen3_unexported\n"))
	pureOnlyProg.Functions = []ir.FuncDecl{
		{
			Name:    "pure_ok",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body:    ir.EVar("x", ir.TInt64(), sp),
			Span:    sp,
		},
		{
			Name:    "private_pure",
			Export:  false,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body:    ir.EVar("x", ir.TInt64(), sp),
			Span:    sp,
		},
	}
	bUnexp, err := EmitRunners(pureOnlyProg, RunnerOptions{
		GoPackage: "gen3unexp",
		OTPModule: "gen3_unexp",
		Cases: []DiffTestCase{
			{Name: "unexp_case", FnName: "private_pure", Args: []eval.Value{eval.Int64Val(7)}, Span: sp},
		},
	})
	if err != nil {
		t.Fatalf("EmitRunners(unexported): %v", err)
	}
	for _, tg := range []TargetKind{TargetGo, TargetJS, TargetOTP} {
		if msg := bUnexp.SkippedTargets[tg]; !strings.Contains(strings.ToLower(msg), "unexported") {
			t.Fatalf("expected target %s in SkippedTargets with unexported reason, got %q", tg, msg)
		}
	}
	if len(bUnexp.GoFiles) != 0 || len(bUnexp.JSScript) != 0 || len(bUnexp.OTPRunnerErl) != 0 {
		t.Fatalf("expected no Go/JS/OTP runner emitted for unexported case")
	}
	runStandalonePy(t, bUnexp.PythonMod, bUnexp.PythonScript)

	// C. Zero executable cases MUST NOT emit passing runners.
	emptyProg := ir.NewProgram("gen3_empty")
	emptyProg.Source = ir.NewSourceFile("gen3_empty.fari", []byte("fari 5\nexport application gen3_empty\n"))
	emptyProg.Functions = []ir.FuncDecl{
		{
			Name:    "hidden_fn",
			Export:  false,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body:    ir.EVar("x", ir.TInt64(), sp),
			Span:    sp,
		},
	}
	bEmpty, err := EmitRunners(emptyProg, RunnerOptions{GoPackage: "gen3empty", OTPModule: "gen3_empty"})
	if err != nil {
		t.Fatalf("EmitRunners(empty): %v", err)
	}
	for _, tg := range []TargetKind{TargetGo, TargetPython, TargetJS, TargetOTP} {
		if msg := bEmpty.SkippedTargets[tg]; !strings.Contains(msg, "0 executable cases") {
			t.Fatalf("expected target %s skipped for 0 executable cases, got %q", tg, msg)
		}
	}
	if len(bEmpty.Files()) != 0 {
		t.Fatalf("expected 0 emitted runner files when 0 cases exist, got %v", bEmpty.Files())
	}
}

func TestGen3JSSchemaDrivenCanonRecordsAndTaggedChoice(t *testing.T) {
	sp := testSpan("gen3_js_schema.fari", 1, 1)
	okBoxT := ir.TNamed("OkBox")
	tagBoxT := ir.TNamed("TagBox")
	tagEvT := ir.TNamed("TagEvent")

	prog := ir.NewProgram("gen3_js_schema")
	prog.Source = ir.NewSourceFile("gen3_js_schema.fari", []byte("fari 5\nexport application gen3_js_schema\n"))
	prog.Types = []ir.TypeDecl{
		{
			Name:   "OkBox",
			Export: true,
			Body: &ir.Type{
				Kind: ir.TypeRecord,
				Name: "OkBox",
				Fields: []ir.FieldDecl{
					{Name: "ok", Type: ir.TBool(), Span: sp},
					{Name: "value", Type: ir.TInt64(), Span: sp},
				},
			},
			Span: sp,
		},
		{
			Name:   "TagBox",
			Export: true,
			Body: &ir.Type{
				Kind: ir.TypeRecord,
				Name: "TagBox",
				Fields: []ir.FieldDecl{
					{Name: "tag", Type: ir.TUtf8(0, 32), Span: sp},
					{Name: "n", Type: ir.TInt64(), Span: sp},
				},
			},
			Span: sp,
		},
		{
			Name:   "TagEvent",
			Export: true,
			Body: &ir.Type{
				Kind: ir.TypeChoice,
				Name: "TagEvent",
				Variants: []ir.VariantDecl{
					{
						Name: "Tagged",
						Tag:  1,
						Fields: []ir.FieldDecl{
							{Name: "tag", Type: ir.TUtf8(0, 32), Span: sp},
							{Name: "code", Type: ir.TInt64(), Span: sp},
						},
						Span: sp,
					},
					{
						Name:   "Plain",
						Tag:    2,
						Fields: []ir.FieldDecl{{Name: "code", Type: ir.TInt64(), Span: sp}},
						Span:   sp,
					},
				},
			},
			Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "make_ok_box",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
			Return:  okBoxT,
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "OkBox",
				Fields: []ir.FieldInit{
					{Name: "ok", Value: ir.EBool(true, sp), Span: sp},
					{Name: "value", Value: ir.EVar("n", ir.TInt64(), sp), Span: sp},
				},
				Type: okBoxT,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "make_tag_box",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 32), Span: sp}},
			Return:  tagBoxT,
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "TagBox",
				Fields: []ir.FieldInit{
					{Name: "tag", Value: ir.EVar("s", ir.TUtf8(0, 32), sp), Span: sp},
					{Name: "n", Value: ir.EInt(9, ir.TInt64(), sp), Span: sp},
				},
				Type: tagBoxT,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "make_tagged_choice",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 32), Span: sp}},
			Return:  tagEvT,
			Body: &ir.Expr{
				Kind:     ir.ExprChoice,
				TypeName: "TagEvent",
				Variant:  "Tagged",
				Fields: []ir.FieldInit{
					{Name: "tag", Value: ir.EVar("s", ir.TUtf8(0, 32), sp), Span: sp},
					{Name: "code", Value: ir.EInt(77, ir.TInt64(), sp), Span: sp},
				},
				Type: tagEvT,
				Span: sp,
			},
			Span: sp,
		},
	}

	opts := &RunOptions{Targets: AllSupportedTargets()}
	for _, tc := range []struct {
		fn   string
		args []eval.Value
	}{
		{"make_ok_box", []eval.Value{eval.Int64Val(42)}},
		{"make_tag_box", []eval.Value{eval.StringVal("my-rec-tag")}},
		{"make_tagged_choice", []eval.Value{eval.StringVal("payload-tag")}},
	} {
		dr, err := RunDifferentialCall(prog, tc.fn, tc.args, opts)
		if err != nil {
			t.Fatalf("RunDifferentialCall(%s) error: %v", tc.fn, err)
		}
		if !dr.Matched || len(dr.Outcomes) != 5 {
			t.Fatalf("RunDifferentialCall(%s) failed across all 5 targets: matched=%v reason=%s outcomes=%+v",
				tc.fn, dr.Matched, dr.Reason, dr.Outcomes)
		}
	}

	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen3jsschema",
		OTPModule: "gen3_js_schema",
		Cases: []DiffTestCase{
			{Name: "ok_box", FnName: "make_ok_box", Args: []eval.Value{eval.Int64Val(42)}, Span: sp},
			{Name: "tag_box", FnName: "make_tag_box", Args: []eval.Value{eval.StringVal("my-rec-tag")}, Span: sp},
			{Name: "tagged_choice", FnName: "make_tagged_choice", Args: []eval.Value{eval.StringVal("payload-tag")}, Span: sp},
		},
	})
	if err != nil || len(bundle.SkippedTargets) != 0 {
		t.Fatalf("EmitRunners(gen3_js_schema): err=%v skipped=%v", err, bundle.SkippedTargets)
	}
	runStandaloneGo(t, bundle.GoFiles)
	runStandalonePy(t, bundle.PythonMod, bundle.PythonScript)
	runStandaloneJS(t, bundle.JSMod, bundle.JSScript)
	runStandaloneOTP(t, "gen3_js_schema", bundle.OTPErlangMod, bundle.OTPRunnerErl)
}

func TestGen3StandaloneRunnersSpecialStringsAndLargeFloats(t *testing.T) {
	sp := testSpan("gen3_str_json.fari", 1, 1)
	prog := ir.NewProgram("gen3_str_json")
	prog.Source = ir.NewSourceFile("gen3_str_json.fari", []byte("fari 5\nexport application gen3_str_json\n"))
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "echo_str",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 64), Span: sp}},
			Return:  ir.TUtf8(0, 64),
			Body:    ir.EVar("s", ir.TUtf8(0, 64), sp),
			Span:    sp,
		},
	}

	specials := []string{"café", "a<b&c>d", "café <tag> & \"quotes\""}
	opts := &RunOptions{Targets: AllSupportedTargets()}
	var cases []DiffTestCase
	for i, s := range specials {
		dr, err := RunDifferentialCall(prog, "echo_str", []eval.Value{eval.StringVal(s)}, opts)
		if err != nil {
			t.Fatalf("RunDifferentialCall(echo_str, %q) error: %v", s, err)
		}
		if !dr.Matched || len(dr.Outcomes) != 5 {
			t.Fatalf("RunDifferentialCall(echo_str, %q) failed: matched=%v reason=%s outcomes=%+v",
				s, dr.Matched, dr.Reason, dr.Outcomes)
		}
		cases = append(cases, DiffTestCase{
			Name:   "str_" + string(rune('a'+i)),
			FnName: "echo_str",
			Args:   []eval.Value{eval.StringVal(s)},
			Span:   sp,
		})
	}

	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen3strjson",
		OTPModule: "gen3_str_json",
		Cases:     cases,
	})
	if err != nil || len(bundle.SkippedTargets) != 0 {
		t.Fatalf("EmitRunners(gen3_str_json): err=%v skipped=%v", err, bundle.SkippedTargets)
	}
	runStandaloneGo(t, bundle.GoFiles)
	runStandalonePy(t, bundle.PythonMod, bundle.PythonScript)
	runStandaloneJS(t, bundle.JSMod, bundle.JSScript)
	runStandaloneOTP(t, "gen3_str_json", bundle.OTPErlangMod, bundle.OTPRunnerErl)
}

func TestGen3NonBlockingClockMSStrictGoDecodeAndPQueueTies(t *testing.T) {
	sp := testSpan("gen3_nb.fari", 1, 1)

	// 1. Strict Go output JSON decoding must return errors instead of silently coercing to zero values.
	recT := &ir.Type{
		Kind: ir.TypeRecord,
		Name: "StrictRec",
		Fields: []ir.FieldDecl{
			{Name: "flag", Type: ir.TBool(), Span: sp},
			{Name: "label", Type: ir.TUtf8(0, 32), Span: sp},
		},
	}
	choiceT := &ir.Type{
		Kind: ir.TypeChoice,
		Name: "StrictChoice",
		Variants: []ir.VariantDecl{
			{Name: "Item", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		},
	}
	badCases := []struct {
		name string
		typ  *ir.Type
		raw  string
	}{
		{"wrong_bool", ir.TBool(), `"not_a_bool"`},
		{"wrong_str", ir.TUtf8(0, 32), `123`},
		{"wrong_seq", ir.TSeq(ir.TInt64(), 0, 8), `"not_a_seq"`},
		{"missing_rec_field", recT, `{"flag":true}`},
		{"mistyped_rec_field", recT, `{"flag":"yes","label":"ok"}`},
		{"missing_opt_some", ir.TOption(ir.TInt64()), `{}`},
		{"missing_res_ok", ir.TResult(ir.TInt64(), ir.TUtf8(0, 8)), `{}`},
		{"unknown_choice_variant", choiceT, `{"tag":"Nope"}`},
		{"missing_choice_field", choiceT, `{"tag":"Item","fields":{}}`},
	}
	for _, bc := range badCases {
		if _, err := normalizeGoOutputJSON(nil, bc.typ, []byte(bc.raw)); err == nil {
			t.Errorf("strict Go decode %s (%s): expected error, got nil", bc.name, bc.raw)
		}
	}
	// Empty Go nil slices (`null` in JSON) remain valid empty Seq/Bytes.
	if v, err := normalizeGoOutputJSON(nil, ir.TSeq(ir.TInt64(), 0, 8), []byte(`null`)); err != nil {
		t.Errorf("nil Go slice JSON null should remain valid empty seq: %v", err)
	} else if raw, _ := json.Marshal(v); string(raw) != `{"kind":"seq","v":[]}` {
		t.Errorf("unexpected empty seq json: %s", raw)
	}

	// 2. Property batch ClockMS wiring (both VirtualClock and explicit opts.ClockMS).
	arithProg := buildArithmeticProgram()
	arithProg.Generators = []ir.GeneratorSpec{
		{Name: "small_g", Kind: ir.GenIntRange, OutputType: ir.TInt64(), MinInt: 1, MaxInt: 10, Span: sp},
	}
	prop := ir.PropertySpec{
		Name: "clock_prop",
		Quantifiers: []ir.GeneratorBinding{
			{Name: "x", Type: ir.TInt64(), Generator: "small_g", Span: sp},
		},
		Invariant: &ir.Expr{
			Kind:  ir.ExprBinary,
			BinOp: ir.OpEq,
			Left:  &ir.Expr{Kind: ir.ExprCall, Name: "add_i64", Args: []*ir.Expr{ir.EVar("x", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp)}, Type: ir.TInt64(), Span: sp},
			Right: ir.EVar("x", ir.TInt64(), sp),
			Type:  ir.TBool(),
			Span:  sp,
		},
		MaxCases:     2,
		VirtualClock: true,
		Span:         sp,
	}
	pRes, err := RunProperty(arithProg, prop, 42, &RunOptions{
		Targets: []TargetKind{TargetEval, TargetGo},
		ClockMS: 5000,
	})
	if err != nil || !pRes.Passed || pRes.VirtualClock == nil || pRes.VirtualClock.NowMS() != 5010 {
		t.Fatalf("RunProperty with ClockMS=5000 + VirtualClock failed: err=%v res=%+v", err, pRes)
	}

	// 3. PQueue FIFO tie-breaking parity across ALL 5 targets (eval, go, python, js, otp).
	pqT0 := &ir.Type{Kind: ir.TypePQueue, Elem: ir.TUtf8(0, 16), Priority: ir.TInt64(), Order: ir.OrderAsc, Max: 1}
	pqT1 := &ir.Type{Kind: ir.TypePQueue, Elem: ir.TUtf8(0, 16), Priority: ir.TInt64(), Order: ir.OrderAsc, Max: 2}
	pqT2 := &ir.Type{Kind: ir.TypePQueue, Elem: ir.TUtf8(0, 16), Priority: ir.TInt64(), Order: ir.OrderAsc, Max: 3}
	pqProg := ir.NewProgram("gen3_pq_ties")
	pqProg.Source = ir.NewSourceFile("gen3_pq_ties.fari", []byte("fari 5\nexport application gen3_pq_ties\n"))
	pqProg.Functions = []ir.FuncDecl{
		{
			Name:    "push_tie",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "prio", Type: ir.TInt64(), Span: sp}},
			Return:  pqT2,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "pq0", Type: pqT0, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 1, Type: pqT0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq1", Type: pqT1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq0", pqT0, sp), Args: []*ir.Expr{ir.EStr("first", 16, sp), ir.EVar("prio", ir.TInt64(), sp)}, Capacity: 2, Type: pqT1, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq1", pqT1, sp), Args: []*ir.Expr{ir.EStr("second", 16, sp), ir.EVar("prio", ir.TInt64(), sp)}, Capacity: 3, Type: pqT2, Span: sp},
				Type: pqT2,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "opt_noop",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Return:  ir.TOption(ir.TInt64()),
			Body:    &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: sp},
			Span:    sp,
		},
	}
	pqRes, err := RunDifferentialCall(pqProg, "push_tie", []eval.Value{eval.Int64Val(10)}, &RunOptions{
		Targets: AllSupportedTargets(),
	})
	if err != nil {
		t.Fatalf("PQueue FIFO tie-breaking RunDifferentialCall error: %v", err)
	}
	if !pqRes.Matched || len(pqRes.Outcomes) != 5 {
		t.Fatalf("PQueue FIFO tie-breaking parity failed across all 5 targets: matched=%v reason=%s outcomes=%+v",
			pqRes.Matched, pqRes.Reason, pqRes.Outcomes)
	}
	if !strings.Contains(pqRes.Outcomes[0].ValueJSON, `"first"`) ||
		strings.Index(pqRes.Outcomes[0].ValueJSON, `"first"`) > strings.Index(pqRes.Outcomes[0].ValueJSON, `"second"`) {
		t.Fatalf("expected FIFO tie order first before second, got %s", pqRes.Outcomes[0].ValueJSON)
	}
}

func runStandaloneGo(t *testing.T, files map[string][]byte) {
	t.Helper()
	if len(files) == 0 {
		t.Fatalf("empty standalone Go runner files")
	}
	dir := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, content, 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("standalone Go runner failed (%v):\n%s", err, out)
	}
}

func runStandalonePy(t *testing.T, mod, script []byte) {
	t.Helper()
	if len(mod) == 0 || len(script) == 0 {
		t.Fatalf("empty standalone Python runner")
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "fari_mod.py"), mod, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "runner.py"), script, 0o600)
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 required: %v", err)
	}
	if out, err := exec.Command(pyBin, filepath.Join(dir, "runner.py")).CombinedOutput(); err != nil {
		t.Fatalf("standalone Python runner failed (%v):\n%s", err, out)
	}
}

func runStandaloneJS(t *testing.T, mod, script []byte) {
	t.Helper()
	if len(mod) == 0 || len(script) == 0 {
		t.Fatalf("empty standalone JS runner")
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "mod.mjs"), mod, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "runner.mjs"), script, 0o600)
	gjsBin, err := exec.LookPath("gjs")
	if err != nil {
		t.Fatalf("gjs required: %v", err)
	}
	if out, err := exec.Command(gjsBin, "-m", filepath.Join(dir, "runner.mjs")).CombinedOutput(); err != nil {
		t.Fatalf("standalone JS runner failed (%v):\n%s", err, out)
	}
}

func runStandaloneOTP(t *testing.T, modName string, mod, runner []byte) {
	t.Helper()
	if len(mod) == 0 || len(runner) == 0 {
		t.Fatalf("empty standalone OTP runner")
	}
	erlcPath, err := findBeamTool("", "erlc")
	if err != nil {
		t.Fatalf("erlc required: %v", err)
	}
	erlPath, err := findBeamTool("", "erl")
	if err != nil {
		t.Fatalf("erl required: %v", err)
	}
	dir := t.TempDir()
	modFile := filepath.Join(dir, modName+".erl")
	runFile := filepath.Join(dir, modName+"_harness.erl")
	_ = os.WriteFile(modFile, mod, 0o600)
	_ = os.WriteFile(runFile, runner, 0o600)
	if out, err := exec.Command(erlcPath, "-o", dir, modFile, runFile).CombinedOutput(); err != nil {
		t.Fatalf("erlc standalone OTP runner failed (%v):\n%s", err, out)
	}
	if out, err := exec.Command(erlPath, erlExecArgs(dir, modName+"_harness", "run")...).CombinedOutput(); err != nil || !strings.Contains(string(out), "OTP_HARNESS_OK") {
		t.Fatalf("erl standalone OTP runner failed (%v):\n%s", err, out)
	}
}
