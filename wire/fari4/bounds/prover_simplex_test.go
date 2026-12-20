package bounds

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func parseWitnessMap(t *testing.T, w string) map[string]*big.Int {
	t.Helper()
	if w == "" || w == "ground" {
		return map[string]*big.Int{}
	}
	out := make(map[string]*big.Int)
	for _, part := range strings.Split(w, ",") {
		part = strings.TrimSpace(part)
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			t.Fatalf("malformed witness entry %q in %q", part, w)
		}
		v, ok := new(big.Int).SetString(strings.TrimSpace(kv[1]), 10)
		if !ok {
			t.Fatalf("malformed witness value %q in %q", kv[1], w)
		}
		if v.Sign() < 0 {
			t.Fatalf("negative witness value for %s: %s (Nat >= 0 violated)", kv[0], v)
		}
		out[strings.TrimSpace(kv[0])] = v
	}
	return out
}

func assertWitnessValid(t *testing.T, premises []spec.Constraint, goal spec.Constraint, w string) {
	t.Helper()
	if w == "" {
		t.Fatalf("expected non-empty counterexample witness")
	}
	env := parseWitnessMap(t, w)
	for i, pr := range premises {
		if !evalConstraint(pr, env) {
			t.Fatalf("witness %q violates premise[%d]: %s", w, i, pr)
		}
	}
	if evalConstraint(goal, env) {
		t.Fatalf("witness %q unexpectedly satisfies goal: %s", w, goal)
	}
}

func hasRule(steps []spec.ProofStep, rule spec.ProofRule) bool {
	for _, st := range steps {
		if st.Rule == rule {
			return true
		}
		for _, br := range st.Branches {
			if hasRule(br, rule) {
				return true
			}
		}
	}
	return false
}

func hasNote(steps []spec.ProofStep, note string) bool {
	for _, st := range steps {
		if st.Note == note {
			return true
		}
		for _, br := range st.Branches {
			if hasNote(br, note) {
				return true
			}
		}
	}
	return false
}

