package emitjs

import (
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs/internal/emitjsw5"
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
		pol := sc.em.effectiveFloatPolicy(targetType)
		lit := "0"
		if math.IsNaN(e.FloatVal) {
			lit = "Number.NaN"
		} else if math.IsInf(e.FloatVal, 1) {
			lit = "Number.POSITIVE_INFINITY"
		} else if math.IsInf(e.FloatVal, -1) {
			lit = "Number.NEGATIVE_INFINITY"
		} else if e.FloatVal == 0 && math.Signbit(e.FloatVal) {
			lit = "-0.0"
		} else {
			lit = fmt.Sprintf("%v", e.FloatVal)
		}
		return fmt.Sprintf("_fariFloatGuard(%s, %s, %s)", lit, jsQuote(string(pol.NaN)), jsQuote(string(pol.Inf)))
	case ir.ConstTimestamp, ir.ConstDuration:
		var fallback ir.TimeUnit
		if targetType != nil {
			fallback = targetType.Unit
		}
		u := resolveJSTimeUnit(e.TimeUnit, fallback)
		tag := "timestamp"
		if e.ConstKind == ir.ConstDuration {
			tag = "duration"
		}
		return fmt.Sprintf("_fariTimeMake(%q, %dn, %s)", tag, e.IntVal, jsQuote(string(u)))
	case ir.ConstString:
		return jsQuote(e.StrVal)
	case ir.ConstBytes:
		parts := make([]string, len(e.BytesVal))
		for i, b := range e.BytesVal {
			parts[i] = fmt.Sprintf("%d", b)
		}
		return fmt.Sprintf("new Uint8Array([%s])", strings.Join(parts, ", "))
	default:
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "constant kind %q is not supported by JS ESM", e.ConstKind).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
}

func unaryOperand(e *ir.Expr) *ir.Expr {
	if e == nil {
		return nil
	}
	if e.Value != nil {
		return e.Value
	}
	if len(e.Args) > 0 {
		return e.Args[0]
	}
	return nil
}

func (sc *fnScope) emitUnary(e *ir.Expr, targetType *ir.Type) string {
	arg := unaryOperand(e)
	v := sc.emitExpr(arg, nil)
	vt := sc.em.resolveType(sc.em.inferExpr(sc.types, arg))
	if vt == nil {
		vt = sc.em.resolveType(targetType)
	}
	vtKind := ""
	if vt != nil {
		vtKind = string(vt.Kind)
	}
	plan, err := emitjsw5.TryPlanJsUnary(string(e.UnaryOp), vtKind, string(e.Overflow))
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "unary op %q is not supported by JS ESM", e.UnaryOp).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	switch plan.Action.Tag {
	case "UnaryNot":
		return fmt.Sprintf("(!(%s))", v)
	case "UnaryBitNot":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, jsQuote(vtKind), v)
	case "UnaryFloatIsNaN":
		return fmt.Sprintf("Number.isNaN(%s)", v)
	case "UnaryFloatIsInf":
		return fmt.Sprintf("(!Number.isNaN(%s) && !Number.isFinite(%s))", v, v)
	case "UnaryFixedHelper", "UnaryDurationHelper":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, v, jsQuote(plan.Overflow))
	case "UnaryFloatGuard":
		return fmt.Sprintf("_fariFloatGuard(%s(%s), %s)", plan.Helper, v, sc.floatPolicyExpr(vt))
	case "UnaryIntHelper":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, jsQuote(vtKind), v, jsQuote(plan.Overflow))
	case "UnaryErrBitNot":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "bit_not requires integer type on JS ESM").WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	case "UnaryErrNeg":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "negation unsupported on type %v for JS ESM", vt).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	case "UnaryErrAbs":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "abs unsupported on type %v for JS ESM", vt).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "unary op %q is not supported by JS ESM", e.UnaryOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func (em *emitter) effectiveFloatPolicy(vt *ir.Type) ir.Float64Policy {
	allowF64 := em.prog != nil && em.prog.Profile.AllowFloat64
	var pNan, pInf, pRnd string
	if allowF64 {
		pNan = string(em.prog.Profile.Float64.NaN)
		pInf = string(em.prog.Profile.Float64.Inf)
		pRnd = string(em.prog.Profile.Float64.Rounding)
	}
	hasType := vt != nil && vt.Kind == ir.TypeFloat64 && vt.Float != nil
	var tNan, tInf, tRnd string
	if hasType {
		tNan = string(vt.Float.NaN)
		tInf = string(vt.Float.Inf)
		tRnd = string(vt.Float.Rounding)
	}
	if out, err := emitjsw5.TryResolveFloatPolicy(allowF64, pNan, pInf, pRnd, hasType, tNan, tInf, tRnd); err == nil {
		return ir.Float64Policy{
			NaN:      ir.NaNPolicy(out.Nan),
			Inf:      ir.InfPolicy(out.Inf),
			Rounding: ir.RoundingMode(out.Rounding),
		}
	}
	pol := ir.DefaultFloat64Policy()
	if allowF64 {
		if em.prog.Profile.Float64.NaN != "" {
			pol.NaN = em.prog.Profile.Float64.NaN
		}
		if em.prog.Profile.Float64.Inf != "" {
			pol.Inf = em.prog.Profile.Float64.Inf
		}
		if em.prog.Profile.Float64.Rounding != "" {
			pol.Rounding = em.prog.Profile.Float64.Rounding
		}
	}
	if hasType {
		pol = *vt.Float
	}
	return pol
}

