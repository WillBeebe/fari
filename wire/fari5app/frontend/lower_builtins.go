package frontend

import (
	"math"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func addU64Checked(a, b uint64) (uint64, bool) {
	if a > math.MaxUint64-b {
		return 0, false
	}
	return a + b, true
}

func mulU64Checked(a, b uint64) (uint64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxUint64/b {
		return 0, false
	}
	return a * b, true
}

func (l *lowerer) rejectNamedArgs(named []NamedArgExpr, callee string) {
	for _, na := range named {
		l.addErr(ir.ErrType, na.Span, "unexpected named argument %q in call to %s", na.Name, callee)
	}
}

func (l *lowerer) rejectTypeArgs(targs []*TypeExpr, callee string) {
	if len(targs) > 0 {
		l.addErr(ir.ErrType, targs[0].Span, "%s does not accept type arguments", callee)
	}
}

func (l *lowerer) checkArgCount(sc *lowerScope, name string, rawArgs []Expr, want int, sp ir.Span) bool {
	if len(rawArgs) == want {
		return true
	}
	l.addErr(ir.ErrType, sp, "%s expects %d argument(s), got %d", name, want, len(rawArgs))
	for _, a := range rawArgs {
		l.lowerExpr(sc, a, nil)
	}
	return false
}

func parseConstInt64Arg(e Expr) (int64, bool) {
	neg := false
	var il *IntLitExpr
	switch x := e.(type) {
	case *IntLitExpr:
		il = x
	case *UnaryExpr:
		if x.Op == "-" {
			if sub, ok := x.Operand.(*IntLitExpr); ok {
				neg = true
				il = sub
			}
		}
	}
	if il == nil || il.Suffix != "" {
		return 0, false
	}
	clean := strings.ReplaceAll(il.Raw, "_", "")
	if neg {
		clean = "-" + clean
	}
	v, err := strconv.ParseInt(clean, 0, 64)
	return v, err == nil
}

func (l *lowerer) lowerCallExpr(sc *lowerScope, x *CallExpr, expected *ir.Type) (*ir.Expr, *ir.Type) {
	// 1. Method call or qualified Choice.Variant call: `target.method(args...)`
	if fe, ok := x.Callee.(*FieldExpr); ok {
		if id, isID := fe.Target.(*IdentExpr); isID && sc.lookup(id.Name) == nil {
			if td := l.prog.LookupType(id.Name); td != nil && td.Body != nil && td.Body.Kind == ir.TypeChoice {
				l.rejectNamedArgs(x.NamedArgs, id.Name+"."+fe.Field)
				l.rejectTypeArgs(x.TypeArgs, id.Name+"."+fe.Field)
				return l.lowerChoiceCall(sc, id.Name, fe.Field, x.Args, x.Span)
			}
		}
		return l.lowerMethodCall(sc, fe.Target, fe.Field, x.TypeArgs, x.Args, x.NamedArgs, expected, x.Span)
	}

	// 2. Direct identifier callee (builtin, constructor, choice variant, local closure var, or declared fn).
	if id, ok := x.Callee.(*IdentExpr); ok {
		// Local closure variable call takes precedence over global names.
		if b := sc.lookup(id.Name); b != nil {
			l.rejectNamedArgs(x.NamedArgs, id.Name)
			l.rejectTypeArgs(x.TypeArgs, id.Name)
			return l.lowerClosureCall(sc, x.Callee, x.Args, x.Span)
		}
		if e, t, handled := l.lowerBuiltinCall(sc, id.Name, x.TypeArgs, x.Args, x.NamedArgs, expected, x.Span); handled {
			return e, t
		}
		// Unqualified Choice variant constructor.
		if owner, ambig, ok := l.resolveVariantOwner(id.Name, expected); ok {
			l.rejectNamedArgs(x.NamedArgs, id.Name)
			l.rejectTypeArgs(x.TypeArgs, id.Name)
			if ambig {
				l.addErr(ir.ErrType, x.Span, "ambiguous choice variant %q matches multiple choice types (%s); qualify with ChoiceName.%s", id.Name, strings.Join(l.variantOwner[id.Name], ", "), id.Name)
			}
			return l.lowerChoiceCall(sc, owner, id.Name, x.Args, x.Span)
		}
		// User-defined functions take precedence over Million8 built-ins if shadowed.
		if l.prog.LookupFunc(id.Name) == nil {
			if e, t, handled := l.lowerMillion8Builtin(sc, id.Name, x.TypeArgs, x.Args, x.NamedArgs, expected, x.Span); handled {
				return e, t
			}
		}
		// Declared function call.
		l.rejectNamedArgs(x.NamedArgs, id.Name)
		l.rejectTypeArgs(x.TypeArgs, id.Name)
		callee := l.prog.LookupFunc(id.Name)
		args := make([]*ir.Expr, len(x.Args))
		for i, a := range x.Args {
			var pExp *ir.Type
			if callee != nil && i < len(callee.Params) {
				pExp = callee.Params[i].Type
			}
			args[i], _ = l.lowerExpr(sc, a, pExp)
		}
		var retT *ir.Type
		if callee != nil {
			retT = callee.Return
		}
		return &ir.Expr{Kind: ir.ExprCall, Name: id.Name, Args: args, Type: retT, Span: x.Span}, retT
	}

	// 3. General expression callee -> closure call.
	l.rejectNamedArgs(x.NamedArgs, "closure")
	l.rejectTypeArgs(x.TypeArgs, "closure")
	return l.lowerClosureCall(sc, x.Callee, x.Args, x.Span)
}

func (l *lowerer) lowerClosureCall(sc *lowerScope, callee Expr, rawArgs []Expr, sp ir.Span) (*ir.Expr, *ir.Type) {
	tgt, tt := l.lowerExpr(sc, callee, nil)
	rt := l.resolveType(tt)
	args := make([]*ir.Expr, len(rawArgs))
	for i, a := range rawArgs {
		var pExp *ir.Type
		if rt != nil && rt.Kind == ir.TypeClosure && i < len(rt.Params) {
			pExp = rt.Params[i]
		}
		args[i], _ = l.lowerExpr(sc, a, pExp)
	}
	var retT *ir.Type
	if rt != nil && rt.Kind == ir.TypeClosure {
		retT = rt.Return
	}
	return &ir.Expr{Kind: ir.ExprCallClosure, Target: tgt, Args: args, Type: retT, Span: sp}, retT
}

func (l *lowerer) lowerChoiceCall(sc *lowerScope, choiceName, variant string, rawArgs []Expr, sp ir.Span) (*ir.Expr, *ir.Type) {
	var vDecl *ir.VariantDecl
	if td := l.prog.LookupType(choiceName); td != nil && td.Body != nil && td.Body.Kind == ir.TypeChoice {
		for i := range td.Body.Variants {
			if td.Body.Variants[i].Name == variant {
				vDecl = &td.Body.Variants[i]
				break
			}
		}
	}
	args := make([]*ir.Expr, len(rawArgs))
	for i, a := range rawArgs {
		var fExp *ir.Type
		if vDecl != nil && i < len(vDecl.Fields) {
			fExp = vDecl.Fields[i].Type
		}
		args[i], _ = l.lowerExpr(sc, a, fExp)
	}
	ct := ir.TNamed(choiceName)
	return &ir.Expr{Kind: ir.ExprChoice, TypeName: choiceName, Variant: variant, Args: args, Type: ct, Span: sp}, ct
}

func (l *lowerer) lowerMethodCall(sc *lowerScope, rawTarget Expr, method string, targs []*TypeExpr, rawArgs []Expr, named []NamedArgExpr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	tgt, tt := l.lowerExpr(sc, rawTarget, nil)
	rt := l.resolveType(tt)
	if rt == nil {
		l.addErr(ir.ErrType, sp, "cannot resolve method %q on untyped receiver", method)
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
	}

	if !(rt.Kind == ir.TypeSeq && method == "sort") {
		l.rejectNamedArgs(named, "."+method)
	}
	if !(rt.Kind == ir.TypeMillion8 && method == "as_schema") {
		l.rejectTypeArgs(targs, "."+method)
	}
	switch rt.Kind {
	case ir.TypeOption:
		switch method {
		case "is_some":
			l.checkArgCount(sc, "Option.is_some", rawArgs, 0, sp)
			return &ir.Expr{Kind: ir.ExprOptionIsSome, Target: tgt, Type: ir.TBool(), Span: sp}, ir.TBool()
		case "unwrap_or":
			var fb *ir.Expr
			if l.checkArgCount(sc, "Option.unwrap_or", rawArgs, 1, sp) {
				fb, _ = l.lowerExpr(sc, rawArgs[0], rt.Elem)
			}
			return &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: tgt, Value: fb, Type: rt.Elem, Span: sp}, rt.Elem
		}
	case ir.TypeSeq:
		return l.lowerSeqMethod(sc, tgt, rt, method, rawArgs, named, expected, sp)
	case ir.TypeMap:
		return l.lowerMapMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypeSet:
		return l.lowerSetMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypeQueue:
		return l.lowerQueueMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypePQueue:
		return l.lowerPQueueMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypeArena:
		return l.lowerArenaMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypeUtf8:
		return l.lowerStringMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypeBytes:
		return l.lowerBytesMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypeJsonValue:
		return l.lowerJsonMethod(sc, tgt, rt, method, rawArgs, expected, sp)
	case ir.TypeTimestamp, ir.TypeDuration:
		return l.lowerTimeMethod(sc, tgt, rt, method, targs, rawArgs, expected, sp)
	case ir.TypeMillion8, ir.TypeMillionID, ir.TypeBandBin, ir.TypeLevelCode:
		return l.lowerMillion8Method(sc, tgt, rt, method, targs, rawArgs, expected, sp)
	}
	l.addErr(ir.ErrType, sp, "unknown method %q on type %s", method, tt)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerSeqMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, named []NamedArgExpr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "len":
		l.checkArgCount(sc, "Seq.len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "get":
		l.checkArgCount(sc, "Seq.get", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64())
		retT := ir.TOption(rt.Elem)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet, Target: tgt, Args: args, Type: retT, Span: sp}, retT
	case "slice":
		l.checkArgCount(sc, "Seq.slice", rawArgs, 2, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64(), ir.TUInt64())
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSlice, Target: tgt, Args: args, Type: expected, Span: sp}, expected
	case "append":
		l.checkArgCount(sc, "Seq.append", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Elem)
		resT := expected
		if resT == nil {
			mn, ok1 := addU64Checked(rt.Min, 1)
			mx, ok2 := addU64Checked(rt.Max, 1)
			if ok1 && ok2 {
				resT = ir.TSeq(rt.Elem, mn, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "concat":
		l.checkArgCount(sc, "Seq.concat", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil && len(args) == 1 && args[0].Type != nil {
			if ra := l.resolveType(args[0].Type); ra != nil && ra.Kind == ir.TypeSeq {
				mn, ok1 := addU64Checked(rt.Min, ra.Min)
				mx, ok2 := addU64Checked(rt.Max, ra.Max)
				if ok1 && ok2 {
					resT = ir.TSeq(rt.Elem, mn, mx)
				}
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqConcat, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "reverse":
		l.checkArgCount(sc, "Seq.reverse", rawArgs, 0, sp)
		retT := ir.TSeq(rt.Elem, rt.Min, rt.Max)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqReverse, Target: tgt, Type: retT, Span: sp}, retT
	case "tile":
		if elem := l.resolveType(rt.Elem); elem != nil && elem.Kind == ir.TypeMillion8 {
			return l.lowerMillion8TileArgs(sc, tgt, rawArgs, sp)
		}
	case "distinct":
		l.checkArgCount(sc, "Seq.distinct", rawArgs, 0, sp)
		minOut := uint64(0)
		if rt.Min > 0 {
			minOut = 1
		}
		retT := ir.TSeq(rt.Elem, minOut, rt.Max)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: tgt, Type: retT, Span: sp}, retT
	case "zip":
		l.checkArgCount(sc, "Seq.zip", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		var retT *ir.Type
		if len(args) == 1 && args[0].Type != nil {
			if ra := l.resolveType(args[0].Type); ra != nil && ra.Kind == ir.TypeSeq {
				mn, mx := rt.Min, rt.Max
				if ra.Min < mn {
					mn = ra.Min
				}
				if ra.Max < mx {
					mx = ra.Max
				}
				retT = ir.TSeq(ir.TTuple(rt.Elem, ra.Elem), mn, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqZip, Target: tgt, Args: args, Type: retT, Span: sp}, retT
	case "map", "filter", "partition":
		var op ir.CollOp
		switch method {
		case "map":
			op = ir.CollSeqMap
		case "filter":
			op = ir.CollSeqFilter
		case "partition":
			op = ir.CollSeqPartition
		}
		e := &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: op, Target: tgt, Span: sp}
		var outElem *ir.Type
		if l.checkArgCount(sc, "Seq."+method, rawArgs, 1, sp) {
			if id, isID := rawArgs[0].(*IdentExpr); isID && sc.lookup(id.Name) == nil && l.prog.LookupFunc(id.Name) != nil {
				e.Name = id.Name
				outElem = l.prog.LookupFunc(id.Name).Return
			} else {
				cl, ct := l.lowerExpr(sc, rawArgs[0], nil)
				e.Closure = cl
				if rct := l.resolveType(ct); rct != nil && rct.Kind == ir.TypeClosure {
					outElem = rct.Return
				}
			}
		}
		var retT *ir.Type
		switch op {
		case ir.CollSeqMap:
			if outElem != nil {
				retT = ir.TSeq(outElem, rt.Min, rt.Max)
			}
		case ir.CollSeqFilter:
			retT = ir.TSeq(rt.Elem, 0, rt.Max)
		case ir.CollSeqPartition:
			retT = ir.TTuple(ir.TSeq(rt.Elem, 0, rt.Max), ir.TSeq(rt.Elem, 0, rt.Max))
		}
		e.Type = retT
		return e, retT
	case "sort":
		e := &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: tgt, SortOrder: ir.OrderAsc, Type: ir.TSeq(rt.Elem, rt.Min, rt.Max), Span: sp}
		for _, a := range rawArgs {
			if id, isID := a.(*IdentExpr); isID {
				if id.Name == "asc" || id.Name == "desc" {
					e.SortOrder = ir.SortOrder(id.Name)
					continue
				}
				if sc.lookup(id.Name) == nil && l.prog.LookupFunc(id.Name) != nil {
					if e.Name != "" || e.Closure != nil {
						l.addErr(ir.ErrType, a.ExprSpan(), "seq_sort received duplicate comparator argument")
					}
					e.Name = id.Name
					continue
				}
			}
			cl, _ := l.lowerExpr(sc, a, nil)
			if e.Name != "" || e.Closure != nil {
				l.addErr(ir.ErrType, a.ExprSpan(), "seq_sort received duplicate comparator argument")
			}
			e.Closure = cl
		}
		for _, na := range named {
			switch na.Name {
			case "order":
				if id, ok := na.Value.(*IdentExpr); ok {
					e.SortOrder = ir.SortOrder(id.Name)
				} else {
					l.addErr(ir.ErrType, na.Span, "seq_sort order expects asc or desc identifier")
				}
			case "key", "key_fn":
				if e.KeyFn != nil {
					l.addErr(ir.ErrType, na.Span, "seq_sort received duplicate key argument")
				}
				kf, _ := l.lowerExpr(sc, na.Value, nil)
				e.KeyFn = kf
			case "by":
				if e.Name != "" || e.Closure != nil {
					l.addErr(ir.ErrType, na.Span, "seq_sort received duplicate comparator argument")
				}
				if id, isID := na.Value.(*IdentExpr); isID && sc.lookup(id.Name) == nil && l.prog.LookupFunc(id.Name) != nil {
					e.Name = id.Name
				} else {
					cl, _ := l.lowerExpr(sc, na.Value, nil)
					e.Closure = cl
				}
			default:
				l.addErr(ir.ErrType, na.Span, "unknown named argument %q in seq_sort", na.Name)
			}
		}
		return e, e.Type
	}
	l.addErr(ir.ErrType, sp, "unknown Seq method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerMapMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "len":
		l.checkArgCount(sc, "Map.len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "has":
		l.checkArgCount(sc, "Map.has", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Key)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapHas, Target: tgt, Args: args, Type: ir.TBool(), Span: sp}, ir.TBool()
	case "get":
		l.checkArgCount(sc, "Map.get", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Key)
		retT := ir.TOption(rt.Elem)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapGet, Target: tgt, Args: args, Type: retT, Span: sp}, retT
	case "put":
		l.checkArgCount(sc, "Map.put", rawArgs, 2, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Key, rt.Elem)
		resT := expected
		if resT == nil {
			if mx, ok := addU64Checked(rt.Max, 1); ok {
				resT = ir.TMap(rt.Key, rt.Elem, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "delete":
		l.checkArgCount(sc, "Map.delete", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Key)
		retT := ir.TMap(rt.Key, rt.Elem, rt.Max)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapDelete, Target: tgt, Args: args, Type: retT, Span: sp}, retT
	case "keys":
		l.checkArgCount(sc, "Map.keys", rawArgs, 0, sp)
		retT := ir.TSeq(rt.Key, 0, rt.Max)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapKeys, Target: tgt, Type: retT, Span: sp}, retT
	case "entries":
		l.checkArgCount(sc, "Map.entries", rawArgs, 0, sp)
		retT := ir.TSeq(ir.TTuple(rt.Key, rt.Elem), 0, rt.Max)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapEntries, Target: tgt, Type: retT, Span: sp}, retT
	}
	l.addErr(ir.ErrType, sp, "unknown Map method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerSetMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "len":
		l.checkArgCount(sc, "Set.len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "has":
		l.checkArgCount(sc, "Set.has", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Elem)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetHas, Target: tgt, Args: args, Type: ir.TBool(), Span: sp}, ir.TBool()
	case "add":
		l.checkArgCount(sc, "Set.add", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Elem)
		resT := expected
		if resT == nil {
			if mx, ok := addU64Checked(rt.Max, 1); ok {
				resT = ir.TSet(rt.Elem, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "remove":
		l.checkArgCount(sc, "Set.remove", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Elem)
		retT := ir.TSet(rt.Elem, rt.Max)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetRemove, Target: tgt, Args: args, Type: retT, Span: sp}, retT
	case "union":
		l.checkArgCount(sc, "Set.union", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil && len(args) == 1 && args[0].Type != nil {
			if ra := l.resolveType(args[0].Type); ra != nil && ra.Kind == ir.TypeSet {
				if mx, ok := addU64Checked(rt.Max, ra.Max); ok {
					resT = ir.TSet(rt.Elem, mx)
				}
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetUnion, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "intersect":
		l.checkArgCount(sc, "Set.intersect", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil && len(args) == 1 && args[0].Type != nil {
			if ra := l.resolveType(args[0].Type); ra != nil && ra.Kind == ir.TypeSet {
				mx := rt.Max
				if ra.Max < mx {
					mx = ra.Max
				}
				resT = ir.TSet(rt.Elem, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetIntersect, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "diff":
		l.checkArgCount(sc, "Set.diff", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil {
			resT = ir.TSet(rt.Elem, rt.Max)
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetDiff, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "items":
		l.checkArgCount(sc, "Set.items", rawArgs, 0, sp)
		retT := ir.TSeq(rt.Elem, 0, rt.Max)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetItems, Target: tgt, Type: retT, Span: sp}, retT
	}
	l.addErr(ir.ErrType, sp, "unknown Set method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerQueueMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "len":
		l.checkArgCount(sc, "Queue.len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "push":
		l.checkArgCount(sc, "Queue.push", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Elem)
		resT := expected
		if resT == nil {
			if mx, ok := addU64Checked(rt.Max, 1); ok {
				resT = ir.TQueue(rt.Elem, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "peek":
		l.checkArgCount(sc, "Queue.peek", rawArgs, 0, sp)
		retT := ir.TOption(rt.Elem)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePeek, Target: tgt, Type: retT, Span: sp}, retT
	case "pop":
		l.checkArgCount(sc, "Queue.pop", rawArgs, 0, sp)
		resT := expected
		if resT == nil {
			resT = ir.TTuple(ir.TOption(rt.Elem), ir.TQueue(rt.Elem, rt.Max))
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePop, Target: tgt, Type: resT, Span: sp}, resT
	}
	l.addErr(ir.ErrType, sp, "unknown Queue method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerPQueueMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "len":
		l.checkArgCount(sc, "PQueue.len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "push":
		want := 2
		if rt.Priority == nil {
			want = 1
		}
		l.checkArgCount(sc, "PQueue.push", rawArgs, want, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Elem, rt.Priority)
		resT := expected
		if resT == nil {
			if mx, ok := addU64Checked(rt.Max, 1); ok {
				resT = ir.TPQueue(rt.Elem, rt.Priority, rt.Order, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "peek":
		l.checkArgCount(sc, "PQueue.peek", rawArgs, 0, sp)
		resT := expected
		if resT == nil {
			resT = ir.TOption(rt.Elem)
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePeek, Target: tgt, Type: resT, Span: sp}, resT
	case "pop":
		l.checkArgCount(sc, "PQueue.pop", rawArgs, 0, sp)
		resT := expected
		if resT == nil {
			resT = ir.TTuple(ir.TOption(rt.Elem), ir.TPQueue(rt.Elem, rt.Priority, rt.Order, rt.Max))
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: tgt, Type: resT, Span: sp}, resT
	}
	l.addErr(ir.ErrType, sp, "unknown PQueue method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerArenaMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "len":
		l.checkArgCount(sc, "Arena.len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "alloc":
		l.checkArgCount(sc, "Arena.alloc", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, rt.Elem)
		resT := expected
		if resT == nil {
			resT = ir.TResult(ir.TRef(rt.Name, rt.Elem), ir.TUnit())
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaAlloc, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "get":
		l.checkArgCount(sc, "Arena.get", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TRef(rt.Name, rt.Elem))
		retT := ir.TOption(rt.Elem)
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaGet, Target: tgt, Args: args, Type: retT, Span: sp}, retT
	case "set":
		l.checkArgCount(sc, "Arena.set", rawArgs, 2, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TRef(rt.Name, rt.Elem), rt.Elem)
		resT := expected
		if resT == nil {
			resT = ir.TResult(rt, ir.TUnit())
		}
		return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaSet, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	}
	l.addErr(ir.ErrType, sp, "unknown Arena method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerStringMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "byte_len":
		l.checkArgCount(sc, "Utf8.byte_len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "scalar_len":
		l.checkArgCount(sc, "Utf8.scalar_len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrScalarLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "byte_at":
		l.checkArgCount(sc, "Utf8.byte_at", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64())
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteAt, Target: tgt, Args: args, Type: ir.TOption(ir.TUInt8()), Span: sp}, ir.TOption(ir.TUInt8())
	case "scalar_at":
		l.checkArgCount(sc, "Utf8.scalar_at", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64())
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrScalarAt, Target: tgt, Args: args, Type: ir.TOption(ir.TUInt32()), Span: sp}, ir.TOption(ir.TUInt32())
	case "byte_slice":
		l.checkArgCount(sc, "Utf8.byte_slice", rawArgs, 2, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64(), ir.TUInt64())
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteSlice, Target: tgt, Args: args, Type: expected, Span: sp}, expected
	case "scalar_slice":
		l.checkArgCount(sc, "Utf8.scalar_slice", rawArgs, 2, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64(), ir.TUInt64())
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice, Target: tgt, Args: args, Type: expected, Span: sp}, expected
	case "trim":
		l.checkArgCount(sc, "Utf8.trim", rawArgs, 0, sp)
		retT := ir.TUtf8(0, rt.Max)
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrTrim, Target: tgt, Type: retT, Span: sp}, retT
	case "to_bytes":
		l.checkArgCount(sc, "Utf8.to_bytes", rawArgs, 0, sp)
		retT := ir.TBytes(rt.Min, rt.Max)
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrToBytes, Target: tgt, Type: retT, Span: sp}, retT
	case "contains", "starts_with", "ends_with", "eq":
		l.checkArgCount(sc, "Utf8."+method, rawArgs, 1, sp)
		op := ir.StringOp(method)
		args := l.lowerArgs(sc, rawArgs, nil)
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: op, Target: tgt, Args: args, Type: ir.TBool(), Span: sp}, ir.TBool()
	case "split":
		l.checkArgCount(sc, "Utf8.split", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil {
			if mx, ok := addU64Checked(rt.Max, 1); ok {
				resT = ir.TSeq(ir.TUtf8(0, rt.Max), 0, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrSplit, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "concat":
		l.checkArgCount(sc, "Utf8.concat", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil && len(args) == 1 && args[0].Type != nil {
			if rb := l.resolveType(args[0].Type); rb != nil && rb.Kind == ir.TypeUtf8 {
				mn, ok1 := addU64Checked(rt.Min, rb.Min)
				mx, ok2 := addU64Checked(rt.Max, rb.Max)
				if ok1 && ok2 {
					resT = ir.TUtf8(mn, mx)
				}
			}
		}
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrConcat, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	}
	l.addErr(ir.ErrType, sp, "unknown Utf8 method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerBytesMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "len":
		l.checkArgCount(sc, "Bytes.len", rawArgs, 0, sp)
		return &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesLen, Target: tgt, Type: ir.TUInt64(), Span: sp}, ir.TUInt64()
	case "at":
		l.checkArgCount(sc, "Bytes.at", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64())
		return &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesAt, Target: tgt, Args: args, Type: ir.TOption(ir.TUInt8()), Span: sp}, ir.TOption(ir.TUInt8())
	case "eq":
		l.checkArgCount(sc, "Bytes.eq", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		return &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesEq, Target: tgt, Args: args, Type: ir.TBool(), Span: sp}, ir.TBool()
	case "slice":
		l.checkArgCount(sc, "Bytes.slice", rawArgs, 2, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TUInt64(), ir.TUInt64())
		return &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesSlice, Target: tgt, Args: args, Type: expected, Span: sp}, expected
	case "concat":
		l.checkArgCount(sc, "Bytes.concat", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil && len(args) == 1 && args[0].Type != nil {
			if rb := l.resolveType(args[0].Type); rb != nil && rb.Kind == ir.TypeBytes {
				mn, ok1 := addU64Checked(rt.Min, rb.Min)
				mx, ok2 := addU64Checked(rt.Max, rb.Max)
				if ok1 && ok2 {
					resT = ir.TBytes(mn, mx)
				}
			}
		}
		return &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesConcat, Target: tgt, Args: args, Type: resT, Span: sp}, resT
	case "hex_encode":
		l.checkArgCount(sc, "Bytes.hex_encode", rawArgs, 0, sp)
		resT := expected
		if resT == nil {
			mn, ok1 := mulU64Checked(rt.Min, 2)
			mx, ok2 := mulU64Checked(rt.Max, 2)
			if ok1 && ok2 {
				resT = ir.TUtf8(mn, mx)
			}
		}
		return &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexEncode, Target: tgt, Type: resT, Span: sp}, resT
	}
	l.addErr(ir.ErrType, sp, "unknown Bytes method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerJsonMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	switch method {
	case "presence_of", "get_field":
		op := ir.JsonPresenceOf
		if method == "get_field" {
			op = ir.JsonGetField
		}
		e := &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: op, Target: tgt, Type: expected, Span: sp}
		if len(rawArgs) != 1 {
			l.addErr(ir.ErrType, sp, "JsonValue.%s expects 1 argument, got %d", method, len(rawArgs))
			for _, a := range rawArgs {
				l.lowerExpr(sc, a, nil)
			}
		} else if sl, ok := rawArgs[0].(*StringLitExpr); ok {
			e.Field = sl.Value
		} else {
			a, _ := l.lowerExpr(sc, rawArgs[0], nil)
			e.Args = []*ir.Expr{a}
		}
		if e.Type == nil {
			e.Type = ir.TJsonPresence(ir.TJsonValue(rt.MaxDepth, rt.Max))
		}
		return e, e.Type
	}
	l.addErr(ir.ErrType, sp, "unknown JsonValue method %q", method)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerTimeMethod(sc *lowerScope, tgt *ir.Expr, rt *ir.Type, method string, targs []*TypeExpr, rawArgs []Expr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type) {
	if rt.Kind == ir.TypeTimestamp {
		switch method {
		case "unix_millis":
			l.checkArgCount(sc, "Timestamp.unix_millis", rawArgs, 0, sp)
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeUnixMillis, Target: tgt, Type: ir.TInt64(), Span: sp}, ir.TInt64()
		case "add":
			l.checkArgCount(sc, "Timestamp.add", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, ir.TDuration(rt.Unit))
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeAdd, Target: tgt, Args: args, Type: ir.TTimestamp(rt.Unit), Span: sp}, ir.TTimestamp(rt.Unit)
		case "sub":
			l.checkArgCount(sc, "Timestamp.sub", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, nil)
			resT := ir.TDuration(rt.Unit)
			if len(args) == 1 && args[0].Type != nil && l.resolveType(args[0].Type).Kind == ir.TypeDuration {
				resT = ir.TTimestamp(rt.Unit)
			}
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeSub, Target: tgt, Args: args, Type: resT, Span: sp}, resT
		case "diff":
			l.checkArgCount(sc, "Timestamp.diff", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, ir.TTimestamp(rt.Unit))
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeDiff, Target: tgt, Args: args, Type: ir.TDuration(rt.Unit), Span: sp}, ir.TDuration(rt.Unit)
		case "compare":
			l.checkArgCount(sc, "Timestamp.compare", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, ir.TTimestamp(rt.Unit))
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeCompare, Target: tgt, Args: args, Type: ir.TInt8(), Span: sp}, ir.TInt8()
		}
	} else {
		switch method {
		case "add":
			l.checkArgCount(sc, "Duration.add", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, ir.TDuration(rt.Unit))
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationAdd, Target: tgt, Args: args, Type: ir.TDuration(rt.Unit), Span: sp}, ir.TDuration(rt.Unit)
		case "sub":
			l.checkArgCount(sc, "Duration.sub", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, ir.TDuration(rt.Unit))
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationSub, Target: tgt, Args: args, Type: ir.TDuration(rt.Unit), Span: sp}, ir.TDuration(rt.Unit)
		case "mul":
			l.checkArgCount(sc, "Duration.mul", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, ir.TInt64())
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationMul, Target: tgt, Args: args, Type: ir.TDuration(rt.Unit), Span: sp}, ir.TDuration(rt.Unit)
		case "div":
			l.checkArgCount(sc, "Duration.div", rawArgs, 1, sp)
			args := l.lowerArgs(sc, rawArgs, nil)
			resT := ir.TDuration(rt.Unit)
			if len(args) == 1 && args[0].Type != nil && l.resolveType(args[0].Type).Kind == ir.TypeDuration {
				resT = ir.TInt64()
			}
			return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationDiv, Target: tgt, Args: args, Type: resT, Span: sp}, resT
		}
	}
	l.addErr(ir.ErrType, sp, "unknown time method %q on %s", method, rt)
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil
}

func (l *lowerer) lowerArgs(sc *lowerScope, raw []Expr, expected ...*ir.Type) []*ir.Expr {
	out := make([]*ir.Expr, len(raw))
	for i, a := range raw {
		var exp *ir.Type
		if i < len(expected) {
			exp = expected[i]
		}
		out[i], _ = l.lowerExpr(sc, a, exp)
	}
	return out
}

func (l *lowerer) lowerBuiltinCall(sc *lowerScope, name string, targs []*TypeExpr, rawArgs []Expr, named []NamedArgExpr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type, bool) {
	// Free-function aliases forwarding to receiver methods (e.g. seq_concat(a, b) -> a.concat(b)).
	if method, ok := freeMethodAliases[name]; ok {
		if len(rawArgs) < 1 {
			l.addErr(ir.ErrType, sp, "%s requires a receiver argument", name)
			return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Span: sp}, nil, true
		}
		e, t := l.lowerMethodCall(sc, rawArgs[0], method, targs, rawArgs[1:], named, expected, sp)
		return e, t, true
	}
	switch name {
	case "regex_match", "regex_find", "regex_capture", "regex_replace":
		l.rejectTypeArgs(targs, name)
		return l.lowerRegexBuiltin(sc, ir.RegexOp(name), rawArgs, named, expected, sp)
	}
	switch name {
	case "fold_continue", "fold_break", "move", "copy", "drop",
		"Some", "None", "is_some", "unwrap_or", "Ok", "Err",
		"abs", "is_nan", "is_inf", "fixed", "timestamp", "duration",
		"map_new", "set_new", "queue_new", "pqueue_new", "arena_new",
		"from_bytes", "str_join", "hex_decode", "json_encode", "json_decode",
		"from_unix_millis", "duration_from_unit", "send", "ask":
		l.rejectNamedArgs(named, name)
	}
	switch name {
	case "fold_continue", "fold_break", "move", "copy", "drop",
		"Some", "is_some", "unwrap_or", "Ok", "Err",
		"abs", "is_nan", "is_inf", "fixed", "timestamp", "duration",
		"from_bytes", "str_join", "hex_decode", "json_encode",
		"from_unix_millis", "send", "ask":
		l.rejectTypeArgs(targs, name)
	}
	switch name {
	case "fold_continue":
		var v *ir.Expr
		var vt *ir.Type
		if l.checkArgCount(sc, "fold_continue", rawArgs, 1, sp) {
			v, vt = l.lowerExpr(sc, rawArgs[0], sc.foldAccType)
		}
		return &ir.Expr{Kind: ir.ExprFoldContinue, Value: v, Type: vt, Span: sp}, vt, true
	case "fold_break":
		var v *ir.Expr
		var vt *ir.Type
		if l.checkArgCount(sc, "fold_break", rawArgs, 1, sp) {
			v, vt = l.lowerExpr(sc, rawArgs[0], sc.foldAccType)
		}
		return &ir.Expr{Kind: ir.ExprFoldBreak, Value: v, Type: vt, Span: sp}, vt, true
	case "move", "copy", "drop":
		k := ir.ExprMove
		if name == "copy" {
			k = ir.ExprCopy
		} else if name == "drop" {
			k = ir.ExprDrop
		}
		var vName string
		var vt *ir.Type = ir.TUnit()
		if len(rawArgs) != 1 {
			l.addErr(ir.ErrType, sp, "%s expects 1 identifier argument, got %d", name, len(rawArgs))
			for _, a := range rawArgs {
				l.lowerExpr(sc, a, nil)
			}
		} else if id, ok := rawArgs[0].(*IdentExpr); !ok {
			l.addErr(ir.ErrType, rawArgs[0].ExprSpan(), "%s expects variable identifier argument", name)
			l.lowerExpr(sc, rawArgs[0], nil)
		} else {
			vName = id.Name
			if b := sc.lookup(vName); b != nil && k != ir.ExprDrop {
				vt = b.typ
			}
		}
		return &ir.Expr{Kind: k, Name: vName, Type: vt, Span: sp}, vt, true
	case "Some":
		var elExp *ir.Type
		if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeOption {
			elExp = rExp.Elem
		}
		var v *ir.Expr
		var vt *ir.Type
		if l.checkArgCount(sc, "Some", rawArgs, 1, sp) {
			v, vt = l.lowerExpr(sc, rawArgs[0], elExp)
		}
		optT := ir.TOption(vt)
		return &ir.Expr{Kind: ir.ExprOptionSome, Value: v, Type: optT, Span: sp}, optT, true
	case "None":
		if len(targs) > 1 {
			l.addErr(ir.ErrType, targs[1].Span, "None accepts at most 1 type argument")
		}
		l.checkArgCount(sc, "None", rawArgs, 0, sp)
		var optT *ir.Type = expected
		if len(targs) == 1 {
			optT = ir.TOption(l.lowerType(targs[0], nil))
		}
		return &ir.Expr{Kind: ir.ExprOptionNone, Type: optT, Span: sp}, optT, true
	case "is_some":
		var tgt *ir.Expr
		if l.checkArgCount(sc, "is_some", rawArgs, 1, sp) {
			tgt, _ = l.lowerExpr(sc, rawArgs[0], nil)
		}
		return &ir.Expr{Kind: ir.ExprOptionIsSome, Target: tgt, Type: ir.TBool(), Span: sp}, ir.TBool(), true
	case "unwrap_or":
		var tgt, fb *ir.Expr
		var elT *ir.Type
		if l.checkArgCount(sc, "unwrap_or", rawArgs, 2, sp) {
			var tt *ir.Type
			tgt, tt = l.lowerExpr(sc, rawArgs[0], nil)
			if rtt := l.resolveType(tt); rtt != nil && rtt.Kind == ir.TypeOption {
				elT = rtt.Elem
			}
			fb, _ = l.lowerExpr(sc, rawArgs[1], elT)
		}
		return &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: tgt, Value: fb, Type: elT, Span: sp}, elT, true
	case "Ok", "Err":
		isOk := name == "Ok"
		k := ir.ExprResultErr
		if isOk {
			k = ir.ExprResultOk
		}
		var payloadExp *ir.Type
		if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeResult {
			if isOk {
				payloadExp = rExp.Elem
			} else {
				payloadExp = rExp.Err
			}
		}
		var v *ir.Expr
		var vt *ir.Type
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			v, vt = l.lowerExpr(sc, rawArgs[0], payloadExp)
		}
		resT := expected
		if rExp := l.resolveType(expected); rExp == nil || rExp.Kind != ir.TypeResult {
			if isOk {
				resT = ir.TResult(vt, ir.TUnit())
			} else {
				resT = ir.TResult(ir.TUnit(), vt)
			}
		}
		return &ir.Expr{Kind: k, Value: v, Type: resT, Span: sp}, resT, true
	case "abs", "is_nan", "is_inf":
		uop := ir.OpAbs
		if name == "is_nan" {
			uop = ir.OpFloatIsNaN
		} else if name == "is_inf" {
			uop = ir.OpFloatIsInf
		}
		var v *ir.Expr
		var vt *ir.Type
		if l.checkArgCount(sc, name, rawArgs, 1, sp) {
			v, vt = l.lowerExpr(sc, rawArgs[0], expected)
		}
		retT := vt
		if uop != ir.OpAbs {
			retT = ir.TBool()
		}
		return &ir.Expr{Kind: ir.ExprUnary, UnaryOp: uop, Value: v, Type: retT, Span: sp}, retT, true
	case "fixed":
		var raw int64
		var scVal uint8
		if len(rawArgs) != 2 {
			l.addErr(ir.ErrType, sp, "fixed expects 2 arguments (mantissa, scale), got %d", len(rawArgs))
		} else {
			var ok bool
			if raw, ok = parseConstInt64Arg(rawArgs[0]); !ok {
				l.addErr(ir.ErrType, rawArgs[0].ExprSpan(), "fixed mantissa must be an unsuffixed int64 literal")
			}
			if il, isInt := rawArgs[1].(*IntLitExpr); !isInt || il.Suffix != "" {
				l.addErr(ir.ErrType, rawArgs[1].ExprSpan(), "fixed scale must be an unsigned integer literal")
			} else if v, err := strconv.ParseUint(strings.ReplaceAll(il.Raw, "_", ""), 0, 8); err != nil {
				l.addErr(ir.ErrBound, rawArgs[1].ExprSpan(), "fixed scale out of uint8 range: %v", err)
			} else {
				scVal = uint8(v)
			}
		}
		ft := ir.TFixed(scVal, 0, ir.RoundHalfEven)
		if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeFixed {
			ft = expected
		}
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: raw, Scale: scVal, Type: ft, Span: sp}, ft, true
	case "timestamp", "duration":
		var val int64
		unit := ir.TimeMS
		if len(rawArgs) != 2 {
			l.addErr(ir.ErrType, sp, "%s expects 2 arguments (value, unit), got %d", name, len(rawArgs))
		} else {
			var ok bool
			if val, ok = parseConstInt64Arg(rawArgs[0]); !ok {
				l.addErr(ir.ErrType, rawArgs[0].ExprSpan(), "%s value must be an unsuffixed int64 literal", name)
			}
			if id, isID := rawArgs[1].(*IdentExpr); !isID || !ir.TimeUnit(id.Name).Valid() {
				l.addErr(ir.ErrUnit, rawArgs[1].ExprSpan(), "%s unit must be ns, us, ms, or s", name)
			} else {
				unit = ir.TimeUnit(id.Name)
			}
		}
		if name == "timestamp" {
			tt := ir.TTimestamp(unit)
			return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstTimestamp, IntVal: val, TimeUnit: unit, Type: tt, Span: sp}, tt, true
		}
		dt := ir.TDuration(unit)
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: val, TimeUnit: unit, Type: dt, Span: sp}, dt, true
	case "map_new", "set_new", "queue_new", "pqueue_new", "arena_new":
		if len(rawArgs) > 0 {
			l.addErr(ir.ErrType, sp, "collection constructor %s expects 0 arguments, got %d", name, len(rawArgs))
			for _, a := range rawArgs {
				l.lowerExpr(sc, a, nil)
			}
		}
		return l.lowerCollCtor(name, targs, expected, sp)
	case "from_bytes":
		l.checkArgCount(sc, "from_bytes", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil && len(args) == 1 && args[0].Type != nil {
			if rb := l.resolveType(args[0].Type); rb != nil && rb.Kind == ir.TypeBytes {
				resT = ir.TResult(ir.TUtf8(rb.Min, rb.Max), ir.TUnit())
			}
		}
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrFromBytes, Args: args, Type: resT, Span: sp}, resT, true
	case "str_join":
		l.checkArgCount(sc, "str_join", rawArgs, 2, sp)
		args := l.lowerArgs(sc, rawArgs, nil, nil)
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrJoin, Args: args, Type: expected, Span: sp}, expected, true
	case "hex_decode":
		l.checkArgCount(sc, "hex_decode", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil && len(args) == 1 && args[0].Type != nil {
			if rs := l.resolveType(args[0].Type); rs != nil && rs.Kind == ir.TypeUtf8 {
				mb := rs.Max / 2
				if mb == 0 {
					mb = 1
				}
				resT = ir.TResult(ir.TBytes(0, mb), ir.TUnit())
			}
		}
		return &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexDecode, Args: args, Type: resT, Span: sp}, resT, true
	case "json_encode":
		l.checkArgCount(sc, "json_encode", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if resT == nil {
			resT = ir.TResult(ir.TUtf8(0, 4096), ir.TUnit())
		}
		var val *ir.Expr
		if len(args) == 1 {
			val = args[0]
		}
		return &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: val, Type: resT, Span: sp}, resT, true
	case "json_decode":
		if len(targs) > 2 {
			l.addErr(ir.ErrType, targs[2].Span, "json_decode accepts at most 2 type arguments")
		}
		l.checkArgCount(sc, "json_decode", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, nil)
		resT := expected
		if len(targs) == 2 {
			resT = ir.TResult(l.lowerType(targs[0], nil), l.lowerType(targs[1], nil))
		} else if len(targs) == 1 {
			resT = ir.TResult(l.lowerType(targs[0], nil), ir.TUnit())
		}
		var val *ir.Expr
		if len(args) == 1 {
			val = args[0]
		}
		return &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: val, Type: resT, Span: sp}, resT, true
	case "from_unix_millis":
		l.checkArgCount(sc, "from_unix_millis", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TInt64())
		unit := ir.TimeMS
		if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeTimestamp {
			unit = rExp.Unit
		}
		return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeFromUnixMS, TimeUnit: unit, Args: args, Type: ir.TTimestamp(unit), Span: sp}, ir.TTimestamp(unit), true
	case "duration_from_unit":
		if len(targs) > 1 {
			l.addErr(ir.ErrType, targs[1].Span, "duration_from_unit accepts at most 1 time unit type argument")
		}
		l.checkArgCount(sc, "duration_from_unit", rawArgs, 1, sp)
		args := l.lowerArgs(sc, rawArgs, ir.TInt64())
		unit := ir.TimeMS
		if len(targs) == 1 && len(targs[0].Labels) == 1 {
			unit = ir.TimeUnit(targs[0].Labels[0])
		} else if len(targs) == 1 && targs[0].Name != "" {
			unit = ir.TimeUnit(targs[0].Name)
		} else if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeDuration {
			unit = rExp.Unit
		}
		return &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationFromUnit, TimeUnit: unit, Args: args, Type: ir.TDuration(unit), Span: sp}, ir.TDuration(unit), true
	case "send", "ask":
		var tgt, msg *ir.Expr
		var tt *ir.Type
		if l.checkArgCount(sc, name, rawArgs, 2, sp) {
			tgt, tt = l.lowerExpr(sc, rawArgs[0], nil)
		}
		rtt := l.resolveType(tt)
		var msgExp, retT *ir.Type
		if name == "send" {
			retT = ir.TUnit()
			if rtt != nil && rtt.Kind == ir.TypeActorRef {
				msgExp = rtt.Msg
			} else if rtt != nil && rtt.Kind == ir.TypeChannel {
				msgExp = rtt.Elem
			}
			if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeResult {
				retT = expected
			}
		} else {
			if rtt != nil && rtt.Kind == ir.TypeActorRef {
				msgExp = rtt.Msg
				retT = rtt.Reply
			}
			if rExp := l.resolveType(expected); rExp != nil && rExp.Kind == ir.TypeResult {
				retT = expected
			}
		}
		if len(rawArgs) == 2 {
			msg, _ = l.lowerExpr(sc, rawArgs[1], msgExp)
		}
		ek := ir.ExprSend
		if name == "ask" {
			ek = ir.ExprAsk
		}
		return &ir.Expr{Kind: ek, Target: tgt, Value: msg, Type: retT, Span: sp}, retT, true
	}
	return nil, nil, false
}

