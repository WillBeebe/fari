package harness

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func testSpan(file string, line, col int) ir.Span {
	return ir.Span{
		File:  file,
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 8, Line: line, Col: col + 8},
	}
}

func buildArithmeticProgram() *ir.Program {
	sp := testSpan("arith_app.fari", 1, 1)
	p := ir.NewProgram("arith_app")
	p.Source = ir.NewSourceFile("arith_app.fari", []byte("fari 5\nexport application arith_app\n"))
	p.Functions = []ir.FuncDecl{
		{
			Name:   "add_i64",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "a", Type: ir.TInt64(), Span: sp},
				{Name: "b", Type: ir.TInt64(), Span: sp},
			},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), sp),
			Span:   testSpan("arith_app.fari", 4, 1),
		},
		{
			Name:   "custom_even",
			Export: true,
			Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpMul, ir.EInt(2, ir.TInt64(), sp), ir.EVar("seed", ir.TInt64(), sp), ir.TInt64(), sp),
			Span:   testSpan("arith_app.fari", 8, 1),
		},
	}
	return p
}

func buildRichDataProgram() *ir.Program {
	sp := testSpan("rich_data.fari", 1, 1)
	p := ir.NewProgram("rich_data")
	p.Source = ir.NewSourceFile("rich_data.fari", []byte("fari 5\nexport application rich_data\n"))

	evT := ir.TChoice("",
		ir.VariantDecl{Name: "Ping", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Score", Tag: 2, Fields: []ir.FieldDecl{{Name: "delta", Type: ir.TInt32(), Span: sp}}, Span: sp},
	)
	recT := ir.TRecord("",
		ir.FieldDecl{Name: "label", Type: ir.TUtf8(0, 16), Span: sp},
		ir.FieldDecl{Name: "ev", Type: ir.TNamed("NetEvent"), Span: sp},
		ir.FieldDecl{Name: "flags", Type: ir.TSeq(ir.TInt32(), 0, 8), Span: sp},
	)
	p.Types = []ir.TypeDecl{
		{Name: "NetEvent", Export: true, Body: evT, Span: sp},
		{Name: "Packet", Export: true, Body: recT, Span: sp},
	}

	p.Functions = []ir.FuncDecl{
		{
			Name:   "score_packet",
			Export: true,
			Params: []ir.ParamDecl{{Name: "pkt", Type: ir.TNamed("Packet"), Span: sp}},
			Return: ir.TResult(ir.TInt32(), ir.TUtf8(0, 32)),
			Body: &ir.Expr{
				Kind: ir.ExprMatch,
				Target: &ir.Expr{
					Kind:   ir.ExprField,
					Target: ir.EVar("pkt", ir.TNamed("Packet"), sp),
					Field:  "ev",
					Type:   ir.TNamed("NetEvent"),
					Span:   sp,
				},
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Ping", TypeName: "NetEvent", Span: sp},
						Body:    &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EInt(1, ir.TInt32(), sp), Type: ir.TResult(ir.TInt32(), ir.TUtf8(0, 32)), Span: sp},
						Span:    sp,
					},
					{
						Pattern: &ir.Pattern{
							Kind:     ir.PatChoice,
							Name:     "Score",
							TypeName: "NetEvent",
							Fields:   []ir.FieldPattern{{Name: "delta", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "d", Span: sp}, Span: sp}},
							Span:     sp,
						},
						Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("d", ir.TInt32(), sp), Type: ir.TResult(ir.TInt32(), ir.TUtf8(0, 32)), Span: sp},
						Span: sp,
					},
				},
				Type: ir.TResult(ir.TInt32(), ir.TUtf8(0, 32)),
				Span: sp,
			},
			Span: testSpan("rich_data.fari", 10, 1),
		},
		{
			Name:   "make_seed_i32",
			Export: false,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt32(),
			Body:   ir.EInt(7, ir.TInt32(), sp),
			Span:   sp,
		},
	}

	p.Generators = []ir.GeneratorSpec{
		{Name: "g_i32", Kind: ir.GenIntRange, OutputType: ir.TInt32(), MinInt: -20, MaxInt: 20, Span: sp},
		{Name: "g_bool", Kind: ir.GenBool, OutputType: ir.TBool(), Span: sp},
		{Name: "g_utf8", Kind: ir.GenUtf8, OutputType: ir.TUtf8(0, 16), MinLen: 1, MaxLen: 10, Span: sp},
		{Name: "g_bytes", Kind: ir.GenBytes, OutputType: ir.TBytes(0, 16), MinLen: 2, MaxLen: 8, Span: sp},
		{Name: "g_seq", Kind: ir.GenSeq, OutputType: ir.TSeq(ir.TInt32(), 0, 8), MinLen: 0, MaxLen: 5, ElemGen: "g_i32", Span: sp},
		{Name: "g_choice", Kind: ir.GenChoice, OutputType: ir.TNamed("NetEvent"), SubGens: []string{"g_i32"}, Span: sp},
		{Name: "g_rec", Kind: ir.GenRecord, OutputType: ir.TNamed("Packet"), SubGens: []string{"g_utf8", "g_choice", "g_seq"}, Span: sp},
		{Name: "g_oneof", Kind: ir.GenOneOf, OutputType: ir.TInt32(), SubGens: []string{"g_i32"}, Span: sp},
		{Name: "g_custom", Kind: ir.GenCustom, OutputType: ir.TInt32(), CustomFn: "make_seed_i32", Span: sp},
	}
	return p
}