func (sc *fnScope) floatPolicyExpr(vt *ir.Type) string {
	pol := sc.em.effectiveFloatPolicy(vt)
	return fmt.Sprintf("%s, %s", jsQuote(string(pol.NaN)), jsQuote(string(pol.Inf)))
}

func (sc *fnScope) emitBinary(e *ir.Expr, targetType *ir.Type) string {
	if e.BinOp == ir.OpAnd {
		lv := sc.emitExpr(e.Left, ir.TBool())
		if sc.terminated {
			return "null"
		}
		res := sc.em.nextTemp("and")
		sc.line("let %s = false;", res)
		sc.line("if (%s) {", lv)
		sc.indent++
		rv := sc.emitExpr(e.Right, ir.TBool())
		if !sc.terminated {
			sc.line("%s = Boolean(%s);", res, rv)
		}
		sc.indent--
		sc.line("}")
		sc.terminated = false
		return res
	}
	if e.BinOp == ir.OpOr {
		lv := sc.emitExpr(e.Left, ir.TBool())
		if sc.terminated {
			return "null"
		}
		res := sc.em.nextTemp("or")
		sc.line("let %s = true;", res)
		sc.line("if (!(%s)) {", lv)
		sc.indent++
		rv := sc.emitExpr(e.Right, ir.TBool())
		if !sc.terminated {
			sc.line("%s = Boolean(%s);", res, rv)
		}
		sc.indent--
		sc.line("}")
		sc.terminated = false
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
	lv := sc.emitOperand(e.Left, numT)
	rv := sc.emitExpr(e.Right, numT)

	cmpT := lt
	if cmpT == nil {
		cmpT = rt
	}
	cmpKind := ""
	if cmpT != nil {
		cmpKind = string(cmpT.Kind)
	}
	numKind, typeRnd := "", ""
	if numT != nil {
		numKind = string(numT.Kind)
		typeRnd = string(numT.Rounding)
	}
	plan, err := emitjsw5.TryPlanJsBinary(string(e.BinOp), cmpKind, numKind, numT != nil, string(e.Overflow), string(e.Rounding), typeRnd)
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q is not supported by JS ESM", e.BinOp).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	switch plan.Action.Tag {
	case "BinFloatRel":
		polL := sc.em.effectiveFloatPolicy(lt)
		polR := sc.em.effectiveFloatPolicy(rt)
		nanPol, mErr := emitjsw5.TryMergeFloatNanPolicy(string(polL.NaN), string(polR.NaN))
		if mErr != nil {
			if polL.NaN == ir.NaNAllow || polR.NaN == ir.NaNAllow {
				nanPol = string(ir.NaNAllow)
			} else if polL.NaN == ir.NaNReject || polR.NaN == ir.NaNReject {
				nanPol = string(ir.NaNReject)
			} else {
				nanPol = string(polL.NaN)
			}
		}
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, jsQuote(plan.OpSym), lv, rv, jsQuote(nanPol))
	case "BinEqTyped":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, sc.em.schemaRef(cmpT), lv, rv)
	case "BinNeTyped":
		return fmt.Sprintf("!%s(%s, %s, %s)", plan.Helper, sc.em.schemaRef(cmpT), lv, rv)
	case "BinCmpTyped":
		return fmt.Sprintf("(%s(%s, %s, %s) %s 0)", plan.Helper, sc.em.schemaRef(cmpT), lv, rv, plan.OpSym)
	case "BinFixedArith":
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, lv, rv, jsQuote(plan.Rounding), jsQuote(plan.Overflow))
	case "BinFixedMod":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, lv, rv, jsQuote(plan.Overflow))
	case "BinFloatGuard":
		return fmt.Sprintf("%s((%s) %s (%s), %s)", plan.Helper, lv, plan.OpSym, rv, sc.floatPolicyExpr(numT))
	case "BinFloatDiv":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, lv, rv, sc.floatPolicyExpr(numT))
	case "BinIntArith":
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, jsQuote(plan.NumKind), lv, rv, jsQuote(plan.Overflow))
	case "BinIntBit":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, jsQuote(plan.NumKind), lv, rv)
	case "BinErrFixed":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q unsupported on Fixed for JS ESM", e.BinOp).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	case "BinErrFloat":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q unsupported on Float64 for JS ESM", e.BinOp).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	case "BinErrNonInt":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q unsupported on type %s for JS ESM", e.BinOp, numT.Kind).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q is not supported by JS ESM", e.BinOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

