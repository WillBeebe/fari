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

// TestGen2LastResultScenarioShrinkPreservesFailingEvent proves that shrinking a
// failing multi-event functional scenario whose assertion reads `last_result`
// NEVER collapses to an empty 0-event trace via an unbound-var eval error.
func TestGen2LastResultScenarioShrinkPreservesFailingEvent(t *testing.T) {
	sp := testSpan("last_res.fari", 1, 1)
	prog := ir.NewProgram("last_res_app")
	prog.Source = ir.NewSourceFile("last_res.fari", []byte("fari 5\nexport application last_res_app\n"))
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "inc",
			Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("n", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
			Span:   sp,
		},
	}

	sc := ir.ScenarioSpec{
		Name:    "last_result_positive",
		EntryFn: "inc",
		Seed:    19,
		Events: []ir.ScenarioEventSpec{
			{AtMS: 10, Kind: "inc", Payload: ir.EInt(5, ir.TInt64(), sp), Span: testSpan("last_res.fari", 10, 3)},
			{AtMS: 20, Kind: "inc", Payload: ir.EInt(10, ir.TInt64(), sp), Span: testSpan("last_res.fari", 11, 3)},
			{AtMS: 30, Kind: "inc", Payload: ir.EInt(-5, ir.TInt64(), sp), Span: testSpan("last_res.fari", 12, 3)},
		},
		Assertions: []ir.ScenarioAssertion{
			{
				Name:    "check_pos",
				Expr:    ir.EBinary(ir.OpGt, ir.EVar("last_result", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), testSpan("last_res.fari", 13, 3)),
				Message: "last_result must be positive",
				Span:    testSpan("last_res.fari", 13, 3),
			},
		},
		Span: sp,
	}

	res, err := RunScenario(prog, sc, nil, &RunOptions{Targets: []TargetKind{TargetEval}})
	if err != nil {
		t.Fatalf("RunScenario err: %v", err)
	}
	if res.Passed || res.Repro == nil {
		t.Fatalf("expected failing scenario with repro, got %+v", res)
	}
	if res.Repro.DivergentField != "assertion:check_pos" || res.Repro.GotSummary != "false" {
		t.Fatalf("expected logic assertion failure (assertion:check_pos / false), got field=%q got=%q reason=%q",
			res.Repro.DivergentField, res.Repro.GotSummary, res.Repro.Reason)
	}
	if res.Repro.MinimizedLen != 1 || len(res.Repro.Events) != 1 {
		t.Fatalf("expected minimized trace len=1 (must NOT collapse to 0 via unbound last_result), got MinimizedLen=%d events=%+v",
			res.Repro.MinimizedLen, res.Repro.Events)
	}
	if res.Repro.Events[0].Payload == nil || res.Repro.Events[0].Payload.IntVal != -5 {
		t.Fatalf("expected surviving failing event payload=-5, got %+v", res.Repro.Events[0])
	}

	// Direct ShrinkScenarioSpec call must ALSO preserve the failing event and reject 0-event unbound-var eval errors.
	vr, _, vErr := ValidateProgramForHarness(prog)
	if vErr != nil {
		t.Fatalf("ValidateProgramForHarness: %v", vErr)
	}
	minSC, _, minRes, sErr := ShrinkScenarioSpec(sc, 32, func(cand ir.ScenarioSpec) (*ScenarioResult, error) {
		return evalScenarioOnce(prog, vr, cand, nil, NewVirtualClock(0), []TargetKind{TargetEval}, nil)
	})
	if sErr != nil {
		t.Fatalf("ShrinkScenarioSpec err: %v", sErr)
	}
	if len(minSC.Events) != 1 || minSC.Events[0].Payload.IntVal != -5 {
		t.Fatalf("direct ShrinkScenarioSpec collapsed or kept wrong event: %+v", minSC.Events)
	}
	if minRes == nil || minRes.Repro == nil || minRes.Repro.DivergentField != "assertion:check_pos" {
		t.Fatalf("direct ShrinkScenarioSpec lost failure mode: %+v", minRes)
	}
}

