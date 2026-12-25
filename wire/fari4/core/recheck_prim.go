package core

import (
	"fmt"
	"math"
	"math/big"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (r *rechecker) recordRecheckExit(env *recheckEnv, ek spec.ExitKind, st spec.ExitState, span spec.Span) {
	if existing, ok := env.exits[ek]; ok {
		var j spec.ExitState
		var d *spec.Diag
		if r.deps.Uses != nil {
			j, d = r.deps.Uses.JoinExits(existing, st, span)
		} else {
			j, d = fallbackJoinExits(existing, st, span)
		}
		r.addDiag(d)
		env.exits[ek] = j
	} else {
		if env.exits == nil {
			env.exits = make(spec.ExitMap, 1)
		}
		env.exits[ek] = st
	}
}

// D3: Independent signature verification for IRPrim (arithmetic/Dim, comparisons,
// sequences, resources, authority, proofs, IFC, and primitive work table).
func (r *rechecker) recheckPrim(e *spec.IRPrim, env *recheckEnv) spec.Type {
	for _, ta := range e.TypeArgs {
		r.checkExplicitStaticVal(ta, e.Span)
	}
	if r.prof.Target == spec.TargetGoCustody && isGoCustodyBannedBuiltin(e.Op) {
		r.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "Recheck: primitive %q is forbidden in go_custody", e.Op))
	}
	if r.prof.Target != spec.TargetGoCustody && spec.IsReservedCustodyOp(e.Op) {
		r.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "Recheck: custody primitive %q requires go_custody target (got %s)", e.Op, r.prof.Target))
	}
	if tableOp := canonicalPrimTableOp(e.Op); tableOp != "" {
		if _, ok := r.prof.PrimitiveCostOf(tableOp); !ok {
			r.addDiag(spec.NewDiag(
				spec.ErrTarget,
				e.Span,
				"Recheck: primitive %q is missing from profile %q work table",
				tableOp, r.prof.Name,
			))
		}
	}

	// Special non-consuming loan for inspect(res): verify var in Γ and live in Δ without moving.
	if e.Op == "inspect" && len(e.Args) == 1 {
		if v, ok := e.Args[0].(*spec.IRVar); ok {
			boundTy, okB := env.gamma[v.Name]
			if !okB {
				r.addDiag(spec.NewDiag(spec.ErrType, v.Span, "Recheck: unbound variable %q in inspect", v.Name))
			} else {
				if r.containsCredential(boundTy) || r.containsCustodySecret(boundTy) {
					r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: cannot inspect Credential or custody secret %q", v.Name))
				}
				if orig := env.origins[v.Name]; orig != "" {
					if entry, live := env.delta[orig]; !live || entry.Consumed {
						r.addDiag(spec.NewDiag(spec.ErrUse, v.Span, "Recheck: inspect of already-consumed %q", v.Name))
					}
				}
				_, boundLbl := spec.UnwrapLabel(boundTy)
				r.requireLabelCovers(boundLbl, e.Type, "IRPrim inspect", e.Span)
			}
			return e.Type
		}
	}

	argTys := make([]spec.Type, len(e.Args))
	if (e.Op == "and" || e.Op == "or") && len(e.Args) == 2 {
		// G3(c): Short-circuit `and`/`or` joins skipped right-hand branch with evaluated right-hand branch.
		argTys[0] = r.recheckExpr(e.Args[0], env)
		_, lLbl := spec.UnwrapLabel(argTys[0])
		tFacts, fFacts := extractIRCondFacts(e.Args[0])
		shortEnv := env.clone()
		rEnv := env.clone()
		rEnv.pc = env.pc.Meet(lLbl)
		if e.Op == "and" {
			for _, f := range tFacts {
				rEnv.addFact(f)
			}
		} else {
			for _, f := range fFacts {
				rEnv.addFact(f)
			}
		}
		argTys[1] = r.recheckExpr(e.Args[1], rEnv)
		r.mergeRecheckBranches(env, shortEnv, rEnv, e.Span)
	} else {
		for i, a := range e.Args {
			argTys[i] = r.recheckExpr(a, env)
		}
	}
	if !e.Effects.SubrowOf(env.allowedEff) {
		r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRPrim %q effects %s exceed allowed %s", e.Op, e.Effects, env.allowedEff))
	}
	env.recordEff(e.Effects)

	witnessHint := ""
	if (e.Op == "at" || e.Op == "first_of") && len(e.Args) > 0 {
		if nm := irVarName(e.Args[0]); nm != "" {
			witnessHint = "len#" + nm
		}
	}
	for _, pid := range e.ProofIDs {
		r.requireVerifiedProofInCtx(pid, env, witnessHint, e.Span)
	}
	if (e.Op == "at" || e.Op == "first_of" || e.Op == "zip") && len(e.ProofIDs) == 0 {
		r.proofsOK = false
		r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: primitive %q requires a verified ProofCert", e.Op))
	}

	r.checkPrimSignature(e, argTys, env)

	// B1(b): Non-sink, non-declassifying primitives must preserve the combined argument label.
	argLbl := spec.PublicLabel()
	for _, at := range argTys {
		_, l := spec.UnwrapLabel(at)
		argLbl = argLbl.Meet(l)
	}
	switch e.Op {
	case "release", "releaseTally", "play_cue", "play", "publish":
		// Authorized declassification (release, releaseTally) and explicit sinks check labels in checkPrimSignature.
	default:
		r.requireLabelCovers(argLbl, e.Type, "IRPrim "+e.Op, e.Span)
	}
	if e.Op == "try" {
		failCode := "try"
		for _, ef := range e.Effects.Items {
			if ef.Kind == spec.EffFail && ef.Index != "" {
				failCode = ef.Index
				break
			}
		}
		var errTy spec.Type
		if len(argTys) == 1 {
			if rt, ok := unwrapNoLabel(argTys[0]).(*spec.TResult); ok {
				errTy = rt.Err
				if failCode == "try" && rt.Err != nil {
					failCode = rt.Err.String()
				}
			}
		}
		failState := env.snapshotExitState()
		failState.PC = env.pc.Meet(argLbl)
		for _, sl := range env.usingSlots {
			delete(failState.Live, sl)
		}
		if errTy != nil && r.typeDiscipline(errTy) == spec.UseLinear {
			errOrig := spec.OriginID(fmt.Sprintf("recheck_try_err#%s", e.Span.String()))
			failState.Live[errOrig] = spec.ResourceEntry{
				Origin:     errOrig,
				Binding:    "try_err",
				Type:       errTy,
				Discipline: spec.UseLinear,
				Span:       e.Span,
			}
		}
		r.recordRecheckExit(env, spec.FailExit(failCode), failState, e.Span)
		env.pc = env.pc.Meet(argLbl)
	}
	if e.Op == "expect" && len(e.Args) == 1 {
		failCode := "ExpectFailed"
		for _, ef := range e.Effects.Items {
			if ef.Kind == spec.EffFail && ef.Index != "" {
				failCode = ef.Index
				break
			}
		}
		failState := env.snapshotExitState()
		failState.PC = env.pc.Meet(argLbl)
		for _, sl := range env.usingSlots {
			delete(failState.Live, sl)
		}
		r.recordRecheckExit(env, spec.FailExit(failCode), failState, e.Span)
		if r.prof.Target == spec.TargetGoCustody {
			if r.deps.Uses != nil {
				if d := r.deps.Uses.CheckFlow(argLbl, env.pc, spec.PublicLabel(), e.Span, "Recheck expect"); d != nil {
					r.addDiag(d)
				}
			} else if !argLbl.Meet(env.pc).FlowsTo(spec.PublicLabel()) {
				r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: expect leaks %s to Public", argLbl.Meet(env.pc)))
			}
			env.control.HasLatentSink = true
			env.control.RequiredSink = spec.PublicLabel()
		}
		tf, _ := extractIRCondFacts(e.Args[0])
		for _, f := range tf {
			env.addFact(f)
		}
		env.pc = env.pc.Meet(argLbl)
	}
	return e.Type
}