// castRounding is the rounding that the types of a cast name: a Fixed target's
// own, otherwise that of the type being cast.
func (em *emitter) castRounding(srcT, dstT *ir.Type) ir.RoundingMode {
	if dstT.Kind == ir.TypeResult {
		dstT = em.resolveType(dstT.Elem)
	}
	switch {
	case dstT != nil && dstT.Kind == ir.TypeFixed:
		return dstT.Rounding
	case srcT != nil && srcT.Kind == ir.TypeFixed:
		return srcT.Rounding
	case srcT != nil && srcT.Kind == ir.TypeFloat64:
		return em.effectiveFloatPolicy(srcT).Rounding
	}
	return ""
}

func (sc *fnScope) emitCast(e *ir.Expr, targetType *ir.Type) string {
	srcT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Value))
	dstT := sc.em.resolveType(targetType)
	if dstT == nil {
		dstT = sc.em.resolveType(e.Type)
	}
	if dstT == nil {
		return sc.emitExpr(e.Value, srcT)
	}
	pol := resolveJSOverflow(e.Overflow)
	rm := resolveJSRounding(e.Rounding, sc.em.castRounding(srcT, dstT))
	if dstT.Kind == ir.TypeResult {
		val := sc.emitOperand(e.Value, srcT)
		if sc.terminated {
			return "null"
		}
		inner := sc.em.resolveType(dstT.Elem)
		errExpr := sc.defaultErrExpr(dstT.Err)
		tmp := sc.em.nextTemp("cast")
		sc.line("let %s;", tmp)
		sc.line("try {")
		sc.indent++
		conv := sc.convertValue(e.Span, val, srcT, inner, pol, rm)
		sc.line("%s = _fariOk(%s);", tmp, conv)
		sc.indent--
		sc.line("} catch (_ce) {")
		sc.indent++
		sc.line("if (_ce instanceof _FariPropagate) throw _ce;")
		sc.line("%s = _fariErr(%s);", tmp, errExpr)
		sc.indent--
		sc.line("}")
		return tmp
	}
	val := sc.emitExpr(e.Value, srcT)
	if sc.terminated {
		return "null"
	}
	return sc.convertValue(e.Span, val, srcT, dstT, pol, rm)
}

