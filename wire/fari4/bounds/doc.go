// Package bounds implements Package C of the Fari 4 type system:
// exact affine arithmetic proving, independent proof certificate replay,
// pattern matrix coverage and shadowing analysis, unit and interval arithmetic,
// bounded recursion recurrence evaluation, and checked hedge planning.
package bounds

import "github.com/WillBeebe/fari/wire/fari4/spec"

// Prover implements spec.BoundProver.
type Prover struct{}

// NewProver returns a new Fari 4 bound prover.
func NewProver() *Prover { return &Prover{} }

var _ spec.BoundProver = (*Prover)(nil)
