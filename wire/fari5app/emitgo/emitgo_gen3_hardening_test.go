package emitgo_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// TestEmitGoP2UncertainDeliveryAndTypedPreDispatchRefusal verifies Blocker 1:
//   - When a host performs work on a discarded non-idempotent at_most_once effect and then
//     fails with a non-refusal error (e.g. context.DeadlineExceeded), Step rejects and leaves
//     State unchanged, BUT keeps the call charged, retains the recorded outcome, and persists
//     an "uncertain" F5PendingTicket carrying the exact ID, OperationID, Capability, and Request
//     the host saw (both in F5StepOutcome and across Checkpoint/RestoreStateMachine).
//   - When the host returns F5PreDispatchRefusalError (direct or wrapped), Step rejects with
//     unchanged State, refunds both RemainingCalls and per-effect call count, and records 0
//     uncertain tickets.
func TestEmitGoP2UncertainDeliveryAndTypedPreDispatchRefusal(t *testing.T) {
	sp := testSpan("uncertain_delivery.fari", 1, 1)
	p := ir.NewProgram("uncertain_delivery")
	p.Metadata = map[string]string{"schema_version": "1"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "dispatch_job", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "dispatch.send", MaxCalls: 2, MaxRequestBytes: 128, MaxResultBytes: 128,
			DeadlineMS: 500, Delivery: ir.DeliveryAtMostOnce, Idempotent: false, Retry: ir.RetryPolicy{MaxAttempts: 1}, Span: sp,
		},
	}
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Effects: ir.NewEffectRow("dispatch_job", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "job", Type: ir.TInt64(), Span: sp}},
			Return: ir.TTuple(ir.TInt64(), ir.TInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{
							Kind: ir.ExprPerform, Effect: "dispatch_job", Value: ir.EVar("job", ir.TInt64(), sp),
							Type: ir.TInt64(), Span: sp,
						},
						Span: sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("job", ir.TInt64(), sp), ir.TInt64(), sp),
						ir.EVar("job", ir.TInt64(), sp),
					},
					Type: ir.TTuple(ir.TInt64(), ir.TInt64()), Span: sp,
				},
				Type: ir.TTuple(ir.TInt64(), ir.TInt64()), Span: sp,
			},
			Span: sp,
		},
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 32, MaxCalls: 5, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, RequireExactPins: true, Span: sp},
		Span:       sp,
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "uncertainmod", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package uncertainmod

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
)

type deliveryHost struct {
	mode      string
	workDone  atomic.Int64
	lastReq   F5EffectRequest
}

func (h *deliveryHost) CallEffect(_ context.Context, req F5EffectRequest) (F5EffectResponse, error) {
	h.lastReq = req
	switch h.mode {
	case "timeout_after_work":
		h.workDone.Add(1)
		return F5EffectResponse{}, context.DeadlineExceeded
	case "refused":
		return F5EffectResponse{}, F5PreDispatchRefusalError{Reason: "policy_denied"}
	case "wrapped_refused":
		return F5EffectResponse{}, fmt.Errorf("gate: %w", &F5PreDispatchRefusalError{Reason: "quota_gate"})
	default:
		h.workDone.Add(1)
		return F5EffectResponse{Payload: []byte("0")}, nil
	}
}

func (h *deliveryHost) ReconcileEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, nil
}

func TestUncertainDeliveryPersistedAcrossOutcomeAndCheckpoint(t *testing.T) {
	host := &deliveryHost{mode: "timeout_after_work"}
	m, err := InitStateMachine(10, F5Limits{MaxSteps: 32, MaxCalls: 5, MaxPendingTickets: 4}, host)
	if err != nil {
		t.Fatalf("NewStateMachine: %v", err)
	}
	defer m.Close()

	// 1. Host performs external work, then returns DeadlineExceeded.
	out, err := m.Step(42, nil)
	if err == nil {
		t.Fatalf("expected error on DeadlineExceeded, got nil (out=%+v)", out)
	}
	if out.Accepted || m.State != 10 || m.StepCount != 0 {
		t.Fatalf("expected rejected step with unchanged state=10 stepCount=0, got out=%+v state=%d stepCount=%d", out, m.State, m.StepCount)
	}
	if host.workDone.Load() != 1 {
		t.Fatalf("expected host work executed once, got %d", host.workDone.Load())
	}
	if m.Budget.RemainingCalls != 4 {
		t.Fatalf("expected RemainingCalls charged (4), got %d", m.Budget.RemainingCalls)
	}
	if len(out.PendingTickets) != 1 || len(m.PendingTickets) != 1 {
		t.Fatalf("expected 1 uncertain ticket in outcome & machine, got out=%+v m=%+v", out.PendingTickets, m.PendingTickets)
	}
	pt := out.PendingTickets[0]
	if pt.Status != "uncertain" || pt.Done {
		t.Fatalf("expected active uncertain ticket, got %+v", pt)
	}
	uncertainReq := host.lastReq
	if pt.ID != uncertainReq.TicketID || pt.OperationID != uncertainReq.OperationID ||
		pt.Capability != "dispatch.send" || string(pt.Request) != "42" {
		t.Fatalf("uncertain ticket metadata mismatch: got %+v want req=%+v", pt, uncertainReq)
	}

	// 2. Checkpoint + Restore preserves uncertain ticket (including Request & Capability) AND per-effect call count.
	ckRaw, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	var ck F5Checkpoint
	if err := json.Unmarshal(ckRaw, &ck); err != nil {
		t.Fatalf("Unmarshal checkpoint: %v", err)
	}
	if len(ck.PendingTickets) != 1 || ck.PendingTickets[0].ID != uncertainReq.TicketID ||
		ck.PendingTickets[0].Status != "uncertain" || ck.PendingTickets[0].Capability != "dispatch.send" ||
		string(ck.PendingTickets[0].Request) != "42" || ck.EffectCalls["dispatch_job"] != 1 {
		t.Fatalf("checkpoint lost uncertain ticket or effect_calls: %+v", ck)
	}
	restored, err := RestoreStateMachine(ckRaw, nil, host)
	if err != nil {
		t.Fatalf("RestoreStateMachine: %v", err)
	}
	defer restored.Close()
	if len(restored.PendingTickets) != 1 || restored.PendingTickets[0].ID != uncertainReq.TicketID ||
		restored.PendingTickets[0].Status != "uncertain" || string(restored.PendingTickets[0].Request) != "42" ||
		restored.Budget.RemainingCalls != 4 {
		t.Fatalf("restored machine lost uncertain ticket or remaining calls: %+v budget=%+v", restored.PendingTickets, restored.Budget)
	}

	// 3. With MaxCalls=2 on dispatch_job and 1 already charged by the uncertain call,
	// one more live call succeeds and the next is rejected by MaxCalls=2!
	host.mode = "ok"
	if out2, err := restored.Step(5, nil); err != nil || !out2.Accepted || restored.State != 15 {
		t.Fatalf("second call should succeed within MaxCalls=2: out=%+v err=%v state=%d", out2, err, restored.State)
	}
	if out3, err := restored.Step(7, nil); err == nil || out3.Accepted || restored.State != 15 {
		t.Fatalf("third call should be rejected because uncertain delivery kept call 1 charged: out=%+v err=%v", out3, err)
	}

	// 4. Uncertain ticket can be reconciled via SettleTicket using the ID the host saw.
	if _, err := restored.SettleTicket(uncertainReq.TicketID, 1, nil); err != nil {
		t.Fatalf("SettleTicket on uncertain ticket failed: %v", err)
	}
	if restored.PendingTickets[0].Status != "settled" || !restored.PendingTickets[0].Done {
		t.Fatalf("expected uncertain ticket settled after reconciliation, got %+v", restored.PendingTickets[0])
	}
}

