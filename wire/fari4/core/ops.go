package core

import (
	"math"
	"math/big"

	"github.com/WillBeebe/fari/wire/fari4/core/internal/corepolicy"
	"github.com/WillBeebe/fari/wire/fari4/spec"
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

// A printable string literal can spell a UTF-8 operand when compared against a
// UTF-8 value, matching typed bindings and literal patterns. Raw bytes stay distinct.
func utf8ExpectedForCompare(other spec.Type) spec.Type {
	if tb, ok := other.(*spec.TBytes); ok && tb.Kind == spec.BytesUtf8 {
		return tb
	}
	return nil
}

func (c *checker) checkCompareOp(e *spec.BinaryExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	_, leftStr := e.Left.(*spec.StringLitExpr)
	_, rightStr := e.Right.(*spec.StringLitExpr)

	var lIR, rIR spec.ExprIR
	var lTy, rTy spec.Type
	var lIn, rIn spec.Type
	var lLbl, rLbl spec.Label

	if leftStr && !rightStr {
		rIR, rTy = c.synthExpr(e.Right, ctx)
		rIn, rLbl = spec.UnwrapLabel(c.resolveType(rTy, ctx.k))
		lIR, lTy = c.elaborateExpr(e.Left, ctx, utf8ExpectedForCompare(rIn))
		lIn, lLbl = spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
	} else {
		lIR, lTy = c.synthExpr(e.Left, ctx)
		lIn, lLbl = spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
		var rExpected spec.Type
		if rightStr {
			rExpected = utf8ExpectedForCompare(lIn)
		}
		rIR, rTy = c.elaborateExpr(e.Right, ctx, rExpected)
		rIn, rLbl = spec.UnwrapLabel(c.resolveType(rTy, ctx.k))
		if leftStr && rightStr {
			if bl, ok := lIn.(*spec.TBytes); ok && bl.Kind == spec.BytesAscii {
				if exp := utf8ExpectedForCompare(rIn); exp != nil {
					lIR, lTy = c.elaborateExpr(e.Left, ctx, exp)
					lIn, lLbl = spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
				}
			}
		}
	}
	resLbl := lLbl.Meet(rLbl).Meet(ctx.pc)
	resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, resLbl)

	ir := &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}

	_, leftRef := lIn.(*spec.TRef)
	_, rightRef := rIn.(*spec.TRef)
	ql, _ := lIn.(*spec.TQuantity)
	qr, _ := rIn.(*spec.TQuantity)
	bl, _ := lIn.(*spec.TBytes)
	br, _ := rIn.(*spec.TBytes)
	sl, _ := lIn.(*spec.TSeq)
	sr, _ := rIn.(*spec.TSeq)
	plan, err := corepolicy.ComparisonRule(e.Op, leftRef && rightRef, ql != nil && qr != nil,
		bl != nil && br != nil && bl.Kind == br.Kind, sl != nil && sr != nil)
	if err != nil {
		c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "invalid comparison operator %q: %v", e.Op, err))
		return ir, resTy
	}
	reqPred := spec.PredEq
	if plan.Ordered() {
		reqPred = spec.PredOrd
	}
	switch plan.Action() {
	case corepolicy.CompareActionSameTokens:
		ir.Op = "same_tokens"
		return ir, resTy
	case corepolicy.CompareActionDifferentTokens:
		ir.Op = "neq_tokens"
		return ir, resTy
	case corepolicy.CompareActionUnifyDimensions:
		if d := c.unifyDim(ql.Dim, qr.Dim, e.Span); d != nil {
			c.addDiag(d)
		}
		return ir, resTy
	case corepolicy.CompareActionCompareBytes:
		return ir, resTy
	case corepolicy.CompareActionCompareElements:
		// Incompatible elements fall through to whole-type unification for diagnostics.
		if d := c.unify(sl.Elem, sr.Elem, ctx.k, ctx.facts, e.Span); d == nil {
			if !c.typeSatisfiesPredicate(sl.Elem, reqPred) {
				c.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "sequence element type %s does not satisfy %s", sl.Elem, reqPred))
			}
			return ir, resTy
		}
	}

	if d := c.unify(lIn, rIn, ctx.k, ctx.facts, e.Span); d != nil {
		c.addDiag(d)
		return ir, resTy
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
	return ir, resTy
}

// Keep symbolic bounds and clock identities on the host. The Fari rule chooses
// the valid operation, including where a Fin<N> can stand for [0, N-1].
type arithmeticOperand struct {
	kind     corepolicy.Operand
	quantity *spec.TQuantity
	instant  *spec.TInstant
}

func arithmeticInput(t spec.Type) arithmeticOperand {
	switch x := t.(type) {
	case *spec.TInstant:
		return arithmeticOperand{kind: corepolicy.OperandTimePoint, instant: x}
	case *spec.TQuantity:
		return arithmeticOperand{kind: corepolicy.OperandAmount, quantity: x}
	case *spec.TFin:
		return arithmeticOperand{kind: corepolicy.OperandFiniteIndex, quantity: spec.NewRange(spec.NatConst(0), x.N.Sub(spec.NatConst(1)))}
	default:
		return arithmeticOperand{kind: corepolicy.OperandNonNumeric}
	}
}

