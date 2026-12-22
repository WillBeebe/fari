package emitgo_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitGoP2HardeningPinsRollbackAndBudgets(t *testing.T) {
	sp := testSpan("p2harden.fari", 1, 1)
	p := ir.NewProgram("p2harden")
	p.Metadata = map[string]string{"schema_version": "3"}
	p.Profile.Name = "app-strict"
	p.Effects = []ir.EffectDecl{
		{
			Name: "ext", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "ext.call", MaxCalls: 16, MaxRequestBytes: 128, MaxResultBytes: 128,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "EmitAsync", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitAndErr", Tag: 2, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "EmitAndTrap", Tag: 3, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
	)
	repT := ir.TTicket("ext", ir.TInt64())
	resT := ir.TResult(ir.TTuple(ir.TInt64(), repT), ir.TUtf8(0, 64))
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
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "EmitAsync", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: repT,
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "c1", Type: repT, Span: sp,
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
										ir.EVar("tk", repT, sp),
									},
									Type: ir.TTuple(ir.TInt64(), repT), Span: sp,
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
									Expr: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp),
										Type: ir.TInt64(), Span: sp,
									},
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
									Kind: ir.StmtLet, Name: "tk", Type: repT,
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "ext", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "c1", Type: repT, Span: sp,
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
										ir.EVar("tk", repT, sp),
									},
									Type: ir.TTuple(ir.TInt64(), repT), Span: sp,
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
		{
			Name: "ckpt_bytes", Export: true, Effects: ir.NewEffectRow(string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}},
			Return: ir.TBytes(0, 4096),
			Body:   &ir.Expr{Kind: ir.ExprCheckpoint, Value: ir.EVar("st", ir.TInt64(), sp), Type: ir.TBytes(0, 4096), Span: sp},
			Span:   sp,
		},
		{
			Name: "restore_bytes", Export: true, Effects: ir.NewEffectRow(string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TBytes(0, 4096), Span: sp}},
			Return: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
			Body:   &ir.Expr{Kind: ir.ExprRestore, Value: ir.EVar("raw", ir.TBytes(0, 4096), sp), Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)), Span: sp},
			Span:   sp,
		},
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TNamed("Ev"), ReplyType: repT,
		Budget:     ir.BudgetSpec{MaxSteps: 6, MaxCalls: 2, MaxPendingTickets: 2, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 2, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{
			{ID: "c1", Name: "c1", PendingEffect: "ext", ResumeParam: "r", ResumeType: ir.TInt64(), Body: ir.EVar("r", ir.TInt64(), sp), Span: sp},
		},
		Span: sp,
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "p2harden", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package p2harden

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
)

