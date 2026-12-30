package emitgo

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func planBoundedAssign(outIsResult bool, okMin, okMax, maxBound uint64, hasLenExpr bool) (mode, helper string, checkMin bool, minVal, limit uint64) {
	if outIsResult {
		lim := okMax
		if maxBound > 0 && (okMax == 0 || maxBound < okMax) {
			lim = maxBound
		}
		return "result", "result", okMin > 0, okMin, lim
	}
	if okMax > 0 && hasLenExpr {
		lim := okMax
		if maxBound > 0 && maxBound < okMax {
			lim = maxBound
		}
		return "trap", "trap", okMin > 0, okMin, lim
	}
	return "direct", "", false, 0, 0
}

func (c *exprCompiler) wrapBoundedAssign(target string, outT *ir.Type, maxBound uint64, valExpr string, lenExpr string, errMsg string) {
	rt := c.em.resolveAlias(outT)
	isRes := rt != nil && rt.Kind == ir.TypeResult
	var okMin, okMax uint64
	if isRes {
		okT := c.em.resolveAlias(rt.Elem)
		okMin, okMax = okT.Min, okT.Max
	} else if rt != nil {
		okMin, okMax = rt.Min, rt.Max
	}
	mode, helper, checkMin, minVal, limit := planBoundedAssign(isRes, okMin, okMax, maxBound, lenExpr != "")
	if helper != "" {
		c.em.useHelper(helper)
	}
	minPrefix := ""
	if checkMin {
		minPrefix = belowMin(minVal, lenExpr)
	}
	switch mode {
	case "result":
		fmt.Fprintf(c.out, "if %suint64(%s) > uint64(%d) {\n", minPrefix, lenExpr, limit)
		fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rt.Elem), c.em.goType(rt.Err), c.em.defaultErrExpr(rt.Err, errMsg))
		c.out.WriteString("} else {\n")
		fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: %s}\n", target, c.em.goType(rt.Elem), c.em.goType(rt.Err), valExpr)
		c.out.WriteString("}\n")
		return
	case "trap":
		fmt.Fprintf(c.out, "if %suint64(%s) > uint64(%d) { panic(F5TrapError{Code: %q, Message: %q}) }\n",
			minPrefix, lenExpr, limit, string(ir.ErrBound), errMsg)
	}
	fmt.Fprintf(c.out, "%s = %s\n", target, valExpr)
}

// belowMin is the "too short, or" half of a bounds condition; a zero minimum needs none.
func belowMin(min uint64, lenExpr string) string {
	if min == 0 {
		return ""
	}
	return fmt.Sprintf("uint64(%s) < uint64(%d) || ", lenExpr, min)
}

// wrapSliceAssign assigns a slice whose runtime helper also reported whether the range was
// valid: an invalid one is Err for a Result output and an F5-BOUND trap for a plain one.
func (c *exprCompiler) wrapSliceAssign(target string, outT *ir.Type, maxBound uint64, valVar, okVar, op string) {
	rt := c.em.resolveAlias(outT)
	isResult := rt != nil && rt.Kind == ir.TypeResult
	if isResult {
		c.em.useHelper("result")
		fmt.Fprintf(c.out, "if !%s {\n%s = F5Result[%s, %s]{Ok: false, Err: %s}\n} else {\n",
			okVar, target, c.em.goType(rt.Elem), c.em.goType(rt.Err), c.em.defaultErrExpr(rt.Err, op+" invalid range"))
	} else {
		c.em.useHelper("trap")
		fmt.Fprintf(c.out, "if !%s { panic(F5TrapError{Code: %q, Message: %q}) }\n", okVar, string(ir.ErrBound), op+" invalid range")
	}
	c.wrapBoundedAssign(target, outT, maxBound, valVar, fmt.Sprintf("len(%s)", valVar), op+" length out of bounds")
	if isResult {
		c.out.WriteString("}\n")
	}
}

func (c *exprCompiler) emitCallableLambda(scope *lexScope, fnExpr *ir.Expr, fnName string, params []*ir.Type, retT *ir.Type) (string, bool) {
	if fnExpr != nil {
		clV, term := c.emitExpr(scope, fnExpr)
		if term {
			return "", true
		}
		rct := c.em.resolveAlias(c.exprType(scope, fnExpr))
		dispName := c.em.closureDispatchName(rct)
		var pDecls []string
		callArgs := []string{clV}
		if rct != nil && !rct.Effects.IsPure() {
			if c.hasRT {
				callArgs = append(callArgs, "f5rt")
			} else {
				c.em.needsP2P3Runtime = true
				callArgs = append(callArgs, "newF5Runtime(nil)")
			}
		}
		callArgs = append(callArgs, "f5Depth")
		for i, pt := range params {
			pn := fmt.Sprintf("_p%d", i)
			pDecls = append(pDecls, fmt.Sprintf("%s %s", pn, c.em.goType(pt)))
			callArgs = append(callArgs, pn)
		}
		return fmt.Sprintf("func(%s) %s { return %s(%s) }",
			strings.Join(pDecls, ", "), c.em.goType(retT), dispName, strings.Join(callArgs, ", ")), false
	}
	callee := c.em.prog.LookupFunc(fnName)
	calleeGo := c.em.implFuncName(fnName)
	var pDecls, pArgs []string
	if callee != nil && !callee.Effects.IsPure() {
		if c.hasRT {
			pArgs = append(pArgs, "f5rt")
		} else {
			c.em.needsP2P3Runtime = true
			pArgs = append(pArgs, "newF5Runtime(nil)")
		}
	}
	pArgs = append(pArgs, "f5Depth")
	for i, pt := range params {
		pn := fmt.Sprintf("_p%d", i)
		pDecls = append(pDecls, fmt.Sprintf("%s %s", pn, c.em.goType(pt)))
		pArgs = append(pArgs, pn)
	}
	return fmt.Sprintf("func(%s) %s { return %s(%s) }",
		strings.Join(pDecls, ", "), c.em.goType(retT), calleeGo, strings.Join(pArgs, ", ")), false
}

