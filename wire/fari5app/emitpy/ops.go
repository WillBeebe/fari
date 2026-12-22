package emitpy

import (
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (sc *fnScope) emitConst(e *ir.Expr, targetType *ir.Type) string {
	switch e.ConstKind {
	case ir.ConstUnit:
		return "None"
	case ir.ConstBool:
		if e.BoolVal {
			return "True"
		}
		return "False"
	case ir.ConstInt:
		return fmt.Sprintf("%d", e.IntVal)
	case ir.ConstUInt:
		return fmt.Sprintf("%d", e.UintVal)
	case ir.ConstFixed:
		scale := e.Scale
		var prec uint8 = 18
		if targetType != nil && targetType.Kind == ir.TypeFixed {
			scale = targetType.Scale
			prec = targetType.Precision
		}
		return fmt.Sprintf("_fari_fixed_make(%d, %d, %d, \"checked\")", e.IntVal, scale, prec)
	case ir.ConstFloat64:
		pol := ir.DefaultFloat64Policy()
		if targetType != nil && targetType.Kind == ir.TypeFloat64 && targetType.Float != nil {
			pol = *targetType.Float
		}
		lit := "0.0"
		if math.IsNaN(e.FloatVal) {
			lit = `float("nan")`
		} else if math.IsInf(e.FloatVal, 1) {
			lit = `float("inf")`
		} else if math.IsInf(e.FloatVal, -1) {
			lit = `float("-inf")`
		} else {
			lit = fmt.Sprintf("float(%#v)", e.FloatVal)
		}
		return fmt.Sprintf("_fari_float_guard(%s, %s, %s)", lit, pyQuote(string(pol.NaN)), pyQuote(string(pol.Inf)))
	case ir.ConstTimestamp:
		u := e.TimeUnit
		if u == "" && targetType != nil {
			u = targetType.Unit
		}
		if u == "" {
			u = ir.TimeMS
		}
		return fmt.Sprintf("_fari_time_make(\"timestamp\", %d, %s)", e.IntVal, pyQuote(string(u)))
	case ir.ConstDuration:
		u := e.TimeUnit
		if u == "" && targetType != nil {
			u = targetType.Unit
		}
		if u == "" {
			u = ir.TimeMS
		}
		return fmt.Sprintf("_fari_time_make(\"duration\", %d, %s)", e.IntVal, pyQuote(string(u)))
	case ir.ConstString:
		return pyQuote(e.StrVal)
	case ir.ConstBytes:
		parts := make([]string, len(e.BytesVal))
		for i, b := range e.BytesVal {
			parts[i] = fmt.Sprintf("%d", b)
		}
		return fmt.Sprintf("bytes([%s])", strings.Join(parts, ", "))
	default:
		return "None"
	}
}

func (sc *fnScope) floatPolicyExpr(vt *ir.Type) string {
	pol := ir.DefaultFloat64Policy()
	if vt != nil && vt.Float != nil {
		pol = *vt.Float
	} else if sc.em.prog.Profile.AllowFloat64 {
		pol = sc.em.prog.Profile.Float64
	}
	return fmt.Sprintf("%s, %s", pyQuote(string(pol.NaN)), pyQuote(string(pol.Inf)))
}

func (sc *fnScope) emitUnary(e *ir.Expr, targetType *ir.Type) string {
	v := sc.emitExpr(e.Value, nil)
	vt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Value))
	if vt == nil {
		vt = targetType
	}
	pol := e.Overflow
	if pol == "" {
		pol = ir.OverflowChecked
	}
	switch e.UnaryOp {
	case ir.OpNot:
		return fmt.Sprintf("(not (%s))", v)
	case ir.OpBitNot:
		if vt != nil && ir.IsInt(vt) {
			return fmt.Sprintf("_fari_bit_not(%s, %s)", pyQuote(string(vt.Kind)), v)
		}
		return fmt.Sprintf("(~(%s))", v)
	case ir.OpFloatIsNaN:
		return fmt.Sprintf("math.isnan(%s)", v)
	case ir.OpFloatIsInf:
		return fmt.Sprintf("math.isinf(%s)", v)
	case ir.OpNeg:
		if vt != nil && vt.Kind == ir.TypeFixed {
			return fmt.Sprintf("_fari_fixed_neg(%s, %s)", v, pyQuote(string(pol)))
		}
		if vt != nil && vt.Kind == ir.TypeDuration {
			return fmt.Sprintf("_fari_duration_mul(%s, -1)", v)
		}
		if vt != nil && vt.Kind == ir.TypeFloat64 {
			return fmt.Sprintf("_fari_float_guard(-(%s), %s)", v, sc.floatPolicyExpr(vt))
		}
		if vt != nil && ir.IsSignedInt(vt) {
			return fmt.Sprintf("_fari_int_neg(%s, %s, %s)", pyQuote(string(vt.Kind)), v, pyQuote(string(pol)))
		}
		return fmt.Sprintf("(-(%s))", v)
	case ir.OpAbs:
		if vt != nil && vt.Kind == ir.TypeFixed {
			return fmt.Sprintf("_fari_fixed_abs(%s, %s)", v, pyQuote(string(pol)))
		}
		if vt != nil && vt.Kind == ir.TypeFloat64 {
			return fmt.Sprintf("_fari_float_guard(abs(%s), %s)", v, sc.floatPolicyExpr(vt))
		}
		if vt != nil && ir.IsSignedInt(vt) {
			return fmt.Sprintf("_fari_int_abs(%s, %s, %s)", pyQuote(string(vt.Kind)), v, pyQuote(string(pol)))
		}
		return fmt.Sprintf("abs(%s)", v)
	}
	return v
}

