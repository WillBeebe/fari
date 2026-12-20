package bounds

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// VerifyProof independently replays every step in cert and verifies its PremiseDigest.
// Returns F4-PROOF on any tampered premise, goal, witness, weight, or missing contradiction,
// or F4-LIMIT if profile limits are exceeded.
func (p *Prover) VerifyProof(cert spec.ProofCert, prof spec.Profile) *spec.Diag {
	return VerifyProof(cert, prof)
}

// VerifyProof is the standalone form of Prover.VerifyProof.
func VerifyProof(cert spec.ProofCert, prof spec.Profile) *spec.Diag {
	maxCoeffBits, maxConstraints, maxSteps := effectiveLimits(prof)
	span := spec.Span{}

	if len(cert.Premises) > maxConstraints {
		return spec.NewDiag(spec.ErrLimit, span,
			"certificate premise count %d exceeds MaxConstraintsPerBody (%d)", len(cert.Premises), maxConstraints)
	}
	if cert.StepCount < 0 {
		return spec.NewDiag(spec.ErrProof, span, "negative certificate step count %d", cert.StepCount)
	}

	const maxConstraintDepth = 256
	premiseNodes := 0
	for i, pr := range cert.Premises {
		if err := validateConstraintShape(pr, 0, maxConstraintDepth, &premiseNodes, maxConstraints); err != nil {
			if errors.Is(err, errConstraintLimit) {
				return spec.NewDiag(spec.ErrLimit, span, "premise %d exceeds limit: %v", i, err)
			}
			return spec.NewDiag(spec.ErrProof, span, "malformed premise %d: %v", i, err)
		}
	}
	goalNodes := 0
	if err := validateConstraintShape(cert.Goal, 0, maxConstraintDepth, &goalNodes, maxConstraints); err != nil {
		if errors.Is(err, errConstraintLimit) {
			return spec.NewDiag(spec.ErrLimit, span, "goal exceeds limit: %v", err)
		}
		return spec.NewDiag(spec.ErrProof, span, "malformed goal: %v", err)
	}

	digest, err := spec.ComputePremiseDigest(cert.Premises, cert.Goal)
	if err != nil {
		return spec.NewDiag(spec.ErrProof, span, "failed to compute premise digest: %v", err)
	}
	if digest != cert.PremiseDigest {
		return spec.NewDiag(spec.ErrProof, span,
			"premise digest mismatch: expected %s, got %s", digest, cert.PremiseDigest)
	}

	if len(cert.Steps) == 0 {
		return spec.NewDiag(spec.ErrProof, span, "proof certificate has no steps")
	}

	stepsUsed := 0
	var facts []spec.Constraint
	if diag := replaySteps(cert.Premises, cert.Goal, facts, cert.Steps, maxCoeffBits, maxConstraints, maxSteps, &stepsUsed, 0); diag != nil {
		return diag
	}
	return nil
}

