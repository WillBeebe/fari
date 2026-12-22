package nexumbridge_test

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
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/nexumbridge"
	"github.com/WillBeebe/nexum/v3/consequence"
	"github.com/WillBeebe/nexum/v3/nex"
)

func buildContinuationDispatchProgram(srcText string, bodyTag int64, schemaVersion string) *ir.Program {
	prog := buildBridgeDispatchProgram(srcText, bodyTag)
	if schemaVersion != "" {
		prog.Metadata["schema_version"] = schemaVersion
	}
	sp := testSpan("dispatch_cont.fari", 1, 1)
	// Return a (NextState, Reply) tuple from cont_dispatch so EventEffectResult produces ReplyTerminal.
	prog.StateMachine.Continuations[0].Body = &ir.Expr{
		Kind: ir.ExprTuple,
		Args: []*ir.Expr{
			{
				Kind: ir.ExprRecordUpdate, Target: ir.EVar("st", ir.TNamed("DispatchState"), sp), Type: ir.TNamed("DispatchState"),
				Fields: []ir.FieldInit{
					{Name: "status", Value: ir.EStr("settled", 64, sp), Span: sp},
					{Name: "last_receipt", Value: ir.EVar("receipt", ir.TUtf8(1, 64), sp), Span: sp},
				},
				Span: sp,
			},
			ir.EVar("receipt", ir.TUtf8(1, 64), sp),
		},
		Span: sp,
	}
	return prog
}

func TestRealPositiveEndToEndFlowContinuationAndZeroLiveEffects(t *testing.T) {
	const srcText = "fari 5\nexport application dispatch_bridge\n"
	prog := buildContinuationDispatchProgram(srcText, 10, "1")
	secretInit := eval.StringVal("TOPSECRET_INIT_SEED")
	capsMap := map[string]bool{"dispatch:write": true}

	m, err := eval.Init(prog, secretInit, &eval.MachineOptions{Capabilities: capsMap})
	if err != nil {
		t.Fatalf("eval.Init: %v", err)
	}
	initCP, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}

	ev1 := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("DispatchEvent", "StartJob", 1, eval.NamedValue{Name: "job", Value: eval.StringVal("SECRET_JOB_ALPHA")}),
	}
	tr1, err := m.Step(ev1, nil)
	if err != nil || !tr1.Accepted || len(tr1.Requests) != 1 {
		t.Fatalf("Step 1 failed: tr=%+v err=%v", tr1, err)
	}
	req1 := tr1.Requests[0]
	ev2 := eval.AdmittedEvent{Seq: 2, Kind: eval.EventDispatchConfirmed, TimestampMS: 1100, TicketID: req1.TicketID, OperationID: req1.OperationID}
	if tr2, err := m.Step(ev2, nil); err != nil || !tr2.Accepted {
		t.Fatalf("Step 2 failed: tr=%+v err=%v", tr2, err)
	}
	ev3 := eval.AdmittedEvent{
		Seq: 3, Kind: eval.EventEffectResult, TimestampMS: 1200,
		TicketID: req1.TicketID, OperationID: req1.OperationID,
		Payload: eval.StringVal("SECRET_SETTLEMENT_RECEIPT"),
	}
	tr3, err := m.Step(ev3, nil)
	if err != nil || !tr3.Accepted || tr3.Reply.Kind != eval.ReplyTerminal {
		t.Fatalf("Step 3 continuation settlement failed: tr=%+v err=%v", tr3, err)
	}
	events := []eval.AdmittedEvent{ev1, ev2, ev3}

	// Spy authority checker proves real eval.Replay executes state transitions and checks authority,
	// while zero live application executors exist or run during replay.
	var buildAuthChecks int
	buildAuth := func(effectName, requiredCap string, req eval.EffectRequest) (bool, string) {
		buildAuthChecks++
		return capsMap[requiredCap], "ok"
	}

	policyDig := nex.Hash("positive-e2e-policy-v1")
	criteriaHash := nex.Hash("positive-e2e-criteria-v1")
	methodHash := nexumbridge.ComputeMethodHash(policyDig)
	const slot = "evidence"
	acceptanceHash := nexumbridge.ComputeAcceptanceHash(criteriaHash, methodHash, slot)

	bundle, trace, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretInit,
		ControlledInputRef: "controlled://vault/e2e-1",
		ReplayOptions:      &eval.ReplayOptions{Authority: buildAuth},
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle: %v", err)
	}
	if buildAuthChecks != 1 {
		t.Fatalf("expected exactly 1 authority check during build replay, got %d", buildAuthChecks)
	}
	if !bundle.Terminal.AuthoritativeTerminal || bundle.Terminal.FinalReplyKind != eval.ReplyTerminal {
		t.Fatalf("expected authoritative terminal bundle, got %+v", bundle.Terminal)
	}
	if len(bundle.Terminal.PendingEffects) != 1 || bundle.Terminal.PendingEffects[0].Status != eval.TicketSettled || bundle.Terminal.PendingEffects[0].ResultDigest == "" {
		t.Fatalf("expected 1 settled effect summary with result digest, got %+v", bundle.Terminal.PendingEffects)
	}

	proofJSON, err := bundle.MarshalCanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"TOPSECRET_INIT_SEED", "SECRET_JOB_ALPHA", "SECRET_SETTLEMENT_RECEIPT"} {
		if bytes.Contains(proofJSON, []byte(secret)) {
			t.Fatalf("public replay evidence leaked secret %q", secret)
		}
	}

	// Supply private event payloads out-of-band via EventPayloads map (events have redacted payloads).
	redactedEvents := []eval.AdmittedEvent{ev1.Clone(), ev2.Clone(), ev3.Clone()}
	redactedEvents[0].Payload = eval.Value{}
	redactedEvents[2].Payload = eval.Value{}

	var verifyAuthChecks int
	verifyAuth := func(effectName, requiredCap string, req eval.EffectRequest) (bool, string) {
		verifyAuthChecks++
		return capsMap[requiredCap], "ok"
	}
	priv := &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &initCP,
		InitialInput:      &secretInit,
		Events:            redactedEvents,
		EventPayloads: map[uint64]eval.Value{
			1: ev1.Payload.Clone(),
			3: ev3.Payload.Clone(),
		},
		ReplayOptions: &eval.ReplayOptions{Authority: verifyAuth},
	}

	// Snapshot caller inputs to ensure neither VerifyOfflineReplay nor VerifySettledEvidence mutates them.
	beforeCPDig := initCP.CheckpointDigest
	beforeBundleDig := bundle.BundleDigest

	offRes, err := nexumbridge.VerifyOfflineReplay(bundle, priv, true)
	if err != nil || offRes.Status != nexumbridge.StatusVerified {
		t.Fatalf("VerifyOfflineReplay failed: res=%+v err=%v", offRes, err)
	}
	if offRes.InitialAnchor != nexumbridge.AnchorGenesisInitialInput {
		t.Fatalf("expected AnchorGenesisInitialInput, got %q", offRes.InitialAnchor)
	}
	if verifyAuthChecks != 1 {
		t.Fatalf("expected real replay to execute 1 authority check, got %d", verifyAuthChecks)
	}
	if offRes.ComputedTrace.TraceDigest != trace.TraceDigest {
		t.Fatalf("replayed trace digest mismatch")
	}
	if len(offRes.ComputedTrace.Entries[0].Transition.Requests) != 1 {
		t.Fatalf("expected recorded EffectRequest in offline replay trace without live execution")
	}
	if initCP.CheckpointDigest != beforeCPDig || bundle.BundleDigest != beforeBundleDig || redactedEvents[0].Payload.Kind != "" {
		t.Fatalf("VerifyOfflineReplay unexpectedly mutated caller inputs")
	}

	// Settle into Nexum V3 handoff and verify via VerifySettledEvidence (including RequireTerminal omitted/false).
	goalID := nex.Hash("goal-e2e-positive")
	handoff, pins, _, _, _ := makeSettledHandoffFixture(
		t, goalID, "e2e-pos", criteriaHash, acceptanceHash, methodHash, slot, proofJSON, true, 1,
	)
	termHead, err := handoff.Terminal.Digest()
	if err != nil {
		t.Fatal(err)
	}
	verifyAuthChecks = 0
	settledRes, err := nexumbridge.VerifySettledEvidence(nexumbridge.SettledHandoffRequest{
		Handoff:            handoff,
		Pins:               pins,
		CriteriaHash:       criteriaHash,
		MethodPolicyDigest: policyDig,
		MethodHash:         methodHash,
		Slot:               slot,
		ExpectedHead:       termHead,
		ExpectedSpecDigest: pins.ExpectedSpecDigest,
		EvidenceProofJSON:  proofJSON,
		PrivateInputs:      priv,
		RequireTerminal:    false, // valid terminal handoff still passes cleanly
	})
	if err != nil || settledRes.Status != nexumbridge.StatusVerified || settledRes.TerminalHead != termHead {
		t.Fatalf("VerifySettledEvidence failed: res=%+v err=%v", settledRes, err)
	}
	if verifyAuthChecks != 1 {
		t.Fatalf("expected VerifySettledEvidence to invoke real replay (1 authority check), got %d", verifyAuthChecks)
	}

	// Revoking capability during replay MUST diverge and reject (proving real replay, not metadata check).
	privDenied := *priv
	privDenied.ReplayOptions = &eval.ReplayOptions{
		Authority: func(effectName, requiredCap string, req eval.EffectRequest) (bool, string) {
			return false, "revoked_in_verifier"
		},
	}
	deniedOff, err := nexumbridge.VerifyOfflineReplay(bundle, &privDenied, true)
	if err == nil || deniedOff.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrTraceMismatch) {
		t.Fatalf("expected revoked replay authority to fail with ErrTraceMismatch, got status=%s err=%v", deniedOff.Status, err)
	}

	// Legacy flow omitting InitialInput (committing initial_checkpoint_state) remains valid end-to-end.
	cpOnlyBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle(no InitialInput): %v", err)
	}
	if cpOnlyBundle.InitialInputRef.Kind != "initial_checkpoint_state" {
		t.Fatalf("expected initial_checkpoint_state ref, got %q", cpOnlyBundle.InitialInputRef.Kind)
	}
	cpOnlyPriv := &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &initCP,
		Events:            events,
		ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
	}
	cpOnlyRes, err := nexumbridge.VerifyOfflineReplay(cpOnlyBundle, cpOnlyPriv, true)
	if err != nil || cpOnlyRes.Status != nexumbridge.StatusVerified || cpOnlyRes.InitialAnchor != nexumbridge.AnchorGenesisCheckpointState {
		t.Fatalf("legacy checkpoint-state-only flow failed: res=%+v err=%v", cpOnlyRes, err)
	}
}

