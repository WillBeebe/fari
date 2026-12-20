package sessions

import (
	"github.com/WillBeebe/fari/wire/fari4/sessions/internal/sessionpolicy"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// TimelineWord models Word<16,1,15> for Fari memory timelines (Chapter 05).
type TimelineWord struct {
	Glyphs []uint16
}

// NewTimelineWord validates that glyphs has length 1..15 and every glyph is in 0..15.
func NewTimelineWord(glyphs []uint16, span spec.Span) (TimelineWord, *spec.Diag) {
	if len(glyphs) < 1 || len(glyphs) > 15 {
		return TimelineWord{}, spec.NewDiag(spec.ErrSize, span,
			"timeline word length %d must be in 1..15 (Word<16,1,15>)", len(glyphs)).
			WithConstraint("1 <= len <= 15")
	}
	cp := make([]uint16, len(glyphs))
	for i, g := range glyphs {
		if g >= 16 {
			return TimelineWord{}, spec.NewDiag(spec.ErrBound, span,
				"timeline glyph %d at index %d exceeds 16-symbol alphabet", g, i).
				WithConstraint("glyph < 16")
		}
		cp[i] = g
	}
	return TimelineWord{Glyphs: cp}, nil
}

// PayloadProvenance distinguishes live verified receipts from synthetic player traces
// and offline decoded WAV events (Chapter 05: neither synthetic nor decoded events
// may stand in for a live verified receipt).
type PayloadProvenance uint8

const (
	// ProvenanceInvalid rejects zero-initialized PayloadProvenance values.
	ProvenanceInvalid PayloadProvenance = iota
	ProvenanceVerifiedLive
	ProvenanceSimulatedPlayer
	ProvenanceDecodedWAV
)

// Lesson is a checked memory lesson ready to be proposed under scoped authority.
type Lesson struct {
	Scope      spec.ScopeID
	Word       TimelineWord
	Confidence uint8 // 0..100
	Provenance PayloadProvenance
}

// NewLesson validates eligible verified payload provenance, confidence in 0..100,
// and scoped write authority (TPermit with matching scope).
func NewLesson(scope spec.ScopeID, word TimelineWord, confidence uint64, prov PayloadProvenance, permit *spec.TPermit, span spec.Span) (*Lesson, *spec.Diag) {
	checkedWord, wdiag := NewTimelineWord(word.Glyphs, span)
	if wdiag != nil {
		return nil, wdiag
	}
	admission, err := sessionpolicy.AdmitLesson(prov == ProvenanceVerifiedLive, confidence,
		permit != nil && permit.Kind == "WritePermit", permit != nil && permit.Scope == scope)
	if err != nil {
		return nil, policyFailure(span, err)
	}
	switch admission {
	case sessionpolicy.LessonAdmissionNeedReceipt:
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"lesson requires a live verified receipt; missing live evidence")
	case sessionpolicy.LessonAdmissionBadConfidence:
		return nil, spec.NewDiag(spec.ErrBound, span,
			"lesson confidence %d must be in 0..100", confidence).
			WithConstraint("0 <= confidence <= 100")
	case sessionpolicy.LessonAdmissionNeedWritePermit:
		return nil, spec.NewDiag(spec.ErrAuth, span, "lesson construction requires WritePermit")
	case sessionpolicy.LessonAdmissionWrongWriteScope:
		return nil, spec.NewDiag(spec.ErrScope, span,
			"WritePermit scope %q does not match lesson scope %q", permit.Scope, scope)
	case sessionpolicy.LessonAdmissionAllowLesson:
	default:
		return nil, policyFailure(span, nil)
	}
	return &Lesson{
		Scope:      scope,
		Word:       checkedWord,
		Confidence: uint8(confidence),
		Provenance: prov,
	}, nil
}

// Proposal models an affine Proposal<S> pending commit in memory.
type Proposal struct {
	Scope     spec.ScopeID
	Lesson    *Lesson
	Committed bool
	Span      spec.Span
}

