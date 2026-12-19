package codegen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

type pyPathVal struct {
	expr string
	typ  spec.Type
}

func (e *pyLibEmitter) bindLocal(fariName string) (string, func()) {
	base := pyVarIdent(fariName)
	if e.localUsed == nil {
		e.localUsed = make(map[string]int)
	}
	if e.localEnv == nil {
		e.localEnv = make(map[string]string)
	}
	prev, hadPrev := e.localEnv[fariName]
	count := e.localUsed[base]
	e.localUsed[base] = count + 1
	pyName := base
	if count > 0 {
		pyName = fmt.Sprintf("%s_%d", base, count+1)
	}
	e.localEnv[fariName] = pyName
	return pyName, func() {
		if hadPrev {
			e.localEnv[fariName] = prev
		} else {
			delete(e.localEnv, fariName)
		}
	}
}

func (e *pyLibEmitter) lookupLocal(fariName string) string {
	if e.localEnv != nil {
		if v, ok := e.localEnv[fariName]; ok {
			return v
		}
	}
	return pyVarIdent(fariName)
}

func (e *pyLibEmitter) captureBody(fn func()) []byte {
	saved := e.body
	e.body = bytes.Buffer{}
	fn()
	out := e.body.Bytes()
	e.body = saved
	return out
}

func (e *pyLibEmitter) intValueExpr(expr string, t spec.Type) string {
	if _, _, isNomQ := e.nominalQuantityName(t); isNomQ {
		return expr + ".value"
	}
	return "_f4_unwrap_int(" + expr + ")"
}

func (e *pyLibEmitter) strValueExpr(expr string, t spec.Type) string {
	if t != nil {
		if nom, ok := e.unwrapAlias(t).(*spec.TNominal); ok && nom.ID.Name == "Line" {
			return expr + ".value"
		}
	}
	return expr
}

func (e *pyLibEmitter) convertExpr(expr string, actualTy, wantTy spec.Type, indent string) string {
	if wantTy == nil || actualTy == nil || isNeverType(actualTy) {
		return expr
	}
	wantName, _, wantNomQ := e.nominalQuantityName(wantTy)
	actualName, _, actualNomQ := e.nominalQuantityName(actualTy)
	if wantNomQ {
		if actualNomQ && wantName == actualName {
			return expr
		}
		return fmt.Sprintf("%s(%s)", pyTypeIdent(wantName), e.intValueExpr(expr, actualTy))
	}
	if actualNomQ && e.isIntBacked(wantTy) {
		return expr + ".value"
	}
	if e.isRawBytes(wantTy) && e.isStringBacked(actualTy) {
		return fmt.Sprintf("%s.encode(\"utf-8\", errors=\"strict\")", e.strValueExpr(expr, actualTy))
	}
	if e.isStringBacked(wantTy) && e.isRawBytes(actualTy) {
		if nom, ok := e.unwrapAlias(wantTy).(*spec.TNominal); ok && nom.ID.Name == "Line" {
			return fmt.Sprintf("Line(%s.decode(\"utf-8\", errors=\"strict\"))", expr)
		}
		return fmt.Sprintf("%s.decode(\"utf-8\", errors=\"strict\")", expr)
	}
	return expr
}

func (e *pyLibEmitter) emitRefrain(ref spec.RefrainIR) *spec.Diag {
	prevRet := e.curRet
	e.curRet = ref.Ret
	defer func() { e.curRet = prevRet }()

	prevEnv, prevUsed := e.localEnv, e.localUsed
	e.localEnv = make(map[string]string, len(ref.Args))
	e.localUsed = make(map[string]int, len(ref.Args))
	defer func() {
		e.localEnv, e.localUsed = prevEnv, prevUsed
	}()

	fnName := pyFuncIdent(ref.Name)
	retTy := e.pyType(ref.Ret)
	params := make([]string, len(ref.Args))
	paramNames := make([]string, len(ref.Args))
	for i, a := range ref.Args {
		pname := pyVarIdent(a.Name)
		if e.localUsed[pname] > 0 {
			e.localUsed[pname]++
			pname = fmt.Sprintf("%s_%d", pname, e.localUsed[pname])
		} else {
			e.localUsed[pname] = 1
		}
		e.localEnv[a.Name] = pname
		paramNames[i] = pname
		params[i] = fmt.Sprintf("%s: %s", pname, e.pyType(a.Type))
	}

	if e.opt.OptimizeTable && e.caps.SupportsSwitchTable {
		if emitted, d := e.tryEmitLUTRefrain(ref, fnName, params, paramNames, retTy); d != nil {
			return d
		} else if emitted {
			return nil
		}
	}

	fmt.Fprintf(&e.body, "def %s(%s) -> %s:\n", fnName, strings.Join(params, ", "), retTy)
	for i, a := range ref.Args {
		e.emitValidateStmt(paramNames[i], a.Type, ref.Name+"."+a.Name, "    ", 0)
	}
	resExpr, exited, d := e.emitExpr(ref.Body, "    ")
	if d != nil {
		return d
	}
	if !exited {
		resExpr = e.convertExpr(resExpr, exprTypeOf(ref.Body), ref.Ret, "    ")
		fmt.Fprintf(&e.body, "    return %s\n", resExpr)
	}
	e.body.WriteString("\n\n")
	return nil
}

