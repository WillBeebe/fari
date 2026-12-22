package nexumbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	// ReplayEvidenceSchema identifies the versioned N1 evidence bundle schema.
	ReplayEvidenceSchema = "fari.replay-evidence/1"

	// ReplayMethodName is the canonical method identifier committed in MethodHash.
	ReplayMethodName = "fari.replay-evidence/v1"

	replayEvidenceDigestDomain = "fari/nexum/replay-evidence/1"
	executionIdentityDomain    = "fari/nexum/execution-identity/1"

	// redactedFailedReplyReason is the fixed public reply_reason published whenever
	// a transition returns eval.ReplyFailed, preventing raw private Err payloads
	// (which eval renders via Value.String()) from leaking into public receipts.
	redactedFailedReplyReason = "result_err"
)

// VerificationStatus classifies the outcome of offline replay and settled verification.
type VerificationStatus string

const (
	StatusVerified   VerificationStatus = "verified"
	StatusUnverified VerificationStatus = "unverified"
	StatusRejected   VerificationStatus = "rejected"
)

var (
	ErrMissingInput             = errors.New("nexumbridge: unverified due to missing required verification input")
	ErrPinMismatch              = errors.New("nexumbridge: version pin or execution identity mismatch")
	ErrTamperedEvidence         = errors.New("nexumbridge: malformed or tampered replay evidence bundle")
	ErrProvisionalNotAuthorized = errors.New("nexumbridge: provisional preview or unaccepted outcome cannot authorize settlement")
	ErrFutureSettlementCycle    = errors.New("nexumbridge: self-referential future settlement reference rejected")
	ErrMethodMismatch           = errors.New("nexumbridge: required method commitment mismatch")
	ErrPolicyMismatch           = errors.New("nexumbridge: method policy or acceptance criteria mismatch")
	ErrSubjectMismatch          = errors.New("nexumbridge: task/goal/authority subject mismatch")
	ErrGenerationMismatch       = errors.New("nexumbridge: task generation mismatch")
	ErrOutputMismatch           = errors.New("nexumbridge: proof output slot or artifact digest mismatch")
	ErrTraceMismatch            = errors.New("nexumbridge: replay trace or state transition mismatch")
	ErrHeadMismatch             = errors.New("nexumbridge: trusted head or terminal digest mismatch")
)

// EvidenceDigestRef commits to controlled evidence bytes by SHA-256 digest without
// embedding sensitive raw inputs or payloads into public evidence receipts.
type EvidenceDigestRef struct {
	Kind        string `json:"kind"`
	Digest      string `json:"digest"`
	ByteSize    uint64 `json:"byte_size"`
	Redacted    bool   `json:"redacted"`
	EvidenceRef string `json:"evidence_ref,omitempty"`
}

// RedactedEventRecord records an admitted event's deterministic ordering metadata and
// payload digest commitment without raw private payload content.
type RedactedEventRecord struct {
	Seq                uint64             `json:"seq"`
	Kind               eval.EventKind     `json:"kind"`
	TimestampMS        int64              `json:"timestamp_ms"`
	Epoch              uint64             `json:"epoch,omitempty"`
	TicketID           string             `json:"ticket_id,omitempty"`
	OperationID        string             `json:"operation_id,omitempty"`
	Reason             string             `json:"reason,omitempty"`
	ReconcileOutcome   string             `json:"reconcile_outcome,omitempty"`
	ProofOfNonDelivery bool               `json:"proof_of_non_delivery,omitempty"`
	HasPayload         bool               `json:"has_payload"`
	PayloadRef         *EvidenceDigestRef `json:"payload_ref,omitempty"`
	Accepted           bool               `json:"accepted"`
	ResultStateDigest  string             `json:"result_state_digest"`
	ReplyKind          eval.ReplyKind     `json:"reply_kind,omitempty"`
	ReplyReason        string             `json:"reply_reason,omitempty"`
	ReplyDigest        string             `json:"reply_digest,omitempty"`
	RejectionCode      string             `json:"rejection_code,omitempty"`
	RejectionReason    string             `json:"rejection_reason,omitempty"`
	StepCheckpointHash string             `json:"step_checkpoint_hash"`
}

