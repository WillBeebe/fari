package eval_test

import (
	"encoding/json"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// buildP2DispatchMachine builds a verified P2 state machine with:
//   - Two declared effects:
//       "dispatch_non_idemp" (at_most_once, Idempotent=false, cap="dispatch:write", MaxCalls=4)
//       "notify_idemp"       (at_least_once_idempotent, Idempotent=true, cap="notify:send", MaxCalls=4)
//   - A continuation "cont_after_dispatch" capturing live state and updating state on EffectResult.
//   - Allowed migration "v1_to_v2".
func buildP2DispatchMachine(schemaVer string, bodyTag int64) *ir.Program {
	sp := testSpan("dispatch_sm.fari", 1, 1)
	prog := ir.NewProgram("dispatch_sm")
	prog.Source = ir.NewSourceFile("dispatch_sm.fari", []byte("fari 5\nexport application dispatch_sm\n"))
	prog.Metadata = map[string]string{"schema_version": schemaVer}

	stateT := ir.TRecord("",
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(0, 32)},
		ir.FieldDecl{Name: "attempts", Type: ir.TUInt64()},
		ir.FieldDecl{Name: "last_receipt", Type: ir.TUtf8(0, 64)},
	)
	eventT := ir.TChoice("",
		ir.VariantDecl{Name: "StartNonIdemp", Tag: 1, Fields: []ir.FieldDecl{{Name: "job", Type: ir.TUtf8(1, 32)}}, Span: sp},
		ir.VariantDecl{Name: "StartIdemp", Tag: 2, Fields: []ir.FieldDecl{{Name: "job", Type: ir.TUtf8(1, 32)}}, Span: sp},
		ir.VariantDecl{Name: "MarkDone", Tag: 3, Fields: []ir.FieldDecl{{Name: "receipt", Type: ir.TUtf8(1, 64)}}, Span: sp},
	)
	prog.Types = []ir.TypeDecl{
		{Name: "DispatchState", Export: true, Body: stateT, Span: sp},
		{Name: "DispatchEvent", Export: true, Body: eventT, Span: sp},
	}

	prog.Effects = []ir.EffectDecl{
		{
			Name:               "dispatch_non_idemp",
			Kind:               ir.EffExternal,
			RequestType:        ir.TUtf8(1, 32),
			ResultType:         ir.TUtf8(1, 64),
			RequiredCapability: "dispatch:write",
			MaxCalls:           4,
			MaxRequestBytes:    128,
			MaxResultBytes:     128,
			DeadlineMS:         30000,
			Retry:              ir.RetryPolicy{MaxAttempts: 2, InitialBackoffMS: 100, MaxBackoffMS: 500, Backoff: ir.BackoffFixed, IdempotentOnly: true},
			Delivery:           ir.DeliveryAtMostOnce,
			Idempotent:         false,
			Span:               sp,
		},
		{
			Name:               "notify_idemp",
			Kind:               ir.EffExternal,
			RequestType:        ir.TUtf8(1, 32),
			ResultType:         ir.TUtf8(1, 64),
			RequiredCapability: "notify:send",
			MaxCalls:           4,
			MaxRequestBytes:    128,
			MaxResultBytes:     128,
			DeadlineMS:         30000,
			Retry:              ir.RetryPolicy{MaxAttempts: 3, InitialBackoffMS: 100, MaxBackoffMS: 500, Backoff: ir.BackoffFixed, IdempotentOnly: true},
			Delivery:           ir.DeliveryAtLeastOnceIdempotent,
			Idempotent:         true,
			Span:               sp,
		},
	}

	// Private helper whose body can be edited without changing InterfaceDigest (Window 5 test!).
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "internal_tag",
			Export: false,
			Return: ir.TInt64(),
			Body:   ir.EInt(bodyTag, ir.TInt64(), sp),
			Span:   sp,
		},
		{
			Name:   "init_sm",
			Export: true,
			Params: []ir.ParamDecl{{Name: "initial_status", Type: ir.TUtf8(1, 32), Span: sp}},
			Return: ir.TNamed("DispatchState"),
			Body: &ir.Expr{
				Kind:     ir.ExprRecord,
				TypeName: "DispatchState",
				Fields: []ir.FieldInit{
					{Name: "status", Value: ir.EVar("initial_status", ir.TUtf8(1, 32), sp)},
					{Name: "attempts", Value: ir.EUInt(0, ir.TUInt64(), sp)},
					{Name: "last_receipt", Value: ir.EStr("", 64, sp)},
				},
				Type: ir.TNamed("DispatchState"),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "step_sm",
			Export:  true,
			Effects: ir.NewEffectRow("dispatch_non_idemp", "notify_idemp"),
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TNamed("DispatchState"), Span: sp},
				{Name: "ev", Type: ir.TNamed("DispatchEvent"), Span: sp},
			},
			Return: ir.TNamed("DispatchState"),
			Body: &ir.Expr{
				Kind:   ir.ExprMatch,
				Target: ir.EVar("ev", ir.TNamed("DispatchEvent"), sp),
				Type:   ir.TNamed("DispatchState"),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "StartNonIdemp", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "job"}}},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtLet,
									Name: "tkt",
									Value: &ir.Expr{
										Kind:           ir.ExprPerform,
										Effect:         "dispatch_non_idemp",
										Value:          ir.EVar("job", ir.TUtf8(1, 32), sp),
										ContinuationID: "cont_after_dispatch",
										LiveCaptures:   []string{"st"},
										Type:           ir.TTicket("dispatch_non_idemp", ir.TUtf8(1, 64)),
										Span:           sp,
									},
									Span: sp,
								},
								// Consume linear ticket via Var/Move or keep clean: use Move in dummy let?
								// Actually Perform returning ResultType (non-ticket) avoids linear ticket requirement in pure step!
							},
							Body: &ir.Expr{
								Kind:   ir.ExprRecordUpdate,
								Target: ir.EVar("st", ir.TNamed("DispatchState"), sp),
								Fields: []ir.FieldInit{
									{Name: "status", Value: ir.EStr("dispatched", 32, sp)},
									{Name: "attempts", Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("DispatchState"), sp), Field: "attempts", Type: ir.TUInt64(), Span: sp}, ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp)},
								},
								Type: ir.TNamed("DispatchState"),
								Span: sp,
							},
							Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "StartIdemp", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "job"}}},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{
								{
									Kind: ir.StmtExpr,
									Expr: &ir.Expr{
										Kind:           ir.ExprPerform,
										Effect:         "notify_idemp",
										Value:          ir.EVar("job", ir.TUtf8(1, 32), sp),
										ContinuationID: "cont_after_notify",
										LiveCaptures:   []string{"st"},
										Span:           sp,
									},
									Span: sp,
								},
							},
							Body: &ir.Expr{
								Kind:   ir.ExprRecordUpdate,
								Target: ir.EVar("st", ir.TNamed("DispatchState"), sp),
								Fields: []ir.FieldInit{
									{Name: "status", Value: ir.EStr("notifying", 32, sp)},
									{Name: "attempts", Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("DispatchState"), sp), Field: "attempts", Type: ir.TUInt64(), Span: sp}, ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp)},
								},
								Type: ir.TNamed("DispatchState"),
								Span: sp,
							},
							Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "MarkDone", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "rcpt"}}},
						Body: &ir.Expr{
							Kind:   ir.ExprRecordUpdate,
							Target: ir.EVar("st", ir.TNamed("DispatchState"), sp),
							Fields: []ir.FieldInit{
								{Name: "status", Value: ir.EStr("done", 32, sp)},
								{Name: "last_receipt", Value: ir.EVar("rcpt", ir.TUtf8(1, 64), sp)},
							},
							Type: ir.TNamed("DispatchState"),
							Span: sp,
						},
						Span: sp,
					},
				},
				Span: sp,
			},
			Span: sp,
		},
	}

	// Fix StartNonIdemp to use StmtExpr Perform (avoiding unconsumed linear Ticket binding in IR verifier).
	prog.Functions[2].Body.Arms[0].Body.Stmts = []*ir.Stmt{
		{
			Kind: ir.StmtExpr,
			Expr: &ir.Expr{
				Kind:           ir.ExprPerform,
				Effect:         "dispatch_non_idemp",
				Value:          ir.EVar("job", ir.TUtf8(1, 32), sp),
				ContinuationID: "cont_after_dispatch",
				LiveCaptures:   []string{"st"},
				Span:           sp,
			},
			Span: sp,
		},
	}

	prog.StateMachine = &ir.StateMachineSpec{
		InitFn:    "init_sm",
		StepFn:    "step_sm",
		InputType: ir.TUtf8(1, 32),
		StateType: ir.TNamed("DispatchState"),
		EventType: ir.TNamed("DispatchEvent"),
		Budget:    ir.BudgetSpec{MaxSteps: 4096, MaxAllocBytes: 1 << 20, MaxCalls: 16, MaxPendingTickets: 8},
		Checkpoint: ir.CheckpointSchema{
			StateType:           ir.TNamed("DispatchState"),
			PendingTicketsBound: 8,
			EventType:           ir.TNamed("DispatchEvent"),
			RequireExactPins:    true,
			AllowedMigrations:   []string{"v1_to_v2"},
			Span:                sp,
		},
		Continuations: []ir.ContinuationDecl{
			{
				ID:            "cont_after_dispatch",
				Name:          "resume_dispatch",
				PendingEffect: "dispatch_non_idemp",
				ResumeParam:   "receipt",
				ResumeType:    ir.TUtf8(1, 64),
				LiveCaptures:  []ir.FieldDecl{{Name: "st", Type: ir.TNamed("DispatchState")}},
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: ir.EVar("st", ir.TNamed("DispatchState"), sp),
					Fields: []ir.FieldInit{
						{Name: "status", Value: ir.EStr("settled", 32, sp)},
						{Name: "last_receipt", Value: ir.EVar("receipt", ir.TUtf8(1, 64), sp)},
					},
					Type: ir.TNamed("DispatchState"),
					Span: sp,
				},
				Span: sp,
			},
			{
				ID:            "cont_after_notify",
				Name:          "resume_notify",
				PendingEffect: "notify_idemp",
				ResumeParam:   "receipt",
				ResumeType:    ir.TUtf8(1, 64),
				LiveCaptures:  []ir.FieldDecl{{Name: "st", Type: ir.TNamed("DispatchState")}},
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: ir.EVar("st", ir.TNamed("DispatchState"), sp),
					Fields: []ir.FieldInit{
						{Name: "status", Value: ir.EStr("notified", 32, sp)},
						{Name: "last_receipt", Value: ir.EVar("receipt", ir.TUtf8(1, 64), sp)},
					},
					Type: ir.TNamed("DispatchState"),
					Span: sp,
				},
				Span: sp,
			},
		},
		Span: sp,
	}
	return prog
}

