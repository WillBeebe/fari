package ir

import (
	"math"
	"unicode/utf8"
)

const (
	childTarget uint32 = 1 << iota
	childCond
	childThen
	childElse
	childValue
	childLeft
	childRight
	childBody
	childInit
	childStep
	childClosure
	childKeyFn
	childCompArg
	childArgs
	childStmts
	childInits
	childFields
	childArms
	childCaptures
	childSelectArms
	childBranches
)

func allowedExprChildren(k ExprKind) (uint32, bool) {
	switch k {
	case ExprConst, ExprVar, ExprMove, ExprCopy, ExprDrop, ExprOptionNone:
		return 0, true
	case ExprLet:
		return childValue | childBody, true
	case ExprBlock:
		return childStmts | childBody | childValue, true
	case ExprIf:
		return childCond | childThen | childElse, true
	case ExprMatch:
		return childTarget | childValue | childArms, true
	case ExprReturn, ExprOptionSome, ExprResultOk, ExprResultErr, ExprPropagate,
		ExprCast, ExprFoldContinue, ExprFoldBreak, ExprBreak, ExprCheckpoint, ExprRestore:
		return childValue, true
	case ExprTuple, ExprContinue, ExprSeqLit, ExprCall:
		return childArgs, true
	case ExprTupleIndex, ExprField, ExprOptionIsSome, ExprCancel:
		return childTarget, true
	case ExprRecord:
		return childFields, true
	case ExprRecordUpdate:
		return childTarget | childFields, true
	case ExprChoice:
		return childArgs | childFields, true
	case ExprOptionUnwrapOr, ExprReconcile, ExprSend, ExprAsk:
		return childTarget | childValue, true
	case ExprJsonLit:
		return childValue | childArgs | childFields, true
	case ExprJsonOp, ExprStringOp, ExprBytesOp, ExprRegexOp, ExprTimeOp, ExprMillion8Op:
		return childTarget | childValue | childArgs, true
	case ExprUnary, ExprPerform:
		return childValue | childArgs, true
	case ExprBinary:
		return childLeft | childRight, true
	case ExprFold:
		return childTarget | childArgs | childInit | childStep, true
	case ExprRepeat:
		return childInits | childBody, true
	case ExprCollectionOp:
		return childTarget | childArgs | childClosure | childKeyFn, true
	case ExprMakeClosure:
		return childCaptures | childBody, true
	case ExprCallClosure:
		return childTarget | childArgs, true
	case ExprSpawn:
		return childInit, true
	case ExprSelect:
		return childSelectArms | childElse, true
	case ExprRace, ExprJoin, ExprQuorum:
		return childBranches, true
	case ExprDeadline:
		return childValue | childBody | childElse, true
	case ExprRetry:
		return childBody, true
	case ExprCompensate:
		return childValue | childCompArg, true
	default:
		return 0, false
	}
}