var freeMethodAliases = map[string]string{
	"seq_len": "len", "seq_get": "get", "seq_slice": "slice", "seq_append": "append",
	"seq_concat": "concat", "seq_reverse": "reverse", "seq_distinct": "distinct",
	"seq_sort": "sort", "seq_map": "map", "seq_filter": "filter",
	"seq_partition": "partition", "seq_zip": "zip",
	"map_len": "len", "map_has": "has", "map_get": "get", "map_put": "put",
	"map_delete": "delete", "map_keys": "keys", "map_entries": "entries",
	"set_len": "len", "set_has": "has", "set_add": "add", "set_remove": "remove",
	"set_union": "union", "set_intersect": "intersect", "set_diff": "diff", "set_items": "items",
	"queue_len": "len", "queue_push": "push", "queue_peek": "peek", "queue_pop": "pop",
	"pqueue_len": "len", "pqueue_push": "push", "pqueue_peek": "peek", "pqueue_pop": "pop",
	"arena_len": "len", "arena_alloc": "alloc", "arena_get": "get", "arena_set": "set",
	"str_byte_len": "byte_len", "str_scalar_len": "scalar_len", "str_byte_at": "byte_at",
	"str_scalar_at": "scalar_at", "str_byte_slice": "byte_slice", "str_scalar_slice": "scalar_slice",
	"str_trim": "trim", "str_to_bytes": "to_bytes", "str_contains": "contains",
	"str_starts_with": "starts_with", "str_ends_with": "ends_with", "str_eq": "eq",
	"str_split": "split", "str_concat": "concat",
	"bytes_len": "len", "bytes_at": "at", "bytes_eq": "eq", "bytes_slice": "slice",
	"bytes_concat": "concat", "hex_encode": "hex_encode",
	"json_presence_of": "presence_of", "json_get_field": "get_field",
	"unix_millis": "unix_millis", "time_add": "add", "time_sub": "sub",
	"time_diff": "diff", "time_compare": "compare",
	"duration_add": "add", "duration_sub": "sub", "duration_mul": "mul", "duration_div": "div",
}

