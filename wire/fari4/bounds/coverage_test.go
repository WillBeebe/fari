package bounds

import (
	"math"
	"math/big"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestCoverageLargeUIntFinAndRangeNoLimitCliff(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	wild := &spec.WildPat{}
	iLit := func(raw string) spec.Pattern { return &spec.LitPat{Expr: &spec.IntLitExpr{Raw: raw}} }
	rng := func(lo, hi string) spec.Pattern {
		return &spec.RangePat{Low: &spec.IntLitExpr{Raw: lo}, High: &spec.IntLitExpr{Raw: hi}}
	}

	uintMax := new(big.Int).SetUint64(math.MaxUint64)
	uintCol := []spec.CoverageColumn{{Name: "UInt", HasRange: true, RangeLow: big.NewInt(0), RangeHigh: uintMax}}

	// Exhaustive UInt match `{ 0 -> a, _ -> b }` must NOT hit 4096 F4-LIMIT.
	dag, res, diags := CompileSwitchDAG(uintCol, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{iLit("0")}},
		{Index: 1, Patterns: []spec.Pattern{wild}},
	}, prof, spec.Span{})
	if len(diags) != 0 || !res.Exhaustive || len(res.ShadowedRows) != 0 {
		t.Fatalf("UInt {0 -> a, _ -> b} should be exhaustive without F4-LIMIT, res=%+v diags=%v", res, diags)
	}
	if dag == nil || dag.Root < 0 || dag.SplitBudget > 8 {
		t.Fatalf("expected compact SwitchDAG for UInt, got %+v", dag)
	}
	root := dag.Nodes[dag.Root]
	if root.Kind != SwitchNodeIntRange || len(root.IntCases) != 1 || root.IntCases[0].Low != "0" || root.IntCases[0].High != "0" || root.DefaultTarget < 0 {
		t.Fatalf("expected 1 explicit [0,0] interval + DefaultTarget, got %+v", root)
	}

	// Non-exhaustive UInt match `{ 0 -> a }` -> F4-COVER with concrete witness "1", NOT F4-LIMIT.
	resMiss, diagsMiss := p.CheckCoverage(uintCol, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{iLit("0")}},
	}, prof, spec.Span{})
	if resMiss.Exhaustive || len(diagsMiss) != 1 || diagsMiss[0].Code != spec.ErrCover || len(resMiss.Witnesses) == 0 || resMiss.Witnesses[0] != "1" {
		t.Fatalf("UInt missing fallback should return F4-COVER with witness '1', res=%+v diags=%v", resMiss, diagsMiss)
	}

	// Large Fin<1000000> partitioned completely + shadowed subinterval -> F4-SHADOW only.
	finCol := []spec.CoverageColumn{{Name: "Fin<1000000>", HasRange: true, RangeLow: big.NewInt(0), RangeHigh: big.NewInt(999999)}}
	resFin, diagsFin := p.CheckCoverage(finCol, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{rng("0", "499999")}},
		{Index: 1, Patterns: []spec.Pattern{rng("500000", "999999")}},
		{Index: 2, Patterns: []spec.Pattern{iLit("42")}},
	}, prof, spec.Span{})
	if !resFin.Exhaustive || resFin.TotalTuples != 1000000 || resFin.Covered != 1000000 || len(resFin.ShadowedRows) != 1 || resFin.ShadowedRows[0] != 2 || len(diagsFin) != 1 || diagsFin[0].Code != spec.ErrShadow {
		t.Fatalf("Fin<1000000> unexpected result: res=%+v diags=%v", resFin, diagsFin)
	}

	// Large Range<0, 5000> mixed with closed Choice + Necessary-Column + DAG sharing.
	mixedCols := []spec.CoverageColumn{
		{Name: "x", HasRange: true, RangeLow: big.NewInt(0), RangeHigh: big.NewInt(5000)},
		{Name: "ok", IsBool: true},
	}
	dagMix, resMix, diagsMix := CompileSwitchDAG(mixedCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{wild, &spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}}},
		{Index: 1, Patterns: []spec.Pattern{iLit("100"), &spec.LitPat{Expr: &spec.BoolLitExpr{Value: false}}}},
		{Index: 2, Patterns: []spec.Pattern{wild, &spec.LitPat{Expr: &spec.BoolLitExpr{Value: false}}}},
	}, prof, spec.Span{})
	if !resMix.Exhaustive || len(diagsMix) != 0 || resMix.TotalTuples != 10002 || resMix.Covered != 10002 {
		t.Fatalf("mixed large range + bool failed: res=%+v diags=%v", resMix, diagsMix)
	}
	// Necessary-column heuristic must pick column 1 ("ok" bool, 0 wilds, tested in all rows)
	// at root BEFORE splitting column 0's 5001-element range!
	if dagMix.Nodes[dagMix.Root].Kind != SwitchNodeBool || dagMix.Nodes[dagMix.Root].Path.Column != 1 {
		t.Fatalf("expected necessary-column heuristic to split Bool col 1 at root, got %+v", dagMix.Nodes[dagMix.Root])
	}
}

func TestSwitchDAGHashConsingAndOpenContains(t *testing.T) {
	prof := spec.DefaultProfile()
	wild := &spec.WildPat{}
	ctor := func(name string, args ...spec.Pattern) spec.Pattern { return &spec.CtorPat{Name: name, Args: args} }

	cols := []spec.CoverageColumn{
		{
			Name: "choice",
			Variants: []spec.CoverageVariant{
				{Name: "A"},
				{Name: "B"},
				{Name: "C", Arity: 1, SubColumns: []spec.CoverageColumn{{Name: "n", HasRange: true, RangeLow: big.NewInt(0), RangeHigh: big.NewInt(100000)}}},
			},
		},
		{Name: "msg", IsOpen: true},
	}
	dag, res, diags := CompileSwitchDAG(cols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{ctor("A"), wild}},
		{Index: 1, Patterns: []spec.Pattern{ctor("B"), wild}},
		{Index: 2, Patterns: []spec.Pattern{ctor("C", &spec.LitPat{Expr: &spec.IntLitExpr{Raw: "7"}}), wild}},
		{Index: 3, Patterns: []spec.Pattern{ctor("C", wild), &spec.ContainsPat{SetName: "Q"}}},
		{Index: 4, Patterns: []spec.Pattern{ctor("C", wild), &spec.ContainsPat{SetName: "Q"}}},
		{Index: 5, Patterns: []spec.Pattern{ctor("C", wild), wild}},
	}, prof, spec.Span{})
	if !res.Exhaustive || len(res.ShadowedRows) != 1 || res.ShadowedRows[0] != 4 || len(diags) != 1 || diags[0].Code != spec.ErrShadow {
		t.Fatalf("nested range + contains result unexpected: res=%+v diags=%v", res, diags)
	}
	if dag == nil || dag.Root < 0 || dag.MaxDepth > 4 {
		t.Fatalf("unexpected DAG depth/shape: %+v", dag)
	}
}
