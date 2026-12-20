// Package literals adapts the compiler's shared Fari unit table to Fari 4
// dimensions for the lexer, the bounds prover and the standalone checker.
package literals

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/internal/kindpolicy"
)

func Suffixes() []string {
	var names []string
	for u := range kindpolicy.EachUnit {
		names = append(names, u.Suffix())
	}
	return names
}

func Lookup(suffix string) (uint64, spec.Dim, bool) {
	u, ok := kindpolicy.LookupUnit(suffix)
	if !ok {
		return 0, spec.Dim{}, false
	}
	// Create fresh dimensions. Their entries can be mutated by callers.
	switch u.Kind() {
	case kindpolicy.KindDurationValue:
		return u.Factor(), spec.DimBase(spec.DimBaseMS), true
	case kindpolicy.KindSizeValue:
		return u.Factor(), spec.DimBase(spec.DimBaseBytes), true
	case kindpolicy.KindPercent:
		return u.Factor(), spec.DimBase(spec.DimBasePercent), true
	case kindpolicy.KindCountValue:
		return u.Factor(), spec.DimOne(), true
	default:
		return 0, spec.Dim{}, false
	}
}