// quantityDimension executes the unit rule on symbolic dimensions. The bool
// tells infix arithmetic whether to continue with interval proofs.
func (c *checker) quantityDimension(name string, rule corepolicy.Arithmetic, checked bool, left, right spec.Dim, span spec.Span) (spec.Dim, bool) {
	plan, err := corepolicy.QuantityDimensions(rule, checked, left.IsPercent(), right.IsPercent())
	if err != nil {
		c.addDiag(spec.NewDiag(spec.ErrUnit, span, "invalid dimension rule for %q: %v", name, err))
		return spec.DimOne(), false
	}
	switch plan.Action() {
	case corepolicy.UnitActionUnify:
		if d := c.unifyDim(left, right, span); d != nil {
			c.addDiag(d)
			return left, !plan.StopOnMismatch()
		}
		return left, true
	case corepolicy.UnitActionMultiply:
		return left.Mul(right), true
	case corepolicy.UnitActionDivide:
		return left.Div(right), true
	case corepolicy.UnitActionScale:
		if plan.BadLeftPercent() {
			c.addDiag(spec.NewDiag(spec.ErrUnit, span, "%s requires Percent on left, got %s", name, left))
		}
		if plan.BadRightPercent() {
			c.addDiag(spec.NewDiag(spec.ErrUnit, span, "%s requires an ordinary quantity on right, got Percent", name))
		}
		return right, true
	default:
		c.addDiag(spec.NewDiag(spec.ErrUnit, span, "no quantity dimension rule for %q", name))
		return spec.DimOne(), false
	}
}

func (c *checker) checkArithOp(e *spec.BinaryExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	lIR, lTy := c.synthExpr(e.Left, ctx)
	rIR, rTy := c.synthExpr(e.Right, ctx)
	lIn, lLbl := spec.UnwrapLabel(c.resolveType(lTy, ctx.k))
	rIn, rLbl := spec.UnwrapLabel(c.resolveType(rTy, ctx.k))
	resLbl := lLbl.Meet(rLbl).Meet(ctx.pc)

	left, right := arithmeticInput(lIn), arithmeticInput(rIn)
	rule, err := corepolicy.ArithmeticRule(e.Op, left.kind, right.kind)
	switch rule {
	case corepolicy.ArithmeticElapsed:
		if d := c.unifyScope(left.instant.Clock, right.instant.Clock, e.Span); d != nil {
			c.addDiag(d)
		}
		resTy := spec.WrapLabel(&spec.TQuantity{
			Dim:  spec.DimBase(spec.DimBaseMS),
			Low:  spec.NatConst(0),
			High: spec.NatConst(math.MaxUint64),
		}, resLbl)
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
	case corepolicy.ArithmeticAdvance:
		if d := c.unifyDim(right.quantity.Dim, spec.DimBase(spec.DimBaseMS), e.Span); d != nil {
			c.addDiag(d)
		}
		resTy := spec.WrapLabel(left.instant, resLbl)
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
	}

	ql, qr := left.quantity, right.quantity
	if err != nil || rule == corepolicy.ArithmeticInvalid || ql == nil || qr == nil {
		c.addDiag(spec.NewDiag(
			spec.ErrType,
			e.Span,
			"operator %q requires numeric Quantity operands, got %s and %s",
			e.Op, lIn, rIn,
		))
		u := spec.NewUInt()
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: u, Span: e.Span}, u
	}

	resDim, proceed := c.quantityDimension(e.Op, rule, false, ql.Dim, qr.Dim, e.Span)
	if !proceed {
		resTy := spec.WrapLabel(ql, resLbl)
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, Type: resTy, Span: e.Span}, resTy
	}
	var pids []string
	switch rule {
	case corepolicy.ArithmeticSum:
		lo := ql.Low.Add(qr.Low)
		hi := ql.High.Add(qr.High)
		// Prove upper bound fits in 0..2^64-1 (T03-12: MaxUint64 + 1 -> F4-BOUND!).
		pid, okP, diag := c.proveConstraint(ctx.facts, spec.CLeq(hi, spec.NatConst(math.MaxUint64)), e.Span)
		if !okP {
			c.addDiag(diag)
		} else {
			pids = append(pids, pid)
		}
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: resDim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: "+", Args: []spec.ExprIR{lIR, rIR}, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case corepolicy.ArithmeticDifference:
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
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: resDim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: "-", Args: []spec.ExprIR{lIR, rIR}, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case corepolicy.ArithmeticProduct:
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

	case corepolicy.ArithmeticQuotient, corepolicy.ArithmeticRemainder:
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
		lo := spec.NatConst(0)
		hi := ql.High
		aLo, aLoC := ql.Low.IsConst()
		aHi, aHiC := ql.High.IsConst()
		bLo, bLoC := qr.Low.IsConst()
		bHi, bHiC := qr.High.IsConst()
		if rule == corepolicy.ArithmeticQuotient && aLoC && aHiC && bLoC && bHiC && bLo.Sign() > 0 && bHi.Sign() > 0 {
			lo = spec.NatBig(new(big.Int).Quo(aLo, bHi))
			hi = spec.NatBig(new(big.Int).Quo(aHi, bLo))
		}
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: resDim, Low: lo, High: hi}, resLbl)
		return &spec.IRPrim{Op: e.Op, Args: []spec.ExprIR{lIR, rIR}, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case corepolicy.ArithmeticPercentage:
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
		resTy := spec.WrapLabel(&spec.TQuantity{Dim: resDim, Low: lo, High: hi}, resLbl)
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
