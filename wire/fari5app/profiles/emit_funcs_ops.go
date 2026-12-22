package profiles

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// collectOrderedOperands gathers operands in exact eval/data_ops.go order
// (Target, Value, Args...) and snapshots each left-to-right into a fresh temp.
func (fe *funcEmitter) collectOrderedOperands(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type, prefix string) ([]string, []*ir.Expr, bool, error) {
	var exprs []*ir.Expr
	if e.Target != nil {
		exprs = append(exprs, e.Target)
	}
	if e.Value != nil {
		exprs = append(exprs, e.Value)
	}
	exprs = append(exprs, e.Args...)
	vals := make([]string, len(exprs))
	for i, ex := range exprs {
		v, term, err := fe.emitOperand(ex, vars, varTypes, prefix)
		if err != nil || term {
			return nil, nil, term, err
		}
		vals[i] = v
	}
	return vals, exprs, false, nil
}

// defaultErrExpr emits a valid Go literal matching eval/validate.go:makeErrorValue
// for fallible operations returning Result<T, E>.
func (fe *funcEmitter) defaultErrExpr(errT *ir.Type, code, msg string, sp ir.Span) (string, error) {
	if errT == nil {
		return "struct{}{}", nil
	}
	rt := resolveType(fe.c.prog, errT)
	if rt == nil {
		return "struct{}{}", nil
	}
	goT := fe.c.goTypeExpr(errT)
	switch rt.Kind {
	case ir.TypeUnit:
		return "struct{}{}", nil
	case ir.TypeUtf8:
		s := fmt.Sprintf("%s: %s", code, msg)
		if rt.Max > 0 && uint64(len(s)) > rt.Max {
			s = truncateUTF8Bytes(s, int(rt.Max))
		}
		if uint64(len(s)) < rt.Min {
			s += strings.Repeat(" ", int(rt.Min)-len(s))
		}
		if goT != "string" {
			return fmt.Sprintf("%s(%q)", goT, s), nil
		}
		return fmt.Sprintf("%q", s), nil
	case ir.TypeBytes:
		raw := fmt.Sprintf("%s: %s", code, msg)
		if rt.Max > 0 && uint64(len(raw)) > rt.Max {
			raw = raw[:rt.Max]
		}
		if goT != "[]byte" {
			return fmt.Sprintf("%s(%q)", goT, raw), nil
		}
		return fmt.Sprintf("[]byte(%q)", raw), nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return fmt.Sprintf("%s(-1)", goT), nil
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return fmt.Sprintf("%s(1)", goT), nil
	case ir.TypeBool:
		if goT != "bool" {
			return fmt.Sprintf("%s(false)", goT), nil
		}
		return "false", nil
	case ir.TypeChoice:
		if len(rt.Variants) == 0 {
			return "", newIRCompileError(sp, "cannot build Result error value for empty choice %s", goT)
		}
		v := rt.Variants[0]
		if len(v.Fields) == 0 {
			return fmt.Sprintf("%s{Tag: %q}", goT, v.Name), nil
		}
		vStruct := goT + goExported(v.Name) + "Payload"
		parts := make([]string, 0, len(v.Fields))
		for _, f := range v.Fields {
			feExpr, err := fe.defaultErrExpr(f.Type, code, msg, sp)
			if err != nil {
				return "", err
			}
			parts = append(parts, fmt.Sprintf("%s: %s", goExported(f.Name), feExpr))
		}
		return fmt.Sprintf("%s{Tag: %q, %s: &%s{%s}}", goT, v.Name, goExported(v.Name), vStruct, strings.Join(parts, ", ")), nil
	case ir.TypeRecord:
		parts := make([]string, 0, len(rt.Fields))
		for _, f := range rt.Fields {
			feExpr, err := fe.defaultErrExpr(f.Type, code, msg, sp)
			if err != nil {
				return "", err
			}
			parts = append(parts, fmt.Sprintf("%s: %s", goExported(f.Name), feExpr))
		}
		return fmt.Sprintf("%s{%s}", goT, strings.Join(parts, ", ")), nil
	default:
		return "", newIRCompileError(sp, "unsupported Result error type %s for fallible op in P4 function %q", rt.Kind, fe.fn.Name)
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return s[:n]
}

// emitBoundedStringResult handles both plain Utf8 and Result<Utf8, E> outputs for bounded
// string operations matching eval/data_ops.go:57-87.
func (fe *funcEmitter) emitBoundedStringResult(e *ir.Expr, rawStrExpr, opName string) (string, bool, error) {
	outRT := resolveType(fe.c.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okType := e.Type
	if isResult {
		okType = outRT.Elem
	}
	okRT := resolveType(fe.c.prog, okType)
	if isResult && (okRT == nil || okRT.Kind != ir.TypeUtf8) {
		return "", false, newIRCompileError(e.Span, "string op %s Result ok type must be Utf8, got %v", opName, okType)
	}
	okGoT := "string"
	if okType != nil {
		okGoT = fe.c.goTypeExpr(okType)
	}
	rawVar := fe.nextTmp("sraw")
	fe.linef("%s := %s", rawVar, rawStrExpr)
	okValExpr := rawVar
	if okGoT != "string" {
		okValExpr = fmt.Sprintf("%s(%s)", okGoT, rawVar)
	}

	var minLim, maxLim uint64
	if okRT != nil && okRT.Kind == ir.TypeUtf8 {
		minLim = okRT.Min
		maxLim = okRT.Max
	}

	if isResult {
		resGoT := fe.c.goTypeExpr(e.Type)
		resVar := fe.nextTmp("sres")
		errUTF8, err := fe.defaultErrExpr(outRT.Err, "E-INVALID-UTF8", opName+" invalid UTF-8", e.Span)
		if err != nil {
			return "", false, err
		}
		errBounds, err := fe.defaultErrExpr(outRT.Err, "E-BOUNDS", opName+" byte length out of bounds", e.Span)
		if err != nil {
			return "", false, err
		}
		errCap, err := fe.defaultErrExpr(outRT.Err, "E-BOUNDS", opName+" exceeds capacity", e.Span)
		if err != nil {
			return "", false, err
		}
		fe.linef("var %s %s", resVar, resGoT)
		fe.linef("if !utf8.ValidString(%s) {", rawVar)
		fe.indentLv++
		fe.linef("%s = %s{IsOk: false, Err: %s}", resVar, resGoT, errUTF8)
		fe.indentLv--
		if maxLim > 0 || minLim > 0 {
			cond := fmt.Sprintf("uint64(len(%s)) < %d", rawVar, minLim)
			if maxLim > 0 {
				cond = fmt.Sprintf("uint64(len(%s)) > %d || uint64(len(%s)) < %d", rawVar, maxLim, rawVar, minLim)
			}
			fe.linef("} else if %s {", cond)
			fe.indentLv++
			fe.linef("%s = %s{IsOk: false, Err: %s}", resVar, resGoT, errBounds)
			fe.indentLv--
		}
		if e.Capacity > 0 {
			fe.linef("} else if uint64(len(%s)) > %d {", rawVar, e.Capacity)
			fe.indentLv++
			fe.linef("%s = %s{IsOk: false, Err: %s}", resVar, resGoT, errCap)
			fe.indentLv--
		}
		fe.linef("} else {")
		fe.indentLv++
		fe.linef("%s = %s{IsOk: true, Ok: %s}", resVar, resGoT, okValExpr)
		fe.indentLv--
		fe.linef("}")
		return resVar, false, nil
	}

	fe.linef("if !utf8.ValidString(%s) { return _zero, NewAppError(ErrCodeValidation, 400, false, \"%s produced invalid UTF-8\") }", rawVar, opName)
	if maxLim > 0 {
		fe.linef("if uint64(len(%s)) > %d { return _zero, NewAppError(ErrCodeValidation, 400, false, \"%s byte length exceeds max %d\") }", rawVar, maxLim, opName, maxLim)
	}
	if minLim > 0 {
		fe.linef("if uint64(len(%s)) < %d { return _zero, NewAppError(ErrCodeValidation, 400, false, \"%s byte length below min %d\") }", rawVar, minLim, opName, minLim)
	}
	if e.Capacity > 0 {
		fe.linef("if uint64(len(%s)) > %d { return _zero, NewAppError(ErrCodeValidation, 400, false, \"%s byte length exceeds capacity %d\") }", rawVar, e.Capacity, opName, e.Capacity)
	}
	if okGoT != "string" {
		outVar := fe.nextTmp("str")
		fe.linef("%s := %s", outVar, okValExpr)
		return outVar, false, nil
	}
	return rawVar, false, nil
}

func (fe *funcEmitter) emitStringOp(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	ops, _, term, err := fe.collectOrderedOperands(e, vars, varTypes, "so")
	if err != nil || term {
		return "", term, err
	}
	needOps := func(want int) error {
		if len(ops) != want {
			return newIRCompileError(e.Span, "string op %s expects %d operand(s), got %d", e.StringOp, want, len(ops))
		}
		return nil
	}
	switch e.StringOp {
	case ir.StrByteLen:
		if err := needOps(1); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("uint64(len(string(%s)))", ops[0]), false, nil
	case ir.StrScalarLen:
		if err := needOps(1); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("uint64(utf8.RuneCountInString(string(%s)))", ops[0]), false, nil
	case ir.StrTrim:
		if err := needOps(1); err != nil {
			return "", false, err
		}
		return fe.emitBoundedStringResult(e, fmt.Sprintf("strings.TrimSpace(string(%s))", ops[0]), "trim")
	case ir.StrContains:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("strings.Contains(string(%s), string(%s))", ops[0], ops[1]), false, nil
	case ir.StrStartsWith:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("strings.HasPrefix(string(%s), string(%s))", ops[0], ops[1]), false, nil
	case ir.StrEndsWith:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("strings.HasSuffix(string(%s), string(%s))", ops[0], ops[1]), false, nil
	case ir.StrEq:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("(string(%s) == string(%s))", ops[0], ops[1]), false, nil
	case ir.StrConcat:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		return fe.emitBoundedStringResult(e, fmt.Sprintf("string(%s) + string(%s)", ops[0], ops[1]), "concat")
	case ir.StrToBytes:
		if err := needOps(1); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("[]byte(string(%s))", ops[0]), false, nil
	case ir.StrByteSlice:
		if err := needOps(3); err != nil {
			return "", false, err
		}
		return fe.emitStringSliceOp(e, ops[0], ops[1], ops[2], false)
	case ir.StrScalarSlice:
		if err := needOps(3); err != nil {
			return "", false, err
		}
		return fe.emitStringSliceOp(e, ops[0], ops[1], ops[2], true)
	default:
		return "", false, newIRCompileError(e.Span, "unsupported string op %q in P4 function %q", e.StringOp, fe.fn.Name)
	}
}

func (fe *funcEmitter) emitStringSliceOp(e *ir.Expr, strExpr, startExpr, endExpr string, scalar bool) (string, bool, error) {
	opName := "byte_slice"
	if scalar {
		opName = "scalar_slice"
	}
	outRT := resolveType(fe.c.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	stVar := fe.nextTmp("ss")
	enVar := fe.nextTmp("se")
	fe.linef("%s := uint64(%s)", stVar, startExpr)
	fe.linef("%s := uint64(%s)", enVar, endExpr)
	if isResult {
		errInv, err := fe.defaultErrExpr(outRT.Err, "E-BOUNDS", opName+" inverted range", e.Span)
		if err != nil {
			return "", false, err
		}
		resGoT := fe.c.goTypeExpr(e.Type)
		resVar := fe.nextTmp("slres")
		fe.linef("var %s %s", resVar, resGoT)
		fe.linef("if %s > %s {", stVar, enVar)
		fe.indentLv++
		fe.linef("%s = %s{IsOk: false, Err: %s}", resVar, resGoT, errInv)
		fe.indentLv--
		fe.linef("} else {")
		fe.indentLv++
		rawSlice := fe.emitClampedStringSlice(strExpr, stVar, enVar, scalar)
		inner, _, err := fe.emitBoundedStringResult(e, rawSlice, opName)
		if err != nil {
			return "", false, err
		}
		fe.linef("%s = %s", resVar, inner)
		fe.indentLv--
		fe.linef("}")
		return resVar, false, nil
	}
	fe.linef("if %s > %s { return _zero, NewAppError(ErrCodeValidation, 400, false, \"%s range inverted\") }", stVar, enVar, opName)
	rawSlice := fe.emitClampedStringSlice(strExpr, stVar, enVar, scalar)
	return fe.emitBoundedStringResult(e, rawSlice, opName)
}

func (fe *funcEmitter) emitClampedStringSlice(strExpr, stVar, enVar string, scalar bool) string {
	if scalar {
		rnVar := fe.nextTmp("rn")
		nVar := fe.nextTmp("sn")
		fe.linef("%s := []rune(string(%s))", rnVar, strExpr)
		fe.linef("%s := uint64(len(%s))", nVar, rnVar)
		fe.linef("if %s > %s { %s = %s }", stVar, nVar, stVar, nVar)
		fe.linef("if %s > %s { %s = %s }", enVar, nVar, enVar, nVar)
		return fmt.Sprintf("string(%s[%s:%s])", rnVar, stVar, enVar)
	}
	svVar := fe.nextTmp("sv")
	nVar := fe.nextTmp("sn")
	fe.linef("%s := string(%s)", svVar, strExpr)
	fe.linef("%s := uint64(len(%s))", nVar, svVar)
	fe.linef("if %s > %s { %s = %s }", stVar, nVar, stVar, nVar)
	fe.linef("if %s > %s { %s = %s }", enVar, nVar, enVar, nVar)
	return fmt.Sprintf("%s[%s:%s]", svVar, stVar, enVar)
}

func (fe *funcEmitter) resolveSeqBoundedTarget(e *ir.Expr, fallbackSeqType *ir.Type, fallbackCap uint64) (isResult bool, okType, okRT, errType *ir.Type, capLim, minLim uint64, err error) {
	outRT := resolveType(fe.c.prog, e.Type)
	if outRT != nil && outRT.Kind == ir.TypeResult {
		isResult = true
		okType = outRT.Elem
		okRT = resolveType(fe.c.prog, okType)
		errType = outRT.Err
	} else {
		okType = e.Type
		if okType == nil {
			okType = fallbackSeqType
		}
		okRT = resolveType(fe.c.prog, okType)
	}
	if okRT == nil || okRT.Kind != ir.TypeSeq {
		return false, nil, nil, nil, 0, 0, newIRCompileError(e.Span, "collection op %s requires Seq output type, got %v", e.CollOp, e.Type)
	}
	capLim = fallbackCap
	if okRT.Max > 0 {
		capLim = okRT.Max
	}
	if e.Capacity > 0 && (capLim == 0 || e.Capacity < capLim) {
		capLim = e.Capacity
	}
	minLim = okRT.Min
	return isResult, okType, okRT, errType, capLim, minLim, nil
}

func (fe *funcEmitter) emitCollOp(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	ops, opExprs, term, err := fe.collectOrderedOperands(e, vars, varTypes, "co")
	if err != nil || term {
		return "", term, err
	}
	needOps := func(want int) error {
		if len(ops) != want {
			return newIRCompileError(e.Span, "collection op %s expects %d operand(s), got %d", e.CollOp, want, len(ops))
		}
		return nil
	}
	switch e.CollOp {
	case ir.CollSeqLen:
		if err := needOps(1); err != nil {
			return "", false, err
		}
		return fmt.Sprintf("uint64(len(%s))", ops[0]), false, nil

	case ir.CollSeqGet:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		resRT := resolveType(fe.c.prog, e.Type)
		if resRT == nil || resRT.Kind != ir.TypeOption {
			return "", false, newIRCompileError(e.Span, "seq_get requires Option return type in P4 function %q", fe.fn.Name)
		}
		optT := fe.c.goTypeExpr(e.Type)
		resVar := fe.nextTmp("so")
		fe.linef("var %s %s", resVar, optT)
		idxRT := resolveType(fe.c.prog, exprTypeOf(fe.c.prog, opExprs[1], varTypes))
		if idxRT != nil && ir.IsSignedInt(idxRT) {
			fe.linef("if int64(%s) >= 0 && uint64(%s) < uint64(len(%s)) {", ops[1], ops[1], ops[0])
		} else {
			fe.linef("if uint64(%s) < uint64(len(%s)) {", ops[1], ops[0])
		}
		fe.indentLv++
		elVar := fe.nextTmp("el")
		fe.linef("%s := %s[%s]", elVar, ops[0], ops[1])
		fe.linef("%s = &%s", resVar, elVar)
		fe.indentLv--
		fe.linef("}")
		return resVar, false, nil

	case ir.CollSeqAppend:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		tgtType := exprTypeOf(fe.c.prog, opExprs[0], varTypes)
		tgtRT := resolveType(fe.c.prog, tgtType)
		var fallbackCap uint64
		if tgtRT != nil && tgtRT.Max > 0 && tgtRT.Max < ^uint64(0) {
			fallbackCap = tgtRT.Max + 1
		}
		isRes, okType, okRT, errType, capLim, minLim, err := fe.resolveSeqBoundedTarget(e, tgtType, fallbackCap)
		if err != nil {
			return "", false, err
		}
		okGoT := fe.c.goTypeExpr(okType)
		elemVal := fe.adaptGoType(ops[1], exprTypeOf(fe.c.prog, opExprs[1], varTypes), okRT.Elem)
		newLenVar := fe.nextTmp("slen")
		fe.linef("%s := uint64(len(%s)) + 1", newLenVar, ops[0])
		buildSeq := func() string {
			arrVar := fe.nextTmp("sarr")
			fe.linef("%s := make(%s, 0, len(%s)+1)", arrVar, okGoT, ops[0])
			fe.linef("%s = append(%s, (%s)...)", arrVar, arrVar, ops[0])
			fe.linef("%s = append(%s, %s)", arrVar, arrVar, elemVal)
			return arrVar
		}
		return fe.emitBoundedSeqOutcome(e, isRes, errType, newLenVar, capLim, minLim, "seq_append", buildSeq)

	case ir.CollSeqConcat:
		if err := needOps(2); err != nil {
			return "", false, err
		}
		tgtType := exprTypeOf(fe.c.prog, opExprs[0], varTypes)
		tgtRT := resolveType(fe.c.prog, tgtType)
		otherRT := resolveType(fe.c.prog, exprTypeOf(fe.c.prog, opExprs[1], varTypes))
		var fallbackCap uint64
		if tgtRT != nil && otherRT != nil && tgtRT.Max > 0 && otherRT.Max <= ^uint64(0)-tgtRT.Max {
			fallbackCap = tgtRT.Max + otherRT.Max
		}
		isRes, okType, _, errType, capLim, minLim, err := fe.resolveSeqBoundedTarget(e, tgtType, fallbackCap)
		if err != nil {
			return "", false, err
		}
		okGoT := fe.c.goTypeExpr(okType)
		newLenVar := fe.nextTmp("slen")
		fe.linef("%s := uint64(len(%s)) + uint64(len(%s))", newLenVar, ops[0], ops[1])
		buildSeq := func() string {
			arrVar := fe.nextTmp("sarr")
			fe.linef("%s := make(%s, 0, len(%s)+len(%s))", arrVar, okGoT, ops[0], ops[1])
			fe.linef("%s = append(%s, (%s)...)", arrVar, arrVar, ops[0])
			fe.linef("%s = append(%s, (%s)...)", arrVar, arrVar, ops[1])
			return arrVar
		}
		return fe.emitBoundedSeqOutcome(e, isRes, errType, newLenVar, capLim, minLim, "seq_concat", buildSeq)

	case ir.CollSeqSlice:
		if err := needOps(3); err != nil {
			return "", false, err
		}
		tgtType := exprTypeOf(fe.c.prog, opExprs[0], varTypes)
		tgtRT := resolveType(fe.c.prog, tgtType)
		var fallbackCap uint64
		if tgtRT != nil {
			fallbackCap = tgtRT.Max
		}
		isRes, okType, _, errType, capLim, minLim, err := fe.resolveSeqBoundedTarget(e, tgtType, fallbackCap)
		if err != nil {
			return "", false, err
		}
		okGoT := fe.c.goTypeExpr(okType)
		stVar := fe.nextTmp("sst")
		enVar := fe.nextTmp("sen")
		fe.linef("%s := uint64(%s)", stVar, ops[1])
		fe.linef("%s := uint64(%s)", enVar, ops[2])
		emitSliceBody := func() (string, bool, error) {
			nVar := fe.nextTmp("sn")
			fe.linef("%s := uint64(len(%s))", nVar, ops[0])
			fe.linef("if %s > %s { %s = %s }", stVar, nVar, stVar, nVar)
			fe.linef("if %s > %s { %s = %s }", enVar, nVar, enVar, nVar)
			newLenVar := fe.nextTmp("slen")
			fe.linef("%s := %s - %s", newLenVar, enVar, stVar)
			buildSeq := func() string {
				arrVar := fe.nextTmp("sarr")
				fe.linef("%s := make(%s, %s)", arrVar, okGoT, newLenVar)
				fe.linef("copy(%s, (%s)[%s:%s])", arrVar, ops[0], stVar, enVar)
				return arrVar
			}
			return fe.emitBoundedSeqOutcome(e, isRes, errType, newLenVar, capLim, minLim, "seq_slice", buildSeq)
		}
		if isRes {
			errInv, err := fe.defaultErrExpr(errType, "E-BOUNDS", "seq_slice inverted range", e.Span)
			if err != nil {
				return "", false, err
			}
			resGoT := fe.c.goTypeExpr(e.Type)
			resVar := fe.nextTmp("slres")
			fe.linef("var %s %s", resVar, resGoT)
			fe.linef("if %s > %s {", stVar, enVar)
			fe.indentLv++
			fe.linef("%s = %s{IsOk: false, Err: %s}", resVar, resGoT, errInv)
			fe.indentLv--
			fe.linef("} else {")
			fe.indentLv++
			inner, _, err := emitSliceBody()
			if err != nil {
				return "", false, err
			}
			fe.linef("%s = %s", resVar, inner)
			fe.indentLv--
			fe.linef("}")
			return resVar, false, nil
		}
		fe.linef("if %s > %s { return _zero, NewAppError(ErrCodeValidation, 400, false, \"seq_slice range inverted\") }", stVar, enVar)
		return emitSliceBody()

	case ir.CollSeqReverse:
		if err := needOps(1); err != nil {
			return "", false, err
		}
		outT := e.Type
		if outT == nil {
			outT = exprTypeOf(fe.c.prog, opExprs[0], varTypes)
		}
		arrVar := fe.nextTmp("srev")
		iVar := fe.nextTmp("ri")
		fe.linef("%s := make(%s, len(%s))", arrVar, fe.c.goTypeExpr(outT), ops[0])
		fe.linef("for %s := range %s { %s[len(%s)-1-%s] = %s[%s] }", iVar, ops[0], arrVar, ops[0], iVar, ops[0], iVar)
		return arrVar, false, nil

	case ir.CollSeqDistinct:
		if err := needOps(1); err != nil {
			return "", false, err
		}
		outT := e.Type
		if outT == nil {
			outT = exprTypeOf(fe.c.prog, opExprs[0], varTypes)
		}
		arrVar := fe.nextTmp("sdst")
		elVar := fe.nextTmp("de")
		dupVar := fe.nextTmp("dd")
		prevVar := fe.nextTmp("dp")
		fe.linef("%s := make(%s, 0, len(%s))", arrVar, fe.c.goTypeExpr(outT), ops[0])
		fe.linef("for _, %s := range %s {", elVar, ops[0])
		fe.indentLv++
		fe.linef("%s := false", dupVar)
		fe.linef("for _, %s := range %s { if fariDeepEqual(%s, %s) { %s = true; break } }", prevVar, arrVar, prevVar, elVar, dupVar)
		fe.linef("if !%s { %s = append(%s, %s) }", dupVar, arrVar, arrVar, elVar)
		fe.indentLv--
		fe.linef("}")
		return arrVar, false, nil

	default:
		return "", false, newIRCompileError(e.Span, "unsupported collection op %q in P4 function %q", e.CollOp, fe.fn.Name)
	}
}

func (fe *funcEmitter) emitBoundedSeqOutcome(
	e *ir.Expr,
	isRes bool,
	errType *ir.Type,
	newLenVar string,
	capLim, minLim uint64,
	opName string,
	buildSeq func() string,
) (string, bool, error) {
	if isRes {
		resGoT := fe.c.goTypeExpr(e.Type)
		resVar := fe.nextTmp("sqres")
		errCap, err := fe.defaultErrExpr(errType, "E-BOUNDS", opName+" capacity exceeded", e.Span)
		if err != nil {
			return "", false, err
		}
		errMin, err := fe.defaultErrExpr(errType, "E-BOUNDS", opName+" below min length", e.Span)
		if err != nil {
			return "", false, err
		}
		fe.linef("var %s %s", resVar, resGoT)
		opened := false
		if capLim > 0 {
			fe.linef("if %s > %d {", newLenVar, capLim)
			fe.indentLv++
			fe.linef("%s = %s{IsOk: false, Err: %s}", resVar, resGoT, errCap)
			fe.indentLv--
			opened = true
		}
		if minLim > 0 {
			if opened {
				fe.linef("} else if %s < %d {", newLenVar, minLim)
			} else {
				fe.linef("if %s < %d {", newLenVar, minLim)
				opened = true
			}
			fe.indentLv++
			fe.linef("%s = %s{IsOk: false, Err: %s}", resVar, resGoT, errMin)
			fe.indentLv--
		}
		if opened {
			fe.linef("} else {")
			fe.indentLv++
			arrVar := buildSeq()
			fe.linef("%s = %s{IsOk: true, Ok: %s}", resVar, resGoT, arrVar)
			fe.indentLv--
			fe.linef("}")
		} else {
			arrVar := buildSeq()
			fe.linef("%s = %s{IsOk: true, Ok: %s}", resVar, resGoT, arrVar)
		}
		return resVar, false, nil
	}
	if capLim > 0 {
		fe.linef("if %s > %d { return _zero, NewAppError(ErrCodeValidation, 400, false, \"%s length exceeds max %d\") }", newLenVar, capLim, opName, capLim)
	}
	if minLim > 0 {
		fe.linef("if %s < %d { return _zero, NewAppError(ErrCodeValidation, 400, false, \"%s length below min %d\") }", newLenVar, minLim, opName, minLim)
	}
	return buildSeq(), false, nil
}

func (fe *funcEmitter) emitMatch(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	scrut := e.Target
	if scrut == nil {
		scrut = e.Value
	}
	return fe.emitMatchCore(scrut, e.Arms, e.Type, !fe.isNeverType(e.Type), e.Span, vars, varTypes)
}

func (fe *funcEmitter) emitMatchCore(
	scrut *ir.Expr,
	arms []ir.MatchArm,
	outType *ir.Type,
	needValue bool,
	sp ir.Span,
	vars map[string]string,
	varTypes map[string]*ir.Type,
) (string, bool, error) {
	if scrut == nil {
		return "", false, newIRCompileError(sp, "match requires scrutinee in P4 function %q", fe.fn.Name)
	}
	tgt, term, err := fe.emitExpr(scrut, vars, varTypes)
	if err != nil || term {
		return "", term, err
	}
	mVar := fe.nextTmp("m")
	matchedVar := fe.nextTmp("matched")
	var resVar string
	if needValue {
		resVar = fe.nextTmp("mres")
		fe.linef("var %s %s", resVar, fe.c.goTypeExpr(outType))
	}
	fe.linef("%s := %s", mVar, tgt)
	fe.linef("_ = %s", mVar)
	fe.linef("%s := false", matchedVar)

	tgtType := exprTypeOf(fe.c.prog, scrut, varTypes)
	for _, arm := range arms {
		armVars := cloneVarScope(vars)
		armTypes := cloneTypeScope(varTypes)
		var conds []string
		var binds []string
		if err := fe.emitPatternConds(mVar, tgtType, arm.Pattern, armVars, armTypes, &conds, &binds); err != nil {
			return "", false, err
		}
		condExpr := "true"
		if len(conds) > 0 {
			condExpr = strings.Join(conds, " && ")
		}
		fe.linef("if !%s && (%s) {", matchedVar, condExpr)
		fe.indentLv++
		for _, bind := range binds {
			fe.linef("%s", bind)
		}
		emitArmBody := func() error {
			bodyExpr, bTerm, err := fe.emitExpr(arm.Body, armVars, armTypes)
			if err != nil {
				return err
			}
			if !bTerm {
				if needValue {
					bodyExpr = fe.adaptGoType(bodyExpr, exprTypeOf(fe.c.prog, arm.Body, armTypes), outType)
					fe.linef("%s = %s", resVar, bodyExpr)
				} else if bodyExpr != "" {
					fe.linef("_ = %s", bodyExpr)
				}
				fe.linef("%s = true", matchedVar)
			}
			return nil
		}
		if arm.Guard != nil {
			gExpr, gTerm, err := fe.emitExpr(arm.Guard, armVars, armTypes)
			if err != nil {
				return "", false, err
			}
			if !gTerm {
				fe.linef("if %s {", gExpr)
				fe.indentLv++
				if err := emitArmBody(); err != nil {
					return "", false, err
				}
				fe.indentLv--
				fe.linef("}")
			}
		} else {
			if err := emitArmBody(); err != nil {
				return "", false, err
			}
		}
		fe.indentLv--
		fe.linef("}")
	}
	fe.linef("if !%s { return _zero, NewAppError(ErrCodeInternal, 500, false, \"non-exhaustive match\") }", matchedVar)
	return resVar, fe.isNeverType(outType), nil
}

func (fe *funcEmitter) emitPatternConds(
	valExpr string,
	valType *ir.Type,
	p *ir.Pattern,
	vars map[string]string,
	varTypes map[string]*ir.Type,
	conds, binds *[]string,
) error {
	if p == nil {
		return nil
	}
	switch p.Kind {
	case ir.PatWildcard:
		return nil
	case ir.PatVar:
		if p.Name != "" && p.Name != "_" {
			vIdent := fe.nextVar(p.Name)
			vars[p.Name] = vIdent
			varTypes[p.Name] = valType
			*binds = append(*binds, fmt.Sprintf("%s := %s; _ = %s", vIdent, valExpr, vIdent))
		}
		return nil
	case ir.PatConst:
		cv, err := fe.emitConst(p.Const)
		if err != nil {
			return err
		}
		if isDirectGoComparableScalar(resolveType(fe.c.prog, valType)) {
			cv = fe.adaptGoType(cv, p.Const.Type, valType)
			*conds = append(*conds, fmt.Sprintf("(%s == %s)", valExpr, cv))
		} else {
			*conds = append(*conds, fmt.Sprintf("fariDeepEqual(%s, %s)", valExpr, cv))
		}
		return nil
	case ir.PatRange:
		lo, err := fe.emitConst(p.Low)
		if err != nil {
			return err
		}
		hi, err := fe.emitConst(p.High)
		if err != nil {
			return err
		}
		lo = fe.adaptGoType(lo, p.Low.Type, valType)
		hi = fe.adaptGoType(hi, p.High.Type, valType)
		*conds = append(*conds, fmt.Sprintf("(%s >= %s && %s <= %s)", valExpr, lo, valExpr, hi))
		return nil
	case ir.PatNone:
		*conds = append(*conds, fmt.Sprintf("(%s == nil)", valExpr))
		return nil
	case ir.PatSome:
		*conds = append(*conds, fmt.Sprintf("(%s != nil)", valExpr))
		if len(p.Sub) > 0 {
			var elemT *ir.Type
			if rt := resolveType(fe.c.prog, valType); rt != nil && rt.Kind == ir.TypeOption {
				elemT = rt.Elem
			}
			return fe.emitPatternConds("(*"+valExpr+")", elemT, p.Sub[0], vars, varTypes, conds, binds)
		}
		return nil
	case ir.PatOk:
		*conds = append(*conds, fmt.Sprintf("(%s.IsOk)", valExpr))
		if len(p.Sub) > 0 {
			var okT *ir.Type
			if rt := resolveType(fe.c.prog, valType); rt != nil && rt.Kind == ir.TypeResult {
				okT = rt.Elem
			}
			return fe.emitPatternConds(valExpr+".Ok", okT, p.Sub[0], vars, varTypes, conds, binds)
		}
		return nil
	case ir.PatErr:
		*conds = append(*conds, fmt.Sprintf("(!%s.IsOk)", valExpr))
		if len(p.Sub) > 0 {
			var errT *ir.Type
			if rt := resolveType(fe.c.prog, valType); rt != nil && rt.Kind == ir.TypeResult {
				errT = rt.Err
			}
			return fe.emitPatternConds(valExpr+".Err", errT, p.Sub[0], vars, varTypes, conds, binds)
		}
		return nil
	case ir.PatChoice:
		*conds = append(*conds, fmt.Sprintf("(%s.Tag == %q)", valExpr, p.Name))
		if len(p.Sub) > 0 || len(p.Fields) > 0 {
			rt := resolveType(fe.c.prog, valType)
			if (rt == nil || rt.Kind != ir.TypeChoice) && p.TypeName != "" {
				rt = resolveType(fe.c.prog, ir.TNamed(p.TypeName))
			}
			var vDecl *ir.VariantDecl
			if rt != nil && rt.Kind == ir.TypeChoice {
				for i := range rt.Variants {
					if rt.Variants[i].Name == p.Name {
						vDecl = &rt.Variants[i]
						break
					}
				}
			}
			if vDecl == nil {
				return newIRCompileError(p.Span, "cannot resolve choice variant %q in pattern of P4 function %q", p.Name, fe.fn.Name)
			}
			pRef := valExpr + "." + goExported(p.Name)
			*conds = append(*conds, fmt.Sprintf("(%s != nil)", pRef))
			if len(p.Sub) > 0 {
				if len(p.Sub) != len(vDecl.Fields) {
					return newIRCompileError(p.Span, "positional choice pattern %q expects %d subpattern(s), got %d", p.Name, len(vDecl.Fields), len(p.Sub))
				}
				for i, sub := range p.Sub {
					vf := vDecl.Fields[i]
					if err := fe.emitPatternConds(pRef+"."+goExported(vf.Name), vf.Type, sub, vars, varTypes, conds, binds); err != nil {
						return err
					}
				}
			}
			if len(p.Fields) > 0 {
				for _, f := range p.Fields {
					var vf *ir.FieldDecl
					for i := range vDecl.Fields {
						if vDecl.Fields[i].Name == f.Name {
							vf = &vDecl.Fields[i]
							break
						}
					}
					if vf == nil {
						return newIRCompileError(f.Span, "unknown field %q on choice variant %q in pattern of P4 function %q", f.Name, p.Name, fe.fn.Name)
					}
					if err := fe.emitPatternConds(pRef+"."+goExported(vf.Name), vf.Type, f.Pattern, vars, varTypes, conds, binds); err != nil {
						return err
					}
				}
			}
		}
		return nil
	case ir.PatTuple:
		rt := resolveType(fe.c.prog, valType)
		for i, sub := range p.Sub {
			var subT *ir.Type
			if rt != nil && rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
				subT = rt.Elems[i]
			}
			if err := fe.emitPatternConds(fmt.Sprintf("%s.F%d", valExpr, i), subT, sub, vars, varTypes, conds, binds); err != nil {
				return err
			}
		}
		return nil
	case ir.PatRecord:
		rec := resolveRecordType(fe.c.prog, valType)
		for _, f := range p.Fields {
			var fT *ir.Type
			if rec != nil {
				for _, rf := range rec.Fields {
					if rf.Name == f.Name {
						fT = rf.Type
						break
					}
				}
			}
			if err := fe.emitPatternConds(valExpr+"."+goExported(f.Name), fT, f.Pattern, vars, varTypes, conds, binds); err != nil {
				return err
			}
		}
		return nil
	case ir.PatJsonPresence:
		switch {
		case p.JsonState == ir.JsonMissing:
			*conds = append(*conds, fmt.Sprintf("(%s.State == \"missing\")", valExpr))
			return nil
		case p.JsonState == ir.JsonNull:
			*conds = append(*conds, fmt.Sprintf("(%s.State == \"null\")", valExpr))
			return nil
		case p.Name == "value":
			*conds = append(*conds, fmt.Sprintf("(%s.State == \"value\" && %s.Value != nil)", valExpr, valExpr))
			if len(p.Sub) == 1 {
				var elemT *ir.Type
				if rt := resolveType(fe.c.prog, valType); rt != nil && rt.Kind == ir.TypeJsonPresence {
					elemT = rt.Elem
				}
				return fe.emitPatternConds("(*"+valExpr+".Value)", elemT, p.Sub[0], vars, varTypes, conds, binds)
			}
			return nil
		default:
			return newIRCompileError(p.Span, "unsupported JsonPresence pattern state %q in P4 function %q", p.JsonState, fe.fn.Name)
		}
	default:
		return newIRCompileError(p.Span, "unsupported match pattern %q in P4 function %q", p.Kind, fe.fn.Name)
	}
}
