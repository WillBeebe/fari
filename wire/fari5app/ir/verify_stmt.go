package ir

func (vs *verifyState) checkBlockExpr(ctx *checkCtx, e *Expr) *Type {
	blkCtx := ctx.clone()
	var last *Type = TUnit()
	for _, st := range e.Stmts {
		last = vs.checkStmt(blkCtx, st)
	}
	if e.Body != nil && e.Value != nil {
		vs.checkExpr(blkCtx.clone(), e.Value)
		vs.addDiag(NewDiag(ErrSyntax, e.Span, "block expression cannot specify both Body and Value"))
		last = vs.checkExpr(blkCtx, e.Body)
	} else if e.Body != nil {
		last = vs.checkExpr(blkCtx, e.Body)
	} else if e.Value != nil {
		last = vs.checkExpr(blkCtx, e.Value)
	}
	ctx.propagateConsumptionFrom(blkCtx)
	if blkCtx.diverged {
		ctx.diverged = true
	}
	vs.checkUnconsumedLocalLinear(ctx, blkCtx)
	return last
}

func (vs *verifyState) checkUnconsumedLocalLinear(parent, child *checkCtx) {
	if child == nil || child.diverged {
		return
	}
	for _, name := range sortedVarNames(child.vars) {
		b := child.vars[name]
		if b.use != UseLinear || b.consumed {
			continue
		}
		if parent != nil {
			if orig, isOuter := parent.vars[name]; isOuter && orig.id == b.id {
				continue
			}
		}
		vs.addDiag(NewDiag(ErrUse, b.span, "linear binding %q is never consumed before leaving scope", name))
	}
}

func (vs *verifyState) checkUnexpectedStmtChildren(ctx *checkCtx, st *Stmt) {
	allowValue := st.Kind == StmtLet || st.Kind == StmtAssign || st.Kind == StmtReturn || st.Kind == StmtMatch || st.Kind == StmtDeferCompensate
	allowExpr := st.Kind == StmtExpr || st.Kind == StmtMatch
	allowCond := st.Kind == StmtIf
	allowThenElse := st.Kind == StmtIf
	allowArms := st.Kind == StmtMatch
	allowBody := st.Kind == StmtRepeat
	if st.Value != nil && !allowValue {
		vs.checkExpr(ctx.clone(), st.Value)
		vs.addDiag(NewDiag(ErrType, st.Span, "statement %s does not accept value operand", st.Kind))
	}
	if st.Expr != nil && !allowExpr {
		vs.checkExpr(ctx.clone(), st.Expr)
		vs.addDiag(NewDiag(ErrType, st.Span, "statement %s does not accept expr operand", st.Kind))
	}
	if st.Cond != nil && !allowCond {
		vs.checkExpr(ctx.clone(), st.Cond)
		vs.addDiag(NewDiag(ErrType, st.Span, "statement %s does not accept cond operand", st.Kind))
	}
	if (len(st.Then) > 0 || len(st.Else) > 0) && !allowThenElse {
		sc := ctx.clone()
		for _, s := range st.Then {
			vs.checkStmt(sc, s)
		}
		for _, s := range st.Else {
			vs.checkStmt(sc, s)
		}
		vs.addDiag(NewDiag(ErrType, st.Span, "statement %s does not accept then/else blocks", st.Kind))
	}
	if len(st.Arms) > 0 && !allowArms {
		for _, arm := range st.Arms {
			vs.checkExpr(ctx.clone(), arm.Guard)
			vs.checkExpr(ctx.clone(), arm.Body)
		}
		vs.addDiag(NewDiag(ErrType, st.Span, "statement %s does not accept match arms", st.Kind))
	}
	if len(st.Body) > 0 && !allowBody {
		sc := ctx.clone()
		for _, s := range st.Body {
			vs.checkStmt(sc, s)
		}
		vs.addDiag(NewDiag(ErrType, st.Span, "statement %s does not accept body statements", st.Kind))
	}
}