func TestPinsRollbackBudgetAndSealedExprCheckpoint(t *testing.T) {
	if FariSchemaVersion != "3" || FariCompilerProfile != "app-strict" {
		t.Fatalf("unexpected constants schema=%q profile=%q", FariSchemaVersion, FariCompilerProfile)
	}
	pins := F5CurrentPins()
	if pins.SchemaVersion != "3" || pins.CompilerProfile != "app-strict" || pins.SourceDigest == "" || pins.InterfaceDigest == "" || pins.PlanDigest == "" {
		t.Fatalf("incomplete F5CurrentPins: %+v", pins)
	}

	// Sealed ExprCheckpoint / ExprRestore round-trips cleanly and rejects raw/tampered payloads.
	sealed := CkptBytes(42)
	rr := RestoreBytes(sealed)
	if !rr.Ok || rr.Val != 42 {
		t.Fatalf("RestoreBytes(sealed) got %+v", rr)
	}
	if rrRaw := RestoreBytes([]byte("42")); rrRaw.Ok {
		t.Fatal("RestoreBytes accepted unsealed raw JSON state")
	}
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-3] ^= 0x01
	if rrTamper := RestoreBytes(tampered); rrTamper.Ok {
		t.Fatal("RestoreBytes accepted tampered bytes")
	}

	var extCalls atomic.Int64
	handlers := &F5EffectHandlers{
		OnExt: func(ctx context.Context, req int64) (int64, error) {
			extCalls.Add(1)
			return req * 2, nil
		},
	}
	m, err := InitStateMachine(10, F5Limits{MaxSteps: 6, MaxCalls: 2, MaxPendingTickets: 2}, handlers)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Oversized remainingBudget must reject without mutating state, budget, or calling host.
	if _, err := m.Step(Ev{Tag: "EmitAsync", EmitAsync: &Ev_EmitAsyncData{N: 1}}, &F5Budget{RemainingSteps: 99, RemainingCalls: 99}); err == nil {
		t.Fatal("expected Step to reject inflated remainingBudget")
	}
	if extCalls.Load() != 0 || m.Counters["events_rejected"] != 1 || m.Budget.RemainingSteps != 6 || m.Budget.RemainingCalls != 2 || m.StepCount != 0 {
		t.Fatalf("inflated budget mutated machine: calls=%d state=%d budget=%+v counters=%+v", extCalls.Load(), m.State, m.Budget, m.Counters)
	}

	// Zero remainingBudget (&F5Budget{}) must reject WITHOUT permanently zeroing m.Budget!
	if _, err := m.Step(Ev{Tag: "EmitAsync", EmitAsync: &Ev_EmitAsyncData{N: 1}}, &F5Budget{}); err == nil {
		t.Fatal("expected Step to reject zero remainingBudget")
	}
	if extCalls.Load() != 0 || m.Counters["events_rejected"] != 2 || m.Budget.RemainingSteps != 6 || m.Budget.RemainingCalls != 2 || m.StepCount != 0 {
		t.Fatalf("zero budget permanently mutated machine: calls=%d budget=%+v counters=%+v", extCalls.Load(), m.Budget, m.Counters)
	}

	// Application Result::Err after emitting effect MUST match eval (Accepted=true, ReplyKind="failed", err=nil),
	// atomically roll back state/tickets/budget/ticketSeq/recorded, and invoke CallEffect 0 times!
	b := F5Budget{RemainingSteps: 6, RemainingCalls: 2}
	outErr, err := m.Step(Ev{Tag: "EmitAndErr", EmitAndErr: &Ev_EmitAndErrData{N: 5}}, &b)
	if err != nil || !outErr.Accepted || outErr.ReplyKind != "failed" || outErr.FailureReason != "app_err" {
		t.Fatalf("EmitAndErr expected eval-aligned ReplyFailed (err=nil), got out=%+v err=%v", outErr, err)
	}
	if extCalls.Load() != 0 {
		t.Fatalf("EmitAndErr invoked CallEffect %d times before commit, want 0", extCalls.Load())
	}
	m.rt.shared.mu.Lock()
	recLenAfterErr := len(m.rt.shared.recorded)
	seqAfterErr := m.rt.shared.ticketSeq
	m.rt.shared.mu.Unlock()
	if recLenAfterErr != 0 || seqAfterErr != 0 {
		t.Fatalf("EmitAndErr leaked recorded=%d or ticketSeq=%d", recLenAfterErr, seqAfterErr)
	}
	if m.State != 10 || m.StepCount != 0 || len(m.PendingTickets) != 0 || len(m.Continuations) != 0 || m.Budget.RemainingCalls != 2 || b.RemainingCalls != 2 || b.RemainingSteps != 5 || m.Counters["events_admitted"] != 1 || m.Counters["events_rejected"] != 2 {
		t.Fatalf("EmitAndErr leaked state/tickets/budget: state=%d step=%d tkt=%v cont=%v mB=%+v b=%+v ctrs=%+v", m.State, m.StepCount, m.PendingTickets, m.Continuations, m.Budget, b, m.Counters)
	}

	// F5TrapError panic after emitting async ticket MUST roll back atomically with 0 CallEffect calls and 0 leaked recorded entries!
	if outTrap, err := m.Step(Ev{Tag: "EmitAndTrap", EmitAndTrap: &Ev_EmitAndTrapData{N: 5}}, &b); err == nil || outTrap.Accepted {
		t.Fatalf("expected EmitAndTrap trap error, got out=%+v err=%v", outTrap, err)
	}
	if extCalls.Load() != 0 {
		t.Fatalf("EmitAndTrap invoked CallEffect %d times before commit, want 0", extCalls.Load())
	}
	m.rt.shared.mu.Lock()
	recLenAfterTrap := len(m.rt.shared.recorded)
	seqAfterTrap := m.rt.shared.ticketSeq
	m.rt.shared.mu.Unlock()
	if recLenAfterTrap != 0 || seqAfterTrap != 0 {
		t.Fatalf("EmitAndTrap leaked recorded=%d or ticketSeq=%d", recLenAfterTrap, seqAfterTrap)
	}
	if m.State != 10 || m.StepCount != 0 || len(m.PendingTickets) != 0 || len(m.Continuations) != 0 || m.Budget.RemainingCalls != 2 || b.RemainingCalls != 2 || b.RemainingSteps != 4 || m.Counters["events_rejected"] != 3 {
		t.Fatalf("EmitAndTrap leaked state/tickets/budget: state=%d step=%d tkt=%v cont=%v mB=%+v b=%+v ctrs=%+v", m.State, m.StepCount, m.PendingTickets, m.Continuations, m.Budget, b, m.Counters)
	}

	// Normal EmitAsync succeeds cleanly, gets tk_1 (ticketSeq was restored!), auto-records continuation c1,
	// and launches CallEffect ONLY post-commit.
	out1, err := m.Step(Ev{Tag: "EmitAsync", EmitAsync: &Ev_EmitAsyncData{N: 7}}, &b)
	if err != nil || !out1.Accepted || out1.ReplyKind != "terminal" {
		t.Fatalf("EmitAsync 1 failed: out=%+v err=%v", out1, err)
	}
	if len(out1.PendingTickets) != 1 || out1.PendingTickets[0].ID != "tk_1" || len(m.Continuations) != 1 || m.Continuations[0].TicketID != "tk_1" {
		t.Fatalf("unexpected tk_1 / continuation state: pts=%+v conts=%+v", out1.PendingTickets, m.Continuations)
	}
	if v1, err := out1.Reply.Await(); err != nil || v1 != 14 {
		t.Fatalf("tk_1 Await got (%d, %v), want 14", v1, err)
	}
	if extCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 CallEffect after committed EmitAsync 1, got %d", extCalls.Load())
	}
	ck, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	badSchema := F5VersionPins{SchemaVersion: "99"}
	if _, err := RestoreStateMachine(ck, &badSchema, handlers); err == nil {
		t.Fatal("expected SchemaVersion pin mismatch rejection")
	}
	badProfile := F5VersionPins{CompilerProfile: "other"}
	if _, err := RestoreStateMachine(ck, &badProfile, handlers); err == nil {
		t.Fatal("expected CompilerProfile pin mismatch rejection")
	}
	var ckObj F5Checkpoint
	_ = json.Unmarshal(ck, &ckObj)
	ckObj.Pins.CompilerProfile = "tampered-profile"
	_ = f5SealCheckpoint(&ckObj)
	reSealedBad, _ := json.Marshal(ckObj)
	if _, err := RestoreStateMachine(reSealedBad, nil, handlers); err == nil {
		t.Fatal("expected RestoreStateMachine to reject tampered CompilerProfile against F5CurrentPins")
	}

	// Second async ticket succeeds cleanly (pending=2), third exceeds PendingTicketsBound=2 and MUST roll back with 0 extra CallEffect calls!
	out2, err := m.Step(Ev{Tag: "EmitAsync", EmitAsync: &Ev_EmitAsyncData{N: 3}}, &b)
	if err != nil {
		t.Fatalf("second EmitAsync failed: %v", err)
	}
	if v2, err := out2.Reply.Await(); err != nil || v2 != 6 {
		t.Fatalf("tk_2 Await got (%d, %v), want 6", v2, err)
	}
	if extCalls.Load() != 2 {
		t.Fatalf("expected 2 CallEffect calls after 2 committed steps, got %d", extCalls.Load())
	}
	if _, err := m.Step(Ev{Tag: "EmitAsync", EmitAsync: &Ev_EmitAsyncData{N: 1}}, &b); err == nil {
		t.Fatal("expected third EmitAsync to fail PendingTicketsBound=2")
	}
	if extCalls.Load() != 2 {
		t.Fatalf("rejected 3rd EmitAsync invoked CallEffect! calls=%d want 2", extCalls.Load())
	}
	m.rt.shared.mu.Lock()
	recLenFinal := len(m.rt.shared.recorded)
	seqFinal := m.rt.shared.ticketSeq
	m.rt.shared.mu.Unlock()
	if recLenFinal != 2 || seqFinal != 2 {
		t.Fatalf("rejected 3rd EmitAsync leaked recorded=%d or ticketSeq=%d (want 2, 2)", recLenFinal, seqFinal)
	}
	if len(m.PendingTickets) != 2 || len(m.Continuations) != 2 || m.State != 20 || m.StepCount != 2 {
		t.Fatalf("PendingTicketsBound rejection leaked ticket/state: len=%d conts=%d state=%d step=%d", len(m.PendingTickets), len(m.Continuations), m.State, m.StepCount)
	}
}
`
	runGeneratedModuleOffline(t, "p2harden", out.Code, driver)
}

func TestEmitGoP2TicketIdentityCancellationEpochAndReplay(t *testing.T) {
	sp := testSpan("p2tktreplay.fari", 1, 1)
	p := ir.NewProgram("p2tktreplay")
	p.Effects = []ir.EffectDecl{
		{
			Name: "rpc", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "rpc.call", MaxCalls: 16, MaxRequestBytes: 128, MaxResultBytes: 16,
			DeadlineMS: 500, Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: sp,
		},
	}
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "Async", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "ReconcileStep", Tag: 2, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "Sync", Tag: 3, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: sp}}, Span: sp},
	)
	optTkT := ir.TOption(ir.TTicket("rpc", ir.TInt64()))
	p.Types = []ir.TypeDecl{{Name: "Ev", Export: true, Body: evT, Span: sp}}
	p.Functions = []ir.FuncDecl{
		{Name: "sm_init", Params: []ir.ParamDecl{{Name: "seed", Type: ir.TInt64(), Span: sp}}, Return: ir.TInt64(), Body: ir.EVar("seed", ir.TInt64(), sp), Span: sp},
		{
			Name: "sm_step", Effects: ir.NewEffectRow("rpc", string(ir.EffAwait), string(ir.EffCheckpoint)),
			Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: sp}, {Name: "ev", Type: ir.TNamed("Ev"), Span: sp}},
			Return: ir.TTuple(ir.TInt64(), optTkT),
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("Ev"), sp),
				Type: ir.TTuple(ir.TInt64(), optTkT),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Async", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("rpc", ir.TInt64()),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp),
										ContinuationID: "cont_add", Type: ir.TTicket("rpc", ir.TInt64()), Span: sp,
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
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "ReconcileStep", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "tk", Type: ir.TTicket("rpc", ir.TInt64()),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp),
										Type: ir.TTicket("rpc", ir.TInt64()), Span: sp,
									},
									Span: sp,
								},
								{
									Kind: ir.StmtLet, Name: "rr", Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)),
									Value: &ir.Expr{
										Kind: ir.ExprReconcile, Target: ir.EVar("tk", ir.TTicket("rpc", ir.TInt64()), sp),
										Value: ir.EStr("op-rec", 32, sp), Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)), Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprMatch, Target: ir.EVar("rr", ir.TResult(ir.TInt64(), ir.TUtf8(0, 64)), sp),
								Type: ir.TTuple(ir.TInt64(), optTkT),
								Arms: []ir.MatchArm{
									{
										Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v", Span: sp}}, Span: sp},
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
										Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "e", Span: sp}}, Span: sp},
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
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Sync", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet, Name: "res", Type: ir.TInt64(),
									Value: &ir.Expr{
										Kind: ir.ExprPerform, Effect: "rpc", Value: ir.EVar("n", ir.TInt64(), sp),
										Type: ir.TInt64(), Span: sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									ir.EBinary(ir.OpAdd, ir.EVar("st", ir.TInt64(), sp), ir.EVar("res", ir.TInt64(), sp), ir.TInt64(), sp),
									&ir.Expr{Kind: ir.ExprOptionNone, Type: optTkT, Span: sp},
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
	}
	p.StateMachine = &ir.StateMachineSpec{
		InitFn: "sm_init", StepFn: "sm_step",
		InputType: ir.TInt64(), StateType: ir.TInt64(), EventType: ir.TNamed("Ev"), ReplyType: optTkT,
		Budget:     ir.BudgetSpec{MaxSteps: 16, MaxCalls: 8, MaxPendingTickets: 2, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TInt64(), PendingTicketsBound: 2, RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{
			{ID: "cont_add", Name: "cont_add", PendingEffect: "rpc", ResumeParam: "v", ResumeType: ir.TInt64(), Body: ir.EVar("v", ir.TInt64(), sp), Span: sp},
		},
		Span: sp,
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "p2tktreplay", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package p2tktreplay

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type recordingHost struct {
	mu       sync.Mutex
	reqs     []F5EffectRequest
	recCalls int
}

func (h *recordingHost) CallEffect(_ context.Context, req F5EffectRequest) (F5EffectResponse, error) {
	h.mu.Lock()
	h.reqs = append(h.reqs, req)
	h.mu.Unlock()
	return F5EffectResponse{Payload: json.RawMessage("99")}, nil
}

func (h *recordingHost) ReconcileEffect(_ context.Context, req F5EffectRequest) (F5EffectResponse, error) {
	h.mu.Lock()
	h.recCalls++
	h.mu.Unlock()
	return F5EffectResponse{Payload: json.RawMessage("77")}, nil
}

func TestTicketIdentityCancelEpochAndReconcileReplay(t *testing.T) {
	host := &recordingHost{}
	m, err := InitStateMachine(10, F5Limits{MaxSteps: 16, MaxCalls: 8, MaxPendingTickets: 2}, host)
	if err != nil {
		t.Fatal(err)
	}
	initCK, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}

	out1, err := m.Step(Ev{Tag: "Async", Async: &Ev_AsyncData{N: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out1.PendingTickets) != 1 || out1.PendingTickets[0].ID != "tk_1" || out1.PendingTickets[0].OperationID == "" {
		t.Fatalf("expected tk_1 with OperationID, got %+v", out1.PendingTickets)
	}
	time.Sleep(20 * time.Millisecond)
	host.mu.Lock()
	if len(host.reqs) != 1 || host.reqs[0].TicketID != "tk_1" || host.reqs[0].OperationID != out1.PendingTickets[0].OperationID {
		t.Fatalf("effect request TicketID/OperationID mismatch: reqs=%+v pending=%+v", host.reqs, out1.PendingTickets)
	}
	host.mu.Unlock()

	// Continuation frame cont_add is recorded automatically on Step commit (NO manual append to m.Continuations!).
	if len(m.Continuations) != 1 || m.Continuations[0].ID != "cont_add" || m.Continuations[0].TicketID != "tk_1" {
		t.Fatalf("expected auto-recorded continuation frame for tk_1, got %+v", m.Continuations)
	}
	res, err := m.SettleTicket("tk_1", 1, json.RawMessage("55"))
	if err != nil || res.(int64) != 55 || m.State != 55 || !m.PendingTickets[0].Done || m.PendingTickets[0].Status != "settled" {
		t.Fatalf("SettleTicket failed: res=%v err=%v state=%d pt=%+v", res, err, m.State, m.PendingTickets[0])
	}
	if _, err := m.SettleTicket("tk_1", 1, json.RawMessage("66")); err == nil {
		t.Fatal("expected duplicate SettleTicket rejection")
	}
	// Empty ticket ID must return an error (never panic!).
	if _, err := m.SettleTicket("", 1, json.RawMessage("1")); err == nil {
		t.Fatal("expected SettleTicket(\"\") to return an error")
	}

	// Settling completed tk_1 freed bound slot; cancel tk_2 then reject late SettleTicket.
	out2, err := m.Step(Ev{Tag: "Async", Async: &Ev_AsyncData{N: 2}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tk2 := out2.PendingTickets[1].ID
	if err := m.CancelTicket(tk2, "user_abort"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SettleTicket(tk2, 1, json.RawMessage("12")); err == nil {
		t.Fatal("expected cancelled SettleTicket rejection")
	}

	// Epoch advance cancels tk_3 and rejects stale-epoch SettleTicket.
	out3, err := m.Step(Ev{Tag: "Async", Async: &Ev_AsyncData{N: 3}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tk3 := out3.PendingTickets[2].ID
	if ep := m.AdvanceEpoch(); ep != 2 {
		t.Fatalf("expected epoch 2, got %d", ep)
	}
	if _, err := m.SettleTicket(tk3, 1, json.RawMessage("13")); err == nil {
		t.Fatal("expected stale epoch SettleTicket rejection")
	}
	m.Close()

	// Replay step containing ExprReconcile MUST NOT touch host ReconcileEffect or CallEffect!
	recEvBytes, _ := json.Marshal(Ev{Tag: "ReconcileStep", ReconcileStep: &Ev_ReconcileStepData{N: 9}})
	rep, err := ReplayStateMachine(initCK, nil, []F5RecordedEvent{
		{Kind: "event", EventJSON: recEvBytes},
		{Kind: "effect_result", TicketID: "tk_1", Effect: "rpc", Err: "uncertain_timeout"},
		{Kind: "reconcile", TicketID: "tk_1", Effect: "rpc", Response: json.RawMessage("25")},
		{Kind: "advance_epoch"},
	})
	if err != nil {
		t.Fatalf("ReplayStateMachine failed: %v", err)
	}
	if rep.FinalState != 35 || rep.StepsExecuted != 1 || rep.ExternalHostInvocations != 0 || rep.Checkpoint.Epoch != 2 {
		t.Fatalf("unexpected replay result: %+v", rep)
	}

	// Replay MUST also enforce MaxResultBytes (16 bytes here) on both sync effect_result and reconcile!
	oversized := make([]byte, 32)
	for i := range oversized { oversized[i] = '1' }
	syncEvBytes, _ := json.Marshal(Ev{Tag: "Sync", Sync: &Ev_SyncData{N: 1}})
	if _, err := ReplayStateMachine(initCK, nil, []F5RecordedEvent{
		{Kind: "event", EventJSON: syncEvBytes},
		{Kind: "effect_result", Effect: "rpc", Response: oversized},
	}); err == nil {
		t.Fatal("expected ReplayStateMachine to enforce MaxResultBytes on effect_result")
	}
	repRecOversized, err := ReplayStateMachine(initCK, nil, []F5RecordedEvent{
		{Kind: "event", EventJSON: recEvBytes},
		{Kind: "effect_result", TicketID: "tk_1", Effect: "rpc", Err: "uncertain_timeout"},
		{Kind: "reconcile", TicketID: "tk_1", Effect: "rpc", Response: oversized},
	})
	if err != nil {
		t.Fatalf("ReplayStateMachine reconcile oversized err: %v", err)
	}
	if repRecOversized.FinalState != 10 {
		t.Fatalf("expected reconcile MaxResultBytes violation to leave state unchanged at 10, got %d", repRecOversized.FinalState)
	}
}
`
	runGeneratedModuleOffline(t, "p2tktreplay", out.Code, driver)
}