func (l *lowerer) lowerCollCtor(name string, targs []*TypeExpr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type, bool) {
	var op ir.CollOp
	var ct *ir.Type
	var capVal uint64
	switch name {
	case "map_new":
		op = ir.CollMapNew
		if len(targs) == 3 && len(targs[2].Nums) == 1 {
			capVal = targs[2].Nums[0]
			ct = ir.TMap(l.lowerType(targs[0], nil), l.lowerType(targs[1], nil), capVal)
		} else if len(targs) > 0 {
			l.addErr(ir.ErrType, sp, "map_new requires <Key, Value, Max> type arguments")
		}
	case "set_new":
		op = ir.CollSetNew
		if len(targs) == 2 && len(targs[1].Nums) == 1 {
			capVal = targs[1].Nums[0]
			ct = ir.TSet(l.lowerType(targs[0], nil), capVal)
		} else if len(targs) > 0 {
			l.addErr(ir.ErrType, sp, "set_new requires <Elem, Max> type arguments")
		}
	case "queue_new":
		op = ir.CollQueueNew
		if len(targs) == 2 && len(targs[1].Nums) == 1 {
			capVal = targs[1].Nums[0]
			ct = ir.TQueue(l.lowerType(targs[0], nil), capVal)
		} else if len(targs) > 0 {
			l.addErr(ir.ErrType, sp, "queue_new requires <Elem, Max> type arguments")
		}
	case "pqueue_new":
		op = ir.CollPQueueNew
		if len(targs) == 4 && len(targs[3].Nums) == 1 {
			capVal = targs[3].Nums[0]
			ord := ir.OrderAsc
			if len(targs[2].Labels) == 1 {
				ord = ir.SortOrder(targs[2].Labels[0])
			} else if targs[2].Name != "" {
				ord = ir.SortOrder(targs[2].Name)
			}
			ct = ir.TPQueue(l.lowerType(targs[0], nil), l.lowerType(targs[1], nil), ord, capVal)
		} else if len(targs) > 0 {
			l.addErr(ir.ErrType, sp, "pqueue_new requires <Elem, Prio, asc|desc, Max> type arguments")
		}
	case "arena_new":
		op = ir.CollArenaNew
		if len(targs) == 3 && len(targs[2].Nums) == 1 {
			capVal = targs[2].Nums[0]
			ct = ir.TArena(targs[0].Name, l.lowerType(targs[1], nil), capVal)
		} else if len(targs) == 2 && len(targs[1].Nums) == 1 {
			capVal = targs[1].Nums[0]
			ct = ir.TArena("", l.lowerType(targs[0], nil), capVal)
		} else if len(targs) > 0 {
			l.addErr(ir.ErrType, sp, "arena_new requires <[Name, ]Elem, Max> type arguments")
		}
	}
	if ct == nil && expected != nil && len(targs) == 0 {
		if rExp := l.resolveType(expected); rExp != nil {
			ct = expected
			capVal = rExp.Max
		}
	}
	return &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: op, Capacity: capVal, Type: ct, Span: sp}, ct, true
}