func (c *exprCompiler) emitCollOpTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	rtOut := c.em.resolveAlias(targetType)
	// Constructors.
	switch e.CollOp {
	case ir.CollMapNew:
		c.em.useHelper("map")
		fmt.Fprintf(c.out, "%s = F5Map[%s, %s]{Entries: make([]F5MapEntry[%s, %s], 0)}\n",
			target, c.em.goType(rtOut.Key), c.em.goType(rtOut.Elem), c.em.goType(rtOut.Key), c.em.goType(rtOut.Elem))
		return false
	case ir.CollSetNew:
		c.em.useHelper("set")
		fmt.Fprintf(c.out, "%s = F5Set[%s]{Items: make([]%s, 0)}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Elem))
		return false
	case ir.CollQueueNew:
		c.em.useHelper("queue")
		fmt.Fprintf(c.out, "%s = F5Queue[%s]{Items: make([]%s, 0)}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Elem))
		return false
	case ir.CollPQueueNew:
		c.em.useHelper("pqueue")
		elemGo := c.em.goType(rtOut.Elem)
		prioGo := c.em.goType(c.pqueuePrioType(rtOut))
		fmt.Fprintf(c.out, "%s = F5PQueue[%s, %s]{Items: make([]F5PQueueItem[%s, %s], 0)}\n", target, elemGo, prioGo, elemGo, prioGo)
		return false
	case ir.CollArenaNew:
		c.em.useHelper("arena")
		elemGo := c.em.goType(rtOut.Elem)
		maxCap := e.Capacity
		if rtOut.Max > 0 && rtOut.Max < maxCap {
			maxCap = rtOut.Max
		}
		fmt.Fprintf(c.out, "%s = F5Arena[%s]{Name: %q, Max: %d, Store: &F5ArenaStore[%s]{Max: %d}}\n",
			target, elemGo, rtOut.Name, maxCap, elemGo, maxCap)
		return false
	}

	recV, rTerm := c.emitExpr(scope, e.Target)
	if rTerm {
		return true
	}
	recT := c.em.resolveAlias(c.exprType(scope, e.Target))
	argVs := make([]string, len(e.Args))
	for i, a := range e.Args {
		v, term := c.emitExpr(scope, a)
		if term {
			return true
		}
		argVs[i] = v
	}

	switch e.CollOp {
	case ir.CollSeqLen:
		fmt.Fprintf(c.out, "%s = uint64(len(%s))\n", target, recV)
	case ir.CollSeqGet:
		c.em.useHelper("option")
		elGo := c.em.goType(recT.Elem)
		idx := c.indexCode(e.Args[0], argVs[0])
		fmt.Fprintf(c.out, "if uint64(%s) < uint64(len(%s)) {\n", idx, recV)
		fmt.Fprintf(c.out, "%s = F5Option[%s]{Some: true, Val: %s[%s]}\n", target, elGo, recV, idx)
		c.out.WriteString("} else {\n")
		fmt.Fprintf(c.out, "%s = F5Option[%s]{Some: false}\n}\n", target, elGo)
	case ir.CollSeqSlice:
		c.em.useHelper("seq")
		id := c.em.allocID()
		sliced, inRange := fmt.Sprintf("_slic_%d", id), fmt.Sprintf("_slok_%d", id)
		fmt.Fprintf(c.out, "%s, %s := f5SeqSlice(%s, uint64(%s), uint64(%s))\n", sliced, inRange, recV, argVs[0], argVs[1])
		c.wrapSliceAssign(target, targetType, e.Capacity, sliced, inRange, "seq_slice")
	case ir.CollSeqAppend:
		c.em.useHelper("seq")
		if e.Target != nil && (e.Target.Kind == ir.ExprVar || e.Target.Kind == ir.ExprMove) && c.uniqueSeqVars[recV] {
			c.emitUniqueSeqAppendTo(target, targetType, e.Capacity, recV, argVs[0])
			return false
		}
		app := fmt.Sprintf("_app_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5SeqAppend(%s, %s)\n", app, recV, argVs[0])
		c.wrapBoundedAssign(target, targetType, e.Capacity, app, fmt.Sprintf("len(%s)", app), "seq_append capacity exceeded")
	case ir.CollSeqConcat:
		c.em.useHelper("seq")
		cc := fmt.Sprintf("_conc_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5SeqConcat(%s, %s)\n", cc, recV, argVs[0])
		c.wrapBoundedAssign(target, targetType, e.Capacity, cc, fmt.Sprintf("len(%s)", cc), "seq_concat capacity exceeded")
	case ir.CollSeqReverse:
		c.em.useHelper("seq")
		fmt.Fprintf(c.out, "%s = f5SeqReverse(%s)\n", target, recV)
	case ir.CollSeqDistinct:
		c.em.useHelper("seq")
		fmt.Fprintf(c.out, "%s = f5SeqDistinct(%s, %s)\n", target, recV, c.em.ensureEqFunc(recT.Elem))
	case ir.CollSeqSort:
		return c.emitSeqSortTo(scope, target, e, recV, recT)
	case ir.CollSeqMap:
		outElem := c.callableReturnType(scope, e.Closure, e.Name)
		fnExpr, term := c.emitCallableLambda(scope, e.Closure, e.Name, []*ir.Type{recT.Elem}, outElem)
		if term {
			return true
		}
		c.em.useHelper("seq")
		fmt.Fprintf(c.out, "%s = f5SeqMap(%s, %s)\n", target, recV, fnExpr)
	case ir.CollSeqFilter:
		fnExpr, term := c.emitCallableLambda(scope, e.Closure, e.Name, []*ir.Type{recT.Elem}, ir.TBool())
		if term {
			return true
		}
		c.em.useHelper("seq")
		fmt.Fprintf(c.out, "%s = f5SeqFilter(%s, %s)\n", target, recV, fnExpr)
	case ir.CollSeqPartition:
		fnExpr, term := c.emitCallableLambda(scope, e.Closure, e.Name, []*ir.Type{recT.Elem}, ir.TBool())
		if term {
			return true
		}
		c.em.useHelper("seq")
		c.em.tupleArities[2] = true
		fmt.Fprintf(c.out, "%s = f5SeqPartition(%s, %s)\n", target, recV, fnExpr)
	case ir.CollSeqZip:
		c.em.useHelper("seq")
		c.em.tupleArities[2] = true
		fmt.Fprintf(c.out, "%s = f5SeqZip(%s, %s)\n", target, recV, argVs[0])

	// Map
	case ir.CollMapLen:
		fmt.Fprintf(c.out, "%s = uint64(len(%s.Entries))\n", target, recV)
	case ir.CollMapHas:
		c.em.useHelper("map")
		fmt.Fprintf(c.out, "%s = f5MapHas(%s, %s, %s)\n", target, recV, argVs[0], c.em.ensureCmpFunc(recT.Key))
	case ir.CollMapGet:
		c.em.useHelper("map")
		c.em.useHelper("option")
		fmt.Fprintf(c.out, "%s = f5MapGet(%s, %s, %s)\n", target, recV, argVs[0], c.em.ensureCmpFunc(recT.Key))
	case ir.CollMapPut:
		c.em.useHelper("map")
		mp := fmt.Sprintf("_mp_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5MapPut(%s, %s, %s, %s)\n", mp, recV, argVs[0], argVs[1], c.em.ensureCmpFunc(recT.Key))
		c.wrapBoundedAssign(target, targetType, e.Capacity, mp, fmt.Sprintf("len(%s.Entries)", mp), "map_put capacity exceeded")
	case ir.CollMapDelete:
		c.em.useHelper("map")
		fmt.Fprintf(c.out, "%s = f5MapDelete(%s, %s, %s)\n", target, recV, argVs[0], c.em.ensureCmpFunc(recT.Key))
	case ir.CollMapKeys:
		c.em.useHelper("map")
		fmt.Fprintf(c.out, "%s = f5MapKeys(%s)\n", target, recV)
	case ir.CollMapEntries:
		c.em.useHelper("map")
		c.em.tupleArities[2] = true
		fmt.Fprintf(c.out, "%s = f5MapEntries(%s)\n", target, recV)

	// Set
	case ir.CollSetLen:
		fmt.Fprintf(c.out, "%s = uint64(len(%s.Items))\n", target, recV)
	case ir.CollSetHas:
		c.em.useHelper("set")
		fmt.Fprintf(c.out, "%s = f5SetHas(%s, %s, %s)\n", target, recV, argVs[0], c.em.ensureCmpFunc(recT.Elem))
	case ir.CollSetAdd:
		c.em.useHelper("set")
		sa := fmt.Sprintf("_sa_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5SetAdd(%s, %s, %s)\n", sa, recV, argVs[0], c.em.ensureCmpFunc(recT.Elem))
		c.wrapBoundedAssign(target, targetType, e.Capacity, sa, fmt.Sprintf("len(%s.Items)", sa), "set_add capacity exceeded")
	case ir.CollSetRemove:
		c.em.useHelper("set")
		fmt.Fprintf(c.out, "%s = f5SetRemove(%s, %s, %s)\n", target, recV, argVs[0], c.em.ensureCmpFunc(recT.Elem))
	case ir.CollSetUnion:
		c.em.useHelper("set")
		su := fmt.Sprintf("_su_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5SetUnion(%s, %s, %s)\n", su, recV, argVs[0], c.em.ensureCmpFunc(recT.Elem))
		c.wrapBoundedAssign(target, targetType, e.Capacity, su, fmt.Sprintf("len(%s.Items)", su), "set_union capacity exceeded")
	case ir.CollSetIntersect:
		c.em.useHelper("set")
		si := fmt.Sprintf("_si_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5SetIntersect(%s, %s, %s)\n", si, recV, argVs[0], c.em.ensureCmpFunc(recT.Elem))
		c.wrapBoundedAssign(target, targetType, e.Capacity, si, fmt.Sprintf("len(%s.Items)", si), "set_intersect capacity exceeded")
	case ir.CollSetDiff:
		c.em.useHelper("set")
		sd := fmt.Sprintf("_sd_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5SetDiff(%s, %s, %s)\n", sd, recV, argVs[0], c.em.ensureCmpFunc(recT.Elem))
		c.wrapBoundedAssign(target, targetType, e.Capacity, sd, fmt.Sprintf("len(%s.Items)", sd), "set_diff capacity exceeded")
	case ir.CollSetItems:
		c.em.useHelper("set")
		fmt.Fprintf(c.out, "%s = f5SetItems(%s)\n", target, recV)

	// Queue
	case ir.CollQueueLen:
		fmt.Fprintf(c.out, "%s = uint64(len(%s.Items))\n", target, recV)
	case ir.CollQueuePush:
		c.em.useHelper("queue")
		qp := fmt.Sprintf("_qp_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5QueuePush(%s, %s)\n", qp, recV, argVs[0])
		c.wrapBoundedAssign(target, targetType, e.Capacity, qp, fmt.Sprintf("len(%s.Items)", qp), "queue_push capacity exceeded")
	case ir.CollQueuePeek:
		c.em.useHelper("queue")
		c.em.useHelper("option")
		fmt.Fprintf(c.out, "%s = f5QueuePeek(%s)\n", target, recV)
	case ir.CollQueuePop:
		c.em.useHelper("queue")
		c.em.useHelper("option")
		c.emitPopResultAssign(target, fmt.Sprintf("f5QueuePop(%s)", recV), recT.Elem, nil, targetType)

	// PQueue
	case ir.CollPQueueLen:
		fmt.Fprintf(c.out, "%s = uint64(len(%s.Items))\n", target, recV)
	case ir.CollPQueuePush:
		c.em.useHelper("pqueue")
		prioExpr := argVs[0]
		if recT.Priority != nil {
			prioExpr = argVs[1]
		}
		pqp := fmt.Sprintf("_pqp_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5PQueuePush(%s, %s, %s)\n", pqp, recV, argVs[0], prioExpr)
		c.wrapBoundedAssign(target, targetType, e.Capacity, pqp, fmt.Sprintf("len(%s.Items)", pqp), "pqueue_push capacity exceeded")
	case ir.CollPQueuePeek:
		c.em.useHelper("pqueue")
		c.em.useHelper("option")
		ord := string(recT.Order)
		if ord == "" {
			ord = string(ir.OrderAsc)
		}
		prioCmp := c.em.ensureCmpFunc(c.pqueuePrioType(recT))
		if rtOut.Kind == ir.TypeOption {
			if c.isPQueuePair(rtOut.Elem, recT) {
				c.em.tupleArities[2] = true
				fmt.Fprintf(c.out, "%s = f5PQueuePeekPair(%s, %s, %q)\n", target, recV, prioCmp, ord)
				break
			}
		}
		fmt.Fprintf(c.out, "%s = f5PQueuePeek(%s, %s, %q)\n", target, recV, prioCmp, ord)
	case ir.CollPQueuePop:
		c.em.useHelper("pqueue")
		c.em.useHelper("option")
		ord := string(recT.Order)
		if ord == "" {
			ord = string(ir.OrderAsc)
		}
		prioCmp := c.em.ensureCmpFunc(c.pqueuePrioType(recT))
		var popCall string
		hasPair := false
		elemCheck := func(t *ir.Type) bool { return c.isPQueuePair(t, recT) }
		if rtOut.Kind == ir.TypeOption {
			if elemCheck(rtOut.Elem) {
				hasPair = true
			} else if inner := c.em.resolveAlias(rtOut.Elem); inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 && elemCheck(inner.Elems[0]) {
				hasPair = true
			}
		} else if rtOut.Kind == ir.TypeTuple && len(rtOut.Elems) == 2 {
			opt := c.em.resolveAlias(rtOut.Elems[0])
			if opt != nil && opt.Kind == ir.TypeOption && elemCheck(opt.Elem) {
				hasPair = true
			}
		}
		if hasPair {
			c.em.tupleArities[2] = true
			popCall = fmt.Sprintf("f5PQueuePopPair(%s, %s, %q)", recV, prioCmp, ord)
		} else {
			popCall = fmt.Sprintf("f5PQueuePop(%s, %s, %q)", recV, prioCmp, ord)
		}
		c.emitPopResultAssign(target, popCall, recT.Elem, recT.Priority, targetType)

	// Arena
	case ir.CollArenaLen:
		c.em.useHelper("arena")
		fmt.Fprintf(c.out, "%s = f5ArenaLen(%s)\n", target, recV)
	case ir.CollArenaGet:
		c.em.useHelper("arena")
		c.em.useHelper("option")
		fmt.Fprintf(c.out, "%s = f5ArenaGet(%s, %s)\n", target, recV, argVs[0])
	case ir.CollArenaAlloc:
		c.em.useHelper("arena")
		c.em.useHelper("result")
		refVar := fmt.Sprintf("_aref_%d", c.em.allocID())
		okVar := fmt.Sprintf("_aok_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := f5ArenaAlloc(%s, %s)\n", refVar, okVar, recV, argVs[0])
		if rtOut.Kind == ir.TypeResult {
			okT := c.em.resolveAlias(rtOut.Elem)
			if okT != nil && okT.Kind == ir.TypeTuple && len(okT.Elems) == 2 {
				c.em.tupleArities[2] = true
				fmt.Fprintf(c.out, "if %s { %s = F5Result[%s, %s]{Ok: true, Val: %s{F0: %s, F1: %s}} } else { %s = F5Result[%s, %s]{Ok: false, Err: %s} }\n",
					okVar, target, c.em.goType(okT), c.em.goType(rtOut.Err), c.em.goType(okT), recV, refVar,
					target, c.em.goType(okT), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "arena capacity exceeded"))
			} else {
				fmt.Fprintf(c.out, "if %s { %s = F5Result[%s, %s]{Ok: true, Val: %s} } else { %s = F5Result[%s, %s]{Ok: false, Err: %s} }\n",
					okVar, target, c.em.goType(okT), c.em.goType(rtOut.Err), refVar,
					target, c.em.goType(okT), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "arena capacity exceeded"))
			}
		} else if rtOut.Kind == ir.TypeTuple && len(rtOut.Elems) == 2 {
			c.em.tupleArities[2] = true
			resT := c.em.resolveAlias(rtOut.Elems[1])
			resGo := c.em.goType(resT)
			fmt.Fprintf(c.out, "if %s { %s = %s{F0: %s, F1: %s{Ok: true, Val: %s}} } else { %s = %s{F0: %s, F1: %s{Ok: false, Err: %s}} }\n",
				okVar, target, c.em.goType(rtOut), recV, resGo, refVar,
				target, c.em.goType(rtOut), recV, resGo, c.em.defaultErrExpr(resT.Err, "arena capacity exceeded"))
		}
	case ir.CollArenaSet:
		c.em.useHelper("arena")
		c.em.useHelper("result")
		outAr := fmt.Sprintf("_arset_%d", c.em.allocID())
		okVar := fmt.Sprintf("_arsok_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := f5ArenaSet(%s, %s, %s)\n", outAr, okVar, recV, argVs[0], argVs[1])
		if rtOut.Kind == ir.TypeResult {
			fmt.Fprintf(c.out, "if %s { %s = F5Result[%s, %s]{Ok: true, Val: %s} } else { %s = F5Result[%s, %s]{Ok: false, Err: %s} }\n",
				okVar, target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), outAr,
				target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "invalid arena ref"))
		} else {
			fmt.Fprintf(c.out, "%s = %s\n", target, outAr)
		}
	}
	return false
}