func TestExplicitCheckpointMigrationRoundTrip(t *testing.T) {
	progV1 := buildContinuationDispatchProgram("fari 5\nexport application dispatch_bridge\n", 10, "1")
	progV2 := buildContinuationDispatchProgram("fari 5\nexport application dispatch_bridge\n", 20, "2")
	progV2.StateMachine.Checkpoint.AllowedMigrations = []string{"mig_v1_to_v2"}

	secretInit := eval.StringVal("MIG_SEED")
	capsMap := map[string]bool{"dispatch:write": true}
	m1, err := eval.Init(progV1, secretInit, &eval.MachineOptions{Capabilities: capsMap})
	if err != nil {
		t.Fatal(err)
	}
	cpV1, err := m1.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}

	evDone := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("DispatchEvent", "MarkDone", 2, eval.NamedValue{Name: "receipt", Value: eval.StringVal("MIG_DONE")}),
	}
	mig := &eval.CheckpointMigration{
		ID: "mig_v1_to_v2",
		Migrate: func(cp eval.Checkpoint, targetProg *ir.Program) (eval.Checkpoint, error) {
			cp.VersionPins = eval.ComputeVersionPins(targetProg)
			return cp, nil
		},
	}

	// Without explicit migration, cross-version checkpoint MUST fail closed.
	if _, _, err := nexumbridge.BuildReplayEvidenceBundle(progV2, cpV1, []eval.AdmittedEvent{evDone}, nexumbridge.BuildOptions{
		MethodPolicyDigest: nex.Hash("mig-policy"),
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	}); err == nil || !errors.Is(err, nexumbridge.ErrPinMismatch) {
		t.Fatalf("expected unmigrated cross-version checkpoint to fail with ErrPinMismatch, got %v", err)
	}

	// With explicit tested migration, build and offline replay verification both succeed consistently,
	// anchoring explicitly on AnchorMigratedCheckpointState. Supplying InitialInput against a migrated
	// checkpoint MUST fail closed because genesis input provenance cannot be verified across migration.
	if _, _, err := nexumbridge.BuildReplayEvidenceBundle(progV2, cpV1, []eval.AdmittedEvent{evDone}, nexumbridge.BuildOptions{
		MethodPolicyDigest: nex.Hash("mig-policy"),
		InitialInput:       &secretInit,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap, Migration: mig},
	}); err == nil || !errors.Is(err, nexumbridge.ErrPinMismatch) {
		t.Fatalf("expected InitialInput on migrated checkpoint to fail with ErrPinMismatch, got %v", err)
	}

	b, _, err := nexumbridge.BuildReplayEvidenceBundle(progV2, cpV1, []eval.AdmittedEvent{evDone}, nexumbridge.BuildOptions{
		MethodPolicyDigest: nex.Hash("mig-policy"),
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap, Migration: mig},
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle with migration: %v", err)
	}
	res, err := nexumbridge.VerifyOfflineReplay(b, &nexumbridge.PrivateReplayInputs{
		Program:           progV2,
		InitialCheckpoint: &cpV1,
		Events:            []eval.AdmittedEvent{evDone},
		ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap, Migration: mig},
	}, true)
	if err != nil || res.Status != nexumbridge.StatusVerified || res.InitialAnchor != nexumbridge.AnchorMigratedCheckpointState {
		t.Fatalf("VerifyOfflineReplay with migration failed: res=%+v err=%v", res, err)
	}
	resBadIn, errBadIn := nexumbridge.VerifyOfflineReplay(b, &nexumbridge.PrivateReplayInputs{
		Program:           progV2,
		InitialCheckpoint: &cpV1,
		InitialInput:      &secretInit,
		Events:            []eval.AdmittedEvent{evDone},
		ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap, Migration: mig},
	}, true)
	if errBadIn == nil || resBadIn.Status != nexumbridge.StatusRejected || !errors.Is(errBadIn, nexumbridge.ErrPinMismatch) {
		t.Fatalf("expected VerifyOfflineReplay with InitialInput on migrated checkpoint to reject with ErrPinMismatch, got status=%s err=%v", resBadIn.Status, errBadIn)
	}
}