// PendingEffectSummary commits to each tracked effect ticket at termination without
// leaking sensitive raw request or result values.
type PendingEffectSummary struct {
	TicketID       string            `json:"ticket_id"`
	OperationID    string            `json:"operation_id"`
	Effect         string            `json:"effect"`
	Capability     string            `json:"capability"`
	RequestDigest  string            `json:"request_digest"`
	Status         eval.TicketStatus `json:"status"`
	Epoch          uint64            `json:"epoch"`
	Attempt        uint64            `json:"attempt"`
	DeadlineMS     uint64            `json:"deadline_ms"`
	ContinuationID string            `json:"continuation_id,omitempty"`
	Compensation   bool              `json:"compensation,omitempty"`
	ResultDigest   string            `json:"result_digest,omitempty"`
}

// TerminalOutcomeSummary binds the final deterministic replay state, trace digest,
// usage, pending-effect accounting, and whether the outcome is authoritative terminal.
type TerminalOutcomeSummary struct {
	StepCount             int                    `json:"step_count"`
	FinalEpoch            uint64                 `json:"final_epoch"`
	FinalClockMS          int64                  `json:"final_clock_ms"`
	FinalCheckpointDigest string                 `json:"final_checkpoint_digest"`
	FinalStateDigest      string                 `json:"final_state_digest"`
	FinalReplyKind        eval.ReplyKind         `json:"final_reply_kind,omitempty"`
	FinalReplyReason      string                 `json:"final_reply_reason,omitempty"`
	FinalReplyDigest      string                 `json:"final_reply_digest,omitempty"`
	TraceDigest           string                 `json:"trace_digest"`
	TotalUsage            eval.Usage             `json:"total_usage"`
	PendingEffects        []PendingEffectSummary `json:"pending_effects,omitempty"`
	AuthoritativeTerminal bool                   `json:"authoritative_terminal"`
}

// ReplayEvidenceBundle is the public, versioned fari.replay-evidence/1 receipt.
// All private initial inputs, event payloads, and effect request/result bodies are
// kept private and referenced exclusively by SHA-256 digests.
type ReplayEvidenceBundle struct {
	Schema                string                 `json:"schema"`
	Method                string                 `json:"method"`
	MethodPolicyDigest    string                 `json:"method_policy_digest"`
	MethodHash            string                 `json:"method_hash"`
	ABI                   string                 `json:"abi"`
	Edition               string                 `json:"edition"`
	Module                string                 `json:"module"`
	VersionPins           ir.VersionPins         `json:"version_pins"`
	CompilerProfile       ir.Profile             `json:"compiler_profile"`
	Dependencies          []ir.ImportPin         `json:"dependencies,omitempty"`
	ExecutionIdentity     string                 `json:"execution_identity"`
	InitialCheckpointHash string                 `json:"initial_checkpoint_hash"`
	InitialStateDigest    string                 `json:"initial_state_digest"`
	InitialInputRef       EvidenceDigestRef      `json:"initial_input_ref"`
	Events                []RedactedEventRecord  `json:"events"`
	Terminal              TerminalOutcomeSummary `json:"terminal"`
	BundleDigest          string                 `json:"bundle_digest"`
}

// BuildOptions configures public replay-evidence bundle construction.
//
// InitialInput may only be supplied when initCP is an unmigrated genesis checkpoint
// whose state equals eval.Init(prog, *InitialInput). For non-genesis (mid-run) or
// migrated checkpoints, omit InitialInput so the bundle commits directly to
// initial_checkpoint_state without asserting unverifiable genesis provenance.
type BuildOptions struct {
	MethodPolicyDigest string
	InitialInput       *eval.Value
	ControlledInputRef string
	ReplayOptions      *eval.ReplayOptions
	ProvisionalPreview bool
}

