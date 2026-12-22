package ir

import "math"

func addUint64Checked(a, b uint64) (uint64, bool) {
	if a > math.MaxUint64-b {
		return 0, false
	}
	return a + b, true
}

func mulUint64Checked(a, b uint64) (uint64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxUint64/b {
		return 0, false
	}
	return a * b, true
}

func clampUint64(limit, v uint64) uint64 {
	if v < limit {
		return v
	}
	return limit
}

// provenSliceBounds returns the tightest statically proven (min, max) output length bounds
// for a half-open slice [start:end] on an input whose length lies in [inputMin, inputMax].
// Returns (0, 0, false) when constant start > end.
func (vs *verifyState) provenSliceBounds(inputMin, inputMax uint64, startExpr, endExpr *Expr, sp Span, opLabel string) (uint64, uint64, bool) {
	hasStart := startExpr != nil && startExpr.Kind == ExprConst && startExpr.ConstKind == ConstUInt
	hasEnd := endExpr != nil && endExpr.Kind == ExprConst && endExpr.ConstKind == ConstUInt
	if hasStart && hasEnd {
		if startExpr.UintVal > endExpr.UintVal {
			vs.addDiag(NewDiag(ErrBound, sp, "%s constant slice range [%d:%d] is inverted", opLabel, startExpr.UintVal, endExpr.UintVal))
			return 0, 0, false
		}
		minOut := clampUint64(inputMin, endExpr.UintVal) - clampUint64(inputMin, startExpr.UintVal)
		maxOut := clampUint64(inputMax, endExpr.UintVal) - clampUint64(inputMax, startExpr.UintVal)
		return minOut, maxOut, true
	}
	worst := inputMax
	if hasStart {
		worst = inputMax - clampUint64(inputMax, startExpr.UintVal)
	}
	if hasEnd && endExpr.UintVal < worst {
		worst = endExpr.UintVal
	}
	return 0, worst, true
}

// checkBoundedOutput enforces overflow-checked worst-case bounds for plain outputs
// and requires explicit Result<T, E> failure semantics whenever a result bound is
// narrower than worstMax or when worstMax overflows uint64.
func (vs *verifyState) checkBoundedOutput(
	e *Expr,
	defaultPlain *Type,
	worstMax uint64,
	overflow bool,
	checkShape func(*Type) bool,
	checkPlainBounds func(*Type) bool,
	opLabel string,
) *Type {
	if e.Type == nil {
		if overflow {
			vs.addDiag(NewDiag(ErrBound, e.Span, "%s worst-case capacity overflows uint64; specify Result<...,E> with explicit capacity", opLabel))
			return nil
		}
		if vs.prog.Profile.MaxAllocBytes > 0 && worstMax > vs.prog.Profile.MaxAllocBytes {
			vs.addDiag(NewDiag(ErrLimit, e.Span, "%s worst-case capacity %d exceeds profile MaxAllocBytes %d", opLabel, worstMax, vs.prog.Profile.MaxAllocBytes))
			return nil
		}
		return defaultPlain
	}
	rt := vs.resolveType(e.Type)
	if rt == nil {
		return nil
	}
	if rt.Kind == TypeResult {
		okT := vs.resolveType(rt.Elem)
		if okT == nil || !checkShape(okT) {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s result type mismatch", opLabel).
				WithExpectedInferred(defaultPlain.String(), e.Type.String()))
			return nil
		}
		if okT.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "%s result type must specify positive Max capacity", opLabel))
			return nil
		}
		if e.Capacity > 0 && e.Capacity > okT.Max {
			vs.addDiag(NewDiag(ErrBound, e.Span, "%s capacity %d exceeds result type max %d", opLabel, e.Capacity, okT.Max))
			return nil
		}
		return e.Type
	}
	if !checkShape(rt) {
		vs.addDiag(NewDiag(ErrType, e.Span, "%s return type mismatch", opLabel).
			WithExpectedInferred(defaultPlain.String(), e.Type.String()))
		return nil
	}
	if rt.Max == 0 {
		vs.addDiag(NewDiag(ErrBound, e.Span, "%s return type must specify positive Max capacity", opLabel))
		return nil
	}
	if overflow {
		vs.addDiag(NewDiag(ErrBound, e.Span, "%s worst-case capacity overflows uint64; plain output cannot guarantee bound, wrap in Result<...,E>", opLabel))
		return nil
	}
	if rt.Max < worstMax {
		vs.addDiag(NewDiag(ErrBound, e.Span, "%s plain output max %d is narrower than worst-case bound %d; widen max to >= %d or use Result<%s,E>",
			opLabel, rt.Max, worstMax, worstMax, rt.String()))
		return nil
	}
	if checkPlainBounds != nil && !checkPlainBounds(rt) {
		vs.addDiag(NewDiag(ErrBound, e.Span, "%s plain output bounds %s cannot hold guaranteed output range", opLabel, rt.String()))
		return nil
	}
	if e.Capacity > 0 && e.Capacity > rt.Max {
		vs.addDiag(NewDiag(ErrBound, e.Span, "%s capacity %d exceeds result type max %d", opLabel, e.Capacity, rt.Max))
		return nil
	}
	return e.Type
}

