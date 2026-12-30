package emitpy

import (
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy/internal/emitpyw5"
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
		pol := sc.em.effectiveFloatPolicy(targetType)
		lit := "0.0"
		if math.IsNaN(e.FloatVal) {
			lit = `float("nan")`
		} else if math.IsInf(e.FloatVal, 1) {
			lit = `float("inf")`
		} else if math.IsInf(e.FloatVal, -1) {
			lit = `float("-inf")`
		} else if e.FloatVal == 0 && math.Signbit(e.FloatVal) {
			lit = `float("-0.0")`
		} else {
			lit = fmt.Sprintf("float(%#v)", e.FloatVal)
		}
		return fmt.Sprintf("_fari_float_guard(%s, %s, %s)", lit, pyQuote(string(pol.NaN)), pyQuote(string(pol.Inf)))
	case ir.ConstTimestamp, ir.ConstDuration:
		var fallback ir.TimeUnit
		if targetType != nil {
			fallback = targetType.Unit
		}
		u := resolvePyTimeUnit(e.TimeUnit, fallback)
		tag := "timestamp"
		if e.ConstKind == ir.ConstDuration {
			tag = "duration"
		}
		return fmt.Sprintf("_fari_time_make(%q, %d, %s)", tag, e.IntVal, pyQuote(string(u)))
	case ir.ConstString:
		return pyQuote(e.StrVal)
	case ir.ConstBytes:
		parts := make([]string, len(e.BytesVal))
		for i, b := range e.BytesVal {
			parts[i] = fmt.Sprintf("%d", b)
		}
		return fmt.Sprintf("bytes([%s])", strings.Join(parts, ", "))
	default:
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "constant kind %q is not supported by Python", e.ConstKind).WithTarget(string(caps.TargetPython)))
		return "None"
	}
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
	if out, err := emitpyw5.TryResolveFloatPolicy(allowF64, pNan, pInf, pRnd, hasType, tNan, tInf, tRnd); err == nil {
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
	return fmt.Sprintf("%s, %s", pyQuote(string(pol.NaN)), pyQuote(string(pol.Inf)))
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
	plan, err := emitpyw5.TryPlanPyUnary(string(e.UnaryOp), vtKind, string(e.Overflow))
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "unary op %q is not supported by Python", e.UnaryOp).WithTarget(string(caps.TargetPython)))
		return "None"
	}
	switch plan.Action.Tag {
	case "UnaryNot":
		return fmt.Sprintf("(not (%s))", v)
	case "UnaryBitNot":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, pyQuote(vtKind), v)
	case "UnaryFloatIsNaN", "UnaryFloatIsInf":
		return fmt.Sprintf("%s(%s)", plan.Helper, v)
	case "UnaryFixedHelper", "UnaryDurationHelper":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, v, pyQuote(plan.Overflow))
	case "UnaryFloatGuard":
		return fmt.Sprintf("_fari_float_guard(%s(%s), %s)", plan.Helper, v, sc.floatPolicyExpr(vt))
	case "UnaryIntHelper":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, pyQuote(vtKind), v, pyQuote(plan.Overflow))
	case "UnaryErrBitNot":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "bit_not requires integer type on Python").WithTarget(string(caps.TargetPython)))
		return "None"
	case "UnaryErrNeg":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "negation unsupported on type %v for Python", vt).WithTarget(string(caps.TargetPython)))
		return "None"
	case "UnaryErrAbs":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "abs unsupported on type %v for Python", vt).WithTarget(string(caps.TargetPython)))
		return "None"
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "unary op %q is not supported by Python", e.UnaryOp).WithTarget(string(caps.TargetPython)))
	return "None"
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
	plan, err := emitpyw5.TryPlanPyBinary(string(e.BinOp), cmpKind, numKind, numT != nil, string(e.Overflow), string(e.Rounding), typeRnd)
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q is not supported by Python", e.BinOp).WithTarget(string(caps.TargetPython)))
		return "None"
	}
	switch plan.Action.Tag {
	case "BinFloatRel":
		polL := sc.em.effectiveFloatPolicy(lt)
		polR := sc.em.effectiveFloatPolicy(rt)
		nanPol, mErr := emitpyw5.TryMergeFloatNanPolicy(string(polL.NaN), string(polR.NaN))
		if mErr != nil {
			if polL.NaN == ir.NaNAllow || polR.NaN == ir.NaNAllow {
				nanPol = string(ir.NaNAllow)
			} else if polL.NaN == ir.NaNReject || polR.NaN == ir.NaNReject {
				nanPol = string(ir.NaNReject)
			} else {
				nanPol = string(polL.NaN)
			}
		}
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, pyQuote(plan.OpSym), lv, rv, pyQuote(nanPol))
	case "BinEq":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, lv, rv)
	case "BinNe":
		return fmt.Sprintf("(not %s(%s, %s))", plan.Helper, lv, rv)
	case "BinCmp":
		return fmt.Sprintf("(%s(%s, %s) %s 0)", plan.Helper, lv, rv, plan.OpSym)
	case "BinFixedArith":
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, lv, rv, pyQuote(plan.Rounding), pyQuote(plan.Overflow))
	case "BinFixedMod":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, lv, rv, pyQuote(plan.Overflow))
	case "BinFloatGuard":
		return fmt.Sprintf("%s((%s) %s (%s), %s)", plan.Helper, lv, plan.OpSym, rv, sc.floatPolicyExpr(numT))
	case "BinFloatDiv":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, lv, rv, sc.floatPolicyExpr(numT))
	case "BinIntArith":
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, pyQuote(plan.NumKind), lv, rv, pyQuote(plan.Overflow))
	case "BinIntBit":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, pyQuote(plan.NumKind), lv, rv)
	case "BinErrFixed":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q unsupported on Fixed for Python", e.BinOp).WithTarget(string(caps.TargetPython)))
		return "None"
	case "BinErrFloat":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q unsupported on Float64 for Python", e.BinOp).WithTarget(string(caps.TargetPython)))
		return "None"
	case "BinErrNonInt":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q unsupported on type %s for Python", e.BinOp, numT.Kind).WithTarget(string(caps.TargetPython)))
		return "None"
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "binary op %q is not supported by Python", e.BinOp).WithTarget(string(caps.TargetPython)))
	return "None"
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
	pol := resolvePyOverflow(e.Overflow)
	rm := resolvePyRounding(e.Rounding, sc.em.castRounding(srcT, dstT))
	if dstT.Kind == ir.TypeResult {
		val := sc.emitOperand(e.Value, srcT)
		inner := sc.em.resolveType(dstT.Elem)
		errExpr := sc.defaultErrExpr(dstT.Err)
		tmp := sc.em.nextTemp("cast")
		sc.line("try:")
		sc.indent++
		conv := sc.convertValue(e.Span, val, srcT, inner, pol, rm)
		sc.line("%s = _fari_ok(%s)", tmp, conv)
		sc.indent--
		sc.line("except _FariPropagate:")
		sc.indent++
		sc.line("raise")
		sc.indent--
		sc.line("except Exception:")
		sc.indent++
		sc.line("%s = _fari_err(%s)", tmp, errExpr)
		sc.indent--
		return tmp
	}
	val := sc.emitExpr(e.Value, srcT)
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
	plan, err := emitpyw5.TryPlanPyCast(ir.EqualType(srcT, dstT), srcKind, srcT != nil, string(dstT.Kind), string(pol), string(rm), string(dstT.Rounding))
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "cast from %s to %s is not supported by Python", srcKind, dstT.Kind).WithTarget(string(caps.TargetPython)))
		return "None"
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
		return fmt.Sprintf("_fari_cast_numeric(%s, %s, %s, %d, %d, %s, %s, %s, %s)",
			val, pyQuote(srcKind), pyQuote(string(dstT.Kind)),
			dstT.Scale, dstT.Precision, pyQuote(plan.Rounding), pyQuote(plan.Overflow),
			pyQuote(nanPol), pyQuote(infPol))
	case "CastErrNonNumeric":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "cannot cast %s to %s on Python", srcT.Kind, dstT.Kind).WithTarget(string(caps.TargetPython)))
		return "None"
	case "CastTimestamp":
		return fmt.Sprintf("_fari_time_make(\"timestamp\", _fari_scale_unit(%s.value, %s.unit, %s), %s)", val, val, pyQuote(string(dstT.Unit)), pyQuote(string(dstT.Unit)))
	case "CastDuration":
		return fmt.Sprintf("_fari_time_make(\"duration\", _fari_scale_unit(%s.value, %s.unit, %s), %s)", val, val, pyQuote(string(dstT.Unit)), pyQuote(string(dstT.Unit)))
	case "CastSeq":
		sch := fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(dstT, map[string]bool{})))
		tmp := sc.em.nextTemp("seqc")
		sc.line("%s = _fari_validate(%s, list(%s), \"cast\")", tmp, sch, val)
		return tmp
	case "CastErrMismatch":
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "cast from %s to %s is not supported by Python", srcT.Kind, dstT.Kind).WithTarget(string(caps.TargetPython)))
		return "None"
	default:
		sch := fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(dstT, map[string]bool{})))
		return fmt.Sprintf("_fari_validate(%s, %s, \"cast\")", sch, val)
	}
}

