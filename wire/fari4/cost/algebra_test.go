package cost

import (
	"math/big"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func assertLazyNilMaps(t *testing.T, label string, cs spec.CostSummary, wantDepth uint64) {
	t.Helper()
	if cs.Depth != wantDepth || cs.Cumulative != nil || cs.DeltaLow != nil || cs.DeltaHigh != nil || cs.Peak != nil {
		t.Fatalf("%s: expected lazy nil maps (depth=%d), got %+v", label, wantDepth, cs)
	}
}

func assertDimTuple(t *testing.T, label string, cs spec.CostSummary, dim string, c, dl, dh, p int64) {
	t.Helper()
	check := func(field string, m map[string]*big.Int, want int64) {
		v, ok := m[dim]
		if !ok || v == nil {
			t.Fatalf("%s: missing explicit key %q in %s (want %d)", label, dim, field, want)
		}
		if v.Int64() != want {
			t.Fatalf("%s: %s[%q] = %s, want %d", label, field, dim, v, want)
		}
	}
	check("Cumulative", cs.Cumulative, c)
	check("DeltaLow", cs.DeltaLow, dl)
	check("DeltaHigh", cs.DeltaHigh, dh)
	check("Peak", cs.Peak, p)
}

func TestCostAlgebraLazyZeroAndExplicitZeroKeys(t *testing.T) {
	an := NewAnalyzer()

	// Zero-cost fast paths stay lazy (nil maps).
	assertLazyNilMaps(t, "Alloc(0)", Alloc("bytes", 0), 0)
	assertLazyNilMaps(t, "Free(0)", Free("bytes", 0), 0)
	assertLazyNilMaps(t, "Step(0)", Step("steps", 0), 0)
	assertLazyNilMaps(t, "Seq(empty, empty)", an.Seq(spec.CostSummary{Depth: 1}, spec.CostSummary{Depth: 2}), 3)
	assertLazyNilMaps(t, "Branch(empty, empty)", an.Branch(spec.CostSummary{Depth: 2}, spec.CostSummary{Depth: 5}), 5)
	assertLazyNilMaps(t, "Parallel(empty, empty)", an.Parallel(spec.CostSummary{Depth: 1}, spec.CostSummary{Depth: 3}, 2), 5)
	assertLazyNilMaps(t, "Loop(active, 0)", an.Loop(Alloc("bytes", 4), 0), 0)
	assertLazyNilMaps(t, "Loop(empty, 3)", an.Loop(spec.CostSummary{Depth: 2}, 3), 6)

	// Step(n>0) populates explicit 0 in DeltaLow, DeltaHigh, and Peak.
	st := Step("steps", 5)
	assertDimTuple(t, "Step(steps, 5)", st, "steps", 5, 0, 0, 0)

	// Partial input (only Cumulative set) still populates all 4 maps across Seq/Branch/Parallel/Loop.
	partial := spec.CostSummary{Cumulative: map[string]*big.Int{"steps": big.NewInt(3)}, Depth: 1}
	freeB := Free("bytes", 10)

	seq := an.Seq(partial, freeB)
	assertDimTuple(t, "Seq steps", seq, "steps", 3, 0, 0, 0)
	assertDimTuple(t, "Seq bytes", seq, "bytes", 0, -10, -10, 0)

	br := an.Branch(partial, freeB)
	assertDimTuple(t, "Branch steps", br, "steps", 3, 0, 0, 0)
	assertDimTuple(t, "Branch bytes", br, "bytes", 0, -10, 0, 0)

	par := an.Parallel(partial, Alloc("bytes", 4), 1)
	assertDimTuple(t, "Parallel steps", par, "steps", 3, 0, 0, 0)
	assertDimTuple(t, "Parallel bytes", par, "bytes", 4, 4, 4, 4)

	lp := an.Loop(partial, 4)
	assertDimTuple(t, "Loop steps", lp, "steps", 12, 0, 0, 0)
}
