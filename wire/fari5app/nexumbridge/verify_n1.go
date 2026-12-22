package nexumbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// InitialAnchorKind classifies which verified starting commitment anchored offline replay.
// Bundles asserting "initial_input" are only accepted on unmigrated genesis checkpoints
// where eval.Init(prog, InitialInput) reproduces InitialCheckpoint.State exactly.
// Non-genesis and migrated checkpoints anchor directly on the sealed checkpoint state.
type InitialAnchorKind string

const (
	AnchorGenesisInitialInput       InitialAnchorKind = "genesis_initial_input"
	AnchorGenesisCheckpointState    InitialAnchorKind = "genesis_checkpoint_state"
	AnchorNonGenesisCheckpointState InitialAnchorKind = "non_genesis_checkpoint_state"
	AnchorMigratedCheckpointState   InitialAnchorKind = "migrated_checkpoint_state"
)

// PrivateReplayInputs supplies the off-receipt controlled inputs required by an
// independent offline verifier to recompute a fari.replay-evidence/1 bundle.
//
// Program must carry non-empty Source.Bytes (a hash-only Source without bytes returns
// StatusUnverified). InitialInput is required when bundle.InitialInputRef.Kind is
// "initial_input" and is rejected for non-genesis or migrated checkpoints.
type PrivateReplayInputs struct {
	Program           *ir.Program
	InitialCheckpoint *eval.Checkpoint
	InitialInput      *eval.Value
	Events            []eval.AdmittedEvent
	EventPayloads     map[uint64]eval.Value
	ReplayOptions     *eval.ReplayOptions
}

// OfflineVerifyResult summarizes deterministic offline verification verdict,
// initial-state anchor provenance, and computed program pins.
type OfflineVerifyResult struct {
	Status            VerificationStatus `json:"status"`
	Reasons           []string           `json:"reasons,omitempty"`
	InitialAnchor     InitialAnchorKind  `json:"initial_anchor,omitempty"`
	ExecutionIdentity string             `json:"execution_identity,omitempty"`
	ComputedPins      ir.VersionPins     `json:"computed_pins"`
	ComputedTrace     *eval.ReplayTrace  `json:"-"`
}

// DecodeReplayEvidenceBundle strictly decodes raw canonical JSON bytes into
// ReplayEvidenceBundle, rejecting null roots, duplicate keys (including case-variant
// duplicates matched case-insensitively by encoding/json), unknown fields, trailing
// data, and any non-canonical encoding.
func DecodeReplayEvidenceBundle(raw []byte) (*ReplayEvidenceBundle, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty evidence payload", ErrTamperedEvidence)
	}
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		return nil, err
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
	canon, err := bundle.MarshalCanonicalJSON()
	if err != nil {
		return nil, fmt.Errorf("%w: canonical re-encode: %v", ErrTamperedEvidence, err)
	}
	if !bytes.Equal(raw, canon) {
		return nil, fmt.Errorf("%w: evidence JSON is not in canonical form", ErrTamperedEvidence)
	}
	return &bundle, nil
}

func rejectDuplicateJSONKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: strict decode: %v", ErrTamperedEvidence, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return fmt.Errorf("%w: evidence payload must be a JSON object", ErrTamperedEvidence)
	}
	if err := checkJSONObjectUniqueKeys(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%w: trailing JSON data", ErrTamperedEvidence)
	}
	return nil
}

func checkJSONObjectUniqueKeys(dec *json.Decoder) error {
	seen := make(map[string]struct{})
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: strict decode: %v", ErrTamperedEvidence, err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return fmt.Errorf("%w: expected JSON object key string", ErrTamperedEvidence)
		}
		lower := strings.ToLower(key)
		if _, dup := seen[lower]; dup {
			return fmt.Errorf("%w: duplicate JSON key %q", ErrTamperedEvidence, key)
		}
		seen[lower] = struct{}{}
		if err := checkJSONValueUniqueKeys(dec); err != nil {
			return err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: strict decode: %v", ErrTamperedEvidence, err)
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return fmt.Errorf("%w: expected closing object delimiter", ErrTamperedEvidence)
	}
	return nil
}

func checkJSONValueUniqueKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: strict decode: %v", ErrTamperedEvidence, err)
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		return checkJSONObjectUniqueKeys(dec)
	case '[':
		for dec.More() {
			if err := checkJSONValueUniqueKeys(dec); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: strict decode: %v", ErrTamperedEvidence, err)
		}
		if ed, ok := endTok.(json.Delim); !ok || ed != ']' {
			return fmt.Errorf("%w: expected closing array delimiter", ErrTamperedEvidence)
		}
		return nil
	default:
		return fmt.Errorf("%w: unexpected JSON delimiter %q", ErrTamperedEvidence, string(d))
	}
}

