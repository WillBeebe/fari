package emitgo_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitGoP2NoEffectRuntimeCompilesCleanly(t *testing.T) {
	sp := testSpan("no_eff_ckpt.fari", 1, 1)
	p := ir.NewProgram("no_eff_ckpt")
	p.Functions = []ir.FuncDecl{
		{
			Name: "seal_num", Export: true, Effects: ir.NewEffectRow(string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: ir.TBytes(0, 4096),
			Body:   &ir.Expr{Kind: ir.ExprCheckpoint, Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TBytes(0, 4096), Span: sp},
			Span:   sp,
		},
		{
			Name: "open_num", Export: true, Effects: ir.NewEffectRow(string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TBytes(0, 4096), Span: sp}},
			Return: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
			Body:   &ir.Expr{Kind: ir.ExprRestore, Value: ir.EVar("raw", ir.TBytes(0, 4096), sp), Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)), Span: sp},
			Span:   sp,
		},
	}
	out, err := emitgo.Emit(p, emitgo.Options{Package: "noeffckpt", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package noeffckpt

import "testing"

func TestNoEffectCheckpointCompilesAndRuns(t *testing.T) {
	raw := SealNum(77)
	res := OpenNum(raw)
	if !res.Ok || res.Val != 77 {
		t.Fatalf("OpenNum(SealNum(77)) got %+v", res)
	}
}
`
	runGeneratedModuleOffline(t, "noeffckpt", out.Code, driver)
}

func TestEmitGoP2RemainingCallsBypassOptionReconcileAndContinuationLifecycle(t *testing.T) {
	sp := testSpan("p2gen2.fari", 1, 1)
	p := ir.NewProgram("p2gen2")
	p.Metadata = map[string]string{"schema_version": "5"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "rpc", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "rpc.call", MaxCalls: 16, MaxRequestBytes: 128, MaxResultBytes: 8,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "EmitCapture", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "ReconcileOpt", Tag: 2, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "TwoSync", Tag: 3, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitTrap", Tag: 4, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
	)
	optTkT := ir.TOption(ir.TTicket("rpc", ir.TInt64()))
	optIntT := ir.TOption(ir.TInt64())
	p.Types = []ir.TypeDecl{{Name: "Ev", Export: true, Body: evT, Span: sp}}
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Effects: ir.NewEffectRow("rpc", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "ev", Type: ir.TNamed("Ev"), Span: sp}},
			Return: ir.TTuple(ir.TInt64(), optTkT),
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("Ev"), sp),
				Type: ir.TTuple(ir.TInt64(), optTkT),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitCapture", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "bonus", Type: ir.TInt64(),
									Value: ir.EBinary(ir.OpMul, ir.EVar("n", ir.TInt64(), sp), ir.EInt(10, ir.TInt64(), sp), ir.TInt64(), sp),
									Span:  sp,
								},
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("rpc", ir.TInt64()),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "cont_apply", LiveCaptures: []string{"st", "bonus"},
										Type: ir.TTicket("rpc", ir.TInt64()), Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EVar("st", ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EVar("tk", ir.TTicket("rpc", ir.TInt64()), sp), Type: optTkT, Span: sp},
								},
								Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
							},
							Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "ReconcileOpt", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("rpc", ir.TInt64()),
									Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TTicket("rpc", ir.TInt64()), Span: sp},
									Span:  sp,
								},
								{
									Kind: ir.StmtLet, Name: "ro", Type: optIntT,
									Value: &ir.Expr{
										Kind: ir.ExprReconcile, Target: ir.EVar("tk", ir.TTicket("rpc", ir.TInt64()), sp),
										Value: ir.EStr("op-opt", 32, sp), Type: optIntT, Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprMatch, Target: ir.EVar("ro", optIntT, sp),
								Type: ir.TTuple(ir.TInt64(), optTkT),
								Arms: []ir.MatchArm{
									{
										Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v", Span: sp}}, Span: sp},
										Body: &ir.Expr{
											Kind: ir.ExprTuple,
											Args: []*ir.Expr{
												ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("v", ir.TInt64(), sp), ir.TInt64(), sp),
												&ir.Expr{Kind: ir.ExprOptionNone, Type: optTkT, Span: sp},
											},
											Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
										},
										Span: sp,
									},
									{
										Pattern: &ir.Pattern{Kind: ir.PatNone, Span: sp},
										Body: &ir.Expr{
											Kind: ir.ExprTuple,
											Args: []*ir.Expr{
												ir.EVar("st", ir.TInt64(), sp),
												&ir.Expr{Kind: ir.ExprOptionNone, Type: optTkT, Span: sp},
											},
											Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
										},
										Span: sp,
									},
								},
								Span: sp,
							},
							Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "TwoSync", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
								{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp}, Span: sp},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionNone, Type: optTkT, Span: sp},
								},
								Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
							},
							Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitTrap", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("rpc", ir.TInt64()),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "cont_apply", LiveCaptures: []string{"st"},
										Type: ir.TTicket("rpc", ir.TInt64()), Span: sp,
									},
									Span: sp,
								},
								{
									Kind: ir.StmtLet, Name: "z", Type: ir.TInt64(),
									Value: ir.EBinary(ir.OpSub, ir.EVar("n", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
									Span:  sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EBinary(ir.OpDiv, ir.EInt(1, ir.TInt64(), sp), ir.EVar("z", ir.TInt64(), sp), ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EVar("tk", ir.TTicket("rpc", ir.TInt64()), sp), Type: optTkT, Span: sp},
								},
								Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
							},
							Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
						},
						Span: sp,
					},
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			// Standalone WithHost function exercising live TypeOption ExprReconcile!
			Name: "live_reconcile_opt", Export: true, Effects: ir.NewEffectRow("rpc", string(ir.EffAwait)),
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: optIntT,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("rpc", ir.TInt64()),
						Value: &ir.Expr{Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TTicket("rpc", ir.TInt64()), Span: sp},
						Span:  sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprReconcile, Target: ir.EVar("tk", ir.TTicket("rpc", ir.TInt64()), sp),
					Value: ir.EStr("op-live-opt", 32, sp), Type: optIntT, Span: sp,
				},
				Type: optIntT, Span: sp,
			},
			Span: sp,
		},
	}
	// Note: MaxCalls deliberately 0 on spec to test RemainingCalls bypass when Limits.MaxCalls == 0!
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TNamed("Ev"), ReplyType: optTkT,
		Budget:     ir.BudgetSpec{MaxSteps: 16, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 4, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{
			{
				ID: "cont_apply", Name: "cont_apply", PendingEffect: "rpc",
				ResumeParam: "v", ResumeType: ir.TInt64(),
				LiveCaptures: []ir.FieldDecl{
					{Name: "st", Type: ir.TInt64(), Span: sp},
					{Name: "bonus", Type: ir.TInt64(), Span: sp},
				},
				Body: ir.EBinary(
					ir.OpAdd,
					ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("bonus", ir.TInt64(), sp), ir.TInt64(), sp),
					ir.EVar("v", ir.TInt64(), sp),
					ir.TInt64(), sp,
				),
				Span: sp,
			},
		},
		Span: sp,
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "p2gen2", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package p2gen2

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
)

func TestGen2HardeningAllFixes(t *testing.T) {
	// 1. Live TypeOption ExprReconcile: host branch + MaxResultBytes enforcement.
	var recCalls atomic.Int64
	recPayload := json.RawMessage("42")
	liveHost := &F5EffectHandlers{
		OnRpc: func(ctx context.Context, req int64) (int64, error) {
			return 0, errors.New("uncertain_timeout")
		},
		OnReconcile: func(ctx context.Context, req F5EffectRequest) (F5EffectResponse, error) {
			recCalls.Add(1)
			return F5EffectResponse{Payload: recPayload}, nil
		},
	}
	optOK, err := LiveReconcileOptWithHost(liveHost, 1)
	if err != nil || !optOK.Some || optOK.Val != 42 || recCalls.Load() != 1 {
		t.Fatalf("live TypeOption ExprReconcile got (%+v, %v, calls=%d), want Some(42), calls=1", optOK, err, recCalls.Load())
	}
	// Exceeding MaxResultBytes=8 on live TypeOption reconcile must yield None!
	recPayload = json.RawMessage("1234567890")
	optBig, err := LiveReconcileOptWithHost(liveHost, 2)
	if err != nil || optBig.Some || recCalls.Load() != 2 {
		t.Fatalf("live TypeOption ExprReconcile MaxResultBytes got (%+v, %v, calls=%d), want None", optBig, err, recCalls.Load())
	}

	// 2. Limits.MaxCalls == 0: passing RemainingCalls=5 MUST be rejected unconditionally!
	var smCalls atomic.Int64
	smHost := &F5EffectHandlers{
		OnRpc: func(ctx context.Context, req int64) (int64, error) {
			smCalls.Add(1)
			return req * 3, nil
		},
	}
	m, err := InitStateMachine(10, F5Limits{MaxSteps: 16, MaxCalls: 0, MaxPendingTickets: 4}, smHost)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	initCK, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.Step(Ev{Tag: "EmitCapture", EmitCapture: &Ev_EmitCaptureData{N: 1}}, &F5Budget{RemainingSteps: 1, RemainingCalls: 5}); err == nil {
		t.Fatal("expected Step to reject RemainingCalls=5 when Limits.MaxCalls==0 (Budget.RemainingCalls==0)")
	}
	if smCalls.Load() != 0 || m.Budget.RemainingSteps != 16 || m.Budget.RemainingCalls != 0 {
		t.Fatalf("RemainingCalls bypass mutated machine: calls=%d budget=%+v", smCalls.Load(), m.Budget)
	}

	// 3. Multiple sync non-ticket effects in one live Step MUST reject BEFORE invoking any host handler (0 calls)!
	if _, err := m.Step(Ev{Tag: "TwoSync", TwoSync: &Ev_TwoSyncData{N: 4}}, nil); err == nil {
		t.Fatal("expected TwoSync to fail closed in live Step")
	}
	if smCalls.Load() != 0 || m.State != 10 {
		t.Fatalf("TwoSync invoked host or leaked state: calls=%d state=%d", smCalls.Load(), m.State)
	}

	// 4. Trapped step restores ticketSeq so next valid step gets tk_1 (matching ID-keyed replay!).
	if _, err := m.Step(Ev{Tag: "EmitTrap", EmitTrap: &Ev_EmitTrapData{N: 9}}, nil); err == nil {
		t.Fatal("expected EmitTrap to trap")
	}
	if smCalls.Load() != 0 || len(m.PendingTickets) != 0 || len(m.Continuations) != 0 {
		t.Fatalf("EmitTrap leaked calls/tickets/continuations: calls=%d pts=%v conts=%v", smCalls.Load(), m.PendingTickets, m.Continuations)
	}

	// 5. Auto-recorded F5ContinuationFrame with LiveCaptures + Checkpoint/Restore + SettleTicket updating m.State!
	// NEVER touch m.Continuations manually.
	out1, err := m.Step(Ev{Tag: "EmitCapture", EmitCapture: &Ev_EmitCaptureData{N: 2}}, nil)
	if err != nil || !out1.Accepted || len(out1.PendingTickets) != 1 || out1.PendingTickets[0].ID != "tk_1" {
		t.Fatalf("Step 1 EmitCapture got out=%+v err=%v", out1, err)
	}
	if len(m.Continuations) != 1 || m.Continuations[0].ID != "cont_apply" || m.Continuations[0].TicketID != "tk_1" {
		t.Fatalf("expected auto-recorded continuation frame for tk_1, got %+v", m.Continuations)
	}
	_, _ = out1.Reply.Val.Await()

	ck1, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreStateMachine(ck1, nil, smHost)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()

	// Empty ticket ID must error, never panic!
	if _, err := restored.SettleTicket("", 1, json.RawMessage("5")); err == nil {
		t.Fatal("expected SettleTicket(\"\") to return an error")
	}
	// Settle tk_1 with resume value 5 -> st(10) + bonus(20) + v(5) = 35 applied to restored.State!
	settled1, err := restored.SettleTicket("tk_1", 1, json.RawMessage("5"))
	if err != nil || settled1.(int64) != 35 || restored.State != 35 || len(restored.Continuations) != 0 {
		t.Fatalf("SettleTicket tk_1 failed: res=%v err=%v state=%d conts=%+v", settled1, err, restored.State, restored.Continuations)
	}

	// 6. Second await on the SAME ContinuationID ("cont_apply") settled via Resume MUST skip Done tk_1 and settle tk_2!
	out2, err := restored.Step(Ev{Tag: "EmitCapture", EmitCapture: &Ev_EmitCaptureData{N: 3}}, nil)
	if err != nil || len(out2.PendingTickets) != 2 || out2.PendingTickets[1].ID != "tk_2" {
		t.Fatalf("Step 2 EmitCapture got out=%+v err=%v", out2, err)
	}
	_, _ = out2.Reply.Val.Await()
	resumed2, err := restored.Resume("cont_apply", json.RawMessage("7"))
	// st(35) + bonus(30) + v(7) = 72!
	if err != nil || resumed2.(int64) != 72 || restored.State != 72 || !restored.PendingTickets[1].Done || len(restored.Continuations) != 0 {
		t.Fatalf("second Resume on cont_apply failed: res=%v err=%v state=%d pt=%+v conts=%+v", resumed2, err, restored.State, restored.PendingTickets[1], restored.Continuations)
	}
	// Third Resume with no active ticket or frame MUST fail!
	if _, err := restored.Resume("cont_apply", json.RawMessage("1")); err == nil {
		t.Fatal("expected third Resume with no active cont_apply ticket to fail")
	}

	// 7. Replay TypeOption ExprReconcile (0 host calls) + replayed empty settle_ticket returns error (no panic).
	recOptEv, _ := json.Marshal(Ev{Tag: "ReconcileOpt", ReconcileOpt: &Ev_ReconcileOptData{N: 4}})
	repOpt, err := ReplayStateMachine(initCK, nil, []F5RecordedEvent{
		{Kind: "event", EventJSON: recOptEv},
		{Kind: "effect_result", TicketID: "tk_1", Effect: "rpc", Err: "uncertain_timeout"},
		{Kind: "reconcile", TicketID: "tk_1", Effect: "rpc", Response: json.RawMessage("33")},
	})
	if err != nil || repOpt.FinalState != 43 || repOpt.ExternalHostInvocations != 0 {
		t.Fatalf("TypeOption replay reconcile got (%+v, %v), want FinalState=43 ExtCalls=0", repOpt, err)
	}
	if _, err := ReplayStateMachine(initCK, nil, []F5RecordedEvent{
		{Kind: "settle_ticket", Epoch: 1, Response: json.RawMessage("1")},
	}); err == nil {
		t.Fatal("expected ReplayStateMachine with empty settle_ticket ticket_id to return error, not panic")
	}
}
`
	runGeneratedModuleOffline(t, "p2gen2", out.Code, driver)
}

type p2ParityStep struct {
	Name          string `json:"name"`
	Accepted      bool   `json:"accepted"`
	ReplyKind     string `json:"reply_kind"`
	State         int64  `json:"state"`
	ActivePending uint64 `json:"active_pending"`
	Epoch         uint64 `json:"epoch"`
}

type p2ParityReport struct {
	Steps               []p2ParityStep `json:"steps"`
	DupSettleRejected   bool           `json:"dup_settle_rejected"`
	CancelSettleReject  bool           `json:"cancel_settle_reject"`
	StaleSettleRejected bool           `json:"stale_settle_rejected"`
	BoundRejectZeroCall bool           `json:"bound_reject_zero_call"`
	PinMismatchRejected bool           `json:"pin_mismatch_rejected"`
	ReplayFinalState    int64          `json:"replay_final_state"`
	ReplayHostCalls     uint64         `json:"replay_host_calls"`
}

func buildSharedP2ParityProgram() *ir.Program {
	sp := testSpan("p2_diff_parity.fari", 1, 1)
	p := ir.NewProgram("p2_diff_parity")
	p.Metadata = map[string]string{"schema_version": "4"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "ext", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "ext.call", MaxCalls: 16, MaxRequestBytes: 128, MaxResultBytes: 64,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "PureAdd", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitAsync", Tag: 2, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitAndErr", Tag: 3, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitAndTrap", Tag: 4, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
	)
	optTkT := ir.TOption(ir.TTicket("ext", ir.TInt64()))
	resT := ir.TResult(ir.TTuple(ir.TInt64(), optTkT), ir.TUtf8(0, 64))
	p.Types = []ir.TypeDecl{{Name: "Ev", Export: true, Body: evT, Span: sp}}
	p.Functions = []ir.FuncDecl{
		{
			Name: "sm_init", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "sm_step", Effects: ir.NewEffectRow("ext", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "ev", Type: ir.TNamed("Ev"), Span: sp}},
			Return: resT,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("Ev"), sp),
				Type: resT,
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "PureAdd", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprResultOk,
							Value: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionNone, Type: optTkT, Span: sp},
								},
								Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
							},
							Type: resT, Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitAsync", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("ext", ir.TInt64()),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "apply_res", LiveCaptures: []string{"st", "n"},
										Type: ir.TTicket("ext", ir.TInt64()), Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprResultOk,
								Value: &ir.Expr{
									Kind: ir.ExprTuple,
									Args: []*ir.Expr{
										ir.EVar("st", ir.TInt64(), sp),
										&ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EVar("tk", ir.TTicket("ext", ir.TInt64()), sp), Type: optTkT, Span: sp},
									},
									Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
								},
								Type: resT, Span: sp,
							},
							Type: resT, Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitAndErr", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtExpr,
									Expr: &ir.Expr{Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TInt64(), Span: sp},
									Span: sp,
								},
							},
							Body: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("app_err", 64, sp), Type: resT, Span: sp},
							Type: resT, Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitAndTrap", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("ext", ir.TInt64()),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "apply_res", LiveCaptures: []string{"st", "n"},
										Type: ir.TTicket("ext", ir.TInt64()), Span: sp,
									},
									Span: sp,
								},
								{
									Kind: ir.StmtLet, Name: "z", Type: ir.TInt64(),
									Value: ir.EBinary(ir.OpSub, ir.EVar("n", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
									Span:  sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprResultOk,
								Value: &ir.Expr{
									Kind: ir.ExprTuple,
									Args: []*ir.Expr{
										ir.EBinary(ir.OpDiv, ir.EInt(1, ir.TInt64(), sp), ir.EVar("z", ir.TInt64(), sp), ir.TInt64(), sp),
										&ir.Expr{Kind: ir.ExprOptionSome, Value: ir.EVar("tk", ir.TTicket("ext", ir.TInt64()), sp), Type: optTkT, Span: sp},
									},
									Type: ir.TTuple(ir.TInt64(), optTkT), Span: sp,
								},
								Type: resT, Span: sp,
							},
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
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TNamed("Ev"), ReplyType: optTkT,
		Budget:     ir.BudgetSpec{MaxSteps: 64, MaxCalls: 8, MaxPendingTickets: 2, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 2, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{
			{
				ID: "apply_res", Name: "apply_res", PendingEffect: "ext",
				ResumeParam: "v", ResumeType: ir.TInt64(),
				LiveCaptures: []ir.FieldDecl{
					{Name: "st", Type: ir.TInt64(), Span: sp},
					{Name: "n", Type: ir.TInt64(), Span: sp},
				},
				Body: ir.EBinary(
					ir.OpAdd,
					ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("n", ir.TInt64(), sp), ir.TInt64(), sp),
					ir.EVar("v", ir.TInt64(), sp),
					ir.TInt64(), sp,
				),
				Span: sp,
			},
		},
		Span: sp,
	}
	return p
}