func TestTypedPreDispatchRefusalRefundsBudgetAndCreatesNoUncertainTicket(t *testing.T) {
	host := &deliveryHost{mode: "refused"}
	m, err := InitStateMachine(10, F5Limits{MaxSteps: 32, MaxCalls: 2, MaxPendingTickets: 4}, host)
	if err != nil {
		t.Fatalf("NewStateMachine: %v", err)
	}
	defer m.Close()

	// Direct F5PreDispatchRefusalError refunds budget & creates 0 uncertain tickets.
	if out, err := m.Step(11, nil); err == nil || out.Accepted || m.State != 10 || m.Budget.RemainingCalls != 2 || len(m.PendingTickets) != 0 {
		t.Fatalf("direct pre-dispatch refusal must refund and leave 0 pending tickets: out=%+v err=%v budget=%+v tkts=%+v", out, err, m.Budget, m.PendingTickets)
	}
	// Wrapped *F5PreDispatchRefusalError also refunds budget & creates 0 uncertain tickets.
	host.mode = "wrapped_refused"
	if out, err := m.Step(12, nil); err == nil || out.Accepted || m.State != 10 || m.Budget.RemainingCalls != 2 || len(m.PendingTickets) != 0 {
		t.Fatalf("wrapped pre-dispatch refusal must refund and leave 0 pending tickets: out=%+v err=%v budget=%+v tkts=%+v", out, err, m.Budget, m.PendingTickets)
	}
	// Both calls of MaxCalls=2 are still available afterwards.
	host.mode = "ok"
	for i := 0; i < 2; i++ {
		if out, err := m.Step(3, nil); err != nil || !out.Accepted {
			t.Fatalf("post-refusal call %d failed: out=%+v err=%v", i+1, out, err)
		}
	}
	if m.State != 16 || m.Budget.RemainingCalls != 0 {
		t.Fatalf("unexpected state=%d budget=%+v after 2 post-refusal calls", m.State, m.Budget)
	}
}
`
	runGeneratedModuleOffline(t, "uncertainmod", out.Code, driver)
}

// TestEmitGoVsEvalEmitAndCancelParity verifies Blocker 2 in both eval and generated Go:
// cancel(tk) inside a step drops the staged launch and continuation, refunds the call,
// emits 0 host calls / 0 Transition.Requests, leaves 0 active pending tickets, and
// rejects late settlement.
func TestEmitGoVsEvalEmitAndCancelParity(t *testing.T) {
	sp := testSpan("emit_cancel.fari", 1, 1)
	p := ir.NewProgram("emit_cancel")
	p.Source = ir.NewSourceFile("emit_cancel.fari", []byte("fari 5\nexport application emit_cancel\n"))
	p.Metadata = map[string]string{"schema_version": "1"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "job_eff", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "job.run", MaxCalls: 2, MaxRequestBytes: 128, MaxResultBytes: 128,
			DeadlineMS: 500, Delivery: ir.DeliveryAtMostOnce, Idempotent: false, Retry: ir.RetryPolicy{MaxAttempts: 1}, Span: sp,
		},
	}
	resT := ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64()), ir.TUtf8(0, 64))
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Export: true, Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Export: true, Effects: ir.NewEffectRow("job_eff", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: resT,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("job_eff", ir.TInt64()),
						Value: &ir.Expr{
							Kind: ir.ExprPerform, Effect: "job_eff", Value: ir.EVar("n", ir.TInt64(), sp),
							ContinuationID: "cont_job", LiveCaptures: []string{"st", "n"},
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
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 32, MaxCalls: 2, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{
			{
				ID: "cont_job", Name: "cont_job", PendingEffect: "job_eff",
				ResumeParam: "resume", ResumeType: ir.TInt64(),
				LiveCaptures: []ir.FieldDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "n", Type: ir.TInt64(), Span: sp}},
				Body:         ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("resume", ir.TInt64(), sp), ir.TInt64(), sp),
				Span:         sp,
			},
		},
		Span: sp,
	}

	// 1. Reference eval side: 0 requests, 0 active tickets, late settlement rejected.
	em, err := eval.Init(p, eval.Int64Val(10), &eval.MachineOptions{Capabilities: map[string]bool{"job.run": true}})
	if err != nil {
		t.Fatalf("eval.Init: %v", err)
	}
	tr, err := em.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 100, Payload: eval.Int64Val(5)}, nil)
	if err != nil || !tr.Accepted || tr.NextState.IntVal != 15 {
		t.Fatalf("eval Step EmitAndCancel failed: tr=%+v err=%v", tr, err)
	}
	if len(tr.Requests) != 0 || em.ActivePendingCount() != 0 {
		t.Fatalf("eval expected 0 requests and 0 active tickets, got reqs=%+v active=%d", tr.Requests, em.ActivePendingCount())
	}
	if len(em.PendingTickets()) != 1 || em.PendingTickets()[0].Status != eval.TicketCancelled {
		t.Fatalf("eval expected 1 cancelled ticket record, got %+v", em.PendingTickets())
	}
	trLate, err := em.Step(eval.AdmittedEvent{
		Seq: 2, Kind: eval.EventEffectResult, TicketID: em.PendingTickets()[0].TicketID, Epoch: em.Epoch(), TimestampMS: 200,
		Payload: eval.Int64Val(99),
	}, nil)
	if err != nil || trLate.Accepted || trLate.Rejection == nil || trLate.Rejection.Code != eval.ErrCancelledTicket {
		t.Fatalf("eval expected late settlement rejected with ErrCancelledTicket, got tr=%+v err=%v", trLate, err)
	}

	// 2. Generated Go side: 0 host calls, 0 active tickets, 0 leaked continuations, late settlement rejected.
	out, err := emitgo.Emit(p, emitgo.Options{Package: "emitcancel", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package emitcancel

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type spyHost struct{ calls atomic.Int64 }

func (h *spyHost) CallEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	h.calls.Add(1)
	return F5EffectResponse{Payload: []byte("99")}, nil
}
func (h *spyHost) ReconcileEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, nil
}

func TestGoEmitAndCancelParity(t *testing.T) {
	host := &spyHost{}
	m, err := InitStateMachine(10, F5Limits{MaxSteps: 32, MaxCalls: 2, MaxPendingTickets: 4}, host)
	if err != nil {
		t.Fatalf("NewStateMachine: %v", err)
	}
	defer m.Close()

	// Run 3 times (exceeds MaxCalls=2 if cancelled calls were not refunded!).
	for i := 0; i < 3; i++ {
		out, err := m.Step(5, nil)
		if err != nil || !out.Accepted {
			t.Fatalf("Step %d EmitAndCancel failed: out=%+v err=%v", i+1, out, err)
		}
	}
	time.Sleep(25 * time.Millisecond)
	if host.calls.Load() != 0 {
		t.Fatalf("expected 0 host calls for cancelled tickets, got %d", host.calls.Load())
	}
	if m.State != 25 || m.Budget.RemainingCalls != 2 {
		t.Fatalf("expected state=25 and RemainingCalls=2 refunded, got state=%d budget=%+v", m.State, m.Budget)
	}
	if len(m.Continuations) != 0 {
		t.Fatalf("expected 0 active continuations after cancel, got %+v", m.Continuations)
	}
	active := 0
	for _, pt := range m.PendingTickets {
		if !pt.Done {
			active++
		}
		if pt.Status != "cancelled" || pt.Reason != "abort_inline" {
			t.Fatalf("expected cancelled/abort_inline ticket, got %+v", pt)
		}
	}
	if active != 0 || len(m.PendingTickets) != 3 {
		t.Fatalf("expected 0 active tickets (3 cancelled records), got active=%d tkts=%+v", active, m.PendingTickets)
	}
	if _, err := m.SettleTicket(m.PendingTickets[0].ID, 1, []byte("99")); err == nil {
		t.Fatalf("expected late SettleTicket on cancelled ticket %s to be rejected", m.PendingTickets[0].ID)
	}
}
`
	runGeneratedModuleOffline(t, "emitcancel", out.Code, driver)
}