func (vs *verifyState) checkUnexpectedExprChildren(ctx *checkCtx, e *Expr) {
	allowed, known := allowedExprChildren(e.Kind)
	if !known {
		return
	}
	checkOne := func(bit uint32, name string, sub *Expr) {
		if sub != nil && allowed&bit == 0 {
			vs.checkExpr(ctx.clone(), sub)
			vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept %s operand", e.Kind, name))
		}
	}
	checkOne(childTarget, "target", e.Target)
	checkOne(childCond, "cond", e.Cond)
	checkOne(childThen, "then", e.Then)
	checkOne(childElse, "else", e.Else)
	checkOne(childValue, "value", e.Value)
	checkOne(childLeft, "left", e.Left)
	checkOne(childRight, "right", e.Right)
	checkOne(childBody, "body", e.Body)
	checkOne(childInit, "init", e.Init)
	checkOne(childStep, "step", e.Step)
	checkOne(childClosure, "closure", e.Closure)
	checkOne(childKeyFn, "key_fn", e.KeyFn)
	checkOne(childCompArg, "comp_arg", e.CompArg)
	if len(e.Args) > 0 && allowed&childArgs == 0 {
		for _, a := range e.Args {
			vs.checkExpr(ctx.clone(), a)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept args", e.Kind))
	}
	if len(e.Stmts) > 0 && allowed&childStmts == 0 {
		sc := ctx.clone()
		for _, st := range e.Stmts {
			vs.checkStmt(sc, st)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept stmts", e.Kind))
	}
	if len(e.Inits) > 0 && allowed&childInits == 0 {
		for _, in := range e.Inits {
			vs.checkExpr(ctx.clone(), in.Value)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept inits", e.Kind))
	}
	if len(e.Fields) > 0 && allowed&childFields == 0 {
		for _, f := range e.Fields {
			vs.checkExpr(ctx.clone(), f.Value)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept fields", e.Kind))
	}
	if len(e.Arms) > 0 && allowed&childArms == 0 {
		for _, arm := range e.Arms {
			vs.checkExpr(ctx.clone(), arm.Guard)
			vs.checkExpr(ctx.clone(), arm.Body)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept match arms", e.Kind))
	}
	if len(e.Captures) > 0 && allowed&childCaptures == 0 {
		for _, cb := range e.Captures {
			vs.checkExpr(ctx.clone(), cb.Value)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept captures", e.Kind))
	}
	if len(e.SelectArms) > 0 && allowed&childSelectArms == 0 {
		for _, sa := range e.SelectArms {
			vs.checkExpr(ctx.clone(), sa.Source)
			vs.checkExpr(ctx.clone(), sa.Guard)
			vs.checkExpr(ctx.clone(), sa.Body)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept select_arms", e.Kind))
	}
	if len(e.Branches) > 0 && allowed&childBranches == 0 {
		for _, br := range e.Branches {
			vs.checkExpr(ctx.clone(), br.Expr)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "expression %s does not accept branches", e.Kind))
	}
	vs.checkUnexpectedMillion8Fields(e)
}

func (vs *verifyState) checkExpr(ctx *checkCtx, e *Expr) *Type {
	if e == nil {
		return nil
	}
	if vs.exprDepth >= maxVerifyDepth {
		vs.addDiag(NewDiag(ErrLimit, e.Span, "expression nesting depth exceeds limit %d", maxVerifyDepth))
		return nil
	}
	if vs.activeExprs[e] {
		vs.addDiag(NewDiag(ErrRecur, e.Span, "cyclic expression pointer reference"))
		return nil
	}
	vs.activeExprs[e] = true
	vs.exprDepth++
	defer func() {
		vs.exprDepth--
		delete(vs.activeExprs, e)
	}()
	vs.checkUnexpectedExprChildren(ctx, e)
	var inferred *Type
	switch e.Kind {
	case ExprConst:
		inferred = vs.checkConstExpr(e)
	case ExprVar, ExprMove:
		b, ok := ctx.vars[e.Name]
		if !ok {
			vs.addDiag(NewDiag(ErrScope, e.Span, "undefined variable %q", e.Name))
			return nil
		}
		if b.use == UseLinear || b.use == UseAffine {
			if b.consumed {
				vs.addDiag(NewDiag(ErrUse, e.Span, "%s value %q has already been consumed", b.use, e.Name).WithRelated(b.span, "bound here"))
			} else {
				if ctx.guardMaxID > 0 && b.id <= ctx.guardMaxID {
					vs.addDiag(NewDiag(ErrUse, e.Span, "cannot consume %s value %q from outside guard", b.use, e.Name).WithRelated(b.span, "bound here"))
				} else if b.loopDepth < ctx.loopDepth {
					vs.addDiag(NewDiag(ErrUse, e.Span, "cannot consume outer %s value %q inside bounded loop", b.use, e.Name))
				}
				b.consumed = true
				act := "spend"
				if e.Kind == ExprMove {
					act = "move"
				}
				vs.ownership = append(vs.ownership, OwnershipEvent{
					Scope: ctx.scopeName(), Action: act, Name: e.Name, Type: b.typ.String(), Use: b.use, Span: e.Span,
				})
			}
		}
		inferred = b.typ
	case ExprCopy:
		b, ok := ctx.vars[e.Name]
		if !ok {
			vs.addDiag(NewDiag(ErrScope, e.Span, "undefined variable %q", e.Name))
			return nil
		}
		if b.use != UseReusable {
			vs.addDiag(NewDiag(ErrUse, e.Span, "cannot copy %s value %q", b.use, e.Name))
		}
		vs.ownership = append(vs.ownership, OwnershipEvent{
			Scope: ctx.scopeName(), Action: "copy", Name: e.Name, Type: b.typ.String(), Use: b.use, Span: e.Span,
		})
		inferred = b.typ
	case ExprDrop:
		b, ok := ctx.vars[e.Name]
		if !ok {
			vs.addDiag(NewDiag(ErrScope, e.Span, "undefined variable %q", e.Name))
			return TUnit()
		}
		if b.use == UseLinear {
			vs.addDiag(NewDiag(ErrUse, e.Span, "cannot implicitly drop linear value %q", e.Name))
		} else if b.use == UseAffine {
			if b.consumed {
				vs.addDiag(NewDiag(ErrUse, e.Span, "affine value %q has already been consumed", e.Name).WithRelated(b.span, "bound here"))
			} else if ctx.guardMaxID > 0 && b.id <= ctx.guardMaxID {
				vs.addDiag(NewDiag(ErrUse, e.Span, "cannot drop affine value %q from outside guard", e.Name).WithRelated(b.span, "bound here"))
			} else if b.loopDepth < ctx.loopDepth {
				vs.addDiag(NewDiag(ErrUse, e.Span, "cannot drop outer affine value %q inside bounded loop", e.Name))
			}
		}
		b.consumed = true
		vs.ownership = append(vs.ownership, OwnershipEvent{
			Scope: ctx.scopeName(), Action: "drop", Name: e.Name, Type: b.typ.String(), Use: b.use, Span: e.Span,
		})
		inferred = TUnit()
	case ExprLet:
		if e.Name == "" {
			vs.addDiag(NewDiag(ErrSyntax, e.Span, "let expression requires variable name"))
		}
		if e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "let binding %q requires non-nil value expression", e.Name))
			break
		}
		vt := vs.checkExpr(ctx, e.Value)
		bindT := vt
		var declaredT *Type
		if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
			declaredT = e.TypeArgs[0]
			vs.checkType(declaredT, e.Span, "let."+e.Name, map[string]bool{})
			bindT = declaredT
		} else if e.Body == nil && e.Type != nil && vs.resolveType(e.Type) != nil && vs.resolveType(e.Type).Kind != TypeUnit {
			// Statement-form ExprLet without Body; e.Type must still match TUnit() at outer check.
			declaredT = e.Type
		}
		if declaredT != nil && vt != nil && !vs.exprFitsType(e.Value, vt, declaredT) {
			vs.addDiag(NewDiag(ErrType, e.Span, "let binding %q type mismatch", e.Name).WithExpectedInferred(declaredT.String(), vt.String()))
		}
		u := vs.typeDiscipline(bindT)
		prev, hadPrev := ctx.vars[e.Name]
		newBind := &varBinding{id: vs.allocBindID(), typ: bindT, use: u, mutable: e.Mutable, span: e.Span, loopDepth: ctx.loopDepth}
		vs.ownership = append(vs.ownership, OwnershipEvent{
			Scope: ctx.scopeName(), Action: "bind", Name: e.Name, Type: bindT.String(), Use: u, Span: e.Span,
		})
		if e.Body != nil {
			letCtx := ctx.clone()
			letCtx.vars[e.Name] = newBind
			inferred = vs.checkExpr(letCtx, e.Body)
			if !letCtx.diverged && newBind.use == UseLinear && !letCtx.isBindingConsumed(e.Name, newBind) {
				vs.addDiag(NewDiag(ErrUse, e.Span, "linear binding %q is not consumed in let body", e.Name))
			}
			if cur, ok := letCtx.vars[e.Name]; ok && cur.id == newBind.id {
				delete(letCtx.vars, e.Name)
			}
			vs.checkUnconsumedLocalLinear(ctx, letCtx)
			ctx.propagateConsumptionFrom(letCtx)
			if letCtx.diverged {
				ctx.diverged = true
			}
		} else {
			if hadPrev {
				if prev.use == UseLinear && !prev.consumed {
					vs.addDiag(NewDiag(ErrUse, e.Span, "re-binding %q overwrites unconsumed linear value", e.Name).WithRelated(prev.span, "bound here"))
				} else {
					ctx.recordShadowedConsumed(prev)
				}
			}
			ctx.vars[e.Name] = newBind
			inferred = TUnit()
		}
	case ExprBlock:
		inferred = vs.checkBlockExpr(ctx, e)
	case ExprIf:
		if e.Cond == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "if expression requires non-nil condition"))
		} else {
			ct := vs.checkExpr(ctx, e.Cond)
			if ct != nil && vs.resolveType(ct).Kind != TypeBool {
				vs.addDiag(NewDiag(ErrType, e.Cond.Span, "if condition must be Bool, got %s", ct))
			}
		}
		if e.Then == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "if expression requires Then branch"))
			break
		}
		thenCtx := ctx.clone()
		elseCtx := ctx.clone()
		tt := vs.checkExpr(thenCtx, e.Then)
		vs.checkUnconsumedLocalLinear(ctx, thenCtx)
		if e.Else == nil {
			// Statement-form conditional: implicit else branch yields Unit.
			if tt != nil {
				if rtt := vs.resolveType(tt); rtt.Kind != TypeUnit && rtt.Kind != TypeNever {
					vs.addDiag(NewDiag(ErrType, e.Span, "if expression without else branch must yield Unit, got %s", tt))
				}
			}
			vs.mergeBranchConsumption(ctx, thenCtx, elseCtx, e.Span)
			inferred = TUnit()
		} else {
			et := vs.checkExpr(elseCtx, e.Else)
			vs.checkUnconsumedLocalLinear(ctx, elseCtx)
			if tt != nil && et != nil && !vs.typesMatch(tt, et) {
				vs.addDiag(NewDiag(ErrType, e.Span, "if branches return incompatible types").WithExpectedInferred(tt.String(), et.String()))
			}
			vs.mergeBranchConsumption(ctx, thenCtx, elseCtx, e.Span)
			if tt == nil || vs.resolveType(tt).Kind == TypeNever {
				inferred = et
			} else {
				inferred = tt
			}
		}
	case ExprMatch:
		inferred = vs.checkMatchExpr(ctx, e)
	case ExprReturn:
		if e.Value == nil {
			inferred = TUnit()
		} else {
			inferred = vs.checkExpr(ctx, e.Value)
		}
		if ctx.fn != nil && ctx.fn.Return != nil && inferred != nil && !vs.exprFitsType(e.Value, inferred, ctx.fn.Return) {
			vs.addDiag(NewDiag(ErrType, e.Span, "return type mismatch in %s", ctx.fn.Name).WithExpectedInferred(ctx.fn.Return.String(), inferred.String()))
		}
		vs.checkUnconsumedLinearFromDepth(ctx, 0, e.Span, "return")
		ctx.diverged = true
		inferred = TNever()
	case ExprTuple:
		elems := make([]*Type, len(e.Args))
		allOK := true
		for i, a := range e.Args {
			if a == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "tuple element %d must not be nil", i))
				allOK = false
				continue
			}
			et := vs.checkExpr(ctx, a)
			if et == nil {
				allOK = false
			}
			elems[i] = et
		}
		if allOK {
			inferred = TTuple(elems...)
		}
	case ExprTupleIndex:
		if e.Target == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "tuple_index requires non-nil target"))
			break
		}
		tt := vs.checkExpr(ctx, e.Target)
		rt := vs.resolveType(tt)
		if rt == nil || rt.Kind != TypeTuple || e.Index < 0 || e.Index >= len(rt.Elems) {
			vs.addDiag(NewDiag(ErrType, e.Span, "invalid tuple index %d on %s", e.Index, tt))
		} else {
			inferred = rt.Elems[e.Index]
		}
	case ExprRecord:
		inferred = vs.checkRecordExpr(ctx, e)
	case ExprRecordUpdate:
		inferred = vs.checkRecordUpdateExpr(ctx, e)
	case ExprField:
		if e.Target == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "field access %q requires non-nil Record target", e.Field))
			break
		}
		if e.Field == "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "field access requires non-empty field name"))
		}
		tt := vs.checkExpr(ctx, e.Target)
		rt := vs.resolveType(tt)
		if rt == nil || rt.Kind != TypeRecord {
			vs.addDiag(NewDiag(ErrType, e.Span, "field access %q requires Record, got %s", e.Field, tt))
		} else {
			found := false
			for _, f := range rt.Fields {
				if f.Name == e.Field {
					inferred = f.Type
					found = true
					break
				}
			}
			if !found {
				vs.addDiag(NewDiag(ErrType, e.Span, "unknown field %q on record %s", e.Field, rt.Name))
			}
		}
	case ExprChoice:
		inferred = vs.checkChoiceExpr(ctx, e)
	case ExprOptionSome:
		if e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "option_some requires a non-nil value"))
			break
		}
		vt := vs.checkExpr(ctx, e.Value)
		if vt != nil {
			inferred = TOption(vt)
		}
	case ExprOptionNone:
		if e.Type == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "option_none requires an Option<T> type annotation"))
		} else if rt := vs.resolveType(e.Type); rt == nil || rt.Kind != TypeOption {
			vs.addDiag(NewDiag(ErrType, e.Span, "option_none requires Option<T> type, got %s", e.Type))
		} else {
			inferred = e.Type
		}
	case ExprOptionIsSome:
		if e.Target == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "option_is_some requires non-nil Option target"))
		} else {
			ot := vs.checkExpr(ctx, e.Target)
			if ot == nil || vs.resolveType(ot).Kind != TypeOption {
				vs.addDiag(NewDiag(ErrType, e.Span, "option_is_some requires Option, got %s", ot))
			}
		}
		inferred = TBool()
	case ExprOptionUnwrapOr:
		if e.Target == nil || e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "option_unwrap_or requires non-nil target and fallback value"))
			break
		}
		ot := vs.checkExpr(ctx, e.Target)
		dt := vs.checkExpr(ctx, e.Value)
		rt := vs.resolveType(ot)
		if rt == nil || rt.Kind != TypeOption {
			vs.addDiag(NewDiag(ErrType, e.Span, "unwrap_or requires Option, got %s", ot))
		} else {
			if dt != nil && !vs.exprFitsType(e.Value, dt, rt.Elem) {
				vs.addDiag(NewDiag(ErrType, e.Span, "unwrap_or fallback type mismatch").WithExpectedInferred(rt.Elem.String(), dt.String()))
			}
			inferred = rt.Elem
		}
	case ExprResultOk:
		inferred = vs.checkResultCtorExpr(ctx, e, true)
	case ExprResultErr:
		inferred = vs.checkResultCtorExpr(ctx, e, false)
	case ExprPropagate:
		if e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "`?` propagation requires non-nil Result<T,E> operand"))
			break
		}
		vt := vs.checkExpr(ctx, e.Value)
		rvt := vs.resolveType(vt)
		if rvt == nil || rvt.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, e.Span, "`?` propagation requires Result<T,E>, got %s", vt))
		} else {
			var fnRet *Type
			if ctx.fn != nil {
				fnRet = vs.resolveType(ctx.fn.Return)
			}
			if fnRet == nil || fnRet.Kind != TypeResult {
				vs.addDiag(NewDiag(ErrType, e.Span, "`?` propagation requires enclosing function to return Result<_,E>"))
			} else if !vs.typesMatch(rvt.Err, fnRet.Err) {
				vs.addDiag(NewDiag(ErrType, e.Span, "`?` error type %s incompatible with function Result error %s", rvt.Err, fnRet.Err))
			}
			inferred = rvt.Elem
		}
		vs.checkUnconsumedLinearFromDepth(ctx, 0, e.Span, "`?` propagation")
	case ExprJsonLit:
		inferred = vs.checkJsonLitExpr(ctx, e)
	case ExprJsonOp:
		inferred = vs.checkJsonOpExpr(ctx, e)
	case ExprUnary:
		inferred = vs.checkUnaryExpr(ctx, e)
	case ExprBinary:
		inferred = vs.checkBinaryExpr(ctx, e)
	case ExprCast:
		if e.Value == nil || e.Type == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "cast requires non-nil value and target type"))
			break
		}
		ft := vs.checkExpr(ctx, e.Value)
		vs.checkType(e.Type, e.Span, "cast", map[string]bool{})
		if ft != nil {
			if !vs.isValidCast(ft, e.Type) {
				vs.addDiag(NewDiag(ErrType, e.Span, "invalid cast from %s to %s", ft, e.Type).
					WithExpectedInferred(e.Type.String(), ft.String()))
				break
			}
			inferred = e.Type
		}
	case ExprFold:
		inferred = vs.checkFoldExpr(ctx, e)
	case ExprFoldContinue, ExprFoldBreak:
		if !ctx.inFold {
			vs.addDiag(NewDiag(ErrScope, e.Span, "%s used outside fold body", e.Kind))
		}
		if e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s requires non-nil accumulator value", e.Kind))
			break
		}
		vt := vs.checkExpr(ctx, e.Value)
		if vt != nil && ctx.foldAccType != nil && !vs.exprFitsType(e.Value, vt, ctx.foldAccType) {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s value type does not match fold accumulator", e.Kind).
				WithExpectedInferred(ctx.foldAccType.String(), vt.String()))
		}
		if ctx.inFold {
			vs.checkUnconsumedLinearFromDepth(ctx, ctx.foldDepth, e.Span, string(e.Kind))
		}
		ctx.diverged = true
		inferred = TNever()
	case ExprRepeat:
		inferred = vs.checkRepeatExpr(ctx, e)
	case ExprBreak:
		if !ctx.inRepeat {
			vs.addDiag(NewDiag(ErrScope, e.Span, "break used outside repeat loop"))
		}
		var frame *repeatFrame
		if e.Label != "" {
			if !ctx.labels[e.Label] {
				vs.addDiag(NewDiag(ErrScope, e.Span, "break references unknown repeat label %q", e.Label))
			} else {
				frame = ctx.labelFrames[e.Label]
			}
		} else {
			frame = ctx.currentLoop
		}
		var valT *Type
		if e.Value == nil {
			valT = TUnit()
		} else {
			valT = vs.checkExpr(ctx, e.Value)
		}
		if frame != nil && valT != nil {
			if frame.expectedType != nil && !vs.exprFitsType(e.Value, valT, frame.expectedType) {
				vs.addDiag(NewDiag(ErrType, e.Span, "break value type mismatch with repeat loop").
					WithExpectedInferred(frame.expectedType.String(), valT.String()))
			}
			frame.breakTypes = append(frame.breakTypes, valT)
			frame.breakSpans = append(frame.breakSpans, e.Span)
		}
		if frame != nil {
			vs.checkUnconsumedLinearFromDepth(ctx, frame.loopDepth, e.Span, "break")
		}
		ctx.diverged = true
		inferred = TNever()
	case ExprContinue:
		if !ctx.inRepeat {
			vs.addDiag(NewDiag(ErrScope, e.Span, "continue used outside repeat loop"))
		}
		var frame *repeatFrame
		if e.Label != "" {
			if !ctx.labels[e.Label] {
				vs.addDiag(NewDiag(ErrScope, e.Span, "continue references unknown repeat label %q", e.Label))
			} else {
				frame = ctx.labelFrames[e.Label]
			}
		} else {
			frame = ctx.currentLoop
		}
		argTypes := make([]*Type, len(e.Args))
		for i, a := range e.Args {
			if a == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "continue argument %d must not be nil", i))
				continue
			}
			argTypes[i] = vs.checkExpr(ctx, a)
		}
		if frame != nil && len(e.Args) > 0 {
			if len(e.Args) != len(frame.inits) {
				vs.addDiag(NewDiag(ErrType, e.Span, "continue expects %d loop state args, got %d", len(frame.inits), len(e.Args)))
			} else {
				for i, at := range argTypes {
					if at != nil && frame.inits[i].Type != nil && !vs.exprFitsType(e.Args[i], at, frame.inits[i].Type) {
						vs.addDiag(NewDiag(ErrType, e.Args[i].Span, "continue argument %d (%s) type mismatch", i, frame.inits[i].Name).
							WithExpectedInferred(frame.inits[i].Type.String(), at.String()))
					}
				}
			}
		}
		if frame != nil {
			vs.checkUnconsumedLinearFromDepth(ctx, frame.loopDepth, e.Span, "continue")
		}
		ctx.diverged = true
		inferred = TNever()
	case ExprSeqLit:
		inferred = vs.checkSeqLitExpr(ctx, e)
	case ExprCollectionOp:
		inferred = vs.checkCollectionOpExpr(ctx, e)
	case ExprStringOp:
		inferred = vs.checkStringOpExpr(ctx, e)
	case ExprBytesOp:
		inferred = vs.checkBytesOpExpr(ctx, e)
	case ExprRegexOp:
		inferred = vs.checkRegexOpExpr(ctx, e)
	case ExprTimeOp:
		inferred = vs.checkTimeOpExpr(ctx, e)
	case ExprMillion8Op:
		inferred = vs.checkMillion8OpExpr(ctx, e)
	case ExprCall:
		inferred = vs.checkCallExpr(ctx, e)
	case ExprMakeClosure:
		inferred = vs.checkMakeClosureExpr(ctx, e)
	case ExprCallClosure:
		inferred = vs.checkCallClosureExpr(ctx, e)
	case ExprPerform:
		inferred = vs.checkPerformExpr(ctx, e)
	case ExprCheckpoint:
		inferred = vs.checkCheckpointExpr(ctx, e)
	case ExprRestore:
		inferred = vs.checkRestoreExpr(ctx, e)
	case ExprReconcile:
		inferred = vs.checkReconcileExpr(ctx, e)
	case ExprSpawn, ExprSend, ExprAsk, ExprSelect, ExprRace, ExprJoin, ExprQuorum,
		ExprDeadline, ExprRetry, ExprCompensate, ExprCancel:
		inferred = vs.checkOrchestrationExpr(ctx, e)
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown expression kind %q", e.Kind))
	}

	if e.Type != nil {
		vs.checkType(e.Type, e.Span, "expr", map[string]bool{})
		if inferred != nil && !vs.exprFitsType(e, inferred, e.Type) {
			vs.addDiag(NewDiag(ErrType, e.Span, "expression %s type annotation mismatch", e.Kind).
				WithExpectedInferred(e.Type.String(), inferred.String()))
		}
		if inferred == nil {
			return nil
		}
		return e.Type
	}
	return inferred
}