func (sc *fnScope) defaultErrExpr(errT *ir.Type) string {
	et := sc.em.resolveType(errT)
	kind := ""
	if et != nil {
		kind = string(et.Kind)
	}
	plan, err := emitpyw5.TryPlanPyDefaultErr(kind)
	if err != nil {
		return `"error"`
	}
	switch plan.Action.Tag {
	case "DefErrLiteral":
		return plan.Literal
	case "DefErrFixed":
		return fmt.Sprintf("_fari_fixed_make(0, %d, %d, \"checked\")", et.Scale, et.Precision)
	case "DefErrTimestamp", "DefErrDuration":
		u := resolvePyTimeUnit(et.Unit, "")
		tag := "timestamp"
		if plan.Action.Tag == "DefErrDuration" {
			tag = "duration"
		}
		return fmt.Sprintf("_fari_time_make(%q, 0, %s)", tag, pyQuote(string(u)))
	case "DefErrTuple":
		parts := make([]string, len(et.Elems))
		for i, el := range et.Elems {
			parts[i] = sc.defaultErrExpr(el)
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case "DefErrChoice":
		if len(et.Variants) > 0 {
			v := et.Variants[0]
			cname := choiceVariantClass(et.Name, v.Name)
			parts := make([]string, len(v.Fields))
			for i, f := range v.Fields {
				parts[i] = fmt.Sprintf("%s=%s", f.Name, sc.defaultErrExpr(f.Type))
			}
			return fmt.Sprintf("%s(%s)", cname, strings.Join(parts, ", "))
		}
	case "DefErrRecord":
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
	seqExpr := sc.emitOperand(e.Target, nil)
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
	rawVar := sc.em.nextTemp("fraw")
	seqVar := sc.em.nextTemp("fseq")
	sc.line("%s = %s", rawVar, seqExpr)
	var elemT *ir.Type
	if seqT != nil {
		switch seqT.Kind {
		case ir.TypeSeq:
			sc.line("%s = %s", seqVar, rawVar)
			elemT = seqT.Elem
		case ir.TypeMap:
			sc.line("%s = list(%s.entries)", seqVar, rawVar)
			elemT = ir.TTuple(seqT.Key, seqT.Elem)
		case ir.TypeSet, ir.TypeQueue:
			sc.line("%s = list(%s.items)", seqVar, rawVar)
			elemT = seqT.Elem
		case ir.TypePQueue:
			sc.line("%s = [it[0] for it in %s.items]", seqVar, rawVar)
			elemT = seqT.Elem
		default:
			sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "fold requires collection target on Python, got %s", seqT.Kind).WithTarget(string(caps.TargetPython)))
			return "None"
		}
	} else {
		sc.line("%s = %s if isinstance(%s, list) else (list(%s.entries) if isinstance(%s, FariMap) else ([it[0] for it in %s.items] if isinstance(%s, FariPQueue) else (list(%s.items) if hasattr(%s, \"items\") else [])))",
			seqVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar, rawVar)
	}
	if maxSteps > 0 {
		sc.line("if len(%s) > %d: _fari_fail(\"F5-BOUND\", f\"fold input length {len(%s)} exceeds max steps %d\")",
			seqVar, maxSteps, seqVar, maxSteps)
	}
	if seqT != nil && seqT.Max > 0 {
		sc.line("if len(%s) > %d: _fari_fail(\"F5-BOUND\", \"fold collection exceeds declared max %d\")",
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

	var tgt string
	if len(e.Args) > 0 || e.Closure != nil || e.KeyFn != nil {
		tgt = sc.emitOperand(e.Target, tgtT)
	} else {
		tgt = sc.emitExpr(e.Target, tgtT)
	}
	switch e.CollOp {
	case ir.CollSeqLen:
		return fmt.Sprintf("len(%s)", tgt)
	case ir.CollSeqGet:
		return fmt.Sprintf("_fari_seq_get(%s, %s, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), pyQuote(outMode), errExpr)
	case ir.CollSeqSlice:
		lo := sc.emitOperand(e.Args[0], nil)
		return fmt.Sprintf("_fari_seq_slice(%s, %s, %s, %d, %d, %s, %s)", tgt, lo, sc.emitExpr(e.Args[1], nil), outMin, outMax, pyQuote(outMode), errExpr)
	case ir.CollSeqAppend:
		return fmt.Sprintf("_fari_seq_append(%s, %s, %d, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMin, outMax, pyQuote(outMode), errExpr)
	case ir.CollSeqConcat:
		return fmt.Sprintf("_fari_seq_concat(%s, %s, %d, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMin, outMax, pyQuote(outMode), errExpr)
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
		k := sc.emitOperand(e.Args[0], nil)
		return fmt.Sprintf("_fari_map_put(%s, %s, %s, %d, %s, %s)", tgt, k, sc.emitExpr(e.Args[1], nil), outMax, pyQuote(outMode), errExpr)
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
		return fmt.Sprintf("_fari_set_intersect(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)
	case ir.CollSetDiff:
		return fmt.Sprintf("_fari_set_diff(%s, %s, %d, %s, %s)", tgt, sc.emitExpr(e.Args[0], nil), outMax, pyQuote(outMode), errExpr)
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
		var elem string
		prio := "None"
		hasPrio := "False"
		if len(e.Args) > 1 {
			elem = sc.emitOperand(e.Args[0], nil)
			prio = sc.emitExpr(e.Args[1], nil)
			hasPrio = "True"
		} else {
			elem = sc.emitExpr(e.Args[0], nil)
		}
		return fmt.Sprintf("_fari_pqueue_push(%s, %s, %s, %s, %d, %s, %s)", tgt, elem, prio, hasPrio, outMax, pyQuote(outMode), errExpr)
	case ir.CollPQueuePop:
		withPrio := "False"
		if sc.em.pqPopWithPrio(tgtT, targetType) {
			withPrio = "True"
		}
		return fmt.Sprintf("_fari_pqueue_pop(%s, %s, %s)", tgt, withPrio, pyQuote(sc.detectPopShape(targetType)))
	case ir.CollPQueuePeek:
		withPrio := "False"
		if sc.em.pqPeekWithPrio(tgtT, targetType) {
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
		ref := sc.emitOperand(e.Args[0], nil)
		return fmt.Sprintf("_fari_arena_set(%s, %s, %s, %s, %s)", tgt, ref, sc.emitExpr(e.Args[1], nil), isRes, errVal)
	case ir.CollArenaLen:
		return fmt.Sprintf("_fari_arena_len(%s)", tgt)
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "collection op %q is not supported by Python", e.CollOp).WithTarget(string(caps.TargetPython)))
	return "None"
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
	if shape, err := emitpyw5.TryPlanPyPopShape(isOpt, innerIsPair, secondIsQ); err == nil {
		return shape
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
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "higher-order seq op %q is not supported by Python", e.CollOp).WithTarget(string(caps.TargetPython)))
	return "None"
}