func (vs *verifyState) checkStmt(ctx *checkCtx, st *Stmt) *Type {
	if st == nil {
		return TUnit()
	}
	if vs.stmtDepth >= maxVerifyDepth {
		vs.addDiag(NewDiag(ErrLimit, st.Span, "statement nesting depth exceeds limit %d", maxVerifyDepth))
		return TUnit()
	}
	if vs.activeStmts[st] {
		vs.addDiag(NewDiag(ErrRecur, st.Span, "cyclic statement pointer reference"))
		return TUnit()
	}
	vs.activeStmts[st] = true
	vs.stmtDepth++
	defer func() {
		vs.stmtDepth--
		delete(vs.activeStmts, st)
	}()
	vs.checkUnexpectedStmtChildren(ctx, st)
	switch st.Kind {
	case StmtLet:
		if st.Name == "" {
			vs.addDiag(NewDiag(ErrSyntax, st.Span, "let statement requires variable name"))
		}
		if st.Value == nil {
			vs.addDiag(NewDiag(ErrType, st.Span, "let statement %q requires non-nil value", st.Name))
			return TUnit()
		}
		vt := vs.checkExpr(ctx, st.Value)
		t := st.Type
		if t != nil {
			vs.checkType(t, st.Span, "let."+st.Name, map[string]bool{})
			if vt != nil && !vs.exprFitsType(st.Value, vt, t) {
				vs.addDiag(NewDiag(ErrType, st.Span, "let statement %q type mismatch", st.Name).
					WithExpectedInferred(t.String(), vt.String()))
			}
		} else {
			t = vt
		}
		if prev, ok := ctx.vars[st.Name]; ok {
			if prev.use == UseLinear && !prev.consumed {
				vs.addDiag(NewDiag(ErrUse, st.Span, "re-binding %q overwrites unconsumed linear value", st.Name).WithRelated(prev.span, "bound here"))
			} else {
				ctx.recordShadowedConsumed(prev)
			}
		}
		u := vs.typeDiscipline(t)
		ctx.vars[st.Name] = &varBinding{
			id:        vs.allocBindID(),
			typ:       t,
			use:       u,
			mutable:   st.Mutable,
			span:      st.Span,
			loopDepth: ctx.loopDepth,
		}
		return TUnit()
	case StmtAssign:
		b, ok := ctx.vars[st.Name]
		if !ok {
			vs.addDiag(NewDiag(ErrScope, st.Span, "assign to undefined variable %q", st.Name))
			return TUnit()
		}
		if !b.mutable {
			vs.addDiag(NewDiag(ErrUse, st.Span, "cannot assign to immutable variable %q", st.Name).WithRelated(b.span, "bound immutable here"))
		}
		if ctx.guardMaxID > 0 && b.id <= ctx.guardMaxID && (b.use == UseLinear || b.use == UseAffine) {
			vs.addDiag(NewDiag(ErrUse, st.Span, "cannot reassign %s value %q from outside guard", b.use, st.Name).WithRelated(b.span, "bound here"))
		}
		multiBranchOuterReassign := ctx.isMultiBranchConcurrentOuter(b) && (b.use == UseLinear || b.use == UseAffine)
		if multiBranchOuterReassign {
			vs.addDiag(NewDiag(ErrUse, st.Span, "cannot reassign outer %s value %q inside multi-branch %s", b.use, st.Name, ctx.concurrentOp).WithRelated(b.span, "bound here"))
		}
		if b.use == UseLinear && !b.consumed {
			vs.addDiag(NewDiag(ErrUse, st.Span, "cannot overwrite unconsumed linear variable %q", st.Name).WithRelated(b.span, "bound here"))
		}
		if st.Value == nil {
			vs.addDiag(NewDiag(ErrType, st.Span, "assignment to %q requires non-nil value", st.Name))
			return TUnit()
		}
		vt := vs.checkExpr(ctx, st.Value)
		if vt != nil && b.typ != nil && !vs.exprFitsType(st.Value, vt, b.typ) {
			vs.addDiag(NewDiag(ErrType, st.Span, "assignment to %q type mismatch", st.Name).WithExpectedInferred(b.typ.String(), vt.String()))
		}
		if (b.use == UseLinear || b.use == UseAffine) && !multiBranchOuterReassign && !ctx.diverged {
			b.consumed = false
		}
		return TUnit()
	case StmtExpr:
		if st.Expr == nil {
			vs.addDiag(NewDiag(ErrType, st.Span, "expr statement requires non-nil expression"))
			return TUnit()
		}
		return vs.checkExpr(ctx, st.Expr)
	case StmtReturn:
		var rt *Type
		if st.Value == nil {
			rt = TUnit()
		} else {
			rt = vs.checkExpr(ctx, st.Value)
		}
		if ctx.fn != nil && ctx.fn.Return != nil && rt != nil && !vs.exprFitsType(st.Value, rt, ctx.fn.Return) {
			vs.addDiag(NewDiag(ErrType, st.Span, "return type mismatch in %s", ctx.fn.Name).WithExpectedInferred(ctx.fn.Return.String(), rt.String()))
		}
		vs.checkUnconsumedLinearFromDepth(ctx, 0, st.Span, "return")
		ctx.diverged = true
		return TNever()
	case StmtIf:
		if st.Cond == nil {
			vs.addDiag(NewDiag(ErrType, st.Span, "if statement requires non-nil condition"))
		} else {
			ct := vs.checkExpr(ctx, st.Cond)
			if ct != nil && vs.resolveType(ct).Kind != TypeBool {
				vs.addDiag(NewDiag(ErrType, st.Cond.Span, "if condition must be Bool, got %s", ct))
			}
		}
		tCtx, eCtx := ctx.clone(), ctx.clone()
		for _, s := range st.Then {
			vs.checkStmt(tCtx, s)
		}
		vs.checkUnconsumedLocalLinear(ctx, tCtx)
		for _, s := range st.Else {
			vs.checkStmt(eCtx, s)
		}
		vs.checkUnconsumedLocalLinear(ctx, eCtx)
		vs.mergeBranchConsumption(ctx, tCtx, eCtx, st.Span)
		if tCtx.diverged && eCtx.diverged {
			return TNever()
		}
		return TUnit()
	case StmtMatch:
		if st.Expr != nil && st.Value != nil {
			vs.checkExpr(ctx.clone(), st.Value)
			vs.addDiag(NewDiag(ErrSyntax, st.Span, "match statement cannot specify both Expr and Value scrutinees"))
		}
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		vs.checkMatchCommon(ctx, scrut, st.Arms, st.Span, false)
		if ctx.diverged {
			return TNever()
		}
		return TUnit()
	case StmtRepeat:
		if st.MaxIters == 0 || st.MaxIters > vs.prog.Profile.MaxLoopSteps {
			vs.addDiag(NewDiag(ErrBound, st.Span, "repeat loop requires finite max_iters in 1..%d", vs.prog.Profile.MaxLoopSteps))
		}
		vs.trackSteps(st.MaxIters)
		lCtx := ctx.clone()
		lCtx.loopDepth++
		lCtx.inRepeat = true
		frame := &repeatFrame{label: st.Label, loopDepth: lCtx.loopDepth, expectedType: TUnit()}
		lCtx.currentLoop = frame
		if st.Label != "" {
			lCtx.labels[st.Label] = true
			lCtx.labelFrames[st.Label] = frame
		}
		for _, s := range st.Body {
			vs.checkStmt(lCtx, s)
		}
		vs.checkUnconsumedLocalLinear(ctx, lCtx)
		return TUnit()
	case StmtBreak, StmtContinue:
		if !ctx.inRepeat {
			vs.addDiag(NewDiag(ErrScope, st.Span, "%s used outside repeat loop", st.Kind))
		}
		var frame *repeatFrame
		if st.Label != "" {
			if !ctx.labels[st.Label] {
				vs.addDiag(NewDiag(ErrScope, st.Span, "%s references unknown label %q", st.Kind, st.Label))
			} else {
				frame = ctx.labelFrames[st.Label]
			}
		} else {
			frame = ctx.currentLoop
		}
		if frame != nil {
			vs.checkUnconsumedLinearFromDepth(ctx, frame.loopDepth, st.Span, string(st.Kind))
		}
		ctx.diverged = true
		return TNever()
	case StmtDeferCompensate:
		vs.requireEffect(ctx, string(EffCompensate), st.Span, "defer_compensate")
		vs.checkCompensatorTarget(ctx, st.Compensator, st.Value, st.Span, "defer_compensate")
		return TUnit()
	default:
		vs.addDiag(NewDiag(ErrKind, st.Span, "unknown statement kind %q", st.Kind))
		return TUnit()
	}
}