func (c *exprCompiler) emitPopResultAssign(target, popCall string, elemT, prioT, targetType *ir.Type) {
	rtOut := c.em.resolveAlias(targetType)
	c.em.tupleArities[2] = true
	resTup := fmt.Sprintf("_popRes_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := %s\n", resTup, popCall)

	_ = elemT
	_ = prioT
	if rtOut.Kind == ir.TypeTuple && len(rtOut.Elems) == 2 {
		fmt.Fprintf(c.out, "%s = %s\n", target, resTup)
		return
	}
	if rtOut.Kind == ir.TypeOption {
		inner := c.em.resolveAlias(rtOut.Elem)
		optGo := c.em.goType(rtOut)
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 && c.em.canonicalTypeKey(inner.Elems[1]) == c.em.canonicalTypeKey(c.em.resolveAlias(targetType)) {
			// Option<(Elem, Container)> - impossible since targetType is Option, check container kind:
		}
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 && (c.em.resolveAlias(inner.Elems[1]).Kind == ir.TypeQueue || c.em.resolveAlias(inner.Elems[1]).Kind == ir.TypePQueue) {
			tupGo := c.em.goType(inner)
			fmt.Fprintf(c.out, "if %s.F0.Some { %s = %s{Some: true, Val: %s{F0: %s.F0.Val, F1: %s.F1}} } else { %s = %s{Some: false} }\n",
				resTup, target, optGo, tupGo, resTup, resTup, target, optGo)
			return
		}
		fmt.Fprintf(c.out, "%s = %s.F0\n", target, resTup)
	}
}

func (c *exprCompiler) emitSeqSortTo(scope *lexScope, target string, e *ir.Expr, recV string, recT *ir.Type) bool {
	f5sort := c.em.useImport("f5sort", "sort")
	f5slices := c.em.useImport("f5slices", "slices")
	desc := e.SortOrder == ir.OrderDesc
	outVar := fmt.Sprintf("_sorted_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := %s.Clone(%s)\n", outVar, f5slices, recV)

	// Determine comparator mode.
	var fnExpr *ir.Expr = e.KeyFn
	var fnName string = e.Name
	arity := 1
	var retT *ir.Type
	if e.KeyFn != nil {
		retT = c.callableReturnType(scope, e.KeyFn, "")
	} else if e.Closure != nil {
		fnExpr = e.Closure
		rct := c.em.resolveAlias(c.exprType(scope, e.Closure))
		arity = len(rct.Params)
		retT = rct.Return
	} else if e.Name != "" {
		if fn := c.em.prog.LookupFunc(e.Name); fn != nil {
			arity = len(fn.Params)
			retT = fn.Return
		}
	} else {
		cmpFn := c.em.ensureCmpFunc(recT.Elem)
		if desc {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[i], %s[j]) > 0 })\n", f5sort, outVar, cmpFn, outVar, outVar)
		} else {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[i], %s[j]) < 0 })\n", f5sort, outVar, cmpFn, outVar, outVar)
		}
		fmt.Fprintf(c.out, "%s = %s\n", target, outVar)
		return false
	}

	if arity == 1 {
		keyFn, term := c.emitCallableLambda(scope, fnExpr, fnName, []*ir.Type{recT.Elem}, retT)
		if term {
			return true
		}
		keyTGo := c.em.goType(retT)
		cmpFn := c.em.ensureCmpFunc(retT)
		// Schwartzian transform preserves deterministic key order cleanly even for multi-key sorts.
		idxVar := fmt.Sprintf("_sIdx_%d", c.em.allocID())
		kfVar := fmt.Sprintf("_kf_%d", c.em.allocID())
		type entryT struct{}
		_ = entryT{}
		fmt.Fprintf(c.out, "type _f5SortEnt_%d struct { idx int; key %s; val %s }\n", c.em.allocID(), keyTGo, c.em.goType(recT.Elem))
		id := c.em.nextID
		fmt.Fprintf(c.out, "%s := %s\n", kfVar, keyFn)
		entsVar := fmt.Sprintf("_sEnts_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := make([]_f5SortEnt_%d, len(%s))\n", entsVar, id, outVar)
		fmt.Fprintf(c.out, "for %s, v := range %s { %s[%s] = _f5SortEnt_%d{idx: %s, key: %s(v), val: v} }\n",
			idxVar, outVar, entsVar, idxVar, id, idxVar, kfVar)
		if desc {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[i].key, %s[j].key) > 0 })\n", f5sort, entsVar, cmpFn, entsVar, entsVar)
		} else {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[i].key, %s[j].key) < 0 })\n", f5sort, entsVar, cmpFn, entsVar, entsVar)
		}
		fmt.Fprintf(c.out, "for i, ent := range %s { %s[i] = ent.val }\n", entsVar, outVar)
		fmt.Fprintf(c.out, "%s = %s\n", target, outVar)
		return false
	}

	// 2-arg comparator returning Bool or signed int.
	cmpCall, term := c.emitCallableLambda(scope, fnExpr, fnName, []*ir.Type{recT.Elem, recT.Elem}, retT)
	if term {
		return true
	}
	cfVar := fmt.Sprintf("_cf_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := %s\n", cfVar, cmpCall)
	rRet := c.em.resolveAlias(retT)
	if rRet != nil && rRet.Kind == ir.TypeBool {
		if desc {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[j], %s[i]) })\n", f5sort, outVar, cfVar, outVar, outVar)
		} else {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[i], %s[j]) })\n", f5sort, outVar, cfVar, outVar, outVar)
		}
	} else {
		if desc {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[i], %s[j]) > 0 })\n", f5sort, outVar, cfVar, outVar, outVar)
		} else {
			fmt.Fprintf(c.out, "%s.SliceStable(%s, func(i, j int) bool { return %s(%s[i], %s[j]) < 0 })\n", f5sort, outVar, cfVar, outVar, outVar)
		}
	}
	fmt.Fprintf(c.out, "%s = %s\n", target, outVar)
	return false
}

