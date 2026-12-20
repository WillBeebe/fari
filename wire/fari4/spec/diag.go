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

// DiagPrecedence returns the normative Chapter 09 causal precedence rank
// (0 = earliest parse failure, 1..25 = Chapter 09 diagnostic table order).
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
	case ErrRow:
		return 4
	case ErrBound:
		return 5
	case ErrUnit:
		return 6
	case ErrSize:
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
	case ErrEffect:
		return 14
	case ErrAuth:
		return 15
	case ErrFlow:
		return 16
	case ErrRetry:
		return 17
	case ErrProtocol:
		return 18
	case ErrRole:
		return 19
	case ErrCodec:
		return 20
	case ErrCause:
		return 21
	case ErrBudget:
		return 22
	case ErrLimit:
		return 23
	case ErrProof:
		return 24
	case ErrTarget:
		return 25
	default:
		return 999
	}
}

// DiagTier returns the Chapter 09 causal tier (table row) for code:
// 0 = syntax, 1 = kind/type/infer/row, 2 = bound/unit/size, 3 = cover/shadow/recur,
// 4 = use/escape/scope, 5 = effect/auth/flow/retry, 6 = protocol/role/codec,
// 7 = cause/budget/limit, 8 = proof/target.
func DiagTier(code DiagCode) int {
	switch code {
	case ErrSyntax:
		return 0
	case ErrKind, ErrType, ErrInfer, ErrRow:
		return 1
	case ErrBound, ErrUnit, ErrSize:
		return 2
	case ErrCover, ErrShadow, ErrRecur:
		return 3
	case ErrUse, ErrEscape, ErrScope:
		return 4
	case ErrEffect, ErrAuth, ErrFlow, ErrRetry:
		return 5
	case ErrProtocol, ErrRole, ErrCodec:
		return 6
	case ErrCause, ErrBudget, ErrLimit:
		return 7
	case ErrProof, ErrTarget:
		return 8
	default:
		return 999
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
	Secondary  []*Diag       `json:"secondary,omitempty"`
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
	return a.Message < b.Message
}

func cloneDiag(d *Diag) *Diag {
	if d == nil {
		return nil
	}
	cp := *d
	if len(d.Related) > 0 {
		cp.Related = append([]RelatedSpan(nil), d.Related...)
	}
	if len(d.Secondary) > 0 {
		cp.Secondary = make([]*Diag, len(d.Secondary))
		for i, s := range d.Secondary {
			cp.Secondary[i] = cloneDiag(s)
		}
	}
	if len(d.Derivation) > 0 {
		cp.Derivation = append([]string(nil), d.Derivation...)
	}
	return &cp
}

func spansOverlap(a, b Span) bool {
	if a.IsZero() || b.IsZero() || a.File != b.File {
		return false
	}
	aEnd := a.End.Offset
	if aEnd < a.Start.Offset {
		aEnd = a.Start.Offset
	}
	bEnd := b.End.Offset
	if bEnd < b.Start.Offset {
		bEnd = b.Start.Offset
	}
	return a.Start.Offset <= bEnd && b.Start.Offset <= aEnd
}

// isDownstreamSecondary reports whether d is a downstream secondary consequence
// of an earlier-tier primary diagnostic p per Chapter 09 causal precedence:
//   - Any later-tier error at the exact same non-zero source span;
//   - Any later-tier error at an overlapping or downstream span after a Tier 0
//     (F4-SYNTAX) or Tier 1 (F4-KIND/F4-TYPE/F4-INFER/F4-ROW) foundational error;
//   - Any Tier 8 (F4-PROOF/F4-TARGET) or zero-span downstream verification error
//     following an earlier-tier failure.
func isDownstreamSecondary(p, d *Diag) bool {
	if p == nil || d == nil {
		return false
	}
	pt, dt := DiagTier(p.Code), DiagTier(d.Code)
	if dt <= pt {
		return false
	}
	// Exact same non-zero span: later-tier consequence on the same construct.
	if !p.Span.IsZero() && p.Span == d.Span {
		return true
	}
	// Downstream proof/target or zero-span module-level consequence.
	if p.Span.IsZero() || d.Span.IsZero() {
		return pt <= 1 || dt >= 8
	}
	if p.Span.File != d.Span.File {
		return false
	}
	// Foundational syntax/kind/type/infer/row failures cascade to downstream tiers in the same file.
	if pt <= 1 {
		return spansOverlap(p.Span, d.Span) || p.Span.Start.Offset <= d.Span.Start.Offset
	}
	// Downstream proof/target failures after an earlier-tier failure in the same file.
	if dt >= 8 {
		return spansOverlap(p.Span, d.Span) || p.Span.Start.Offset <= d.Span.Start.Offset
	}
	return false
}

func diagHasCode(d *Diag, code DiagCode) bool {
	if d == nil {
		return false
	}
	if d.Code == code {
		return true
	}
	for _, s := range d.Secondary {
		if diagHasCode(s, code) {
			return true
		}
	}
	return false
}

// Primary returns the earliest primary failing diagnostic by Chapter 09
// causal precedence, or nil when empty.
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

// Sort orders diagnostics deterministically by Chapter 09 causal precedence,
// then source file, span offset, and message.
func (dl DiagList) Sort() {
	sort.SliceStable(dl, func(i, j int) bool {
		return diagLess(dl[i], dl[j])
	})
}

// GroupSecondary returns a new DiagList ordered by Chapter 09 causal precedence
// with exact duplicates removed and downstream secondary errors grouped behind
// the earliest invalid primary premise (recorded in both Secondary and Related).
func (dl DiagList) GroupSecondary() DiagList {
	if len(dl) == 0 {
		return nil
	}
	cp := make(DiagList, 0, len(dl))
	for _, d := range dl {
		if d != nil {
			cp = append(cp, cloneDiag(d))
		}
	}
	if len(cp) == 0 {
		return nil
	}
	cp.Sort()

	type dedupKey struct {
		code  DiagCode
		file  string
		start int
		end   int
		msg   string
	}
	seen := make(map[dedupKey]bool, len(cp))
	dedup := make(DiagList, 0, len(cp))
	for _, d := range cp {
		k := dedupKey{
			code:  d.Code,
			file:  d.Span.File,
			start: d.Span.Start.Offset,
			end:   d.Span.End.Offset,
			msg:   d.Message,
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		dedup = append(dedup, d)
	}

	primaries := make(DiagList, 0, len(dedup))
	for _, d := range dedup {
		var parent *Diag
		for _, p := range primaries {
			if isDownstreamSecondary(p, d) {
				parent = p
				break
			}
		}
		if parent != nil {
			parent.Secondary = append(parent.Secondary, d)
			note := fmt.Sprintf("secondary %s: %s", d.Code, d.Message)
			dupNote := false
			for _, r := range parent.Related {
				if r.Span == d.Span && r.Message == note {
					dupNote = true
					break
				}
			}
			if !dupNote {
				parent.Related = append(parent.Related, RelatedSpan{
					Span:    d.Span,
					Message: note,
				})
			}
			continue
		}
		primaries = append(primaries, d)
	}
	return primaries
}

// HasCode reports whether any primary or grouped secondary diagnostic has code.
func (dl DiagList) HasCode(code DiagCode) bool {
	for _, d := range dl {
		if diagHasCode(d, code) {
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

// Err returns nil when empty, or the causally sorted and secondary-grouped DiagList.
func (dl DiagList) Err() error {
	grouped := dl.GroupSecondary()
	if len(grouped) == 0 {
		return nil
	}
	return grouped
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
		if p := e.Primary(); p != nil {
			return p.Code, true
		}
	}
	return "", false
}