// TestEmitGoVsEvalSelectOnSameStepTicketParity verifies Blocker 3 in both eval and generated Go:
// select on a ticket created in the same step (and on a cancelled ticket) does NOT hang Step;
// without else it traps/rejects fail-closed with 0 host calls / 0 requests, and with else it
// runs the else arm cleanly.
func TestEmitGoVsEvalSelectOnSameStepTicketParity(t *testing.T) {
	sp := testSpan("select_staged.fari", 1, 1)
	p := ir.NewProgram("select_staged")
	p.Source = ir.NewSourceFile("select_staged.fari", []byte("fari 5\nexport application select_staged\n"))
	p.Metadata = map[string]string{"schema_version": "1"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "job_eff", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "job.run", MaxCalls: 8, MaxRequestBytes: 128, MaxResultBytes: 128,
			DeadlineMS: 500, Delivery: ir.DeliveryAtMostOnce, Idempotent: false, Retry: ir.RetryPolicy{MaxAttempts: 1}, Span: sp,
		},
	}
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "SelectNoElse", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "SelectWithElse", Tag: 2, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
	)
	p.Types = []ir.TypeDecl{{Name: "Ev", Export: true, Body: evT, Span: sp}}
	retT := ir.TTuple(ir.TInt64(), ir.TInt64())
	tkT := ir.TTicket("job_eff", ir.TInt64())

	mkPerformTk := &ir.Stmt{
		Kind: ir.StmtLet, Name: "tk", Type: tkT,
		Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "job_eff", Value: ir.EVar("n", ir.TInt64(), sp), Type: tkT, Span: sp},
		Span:  sp,
	}
	mkSelect := func(elseVal *int64) *ir.Expr {
		var elseExpr *ir.Expr
		if elseVal != nil {
			elseExpr = &ir.Expr{
				Kind: ir.ExprBlock, Type: retT, Span: sp,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{Kind: ir.ExprCancel, Target: ir.EVar("tk", tkT, sp), Reason: "select_else", Type: ir.TUnit(), Span: sp},
						Span: sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EInt(*elseVal, ir.TInt64(), sp), ir.TInt64(), sp),
						ir.EInt(*elseVal, ir.TInt64(), sp),
					},
					Type: retT, Span: sp,
				},
			}
		}
		return &ir.Expr{
			Kind: ir.ExprSelect, Type: retT, Span: sp,
			SelectArms: []ir.SelectArm{
				{
					Name: "tk_arm", Source: ir.EVar("tk", tkT, sp), BindVar: "v", Span: sp,
					Body: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{
							ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("v", ir.TInt64(), sp), ir.TInt64(), sp),
							ir.EVar("v", ir.TInt64(), sp),
						},
						Type: retT, Span: sp,
					},
				},
			},
			Else: elseExpr,
		}
	}
	v99 := int64(99)
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Export: true, Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Export: true, Effects: ir.NewEffectRow("job_eff", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "ev", Type: ir.TNamed("Ev"), Span: sp}},
			Return: retT,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("Ev"), sp), Type: retT, Span: sp,
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "SelectNoElse", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body:    &ir.Expr{Kind: ir.ExprBlock, Stmts: []*ir.Stmt{mkPerformTk}, Body: mkSelect(nil), Type: retT, Span: sp},
						Span:    sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "SelectWithElse", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body:    &ir.Expr{Kind: ir.ExprBlock, Stmts: []*ir.Stmt{mkPerformTk}, Body: mkSelect(&v99), Type: retT, Span: sp},
						Span:    sp,
					},
				},
			},
			Span: sp,
		},
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TNamed("Ev"), ReplyType: ir.TInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 32, MaxCalls: 8, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, RequireExactPins: true, Span: sp},
		Span:       sp,
	}

	// 1. Reference eval side.
	em, err := eval.Init(p, eval.Int64Val(10), &eval.MachineOptions{Capabilities: map[string]bool{"job.run": true}})
	if err != nil {
		t.Fatalf("eval.Init: %v", err)
	}
	trNoElse, err := em.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 10, Payload: eval.ChoiceVal("Ev", "SelectNoElse", 1, eval.NamedValue{Name: "n", Value: eval.Int64Val(5)})}, nil)
	if err != nil || trNoElse.Accepted || trNoElse.Rejection == nil || trNoElse.Rejection.Code != eval.ErrSelectEmpty || len(trNoElse.Requests) != 0 || em.State().IntVal != 10 {
		t.Fatalf("eval SelectNoElse expected ErrSelectEmpty rollback, got tr=%+v err=%v state=%v", trNoElse, err, em.State())
	}
	trElse, err := em.Step(eval.AdmittedEvent{Seq: 2, Kind: eval.EventInput, TimestampMS: 20, Payload: eval.ChoiceVal("Ev", "SelectWithElse", 2, eval.NamedValue{Name: "n", Value: eval.Int64Val(5)})}, nil)
	if err != nil || !trElse.Accepted || em.State().IntVal != 109 || len(trElse.Requests) != 0 {
		t.Fatalf("eval SelectWithElse failed: tr=%+v err=%v state=%v", trElse, err, em.State())
	}

	// 2. Generated Go side with explicit timeout guard so a hang fails immediately.
	out, err := emitgo.Emit(p, emitgo.Options{Package: "selectstaged", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package selectstaged

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type countingHost struct{ calls atomic.Int64 }

func (h *countingHost) CallEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	h.calls.Add(1)
	return F5EffectResponse{Payload: []byte("1")}, nil
}
func (h *countingHost) ReconcileEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, nil
}