// TestGen2AssertionIndexAndOutcomeMerge verifies nil-assertion index mapping in
// verifyScenarioAssertionsOnTargets and non-destructive TargetOutcomes merging.
func TestGen2AssertionIndexAndOutcomeMerge(t *testing.T) {
	// 1. mergeTargetOutcomes preserves an earlier failure rather than overwriting with OK.
	existing := []TargetOutcome{
		{Target: TargetEval, Status: OutcomeOK, Passed: true},
		{Target: TargetGo, Status: OutcomeInfraError, Passed: false, Error: "earlier go failure"},
	}
	incoming := []TargetOutcome{
		{Target: TargetEval, Status: OutcomeOK, Passed: true},
		{Target: TargetGo, Status: OutcomeOK, Passed: true},
		{Target: TargetPython, Status: OutcomeOK, Passed: true},
	}
	merged := mergeTargetOutcomes(existing, incoming)
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged target outcomes, got %d: %+v", len(merged), merged)
	}
	if merged[1].Target != TargetGo || merged[1].Status != OutcomeInfraError || merged[1].Error != "earlier go failure" {
		t.Fatalf("expected earlier Go failure preserved, got %+v", merged[1])
	}

	// 2. verifyScenarioAssertionsOnTargets with a skipped nil assertion[0] must mark assertion[1] on failure.
	prog := buildArithmeticProgram()
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		t.Fatalf("ValidateProgramForHarness: %v", err)
	}
	sp := testSpan("nil_assert.fari", 5, 1)
	sc := ir.ScenarioSpec{
		Name: "nil_first_assert",
		Assertions: []ir.ScenarioAssertion{
			{Name: "skipped_nil", Expr: nil, Span: sp},
			{Name: "real_assert", Expr: ir.EBinary(ir.OpEq, ir.EInt(2, ir.TInt64(), sp), ir.EInt(2, ir.TInt64(), sp), ir.TBool(), sp), Span: sp},
		},
		Span: sp,
	}
	res := &ScenarioResult{
		Scenario: sc.Name,
		Passed:   true,
		Assertions: []AssertionResult{
			{Name: "skipped_nil", Passed: true},
			{Name: "real_assert", Passed: true},
		},
	}
	ran, vErr := verifyScenarioAssertionsOnTargets(
		prog, vr, sc, nil, nil, nil, nil, nil, 0,
		[]TargetKind{TargetEval, TargetKind("bogus_target")},
		&RunOptions{Targets: []TargetKind{TargetEval, TargetKind("bogus_target")}},
		res,
	)
	if vErr != nil || !ran {
		t.Fatalf("expected ran=true err=nil, got ran=%v err=%v", ran, vErr)
	}
	if res.Passed {
		t.Fatal("expected bogus_target verification to fail")
	}
	if !res.Assertions[0].Passed || res.Assertions[1].Passed {
		t.Fatalf("expected Assertions[0] untouched and Assertions[1] marked failed, got %+v", res.Assertions)
	}
}

// TestGen2ChoiceJsonNameCrossTargetParity proves Choice variant fields with custom
// JsonName normalize identically across Go, Python, JS, OTP, and reference eval.
func TestGen2ChoiceJsonNameCrossTargetParity(t *testing.T) {
	sp := testSpan("choice_jname.fari", 1, 1)
	prog := ir.NewProgram("choice_jname")
	prog.Source = ir.NewSourceFile("choice_jname.fari", []byte("fari 5\nexport application choice_jname\n"))
	choiceT := ir.TChoice("",
		ir.VariantDecl{
			Name: "Assigned",
			Tag:  1,
			Fields: []ir.FieldDecl{
				{Name: "user_id", JsonName: "userId", Type: ir.TInt64(), Span: sp},
				{Name: "display_name", JsonName: "displayName", Type: ir.TUtf8(0, 64), Span: sp},
			},
			Span: sp,
		},
		ir.VariantDecl{Name: "Empty", Tag: 2, Span: sp},
	)
	prog.Types = []ir.TypeDecl{{Name: "Assignment", Export: true, Body: choiceT, Span: sp}}
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "make_assignment",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "uid", Type: ir.TInt64(), Span: sp},
				{Name: "nm", Type: ir.TUtf8(0, 64), Span: sp},
			},
			Return: ir.TNamed("Assignment"),
			Body: &ir.Expr{
				Kind:     ir.ExprChoice,
				TypeName: "Assignment",
				Variant:  "Assigned",
				Fields: []ir.FieldInit{
					{Name: "user_id", Value: ir.EVar("uid", ir.TInt64(), sp)},
					{Name: "display_name", Value: ir.EVar("nm", ir.TUtf8(0, 64), sp)},
				},
				Type: ir.TNamed("Assignment"),
				Span: sp,
			},
			Span: sp,
		},
	}

	dr, err := RunDifferentialCall(prog, "make_assignment",
		[]eval.Value{eval.Int64Val(42), eval.StringVal("ada")},
		&RunOptions{Targets: AllSupportedTargets()})
	if err != nil {
		t.Fatalf("RunDifferentialCall: %v", err)
	}
	if !dr.Matched {
		t.Fatalf("Choice JsonName cross-target parity failed: %s\noutcomes=%+v", dr.Reason, dr.Outcomes)
	}
	if !strings.Contains(dr.Outcomes[0].ValueJSON, `"user_id"`) || !strings.Contains(dr.Outcomes[0].ValueJSON, `"display_name"`) {
		t.Fatalf("unexpected canonical Choice JSON: %s", dr.Outcomes[0].ValueJSON)
	}
}