func TestBuildAndVerifyRejectInconsistentInputsAndMissingPins(t *testing.T) {
	const srcText = "fari 5\nexport application dispatch_bridge\n"
	prog := buildBridgeDispatchProgram(srcText, 10)
	initCP, secretInit, events := recordSampleDispatchRun(t, prog)
	capsMap := map[string]bool{"dispatch:write": true}
	policyDig := nex.Hash("inconsistent-policy")

	t.Run("build_rejects_missing_or_inconsistent_pins_and_inputs", func(t *testing.T) {
		cases := []struct {
			name    string
			setup   func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions)
			wantErr error
		}{
			{
				name: "missing_program_source",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Source = nil
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "source_hash_only_missing_bytes",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Source = &ir.SourceFile{Name: p.Source.Name, SHA256: p.Source.SHA256}
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "dependency_double_sha256_prefix",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Imports[0].InterfaceDigest = "sha256:sha256:" + p.Imports[0].InterfaceDigest
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "dependency_uppercase_sha256_prefix",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Imports[0].SourceDigest = "SHA256:" + p.Imports[0].SourceDigest
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "inconsistent_source_sha256_vs_bytes",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Source.SHA256 = nex.Hash("wrong-source-bytes")
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "missing_compiler_profile_name",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Profile.Name = ""
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "missing_edition",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Edition = ""
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "blank_schema_version_metadata",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Metadata["schema_version"] = "   "
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "dependency_missing_source_digest",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Imports[0].SourceDigest = ""
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "dependency_missing_interface_digest",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Imports[0].InterfaceDigest = ""
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "dependency_duplicate_module",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Imports[1].Module = p.Imports[0].Module
					return p, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "checkpoint_empty_source_digest_pin_bypass",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					cpBad := initCP.Clone()
					cpBad.VersionPins.SourceDigest = ""
					cpBad.CheckpointDigest = ""
					return prog, cpBad, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "checkpoint_wrong_module",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					cpBad := initCP.Clone()
					cpBad.Module = "other_module"
					cpBad.CheckpointDigest = ""
					return prog, cpBad, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "initial_input_inconsistent_with_genesis_checkpoint",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					wrongSeed := eval.StringVal("DIFFERENT_SEED_NOT_IN_CHECKPOINT")
					return prog, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &wrongSeed, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "initial_input_empty_value_kind",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					emptyVal := eval.Value{}
					return prog, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: policyDig, InitialInput: &emptyVal, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "whitespace_method_policy_digest",
				setup: func() (*ir.Program, eval.Checkpoint, nexumbridge.BuildOptions) {
					return prog, initCP, nexumbridge.BuildOptions{MethodPolicyDigest: "   ", InitialInput: &secretInit, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPolicyMismatch,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p, cp, opts := tc.setup()
				if _, _, err := nexumbridge.BuildReplayEvidenceBundle(p, cp, events, opts); err == nil || !errors.Is(err, tc.wantErr) {
					t.Fatalf("%s: expected error wrapping %v, got %v", tc.name, tc.wantErr, err)
				}
			})
		}
	})

	// Build a valid bundle for missing-vs-mismatch offline replay tests.
	bundle, trace, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretInit,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("missing_inputs_return_unverified", func(t *testing.T) {
		progNoSrc := buildBridgeDispatchProgram(srcText, 10)
		progNoSrc.Source = nil
		resNoSrc, err := nexumbridge.VerifyOfflineReplay(bundle, &nexumbridge.PrivateReplayInputs{
			Program:           progNoSrc,
			InitialCheckpoint: &initCP,
			InitialInput:      &secretInit,
			Events:            events,
			ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
		}, true)
		if err == nil || resNoSrc.Status != nexumbridge.StatusUnverified || !errors.Is(err, nexumbridge.ErrMissingInput) {
			t.Fatalf("missing program source expected StatusUnverified+ErrMissingInput, got status=%s err=%v", resNoSrc.Status, err)
		}

		// A Source carrying SHA256 without raw source bytes MUST return StatusUnverified (never StatusVerified).
		progHashOnly := buildBridgeDispatchProgram(srcText, 10)
		progHashOnly.Source = &ir.SourceFile{Name: prog.Source.Name, SHA256: prog.Source.SHA256}
		resHashOnly, err := nexumbridge.VerifyOfflineReplay(bundle, &nexumbridge.PrivateReplayInputs{
			Program:           progHashOnly,
			InitialCheckpoint: &initCP,
			InitialInput:      &secretInit,
			Events:            events,
			ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
		}, true)
		if err == nil || resHashOnly.Status != nexumbridge.StatusUnverified || !errors.Is(err, nexumbridge.ErrMissingInput) {
			t.Fatalf("hash-only source without bytes expected StatusUnverified+ErrMissingInput, got status=%s err=%v", resHashOnly.Status, err)
		}

		unsealedCP := initCP.Clone()
		unsealedCP.CheckpointDigest = ""
		resUnsealed, err := nexumbridge.VerifyOfflineReplay(bundle, &nexumbridge.PrivateReplayInputs{
			Program:           prog,
			InitialCheckpoint: &unsealedCP,
			InitialInput:      &secretInit,
			Events:            events,
			ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
		}, true)
		if err == nil || resUnsealed.Status != nexumbridge.StatusUnverified || !errors.Is(err, nexumbridge.ErrMissingInput) {
			t.Fatalf("unsealed checkpoint expected StatusUnverified+ErrMissingInput, got status=%s err=%v", resUnsealed.Status, err)
		}
	})

	t.Run("mismatched_and_inconsistent_inputs_return_rejected", func(t *testing.T) {
		mismatchCases := []struct {
			name    string
			makeIn  func() *nexumbridge.PrivateReplayInputs
			wantErr error
		}{
			{
				name: "altered_schema_version",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Metadata["schema_version"] = "2"
					return &nexumbridge.PrivateReplayInputs{Program: p, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "altered_compiler_profile",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Profile.MaxLoopSteps = 12345
					return &nexumbridge.PrivateReplayInputs{Program: p, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "altered_dependency_digest",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					p := buildBridgeDispatchProgram(srcText, 10)
					p.Imports[0].SourceDigest = nex.Hash("tampered_dep_src")
					return &nexumbridge.PrivateReplayInputs{Program: p, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "altered_initial_input",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					badIn := eval.StringVal("WRONG_SECRET_SEED")
					return &nexumbridge.PrivateReplayInputs{Program: prog, InitialCheckpoint: &initCP, InitialInput: &badIn, Events: events, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrPinMismatch,
			},
			{
				name: "altered_event_timestamp",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					evs := []eval.AdmittedEvent{events[0].Clone(), events[1].Clone(), events[2].Clone()}
					evs[1].TimestampMS = 9999
					return &nexumbridge.PrivateReplayInputs{Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: evs, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrTraceMismatch,
			},
			{
				name: "altered_event_payload",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					evs := []eval.AdmittedEvent{events[0].Clone(), events[1].Clone(), events[2].Clone()}
					evs[2].Payload = eval.ChoiceVal("DispatchEvent", "MarkDone", 2, eval.NamedValue{Name: "receipt", Value: eval.StringVal("TAMPERED_RECEIPT")})
					return &nexumbridge.PrivateReplayInputs{Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: evs, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrTraceMismatch,
			},
			{
				name: "conflicting_event_payloads_map_vs_inline",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					return &nexumbridge.PrivateReplayInputs{
						Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events,
						EventPayloads: map[uint64]eval.Value{
							1: eval.ChoiceVal("DispatchEvent", "StartJob", 1, eval.NamedValue{Name: "job", Value: eval.StringVal("CONFLICTING_JOB")}),
						},
						ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap},
					}
				},
				wantErr: nexumbridge.ErrTraceMismatch,
			},
			{
				name: "unexpected_event_payloads_for_payloadless_event",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					return &nexumbridge.PrivateReplayInputs{
						Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events,
						EventPayloads: map[uint64]eval.Value{2: eval.StringVal("unexpected")},
						ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap},
					}
				},
				wantErr: nexumbridge.ErrTraceMismatch,
			},
			{
				name: "extraneous_orphan_event_payloads_key",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					return &nexumbridge.PrivateReplayInputs{
						Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events,
						EventPayloads: map[uint64]eval.Value{999: eval.StringVal("orphan")},
						ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap},
					}
				},
				wantErr: nexumbridge.ErrTraceMismatch,
			},
			{
				name: "extra_event_appended",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					evs := append([]eval.AdmittedEvent(nil), events...)
					evs = append(evs, eval.AdmittedEvent{Seq: 4, Kind: eval.EventTick, TimestampMS: 1300})
					return &nexumbridge.PrivateReplayInputs{Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: evs, ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap}}
				},
				wantErr: nexumbridge.ErrTraceMismatch,
			},
			{
				name: "expected_trace_divergence_wraps_trace_mismatch",
				makeIn: func() *nexumbridge.PrivateReplayInputs {
					badTrace := *trace
					badTrace.InitialCheckpointHash = nex.Hash("wrong-expected-trace")
					return &nexumbridge.PrivateReplayInputs{
						Program: prog, InitialCheckpoint: &initCP, InitialInput: &secretInit, Events: events,
						ReplayOptions: &eval.ReplayOptions{Capabilities: capsMap, ExpectedTrace: &badTrace},
					}
				},
				wantErr: nexumbridge.ErrTraceMismatch,
			},
		}

		for _, tc := range mismatchCases {
			t.Run(tc.name, func(t *testing.T) {
				res, err := nexumbridge.VerifyOfflineReplay(bundle, tc.makeIn(), true)
				if err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, tc.wantErr) {
					t.Fatalf("%s: expected StatusRejected+%v, got status=%s err=%v", tc.name, tc.wantErr, res.Status, err)
				}
			})
		}
	})
}

