package bounds

import (
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestProverBasicAndReplay(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}

	cases := []struct {
		name     string
		premises []spec.Constraint
		goal     spec.Constraint
		wantOK   bool
	}{
		{
			name:   "definitional_2N_plus_3",
			goal:   spec.CEq(spec.NatVar("N").Scale(big.NewInt(2)).Add(spec.NatConst(3)), spec.NatVar("N").Add(spec.NatConst(3)).Add(spec.NatVar("N"))),
			wantOK: true,
		},
		{
			name:     "T03-03_len_geq_2_implies_1_lt_len",
			premises: []spec.Constraint{spec.CGeq(spec.NatVar("len_xs"), spec.NatConst(2))},
			goal:     spec.CLt(spec.NatConst(1), spec.NatVar("len_xs")),
			wantOK:   true,
		},
		{
			name:     "T03-04_independent_window_unprovable",
			premises: []spec.Constraint{spec.CGeq(spec.NatVar("len_xs"), spec.NatConst(2))},
			goal:     spec.CLt(spec.NatConst(1), spec.NatVar("len_ys")),
			wantOK:   false,
		},
		{
			name: "transitivity_fourier_motzkin",
			premises: []spec.Constraint{
				spec.CLeq(spec.NatVar("x"), spec.NatVar("y")),
				spec.CLeq(spec.NatVar("y"), spec.NatVar("z")),
			},
			goal:   spec.CLeq(spec.NatVar("x"), spec.NatVar("z")),
			wantOK: true,
		},
		{
			name: "unit_pivot_eq_subst",
			premises: []spec.Constraint{
				spec.CEq(spec.NatVar("x"), spec.NatVar("y").Add(spec.NatConst(2))),
				spec.CGeq(spec.NatVar("y"), spec.NatConst(3)),
			},
			goal:   spec.CGeq(spec.NatVar("x"), spec.NatConst(5)),
			wantOK: true,
		},
		{
			name: "div_floor_contradiction_2x_eq_3",
			premises: []spec.Constraint{
				spec.CEq(spec.NatVar("x").Scale(big.NewInt(2)), spec.NatConst(3)),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "residue_pair_contradiction",
			premises: []spec.Constraint{
				spec.CMod(spec.NatVar("x"), 2, 0),
				spec.CMod(spec.NatVar("x"), 2, 1),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "residue_single_gcd_contradiction",
			premises: []spec.Constraint{
				spec.CMod(spec.NatVar("x").Scale(big.NewInt(2)), 4, 1),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "bounded_finite_domain_split",
			premises: []spec.Constraint{
				spec.CLeq(spec.NatVar("x"), spec.NatConst(2)),
				spec.CNeq(spec.NatVar("x"), spec.NatConst(0)),
				spec.CNeq(spec.NatVar("x"), spec.NatConst(1)),
				spec.CNeq(spec.NatVar("x"), spec.NatConst(2)),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "disjunction_split",
			premises: []spec.Constraint{
				spec.COr(spec.CEq(spec.NatVar("x"), spec.NatConst(1)), spec.CEq(spec.NatVar("x"), spec.NatConst(2))),
			},
			goal:   spec.CLeq(spec.NatVar("x"), spec.NatConst(2)),
			wantOK: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cert, ok, diag := p.Prove(tc.premises, tc.goal, prof, span)
			if ok != tc.wantOK {
				t.Fatalf("Prove() ok=%v, want %v (diag=%v)", ok, tc.wantOK, diag)
			}
			if tc.wantOK {
				if diag != nil {
					t.Fatalf("unexpected diag on proved goal: %v", diag)
				}
				if vdiag := p.VerifyProof(cert, prof); vdiag != nil {
					t.Fatalf("VerifyProof failed on valid cert: %v", vdiag)
				}
			} else {
				if diag == nil || diag.Code != spec.ErrBound {
					t.Fatalf("expected F4-BOUND diag, got %v", diag)
				}
				if diag.Witness == "" {
					t.Fatalf("expected non-empty counterexample witness on F4-BOUND")
				}
			}
		})
	}
}

func TestProofTamperingRejected(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	premises := []spec.Constraint{
		spec.CLeq(spec.NatVar("x"), spec.NatVar("y")),
		spec.CLeq(spec.NatVar("y"), spec.NatVar("z")),
	}
	goal := spec.CLeq(spec.NatVar("x"), spec.NatVar("z"))

	cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
	if !ok || diag != nil {
		t.Fatalf("expected valid proof, got ok=%v diag=%v", ok, diag)
	}
	if vdiag := p.VerifyProof(cert, prof); vdiag != nil {
		t.Fatalf("baseline VerifyProof failed: %v", vdiag)
	}

	// 1. Tamper PremiseDigest
	c1 := cert
	c1.PremiseDigest = "0000000000000000000000000000000000000000000000000000000000000000"
	if d := p.VerifyProof(c1, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("tampered digest: want F4-PROOF, got %v", d)
	}

	// 2. Tamper Premise (without updating digest)
	c2 := cert
	c2.Premises = []spec.Constraint{spec.CTrue()}
	if d := p.VerifyProof(c2, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("tampered premise: want F4-PROOF, got %v", d)
	}

	// 3. Tamper Goal (even with recomputed digest, steps don't match)
	c3 := cert
	c3.Goal = spec.CLeq(spec.NatVar("z"), spec.NatVar("x"))
	c3.PremiseDigest, _ = spec.ComputePremiseDigest(c3.Premises, c3.Goal)
	if d := p.VerifyProof(c3, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("tampered goal: want F4-PROOF, got %v", d)
	}

	// 4. Tamper weight to negative in RuleNonNegComb
	c4 := cert
	c4.Steps = append([]spec.ProofStep(nil), cert.Steps...)
	for i := range c4.Steps {
		if c4.Steps[i].Rule == spec.RuleNonNegComb && len(c4.Steps[i].Weights) > 0 {
			c4.Steps[i].Weights = append([]string(nil), c4.Steps[i].Weights...)
			c4.Steps[i].Weights[0] = "-1"
			break
		}
	}
	if d := p.VerifyProof(c4, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("tampered negative weight: want F4-PROOF, got %v", d)
	}

	// 5. Missing contradiction (truncate last step)
	c5 := cert
	c5.Steps = cert.Steps[:len(cert.Steps)-1]
	if d := p.VerifyProof(c5, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("missing contradiction: want F4-PROOF, got %v", d)
	}
}

func TestProverLimits(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()

	// MaxConstraintsPerBody
	smallProf := prof
	smallProf.MaxConstraintsPerBody = 2
	_, ok, diag := p.Prove([]spec.Constraint{spec.CTrue(), spec.CTrue(), spec.CTrue()}, spec.CTrue(), smallProf, spec.Span{})
	if ok || diag == nil || diag.Code != spec.ErrLimit {
		t.Fatalf("expected F4-LIMIT for MaxConstraintsPerBody, got ok=%v diag=%v", ok, diag)
	}

	// MaxCoeffBits
	bigVal := new(big.Int).Lsh(big.NewInt(1), 300)
	_, ok, diag = p.Prove(nil, spec.CLeq(spec.NatConst(0), spec.NatBig(bigVal)), prof, spec.Span{})
	if ok || diag == nil || diag.Code != spec.ErrLimit {
		t.Fatalf("expected F4-LIMIT for MaxCoeffBits, got ok=%v diag=%v", ok, diag)
	}

	// MaxProofStepsAndSplits
	tinySteps := prof
	tinySteps.MaxProofStepsAndSplits = 1
	_, ok, diag = p.Prove([]spec.Constraint{spec.CLeq(spec.NatVar("x"), spec.NatConst(5))}, spec.CLeq(spec.NatVar("x"), spec.NatConst(10)), tinySteps, spec.Span{})
	if ok || diag == nil || diag.Code != spec.ErrLimit {
		t.Fatalf("expected F4-LIMIT for MaxProofStepsAndSplits, got ok=%v diag=%v", ok, diag)
	}
}

func TestExhaustiveSmallDomainProver(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	// Exhaustively test: for a, b in [0..3], (x >= a && x <= b) => x <= c
	for a := int64(0); a <= 3; a++ {
		for b := a; b <= 3; b++ {
			for c := int64(0); c <= 4; c++ {
				premises := []spec.Constraint{
					spec.CGeq(spec.NatVar("x"), spec.NatInt(a)),
					spec.CLeq(spec.NatVar("x"), spec.NatInt(b)),
				}
				goal := spec.CLeq(spec.NatVar("x"), spec.NatInt(c))
				want := b <= c
				cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
				if ok != want {
					t.Fatalf("a=%d b=%d c=%d: got ok=%v want %v (diag=%v)", a, b, c, ok, want, diag)
				}
				if ok {
					if vd := p.VerifyProof(cert, prof); vd != nil {
						t.Fatalf("a=%d b=%d c=%d: VerifyProof failed: %v", a, b, c, vd)
					}
				}
			}
		}
	}
}

func TestCheckCoverageModelGuide(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()

	cols := []spec.CoverageColumn{
		{
			Name: "role",
			Variants: []spec.CoverageVariant{
				{Name: "Implement"},
				{Name: "Design"},
				{Name: "Plan"},
				{Name: "Research"},
				{Name: "Review"},
			},
		},
		{
			Name: "tier",
			Variants: []spec.CoverageVariant{
				{Name: "Unspecified"},
				{Name: "Trivial"},
				{Name: "Standard"},
				{Name: "Complex"},
				{Name: "Critical"},
			},
		},
		{
			Name:   "read_only",
			IsBool: true,
		},
	}

	wild := &spec.WildPat{}
	ctor := func(name string) spec.Pattern { return &spec.CtorPat{Name: name} }
	bLit := func(v bool) spec.Pattern { return &spec.LitPat{Expr: &spec.BoolLitExpr{Value: v}} }

	rows := []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{ctor("Design"), wild, wild}},
		{Index: 1, Patterns: []spec.Pattern{ctor("Implement"), wild, bLit(true)}},
		{Index: 2, Patterns: []spec.Pattern{ctor("Implement"), ctor("Trivial"), bLit(false)}},
		{Index: 3, Patterns: []spec.Pattern{ctor("Implement"), wild, bLit(false)}},
		{Index: 4, Patterns: []spec.Pattern{ctor("Plan"), wild, wild}},
		{Index: 5, Patterns: []spec.Pattern{ctor("Research"), wild, wild}},
		{Index: 6, Patterns: []spec.Pattern{ctor("Review"), wild, wild}},
	}

	res, diags := p.CheckCoverage(cols, rows, prof, spec.Span{})
	if !res.Exhaustive || res.TotalTuples != 50 || res.Covered != 50 || res.MissingCount != 0 || len(diags) != 0 {
		t.Fatalf("expected 50/50 exhaustive, got res=%+v diags=%v", res, diags)
	}

	// Remove row 3 (Implement | _ | false) -> 4 uncovered, including (Implement, Standard, false).
	missingRows := append([]spec.CoverageRow(nil), rows[:3]...)
	missingRows = append(missingRows, rows[4:]...)
	res2, diags2 := p.CheckCoverage(cols, missingRows, prof, spec.Span{})
	if res2.Exhaustive || res2.MissingCount != 4 || len(diags2) != 1 || diags2[0].Code != spec.ErrCover {
		t.Fatalf("expected 4 missing + F4-COVER, got res=%+v diags=%v", res2, diags2)
	}
	foundStd := false
	for _, w := range res2.Witnesses {
		if strings.Contains(w, "Implement") && strings.Contains(w, "Standard") && strings.Contains(w, "false") {
			foundStd = true
		}
	}
	if !foundStd {
		t.Fatalf("expected (Implement, Standard, false) witness, got %v", res2.Witnesses)
	}

	// Add shadowed duplicate arm -> F4-SHADOW.
	dupRows := append(append([]spec.CoverageRow(nil), rows...), spec.CoverageRow{
		Index:    7,
		Patterns: []spec.Pattern{ctor("Design"), ctor("Trivial"), bLit(true)},
	})
	res3, diags3 := p.CheckCoverage(cols, dupRows, prof, spec.Span{})
	if !res3.Exhaustive || len(res3.ShadowedRows) != 1 || res3.ShadowedRows[0] != 7 || len(diags3) != 1 || diags3[0].Code != spec.ErrShadow {
		t.Fatalf("expected F4-SHADOW on row 7, got res=%+v diags=%v", res3, diags3)
	}
}

func TestCheckCoverageSpecialCases(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()

	// Impossible GADT variant skipped.
	gadtCols := []spec.CoverageColumn{{
		Name: "g",
		Variants: []spec.CoverageVariant{
			{Name: "Valid"},
			{Name: "ImpossibleCase", Impossible: true},
		},
	}}
	res, diags := p.CheckCoverage(gadtCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.CtorPat{Name: "Valid"}}},
	}, prof, spec.Span{})
	if !res.Exhaustive || len(diags) != 0 {
		t.Fatalf("GADT impossible variant should be skipped, got res=%+v diags=%v", res, diags)
	}

	// Guarded row does not cover without fallback.
	boolCols := []spec.CoverageColumn{{Name: "b", IsBool: true}}
	resG, diagsG := p.CheckCoverage(boolCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.WildPat{}}, Guarded: true},
	}, prof, spec.Span{})
	if resG.Exhaustive || len(diagsG) == 0 || diagsG[0].Code != spec.ErrCover {
		t.Fatalf("guarded-only row should fail F4-COVER, got res=%+v diags=%v", resG, diagsG)
	}

	// Open domain with ContainsPat requires fallback.
	openCols := []spec.CoverageColumn{{Name: "text", IsOpen: true}}
	resO, diagsO := p.CheckCoverage(openCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.ContainsPat{SetName: "Questions"}}},
	}, prof, spec.Span{})
	if resO.Exhaustive || len(diagsO) == 0 || diagsO[0].Code != spec.ErrCover {
		t.Fatalf("contains without fallback should fail F4-COVER, got res=%+v diags=%v", resO, diagsO)
	}

	// Finite enum cap (> 4096) -> F4-LIMIT.
	bigRangeCols := []spec.CoverageColumn{{
		Name:      "n",
		HasRange:  true,
		RangeLow:  big.NewInt(0),
		RangeHigh: big.NewInt(5000),
	}}
	_, diagsL := p.CheckCoverage(bigRangeCols, nil, prof, spec.Span{})
	if len(diagsL) != 1 || diagsL[0].Code != spec.ErrLimit {
		t.Fatalf("expected F4-LIMIT for >4096 domain, got %v", diagsL)
	}
}

