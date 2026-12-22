package emitjs

import (
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (sc *fnScope) emitConst(e *ir.Expr, targetType *ir.Type) string {
	switch e.ConstKind {
	case ir.ConstUnit:
		return "null"
	case ir.ConstBool:
		if e.BoolVal {
			return "true"
		}
		return "false"
	case ir.ConstInt:
		if targetType != nil && targetType.Kind != ir.TypeInt64 && ir.IsSignedInt(targetType) {
			return fmt.Sprintf("%d", e.IntVal)
		}
		return fmt.Sprintf("%dn", e.IntVal)
	case ir.ConstUInt:
		if targetType != nil && targetType.Kind != ir.TypeUInt64 && ir.IsUInt(targetType) {
			return fmt.Sprintf("%d", e.UintVal)
		}
		return fmt.Sprintf("%dn", e.UintVal)
	case ir.ConstFixed:
		scale := e.Scale
		var prec uint8 = 18
		if targetType != nil && targetType.Kind == ir.TypeFixed {
			scale = targetType.Scale
			prec = targetType.Precision
		}
		return fmt.Sprintf("_fariFixedMake(%dn, %d, %d, \"checked\")", e.IntVal, scale, prec)
	case ir.ConstFloat64:
		pol := ir.DefaultFloat64Policy()
		if targetType != nil && targetType.Kind == ir.TypeFloat64 && targetType.Float != nil {
			pol = *targetType.Float
		}
		lit := "0"
		if math.IsNaN(e.FloatVal) {
			lit = "Number.NaN"
		} else if math.IsInf(e.FloatVal, 1) {
			lit = "Number.POSITIVE_INFINITY"
		} else if math.IsInf(e.FloatVal, -1) {
			lit = "Number.NEGATIVE_INFINITY"
		} else {
			lit = fmt.Sprintf("%v", e.FloatVal)
		}
		return fmt.Sprintf("_fariFloatGuard(%s, %s, %s)", lit, jsQuote(string(pol.NaN)), jsQuote(string(pol.Inf)))
	case ir.ConstTimestamp:
		u := e.TimeUnit
		if u == "" && targetType != nil {
			u = targetType.Unit
		}
		if u == "" {
			u = ir.TimeMS
		}
		return fmt.Sprintf("_fariTimeMake(\"timestamp\", %dn, %s)", e.IntVal, jsQuote(string(u)))
	case ir.ConstDuration:
		u := e.TimeUnit
		if u == "" && targetType != nil {
			u = targetType.Unit
		}
		if u == "" {
			u = ir.TimeMS
		}
		return fmt.Sprintf("_fariTimeMake(\"duration\", %dn, %s)", e.IntVal, jsQuote(string(u)))
	case ir.ConstString:
		return jsQuote(e.StrVal)
	case ir.ConstBytes:
		parts := make([]string, len(e.BytesVal))
		for i, b := range e.BytesVal {
			parts[i] = fmt.Sprintf("%d", b)
		}
		return fmt.Sprintf("new Uint8Array([%s])", strings.Join(parts, ", "))
	default:
		return "null"
	}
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
		return fmt.Sprintf("(!(%s))", v)
	case ir.OpBitNot:
		if vt != nil && ir.IsInt(vt) {
			return fmt.Sprintf("_fariBitNot(%s, %s)", jsQuote(string(vt.Kind)), v)
		}
		return fmt.Sprintf("(~(%s))", v)
	case ir.OpFloatIsNaN:
		return fmt.Sprintf("Number.isNaN(%s)", v)
	case ir.OpFloatIsInf:
		return fmt.Sprintf("(!Number.isNaN(%s) && !Number.isFinite(%s))", v, v)
	case ir.OpNeg:
		if vt != nil && vt.Kind == ir.TypeFixed {
			return fmt.Sprintf("_fariFixedNeg(%s, %s)", v, jsQuote(string(pol)))
		}
		if vt != nil && vt.Kind == ir.TypeDuration {
			return fmt.Sprintf("_fariDurationMul(%s, -1n)", v)
		}
		if vt != nil && vt.Kind == ir.TypeFloat64 {
			ft := sc.floatPolicyExpr(vt)
			return fmt.Sprintf("_fariFloatGuard(-(%s), %s)", v, ft)
		}
		if vt != nil && ir.IsSignedInt(vt) {
			return fmt.Sprintf("_fariIntNeg(%s, %s, %s)", jsQuote(string(vt.Kind)), v, jsQuote(string(pol)))
		}
		return fmt.Sprintf("(-(%s))", v)
	case ir.OpAbs:
		if vt != nil && vt.Kind == ir.TypeFixed {
			return fmt.Sprintf("_fariFixedAbs(%s, %s)", v, jsQuote(string(pol)))
		}
		if vt != nil && vt.Kind == ir.TypeFloat64 {
			ft := sc.floatPolicyExpr(vt)
			return fmt.Sprintf("_fariFloatGuard(Math.abs(%s), %s)", v, ft)
		}
		if vt != nil && ir.IsSignedInt(vt) {
			return fmt.Sprintf("_fariIntAbs(%s, %s, %s)", jsQuote(string(vt.Kind)), v, jsQuote(string(pol)))
		}
		return fmt.Sprintf("Math.abs(%s)", v)
	}
	return v
}

func (sc *fnScope) floatPolicyExpr(vt *ir.Type) string {
	pol := ir.DefaultFloat64Policy()
	if vt != nil && vt.Float != nil {
		pol = *vt.Float
	} else if sc.em.prog.Profile.AllowFloat64 {
		pol = sc.em.prog.Profile.Float64
	}
	return fmt.Sprintf("%s, %s", jsQuote(string(pol.NaN)), jsQuote(string(pol.Inf)))
}

