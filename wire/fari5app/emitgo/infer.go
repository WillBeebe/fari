package emitgo

import (
	"math"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (c *exprCompiler) pqueuePrioType(rt *ir.Type) *ir.Type {
	if rt.Priority != nil {
		return rt.Priority
	}
	return rt.Elem
}

func (c *exprCompiler) exprType(scope *lexScope, e *ir.Expr) *ir.Type {
	if e == nil {
		return ir.TUnit()
	}
	if e.Type != nil {
		return e.Type
	}
	switch e.Kind {
	case ir.ExprConst:
		switch e.ConstKind {
		case ir.ConstUnit:
			return ir.TUnit()
		case ir.ConstBool:
			return ir.TBool()
		case ir.ConstInt:
			return ir.TInt64()
		case ir.ConstUInt:
			return ir.TUInt64()
		case ir.ConstFixed:
			return ir.TFixed(e.Scale, 0, ir.RoundHalfEven)
		case ir.ConstFloat64:
			return ir.TFloat64(c.em.prog.Profile.Float64)
		case ir.ConstTimestamp:
			return ir.TTimestamp(e.TimeUnit)
		case ir.ConstDuration:
			return ir.TDuration(e.TimeUnit)
		case ir.ConstString:
			return ir.TUtf8(0, uint64(max(1, len(e.StrVal))))
		case ir.ConstBytes:
			return ir.TBytes(0, uint64(max(1, len(e.BytesVal))))
		case ir.ConstMillion8:
			return ir.TMillion8("Raw")
		}
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if b := scope.lookup(e.Name); b != nil && b.typ != nil {
			return b.typ
		}
	case ir.ExprDrop, ir.ExprSend, ir.ExprCancel:
		return ir.TUnit()
	case ir.ExprReturn, ir.ExprBreak, ir.ExprContinue:
		return ir.TNever()
	case ir.ExprLet:
		if e.Body != nil {
			sub := newLexScope(scope)
			vt := c.exprType(scope, e.Value)
			if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
				vt = e.TypeArgs[0]
			}
			sub.vars[e.Name] = &lexBinding{irName: e.Name, typ: vt}
			return c.exprType(sub, e.Body)
		}
		return ir.TUnit()
	case ir.ExprBlock:
		sub := newLexScope(scope)
		var last *ir.Type = ir.TUnit()
		for _, st := range e.Stmts {
			if st == nil {
				continue
			}
			switch st.Kind {
			case ir.StmtLet:
				lt := st.Type
				if lt == nil {
					lt = c.exprType(sub, st.Value)
				}
				sub.vars[st.Name] = &lexBinding{irName: st.Name, typ: lt, mutable: st.Mutable}
				last = ir.TUnit()
			case ir.StmtExpr:
				last = c.exprType(sub, st.Expr)
			default:
				last = ir.TUnit()
			}
		}
		if e.Body != nil {
			return c.exprType(sub, e.Body)
		}
		if e.Value != nil {
			return c.exprType(sub, e.Value)
		}
		return last
	case ir.ExprIf:
		if e.Else == nil {
			return ir.TUnit()
		}
		tt := c.exprType(scope, e.Then)
		if c.em.resolveAlias(tt).Kind == ir.TypeNever {
			return c.exprType(scope, e.Else)
		}
		return tt
	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		scrutT := c.exprType(scope, scrut)
		for _, arm := range e.Arms {
			armScope := newLexScope(scope)
			c.bindPatternTypes(armScope, arm.Pattern, scrutT)
			bt := c.exprType(armScope, arm.Body)
			if c.em.resolveAlias(bt).Kind != ir.TypeNever {
				return bt
			}
		}
		return ir.TUnit()
	case ir.ExprTuple:
		els := make([]*ir.Type, len(e.Args))
		for i, a := range e.Args {
			els[i] = c.exprType(scope, a)
		}
		return ir.TTuple(els...)
	case ir.ExprTupleIndex:
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		if rt != nil && rt.Kind == ir.TypeTuple && e.Index >= 0 && e.Index < len(rt.Elems) {
			return rt.Elems[e.Index]
		}
	case ir.ExprRecord:
		if e.TypeName != "" {
			return ir.TNamed(e.TypeName)
		}
	case ir.ExprRecordUpdate:
		return c.exprType(scope, e.Target)
	case ir.ExprField:
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				if f.Name == e.Field {
					return f.Type
				}
			}
		}
	case ir.ExprChoice:
		if e.TypeName != "" {
			return ir.TNamed(e.TypeName)
		}
	case ir.ExprOptionSome:
		return ir.TOption(c.exprType(scope, e.Value))
	case ir.ExprOptionIsSome:
		return ir.TBool()
	case ir.ExprOptionUnwrapOr:
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		if rt != nil && rt.Kind == ir.TypeOption {
			return rt.Elem
		}
		return c.exprType(scope, e.Value)
	case ir.ExprResultOk:
		return ir.TResult(c.exprType(scope, e.Value), ir.TUnit())
	case ir.ExprResultErr:
		return ir.TResult(ir.TUnit(), c.exprType(scope, e.Value))
	case ir.ExprPropagate:
		rt := c.em.resolveAlias(c.exprType(scope, e.Value))
		if rt != nil && rt.Kind == ir.TypeResult {
			return rt.Elem
		}
	case ir.ExprJsonLit:
		if e.JsonKind == ir.JsonMissing {
			return ir.TJsonPresence(ir.TJsonValue(32, 1024))
		}
		return ir.TJsonValue(32, 1024)
	case ir.ExprJsonOp:
		switch e.JsonOp {
		case ir.JsonEncode:
			return ir.TResult(ir.TUtf8(0, 4096), ir.TUnit())
		case ir.JsonPresenceOf, ir.JsonGetField:
			return ir.TJsonPresence(ir.TJsonValue(32, 1024))
		}
	case ir.ExprUnary:
		if e.UnaryOp == ir.OpNot || e.UnaryOp == ir.OpFloatIsNaN || e.UnaryOp == ir.OpFloatIsInf {
			return ir.TBool()
		}
		if e.Value != nil {
			return c.exprType(scope, e.Value)
		}
		if len(e.Args) > 0 {
			return c.exprType(scope, e.Args[0])
		}
	case ir.ExprBinary:
		switch e.BinOp {
		case ir.OpEq, ir.OpNe, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe, ir.OpAnd, ir.OpOr:
			return ir.TBool()
		default:
			return c.exprType(scope, e.Left)
		}
	case ir.ExprFold:
		return c.exprType(scope, e.Init)
	case ir.ExprFoldContinue, ir.ExprFoldBreak:
		return c.exprType(scope, e.Value)
	case ir.ExprRepeat:
		sub := newLexScope(scope)
		for _, in := range e.Inits {
			it := in.Type
			if it == nil {
				it = c.exprType(sub, in.Value)
			}
			sub.vars[in.Name] = &lexBinding{irName: in.Name, typ: it, mutable: in.Mutable}
		}
		var brT *ir.Type
		ir.WalkExpr(e.Body, func(subE *ir.Expr) bool {
			if subE.Kind == ir.ExprRepeat && subE != e {
				return false
			}
			if subE.Kind == ir.ExprBreak && (subE.Label == "" || subE.Label == e.Label) {
				if subE.Value != nil {
					brT = c.exprType(sub, subE.Value)
				} else {
					brT = ir.TUnit()
				}
			}
			return true
		})
		if brT != nil {
			return brT
		}
		return c.exprType(sub, e.Body)
	case ir.ExprSeqLit:
		if len(e.Args) > 0 {
			return ir.TSeq(c.exprType(scope, e.Args[0]), 0, max(1, e.Capacity))
		}
	case ir.ExprCollectionOp:
		return c.inferCollOpType(scope, e)
	case ir.ExprStringOp:
		return c.inferStringOpType(scope, e)
	case ir.ExprBytesOp:
		return c.inferBytesOpType(scope, e)
	case ir.ExprRegexOp:
		return c.inferRegexOpType(scope, e)
	case ir.ExprTimeOp:
		return c.inferTimeOpType(scope, e)
	case ir.ExprMillion8Op:
		return c.inferMillion8OpType(scope, e)
	case ir.ExprCall:
		if callee := c.em.prog.LookupFunc(e.Name); callee != nil && callee.Return != nil {
			return callee.Return
		}
	case ir.ExprMakeClosure:
		ps := make([]*ir.Type, len(e.Params))
		for i, p := range e.Params {
			ps[i] = p.Type
		}
		sub := newLexScope(nil)
		for _, cp := range e.Captures {
			ct := cp.Type
			if ct == nil {
				ct = c.exprType(scope, cp.Value)
			}
			sub.vars[cp.Name] = &lexBinding{irName: cp.Name, typ: ct}
		}
		for _, p := range e.Params {
			sub.vars[p.Name] = &lexBinding{irName: p.Name, typ: p.Type}
		}
		return ir.TClosure(e.ClosureTag, ps, c.exprType(sub, e.Body), nil, 0, e.Once)
	case ir.ExprCallClosure:
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		if rt != nil && rt.Kind == ir.TypeClosure && rt.Return != nil {
			return rt.Return
		}
	case ir.ExprPerform:
		if ef := c.em.prog.LookupEffect(e.Effect); ef != nil && ef.ResultType != nil {
			return ef.ResultType
		}
	case ir.ExprCheckpoint:
		return ir.TUnit()
	case ir.ExprReconcile:
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		if rt != nil && rt.Kind == ir.TypeTicket {
			return ir.TResult(rt.Elem, ir.TUnit())
		}
	case ir.ExprSpawn:
		if act := c.em.prog.LookupActor(e.Actor); act != nil {
			return ir.TActorRef(act.Name, act.MessageType, act.ReplyType)
		}
	case ir.ExprAsk:
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		if rt != nil && rt.Kind == ir.TypeActorRef {
			return rt.Reply
		}
	case ir.ExprSelect:
		for _, arm := range e.SelectArms {
			sub := newLexScope(scope)
			st := c.em.resolveAlias(c.exprType(scope, arm.Source))
			var pt *ir.Type
			if st != nil {
				switch st.Kind {
				case ir.TypeTicket, ir.TypeChannel:
					pt = st.Elem
				case ir.TypeActorRef:
					pt = st.Reply
				}
			}
			if arm.BindVar != "" {
				sub.vars[arm.BindVar] = &lexBinding{irName: arm.BindVar, typ: pt}
			}
			bt := c.exprType(sub, arm.Body)
			if c.em.resolveAlias(bt).Kind != ir.TypeNever {
				return bt
			}
		}
		if e.Else != nil {
			return c.exprType(scope, e.Else)
		}
	case ir.ExprRace:
		for _, br := range e.Branches {
			bt := c.exprType(scope, br.Expr)
			if c.em.resolveAlias(bt).Kind != ir.TypeNever {
				return bt
			}
		}
	case ir.ExprJoin:
		ts := make([]*ir.Type, len(e.Branches))
		for i, br := range e.Branches {
			ts[i] = c.exprType(scope, br.Expr)
		}
		return ir.TTuple(ts...)
	case ir.ExprQuorum:
		if len(e.Branches) > 0 {
			return ir.TSeq(c.exprType(scope, e.Branches[0].Expr), e.Quorum, uint64(len(e.Branches)))
		}
	case ir.ExprDeadline, ir.ExprRetry:
		return c.exprType(scope, e.Body)
	case ir.ExprCompensate:
		return c.exprType(scope, e.Value)
	}
	return ir.TUnit()
}

