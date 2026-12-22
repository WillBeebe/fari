package frontend

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type localBinding struct {
	name    string
	typ     *ir.Type
	mutable bool
	span    ir.Span
}

type lowerScope struct {
	parent           *lowerScope
	scopeName        string
	fnReturn         *ir.Type
	fnEffects        ir.EffectRow
	vars             map[string]*localBinding
	inFold           bool
	foldAccType      *ir.Type
	inRepeat         bool
	repeatType       *ir.Type
	repeatInitTypes  []*ir.Type
	repeatLabelInits map[string][]*ir.Type
	repeatLabelRet   map[string]*ir.Type
	recordAwaitConts bool
}

func newLowerScope(name string, fnRet *ir.Type, effs ir.EffectRow) *lowerScope {
	return &lowerScope{
		scopeName: name,
		fnReturn:  fnRet,
		fnEffects: effs,
		vars:      make(map[string]*localBinding),
	}
}

func (s *lowerScope) child() *lowerScope {
	return &lowerScope{
		parent:           s,
		scopeName:        s.scopeName,
		fnReturn:         s.fnReturn,
		fnEffects:        s.fnEffects,
		vars:             make(map[string]*localBinding),
		inFold:           s.inFold,
		foldAccType:      s.foldAccType,
		inRepeat:         s.inRepeat,
		repeatType:       s.repeatType,
		repeatInitTypes:  s.repeatInitTypes,
		repeatLabelInits: s.repeatLabelInits,
		repeatLabelRet:   s.repeatLabelRet,
		recordAwaitConts: s.recordAwaitConts,
	}
}

func (s *lowerScope) bind(name string, typ *ir.Type, mutable bool, sp ir.Span) {
	s.vars[name] = &localBinding{name: name, typ: typ, mutable: mutable, span: sp}
}

func (s *lowerScope) lookup(name string) *localBinding {
	for cur := s; cur != nil; cur = cur.parent {
		if b, ok := cur.vars[name]; ok {
			return b
		}
	}
	return nil
}

func (s *lowerScope) allVisible() []*localBinding {
	seen := make(map[string]bool)
	var out []*localBinding
	for cur := s; cur != nil; cur = cur.parent {
		for k, b := range cur.vars {
			if !seen[k] {
				seen[k] = true
				out = append(out, b)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func (l *lowerer) lowerBlockAsExpr(sc *lowerScope, blk *BlockExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	if blk == nil {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit()}, ir.TUnit()
	}
	if l.exprDepth >= maxLowerDepth {
		l.addErr(ir.ErrLimit, blk.Span, "block nesting depth exceeds limit %d", maxLowerDepth)
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: blk.Span}, ir.TUnit()
	}
	l.exprDepth++
	defer func() { l.exprDepth-- }()
	if len(blk.Stmts) == 0 && blk.Tail != nil {
		return l.lowerExpr(sc, blk.Tail, expected)
	}
	isClosure := strings.HasPrefix(sc.scopeName, "closure:")
	if isClosure && len(blk.Stmts) == 1 && blk.Tail == nil && blk.Stmts[0].Kind == StmtReturn {
		retVal := blk.Stmts[0].Value
		if retVal == nil {
			return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: blk.Stmts[0].Span}, ir.TUnit()
		}
		return l.lowerExpr(sc, retVal, expected)
	}
	bsc := sc.child()
	var irStmts []*ir.Stmt
	var lastT *ir.Type = ir.TUnit()
	for i, st := range blk.Stmts {
		if isClosure && i == len(blk.Stmts)-1 && blk.Tail == nil && st.Kind == StmtReturn {
			if st.Value == nil {
				return &ir.Expr{
					Kind: ir.ExprBlock, Stmts: irStmts,
					Body: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: st.Span},
					Type: ir.TUnit(), Span: blk.Span,
				}, ir.TUnit()
			}
			rv, rt := l.lowerExpr(bsc, st.Value, expected)
			return &ir.Expr{Kind: ir.ExprBlock, Stmts: irStmts, Body: rv, Type: rt, Span: blk.Span}, rt
		}
		irst, stT := l.lowerStmt(bsc, st)
		if irst != nil {
			irStmts = append(irStmts, irst)
			lastT = stT
		}
	}
	var body *ir.Expr
	if blk.Tail != nil {
		body, lastT = l.lowerExpr(bsc, blk.Tail, expected)
	}
	return &ir.Expr{Kind: ir.ExprBlock, Stmts: irStmts, Body: body, Type: lastT, Span: blk.Span}, lastT
}

func (l *lowerer) lowerStmt(sc *lowerScope, st *Stmt) (*ir.Stmt, *ir.Type) {
	switch st.Kind {
	case StmtLet:
		var declT *ir.Type
		if st.Type != nil {
			declT = l.lowerType(st.Type, nil)
		}
		val, vt := l.lowerExpr(sc, st.Value, declT)
		bindT := declT
		if bindT == nil {
			bindT = vt
		}
		sc.bind(st.Name, bindT, st.Mutable, st.Span)
		return &ir.Stmt{
			Kind: ir.StmtLet, Name: st.Name, Mutable: st.Mutable,
			Type: declT, Value: val, Span: st.Span,
		}, ir.TUnit()
	case StmtAssign:
		var exp *ir.Type
		if b := sc.lookup(st.Name); b != nil {
			exp = b.typ
		}
		val, _ := l.lowerExpr(sc, st.Value, exp)
		return &ir.Stmt{Kind: ir.StmtAssign, Name: st.Name, Value: val, Span: st.Span}, ir.TUnit()
	case StmtReturn:
		var val *ir.Expr
		if st.Value != nil {
			val, _ = l.lowerExpr(sc, st.Value, sc.fnReturn)
		}
		return &ir.Stmt{Kind: ir.StmtReturn, Value: val, Span: st.Span}, ir.TNever()
	case StmtDeferCompensate:
		var exp *ir.Type
		if ef := l.prog.LookupEffect(st.Compensator); ef != nil {
			exp = ef.RequestType
		} else if fn := l.prog.LookupFunc(st.Compensator); fn != nil && len(fn.Params) == 1 {
			exp = fn.Params[0].Type
		}
		var val *ir.Expr
		if st.Value != nil {
			val, _ = l.lowerExpr(sc, st.Value, exp)
		}
		return &ir.Stmt{Kind: ir.StmtDeferCompensate, Compensator: st.Compensator, Value: val, Span: st.Span}, ir.TUnit()
	case StmtExpr:
		if ife, ok := st.Value.(*IfExpr); ok && ife.Else == nil {
			cond, _ := l.lowerExpr(sc, ife.Cond, ir.TBool())
			thStmts := l.lowerBlockAsStmts(sc, ife.Then)
			return &ir.Stmt{Kind: ir.StmtIf, Cond: cond, Then: thStmts, Span: ife.Span}, ir.TUnit()
		}
		e, et := l.lowerExpr(sc, st.Value, nil)
		return &ir.Stmt{Kind: ir.StmtExpr, Expr: e, Span: st.Span}, et
	default:
		return nil, ir.TUnit()
	}
}