func buildP2TestMachine() *ir.Program {
	sp := testSpan("job_sm.fari", 1, 1)
	prog := ir.NewProgram("job_sm")
	prog.Source = ir.NewSourceFile("job_sm.fari", []byte("fari 5\nexport application job_sm\n"))
	prog.Metadata = map[string]string{"schema_version": "1"}

	stateT := ir.TRecord("",
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(0, 32)},
		ir.FieldDecl{Name: "count", Type: ir.TUInt64()},
		ir.FieldDecl{Name: "last_receipt", Type: ir.TUtf8(0, 64)},
	)
	eventT := ir.TChoice("",
		ir.VariantDecl{Name: "DispatchJob", Tag: 1, Fields: []ir.FieldDecl{{Name: "job", Type: ir.TUtf8(1, 32)}}, Span: sp},
		ir.VariantDecl{Name: "TickBump", Tag: 2, Span: sp},
	)
	prog.Types = []ir.TypeDecl{
		{Name: "JobState", Export: true, Body: stateT, Span: sp},
		{Name: "JobEvent", Export: true, Body: eventT, Span: sp},
	}
	prog.Effects = []ir.EffectDecl{
		{
			Name:               "run_job",
			Kind:               ir.EffExternal,
			RequestType:        ir.TUtf8(1, 32),
			ResultType:         ir.TUtf8(1, 64),
			RequiredCapability: "jobs:dispatch",
			MaxCalls:           8,
			MaxRequestBytes:    128,
			MaxResultBytes:     128,
			DeadlineMS:         5000,
			Retry:              ir.RetryPolicy{MaxAttempts: 2, InitialBackoffMS: 50, MaxBackoffMS: 200, Backoff: ir.BackoffFixed, IdempotentOnly: true},
			Delivery:           ir.DeliveryAtMostOnce,
			Idempotent:         false,
			Span:               sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "init_job",
			Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(1, 32), Span: sp}},
			Return: ir.TNamed("JobState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "JobState",
				Fields: []ir.FieldInit{
					{Name: "status", Value: ir.EVar("s", ir.TUtf8(1, 32), sp)},
					{Name: "count", Value: ir.EUInt(0, ir.TUInt64(), sp)},
					{Name: "last_receipt", Value: ir.EStr("", 64, sp)},
				},
				Type: ir.TNamed("JobState"),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "step_job",
			Export:  true,
			Effects: ir.NewEffectRow("run_job", string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TNamed("JobState"), Span: sp},
				{Name: "ev", Type: ir.TNamed("JobEvent"), Span: sp},
			},
			Return: ir.TTuple(ir.TNamed("JobState"), ir.TUtf8(0, 32)),
			Body: &ir.Expr{
				Kind:   ir.ExprMatch,
				Target: ir.EVar("ev", ir.TNamed("JobEvent"), sp),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{
							Kind:     ir.PatChoice,
							Name:     "DispatchJob",
							TypeName: "JobEvent",
							Fields:   []ir.FieldPattern{{Name: "job", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "j", Span: sp}, Span: sp}},
							Span:     sp,
						},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "r", Type: ir.TUtf8(1, 64),
									Value: &ir.Expr{
										Kind:           ir.ExprPerform,
										Effect:         "run_job",
										Value:          ir.EVar("j", ir.TUtf8(1, 32), sp),
										ContinuationID: "cont_job",
										Type:           ir.TUtf8(1, 64),
										Span:           sp,
									},
									Span: sp,
								},
								{
									Kind: ir.StmtLet, Name: "next_st", Type: ir.TNamed("JobState"),
									Value: &ir.Expr{
										Kind:   ir.ExprRecordUpdate,
										Target: ir.EVar("st", ir.TNamed("JobState"), sp),
										Fields: []ir.FieldInit{
											{Name: "status", Value: ir.EStr("dispatched", 32, sp)},
											{Name: "count", Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("JobState"), sp), Field: "count", Type: ir.TUInt64(), Span: sp}, ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp)},
										},
										Type: ir.TNamed("JobState"),
										Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EVar("next_st", ir.TNamed("JobState"), sp),
									ir.EStr("dispatched", 32, sp),
								},
								Type: ir.TTuple(ir.TNamed("JobState"), ir.TUtf8(0, 32)),
								Span: sp,
							},
							Type: ir.TTuple(ir.TNamed("JobState"), ir.TUtf8(0, 32)),
							Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "TickBump", TypeName: "JobEvent", Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "bumped", Type: ir.TNamed("JobState"),
									Value: &ir.Expr{
										Kind:   ir.ExprRecordUpdate,
										Target: ir.EVar("st", ir.TNamed("JobState"), sp),
										Fields: []ir.FieldInit{
											{Name: "count", Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("JobState"), sp), Field: "count", Type: ir.TUInt64(), Span: sp}, ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp)},
										},
										Type: ir.TNamed("JobState"),
										Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EVar("bumped", ir.TNamed("JobState"), sp),
									ir.EStr("bumped", 32, sp),
								},
								Type: ir.TTuple(ir.TNamed("JobState"), ir.TUtf8(0, 32)),
								Span: sp,
							},
							Type: ir.TTuple(ir.TNamed("JobState"), ir.TUtf8(0, 32)),
							Span: sp,
						},
						Span: sp,
					},
				},
				Type: ir.TTuple(ir.TNamed("JobState"), ir.TUtf8(0, 32)),
				Span: sp,
			},
			Span: sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn:    "init_job",
		StepFn:    "step_job",
		InputType: ir.TUtf8(1, 32),
		StateType: ir.TNamed("JobState"),
		EventType: ir.TNamed("JobEvent"),
		ReplyType: ir.TUtf8(0, 32),
		Budget:    ir.BudgetSpec{MaxSteps: 4096, MaxAllocBytes: 1 << 20, MaxCalls: 16, MaxPendingTickets: 8},
		Checkpoint: ir.CheckpointSchema{
			StateType:           ir.TNamed("JobState"),
			PendingTicketsBound: 8,
			EventType:           ir.TNamed("JobEvent"),
			RequireExactPins:    true,
			AllowedMigrations:   []string{"v1_to_v2"},
			Span:                sp,
		},
		Continuations: []ir.ContinuationDecl{
			{
				ID:            "cont_job",
				Name:          "resume_job",
				PendingEffect: "run_job",
				ResumeParam:   "rcpt",
				ResumeType:    ir.TUtf8(1, 64),
				LiveCaptures:  []ir.FieldDecl{{Name: "st", Type: ir.TNamed("JobState")}},
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: ir.EVar("st", ir.TNamed("JobState"), sp),
					Fields: []ir.FieldInit{
						{Name: "status", Value: ir.EStr("settled", 32, sp)},
						{Name: "last_receipt", Value: ir.EVar("rcpt", ir.TUtf8(1, 64), sp)},
					},
					Type: ir.TNamed("JobState"),
					Span: sp,
				},
				Span: sp,
			},
		},
		Span: sp,
	}
	return prog
}

