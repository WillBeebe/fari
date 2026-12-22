package nexumbridge_test

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/nexumbridge"
	"github.com/WillBeebe/nexum/v3/consequence"
	"github.com/WillBeebe/nexum/v3/nex"
)

func testSpan(file string, line, col int) ir.Span {
	return ir.Span{
		File:  file,
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 8, Line: line, Col: col + 8},
	}
}

func TestCoreFari5AppHasZeroNexumImports(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	fari5Root := filepath.Clean(filepath.Join(filepath.Dir(thisFile), ".."))

	entries, err := filepath.Glob(filepath.Join(fari5Root, "*"))
	if err != nil {
		t.Fatalf("Glob(%s): %v", fari5Root, err)
	}
	fset := token.NewFileSet()
	checkedPkgs := 0
	for _, pkgDir := range entries {
		pkg := filepath.Base(pkgDir)
		if pkg == "nexumbridge" || strings.HasPrefix(pkg, ".") {
			continue
		}
		parsedCount := 0
		err := filepath.WalkDir(pkgDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "testdata" || (len(d.Name()) > 1 && strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			af, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", path, err)
			}
			parsedCount++
			for _, imp := range af.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(impPath, "github.com/WillBeebe/nexum") {
					t.Fatalf("core package %s file %s imports forbidden nexum package %q", pkg, path, impPath)
				}
				if strings.HasPrefix(impPath, "github.com/WillBeebe/fari/wire/fari5app/nexumbridge") {
					t.Fatalf("core package %s file %s imports nexumbridge %q", pkg, path, impPath)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("WalkDir(%s): %v", pkgDir, err)
		}
		if parsedCount > 0 {
			checkedPkgs++
		}
	}
	if checkedPkgs < 14 {
		t.Fatalf("expected >= 14 sibling packages under wire/fari5app checked, got %d", checkedPkgs)
	}
}

func buildBridgeDispatchProgram(srcText string, bodyTag int64) *ir.Program {
	sp := testSpan("dispatch.fari", 1, 1)
	prog := ir.NewProgram("dispatch_bridge")
	prog.Source = ir.NewSourceFile("dispatch.fari", []byte(srcText))
	prog.Metadata = map[string]string{"schema_version": "1"}
	prog.Imports = []ir.ImportPin{
		{Module: "stdlib_core", InterfaceDigest: nex.Hash("stdlib_core_iface"), SourceDigest: nex.Hash("stdlib_core_src"), Span: sp},
		{Module: "auth_policy", InterfaceDigest: nex.Hash("auth_policy_iface"), SourceDigest: nex.Hash("auth_policy_src"), Span: sp},
	}

	stateT := ir.TRecord("",
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(0, 64), Span: sp},
		ir.FieldDecl{Name: "attempts", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "last_receipt", Type: ir.TUtf8(0, 64), Span: sp},
	)
	eventT := ir.TChoice("",
		ir.VariantDecl{Name: "StartJob", Tag: 1, Fields: []ir.FieldDecl{{Name: "job", Type: ir.TUtf8(1, 64), Span: sp}}, Span: sp},
		ir.VariantDecl{Name: "MarkDone", Tag: 2, Fields: []ir.FieldDecl{{Name: "receipt", Type: ir.TUtf8(0, 64), Span: sp}}, Span: sp},
	)
	prog.Types = []ir.TypeDecl{
		{Name: "DispatchState", Export: true, Body: stateT, Span: sp},
		{Name: "DispatchEvent", Export: true, Body: eventT, Span: sp},
	}
	prog.Effects = []ir.EffectDecl{
		{
			Name: "dispatch_job", Kind: ir.EffExternal,
			RequestType: ir.TUtf8(1, 64), ResultType: ir.TUtf8(1, 64),
			RequiredCapability: "dispatch:write",
			MaxCalls:           8, MaxRequestBytes: 256, MaxResultBytes: 256, DeadlineMS: 5000,
			Delivery: ir.DeliveryAtMostOnce, Idempotent: false, Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name: "private_tag", Export: false, Return: ir.TInt64(),
			Body: ir.EInt(bodyTag, ir.TInt64(), sp), Span: sp,
		},
		{
			Name: "init_sm", Export: true,
			Params: []ir.ParamDecl{{Name: "seed", Type: ir.TUtf8(1, 64), Span: sp}},
			Return: ir.TNamed("DispatchState"),
			Body: &ir.Expr{
				Kind: ir.ExprRecord, TypeName: "DispatchState", Type: ir.TNamed("DispatchState"),
				Fields: []ir.FieldInit{
					{Name: "status", Value: ir.EVar("seed", ir.TUtf8(1, 64), sp), Span: sp},
					{Name: "attempts", Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp},
					{Name: "last_receipt", Value: ir.EStr("", 64, sp), Span: sp},
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "step_sm", Export: true, Effects: ir.NewEffectRow("dispatch_job"),
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TNamed("DispatchState"), Span: sp},
				{Name: "ev", Type: ir.TNamed("DispatchEvent"), Span: sp},
			},
			Return: ir.TTuple(ir.TNamed("DispatchState"), ir.TUtf8(0, 64)),
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("DispatchEvent"), sp), Type: ir.TTuple(ir.TNamed("DispatchState"), ir.TUtf8(0, 64)),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "StartJob", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "job", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{{
								Kind: ir.StmtExpr,
								Expr: &ir.Expr{
									Kind: ir.ExprPerform, Effect: "dispatch_job", Value: ir.EVar("job", ir.TUtf8(1, 64), sp),
									ContinuationID: "cont_dispatch", LiveCaptures: []string{"st"}, Span: sp,
								},
								Span: sp,
							}},
							Body: &ir.Expr{
								Kind: ir.ExprTuple,
								Args: []*ir.Expr{
									{
										Kind: ir.ExprRecordUpdate, Target: ir.EVar("st", ir.TNamed("DispatchState"), sp), Type: ir.TNamed("DispatchState"),
										Fields: []ir.FieldInit{
											{Name: "status", Value: ir.EStr("dispatched", 64, sp), Span: sp},
											{Name: "attempts", Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("DispatchState"), sp), Field: "attempts", Type: ir.TUInt64(), Span: sp}, ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp), Span: sp},
										},
										Span: sp,
									},
									ir.EStr("dispatched", 64, sp),
								},
								Span: sp,
							},
							Span: sp,
						},
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "MarkDone", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "rcpt", Span: sp}}, Span: sp},
						Body: &ir.Expr{
							Kind: ir.ExprTuple,
							Args: []*ir.Expr{
								{
									Kind: ir.ExprRecordUpdate, Target: ir.EVar("st", ir.TNamed("DispatchState"), sp), Type: ir.TNamed("DispatchState"),
									Fields: []ir.FieldInit{
										{Name: "status", Value: ir.EStr("done", 64, sp), Span: sp},
										{Name: "last_receipt", Value: ir.EVar("rcpt", ir.TUtf8(0, 64), sp), Span: sp},
									},
									Span: sp,
								},
								ir.EVar("rcpt", ir.TUtf8(0, 64), sp),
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
		InputType: ir.TUtf8(1, 64), StateType: ir.TNamed("DispatchState"), EventType: ir.TNamed("DispatchEvent"), ReplyType: ir.TUtf8(0, 64),
		Budget:     ir.BudgetSpec{MaxSteps: 4096, MaxAllocBytes: 1 << 20, MaxCalls: 16, MaxPendingTickets: 8, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TNamed("DispatchState"), PendingTicketsBound: 8, EventType: ir.TNamed("DispatchEvent"), RequireExactPins: true, Span: sp},
		Continuations: []ir.ContinuationDecl{{
			ID: "cont_dispatch", Name: "cont_dispatch", PendingEffect: "dispatch_job",
			ResumeParam: "receipt", ResumeType: ir.TUtf8(1, 64),
			LiveCaptures: []ir.FieldDecl{{Name: "st", Type: ir.TNamed("DispatchState"), Span: sp}},
			Body: &ir.Expr{
				Kind: ir.ExprRecordUpdate, Target: ir.EVar("st", ir.TNamed("DispatchState"), sp), Type: ir.TNamed("DispatchState"),
				Fields: []ir.FieldInit{
					{Name: "status", Value: ir.EStr("settled", 64, sp), Span: sp},
					{Name: "last_receipt", Value: ir.EVar("receipt", ir.TUtf8(1, 64), sp), Span: sp},
				},
				Span: sp,
			},
			Span: sp,
		}},
		Span: sp,
	}
	return prog
}