func (vs *verifyState) checkPopResult(e *Expr, elemT, containerT *Type, prioT *Type, opLabel string) *Type {
	defaultT := TTuple(TOption(elemT), containerT)
	if e.Type == nil {
		return defaultT
	}
	rt := vs.resolveType(e.Type)
	if rt == nil {
		return nil
	}
	elemMatches := func(t *Type) bool {
		if vs.typesMatch(t, elemT) {
			return true
		}
		if prioT != nil {
			r := vs.resolveType(t)
			return r != nil && r.Kind == TypeTuple && len(r.Elems) == 2 && vs.typesMatch(r.Elems[0], elemT) && vs.typesMatch(r.Elems[1], prioT)
		}
		return false
	}
	// Accept: (Option<E>, Container), Option<(E, Container)>, or Option<E>.
	if rt.Kind == TypeOption {
		if elemMatches(rt.Elem) {
			return e.Type
		}
		inner := vs.resolveType(rt.Elem)
		if inner != nil && inner.Kind == TypeTuple && len(inner.Elems) == 2 && elemMatches(inner.Elems[0]) && vs.typesMatch(inner.Elems[1], containerT) {
			return e.Type
		}
	}
	if rt.Kind == TypeTuple && len(rt.Elems) == 2 {
		opt := vs.resolveType(rt.Elems[0])
		if opt != nil && opt.Kind == TypeOption && elemMatches(opt.Elem) && vs.typesMatch(rt.Elems[1], containerT) {
			return e.Type
		}
	}
	vs.addDiag(NewDiag(ErrType, e.Span, "%s return type mismatch", opLabel).
		WithExpectedInferred(defaultT.String(), e.Type.String()))
	return nil
}

func (vs *verifyState) checkRefMatchesArena(refT, arenaT *Type, sp Span, opLabel string) bool {
	rr := vs.resolveType(refT)
	if rr == nil || rr.Kind != TypeRef {
		vs.addDiag(NewDiag(ErrType, sp, "%s requires Ref<%s> argument, got %s", opLabel, arenaT.Name, refT))
		return false
	}
	if rr.Name != "" && arenaT.Name != "" && rr.Name != arenaT.Name {
		vs.addDiag(NewDiag(ErrType, sp, "%s Ref arena %q does not match target arena %q", opLabel, rr.Name, arenaT.Name))
		return false
	}
	if rr.Elem != nil && arenaT.Elem != nil && !vs.typesMatch(rr.Elem, arenaT.Elem) {
		vs.addDiag(NewDiag(ErrType, sp, "%s Ref element type %s does not match arena element %s", opLabel, rr.Elem, arenaT.Elem))
		return false
	}
	return true
}

func (vs *verifyState) checkCallable(ctx *checkCtx, fnExpr *Expr, fnName string, expectedParams []*Type, sp Span, opLabel string) (*Type, bool) {
	if fnExpr != nil && fnName != "" {
		vs.addDiag(NewDiag(ErrSyntax, sp, "%s cannot specify both Closure and function Name %q", opLabel, fnName))
		vs.checkExpr(ctx, fnExpr)
		return nil, false
	}
	if fnExpr != nil {
		ct := vs.checkExpr(ctx, fnExpr)
		rct := vs.resolveType(ct)
		if rct == nil || rct.Kind != TypeClosure {
			vs.addDiag(NewDiag(ErrType, sp, "%s expects Closure, got %s", opLabel, ct))
			return nil, false
		}
		if rct.Once {
			vs.addDiag(NewDiag(ErrUse, sp, "%s cannot use Once (linear) closure for repeated invocation", opLabel))
			return nil, false
		}
		if len(rct.Params) != len(expectedParams) {
			vs.addDiag(NewDiag(ErrType, sp, "%s closure expects %d params, got %d", opLabel, len(expectedParams), len(rct.Params)))
			return nil, false
		}
		for i, ep := range expectedParams {
			if rct.Params[i] == nil || (ep != nil && !vs.exprFitsType(nil, ep, rct.Params[i])) {
				inferredStr := "<nil>"
				if rct.Params[i] != nil {
					inferredStr = rct.Params[i].String()
				}
				expectedStr := "<unknown>"
				if ep != nil {
					expectedStr = ep.String()
				}
				vs.addDiag(NewDiag(ErrType, sp, "%s closure param %d type mismatch", opLabel, i).
					WithExpectedInferred(expectedStr, inferredStr))
				return nil, false
			}
		}
		if ctx.fn != nil && !rct.Effects.SubsetOf(ctx.fn.Effects) {
			vs.addDiag(NewDiag(ErrEffect, sp, "%s closure requires effects %s not allowed in %s (%s)",
				opLabel, rct.Effects.String(), ctx.fn.Name, ctx.fn.Effects.String()))
		}
		return rct.Return, true
	}
	if fnName != "" {
		callee := vs.prog.LookupFunc(fnName)
		if callee == nil {
			vs.addDiag(NewDiag(ErrScope, sp, "%s references undeclared function %q", opLabel, fnName))
			return nil, false
		}
		if ctx.fn != nil {
			vs.callGraph[ctx.fn.Name] = append(vs.callGraph[ctx.fn.Name], callee.Name)
			if !callee.Effects.SubsetOf(ctx.fn.Effects) {
				vs.addDiag(NewDiag(ErrEffect, sp, "%s function %s requires effects %s not allowed in %s (%s)",
					opLabel, callee.Name, callee.Effects.String(), ctx.fn.Name, ctx.fn.Effects.String()))
			}
		}
		if len(callee.Params) != len(expectedParams) {
			vs.addDiag(NewDiag(ErrType, sp, "%s function %q expects %d params, got %d", opLabel, callee.Name, len(expectedParams), len(callee.Params)))
			return nil, false
		}
		for i, ep := range expectedParams {
			if callee.Params[i].Type == nil || (ep != nil && !vs.exprFitsType(nil, ep, callee.Params[i].Type)) {
				inferredStr := "<nil>"
				if callee.Params[i].Type != nil {
					inferredStr = callee.Params[i].Type.String()
				}
				expectedStr := "<unknown>"
				if ep != nil {
					expectedStr = ep.String()
				}
				vs.addDiag(NewDiag(ErrType, sp, "%s function %q param %d type mismatch", opLabel, callee.Name, i).
					WithExpectedInferred(expectedStr, inferredStr))
				return nil, false
			}
		}
		return callee.Return, true
	}
	vs.addDiag(NewDiag(ErrType, sp, "%s requires closure or function name", opLabel))
	return nil, false
}