func (c *exprCompiler) collectOrderedOperands(scope *lexScope, e *ir.Expr) ([]string, bool) {
	var exprs []*ir.Expr
	if e.Target != nil {
		exprs = append(exprs, e.Target)
	}
	if e.Value != nil {
		exprs = append(exprs, e.Value)
	}
	exprs = append(exprs, e.Args...)
	vals := make([]string, len(exprs))
	for i, ex := range exprs {
		v, term := c.emitExpr(scope, ex)
		if term {
			return nil, true
		}
		vals[i] = v
	}
	return vals, false
}

func (c *exprCompiler) emitStringOpTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	ops, term := c.collectOrderedOperands(scope, e)
	if term {
		return true
	}
	switch e.StringOp {
	case ir.StrByteLen:
		fmt.Fprintf(c.out, "%s = uint64(len(%s))\n", target, ops[0])
	case ir.StrScalarLen:
		f5utf8 := c.em.useImport("f5utf8", "unicode/utf8")
		fmt.Fprintf(c.out, "%s = uint64(%s.RuneCountInString(%s))\n", target, f5utf8, ops[0])
	case ir.StrByteAt:
		c.em.useHelper("option")
		c.emitByteAt(target, lastOperand(e), ops[0], ops[1])
	case ir.StrScalarAt:
		c.em.useHelper("str")
		c.em.useHelper("option")
		fmt.Fprintf(c.out, "%s = f5StrScalarAt(%s, uint64(%s))\n", target, ops[0], ops[1])
	case ir.StrByteSlice:
		c.em.useHelper("str")
		sv := fmt.Sprintf("_sbs_%d", c.em.allocID())
		ov := fmt.Sprintf("_sbok_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := f5StrByteSlice(%s, uint64(%s), uint64(%s))\n", sv, ov, ops[0], ops[1], ops[2])
		f5utf8 := c.em.useImport("f5utf8", "unicode/utf8")
		if rtOut := c.em.resolveAlias(targetType); rtOut != nil && rtOut.Kind == ir.TypeResult {
			fmt.Fprintf(c.out, "%s = %s && %s.ValidString(%s)\n", ov, ov, f5utf8, sv)
		} else {
			c.em.useHelper("trap")
			fmt.Fprintf(c.out, "if !%s.ValidString(%s) { panic(F5TrapError{Code: \"F5-UTF8\", Message: \"byte_slice splits a UTF-8 character\"}) }\n", f5utf8, sv)
		}
		c.wrapSliceAssign(target, targetType, e.Capacity, sv, ov, "byte_slice")
	case ir.StrScalarSlice:
		c.em.useHelper("str")
		id := c.em.allocID()
		sv, ov := fmt.Sprintf("_sss_%d", id), fmt.Sprintf("_ssok_%d", id)
		fmt.Fprintf(c.out, "%s, %s := f5StrScalarSlice(%s, uint64(%s), uint64(%s))\n", sv, ov, ops[0], ops[1], ops[2])
		c.wrapSliceAssign(target, targetType, e.Capacity, sv, ov, "scalar_slice")
	case ir.StrTrim:
		f5str := c.em.useImport("f5strings", "strings")
		fmt.Fprintf(c.out, "%s = %s.TrimSpace(%s)\n", target, f5str, ops[0])
	case ir.StrToBytes:
		fmt.Fprintf(c.out, "%s = []byte(%s)\n", target, ops[0])
	case ir.StrFromBytes:
		f5utf8 := c.em.useImport("f5utf8", "unicode/utf8")
		c.em.useHelper("result")
		rtOut := c.em.resolveAlias(targetType)
		okT := c.em.resolveAlias(rtOut.Elem)
		fmt.Fprintf(c.out, "if !%s.Valid(%s) || uint64(len(%s)) < %d || (%d > 0 && uint64(len(%s)) > %d) {\n",
			f5utf8, ops[0], ops[0], okT.Min, okT.Max, ops[0], okT.Max)
		fmt.Fprintf(c.out, "%s = F5Result[string, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "invalid utf-8 or bounds"))
		c.out.WriteString("} else {\n")
		fmt.Fprintf(c.out, "%s = F5Result[string, %s]{Ok: true, Val: string(%s)}\n}\n", target, c.em.goType(rtOut.Err), ops[0])
	case ir.StrContains:
		f5str := c.em.useImport("f5strings", "strings")
		fmt.Fprintf(c.out, "%s = %s.Contains(%s, %s)\n", target, f5str, ops[0], ops[1])
	case ir.StrStartsWith:
		f5str := c.em.useImport("f5strings", "strings")
		fmt.Fprintf(c.out, "%s = %s.HasPrefix(%s, %s)\n", target, f5str, ops[0], ops[1])
	case ir.StrEndsWith:
		f5str := c.em.useImport("f5strings", "strings")
		fmt.Fprintf(c.out, "%s = %s.HasSuffix(%s, %s)\n", target, f5str, ops[0], ops[1])
	case ir.StrEq:
		fmt.Fprintf(c.out, "%s = (%s == %s)\n", target, ops[0], ops[1])
	case ir.StrSplit:
		f5str := c.em.useImport("f5strings", "strings")
		spV := fmt.Sprintf("_split_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s.Split(%s, %s)\n", spV, f5str, ops[0], ops[1])
		c.wrapBoundedAssign(target, targetType, e.Capacity, spV, fmt.Sprintf("len(%s)", spV), "string split capacity exceeded")
	case ir.StrJoin:
		f5str := c.em.useImport("f5strings", "strings")
		jnV := fmt.Sprintf("_join_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s.Join(%s, %s)\n", jnV, f5str, ops[0], ops[1])
		c.wrapBoundedAssign(target, targetType, e.Capacity, jnV, fmt.Sprintf("len(%s)", jnV), "string join capacity exceeded")
	case ir.StrConcat:
		ccV := fmt.Sprintf("_sconc_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s + %s\n", ccV, ops[0], ops[1])
		c.wrapBoundedAssign(target, targetType, e.Capacity, ccV, fmt.Sprintf("len(%s)", ccV), "string concat capacity exceeded")
	}
	return false
}

func (c *exprCompiler) emitBytesOpTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	ops, term := c.collectOrderedOperands(scope, e)
	if term {
		return true
	}
	switch e.BytesOp {
	case ir.BytesLen:
		fmt.Fprintf(c.out, "%s = uint64(len(%s))\n", target, ops[0])
	case ir.BytesAt:
		c.em.useHelper("option")
		c.emitByteAt(target, lastOperand(e), ops[0], ops[1])
	case ir.BytesEq:
		f5bytes := c.em.useImport("f5bytes", "bytes")
		fmt.Fprintf(c.out, "%s = %s.Equal(%s, %s)\n", target, f5bytes, ops[0], ops[1])
	case ir.BytesSlice:
		c.em.useHelper("bytes")
		id := c.em.allocID()
		bs, ov := fmt.Sprintf("_bsl_%d", id), fmt.Sprintf("_bsok_%d", id)
		fmt.Fprintf(c.out, "%s, %s := f5BytesSlice(%s, uint64(%s), uint64(%s))\n", bs, ov, ops[0], ops[1], ops[2])
		c.wrapSliceAssign(target, targetType, e.Capacity, bs, ov, "bytes_slice")
	case ir.BytesConcat:
		c.em.useHelper("bytes")
		bc := fmt.Sprintf("_bconc_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5BytesConcat(%s, %s)\n", bc, ops[0], ops[1])
		c.wrapBoundedAssign(target, targetType, e.Capacity, bc, fmt.Sprintf("len(%s)", bc), "bytes_concat capacity exceeded")
	case ir.BytesHexEncode:
		f5hex := c.em.useImport("f5hex", "encoding/hex")
		hx := fmt.Sprintf("_hex_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s.EncodeToString(%s)\n", hx, f5hex, ops[0])
		c.wrapBoundedAssign(target, targetType, e.Capacity, hx, fmt.Sprintf("len(%s)", hx), "bytes_hex_encode capacity exceeded")
	case ir.BytesHexDecode:
		f5hex := c.em.useImport("f5hex", "encoding/hex")
		c.em.useHelper("result")
		rtOut := c.em.resolveAlias(targetType)
		okT := c.em.resolveAlias(rtOut.Elem)
		decV := fmt.Sprintf("_hdec_%d", c.em.allocID())
		errV := fmt.Sprintf("_herr_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := %s.DecodeString(%s)\n", decV, errV, f5hex, ops[0])
		fmt.Fprintf(c.out, "if %s != nil || uint64(len(%s)) < %d || (%d > 0 && uint64(len(%s)) > %d) {\n",
			errV, decV, okT.Min, okT.Max, decV, okT.Max)
		fmt.Fprintf(c.out, "%s = F5Result[[]byte, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "invalid hex or bytes bound"))
		c.out.WriteString("} else {\n")
		fmt.Fprintf(c.out, "%s = F5Result[[]byte, %s]{Ok: true, Val: %s}\n}\n", target, c.em.goType(rtOut.Err), decV)
	}
	return false
}

