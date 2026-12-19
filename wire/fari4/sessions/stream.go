package sessions

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/limits"
)

// FrameRecord tracks an admitted frame in a circuit's history.
type FrameRecord struct {
	ID           string
	Circuit      spec.ScopeID
	Sender       string
	Kind         string
	MinLen       uint64
	MaxLen       uint64
	Complete     bool // false for provisional part and cancel
	Answered     bool // true once a which frame's Answer right has been spent
	AnswerOrigin spec.OriginID
	TailOrigin   spec.OriginID
	Span         spec.Span
}

// TailRecord tracks a sender's single live linear streaming tail.
type TailRecord struct {
	Circuit spec.ScopeID
	Sender  string
	TailID  string
	Origin  spec.OriginID
	MinAcc  uint64
	MaxAcc  uint64
	Span    spec.Span
}

// AnswerRecord tracks an affine Answer right issued by a which frame.
type AnswerRecord struct {
	Circuit   spec.ScopeID
	FrameID   string
	Peer      string // the peer entitled to clarify (opposite of the which sender)
	Origin    spec.OriginID
	Spent     bool
	SpentSpan spec.Span
	Span      spec.Span
}

// StepResult returns the typed products of one admitted frame step.
type StepResult struct {
	Ref       *spec.TRef
	Answer    *spec.TAnswer // non-nil when act is which
	Tail      *spec.TTail   // non-nil when act is part
	Complete  bool          // true when a complete payload is available
	MinLen    uint64
	MaxLen    uint64
	SpentAns  spec.OriginID // non-zero when clarify spent an Answer right
	SpentTail spec.OriginID // non-zero when part/end/cancel spent a Tail
}

// StreamState models the 9-act typed Fari conversation stream machine
// (say, teach, refer, echo, which, clarify, part, end, cancel) for one circuit.
type StreamState struct {
	Circuit    spec.ScopeID
	Limits     limits.Limits
	Seen       map[string]*FrameRecord
	Pending    map[string]*TailRecord
	Answers    map[string]*AnswerRecord
	Aliases    map[string]string
	nextOrigin uint64
}

// NewStreamState constructs a StreamState bound to circuit and protocol limits.
func NewStreamState(circuit spec.ScopeID, lim limits.Limits) *StreamState {
	if lim.FrameSymbols <= 0 {
		lim = limits.V1
	}
	return &StreamState{
		Circuit: circuit,
		Limits:  lim,
		Seen:    make(map[string]*FrameRecord),
		Pending: make(map[string]*TailRecord),
		Answers: make(map[string]*AnswerRecord),
		Aliases: make(map[string]string),
	}
}

// NewStreamStateV0 constructs a StreamState with fari/stream/v0 limits (256/4096).
func NewStreamStateV0(circuit spec.ScopeID) *StreamState {
	return NewStreamState(circuit, limits.V0)
}

// NewStreamStateV1 constructs a StreamState with fari/stream/v1 limits (4096/65536).
func NewStreamStateV1(circuit spec.ScopeID) *StreamState {
	return NewStreamState(circuit, limits.V1)
}

func (s *StreamState) allocOrigin() spec.OriginID {
	s.nextOrigin++
	return spec.OriginID(fmt.Sprintf("%s#%d", s.Circuit, s.nextOrigin))
}

// BindAlias registers alias as another name for an existing frame ID in this circuit.
// Aliasing does not duplicate the underlying affine Answer or linear Tail origin.
func (s *StreamState) BindAlias(alias, targetID string, span spec.Span) *spec.Diag {
	if alias == "" || targetID == "" {
		return spec.NewDiag(spec.ErrProtocol, span, "alias and target frame ID must be non-empty")
	}
	resolved := s.resolveID(targetID)
	if _, ok := s.Seen[resolved]; !ok {
		return spec.NewDiag(spec.ErrProtocol, span, "unknown frame reference %q for alias %q", targetID, alias)
	}
	if s.Aliases == nil {
		s.Aliases = make(map[string]string)
	}
	s.Aliases[alias] = resolved
	return nil
}

func (s *StreamState) resolveID(id string) string {
	if s == nil || len(s.Aliases) == 0 {
		return id
	}
	seen := 0
	for {
		next, ok := s.Aliases[id]
		if !ok || next == id || seen > len(s.Aliases) {
			return id
		}
		id = next
		seen++
	}
}

func otherPeer(sender string) string {
	if sender == "a" {
		return "b"
	}
	return "a"
}

