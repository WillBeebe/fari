package core

import (
	"fmt"
	"math/big"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// replayable ProofCert on success, and returns its ID.
func (c *checker) proveConstraint(premises []spec.Constraint, goal spec.Constraint, span spec.Span) (string, bool, *spec.Diag) {
	if len(premises) > c.prof.MaxConstraintsPerBody {
		return "", false, spec.NewDiag(
			spec.ErrLimit,
			span,
			"constraint count %d exceeds profile cap %d",
			len(premises), c.prof.MaxConstraintsPerBody,
		)
	}
	if c.deps.Bounds != nil {
		cert, proved, diag := c.deps.Bounds.Prove(premises, goal, c.prof, span)
		if !proved {
			if diag == nil {
				diag = spec.NewDiag(spec.ErrBound, span, "cannot prove constraint %s", goal).
					WithConstraint(goal.String())
			}
			return "", false, diag
		}
		id := c.registerProof(cert, premises, goal)
		return id, true, nil
	}
	// Minimal fallback if Bounds prover is nil (e.g. partial unit setup).
	if evalConstConstraint(goal) {
		cert := spec.ProofCert{
			Premises: append([]spec.Constraint(nil), premises...),
			Goal:     goal,
			Steps: []spec.ProofStep{
				{Rule: spec.RuleConstEval, Conclusion: goal},
			},
			StepCount: 1,
		}
		id := c.registerProof(cert, premises, goal)
		return id, true, nil
	}
	return "", false, spec.NewDiag(spec.ErrBound, span, "cannot prove constraint %s (no bound prover)", goal).
		WithConstraint(goal.String())
}

func (c *checker) registerProof(cert spec.ProofCert, premises []spec.Constraint, goal spec.Constraint) string {
	if cert.ID == "" {
		c.nextProof++
		cert.ID = fmt.Sprintf("proof#%d", c.nextProof)
	} else if _, exists := c.proofByID[cert.ID]; exists {
		c.nextProof++
		cert.ID = fmt.Sprintf("%s#%d", cert.ID, c.nextProof)
	}
	if len(cert.Premises) == 0 && len(premises) > 0 {
		cert.Premises = append([]spec.Constraint(nil), premises...)
	}
	if cert.Goal.Tag == 0 && goal.Tag != 0 {
		cert.Goal = goal
	}
	if cert.PremiseDigest == "" {
		if d, err := spec.ComputePremiseDigest(cert.Premises, cert.Goal); err == nil {
			cert.PremiseDigest = d
		}
	}
	c.proofs = append(c.proofs, cert)
	c.proofByID[cert.ID] = cert
	return cert.ID
}

func evalConstConstraint(con spec.Constraint) bool {
	switch con.Tag {
	case spec.ConTrue:
		return true
	case spec.ConFalse:
		return false
	case spec.ConLeq:
		diff := con.Right.Sub(con.Left)
		if v, ok := diff.IsConst(); ok {
			return v.Sign() >= 0
		}
	case spec.ConEq:
		return con.Left.Equal(con.Right)
	case spec.ConNeq:
		diff := con.Left.Sub(con.Right)
		if v, ok := diff.IsConst(); ok {
			return v.Sign() != 0
		}
	case spec.ConMod:
		if con.Mod <= 0 {
			return false
		}
		if v, ok := con.Left.IsConst(); ok {
			modBig := big.NewInt(con.Mod)
			rem := new(big.Int).Mod(v, modBig)
			want := new(big.Int).Mod(big.NewInt(con.Rem), modBig)
			return rem.Cmp(want) == 0
		}
	}
	return false
}

func (c *checker) isHullNatMeta(name string) bool {
	if !isMetaName(name) {
		return false
	}
	if h := c.aux().natHulls[name]; h != nil {
		return !h.pinned
	}
	_, solved := c.natMetaSol[name]
	return !solved
}

func (c *checker) isHullLabelMeta(name string) bool {
	if !isMetaName(name) {
		return false
	}
	if h := c.aux().labelHulls[name]; h != nil {
		return !h.pinned
	}
	_, solved := c.lblMetaSol[name]
	return !solved
}

// constrainLabelFlow solves subLbl <= supLbl (reader set shrinking), computing
// the covariant reader-set Meet hull when a label meta appears in multiple
// subtyping constraints and checking compatibility with any upper sink bounds.
func (c *checker) constrainLabelFlow(subLbl, supLbl spec.Label, subStr, supStr string, span spec.Span) (bool, *spec.Diag) {
	if subLbl.Equal(supLbl) {
		return false, nil
	}
	a := c.aux()
	// Follow meta-to-meta links without collapsing active hull metas.
	for iter := 0; iter < 16 && supLbl.Kind == spec.LabelVar && isMetaName(supLbl.Var) && !c.isHullLabelMeta(supLbl.Var); iter++ {
		sol, ok := c.lblMetaSol[supLbl.Var]
		if !ok {
			break
		}
		supLbl = sol
	}
	for iter := 0; iter < 16 && subLbl.Kind == spec.LabelVar && isMetaName(subLbl.Var) && !c.isHullLabelMeta(subLbl.Var); iter++ {
		sol, ok := c.lblMetaSol[subLbl.Var]
		if !ok {
			break
		}
		subLbl = sol
	}
	if subLbl.Equal(supLbl) {
		return false, nil
	}

	if supLbl.Kind == spec.LabelVar && c.isHullLabelMeta(supLbl.Var) {
		mv := supLbl.Var
		if d := c.pinLabelHullsIn(subLbl, mv, span); d != nil {
			return false, d
		}
		subVal := c.resolveLabel(subLbl)
		if subVal.Kind == spec.LabelVar && subVal.Var == mv {
			return false, nil
		}
		lvl := c.namedMetaLevel(mv)
		if d := c.checkLabelSkolemEscape(lvl, subVal, span); d != nil {
			return false, d
		}
		if subVal.Kind == spec.LabelVar && isMetaName(subVal.Var) {
			c.lowerNamedMetaLevel(subVal.Var, lvl)
		}
		h := a.labelHulls[mv]
		if h == nil {
			h = &labelHullState{}
			a.labelHulls[mv] = h
		}
		nextSub := subVal
		if h.hasSub {
			if d := c.pinLabelHullsIn(h.sub, mv, span); d != nil {
				return false, d
			}
			nextSub = c.resolveLabel(h.sub).Meet(subVal)
		}
		if h.hasSup {
			if d := c.pinLabelHullsIn(h.sup, mv, span); d != nil {
				return false, d
			}
			supBound := c.resolveLabel(h.sup)
			if !nextSub.FlowsTo(supBound) {
				return false, spec.NewDiag(
					spec.ErrFlow,
					span,
					"information flow violation: cannot widen reader set from %s to %s",
					nextSub, supBound,
				).WithExpectedInferred(supStr, subStr)
			}
		}
		h.hasSub = true
		h.sub = nextSub
		c.lblMetaSol[mv] = nextSub
		return !subVal.Equal(nextSub), nil
	}

	if subLbl.Kind == spec.LabelVar && c.isHullLabelMeta(subLbl.Var) {
		mv := subLbl.Var
		if d := c.pinLabelHullsIn(supLbl, mv, span); d != nil {
			return false, d
		}
		supVal := c.resolveLabel(supLbl)
		if supVal.Kind == spec.LabelVar && supVal.Var == mv {
			return false, nil
		}
		lvl := c.namedMetaLevel(mv)
		if d := c.checkLabelSkolemEscape(lvl, supVal, span); d != nil {
			return false, d
		}
		if supVal.Kind == spec.LabelVar && isMetaName(supVal.Var) {
			c.lowerNamedMetaLevel(supVal.Var, lvl)
		}
		h := a.labelHulls[mv]
		if h == nil {
			h = &labelHullState{}
			a.labelHulls[mv] = h
		}
		nextSup := supVal
		if h.hasSup {
			if d := c.pinLabelHullsIn(h.sup, mv, span); d != nil {
				return false, d
			}
			nextSup = unionSinkLabels(c.resolveLabel(h.sup), supVal)
		}
		if h.hasSub {
			if d := c.pinLabelHullsIn(h.sub, mv, span); d != nil {
				return false, d
			}
			subBound := c.resolveLabel(h.sub)
			if !subBound.FlowsTo(nextSup) {
				return false, spec.NewDiag(
					spec.ErrFlow,
					span,
					"information flow violation: cannot widen reader set from %s to %s",
					subBound, nextSup,
				).WithExpectedInferred(supStr, subStr)
			}
		}
		h.hasSup = true
		h.sup = nextSup
		if !h.hasSub {
			c.lblMetaSol[mv] = nextSup
		}
		cur := c.resolveLabel(spec.VarLabel(mv))
		return !cur.Equal(supVal), nil
	}

	if d := c.pinLabelHullsIn(subLbl, "", span); d != nil {
		return false, d
	}
	if d := c.pinLabelHullsIn(supLbl, "", span); d != nil {
		return false, d
	}
	subLbl = c.resolveLabel(subLbl)
	supLbl = c.resolveLabel(supLbl)
	if !subLbl.FlowsTo(supLbl) {
		return false, spec.NewDiag(
			spec.ErrFlow,
			span,
			"information flow violation: cannot widen reader set from %s to %s",
			subLbl, supLbl,
		).WithExpectedInferred(supStr, subStr)
	}
	return !subLbl.Equal(supLbl), nil
}

func (c *checker) natOrderedLeq(a, b spec.NatExpr, facts []spec.Constraint, span spec.Span) (bool, string) {
	if a.Equal(b) {
		return true, ""
	}
	if evalConstConstraint(spec.CLeq(a, b)) {
		return true, ""
	}
	if c.deps.Bounds != nil {
		cert, proved, _ := c.deps.Bounds.Prove(facts, spec.CLeq(a, b), c.prof, span)
		if proved {
			return true, c.registerProof(cert, facts, spec.CLeq(a, b))
		}
	}
	return false, ""
}

// constrainNatLeq solves lhs <= rhs, performing covariant/contravariant Nat
// interval hull solving when either side is a hull-flexible Nat meta.
func (c *checker) constrainNatLeq(lhs, rhs spec.NatExpr, k *staticEnv, facts []spec.Constraint, span spec.Span) (bool, []string, *spec.Diag) {
	if lhs.Equal(rhs) {
		return false, nil, nil
	}
	a := c.aux()
	// Case 1: rhs is a hull-flexible Nat meta (?hi): lower-bound hull max(lo_i) <= ?hi.
	if mv, ok := singleNatMeta(rhs); ok && c.isHullNatMeta(mv) && !natMentions(lhs, mv) {
		if d := c.pinNatHullsIn(lhs, mv, k, facts, span); d != nil {
			return false, nil, d
		}
		lhsVal := c.resolveNat(lhs, k)
		if lmv, lok := singleNatMeta(lhsVal); lok && lmv == mv {
			return false, nil, nil
		}
		if natMentions(lhsVal, mv) {
			return false, nil, spec.NewDiag(spec.ErrBound, span, "cyclic Nat bound %s <= %s", lhsVal, mv)
		}
		lvl := c.namedMetaLevel(mv)
		if d := c.checkNatSkolemEscape(lvl, lhsVal, span); d != nil {
			return false, nil, d
		}
		c.lowerNatMetas(lhsVal, lvl)
		h := a.natHulls[mv]
		if h == nil {
			h = &natHullState{}
			a.natHulls[mv] = h
		}
		var pids []string
		nextLower := lhsVal
		if h.hasLower {
			if d := c.pinNatHullsIn(h.lower, mv, k, facts, span); d != nil {
				return false, nil, d
			}
			curLo := c.resolveNat(h.lower, k)
			if curLo.Equal(lhsVal) {
				nextLower = curLo
			} else if ok1, pid := c.natOrderedLeq(curLo, lhsVal, facts, span); ok1 {
				nextLower = lhsVal
				if pid != "" {
					pids = append(pids, pid)
				}
			} else if ok2, pid := c.natOrderedLeq(lhsVal, curLo, facts, span); ok2 {
				nextLower = curLo
				if pid != "" {
					pids = append(pids, pid)
				}
			} else {
				return false, nil, spec.NewDiag(spec.ErrBound, span, "cannot form affine upper hull of %s and %s for %s", curLo, lhsVal, mv)
			}
		}
		if h.hasUpper {
			if d := c.pinNatHullsIn(h.upper, mv, k, facts, span); d != nil {
				return false, nil, d
			}
			curHi := c.resolveNat(h.upper, k)
			if !nextLower.Equal(curHi) {
				pid, okP, diag := c.proveConstraint(facts, spec.CLeq(nextLower, curHi), span)
				if !okP {
					return false, nil, diag
				}
				pids = append(pids, pid)
			}
		}
		h.hasLower = true
		h.lower = nextLower
		c.natMetaSol[mv] = nextLower
		return !lhsVal.Equal(nextLower), pids, nil
	}

	// Case 2: lhs is a hull-flexible Nat meta (?lo): upper-bound hull ?lo <= min(hi_j).
	if mv, ok := singleNatMeta(lhs); ok && c.isHullNatMeta(mv) && !natMentions(rhs, mv) {
		if d := c.pinNatHullsIn(rhs, mv, k, facts, span); d != nil {
			return false, nil, d
		}
		rhsVal := c.resolveNat(rhs, k)
		if rmv, rok := singleNatMeta(rhsVal); rok && rmv == mv {
			return false, nil, nil
		}
		if natMentions(rhsVal, mv) {
			return false, nil, spec.NewDiag(spec.ErrBound, span, "cyclic Nat bound %s <= %s", mv, rhsVal)
		}
		lvl := c.namedMetaLevel(mv)
		if d := c.checkNatSkolemEscape(lvl, rhsVal, span); d != nil {
			return false, nil, d
		}
		c.lowerNatMetas(rhsVal, lvl)
		h := a.natHulls[mv]
		if h == nil {
			h = &natHullState{}
			a.natHulls[mv] = h
		}
		var pids []string
		nextUpper := rhsVal
		if h.hasUpper {
			if d := c.pinNatHullsIn(h.upper, mv, k, facts, span); d != nil {
				return false, nil, d
			}
			curHi := c.resolveNat(h.upper, k)
			if curHi.Equal(rhsVal) {
				nextUpper = curHi
			} else if ok1, pid := c.natOrderedLeq(rhsVal, curHi, facts, span); ok1 {
				nextUpper = rhsVal
				if pid != "" {
					pids = append(pids, pid)
				}
			} else if ok2, pid := c.natOrderedLeq(curHi, rhsVal, facts, span); ok2 {
				nextUpper = curHi
				if pid != "" {
					pids = append(pids, pid)
				}
			} else {
				// Fall back conservatively to 0 for lower-bound interval hull if non-comparable.
				nextUpper = spec.NatConst(0)
			}
		}
		if h.hasLower {
			if d := c.pinNatHullsIn(h.lower, mv, k, facts, span); d != nil {
				return false, nil, d
			}
			curLo := c.resolveNat(h.lower, k)
			if !curLo.Equal(nextUpper) {
				pid, okP, diag := c.proveConstraint(facts, spec.CLeq(curLo, nextUpper), span)
				if !okP {
					return false, nil, diag
				}
				pids = append(pids, pid)
			}
		}
		h.hasUpper = true
		h.upper = nextUpper
		if !h.hasLower {
			c.natMetaSol[mv] = nextUpper
		}
		cur := c.natMetaSol[mv]
		return !cur.Equal(rhsVal), pids, nil
	}

	// Pin any unpinned hull metas consumed into compound or non-hull bounds so
	// subsequent subtyping constraints cannot move them and invalidate this proof.
	if d := c.pinNatHullsIn(lhs, "", k, facts, span); d != nil {
		return false, nil, d
	}
	if d := c.pinNatHullsIn(rhs, "", k, facts, span); d != nil {
		return false, nil, d
	}
	l := c.resolveNat(lhs, k)
	r := c.resolveNat(rhs, k)
	if l.Equal(r) {
		return false, nil, nil
	}
	pid, okP, diag := c.proveConstraint(facts, spec.CLeq(l, r), span)
	if !okP {
		return false, nil, diag
	}
	return true, []string{pid}, nil
}

// isSubtype implements ONLY the Chapter 02 implicit safe subtyping rules:
//   - Reflexivity & transitivity
//   - Never <= T
//   - Interval widening within one dimension (Dim mismatch -> F4-UNIT; bound failure -> F4-BOUND)
//   - Glyph<16> <= Glyph<64> <= Token
//   - Seq<A,L,H> <= Seq<B,I,J> when I<=L<=H<=J and A <= B pointwise
//   - Bytes/Ascii/Utf8 interval widening within the same BytesKind
//   - Covariant Tuple, Option, Result
//   - Reader set shrinking on TLabeled (widening -> F4-FLOW)
//   - Invariant user nominals/GADTs, refs, fns, scopes, codecs, rights, states
//   - No implicit record width conversion
func (c *checker) isSubtype(sub, sup spec.Type, k *staticEnv, facts []spec.Constraint, span spec.Span) (bool, []string, *spec.Diag) {
	sub = c.derefHead(sub, k)
	sup = c.derefHead(sup, k)
	if sub == nil || sup == nil {
		return false, nil, nil
	}

	// Unwrap labels and check reader set shrinking with covariant hull solving (T04-11).
	subInner, subLbl := spec.UnwrapLabel(sub)
	supInner, supLbl := spec.UnwrapLabel(sup)
	labelCoerced, lblDiag := c.constrainLabelFlow(subLbl, supLbl, sub.String(), sup.String(), span)
	if lblDiag != nil {
		return false, nil, lblDiag
	}

	subInner = c.derefHead(subInner, k)
	supInner = c.derefHead(supInner, k)

	// Reject passing offline DecodedEvent or SimulatedReceipt as a live receipt (T06-15).
	if _, isDec := subInner.(*spec.TDecodedEvent); isDec {
		if isLiveReceiptTarget(supInner) {
			return false, nil, spec.NewDiag(
				spec.ErrAuth,
				span,
				"decoded recorded event %s cannot be passed as live receipt %s",
				subInner, supInner,
			)
		}
	}
	if _, isSim := subInner.(*spec.TSimulatedReceipt); isSim {
		if isLiveReceiptTarget(supInner) {
			return false, nil, spec.NewDiag(
				spec.ErrAuth,
				span,
				"simulated receipt %s cannot be passed as live receipt %s",
				subInner, supInner,
			)
		}
	}

	// Reflexivity (pointer identity or resolved structural equality when no hull metas are active).
	if subInner == supInner {
		return labelCoerced, nil, nil
	}

	// Meta variables: solve directly (with occurs + Data checks).
	if m, ok := subInner.(*spec.TMeta); ok {
		if d := c.solveMeta(m, supInner, k, span); d != nil {
			return false, nil, d
		}
		return labelCoerced, nil, nil
	}
	if m, ok := supInner.(*spec.TMeta); ok {
		if d := c.solveMeta(m, subInner, k, span); d != nil {
			return false, nil, d
		}
		return labelCoerced, nil, nil
	}

	// Never <= T on an unreachable normal path.
	if p, ok := subInner.(*spec.TPrim); ok && p.Kind == spec.PrimNever {
		return true, nil, nil
	}

	// Glyph<16> <= Glyph<64> <= Token.
	if ps, ok := subInner.(*spec.TPrim); ok {
		if pt, ok2 := supInner.(*spec.TPrim); ok2 {
			if ps.Kind == spec.PrimGlyph && pt.Kind == spec.PrimGlyph && ps.Alphabet <= pt.Alphabet {
				return ps.Alphabet != pt.Alphabet || labelCoerced, nil, nil
			}
			if ps.Kind == spec.PrimGlyph && pt.Kind == spec.PrimToken {
				return true, nil, nil
			}
		}
	}

	// Quantity<U, L, H> <= Quantity<U, I, J> within one dimension.
	if qs, ok := subInner.(*spec.TQuantity); ok {
		// Checking a plain Quantity against Fin<N>: requires H + 1 <= N (T03-07).
		if fin, okFin := supInner.(*spec.TFin); okFin {
			if !c.resolveDim(qs.Dim).IsOne() {
				return false, nil, spec.NewDiag(spec.ErrUnit, span, "Fin index must be dimensionless, got %s", qs.Dim)
			}
			_, pids, diag := c.constrainNatLeq(qs.High.Add(spec.NatConst(1)), fin.N, k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			return true, pids, nil
		}
		if qt, ok2 := supInner.(*spec.TQuantity); ok2 {
			if d := c.unifyDim(qs.Dim, qt.Dim, span); d != nil {
				return false, nil, d
			}
			loC, loPids, diag := c.constrainNatLeq(qt.Low, qs.Low, k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			hiC, hiPids, diag := c.constrainNatLeq(qs.High, qt.High, k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			pids := append(loPids, hiPids...)
			return loC || hiC || labelCoerced || !c.resolveNat(qs.Low, k).Equal(c.resolveNat(qt.Low, k)) || !c.resolveNat(qs.High, k).Equal(c.resolveNat(qt.High, k)), pids, nil
		}
	}

	// Fin<N> <= Quantity<One, L, H> when L <= 0 and N <= H + 1 (optional read as plain range).
	if fs, ok := subInner.(*spec.TFin); ok {
		if ft, ok2 := supInner.(*spec.TFin); ok2 {
			if d := c.unifyNat(fs.N, ft.N, k, facts, span); d != nil {
				return false, nil, d
			}
			return labelCoerced, nil, nil
		}
		if qt, ok2 := supInner.(*spec.TQuantity); ok2 {
			if d := c.unifyDim(spec.DimOne(), qt.Dim, span); d != nil {
				return false, nil, d
			}
			_, loPids, diag := c.constrainNatLeq(qt.Low, spec.NatConst(0), k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			_, hiPids, diag := c.constrainNatLeq(fs.N, qt.High.Add(spec.NatConst(1)), k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			pids := append(loPids, hiPids...)
			return true, pids, nil
		}
	}

	// Seq<A, L, H> <= Seq<B, I, J> when I <= L <= H <= J and A <= B pointwise.
	if ss, ok := subInner.(*spec.TSeq); ok {
		if st, ok2 := supInner.(*spec.TSeq); ok2 {
			elemCoerce, elemPids, d := c.isSubtype(ss.Elem, st.Elem, k, facts, span)
			if d != nil {
				return false, nil, d
			}
			// Ensure pointwise conversion does not change use discipline or violate Data.
			if !c.typeSatisfiesPredicate(c.resolveType(ss.Elem, k), spec.PredData) {
				return false, nil, spec.NewDiag(spec.ErrKind, span, "Seq element type %s fails Data", ss.Elem)
			}
			loC, loPids, diag := c.constrainNatLeq(st.Low, ss.Low, k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			hiC, hiPids, diag := c.constrainNatLeq(ss.High, st.High, k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			pids := append([]string(nil), elemPids...)
			pids = append(pids, loPids...)
			pids = append(pids, hiPids...)
			return elemCoerce || loC || hiC || labelCoerced, pids, nil
		}
	}

	// Bytes / Ascii / Utf8 interval widening within the same BytesKind.
	if bs, ok := subInner.(*spec.TBytes); ok {
		if bt, ok2 := supInner.(*spec.TBytes); ok2 {
			if bs.Kind != bt.Kind {
				return false, nil, spec.NewDiag(
					spec.ErrType,
					span,
					"byte family mismatch: %s cannot implicitly convert to %s",
					bs, bt,
				).WithExpectedInferred(bt.String(), bs.String())
			}
			loC, loPids, diag := c.constrainNatLeq(bt.Low, bs.Low, k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			hiC, hiPids, diag := c.constrainNatLeq(bs.High, bt.High, k, facts, span)
			if diag != nil {
				return false, nil, diag
			}
			pids := append(loPids, hiPids...)
			return loC || hiC || labelCoerced || !c.resolveNat(bs.Low, k).Equal(c.resolveNat(bt.Low, k)) || !c.resolveNat(bs.High, k).Equal(c.resolveNat(bt.High, k)), pids, nil
		}
	}

	// Covariant Tuple.
	if ts, ok := subInner.(*spec.TTuple); ok {
		if tt, ok2 := supInner.(*spec.TTuple); ok2 && len(ts.Elems) == len(tt.Elems) {
			coerced := labelCoerced
			var pids []string
			for i := range ts.Elems {
				ec, ep, d := c.isSubtype(ts.Elems[i], tt.Elems[i], k, facts, span)
				if d != nil {
					return false, nil, d
				}
				coerced = coerced || ec
				pids = append(pids, ep...)
			}
			return coerced, pids, nil
		}
	}

	// Covariant Option.
	if os, ok := subInner.(*spec.TOption); ok {
		if ot, ok2 := supInner.(*spec.TOption); ok2 {
			ec, ep, d := c.isSubtype(os.Elem, ot.Elem, k, facts, span)
			if d != nil {
				return false, nil, d
			}
			return ec || labelCoerced, ep, nil
		}
	}

	// Covariant Result.
	if rs, ok := subInner.(*spec.TResult); ok {
		if rt, ok2 := supInner.(*spec.TResult); ok2 {
			oc, op, d := c.isSubtype(rs.Ok, rt.Ok, k, facts, span)
			if d != nil {
				return false, nil, d
			}
			ec, ep, d := c.isSubtype(rs.Err, rt.Err, k, facts, span)
			if d != nil {
				return false, nil, d
			}
			return oc || ec || labelCoerced, append(op, ep...), nil
		}
	}

	// Everything else (user nominals, GADTs, records, functions, scopes, codecs, rights, states)
	// is strictly invariant and checked by exact unification.
	if d := c.unify(subInner, supInner, k, facts, span); d != nil {
		return false, nil, d
	}
	return labelCoerced, nil, nil
}

func isLiveReceiptTarget(t spec.Type) bool {
	switch x := t.(type) {
	case *spec.TRef, *spec.TReply:
		return true
	case *spec.TNominal:
		return x.ID.Name == "VerifiedEvent"
	}
	return false
}

// joinTypes computes the least safe hull of two branch result types when no
// expected type is supplied (Chapter 02).
func (c *checker) joinTypes(a, b spec.Type, k *staticEnv, facts []spec.Constraint, span spec.Span) (spec.Type, *spec.Diag) {
	// Pin any unpinned Nat/Label hull metas before resolveType/resolveLabel bakes
	// their provisional values into the joined result type.
	if d := c.pinHullsInType(a, k, facts, span); d != nil {
		return nil, d
	}
	if d := c.pinHullsInType(b, k, facts, span); d != nil {
		return nil, d
	}
	a = c.resolveType(a, k)
	b = c.resolveType(b, k)
	if a == nil {
		return b, nil
	}
	if b == nil {
		return a, nil
	}
	aIn, aLbl := spec.UnwrapLabel(a)
	bIn, bLbl := spec.UnwrapLabel(b)
	joinedLbl := c.resolveLabel(aLbl).Meet(c.resolveLabel(bLbl))

	// Never joins with anything.
	if pa, ok := aIn.(*spec.TPrim); ok && pa.Kind == spec.PrimNever {
		return spec.WrapLabel(bIn, joinedLbl), nil
	}
	if pb, ok := bIn.(*spec.TPrim); ok && pb.Kind == spec.PrimNever {
		return spec.WrapLabel(aIn, joinedLbl), nil
	}

	if spec.EqualType(aIn, bIn) {
		return spec.WrapLabel(aIn, joinedLbl), nil
	}

	// Glyph / Token hull.
	if pa, ok := aIn.(*spec.TPrim); ok {
		if pb, ok2 := bIn.(*spec.TPrim); ok2 {
			if (pa.Kind == spec.PrimGlyph || pa.Kind == spec.PrimToken) &&
				(pb.Kind == spec.PrimGlyph || pb.Kind == spec.PrimToken) {
				if pa.Kind == spec.PrimToken || pb.Kind == spec.PrimToken {
					return spec.WrapLabel(&spec.TPrim{Kind: spec.PrimToken}, joinedLbl), nil
				}
				alp := pa.Alphabet
				if pb.Alphabet > alp {
					alp = pb.Alphabet
				}
				return spec.WrapLabel(&spec.TPrim{Kind: spec.PrimGlyph, Alphabet: alp}, joinedLbl), nil
			}
		}
	}

	// Quantity interval hull within one dimension.
	if qa, ok := aIn.(*spec.TQuantity); ok {
		if qb, ok2 := bIn.(*spec.TQuantity); ok2 {
			if d := c.unifyDim(qa.Dim, qb.Dim, span); d != nil {
				return nil, d
			}
			lo, hi, okHull := c.intervalHullWithFacts(qa.Low, qa.High, qb.Low, qb.High, k, facts, span)
			if okHull {
				return spec.WrapLabel(&spec.TQuantity{Dim: c.resolveDim(qa.Dim), Low: lo, High: hi}, joinedLbl), nil
			}
		}
	}

	// Seq hull.
	if sa, ok := aIn.(*spec.TSeq); ok {
		if sb, ok2 := bIn.(*spec.TSeq); ok2 {
			el, d := c.joinTypes(sa.Elem, sb.Elem, k, facts, span)
			if d != nil {
				return nil, d
			}
			lo, hi, okHull := c.intervalHullWithFacts(sa.Low, sa.High, sb.Low, sb.High, k, facts, span)
			if okHull {
				return spec.WrapLabel(&spec.TSeq{Elem: el, Low: lo, High: hi}, joinedLbl), nil
			}
		}
	}

	// Bytes hull within same BytesKind.
	if ba, ok := aIn.(*spec.TBytes); ok {
		if bb, ok2 := bIn.(*spec.TBytes); ok2 && ba.Kind == bb.Kind {
			lo, hi, okHull := c.intervalHullWithFacts(ba.Low, ba.High, bb.Low, bb.High, k, facts, span)
			if okHull {
				return spec.WrapLabel(&spec.TBytes{Kind: ba.Kind, Low: lo, High: hi}, joinedLbl), nil
			}
		}
	}

	// Option hull.
	if oa, ok := aIn.(*spec.TOption); ok {
		if ob, ok2 := bIn.(*spec.TOption); ok2 {
			el, d := c.joinTypes(oa.Elem, ob.Elem, k, facts, span)
			if d != nil {
				return nil, d
			}
			return spec.WrapLabel(&spec.TOption{Elem: el}, joinedLbl), nil
		}
	}

	// Result hull.
	if ra, ok := aIn.(*spec.TResult); ok {
		if rb, ok2 := bIn.(*spec.TResult); ok2 {
			okT, d := c.joinTypes(ra.Ok, rb.Ok, k, facts, span)
			if d != nil {
				return nil, d
			}
			errT, d := c.joinTypes(ra.Err, rb.Err, k, facts, span)
			if d != nil {
				return nil, d
			}
			return spec.WrapLabel(&spec.TResult{Ok: okT, Err: errT}, joinedLbl), nil
		}
	}

	// Tuple hull.
	if ta, ok := aIn.(*spec.TTuple); ok {
		if tb, ok2 := bIn.(*spec.TTuple); ok2 && len(ta.Elems) == len(tb.Elems) {
			elems := make([]spec.Type, len(ta.Elems))
			for i := range ta.Elems {
				el, d := c.joinTypes(ta.Elems[i], tb.Elems[i], k, facts, span)
				if d != nil {
					return nil, d
				}
				elems[i] = el
			}
			return spec.WrapLabel(&spec.TTuple{Elems: elems}, joinedLbl), nil
		}
	}

	// TFn join: same params/ret/once, combine ControlSummary!
	if fa, ok := aIn.(*spec.TFn); ok {
		if fb, ok2 := bIn.(*spec.TFn); ok2 {
			if d := c.unify(fa, fb, k, facts, span); d != nil {
				return nil, d
			}
			merged := *fa
			merged.Control = mergeControlSummaries(fa.Control, fb.Control)
			return spec.WrapLabel(&merged, joinedLbl), nil
		}
	}

	// Fallback: try exact unification.
	if d := c.unify(aIn, bIn, k, facts, span); d != nil {
		return nil, d
	}
	return spec.WrapLabel(c.resolveType(aIn, k), joinedLbl), nil
}

func (c *checker) intervalHullWithFacts(lo1, hi1, lo2, hi2 spec.NatExpr, k *staticEnv, facts []spec.Constraint, span spec.Span) (spec.NatExpr, spec.NatExpr, bool) {
	lo1 = c.resolveNat(lo1, k)
	hi1 = c.resolveNat(hi1, k)
	lo2 = c.resolveNat(lo2, k)
	hi2 = c.resolveNat(hi2, k)
	if lo, hi, ok := intervalHull(lo1, hi1, lo2, hi2); ok {
		return lo, hi, true
	}
	var lo, hi spec.NatExpr
	if lo1.Equal(lo2) {
		lo = lo1
	} else if ok, _ := c.natOrderedLeq(lo1, lo2, facts, span); ok {
		lo = lo1
	} else if ok, _ := c.natOrderedLeq(lo2, lo1, facts, span); ok {
		lo = lo2
	} else {
		lo = spec.NatConst(0)
	}
	if hi1.Equal(hi2) {
		hi = hi1
	} else if ok, _ := c.natOrderedLeq(hi2, hi1, facts, span); ok {
		hi = hi1
	} else if ok, _ := c.natOrderedLeq(hi1, hi2, facts, span); ok {
		hi = hi2
	} else {
		return spec.NatExpr{}, spec.NatExpr{}, false
	}
	return lo, hi, true
}

func intervalHull(lo1, hi1, lo2, hi2 spec.NatExpr) (spec.NatExpr, spec.NatExpr, bool) {
	var lo, hi spec.NatExpr
	if lo1.Equal(lo2) {
		lo = lo1
	} else if v1, ok1 := lo1.IsConst(); ok1 {
		if v2, ok2 := lo2.IsConst(); ok2 {
			if v1.Cmp(v2) <= 0 {
				lo = lo1
			} else {
				lo = lo2
			}
		} else {
			lo = spec.NatConst(0)
		}
	} else {
		lo = spec.NatConst(0)
	}
	if hi1.Equal(hi2) {
		hi = hi1
	} else if v1, ok1 := hi1.IsConst(); ok1 {
		if v2, ok2 := hi2.IsConst(); ok2 {
			if v1.Cmp(v2) >= 0 {
				hi = hi1
			} else {
				hi = hi2
			}
		} else {
			return spec.NatExpr{}, spec.NatExpr{}, false
		}
	} else {
		return spec.NatExpr{}, spec.NatExpr{}, false
	}
	return lo, hi, true
}

// unionSinkLabels computes the least upper bound of required audience sets:
// a function executing sinks to audience A and audience B requires pc to cover A ∪ B.
func unionSinkLabels(a, b spec.Label) spec.Label {
	if a.Kind == spec.LabelPublic || b.Kind == spec.LabelPublic {
		return spec.PublicLabel()
	}
	if a.Kind == spec.LabelNoReaders {
		return b
	}
	if b.Kind == spec.LabelNoReaders {
		return a
	}
	if a.Kind == spec.LabelVar || b.Kind == spec.LabelVar {
		if a.Equal(b) {
			return a
		}
		// Distinct or mixed label variables cannot be statically unioned into a smaller set.
		return spec.PublicLabel()
	}
	combined := make([]string, 0, len(a.Readers)+len(b.Readers))
	combined = append(combined, a.Readers...)
	combined = append(combined, b.Readers...)
	return spec.SetLabel(combined...)
}

func mergeControlSummaries(a, b spec.ControlSummary) spec.ControlSummary {
	out := spec.ControlSummary{
		CaptureLabel:   a.CaptureLabel.Meet(b.CaptureLabel),
		HasLatentSink:  a.HasLatentSink || b.HasLatentSink,
		InActorHandler: a.InActorHandler || b.InActorHandler,
		ReadsPrevious:  a.ReadsPrevious || b.ReadsPrevious,
		SendsMessage:   a.SendsMessage || b.SendsMessage,
	}
	switch {
	case a.HasLatentSink && b.HasLatentSink:
		out.RequiredSink = unionSinkLabels(a.RequiredSink, b.RequiredSink)
	case a.HasLatentSink:
		out.RequiredSink = a.RequiredSink
	case b.HasLatentSink:
		out.RequiredSink = b.RequiredSink
	default:
		out.RequiredSink = spec.NoReadersLabel()
	}
	return out
}

// containsCredentialWith reports whether t is or contains a *spec.TCredential,
// expanding nominal records, choices, and type definitions (including zero-arg wrappers).
func containsCredentialWith(t spec.Type, expand func(*spec.TNominal) []spec.Type) bool {
	return containsCredentialVisited(t, expand, map[string]bool{})
}

func containsCredentialVisited(t spec.Type, expand func(*spec.TNominal) []spec.Type, visited map[string]bool) bool {
	t = spec.Deref(t)
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *spec.TCredential:
		return true
	case *spec.TLabeled:
		return containsCredentialVisited(x.Inner, expand, visited)
	case *spec.TSeq:
		return containsCredentialVisited(x.Elem, expand, visited)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if containsCredentialVisited(e, expand, visited) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		for _, f := range x.Fields {
			if containsCredentialVisited(f.Type, expand, visited) {
				return true
			}
		}
		return false
	case *spec.TOption:
		return containsCredentialVisited(x.Elem, expand, visited)
	case *spec.TResult:
		return containsCredentialVisited(x.Ok, expand, visited) || containsCredentialVisited(x.Err, expand, visited)
	case *spec.TNominal:
		if spec.IsCustodySecretType(x) {
			return true
		}
		for _, a := range x.Args {
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				if containsCredentialVisited(a.Type, expand, visited) {
					return true
				}
			case spec.KindRow:
				if a.Row != nil && containsCredentialVisited(a.Row, expand, visited) {
					return true
				}
			}
		}
		if expand != nil {
			visitKey := x.ID.String() + "|" + x.String()
			if visited[visitKey] {
				return false
			}
			visited[visitKey] = true
			defer delete(visited, visitKey)
			for _, subTy := range expand(x) {
				if containsCredentialVisited(subTy, expand, visited) {
					return true
				}
			}
		}
		return false
	case *spec.TFn:
		for _, p := range x.Params {
			if containsCredentialVisited(p, expand, visited) {
				return true
			}
		}
		return containsCredentialVisited(x.Ret, expand, visited)
	case *spec.TExists:
		for _, w := range x.Where {
			if containsCredentialVisited(w.TypeArg, expand, visited) {
				return true
			}
		}
		return containsCredentialVisited(x.Body, expand, visited)
	case *spec.TIndex:
		return containsCredentialVisited(x.Key, expand, visited) || containsCredentialVisited(x.Value, expand, visited)
	case *spec.TSet:
		return containsCredentialVisited(x.Key, expand, visited)
	case *spec.TTree:
		return containsCredentialVisited(x.Elem, expand, visited)
	case *spec.TTicket:
		return containsCredentialVisited(x.Payload, expand, visited)
	case *spec.TRound:
		return containsCredentialVisited(x.Payload, expand, visited)
	case *spec.TReply:
		return containsCredentialVisited(x.Payload, expand, visited)
	case *spec.TSnapshot:
		return containsCredentialVisited(x.Elem, expand, visited)
	case *spec.TPatch:
		return containsCredentialVisited(x.Elem, expand, visited)
	case *spec.TEvent:
		return containsCredentialVisited(x.Elem, expand, visited)
	case *spec.TCodec:
		return containsCredentialVisited(x.Elem, expand, visited) || containsCredentialVisited(x.Alphabet, expand, visited)
	case *spec.TPreserved:
		return containsCredentialVisited(x.Elem, expand, visited)
	default:
		return false
	}
}

func makeRigidStaticVal(name string, k spec.Kind) spec.StaticVal {
	sv := spec.StaticVal{Kind: k}
	switch k.Tag {
	case spec.KindType:
		sv.Type = &spec.TVar{Name: name, Kind: k, Use: spec.UseLinear, Skolem: true}
	case spec.KindData:
		sv.Type = &spec.TVar{
			Name:       name,
			Kind:       k,
			Use:        spec.UseReusable,
			Predicates: map[spec.PredicateKind]bool{spec.PredData: true, spec.PredCopy: true, spec.PredDrop: true},
			Skolem:     true,
		}
	case spec.KindNat:
		sv.Nat = spec.NatVar(name)
	case spec.KindDim:
		sv.Dim = spec.DimVar(name)
	case spec.KindRow:
		sv.Row = &spec.TRecord{Tail: name}
	case spec.KindEffects:
		sv.Effects = spec.EffectRow{Tail: name}
	case spec.KindLabel:
		sv.Label = spec.VarLabel(name)
	case spec.KindScope:
		sv.Scope = spec.ScopeID(name)
	case spec.KindState:
		sv.State = name
	}
	return sv
}

// checkWherePredicates validates instantiated where predicates of a polymorphic refrain,
// returning any ProofIDs produced for arithmetic predicates.
func (c *checker) checkWherePredicates(preds []spec.Predicate, sub *substMap, k *staticEnv, facts []spec.Constraint, span spec.Span) ([]string, *spec.Diag) {
	var pids []string
	for _, p := range preds {
		sp := sub.applyPredicate(p)
		if sp.Constraint != nil {
			con := sp.Constraint
			pid, ok, diag := c.proveConstraint(facts, *con, span)
			if !ok {
				return nil, diag
			}
			pids = append(pids, pid)
			continue
		}
		if sp.Kind == spec.PredLacks {
			rowVal := sub.Rows[sp.RowVar]
			if rowVal != nil {
				rec := c.resolveRecord(rowVal, k)
				for _, f := range rec.Fields {
					if f.Name == sp.Field {
						return nil, spec.NewDiag(
							spec.ErrRow,
							span,
							"row %s already contains field %q, violating lacks(%s, %s)",
							rec, sp.Field, sp.RowVar, sp.Field,
						)
					}
				}
				if rec.TailID > 0 {
					c.addRowMetaLacks(rec.TailID, sp.Field)
				}
			}
			continue
		}
		ty := c.resolveType(sp.TypeArg, k)
		if ty == nil {
			continue
		}
		if !c.typeSatisfiesPredicate(ty, sp.Kind) {
			code := spec.ErrKind
			if sp.Kind == spec.PredCopy || sp.Kind == spec.PredDrop {
				code = spec.ErrUse
			}
			return nil, spec.NewDiag(
				code,
				span,
				"type %s does not satisfy required constraint %s(%s)",
				ty, sp.Kind, ty,
			).WithConstraint(fmt.Sprintf("%s(%s)", sp.Kind, ty))
		}
	}
	return pids, nil
}