func TestGoSelectOnSameStepTicketDoesNotHang(t *testing.T) {
	host := &countingHost{}
	m, err := InitStateMachine(10, F5Limits{MaxSteps: 32, MaxCalls: 8, MaxPendingTickets: 4}, host)
	if err != nil {
		t.Fatalf("NewStateMachine: %v", err)
	}
	defer m.Close()

	// 1. SelectNoElse must fail closed quickly (no hang!) with F5-SELECT, 0 host calls, unchanged state.
	type stepRes struct {
		out F5StepOutcome
		err error
	}
	ch := make(chan stepRes, 1)
	go func() {
		o, e := m.Step(Ev{Tag: "SelectNoElse", SelectNoElse: &Ev_SelectNoElseData{N: 5}}, nil)
		ch <- stepRes{out: o, err: e}
	}()
	var r stepRes
	select {
	case r = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("Step hung on select over same-step staged ticket without else arm")
	}
	var te F5TrapError
	if r.err == nil || !errors.As(r.err, &te) || te.Code != "F5-SELECT" || r.out.Accepted || m.State != 10 {
		t.Fatalf("expected F5-SELECT trap with unchanged state=10, got out=%+v err=%v state=%d", r.out, r.err, m.State)
	}
	time.Sleep(20 * time.Millisecond)
	if host.calls.Load() != 0 || len(m.PendingTickets) != 0 {
		t.Fatalf("expected 0 host calls and 0 pending tickets after select trap, got calls=%d tkts=%+v", host.calls.Load(), m.PendingTickets)
	}

	// 2. SelectWithElse takes else branch immediately (state 10 -> 109) and cancels tk (0 host calls!).
	out2, err := m.Step(Ev{Tag: "SelectWithElse", SelectWithElse: &Ev_SelectWithElseData{N: 5}}, nil)
	if err != nil || !out2.Accepted || m.State != 109 {
		t.Fatalf("SelectWithElse failed: out=%+v err=%v state=%d", out2, err, m.State)
	}
	time.Sleep(25 * time.Millisecond)
	if host.calls.Load() != 0 {
		t.Fatalf("expected 0 host calls after SelectWithElse cancelled staged ticket, got %d", host.calls.Load())
	}
}
`
	runGeneratedModuleOffline(t, "selectstaged", out.Code, driver)
}

// TestEmitGoVsEvalPerEffectMaxCallsCheckpointRestore verifies Blocker 4 in both eval and generated Go:
// per-effect MaxCalls=2 persists across Checkpoint/RestoreStateMachine (inside the sealed digest),
// even when global machine Budget.MaxCalls still has headroom, and tampering effect_calls fails digest check.
func TestEmitGoVsEvalPerEffectMaxCallsCheckpointRestore(t *testing.T) {
	sp := testSpan("effect_calls_ckpt.fari", 1, 1)
	p := ir.NewProgram("effect_calls_ckpt")
	p.Source = ir.NewSourceFile("effect_calls_ckpt.fari", []byte("fari 5\nexport application effect_calls_ckpt\n"))
	p.Metadata = map[string]string{"schema_version": "1"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "limited_eff", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "limited.call", MaxCalls: 2, MaxRequestBytes: 128, MaxResultBytes: 128,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Export: true, Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Export: true, Effects: ir.NewEffectRow("limited_eff", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: ir.TTuple(ir.TInt64(), ir.TInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtExpr,
						Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "limited_eff", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
						Span: sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
						ir.EVar("n", ir.TInt64(), sp),
					},
					Type: ir.TTuple(ir.TInt64(), ir.TInt64()), Span: sp,
				},
				Type: ir.TTuple(ir.TInt64(), ir.TInt64()), Span: sp,
			},
			Span: sp,
		},
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 32, MaxCalls: 10, MaxPendingTickets: 8, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 8, RequireExactPins: true, Span: sp},
		Span:       sp,
	}

	// 1. Eval side: 2 calls -> Checkpoint -> Restore -> 3rd call rejected!
	em, err := eval.Init(p, eval.Int64Val(0), &eval.MachineOptions{Capabilities: map[string]bool{"limited.call": true}})
	if err != nil {
		t.Fatalf("eval.Init: %v", err)
	}
	for seq := uint64(1); seq <= 2; seq++ {
		tr, err := em.Step(eval.AdmittedEvent{Seq: seq, Kind: eval.EventInput, TimestampMS: int64(seq * 10), Payload: eval.Int64Val(1)}, nil)
		if err != nil || !tr.Accepted {
			t.Fatalf("eval call %d failed: tr=%+v err=%v", seq, tr, err)
		}
	}
	cpEval, err := em.Checkpoint()
	if err != nil {
		t.Fatalf("eval Checkpoint: %v", err)
	}
	emRestored, err := eval.Restore(p, cpEval, &eval.MachineOptions{Capabilities: map[string]bool{"limited.call": true}})
	if err != nil {
		t.Fatalf("eval Restore: %v", err)
	}
	tr3, err := emRestored.Step(eval.AdmittedEvent{Seq: 3, Kind: eval.EventInput, TimestampMS: 30, Payload: eval.Int64Val(1)}, nil)
	if err != nil || tr3.Accepted || tr3.Rejection == nil || tr3.Rejection.Code != eval.ErrEffectLimitExceeded || emRestored.State().IntVal != 2 {
		t.Fatalf("eval restored 3rd call must reject ErrEffectLimitExceeded: tr=%+v err=%v state=%v", tr3, err, emRestored.State())
	}

	// 2. Generated Go side: 2 calls -> Checkpoint -> Restore -> 3rd call rejected + tamper rejected!
	out, err := emitgo.Emit(p, emitgo.Options{Package: "effcallsckpt", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package effcallsckpt

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
)

type okHost struct{ calls atomic.Int64 }

func (h *okHost) CallEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	h.calls.Add(1)
	return F5EffectResponse{Payload: []byte("1")}, nil
}
func (h *okHost) ReconcileEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, nil
}

func TestGoPerEffectMaxCallsPersistsAcrossCheckpointAndDigest(t *testing.T) {
	host := &okHost{}
	m, err := InitStateMachine(0, F5Limits{MaxSteps: 32, MaxCalls: 10, MaxPendingTickets: 8}, host)
	if err != nil {
		t.Fatalf("NewStateMachine: %v", err)
	}
	defer m.Close()

	for i := 0; i < 2; i++ {
		if out, err := m.Step(1, nil); err != nil || !out.Accepted {
			t.Fatalf("call %d failed: out=%+v err=%v", i+1, out, err)
		}
	}
	ckRaw, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}

	// Tampering effect_calls in the JSON must fail digest verification.
	var rawMap map[string]any
	if err := json.Unmarshal(ckRaw, &rawMap); err != nil {
		t.Fatalf("Unmarshal ckRaw: %v", err)
	}
	rawMap["effect_calls"] = map[string]any{"limited_eff": 0}
	tampered, _ := json.Marshal(rawMap)
	if _, err := RestoreStateMachine(tampered, nil, host); err == nil {
		t.Fatal("expected RestoreStateMachine to reject tampered effect_calls digest")
	}

	restored, err := RestoreStateMachine(ckRaw, nil, host)
	if err != nil {
		t.Fatalf("RestoreStateMachine: %v", err)
	}
	defer restored.Close()

	out3, err := restored.Step(1, nil)
	if err == nil || out3.Accepted || !strings.Contains(err.Error(), "MaxCalls 2") || restored.State != 2 {
		t.Fatalf("expected 3rd call rejected by MaxCalls 2 after restore, got out=%+v err=%v state=%d", out3, err, restored.State)
	}
	if host.calls.Load() != 2 {
		t.Fatalf("expected 0 host calls on rejected 3rd step (total 2), got %d", host.calls.Load())
	}
}
`
	runGeneratedModuleOffline(t, "effcallsckpt", out.Code, driver)
}

