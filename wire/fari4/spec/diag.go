package spec

import (
	"fmt"
	"sort"
	"strings"
)

// DiagCode identifies a normative Fari 4 diagnostic family (Chapter 09).
type DiagCode string

const (
	// Syntax parse error (distinct from type/bound/kind rejection per Chapter 10).
	ErrSyntax DiagCode = "F4-SYNTAX"

	// Static kind, type, inference, and row diagnostics.
	ErrKind  DiagCode = "F4-KIND"
	ErrType  DiagCode = "F4-TYPE"
	ErrInfer DiagCode = "F4-INFER"
	ErrRow   DiagCode = "F4-ROW"

	// Arithmetic, dimension, and wire/acoustic size diagnostics.
	ErrBound DiagCode = "F4-BOUND"
	ErrUnit  DiagCode = "F4-UNIT"
	ErrSize  DiagCode = "F4-SIZE"

	// Pattern matching and recursion diagnostics.
	ErrCover  DiagCode = "F4-COVER"
	ErrShadow DiagCode = "F4-SHADOW"
	ErrRecur  DiagCode = "F4-RECUR"

	// Ownership, witness escape, and live-scope diagnostics.
	ErrUse    DiagCode = "F4-USE"
	ErrEscape DiagCode = "F4-ESCAPE"
	ErrScope  DiagCode = "F4-SCOPE"

	// Effects, authority, information flow, and retry diagnostics.
	ErrEffect DiagCode = "F4-EFFECT"
	ErrAuth   DiagCode = "F4-AUTH"
	ErrFlow   DiagCode = "F4-FLOW"
	ErrRetry  DiagCode = "F4-RETRY"

	// Protocol, actor role, and codec diagnostics.
	ErrProtocol DiagCode = "F4-PROTOCOL"
	ErrRole     DiagCode = "F4-ROLE"
	ErrCodec    DiagCode = "F4-CODEC"

	// Causal activation, runtime budget, and compiler capacity diagnostics.
	ErrCause  DiagCode = "F4-CAUSE"
	ErrBudget DiagCode = "F4-BUDGET"
	ErrLimit  DiagCode = "F4-LIMIT"

	// Evidence verification and target contract diagnostics.
	ErrProof  DiagCode = "F4-PROOF"
	ErrTarget DiagCode = "F4-TARGET"
)

// AllDiagCodes returns the 25 normative F4-* diagnostic families in Chapter 09 order.
func AllDiagCodes() []DiagCode {
	return []DiagCode{
		ErrKind, ErrType, ErrInfer, ErrRow,
		ErrBound, ErrUnit, ErrSize,
		ErrCover, ErrShadow, ErrRecur,
		ErrUse, ErrEscape, ErrScope,
		ErrEffect, ErrAuth, ErrFlow, ErrRetry,
		ErrProtocol, ErrRole, ErrCodec,
		ErrCause, ErrBudget, ErrLimit,
		ErrProof, ErrTarget,
	}
}

// RelatedSpan attaches a secondary source location and explanation to a Diag.
type RelatedSpan struct {
	Span    Span   `json:"span"`
	Message string `json:"message"`
}

// Diag is a structured Fari 4 diagnostic. Messages and witnesses must never
// interpolate private runtime values.
type Diag struct {
	Code       DiagCode      `json:"code"`
	Message    string        `json:"message"`
	Span       Span          `json:"span,omitempty"`
	Related    []RelatedSpan `json:"related,omitempty"`
	Expected   string        `json:"expected,omitempty"`
	Inferred   string        `json:"inferred,omitempty"`
	Constraint string        `json:"constraint,omitempty"`
	Witness    string        `json:"witness,omitempty"`
	Derivation []string      `json:"derivation,omitempty"`
	Origin     string        `json:"origin,omitempty"`
	Hint       string        `json:"hint,omitempty"`
}

// NewDiag constructs a primary diagnostic with code, span, and formatted message.
func NewDiag(code DiagCode, span Span, format string, args ...any) *Diag {
	return &Diag{
		Code:    code,
		Span:    span,
		Message: fmt.Sprintf(format, args...),
	}
}