func TestDSLCompilationSpansAndFrontendCompat(t *testing.T) {
	base := buildArithmeticProgram()
	dsl := `scenario arith_scenario
  entry add_i64
  seed 77
  virtual_clock_init 100ms
  given x 10
  given y 5
  at 150ms add_i64
  inject step 0 delay delay 25ms
  expect sum_ok add_i64(x, y) == 15 "sum must equal 15"
end

generator gen_small
  kind int_range
  output Int64
  min_int 0
  max_int 25
end

property prop_commutes
  forall a: Int64 from gen_small
  forall b: Int64 from gen_small
  max_cases 20
  shrink_max_steps 30
  expect add_i64(a, b) == add_i64(b, a)
end
`
	compiled, err := CompileSpecDSL("spec_demo.fari", dsl, base)
	if err != nil {
		t.Fatalf("CompileSpecDSL failed: %v", err)
	}
	if len(compiled.Scenarios) != 1 || len(compiled.Program.Scenarios) != 1 {
		t.Fatalf("expected 1 compiled scenario, got %d", len(compiled.Scenarios))
	}
	sc := compiled.Scenarios[0]
	if sc.Spec.Events[0].Span.File != "spec_demo.fari" || sc.Spec.Events[0].Span.Start.Line != 7 {
		t.Fatalf("expected event span line 7 in spec_demo.fari, got %+v", sc.Spec.Events[0].Span)
	}
	if sc.Spec.Faults[0].Kind != ir.FaultDelay || sc.Spec.Faults[0].DelayMS != 25 {
		t.Fatalf("unexpected injected fault spec: %+v", sc.Spec.Faults[0])
	}
	if sc.Spec.Assertions[0].Span.Start.Line != 9 {
		t.Fatalf("expected assertion span line 9, got %+v", sc.Spec.Assertions[0].Span)
	}

	sRes, err := RunScenario(compiled.Program, sc.Spec, sc.Givens, nil)
	if err != nil || !sRes.Passed {
		t.Fatalf("RunScenario failed: err=%v res=%+v", err, sRes)
	}
	pRes, err := RunProperty(compiled.Program, compiled.Program.Properties[0], 99, nil)
	if err != nil || !pRes.Passed || pRes.CasesRun != 20 {
		t.Fatalf("RunProperty failed: err=%v res=%+v", err, pRes)
	}

	// Also verify native frontend.Compile integration with generator/property/scenario blocks.
	nativeSrc := `fari 5
export application native_p7_demo

fn inc(n: Int64) -> Int64
  n + 1
end

generator bounded_n
  kind int_range
  output Int64
  min_int 0
  max_int 100
end

property inc_gt
  forall n: Int64 from bounded_n
  invariant inc(n) > n
  max_cases 25
  shrink_max_steps 40
end

scenario inc_once
  entry inc
  seed 12
  event at 10ms tick
  assert inc_ok inc(5) == 6 "five plus one"
end
`
	fProg, _, rep, fErr := CompileFariSource("native_p7_demo.fari", []byte(nativeSrc))
	if fErr != nil || rep == nil || !rep.Admitted {
		t.Fatalf("CompileFariSource failed: err=%v rep=%+v", fErr, rep)
	}
	if pr, err := RunProperty(fProg, fProg.Properties[0], 1234, nil); err != nil || !pr.Passed || pr.CasesRun != 25 {
		t.Fatalf("native RunProperty failed: err=%v res=%+v", err, pr)
	}
	if sr, err := RunScenario(fProg, fProg.Scenarios[0], nil, nil); err != nil || !sr.Passed {
		t.Fatalf("native RunScenario failed: err=%v res=%+v", err, sr)
	}
}