func (sc *fnScope) emitBinary(e *ir.Expr, targetType *ir.Type) string {
	if e.BinOp == ir.OpAnd {
		lv := sc.emitExpr(e.Left, ir.TBool())
		res := sc.em.nextTemp("and")
		sc.line("let %s = false;", res)
		sc.line("if (%s) {", lv)
		sc.indent++
		rv := sc.emitExpr(e.Right, ir.TBool())
		sc.line("%s = Boolean(%s);", res, rv)
		sc.indent--
		sc.line("}")
		return res
	}
	if e.BinOp == ir.OpOr {
		lv := sc.emitExpr(e.Left, ir.TBool())
		res := sc.em.nextTemp("or")
		sc.line("let %s = true;", res)
		sc.line("if (!(%s)) {", lv)
		sc.indent++
		rv := sc.emitExpr(e.Right, ir.TBool())
		sc.line("%s = Boolean(%s);", res, rv)
		sc.indent--
		sc.line("}")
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

	cmpT := lt
	if cmpT == nil {
		cmpT = rt
	}
	sch := sc.em.schemaRef(cmpT)
	switch e.BinOp {
	case ir.OpEq:
		return fmt.Sprintf("_fariEqTyped(%s, %s, %s)", sch, lv, rv)
	case ir.OpNe:
		return fmt.Sprintf("!_fariEqTyped(%s, %s, %s)", sch, lv, rv)
	case ir.OpLt:
		return fmt.Sprintf("(_fariCmpTyped(%s, %s, %s) < 0)", sch, lv, rv)
	case ir.OpLe:
		return fmt.Sprintf("(_fariCmpTyped(%s, %s, %s) <= 0)", sch, lv, rv)
	case ir.OpGt:
		return fmt.Sprintf("(_fariCmpTyped(%s, %s, %s) > 0)", sch, lv, rv)
	case ir.OpGe:
		return fmt.Sprintf("(_fariCmpTyped(%s, %s, %s) >= 0)", sch, lv, rv)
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
			return fmt.Sprintf("_fariFixedAdd(%s, %s, %s, %s)", lv, rv, jsQuote(string(rnd)), jsQuote(string(pol)))
		case ir.OpSub:
			return fmt.Sprintf("_fariFixedSub(%s, %s, %s, %s)", lv, rv, jsQuote(string(rnd)), jsQuote(string(pol)))
		case ir.OpMul:
			return fmt.Sprintf("_fariFixedMul(%s, %s, %s, %s)", lv, rv, jsQuote(string(rnd)), jsQuote(string(pol)))
		case ir.OpDiv:
			return fmt.Sprintf("_fariFixedDiv(%s, %s, %s, %s)", lv, rv, jsQuote(string(rnd)), jsQuote(string(pol)))
		case ir.OpMod:
			return fmt.Sprintf("_fariFixedMod(%s, %s, %s)", lv, rv, jsQuote(string(pol)))
		}
	}

	if numT != nil && numT.Kind == ir.TypeFloat64 {
		ft := sc.floatPolicyExpr(numT)
		switch e.BinOp {
		case ir.OpAdd:
			return fmt.Sprintf("_fariFloatGuard((%s) + (%s), %s)", lv, rv, ft)
		case ir.OpSub:
			return fmt.Sprintf("_fariFloatGuard((%s) - (%s), %s)", lv, rv, ft)
		case ir.OpMul:
			return fmt.Sprintf("_fariFloatGuard((%s) * (%s), %s)", lv, rv, ft)
		case ir.OpDiv:
			return fmt.Sprintf("_fariFloatGuard((%s) / (%s), %s)", lv, rv, ft)
		}
	}

	if numT == nil || !ir.IsInt(numT) {
		numT = ir.TInt64()
	}
	ks := jsQuote(string(numT.Kind))
	ps := jsQuote(string(pol))
	switch e.BinOp {
	case ir.OpAdd:
		return fmt.Sprintf("_fariIntAdd(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpSub:
		return fmt.Sprintf("_fariIntSub(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpMul:
		return fmt.Sprintf("_fariIntMul(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpDiv:
		return fmt.Sprintf("_fariIntDiv(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpMod:
		return fmt.Sprintf("_fariIntMod(%s, %s, %s, %s)", ks, lv, rv, ps)
	case ir.OpBitAnd:
		return fmt.Sprintf("_fariBitAnd(%s, %s, %s)", ks, lv, rv)
	case ir.OpBitOr:
		return fmt.Sprintf("_fariBitOr(%s, %s, %s)", ks, lv, rv)
	case ir.OpBitXor:
		return fmt.Sprintf("_fariBitXor(%s, %s, %s)", ks, lv, rv)
	case ir.OpShl:
		return fmt.Sprintf("_fariBitShl(%s, %s, %s)", ks, lv, rv)
	case ir.OpShr:
		return fmt.Sprintf("_fariBitShr(%s, %s, %s)", ks, lv, rv)
	}
	return "null"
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
		sc.line("let %s;", tmp)
		sc.line("try {")
		sc.indent++
		conv := sc.convertValue(val, srcT, inner, pol)
		sc.line("%s = _fariOk(%s);", tmp, conv)
		sc.indent--
		sc.line("} catch (_) {")
		sc.indent++
		sc.line("%s = _fariErr(%s);", tmp, errExpr)
		sc.indent--
		sc.line("}")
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
			tmp := sc.em.nextTemp("f2i")
			sc.line("const %s = Math.trunc(%s);", tmp, val)
			return fmt.Sprintf("_fariFitInt(%s, _fariAsBigInt(%s, %s), %s)", jsQuote(string(dstT.Kind)), jsQuote(string(dstT.Kind)), tmp, jsQuote(string(pol)))
		}
		if srcT != nil && srcT.Kind == ir.TypeFixed {
			return fmt.Sprintf("_fariFitInt(%s, %s.value / _fariPow10(%s.scale), %s)", jsQuote(string(dstT.Kind)), val, val, jsQuote(string(pol)))
		}
		return fmt.Sprintf("_fariFitInt(%s, _fariAsBigInt(%s, %s), %s)", jsQuote(string(dstT.Kind)), jsQuote(string(dstT.Kind)), val, jsQuote(string(pol)))
	}
	if dstT.Kind == ir.TypeFloat64 {
		return fmt.Sprintf("_fariFloatGuard(Number(%s), %s)", val, sc.floatPolicyExpr(dstT))
	}
	if dstT.Kind == ir.TypeTimestamp && srcT != nil && srcT.Kind == ir.TypeTimestamp {
		return fmt.Sprintf("_fariTimeMake(\"timestamp\", _fariScaleUnit(%s.value, %s.unit, %s), %s)", val, val, jsQuote(string(dstT.Unit)), jsQuote(string(dstT.Unit)))
	}
	if dstT.Kind == ir.TypeDuration && srcT != nil && srcT.Kind == ir.TypeDuration {
		return fmt.Sprintf("_fariTimeMake(\"duration\", _fariScaleUnit(%s.value, %s.unit, %s), %s)", val, val, jsQuote(string(dstT.Unit)), jsQuote(string(dstT.Unit)))
	}
	if dstT.Kind == ir.TypeSeq {
		tmp := sc.em.nextTemp("seqc")
		sc.line("const %s = %s.slice();", tmp, val)
		if dstT.Max > 0 {
			sc.line("if (%s.length < %d || %s.length > %d) _fariFail(\"F5-BOUND\", \"cast seq out of bounds\");", tmp, dstT.Min, tmp, dstT.Max)
		}
		return tmp
	}
	if dstT.Kind == ir.TypeUtf8 && dstT.Max > 0 {
		tmp := sc.em.nextTemp("strc")
		sc.line("const %s = _fariUtf8Encode(%s).length;", tmp, val)
		sc.line("if (%s < %d || %s > %d) _fariFail(\"F5-BOUND\", \"cast utf8 out of bounds\");", tmp, dstT.Min, tmp, dstT.Max)
		return val
	}
	if dstT.Kind == ir.TypeBytes && dstT.Max > 0 {
		sc.line("if (%s.length < %d || %s.length > %d) _fariFail(\"F5-BOUND\", \"cast bytes out of bounds\");", val, dstT.Min, val, dstT.Max)
	}
	return val
}

func (sc *fnScope) defaultErrExpr(errT *ir.Type) string {
	et := sc.em.resolveType(errT)
	if et == nil || et.Kind == ir.TypeUnit {
		return "null"
	}
	switch et.Kind {
	case ir.TypeBool:
		return "false"
	case ir.TypeInt64, ir.TypeUInt64:
		return "1n"
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32:
		return "1"
	case ir.TypeUtf8:
		return `"error"`
	case ir.TypeBytes:
		return `new Uint8Array([101, 114, 114])`
	case ir.TypeChoice:
		if len(et.Variants) > 0 {
			v := et.Variants[0]
			parts := []string{fmt.Sprintf("tag: %s", jsQuote(v.Name)), fmt.Sprintf("__tag: %d", v.Tag)}
			for _, f := range v.Fields {
				parts = append(parts, fmt.Sprintf("%s: %s", propKey(f.Name), sc.defaultErrExpr(f.Type)))
			}
			return "{ " + strings.Join(parts, ", ") + " }"
		}
	case ir.TypeRecord:
		parts := make([]string, len(et.Fields))
		for i, f := range et.Fields {
			parts[i] = fmt.Sprintf("%s: %s", propKey(f.Name), sc.defaultErrExpr(f.Type))
		}
		return "{ " + strings.Join(parts, ", ") + " }"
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
	sc.line("const %s = %s;", seqVar, seqExpr)
	if maxSteps > 0 {
		sc.line("if (%s.length > %d) _fariFail(\"F5-BOUND\", \"fold input length \" + %s.length + \" exceeds max steps %d\");",
			seqVar, maxSteps, seqVar, maxSteps)
	}
	if seqT != nil && seqT.Kind == ir.TypeSeq && seqT.Max > 0 {
		sc.line("if (%s.length > %d) _fariFail(\"F5-BOUND\", \"fold seq exceeds declared max %d\");",
			seqVar, seqT.Max, seqT.Max)
	}

	accVar := sc.em.nextTemp("facc")
	idxVar := sc.em.nextTemp("fidx")
	lbl := sc.em.nextLabel("fold")
	sc.line("let %s = %s;", accVar, initExpr)
	sc.loopStack = append(sc.loopStack, &loopFrame{
		jsLabel: lbl,
		isFold:  true,
		accVar:  accVar,
		accType: accT,
	})
	sc.line("%s: for (let %s = 0; %s < %s.length; %s++) {", lbl, idxVar, idxVar, seqVar, idxVar)
	sc.indent++
	pv, pt := sc.pushScope()
	if e.ElemVar != "" {
		var elemT *ir.Type
		if seqT != nil {
			elemT = seqT.Elem
		}
		je := sc.bindVar(e.ElemVar, elemT)
		sc.line("const %s = %s[%s];", je, seqVar, idxVar)
	}
	if e.AccVar != "" {
		ja := sc.bindVar(e.AccVar, accT)
		sc.line("const %s = %s;", ja, accVar)
	}
	if e.IndexVar != "" {
		ji := sc.bindVar(e.IndexVar, ir.TUInt64())
		sc.line("const %s = BigInt(%s);", ji, idxVar)
	}
	stepVal := sc.emitExpr(e.Step, accT)
	sc.line("%s = %s;", accVar, stepVal)
	sc.popScope(pv, pt)
	sc.indent--
	sc.line("}")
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
		return "null"
	}
	v := sc.emitExpr(e.Value, frame.accType)
	sc.line("%s = %s;", frame.accVar, v)
	if e.Kind == ir.ExprFoldBreak {
		sc.line("break %s;", frame.jsLabel)
	} else {
		sc.line("continue %s;", frame.jsLabel)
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
		jn := sc.bindVar(b.Name, bt)
		initVars[i] = jn
		initTypes[i] = bt
		sc.line("let %s = %s;", jn, iv)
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
	sc.line("let %s = null;", resVar)
	sc.line("let %s = false;", brokeVar)
	max := e.MaxIters
	if max == 0 {
		max = sc.em.prog.Profile.MaxLoopSteps
	}
	sc.loopStack = append(sc.loopStack, &loopFrame{
		jsLabel:  lbl,
		fariName: e.Label,
		resVar:   resVar,
		resType:  resType,
		vars:     initVars,
		varTypes: initTypes,
		brokeVar: brokeVar,
	})
	iterVar := sc.em.nextTemp("rit")
	sc.line("%s: for (let %s = 0n; %s < %dn; %s++) {", lbl, iterVar, iterVar, max, iterVar)
	sc.indent++
	bt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Body))
	bVal := sc.emitExpr(e.Body, resType)
	if resType == nil || resType.Kind == ir.TypeUnit || resType.Kind == ir.TypeNever || (bt != nil && (bt.Kind == ir.TypeUnit || bt.Kind == ir.TypeNever)) {
		sc.line("void (%s);", bVal)
	} else {
		sc.line("%s = %s;", resVar, bVal)
	}
	sc.indent--
	sc.line("}")
	sc.loopStack = sc.loopStack[:len(sc.loopStack)-1]
	sc.popScope(pv, pt)
	if resType != nil && resType.Kind != ir.TypeUnit && resType.Kind != ir.TypeNever {
		if bt != nil && (bt.Kind == ir.TypeUnit || bt.Kind == ir.TypeNever) {
			sc.line("if (!%s) _fariFail(\"F5-BOUND\", \"repeat exited after MaxIters without break value\");", brokeVar)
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
		return "null"
	}
	if e.Kind == ir.ExprBreak {
		if frame.resVar != "" {
			if e.Value != nil {
				v := sc.emitExpr(e.Value, frame.resType)
				sc.line("%s = %s;", frame.resVar, v)
			} else {
				sc.line("%s = null;", frame.resVar)
			}
		}
		if frame.brokeVar != "" {
			sc.line("%s = true;", frame.brokeVar)
		}
		sc.line("break %s;", frame.jsLabel)
		return "null"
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
			sc.line("const %s = %s;", tmp, valExpr)
			tmps[i] = tmp
		}
		for i, v := range frame.vars {
			sc.line("%s = %s;", v, tmps[i])
		}
	}
	sc.line("continue %s;", frame.jsLabel)
	return "null"
}

func (sc *fnScope) emitMatchExpr(e *ir.Expr, targetType *ir.Type) string {
	scrut := e.Target
	if scrut == nil {
		scrut = e.Value
	}
	scrutT := sc.em.resolveType(sc.em.inferExpr(sc.types, scrut))
	scrutVar := sc.em.nextTemp("ms")
	sc.line("const %s = %s;", scrutVar, sc.emitExpr(scrut, scrutT))

	resVar := sc.em.nextTemp("mr")
	matchedVar := sc.em.nextTemp("mmatched")
	sc.line("let %s = undefined;", resVar)
	sc.line("let %s = false;", matchedVar)

	for _, arm := range e.Arms {
		sc.line("if (!%s) {", matchedVar)
		sc.indent++
		pv, pt := sc.pushScope()
		conds := make([]string, 0, 4)
		bindings := make([]string, 0, 4)
		sc.compilePattern(arm.Pattern, scrutVar, scrutT, &conds, &bindings)
		condExpr := "true"
		if len(conds) > 0 {
			condExpr = strings.Join(conds, " && ")
		}
		sc.line("if (%s) {", condExpr)
		sc.indent++
		for _, bstmt := range bindings {
			sc.line("%s", bstmt)
		}
		guardOK := "true"
		if arm.Guard != nil {
			guardOK = sc.emitExpr(arm.Guard, ir.TBool())
		}
		sc.line("if (%s) {", guardOK)
		sc.indent++
		sc.line("%s = true;", matchedVar)
		bodyVal := sc.emitExpr(arm.Body, targetType)
		sc.line("%s = %s;", resVar, bodyVal)
		sc.indent--
		sc.line("}")
		sc.indent--
		sc.line("}")
		sc.popScope(pv, pt)
		sc.indent--
		sc.line("}")
	}
	sc.line("if (!%s) _fariFail(\"F5-COVER\", \"non-exhaustive match at runtime\");", matchedVar)
	return resVar
}

func (sc *fnScope) emitMatchStmt(st *ir.Stmt) {
	scrut := st.Expr
	if scrut == nil {
		scrut = st.Value
	}
	scrutT := sc.em.resolveType(sc.em.inferExpr(sc.types, scrut))
	scrutVar := sc.em.nextTemp("sms")
	sc.line("const %s = %s;", scrutVar, sc.emitExpr(scrut, scrutT))
	matchedVar := sc.em.nextTemp("smatched")
	sc.line("let %s = false;", matchedVar)
	for _, arm := range st.Arms {
		sc.line("if (!%s) {", matchedVar)
		sc.indent++
		pv, pt := sc.pushScope()
		conds := make([]string, 0, 4)
		bindings := make([]string, 0, 4)
		sc.compilePattern(arm.Pattern, scrutVar, scrutT, &conds, &bindings)
		condExpr := "true"
		if len(conds) > 0 {
			condExpr = strings.Join(conds, " && ")
		}
		sc.line("if (%s) {", condExpr)
		sc.indent++
		for _, bstmt := range bindings {
			sc.line("%s", bstmt)
		}
		guardOK := "true"
		if arm.Guard != nil {
			guardOK = sc.emitExpr(arm.Guard, ir.TBool())
		}
		sc.line("if (%s) {", guardOK)
		sc.indent++
		sc.line("%s = true;", matchedVar)
		bv := sc.emitExpr(arm.Body, nil)
		sc.line("void (%s);", bv)
		sc.indent--
		sc.line("}")
		sc.indent--
		sc.line("}")
		sc.popScope(pv, pt)
		sc.indent--
		sc.line("}")
	}
	sc.line("if (!%s) _fariFail(\"F5-COVER\", \"non-exhaustive match stmt at runtime\");", matchedVar)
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
		jn := sc.bindVar(p.Name, rt)
		*bindings = append(*bindings, fmt.Sprintf("const %s = %s;", jn, valExpr))
	case ir.PatConst:
		cv := sc.emitConst(p.Const, rt)
		*conds = append(*conds, fmt.Sprintf("_fariEqTyped(%s, %s, %s)", sc.em.schemaRef(rt), valExpr, cv))
	case ir.PatRange:
		lo := sc.emitConst(p.Low, rt)
		hi := sc.emitConst(p.High, rt)
		rs := sc.em.schemaRef(rt)
		*conds = append(*conds, fmt.Sprintf("(_fariCmpTyped(%s, %s, %s) >= 0 && _fariCmpTyped(%s, %s, %s) <= 0)", rs, valExpr, lo, rs, valExpr, hi))
	case ir.PatTuple:
		*conds = append(*conds, fmt.Sprintf("Array.isArray(%s) && %s.length === %d", valExpr, valExpr, len(p.Sub)))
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
			sc.compilePattern(fp.Pattern, propAccess(valExpr, fp.Name), fmap[fp.Name], conds, bindings)
		}
	case ir.PatChoice:
		*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"choice\" || _fariBrandOf(%s) === undefined) && %s.tag === %s", valExpr, valExpr, valExpr, valExpr, jsQuote(p.Name)))
		if (rt == nil || rt.Kind != ir.TypeChoice) && p.TypeName != "" {
			rt = sc.em.resolveType(ir.TNamed(p.TypeName))
		}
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
					sc.compilePattern(sub, propAccess(valExpr, fname), vdecl.Fields[i].Type, conds, bindings)
				}
			}
		}
		for _, fp := range p.Fields {
			sc.compilePattern(fp.Pattern, propAccess(valExpr, fp.Name), fmap[fp.Name], conds, bindings)
		}
	case ir.PatSome:
		*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"option\" || _fariBrandOf(%s) === undefined) && %s.tag === \"some\"", valExpr, valExpr, valExpr, valExpr))
		if len(p.Sub) > 0 {
			var elT *ir.Type
			if rt != nil && rt.Kind == ir.TypeOption {
				elT = rt.Elem
			}
			sc.compilePattern(p.Sub[0], valExpr+".value", elT, conds, bindings)
		}
	case ir.PatNone:
		*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"option\" || _fariBrandOf(%s) === undefined) && %s.tag === \"none\"", valExpr, valExpr, valExpr, valExpr))
	case ir.PatOk:
		*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"result\" || _fariBrandOf(%s) === undefined) && %s.ok === true", valExpr, valExpr, valExpr, valExpr))
		if len(p.Sub) > 0 {
			var elT *ir.Type
			if rt != nil && rt.Kind == ir.TypeResult {
				elT = rt.Elem
			}
			sc.compilePattern(p.Sub[0], valExpr+".value", elT, conds, bindings)
		}
	case ir.PatErr:
		*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"result\" || _fariBrandOf(%s) === undefined) && %s.ok === false", valExpr, valExpr, valExpr, valExpr))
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
				*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"presence\" || _fariBrandOf(%s) === undefined) && %s.state === %s", valExpr, valExpr, valExpr, valExpr, jsQuote(state)))
			default:
				*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"presence\" || _fariBrandOf(%s) === undefined) && %s.state === \"value\"", valExpr, valExpr, valExpr, valExpr))
				if len(p.Sub) > 0 {
					sc.compilePattern(p.Sub[0], valExpr+".value", rt.Elem, conds, bindings)
				}
			}
		} else {
			*conds = append(*conds, fmt.Sprintf("%s && _fariBrandOf(%s) === \"json\" && %s.kind === %s", valExpr, valExpr, valExpr, jsQuote(state)))
			if len(p.Sub) > 0 {
				innerExpr := valExpr
				if state == "array" || state == "bool" || state == "number" || state == "string" {
					innerExpr = valExpr + ".value"
				}
				sc.compilePattern(p.Sub[0], innerExpr, rt, conds, bindings)
			}
		}
	}
}