func (l *lowerer) lowerRegexBuiltin(sc *lowerScope, op ir.RegexOp, rawArgs []Expr, named []NamedArgExpr, expected *ir.Type, sp ir.Span) (*ir.Expr, *ir.Type, bool) {
	e := &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: op, Type: expected, Span: sp}
	argIdx := 0
	if len(rawArgs) >= 1 {
		if sl, ok := rawArgs[0].(*StringLitExpr); ok {
			e.Pattern = sl.Value
			argIdx = 1
		}
	}
	for i := argIdx; i < len(rawArgs); i++ {
		a, _ := l.lowerExpr(sc, rawArgs[i], nil)
		e.Args = append(e.Args, a)
	}
	for _, na := range named {
		switch na.Name {
		case "pattern":
			if sl, ok := na.Value.(*StringLitExpr); ok {
				e.Pattern = sl.Value
			} else {
				l.addErr(ir.ErrType, na.Span, "%s pattern argument must be string literal", op)
			}
		case "max_input_bytes":
			if il, ok := na.Value.(*IntLitExpr); !ok || il.Suffix != "" {
				l.addErr(ir.ErrType, na.Span, "%s max_input_bytes must be unsigned integer literal", op)
			} else if v, err := strconv.ParseUint(strings.ReplaceAll(il.Raw, "_", ""), 0, 64); err != nil {
				l.addErr(ir.ErrBound, na.Span, "%s invalid max_input_bytes %q: %v", op, il.Raw, err)
			} else {
				e.MaxInputBytes = v
			}
		case "max_steps":
			if il, ok := na.Value.(*IntLitExpr); !ok || il.Suffix != "" {
				l.addErr(ir.ErrType, na.Span, "%s max_steps must be unsigned integer literal", op)
			} else if v, err := strconv.ParseUint(strings.ReplaceAll(il.Raw, "_", ""), 0, 64); err != nil {
				l.addErr(ir.ErrBound, na.Span, "%s invalid max_steps %q: %v", op, il.Raw, err)
			} else {
				e.MaxSteps = v
			}
		default:
			l.addErr(ir.ErrType, na.Span, "unknown named argument %q in %s", na.Name, op)
		}
	}
	if op == ir.RegexMatch {
		e.Type = ir.TBool()
	}
	return e, e.Type, true
}