func (vs *verifyState) checkCompensatorTarget(ctx *checkCtx, name string, argExpr *Expr, sp Span, label string) {
	if name == "" {
		vs.addDiag(NewDiag(ErrEffect, sp, "%s requires non-empty compensator name", label))
		if argExpr != nil {
			vs.checkExpr(ctx, argExpr)
		}
		return
	}
	if ef := vs.prog.LookupEffect(name); ef != nil {
		if argExpr == nil {
			if ef.RequestType != nil && vs.resolveType(ef.RequestType).Kind != TypeUnit {
				vs.addDiag(NewDiag(ErrType, sp, "%s compensator effect %q requires argument of type %s", label, name, ef.RequestType))
			}
			return
		}
		at := vs.checkExpr(ctx, argExpr)
		if at != nil && ef.RequestType != nil && !vs.exprFitsType(argExpr, at, ef.RequestType) {
			vs.addDiag(NewDiag(ErrType, sp, "%s compensator %q argument type mismatch", label, name).
				WithExpectedInferred(ef.RequestType.String(), at.String()))
		}
		return
	}
	if fn := vs.prog.LookupFunc(name); fn != nil {
		if ctx.fn != nil {
			vs.callGraph[ctx.fn.Name] = append(vs.callGraph[ctx.fn.Name], fn.Name)
			if !fn.Effects.SubsetOf(ctx.fn.Effects) {
				vs.addDiag(NewDiag(ErrEffect, sp, "%s compensator function %q requires effects %s not allowed in %s (%s)",
					label, fn.Name, fn.Effects.String(), ctx.fn.Name, ctx.fn.Effects.String()))
			}
		}
		switch len(fn.Params) {
		case 0:
			if argExpr != nil {
				vs.checkExpr(ctx, argExpr)
				vs.addDiag(NewDiag(ErrType, sp, "%s compensator function %q takes no arguments", label, name))
			}
		case 1:
			if argExpr == nil {
				vs.addDiag(NewDiag(ErrType, sp, "%s compensator function %q requires argument of type %s", label, name, fn.Params[0].Type))
				return
			}
			at := vs.checkExpr(ctx, argExpr)
			if fn.Params[0].Type == nil || (at != nil && !vs.exprFitsType(argExpr, at, fn.Params[0].Type)) {
				expStr := "<nil>"
				if fn.Params[0].Type != nil {
					expStr = fn.Params[0].Type.String()
				}
				infStr := "<nil>"
				if at != nil {
					infStr = at.String()
				}
				vs.addDiag(NewDiag(ErrType, sp, "%s compensator %q argument type mismatch", label, name).
					WithExpectedInferred(expStr, infStr))
			}
		default:
			if argExpr != nil {
				vs.checkExpr(ctx, argExpr)
			}
			vs.addDiag(NewDiag(ErrType, sp, "%s compensator function %q must take 0 or 1 argument, got %d", label, name, len(fn.Params)))
		}
		return
	}
	vs.addDiag(NewDiag(ErrScope, sp, "%s references undeclared compensator %q", label, name))
	if argExpr != nil {
		vs.checkExpr(ctx, argExpr)
	}
}