// TestGen2CollectionsCanonicalParityAll5Targets proves Map, Set, Queue, and PQueue
// serialize to canonical structured JSON (not runtime-specific "other" strings) and
// match across ALL 5 targets (eval, go, python, js, otp) as both return values and inputs.
func TestGen2CollectionsCanonicalParityAll5Targets(t *testing.T) {
	sp := testSpan("colls.fari", 1, 1)
	mapT0 := ir.TMap(ir.TUtf8(0, 32), ir.TInt64(), 1)
	mapT1 := ir.TMap(ir.TUtf8(0, 32), ir.TInt64(), 2)
	mapT2 := ir.TMap(ir.TUtf8(0, 32), ir.TInt64(), 3)
	mapEchoT := ir.TMap(ir.TUtf8(0, 32), ir.TInt64(), 16)
	setT0 := ir.TSet(ir.TInt64(), 1)
	setT1 := ir.TSet(ir.TInt64(), 2)
	setT2 := ir.TSet(ir.TInt64(), 3)
	queueT0 := ir.TQueue(ir.TInt64(), 1)
	queueT1 := ir.TQueue(ir.TInt64(), 2)
	queueT2 := ir.TQueue(ir.TInt64(), 3)
	pqueueT0 := ir.TPQueue(ir.TUtf8(0, 32), ir.TInt64(), ir.OrderAsc, 1)
	pqueueT1 := ir.TPQueue(ir.TUtf8(0, 32), ir.TInt64(), ir.OrderAsc, 2)
	pqueueT2 := ir.TPQueue(ir.TUtf8(0, 32), ir.TInt64(), ir.OrderAsc, 3)

	prog := ir.NewProgram("colls_app")
	prog.Source = ir.NewSourceFile("colls.fari", []byte("fari 5\nexport application colls_app\n"))
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "build_map",
			Export: true,
			Params: []ir.ParamDecl{{Name: "k", Type: ir.TUtf8(0, 32), Span: sp}, {Name: "v", Type: ir.TInt64(), Span: sp}},
			Return: mapT2,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "m0", Type: mapT0, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 1, Type: mapT0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "m1", Type: mapT1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m0", mapT0, sp), Args: []*ir.Expr{ir.EStr("zeta", 32, sp), ir.EInt(9, ir.TInt64(), sp)}, Capacity: 2, Type: mapT1, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m1", mapT1, sp), Args: []*ir.Expr{ir.EVar("k", ir.TUtf8(0, 32), sp), ir.EVar("v", ir.TInt64(), sp)}, Capacity: 3, Type: mapT2, Span: sp},
				Type: mapT2,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "echo_map",
			Export: true,
			Params: []ir.ParamDecl{{Name: "m", Type: mapEchoT, Span: sp}},
			Return: mapEchoT,
			Body:   ir.EVar("m", mapEchoT, sp),
			Span:   sp,
		},
		{
			Name:   "build_set",
			Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}, {Name: "b", Type: ir.TInt64(), Span: sp}},
			Return: setT2,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "s0", Type: setT0, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetNew, Capacity: 1, Type: setT0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "s1", Type: setT1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("s0", setT0, sp), Args: []*ir.Expr{ir.EVar("a", ir.TInt64(), sp)}, Capacity: 2, Type: setT1, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("s1", setT1, sp), Args: []*ir.Expr{ir.EVar("b", ir.TInt64(), sp)}, Capacity: 3, Type: setT2, Span: sp},
				Type: setT2,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "build_queue",
			Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}, {Name: "b", Type: ir.TInt64(), Span: sp}},
			Return: queueT2,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "q0", Type: queueT0, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueNew, Capacity: 1, Type: queueT0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "q1", Type: queueT1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q0", queueT0, sp), Args: []*ir.Expr{ir.EVar("a", ir.TInt64(), sp)}, Capacity: 2, Type: queueT1, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q1", queueT1, sp), Args: []*ir.Expr{ir.EVar("b", ir.TInt64(), sp)}, Capacity: 3, Type: queueT2, Span: sp},
				Type: queueT2,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "build_pqueue",
			Export: true,
			Params: []ir.ParamDecl{{Name: "p1", Type: ir.TInt64(), Span: sp}, {Name: "p2", Type: ir.TInt64(), Span: sp}},
			Return: pqueueT2,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "pq0", Type: pqueueT0, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 1, Type: pqueueT0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq1", Type: pqueueT1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq0", pqueueT0, sp), Args: []*ir.Expr{ir.EStr("low", 32, sp), ir.EVar("p1", ir.TInt64(), sp)}, Capacity: 2, Type: pqueueT1, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq1", pqueueT1, sp), Args: []*ir.Expr{ir.EStr("high", 32, sp), ir.EVar("p2", ir.TInt64(), sp)}, Capacity: 3, Type: pqueueT2, Span: sp},
				Type: pqueueT2,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "peek_queue",
			Export: true,
			Params: []ir.ParamDecl{{Name: "q", Type: queueT2, Span: sp}},
			Return: ir.TOption(ir.TInt64()),
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePeek, Target: ir.EVar("q", queueT2, sp), Type: ir.TOption(ir.TInt64()), Span: sp},
			Span:   sp,
		},
	}

	inMap := eval.Value{
		Kind: eval.ValMap,
		Cap:  16,
		Entries: []eval.MapEntry{
			{Key: eval.StringVal("b"), Value: eval.Int64Val(2)},
			{Key: eval.StringVal("a"), Value: eval.Int64Val(1)},
		},
	}

	inQueue := eval.Value{
		Kind:  eval.ValQueue,
		Cap:   3,
		Elems: []eval.Value{eval.Int64Val(11), eval.Int64Val(22)},
	}

	cases := []BatchCallCase{
		{Name: "map", FnName: "build_map", Args: []eval.Value{eval.StringVal("alpha"), eval.Int64Val(3)}, Span: sp},
		{Name: "echo_map", FnName: "echo_map", Args: []eval.Value{inMap}, Span: sp},
		{Name: "set", FnName: "build_set", Args: []eval.Value{eval.Int64Val(30), eval.Int64Val(10)}, Span: sp},
		{Name: "queue", FnName: "build_queue", Args: []eval.Value{eval.Int64Val(7), eval.Int64Val(2)}, Span: sp},
		{Name: "peek_queue", FnName: "peek_queue", Args: []eval.Value{inQueue}, Span: sp},
		// Push low with prio=50 then high with prio=5 -> Go stores unsorted insertion order, must canonicalize to pop order [high(5), low(50)]!
		{Name: "pqueue", FnName: "build_pqueue", Args: []eval.Value{eval.Int64Val(50), eval.Int64Val(5)}, Span: sp},
	}

	batchRes, err := RunDifferentialBatch(prog, cases, &RunOptions{Targets: AllSupportedTargets()})
	if err != nil {
		t.Fatalf("RunDifferentialBatch(collections): %v", err)
	}
	wantKinds := []string{`"kind":"map"`, `"kind":"map"`, `"kind":"set"`, `"kind":"queue"`, `"kind":"option"`, `"kind":"pqueue"`}
	for i, br := range batchRes {
		if !br.Matched {
			t.Fatalf("collection case %s diverged across 5 targets: %s\noutcomes=%+v", br.Case.Name, br.Reason, br.Outcomes)
		}
		if len(br.Outcomes) != 5 {
			t.Fatalf("collection case %s expected 5 outcomes, got %d", br.Case.Name, len(br.Outcomes))
		}
		if strings.Contains(br.Outcomes[0].ValueJSON, `"kind":"other"`) {
			t.Fatalf("collection case %s fell back to 'other': %s", br.Case.Name, br.Outcomes[0].ValueJSON)
		}
		if !strings.Contains(br.Outcomes[0].ValueJSON, wantKinds[i]) {
			t.Fatalf("collection case %s expected %s, got %s", br.Case.Name, wantKinds[i], br.Outcomes[0].ValueJSON)
		}
	}
}