func (l *lowerer) lowerBlockAsStmts(sc *lowerScope, blk *BlockExpr) []*ir.Stmt {
	if blk == nil {
		return nil
	}
	bsc := sc.child()
	out := make([]*ir.Stmt, 0, len(blk.Stmts)+1)
	for _, st := range blk.Stmts {
		if irst, _ := l.lowerStmt(bsc, st); irst != nil {
			out = append(out, irst)
		}
	}
	if blk.Tail != nil {
		e, _ := l.lowerExpr(bsc, blk.Tail, nil)
		out = append(out, &ir.Stmt{Kind: ir.StmtExpr, Expr: e, Span: blk.Tail.ExprSpan()})
	}
	return out
}

func (l *lowerer) lowerExpr(sc *lowerScope, e Expr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	if e == nil {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit()}, ir.TUnit()
	}
	if l.exprDepth >= maxLowerDepth {
		l.addErr(ir.ErrLimit, e.ExprSpan(), "expression nesting depth exceeds limit %d", maxLowerDepth)
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: e.ExprSpan()}, ir.TUnit()
	}
	l.exprDepth++
	defer func() { l.exprDepth-- }()
	rExp := l.resolveType(expected)

	switch x := e.(type) {
	case *UnitLitExpr:
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: x.Span}, ir.TUnit()
	case *BoolLitExpr:
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBool, BoolVal: x.Value, Type: ir.TBool(), Span: x.Span}, ir.TBool()
	case *IntLitExpr:
		return l.lowerIntLit(x, expected, false)
	case *FloatLitExpr:
		v, err := strconv.ParseFloat(strings.ReplaceAll(x.Raw, "_", ""), 64)
		if err != nil {
			l.addErr(ir.ErrSyntax, x.Span, "invalid float literal %q: %v", x.Raw, err)
		}
		ft := ir.TFloat64(l.prog.Profile.Float64)
		if rExp != nil && rExp.Kind == ir.TypeFloat64 {
			ft = expected
		}
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: v, Type: ft, Span: x.Span}, ft
	case *StringLitExpr:
		n := uint64(len(x.Value))
		if n == 0 {
			n = 1
		}
		st := ir.TUtf8(0, n)
		if rExp != nil && rExp.Kind == ir.TypeUtf8 {
			st = expected
		}
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: x.Value, Type: st, Span: x.Span}, st
	case *BytesLitExpr:
		n := uint64(len(x.Value))
		if n == 0 {
			n = 1
		}
		bt := ir.TBytes(0, n)
		if rExp != nil && rExp.Kind == ir.TypeBytes {
			bt = expected
		}
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBytes, BytesVal: append([]byte(nil), x.Value...), Type: bt, Span: x.Span}, bt
	case *IdentExpr:
		return l.lowerIdent(sc, x, expected)
	case *UnaryExpr:
		if x.Op == "-" {
			if il, ok := x.Operand.(*IntLitExpr); ok {
				return l.lowerIntLit(il, expected, true)
			}
		}
		var subExp *ir.Type
		if x.Op == "!" {
			subExp = ir.TBool()
		} else {
			subExp = expected
		}
		sub, st := l.lowerExpr(sc, x.Operand, subExp)
		var uop ir.UnaryOp
		retT := st
		switch x.Op {
		case "!":
			uop = ir.OpNot
			retT = ir.TBool()
		case "-":
			uop = ir.OpNeg
		case "~":
			uop = ir.OpBitNot
		}
		return &ir.Expr{Kind: ir.ExprUnary, UnaryOp: uop, Value: sub, Type: retT, Span: x.Span}, retT
	case *BinaryExpr:
		return l.lowerBinary(sc, x, expected)
	case *CastExpr:
		targetT := l.lowerType(x.Type, nil)
		val, _ := l.lowerExpr(sc, x.Value, nil)
		return &ir.Expr{Kind: ir.ExprCast, Value: val, Type: targetT, Span: x.Span}, targetT
	case *PropagateExpr:
		val, vt := l.lowerExpr(sc, x.Value, nil)
		var okT *ir.Type
		if rvt := l.resolveType(vt); rvt != nil && rvt.Kind == ir.TypeResult {
			okT = rvt.Elem
		}
		return &ir.Expr{Kind: ir.ExprPropagate, Value: val, Type: okT, Span: x.Span}, okT
	case *TupleIndexExpr:
		tgt, tt := l.lowerExpr(sc, x.Target, nil)
		var elemT *ir.Type
		if rt := l.resolveType(tt); rt != nil && rt.Kind == ir.TypeTuple && x.Index >= 0 && x.Index < len(rt.Elems) {
			elemT = rt.Elems[x.Index]
		}
		return &ir.Expr{Kind: ir.ExprTupleIndex, Target: tgt, Index: x.Index, Type: elemT, Span: x.Span}, elemT
	case *FieldExpr:
		// Qualified nullary choice variant: ChoiceName.VariantName
		if id, ok := x.Target.(*IdentExpr); ok && sc.lookup(id.Name) == nil {
			if td := l.prog.LookupType(id.Name); td != nil && td.Body != nil && td.Body.Kind == ir.TypeChoice {
				ct := ir.TNamed(id.Name)
				return &ir.Expr{Kind: ir.ExprChoice, TypeName: id.Name, Variant: x.Field, Type: ct, Span: x.Span}, ct
			}
		}
		tgt, tt := l.lowerExpr(sc, x.Target, nil)
		var ft *ir.Type
		if rt := l.resolveType(tt); rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				if f.Name == x.Field {
					ft = f.Type
					break
				}
			}
		}
		return &ir.Expr{Kind: ir.ExprField, Target: tgt, Field: x.Field, Type: ft, Span: x.Span}, ft
	case *TupleLitExpr:
		args := make([]*ir.Expr, len(x.Elems))
		types := make([]*ir.Type, len(x.Elems))
		for i, el := range x.Elems {
			var elExp *ir.Type
			if rExp != nil && rExp.Kind == ir.TypeTuple && i < len(rExp.Elems) {
				elExp = rExp.Elems[i]
			}
			args[i], types[i] = l.lowerExpr(sc, el, elExp)
		}
		tt := ir.TTuple(types...)
		return &ir.Expr{Kind: ir.ExprTuple, Args: args, Type: tt, Span: x.Span}, tt
	case *SeqLitExpr:
		var elExp *ir.Type
		seqT := expected
		capVal := x.Capacity
		if rExp != nil && rExp.Kind == ir.TypeSeq {
			elExp = rExp.Elem
			if capVal == 0 {
				capVal = rExp.Max
			}
		}
		args := make([]*ir.Expr, len(x.Elems))
		var inferredEl *ir.Type
		for i, el := range x.Elems {
			var et *ir.Type
			args[i], et = l.lowerExpr(sc, el, elExp)
			if inferredEl == nil {
				inferredEl = et
			}
		}
		if capVal == 0 {
			capVal = uint64(len(x.Elems))
		}
		if seqT == nil || rExp == nil || rExp.Kind != ir.TypeSeq {
			if inferredEl != nil && capVal > 0 {
				seqT = ir.TSeq(inferredEl, 0, capVal)
			} else {
				seqT = nil
			}
		}
		return &ir.Expr{Kind: ir.ExprSeqLit, Args: args, Capacity: capVal, Type: seqT, Span: x.Span}, seqT
	case *RecordLitExpr:
		return l.lowerRecordLit(sc, x, expected)
	case *CallExpr:
		return l.lowerCallExpr(sc, x, expected)
	case *IfExpr:
		cond, _ := l.lowerExpr(sc, x.Cond, ir.TBool())
		th, thT := l.lowerBlockAsExpr(sc, x.Then, expected)
		var el *ir.Expr
		retT := thT
		if x.Else != nil {
			elExp := expected
			if elExp == nil {
				elExp = thT
			}
			var elT *ir.Type
			el, elT = l.lowerBlockAsExpr(sc, x.Else, elExp)
			if retT == nil || (l.resolveType(retT) != nil && l.resolveType(retT).Kind == ir.TypeNever) {
				retT = elT
			}
		} else {
			retT = ir.TUnit()
		}
		return &ir.Expr{Kind: ir.ExprIf, Cond: cond, Then: th, Else: el, Type: retT, Span: x.Span}, retT
	case *MatchExpr:
		return l.lowerMatch(sc, x, expected)
	case *FoldExpr:
		return l.lowerFold(sc, x, expected)
	case *RepeatExpr:
		return l.lowerRepeat(sc, x, expected)
	case *BreakExpr:
		var val *ir.Expr
		vt := ir.TUnit()
		if x.Value != nil {
			exp := sc.repeatType
			if x.Label != "" && sc.repeatLabelRet != nil {
				if le, ok := sc.repeatLabelRet[x.Label]; ok {
					exp = le
				}
			}
			val, vt = l.lowerExpr(sc, x.Value, exp)
		}
		return &ir.Expr{Kind: ir.ExprBreak, Label: x.Label, Value: val, Type: vt, Span: x.Span}, vt
	case *ContinueExpr:
		initTypes := sc.repeatInitTypes
		if x.Label != "" && sc.repeatLabelInits != nil {
			if lt, ok := sc.repeatLabelInits[x.Label]; ok {
				initTypes = lt
			}
		}
		args := make([]*ir.Expr, len(x.Args))
		for i, a := range x.Args {
			var exp *ir.Type
			if i < len(initTypes) {
				exp = initTypes[i]
			}
			args[i], _ = l.lowerExpr(sc, a, exp)
		}
		return &ir.Expr{Kind: ir.ExprContinue, Label: x.Label, Args: args, Type: ir.TUnit(), Span: x.Span}, ir.TUnit()
	case *ClosureExpr:
		return l.lowerClosure(sc, x, expected)
	case *BlockValueExpr:
		return l.lowerBlockAsExpr(sc, x.Block, expected)
	case *JsonLitExpr:
		return l.lowerJsonLit(sc, x, expected)
	case *PerformExpr:
		return l.lowerPerform(sc, x, expected)
	case *CheckpointExpr:
		v, _ := l.lowerExpr(sc, x.Value, nil)
		resT := expected
		if resT == nil {
			resT = ir.TUnit()
		}
		return &ir.Expr{Kind: ir.ExprCheckpoint, Value: v, Type: resT, Span: x.Span}, resT
	case *RestoreExpr:
		tt := l.lowerType(x.TargetType, nil)
		v, _ := l.lowerExpr(sc, x.Value, nil)
		return &ir.Expr{Kind: ir.ExprRestore, Value: v, Type: tt, Span: x.Span}, tt
	case *ReconcileExpr:
		tk, tkT := l.lowerExpr(sc, x.Ticket, nil)
		op, _ := l.lowerExpr(sc, x.OpID, nil)
		resT := expected
		if resT == nil {
			if rtk := l.resolveType(tkT); rtk != nil && rtk.Kind == ir.TypeTicket {
				resT = ir.TResult(rtk.Elem, ir.TUnit())
			}
		}
		return &ir.Expr{Kind: ir.ExprReconcile, Target: tk, Value: op, Type: resT, Span: x.Span}, resT
	case *SpawnExpr:
		var initExp *ir.Type
		var refT *ir.Type
		if act := l.prog.LookupActor(x.Actor); act != nil {
			initExp = act.StateType
			refT = ir.TActorRef(act.Name, act.MessageType, act.ReplyType)
		}
		var initE *ir.Expr
		if x.Init != nil {
			initE, _ = l.lowerExpr(sc, x.Init, initExp)
		}
		return &ir.Expr{Kind: ir.ExprSpawn, Actor: x.Actor, Init: initE, Budget: x.Budget, Type: refT, Span: x.Span}, refT
	case *SelectExpr:
		return l.lowerSelect(sc, x, expected)
	case *ConcurrentExpr:
		return l.lowerConcurrent(sc, x, expected)
	case *DeadlineExpr:
		dur, _ := l.lowerExpr(sc, x.Duration, nil)
		body, bt := l.lowerBlockAsExpr(sc, x.Body, expected)
		var el *ir.Expr
		var elT *ir.Type
		if x.Else != nil {
			elExp := expected
			if elExp == nil && (bt == nil || (l.resolveType(bt) != nil && l.resolveType(bt).Kind != ir.TypeNever)) {
				elExp = bt
			}
			el, elT = l.lowerBlockAsExpr(sc, x.Else, elExp)
		}
		resT := expected
		if resT == nil {
			resT = bt
			if elT != nil && (resT == nil || (l.resolveType(resT) != nil && l.resolveType(resT).Kind == ir.TypeNever)) {
				resT = elT
			}
		}
		return &ir.Expr{Kind: ir.ExprDeadline, Value: dur, Body: body, Else: el, Type: resT, Span: x.Span}, resT
	case *RetryExpr:
		body, bt := l.lowerBlockAsExpr(sc, x.Body, expected)
		pol := x.Policy
		return &ir.Expr{Kind: ir.ExprRetry, RetryPolicy: &pol, Body: body, Type: bt, Span: x.Span}, bt
	case *CompensateExpr:
		var compExp *ir.Type
		if ef := l.prog.LookupEffect(x.Compensator); ef != nil {
			compExp = ef.RequestType
		} else if fn := l.prog.LookupFunc(x.Compensator); fn != nil && len(fn.Params) == 1 {
			compExp = fn.Params[0].Type
		}
		var cArg *ir.Expr
		if x.CompArg != nil {
			cArg, _ = l.lowerExpr(sc, x.CompArg, compExp)
		}
		body, bt := l.lowerBlockAsExpr(sc, x.Body, expected)
		return &ir.Expr{Kind: ir.ExprCompensate, Compensator: x.Compensator, CompArg: cArg, Value: body, Type: bt, Span: x.Span}, bt
	case *CancelExpr:
		tgt, _ := l.lowerExpr(sc, x.Target, nil)
		return &ir.Expr{Kind: ir.ExprCancel, Target: tgt, Type: ir.TUnit(), Span: x.Span}, ir.TUnit()
	default:
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: e.ExprSpan()}, ir.TUnit()
	}
}