func (c *exprCompiler) bindPatternTypes(scope *lexScope, p *ir.Pattern, scrutT *ir.Type) {
	if p == nil {
		return
	}
	rt := c.em.resolveAlias(scrutT)
	switch p.Kind {
	case ir.PatVar:
		scope.vars[p.Name] = &lexBinding{irName: p.Name, typ: scrutT}
	case ir.PatTuple:
		if rt != nil && rt.Kind == ir.TypeTuple {
			for i, s := range p.Sub {
				if i < len(rt.Elems) {
					c.bindPatternTypes(scope, s, rt.Elems[i])
				}
			}
		}
	case ir.PatRecord:
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, fp := range p.Fields {
				for _, df := range rt.Fields {
					if df.Name == fp.Name {
						c.bindPatternTypes(scope, fp.Pattern, df.Type)
						break
					}
				}
			}
		}
	case ir.PatSome:
		if rt != nil && rt.Kind == ir.TypeOption && len(p.Sub) == 1 {
			c.bindPatternTypes(scope, p.Sub[0], rt.Elem)
		}
	case ir.PatOk:
		if rt != nil && rt.Kind == ir.TypeResult && len(p.Sub) == 1 {
			c.bindPatternTypes(scope, p.Sub[0], rt.Elem)
		}
	case ir.PatErr:
		if rt != nil && rt.Kind == ir.TypeResult && len(p.Sub) == 1 {
			c.bindPatternTypes(scope, p.Sub[0], rt.Err)
		}
	case ir.PatJsonPresence:
		if rt != nil && rt.Kind == ir.TypeJsonPresence && len(p.Sub) == 1 {
			c.bindPatternTypes(scope, p.Sub[0], rt.Elem)
		}
	case ir.PatChoice:
		if rt != nil && rt.Kind == ir.TypeChoice {
			for _, v := range rt.Variants {
				if v.Name != p.Name {
					continue
				}
				for i, s := range p.Sub {
					if i < len(v.Fields) {
						c.bindPatternTypes(scope, s, v.Fields[i].Type)
					}
				}
				for _, fp := range p.Fields {
					for _, vf := range v.Fields {
						if vf.Name == fp.Name {
							c.bindPatternTypes(scope, fp.Pattern, vf.Type)
							break
						}
					}
				}
				break
			}
		}
	}
}