// TestEmitGoObservationIsolationAndDiscardedAwaitContinuationCleanup verifies both
// same-pass hardening items from #308:
//  1. An earlier step's async ticket goroutine running during the next StepWithObservations
//     must NOT consume an untagged observation belonging to the current step.
//  2. Repeated discarded `await eff(x)` statements with a ContinuationID drop their
//     continuation frame upon completion so checkpoints never grow unboundedly.
func TestEmitGoObservationIsolationAndDiscardedAwaitContinuationCleanup(t *testing.T) {
	sp := testSpan("same_pass_gen3.fari", 1, 1)
	p := ir.NewProgram("same_pass_gen3")
	p.Metadata = map[string]string{"schema_version": "1"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "ext", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "ext.call", MaxCalls: 256, MaxRequestBytes: 128, MaxResultBytes: 128,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "SpawnTicket", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "SpinThenSync", Tag: 2, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "DiscardedAwait", Tag: 3, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
	)
	optTkT := ir.TOption(ir.TTicket("ext", ir.TInt64()))
	retT := ir.TTuple(ir.TInt64(), optTkT)
	p.Types = []ir.TypeDecl{{Name: "Ev", Export: true, Body: evT, Span: sp}}
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Export: true, Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Export: true, Effects: ir.NewEffectRow("ext", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "ev", Type: ir.TNamed("Ev"), Span: sp}},
			Return: retT,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("Ev"), sp), Type: retT, Span: sp,
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "SpawnTicket", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("ext", ir.TInt64()),
									Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TTicket("ext", ir.TInt64()), Span: sp},
									Span:  sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EVar("st", ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EVar("tk", ir.TTicket("ext", ir.TInt64()), sp), Type: optTkT, Span: sp},
								},
								Type: retT, Span: sp,
							},
							Type: retT, Span: sp,
						},
						Span: sp,
					},
					{
						// Spin deterministically before performing inline sync effect so an earlier
						// step's ticket goroutine overlaps StepWithObservations while inStep==true.
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "SpinThenSync", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtExpr,
									Expr: &ir.Expr{
										Kind: ir.ExprRepeat, Type: ir.TUnit(), MaxIters: 50000, Span: sp,
										Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: sp},
									},
									Span: sp,
								},
								{
									Kind: ir.StmtLet, Name: "got", Type: ir.TInt64(),
									Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
									Span:  sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("got", ir.TInt64(), sp), ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionNone, Type: optTkT, Span: sp},
								},
								Type: retT, Span: sp,
							},
							Type: retT, Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "DiscardedAwait", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtExpr,
									Expr: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "cont_disc", LiveCaptures: []string{"st", "n"},
										Type: ir.TInt64(), Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionNone, Type: optTkT, Span: sp},
								},
								Type: retT, Span: sp,
							},
							Type: retT, Span: sp,
						},
						Span: sp,
					},
				},
			},
			Span: sp,
		},
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TNamed("Ev"), ReplyType: optTkT,
		Budget:     ir.BudgetSpec{MaxSteps: 256, MaxCalls: 256, MaxPendingTickets: 64, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 64, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{
			{
				ID: "cont_disc", Name: "cont_disc", PendingEffect: "ext",
				ResumeParam: "resume", ResumeType: ir.TInt64(),
				LiveCaptures: []ir.FieldDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "n", Type: ir.TInt64(), Span: sp}},
				Body:         ir.EVar("st", ir.TInt64(), sp),
				Span:         sp,
			},
		},
		Span: sp,
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "samepassgen3", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package samepassgen3

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
)

type fixedHost struct{ calls atomic.Int64 }

func (h *fixedHost) CallEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	h.calls.Add(1)
	return F5EffectResponse{Payload: []byte("100")}, nil
}
func (h *fixedHost) ReconcileEffect(_ context.Context, _ F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, nil
}