func (sc *fnScope) emitBinary(e *ir.Expr, targetType *ir.Type) string {
	if e.BinOp == ir.OpAnd {
		lv := sc.emitExpr(e.Left, ir.TBool())
		res := sc.em.nextTemp("and")
		sc.line("%s = False", res)
		sc.line("if %s:", lv)
		sc.indent++
		rv := sc.emitExpr(e.Right, ir.TBool())
		sc.line("%s = bool(%s)", res, rv)
		sc.indent--
		return res
	}
	if e.BinOp == ir.OpOr {
		lv := sc.emitExpr(e.Left, ir.TBool())
		res := sc.em.nextTemp("or")
		sc.line("%s = True", res)
		sc.line("if not (%s):", lv)
		sc.indent++
		rv := sc.emitExpr(e.Right, ir.TBool())
		sc.line("%s = bool(%s)", res, rv)
		sc.indent--
		return res
	}

	lt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Left))
	rt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Right))
	numT := lt
	if numT == nil {
		numT = rt
	}
	if numT == nil {
		numT = targetType
	}
	lv := sc.emitExpr(e.Left, numT)
	rv := sc.emitExpr(e.Right, numT)

	switch e.BinOp {
	case ir.OpEq:
		return fmt.Sprintf("_fari_eq(%s, %s)", lv, rv)
	case ir.OpNe:
		return fmt.Sprintf("(not _fari_eq(%s, %s))", lv, rv)
	case ir.OpLt:
		return fmt.Sprintf("(_fari_cmp(%s, %s) < 0)", lv, rv)
	case ir.OpLe:
		return fmt.Sprintf("(_fari_cmp(%s, %s) <= 0)", lv, rv)
	case ir.OpGt:
		return fmt.Sprintf("(_fari_cmp(%s, %s) > 0)", lv, rv)
	case ir.OpGe:
		return fmt.Sprintf("(_fari_cmp(%s, %s) >= 0)", lv, rv)
	}

	pol := e.Overflow
	if pol == "" {
		pol = ir.OverflowChecked
	}

	if numT != nil && numT.Kind == ir.TypeFixed {
		rnd := e.Rounding
		if rnd == "" {
			rnd = numT.Rounding
		}
		if rnd == "" {
			rnd = ir.RoundHalfEven
		}
		switch e.BinOp {
		case ir.OpAdd:
			return fmt.Sprintf("_fari_fixed_add(%s, %s, %s, %s)", lv, rv, pyQuote(string(rnd)), pyQuote(string(pol)))
		case ir.OpSub:
			return fmt.Sprintf("_fari_fixed_sub(%s, %s, %s, %s)", lv, rv, pyQuote(string(rnd)), pyQuote(string(pol)))
		case ir.OpMul:
			return fmt.Sprintf("_fari_fixed_mul(%s, %s, %s, %s)", lv, rv, pyQuote(string(rnd)), pyQuote(string(pol)))
		case ir.OpDiv:
			return fmt.Sprintf("_fari_fixed_div(%s, %s, %s, %s)", lv, rv, pyQuote(string(rnd)), pyQuote(string(pol)))
		case ir.OpMod:
			return fmt.Sprintf("_fari_fixed_mod(%s, %s, %s)", lv, rv, pyQuote(string(pol)))
		}
	}

	if numT != nil && numT.Kind == ir.TypeFloat64 {
		ft := sc.floatPolicyExpr(numT)
		switch e.BinOp {
		case ir.OpAdd:
			return fmt.Sprintf("_fari_float_guard((%s) + (%s), %s)", lv, rv, ft)
		case ir.OpSub:
			return fmt.Sprintf("_fari_float_guard((%s) - (%s), %s)", lv, rv, ft)
		case ir.OpMul:
			return fmt.Sprintf("_fari_float_guard((%s) * (%s), %s)", lv, rv, ft)
		case ir.OpDiv:
			return fmt.Sprintf("_fari_float_guard((%s) / (%s), %s)", lv, rv, ft)
		}
	}

	if numT == nil || !ir.IsInt(numT) {
		numT = ir.TInt64()
	}
	ks := pyQuote(string(numT.Kind))
	ps := pyQuote(string(pol))
	switch e.BinOp {
	case ir.OpAdd:
		return fmt.Sprintf("_fari_int_add(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpSub:
		return fmt.Sprintf("_fari_int_sub(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpMul:
		return fmt.Sprintf("_fari_int_mul(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpDiv:
		return fmt.Sprintf("_fari_int_div(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpMod:
		return fmt.Sprintf("_fari_int_mod(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpBitAnd:
		return fmt.Sprintf("_fari_bit_and(%s, %s, %s)", ks, lv, rv)
	case ir.OpBitOr:
		return fmt.Sprintf("_fari_bit_or(%s, %s, %s)", ks, lv, rv)
	case ir.OpBitXor:
		return fmt.Sprintf("_fari_bit_xor(%s, %s, %s)", ks, lv, rv)
	case ir.OpShl:
		return fmt.Sprintf("_fari_bit_shl(%s, %s, %s)", ks, lv, rv)
	case ir.OpShr:
		return fmt.Sprintf("_fari_bit_shr(%s, %s, %s)", ks, lv, rv)
	}
	return "None"
}

func (sc *fnScope) emitCast(e *ir.Expr, targetType *ir.Type) string {
	srcT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Value))
	val := sc.emitExpr(e.Value, srcT)
	if targetType == nil {
		return val
	}
	pol := e.Overflow
	if pol == "" {
		pol = ir.OverflowChecked
	}
	if targetType.Kind == ir.TypeResult {
		inner := sc.em.resolveType(targetType.Elem)
		errExpr := sc.defaultErrExpr(targetType.Err)
		tmp := sc.em.nextTemp("cast")
		sc.line("try:")
		sc.indent++
		conv := sc.convertValue(val, srcT, inner, pol)
		sc.line("%s = _fari_ok(%s)", tmp, conv)
		sc.indent--
		sc.line("except Exception:")
		sc.indent++
		sc.line("%s = _fari_err(%s)", tmp, errExpr)
		sc.indent--
		return tmp
	}
	return sc.convertValue(val, srcT, targetType, pol)
}

func (sc *fnScope) convertValue(val string, srcT, dstT *ir.Type, pol ir.OverflowPolicy) string {
	if dstT == nil {
		return val
	}
	if ir.EqualType(srcT, dstT) {
		return val
	}
	if ir.IsInt(dstT) {
		if srcT != nil && srcT.Kind == ir.TypeFloat64 {
			return fmt.Sprintf("_fari_fit_int(%s, int(%s), %s)", pyQuote(string(dstT.Kind)), val, pyQuote(string(pol)))
		}
		if srcT != nil && srcT.Kind == ir.TypeFixed {
			return fmt.Sprintf("_fari_fit_int(%s, _fari_trunc_div(%s.value, 10 ** %s.scale), %s)", pyQuote(string(dstT.Kind)), val, val, pyQuote(string(pol)))
		}
		return fmt.Sprintf("_fari_fit_int(%s, _fari_as_int(%s, %s), %s)", pyQuote(string(dstT.Kind)), pyQuote(string(dstT.Kind)), val, pyQuote(string(pol)))
	}
	if dstT.Kind == ir.TypeFloat64 {
		return fmt.Sprintf("_fari_float_guard(float(%s), %s)", val, sc.floatPolicyExpr(dstT))
	}
	if dstT.Kind == ir.TypeTimestamp && srcT != nil && srcT.Kind == ir.TypeTimestamp {
		return fmt.Sprintf("_fari_time_make(\"timestamp\", _fari_scale_unit(%s.value, %s.unit, %s), %s)", val, val, pyQuote(string(dstT.Unit)), pyQuote(string(dstT.Unit)))
	}
	if dstT.Kind == ir.TypeDuration && srcT != nil && srcT.Kind == ir.TypeDuration {
		return fmt.Sprintf("_fari_time_make(\"duration\", _fari_scale_unit(%s.value, %s.unit, %s), %s)", val, val, pyQuote(string(dstT.Unit)), pyQuote(string(dstT.Unit)))
	}
	if dstT.Kind == ir.TypeSeq {
		tmp := sc.em.nextTemp("seqc")
		sc.line("%s = list(%s)", tmp, val)
		if dstT.Max > 0 {
			sc.line("if len(%s) < %d or len(%s) > %d: _fari_fail(\"F5-BOUND\", \"cast seq out of bounds\")", tmp, dstT.Min, tmp, dstT.Max)
		}
		return tmp
	}
	if dstT.Kind == ir.TypeUtf8 && dstT.Max > 0 {
		tmp := sc.em.nextTemp("strc")
		sc.line("%s = len(%s.encode(\"utf-8\"))", tmp, val)
		sc.line("if %s < %d or %s > %d: _fari_fail(\"F5-BOUND\", \"cast utf8 out of bounds\")", tmp, dstT.Min, tmp, dstT.Max)
		return val
	}
	if dstT.Kind == ir.TypeBytes && dstT.Max > 0 {
		sc.line("if len(%s) < %d or len(%s) > %d: _fari_fail(\"F5-BOUND\", \"cast bytes out of bounds\")", val, dstT.Min, val, dstT.Max)
	}
	return val
}

func (sc *fnScope) defaultErrExpr(errT *ir.Type) string {
	et := sc.em.resolveType(errT)
	if et == nil || et.Kind == ir.TypeUnit {
		return "None"
	}
	switch et.Kind {
	case ir.TypeBool:
		return "False"
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return "1"
	case ir.TypeUtf8:
		return `"error"`
	case ir.TypeBytes:
		return `b"err"`
	case ir.TypeChoice:
		if len(et.Variants) > 0 {
			v := et.Variants[0]
			cname := choiceVariantClass(et.Name, v.Name)
			parts := make([]string, len(v.Fields))
			for i, f := range v.Fields {
				parts[i] = fmt.Sprintf("%s=%s", f.Name, sc.defaultErrExpr(f.Type))
			}
			return fmt.Sprintf("%s(%s)", cname, strings.Join(parts, ", "))
		}
	case ir.TypeRecord:
		if et.Name != "" && sc.em.prog.LookupType(et.Name) != nil {
			parts := make([]string, len(et.Fields))
			for i, f := range et.Fields {
				parts[i] = fmt.Sprintf("%s=%s", f.Name, sc.defaultErrExpr(f.Type))
			}
			return fmt.Sprintf("%s(%s)", et.Name, strings.Join(parts, ", "))
		}
		parts := make([]string, len(et.Fields))
		for i, f := range et.Fields {
			parts[i] = fmt.Sprintf("%s: %s", pyQuote(f.Name), sc.defaultErrExpr(f.Type))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return `"error"`
}

func (sc *fnScope) emitFold(e *ir.Expr, targetType *ir.Type) string {
	seqExpr := sc.emitExpr(e.Target, nil)
	seqT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
	accT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Init))
	if accT == nil {
		accT = targetType
	}
	initExpr := sc.emitExpr(e.Init, accT)

	maxSteps := e.MaxSteps
	if sc.em.prog.Profile.MaxLoopSteps > 0 && (maxSteps == 0 || sc.em.prog.Profile.MaxLoopSteps < maxSteps) {
		maxSteps = sc.em.prog.Profile.MaxLoopSteps
	}
	seqVar := sc.em.nextTemp("fseq")
	sc.line("%s = %s", seqVar, seqExpr)
	if maxSteps > 0 {
		sc.line("if len(%s) > %d: _fari_fail(\"F5-BOUND\", f\"fold input length {len(%s)} exceeds max steps %d\")",
			seqVar, maxSteps, seqVar, maxSteps)
	}
	if seqT != nil && seqT.Kind == ir.TypeSeq && seqT.Max > 0 {
		sc.line("if len(%s) > %d: _fari_fail(\"F5-BOUND\", \"fold seq exceeds declared max %d\")",
			seqVar, seqT.Max, seqT.Max)
	}

	accVar := sc.em.nextTemp("facc")
	idxVar := sc.em.nextTemp("fidx")
	lbl := sc.em.nextLabel("fold")
	sc.line("%s = %s", accVar, initExpr)
	sc.loopStack = append(sc.loopStack, &loopFrame{
		pyLabel: lbl,
		isFold:  true,
		accVar:  accVar,
		accType: accT,
	})
	sc.line("for %s in range(len(%s)):", idxVar, seqVar)
	sc.indent++
	sc.line("try:")
	sc.indent++
	pv, pt := sc.pushScope()
	if e.ElemVar != "" {
		var elemT *ir.Type
		if seqT != nil {
			elemT = seqT.Elem
		}
		pe := sc.bindVar(e.ElemVar, elemT)
		sc.line("%s = %s[%s]", pe, seqVar, idxVar)
	}
	if e.AccVar != "" {
		pa := sc.bindVar(e.AccVar, accT)
		sc.line("%s = %s", pa, accVar)
	}
	if e.IndexVar != "" {
		pi := sc.bindVar(e.IndexVar, ir.TUInt64())
		sc.line("%s = %s", pi, idxVar)
	}
	stepVal := sc.emitExpr(e.Step, accT)
	sc.line("%s = %s", accVar, stepVal)
	sc.popScope(pv, pt)
	sc.indent--
	sc.line("except _FariLoopSignal as _sig:")
	sc.indent++
	sc.line("if _sig.label != %s: raise", pyQuote(lbl))
	sc.line("if _sig.is_break: break")
	sc.line("continue")
	sc.indent--
	sc.indent--
	sc.loopStack = sc.loopStack[:len(sc.loopStack)-1]
	return accVar
}

func (sc *fnScope) emitFoldControl(e *ir.Expr) string {
	var frame *loopFrame
	for i := len(sc.loopStack) - 1; i >= 0; i-- {
		if sc.loopStack[i].isFold {
			frame = sc.loopStack[i]
			break
		}
	}
	if frame == nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrType, e.Span, "%s outside fold", e.Kind))
		return "None"
	}
	v := sc.emitExpr(e.Value, frame.accType)
	sc.line("%s = %s", frame.accVar, v)
	isInnermost := len(sc.loopStack) > 0 && sc.loopStack[len(sc.loopStack)-1] == frame
	if isInnermost {
		if e.Kind == ir.ExprFoldBreak {
			sc.line("break")
		} else {
			sc.line("continue")
		}
	} else {
		sc.line("raise _FariLoopSignal(%s, %t)", pyQuote(frame.pyLabel), e.Kind == ir.ExprFoldBreak)
	}
	return frame.accVar
}

