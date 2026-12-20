// Package sessions implements Package E of the Fari 4 type system:
// the 9-act typed conversation stream machine, application protocol product
// and duality checking, linear session endpoints, actor mesh admission algebra,
// handler/role restrictions, round settlement & tally operators, memory standing,
// and recording lifecycle checks (docs/fari4/{05-conversation,08-programs}.md).
package sessions

import "github.com/WillBeebe/fari/wire/fari4/spec"

// Checker implements spec.SessionChecker for Package E.
type Checker struct{}

var _ spec.SessionChecker = (*Checker)(nil)

// NewChecker returns a new Package E SessionChecker.
func NewChecker() *Checker {
	return &Checker{}
}

// Session decisions accept only closed choices, booleans and counts. A failed
// evaluation or an unhandled action indicates a compiler/adapter mismatch.
func policyFailure(span spec.Span, err error) *spec.Diag {
	if err != nil {
		return spec.NewDiag(spec.ErrTarget, span, "session policy failed: %v", err)
	}
	return spec.NewDiag(spec.ErrTarget, span, "unexpected session policy action")
}
