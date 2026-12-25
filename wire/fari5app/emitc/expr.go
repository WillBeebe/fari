package emitc

import (
	"bytes"
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type cBinding struct {
	cVar string
	typ  *ir.Type
}

type cLoopFrame struct {
	kind       string // "repeat", "fold", "stmt_repeat"
	irLabel    string
	breakLabel string
	contLabel  string
	usedBreak  bool
	usedCont   bool
	resVar     string
	resType    *ir.Type
	brokeVar   string
	accVar     string
	accType    *ir.Type
	inits      []*cBinding
}

type cScope struct {
	parent *cScope
	vars   map[string]*cBinding
	loop   *cLoopFrame
}

func newCScope(parent *cScope) *cScope {
	var lp *cLoopFrame
	if parent != nil {
		lp = parent.loop
	}
	return &cScope{parent: parent, vars: make(map[string]*cBinding), loop: lp}
}

func (s *cScope) lookup(name string) *cBinding {
	for cur := s; cur != nil; cur = cur.parent {
		if b, ok := cur.vars[name]; ok {
			return b
		}
	}
	return nil
}

func (s *cScope) lookupLoop(label string) *cLoopFrame {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.loop != nil && (label == "" || cur.loop.irLabel == label) {
			return cur.loop
		}
	}
	return nil
}

func (s *cScope) lookupFold() *cLoopFrame {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.loop != nil && cur.loop.kind == "fold" {
			return cur.loop
		}
	}
	return nil
}

type fnCompiler struct {
	em       *emitter
	fn       *ir.FuncDecl
	hasRet   bool
	body     bytes.Buffer
	usedDone bool
}

func (c *fnCompiler) tmp(t *ir.Type, indent string) string {
	name := fmt.Sprintf("t_%d", c.em.allocID())
	fmt.Fprintf(&c.body, "%s%s %s;\n", indent, c.em.cType(t), name)
	c.em.cZeroInit(name, t, indent, &c.body)
	fmt.Fprintf(&c.body, "%s(void)%s;\n", indent, name)
	return name
}

func (c *fnCompiler) fail(statusExpr, indent string) {
	c.usedDone = true
	fmt.Fprintf(&c.body, "%sf5_st = %s; goto f5_done;\n", indent, statusExpr)
}

func (c *fnCompiler) checkSt(stExpr, indent string) {
	c.usedDone = true
	fmt.Fprintf(&c.body, "%s{ %s f5_cs = %s; if (f5_cs != %s) { f5_st = f5_cs; goto f5_done; } }\n",
		indent, c.em.statusEnumName(), stExpr, c.em.statusConst("OK"))
}

func (c *fnCompiler) emitReturn(valExpr string, valType *ir.Type, indent string) {
	c.usedDone = true
	if c.hasRet {
		c.assignValue("f5_ret", c.fn.Return, valExpr, valType, indent, c.fn.Span)
	}
	fmt.Fprintf(&c.body, "%sf5_st = %s; goto f5_done;\n", indent, c.em.statusConst("OK"))
}

func (c *fnCompiler) assignValue(dst string, dstType *ir.Type, src string, srcType *ir.Type, indent string, sp ir.Span) {
	drt := c.em.resolveAlias(dstType)
	srt := c.em.resolveAlias(srcType)
	if drt != nil && srt != nil && drt.Kind == ir.TypeSeq && srt.Kind == ir.TypeSeq && drt.Max != srt.Max {
		st := c.em.statusConst("ERR_BOUNDS")
		fmt.Fprintf(&c.body, "%sif (%s.len > (size_t)%s) { ", indent, src, cUint64Lit(drt.Max))
		c.fail(st, "")
		fmt.Fprintf(&c.body, "%s}\n", indent)
		fmt.Fprintf(&c.body, "%s%s.len = %s.len;\n", indent, dst, src)
		idx := fmt.Sprintf("i_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%s{ size_t %s; for (%s = 0; %s < %s.len; %s++) {\n", indent, idx, idx, idx, src, idx)
		c.assignValue(fmt.Sprintf("%s.data[%s]", dst, idx), drt.Elem, fmt.Sprintf("%s.data[%s]", src, idx), srt.Elem, indent+"    ", sp)
		fmt.Fprintf(&c.body, "%s} }\n", indent)
		return
	}
	if drt != nil && drt.Kind == ir.TypeFloat64 {
		c.em.needFloat = true
		np, ip := c.em.floatPolicyOf(drt)
		c.checkSt(fmt.Sprintf("f5_f64_check(%s, %d, %d, &%s)", src, np, ip, dst), indent)
		return
	}
	_ = sp
	fmt.Fprintf(&c.body, "%s%s = %s;\n", indent, dst, src)
}