// Clone returns an independent deep copy of StreamState preserving circuit and limits.
func (s *StreamState) Clone() *StreamState {
	cp := &StreamState{
		Circuit:    s.Circuit,
		Limits:     s.Limits,
		Seen:       make(map[string]*FrameRecord, len(s.Seen)),
		Pending:    make(map[string]*TailRecord, len(s.Pending)),
		Answers:    make(map[string]*AnswerRecord, len(s.Answers)),
		Aliases:    maps.Clone(s.Aliases),
		nextOrigin: s.nextOrigin,
	}
	for k, v := range s.Seen {
		rec := *v
		cp.Seen[k] = &rec
	}
	for k, v := range s.Pending {
		rec := *v
		cp.Pending[k] = &rec
	}
	for k, v := range s.Answers {
		rec := *v
		cp.Answers[k] = &rec
	}
	return cp
}

// PayloadOf validates that refID in refCircuit addresses a complete payload
// (rejecting cross-circuit refs with F4-SCOPE and provisional parts/cancels with F4-PROTOCOL).
func (s *StreamState) PayloadOf(refID string, refCircuit spec.ScopeID, span spec.Span) (minLen, maxLen uint64, diag *spec.Diag) {
	if refCircuit != "" && refCircuit != s.Circuit {
		return 0, 0, spec.NewDiag(spec.ErrScope, span,
			"reference %q belongs to circuit %q, not active circuit %q", refID, refCircuit, s.Circuit)
	}
	resolved := s.resolveID(refID)
	rec, ok := s.Seen[resolved]
	if !ok {
		return 0, 0, spec.NewDiag(spec.ErrProtocol, span, "unknown frame reference %q in circuit %q", refID, s.Circuit)
	}
	if rec.Circuit != s.Circuit {
		return 0, 0, spec.NewDiag(spec.ErrScope, span,
			"reference %q belongs to circuit %q, not active circuit %q", refID, rec.Circuit, s.Circuit)
	}
	if !rec.Complete || rec.Kind == "part" || rec.Kind == "cancel" {
		return 0, 0, spec.NewDiag(spec.ErrProtocol, span,
			"cannot project payload from incomplete or cancelled frame %q (kind %s)", refID, rec.Kind)
	}
	return rec.MinLen, rec.MaxLen, nil
}

// StepWithPayloadRef validates a frame whose payload is copied from payloadRefID
// (e.g. `$whole`), enforcing completeness (T05-12) and single-frame capacity F (T05-17).
func (s *StreamState) StepWithPayloadRef(req spec.FrameStepReq, payloadRefID string, payloadCircuit spec.ScopeID) (StepResult, *spec.Diag) {
	minLen, maxLen, diag := s.PayloadOf(payloadRefID, payloadCircuit, req.Span)
	if diag != nil {
		return StepResult{}, diag
	}
	req.MinLen = minLen
	req.MaxLen = maxLen
	return s.Step(req)
}

// CheckStep validates req against the current StreamState without mutating s.
func (s *StreamState) CheckStep(req spec.FrameStepReq) *spec.Diag {
	_, diag := s.validateStep(req)
	return diag
}

// Step validates req and, on success, advances StreamState and returns the typed products.
// On error, StreamState is left unchanged.
func (s *StreamState) Step(req spec.FrameStepReq) (StepResult, *spec.Diag) {
	plan, diag := s.validateStep(req)
	if diag != nil {
		return StepResult{}, diag
	}
	return s.commitStep(req, plan), nil
}

type stepPlan struct {
	ref          *FrameRecord
	openTail     *TailRecord
	ansToSpend   *AnswerRecord
	newMinAcc    uint64
	newMaxAcc    uint64
	complete     bool
	resultMinLen uint64
	resultMaxLen uint64
	issueAnswer  bool
	updateTail   bool
	closeTail    bool
	isKnownAct   bool
}

