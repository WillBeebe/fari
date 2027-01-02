package emitjs

import (
	"fmt"
	"math"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs/internal/emitjsw5"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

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

func isPureConstExpr(e *ir.Expr) bool {
	if e == nil || e.Kind != ir.ExprConst {
		return false
	}
	switch e.ConstKind {
	case ir.ConstUnit, ir.ConstBool, ir.ConstInt, ir.ConstUInt, ir.ConstString, ir.ConstBytes:
		return true
	}
	return false
}

func (sc *fnScope) emitOperand(e *ir.Expr, hint *ir.Type) string {
	if sc.terminated {
		return "null"
	}
	v := sc.emitExpr(e, hint)
	if isPureConstExpr(e) || sc.terminated {
		return v
	}
	tmp := sc.em.nextTemp("op")
	sc.line("const %s = %s;", tmp, v)
	return tmp
}

func (sc *fnScope) emitStringOp(e *ir.Expr, targetType *ir.Type) string {
	ops := collectOpExprs(e)
	emitted := make([]string, len(ops))
	for i, op := range ops {
		if i < len(ops)-1 {
			emitted[i] = sc.emitOperand(op, nil)
		} else {
			emitted[i] = sc.emitExpr(op, nil)
		}
	}
	tgt := ""
	if len(emitted) > 0 {
		tgt = emitted[0]
	}
	argAt := func(i int) string {
		if i >= 0 && i < len(emitted) {
			return emitted[i]
		}
		return "null"
	}
	outMode := "plain"
	errVal := "null"
	var outMin, outMax uint64
	okRT := sc.em.resolveType(targetType)
	if okRT != nil {
		if okRT.Kind == ir.TypeResult {
			outMode = "result"
			errVal = sc.defaultErrExpr(okRT.Err)
			okRT = sc.em.resolveType(okRT.Elem)
		} else if okRT.Kind == ir.TypeOption {
			outMode = "option"
		}
		if okRT != nil && outMode != "option" {
			outMin, outMax = okRT.Min, okRT.Max
		}
	}
	plan, err := emitjsw5.TryPlanJsStringOp(string(e.StringOp))
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "string op %q is not supported by JS ESM", e.StringOp).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	switch plan.Action.Tag {
	case "StrOpFitLen":
		return sc.fitLen(fmt.Sprintf("%s(%s)", plan.Helper, tgt), targetType)
	case "StrOpAt":
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, tgt, argAt(1), jsQuote(outMode), errVal)
	case "StrOpSlice":
		return fmt.Sprintf("%s(%s, %s, %s, %d, %d, %s, %s)", plan.Helper, tgt, argAt(1), argAt(2), outMin, outMax, jsQuote(outMode), errVal)
	case "StrOpSplit":
		var elMax uint64
		if okRT != nil && okRT.Kind == ir.TypeSeq && okRT.Elem != nil {
			if el := sc.em.resolveType(okRT.Elem); el != nil {
				elMax = el.Max
			}
		}
		if e.Capacity > 0 && (outMax == 0 || e.Capacity < outMax) {
			outMax = e.Capacity
		}
		return fmt.Sprintf("%s(%s, %s, %d, %d, %s, %s)", plan.Helper, tgt, argAt(1), outMax, elMax, jsQuote(outMode), errVal)
	case "StrOpJoin", "StrOpConcat":
		return fmt.Sprintf("%s(%s, %s, %d, %d, %s, %s)", plan.Helper, tgt, argAt(1), outMin, outMax, jsQuote(outMode), errVal)
	case "StrOpMethod1":
		return fmt.Sprintf("%s.%s(%s)", tgt, plan.Helper, argAt(1))
	case "StrOpTrim":
		return fmt.Sprintf("%s(%s, %d, %s, %s)", plan.Helper, tgt, outMax, jsQuote(outMode), errVal)
	case "StrOpToBytes":
		return fmt.Sprintf("%s(%s)", plan.Helper, tgt)
	case "StrOpFromBytes":
		return fmt.Sprintf("%s(%s, %d, %d, %s)", plan.Helper, tgt, outMin, outMax, errVal)
	case "StrOpEq":
		return fmt.Sprintf("(%s === %s)", tgt, argAt(1))
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "string op %q is not supported by JS ESM", e.StringOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func (sc *fnScope) emitBytesOp(e *ir.Expr, targetType *ir.Type) string {
	ops := collectOpExprs(e)
	emitted := make([]string, len(ops))
	for i, op := range ops {
		if i < len(ops)-1 {
			emitted[i] = sc.emitOperand(op, nil)
		} else {
			emitted[i] = sc.emitExpr(op, nil)
		}
	}
	tgt := ""
	if len(emitted) > 0 {
		tgt = emitted[0]
	}
	argAt := func(i int) string {
		if i >= 0 && i < len(emitted) {
			return emitted[i]
		}
		return "null"
	}
	outMode := "plain"
	errVal := "null"
	var outMin, outMax uint64
	if targetType != nil {
		if targetType.Kind == ir.TypeResult {
			outMode = "result"
			errVal = sc.defaultErrExpr(targetType.Err)
			if targetType.Elem != nil {
				okT := sc.em.resolveType(targetType.Elem)
				outMin, outMax = okT.Min, okT.Max
			}
		} else if targetType.Kind == ir.TypeOption {
			outMode = "option"
		} else {
			outMin, outMax = targetType.Min, targetType.Max
		}
	}
	plan, err := emitjsw5.TryPlanJsBytesOp(string(e.BytesOp))
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "bytes op %q is not supported by JS ESM", e.BytesOp).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	switch plan.Action.Tag {
	case "BytesOpLen":
		return sc.fitLen(fmt.Sprintf("BigInt(%s.length)", tgt), targetType)
	case "BytesOpAt":
		return fmt.Sprintf("%s(%s, %s, %s, %s)", plan.Helper, tgt, argAt(1), jsQuote(outMode), errVal)
	case "BytesOpSlice":
		return fmt.Sprintf("%s(%s, %s, %s, %d, %d, %s, %s)", plan.Helper, tgt, argAt(1), argAt(2), outMin, outMax, jsQuote(outMode), errVal)
	case "BytesOpConcat":
		return fmt.Sprintf("%s(%s, %s, %d, %d, %s, %s)", plan.Helper, tgt, argAt(1), outMin, outMax, jsQuote(outMode), errVal)
	case "BytesOpEq":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, tgt, argAt(1))
	case "BytesOpHexEncode":
		return fmt.Sprintf("%s(%s, %d, %d, %s, %s)", plan.Helper, tgt, outMin, outMax, jsQuote(outMode), errVal)
	case "BytesOpHexDecode":
		return fmt.Sprintf("%s(%s, %d, %d, %s)", plan.Helper, tgt, outMin, outMax, errVal)
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "bytes op %q is not supported by JS ESM", e.BytesOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func (sc *fnScope) emitRegexOp(e *ir.Expr, targetType *ir.Type) string {
	jsPat, err := translateRE2ToJS(e.Pattern)
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "regex pattern %q unsupported on JS ESM: %v", e.Pattern, err).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	inp := e.Target
	if inp == nil && len(e.Args) > 0 {
		inp = e.Args[0]
	}
	var tgt string
	if e.RegexOp == ir.RegexReplace {
		tgt = sc.emitOperand(inp, nil)
	} else {
		tgt = sc.emitExpr(inp, nil)
	}
	outMode := "plain"
	errVal := "null"
	var outMax uint64
	okRT := sc.em.resolveType(targetType)
	if okRT != nil {
		if okRT.Kind == ir.TypeResult {
			outMode = "result"
			errVal = sc.defaultErrExpr(okRT.Err)
			okRT = sc.em.resolveType(okRT.Elem)
		}
		if okRT != nil {
			if okRT.Kind == ir.TypeOption && okRT.Elem != nil {
				outMax = sc.em.resolveType(okRT.Elem).Max
			} else {
				outMax = okRT.Max
			}
		}
	}
	switch e.RegexOp {
	case ir.RegexMatch:
		return fmt.Sprintf("_fariRegexMatch(%s, %s, %d, %d)", jsQuote(jsPat), tgt, e.MaxInputBytes, e.MaxSteps)
	case ir.RegexFind:
		return fmt.Sprintf("_fariRegexFind(%s, %s, %d, %d, %d, %s, %s)", jsQuote(jsPat), tgt, e.MaxInputBytes, e.MaxSteps, outMax, jsQuote(outMode), errVal)
	case ir.RegexCapture:
		wantOpt := okRT == nil || okRT.Kind == ir.TypeOption
		seqT := okRT
		if seqT != nil && seqT.Kind == ir.TypeOption {
			seqT = sc.em.resolveType(seqT.Elem)
		}
		var seqMax, elemMax uint64
		elemIsOpt := false
		if seqT != nil && seqT.Kind == ir.TypeSeq {
			seqMax = seqT.Max
			if el := sc.em.resolveType(seqT.Elem); el != nil {
				if el.Kind == ir.TypeOption {
					elemIsOpt = true
					el = sc.em.resolveType(el.Elem)
				}
				if el != nil && el.Kind == ir.TypeUtf8 {
					elemMax = el.Max
				}
			}
		}
		return fmt.Sprintf("_fariRegexCapture(%s, %s, %d, %d, %d, %d, %t, %t, %s, %s)",
			jsQuote(jsPat), tgt, e.MaxInputBytes, e.MaxSteps, seqMax, elemMax, wantOpt, elemIsOpt, jsQuote(outMode), errVal)
	case ir.RegexReplace:
		var replExpr *ir.Expr
		if e.Target != nil && len(e.Args) > 0 {
			replExpr = e.Args[0]
		} else if len(e.Args) > 1 {
			replExpr = e.Args[1]
		}
		return fmt.Sprintf("_fariRegexReplace(%s, %s, %s, %d, %d, %d, %s, %s)",
			jsQuote(jsPat), tgt, sc.emitExpr(replExpr, nil), e.MaxInputBytes, e.MaxSteps, outMax, jsQuote(outMode), errVal)
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "regex op %q is not supported by JS ESM", e.RegexOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func (sc *fnScope) emitTimeOp(e *ir.Expr, targetType *ir.Type) string {
	rawArgs := make([]*ir.Expr, 0, len(e.Args)+1)
	if e.Target != nil {
		rawArgs = append(rawArgs, e.Target)
	}
	rawArgs = append(rawArgs, e.Args...)
	args := make([]string, len(rawArgs))
	for i, a := range rawArgs {
		if i < len(rawArgs)-1 || e.TimeOp == ir.DurationToUnit {
			args[i] = sc.emitOperand(a, nil)
		} else {
			args[i] = sc.emitExpr(a, nil)
		}
	}
	tKind, tUnit := "", ""
	if targetType != nil {
		tKind = string(targetType.Kind)
		tUnit = string(targetType.Unit)
	}
	plan, err := emitjsw5.TryPlanJsTimeOp(string(e.TimeOp), string(e.TimeUnit), tKind, tUnit)
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "time op %q is not supported by JS ESM", e.TimeOp).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
	switch plan.Action.Tag {
	case "TimeOpBin2":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, args[0], args[1])
	case "TimeOpDiff":
		return fmt.Sprintf("%s(%s, %s, %s)", plan.Helper, args[0], args[1], jsQuote(plan.Unit))
	case "TimeOpUnary1":
		return fmt.Sprintf("%s(%s)", plan.Helper, args[0])
	case "TimeOpFromUnixMS":
		return fmt.Sprintf("%s(%s, %s)", plan.Helper, args[0], jsQuote(plan.Unit))
	case "TimeOpDurToUnit":
		unitJS := fmt.Sprintf("(%s || %s.unit)", jsQuote(plan.Unit), args[0])
		if plan.WantDuration {
			return fmt.Sprintf("_fariTimeMake(\"duration\", %s(%s.value, %s.unit, %s), %s)", plan.Helper, args[0], args[0], unitJS, unitJS)
		}
		return fmt.Sprintf("%s(%s.value, %s.unit, %s)", plan.Helper, args[0], args[0], unitJS)
	case "TimeOpDurFromUnit":
		return fmt.Sprintf("_fariTimeMake(\"duration\", %s(_fariAsBigInt(\"Int64\", %s), %s, %s), %s)", plan.Helper, args[0], jsQuote(plan.Unit), jsQuote(plan.OutUnit), jsQuote(plan.OutUnit))
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "time op %q is not supported by JS ESM", e.TimeOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func (sc *fnScope) emitJsonLit(e *ir.Expr, targetType *ir.Type) string {
	outRT := sc.em.resolveType(targetType)
	isPresence := outRT != nil && outRT.Kind == ir.TypeJsonPresence
	var elemRT *ir.Type
	if isPresence && outRT.Elem != nil {
		elemRT = sc.em.resolveType(outRT.Elem)
	}
	elemIsJsonVal := elemRT != nil && elemRT.Kind == ir.TypeJsonValue

	switch e.JsonKind {
	case ir.JsonMissing:
		return `_fariBrand("presence", { state: "missing" })`
	case ir.JsonNull:
		if isPresence {
			return `_fariBrand("presence", { state: "null" })`
		}
		return `_fariJsonLit("null", null)`
	case ir.JsonBool:
		var bv string
		if e.Value != nil {
			bv = fmt.Sprintf("Boolean(%s)", sc.emitExpr(e.Value, ir.TBool()))
		} else {
			bv = fmt.Sprintf("%t", e.BoolVal)
		}
		if isPresence {
			if elemIsJsonVal {
				return fmt.Sprintf(`_fariJsonPresenceVal(_fariJsonLit("bool", %s))`, bv)
			}
			return fmt.Sprintf("_fariJsonPresenceVal(%s)", bv)
		}
		return fmt.Sprintf(`_fariJsonLit("bool", %s)`, bv)
	case ir.JsonNumber:
		if isPresence && !elemIsJsonVal {
			if e.Value != nil {
				return fmt.Sprintf("_fariJsonPresenceNum(%s)", sc.emitExpr(e.Value, elemRT))
			}
			if e.StrVal != "" {
				if elemRT == nil || elemRT.Kind == ir.TypeUtf8 {
					return fmt.Sprintf("_fariJsonPresenceStr(%s)", jsQuote(e.StrVal))
				}
				return fmt.Sprintf("_fariJsonPresenceVal(_fariDecodeJsonAst(_fariJsonLitNum(%s), %s))", jsQuote(e.StrVal), sc.em.schemaRef(elemRT))
			}
			if elemRT != nil {
				switch elemRT.Kind {
				case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32:
					return fmt.Sprintf("_fariJsonPresenceVal(%d)", e.IntVal)
				case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32:
					if e.UintVal != 0 && e.IntVal == 0 {
						return fmt.Sprintf("_fariJsonPresenceVal(%d)", e.UintVal)
					}
					return fmt.Sprintf("_fariJsonPresenceVal(%d)", e.IntVal)
				case ir.TypeUInt64:
					if e.UintVal != 0 && e.IntVal == 0 {
						return fmt.Sprintf("_fariJsonPresenceVal(%dn)", e.UintVal)
					}
					return fmt.Sprintf("_fariJsonPresenceVal(%dn)", e.IntVal)
				case ir.TypeFloat64:
					if e.FloatVal != 0 {
						if math.IsNaN(e.FloatVal) || math.IsInf(e.FloatVal, 0) {
							return "_fariJsonPresenceNum(Number.NaN)"
						}
						return fmt.Sprintf("_fariJsonPresenceNum(%v)", e.FloatVal)
					}
					return fmt.Sprintf("_fariJsonPresenceNum(%d)", e.IntVal)
				}
			}
			if e.UintVal != 0 && e.IntVal == 0 {
				return fmt.Sprintf("_fariJsonPresenceVal(%dn)", e.UintVal)
			}
			if e.FloatVal != 0 {
				if math.IsNaN(e.FloatVal) || math.IsInf(e.FloatVal, 0) {
					return "_fariJsonPresenceNum(Number.NaN)"
				}
				return fmt.Sprintf("_fariJsonPresenceNum(%v)", e.FloatVal)
			}
			return fmt.Sprintf("_fariJsonPresenceVal(%dn)", e.IntVal)
		}
		var jnum string
		if e.Value != nil {
			num := sc.emitExpr(e.Value, nil)
			if vt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Value)); vt != nil && vt.Kind == ir.TypeFloat64 {
				num = fmt.Sprintf("_fariJsonFloat(%s)", num)
			}
			jnum = fmt.Sprintf("_fariJsonLitNum(%s)", num)
		} else if e.StrVal != "" {
			jnum = fmt.Sprintf("_fariJsonLitNum(%s)", jsQuote(e.StrVal))
		} else if e.UintVal != 0 && e.IntVal == 0 {
			jnum = fmt.Sprintf("_fariJsonLitNum(\"%d\")", e.UintVal)
		} else if e.FloatVal != 0 {
			if math.IsNaN(e.FloatVal) || math.IsInf(e.FloatVal, 0) {
				jnum = "_fariJsonLitNum(Number.NaN)"
			} else {
				jnum = fmt.Sprintf("_fariJsonLitNum(_fariJsonFloat(%v))", e.FloatVal)
			}
		} else {
			jnum = fmt.Sprintf("_fariJsonLitNum(\"%d\")", e.IntVal)
		}
		if isPresence {
			return fmt.Sprintf("_fariJsonPresenceVal(%s)", jnum)
		}
		return jnum
	case ir.JsonString:
		var sv string
		if e.Value != nil {
			hint := (*ir.Type)(nil)
			if isPresence && !elemIsJsonVal {
				hint = elemRT
			}
			sv = sc.emitExpr(e.Value, hint)
		} else {
			sv = jsQuote(e.StrVal)
		}
		if isPresence {
			if elemIsJsonVal {
				return fmt.Sprintf(`_fariJsonPresenceVal(_fariJsonLit("string", %s))`, sv)
			}
			return fmt.Sprintf("_fariJsonPresenceStr(%s)", sv)
		}
		return fmt.Sprintf(`_fariJsonLit("string", %s)`, sv)
	case ir.JsonArray:
		els := make([]string, len(e.Args))
		for i, a := range e.Args {
			var av string
			if i < len(e.Args)-1 {
				av = sc.emitOperand(a, nil)
			} else {
				av = sc.emitExpr(a, nil)
			}
			if sc.terminated {
				return "null"
			}
			at := sc.em.resolveType(sc.em.inferExpr(sc.types, a))
			if at != nil && at.Kind == ir.TypeJsonValue {
				els[i] = av
			} else {
				els[i] = fmt.Sprintf("_fariToJsonVal(%s, %s)", av, sc.em.schemaRef(at))
			}
		}
		jarr := fmt.Sprintf(`_fariJsonLit("array", [%s])`, strings.Join(els, ", "))
		if isPresence {
			return fmt.Sprintf("_fariJsonPresenceVal(%s)", jarr)
		}
		return jarr
	case ir.JsonObject:
		pairs := make([]string, len(e.Fields))
		for i, fi := range e.Fields {
			var fv string
			if i < len(e.Fields)-1 {
				fv = sc.emitOperand(fi.Value, nil)
			} else {
				fv = sc.emitExpr(fi.Value, nil)
			}
			if sc.terminated {
				return "null"
			}
			ft := sc.em.resolveType(sc.em.inferExpr(sc.types, fi.Value))
			if ft == nil || ft.Kind != ir.TypeJsonValue {
				fv = fmt.Sprintf("_fariToJsonVal(%s, %s)", fv, sc.em.schemaRef(ft))
			}
			pairs[i] = fmt.Sprintf("[%s, %s]", jsQuote(fi.Name), fv)
		}
		jobj := fmt.Sprintf(`_fariJsonLit("object", [%s])`, strings.Join(pairs, ", "))
		if isPresence {
			return fmt.Sprintf("_fariJsonPresenceVal(%s)", jobj)
		}
		return jobj
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "JSON literal kind %q is not supported by JS ESM", e.JsonKind).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func (sc *fnScope) emitJsonOp(e *ir.Expr, targetType *ir.Type) string {
	inp := e.Target
	argStart := 0
	if inp == nil {
		inp = e.Value
	}
	if inp == nil && len(e.Args) > 0 {
		inp = e.Args[0]
		argStart = 1
	}
	inpT := sc.em.resolveType(sc.em.inferExpr(sc.types, inp))
	var fieldArg *ir.Expr
	if e.Field == "" && argStart < len(e.Args) {
		fieldArg = e.Args[argStart]
	}
	var inpExpr string
	if fieldArg != nil {
		inpExpr = sc.emitOperand(inp, inpT)
	} else {
		inpExpr = sc.emitExpr(inp, inpT)
	}
	if sc.terminated {
		return "null"
	}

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
		fieldExpr := jsQuote(e.Field)
		hasField := e.Field != ""
		if fieldArg != nil {
			fieldExpr = sc.emitExpr(fieldArg, nil)
			hasField = true
		}
		return fmt.Sprintf("_fariJsonPresenceOf(%s, %s, %t, %s)", inpExpr, fieldExpr, hasField, elSch)
	case ir.JsonGetField:
		fieldExpr := jsQuote(e.Field)
		if fieldArg != nil {
			fieldExpr = sc.emitExpr(fieldArg, nil)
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
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "JSON op %q is not supported by JS ESM", e.JsonOp).WithTarget(string(caps.TargetJSESM)))
	return "undefined"
}

