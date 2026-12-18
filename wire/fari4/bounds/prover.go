package bounds

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

var proofCertSeq atomic.Uint64

// effectiveLimits extracts positive profile limits with normative defaults.
func effectiveLimits(prof spec.Profile) (maxCoeffBits, maxConstraints, maxSteps int) {
	maxCoeffBits = prof.MaxCoeffBits
	if maxCoeffBits <= 0 {
		maxCoeffBits = spec.DefaultMaxCoeffBits
	}
	maxConstraints = prof.MaxConstraintsPerBody
	if maxConstraints <= 0 {
		maxConstraints = spec.DefaultMaxConstraintsPerBody
	}
	maxSteps = prof.MaxProofStepsAndSplits
	if maxSteps <= 0 {
		maxSteps = spec.DefaultMaxProofStepsAndSplits
	}
	return maxCoeffBits, maxConstraints, maxSteps
}

// Prove attempts to prove goal from premises under prof using exact big.Int affine arithmetic.
func (p *Prover) Prove(premises []spec.Constraint, goal spec.Constraint, prof spec.Profile, span spec.Span) (spec.ProofCert, bool, *spec.Diag) {
	maxCoeffBits, maxConstraints, maxSteps := effectiveLimits(prof)

	if len(premises) > maxConstraints {
		return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span,
			"premise count %d exceeds MaxConstraintsPerBody (%d)", len(premises), maxConstraints)
	}
	const maxConstraintDepth = 256
	premiseNodes := 0
	for _, pr := range premises {
		if err := validateConstraintShape(pr, 0, maxConstraintDepth, &premiseNodes, maxConstraints); err != nil {
			code := spec.ErrBound
			if errors.Is(err, errConstraintLimit) {
				code = spec.ErrLimit
			}
			return spec.ProofCert{}, false, spec.NewDiag(code, span, "invalid premise: %v", err)
		}
		if !checkConstraintCoeffBits(pr, maxCoeffBits) {
			return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span,
				"premise coefficient exceeds MaxCoeffBits (%d)", maxCoeffBits).
				WithConstraint(pr.String())
		}
	}
	goalNodes := 0
	if err := validateConstraintShape(goal, 0, maxConstraintDepth, &goalNodes, maxConstraints); err != nil {
		code := spec.ErrBound
		if errors.Is(err, errConstraintLimit) {
			code = spec.ErrLimit
		}
		return spec.ProofCert{}, false, spec.NewDiag(code, span, "invalid goal: %v", err)
	}
	if !checkConstraintCoeffBits(goal, maxCoeffBits) {
		return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span,
			"goal coefficient exceeds MaxCoeffBits (%d)", maxCoeffBits).
			WithConstraint(goal.String())
	}

	digest, err := spec.ComputePremiseDigest(premises, goal)
	if err != nil {
		return spec.ProofCert{}, false, spec.NewDiag(spec.ErrProof, span, "compute premise digest: %v", err)
	}

	st := &proverState{
		maxCoeffBits:   maxCoeffBits,
		maxConstraints: maxConstraints,
		maxSteps:       maxSteps,
		span:           span,
	}

	var initSteps []spec.ProofStep
	var facts []spec.Constraint

	addStep := func(step spec.ProofStep) error {
		st.stepsUsed++
		if st.stepsUsed > st.maxSteps {
			return errStepLimit
		}
		initSteps = append(initSteps, step)
		facts = append(facts, step.Conclusion)
		return nil
	}

	// Add premises as axioms.
	for i, pr := range premises {
		if err := addStep(spec.ProofStep{
			Rule:       spec.RuleAxiom,
			Indices:    []int{i},
			Conclusion: pr,
		}); err != nil {
			return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span, "proof step limit (%d) exceeded", maxSteps)
		}
	}

	// Add negated goal (bounded so large ConMod cannot OOM or hang).
	negBudget := negExpansionBudget(maxConstraints, maxSteps)
	negGoal, negErr := negateConstraintBounded(goal, &negBudget)
	if negErr != nil {
		if errors.Is(negErr, errConstraintLimit) {
			return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span,
				"goal negation exceeds compiler limit: %v", negErr).
				WithConstraint(goal.String())
		}
		return spec.ProofCert{}, false, spec.NewDiag(spec.ErrBound, span,
			"invalid goal constraint: %v", negErr).
			WithConstraint(goal.String())
	}
	if err := addStep(spec.ProofStep{
		Rule:       spec.RuleNegGoal,
		Conclusion: negGoal,
	}); err != nil {
		return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span, "proof step limit (%d) exceeded", maxSteps)
	}

	// Add Nat >= 0 axioms for all variables appearing in premises or goal.
	vars := collectVars(premises, goal)
	for _, v := range vars {
		if err := addStep(spec.ProofStep{
			Rule:       spec.RuleAxiom,
			Note:       "nat_nonneg",
			Conclusion: spec.CLeq(spec.NatConst(0), spec.NatVar(v)),
		}); err != nil {
			return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span, "proof step limit (%d) exceeded", maxSteps)
		}
	}

	branchSteps, proved, limitHit := st.solveBranch(facts, nil, nil, 0)
	if limitHit {
		return spec.ProofCert{}, false, spec.NewDiag(spec.ErrLimit, span,
			"proof search exceeded limit (MaxProofStepsAndSplits=%d, MaxCoeffBits=%d)", maxSteps, maxCoeffBits).
			WithConstraint(goal.String())
	}
	if proved {
		allSteps := append(initSteps, branchSteps...)
		cert := spec.ProofCert{
			ID:            fmt.Sprintf("proof-%d", proofCertSeq.Add(1)),
			Premises:      append([]spec.Constraint(nil), premises...),
			Goal:          goal,
			PremiseDigest: digest,
			Steps:         allSteps,
			StepCount:     st.stepsUsed,
		}
		return cert, true, nil
	}

	// Unprovable or false: try to find a concrete counterexample witness.
	diag := spec.NewDiag(spec.ErrBound, span, "cannot prove constraint: %s", goal.String()).
		WithConstraint(goal.String())
	if witness, ok := findCounterexample(premises, negGoal, vars); ok {
		diag.WithWitness(witness)
	}
	return spec.ProofCert{}, false, diag
}