func (vs *verifyState) mergeBranchConsumption(parent, a, b *checkCtx, sp Span) {
	if a.diverged && b.diverged {
		for _, name := range sortedVarNames(parent.vars) {
			pb := parent.vars[name]
			if pb.use != UseLinear && pb.use != UseAffine {
				continue
			}
			consA := a.isBindingConsumed(name, pb)
			consB := b.isBindingConsumed(name, pb)
			if parent.isConcurrentOuter(pb) && pb.use == UseLinear && consA != consB {
				vs.addDiag(NewDiag(ErrUse, sp, "linear value %q must be consumed consistently across all branches", name))
			}
			if consA || consB {
				pb.consumed = true
			}
		}
		parent.diverged = true
		return
	}
	if a.diverged || b.diverged {
		div, live := a, b
		if b.diverged {
			div, live = b, a
		}
		for _, name := range sortedVarNames(parent.vars) {
			pb := parent.vars[name]
			if pb.use != UseLinear && pb.use != UseAffine {
				continue
			}
			if parent.isConcurrentOuter(pb) {
				consDiv := div.isBindingConsumed(name, pb)
				consLive := live.isBindingConsumed(name, pb)
				if pb.use == UseLinear && consDiv != consLive {
					vs.addDiag(NewDiag(ErrUse, sp, "linear value %q must be consumed consistently across all branches", name))
				}
				pb.consumed = consDiv || consLive
			} else if lb, ok := live.vars[name]; ok && lb.id == pb.id {
				pb.consumed = lb.consumed
			} else if live.isBindingConsumed(name, pb) {
				pb.consumed = true
			}
		}
		return
	}
	for _, name := range sortedVarNames(parent.vars) {
		pb := parent.vars[name]
		if pb.use != UseLinear && pb.use != UseAffine {
			continue
		}
		consA := a.isBindingConsumed(name, pb)
		consB := b.isBindingConsumed(name, pb)
		if pb.use == UseLinear && consA != consB {
			vs.addDiag(NewDiag(ErrUse, sp, "linear value %q must be consumed consistently across all branches", name))
		}
		// Mark consumed if either branch may consume it so post-conditional reuse fails.
		pb.consumed = consA || consB
	}
}