// TestGen2TrapReasonParityAndOTPCrashInfra proves:
//  1. Two targets trapping for DIFFERENT reasons (e.g. F5-DIV-ZERO vs F5-ARITH-OVERFLOW) NEVER match.
//  2. An Erlang runtime/emitter crash (function_clause / badarg) is classified as OutcomeInfraError,
//     NOT OutcomeTrap, so it NEVER matches a legitimate reference trap in differential runs or standalone runners.
func TestGen2TrapReasonParityAndOTPCrashInfra(t *testing.T) {
	// 1. Different trap reasons MUST mismatch!
	divTrap := trapOutcome(TargetEval, "F5-DIV-ZERO", "E-DIV-BY-ZERO: division by zero")
	ovfTrap := trapOutcome(TargetGo, "F5-ARITH-OVERFLOW", "F5-BOUND: signed integer add overflow")
	if mm := compareOutcomes(divTrap, ovfTrap); mm == "" || !strings.Contains(mm, "trap code mismatch") {
		t.Fatalf("expected trap code mismatch for F5-DIV-ZERO vs F5-ARITH-OVERFLOW, got %q", mm)
	}

	// Prove live end-to-end across Go, Python, JS, and OTP: eval traps with F5-DIV-ZERO while target
	// module triggers F5-ARITH-OVERFLOW instead -> compareOutcomes catches it on ALL 4 targets!
	divProg := buildDivProgram()
	divFn := divProg.LookupFunc("div_i64")
	divArgs := []eval.Value{eval.Int64Val(10), eval.Int64Val(0)}

	// Build a program whose div_i64 overflows MaxInt64+1 instead of dividing by zero.
	sp := testSpan("ovf_instead.fari", 1, 1)
	ovfProg := ir.NewProgram("div_app")
	ovfProg.Source = ir.NewSourceFile("div_app.fari", []byte("fari 5\nexport application div_app\n"))
	ovfProg.Functions = []ir.FuncDecl{
		{
			Name:   "div_i64",
			Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}, {Name: "b", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpAdd, ir.EInt(math.MaxInt64, ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
			Span:   sp,
		},
	}

	goOvf, err := emitgo.Emit(ovfProg, emitgo.Options{Package: "div_app", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo(ovf): %v", err)
	}
	goRes := ExecuteGoCall(ovfProg, goOvf.Code, "div_app", divFn, divArgs, optTimeoutOrDefault(nil))
	if goRes.Status != OutcomeTrap || goRes.TrapCode != "F5-ARITH-OVERFLOW" || compareOutcomes(divTrap, goRes) == "" {
		t.Fatalf("expected Go overflow trap to mismatch eval div-by-zero trap, got %+v", goRes)
	}

	pyOvf, err := emitpy.EmitDefault(ovfProg)
	if err != nil {
		t.Fatalf("emitpy(ovf): %v", err)
	}
	pyRes := ExecutePythonCall(ovfProg, pyOvf.Py, divFn, divArgs, "", optTimeoutOrDefault(nil))
	if pyRes.Status != OutcomeTrap || pyRes.TrapCode != "F5-ARITH-OVERFLOW" || compareOutcomes(divTrap, pyRes) == "" {
		t.Fatalf("expected Python overflow trap to mismatch eval div-by-zero trap, got %+v", pyRes)
	}

	jsOvf, err := emitjs.EmitDefault(ovfProg)
	if err != nil {
		t.Fatalf("emitjs(ovf): %v", err)
	}
	jsRes := ExecuteJSCall(ovfProg, jsOvf.JS, divFn, divArgs, "", optTimeoutOrDefault(nil))
	if jsRes.Status != OutcomeTrap || jsRes.TrapCode != "F5-ARITH-OVERFLOW" || compareOutcomes(divTrap, jsRes) == "" {
		t.Fatalf("expected JS overflow trap to mismatch eval div-by-zero trap, got %+v", jsRes)
	}

	otpOvf, err := emitotp.Emit(ovfProg, emitotp.Options{Module: "div_app"})
	if err != nil {
		t.Fatalf("emitotp(ovf): %v", err)
	}
	otpRes := ExecuteOTPCall(ovfProg, otpOvf.Erlang, "div_app", divFn, divArgs, "", "", optTimeoutOrDefault(nil))
	if otpRes.Status != OutcomeTrap || otpRes.TrapCode != "F5-ARITH-OVERFLOW" || compareOutcomes(divTrap, otpRes) == "" {
		t.Fatalf("expected OTP overflow trap to mismatch eval div-by-zero trap, got %+v", otpRes)
	}

	// 2. Live OTP emitter/runtime crashes (function_clause & badarg) MUST produce OutcomeInfraError, NEVER OutcomeTrap!
	crashFC := []byte("-module(div_app).\n-export([f_div_i64/2]).\nf_div_i64(A, _B) when A =:= impossible -> 0.\n")
	fcRes := ExecuteOTPCall(divProg, crashFC, "div_app", divFn, divArgs, "", "", optTimeoutOrDefault(nil))
	if fcRes.Status != OutcomeInfraError || compareOutcomes(divTrap, fcRes) == "" {
		t.Fatalf("expected OTP function_clause crash to be OutcomeInfraError (NOT OutcomeTrap), got %+v", fcRes)
	}

	crashBadArg := []byte("-module(div_app).\n-export([f_div_i64/2]).\nf_div_i64(_A, _B) -> element(99, {a}).\n")
	baRes := ExecuteOTPCall(divProg, crashBadArg, "div_app", divFn, divArgs, "", "", optTimeoutOrDefault(nil))
	if baRes.Status != OutcomeInfraError || compareOutcomes(divTrap, baRes) == "" {
		t.Fatalf("expected OTP badarg crash to be OutcomeInfraError (NOT OutcomeTrap), got %+v", baRes)
	}

	// 3. Standalone OTP runner expected-trap case MUST fail with OTP_INFRA_CRASH on badarg!
	bundle, err := EmitRunners(divProg, RunnerOptions{
		GoPackage: "div_app",
		OTPModule: "div_app",
		Targets:   []TargetKind{TargetOTP},
		Cases:     []DiffTestCase{{Name: "div_zero", FnName: "div_i64", Args: divArgs, Span: divFn.Span}},
	})
	if err != nil {
		t.Fatalf("EmitRunners(divProg): %v", err)
	}
	runDir := t.TempDir()
	for rel, content := range bundle.Files() {
		if err := os.WriteFile(filepath.Join(runDir, rel), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Replace f_div_i64 body with element(99, {a}) (badarg) while preserving interface/plan digests!
	mutMod := strings.Replace(string(bundle.OTPErlangMod), "fari_int_binop('div',", "element(99, {a}), fari_int_binop('div',", 1)
	if mutMod == string(bundle.OTPErlangMod) {
		t.Fatal("failed to locate OTP div op for badarg crash injection")
	}
	if err := os.WriteFile(filepath.Join(runDir, "div_app.erl"), []byte(mutMod), 0o600); err != nil {
		t.Fatal(err)
	}
	erlcBin, err := findBeamTool("", "erlc")
	if err != nil {
		t.Fatalf("erlc required: %v", err)
	}
	erlBin, err := findBeamTool("", "erl")
	if err != nil {
		t.Fatalf("erl required: %v", err)
	}
	if out, err := exec.Command(erlcBin, "-o", runDir, filepath.Join(runDir, "div_app.erl"), filepath.Join(runDir, "div_app_harness.erl")).CombinedOutput(); err != nil {
		t.Fatalf("erlc failed: %v\n%s", err, out)
	}
	out, runErr := exec.Command(erlBin, erlExecArgs(runDir, "div_app_harness", "run")...).CombinedOutput()
	if runErr == nil || !strings.Contains(string(out), "OTP_INFRA_CRASH") {
		t.Fatalf("expected OTP standalone runner to reject badarg crash with OTP_INFRA_CRASH, got err=%v out=%s", runErr, out)
	}
}

// TestGen2FloatNaNInfExactEncoding proves NaN, +Inf, and -Inf arguments are encoded
// faithfully to Go, Python, and JS (never replaced with 0), and fail closed on OTP.
func TestGen2FloatNaNInfExactEncoding(t *testing.T) {
	sp := testSpan("float_special.fari", 1, 1)
	allowPol := ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}
	fAllow := ir.TFloat64(allowPol)
	progAllow := ir.NewProgram("float_allow")
	progAllow.Profile.AllowFloat64 = true
	progAllow.Profile.Float64 = allowPol
	progAllow.Source = ir.NewSourceFile("float_special.fari", []byte("fari 5\nexport application float_allow\n"))
	progAllow.Functions = []ir.FuncDecl{
		{
			Name:   "echo_f64",
			Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: fAllow, Span: sp}},
			Return: fAllow,
			Body:   ir.EVar("x", fAllow, sp),
			Span:   sp,
		},
	}

	cases := []BatchCallCase{
		{Name: "nan", FnName: "echo_f64", Args: []eval.Value{eval.Float64Val(math.NaN(), allowPol)}, Span: sp},
		{Name: "pos_inf", FnName: "echo_f64", Args: []eval.Value{eval.Float64Val(math.Inf(1), allowPol)}, Span: sp},
		{Name: "neg_inf", FnName: "echo_f64", Args: []eval.Value{eval.Float64Val(math.Inf(-1), allowPol)}, Span: sp},
	}
	resAllow, err := RunDifferentialBatch(progAllow, cases, &RunOptions{
		Targets: []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS},
	})
	if err != nil {
		t.Fatalf("RunDifferentialBatch(allow NaN/Inf): %v", err)
	}
	wantVals := []string{`"NaN"`, `"+Inf"`, `"-Inf"`}
	for i, br := range resAllow {
		if !br.Matched {
			t.Fatalf("Float64 %s diverged across eval/go/py/js: %s\noutcomes=%+v", br.Case.Name, br.Reason, br.Outcomes)
		}
		if !strings.Contains(br.Outcomes[0].ValueJSON, wantVals[i]) {
			t.Fatalf("Float64 %s expected %s (must not coerce to 0), got %s", br.Case.Name, wantVals[i], br.Outcomes[0].ValueJSON)
		}
	}

	// Under NaNReject / InfReject, passing NaN/Inf must NOT silently become 0 (all 4 targets must reject with F5-FLOAT!).
	rejPol := ir.DefaultFloat64Policy()
	fRej := ir.TFloat64(rejPol)
	progRej := ir.NewProgram("float_rej")
	progRej.Profile.AllowFloat64 = true
	progRej.Profile.Float64 = rejPol
	progRej.Source = ir.NewSourceFile("float_rej.fari", []byte("fari 5\nexport application float_rej\n"))
	progRej.Functions = []ir.FuncDecl{
		{
			Name:   "add_zero",
			Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: fRej, Span: sp}},
			Return: fRej,
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("x", fRej, sp), &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 0.0, Type: fRej, Span: sp}, fRej, sp),
			Span:   sp,
		},
	}
	rejRes, err := RunDifferentialCall(progRej, "add_zero",
		[]eval.Value{eval.Float64Val(math.NaN(), rejPol)},
		&RunOptions{Targets: []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS}})
	if err != nil {
		t.Fatalf("RunDifferentialCall(reject NaN): %v", err)
	}
	if !rejRes.Matched || rejRes.Outcomes[0].Status != OutcomeTrap || rejRes.Outcomes[0].TrapCode != "F5-FLOAT" {
		t.Fatalf("expected F5-FLOAT trap parity on NaN under reject policy across eval/go/py/js, got %+v", rejRes)
	}
}

