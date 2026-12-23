package emitpy

import (
	"fmt"
	"math"
	"regexp/syntax"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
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
	v := sc.emitExpr(e, hint)
	if isPureConstExpr(e) {
		return v
	}
	tmp := sc.em.nextTemp("op")
	sc.line("%s = %s", tmp, v)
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
		return "None"
	}
	outMode := "plain"
	errVal := "None"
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
	switch e.StringOp {
	case ir.StrByteLen:
		return fmt.Sprintf("_fari_str_byte_len(%s)", tgt)
	case ir.StrScalarLen:
		return fmt.Sprintf("_fari_str_scalar_len(%s)", tgt)
	case ir.StrByteAt:
		return fmt.Sprintf("_fari_str_byte_at(%s, %s, %s, %s)", tgt, argAt(1), pyQuote(outMode), errVal)
	case ir.StrScalarAt:
		return fmt.Sprintf("_fari_str_scalar_at(%s, %s, %s, %s)", tgt, argAt(1), pyQuote(outMode), errVal)
	case ir.StrByteSlice:
		return fmt.Sprintf("_fari_str_byte_slice(%s, %s, %s, %d, %d, %s, %s)", tgt, argAt(1), argAt(2), outMin, outMax, pyQuote(outMode), errVal)
	case ir.StrScalarSlice:
		return fmt.Sprintf("_fari_str_scalar_slice(%s, %s, %s, %d, %d, %s, %s)", tgt, argAt(1), argAt(2), outMin, outMax, pyQuote(outMode), errVal)
	case ir.StrSplit:
		var elMax uint64
		if okRT != nil && okRT.Kind == ir.TypeSeq && okRT.Elem != nil {
			if el := sc.em.resolveType(okRT.Elem); el != nil {
				elMax = el.Max
			}
		}
		if e.Capacity > 0 && (outMax == 0 || e.Capacity < outMax) {
			outMax = e.Capacity
		}
		return fmt.Sprintf("_fari_str_split(%s, %s, %d, %d, %s, %s)", tgt, argAt(1), outMax, elMax, pyQuote(outMode), errVal)
	case ir.StrJoin:
		return fmt.Sprintf("_fari_str_join(%s, %s, %d, %d, %s, %s)", tgt, argAt(1), outMin, outMax, pyQuote(outMode), errVal)
	case ir.StrContains:
		return fmt.Sprintf("(%s in %s)", argAt(1), tgt)
	case ir.StrStartsWith:
		return fmt.Sprintf("%s.startswith(%s)", tgt, argAt(1))
	case ir.StrEndsWith:
		return fmt.Sprintf("%s.endswith(%s)", tgt, argAt(1))
	case ir.StrTrim:
		return fmt.Sprintf("_fari_str_trim(%s, %d, %s, %s)", tgt, outMax, pyQuote(outMode), errVal)
	case ir.StrToBytes:
		return fmt.Sprintf("_fari_utf8_encode(%s)", tgt)
	case ir.StrFromBytes:
		return fmt.Sprintf("_fari_str_from_bytes(%s, %d, %d, %s)", tgt, outMin, outMax, errVal)
	case ir.StrConcat:
		return fmt.Sprintf("_fari_str_concat(%s, %s, %d, %d, %s, %s)", tgt, argAt(1), outMin, outMax, pyQuote(outMode), errVal)
	case ir.StrEq:
		return fmt.Sprintf("(%s == %s)", tgt, argAt(1))
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "string op %q is not supported by Python", e.StringOp).WithTarget(string(caps.TargetPython)))
	return "None"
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
		return "None"
	}
	outMode := "plain"
	errVal := "None"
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
	switch e.BytesOp {
	case ir.BytesLen:
		return fmt.Sprintf("len(%s)", tgt)
	case ir.BytesAt:
		return fmt.Sprintf("_fari_bytes_at(%s, %s, %s, %s)", tgt, argAt(1), pyQuote(outMode), errVal)
	case ir.BytesSlice:
		return fmt.Sprintf("_fari_bytes_slice(%s, %s, %s, %d, %d, %s, %s)", tgt, argAt(1), argAt(2), outMin, outMax, pyQuote(outMode), errVal)
	case ir.BytesConcat:
		return fmt.Sprintf("_fari_bytes_concat(%s, %s, %d, %d, %s, %s)", tgt, argAt(1), outMin, outMax, pyQuote(outMode), errVal)
	case ir.BytesEq:
		return fmt.Sprintf("(%s == %s)", tgt, argAt(1))
	case ir.BytesHexEncode:
		return fmt.Sprintf("_fari_bytes_hex_encode(%s, %d, %d, %s, %s)", tgt, outMin, outMax, pyQuote(outMode), errVal)
	case ir.BytesHexDecode:
		return fmt.Sprintf("_fari_bytes_hex_decode(%s, %d, %d, %s)", tgt, outMin, outMax, errVal)
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "bytes op %q is not supported by Python", e.BytesOp).WithTarget(string(caps.TargetPython)))
	return "None"
}