func (sc *fnScope) emitRepeatExpr(e *ir.Expr, targetType *ir.Type) string {
	pv, pt := sc.pushScope()
	initVars := make([]string, len(e.Inits))
	initTypes := make([]*ir.Type, len(e.Inits))
	for i, b := range e.Inits {
		bt := b.Type
		if bt == nil {
			bt = sc.em.inferExpr(sc.types, b.Value)
		} else {
			bt = sc.em.resolveType(bt)
		}
		iv := sc.emitExpr(b.Value, bt)
		pn := sc.bindVar(b.Name, bt)
		initVars[i] = pn
		initTypes[i] = bt
		sc.line("%s = %s", pn, iv)
	}
	resType := targetType
	if resType == nil || resType.Kind == ir.TypeUnit || resType.Kind == ir.TypeNever {
		if inf := sc.em.resolveType(sc.em.inferExpr(sc.types, e)); inf != nil && inf.Kind != ir.TypeUnit && inf.Kind != ir.TypeNever {
			resType = inf
		}
	}
	lbl := sc.em.nextLabel("rep")
	resVar := sc.em.nextTemp("rep_res")
	brokeVar := sc.em.nextTemp("rep_brk")
	sc.line("%s = None", resVar)
	sc.line("%s = False", brokeVar)
	max := e.MaxIters
	if max == 0 {
		max = sc.em.prog.Profile.MaxLoopSteps
	}
	sc.loopStack = append(sc.loopStack, &loopFrame{
		pyLabel:  lbl,
		fariName: e.Label,
		resVar:   resVar,
		resType:  resType,
		vars:     initVars,
		varTypes: initTypes,
		brokeVar: brokeVar,
	})
	iterVar := sc.em.nextTemp("rit")
	sc.line("for %s in range(%d):", iterVar, max)
	sc.indent++
	sc.line("try:")
	sc.indent++
	bt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Body))
	bVal := sc.emitExpr(e.Body, resType)
	if resType == nil || resType.Kind == ir.TypeUnit || resType.Kind == ir.TypeNever || (bt != nil && (bt.Kind == ir.TypeUnit || bt.Kind == ir.TypeNever)) {
		sc.line("_ = %s", bVal)
	} else {
		sc.line("%s = %s", resVar, bVal)
	}
	sc.indent--
	sc.line("except _FariLoopSignal as _sig:")
	sc.indent++
	sc.line("if _sig.label != %s: raise", pyQuote(lbl))
	sc.line("if _sig.is_break: break")
	sc.line("continue")
	sc.indent--
	sc.indent--
	sc.loopStack = sc.loopStack[:len(sc.loopStack)-1]
	sc.popScope(pv, pt)
	if resType != nil && resType.Kind != ir.TypeUnit && resType.Kind != ir.TypeNever {
		if bt != nil && (bt.Kind == ir.TypeUnit || bt.Kind == ir.TypeNever) {
			sc.line("if not %s: _fari_fail(\"F5-BOUND\", \"repeat exited after MaxIters without break value\")", brokeVar)
		}
	}
	return resVar
}