func TestSimplexFarkasCertificates(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}

	t.Run("non_unit_rational_farkas_weights", func(t *testing.T) {
		x, y := spec.NatVar("x"), spec.NatVar("y")
		// 2x + 3y <= 5, x - y <= 1, x >= 2 => 2x+3y + 3(x-y) = 5x <= 8 vs x >= 2 (5x >= 10)
		premises := []spec.Constraint{
			spec.CLeq(x.Scale(big.NewInt(2)).Add(y.Scale(big.NewInt(3))), spec.NatConst(5)),
			spec.CLeq(x, y.Add(spec.NatConst(1))),
		}
		goal := spec.CLeq(x, spec.NatConst(1))
		cert, ok, diag := p.Prove(premises, goal, prof, span)
		if !ok || diag != nil {
			t.Fatalf("expected proved, got ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			t.Fatalf("VerifyProof failed: %v", vd)
		}
		if !hasRule(cert.Steps, spec.RuleNonNegComb) {
			t.Fatalf("expected RuleNonNegComb Farkas step in proof")
		}
		// Verify determinism.
		cert2, ok2, diag2 := p.Prove(premises, goal, prof, span)
		if !ok2 || diag2 != nil || !reflect.DeepEqual(cert.Steps, cert2.Steps) || cert.PremiseDigest != cert2.PremiseDigest {
			t.Fatalf("expected deterministic proof steps across identical calls")
		}
	})

	t.Run("coupled_diamond_fm_killer", func(t *testing.T) {
		// 12-variable coupled diamond system that causes exponential blowup in unpruned Fourier-Motzkin.
		const n = 12
		xs := make([]spec.NatExpr, n)
		for i := 0; i < n; i++ {
			xs[i] = spec.NatVar(fmt.Sprintf("v%02d", i))
		}
		var premises []spec.Constraint
		premises = append(premises, spec.CGeq(xs[0], spec.NatConst(100)))
		for i := 0; i < n-1; i++ {
			// v_i <= v_{i+1} + 1  (two paths for FM blowup via auxiliary slack constraints)
			premises = append(premises, spec.CLeq(xs[i], xs[i+1].Add(spec.NatConst(1))))
			premises = append(premises, spec.CLeq(xs[i], xs[i+1].Add(spec.NatConst(2))))
		}
		// Goal: v_{n-1} >= 100 - (n-1)
		goal := spec.CGeq(xs[n-1], spec.NatConst(100-(n-1)))
		cert, ok, diag := p.Prove(premises, goal, prof, span)
		if !ok || diag != nil {
			t.Fatalf("expected proved, got ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			t.Fatalf("VerifyProof failed: %v", vd)
		}
		if !hasRule(cert.Steps, spec.RuleNonNegComb) {
			t.Fatalf("expected RuleNonNegComb Farkas step")
		}
		if len(cert.Steps) > 64 {
			t.Fatalf("expected compact Simplex+Farkas proof, got %d steps", len(cert.Steps))
		}
	})

	t.Run("weighted_3var_simplex", func(t *testing.T) {
		x, y, z := spec.NatVar("x"), spec.NatVar("y"), spec.NatVar("z")
		// 3x + 2y + z <= 10, x + 3y + 2z <= 12, 2x + y + 3z <= 14 => 6(x+y+z) <= 36 => x+y+z <= 6
		premises := []spec.Constraint{
			spec.CLeq(x.Scale(big.NewInt(3)).Add(y.Scale(big.NewInt(2))).Add(z), spec.NatConst(10)),
			spec.CLeq(x.Add(y.Scale(big.NewInt(3))).Add(z.Scale(big.NewInt(2))), spec.NatConst(12)),
			spec.CLeq(x.Scale(big.NewInt(2)).Add(y).Add(z.Scale(big.NewInt(3))), spec.NatConst(14)),
		}
		goal := spec.CLeq(x.Add(y).Add(z), spec.NatConst(6))
		cert, ok, diag := p.Prove(premises, goal, prof, span)
		if !ok || diag != nil {
			t.Fatalf("expected proved, got ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			t.Fatalf("VerifyProof failed: %v", vd)
		}
		// In Z>=0, x+y+z == 6 implies y<=x<=z-2<=y => 3y+2 == 6 (impossible!),
		// so x+y+z <= 5 is actually PROVABLE in LIA (even though Q-feasible at (4/3, 4/3, 10/3)).
		cert5, ok5, diag5 := p.Prove(premises, spec.CLeq(x.Add(y).Add(z), spec.NatConst(5)), prof, span)
		if !ok5 || diag5 != nil {
			t.Fatalf("expected x+y+z <= 5 proved in LIA, got ok=%v diag=%v", ok5, diag5)
		}
		if vd := p.VerifyProof(cert5, prof); vd != nil {
			t.Fatalf("VerifyProof failed on x+y+z <= 5: %v", vd)
		}
		// Tighter bound x+y+z <= 4 must be disproved with a valid witness (e.g. (0,1,4)).
		_, ok2, diag2 := p.Prove(premises, spec.CLeq(x.Add(y).Add(z), spec.NatConst(4)), prof, span)
		if ok2 || diag2 == nil || diag2.Code != spec.ErrBound {
			t.Fatalf("expected F4-BOUND for x+y+z <= 4, got ok=%v diag=%v", ok2, diag2)
		}
		assertWitnessValid(t, premises, spec.CLeq(x.Add(y).Add(z), spec.NatConst(4)), diag2.Witness)
	})

	t.Run("farkas_system_with_no_unit_eq", func(t *testing.T) {
		x, y := spec.NatVar("x"), spec.NatVar("y")
		// 2x + 3y == 12, x <= 2 => 3y >= 8 => y >= 3 (via div_floor/Gomory/B&B)
		premises := []spec.Constraint{
			spec.CEq(x.Scale(big.NewInt(2)).Add(y.Scale(big.NewInt(3))), spec.NatConst(12)),
			spec.CLeq(x, spec.NatConst(2)),
		}
		goal := spec.CGeq(y, spec.NatConst(3))
		cert, ok, diag := p.Prove(premises, goal, prof, span)
		if !ok || diag != nil {
			t.Fatalf("expected proved, got ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			t.Fatalf("VerifyProof failed: %v", vd)
		}
	})
}

func TestGomoryAndBranchAndBoundLIA(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}
	x, y := spec.NatVar("x"), spec.NatVar("y")

	cases := []struct {
		name     string
		premises []spec.Constraint
		goal     spec.Constraint
		wantOK   bool
	}{
		{
			name: "q_sat_z_unsat_5_3_12",
			// Q-SAT at (1.5, 1.5), Z-UNSAT!
			premises: []spec.Constraint{
				spec.CLeq(x.Scale(big.NewInt(5)).Add(y.Scale(big.NewInt(3))), spec.NatConst(12)),
				spec.CLeq(x.Scale(big.NewInt(3)).Add(y.Scale(big.NewInt(5))), spec.NatConst(12)),
				spec.CGeq(x.Add(y), spec.NatConst(3)),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "q_sat_z_unsat_3_5_11",
			// Q-SAT at (11/8, 11/8), Z-UNSAT (2x+2y >= 5 => x+y >= 3, impossible in Z>=0)
			premises: []spec.Constraint{
				spec.CLeq(x.Scale(big.NewInt(3)).Add(y.Scale(big.NewInt(5))), spec.NatConst(11)),
				spec.CLeq(x.Scale(big.NewInt(5)).Add(y.Scale(big.NewInt(3))), spec.NatConst(11)),
				spec.CGeq(x.Scale(big.NewInt(2)).Add(y.Scale(big.NewInt(2))), spec.NatConst(5)),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "q_sat_z_unsat_4_7_16",
			// Q-SAT at (16/11, 16/11), 3(x+y) = 96/11 > 8; Z-UNSAT!
			premises: []spec.Constraint{
				spec.CLeq(x.Scale(big.NewInt(4)).Add(y.Scale(big.NewInt(7))), spec.NatConst(16)),
				spec.CLeq(x.Scale(big.NewInt(7)).Add(y.Scale(big.NewInt(4))), spec.NatConst(16)),
				spec.CGeq(x.Scale(big.NewInt(3)).Add(y.Scale(big.NewInt(3))), spec.NatConst(8)),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "unbounded_2x_2y_eq_5",
			premises: []spec.Constraint{
				spec.CEq(x.Scale(big.NewInt(2)).Add(y.Scale(big.NewInt(2))), spec.NatConst(5)),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "q_sat_z_unsat_tight_eq_odd",
			// 2x + 3y == 7 has (2,1) SAT, so 2x+3y==7 && x<=1 && y<=1 is Z-UNSAT
			premises: []spec.Constraint{
				spec.CEq(x.Scale(big.NewInt(2)).Add(y.Scale(big.NewInt(3))), spec.NatConst(7)),
				spec.CLeq(x, spec.NatConst(1)),
				spec.CLeq(y, spec.NatConst(1)),
			},
			goal:   spec.CFalse(),
			wantOK: true,
		},
		{
			name: "int_sat_5_3_12_without_ge3",
			// SAT at (0,0) or (2,0) etc.
			premises: []spec.Constraint{
				spec.CLeq(x.Scale(big.NewInt(5)).Add(y.Scale(big.NewInt(3))), spec.NatConst(12)),
				spec.CLeq(x.Scale(big.NewInt(3)).Add(y.Scale(big.NewInt(5))), spec.NatConst(12)),
			},
			goal:   spec.CGeq(x.Add(y), spec.NatConst(3)),
			wantOK: false,
		},
		{
			name: "q_sat_z_unsat_coprime_triangle",
			// x,y >= 0; 2x + 3y <= 7; 3x + 2y <= 7; 2x + 2y >= 5 (Q: (1.4,1.4) sum=2.8, 5.6>=5; Z: x+y>=3 => impossible!)
			premises: []spec.Constraint{
				spec.CLeq(x.Scale(big.NewInt(2)).Add(y.Scale(big.NewInt(3))), spec.NatConst(7)),
				spec.CLeq(x.Scale(big.NewInt(3)).Add(y.Scale(big.NewInt(2))), spec.NatConst(7)),
				spec.CGeq(x.Scale(big.NewInt(2)).Add(y.Scale(big.NewInt(2))), spec.NatConst(5)),
			},
			goal:   spec.CFalse(),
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
					t.Fatalf("unexpected diag: %v", diag)
				}
				if vd := p.VerifyProof(cert, prof); vd != nil {
					t.Fatalf("VerifyProof failed: %v", vd)
				}
			} else {
				if diag == nil || diag.Code != spec.ErrBound {
					t.Fatalf("expected F4-BOUND, got %v", diag)
				}
				assertWitnessValid(t, tc.premises, tc.goal, diag.Witness)
			}
		})
	}
}

func TestVerifyProofIntSplitAndTampering(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	x := spec.NatVar("x")
	premises := []spec.Constraint{
		spec.CGeq(x, spec.NatConst(5)),
		spec.CLeq(x, spec.NatConst(6)),
		spec.CNeq(x, spec.NatConst(5)),
		spec.CNeq(x, spec.NatConst(6)),
	}
	goal := spec.CFalse()
	digest, _ := spec.ComputePremiseDigest(premises, goal)

	// Valid manual int_split proof at x <= 5 | 6 <= x.
	validCert := spec.ProofCert{
		ID:            "manual-int-split",
		Premises:      premises,
		Goal:          goal,
		PremiseDigest: digest,
		Steps: []spec.ProofStep{
			{Rule: spec.RuleAxiom, Indices: []int{0}, Conclusion: premises[0]},
			{Rule: spec.RuleAxiom, Indices: []int{1}, Conclusion: premises[1]},
			{Rule: spec.RuleAxiom, Indices: []int{2}, Conclusion: premises[2]},
			{Rule: spec.RuleAxiom, Indices: []int{3}, Conclusion: premises[3]},
			{
				Rule:       spec.RuleExhaustiveSplit,
				Var:        "x",
				Lower:      5,
				Note:       "int_split",
				Conclusion: spec.CFalse(),
				Branches: [][]spec.ProofStep{
					// Branch 0 assumes x <= 5 (fact 4) + 5 <= x (fact 0) + x != 5 (fact 2).
					{
						{
							Rule:       spec.RuleExhaustiveSplit,
							Indices:    []int{2},
							Conclusion: spec.CFalse(),
							Branches: [][]spec.ProofStep{
								// x + 1 <= 5 (fact 5) + 5 - x <= 0 (fact 0) => 1 <= 0
								{
									{Rule: spec.RuleNonNegComb, Indices: []int{0, 5}, Weights: []string{"1", "1"}, Conclusion: spec.CLeq(spec.NatConst(1), spec.NatConst(0))},
									{Rule: spec.RuleConstEval, Indices: []int{6}, Conclusion: spec.CFalse()},
								},
								// 5 + 1 <= x (fact 5) + x - 5 <= 0 (fact 4) => 1 <= 0
								{
									{Rule: spec.RuleNonNegComb, Indices: []int{4, 5}, Weights: []string{"1", "1"}, Conclusion: spec.CLeq(spec.NatConst(1), spec.NatConst(0))},
									{Rule: spec.RuleConstEval, Indices: []int{6}, Conclusion: spec.CFalse()},
								},
							},
						},
					},
					// Branch 1 assumes 6 <= x (fact 4) + x <= 6 (fact 1) + x != 6 (fact 3).
					{
						{
							Rule:       spec.RuleExhaustiveSplit,
							Indices:    []int{3},
							Conclusion: spec.CFalse(),
							Branches: [][]spec.ProofStep{
								{
									{Rule: spec.RuleNonNegComb, Indices: []int{4, 5}, Weights: []string{"1", "1"}, Conclusion: spec.CLeq(spec.NatConst(1), spec.NatConst(0))},
									{Rule: spec.RuleConstEval, Indices: []int{6}, Conclusion: spec.CFalse()},
								},
								{
									{Rule: spec.RuleNonNegComb, Indices: []int{1, 5}, Weights: []string{"1", "1"}, Conclusion: spec.CLeq(spec.NatConst(1), spec.NatConst(0))},
									{Rule: spec.RuleConstEval, Indices: []int{6}, Conclusion: spec.CFalse()},
								},
							},
						},
					},
				},
			},
		},
	}
	if vd := p.VerifyProof(validCert, prof); vd != nil {
		t.Fatalf("valid int_split rejected: %v", vd)
	}

	// Tamper 1: shift split point Lower to 7 (branch 0 has x<=7, no longer contradicts x!=5).
	bad1 := validCert
	bad1.Steps = append([]spec.ProofStep(nil), validCert.Steps...)
	bad1.Steps[4].Lower = 7
	if vd := p.VerifyProof(bad1, prof); vd == nil || vd.Code != spec.ErrProof {
		t.Fatalf("tampered int_split Lower: want F4-PROOF, got %v", vd)
	}

	// Tamper 2: only 1 branch instead of 2.
	bad2 := validCert
	bad2.Steps = append([]spec.ProofStep(nil), validCert.Steps...)
	bad2.Steps[4].Branches = validCert.Steps[4].Branches[:1]
	if vd := p.VerifyProof(bad2, prof); vd == nil || vd.Code != spec.ErrProof {
		t.Fatalf("int_split single branch: want F4-PROOF, got %v", vd)
	}

	// Tamper 3: non-empty Indices on int_split.
	bad3 := validCert
	bad3.Steps = append([]spec.ProofStep(nil), validCert.Steps...)
	bad3.Steps[4].Indices = []int{0}
	if vd := p.VerifyProof(bad3, prof); vd == nil || vd.Code != spec.ErrProof {
		t.Fatalf("int_split with Indices: want F4-PROOF, got %v", vd)
	}

	// Boundary: MaxInt64 split point must not overflow or panic.
	maxCert := validCert
	maxCert.Steps = append([]spec.ProofStep(nil), validCert.Steps...)
	maxCert.Steps[4].Lower = math.MaxInt64
	if vd := p.VerifyProof(maxCert, prof); vd == nil || vd.Code != spec.ErrProof {
		t.Fatalf("int_split MaxInt64: want F4-PROOF (no panic), got %v", vd)
	}

	// Tamper 4: verify MaxCoeffBits limit on int_split.
	tinyBits := prof
	tinyBits.MaxCoeffBits = 2
	if vd := p.VerifyProof(validCert, tinyBits); vd == nil || vd.Code != spec.ErrLimit {
		t.Fatalf("int_split tiny MaxCoeffBits: want F4-LIMIT, got %v", vd)
	}
}

func TestLazyDPLLTSplitting(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}

	t.Run("zero_splits_with_many_irrelevant_disjunctions", func(t *testing.T) {
		x := spec.NatVar("x")
		var premises []spec.Constraint
		for i := uint64(0); i < 20; i++ {
			v := spec.NatVar(fmt.Sprintf("b%02d", i))
			premises = append(premises, spec.CNeq(v, spec.NatConst(i+10)))
			premises = append(premises, spec.COr(spec.CLeq(v, spec.NatConst(5)), spec.CGeq(v, spec.NatConst(6))))
		}
		premises = append(premises, spec.CGeq(x, spec.NatConst(50)))
		goal := spec.CGeq(x, spec.NatConst(40))

		cert, ok, diag := p.Prove(premises, goal, prof, span)
		if !ok || diag != nil {
			t.Fatalf("expected proved, got ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			t.Fatalf("VerifyProof failed: %v", vd)
		}
		if hasRule(cert.Steps, spec.RuleExhaustiveSplit) {
			t.Fatalf("lazy DPLL(T) should NOT split on irrelevant ConOr/ConNeq when ConLeq is already UNSAT")
		}
		if !hasRule(cert.Steps, spec.RuleNonNegComb) {
			t.Fatalf("expected RuleNonNegComb Farkas certificate")
		}
	})

	t.Run("splits_only_violated_neq", func(t *testing.T) {
		x, y := spec.NatVar("x"), spec.NatVar("y")
		premises := []spec.Constraint{
			spec.CEq(x.Add(y), spec.NatConst(100000)),
			spec.CGeq(x, spec.NatConst(40000)),
			spec.CGeq(y, spec.NatConst(40000)),
			spec.CNeq(x, spec.NatConst(40000)),
			spec.CNeq(x, spec.NatConst(60000)),
			spec.CNeq(y, spec.NatConst(12345)), // never violated
		}
		goal := spec.CGeq(x, spec.NatConst(40001))
		cert, ok, diag := p.Prove(premises, goal, prof, span)
		if !ok || diag != nil {
			t.Fatalf("expected proved, got ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			t.Fatalf("VerifyProof failed: %v", vd)
		}
		if len(cert.Steps) > 40 {
			t.Fatalf("expected compact lazy DPLL(T) proof, got %d steps", len(cert.Steps))
		}
	})

	t.Run("unprovable_disjunction_large_constants", func(t *testing.T) {
		x := spec.NatVar("x")
		premises := []spec.Constraint{
			spec.CGeq(x, spec.NatConst(100000)),
			spec.CNeq(x, spec.NatConst(100000)),
			spec.CNeq(x, spec.NatConst(100001)),
		}
		goal := spec.CLeq(x, spec.NatConst(100001))
		_, ok, diag := p.Prove(premises, goal, prof, span)
		if ok || diag == nil || diag.Code != spec.ErrBound {
			t.Fatalf("expected F4-BOUND, got ok=%v diag=%v", ok, diag)
		}
		assertWitnessValid(t, premises, goal, diag.Witness)
	})
}

func TestBasisCounterexampleExtraction(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}

	t.Run("large_constants_outside_old_scan", func(t *testing.T) {
		x, y := spec.NatVar("x"), spec.NatVar("y")
		premises := []spec.Constraint{
			spec.CGeq(x, spec.NatConst(123456789)),
			spec.CLeq(x, spec.NatConst(123456795)),
			spec.CEq(x.Add(y), spec.NatConst(250000000)),
		}
		goal := spec.CGeq(x, spec.NatConst(123456790))
		_, ok, diag := p.Prove(premises, goal, prof, span)
		if ok || diag == nil || diag.Code != spec.ErrBound {
			t.Fatalf("expected F4-BOUND, got ok=%v diag=%v", ok, diag)
		}
		assertWitnessValid(t, premises, goal, diag.Witness)
	})

	t.Run("large_range_with_conmod", func(t *testing.T) {
		x := spec.NatVar("x")
		premises := []spec.Constraint{
			spec.CGeq(x, spec.NatConst(1000)),
			spec.CLeq(x, spec.NatConst(2000)),
			spec.CMod(x, 7, 3),
		}
		goal := spec.CGeq(x, spec.NatConst(1500))
		_, ok, diag := p.Prove(premises, goal, prof, span)
		if ok || diag == nil || diag.Code != spec.ErrBound {
			t.Fatalf("expected F4-BOUND, got ok=%v diag=%v", ok, diag)
		}
		assertWitnessValid(t, premises, goal, diag.Witness)
	})
}

func TestDifferentialAgainstBruteForceLIA(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}
	rng := rand.New(rand.NewSource(0x5F3759DF))

	varNames := []string{"a", "b", "c"}
	vars := []spec.NatExpr{spec.NatVar("a"), spec.NatVar("b"), spec.NatVar("c")}

	const maxDom = 4
	randExpr := func(nVars int) spec.NatExpr {
		e := spec.NatInt(int64(rng.Intn(5)))
		for i := 0; i < nVars; i++ {
			co := int64(rng.Intn(5) - 2) // [-2..2]
			if co != 0 {
				e = e.Add(vars[i].Scale(big.NewInt(co)))
			}
		}
		return e
	}
	randAtom := func(nVars int) spec.Constraint {
		l := randExpr(nVars)
		r := randExpr(nVars)
		switch rng.Intn(4) {
		case 0:
			return spec.CLeq(l, r)
		case 1:
			return spec.CLeq(r, l)
		case 2:
			return spec.CEq(l, r)
		default:
			return spec.CNeq(l, r)
		}
	}

	provedCount := 0
	disprovedCount := 0
	for trial := 0; trial < 300; trial++ {
		nVars := 2 + (trial % 2) // 2 or 3 variables
		var premises []spec.Constraint
		for i := 0; i < nVars; i++ {
			premises = append(premises, spec.CLeq(vars[i], spec.NatInt(maxDom)))
		}
		nPrem := 2 + rng.Intn(4)
		for j := 0; j < nPrem; j++ {
			if rng.Intn(5) == 0 {
				premises = append(premises, spec.COr(randAtom(nVars), randAtom(nVars)))
			} else {
				premises = append(premises, randAtom(nVars))
			}
		}
		goal := randAtom(nVars)

		// Exhaustive ground truth over [0..maxDom]^nVars.
		valid := true
		env := make(map[string]*big.Int, nVars)
		var walk func(idx int)
		walk = func(idx int) {
			if !valid {
				return
			}
			if idx == nVars {
				if evalAllConstraints(premises, env) && !evalConstraint(goal, env) {
					valid = false
				}
				return
			}
			for v := int64(0); v <= maxDom; v++ {
				env[varNames[idx]] = big.NewInt(v)
				walk(idx + 1)
			}
		}
		walk(0)

		cert, ok, diag := p.Prove(premises, goal, prof, span)
		if ok {
			provedCount++
			if !valid {
				t.Fatalf("SOUNDNESS BUG trial %d: proved invalid obligation!\npremises=%v\ngoal=%s", trial, premises, goal)
			}
			if diag != nil {
				t.Fatalf("trial %d: unexpected diag on proved goal: %v", trial, diag)
			}
			if vd := p.VerifyProof(cert, prof); vd != nil {
				t.Fatalf("trial %d: VerifyProof failed on prover cert: %v\npremises=%v\ngoal=%s", trial, vd, premises, goal)
			}
		} else {
			disprovedCount++
			if diag == nil {
				t.Fatalf("trial %d: nil diag on unproved goal", trial)
			}
			if diag.Code == spec.ErrLimit {
				continue
			}
			if diag.Code != spec.ErrBound {
				t.Fatalf("trial %d: unexpected diag code %s: %v", trial, diag.Code, diag)
			}
			if valid {
				t.Fatalf("COMPLETENESS GAP trial %d: failed to prove valid obligation!\npremises=%v\ngoal=%s\ndiag=%v", trial, premises, goal, diag)
			}
			if diag.Witness != "" {
				assertWitnessValid(t, premises, goal, diag.Witness)
			}
		}
	}
	if provedCount < 20 || disprovedCount < 20 {
		t.Fatalf("unbalanced differential sample: proved=%d disproved=%d", provedCount, disprovedCount)
	}
	t.Logf("differential 300 trials: proved=%d disproved=%d (all sound & complete, all certs replayed)", provedCount, disprovedCount)
}

func TestSimplexStressAndLimits(t *testing.T) {
	p := NewProver()
	prof := spec.DefaultProfile()
	span := spec.Span{}

	// 20-variable chain both proved and disproved.
	const n = 20
	vs := make([]spec.NatExpr, n)
	for i := 0; i < n; i++ {
		vs[i] = spec.NatVar(fmt.Sprintf("x%02d", i))
	}
	var premises []spec.Constraint
	premises = append(premises, spec.CGeq(vs[0], spec.NatConst(500)))
	for i := 0; i < n-1; i++ {
		premises = append(premises, spec.CLeq(vs[i], vs[i+1].Add(spec.NatConst(2))))
	}
	goalOK := spec.CGeq(vs[n-1], spec.NatConst(500-2*(n-1)))
	cert, ok, diag := p.Prove(premises, goalOK, prof, span)
	if !ok || diag != nil {
		t.Fatalf("20-var chain proved failed: ok=%v diag=%v", ok, diag)
	}
	if vd := p.VerifyProof(cert, prof); vd != nil {
		t.Fatalf("20-var chain VerifyProof failed: %v", vd)
	}

	goalBad := spec.CGeq(vs[n-1], spec.NatConst(500-2*(n-1)+1))
	_, okBad, diagBad := p.Prove(premises, goalBad, prof, span)
	if okBad || diagBad == nil || diagBad.Code != spec.ErrBound {
		t.Fatalf("20-var chain disproved failed: ok=%v diag=%v", okBad, diagBad)
	}
	assertWitnessValid(t, premises, goalBad, diagBad.Witness)

	// VerifyProof rejects tampered Farkas weights and dropped terms.
	for si, st := range cert.Steps {
		if st.Rule == spec.RuleNonNegComb && len(st.Weights) >= 2 {
			cDrop := cert
			cDrop.Steps = append([]spec.ProofStep(nil), cert.Steps...)
			cDrop.Steps[si].Indices = st.Indices[:len(st.Indices)-1]
			cDrop.Steps[si].Weights = st.Weights[:len(st.Weights)-1]
			if vd := p.VerifyProof(cDrop, prof); vd == nil || vd.Code != spec.ErrProof {
				t.Fatalf("dropped Farkas term: want F4-PROOF, got %v", vd)
			}
			cZero := cert
			cZero.Steps = append([]spec.ProofStep(nil), cert.Steps...)
			cZero.Steps[si].Weights = append([]string(nil), st.Weights...)
			cZero.Steps[si].Weights[0] = "0"
			if vd := p.VerifyProof(cZero, prof); vd == nil || vd.Code != spec.ErrProof {
				t.Fatalf("zeroed Farkas weight: want F4-PROOF, got %v", vd)
			}
			break
		}
	}

	// Deterministic step budget enforcement.
	tight := prof
	tight.MaxProofStepsAndSplits = len(premises) + 1
	_, okTight, diagTight := p.Prove(premises, goalOK, tight, span)
	if okTight || diagTight == nil || diagTight.Code != spec.ErrLimit {
		t.Fatalf("expected F4-LIMIT for tight step budget, got ok=%v diag=%v", okTight, diagTight)
	}
}

// =============================================================================
// LIA Benchmarks
// =============================================================================

func makeChainProblem(n int) ([]spec.Constraint, spec.Constraint) {
	vs := make([]spec.NatExpr, n)
	for i := 0; i < n; i++ {
		vs[i] = spec.NatVar(fmt.Sprintf("x%02d", i))
	}
	premises := make([]spec.Constraint, 0, n)
	premises = append(premises, spec.CGeq(vs[0], spec.NatConst(1000)))
	for i := 0; i < n-1; i++ {
		premises = append(premises, spec.CLeq(vs[i], vs[i+1].Add(spec.NatConst(3))))
	}
	return premises, spec.CGeq(vs[n-1], spec.NatConst(uint64(1000-3*(n-1))))
}

func BenchmarkProverSimplexFarkasChain12(b *testing.B) {
	p := NewProver()
	prof := spec.DefaultProfile()
	premises, goal := makeChainProblem(12)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
		if !ok || diag != nil {
			b.Fatalf("unexpected failure: ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			b.Fatalf("VerifyProof failed: %v", vd)
		}
	}
}

func BenchmarkProverSimplexDenseDiamond10(b *testing.B) {
	p := NewProver()
	prof := spec.DefaultProfile()
	const n = 10
	vs := make([]spec.NatExpr, n)
	for i := 0; i < n; i++ {
		vs[i] = spec.NatVar(fmt.Sprintf("d%02d", i))
	}
	var premises []spec.Constraint
	premises = append(premises, spec.CGeq(vs[0], spec.NatConst(200)))
	for i := 0; i < n-1; i++ {
		premises = append(premises, spec.CLeq(vs[i], vs[i+1].Add(spec.NatConst(1))))
		premises = append(premises, spec.CLeq(vs[i], vs[i+1].Add(spec.NatConst(2))))
	}
	goal := spec.CGeq(vs[n-1], spec.NatConst(200-(n-1)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
		if !ok || diag != nil {
			b.Fatalf("unexpected failure: ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			b.Fatalf("VerifyProof failed: %v", vd)
		}
	}
}

func BenchmarkProverLazyDPLLT16(b *testing.B) {
	p := NewProver()
	prof := spec.DefaultProfile()
	var premises []spec.Constraint
	for i := uint64(0); i < 16; i++ {
		v := spec.NatVar(fmt.Sprintf("k%02d", i))
		premises = append(premises, spec.CNeq(v, spec.NatConst(i+5)))
	}
	x := spec.NatVar("x")
	premises = append(premises, spec.CGeq(x, spec.NatConst(20)))
	goal := spec.CGeq(x, spec.NatConst(10))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
		if !ok || diag != nil {
			b.Fatalf("unexpected failure: ok=%v diag=%v", ok, diag)
		}
	}
}

func BenchmarkProverLIAGomory(b *testing.B) {
	p := NewProver()
	prof := spec.DefaultProfile()
	x, y := spec.NatVar("x"), spec.NatVar("y")
	premises := []spec.Constraint{
		spec.CLeq(x.Scale(big.NewInt(5)).Add(y.Scale(big.NewInt(3))), spec.NatConst(12)),
		spec.CLeq(x.Scale(big.NewInt(3)).Add(y.Scale(big.NewInt(5))), spec.NatConst(12)),
		spec.CGeq(x.Add(y), spec.NatConst(3)),
	}
	goal := spec.CFalse()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
		if !ok || diag != nil {
			b.Fatalf("unexpected failure: ok=%v diag=%v", ok, diag)
		}
		if vd := p.VerifyProof(cert, prof); vd != nil {
			b.Fatalf("VerifyProof failed: %v", vd)
		}
	}
}

func BenchmarkProverLargeCounterexample(b *testing.B) {
	p := NewProver()
	prof := spec.DefaultProfile()
	x, y := spec.NatVar("x"), spec.NatVar("y")
	premises := []spec.Constraint{
		spec.CGeq(x, spec.NatConst(123456789)),
		spec.CLeq(x, spec.NatConst(123456795)),
		spec.CEq(x.Add(y), spec.NatConst(250000000)),
	}
	goal := spec.CGeq(x, spec.NatConst(123456790))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
		if ok || diag == nil || diag.Witness == "" {
			b.Fatalf("expected witness, got ok=%v diag=%v", ok, diag)
		}
	}
}

func BenchmarkProverVerifyProofReplay(b *testing.B) {
	p := NewProver()
	prof := spec.DefaultProfile()
	premises, goal := makeChainProblem(12)
	cert, ok, diag := p.Prove(premises, goal, prof, spec.Span{})
	if !ok || diag != nil {
		b.Fatalf("setup Prove failed: ok=%v diag=%v", ok, diag)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if vd := p.VerifyProof(cert, prof); vd != nil {
			b.Fatalf("VerifyProof failed: %v", vd)
		}
	}
}
