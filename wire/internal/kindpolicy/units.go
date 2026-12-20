// Package kindpolicy supplies the compiler's generated inference rules and
// shared source units. The indexes below are built once from policy.fari.
package kindpolicy

import (
	"math"
	"time"
)

var sourceUnits, bySuffix = indexUnits()

func indexUnits() ([]Unit, map[string]Unit) {
	all, err := Units()
	if err != nil {
		panic(err)
	}
	lookup := make(map[string]Unit, len(all))
	for _, u := range all {
		_, duplicate := lookup[u.Suffix()]
		if duplicate || u.Factor() == 0 || (u.Kind() == KindDurationValue && u.Factor() > math.MaxInt64/uint64(time.Millisecond)) {
			panic("invalid compiled-in unit: " + u.Suffix())
		}
		lookup[u.Suffix()] = u
	}
	return all, lookup
}

// EachUnit iterates in lexer order without exposing the backing slice.
func EachUnit(yield func(Unit) bool) {
	for _, u := range sourceUnits {
		if !yield(u) {
			return
		}
	}
}

func LookupUnit(suffix string) (Unit, bool) {
	u, ok := bySuffix[suffix]
	return u, ok
}