// Head models a committed memory Head<S>.
type Head struct {
	Scope    spec.ScopeID
	Revision uint64
	Word     TimelineWord
}

// Propose creates an affine memory Proposal<S> from a checked Lesson.
func Propose(lesson *Lesson, span spec.Span) (*Proposal, *spec.Diag) {
	if lesson == nil {
		return nil, spec.NewDiag(spec.ErrProtocol, span, "cannot propose nil lesson")
	}
	return &Proposal{
		Scope:  lesson.Scope,
		Lesson: lesson,
		Span:   span,
	}, nil
}

// Commit spends an affine Proposal<S> once under a matching CommitPermit to produce Head<S>.
func Commit(prop *Proposal, permit *spec.TPermit, prevRev uint64, span spec.Span) (*Head, *spec.Diag) {
	if prop == nil {
		return nil, spec.NewDiag(spec.ErrProtocol, span, "cannot commit nil proposal")
	}
	admission, err := sessionpolicy.AdmitCommit(prop.Committed,
		permit != nil && permit.Kind == "CommitPermit", permit != nil && permit.Scope == prop.Scope)
	if err != nil {
		return nil, policyFailure(span, err)
	}
	switch admission {
	case sessionpolicy.CommitAdmissionAlreadyCommitted:
		return nil, spec.NewDiag(spec.ErrUse, span, "proposal in scope %q has already been committed", prop.Scope)
	case sessionpolicy.CommitAdmissionNeedCommitPermit:
		return nil, spec.NewDiag(spec.ErrAuth, span, "committing a proposal requires CommitPermit")
	case sessionpolicy.CommitAdmissionWrongCommitScope:
		return nil, spec.NewDiag(spec.ErrScope, span,
			"CommitPermit scope %q does not match proposal scope %q", permit.Scope, prop.Scope)
	case sessionpolicy.CommitAdmissionAllowCommit:
	default:
		return nil, policyFailure(span, nil)
	}
	prop.Committed = true
	return &Head{
		Scope:    prop.Scope,
		Revision: prevRev + 1,
		Word:     prop.Lesson.Word,
	}, nil
}

// --- Recording lifecycle (docs/fari4/08-programs.md, T08-11) ---

// RecordingPrefs holds user recording preferences.
type RecordingPrefs struct {
	Enabled          bool
	Instructions     bool
	PrivateExchanges bool
}

// RecordingFacts holds host-provided facts for pure policy evaluation.
type RecordingFacts struct {
	OwnerBound  bool
	PrivateTurn bool
}

// CaptureDecision is the pure (! {}) result of DecideRecording.
type CaptureDecision struct {
	Allowed bool
	Reason  string
	Facts   RecordingFacts
}

// DecideRecording evaluates recording policy purely from user preferences and host facts.
func DecideRecording(prefs RecordingPrefs, facts RecordingFacts) CaptureDecision {
	capture, err := sessionpolicy.DecideRecording(prefs.Enabled, facts.OwnerBound, facts.PrivateTurn, prefs.PrivateExchanges)
	if err != nil {
		return CaptureDecision{Reason: "recording policy failed", Facts: facts}
	}
	return CaptureDecision{Allowed: capture.Allowed(), Reason: capture.Reason(), Facts: facts}
}

// OwnerHandle models a live scoped Owner<S> binding.
type OwnerHandle struct {
	Scope  spec.ScopeID
	Active bool
}

// StartToken models a one-use operator gesture Start<S>.
type StartToken struct {
	Scope    spec.ScopeID
	Consumed bool
}

// RecordingWriter models a linear Writer<S> for recording verified events.
type RecordingWriter struct {
	Scope       spec.ScopeID
	Open        bool
	Sealed      bool
	Partial     bool
	Interrupted bool
	Events      []string
	owner       *OwnerHandle
	finished    bool
}