// ComputeMethodHash returns the Nexum V3 required-method hash binding ReplayMethodName
// and an explicit domain policy digest.
func ComputeMethodHash(policyDigest string) string {
	return nex.Hash([2]string{ReplayMethodName, policyDigest})
}

// ComputeAcceptanceHash computes the Nexum V3 required-method TaskSpec.AcceptanceHash
// commitment: Hash([4]string{"nex/required-method/v1", criteriaHash, methodHash, slot}).
func ComputeAcceptanceHash(criteriaHash, methodHash, slot string) string {
	return nex.Hash([4]string{"nex/required-method/v1", criteriaHash, methodHash, slot})
}

// ComputeExecutionIdentity returns a domain-separated SHA-256 commitment over source,
// interface, plan (bodies/continuations), schema/profile, dependencies, and initial state digest.
// An interface-compatible body edit preserves InterfaceDigest while changing PlanDigest
// and therefore changes ExecutionIdentity.
func ComputeExecutionIdentity(prog *ir.Program, pins ir.VersionPins, deps []ir.ImportPin, initStateDigest string) string {
	if prog == nil {
		return ""
	}
	return computeExecutionIdentityFields(prog.ABI, prog.Edition, prog.Module, pins, prog.Profile, deps, initStateDigest)
}

func computeExecutionIdentityFields(
	abi, edition, module string,
	pins ir.VersionPins,
	profile ir.Profile,
	deps []ir.ImportPin,
	initStateDigest string,
) string {
	sortedDeps := canonicalSortedImports(deps)
	return nex.Hash(struct {
		Domain          string         `json:"domain"`
		ABI             string         `json:"abi"`
		Edition         string         `json:"edition"`
		Module          string         `json:"module"`
		VersionPins     ir.VersionPins `json:"version_pins"`
		CompilerProfile ir.Profile     `json:"compiler_profile"`
		Dependencies    []ir.ImportPin `json:"dependencies,omitempty"`
		InitStateDigest string         `json:"init_state_digest"`
	}{
		Domain:          executionIdentityDomain,
		ABI:             abi,
		Edition:         edition,
		Module:          module,
		VersionPins:     pins,
		CompilerProfile: profile,
		Dependencies:    sortedDeps,
		InitStateDigest: initStateDigest,
	})
}

