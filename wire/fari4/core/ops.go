package core

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"math"
	"math/big"
)

// prefer, and contains expressions (Chapters 03, 04, 06, 08).
func (c *checker) checkBinaryExpr(e *spec.BinaryExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	switch e.Op {
	case "and", "or":
		lIR, lTy := c.synthExpr(e.Left, ctx)
		lIn, lLbl := spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
		if d := c.unify(lIn, &spec.TPrim{Kind: spec.PrimBool}, ctx.k, ctx.facts, e.Left.ExprSpan()); d != nil {
			c.addDiag(d)
		}
		lt, lf := c.extractCondFacts(e.Left, ctx)
		shortCtx := ctx.clone()
		rCtx := ctx.clone()
		rCtx.pc = ctx.pc.Meet(lLbl)
		if e.Op == "and" {
			rCtx.facts = append(rCtx.facts, lt...)
		} else {
			rCtx.facts = append(rCtx.facts, lf...)
		}
		rIR, rTy := c.synthExpr(e.Right, rCtx)
		rIn, rLbl := spec.UnwrapLabel(c.resolveType(rTy, rCtx.k))
		if d := c.unify(rIn, &spec.TPrim{Kind: spec.PrimBool}, rCtx.k, rCtx.facts, e.Right.ExprSpan()); d != nil {
			c.addDiag(d)
		}
		// G3(c): Join short-circuit branch with right-hand branch so exits and linear delta are validated & propagated.
		resLbl := lLbl.Meet(rLbl).Meet(ctx.pc)
		c.mergeBranches(ctx, shortCtx, rCtx, e.Span)
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, resLbl)
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy

	case "prefer":
		lIR, lTy := c.synthExpr(e.Left, ctx)
		rIR, rTy := c.synthExpr(e.Right, ctx)
		lIn, lLbl := spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
		_, rLbl := spec.UnwrapLabel(c.resolveType(rTy, ctx.k))
		if opt, ok := lIn.(*spec.TOption); ok {
			joined, d := c.joinTypes(opt.Elem, rTy, ctx.k, ctx.facts, e.Span)
			if d != nil {
				c.addDiag(d)
				joined = opt.Elem
			}
			resTy := spec.WrapLabel(unwrapNoLabel(joined), lLbl.Meet(rLbl).Meet(ctx.pc))
			return &spec.IRPrim{Op: "prefer", Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
		}
		joined, d := c.joinTypes(lTy, rTy, ctx.k, ctx.facts, e.Span)
		if d != nil {
			c.addDiag(d)
			joined = lTy
		}
		return &spec.IRPrim{Op: "prefer", Args: []spec.ExprIR{lIR, rIR}, Type: joined, Span: e.Span}, joined

	case "contains":
		lIR, lTy := c.synthExpr(e.Left, ctx)
		rIR, rTy := c.synthExpr(e.Right, ctx)
		_, lLbl := spec.UnwrapLabel(lTy)
		_, rLbl := spec.UnwrapLabel(rTy)
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, lLbl.Meet(rLbl).Meet(ctx.pc))
		return &spec.IRPrim{Op: "contains", Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy

	case "==", "!=", "<", "<=", ">", ">=":
		return c.checkCompareOp(e, ctx)

	case "+", "-", "*", "/", "mod", "percent_of":
		return c.checkArithOp(e, ctx)
	}

	lIR, lTy := c.synthExpr(e.Left, ctx)
	rIR, _ := c.synthExpr(e.Right, ctx)
	c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "unsupported binary operator %q", e.Op))
	return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: lTy, Span: e.Span}, lTy
}

