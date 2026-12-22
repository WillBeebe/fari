package nexumbridge

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/nexum/v3/nex"
)

func TestGenesisCheckpointRejectsPriorEventSequence(t *testing.T) {
	_, cp, _, _ := minimalTestProgram(t)
	if !isGenesisCheckpoint(cp) {
		t.Fatal("initial checkpoint should permit an initial-input anchor")
	}
	// LastEvent may be absent even though a prior sequence was observed.
	cp.MaxEventSeq = 1
	if isGenesisCheckpoint(cp) {
		t.Fatal("checkpoint with prior event history cannot attest to the initial input")
	}
}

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

func cloneBundleForTest(b *ReplayEvidenceBundle) ReplayEvidenceBundle {
	cp := *b
	if b.Dependencies != nil {
		cp.Dependencies = append([]ir.ImportPin(nil), b.Dependencies...)
	}
	if b.Events != nil {
		cp.Events = make([]RedactedEventRecord, len(b.Events))
		for i, ev := range b.Events {
			evCp := ev
			if ev.PayloadRef != nil {
				pr := *ev.PayloadRef
				evCp.PayloadRef = &pr
			}
			cp.Events[i] = evCp
		}
	}
	if b.Terminal.PendingEffects != nil {
		cp.Terminal.PendingEffects = append([]PendingEffectSummary(nil), b.Terminal.PendingEffects...)
	}
	return cp
}