var (
	errStepLimit       = errors.New("proof step limit exceeded")
	errConstraintLimit = errors.New("constraint expansion limit exceeded")
	errInvalidMod      = errors.New("modulus must be positive")
	errMalformedCon    = errors.New("malformed constraint")
)

func negExpansionBudget(maxConstraints, maxSteps int) int {
	b := maxConstraints
	if maxSteps < b {
		b = maxSteps
	}
	return b
}

func validateNatExprShape(e spec.NatExpr) error {
	for _, t := range e.Terms {
		if t.Coeff == nil {
			return fmt.Errorf("%w: nil coefficient for variable %q", errMalformedCon, t.Var)
		}
	}
	return nil
}

func validateConstraintShape(c spec.Constraint, depth, maxDepth int, nodes *int, maxNodes int) error {
	if depth > maxDepth {
		return fmt.Errorf("%w: constraint nesting exceeds %d", errConstraintLimit, maxDepth)
	}
	*nodes++
	if *nodes > maxNodes {
		return fmt.Errorf("%w: constraint count exceeds %d", errConstraintLimit, maxNodes)
	}
	if err := validateNatExprShape(c.Left); err != nil {
		return err
	}
	if err := validateNatExprShape(c.Right); err != nil {
		return err
	}
	switch c.Tag {
	case spec.ConMod:
		if c.Mod <= 0 {
			return fmt.Errorf("%w: got %d", errInvalidMod, c.Mod)
		}
	case spec.ConNot:
		if len(c.Children) != 1 {
			return fmt.Errorf("%w: not requires 1 child, got %d", errMalformedCon, len(c.Children))
		}
	}
	for _, ch := range c.Children {
		if err := validateConstraintShape(ch, depth+1, maxDepth, nodes, maxNodes); err != nil {
			return err
		}
	}
	return nil
}

type proverState struct {
	maxCoeffBits   int
	maxConstraints int
	maxSteps       int
	stepsUsed      int
	span           spec.Span
}

func (st *proverState) countStep() bool {
	st.stepsUsed++
	return st.stepsUsed <= st.maxSteps
}