func isValidEventKind(k eval.EventKind) bool {
	switch k {
	case eval.EventInput,
		eval.EventEffectResult,
		eval.EventPreDispatchRefusal,
		eval.EventDispatchConfirmed,
		eval.EventDeliveryUncertain,
		eval.EventReconcile,
		eval.EventCancelTicket,
		eval.EventTick,
		eval.EventAdvanceEpoch:
		return true
	default:
		return false
	}
}

func isValidReplyKind(k eval.ReplyKind) bool {
	switch k {
	case eval.ReplyNone,
		eval.ReplyProvisional,
		eval.ReplyTerminal,
		eval.ReplyAbstained,
		eval.ReplyCancelled,
		eval.ReplyFailed:
		return true
	default:
		return false
	}
}

func isValidTicketStatus(s eval.TicketStatus) bool {
	switch s {
	case eval.TicketPendingIntent,
		eval.TicketDispatched,
		eval.TicketUncertain,
		eval.TicketHeldForReconciliation,
		eval.TicketSettled,
		eval.TicketCancelled,
		eval.TicketRefused:
		return true
	default:
		return false
	}
}

// VerifyEvidenceStructure checks internal schema, pin, trace, digest, and redaction
// invariants on b. Structural validity alone NEVER authorizes execution correctness
// or settlement.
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
	if strings.TrimSpace(b.MethodPolicyDigest) == "" {
		return fmt.Errorf("%w: missing method policy digest", ErrPolicyMismatch)
	}
	if !isSHA256Hex(b.MethodHash) || b.MethodHash != ComputeMethodHash(b.MethodPolicyDigest) {
		return fmt.Errorf("%w: method_hash mismatch", ErrMethodMismatch)
	}
	if b.ABI != ir.ABI {
		return fmt.Errorf("%w: unsupported ABI %q (expected %q)", ErrPinMismatch, b.ABI, ir.ABI)
	}
	if b.Edition != ir.Edition {
		return fmt.Errorf("%w: missing or unsupported edition %q (expected %q)", ErrPinMismatch, b.Edition, ir.Edition)
	}
	if strings.TrimSpace(b.Module) == "" || b.Module != strings.TrimSpace(b.Module) {
		return fmt.Errorf("%w: missing or malformed module pin", ErrPinMismatch)
	}
	if err := validateVersionPinsComplete(b.VersionPins, "bundle.version_pins"); err != nil {
		return err
	}
	if strings.TrimSpace(b.CompilerProfile.Name) == "" || b.CompilerProfile.Name != strings.TrimSpace(b.CompilerProfile.Name) {
		return fmt.Errorf("%w: missing compiler_profile name pin", ErrPinMismatch)
	}
	if b.CompilerProfile.Name != b.VersionPins.CompilerProfile {
		return fmt.Errorf("%w: compiler_profile.name %q != version_pins.compiler_profile %q",
			ErrPinMismatch, b.CompilerProfile.Name, b.VersionPins.CompilerProfile)
	}
	if b.CompilerProfile.MaxLoopSteps == 0 || b.CompilerProfile.MaxTypeNodes == 0 {
		return fmt.Errorf("%w: compiler_profile bounds must be positive", ErrPinMismatch)
	}
	if err := validateDependencies(b.Dependencies, true); err != nil {
		return err
	}
	if !isSHA256Hex(b.InitialCheckpointHash) || !isSHA256Hex(b.InitialStateDigest) {
		return fmt.Errorf("%w: missing or malformed initial checkpoint/state digest pin", ErrPinMismatch)
	}
	wantExecID := computeExecutionIdentityFields(
		b.ABI, b.Edition, b.Module, b.VersionPins, b.CompilerProfile, b.Dependencies, b.InitialStateDigest,
	)
	if !isSHA256Hex(b.ExecutionIdentity) || b.ExecutionIdentity != wantExecID {
		return fmt.Errorf("%w: execution_identity mismatch", ErrPinMismatch)
	}
	if b.InitialInputRef.Kind != "initial_input" && b.InitialInputRef.Kind != "initial_checkpoint_state" {
		return fmt.Errorf("%w: invalid initial_input_ref kind %q", ErrTamperedEvidence, b.InitialInputRef.Kind)
	}
	if !b.InitialInputRef.Redacted || !isSHA256Hex(b.InitialInputRef.Digest) || b.InitialInputRef.ByteSize == 0 || strings.TrimSpace(b.InitialInputRef.EvidenceRef) == "" {
		return fmt.Errorf("%w: initial_input_ref must be redacted with valid digest, size, and evidence_ref", ErrTamperedEvidence)
	}
	if b.InitialInputRef.Kind == "initial_checkpoint_state" && b.InitialInputRef.Digest != b.InitialStateDigest {
		return fmt.Errorf("%w: initial_input_ref digest disagrees with initial_state_digest", ErrPinMismatch)
	}
	if b.Events == nil {
		return fmt.Errorf("%w: missing events trace array", ErrTraceMismatch)
	}
	if len(b.Events) != b.Terminal.StepCount {
		return fmt.Errorf("%w: terminal step_count %d != events len %d", ErrTraceMismatch, b.Terminal.StepCount, len(b.Events))
	}

	var lastAcceptedSeq uint64
	for i, ev := range b.Events {
		if ev.Kind == "" {
			return fmt.Errorf("%w: event %d missing kind", ErrTraceMismatch, i)
		}
		if ev.Accepted && !isValidEventKind(ev.Kind) {
			return fmt.Errorf("%w: accepted event %d has unknown kind %q", ErrTraceMismatch, i, ev.Kind)
		}
		if !isSHA256Hex(ev.ResultStateDigest) || !isSHA256Hex(ev.StepCheckpointHash) {
			return fmt.Errorf("%w: event %d missing or malformed state/checkpoint digest", ErrTraceMismatch, i)
		}
		if !isValidReplyKind(ev.ReplyKind) {
			return fmt.Errorf("%w: event %d has unknown reply_kind %q", ErrTraceMismatch, i, ev.ReplyKind)
		}
		if ev.ReplyKind == eval.ReplyFailed && ev.ReplyReason != redactedFailedReplyReason {
			return fmt.Errorf("%w: event %d failed reply_reason must be canonical %q", ErrTamperedEvidence, i, redactedFailedReplyReason)
		}
		if ev.ReplyKind != eval.ReplyNone && !isSHA256Hex(ev.ReplyDigest) {
			return fmt.Errorf("%w: event %d missing reply_digest for reply_kind %q", ErrTraceMismatch, i, ev.ReplyKind)
		}
		if ev.ReplyDigest != "" && !isSHA256Hex(ev.ReplyDigest) {
			return fmt.Errorf("%w: event %d malformed reply_digest", ErrTraceMismatch, i)
		}
		if ev.Accepted {
			if ev.RejectionCode != "" || ev.RejectionReason != "" {
				return fmt.Errorf("%w: accepted event %d carries rejection metadata", ErrTraceMismatch, i)
			}
			if ev.Seq > 0 {
				if lastAcceptedSeq > 0 && ev.Seq <= lastAcceptedSeq {
					return fmt.Errorf("%w: non-monotonic accepted event seq at index %d (%d <= %d)", ErrTraceMismatch, i, ev.Seq, lastAcceptedSeq)
				}
				lastAcceptedSeq = ev.Seq
			}
		} else {
			if ev.RejectionCode == "" || ev.RejectionReason == "" {
				return fmt.Errorf("%w: rejected event %d missing rejection code or reason", ErrTraceMismatch, i)
			}
		}
		if ev.HasPayload {
			if ev.PayloadRef == nil || ev.PayloadRef.Kind != "event_payload" || !ev.PayloadRef.Redacted ||
				!isSHA256Hex(ev.PayloadRef.Digest) || ev.PayloadRef.ByteSize == 0 || strings.TrimSpace(ev.PayloadRef.EvidenceRef) == "" {
				return fmt.Errorf("%w: event %d missing valid redacted payload_ref", ErrTamperedEvidence, i)
			}
		} else if ev.PayloadRef != nil {
			return fmt.Errorf("%w: payload-less event %d must not carry payload_ref", ErrTamperedEvidence, i)
		}
	}

	if !isSHA256Hex(b.Terminal.TraceDigest) {
		return fmt.Errorf("%w: missing or malformed terminal trace_digest", ErrTraceMismatch)
	}
	if !isSHA256Hex(b.Terminal.FinalCheckpointDigest) || !isSHA256Hex(b.Terminal.FinalStateDigest) {
		return fmt.Errorf("%w: missing or malformed terminal checkpoint/state digest", ErrTraceMismatch)
	}
	if !isValidReplyKind(b.Terminal.FinalReplyKind) {
		return fmt.Errorf("%w: unknown terminal final_reply_kind %q", ErrTraceMismatch, b.Terminal.FinalReplyKind)
	}
	if b.Terminal.FinalReplyKind == eval.ReplyFailed && b.Terminal.FinalReplyReason != redactedFailedReplyReason {
		return fmt.Errorf("%w: terminal failed final_reply_reason must be canonical %q", ErrTamperedEvidence, redactedFailedReplyReason)
	}
	if b.Terminal.FinalReplyKind != eval.ReplyNone && !isSHA256Hex(b.Terminal.FinalReplyDigest) {
		return fmt.Errorf("%w: missing terminal final_reply_digest", ErrTraceMismatch)
	}
	if b.Terminal.FinalReplyDigest != "" && !isSHA256Hex(b.Terminal.FinalReplyDigest) {
		return fmt.Errorf("%w: malformed terminal final_reply_digest", ErrTraceMismatch)
	}
	if len(b.Events) == 0 {
		if b.Terminal.FinalCheckpointDigest != b.InitialCheckpointHash || b.Terminal.FinalStateDigest != b.InitialStateDigest {
			return fmt.Errorf("%w: empty trace terminal digests disagree with initial checkpoint/state", ErrTraceMismatch)
		}
		if b.Terminal.FinalReplyKind != eval.ReplyNone || b.Terminal.FinalReplyReason != "" || b.Terminal.FinalReplyDigest != "" {
			return fmt.Errorf("%w: empty trace must not carry terminal reply", ErrTraceMismatch)
		}
	} else {
		last := b.Events[len(b.Events)-1]
		if b.Terminal.FinalCheckpointDigest != last.StepCheckpointHash || b.Terminal.FinalStateDigest != last.ResultStateDigest {
			return fmt.Errorf("%w: terminal digests disagree with final trace event", ErrTraceMismatch)
		}
		if b.Terminal.FinalReplyKind != last.ReplyKind || b.Terminal.FinalReplyReason != last.ReplyReason || b.Terminal.FinalReplyDigest != last.ReplyDigest {
			return fmt.Errorf("%w: terminal reply disagrees with final trace event", ErrTraceMismatch)
		}
	}

	seenTickets := make(map[string]struct{}, len(b.Terminal.PendingEffects))
	for i, pe := range b.Terminal.PendingEffects {
		if pe.TicketID == "" || pe.OperationID == "" || pe.Effect == "" || !isValidTicketStatus(pe.Status) || !isSHA256Hex(pe.RequestDigest) {
			return fmt.Errorf("%w: malformed pending_effects[%d] summary", ErrTraceMismatch, i)
		}
		if pe.ResultDigest != "" && !isSHA256Hex(pe.ResultDigest) {
			return fmt.Errorf("%w: malformed pending_effects[%d] result_digest", ErrTraceMismatch, i)
		}
		if _, dup := seenTickets[pe.TicketID]; dup {
			return fmt.Errorf("%w: duplicate pending_effects ticket_id %q", ErrTraceMismatch, pe.TicketID)
		}
		seenTickets[pe.TicketID] = struct{}{}
		if i > 0 {
			prev := b.Terminal.PendingEffects[i-1]
			if prev.TicketID > pe.TicketID || (prev.TicketID == pe.TicketID && prev.OperationID > pe.OperationID) {
				return fmt.Errorf("%w: pending_effects not in canonical sorted order", ErrTraceMismatch)
			}
		}
	}

	if b.Terminal.AuthoritativeTerminal &&
		(len(b.Events) == 0 || !b.Events[len(b.Events)-1].Accepted || b.Terminal.FinalReplyKind != eval.ReplyTerminal) {
		return fmt.Errorf("%w: bundle claims authoritative terminal for non-terminal, empty, or rejected outcome", ErrProvisionalNotAuthorized)
	}
	if !isSHA256Hex(b.BundleDigest) || computeBundleDigest(b) != b.BundleDigest {
		return fmt.Errorf("%w: bundle_digest mismatch", ErrTamperedEvidence)
	}
	return nil
}