func (vs *verifyState) checkSeqLitExpr(ctx *checkCtx, e *Expr) *Type {
	if e.Capacity > 0 {
		vs.trackCollCap(e.Capacity)
	}
	var expectedElem *Type
	var seqType *Type
	if e.Type != nil {
		rt := vs.resolveType(e.Type)
		if rt == nil || rt.Kind != TypeSeq {
			vs.addDiag(NewDiag(ErrType, e.Span, "sequence literal requires Seq<T,Max> type, got %s", e.Type))
		} else {
			seqType = rt
			expectedElem = rt.Elem
			if rt.Max == 0 {
				vs.addDiag(NewDiag(ErrBound, e.Span, "sequence literal type must specify positive Max capacity"))
			}
			if e.Capacity > 0 && rt.Max > 0 && e.Capacity > rt.Max {
				vs.addDiag(NewDiag(ErrBound, e.Span, "sequence literal capacity %d exceeds Seq max %d", e.Capacity, rt.Max))
			}
			effectiveMax := rt.Max
			if e.Capacity > 0 && (effectiveMax == 0 || e.Capacity < effectiveMax) {
				effectiveMax = e.Capacity
			}
			if effectiveMax > 0 && uint64(len(e.Args)) > effectiveMax {
				vs.addDiag(NewDiag(ErrBound, e.Span, "sequence literal length %d exceeds capacity %d", len(e.Args), effectiveMax))
			}
			if uint64(len(e.Args)) < rt.Min {
				vs.addDiag(NewDiag(ErrBound, e.Span, "sequence literal length %d is below Seq min %d", len(e.Args), rt.Min))
			}
		}
	} else {
		if e.Capacity == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "sequence literal requires bounded Seq<T,Max> capacity"))
		} else if uint64(len(e.Args)) > e.Capacity {
			vs.addDiag(NewDiag(ErrBound, e.Span, "sequence literal length %d exceeds capacity %d", len(e.Args), e.Capacity))
		}
	}

	var elemT *Type
	for i, a := range e.Args {
		if a == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "sequence element %d must not be nil", i))
			continue
		}
		at := vs.checkExpr(ctx, a)
		if expectedElem != nil {
			if at != nil && !vs.exprFitsType(a, at, expectedElem) {
				vs.addDiag(NewDiag(ErrType, a.Span, "sequence element %d type mismatch", i).WithExpectedInferred(expectedElem.String(), at.String()))
			}
		} else if elemT == nil || (func() bool { re := vs.resolveType(elemT); return re != nil && re.Kind == TypeNever }()) {
			if at != nil {
				elemT = at
			}
		} else if at != nil && !vs.typesMatch(elemT, at) {
			vs.addDiag(NewDiag(ErrType, a.Span, "sequence element %d type mismatch", i).WithExpectedInferred(elemT.String(), at.String()))
		}
	}

	if e.Type != nil {
		if seqType == nil {
			return nil
		}
		return e.Type
	}
	if len(e.Args) == 0 {
		vs.addDiag(NewDiag(ErrType, e.Span, "empty sequence literal requires explicit Seq<T,Max> type annotation"))
		return nil
	}
	if elemT != nil && e.Capacity > 0 {
		return TSeq(elemT, 0, e.Capacity)
	}
	return nil
}