func recordSampleDispatchRun(t *testing.T, prog *ir.Program) (eval.Checkpoint, eval.Value, []eval.AdmittedEvent) {
	t.Helper()
	secretInit := eval.StringVal("TOPSECRET_TOKEN_ALPHA")
	capsMap := map[string]bool{"dispatch:write": true}
	m, err := eval.Init(prog, secretInit, &eval.MachineOptions{Capabilities: capsMap})
	if err != nil {
		t.Fatalf("eval.Init: %v", err)
	}
	initCP, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("init Checkpoint: %v", err)
	}

	ev1 := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("DispatchEvent", "StartJob", 1, eval.NamedValue{Name: "job", Value: eval.StringVal("SECRET_PAYLOAD_BETA")}),
	}
	tr1, err := m.Step(ev1, nil)
	if err != nil || !tr1.Accepted || len(tr1.Requests) != 1 {
		t.Fatalf("Step 1 failed: tr=%+v err=%v", tr1, err)
	}
	ev2 := eval.AdmittedEvent{Seq: 2, Kind: eval.EventDispatchConfirmed, TimestampMS: 1100, TicketID: tr1.Requests[0].TicketID}
	if tr2, err := m.Step(ev2, nil); err != nil || !tr2.Accepted {
		t.Fatalf("Step 2 failed: tr=%+v err=%v", tr2, err)
	}
	ev3 := eval.AdmittedEvent{
		Seq: 3, Kind: eval.EventInput, TimestampMS: 1200,
		Payload: eval.ChoiceVal("DispatchEvent", "MarkDone", 2, eval.NamedValue{Name: "receipt", Value: eval.StringVal("SECRET_RECEIPT_GAMMA")}),
	}
	if tr3, err := m.Step(ev3, nil); err != nil || !tr3.Accepted {
		t.Fatalf("Step 3 failed: tr=%+v err=%v", tr3, err)
	}
	return initCP, secretInit, []eval.AdmittedEvent{ev1, ev2, ev3}
}

