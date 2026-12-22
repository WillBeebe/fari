package nexumbridge

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WillBeebe/nexum/v3/consequence"
	"github.com/WillBeebe/nexum/v3/nex"
)

// ConsequenceAudit binds an optional consequence journal for N2 deployments that
// require separately signed actor actions and observer evidence outcomes.
type ConsequenceAudit struct {
	Enabled           bool
	Spec              consequence.Spec
	ExpectedPolicy    string
	Steps             []consequence.Step
	TrustedHead       string
	Initial           []byte
	Key               []byte
	Reduce            consequence.Reduce
	PendingIntentOnly bool
}

// SettledHandoffRequest supplies all independent trust pins, settled Nexum V3 handoff,
// proof bytes, and private offline replay inputs for N2 verification.
type SettledHandoffRequest struct {
	Handoff            nex.TaskHandoffV3
	Pins               nex.TaskHandoffV3Pins
	CriteriaHash       string
	MethodPolicyDigest string
	MethodHash         string
	Slot               string
	ExpectedHead       string
	ExpectedSpecDigest string
	EvidenceProofJSON  []byte
	PrivateInputs      *PrivateReplayInputs
	// RequireTerminal is retained for backwards compatibility and is ignored by
	// VerifySettledEvidence: settled Nexum handoff authorization always requires
	// an authoritative terminal replay outcome so provisional, failed, cancelled,
	// rejected, or empty outcomes can never be promoted into settled authorization.
	RequireTerminal bool
	Consequence     *ConsequenceAudit
}

// SettledVerifyResult summarizes full N2 cryptographic + semantic + consequence verification.
type SettledVerifyResult struct {
	Status              VerificationStatus    `json:"status"`
	Reasons             []string              `json:"reasons,omitempty"`
	Bundle              *ReplayEvidenceBundle `json:"bundle,omitempty"`
	Offline             *OfflineVerifyResult  `json:"offline,omitempty"`
	TerminalHead        string                `json:"terminal_head,omitempty"`
	ConsequenceState    []byte                `json:"-"`
	ConsequenceVerified bool                  `json:"consequence_verified"`
}

