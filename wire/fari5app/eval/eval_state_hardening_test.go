package eval_test

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestReplayNeverInvokesActorSystemEffectStub(t *testing.T) {
	sp := testSpan("replay_actor.fari", 1, 1)
	prog := ir.NewProgram("replay_actor")
	prog.Source = ir.NewSourceFile("replay_actor.fari", []byte("fari 5\nexport application replay_actor\n"))
	prog.Effects = []ir.EffectDecl{
		{
			Name:               "ext",
			Kind:               ir.EffExternal,
			RequestType:        ir.TInt64(),
			ResultType:         ir.TInt64(),
			RequiredCapability: "ext.call",
			MaxCalls:           8,
			MaxRequestBytes:    128,
			MaxResultBytes:     128,
			DeadlineMS:         500,
			Delivery:           ir.DeliveryAtLeastOnceIdempotent,
			Idempotent:         true,
			Span:               sp,
		},
	}
	prog.Actors = []ir.ActorDecl{
		{
			Name:           "Worker",
			Export:         true,
			StateType:      ir.TInt64(),
			InitExpr:       ir.EInt(0, ir.TInt64(), sp),
			MessageType:    ir.TInt64(),
			ReplyType:      ir.TInt64(),
			MailboxLimit:   4,
			Backpressure:   ir.BackpressureReject,
			PerSenderOrder: true,
			Effects:        ir.NewEffectRow("ext"),
			Budget:         ir.BudgetSpec{MaxSteps: 512, MaxCalls: 8},
			Handlers: []ir.ActorHandler{
				{
					Name: "do_ext", MessageName: "do_ext", ParamName: "x", ParamType: ir.TInt64(),
					Effects: ir.NewEffectRow("ext"),
					Body: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{
							ir.EVar("state", ir.TInt64(), sp),
							&ir.Expr{Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("x", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
						},
						Span: sp,
					},
					Span: sp,
				},
			},
			Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "ask_actor_sync",
			Export:  true,
			Effects: ir.NewEffectRow(string(ir.EffSpawn), string(ir.EffSend), string(ir.EffAwait), "ext"),
			Params:  []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
			Return:  ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "ref",
						Value: &ir.Expr{Kind: ir.ExprSpawn, Actor: "Worker", Type: ir.TActorRef("Worker", ir.TInt64(), ir.TInt64()), Span: sp},
						Span:  sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprAsk, Target: ir.EVar("ref", ir.TActorRef("Worker", ir.TInt64(), ir.TInt64()), sp),
					Name: "do_ext", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
				},
				Span: sp,
			},
			Span: sp,
		},
	}

	var stubCalls atomic.Int64
	stub := func(req eval.EffectRequest) (eval.Value, error) {
		stubCalls.Add(1)
		return eval.Int64Val(req.Request.IntVal + 100), nil
	}
	capsMap := map[string]bool{"ext.call": true}

	// Verify live EvalFunc works and invokes stub once.
	liveRes, err := eval.EvalFunc(prog, "ask_actor_sync", []eval.Value{eval.Int64Val(7)}, &eval.EvalOptions{
		Capabilities: capsMap,
		EffectStub:   stub,
	})
	if err != nil || liveRes.Value.IntVal != 107 || stubCalls.Load() != 1 {
		t.Fatalf("live EvalFunc got (%+v, err=%v, calls=%d), want 107/1", liveRes, err, stubCalls.Load())
	}

	// Verify EvalFunc with ReplayMode=true and non-nil EffectStub NEVER invokes stub.
	_, err = eval.EvalFunc(prog, "ask_actor_sync", []eval.Value{eval.Int64Val(7)}, &eval.EvalOptions{
		Capabilities: capsMap,
		EffectStub:   stub,
		ReplayMode:   true,
	})
	if err == nil {
		t.Fatal("expected ReplayMode=true EvalFunc without recorded outcome to refuse stub invocation")
	}
	if stubCalls.Load() != 1 {
		t.Fatalf("ReplayMode=true invoked external EffectStub! calls went from 1 to %d", stubCalls.Load())
	}

	// Verify ActorSystem directly configured with ReplayMode=true + EffectStub never invokes stub on Ask.
	as, err := eval.NewActorSystem(prog, &eval.ActorSystemOptions{
		Capabilities: capsMap,
		EffectStub:   stub,
		ReplayMode:   true,
	})
	if err != nil {
		t.Fatalf("NewActorSystem: %v", err)
	}
	ref, err := as.Spawn("Worker", nil, nil)
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if _, err := as.Ask("caller", ref, "do_ext", eval.Int64Val(9), 1000); err == nil {
		t.Fatal("expected ActorSystem ReplayMode=true to refuse live EffectStub")
	}
	if stubCalls.Load() != 1 {
		t.Fatalf("ActorSystem ReplayMode=true invoked external EffectStub! calls=%d", stubCalls.Load())
	}
}