func TestN1ReplayEvidenceRedactionOfflineVerifyAndIdentity(t *testing.T) {
	const srcText = "fari 5\nexport application dispatch_bridge\n"
	prog := buildBridgeDispatchProgram(srcText, 10)
	initCP, secretInit, events := recordSampleDispatchRun(t, prog)

	capsMap := map[string]bool{"dispatch:write": true}
	policyDig := nex.Hash("n1-policy-v1")
	bundle, trace, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretInit,
		ControlledInputRef: "controlled://vault/case-42",
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle: %v", err)
	}
	if bundle.Schema != nexumbridge.ReplayEvidenceSchema {
		t.Fatalf("schema got %q, want %q", bundle.Schema, nexumbridge.ReplayEvidenceSchema)
	}
	if len(bundle.Dependencies) != 2 || bundle.Dependencies[0].Module != "auth_policy" || bundle.Dependencies[1].Module != "stdlib_core" {
		t.Fatalf("expected sorted dependency pins, got %+v", bundle.Dependencies)
	}
	if len(bundle.Terminal.PendingEffects) != 1 || bundle.Terminal.PendingEffects[0].Status != eval.TicketDispatched {
		t.Fatalf("expected 1 dispatched pending effect summary, got %+v", bundle.Terminal.PendingEffects)
	}

	rawJSON, err := bundle.MarshalCanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	// Privacy/redaction: private inputs and payloads MUST NEVER appear raw in public receipts.
	for _, secret := range []string{"TOPSECRET_TOKEN_ALPHA", "SECRET_PAYLOAD_BETA", "SECRET_RECEIPT_GAMMA"} {
		if bytes.Contains(rawJSON, []byte(secret)) {
			t.Fatalf("public replay evidence JSON leaked raw secret %q", secret)
		}
	}

	priv := &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &initCP,
		InitialInput:      &secretInit,
		Events:            events,
		ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
	}
	res, err := nexumbridge.VerifyOfflineReplay(bundle, priv, true)
	if err != nil || res.Status != nexumbridge.StatusVerified {
		t.Fatalf("VerifyOfflineReplay failed: res=%+v err=%v", res, err)
	}
	if res.ComputedTrace.TraceDigest != trace.TraceDigest {
		t.Fatalf("recomputed trace digest mismatch")
	}

	// Missing input MUST yield StatusUnverified, NEVER StatusVerified.
	missingCases := []struct {
		name string
		mod  func() *nexumbridge.PrivateReplayInputs
	}{
		{"nil_private_inputs", func() *nexumbridge.PrivateReplayInputs { return nil }},
		{"missing_program", func() *nexumbridge.PrivateReplayInputs {
			return &nexumbridge.PrivateReplayInputs{InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events}
		}},
		{"missing_initial_checkpoint", func() *nexumbridge.PrivateReplayInputs {
			return &nexumbridge.PrivateReplayInputs{Program: prog, InitialInput: &secretInit, Events: events}
		}},
		{"missing_initial_input", func() *nexumbridge.PrivateReplayInputs {
			return &nexumbridge.PrivateReplayInputs{Program: prog, InitialCheckpoint: &initCP, Events: events}
		}},
		{"missing_event", func() *nexumbridge.PrivateReplayInputs {
			return &nexumbridge.PrivateReplayInputs{Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events[:2]}
		}},
		{"missing_event_payload", func() *nexumbridge.PrivateReplayInputs {
			evs := append([]eval.AdmittedEvent(nil), events...)
			evs[0].Payload = eval.Value{}
			return &nexumbridge.PrivateReplayInputs{Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: evs}
		}},
	}
	for _, mc := range missingCases {
		r, err := nexumbridge.VerifyOfflineReplay(bundle, mc.mod(), true)
		if err == nil || !errors.Is(err, nexumbridge.ErrMissingInput) || r.Status != nexumbridge.StatusUnverified {
			t.Fatalf("%s: expected StatusUnverified+ErrMissingInput, got status=%s err=%v", mc.name, r.Status, err)
		}
	}

	// Interface-compatible body edit (private_tag 10 -> 99): InterfaceDigest unchanged, PlanDigest & ExecutionIdentity MUST change!
	progBodyEdit := buildBridgeDispatchProgram(srcText, 99)
	if ir.ComputeInterfaceDigest(progBodyEdit) != ir.ComputeInterfaceDigest(prog) {
		t.Fatal("private function body edit should preserve InterfaceDigest")
	}
	if ir.ComputePlanDigest(progBodyEdit) == ir.ComputePlanDigest(prog) {
		t.Fatal("private function body edit must change PlanDigest")
	}
	editedID := nexumbridge.ComputeExecutionIdentity(progBodyEdit, eval.ComputeVersionPins(progBodyEdit), progBodyEdit.Imports, initCP.State.Digest())
	if editedID == bundle.ExecutionIdentity {
		t.Fatal("interface-compatible body edit must change ExecutionIdentity")
	}
	privEdited := *priv
	privEdited.Program = progBodyEdit
	rEdit, err := nexumbridge.VerifyOfflineReplay(bundle, &privEdited, true)
	if err == nil || rEdit.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrPinMismatch) {
		t.Fatalf("body edit verification expected StatusRejected+ErrPinMismatch, got status=%s err=%v", rEdit.Status, err)
	}

	// Natural eval.ReplyProvisional outcome (stopping at EventDispatchConfirmed before MarkDone) MUST NOT authorize terminal!
	provBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events[:2], nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretInit,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	})
	if err != nil {
		t.Fatal(err)
	}
	if provBundle.Terminal.FinalReplyKind != eval.ReplyProvisional || provBundle.Terminal.AuthoritativeTerminal {
		t.Fatalf("expected natural provisional reply before terminal completion, got %+v", provBundle.Terminal)
	}
	privProv := *priv
	privProv.Events = events[:2]
	rProv, err := nexumbridge.VerifyOfflineReplay(provBundle, &privProv, true)
	if err == nil || rProv.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrProvisionalNotAuthorized) {
		t.Fatalf("provisional bundle must not authorize, got status=%s err=%v", rProv.Status, err)
	}
}