func (l *lowerer) lowerIntLit(x *IntLitExpr, expected *ir.Type, neg bool) (*ir.Expr, *ir.Type) {
	clean := strings.ReplaceAll(x.Raw, "_", "")
	target := expected
	if x.Suffix != "" {
		switch x.Suffix {
		case "i8":
			target = ir.TInt8()
		case "i16":
			target = ir.TInt16()
		case "i32":
			target = ir.TInt32()
		case "i64":
			target = ir.TInt64()
		case "u8":
			target = ir.TUInt8()
		case "u16":
			target = ir.TUInt16()
		case "u32":
			target = ir.TUInt32()
		case "u64":
			target = ir.TUInt64()
		}
	}
	rt := l.resolveType(target)
	if !neg && rt != nil && ir.IsUInt(rt) {
		v, err := strconv.ParseUint(clean, 0, 64)
		if err != nil {
			l.addErr(ir.ErrBound, x.Span, "unsigned integer literal %q out of range: %v", x.Raw, err)
		}
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUInt, UintVal: v, Type: target, Span: x.Span}, target
	}
	if neg {
		clean = "-" + clean
	}
	if !neg && (rt == nil || !ir.IsSignedInt(rt)) {
		if u, err := strconv.ParseUint(clean, 0, 64); err == nil && u > math.MaxInt64 {
			return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUInt, UintVal: u, Type: ir.TUInt64(), Span: x.Span}, ir.TUInt64()
		}
	}
	v, err := strconv.ParseInt(clean, 0, 64)
	if err != nil {
		l.addErr(ir.ErrBound, x.Span, "signed integer literal %q out of range: %v", clean, err)
	}
	outT := ir.TInt64()
	if rt != nil && ir.IsSignedInt(rt) {
		outT = target
	}
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstInt, IntVal: v, Type: outT, Span: x.Span}, outT
}