func (sc *fnScope) convertValue(sp ir.Span, val string, srcT, dstT *ir.Type, pol ir.OverflowPolicy, rm ir.RoundingMode) string {
	if dstT == nil {
		return val
	}
	srcKind := ""
	if srcT != nil {
		srcKind = string(srcT.Kind)
	}
	plan, err := emitjsw5.TryPlanJsCast(ir.EqualType(srcT, dstT), srcKind, srcT != nil, string(dstT.Kind), string(pol), string(rm), string(dstT.Rounding))
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "cast from %s to %s is not supported by JS ESM", srcKind, dstT.Kind).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	switch plan.Action.Tag {
	case "CastIdentity":
		return val
	case "CastNumeric":
		nanPol, infPol := "reject", "reject"
		if dstT.Kind == ir.TypeFloat64 {
			polF := sc.em.effectiveFloatPolicy(dstT)
			nanPol, infPol = string(polF.NaN), string(polF.Inf)
		}
		return fmt.Sprintf("_fariCastNumeric(%s, %s, %s, %d, %d, %s, %s, %s, %s)",
			val, jsQuote(srcKind), jsQuote(string(dstT.Kind)),
			dstT.Scale, dstT.Precision, jsQuote(plan.Rounding), jsQuote(plan.Overflow),
			jsQuote(nanPol), jsQuote(infPol))
	case "CastErrNonNumeric":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "cannot cast %s to %s on JS ESM", srcT.Kind, dstT.Kind).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	case "CastTimestamp":
		return fmt.Sprintf("_fariTimeMake(\"timestamp\", _fariScaleUnit(%s.value, %s.unit, %s), %s)", val, val, jsQuote(string(dstT.Unit)), jsQuote(string(dstT.Unit)))
	case "CastDuration":
		return fmt.Sprintf("_fariTimeMake(\"duration\", _fariScaleUnit(%s.value, %s.unit, %s), %s)", val, val, jsQuote(string(dstT.Unit)), jsQuote(string(dstT.Unit)))
	case "CastSeq":
		tmp := sc.em.nextTemp("seqc")
		sc.line("const %s = _fariValidate(%s, %s.slice(), \"cast\");", tmp, sc.em.schemaRef(dstT), val)
		return tmp
	case "CastErrMismatch":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "cast from %s to %s is not supported by JS ESM", srcT.Kind, dstT.Kind).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	default:
		return fmt.Sprintf("_fariValidate(%s, %s, \"cast\")", sc.em.schemaRef(dstT), val)
	}
}