// OpenRecording requires a live Owner<S>, an unconsumed Start<S> in the same scope,
// and a granted CaptureDecision (T08-11: missing Start -> F4-AUTH).
func OpenRecording(owner *OwnerHandle, start *StartToken, decision CaptureDecision, span spec.Span) (*RecordingWriter, *spec.Diag) {
	action, err := sessionpolicy.StartRecording(decision.Allowed, owner != nil && owner.Active, start != nil,
		start != nil && start.Consumed, owner != nil && start != nil && owner.Scope == start.Scope)
	if err != nil {
		return nil, policyFailure(span, err)
	}
	switch action {
	case sessionpolicy.StartActionDenied:
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"recording policy refused capture: %s", decision.Reason)
	case sessionpolicy.StartActionNeedOwner:
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"opening a recording writer requires an active Owner<S> binding")
	case sessionpolicy.StartActionNeedGesture:
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"recording policy granted capture, but explicit Start<S> operator gesture is missing")
	case sessionpolicy.StartActionSpentGesture:
		return nil, spec.NewDiag(spec.ErrUse, span,
			"Start<%s> token has already been consumed", start.Scope)
	case sessionpolicy.StartActionWrongStartScope:
		return nil, spec.NewDiag(spec.ErrScope, span,
			"Owner<%s> and Start<%s> belong to different scopes", owner.Scope, start.Scope)
	case sessionpolicy.StartActionOpenWriter:
	default:
		return nil, policyFailure(span, nil)
	}
	start.Consumed = true
	return &RecordingWriter{
		Scope: owner.Scope,
		Open:  true,
		owner: owner,
	}, nil
}

// Append writes a VerifiedEvent<S> to the linear RecordingWriter.
// If the owner binding expired or was revoked, the writer retires as Interrupted
// and reports the partial history count.
func (w *RecordingWriter) Append(eventScope spec.ScopeID, verified bool, payload string, span spec.Span) (written bool, partialCount int, diag *spec.Diag) {
	if w == nil {
		return false, 0, spec.NewDiag(spec.ErrUse, span, "recording writer is not open")
	}
	action, err := sessionpolicy.AppendEvent(w.Open, w.Sealed, w.Interrupted,
		w.owner != nil && w.owner.Active, verified, eventScope == w.Scope)
	if err != nil {
		return false, 0, policyFailure(span, err)
	}
	switch action {
	case sessionpolicy.AppendActionClosed:
		return false, 0, spec.NewDiag(spec.ErrUse, span, "recording writer is not open")
	case sessionpolicy.AppendActionInterrupt:
		w.Open = false
		w.Interrupted = true
		return false, len(w.Events), nil
	case sessionpolicy.AppendActionUnverified:
		return false, len(w.Events), spec.NewDiag(spec.ErrAuth, span,
			"recording writer requires a VerifiedEvent<%s>", w.Scope)
	case sessionpolicy.AppendActionWrongEventScope:
		return false, len(w.Events), spec.NewDiag(spec.ErrScope, span,
			"event scope %q does not match writer scope %q", eventScope, w.Scope)
	case sessionpolicy.AppendActionWriteEvent:
		w.Events = append(w.Events, payload)
		return true, len(w.Events), nil
	default:
		return false, 0, policyFailure(span, nil)
	}
}

// Finish consumes the linear RecordingWriter and returns Sealed or Partial status.
func (w *RecordingWriter) Finish(span spec.Span) (sealed bool, count int, diag *spec.Diag) {
	action, err := sessionpolicy.FinishRecording(w != nil && w.Open, w != nil && w.Interrupted, w != nil && w.finished)
	if err != nil {
		return false, 0, policyFailure(span, err)
	}
	switch action {
	case sessionpolicy.FinishActionInvalidWriter:
		return false, 0, spec.NewDiag(spec.ErrUse, span,
			"recording writer has already been finished or is invalid")
	case sessionpolicy.FinishActionReturnPartial:
		w.Partial = true
	case sessionpolicy.FinishActionSeal:
		w.Sealed = true
	default:
		return false, 0, policyFailure(span, nil)
	}
	w.Open = false
	w.finished = true
	return action == sessionpolicy.FinishActionSeal, len(w.Events), nil
}