func (c *exprCompiler) inferCollOpType(scope *lexScope, e *ir.Expr) *ir.Type {
	if e.Target == nil {
		return ir.TUnit()
	}
	rt := c.em.resolveAlias(c.exprType(scope, e.Target))
	if rt == nil {
		return ir.TUnit()
	}
	dbl := uint64(1)
	if rt.Max > math.MaxInt64 {
		dbl = math.MaxUint64
	} else if rt.Max > 0 {
		dbl = rt.Max * 2
	}
	inc := uint64(math.MaxUint64)
	if rt.Max < math.MaxUint64 {
		inc = rt.Max + 1
	}
	switch e.CollOp {
	case ir.CollSeqLen, ir.CollMapLen, ir.CollSetLen, ir.CollQueueLen, ir.CollPQueueLen, ir.CollArenaLen:
		return ir.TUInt64()
	case ir.CollSeqGet, ir.CollMapGet, ir.CollQueuePeek, ir.CollPQueuePeek, ir.CollArenaGet:
		return ir.TOption(rt.Elem)
	case ir.CollMapHas, ir.CollSetHas:
		return ir.TBool()
	case ir.CollSeqSlice, ir.CollSeqAppend, ir.CollSeqConcat, ir.CollSeqReverse, ir.CollSeqSort, ir.CollSeqDistinct, ir.CollSeqFilter:
		return ir.TSeq(rt.Elem, 0, dbl)
	case ir.CollSeqPartition:
		st := ir.TSeq(rt.Elem, 0, rt.Max)
		return ir.TTuple(st, st)
	case ir.CollSeqZip:
		if len(e.Args) > 0 {
			if ra := c.em.resolveAlias(c.exprType(scope, e.Args[0])); ra != nil {
				zipMax := min(rt.Max, ra.Max)
				return ir.TSeq(ir.TTuple(rt.Elem, ra.Elem), 0, zipMax)
			}
		}
		return ir.TUnit()
	case ir.CollSeqMap:
		if outE := c.callableReturnType(scope, e.Closure, e.Name); outE != nil {
			return ir.TSeq(outE, rt.Min, rt.Max)
		}
		return ir.TUnit()
	case ir.CollMapPut, ir.CollMapDelete:
		return ir.TMap(rt.Key, rt.Elem, inc)
	case ir.CollMapKeys:
		return ir.TSeq(rt.Key, 0, rt.Max)
	case ir.CollMapEntries:
		return ir.TSeq(ir.TTuple(rt.Key, rt.Elem), 0, rt.Max)
	case ir.CollSetAdd, ir.CollSetRemove, ir.CollSetUnion, ir.CollSetIntersect, ir.CollSetDiff:
		return ir.TSet(rt.Elem, dbl)
	case ir.CollSetItems:
		return ir.TSeq(rt.Elem, 0, rt.Max)
	case ir.CollQueuePush:
		return ir.TQueue(rt.Elem, inc)
	case ir.CollQueuePop:
		return ir.TTuple(ir.TOption(rt.Elem), ir.TQueue(rt.Elem, rt.Max))
	case ir.CollPQueuePush:
		return ir.TPQueue(rt.Elem, rt.Priority, rt.Order, inc)
	case ir.CollPQueuePop:
		return ir.TTuple(ir.TOption(rt.Elem), ir.TPQueue(rt.Elem, rt.Priority, rt.Order, rt.Max))
	case ir.CollArenaAlloc:
		return ir.TResult(ir.TRef(rt.Name, rt.Elem), ir.TUnit())
	case ir.CollArenaSet:
		return ir.TResult(rt, ir.TUnit())
	default:
		return ir.TUnit()
	}
}