// solveBranch tries to derive ConFalse from facts.
// Returns (steps, proved, limitHit).
func (st *proverState) solveBranch(inFacts []spec.Constraint, splitIdx map[int]bool, splitVars map[string]bool, depth int) ([]spec.ProofStep, bool, bool) {
	if depth > 64 {
		return nil, false, true
	}
	facts := make([]spec.Constraint, len(inFacts))
	copy(facts, inFacts)
	var steps []spec.ProofStep

	emit := func(step spec.ProofStep) (int, bool) {
		if !st.countStep() {
			return -1, false
		}
		steps = append(steps, step)
		facts = append(facts, step.Conclusion)
		return len(facts) - 1, true
	}

	// 1. Expand ConAnd and check immediate constant contradictions.
	for i := 0; i < len(facts); i++ {
		c := facts[i]
		if c.Tag == spec.ConFalse {
			if len(steps) == 0 || steps[len(steps)-1].Conclusion.Tag != spec.ConFalse {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleConstEval,
					Indices:    []int{i},
					Conclusion: spec.CFalse(),
				}); !ok {
					return nil, false, true
				}
			}
			return steps, true, false
		}
		if c.Tag == spec.ConAnd {
			for ci, ch := range c.Children {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleInterval,
					Indices:    []int{i},
					Lower:      int64(ci),
					Note:       "and_elim",
					Conclusion: ch,
				}); !ok {
					return nil, false, true
				}
			}
			continue
		}
		if isConstFalse(c) {
			if _, ok := emit(spec.ProofStep{
				Rule:       spec.RuleConstEval,
				Indices:    []int{i},
				Conclusion: spec.CFalse(),
			}); !ok {
				return nil, false, true
			}
			return steps, true, false
		}
	}

	// 2. Split any ConOr or ConNeq via RuleExhaustiveSplit.
	for i, c := range facts {
		if splitIdx[i] {
			continue
		}
		var disjuncts []spec.Constraint
		switch c.Tag {
		case spec.ConOr:
			disjuncts = c.Children
		case spec.ConNeq:
			disjuncts = []spec.Constraint{
				spec.CLt(c.Left, c.Right),
				spec.CLt(c.Right, c.Left),
			}
		case spec.ConNot:
			if len(c.Children) == 1 {
				nb := negExpansionBudget(st.maxConstraints, st.maxSteps)
				neg, nerr := negateConstraintBounded(c.Children[0], &nb)
				if nerr != nil {
					if errors.Is(nerr, errConstraintLimit) {
						return nil, false, true
					}
					return nil, false, false
				}
				disjuncts = []spec.Constraint{neg}
			}
		}
		if len(disjuncts) > 0 {
			if !st.countStep() {
				return nil, false, true
			}
			nextSplitIdx := make(map[int]bool, len(splitIdx)+1)
			for k, v := range splitIdx {
				nextSplitIdx[k] = v
			}
			nextSplitIdx[i] = true
			branches := make([][]spec.ProofStep, len(disjuncts))
			for bi, d := range disjuncts {
				subFacts := make([]spec.Constraint, len(facts)+1)
				copy(subFacts, facts)
				subFacts[len(facts)] = d
				bSteps, ok, lim := st.solveBranch(subFacts, nextSplitIdx, splitVars, depth+1)
				if lim {
					return nil, false, true
				}
				if !ok {
					return nil, false, false
				}
				branches[bi] = bSteps
			}
			steps = append(steps, spec.ProofStep{
				Rule:       spec.RuleExhaustiveSplit,
				Indices:    []int{i},
				Conclusion: spec.CFalse(),
				Branches:   branches,
			})
			return steps, true, false
		}
	}

	// 3. Unit-pivot equality substitution.
	substituted := make(map[string]bool)
	for i := 0; i < len(facts); i++ {
		c := facts[i]
		if c.Tag != spec.ConEq {
			continue
		}
		diff := c.Left.Sub(c.Right)
		if len(diff.Terms) == 0 {
			if diff.Const != nil && diff.Const.Sign() != 0 {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleConstEval,
					Indices:    []int{i},
					Conclusion: spec.CFalse(),
				}); !ok {
					return nil, false, true
				}
				return steps, true, false
			}
			continue
		}
		pivotVar, repExpr, ok := findUnitPivot(diff)
		if !ok || substituted[pivotVar] {
			continue
		}
		substituted[pivotVar] = true
		env := map[string]spec.NatExpr{pivotVar: repExpr}
		limit := len(facts)
		for j := 0; j < limit; j++ {
			if j == i {
				continue
			}
			if !constraintUsesVar(facts[j], pivotVar) {
				continue
			}
			nc := substConstraint(facts[j], env)
			if !checkConstraintCoeffBits(nc, st.maxCoeffBits) {
				return nil, false, true
			}
			idx, ok := emit(spec.ProofStep{
				Rule:       spec.RuleEqSubst,
				Indices:    []int{i, j},
				Var:        pivotVar,
				Conclusion: nc,
			})
			if !ok {
				return nil, false, true
			}
			if isConstFalse(nc) {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleConstEval,
					Indices:    []int{idx},
					Conclusion: spec.CFalse(),
				}); !ok {
					return nil, false, true
				}
				return steps, true, false
			}
		}
	}

	// 4. Convert remaining ConEq into two ConLeq facts via RuleInterval.
	eqLimit := len(facts)
	for i := 0; i < eqLimit; i++ {
		if facts[i].Tag == spec.ConEq {
			c := facts[i]
			if _, ok := emit(spec.ProofStep{
				Rule:       spec.RuleInterval,
				Indices:    []int{i},
				Note:       "eq_leq_fwd",
				Conclusion: spec.CLeq(c.Left, c.Right),
			}); !ok {
				return nil, false, true
			}
			if _, ok := emit(spec.ProofStep{
				Rule:       spec.RuleInterval,
				Indices:    []int{i},
				Note:       "eq_leq_rev",
				Conclusion: spec.CLeq(c.Right, c.Left),
			}); !ok {
				return nil, false, true
			}
		}
	}

	// 5. Modular residue contradiction checks.
	var modIndices []int
	for i, c := range facts {
		if c.Tag != spec.ConMod || c.Mod <= 0 {
			continue
		}
		if checkModSingleContradiction(c) {
			if _, ok := emit(spec.ProofStep{
				Rule:       spec.RuleResidue,
				Indices:    []int{i},
				Conclusion: spec.CFalse(),
			}); !ok {
				return nil, false, true
			}
			return steps, true, false
		}
		for _, prev := range modIndices {
			if checkModPairContradiction(facts[prev], c) {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleResidue,
					Indices:    []int{prev, i},
					Conclusion: spec.CFalse(),
				}); !ok {
					return nil, false, true
				}
				return steps, true, false
			}
		}
		modIndices = append(modIndices, i)
	}

	// 6. Divisibility/floor normalization on all ConLeq facts.
	leqStart := len(facts)
	for i := 0; i < leqStart; i++ {
		if facts[i].Tag != spec.ConLeq {
			continue
		}
		divC, g, changed := tryDivFloor(facts[i])
		if changed {
			idx, ok := emit(spec.ProofStep{
				Rule:       spec.RuleDivFloor,
				Indices:    []int{i},
				Divisor:    g,
				Conclusion: divC,
			})
			if !ok {
				return nil, false, true
			}
			if isConstFalse(divC) {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleConstEval,
					Indices:    []int{idx},
					Conclusion: spec.CFalse(),
				}); !ok {
					return nil, false, true
				}
				return steps, true, false
			}
		}
	}

	// 7. Exact Fourier-Motzkin elimination over active ConLeq constraints.
	type leqRef struct {
		idx  int
		diff spec.NatExpr // diff <= 0
	}
	var active []leqRef
	seen := make(map[string]bool)
	addActive := func(idx int, c spec.Constraint) {
		diff := c.Left.Sub(c.Right)
		key := diff.String()
		if !seen[key] {
			seen[key] = true
			active = append(active, leqRef{idx: idx, diff: diff})
		}
	}
	for i, c := range facts {
		if c.Tag == spec.ConLeq {
			addActive(i, c)
		}
	}

	// Collect variables appearing in active inequalities.
	varSet := make(map[string]bool)
	for _, r := range active {
		for _, t := range r.diff.Terms {
			varSet[t.Var] = true
		}
	}
	varList := make([]string, 0, len(varSet))
	for v := range varSet {
		varList = append(varList, v)
	}
	sort.Strings(varList)

	// Eliminate variables one by one.
	current := active
	for _, v := range varList {
		var pos, neg, zero []leqRef
		for _, r := range current {
			co := r.diff.CoeffOf(v)
			switch co.Sign() {
			case 1:
				pos = append(pos, r)
			case -1:
				neg = append(neg, r)
			default:
				zero = append(zero, r)
			}
		}
		next := make([]leqRef, 0, len(zero)+len(pos)*len(neg))
		next = append(next, zero...)
		for _, pr := range pos {
			a := pr.diff.CoeffOf(v) // > 0
			for _, nr := range neg {
				b := new(big.Int).Neg(nr.diff.CoeffOf(v)) // > 0
				g := new(big.Int).GCD(nil, nil, a, b)
				wp := new(big.Int).Quo(b, g)
				wn := new(big.Int).Quo(a, g)
				if wp.BitLen() > st.maxCoeffBits || wn.BitLen() > st.maxCoeffBits {
					return nil, false, true
				}
				comb := pr.diff.Scale(wp).Add(nr.diff.Scale(wn))
				if !comb.CheckCoeffBits(st.maxCoeffBits) {
					return nil, false, true
				}
				combC := spec.CLeq(comb, spec.NatConst(0))
				idx, ok := emit(spec.ProofStep{
					Rule:       spec.RuleNonNegComb,
					Indices:    []int{pr.idx, nr.idx},
					Weights:    []string{wp.String(), wn.String()},
					Conclusion: combC,
				})
				if !ok {
					return nil, false, true
				}
				if isConstFalse(combC) {
					if _, ok := emit(spec.ProofStep{
						Rule:       spec.RuleConstEval,
						Indices:    []int{idx},
						Conclusion: spec.CFalse(),
					}); !ok {
						return nil, false, true
					}
					return steps, true, false
				}
				// Try div_floor on the combined inequality.
				if divC, dg, changed := tryDivFloor(combC); changed {
					dIdx, ok := emit(spec.ProofStep{
						Rule:       spec.RuleDivFloor,
						Indices:    []int{idx},
						Divisor:    dg,
						Conclusion: divC,
					})
					if !ok {
						return nil, false, true
					}
					if isConstFalse(divC) {
						if _, ok := emit(spec.ProofStep{
							Rule:       spec.RuleConstEval,
							Indices:    []int{dIdx},
							Conclusion: spec.CFalse(),
						}); !ok {
							return nil, false, true
						}
						return steps, true, false
					}
					idx = dIdx
					comb = divC.Left.Sub(divC.Right)
				}
				key := comb.String()
				if !seen[key] {
					seen[key] = true
					next = append(next, leqRef{idx: idx, diff: comb})
				}
			}
		}
		current = next
	}

	// 8. Bounded finite-domain search via RuleExhaustiveSplit on tightest bounded variable.
	bestVar := ""
	bestLoIdx, bestHiIdx := -1, -1
	var bestLo, bestHi int64
	bestWidth := int64(65) // cap single-var split width at 64
	for _, v := range varList {
		if splitVars[v] || substituted[v] {
			continue
		}
		lo, loIdx, hasLo, hi, hiIdx, hasHi := findVarBounds(facts, v)
		if hasLo && hasHi && hi >= lo {
			spanU := uint64(hi) - uint64(lo)
			if spanU < 64 {
				w := int64(spanU) + 1
				if w < bestWidth {
					bestWidth = w
					bestVar = v
					bestLo, bestHi = lo, hi
					bestLoIdx, bestHiIdx = loIdx, hiIdx
				}
			}
		}
	}
	if bestVar != "" && bestWidth <= 64 {
		if !st.countStep() {
			return nil, false, true
		}
		nextSplitVars := make(map[string]bool, len(splitVars)+1)
		for k, v := range splitVars {
			nextSplitVars[k] = v
		}
		nextSplitVars[bestVar] = true
		branches := make([][]spec.ProofStep, bestWidth)
		for off := int64(0); off < bestWidth; off++ {
			k := bestLo + off
			subFacts := make([]spec.Constraint, len(facts)+1)
			copy(subFacts, facts)
			subFacts[len(facts)] = spec.CEq(spec.NatVar(bestVar), spec.NatInt(k))
			bSteps, ok, lim := st.solveBranch(subFacts, splitIdx, nextSplitVars, depth+1)
			if lim {
				return nil, false, true
			}
			if !ok {
				return nil, false, false
			}
			branches[off] = bSteps
		}
		steps = append(steps, spec.ProofStep{
			Rule:       spec.RuleExhaustiveSplit,
			Indices:    []int{bestLoIdx, bestHiIdx},
			Var:        bestVar,
			Lower:      bestLo,
			Upper:      bestHi,
			Conclusion: spec.CFalse(),
			Branches:   branches,
		})
		return steps, true, false
	}

	return nil, false, false
}