func replaySteps(
	premises []spec.Constraint,
	goal spec.Constraint,
	inFacts []spec.Constraint,
	steps []spec.ProofStep,
	maxCoeffBits, maxConstraints, maxSteps int,
	stepsUsed *int,
	depth int,
) *spec.Diag {
	span := spec.Span{}
	const maxReplayDepth = 256
	if depth > maxReplayDepth {
		return spec.NewDiag(spec.ErrLimit, span, "proof replay branch nesting exceeded %d", maxReplayDepth)
	}
	facts := make([]spec.Constraint, len(inFacts))
	copy(facts, inFacts)

	for si, step := range steps {
		*stepsUsed++
		if *stepsUsed > maxSteps {
			return spec.NewDiag(spec.ErrLimit, span, "proof replay exceeded MaxProofStepsAndSplits (%d)", maxSteps)
		}
		conclNodes := 0
		if err := validateConstraintShape(step.Conclusion, 0, maxReplayDepth, &conclNodes, maxConstraints+1); err != nil {
			if errors.Is(err, errConstraintLimit) {
				return spec.NewDiag(spec.ErrLimit, span, "step %d conclusion exceeds limit: %v", si, err)
			}
			return spec.NewDiag(spec.ErrProof, span, "step %d malformed conclusion: %v", si, err)
		}
		if !checkConstraintCoeffBits(step.Conclusion, maxCoeffBits) {
			return spec.NewDiag(spec.ErrLimit, span, "step %d conclusion exceeds MaxCoeffBits (%d)", si, maxCoeffBits)
		}

		switch step.Rule {
		case spec.RuleAxiom:
			if step.Note == "nat_nonneg" {
				// Must be 0 <= v for a single non-empty variable v.
				if step.Conclusion.Tag != spec.ConLeq {
					return spec.NewDiag(spec.ErrProof, span, "step %d: nat_nonneg must be ConLeq", si)
				}
				c0, ok := step.Conclusion.Left.IsConst()
				rc := step.Conclusion.Right.Const
				if !ok || c0.Sign() != 0 || len(step.Conclusion.Right.Terms) != 1 ||
					rc == nil || rc.Sign() != 0 ||
					step.Conclusion.Right.Terms[0].Var == "" ||
					step.Conclusion.Right.Terms[0].Coeff == nil ||
					step.Conclusion.Right.Terms[0].Coeff.Cmp(bigOne) != 0 {
					return spec.NewDiag(spec.ErrProof, span, "step %d: invalid nat_nonneg axiom %s", si, step.Conclusion)
				}
			} else {
				if len(step.Indices) != 1 {
					return spec.NewDiag(spec.ErrProof, span, "step %d: axiom requires 1 premise index", si)
				}
				idx := step.Indices[0]
				if idx < 0 || idx >= len(premises) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: axiom index %d out of range", si, idx)
				}
				if !constraintsEqual(premises[idx], step.Conclusion) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: axiom conclusion does not match premise %d", si, idx)
				}
			}

		case spec.RuleNegGoal:
			nb := negExpansionBudget(maxConstraints, maxSteps)
			expected, nerr := negateConstraintBounded(goal, &nb)
			if nerr != nil {
				if errors.Is(nerr, errConstraintLimit) {
					return spec.NewDiag(spec.ErrLimit, span, "step %d: neg_goal exceeds limit: %v", si, nerr)
				}
				return spec.NewDiag(spec.ErrProof, span, "step %d: invalid neg_goal: %v", si, nerr)
			}
			if !constraintsEqual(expected, step.Conclusion) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: neg_goal mismatch", si)
			}

		case spec.RuleConstEval:
			if len(step.Indices) != 1 {
				return spec.NewDiag(spec.ErrProof, span, "step %d: const_eval requires 1 fact index", si)
			}
			idx := step.Indices[0]
			if idx < 0 || idx >= len(facts) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: const_eval index %d out of range", si, idx)
			}
			if step.Conclusion.Tag != spec.ConFalse || !isConstFalse(facts[idx]) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: const_eval fact %s is not constant false", si, facts[idx])
			}

		case spec.RuleInterval:
			if len(step.Indices) != 1 {
				return spec.NewDiag(spec.ErrProof, span, "step %d: interval step requires 1 index", si)
			}
			idx := step.Indices[0]
			if idx < 0 || idx >= len(facts) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: interval index %d out of range", si, idx)
			}
			src := facts[idx]
			switch step.Note {
			case "and_elim":
				if src.Tag != spec.ConAnd || step.Lower < 0 || int(step.Lower) >= len(src.Children) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: invalid and_elim", si)
				}
				if !constraintsEqual(src.Children[step.Lower], step.Conclusion) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: and_elim conclusion mismatch", si)
				}
			case "eq_leq_fwd":
				if src.Tag != spec.ConEq || !constraintsEqual(spec.CLeq(src.Left, src.Right), step.Conclusion) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: eq_leq_fwd mismatch", si)
				}
			case "eq_leq_rev":
				if src.Tag != spec.ConEq || !constraintsEqual(spec.CLeq(src.Right, src.Left), step.Conclusion) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: eq_leq_rev mismatch", si)
				}
			default:
				return spec.NewDiag(spec.ErrProof, span, "step %d: unknown interval note %q", si, step.Note)
			}

		case spec.RuleNonNegComb:
			if len(step.Indices) == 0 || len(step.Indices) != len(step.Weights) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: nonneg_comb indices/weights mismatch", si)
			}
			if step.Conclusion.Tag != spec.ConLeq {
				return spec.NewDiag(spec.ErrProof, span, "step %d: nonneg_comb conclusion must be ConLeq", si)
			}
			sumDiff := spec.NatConst(0)
			for k, idx := range step.Indices {
				if idx < 0 || idx >= len(facts) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: nonneg_comb index %d out of range", si, idx)
				}
				w, ok := new(big.Int).SetString(step.Weights[k], 10)
				if !ok || w.Sign() < 0 {
					return spec.NewDiag(spec.ErrProof, span, "step %d: nonneg_comb weight %q must be non-negative integer", si, step.Weights[k])
				}
				if w.BitLen() > maxCoeffBits {
					return spec.NewDiag(spec.ErrLimit, span, "step %d: weight exceeds MaxCoeffBits", si)
				}
				f := facts[idx]
				if f.Tag != spec.ConLeq && f.Tag != spec.ConEq {
					return spec.NewDiag(spec.ErrProof, span, "step %d: nonneg_comb input %d is not Leq/Eq", si, idx)
				}
				diff := f.Left.Sub(f.Right)
				sumDiff = sumDiff.Add(diff.Scale(w))
				if !sumDiff.CheckCoeffBits(maxCoeffBits) {
					return spec.NewDiag(spec.ErrLimit, span, "step %d: nonneg_comb intermediate exceeds MaxCoeffBits", si)
				}
			}
			conclDiff := step.Conclusion.Left.Sub(step.Conclusion.Right)
			if !sumDiff.Equal(conclDiff) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: nonneg_comb conclusion %s != expected %s <= 0", si, step.Conclusion, sumDiff)
			}

		case spec.RuleDivFloor:
			if len(step.Indices) != 1 || step.Divisor <= 0 {
				return spec.NewDiag(spec.ErrProof, span, "step %d: div_floor requires 1 index and positive divisor", si)
			}
			idx := step.Indices[0]
			if idx < 0 || idx >= len(facts) || facts[idx].Tag != spec.ConLeq {
				return spec.NewDiag(spec.ErrProof, span, "step %d: div_floor input must be ConLeq", si)
			}
			if step.Conclusion.Tag != spec.ConLeq {
				return spec.NewDiag(spec.ErrProof, span, "step %d: div_floor conclusion must be ConLeq", si)
			}
			d := big.NewInt(step.Divisor)
			diff := facts[idx].Left.Sub(facts[idx].Right)
			terms := make([]spec.NatTerm, len(diff.Terms))
			for ti, t := range diff.Terms {
				q, r := new(big.Int).QuoRem(t.Coeff, d, new(big.Int))
				if r.Sign() != 0 {
					return spec.NewDiag(spec.ErrProof, span, "step %d: div_floor coeff %s not divisible by %d", si, t.Coeff, step.Divisor)
				}
				terms[ti] = spec.NatTerm{Var: t.Var, Coeff: q}
			}
			negC := new(big.Int)
			if diff.Const != nil {
				negC.Neg(diff.Const)
			}
			rhs := floorDivBig(negC, d)
			expected := spec.CLeq(spec.NormalizeNat(bigZero, terms), spec.NatBig(rhs))
			if !expected.Left.Sub(expected.Right).Equal(step.Conclusion.Left.Sub(step.Conclusion.Right)) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: div_floor conclusion mismatch", si)
			}

		case spec.RuleEqSubst:
			if len(step.Indices) != 2 || step.Var == "" {
				return spec.NewDiag(spec.ErrProof, span, "step %d: eq_subst requires [eqIdx, targetIdx] and var", si)
			}
			eqIdx, tgtIdx := step.Indices[0], step.Indices[1]
			if eqIdx < 0 || eqIdx >= len(facts) || tgtIdx < 0 || tgtIdx >= len(facts) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: eq_subst index out of range", si)
			}
			eqF := facts[eqIdx]
			if eqF.Tag != spec.ConEq {
				return spec.NewDiag(spec.ErrProof, span, "step %d: eq_subst first index must be ConEq", si)
			}
			diff := eqF.Left.Sub(eqF.Right)
			co := diff.CoeffOf(step.Var)
			var rep spec.NatExpr
			if co.Cmp(bigOne) == 0 {
				rep = diff.Sub(spec.NatVar(step.Var)).Scale(big.NewInt(-1))
			} else if co.Cmp(big.NewInt(-1)) == 0 {
				rep = diff.Add(spec.NatVar(step.Var))
			} else {
				return spec.NewDiag(spec.ErrProof, span, "step %d: eq_subst var %q does not have unit pivot", si, step.Var)
			}
			expected := substConstraint(facts[tgtIdx], map[string]spec.NatExpr{step.Var: rep})
			if !constraintsEqual(expected, step.Conclusion) {
				return spec.NewDiag(spec.ErrProof, span, "step %d: eq_subst conclusion mismatch", si)
			}

		case spec.RuleResidue:
			if step.Conclusion.Tag != spec.ConFalse {
				return spec.NewDiag(spec.ErrProof, span, "step %d: residue must conclude ConFalse", si)
			}
			switch len(step.Indices) {
			case 1:
				idx := step.Indices[0]
				if idx < 0 || idx >= len(facts) || !checkModSingleContradiction(facts[idx]) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: invalid single-mod residue contradiction", si)
				}
			case 2:
				i1, i2 := step.Indices[0], step.Indices[1]
				if i1 < 0 || i1 >= len(facts) || i2 < 0 || i2 >= len(facts) || !checkModPairContradiction(facts[i1], facts[i2]) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: invalid pair-mod residue contradiction", si)
				}
			default:
				return spec.NewDiag(spec.ErrProof, span, "step %d: residue requires 1 or 2 indices", si)
			}

		case spec.RuleExhaustiveSplit:
			if step.Conclusion.Tag != spec.ConFalse {
				return spec.NewDiag(spec.ErrProof, span, "step %d: exhaustive_split must conclude ConFalse", si)
			}
			if step.Var == "" {
				// Disjunctive split on ConOr / ConNeq / ConNot.
				if len(step.Indices) != 1 {
					return spec.NewDiag(spec.ErrProof, span, "step %d: disjunctive split requires 1 index", si)
				}
				idx := step.Indices[0]
				if idx < 0 || idx >= len(facts) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: disjunctive split index out of range", si)
				}
				var disjuncts []spec.Constraint
				switch facts[idx].Tag {
				case spec.ConOr:
					disjuncts = facts[idx].Children
				case spec.ConNeq:
					disjuncts = []spec.Constraint{
						spec.CLt(facts[idx].Left, facts[idx].Right),
						spec.CLt(facts[idx].Right, facts[idx].Left),
					}
				case spec.ConNot:
					if len(facts[idx].Children) == 1 {
						nb := negExpansionBudget(maxConstraints, maxSteps)
						neg, nerr := negateConstraintBounded(facts[idx].Children[0], &nb)
						if nerr != nil {
							if errors.Is(nerr, errConstraintLimit) {
								return spec.NewDiag(spec.ErrLimit, span, "step %d: not split exceeds limit: %v", si, nerr)
							}
							return spec.NewDiag(spec.ErrProof, span, "step %d: invalid not split: %v", si, nerr)
						}
						disjuncts = []spec.Constraint{neg}
					}
				}
				if len(disjuncts) == 0 || len(step.Branches) != len(disjuncts) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: disjunctive split branch count mismatch", si)
				}
				for bi, d := range disjuncts {
					subFacts := make([]spec.Constraint, len(facts)+1)
					copy(subFacts, facts)
					subFacts[len(facts)] = d
					if diag := replaySteps(premises, goal, subFacts, step.Branches[bi], maxCoeffBits, maxConstraints, maxSteps, stepsUsed, depth+1); diag != nil {
						return diag
					}
				}
			} else if step.Note == "int_split" {
				// Integer dichotomy split: Var <= Lower  OR  Lower+1 <= Var (sound over Z and Nat).
				if len(step.Indices) != 0 || len(step.Branches) != 2 {
					return spec.NewDiag(spec.ErrProof, span, "step %d: int_split requires 0 indices and 2 branches", si)
				}
				splitK := big.NewInt(step.Lower)
				if splitK.BitLen() > maxCoeffBits {
					return spec.NewDiag(spec.ErrLimit, span, "step %d: int_split bound exceeds MaxCoeffBits (%d)", si, maxCoeffBits)
				}
				splitKPlus1 := new(big.Int).Add(splitK, bigOne)
				if splitKPlus1.BitLen() > maxCoeffBits {
					return spec.NewDiag(spec.ErrLimit, span, "step %d: int_split upper bound exceeds MaxCoeffBits (%d)", si, maxCoeffBits)
				}
				assumptions := [2]spec.Constraint{
					spec.CLeq(spec.NatVar(step.Var), spec.NatBig(splitK)),
					spec.CLeq(spec.NatBig(splitKPlus1), spec.NatVar(step.Var)),
				}
				for bi, assumption := range assumptions {
					subFacts := make([]spec.Constraint, len(facts)+1)
					copy(subFacts, facts)
					subFacts[len(facts)] = assumption
					if diag := replaySteps(premises, goal, subFacts, step.Branches[bi], maxCoeffBits, maxConstraints, maxSteps, stepsUsed, depth+1); diag != nil {
						return diag
					}
				}
			} else {
				// Integer range split on Var in [Lower, Upper].
				if len(step.Indices) != 2 || step.Upper < step.Lower {
					return spec.NewDiag(spec.ErrProof, span, "step %d: range split requires [loIdx, hiIdx] and Lower <= Upper", si)
				}
				loIdx, hiIdx := step.Indices[0], step.Indices[1]
				if loIdx < 0 || loIdx >= len(facts) || hiIdx < 0 || hiIdx >= len(facts) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: range split bound index out of range", si)
				}
				// Verify facts[loIdx] proves Lower <= Var (i.e. Lower - Var <= 0).
				wantLo := spec.NatInt(step.Lower).Sub(spec.NatVar(step.Var))
				if facts[loIdx].Tag != spec.ConLeq || !facts[loIdx].Left.Sub(facts[loIdx].Right).Equal(wantLo) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: range split lower bound mismatch", si)
				}
				// Verify facts[hiIdx] proves Var <= Upper (i.e. Var - Upper <= 0).
				wantHi := spec.NatVar(step.Var).Sub(spec.NatInt(step.Upper))
				if facts[hiIdx].Tag != spec.ConLeq || !facts[hiIdx].Left.Sub(facts[hiIdx].Right).Equal(wantHi) {
					return spec.NewDiag(spec.ErrProof, span, "step %d: range split upper bound mismatch", si)
				}
				width := new(big.Int).Sub(big.NewInt(step.Upper), big.NewInt(step.Lower))
				width.Add(width, bigOne)
				if width.Cmp(big.NewInt(int64(len(step.Branches)))) != 0 {
					return spec.NewDiag(spec.ErrProof, span, "step %d: range split expects %s branches, got %d", si, width.String(), len(step.Branches))
				}
				if width.Cmp(big.NewInt(int64(maxSteps))) > 0 {
					return spec.NewDiag(spec.ErrLimit, span, "step %d: range split width %s exceeds MaxProofStepsAndSplits (%d)", si, width.String(), maxSteps)
				}
				for off := 0; off < len(step.Branches); off++ {
					kv := new(big.Int).Add(big.NewInt(step.Lower), big.NewInt(int64(off)))
					subFacts := make([]spec.Constraint, len(facts)+1)
					copy(subFacts, facts)
					subFacts[len(facts)] = spec.CEq(spec.NatVar(step.Var), spec.NatBig(kv))
					if diag := replaySteps(premises, goal, subFacts, step.Branches[off], maxCoeffBits, maxConstraints, maxSteps, stepsUsed, depth+1); diag != nil {
						return diag
					}
				}
			}

		default:
			return spec.NewDiag(spec.ErrProof, span, "step %d: unsupported proof rule %q", si, step.Rule)
		}

		facts = append(facts, step.Conclusion)
	}

	if len(facts) == 0 || facts[len(facts)-1].Tag != spec.ConFalse {
		return spec.NewDiag(spec.ErrProof, span, "proof does not terminate in contradiction (ConFalse)")
	}
	return nil
}

func constraintsEqual(a, b spec.Constraint) bool {
	if a.Tag != b.Tag || a.Mod != b.Mod || a.Rem != b.Rem || len(a.Children) != len(b.Children) {
		return false
	}
	if !a.Left.Equal(b.Left) || !a.Right.Equal(b.Right) {
		return false
	}
	for i := range a.Children {
		if !constraintsEqual(a.Children[i], b.Children[i]) {
			return false
		}
	}
	return true
}

// FormatWitness formats a variable map into a deterministic witness string.
func FormatWitness(vals map[string]*big.Int) string {
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	// Simple insertion sort for small maps.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	out := ""
	for i, k := range keys {
		if i > 0 {
			out += ", "
		}
		out += fmt.Sprintf("%s=%s", k, vals[k].String())
	}
	return out
}