func (s *StreamState) validateStep(req spec.FrameStepReq) (stepPlan, *spec.Diag) {
	var plan stepPlan
	frameCap := uint64(s.Limits.FrameSymbols)
	streamCap := uint64(s.Limits.StreamSymbols)

	if req.Circuit != "" && req.Circuit != s.Circuit {
		return plan, spec.NewDiag(spec.ErrScope, req.Span,
			"frame step targets circuit %q, expected %q", req.Circuit, s.Circuit)
	}
	if req.Sender != "a" && req.Sender != "b" {
		return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "invalid sender %q (expected \"a\" or \"b\")", req.Sender)
	}
	if req.FrameID == "" {
		return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "frame ID must be non-empty")
	}
	if _, dup := s.Seen[req.FrameID]; dup {
		return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "duplicate frame ID %q", req.FrameID)
	}
	if req.MinLen > req.MaxLen {
		return plan, spec.NewDiag(spec.ErrSize, req.Span,
			"invalid payload length interval [%d, %d]", req.MinLen, req.MaxLen)
	}
	if req.MaxLen > frameCap {
		return plan, spec.NewDiag(spec.ErrSize, req.Span,
			"payload length %d exceeds single-frame limit %d", req.MaxLen, frameCap).
			WithConstraint(fmt.Sprintf("len <= %d", frameCap))
	}

	// Validate reference if provided.
	if req.RefCircuit != "" && req.RefCircuit != s.Circuit {
		return plan, spec.NewDiag(spec.ErrScope, req.Span,
			"reference %q belongs to circuit %q, not active circuit %q", req.RefID, req.RefCircuit, s.Circuit)
	}
	var ref *FrameRecord
	if req.RefID != "" {
		resolved := s.resolveID(req.RefID)
		r, ok := s.Seen[resolved]
		if !ok {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
				"unknown reference %q in circuit %q", req.RefID, s.Circuit)
		}
		if r.Circuit != s.Circuit {
			return plan, spec.NewDiag(spec.ErrScope, req.Span,
				"reference %q belongs to circuit %q, not active circuit %q", req.RefID, r.Circuit, s.Circuit)
		}
		ref = r
		plan.ref = r
	}

	tail, open := s.Pending[req.Sender]
	plan.openTail = tail

	// Handle streaming acts: part, end, cancel.
	if req.Kind == "part" || req.Kind == "end" || req.Kind == "cancel" {
		if !open && req.Kind != "part" {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
				"%s requires an open tail for sender %q", req.Kind, req.Sender)
		}
		if open {
			if ref == nil {
				return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
					"%s must cite the latest open tail %q for sender %q", req.Kind, tail.TailID, req.Sender)
			}
			if ref.ID != tail.TailID {
				if ref.Kind == "part" && ref.Sender == req.Sender {
					return plan, spec.NewDiag(spec.ErrUse, req.Span,
						"stale tail %q for sender %q; latest live tail is %q", ref.ID, req.Sender, tail.TailID).
						WithOrigin(string(tail.Origin))
				}
				return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
					"expected latest part %q from sender %q, got %q", tail.TailID, req.Sender, ref.ID)
			}
		}

		// Accumulate stream length with overflow protection.
		var accMin, accMax uint64
		if open {
			accMin = tail.MinAcc
			accMax = tail.MaxAcc
		}
		if req.MaxLen > math.MaxUint64-accMax || accMax+req.MaxLen > streamCap {
			return plan, spec.NewDiag(spec.ErrSize, req.Span,
				"assembled stream length %d exceeds limit %d", accMax+req.MaxLen, streamCap).
				WithConstraint(fmt.Sprintf("assembled <= %d", streamCap))
		}
		newMin := accMin + req.MinLen
		newMax := accMax + req.MaxLen

		if req.Kind == "cancel" {
			if req.MaxLen > 0 {
				return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "cancel must carry an empty payload")
			}
			plan.closeTail = true
			plan.complete = false
			return plan, nil
		}
		if req.Kind == "part" {
			if req.MinLen == 0 {
				return plan, spec.NewDiag(spec.ErrSize, req.Span, "part requires a non-empty payload")
			}
			if !open && ref != nil && (ref.Kind == "part" || ref.Kind == "cancel") {
				return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
					"cannot cite unfinished or cancelled frame %q", ref.ID)
			}
			plan.updateTail = true
			plan.newMinAcc = newMin
			plan.newMaxAcc = newMax
			plan.complete = false
			plan.resultMinLen = newMin
			plan.resultMaxLen = newMax
			return plan, nil
		}
		// end
		plan.closeTail = true
		plan.complete = true
		plan.resultMinLen = newMin
		plan.resultMaxLen = newMax
		return plan, nil
	}

	// Non-streaming acts may never cite a part or cancel frame.
	if ref != nil && (ref.Kind == "part" || ref.Kind == "cancel") {
		return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
			"cannot cite unfinished or cancelled frame %q (kind %s)", ref.ID, ref.Kind)
	}

	switch req.Kind {
	case "say", "teach":
		if req.MinLen == 0 {
			return plan, spec.NewDiag(spec.ErrSize, req.Span, "%s requires a non-empty payload", req.Kind)
		}
		plan.complete = true
		plan.resultMinLen = req.MinLen
		plan.resultMaxLen = req.MaxLen
		return plan, nil

	case "refer", "echo":
		if ref == nil {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "%s requires a normal citation", req.Kind)
		}
		plan.complete = true
		plan.resultMinLen = req.MinLen
		plan.resultMaxLen = req.MaxLen
		return plan, nil

	case "which":
		if ref == nil {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "which requires a peer citation")
		}
		if ref.Sender == req.Sender {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
				"which cannot cite sender %q's own frame %q", req.Sender, ref.ID)
		}
		if ref.Kind == "which" {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
				"which cannot cite another which frame %q", ref.ID)
		}
		plan.complete = true
		plan.resultMinLen = req.MinLen
		plan.resultMaxLen = req.MaxLen
		plan.issueAnswer = true
		return plan, nil

	case "clarify":
		if req.MinLen == 0 {
			return plan, spec.NewDiag(spec.ErrSize, req.Span, "clarify requires a non-empty payload")
		}
		if ref == nil {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "clarify requires a peer which citation")
		}
		if ref.Kind != "which" || ref.Sender == req.Sender {
			return plan, spec.NewDiag(spec.ErrProtocol, req.Span,
				"clarify must cite a peer's which frame, got %s from %q", ref.Kind, ref.Sender)
		}
		ans := s.Answers[ref.ID]
		if ans == nil || ans.Spent || ref.Answered {
			d := spec.NewDiag(spec.ErrUse, req.Span,
				"question %q has already been answered", ref.ID)
			if ans != nil {
				d.WithOrigin(string(ans.Origin))
				if !ans.SpentSpan.IsZero() {
					d.WithRelated(ans.SpentSpan, "Answer right was previously spent here")
				}
			}
			return plan, d
		}
		plan.ansToSpend = ans
		plan.complete = true
		plan.resultMinLen = req.MinLen
		plan.resultMaxLen = req.MaxLen
		return plan, nil

	default:
		return plan, spec.NewDiag(spec.ErrProtocol, req.Span, "unknown Fari frame act %q", req.Kind)
	}
}