func TestUnitsIntervalsAndCheckedArith(t *testing.T) {
	p := NewProver()
	span := spec.Span{}

	// T03-08: 1s == 1000ms
	v1, d1, err1 := p.ParseUnitLiteral("1", "s", span)
	v2, d2, err2 := p.ParseUnitLiteral("1000", "ms", span)
	if err1 != nil || err2 != nil || v1.Cmp(v2) != 0 || !d1.Equal(d2) {
		t.Fatalf("1s != 1000ms: (%v,%v,%v) vs (%v,%v,%v)", v1, d1, err1, v2, d2, err2)
	}

	// Suffix table spot checks
	for _, tc := range []struct {
		raw, suf string
		want     uint64
		dim      spec.Dim
	}{
		{"1", "m", 60_000, spec.DimBase(spec.DimBaseMS)},
		{"1", "h", 3_600_000, spec.DimBase(spec.DimBaseMS)},
		{"1", "d", 86_400_000, spec.DimBase(spec.DimBaseMS)},
		{"2", "k", 2000, spec.DimOne()},
		{"3", "M", 3_000_000, spec.DimOne()},
		{"4", "G", 4_000_000_000, spec.DimOne()},
		{"1", "KiB", 1024, spec.DimBase(spec.DimBaseBytes)},
		{"11", "MiB", 11 * 1024 * 1024, spec.DimBase(spec.DimBaseBytes)},
		{"1", "GiB", 1024 * 1024 * 1024, spec.DimBase(spec.DimBaseBytes)},
		{"15", "%", 15, spec.DimBase(spec.DimBasePercent)},
	} {
		v, d, dg := p.ParseUnitLiteral(tc.raw, tc.suf, span)
		if dg != nil || v.Uint64() != tc.want || !d.Equal(tc.dim) {
			t.Fatalf("ParseUnitLiteral(%s,%s) = (%v,%v,%v), want (%d,%v)", tc.raw, tc.suf, v, d, dg, tc.want, tc.dim)
		}
	}

	// Overflow > MaxUint64 -> F4-BOUND
	_, _, overDiag := p.ParseUnitLiteral("18446744073709551616", "", span)
	if overDiag == nil || overDiag.Code != spec.ErrBound {
		t.Fatalf("expected F4-BOUND on uint64 overflow, got %v", overDiag)
	}

	// T03-09: 1ms + 1KiB -> F4-UNIT
	iMS := Interval{Low: big.NewInt(1), High: big.NewInt(1), Dim: spec.DimBase(spec.DimBaseMS)}
	iKB := Interval{Low: big.NewInt(1024), High: big.NewInt(1024), Dim: spec.DimBase(spec.DimBaseBytes)}
	if _, d := AddInterval(iMS, iKB, span); d == nil || d.Code != spec.ErrUnit {
		t.Fatalf("T03-09: expected F4-UNIT, got %v", d)
	}

	// T03-10: 15% of 11MiB -> 1730150 bytes
	pct := Interval{Low: big.NewInt(15), High: big.NewInt(15), Dim: spec.DimBase(spec.DimBasePercent)}
	mib11 := Interval{Low: big.NewInt(11 * 1024 * 1024), High: big.NewInt(11 * 1024 * 1024), Dim: spec.DimBase(spec.DimBaseBytes)}
	resPct, dPct := PercentOfInterval(pct, mib11, span)
	if dPct != nil || resPct.Low.Int64() != 1730150 || resPct.High.Int64() != 1730150 || !resPct.Dim.Equal(spec.DimBase(spec.DimBaseBytes)) {
		t.Fatalf("T03-10: got %+v diag=%v", resPct, dPct)
	}

	// T03-07: Fin<0> rejected
	if d := CheckFin(big.NewInt(0), span); d == nil || d.Code != spec.ErrBound {
		t.Fatalf("T03-07: expected F4-BOUND on Fin<0>, got %v", d)
	}

	// T03-13 & T03-14: Checked runtime helpers
	if _, err := CheckedSub(0, 1); err != ArithUnderflow {
		t.Fatalf("T03-13: want ArithUnderflow, got %v", err)
	}
	if _, err := CheckedDiv(4, 0); err != ArithDivideByZero {
		t.Fatalf("T03-14: want ArithDivideByZero, got %v", err)
	}
	if _, err := CheckedAdd(math.MaxUint64, 1); err != ArithOverflow {
		t.Fatalf("T03-12: want ArithOverflow, got %v", err)
	}
	if got, err := CheckedPercentOf(15, 11*1024*1024); err != ArithOK || got != 1730150 {
		t.Fatalf("CheckedPercentOf(15, 11MiB) = (%d, %v), want (1730150, OK)", got, err)
	}
}