// BuildReplayEvidenceBundle replays recorded events offline from initCP against prog and
// produces a canonical fari.replay-evidence/1 receipt with private payloads redacted.
// It performs zero live application effect execution.
func BuildReplayEvidenceBundle(
	prog *ir.Program,
	initCP eval.Checkpoint,
	events []eval.AdmittedEvent,
	opts BuildOptions,
) (*ReplayEvidenceBundle, *eval.ReplayTrace, error) {
	if prog == nil {
		return nil, nil, fmt.Errorf("%w: program is nil", ErrMissingInput)
	}
	if vr, diags := ir.Verify(prog); diags.HasErrors() || !vr.Valid {
		return nil, nil, fmt.Errorf("%w: invalid program: %s", ErrTamperedEvidence, diags.Error())
	}
	if err := validateProgramPins(prog); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(opts.MethodPolicyDigest) == "" {
		return nil, nil, fmt.Errorf("%w: empty method policy digest", ErrPolicyMismatch)
	}
	if opts.ControlledInputRef != "" && strings.TrimSpace(opts.ControlledInputRef) == "" {
		return nil, nil, fmt.Errorf("%w: whitespace-only controlled_input_ref", ErrTamperedEvidence)
	}
	if initCP.State.Kind == "" {
		return nil, nil, fmt.Errorf("%w: initial checkpoint state is empty", ErrTamperedEvidence)
	}

	sealedInit := initCP.Clone()
	if sealedInit.CheckpointDigest == "" {
		var err error
		sealedInit, err = eval.SealCheckpoint(sealedInit)
		if err != nil {
			return nil, nil, err
		}
	}

	pins := eval.ComputeVersionPins(prog)
	effectiveInit, migrated, err := resolveInitialCheckpoint(prog, sealedInit, pins, opts.ReplayOptions)
	if err != nil {
		return nil, nil, err
	}

	if opts.InitialInput != nil {
		if err := verifyInitialInputConsistency(prog, effectiveInit, *opts.InitialInput, opts.ReplayOptions, migrated); err != nil {
			return nil, nil, err
		}
	}

	trace, mm, err := eval.Replay(prog, sealedInit, events, opts.ReplayOptions)
	if err != nil {
		return nil, nil, err
	}
	if mm != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrTraceMismatch, mm)
	}
	if !isSHA256Hex(trace.TraceDigest) {
		return nil, nil, fmt.Errorf("%w: replay produced missing or invalid trace_digest", ErrTraceMismatch)
	}
	if trace.InitialCheckpointHash != effectiveInit.CheckpointDigest {
		return nil, nil, fmt.Errorf("%w: initial checkpoint hash mismatch (%s != %s)",
			ErrPinMismatch, trace.InitialCheckpointHash, effectiveInit.CheckpointDigest)
	}

	deps := canonicalSortedImports(prog.Imports)
	initStateDig := effectiveInit.State.Digest()
	execID := ComputeExecutionIdentity(prog, pins, deps, initStateDig)
	methodHash := ComputeMethodHash(opts.MethodPolicyDigest)

	initRefKind := "initial_checkpoint_state"
	initVal := effectiveInit.State
	if opts.InitialInput != nil {
		initRefKind = "initial_input"
		initVal = *opts.InitialInput
	}
	initRef, err := makeValueDigestRef(initRefKind, initVal, opts.ControlledInputRef)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: initial input commitment failed: %v", ErrTamperedEvidence, err)
	}

	redactedEvents := make([]RedactedEventRecord, len(trace.Entries))
	for i, entry := range trace.Entries {
		ev := entry.Event
		tr := entry.Transition
		hasPayload := ev.Payload.Kind != ""
		var pRef *EvidenceDigestRef
		if hasPayload {
			ref, refErr := makeValueDigestRef("event_payload", ev.Payload, "")
			if refErr != nil {
				return nil, nil, fmt.Errorf("%w: event %d payload commitment failed: %v", ErrTamperedEvidence, i, refErr)
			}
			pRef = &ref
		}
		repKind, repReason, repDig := publicReplySummary(tr.Reply)
		rejCode, rejReason := "", ""
		if tr.Rejection != nil {
			rejCode = string(tr.Rejection.Code)
			rejReason = string(tr.Rejection.Reason)
		}
		redactedEvents[i] = RedactedEventRecord{
			Seq:                ev.Seq,
			Kind:               ev.Kind,
			TimestampMS:        ev.TimestampMS,
			Epoch:              ev.Epoch,
			TicketID:           ev.TicketID,
			OperationID:        ev.OperationID,
			Reason:             ev.Reason,
			ReconcileOutcome:   ev.ReconcileOutcome,
			ProofOfNonDelivery: ev.ProofOfNonDelivery,
			HasPayload:         hasPayload,
			PayloadRef:         pRef,
			Accepted:           tr.Accepted,
			ResultStateDigest:  tr.StateDigest,
			ReplyKind:          repKind,
			ReplyReason:        repReason,
			ReplyDigest:        repDig,
			RejectionCode:      rejCode,
			RejectionReason:    rejReason,
			StepCheckpointHash: entry.CheckpointHash,
		}
	}

	pending := summarizePendingTickets(trace.FinalCheckpoint.PendingTickets)
	var finalReplyKind eval.ReplyKind
	var finalReplyReason string
	var finalReplyDig string
	if n := len(trace.Entries); n > 0 {
		finalReplyKind, finalReplyReason, finalReplyDig = publicReplySummary(trace.Entries[n-1].Transition.Reply)
	}
	lastAccepted := len(trace.Entries) > 0 && trace.Entries[len(trace.Entries)-1].Transition.Accepted
	authoritative := !opts.ProvisionalPreview && lastAccepted && finalReplyKind == eval.ReplyTerminal

	bundle := &ReplayEvidenceBundle{
		Schema:                ReplayEvidenceSchema,
		Method:                ReplayMethodName,
		MethodPolicyDigest:    opts.MethodPolicyDigest,
		MethodHash:            methodHash,
		ABI:                   prog.ABI,
		Edition:               prog.Edition,
		Module:                prog.Module,
		VersionPins:           pins,
		CompilerProfile:       prog.Profile,
		Dependencies:          deps,
		ExecutionIdentity:     execID,
		InitialCheckpointHash: trace.InitialCheckpointHash,
		InitialStateDigest:    initStateDig,
		InitialInputRef:       initRef,
		Events:                redactedEvents,
		Terminal: TerminalOutcomeSummary{
			StepCount:             len(trace.Entries),
			FinalEpoch:            trace.FinalCheckpoint.Epoch,
			FinalClockMS:          trace.FinalCheckpoint.ClockMS,
			FinalCheckpointDigest: trace.FinalCheckpoint.CheckpointDigest,
			FinalStateDigest:      trace.FinalCheckpoint.State.Digest(),
			FinalReplyKind:        finalReplyKind,
			FinalReplyReason:      finalReplyReason,
			FinalReplyDigest:      finalReplyDig,
			TraceDigest:           trace.TraceDigest,
			TotalUsage:            trace.TotalUsage,
			PendingEffects:        pending,
			AuthoritativeTerminal: authoritative,
		},
	}
	bundle.BundleDigest = computeBundleDigest(bundle)
	return bundle, trace, nil
}