func (sc *fnScope) defaultErrExpr(errT *ir.Type) string {
	et := sc.em.resolveType(errT)
	kind := ""
	if et != nil {
		kind = string(et.Kind)
	}
	plan, err := emitjsw5.TryPlanJsDefaultErr(kind)
	if err != nil {
		return `"error"`
	}
	switch plan.Action.Tag {
	case "DefErrLiteral":
		return plan.Literal
	case "DefErrFixed":
		return fmt.Sprintf("_fariFixedMake(0n, %d, %d, \"checked\")", et.Scale, et.Precision)
	case "DefErrTimestamp", "DefErrDuration":
		u := resolveJSTimeUnit(et.Unit, "")
		tag := "timestamp"
		if plan.Action.Tag == "DefErrDuration" {
			tag = "duration"
		}
		return fmt.Sprintf("_fariTimeMake(%q, 0n, %s)", tag, jsQuote(string(u)))
	case "DefErrTuple":
		parts := make([]string, len(et.Elems))
		for i, el := range et.Elems {
			parts[i] = sc.defaultErrExpr(el)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case "DefErrChoice":
		if len(et.Variants) > 0 {
			v := et.Variants[0]
			hasTag := false
			for _, f := range v.Fields {
				if f.Name == "tag" {
					hasTag = true
				}
			}
			var parts []string
			if !hasTag {
				parts = append(parts, fmt.Sprintf("tag: %s", jsQuote(v.Name)))
			}
			parts = append(parts, fmt.Sprintf("__tag: %d", v.Tag))
			for _, f := range v.Fields {
				parts = append(parts, fmt.Sprintf("%s: %s", propKey(f.Name), sc.defaultErrExpr(f.Type)))
			}
			return fmt.Sprintf("_fariChoiceBrand(%s, { %s })", jsQuote(v.Name), strings.Join(parts, ", "))
		}
	case "DefErrRecord":
		parts := make([]string, len(et.Fields))
		for i, f := range et.Fields {
			parts[i] = fmt.Sprintf("%s: %s", propKey(f.Name), sc.defaultErrExpr(f.Type))
		}
		return "_fariBrand(\"record\", { " + strings.Join(parts, ", ") + " })"
	}
	return `"error"`
}

func (sc *fnScope) emitFold(e *ir.Expr, targetType *ir.Type) string {
	seqExpr := sc.emitOperand(e.Target, nil)
	if sc.terminated {
		return "null"
	}
	seqT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
	accT := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Init))
	if accT == nil {
		accT = targetType
	}
	initExpr := sc.emitExpr(e.Init, accT)
	if sc.terminated {
		return "null"
	}

	maxSteps := e.MaxSteps
	if sc.em.prog.Profile.MaxLoopSteps > 0 && (maxSteps == 0 || sc.em.prog.Profile.MaxLoopSteps < maxSteps) {
		maxSteps = sc.em.prog.Profile.MaxLoopSteps
	}
	rawVar := sc.em.nextTemp("fraw")
	seqVar := sc.em.nextTemp("fseq")
	sc.line("const %s = %s;", rawVar, seqExpr)
	var elemT *ir.Type
	if seqT != nil {
		switch seqT.Kind {
		case ir.TypeSeq:
			sc.line("const %s = %s;", seqVar, rawVar)
			elemT = seqT.Elem
		case ir.TypeMap:
			sc.line("const %s = %s.entries;", seqVar, rawVar)
			elemT = ir.TTuple(seqT.Key, seqT.Elem)
		case ir.TypeSet, ir.TypeQueue:
			sc.line("const %s = %s.items;", seqVar, rawVar)
			elemT = seqT.Elem
		case ir.TypePQueue:
			sc.line("const %s = %s.items.map((it) => it.elem);", seqVar, rawVar)
			elemT = seqT.Elem
		default:
			sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "fold requires collection target on JS ESM, got %s", seqT.Kind).WithTarget(string(caps.TargetJSESM)))
			return "undefined"
		}
	} else {
		sc.line("const %s = Array.isArray(%s) ? %s : (%s && Array.isArray(%s.entries) ? %s.entries : (%s && %s.kind === \"pqueue\" ? %s.items.map((it) => it.elem) : (%s && Array.isArray(%s.items) ? %s.items : [])));",
			seqVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar)
	}
	if maxSteps > 0 {
		sc.line("if (%s.length > %d) _fariFail(\"F5-BOUND\", \"fold input length \" + %s.length + \" exceeds max steps %d\");",
			seqVar, maxSteps, seqVar, maxSteps)
	}
	if seqT != nil && seqT.Max > 0 {
		sc.line("if (%s.length > %d) _fariFail(\"F5-BOUND\", \"fold collection exceeds declared max %d\");",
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
	sc.terminated = false
	stepVal := sc.emitExpr(e.Step, accT)
	if !sc.terminated {
		sc.line("%s = %s;", accVar, stepVal)
	}
	sc.popScope(pv, pt)
	sc.indent--
	sc.line("}")
	sc.terminated = false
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
	if !sc.terminated {
		sc.line("%s = %s;", frame.accVar, v)
		if e.Kind == ir.ExprFoldBreak {
			sc.line("break %s;", frame.jsLabel)
		} else {
			sc.line("continue %s;", frame.jsLabel)
		}
		sc.terminated = true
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
		if sc.terminated {
			sc.popScope(pv, pt)
			return "null"
		}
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
	sc.terminated = false
	bVal := sc.emitExpr(e.Body, resType)
	if !sc.terminated {
		if resType == nil || resType.Kind == ir.TypeUnit || resType.Kind == ir.TypeNever || (bt != nil && (bt.Kind == ir.TypeUnit || bt.Kind == ir.TypeNever)) {
			sc.line("void (%s);", bVal)
		} else {
			sc.line("%s = %s;", resVar, bVal)
		}
	}
	sc.indent--
	sc.line("}")
	sc.terminated = false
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
				if sc.terminated {
					return "null"
				}
				sc.line("%s = %s;", frame.resVar, v)
			} else {
				sc.line("%s = null;", frame.resVar)
			}
		}
		if frame.brokeVar != "" {
			sc.line("%s = true;", frame.brokeVar)
		}
		sc.line("break %s;", frame.jsLabel)
		sc.terminated = true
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
			if sc.terminated {
				return "null"
			}
			tmp := sc.em.nextTemp("cont")
			sc.line("const %s = %s;", tmp, valExpr)
			tmps[i] = tmp
		}
		for i, v := range frame.vars {
			sc.line("%s = %s;", v, tmps[i])
		}
	}
	sc.line("continue %s;", frame.jsLabel)
	sc.terminated = true
	return "null"
}