// WithRelated appends a related span note.
func (d *Diag) WithRelated(span Span, format string, args ...any) *Diag {
	d.Related = append(d.Related, RelatedSpan{Span: span, Message: fmt.Sprintf(format, args...)})
	return d
}

// WithExpectedInferred records expected and inferred forms.
func (d *Diag) WithExpectedInferred(expected, inferred string) *Diag {
	d.Expected = expected
	d.Inferred = inferred
	return d
}

// WithWitness records a safe static counterexample witness.
func (d *Diag) WithWitness(w string) *Diag {
	d.Witness = w
	return d
}

// WithConstraint records the failing constraint text.
func (d *Diag) WithConstraint(c string) *Diag {
	d.Constraint = c
	return d
}

// WithOrigin records the implicated linear/affine/scope origin.
func (d *Diag) WithOrigin(origin string) *Diag {
	d.Origin = origin
	return d
}

// Error renders a deterministic human-readable diagnostic.
func (d *Diag) Error() string {
	if d == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", d.Code, d.Message)
	if !d.Span.IsZero() {
		fmt.Fprintf(&b, " (%s)", d.Span)
	}
	if d.Expected != "" || d.Inferred != "" {
		fmt.Fprintf(&b, "\n  expected: %s\n  inferred: %s", d.Expected, d.Inferred)
	}
	if d.Constraint != "" {
		fmt.Fprintf(&b, "\n  constraint: %s", d.Constraint)
	}
	if d.Witness != "" {
		fmt.Fprintf(&b, "\n  witness: %s", d.Witness)
	}
	for _, r := range d.Related {
		if !r.Span.IsZero() {
			fmt.Fprintf(&b, "\n  note (%s): %s", r.Span, r.Message)
		} else {
			fmt.Fprintf(&b, "\n  note: %s", r.Message)
		}
	}
	if d.Hint != "" {
		fmt.Fprintf(&b, "\n  hint: %s", d.Hint)
	}
	return b.String()
}

// DiagList is a deterministically ordered list of diagnostics.
type DiagList []*Diag

// Add appends non-nil diagnostics.
func (dl *DiagList) Add(ds ...*Diag) {
	for _, d := range ds {
		if d != nil {
			*dl = append(*dl, d)
		}
	}
}

// HasErrors reports whether any diagnostic is recorded.
func (dl DiagList) HasErrors() bool { return len(dl) > 0 }

// Primary returns the first diagnostic (after deterministic sort order), or nil.
func (dl DiagList) Primary() *Diag {
	if len(dl) == 0 {
		return nil
	}
	return dl[0]
}

// Sort orders diagnostics deterministically by byte offset, code, and message.
func (dl DiagList) Sort() {
	sort.SliceStable(dl, func(i, j int) bool {
		a, b := dl[i], dl[j]
		if a.Span.File != b.Span.File {
			return a.Span.File < b.Span.File
		}
		if a.Span.Start.Offset != b.Span.Start.Offset {
			return a.Span.Start.Offset < b.Span.Start.Offset
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Message < b.Message
	})
}

// HasCode reports whether any diagnostic has the given code.
func (dl DiagList) HasCode(code DiagCode) bool {
	for _, d := range dl {
		if d != nil && d.Code == code {
			return true
		}
	}
	return false
}

// Error implements the error interface.
func (dl DiagList) Error() string {
	if len(dl) == 0 {
		return ""
	}
	parts := make([]string, 0, len(dl))
	for _, d := range dl {
		parts = append(parts, d.Error())
	}
	return strings.Join(parts, "\n")
}

// Err returns nil when empty, or the sorted DiagList.
func (dl DiagList) Err() error {
	if len(dl) == 0 {
		return nil
	}
	cp := make(DiagList, len(dl))
	copy(cp, dl)
	cp.Sort()
	return cp
}

// DiagCodeOf extracts the primary DiagCode from an error, if any.
func DiagCodeOf(err error) (DiagCode, bool) {
	if err == nil {
		return "", false
	}
	switch e := err.(type) {
	case *Diag:
		return e.Code, true
	case DiagList:
		if len(e) > 0 && e[0] != nil {
			return e[0].Code, true
		}
	}
	return "", false
}