// MarshalCanonicalJSON serializes a ReplayEvidenceBundle deterministically.
func (b *ReplayEvidenceBundle) MarshalCanonicalJSON() ([]byte, error) {
	if b == nil {
		return nil, fmt.Errorf("%w: nil bundle", ErrTamperedEvidence)
	}
	return json.Marshal(b)
}

func computeBundleDigest(b *ReplayEvidenceBundle) string {
	cp := *b
	cp.BundleDigest = ""
	return nex.Hash(struct {
		Domain string               `json:"domain"`
		Bundle ReplayEvidenceBundle `json:"bundle"`
	}{
		Domain: replayEvidenceDigestDomain,
		Bundle: cp,
	})
}

func publicReplyReason(rep eval.Reply) string {
	if rep.Kind == eval.ReplyFailed {
		return redactedFailedReplyReason
	}
	return rep.Reason
}

func publicReplySummary(rep eval.Reply) (eval.ReplyKind, string, string) {
	var repDig string
	if rep.Kind != eval.ReplyNone || rep.Value.Kind != "" {
		repDig = valueDigest(rep.Value)
	}
	return rep.Kind, publicReplyReason(rep), repDig
}

func normalizeSHA256Pin(s string) string {
	return strings.TrimPrefix(s, "sha256:")
}

func canonicalSortedImports(in []ir.ImportPin) []ir.ImportPin {
	if len(in) == 0 {
		return nil
	}
	out := make([]ir.ImportPin, len(in))
	for i, imp := range in {
		imp.InterfaceDigest = normalizeSHA256Pin(imp.InterfaceDigest)
		imp.SourceDigest = normalizeSHA256Pin(imp.SourceDigest)
		imp.Span = ir.Span{}
		out[i] = imp
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Module != out[j].Module {
			return out[i].Module < out[j].Module
		}
		if out[i].InterfaceDigest != out[j].InterfaceDigest {
			return out[i].InterfaceDigest < out[j].InterfaceDigest
		}
		return out[i].SourceDigest < out[j].SourceDigest
	})
	return out
}

func valueDigestAndSize(v eval.Value) (string, uint64, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), uint64(len(raw)), nil
}