func (sc *fnScope) findLoop(label string) *loopFrame {
	if label == "" {
		for i := len(sc.loopStack) - 1; i >= 0; i-- {
			if !sc.loopStack[i].isFold {
				return sc.loopStack[i]
			}
		}
		return nil
	}
	for i := len(sc.loopStack) - 1; i >= 0; i-- {
		if !sc.loopStack[i].isFold && sc.loopStack[i].fariName == label {
			return sc.loopStack[i]
		}
	}
	return nil
}

func (sc *fnScope) emitLoopControl(e *ir.Expr) string {
	frame := sc.findLoop(e.Label)
	if frame == nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrType, e.Span, "%s without enclosing repeat loop", e.Kind))
		return "None"
	}
	isInnermost := len(sc.loopStack) > 0 && sc.loopStack[len(sc.loopStack)-1] == frame
	if e.Kind == ir.ExprBreak {
		if frame.resVar != "" {
			if e.Value != nil {
				v := sc.emitExpr(e.Value, frame.resType)
				sc.line("%s = %s", frame.resVar, v)
			} else {
				sc.line("%s = None", frame.resVar)
			}
		}
		if frame.brokeVar != "" {
			sc.line("%s = True", frame.brokeVar)
		}
		if isInnermost {
			sc.line("break")
		} else {
			sc.line("raise _FariLoopSignal(%s, True)", pyQuote(frame.pyLabel))
		}
		return "None"
	}
	if len(e.Args) > 0 && len(frame.vars) == len(e.Args) {
		tmps := make([]string, len(e.Args))
		for i, a := range e.Args {
			var vt *ir.Type
			if i < len(frame.varTypes) {
				vt = frame.varTypes[i]
			}
			valExpr := sc.emitExpr(a, vt)
			tmp := sc.em.nextTemp("cont")
			sc.line("%s = %s", tmp, valExpr)
			tmps[i] = tmp
		}
		for i, v := range frame.vars {
			sc.line("%s = %s", v, tmps[i])
		}
	}
	if isInnermost {
		sc.line("continue")
	} else {
		sc.line("raise _FariLoopSignal(%s, False)", pyQuote(frame.pyLabel))
	}
	return "None"
}

func (sc *fnScope) emitMatchExpr(e *ir.Expr, targetType *ir.Type) string {
	scrut := e.Target
	if scrut == nil {
		scrut = e.Value
	}
	scrutT := sc.em.resolveType(sc.em.inferExpr(sc.types, scrut))
	scrutVar := sc.em.nextTemp("ms")
	sc.line("%s = %s", scrutVar, sc.emitExpr(scrut, scrutT))

	resVar := sc.em.nextTemp("mr")
	matchedVar := sc.em.nextTemp("mmatched")
	sc.line("%s = None", resVar)
	sc.line("%s = False", matchedVar)

	for _, arm := range e.Arms {
		sc.line("if not %s:", matchedVar)
		sc.indent++
		pv, pt := sc.pushScope()
		conds := make([]string, 0, 4)
		bindings := make([]string, 0, 4)
		sc.compilePattern(arm.Pattern, scrutVar, scrutT, &conds, &bindings)
		condExpr := "True"
		if len(conds) > 0 {
			condExpr = strings.Join(conds, " and ")
		}
		sc.line("if %s:", condExpr)
		sc.indent++
		if len(bindings) == 0 && arm.Guard == nil {
			sc.line("%s = True", matchedVar)
			bodyVal := sc.emitExpr(arm.Body, targetType)
			sc.line("%s = %s", resVar, bodyVal)
		} else {
			for _, bstmt := range bindings {
				sc.line("%s", bstmt)
			}
			guardOK := "True"
			if arm.Guard != nil {
				guardOK = sc.emitExpr(arm.Guard, ir.TBool())
			}
			sc.line("if %s:", guardOK)
			sc.indent++
			sc.line("%s = True", matchedVar)
			bodyVal := sc.emitExpr(arm.Body, targetType)
			sc.line("%s = %s", resVar, bodyVal)
			sc.indent--
		}
		sc.indent--
		sc.popScope(pv, pt)
		sc.indent--
	}
	sc.line("if not %s: _fari_fail(\"F5-COVER\", \"non-exhaustive match at runtime\")", matchedVar)
	return resVar
}

func (sc *fnScope) emitMatchStmt(st *ir.Stmt) {
	scrut := st.Expr
	if scrut == nil {
		scrut = st.Value
	}
	scrutT := sc.em.resolveType(sc.em.inferExpr(sc.types, scrut))
	scrutVar := sc.em.nextTemp("sms")
	sc.line("%s = %s", scrutVar, sc.emitExpr(scrut, scrutT))
	matchedVar := sc.em.nextTemp("smatched")
	sc.line("%s = False", matchedVar)
	for _, arm := range st.Arms {
		sc.line("if not %s:", matchedVar)
		sc.indent++
		pv, pt := sc.pushScope()
		conds := make([]string, 0, 4)
		bindings := make([]string, 0, 4)
		sc.compilePattern(arm.Pattern, scrutVar, scrutT, &conds, &bindings)
		condExpr := "True"
		if len(conds) > 0 {
			condExpr = strings.Join(conds, " and ")
		}
		sc.line("if %s:", condExpr)
		sc.indent++
		for _, bstmt := range bindings {
			sc.line("%s", bstmt)
		}
		guardOK := "True"
		if arm.Guard != nil {
			guardOK = sc.emitExpr(arm.Guard, ir.TBool())
		}
		sc.line("if %s:", guardOK)
		sc.indent++
		sc.line("%s = True", matchedVar)
		bv := sc.emitExpr(arm.Body, nil)
		sc.line("_ = %s", bv)
		sc.indent--
		sc.indent--
		sc.popScope(pv, pt)
		sc.indent--
	}
	sc.line("if not %s: _fari_fail(\"F5-COVER\", \"non-exhaustive match stmt at runtime\")", matchedVar)
}

