package nexumbridge

import (
	"bytes"
	"fmt"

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
	RequireTerminal    bool
	Consequence        *ConsequenceAudit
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
//  1. Enforces explicit subject, generation, head, policy, method, and no-self-reference pins;
//     rejects unaccepted/provisional/incomplete handoffs immediately.
//  2. Calls nex.VerifyRequiredMethod against the exact proof slot and proof bytes.
//  3. Strictly decodes and runs VerifyOfflineReplay on the fari.replay-evidence/1 bundle
//     (matching signed proof bytes alone NEVER authorizes without offline semantic replay).
//  4. Optionally verifies and replays private consequence steps via consequence.Replay.
func VerifySettledEvidence(req SettledHandoffRequest) (*SettledVerifyResult, error) {
	if req.MethodPolicyDigest == "" || req.CriteriaHash == "" {
		err := fmt.Errorf("%w: missing criteria_hash or method_policy_digest", ErrPolicyMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	wantMethod := ComputeMethodHash(req.MethodPolicyDigest)
	if req.MethodHash != wantMethod {
		err := fmt.Errorf("%w: method_hash %q != expected %q", ErrMethodMismatch, req.MethodHash, wantMethod)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.Slot == "" {
		err := fmt.Errorf("%w: missing required output slot", ErrOutputMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if len(req.EvidenceProofJSON) == 0 {
		err := fmt.Errorf("%w: missing evidence proof bytes", ErrMissingInput)
		return &SettledVerifyResult{Status: StatusUnverified, Reasons: []string{err.Error()}}, err
	}

	// Enforce subject, generation, policy, and provisional outcome boundaries BEFORE VerifyRequiredMethod
	// so distinct tamper vectors fail closed with explicit, auditable reasons.
	h := req.Handoff
	if req.Pins.ExpectedTaskID == "" || h.Task.ID() != req.Pins.ExpectedTaskID || h.Claim.TaskID != req.Pins.ExpectedTaskID ||
		(h.Terminal.TaskID != "" && h.Terminal.TaskID != req.Pins.ExpectedTaskID) {
		err := fmt.Errorf("%w: task_id mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.Pins.ExpectedGoalID != "" && (h.Task.GoalID != req.Pins.ExpectedGoalID || h.Claim.GoalID != req.Pins.ExpectedGoalID) {
		err := fmt.Errorf("%w: goal_id mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.Pins.ExpectedAuthority != "" && (h.Task.Authority.ID() != req.Pins.ExpectedAuthority || h.Claim.AuthorityID != req.Pins.ExpectedAuthority) {
		err := fmt.Errorf("%w: authority mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Claim.WorkerID != "" && h.Terminal.WorkerID != "" && h.Claim.WorkerID != h.Terminal.WorkerID {
		err := fmt.Errorf("%w: worker_id mismatch", ErrSubjectMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.Pins.MinGeneration > 0 && (h.Claim.Generation < req.Pins.MinGeneration || h.Terminal.Generation < req.Pins.MinGeneration) {
		err := fmt.Errorf("%w: generation (%d/%d) < min %d", ErrGenerationMismatch, h.Claim.Generation, h.Terminal.Generation, req.Pins.MinGeneration)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Claim.Generation != h.Terminal.Generation {
		err := fmt.Errorf("%w: claim generation %d != terminal generation %d", ErrGenerationMismatch, h.Claim.Generation, h.Terminal.Generation)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.ExpectedSpecDigest != "" && h.Claim.SpecDigest != req.ExpectedSpecDigest {
		err := fmt.Errorf("%w: claim spec_digest mismatch", ErrPolicyMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	termHead, err := h.Terminal.Digest()
	if err != nil {
		err = fmt.Errorf("%w: terminal digest failed: %v", ErrHeadMismatch, err)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if req.ExpectedHead != "" && (termHead != req.ExpectedHead || h.Result.Head != req.ExpectedHead) {
		err := fmt.Errorf("%w: trusted terminal head %q != expected %q", ErrHeadMismatch, termHead, req.ExpectedHead)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	// Refuse self-referential future settlement inputs (a proof must not depend on its own settled result/head).
	resHash := nex.Hash(h.Result)
	if req.MethodPolicyDigest == termHead || req.MethodPolicyDigest == resHash ||
		req.CriteriaHash == termHead || req.CriteriaHash == resHash ||
		(termHead != "" && bytes.Contains(req.EvidenceProofJSON, []byte(termHead))) ||
		(resHash != "" && bytes.Contains(req.EvidenceProofJSON, []byte(resHash))) {
		err := fmt.Errorf("%w: proof or policy references its own future settlement head/result hash", ErrFutureSettlementCycle)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	if h.Terminal.Outcome != nex.TaskAccepted || h.Result.Outcome != nex.TaskAccepted ||
		h.Terminal.WorkOutcome != nex.WorkCompleted || h.Terminal.ProtocolPhase != "complete" {
		err := fmt.Errorf("%w: handoff outcome %q/%q is not authoritative completion", ErrProvisionalNotAuthorized, h.Terminal.Outcome, h.Terminal.ProtocolPhase)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	wantAcceptance := ComputeAcceptanceHash(req.CriteriaHash, req.MethodHash, req.Slot)
	if h.Task.AcceptanceHash != wantAcceptance {
		err := fmt.Errorf("%w: task acceptance_hash mismatch", ErrPolicyMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}
	if h.Terminal.Manifest == nil || h.Terminal.Manifest.MethodHash != req.MethodHash {
		err := fmt.Errorf("%w: terminal manifest method_hash mismatch", ErrMethodMismatch)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}}, err
	}

	pins := req.Pins
	if pins.ExpectedSpecDigest == "" && req.ExpectedSpecDigest != "" {
		pins.ExpectedSpecDigest = req.ExpectedSpecDigest
	}
	if err := nex.VerifyRequiredMethod(h, pins, req.CriteriaHash, req.MethodHash, req.Slot, bytes.NewReader(req.EvidenceProofJSON)); err != nil {
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}

	bundle, err := DecodeReplayEvidenceBundle(req.EvidenceProofJSON)
	if err != nil {
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, TerminalHead: termHead}, err
	}
	if bundle.MethodHash != req.MethodHash {
		err := fmt.Errorf("%w: bundle method_hash %q != %q", ErrMethodMismatch, bundle.MethodHash, req.MethodHash)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, Bundle: bundle, TerminalHead: termHead}, err
	}
	if bundle.MethodPolicyDigest != req.MethodPolicyDigest {
		err := fmt.Errorf("%w: bundle method_policy_digest %q != %q", ErrPolicyMismatch, bundle.MethodPolicyDigest, req.MethodPolicyDigest)
		return &SettledVerifyResult{Status: StatusRejected, Reasons: []string{err.Error()}, Bundle: bundle, TerminalHead: termHead}, err
	}

	offRes, err := VerifyOfflineReplay(bundle, req.PrivateInputs, req.RequireTerminal)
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
		if c.ExpectedPolicy != "" && c.Spec.Policy != c.ExpectedPolicy {
			err := fmt.Errorf("%w: consequence policy %q != expected %q", ErrPolicyMismatch, c.Spec.Policy, c.ExpectedPolicy)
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
			out.Status = StatusRejected
			out.Reasons = []string{err.Error()}
			return out, err
		}
		finalBytes, err := consequence.Replay(c.Spec, c.Steps, c.TrustedHead, c.Initial, c.Key, c.Reduce)
		if err != nil {
			out.Status = StatusRejected
			out.Reasons = []string{err.Error()}
			return out, err
		}
		out.ConsequenceState = finalBytes
		out.ConsequenceVerified = true
	}

	return out, nil
}