func valueDigest(v eval.Value) string {
	dig, _, err := valueDigestAndSize(v)
	if err != nil {
		sum := sha256.Sum256([]byte(v.Digest()))
		return hex.EncodeToString(sum[:])
	}
	return dig
}

func makeValueDigestRef(kind string, v eval.Value, controlledRef string) (EvidenceDigestRef, error) {
	dig, size, err := valueDigestAndSize(v)
	if err != nil {
		return EvidenceDigestRef{}, err
	}
	refURI := controlledRef
	if refURI == "" {
		refURI = "controlled://sha256/" + dig
	}
	return EvidenceDigestRef{
		Kind:        kind,
		Digest:      dig,
		ByteSize:    size,
		Redacted:    true,
		EvidenceRef: refURI,
	}, nil
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validateProgramPins(prog *ir.Program) error {
	if prog == nil {
		return fmt.Errorf("%w: program is nil", ErrMissingInput)
	}
	if prog.ABI != ir.ABI {
		return fmt.Errorf("%w: unsupported ABI %q (expected %q)", ErrPinMismatch, prog.ABI, ir.ABI)
	}
	if prog.Edition != ir.Edition {
		return fmt.Errorf("%w: missing or unsupported edition %q (expected %q)", ErrPinMismatch, prog.Edition, ir.Edition)
	}
	if strings.TrimSpace(prog.Module) == "" || prog.Module != strings.TrimSpace(prog.Module) {
		return fmt.Errorf("%w: missing or malformed module pin %q", ErrPinMismatch, prog.Module)
	}
	if prog.StateMachine == nil {
		return fmt.Errorf("%w: program %q does not declare a state_machine", ErrPinMismatch, prog.Module)
	}
	if strings.TrimSpace(prog.Profile.Name) == "" || prog.Profile.Name != strings.TrimSpace(prog.Profile.Name) {
		return fmt.Errorf("%w: missing compiler profile name pin", ErrPinMismatch)
	}
	if prog.Profile.MaxLoopSteps == 0 || prog.Profile.MaxTypeNodes == 0 {
		return fmt.Errorf("%w: compiler profile bounds must be positive", ErrPinMismatch)
	}
	if prog.Metadata != nil {
		if sv, present := prog.Metadata["schema_version"]; present {
			if strings.TrimSpace(sv) == "" || sv != strings.TrimSpace(sv) {
				return fmt.Errorf("%w: empty or malformed schema_version pin %q", ErrPinMismatch, sv)
			}
		}
	}
	if prog.Source == nil || len(prog.Source.Bytes) == 0 {
		return fmt.Errorf("%w: program missing source bytes", ErrPinMismatch)
	}
	if prog.Source.SHA256 != "" {
		if !isSHA256Hex(prog.Source.SHA256) {
			return fmt.Errorf("%w: malformed program source sha256 pin %q", ErrPinMismatch, prog.Source.SHA256)
		}
		if sha256Hex(prog.Source.Bytes) != prog.Source.SHA256 {
			return fmt.Errorf("%w: program source bytes digest disagrees with source sha256 pin", ErrPinMismatch)
		}
	}
	return validateDependencies(canonicalSortedImports(prog.Imports), false)
}

func validateDependencies(deps []ir.ImportPin, requireCanonical bool) error {
	if len(deps) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(deps))
	for i, imp := range deps {
		if strings.TrimSpace(imp.Module) == "" || imp.Module != strings.TrimSpace(imp.Module) {
			return fmt.Errorf("%w: dependency[%d] missing or malformed module name", ErrPinMismatch, i)
		}
		if _, dup := seen[imp.Module]; dup {
			return fmt.Errorf("%w: duplicate dependency pin for module %q", ErrPinMismatch, imp.Module)
		}
		seen[imp.Module] = struct{}{}
		if !isSHA256Hex(imp.InterfaceDigest) {
			return fmt.Errorf("%w: dependency %q missing or malformed interface_digest pin", ErrPinMismatch, imp.Module)
		}
		if !isSHA256Hex(imp.SourceDigest) {
			return fmt.Errorf("%w: dependency %q missing or malformed source_digest pin", ErrPinMismatch, imp.Module)
		}
		if requireCanonical && imp.Span != (ir.Span{}) {
			return fmt.Errorf("%w: dependency %q carries non-zero source span in public bundle", ErrTamperedEvidence, imp.Module)
		}
	}
	if requireCanonical {
		canonical := canonicalSortedImports(deps)
		if !reflect.DeepEqual(deps, canonical) {
			return fmt.Errorf("%w: dependency pins are not in canonical sorted order", ErrPinMismatch)
		}
	}
	return nil
}