func TestCumulativeMaxCallsCancelReservationReleaseAndResultValidation(t *testing.T) {
	sp := testSpan("max_calls_cancel.fari", 1, 1)
	prog := ir.NewProgram("max_calls_cancel")
	prog.Source = ir.NewSourceFile("max_calls_cancel.fari", []byte("fari 5\nexport application max_calls_cancel\n"))
	prog.Effects = []ir.EffectDecl{
		{
			Name: "job_eff", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "job.run", MaxCalls: 10, MaxRequestBytes: 128, MaxResultBytes: 16,
			DeadlineMS: 500, Delivery: ir.DeliveryAtMostOnce, Span: sp,
		},
	}
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "EmitAndCancel", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitOnly", Tag: 2, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitThenFail", Tag: 3, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
	)
	resT := ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64()), ir.TUtf8(0, 64))
	prog.Types = []ir.TypeDecl{{Name: "Ev", Export: true, Body: evT, Span: sp}}
	prog.Functions = []ir.FuncDecl{
		{
			Name: "init_sm", Export: true, Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "step_sm", Export: true, Effects: ir.NewEffectRow("job_eff", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "ev", Type: ir.TNamed("Ev"), Span: sp}},
			Return: resT,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("Ev"), sp),
				Type: resT,
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitAndCancel", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("job_eff", ir.TInt64()),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "job_eff", Value: ir.EVar("n", ir.TInt64(), sp),
										Type: ir.TTicket("job_eff", ir.TInt64()), Span: sp,
									},
									Span: sp,
								},
								{
									Kind: ir.StmtExpr,
									Expr: &ir.Expr{
										Kind: ir.ExprCancel, Target: ir.EVar("tk", ir.TTicket("job_eff", ir.TInt64()), sp),
										Reason: "abort_inline", Type: ir.TUnit(), Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind:  ir.ExprResultOk,
								Value: &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{ir.EVar("st", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp)}, Type: ir.TTuple(ir.TInt64(), ir.TInt64()), Span: sp},
								Type:  resT, Span: sp,
							},
							Type: resT, Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitOnly", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtExpr,
									Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "job_eff", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprResultOk,
								Value: &ir.Expr{
									Kind: ir.ExprTuple,
									Args: []*ir.Expr{
										ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
										ir.EVar("n", ir.TInt64(), sp),
									},
									Type: ir.TTuple(ir.TInt64(), ir.TInt64()), Span: sp,
								},
								Type: resT, Span: sp,
							},
							Type: resT, Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitThenFail", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtExpr,
									Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "job_eff", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
									Span: sp,
								},
							},
							Body: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("app_abort", 64, sp), Type: resT, Span: sp},
							Type: resT, Span: sp,
						},
						Span: sp,
					},
				},
				Span: sp,
			},
			Span: sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_sm", StepFn: "step_sm",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TNamed("Ev"), ReplyType: ir.TInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 512, MaxCalls: 2, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, RequireExactPins: true, Span: sp},
		Span:       sp,
	}

	m, err := eval.Init(prog, eval.Int64Val(10), &eval.MachineOptions{Capabilities: map[string]bool{"job.run": true}})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Step 1: ExprCancel on pending_intent ticket removes emitted request, releases unspent reservation,
	// recovers cumulative call slot, and leaves 0 active pending tickets!
	tr1, err := m.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 100, Payload: eval.ChoiceVal("Ev", "EmitAndCancel", 1, eval.NamedValue{Name: "n", Value: eval.Int64Val(5)})}, nil)
	if err != nil || !tr1.Accepted {
		t.Fatalf("Step 1 EmitAndCancel failed: %+v rej=%+v err=%v", tr1, tr1.Rejection, err)
	}
	if len(tr1.Requests) != 0 {
		t.Fatalf("expected 0 Transition.Requests after inline cancel(tk), got %+v", tr1.Requests)
	}
	if m.ActivePendingCount() != 0 {
		t.Fatalf("expected 0 active pending tickets after inline cancel(tk), got %d (%+v)", m.ActivePendingCount(), m.PendingTickets())
	}
	var cancelledID string
	for _, pt := range m.PendingTickets() {
		if pt.Status == eval.TicketCancelled {
			cancelledID = pt.TicketID
		}
	}
	if cancelledID == "" {
		t.Fatalf("expected cancelled ticket record after inline cancel(tk), got %+v", m.PendingTickets())
	}
	trLate, err := m.Step(eval.AdmittedEvent{
		Seq: 2, Kind: eval.EventEffectResult, TicketID: cancelledID, Epoch: m.Epoch(), TimestampMS: 150,
		Payload: eval.Int64Val(42),
	}, nil)
	if err != nil {
		t.Fatalf("late settlement step error: %v", err)
	}
	if trLate.Accepted || trLate.Rejection == nil || trLate.Rejection.Code != eval.ErrCancelledTicket {
		t.Fatalf("expected late settlement on cancelled ticket %s to reject with ErrCancelledTicket, got %+v", cancelledID, trLate)
	}
	cp1, _ := m.Checkpoint()
	if cp1.Counters["reservations_released"] != 1 || cp1.Counters["reservations_held"] != 0 || cp1.Counters["effect_calls"] != 0 {
		t.Fatalf("expected released reservation and 0 held/effect_calls after ExprCancel, got counters=%+v", cp1.Counters)
	}

	// Step 2: EmitThenFail emits effect BEFORE returning Result::Err -> rollback MUST prevent ticket & call leak!
	trFail, err := m.Step(eval.AdmittedEvent{Seq: 3, Kind: eval.EventInput, TimestampMS: 200, Payload: eval.ChoiceVal("Ev", "EmitThenFail", 3, eval.NamedValue{Name: "n", Value: eval.Int64Val(9)})}, nil)
	if err != nil {
		t.Fatalf("Step 2 error: %v", err)
	}
	if trFail.Reply.Kind != eval.ReplyFailed || len(trFail.Requests) != 0 {
		t.Fatalf("expected ReplyFailed with 0 emitted requests after rollback, got %+v", trFail)
	}
	cpFail, _ := m.Checkpoint()
	if m.State().IntVal != 10 || cpFail.Counters["effect_calls"] != 0 || len(m.PendingTickets()) != 1 {
		t.Fatalf("failed step leaked state/tickets/calls: state=%v calls=%d tkts=%+v", m.State(), cpFail.Counters["effect_calls"], m.PendingTickets())
	}

	// Step 3 & Step 4: Two EmitOnly calls consume cumulative MaxCalls=2 across distinct steps;
	// Step 5 MUST reject both on the live machine and after Checkpoint/Restore!
	for seq := uint64(4); seq <= 5; seq++ {
		tr, err := m.Step(eval.AdmittedEvent{Seq: seq, Kind: eval.EventInput, TimestampMS: int64(seq * 100), Payload: eval.ChoiceVal("Ev", "EmitOnly", 2, eval.NamedValue{Name: "n", Value: eval.Int64Val(1)})}, nil)
		if err != nil || !tr.Accepted {
			t.Fatalf("Step %d failed: %+v rej=%+v err=%v", seq, tr, tr.Rejection, err)
		}
	}
	cpTwo, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint after 2 calls failed: %v", err)
	}
	restoredTwo, err := eval.Restore(prog, cpTwo, &eval.MachineOptions{Capabilities: map[string]bool{"job.run": true}})
	if err != nil {
		t.Fatalf("Restore after 2 calls failed: %v", err)
	}
	tr5, err := m.Step(eval.AdmittedEvent{Seq: 6, Kind: eval.EventInput, TimestampMS: 600, Payload: eval.ChoiceVal("Ev", "EmitOnly", 2, eval.NamedValue{Name: "n", Value: eval.Int64Val(1)})}, nil)
	if err != nil {
		t.Fatalf("Step 5 error: %v", err)
	}
	if tr5.Accepted || tr5.Rejection == nil || tr5.Rejection.Code != eval.ErrEffectLimitExceeded {
		t.Fatalf("expected Step 5 cumulative MaxCalls=2 rejection ErrEffectLimitExceeded, got %+v", tr5)
	}
	tr5Restored, err := restoredTwo.Step(eval.AdmittedEvent{Seq: 6, Kind: eval.EventInput, TimestampMS: 600, Payload: eval.ChoiceVal("Ev", "EmitOnly", 2, eval.NamedValue{Name: "n", Value: eval.Int64Val(1)})}, nil)
	if err != nil {
		t.Fatalf("restored Step 5 error: %v", err)
	}
	if tr5Restored.Accepted || tr5Restored.Rejection == nil || tr5Restored.Rejection.Code != eval.ErrEffectLimitExceeded {
		t.Fatalf("expected restored machine to reject 3rd call with ErrEffectLimitExceeded, got %+v", tr5Restored)
	}
	if m.State().IntVal != 12 || restoredTwo.State().IntVal != 12 {
		t.Fatalf("expected state preserved at 12 after rejection, got live=%d restored=%d", m.State().IntVal, restoredTwo.State().IntVal)
	}
}