func (s *StreamState) commitStep(req spec.FrameStepReq, plan stepPlan) StepResult {
	rec := &FrameRecord{
		ID:       req.FrameID,
		Circuit:  s.Circuit,
		Sender:   req.Sender,
		Kind:     req.Kind,
		MinLen:   plan.resultMinLen,
		MaxLen:   plan.resultMaxLen,
		Complete: plan.complete,
		Span:     req.Span,
	}
	res := StepResult{
		Ref: &spec.TRef{
			Circuit: s.Circuit,
			FrameID: req.FrameID,
			Sender:  req.Sender,
			Kind:    req.Kind,
			Low:     spec.NatConst(plan.resultMinLen),
			High:    spec.NatConst(plan.resultMaxLen),
		},
		Complete: plan.complete,
		MinLen:   plan.resultMinLen,
		MaxLen:   plan.resultMaxLen,
	}

	if plan.issueAnswer {
		orig := s.allocOrigin()
		rec.AnswerOrigin = orig
		peer := otherPeer(req.Sender)
		s.Answers[req.FrameID] = &AnswerRecord{
			Circuit: s.Circuit,
			FrameID: req.FrameID,
			Peer:    peer,
			Origin:  orig,
			Span:    req.Span,
		}
		res.Answer = &spec.TAnswer{
			Circuit: s.Circuit,
			FrameID: req.FrameID,
			Peer:    peer,
		}
	}

	if plan.ansToSpend != nil {
		plan.ansToSpend.Spent = true
		plan.ansToSpend.SpentSpan = req.Span
		plan.ref.Answered = true
		res.SpentAns = plan.ansToSpend.Origin
	}

	if plan.updateTail {
		if plan.openTail != nil {
			res.SpentTail = plan.openTail.Origin
		}
		orig := s.allocOrigin()
		rec.TailOrigin = orig
		s.Pending[req.Sender] = &TailRecord{
			Circuit: s.Circuit,
			Sender:  req.Sender,
			TailID:  req.FrameID,
			Origin:  orig,
			MinAcc:  plan.newMinAcc,
			MaxAcc:  plan.newMaxAcc,
			Span:    req.Span,
		}
		res.Tail = &spec.TTail{
			Circuit: s.Circuit,
			Sender:  req.Sender,
			FrameID: req.FrameID,
			AccLen:  spec.NatConst(plan.newMaxAcc),
		}
	}

	if plan.closeTail && plan.openTail != nil {
		res.SpentTail = plan.openTail.Origin
		delete(s.Pending, req.Sender)
	}

	s.Seen[req.FrameID] = rec
	return res
}