func normRem(rem, mod int64) int64 {
	r := rem % mod
	if r < 0 {
		r += mod
	}
	return r
}

// negateConstraintBounded returns the logical negation of c in the affine constraint fragment.
// Rejects ConMod with Mod <= 0 with errInvalidMod (never returning ConFalse),
// and enforces *budget on expanded ConMod alternatives to avoid OOM/hangs.
func negateConstraintBounded(c spec.Constraint, budget *int) (spec.Constraint, error) {
	if *budget <= 0 {
		return spec.Constraint{}, fmt.Errorf("%w: negation budget exhausted", errConstraintLimit)
	}
	*budget--
	switch c.Tag {
	case spec.ConTrue:
		return spec.CFalse(), nil
	case spec.ConFalse:
		return spec.CTrue(), nil
	case spec.ConLeq:
		// not(L <= R)  <=>  R + 1 <= L
		return spec.CLt(c.Right, c.Left), nil
	case spec.ConEq:
		return spec.CNeq(c.Left, c.Right), nil
	case spec.ConNeq:
		return spec.CEq(c.Left, c.Right), nil
	case spec.ConMod:
		if c.Mod <= 0 {
			return spec.CTrue(), fmt.Errorf("%w: got %d", errInvalidMod, c.Mod)
		}
		if c.Mod == 1 {
			return spec.CFalse(), nil
		}
		if c.Mod-1 > int64(*budget) {
			return spec.Constraint{}, fmt.Errorf("%w: ConMod modulus %d exceeds expansion limit", errConstraintLimit, c.Mod)
		}
		*budget -= int(c.Mod - 1)
		alts := make([]spec.Constraint, 0, c.Mod-1)
		rem := normRem(c.Rem, c.Mod)
		for r := int64(0); r < c.Mod; r++ {
			if r != rem {
				alts = append(alts, spec.CMod(c.Left, c.Mod, r))
			}
		}
		return spec.COr(alts...), nil
	case spec.ConAnd:
		alts := make([]spec.Constraint, len(c.Children))
		for i, ch := range c.Children {
			nc, err := negateConstraintBounded(ch, budget)
			if err != nil {
				return spec.Constraint{}, err
			}
			alts[i] = nc
		}
		return spec.COr(alts...), nil
	case spec.ConOr:
		conj := make([]spec.Constraint, len(c.Children))
		for i, ch := range c.Children {
			nc, err := negateConstraintBounded(ch, budget)
			if err != nil {
				return spec.Constraint{}, err
			}
			conj[i] = nc
		}
		return spec.CAnd(conj...), nil
	case spec.ConNot:
		if len(c.Children) == 1 {
			return c.Children[0], nil
		}
		return spec.CTrue(), fmt.Errorf("%w: not requires 1 child", errMalformedCon)
	default:
		return spec.CNot(c), nil
	}
}