func (e *pyLibEmitter) emitExpr(expr spec.ExprIR, indent string) (string, bool, *spec.Diag) {
	if expr == nil {
		return "UNIT", false, nil
	}
	switch x := expr.(type) {
	case *spec.IRConst:
		return e.constToPy(x, x.Type), false, nil
	case *spec.IRVar:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRMove:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRCopy:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRDrop:
		return "UNIT", false, nil
	case *spec.IRReturn:
		val, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		valTy := exprTypeOf(x.Value)
		if valTy == nil {
			valTy = x.Type
		}
		retTy := e.curRet
		if retTy == nil {
			retTy = valTy
		}
		val = e.convertExpr(val, valTy, retTy, indent)
		fmt.Fprintf(&e.body, "%sreturn %s\n", indent, val)
		return "", true, nil
	case *spec.IRFail:
		msg := pyQuote("fari fail")
		if x.Message != nil {
			mv, exited, d := e.emitExpr(x.Message, indent)
			if d != nil || exited {
				return "", exited, d
			}
			msg = fmt.Sprintf("str(%s)", e.strValueExpr(mv, exprTypeOf(x.Message)))
		} else if x.Code != "" {
			msg = pyQuote(x.Code)
		}
		fmt.Fprintf(&e.body, "%sraise FariRuntimeError(%s)\n", indent, msg)
		return "", true, nil
	case *spec.IRAbort:
		reason := x.Reason
		if reason == "" {
			reason = "fari abort"
		}
		fmt.Fprintf(&e.body, "%sraise FariRuntimeError(%s)\n", indent, pyQuote(reason))
		return "", true, nil
	case *spec.IRLet:
		val, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		if x.Name != "" && x.Name != "_" {
			val = e.convertExpr(val, exprTypeOf(x.Value), x.BindTy, indent)
			vn, restore := e.bindLocal(x.Name)
			defer restore()
			fmt.Fprintf(&e.body, "%s%s = %s\n", indent, vn, val)
		} else {
			fmt.Fprintf(&e.body, "%s_ = %s\n", indent, val)
		}
		return e.emitExpr(x.Body, indent)
	case *spec.IRSeq:
		last := "UNIT"
		for _, s := range x.Steps {
			v, exited, d := e.emitExpr(s, indent)
			if d != nil || exited {
				return "", exited, d
			}
			last = v
		}
		return last, false, nil
	case *spec.IRField:
		return e.emitFieldExpr(x, indent)
	case *spec.IRList:
		var elemTy spec.Type
		if sq, ok := e.unwrapAlias(x.Type).(*spec.TSeq); ok {
			elemTy = sq.Elem
		} else if len(x.Elems) > 0 {
			elemTy = exprTypeOf(x.Elems[0])
		}
		if len(x.Elems) == 0 {
			return "()", false, nil
		}
		elems := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			ev, exited, d := e.emitExpr(el, indent)
			if d != nil || exited {
				return "", exited, d
			}
			elems[i] = e.convertExpr(ev, exprTypeOf(el), elemTy, indent)
		}
		if len(elems) == 1 {
			return "(" + elems[0] + ",)", false, nil
		}
		return "(" + strings.Join(elems, ", ") + ")", false, nil
	case *spec.IRTuple:
		if len(x.Elems) == 0 {
			return "UNIT", false, nil
		}
		var elemTys []spec.Type
		if tt, ok := e.unwrapAlias(x.Type).(*spec.TTuple); ok && len(tt.Elems) == len(x.Elems) {
			elemTys = tt.Elems
		}
		elems := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			ev, exited, d := e.emitExpr(el, indent)
			if d != nil || exited {
				return "", exited, d
			}
			var want spec.Type
			if i < len(elemTys) {
				want = elemTys[i]
			}
			elems[i] = e.convertExpr(ev, exprTypeOf(el), want, indent)
		}
		if len(elems) == 1 {
			return "(" + elems[0] + ",)", false, nil
		}
		return "(" + strings.Join(elems, ", ") + ")", false, nil
	case *spec.IRRecord:
		return e.emitRecordExpr(x, indent)
	case *spec.IRCtor:
		return e.emitCtorExpr(x, indent)
	case *spec.IRIf:
		return e.emitIfExpr(x, indent)
	case *spec.IRCase:
		return e.emitCaseExpr(x, indent)
	case *spec.IRPrim:
		return e.emitPrimExpr(x, indent)
	case *spec.IRApply:
		return e.emitApplyExpr(x, indent)
	case *spec.IRCoerce:
		v, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		fromTy := x.From
		if fromTy == nil {
			fromTy = exprTypeOf(x.Value)
		}
		return e.convertExpr(v, fromTy, x.To, indent), false, nil
	case *spec.IRRepeat:
		return e.emitRepeatExpr(x, indent)
	case *spec.IRBreak:
		fmt.Fprintf(&e.body, "%sbreak\n", indent)
		return "", true, nil
	case *spec.IRHandle:
		return e.emitHandleExpr(x, indent)
	case *spec.IREncore:
		return e.emitEncoreExpr(x, indent)
	default:
		return "", false, spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "unsupported expression %T in python target", expr)
	}
}

func (e *pyLibEmitter) emitFieldExpr(x *spec.IRField, indent string) (string, bool, *spec.Diag) {
	tgt, exited, d := e.emitExpr(x.Target, indent)
	if d != nil || exited {
		return "", exited, d
	}
	tgtTy := e.unwrapAlias(exprTypeOf(x.Target))
	if _, isRec := tgtTy.(*spec.TRecord); isRec {
		mv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, mv, tgt)
		fmt.Fprintf(&e.body, "%sif %s not in %s:\n%s    raise FariRuntimeError(%s)\n",
			indent, pyQuote(x.Field), mv, indent, pyQuote("missing record field "+x.Field))
		return fmt.Sprintf("%s[%s]", mv, pyQuote(x.Field)), false, nil
	}
	if _, isTup := tgtTy.(*spec.TTuple); isTup && isPositionalFieldName(x.Field) {
		return fmt.Sprintf("%s[%s]", tgt, x.Field[1:]), false, nil
	}
	return fmt.Sprintf("%s.%s", tgt, pyFieldIdent(x.Field)), false, nil
}

func (e *pyLibEmitter) emitRecordExpr(x *spec.IRRecord, indent string) (string, bool, *spec.Diag) {
	if x.Nominal == nil {
		recTy, _ := e.unwrapAlias(x.Type).(*spec.TRecord)
		fieldTypes := make(map[string]spec.Type)
		if recTy != nil {
			for _, f := range recTy.Fields {
				fieldTypes[f.Name] = f.Type
			}
		}
		entries := make([]string, 0, len(x.Fields))
		for _, f := range x.Fields {
			fv, exited, d := e.emitExpr(f.Value, indent)
			if d != nil || exited {
				return "", exited, d
			}
			if ft := fieldTypes[f.Name]; ft != nil {
				fv = e.convertExpr(fv, exprTypeOf(f.Value), ft, indent)
			}
			entries = append(entries, fmt.Sprintf("%s: %s", pyQuote(f.Name), fv))
		}
		return "{" + strings.Join(entries, ", ") + "}", false, nil
	}

	name := x.Nominal.Name
	byName := make(map[string]spec.ExprIR, len(x.Fields))
	for _, f := range x.Fields {
		if f.Name != "" {
			byName[f.Name] = f.Value
		}
	}
	if name == "Ruling" {
		if _, defined := e.records["Ruling"]; !defined {
			order := []string{"verdict", "reason", "recourse"}
			vals := make([]string, 3)
			for i, fn := range order {
				var fx spec.ExprIR
				if v, ok := byName[fn]; ok {
					fx = v
				} else if i < len(x.Fields) {
					fx = x.Fields[i].Value
				}
				if fx == nil {
					if i == 2 {
						vals[i] = "()"
					} else {
						vals[i] = "UNIT"
					}
					continue
				}
				fv, exited, d := e.emitExpr(fx, indent)
				if d != nil || exited {
					return "", exited, d
				}
				vals[i] = fv
			}
			return fmt.Sprintf("Ruling(verdict=%s, reason=%s, recourse=%s)", vals[0], vals[1], vals[2]), false, nil
		}
	}
	rd, ok := e.records[name]
	if !ok {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unknown record %q in python target", name)
	}
	sub := map[string]spec.Type{}
	if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok && len(rd.Params) > 0 {
		sub = makeParamSubst(rd.Params, nom.Args)
	}
	args := make([]string, len(rd.Fields))
	for i, f := range rd.Fields {
		var fx spec.ExprIR
		if v, exists := byName[f.Name]; exists {
			fx = v
		} else if i < len(x.Fields) {
			fx = x.Fields[i].Value
		}
		fv, exited, d := e.emitExpr(fx, indent)
		if d != nil || exited {
			return "", exited, d
		}
		ft := substType(f.Type, sub)
		fv = e.convertExpr(fv, exprTypeOf(fx), ft, indent)
		args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(f.Name), fv)
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s = %s(%s)\n", indent, tmp, pyTypeIdent(name), strings.Join(args, ", "))
	return tmp, false, nil
}