func (c *exprCompiler) callableReturnType(scope *lexScope, clExpr *ir.Expr, fnName string) *ir.Type {
	if clExpr != nil {
		rct := c.em.resolveAlias(c.exprType(scope, clExpr))
		if rct != nil && rct.Kind == ir.TypeClosure {
			return rct.Return
		}
	}
	if fnName != "" {
		if fn := c.em.prog.LookupFunc(fnName); fn != nil {
			return fn.Return
		}
	}
	return nil
}

func (c *exprCompiler) inferStringOpType(_ *lexScope, e *ir.Expr) *ir.Type {
	switch e.StringOp {
	case ir.StrByteLen, ir.StrScalarLen:
		return ir.TUInt64()
	case ir.StrByteAt:
		return ir.TOption(ir.TUInt8())
	case ir.StrScalarAt:
		return ir.TOption(ir.TUInt32())
	case ir.StrContains, ir.StrStartsWith, ir.StrEndsWith, ir.StrEq:
		return ir.TBool()
	case ir.StrToBytes:
		return ir.TBytes(0, 65536)
	case ir.StrFromBytes:
		return ir.TResult(ir.TUtf8(0, 65536), ir.TUnit())
	case ir.StrSplit:
		return ir.TSeq(ir.TUtf8(0, 65536), 0, 65536)
	default:
		return ir.TUtf8(0, 65536)
	}
}