func (c *checker) checkCompareOp(e *spec.BinaryExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	lIR, lTy := c.synthExpr(e.Left, ctx)
	rIR, rTy := c.synthExpr(e.Right, ctx)
	lIn, lLbl := spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
	rIn, rLbl := spec.UnwrapLabel(c.resolveType(rTy, ctx.k))
	resLbl := lLbl.Meet(rLbl).Meet(ctx.pc)
	resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, resLbl)

	// Chapter 01 line 13: legacy `answer == call` on receipt names elaborates to same_tokens.
	if e.Op == "==" || e.Op == "!=" {
		if _, okL := lIn.(*spec.TRef); okL {
			if _, okR := rIn.(*spec.TRef); okR {
				op := "same_tokens"
				if e.Op == "!=" {
					op = "neq_tokens"
				}
				return &spec.IRPrim{Op: op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
			}
		}
	}

	// Comparing two Quantities: must have the SAME dimension (T03-08 admit 1s == 1000ms; T03-09 F4-UNIT).
	if ql, okL := lIn.(*spec.TQuantity); okL {
		if qr, okR := rIn.(*spec.TQuantity); okR {
			if d := c.unifyDim(ql.Dim, qr.Dim, e.Span); d != nil {
				c.addDiag(d)
			}
			return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
		}
	}

	// Comparing two Bytes/Ascii/Utf8 of same BytesKind or two Seqs of compatible elem type.
	if bl, okL := lIn.(*spec.TBytes); okL {
		if br, okR := rIn.(*spec.TBytes); okR && bl.Kind == br.Kind {
			return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
		}
	}
	if sl, okL := lIn.(*spec.TSeq); okL {
		if sr, okR := rIn.(*spec.TSeq); okR {
			if d := c.unify(sl.Elem, sr.Elem, ctx.k, ctx.facts, e.Span); d == nil {
				reqPred := spec.PredEq
				if e.Op != "==" && e.Op != "!=" {
					reqPred = spec.PredOrd
				}
				if !c.typeSatisfiesPredicate(sl.Elem, reqPred) {
					c.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "sequence element type %s does not satisfy %s", sl.Elem, reqPred))
				}
				return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
			}
		}
	}

	// General comparison: unify types (distinct opaque TaskId vs ActorId -> F4-TYPE T01-09; 65 vs "A" -> F4-TYPE T06-02).
	if d := c.unify(lIn, rIn, ctx.k, ctx.facts, e.Span); d != nil {
		c.addDiag(d)
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
	}
	reqPred := spec.PredEq
	if e.Op != "==" && e.Op != "!=" {
		reqPred = spec.PredOrd
	}
	resolved := c.resolveType(lIn, ctx.k)
	if !c.typeSatisfiesPredicate(resolved, reqPred) {
		c.addDiag(spec.NewDiag(
			spec.ErrType,
			e.Span,
			"type %s does not support %s (missing %s predicate)",
			resolved, e.Op, reqPred,
		))
	}
	return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
}