func TestUntaggedObservationNotStolenByPriorStepTicket(t *testing.T) {
	host := &fixedHost{}
	m, err := InitStateMachine(0, F5Limits{MaxSteps: 256, MaxCalls: 256, MaxPendingTickets: 64}, host)
	if err != nil {
		t.Fatalf("NewStateMachine: %v", err)
	}
	defer m.Close()

	const rounds = 25
	var tickets []F5Ticket[int64]
	for i := 0; i < rounds; i++ {
		out1, err := m.Step(Ev{Tag: "SpawnTicket", SpawnTicket: &Ev_SpawnTicketData{N: int64(i)}}, nil)
		if err != nil || !out1.Accepted || !out1.Reply.Some {
			t.Fatalf("round %d SpawnTicket failed: out=%+v err=%v", i, out1, err)
		}
		tickets = append(tickets, out1.Reply.Val)

		// Immediately run StepWithObservations with an untagged observation (777).
		// Prior ticket goroutines must NOT steal 777; they must call host (100).
		out2, err := m.StepWithObservations(
			Ev{Tag: "SpinThenSync", SpinThenSync: &Ev_SpinThenSyncData{N: int64(i)}},
			nil,
			[]F5RecordedEvent{{Kind: "effect_result", Effect: "ext", Response: []byte("777")}},
		)
		if err != nil || !out2.Accepted {
			t.Fatalf("round %d StepWithObservations failed (untagged observation stolen?): out=%+v err=%v", i, out2, err)
		}
	}
	for i, tk := range tickets {
		val, err := tk.Await()
		if err != nil || val != 100 {
			t.Fatalf("prior ticket %d got val=%d err=%v, want live host val=100", i, val, err)
		}
	}
	if host.calls.Load() != rounds {
		t.Fatalf("expected %d live host calls for prior tickets, got %d", rounds, host.calls.Load())
	}
	if m.State != rounds*777 {
		t.Fatalf("expected state=%d from %d observations of 777, got %d", rounds*777, rounds, m.State)
	}
}

func TestDiscardedAwaitDropsContinuationFrameOnCompletion(t *testing.T) {
	host := &fixedHost{}
	m, err := InitStateMachine(0, F5Limits{MaxSteps: 64, MaxCalls: 64, MaxPendingTickets: 16}, host)
	if err != nil {
		t.Fatalf("NewStateMachine: %v", err)
	}
	defer m.Close()

	var firstCkLen int
	for i := 1; i <= 5; i++ {
		out, err := m.Step(Ev{Tag: "DiscardedAwait", DiscardedAwait: &Ev_DiscardedAwaitData{N: 1}}, nil)
		if err != nil || !out.Accepted {
			t.Fatalf("step %d failed: out=%+v err=%v", i, out, err)
		}
		if len(m.Continuations) != 0 {
			t.Fatalf("step %d leaked continuation frames: %+v", i, m.Continuations)
		}
		ckRaw, err := m.Checkpoint()
		if err != nil {
			t.Fatalf("Checkpoint step %d: %v", i, err)
		}
		var ck F5Checkpoint
		if err := json.Unmarshal(ckRaw, &ck); err != nil {
			t.Fatalf("Unmarshal ck step %d: %v", i, err)
		}
		if len(ck.Continuations) != 0 {
			t.Fatalf("checkpoint step %d leaked continuation frames: %+v", i, ck.Continuations)
		}
		if i == 1 {
			firstCkLen = len(ckRaw)
		} else if len(ckRaw) > firstCkLen+16 {
			t.Fatalf("checkpoint grew unexpectedly from %d to %d bytes on step %d", firstCkLen, len(ckRaw), i)
		}
	}
	if m.State != 5 || host.calls.Load() != 5 {
		t.Fatalf("expected state=5 calls=5, got state=%d calls=%d", m.State, host.calls.Load())
	}
}
`
	runGeneratedModuleOffline(t, "samepassgen3", out.Code, driver)
}

// TestEmitGoVsEvalDeadlineResultOptionAndNonTimeoutTrapParity verifies #337 items 1 and 2:
//  1. deadline without else whose body already returns Result or Option compiles cleanly
//     and passes the body value through unchanged (matching eval).
//  2. deadline with else does NOT swallow non-deadline traps (e.g. division by zero);
//     else only runs when the deadline has actually expired (matching eval).
func TestEmitGoVsEvalDeadlineResultOptionAndNonTimeoutTrapParity(t *testing.T) {
	sp := testSpan("deadline_gen3.fari", 1, 1)
	p := ir.NewProgram("deadline_gen3")
	resT := ir.TResult(ir.TInt64(), ir.TUtf8(0, 64))
	optT := ir.TOption(ir.TInt64())
	dur500 := &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, Type: ir.TDuration(ir.TimeMS), IntVal: 500, TimeUnit: ir.TimeMS, Span: sp}

	p.Functions = []ir.FuncDecl{
		{
			Name: "dl_result_passthrough", Export: true, Effects: ir.NewEffectRow(string(ir.EffClock)),
			Params: []ir.ParamDecl{{Name: "ok_flag", Type: ir.TBool(), Span: sp}, {Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: resT,
			Body: &ir.Expr{
				Kind: ir.ExprDeadline, Value: dur500, Type: resT, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprIf, Cond: ir.EVar("ok_flag", ir.TBool(), sp), Type: resT, Span: sp,
					Then: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("n", ir.TInt64(), sp), Type: resT, Span: sp},
					Else: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("app_err", 64, sp), Type: resT, Span: sp},
				},
			},
			Span: sp,
		},
		{
			Name: "dl_option_passthrough", Export: true, Effects: ir.NewEffectRow(string(ir.EffClock)),
			Params: []ir.ParamDecl{{Name: "some_flag", Type: ir.TBool(), Span: sp}, {Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: optT,
			Body: &ir.Expr{
				Kind: ir.ExprDeadline, Value: dur500, Type: optT, Span: sp,
				Body: &ir.Expr{
					Kind: ir.ExprIf, Cond: ir.EVar("some_flag", ir.TBool(), sp), Type: optT, Span: sp,
					Then: &ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EVar("n", ir.TInt64(), sp), Type: optT, Span: sp},
					Else: &ir.Expr{Kind: ir.ExprOptionNone, Type: optT, Span: sp},
				},
			},
			Span: sp,
		},
		{
			Name: "dl_trap_not_swallowed", Export: true, Effects: ir.NewEffectRow(string(ir.EffClock)),
			Params: []ir.ParamDecl{{Name: "denom", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprDeadline, Value: dur500, Type: ir.TInt64(), Span: sp,
				Body: ir.EBinary(ir.OpDiv, ir.EInt(10, ir.TInt64(), sp), ir.EVar("denom", ir.TInt64(), sp), ir.TInt64(), sp),
				Else: ir.EInt(-1, ir.TInt64(), sp),
			},
			Span: sp,
		},
	}

	// 1. Reference eval checks.
	if rOk, err := eval.EvalFunc(p, "dl_result_passthrough", []eval.Value{eval.BoolVal(true), eval.Int64Val(42)}, nil); err != nil || !rOk.Value.IsOk || rOk.Value.Inner.IntVal != 42 {
		t.Fatalf("eval dl_result_passthrough(true) got (%+v, %v)", rOk, err)
	}
	if rErr, err := eval.EvalFunc(p, "dl_result_passthrough", []eval.Value{eval.BoolVal(false), eval.Int64Val(42)}, nil); err != nil || rErr.Value.IsOk || rErr.Value.Inner.StrVal != "app_err" {
		t.Fatalf("eval dl_result_passthrough(false) got (%+v, %v)", rErr, err)
	}
	if oSome, err := eval.EvalFunc(p, "dl_option_passthrough", []eval.Value{eval.BoolVal(true), eval.Int64Val(7)}, nil); err != nil || !oSome.Value.IsSome || oSome.Value.Inner.IntVal != 7 {
		t.Fatalf("eval dl_option_passthrough(true) got (%+v, %v)", oSome, err)
	}
	if oNone, err := eval.EvalFunc(p, "dl_option_passthrough", []eval.Value{eval.BoolVal(false), eval.Int64Val(7)}, nil); err != nil || oNone.Value.IsSome {
		t.Fatalf("eval dl_option_passthrough(false) got (%+v, %v)", oNone, err)
	}
	if _, err := eval.EvalFunc(p, "dl_trap_not_swallowed", []eval.Value{eval.Int64Val(0)}, nil); err == nil {
		t.Fatal("eval dl_trap_not_swallowed(0) must propagate div-by-zero instead of taking else")
	} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrDivByZero {
		t.Fatalf("eval dl_trap_not_swallowed(0) want ErrDivZero, got %s (%v)", code, err)
	}

	// 2. Generated Go checks.
	out, err := emitgo.Emit(p, emitgo.Options{Package: "deadlinegen3", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package deadlinegen3

import (
	"errors"
	"testing"
)

func TestGoDeadlineParity(t *testing.T) {
	rOk, err := TryDlResultPassthrough(true, 42)
	if err != nil || !rOk.Ok || rOk.Val != 42 {
		t.Fatalf("TryDlResultPassthrough(true) got (%+v, %v)", rOk, err)
	}
	rErr, err := TryDlResultPassthrough(false, 42)
	if err != nil || rErr.Ok || rErr.Err != "app_err" {
		t.Fatalf("TryDlResultPassthrough(false) got (%+v, %v)", rErr, err)
	}
	oSome, err := TryDlOptionPassthrough(true, 7)
	if err != nil || !oSome.Some || oSome.Val != 7 {
		t.Fatalf("TryDlOptionPassthrough(true) got (%+v, %v)", oSome, err)
	}
	oNone, err := TryDlOptionPassthrough(false, 7)
	if err != nil || oNone.Some {
		t.Fatalf("TryDlOptionPassthrough(false) got (%+v, %v)", oNone, err)
	}
	if v, err := TryDlTrapNotSwallowed(2); err != nil || v != 5 {
		t.Fatalf("TryDlTrapNotSwallowed(2) got (%d, %v), want 5", v, err)
	}
	v, err := TryDlTrapNotSwallowed(0)
	var te F5TrapError
	if err == nil || !errors.As(err, &te) || te.Code != "F5-BOUND" {
		t.Fatalf("TryDlTrapNotSwallowed(0) must propagate F5-BOUND div-by-zero trap (not else=-1), got v=%d err=%v", v, err)
	}
}
`
	runGeneratedModuleOffline(t, "deadlinegen3", out.Code, driver)
}