func TestVerifyEvidenceStructureRejectsMissingPinsTracesAndMalformedJSON(t *testing.T) {
	prog, cp, initIn, evs := minimalTestProgram(t)
	prog.Imports = []ir.ImportPin{
		{Module: "dep_a", InterfaceDigest: nex.Hash("dep_a_iface"), SourceDigest: nex.Hash("dep_a_src")},
		{Module: "dep_b", InterfaceDigest: nex.Hash("dep_b_iface"), SourceDigest: nex.Hash("dep_b_src")},
	}
	m, err := eval.Init(prog, initIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	cp, err = m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	base, _, err := BuildReplayEvidenceBundle(prog, cp, evs[:1], BuildOptions{
		MethodPolicyDigest: nex.Hash("strict-structure-policy"),
		InitialInput:       &initIn,
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle: %v", err)
	}
	if err := VerifyEvidenceStructure(base); err != nil {
		t.Fatalf("valid bundle failed VerifyEvidenceStructure: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(b *ReplayEvidenceBundle)
		wantErr error
	}{
		{"missing_source_digest", func(b *ReplayEvidenceBundle) { b.VersionPins.SourceDigest = "" }, ErrPinMismatch},
		{"missing_interface_digest", func(b *ReplayEvidenceBundle) { b.VersionPins.InterfaceDigest = "" }, ErrPinMismatch},
		{"missing_plan_digest", func(b *ReplayEvidenceBundle) { b.VersionPins.PlanDigest = "" }, ErrPinMismatch},
		{"missing_schema_version", func(b *ReplayEvidenceBundle) { b.VersionPins.SchemaVersion = "" }, ErrPinMismatch},
		{"missing_compiler_profile_pin", func(b *ReplayEvidenceBundle) { b.VersionPins.CompilerProfile = "" }, ErrPinMismatch},
		{"compiler_profile_name_mismatch", func(b *ReplayEvidenceBundle) { b.CompilerProfile.Name = "other-profile" }, ErrPinMismatch},
		{"compiler_profile_zero_bounds", func(b *ReplayEvidenceBundle) { b.CompilerProfile.MaxLoopSteps = 0 }, ErrPinMismatch},
		{"missing_edition", func(b *ReplayEvidenceBundle) { b.Edition = "" }, ErrPinMismatch},
		{"wrong_abi", func(b *ReplayEvidenceBundle) { b.ABI = "fari.conversation/1" }, ErrPinMismatch},
		{"missing_module", func(b *ReplayEvidenceBundle) { b.Module = "" }, ErrPinMismatch},
		{"dep_missing_source_digest", func(b *ReplayEvidenceBundle) { b.Dependencies[0].SourceDigest = "" }, ErrPinMismatch},
		{"dep_missing_interface_digest", func(b *ReplayEvidenceBundle) { b.Dependencies[0].InterfaceDigest = "" }, ErrPinMismatch},
		{"dep_duplicate_module", func(b *ReplayEvidenceBundle) { b.Dependencies[1].Module = b.Dependencies[0].Module }, ErrPinMismatch},
		{"dep_unsorted", func(b *ReplayEvidenceBundle) {
			b.Dependencies[0], b.Dependencies[1] = b.Dependencies[1], b.Dependencies[0]
		}, ErrPinMismatch},
		{"dep_unnormalized_sha256_prefix", func(b *ReplayEvidenceBundle) {
			b.Dependencies[0].InterfaceDigest = "sha256:" + b.Dependencies[0].InterfaceDigest
		}, ErrPinMismatch},
		{"dep_non_zero_span", func(b *ReplayEvidenceBundle) { b.Dependencies[0].Span = ir.Span{File: "leak.fari"} }, ErrTamperedEvidence},
		{"forged_execution_identity", func(b *ReplayEvidenceBundle) { b.ExecutionIdentity = nex.Hash("forged-exec-id") }, ErrPinMismatch},
		{"missing_initial_checkpoint_hash", func(b *ReplayEvidenceBundle) { b.InitialCheckpointHash = "" }, ErrPinMismatch},
		{"missing_initial_state_digest", func(b *ReplayEvidenceBundle) { b.InitialStateDigest = "" }, ErrPinMismatch},
		{"invalid_initial_input_ref_kind", func(b *ReplayEvidenceBundle) { b.InitialInputRef.Kind = "bogus" }, ErrTamperedEvidence},
		{"zero_initial_input_ref_size", func(b *ReplayEvidenceBundle) { b.InitialInputRef.ByteSize = 0 }, ErrTamperedEvidence},
		{"missing_initial_input_evidence_ref", func(b *ReplayEvidenceBundle) { b.InitialInputRef.EvidenceRef = "" }, ErrTamperedEvidence},
		{"checkpoint_state_ref_digest_mismatch", func(b *ReplayEvidenceBundle) {
			b.InitialInputRef.Kind = "initial_checkpoint_state"
			b.InitialInputRef.Digest = nex.Hash("not-initial-state")
		}, ErrPinMismatch},
		{"missing_events_trace_nil", func(b *ReplayEvidenceBundle) {
			b.Events = nil
			b.Terminal.StepCount = 0
		}, ErrTraceMismatch},
		{"missing_trace_digest", func(b *ReplayEvidenceBundle) { b.Terminal.TraceDigest = "" }, ErrTraceMismatch},
		{"missing_final_checkpoint_digest", func(b *ReplayEvidenceBundle) { b.Terminal.FinalCheckpointDigest = "" }, ErrTraceMismatch},
		{"missing_final_state_digest", func(b *ReplayEvidenceBundle) { b.Terminal.FinalStateDigest = "" }, ErrTraceMismatch},
		{"terminal_disagrees_with_last_event", func(b *ReplayEvidenceBundle) { b.Terminal.FinalStateDigest = nex.Hash("other-final") }, ErrTraceMismatch},
		{"accepted_event_with_rejection_code", func(b *ReplayEvidenceBundle) { b.Events[0].RejectionCode = "ERR" }, ErrTraceMismatch},
		{"payloadless_event_with_payload_ref", func(b *ReplayEvidenceBundle) {
			b.Events[0].HasPayload = false
		}, ErrTamperedEvidence},
		{"payload_ref_zero_size", func(b *ReplayEvidenceBundle) {
			b.Events[0].PayloadRef.ByteSize = 0
		}, ErrTamperedEvidence},
		{"malformed_pending_effect", func(b *ReplayEvidenceBundle) {
			b.Terminal.PendingEffects = []PendingEffectSummary{{TicketID: "t1", OperationID: "op1", Effect: "eff", Status: "bogus", RequestDigest: nex.Hash("r")}}
		}, ErrTraceMismatch},
		{"failed_reply_unsanitized_reason", func(b *ReplayEvidenceBundle) {
			b.Events[0].ReplyKind = eval.ReplyFailed
			b.Events[0].ReplyReason = "SECRET_FAIL_PAYLOAD"
			b.Terminal.FinalReplyKind = eval.ReplyFailed
			b.Terminal.FinalReplyReason = "SECRET_FAIL_PAYLOAD"
			b.Terminal.AuthoritativeTerminal = false
		}, ErrTamperedEvidence},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mut := cloneBundleForTest(base)
			tc.mutate(&mut)
			mut.BundleDigest = computeBundleDigest(&mut)
			err := VerifyEvidenceStructure(&mut)
			if err == nil || !errors.Is(err, tc.wantErr) {
				t.Fatalf("%s: expected error wrapping %v, got %v", tc.name, tc.wantErr, err)
			}
		})
	}

	// Strict JSON decoding must accept canonical JSON and reject null, exact/case-variant
	// duplicate keys, mis-cased keys, non-canonical formatting, unknown fields, and trailing data.
	rawValid, err := base.MarshalCanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := DecodeReplayEvidenceBundle(rawValid); err != nil || decoded.BundleDigest != base.BundleDigest {
		t.Fatalf("expected canonical JSON to decode cleanly, got err=%v", err)
	}
	if _, err := DecodeReplayEvidenceBundle([]byte("null")); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected null JSON to fail with ErrTamperedEvidence, got %v", err)
	}
	dupKeyJSON := strings.Replace(string(rawValid), `"schema":"fari.replay-evidence/1",`, `"schema":"fake","schema":"fari.replay-evidence/1",`, 1)
	if _, err := DecodeReplayEvidenceBundle([]byte(dupKeyJSON)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected duplicate JSON key to fail with ErrTamperedEvidence, got %v", err)
	}
	caseDupSchemaJSON := strings.Replace(string(rawValid), `"schema":"fari.replay-evidence/1",`, `"schema":"fake","Schema":"fari.replay-evidence/1",`, 1)
	if _, err := DecodeReplayEvidenceBundle([]byte(caseDupSchemaJSON)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected case-variant duplicate schema key to fail with ErrTamperedEvidence, got %v", err)
	}
	caseDupTermJSON := strings.Replace(string(rawValid), `"terminal":{`, `"Terminal":{"step_count":999},"terminal":{`, 1)
	if _, err := DecodeReplayEvidenceBundle([]byte(caseDupTermJSON)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected case-variant duplicate terminal key to fail with ErrTamperedEvidence, got %v", err)
	}
	miscasedKeyJSON := strings.Replace(string(rawValid), `"terminal":{`, `"Terminal":{`, 1)
	if _, err := DecodeReplayEvidenceBundle([]byte(miscasedKeyJSON)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected non-canonical mis-cased key to fail with ErrTamperedEvidence, got %v", err)
	}
	spacedJSON := strings.Replace(string(rawValid), `"schema":"fari.replay-evidence/1",`, `"schema": "fari.replay-evidence/1",`, 1)
	if _, err := DecodeReplayEvidenceBundle([]byte(spacedJSON)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected non-canonical whitespace JSON to fail with ErrTamperedEvidence, got %v", err)
	}
	escapedKeyJSON := strings.Replace(string(rawValid), `"schema":"fari.replay-evidence/1",`, `"\u0073chema":"fari.replay-evidence/1",`, 1)
	if _, err := DecodeReplayEvidenceBundle([]byte(escapedKeyJSON)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected unicode-escaped key JSON to fail with ErrTamperedEvidence, got %v", err)
	}
	unknownFieldJSON := strings.Replace(string(rawValid), `"schema":"fari.replay-evidence/1",`, `"schema":"fari.replay-evidence/1","extra_field":1,`, 1)
	if _, err := DecodeReplayEvidenceBundle([]byte(unknownFieldJSON)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected unknown JSON field to fail with ErrTamperedEvidence, got %v", err)
	}
	if _, err := DecodeReplayEvidenceBundle(append(append([]byte(nil), rawValid...), []byte("{}")...)); err == nil || !errors.Is(err, ErrTamperedEvidence) {
		t.Fatalf("expected trailing JSON object to fail with ErrTamperedEvidence, got %v", err)
	}
}