// VerifySettledEvidence performs full N2 verification of a settled Nexum V3 task handoff:
//  1. Enforces explicit subject, generation, head, policy, method, unambiguous output slot,
//     and no-self-reference pins; rejects unaccepted/provisional/incomplete handoffs immediately.
//  2. Calls nex.VerifyRequiredMethod against the exact proof slot and proof bytes.
//  3. Strictly decodes and runs VerifyOfflineReplay on the fari.replay-evidence/1 bundle
//     with authoritative terminal enforcement (req.RequireTerminal is ignored; matching
//     signed proof bytes or metadata alone NEVER authorizes without offline semantic replay,
//     and settled acceptance never authorizes a provisional, failed, cancelled, rejected,
//     or empty replay outcome).
//  4. Optionally verifies and replays private consequence steps via consequence.Replay.
func VerifySettledEvidence(req SettledHandoffRequest) (*SettledVerifyResult, error) {
	if strings.TrimSpace(req.MethodPolicyDigest) == "" || strings.TrimSpace(req.CriteriaHash) == "" {
		err := fmt.Errorf("%w: missing criteria_hash or method_policy_digest", ErrPolicyMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	wantMethod := ComputeMethodHash(req.MethodPolicyDigest)
	if req.MethodHash != wantMethod {
		err := fmt.Errorf("%w: method_hash %q != expected %q", ErrMethodMismatch, req.MethodHash, wantMethod)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if strings.TrimSpace(req.Slot) == "" || req.Slot != strings.TrimSpace(req.Slot) {
		err := fmt.Errorf("%w: missing or malformed required output slot", ErrOutputMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.ExpectedSpecDigest != "" && req.Pins.ExpectedSpecDigest != "" && req.ExpectedSpecDigest != req.Pins.ExpectedSpecDigest {
		err := fmt.Errorf("%w: expected_spec_digest disagrees with pins.expected_spec_digest", ErrPolicyMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	// Enforce subject, generation, policy, and provisional outcome boundaries BEFORE VerifyRequiredMethod
	// so distinct tamper vectors fail closed with explicit, auditable reasons.
	h := req.Handoff
	if req.Pins.ExpectedTaskID == "" || h.Task.ID() != req.Pins.ExpectedTaskID ||
		h.Claim.TaskID != req.Pins.ExpectedTaskID || h.Terminal.TaskID != req.Pins.ExpectedTaskID ||
		h.Result.Lease.TaskID != req.Pins.ExpectedTaskID {
		err := fmt.Errorf("%w: task_id mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Claim.GoalID != h.Task.GoalID || h.Terminal.GoalID != h.Task.GoalID || h.Result.Lease.GoalID != h.Task.GoalID {
		err := fmt.Errorf("%w: goal_id mismatch across handoff", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.Pins.ExpectedGoalID != "" && h.Task.GoalID != req.Pins.ExpectedGoalID {
		err := fmt.Errorf("%w: goal_id mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	authID := h.Task.Authority.ID()
	if h.Claim.AuthorityID != authID || h.Terminal.AuthorityID != authID {
		err := fmt.Errorf("%w: authority mismatch across handoff", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.Pins.ExpectedAuthority != "" && authID != req.Pins.ExpectedAuthority {
		err := fmt.Errorf("%w: authority mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Claim.WorkerID == "" || h.Terminal.WorkerID != h.Claim.WorkerID || h.Result.Lease.WorkerID != h.Claim.WorkerID {
		err := fmt.Errorf("%w: worker_id mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Claim.ProtocolID == "" || h.Spec.ProtocolID != h.Claim.ProtocolID ||
		h.Terminal.ProtocolID != h.Claim.ProtocolID || h.Result.Lease.ProtocolID != h.Claim.ProtocolID {
		err := fmt.Errorf("%w: protocol_id mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Claim.Generation == 0 || h.Claim.Generation != h.Terminal.Generation || h.Result.Lease.Generation != h.Claim.Generation {
		err := fmt.Errorf("%w: claim/terminal/result generation mismatch (%d/%d/%d)",
			ErrGenerationMismatch, h.Claim.Generation, h.Terminal.Generation, h.Result.Lease.Generation)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.Pins.MinGeneration > 0 && h.Claim.Generation < req.Pins.MinGeneration {
		err := fmt.Errorf("%w: generation (%d) < min %d", ErrGenerationMismatch, h.Claim.Generation, req.Pins.MinGeneration)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	expectedSpec := req.Pins.ExpectedSpecDigest
	if expectedSpec == "" {
		expectedSpec = req.ExpectedSpecDigest
	}
	if h.Claim.SpecDigest != h.Terminal.SpecDigest || (expectedSpec != "" && h.Claim.SpecDigest != expectedSpec) {
		err := fmt.Errorf("%w: spec_digest mismatch", ErrPolicyMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	if err := checkNoDuplicateOutputSlots(h); err != nil {
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	termHead, err := h.Terminal.Digest()
	if err != nil {
		err = fmt.Errorf("%w: terminal digest failed: %v", ErrHeadMismatch, err)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Result.Head != termHead {
		err := fmt.Errorf("%w: result head %q != terminal digest %q", ErrHeadMismatch, h.Result.Head, termHead)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}
	if req.ExpectedHead != "" && termHead != req.ExpectedHead {
		err := fmt.Errorf("%w: trusted terminal head %q != expected %q", ErrHeadMismatch, termHead, req.ExpectedHead)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}
	resHash := nex.Hash(h.Result)
	if req.Pins.ExpectedResultHash == "" || resHash != req.Pins.ExpectedResultHash {
		err := fmt.Errorf("%w: result hash %q != expected pin %q", ErrHeadMismatch, resHash, req.Pins.ExpectedResultHash)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}

	// Refuse self-referential future settlement inputs (a proof must not depend on its own settled result/head/transcript).
	if hasFutureSettlementCycle(req, termHead, resHash, h.Terminal.TranscriptDigest) {
		err := fmt.Errorf("%w: proof or policy references its own future settlement head/result/transcript hash", ErrFutureSettlementCycle)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}

	if h.Terminal.Outcome != nex.TaskAccepted || h.Result.Outcome != nex.TaskAccepted ||
		h.Terminal.WorkOutcome != nex.WorkCompleted || h.Terminal.ProtocolPhase != "complete" ||
		h.Terminal.ResolutionOutcome != "accept" || len(h.Terminal.IncompleteArtifacts) != 0 {
		err := fmt.Errorf("%w: handoff outcome %q/%q/%q is not authoritative completion",
			ErrProvisionalNotAuthorized, h.Terminal.Outcome, h.Terminal.ProtocolPhase, h.Terminal.ResolutionOutcome)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}

	wantAcceptance := ComputeAcceptanceHash(req.CriteriaHash, req.MethodHash, req.Slot)
	if h.Task.AcceptanceHash != wantAcceptance {
		err := fmt.Errorf("%w: task acceptance_hash mismatch", ErrPolicyMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}
	if !slices.Contains(h.Task.Outputs, req.Slot) {
		err := fmt.Errorf("%w: task outputs do not declare required slot %q", ErrOutputMismatch, req.Slot)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}
	if h.Terminal.Manifest == nil || h.Terminal.Manifest.MethodHash != req.MethodHash {
		err := fmt.Errorf("%w: terminal manifest method_hash mismatch", ErrMethodMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}
	manifestRef, err := uniqueVerifiedSlotRef(h, req.Slot)
	if err != nil {
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}

	pins := req.Pins
	if pins.ExpectedSpecDigest == "" && expectedSpec != "" {
		pins.ExpectedSpecDigest = expectedSpec
	}

	if len(req.EvidenceProofJSON) == 0 {
		if _, _, vErr := nex.VerifyTaskHandoffV3(h, pins); vErr != nil {
			return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{vErr.Error()}, TerminalHead: termHead}, vErr
		}
		err := fmt.Errorf("%w: missing evidence proof bytes", ErrMissingInput)
		return &SettledVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}

	if err := nex.VerifyRequiredMethod(h, pins, req.CriteriaHash, req.MethodHash, req.Slot, bytes.NewReader(req.EvidenceProofJSON)); err != nil {
		if sha256Hex(req.EvidenceProofJSON) != manifestRef.Digest || uint64(len(req.EvidenceProofJSON)) != manifestRef.Size {
			wrapped := fmt.Errorf("%w: %w", ErrOutputMismatch, err)
			return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{wrapped.Error()}, TerminalHead: termHead}, wrapped
		}
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}

	bundle, err := DecodeReplayEvidenceBundle(req.EvidenceProofJSON)
	if err != nil {
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}
	if bundle.Method != ReplayMethodName {
		err := fmt.Errorf("%w: bundle method %q != %q", ErrMethodMismatch, bundle.Method, ReplayMethodName)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, Bundle: bundle, TerminalHead: termHead}, err
	}
	if bundle.MethodHash != req.MethodHash {
		err := fmt.Errorf("%w: bundle method_hash %q != %q", ErrMethodMismatch, bundle.MethodHash, req.MethodHash)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, Bundle: bundle, TerminalHead: termHead}, err
	}
	if bundle.MethodPolicyDigest != req.MethodPolicyDigest {
		err := fmt.Errorf("%w: bundle method_policy_digest %q != %q", ErrPolicyMismatch, bundle.MethodPolicyDigest, req.MethodPolicyDigest)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, Bundle: bundle, TerminalHead: termHead}, err
	}

	// Settled Nexum handoff authorization always requires an authoritative terminal replay outcome
	// regardless of whether RequireTerminal was explicitly set, so provisional/non-terminal/empty
	// outcomes can never be promoted into settled authorization.
	offRes, err := VerifyOfflineReplay(bundle, req.PrivateInputs, true)
	if err != nil {
		return &SettledVerifyResult{
			Status:       offRes.Status,
			Reasons:      offRes.Reasons,
			Bundle:       bundle,
			Offline:      offRes,
			TerminalHead: termHead,
		}, err
	}

	out := &SettledVerifyResult{
		Status:       StatusVerified,
		Bundle:       bundle,
		Offline:      offRes,
		TerminalHead: termHead,
	}

	if req.Consequence != nil && req.Consequence.Enabled {
		c := req.Consequence
		if c.PendingIntentOnly {
			err := fmt.Errorf("%w: unsigned/unobserved consequence intent cannot authorize state", ErrProvisionalNotAuthorized)
			out.Status = StatusRejected
			out.Reasons = []string{err.Error()}
			return out, err
		}
		if strings.TrimSpace(c.Spec.Policy) == "" || (c.ExpectedPolicy != "" && c.Spec.Policy != c.ExpectedPolicy) {
			err := fmt.Errorf("%w: consequence policy %q != expected %q", ErrPolicyMismatch, c.Spec.Policy, c.ExpectedPolicy)
			out.Status = StatusRejected
			out.Reasons = []string{err.Error()}
			return out, err
		}
		if c.Spec.Actor.ID() == c.Spec.Observer.ID() {
			err := fmt.Errorf("%w: consequence actor and observer identities must be distinct", ErrSubjectMismatch)
			out.Status = StatusRejected
			out.Reasons = []string{err.Error()}
			return out, err
		}
		if len(c.Steps) == 0 {
			err := fmt.Errorf("%w: missing consequence steps for enabled consequence audit", ErrMissingInput)
			out.Status = StatusUnverified
			out.Reasons = []string{err.Error()}
			return out, err
		}
		if strings.TrimSpace(c.TrustedHead) == "" {
			err := fmt.Errorf("%w: missing consequence trusted_head pin", ErrHeadMismatch)
			out.Status = StatusRejected
			out.Reasons = []string{err.Error()}
			return out, err
		}
		if len(c.Initial) == 0 || len(c.Key) == 0 || c.Reduce == nil {
			err := fmt.Errorf("%w: missing consequence private initial bytes, key, or reducer", ErrMissingInput)
			out.Status = StatusUnverified
			out.Reasons = []string{err.Error()}
			return out, err
		}
		if err := consequence.Verify(c.Spec, c.Steps, c.TrustedHead); err != nil {
			wrapped := wrapConsequenceError(err)
			out.Status = StatusRejected
			out.Reasons = []string{wrapped.Error()}
			return out, wrapped
		}
		finalBytes, err := consequence.Replay(c.Spec, c.Steps, c.TrustedHead, c.Initial, c.Key, c.Reduce)
		if err != nil {
			wrapped := wrapConsequenceError(err)
			out.Status = StatusRejected
			out.Reasons = []string{wrapped.Error()}
			return out, wrapped
		}
		out.ConsequenceState = finalBytes
		out.ConsequenceVerified = true
	}

	return out, nil
}

func hasFutureSettlementCycle(req SettledHandoffRequest, termHead, resHash, transcriptDig string) bool {
	forbidden := make([]string, 0, 3)
	for _, h := range []string{termHead, resHash, transcriptDig} {
		if h != "" {
			forbidden = append(forbidden, h)
		}
	}
	inputs := []string{
		req.MethodPolicyDigest,
		req.CriteriaHash,
		req.Handoff.Task.SpecificationHash,
		req.Handoff.Task.FailurePolicyHash,
	}
	for _, f := range forbidden {
		for _, in := range inputs {
			if in == f {
				return true
			}
		}
		if len(req.EvidenceProofJSON) > 0 && bytes.Contains(req.EvidenceProofJSON, []byte(f)) {
			return true
		}
	}
	return false
}

func checkNoDuplicateOutputSlots(h nex.TaskHandoffV3) error {
	if h.Terminal.Manifest != nil {
		seen := make(map[string]struct{}, len(h.Terminal.Manifest.Outputs))
		for _, out := range h.Terminal.Manifest.Outputs {
			if _, dup := seen[out.Name]; dup {
				return fmt.Errorf("%w: duplicate output name %q in terminal manifest", ErrOutputMismatch, out.Name)
			}
			seen[out.Name] = struct{}{}
		}
	}
	seenTerm := make(map[string]struct{}, len(h.Terminal.Artifacts))
	for _, art := range h.Terminal.Artifacts {
		if _, dup := seenTerm[art.Slot]; dup {
			return fmt.Errorf("%w: duplicate artifact slot %q in terminal binding", ErrOutputMismatch, art.Slot)
		}
		seenTerm[art.Slot] = struct{}{}
	}
	seenRes := make(map[string]struct{}, len(h.Result.Artifacts))
	for _, art := range h.Result.Artifacts {
		if _, dup := seenRes[art.Slot]; dup {
			return fmt.Errorf("%w: duplicate artifact slot %q in task result", ErrOutputMismatch, art.Slot)
		}
		seenRes[art.Slot] = struct{}{}
	}
	return nil
}

func uniqueVerifiedSlotRef(h nex.TaskHandoffV3, slot string) (nex.ArtifactRef, error) {
	var foundRef nex.ArtifactRef
	manifestCount := 0
	for _, out := range h.Terminal.Manifest.Outputs {
		if out.Name == slot {
			manifestCount++
			foundRef = out.Ref
		}
	}
	if manifestCount != 1 {
		return nex.ArtifactRef{}, fmt.Errorf("%w: manifest.outputs must contain exactly 1 entry for slot %q (found %d)",
			ErrOutputMismatch, slot, manifestCount)
	}
	if !isSHA256Hex(foundRef.Digest) || foundRef.Size == 0 {
		return nex.ArtifactRef{}, fmt.Errorf("%w: manifest output for slot %q has invalid digest or zero size", ErrOutputMismatch, slot)
	}

	termCount := 0
	for _, art := range h.Terminal.Artifacts {
		if art.Slot == slot {
			termCount++
			if art.Digest != foundRef.Digest {
				return nex.ArtifactRef{}, fmt.Errorf("%w: terminal artifact digest mismatch for slot %q", ErrOutputMismatch, slot)
			}
		}
	}
	if termCount != 1 {
		return nex.ArtifactRef{}, fmt.Errorf("%w: terminal.artifacts must contain exactly 1 entry for slot %q (found %d)",
			ErrOutputMismatch, slot, termCount)
	}

	resCount := 0
	for _, art := range h.Result.Artifacts {
		if art.Slot == slot {
			resCount++
			if art.Digest != foundRef.Digest {
				return nex.ArtifactRef{}, fmt.Errorf("%w: result artifact digest mismatch for slot %q", ErrOutputMismatch, slot)
			}
		}
	}
	if resCount != 1 {
		return nex.ArtifactRef{}, fmt.Errorf("%w: result.artifacts must contain exactly 1 entry for slot %q (found %d)",
			ErrOutputMismatch, slot, resCount)
	}
	return foundRef, nil
}

func wrapConsequenceError(err error) error {
	if errors.Is(err, consequence.ErrStale) {
		return fmt.Errorf("%w: %w", ErrHeadMismatch, err)
	}
	return fmt.Errorf("%w: %w", ErrTraceMismatch, err)
}