// VerifyOfflineReplay independently verifies b offline using private controlled inputs.
// Missing required inputs ALWAYS return StatusUnverified (never StatusVerified).
// Tampered pins, interface-compatible body edits, forged traces, inconsistent inputs,
// or provisional previews (when requireTerminal is true) fail closed with StatusRejected.
// Replay runs strictly offline with zero live application effect execution.
func VerifyOfflineReplay(b *ReplayEvidenceBundle, priv *PrivateReplayInputs, requireTerminal bool) (*OfflineVerifyResult, error) {
	if err := VerifyEvidenceStructure(b); err != nil {
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if priv == nil || priv.Program == nil || priv.InitialCheckpoint == nil {
		err := fmt.Errorf("%w: missing program or initial checkpoint", ErrMissingInput)
		return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}}, err
	}
	if priv.Program.Source == nil || len(priv.Program.Source.Bytes) == 0 {
		err := fmt.Errorf("%w: missing program source bytes", ErrMissingInput)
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
	if err := validateProgramPins(priv.Program); err != nil {
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	pins := eval.ComputeVersionPins(priv.Program)
	deps := canonicalSortedImports(priv.Program.Imports)
	initCP := priv.InitialCheckpoint.Clone()
	if initCP.CheckpointDigest == "" {
		err := fmt.Errorf("%w: unsealed initial checkpoint", ErrMissingInput)
		return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}}, err
	}

	if priv.Program.ABI != b.ABI || priv.Program.Edition != b.Edition || priv.Program.Module != b.Module {
		err := fmt.Errorf("%w: program abi/edition/module mismatch (%s/%s/%s != %s/%s/%s)",
			ErrPinMismatch, priv.Program.ABI, priv.Program.Edition, priv.Program.Module, b.ABI, b.Edition, b.Module)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ComputedPins: pins}, err
	}
	if pins != b.VersionPins {
		err := fmt.Errorf("%w: version_pins mismatch (got source=%s iface=%s plan=%s schema=%s profile=%s, want source=%s iface=%s plan=%s schema=%s profile=%s)",
			ErrPinMismatch,
			pins.SourceDigest, pins.InterfaceDigest, pins.PlanDigest, pins.SchemaVersion, pins.CompilerProfile,
			b.VersionPins.SourceDigest, b.VersionPins.InterfaceDigest, b.VersionPins.PlanDigest, b.VersionPins.SchemaVersion, b.VersionPins.CompilerProfile)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ComputedPins: pins}, err
	}
	if !reflect.DeepEqual(priv.Program.Profile, b.CompilerProfile) {
		err := fmt.Errorf("%w: compiler_profile mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ComputedPins: pins}, err
	}
	if !reflect.DeepEqual(deps, b.Dependencies) {
		err := fmt.Errorf("%w: dependency pins mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ComputedPins: pins}, err
	}

	effectiveInit, migrated, err := resolveInitialCheckpoint(priv.Program, initCP, pins, priv.ReplayOptions)
	if err != nil {
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ComputedPins: pins}, err
	}
	initStateDig := effectiveInit.State.Digest()
	execID := ComputeExecutionIdentity(priv.Program, pins, deps, initStateDig)
	if execID != b.ExecutionIdentity {
		err := fmt.Errorf("%w: execution_identity mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}
	if effectiveInit.CheckpointDigest != b.InitialCheckpointHash || initStateDig != b.InitialStateDigest {
		err := fmt.Errorf("%w: initial checkpoint or state digest mismatch", ErrPinMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
	}

	var initialAnchor InitialAnchorKind
	switch b.InitialInputRef.Kind {
	case "initial_input":
		if migrated || !isGenesisCheckpoint(effectiveInit) {
			err := fmt.Errorf("%w: initial_input_ref kind %q is invalid for a non-genesis or migrated checkpoint", ErrPinMismatch, b.InitialInputRef.Kind)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		if priv.InitialInput == nil {
			err := fmt.Errorf("%w: missing private initial input matching initial_input_ref", ErrMissingInput)
			return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		if priv.InitialInput.Kind == "" {
			err := fmt.Errorf("%w: private initial input has empty kind", ErrPinMismatch)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		inDig, inSize, digErr := valueDigestAndSize(*priv.InitialInput)
		if digErr != nil || inDig != b.InitialInputRef.Digest || inSize != b.InitialInputRef.ByteSize {
			err := fmt.Errorf("%w: private initial input digest or size mismatch", ErrPinMismatch)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		if err := verifyInitialInputConsistency(priv.Program, effectiveInit, *priv.InitialInput, priv.ReplayOptions, migrated); err != nil {
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		initialAnchor = AnchorGenesisInitialInput
	case "initial_checkpoint_state":
		stDig, stSize, digErr := valueDigestAndSize(effectiveInit.State)
		if digErr != nil || stDig != b.InitialInputRef.Digest || stSize != b.InitialInputRef.ByteSize {
			err := fmt.Errorf("%w: initial checkpoint state digest or size does not match initial_input_ref", ErrPinMismatch)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
		if priv.InitialInput != nil {
			if err := verifyInitialInputConsistency(priv.Program, effectiveInit, *priv.InitialInput, priv.ReplayOptions, migrated); err != nil {
				return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
			}
		}
		switch {
		case migrated:
			initialAnchor = AnchorMigratedCheckpointState
		case !isGenesisCheckpoint(effectiveInit):
			initialAnchor = AnchorNonGenesisCheckpointState
		default:
			initialAnchor = AnchorGenesisCheckpointState
		}
	}

	// Reconstruct and verify event payloads against redacted commitments BEFORE replay.
	replayedEvents := make([]eval.AdmittedEvent, len(b.Events))
	payloadSeqs := make(map[uint64]struct{}, len(b.Events))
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
			payloadSeqs[rec.Seq] = struct{}{}
			if p, ok := priv.EventPayloads[rec.Seq]; ok {
				if p.Kind == "" {
					err := fmt.Errorf("%w: empty payload entry in event_payloads for seq %d", ErrTraceMismatch, rec.Seq)
					return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
				}
				if ev.Payload.Kind == "" {
					ev.Payload = p.Clone()
				} else if valueDigest(ev.Payload) != valueDigest(p) {
					err := fmt.Errorf("%w: conflicting payload between events[%d] and event_payloads[%d]", ErrTraceMismatch, i, rec.Seq)
					return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
				}
			}
			if ev.Payload.Kind == "" {
				err := fmt.Errorf("%w: missing private payload for event seq %d", ErrMissingInput, rec.Seq)
				return &OfflineVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
			}
			pDig, pSize, digErr := valueDigestAndSize(ev.Payload)
			if digErr != nil || pDig != rec.PayloadRef.Digest || pSize != rec.PayloadRef.ByteSize {
				err := fmt.Errorf("%w: event seq %d payload digest or size mismatch", ErrTraceMismatch, rec.Seq)
				return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
			}
		} else {
			if ev.Payload.Kind != "" {
				err := fmt.Errorf("%w: unexpected payload supplied for payload-less event seq %d", ErrTraceMismatch, rec.Seq)
				return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
			}
			if _, ok := priv.EventPayloads[rec.Seq]; ok {
				err := fmt.Errorf("%w: unexpected event_payloads entry for payload-less event seq %d", ErrTraceMismatch, rec.Seq)
				return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
			}
		}
		replayedEvents[i] = ev
	}
	for seq := range priv.EventPayloads {
		if _, ok := payloadSeqs[seq]; !ok {
			err := fmt.Errorf("%w: extraneous event_payloads entry for seq %d not present in bundle", ErrTraceMismatch, seq)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, err
		}
	}

	trace, mm, err := eval.Replay(priv.Program, initCP, replayedEvents, priv.ReplayOptions)
	if err != nil {
		var evalErr *eval.EvalError
		if errors.As(err, &evalErr) && evalErr.Code == eval.ErrPinMismatch {
			wrapped := fmt.Errorf("%w: %w", ErrPinMismatch, err)
			return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{wrapped.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, wrapped
		}
		wrapped := fmt.Errorf("%w: %w", ErrTraceMismatch, err)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{wrapped.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, wrapped
	}
	if mm != nil {
		wrapped := fmt.Errorf("%w: %w", ErrTraceMismatch, mm)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{wrapped.Error()}, ExecutionIdentity: execID, ComputedPins: pins}, wrapped
	}
	if !isSHA256Hex(trace.TraceDigest) || trace.InitialCheckpointHash != b.InitialCheckpointHash {
		err := fmt.Errorf("%w: replayed trace header or digest mismatch", ErrTraceMismatch)
		return &OfflineVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, ExecutionIdentity: execID, ComputedPins: pins, ComputedTrace: trace}, err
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
		repKind, repReason, repDig := publicReplySummary(tr.Reply)
		if repKind != rec.ReplyKind || repReason != rec.ReplyReason || repDig != rec.ReplyDigest {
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
		lastReplyKind, lastReplyReason, lastReplyDig = publicReplySummary(trace.Entries[n-1].Transition.Reply)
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
		InitialAnchor:     initialAnchor,
		ExecutionIdentity: execID,
		ComputedPins:      pins,
		ComputedTrace:     trace,
	}, nil
}