func (vs *verifyState) checkCollectionOpExpr(ctx *checkCtx, e *Expr) *Type {
	if e.Capacity > 0 {
		vs.trackCollCap(e.Capacity)
	}

	// Collection constructors: require matching collection type kind and positive bounded capacity.
	switch e.CollOp {
	case CollMapNew, CollSetNew, CollQueueNew, CollPQueueNew, CollArenaNew:
		if e.Target != nil {
			vs.checkExpr(ctx, e.Target)
			vs.addDiag(NewDiag(ErrType, e.Span, "collection constructor %s does not accept a target receiver", e.CollOp))
		}
		for _, a := range e.Args {
			vs.checkExpr(ctx, a)
		}
		if len(e.Args) > 0 {
			vs.addDiag(NewDiag(ErrType, e.Span, "collection constructor %s expects 0 arguments, got %d", e.CollOp, len(e.Args)))
		}
		if e.Closure != nil || e.KeyFn != nil {
			vs.checkExpr(ctx.clone(), e.Closure)
			vs.checkExpr(ctx.clone(), e.KeyFn)
			vs.addDiag(NewDiag(ErrType, e.Span, "collection constructor %s does not accept closure or key_fn", e.CollOp))
		}
		if e.Name != "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "collection constructor %s does not accept function name %q", e.CollOp, e.Name))
		}
		if e.SortOrder != "" {
			vs.addDiag(NewDiag(ErrType, e.Span, "collection constructor %s does not accept sort_order %q", e.CollOp, e.SortOrder))
		}
		ok := true
		if e.Capacity == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "%s requires positive Capacity", e.CollOp))
			ok = false
		}
		var wantKind TypeKind
		switch e.CollOp {
		case CollMapNew:
			wantKind = TypeMap
		case CollSetNew:
			wantKind = TypeSet
		case CollQueueNew:
			wantKind = TypeQueue
		case CollPQueueNew:
			wantKind = TypePQueue
		case CollArenaNew:
			wantKind = TypeArena
		}
		if e.Type == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s requires explicit %s type annotation", e.CollOp, wantKind))
			return nil
		}
		rt := vs.resolveType(e.Type)
		if rt == nil || rt.Kind != wantKind {
			vs.addDiag(NewDiag(ErrType, e.Span, "%s requires %s type annotation, got %s", e.CollOp, wantKind, e.Type))
			return nil
		}
		if rt.Max == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "%s type %s must specify positive Max capacity", e.CollOp, e.Type))
			ok = false
		} else if e.Capacity > rt.Max {
			vs.addDiag(NewDiag(ErrBound, e.Span, "%s capacity %d exceeds %s max %d", e.CollOp, e.Capacity, wantKind, rt.Max))
			ok = false
		}
		if !ok {
			return nil
		}
		return e.Type
	}

	// All remaining collection ops require a non-nil target receiver.
	if e.Target == nil {
		vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s requires non-nil target", e.CollOp))
		for i, a := range e.Args {
			if a == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s argument %d must not be nil", e.CollOp, i))
				continue
			}
			vs.checkExpr(ctx, a)
		}
		vs.checkExpr(ctx, e.Closure)
		vs.checkExpr(ctx, e.KeyFn)
		return nil
	}
	tt := vs.checkExpr(ctx, e.Target)
	rt := vs.resolveType(tt)

	argTypes := make([]*Type, len(e.Args))
	for i, a := range e.Args {
		if a == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s argument %d must not be nil", e.CollOp, i))
			continue
		}
		argTypes[i] = vs.checkExpr(ctx, a)
	}

	allowsCallable := e.CollOp == CollSeqMap || e.CollOp == CollSeqFilter || e.CollOp == CollSeqPartition || e.CollOp == CollSeqSort
	allowsKeyFn := e.CollOp == CollSeqSort
	extraFieldErr := false
	if !allowsCallable && e.Closure != nil {
		vs.checkExpr(ctx.clone(), e.Closure)
		vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s does not accept closure", e.CollOp))
		extraFieldErr = true
	}
	if !allowsKeyFn && e.KeyFn != nil {
		vs.checkExpr(ctx.clone(), e.KeyFn)
		vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s does not accept key_fn", e.CollOp))
		extraFieldErr = true
	}
	if !allowsCallable && e.Name != "" {
		vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s does not accept function name %q", e.CollOp, e.Name))
		extraFieldErr = true
	}
	if e.CollOp != CollSeqSort && e.SortOrder != "" {
		vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s does not accept sort_order %q", e.CollOp, e.SortOrder))
		extraFieldErr = true
	}

	requireReceiver := func(want TypeKind) bool {
		if rt == nil {
			return false
		}
		if rt.Kind != want {
			vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s requires %s receiver, got %s", e.CollOp, want, tt))
			return false
		}
		return true
	}
	requireArity := func(want int) bool {
		if len(e.Args) != want {
			vs.addDiag(NewDiag(ErrType, e.Span, "collection op %s expects %d argument(s), got %d", e.CollOp, want, len(e.Args)))
			return false
		}
		for _, at := range argTypes {
			if at == nil {
				return false
			}
		}
		return true
	}

	switch e.CollOp {
	// --- Seq operations ---
	case CollSeqLen:
		if !requireReceiver(TypeSeq) || !requireArity(0) {
			return nil
		}
		return TUInt64()
	case CollSeqGet:
		if !requireReceiver(TypeSeq) || !requireArity(1) {
			return nil
		}
		if !IsUInt(vs.resolveType(argTypes[0])) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "seq_get index must be unsigned integer, got %s", argTypes[0]))
			return nil
		}
		return TOption(rt.Elem)
	case CollSeqSlice:
		if !requireReceiver(TypeSeq) || !requireArity(2) {
			return nil
		}
		if !IsUInt(vs.resolveType(argTypes[0])) || !IsUInt(vs.resolveType(argTypes[1])) {
			vs.addDiag(NewDiag(ErrType, e.Span, "seq_slice start and end indices must be unsigned integers, got (%s, %s)", argTypes[0], argTypes[1]))
			return nil
		}
		provenMin, worstMax, okSlice := vs.provenSliceBounds(rt.Min, rt.Max, e.Args[0], e.Args[1], e.Span, "seq_slice")
		if !okSlice {
			return nil
		}
		defMax := worstMax
		if defMax == 0 {
			defMax = 1
		}
		def := TSeq(rt.Elem, provenMin, defMax)
		return vs.checkBoundedOutput(e, def, worstMax, false,
			func(res *Type) bool {
				return res.Kind == TypeSeq && vs.typesMatch(res.Elem, rt.Elem)
			},
			func(res *Type) bool {
				return res.Min <= provenMin
			},
			"seq_slice",
		)
	case CollSeqAppend:
		if !requireReceiver(TypeSeq) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "seq_append element type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[0].String()))
			return nil
		}
		worstMax, okMax := addUint64Checked(rt.Max, 1)
		minOut, okMin := addUint64Checked(rt.Min, 1)
		overflow := !okMax || !okMin
		def := TSeq(rt.Elem, minOut, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, overflow,
			func(res *Type) bool {
				return res.Kind == TypeSeq && vs.typesMatch(res.Elem, rt.Elem)
			},
			func(res *Type) bool {
				return res.Min <= minOut
			},
			"seq_append",
		)
	case CollSeqConcat:
		if !requireReceiver(TypeSeq) || !requireArity(1) {
			return nil
		}
		ra0 := vs.resolveType(argTypes[0])
		if ra0 == nil || ra0.Kind != TypeSeq || !vs.typesMatch(ra0.Elem, rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "seq_concat requires Seq<%s,_> argument, got %s", rt.Elem, argTypes[0]))
			return nil
		}
		worstMax, okMax := addUint64Checked(rt.Max, ra0.Max)
		minOut, okMin := addUint64Checked(rt.Min, ra0.Min)
		overflow := !okMax || !okMin
		def := TSeq(rt.Elem, minOut, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, overflow,
			func(res *Type) bool {
				return res.Kind == TypeSeq && vs.typesMatch(res.Elem, rt.Elem)
			},
			func(res *Type) bool {
				return res.Min <= minOut
			},
			"seq_concat",
		)
	case CollSeqReverse:
		if !requireReceiver(TypeSeq) || !requireArity(0) {
			return nil
		}
		return TSeq(rt.Elem, rt.Min, rt.Max)
	case CollSeqDistinct:
		if !requireReceiver(TypeSeq) || !requireArity(0) {
			return nil
		}
		if !IsEq(vs.prog, rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Span, "seq_distinct requires Eq-capable element type, got %s", rt.Elem))
			return nil
		}
		minOut := uint64(0)
		if rt.Min > 0 {
			minOut = 1
		}
		return TSeq(rt.Elem, minOut, rt.Max)
	case CollSeqSort:
		if !requireReceiver(TypeSeq) || !requireArity(0) {
			return nil
		}
		if e.SortOrder != "" && !isValidSortOrder(e.SortOrder) {
			vs.addDiag(NewDiag(ErrKind, e.Span, "seq_sort invalid sort_order %q", e.SortOrder))
		}
		if e.KeyFn != nil && (e.Closure != nil || e.Name != "") {
			vs.addDiag(NewDiag(ErrSyntax, e.Span, "seq_sort cannot combine key_fn with closure or function name"))
			vs.checkExpr(ctx, e.KeyFn)
			vs.checkExpr(ctx, e.Closure)
			return nil
		}
		if e.Closure != nil && e.Name != "" {
			vs.addDiag(NewDiag(ErrSyntax, e.Span, "seq_sort cannot combine closure and function name"))
			vs.checkExpr(ctx, e.Closure)
			return nil
		}
		if e.KeyFn != nil {
			keyT, ok := vs.checkCallable(ctx, e.KeyFn, "", []*Type{rt.Elem}, e.Span, "seq_sort key_fn")
			if !ok {
				return nil
			}
			if !IsOrderedKey(vs.prog, keyT) {
				vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort key_fn return type %s must support deterministic ordering", keyT))
				return nil
			}
		} else if e.Closure != nil || e.Name != "" {
			// Accept either 1-arg key extractor (Elem -> OrderedKey) or 2-arg comparator (Elem, Elem -> Int/Bool).
			var arity int
			if e.Closure != nil {
				ct := vs.checkExpr(ctx, e.Closure)
				rct := vs.resolveType(ct)
				if rct == nil || rct.Kind != TypeClosure {
					vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort expects Closure, got %s", ct))
					return nil
				}
				if rct.Once {
					vs.addDiag(NewDiag(ErrUse, e.Span, "seq_sort cannot use Once (linear) closure for repeated invocation"))
					return nil
				}
				arity = len(rct.Params)
				if arity != 1 && arity != 2 {
					vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort closure expects 1 (key) or 2 (comparator) params, got %d", arity))
					return nil
				}
				for i := 0; i < arity; i++ {
					if rct.Params[i] == nil || !vs.exprFitsType(nil, rt.Elem, rct.Params[i]) {
						inferredStr := "<nil>"
						if rct.Params[i] != nil {
							inferredStr = rct.Params[i].String()
						}
						vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort closure param %d type mismatch", i).
							WithExpectedInferred(rt.Elem.String(), inferredStr))
						return nil
					}
				}
				if ctx.fn != nil && !rct.Effects.SubsetOf(ctx.fn.Effects) {
					vs.addDiag(NewDiag(ErrEffect, e.Span, "seq_sort closure requires effects %s not allowed in %s (%s)",
						rct.Effects.String(), ctx.fn.Name, ctx.fn.Effects.String()))
				}
				retR := vs.resolveType(rct.Return)
				if arity == 1 && !IsOrderedKey(vs.prog, rct.Return) {
					vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort key closure return type %s must support deterministic ordering", rct.Return))
					return nil
				}
				if arity == 2 && (retR == nil || (!IsSignedInt(retR) && retR.Kind != TypeBool)) {
					vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort comparator closure must return signed integer or Bool, got %s", rct.Return))
					return nil
				}
			} else {
				callee := vs.prog.LookupFunc(e.Name)
				if callee == nil {
					vs.addDiag(NewDiag(ErrScope, e.Span, "seq_sort references undeclared function %q", e.Name))
					return nil
				}
				if ctx.fn != nil {
					vs.callGraph[ctx.fn.Name] = append(vs.callGraph[ctx.fn.Name], callee.Name)
					if !callee.Effects.SubsetOf(ctx.fn.Effects) {
						vs.addDiag(NewDiag(ErrEffect, e.Span, "seq_sort function %s requires effects %s not allowed in %s (%s)",
							callee.Name, callee.Effects.String(), ctx.fn.Name, ctx.fn.Effects.String()))
					}
				}
				arity = len(callee.Params)
				if arity != 1 && arity != 2 {
					vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort function %q expects 1 or 2 params, got %d", callee.Name, arity))
					return nil
				}
				for i := 0; i < arity; i++ {
					if callee.Params[i].Type == nil || !vs.exprFitsType(nil, rt.Elem, callee.Params[i].Type) {
						inferredStr := "<nil>"
						if callee.Params[i].Type != nil {
							inferredStr = callee.Params[i].Type.String()
						}
						vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort function %q param %d type mismatch", callee.Name, i).
							WithExpectedInferred(rt.Elem.String(), inferredStr))
						return nil
					}
				}
				retR := vs.resolveType(callee.Return)
				if arity == 1 && !IsOrderedKey(vs.prog, callee.Return) {
					vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort key function %q return type %s must support deterministic ordering", callee.Name, callee.Return))
					return nil
				}
				if arity == 2 && (retR == nil || (!IsSignedInt(retR) && retR.Kind != TypeBool)) {
					vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort comparator function %q must return signed integer or Bool, got %s", callee.Name, callee.Return))
					return nil
				}
			}
		} else if !IsOrderedKey(vs.prog, rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Span, "seq_sort requires ordered element type or key_fn, got %s", rt.Elem))
			return nil
		}
		return TSeq(rt.Elem, rt.Min, rt.Max)
	case CollSeqMap:
		if !requireReceiver(TypeSeq) || !requireArity(0) {
			return nil
		}
		outElem, ok := vs.checkCallable(ctx, e.Closure, e.Name, []*Type{rt.Elem}, e.Span, "seq_map")
		if !ok || outElem == nil || extraFieldErr {
			return nil
		}
		return TSeq(outElem, rt.Min, rt.Max)
	case CollSeqFilter:
		if !requireReceiver(TypeSeq) || !requireArity(0) {
			return nil
		}
		predT, ok := vs.checkCallable(ctx, e.Closure, e.Name, []*Type{rt.Elem}, e.Span, "seq_filter")
		if !ok {
			return nil
		}
		rPred := vs.resolveType(predT)
		if rPred == nil || rPred.Kind != TypeBool {
			vs.addDiag(NewDiag(ErrType, e.Span, "seq_filter predicate must return Bool, got %s", predT))
			return nil
		}
		if extraFieldErr {
			return nil
		}
		return TSeq(rt.Elem, 0, rt.Max)
	case CollSeqPartition:
		if !requireReceiver(TypeSeq) || !requireArity(0) {
			return nil
		}
		predT, ok := vs.checkCallable(ctx, e.Closure, e.Name, []*Type{rt.Elem}, e.Span, "seq_partition")
		if !ok {
			return nil
		}
		rPred := vs.resolveType(predT)
		if rPred == nil || rPred.Kind != TypeBool {
			vs.addDiag(NewDiag(ErrType, e.Span, "seq_partition predicate must return Bool, got %s", predT))
			return nil
		}
		if extraFieldErr {
			return nil
		}
		return TTuple(TSeq(rt.Elem, 0, rt.Max), TSeq(rt.Elem, 0, rt.Max))
	case CollSeqZip:
		if !requireReceiver(TypeSeq) || !requireArity(1) {
			return nil
		}
		ra0 := vs.resolveType(argTypes[0])
		if ra0 == nil || ra0.Kind != TypeSeq {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "seq_zip requires Seq argument, got %s", argTypes[0]))
			return nil
		}
		minOut := rt.Min
		if ra0.Min < minOut {
			minOut = ra0.Min
		}
		maxOut := rt.Max
		if ra0.Max < maxOut {
			maxOut = ra0.Max
		}
		return TSeq(TTuple(rt.Elem, ra0.Elem), minOut, maxOut)

	// --- Map operations ---
	case CollMapLen:
		if !requireReceiver(TypeMap) || !requireArity(0) {
			return nil
		}
		return TUInt64()
	case CollMapHas:
		if !requireReceiver(TypeMap) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Key) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "map_has key type mismatch").
				WithExpectedInferred(rt.Key.String(), argTypes[0].String()))
			return nil
		}
		return TBool()
	case CollMapGet:
		if !requireReceiver(TypeMap) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Key) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "map_get key type mismatch").
				WithExpectedInferred(rt.Key.String(), argTypes[0].String()))
			return nil
		}
		return TOption(rt.Elem)
	case CollMapPut:
		if !requireReceiver(TypeMap) || !requireArity(2) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Key) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "map_put key type mismatch").
				WithExpectedInferred(rt.Key.String(), argTypes[0].String()))
			return nil
		}
		if !vs.exprFitsType(e.Args[1], argTypes[1], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[1].Span, "map_put value type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[1].String()))
			return nil
		}
		worstMax, okMax := addUint64Checked(rt.Max, 1)
		def := TMap(rt.Key, rt.Elem, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, !okMax,
			func(res *Type) bool {
				return res.Kind == TypeMap && vs.typesMatch(res.Key, rt.Key) && vs.typesMatch(res.Elem, rt.Elem)
			},
			nil,
			"map_put",
		)
	case CollMapDelete:
		if !requireReceiver(TypeMap) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Key) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "map_delete key type mismatch").
				WithExpectedInferred(rt.Key.String(), argTypes[0].String()))
			return nil
		}
		return TMap(rt.Key, rt.Elem, rt.Max)
	case CollMapKeys:
		if !requireReceiver(TypeMap) || !requireArity(0) {
			return nil
		}
		return TSeq(rt.Key, 0, rt.Max)
	case CollMapEntries:
		if !requireReceiver(TypeMap) || !requireArity(0) {
			return nil
		}
		return TSeq(TTuple(rt.Key, rt.Elem), 0, rt.Max)

	// --- Set operations ---
	case CollSetLen:
		if !requireReceiver(TypeSet) || !requireArity(0) {
			return nil
		}
		return TUInt64()
	case CollSetHas:
		if !requireReceiver(TypeSet) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "set_has element type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[0].String()))
			return nil
		}
		return TBool()
	case CollSetAdd:
		if !requireReceiver(TypeSet) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "set_add element type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[0].String()))
			return nil
		}
		worstMax, okMax := addUint64Checked(rt.Max, 1)
		def := TSet(rt.Elem, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, !okMax,
			func(res *Type) bool {
				return res.Kind == TypeSet && vs.typesMatch(res.Elem, rt.Elem)
			},
			nil,
			"set_add",
		)
	case CollSetRemove:
		if !requireReceiver(TypeSet) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "set_remove element type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[0].String()))
			return nil
		}
		return TSet(rt.Elem, rt.Max)
	case CollSetUnion:
		if !requireReceiver(TypeSet) || !requireArity(1) {
			return nil
		}
		ra0 := vs.resolveType(argTypes[0])
		if ra0 == nil || ra0.Kind != TypeSet || !vs.typesMatch(ra0.Elem, rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "set_union requires Set<%s,_> argument, got %s", rt.Elem, argTypes[0]))
			return nil
		}
		worstMax, okMax := addUint64Checked(rt.Max, ra0.Max)
		def := TSet(rt.Elem, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, !okMax,
			func(res *Type) bool {
				return res.Kind == TypeSet && vs.typesMatch(res.Elem, rt.Elem)
			},
			nil,
			"set_union",
		)
	case CollSetIntersect:
		if !requireReceiver(TypeSet) || !requireArity(1) {
			return nil
		}
		ra0 := vs.resolveType(argTypes[0])
		if ra0 == nil || ra0.Kind != TypeSet || !vs.typesMatch(ra0.Elem, rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "set_intersect requires Set<%s,_> argument, got %s", rt.Elem, argTypes[0]))
			return nil
		}
		minMax := rt.Max
		if ra0.Max < minMax {
			minMax = ra0.Max
		}
		def := TSet(rt.Elem, minMax)
		return vs.checkBoundedOutput(e, def, minMax, false,
			func(res *Type) bool {
				return res.Kind == TypeSet && vs.typesMatch(res.Elem, rt.Elem)
			},
			nil,
			"set_intersect",
		)
	case CollSetDiff:
		if !requireReceiver(TypeSet) || !requireArity(1) {
			return nil
		}
		ra0 := vs.resolveType(argTypes[0])
		if ra0 == nil || ra0.Kind != TypeSet || !vs.typesMatch(ra0.Elem, rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "set_diff requires Set<%s,_> argument, got %s", rt.Elem, argTypes[0]))
			return nil
		}
		def := TSet(rt.Elem, rt.Max)
		return vs.checkBoundedOutput(e, def, rt.Max, false,
			func(res *Type) bool {
				return res.Kind == TypeSet && vs.typesMatch(res.Elem, rt.Elem)
			},
			nil,
			"set_diff",
		)
	case CollSetItems:
		if !requireReceiver(TypeSet) || !requireArity(0) {
			return nil
		}
		return TSeq(rt.Elem, 0, rt.Max)

	// --- Queue operations ---
	case CollQueueLen:
		if !requireReceiver(TypeQueue) || !requireArity(0) {
			return nil
		}
		return TUInt64()
	case CollQueuePush:
		if !requireReceiver(TypeQueue) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "queue_push element type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[0].String()))
			return nil
		}
		worstMax, okMax := addUint64Checked(rt.Max, 1)
		def := TQueue(rt.Elem, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, !okMax,
			func(res *Type) bool {
				return res.Kind == TypeQueue && vs.typesMatch(res.Elem, rt.Elem)
			},
			nil,
			"queue_push",
		)
	case CollQueuePeek:
		if !requireReceiver(TypeQueue) || !requireArity(0) {
			return nil
		}
		return TOption(rt.Elem)
	case CollQueuePop:
		if !requireReceiver(TypeQueue) || !requireArity(0) {
			return nil
		}
		return vs.checkPopResult(e, rt.Elem, TQueue(rt.Elem, rt.Max), nil, "queue_pop")

	// --- PQueue operations ---
	case CollPQueueLen:
		if !requireReceiver(TypePQueue) || !requireArity(0) {
			return nil
		}
		return TUInt64()
	case CollPQueuePush:
		if !requireReceiver(TypePQueue) {
			return nil
		}
		wantArgs := 1
		if rt.Priority != nil {
			wantArgs = 2
		}
		if !requireArity(wantArgs) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "pqueue_push element type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[0].String()))
			return nil
		}
		if rt.Priority != nil && !vs.exprFitsType(e.Args[1], argTypes[1], rt.Priority) {
			vs.addDiag(NewDiag(ErrType, e.Args[1].Span, "pqueue_push priority type mismatch").
				WithExpectedInferred(rt.Priority.String(), argTypes[1].String()))
			return nil
		}
		worstMax, okMax := addUint64Checked(rt.Max, 1)
		def := TPQueue(rt.Elem, rt.Priority, rt.Order, worstMax)
		return vs.checkBoundedOutput(e, def, worstMax, !okMax,
			func(res *Type) bool {
				return res.Kind == TypePQueue && vs.typesMatch(res.Elem, rt.Elem) && vs.typesMatch(res.Priority, rt.Priority) && res.Order == rt.Order
			},
			nil,
			"pqueue_push",
		)
	case CollPQueuePeek:
		if !requireReceiver(TypePQueue) || !requireArity(0) {
			return nil
		}
		def := TOption(rt.Elem)
		if e.Type != nil && rt.Priority != nil {
			res := vs.resolveType(e.Type)
			if res != nil && res.Kind == TypeOption {
				inner := vs.resolveType(res.Elem)
				if inner != nil && inner.Kind == TypeTuple && len(inner.Elems) == 2 && vs.typesMatch(inner.Elems[0], rt.Elem) && vs.typesMatch(inner.Elems[1], rt.Priority) {
					return e.Type
				}
			}
		}
		return def
	case CollPQueuePop:
		if !requireReceiver(TypePQueue) || !requireArity(0) {
			return nil
		}
		return vs.checkPopResult(e, rt.Elem, TPQueue(rt.Elem, rt.Priority, rt.Order, rt.Max), rt.Priority, "pqueue_pop")

	// --- Arena operations ---
	case CollArenaLen:
		if !requireReceiver(TypeArena) || !requireArity(0) {
			return nil
		}
		return TUInt64()
	case CollArenaAlloc:
		if !requireReceiver(TypeArena) || !requireArity(1) {
			return nil
		}
		if !vs.exprFitsType(e.Args[0], argTypes[0], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[0].Span, "arena_alloc element type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[0].String()))
			return nil
		}
		refT := TRef(rt.Name, rt.Elem)
		def := TResult(refT, TUnit())
		if e.Type == nil {
			return def
		}
		res := vs.resolveType(e.Type)
		if res == nil {
			return nil
		}
		isValidAllocRef := func(t *Type) bool {
			rr := vs.resolveType(t)
			if rr == nil || rr.Kind != TypeRef {
				return false
			}
			if rr.Name != "" && rt.Name != "" && rr.Name != rt.Name {
				return false
			}
			return rr.Elem == nil || vs.typesMatch(rr.Elem, rt.Elem)
		}
		// Accept: Result<Ref, E>, Result<(Arena, Ref), E>, or (Arena, Result<Ref, E>).
		if res.Kind == TypeResult {
			if isValidAllocRef(res.Elem) {
				return e.Type
			}
			tup := vs.resolveType(res.Elem)
			if tup != nil && tup.Kind == TypeTuple && len(tup.Elems) == 2 && vs.typesMatch(tup.Elems[0], rt) && isValidAllocRef(tup.Elems[1]) {
				return e.Type
			}
		}
		if res.Kind == TypeTuple && len(res.Elems) == 2 && vs.typesMatch(res.Elems[0], rt) {
			resR := vs.resolveType(res.Elems[1])
			if resR != nil && resR.Kind == TypeResult && isValidAllocRef(resR.Elem) {
				return e.Type
			}
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "arena_alloc return type mismatch").WithExpectedInferred(def.String(), e.Type.String()))
		return nil
	case CollArenaGet:
		if !requireReceiver(TypeArena) || !requireArity(1) {
			return nil
		}
		if !vs.checkRefMatchesArena(argTypes[0], rt, e.Args[0].Span, "arena_get") {
			return nil
		}
		return TOption(rt.Elem)
	case CollArenaSet:
		if !requireReceiver(TypeArena) || !requireArity(2) {
			return nil
		}
		if !vs.checkRefMatchesArena(argTypes[0], rt, e.Args[0].Span, "arena_set") {
			return nil
		}
		if !vs.exprFitsType(e.Args[1], argTypes[1], rt.Elem) {
			vs.addDiag(NewDiag(ErrType, e.Args[1].Span, "arena_set value type mismatch").
				WithExpectedInferred(rt.Elem.String(), argTypes[1].String()))
			return nil
		}
		def := TResult(rt, TUnit())
		return vs.checkBoundedOutput(e, def, rt.Max, false,
			func(res *Type) bool {
				return res.Kind == TypeArena && res.Name == rt.Name && vs.typesMatch(res.Elem, rt.Elem) && res.Max == rt.Max
			},
			nil,
			"arena_set",
		)
	default:
		vs.addDiag(NewDiag(ErrKind, e.Span, "unknown collection op %q", e.CollOp))
		return nil
	}
}