func (c *checker) checkArithOp(e *spec.BinaryExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	lIR, lTy := c.synthExpr(e.Left, ctx)
	rIR, rTy := c.synthExpr(e.Right, ctx)
	lIn, lLbl := spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
	rIn, rLbl := spec.UnwrapLabel(c.resolveType(rTy, ctx.k))
	resLbl := lLbl.Meet(rLbl).Meet(ctx.pc)

	// Instant subtraction: Instant<Clock> - Instant<Clock> -> Quantity<ms, ...>
	if e.Op == "-" {
		if il, okL := lIn.(*spec.TInstant); okL {
			if ir, okR := rIn.(*spec.TInstant); okR {
				if d := c.unifyScope(il.Clock, ir.Clock, e.Span); d != nil {
					c.addDiag(d)
				}
				resTy := spec.WrapLabel(&spec.TQuantity{
					Dim:  spec.DimBase(spec.DimBaseMS),
					Low:  spec.NatConst(0),
					High: spec.NatConst(math.MaxUint64),
				}, resLbl)
				return &spec.IRPrim{Op: "-", Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
			}
		}
	}
	// Instant + Duration(ms) -> Instant<Clock>
	if e.Op == "+" {
		if il, okL := lIn.(*spec.TInstant); okL {
			if qr, okR := rIn.(*spec.TQuantity); okR {
				if d := c.unifyDim(qr.Dim, spec.DimBase(spec.DimBaseMS), e.Span); d != nil {
					c.addDiag(d)
				}
				resTy := spec.WrapLabel(il, resLbl)
				return &spec.IRPrim{Op: "+", Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
			}
		}
	}

	ql, okL := lIn.(*spec.TQuantity)
	qr, okR := rIn.(*spec.TQuantity)
	if !okL || !okR {
		// Allow TFin to decay to Quantity<One, 0, N-1> in arithmetic if needed.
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
		c.addDiag(spec.NewDiag(
			spec.ErrType,
			e.Span,
			"operator %q requires numeric Quantity operands, got %s and %s",
			e.Op, lIn, rIn,
		))
		u := spec.NewUInt()
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: u, Span: e.Span}, u
	}

	var pids []string
	switch e.Op {
	case "+":
		if d := c.unifyDim(ql.Dim, qr.Dim, e.Span); d != nil {
			c.addDiag(d)
			resTy := spec.WrapLabel(ql, resLbl)
			return &spec.IRPrim{Op: "+", Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
		}
		lo := ql.Low.Add(qr.Low)
		hi := ql.High.Add(qr.High)
		// Prove upper bound fits in 0..2^64-1 (T03-12: MaxUint64 + 1 -> F4-BOUND!).
		pid, okP, diag := c.proveConstraint(ctx.facts, spec.CLeq(hi, spec.NatConst(math.MaxUint64)), e.Span)
		if !okP {
			c.addDiag(diag)
		} else {
			pids = append(pids, pid)
		}
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: ql.Dim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: "+", Args: []spec.ExprIR{lIR, rIR}, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "-":
		if d := c.unifyDim(ql.Dim, qr.Dim, e.Span); d != nil {
			c.addDiag(d)
			resTy := spec.WrapLabel(ql, resLbl)
			return &spec.IRPrim{Op: "-", Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
		}
		// Require proof that left >= right (via interval or bivariate facts).
		goal := spec.CLeq(qr.High, ql.Low)
		if ln, lok := c.exprToNat(e.Left, ctx); lok {
			if rn, rok := c.exprToNat(e.Right, ctx); rok {
				goal = spec.CLeq(rn, ln)
			}
		}
		pid, okP, diag := c.proveConstraint(ctx.facts, goal, e.Span)
		if !okP {
			c.addDiag(diag)
		} else {
			pids = append(pids, pid)
		}
		lo := spec.NatConst(0)
		if lv, lok := ql.Low.Sub(qr.High).IsConst(); lok && lv.Sign() > 0 {
			lo = spec.NatBig(lv)
		}
		hi := ql.High.Sub(qr.Low)
		if hv, hok := hi.IsConst(); hok && hv.Sign() < 0 {
			hi = spec.NatConst(0)
		}
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: ql.Dim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: "-", Args: []spec.ExprIR{lIR, rIR}, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "*":
		resDim := ql.Dim.Mul(qr.Dim)
		aLo, aLoC := ql.Low.IsConst()
		aHi, aHiC := ql.High.IsConst()
		bLo, bLoC := qr.Low.IsConst()
		bHi, bHiC := qr.High.IsConst()
		var lo, hi spec.NatExpr
		if aLoC && aHiC && bLoC && bHiC {
			loVal := new(big.Int).Mul(aLo, bLo)
			hiVal := new(big.Int).Mul(aHi, bHi)
			if hiVal.Cmp(maxUInt64Big) > 0 {
				c.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "multiplication upper bound %s exceeds UInt64 max", hiVal))
				hiVal = new(big.Int).Set(maxUInt64Big)
			}
			lo = spec.NatBig(loVal)
			hi = spec.NatBig(hiVal)
		} else {
			var ok1, ok2 bool
			lo, ok1 = ql.Low.MulAffine(qr.Low)
			hi, ok2 = ql.High.MulAffine(qr.High)
			if !ok1 || !ok2 {
				c.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "nonlinear multiplication outside affine index language; use checked_mul"))
				lo = spec.NatConst(0)
				hi = spec.NatConst(math.MaxUint64)
			} else {
				pid, okP, diag := c.proveConstraint(ctx.facts, spec.CLeq(hi, spec.NatConst(math.MaxUint64)), e.Span)
				if !okP {
					c.addDiag(diag)
				} else {
					pids = append(pids, pid)
				}
			}
		}
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: resDim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: "*", Args: []spec.ExprIR{lIR, rIR}, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "/", "mod":
		// G5: mod requires operands to share the same dimension (F4-UNIT).
		if e.Op == "mod" {
			if d := c.unifyDim(ql.Dim, qr.Dim, e.Span); d != nil {
				c.addDiag(d)
			}
		}
		// Prove divisor >= 1.
		divGoal := spec.CLeq(spec.NatConst(1), qr.Low)
		if rn, rok := c.exprToNat(e.Right, ctx); rok {
			divGoal = spec.CLeq(spec.NatConst(1), rn)
		}
		pid, okP, diag := c.proveConstraint(ctx.facts, divGoal, e.Span)
		if !okP {
			c.addDiag(diag)
		} else {
			pids = append(pids, pid)
		}
		resDim := ql.Dim.Div(qr.Dim)
		if e.Op == "mod" {
			resDim = ql.Dim
		}
		lo := spec.NatConst(0)
		hi := ql.High
		aLo, aLoC := ql.Low.IsConst()
		aHi, aHiC := ql.High.IsConst()
		bLo, bLoC := qr.Low.IsConst()
		bHi, bHiC := qr.High.IsConst()
		if e.Op == "/" && aLoC && aHiC && bLoC && bHiC && bLo.Sign() > 0 && bHi.Sign() > 0 {
			lo = spec.NatBig(new(big.Int).Quo(aLo, bHi))
			hi = spec.NatBig(new(big.Int).Quo(aHi, bLo))
		}
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: resDim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "percent_of":
		// Chapter 03: Left must be Percent, right ordinary quantity. Result = [floor(ac/100), floor(bd/100)] in right's Dim.
		if !ql.Dim.IsPercent() {
			c.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "percent_of requires Percent on left, got %s", ql.Dim))
		}
		if qr.Dim.IsPercent() {
			c.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "percent_of requires an ordinary quantity on right, got Percent"))
		}
		lo := spec.NatConst(0)
		hi := spec.NatConst(math.MaxUint64)
		aLo, aLoC := ql.Low.IsConst()
		aHi, aHiC := ql.High.IsConst()
		bLo, bLoC := qr.Low.IsConst()
		bHi, bHiC := qr.High.IsConst()
		if aLoC && aHiC && bLoC && bHiC {
			hundred := big.NewInt(100)
			loVal := new(big.Int).Quo(new(big.Int).Mul(aLo, bLo), hundred)
			hiVal := new(big.Int).Quo(new(big.Int).Mul(aHi, bHi), hundred)
			if hiVal.Cmp(maxUInt64Big) > 0 {
				c.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "percent_of upper bound %s exceeds UInt64 max", hiVal))
				hiVal = new(big.Int).Set(maxUInt64Big)
			}
			lo = spec.NatBig(loVal)
			hi = spec.NatBig(hiVal)
		}
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: qr.Dim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: "percent_of", Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
	}

	return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: ql, Span: e.Span}, ql
}