func runEvalP2Parity(t *testing.T, prog *ir.Program) p2ParityReport {
	t.Helper()
	var rep p2ParityReport
	m, err := eval.Init(prog, eval.Int64Val(10), &eval.MachineOptions{
		Capabilities: map[string]bool{"ext.call": true},
	})
	if err != nil {
		t.Fatalf("eval.Init: %v", err)
	}
	initCP, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("eval.Checkpoint: %v", err)
	}

	evChoice := func(tag string, num uint32, n int64) eval.Value {
		return eval.ChoiceVal("Ev", tag, num, eval.NamedValue{Name: "n", Value: eval.Int64Val(n)})
	}
	rec := func(name string, tr eval.Transition) {
		rk := string(tr.Reply.Kind)
		if !tr.Accepted {
			rk = ""
		}
		rep.Steps = append(rep.Steps, p2ParityStep{
			Name:          name,
			Accepted:      tr.Accepted,
			ReplyKind:     rk,
			State:         m.State().IntVal,
			ActivePending: m.ActivePendingCount(),
			Epoch:         m.Epoch(),
		})
	}

	// 1. PureAdd(5): 10 -> 15
	tr1, err := m.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, Payload: evChoice("PureAdd", 1, 5)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec("pure_add", tr1)

	// 2. EmitAndErr(9): Accepted=true, ReplyKind=failed, 0 requests, state=15
	tr2, err := m.Step(eval.AdmittedEvent{Seq: 2, Kind: eval.EventInput, Payload: evChoice("EmitAndErr", 3, 9)}, nil)
	if err != nil || len(tr2.Requests) != 0 {
		t.Fatalf("eval EmitAndErr: tr=%+v err=%v", tr2, err)
	}
	rec("emit_and_err", tr2)

	// 3. EmitAndTrap(7): Accepted=false, 0 requests, state=15
	tr3, err := m.Step(eval.AdmittedEvent{Seq: 3, Kind: eval.EventInput, Payload: evChoice("EmitAndTrap", 4, 7)}, nil)
	if err != nil || len(tr3.Requests) != 0 {
		t.Fatalf("eval EmitAndTrap: tr=%+v err=%v", tr3, err)
	}
	rec("emit_and_trap", tr3)

	// 4. EmitAsync(4) -> settle with 11 -> continuation st(15)+n(4)+v(11)=30!
	tr4, err := m.Step(eval.AdmittedEvent{Seq: 4, Kind: eval.EventInput, Payload: evChoice("EmitAsync", 2, 4)}, nil)
	if err != nil || !tr4.Accepted || len(tr4.Requests) != 1 {
		t.Fatalf("eval EmitAsync 1: tr=%+v err=%v", tr4, err)
	}
	tk1 := tr4.Requests[0].TicketID
	rec("emit_async_1", tr4)

	trSettle1, err := m.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventEffectResult, TicketID: tk1, Epoch: 1, Payload: eval.Int64Val(11)}, nil)
	if err != nil || !trSettle1.Accepted {
		t.Fatalf("eval settle 1: tr=%+v err=%v", trSettle1, err)
	}
	rec("settle_1", trSettle1)

	// Duplicate settle rejected
	trDup, err := m.Step(eval.AdmittedEvent{Seq: 6, Kind: eval.EventEffectResult, TicketID: tk1, Epoch: 1, Payload: eval.Int64Val(11)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rep.DupSettleRejected = !trDup.Accepted

	// 5. EmitAsync(2) -> cancel -> late settle rejected
	tr5, err := m.Step(eval.AdmittedEvent{Seq: 7, Kind: eval.EventInput, Payload: evChoice("EmitAsync", 2, 2)}, nil)
	if err != nil || !tr5.Accepted {
		t.Fatal(tr5, err)
	}
	tk2 := tr5.Requests[0].TicketID
	if _, err := m.Step(eval.AdmittedEvent{Seq: 8, Kind: eval.EventCancelTicket, TicketID: tk2, Reason: "abort"}, nil); err != nil {
		t.Fatal(err)
	}
	trLateCancel, _ := m.Step(eval.AdmittedEvent{Seq: 9, Kind: eval.EventEffectResult, TicketID: tk2, Epoch: 1, Payload: eval.Int64Val(1)}, nil)
	rep.CancelSettleReject = !trLateCancel.Accepted

	// 6. EmitAsync(3) -> AdvanceEpoch -> stale settle rejected
	tr6, _ := m.Step(eval.AdmittedEvent{Seq: 10, Kind: eval.EventInput, Payload: evChoice("EmitAsync", 2, 3)}, nil)
	tk3 := tr6.Requests[0].TicketID
	if _, err := m.Step(eval.AdmittedEvent{Seq: 11, Kind: eval.EventAdvanceEpoch}, nil); err != nil {
		t.Fatal(err)
	}
	trStale, _ := m.Step(eval.AdmittedEvent{Seq: 12, Kind: eval.EventEffectResult, TicketID: tk3, Epoch: 1, Payload: eval.Int64Val(1)}, nil)
	rep.StaleSettleRejected = !trStale.Accepted

	// 7. PendingTicketsBound=2: two active EmitAsync succeed, 3rd rejected with 0 requests
	if _, err := m.Step(eval.AdmittedEvent{Seq: 13, Kind: eval.EventInput, Payload: evChoice("EmitAsync", 2, 1)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Step(eval.AdmittedEvent{Seq: 14, Kind: eval.EventInput, Payload: evChoice("EmitAsync", 2, 1)}, nil); err != nil {
		t.Fatal(err)
	}
	trOver, _ := m.Step(eval.AdmittedEvent{Seq: 15, Kind: eval.EventInput, Payload: evChoice("EmitAsync", 2, 1)}, nil)
	rep.BoundRejectZeroCall = !trOver.Accepted && len(trOver.Requests) == 0 && m.ActivePendingCount() == 2
	rec("bound_overflow", trOver)

	// 8. Pin mismatch rejected on Restore
	cpNow, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	badCP := cpNow.Clone()
	badCP.VersionPins.SchemaVersion = "999"
	badCP, _ = eval.SealCheckpoint(badCP)
	_, pinErr := eval.Restore(prog, badCP, nil)
	rep.PinMismatchRejected = pinErr != nil

	// 9. Strictly offline Replay from initCP with PureAdd + EmitAndErr + PureAdd
	trace, mm, err := eval.Replay(prog, initCP, []eval.AdmittedEvent{
		{Seq: 1, Kind: eval.EventInput, Payload: evChoice("PureAdd", 1, 6)},
		{Seq: 2, Kind: eval.EventInput, Payload: evChoice("EmitAndErr", 3, 99)},
		{Seq: 3, Kind: eval.EventInput, Payload: evChoice("PureAdd", 1, 4)},
	}, &eval.ReplayOptions{Capabilities: map[string]bool{"ext.call": true}})
	if err != nil || mm != nil {
		t.Fatalf("eval.Replay failed: err=%v mm=%v", err, mm)
	}
	rep.ReplayFinalState = trace.FinalCheckpoint.State.IntVal
	rep.ReplayHostCalls = 0
	return rep
}

func runGoP2Parity(t *testing.T, goOut *emitgo.Output) p2ParityReport {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/p2diff\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(dir, "p2diff")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "p2diff.go"), goOut.Code, 0o600); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"

	sm "example.com/p2diff/p2diff"
)

type parityStep struct {
	Name          string ` + "`json:\"name\"`" + `
	Accepted      bool   ` + "`json:\"accepted\"`" + `
	ReplyKind     string ` + "`json:\"reply_kind\"`" + `
	State         int64  ` + "`json:\"state\"`" + `
	ActivePending uint64 ` + "`json:\"active_pending\"`" + `
	Epoch         uint64 ` + "`json:\"epoch\"`" + `
}

type parityReport struct {
	Steps               []parityStep ` + "`json:\"steps\"`" + `
	DupSettleRejected   bool         ` + "`json:\"dup_settle_rejected\"`" + `
	CancelSettleReject  bool         ` + "`json:\"cancel_settle_reject\"`" + `
	StaleSettleRejected bool         ` + "`json:\"stale_settle_rejected\"`" + `
	BoundRejectZeroCall bool         ` + "`json:\"bound_reject_zero_call\"`" + `
	PinMismatchRejected bool         ` + "`json:\"pin_mismatch_rejected\"`" + `
	ReplayFinalState    int64        ` + "`json:\"replay_final_state\"`" + `
	ReplayHostCalls     uint64       ` + "`json:\"replay_host_calls\"`" + `
}

func activePending(pts []sm.F5PendingTicket) uint64 {
	var n uint64
	for _, pt := range pts {
		if !pt.Done {
			n++
		}
	}
	return n
}

func main() {
	var calls atomic.Int64
	host := &sm.F5EffectHandlers{
		OnExt: func(ctx context.Context, req int64) (int64, error) {
			calls.Add(1)
			return req * 2, nil
		},
	}
	m, err := sm.InitStateMachine(10, sm.F5Limits{MaxSteps: 64, MaxCalls: 8, MaxPendingTickets: 2}, host)
	if err != nil {
		panic(err)
	}
	defer m.Close()
	initCK, err := m.Checkpoint()
	if err != nil {
		panic(err)
	}

	var rep parityReport
	rec := func(name string, accepted bool, rk string) {
		rep.Steps = append(rep.Steps, parityStep{
			Name:          name,
			Accepted:      accepted,
			ReplyKind:     rk,
			State:         m.State,
			ActivePending: activePending(m.PendingTickets),
			Epoch:         m.Epoch,
		})
	}

	// 1. PureAdd(5)
	o1, err := m.Step(sm.Ev{Tag: "PureAdd", PureAdd: &sm.Ev_PureAddData{N: 5}}, nil)
	if err != nil {
		panic(err)
	}
	rec("pure_add", o1.Accepted, o1.ReplyKind)

	// 2. EmitAndErr(9): Accepted=true, ReplyKind=failed, err=nil, 0 host calls!
	o2, err := m.Step(sm.Ev{Tag: "EmitAndErr", EmitAndErr: &sm.Ev_EmitAndErrData{N: 9}}, nil)
	if err != nil {
		panic(fmt.Sprintf("EmitAndErr unexpected error: %v", err))
	}
	if calls.Load() != 0 {
		panic(fmt.Sprintf("EmitAndErr invoked host %d times", calls.Load()))
	}
	rec("emit_and_err", o2.Accepted, o2.ReplyKind)

	// 3. EmitAndTrap(7): Accepted=false, err!=nil, 0 host calls!
	o3, err := m.Step(sm.Ev{Tag: "EmitAndTrap", EmitAndTrap: &sm.Ev_EmitAndTrapData{N: 7}}, nil)
	if err == nil {
		panic("expected EmitAndTrap error")
	}
	if calls.Load() != 0 {
		panic(fmt.Sprintf("EmitAndTrap invoked host %d times", calls.Load()))
	}
	rec("emit_and_trap", o3.Accepted, o3.ReplyKind)

	// 4. EmitAsync(4) -> settle with 11 -> st(15)+n(4)+v(11)=30 (NO manual m.Continuations!)
	o4, err := m.Step(sm.Ev{Tag: "EmitAsync", EmitAsync: &sm.Ev_EmitAsyncData{N: 4}}, nil)
	if err != nil {
		panic(err)
	}
	_, _ = o4.Reply.Val.Await()
	tk1 := o4.PendingTickets[0].ID
	rec("emit_async_1", o4.Accepted, o4.ReplyKind)

	if _, err := m.SettleTicket(tk1, 1, json.RawMessage("11")); err != nil {
		panic(err)
	}
	rec("settle_1", true, "provisional")

	_, dupErr := m.SettleTicket(tk1, 1, json.RawMessage("11"))
	rep.DupSettleRejected = dupErr != nil

	// 5. EmitAsync(2) -> cancel -> late settle rejected
	o5, err := m.Step(sm.Ev{Tag: "EmitAsync", EmitAsync: &sm.Ev_EmitAsyncData{N: 2}}, nil)
	if err != nil {
		panic(err)
	}
	_, _ = o5.Reply.Val.Await()
	tk2 := o5.PendingTickets[len(o5.PendingTickets)-1].ID
	if err := m.CancelTicket(tk2, "abort"); err != nil {
		panic(err)
	}
	_, cancelErr := m.SettleTicket(tk2, 1, json.RawMessage("1"))
	rep.CancelSettleReject = cancelErr != nil

	// 6. EmitAsync(3) -> AdvanceEpoch -> stale settle rejected
	o6, err := m.Step(sm.Ev{Tag: "EmitAsync", EmitAsync: &sm.Ev_EmitAsyncData{N: 3}}, nil)
	if err != nil {
		panic(err)
	}
	_, _ = o6.Reply.Val.Await()
	tk3 := o6.PendingTickets[len(o6.PendingTickets)-1].ID
	m.AdvanceEpoch()
	_, staleErr := m.SettleTicket(tk3, 1, json.RawMessage("1"))
	rep.StaleSettleRejected = staleErr != nil

	// 7. PendingTicketsBound=2: two active EmitAsync succeed, 3rd rejected with 0 extra host calls
	o7a, err := m.Step(sm.Ev{Tag: "EmitAsync", EmitAsync: &sm.Ev_EmitAsyncData{N: 1}}, nil)
	if err != nil {
		panic(err)
	}
	_, _ = o7a.Reply.Val.Await()
	o7b, err := m.Step(sm.Ev{Tag: "EmitAsync", EmitAsync: &sm.Ev_EmitAsyncData{N: 1}}, nil)
	if err != nil {
		panic(err)
	}
	_, _ = o7b.Reply.Val.Await()
	callsBeforeBound := calls.Load()
	oOver, overErr := m.Step(sm.Ev{Tag: "EmitAsync", EmitAsync: &sm.Ev_EmitAsyncData{N: 1}}, nil)
	rep.BoundRejectZeroCall = overErr != nil && !oOver.Accepted && calls.Load() == callsBeforeBound && activePending(m.PendingTickets) == 2
	rec("bound_overflow", oOver.Accepted, oOver.ReplyKind)

	// 8. Pin mismatch rejected on RestoreStateMachine
	ckNow, err := m.Checkpoint()
	if err != nil {
		panic(err)
	}
	badPins := sm.F5VersionPins{SchemaVersion: "999"}
	_, pinErr := sm.RestoreStateMachine(ckNow, &badPins, host)
	rep.PinMismatchRejected = pinErr != nil

	// 9. Strictly offline ReplayStateMachine from initCK with PureAdd + EmitAndErr + PureAdd
	ev1, _ := json.Marshal(sm.Ev{Tag: "PureAdd", PureAdd: &sm.Ev_PureAddData{N: 6}})
	ev2, _ := json.Marshal(sm.Ev{Tag: "EmitAndErr", EmitAndErr: &sm.Ev_EmitAndErrData{N: 99}})
	ev3, _ := json.Marshal(sm.Ev{Tag: "PureAdd", PureAdd: &sm.Ev_PureAddData{N: 4}})
	callsBeforeReplay := calls.Load()
	rRes, err := sm.ReplayStateMachine(initCK, nil, []sm.F5RecordedEvent{
		{Kind: "event", EventJSON: ev1},
		{Kind: "event", EventJSON: ev2},
		{Kind: "event", EventJSON: ev3},
	})
	if err != nil {
		panic(err)
	}
	if calls.Load() != callsBeforeReplay {
		panic("replay invoked live host")
	}
	rep.ReplayFinalState = rRes.FinalState
	rep.ReplayHostCalls = rRes.ExternalHostInvocations

	if err := json.NewEncoder(os.Stdout).Encode(rep); err != nil {
		panic(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	vetCmd := exec.Command("go", "vet", "./...")
	vetCmd.Dir = dir
	vetCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet p2diff failed: %v\n%s", err, out)
	}
	runCmd := exec.Command("go", "run", "-race", ".")
	runCmd.Dir = dir
	runCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	raw, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run -race p2diff failed: %v\n%s", err, raw)
	}
	var rep p2ParityReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("unmarshal p2diff output: %v\nraw: %s", err, raw)
	}
	return rep
}

func TestEmitGoVsEvalP2DifferentialParity(t *testing.T) {
	prog := buildSharedP2ParityProgram()
	evalRep := runEvalP2Parity(t, prog)
	goOut, err := emitgo.Emit(prog, emitgo.Options{Package: "p2diff", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, goOut)
	goRep := runGoP2Parity(t, goOut)

	if !reflect.DeepEqual(evalRep, goRep) {
		eJSON, _ := json.MarshalIndent(evalRep, "", "  ")
		gJSON, _ := json.MarshalIndent(goRep, "", "  ")
		t.Fatalf("emitgo vs eval P2 differential parity mismatch:\n--- eval ---\n%s\n--- go ---\n%s", eJSON, gJSON)
	}
	if !evalRep.DupSettleRejected || !evalRep.CancelSettleReject || !evalRep.StaleSettleRejected ||
		!evalRep.BoundRejectZeroCall || !evalRep.PinMismatchRejected || evalRep.ReplayFinalState != 20 || evalRep.ReplayHostCalls != 0 {
		t.Fatalf("unexpected parity invariants: %+v", evalRep)
	}
}