func TestEmitGoP3SupervisorPerChildEpochAndTemporarySiblings(t *testing.T) {
	sp := testSpan("p3epoch.fari", 1, 1)
	p := ir.NewProgram("p3epoch")
	msgT := ir.TChoice("",
		ir.VariantDecl{Name: "Ping", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Crash", Tag: 2, Span: sp},
	)
	p.Types = []ir.TypeDecl{{Name: "Msg", Export: true, Body: msgT, Span: sp}}
	mkResp := func(stExpr, repExpr *ir.Expr) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{stExpr, repExpr}, Span: sp}
	}
	worker := func(name string, epochPin bool) ir.ActorDecl {
		return ir.ActorDecl{
			Name: name, Export: true, MailboxLimit: 8, Backpressure: ir.BackpressureReject,
			RestartEpochPin: epochPin, StateType: ir.TInt64(), MessageType: ir.TNamed("Msg"), ReplyType: ir.TInt64(),
			Budget:   ir.BudgetSpec{MaxSteps: 64, Span: sp},
			InitExpr: ir.EInt(0, ir.TInt64(), sp),
			Handlers: []ir.ActorHandler{
				{
					Name: "ping", MessageName: "Ping", ParamName: "u", ParamType: ir.TUnit(),
					Body: mkResp(ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp),
						ir.EBinary(ir.OpAdd, ir.EVar("state", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp)),
					Span: sp,
				},
				{
					Name: "crash", MessageName: "Crash", ParamName: "u", ParamType: ir.TUnit(),
					Body: &ir.Expr{
						Kind: ir.ExprBlock,
						Stmts: []*ir.Stmt{
							{
								Kind: ir.StmtLet, Name: "z", Type: ir.TInt64(),
								Value: ir.EBinary(ir.OpSub, ir.EVar("state", ir.TInt64(), sp), ir.EVar("state", ir.TInt64(), sp), ir.TInt64(), sp),
								Span:  sp,
							},
						},
						Body: mkResp(ir.EBinary(ir.OpDiv, ir.EInt(1, ir.TInt64(), sp), ir.EVar("z", ir.TInt64(), sp), ir.TInt64(), sp), ir.EInt(0, ir.TInt64(), sp)),
						Span: sp,
					},
					Span: sp,
				},
			},
			Span: sp,
		}
	}
	p.Actors = []ir.ActorDecl{worker("worker", true), worker("unpinned_worker", false)}
	p.Supervisors = []ir.SupervisorSpec{
		{
			Name: "ofo", Export: true, Strategy: ir.SuperviseOneForOne,
			MaxRestarts: 3, WindowMS: 5000, EpochIncrementOnRestart: true, OnExhausted: "fail",
			Children: []ir.SupervisedChildSpec{
				{Name: "alpha", Actor: "worker", Restart: ir.RestartPermanent, ShutdownDeadlineMS: 200, BudgetShare: ir.BudgetSpec{MaxSteps: 32, Span: sp}, Span: sp},
				{Name: "beta", Actor: "worker", Restart: ir.RestartPermanent, ShutdownDeadlineMS: 200, BudgetShare: ir.BudgetSpec{MaxSteps: 32, Span: sp}, Span: sp},
			},
			Span: sp,
		},
		{
			Name: "ofa_temp", Export: true, Strategy: ir.SuperviseOneForAll,
			MaxRestarts: 2, WindowMS: 5000, EpochIncrementOnRestart: true, OnExhausted: "fail",
			Children: []ir.SupervisedChildSpec{
				{Name: "perm", Actor: "worker", Restart: ir.RestartPermanent, ShutdownDeadlineMS: 200, BudgetShare: ir.BudgetSpec{MaxSteps: 32, Span: sp}, Span: sp},
				{Name: "temp", Actor: "unpinned_worker", Restart: ir.RestartTemporary, ShutdownDeadlineMS: 200, BudgetShare: ir.BudgetSpec{MaxSteps: 32, Span: sp}, Span: sp},
			},
			Span: sp,
		},
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "p3epoch", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package p3epoch

import (
	"context"
	"testing"
	"time"
)

func TestOneForOneSiblingRestartAndTemporarySibling(t *testing.T) {
	ctx := context.Background()

	// 1. OneForOne: alpha crash bumps epoch 1->2, then un-restarted beta (still in epoch 1!) MUST also restart when crashed!
	s1 := StartOfoSupervisor(ctx, nil)
	defer s1.Stop()

	_, _ = s1.Child_Alpha().Ask(ctx, Msg{Tag: "Crash"})
	time.Sleep(50 * time.Millisecond)
	if s1.RestartCount() != 1 || s1.CurrentEpoch() != 2 {
		t.Fatalf("after alpha crash want restart=1 epoch=2, got %d/%d", s1.RestartCount(), s1.CurrentEpoch())
	}

	// Un-restarted beta still in childEpochs[1]==1 must crash & restart cleanly!
	_, _ = s1.Child_Beta().Ask(ctx, Msg{Tag: "Crash"})
	time.Sleep(50 * time.Millisecond)
	if s1.RestartCount() != 2 || s1.CurrentEpoch() != 3 {
		t.Fatalf("un-restarted sibling crash was dropped! want restart=2 epoch=3, got %d/%d", s1.RestartCount(), s1.CurrentEpoch())
	}
	gotB, err := s1.Child_Beta().Ask(ctx, Msg{Tag: "Ping"})
	if err != nil || gotB != 1 {
		t.Fatalf("restarted beta Ask got (%d, %v), want 1", gotB, err)
	}

	// 2. OneForAll with Temporary sibling: crash perm -> perm restarts, temp stays stopped.
	s2 := StartOfaTempSupervisor(ctx, nil)
	defer s2.Stop()
	// Also verify RestartEpochPin=false bypasses epoch pinning when ref epoch differs from 0.
	tempRef := s2.Child_Temp()
	tempRef.Epoch = 999
	if gotT, err := tempRef.Ask(ctx, Msg{Tag: "Ping"}); err != nil || gotT != 1 {
		t.Fatalf("RestartEpochPin=false expected Ask to bypass epoch pin, got (%d, %v)", gotT, err)
	}
	_, _ = s2.Child_Perm().Ask(ctx, Msg{Tag: "Crash"})
	time.Sleep(50 * time.Millisecond)
	if gotP, err := s2.Child_Perm().Ask(ctx, Msg{Tag: "Ping"}); err != nil || gotP != 1 {
		t.Fatalf("restarted perm Ask got (%d, %v), want 1", gotP, err)
	}
	if _, err := s2.Child_Temp().Ask(ctx, Msg{Tag: "Ping"}); err == nil {
		t.Fatal("expected RestartTemporary sibling to stay stopped after OneForAll restart")
	}
}
`
	runGeneratedModuleOffline(t, "p3epoch", out.Code, driver)
}