func TestThreeParamStepStrictPinsDigestAndCompensationAuth(t *testing.T) {
	sp := testSpan("step3_pins_comp.fari", 1, 1)
	budgetT := ir.TRecord("StepBudget",
		ir.FieldDecl{Name: "remaining_steps", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "remaining_calls", Type: ir.TUInt64(), Span: sp},
	)
	prog := ir.NewProgram("step3_pins_comp")
	prog.Source = ir.NewSourceFile("step3_pins_comp.fari", []byte("fari 5\nexport application step3_pins_comp\n"))
	prog.Types = []ir.TypeDecl{
		{Name: "StepBudget", Export: true, Body: budgetT, Span: sp},
	}
	prog.Effects = []ir.EffectDecl{
		{
			Name: "undo", Kind: ir.EffCompensate, RequestType: ir.TInt64(), ResultType: ir.TUnit(),
			RequiredCapability: "undo.run", MaxCalls: 8, MaxRequestBytes: 64, MaxResultBytes: 64, DeadlineMS: 500,
			Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{Name: "init_sm", Export: true, Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}}, Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp},
		{
			Name: "step_sm", Export: true, Effects: ir.NewEffectRow("undo", string(ir.EffCompensate)),
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TInt64(), Span: sp},
				{Name: "delta", Type: ir.TInt64(), Span: sp},
				{Name: "b", Type: ir.TNamed("StepBudget"), Span: sp},
			},
			Return: ir.TTuple(ir.TInt64(), ir.TUInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtDeferCompensate, Compensator: "undo", Value: ir.EVar("delta", ir.TInt64(), sp), Span: sp},
					{
						Kind: ir.StmtIf,
						Cond: ir.EBinary(ir.OpLt, ir.EVar("delta", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
						Then: []*ir.Stmt{
							{
								Kind: ir.StmtLet, Name: "z", Type: ir.TInt64(),
								Value: ir.EBinary(ir.OpSub, ir.EVar("delta", ir.TInt64(), sp), ir.EVar("delta", ir.TInt64(), sp), ir.TInt64(), sp),
								Span:  sp,
							},
							{
								Kind: ir.StmtExpr,
								Expr: ir.EBinary(ir.OpDiv, ir.EInt(1, ir.TInt64(), sp), ir.EVar("z", ir.TInt64(), sp), ir.TInt64(), sp),
								Span: sp,
							},
						},
						Span: sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("delta", ir.TInt64(), sp), ir.TInt64(), sp),
						&ir.Expr{Kind: ir.ExprField, Target: ir.EVar("b", ir.TNamed("StepBudget"), sp), Field: "remaining_steps", Type: ir.TUInt64(), Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "restore_bytes", Export: true, Effects: ir.NewEffectRow(string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TBytes(0, 4096), Span: sp}},
			Return: ir.TResult(ir.TInt64(), ir.TUtf8(0, 128)),
			Body:   &ir.Expr{Kind: ir.ExprRestore, Value: ir.EVar("raw", ir.TBytes(0, 4096), sp), Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 128)), Span: sp},
			Span:   sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_sm", StepFn: "step_sm",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TUInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 64, MaxCalls: 3, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), RequireExactPins: true, Span: sp},
		Span:       sp,
	}

	// 1. CheckVersionPins must reject stripped SourceDigest.
	pins := eval.ComputeVersionPins(prog)
	strippedPins := pins
	strippedPins.SourceDigest = ""
	if diffs := eval.CheckVersionPins(strippedPins, pins); len(diffs) == 0 {
		t.Fatal("CheckVersionPins accepted stripped SourceDigest")
	}

	// 2. ExprRestore must reject JSON missing Schema or CheckpointDigest.
	noDigRaw, _ := json.Marshal(eval.Checkpoint{
		Schema:      eval.CheckpointSchemaVersion,
		Module:      prog.Module,
		State:       eval.Int64Val(42),
		VersionPins: pins,
	})
	resNoDig, err := eval.EvalFunc(prog, "restore_bytes", []eval.Value{eval.BytesVal(noDigRaw)}, nil)
	if err != nil {
		t.Fatalf("restore_bytes unexpected error: %v", err)
	}
	if resNoDig.Value.IsOk || !strings.Contains(resNoDig.Value.Inner.StrVal, "CheckpointDigest") {
		t.Fatalf("expected ExprRestore to reject missing CheckpointDigest, got %+v", resNoDig.Value)
	}

	// 3. 3-param StepFn receives StepBudget record cleanly.
	m, err := eval.Init(prog, eval.Int64Val(5), &eval.MachineOptions{
		Capabilities: map[string]bool{"undo.run": true},
		Authority: func(effectName, requiredCapability string, req eval.EffectRequest) (bool, string) {
			if effectName == "undo" {
				return false, "revoked_by_policy"
			}
			return true, ""
		},
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	tr1, err := m.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 10, Payload: eval.Int64Val(4)}, &eval.Limits{MaxSteps: 40})
	if err != nil || !tr1.Accepted || tr1.NextState.IntVal != 9 || tr1.Reply.Value.UintVal != 40 {
		t.Fatalf("3-param StepFn failed: tr=%+v err=%v", tr1, err)
	}

	// 4. Trapped step runs defer compensate, which must respect Machine AuthorityChecker!
	tr2, err := m.Step(eval.AdmittedEvent{Seq: 2, Kind: eval.EventInput, TimestampMS: 20, Payload: eval.Int64Val(-1)}, nil)
	if err != nil || tr2.Accepted || m.State().IntVal != 9 {
		t.Fatalf("expected trapped step rollback to state 9, got tr=%+v err=%v state=%v", tr2, err, m.State())
	}

	// 5. Monotonic sequence high-water mark: Seq 5 -> Seq 0 -> Seq 5 MUST reject the duplicate Seq 5
	// both in-memory and across Checkpoint/Restore!
	trSeq5, err := m.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventInput, TimestampMS: 30, Payload: eval.Int64Val(1)}, nil)
	if err != nil || !trSeq5.Accepted || m.State().IntVal != 10 {
		t.Fatalf("Seq 5 step failed: tr=%+v err=%v state=%v", trSeq5, err, m.State())
	}
	trSeq0, err := m.Step(eval.AdmittedEvent{Seq: 0, Kind: eval.EventInput, TimestampMS: 40, Payload: eval.Int64Val(2)}, nil)
	if err != nil || !trSeq0.Accepted || m.State().IntVal != 12 {
		t.Fatalf("Seq 0 step failed: tr=%+v err=%v state=%v", trSeq0, err, m.State())
	}
	trDup5, err := m.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventInput, TimestampMS: 50, Payload: eval.Int64Val(100)}, nil)
	if err != nil || trDup5.Accepted || trDup5.Rejection == nil || trDup5.Rejection.Reason != eval.RejectInvalidEvent || m.State().IntVal != 12 {
		t.Fatalf("expected Seq 5 after Seq 0 to be rejected without applying twice, got tr=%+v state=%v", trDup5, m.State())
	}
	cpSeq, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint after 5,0 failed: %v", err)
	}
	restoredSeq, err := eval.Restore(prog, cpSeq, &eval.MachineOptions{Capabilities: map[string]bool{"undo.run": true}})
	if err != nil {
		t.Fatalf("Restore after 5,0 failed: %v", err)
	}
	trDup5AfterRestore, err := restoredSeq.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventInput, TimestampMS: 60, Payload: eval.Int64Val(100)}, nil)
	if err != nil || trDup5AfterRestore.Accepted || restoredSeq.State().IntVal != 12 {
		t.Fatalf("expected Seq 5 after Checkpoint/Restore of (5,0) to remain rejected, got tr=%+v state=%v", trDup5AfterRestore, restoredSeq.State())
	}

	// 6. Output-bytes rejection (chargeOutput) after emitting an effect rolls back with 0 Requests!
	trOutFail, err := m.Step(eval.AdmittedEvent{Seq: 6, Kind: eval.EventInput, TimestampMS: 70, Payload: eval.Int64Val(3)}, &eval.Limits{MaxOutputBytes: 1})
	if err != nil || trOutFail.Accepted || trOutFail.Rejection == nil || trOutFail.Rejection.Code != eval.ErrOutputBytesExceeded || len(trOutFail.Requests) != 0 || m.State().IntVal != 12 {
		t.Fatalf("expected MaxOutputBytes=1 rejection with 0 Requests and rolled-back state=12, got tr=%+v err=%v state=%v", trOutFail, err, m.State())
	}
}