func (vs *verifyState) checkJsonLitExpr(ctx *checkCtx, e *Expr) *Type {
	switch e.JsonKind {
	case JsonMissing, JsonNull:
		if e.Value != nil || len(e.Args) > 0 || len(e.Fields) > 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "json %s literal does not accept value, args, or fields", e.JsonKind))
		}
	case JsonBool, JsonNumber, JsonString:
		if len(e.Args) > 0 || len(e.Fields) > 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "json %s literal does not accept args or fields", e.JsonKind))
		}
	case JsonArray:
		if e.Value != nil || len(e.Fields) > 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "json array literal does not accept value or fields"))
		}
	case JsonObject:
		if e.Value != nil || len(e.Args) > 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "json object literal does not accept value or args"))
		}
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "invalid or missing json literal kind %q", e.JsonKind))
		return nil
	}
	for i, a := range e.Args {
		if a == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "json array element %d must not be nil", i))
			continue
		}
		at := vs.checkExpr(ctx, a)
		if at != nil {
			if ok, reason := IsSerializable(vs.prog, at); !ok {
				vs.addDiag(NewDiag(ErrSerializable, a.Span, "json array element %d not serializable: %s", i, reason))
			} else if bad, reason := ContainsMillion8Type(vs.prog, at); bad {
				vs.addDiag(NewDiag(ErrSerializable, a.Span, "json array element %d rejected: %s", i, reason))
			}
		}
	}
	seenFields := make(map[string]bool, len(e.Fields))
	for _, f := range e.Fields {
		if f.Name == "" || seenFields[f.Name] {
			vs.addDiag(NewDiag(ErrKind, f.Span, "invalid or duplicate json object field %q", f.Name))
		}
		seenFields[f.Name] = true
		if f.Value == nil {
			vs.addDiag(NewDiag(ErrType, f.Span, "json object field %q requires non-nil value", f.Name))
			continue
		}
		ft := vs.checkExpr(ctx, f.Value)
		if ft != nil {
			if ok, reason := IsSerializable(vs.prog, ft); !ok {
				vs.addDiag(NewDiag(ErrSerializable, f.Span, "json object field %q not serializable: %s", f.Name, reason))
			} else if bad, reason := ContainsMillion8Type(vs.prog, ft); bad {
				vs.addDiag(NewDiag(ErrSerializable, f.Span, "json object field %q rejected: %s", f.Name, reason))
			}
		}
	}
	var valT *Type
	if e.Value != nil {
		valT = vs.checkExpr(ctx, e.Value)
		if valT != nil {
			if bad, reason := ContainsMillion8Type(vs.prog, valT); bad {
				vs.addDiag(NewDiag(ErrSerializable, e.Span, "json literal value rejected: %s", reason))
			}
			rvt := vs.resolveType(valT)
			if rvt != nil {
				switch e.JsonKind {
				case JsonBool:
					if rvt.Kind != TypeBool {
						vs.addDiag(NewDiag(ErrType, e.Span, "json bool literal requires Bool value, got %s", valT))
					}
				case JsonNumber:
					if !IsNumeric(rvt) {
						vs.addDiag(NewDiag(ErrType, e.Span, "json number literal requires numeric value, got %s", valT))
					}
				case JsonString:
					if rvt.Kind != TypeUtf8 {
						vs.addDiag(NewDiag(ErrType, e.Span, "json string literal requires Utf8 value, got %s", valT))
					}
				}
			}
		}
	}
	if e.Type != nil {
		rt := vs.resolveType(e.Type)
		if rt == nil || (rt.Kind != TypeJsonValue && rt.Kind != TypeJsonPresence) {
			vs.addDiag(NewDiag(ErrType, e.Span, "json literal requires JsonValue or JsonPresence type, got %s", e.Type))
			return nil
		}
		if e.JsonKind == JsonMissing && rt.Kind != TypeJsonPresence {
			vs.addDiag(NewDiag(ErrType, e.Span, "json missing literal requires JsonPresence type, got %s", e.Type))
			return nil
		}
		if rt.Kind == TypeJsonPresence && rt.Elem != nil {
			if bad, reason := ContainsMillion8Type(vs.prog, rt.Elem); bad {
				vs.addDiag(NewDiag(ErrSerializable, e.Span, "json presence element type rejected: %s", reason))
			}
		}
		if rt.Kind == TypeJsonPresence && e.JsonKind != JsonMissing && e.JsonKind != JsonNull && valT != nil && rt.Elem != nil {
			if !vs.exprFitsType(e.Value, valT, rt.Elem) {
				vs.addDiag(NewDiag(ErrType, e.Span, "json presence value type mismatch").WithExpectedInferred(rt.Elem.String(), valT.String()))
			}
		}
		return e.Type
	}
	if e.JsonKind == JsonMissing {
		return TJsonPresence(TJsonValue(32, 1024))
	}
	return TJsonValue(32, 1024)
}