func TestRecursionAndHedgeBounds(t *testing.T) {
	p := NewProver()

	// T03-16: local=2, branching=2, depth=3, fallback=1 -> 22
	steps, fits := p.EvalRecursionBound(2, 2, 3, 1, 100)
	if steps != 22 || !fits {
		t.Fatalf("T03-16: got (%d, %v), want (22, true)", steps, fits)
	}
	// Saturates at cap+1
	stepsSat, fitsSat := p.EvalRecursionBound(2, 2, 3, 1, 20)
	if stepsSat != 21 || fitsSat {
		t.Fatalf("saturation: got (%d, %v), want (21, false)", stepsSat, fitsSat)
	}

	// T08-07: A=63, K=3, D=342 -> 1024 nodes, 65536 tickets (fits cap=65536)
	nodes, tickets, ok := p.EvalHedgeBound(63, 3, 342, 65536)
	if nodes != 1024 || tickets != 65536 || !ok {
		t.Fatalf("T08-07: got (%d, %d, %v), want (1024, 65536, true)", nodes, tickets, ok)
	}
	res, diag := PlanHedge(63, 3, 342, 65536, spec.Span{})
	if diag != nil || res == nil || res.Remaining != 65536 {
		t.Fatalf("PlanHedge T08-07 failed: res=%+v diag=%v", res, diag)
	}
	sub, sdiag := res.Split(64, spec.Span{})
	if sdiag != nil || sub.Remaining != 64 || res.Remaining != 65536-64 || res.Spent != 64 {
		t.Fatalf("Split failed: sub=%+v res=%+v diag=%v", sub, res, sdiag)
	}
	released := res.Finish()
	if released != 65536-64 || res.Remaining != 0 || !res.Finished {
		t.Fatalf("Finish failed: released=%d res=%+v", released, res)
	}

	// T08-08: A=63, K=3, D=343 -> 1027 nodes, 65728 tickets (rejected)
	nodes2, tickets2, ok2 := p.EvalHedgeBound(63, 3, 343, 65536)
	if nodes2 != 1027 || tickets2 != 65728 || ok2 {
		t.Fatalf("T08-08: got (%d, %d, %v), want (1027, 65728, false)", nodes2, tickets2, ok2)
	}
	_, diag2 := PlanHedge(63, 3, 343, 65536, spec.Span{})
	if diag2 == nil || diag2.Code != spec.ErrBudget {
		t.Fatalf("PlanHedge T08-08: expected F4-BUDGET, got %v", diag2)
	}

	// Overflow safety
	_, _, okOver := p.EvalHedgeBound(math.MaxUint64, 3, 10, 65536)
	if okOver {
		t.Fatalf("expected overflow rejection")
	}
}