func translateRE2ToJS(pat string) (string, error) {
	re, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return "", err
	}
	seenNames := make(map[string]bool)
	var b strings.Builder
	if err := writeRE2AsJS(&b, re, seenNames); err != nil {
		return "", err
	}
	return b.String(), nil
}

var jsRe2OpMap = map[syntax.Op]emitjsw5.Re2Op{
	syntax.OpNoMatch: emitjsw5.Re2Op_Re2NoMatch(), syntax.OpEmptyMatch: emitjsw5.Re2Op_Re2EmptyMatch(),
	syntax.OpLiteral: emitjsw5.Re2Op_Re2Literal(), syntax.OpCharClass: emitjsw5.Re2Op_Re2CharClass(),
	syntax.OpAnyCharNotNL: emitjsw5.Re2Op_Re2AnyCharNotNL(), syntax.OpAnyChar: emitjsw5.Re2Op_Re2AnyChar(),
	syntax.OpBeginLine: emitjsw5.Re2Op_Re2BeginLine(), syntax.OpEndLine: emitjsw5.Re2Op_Re2EndLine(),
	syntax.OpBeginText: emitjsw5.Re2Op_Re2BeginText(), syntax.OpEndText: emitjsw5.Re2Op_Re2EndText(),
	syntax.OpWordBoundary: emitjsw5.Re2Op_Re2WordBoundary(), syntax.OpNoWordBoundary: emitjsw5.Re2Op_Re2NoWordBoundary(),
	syntax.OpCapture: emitjsw5.Re2Op_Re2Capture(), syntax.OpStar: emitjsw5.Re2Op_Re2Star(),
	syntax.OpPlus: emitjsw5.Re2Op_Re2Plus(), syntax.OpQuest: emitjsw5.Re2Op_Re2Quest(),
	syntax.OpRepeat: emitjsw5.Re2Op_Re2Repeat(), syntax.OpConcat: emitjsw5.Re2Op_Re2Concat(),
	syntax.OpAlternate: emitjsw5.Re2Op_Re2Alternate(),
}