func (c *exprCompiler) ensureRegexVar(pat string) string {
	if name, ok := c.em.reVars[pat]; ok {
		return name
	}
	c.em.useImport("f5re", "regexp")
	name := c.em.allocTopName(fmt.Sprintf("f5Re_%d", c.em.allocID()), false)
	c.em.reVars[pat] = name
	return name
}

func (c *exprCompiler) emitRegexOpTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	ops, term := c.collectOrderedOperands(scope, e)
	if term {
		return true
	}
	reVar := c.ensureRegexVar(e.Pattern)
	rtOut := c.em.resolveAlias(targetType)
	isRes := rtOut != nil && rtOut.Kind == ir.TypeResult

	checkBoundFail := func(msg string) {
		if isRes {
			c.em.useHelper("result")
			fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n",
				target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, msg))
		} else {
			c.em.useHelper("trap")
			fmt.Fprintf(c.out, "panic(F5TrapError{Code: %q, Message: %q})\n", string(ir.ErrBound), msg)
		}
	}

	fmt.Fprintf(c.out, "if uint64(len(%s)) > uint64(%d) {\n", ops[0], e.MaxInputBytes)
	checkBoundFail("regex input exceeds MaxInputBytes")
	c.out.WriteString("} else {\n")
	switch e.RegexOp {
	case ir.RegexMatch:
		fmt.Fprintf(c.out, "%s = %s.MatchString(%s)\n", target, reVar, ops[0])
	case ir.RegexFind:
		c.em.useHelper("option")
		loc := fmt.Sprintf("_loc_%d", c.em.allocID())
		optVal := fmt.Sprintf("_ropt_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s.FindStringIndex(%s)\n", loc, reVar, ops[0])
		fmt.Fprintf(c.out, "var %s F5Option[string]\n", optVal)
		fmt.Fprintf(c.out, "if %s != nil { %s = F5Option[string]{Some: true, Val: %s[%s[0]:%s[1]]} }\n", loc, optVal, ops[0], loc, loc)
		if isRes {
			c.em.useHelper("result")
			fmt.Fprintf(c.out, "%s = F5Result[F5Option[string], %s]{Ok: true, Val: %s}\n", target, c.em.goType(rtOut.Err), optVal)
		} else {
			fmt.Fprintf(c.out, "%s = %s\n", target, optVal)
		}
	case ir.RegexCapture:
		c.emitRegexCaptureInner(target, targetType, reVar, ops[0])
	case ir.RegexReplace:
		repV := fmt.Sprintf("_repV_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s.ReplaceAllString(%s, %s)\n", repV, reVar, ops[0], ops[1])
		c.wrapBoundedAssign(target, targetType, e.Capacity, repV, fmt.Sprintf("len(%s)", repV), "regex_replace capacity exceeded")
	}
	c.out.WriteString("}\n")
	return false
}

func (c *exprCompiler) emitRegexCaptureInner(target string, targetType *ir.Type, reVar, inputVar string) {
	rtOut := c.em.resolveAlias(targetType)
	isRes := rtOut.Kind == ir.TypeResult
	unwrapRes := rtOut
	if isRes {
		unwrapRes = c.em.resolveAlias(rtOut.Elem)
	}
	isOpt := unwrapRes.Kind == ir.TypeOption
	seqT := unwrapRes
	if isOpt {
		seqT = c.em.resolveAlias(unwrapRes.Elem)
	}
	elemOpt := c.em.resolveAlias(seqT.Elem).Kind == ir.TypeOption

	idxVar := fmt.Sprintf("_subIdx_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := %s.FindStringSubmatchIndex(%s)\n", idxVar, reVar, inputVar)

	buildSeq := func(resSeq string) {
		if elemOpt {
			c.em.useHelper("option")
			fmt.Fprintf(c.out, "%s := make([]F5Option[string], len(%s)/2)\n", resSeq, idxVar)
			fmt.Fprintf(c.out, "for i := 0; i+1 < len(%s); i += 2 {\n", idxVar)
			fmt.Fprintf(c.out, "\tif %s[i] >= 0 { %s[i/2] = F5Option[string]{Some: true, Val: %s[%s[i]:%s[i+1]]} }\n}\n", idxVar, resSeq, inputVar, idxVar, idxVar)
		} else {
			fmt.Fprintf(c.out, "%s := make([]string, len(%s)/2)\n", resSeq, idxVar)
			fmt.Fprintf(c.out, "for i := 0; i+1 < len(%s); i += 2 {\n", idxVar)
			fmt.Fprintf(c.out, "\tif %s[i] >= 0 { %s[i/2] = %s[%s[i]:%s[i+1]] }\n}\n", idxVar, resSeq, inputVar, idxVar, idxVar)
		}
	}

	assignFinal := func(valExpr string) {
		if isRes {
			c.em.useHelper("result")
			fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), valExpr)
		} else {
			fmt.Fprintf(c.out, "%s = %s\n", target, valExpr)
		}
	}

	if isOpt {
		c.em.useHelper("option")
		seqVar := fmt.Sprintf("_cSeq_%d", c.em.allocID())
		optGo := c.em.goType(unwrapRes)
		fmt.Fprintf(c.out, "if %s == nil {\n", idxVar)
		assignFinal(fmt.Sprintf("%s{Some: false}", optGo))
		c.out.WriteString("} else {\n")
		buildSeq(seqVar)
		assignFinal(fmt.Sprintf("%s{Some: true, Val: %s}", optGo, seqVar))
		c.out.WriteString("}\n")
	} else {
		seqVar := fmt.Sprintf("_cSeq_%d", c.em.allocID())
		buildSeq(seqVar)
		assignFinal(seqVar)
	}
}