func (e *emitter) emitFunction(out *bytes.Buffer, fn *ir.FuncDecl) {
	fc := &fnCompiler{
		em:     e,
		fn:     fn,
		hasRet: !e.isUnitType(fn.Return),
	}
	scope := newCScope(nil)
	for i, p := range fn.Params {
		cv := fmt.Sprintf("p_%d_%s", i, sanitizeFrag(p.Name))
		scope.vars[p.Name] = &cBinding{cVar: cv, typ: p.Type}
		fmt.Fprintf(&fc.body, "    (void)%s;\n", cv)
	}
	val, exited := fc.emitExpr(scope, fn.Body, fn.Return, "    ")
	if !exited {
		if fc.hasRet {
			fc.assignValue("f5_ret", fn.Return, val, fc.inferType(scope, fn.Body, fn.Return), "    ", fn.Span)
		}
		fmt.Fprintf(&fc.body, "    f5_st = %s;\n", e.statusConst("OK"))
	}

	fmt.Fprintf(out, "static %s {\n", e.implSignature(fn))
	fmt.Fprintf(out, "    %s f5_st = f5_enter(ctx);\n", e.statusEnumName())
	if fc.hasRet {
		fmt.Fprintf(out, "    %s f5_ret;\n", e.cType(fn.Return))
	}
	fmt.Fprintf(out, "    if (f5_st != %s) { return f5_st; }\n", e.statusConst("OK"))
	if fc.hasRet {
		e.cZeroInit("f5_ret", fn.Return, "    ", out)
	}
	out.Write(fc.body.Bytes())
	if fc.usedDone {
		out.WriteString("f5_done:\n")
	}
	out.WriteString("    ctx->depth--;\n")
	if fc.hasRet {
		fmt.Fprintf(out, "    if (f5_st == %s) { *f5_out = f5_ret; }\n", e.statusConst("OK"))
	}
	out.WriteString("    return f5_st;\n}\n\n")
}

func (c *fnCompiler) inferType(scope *cScope, e *ir.Expr, hint *ir.Type) *ir.Type {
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
			if hint != nil && ir.IsSignedInt(c.em.resolveAlias(hint)) {
				return hint
			}
			return ir.TInt64()
		case ir.ConstUInt:
			if hint != nil && ir.IsUInt(c.em.resolveAlias(hint)) {
				return hint
			}
			return ir.TUInt64()
		case ir.ConstFixed:
			if hint != nil {
				return hint
			}
			return ir.TFixed(e.Scale, 0, e.Rounding)
		case ir.ConstFloat64:
			if hint != nil && c.em.resolveAlias(hint) != nil && c.em.resolveAlias(hint).Kind == ir.TypeFloat64 {
				return hint
			}
			return ir.TFloat64(c.em.prog.Profile.Float64)
		case ir.ConstTimestamp:
			return ir.TTimestamp(ir.TimeMS)
		case ir.ConstDuration:
			return ir.TDuration(ir.TimeMS)
		case ir.ConstString:
			return ir.TUtf8(0, uint64(len(e.StrVal)))
		case ir.ConstBytes:
			return ir.TBytes(0, uint64(len(e.BytesVal)))
		}
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if b := scope.lookup(e.Name); b != nil {
			return b.typ
		}
	case ir.ExprCall:
		if fn := c.em.prog.LookupFunc(e.Name); fn != nil {
			return fn.Return
		}
	case ir.ExprField:
		tt := c.em.resolveAlias(c.inferType(scope, e.Target, nil))
		if tt != nil && tt.Kind == ir.TypeRecord {
			for _, f := range tt.Fields {
				if f.Name == e.Field {
					return f.Type
				}
			}
		}
	case ir.ExprTupleIndex:
		tt := c.em.resolveAlias(c.inferType(scope, e.Target, nil))
		if tt != nil && tt.Kind == ir.TypeTuple && e.Index >= 0 && e.Index < len(tt.Elems) {
			return tt.Elems[e.Index]
		}
	case ir.ExprRecord, ir.ExprChoice:
		if e.TypeName != "" {
			return ir.TNamed(e.TypeName)
		}
	case ir.ExprRecordUpdate:
		return c.inferType(scope, e.Target, hint)
	case ir.ExprOptionIsSome:
		return ir.TBool()
	case ir.ExprOptionUnwrapOr:
		tt := c.em.resolveAlias(c.inferType(scope, e.Target, nil))
		if tt != nil && tt.Kind == ir.TypeOption {
			return tt.Elem
		}
	case ir.ExprBinary:
		switch e.BinOp {
		case ir.OpEq, ir.OpNe, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe, ir.OpAnd, ir.OpOr:
			return ir.TBool()
		default:
			return c.inferType(scope, e.Left, hint)
		}
	case ir.ExprUnary:
		switch e.UnaryOp {
		case ir.OpNot, ir.OpFloatIsNaN, ir.OpFloatIsInf:
			return ir.TBool()
		default:
			return c.inferType(scope, e.Value, hint)
		}
	case ir.ExprStringOp:
		switch e.StringOp {
		case ir.StrByteLen, ir.StrScalarLen:
			return ir.TUInt64()
		case ir.StrContains, ir.StrStartsWith, ir.StrEndsWith, ir.StrEq:
			return ir.TBool()
		case ir.StrToBytes:
			return ir.TBytes(0, 0)
		case ir.StrByteAt:
			return ir.TOption(ir.TUInt8())
		case ir.StrScalarAt:
			return ir.TOption(ir.TUInt32())
		}
	case ir.ExprBytesOp:
		switch e.BytesOp {
		case ir.BytesLen:
			return ir.TUInt64()
		case ir.BytesEq:
			return ir.TBool()
		case ir.BytesAt:
			return ir.TOption(ir.TUInt8())
		}
	case ir.ExprCollectionOp:
		switch e.CollOp {
		case ir.CollSeqLen:
			return ir.TUInt64()
		case ir.CollSeqGet:
			tt := c.em.resolveAlias(c.inferType(scope, e.Target, nil))
			if tt != nil && tt.Kind == ir.TypeSeq {
				return ir.TOption(tt.Elem)
			}
		case ir.CollSeqReverse:
			return c.inferType(scope, e.Target, hint)
		}
	case ir.ExprPropagate:
		tt := c.em.resolveAlias(c.inferType(scope, e.Value, nil))
		if tt != nil && tt.Kind == ir.TypeResult {
			return tt.Elem
		}
	case ir.ExprFold:
		return c.inferType(scope, e.Init, hint)
	}
	if hint != nil {
		return hint
	}
	return ir.TUnit()
}