func (vs *verifyState) checkFoldExpr(ctx *checkCtx, e *Expr) *Type {
	if e.MaxSteps == 0 || e.MaxSteps > vs.prog.Profile.MaxLoopSteps {
		vs.addDiag(NewDiag(ErrBound, e.Span, "fold requires static MaxSteps in 1..%d", vs.prog.Profile.MaxLoopSteps))
	}
	vs.trackSteps(e.MaxSteps)
	if (e.Target != nil && len(e.Args) > 0) || len(e.Args) > 1 {
		for _, a := range e.Args {
			vs.checkExpr(ctx.clone(), a)
		}
		vs.addDiag(NewDiag(ErrSyntax, e.Span, "fold expects exactly 1 collection target (either Target or single Args[0])"))
	}
	collExpr := e.Target
	if collExpr == nil && len(e.Args) > 0 {
		collExpr = e.Args[0]
	}
	if collExpr == nil || e.Init == nil || e.Step == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "fold requires non-nil collection target, Init, and Step"))
		vs.checkExpr(ctx.clone(), collExpr)
		vs.checkExpr(ctx.clone(), e.Init)
		vs.checkExpr(ctx.clone(), e.Step)
		return nil
	}
	collT := vs.checkExpr(ctx, collExpr)
	initT := vs.checkExpr(ctx, e.Init)

	var elemT *Type
	validTarget := false
	rct := vs.resolveType(collT)
	if rct != nil {
		switch rct.Kind {
		case TypeSeq, TypeSet, TypeQueue, TypePQueue:
			elemT = rct.Elem
			validTarget = true
		case TypeMap:
			elemT = TTuple(rct.Key, rct.Elem)
			validTarget = true
		default:
			vs.addDiag(NewDiag(ErrType, e.Span, "fold target must be Seq/Map/Set/Queue/PQueue, got %s", collT))
		}
	}

	stepCtx := ctx.clone()
	stepCtx.loopDepth++
	stepCtx.foldDepth = stepCtx.loopDepth
	stepCtx.inFold = true
	stepCtx.foldAccType = initT
	if e.ElemVar != "" && (e.ElemVar == e.AccVar || e.ElemVar == e.IndexVar) {
		vs.addDiag(NewDiag(ErrKind, e.Span, "duplicate fold binder name %q", e.ElemVar))
	}
	if e.AccVar != "" && e.AccVar == e.IndexVar {
		vs.addDiag(NewDiag(ErrKind, e.Span, "duplicate fold binder name %q", e.AccVar))
	}
	if e.ElemVar != "" {
		stepCtx.vars[e.ElemVar] = &varBinding{
			id:        vs.allocBindID(),
			typ:       elemT,
			use:       vs.typeDiscipline(elemT),
			span:      e.Span,
			loopDepth: stepCtx.loopDepth,
		}
	}
	if e.AccVar != "" {
		stepCtx.vars[e.AccVar] = &varBinding{
			id:        vs.allocBindID(),
			typ:       initT,
			use:       vs.typeDiscipline(initT),
			span:      e.Span,
			loopDepth: stepCtx.loopDepth,
		}
	}
	if e.IndexVar != "" {
		stepCtx.vars[e.IndexVar] = &varBinding{
			id:        vs.allocBindID(),
			typ:       TUInt64(),
			use:       UseReusable,
			span:      e.Span,
			loopDepth: stepCtx.loopDepth,
		}
	}
	stepT := vs.checkExpr(stepCtx, e.Step)
	vs.checkUnconsumedLocalLinear(ctx, stepCtx)
	if stepT != nil && initT != nil && !vs.exprFitsType(e.Step, stepT, initT) {
		vs.addDiag(NewDiag(ErrType, e.Span, "fold step type must match accumulator type").WithExpectedInferred(initT.String(), stepT.String()))
	}

	earlyExit := false
	WalkExpr(e.Step, func(sub *Expr) bool {
		if sub.Kind == ExprFoldBreak {
			earlyExit = true
		}
		return true
	})
	vs.loops = append(vs.loops, BoundedLoopInfo{
		Function: ctx.scopeName(), Kind: "fold", MaxSteps: e.MaxSteps, EarlyExit: earlyExit, Span: e.Span,
	})
	if !validTarget {
		return nil
	}
	return initT
}

