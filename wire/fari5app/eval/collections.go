package eval

import (
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (ev *evalSession) evalCollectionOp(env *envFrame, e *ir.Expr) (Value, error) {
	if err := ev.budget.chargeSteps("coll_"+string(e.CollOp), 1, e.Span); err != nil {
		return Value{}, err
	}

	// Constructors.
	switch e.CollOp {
	case ir.CollMapNew:
		capN := e.Capacity
		if err := ev.budget.chargeAlloc(16, e.Span); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValMap, Cap: capN}, nil
	case ir.CollSetNew:
		capN := e.Capacity
		if err := ev.budget.chargeAlloc(16, e.Span); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValSet, Cap: capN}, nil
	case ir.CollQueueNew:
		capN := e.Capacity
		if err := ev.budget.chargeAlloc(16, e.Span); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValQueue, Cap: capN}, nil
	case ir.CollPQueueNew:
		order := ir.OrderAsc
		if rt := resolveNamed(ev.prog, e.Type); rt != nil && rt.Order != "" {
			order = rt.Order
		}
		if err := ev.budget.chargeAlloc(16, e.Span); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValPQueue, Cap: e.Capacity, PQOrder: order}, nil
	case ir.CollArenaNew:
		name := ""
		if rt := resolveNamed(ev.prog, e.Type); rt != nil {
			name = rt.Name
		}
		if err := ev.budget.chargeAlloc(16, e.Span); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValArena, TypeName: name, Cap: e.Capacity}, nil
	}

	target, err := ev.evalExpr(env, e.Target)
	if err != nil {
		return Value{}, err
	}
	args := make([]Value, len(e.Args))
	for i, a := range e.Args {
		v, err := ev.evalExpr(env, a)
		if err != nil {
			return Value{}, err
		}
		args[i] = v
	}

	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isResult {
		okRT = resolveNamed(ev.prog, outRT.Elem)
	}
	wrapBounded := func(v Value, capLimit uint64, curLen uint64, minLimit uint64, opName string) (Value, error) {
		if capLimit > 0 && curLen > capLimit {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, opName+" capacity exceeded")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "%s length %d exceeds capacity %d", opName, curLen, capLimit)
		}
		if curLen < minLimit {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, opName+" below min length")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "%s length %d below min %d", opName, curLen, minLimit)
		}
		if err := ev.budget.chargeAlloc(v.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(v), nil
		}
		return v, nil
	}

	effectiveCap := func(fallback uint64) uint64 {
		c := fallback
		if okRT != nil && okRT.Max > 0 {
			c = okRT.Max
		}
		if e.Capacity > 0 && (c == 0 || e.Capacity < c) {
			c = e.Capacity
		}
		return c
	}
	effectiveMin := func() uint64 {
		if okRT != nil {
			return okRT.Min
		}
		return 0
	}

	switch e.CollOp {
	// --- Seq ops ---
	case ir.CollSeqLen:
		return UInt64Val(uint64(len(target.Elems))), nil
	case ir.CollSeqGet:
		idx := args[0].UintVal
		if idx >= uint64(len(target.Elems)) {
			return OptionNone(), nil
		}
		return OptionSome(target.Elems[idx]), nil
	case ir.CollSeqSlice:
		start, end := args[0].UintVal, args[1].UintVal
		if start > end {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "seq_slice inverted range")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "seq_slice range [%d:%d] is inverted", start, end)
		}
		n := uint64(len(target.Elems))
		if start > n {
			start = n
		}
		if end > n {
			end = n
		}
		sliced := make([]Value, end-start)
		for i := start; i < end; i++ {
			sliced[i-start] = target.Elems[i].Clone()
		}
		capLim := effectiveCap(target.Cap)
		return wrapBounded(Value{Kind: ValSeq, Cap: capLim, Elems: sliced}, capLim, uint64(len(sliced)), effectiveMin(), "seq_slice")
	case ir.CollSeqAppend:
		capLim := effectiveCap(target.Cap + 1)
		newLen := uint64(len(target.Elems)) + 1
		if capLim > 0 && newLen > capLim {
			return wrapBounded(Value{}, capLim, newLen, effectiveMin(), "seq_append")
		}
		out := make([]Value, len(target.Elems)+1)
		for i, el := range target.Elems {
			out[i] = el.Clone()
		}
		out[len(target.Elems)] = args[0].Clone()
		return wrapBounded(Value{Kind: ValSeq, Cap: capLim, Elems: out}, capLim, newLen, effectiveMin(), "seq_append")
	case ir.CollSeqConcat:
		other := args[0]
		capLim := effectiveCap(target.Cap + other.Cap)
		newLen := uint64(len(target.Elems)) + uint64(len(other.Elems))
		if capLim > 0 && newLen > capLim {
			return wrapBounded(Value{}, capLim, newLen, effectiveMin(), "seq_concat")
		}
		out := make([]Value, 0, len(target.Elems)+len(other.Elems))
		for _, el := range target.Elems {
			out = append(out, el.Clone())
		}
		for _, el := range other.Elems {
			out = append(out, el.Clone())
		}
		return wrapBounded(Value{Kind: ValSeq, Cap: capLim, Elems: out}, capLim, newLen, effectiveMin(), "seq_concat")
	case ir.CollSeqReverse:
		out := make([]Value, len(target.Elems))
		for i := range target.Elems {
			out[len(target.Elems)-1-i] = target.Elems[i].Clone()
		}
		res := Value{Kind: ValSeq, Cap: target.Cap, Elems: out}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.CollSeqDistinct:
		out := make([]Value, 0, len(target.Elems))
		for _, el := range target.Elems {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			dup := false
			for _, prev := range out {
				eq, err := EqualValue(prev, el)
				if err != nil {
					return Value{}, err
				}
				if eq {
					dup = true
					break
				}
			}
			if !dup {
				out = append(out, el.Clone())
			}
		}
		res := Value{Kind: ValSeq, Cap: target.Cap, Elems: out}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.CollSeqMap:
		callFn, err := ev.resolveCallable(env, e.Closure, e.Name, e.Span)
		if err != nil {
			return Value{}, err
		}
		out := make([]Value, len(target.Elems))
		for i, el := range target.Elems {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			mv, err := callFn([]Value{el}, e.Span)
			if err != nil {
				return Value{}, err
			}
			out[i] = mv
		}
		res := Value{Kind: ValSeq, Cap: target.Cap, Elems: out}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.CollSeqFilter:
		callFn, err := ev.resolveCallable(env, e.Closure, e.Name, e.Span)
		if err != nil {
			return Value{}, err
		}
		out := make([]Value, 0, len(target.Elems))
		for _, el := range target.Elems {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			keep, err := callFn([]Value{el}, e.Span)
			if err != nil {
				return Value{}, err
			}
			if keep.Kind != ValBool {
				return Value{}, newErr(ErrTypeMismatch, e.Span, "seq_filter predicate returned %s, expected Bool", keep.Kind)
			}
			if keep.BoolVal {
				out = append(out, el.Clone())
			}
		}
		res := Value{Kind: ValSeq, Cap: target.Cap, Elems: out}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.CollSeqPartition:
		callFn, err := ev.resolveCallable(env, e.Closure, e.Name, e.Span)
		if err != nil {
			return Value{}, err
		}
		yes := make([]Value, 0, len(target.Elems))
		no := make([]Value, 0, len(target.Elems))
		for _, el := range target.Elems {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			pred, err := callFn([]Value{el}, e.Span)
			if err != nil {
				return Value{}, err
			}
			if pred.Kind != ValBool {
				return Value{}, newErr(ErrTypeMismatch, e.Span, "seq_partition predicate returned %s, expected Bool", pred.Kind)
			}
			if pred.BoolVal {
				yes = append(yes, el.Clone())
			} else {
				no = append(no, el.Clone())
			}
		}
		res := TupleVal(
			Value{Kind: ValSeq, Cap: target.Cap, Elems: yes},
			Value{Kind: ValSeq, Cap: target.Cap, Elems: no},
		)
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.CollSeqZip:
		other := args[0]
		n := len(target.Elems)
		if len(other.Elems) < n {
			n = len(other.Elems)
		}
		capLim := target.Cap
		if other.Cap < capLim {
			capLim = other.Cap
		}
		out := make([]Value, n)
		for i := 0; i < n; i++ {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			out[i] = TupleVal(target.Elems[i], other.Elems[i])
		}
		res := Value{Kind: ValSeq, Cap: capLim, Elems: out}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.CollSeqSort:
		return ev.evalSeqSort(env, e, target)

	// --- Map ops ---
	case ir.CollMapLen:
		return UInt64Val(uint64(len(target.Entries))), nil
	case ir.CollMapHas:
		_, ok := mapLookupSorted(target, args[0])
		return BoolVal(ok), nil
	case ir.CollMapGet:
		idx, ok := mapLookupSorted(target, args[0])
		if !ok {
			return OptionNone(), nil
		}
		return OptionSome(target.Entries[idx].Value), nil
	case ir.CollMapPut:
		_, exists := mapLookupSorted(target, args[0])
		nextCap := target.Cap
		if nextCap < ^uint64(0) {
			nextCap++
		}
		capLim := effectiveCap(nextCap)
		newLen := uint64(len(target.Entries))
		if !exists {
			newLen++
		}
		if capLim > 0 && newLen > capLim {
			return wrapBounded(Value{}, capLim, newLen, 0, "map_put")
		}
		updated := mapPutSorted(target, args[0], args[1])
		updated.Cap = capLim
		return wrapBounded(updated, capLim, uint64(len(updated.Entries)), 0, "map_put")
	case ir.CollMapDelete:
		updated := mapDeleteSorted(target, args[0])
		if err := ev.budget.chargeAlloc(updated.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return updated, nil
	case ir.CollMapKeys:
		keys := make([]Value, len(target.Entries))
		for i, ent := range target.Entries {
			keys[i] = ent.Key.Clone()
		}
		res := Value{Kind: ValSeq, Cap: target.Cap, Elems: keys}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	case ir.CollMapEntries:
		ents := make([]Value, len(target.Entries))
		for i, ent := range target.Entries {
			ents[i] = TupleVal(ent.Key, ent.Value)
		}
		res := Value{Kind: ValSeq, Cap: target.Cap, Elems: ents}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil

	// --- Set ops ---
	case ir.CollSetLen:
		return UInt64Val(uint64(len(target.Elems))), nil
	case ir.CollSetHas:
		return BoolVal(setHasSorted(target, args[0])), nil
	case ir.CollSetAdd:
		exists := setHasSorted(target, args[0])
		nextCap := target.Cap
		if nextCap < ^uint64(0) {
			nextCap++
		}
		capLim := effectiveCap(nextCap)
		newLen := uint64(len(target.Elems))
		if !exists {
			newLen++
		}
		if capLim > 0 && newLen > capLim {
			return wrapBounded(Value{}, capLim, newLen, 0, "set_add")
		}
		updated := setAddSorted(target, args[0])
		updated.Cap = capLim
		return wrapBounded(updated, capLim, uint64(len(updated.Elems)), 0, "set_add")
	case ir.CollSetRemove:
		updated := setRemoveSorted(target, args[0])
		if err := ev.budget.chargeAlloc(updated.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return updated, nil
	case ir.CollSetUnion:
		other := args[0]
		capLim := effectiveCap(target.Cap + other.Cap)
		out := target.Clone()
		out.Cap = capLim
		for _, el := range other.Elems {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			if !setHasSorted(out, el) {
				if capLim > 0 && uint64(len(out.Elems))+1 > capLim {
					return wrapBounded(Value{}, capLim, uint64(len(out.Elems))+1, 0, "set_union")
				}
				out = setAddSorted(out, el)
			}
		}
		return wrapBounded(out, capLim, uint64(len(out.Elems)), 0, "set_union")
	case ir.CollSetIntersect:
		other := args[0]
		capLim := effectiveCap(target.Cap)
		out := Value{Kind: ValSet, Cap: capLim}
		for _, el := range target.Elems {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			if setHasSorted(other, el) {
				out = setAddSorted(out, el)
			}
		}
		return wrapBounded(out, capLim, uint64(len(out.Elems)), 0, "set_intersect")
	case ir.CollSetDiff:
		other := args[0]
		capLim := effectiveCap(target.Cap)
		out := Value{Kind: ValSet, Cap: capLim}
		for _, el := range target.Elems {
			if err := ev.budget.chargeLoopIter(e.Span); err != nil {
				return Value{}, err
			}
			if !setHasSorted(other, el) {
				out = setAddSorted(out, el)
			}
		}
		return wrapBounded(out, capLim, uint64(len(out.Elems)), 0, "set_diff")
	case ir.CollSetItems:
		elems := make([]Value, len(target.Elems))
		for i, el := range target.Elems {
			elems[i] = el.Clone()
		}
		res := Value{Kind: ValSeq, Cap: target.Cap, Elems: elems}
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil

	// --- Queue ops ---
	case ir.CollQueueLen:
		return UInt64Val(uint64(len(target.Elems))), nil
	case ir.CollQueuePush:
		nextCap := target.Cap
		if nextCap < ^uint64(0) {
			nextCap++
		}
		capLim := effectiveCap(nextCap)
		newLen := uint64(len(target.Elems)) + 1
		if capLim > 0 && newLen > capLim {
			return wrapBounded(Value{}, capLim, newLen, 0, "queue_push")
		}
		out := make([]Value, len(target.Elems)+1)
		for i, el := range target.Elems {
			out[i] = el.Clone()
		}
		out[len(target.Elems)] = args[0].Clone()
		return wrapBounded(Value{Kind: ValQueue, Cap: capLim, Elems: out}, capLim, newLen, 0, "queue_push")
	case ir.CollQueuePeek:
		if len(target.Elems) == 0 {
			return OptionNone(), nil
		}
		return OptionSome(target.Elems[0]), nil
	case ir.CollQueuePop:
		if len(target.Elems) == 0 {
			return formatPopResult(ev.prog, outRT, false, Value{}, target.Clone()), nil
		}
		front := target.Elems[0].Clone()
		rest := make([]Value, len(target.Elems)-1)
		for i := 1; i < len(target.Elems); i++ {
			rest[i-1] = target.Elems[i].Clone()
		}
		nextQ := Value{Kind: ValQueue, Cap: target.Cap, Elems: rest}
		if err := ev.budget.chargeAlloc(nextQ.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return formatPopResult(ev.prog, outRT, true, front, nextQ), nil

	// --- PQueue ops ---
	case ir.CollPQueueLen:
		return UInt64Val(uint64(len(target.PQItems))), nil
	case ir.CollPQueuePush:
		nextCap := target.Cap
		if nextCap < ^uint64(0) {
			nextCap++
		}
		capLim := effectiveCap(nextCap)
		newLen := uint64(len(target.PQItems)) + 1
		if capLim > 0 && newLen > capLim {
			return wrapBounded(Value{}, capLim, newLen, 0, "pqueue_push")
		}
		item := PQueueItem{
			Elem: args[0].Clone(),
			Seq:  target.PQNextID,
		}
		if len(args) == 2 {
			item.Priority = args[1].Clone()
			item.HasPriority = true
		}
		next := target.Clone()
		next.Cap = capLim
		next.PQNextID = target.PQNextID + 1
		next.PQItems = append(next.PQItems, item)
		return wrapBounded(next, capLim, uint64(len(next.PQItems)), 0, "pqueue_push")
	case ir.CollPQueuePeek:
		if len(target.PQItems) == 0 {
			return OptionNone(), nil
		}
		bestIdx, err := pqueueBestIndex(target)
		if err != nil {
			return Value{}, err
		}
		best := target.PQItems[bestIdx]
		return OptionSome(formatPQItem(ev.prog, outRT, best)), nil
	case ir.CollPQueuePop:
		if len(target.PQItems) == 0 {
			return formatPopResult(ev.prog, outRT, false, Value{}, target.Clone()), nil
		}
		bestIdx, err := pqueueBestIndex(target)
		if err != nil {
			return Value{}, err
		}
		best := target.PQItems[bestIdx]
		rest := make([]PQueueItem, 0, len(target.PQItems)-1)
		for i, it := range target.PQItems {
			if i == bestIdx {
				continue
			}
			rest = append(rest, PQueueItem{
				Elem:        it.Elem.Clone(),
				Priority:    it.Priority.Clone(),
				HasPriority: it.HasPriority,
				Seq:         it.Seq,
			})
		}
		nextPQ := Value{Kind: ValPQueue, Cap: target.Cap, PQItems: rest, PQOrder: target.PQOrder, PQNextID: target.PQNextID}
		if err := ev.budget.chargeAlloc(nextPQ.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		itemVal := formatPQPopElem(ev.prog, outRT, best)
		return formatPopResult(ev.prog, outRT, true, itemVal, nextPQ), nil

	// --- Arena ops ---
	case ir.CollArenaLen:
		return UInt64Val(uint64(len(target.Elems))), nil
	case ir.CollArenaAlloc:
		return ev.evalArenaAlloc(e, target, args[0], outRT)
	case ir.CollArenaGet:
		ref := args[0]
		if ref.TypeName != "" && target.TypeName != "" && ref.TypeName != target.TypeName {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "arena_get Ref arena %q mismatches %q", ref.TypeName, target.TypeName)
		}
		if ref.RefIndex >= uint64(len(target.Elems)) {
			return OptionNone(), nil
		}
		return OptionSome(target.Elems[ref.RefIndex]), nil
	case ir.CollArenaSet:
		ref := args[0]
		if ref.TypeName != "" && target.TypeName != "" && ref.TypeName != target.TypeName {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "arena_set Ref arena %q mismatches %q", ref.TypeName, target.TypeName)
		}
		if ref.RefIndex >= uint64(len(target.Elems)) {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "arena_set index out of bounds")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "arena_set index %d out of bounds (len %d)", ref.RefIndex, len(target.Elems))
		}
		updated := target.Clone()
		updated.Elems[ref.RefIndex] = args[1].Clone()
		if err := ev.budget.chargeAlloc(updated.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		if isResult {
			return ResultOk(updated), nil
		}
		return updated, nil
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unknown collection op %q", e.CollOp)
	}
}