func (l *lowerer) lowerIdent(sc *lowerScope, x *IdentExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	if b := sc.lookup(x.Name); b != nil {
		return &ir.Expr{Kind: ir.ExprVar, Name: x.Name, Type: b.typ, Span: x.Span}, b.typ
	}
	if x.Name == "None" {
		return &ir.Expr{Kind: ir.ExprOptionNone, Type: expected, Span: x.Span}, expected
	}
	// Nullary Choice constructor lookup.
	if owner, ambig, ok := l.resolveVariantOwner(x.Name, expected); ok {
		if ambig {
			l.addErr(ir.ErrType, x.Span, "ambiguous choice variant %q matches multiple choice types (%s); qualify with ChoiceName.%s", x.Name, strings.Join(l.variantOwner[x.Name], ", "), x.Name)
		}
		ct := ir.TNamed(owner)
		return &ir.Expr{Kind: ir.ExprChoice, TypeName: owner, Variant: x.Name, Type: ct, Span: x.Span}, ct
	}
	return &ir.Expr{Kind: ir.ExprVar, Name: x.Name, Span: x.Span}, nil
}

func (l *lowerer) lowerBinary(sc *lowerScope, x *BinaryExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	var op ir.BinOp
	isCmp := false
	isLogic := false
	switch x.Op {
	case "+":
		op = ir.OpAdd
	case "-":
		op = ir.OpSub
	case "*":
		op = ir.OpMul
	case "/":
		op = ir.OpDiv
	case "%":
		op = ir.OpMod
	case "==":
		op = ir.OpEq
		isCmp = true
	case "!=":
		op = ir.OpNe
		isCmp = true
	case "<":
		op = ir.OpLt
		isCmp = true
	case "<=":
		op = ir.OpLe
		isCmp = true
	case ">":
		op = ir.OpGt
		isCmp = true
	case ">=":
		op = ir.OpGe
		isCmp = true
	case "&&":
		op = ir.OpAnd
		isLogic = true
	case "||":
		op = ir.OpOr
		isLogic = true
	case "&":
		op = ir.OpBitAnd
	case "|":
		op = ir.OpBitOr
	case "^":
		op = ir.OpBitXor
	case "<<":
		op = ir.OpShl
	case ">>":
		op = ir.OpShr
	}
	var leftExp *ir.Type
	if isLogic {
		leftExp = ir.TBool()
	} else if !isCmp {
		leftExp = expected
	}
	left, lt := l.lowerExpr(sc, x.Left, leftExp)
	rightExp := lt
	if op == ir.OpShl || op == ir.OpShr {
		rightExp = lt
	}
	right, rt := l.lowerExpr(sc, x.Right, rightExp)
	// If left was an untyped literal and right gave a concrete type in a comparison, re-lower left!
	if isCmp && lt != nil && rt != nil && !ir.EqualType(lt, rt) {
		relowerLeft := false
		if _, isLit := x.Left.(*IntLitExpr); isLit {
			relowerLeft = true
		} else if u, isUnary := x.Left.(*UnaryExpr); isUnary && u.Op == "-" {
			if _, isLit := u.Operand.(*IntLitExpr); isLit {
				relowerLeft = true
			}
		}
		if relowerLeft {
			left, lt = l.lowerExpr(sc, x.Left, rt)
		}
	}
	resT := lt
	if isCmp || isLogic {
		resT = ir.TBool()
	}
	return &ir.Expr{
		Kind: ir.ExprBinary, BinOp: op, Overflow: ir.OverflowChecked,
		Left: left, Right: right, Type: resT, Span: x.Span,
	}, resT
}

func (l *lowerer) resolveVariantOwner(variant string, expected *ir.Type) (owner string, ambiguous bool, ok bool) {
	owners := l.variantOwner[variant]
	if len(owners) == 0 {
		return "", false, false
	}
	if len(owners) == 1 {
		return owners[0], false, true
	}
	if expected != nil {
		rExp := l.resolveType(expected)
		for _, cand := range owners {
			if (expected.Kind == ir.TypeNamed && expected.Name == cand) || (rExp != nil && rExp.Name == cand) {
				return cand, false, true
			}
		}
	}
	return owners[0], true, true
}

func (l *lowerer) lowerRecordLit(sc *lowerScope, x *RecordLitExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	typeName := x.TypeName
	var nonGenArgs []*ir.Type
	if len(x.TypeArgs) > 0 {
		argTypes := make([]*ir.Type, len(x.TypeArgs))
		for i, ta := range x.TypeArgs {
			argTypes[i] = l.lowerType(ta, nil)
		}
		if _, isGen := l.genericTypes[x.TypeName]; isGen {
			mt := l.monomorphizeGenericType(x.TypeName, argTypes, x.Span)
			if mt != nil && mt.Name != "" {
				typeName = mt.Name
			}
		} else {
			nonGenArgs = argTypes
		}
	}
	// Support named-field Choice variant constructors: Variant { field: val }
	if x.Base == nil && len(x.TypeArgs) == 0 && l.prog.LookupType(typeName) == nil {
		if owner, ambig, ok := l.resolveVariantOwner(typeName, expected); ok {
			if ambig {
				l.addErr(ir.ErrType, x.Span, "ambiguous choice variant %q matches multiple choice types (%s); qualify with ChoiceName.%s", typeName, strings.Join(l.variantOwner[typeName], ", "), typeName)
			}
			var fieldTypes map[string]*ir.Type
			if td := l.prog.LookupType(owner); td != nil && td.Body != nil && td.Body.Kind == ir.TypeChoice {
				for _, v := range td.Body.Variants {
					if v.Name == typeName {
						fieldTypes = make(map[string]*ir.Type, len(v.Fields))
						for _, fl := range v.Fields {
							fieldTypes[fl.Name] = fl.Type
						}
						break
					}
				}
			}
			fields := make([]ir.FieldInit, 0, len(x.Fields))
			for _, fl := range x.Fields {
				var fExp *ir.Type
				if fieldTypes != nil {
					fExp = fieldTypes[fl.Name]
				}
				v, _ := l.lowerExpr(sc, fl.Value, fExp)
				fields = append(fields, ir.FieldInit{Name: fl.Name, Value: v, Span: fl.Span})
			}
			ct := ir.TNamed(owner)
			return &ir.Expr{Kind: ir.ExprChoice, TypeName: owner, Variant: typeName, Fields: fields, Type: ct, Span: x.Span}, ct
		}
	}
	recT := ir.TNamed(typeName, nonGenArgs...)
	var fieldTypes map[string]*ir.Type
	if td := l.prog.LookupType(typeName); td != nil && td.Body != nil && td.Body.Kind == ir.TypeRecord {
		fieldTypes = make(map[string]*ir.Type, len(td.Body.Fields))
		for _, fl := range td.Body.Fields {
			fieldTypes[fl.Name] = fl.Type
		}
	}
	fields := make([]ir.FieldInit, 0, len(x.Fields))
	for _, fl := range x.Fields {
		var fExp *ir.Type
		if fieldTypes != nil {
			fExp = fieldTypes[fl.Name]
		}
		v, _ := l.lowerExpr(sc, fl.Value, fExp)
		fields = append(fields, ir.FieldInit{Name: fl.Name, Value: v, Span: fl.Span})
	}
	if x.Base != nil {
		base, bt := l.lowerExpr(sc, x.Base, recT)
		if bt == nil {
			bt = recT
		}
		return &ir.Expr{Kind: ir.ExprRecordUpdate, TypeName: typeName, Target: base, Fields: fields, Type: bt, Span: x.Span}, bt
	}
	return &ir.Expr{Kind: ir.ExprRecord, TypeName: typeName, Fields: fields, Type: recT, Span: x.Span}, recT
}