func validateVersionPinsComplete(vp ir.VersionPins, label string) error {
	if !isSHA256Hex(vp.SourceDigest) {
		return fmt.Errorf("%w: %s missing or malformed source_digest pin", ErrPinMismatch, label)
	}
	if !isSHA256Hex(vp.InterfaceDigest) {
		return fmt.Errorf("%w: %s missing or malformed interface_digest pin", ErrPinMismatch, label)
	}
	if !isSHA256Hex(vp.PlanDigest) {
		return fmt.Errorf("%w: %s missing or malformed plan_digest pin", ErrPinMismatch, label)
	}
	if strings.TrimSpace(vp.SchemaVersion) == "" || vp.SchemaVersion != strings.TrimSpace(vp.SchemaVersion) {
		return fmt.Errorf("%w: %s missing or malformed schema_version pin", ErrPinMismatch, label)
	}
	if strings.TrimSpace(vp.CompilerProfile) == "" || vp.CompilerProfile != strings.TrimSpace(vp.CompilerProfile) {
		return fmt.Errorf("%w: %s missing or malformed compiler_profile pin", ErrPinMismatch, label)
	}
	return nil
}

func isGenesisCheckpoint(cp eval.Checkpoint) bool {
	if cp.MaxEventSeq != 0 || cp.LastEvent != nil || len(cp.PendingTickets) > 0 || cp.NextOpSeq > 0 || len(cp.EffectCallsByName) > 0 {
		return false
	}
	if cp.Counters["events_admitted"] > 0 || cp.Counters["events_rejected"] > 0 ||
		cp.Counters["effect_calls"] > 0 || cp.Counters["reservations_held"] > 0 ||
		cp.Counters["reservations_released"] > 0 {
		return false
	}
	return true
}

func resolveInitialCheckpoint(
	prog *ir.Program,
	sealedInit eval.Checkpoint,
	targetPins ir.VersionPins,
	replayOpts *eval.ReplayOptions,
) (eval.Checkpoint, bool, error) {
	if sealedInit.Schema != eval.CheckpointSchemaVersion {
		return eval.Checkpoint{}, false, fmt.Errorf("%w: unsupported checkpoint schema %q (expected %q)",
			ErrPinMismatch, sealedInit.Schema, eval.CheckpointSchemaVersion)
	}
	if err := validateVersionPinsComplete(sealedInit.VersionPins, "initial_checkpoint"); err != nil {
		return eval.Checkpoint{}, false, err
	}
	recomputed, err := eval.SealCheckpoint(sealedInit)
	if err != nil {
		return eval.Checkpoint{}, false, fmt.Errorf("%w: failed sealing checkpoint: %v", ErrTamperedEvidence, err)
	}
	if !isSHA256Hex(sealedInit.CheckpointDigest) || sealedInit.CheckpointDigest != recomputed.CheckpointDigest {
		return eval.Checkpoint{}, false, fmt.Errorf("%w: initial checkpoint digest mismatch", ErrPinMismatch)
	}

	hasMigration := replayOpts != nil && replayOpts.Migration != nil
	if sealedInit.VersionPins == targetPins {
		if sealedInit.Module != prog.Module {
			return eval.Checkpoint{}, false, fmt.Errorf("%w: initial checkpoint module %q != program module %q",
				ErrPinMismatch, sealedInit.Module, prog.Module)
		}
		return sealedInit, false, nil
	}
	if !hasMigration {
		return eval.Checkpoint{}, false, fmt.Errorf("%w: initial checkpoint version_pins mismatch without explicit migration", ErrPinMismatch)
	}

	mOpts := &eval.MachineOptions{
		ReplayMode: true,
		Migration:  replayOpts.Migration,
	}
	if replayOpts != nil {
		mOpts.Limits = replayOpts.Limits
		mOpts.Capabilities = replayOpts.Capabilities
		mOpts.Authority = replayOpts.Authority
	}
	migratedMach, err := eval.Restore(prog, sealedInit, mOpts)
	if err != nil {
		return eval.Checkpoint{}, false, fmt.Errorf("%w: checkpoint migration restore failed: %w", ErrPinMismatch, err)
	}
	effectiveInit, err := migratedMach.Checkpoint()
	if err != nil {
		return eval.Checkpoint{}, false, fmt.Errorf("%w: migrated initial checkpoint failed: %v", ErrPinMismatch, err)
	}
	return effectiveInit, true, nil
}