func TestBoundedSeededGeneratorsAndEventOrderEnumeration(t *testing.T) {
	prog := buildRichDataProgram()
	gr := NewGeneratorRegistry(prog)

	for _, gs := range prog.Generators {
		rng1 := NewRNG(2026)
		rng2 := NewRNG(2026)
		v1, err1 := gr.GenerateSpec(gs, gs.OutputType, 3, rng1, 0)
		v2, err2 := gr.GenerateSpec(gs, gs.OutputType, 3, rng2, 0)
		if err1 != nil || err2 != nil {
			t.Fatalf("generator %s error: %v / %v", gs.Name, err1, err2)
		}
		if v1.Digest() != v2.Digest() {
			t.Fatalf("generator %s non-deterministic for identical seed: %s vs %s", gs.Name, v1.String(), v2.String())
		}
		if gs.OutputType != nil {
			if _, verr := eval.ValidateValue(prog, gs.OutputType, v1, gs.Name, gs.Span); verr != nil {
				t.Fatalf("generated value %s failed ValidateValue: %v", gs.Name, verr)
			}
		}
	}

	orders := EnumerateEventOrders([]string{"a", "b", "c"}, 10)
	if len(orders) != 6 {
		t.Fatalf("expected 3! = 6 event permutations, got %d", len(orders))
	}
	capped := EnumerateEventOrders([]int{1, 2, 3, 4}, 5)
	if len(capped) != 5 {
		t.Fatalf("expected capped permutations len=5, got %d", len(capped))
	}
}

