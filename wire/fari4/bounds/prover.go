package bounds

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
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

// Prove attempts to prove goal from premises under prof using exact big.Rat
// Simplex + Farkas certificate synthesis, lazy DPLL(T) splitting, and bounded
// integer tightening (Gomory cuts + branch-and-bound).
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

	var initSteps []spec.ProofStep
	var facts []spec.Constraint
	stepsUsed := 0

	addStep := func(step spec.ProofStep) error {
		stepsUsed++
		if stepsUsed > maxSteps {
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

	allTopLevel := make([]spec.Constraint, 0, len(premises)+1)
	allTopLevel = append(allTopLevel, premises...)
	allTopLevel = append(allTopLevel, negGoal)

	st := &proverState{
		maxCoeffBits:   maxCoeffBits,
		maxConstraints: maxConstraints,
		maxSteps:       maxSteps,
		maxPivots:      maxPivotBudget(maxSteps),
		stepsUsed:      stepsUsed,
		span:           span,
		allTopLevel:    allTopLevel,
		allVars:        vars,
	}

	branchSteps, proved, limitHit := st.solveBranch(facts, nil, nil, nil, 0, 0)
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

	// Unprovable or false: emit exact counterexample witness extracted from the Simplex basis.
	diag := spec.NewDiag(spec.ErrBound, span, "cannot prove constraint: %s", goal.String()).
		WithConstraint(goal.String())
	if st.hasWitness {
		if len(vars) == 0 {
			diag.WithWitness("ground")
		} else {
			diag.WithWitness(FormatWitness(st.witness))
		}
	} else if witness, ok := extractBasisCounterexample(allTopLevel, vars, st.lastModel); ok {
		diag.WithWitness(witness)
	}
	return spec.ProofCert{}, false, diag
}

var (
	errStepLimit       = errors.New("proof step limit exceeded")
	errConstraintLimit = errors.New("constraint expansion limit exceeded")
	errInvalidMod      = errors.New("modulus must be positive")
	errMalformedCon    = errors.New("malformed constraint")
	errSimplexBitLimit = errors.New("simplex rational bit limit exceeded")
	errSimplexPivots   = errors.New("simplex pivot limit exceeded")
)

const (
	maxSolverDepth       = 64
	maxBBDepth           = 16
	maxGomoryRoundsFull  = 16
	maxGomoryRoundsQuick = 4
	maxDomainSplitWidth  = 64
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

func maxPivotBudget(maxSteps int) int {
	b := maxSteps * 4
	if b < 256 {
		b = 256
	}
	if b > 262144 {
		b = 262144
	}
	return b
}

type proverState struct {
	maxCoeffBits   int
	maxConstraints int
	maxSteps       int
	maxPivots      int
	stepsUsed      int
	pivotsUsed     int
	span           spec.Span

	allTopLevel []spec.Constraint
	allVars     []string

	hasWitness bool
	witness    map[string]*big.Int
	lastModel  map[string]*big.Rat
}

func (st *proverState) countStep() bool {
	st.stepsUsed++
	return st.stepsUsed <= st.maxSteps
}

func (st *proverState) recordWitness(model map[string]*big.Int) {
	if st.hasWitness {
		return
	}
	cp := make(map[string]*big.Int, len(st.allVars))
	for _, v := range st.allVars {
		if val, ok := model[v]; ok && val != nil {
			cp[v] = new(big.Int).Set(val)
		} else {
			cp[v] = new(big.Int)
		}
	}
	st.witness = cp
	st.hasWitness = true
}

func (st *proverState) recordRatModel(model map[string]*big.Rat) {
	if st.lastModel != nil {
		return
	}
	cp := make(map[string]*big.Rat, len(model))
	for k, v := range model {
		if v != nil {
			cp[k] = new(big.Rat).Set(v)
		}
	}
	st.lastModel = cp
}

// solveBranch tries to derive ConFalse from facts using:
// 1. ConAnd expansion and immediate constant contradiction checks
// 2. Unit-pivot equality substitution (RuleEqSubst) & ConEq->ConLeq conversion
// 3. Modular residue contradiction checks (RuleResidue)
// 4. Divisibility/floor normalization (RuleDivFloor)
// 5. Rational Simplex (big.Rat) + Farkas RuleNonNegComb synthesis (BEFORE splitting!)
// 6. Quick Gomory fractional cuts (RuleNonNegComb + RuleDivFloor)
// 7. Lazy DPLL(T) splitting on violated ConOr / ConNeq / ConNot clauses
// 8. Full Gomory cuts + bounded branch-and-bound (RuleExhaustiveSplit int_split)
// 9. Bounded finite-domain fallback for unresolved ConMod constraints.
//
// Returns (steps, proved, limitHit).
func (st *proverState) solveBranch(inFacts []spec.Constraint, splitIdx map[int]bool, splitVars map[string]bool, inAndExpanded map[int]bool, depth, bbDepth int) ([]spec.ProofStep, bool, bool) {
	if depth > maxSolverDepth {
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

	// Copy expanded ConAnd tracker so child branches never re-expand parent conjunctions.
	andExpanded := make(map[int]bool, len(inAndExpanded))
	for k, v := range inAndExpanded {
		andExpanded[k] = v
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
		if c.Tag == spec.ConAnd && !andExpanded[i] {
			andExpanded[i] = true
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

	// 2. Unit-pivot equality substitution.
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

	// 3. Convert remaining ConEq into two ConLeq facts via RuleInterval.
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

	// 4. Modular residue contradiction checks.
	var modIndices []int
	hasMod := false
	for i, c := range facts {
		if c.Tag != spec.ConMod || c.Mod <= 0 {
			continue
		}
		hasMod = true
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

	// 5. Divisibility/floor normalization on all ConLeq facts.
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

	// Collect active variables and deduplicated ConLeq facts.
	varSet := make(map[string]bool)
	for _, v := range st.allVars {
		varSet[v] = true
	}
	seenLeq := make(map[string]bool)
	type leqEntry struct {
		idx  int
		diff spec.NatExpr
	}
	var activeLeqs []leqEntry
	for i, c := range facts {
		if c.Tag != spec.ConLeq {
			continue
		}
		diff := c.Left.Sub(c.Right)
		if len(diff.Terms) == 0 {
			if diff.Const != nil && diff.Const.Sign() > 0 {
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
		for _, t := range diff.Terms {
			varSet[t.Var] = true
		}
		key := diff.String()
		if !seenLeq[key] {
			seenLeq[key] = true
			activeLeqs = append(activeLeqs, leqEntry{idx: i, diff: diff})
		}
	}
	varList := make([]string, 0, len(varSet))
	for v := range varSet {
		varList = append(varList, v)
	}
	sort.Strings(varList)

	// 6. Build and run Rational Simplex (big.Rat) + Farkas certificate synthesis.
	//    In lazy DPLL(T), theory feasibility is checked BEFORE splitting ConOr/ConNeq!
	pivotBudget := st.maxPivots - st.pivotsUsed
	if pivotBudget <= 0 {
		return nil, false, true
	}
	sx := newRatSimplex(varList, st.maxCoeffBits, pivotBudget)
	for _, entry := range activeLeqs {
		unsat, farkas, err := sx.addLeq(entry.diff, entry.idx)
		if err != nil {
			return nil, false, true
		}
		if unsat {
			ok, lim := st.emitFarkasContradiction(facts, farkas, emit)
			if lim {
				return nil, false, true
			}
			if ok {
				return steps, true, false
			}
			return nil, false, true
		}
	}

	sat, farkas, err := sx.check()
	st.pivotsUsed += sx.pivots
	if err != nil {
		return nil, false, true
	}
	if !sat {
		ok, lim := st.emitFarkasContradiction(facts, farkas, emit)
		if lim {
			return nil, false, true
		}
		if ok {
			return steps, true, false
		}
		return nil, false, true
	}

	// Gather pending unsplit disjunctive constraints for lazy DPLL(T).
	var pendingDisj []int
	for i, c := range facts {
		if splitIdx[i] {
			continue
		}
		switch c.Tag {
		case spec.ConOr, spec.ConNeq, spec.ConNot:
			pendingDisj = append(pendingDisj, i)
		}
	}

	// Run Gomory fractional cuts (quick pass when pending disjuncts exist, full pass otherwise).
	gomoryBudget := maxGomoryRoundsFull
	if len(pendingDisj) > 0 {
		gomoryBudget = maxGomoryRoundsQuick
	}
	for round := 0; round < gomoryBudget; round++ {
		if sx.allProblemVarsInt() {
			break
		}
		cutIdx, cutDiff, added, lim := sx.tryEmitGomoryCut(facts, seenLeq, emit, st.maxCoeffBits)
		if lim {
			return nil, false, true
		}
		if !added {
			break
		}
		if cutIdx < 0 {
			// Cut itself evaluated to ConFalse (and emit already appended RuleConstEval).
			return steps, true, false
		}
		unsat, farkas, err := sx.addLeq(cutDiff, cutIdx)
		if err != nil {
			return nil, false, true
		}
		if unsat {
			ok, lim := st.emitFarkasContradiction(facts, farkas, emit)
			if lim {
				return nil, false, true
			}
			if ok {
				return steps, true, false
			}
			return nil, false, true
		}
		prevPivots := sx.pivots
		sat, farkas, err = sx.check()
		st.pivotsUsed += sx.pivots - prevPivots
		if err != nil {
			return nil, false, true
		}
		if !sat {
			ok, lim := st.emitFarkasContradiction(facts, farkas, emit)
			if lim {
				return nil, false, true
			}
			if ok {
				return steps, true, false
			}
			return nil, false, true
		}
	}

	// Extract current Simplex basis model.
	ratModel := sx.extractRatModel()
	st.recordRatModel(ratModel)
	intModel, allInt := sx.extractIntModel()

	// Fast SAT check: if the Simplex model is already integral and satisfies all top-level constraints!
	if allInt && evalAllConstraints(st.allTopLevel, intModel) {
		st.recordWitness(intModel)
		return nil, false, false
	}

	// 7. Lazy DPLL(T): split on a pending ConOr / ConNeq / ConNot clause,
	//    prioritizing clauses violated by the current Simplex basis model.
	if len(pendingDisj) > 0 {
		chosenIdx := -1
		chosenViolated := false
		chosenWidth := int(1 << 30)
		var chosenDisjuncts []spec.Constraint

		for _, fi := range pendingDisj {
			c := facts[fi]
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
			if len(disjuncts) == 0 {
				continue
			}
			violated := !evalConstraintRat(c, ratModel)
			better := false
			if chosenIdx < 0 {
				better = true
			} else if violated && !chosenViolated {
				better = true
			} else if violated == chosenViolated && len(disjuncts) < chosenWidth {
				better = true
			}
			if better {
				chosenIdx = fi
				chosenViolated = violated
				chosenWidth = len(disjuncts)
				chosenDisjuncts = disjuncts
			}
		}

		if chosenIdx >= 0 {
			if !st.countStep() {
				return nil, false, true
			}
			nextSplitIdx := make(map[int]bool, len(splitIdx)+1)
			for k, v := range splitIdx {
				nextSplitIdx[k] = v
			}
			nextSplitIdx[chosenIdx] = true
			branches := make([][]spec.ProofStep, len(chosenDisjuncts))
			for bi, d := range chosenDisjuncts {
				subFacts := make([]spec.Constraint, len(facts)+1)
				copy(subFacts, facts)
				subFacts[len(facts)] = d
				bSteps, ok, lim := st.solveBranch(subFacts, nextSplitIdx, splitVars, andExpanded, depth+1, bbDepth)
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
				Indices:    []int{chosenIdx},
				Conclusion: spec.CFalse(),
				Branches:   branches,
			})
			return steps, true, false
		}
	}

	// 8. Bounded integer branch-and-bound (RuleExhaustiveSplit int_split) if a variable is still fractional.
	if !allInt && bbDepth < maxBBDepth {
		if varName, floorK, ok := sx.pickBranchVar(); ok && floorK.IsInt64() {
			k := floorK.Int64()
			kPlus1 := new(big.Int).Add(floorK, bigOne)
			if floorK.BitLen() <= st.maxCoeffBits && kPlus1.BitLen() <= st.maxCoeffBits {
				if !st.countStep() {
					return nil, false, true
				}
				assumptions := [2]spec.Constraint{
					spec.CLeq(spec.NatVar(varName), spec.NatBig(floorK)),
					spec.CLeq(spec.NatBig(kPlus1), spec.NatVar(varName)),
				}
				branches := make([][]spec.ProofStep, 2)
				for bi, assumption := range assumptions {
					subFacts := make([]spec.Constraint, len(facts)+1)
					copy(subFacts, facts)
					subFacts[len(facts)] = assumption
					bSteps, ok, lim := st.solveBranch(subFacts, splitIdx, splitVars, andExpanded, depth+1, bbDepth+1)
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
					Var:        varName,
					Lower:      k,
					Note:       "int_split",
					Conclusion: spec.CFalse(),
					Branches:   branches,
				})
				return steps, true, false
			}
		}
	}

	// 9. If modular constraints remain unsatisfied by the integer Simplex model,
	//    fall back to bounded finite-domain range splitting on the tightest variable.
	if hasMod {
		bestVar := ""
		bestLoIdx, bestHiIdx := -1, -1
		var bestLo, bestHi int64
		bestWidth := int64(maxDomainSplitWidth + 1)
		for _, v := range varList {
			if splitVars[v] || substituted[v] {
				continue
			}
			lo, loIdx, hasLo, hi, hiIdx, hasHi := findVarBounds(facts, v)
			if hasLo && hasHi && hi >= lo {
				spanU := uint64(hi) - uint64(lo)
				if spanU < maxDomainSplitWidth {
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
		if bestVar != "" && bestWidth <= maxDomainSplitWidth {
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
				bSteps, ok, lim := st.solveBranch(subFacts, splitIdx, nextSplitVars, andExpanded, depth+1, bbDepth)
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
	}

	return nil, false, false
}

// =============================================================================
// Rational Simplex (Dutertre-de Moura) + Farkas Certificate & Gomory Cuts
// =============================================================================

type simplexTerm struct {
	varID int
	coeff *big.Rat
}

type simplexVar struct {
	name    string
	isSlack bool
	isBasic bool
	row     int // index into rows when isBasic

	hasLo, hasHi bool
	lo, hi       *big.Rat
	loFact       int
	hiFact       int
	loScale      *big.Rat // positive rational factor converting bound diff to facts[loFact].Left-Right
	hiScale      *big.Rat

	val *big.Rat
}

type farkasTerm struct {
	factIdx int
	weight  *big.Rat // > 0
}

type ratSimplex struct {
	vars        []simplexVar
	varIDByName map[string]int
	numProbVars int

	basicVars []int           // row -> varID
	rows      [][]simplexTerm // row -> sorted ascending by varID, all coeffs != 0

	maxCoeffBits int
	maxRatBits   int
	pivots       int
	maxPivots    int
}

func newRatSimplex(probVars []string, maxCoeffBits, maxPivots int) *ratSimplex {
	maxRatBits := maxCoeffBits * 4
	if maxRatBits < 1024 {
		maxRatBits = 1024
	}
	sx := &ratSimplex{
		vars:         make([]simplexVar, len(probVars)),
		varIDByName:  make(map[string]int, len(probVars)),
		numProbVars:  len(probVars),
		maxCoeffBits: maxCoeffBits,
		maxRatBits:   maxRatBits,
		maxPivots:    maxPivots,
	}
	for i, name := range probVars {
		sx.varIDByName[name] = i
		sx.vars[i] = simplexVar{
			name: name,
			row:  -1,
			val:  new(big.Rat),
		}
	}
	return sx
}

func (sx *ratSimplex) checkRatBits(r *big.Rat) error {
	if r.Num().BitLen() > sx.maxRatBits || r.Denom().BitLen() > sx.maxRatBits {
		return errSimplexBitLimit
	}
	return nil
}

// addLeq inserts diff <= 0 (justified by factIdx) into the Simplex tableau.
// diff is expected to have at least one variable term.
func (sx *ratSimplex) addLeq(diff spec.NatExpr, factIdx int) (unsat bool, farkas []farkasTerm, err error) {
	if len(diff.Terms) == 0 {
		if diff.Const != nil && diff.Const.Sign() > 0 {
			return true, []farkasTerm{{factIdx: factIdx, weight: big.NewRat(1, 1)}}, nil
		}
		return false, nil, nil
	}
	c0 := new(big.Int)
	if diff.Const != nil {
		c0.Set(diff.Const)
	}

	// Single-variable constraint: a*x + c0 <= 0.
	if len(diff.Terms) == 1 {
		t := diff.Terms[0]
		vid, ok := sx.varIDByName[t.Var]
		if !ok {
			return false, nil, fmt.Errorf("%w: unknown simplex variable %q", errMalformedCon, t.Var)
		}
		a := t.Coeff
		if a.Sign() > 0 {
			// x <= -c0 / a
			ub := new(big.Rat).SetFrac(new(big.Int).Neg(c0), new(big.Int).Set(a))
			scale := new(big.Rat).SetFrac(bigOne, new(big.Int).Set(a))
			return sx.assertBound(vid, true, ub, factIdx, scale)
		}
		// -|a|*x + c0 <= 0  =>  x >= c0 / |a|
		absA := new(big.Int).Abs(a)
		lb := new(big.Rat).SetFrac(new(big.Int).Set(c0), absA)
		scale := new(big.Rat).SetFrac(bigOne, new(big.Int).Set(absA))
		return sx.assertBound(vid, false, lb, factIdx, scale)
	}

	// Multi-variable constraint: canonicalize sign so first term is positive.
	negate := diff.Terms[0].Coeff.Sign() < 0
	rowAcc := make(map[int]*big.Rat, len(diff.Terms))
	for _, t := range diff.Terms {
		vid, ok := sx.varIDByName[t.Var]
		if !ok {
			return false, nil, fmt.Errorf("%w: unknown simplex variable %q", errMalformedCon, t.Var)
		}
		co := new(big.Rat).SetInt(t.Coeff)
		if negate {
			co.Neg(co)
		}
		v := &sx.vars[vid]
		if !v.isBasic {
			addToMapRat(rowAcc, vid, co)
		} else {
			for _, rt := range sx.rows[v.row] {
				prod := new(big.Rat).Mul(co, rt.coeff)
				addToMapRat(rowAcc, rt.varID, prod)
			}
		}
	}

	row := mapToSortedRow(rowAcc)
	for _, rt := range row {
		if err := sx.checkRatBits(rt.coeff); err != nil {
			return false, nil, err
		}
	}

	// Compute current slack value from non-basic assignments.
	sVal := new(big.Rat)
	for _, rt := range row {
		sVal.Add(sVal, new(big.Rat).Mul(rt.coeff, sx.vars[rt.varID].val))
	}
	if err := sx.checkRatBits(sVal); err != nil {
		return false, nil, err
	}

	slackID := len(sx.vars)
	rowIdx := len(sx.rows)
	sx.vars = append(sx.vars, simplexVar{
		isSlack: true,
		isBasic: true,
		row:     rowIdx,
		val:     sVal,
	})
	sx.basicVars = append(sx.basicVars, slackID)
	sx.rows = append(sx.rows, row)

	one := big.NewRat(1, 1)
	if !negate {
		// s + c0 <= 0  =>  s <= -c0
		ub := new(big.Rat).SetInt(new(big.Int).Neg(c0))
		return sx.assertBound(slackID, true, ub, factIdx, one)
	}
	// -s + c0 <= 0  =>  s >= c0
	lb := new(big.Rat).SetInt(new(big.Int).Set(c0))
	return sx.assertBound(slackID, false, lb, factIdx, one)
}

func (sx *ratSimplex) assertBound(vid int, isUpper bool, bound *big.Rat, factIdx int, scale *big.Rat) (unsat bool, farkas []farkasTerm, err error) {
	v := &sx.vars[vid]
	if isUpper {
		if v.hasHi && bound.Cmp(v.hi) >= 0 {
			return false, nil, nil
		}
		v.hasHi = true
		v.hi = new(big.Rat).Set(bound)
		v.hiFact = factIdx
		v.hiScale = new(big.Rat).Set(scale)
		if v.hasLo && v.lo.Cmp(v.hi) > 0 {
			return true, []farkasTerm{
				{factIdx: v.loFact, weight: new(big.Rat).Set(v.loScale)},
				{factIdx: v.hiFact, weight: new(big.Rat).Set(v.hiScale)},
			}, nil
		}
		if !v.isBasic && v.val.Cmp(v.hi) > 0 {
			if err := sx.updateNonBasic(vid, v.hi); err != nil {
				return false, nil, err
			}
		}
	} else {
		if v.hasLo && bound.Cmp(v.lo) <= 0 {
			return false, nil, nil
		}
		v.hasLo = true
		v.lo = new(big.Rat).Set(bound)
		v.loFact = factIdx
		v.loScale = new(big.Rat).Set(scale)
		if v.hasHi && v.lo.Cmp(v.hi) > 0 {
			return true, []farkasTerm{
				{factIdx: v.loFact, weight: new(big.Rat).Set(v.loScale)},
				{factIdx: v.hiFact, weight: new(big.Rat).Set(v.hiScale)},
			}, nil
		}
		if !v.isBasic && v.val.Cmp(v.lo) < 0 {
			if err := sx.updateNonBasic(vid, v.lo); err != nil {
				return false, nil, err
			}
		}
	}
	return false, nil, nil
}

func (sx *ratSimplex) updateNonBasic(nbID int, newVal *big.Rat) error {
	nb := &sx.vars[nbID]
	delta := new(big.Rat).Sub(newVal, nb.val)
	if delta.Sign() == 0 {
		return nil
	}
	nb.val.Set(newVal)
	for r, row := range sx.rows {
		co := rowCoeff(row, nbID)
		if co == nil {
			continue
		}
		bv := &sx.vars[sx.basicVars[r]]
		bv.val.Add(bv.val, new(big.Rat).Mul(co, delta))
		if err := sx.checkRatBits(bv.val); err != nil {
			return err
		}
	}
	return nil
}

// check runs Dutertre-de Moura Simplex with Bland's rule (provably cycle-free and deterministic).
func (sx *ratSimplex) check() (sat bool, farkas []farkasTerm, err error) {
	for {
		// Pick lowest-ID violating basic variable (Bland's rule).
		violID := -1
		violLo := false
		for vid := 0; vid < len(sx.vars); vid++ {
			v := &sx.vars[vid]
			if !v.isBasic {
				continue
			}
			if v.hasLo && v.val.Cmp(v.lo) < 0 {
				violID = vid
				violLo = true
				break
			}
			if v.hasHi && v.val.Cmp(v.hi) > 0 {
				violID = vid
				violLo = false
				break
			}
		}
		if violID < 0 {
			return true, nil, nil
		}

		sx.pivots++
		if sx.pivots > sx.maxPivots {
			return false, nil, errSimplexPivots
		}

		v := &sx.vars[violID]
		row := sx.rows[v.row]

		// Pick lowest-ID eligible non-basic variable (row is already sorted by varID).
		nbID := -1
		var pivotCoeff *big.Rat
		for _, rt := range row {
			nb := &sx.vars[rt.varID]
			sgn := rt.coeff.Sign()
			if violLo {
				if (sgn > 0 && (!nb.hasHi || nb.val.Cmp(nb.hi) < 0)) ||
					(sgn < 0 && (!nb.hasLo || nb.val.Cmp(nb.lo) > 0)) {
					nbID = rt.varID
					pivotCoeff = rt.coeff
					break
				}
			} else {
				if (sgn > 0 && (!nb.hasLo || nb.val.Cmp(nb.lo) > 0)) ||
					(sgn < 0 && (!nb.hasHi || nb.val.Cmp(nb.hi) < 0)) {
					nbID = rt.varID
					pivotCoeff = rt.coeff
					break
				}
			}
		}

		if nbID < 0 {
			// Every non-basic variable is blocked at its bound: extract exact Farkas certificate!
			var certs []farkasTerm
			if violLo {
				certs = append(certs, farkasTerm{
					factIdx: v.loFact,
					weight:  new(big.Rat).Set(v.loScale),
				})
				for _, rt := range row {
					nb := &sx.vars[rt.varID]
					absCo := new(big.Rat).Abs(rt.coeff)
					if rt.coeff.Sign() > 0 {
						certs = append(certs, farkasTerm{
							factIdx: nb.hiFact,
							weight:  new(big.Rat).Mul(absCo, nb.hiScale),
						})
					} else {
						certs = append(certs, farkasTerm{
							factIdx: nb.loFact,
							weight:  new(big.Rat).Mul(absCo, nb.loScale),
						})
					}
				}
			} else {
				certs = append(certs, farkasTerm{
					factIdx: v.hiFact,
					weight:  new(big.Rat).Set(v.hiScale),
				})
				for _, rt := range row {
					nb := &sx.vars[rt.varID]
					absCo := new(big.Rat).Abs(rt.coeff)
					if rt.coeff.Sign() > 0 {
						certs = append(certs, farkasTerm{
							factIdx: nb.loFact,
							weight:  new(big.Rat).Mul(absCo, nb.loScale),
						})
					} else {
						certs = append(certs, farkasTerm{
							factIdx: nb.hiFact,
							weight:  new(big.Rat).Mul(absCo, nb.hiScale),
						})
					}
				}
			}
			return false, certs, nil
		}

		target := v.hi
		if violLo {
			target = v.lo
		}
		if err := sx.pivotAndUpdate(violID, nbID, pivotCoeff, target); err != nil {
			return false, nil, err
		}
	}
}

func (sx *ratSimplex) pivotAndUpdate(bi, nb int, a *big.Rat, target *big.Rat) error {
	bv := &sx.vars[bi]
	nbv := &sx.vars[nb]
	rowIdx := bv.row
	oldRow := sx.rows[rowIdx]

	delta := new(big.Rat).Sub(target, bv.val)
	step := new(big.Rat).Quo(delta, a)
	invA := new(big.Rat).Inv(a)
	negInvA := new(big.Rat).Neg(invA)

	// Build new row for nb: nb = (1/a)*bi + sum_{k != nb} (-c_k/a)*k
	newRow := make([]simplexTerm, 0, len(oldRow))
	insertedBI := false
	for _, rt := range oldRow {
		if rt.varID == nb {
			continue
		}
		if !insertedBI && bi < rt.varID {
			newRow = append(newRow, simplexTerm{varID: bi, coeff: new(big.Rat).Set(invA)})
			insertedBI = true
		}
		co := new(big.Rat).Mul(rt.coeff, negInvA)
		if err := sx.checkRatBits(co); err != nil {
			return err
		}
		newRow = append(newRow, simplexTerm{varID: rt.varID, coeff: co})
	}
	if !insertedBI {
		newRow = append(newRow, simplexTerm{varID: bi, coeff: new(big.Rat).Set(invA)})
	}
	if err := sx.checkRatBits(invA); err != nil {
		return err
	}

	bv.val.Set(target)
	bv.isBasic = false
	bv.row = -1

	nbv.val.Add(nbv.val, step)
	nbv.isBasic = true
	nbv.row = rowIdx
	if err := sx.checkRatBits(nbv.val); err != nil {
		return err
	}

	sx.basicVars[rowIdx] = nb
	sx.rows[rowIdx] = newRow

	// Substitute nb -> newRow in all other rows and update their basic values.
	for r := range sx.rows {
		if r == rowIdx {
			continue
		}
		b := rowCoeff(sx.rows[r], nb)
		if b == nil {
			continue
		}
		merged := substituteRow(sx.rows[r], nb, newRow, b)
		for _, rt := range merged {
			if err := sx.checkRatBits(rt.coeff); err != nil {
				return err
			}
		}
		sx.rows[r] = merged
		otherBV := &sx.vars[sx.basicVars[r]]
		otherBV.val.Add(otherBV.val, new(big.Rat).Mul(b, step))
		if err := sx.checkRatBits(otherBV.val); err != nil {
			return err
		}
	}
	return nil
}

func (sx *ratSimplex) allProblemVarsInt() bool {
	for i := 0; i < sx.numProbVars; i++ {
		if !sx.vars[i].val.IsInt() {
			return false
		}
	}
	return true
}

func (sx *ratSimplex) extractRatModel() map[string]*big.Rat {
	m := make(map[string]*big.Rat, sx.numProbVars)
	for i := 0; i < sx.numProbVars; i++ {
		m[sx.vars[i].name] = new(big.Rat).Set(sx.vars[i].val)
	}
	return m
}

func (sx *ratSimplex) extractIntModel() (map[string]*big.Int, bool) {
	m := make(map[string]*big.Int, sx.numProbVars)
	allInt := true
	for i := 0; i < sx.numProbVars; i++ {
		v := sx.vars[i].val
		if !v.IsInt() {
			allInt = false
			m[sx.vars[i].name] = floorRatBig(v)
		} else {
			m[sx.vars[i].name] = new(big.Int).Set(v.Num())
		}
	}
	return m, allInt
}

// pickBranchVar selects the fractional problem variable closest to 0.5 (ties broken alphabetically).
func (sx *ratSimplex) pickBranchVar() (string, *big.Int, bool) {
	half := big.NewRat(1, 2)
	bestID := -1
	var bestDist *big.Rat
	var bestFloor *big.Int
	for i := 0; i < sx.numProbVars; i++ {
		v := sx.vars[i].val
		if v.IsInt() {
			continue
		}
		fl := floorRatBig(v)
		frac := new(big.Rat).Sub(v, new(big.Rat).SetInt(fl))
		dist := new(big.Rat).Abs(new(big.Rat).Sub(frac, half))
		if bestID < 0 || dist.Cmp(bestDist) < 0 {
			bestID = i
			bestDist = dist
			bestFloor = fl
		}
	}
	if bestID < 0 {
		return "", nil, false
	}
	return sx.vars[bestID].name, bestFloor, true
}

// tryEmitGomoryCut synthesizes a verified Chvatal-Gomory / Gomory fractional cut
// from the current Simplex tableau using RuleNonNegComb + RuleDivFloor.
// Returns (cutFactIdx, cutDiff, added, limitHit). When cutFactIdx == -1 && added,
// the cut directly derived ConFalse via RuleConstEval.
func (sx *ratSimplex) tryEmitGomoryCut(
	facts []spec.Constraint,
	seenLeq map[string]bool,
	emit func(spec.ProofStep) (int, bool),
	maxCoeffBits int,
) (int, spec.NatExpr, bool, bool) {
	half := big.NewRat(1, 2)
	type cand struct {
		vid  int
		dist *big.Rat
	}
	var cands []cand
	for i := 0; i < sx.numProbVars; i++ {
		v := &sx.vars[i]
		if !v.isBasic || v.val.IsInt() {
			continue
		}
		fl := floorRatBig(v.val)
		frac := new(big.Rat).Sub(v.val, new(big.Rat).SetInt(fl))
		dist := new(big.Rat).Abs(new(big.Rat).Sub(frac, half))
		cands = append(cands, cand{vid: i, dist: dist})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cmp := cands[i].dist.Cmp(cands[j].dist); cmp != 0 {
			return cmp < 0
		}
		return cands[i].vid < cands[j].vid
	})

	ratModel := sx.extractRatModel()
	for _, cd := range cands {
		row := sx.rows[sx.vars[cd.vid].row]
		// Every non-basic variable with a non-zero coefficient must be at an integer bound.
		okRow := true
		type boundInfo struct {
			tHat  *big.Rat
			fact  int
			scale *big.Rat
		}
		infos := make([]boundInfo, 0, len(row))
		for _, rt := range row {
			nb := &sx.vars[rt.varID]
			if nb.hasLo && nb.val.Cmp(nb.lo) == 0 && nb.lo.IsInt() {
				infos = append(infos, boundInfo{
					tHat:  new(big.Rat).Set(rt.coeff),
					fact:  nb.loFact,
					scale: nb.loScale,
				})
			} else if nb.hasHi && nb.val.Cmp(nb.hi) == 0 && nb.hi.IsInt() {
				infos = append(infos, boundInfo{
					tHat:  new(big.Rat).Neg(rt.coeff),
					fact:  nb.hiFact,
					scale: nb.hiScale,
				})
			} else {
				okRow = false
				break
			}
		}
		if !okRow || len(infos) == 0 {
			continue
		}

		// Try both rounding directions: down (ceil(tHat)-tHat) and up (tHat-floor(tHat)).
		for dir := 0; dir < 2; dir++ {
			wByFact := make(map[int]*big.Rat, len(infos))
			for _, inf := range infos {
				var frac *big.Rat
				if dir == 0 {
					ceil := ceilRatBig(inf.tHat)
					frac = new(big.Rat).Sub(new(big.Rat).SetInt(ceil), inf.tHat)
				} else {
					fl := floorRatBig(inf.tHat)
					frac = new(big.Rat).Sub(inf.tHat, new(big.Rat).SetInt(fl))
				}
				if frac.Sign() <= 0 {
					continue
				}
				addToMapRat(wByFact, inf.fact, new(big.Rat).Mul(frac, inf.scale))
			}
			if len(wByFact) == 0 {
				continue
			}

			indices, weights, ok := ratWeightsToInt(wByFact, maxCoeffBits)
			if !ok {
				continue
			}
			orderedIdx, orderedW, combDiff, ok := orderNonNegComb(facts, indices, weights, maxCoeffBits)
			if !ok {
				continue
			}
			combC := spec.CLeq(combDiff, spec.NatConst(0))
			divC, g, changed := tryDivFloor(combC)
			if !changed {
				continue
			}
			divDiff := divC.Left.Sub(divC.Right)
			if len(divDiff.Terms) == 0 {
				if divDiff.Const == nil || divDiff.Const.Sign() <= 0 {
					continue
				}
			} else {
				if evalNatRat(divDiff, ratModel).Sign() <= 0 {
					continue
				}
				key := divDiff.String()
				if seenLeq[key] {
					continue
				}
			}

			// Emit RuleNonNegComb + RuleDivFloor.
			combIdx, ok := emit(spec.ProofStep{
				Rule:       spec.RuleNonNegComb,
				Indices:    orderedIdx,
				Weights:    orderedW,
				Conclusion: combC,
			})
			if !ok {
				return -1, spec.NatExpr{}, false, true
			}
			if isConstFalse(combC) {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleConstEval,
					Indices:    []int{combIdx},
					Conclusion: spec.CFalse(),
				}); !ok {
					return -1, spec.NatExpr{}, false, true
				}
				return -1, spec.NatExpr{}, true, false
			}
			divIdx, ok := emit(spec.ProofStep{
				Rule:       spec.RuleDivFloor,
				Indices:    []int{combIdx},
				Divisor:    g,
				Conclusion: divC,
			})
			if !ok {
				return -1, spec.NatExpr{}, false, true
			}
			if isConstFalse(divC) {
				if _, ok := emit(spec.ProofStep{
					Rule:       spec.RuleConstEval,
					Indices:    []int{divIdx},
					Conclusion: spec.CFalse(),
				}); !ok {
					return -1, spec.NatExpr{}, false, true
				}
				return -1, spec.NatExpr{}, true, false
			}
			seenLeq[divDiff.String()] = true
			return divIdx, divDiff, true, false
		}
	}
	return -1, spec.NatExpr{}, false, false
}

func (st *proverState) emitFarkasContradiction(
	facts []spec.Constraint,
	farkas []farkasTerm,
	emit func(spec.ProofStep) (int, bool),
) (proved bool, limitHit bool) {
	wByFact := make(map[int]*big.Rat, len(farkas))
	for _, ft := range farkas {
		if ft.weight == nil || ft.weight.Sign() <= 0 {
			continue
		}
		addToMapRat(wByFact, ft.factIdx, ft.weight)
	}
	if len(wByFact) == 0 {
		return false, true
	}

	indices, weights, ok := ratWeightsToInt(wByFact, st.maxCoeffBits)
	if !ok {
		return false, true
	}
	orderedIdx, orderedW, combDiff, ok := orderNonNegComb(facts, indices, weights, st.maxCoeffBits)
	if !ok {
		return false, true
	}

	combC := spec.CLeq(combDiff, spec.NatConst(0))
	if !isConstFalse(combC) {
		return false, true
	}

	combIdx, ok := emit(spec.ProofStep{
		Rule:       spec.RuleNonNegComb,
		Indices:    orderedIdx,
		Weights:    orderedW,
		Conclusion: combC,
	})
	if !ok {
		return false, true
	}
	if _, ok := emit(spec.ProofStep{
		Rule:       spec.RuleConstEval,
		Indices:    []int{combIdx},
		Conclusion: spec.CFalse(),
	}); !ok {
		return false, true
	}
	return true, false
}

// ratWeightsToInt clears denominators of positive rational weights and reduces by GCD.
func ratWeightsToInt(wByFact map[int]*big.Rat, maxCoeffBits int) ([]int, []string, bool) {
	indices := make([]int, 0, len(wByFact))
	for idx, w := range wByFact {
		if w != nil && w.Sign() > 0 {
			indices = append(indices, idx)
		}
	}
	if len(indices) == 0 {
		return nil, nil, false
	}
	sort.Ints(indices)

	lcmDen := big.NewInt(1)
	for _, idx := range indices {
		den := wByFact[idx].Denom()
		g := new(big.Int).GCD(nil, nil, lcmDen, den)
		q := new(big.Int).Quo(den, g)
		lcmDen.Mul(lcmDen, q)
		if lcmDen.BitLen() > maxCoeffBits*2 {
			return nil, nil, false
		}
	}

	intW := make([]*big.Int, len(indices))
	gcdAll := new(big.Int)
	for i, idx := range indices {
		w := wByFact[idx]
		q := new(big.Int).Quo(lcmDen, w.Denom())
		iw := new(big.Int).Mul(w.Num(), q)
		if iw.Sign() <= 0 {
			return nil, nil, false
		}
		intW[i] = iw
		if i == 0 {
			gcdAll.Set(iw)
		} else {
			gcdAll.GCD(nil, nil, gcdAll, iw)
		}
	}

	outW := make([]string, len(indices))
	for i, iw := range intW {
		if gcdAll.Cmp(bigOne) > 0 {
			iw.Quo(iw, gcdAll)
		}
		if iw.BitLen() > maxCoeffBits {
			return nil, nil, false
		}
		outW[i] = iw.String()
	}
	return indices, outW, true
}

// orderNonNegComb orders (indices, weights) deterministically so that every partial sum
// in verify.go's left-to-right RuleNonNegComb replay stays within maxCoeffBits.
func orderNonNegComb(facts []spec.Constraint, indices []int, weights []string, maxCoeffBits int) ([]int, []string, spec.NatExpr, bool) {
	// Fast path: sorted fact-index order.
	sum := spec.NatConst(0)
	okFast := true
	bigW := make([]*big.Int, len(indices))
	diffs := make([]spec.NatExpr, len(indices))
	for i, idx := range indices {
		w, _ := new(big.Int).SetString(weights[i], 10)
		bigW[i] = w
		diffs[i] = facts[idx].Left.Sub(facts[idx].Right).Scale(w)
		if !diffs[i].CheckCoeffBits(maxCoeffBits) {
			return nil, nil, spec.NatExpr{}, false
		}
		sum = sum.Add(diffs[i])
		if !sum.CheckCoeffBits(maxCoeffBits) {
			okFast = false
		}
	}
	if okFast {
		return indices, weights, sum, true
	}

	// Fallback: greedy order minimizing max bit-length of running partial sum.
	used := make([]bool, len(indices))
	outIdx := make([]int, 0, len(indices))
	outW := make([]string, 0, len(indices))
	sum = spec.NatConst(0)
	for step := 0; step < len(indices); step++ {
		best := -1
		bestBits := maxCoeffBits + 1
		var bestSum spec.NatExpr
		for i := range indices {
			if used[i] {
				continue
			}
			cand := sum.Add(diffs[i])
			if !cand.CheckCoeffBits(maxCoeffBits) {
				continue
			}
			b := maxExprBits(cand)
			if best < 0 || b < bestBits {
				best = i
				bestBits = b
				bestSum = cand
			}
		}
		if best < 0 {
			return nil, nil, spec.NatExpr{}, false
		}
		used[best] = true
		outIdx = append(outIdx, indices[best])
		outW = append(outW, weights[best])
		sum = bestSum
	}
	return outIdx, outW, sum, true
}

func maxExprBits(e spec.NatExpr) int {
	b := 0
	if e.Const != nil {
		b = e.Const.BitLen()
	}
	for _, t := range e.Terms {
		if t.Coeff != nil && t.Coeff.BitLen() > b {
			b = t.Coeff.BitLen()
		}
	}
	return b
}

func addToMapRat(m map[int]*big.Rat, k int, v *big.Rat) {
	if v.Sign() == 0 {
		return
	}
	if cur, ok := m[k]; ok {
		cur.Add(cur, v)
		if cur.Sign() == 0 {
			delete(m, k)
		}
	} else {
		m[k] = new(big.Rat).Set(v)
	}
}

func mapToSortedRow(m map[int]*big.Rat) []simplexTerm {
	if len(m) == 0 {
		return nil
	}
	ids := make([]int, 0, len(m))
	for id, co := range m {
		if co.Sign() != 0 {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	row := make([]simplexTerm, len(ids))
	for i, id := range ids {
		row[i] = simplexTerm{varID: id, coeff: m[id]}
	}
	return row
}

func rowCoeff(row []simplexTerm, varID int) *big.Rat {
	i := sort.Search(len(row), func(i int) bool { return row[i].varID >= varID })
	if i < len(row) && row[i].varID == varID {
		return row[i].coeff
	}
	return nil
}

// substituteRow replaces varID in dst with scale * replacement, keeping sorted order.
func substituteRow(dst []simplexTerm, varID int, replacement []simplexTerm, scale *big.Rat) []simplexTerm {
	out := make([]simplexTerm, 0, len(dst)+len(replacement))
	i, j := 0, 0
	for i < len(dst) && j < len(replacement) {
		if dst[i].varID == varID {
			i++
			continue
		}
		dID := dst[i].varID
		rID := replacement[j].varID
		if dID < rID {
			out = append(out, dst[i])
			i++
		} else if rID < dID {
			co := new(big.Rat).Mul(scale, replacement[j].coeff)
			if co.Sign() != 0 {
				out = append(out, simplexTerm{varID: rID, coeff: co})
			}
			j++
		} else {
			co := new(big.Rat).Mul(scale, replacement[j].coeff)
			co.Add(co, dst[i].coeff)
			if co.Sign() != 0 {
				out = append(out, simplexTerm{varID: dID, coeff: co})
			}
			i++
			j++
		}
	}
	for i < len(dst) {
		if dst[i].varID != varID {
			out = append(out, dst[i])
		}
		i++
	}
	for j < len(replacement) {
		co := new(big.Rat).Mul(scale, replacement[j].coeff)
		if co.Sign() != 0 {
			out = append(out, simplexTerm{varID: replacement[j].varID, coeff: co})
		}
		j++
	}
	return out
}

func floorRatBig(r *big.Rat) *big.Int {
	return floorDivBig(r.Num(), r.Denom())
}

func ceilRatBig(r *big.Rat) *big.Int {
	fl := floorRatBig(r)
	if r.IsInt() {
		return fl
	}
	return new(big.Int).Add(fl, bigOne)
}

// =============================================================================
// Constraint Helpers & Basis Counterexample Extraction
// =============================================================================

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
			rest := diff.Sub(spec.NatVar(t.Var))
			return t.Var, rest.Scale(big.NewInt(-1)), true
		}
		if t.Coeff.Cmp(big.NewInt(-1)) == 0 {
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
	diff := c.Left.Sub(c.Right)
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
			ub := new(big.Int).Neg(cv)
			if ub.IsInt64() {
				u := ub.Int64()
				if !hasHi || u < hi {
					hi, hiIdx, hasHi = u, i, true
				}
			}
		} else if co.Cmp(big.NewInt(-1)) == 0 {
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

// extractBasisCounterexample derives a concrete non-negative integer witness
// directly from the rational Simplex basis model (handling rounding and small
// single-variable shifts for ConMod alignment).
func extractBasisCounterexample(all []spec.Constraint, vars []string, ratModel map[string]*big.Rat) (string, bool) {
	if len(vars) == 0 {
		if evalAllConstraints(all, nil) {
			return "ground", true
		}
		return "", false
	}
	if len(ratModel) == 0 {
		return "", false
	}

	// Build base rounded integer assignment from the Simplex basis model.
	base := make(map[string]*big.Int, len(vars))
	for _, v := range vars {
		if r, ok := ratModel[v]; ok && r != nil {
			fl := floorRatBig(r)
			if fl.Sign() < 0 {
				fl = new(big.Int)
			}
			base[v] = fl
		} else {
			base[v] = new(big.Int)
		}
	}
	if evalAllConstraints(all, base) {
		return FormatWitness(base), true
	}

	// Try rounding fractional variables up (or small integer shifts along each basis coordinate
	// to satisfy ConMod constraints without Cartesian product brute-force search).
	env := make(map[string]*big.Int, len(vars))
	for k, v := range base {
		env[k] = new(big.Int).Set(v)
	}
	for _, v := range vars {
		orig := new(big.Int).Set(env[v])
		for delta := int64(1); delta <= 16; delta++ {
			cand := new(big.Int).Add(orig, big.NewInt(delta))
			env[v] = cand
			if evalAllConstraints(all, env) {
				return FormatWitness(env), true
			}
		}
		if orig.Sign() > 0 {
			cand := new(big.Int).Sub(orig, bigOne)
			env[v] = cand
			if evalAllConstraints(all, env) {
				return FormatWitness(env), true
			}
		}
		env[v] = orig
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

func evalNatRat(e spec.NatExpr, env map[string]*big.Rat) *big.Rat {
	res := new(big.Rat)
	if e.Const != nil {
		res.SetInt(e.Const)
	}
	for _, t := range e.Terms {
		v := env[t.Var]
		if v == nil {
			continue
		}
		term := new(big.Rat).Mul(new(big.Rat).SetInt(t.Coeff), v)
		res.Add(res, term)
	}
	return res
}

func evalConstraintRat(c spec.Constraint, env map[string]*big.Rat) bool {
	switch c.Tag {
	case spec.ConTrue:
		return true
	case spec.ConFalse:
		return false
	case spec.ConLeq:
		return evalNatRat(c.Left, env).Cmp(evalNatRat(c.Right, env)) <= 0
	case spec.ConEq:
		return evalNatRat(c.Left, env).Cmp(evalNatRat(c.Right, env)) == 0
	case spec.ConNeq:
		return evalNatRat(c.Left, env).Cmp(evalNatRat(c.Right, env)) != 0
	case spec.ConMod:
		if c.Mod <= 0 {
			return false
		}
		v := evalNatRat(c.Left, env)
		if !v.IsInt() {
			return false
		}
		r := new(big.Int).Mod(v.Num(), big.NewInt(c.Mod))
		return r.Int64() == normRem(c.Rem, c.Mod)
	case spec.ConAnd:
		for _, ch := range c.Children {
			if !evalConstraintRat(ch, env) {
				return false
			}
		}
		return true
	case spec.ConOr:
		for _, ch := range c.Children {
			if evalConstraintRat(ch, env) {
				return true
			}
		}
		return false
	case spec.ConNot:
		if len(c.Children) == 1 {
			return !evalConstraintRat(c.Children[0], env)
		}
		return false
	default:
		return false
	}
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