// TestEmitGoVsEvalActorHandlerResultErrAndNestedReplyParity verifies #337 item 3 + Decision #339:
//   - Outer Result::Ok((next, reply)) unwraps and commits next state + delivers reply.
//   - Outer Result::Err(secret) fails the turn without committing next state or delivering a
//     success reply, triggers supervisor restart (epoch increment), and never discloses private raw values.
//   - A nested typed Result::Err reply inside a successful (next, Err(...)) tuple commits next
//     state and delivers the typed Err reply cleanly without failing the actor.
func TestEmitGoVsEvalActorHandlerResultErrAndNestedReplyParity(t *testing.T) {
	sp := testSpan("actor_res_gen3.fari", 1, 1)
	p := ir.NewProgram("actor_res_gen3")
	outerResT := ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64()), ir.TUtf8(0, 64))
	nestedRepT := ir.TResult(ir.TInt64(), ir.TUtf8(0, 64))
	nestedRetT := ir.TTuple(ir.TInt64(), nestedRepT)

	p.Actors = []ir.ActorDecl{
		{
			Name: "OuterResWorker", Export: true,
			StateType: ir.TInt64(), InitExpr: ir.EInt(0, ir.TInt64(), sp),
			MessageType: ir.TInt64(), ReplyType: ir.TInt64(),
			MailboxLimit: 8, Backpressure: ir.BackpressureReject,
			PerSenderOrder: true, RestartEpochPin: true,
			Effects: ir.NewEffectRow(string(ir.EffFail)),
			Budget:  ir.BudgetSpec{MaxSteps: 64, Span: sp},
			Handlers: []ir.ActorHandler{
				{
					Name: "step", ParamName: "delta", ParamType: ir.TInt64(),
					Body: &ir.Expr{
						Kind: ir.ExprIf,
						Cond: ir.EBinary(ir.OpLt, ir.EVar("delta", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
						Type: outerResT, Span: sp,
						Then: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("secret-token-xyz", 64, sp), Type: outerResT, Span: sp},
						Else: &ir.Expr{
							Kind: ir.ExprResultOk, Type: outerResT, Span: sp,
							Value: &ir.Expr{
								Kind: ir.ExprTuple, Type: ir.TTuple(ir.TInt64(), ir.TInt64()), Span: sp,
								Args: []*ir.Expr{
									ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("delta", ir.TInt64(), sp), ir.TInt64(), sp),
									ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("delta", ir.TInt64(), sp), ir.TInt64(), sp),
								},
							},
						},
					},
					Span: sp,
				},
			},
			Span: sp,
		},
		{
			Name: "NestedReplyWorker", Export: true,
			StateType: ir.TInt64(), InitExpr: ir.EInt(0, ir.TInt64(), sp),
			MessageType: ir.TInt64(), ReplyType: nestedRepT,
			MailboxLimit: 8, Backpressure: ir.BackpressureReject,
			Budget: ir.BudgetSpec{MaxSteps: 64, Span: sp},
			Handlers: []ir.ActorHandler{
				{
					Name: "check", ParamName: "n", ParamType: ir.TInt64(),
					Body: &ir.Expr{
						Kind: ir.ExprIf,
						Cond: ir.EBinary(ir.OpLt, ir.EVar("n", ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp), ir.TBool(), sp),
						Type: nestedRetT, Span: sp,
						Then: &ir.Expr{
							Kind: ir.ExprTuple, Type: nestedRetT, Span: sp,
							Args: []*ir.Expr{
								ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
								&ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("not_found", 64, sp), Type: nestedRepT, Span: sp},
							},
						},
						Else: &ir.Expr{
							Kind: ir.ExprTuple, Type: nestedRetT, Span: sp,
							Args: []*ir.Expr{
								ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
								&ir.Expr{Kind: ir.ExprResultOk, Value: ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp), Type: nestedRepT, Span: sp},
							},
						},
					},
					Span: sp,
				},
			},
			Span: sp,
		},
	}
	p.Supervisors = []ir.SupervisorSpec{
		{
			Name: "OuterSup", Export: true, Strategy: ir.SuperviseOneForOne,
			MaxRestarts: 2, WindowMS: 5000, EpochIncrementOnRestart: true, OnExhausted: "escalate",
			Children: []ir.SupervisedChildSpec{
				{Name: "w", Actor: "OuterResWorker", Restart: ir.RestartPermanent, ShutdownDeadlineMS: 500, BudgetShare: ir.BudgetSpec{MaxSteps: 64, Span: sp}, Span: sp},
			},
			Span: sp,
		},
	}

	// 1. Reference eval checks.
	as, err := eval.NewActorSystem(p, nil)
	if err != nil {
		t.Fatalf("eval NewActorSystem: %v", err)
	}
	if _, err := as.StartSupervisor("OuterSup"); err != nil {
		t.Fatalf("eval StartSupervisor: %v", err)
	}
	wRef1, err := as.SupervisorChildRef("OuterSup", "w")
	if err != nil {
		t.Fatalf("eval SupervisorChildRef(w): %v", err)
	}
	rep1, err := as.Ask("caller", wRef1, "step", eval.Int64Val(5), 500)
	if err != nil || rep1.IntVal != 5 {
		t.Fatalf("eval OuterResWorker Ok(+5) got (%+v, %v)", rep1, err)
	}
	if _, err := as.Ask("caller", wRef1, "step", eval.Int64Val(-1), 500); err == nil {
		t.Fatal("eval OuterResWorker Err(-1) must fail the turn")
	} else if err.Error() != "" && containsString(err.Error(), "secret-token-xyz") {
		t.Fatalf("eval OuterResWorker error disclosed raw private payload: %v", err)
	}
	// Supervisor must have restarted the child with incremented epoch and reset state=0.
	wRef2, err := as.SupervisorChildRef("OuterSup", "w")
	if err != nil {
		t.Fatalf("eval SupervisorChildRef(w) after restart: %v", err)
	}
	if wRef2.Epoch <= wRef1.Epoch {
		t.Fatalf("eval expected incremented epoch after restart (> %d), got %d", wRef1.Epoch, wRef2.Epoch)
	}
	rep2, err := as.Ask("caller", wRef2, "step", eval.Int64Val(3), 500)
	if err != nil || rep2.IntVal != 3 {
		t.Fatalf("eval restarted OuterResWorker(+3) expected fresh state=3, got (%+v, %v)", rep2, err)
	}
	// Nested typed Err reply inside a (State, Reply) tuple commits state and does NOT fail actor.
	nRef, err := as.Spawn("NestedReplyWorker", nil, nil)
	if err != nil {
		t.Fatalf("eval SpawnActor NestedReplyWorker: %v", err)
	}
	nRep1, err := as.Ask("caller", nRef, "check", eval.Int64Val(-1), 500)
	if err != nil || nRep1.Kind != eval.ValResult || nRep1.IsOk || nRep1.Inner.StrVal != "not_found" {
		t.Fatalf("eval NestedReplyWorker(-1) expected Ok turn with Err(not_found) reply, got (%+v, %v)", nRep1, err)
	}
	nRep2, err := as.Ask("caller", nRef, "check", eval.Int64Val(4), 500)
	if err != nil || !nRep2.IsOk || nRep2.Inner.IntVal != 5 {
		t.Fatalf("eval NestedReplyWorker(+4) expected state committed (1+4=5), got (%+v, %v)", nRep2, err)
	}

	// 2. Generated Go checks.
	out, err := emitgo.Emit(p, emitgo.Options{Package: "actorresgen3", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package actorresgen3

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestGoActorOuterResultErrAndNestedReplyParity(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sup := StartOuterSupSupervisor(ctx, nil)
	defer sup.Stop()

	sup.mu.Lock()
	w1 := sup.ref_w
	ep1 := sup.Epoch
	sup.mu.Unlock()

	// 1. Outer Result::Ok((state+5, state+5)) commits state and returns reply 5.
	got1, err := w1.Ask(ctx, 5)
	if err != nil || got1 != 5 {
		t.Fatalf("OuterResWorker Ok(+5) got (%d, %v), want 5", got1, err)
	}

	// 2. Outer Result::Err("secret-token-xyz") fails the turn without disclosing raw value,
	// and triggers supervisor restart with incremented epoch and fresh state=0.
	_, err = w1.Ask(ctx, -1)
	if err == nil {
		t.Fatal("OuterResWorker Err(-1) must return an explicit failure error")
	}
	if strings.Contains(err.Error(), "secret-token-xyz") {
		t.Fatalf("OuterResWorker error disclosed raw private payload: %v", err)
	}

	// Wait briefly for supervisor restart and epoch increment.
	deadline := time.Now().Add(2 * time.Second)
	var w2 F5ActorRef[int64, int64]
	var ep2 uint64
	for time.Now().Before(deadline) {
		sup.mu.Lock()
		ep2 = sup.Epoch
		w2 = sup.ref_w
		sup.mu.Unlock()
		if ep2 > ep1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ep2 <= ep1 {
		t.Fatalf("expected supervisor restart and epoch increment (> %d), got %d", ep1, ep2)
	}
	got2, err := w2.Ask(ctx, 3)
	if err != nil || got2 != 3 {
		t.Fatalf("restarted OuterResWorker(+3) expected fresh state=3, got (%d, %v)", got2, err)
	}

	// 3. Nested typed Result::Err reply inside a (State, Reply) tuple commits state and does NOT fail actor.
	nw := SpawnNestedReplyWorkerActor(0)
	defer nw.Cancel()
	nr1, err := nw.Ask(ctx, -1)
	if err != nil || nr1.Ok || nr1.Err != "not_found" {
		t.Fatalf("NestedReplyWorker(-1) expected successful turn with Err(not_found), got (%+v, %v)", nr1, err)
	}
	nr2, err := nw.Ask(ctx, 4)
	if err != nil || !nr2.Ok || nr2.Val != 5 {
		t.Fatalf("NestedReplyWorker(+4) expected state committed (1+4=5), got (%+v, %v)", nr2, err)
	}
}
`
	runGeneratedModuleOffline(t, "actorresgen3", out.Code, driver)
}

func containsString(s, sub string) bool {
	if sub == "" {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