func TestDeltaDebuggingShrinkingProducesMinimalPortableRepro(t *testing.T) {
	prog := buildArithmeticProgram()

	// 1. Sequence delta-debugging: 20 scenario events where ONLY step 13 (value == 7) causes failure.
	events := make([]ir.ScenarioEventSpec, 20)
	for i := range events {
		events[i] = ir.ScenarioEventSpec{
			AtMS:    uint64(i * 10),
			Kind:    "tick",
			Payload: ir.EInt(int64(i), ir.TInt64(), testSpan("shrink.fari", 10+i, 3)),
			Span:    testSpan("shrink.fari", 10+i, 3),
		}
	}
	sc := ir.ScenarioSpec{
		Name:   "shrink_20_to_1",
		Seed:   55,
		Events: events,
		Assertions: []ir.ScenarioAssertion{
			{Name: "dummy", Expr: ir.EBool(true, testSpan("shrink.fari", 40, 1)), Span: testSpan("shrink.fari", 40, 1)},
		},
		Span: testSpan("shrink.fari", 1, 1),
	}
	minSC, steps, res, err := ShrinkScenarioSpec(sc, 64, func(cand ir.ScenarioSpec) (*ScenarioResult, error) {
		for idx, ev := range cand.Events {
			if ev.Payload != nil && ev.Payload.IntVal == 13 {
				return &ScenarioResult{
					Scenario: cand.Name,
					Passed:   false,
					Repro: &PortableRepro{
						Schema:             ReproSchemaVersion,
						Kind:               "scenario",
						Module:             prog.Module,
						Name:               cand.Name,
						FirstDivergentStep: idx,
						FirstDivergentSeq:  uint64(idx + 1),
						DivergentField:     "poison_event",
						WantSummary:        "!= 13",
						GotSummary:         "13",
						Span:               ev.Span,
						Reason:             "poison event 13 observed",
					},
				}, nil
			}
		}
		return &ScenarioResult{Scenario: cand.Name, Passed: true}, nil
	})
	if err != nil {
		t.Fatalf("ShrinkScenarioSpec error: %v", err)
	}
	if len(minSC.Events) != 1 || minSC.Events[0].Span.Start.Line != 23 {
		t.Fatalf("expected minimized single poison event at line 23, got len=%d events=%+v", len(minSC.Events), minSC.Events)
	}
	if res == nil || res.Repro == nil || res.Repro.Span.Start.Line != 23 || steps == 0 {
		t.Fatalf("unexpected repro/shrink stats: steps=%d repro=%+v", steps, res)
	}

	// 2. Property falsification & shrinking: `forall x: Int64 from wide` where invariant `x < 50`
	// fails on random values > 50 and shrinks all the way down to exact boundary counterexample x == 50!
	sp := testSpan("prop_shrink.fari", 12, 1)
	prog.Generators = []ir.GeneratorSpec{
		{Name: "wide", Kind: ir.GenIntRange, OutputType: ir.TInt64(), MinInt: 0, MaxInt: 5000, Span: sp},
	}
	prop := ir.PropertySpec{
		Name: "less_than_50",
		Quantifiers: []ir.GeneratorBinding{
			{Name: "x", Type: ir.TInt64(), Generator: "wide", Span: sp},
		},
		Invariant:      ir.EBinary(ir.OpLt, ir.EVar("x", ir.TInt64(), sp), ir.EInt(50, ir.TInt64(), sp), ir.TBool(), testSpan("prop_shrink.fari", 15, 3)),
		MaxCases:       40,
		ShrinkMaxSteps: 80,
		Span:           sp,
	}
	prog.Properties = []ir.PropertySpec{prop}

	pRes, err := RunProperty(prog, prop, 4242, nil)
	if err != nil {
		t.Fatalf("RunProperty error: %v", err)
	}
	if pRes.Passed || pRes.Repro == nil {
		t.Fatalf("expected falsified property with repro, got %+v", pRes)
	}
	if pRes.Repro.Inputs[0].Value.IntVal != 50 {
		t.Fatalf("expected minimized boundary counterexample x=50, got %d (shrinkSteps=%d)",
			pRes.Repro.Inputs[0].Value.IntVal, pRes.Repro.ShrinkSteps)
	}
	if pRes.Repro.Span.Start.Line != 15 {
		t.Fatalf("expected exact invariant source span line 15, got %+v", pRes.Repro.Span)
	}
	rawJSON, mErr := pRes.Repro.MarshalCanonical()
	if mErr != nil || !strings.Contains(string(rawJSON), `"fari.repro/1"`) {
		t.Fatalf("unexpected PortableRepro JSON: %s err=%v", rawJSON, mErr)
	}
}