func TestCheckCoverageMixedClosedOpenAndTuples(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	wild := &spec.WildPat{}
	ctor := func(name string, args ...spec.Pattern) spec.Pattern { return &spec.CtorPat{Name: name, Args: args} }
	bLit := func(v bool) spec.Pattern { return &spec.LitPat{Expr: &spec.BoolLitExpr{Value: v}} }
	sLit := func(s string) spec.Pattern { return &spec.LitPat{Expr: &spec.StringLitExpr{Value: s}} }
	iLit := func(raw string) spec.Pattern { return &spec.LitPat{Expr: &spec.IntLitExpr{Raw: raw}} }
	rng := func(lo, hi string) spec.Pattern {
		return &spec.RangePat{Low: &spec.IntLitExpr{Raw: lo}, High: &spec.IntLitExpr{Raw: hi}}
	}

	// (a) Option<Text>: Some(_), None -> exhaustive.
	optCols := []spec.CoverageColumn{{
		Name: "opt",
		Variants: []spec.CoverageVariant{
			{Name: "Some", SubColumns: []spec.CoverageColumn{{Name: "s", IsOpen: true}}},
			{Name: "None"},
		},
	}}
	resA, diagsA := p.CheckCoverage(optCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{ctor("Some", wild)}},
		{Index: 1, Patterns: []spec.Pattern{ctor("None")}},
	}, prof, spec.Span{})
	if !resA.Exhaustive || len(diagsA) != 0 {
		t.Fatalf("Option<Text> should be exhaustive, got res=%+v diags=%v", resA, diagsA)
	}

	// Option<Text> missing Some(<s>) when only Some("a") and None are present.
	resAMiss, diagsAMiss := p.CheckCoverage(optCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{ctor("Some", sLit("a"))}},
		{Index: 1, Patterns: []spec.Pattern{ctor("None")}},
	}, prof, spec.Span{})
	if resAMiss.Exhaustive || len(diagsAMiss) != 1 || diagsAMiss[0].Code != spec.ErrCover {
		t.Fatalf("Option<Text> missing wildcard Some should fail F4-COVER, got res=%+v diags=%v", resAMiss, diagsAMiss)
	}

	// (b) (Bool, Text): [true, _], [false, _] -> exhaustive.
	boolTextCols := []spec.CoverageColumn{
		{Name: "flag", IsBool: true},
		{Name: "text", IsOpen: true},
	}
	resB, diagsB := p.CheckCoverage(boolTextCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{bLit(true), wild}},
		{Index: 1, Patterns: []spec.Pattern{bLit(false), wild}},
	}, prof, spec.Span{})
	if !resB.Exhaustive || len(diagsB) != 0 {
		t.Fatalf("(Bool, Text) should be exhaustive, got res=%+v diags=%v", resB, diagsB)
	}

	// (b2) Chapter 08 Summary + ContainsPat: exhaustive with fallback, F4-COVER without.
	summaryCols := []spec.CoverageColumn{
		{
			Name: "kind",
			Variants: []spec.CoverageVariant{
				{Name: "QuestionAnswered"},
				{Name: "PendingPermission"},
				{Name: "Other"},
			},
		},
		{Name: "body", IsOpen: true},
	}
	summaryRows := []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{ctor("QuestionAnswered"), wild}},
		{Index: 1, Patterns: []spec.Pattern{ctor("PendingPermission"), wild}},
		{Index: 2, Patterns: []spec.Pattern{ctor("Other"), &spec.ContainsPat{SetName: "Q"}}},
		{Index: 3, Patterns: []spec.Pattern{ctor("Other"), wild}},
	}
	resS, diagsS := p.CheckCoverage(summaryCols, summaryRows, prof, spec.Span{})
	if !resS.Exhaustive || len(diagsS) != 0 {
		t.Fatalf("Summary with fallback should be exhaustive, got res=%+v diags=%v", resS, diagsS)
	}
	resSMiss, diagsSMiss := p.CheckCoverage(summaryCols, summaryRows[:3], prof, spec.Span{})
	if resSMiss.Exhaustive || len(diagsSMiss) != 1 || diagsSMiss[0].Code != spec.ErrCover {
		t.Fatalf("Summary without fallback should fail F4-COVER, got res=%+v diags=%v", resSMiss, diagsSMiss)
	}

	// Duplicate ContainsPat on Summary -> F4-SHADOW.
	dupContains := []spec.CoverageRow{
		summaryRows[0],
		summaryRows[1],
		summaryRows[2],
		{Index: 3, Patterns: []spec.Pattern{ctor("Other"), &spec.ContainsPat{SetName: "Q"}}},
		{Index: 4, Patterns: []spec.Pattern{ctor("Other"), wild}},
	}
	resSDup, diagsSDup := p.CheckCoverage(summaryCols, dupContains, prof, spec.Span{})
	if !resSDup.Exhaustive || len(resSDup.ShadowedRows) != 1 || resSDup.ShadowedRows[0] != 3 || len(diagsSDup) != 1 || diagsSDup[0].Code != spec.ErrShadow {
		t.Fatalf("duplicate ContainsPat should flag F4-SHADOW on row 3, got res=%+v diags=%v", resSDup, diagsSDup)
	}

	// (c) Option<Text> with [Some(_), None, _] -> row 2 shadowed.
	resC, diagsC := p.CheckCoverage(optCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{ctor("Some", wild)}},
		{Index: 1, Patterns: []spec.Pattern{ctor("None")}},
		{Index: 2, Patterns: []spec.Pattern{wild}},
	}, prof, spec.Span{})
	if !resC.Exhaustive || len(resC.ShadowedRows) != 1 || resC.ShadowedRows[0] != 2 || len(diagsC) != 1 || diagsC[0].Code != spec.ErrShadow {
		t.Fatalf("Option<Text> catch-all should flag F4-SHADOW on row 2, got res=%+v diags=%v", resC, diagsC)
	}

	// (d) TuplePat must NOT match arbitrary 2-arg named constructors.
	namedPairCols := []spec.CoverageColumn{{
		Name: "choice2",
		Variants: []spec.CoverageVariant{
			{Name: "Foo", SubColumns: []spec.CoverageColumn{{IsBool: true}, {IsBool: true}}},
			{Name: "Bar", SubColumns: []spec.CoverageColumn{{IsBool: true}, {IsBool: true}}},
		},
	}}
	resD, _ := p.CheckCoverage(namedPairCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{wild, wild}}}},
	}, prof, spec.Span{})
	if resD.Exhaustive || resD.MissingCount != 8 {
		t.Fatalf("TuplePat must not match named Foo/Bar constructors, got res=%+v", resD)
	}

	// Unnamed tuple column in mixed finite+open mode matches TuplePat properly.
	tupleCols := []spec.CoverageColumn{{
		Name: "pair",
		Variants: []spec.CoverageVariant{
			{Name: "", Arity: 2, SubColumns: []spec.CoverageColumn{{IsBool: true}, {Name: "s", IsOpen: true}}},
		},
	}}
	resT, diagsT := p.CheckCoverage(tupleCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bLit(true), wild}}}},
		{Index: 1, Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{bLit(false), wild}}}},
		{Index: 2, Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{wild, wild}}}},
	}, prof, spec.Span{})
	if !resT.Exhaustive || len(resT.ShadowedRows) != 1 || resT.ShadowedRows[0] != 2 || len(diagsT) != 1 || diagsT[0].Code != spec.ErrShadow {
		t.Fatalf("tuple column should be exhaustive with row 2 shadowed, got res=%+v diags=%v", resT, diagsT)
	}

	// (e) Mixed range + open column with range splitting & shadowing.
	rangeOpenCols := []spec.CoverageColumn{
		{Name: "n", HasRange: true, RangeLow: big.NewInt(0), RangeHigh: big.NewInt(1_000_000)},
		{Name: "s", IsOpen: true},
	}
	resR, diagsR := p.CheckCoverage(rangeOpenCols, []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{rng("0", "500000"), wild}},
		{Index: 1, Patterns: []spec.Pattern{rng("500001", "1000000"), wild}},
		{Index: 2, Patterns: []spec.Pattern{iLit("42"), wild}},
	}, prof, spec.Span{})
	if !resR.Exhaustive || len(resR.ShadowedRows) != 1 || resR.ShadowedRows[0] != 2 || len(diagsR) != 1 || diagsR[0].Code != spec.ErrShadow {
		t.Fatalf("mixed large range + open should be exhaustive with row 2 shadowed, got res=%+v diags=%v", resR, diagsR)
	}
}