func (l *lowerer) lowerMatch(sc *lowerScope, x *MatchExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	scrut, scrutT := l.lowerExpr(sc, x.Scrutinee, nil)
	rScrut := l.resolveType(scrutT)
	arms := make([]ir.MatchArm, 0, len(x.Arms))
	var retT *ir.Type = expected
	for _, arm := range x.Arms {
		asc := sc.child()
		pat := l.lowerPattern(asc, arm.Pattern, rScrut)
		var guard *ir.Expr
		if arm.Guard != nil {
			guard, _ = l.lowerExpr(asc, arm.Guard, ir.TBool())
		}
		body, bt := l.lowerExpr(asc, arm.Body, retT)
		if retT == nil || (l.resolveType(retT) != nil && l.resolveType(retT).Kind == ir.TypeNever) {
			retT = bt
		}
		arms = append(arms, ir.MatchArm{Pattern: pat, Guard: guard, Body: body, Span: arm.Span})
	}
	return &ir.Expr{Kind: ir.ExprMatch, Target: scrut, Arms: arms, Type: retT, Span: x.Span}, retT
}

func (l *lowerer) lowerPattern(sc *lowerScope, p *Pattern, scrutT *ir.Type) *ir.Pattern {
	if p == nil {
		return &ir.Pattern{Kind: ir.PatWildcard}
	}
	if l.patDepth >= maxLowerDepth {
		l.addErr(ir.ErrLimit, p.Span, "pattern nesting depth exceeds limit %d", maxLowerDepth)
		return &ir.Pattern{Kind: ir.PatWildcard, Span: p.Span}
	}
	l.patDepth++
	defer func() { l.patDepth-- }()
	rScrut := l.resolveType(scrutT)
	out := &ir.Pattern{Kind: p.Kind, Name: p.Name, TypeName: p.TypeName, JsonState: p.JsonState, Span: p.Span}
	switch p.Kind {
	case ir.PatWildcard:
		return out
	case ir.PatVar:
		sc.bind(p.Name, scrutT, false, p.Span)
		return out
	case ir.PatConst:
		out.Const, _ = l.lowerExpr(sc, p.Const, scrutT)
		return out
	case ir.PatRange:
		out.Low, _ = l.lowerExpr(sc, p.Low, scrutT)
		out.High, _ = l.lowerExpr(sc, p.High, scrutT)
		return out
	case ir.PatTuple:
		for i, s := range p.Sub {
			var elT *ir.Type
			if rScrut != nil && rScrut.Kind == ir.TypeTuple && i < len(rScrut.Elems) {
				elT = rScrut.Elems[i]
			}
			out.Sub = append(out.Sub, l.lowerPattern(sc, s, elT))
		}
		return out
	case ir.PatSome:
		var elT *ir.Type
		if rScrut != nil && rScrut.Kind == ir.TypeOption {
			elT = rScrut.Elem
		}
		for _, s := range p.Sub {
			out.Sub = append(out.Sub, l.lowerPattern(sc, s, elT))
		}
		return out
	case ir.PatNone:
		return out
	case ir.PatOk:
		var elT *ir.Type
		if rScrut != nil && rScrut.Kind == ir.TypeResult {
			elT = rScrut.Elem
		}
		for _, s := range p.Sub {
			out.Sub = append(out.Sub, l.lowerPattern(sc, s, elT))
		}
		return out
	case ir.PatErr:
		var errT *ir.Type
		if rScrut != nil && rScrut.Kind == ir.TypeResult {
			errT = rScrut.Err
		}
		for _, s := range p.Sub {
			out.Sub = append(out.Sub, l.lowerPattern(sc, s, errT))
		}
		return out
	case ir.PatJsonPresence:
		var elT *ir.Type
		if rScrut != nil && rScrut.Kind == ir.TypeJsonPresence {
			elT = rScrut.Elem
		}
		for _, s := range p.Sub {
			out.Sub = append(out.Sub, l.lowerPattern(sc, s, elT))
		}
		return out
	case ir.PatRecord:
		// If matching against a Choice scrutinee, treat `Variant { f: pat }` as PatChoice.
		if rScrut != nil && rScrut.Kind == ir.TypeChoice {
			out.Kind = ir.PatChoice
			out.Name = p.TypeName
			out.TypeName = ""
			fMap := map[string]*ir.Type{}
			for _, v := range rScrut.Variants {
				if v.Name == p.TypeName {
					for _, fl := range v.Fields {
						fMap[fl.Name] = fl.Type
					}
					break
				}
			}
			for _, fp := range p.Fields {
				out.Fields = append(out.Fields, ir.FieldPattern{
					Name: fp.Name, Pattern: l.lowerPattern(sc, fp.Pattern, fMap[fp.Name]), Span: fp.Span,
				})
			}
			return out
		}
		fMap := map[string]*ir.Type{}
		if rScrut != nil && rScrut.Kind == ir.TypeRecord {
			for _, fl := range rScrut.Fields {
				fMap[fl.Name] = fl.Type
			}
		}
		for _, fp := range p.Fields {
			out.Fields = append(out.Fields, ir.FieldPattern{
				Name: fp.Name, Pattern: l.lowerPattern(sc, fp.Pattern, fMap[fp.Name]), Span: fp.Span,
			})
		}
		return out
	case ir.PatChoice:
		var matched *ir.VariantDecl
		if rScrut != nil && rScrut.Kind == ir.TypeChoice {
			for i := range rScrut.Variants {
				if rScrut.Variants[i].Name == p.Name {
					matched = &rScrut.Variants[i]
					break
				}
			}
		}
		for i, s := range p.Sub {
			var ft *ir.Type
			if matched != nil && i < len(matched.Fields) {
				ft = matched.Fields[i].Type
			}
			out.Sub = append(out.Sub, l.lowerPattern(sc, s, ft))
		}
		if len(p.Fields) > 0 {
			fMap := map[string]*ir.Type{}
			if matched != nil {
				for _, fl := range matched.Fields {
					fMap[fl.Name] = fl.Type
				}
			}
			for _, fp := range p.Fields {
				out.Fields = append(out.Fields, ir.FieldPattern{
					Name: fp.Name, Pattern: l.lowerPattern(sc, fp.Pattern, fMap[fp.Name]), Span: fp.Span,
				})
			}
		}
		return out
	}
	return out
}