func (vs *verifyState) checkCheckpointExpr(ctx *checkCtx, e *Expr) *Type {
	vs.requireEffect(ctx, string(EffCheckpoint), e.Span, "checkpoint")
	if e.Value == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "checkpoint requires non-nil state expression"))
		return nil
	}
	st := vs.checkExpr(ctx, e.Value)
	if st != nil {
		if ok, reason := IsSerializable(vs.prog, st); !ok {
			vs.addDiag(NewDiag(ErrSerializable, e.Span, "checkpoint state is not serializable: %s", reason))
		}
	}
	if e.Type == nil {
		return TUnit()
	}
	rt := vs.resolveType(e.Type)
	if rt == nil {
		return nil
	}
	isCheckpointCarrier := func(t *Type) bool {
		if t == nil {
			return false
		}
		return t.Kind == TypeUnit || t.Kind == TypeBytes || t.Kind == TypeRecord || (st != nil && vs.typesMatch(t, st))
	}
	valid := isCheckpointCarrier(rt)
	if !valid && rt.Kind == TypeResult {
		valid = isCheckpointCarrier(vs.resolveType(rt.Elem))
	}
	if !valid {
		vs.addDiag(NewDiag(ErrType, e.Span, "checkpoint result type must be Unit, Bytes, Record, or Result thereof, got %s", e.Type))
		return nil
	}
	if ok, reason := IsSerializable(vs.prog, e.Type); !ok {
		vs.addDiag(NewDiag(ErrSerializable, e.Span, "checkpoint result type is not serializable: %s", reason))
		return nil
	}
	return e.Type
}

func (vs *verifyState) checkRestoreExpr(ctx *checkCtx, e *Expr) *Type {
	vs.requireEffect(ctx, string(EffCheckpoint), e.Span, "restore")
	if e.Value == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "restore requires non-nil checkpoint expression"))
		return nil
	}
	vt := vs.checkExpr(ctx, e.Value)
	if vt != nil {
		rvt := vs.resolveType(vt)
		if rvt == nil || (rvt.Kind != TypeBytes && rvt.Kind != TypeUtf8 && rvt.Kind != TypeRecord) {
			vs.addDiag(NewDiag(ErrType, e.Span, "restore input must be Bytes, Utf8, or Record checkpoint, got %s", vt))
		} else if ok, reason := IsSerializable(vs.prog, vt); !ok {
			vs.addDiag(NewDiag(ErrSerializable, e.Span, "restore input is not serializable: %s", reason))
		}
	}
	if e.Type == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "restore requires explicit target state type annotation"))
		return nil
	}
	rt := vs.resolveType(e.Type)
	if rt == nil {
		return nil
	}
	stateT := e.Type
	if rt.Kind == TypeResult {
		stateT = rt.Elem
	}
	if rState := vs.resolveType(stateT); rState == nil || rState.Kind == TypeNever {
		vs.addDiag(NewDiag(ErrType, e.Span, "restore target state type cannot be Never"))
		return nil
	}
	if ok, reason := IsSerializable(vs.prog, stateT); !ok {
		vs.addDiag(NewDiag(ErrSerializable, e.Span, "restored state type is not serializable: %s", reason))
		return nil
	}
	return e.Type
}

