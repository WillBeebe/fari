package ir

import (
	"fmt"
	"sort"
	"strings"
)

// DiagCode identifies a normative Fari 5 application profile diagnostic family.
type DiagCode string

const (
	ErrSyntax       DiagCode = "F5-SYNTAX"
	ErrKind         DiagCode = "F5-KIND"
	ErrType         DiagCode = "F5-TYPE"
	ErrInfer        DiagCode = "F5-INFER"
	ErrBound        DiagCode = "F5-BOUND"
	ErrUnit         DiagCode = "F5-UNIT"
	ErrSize         DiagCode = "F5-SIZE"
	ErrCover        DiagCode = "F5-COVER"
	ErrShadow       DiagCode = "F5-SHADOW"
	ErrRecur        DiagCode = "F5-RECUR"
	ErrUse          DiagCode = "F5-USE"
	ErrEscape       DiagCode = "F5-ESCAPE"
	ErrScope        DiagCode = "F5-SCOPE"
	ErrEffect       DiagCode = "F5-EFFECT"
	ErrAuth         DiagCode = "F5-AUTH"
	ErrRetry        DiagCode = "F5-RETRY"
	ErrProtocol     DiagCode = "F5-PROTOCOL"
	ErrBudget       DiagCode = "F5-BUDGET"
	ErrLimit        DiagCode = "F5-LIMIT"
	ErrSerializable DiagCode = "F5-SERIALIZABLE"
	ErrFloat        DiagCode = "F5-FLOAT"
	ErrProof        DiagCode = "F5-PROOF"
	ErrTarget       DiagCode = "F5-TARGET"
)

// DiagPrecedence returns deterministic causal ordering for diagnostics.
func DiagPrecedence(code DiagCode) int {
	switch code {
	case ErrSyntax:
		return 0
	case ErrKind:
		return 1
	case ErrType:
		return 2
	case ErrInfer:
		return 3
	case ErrBound:
		return 4
	case ErrUnit:
		return 5
	case ErrSize:
		return 6
	case ErrFloat:
		return 7
	case ErrCover:
		return 8
	case ErrShadow:
		return 9
	case ErrRecur:
		return 10
	case ErrUse:
		return 11
	case ErrEscape:
		return 12
	case ErrScope:
		return 13
	case ErrSerializable:
		return 14
	case ErrEffect:
		return 15
	case ErrAuth:
		return 16
	case ErrRetry:
		return 17
	case ErrProtocol:
		return 18
	case ErrBudget:
		return 19
	case ErrLimit:
		return 20
	case ErrProof:
		return 21
	case ErrTarget:
		return 22
	default:
		return 999
	}
}

// RelatedSpan attaches a secondary source location and note to a Diag.
type RelatedSpan struct {
	Span    Span   `json:"span"`
	Message string `json:"message"`
}

// Diag is a structured Fari 5 application compiler/verifier/admission diagnostic.
type Diag struct {
	Code       DiagCode      `json:"code"`
	Message    string        `json:"message"`
	Span       Span          `json:"span,omitempty"`
	Related    []RelatedSpan `json:"related,omitempty"`
	Expected   string        `json:"expected,omitempty"`
	Inferred   string        `json:"inferred,omitempty"`
	Constraint string        `json:"constraint,omitempty"`
	Witness    string        `json:"witness,omitempty"`
	Target     string        `json:"target,omitempty"`
	Hint       string        `json:"hint,omitempty"`
}

// NewDiag constructs a diagnostic with code, source span, and formatted message.
func NewDiag(code DiagCode, span Span, format string, args ...any) *Diag {
	return &Diag{
		Code:    code,
		Span:    span,
		Message: fmt.Sprintf(format, args...),
	}
}

// WithRelated appends a secondary source span note.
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

// WithConstraint records the failing static constraint.
func (d *Diag) WithConstraint(c string) *Diag {
	d.Constraint = c
	return d
}

// WithTarget records the target that rejected the construct.
func (d *Diag) WithTarget(target string) *Diag {
	d.Target = target
	return d
}

// WithHint records an actionable remediation hint.
func (d *Diag) WithHint(hint string) *Diag {
	d.Hint = hint
	return d
}

// Error renders a deterministic human-readable diagnostic string.
func (d *Diag) Error() string {
	if d == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", d.Code, d.Message)
	if !d.Span.IsZero() {
		fmt.Fprintf(&b, " (%s)", d.Span)
	}
	if d.Target != "" {
		fmt.Fprintf(&b, "\n  target: %s", d.Target)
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

// HasCode reports whether any diagnostic carries code.
func (dl DiagList) HasCode(code DiagCode) bool {
	for _, d := range dl {
		if d != nil && d.Code == code {
			return true
		}
	}
	return false
}

func diagLess(a, b *Diag) bool {
	if a == nil || b == nil {
		return a != nil && b == nil
	}
	pa, pb := DiagPrecedence(a.Code), DiagPrecedence(b.Code)
	if pa != pb {
		return pa < pb
	}
	if a.Span.File != b.Span.File {
		return a.Span.File < b.Span.File
	}
	if a.Span.Start.Offset != b.Span.Start.Offset {
		return a.Span.Start.Offset < b.Span.Start.Offset
	}
	if a.Span.End.Offset != b.Span.End.Offset {
		return a.Span.End.Offset < b.Span.End.Offset
	}
	if a.Target != b.Target {
		return a.Target < b.Target
	}
	return a.Message < b.Message
}

// Sort orders and deduplicates diagnostics deterministically.
func (dl DiagList) Sort() DiagList {
	if len(dl) == 0 {
		return nil
	}
	cp := make(DiagList, 0, len(dl))
	for _, d := range dl {
		if d != nil {
			cp = append(cp, d)
		}
	}
	sort.SliceStable(cp, func(i, j int) bool {
		return diagLess(cp[i], cp[j])
	})
	type dedupKey struct {
		code   DiagCode
		target string
		file   string
		start  int
		end    int
		msg    string
	}
	seen := make(map[dedupKey]bool, len(cp))
	out := make(DiagList, 0, len(cp))
	for _, d := range cp {
		k := dedupKey{
			code:   d.Code,
			target: d.Target,
			file:   d.Span.File,
			start:  d.Span.Start.Offset,
			end:    d.Span.End.Offset,
			msg:    d.Message,
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, d)
	}
	return out
}

// Primary returns the earliest diagnostic by causal precedence, or nil when empty.
func (dl DiagList) Primary() *Diag {
	var best *Diag
	for _, d := range dl {
		if d == nil {
			continue
		}
		if best == nil || diagLess(d, best) {
			best = d
		}
	}
	return best
}

// Error implements the error interface.
func (dl DiagList) Error() string {
	if len(dl) == 0 {
		return ""
	}
	parts := make([]string, 0, len(dl))
	for _, d := range dl {
		if d != nil {
			parts = append(parts, d.Error())
		}
	}
	return strings.Join(parts, "\n")
}

// Err returns nil when empty or a deterministically sorted DiagList.
func (dl DiagList) Err() error {
	sorted := dl.Sort()
	if len(sorted) == 0 {
		return nil
	}
	return sorted
}

// DiagCodeOf extracts the primary DiagCode from an error.
func DiagCodeOf(err error) (DiagCode, bool) {
	if err == nil {
		return "", false
	}
	switch e := err.(type) {
	case *Diag:
		return e.Code, true
	case DiagList:
		if p := e.Primary(); p != nil {
			return p.Code, true
		}
	}
	return "", false
}