func (sc *fnScope) wrapCallableJS(callableExpr string, isClosure bool, arity int) string {
	if isClosure {
		if arity == 2 {
			return fmt.Sprintf("((a, b) => _fariCallClosure(%s, a, b))", callableExpr)
		}
		return fmt.Sprintf("((a) => _fariCallClosure(%s, a))", callableExpr)
	}
	return callableExpr
}

func (sc *fnScope) emitCollOp(e *ir.Expr, targetType *ir.Type) string {
	tgtT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
	outMode := "plain"
	errExpr := "null"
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
		var ks *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeMap {
			ks = targetType.Key
		}
		return fmt.Sprintf("_fariMapNew(%d, %s)", e.Capacity, sc.em.schemaRef(ks))
	case ir.CollSetNew:
		var es *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeSet {
			es = targetType.Elem
		}
		return fmt.Sprintf("_fariSetNew(%d, %s)", e.Capacity, sc.em.schemaRef(es))
	case ir.CollQueueNew:
		return fmt.Sprintf("_fariQueueNew(%d)", e.Capacity)
	case ir.CollPQueueNew:
		ord := ir.OrderAsc
		var cs *ir.Type
		if targetType != nil && targetType.Kind == ir.TypePQueue {
			if targetType.Order != "" {
				ord = targetType.Order
			}
			cs = targetType.Priority
			if cs == nil {
				cs = targetType.Elem
			}
		}
		return fmt.Sprintf("_fariPQueueNew(%d, %s, %s)", e.Capacity, jsQuote(string(ord)), sc.em.schemaRef(cs))
	case ir.CollArenaNew:
		aname := "arena"
		if targetType != nil && targetType.Kind == ir.TypeArena && targetType.Name != "" {
			aname = targetType.Name
		}
		return fmt.Sprintf("_fariArenaNew(%s, %d)", jsQuote(aname), e.Capacity)
	}

	tgt := sc.emitExpr(e.Target, tgtT)
	var elemSch, mapKeySch, pqCmpSch = "null", "null", "null"
	if tgtT != nil {
		if tgtT.Elem != nil {
			elemSch = sc.em.schemaRef(tgtT.Elem)
		}
		if tgtT.Key != nil {
			mapKeySch = sc.em.schemaRef(tgtT.Key)
		}
		if tgtT.Kind == ir.TypePQueue {
			if tgtT.Priority != nil {
				pqCmpSch = sc.em.schemaRef(tgtT.Priority)
			} else if tgtT.Elem != nil {
				pqCmpSch = sc.em.schemaRef(tgtT.Elem)
			}
		}
	}
	switch e.CollOp {
	case ir.CollSeqLen:
		return sc.fitLen(fmt.Sprintf("BigInt(%s.length)", tgt), targetType)
	case ir.CollSeqGet:
		idx := sc.emitExpr(e.Args[0], nil)
		return fmt.Sprintf("_fariSeqGet(%s, %s, %s, %s)", tgt, idx, jsQuote(outMode), errExpr)
	case ir.CollSeqSlice:
		lo := sc.emitExpr(e.Args[0], nil)
		hi := sc.emitExpr(e.Args[1], nil)
		return fmt.Sprintf("_fariSeqSlice(%s, %s, %s, %d, %s, %s)", tgt, lo, hi, outMax, jsQuote(outMode), errExpr)
	case ir.CollSeqAppend:
		v := sc.emitExpr(e.Args[0], nil)
		return fmt.Sprintf("_fariSeqAppend(%s, %s, %d, %s, %s)", tgt, v, outMax, jsQuote(outMode), errExpr)
	case ir.CollSeqConcat:
		rhs := sc.emitExpr(e.Args[0], nil)
		return fmt.Sprintf("_fariSeqConcat(%s, %s, %d, %s, %s)", tgt, rhs, outMax, jsQuote(outMode), errExpr)
	case ir.CollSeqReverse:
		return fmt.Sprintf("_fariSeqReverse(%s)", tgt)
	case ir.CollSeqDistinct:
		return fmt.Sprintf("_fariSeqDistinct(%s, %s)", tgt, elemSch)
	case ir.CollSeqMap, ir.CollSeqFilter, ir.CollSeqPartition, ir.CollSeqSort:
		return sc.emitHigherOrderSeqOp(e, tgt, tgtT)
	case ir.CollSeqZip:
		rhs := sc.emitExpr(e.Args[0], nil)
		return fmt.Sprintf("_fariSeqZip(%s, %s, %d, %s, %s)", tgt, rhs, outMax, jsQuote(outMode), errExpr)

	case ir.CollMapGet:
		return fmt.Sprintf("_fariMapGet(%s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), mapKeySch)
	case ir.CollMapHas:
		return fmt.Sprintf("_fariMapHas(%s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), mapKeySch)
	case ir.CollMapPut:
		return fmt.Sprintf("_fariMapPut(%s, %s, %s, %d, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), sc.emitExpr(e.Args[1], nil), outMax, jsQuote(outMode), errExpr, mapKeySch)
	case ir.CollMapDelete:
		return fmt.Sprintf("_fariMapDelete(%s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), mapKeySch)
	case ir.CollMapKeys:
		return fmt.Sprintf("_fariMapKeys(%s)", tgt)
	case ir.CollMapEntries:
		return fmt.Sprintf("_fariMapEntries(%s)", tgt)
	case ir.CollMapLen:
		return sc.fitLen(fmt.Sprintf("_fariMapLen(%s)", tgt), targetType)

	case ir.CollSetHas:
		return fmt.Sprintf("_fariSetHas(%s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), elemSch)
	case ir.CollSetAdd:
		return fmt.Sprintf("_fariSetAdd(%s, %s, %d, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, jsQuote(outMode), errExpr, elemSch)
	case ir.CollSetRemove:
		return fmt.Sprintf("_fariSetRemove(%s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), elemSch)
	case ir.CollSetUnion:
		return fmt.Sprintf("_fariSetUnion(%s, %s, %d, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, jsQuote(outMode), errExpr, elemSch)
	case ir.CollSetIntersect:
		return fmt.Sprintf("_fariSetIntersect(%s, %s, %d, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, elemSch)
	case ir.CollSetDiff:
		return fmt.Sprintf("_fariSetDiff(%s, %s, %d, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, elemSch)
	case ir.CollSetItems:
		return fmt.Sprintf("_fariSetItems(%s)", tgt)
	case ir.CollSetLen:
		return sc.fitLen(fmt.Sprintf("_fariSetLen(%s)", tgt), targetType)

	case ir.CollQueuePush:
		return fmt.Sprintf("_fariQueuePush(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, jsQuote(outMode), errExpr)
	case ir.CollQueuePop:
		return fmt.Sprintf("_fariQueuePop(%s, %s)", tgt, jsQuote(sc.detectPopShape(targetType)))
	case ir.CollQueuePeek:
		return fmt.Sprintf("_fariQueuePeek(%s)", tgt)
	case ir.CollQueueLen:
		return sc.fitLen(fmt.Sprintf("_fariQueueLen(%s)", tgt), targetType)

	case ir.CollPQueuePush:
		elem := sc.emitExpr(e.Args[0], nil)
		prio := "null"
		hasPrio := false
		if len(e.Args) > 1 {
			prio = sc.emitExpr(e.Args[1], nil)
			hasPrio = true
		}
		return fmt.Sprintf("_fariPQueuePush(%s, %s, %s, %t, %d, %s, %s, %s)", tgt, elem, prio, hasPrio, outMax, jsQuote(outMode), errExpr, pqCmpSch)
	case ir.CollPQueuePop:
		withPrio := tgtT != nil && tgtT.Priority != nil
		return fmt.Sprintf("_fariPQueuePop(%s, %t, %s)", tgt, withPrio, jsQuote(sc.detectPopShape(targetType)))
	case ir.CollPQueuePeek:
		withPrio := tgtT != nil && tgtT.Priority != nil
		return fmt.Sprintf("_fariPQueuePeek(%s, %t)", tgt, withPrio)
	case ir.CollPQueueLen:
		return sc.fitLen(fmt.Sprintf("_fariPQueueLen(%s)", tgt), targetType)

	case ir.CollArenaAlloc:
		elem := sc.emitExpr(e.Args[0], nil)
		shape := "result_ref"
		errVal := "null"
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
		return fmt.Sprintf("_fariArenaAlloc(%s, %s, %s, %s)", tgt, elem, jsQuote(shape), errVal)
	case ir.CollArenaGet:
		return fmt.Sprintf("_fariArenaGet(%s, %s)", tgt, sc.emitExpr(e.Args[0], nil))
	case ir.CollArenaSet:
		isRes := targetType != nil && targetType.Kind == ir.TypeResult
		errVal := "null"
		if isRes {
			errVal = sc.defaultErrExpr(targetType.Err)
		}
		return fmt.Sprintf("_fariArenaSet(%s, %s, %s, %t, %s)", tgt, sc.emitExpr(e.Args[0], nil), sc.emitExpr(e.Args[1], nil), isRes, errVal)
	case ir.CollArenaLen:
		return sc.fitLen(fmt.Sprintf("_fariArenaLen(%s)", tgt), targetType)
	}
	return "null"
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

func (sc *fnScope) fitLen(bigExpr string, targetType *ir.Type) string {
	if targetType != nil && targetType.Kind != ir.TypeUInt64 && ir.IsInt(targetType) {
		return fmt.Sprintf("_fariFitInt(%s, %s, \"checked\")", jsQuote(string(targetType.Kind)), bigExpr)
	}
	return bigExpr
}

func (sc *fnScope) emitHigherOrderSeqOp(e *ir.Expr, tgt string, tgtT *ir.Type) string {
	ord := ir.OrderAsc
	if e.SortOrder != "" {
		ord = e.SortOrder
	}
	var callExpr string
	isClosure := false
	arity := 1
	var keyRetT *ir.Type
	if e.Closure != nil {
		callExpr = sc.emitExpr(e.Closure, nil)
		isClosure = true
		ct := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Closure))
		if ct != nil && ct.Kind == ir.TypeClosure {
			if len(ct.Params) == 2 {
				arity = 2
			}
			keyRetT = ct.Return
		}
	} else if e.KeyFn != nil {
		callExpr = sc.emitExpr(e.KeyFn, nil)
		kt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.KeyFn))
		if kt != nil && kt.Kind == ir.TypeClosure {
			isClosure = true
			if len(kt.Params) == 2 {
				arity = 2
			}
			keyRetT = kt.Return
		} else if e.KeyFn.Kind == ir.ExprVar && sc.em.prog.LookupFunc(e.KeyFn.Name) != nil {
			fd := sc.em.prog.LookupFunc(e.KeyFn.Name)
			callExpr = fd.Name
			if len(fd.Params) == 2 {
				arity = 2
			}
			keyRetT = fd.Return
		}
	} else if e.Name != "" {
		callExpr = e.Name
		if fd := sc.em.prog.LookupFunc(e.Name); fd != nil {
			if len(fd.Params) == 2 {
				arity = 2
			}
			keyRetT = fd.Return
		}
	}

	var elemT *ir.Type
	if tgtT != nil {
		elemT = tgtT.Elem
	}
	elemSch := sc.em.schemaRef(elemT)
	switch e.CollOp {
	case ir.CollSeqMap:
		return fmt.Sprintf("_fariSeqMap(%s, %s)", tgt, sc.wrapCallableJS(callExpr, isClosure, 1))
	case ir.CollSeqFilter:
		return fmt.Sprintf("_fariSeqFilter(%s, %s)", tgt, sc.wrapCallableJS(callExpr, isClosure, 1))
	case ir.CollSeqPartition:
		return fmt.Sprintf("_fariSeqPartition(%s, %s)", tgt, sc.wrapCallableJS(callExpr, isClosure, 1))
	case ir.CollSeqSort:
		if callExpr == "" {
			return fmt.Sprintf("_fariSeqSort(%s, %s, null, \"default\", %s)", tgt, jsQuote(string(ord)), elemSch)
		}
		sortKind := "key"
		sortSch := sc.em.schemaRef(keyRetT)
		if arity == 2 {
			sortKind = "cmp"
			sortSch = elemSch
		}
		return fmt.Sprintf("_fariSeqSort(%s, %s, %s, %s, %s)", tgt, jsQuote(string(ord)), sc.wrapCallableJS(callExpr, isClosure, arity), jsQuote(sortKind), sortSch)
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
	errVal := "null"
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
		return sc.fitLen(fmt.Sprintf("_fariStrByteLen(%s)", tgt), targetType)
	case ir.StrScalarLen:
		return sc.fitLen(fmt.Sprintf("_fariStrScalarLen(%s)", tgt), targetType)
	case ir.StrByteAt:
		return fmt.Sprintf("_fariStrByteAt(%s, %s, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), jsQuote(outMode), errVal)
	case ir.StrScalarAt:
		return fmt.Sprintf("_fariStrScalarAt(%s, %s, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), jsQuote(outMode), errVal)
	case ir.StrByteSlice:
		return fmt.Sprintf("_fariStrByteSlice(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), sc.emitExpr(opAt(ops, 2), nil), outMax, jsQuote(outMode), errVal)
	case ir.StrScalarSlice:
		return fmt.Sprintf("_fariStrScalarSlice(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), sc.emitExpr(opAt(ops, 2), nil), outMax, jsQuote(outMode), errVal)
	case ir.StrSplit:
		var elMax uint64
		if targetType != nil && targetType.Kind == ir.TypeSeq && targetType.Elem != nil {
			elMax = sc.em.resolveType(targetType.Elem).Max
		}
		return fmt.Sprintf("_fariStrSplit(%s, %s, %d, %d)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, elMax)
	case ir.StrJoin:
		return fmt.Sprintf("_fariStrJoin(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, jsQuote(outMode), errVal)
	case ir.StrContains:
		return fmt.Sprintf("%s.includes(%s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	case ir.StrStartsWith:
		return fmt.Sprintf("%s.startsWith(%s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	case ir.StrEndsWith:
		return fmt.Sprintf("%s.endsWith(%s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	case ir.StrTrim:
		return fmt.Sprintf("%s.trim()", tgt)
	case ir.StrToBytes:
		return fmt.Sprintf("_fariUtf8Encode(%s)", tgt)
	case ir.StrFromBytes:
		return fmt.Sprintf("_fariStrFromBytes(%s, %d, %s)", tgt, outMax, errVal)
	case ir.StrConcat:
		return fmt.Sprintf("_fariStrConcat(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, jsQuote(outMode), errVal)
	case ir.StrEq:
		return fmt.Sprintf("(%s === %s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	}
	return "null"
}

func (sc *fnScope) emitBytesOp(e *ir.Expr, targetType *ir.Type) string {
	ops := collectOpExprs(e)
	tgt := sc.emitExpr(opAt(ops, 0), nil)
	outMode := "plain"
	errVal := "null"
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
		return sc.fitLen(fmt.Sprintf("BigInt(%s.length)", tgt), targetType)
	case ir.BytesAt:
		return fmt.Sprintf("_fariBytesAt(%s, %s, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), jsQuote(outMode), errVal)
	case ir.BytesSlice:
		return fmt.Sprintf("_fariBytesSlice(%s, %s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), sc.emitExpr(opAt(ops, 2), nil), outMax, jsQuote(outMode), errVal)
	case ir.BytesConcat:
		return fmt.Sprintf("_fariBytesConcat(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil), outMax, jsQuote(outMode), errVal)
	case ir.BytesEq:
		return fmt.Sprintf("_fariEq(%s, %s)", tgt, sc.emitExpr(opAt(ops, 1), nil))
	case ir.BytesHexEncode:
		return fmt.Sprintf("_fariBytesHexEncode(%s, %d, %s, %s)", tgt, outMax, jsQuote(outMode), errVal)
	case ir.BytesHexDecode:
		return fmt.Sprintf("_fariBytesHexDecode(%s, %d, %s)", tgt, outMax, errVal)
	}
	return "null"
}

func (sc *fnScope) emitRegexOp(e *ir.Expr, targetType *ir.Type) string {
	inp := e.Target
	if inp == nil && len(e.Args) > 0 {
		inp = e.Args[0]
	}
	tgt := sc.emitExpr(inp, nil)
	outMode := "plain"
	errVal := "null"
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
		return fmt.Sprintf("_fariRegexMatch(%s, %s, %d)", jsQuote(e.Pattern), tgt, e.MaxInputBytes)
	case ir.RegexFind:
		return fmt.Sprintf("_fariRegexFind(%s, %s, %d)", jsQuote(e.Pattern), tgt, e.MaxInputBytes)
	case ir.RegexCapture:
		return fmt.Sprintf("_fariRegexCapture(%s, %s, %d)", jsQuote(e.Pattern), tgt, e.MaxInputBytes)
	case ir.RegexReplace:
		var replExpr *ir.Expr
		if e.Target != nil && len(e.Args) > 0 {
			replExpr = e.Args[0]
		} else if len(e.Args) > 1 {
			replExpr = e.Args[1]
		}
		return fmt.Sprintf("_fariRegexReplace(%s, %s, %s, %d, %d, %s, %s)",
			jsQuote(e.Pattern), tgt, sc.emitExpr(replExpr, nil), e.MaxInputBytes, outMax, jsQuote(outMode), errVal)
	}
	return "null"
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
		return fmt.Sprintf("_fariTimeAdd(%s, %s)", args[0], args[1])
	case ir.TimeSub:
		return fmt.Sprintf("_fariTimeSub(%s, %s)", args[0], args[1])
	case ir.TimeDiff:
		u := e.TimeUnit
		if u == "" && targetType != nil {
			u = targetType.Unit
		}
		return fmt.Sprintf("_fariTimeDiff(%s, %s, %s)", args[0], args[1], jsQuote(string(u)))
	case ir.TimeCompare:
		return fmt.Sprintf("_fariTimeCompare(%s, %s)", args[0], args[1])
	case ir.TimeUnixMillis:
		return fmt.Sprintf("_fariTimeUnixMillis(%s)", args[0])
	case ir.TimeFromUnixMS:
		u := ir.TimeMS
		if targetType != nil && targetType.Unit != "" {
			u = targetType.Unit
		}
		return fmt.Sprintf("_fariTimeFromUnixMillis(%s, %s)", args[0], jsQuote(string(u)))
	case ir.DurationAdd:
		return fmt.Sprintf("_fariDurationAdd(%s, %s)", args[0], args[1])
	case ir.DurationSub:
		return fmt.Sprintf("_fariDurationSub(%s, %s)", args[0], args[1])
	case ir.DurationMul:
		return fmt.Sprintf("_fariDurationMul(%s, %s)", args[0], args[1])
	case ir.DurationDiv:
		return fmt.Sprintf("_fariDurationDiv(%s, %s)", args[0], args[1])
	case ir.DurationToUnit:
		u := e.TimeUnit
		if u == "" && targetType != nil && targetType.Kind == ir.TypeDuration {
			u = targetType.Unit
		}
		if targetType != nil && targetType.Kind == ir.TypeDuration {
			return fmt.Sprintf("_fariTimeMake(\"duration\", _fariScaleUnit(%s.value, %s.unit, %s), %s)", args[0], args[0], jsQuote(string(u)), jsQuote(string(u)))
		}
		return fmt.Sprintf("_fariScaleUnit(%s.value, %s.unit, %s)", args[0], args[0], jsQuote(string(u)))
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
		return fmt.Sprintf("_fariTimeMake(\"duration\", _fariScaleUnit(_fariAsBigInt(\"Int64\", %s), %s, %s), %s)", args[0], jsQuote(string(u)), jsQuote(string(outU)), jsQuote(string(outU)))
	}
	return "null"
}

func (sc *fnScope) emitJsonLit(e *ir.Expr) string {
	switch e.JsonKind {
	case ir.JsonMissing:
		return "_fariJsonLit(\"missing\", null)"
	case ir.JsonNull:
		return "_fariJsonLit(\"null\", null)"
	case ir.JsonBool:
		if e.Value != nil {
			return fmt.Sprintf("_fariJsonLit(\"bool\", Boolean(%s))", sc.emitExpr(e.Value, ir.TBool()))
		}
		return fmt.Sprintf("_fariJsonLit(\"bool\", %t)", e.BoolVal)
	case ir.JsonNumber:
		if e.Value != nil {
			return fmt.Sprintf("_fariJsonLit(\"number\", Number(%s))", sc.emitExpr(e.Value, nil))
		}
		if e.IntVal != 0 && e.FloatVal == 0 {
			return fmt.Sprintf("_fariJsonLit(\"number\", %d)", e.IntVal)
		}
		return fmt.Sprintf("_fariJsonLit(\"number\", %v)", e.FloatVal)
	case ir.JsonString:
		if e.Value != nil {
			return fmt.Sprintf("_fariJsonLit(\"string\", %s)", sc.emitExpr(e.Value, nil))
		}
		return fmt.Sprintf("_fariJsonLit(\"string\", %s)", jsQuote(e.StrVal))
	case ir.JsonArray:
		els := make([]string, len(e.Args))
		for i, a := range e.Args {
			els[i] = sc.emitExpr(a, nil)
		}
		return fmt.Sprintf("_fariJsonLit(\"array\", [%s])", strings.Join(els, ", "))
	case ir.JsonObject:
		pairs := make([]string, len(e.Fields))
		for i, fi := range e.Fields {
			pairs[i] = fmt.Sprintf("[%s, %s]", jsQuote(fi.Name), sc.emitExpr(fi.Value, nil))
		}
		return fmt.Sprintf("_fariJsonLit(\"object\", [%s])", strings.Join(pairs, ", "))
	}
	return "_fariJsonLit(\"null\", null)"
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
		valSch := "null"
		if inpT != nil {
			valSch = sc.em.typeSchemaJSON(inpT, map[string]bool{})
		}
		tk := "Utf8"
		var outMax uint64
		errVal := "\"encode error\""
		if targetType != nil && targetType.Kind == ir.TypeResult {
			errVal = sc.defaultErrExpr(targetType.Err)
			inner := sc.em.resolveType(targetType.Elem)
			if inner != nil {
				tk = string(inner.Kind)
				outMax = inner.Max
			}
		}
		return fmt.Sprintf("_fariJsonEncode(%s, %s, %s, %d, %s)", inpExpr, valSch, jsQuote(tk), outMax, errVal)
	case ir.JsonDecode:
		tgtSch := "null"
		errVal := "\"decode error\""
		if targetType != nil && targetType.Kind == ir.TypeResult {
			errVal = sc.defaultErrExpr(targetType.Err)
			tgtSch = sc.em.typeSchemaJSON(targetType.Elem, map[string]bool{})
		} else if len(e.TypeArgs) > 0 {
			tgtSch = sc.em.typeSchemaJSON(e.TypeArgs[0], map[string]bool{})
		}
		return fmt.Sprintf("_fariJsonDecode(%s, %s, %s)", inpExpr, tgtSch, errVal)
	case ir.JsonPresenceOf:
		elSch := "null"
		if targetType != nil && targetType.Kind == ir.TypeJsonPresence && targetType.Elem != nil {
			elSch = sc.em.typeSchemaJSON(targetType.Elem, map[string]bool{})
		}
		field := e.Field
		if field == "" && len(e.Args) > 0 && e.Args[0].Kind == ir.ExprConst {
			field = e.Args[0].StrVal
		}
		return fmt.Sprintf("_fariJsonPresenceOf(%s, %s, %s)", inpExpr, jsQuote(field), elSch)
	case ir.JsonGetField:
		fieldExpr := jsQuote(e.Field)
		if e.Field == "" && len(e.Args) > 0 {
			fieldExpr = sc.emitExpr(e.Args[0], nil)
		}
		outKind := "JsonValue"
		elSch := "null"
		if targetType != nil {
			outKind = string(targetType.Kind)
			if (targetType.Kind == ir.TypeJsonPresence || targetType.Kind == ir.TypeOption) && targetType.Elem != nil {
				elSch = sc.em.typeSchemaJSON(targetType.Elem, map[string]bool{})
			}
		}
		return fmt.Sprintf("_fariJsonGetField(%s, %s, %s, %s)", inpExpr, fieldExpr, jsQuote(outKind), elSch)
	}
	return "null"
}