func (l *lowerer) lowerFold(sc *lowerScope, x *FoldExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	tgt, tt := l.lowerExpr(sc, x.Target, nil)
	initE, initT := l.lowerExpr(sc, x.Init, expected)
	var elemT *ir.Type
	if rtt := l.resolveType(tt); rtt != nil {
		switch rtt.Kind {
		case ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypePQueue:
			elemT = rtt.Elem
		case ir.TypeMap:
			elemT = ir.TTuple(rtt.Key, rtt.Elem)
		}
	}
	fsc := sc.child()
	fsc.inFold = true
	fsc.foldAccType = initT
	if x.AccVar != "" {
		fsc.bind(x.AccVar, initT, false, x.Span)
	}
	if x.ElemVar != "" {
		fsc.bind(x.ElemVar, elemT, false, x.Span)
	}
	if x.IndexVar != "" {
		fsc.bind(x.IndexVar, ir.TUInt64(), false, x.Span)
	}
	step, _ := l.lowerBlockAsExpr(fsc, x.Step, initT)
	return &ir.Expr{
		Kind: ir.ExprFold, Target: tgt, Init: initE,
		AccVar: x.AccVar, ElemVar: x.ElemVar, IndexVar: x.IndexVar,
		MaxSteps: x.MaxSteps, Step: step, Type: initT, Span: x.Span,
	}, initT
}

func (l *lowerer) lowerRepeat(sc *lowerScope, x *RepeatExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	rsc := sc.child()
	rsc.inRepeat = true
	rsc.repeatType = expected
	inits := make([]ir.LetBinding, 0, len(x.Inits))
	initTypes := make([]*ir.Type, 0, len(x.Inits))
	for _, in := range x.Inits {
		var declT *ir.Type
		if in.Type != nil {
			declT = l.lowerType(in.Type, nil)
		}
		v, vt := l.lowerExpr(rsc, in.Value, declT)
		bindT := declT
		if bindT == nil {
			bindT = vt
		}
		rsc.bind(in.Name, bindT, in.Mutable, in.Span)
		inits = append(inits, ir.LetBinding{Name: in.Name, Type: declT, Value: v, Mutable: in.Mutable, Span: in.Span})
		initTypes = append(initTypes, bindT)
	}
	rsc.repeatInitTypes = initTypes
	if x.Label != "" {
		lblInits := make(map[string][]*ir.Type, len(sc.repeatLabelInits)+1)
		for k, v := range sc.repeatLabelInits {
			lblInits[k] = v
		}
		lblInits[x.Label] = initTypes
		rsc.repeatLabelInits = lblInits

		lblRet := make(map[string]*ir.Type, len(sc.repeatLabelRet)+1)
		for k, v := range sc.repeatLabelRet {
			lblRet[k] = v
		}
		lblRet[x.Label] = expected
		rsc.repeatLabelRet = lblRet
	}
	body, bt := l.lowerBlockAsExpr(rsc, x.Body, expected)
	resT := expected
	if resT == nil {
		resT = bt
	}
	return &ir.Expr{
		Kind: ir.ExprRepeat, Label: x.Label, MaxIters: x.MaxIters,
		Inits: inits, Body: body, Type: resT, Span: x.Span,
	}, resT
}

// lowerClosure performs closure defunctionalization: analyzes free lexical captures,
// checks HostHandle escape and linear/affine capture discipline, assigns a canonical tag,
// builds ClosureVariant env metadata, and emits ir.ExprMakeClosure.
func (l *lowerer) lowerClosure(sc *lowerScope, x *ClosureExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	tag := l.nextClosureTag(sc.scopeName)
	paramDecls := make([]ir.ParamDecl, len(x.Params))
	paramTypes := make([]*ir.Type, len(x.Params))
	paramSet := make(map[string]bool, len(x.Params))
	for i, p := range x.Params {
		pt := l.lowerType(p.Type, nil)
		paramDecls[i] = ir.ParamDecl{Name: p.Name, Type: pt, Span: p.Span}
		paramTypes[i] = pt
		paramSet[p.Name] = true
	}

	var retExp *ir.Type
	if x.Return != nil {
		retExp = l.lowerType(x.Return, nil)
	} else if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeClosure {
		retExp = rExp.Return
	}
	effRow := ir.NewEffectRow(x.Effects...)
	if len(effRow) == 0 {
		if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeClosure {
			effRow = rExp.Effects
		}
	}

	// Collect free variable names referenced in the closure body.
	freeSet := make(map[string]ir.Span)
	collectBlockFreeVars(x.Body, paramSet, freeSet)
	freeNames := make([]string, 0, len(freeSet))
	for name := range freeSet {
		if sc.lookup(name) != nil {
			freeNames = append(freeNames, name)
		}
	}
	sort.Strings(freeNames)

	captures := make([]ir.CaptureBinding, 0, len(freeNames))
	envFields := make([]ir.FieldDecl, 0, len(freeNames))
	var envBytes uint64
	clScope := newLowerScope("closure:"+tag, retExp, effRow)

	for _, name := range freeNames {
		b := sc.lookup(name)
		sp := freeSet[name]
		if l.containsHostHandle(b.typ, map[string]bool{}) {
			l.addErr(ir.ErrEscape, sp, "closure %s cannot capture host handle %q", tag, name)
		}
		if !x.Once && l.typeDiscipline(b.typ, map[string]bool{}) != ir.UseReusable {
			l.addErr(ir.ErrUse, sp, "reusable closure %s cannot capture %s value %q", tag, l.typeDiscipline(b.typ, map[string]bool{}), name)
		}
		captures = append(captures, ir.CaptureBinding{
			Name:  name,
			Type:  b.typ,
			Value: &ir.Expr{Kind: ir.ExprVar, Name: name, Type: b.typ, Span: sp},
			Span:  sp,
		})
		envFields = append(envFields, ir.FieldDecl{Name: name, Type: b.typ, Span: sp})
		envBytes += l.estimateTypeBytes(b.typ, map[string]bool{})
		clScope.bind(name, b.typ, false, sp)
	}
	for _, p := range paramDecls {
		clScope.bind(p.Name, p.Type, false, p.Span)
	}

	body, bodyT := l.lowerBlockAsExpr(clScope, x.Body, retExp)
	retT := retExp
	if retT == nil {
		retT = bodyT
	}
	variant := ir.ClosureVariant{
		Tag:         tag,
		EnvFields:   envFields,
		MaxEnvBytes: envBytes,
		Span:        x.Span,
	}
	clType := ir.TClosure(tag, paramTypes, retT, effRow, envBytes, x.Once, variant)
	clType.Span = x.Span
	return &ir.Expr{
		Kind:       ir.ExprMakeClosure,
		ClosureTag: tag,
		Once:       x.Once,
		Captures:   captures,
		Params:     paramDecls,
		Body:       body,
		Type:       clType,
		Span:       x.Span,
	}, clType
}