func (vs *verifyState) checkRepeatExpr(ctx *checkCtx, e *Expr) *Type {
	if e.MaxIters == 0 || e.MaxIters > vs.prog.Profile.MaxLoopSteps {
		vs.addDiag(NewDiag(ErrBound, e.Span, "repeat requires static MaxIters in 1..%d", vs.prog.Profile.MaxLoopSteps))
	}
	vs.trackSteps(e.MaxIters)
	if e.Body == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "repeat requires non-nil Body"))
		return nil
	}

	rCtx := ctx.clone()
	rCtx.loopDepth++
	rCtx.inRepeat = true
	resolvedInits := make([]LetBinding, 0, len(e.Inits))
	seenInits := make(map[string]bool, len(e.Inits))
	for _, in := range e.Inits {
		if in.Name == "" || seenInits[in.Name] {
			vs.addDiag(NewDiag(ErrKind, in.Span, "invalid or duplicate repeat init %q", in.Name))
		}
		seenInits[in.Name] = true
		if in.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "repeat init %q requires non-nil value", in.Name))
			resolvedInits = append(resolvedInits, in)
			continue
		}
		vt := vs.checkExpr(rCtx, in.Value)
		t := in.Type
		if t != nil {
			vs.checkType(t, in.Span, "repeat."+in.Name, map[string]bool{})
			if vt != nil && !vs.exprFitsType(in.Value, vt, t) {
				vs.addDiag(NewDiag(ErrType, in.Span, "repeat init %q type mismatch", in.Name).
					WithExpectedInferred(t.String(), vt.String()))
			}
		} else {
			t = vt
		}
		inCopy := in
		inCopy.Type = t
		resolvedInits = append(resolvedInits, inCopy)
		rCtx.vars[in.Name] = &varBinding{
			id:        vs.allocBindID(),
			typ:       t,
			use:       vs.typeDiscipline(t),
			mutable:   in.Mutable,
			span:      in.Span,
			loopDepth: rCtx.loopDepth,
		}
	}

	frame := &repeatFrame{
		label:        e.Label,
		loopDepth:    rCtx.loopDepth,
		expectedType: e.Type,
		inits:        resolvedInits,
	}
	rCtx.currentLoop = frame
	if e.Label != "" {
		rCtx.labels[e.Label] = true
		rCtx.labelFrames[e.Label] = frame
	}

	bt := vs.checkExpr(rCtx, e.Body)
	vs.checkUnconsumedLocalLinear(ctx, rCtx)

	var breakT *Type
	for i, brT := range frame.breakTypes {
		if brT == nil {
			continue
		}
		if breakT == nil || vs.resolveType(breakT).Kind == TypeNever {
			breakT = brT
		} else if !vs.typesMatch(breakT, brT) {
			vs.addDiag(NewDiag(ErrType, frame.breakSpans[i], "inconsistent break value types in repeat loop").
				WithExpectedInferred(breakT.String(), brT.String()))
		}
	}

	vs.loops = append(vs.loops, BoundedLoopInfo{
		Function: ctx.scopeName(), Kind: "repeat", MaxSteps: e.MaxIters, EarlyExit: true, Span: e.Span,
	})
	if breakT != nil {
		if bt != nil {
			rbt := vs.resolveType(bt)
			if rbt != nil && rbt.Kind != TypeUnit && rbt.Kind != TypeNever && !vs.typesMatch(bt, breakT) {
				vs.addDiag(NewDiag(ErrType, e.Span, "repeat body type incompatible with break value type").
					WithExpectedInferred(breakT.String(), bt.String()))
			}
		}
		return breakT
	}
	return bt
}