func checkConstraintCoeffBits(c spec.Constraint, maxBits int) bool {
	if !c.Left.CheckCoeffBits(maxBits) || !c.Right.CheckCoeffBits(maxBits) {
		return false
	}
	if c.Tag == spec.ConMod {
		if big.NewInt(c.Mod).BitLen() > maxBits || big.NewInt(c.Rem).BitLen() > maxBits {
			return false
		}
	}
	for _, ch := range c.Children {
		if !checkConstraintCoeffBits(ch, maxBits) {
			return false
		}
	}
	return true
}

func collectVars(premises []spec.Constraint, goal spec.Constraint) []string {
	m := make(map[string]bool)
	var walk func(c spec.Constraint)
	walk = func(c spec.Constraint) {
		for _, v := range c.Left.Vars() {
			m[v] = true
		}
		for _, v := range c.Right.Vars() {
			m[v] = true
		}
		for _, ch := range c.Children {
			walk(ch)
		}
	}
	for _, p := range premises {
		walk(p)
	}
	walk(goal)
	out := make([]string, 0, len(m))
	for v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func isConstFalse(c spec.Constraint) bool {
	switch c.Tag {
	case spec.ConFalse:
		return true
	case spec.ConOr:
		return len(c.Children) == 0
	case spec.ConLeq:
		diff := c.Left.Sub(c.Right)
		if cv, ok := diff.IsConst(); ok && cv.Sign() > 0 {
			return true
		}
	case spec.ConEq:
		diff := c.Left.Sub(c.Right)
		if cv, ok := diff.IsConst(); ok && cv.Sign() != 0 {
			return true
		}
	case spec.ConNeq:
		diff := c.Left.Sub(c.Right)
		if cv, ok := diff.IsConst(); ok && cv.Sign() == 0 {
			return true
		}
	case spec.ConMod:
		if c.Mod > 0 {
			if cv, ok := c.Left.IsConst(); ok {
				mod := big.NewInt(c.Mod)
				r := new(big.Int).Mod(cv, mod)
				want := normRem(c.Rem, c.Mod)
				return r.Int64() != want
			}
		}
	}
	return false
}

func findUnitPivot(diff spec.NatExpr) (string, spec.NatExpr, bool) {
	for _, t := range diff.Terms {
		if t.Coeff.Cmp(bigOne) == 0 {
			// 1*v + rest == 0  =>  v = -rest
			rest := diff.Sub(spec.NatVar(t.Var))
			return t.Var, rest.Scale(big.NewInt(-1)), true
		}
		if t.Coeff.Cmp(big.NewInt(-1)) == 0 {
			// -1*v + rest == 0  =>  v = rest
			rest := diff.Add(spec.NatVar(t.Var))
			return t.Var, rest, true
		}
	}
	return "", spec.NatExpr{}, false
}

func constraintUsesVar(c spec.Constraint, v string) bool {
	if c.Left.CoeffOf(v).Sign() != 0 || c.Right.CoeffOf(v).Sign() != 0 {
		return true
	}
	for _, ch := range c.Children {
		if constraintUsesVar(ch, v) {
			return true
		}
	}
	return false
}

func substConstraint(c spec.Constraint, env map[string]spec.NatExpr) spec.Constraint {
	out := c
	out.Left = c.Left.Subst(env)
	out.Right = c.Right.Subst(env)
	if len(c.Children) > 0 {
		out.Children = make([]spec.Constraint, len(c.Children))
		for i, ch := range c.Children {
			out.Children[i] = substConstraint(ch, env)
		}
	}
	return out
}

func checkModSingleContradiction(c spec.Constraint) bool {
	if c.Tag != spec.ConMod || c.Mod <= 0 {
		return false
	}
	g := big.NewInt(c.Mod)
	for _, t := range c.Left.Terms {
		g.GCD(nil, nil, g, new(big.Int).Abs(t.Coeff))
	}
	if g.Cmp(bigOne) <= 0 {
		return false
	}
	// sum(a_i x_i) + c0 == Rem (mod Mod) => Rem - c0 must be divisible by g.
	rhs := big.NewInt(c.Rem)
	if c.Left.Const != nil {
		rhs.Sub(rhs, c.Left.Const)
	}
	rem := new(big.Int).Mod(rhs, g)
	return rem.Sign() != 0
}

func checkModPairContradiction(a, b spec.Constraint) bool {
	if a.Tag != spec.ConMod || b.Tag != spec.ConMod || a.Mod <= 0 || b.Mod <= 0 {
		return false
	}
	if !a.Left.Equal(b.Left) {
		return false
	}
	g := new(big.Int).GCD(nil, nil, big.NewInt(a.Mod), big.NewInt(b.Mod))
	diff := new(big.Int).Sub(big.NewInt(a.Rem), big.NewInt(b.Rem))
	rem := new(big.Int).Mod(diff, g)
	return rem.Sign() != 0
}

func floorDivBig(num, den *big.Int) *big.Int {
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if r.Sign() < 0 {
		q.Sub(q, bigOne)
	}
	return q
}

func tryDivFloor(c spec.Constraint) (spec.Constraint, int64, bool) {
	if c.Tag != spec.ConLeq {
		return spec.Constraint{}, 0, false
	}
	diff := c.Left.Sub(c.Right) // sum(a_i x_i) + c0 <= 0  =>  sum(a_i x_i) <= -c0
	if len(diff.Terms) == 0 {
		return spec.Constraint{}, 0, false
	}
	g := new(big.Int)
	for _, t := range diff.Terms {
		g.GCD(nil, nil, g, new(big.Int).Abs(t.Coeff))
	}
	if g.Cmp(bigOne) <= 0 || !g.IsInt64() {
		return spec.Constraint{}, 0, false
	}
	// Divide coefficients by g and take floor((-c0) / g).
	terms := make([]spec.NatTerm, len(diff.Terms))
	for i, t := range diff.Terms {
		terms[i] = spec.NatTerm{
			Var:   t.Var,
			Coeff: new(big.Int).Quo(t.Coeff, g),
		}
	}
	negC := new(big.Int)
	if diff.Const != nil {
		negC.Neg(diff.Const)
	}
	rhs := floorDivBig(negC, g)
	lhs := spec.NormalizeNat(bigZero, terms)
	return spec.CLeq(lhs, spec.NatBig(rhs)), g.Int64(), true
}

func findVarBounds(facts []spec.Constraint, v string) (lo int64, loIdx int, hasLo bool, hi int64, hiIdx int, hasHi bool) {
	for i, c := range facts {
		if c.Tag != spec.ConLeq {
			continue
		}
		diff := c.Left.Sub(c.Right)
		if len(diff.Terms) != 1 || diff.Terms[0].Var != v {
			continue
		}
		co := diff.Terms[0].Coeff
		cv := new(big.Int)
		if diff.Const != nil {
			cv.Set(diff.Const)
		}
		if co.Cmp(bigOne) == 0 {
			// v + cv <= 0 => v <= -cv
			ub := new(big.Int).Neg(cv)
			if ub.IsInt64() {
				u := ub.Int64()
				if !hasHi || u < hi {
					hi, hiIdx, hasHi = u, i, true
				}
			}
		} else if co.Cmp(big.NewInt(-1)) == 0 {
			// -v + cv <= 0 => cv <= v
			if cv.IsInt64() {
				l := cv.Int64()
				if !hasLo || l > lo {
					lo, loIdx, hasLo = l, i, true
				}
			}
		}
	}
	return lo, loIdx, hasLo, hi, hiIdx, hasHi
}

// findCounterexample searches for a concrete non-negative integer assignment
// satisfying all premises and negGoal.
func findCounterexample(premises []spec.Constraint, negGoal spec.Constraint, vars []string) (string, bool) {
	all := make([]spec.Constraint, 0, len(premises)+1)
	all = append(all, premises...)
	all = append(all, negGoal)

	if len(vars) == 0 {
		if evalAllConstraints(all, nil) {
			return "ground", true
		}
		return "", false
	}

	// Collect candidate values per variable (0, 1, 2, constants from constraints, etc.).
	candidates := []int64{0, 1, 2, 3, 4, 5, 10, 100}
	seenCand := map[int64]bool{0: true, 1: true, 2: true, 3: true, 4: true, 5: true, 10: true, 100: true}
	var addConst func(c spec.Constraint)
	addConst = func(c spec.Constraint) {
		for _, cv := range []*big.Int{c.Left.Const, c.Right.Const} {
			if cv != nil && cv.IsInt64() {
				v := cv.Int64()
				if v < 0 {
					v = -v
				}
				for _, d := range []int64{v - 1, v, v + 1} {
					if d >= 0 && !seenCand[d] && len(candidates) < 24 {
						seenCand[d] = true
						candidates = append(candidates, d)
					}
				}
			}
		}
		for _, ch := range c.Children {
			addConst(ch)
		}
	}
	for _, c := range all {
		addConst(c)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i] < candidates[j] })

	env := make(map[string]*big.Int, len(vars))
	budget := 4096
	var search func(idx int) bool
	search = func(idx int) bool {
		if idx == len(vars) {
			budget--
			return evalAllConstraints(all, env)
		}
		for _, v := range candidates {
			if budget <= 0 {
				return false
			}
			env[vars[idx]] = big.NewInt(v)
			if search(idx + 1) {
				return true
			}
		}
		return false
	}
	if search(0) {
		parts := make([]string, len(vars))
		for i, v := range vars {
			parts[i] = fmt.Sprintf("%s=%s", v, env[v].String())
		}
		return strings.Join(parts, ", "), true
	}
	return "", false
}