func (vs *verifyState) checkReconcileExpr(ctx *checkCtx, e *Expr) *Type {
	vs.requireEffect(ctx, string(EffAwait), e.Span, "reconcile")
	if e.Target == nil || e.Value == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "reconcile requires non-nil ticket target and operation ID"))
		return nil
	}
	tt := vs.checkExpr(ctx, e.Target)
	vt := vs.checkExpr(ctx, e.Value)
	rtt := vs.resolveType(tt)
	if rtt == nil || rtt.Kind != TypeTicket {
		vs.addDiag(NewDiag(ErrType, e.Span, "reconcile target must be Ticket, got %s", tt))
		return nil
	}
	if vt != nil {
		rvt := vs.resolveType(vt)
		if rvt == nil || (rvt.Kind != TypeUtf8 && rvt.Kind != TypeBytes && !IsUInt(rvt)) {
			vs.addDiag(NewDiag(ErrType, e.Span, "reconcile operation ID must be Utf8, Bytes, or UInt, got %s", vt))
		}
	}
	if e.Type == nil {
		return TResult(rtt.Elem, TUnit())
	}
	resT := vs.resolveType(e.Type)
	if resT == nil {
		return nil
	}
	matchesTicketResult := func(cand *Type) bool {
		if cand == nil {
			return false
		}
		if vs.typesMatch(cand, rtt.Elem) {
			return true
		}
		rc := vs.resolveType(cand)
		return rc != nil && rc.Kind == TypeOption && vs.typesMatch(rc.Elem, rtt.Elem)
	}
	if matchesTicketResult(e.Type) {
		return e.Type
	}
	if resT.Kind == TypeResult && matchesTicketResult(resT.Elem) {
		return e.Type
	}
	vs.addDiag(NewDiag(ErrType, e.Span, "reconcile result type %s incompatible with ticket payload %s", e.Type, rtt.Elem).
		WithExpectedInferred(TResult(rtt.Elem, TUnit()).String(), e.Type.String()))
	return nil
}

func intBitWidth(k TypeKind) uint64 {
	switch k {
	case TypeInt8, TypeUInt8:
		return 8
	case TypeInt16, TypeUInt16:
		return 16
	case TypeInt32, TypeUInt32:
		return 32
	case TypeInt64, TypeUInt64:
		return 64
	default:
		return 0
	}
}

func (vs *verifyState) checkConstExpr(e *Expr) *Type {
	rt := vs.resolveType(e.Type)
	switch e.ConstKind {
	case ConstUnit:
		return TUnit()
	case ConstBool:
		return TBool()
	case ConstInt:
		target := TInt64()
		if rt != nil && IsSignedInt(rt) {
			target = e.Type
			switch rt.Kind {
			case TypeInt8:
				if e.IntVal < math.MinInt8 || e.IntVal > math.MaxInt8 {
					vs.addDiag(NewDiag(ErrBound, e.Span, "Int8 literal %d out of range [%d, %d]", e.IntVal, math.MinInt8, math.MaxInt8))
				}
			case TypeInt16:
				if e.IntVal < math.MinInt16 || e.IntVal > math.MaxInt16 {
					vs.addDiag(NewDiag(ErrBound, e.Span, "Int16 literal %d out of range [%d, %d]", e.IntVal, math.MinInt16, math.MaxInt16))
				}
			case TypeInt32:
				if e.IntVal < math.MinInt32 || e.IntVal > math.MaxInt32 {
					vs.addDiag(NewDiag(ErrBound, e.Span, "Int32 literal %d out of range [%d, %d]", e.IntVal, math.MinInt32, math.MaxInt32))
				}
			}
		}
		return target
	case ConstUInt:
		target := TUInt64()
		if rt != nil && IsUInt(rt) {
			target = e.Type
			switch rt.Kind {
			case TypeUInt8:
				if e.UintVal > math.MaxUint8 {
					vs.addDiag(NewDiag(ErrBound, e.Span, "UInt8 literal %d out of range [0, %d]", e.UintVal, math.MaxUint8))
				}
			case TypeUInt16:
				if e.UintVal > math.MaxUint16 {
					vs.addDiag(NewDiag(ErrBound, e.Span, "UInt16 literal %d out of range [0, %d]", e.UintVal, math.MaxUint16))
				}
			case TypeUInt32:
				if e.UintVal > math.MaxUint32 {
					vs.addDiag(NewDiag(ErrBound, e.Span, "UInt32 literal %d out of range [0, %d]", e.UintVal, math.MaxUint32))
				}
			}
		}
		return target
	case ConstFixed:
		if rt != nil && rt.Kind == TypeFixed {
			if e.Scale != 0 && e.Scale != rt.Scale {
				vs.addDiag(NewDiag(ErrType, e.Span, "Fixed literal scale %d mismatches type scale %d", e.Scale, rt.Scale))
			}
			return e.Type
		}
		ft := TFixed(e.Scale, 0, RoundHalfEven)
		vs.checkType(ft, e.Span, "const.fixed", map[string]bool{})
		return ft
	case ConstFloat64:
		var policy Float64Policy
		var ft *Type
		if rt != nil && rt.Kind == TypeFloat64 {
			ft = e.Type
			if rt.Float != nil {
				policy = *rt.Float
			}
		} else {
			policy = vs.prog.Profile.Float64
			ft = TFloat64(policy)
			vs.checkType(ft, e.Span, "const.float64", map[string]bool{})
		}
		if math.IsNaN(e.FloatVal) && policy.NaN == NaNReject {
			vs.addDiag(NewDiag(ErrFloat, e.Span, "NaN literal rejected under Float64 NaN=reject policy"))
		}
		if math.IsInf(e.FloatVal, 0) && policy.Inf == InfReject {
			vs.addDiag(NewDiag(ErrFloat, e.Span, "Inf literal rejected under Float64 Inf=reject policy"))
		}
		return ft
	case ConstTimestamp:
		if rt != nil && rt.Kind == TypeTimestamp {
			if e.TimeUnit != "" && e.TimeUnit != rt.Unit {
				vs.addDiag(NewDiag(ErrUnit, e.Span, "timestamp literal unit %q mismatches type unit %q", e.TimeUnit, rt.Unit))
			}
			return e.Type
		}
		tt := TTimestamp(e.TimeUnit)
		vs.checkType(tt, e.Span, "const.timestamp", map[string]bool{})
		return tt
	case ConstDuration:
		if rt != nil && rt.Kind == TypeDuration {
			if e.TimeUnit != "" && e.TimeUnit != rt.Unit {
				vs.addDiag(NewDiag(ErrUnit, e.Span, "duration literal unit %q mismatches type unit %q", e.TimeUnit, rt.Unit))
			}
			return e.Type
		}
		dt := TDuration(e.TimeUnit)
		vs.checkType(dt, e.Span, "const.duration", map[string]bool{})
		return dt
	case ConstString:
		if !utf8.ValidString(e.StrVal) {
			vs.addDiag(NewDiag(ErrSyntax, e.Span, "string literal is not valid UTF-8"))
		}
		if rt != nil && rt.Kind == TypeUtf8 {
			n := uint64(len(e.StrVal))
			if n > rt.Max {
				vs.addDiag(NewDiag(ErrBound, e.Span, "string literal length %d exceeds bound %d", len(e.StrVal), rt.Max))
			}
			if n < rt.Min {
				vs.addDiag(NewDiag(ErrBound, e.Span, "string literal length %d is below min bound %d", len(e.StrVal), rt.Min))
			}
			return e.Type
		}
		n := uint64(len(e.StrVal))
		if n == 0 {
			n = 1
		}
		return TUtf8(0, n)
	case ConstBytes:
		if rt != nil && rt.Kind == TypeBytes {
			n := uint64(len(e.BytesVal))
			if n > rt.Max {
				vs.addDiag(NewDiag(ErrBound, e.Span, "bytes literal length %d exceeds bound %d", len(e.BytesVal), rt.Max))
			}
			if n < rt.Min {
				vs.addDiag(NewDiag(ErrBound, e.Span, "bytes literal length %d is below min bound %d", len(e.BytesVal), rt.Min))
			}
			return e.Type
		}
		n := uint64(len(e.BytesVal))
		if n == 0 {
			n = 1
		}
		return TBytes(0, n)
	case ConstMillion8:
		return vs.checkConstMillion8(e)
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown constant kind %q", e.ConstKind))
		return nil
	}
}