func (sc *fnScope) compilePattern(p *ir.Pattern, valExpr string, valT *ir.Type, conds *[]string, bindings *[]string) {
	if p == nil {
		return
	}
	rt := sc.em.resolveType(valT)
	switch p.Kind {
	case ir.PatWildcard:
		return
	case ir.PatVar:
		pn := sc.bindVar(p.Name, rt)
		*bindings = append(*bindings, fmt.Sprintf("%s = %s", pn, valExpr))
	case ir.PatConst:
		cv := sc.emitConst(p.Const, rt)
		*conds = append(*conds, fmt.Sprintf("_fari_eq(%s, %s)", valExpr, cv))
	case ir.PatRange:
		lo := sc.emitConst(p.Low, rt)
		hi := sc.emitConst(p.High, rt)
		*conds = append(*conds, fmt.Sprintf("(_fari_cmp(%s, %s) >= 0 and _fari_cmp(%s, %s) <= 0)", valExpr, lo, valExpr, hi))
	case ir.PatTuple:
		*conds = append(*conds, fmt.Sprintf("isinstance(%s, tuple) and len(%s) == %d", valExpr, valExpr, len(p.Sub)))
		for i, sub := range p.Sub {
			var elT *ir.Type
			if rt != nil && rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
				elT = rt.Elems[i]
			}
			sc.compilePattern(sub, fmt.Sprintf("%s[%d]", valExpr, i), elT, conds, bindings)
		}
	case ir.PatRecord:
		fmap := map[string]*ir.Type{}
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				fmap[f.Name] = f.Type
			}
		}
		for _, fp := range p.Fields {
			sc.compilePattern(fp.Pattern, fmt.Sprintf("_fari_field(%s, %s)", valExpr, pyQuote(fp.Name)), fmap[fp.Name], conds, bindings)
		}
	case ir.PatChoice:
		if (rt == nil || rt.Kind != ir.TypeChoice) && p.TypeName != "" {
			rt = sc.em.resolveType(ir.TNamed(p.TypeName))
		}
		*conds = append(*conds, fmt.Sprintf("getattr(%s, \"__fari_variant__\", getattr(%s, \"tag\", None)) == %s", valExpr, valExpr, pyQuote(p.Name)))
		var vdecl *ir.VariantDecl
		if rt != nil && rt.Kind == ir.TypeChoice {
			for i := range rt.Variants {
				if rt.Variants[i].Name == p.Name {
					vdecl = &rt.Variants[i]
					break
				}
			}
		}
		fmap := map[string]*ir.Type{}
		if vdecl != nil {
			for _, f := range vdecl.Fields {
				fmap[f.Name] = f.Type
			}
			for i, sub := range p.Sub {
				if i < len(vdecl.Fields) {
					fname := vdecl.Fields[i].Name
					sc.compilePattern(sub, fmt.Sprintf("_fari_field(%s, %s)", valExpr, pyQuote(fname)), vdecl.Fields[i].Type, conds, bindings)
				}
			}
		}
		for _, fp := range p.Fields {
			sc.compilePattern(fp.Pattern, fmt.Sprintf("_fari_field(%s, %s)", valExpr, pyQuote(fp.Name)), fmap[fp.Name], conds, bindings)
		}
	case ir.PatSome:
		*conds = append(*conds, fmt.Sprintf("isinstance(%s, FariSome)", valExpr))
		if len(p.Sub) > 0 {
			var elT *ir.Type
			if rt != nil && rt.Kind == ir.TypeOption {
				elT = rt.Elem
			}
			sc.compilePattern(p.Sub[0], valExpr+".value", elT, conds, bindings)
		}
	case ir.PatNone:
		*conds = append(*conds, fmt.Sprintf("isinstance(%s, FariNone)", valExpr))
	case ir.PatOk:
		*conds = append(*conds, fmt.Sprintf("isinstance(%s, FariOk)", valExpr))
		if len(p.Sub) > 0 {
			var elT *ir.Type
			if rt != nil && rt.Kind == ir.TypeResult {
				elT = rt.Elem
			}
			sc.compilePattern(p.Sub[0], valExpr+".value", elT, conds, bindings)
		}
	case ir.PatErr:
		*conds = append(*conds, fmt.Sprintf("isinstance(%s, FariErr)", valExpr))
		if len(p.Sub) > 0 {
			var errT *ir.Type
			if rt != nil && rt.Kind == ir.TypeResult {
				errT = rt.Err
			}
			sc.compilePattern(p.Sub[0], valExpr+".error", errT, conds, bindings)
		}
	case ir.PatJsonPresence:
		state := p.Name
		if state == "" {
			state = string(p.JsonState)
		}
		if rt != nil && rt.Kind == ir.TypeJsonPresence {
			switch state {
			case "missing", "null":
				*conds = append(*conds, fmt.Sprintf("isinstance(%s, FariJsonPresence) and %s.state == %s", valExpr, valExpr, pyQuote(state)))
			default:
				*conds = append(*conds, fmt.Sprintf("isinstance(%s, FariJsonPresence) and %s.state == \"value\"", valExpr, valExpr))
				if len(p.Sub) > 0 {
					sc.compilePattern(p.Sub[0], valExpr+".value", rt.Elem, conds, bindings)
				}
			}
		} else {
			*conds = append(*conds, fmt.Sprintf("isinstance(%s, FariJsonValue) and %s.kind == %s", valExpr, valExpr, pyQuote(state)))
			if len(p.Sub) > 0 {
				innerExpr := valExpr
				if state == "bool" || state == "number" || state == "string" {
					innerExpr = valExpr + ".value"
				} else if state == "array" {
					innerExpr = fmt.Sprintf("list(%s.value)", valExpr)
				}
				sc.compilePattern(p.Sub[0], innerExpr, rt, conds, bindings)
			}
		}
	}
}

func (sc *fnScope) wrapCallablePy(callableExpr string, isClosure bool, arity int) string {
	if isClosure {
		if arity == 2 {
			return fmt.Sprintf("(lambda a, b: _fari_call_closure(%s, a, b))", callableExpr)
		}
		return fmt.Sprintf("(lambda a: _fari_call_closure(%s, a))", callableExpr)
	}
	return callableExpr
}