func verifyInitialInputConsistency(
	prog *ir.Program,
	effectiveInit eval.Checkpoint,
	input eval.Value,
	replayOpts *eval.ReplayOptions,
	migrated bool,
) error {
	if migrated || !isGenesisCheckpoint(effectiveInit) {
		return fmt.Errorf("%w: initial_input can only be attested for an unmigrated genesis checkpoint; omit InitialInput to commit initial_checkpoint_state", ErrPinMismatch)
	}
	if input.Kind == "" {
		return fmt.Errorf("%w: initial_input has empty kind", ErrPinMismatch)
	}
	mOpts := &eval.MachineOptions{
		InitialEpoch: effectiveInit.Epoch,
		ClockMS:      effectiveInit.ClockMS,
		ReplayMode:   true,
	}
	if replayOpts != nil {
		mOpts.Limits = replayOpts.Limits
		mOpts.Capabilities = replayOpts.Capabilities
		mOpts.Authority = replayOpts.Authority
	}
	mach, err := eval.Init(prog, input.Clone(), mOpts)
	if err != nil {
		return fmt.Errorf("%w: initial_input invalid for program init: %w", ErrPinMismatch, err)
	}
	if mach.State().Digest() != effectiveInit.State.Digest() {
		return fmt.Errorf("%w: initial_input state digest %s disagrees with genesis checkpoint state digest %s",
			ErrPinMismatch, mach.State().Digest(), effectiveInit.State.Digest())
	}
	return nil
}

func summarizePendingTickets(tickets []eval.PendingTicket) []PendingEffectSummary {
	if len(tickets) == 0 {
		return nil
	}
	sorted := make([]eval.PendingTicket, len(tickets))
	for i, pt := range tickets {
		sorted[i] = pt.Clone()
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].TicketID != sorted[j].TicketID {
			return sorted[i].TicketID < sorted[j].TicketID
		}
		return sorted[i].OperationID < sorted[j].OperationID
	})
	out := make([]PendingEffectSummary, len(sorted))
	for i, pt := range sorted {
		var resDig string
		if pt.Result != nil {
			resDig = valueDigest(*pt.Result)
		}
		out[i] = PendingEffectSummary{
			TicketID:       pt.TicketID,
			OperationID:    pt.OperationID,
			Effect:         pt.Effect,
			Capability:     pt.Capability,
			RequestDigest:  valueDigest(pt.Request),
			Status:         pt.Status,
			Epoch:          pt.Epoch,
			Attempt:        pt.Attempt,
			DeadlineMS:     pt.DeadlineMS,
			ContinuationID: pt.ContinuationID,
			Compensation:   pt.Compensation,
			ResultDigest:   resDig,
		}
	}
	return out
}