func TestVirtualClockAll8FaultsAndGoldenTraceMismatch(t *testing.T) {
	prog := buildP2TestMachine()
	capsMap := map[string]bool{"jobs:dispatch": true}

	// Build baseline scenario & golden trace.
	sp := testSpan("sm_scen.fari", 5, 1)
	initIn := eval.StringVal("idle")
	baseSc := ir.ScenarioSpec{
		Name:             "dispatch_and_settle",
		Seed:             1,
		VirtualClockInit: 1000,
		Events: []ir.ScenarioEventSpec{
			{AtMS: 10, Kind: string(eval.EventInput), Payload: &ir.Expr{Kind: ir.ExprChoice, TypeName: "JobEvent", Variant: "DispatchJob", Fields: []ir.FieldInit{{Name: "job", Value: ir.EStr("j-1", 32, sp)}}, Type: ir.TNamed("JobEvent"), Span: sp}, Span: testSpan("sm_scen.fari", 6, 3)},
			{AtMS: 20, Kind: string(eval.EventDispatchConfirmed), Span: testSpan("sm_scen.fari", 7, 3)},
			{AtMS: 40, Kind: string(eval.EventEffectResult), Payload: ir.EStr("ok-1", 64, sp), Span: testSpan("sm_scen.fari", 8, 3)},
		},
		Assertions: []ir.ScenarioAssertion{
			{Name: "settled_ok", Expr: ir.EBool(true, sp), Span: testSpan("sm_scen.fari", 9, 3)},
		},
		Span: sp,
	}

	opts := &RunOptions{
		Capabilities:        capsMap,
		InitialMachineInput: &initIn,
	}
	baseRes, err := RunScenario(prog, baseSc, nil, opts)
	if err != nil || !baseRes.Passed || baseRes.GoldenTrace == nil {
		t.Fatalf("baseline RunScenario failed: err=%v res=%+v", err, baseRes)
	}
	if baseRes.VirtualClock.NowMS() != 1040 {
		t.Fatalf("expected virtual clock at 1040ms, got %d", baseRes.VirtualClock.NowMS())
	}

	// Re-run with matching GoldenTrace passes cleanly.
	optsWithGolden := &RunOptions{
		Capabilities:        capsMap,
		InitialMachineInput: &initIn,
		GoldenTrace:         baseRes.GoldenTrace,
	}
	checkRes, err := RunScenario(prog, baseSc, nil, optsWithGolden)
	if err != nil || !checkRes.Passed {
		t.Fatalf("golden trace match failed: err=%v res=%+v", err, checkRes)
	}

	// Perturb step 2 in golden trace -> CompareGoldenTraces catches exact step 2 & span!
	badGolden := *baseRes.GoldenTrace
	badGolden.Steps = append([]GoldenStep(nil), baseRes.GoldenTrace.Steps...)
	badGolden.Steps[2].StateDigest = "deadbeef"
	optsBadGolden := &RunOptions{
		Capabilities:        capsMap,
		InitialMachineInput: &initIn,
		GoldenTrace:         &badGolden,
	}
	divRes, err := RunScenario(prog, baseSc, nil, optsBadGolden)
	if err != nil || divRes.Passed || divRes.Repro == nil {
		t.Fatalf("expected golden divergence detection, got err=%v res=%+v", err, divRes)
	}
	if divRes.Repro.FirstDivergentStep != 2 || divRes.Repro.Span.Start.Line != 8 {
		t.Fatalf("expected first divergent step=2 at line 8, got step=%d span=%+v", divRes.Repro.FirstDivergentStep, divRes.Repro.Span)
	}

	// Exercise ALL 8 fault kinds deterministically via BuildFaultedSchedule + RunScenario.
	allFaults := []ir.FaultInjectionSpec{
		{AtStep: 0, Kind: ir.FaultDelay, DelayMS: 50, Span: sp},
		{AtStep: 1, Kind: ir.FaultDuplicate, Span: sp},
		{AtStep: 2, Kind: ir.FaultCrashRestart, Span: sp},
		{AtStep: 2, Kind: ir.FaultCorruptPayload, Span: sp},
		{AtStep: 3, Kind: ir.FaultDrop, Span: sp},
		{AtStep: 4, Kind: ir.FaultReorder, Span: sp},
		{AtStep: 5, Kind: ir.FaultTimeout, DelayMS: 1000, TargetTicket: "tkt", Span: sp},
		{AtStep: 6, Kind: ir.FaultExhaustBudget, Span: sp},
	}
	rawEvs := make([]eval.AdmittedEvent, 7)
	rawSpans := make([]ir.Span, 7)
	for i := range rawEvs {
		rawEvs[i] = eval.AdmittedEvent{Seq: uint64(i + 1), Kind: eval.EventTick, TimestampMS: int64(i * 10), TicketID: "tkt"}
		rawSpans[i] = testSpan("faults.fari", 20+i, 1)
	}
	clk := NewVirtualClock(0)
	sched, applied := BuildFaultedSchedule(rawEvs, rawSpans, allFaults, clk)
	if len(applied) != 8 || len(sched) == 0 || clk.NowMS() < 1050 {
		t.Fatalf("expected all 8 faults applied & virtual clock advanced >=1050ms, got applied=%d sched=%d clk=%d", len(applied), len(sched), clk.NowMS())
	}

	// Execute FaultCrashRestart + FaultDelay + FaultDuplicate inside RunScenario on the real P2 StateMachine!
	faultSc := baseSc
	faultSc.Faults = []ir.FaultInjectionSpec{
		{AtStep: 1, Kind: ir.FaultDelay, DelayMS: 200, Span: sp},
		{AtStep: 1, Kind: ir.FaultCrashRestart, Span: sp},
		{AtStep: 2, Kind: ir.FaultCorruptPayload, Span: sp},
	}
	faultRes, err := RunScenario(prog, faultSc, nil, opts)
	if err != nil || !faultRes.Passed {
		t.Fatalf("crash-restart/corrupt-guard scenario failed: err=%v res=%+v", err, faultRes)
	}
	// After crash-restart before step 2, EventEffectResult carries updated epoch & settles cleanly,
	// OR if FaultCrashRestart advances epoch and EventEffectResult had prior ticket, Replay agrees identically!
	if faultRes.VirtualClock.NowMS() < 1240 || len(faultRes.AppliedFaults) != 3 {
		t.Fatalf("expected virtual clock >= 1240ms and 3 applied faults, got clk=%d faults=%d", faultRes.VirtualClock.NowMS(), len(faultRes.AppliedFaults))
	}
}