func TestSettledEvidenceMethodOutputIdentityAndSecurityBoundaries(t *testing.T) {
	prog := buildBridgeDispatchProgram("fari 5\nexport application dispatch_bridge\n", 10)
	initCP, secretInit, events := recordSampleDispatchRun(t, prog)
	capsMap := map[string]bool{"dispatch:write": true}

	policyDig := nex.Hash("n2-hardening-policy")
	criteriaHash := nex.Hash("n2-hardening-criteria")
	methodHash := nexumbridge.ComputeMethodHash(policyDig)
	const slot = "evidence"
	acceptanceHash := nexumbridge.ComputeAcceptanceHash(criteriaHash, methodHash, slot)
	goalID := nex.Hash("goal-n2-hardening")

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

	handoff, pins, _, _, _ := makeSettledHandoffFixture(
		t, goalID, "n2-hard-ok", criteriaHash, acceptanceHash, methodHash, slot, proofJSON, true, 1,
	)
	termHead, err := handoff.Terminal.Digest()
	if err != nil {
		t.Fatal(err)
	}
	baseReq := nexumbridge.SettledHandoffRequest{
		Handoff:            handoff,
		Pins:               pins,
		CriteriaHash:       criteriaHash,
		MethodPolicyDigest: policyDig,
		MethodHash:         methodHash,
		Slot:               slot,
		ExpectedHead:       termHead,
		ExpectedSpecDigest: pins.ExpectedSpecDigest,
		EvidenceProofJSON:  proofJSON,
		PrivateInputs:      priv,
		RequireTerminal:    true,
	}

	t.Run("missing_proof_bytes_valid_handoff_is_unverified_but_invalid_handoff_is_rejected", func(t *testing.T) {
		rMissing := baseReq
		rMissing.EvidenceProofJSON = nil
		res, err := nexumbridge.VerifySettledEvidence(rMissing)
		if err == nil || res.Status != nexumbridge.StatusUnverified || !errors.Is(err, nexumbridge.ErrMissingInput) {
			t.Fatalf("missing proof on valid handoff expected StatusUnverified+ErrMissingInput, got status=%s err=%v", res.Status, err)
		}

		// Tampering signature while omitting proof bytes MUST return StatusRejected (not StatusUnverified).
		rBadSig := baseReq
		rBadSig.EvidenceProofJSON = nil
		rBadSig.Handoff.Claim.Signature = append([]byte(nil), baseReq.Handoff.Claim.Signature...)
		rBadSig.Handoff.Claim.Signature[0] ^= 0xff
		resBad, errBad := nexumbridge.VerifySettledEvidence(rBadSig)
		if errBad == nil || resBad.Status != nexumbridge.StatusRejected {
			t.Fatalf("forged handoff without proof bytes expected StatusRejected, got status=%s err=%v", resBad.Status, errBad)
		}
	})

	t.Run("bundle_method_policy_mismatch_against_signed_handoff", func(t *testing.T) {
		otherPolicy := nex.Hash("other-bundle-policy")
		otherBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events, nexumbridge.BuildOptions{
			MethodPolicyDigest: otherPolicy,
			InitialInput:       &secretInit,
			ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
		})
		if err != nil {
			t.Fatal(err)
		}
		otherJSON, _ := otherBundle.MarshalCanonicalJSON()
		// Sign otherBundle into a handoff committed to policyDig/methodHash!
		hMismatch, pinsMismatch, _, _, _ := makeSettledHandoffFixture(
			t, goalID, "n2-method-mismatch", criteriaHash, acceptanceHash, methodHash, slot, otherJSON, true, 1,
		)
		headM, _ := hMismatch.Terminal.Digest()
		r := baseReq
		r.Handoff = hMismatch
		r.Pins = pinsMismatch
		r.ExpectedHead = headM
		r.ExpectedSpecDigest = pinsMismatch.ExpectedSpecDigest
		r.EvidenceProofJSON = otherJSON
		res, err := nexumbridge.VerifySettledEvidence(r)
		if err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrMethodMismatch) {
			t.Fatalf("bundle built for different method policy must fail with ErrMethodMismatch, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("inconsistent_spec_digest_and_output_identity", func(t *testing.T) {
		rSpec := baseReq
		rSpec.ExpectedSpecDigest = nex.Hash("conflicting-spec-digest")
		if res, err := nexumbridge.VerifySettledEvidence(rSpec); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrPolicyMismatch) {
			t.Fatalf("conflicting ExpectedSpecDigest expected ErrPolicyMismatch, got status=%s err=%v", res.Status, err)
		}

		// Duplicate/conflicting slot in Manifest.Outputs must be rejected with ErrOutputMismatch.
		rDupManifest := baseReq
		dupMan := *baseReq.Handoff.Terminal.Manifest
		dupMan.Outputs = append(append([]nex.NamedArtifact(nil), dupMan.Outputs...), nex.NamedArtifact{
			Name: slot,
			Ref:  nex.ArtifactRef{Digest: nex.Hash("evil-second-output"), Size: 16, MediaType: "application/json"},
		})
		rDupManifest.Handoff.Terminal.Manifest = &dupMan
		if res, err := nexumbridge.VerifySettledEvidence(rDupManifest); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrOutputMismatch) {
			t.Fatalf("duplicate manifest output slot expected ErrOutputMismatch, got status=%s err=%v", res.Status, err)
		}

		// Duplicate/conflicting slot in Result.Artifacts must be rejected with ErrOutputMismatch.
		rDupRes := baseReq
		rDupRes.Handoff.Result.Artifacts = append(append([]nex.TaskArtifact(nil), baseReq.Handoff.Result.Artifacts...), nex.TaskArtifact{
			Slot:   slot,
			Digest: nex.Hash("evil-second-result-artifact"),
		})
		if res, err := nexumbridge.VerifySettledEvidence(rDupRes); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrOutputMismatch) {
			t.Fatalf("duplicate result artifact slot expected ErrOutputMismatch, got status=%s err=%v", res.Status, err)
		}

		// Mismatched Result.Artifacts digest against Terminal.Artifacts must be rejected with ErrOutputMismatch.
		rMismatchRes := baseReq
		rMismatchRes.Handoff.Result.Artifacts = []nex.TaskArtifact{{Slot: slot, Digest: nex.Hash("wrong-result-digest")}}
		rMismatchRes.Pins.ExpectedResultHash = nex.Hash(rMismatchRes.Handoff.Result)
		if res, err := nexumbridge.VerifySettledEvidence(rMismatchRes); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrOutputMismatch) {
			t.Fatalf("mismatched result artifact digest expected ErrOutputMismatch, got status=%s err=%v", res.Status, err)
		}

		// Task.Outputs omitting required slot (even with matching AcceptanceHash) must fail with ErrOutputMismatch.
		rMissingTaskSlot := baseReq
		rMissingTaskSlot.Handoff.Task.Outputs = []string{"other_output"}
		rMissingTaskSlot.Pins.ExpectedTaskID = rMissingTaskSlot.Handoff.Task.ID()
		rMissingTaskSlot.Handoff.Claim.TaskID = rMissingTaskSlot.Pins.ExpectedTaskID
		rMissingTaskSlot.Handoff.Terminal.TaskID = rMissingTaskSlot.Pins.ExpectedTaskID
		rMissingTaskSlot.Handoff.Result.Lease.TaskID = rMissingTaskSlot.Pins.ExpectedTaskID
		modHead, _ := rMissingTaskSlot.Handoff.Terminal.Digest()
		rMissingTaskSlot.Handoff.Result.Head = modHead
		rMissingTaskSlot.ExpectedHead = modHead
		rMissingTaskSlot.Pins.ExpectedResultHash = nex.Hash(rMissingTaskSlot.Handoff.Result)
		if res, err := nexumbridge.VerifySettledEvidence(rMissingTaskSlot); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrOutputMismatch) {
			t.Fatalf("task omitting required output slot expected ErrOutputMismatch, got status=%s err=%v", res.Status, err)
		}

		// Proof referencing its own TranscriptDigest must fail with ErrFutureSettlementCycle.
		rCycle := baseReq
		rCycle.EvidenceProofJSON = append(append([]byte(nil), proofJSON...), []byte(baseReq.Handoff.Terminal.TranscriptDigest)...)
		if res, err := nexumbridge.VerifySettledEvidence(rCycle); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrFutureSettlementCycle) {
			t.Fatalf("proof embedding own transcript_digest expected ErrFutureSettlementCycle, got status=%s err=%v", res.Status, err)
		}

		// Tampered proof bytes must wrap ErrOutputMismatch.
		rBadProof := baseReq
		rBadProof.EvidenceProofJSON = append(append([]byte(nil), proofJSON...), '\n')
		if res, err := nexumbridge.VerifySettledEvidence(rBadProof); err == nil || res.Status != nexumbridge.StatusRejected || !errors.Is(err, nexumbridge.ErrOutputMismatch) {
			t.Fatalf("tampered proof bytes expected ErrOutputMismatch, got status=%s err=%v", res.Status, err)
		}
	})

	t.Run("provisional_preview_rejected_even_when_require_terminal_false", func(t *testing.T) {
		prevBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, events, nexumbridge.BuildOptions{
			MethodPolicyDigest: policyDig,
			InitialInput:       &secretInit,
			ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
			ProvisionalPreview: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if prevBundle.Terminal.AuthoritativeTerminal {
			t.Fatal("ProvisionalPreview bundle must have AuthoritativeTerminal=false")
		}
		// Offline replay with requireTerminal=false verifies preview trace accuracy...
		if offRes, err := nexumbridge.VerifyOfflineReplay(prevBundle, priv, false); err != nil || offRes.Status != nexumbridge.StatusVerified {
			t.Fatalf("offline non-terminal preview check should verify trace fidelity, got status=%s err=%v", offRes.Status, err)
		}
		// ...but settled handoff authorization MUST ALWAYS reject even if RequireTerminal is false!
		prevJSON, _ := prevBundle.MarshalCanonicalJSON()
		hPrev, pinsPrev, _, _, _ := makeSettledHandoffFixture(
			t, goalID, "n2-preview", criteriaHash, acceptanceHash, methodHash, slot, prevJSON, true, 1,
		)
		headP, _ := hPrev.Terminal.Digest()
		resPrev, errPrev := nexumbridge.VerifySettledEvidence(nexumbridge.SettledHandoffRequest{
			Handoff:            hPrev,
			Pins:               pinsPrev,
			CriteriaHash:       criteriaHash,
			MethodPolicyDigest: policyDig,
			MethodHash:         methodHash,
			Slot:               slot,
			ExpectedHead:       headP,
			ExpectedSpecDigest: pinsPrev.ExpectedSpecDigest,
			EvidenceProofJSON:  prevJSON,
			PrivateInputs:      priv,
			RequireTerminal:    false,
		})
		if errPrev == nil || resPrev.Status != nexumbridge.StatusRejected || !errors.Is(errPrev, nexumbridge.ErrProvisionalNotAuthorized) {
			t.Fatalf("provisional preview settled handoff must fail with ErrProvisionalNotAuthorized even with RequireTerminal=false, got status=%s err=%v", resPrev.Status, errPrev)
		}
	})

	t.Run("consequence_empty_steps_and_self_observation_fail_closed", func(t *testing.T) {
		actor, _ := nex.NewIdentity()
		observer, _ := nex.NewIdentity()
		actorPub, _ := actor.Public()
		observerPub, _ := observer.Public()
		cInit := []byte("init")
		cKey := make([]byte, 32)
		_, _ = rand.Read(cKey)
		cPol := nex.Hash("c-pol")
		reduce := func(before, action, evidence []byte) ([]byte, error) { return append(before, action...), nil }

		// Empty Steps must NEVER report ConsequenceVerified=true.
		rEmpty := baseReq
		rEmpty.Consequence = &nexumbridge.ConsequenceAudit{
			Enabled:        true,
			Spec:           consequence.Spec{Actor: actorPub, Observer: observerPub, Policy: cPol, Initial: nex.Hash(cInit)},
			ExpectedPolicy: cPol,
			Steps:          nil,
			TrustedHead:    "",
			Initial:        cInit,
			Key:            cKey,
			Reduce:         reduce,
		}
		resEmpty, errEmpty := nexumbridge.VerifySettledEvidence(rEmpty)
		if errEmpty == nil || resEmpty.Status != nexumbridge.StatusUnverified || resEmpty.ConsequenceVerified || !errors.Is(errEmpty, nexumbridge.ErrMissingInput) {
			t.Fatalf("empty consequence steps must return StatusUnverified+ErrMissingInput, got status=%s verified=%v err=%v", resEmpty.Status, resEmpty.ConsequenceVerified, errEmpty)
		}

		// Self-observation (Actor == Observer) must be rejected.
		rSelfObs := baseReq
		rSelfObs.Consequence = &nexumbridge.ConsequenceAudit{
			Enabled:        true,
			Spec:           consequence.Spec{Actor: actorPub, Observer: actorPub, Policy: cPol, Initial: nex.Hash(cInit)},
			ExpectedPolicy: cPol,
			Steps:          nil,
			TrustedHead:    "",
			Initial:        cInit,
			Key:            cKey,
			Reduce:         reduce,
		}
		resSelf, errSelf := nexumbridge.VerifySettledEvidence(rSelfObs)
		if errSelf == nil || resSelf.Status != nexumbridge.StatusRejected || !errors.Is(errSelf, nexumbridge.ErrSubjectMismatch) {
			t.Fatalf("self-observing consequence audit must fail with ErrSubjectMismatch, got status=%s err=%v", resSelf.Status, errSelf)
		}

		// Non-empty steps with missing TrustedHead must fail with ErrHeadMismatch.
		st1, _, err := consequence.Append(
			consequence.Spec{Actor: actorPub, Observer: observerPub, Policy: cPol, Initial: nex.Hash(cInit)},
			nil, "", cInit, cKey, actor, observer, []byte("a"), []byte("e"), reduce,
		)
		if err != nil {
			t.Fatal(err)
		}
		rNoHead := baseReq
		rNoHead.Consequence = &nexumbridge.ConsequenceAudit{
			Enabled:        true,
			Spec:           consequence.Spec{Actor: actorPub, Observer: observerPub, Policy: cPol, Initial: nex.Hash(cInit)},
			ExpectedPolicy: cPol,
			Steps:          []consequence.Step{st1},
			TrustedHead:    "",
			Initial:        cInit,
			Key:            cKey,
			Reduce:         reduce,
		}
		resNoHead, errNoHead := nexumbridge.VerifySettledEvidence(rNoHead)
		if errNoHead == nil || resNoHead.Status != nexumbridge.StatusRejected || !errors.Is(errNoHead, nexumbridge.ErrHeadMismatch) {
			t.Fatalf("missing consequence TrustedHead must fail with ErrHeadMismatch, got status=%s err=%v", resNoHead.Status, errNoHead)
		}
	})

	t.Run("witness_dissent_cannot_be_bypassed", func(t *testing.T) {
		owner, _ := nex.NewIdentity()
		worker, _ := nex.NewIdentity()
		witness, _ := nex.NewIdentity()
		ownerPub, _ := owner.Public()
		workerPub, _ := worker.Public()
		witnessPub, _ := witness.Public()
		task := nex.TaskSpec{
			GoalID: goalID, Nonce: "n2-dissent", Purpose: "dissent test", Scope: "fari5app/nexumbridge",
			SpecificationHash: nex.Hash("spec"), AcceptanceHash: acceptanceHash,
			FailurePolicyHash: nex.Hash("fail"), Authority: ownerPub,
			Outputs: []string{slot}, FailureOutputs: []string{"failure"},
		}
		protoID := "fari5-dissent-" + nex.Hash("dissent")[:12]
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
			ModelFamily: "gemini", Digest: nex.Hash("rep-dissent"), Summary: "work", SubmittedAt: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		chal, _ := nex.ComputeReviewChallengeDigest(spec, "execute", report.Digest)
		dissentRev, err := nex.SignGradedReview(witness, nex.GradedReview{
			ProtocolID: protoID, StageID: "execute", TargetDigest: report.Digest, ReviewerID: witnessPub.ID(),
			ModelFamily: "anthropic", Severity: nex.SeverityCritical, Approve: false, Score: 0.10,
			Assessment: "blocking dissent", ChallengeDigest: chal,
		})
		if err != nil {
			t.Fatal(err)
		}
		transcript := nex.ProtocolV3Transcript{
			ProtocolID: protoID,
			Stages:     []nex.StageExecution{{StageID: "execute", Status: nex.QuorumRejected, Report: &report, Reviews: []nex.GradedReview{dissentRev}}},
		}
		tDig, _ := nex.ComputeProtocolV3TranscriptDigest(spec, transcript)
		sum := sha256.Sum256(proofJSON)
		ref := nex.ArtifactRef{Digest: hex.EncodeToString(sum[:]), Size: uint64(len(proofJSON)), MediaType: "application/json"}
		// Attempt to forge an accepted terminal binding despite the witness dissent in the transcript!
		forgedAcceptedTerm, err := nex.SignTaskTerminalBindingV3(owner, nex.TaskTerminalBindingV3{
			GoalID: goalID, TaskID: task.ID(), AuthorityID: ownerPub.ID(), WorkerID: workerPub.ID(),
			ProtocolID: protoID, SpecDigest: specDigest, TranscriptDigest: tDig,
			Generation: 1, FinalizedAtHeight: 12, SelectedStageID: "execute", SelectedReportDigest: report.Digest,
			ReasonHash: nex.Hash("override"), Outcome: nex.TaskAccepted, ProtocolPhase: "complete",
			ResolutionOutcome: "accept", WorkOutcome: nex.WorkCompleted, Disposition: nex.DispositionContinue,
			Artifacts: []nex.TaskArtifact{{Slot: slot, Digest: ref.Digest}},
			Manifest:  &nex.EvidenceManifest{MethodHash: methodHash, Outputs: []nex.NamedArtifact{{Name: slot, Ref: ref}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := nex.SignTaskClaimV3(owner, nex.TaskClaimV3{
			GoalID: goalID, TaskID: task.ID(), AuthorityID: ownerPub.ID(), WorkerID: workerPub.ID(),
			RequestID: "req-dissent", ProtocolID: protoID, SpecDigest: specDigest,
			ExpectedGeneration: 0, Generation: 1, LeaseUntilHeight: 50,
		})
		if err != nil {
			t.Fatal(err)
		}
		forgedHead, _ := forgedAcceptedTerm.Digest()
		forgedResult := nex.TaskResult{
			Lease: nex.TaskLease{
				GoalID: goalID, TaskID: task.ID(), ProtocolID: protoID, WorkerID: workerPub.ID(),
				RequestID: "req-dissent", Generation: 1, LeaseUntilHeight: 50,
			},
			Head:      forgedHead,
			Outcome:   nex.TaskAccepted,
			Artifacts: []nex.TaskArtifact{{Slot: slot, Digest: ref.Digest}},
		}
		forgedHandoff := nex.TaskHandoffV3{
			WireGeneration: nex.WireGenerationV3,
			WireSchema:     nex.WireSchemaV3,
			WireKind:       nex.WireKindTaskHandoffV3,
			Task:           task,
			Claim:          claim,
			Spec:           spec,
			Transcript:     transcript,
			Terminal:       forgedAcceptedTerm,
			Result:         forgedResult,
		}
		forgedPins := nex.TaskHandoffV3Pins{
			ExpectedTaskID:     task.ID(),
			ExpectedResultHash: nex.Hash(forgedResult),
			ExpectedGoalID:     goalID,
			ExpectedAuthority:  ownerPub.ID(),
			ExpectedSpecDigest: specDigest,
			MinGeneration:      1,
		}
		res, err := nexumbridge.VerifySettledEvidence(nexumbridge.SettledHandoffRequest{
			Handoff:            forgedHandoff,
			Pins:               forgedPins,
			CriteriaHash:       criteriaHash,
			MethodPolicyDigest: policyDig,
			MethodHash:         methodHash,
			Slot:               slot,
			ExpectedHead:       forgedHead,
			ExpectedSpecDigest: specDigest,
			EvidenceProofJSON:  proofJSON,
			PrivateInputs:      priv,
			RequireTerminal:    true,
		})
		if err == nil || res.Status != nexumbridge.StatusRejected {
			t.Fatalf("witness dissent override must be rejected, got status=%s err=%v", res.Status, err)
		}
	})
}

func TestCompiledFrontendStateMachineWithPrefixedImportsAndPrivateFailureRedaction(t *testing.T) {
	authIface := nex.Hash("compiled-auth-iface")
	authSrc := nex.Hash("compiled-auth-src")
	ledgerIface := nex.Hash("compiled-ledger-iface")
	ledgerSrc := nex.Hash("compiled-ledger-src")

	// Deliberately declare imports in reverse lexical order using standard toolchain "sha256:<hex>" pins.
	src := []byte(`fari 5
export application compiled_bridge_app
import "example.org/apps/ledger_core" interface "sha256:` + ledgerIface + `" source "sha256:` + ledgerSrc + `"
import "example.org/apps/auth_policy" interface "sha256:` + authIface + `" source "sha256:` + authSrc + `"

profile name "compiled_bridge_profile" max_loop_steps 1024 max_alloc_bytes 65536 max_call_depth 24 max_actors 4 max_pending_tickets 4

export record AppState
  label: Utf8<1, 64>
  count: UInt64
end

export choice AppEvent
  Commit(receipt: Utf8<1, 64>)
  Reject(secret: Utf8<1, 64>)
end

export fn init_app(seed: Utf8<1, 64>) -> AppState
  AppState { label: seed, count: 0u64 }
end

export fn step_app(st: AppState, ev: AppEvent) -> Result<(AppState, Utf8<1, 64>), Utf8<1, 64>>
  match ev
    Commit(receipt) -> Ok((AppState { label: receipt, count: st.count + 1u64 }, receipt))
    Reject(secret) -> Err(secret)
  end
end

state_machine
  init init_app
  step step_app
  input Utf8<1, 64>
  state AppState
  event AppEvent
  reply Utf8<1, 64>
  budget max_steps 256 max_calls 4 max_pending_tickets 4
  checkpoint state AppState pending_tickets 4 require_exact_pins true
end
`)

	cr, diags := frontend.Compile("compiled_bridge_app.fari", src)
	if diags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile failed: %s", diags.Error())
	}
	prog := cr.Program
	if len(prog.Imports) != 2 || !strings.HasPrefix(prog.Imports[0].InterfaceDigest, "sha256:") || !strings.HasPrefix(prog.Imports[0].SourceDigest, "sha256:") {
		t.Fatalf("expected frontend.Compile to preserve sha256:-prefixed imports, got %+v", prog.Imports)
	}

	secretSeed := eval.StringVal("SECRET_COMPILED_SEED")
	m, err := eval.Init(prog, secretSeed, nil)
	if err != nil {
		t.Fatalf("eval.Init compiled program: %v", err)
	}
	initCP, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}

	evCommit := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("AppEvent", "Commit", 1, eval.NamedValue{Name: "receipt", Value: eval.StringVal("SECRET_COMPILED_RECEIPT")}),
	}
	trCommit, err := m.Step(evCommit, nil)
	if err != nil || !trCommit.Accepted || trCommit.Reply.Kind != eval.ReplyTerminal {
		t.Fatalf("compiled Commit step failed: tr=%+v err=%v", trCommit, err)
	}

	policyDig := nex.Hash("compiled-frontend-policy")
	criteriaHash := nex.Hash("compiled-frontend-criteria")
	methodHash := nexumbridge.ComputeMethodHash(policyDig)
	const slot = "evidence"
	acceptanceHash := nexumbridge.ComputeAcceptanceHash(criteriaHash, methodHash, slot)

	bundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, []eval.AdmittedEvent{evCommit}, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretSeed,
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle(compiled): %v", err)
	}
	if len(bundle.Dependencies) != 2 ||
		bundle.Dependencies[0].Module != "example.org/apps/auth_policy" ||
		bundle.Dependencies[0].InterfaceDigest != authIface ||
		bundle.Dependencies[0].SourceDigest != authSrc ||
		bundle.Dependencies[1].Module != "example.org/apps/ledger_core" ||
		bundle.Dependencies[1].InterfaceDigest != ledgerIface ||
		bundle.Dependencies[1].SourceDigest != ledgerSrc {
		t.Fatalf("expected canonical sorted bare-hex dependencies, got %+v", bundle.Dependencies)
	}
	// Ensure caller prog.Imports was not mutated in place.
	if !strings.HasPrefix(prog.Imports[0].InterfaceDigest, "sha256:") {
		t.Fatalf("BuildReplayEvidenceBundle unexpectedly mutated prog.Imports: %+v", prog.Imports)
	}

	proofJSON, err := bundle.MarshalCanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRET_COMPILED_SEED", "SECRET_COMPILED_RECEIPT"} {
		if bytes.Contains(proofJSON, []byte(secret)) {
			t.Fatalf("compiled public receipt leaked %q", secret)
		}
	}

	priv := &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &initCP,
		InitialInput:      &secretSeed,
		Events:            []eval.AdmittedEvent{evCommit},
	}
	offRes, err := nexumbridge.VerifyOfflineReplay(bundle, priv, true)
	if err != nil || offRes.Status != nexumbridge.StatusVerified || offRes.InitialAnchor != nexumbridge.AnchorGenesisInitialInput {
		t.Fatalf("VerifyOfflineReplay(compiled) failed: res=%+v err=%v", offRes, err)
	}

	// Full N2 settled verification on the frontend.Compile program.
	goalID := nex.Hash("goal-compiled-bridge")
	handoff, pins, _, _, _ := makeSettledHandoffFixture(
		t, goalID, "compiled-ok", criteriaHash, acceptanceHash, methodHash, slot, proofJSON, true, 1,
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
		EvidenceProofJSON:  proofJSON,
		PrivateInputs:      priv,
	})
	if err != nil || settledRes.Status != nexumbridge.StatusVerified {
		t.Fatalf("VerifySettledEvidence(compiled) failed: res=%+v err=%v", settledRes, err)
	}

	// Changing one character in a compiled sha256:-prefixed import pin MUST fail closed with ErrPinMismatch.
	tamperedSrc := bytes.Replace(src, []byte(authSrc), []byte(nex.Hash("other-auth-src")), 1)
	crTamper, diagsTamper := frontend.Compile("compiled_bridge_app.fari", tamperedSrc)
	if diagsTamper.HasErrors() || crTamper == nil {
		t.Fatalf("compile tampered import: %s", diagsTamper.Error())
	}
	privTamper := *priv
	privTamper.Program = crTamper.Program
	if resT, errT := nexumbridge.VerifyOfflineReplay(bundle, &privTamper, true); errT == nil || resT.Status != nexumbridge.StatusRejected || !errors.Is(errT, nexumbridge.ErrPinMismatch) {
		t.Fatalf("tampered compiled import pin expected StatusRejected+ErrPinMismatch, got status=%s err=%v", resT.Status, errT)
	}

	// Compiling a program that omits the source pin on an import MUST still fail Build with ErrPinMismatch.
	noSrcPin := bytes.Replace(src, []byte(` source "sha256:`+authSrc+`"`), nil, 1)
	crNoSrc, diagsNoSrc := frontend.Compile("compiled_bridge_app.fari", noSrcPin)
	if diagsNoSrc.HasErrors() || crNoSrc == nil {
		t.Fatalf("compile interface-only import: %s", diagsNoSrc.Error())
	}
	mNoSrc, err := eval.Init(crNoSrc.Program, secretSeed, nil)
	if err != nil {
		t.Fatal(err)
	}
	cpNoSrc, _ := mNoSrc.Checkpoint()
	if _, _, err := nexumbridge.BuildReplayEvidenceBundle(crNoSrc.Program, cpNoSrc, []eval.AdmittedEvent{evCommit}, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretSeed,
	}); err == nil || !errors.Is(err, nexumbridge.ErrPinMismatch) {
		t.Fatalf("compiled import missing source digest expected ErrPinMismatch, got %v", err)
	}

	// Private failure redaction on compiled Err(secret): public receipt uses "result_err" and never leaks raw payload,
	// while reply_digest still binds the exact private failure payload during offline replay.
	evReject := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("AppEvent", "Reject", 2, eval.NamedValue{Name: "secret", Value: eval.StringVal("SECRET_COMPILED_FAIL_PAYLOAD")}),
	}
	failBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, initCP, []eval.AdmittedEvent{evReject}, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretSeed,
	})
	if err != nil {
		t.Fatalf("BuildReplayEvidenceBundle(compiled reject): %v", err)
	}
	if failBundle.Events[0].ReplyKind != eval.ReplyFailed || failBundle.Events[0].ReplyReason != "result_err" ||
		failBundle.Terminal.FinalReplyKind != eval.ReplyFailed || failBundle.Terminal.FinalReplyReason != "result_err" {
		t.Fatalf("expected sanitized result_err on compiled ReplyFailed, got event=%+v term=%+v", failBundle.Events[0], failBundle.Terminal)
	}
	failJSON, err := failBundle.MarshalCanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(failJSON, []byte("SECRET_COMPILED_FAIL_PAYLOAD")) {
		t.Fatalf("compiled failure receipt leaked SECRET_COMPILED_FAIL_PAYLOAD: %s", string(failJSON))
	}
	failPriv := &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &initCP,
		InitialInput:      &secretSeed,
		Events:            []eval.AdmittedEvent{evReject},
	}
	if rFail, errFail := nexumbridge.VerifyOfflineReplay(failBundle, failPriv, false); errFail != nil || rFail.Status != nexumbridge.StatusVerified {
		t.Fatalf("compiled failure trace verify (requireTerminal=false) failed: res=%+v err=%v", rFail, errFail)
	}
	// Altering the private failure payload must fail replay verification even though reply_reason is constant "result_err".
	evRejectOther := evReject.Clone()
	evRejectOther.Payload = eval.ChoiceVal("AppEvent", "Reject", 2, eval.NamedValue{Name: "secret", Value: eval.StringVal("DIFFERENT_FAIL_PAYLOAD")})
	otherPriv := *failPriv
	otherPriv.Events = []eval.AdmittedEvent{evRejectOther}
	if rDiff, errDiff := nexumbridge.VerifyOfflineReplay(failBundle, &otherPriv, false); errDiff == nil || rDiff.Status != nexumbridge.StatusRejected || !errors.Is(errDiff, nexumbridge.ErrTraceMismatch) {
		t.Fatalf("altered private failure payload must reject with ErrTraceMismatch, got status=%s err=%v", rDiff.Status, errDiff)
	}
}