func (e *pyLibEmitter) emitCtorExpr(x *spec.IRCtor, indent string) (string, bool, *spec.Diag) {
	expected := x.Type
	if expected == nil && x.Choice.Name != "" {
		expected = &spec.TNominal{ID: x.Choice}
	}
	choiceName, cd, v, isBuiltin, ok := e.resolveChoiceForCtor(x.Variant, expected)
	if !ok {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unknown constructor %q in python target", x.Variant)
	}
	if isBuiltin {
		switch x.Variant {
		case "None":
			return "NONE", false, nil
		case "Deny":
			return "Deny()", false, nil
		case "Some", "Ok", "Err", "Grant", "Defer", "Escalate":
			if len(x.Args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "constructor %s expects 1 argument", x.Variant)
			}
			av, exited, d := e.emitExpr(x.Args[0], indent)
			if d != nil || exited {
				return "", exited, d
			}
			return fmt.Sprintf("%s(%s)", x.Variant, av), false, nil
		case "Ruling":
			if len(x.Args) != 3 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Ruling expects 3 arguments")
			}
			vals := make([]string, 3)
			for i := 0; i < 3; i++ {
				av, exited, d := e.emitExpr(x.Args[i], indent)
				if d != nil || exited {
					return "", exited, d
				}
				vals[i] = av
			}
			return fmt.Sprintf("Ruling(%s, %s, %s)", vals[0], vals[1], vals[2]), false, nil
		}
	}
	if isNullaryChoice(cd) {
		return fmt.Sprintf("%s.%s", pyTypeIdent(choiceName), pySanitizeIdent(v.Name)), false, nil
	}
	sub := map[string]spec.Type{}
	if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok && len(cd.Params) > 0 {
		sub = makeParamSubst(cd.Params, nom.Args)
	}
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		av, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		if i < len(v.Fields) {
			ft := substType(v.Fields[i].Type, sub)
			av = e.convertExpr(av, exprTypeOf(a), ft, indent)
			args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(variantFieldName(v.Fields[i], i)), av)
		} else {
			args[i] = av
		}
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s = %s(%s)\n", indent, tmp, pyVariantClassName(choiceName, v.Name), strings.Join(args, ", "))
	return tmp, false, nil
}

func (e *pyLibEmitter) emitIfExpr(x *spec.IRIf, indent string) (string, bool, *spec.Diag) {
	cond, exited, d := e.emitExpr(x.Cond, indent)
	if d != nil || exited {
		return "", exited, d
	}
	var tv, ev string
	var thenExited, elseExited bool
	var td, ed *spec.Diag
	thenBytes := e.captureBody(func() {
		tv, thenExited, td = e.emitExpr(x.Then, indent+"    ")
	})
	if td != nil {
		return "", false, td
	}
	elseBytes := e.captureBody(func() {
		ev, elseExited, ed = e.emitExpr(x.Else, indent+"    ")
	})
	if ed != nil {
		return "", false, ed
	}
	if thenExited && elseExited {
		fmt.Fprintf(&e.body, "%sif %s:\n", indent, cond)
		if len(thenBytes) == 0 {
			fmt.Fprintf(&e.body, "%s    pass\n", indent)
		} else {
			e.body.Write(thenBytes)
		}
		fmt.Fprintf(&e.body, "%selse:\n", indent)
		if len(elseBytes) == 0 {
			fmt.Fprintf(&e.body, "%s    pass\n", indent)
		} else {
			e.body.Write(elseBytes)
		}
		return "", true, nil
	}
	resVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s: Any = UNIT\n", indent, resVar)
	fmt.Fprintf(&e.body, "%sif %s:\n", indent, cond)
	e.body.Write(thenBytes)
	if !thenExited {
		tv = e.convertExpr(tv, exprTypeOf(x.Then), x.Type, indent+"    ")
		fmt.Fprintf(&e.body, "%s    %s = %s\n", indent, resVar, tv)
	} else if len(thenBytes) == 0 {
		fmt.Fprintf(&e.body, "%s    pass\n", indent)
	}
	fmt.Fprintf(&e.body, "%selse:\n", indent)
	e.body.Write(elseBytes)
	if !elseExited {
		ev = e.convertExpr(ev, exprTypeOf(x.Else), x.Type, indent+"    ")
		fmt.Fprintf(&e.body, "%s    %s = %s\n", indent, resVar, ev)
	} else if len(elseBytes) == 0 {
		fmt.Fprintf(&e.body, "%s    pass\n", indent)
	}
	return resVar, false, nil
}