func (sc *fnScope) emitRegexOp(e *ir.Expr, targetType *ir.Type) string {
	pyPat, err := translateRE2ToPy(e.Pattern)
	if err != nil {
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "regex pattern %q unsupported on Python: %v", e.Pattern, err).WithTarget(string(caps.TargetPython)))
		return "None"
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
	errVal := "None"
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
		return fmt.Sprintf("_fari_regex_match(%s, %s, %d, %d)", pyQuote(pyPat), tgt, e.MaxInputBytes, e.MaxSteps)
	case ir.RegexFind:
		return fmt.Sprintf("_fari_regex_find(%s, %s, %d, %d, %d, %s, %s)", pyQuote(pyPat), tgt, e.MaxInputBytes, e.MaxSteps, outMax, pyQuote(outMode), errVal)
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
		wantOptPy := "False"
		if wantOpt {
			wantOptPy = "True"
		}
		elemOptPy := "False"
		if elemIsOpt {
			elemOptPy = "True"
		}
		return fmt.Sprintf("_fari_regex_capture(%s, %s, %d, %d, %d, %d, %s, %s, %s, %s)",
			pyQuote(pyPat), tgt, e.MaxInputBytes, e.MaxSteps, seqMax, elemMax, wantOptPy, elemOptPy, pyQuote(outMode), errVal)
	case ir.RegexReplace:
		var replExpr *ir.Expr
		if e.Target != nil && len(e.Args) > 0 {
			replExpr = e.Args[0]
		} else if len(e.Args) > 1 {
			replExpr = e.Args[1]
		}
		return fmt.Sprintf("_fari_regex_replace(%s, %s, %s, %d, %d, %d, %s, %s)",
			pyQuote(pyPat), tgt, sc.emitExpr(replExpr, nil), e.MaxInputBytes, e.MaxSteps, outMax, pyQuote(outMode), errVal)
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "regex op %q is not supported by Python", e.RegexOp).WithTarget(string(caps.TargetPython)))
	return "None"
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
		unitPy := fmt.Sprintf("(%s or %s.unit)", pyQuote(string(u)), args[0])
		if targetType != nil && targetType.Kind == ir.TypeDuration {
			return fmt.Sprintf("_fari_time_make(\"duration\", _fari_scale_unit(%s.value, %s.unit, %s), %s)", args[0], args[0], unitPy, unitPy)
		}
		return fmt.Sprintf("_fari_scale_unit(%s.value, %s.unit, %s)", args[0], args[0], unitPy)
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
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "time op %q is not supported by Python", e.TimeOp).WithTarget(string(caps.TargetPython)))
	return "None"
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
		return `FariJsonPresence(state="missing")`
	case ir.JsonNull:
		if isPresence {
			return `FariJsonPresence(state="null")`
		}
		return `_fari_json_lit("null")`
	case ir.JsonBool:
		var bv string
		if e.Value != nil {
			bv = fmt.Sprintf("bool(%s)", sc.emitExpr(e.Value, ir.TBool()))
		} else if e.BoolVal {
			bv = "True"
		} else {
			bv = "False"
		}
		if isPresence {
			if elemIsJsonVal {
				return fmt.Sprintf(`_fari_json_presence_val(_fari_json_lit("bool", %s))`, bv)
			}
			return fmt.Sprintf("_fari_json_presence_val(%s)", bv)
		}
		return fmt.Sprintf(`_fari_json_lit("bool", %s)`, bv)
	case ir.JsonNumber:
		if isPresence && !elemIsJsonVal {
			if e.Value != nil {
				return fmt.Sprintf("_fari_json_presence_num(%s)", sc.emitExpr(e.Value, elemRT))
			}
			if e.StrVal != "" {
				if elemRT == nil || elemRT.Kind == ir.TypeUtf8 {
					return fmt.Sprintf("_fari_json_presence_str(%s)", pyQuote(e.StrVal))
				}
				elSch := fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(elemRT, map[string]bool{})))
				return fmt.Sprintf("_fari_json_presence_val(_fari_decode_json_ast(_fari_json_lit_num(%s), %s))", pyQuote(e.StrVal), elSch)
			}
			if elemRT != nil && elemRT.Kind == ir.TypeFloat64 {
				if e.FloatVal != 0 {
					if math.IsNaN(e.FloatVal) {
						return `_fari_json_presence_num(float("nan"))`
					}
					if math.IsInf(e.FloatVal, 0) {
						return `_fari_json_presence_num(float("inf"))`
					}
					return fmt.Sprintf("_fari_json_presence_num(%#v)", e.FloatVal)
				}
				return fmt.Sprintf("_fari_json_presence_num(float(%d))", e.IntVal)
			}
			if e.UintVal != 0 && e.IntVal == 0 {
				return fmt.Sprintf("_fari_json_presence_val(%d)", e.UintVal)
			}
			if e.FloatVal != 0 {
				if math.IsNaN(e.FloatVal) {
					return `_fari_json_presence_num(float("nan"))`
				}
				if math.IsInf(e.FloatVal, 0) {
					return `_fari_json_presence_num(float("inf"))`
				}
				return fmt.Sprintf("_fari_json_presence_num(%#v)", e.FloatVal)
			}
			return fmt.Sprintf("_fari_json_presence_val(%d)", e.IntVal)
		}
		var jnum string
		if e.Value != nil {
			jnum = fmt.Sprintf("_fari_json_lit_num(%s)", sc.emitExpr(e.Value, nil))
		} else if e.StrVal != "" {
			jnum = fmt.Sprintf("_fari_json_lit_num(%s)", pyQuote(e.StrVal))
		} else if e.UintVal != 0 && e.IntVal == 0 {
			jnum = fmt.Sprintf("_fari_json_lit_num(\"%d\")", e.UintVal)
		} else if e.FloatVal != 0 {
			if math.IsNaN(e.FloatVal) {
				jnum = `_fari_json_lit_num(float("nan"))`
			} else if math.IsInf(e.FloatVal, 0) {
				jnum = `_fari_json_lit_num(float("inf"))`
			} else {
				jnum = fmt.Sprintf("_fari_json_lit_num(%#v)", e.FloatVal)
			}
		} else {
			jnum = fmt.Sprintf("_fari_json_lit_num(\"%d\")", e.IntVal)
		}
		if isPresence {
			return fmt.Sprintf("_fari_json_presence_val(%s)", jnum)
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
			sv = pyQuote(e.StrVal)
		}
		if isPresence {
			if elemIsJsonVal {
				return fmt.Sprintf(`_fari_json_presence_val(_fari_json_lit("string", %s))`, sv)
			}
			return fmt.Sprintf("_fari_json_presence_str(%s)", sv)
		}
		return fmt.Sprintf(`_fari_json_lit("string", %s)`, sv)
	case ir.JsonArray:
		els := make([]string, len(e.Args))
		for i, a := range e.Args {
			var av string
			if i < len(e.Args)-1 {
				av = sc.emitOperand(a, nil)
			} else {
				av = sc.emitExpr(a, nil)
			}
			at := sc.em.resolveType(sc.em.inferExpr(sc.types, a))
			if at != nil && at.Kind == ir.TypeJsonValue {
				els[i] = av
			} else {
				sch := "None"
				if at != nil {
					sch = fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(at, map[string]bool{})))
				}
				els[i] = fmt.Sprintf("_fari_to_json_val(%s, %s)", av, sch)
			}
		}
		jarr := fmt.Sprintf(`_fari_json_lit("array", [%s])`, strings.Join(els, ", "))
		if isPresence {
			return fmt.Sprintf("_fari_json_presence_val(%s)", jarr)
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
			ft := sc.em.resolveType(sc.em.inferExpr(sc.types, fi.Value))
			if ft == nil || ft.Kind != ir.TypeJsonValue {
				sch := "None"
				if ft != nil {
					sch = fmt.Sprintf("json.loads(%s)", pyQuote(sc.em.typeSchemaJSON(ft, map[string]bool{})))
				}
				fv = fmt.Sprintf("_fari_to_json_val(%s, %s)", fv, sch)
			}
			pairs[i] = fmt.Sprintf("(%s, %s)", pyQuote(fi.Name), fv)
		}
		jobj := fmt.Sprintf(`_fari_json_lit("object", [%s])`, strings.Join(pairs, ", "))
		if isPresence {
			return fmt.Sprintf("_fari_json_presence_val(%s)", jobj)
		}
		return jobj
	}
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "JSON literal kind %q is not supported by Python", e.JsonKind).WithTarget(string(caps.TargetPython)))
	return "None"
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
		fieldExpr := pyQuote(e.Field)
		hasField := "False"
		if e.Field != "" {
			hasField = "True"
		}
		if fieldArg != nil {
			fieldExpr = sc.emitExpr(fieldArg, nil)
			hasField = "True"
		}
		return fmt.Sprintf("_fari_json_presence_of(%s, %s, %s, %s)", inpExpr, fieldExpr, hasField, elSch)
	case ir.JsonGetField:
		fieldExpr := pyQuote(e.Field)
		if fieldArg != nil {
			fieldExpr = sc.emitExpr(fieldArg, nil)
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
	sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "JSON op %q is not supported by Python", e.JsonOp).WithTarget(string(caps.TargetPython)))
	return "None"
}