func (sc *fnScope) emitMatchExpr(e *ir.Expr, targetType *ir.Type) string {
	scrut := e.Target
	if scrut == nil {
		scrut = e.Value
	}
	scrutT := sc.em.resolveType(sc.em.inferExpr(sc.types, scrut))
	scrutExpr := sc.emitExpr(scrut, scrutT)
	if sc.terminated {
		return "null"
	}
	scrutVar := sc.em.nextTemp("ms")
	sc.line("const %s = %s;", scrutVar, scrutExpr)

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
		sc.terminated = false
		if arm.Guard != nil {
			guardOK = sc.emitExpr(arm.Guard, ir.TBool())
		}
		if !sc.terminated {
			sc.line("if (%s) {", guardOK)
			sc.indent++
			sc.line("%s = true;", matchedVar)
			bodyVal := sc.emitExpr(arm.Body, targetType)
			if !sc.terminated {
				sc.line("%s = %s;", resVar, bodyVal)
			}
			sc.indent--
			sc.line("}")
		}
		sc.terminated = false
		sc.indent--
		sc.line("}")
		sc.popScope(pv, pt)
		sc.indent--
		sc.line("}")
	}
	sc.terminated = false
	sc.line("if (!%s) _fariFail(\"F5-COVER\", \"non-exhaustive match at runtime\");", matchedVar)
	return resVar
}