func (e *pyLibEmitter) emitApplyExpr(x *spec.IRApply, indent string) (string, bool, *spec.Diag) {
	if x.Callee != nil {
		callee, exited, d := e.emitExpr(x.Callee, indent)
		if d != nil || exited {
			return "", exited, d
		}
		args := make([]string, len(x.Args))
		for i, a := range x.Args {
			av, exited, d := e.emitExpr(a, indent)
			if d != nil || exited {
				return "", exited, d
			}
			args[i] = av
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s(%s)\n", indent, tmp, callee, strings.Join(args, ", "))
		return tmp, false, nil
	}
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		av, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = av
	}
	fnName := pyFuncIdent(x.FnName)
	if callee, ok := e.refrains[x.FnName]; ok {
		sub := makeParamSubst(callee.Params, x.TypeArgs)
		for i := range args {
			if i < len(callee.Args) {
				wantTy := substType(callee.Args[i].Type, sub)
				args[i] = e.convertExpr(args[i], exprTypeOf(x.Args[i]), wantTy, indent)
			}
		}
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s = %s(%s)\n", indent, tmp, fnName, strings.Join(args, ", "))
	return tmp, false, nil
}

func (e *pyLibEmitter) emitRepeatExpr(x *spec.IRRepeat, indent string) (string, bool, *spec.Diag) {
	iv := e.freshTmp()
	fmt.Fprintf(&e.body, "%sfor %s in range(%d):\n", indent, iv, x.Count)
	var bd *spec.Diag
	bodyBytes := e.captureBody(func() {
		_, _, bd = e.emitExpr(x.Body, indent+"    ")
	})
	if bd != nil {
		return "", false, bd
	}
	if len(bodyBytes) == 0 {
		fmt.Fprintf(&e.body, "%s    pass\n", indent)
	} else {
		e.body.Write(bodyBytes)
	}
	return "UNIT", false, nil
}

func (e *pyLibEmitter) emitHandleExpr(x *spec.IRHandle, indent string) (string, bool, *spec.Diag) {
	resVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s: Any = UNIT\n", indent, resVar)
	fmt.Fprintf(&e.body, "%stry:\n", indent)
	bv, bExited, d := e.emitExpr(x.Body, indent+"    ")
	if d != nil {
		return "", false, d
	}
	if !bExited {
		fmt.Fprintf(&e.body, "%s    %s = %s\n", indent, resVar, e.convertExpr(bv, exprTypeOf(x.Body), x.Type, indent+"    "))
	}
	excVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%sexcept FariRuntimeError as %s:\n", indent, excVar)
	if x.Handler == nil {
		fmt.Fprintf(&e.body, "%s    raise\n", indent)
	} else {
		var restore func()
		if x.ErrVar != "" && x.ErrVar != "_" {
			pn, r := e.bindLocal(x.ErrVar)
			restore = r
			fmt.Fprintf(&e.body, "%s    %s = str(%s)\n", indent, pn, excVar)
		}
		hv, hExited, hd := e.emitExpr(x.Handler, indent+"    ")
		if restore != nil {
			restore()
		}
		if hd != nil {
			return "", false, hd
		}
		if !hExited {
			fmt.Fprintf(&e.body, "%s    %s = %s\n", indent, resVar, e.convertExpr(hv, exprTypeOf(x.Handler), x.Type, indent+"    "))
		}
	}
	return resVar, false, nil
}

func (e *pyLibEmitter) emitEncoreExpr(x *spec.IREncore, indent string) (string, bool, *spec.Diag) {
	resVar := e.freshTmp()
	attempts := x.Retries + 1
	iv := e.freshTmp()
	excVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s: Any = UNIT\n", indent, resVar)
	fmt.Fprintf(&e.body, "%sfor %s in range(%d):\n", indent, iv, attempts)
	fmt.Fprintf(&e.body, "%s    try:\n", indent)
	bv, bExited, d := e.emitExpr(x.Body, indent+"        ")
	if d != nil {
		return "", false, d
	}
	if !bExited {
		fmt.Fprintf(&e.body, "%s        %s = %s\n", indent, resVar, e.convertExpr(bv, exprTypeOf(x.Body), x.Type, indent+"        "))
		fmt.Fprintf(&e.body, "%s        break\n", indent)
	}
	fmt.Fprintf(&e.body, "%s    except FariRuntimeError as %s:\n", indent, excVar)
	fmt.Fprintf(&e.body, "%s        if %s + 1 >= %d:\n", indent, iv, attempts)
	if x.Handler == nil {
		fmt.Fprintf(&e.body, "%s            raise\n", indent)
	} else {
		var restore func()
		if x.ErrVar != "" && x.ErrVar != "_" {
			pn, r := e.bindLocal(x.ErrVar)
			restore = r
			fmt.Fprintf(&e.body, "%s            %s = str(%s)\n", indent, pn, excVar)
		}
		hv, hExited, hd := e.emitExpr(x.Handler, indent+"            ")
		if restore != nil {
			restore()
		}
		if hd != nil {
			return "", false, hd
		}
		if !hExited {
			fmt.Fprintf(&e.body, "%s            %s = %s\n", indent, resVar, e.convertExpr(hv, exprTypeOf(x.Handler), x.Type, indent+"            "))
		}
	}
	return resVar, false, nil
}

// --- SwitchDAG-backed Structural match/case Emission ---

func (e *pyLibEmitter) emitCaseExpr(x *spec.IRCase, indent string) (string, bool, *spec.Diag) {
	scVars := make([]string, len(x.Scrutinees))
	scTypes := make([]spec.Type, len(x.Scrutinees))
	for i, sc := range x.Scrutinees {
		sv, exited, d := e.emitExpr(sc, indent)
		if d != nil || exited {
			return "", exited, d
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, tmp, sv)
		scVars[i] = tmp
		scTypes[i] = exprTypeOf(sc)
	}

	if dag, ok := e.plan.SwitchDAGFor(x); ok && dag != nil && dag.Root >= 0 {
		return e.emitCaseViaSwitchDAG(x, dag, scVars, scTypes, indent)
	}
	return e.emitSequentialCase(x, scVars, scTypes, indent)
}

func (e *pyLibEmitter) emitCaseViaSwitchDAG(x *spec.IRCase, dag *bounds.SwitchDAG, scVars []string, scTypes []spec.Type, indent string) (string, bool, *spec.Diag) {
	pathEnv := make(map[string]pyPathVal, len(scVars))
	for i := range scVars {
		pathEnv[bounds.SwitchPath{Column: i}.String()] = pyPathVal{expr: scVars[i], typ: scTypes[i]}
	}

	resVar := e.freshTmp()
	hasValue := false
	allExited := true
	var emitErr *spec.Diag

	var walk func(nodeID int, env map[string]pyPathVal, ind string) bool
	walk = func(nodeID int, env map[string]pyPathVal, ind string) bool {
		if emitErr != nil {
			return false
		}
		if nodeID < 0 || nodeID >= len(dag.Nodes) {
			fmt.Fprintf(&e.body, "%sraise FariRuntimeError(\"non-exhaustive match\")\n", ind)
			return true
		}
		node := dag.Nodes[nodeID]

		switch node.Kind {
		case bounds.SwitchNodeLeaf:
			return e.emitDAGArmLeaf(x, node.ArmIndex, scVars, scTypes, resVar, &hasValue, &allExited, &emitErr, ind)

		case bounds.SwitchNodeGuard:
			arm := x.Arms[node.ArmIndex]
			var restores []func()
			e.bindArmPatternVars(arm.Patterns, scVars, scTypes, ind, &restores)
			gv, gExited, d := e.emitExpr(arm.Guard, ind)
			if d != nil {
				for ri := len(restores) - 1; ri >= 0; ri-- {
					restores[ri]()
				}
				emitErr = d
				return false
			}
			if gExited {
				for ri := len(restores) - 1; ri >= 0; ri-- {
					restores[ri]()
				}
				return true
			}
			fmt.Fprintf(&e.body, "%sif %s:\n", ind, gv)
			thenEx := e.emitDAGArmBody(x, arm, resVar, &hasValue, &allExited, &emitErr, ind+"    ")
			for ri := len(restores) - 1; ri >= 0; ri-- {
				restores[ri]()
			}
			fmt.Fprintf(&e.body, "%selse:\n", ind)
			elseEx := walk(node.FailTarget, env, ind+"    ")
			return thenEx && elseEx

		case bounds.SwitchNodeBool:
			pv := e.resolveSwitchPath(node.Path, env)
			fmt.Fprintf(&e.body, "%smatch %s:\n", ind, pv.expr)
			fmt.Fprintf(&e.body, "%s    case False:\n", ind)
			exF := walk(node.FalseTarget, env, ind+"        ")
			fmt.Fprintf(&e.body, "%s    case True:\n", ind)
			exT := walk(node.TrueTarget, env, ind+"        ")
			fmt.Fprintf(&e.body, "%s    case _ as _f4_never:\n", ind)
			fmt.Fprintf(&e.body, "%s        assert_never(_f4_never)\n", ind)
			return exF && exT

		case bounds.SwitchNodeIntRange:
			pv := e.resolveSwitchPath(node.Path, env)
			subj := e.intValueExpr(pv.expr, pv.typ)
			fmt.Fprintf(&e.body, "%smatch %s:\n", ind, subj)
			branchesExited := true
			for _, ic := range node.IntCases {
				if ic.Low == ic.High {
					fmt.Fprintf(&e.body, "%s    case %s:\n", ind, ic.Low)
				} else {
					bv := e.freshTmp()
					fmt.Fprintf(&e.body, "%s    case %s if %s <= %s <= %s:\n", ind, bv, ic.Low, bv, ic.High)
				}
				if !walk(ic.Target, env, ind+"        ") {
					branchesExited = false
				}
			}
			fmt.Fprintf(&e.body, "%s    case _:\n", ind)
			if node.DefaultTarget >= 0 {
				if !walk(node.DefaultTarget, env, ind+"        ") {
					branchesExited = false
				}
			} else {
				fmt.Fprintf(&e.body, "%s        raise FariRuntimeError(\"non-exhaustive match\")\n", ind)
			}
			return branchesExited

		case bounds.SwitchNodeStringEq:
			pv := e.resolveSwitchPath(node.Path, env)
			subj := e.strValueExpr(pv.expr, pv.typ)
			fmt.Fprintf(&e.body, "%smatch %s:\n", ind, subj)
			branchesExited := true
			for _, sc := range node.StringCases {
				fmt.Fprintf(&e.body, "%s    case %s:\n", ind, pyQuote(sc.Value))
				if !walk(sc.Target, env, ind+"        ") {
					branchesExited = false
				}
			}
			fmt.Fprintf(&e.body, "%s    case _:\n", ind)
			if node.DefaultTarget >= 0 {
				if !walk(node.DefaultTarget, env, ind+"        ") {
					branchesExited = false
				}
			} else {
				fmt.Fprintf(&e.body, "%s        raise FariRuntimeError(\"non-exhaustive match\")\n", ind)
			}
			return branchesExited

		case bounds.SwitchNodeContains:
			pv := e.resolveSwitchPath(node.Path, env)
			subj := e.strValueExpr(pv.expr, pv.typ)
			phrases := e.mod.Phrases[node.SetName]
			if len(phrases) == 0 {
				fmt.Fprintf(&e.body, "%sif False:\n", ind)
				exM := walk(node.MatchTarget, env, ind+"    ")
				fmt.Fprintf(&e.body, "%selse:\n", ind)
				exMiss := walk(node.MissTarget, env, ind+"    ")
				return exM && exMiss
			}
			quoted := make([]string, len(phrases))
			for i, ph := range phrases {
				quoted[i] = pyQuote(ph)
			}
			sv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n", ind, sv, subj)
			fmt.Fprintf(&e.body, "%sif any(_p in %s for _p in (%s,)):\n", ind, sv, strings.Join(quoted, ", "))
			exM := walk(node.MatchTarget, env, ind+"    ")
			fmt.Fprintf(&e.body, "%selse:\n", ind)
			exMiss := walk(node.MissTarget, env, ind+"    ")
			return exM && exMiss

		case bounds.SwitchNodeCtor:
			pv := e.resolveSwitchPath(node.Path, env)
			if len(node.CtorCases) == 1 && node.CtorCases[0].IsTuple {
				cc := node.CtorCases[0]
				childEnv := clonePathEnv(env)
				var elemTys []spec.Type
				if tt, ok := e.unwrapAlias(pv.typ).(*spec.TTuple); ok {
					elemTys = tt.Elems
				}
				for fi, subPath := range cc.SubCols {
					var et spec.Type
					if fi < len(elemTys) {
						et = elemTys[fi]
					}
					childEnv[subPath.String()] = pyPathVal{
						expr: fmt.Sprintf("%s[%d]", pv.expr, fi),
						typ:  et,
					}
				}
				return walk(cc.Target, childEnv, ind)
			}

			fmt.Fprintf(&e.body, "%smatch %s:\n", ind, pv.expr)
			branchesExited := true
			isClosedExhaustive := node.DefaultTarget < 0 && e.isClosedCtorMatch(pv.typ, node.CtorCases)
			for _, cc := range node.CtorCases {
				casePat, fieldAttrs, fieldTys := e.pyCtorCasePattern(pv.typ, cc.Ctor)
				fmt.Fprintf(&e.body, "%s    case %s:\n", ind, casePat)
				childEnv := clonePathEnv(env)
				for fi, subPath := range cc.SubCols {
					var fExpr string
					var fTy spec.Type
					if fi < len(fieldAttrs) {
						fExpr = pv.expr + "." + fieldAttrs[fi]
					} else {
						fExpr = fmt.Sprintf("%s.f%d", pv.expr, fi)
					}
					if fi < len(fieldTys) {
						fTy = fieldTys[fi]
					}
					childEnv[subPath.String()] = pyPathVal{expr: fExpr, typ: fTy}
				}
				if !walk(cc.Target, childEnv, ind+"        ") {
					branchesExited = false
				}
			}
			if node.DefaultTarget >= 0 {
				fmt.Fprintf(&e.body, "%s    case _:\n", ind)
				if !walk(node.DefaultTarget, env, ind+"        ") {
					branchesExited = false
				}
			} else if isClosedExhaustive {
				fmt.Fprintf(&e.body, "%s    case _ as _f4_never:\n", ind)
				fmt.Fprintf(&e.body, "%s        assert_never(_f4_never)\n", ind)
			} else {
				fmt.Fprintf(&e.body, "%s    case _:\n", ind)
				fmt.Fprintf(&e.body, "%s        raise FariRuntimeError(\"non-exhaustive match\")\n", ind)
			}
			return branchesExited

		default:
			fmt.Fprintf(&e.body, "%sraise FariRuntimeError(\"unsupported switch node\")\n", ind)
			return true
		}
	}

	dagBytes := e.captureBody(func() {
		allExited = walk(dag.Root, pathEnv, indent)
	})
	if emitErr != nil {
		return "", false, emitErr
	}
	if !allExited && hasValue {
		fmt.Fprintf(&e.body, "%s%s: Any = UNIT\n", indent, resVar)
	}
	e.body.Write(dagBytes)
	if allExited {
		return "", true, nil
	}
	if !hasValue {
		return "UNIT", false, nil
	}
	return resVar, false, nil
}

func (e *pyLibEmitter) emitDAGArmLeaf(x *spec.IRCase, armIdx int, scVars []string, scTypes []spec.Type, resVar string, hasValue, allExited *bool, emitErr **spec.Diag, ind string) bool {
	if armIdx < 0 || armIdx >= len(x.Arms) {
		fmt.Fprintf(&e.body, "%sraise FariRuntimeError(\"invalid match arm\")\n", ind)
		return true
	}
	arm := x.Arms[armIdx]
	var restores []func()
	e.bindArmPatternVars(arm.Patterns, scVars, scTypes, ind, &restores)
	ex := e.emitDAGArmBody(x, arm, resVar, hasValue, allExited, emitErr, ind)
	for ri := len(restores) - 1; ri >= 0; ri-- {
		restores[ri]()
	}
	return ex
}

func (e *pyLibEmitter) emitDAGArmBody(x *spec.IRCase, arm spec.IRCaseArm, resVar string, hasValue, allExited *bool, emitErr **spec.Diag, ind string) bool {
	if arm.IsRest || arm.Body == nil {
		fmt.Fprintf(&e.body, "%spass\n", ind)
		*allExited = false
		return false
	}
	bv, exited, d := e.emitExpr(arm.Body, ind)
	if d != nil {
		*emitErr = d
		return false
	}
	if exited {
		return true
	}
	*hasValue = true
	*allExited = false
	bv = e.convertExpr(bv, exprTypeOf(arm.Body), x.Type, ind)
	fmt.Fprintf(&e.body, "%s%s = %s\n", ind, resVar, bv)
	return false
}

func (e *pyLibEmitter) bindArmPatternVars(pats []spec.Pattern, scVars []string, scTypes []spec.Type, ind string, restores *[]func()) {
	for i, pat := range pats {
		if i >= len(scVars) {
			break
		}
		e.bindOnePatVars(scVars[i], scTypes[i], pat, ind, restores)
	}
}

func (e *pyLibEmitter) bindOnePatVars(valExpr string, valType spec.Type, pat spec.Pattern, ind string, restores *[]func()) {
	if pat == nil {
		return
	}
	switch pt := pat.(type) {
	case *spec.VarPat:
		if pt.Name != "" && pt.Name != "_" {
			vn, restore := e.bindLocal(pt.Name)
			*restores = append(*restores, restore)
			fmt.Fprintf(&e.body, "%s%s = %s\n", ind, vn, valExpr)
		}
	case *spec.TuplePat:
		var elemTys []spec.Type
		if tt, ok := e.unwrapAlias(valType).(*spec.TTuple); ok {
			elemTys = tt.Elems
		}
		for i, el := range pt.Elems {
			var et spec.Type
			if i < len(elemTys) {
				et = elemTys[i]
			}
			e.bindOnePatVars(fmt.Sprintf("%s[%d]", valExpr, i), et, el, ind, restores)
		}
	case *spec.CtorPat:
		if len(pt.Args) == 0 {
			return
		}
		_, fieldAttrs, fieldTys := e.pyCtorCasePattern(valType, pt.Name)
		for i, argPat := range pt.Args {
			var attr string
			var ft spec.Type
			if i < len(fieldAttrs) {
				attr = fieldAttrs[i]
			} else {
				attr = fmt.Sprintf("f%d", i)
			}
			if i < len(fieldTys) {
				ft = fieldTys[i]
			}
			e.bindOnePatVars(valExpr+"."+attr, ft, argPat, ind, restores)
		}
	}
}

func (e *pyLibEmitter) resolveSwitchPath(p bounds.SwitchPath, env map[string]pyPathVal) pyPathVal {
	if pv, ok := env[p.String()]; ok {
		return pv
	}
	cur := env[bounds.SwitchPath{Column: p.Column}.String()]
	for _, fi := range p.Fields {
		if tt, ok := e.unwrapAlias(cur.typ).(*spec.TTuple); ok && fi < len(tt.Elems) {
			cur = pyPathVal{expr: fmt.Sprintf("%s[%d]", cur.expr, fi), typ: tt.Elems[fi]}
		} else {
			cur = pyPathVal{expr: fmt.Sprintf("%s.f%d", cur.expr, fi), typ: nil}
		}
	}
	return cur
}

func clonePathEnv(env map[string]pyPathVal) map[string]pyPathVal {
	cp := make(map[string]pyPathVal, len(env))
	for k, v := range env {
		cp[k] = v
	}
	return cp
}

func (e *pyLibEmitter) emitSequentialCase(x *spec.IRCase, scVars []string, scTypes []spec.Type, indent string) (string, bool, *spec.Diag) {
	resVar := e.freshTmp()
	matchedVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s: Any = UNIT\n%s%s = False\n", indent, resVar, indent, matchedVar)
	for _, arm := range x.Arms {
		fmt.Fprintf(&e.body, "%sif not %s:\n", indent, matchedVar)
		curInd := indent + "    "
		var restores []func()
		for i, pat := range arm.Patterns {
			if i >= len(scVars) {
				break
			}
			nextInd, d := e.emitSeqPat(scVars[i], scTypes[i], pat, curInd, &restores)
			if d != nil {
				for ri := len(restores) - 1; ri >= 0; ri-- {
					restores[ri]()
				}
				return "", false, d
			}
			curInd = nextInd
		}
		if arm.Guard != nil {
			gv, gEx, d := e.emitExpr(arm.Guard, curInd)
			if d != nil {
				for ri := len(restores) - 1; ri >= 0; ri-- {
					restores[ri]()
				}
				return "", false, d
			}
			if !gEx {
				fmt.Fprintf(&e.body, "%sif %s:\n", curInd, gv)
				curInd += "    "
			}
		}
		if arm.Body != nil && !arm.IsRest {
			bv, bEx, d := e.emitExpr(arm.Body, curInd)
			if d != nil {
				for ri := len(restores) - 1; ri >= 0; ri-- {
					restores[ri]()
				}
				return "", false, d
			}
			if !bEx {
				bv = e.convertExpr(bv, exprTypeOf(arm.Body), x.Type, curInd)
				fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = True\n", curInd, resVar, bv, curInd, matchedVar)
			}
		} else {
			fmt.Fprintf(&e.body, "%s%s = True\n", curInd, matchedVar)
		}
		for ri := len(restores) - 1; ri >= 0; ri-- {
			restores[ri]()
		}
	}
	fmt.Fprintf(&e.body, "%sif not %s:\n%s    raise FariRuntimeError(\"non-exhaustive match\")\n", indent, matchedVar, indent)
	return resVar, false, nil
}

func (e *pyLibEmitter) emitSeqPat(valExpr string, valType spec.Type, pat spec.Pattern, ind string, restores *[]func()) (string, *spec.Diag) {
	if pat == nil {
		return ind, nil
	}
	switch pt := pat.(type) {
	case *spec.WildPat:
		return ind, nil
	case *spec.VarPat:
		if pt.Name != "" && pt.Name != "_" {
			vn, restore := e.bindLocal(pt.Name)
			*restores = append(*restores, restore)
			fmt.Fprintf(&e.body, "%s%s = %s\n", ind, vn, valExpr)
		}
		return ind, nil
	case *spec.LitPat:
		lit, ok := pyAstLit(pt.Expr)
		if !ok {
			return "", spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported literal pattern in python target")
		}
		lhs := valExpr
		if _, isInt := pt.Expr.(*spec.IntLitExpr); isInt {
			lhs = e.intValueExpr(valExpr, valType)
		} else if _, isStr := pt.Expr.(*spec.StringLitExpr); isStr {
			lhs = e.strValueExpr(valExpr, valType)
		}
		fmt.Fprintf(&e.body, "%sif %s == %s:\n", ind, lhs, lit)
		return ind + "    ", nil
	case *spec.RangePat:
		lo, lok := pyAstLit(pt.Low)
		hi, hok := pyAstLit(pt.High)
		if !lok || !hok {
			return "", spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported range pattern in python target")
		}
		fmt.Fprintf(&e.body, "%sif %s <= %s <= %s:\n", ind, lo, e.intValueExpr(valExpr, valType), hi)
		return ind + "    ", nil
	case *spec.ContainsPat:
		phrases := e.mod.Phrases[pt.SetName]
		if len(phrases) == 0 {
			fmt.Fprintf(&e.body, "%sif False:\n", ind)
			return ind + "    ", nil
		}
		quoted := make([]string, len(phrases))
		for i, ph := range phrases {
			quoted[i] = pyQuote(ph)
		}
		fmt.Fprintf(&e.body, "%sif any(_p in %s for _p in (%s,)):\n", ind, e.strValueExpr(valExpr, valType), strings.Join(quoted, ", "))
		return ind + "    ", nil
	case *spec.TuplePat:
		var elemTys []spec.Type
		if tt, ok := e.unwrapAlias(valType).(*spec.TTuple); ok {
			elemTys = tt.Elems
		}
		cur := ind
		for i, sub := range pt.Elems {
			var et spec.Type
			if i < len(elemTys) {
				et = elemTys[i]
			}
			var d *spec.Diag
			cur, d = e.emitSeqPat(fmt.Sprintf("%s[%d]", valExpr, i), et, sub, cur, restores)
			if d != nil {
				return "", d
			}
		}
		return cur, nil
	case *spec.CtorPat:
		casePat, fieldAttrs, fieldTys := e.pyCtorCasePattern(valType, pt.Name)
		if strings.HasSuffix(casePat, "()") {
			fmt.Fprintf(&e.body, "%sif isinstance(%s, %s):\n", ind, valExpr, strings.TrimSuffix(casePat, "()"))
		} else {
			fmt.Fprintf(&e.body, "%sif %s == %s:\n", ind, valExpr, casePat)
		}
		cur := ind + "    "
		for i, argPat := range pt.Args {
			var attr string
			var ft spec.Type
			if i < len(fieldAttrs) {
				attr = fieldAttrs[i]
			} else {
				attr = fmt.Sprintf("f%d", i)
			}
			if i < len(fieldTys) {
				ft = fieldTys[i]
			}
			var d *spec.Diag
			cur, d = e.emitSeqPat(valExpr+"."+attr, ft, argPat, cur, restores)
			if d != nil {
				return "", d
			}
		}
		return cur, nil
	default:
		return "", spec.NewDiag(spec.ErrTarget, pat.PatSpan(), "unsupported pattern %T in python target", pat)
	}
}

// --- Primitives ---

func (e *pyLibEmitter) emitPrimExpr(x *spec.IRPrim, indent string) (string, bool, *spec.Diag) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		av, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = av
	}
	asStr := func(i int) string {
		if i < len(x.Args) {
			return e.strValueExpr(args[i], exprTypeOf(x.Args[i]))
		}
		return args[i]
	}
	asInt := func(i int) string {
		if i < len(x.Args) {
			return e.intValueExpr(args[i], exprTypeOf(x.Args[i]))
		}
		return args[i]
	}
	emitEq := func(neg bool) string {
		a, b := args[0], args[1]
		lt, rt := exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1])
		if e.isIntBacked(lt) && e.isIntBacked(rt) {
			a, b = e.intValueExpr(a, lt), e.intValueExpr(b, rt)
		} else if e.isRawBytes(lt) || e.isRawBytes(rt) {
			rawTy := &spec.TBytes{Kind: spec.BytesRaw}
			a = e.convertExpr(a, lt, rawTy, indent)
			b = e.convertExpr(b, rt, rawTy, indent)
		}
		if neg {
			return fmt.Sprintf("(%s != %s)", a, b)
		}
		return fmt.Sprintf("(%s == %s)", a, b)
	}
	emitOrd := func(op string) string {
		a, b := args[0], args[1]
		lt, rt := exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1])
		if e.isIntBacked(lt) && e.isIntBacked(rt) {
			a, b = e.intValueExpr(a, lt), e.intValueExpr(b, rt)
		}
		return fmt.Sprintf("(%s %s %s)", a, op, b)
	}

	switch x.Op {
	case "line":
		if len(args) == 1 {
			tmp := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = Line(%s)\n", indent, tmp, asStr(0))
			return tmp, false, nil
		}
	case "parse_line":
		if len(args) == 1 {
			tmp := e.freshTmp()
			if resTy, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok {
				errTy := e.pyType(resTy.Err)
				fmt.Fprintf(&e.body, "%stry:\n%s    %s = Ok(Line(%s))\n%sexcept FariError as _f4_exc:\n", indent, indent, tmp, asStr(0), indent)
				if errTy == "str" {
					fmt.Fprintf(&e.body, "%s    %s = Err(str(_f4_exc))\n", indent, tmp)
				} else {
					fmt.Fprintf(&e.body, "%s    %s = Err(RangeError.OUT_OF_RANGE)\n", indent, tmp)
				}
				return tmp, false, nil
			}
			fmt.Fprintf(&e.body, "%s%s = Line.parse(%s)\n", indent, tmp, asStr(0))
			return tmp, false, nil
		}
	case "+", "add", "checked_add":
		if len(args) == 2 {
			return e.emitCheckedArith(x, asInt(0), asInt(1), "+", "OVERFLOW", "uint64 overflow in "+x.Op, indent), false, nil
		}
	case "-", "sub", "checked_sub":
		if len(args) == 2 {
			return e.emitCheckedArith(x, asInt(0), asInt(1), "-", "UNDERFLOW", "uint64 underflow in "+x.Op, indent), false, nil
		}
	case "*", "mul", "checked_mul":
		if len(args) == 2 {
			return e.emitCheckedArith(x, asInt(0), asInt(1), "*", "OVERFLOW", "uint64 overflow in "+x.Op, indent), false, nil
		}
	case "/", "div", "checked_div":
		if len(args) == 2 {
			av, bv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = %s\n", indent, av, asInt(0), indent, bv, asInt(1))
			if _, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok {
				tmp := e.freshTmp()
				fmt.Fprintf(&e.body, "%s%s = Err(ArithError.DIVIDE_BY_ZERO) if %s == 0 else Ok(%s // %s)\n", indent, tmp, bv, av, bv)
				return tmp, false, nil
			}
			fmt.Fprintf(&e.body, "%sif %s == 0:\n%s    raise FariRuntimeError(\"division by zero\")\n", indent, bv, indent)
			return e.convertExpr(fmt.Sprintf("(%s // %s)", av, bv), spec.NewUInt(), x.Type, indent), false, nil
		}
	case "%", "mod":
		if len(args) == 2 {
			av, bv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = %s\n", indent, av, asInt(0), indent, bv, asInt(1))
			fmt.Fprintf(&e.body, "%sif %s == 0:\n%s    raise FariRuntimeError(\"modulo by zero\")\n", indent, bv, indent)
			return e.convertExpr(fmt.Sprintf("(%s %% %s)", av, bv), spec.NewUInt(), x.Type, indent), false, nil
		}
	case "eq", "==", "same_tokens", "same_receipt", "same_source":
		if len(args) == 2 {
			return emitEq(false), false, nil
		}
	case "neq", "!=":
		if len(args) == 2 {
			return emitEq(true), false, nil
		}
	case "lt", "<":
		if len(args) == 2 {
			return emitOrd("<"), false, nil
		}
	case "lte", "<=":
		if len(args) == 2 {
			return emitOrd("<="), false, nil
		}
	case "gt", ">":
		if len(args) == 2 {
			return emitOrd(">"), false, nil
		}
	case "gte", ">=":
		if len(args) == 2 {
			return emitOrd(">="), false, nil
		}
	case "and", "&&":
		if len(args) == 2 {
			return fmt.Sprintf("(%s and %s)", args[0], args[1]), false, nil
		}
	case "or", "||":
		if len(args) == 2 {
			return fmt.Sprintf("(%s or %s)", args[0], args[1]), false, nil
		}
	case "not", "!":
		if len(args) == 1 {
			return fmt.Sprintf("(not %s)", args[0]), false, nil
		}
	case "contains":
		if len(args) == 2 {
			return fmt.Sprintf("(%s in %s)", asStr(1), asStr(0)), false, nil
		}
	case "contains_question":
		if len(args) == 1 {
			return fmt.Sprintf("(\"?\" in %s)", asStr(0)), false, nil
		}
	case "len":
		if len(args) == 1 {
			if e.isStringBacked(exprTypeOf(x.Args[0])) {
				return fmt.Sprintf("len(%s.encode(\"utf-8\"))", asStr(0)), false, nil
			}
			return fmt.Sprintf("len(%s)", args[0]), false, nil
		}
	case "head":
		if len(args) == 1 {
			sv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n", indent, sv, args[0])
			return fmt.Sprintf("(Some(%s[0]) if len(%s) > 0 else NONE)", sv, sv), false, nil
		}
	case "first_of":
		if len(args) == 1 {
			sv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n%sif len(%s) == 0:\n%s    raise FariRuntimeError(\"first_of on empty sequence\")\n", indent, sv, args[0], indent, sv, indent)
			return fmt.Sprintf("%s[0]", sv), false, nil
		}
	case "at":
		if len(args) == 2 {
			sv, iv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = %s\n%sif %s < 0 or %s >= len(%s):\n%s    raise FariRuntimeError(f\"index {%s} out of bounds (len {len(%s)})\")\n",
				indent, sv, args[0], indent, iv, asInt(1), indent, iv, iv, sv, indent, iv, sv)
			return fmt.Sprintf("%s[%s]", sv, iv), false, nil
		}
	case "get":
		if len(args) == 2 {
			sv, iv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = %s\n", indent, sv, args[0], indent, iv, asInt(1))
			return fmt.Sprintf("(Some(%s[%s]) if 0 <= %s < len(%s) else NONE)", sv, iv, iv, sv), false, nil
		}
	case "append":
		if len(args) == 2 {
			return fmt.Sprintf("(%s + %s)", args[0], args[1]), false, nil
		}
	case "narrow":
		if len(args) >= 1 {
			var elemTy spec.Type
			if o, ok := e.unwrapAlias(x.Type).(*spec.TOption); ok {
				elemTy = o.Elem
			}
			vv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s = %s\n", indent, vv, asInt(0))
			if len(args) >= 3 {
				rv := e.freshTmp()
				fmt.Fprintf(&e.body, "%sif %s < %s or %s > %s:\n%s    %s = NONE\n%selse:\n%s    %s = Some(%s)\n",
					indent, vv, asInt(1), vv, asInt(2), indent, rv, indent, indent, rv, e.convertExpr(vv, spec.NewUInt(), elemTy, indent+"    "))
				return rv, false, nil
			}
			return fmt.Sprintf("Some(%s)", e.convertExpr(vv, spec.NewUInt(), elemTy, indent)), false, nil
		}
	case "fields":
		if len(args) == 1 {
			switch it := e.unwrapAlias(exprTypeOf(x.Args[0])).(type) {
			case *spec.TRecord:
				return fmt.Sprintf("dict(%s)", args[0]), false, nil
			case *spec.TNominal:
				if rd, ok := e.records[it.ID.Name]; ok {
					rv := e.freshTmp()
					fmt.Fprintf(&e.body, "%s%s = %s\n", indent, rv, args[0])
					entries := make([]string, len(rd.Fields))
					for i, f := range rd.Fields {
						entries[i] = fmt.Sprintf("%s: %s.%s", pyQuote(f.Name), rv, pyFieldIdent(f.Name))
					}
					return "{" + strings.Join(entries, ", ") + "}", false, nil
				}
				if it.ID.Name == "Ruling" {
					rv := e.freshTmp()
					fmt.Fprintf(&e.body, "%s%s = %s\n", indent, rv, args[0])
					return fmt.Sprintf("{\"verdict\": %s.verdict, \"reason\": %s.reason, \"recourse\": %s.recourse}", rv, rv, rv), false, nil
				}
			}
		}
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unsupported primitive %q in python target", x.Op)
}

func (e *pyLibEmitter) emitCheckedArith(x *spec.IRPrim, lhs, rhs, op, errVariant, errMsg, indent string) string {
	rv := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s = (%s) %s (%s)\n", indent, rv, lhs, op, rhs)
	if _, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok {
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = Err(ArithError.%s) if (%s < 0 or %s > _F4_U64_MAX) else Ok(%s)\n",
			indent, tmp, errVariant, rv, rv, rv)
		return tmp
	}
	fmt.Fprintf(&e.body, "%sif %s < 0 or %s > _F4_U64_MAX:\n%s    raise FariRuntimeError(%s)\n",
		indent, rv, rv, indent, pyQuote(errMsg))
	return e.convertExpr(rv, spec.NewUInt(), x.Type, indent)
}