func evalAllConstraints(cs []spec.Constraint, env map[string]*big.Int) bool {
	for _, c := range cs {
		if !evalConstraint(c, env) {
			return false
		}
	}
	return true
}

func evalNat(e spec.NatExpr, env map[string]*big.Int) *big.Int {
	res := new(big.Int)
	if e.Const != nil {
		res.Set(e.Const)
	}
	for _, t := range e.Terms {
		v := env[t.Var]
		if v == nil {
			v = bigZero
		}
		res.Add(res, new(big.Int).Mul(t.Coeff, v))
	}
	return res
}

func evalConstraint(c spec.Constraint, env map[string]*big.Int) bool {
	switch c.Tag {
	case spec.ConTrue:
		return true
	case spec.ConFalse:
		return false
	case spec.ConLeq:
		return evalNat(c.Left, env).Cmp(evalNat(c.Right, env)) <= 0
	case spec.ConEq:
		return evalNat(c.Left, env).Cmp(evalNat(c.Right, env)) == 0
	case spec.ConNeq:
		return evalNat(c.Left, env).Cmp(evalNat(c.Right, env)) != 0
	case spec.ConMod:
		if c.Mod <= 0 {
			return false
		}
		v := evalNat(c.Left, env)
		r := new(big.Int).Mod(v, big.NewInt(c.Mod))
		want := normRem(c.Rem, c.Mod)
		return r.Int64() == want
	case spec.ConAnd:
		for _, ch := range c.Children {
			if !evalConstraint(ch, env) {
				return false
			}
		}
		return true
	case spec.ConOr:
		for _, ch := range c.Children {
			if evalConstraint(ch, env) {
				return true
			}
		}
		return false
	case spec.ConNot:
		if len(c.Children) == 1 {
			return !evalConstraint(c.Children[0], env)
		}
		return false
	default:
		return false
	}
}
