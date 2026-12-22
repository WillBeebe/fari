package eval

import (
	"sync/atomic"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestMachineStepNeverInvokesEffectStubEvenIfAttached(t *testing.T) {
	sp := ir.Span{File: "stub_guard.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 2}}
	prog := ir.NewProgram("stub_guard")
	prog.Effects = []ir.EffectDecl{
		{
			Name: "ext", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "ext.call", MaxCalls: 8, MaxRequestBytes: 64, MaxResultBytes: 64,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	resT := ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64()), ir.TUtf8(0, 64))
	prog.Functions = []ir.FuncDecl{
		{Name: "init_sm", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}}, Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp},
		{
			Name: "step_sm", Effects: ir.NewEffectRow("ext"),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: resT,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("abort_after_perform", 64, sp), Type: resT, Span: sp},
				Type: resT, Span: sp,
			},
			Span: sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_sm", StepFn: "step_sm",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TInt64(), ReplyType: ir.TInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 64, MaxCalls: 4, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, RequireExactPins: true, Span: sp},
		Span:       sp,
	}

	m, err := Init(prog, Int64Val(10), &MachineOptions{Capabilities: map[string]bool{"ext.call": true}})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	var stubCalls atomic.Int64
	sess := m.newStepSession(m.limits, 100)
	sess.effectStub = func(req EffectRequest) (Value, error) {
		stubCalls.Add(1)
		return Int64Val(999), nil
	}
	snap := m.takeSnapshot()
	stepFn := prog.LookupFunc("step_sm")
	out, err := sess.callFunction(stepFn, []Value{m.state.Clone(), Int64Val(5)}, stepFn.Span)
	if err != nil {
		t.Fatalf("callFunction unexpected err: %v", err)
	}
	if stubCalls.Load() != 0 {
		t.Fatalf("Machine evalPerform invoked effectStub %d times before commit, want 0", stubCalls.Load())
	}
	_, reply, err := m.extractStepOutput(out)
	if err != nil || reply.Kind != ReplyFailed {
		t.Fatalf("expected ReplyFailed, got reply=%+v err=%v", reply, err)
	}
	m.rollback(snap)
	if len(m.PendingTickets()) != 0 || m.counters["effect_calls"] != 0 {
		t.Fatalf("rollback leaked pending tickets or calls: tkts=%+v calls=%d", m.PendingTickets(), m.counters["effect_calls"])
	}
}