func makeSettledHandoffFixture(
	t *testing.T,
	goalID string,
	nonce string,
	criteriaHash string,
	acceptanceHash string,
	methodHash string,
	slot string,
	proofBytes []byte,
	accepted bool,
	generation uint64,
) (nex.TaskHandoffV3, nex.TaskHandoffV3Pins, nex.Identity, nex.Public, nex.Public) {
	t.Helper()
	owner, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	worker, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	witness, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	ownerPub, _ := owner.Public()
	workerPub, _ := worker.Public()
	witnessPub, _ := witness.Public()

	task := nex.TaskSpec{
		GoalID: goalID, Nonce: nonce, Purpose: "N2 verified replay handoff", Scope: "fari5app/nexumbridge",
		SpecificationHash: nex.Hash("fari5-spec"), AcceptanceHash: acceptanceHash,
		FailurePolicyHash: nex.Hash("fail-policy"), Authority: ownerPub,
		Outputs: []string{"evidence"}, FailureOutputs: []string{"failure"},
	}
	protoID := "fari5-n2-" + nex.Hash(goalID + nonce + methodHash)[:12]
	spec := nex.ProtocolSpecV3{
		Version:      nex.ProtocolVersionV3,
		ProtocolID:   protoID,
		Purpose:      task.Purpose,
		Participants: []nex.Public{ownerPub, workerPub, witnessPub},
		Stages: []nex.StageSpec{{
			ID: "execute", Entry: true, Terminal: true, Kind: nex.StageKindWork,
			AllowedWorkers: []string{workerPub.ID()}, AllowedWitnesses: []string{witnessPub.ID()},
			Quorum: &nex.WitnessQuorum{RequiredM: 1, TotalN: 1, RequiredFamilies: 1},
		}},
		ReviewPolicy: nex.GradedReviewPolicy{BlockOnCritical: true, MaxAllowedMajor: 1, MinAverageScore: 0.50},
	}
	specDigest, err := spec.Digest()
	if err != nil {
		t.Fatal(err)
	}
	storeKey := make([]byte, 32)
	_, _ = rand.Read(storeKey)
	store, err := nex.OpenProtocolV3Store(filepath.Join(t.TempDir(), "proto"), storeKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(spec); err != nil {
		t.Fatal(err)
	}

	reportDig := nex.Hash(protoID + ":report")
	report, err := nex.SignStageReport(worker, nex.StageReport{
		ProtocolID: protoID, SpecDigest: specDigest, StageID: "execute", WorkerID: workerPub.ID(),
		ModelFamily: "gemini", Digest: reportDig, Summary: "fari5 replay report", SubmittedAt: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	chal, err := nex.ComputeReviewChallengeDigest(spec, "execute", report.Digest)
	if err != nil {
		t.Fatal(err)
	}
	sev := nex.SeverityAdvisory
	score := 0.95
	approve := accepted
	status := nex.QuorumAccepted
	if !accepted {
		sev = nex.SeverityCritical
		score = 0.20
		status = nex.QuorumRejected
	}
	rev, err := nex.SignGradedReview(witness, nex.GradedReview{
		ProtocolID: protoID, StageID: "execute", TargetDigest: report.Digest, ReviewerID: witnessPub.ID(),
		ModelFamily: "anthropic", Severity: sev, Approve: approve, Score: score,
		Assessment: "independent verification", ChallengeDigest: chal,
	})
	if err != nil {
		t.Fatal(err)
	}
	transcript := nex.ProtocolV3Transcript{
		ProtocolID: protoID,
		Stages:     []nex.StageExecution{{StageID: "execute", Status: status, Report: &report, Reviews: []nex.GradedReview{rev}}},
	}
	if _, err := store.RecordTranscript(protoID, transcript, nil, nex.TrustedSoDContextV3{}); err != nil {
		t.Fatal(err)
	}
	tDig, err := nex.ComputeProtocolV3TranscriptDigest(spec, transcript)
	if err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(proofBytes)
	ref := nex.ArtifactRef{Digest: hex.EncodeToString(sum[:]), Size: uint64(len(proofBytes)), MediaType: "application/json"}
	tb := nex.TaskTerminalBindingV3{
		GoalID: goalID, TaskID: task.ID(), AuthorityID: ownerPub.ID(), WorkerID: workerPub.ID(),
		ProtocolID: protoID, SpecDigest: specDigest, TranscriptDigest: tDig,
		Generation: generation, FinalizedAtHeight: 12, SelectedStageID: "execute",
		SelectedReportDigest: report.Digest, ReasonHash: nex.Hash("settled"),
	}
	if accepted {
		tb.Outcome = nex.TaskAccepted
		tb.ProtocolPhase = "complete"
		tb.ResolutionOutcome = "accept"
		tb.WorkOutcome = nex.WorkCompleted
		tb.Disposition = nex.DispositionContinue
		tb.Artifacts = []nex.TaskArtifact{{Slot: slot, Digest: ref.Digest}}
		tb.Manifest = &nex.EvidenceManifest{MethodHash: methodHash, Outputs: []nex.NamedArtifact{{Name: slot, Ref: ref}}}
	} else {
		tb.Outcome = nex.TaskRejected
		tb.ProtocolPhase = "complete"
		tb.ResolutionOutcome = "reject"
		tb.WorkOutcome = nex.WorkRejected
		tb.Disposition = nex.DispositionRetry
		failRef := nex.ArtifactRef{Digest: nex.Hash("rejected"), Size: 8, MediaType: "text/plain"}
		tb.Artifacts = []nex.TaskArtifact{{Slot: "failure", Digest: failRef.Digest}}
		tb.Manifest = &nex.EvidenceManifest{MethodHash: methodHash, Outputs: []nex.NamedArtifact{{Name: "failure", Ref: failRef}}}
	}
	signedTerm, err := nex.SignTaskTerminalBindingV3(owner, tb)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Finalize(protoID, ownerPub, signedTerm, nil, nex.TrustedSoDContextV3{}); err != nil {
		t.Fatal(err)
	}
	claim, err := nex.SignTaskClaimV3(owner, nex.TaskClaimV3{
		GoalID: goalID, TaskID: task.ID(), AuthorityID: ownerPub.ID(), WorkerID: workerPub.ID(),
		RequestID: "req-" + nonce, ProtocolID: protoID, SpecDigest: specDigest,
		ExpectedGeneration: generation - 1, Generation: generation, LeaseUntilHeight: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	handoff, err := nex.BuildTaskHandoffV3(task, claim, spec, transcript, signedTerm, nil, nex.TrustedSoDContextV3{})
	if err != nil {
		t.Fatal(err)
	}
	pins := nex.TaskHandoffV3Pins{
		ExpectedTaskID:     task.ID(),
		ExpectedResultHash: nex.Hash(handoff.Result),
		ExpectedGoalID:     goalID,
		ExpectedAuthority:  ownerPub.ID(),
		ExpectedSpecDigest: specDigest,
		MinGeneration:      generation,
	}
	return handoff, pins, owner, ownerPub, workerPub
}

func TestN2NexumRequiredMethodAndConsequenceTamperMatrix(t *testing.T) {
	prog := buildBridgeDispatchProgram("fari 5\nexport application dispatch_bridge\n", 10)
	initCP, secretInit, events := recordSampleDispatchRun(t, prog)
	capsMap := map[string]bool{"dispatch:write": true}

	policyDig := nex.Hash("n2-method-policy")
	criteriaHash := nex.Hash("n2-acceptance-criteria")
	methodHash := nexumbridge.ComputeMethodHash(policyDig)
	const slot = "evidence"
	acceptanceHash := nexumbridge.ComputeAcceptanceHash(criteriaHash, methodHash, slot)

	bundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretInit,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	})
	if err != nil {
		t.Fatal(err)
	}
	proofJSON, err := bundle.MarshalCanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	priv := &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &initCP,
		InitialInput:      &secretInit,
		Events:            events,
		ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
	}

	goalID := nex.Hash("goal-fari5-n2")
	handoff, pins, owner, _, _ := makeSettledHandoffFixture(
		t, goalID, "n2-ok", criteriaHash, acceptanceHash, methodHash, slot, proofJSON, true, 1,
	)
	expectedHead, err := handoff.Terminal.Digest()
	if err != nil {
		t.Fatal(err)
	}

	// Build a separately signed Consequence ledger (actor + observer independent identities).
	actor, _ := nex.NewIdentity()
	observer, _ := nex.NewIdentity()
	actorPub, _ := actor.Public()
	observerPub, _ := observer.Public()
	cInitial := []byte("init-ledger")
	cKey := make([]byte, 32)
	_, _ = rand.Read(cKey)
	cPolicy := nex.Hash("consequence-policy-v1")
	cSpec := consequence.Spec{Actor: actorPub, Observer: observerPub, Policy: cPolicy, Initial: nex.Hash(cInitial)}
	cReduce := func(before, action, evidence []byte) ([]byte, error) {
		return bytes.Join([][]byte{before, action, evidence}, []byte(":")), nil
	}
	st1, _, err := consequence.Append(cSpec, nil, "", cInitial, cKey, actor, observer, []byte("act1"), []byte("obs1"), cReduce)
	if err != nil {
		t.Fatal(err)
	}
	st2, wantConseqState, err := consequence.Append(cSpec, []consequence.Step{st1}, st1.Outcome.ID(), cInitial, cKey, actor, observer, []byte("act2"), []byte("obs2"), cReduce)
	if err != nil {
		t.Fatal(err)
	}
	cSteps := []consequence.Step{st1, st2}
	cHead := st2.Outcome.ID()

	baseReq := nexumbridge.SettledHandoffRequest{
		Handoff:            handoff,
		Pins:               pins,
		CriteriaHash:       criteriaHash,
		MethodPolicyDigest: policyDig,
		MethodHash:         methodHash,
		Slot:               slot,
		ExpectedHead:       expectedHead,
		ExpectedSpecDigest: pins.ExpectedSpecDigest,
		EvidenceProofJSON:  proofJSON,
		PrivateInputs:      priv,
		RequireTerminal:    true,
		Consequence: &nexumbridge.ConsequenceAudit{
			Enabled:        true,
			Spec:           cSpec,
			ExpectedPolicy: cPolicy,
			Steps:          cSteps,
			TrustedHead:    cHead,
			Initial:        cInitial,
			Key:            cKey,
			Reduce:         cReduce,
		},
	}

	// 1. Happy path succeeds offline with Nexum V3 VerifyRequiredMethod + Fari eval.Replay + consequence.Replay.
	okRes, err := nexumbridge.VerifySettledEvidence(baseReq)
	if err != nil || okRes.Status != nexumbridge.StatusVerified || !okRes.ConsequenceVerified || !bytes.Equal(okRes.ConsequenceState, wantConseqState) {
		t.Fatalf("happy path VerifySettledEvidence failed: res=%+v err=%v", okRes, err)
	}

	// 2. Forged proof semantics whose raw SHA-256 DOES match signed Nexum return:
	// VerifyRequiredMethod passes on proof bytes alone, YET VerifySettledEvidence MUST REJECT!
	t.Run("proof_bytes_match_return_but_corrupted_trace_rejected", func(t *testing.T) {
		forgedBundle := *bundle
		forgedBundle.Terminal.FinalStateDigest = nex.Hash("forged-state")
		forgedBytes, _ := jsonMarshalBundle(t, &forgedBundle) // intentionally wrong BundleDigest too, AND even if recomputed:
		forgedH, forgedPins, _, _, _ := makeSettledHandoffFixture(
			t, goalID, "forged-sem", criteriaHash, acceptanceHash, methodHash, slot, forgedBytes, true, 1,
		)
		if err := nex.VerifyRequiredMethod(forgedH, forgedPins, criteriaHash, methodHash, slot, bytes.NewReader(forgedBytes)); err != nil {
			t.Fatalf("precondition failed: raw VerifyRequiredMethod should pass matching signed proof bytes, got %v", err)
		}
		badReq := baseReq
		badReq.Handoff = forgedH
		badReq.Pins = forgedPins
		badReq.ExpectedHead = ""
		badReq.ExpectedSpecDigest = forgedPins.ExpectedSpecDigest
		badReq.EvidenceProofJSON = forgedBytes
		badReq.Consequence = nil
		if r, err := nexumbridge.VerifySettledEvidence(badReq); err == nil || r.Status != nexumbridge.StatusRejected {
			t.Fatalf("forged proof matching signed bytes must still be rejected by offline replay, got status=%s err=%v", r.Status, err)
		}

		// Even with a freshly sealed valid BundleDigest built from a body-edited program,
		// VerifyRequiredMethod accepts the signed proof bytes yet VerifySettledEvidence rejects against trusted prog.
		progEdited := buildBridgeDispatchProgram("fari 5\nexport application dispatch_bridge\n", 99)
		initCPEdited, secretInitEdited, eventsEdited := recordSampleDispatchRun(t, progEdited)
		edBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(progEdited, initCPEdited, eventsEdited, nexumbridge.BuildOptions{
			MethodPolicyDigest: policyDig,
			InitialInput:       &secretInitEdited,
			ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
		})
		if err != nil {
			t.Fatal(err)
		}
		edBytes, _ := edBundle.MarshalCanonicalJSON()
		edH, edPins, _, _, _ := makeSettledHandoffFixture(
			t, goalID, "body-edit-sem", criteriaHash, acceptanceHash, methodHash, slot, edBytes, true, 1,
		)
		if err := nex.VerifyRequiredMethod(edH, edPins, criteriaHash, methodHash, slot, bytes.NewReader(edBytes)); err != nil {
			t.Fatalf("precondition failed: VerifyRequiredMethod should pass matching signed proof bytes, got %v", err)
		}
		edReq := baseReq
		edReq.Handoff = edH
		edReq.Pins = edPins
		edReq.ExpectedHead = ""
		edReq.ExpectedSpecDigest = edPins.ExpectedSpecDigest
		edReq.EvidenceProofJSON = edBytes
		edReq.Consequence = nil
		if r, err := nexumbridge.VerifySettledEvidence(edReq); err == nil || r.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrPinMismatch) {
			t.Fatalf("body-edited proof matching signed bytes must fail closed against trusted program, got status=%s err=%v", r.Status, err)
		}
	})

	// 3. Tamper & Rejection Vectors: method, policy, subject, generation, output, trace, head, provisional, future settlement cycle.
	t.Run("tampered_method", func(t *testing.T) {
		r1 := baseReq
		r1.MethodHash = nexumbridge.ComputeMethodHash(nex.Hash("other-method-policy"))
		if res, err := nexumbridge.VerifySettledEvidence(r1); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected method tamper rejection, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("tampered_policy", func(t *testing.T) {
		r1 := baseReq
		r1.CriteriaHash = nex.Hash("different-criteria")
		if res, err := nexumbridge.VerifySettledEvidence(r1); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected criteria tamper rejection, got status=%s err=%v", res.Status, err)
		}
		r2 := baseReq
		badAudit := *baseReq.Consequence
		badAudit.ExpectedPolicy = nex.Hash("wrong-consequence-policy")
		r2.Consequence = &badAudit
		if res, err := nexumbridge.VerifySettledEvidence(r2); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected consequence policy mismatch rejection, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("tampered_subject", func(t *testing.T) {
		for _, mod := range []func(*nexumbridge.SettledHandoffRequest){
			func(r *nexumbridge.SettledHandoffRequest) { r.Pins.ExpectedTaskID = nex.Hash("wrong-task") },
			func(r *nexumbridge.SettledHandoffRequest) { r.Pins.ExpectedGoalID = nex.Hash("wrong-goal") },
			func(r *nexumbridge.SettledHandoffRequest) { r.Pins.ExpectedAuthority = nex.Hash("wrong-auth") },
		} {
			r := baseReq
			mod(&r)
			if res, err := nexumbridge.VerifySettledEvidence(r); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrSubjectMismatch) {
				t.Fatalf("expected subject mismatch rejection, got status=%s err=%v", res.Status, err)
			}
		}
	})

	t.Run("tampered_generation", func(t *testing.T) {
		r := baseReq
		r.Pins.MinGeneration = 2
		if res, err := nexumbridge.VerifySettledEvidence(r); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrGenerationMismatch) {
			t.Fatalf("expected generation mismatch rejection, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("tampered_output_and_wrong_slot", func(t *testing.T) {
		rBytes := baseReq
		rBytes.EvidenceProofJSON = append(append([]byte(nil), proofJSON...), ' ')
		if res, err := nexumbridge.VerifySettledEvidence(rBytes); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected trailing-byte output rejection, got status=%s err=%v", res.Status, err)
		}
		rSlot := baseReq
		rSlot.Slot = "other_slot"
		if res, err := nexumbridge.VerifySettledEvidence(rSlot); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected wrong output slot rejection, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("tampered_trace_and_consequence_step", func(t *testing.T) {
		rStep := baseReq
		badSteps := append([]consequence.Step(nil), cSteps...)
		badBox := append([]byte(nil), badSteps[0].ActionBox...)
		badBox[0] ^= 0xff
		badSteps[0].ActionBox = badBox
		badAudit := *baseReq.Consequence
		badAudit.Steps = badSteps
		rStep.Consequence = &badAudit
		if res, err := nexumbridge.VerifySettledEvidence(rStep); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected tampered consequence box rejection, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("tampered_trusted_head", func(t *testing.T) {
		r1 := baseReq
		r1.ExpectedHead = nex.Hash("stale-head")
		if res, err := nexumbridge.VerifySettledEvidence(r1); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrHeadMismatch) {
			t.Fatalf("expected terminal head mismatch rejection, got status=%s err=%v", res.Status, err)
		}
		r2 := baseReq
		staleAudit := *baseReq.Consequence
		staleAudit.TrustedHead = st1.Outcome.ID() // stale prior head with 2 steps supplied!
		r2.Consequence = &staleAudit
		if res, err := nexumbridge.VerifySettledEvidence(r2); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected stale consequence head rejection, got status=%s err=%v", res.Status, err)
		}
		r3 := baseReq
		r3.Pins.ExpectedResultHash = nex.Hash("wrong-result")
		if res, err := nexumbridge.VerifySettledEvidence(r3); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("expected result pin mismatch rejection, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("missing_inputs_give_unverified", func(t *testing.T) {
		r1 := baseReq
		r1.PrivateInputs = nil
		if res, err := nexumbridge.VerifySettledEvidence(r1); err == nil || res.Status != nexumbridge.StatusUnverified {
			t.Fatalf("missing PrivateInputs must yield StatusUnverified, got status=%s err=%v", res.Status, err)
		}
		r2 := baseReq
		missingConseq := *baseReq.Consequence
		missingConseq.Key = nil
		r2.Consequence = &missingConseq
		if res, err := nexumbridge.VerifySettledEvidence(r2); err == nil || res.Status != nexumbridge.StatusUnverified {
			t.Fatalf("missing consequence key must yield StatusUnverified, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("provisional_or_rejected_handoff_never_authorizes", func(t *testing.T) {
		rejH, rejPins, _, _, _ := makeSettledHandoffFixture(
			t, goalID, "n2-rej", criteriaHash, acceptanceHash, methodHash, slot, proofJSON, false, 1,
		)
		rRej := baseReq
		rRej.Handoff = rejH
		rRej.Pins = rejPins
		rRej.ExpectedHead = ""
		rRej.ExpectedSpecDigest = rejPins.ExpectedSpecDigest
		if res, err := nexumbridge.VerifySettledEvidence(rRej); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrProvisionalNotAuthorized) {
			t.Fatalf("rejected task must not authorize, got status=%s err=%v", res.Status, err)
		}

		// Unsigned/unobserved Consequence PendingIntent must not authorize (even without PendingIntentOnly flag).
		intent, err := consequence.Authorize(cSpec, cSteps, cHead, cInitial, cKey, actor, []byte("act3"), cReduce)
		if err != nil {
			t.Fatal(err)
		}
		rIntentHead := baseReq
		headAudit := *baseReq.Consequence
		headAudit.TrustedHead = intent.Action.ID()
		rIntentHead.Consequence = &headAudit
		if res, err := nexumbridge.VerifySettledEvidence(rIntentHead); err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("unobserved consequence intent action ID must not advance trusted head, got status=%s err=%v", res.Status, err)
		}

		rIntent := baseReq
		intentAudit := *baseReq.Consequence
		intentAudit.PendingIntentOnly = true
		rIntent.Consequence = &intentAudit
		if res, err := nexumbridge.VerifySettledEvidence(rIntent); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrProvisionalNotAuthorized) {
			t.Fatalf("pending intent must not authorize, got status=%s err=%v", res.Status, err)
		}

		// Natural eval.ReplyProvisional preview settled into a signed Nexum return MUST NOT authorize with RequireTerminal=true.
		provB, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events[:2], nexumbridge.BuildOptions{
			MethodPolicyDigest: policyDig,
			InitialInput:       &secretInit,
			ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
		})
		if err != nil {
			t.Fatal(err)
		}
		provBytes, _ := provB.MarshalCanonicalJSON()
		provH, provPins, _, _, _ := makeSettledHandoffFixture(
			t, goalID, "n2-prov", criteriaHash, acceptanceHash, methodHash, slot, provBytes, true, 1,
		)
		rProv := baseReq
		rProv.Handoff = provH
		rProv.Pins = provPins
		rProv.ExpectedHead = ""
		rProv.ExpectedSpecDigest = provPins.ExpectedSpecDigest
		rProv.EvidenceProofJSON = provBytes
		rProv.PrivateInputs = &nexumbridge.PrivateReplayInputs{
			Program:           prog,
			InitialCheckpoint: &initCP,
			InitialInput:      &secretInit,
			Events:            events[:2],
			ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
		}
		rProv.Consequence = nil
		if res, err := nexumbridge.VerifySettledEvidence(rProv); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrProvisionalNotAuthorized) {
			t.Fatalf("provisional bundle over signed return must not authorize, got status=%s err=%v", res.Status, err)
		}
		_ = owner
	})

	t.Run("future_settlement_as_own_input_rejected", func(t *testing.T) {
		rSelf := baseReq
		rSelf.MethodPolicyDigest = pins.ExpectedResultHash
		rSelf.MethodHash = nexumbridge.ComputeMethodHash(pins.ExpectedResultHash)
		resSelf, errSelf := nexumbridge.VerifySettledEvidence(rSelf)
		if errSelf == nil || resSelf.Status != nexumbridge.StatusRejected || !errors.Is(errSelf, nexumbridge.ErrFutureSettlementCycle) {
			t.Fatalf("expected ErrFutureSettlementCycle on self-referential policy, got status=%s err=%v", resSelf.Status, errSelf)
		}

		rTerm := baseReq
		rTerm.MethodPolicyDigest = expectedHead
		rTerm.MethodHash = nexumbridge.ComputeMethodHash(expectedHead)
		resTerm, errTerm := nexumbridge.VerifySettledEvidence(rTerm)
		if errTerm == nil || resTerm.Status != nexumbridge.StatusRejected || !errors.Is(errTerm, nexumbridge.ErrFutureSettlementCycle) {
			t.Fatalf("expected ErrFutureSettlementCycle on self-referential terminal head, got status=%s err=%v", resTerm.Status, errTerm)
		}
	})
}

func jsonMarshalBundle(t *testing.T, b *nexumbridge.ReplayEvidenceBundle) ([]byte, error) {
	t.Helper()
	return b.MarshalCanonicalJSON()
}

func buildBridgeFailureProgram(srcText string) *ir.Program {
	sp := testSpan("dispatch_fail.fari", 1, 1)
	prog := ir.NewProgram("dispatch_fail_bridge")
	prog.Source = ir.NewSourceFile("dispatch_fail.fari", []byte(srcText))

	stateT := ir.TRecord("",
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(0, 64), Span: sp},
		ir.FieldDecl{Name: "attempts", Type: ir.TUInt64(), Span: sp},
	)
	eventT := ir.TChoice("",
		ir.VariantDecl{Name: "FailStep", Tag: 1, Fields: []ir.FieldDecl{{Name: "msg", Type: ir.TUtf8(1, 64), Span: sp}}, Span: sp},
	)
	prog.Types = []ir.TypeDecl{
		{Name: "DispatchState", Export: true, Body: stateT, Span: sp},
		{Name: "FailEvent", Export: true, Body: eventT, Span: sp},
	}
	resT := ir.TResult(ir.TTuple(ir.TNamed("DispatchState"), ir.TUtf8(0, 64)), ir.TUtf8(0, 64))
	prog.Functions = []ir.FuncDecl{
		{
			Name: "init_sm", Export: true,
			Params: []ir.ParamDecl{{Name: "seed", Type: ir.TUtf8(1, 64), Span: sp}},
			Return: ir.TNamed("DispatchState"),
			Body: &ir.Expr{
				Kind: ir.ExprRecord, TypeName: "DispatchState", Type: ir.TNamed("DispatchState"),
				Fields: []ir.FieldInit{
					{Name: "status", Value: ir.EVar("seed", ir.TUtf8(1, 64), sp), Span: sp},
					{Name: "attempts", Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp},
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "step_sm", Export: true,
			Params: []ir.ParamDecl{
				{Name: "st", Type: ir.TNamed("DispatchState"), Span: sp},
				{Name: "ev", Type: ir.TNamed("FailEvent"), Span: sp},
			},
			Return: resT,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("FailEvent"), sp), Type: resT,
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "FailStep", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "msg", Span: sp}}, Span: sp},
						Body:    &ir.Expr{Kind: ir.ExprResultErr, Type: resT, Value: ir.EVar("msg", ir.TUtf8(1, 64), sp), Span: sp},
						Span:    sp,
					},
				},
				Span: sp,
			},
			Span: sp,
		},
	}
	prog.StateMachine = &ir.StateMachineSpec{
		InitFn: "init_sm", StepFn: "step_sm",
		InputType: ir.TUtf8(1, 64), StateType: ir.TNamed("DispatchState"), EventType: ir.TNamed("FailEvent"), ReplyType: ir.TUtf8(0, 64),
		Budget:     ir.BudgetSpec{MaxSteps: 4096, MaxAllocBytes: 1 << 20, MaxCalls: 16, MaxPendingTickets: 8, Span: sp},
		Checkpoint: ir.CheckpointSchema{StateType: ir.TNamed("DispatchState"), PendingTicketsBound: 8, EventType: ir.TNamed("FailEvent"), RequireExactPins: true, Span: sp},
		Span:       sp,
	}
	return prog
}

