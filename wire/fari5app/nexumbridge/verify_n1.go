package nexumbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// PrivateReplayInputs supplies the off-receipt controlled inputs required by an
// independent offline verifier to recompute a fari.replay-evidence/1 bundle.
type PrivateReplayInputs struct {
	Program           *ir.Program
	InitialCheckpoint *eval.Checkpoint
	InitialInput      *eval.Value
	Events            []eval.AdmittedEvent
	EventPayloads     map[uint64]eval.Value
	ReplayOptions     *eval.ReplayOptions
}

// OfflineVerifyResult summarizes deterministic offline verification verdict and pins.
type OfflineVerifyResult struct {
	Status            VerificationStatus `json:"status"`
	Reasons           []string           `json:"reasons,omitempty"`
	ExecutionIdentity string             `json:"execution_identity,omitempty"`
	ComputedPins      ir.VersionPins     `json:"computed_pins"`
	ComputedTrace     *eval.ReplayTrace  `json:"-"`
}

// DecodeReplayEvidenceBundle strictly decodes raw JSON bytes into ReplayEvidenceBundle,
// rejecting unknown fields and trailing data.
func DecodeReplayEvidenceBundle(raw []byte) (*ReplayEvidenceBundle, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty evidence payload", ErrTamperedEvidence)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var bundle ReplayEvidenceBundle
	if err := dec.Decode(&bundle); err != nil {
		return nil, fmt.Errorf("%w: strict decode: %v", ErrTamperedEvidence, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing JSON data", ErrTamperedEvidence)
	}
	return &bundle, nil
}

// VerifyEvidenceStructure checks internal schema, digest, and redaction invariants on b.
// Structural validity alone NEVER authorizes execution correctness or settlement.
func VerifyEvidenceStructure(b *ReplayEvidenceBundle) error {
	if b == nil {
		return fmt.Errorf("%w: bundle is nil", ErrTamperedEvidence)
	}
	if b.Schema != ReplayEvidenceSchema {
		return fmt.Errorf("%w: schema %q != %q", ErrTamperedEvidence, b.Schema, ReplayEvidenceSchema)
	}
	if b.Method != ReplayMethodName {
		return fmt.Errorf("%w: method %q != %q", ErrMethodMismatch, b.Method, ReplayMethodName)
	}
	if b.MethodPolicyDigest == "" {
		return fmt.Errorf("%w: missing method policy digest", ErrPolicyMismatch)
	}
	if b.MethodHash != ComputeMethodHash(b.MethodPolicyDigest) {
		return fmt.Errorf("%w: method_hash mismatch", ErrMethodMismatch)
	}
	if b.VersionPins.InterfaceDigest == "" || b.VersionPins.PlanDigest == "" || b.ExecutionIdentity == "" {
		return fmt.Errorf("%w: missing required digest pin or execution identity", ErrPinMismatch)
	}
	if !b.InitialInputRef.Redacted || b.InitialInputRef.Digest == "" {
		return fmt.Errorf("%w: initial_input_ref must be redacted with non-empty digest", ErrTamperedEvidence)
	}
	var lastAcceptedSeq uint64
	for i, ev := range b.Events {
		if ev.Accepted && ev.Seq > 0 {
			if lastAcceptedSeq > 0 && ev.Seq <= lastAcceptedSeq {
				return fmt.Errorf("%w: non-monotonic accepted event seq at index %d (%d <= %d)", ErrTraceMismatch, i, ev.Seq, lastAcceptedSeq)
			}
			lastAcceptedSeq = ev.Seq
		}
		if ev.HasPayload && (ev.PayloadRef == nil || !ev.PayloadRef.Redacted || ev.PayloadRef.Digest == "") {
			return fmt.Errorf("%w: event %d missing redacted payload_ref digest", ErrTamperedEvidence, i)
		}
	}
	if len(b.Events) != b.Terminal.StepCount {
		return fmt.Errorf("%w: terminal step_count %d != events len %d", ErrTraceMismatch, b.Terminal.StepCount, len(b.Events))
	}
	if b.Terminal.AuthoritativeTerminal &&
		(len(b.Events) == 0 || !b.Events[len(b.Events)-1].Accepted || b.Terminal.FinalReplyKind != eval.ReplyTerminal) {
		return fmt.Errorf("%w: bundle claims authoritative terminal for non-terminal, empty, or rejected outcome", ErrProvisionalNotAuthorized)
	}
	if b.BundleDigest == "" || computeBundleDigest(b) != b.BundleDigest {
		return fmt.Errorf("%w: bundle_digest mismatch", ErrTamperedEvidence)
	}
	return nil
}

// VerifyOfflineReplay independently verifies b offline using private controlled inputs.
// Missing required inputs ALWAYS return StatusUnverified (never StatusVerified).
// Tampered pins, interface-compatible body edits, forged traces, or provisional previews
// (when requireTerminal is true) fail closed with StatusRejected.
func VerifyOfflineReplay(b *ReplayEvidenceBundle, priv *PrivateReplayInputs, requireTerminal bool) (*OfflineVerifyResult, error) {
	if err := VerifyEvidenceStructure(b); err != nil {
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if priv == nil || priv.Program == nil || priv.InitialCheckpoint == nil {
		err := fmt.Errorf("%w: missing program or initial checkpoint", ErrMissingInput)
		return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}}, err
	}
	if len(priv.Events) < len(b.Events) {
		err := fmt.Errorf("%w: missing events (%d supplied < %d expected)", ErrMissingInput, len(priv.Events), len(b.Events))
		return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}}, err
	}
	if len(priv.Events) > len(b.Events) {
		err := fmt.Errorf("%w: extra events (%d supplied > %d expected)", ErrTraceMismatch, len(priv.Events), len(b.Events))
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	if vr, diags := ir.Verify(priv.Program); diags.HasErrors() || !vr.Valid {
		err := fmt.Errorf("%w: program failed verification: %s", ErrPinMismatch, diags.Error())
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	pins := eval.ComputeVersionPins(priv.Program)
	deps := canonicalSortedImports(priv.Program.Imports)
	initCP := priv.InitialCheckpoint.Clone()
	if initCP.CheckpointDigest == "" {
		err := fmt.Errorf("%w: unsealed initial checkpoint", ErrMissingInput)
		return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}}, err
	}
	initStateDig := initCP.State.Digest()
	execID := ComputeExecutionIdentity(priv.Program, pins, deps, initStateDig)

	if pins != b.VersionPins {
		err := fmt.Errorf("%w: version_pins mismatch (got source=%s iface=%s plan=%s, want source=%s iface=%s plan=%s)",
			ErrPinMismatch, pins.SourceDigest, pins.InterfaceDigest, pins.PlanDigest,
			b.VersionPins.SourceDigest, b.VersionPins.InterfaceDigest, b.VersionPins.PlanDigest)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if !reflect.DeepEqual(priv.Program.Profile, b.CompilerProfile) {
		err := fmt.Errorf("%w: compiler_profile mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if !reflect.DeepEqual(deps, b.Dependencies) {
		err := fmt.Errorf("%w: dependency pins mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if execID != b.ExecutionIdentity {
		err := fmt.Errorf("%w: execution_identity mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if initCP.CheckpointDigest != b.InitialCheckpointHash || initStateDig != b.InitialStateDigest {
		err := fmt.Errorf("%w: initial checkpoint or state digest mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if b.InitialInputRef.Kind == "initial_input" && priv.InitialInput == nil {
		err := fmt.Errorf("%w: missing private initial input matching initial_input_ref", ErrMissingInput)
		return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if priv.InitialInput != nil {
		if valueDigest(*priv.InitialInput) != b.InitialInputRef.Digest {
			err := fmt.Errorf("%w: private initial input digest mismatch", ErrPinMismatch)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
	} else if valueDigest(initCP.State) != b.InitialInputRef.Digest {
		err := fmt.Errorf("%w: initial checkpoint state digest does not match initial_input_ref", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}

	// Reconstruct and verify event payloads against redacted commitments BEFORE replay.
	replayedEvents := make([]eval.AdmittedEvent, len(b.Events))
	for i, rec := range b.Events {
		ev := priv.Events[i].Clone()
		if ev.Seq != rec.Seq || ev.Kind != rec.Kind || ev.TimestampMS != rec.TimestampMS ||
			ev.Epoch != rec.Epoch || ev.TicketID != rec.TicketID || ev.OperationID != rec.OperationID ||
			ev.Reason != rec.Reason || ev.ReconcileOutcome != rec.ReconcileOutcome ||
			ev.ProofOfNonDelivery != rec.ProofOfNonDelivery {
			err := fmt.Errorf("%w: event[%d] metadata mismatch against bundle commitment", ErrTraceMismatch, i)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		if rec.HasPayload {
			if ev.Payload.Kind == "" {
				if p, ok := priv.EventPayloads[rec.Seq]; ok && p.Kind != "" {
					ev.Payload = p.Clone()
				} else {
					err := fmt.Errorf("%w: missing private payload for event seq %d", ErrMissingInput, rec.Seq)
					return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
				}
			}
			if valueDigest(ev.Payload) != rec.PayloadRef.Digest {
				err := fmt.Errorf("%w: event seq %d payload digest mismatch", ErrTraceMismatch, rec.Seq)
				return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
			}
		} else if ev.Payload.Kind != "" {
			err := fmt.Errorf("%w: unexpected payload supplied for payload-less event seq %d", ErrTraceMismatch, rec.Seq)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		replayedEvents[i] = ev
	}

	trace, mm, err := eval.Replay(priv.Program, initCP, replayedEvents, priv.ReplayOptions)
	if err != nil {
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if mm != nil {
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{mm.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, mm
	}
	if len(trace.Entries) != len(b.Events) {
		err := fmt.Errorf("%w: replayed step count %d != %d", ErrTraceMismatch, len(trace.Entries), len(b.Events))
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}

	for i, entry := range trace.Entries {
		rec := b.Events[i]
		tr := entry.Transition
		if tr.Accepted != rec.Accepted || tr.StateDigest != rec.ResultStateDigest || entry.CheckpointHash != rec.StepCheckpointHash {
			err := fmt.Errorf("%w: step %d state/checkpoint mismatch", ErrTraceMismatch, i)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
		}
		var repDig string
		if tr.Reply.Kind != eval.ReplyNone || tr.Reply.Value.Kind != "" {
			repDig = valueDigest(tr.Reply.Value)
		}
		if tr.Reply.Kind != rec.ReplyKind || tr.Reply.Reason != rec.ReplyReason || repDig != rec.ReplyDigest {
			err := fmt.Errorf("%w: step %d reply mismatch", ErrTraceMismatch, i)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
		}
		rejCode, rejReason := "", ""
		if tr.Rejection != nil {
			rejCode = string(tr.Rejection.Code)
			rejReason = string(tr.Rejection.Reason)
		}
		if rejCode != rec.RejectionCode || rejReason != rec.RejectionReason {
			err := fmt.Errorf("%w: step %d rejection mismatch (got %q/%q, want %q/%q)",
				ErrTraceMismatch, i, rejCode, rejReason, rec.RejectionCode, rec.RejectionReason)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
		}
	}

	if trace.TraceDigest != b.Terminal.TraceDigest ||
		trace.FinalCheckpoint.CheckpointDigest != b.Terminal.FinalCheckpointDigest ||
		trace.FinalCheckpoint.State.Digest() != b.Terminal.FinalStateDigest ||
		trace.FinalCheckpoint.Epoch != b.Terminal.FinalEpoch ||
		trace.FinalCheckpoint.ClockMS != b.Terminal.FinalClockMS ||
		trace.TotalUsage != b.Terminal.TotalUsage {
		err := fmt.Errorf("%w: terminal outcome digest or state mismatch", ErrTraceMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
	}

	gotPending := summarizePendingTickets(trace.FinalCheckpoint.PendingTickets)
	if !reflect.DeepEqual(gotPending, b.Terminal.PendingEffects) {
		err := fmt.Errorf("%w: pending effects summary mismatch", ErrTraceMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
	}

	var lastReplyKind eval.ReplyKind
	var lastReplyReason, lastReplyDig string
	if n := len(trace.Entries); n > 0 {
		lastRep := trace.Entries[n-1].Transition.Reply
		lastReplyKind = lastRep.Kind
		lastReplyReason = lastRep.Reason
		if lastRep.Kind != eval.ReplyNone || lastRep.Value.Kind != "" {
			lastReplyDig = valueDigest(lastRep.Value)
		}
	}
	if lastReplyKind != b.Terminal.FinalReplyKind || lastReplyReason != b.Terminal.FinalReplyReason || lastReplyDig != b.Terminal.FinalReplyDigest {
		err := fmt.Errorf("%w: terminal reply commitment mismatch", ErrTraceMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
	}
	lastAccepted := len(trace.Entries) > 0 && trace.Entries[len(trace.Entries)-1].Transition.Accepted
	if b.Terminal.AuthoritativeTerminal && (!lastAccepted || lastReplyKind != eval.ReplyTerminal) {
		err := fmt.Errorf("%w: bundle claims authoritative terminal for non-terminal, rejected, or empty trace (accepted=%v reply=%q)",
			ErrProvisionalNotAuthorized, lastAccepted, lastReplyKind)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
	}
	if requireTerminal && (!b.Terminal.AuthoritativeTerminal || !lastAccepted || lastReplyKind != eval.ReplyTerminal) {
		err := fmt.Errorf("%w: non-terminal, failed, cancelled, empty, or rejected outcome (accepted=%v reply=%q) cannot authorize terminal acceptance",
			ErrProvisionalNotAuthorized, lastAccepted, lastReplyKind)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
	}

	return &OfflineVerifyResult{
		Status:            StatusVerified,
		ExecutionIdentity: execID,
		ComputedPins:      pins,
		ComputedTrace:     trace,
	}, nil
}