func (c *checker) checkUnaryExpr(e *spec.UnaryExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	switch e.Op {
	case "not":
		subIR, subTy := c.synthExpr(e.Expr, ctx)
		in, lbl := spec.UnwrapLabel(c.resolveType(subTy, ctx.k))
		if d := c.unify(in, &spec.TPrim{Kind: spec.PrimBool}, ctx.k, ctx.facts, e.Span); d != nil {
			c.addDiag(d)
		}
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, lbl.Meet(ctx.pc))
		return &spec.IRPrim{Op: "not", Args: []spec.ExprIR{subIR}, Type: resTy, Span: e.Span}, resTy

	case "move":
		return c.synthExpr(e.Expr, ctx)

	case "try":
		subIR, subTy := c.synthExpr(e.Expr, ctx)
		in, lbl := spec.UnwrapLabel(c.resolveType(subTy, ctx.k))
		rt, ok := in.(*spec.TResult)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "try requires a Result<Ok, Err> expression, got %s", subTy))
			return subIR, subTy
		}
		// T04-04: cannot silently discard a linear error payload on try without transfer/handler!
		errDisc := c.typeDiscipline(rt.Err)
		failCode := rt.Err.String()
		c.recordEffect(ctx, spec.Effect{Kind: spec.EffFail, Index: failCode}, e.Span)

		failState := ctx.snapshotExitState(lbl)
		failState.PC = ctx.pc.Meet(lbl)
		c.applyUsingCleanups(&failState, ctx.usingSlots, e.Span)
		if errDisc == spec.UseLinear {
			// Record linear error origin on the Fail exit so that if unhandled at function
			// boundary (not caught by recourse or transferred), CheckDischarged rejects it (F4-USE T04-04)!
			errOrig := c.freshOrigin("try_err")
			failState.Live[errOrig] = spec.ResourceEntry{
				Origin:     errOrig,
				Binding:    "try_err",
				Type:       rt.Err,
				Discipline: spec.UseLinear,
				Span:       e.Span,
			}
		}
		c.addExit(ctx, spec.FailExit(failCode), failState, e.Span)
		// Control path after try is tainted by success bit label.
		ctx.pc = ctx.pc.Meet(lbl)
		resTy := spec.WrapLabel(rt.Ok, lbl.Meet(ctx.pc))
		return &spec.IRPrim{
			Op:      "try",
			Args:    []spec.ExprIR{subIR},
			Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: failCode}}, ""),
			Type:    resTy,
			Span:    e.Span,
		}, resTy

	case "-":
		subIR, subTy := c.synthExpr(e.Expr, ctx)
		c.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Fari 4 quantities are unsigned; unary negation is not permitted"))
		return &spec.IRPrim{Op: "neg", Args: []spec.ExprIR{subIR}, Type: subTy, Span: e.Span}, subTy
	}

	subIR, subTy := c.synthExpr(e.Expr, ctx)
	c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "unsupported unary operator %q", e.Op))
	return subIR, subTy
}