func TestConModInvalidAndLarge(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}

	// Mod <= 0 must never be proved valid.
	for _, m := range []int64{0, -1, -5} {
		_, ok, diag := p.Prove(nil, spec.CMod(spec.NatVar("x"), m, 0), prof, span)
		if ok || diag == nil || diag.Code != spec.ErrBound {
			t.Fatalf("Mod=%d: expected F4-BOUND and proved=false, got ok=%v diag=%v", m, ok, diag)
		}
		_, okP, diagP := p.Prove([]spec.Constraint{spec.CMod(spec.NatVar("x"), m, 0)}, spec.CFalse(), prof, span)
		if okP || diagP == nil || diagP.Code != spec.ErrBound {
			t.Fatalf("premise Mod=%d: expected F4-BOUND, got ok=%v diag=%v", m, okP, diagP)
		}
	}

	// VerifyProof rejects crafted cert with Mod <= 0.
	badGoal := spec.CMod(spec.NatVar("x"), 0, 0)
	digest, _ := spec.ComputePremiseDigest(nil, badGoal)
	badCert := spec.ProofCert{
		Goal:          badGoal,
		PremiseDigest: digest,
		Steps: []spec.ProofStep{
			{Rule: spec.RuleNegGoal, Conclusion: spec.CFalse()},
		},
	}
	if d := p.VerifyProof(badCert, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("VerifyProof Mod=0: expected F4-PROOF, got %v", d)
	}

	// Large Mod in goal returns F4-LIMIT without OOM/hang.
	_, okL, diagL := p.Prove(nil, spec.CMod(spec.NatVar("x"), 10_000_000, 0), prof, span)
	if okL || diagL == nil || diagL.Code != spec.ErrLimit {
		t.Fatalf("large Mod: expected F4-LIMIT, got ok=%v diag=%v", okL, diagL)
	}

	// Mod == 1 is trivially valid for all x.
	cert1, ok1, diag1 := p.Prove(nil, spec.CMod(spec.NatVar("x"), 1, 0), prof, span)
	if !ok1 || diag1 != nil {
		t.Fatalf("Mod=1: expected proved=true, got ok=%v diag=%v", ok1, diag1)
	}
	if d := p.VerifyProof(cert1, prof); d != nil {
		t.Fatalf("VerifyProof Mod=1 failed: %v", d)
	}
}