func (c *exprCompiler) inferBytesOpType(_ *lexScope, e *ir.Expr) *ir.Type {
	switch e.BytesOp {
	case ir.BytesLen:
		return ir.TUInt64()
	case ir.BytesAt:
		return ir.TOption(ir.TUInt8())
	case ir.BytesEq:
		return ir.TBool()
	case ir.BytesHexEncode:
		return ir.TUtf8(0, 65536)
	case ir.BytesHexDecode:
		return ir.TResult(ir.TBytes(0, 65536), ir.TUnit())
	default:
		return ir.TBytes(0, 65536)
	}
}

func (c *exprCompiler) inferRegexOpType(_ *lexScope, e *ir.Expr) *ir.Type {
	mx := e.MaxInputBytes
	if mx < 1 {
		mx = 1
	}
	switch e.RegexOp {
	case ir.RegexMatch:
		return ir.TBool()
	case ir.RegexFind:
		return ir.TOption(ir.TUtf8(0, mx))
	case ir.RegexCapture:
		return ir.TOption(ir.TSeq(ir.TUtf8(0, mx), 0, 64))
	default:
		return ir.TUtf8(0, 65536)
	}
}

func isValidTimeUnitStr(u string) bool {
	return u == "ns" || u == "us" || u == "ms" || u == "s"
}

func (c *exprCompiler) inferTimeOpType(scope *lexScope, e *ir.Expr) *ir.Type {
	var firstT, secondT *ir.Type
	if e.Target != nil {
		firstT = c.em.resolveAlias(c.exprType(scope, e.Target))
	} else if len(e.Args) > 0 {
		firstT = c.em.resolveAlias(c.exprType(scope, e.Args[0]))
	}
	if len(e.Args) >= 2 {
		secondT = c.em.resolveAlias(c.exprType(scope, e.Args[1]))
	} else if len(e.Args) == 1 && e.Target != nil {
		secondT = c.em.resolveAlias(c.exprType(scope, e.Args[0]))
	}
	fu := ""
	if firstT != nil {
		fu = string(firstT.Unit)
	}
	u := "ms"
	if isValidTimeUnitStr(fu) {
		u = fu
	}
	eu := string(e.TimeUnit)
	secondDur := secondT != nil && secondT.Kind == ir.TypeDuration
	switch e.TimeOp {
	case ir.TimeFromUnixMS:
		tu := u
		if isValidTimeUnitStr(eu) {
			tu = eu
		}
		return ir.TTimestamp(ir.TimeUnit(tu))
	case ir.TimeAdd:
		return ir.TTimestamp(ir.TimeUnit(u))
	case ir.TimeSub:
		if secondDur {
			return ir.TTimestamp(ir.TimeUnit(u))
		}
		return ir.TDuration(ir.TimeUnit(u))
	case ir.TimeDiff, ir.DurationAdd, ir.DurationSub, ir.DurationMul:
		return ir.TDuration(ir.TimeUnit(u))
	case ir.TimeCompare:
		return ir.TInt8()
	case ir.DurationDiv:
		if secondDur {
			return ir.TInt64()
		}
		return ir.TDuration(ir.TimeUnit(u))
	case ir.DurationFromUnit:
		return ir.TDuration(ir.TimeUnit(eu))
	default:
		return ir.TInt64()
	}
}