func TestNonTerminalRejectedFailedCancelledBundlesFailClosed(t *testing.T) {
	const srcText = "fari 5\nexport application dispatch_bridge\n"
	prog := buildBridgeDispatchProgram(srcText, 10)
	initCP, secretInit, events := recordSampleDispatchRun(t, prog)
	capsMap := map[string]bool{"dispatch:write": true}
	policyDig := nex.Hash("n2-terminal-gate-policy")
	methodHash := nexumbridge.ComputeMethodHash(policyDig)
	criteriaHash := nex.Hash("n2-terminal-gate-criteria")
	slot := "evidence"
	acceptanceHash := nexumbridge.ComputeAcceptanceHash(criteriaHash, methodHash, slot)
	goalID := nex.Hash("goal-terminal-gate")

	// Prepare a rejected duplicate final step and a cancelled final step from valid prefix events[0].
	mRej, err := eval.Init(prog, secretInit, &eval.MachineOptions{Capabilities: capsMap})
	if err != nil {
		t.Fatal(err)
	}
	trFirst, err := mRej.Step(events[0], nil)
	if err != nil || !trFirst.Accepted || len(trFirst.Requests) != 1 {
		t.Fatalf("step 0 failed: %+v err=%v", trFirst, err)
	}
	evDup := events[0].Clone() // same Seq=1 -> rejected duplicate
	trDup, err := mRej.Step(evDup, nil)
	if err != nil || trDup.Accepted || trDup.Rejection == nil {
		t.Fatalf("expected rejected duplicate transition, got %+v err=%v", trDup, err)
	}
	evCancel := eval.AdmittedEvent{
		Seq:         2,
		Kind:        eval.EventCancelTicket,
		TimestampMS: 1100,
		TicketID:    trFirst.Requests[0].TicketID,
		Reason:      "cancelled_by_operator",
	}

	// Prepare a ReplyFailed trace via StateMachineSpec returning Result Err.
	failProg := buildBridgeFailureProgram("fari 5\nexport application dispatch_fail_bridge\n")
	failInit := eval.StringVal("init")
	mFail, err := eval.Init(failProg, failInit, nil)
	if err != nil {
		t.Fatal(err)
	}
	failCP, err := mFail.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	evFail := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("FailEvent", "FailStep", 1, eval.NamedValue{Name: "msg", Value: eval.StringVal("SECRET_FAIL_PAYLOAD")}),
	}
	trFail, err := mFail.Step(evFail, nil)
	if err != nil || !trFail.Accepted || trFail.Reply.Kind != eval.ReplyFailed {
		t.Fatalf("expected ReplyFailed transition, got %+v err=%v", trFail, err)
	}

	cases := []struct {
		name     string
		prog     *ir.Program
		initCP   eval.Checkpoint
		initIn   eval.Value
		events   []eval.AdmittedEvent
		wantKind eval.ReplyKind
	}{
		{
			name:     "empty_trace",
			prog:     prog,
			initCP:   initCP,
			initIn:   secretInit,
			events:   events[:0],
			wantKind: eval.ReplyNone,
		},
		{
			name:     "rejected_final_step",
			prog:     prog,
			initCP:   initCP,
			initIn:   secretInit,
			events:   []eval.AdmittedEvent{events[0], evDup},
			wantKind: eval.ReplyNone,
		},
		{
			name:     "cancelled_final_step",
			prog:     prog,
			initCP:   initCP,
			initIn:   secretInit,
			events:   []eval.AdmittedEvent{events[0], evCancel},
			wantKind: eval.ReplyCancelled,
		},
		{
			name:     "failed_final_step",
			prog:     failProg,
			initCP:   failCP,
			initIn:   failInit,
			events:   []eval.AdmittedEvent{evFail},
			wantKind: eval.ReplyFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, _, err := nexumbridge.BuildReplayEvidenceBundle(tc.prog, tc.initCP, tc.events, nexumbridge.BuildOptions{
				MethodPolicyDigest: policyDig,
				InitialInput:       &tc.initIn,
				ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
			})
			if err != nil {
				t.Fatalf("BuildReplayEvidenceBundle: %v", err)
			}
			if b.Terminal.AuthoritativeTerminal {
				t.Fatalf("%s: expected AuthoritativeTerminal=false, got true", tc.name)
			}
			if b.Terminal.FinalReplyKind != tc.wantKind {
				t.Fatalf("%s: FinalReplyKind got %q, want %q", tc.name, b.Terminal.FinalReplyKind, tc.wantKind)
			}

			raw, err := b.MarshalCanonicalJSON()
			if err != nil {
				t.Fatalf("%s: MarshalCanonicalJSON: %v", tc.name, err)
			}
			if tc.name == "failed_final_step" {
				if b.Events[0].ReplyReason != "result_err" || b.Terminal.FinalReplyReason != "result_err" {
					t.Fatalf("failed_final_step must sanitize reply reason to result_err, got event=%q terminal=%q",
						b.Events[0].ReplyReason, b.Terminal.FinalReplyReason)
				}
				if bytes.Contains(raw, []byte("SECRET_FAIL_PAYLOAD")) {
					t.Fatalf("public replay evidence JSON leaked raw failure payload SECRET_FAIL_PAYLOAD: %s", string(raw))
				}
			}

			priv := &nexumbridge.PrivateReplayInputs{
				Program:           tc.prog,
				InitialCheckpoint: &tc.initCP,
				InitialInput:      &tc.initIn,
				Events:            tc.events,
				ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
			}
			if tc.name == "failed_final_step" {
				nonTermRes, nonTermErr := nexumbridge.VerifyOfflineReplay(b, priv, false)
				if nonTermErr != nil || nonTermRes.Status != nexumbridge.StatusVerified || nonTermRes.InitialAnchor != nexumbridge.AnchorGenesisInitialInput {
					t.Fatalf("failed_final_step offline trace verification (requireTerminal=false) failed: res=%+v err=%v", nonTermRes, nonTermErr)
				}
			}
			offRes, err := nexumbridge.VerifyOfflineReplay(b, priv, true)
			if err == nil || offRes.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrProvisionalNotAuthorized) {
				t.Fatalf("%s: VerifyOfflineReplay(requireTerminal=true) must reject with ErrProvisionalNotAuthorized, got status=%s err=%v", tc.name, offRes.Status, err)
			}

			handoff, pins, _, _, _ := makeSettledHandoffFixture(
				t, goalID, "n2-"+tc.name, criteriaHash, acceptanceHash, methodHash, slot, raw, true, 1,
			)
			termHead, _ := handoff.Terminal.Digest()
			settledRes, err := nexumbridge.VerifySettledEvidence(nexumbridge.SettledHandoffRequest{
				Handoff:            handoff,
				Pins:               pins,
				CriteriaHash:       criteriaHash,
				MethodPolicyDigest: policyDig,
				MethodHash:         methodHash,
				Slot:               slot,
				ExpectedHead:       termHead,
				ExpectedSpecDigest: pins.ExpectedSpecDigest,
				EvidenceProofJSON:  raw,
				PrivateInputs:      priv,
				RequireTerminal:    true,
			})
			if err == nil || settledRes.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrProvisionalNotAuthorized) {
				t.Fatalf("%s: VerifySettledEvidence(RequireTerminal=true) must reject with ErrProvisionalNotAuthorized, got status=%s err=%v", tc.name, settledRes.Status, err)
			}
		})
	}
}