func translateRE2ToPy(pat string) (string, error) {
	re, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return "", err
	}
	seenNames := make(map[string]bool)
	var b strings.Builder
	if err := writeRE2AsPy(&b, re, seenNames); err != nil {
		return "", err
	}
	return b.String(), nil
}

func isValidPyGroupName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if r != '_' && !unicode.IsLetter(r) {
				return false
			}
		} else if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func escapePyRegexRune(b *strings.Builder, r rune, inClass bool) {
	if r < 0x20 || r >= 0x7f {
		if r <= 0xff {
			fmt.Fprintf(b, `\x%02x`, r)
		} else if r <= 0xffff {
			fmt.Fprintf(b, `\u%04x`, r)
		} else {
			fmt.Fprintf(b, `\U%08x`, r)
		}
		return
	}
	if inClass {
		switch r {
		case '\\', '-', ']', '[', '^':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
		return
	}
	switch r {
	case '\\', '^', '$', '.', '*', '+', '?', '(', ')', '[', ']', '{', '}', '|':
		b.WriteByte('\\')
	}
	b.WriteRune(r)
}

func writePyCharRange(b *strings.Builder, lo, hi rune) {
	if lo > hi {
		return
	}
	if lo <= 0xdfff && hi >= 0xd800 {
		if lo < 0xd800 {
			writePyCharRange(b, lo, 0xd7ff)
		}
		if hi > 0xdfff {
			writePyCharRange(b, 0xe000, hi)
		}
		return
	}
	escapePyRegexRune(b, lo, true)
	if hi > lo {
		b.WriteByte('-')
		escapePyRegexRune(b, hi, true)
	}
}

func needsPyQuantWrap(sub *syntax.Regexp) bool {
	switch sub.Op {
	case syntax.OpConcat, syntax.OpAlternate, syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		return true
	case syntax.OpLiteral:
		return len(sub.Rune) != 1
	}
	return false
}

func writeRE2AsPy(b *strings.Builder, re *syntax.Regexp, seenNames map[string]bool) error {
	switch re.Op {
	case syntax.OpNoMatch:
		b.WriteString(`[^\s\S]`)
	case syntax.OpEmptyMatch:
		b.WriteString(`(?:)`)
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
						escapePyRegexRune(b, fr, true)
					}
					b.WriteByte(']')
					continue
				}
			}
			escapePyRegexRune(b, r, false)
		}
	case syntax.OpCharClass:
		if len(re.Rune) == 0 {
			b.WriteString(`[^\s\S]`)
			return nil
		}
		b.WriteByte('[')
		for i := 0; i+1 < len(re.Rune); i += 2 {
			writePyCharRange(b, re.Rune[i], re.Rune[i+1])
		}
		b.WriteByte(']')
	case syntax.OpAnyCharNotNL:
		b.WriteString(`[^\n]`)
	case syntax.OpAnyChar:
		b.WriteString(`[\s\S]`)
	case syntax.OpBeginLine:
		b.WriteString(`(?:\A|(?<=\n))`)
	case syntax.OpEndLine:
		b.WriteString(`(?:\Z|(?=\n))`)
	case syntax.OpBeginText:
		b.WriteString(`\A`)
	case syntax.OpEndText:
		b.WriteString(`\Z`)
	case syntax.OpWordBoundary:
		b.WriteString(`(?a:\b)`)
	case syntax.OpNoWordBoundary:
		b.WriteString(`(?a:\B)`)
	case syntax.OpCapture:
		if re.Name != "" {
			if !isValidPyGroupName(re.Name) {
				return fmt.Errorf("invalid Python capture group name %q", re.Name)
			}
			if seenNames[re.Name] {
				return fmt.Errorf("duplicate capture group name %q", re.Name)
			}
			seenNames[re.Name] = true
			fmt.Fprintf(b, `(?P<%s>`, re.Name)
		} else {
			b.WriteByte('(')
		}
		if len(re.Sub) > 0 {
			if err := writeRE2AsPy(b, re.Sub[0], seenNames); err != nil {
				return err
			}
		}
		b.WriteByte(')')
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		sub := re.Sub[0]
		wrap := needsPyQuantWrap(sub)
		if wrap {
			b.WriteString(`(?:`)
		}
		if err := writeRE2AsPy(b, sub, seenNames); err != nil {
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
			if err := writeRE2AsPy(b, sub, seenNames); err != nil {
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
			if err := writeRE2AsPy(b, sub, seenNames); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported RE2 op %v", re.Op)
	}
	return nil
}