func (l *lowerer) lowerJsonLit(sc *lowerScope, x *JsonLitExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	out := &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: x.Kind, Span: x.Span}
	if x.Value != nil {
		out.Value, _ = l.lowerExpr(sc, x.Value, nil)
	}
	for _, el := range x.Elems {
		e, _ := l.lowerExpr(sc, el, nil)
		out.Args = append(out.Args, e)
	}
	for _, fl := range x.Fields {
		v, _ := l.lowerExpr(sc, fl.Value, nil)
		out.Fields = append(out.Fields, ir.FieldInit{Name: fl.Name, Value: v, Span: fl.Span})
	}
	jt := expected
	if rExp := l.resolveType(expected); rExp == nil || (rExp.Kind != ir.TypeJsonValue && rExp.Kind != ir.TypeJsonPresence) {
		if x.Kind == ir.JsonMissing {
			jt = ir.TJsonPresence(ir.TJsonValue(32, 1024))
		} else {
			jt = ir.TJsonValue(32, 1024)
		}
	}
	out.Type = jt
	return out, jt
}

func (l *lowerer) lowerPerform(sc *lowerScope, x *PerformExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	var reqExp, resT *ir.Type
	if ef := l.prog.LookupEffect(x.Effect); ef != nil {
		reqExp = ef.RequestType
		resT = ef.ResultType
	}
	var arg *ir.Expr
	if x.Arg != nil {
		arg, _ = l.lowerExpr(sc, x.Arg, reqExp)
	}
	if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeTicket {
		resT = expected
	}
	var contID string
	var liveNames []string
	if sc.recordAwaitConts && x.Form == "await" {
		l.awaitCounter++
		contID = fmt.Sprintf("await_%s_%d", x.Effect, l.awaitCounter)
		vis := sc.allVisible()
		captures := make([]ir.FieldDecl, 0, len(vis))
		for _, b := range vis {
			captures = append(captures, ir.FieldDecl{Name: b.name, Type: b.typ, Span: b.span})
			liveNames = append(liveNames, b.name)
		}
		l.autoConts = append(l.autoConts, ir.ContinuationDecl{
			ID:            contID,
			Name:          contID,
			PendingEffect: x.Effect,
			ResumeParam:   "res",
			ResumeType:    resT,
			LiveCaptures:  captures,
			Span:          x.Span,
		})
	}
	return &ir.Expr{
		Kind: ir.ExprPerform, Effect: x.Effect, Value: arg,
		TimeoutMS: x.TimeoutMS, ContinuationID: contID, LiveCaptures: liveNames,
		Type: resT, Span: x.Span,
	}, resT
}

func (l *lowerer) lowerSelect(sc *lowerScope, x *SelectExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	arms := make([]ir.SelectArm, 0, len(x.Arms))
	var retT *ir.Type = expected
	for _, arm := range x.Arms {
		src, st := l.lowerExpr(sc, arm.Source, nil)
		var payloadT *ir.Type
		if rst := l.resolveType(st); rst != nil {
			switch rst.Kind {
			case ir.TypeTicket, ir.TypeChannel:
				payloadT = rst.Elem
			case ir.TypeActorRef:
				payloadT = rst.Reply
			}
		}
		asc := sc.child()
		if arm.BindVar != "" {
			asc.bind(arm.BindVar, payloadT, false, arm.Span)
		}
		var guard *ir.Expr
		if arm.Guard != nil {
			guard, _ = l.lowerExpr(asc, arm.Guard, ir.TBool())
		}
		armExp := retT
		if armExp != nil && l.resolveType(armExp) != nil && l.resolveType(armExp).Kind == ir.TypeNever {
			armExp = nil
		}
		body, bt := l.lowerExpr(asc, arm.Body, armExp)
		if retT == nil || (l.resolveType(retT) != nil && l.resolveType(retT).Kind == ir.TypeNever) {
			retT = bt
		}
		arms = append(arms, ir.SelectArm{
			Name: arm.Name, Source: src, BindVar: arm.BindVar, Guard: guard, Body: body, Span: arm.Span,
		})
	}
	var el *ir.Expr
	if x.Else != nil {
		elExp := retT
		if elExp != nil && l.resolveType(elExp) != nil && l.resolveType(elExp).Kind == ir.TypeNever {
			elExp = nil
		}
		var et *ir.Type
		el, et = l.lowerExpr(sc, x.Else, elExp)
		if retT == nil || (l.resolveType(retT) != nil && l.resolveType(retT).Kind == ir.TypeNever) {
			retT = et
		}
	}
	return &ir.Expr{Kind: ir.ExprSelect, SelectArms: arms, Else: el, Type: retT, Span: x.Span}, retT
}

func (l *lowerer) lowerConcurrent(sc *lowerScope, x *ConcurrentExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	branches := make([]ir.ConcurrentBranch, 0, len(x.Branches))
	branchTypes := make([]*ir.Type, 0, len(x.Branches))
	var brExp *ir.Type
	if x.Kind == ir.ExprRace {
		brExp = expected
	} else if x.Kind == ir.ExprQuorum {
		if rExp := l.resolveType(expected); rExp != nil {
			if rExp.Kind == ir.TypeSeq {
				brExp = rExp.Elem
			} else if rExp.Kind == ir.TypeResult {
				if rOk := l.resolveType(rExp.Elem); rOk != nil && rOk.Kind == ir.TypeSeq {
					brExp = rOk.Elem
				}
			}
		}
	}
	for i, br := range x.Branches {
		curExp := brExp
		if x.Kind == ir.ExprJoin {
			if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeTuple && i < len(rExp.Elems) {
				curExp = rExp.Elems[i]
			} else if rExp != nil && rExp.Kind == ir.TypeSeq {
				curExp = rExp.Elem
			}
		}
		e, et := l.lowerExpr(sc, br.Expr, curExp)
		branches = append(branches, ir.ConcurrentBranch{Name: br.Name, Expr: e, Span: br.Span})
		branchTypes = append(branchTypes, et)
	}
	var resT *ir.Type
	switch x.Kind {
	case ir.ExprRace:
		resT = l.firstNonNeverType(branchTypes)
	case ir.ExprJoin:
		if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeSeq {
			resT = expected
		} else {
			resT = ir.TTuple(branchTypes...)
		}
	case ir.ExprQuorum:
		if expected != nil {
			resT = expected
		} else if elemT := l.firstNonNeverType(branchTypes); elemT != nil {
			resT = ir.TSeq(elemT, x.Quorum, uint64(len(branches)))
		}
	}
	return &ir.Expr{
		Kind: x.Kind, Quorum: x.Quorum, Branches: branches, Type: resT, Span: x.Span,
	}, resT
}

func (l *lowerer) firstNonNeverType(types []*ir.Type) *ir.Type {
	var res *ir.Type
	for _, t := range types {
		if t == nil {
			continue
		}
		if res == nil {
			res = t
		}
		if rt := l.resolveType(t); rt == nil || rt.Kind != ir.TypeNever {
			return t
		}
	}
	return res
}

// --- Lexical free-variable analysis for closure defunctionalization ---

func collectBlockFreeVars(blk *BlockExpr, bound map[string]bool, free map[string]ir.Span) {
	collectBlockFreeVarsDepth(blk, bound, free, 0)
}