func (vs *verifyState) checkRecordExpr(ctx *checkCtx, e *Expr) *Type {
	fieldTypes := make(map[string]*Type, len(e.Fields))
	fieldExprs := make(map[string]*Expr, len(e.Fields))
	seen := make(map[string]bool, len(e.Fields))
	for _, f := range e.Fields {
		if f.Name == "" {
			vs.addDiag(NewDiag(ErrKind, f.Span, "record literal field name must not be empty"))
		} else if seen[f.Name] {
			vs.addDiag(NewDiag(ErrKind, f.Span, "duplicate field %q in record literal", f.Name))
		}
		seen[f.Name] = true
		if f.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "record field %q requires non-nil value", f.Name))
			continue
		}
		fieldTypes[f.Name] = vs.checkExpr(ctx, f.Value)
		fieldExprs[f.Name] = f.Value
	}
	targetT := e.Type
	if targetT == nil && e.TypeName != "" {
		targetT = TNamed(e.TypeName)
	}
	rt := vs.resolveType(targetT)
	if rt == nil || rt.Kind != TypeRecord {
		vs.addDiag(NewDiag(ErrType, e.Span, "record construction requires Record type, got %s", targetT))
		return nil
	}
	if e.Type != nil && e.TypeName != "" && !vs.matchesTypeName(e.Type, e.TypeName) {
		vs.addDiag(NewDiag(ErrType, e.Span, "record type_name %q mismatches annotated record %s", e.TypeName, e.Type))
	}
	declared := make(map[string]*Type, len(rt.Fields))
	for _, df := range rt.Fields {
		declared[df.Name] = df.Type
		vt, ok := fieldTypes[df.Name]
		if !ok {
			vs.addDiag(NewDiag(ErrType, e.Span, "missing required field %q in record %s", df.Name, rt.Name))
		} else if vt != nil && df.Type != nil && !vs.exprFitsType(fieldExprs[df.Name], vt, df.Type) {
			vs.addDiag(NewDiag(ErrType, e.Span, "field %q in record %s type mismatch", df.Name, rt.Name).
				WithExpectedInferred(df.Type.String(), vt.String()))
		}
	}
	for _, f := range e.Fields {
		if _, ok := declared[f.Name]; !ok {
			vs.addDiag(NewDiag(ErrType, f.Span, "unknown field %q for record %s", f.Name, rt.Name))
		}
	}
	return targetT
}

func (vs *verifyState) checkRecordUpdateExpr(ctx *checkCtx, e *Expr) *Type {
	if e.Target == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "record_update requires non-nil Record target"))
		return nil
	}
	tt := vs.checkExpr(ctx, e.Target)
	rt := vs.resolveType(tt)
	if rt == nil || rt.Kind != TypeRecord {
		vs.addDiag(NewDiag(ErrType, e.Span, "record_update requires Record target, got %s", tt))
		for _, f := range e.Fields {
			vs.checkExpr(ctx, f.Value)
		}
		return nil
	}
	if e.TypeName != "" && !vs.matchesTypeName(tt, e.TypeName) {
		vs.addDiag(NewDiag(ErrType, e.Span, "record_update type_name %q mismatches target %s", e.TypeName, tt))
	}
	declared := make(map[string]*Type, len(rt.Fields))
	for _, df := range rt.Fields {
		declared[df.Name] = df.Type
	}
	seen := make(map[string]bool, len(e.Fields))
	for _, f := range e.Fields {
		if f.Name == "" {
			vs.addDiag(NewDiag(ErrKind, f.Span, "record_update field name must not be empty"))
		}
		if f.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "record_update field %q requires non-nil value", f.Name))
			continue
		}
		vt := vs.checkExpr(ctx, f.Value)
		if seen[f.Name] {
			vs.addDiag(NewDiag(ErrKind, f.Span, "duplicate field %q in record_update for %s", f.Name, rt.Name))
			continue
		}
		seen[f.Name] = true
		expected, ok := declared[f.Name]
		if !ok {
			vs.addDiag(NewDiag(ErrType, f.Span, "unknown field %q in record_update for %s", f.Name, rt.Name))
			continue
		}
		if vt != nil && expected != nil && !vs.exprFitsType(f.Value, vt, expected) {
			vs.addDiag(NewDiag(ErrType, f.Span, "record_update field %q type mismatch on %s", f.Name, rt.Name).
				WithExpectedInferred(expected.String(), vt.String()))
		}
	}
	return tt
}

func (vs *verifyState) checkResultCtorExpr(ctx *checkCtx, e *Expr, isOk bool) *Type {
	label := "result_err"
	if isOk {
		label = "result_ok"
	}
	if e.Value == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "%s requires a non-nil payload value", label))
		return nil
	}
	vt := vs.checkExpr(ctx, e.Value)
	if e.Type != nil {
		rt := vs.resolveType(e.Type)
		if rt == nil || rt.Kind != TypeResult {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s requires Result<T,E> type annotation, got %s", label, e.Type))
			return nil
		}
		expected := rt.Err
		if isOk {
			expected = rt.Elem
		}
		if vt != nil && expected != nil && !vs.exprFitsType(e.Value, vt, expected) {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s payload type mismatch", label).
				WithExpectedInferred(expected.String(), vt.String()))
		}
		return e.Type
	}
	if vt == nil {
		return nil
	}
	if isOk {
		return TResult(vt, TUnit())
	}
	return TResult(TUnit(), vt)
}

func (vs *verifyState) checkChoiceExpr(ctx *checkCtx, e *Expr) *Type {
	argTypes := make([]*Type, len(e.Args))
	for i, a := range e.Args {
		if a == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "choice variant %q argument %d must not be nil", e.Variant, i))
			continue
		}
		argTypes[i] = vs.checkExpr(ctx, a)
	}
	if len(e.Args) > 0 && len(e.Fields) > 0 {
		vs.addDiag(NewDiag(ErrSyntax, e.Span, "choice construction cannot mix positional Args and named Fields"))
	}
	targetT := e.Type
	if targetT == nil && e.TypeName != "" {
		targetT = TNamed(e.TypeName)
	}
	rt := vs.resolveType(targetT)
	if rt == nil || rt.Kind != TypeChoice {
		vs.addDiag(NewDiag(ErrType, e.Span, "choice construction requires Choice type, got %s", targetT))
		for _, init := range e.Fields {
			vs.checkExpr(ctx, init.Value)
		}
		return nil
	}
	if e.Type != nil && e.TypeName != "" && !vs.matchesTypeName(e.Type, e.TypeName) {
		vs.addDiag(NewDiag(ErrType, e.Span, "choice type_name %q mismatches annotated choice %s", e.TypeName, e.Type))
	}
	var matched *VariantDecl
	for i := range rt.Variants {
		if rt.Variants[i].Name == e.Variant {
			matched = &rt.Variants[i]
			break
		}
	}
	if matched == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "unknown variant %q on choice %s", e.Variant, rt.Name))
		for _, init := range e.Fields {
			vs.checkExpr(ctx, init.Value)
		}
		return nil
	}
	if len(e.Fields) > 0 {
		fMap := make(map[string]*Type, len(matched.Fields))
		for _, f := range matched.Fields {
			fMap[f.Name] = f.Type
		}
		seen := make(map[string]bool, len(e.Fields))
		for _, init := range e.Fields {
			if init.Name == "" {
				vs.addDiag(NewDiag(ErrKind, init.Span, "choice field name on variant %s.%s must not be empty", rt.Name, e.Variant))
			} else if seen[init.Name] {
				vs.addDiag(NewDiag(ErrKind, init.Span, "duplicate field %q on variant %s.%s", init.Name, rt.Name, e.Variant))
			}
			seen[init.Name] = true
			if init.Value == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "variant field %s.%s.%s requires non-nil value", rt.Name, e.Variant, init.Name))
				continue
			}
			vt := vs.checkExpr(ctx, init.Value)
			expected, ok := fMap[init.Name]
			if !ok {
				vs.addDiag(NewDiag(ErrType, init.Span, "unknown field %q on variant %s.%s", init.Name, rt.Name, e.Variant))
			} else if vt != nil && expected != nil && !vs.exprFitsType(init.Value, vt, expected) {
				vs.addDiag(NewDiag(ErrType, init.Span, "variant field %s.%s.%s type mismatch", rt.Name, e.Variant, init.Name).
					WithExpectedInferred(expected.String(), vt.String()))
			}
		}
		for _, f := range matched.Fields {
			if !seen[f.Name] {
				vs.addDiag(NewDiag(ErrType, e.Span, "missing required field %q on variant %s.%s", f.Name, rt.Name, e.Variant))
			}
		}
	} else if len(argTypes) != len(matched.Fields) {
		vs.addDiag(NewDiag(ErrType, e.Span, "variant %s.%s expects %d args, got %d", rt.Name, e.Variant, len(matched.Fields), len(argTypes)))
	} else {
		for i, at := range argTypes {
			if e.Args[i] != nil && at != nil && matched.Fields[i].Type != nil && !vs.exprFitsType(e.Args[i], at, matched.Fields[i].Type) {
				vs.addDiag(NewDiag(ErrType, e.Span, "variant %s.%s arg %d type mismatch", rt.Name, e.Variant, i).
					WithExpectedInferred(matched.Fields[i].Type.String(), at.String()))
			}
		}
	}
	return targetT
}