func TestVerifyProofCraftedNoPanic(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	goal := spec.CFalse()
	digest, _ := spec.ComputePremiseDigest(nil, goal)

	// (a) nat_nonneg with Right.Const == nil -> F4-PROOF (no panic).
	certNilConst := spec.ProofCert{
		Goal:          goal,
		PremiseDigest: digest,
		Steps: []spec.ProofStep{
			{
				Rule: spec.RuleAxiom,
				Note: "nat_nonneg",
				Conclusion: spec.CLeq(
					spec.NatConst(0),
					spec.NatExpr{Terms: []spec.NatTerm{{Var: "x", Coeff: big.NewInt(1)}}},
				),
			},
		},
	}
	if d := p.VerifyProof(certNilConst, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("nat_nonneg nil Const: expected F4-PROOF, got %v", d)
	}

	// (a2) nil Coeff in NatTerm -> F4-PROOF (no panic).
	certNilCoeff := spec.ProofCert{
		Goal:          goal,
		PremiseDigest: digest,
		Steps: []spec.ProofStep{
			{
				Rule:       spec.RuleAxiom,
				Conclusion: spec.CLeq(spec.NatExpr{Terms: []spec.NatTerm{{Var: "x", Coeff: nil}}}, spec.NatConst(0)),
			},
		},
	}
	if d := p.VerifyProof(certNilCoeff, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("nil Coeff: expected F4-PROOF, got %v", d)
	}

	// (b) RuleExhaustiveSplit with Lower=MinInt64, Upper=MaxInt64, Branches=nil -> F4-PROOF (no int64 overflow panic).
	premises := []spec.Constraint{
		spec.CLeq(spec.NatInt(math.MinInt64), spec.NatVar("x")),
		spec.CLeq(spec.NatVar("x"), spec.NatInt(math.MaxInt64)),
	}
	pDigest, _ := spec.ComputePremiseDigest(premises, goal)
	certOverflow := spec.ProofCert{
		Premises:      premises,
		Goal:          goal,
		PremiseDigest: pDigest,
		Steps: []spec.ProofStep{
			{Rule: spec.RuleAxiom, Indices: []int{0}, Conclusion: premises[0]},
			{Rule: spec.RuleAxiom, Indices: []int{1}, Conclusion: premises[1]},
			{
				Rule:       spec.RuleExhaustiveSplit,
				Indices:    []int{0, 1},
				Var:        "x",
				Lower:      math.MinInt64,
				Upper:      math.MaxInt64,
				Conclusion: spec.CFalse(),
				Branches:   nil,
			},
		},
	}
	if d := p.VerifyProof(certOverflow, prof); d == nil || d.Code != spec.ErrProof {
		t.Fatalf("range split int64 overflow: expected F4-PROOF, got %v", d)
	}
}