// CheckBranchBoundary verifies both peers' streaming tails are closed at a conditional
// or loop boundary (Chapter 05 initial source profile).
func (s *StreamState) CheckBranchBoundary(span spec.Span) *spec.Diag {
	for _, sender := range []string{"a", "b"} {
		if tail, ok := s.Pending[sender]; ok {
			return spec.NewDiag(spec.ErrUse, span,
				"open streaming tail %q for sender %q must be closed with end or cancel before branch/loop boundary",
				tail.TailID, sender).
				WithOrigin(string(tail.Origin))
		}
	}
	return nil
}

// Finish verifies all linear tails are closed at normal completion.
// Unanswered which frames (unspent affine Answer rights) are permitted and expire cleanly (T05-08).
func (s *StreamState) Finish(span spec.Span) *spec.Diag {
	for _, sender := range []string{"a", "b"} {
		if tail, ok := s.Pending[sender]; ok {
			return spec.NewDiag(spec.ErrUse, span,
				"unfinished streaming tail %q for sender %q requires end or cancel before finish",
				tail.TailID, sender).
				WithOrigin(string(tail.Origin))
		}
	}
	return nil
}

// Join merges other into s at a control-flow join point.
// Both states must have no open tails (else F4-USE), matching circuits (F4-SCOPE),
// matching limits (F4-PROTOCOL), and compatible frame histories (F4-PROTOCOL).
// Affine Answer availability is intersected: Answered/Spent is OR-joined across paths
// so a question answered on either branch cannot be clarified after the join (T05-10).
// On error, s is left unchanged.
func (s *StreamState) Join(other *StreamState, span spec.Span) *spec.Diag {
	if other == nil {
		return nil
	}
	if d := s.CheckBranchBoundary(span); d != nil {
		return d
	}
	if d := other.CheckBranchBoundary(span); d != nil {
		return d
	}
	if s.Circuit != other.Circuit {
		return spec.NewDiag(spec.ErrScope, span,
			"cannot join stream states from different circuits (%q vs %q)", s.Circuit, other.Circuit)
	}
	if s.Limits != other.Limits {
		return spec.NewDiag(spec.ErrProtocol, span, "cannot join stream states with mismatched limits")
	}

	// Validate history compatibility before mutating s (sorted for deterministic diagnostics).
	for _, id := range slices.Sorted(maps.Keys(other.Seen)) {
		orec := other.Seen[id]
		if crec, ok := s.Seen[id]; ok {
			if crec.Sender != orec.Sender || crec.Kind != orec.Kind {
				return spec.NewDiag(spec.ErrProtocol, span,
					"cannot join stream states with conflicting frame history for %q", id)
			}
		}
	}

	// Intersect seen frames (only frames guaranteed to have occurred on BOTH branches
	// remain citable after the join) and OR-join Answered bits / widen length hull.
	for id, crec := range s.Seen {
		orec, ok := other.Seen[id]
		if !ok {
			delete(s.Seen, id)
			continue
		}
		if orec.Answered {
			crec.Answered = true
		}
		if orec.MinLen < crec.MinLen {
			crec.MinLen = orec.MinLen
		}
		if orec.MaxLen > crec.MaxLen {
			crec.MaxLen = orec.MaxLen
		}
	}
	// Intersect Answer rights and OR-join Spent bits (T05-10).
	for id, cans := range s.Answers {
		oans, ok := other.Answers[id]
		if !ok {
			delete(s.Answers, id)
			continue
		}
		if oans.Spent && !cans.Spent {
			cans.Spent = true
			cans.SpentSpan = oans.SpentSpan
		}
	}
	// Prune aliases whose target is no longer present on both branches.
	for alias, target := range s.Aliases {
		if _, ok := s.Seen[target]; !ok || other.Aliases[alias] != target {
			delete(s.Aliases, alias)
		}
	}
	if other.nextOrigin > s.nextOrigin {
		s.nextOrigin = other.nextOrigin
	}
	return nil
}