func (r *rechecker) checkPrimSignature(e *spec.IRPrim, argTys []spec.Type, env *recheckEnv) {
	outIn := unwrapNoLabel(e.Type)
	needArity := func(n int) bool {
		if len(argTys) != n {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRPrim %q expects %d arg(s), got %d", e.Op, n, len(argTys)))
			return false
		}
		return true
	}
	needBoolOut := func() {
		if p, ok := outIn.(*spec.TPrim); !ok || p.Kind != spec.PrimBool {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRPrim %q must return Bool, got %s", e.Op, e.Type))
		}
	}
	needEff := func(k spec.EffectKind, idx string) {
		want := spec.Effect{Kind: k, Index: idx}
		if !e.Effects.Contains(want) {
			r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRPrim %q must declare effect %s", e.Op, want))
		}
	}
	needEffKind := func(k spec.EffectKind) {
		for _, item := range e.Effects.Items {
			if item.Kind == k {
				return
			}
		}
		r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRPrim %q must declare effect %s", e.Op, k))
	}

	if spec.IsReservedCustodyOp(e.Op) {
		r.recheckCustodyPrim(e, argTys, env)
		return
	}

	switch e.Op {
	case "+", "-", "*", "/", "mod", "percent_of":
		if !needArity(2) {
			return
		}
		lIn, rIn := unwrapNoLabel(argTys[0]), unwrapNoLabel(argTys[1])
		if e.Op == "-" {
			if il, okL := lIn.(*spec.TInstant); okL {
				if ir, okR := rIn.(*spec.TInstant); okR {
					if il.Clock != ir.Clock {
						r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: Instant subtraction clock mismatch %s vs %s", il.Clock, ir.Clock))
					}
					return
				}
			}
		}
		if e.Op == "+" {
			if il, okL := lIn.(*spec.TInstant); okL {
				if qr, okR := rIn.(*spec.TQuantity); okR {
					if !qr.Dim.Equal(spec.DimBase(spec.DimBaseMS)) {
						r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: Instant + requires ms duration, got %s", qr.Dim))
					}
					if !r.equalTypeInEnv(outIn, il, env) {
						r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: Instant + result type %s != %s", outIn, il))
					}
					return
				}
			}
		}
		ql, okL := lIn.(*spec.TQuantity)
		qr, okR := rIn.(*spec.TQuantity)
		if !okL || !okR {
			if fl, ok := lIn.(*spec.TFin); ok {
				ql = spec.NewRange(spec.NatConst(0), fl.N.Sub(spec.NatConst(1)))
				okL = true
			}
			if fr, ok := rIn.(*spec.TFin); ok {
				qr = spec.NewRange(spec.NatConst(0), fr.N.Sub(spec.NatConst(1)))
				okR = true
			}
		}
		if !okL || !okR {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: arithmetic %q requires Quantity operands, got %s and %s", e.Op, lIn, rIn))
			return
		}
		qo, okO := outIn.(*spec.TQuantity)
		if !okO {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: arithmetic %q must return Quantity, got %s", e.Op, e.Type))
			return
		}
		switch e.Op {
		case "+":
			if !ql.Dim.Equal(qr.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: %q dimension mismatch %s vs %s", e.Op, ql.Dim, qr.Dim))
			}
			if !qo.Dim.Equal(ql.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: %q result dimension %s != %s", e.Op, qo.Dim, ql.Dim))
			}
			lo := ql.Low.Add(qr.Low)
			hi := ql.High.Add(qr.High)
			r.requireVerifiedProofForGoal(e.ProofIDs, spec.CLeq(hi, spec.NatConst(math.MaxUint64)), env, e.Span)
			if !r.recheckBoundLeq(qo.Low, lo, env, e.Span) || !r.recheckBoundLeq(hi, qo.High, env, e.Span) {
				r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: '+' result interval [%s, %s] does not cover [%s, %s]", qo.Low, qo.High, lo, hi))
			}
		case "-":
			if !ql.Dim.Equal(qr.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: %q dimension mismatch %s vs %s", e.Op, ql.Dim, qr.Dim))
			}
			if !qo.Dim.Equal(ql.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: %q result dimension %s != %s", e.Op, qo.Dim, ql.Dim))
			}
			goals := []spec.Constraint{spec.CLeq(qr.High, ql.Low)}
			if ln, lok := irToNat(e.Args[0]); lok {
				if rn, rok := irToNat(e.Args[1]); rok {
					goals = append(goals, spec.CLeq(rn, ln))
				}
			}
			r.requireVerifiedProofForAnyGoal(e.ProofIDs, goals, env, e.Span)
			hi := ql.High.Sub(qr.Low)
			if hv, hok := hi.IsConst(); hok && hv.Sign() < 0 {
				hi = spec.NatConst(0)
			}
			if !r.recheckBoundLeq(hi, qo.High, env, e.Span) {
				r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: '-' result upper bound %s narrows %s", qo.High, hi))
			}
		case "*":
			if !qo.Dim.Equal(ql.Dim.Mul(qr.Dim)) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: '*' result dimension %s != %s", qo.Dim, ql.Dim.Mul(qr.Dim)))
			}
			aLo, aLoC := ql.Low.IsConst()
			aHi, aHiC := ql.High.IsConst()
			bLo, bLoC := qr.Low.IsConst()
			bHi, bHiC := qr.High.IsConst()
			if aLoC && aHiC && bLoC && bHiC {
				loVal := new(big.Int).Mul(aLo, bLo)
				hiVal := new(big.Int).Mul(aHi, bHi)
				if hiVal.Cmp(maxUInt64Big) > 0 {
					r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: '*' upper bound %s overflows UInt64", hiVal))
				} else if !r.recheckBoundLeq(qo.Low, spec.NatBig(loVal), env, e.Span) || !r.recheckBoundLeq(spec.NatBig(hiVal), qo.High, env, e.Span) {
					r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: '*' result interval [%s, %s] does not cover [%s, %s]", qo.Low, qo.High, loVal, hiVal))
				}
			} else {
				lo, ok1 := ql.Low.MulAffine(qr.Low)
				hi, ok2 := ql.High.MulAffine(qr.High)
				if !ok1 || !ok2 {
					r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: nonlinear multiplication outside affine index language"))
				} else {
					r.requireVerifiedProofForGoal(e.ProofIDs, spec.CLeq(hi, spec.NatConst(math.MaxUint64)), env, e.Span)
					if !r.recheckBoundLeq(qo.Low, lo, env, e.Span) || !r.recheckBoundLeq(hi, qo.High, env, e.Span) {
						r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: '*' result interval [%s, %s] does not cover [%s, %s]", qo.Low, qo.High, lo, hi))
					}
				}
			}
		case "/":
			if !qo.Dim.Equal(ql.Dim.Div(qr.Dim)) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: '/' result dimension %s != %s", qo.Dim, ql.Dim.Div(qr.Dim)))
			}
			goals := []spec.Constraint{spec.CLeq(spec.NatConst(1), qr.Low)}
			if rn, rok := irToNat(e.Args[1]); rok {
				goals = append(goals, spec.CLeq(spec.NatConst(1), rn))
			}
			r.requireVerifiedProofForAnyGoal(e.ProofIDs, goals, env, e.Span)
		case "mod":
			if !ql.Dim.Equal(qr.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: mod dimension mismatch %s vs %s", ql.Dim, qr.Dim))
			}
			if !qo.Dim.Equal(ql.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: mod result dimension %s != %s", qo.Dim, ql.Dim))
			}
			goals := []spec.Constraint{spec.CLeq(spec.NatConst(1), qr.Low)}
			if rn, rok := irToNat(e.Args[1]); rok {
				goals = append(goals, spec.CLeq(spec.NatConst(1), rn))
			}
			r.requireVerifiedProofForAnyGoal(e.ProofIDs, goals, env, e.Span)
		case "percent_of":
			if !ql.Dim.IsPercent() || qr.Dim.IsPercent() || !qo.Dim.Equal(qr.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: percent_of invalid dimensions %s, %s -> %s", ql.Dim, qr.Dim, qo.Dim))
			}
			if aHi, aHiC := ql.High.IsConst(); aHiC {
				if bHi, bHiC := qr.High.IsConst(); bHiC {
					hiVal := new(big.Int).Quo(new(big.Int).Mul(aHi, bHi), big.NewInt(100))
					if hiVal.Cmp(maxUInt64Big) > 0 {
						r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: percent_of upper bound %s overflows UInt64", hiVal))
					}
				}
			}
		}

	case "==", "!=", "<", "<=", ">", ">=", "eq":
		if !needArity(2) {
			return
		}
		needBoolOut()
		lIn, rIn := unwrapNoLabel(argTys[0]), unwrapNoLabel(argTys[1])
		if r.containsCredential(lIn) || r.containsCredential(rIn) ||
			r.containsCustodySecret(lIn) || r.containsCustodySecret(rIn) ||
			r.containsCustodyHandleOrPermit(lIn) || r.containsCustodyHandleOrPermit(rIn) {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: %q forbidden on opaque credential, permit, or custody handle (%s vs %s)", e.Op, lIn, rIn))
			return
		}
		reqPred := spec.PredEq
		if e.Op != "==" && e.Op != "!=" && e.Op != "eq" {
			reqPred = spec.PredOrd
		}
		if ql, okL := lIn.(*spec.TQuantity); okL {
			if qr, okR := rIn.(*spec.TQuantity); okR {
				if !ql.Dim.Equal(qr.Dim) {
					r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: compare dimension mismatch %s vs %s", ql.Dim, qr.Dim))
				}
				return
			}
		}
		if bl, okL := lIn.(*spec.TBytes); okL {
			if br, okR := rIn.(*spec.TBytes); okR && bl.Kind == br.Kind {
				return
			}
		}
		if sl, okL := lIn.(*spec.TSeq); okL {
			if sr, okR := rIn.(*spec.TSeq); okR && r.equalTypeInEnv(sl.Elem, sr.Elem, env) {
				if !r.typeSatisfiesPred(sl.Elem, reqPred) {
					r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %q forbidden on sequence element %s (missing %s)", e.Op, sl.Elem, reqPred))
				}
				return
			}
		}
		if !r.equalTypeInEnv(lIn, rIn, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %q operand types differ: %s vs %s", e.Op, lIn, rIn))
			return
		}
		if !r.typeSatisfiesPred(lIn, reqPred) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %q forbidden on %s (missing %s predicate)", e.Op, lIn, reqPred))
		}

	case "and", "or":
		if !needArity(2) {
			return
		}
		needBoolOut()
		for i, a := range argTys {
			if p, ok := unwrapNoLabel(a).(*spec.TPrim); !ok || p.Kind != spec.PrimBool {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %q arg %d must be Bool, got %s", e.Op, i, a))
			}
		}

	case "not":
		if !needArity(1) {
			return
		}
		needBoolOut()
		if p, ok := unwrapNoLabel(argTys[0]).(*spec.TPrim); !ok || p.Kind != spec.PrimBool {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: not arg must be Bool, got %s", argTys[0]))
		}

	case "try":
		if !needArity(1) {
			return
		}
		needEffKind(spec.EffFail)
		rt, ok := unwrapNoLabel(argTys[0]).(*spec.TResult)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: try arg must be Result, got %s", argTys[0]))
			return
		}
		if !r.equalTypeInEnv(outIn, unwrapNoLabel(rt.Ok), env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: try result %s != Ok type %s", outIn, rt.Ok))
		}

	case "expect":
		if !needArity(1) {
			return
		}
		needEffKind(spec.EffFail)
		if p, ok := unwrapNoLabel(argTys[0]).(*spec.TPrim); !ok || p.Kind != spec.PrimBool {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: expect arg must be Bool, got %s", argTys[0]))
		}

	case "checked_add", "checked_sub", "checked_mul", "checked_div", "checked_percent", "checked_percent_of":
		if !needArity(2) {
			return
		}
		ql, okL := unwrapNoLabel(argTys[0]).(*spec.TQuantity)
		qr, okR := unwrapNoLabel(argTys[1]).(*spec.TQuantity)
		if !okL || !okR {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %s requires Quantity operands, got %s and %s", e.Op, argTys[0], argTys[1]))
			return
		}
		var resDim spec.Dim
		switch e.Op {
		case "checked_add", "checked_sub":
			if !ql.Dim.Equal(qr.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: %s dimension mismatch %s vs %s", e.Op, ql.Dim, qr.Dim))
			}
			resDim = ql.Dim
		case "checked_mul":
			resDim = ql.Dim.Mul(qr.Dim)
		case "checked_div":
			resDim = ql.Dim.Div(qr.Dim)
		case "checked_percent", "checked_percent_of":
			if !ql.Dim.IsPercent() {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: %s requires Percent left operand, got %s", e.Op, ql.Dim))
			}
			resDim = qr.Dim
		}
		rt, okR := outIn.(*spec.TResult)
		if !okR {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %s must return Result<Quantity, RangeError>, got %s", e.Op, e.Type))
			return
		}
		qo, okQ := unwrapNoLabel(rt.Ok).(*spec.TQuantity)
		if !okQ || !qo.Dim.Equal(resDim) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %s Ok type %s does not match Quantity<%s>", e.Op, rt.Ok, resDim))
		}
		if en, okE := unwrapNoLabel(rt.Err).(*spec.TNominal); !okE || en.ID.Name != "RangeError" {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %s Err type must be RangeError, got %s", e.Op, rt.Err))
		}

	case "len":
		if !needArity(1) {
			return
		}
		if qo, ok := outIn.(*spec.TQuantity); !ok || !qo.Dim.IsOne() {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: len must return plain Range, got %s", e.Type))
		}

	case "head":
		if !needArity(1) {
			return
		}
		sq, ok := unwrapNoLabel(argTys[0]).(*spec.TSeq)
		opt, okO := outIn.(*spec.TOption)
		if !ok || !okO || !r.equalTypeInEnv(opt.Elem, sq.Elem, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: head(%s) result mismatch %s", argTys[0], e.Type))
		}

	case "first_of":
		if !needArity(1) {
			return
		}
		sq, ok := unwrapNoLabel(argTys[0]).(*spec.TSeq)
		if !ok || !r.equalTypeInEnv(outIn, unwrapNoLabel(sq.Elem), env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: first_of(%s) result mismatch %s", argTys[0], e.Type))
		}

	case "at":
		if !needArity(2) {
			return
		}
		sq, ok := unwrapNoLabel(argTys[0]).(*spec.TSeq)
		if !ok || !r.equalTypeInEnv(outIn, unwrapNoLabel(sq.Elem), env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: at(%s, %s) result mismatch %s", argTys[0], argTys[1], e.Type))
		}
		idxIn := unwrapNoLabel(argTys[1])
		if iq, okQ := idxIn.(*spec.TQuantity); okQ {
			if !iq.Dim.IsOne() {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: at index must be dimensionless, got %s", iq.Dim))
			}
		} else if _, okF := idxIn.(*spec.TFin); !okF {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: at index must be Range or Fin, got %s", argTys[1]))
		}

	case "append":
		if !needArity(2) {
			return
		}
		s1, ok1 := unwrapNoLabel(argTys[0]).(*spec.TSeq)
		s2, ok2 := unwrapNoLabel(argTys[1]).(*spec.TSeq)
		so, okO := outIn.(*spec.TSeq)
		if !ok1 || !ok2 || !okO || !so.Low.Equal(s1.Low.Add(s2.Low)) || !so.High.Equal(s1.High.Add(s2.High)) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: append(%s, %s) result mismatch %s", argTys[0], argTys[1], e.Type))
		}

	case "map":
		if !needArity(2) {
			return
		}
		sq, ok1 := unwrapNoLabel(argTys[0]).(*spec.TSeq)
		fn, ok2 := unwrapNoLabel(argTys[1]).(*spec.TFn)
		so, okO := outIn.(*spec.TSeq)
		if !ok1 || !ok2 || !okO {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: map signature mismatch"))
			return
		}
		if fn.Once {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: map callback cannot be Once"))
		}
		if !fn.Effects.SubrowOf(e.Effects) {
			r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: map understates callback effects %s", fn.Effects))
		}
		if !so.Low.Equal(sq.Low) || !so.High.Equal(sq.High) || !r.equalTypeInEnv(so.Elem, fn.Ret, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: map result %s mismatches callback/input", e.Type))
		}

	case "zip":
		if !needArity(2) {
			return
		}
		s1, ok1 := unwrapNoLabel(argTys[0]).(*spec.TSeq)
		s2, ok2 := unwrapNoLabel(argTys[1]).(*spec.TSeq)
		so, okO := outIn.(*spec.TSeq)
		if !ok1 || !ok2 || !okO {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: zip signature mismatch"))
			return
		}
		wantElem := &spec.TTuple{Elems: []spec.Type{s1.Elem, s2.Elem}}
		if !r.equalTypeInEnv(so.Elem, wantElem, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: zip element %s != %s", so.Elem, wantElem))
		}

	case "freeze":
		if !needArity(1) {
			return
		}
		if _, ok := unwrapNoLabel(argTys[0]).(*spec.TSeq); !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: freeze requires Seq, got %s", argTys[0]))
		}
		if _, ok := outIn.(*spec.TExists); !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: freeze must return exists, got %s", e.Type))
		}

	case "fields":
		if !needArity(1) {
			return
		}
		if nom, ok := unwrapNoLabel(argTys[0]).(*spec.TNominal); ok && nom.Opaque {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: fields() forbidden on opaque %s", nom.ID))
		}
		if r.containsCredential(argTys[0]) || r.containsCustodySecret(argTys[0]) || !r.isDataType(argTys[0]) {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: fields() requires pure Data record, got %s", argTys[0]))
		}
		if _, ok := outIn.(*spec.TRecord); !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: fields() must return TRecord, got %s", e.Type))
		}

	case "copy":
		if !needArity(1) {
			return
		}
		if !r.typeDiscipline(argTys[0]).CanCopy() {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: copy() on non-Copy type %s", argTys[0]))
		}
		if !r.equalTypeInEnv(e.Type, argTys[0], env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: copy() result %s != %s", e.Type, argTys[0]))
		}

	case "drop":
		if !needArity(1) {
			return
		}
		if !r.typeDiscipline(argTys[0]).CanDrop() {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: drop() on linear type %s", argTys[0]))
		}

	case "checksum":
		if !needArity(1) {
			return
		}
		if r.containsCredential(argTys[0]) || r.containsCustodySecret(argTys[0]) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: checksum forbidden on Credential or custody secret %s", argTys[0]))
		}

	case "play_cue", "publish":
		valLbl := spec.PublicLabel()
		sink := spec.PublicLabel()
		effIdx := ""
		for _, at := range argTys {
			if pm, ok := unwrapNoLabel(at).(*spec.TPermit); ok {
				sink = pm.Audience
				effIdx = string(pm.Scope)
			} else {
				_, l := spec.UnwrapLabel(at)
				valLbl = valLbl.Meet(l)
			}
		}
		if e.Op == "play_cue" {
			needEffKind(spec.EffPlay)
			env.control.HasLatentSink = true
			env.control.RequiredSink = spec.PublicLabel()
		} else {
			needEff(spec.EffPublish, effIdx)
			if env.control.HasLatentSink {
				env.control.RequiredSink = unionSinkLabels(env.control.RequiredSink, sink)
			} else {
				env.control.HasLatentSink = true
				env.control.RequiredSink = sink
			}
		}
		if r.deps.Uses != nil {
			if d := r.deps.Uses.CheckFlow(valLbl, env.pc, sink, e.Span, "Recheck "+e.Op); d != nil {
				r.addDiag(d)
			}
		} else if !valLbl.Meet(env.pc).FlowsTo(sink) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: %s leaks %s to %s", e.Op, valLbl.Meet(env.pc), sink))
		}

	case "release":
		if !needArity(2) {
			return
		}
		pm, ok := unwrapNoLabel(argTys[0]).(*spec.TPermit)
		if !ok || pm.Kind != "ReleasePermit" {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: release requires ReleasePermit, got %s", argTys[0]))
			return
		}
		_, pmLbl := spec.UnwrapLabel(argTys[0])
		if r.deps.Uses != nil {
			if d := r.deps.Uses.CheckFlow(pmLbl, env.pc, pm.Audience, e.Span, "Recheck release"); d != nil {
				r.addDiag(d)
			}
		} else if !pmLbl.Meet(env.pc).FlowsTo(pm.Audience) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: release leaks %s to %s", pmLbl.Meet(env.pc), pm.Audience))
		}
		if r.containsCredential(argTys[1]) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: release cannot declassify opaque Credential in type %s", argTys[1]))
		}
		needEff(spec.EffRelease, string(pm.Scope))
		want := spec.WrapLabel(unwrapNoLabel(argTys[1]), pm.Audience)
		if !r.equalTypeInEnv(e.Type, want, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: release result %s != %s", e.Type, want))
		}

	case "submit":
		if !needArity(2) {
			return
		}
		pm, ok := unwrapNoLabel(argTys[1]).(*spec.TPermit)
		if !ok || pm.Kind != "SendPermit" {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: submit requires SendPermit, got %s", argTys[1]))
			needEffKind(spec.EffSend)
		} else {
			needEff(spec.EffSend, string(pm.Scope))
		}
		if _, ok := outIn.(*spec.TTicket); !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: submit must return Ticket, got %s", e.Type))
		}

	case "await", "all", "any":
		if len(argTys) < 1 {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %s requires Ticket or Round", e.Op))
			return
		}
		a0 := unwrapNoLabel(argTys[0])
		switch t0 := a0.(type) {
		case *spec.TTicket:
			needEff(spec.EffAwait, string(t0.Mesh))
		case *spec.TRound:
			needEff(spec.EffAwait, string(t0.Mesh))
		default:
			needEffKind(spec.EffAwait)
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: %s requires Ticket or Round, got %s", e.Op, argTys[0]))
		}

	case "propose":
		if !needArity(2) {
			return
		}
		pm, ok := unwrapNoLabel(argTys[0]).(*spec.TPermit)
		if !ok || pm.Kind != "WritePermit" {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: propose requires WritePermit"))
			needEffKind(spec.EffPropose)
		} else {
			needEff(spec.EffPropose, string(pm.Scope))
		}

	case "commit":
		if !needArity(2) {
			return
		}
		pm, ok1 := unwrapNoLabel(argTys[0]).(*spec.TPermit)
		pr, ok2 := unwrapNoLabel(argTys[1]).(*spec.TProposal)
		if !ok1 || pm.Kind != "CommitPermit" || !ok2 {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: commit requires (CommitPermit, Proposal)"))
			needEffKind(spec.EffCommit)
		} else {
			needEff(spec.EffCommit, string(pm.Scope))
			if pm.Scope != "" && pr.Scope != "" && pm.Scope != pr.Scope {
				r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: commit scope mismatch %s vs %s", pm.Scope, pr.Scope))
			}
		}

	case "open_writer":
		if !needArity(3) {
			return
		}
		ow, ok0 := unwrapNoLabel(argTys[0]).(*spec.TOwner)
		st, ok1 := unwrapNoLabel(argTys[1]).(*spec.TStart)
		if !ok0 || !ok1 {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: open_writer requires (Owner, Start, CaptureDecision)"))
			needEffKind(spec.EffRecord)
		} else {
			needEff(spec.EffRecord, string(ow.Scope))
			if ow.Scope != "" && st.Scope != "" && ow.Scope != st.Scope {
				r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: open_writer Owner/Start scope mismatch"))
			}
		}

	case "append_writer":
		if len(argTys) < 1 {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: append_writer requires Writer"))
			return
		}
		if w, ok := unwrapNoLabel(argTys[0]).(*spec.TWriter); !ok {
			needEffKind(spec.EffRecord)
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: append_writer requires Writer, got %s", argTys[0]))
		} else {
			needEff(spec.EffRecord, string(w.Scope))
		}

	case "finish_writer":
		if !needArity(1) {
			return
		}
		if w, ok := unwrapNoLabel(argTys[0]).(*spec.TWriter); !ok {
			needEffKind(spec.EffRecord)
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: finish_writer requires Writer, got %s", argTys[0]))
		} else {
			needEff(spec.EffRecord, string(w.Scope))
		}

	case "compose_patch":
		if !needArity(2) {
			return
		}
		p1, ok1 := unwrapNoLabel(argTys[0]).(*spec.TPatch)
		p2, ok2 := unwrapNoLabel(argTys[1]).(*spec.TPatch)
		if !ok1 || !ok2 {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: compose_patch requires two Patch values"))
			return
		}
		if r.deps.Uses != nil {
			if _, d := r.deps.Uses.CheckPatchCompose(p1, p2, e.Span); d != nil {
				r.addDiag(d)
			}
		} else if p1.Scope != p2.Scope || p1.To != p2.From {
			r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: patch revision mismatch"))
		}

	case "same_receipt":
		if !needArity(2) {
			return
		}
		needBoolOut()
		r1, ok1 := unwrapNoLabel(argTys[0]).(*spec.TRef)
		r2, ok2 := unwrapNoLabel(argTys[1]).(*spec.TRef)
		if !ok1 || !ok2 {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: same_receipt requires live Ref receipts"))
		} else if r1.Circuit != "" && r2.Circuit != "" && r1.Circuit != r2.Circuit {
			r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: same_receipt circuit mismatch"))
		}

	case "derive_packed1":
		if !needArity(0) {
			return
		}
		if len(e.TypeArgs) != 1 || e.TypeArgs[0].Type == nil {
			r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: derive_packed1 requires 1 explicit type argument"))
			return
		}
		tc, ok := outIn.(*spec.TCodec)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: derive_packed1 must return Codec, got %s", e.Type))
			return
		}
		target := e.TypeArgs[0].Type
		if !r.equalTypeInEnv(tc.Elem, target, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: derive_packed1 element %s != type arg %s", tc.Elem, target))
		}
		if alp, okA := unwrapNoLabel(tc.Alphabet).(*spec.TPrim); !okA || alp.Kind != spec.PrimGlyph || alp.Alphabet != 16 {
			r.addDiag(spec.NewDiag(spec.ErrCodec, e.Span, "Recheck: derive_packed1 alphabet must be Glyph<16>, got %s", tc.Alphabet))
		}
		if !r.recheckBoundLeq(tc.Low, tc.High, env, e.Span) {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: derive_packed1 has inverted bounds [%s, %s]", tc.Low, tc.High))
		}
		if r.deps.Codecs != nil {
			desc, diag := r.deps.Codecs.DerivePacked1(target, "nibbles", e.Span)
			if diag != nil {
				r.addDiag(diag)
				return
			}
			r.recordExpectedCodec(desc)
			if desc.Digest != "" && tc.DescID != desc.Digest {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: derive_packed1 TCodec.DescID %q != derived digest %q", tc.DescID, desc.Digest))
			}
			if !tc.Low.Equal(spec.NatConst(desc.MinUnits)) || !tc.High.Equal(spec.NatConst(desc.MaxUnits)) {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: derive_packed1 bounds [%s, %s] != derived [%d, %d]", tc.Low, tc.High, desc.MinUnits, desc.MaxUnits))
			}
		} else if rec, isRec := unwrapNoLabel(target).(*spec.TRecord); isRec && (rec.Tail != "" || rec.TailID > 0) {
			r.addDiag(spec.NewDiag(spec.ErrCodec, e.Span, "Recheck: cannot derive Packed1 for open row %s", target))
		}

	case "encode":
		if len(argTys) < 1 || len(argTys) > 2 {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: encode expects 1 or 2 args, got %d", len(argTys)))
			return
		}
		sq, okS := outIn.(*spec.TSeq)
		if !okS {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: encode must return Seq, got %s", e.Type))
		} else if !r.recheckBoundLeq(sq.Low, sq.High, env, e.Span) {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: encode has inverted bounds [%s, %s]", sq.Low, sq.High))
		}
		family, isStream := encodeFamilyAndStream(e)
		valTy := unwrapNoLabel(argTys[0])
		if r.deps.Codecs != nil {
			if family == "Packed1" {
				desc, diag := r.deps.Codecs.DerivePacked1(valTy, "nibbles", e.Span)
				if diag != nil {
					r.addDiag(diag)
				} else {
					r.recordExpectedCodec(desc)
					if okS && (!sq.Low.Equal(spec.NatConst(desc.MinUnits)) || !sq.High.Equal(spec.NatConst(desc.MaxUnits))) {
						r.proofsOK = false
						r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: encode bounds [%s, %s] != derived [%d, %d]", sq.Low, sq.High, desc.MinUnits, desc.MaxUnits))
					}
				}
			}
			if d := r.deps.Codecs.CheckWireFit(valTy, family, isStream, r.prof, e.Span); d != nil {
				r.addDiag(d)
			}
		}

	case "decode":
		if len(argTys) < 1 {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: decode expects at least 1 arg"))
			return
		}
		rt, ok := outIn.(*spec.TResult)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: decode must return Result, got %s", e.Type))
			return
		}
		if !r.isDataType(rt.Ok) {
			r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: decode target type %s fails Data", rt.Ok))
		}
		if rec, isRec := unwrapNoLabel(rt.Ok).(*spec.TRecord); isRec && (rec.Tail != "" || rec.TailID > 0) {
			r.addDiag(spec.NewDiag(spec.ErrCodec, e.Span, "Recheck: decode cannot target open row %s", rt.Ok))
		}
		if len(e.TypeArgs) >= 1 && e.TypeArgs[0].Type != nil {
			if !r.equalTypeInEnv(unwrapNoLabel(rt.Ok), unwrapNoLabel(e.TypeArgs[0].Type), env) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: decode Ok type %s != type arg %s", rt.Ok, e.TypeArgs[0].Type))
			}
		}

	case "decode_preserved":
		if len(argTys) < 1 {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: decode_preserved expects at least 1 arg"))
			return
		}
		rt, ok := outIn.(*spec.TResult)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: decode_preserved must return Result, got %s", e.Type))
			return
		}
		pr, okP := unwrapNoLabel(rt.Ok).(*spec.TPreserved)
		if !okP {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: decode_preserved Ok must be Preserved, got %s", rt.Ok))
			return
		}
		if !r.isDataType(pr.Elem) {
			r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: decode_preserved target type %s fails Data", pr.Elem))
		}
		if pr.DescID == "" {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: decode_preserved Preserved result has empty DescID"))
		}
		if len(e.TypeArgs) >= 1 && e.TypeArgs[0].Type != nil {
			if !r.equalTypeInEnv(unwrapNoLabel(pr.Elem), unwrapNoLabel(e.TypeArgs[0].Type), env) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: decode_preserved Elem %s != type arg %s", pr.Elem, e.TypeArgs[0].Type))
			}
		}
		if len(e.TypeArgs) >= 2 && e.TypeArgs[1].State != "" && pr.DescID != e.TypeArgs[1].State {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: decode_preserved DescID %q != type arg %q", pr.DescID, e.TypeArgs[1].State))
		}

	case "reemit":
		if !needArity(1) {
			return
		}
		pr, okP := unwrapNoLabel(argTys[0]).(*spec.TPreserved)
		if !okP {
			r.addDiag(spec.NewDiag(spec.ErrCodec, e.Span, "Recheck: reemit requires Preserved<T, D>, got %s", argTys[0]))
		} else if pr.DescID == "" {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: reemit input Preserved has empty DescID"))
		}
		sq, okS := outIn.(*spec.TSeq)
		if !okS {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: reemit must return Seq, got %s", e.Type))
			return
		}
		if ep, okE := unwrapNoLabel(sq.Elem).(*spec.TPrim); !okE || (ep.Kind != spec.PrimToken && ep.Kind != spec.PrimGlyph) {
			r.addDiag(spec.NewDiag(spec.ErrCodec, e.Span, "Recheck: reemit element must be Token or Glyph, got %s", sq.Elem))
		}
		if !r.recheckBoundLeq(sq.Low, sq.High, env, e.Span) {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, e.Span, "Recheck: reemit has inverted bounds [%s, %s]", sq.Low, sq.High))
		}
		if r.prof.Wire.StreamSymbols > 0 && !r.recheckBoundLeq(sq.High, spec.NatConst(uint64(r.prof.Wire.StreamSymbols)), env, e.Span) {
			r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: reemit upper bound %s exceeds stream limit %d", sq.High, r.prof.Wire.StreamSymbols))
		}

	default:
		if r.prof.Target == spec.TargetGoCustody {
			switch e.Op {
			case "prefer", "neg", "expect", "get", "filter", "partition", "zip_checked", "zip_shortest",
				"narrow", "checked_add", "checked_sub", "checked_mul", "checked_div", "checked_percent",
				"checked_percent_of", "move":
			default:
				r.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "Recheck: unknown or disallowed primitive %q in go_custody", e.Op))
			}
		}
	}
}
