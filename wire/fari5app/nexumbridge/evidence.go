package nexumbridge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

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
		ABI:             prog.ABI,
		Edition:         prog.Edition,
		Module:          prog.Module,
		VersionPins:     pins,
		CompilerProfile: prog.Profile,
		Dependencies:    sortedDeps,
		InitStateDigest: initStateDigest,
	})
}

// BuildReplayEvidenceBundle replays recorded events offline from initCP against prog and
// produces a canonical fari.replay-evidence/1 receipt with private payloads redacted.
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
	if opts.MethodPolicyDigest == "" {
		return nil, nil, fmt.Errorf("%w: empty method policy digest", ErrPolicyMismatch)
	}
	sealedInit := initCP.Clone()
	if sealedInit.CheckpointDigest == "" {
		var err error
		sealedInit, err = eval.SealCheckpoint(sealedInit)
		if err != nil {
			return nil, nil, err
		}
	}

	trace, mm, err := eval.Replay(prog, sealedInit, events, opts.ReplayOptions)
	if err != nil {
		return nil, nil, err
	}
	if mm != nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrTraceMismatch, mm.Error())
	}

	pins := eval.ComputeVersionPins(prog)
	deps := canonicalSortedImports(prog.Imports)
	initStateDig := sealedInit.State.Digest()
	execID := ComputeExecutionIdentity(prog, pins, deps, initStateDig)
	methodHash := ComputeMethodHash(opts.MethodPolicyDigest)

	initRefKind := "initial_checkpoint_state"
	initVal := sealedInit.State
	if opts.InitialInput != nil {
		initRefKind = "initial_input"
		initVal = *opts.InitialInput
	}
	initRef := makeValueDigestRef(initRefKind, initVal, opts.ControlledInputRef)

	redactedEvents := make([]RedactedEventRecord, len(trace.Entries))
	for i, entry := range trace.Entries {
		ev := entry.Event
		tr := entry.Transition
		hasPayload := ev.Payload.Kind != ""
		var pRef *EvidenceDigestRef
		if hasPayload {
			ref := makeValueDigestRef("event_payload", ev.Payload, "")
			pRef = &ref
		}
		var repDig string
		if tr.Reply.Kind != eval.ReplyNone || tr.Reply.Value.Kind != "" {
			repDig = valueDigest(tr.Reply.Value)
		}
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
			ReplyKind:          tr.Reply.Kind,
			ReplyReason:        tr.Reply.Reason,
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
		lastRep := trace.Entries[n-1].Transition.Reply
		finalReplyKind = lastRep.Kind
		finalReplyReason = lastRep.Reason
		if lastRep.Kind != eval.ReplyNone || lastRep.Value.Kind != "" {
			finalReplyDig = valueDigest(lastRep.Value)
		}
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

func canonicalSortedImports(in []ir.ImportPin) []ir.ImportPin {
	if len(in) == 0 {
		return nil
	}
	out := make([]ir.ImportPin, len(in))
	for i, imp := range in {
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

func valueDigest(v eval.Value) string {
	raw, err := json.Marshal(v)
	if err != nil {
		sum := sha256.Sum256([]byte(v.Digest()))
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func makeValueDigestRef(kind string, v eval.Value, controlledRef string) EvidenceDigestRef {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	dig := hex.EncodeToString(sum[:])
	refURI := controlledRef
	if refURI == "" {
		refURI = "controlled://sha256/" + dig
	}
	return EvidenceDigestRef{
		Kind:        kind,
		Digest:      dig,
		ByteSize:    uint64(len(raw)),
		Redacted:    true,
		EvidenceRef: refURI,
	}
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