func TestEvalRecursionBoundHugeDepth(t *testing.T) {
	p := NewProver()

	if s, ok := p.EvalRecursionBound(0, 1, math.MaxUint64, 0, 100); s != 0 || !ok {
		t.Fatalf("(0,1,MaxUint64,0,100) = (%d,%v), want (0,true)", s, ok)
	}
	if s, ok := p.EvalRecursionBound(1, 0, math.MaxUint64, 1, 100); s != 1 || !ok {
		t.Fatalf("(1,0,MaxUint64,1,100) = (%d,%v), want (1,true)", s, ok)
	}
	if s, ok := p.EvalRecursionBound(0, 2, math.MaxUint64, 0, 100); s != 0 || !ok {
		t.Fatalf("(0,2,MaxUint64,0,100) = (%d,%v), want (0,true)", s, ok)
	}
	if s, ok := p.EvalRecursionBound(1, 1, math.MaxUint64, 0, 100); s != 101 || ok {
		t.Fatalf("(1,1,MaxUint64,0,100) = (%d,%v), want (101,false)", s, ok)
	}
	if s, ok := p.EvalRecursionBound(1, 2, math.MaxUint64, 0, math.MaxUint64); s != math.MaxUint64 || ok {
		t.Fatalf("(1,2,MaxUint64,0,MaxUint64) = (%d,%v), want (MaxUint64,false)", s, ok)
	}
	if s, ok := p.EvalRecursionBound(50, 0, 10, 5, 20); s != 21 || ok {
		t.Fatalf("(50,0,10,5,20) = (%d,%v), want (21,false)", s, ok)
	}
	if s, ok := p.EvalRecursionBound(50, 0, 0, 5, 20); s != 5 || !ok {
		t.Fatalf("(50,0,0,5,20) = (%d,%v), want (5,true)", s, ok)
	}
	// branching == 0 with fallback > localCost must not under-report fallback!
	if s, ok := p.EvalRecursionBound(2, 0, 5, 50, 100); s != 50 || !ok {
		t.Fatalf("(2,0,5,50,100) = (%d,%v), want (50,true)", s, ok)
	}
	if s, ok := p.EvalRecursionBound(2, 0, 5, 50, 40); s != 41 || ok {
		t.Fatalf("(2,0,5,50,40) = (%d,%v), want (41,false)", s, ok)
	}
}