func (c *exprCompiler) emitJsonLitTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	c.em.useHelper("json")
	rt := c.em.resolveAlias(targetType)
	var valExpr string
	var scalarVal string
	var scalarType *ir.Type
	switch e.JsonKind {
	case ir.JsonMissing:
		fmt.Fprintf(c.out, "%s = F5JsonPresence[%s]{State: F5JsonPresentMissing}\n", target, c.em.goType(rt.Elem))
		return false
	case ir.JsonNull:
		if rt != nil && rt.Kind == ir.TypeJsonPresence {
			fmt.Fprintf(c.out, "%s = F5JsonPresence[%s]{State: F5JsonPresentNull}\n", target, c.em.goType(rt.Elem))
			return false
		}
		valExpr = "F5JsonValue{Kind: F5JsonKindNull}"
	case ir.JsonBool:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		scalarVal = v
		scalarType = c.exprType(scope, e.Value)
		valExpr = fmt.Sprintf("F5JsonValue{Kind: F5JsonKindBool, Bool: %s}", v)
	case ir.JsonNumber:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		scalarVal = v
		scalarType = c.exprType(scope, e.Value)
		vt := c.em.resolveAlias(scalarType)
		f5fmt := c.em.useImport("f5fmt", "fmt")
		f5strconv := c.em.useImport("f5strconv", "strconv")
		if vt.Kind == ir.TypeFixed {
			c.em.useHelper("fixed")
			c.em.useHelper("app_json_fixed")
			valExpr = fmt.Sprintf("F5JsonValue{Kind: F5JsonKindNumber, NumRaw: f5AppJsonFormatFixed(int64(%s), %d), Num: f5FixedToFloat64(int64(%s), %d)}", v, vt.Scale, v, vt.Scale)
		} else if vt.Kind == ir.TypeFloat64 {
			f5math := c.em.useImport("f5math", "math")
			c.em.useHelper("trap")
			fv := fmt.Sprintf("_jfn_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s := float64(%s)\n", fv, v)
			fmt.Fprintf(c.out, "if %s.IsNaN(%s) || %s.IsInf(%s, 0) { panic(F5TrapError{Code: %q, Message: \"non-finite Float64 cannot be represented in JSON\"}) }\n", f5math, fv, f5math, fv, string(ir.ErrSerializable))
			valExpr = fmt.Sprintf("F5JsonValue{Kind: F5JsonKindNumber, NumRaw: %s.FormatFloat(%s, 'g', -1, 64), Num: %s}", f5strconv, fv, fv)
		} else {
			valExpr = fmt.Sprintf("F5JsonValue{Kind: F5JsonKindNumber, NumRaw: %s.Sprint(%s), Num: float64(%s)}", f5fmt, v, v)
		}
	case ir.JsonString:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		scalarVal = v
		scalarType = c.exprType(scope, e.Value)
		valExpr = fmt.Sprintf("F5JsonValue{Kind: F5JsonKindString, Str: %s}", v)
	case ir.JsonArray:
		elems := make([]string, len(e.Args))
		for i, a := range e.Args {
			av, term := c.emitExpr(scope, a)
			if term {
				return true
			}
			at := c.exprType(scope, a)
			if c.em.resolveAlias(at).Kind == ir.TypeJsonValue {
				elems[i] = av
			} else if encFn := c.em.ensureAppJsonEncoder(at, a.Span); encFn != "" {
				c.em.useHelper("trap")
				jeV := fmt.Sprintf("_jlit_%d", c.em.allocID())
				jeE := fmt.Sprintf("_jlite_%d", c.em.allocID())
				fmt.Fprintf(c.out, "%s, %s := %s(%s)\n", jeV, jeE, encFn, av)
				fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", jeE, string(ir.ErrSerializable), jeE)
				elems[i] = jeV
			} else {
				return false
			}
		}
		valExpr = fmt.Sprintf("F5JsonValue{Kind: F5JsonKindArray, Array: []F5JsonValue{%s}}", strings.Join(elems, ", "))
	case ir.JsonObject:
		kvs := fmt.Sprintf("_jkvs_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := make([]F5JsonKV, 0, %d)\n", kvs, len(e.Fields))
		for _, f := range e.Fields {
			fv, term := c.emitExpr(scope, f.Value)
			if term {
				return true
			}
			ft := c.exprType(scope, f.Value)
			rft := c.em.resolveAlias(ft)
			switch {
			case rft != nil && rft.Kind == ir.TypeJsonPresence:
				fmt.Fprintf(c.out, "if %s.State == F5JsonPresentMissing || %s.State == F5JsonPresentNull {\n", fv, fv)
				fmt.Fprintf(c.out, "%s = append(%s, F5JsonKV{Key: %q, Val: F5JsonValue{Kind: F5JsonKindNull}})\n", kvs, kvs, f.Name)
				fmt.Fprintf(c.out, "} else if %s.State == F5JsonPresentValue {\n", fv)
				if c.em.resolveAlias(rft.Elem).Kind == ir.TypeJsonValue {
					fmt.Fprintf(c.out, "%s = append(%s, F5JsonKV{Key: %q, Val: %s.Val})\n}\n", kvs, kvs, f.Name, fv)
				} else if encFn := c.em.ensureAppJsonEncoder(rft.Elem, f.Span); encFn != "" {
					c.em.useHelper("trap")
					jeV := fmt.Sprintf("_jlit_%d", c.em.allocID())
					jeE := fmt.Sprintf("_jlite_%d", c.em.allocID())
					fmt.Fprintf(c.out, "%s, %s := %s(%s.Val)\n", jeV, jeE, encFn, fv)
					fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", jeE, string(ir.ErrSerializable), jeE)
					fmt.Fprintf(c.out, "%s = append(%s, F5JsonKV{Key: %q, Val: %s})\n}\n", kvs, kvs, f.Name, jeV)
				} else {
					return false
				}
			case rft != nil && rft.Kind == ir.TypeJsonValue:
				fmt.Fprintf(c.out, "%s = append(%s, F5JsonKV{Key: %q, Val: %s})\n", kvs, kvs, f.Name, fv)
			default:
				if encFn := c.em.ensureAppJsonEncoder(ft, f.Span); encFn != "" {
					c.em.useHelper("trap")
					jeV := fmt.Sprintf("_jlit_%d", c.em.allocID())
					jeE := fmt.Sprintf("_jlite_%d", c.em.allocID())
					fmt.Fprintf(c.out, "%s, %s := %s(%s)\n", jeV, jeE, encFn, fv)
					fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", jeE, string(ir.ErrSerializable), jeE)
					fmt.Fprintf(c.out, "%s = append(%s, F5JsonKV{Key: %q, Val: %s})\n", kvs, kvs, f.Name, jeV)
				} else {
					return false
				}
			}
		}
		valExpr = fmt.Sprintf("f5MakeJsonObject(%s)", kvs)
	}
	if rt != nil && rt.Kind == ir.TypeJsonPresence {
		elemRT := c.em.resolveAlias(rt.Elem)
		if elemRT.Kind == ir.TypeJsonValue {
			fmt.Fprintf(c.out, "%s = F5JsonPresence[F5JsonValue]{State: F5JsonPresentValue, Val: %s}\n", target, valExpr)
		} else if scalarVal != "" && c.em.canonicalTypeKey(scalarType) == c.em.canonicalTypeKey(elemRT) {
			fmt.Fprintf(c.out, "%s = F5JsonPresence[%s]{State: F5JsonPresentValue, Val: %s}\n", target, c.em.goType(rt.Elem), scalarVal)
		} else {
			decFn := c.em.ensureAppJsonDecoder(rt.Elem, e.Span)
			if decFn == "" {
				return false
			}
			c.em.useHelper("trap")
			jpV := fmt.Sprintf("_jpv_%d", c.em.allocID())
			jpE := fmt.Sprintf("_jpe_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s, %s := %s(%s)\n", jpV, jpE, decFn, valExpr)
			fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", jpE, string(ir.ErrSerializable), jpE)
			fmt.Fprintf(c.out, "%s = F5JsonPresence[%s]{State: F5JsonPresentValue, Val: %s}\n", target, c.em.goType(rt.Elem), jpV)
		}
		return false
	}
	fmt.Fprintf(c.out, "%s = %s\n", target, valExpr)
	return false
}

func (c *exprCompiler) emitJsonOpTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	c.em.useHelper("json")
	ops, term := c.collectOrderedOperands(scope, e)
	if term {
		return true
	}
	var inExpr *ir.Expr
	switch {
	case e.Target != nil:
		inExpr = e.Target
	case e.Value != nil:
		inExpr = e.Value
	case len(e.Args) > 0:
		inExpr = e.Args[0]
	}
	rtOut := c.em.resolveAlias(targetType)
	switch e.JsonOp {
	case ir.JsonEncode:
		c.em.useHelper("result")
		c.em.useHelper("app_json")
		inT := c.exprType(scope, inExpr)
		encFn := c.em.ensureAppJsonEncoder(inT, e.Span)
		if encFn == "" {
			return false
		}
		okT := c.em.resolveAlias(rtOut.Elem)
		lim := uint64(4096)
		if okT != nil && okT.Max > 0 {
			lim = okT.Max
		}
		if e.Capacity > 0 && e.Capacity < lim {
			lim = e.Capacity
		}
		jv := fmt.Sprintf("_jval_%d", c.em.allocID())
		jb := fmt.Sprintf("_jraw_%d", c.em.allocID())
		je := fmt.Sprintf("_jerr_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := %s(%s)\n", jv, je, encFn, ops[0])
		fmt.Fprintf(c.out, "var %s []byte\n", jb)
		fmt.Fprintf(c.out, "if %s == nil { %s, %s = f5AppJsonMarshalCanonical(%s) }\n", je, jb, je, jv)
		fmt.Fprintf(c.out, "if %s != nil || (%d > 0 && uint64(len(%s)) > uint64(%d)) {\n", je, lim, jb, lim)
		fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "json_encode failed or exceeded capacity"))
		c.out.WriteString("} else {\n")
		if okT.Kind == ir.TypeBytes {
			fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: %s}\n}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), jb)
		} else {
			fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: string(%s)}\n}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), jb)
		}
	case ir.JsonDecode:
		c.em.useHelper("result")
		c.em.useHelper("app_json")
		decFn := c.em.ensureAppJsonDecoder(rtOut.Elem, e.Span)
		if decFn == "" {
			return false
		}
		srcT := c.em.resolveAlias(c.exprType(scope, inExpr))
		decTarget := fmt.Sprintf("_jdec_%d", c.em.allocID())
		errV := fmt.Sprintf("_jde_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s\n", decTarget, c.em.goType(rtOut.Elem))
		fmt.Fprintf(c.out, "var %s error\n", errV)
		if srcT != nil && srcT.Kind == ir.TypeJsonValue {
			fmt.Fprintf(c.out, "%s, %s = %s(%s)\n", decTarget, errV, decFn, ops[0])
		} else {
			astV := fmt.Sprintf("_jast_%d", c.em.allocID())
			if srcT != nil && srcT.Kind == ir.TypeBytes {
				fmt.Fprintf(c.out, "%s, %s := f5AppJsonParseStrict(%s)\n", astV, errV, ops[0])
			} else {
				fmt.Fprintf(c.out, "%s, %s := f5AppJsonParseStrict([]byte(%s))\n", astV, errV, ops[0])
			}
			fmt.Fprintf(c.out, "if %s == nil { %s, %s = %s(%s) }\n", errV, decTarget, errV, decFn, astV)
		}
		fmt.Fprintf(c.out, "if %s != nil {\n", errV)
		fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "json_decode failed"))
		c.out.WriteString("} else {\n")
		fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: %s}\n}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), decTarget)
	case ir.JsonPresenceOf, ir.JsonGetField:
		fieldExpr := fmt.Sprintf("%q", e.Field)
		if e.Field == "" && len(ops) >= 2 {
			fieldExpr = ops[1]
		}
		if rtOut.Kind == ir.TypeJsonPresence {
			if c.em.resolveAlias(rtOut.Elem).Kind == ir.TypeJsonValue {
				fmt.Fprintf(c.out, "%s = f5JsonPresenceField(%s, %s)\n", target, ops[0], fieldExpr)
			} else {
				decFn := c.em.ensureAppJsonDecoder(rtOut.Elem, e.Span)
				if decFn == "" {
					return false
				}
				c.em.useHelper("app_json")
				c.em.useHelper("app_json_presence")
				c.em.useHelper("trap")
				fmt.Fprintf(c.out, "%s = f5AppJsonPresenceTyped(%s, %s, %s)\n", target, ops[0], fieldExpr, decFn)
			}
		} else if rtOut.Kind == ir.TypeOption {
			decFn := c.em.ensureAppJsonDecoder(rtOut.Elem, e.Span)
			if decFn == "" {
				return false
			}
			c.em.useHelper("option")
			c.em.useHelper("app_json")
			c.em.useHelper("app_json_option")
			fmt.Fprintf(c.out, "%s = f5AppJsonOptionField(%s, %s, %s)\n", target, ops[0], fieldExpr, decFn)
		} else {
			fmt.Fprintf(c.out, "%s = f5JsonGetValue(%s, %s)\n", target, ops[0], fieldExpr)
		}
	}
	return false
}