func (c *fnCompiler) emitExpr(scope *cScope, e *ir.Expr, hint *ir.Type, indent string) (string, bool) {
	if e == nil {
		return "0", false
	}
	if e.Type != nil {
		c.em.registerType(e.Type, e.Span)
	}
	resT := c.inferType(scope, e, hint)
	c.em.registerType(resT, e.Span)

	switch e.Kind {
	case ir.ExprConst:
		return c.emitConst(e, resT, indent), false

	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		b := scope.lookup(e.Name)
		if b == nil {
			c.em.reject(e.Span, "undefined variable %q", e.Name)
			return "0", false
		}
		return b.cVar, false

	case ir.ExprDrop:
		return "0", false

	case ir.ExprLet:
		var bindHint *ir.Type
		if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
			bindHint = e.TypeArgs[0]
		}
		vv, exited := c.emitExpr(scope, e.Value, bindHint, indent)
		if exited {
			return "", true
		}
		vt := bindHint
		if vt == nil {
			vt = c.inferType(scope, e.Value, nil)
		}
		c.em.registerType(vt, e.Span)
		cv := fmt.Sprintf("v_%s_%d", sanitizeFrag(e.Name), c.em.allocID())
		fmt.Fprintf(&c.body, "%s%s %s;\n", indent, c.em.cType(vt), cv)
		c.assignValue(cv, vt, vv, c.inferType(scope, e.Value, vt), indent, e.Span)
		fmt.Fprintf(&c.body, "%s(void)%s;\n", indent, cv)
		if e.Body != nil {
			child := newCScope(scope)
			child.vars[e.Name] = &cBinding{cVar: cv, typ: vt}
			return c.emitExpr(child, e.Body, resT, indent)
		}
		scope.vars[e.Name] = &cBinding{cVar: cv, typ: vt}
		return "0", false

	case ir.ExprBlock:
		blk := newCScope(scope)
		for _, st := range e.Stmts {
			if c.emitStmt(blk, st, indent) {
				return "", true
			}
		}
		tail := e.Body
		if tail == nil {
			tail = e.Value
		}
		if tail != nil {
			return c.emitExpr(blk, tail, resT, indent)
		}
		return "0", false

	case ir.ExprIf:
		cv, exited := c.emitExpr(scope, e.Cond, ir.TBool(), indent)
		if exited {
			return "", true
		}
		isUnit := c.em.isUnitType(resT)
		var outVar string
		if !isUnit {
			outVar = c.tmp(resT, indent)
		}
		fmt.Fprintf(&c.body, "%sif (%s) {\n", indent, cv)
		tv, tExit := c.emitExpr(newCScope(scope), e.Then, resT, indent+"    ")
		if !tExit && !isUnit {
			c.assignValue(outVar, resT, tv, c.inferType(scope, e.Then, resT), indent+"    ", e.Span)
		}
		var eExit bool
		if e.Else != nil {
			fmt.Fprintf(&c.body, "%s} else {\n", indent)
			var ev string
			ev, eExit = c.emitExpr(newCScope(scope), e.Else, resT, indent+"    ")
			if !eExit && !isUnit {
				c.assignValue(outVar, resT, ev, c.inferType(scope, e.Else, resT), indent+"    ", e.Span)
			}
		}
		fmt.Fprintf(&c.body, "%s}\n", indent)
		if tExit && eExit {
			return "", true
		}
		if isUnit {
			return "0", false
		}
		return outVar, false

	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		return c.emitMatch(scope, scrut, e.Arms, resT, indent, e.Span)

	case ir.ExprReturn:
		if e.Value != nil {
			vv, exited := c.emitExpr(scope, e.Value, c.fn.Return, indent)
			if exited {
				return "", true
			}
			c.emitReturn(vv, c.inferType(scope, e.Value, c.fn.Return), indent)
		} else {
			c.emitReturn("0", ir.TUnit(), indent)
		}
		return "", true

	case ir.ExprTuple:
		if len(e.Args) == 0 {
			return "0", false
		}
		rt := c.em.resolveAlias(resT)
		if rt == nil || rt.Kind != ir.TypeTuple || len(rt.Elems) != len(e.Args) {
			elems := make([]*ir.Type, len(e.Args))
			for i, a := range e.Args {
				elems[i] = c.inferType(scope, a, nil)
			}
			rt = ir.TTuple(elems...)
			c.em.registerType(rt, e.Span)
		}
		tv := c.tmp(rt, indent)
		for i, a := range e.Args {
			av, exited := c.emitExpr(scope, a, rt.Elems[i], indent)
			if exited {
				return "", true
			}
			c.assignValue(fmt.Sprintf("%s.f%d", tv, i), rt.Elems[i], av, c.inferType(scope, a, rt.Elems[i]), indent, a.Span)
		}
		return tv, false

	case ir.ExprTupleIndex:
		tv, exited := c.emitExpr(scope, e.Target, nil, indent)
		if exited {
			return "", true
		}
		return fmt.Sprintf("%s.f%d", tv, e.Index), false

	case ir.ExprRecord:
		rt := c.em.resolveAlias(resT)
		if (rt == nil || rt.Kind != ir.TypeRecord) && e.TypeName != "" {
			rt = c.em.resolveAlias(ir.TNamed(e.TypeName))
		}
		if rt == nil || rt.Kind != ir.TypeRecord {
			c.em.reject(e.Span, "record literal missing resolved record type")
			return "0", false
		}
		ti := c.em.registerType(rt, e.Span)
		rv := c.tmp(rt, indent)
		fieldTypes := make(map[string]*ir.Type, len(rt.Fields))
		for _, f := range rt.Fields {
			fieldTypes[f.Name] = f.Type
		}
		for _, fi := range e.Fields {
			ft := fieldTypes[fi.Name]
			fv, exited := c.emitExpr(scope, fi.Value, ft, indent)
			if exited {
				return "", true
			}
			c.assignValue(fmt.Sprintf("%s.%s", rv, ti.fieldNames[fi.Name]), ft, fv, c.inferType(scope, fi.Value, ft), indent, fi.Span)
		}
		return rv, false

	case ir.ExprRecordUpdate:
		baseV, exited := c.emitExpr(scope, e.Target, resT, indent)
		if exited {
			return "", true
		}
		rt := c.em.resolveAlias(c.inferType(scope, e.Target, resT))
		ti := c.em.registerType(rt, e.Span)
		rv := c.tmp(rt, indent)
		fmt.Fprintf(&c.body, "%s%s = %s;\n", indent, rv, baseV)
		fieldTypes := make(map[string]*ir.Type, len(rt.Fields))
		for _, f := range rt.Fields {
			fieldTypes[f.Name] = f.Type
		}
		for _, fi := range e.Fields {
			ft := fieldTypes[fi.Name]
			fv, exited := c.emitExpr(scope, fi.Value, ft, indent)
			if exited {
				return "", true
			}
			c.assignValue(fmt.Sprintf("%s.%s", rv, ti.fieldNames[fi.Name]), ft, fv, c.inferType(scope, fi.Value, ft), indent, fi.Span)
		}
		return rv, false

	case ir.ExprField:
		tv, exited := c.emitExpr(scope, e.Target, nil, indent)
		if exited {
			return "", true
		}
		rt := c.em.resolveAlias(c.inferType(scope, e.Target, nil))
		ti := c.em.registerType(rt, e.Span)
		cf := ti.fieldNames[e.Field]
		return fmt.Sprintf("%s.%s", tv, cf), false

	case ir.ExprChoice:
		rt := c.em.resolveAlias(resT)
		if (rt == nil || rt.Kind != ir.TypeChoice) && e.TypeName != "" {
			rt = c.em.resolveAlias(ir.TNamed(e.TypeName))
		}
		if rt == nil || rt.Kind != ir.TypeChoice {
			c.em.reject(e.Span, "choice literal missing resolved choice type")
			return "0", false
		}
		ti := c.em.registerType(rt, e.Span)
		vi := ti.variants[e.Variant]
		if vi == nil {
			c.em.reject(e.Span, "unknown choice variant %q", e.Variant)
			return "0", false
		}
		if ti.nullaryChoice {
			return vi.cTag, false
		}
		cv := c.tmp(rt, indent)
		fmt.Fprintf(&c.body, "%s%s.tag = %s;\n", indent, cv, vi.cTag)
		if len(e.Fields) > 0 {
			ftMap := make(map[string]*ir.Type, len(vi.fields))
			for _, f := range vi.fields {
				ftMap[f.Name] = f.Type
			}
			for _, fi := range e.Fields {
				ft := ftMap[fi.Name]
				fv, exited := c.emitExpr(scope, fi.Value, ft, indent)
				if exited {
					return "", true
				}
				c.assignValue(fmt.Sprintf("%s.data.%s.%s", cv, vi.cUnionField, vi.fieldNames[fi.Name]), ft, fv, c.inferType(scope, fi.Value, ft), indent, fi.Span)
			}
		} else {
			for i, a := range e.Args {
				if i >= len(vi.fields) {
					break
				}
				f := vi.fields[i]
				fv, exited := c.emitExpr(scope, a, f.Type, indent)
				if exited {
					return "", true
				}
				c.assignValue(fmt.Sprintf("%s.data.%s.%s", cv, vi.cUnionField, vi.fieldNames[f.Name]), f.Type, fv, c.inferType(scope, a, f.Type), indent, a.Span)
			}
		}
		return cv, false

	case ir.ExprOptionSome:
		rt := c.em.resolveAlias(resT)
		var elemT *ir.Type
		if rt != nil && rt.Kind == ir.TypeOption {
			elemT = rt.Elem
		} else {
			elemT = c.inferType(scope, e.Value, nil)
			rt = ir.TOption(elemT)
		}
		vv, exited := c.emitExpr(scope, e.Value, elemT, indent)
		if exited {
			return "", true
		}
		ov := c.tmp(rt, indent)
		fmt.Fprintf(&c.body, "%s%s.is_some = true;\n", indent, ov)
		c.assignValue(ov+".value", elemT, vv, c.inferType(scope, e.Value, elemT), indent, e.Span)
		return ov, false

	case ir.ExprOptionNone:
		rt := c.em.resolveAlias(resT)
		if rt == nil || rt.Kind != ir.TypeOption {
			c.em.reject(e.Span, "None literal missing Option type")
			return "0", false
		}
		ov := c.tmp(rt, indent)
		return ov, false

	case ir.ExprOptionIsSome:
		tv, exited := c.emitExpr(scope, e.Target, nil, indent)
		if exited {
			return "", true
		}
		return fmt.Sprintf("(%s.is_some)", tv), false

	case ir.ExprOptionUnwrapOr:
		tv, exited := c.emitExpr(scope, e.Target, nil, indent)
		if exited {
			return "", true
		}
		tt := c.em.resolveAlias(c.inferType(scope, e.Target, nil))
		elemT := resT
		if tt != nil && tt.Kind == ir.TypeOption && tt.Elem != nil {
			elemT = tt.Elem
		}
		// Match eval/eval.go:661-669 which evaluates fallback before checking IsSome.
		fv, fExit := c.emitExpr(scope, e.Value, elemT, indent)
		if fExit {
			return "", true
		}
		ov := c.tmp(elemT, indent)
		fmt.Fprintf(&c.body, "%sif (%s.is_some) {\n", indent, tv)
		c.assignValue(ov, elemT, tv+".value", elemT, indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s} else {\n", indent)
		c.assignValue(ov, elemT, fv, c.inferType(scope, e.Value, elemT), indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s}\n", indent)
		return ov, false

	case ir.ExprResultOk:
		rt := c.em.resolveAlias(resT)
		if rt == nil || rt.Kind != ir.TypeResult {
			c.em.reject(e.Span, "Ok literal missing Result type")
			return "0", false
		}
		vv, exited := c.emitExpr(scope, e.Value, rt.Elem, indent)
		if exited {
			return "", true
		}
		rv := c.tmp(rt, indent)
		fmt.Fprintf(&c.body, "%s%s.is_ok = true;\n", indent, rv)
		c.assignValue(rv+".data.ok", rt.Elem, vv, c.inferType(scope, e.Value, rt.Elem), indent, e.Span)
		return rv, false

	case ir.ExprResultErr:
		rt := c.em.resolveAlias(resT)
		if rt == nil || rt.Kind != ir.TypeResult {
			c.em.reject(e.Span, "Err literal missing Result type")
			return "0", false
		}
		vv, exited := c.emitExpr(scope, e.Value, rt.Err, indent)
		if exited {
			return "", true
		}
		rv := c.tmp(rt, indent)
		fmt.Fprintf(&c.body, "%s%s.is_ok = false;\n", indent, rv)
		c.assignValue(rv+".data.err", rt.Err, vv, c.inferType(scope, e.Value, rt.Err), indent, e.Span)
		return rv, false

	case ir.ExprPropagate:
		vv, exited := c.emitExpr(scope, e.Value, nil, indent)
		if exited {
			return "", true
		}
		vt := c.em.resolveAlias(c.inferType(scope, e.Value, nil))
		fnRet := c.em.resolveAlias(c.fn.Return)
		if vt == nil || vt.Kind != ir.TypeResult || fnRet == nil || fnRet.Kind != ir.TypeResult {
			c.em.reject(e.Span, "propagate '?' requires Result value and Result function return")
			return "0", false
		}
		fmt.Fprintf(&c.body, "%sif (!%s.is_ok) {\n", indent, vv)
		errRes := c.tmp(fnRet, indent+"    ")
		fmt.Fprintf(&c.body, "%s    %s.is_ok = false;\n", indent, errRes)
		c.assignValue(errRes+".data.err", fnRet.Err, vv+".data.err", vt.Err, indent+"    ", e.Span)
		c.emitReturn(errRes, fnRet, indent+"    ")
		fmt.Fprintf(&c.body, "%s}\n", indent)
		return vv + ".data.ok", false

	case ir.ExprUnary:
		return c.emitUnary(scope, e, resT, indent)

	case ir.ExprBinary:
		return c.emitBinary(scope, e, resT, indent)

	case ir.ExprCast:
		return c.emitCast(scope, e, resT, indent)

	case ir.ExprSeqLit:
		rt := c.em.resolveAlias(resT)
		if rt == nil || rt.Kind != ir.TypeSeq {
			c.em.reject(e.Span, "seq literal missing bounded Seq type")
			return "0", false
		}
		c.em.registerType(rt, e.Span)
		capLim := rt.Max
		if e.Capacity > 0 && (capLim == 0 || e.Capacity < capLim) {
			capLim = e.Capacity
		}
		n := uint64(len(e.Args))
		if (capLim > 0 && n > capLim) || n < rt.Min || n > rt.Max {
			c.fail(c.em.statusConst("ERR_BOUNDS"), indent)
			return "", true
		}
		sv := c.tmp(rt, indent)
		for i, a := range e.Args {
			av, exited := c.emitExpr(scope, a, rt.Elem, indent)
			if exited {
				return "", true
			}
			c.assignValue(fmt.Sprintf("%s.data[%d]", sv, i), rt.Elem, av, c.inferType(scope, a, rt.Elem), indent, a.Span)
		}
		fmt.Fprintf(&c.body, "%s%s.len = (size_t)%d;\n", indent, sv, len(e.Args))
		return sv, false

	case ir.ExprCollectionOp:
		return c.emitCollOp(scope, e, resT, indent)

	case ir.ExprStringOp:
		return c.emitStringOp(scope, e, resT, indent)

	case ir.ExprBytesOp:
		return c.emitBytesOp(scope, e, resT, indent)

	case ir.ExprTimeOp:
		return c.emitTimeOp(scope, e, resT, indent)

	case ir.ExprFold:
		return c.emitFold(scope, e, resT, indent)

	case ir.ExprFoldContinue:
		lf := scope.lookupFold()
		if lf == nil {
			c.em.reject(e.Span, "fold_continue outside fold")
			return "0", false
		}
		vv, exited := c.emitExpr(scope, e.Value, lf.accType, indent)
		if exited {
			return "", true
		}
		c.assignValue(lf.accVar, lf.accType, vv, c.inferType(scope, e.Value, lf.accType), indent, e.Span)
		lf.usedCont = true
		fmt.Fprintf(&c.body, "%sgoto %s;\n", indent, lf.contLabel)
		return "", true

	case ir.ExprFoldBreak:
		lf := scope.lookupFold()
		if lf == nil {
			c.em.reject(e.Span, "fold_break outside fold")
			return "0", false
		}
		vv, exited := c.emitExpr(scope, e.Value, lf.accType, indent)
		if exited {
			return "", true
		}
		c.assignValue(lf.accVar, lf.accType, vv, c.inferType(scope, e.Value, lf.accType), indent, e.Span)
		lf.usedBreak = true
		fmt.Fprintf(&c.body, "%sgoto %s;\n", indent, lf.breakLabel)
		return "", true

	case ir.ExprRepeat:
		return c.emitRepeatExpr(scope, e, resT, indent)

	case ir.ExprBreak:
		lf := scope.lookupLoop(e.Label)
		if lf == nil {
			c.em.reject(e.Span, "break outside repeat loop (label %q)", e.Label)
			return "0", false
		}
		if e.Value != nil && lf.resVar != "" {
			vv, exited := c.emitExpr(scope, e.Value, lf.resType, indent)
			if exited {
				return "", true
			}
			c.assignValue(lf.resVar, lf.resType, vv, c.inferType(scope, e.Value, lf.resType), indent, e.Span)
		}
		if lf.brokeVar != "" {
			fmt.Fprintf(&c.body, "%s%s = true;\n", indent, lf.brokeVar)
		}
		lf.usedBreak = true
		fmt.Fprintf(&c.body, "%sgoto %s;\n", indent, lf.breakLabel)
		return "", true

	case ir.ExprContinue:
		lf := scope.lookupLoop(e.Label)
		if lf == nil {
			c.em.reject(e.Span, "continue outside repeat loop (label %q)", e.Label)
			return "0", false
		}
		if len(e.Args) > 0 && len(lf.inits) > 0 {
			temps := make([]string, len(e.Args))
			for i, a := range e.Args {
				var it *ir.Type
				if i < len(lf.inits) {
					it = lf.inits[i].typ
				}
				av, exited := c.emitExpr(scope, a, it, indent)
				if exited {
					return "", true
				}
				tv := c.tmp(it, indent)
				c.assignValue(tv, it, av, c.inferType(scope, a, it), indent, a.Span)
				temps[i] = tv
			}
			for i, tv := range temps {
				if i < len(lf.inits) {
					c.assignValue(lf.inits[i].cVar, lf.inits[i].typ, tv, lf.inits[i].typ, indent, e.Span)
				}
			}
		}
		lf.usedCont = true
		fmt.Fprintf(&c.body, "%sgoto %s;\n", indent, lf.contLabel)
		return "", true

	case ir.ExprCall:
		callee := c.em.prog.LookupFunc(e.Name)
		if callee == nil {
			c.em.reject(e.Span, "target c99 cannot call undeclared function %q", e.Name)
			return "0", false
		}
		callArgs := []string{"ctx"}
		for i, a := range e.Args {
			var pt *ir.Type
			if i < len(callee.Params) {
				pt = callee.Params[i].Type
			}
			av, exited := c.emitExpr(scope, a, pt, indent)
			if exited {
				return "", true
			}
			if pt != nil {
				at := c.inferType(scope, a, pt)
				drt := c.em.resolveAlias(pt)
				srt := c.em.resolveAlias(at)
				if (drt != nil && drt.Kind == ir.TypeFloat64) || (drt != nil && srt != nil && drt.Kind == ir.TypeSeq && srt.Kind == ir.TypeSeq && drt.Max != srt.Max) {
					tv := c.tmp(pt, indent)
					c.assignValue(tv, pt, av, at, indent, a.Span)
					av = tv
				}
			}
			callArgs = append(callArgs, av)
		}
		if c.em.isUnitType(callee.Return) {
			c.checkSt(fmt.Sprintf("%s(%s)", c.em.fnImpl[callee.Name], strings.Join(callArgs, ", ")), indent)
			return "0", false
		}
		rv := c.tmp(callee.Return, indent)
		callArgs = append(callArgs, "&"+rv)
		c.checkSt(fmt.Sprintf("%s(%s)", c.em.fnImpl[callee.Name], strings.Join(callArgs, ", ")), indent)
		return rv, false

	default:
		c.em.reject(e.Span, "target c99 does not support expression kind %q", e.Kind)
		return "0", false
	}
}

