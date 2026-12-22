package nexumbridge

import (
	"errors"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func minimalTestProgram(t *testing.T) (*ir.Program, eval.Checkpoint, eval.Value, []eval.AdmittedEvent) {
	t.Helper()
	sp := ir.Span{File: "rej.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 5}}
	prog := ir.NewProgram("rej_bridge")
	prog.Source = ir.NewSourceFile("rej.fari", []byte("fari 5\nexport application rej_bridge\n"))
	stT := ir.TRecord("", ir.FieldDecl{Name: "count", Type: ir.TUInt64(), Span: sp})
	evT := ir.TChoice("", ir.VariantDecl{Name: "Tick", Tag: 1, Span: sp})
	prog.Types = []ir.TypeDecl{
		{Name: "St", Export: true, Body: stT, Span: sp},
		{Name: "Ev", Export: true, Body: evT, Span: sp},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name: "init_sm", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TUInt64(), Span: sp}},
			Return: ir.TNamed("St"),
			Body: &ir.Expr{
				Kind: ir.ExprRecord, TypeName: "St", Type: ir.TNamed("St"),
				Fields: []ir.FieldInit{{Name: "count", Value: ir.EVar("n", ir.TUInt64(), sp), Span: sp}},
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name: "step_sm", Export: true,
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TNamed("St"), Span: sp},
				{Name: "ev", Type: ir.TNamed("Ev"), Span: sp},
			},
			Return: ir.TTuple(ir.TNamed("St"), ir.TUInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("Ev"), sp), Type: ir.TTuple(ir.TNamed("St"), ir.TUInt64()),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Tick", Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprTuple,
							Args: []*ir.Expr{
								ir.EVar("st", ir.TNamed("St"), sp),
								ir.EUInt(1, ir.TUInt64(), sp),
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
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_sm", StepFn: "step_sm",
		InputType: ir.TUInt64(), StateType: ir.TNamed("St"), EventType: ir.TNamed("Ev"), ReplyType: ir.TUInt64(),
		Budget:     ir.BudgetSpec{MaxSteps: 64, MaxAllocBytes: 1 << 16, MaxCalls: 8, MaxPendingTickets: 4, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TNamed("St"), PendingTicketsBound: 4, EventType: ir.TNamed("Ev"), RequireExactPins: true, Span: sp},
		Span:       sp,
	}
	initIn := eval.UInt64Val(7)
	m, err := eval.Init(prog, initIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	cp, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	ev1 := eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 100, Payload: eval.ChoiceVal("Ev", "Tick", 1)}
	evDup := eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, TimestampMS: 200, Payload: eval.ChoiceVal("Ev", "Tick", 1)}
	return prog, cp, initIn, []eval.AdmittedEvent{ev1, evDup}
}

func TestTamperedRejectionMetadataAndForgedAuthoritativeTerminalRejected(t *testing.T) {
	prog, cp, initIn, evs := minimalTestProgram(t)
	b, _, err := BuildReplayEvidenceBundle(prog, cp, evs, BuildOptions{
		MethodPolicyDigest: "policy-rej",
		InitialInput:       &initIn,
	})
	if err != nil {
		t.Fatal(err)
	}
	if b.Events[1].Accepted || b.Events[1].RejectionCode == "" {
		t.Fatalf("expected step 1 rejection metadata, got %+v", b.Events[1])
	}
	priv := &PrivateReplayInputs{Program: prog, InitialCheckpoint: &cp, InitialInput: &initIn, Events: evs}

	// Recompute BundleDigest after tampering RejectionCode and RejectionReason independently.
	tamperCode := *b
	tamperCode.Events = append([]RedactedEventRecord(nil), b.Events...)
	tamperCode.Events[1].RejectionCode = "FORGED-CODE"
	tamperCode.BundleDigest = computeBundleDigest(&tamperCode)
	if res, err := VerifyOfflineReplay(&tamperCode, priv, false); err == nil || res.Status != StatusRejected || !errors.Is(err, ErrTraceMismatch) {
		t.Fatalf("tampered RejectionCode must fail with ErrTraceMismatch, got status=%s err=%v", res.Status, err)
	}

	tamperReason := *b
	tamperReason.Events = append([]RedactedEventRecord(nil), b.Events...)
	tamperReason.Events[1].RejectionReason = "forged_reason"
	tamperReason.BundleDigest = computeBundleDigest(&tamperReason)
	if res, err := VerifyOfflineReplay(&tamperReason, priv, false); err == nil || res.Status != StatusRejected || !errors.Is(err, ErrTraceMismatch) {
		t.Fatalf("tampered RejectionReason must fail with ErrTraceMismatch, got status=%s err=%v", res.Status, err)
	}

	// Forged AuthoritativeTerminal=true with recomputed BundleDigest on rejected final step must fail even when requireTerminal=false.
	forgedAuth := *b
	forgedAuth.Terminal.AuthoritativeTerminal = true
	forgedAuth.BundleDigest = computeBundleDigest(&forgedAuth)
	if err := VerifyEvidenceStructure(&forgedAuth); err == nil || !errors.Is(err, ErrProvisionalNotAuthorized) {
		t.Fatalf("VerifyEvidenceStructure must reject forged AuthoritativeTerminal, got %v", err)
	}
	if res, err := VerifyOfflineReplay(&forgedAuth, priv, false); err == nil || res.Status != StatusRejected || !errors.Is(err, ErrProvisionalNotAuthorized) {
		t.Fatalf("VerifyOfflineReplay must reject forged AuthoritativeTerminal, got status=%s err=%v", res.Status, err)
	}
}