func (sc *fnScope) emitCollOp(e *ir.Expr, targetType *ir.Type) string {
	tgtT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
	outMode := "plain"
	errExpr := "None"
	var outMax uint64
	if targetType != nil {
		if targetType.Kind == ir.TypeResult {
			outMode = "result"
			errExpr = sc.defaultErrExpr(targetType.Err)
			inner := sc.em.resolveType(targetType.Elem)
			if inner != nil {
				outMax = inner.Max
			}
		} else if targetType.Kind == ir.TypeOption {
			outMode = "option"
		} else {
			outMax = targetType.Max
		}
	}

	switch e.CollOp {
	case ir.CollMapNew:
		return fmt.Sprintf("_fari_map_new(%d)", e.Capacity)
	case ir.CollSetNew:
		return fmt.Sprintf("_fari_set_new(%d)", e.Capacity)
	case ir.CollQueueNew:
		return fmt.Sprintf("_fari_queue_new(%d)", e.Capacity)
	case ir.CollPQueueNew:
		ord := ir.OrderAsc
		if targetType != nil && targetType.Kind == ir.TypePQueue && targetType.Order != "" {
			ord = targetType.Order
		}
		return fmt.Sprintf("_fari_pqueue_new(%d, %s)", e.Capacity, pyQuote(string(ord)))
	case ir.CollArenaNew:
		aname := "arena"
		if targetType != nil && targetType.Kind == ir.TypeArena && targetType.Name != "" {
			aname = targetType.Name
		}
		return fmt.Sprintf("_fari_arena_new(%s, %d)", pyQuote(aname), e.Capacity)
	}

	tgt := sc.emitExpr(e.Target, tgtT)
	switch e.CollOp {
	case ir.CollSeqLen:
		return fmt.Sprintf("len(%s)", tgt)
	case ir.CollSeqGet:
		return fmt.Sprintf("_fari_seq_get(%s, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), pyQuote(outMode), errExpr)
	case ir.CollSeqSlice:
		return fmt.Sprintf("_fari_seq_slice(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), sc.emitExpr(e.Args[1], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollSeqAppend:
		return fmt.Sprintf("_fari_seq_append(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollSeqConcat:
		return fmt.Sprintf("_fari_seq_concat(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollSeqReverse:
		return fmt.Sprintf("_fari_seq_reverse(%s)", tgt)
	case ir.CollSeqDistinct:
		return fmt.Sprintf("_fari_seq_distinct(%s)", tgt)
	case ir.CollSeqMap, ir.CollSeqFilter, ir.CollSeqPartition, ir.CollSeqSort:
		return sc.emitHigherOrderSeqOp(e, tgt, tgtT)
	case ir.CollSeqZip:
		return fmt.Sprintf("_fari_seq_zip(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)

	case ir.CollMapGet:
		return fmt.Sprintf("_fari_map_get(%s, %s)", tgt, sc.emitExpr(e.Args[0], nil))
	case ir.CollMapHas:
		return fmt.Sprintf("_fari_map_has(%s, %s)", tgt, sc.emitExpr(e.Args[0], nil))
	case ir.CollMapPut:
		return fmt.Sprintf("_fari_map_put(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), sc.emitExpr(e.Args[1], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollMapDelete:
		return fmt.Sprintf("_fari_map_delete(%s, %s)", tgt, sc.emitExpr(e.Args[0], nil))
	case ir.CollMapKeys:
		return fmt.Sprintf("_fari_map_keys(%s)", tgt)
	case ir.CollMapEntries:
		return fmt.Sprintf("_fari_map_entries(%s)", tgt)
	case ir.CollMapLen:
		return fmt.Sprintf("_fari_map_len(%s)", tgt)

	case ir.CollSetHas:
		return fmt.Sprintf("_fari_set_has(%s, %s)", tgt, sc.emitExpr(e.Args[0], nil))
	case ir.CollSetAdd:
		return fmt.Sprintf("_fari_set_add(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollSetRemove:
		return fmt.Sprintf("_fari_set_remove(%s, %s)", tgt, sc.emitExpr(e.Args[0], nil))
	case ir.CollSetUnion:
		return fmt.Sprintf("_fari_set_union(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollSetIntersect:
		return fmt.Sprintf("_fari_set_intersect(%s, %s, %d)", tgt, sc.emitExpr(e.Args[0], nil), outMax)
	case ir.CollSetDiff:
		return fmt.Sprintf("_fari_set_diff(%s, %s, %d)", tgt, sc.emitExpr(e.Args[0], nil), outMax)
	case ir.CollSetItems:
		return fmt.Sprintf("_fari_set_items(%s)", tgt)
	case ir.CollSetLen:
		return fmt.Sprintf("_fari_set_len(%s)", tgt)

	case ir.CollQueuePush:
		return fmt.Sprintf("_fari_queue_push(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollQueuePop:
		return fmt.Sprintf("_fari_queue_pop(%s, %s)", tgt, pyQuote(sc.detectPopShape(targetType)))
	case ir.CollQueuePeek:
		return fmt.Sprintf("_fari_queue_peek(%s)", tgt)
	case ir.CollQueueLen:
		return fmt.Sprintf("_fari_queue_len(%s)", tgt)

	case ir.CollPQueuePush:
		elem := sc.emitExpr(e.Args[0], nil)
		prio := "None"
		hasPrio := "False"
		if len(e.Args) > 1 {
			prio = sc.emitExpr(e.Args[1], nil)
			hasPrio = "True"
		}
		return fmt.Sprintf("_fari_pqueue_push(%s, %s, %s, %s, %d, %s, %s)", tgt, elem, prio, hasPrio, outMax, pyQuote(outMode), errExpr)
	case ir.CollPQueuePop:
		withPrio := "False"
		if tgtT != nil && tgtT.Priority != nil {
			withPrio = "True"
		}
		return fmt.Sprintf("_fari_pqueue_pop(%s, %s, %s)", tgt, withPrio, pyQuote(sc.detectPopShape(targetType)))
	case ir.CollPQueuePeek:
		withPrio := "False"
		if tgtT != nil && tgtT.Priority != nil {
			withPrio = "True"
		}
		return fmt.Sprintf("_fari_pqueue_peek(%s, %s)", tgt, withPrio)
	case ir.CollPQueueLen:
		return fmt.Sprintf("_fari_pqueue_len(%s)", tgt)

	case ir.CollArenaAlloc:
		elem := sc.emitExpr(e.Args[0], nil)
		shape := "result_ref"
		errVal := "None"
		if targetType != nil {
			if targetType.Kind == ir.TypeTuple && len(targetType.Elems) == 2 && targetType.Elems[1].Kind == ir.TypeResult {
				shape = "pair_result"
				errVal = sc.defaultErrExpr(targetType.Elems[1].Err)
			} else if targetType.Kind == ir.TypeResult {
				errVal = sc.defaultErrExpr(targetType.Err)
				inner := sc.em.resolveType(targetType.Elem)
				if inner != nil && inner.Kind == ir.TypeTuple {
					shape = "result_pair"
				}
			}
		}
		return fmt.Sprintf("_fari_arena_alloc(%s, %s, %s, %s)", tgt, elem, pyQuote(shape), errVal)
	case ir.CollArenaGet:
		return fmt.Sprintf("_fari_arena_get(%s, %s)", tgt, sc.emitExpr(e.Args[0], nil))
	case ir.CollArenaSet:
		isRes := "False"
		errVal := "None"
		if targetType != nil && targetType.Kind == ir.TypeResult {
			isRes = "True"
			errVal = sc.defaultErrExpr(targetType.Err)
		}
		return fmt.Sprintf("_fari_arena_set(%s, %s, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), sc.emitExpr(e.Args[1], nil), isRes, errVal)
	case ir.CollArenaLen:
		return fmt.Sprintf("_fari_arena_len(%s)", tgt)
	}
	return "None"
}

func (sc *fnScope) detectPopShape(t *ir.Type) string {
	if t == nil {
		return "pair"
	}
	if t.Kind == ir.TypeOption {
		if t.Elem != nil && t.Elem.Kind == ir.TypeTuple && len(t.Elem.Elems) == 2 {
			second := sc.em.resolveType(t.Elem.Elems[1])
			if second != nil && (second.Kind == ir.TypeQueue || second.Kind == ir.TypePQueue) {
				return "option_pair"
			}
		}
		return "option"
	}
	return "pair"
}

func (sc *fnScope) emitHigherOrderSeqOp(e *ir.Expr, tgt string, tgtT *ir.Type) string {
	ord := ir.OrderAsc
	if e.SortOrder != "" {
		ord = e.SortOrder
	}
	var callExpr string
	isClosure := false
	arity := 1
	if e.Closure != nil {
		callExpr = sc.emitExpr(e.Closure, nil)
		isClosure = true
		ct := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Closure))
		if ct != nil && ct.Kind == ir.TypeClosure && len(ct.Params) == 2 {
			arity = 2
		}
	} else if e.KeyFn != nil {
		callExpr = sc.emitExpr(e.KeyFn, nil)
		kt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.KeyFn))
		if kt != nil && kt.Kind == ir.TypeClosure {
			isClosure = true
			if len(kt.Params) == 2 {
				arity = 2
			}
		} else if e.KeyFn.Kind == ir.ExprVar && sc.em.prog.LookupFunc(e.KeyFn.Name) != nil {
			fd := sc.em.prog.LookupFunc(e.KeyFn.Name)
			callExpr = fd.Name
			if len(fd.Params) == 2 {
				arity = 2
			}
		}
	} else if e.Name != "" {
		callExpr = e.Name
		if fd := sc.em.prog.LookupFunc(e.Name); fd != nil && len(fd.Params) == 2 {
			arity = 2
		}
	}

	switch e.CollOp {
	case ir.CollSeqMap:
		return fmt.Sprintf("_fari_seq_map(%s, %s)", tgt, sc.wrapCallablePy(callExpr, isClosure, 1))
	case ir.CollSeqFilter:
		return fmt.Sprintf("_fari_seq_filter(%s, %s)", tgt, sc.wrapCallablePy(callExpr, isClosure, 1))
	case ir.CollSeqPartition:
		return fmt.Sprintf("_fari_seq_partition(%s, %s)", tgt, sc.wrapCallablePy(callExpr, isClosure, 1))
	case ir.CollSeqSort:
		if callExpr == "" {
			return fmt.Sprintf("_fari_seq_sort(%s, %s, None, \"default\")", tgt, pyQuote(string(ord)))
		}
		sortKind := "key"
		if arity == 2 {
			sortKind = "cmp"
		}
		return fmt.Sprintf("_fari_seq_sort(%s, %s, %s, %s)", tgt, pyQuote(string(ord)), sc.wrapCallablePy(callExpr, isClosure, arity), pyQuote(sortKind))
	}
	return tgt
}

func collectOpExprs(e *ir.Expr) []*ir.Expr {
	var ops []*ir.Expr
	if e.Target != nil {
		ops = append(ops, e.Target)
	}
	if e.Value != nil {
		ops = append(ops, e.Value)
	}
	ops = append(ops, e.Args...)
	return ops
}

func opAt(ops []*ir.Expr, i int) *ir.Expr {
	if i >= 0 && i < len(ops) {
		return ops[i]
	}
	return nil
}

func (sc *fnScope) emitStringOp(e *ir.Expr, targetType *ir.Type) string {
	ops := collectOpExprs(e)
	tgt := sc.emitExpr(opAt(ops, 0), nil)
	outMode := "plain"
	errVal := "None"
	var outMax uint64
	if targetType != nil {
		if targetType.Kind == ir.TypeResult {
			outMode = "result"
			errVal = sc.defaultErrExpr(targetType.Err)
			if targetType.Elem != nil {
				outMax = sc.em.resolveType(targetType.Elem).Max
			}
		} else if targetType.Kind == ir.TypeOption {
			outMode = "option"
		} else {
			outMax = targetType.Max
		}
	}
	switch e.StringOp {
	case ir.StrByteLen:
		return fmt.Sprintf("_fari_str_byte_len(%s)", tgt)
	case ir.StrScalarLen:
		return fmt.Sprintf("_fari_str_scalar_len(%s)", tgt)
	case ir.StrByteAt:
		return fmt.Sprintf("_fari_str_byte_at(%s, %s, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), pyQuote(outMode), errVal)
	case ir.StrScalarAt:
		return fmt.Sprintf("_fari_str_scalar_at(%s, %s, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), pyQuote(outMode), errVal)
	case ir.StrByteSlice:
		return fmt.Sprintf("_fari_str_byte_slice(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), sc.emitExpr(opAt(ops, 2), nil), outMax, pyQuote(outMode), errVal)
	case ir.StrScalarSlice:
		return fmt.Sprintf("_fari_str_scalar_slice(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), sc.emitExpr(opAt(ops, 2), nil), outMax, pyQuote(outMode), errVal)
	case ir.StrSplit:
		var elMax uint64
		if targetType != nil && targetType.Kind == ir.TypeSeq && targetType.Elem != nil {
			elMax = sc.em.resolveType(targetType.Elem).Max
		}
		return fmt.Sprintf("_fari_str_split(%s, %s, %d, %d)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, elMax)
	case ir.StrJoin:
		return fmt.Sprintf("_fari_str_join(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, pyQuote(outMode), errVal)
	case ir.StrContains:
		return fmt.Sprintf("(%s in %s)", sc.emitExpr(opAt(ops, 1), nil), tgt)
	case ir.StrStartsWith:
		return fmt.Sprintf("%s.startswith(%s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	case ir.StrEndsWith:
		return fmt.Sprintf("%s.endswith(%s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	case ir.StrTrim:
		return fmt.Sprintf("%s.strip()", tgt)
	case ir.StrToBytes:
		return fmt.Sprintf("%s.encode(\"utf-8\")", tgt)
	case ir.StrFromBytes:
		return fmt.Sprintf("_fari_str_from_bytes(%s, %d, %s)", tgt, outMax, errVal)
	case ir.StrConcat:
		return fmt.Sprintf("_fari_str_concat(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, pyQuote(outMode), errVal)
	case ir.StrEq:
		return fmt.Sprintf("(%s == %s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	}
	return "None"
}

func (sc *fnScope) emitBytesOp(e *ir.Expr, targetType *ir.Type) string {
	ops := collectOpExprs(e)
	tgt := sc.emitExpr(opAt(ops, 0), nil)
	outMode := "plain"
	errVal := "None"
	var outMax uint64
	if targetType != nil {
		if targetType.Kind == ir.TypeResult {
			outMode = "result"
			errVal = sc.defaultErrExpr(targetType.Err)
			if targetType.Elem != nil {
				outMax = sc.em.resolveType(targetType.Elem).Max
			}
		} else if targetType.Kind == ir.TypeOption {
			outMode = "option"
		} else {
			outMax = targetType.Max
		}
	}
	switch e.BytesOp {
	case ir.BytesLen:
		return fmt.Sprintf("len(%s)", tgt)
	case ir.BytesAt:
		return fmt.Sprintf("_fari_bytes_at(%s, %s, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), pyQuote(outMode), errVal)
	case ir.BytesSlice:
		return fmt.Sprintf("_fari_bytes_slice(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), sc.emitExpr(opAt(ops, 2), nil), outMax, pyQuote(outMode), errVal)
	case ir.BytesConcat:
		return fmt.Sprintf("_fari_bytes_concat(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, pyQuote(outMode), errVal)
	case ir.BytesEq:
		return fmt.Sprintf("(%s == %s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	case ir.BytesHexEncode:
		return fmt.Sprintf("_fari_bytes_hex_encode(%s, %d, %s, %s)", tgt, outMax, pyQuote(outMode), errVal)
	case ir.BytesHexDecode:
		return fmt.Sprintf("_fari_bytes_hex_decode(%s, %d, %s)", tgt, outMax, errVal)
	}
	return "None"
}

func (sc *fnScope) emitRegexOp(e *ir.Expr, targetType *ir.Type) string {
	inp := e.Target
	if inp == nil && len(e.Args) > 0 {
		inp = e.Args[0]
	}
	tgt := sc.emitExpr(inp, nil)
	outMode := "plain"
	errVal := "None"
	var outMax uint64
	if targetType != nil {
		if targetType.Kind == ir.TypeResult {
			outMode = "result"
			errVal = sc.defaultErrExpr(targetType.Err)
			if targetType.Elem != nil {
				outMax = sc.em.resolveType(targetType.Elem).Max
			}
		} else {
			outMax = targetType.Max
		}
	}
	switch e.RegexOp {
	case ir.RegexMatch:
		return fmt.Sprintf("_fari_regex_match(%s, %s, %d)", pyQuote(e.Pattern), tgt, e.MaxInputBytes)
	case ir.RegexFind:
		return fmt.Sprintf("_fari_regex_find(%s, %s, %d)", pyQuote(e.Pattern), tgt, e.MaxInputBytes)
	case ir.RegexCapture:
		return fmt.Sprintf("_fari_regex_capture(%s, %s, %d)", pyQuote(e.Pattern), tgt, e.MaxInputBytes)
	case ir.RegexReplace:
		var replExpr *ir.Expr
		if e.Target != nil && len(e.Args) > 0 {
			replExpr = e.Args[0]
		} else if len(e.Args) > 1 {
			replExpr = e.Args[1]
		}
		return fmt.Sprintf("_fari_regex_replace(%s, %s, %s, %d, %d, %s, %s)",
			pyQuote(e.Pattern), tgt, sc.emitExpr(replExpr, nil), e.MaxInputBytes, outMax, pyQuote(outMode), errVal)
	}
	return "None"
}

func (sc *fnScope) emitTimeOp(e *ir.Expr, targetType *ir.Type) string {
	args := make([]string, 0, len(e.Args)+1)
	if e.Target != nil {
		args = append(args, sc.emitExpr(e.Target, nil))
	}
	for _, a := range e.Args {
		args = append(args, sc.emitExpr(a, nil))
	}
	switch e.TimeOp {
	case ir.TimeAdd:
		return fmt.Sprintf("_fari_time_add(%s, %s)", args[0], args[1])
	case ir.TimeSub:
		return fmt.Sprintf("_fari_time_sub(%s, %s)", args[0], args[1])
	case ir.TimeDiff:
		u := e.TimeUnit
		if u == "" && targetType != nil {
			u = targetType.Unit
		}
		return fmt.Sprintf("_fari_time_diff(%s, %s, %s)", args[0], args[1], pyQuote(string(u)))
	case ir.TimeCompare:
		return fmt.Sprintf("_fari_time_compare(%s, %s)", args[0], args[1])
	case ir.TimeUnixMillis:
		return fmt.Sprintf("_fari_time_unix_millis(%s)", args[0])
	case ir.TimeFromUnixMS:
		u := ir.TimeMS
		if targetType != nil && targetType.Unit != "" {
			u = targetType.Unit
		}
		return fmt.Sprintf("_fari_time_from_unix_millis(%s, %s)", args[0], pyQuote(string(u)))
	case ir.DurationAdd:
		return fmt.Sprintf("_fari_duration_add(%s, %s)", args[0], args[1])
	case ir.DurationSub:
		return fmt.Sprintf("_fari_duration_sub(%s, %s)", args[0], args[1])
	case ir.DurationMul:
		return fmt.Sprintf("_fari_duration_mul(%s, %s)", args[0], args[1])
	case ir.DurationDiv:
		return fmt.Sprintf("_fari_duration_div(%s, %s)", args[0], args[1])
	case ir.DurationToUnit:
		u := e.TimeUnit
		if u == "" && targetType != nil && targetType.Kind == ir.TypeDuration {
			u = targetType.Unit
		}
		if targetType != nil && targetType.Kind == ir.TypeDuration {
			return fmt.Sprintf("_fari_time_make(\"duration\", _fari_scale_unit(%s.value, %s.unit, %s), %s)", args[0], args[0], pyQuote(string(u)), pyQuote(string(u)))
		}
		return fmt.Sprintf("_fari_scale_unit(%s.value, %s.unit, %s)", args[0], args[0], pyQuote(string(u)))
	case ir.DurationFromUnit:
		u := e.TimeUnit
		if u == "" && targetType != nil && targetType.Unit != "" {
			u = targetType.Unit
		}
		if u == "" {
			u = ir.TimeMS
		}
		outU := u
		if targetType != nil && targetType.Unit != "" {
			outU = targetType.Unit
		}
		return fmt.Sprintf("_fari_time_make(\"duration\", _fari_scale_unit(_fari_as_int(\"Int64\", %s), %s, %s), %s)", args[0], pyQuote(string(u)), pyQuote(string(outU)), pyQuote(string(outU)))
	}
	return "None"
}

func (sc *fnScope) emitJsonLit(e *ir.Expr) string {
	switch e.JsonKind {
	case ir.JsonMissing:
		return "_fari_json_lit(\"missing\")"
	case ir.JsonNull:
		return "_fari_json_lit(\"null\")"
	case ir.JsonBool:
		if e.Value != nil {
			return fmt.Sprintf("_fari_json_lit(\"bool\", bool(%s))", sc.emitExpr(e.Value, ir.TBool()))
		}
		if e.BoolVal {
			return "_fari_json_lit(\"bool\", True)"
		}
		return "_fari_json_lit(\"bool\", False)"
	case ir.JsonNumber:
		if e.Value != nil {
			return fmt.Sprintf("_fari_json_lit(\"number\", %s)", sc.emitExpr(e.Value, nil))
		}
		if e.IntVal != 0 && e.FloatVal == 0 {
			return fmt.Sprintf("_fari_json_lit(\"number\", %d)", e.IntVal)
		}
		return fmt.Sprintf("_fari_json_lit(\"number\", %#v)", e.FloatVal)
	case ir.JsonString:
		if e.Value != nil {
			return fmt.Sprintf("_fari_json_lit(\"string\", %s)", sc.emitExpr(e.Value, nil))
		}
		return fmt.Sprintf("_fari_json_lit(\"string\", %s)", pyQuote(e.StrVal))
	case ir.JsonArray:
		els := make([]string, len(e.Args))
		for i, a := range e.Args {
			els[i] = sc.emitExpr(a, nil)
		}
		return fmt.Sprintf("_fari_json_lit(\"array\", [%s])", strings.Join(els, ", "))
	case ir.JsonObject:
		pairs := make([]string, len(e.Fields))
		for i, fi := range e.Fields {
			pairs[i] = fmt.Sprintf("(%s, %s)", pyQuote(fi.Name), sc.emitExpr(fi.Value, nil))
		}
		return fmt.Sprintf("_fari_json_lit(\"object\", [%s])", strings.Join(pairs, ", "))
	}
	return "_fari_json_lit(\"null\")"
}

func (sc *fnScope) emitJsonOp(e *ir.Expr, targetType *ir.Type) string {
	inp := e.Target
	if inp == nil {
		inp = e.Value
	}
	if inp == nil && len(e.Args) > 0 {
		inp = e.Args[0]
	}
	inpT := sc.em.resolveType(sc.em.inferExpr(sc.types, inp))
	inpExpr := sc.emitExpr(inp, inpT)

	switch e.JsonOp {
	case ir.JsonEncode:
		valSch := "None"
		if inpT != nil {
			valSch = fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(inpT, map[string]bool{})))
		}
		tk := "Utf8"
		var outMax uint64
		errVal := `"encode error"`
		if targetType != nil && targetType.Kind == ir.TypeResult {
			errVal = sc.defaultErrExpr(targetType.Err)
			inner := sc.em.resolveType(targetType.Elem)
			if inner != nil {
				tk = string(inner.Kind)
				outMax = inner.Max
			}
		}
		return fmt.Sprintf("_fari_json_encode(%s, %s, %s, %d, %s)", inpExpr, valSch, pyQuote(tk), outMax, errVal)
	case ir.JsonDecode:
		tgtSch := "None"
		errVal := `"decode error"`
		if targetType != nil && targetType.Kind == ir.TypeResult {
			errVal = sc.defaultErrExpr(targetType.Err)
			tgtSch = fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(targetType.Elem, map[string]bool{})))
		} else if len(e.TypeArgs) > 0 {
			tgtSch = fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(e.TypeArgs[0], map[string]bool{})))
		}
		return fmt.Sprintf("_fari_json_decode(%s, %s, %s)", inpExpr, tgtSch, errVal)
	case ir.JsonPresenceOf:
		elSch := "None"
		if targetType != nil && targetType.Kind == ir.TypeJsonPresence && targetType.Elem != nil {
			elSch = fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(targetType.Elem, map[string]bool{})))
		}
		field := e.Field
		if field == "" && len(e.Args) > 0 && e.Args[0].Kind == ir.ExprConst {
			field = e.Args[0].StrVal
		}
		return fmt.Sprintf("_fari_json_presence_of(%s, %s, %s)", inpExpr, pyQuote(field), elSch)
	case ir.JsonGetField:
		fieldExpr := pyQuote(e.Field)
		if e.Field == "" && len(e.Args) > 0 {
			fieldExpr = sc.emitExpr(e.Args[0], nil)
		}
		outKind := "JsonValue"
		elSch := "None"
		if targetType != nil {
			outKind = string(targetType.Kind)
			if (targetType.Kind == ir.TypeJsonPresence || targetType.Kind == ir.TypeOption) && targetType.Elem != nil {
				elSch = fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(targetType.Elem, map[string]bool{})))
			}
		}
		return fmt.Sprintf("_fari_json_get_field(%s, %s, %s, %s)", inpExpr, fieldExpr, pyQuote(outKind), elSch)
	}
	return "None"
}