// TestGen2UnsupportedArgKindsFailClosed proves unsupported argument kinds NEVER turn into
// placeholder values (F5Unit{}/None/null/ok) and instead fail explicitly with OutcomeUnsupported.
func TestGen2UnsupportedArgKindsFailClosed(t *testing.T) {
	prog := buildArithmeticProgram()
	fn := prog.LookupFunc("add_i64")
	unsupportedVals := []eval.Value{
		{Kind: eval.ValClosure, Closure: &eval.ClosureVal{Tag: "c1"}},
		{Kind: eval.ValArena, TypeName: "nodes"},
		{Kind: eval.ValRef, TypeName: "nodes", RefIndex: 0},
		{Kind: eval.ValJson, Json: &eval.JsonVal{Kind: ir.JsonNull}},
		{Kind: eval.ValJsonPresence, Presence: ir.JsonMissing},
		{Kind: eval.ValChannel, ChannelID: "ch1"},
		{Kind: eval.ValHostHandle, HandleKind: "db", HandleID: "h1"},
	}

	for _, uv := range unsupportedVals {
		if _, err := encodeGoLiteral(prog, nil, uv); !isUnsupportedEncodingErr(err) {
			t.Fatalf("expected encodeGoLiteral errUnsupportedEncoding for %s, got %v", uv.Kind, err)
		}
		if _, err := encodePyExpr(prog, nil, uv); !isUnsupportedEncodingErr(err) {
			t.Fatalf("expected encodePyExpr errUnsupportedEncoding for %s, got %v", uv.Kind, err)
		}
		if _, err := encodeJSExpr(prog, nil, uv); !isUnsupportedEncodingErr(err) {
			t.Fatalf("expected encodeJSExpr errUnsupportedEncoding for %s, got %v", uv.Kind, err)
		}
		if _, err := encodeErlTerm(prog, nil, uv); !isUnsupportedEncodingErr(err) {
			t.Fatalf("expected encodeErlTerm errUnsupportedEncoding for %s, got %v", uv.Kind, err)
		}
	}

	// Prove direct executors return OutcomeUnsupported (never running with placeholder args).
	badArgs := []eval.Value{{Kind: eval.ValClosure, Closure: &eval.ClosureVal{Tag: "c1"}}, eval.Int64Val(1)}
	if out := ExecuteGoCall(prog, []byte("package arith_app\n"), "arith_app", fn, badArgs, optTimeoutOrDefault(nil)); out.Status != OutcomeUnsupported {
		t.Fatalf("expected Go OutcomeUnsupported on ValClosure arg, got %+v", out)
	}
	if out := ExecutePythonCall(prog, []byte(""), fn, badArgs, "", optTimeoutOrDefault(nil)); out.Status != OutcomeUnsupported {
		t.Fatalf("expected Python OutcomeUnsupported on ValClosure arg, got %+v", out)
	}
	if out := ExecuteJSCall(prog, []byte(""), fn, badArgs, "", optTimeoutOrDefault(nil)); out.Status != OutcomeUnsupported {
		t.Fatalf("expected JS OutcomeUnsupported on ValClosure arg, got %+v", out)
	}
	if out := ExecuteOTPCall(prog, []byte(""), "arith_app", fn, badArgs, "", "", optTimeoutOrDefault(nil)); out.Status != OutcomeUnsupported {
		t.Fatalf("expected OTP OutcomeUnsupported on ValClosure arg, got %+v", out)
	}
}