func toF5Re2Op(op syntax.Op) emitjsw5.Re2Op {
	if v, ok := jsRe2OpMap[op]; ok {
		return v
	}
	return emitjsw5.Re2Op_Re2Other()
}

func isValidJSGroupName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	if len(name) <= 256 {
		st, err := emitjsw5.TryClassifyJsGroupName(name)
		if err == nil {
			switch st.Tag {
			case "IdentValid":
				return true
			case "IdentInvalid":
				return false
			case "IdentNeedsUnicode":
				return checkJSUnicodeRunes(name)
			}
		}
	}
	return checkJSUnicodeRunes(name)
}

func escapeJSRegexRune(b *strings.Builder, r rune, inClass bool) {
	if res, err := emitjsw5.TryEscapeJsRegexRune(uint32(r), inClass); err == nil && res.Ok {
		switch res.Val.Kind.Tag {
		case "EscLiteral":
			b.WriteString(res.Val.Text)
		case "EscBackslashRune":
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
		return
	}
	fmt.Fprintf(b, `\u{%x}`, r)
}

func writeJSCharRange(b *strings.Builder, lo, hi rune) {
	if lo < 0 || hi < 0 || lo > hi {
		return
	}
	plan, err := emitjsw5.TrySplitJsCharRange(uint32(lo), uint32(hi))
	if err != nil {
		return
	}
	emitSeg := func(s, e rune) {
		escapeJSRegexRune(b, s, true)
		if e > s {
			b.WriteByte('-')
			escapeJSRegexRune(b, e, true)
		}
	}
	if plan.Count >= 1 {
		emitSeg(rune(plan.Lo1), rune(plan.Hi1))
	}
	if plan.Count >= 2 {
		emitSeg(rune(plan.Lo2), rune(plan.Hi2))
	}
}

func needsQuantWrap(sub *syntax.Regexp) bool {
	if wrap, err := emitjsw5.TryNeedsJsQuantWrap(toF5Re2Op(sub.Op), uint64(len(sub.Rune))); err == nil {
		return wrap
	}
	return false
}

func writeRE2AsJS(b *strings.Builder, re *syntax.Regexp, seenNames map[string]bool) error {
	if tok, err := emitjsw5.TryRe2SimpleJsToken(toF5Re2Op(re.Op)); err == nil && tok.Some {
		b.WriteString(tok.Val)
		return nil
	}
	switch re.Op {
	case syntax.OpLiteral:
		if len(re.Rune) == 0 {
			b.WriteString(`(?:)`)
			return nil
		}
		fold := re.Flags&syntax.FoldCase != 0
		for _, r := range re.Rune {
			if fold {
				folds := []rune{r}
				for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
					folds = append(folds, f)
				}
				if len(folds) > 1 {
					b.WriteByte('[')
					for _, fr := range folds {
						escapeJSRegexRune(b, fr, true)
					}
					b.WriteByte(']')
					continue
				}
			}
			escapeJSRegexRune(b, r, false)
		}
	case syntax.OpCharClass:
		if len(re.Rune) == 0 {
			b.WriteString(`[^\s\S]`)
			return nil
		}
		b.WriteByte('[')
		for i := 0; i+1 < len(re.Rune); i += 2 {
			writeJSCharRange(b, re.Rune[i], re.Rune[i+1])
		}
		b.WriteByte(']')
	case syntax.OpCapture:
		if re.Name != "" {
			if !isValidJSGroupName(re.Name) {
				return fmt.Errorf("invalid JS capture group name %q", re.Name)
			}
			if seenNames[re.Name] {
				return fmt.Errorf("duplicate capture group name %q", re.Name)
			}
			seenNames[re.Name] = true
			fmt.Fprintf(b, `(?<%s>`, re.Name)
		} else {
			b.WriteByte('(')
		}
		if len(re.Sub) > 0 {
			if err := writeRE2AsJS(b, re.Sub[0], seenNames); err != nil {
				return err
			}
		}
		b.WriteByte(')')
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		sub := re.Sub[0]
		wrap := needsQuantWrap(sub)
		if wrap {
			b.WriteString(`(?:`)
		}
		if err := writeRE2AsJS(b, sub, seenNames); err != nil {
			return err
		}
		if wrap {
			b.WriteByte(')')
		}
		switch re.Op {
		case syntax.OpStar:
			b.WriteByte('*')
		case syntax.OpPlus:
			b.WriteByte('+')
		case syntax.OpQuest:
			b.WriteByte('?')
		case syntax.OpRepeat:
			if re.Max < 0 {
				fmt.Fprintf(b, `{%d,}`, re.Min)
			} else if re.Min == re.Max {
				fmt.Fprintf(b, `{%d}`, re.Min)
			} else {
				fmt.Fprintf(b, `{%d,%d}`, re.Min, re.Max)
			}
		}
		if re.Flags&syntax.NonGreedy != 0 {
			b.WriteByte('?')
		}
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			wrap := sub.Op == syntax.OpAlternate
			if wrap {
				b.WriteString(`(?:`)
			}
			if err := writeRE2AsJS(b, sub, seenNames); err != nil {
				return err
			}
			if wrap {
				b.WriteByte(')')
			}
		}
	case syntax.OpAlternate:
		for i, sub := range re.Sub {
			if i > 0 {
				b.WriteByte('|')
			}
			if err := writeRE2AsJS(b, sub, seenNames); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported RE2 op %v", re.Op)
	}
	return nil
}