func TestStructurallyValidForgedBundleRejectedByRealReplayAndSettledVerification(t *testing.T) {
	prog, cp, initIn, evs := minimalTestProgram(t)
	policyDig := nex.Hash("forged-semantic-policy")
	criteriaHash := nex.Hash("forged-semantic-criteria")
	methodHash := ComputeMethodHash(policyDig)
	const slot = "evidence"
	acceptanceHash := ComputeAcceptanceHash(criteriaHash, methodHash, slot)

	realBundle, _, err := BuildReplayEvidenceBundle(prog, cp, evs[:1], BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &initIn,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Forge a bundle that passes EVERY structural, schema, digest, and ExecutionIdentity check
	// (including matching last event <-> terminal and recomputed BundleDigest),
	// yet claims a fabricated state & trace outcome that disagrees with real eval.Replay.
	forged := cloneBundleForTest(realBundle)
	fakeStateDig := nex.Hash("fabricated-state-after-step-0")
	fakeCPDig := nex.Hash("fabricated-checkpoint-after-step-0")
	forged.Events[0].ResultStateDigest = fakeStateDig
	forged.Events[0].StepCheckpointHash = fakeCPDig
	forged.Terminal.FinalStateDigest = fakeStateDig
	forged.Terminal.FinalCheckpointDigest = fakeCPDig
	forged.Terminal.TraceDigest = nex.Hash("fabricated-trace-digest")
	forged.BundleDigest = computeBundleDigest(&forged)

	if err := VerifyEvidenceStructure(&forged); err != nil {
		t.Fatalf("precondition failed: forged bundle should be structurally valid, got %v", err)
	}

	priv := &PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &cp,
		InitialInput:      &initIn,
		Events:            evs[:1],
	}
	offRes, err := VerifyOfflineReplay(&forged, priv, true)
	if err == nil || offRes.Status != StatusRejected || !errors.Is(err, ErrTraceMismatch) {
		t.Fatalf("expected real replay to reject structurally valid forged bundle with ErrTraceMismatch, got status=%s err=%v", offRes.Status, err)
	}

	// Now sign the structurally valid forged bundle into an otherwise genuine Nexum V3 handoff:
	// VerifyRequiredMethod succeeds on metadata/bytes alone, yet VerifySettledEvidence MUST REJECT.
	forgedJSON, err := forged.MarshalCanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	owner, _ := nex.NewIdentity()
	worker, _ := nex.NewIdentity()
	witness, _ := nex.NewIdentity()
	ownerPub, _ := owner.Public()
	workerPub, _ := worker.Public()
	witnessPub, _ := witness.Public()
	goalID := nex.Hash("goal-forged-sem")
	task := nex.TaskSpec{
		GoalID: goalID, Nonce: "forged-struct-ok", Purpose: "forged replay test", Scope: "fari5app/nexumbridge",
		SpecificationHash: nex.Hash("spec"), AcceptanceHash: acceptanceHash,
		FailurePolicyHash: nex.Hash("fail"), Authority: ownerPub,
		Outputs: []string{slot}, FailureOutputs: []string{"failure"},
	}
	protoID := "fari5-forged-" + nex.Hash(goalID)[:12]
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
	specDigest, _ := spec.Digest()
	storeKey := make([]byte, 32)
	_, _ = rand.Read(storeKey)
	store, err := nex.OpenProtocolV3Store(filepath.Join(t.TempDir(), "proto"), storeKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(spec); err != nil {
		t.Fatal(err)
	}
	report, err := nex.SignStageReport(worker, nex.StageReport{
		ProtocolID: protoID, SpecDigest: specDigest, StageID: "execute", WorkerID: workerPub.ID(),
		ModelFamily: "gemini", Digest: nex.Hash("forged-rep"), Summary: "forged", SubmittedAt: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	chal, _ := nex.ComputeReviewChallengeDigest(spec, "execute", report.Digest)
	rev, err := nex.SignGradedReview(witness, nex.GradedReview{
		ProtocolID: protoID, StageID: "execute", TargetDigest: report.Digest, ReviewerID: witnessPub.ID(),
		ModelFamily: "anthropic", Severity: nex.SeverityAdvisory, Approve: true, Score: 0.95,
		Assessment: "ok", ChallengeDigest: chal,
	})
	if err != nil {
		t.Fatal(err)
	}
	transcript := nex.ProtocolV3Transcript{
		ProtocolID: protoID,
		Stages:     []nex.StageExecution{{StageID: "execute", Status: nex.QuorumAccepted, Report: &report, Reviews: []nex.GradedReview{rev}}},
	}
	if _, err := store.RecordTranscript(protoID, transcript, nil, nex.TrustedSoDContextV3{}); err != nil {
		t.Fatal(err)
	}
	tDig, _ := nex.ComputeProtocolV3TranscriptDigest(spec, transcript)
	sum := sha256.Sum256(forgedJSON)
	ref := nex.ArtifactRef{Digest: hex.EncodeToString(sum[:]), Size: uint64(len(forgedJSON)), MediaType: "application/json"}
	signedTerm, err := nex.SignTaskTerminalBindingV3(owner, nex.TaskTerminalBindingV3{
		GoalID: goalID, TaskID: task.ID(), AuthorityID: ownerPub.ID(), WorkerID: workerPub.ID(),
		ProtocolID: protoID, SpecDigest: specDigest, TranscriptDigest: tDig,
		Generation: 1, FinalizedAtHeight: 12, SelectedStageID: "execute", SelectedReportDigest: report.Digest,
		ReasonHash: nex.Hash("settled"), Outcome: nex.TaskAccepted, ProtocolPhase: "complete",
		ResolutionOutcome: "accept", WorkOutcome: nex.WorkCompleted, Disposition: nex.DispositionContinue,
		Artifacts: []nex.TaskArtifact{{Slot: slot, Digest: ref.Digest}},
		Manifest:  &nex.EvidenceManifest{MethodHash: methodHash, Outputs: []nex.NamedArtifact{{Name: slot, Ref: ref}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Finalize(protoID, ownerPub, signedTerm, nil, nex.TrustedSoDContextV3{}); err != nil {
		t.Fatal(err)
	}
	claim, err := nex.SignTaskClaimV3(owner, nex.TaskClaimV3{
		GoalID: goalID, TaskID: task.ID(), AuthorityID: ownerPub.ID(), WorkerID: workerPub.ID(),
		RequestID: "req-forged", ProtocolID: protoID, SpecDigest: specDigest,
		ExpectedGeneration: 0, Generation: 1, LeaseUntilHeight: 50,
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
		MinGeneration:      1,
	}
	if err := nex.VerifyRequiredMethod(handoff, pins, criteriaHash, methodHash, slot, bytes.NewReader(forgedJSON)); err != nil {
		t.Fatalf("precondition failed: VerifyRequiredMethod should pass on signed bytes alone, got %v", err)
	}
	termHead, _ := handoff.Terminal.Digest()
	settledRes, err := VerifySettledEvidence(SettledHandoffRequest{
		Handoff:            handoff,
		Pins:               pins,
		CriteriaHash:       criteriaHash,
		MethodPolicyDigest: policyDig,
		MethodHash:         methodHash,
		Slot:               slot,
		ExpectedHead:       termHead,
		ExpectedSpecDigest: specDigest,
		EvidenceProofJSON:  forgedJSON,
		PrivateInputs:      priv,
		RequireTerminal:    true,
	})
	if err == nil || settledRes.Status != StatusRejected || !errors.Is(err, ErrTraceMismatch) {
		t.Fatalf("VerifySettledEvidence must reject structurally valid forged bundle via real replay, got status=%s err=%v", settledRes.Status, err)
	}
}

func TestForgedInitialInputOnNonGenesisCheckpointRejected(t *testing.T) {
	prog, _, initIn, evs := minimalTestProgram(t)
	m, err := eval.Init(prog, initIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tr, err := m.Step(evs[0], nil); err != nil || !tr.Accepted {
		t.Fatalf("Step 0 failed: %+v err=%v", tr, err)
	}
	midCP, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	evNext := eval.AdmittedEvent{Seq: 2, Kind: eval.EventInput, TimestampMS: 200, Payload: eval.ChoiceVal("Ev", "Tick", 1)}

	// Build a valid non-genesis bundle anchored on initial_checkpoint_state.
	midBundle, _, err := BuildReplayEvidenceBundle(prog, midCP, []eval.AdmittedEvent{evNext}, BuildOptions{
		MethodPolicyDigest: nex.Hash("mid-forged-input-policy"),
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle(mid): %v", err)
	}

	// Forge InitialInputRef.Kind = "initial_input" committing to initIn and recompute BundleDigest.
	forged := cloneBundleForTest(midBundle)
	inRef, err := makeValueDigestRef("initial_input", initIn, "")
	if err != nil {
		t.Fatal(err)
	}
	forged.InitialInputRef = inRef
	forged.BundleDigest = computeBundleDigest(&forged)
	if err := VerifyEvidenceStructure(&forged); err != nil {
		t.Fatalf("precondition failed: forged bundle should pass structural checks, got %v", err)
	}

	// VerifyOfflineReplay MUST reject the forged non-genesis initial_input claim whether or not
	// priv.InitialInput is supplied (never StatusVerified, never StatusUnverified).
	for _, tc := range []struct {
		name string
		in   *eval.Value
	}{
		{"with_initial_input", &initIn},
		{"without_initial_input", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := VerifyOfflineReplay(&forged, &PrivateReplayInputs{
				Program:           prog,
				InitialCheckpoint: &midCP,
				InitialInput:      tc.in,
				Events:            []eval.AdmittedEvent{evNext},
			}, true)
			if err == nil || res.Status != StatusRejected || !errors.Is(err, ErrPinMismatch) {
				t.Fatalf("%s: expected StatusRejected+ErrPinMismatch, got status=%s err=%v", tc.name, res.Status, err)
			}
		})
	}
}