func (c *exprCompiler) emitTimeOpTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	c.em.useHelper("time")
	ops, term := c.collectOrderedOperands(scope, e)
	if term {
		return true
	}
	var firstT *ir.Type
	if e.Target != nil {
		firstT = c.em.resolveAlias(c.exprType(scope, e.Target))
	} else if len(e.Args) > 0 {
		firstT = c.em.resolveAlias(c.exprType(scope, e.Args[0]))
	}
	switch e.TimeOp {
	case ir.TimeUnixMillis:
		fmt.Fprintf(c.out, "%s = f5ToUnixMillis(int64(%s), %q)\n", target, ops[0], string(firstT.Unit))
	case ir.TimeFromUnixMS:
		rt := c.em.resolveAlias(targetType)
		fmt.Fprintf(c.out, "%s = F5Timestamp(f5FromUnixMillis(int64(%s), %q))\n", target, ops[0], string(rt.Unit))
	case ir.TimeAdd:
		c.em.useHelper("trap")
		c.em.useHelper("math_add_i64")
		fmt.Fprintf(c.out, "%s = F5Timestamp(f5AddI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
	case ir.TimeSub:
		c.em.useHelper("trap")
		c.em.useHelper("math_sub_i64")
		var secondT *ir.Type
		if e.Target != nil && len(e.Args) >= 1 {
			secondT = c.em.resolveAlias(c.exprType(scope, e.Args[0]))
		} else if len(e.Args) >= 2 {
			secondT = c.em.resolveAlias(c.exprType(scope, e.Args[1]))
		}
		if secondT != nil && secondT.Kind == ir.TypeDuration {
			fmt.Fprintf(c.out, "%s = F5Timestamp(f5SubI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
		} else {
			fmt.Fprintf(c.out, "%s = F5Duration(f5SubI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
		}
	case ir.TimeDiff:
		c.em.useHelper("trap")
		c.em.useHelper("math_sub_i64")
		fmt.Fprintf(c.out, "%s = F5Duration(f5SubI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
	case ir.TimeCompare:
		fmt.Fprintf(c.out, "if int64(%s) < int64(%s) { %s = int8(-1) } else if int64(%s) > int64(%s) { %s = int8(1) } else { %s = int8(0) }\n",
			ops[0], ops[1], target, ops[0], ops[1], target, target)
	case ir.DurationAdd:
		c.em.useHelper("trap")
		c.em.useHelper("math_add_i64")
		fmt.Fprintf(c.out, "%s = F5Duration(f5AddI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
	case ir.DurationSub:
		c.em.useHelper("trap")
		c.em.useHelper("math_sub_i64")
		fmt.Fprintf(c.out, "%s = F5Duration(f5SubI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
	case ir.DurationMul:
		c.em.useHelper("trap")
		c.em.useHelper("math_mul_i64")
		fmt.Fprintf(c.out, "%s = F5Duration(f5MulI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
	case ir.DurationDiv:
		c.em.useHelper("trap")
		c.em.useHelper("math_div_i64")
		var secondT *ir.Type
		if e.Target != nil && len(e.Args) >= 1 {
			secondT = c.em.resolveAlias(c.exprType(scope, e.Args[0]))
		} else if len(e.Args) >= 2 {
			secondT = c.em.resolveAlias(c.exprType(scope, e.Args[1]))
		}
		if secondT != nil && secondT.Kind == ir.TypeDuration {
			fmt.Fprintf(c.out, "%s = f5DivI64(int64(%s), int64(%s))\n", target, ops[0], ops[1])
		} else {
			fmt.Fprintf(c.out, "%s = F5Duration(f5DivI64(int64(%s), int64(%s)))\n", target, ops[0], ops[1])
		}
	case ir.DurationToUnit:
		rtOut := c.em.resolveAlias(targetType)
		dstUnit := e.TimeUnit
		if rtOut != nil && rtOut.Kind == ir.TypeDuration {
			if rtOut.Unit.Valid() {
				dstUnit = rtOut.Unit
			}
			if dstUnit == "" {
				dstUnit = firstT.Unit
			}
			fmt.Fprintf(c.out, "%s = F5Duration(f5MustScaleTimeUnit(int64(%s), %q, %q))\n", target, ops[0], string(firstT.Unit), string(dstUnit))
		} else {
			if dstUnit == "" {
				dstUnit = firstT.Unit
			}
			fmt.Fprintf(c.out, "%s = f5MustScaleTimeUnit(int64(%s), %q, %q)\n", target, ops[0], string(firstT.Unit), string(dstUnit))
		}
	case ir.DurationFromUnit:
		fmt.Fprintf(c.out, "%s = F5Duration(int64(%s))\n", target, ops[0])
	}
	return false
}

func (c *exprCompiler) emitMakeClosureTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	rt := c.em.resolveAlias(targetType)
	if rt == nil || rt.Kind != ir.TypeClosure {
		rt = c.exprType(scope, e)
	}
	clGo := c.em.goType(rt)
	sigKey := c.em.closureSigKey(rt.Params, rt.Return, rt.Effects, e.Once)

	capVals := make([]string, len(e.Captures))
	capTypes := make([]*ir.Type, len(e.Captures))
	for i, capB := range e.Captures {
		v, term := c.emitExpr(scope, capB.Value)
		if term {
			return true
		}
		capVals[i] = v
		if capB.Type != nil {
			capTypes[i] = capB.Type
		} else {
			capTypes[i] = c.exprType(scope, capB.Value)
		}
	}

	// Emit standalone defunctionalized closure variant struct + invoke function once.
	id := c.em.allocID()
	invokeName := c.em.allocTopName(fmt.Sprintf("f5ClFn_%s_%d", toSafeFrag(e.ClosureTag), id), false)
	envType := ""
	capGoNames := make(map[string]string, len(e.Captures))
	if len(e.Captures) > 0 {
		envType = c.em.allocTopName(fmt.Sprintf("f5ClEnv_%s_%d", toSafeFrag(e.ClosureTag), id), false)
		fmt.Fprintf(&c.em.closuresBuf, "type %s struct {\n", envType)
		usedF := map[string]bool{}
		for i, capB := range e.Captures {
			fn := toExportedIdent(capB.Name)
			for k := 2; usedF[fn]; k++ {
				fn = fmt.Sprintf("%s_%d", fn, k)
			}
			usedF[fn] = true
			capGoNames[capB.Name] = fn
			fmt.Fprintf(&c.em.closuresBuf, "\t%s %s `json:%q`\n", fn, c.em.goType(capTypes[i]), capB.Name)
		}
		c.em.closuresBuf.WriteString("}\n\n")
	}

	var clBody strings.Builder
	var fParams []string
	clScope := newLexScope(nil)
	if envType != "" {
		fParams = append(fParams, fmt.Sprintf("_env %s", envType))
		for i, capB := range e.Captures {
			b := clScope.declare(c.em, capB.Name, capTypes[i], false)
			b.goVar = "_env." + capGoNames[capB.Name]
		}
	}
	if !rt.Effects.IsPure() {
		fParams = append(fParams, "f5rt *f5Runtime")
		c.em.needsP2P3Runtime = true
	}
	fParams = append(fParams, "f5Depth int")
	for _, p := range e.Params {
		b := clScope.declare(c.em, p.Name, p.Type, false)
		fParams = append(fParams, fmt.Sprintf("%s %s", b.goVar, c.em.goType(p.Type)))
	}
	retT := rt.Return
	if retT == nil {
		retT = ir.TUnit()
	}
	fmt.Fprintf(&clBody, "func %s(%s) %s {\n", invokeName, strings.Join(fParams, ", "), c.em.goType(retT))
	if !rt.Effects.IsPure() {
		clBody.WriteString("\t_ = f5rt\n")
	}
	c.em.useHelper("depth")
	c.em.useHelper("trap")
	clBody.WriteString("\tf5Depth = f5AssertDepth(f5Depth)\n\t_ = f5Depth\n")
	varNames := make([]string, 0, len(clScope.vars))
	for name := range clScope.vars {
		varNames = append(varNames, name)
	}
	sort.Strings(varNames)
	for _, name := range varNames {
		fmt.Fprintf(&clBody, "\t_ = %s\n", clScope.vars[name].goVar)
	}
	clEC := &exprCompiler{
		em:      c.em,
		fn:      &ir.FuncDecl{Name: "closure:" + e.ClosureTag, Effects: rt.Effects, Return: retT},
		retType: retT,
		hasRT:   !rt.Effects.IsPure(),
		out:     &clBody,
	}
	retVar := fmt.Sprintf("_clRet_%d", c.em.allocID())
	fmt.Fprintf(&clBody, "\tvar %s %s\n", retVar, c.em.goType(retT))
	termBody := clEC.emitExprTo(clScope, retVar, e.Body, retT)
	if !termBody {
		fmt.Fprintf(&clBody, "\treturn %s\n", retVar)
	}
	clBody.WriteString("}\n\n")
	c.em.closuresBuf.WriteString(clBody.String())

	// Register variant for tag-based dispatch after restore/JSON deserialization.
	c.em.closureVariants = append(c.em.closureVariants, closureVariantEmit{
		Tag:        e.ClosureTag,
		InvokeName: invokeName,
		EnvType:    envType,
		SigKey:     sigKey,
		ParamTypes: rt.Params,
		ReturnType: retT,
		Effects:    rt.Effects,
		Once:       e.Once,
		HasEnv:     envType != "",
	})

	f5json := c.em.useImport("f5json", "encoding/json")
	var argNames []string
	var pDecls []string
	if !rt.Effects.IsPure() {
		pDecls = append(pDecls, "rt *f5Runtime")
		argNames = append(argNames, "rt")
	}
	pDecls = append(pDecls, "f5Depth int")
	argNames = append(argNames, "f5Depth")
	for i, pt := range rt.Params {
		pn := fmt.Sprintf("a%d", i)
		pDecls = append(pDecls, fmt.Sprintf("%s %s", pn, c.em.goType(pt)))
		argNames = append(argNames, pn)
	}
	usedInit := "nil"
	if e.Once {
		usedInit = "new(bool)"
	}
	if envType != "" {
		inits := make([]string, len(e.Captures))
		for i, capB := range e.Captures {
			inits[i] = fmt.Sprintf("%s: %s", capGoNames[capB.Name], capVals[i])
		}
		evVar := fmt.Sprintf("_clEnv_%d", c.em.allocID())
		rawVar := fmt.Sprintf("_clRaw_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s{%s}\n", evVar, envType, strings.Join(inits, ", "))
		fmt.Fprintf(c.out, "%s, _ := %s.Marshal(%s)\n", rawVar, f5json, evVar)
		callArgs := append([]string{evVar}, argNames...)
		fmt.Fprintf(c.out, "%s = %s{Tag: %q, Env: %s, Once: %v, used: %s, fn: func(%s) %s { return %s(%s) }}\n",
			target, clGo, e.ClosureTag, rawVar, e.Once, usedInit,
			strings.Join(pDecls, ", "), c.em.goType(retT), invokeName, strings.Join(callArgs, ", "))
	} else {
		fmt.Fprintf(c.out, "%s = %s{Tag: %q, Once: %v, used: %s, fn: func(%s) %s { return %s(%s) }}\n",
			target, clGo, e.ClosureTag, e.Once, usedInit,
			strings.Join(pDecls, ", "), c.em.goType(retT), invokeName, strings.Join(argNames, ", "))
	}
	return false
}

func (c *exprCompiler) emitCallClosureTo(scope *lexScope, target string, e *ir.Expr) bool {
	clT := c.em.resolveAlias(c.exprType(scope, e.Target))
	clV, term := c.emitExpr(scope, e.Target)
	if term {
		return true
	}
	var args []string
	if clT != nil && !clT.Effects.IsPure() {
		if c.hasRT {
			args = append(args, "f5rt")
		} else {
			c.em.needsP2P3Runtime = true
			args = append(args, "newF5Runtime(nil)")
		}
	}
	args = append(args, "f5Depth")
	for _, a := range e.Args {
		av, aTerm := c.emitExpr(scope, a)
		if aTerm {
			return true
		}
		args = append(args, av)
	}

	dispatchName := c.em.closureDispatchName(clT)
	if target != "" {
		fmt.Fprintf(c.out, "%s = %s(%s", target, dispatchName, clV)
		if len(args) > 0 {
			fmt.Fprintf(c.out, ", %s", strings.Join(args, ", "))
		}
		c.out.WriteString(")\n")
	} else {
		fmt.Fprintf(c.out, "_ = %s(%s", dispatchName, clV)
		if len(args) > 0 {
			fmt.Fprintf(c.out, ", %s", strings.Join(args, ", "))
		}
		c.out.WriteString(")\n")
	}
	return false
}

func (e *emitter) closureDispatchName(t *ir.Type) string {
	sigKey := e.closureSigKey(t.Params, t.Return, t.Effects, t.Once)
	return "f5Dispatch_" + e.ensureClosureType(t) + "_" + toSafeFrag(sigKey[:min(12, len(sigKey))])
}

func (e *emitter) emitClosureDispatchers() {
	// Group closureVariants by SigKey and emit one dispatcher per closure signature type.
	bySig := make(map[string][]closureVariantEmit)
	for _, cv := range e.closureVariants {
		bySig[cv.SigKey] = append(bySig[cv.SigKey], cv)
	}
	sigKeys := make([]string, 0, len(e.closureSigs))
	for sigKey := range e.closureSigs {
		sigKeys = append(sigKeys, sigKey)
	}
	sort.Strings(sigKeys)
	for _, sigKey := range sigKeys {
		goT := e.closureSigs[sigKey]
		dName := "f5Dispatch_" + goT + "_" + toSafeFrag(sigKey[:min(12, len(sigKey))])
		variants := bySig[sigKey]
		var paramDecls, callArgs []string
		var paramTypes []*ir.Type
		var retT *ir.Type = ir.TUnit()
		var effs ir.EffectRow
		if len(variants) > 0 {
			paramTypes = variants[0].ParamTypes
			retT = variants[0].ReturnType
			effs = variants[0].Effects
		} else if ct := e.closureSigTypes[sigKey]; ct != nil {
			paramTypes = ct.Params
			if ct.Return != nil {
				retT = ct.Return
			}
			effs = ct.Effects
		}
		if !effs.IsPure() {
			paramDecls = append(paramDecls, "f5rt *f5Runtime")
			callArgs = append(callArgs, "f5rt")
			e.needsP2P3Runtime = true
		}
		paramDecls = append(paramDecls, "f5Depth int")
		callArgs = append(callArgs, "f5Depth")
		for i, pt := range paramTypes {
			pn := fmt.Sprintf("a%d", i)
			paramDecls = append(paramDecls, fmt.Sprintf("%s %s", pn, e.goType(pt)))
			callArgs = append(callArgs, pn)
		}
		retGo := e.goType(retT)

		var b strings.Builder
		if len(paramDecls) > 0 {
			fmt.Fprintf(&b, "func %s(cl %s, %s) %s {\n", dName, goT, strings.Join(paramDecls, ", "), retGo)
		} else {
			fmt.Fprintf(&b, "func %s(cl %s) %s {\n", dName, goT, retGo)
		}
		e.useHelper("trap")
		b.WriteString("\tif cl.Once {\n")
		b.WriteString("\t\tif cl.used != nil {\n")
		fmt.Fprintf(&b, "\t\t\tif *cl.used { panic(F5TrapError{Code: %q, Message: \"once closure invoked multiple times\"}) }\n", string(ir.ErrUse))
		b.WriteString("\t\t\t*cl.used = true\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t}\n")
		fmt.Fprintf(&b, "\tif cl.fn != nil { return cl.fn(%s) }\n", strings.Join(callArgs, ", "))
		if len(variants) > 0 {
			f5json := e.useImport("f5json", "encoding/json")
			b.WriteString("\tswitch cl.Tag {\n")
			seenTag := map[string]bool{}
			for _, cv := range variants {
				if seenTag[cv.Tag] {
					continue
				}
				seenTag[cv.Tag] = true
				fmt.Fprintf(&b, "\tcase %q:\n", cv.Tag)
				if cv.HasEnv {
					fmt.Fprintf(&b, "\t\tvar env %s\n", cv.EnvType)
					fmt.Fprintf(&b, "\t\tif len(cl.Env) > 0 { if err := %s.Unmarshal(cl.Env, &env); err != nil { panic(F5TrapError{Code: %q, Message: err.Error()}) } }\n", f5json, string(ir.ErrSerializable))
					invArgs := append([]string{"env"}, callArgs...)
					fmt.Fprintf(&b, "\t\treturn %s(%s)\n", cv.InvokeName, strings.Join(invArgs, ", "))
				} else {
					fmt.Fprintf(&b, "\t\treturn %s(%s)\n", cv.InvokeName, strings.Join(callArgs, ", "))
				}
			}
			b.WriteString("\t}\n")
		}
		fmt.Fprintf(&b, "\tpanic(F5TrapError{Code: %q, Message: \"unknown closure tag \" + cl.Tag})\n", string(ir.ErrEscape))
		b.WriteString("}\n\n")
		e.closuresBuf.WriteString(b.String())
	}
}

// indexCode returns index as something Go lets a program index with. It refuses
// a constant that does not fit int, even behind a check that is never true.
func (c *exprCompiler) indexCode(index *ir.Expr, code string) string {
	for index != nil && index.Kind == ir.ExprCast {
		index = index.Value
	}
	if index == nil || index.Kind != ir.ExprConst || index.UintVal <= math.MaxInt64 {
		return code
	}
	idx := fmt.Sprintf("_idx_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := uint64(%s)\n", idx, code)
	return idx
}

func lastOperand(e *ir.Expr) *ir.Expr {
	if len(e.Args) > 0 {
		return e.Args[len(e.Args)-1]
	}
	return e.Value
}

// emitByteAt reads one byte of a string or byte slice.
func (c *exprCompiler) emitByteAt(target string, index *ir.Expr, from, code string) {
	idx := c.indexCode(index, code)
	fmt.Fprintf(c.out, "if uint64(%s) < uint64(len(%s)) { %s = F5Option[uint8]{Some: true, Val: %s[%s]} } else { %s = F5Option[uint8]{Some: false} }\n",
		idx, from, target, from, idx, target)
}

// isPQueuePair reports whether t is an item of queue together with its
// priority, not an item that happens to be a pair.
func (c *exprCompiler) isPQueuePair(t, queue *ir.Type) bool {
	r := c.em.resolveAlias(t)
	return r != nil && r.Kind == ir.TypeTuple && len(r.Elems) == 2 && queue.Priority != nil &&
		c.em.canonicalTypeKey(r.Elems[0]) == c.em.canonicalTypeKey(queue.Elem) &&
		c.em.canonicalTypeKey(r.Elems[1]) == c.em.canonicalTypeKey(queue.Priority)
}