func TestNonGenesisInterruptionAndRecoveryInitialAnchorGuarantees(t *testing.T) {
	const srcText = "fari 5\nexport application dispatch_bridge\n"
	prog := buildContinuationDispatchProgram(srcText, 10, "1")
	secretInit := eval.StringVal("RECOVERY_GENESIS_SEED")
	capsMap := map[string]bool{"dispatch:write": true}
	policyDig := nex.Hash("recovery-boundary-policy")

	// Execute across an interruption/checkpoint boundary:
	// Step 1 commits -> capture non-genesis midCP -> resume Steps 2..3 to terminal completion.
	m, err := eval.Init(prog, secretInit, &eval.MachineOptions{Capabilities: capsMap})
	if err != nil {
		t.Fatal(err)
	}
	genesisCP, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	ev1 := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("DispatchEvent", "StartJob", 1, eval.NamedValue{Name: "job", Value: eval.StringVal("SECRET_JOB_MID")}),
	}
	tr1, err := m.Step(ev1, nil)
	if err != nil || !tr1.Accepted || len(tr1.Requests) != 1 {
		t.Fatalf("Step 1 failed: tr=%+v err=%v", tr1, err)
	}
	midCP, err := m.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	req1 := tr1.Requests[0]
	ev2 := eval.AdmittedEvent{Seq: 2, Kind: eval.EventDispatchConfirmed, TimestampMS: 1100, TicketID: req1.TicketID, OperationID: req1.OperationID}
	ev3 := eval.AdmittedEvent{
		Seq: 3, Kind: eval.EventEffectResult, TimestampMS: 1200,
		TicketID: req1.TicketID, OperationID: req1.OperationID,
		Payload: eval.StringVal("SECRET_FINAL_RECEIPT"),
	}
	fullEvents := []eval.AdmittedEvent{ev1, ev2, ev3}
	suffixEvents := []eval.AdmittedEvent{ev2, ev3}

	// Side A (before interruption / genesis): InitialInput IS provable and anchors at AnchorGenesisInitialInput.
	fullBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, genesisCP, fullEvents, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretInit,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	})
	if err != nil {
		t.Fatalf("Build(genesis): %v", err)
	}
	fullRes, err := nexumbridge.VerifyOfflineReplay(fullBundle, &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &genesisCP,
		InitialInput:      &secretInit,
		Events:            fullEvents,
		ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
	}, true)
	if err != nil || fullRes.Status != nexumbridge.StatusVerified || fullRes.InitialAnchor != nexumbridge.AnchorGenesisInitialInput {
		t.Fatalf("Verify(genesis) failed: res=%+v err=%v", fullRes, err)
	}

	// Side B (after interruption / non-genesis midCP):
	// 1. Supplying InitialInput against non-genesis midCP MUST fail closed in Build (no unverified attestation).
	if _, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, midCP, suffixEvents, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		InitialInput:       &secretInit,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	}); err == nil || !errors.Is(err, nexumbridge.ErrPinMismatch) {
		t.Fatalf("Build(non-genesis + InitialInput) expected ErrPinMismatch, got %v", err)
	}

	// 2. Omitting InitialInput commits initial_checkpoint_state, recovers to the exact same final state,
	//    and explicitly reports AnchorNonGenesisCheckpointState to API callers.
	midBundle, _, err := nexumbridge.BuildReplayEvidenceBundle(prog, midCP, suffixEvents, nexumbridge.BuildOptions{
		MethodPolicyDigest: policyDig,
		ReplayOptions:      &eval.ReplayOptions{Capabilities: capsMap},
	})
	if err != nil {
		t.Fatalf("Build(non-genesis): %v", err)
	}
	if midBundle.InitialInputRef.Kind != "initial_checkpoint_state" {
		t.Fatalf("expected initial_checkpoint_state ref, got %q", midBundle.InitialInputRef.Kind)
	}
	if midBundle.Terminal.FinalStateDigest != fullBundle.Terminal.FinalStateDigest ||
		midBundle.Terminal.FinalCheckpointDigest != fullBundle.Terminal.FinalCheckpointDigest {
		t.Fatalf("recovered mid-run replay diverged from uninterrupted run: mid=%+v full=%+v", midBundle.Terminal, fullBundle.Terminal)
	}
	midPriv := &nexumbridge.PrivateReplayInputs{
		Program:           prog,
		InitialCheckpoint: &midCP,
		Events:            suffixEvents,
		ReplayOptions:     &eval.ReplayOptions{Capabilities: capsMap},
	}
	midRes, err := nexumbridge.VerifyOfflineReplay(midBundle, midPriv, true)
	if err != nil || midRes.Status != nexumbridge.StatusVerified || midRes.InitialAnchor != nexumbridge.AnchorNonGenesisCheckpointState {
		t.Fatalf("Verify(non-genesis) failed: res=%+v err=%v", midRes, err)
	}

	// 3. Passing an unprovable InitialInput to VerifyOfflineReplay on midCP MUST reject with ErrPinMismatch.
	midPrivWithInput := *midPriv
	midPrivWithInput.InitialInput = &secretInit
	if badRes, badErr := nexumbridge.VerifyOfflineReplay(midBundle, &midPrivWithInput, true); badErr == nil || badRes.Status != nexumbridge.StatusRejected || !errors.Is(badErr, nexumbridge.ErrPinMismatch) {
		t.Fatalf("Verify(non-genesis + InitialInput) expected StatusRejected+ErrPinMismatch, got status=%s err=%v", badRes.Status, badErr)
	}
}