func (vs *verifyState) checkUnaryExpr(ctx *checkCtx, e *Expr) *Type {
	if (e.Value != nil && len(e.Args) > 0) || len(e.Args) > 1 {
		for _, extra := range e.Args {
			vs.checkExpr(ctx.clone(), extra)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "unary %s expects exactly 1 operand", e.UnaryOp))
	}
	arg := e.Value
	if arg == nil && len(e.Args) > 0 {
		arg = e.Args[0]
	}
	if arg == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "unary %s requires non-nil operand", e.UnaryOp))
		return nil
	}
	at := vs.checkExpr(ctx, arg)
	rat := vs.resolveType(at)
	if rat == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "unary %s operand has unknown type", e.UnaryOp))
		return nil
	}
	switch e.UnaryOp {
	case OpNot:
		if rat.Kind != TypeBool {
			vs.addDiag(NewDiag(ErrType, e.Span, "logical not requires Bool, got %s", at))
			return nil
		}
		return TBool()
	case OpNeg, OpAbs:
		if !IsSignedInt(rat) && rat.Kind != TypeFixed && rat.Kind != TypeFloat64 && rat.Kind != TypeDuration {
			vs.addDiag(NewDiag(ErrType, e.Span, "unary %s requires signed numeric or duration type, got %s", e.UnaryOp, at))
			return nil
		}
		return at
	case OpBitNot:
		if !IsInt(rat) {
			vs.addDiag(NewDiag(ErrType, e.Span, "bitwise not requires integer type, got %s", at))
			return nil
		}
		return at
	case OpFloatIsNaN, OpFloatIsInf:
		if rat.Kind != TypeFloat64 {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s requires Float64, got %s", e.UnaryOp, at))
			return nil
		}
		return TBool()
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown unary op %q", e.UnaryOp))
		return nil
	}
}

func (vs *verifyState) checkBinaryExpr(ctx *checkCtx, e *Expr) *Type {
	if !isValidOverflow(e.Overflow) {
		vs.addDiag(NewDiag(ErrKind, e.Span, "invalid overflow policy %q", e.Overflow))
	}
	if e.Left == nil || e.Right == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "binary %s requires non-nil left and right operands", e.BinOp))
		vs.checkExpr(ctx, e.Left)
		vs.checkExpr(ctx, e.Right)
		return nil
	}
	lt := vs.checkExpr(ctx, e.Left)
	var rt *Type
	if e.BinOp == OpAnd || e.BinOp == OpOr {
		rightCtx := ctx.clone()
		skipCtx := ctx.clone()
		rt = vs.checkExpr(rightCtx, e.Right)
		vs.checkUnconsumedLocalLinear(ctx, rightCtx)
		vs.mergeBranchConsumption(ctx, rightCtx, skipCtx, e.Span)
	} else {
		rt = vs.checkExpr(ctx, e.Right)
	}
	if lt == nil || rt == nil {
		return nil
	}
	rlt := vs.resolveType(lt)
	rrt := vs.resolveType(rt)
	if e.BinOp != OpShl && e.BinOp != OpShr {
		if !vs.typesMatch(lt, rt) {
			vs.addDiag(NewDiag(ErrType, e.Span, "binary operator %s operand mismatch", e.BinOp).WithExpectedInferred(lt.String(), rt.String()))
		}
	}
	switch e.BinOp {
	case OpAdd, OpSub, OpMul, OpDiv, OpMod:
		if !IsNumeric(rlt) {
			vs.addDiag(NewDiag(ErrType, e.Span, "arithmetic %s requires numeric type, got %s", e.BinOp, lt))
			return nil
		}
		if e.BinOp == OpMod && rlt.Kind == TypeFloat64 {
			vs.addDiag(NewDiag(ErrType, e.Span, "modulo operator requires integer or Fixed type, got %s", lt))
			return nil
		}
		if (e.BinOp == OpDiv || e.BinOp == OpMod) && e.Right.Kind == ExprConst {
			if (e.Right.ConstKind == ConstInt && e.Right.IntVal == 0) ||
				(e.Right.ConstKind == ConstUInt && e.Right.UintVal == 0) ||
				(e.Right.ConstKind == ConstFixed && e.Right.IntVal == 0) ||
				(e.Right.ConstKind == ConstFloat64 && e.Right.FloatVal == 0) {
				vs.addDiag(NewDiag(ErrBound, e.Right.Span, "constant division by zero"))
			}
		}
		return lt
	case OpBitAnd, OpBitOr, OpBitXor:
		if !IsInt(rlt) {
			vs.addDiag(NewDiag(ErrType, e.Span, "bitwise %s requires integer type, got %s", e.BinOp, lt))
			return nil
		}
		return lt
	case OpShl, OpShr:
		if !IsInt(rlt) {
			vs.addDiag(NewDiag(ErrType, e.Span, "shift %s requires integer LHS, got %s", e.BinOp, lt))
			return nil
		}
		if !IsUInt(rrt) && !vs.typesMatch(lt, rt) {
			vs.addDiag(NewDiag(ErrType, e.Span, "shift %s requires unsigned or matching integer shift count, got %s", e.BinOp, rt))
			return nil
		}
		if e.Right.Kind == ExprConst {
			bw := intBitWidth(rlt.Kind)
			if e.Right.ConstKind == ConstInt && (e.Right.IntVal < 0 || uint64(e.Right.IntVal) >= bw) {
				vs.addDiag(NewDiag(ErrBound, e.Right.Span, "constant shift count %d out of range [0, %d)", e.Right.IntVal, bw))
			}
			if e.Right.ConstKind == ConstUInt && e.Right.UintVal >= bw {
				vs.addDiag(NewDiag(ErrBound, e.Right.Span, "constant shift count %d out of range [0, %d)", e.Right.UintVal, bw))
			}
		}
		return lt
	case OpEq, OpNe:
		if !IsEq(vs.prog, lt) {
			vs.addDiag(NewDiag(ErrType, e.Span, "equality %s requires Eq-capable type, got %s", e.BinOp, lt))
			return nil
		}
		return TBool()
	case OpLt, OpLe, OpGt, OpGe:
		if !IsOrderedKey(vs.prog, lt) {
			vs.addDiag(NewDiag(ErrType, e.Span, "comparison %s requires ordered type, got %s", e.BinOp, lt))
			return nil
		}
		return TBool()
	case OpAnd, OpOr:
		if rlt.Kind != TypeBool {
			vs.addDiag(NewDiag(ErrType, e.Span, "logical %s requires Bool, got %s", e.BinOp, lt))
			return nil
		}
		return TBool()
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown binary op %q", e.BinOp))
		return nil
	}
}