func (ev *evalSession) evalSeqSort(env *envFrame, e *ir.Expr, target Value) (Value, error) {
	n := len(target.Elems)
	desc := e.SortOrder == ir.OrderDesc
	if n <= 1 {
		res := target.Clone()
		if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return res, nil
	}

	// Case 1: KeyFn or 1-arg key extractor.
	var keyExpr *ir.Expr
	var fnName string
	isTwoArg := false
	if e.KeyFn != nil {
		keyExpr = e.KeyFn
	} else if e.Closure != nil {
		clVal, err := ev.evalExpr(env, e.Closure)
		if err != nil {
			return Value{}, err
		}
		if clVal.Kind != ValClosure || clVal.Closure == nil {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "seq_sort expects closure, got %s", clVal.Kind)
		}
		if len(clVal.Closure.Params) == 2 {
			isTwoArg = true
			return ev.evalSeqSortComparator(target, func(a, b Value) (Value, error) {
				return ev.invokeClosure(clVal.Closure, []Value{a, b}, e.Span)
			}, desc, e.Span)
		}
		return ev.evalSeqSortKey(target, func(a Value) (Value, error) {
			return ev.invokeClosure(clVal.Closure, []Value{a}, e.Span)
		}, desc, e.Span)
	} else if e.Name != "" {
		fnName = e.Name
		fn := ev.prog.LookupFunc(fnName)
		if fn == nil {
			return Value{}, newErr(ErrScope, e.Span, "seq_sort unknown function %q", fnName)
		}
		if len(fn.Params) == 2 {
			isTwoArg = true
			return ev.evalSeqSortComparator(target, func(a, b Value) (Value, error) {
				return ev.callFunction(fn, []Value{a, b}, e.Span)
			}, desc, e.Span)
		}
		return ev.evalSeqSortKey(target, func(a Value) (Value, error) {
			return ev.callFunction(fn, []Value{a}, e.Span)
		}, desc, e.Span)
	}
	_ = isTwoArg

	if keyExpr != nil {
		callFn, err := ev.resolveCallable(env, keyExpr, "", e.Span)
		if err != nil {
			return Value{}, err
		}
		return ev.evalSeqSortKey(target, func(a Value) (Value, error) {
			return callFn([]Value{a}, e.Span)
		}, desc, e.Span)
	}

	// Direct ordering on elements.
	out := make([]Value, n)
	for i, el := range target.Elems {
		out[i] = el.Clone()
	}
	var sortErr error
	sort.SliceStable(out, func(i, j int) bool {
		if sortErr != nil {
			return false
		}
		if err := ev.budget.chargeLoopIter(e.Span); err != nil {
			sortErr = err
			return false
		}
		c, err := CompareValue(out[i], out[j])
		if err != nil {
			sortErr = err
			return false
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
	if sortErr != nil {
		return Value{}, sortErr
	}
	res := Value{Kind: ValSeq, Cap: target.Cap, Elems: out}
	if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
		return Value{}, err
	}
	return res, nil
}

func (ev *evalSession) evalSeqSortKey(target Value, keyFn func(Value) (Value, error), desc bool, sp ir.Span) (Value, error) {
	type keyed struct {
		elem Value
		key  Value
	}
	items := make([]keyed, len(target.Elems))
	for i, el := range target.Elems {
		if err := ev.budget.chargeLoopIter(sp); err != nil {
			return Value{}, err
		}
		k, err := keyFn(el)
		if err != nil {
			return Value{}, err
		}
		items[i] = keyed{elem: el.Clone(), key: k}
	}
	var sortErr error
	sort.SliceStable(items, func(i, j int) bool {
		if sortErr != nil {
			return false
		}
		c, err := CompareValue(items[i].key, items[j].key)
		if err != nil {
			sortErr = err
			return false
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
	if sortErr != nil {
		return Value{}, sortErr
	}
	out := make([]Value, len(items))
	for i, it := range items {
		out[i] = it.elem
	}
	res := Value{Kind: ValSeq, Cap: target.Cap, Elems: out}
	if err := ev.budget.chargeAlloc(res.ApproxBytes(), sp); err != nil {
		return Value{}, err
	}
	return res, nil
}

func (ev *evalSession) evalSeqSortComparator(target Value, cmpFn func(Value, Value) (Value, error), desc bool, sp ir.Span) (Value, error) {
	out := make([]Value, len(target.Elems))
	for i, el := range target.Elems {
		out[i] = el.Clone()
	}
	var sortErr error
	sort.SliceStable(out, func(i, j int) bool {
		if sortErr != nil {
			return false
		}
		if err := ev.budget.chargeLoopIter(sp); err != nil {
			sortErr = err
			return false
		}
		a, b := out[i], out[j]
		if desc {
			a, b = b, a
		}
		cv, err := cmpFn(a, b)
		if err != nil {
			sortErr = err
			return false
		}
		switch cv.Kind {
		case ValBool:
			return cv.BoolVal
		case ValInt:
			return cv.IntVal < 0
		default:
			sortErr = newErr(ErrTypeMismatch, sp, "seq_sort comparator returned %s, expected signed int or Bool", cv.Kind)
			return false
		}
	})
	if sortErr != nil {
		return Value{}, sortErr
	}
	res := Value{Kind: ValSeq, Cap: target.Cap, Elems: out}
	if err := ev.budget.chargeAlloc(res.ApproxBytes(), sp); err != nil {
		return Value{}, err
	}
	return res, nil
}

func pqueueBestIndex(pq Value) (int, error) {
	bestIdx := 0
	desc := pq.PQOrder == ir.OrderDesc
	for i := 1; i < len(pq.PQItems); i++ {
		cur := pq.PQItems[i]
		best := pq.PQItems[bestIdx]
		var kCur, kBest Value
		if cur.HasPriority && best.HasPriority {
			kCur, kBest = cur.Priority, best.Priority
		} else {
			kCur, kBest = cur.Elem, best.Elem
		}
		c, err := CompareValue(kCur, kBest)
		if err != nil {
			return 0, err
		}
		better := false
		if desc {
			if c > 0 || (c == 0 && cur.Seq < best.Seq) {
				better = true
			}
		} else {
			if c < 0 || (c == 0 && cur.Seq < best.Seq) {
				better = true
			}
		}
		if better {
			bestIdx = i
		}
	}
	return bestIdx, nil
}

func formatPQItem(prog *ir.Program, outRT *ir.Type, it PQueueItem) Value {
	if outRT != nil && outRT.Kind == ir.TypeOption && it.HasPriority {
		inner := resolveNamed(prog, outRT.Elem)
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 {
			return TupleVal(it.Elem, it.Priority)
		}
	}
	return it.Elem.Clone()
}

func formatPQPopElem(prog *ir.Program, outRT *ir.Type, it PQueueItem) Value {
	if !it.HasPriority || outRT == nil {
		return it.Elem.Clone()
	}
	checkTuplePair := func(t *ir.Type) bool {
		rt := resolveNamed(prog, t)
		return rt != nil && rt.Kind == ir.TypeTuple && len(rt.Elems) == 2
	}
	if outRT.Kind == ir.TypeTuple && len(outRT.Elems) == 2 {
		opt := resolveNamed(prog, outRT.Elems[0])
		if opt != nil && opt.Kind == ir.TypeOption && checkTuplePair(opt.Elem) {
			return TupleVal(it.Elem, it.Priority)
		}
	}
	if outRT.Kind == ir.TypeOption {
		inner := resolveNamed(prog, outRT.Elem)
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 {
			// Option<(E, PQ)> vs Option<((E, P), PQ)> vs Option<(E, P)>
			if checkTuplePair(inner.Elems[0]) {
				return TupleVal(it.Elem, it.Priority)
			}
			sec := resolveNamed(prog, inner.Elems[1])
			if sec != nil && sec.Kind != ir.TypePQueue {
				return TupleVal(it.Elem, it.Priority)
			}
		}
	}
	return it.Elem.Clone()
}

func formatPopResult(prog *ir.Program, outRT *ir.Type, hasElem bool, elem Value, nextContainer Value) Value {
	if outRT != nil && outRT.Kind == ir.TypeOption {
		inner := resolveNamed(prog, outRT.Elem)
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 {
			sec := resolveNamed(prog, inner.Elems[1])
			if sec != nil && (sec.Kind == ir.TypeQueue || sec.Kind == ir.TypePQueue) {
				if !hasElem {
					return OptionNone()
				}
				return OptionSome(TupleVal(elem, nextContainer))
			}
		}
		if !hasElem {
			return OptionNone()
		}
		return OptionSome(elem)
	}
	// Default: (Option<E>, Container).
	if !hasElem {
		return TupleVal(OptionNone(), nextContainer)
	}
	return TupleVal(OptionSome(elem), nextContainer)
}

func (ev *evalSession) evalArenaAlloc(e *ir.Expr, target, elem Value, outRT *ir.Type) (Value, error) {
	capLim := target.Cap
	isTupleArenaResult := outRT != nil && outRT.Kind == ir.TypeTuple && len(outRT.Elems) == 2
	isResultTuple := false
	var errType *ir.Type
	if isTupleArenaResult {
		resR := resolveNamed(ev.prog, outRT.Elems[1])
		if resR != nil && resR.Kind == ir.TypeResult {
			errType = resR.Err
		}
	} else if outRT != nil && outRT.Kind == ir.TypeResult {
		errType = outRT.Err
		inner := resolveNamed(ev.prog, outRT.Elem)
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 {
			isResultTuple = true
		}
	}

	if capLim > 0 && uint64(len(target.Elems)) >= capLim {
		errVal := ResultErr(makeErrorValue(ev.prog, errType, ErrBoundsViolation, "arena capacity exceeded"))
		if isTupleArenaResult {
			return TupleVal(target.Clone(), errVal), nil
		}
		return errVal, nil
	}
	idx := uint64(len(target.Elems))
	updated := target.Clone()
	updated.Elems = append(updated.Elems, elem.Clone())
	if err := ev.budget.chargeAlloc(updated.ApproxBytes(), e.Span); err != nil {
		return Value{}, err
	}
	ref := RefVal(updated.TypeName, idx)
	if isTupleArenaResult {
		return TupleVal(updated, ResultOk(ref)), nil
	}
	if isResultTuple {
		return ResultOk(TupleVal(updated, ref)), nil
	}
	return ResultOk(ref), nil
}