// TestGen2UnresolvableScenarioCallFails proves a functional scenario whose event or entry call
// cannot resolve its function arguments FAILS explicitly with call_args instead of silently skipping.
func TestGen2UnresolvableScenarioCallFails(t *testing.T) {
	sp := testSpan("bad_args.fari", 1, 1)
	prog := buildArithmeticProgram()
	prog.Functions = append(prog.Functions, ir.FuncDecl{
		Name:   "inc",
		Export: true,
		Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
		Return: ir.TInt64(),
		Body:   ir.EBinary(ir.OpAdd, ir.EVar("n", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
		Span:   sp,
	})

	// Event 0 calls inc(5) (succeeds), Event 1 targets 2-arg add_i64 with only 1 payload arg -> MUST FAIL!
	scPartial := ir.ScenarioSpec{
		Name: "partial_unresolvable_call",
		Events: []ir.ScenarioEventSpec{
			{AtMS: 10, Kind: "inc", Payload: ir.EInt(5, ir.TInt64(), sp), Span: testSpan("bad_args.fari", 5, 3)},
			{AtMS: 20, Kind: "add_i64", Payload: ir.EInt(10, ir.TInt64(), sp), Span: testSpan("bad_args.fari", 6, 3)},
		},
		Span: sp,
	}
	res, err := RunScenario(prog, scPartial, nil, &RunOptions{Targets: []TargetKind{TargetEval}})
	if err != nil {
		t.Fatalf("RunScenario err: %v", err)
	}
	if res.Passed || res.Repro == nil || res.Repro.DivergentField != "call_args" {
		t.Fatalf("expected call_args failure on partially unresolvable scenario call, got %+v", res)
	}

	// Zero-event scenario with EntryFn requiring 2 args and 0 givens -> MUST FAIL with call_args!
	scEntry := ir.ScenarioSpec{
		Name:    "unresolvable_entry",
		EntryFn: "add_i64",
		Span:    sp,
	}
	res2, err := RunScenario(prog, scEntry, nil, &RunOptions{Targets: []TargetKind{TargetEval}})
	if err != nil {
		t.Fatalf("RunScenario(entry) err: %v", err)
	}
	if res2.Passed || res2.Repro == nil || res2.Repro.DivergentField != "call_args" {
		t.Fatalf("expected call_args failure on unresolvable 0-event entry call, got %+v", res2)
	}
}

// TestGen2StringEscapingAll5TargetsAndClockMS proves tricky UTF-8 strings (control chars \a/\v,
// quotes, backslashes, newlines, U+2028/U+2029, non-ASCII UTF-8) round-trip identically across
// ALL 5 targets (eval, go, python, js, otp), and ClockMS is wired through RunOptions.
func TestGen2StringEscapingAll5TargetsAndClockMS(t *testing.T) {
	sp := testSpan("str_esc.fari", 1, 1)
	prog := ir.NewProgram("str_esc")
	prog.Source = ir.NewSourceFile("str_esc.fari", []byte("fari 5\nexport application str_esc\n"))
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "echo_str",
			Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TUtf8(0, 256),
			Body:   ir.EVar("s", ir.TUtf8(0, 256), sp),
			Span:   sp,
		},
	}

	tricky := "quote:\" slash:\\ nl:\n tab:\t bell:\a vtab:\v ls:\u2028 ps:\u2029 café 🚀"
	dr, err := RunDifferentialCall(prog, "echo_str", []eval.Value{eval.StringVal(tricky)}, &RunOptions{
		Targets: AllSupportedTargets(),
		ClockMS: 123456,
	})
	if err != nil {
		t.Fatalf("RunDifferentialCall(echo_str): %v", err)
	}
	if !dr.Matched {
		t.Fatalf("tricky string escaping diverged across 5 targets: %s\noutcomes=%+v", dr.Reason, dr.Outcomes)
	}
	if optClockMS(&RunOptions{ClockMS: 9876}) != 9876 || optClockMS(withClockMS(nil, 4321)) != 4321 {
		t.Fatal("RunOptions.ClockMS helper failed")
	}
}