func TestPlanHedgeDeterministicID(t *testing.T) {
	sp1 := spec.Span{File: "a.fari", Start: spec.Pos{Offset: 10, Line: 2, Col: 1}}
	sp2 := spec.Span{File: "a.fari", Start: spec.Pos{Offset: 42, Line: 5, Col: 1}}

	r1, d1 := PlanHedge(4, 2, 3, 1000, sp1)
	r2, d2 := PlanHedge(4, 2, 3, 1000, sp1)
	if d1 != nil || d2 != nil {
		t.Fatalf("unexpected PlanHedge errors: %v, %v", d1, d2)
	}
	if r1.PlanID == "" || r1.PlanID != r2.PlanID {
		t.Fatalf("expected deterministic PlanID across identical calls, got %q vs %q", r1.PlanID, r2.PlanID)
	}
	r3, d3 := PlanHedge(4, 2, 3, 1000, sp2)
	if d3 != nil {
		t.Fatalf("unexpected PlanHedge error: %v", d3)
	}
	if r3.PlanID == r1.PlanID {
		t.Fatalf("expected distinct PlanIDs for distinct spans, both got %q", r3.PlanID)
	}
}

func TestProverFarkasAndBasisWitnessReplay(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	x, y := spec.NatVar("x"), spec.NatVar("y")

	// Multi-constraint rational Farkas synthesis + replay.
	premises := []spec.Constraint{
		spec.CLeq(x.Scale(big.NewInt(2)).Add(y), spec.NatConst(10)),
		spec.CLeq(x.Add(y.Scale(big.NewInt(2))), spec.NatConst(11)),
	}
	goal := spec.CLeq(x.Add(y), spec.NatConst(7))
	cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
	if !ok || diag != nil {
		t.Fatalf("expected proved via Farkas, got ok=%v diag=%v", ok, diag)
	}
	if vd := p.VerifyProof(cert, prof); vd != nil {
		t.Fatalf("VerifyProof failed: %v", vd)
	}
	if !hasRule(cert.Steps, spec.RuleNonNegComb) {
		t.Fatalf("expected RuleNonNegComb step in Farkas proof")
	}

	// Unprovable large-constant goal must produce an exact verified basis witness.
	largeGoal := spec.CLeq(x.Add(y), spec.NatConst(6))
	_, okL, diagL := p.Prove(premises, largeGoal, prof, spec.Span{})
	if okL || diagL == nil || diagL.Code != spec.ErrBound {
		t.Fatalf("expected F4-BOUND, got ok=%v diag=%v", okL, diagL)
	}
	assertWitnessValid(t, premises, largeGoal, diagL.Witness)
}

func BenchmarkProverSimplexWeightedBounds(b *testing.B) {
	p := NewProver()
	prof := spec.DefaultProfile()
	x, y := spec.NatVar("x"), spec.NatVar("y")
	premises := []spec.Constraint{
		spec.CLeq(x.Scale(big.NewInt(2)).Add(y), spec.NatConst(1000)),
		spec.CLeq(x.Add(y.Scale(big.NewInt(2))), spec.NatConst(1100)),
	}
	goal := spec.CLeq(x.Add(y), spec.NatConst(700))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
		if !ok || diag != nil {
			b.Fatalf("Prove failed: ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			b.Fatalf("VerifyProof failed: %v", vd)
		}
	}
}