func (c *fnCompiler) emitConst(e *ir.Expr, resT *ir.Type, indent string) string {
	switch e.ConstKind {
	case ir.ConstUnit:
		return "0"
	case ir.ConstBool:
		if e.BoolVal {
			return "true"
		}
		return "false"
	case ir.ConstInt, ir.ConstFixed, ir.ConstTimestamp, ir.ConstDuration:
		return fmt.Sprintf("((%s)%s)", c.em.cType(resT), cInt64Lit(e.IntVal))
	case ir.ConstUInt:
		return fmt.Sprintf("((%s)%s)", c.em.cType(resT), cUint64Lit(e.UintVal))
	case ir.ConstFloat64:
		c.em.needFloat = true
		bits := math.Float64bits(e.FloatVal)
		np, ip := c.em.floatPolicyOf(resT)
		tv := c.tmp(ir.TFloat64(ir.DefaultFloat64Policy()), indent)
		c.checkSt(fmt.Sprintf("f5_f64_check(f5_f64_from_bits(%s), %d, %d, &%s)", cUint64Lit(bits), np, ip, tv), indent)
		return tv
	case ir.ConstString:
		c.em.needStr = true
		sv := c.tmp(ir.TUtf8(0, 0), indent)
		fmt.Fprintf(&c.body, "%s%s.data = %s;\n%s%s.len = (size_t)%d;\n", indent, sv, cStringLit(e.StrVal), indent, sv, len(e.StrVal))
		return sv
	case ir.ConstBytes:
		c.em.needBytes = true
		bv := c.tmp(ir.TBytes(0, 0), indent)
		if len(e.BytesVal) == 0 {
			fmt.Fprintf(&c.body, "%s%s.data = NULL;\n%s%s.len = 0;\n", indent, bv, indent, bv)
			return bv
		}
		arr := fmt.Sprintf("f5_b_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sstatic const uint8_t %s[%d] = {", indent, arr, len(e.BytesVal))
		for i, by := range e.BytesVal {
			if i > 0 {
				c.body.WriteString(", ")
			}
			fmt.Fprintf(&c.body, "%du", by)
		}
		c.body.WriteString("};\n")
		fmt.Fprintf(&c.body, "%s%s.data = %s;\n%s%s.len = (size_t)%d;\n", indent, bv, arr, indent, bv, len(e.BytesVal))
		return bv
	default:
		c.em.reject(e.Span, "target c99 does not support constant kind %q", e.ConstKind)
		return "0"
	}
}

