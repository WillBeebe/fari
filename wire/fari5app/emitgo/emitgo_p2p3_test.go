package emitgo_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitGoP2StateMachineCheckpointRestoreAndReplay(t *testing.T) {
	sp := testSpan("p2sm.fari", 8, 1)
	p := ir.NewProgram("p2machine")

	stateT := ir.TRecord("",
		ir.FieldDecl{Name: "total", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "step", Type: ir.TUInt64(), Span: sp},
	)
	p.Types = []ir.TypeDecl{
		{Name: "MachineState", Export: true, Body: stateT, Span: sp},
	}
	p.Effects = []ir.EffectDecl{
		{
			Name: "charge_api", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "billing.charge", MaxCalls: 16, MaxRequestBytes: 256, MaxResultBytes: 256,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	p.Functions = []ir.FuncDecl{
		{
			Name:   "sm_init",
			Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TNamed("MachineState"),
			Body: &ir.Expr{
				Kind: ir.ExprRecord, TypeName: "MachineState", Type: ir.TNamed("MachineState"),
				Fields: []ir.FieldInit{
					{Name: "total", Value: ir.EVar("seed", ir.TInt64(), sp), Span: sp},
					{Name: "step", Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp},
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "sm_step",
			Effects: ir.NewEffectRow("charge_api", string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TNamed("MachineState"), Span: sp},
				{Name: "delta", Type: ir.TInt64(), Span: sp},
			},
			Return: ir.TTuple(ir.TNamed("MachineState"), ir.TInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "res", Type: ir.TInt64(), Value: &ir.Expr{
						Kind: ir.ExprPerform, Effect: "charge_api", Value: ir.EVar("delta", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "nextTotal", Type: ir.TInt64(), Value: ir.EBinary(
						ir.OpAdd,
						&ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("MachineState"), sp), Field: "total", Span: sp},
						ir.EVar("res", ir.TInt64(), sp), ir.TInt64(), sp,
					), Span: sp},
					{Kind: ir.StmtLet, Name: "nextStep", Type: ir.TUInt64(), Value: ir.EBinary(
						ir.OpAdd,
						&ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("MachineState"), sp), Field: "step", Span: sp},
						ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp,
					), Span: sp},
					{Kind: ir.StmtLet, Name: "nextSt", Type: ir.TNamed("MachineState"), Value: &ir.Expr{
						Kind: ir.ExprRecord, TypeName: "MachineState", Type: ir.TNamed("MachineState"),
						Fields: []ir.FieldInit{
							{Name: "total", Value: ir.EVar("nextTotal", ir.TInt64(), sp), Span: sp},
							{Name: "step", Value: ir.EVar("nextStep", ir.TUInt64(), sp), Span: sp},
						},
						Span: sp,
					}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{
					ir.EVar("nextSt", ir.TNamed("MachineState"), sp),
					ir.EVar("nextTotal", ir.TInt64(), sp),
				}, Span: sp},
				Span: sp,
			},
			Span: sp,
		},
	}

	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TNamed("MachineState"),
		EventType: ir.TInt64(), ReplyType: ir.TInt64(),
		Budget: ir.BudgetSpec{MaxSteps: 8, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{
			StateType: ir.TNamed("MachineState"), PendingTicketsBound: 4, RequireExactPins: true, Span: sp,
		},
		Continuations: []ir.ContinuationDecl{
			{
				ID: "resume_double", Name: "resume_double", PendingEffect: "charge_api",
				ResumeParam: "ack", ResumeType: ir.TInt64(),
				LiveCaptures: []ir.FieldDecl{{Name: "factor", Type: ir.TInt64(), Span: sp}},
				Body:         ir.EBinary(ir.OpMul, ir.EVar("ack", ir.TInt64(), sp), ir.EVar("factor", ir.TInt64(), sp), ir.TInt64(), sp),
				Span:         sp,
			},
		},
		Span: sp,
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "p2sm", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit P2 failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package p2sm

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
)

func TestP2LifecycleAndZeroSideEffectReplay(t *testing.T) {
	var hostCalls atomic.Int64
	handlers := &F5EffectHandlers{
		OnChargeApi: func(ctx context.Context, req int64) (int64, error) {
			hostCalls.Add(1)
			return req * 2, nil
		},
	}

	// Reject oversized budget limit > spec MaxSteps
	if _, err := InitStateMachine(10, F5Limits{MaxSteps: 99}, handlers); err == nil {
		t.Fatal("expected InitStateMachine to reject MaxSteps > spec")
	}

	m, err := InitStateMachine(10, F5Limits{MaxSteps: 5}, handlers)
	if err != nil {
		t.Fatalf("InitStateMachine: %v", err)
	}
	defer m.Close()

	// Bare live Step on inline value-consuming synchronous effect MUST fail closed with 0 host calls!
	if _, err := m.Step(3, nil); err == nil {
		t.Fatal("expected live Step with inline value-consuming sync effect to fail closed before commit")
	}
	if hostCalls.Load() != 0 || m.State.Total != 10 || m.State.Step != 0 {
		t.Fatalf("failed live inline sync Step leaked calls or state: calls=%d state=%+v", hostCalls.Load(), m.State)
	}

	// Obtain external observation separately from Step, then pass it via StepWithObservations.
	obsVal, obsErr := handlers.OnChargeApi(context.Background(), 3)
	if obsErr != nil {
		t.Fatalf("external host observation: %v", obsErr)
	}
	obsJSON, _ := json.Marshal(obsVal)
	callsAfterObs := hostCalls.Load()
	out1, err := m.StepWithObservations(3, nil, []F5RecordedEvent{
		{Kind: "effect_result", Effect: "charge_api", Response: obsJSON},
	})
	if err != nil || !out1.Accepted || out1.ReplyKind != "terminal" || out1.State.Total != 16 || out1.State.Step != 1 || out1.Reply != 16 || out1.RemainingSteps != 3 {
		t.Fatalf("StepWithObservations 1 got %+v err=%v", out1, err)
	}
	if hostCalls.Load() != callsAfterObs {
		t.Fatalf("StepWithObservations invoked live host unexpectedly: %d -> %d", callsAfterObs, hostCalls.Load())
	}

	// Checkpoint at state=16
	ckBytes, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}

	// Tampered digest rejected
	var ckMap map[string]any
	_ = json.Unmarshal(ckBytes, &ckMap)
	ckMap["step_count"] = 99
	tampered, _ := json.Marshal(ckMap)
	if _, err := RestoreStateMachine(tampered, nil, handlers); err == nil {
		t.Fatal("expected RestoreStateMachine to reject tampered digest")
	}

	// Mismatched VersionPins rejected
	badPins := F5VersionPins{SourceDigest: "sha256:wrong"}
	if _, err := RestoreStateMachine(ckBytes, &badPins, handlers); err == nil {
		t.Fatal("expected RestoreStateMachine to reject pin mismatch")
	}

	// Valid restore + continuation resume
	restored, err := RestoreStateMachine(ckBytes, nil, handlers)
	if err != nil {
		t.Fatalf("RestoreStateMachine: %v", err)
	}
	restored.Continuations = append(restored.Continuations, F5ContinuationFrame{
		ID:            "resume_double",
		PendingEffect: "charge_api",
		Captures:      json.RawMessage(` + "`{\"factor\":4}`" + `),
	})
	resumed, err := restored.Resume("resume_double", json.RawMessage("9"))
	if err != nil || resumed.(int64) != 36 {
		t.Fatalf("Resume got (%v, %v), want 36", resumed, err)
	}

	// Replay from checkpoint with recorded event + recorded effect outcome (ZERO live host calls!)
	beforeCalls := hostCalls.Load()
	recorded := []F5RecordedEvent{
		{Kind: "event", EventJSON: json.RawMessage("5")},
		{Kind: "effect_result", Effect: "charge_api", Response: json.RawMessage("10")},
	}
	rep, err := ReplayStateMachine(ckBytes, nil, recorded)
	if err != nil {
		t.Fatalf("ReplayStateMachine: %v", err)
	}
	if rep.FinalState.Total != 26 || rep.FinalState.Step != 2 || rep.StepsExecuted != 1 || rep.ExternalHostInvocations != 0 {
		t.Fatalf("unexpected replay result: %+v", rep)
	}
	if hostCalls.Load() != beforeCalls {
		t.Fatalf("Replay invoked external host! calls went from %d to %d", beforeCalls, hostCalls.Load())
	}

	// Exhaust remaining budget (3 -> 0) and confirm StepWithObservations fails closed
	for i := 0; i < 3; i++ {
		if _, err := restored.StepWithObservations(1, nil, []F5RecordedEvent{
			{Kind: "effect_result", Effect: "charge_api", Response: json.RawMessage("2")},
		}); err != nil {
			t.Fatalf("step %d failed: %v", i, err)
		}
	}
	if _, err := restored.StepWithObservations(1, nil, []F5RecordedEvent{
		{Kind: "effect_result", Effect: "charge_api", Response: json.RawMessage("2")},
	}); err == nil {
		t.Fatal("expected budget exhaustion error")
	}
	restored.Close()
}
`
	runGeneratedModuleOffline(t, "p2sm", out.Code, driver)
}

func TestEmitGoP3ActorsSupervisorQuorumAndCompensation(t *testing.T) {
	sp := testSpan("p3app.fari", 15, 2)
	p := ir.NewProgram("p3app")

	p.Effects = []ir.EffectDecl{
		{
			Name: "vote_effect", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "vote.call", MaxCalls: 32, MaxRequestBytes: 256, MaxResultBytes: 256,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
		{
			Name: "log_comp", Kind: ir.EffCompensate, RequestType: ir.TUtf8(0, 64), ResultType: ir.TUnit(),
			RequiredCapability: "audit.comp", MaxCalls: 32, MaxRequestBytes: 256, MaxResultBytes: 256,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}

	p.Actors = []ir.ActorDecl{
		{
			Name: "Worker", Export: true, StateType: ir.TInt64(), InitExpr: ir.EInt(0, ir.TInt64(), sp),
			MessageType: ir.TUtf8(0, 64), ReplyType: ir.TInt64(),
			MailboxLimit: 2, Backpressure: ir.BackpressureReject,
			PerSenderOrder: true, RestartEpochPin: true,
			Effects: ir.NewEffectRow(string(ir.EffFail)),
			Budget:  ir.BudgetSpec{MaxSteps: 64, Span: sp},
			Handlers: []ir.ActorHandler{
				{
					Name: "handle", ParamName: "msg", ParamType: ir.TUtf8(0, 64),
					Body: &ir.Expr{
						Kind: ir.ExprMatch, Target: ir.EVar("msg", ir.TUtf8(0, 64), sp),
						Arms: []ir.MatchArm{
							{
								Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EStr("crash", 64, sp), Span: sp},
								Body: &ir.Expr{
									Kind: ir.ExprBlock,
									Stmts: []*ir.Stmt{
										{Kind: ir.StmtLet, Name: "z", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), sp), Span: sp},
									},
									Body: &ir.Expr{
										Kind: ir.ExprTuple, Args: []*ir.Expr{
											ir.EBinary(ir.OpDiv, ir.EInt(1, ir.TInt64(), sp), ir.EVar("z", ir.TInt64(), sp), ir.TInt64(), sp),
											ir.EInt(0, ir.TInt64(), sp),
										},
										Span: sp,
									},
									Span: sp,
								},
								Span: sp,
							},
							{
								Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "other", Span: sp},
								Body: &ir.Expr{
									Kind: ir.ExprTuple, Args: []*ir.Expr{
										ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
										ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
									},
									Span: sp,
								},
								Span: sp,
							},
						},
						Span: sp,
					},
					Span: sp,
				},
			},
			Span: sp,
		},
		{
			Name: "Dropper", Export: true, StateType: ir.TInt64(), InitExpr: ir.EInt(0, ir.TInt64(), sp),
			MessageType: ir.TInt64(), ReplyType: ir.TInt64(),
			MailboxLimit: 1, Backpressure: ir.BackpressureDropNewest,
			Budget: ir.BudgetSpec{MaxSteps: 64, Span: sp},
			Handlers: []ir.ActorHandler{{
				Name: "inc", ParamName: "x", ParamType: ir.TInt64(),
				Body: ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("x", ir.TInt64(), sp), ir.TInt64(), sp),
				Span: sp,
			}},
			Span: sp,
		},
	}

	p.Supervisors = []ir.SupervisorSpec{
		{
			Name: "Pool", Export: true, Strategy: ir.SuperviseOneForOne,
			MaxRestarts: 2, WindowMS: 2000, EpochIncrementOnRestart: true, OnExhausted: "fail",
			Children: []ir.SupervisedChildSpec{
				{Name: "Worker", Actor: "Worker", Restart: ir.RestartPermanent, ShutdownDeadlineMS: 100, BudgetShare: ir.BudgetSpec{MaxSteps: 32, Span: sp}, Span: sp},
			},
			Span: sp,
		},
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "quorum_two_of_three", Export: true,
			Effects: ir.NewEffectRow("vote_effect", string(ir.EffAwait)),
			Return:  ir.TSeq(ir.TInt64(), 2, 3),
			Body: &ir.Expr{
				Kind: ir.ExprQuorum, Quorum: 2, TieBreak: "branch_order",
				Branches: []ir.ConcurrentBranch{
					{Name: "w1", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "vote_effect", Value: ir.EInt(1, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
					{Name: "w2", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "vote_effect", Value: ir.EInt(2, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
					{Name: "w3", Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "vote_effect", Value: ir.EInt(3, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
				},
				Type: ir.TSeq(ir.TInt64(), 2, 3),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "saga_with_comp", Export: true,
			Effects: ir.NewEffectRow("log_comp", string(ir.EffCompensate)),
			Params:  []ir.ParamDecl{{Name: "failSecond", Type: ir.TBool(), Span: sp}},
			Return:  ir.TResult(ir.TUtf8(0, 32), ir.TUtf8(0, 32)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtDeferCompensate, Compensator: "log_comp", Value: ir.EStr("undo-1", 32, sp), Span: sp},
					{Kind: ir.StmtDeferCompensate, Compensator: "log_comp", Value: ir.EStr("undo-2", 32, sp), Span: sp},
					{
						Kind: ir.StmtIf,
						Cond: ir.EVar("failSecond", ir.TBool(), sp),
						Then: []*ir.Stmt{{
							Kind: ir.StmtExpr,
							Expr: &ir.Expr{Kind: ir.ExprPropagate, Value: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("boom", 32, sp), Type: ir.TResult(ir.TUnit(), ir.TUtf8(0, 32)), Span: sp}, Span: sp},
							Span: sp,
						}},
						Span: sp,
					},
				},
				Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EStr("committed", 32, sp), Type: ir.TResult(ir.TUtf8(0, 32), ir.TUtf8(0, 32)), Span: sp},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "deadline_timeout_check", Export: true,
			Effects: ir.NewEffectRow("vote_effect", string(ir.EffClock)),
			Return:  ir.TInt64(),
			Body: &ir.Expr{
				Kind:  ir.ExprDeadline,
				Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 15, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp},
				Body:  &ir.Expr{Kind: ir.ExprPerform, Effect: "vote_effect", Value: ir.EInt(99, ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
				Else:  ir.EInt(-1, ir.TInt64(), sp),
				Type:  ir.TInt64(),
				Span:  sp,
			},
			Span: sp,
		},
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "p3app", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit P3 failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package p3app

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestP3QuorumDeadlineCompensationActorsAndSupervisor(t *testing.T) {
	// 1) Quorum 2-of-3 returns fast 2 answers & cancels slow branch 3 cleanly without leak
	var mu sync.Mutex
	var compLog []string
	// Let the slow handler enter before the two fast votes can reach quorum.
	// A branch cancelled before dispatch cannot report cancellation here.
	slowStarted := make(chan struct{})
	cancelledSlow := make(chan struct{}, 1)
	host := &F5EffectHandlers{
		OnVoteEffect: func(ctx context.Context, req int64) (int64, error) {
			if req == 3 {
				close(slowStarted)
				select {
				case <-time.After(400 * time.Millisecond):
					return 30, nil
				case <-ctx.Done():
					select { case cancelledSlow <- struct{}{}: default: }
					return 0, ctx.Err()
				}
			}
			if req == 99 {
				<-ctx.Done()
				return 0, ctx.Err()
			}
			if req == 1 || req == 2 {
				select {
				case <-slowStarted:
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-time.After(time.Second):
					t.Error("third quorum branch did not start")
					return 0, context.DeadlineExceeded
				}
			}
			return req * 10, nil
		},
		OnLogComp: func(ctx context.Context, req string) (F5Unit, error) {
			mu.Lock()
			compLog = append(compLog, req)
			mu.Unlock()
			return F5Unit{}, nil
		},
	}

	qAns, err := QuorumTwoOfThreeWithHost(host)
	if err != nil {
		t.Fatalf("QuorumTwoOfThreeWithHost failed: %v", err)
	}
	if len(qAns) < 2 || len(qAns) > 3 {
		t.Fatalf("quorum len got %d: %v", len(qAns), qAns)
	}
	select {
	case <-cancelledSlow:
	case <-time.After(time.Second):
		t.Fatal("expected slow 3rd quorum branch to be cancelled cleanly")
	}

	// 2) Deadline falls back cleanly on slow branch
	dlRes, err := DeadlineTimeoutCheckWithHost(host)
	if err != nil || dlRes != -1 {
		t.Fatalf("DeadlineTimeoutCheckWithHost got (%d, %v), want -1", dlRes, err)
	}

	// 3) Compensation runs in LIFO order on failure, and does NOT run on happy commit
	okSaga, err := SagaWithCompWithHost(host, false)
	if err != nil || !okSaga.Ok || len(compLog) != 0 {
		t.Fatalf("happy saga should disarm compensations, got (%+v, err=%v, comp=%v)", okSaga, err, compLog)
	}
	failSaga, err := SagaWithCompWithHost(host, true)
	if err != nil || failSaga.Ok {
		t.Fatalf("failing saga got (%+v, err=%v)", failSaga, err)
	}
	if len(compLog) != 2 || compLog[0] != "undo-2" || compLog[1] != "undo-1" {
		t.Fatalf("expected LIFO [undo-2 undo-1], got %v", compLog)
	}

	// 4) Supervisor + Actor restart + Epoch bump + no stale authority across epoch bump + exhaustion
	sup := StartPoolSupervisor(context.Background(), host)
	defer sup.Stop()

	ctx := context.Background()
	ref1 := sup.Child_Worker()
	if ref1.Epoch != 1 {
		t.Fatalf("expected initial epoch 1, got %d", ref1.Epoch)
	}
	ans1, err := ref1.Ask(ctx, "ping-1")
	if err != nil || ans1 != 1 {
		t.Fatalf("ref1 ping-1 got (%d, %v)", ans1, err)
	}

	// Crash worker -> supervisor restarts with epoch 2
	_, _ = ref1.Ask(ctx, "crash")
	deadline := time.Now().Add(2 * time.Second)
	for sup.CurrentEpoch() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if sup.CurrentEpoch() < 2 {
		t.Fatalf("supervisor did not bump epoch on crash, epoch=%d", sup.CurrentEpoch())
	}

	// Stale ref1 (Epoch 1) MUST fail closed!
	if _, err := ref1.Ask(ctx, "stale"); err == nil {
		t.Fatal("stale actor ref from epoch 1 must fail closed across epoch bump")
	}

	ref2 := sup.Child_Worker()
	if ref2.Epoch != 2 {
		t.Fatalf("expected restarted ref epoch 2, got %d", ref2.Epoch)
	}
	ans2, err := ref2.Ask(ctx, "ping-2")
	if err != nil || ans2 != 1 {
		t.Fatalf("ref2 Ask after restart got (%d, %v)", ans2, err)
	}

	// Dropper backpressure DropNewest sanity check
	dropper := SpawnDropperActor(0)
	defer dropper.Cancel()
	for i := int64(1); i <= 20; i++ {
		_ = dropper.Send(ctx, i)
	}

	// Verify Supervisor exhausts after exceeding MaxRestarts (2)
	_, _ = ref2.Ask(ctx, "crash")
	deadline2 := time.Now().Add(2 * time.Second)
	for sup.CurrentEpoch() < 3 && time.Now().Before(deadline2) {
		time.Sleep(10 * time.Millisecond)
	}
	ref3 := sup.Child_Worker()
	_, _ = ref3.Ask(ctx, "crash")
	deadline3 := time.Now().Add(2 * time.Second)
	for !sup.IsExhausted() && time.Now().Before(deadline3) {
		time.Sleep(10 * time.Millisecond)
	}
	if !sup.IsExhausted() {
		t.Fatalf("expected supervisor to exhaust restart budget cleanly")
	}
	_ = json.RawMessage{}
}
`
	runGeneratedModuleOffline(t, "p3app", out.Code, driver)
}