func collectBlockFreeVarsDepth(blk *BlockExpr, bound map[string]bool, free map[string]ir.Span, depth int) {
	if blk == nil || depth > maxLowerDepth {
		return
	}
	loc := cloneBoolMap(bound)
	for _, st := range blk.Stmts {
		switch st.Kind {
		case StmtLet:
			collectExprFreeVarsDepth(st.Value, loc, free, depth+1)
			loc[st.Name] = true
		case StmtAssign:
			if !loc[st.Name] {
				recordFree(free, st.Name, st.Span)
			}
			collectExprFreeVarsDepth(st.Value, loc, free, depth+1)
		case StmtReturn, StmtExpr, StmtDeferCompensate:
			collectExprFreeVarsDepth(st.Value, loc, free, depth+1)
		}
	}
	collectExprFreeVarsDepth(blk.Tail, loc, free, depth+1)
}

func collectExprFreeVars(e Expr, bound map[string]bool, free map[string]ir.Span) {
	collectExprFreeVarsDepth(e, bound, free, 0)
}

func collectExprFreeVarsDepth(e Expr, bound map[string]bool, free map[string]ir.Span, depth int) {
	if e == nil || depth > maxLowerDepth {
		return
	}
	collectExprFreeVars := func(sub Expr, b map[string]bool, f map[string]ir.Span) {
		collectExprFreeVarsDepth(sub, b, f, depth+1)
	}
	collectBlockFreeVars := func(blk *BlockExpr, b map[string]bool, f map[string]ir.Span) {
		collectBlockFreeVarsDepth(blk, b, f, depth+1)
	}
	collectPatBoundVars := func(p *Pattern, b map[string]bool) {
		collectPatBoundVarsDepth(p, b, depth+1)
	}
	switch x := e.(type) {
	case *IdentExpr:
		if !bound[x.Name] {
			recordFree(free, x.Name, x.Span)
		}
	case *UnaryExpr:
		collectExprFreeVars(x.Operand, bound, free)
	case *BinaryExpr:
		collectExprFreeVars(x.Left, bound, free)
		collectExprFreeVars(x.Right, bound, free)
	case *CastExpr:
		collectExprFreeVars(x.Value, bound, free)
	case *PropagateExpr:
		collectExprFreeVars(x.Value, bound, free)
	case *FieldExpr:
		collectExprFreeVars(x.Target, bound, free)
	case *TupleIndexExpr:
		collectExprFreeVars(x.Target, bound, free)
	case *TupleLitExpr:
		for _, el := range x.Elems {
			collectExprFreeVars(el, bound, free)
		}
	case *SeqLitExpr:
		for _, el := range x.Elems {
			collectExprFreeVars(el, bound, free)
		}
	case *RecordLitExpr:
		collectExprFreeVars(x.Base, bound, free)
		for _, fl := range x.Fields {
			collectExprFreeVars(fl.Value, bound, free)
		}
	case *CallExpr:
		collectExprFreeVars(x.Callee, bound, free)
		for _, a := range x.Args {
			collectExprFreeVars(a, bound, free)
		}
		for _, na := range x.NamedArgs {
			collectExprFreeVars(na.Value, bound, free)
		}
	case *IfExpr:
		collectExprFreeVars(x.Cond, bound, free)
		collectBlockFreeVars(x.Then, bound, free)
		collectBlockFreeVars(x.Else, bound, free)
	case *MatchExpr:
		collectExprFreeVars(x.Scrutinee, bound, free)
		for _, arm := range x.Arms {
			armBound := cloneBoolMap(bound)
			collectPatBoundVars(arm.Pattern, armBound)
			collectExprFreeVars(arm.Guard, armBound, free)
			collectExprFreeVars(arm.Body, armBound, free)
		}
	case *FoldExpr:
		collectExprFreeVars(x.Target, bound, free)
		collectExprFreeVars(x.Init, bound, free)
		fb := cloneBoolMap(bound)
		if x.AccVar != "" {
			fb[x.AccVar] = true
		}
		if x.ElemVar != "" {
			fb[x.ElemVar] = true
		}
		if x.IndexVar != "" {
			fb[x.IndexVar] = true
		}
		collectBlockFreeVars(x.Step, fb, free)
	case *RepeatExpr:
		rb := cloneBoolMap(bound)
		for _, in := range x.Inits {
			collectExprFreeVars(in.Value, rb, free)
			rb[in.Name] = true
		}
		collectBlockFreeVars(x.Body, rb, free)
	case *BreakExpr:
		collectExprFreeVars(x.Value, bound, free)
	case *ContinueExpr:
		for _, a := range x.Args {
			collectExprFreeVars(a, bound, free)
		}
	case *ClosureExpr:
		cb := cloneBoolMap(bound)
		for _, p := range x.Params {
			cb[p.Name] = true
		}
		collectBlockFreeVars(x.Body, cb, free)
	case *BlockValueExpr:
		collectBlockFreeVars(x.Block, bound, free)
	case *JsonLitExpr:
		collectExprFreeVars(x.Value, bound, free)
		for _, el := range x.Elems {
			collectExprFreeVars(el, bound, free)
		}
		for _, fl := range x.Fields {
			collectExprFreeVars(fl.Value, bound, free)
		}
	case *PerformExpr:
		collectExprFreeVars(x.Arg, bound, free)
	case *CheckpointExpr:
		collectExprFreeVars(x.Value, bound, free)
	case *RestoreExpr:
		collectExprFreeVars(x.Value, bound, free)
	case *ReconcileExpr:
		collectExprFreeVars(x.Ticket, bound, free)
		collectExprFreeVars(x.OpID, bound, free)
	case *SpawnExpr:
		collectExprFreeVars(x.Init, bound, free)
	case *SelectExpr:
		for _, arm := range x.Arms {
			collectExprFreeVars(arm.Source, bound, free)
			ab := cloneBoolMap(bound)
			if arm.BindVar != "" {
				ab[arm.BindVar] = true
			}
			collectExprFreeVars(arm.Guard, ab, free)
			collectExprFreeVars(arm.Body, ab, free)
		}
		collectExprFreeVars(x.Else, bound, free)
	case *ConcurrentExpr:
		for _, br := range x.Branches {
			collectExprFreeVars(br.Expr, bound, free)
		}
	case *DeadlineExpr:
		collectExprFreeVars(x.Duration, bound, free)
		collectBlockFreeVars(x.Body, bound, free)
		collectBlockFreeVars(x.Else, bound, free)
	case *RetryExpr:
		collectBlockFreeVars(x.Body, bound, free)
	case *CompensateExpr:
		collectExprFreeVars(x.CompArg, bound, free)
		collectBlockFreeVars(x.Body, bound, free)
	case *CancelExpr:
		collectExprFreeVars(x.Target, bound, free)
	}
}

func collectPatBoundVars(p *Pattern, bound map[string]bool) {
	collectPatBoundVarsDepth(p, bound, 0)
}

func collectPatBoundVarsDepth(p *Pattern, bound map[string]bool, depth int) {
	if p == nil || depth > maxLowerDepth {
		return
	}
	if p.Kind == ir.PatVar && p.Name != "" {
		bound[p.Name] = true
	}
	for _, s := range p.Sub {
		collectPatBoundVarsDepth(s, bound, depth+1)
	}
	for _, fl := range p.Fields {
		collectPatBoundVarsDepth(fl.Pattern, bound, depth+1)
	}
}

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func recordFree(free map[string]ir.Span, name string, sp ir.Span) {
	if _, exists := free[name]; !exists {
		free[name] = sp
	}
}