func evStartNonIdemp(seq uint64, ts int64, job string) eval.AdmittedEvent {
	return eval.AdmittedEvent{
		Seq: seq, Kind: eval.EventInput, TimestampMS: ts,
		Payload: eval.ChoiceVal("DispatchEvent", "StartNonIdemp", 1, eval.NamedValue{Name: "job", Value: eval.StringVal(job)}),
	}
}

func evStartIdemp(seq uint64, ts int64, job string) eval.AdmittedEvent {
	return eval.AdmittedEvent{
		Seq: seq, Kind: eval.EventInput, TimestampMS: ts,
		Payload: eval.ChoiceVal("DispatchEvent", "StartIdemp", 2, eval.NamedValue{Name: "job", Value: eval.StringVal(job)}),
	}
}

func TestP2FailureWindow1_PreDispatchRefusal(t *testing.T) {
	prog := buildP2DispatchMachine("1", 1)

	// 1a: Missing host capability refuses BEFORE dispatch; state unchanged, reservation released.
	m, err := eval.Init(prog, eval.StringVal("pending"), &eval.MachineOptions{
		Capabilities: map[string]bool{"notify:send": true}, // missing "dispatch:write"
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	tr, err := m.Step(evStartNonIdemp(1, 1000, "job-1"), nil)
	if err != nil {
		t.Fatalf("Step returned unexpected err: %v", err)
	}
	if tr.Accepted || tr.Rejection == nil || tr.Rejection.Reason != eval.RejectUnauthorized || !tr.Rejection.ReservationReleased {
		t.Fatalf("expected pre-dispatch unauthorized refusal with reservation released, got %+v", tr)
	}
	st, _ := m.State().Field("status")
	if st.StrVal != "pending" {
		t.Fatalf("rejected step must not mutate state, got %q", st.StrVal)
	}

	// 1b: Pre-dispatch refusal on a persisted pending_intent ticket releases its unspent reservation,
	// whereas refusal AFTER dispatch_confirmed does NOT release reservation (cannot prove unspent).
	m2, err := eval.Init(prog, eval.StringVal("pending"), &eval.MachineOptions{
		Capabilities: map[string]bool{"dispatch:write": true, "notify:send": true},
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	tr1, _ := m2.Step(evStartNonIdemp(1, 1000, "job-1"), nil)
	if !tr1.Accepted || len(tr1.Requests) != 1 {
		t.Fatalf("expected 1 emitted request, got %+v", tr1)
	}
	tktID := tr1.Requests[0].TicketID

	refTr, _ := m2.Step(eval.AdmittedEvent{Seq: 2, Kind: eval.EventPreDispatchRefusal, TimestampMS: 1100, TicketID: tktID, Reason: "policy_denied"}, nil)
	if refTr.Accepted || refTr.Rejection == nil || !refTr.Rejection.ReservationReleased {
		t.Fatalf("expected pending_intent refusal to release unspent reservation, got %+v", refTr.Rejection)
	}
	pt, _ := m2.Ticket(tktID)
	if pt.Status != eval.TicketRefused || pt.ReservationHeld {
		t.Fatalf("expected TicketRefused with ReservationHeld=false, got %+v", pt)
	}

	// Now issue a second ticket, confirm dispatch, and ensure refusal CANNOT release reservation!
	tr2, _ := m2.Step(evStartNonIdemp(3, 1200, "job-2"), nil)
	tkt2 := tr2.Requests[0].TicketID
	_, _ = m2.Step(eval.AdmittedEvent{Seq: 4, Kind: eval.EventDispatchConfirmed, TimestampMS: 1250, TicketID: tkt2}, nil)
	lateRef, _ := m2.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventPreDispatchRefusal, TimestampMS: 1300, TicketID: tkt2, Reason: "late_refusal"}, nil)
	if lateRef.Rejection == nil || lateRef.Rejection.ReservationReleased {
		t.Fatalf("already-dispatched ticket must NOT release reservation as unspent, got %+v", lateRef.Rejection)
	}
}

func TestP2FailureWindow2_CrashAfterPersistingIntent(t *testing.T) {
	prog := buildP2DispatchMachine("1", 1)
	m, err := eval.Init(prog, eval.StringVal("pending"), &eval.MachineOptions{
		Capabilities: map[string]bool{"dispatch:write": true},
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	tr, _ := m.Step(evStartNonIdemp(1, 1000, "job-crash"), nil)
	if !tr.Accepted || len(tr.Requests) != 1 {
		t.Fatalf("expected emitted intent request, got %+v", tr)
	}
	origOpID := tr.Requests[0].OperationID
	origTktID := tr.Requests[0].TicketID

	// Atomically persist checkpoint BEFORE delivery, serialize to JSON (simulated process crash).
	cp, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatalf("Marshal checkpoint failed: %v", err)
	}
	var loaded eval.Checkpoint
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("Unmarshal checkpoint failed: %v", err)
	}

	// 2a: Restore with authority still granted -> AuthorizeRedelivery preserves EXACT OperationID!
	r1, err := eval.Restore(prog, loaded, &eval.MachineOptions{
		Capabilities: map[string]bool{"dispatch:write": true},
	})
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	req, rej, err := r1.AuthorizeRedelivery(origTktID)
	if err != nil || rej != nil {
		t.Fatalf("AuthorizeRedelivery failed: rej=%+v err=%v", rej, err)
	}
	if req.OperationID != origOpID || req.TicketID != origTktID {
		t.Fatalf("restored OperationID changed! want %s, got %s", origOpID, req.OperationID)
	}

	// 2b: Restore when authority was REVOKED after crash -> refused cleanly, reservation released!
	r2, err := eval.Restore(prog, loaded, &eval.MachineOptions{
		Capabilities: map[string]bool{}, // revoked!
	})
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	_, rej2, err := r2.AuthorizeRedelivery(origTktID)
	if err != nil || rej2 == nil || rej2.Reason != eval.RejectUnauthorized || !rej2.ReservationReleased {
		t.Fatalf("expected authority-revoked refusal with ReservationReleased=true, got rej=%+v err=%v", rej2, err)
	}
	pt2, _ := r2.Ticket(origTktID)
	if pt2.Status != eval.TicketRefused {
		t.Fatalf("expected TicketRefused after revoked authority, got %s", pt2.Status)
	}
}

func TestP2FailureWindow3_DeliveryUncertainAndReconcile(t *testing.T) {
	prog := buildP2DispatchMachine("1", 1)
	m, err := eval.Init(prog, eval.StringVal("pending"), &eval.MachineOptions{
		Capabilities: map[string]bool{"dispatch:write": true, "notify:send": true},
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Non-idempotent at_most_once ticket goes uncertain.
	tr1, _ := m.Step(evStartNonIdemp(1, 1000, "pay-1"), nil)
	tkt1 := tr1.Requests[0].TicketID
	op1 := tr1.Requests[0].OperationID
	_, _ = m.Step(eval.AdmittedEvent{Seq: 2, Kind: eval.EventDispatchConfirmed, TimestampMS: 1050, TicketID: tkt1}, nil)
	_, _ = m.Step(eval.AdmittedEvent{Seq: 3, Kind: eval.EventDeliveryUncertain, TimestampMS: 1100, TicketID: tkt1}, nil)

	// Reconcile outcome "unknown" on non-idempotent ticket MUST refuse retry and hold for reconciliation!
	recUnknown, _ := m.Step(eval.AdmittedEvent{Seq: 4, Kind: eval.EventReconcile, TimestampMS: 1200, TicketID: tkt1, OperationID: op1, ReconcileOutcome: "unknown"}, nil)
	if recUnknown.Accepted || recUnknown.Rejection == nil || !recUnknown.Rejection.HeldForReconciliation || recUnknown.Rejection.Code != eval.ErrDeliveryUncertain {
		t.Fatalf("expected non-idempotent uncertain ticket held for reconciliation, got %+v", recUnknown)
	}
	pt1, _ := m.Ticket(tkt1)
	if pt1.Status != eval.TicketHeldForReconciliation {
		t.Fatalf("want TicketHeldForReconciliation, got %s", pt1.Status)
	}

	// Reconcile with ProofOfNonDelivery=true allows retry using the EXACT SAME OperationID!
	recNotDeliv, _ := m.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventReconcile, TimestampMS: 1300, TicketID: tkt1, OperationID: op1, ReconcileOutcome: "not_delivered", ProofOfNonDelivery: true}, nil)
	if !recNotDeliv.Accepted || len(recNotDeliv.Requests) != 1 || recNotDeliv.Requests[0].OperationID != op1 || recNotDeliv.Requests[0].Attempt != 2 {
		t.Fatalf("expected safe retry with same opID %s attempt 2, got %+v", op1, recNotDeliv)
	}

	// Idempotent at_least_once_idempotent ticket CAN retry directly on "unknown" with same OperationID!
	tr2, _ := m.Step(evStartIdemp(6, 1400, "notify-1"), nil)
	tkt2 := tr2.Requests[0].TicketID
	op2 := tr2.Requests[0].OperationID
	_, _ = m.Step(eval.AdmittedEvent{Seq: 7, Kind: eval.EventDispatchConfirmed, TimestampMS: 1450, TicketID: tkt2}, nil)
	_, _ = m.Step(eval.AdmittedEvent{Seq: 8, Kind: eval.EventDeliveryUncertain, TimestampMS: 1500, TicketID: tkt2}, nil)
	recIdemp, _ := m.Step(eval.AdmittedEvent{Seq: 9, Kind: eval.EventReconcile, TimestampMS: 1600, TicketID: tkt2, OperationID: op2, ReconcileOutcome: "unknown"}, nil)
	if !recIdemp.Accepted || len(recIdemp.Requests) != 1 || recIdemp.Requests[0].OperationID != op2 || recIdemp.Requests[0].Attempt != 2 {
		t.Fatalf("expected idempotent retry with same opID %s attempt 2, got %+v", op2, recIdemp)
	}

	// Reconcile outcome "delivered" settles via continuation without retry!
	recDeliv, _ := m.Step(eval.AdmittedEvent{Seq: 10, Kind: eval.EventReconcile, TimestampMS: 1700, TicketID: tkt2, OperationID: op2, ReconcileOutcome: "delivered", Payload: eval.StringVal("rcpt-ok")}, nil)
	if !recDeliv.Accepted {
		t.Fatalf("expected delivered reconciliation to settle cleanly, got %+v", recDeliv)
	}
	rcptF, _ := m.State().Field("last_receipt")
	if rcptF.StrVal != "rcpt-ok" {
		t.Fatalf("continuation did not apply receipt on reconcile settlement, got %q", rcptF.StrVal)
	}
}

func TestP2FailureWindow4_DuplicateCancelledAndStaleEpoch(t *testing.T) {
	prog := buildP2DispatchMachine("1", 1)
	m, err := eval.Init(prog, eval.StringVal("pending"), &eval.MachineOptions{
		Capabilities: map[string]bool{"dispatch:write": true, "notify:send": true},
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 4a: Duplicate result never settles twice.
	tr1, _ := m.Step(evStartNonIdemp(1, 1000, "job-dup"), nil)
	tkt1 := tr1.Requests[0].TicketID
	settle1, _ := m.Step(eval.AdmittedEvent{Seq: 2, Kind: eval.EventEffectResult, TimestampMS: 1100, Epoch: 1, TicketID: tkt1, Payload: eval.StringVal("rcpt-1")}, nil)
	if !settle1.Accepted {
		t.Fatalf("first settlement failed: %+v", settle1)
	}
	dup, _ := m.Step(eval.AdmittedEvent{Seq: 3, Kind: eval.EventEffectResult, TimestampMS: 1150, Epoch: 1, TicketID: tkt1, Payload: eval.StringVal("rcpt-2")}, nil)
	if dup.Accepted || dup.Rejection == nil || dup.Rejection.Reason != eval.RejectDuplicateResult {
		t.Fatalf("expected RejectDuplicateResult, got %+v", dup)
	}
	rcptF, _ := m.State().Field("last_receipt")
	if rcptF.StrVal != "rcpt-1" {
		t.Fatalf("duplicate result overwrote state! got %q", rcptF.StrVal)
	}

	// 4b: Cancelled ticket rejects late result.
	tr2, _ := m.Step(evStartNonIdemp(4, 1200, "job-cancel"), nil)
	tkt2 := tr2.Requests[0].TicketID
	_, _ = m.Step(eval.AdmittedEvent{Seq: 5, Kind: eval.EventCancelTicket, TimestampMS: 1250, TicketID: tkt2, Reason: "user_abort"}, nil)
	lateCancel, _ := m.Step(eval.AdmittedEvent{Seq: 6, Kind: eval.EventEffectResult, TimestampMS: 1300, Epoch: 1, TicketID: tkt2, Payload: eval.StringVal("rcpt-late")}, nil)
	if lateCancel.Accepted || lateCancel.Rejection == nil || lateCancel.Rejection.Reason != eval.RejectCancelledTicket {
		t.Fatalf("expected RejectCancelledTicket, got %+v", lateCancel)
	}

	// 4c: Old epoch rejected after epoch advance!
	tr3, _ := m.Step(evStartNonIdemp(7, 1400, "job-epoch"), nil)
	tkt3 := tr3.Requests[0].TicketID
	_, _ = m.Step(eval.AdmittedEvent{Seq: 8, Kind: eval.EventAdvanceEpoch, TimestampMS: 1500}, nil)
	if m.Epoch() != 2 {
		t.Fatalf("expected epoch 2, got %d", m.Epoch())
	}
	staleEv, _ := m.Step(eval.AdmittedEvent{Seq: 9, Kind: eval.EventEffectResult, TimestampMS: 1550, Epoch: 1, TicketID: tkt3, Payload: eval.StringVal("rcpt-stale")}, nil)
	if staleEv.Accepted || staleEv.Rejection == nil || staleEv.Rejection.Reason != eval.RejectStaleEpoch {
		t.Fatalf("expected RejectStaleEpoch, got %+v", staleEv)
	}
	if staleEv.Rejection.ExpectedEpoch != 2 || staleEv.Rejection.GotEpoch != 1 {
		t.Fatalf("expected epoch diff 2 vs 1, got %+v", staleEv.Rejection)
	}
}

func TestP2FailureWindow5_PinMismatchAndExplicitMigration(t *testing.T) {
	progV1 := buildP2DispatchMachine("1", 100)
	progV1BodyEdit := buildP2DispatchMachine("1", 999) // interface-compatible body edit changes PlanDigest!
	progV2 := buildP2DispatchMachine("2", 100)

	m1, err := eval.Init(progV1, eval.StringVal("pending"), &eval.MachineOptions{
		Capabilities: map[string]bool{"dispatch:write": true},
	})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	_, _ = m1.Step(evStartNonIdemp(1, 1000, "job-pin"), nil)
	cp, err := m1.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}

	// InterfaceDigest matches between progV1 and progV1BodyEdit, but PlanDigest differs -> MUST reject!
	if ir.ComputeInterfaceDigest(progV1) != ir.ComputeInterfaceDigest(progV1BodyEdit) {
		t.Fatal("sanity: body-only edit should preserve InterfaceDigest")
	}
	if _, err := eval.Restore(progV1BodyEdit, cp, nil); err == nil {
		t.Fatal("expected ErrPinMismatch on body-only PlanDigest edit")
	} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrPinMismatch {
		t.Fatalf("want ErrPinMismatch, got %s (%v)", code, err)
	}

	// Tampered checkpoint state rejected!
	tampered := cp.Clone()
	tampered.Epoch = 999
	if _, err := eval.Restore(progV1, tampered, nil); err == nil {
		t.Fatal("expected ErrCheckpointInvalid on tampered checkpoint")
	}

	// Stripped digest rejected!
	stripped := cp.Clone()
	stripped.CheckpointDigest = ""
	if _, err := eval.Restore(progV1, stripped, nil); err == nil {
		t.Fatal("expected ErrCheckpointInvalid on stripped CheckpointDigest")
	}

	// Schema v1 -> v2 rejected without migration, rejected with unlisted migration, SUCCEEDS with explicit allowed migration!
	if _, err := eval.Restore(progV2, cp, nil); err == nil {
		t.Fatal("expected ErrPinMismatch on schema v1->v2 without migration")
	}
	if _, err := eval.Restore(progV2, cp, &eval.MachineOptions{
		Migration: &eval.CheckpointMigration{ID: "unapproved_mig", Migrate: func(c eval.Checkpoint, _ *ir.Program) (eval.Checkpoint, error) { return c, nil }},
	}); err == nil {
		t.Fatal("expected ErrPinMismatch for migration not in AllowedMigrations")
	}
	migrated, err := eval.Restore(progV2, cp, &eval.MachineOptions{
		Capabilities: map[string]bool{"dispatch:write": true},
		Migration: &eval.CheckpointMigration{
			ID: "v1_to_v2",
			Migrate: func(c eval.Checkpoint, _ *ir.Program) (eval.Checkpoint, error) {
				return c, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("expected allowed migration v1_to_v2 to succeed, got %v", err)
	}
	if migrated.VersionPins().SchemaVersion != "2" {
		t.Fatalf("expected upgraded schema version 2, got %+v", migrated.VersionPins())
	}
}

func TestP2DeterministicOfflineReplayAndMismatchDetection(t *testing.T) {
	prog := buildP2DispatchMachine("1", 42)
	caps := map[string]bool{"dispatch:write": true, "notify:send": true}
	m, err := eval.Init(prog, eval.StringVal("pending"), &eval.MachineOptions{Capabilities: caps})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	initCP, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}

	// Drive live machine and collect exact event stream.
	events := []eval.AdmittedEvent{
		evStartNonIdemp(1, 1000, "job-replay"),
	}
	tr1, _ := m.Step(events[0], nil)
	tkt1 := tr1.Requests[0].TicketID
	events = append(events,
		eval.AdmittedEvent{Seq: 2, Kind: eval.EventDispatchConfirmed, TimestampMS: 1050, TicketID: tkt1},
		eval.AdmittedEvent{Seq: 3, Kind: eval.EventEffectResult, TimestampMS: 1200, Epoch: 1, TicketID: tkt1, Payload: eval.StringVal("rcpt-final")},
		// Duplicate result should be identically rejected during offline replay!
		eval.AdmittedEvent{Seq: 4, Kind: eval.EventEffectResult, TimestampMS: 1250, Epoch: 1, TicketID: tkt1, Payload: eval.StringVal("rcpt-dup")},
	)
	for _, ev := range events[1:] {
		if _, err := m.Step(ev, nil); err != nil {
			t.Fatalf("live Step failed: %v", err)
		}
	}
	liveFinalCP, _ := m.Checkpoint()

	// Replay strictly offline (zero executor) twice and assert bit-for-bit identical traces & final checkpoint!
	trace1, mm1, err := eval.Replay(prog, initCP, events, &eval.ReplayOptions{Capabilities: caps})
	if err != nil || mm1 != nil {
		t.Fatalf("Replay 1 failed: mm=%v err=%v", mm1, err)
	}
	if trace1.FinalCheckpoint.CheckpointDigest != liveFinalCP.CheckpointDigest {
		t.Fatalf("replay final checkpoint digest mismatch: live=%s replay=%s", liveFinalCP.CheckpointDigest, trace1.FinalCheckpoint.CheckpointDigest)
	}
	trace2, mm2, err := eval.Replay(prog, initCP, events, &eval.ReplayOptions{Capabilities: caps, ExpectedTrace: trace1})
	if err != nil || mm2 != nil || trace1.TraceDigest != trace2.TraceDigest {
		t.Fatalf("second replay diverged: mm=%v err=%v", mm2, err)
	}

	// Inject a subtle divergence at step 2 into ExpectedTrace -> Replay must catch exact step & field!
	corrupted := *trace1
	corrupted.Entries = append([]eval.TraceEntry(nil), trace1.Entries...)
	corrupted.Entries[2].Transition.StateDigest = "0000000000000000"
	_, mm3, err := eval.Replay(prog, initCP, events, &eval.ReplayOptions{Capabilities: caps, ExpectedTrace: &corrupted})
	if err != nil {
		t.Fatalf("unexpected error on expected mismatch: %v", err)
	}
	if mm3 == nil || mm3.StepIndex != 2 || mm3.Field != "state_digest" {
		t.Fatalf("expected mismatch at step 2 state_digest, got %+v", mm3)
	}
}