func (sc *fnScope) emitMatchStmt(st *ir.Stmt) {
	scrut := st.Expr
	if scrut == nil {
		scrut = st.Value
	}
	scrutT := sc.em.resolveType(sc.em.inferExpr(sc.types, scrut))
	scrutExpr := sc.emitExpr(scrut, scrutT)
	if sc.terminated {
		return
	}
	scrutVar := sc.em.nextTemp("sms")
	sc.line("const %s = %s;", scrutVar, scrutExpr)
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
		sc.terminated = false
		if arm.Guard != nil {
			guardOK = sc.emitExpr(arm.Guard, ir.TBool())
		}
		if !sc.terminated {
			sc.line("if (%s) {", guardOK)
			sc.indent++
			sc.line("%s = true;", matchedVar)
			bv := sc.emitExpr(arm.Body, nil)
			if !sc.terminated {
				sc.line("void (%s);", bv)
			}
			sc.indent--
			sc.line("}")
		}
		sc.terminated = false
		sc.indent--
		sc.line("}")
		sc.popScope(pv, pt)
		sc.indent--
		sc.line("}")
	}
	sc.terminated = false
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
		*conds = append(*conds, fmt.Sprintf("%s && (_fariBrandOf(%s) === \"choice\" || _fariBrandOf(%s) === undefined) && _fariChoiceVariant(%s) === %s", valExpr, valExpr, valExpr, valExpr, jsQuote(p.Name)))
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
	var outMin, outMax uint64
	if targetType != nil {
		if targetType.Kind == ir.TypeResult {
			outMode = "result"
			errExpr = sc.defaultErrExpr(targetType.Err)
			inner := sc.em.resolveType(targetType.Elem)
			if inner != nil {
				outMin, outMax = inner.Min, inner.Max
			}
		} else if targetType.Kind == ir.TypeOption {
			outMode = "option"
		} else {
			outMin, outMax = targetType.Min, targetType.Max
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

	var tgt string
	if len(e.Args) > 0 || e.Closure != nil || e.KeyFn != nil {
		tgt = sc.emitOperand(e.Target, tgtT)
	} else {
		tgt = sc.emitExpr(e.Target, tgtT)
	}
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
		lo := sc.emitOperand(e.Args[0], nil)
		hi := sc.emitExpr(e.Args[1], nil)
		return fmt.Sprintf("_fariSeqSlice(%s, %s, %s, %d, %d, %s, %s)", tgt, lo, hi, outMin, outMax, jsQuote(outMode), errExpr)
	case ir.CollSeqAppend:
		v := sc.emitExpr(e.Args[0], nil)
		return fmt.Sprintf("_fariSeqAppend(%s, %s, %d, %d, %s, %s)", tgt, v, outMin, outMax, jsQuote(outMode), errExpr)
	case ir.CollSeqConcat:
		rhs := sc.emitExpr(e.Args[0], nil)
		return fmt.Sprintf("_fariSeqConcat(%s, %s, %d, %d, %s, %s)", tgt, rhs, outMin, outMax, jsQuote(outMode), errExpr)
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
		k := sc.emitOperand(e.Args[0], nil)
		return fmt.Sprintf("_fariMapPut(%s, %s, %s, %d, %s, %s, %s)", tgt, k, sc.emitExpr(e.Args[1], nil), outMax, jsQuote(outMode), errExpr, mapKeySch)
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
		return fmt.Sprintf("_fariSetIntersect(%s, %s, %d, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, jsQuote(outMode), errExpr, elemSch)
	case ir.CollSetDiff:
		return fmt.Sprintf("_fariSetDiff(%s, %s, %d, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, jsQuote(outMode), errExpr, elemSch)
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
		var elem string
		prio := "null"
		hasPrio := false
		if len(e.Args) > 1 {
			elem = sc.emitOperand(e.Args[0], nil)
			prio = sc.emitExpr(e.Args[1], nil)
			hasPrio = true
		} else {
			elem = sc.emitExpr(e.Args[0], nil)
		}
		return fmt.Sprintf("_fariPQueuePush(%s, %s, %s, %t, %d, %s, %s, %s)", tgt, elem, prio, hasPrio, outMax, jsQuote(outMode), errExpr, pqCmpSch)
	case ir.CollPQueuePop:
		withPrio := sc.em.pqPopWithPrio(tgtT, targetType)
		return fmt.Sprintf("_fariPQueuePop(%s, %t, %s)", tgt, withPrio, jsQuote(sc.detectPopShape(targetType)))
	case ir.CollPQueuePeek:
		withPrio := sc.em.pqPeekWithPrio(tgtT, targetType)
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
		ref := sc.emitOperand(e.Args[0], nil)
		return fmt.Sprintf("_fariArenaSet(%s, %s, %s, %t, %s)", tgt, ref, sc.emitExpr(e.Args[1], nil), isRes, errVal)
	case ir.CollArenaLen:
		return sc.fitLen(fmt.Sprintf("_fariArenaLen(%s)", tgt), targetType)
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "collection op %q is not supported by JS ESM", e.CollOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func (em *emitter) typesEqual(a, b *ir.Type) bool {
	return em.typesEqualDepth(a, b, 0)
}

func (em *emitter) typesEqualDepth(a, b *ir.Type, depth int) bool {
	if depth > 64 {
		return false
	}
	ra := em.resolveType(a)
	rb := em.resolveType(b)
	if ra == nil || rb == nil {
		return ra == nil && rb == nil
	}
	if ra.Kind != rb.Kind {
		return false
	}
	switch ra.Kind {
	case ir.TypeTuple:
		if len(ra.Elems) != len(rb.Elems) {
			return false
		}
		for i := range ra.Elems {
			if !em.typesEqualDepth(ra.Elems[i], rb.Elems[i], depth+1) {
				return false
			}
		}
		return true
	case ir.TypeOption, ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypeJsonPresence:
		return em.typesEqualDepth(ra.Elem, rb.Elem, depth+1)
	case ir.TypeArena, ir.TypeRef:
		return ra.Name == rb.Name && em.typesEqualDepth(ra.Elem, rb.Elem, depth+1)
	case ir.TypeMap:
		return em.typesEqualDepth(ra.Key, rb.Key, depth+1) && em.typesEqualDepth(ra.Elem, rb.Elem, depth+1)
	case ir.TypePQueue:
		return ra.Order == rb.Order && em.typesEqualDepth(ra.Elem, rb.Elem, depth+1) && em.typesEqualDepth(ra.Priority, rb.Priority, depth+1)
	case ir.TypeResult:
		return em.typesEqualDepth(ra.Elem, rb.Elem, depth+1) && em.typesEqualDepth(ra.Err, rb.Err, depth+1)
	case ir.TypeRecord, ir.TypeChoice:
		if ra.Name != "" || rb.Name != "" {
			return ra.Name == rb.Name
		}
		return len(ra.Fields) == len(rb.Fields) && len(ra.Variants) == len(rb.Variants)
	case ir.TypeFixed:
		return ra.Scale == rb.Scale
	case ir.TypeTimestamp, ir.TypeDuration:
		return ra.Unit == rb.Unit
	default:
		return true
	}
}

func (em *emitter) isPQElemPrioPair(t, elemT, prioT *ir.Type) bool {
	if prioT == nil {
		return false
	}
	r := em.resolveType(t)
	return r != nil && r.Kind == ir.TypeTuple && len(r.Elems) == 2 &&
		em.typesEqual(r.Elems[0], elemT) && em.typesEqual(r.Elems[1], prioT)
}

func (em *emitter) pqPeekWithPrio(tgtT, outT *ir.Type) bool {
	if tgtT == nil || tgtT.Priority == nil {
		return false
	}
	outRT := em.resolveType(outT)
	if outRT == nil || outRT.Kind != ir.TypeOption {
		return false
	}
	return em.isPQElemPrioPair(outRT.Elem, tgtT.Elem, tgtT.Priority)
}

func (em *emitter) pqPopWithPrio(tgtT, outT *ir.Type) bool {
	if tgtT == nil || tgtT.Priority == nil {
		return false
	}
	outRT := em.resolveType(outT)
	if outRT == nil {
		return false
	}
	if outRT.Kind == ir.TypeTuple && len(outRT.Elems) == 2 {
		opt := em.resolveType(outRT.Elems[0])
		return opt != nil && opt.Kind == ir.TypeOption && em.isPQElemPrioPair(opt.Elem, tgtT.Elem, tgtT.Priority)
	}
	if outRT.Kind == ir.TypeOption {
		inner := em.resolveType(outRT.Elem)
		if inner == nil {
			return false
		}
		if inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 {
			sec := em.resolveType(inner.Elems[1])
			if sec != nil && sec.Kind == ir.TypePQueue {
				return em.isPQElemPrioPair(inner.Elems[0], tgtT.Elem, tgtT.Priority)
			}
			return em.isPQElemPrioPair(inner, tgtT.Elem, tgtT.Priority)
		}
	}
	return false
}

func (sc *fnScope) detectPopShape(t *ir.Type) string {
	t = sc.em.resolveType(t)
	isOpt := t != nil && t.Kind == ir.TypeOption
	innerIsPair := false
	secondIsQ := false
	if isOpt {
		inner := sc.em.resolveType(t.Elem)
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 {
			innerIsPair = true
			second := sc.em.resolveType(inner.Elems[1])
			secondIsQ = second != nil && (second.Kind == ir.TypeQueue || second.Kind == ir.TypePQueue)
		}
	}
	if shape, err := emitjsw5.TryPlanJsPopShape(isOpt, innerIsPair, secondIsQ); err == nil {
		return shape
	}
	return "pair"
}

func (sc *fnScope) fitLen(bigExpr string, targetType *ir.Type) string {
	tKind := ""
	if targetType != nil {
		tKind = string(targetType.Kind)
	}
	if need, err := emitjsw5.TryJsNeedsFitLen(targetType != nil, tKind); err == nil && need {
		return fmt.Sprintf("_fariFitInt(%s, %s, \"checked\")", jsQuote(tKind), bigExpr)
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
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "higher-order seq op %q is not supported by JS ESM", e.CollOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}