func (c *fnCompiler) emitStmt(scope *cScope, st *ir.Stmt, indent string) bool {
	if st == nil {
		return false
	}
	switch st.Kind {
	case ir.StmtLet:
		vv, exited := c.emitExpr(scope, st.Value, st.Type, indent)
		if exited {
			return true
		}
		vt := st.Type
		if vt == nil {
			vt = c.inferType(scope, st.Value, nil)
		}
		c.em.registerType(vt, st.Span)
		cv := fmt.Sprintf("v_%s_%d", sanitizeFrag(st.Name), c.em.allocID())
		fmt.Fprintf(&c.body, "%s%s %s;\n", indent, c.em.cType(vt), cv)
		c.assignValue(cv, vt, vv, c.inferType(scope, st.Value, vt), indent, st.Span)
		fmt.Fprintf(&c.body, "%s(void)%s;\n", indent, cv)
		scope.vars[st.Name] = &cBinding{cVar: cv, typ: vt}
		return false

	case ir.StmtAssign:
		b := scope.lookup(st.Name)
		if b == nil {
			c.em.reject(st.Span, "assign to undefined variable %q", st.Name)
			return false
		}
		vv, exited := c.emitExpr(scope, st.Value, b.typ, indent)
		if exited {
			return true
		}
		c.assignValue(b.cVar, b.typ, vv, c.inferType(scope, st.Value, b.typ), indent, st.Span)
		return false

	case ir.StmtExpr:
		_, exited := c.emitExpr(scope, st.Expr, nil, indent)
		return exited

	case ir.StmtReturn:
		if st.Value != nil {
			vv, exited := c.emitExpr(scope, st.Value, c.fn.Return, indent)
			if exited {
				return true
			}
			c.emitReturn(vv, c.inferType(scope, st.Value, c.fn.Return), indent)
		} else {
			c.emitReturn("0", ir.TUnit(), indent)
		}
		return true

	case ir.StmtIf:
		cv, exited := c.emitExpr(scope, st.Cond, ir.TBool(), indent)
		if exited {
			return true
		}
		fmt.Fprintf(&c.body, "%sif (%s) {\n", indent, cv)
		tChild := newCScope(scope)
		tExit := false
		for _, s := range st.Then {
			if c.emitStmt(tChild, s, indent+"    ") {
				tExit = true
				break
			}
		}
		eExit := false
		if len(st.Else) > 0 {
			fmt.Fprintf(&c.body, "%s} else {\n", indent)
			eChild := newCScope(scope)
			for _, s := range st.Else {
				if c.emitStmt(eChild, s, indent+"    ") {
					eExit = true
					break
				}
			}
		}
		fmt.Fprintf(&c.body, "%s}\n", indent)
		return tExit && eExit

	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		_, exited := c.emitMatch(scope, scrut, st.Arms, ir.TUnit(), indent, st.Span)
		return exited

	case ir.StmtRepeat:
		id := c.em.allocID()
		iv := fmt.Sprintf("rep_%d", id)
		lf := &cLoopFrame{
			kind:       "stmt_repeat",
			irLabel:    st.Label,
			breakLabel: fmt.Sprintf("f5_brk_%d", id),
			contLabel:  fmt.Sprintf("f5_cnt_%d", id),
		}
		fmt.Fprintf(&c.body, "%s{ uint64_t %s;\n", indent, iv)
		fmt.Fprintf(&c.body, "%sfor (%s = 0; %s < %s; %s++) {\n", indent, iv, iv, cUint64Lit(st.MaxIters), iv)
		c.checkSt("f5_tick(ctx)", indent+"    ")
		iterScope := newCScope(scope)
		iterScope.loop = lf
		for _, s := range st.Body {
			if c.emitStmt(iterScope, s, indent+"    ") {
				break
			}
		}
		if lf.usedCont {
			fmt.Fprintf(&c.body, "%s%s: (void)0;\n", indent, lf.contLabel)
		}
		fmt.Fprintf(&c.body, "%s}\n", indent)
		if lf.usedBreak {
			fmt.Fprintf(&c.body, "%s%s: (void)0;\n", indent, lf.breakLabel)
		}
		fmt.Fprintf(&c.body, "%s}\n", indent)
		return false

	case ir.StmtBreak:
		lf := scope.lookupLoop(st.Label)
		if lf == nil {
			c.em.reject(st.Span, "break outside repeat loop")
			return false
		}
		lf.usedBreak = true
		fmt.Fprintf(&c.body, "%sgoto %s;\n", indent, lf.breakLabel)
		return true

	case ir.StmtContinue:
		lf := scope.lookupLoop(st.Label)
		if lf == nil {
			c.em.reject(st.Span, "continue outside repeat loop")
			return false
		}
		lf.usedCont = true
		fmt.Fprintf(&c.body, "%sgoto %s;\n", indent, lf.contLabel)
		return true

	default:
		c.em.reject(st.Span, "target c99 does not support statement kind %q", st.Kind)
		return false
	}
}
