package sessions

import (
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
	if prov != ProvenanceVerifiedLive {
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"lesson requires a live verified receipt; missing live evidence")
	}
	if confidence > 100 {
		return nil, spec.NewDiag(spec.ErrBound, span,
			"lesson confidence %d must be in 0..100", confidence).
			WithConstraint("0 <= confidence <= 100")
	}
	if permit == nil || permit.Kind != "WritePermit" {
		return nil, spec.NewDiag(spec.ErrAuth, span, "lesson construction requires WritePermit")
	}
	if permit.Scope != scope {
		return nil, spec.NewDiag(spec.ErrScope, span,
			"WritePermit scope %q does not match lesson scope %q", permit.Scope, scope)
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
	if prop.Committed {
		return nil, spec.NewDiag(spec.ErrUse, span, "proposal in scope %q has already been committed", prop.Scope)
	}
	if permit == nil || permit.Kind != "CommitPermit" {
		return nil, spec.NewDiag(spec.ErrAuth, span, "committing a proposal requires CommitPermit")
	}
	if permit.Scope != prop.Scope {
		return nil, spec.NewDiag(spec.ErrScope, span,
			"CommitPermit scope %q does not match proposal scope %q", permit.Scope, prop.Scope)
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
	if !prefs.Enabled {
		return CaptureDecision{Allowed: false, Reason: "recording disabled", Facts: facts}
	}
	if !facts.OwnerBound {
		return CaptureDecision{Allowed: false, Reason: "owner not bound", Facts: facts}
	}
	if facts.PrivateTurn && !prefs.PrivateExchanges {
		return CaptureDecision{Allowed: false, Reason: "private exchanges excluded", Facts: facts}
	}
	return CaptureDecision{Allowed: true, Reason: "granted", Facts: facts}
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
	if !decision.Allowed {
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"recording policy refused capture: %s", decision.Reason)
	}
	if owner == nil || !owner.Active {
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"opening a recording writer requires an active Owner<S> binding")
	}
	if start == nil {
		return nil, spec.NewDiag(spec.ErrAuth, span,
			"recording policy granted capture, but explicit Start<S> operator gesture is missing")
	}
	if start.Consumed {
		return nil, spec.NewDiag(spec.ErrUse, span,
			"Start<%s> token has already been consumed", start.Scope)
	}
	if owner.Scope != start.Scope {
		return nil, spec.NewDiag(spec.ErrScope, span,
			"Owner<%s> and Start<%s> belong to different scopes", owner.Scope, start.Scope)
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
	if w == nil || !w.Open || w.Sealed || w.Interrupted {
		return false, 0, spec.NewDiag(spec.ErrUse, span, "recording writer is not open")
	}
	if w.owner == nil || !w.owner.Active {
		w.Open = false
		w.Interrupted = true
		return false, len(w.Events), nil
	}
	if !verified {
		return false, len(w.Events), spec.NewDiag(spec.ErrAuth, span,
			"recording writer requires a VerifiedEvent<%s>", w.Scope)
	}
	if eventScope != w.Scope {
		return false, len(w.Events), spec.NewDiag(spec.ErrScope, span,
			"event scope %q does not match writer scope %q", eventScope, w.Scope)
	}
	w.Events = append(w.Events, payload)
	return true, len(w.Events), nil
}

// Finish consumes the linear RecordingWriter and returns Sealed or Partial status.
func (w *RecordingWriter) Finish(span spec.Span) (sealed bool, count int, diag *spec.Diag) {
	if w == nil || (!w.Open && !w.Interrupted) || w.finished {
		return false, 0, spec.NewDiag(spec.ErrUse, span,
			"recording writer has already been finished or is invalid")
	}
	w.Open = false
	w.finished = true
	if w.Interrupted {
		w.Partial = true
		return false, len(w.Events), nil
	}
	w.Sealed = true
	return true, len(w.Events), nil
}
