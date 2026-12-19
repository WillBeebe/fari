package codegen

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (e *swiftLibEmitter) refrainSwiftName(name string) string {
	return swiftLibLowerIdent(name)
}

func (e *swiftLibEmitter) paramDecl(a spec.ParamIR) (string, string) {
	ty := e.swiftType(a.Type)
	if a.Name == "" || a.Name == "_" || swiftLibIsPositionalFieldName(a.Name) {
		internal := swiftLibLowerIdent(a.Name)
		return fmt.Sprintf("_ %s: %s", internal, ty), internal
	}
	ident := swiftLibLowerIdent(a.Name)
	return fmt.Sprintf("%s: %s", ident, ty), ident
}

func (e *swiftLibEmitter) bindLocal(fariName string) (string, func()) {
	baseRaw := swiftLibRawLowerIdent(fariName)
	if e.localUsed == nil {
		e.localUsed = make(map[string]int)
	}
	if e.localEnv == nil {
		e.localEnv = make(map[string]string)
	}
	prevName, hadPrev := e.localEnv[fariName]
	count := e.localUsed[baseRaw]
	e.localUsed[baseRaw] = count + 1
	swiftName := swiftLibEscapeIdent(baseRaw)
	if count > 0 {
		swiftName = fmt.Sprintf("%s_%d", baseRaw, count+1)
	}
	e.localEnv[fariName] = swiftName
	return swiftName, func() {
		if hadPrev {
			e.localEnv[fariName] = prevName
		} else {
			delete(e.localEnv, fariName)
		}
	}
}

func (e *swiftLibEmitter) lookupLocal(fariName string) string {
	if e.localEnv != nil {
		if v, ok := e.localEnv[fariName]; ok {
			return v
		}
	}
	return swiftLibLowerIdent(fariName)
}

func (e *swiftLibEmitter) emitRefrain(ref spec.RefrainIR) *spec.Diag {
	defer e.pushTypeParams(ref.Params)()
	prevRet := e.curRet
	e.curRet = ref.Ret
	defer func() { e.curRet = prevRet }()

	prevEnv, prevUsed := e.localEnv, e.localUsed
	e.localEnv = make(map[string]string, len(ref.Args))
	e.localUsed = make(map[string]int, len(ref.Args))
	defer func() {
		e.localEnv, e.localUsed = prevEnv, prevUsed
	}()

	swiftName := e.refrainSwiftName(ref.Name)
	tpDecl := swiftLibTypeParamDecl(ref.Params)
	retTy := e.swiftType(ref.Ret)

	params := make([]string, 0, len(ref.Args))
	paramSwiftNames := make([]string, len(ref.Args))
	for i, a := range ref.Args {
		decl, internal := e.paramDecl(a)
		params = append(params, decl)
		paramSwiftNames[i] = internal
		e.localUsed[swiftLibRawLowerIdent(a.Name)] = 1
		e.localEnv[a.Name] = internal
	}

	vis := "internal"
	if ref.Export || ref.IsDecision {
		vis = "public"
	}
	staticKw := ""
	if e.opt.Namespace != "" {
		staticKw = "static "
	}
	kindWord := "refrain"
	if ref.IsDecision {
		kindWord = "decision"
	}

	fmt.Fprintf(&e.body, "// %s evaluates the Fari 4 %s %q with checked inbound validation.\n%s %sfunc %s%s(%s) throws -> %s {\n",
		swiftName, kindWord, ref.Name, vis, staticKw, swiftName, tpDecl, strings.Join(params, ", "), retTy)
	for i, a := range ref.Args {
		e.emitValidationStmt(paramSwiftNames[i], a.Type, "    ")
	}
	resExpr, exited, d := e.emitExpr(ref.Body, "    ")
	if d != nil {
		return d
	}
	if !exited {
		resExpr = e.convertExpr(resExpr, swiftLibExprTypeOf(ref.Body), ref.Ret, "    ")
		fmt.Fprintf(&e.body, "    return %s\n", resExpr)
	}
	fmt.Fprintf(&e.body, "}\n\n")
	return nil
}

func (e *swiftLibEmitter) uint64ValueExpr(expr string, t spec.Type) string {
	if e.isBoundedQuantityNominal(t) {
		return expr + ".rawValue"
	}
	return expr
}

func (e *swiftLibEmitter) convertExpr(expr string, actualTy, wantTy spec.Type, indent string) string {
	if wantTy == nil || actualTy == nil || swiftLibIsNeverType(actualTy) {
		return expr
	}
	wantSwift := e.swiftType(wantTy)
	actualSwift := e.swiftType(actualTy)
	if wantSwift == actualSwift || wantSwift == "any Sendable" {
		return expr
	}
	if e.swiftType(e.unwrapAlias(actualTy)) == e.swiftType(e.unwrapAlias(wantTy)) {
		return expr
	}
	if e.isUint64Backed(wantTy) && e.isUint64Backed(actualTy) {
		raw := e.uint64ValueExpr(expr, actualTy)
		if e.isBoundedQuantityNominal(wantTy) {
			tmp := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = try %s(%s)\n", indent, tmp, wantSwift, raw)
			return tmp
		}
		return raw
	}
	if e.isRawBytes(wantTy) && e.isStringType(actualTy) {
		return fmt.Sprintf("Data(%s.utf8)", expr)
	}
	if e.isStringType(wantTy) && e.isRawBytes(actualTy) {
		return fmt.Sprintf("String(decoding: %s, as: UTF8.self)", expr)
	}
	outTmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%sguard let %s = (%s as Any) as? %s else {\n%s    throw %s.runtime(\"type refinement mismatch\")\n%s}\n",
		indent, outTmp, expr, wantSwift, indent, e.errorTypeRef(), indent)
	return outTmp
}

func (e *swiftLibEmitter) emitExpr(expr spec.ExprIR, indent string) (string, bool, *spec.Diag) {
	if expr == nil {
		return "FariUnit()", false, nil
	}
	switch x := expr.(type) {
	case *spec.IRConst:
		return e.constToSwift(x, indent), false, nil
	case *spec.IRVar:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRMove:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRCopy:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRDrop:
		return "FariUnit()", false, nil
	case *spec.IRReturn:
		val, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		valTy := swiftLibExprTypeOf(x.Value)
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
	case *spec.IRLet:
		val, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		if x.Name == "" || x.Name == "_" {
			fmt.Fprintf(&e.body, "%s_ = %s\n", indent, val)
			return e.emitExpr(x.Body, indent)
		}
		val = e.convertExpr(val, swiftLibExprTypeOf(x.Value), x.BindTy, indent)
		ln, restore := e.bindLocal(x.Name)
		defer restore()
		if x.BindTy != nil {
			fmt.Fprintf(&e.body, "%slet %s: %s = %s\n%s_ = %s\n", indent, ln, e.swiftType(x.BindTy), val, indent, ln)
		} else {
			fmt.Fprintf(&e.body, "%slet %s = %s\n%s_ = %s\n", indent, ln, val, indent, ln)
		}
		return e.emitExpr(x.Body, indent)
	case *spec.IRSeq:
		last := "FariUnit()"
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
		return e.emitListExpr(x, indent)
	case *spec.IRTuple:
		return e.emitTupleExpr(x, indent)
	case *spec.IRRecord:
		return e.emitRecordExpr(x, indent)
	case *spec.IRCtor:
		return e.emitCtorExpr(x, indent)
	case *spec.IRIf:
		return e.emitIfExpr(x, indent)
	case *spec.IRCase:
		return e.emitCaseExpr(x, indent)
	case *spec.IRPrim:
		return e.emitPrim(x, indent)
	case *spec.IRApply:
		return e.emitApplyExpr(x, indent)
	case *spec.IRCoerce:
		v, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		fromTy := x.From
		if fromTy == nil {
			fromTy = swiftLibExprTypeOf(x.Value)
		}
		return e.convertExpr(v, fromTy, x.To, indent), false, nil
	default:
		return "", false, spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "unsupported expression %T in swift_library target", expr)
	}
}

func (e *swiftLibEmitter) emitListExpr(x *spec.IRList, indent string) (string, bool, *spec.Diag) {
	var elemTy spec.Type
	if sq, ok := e.unwrapAlias(x.Type).(*spec.TSeq); ok {
		elemTy = sq.Elem
	} else if len(x.Elems) > 0 {
		elemTy = swiftLibExprTypeOf(x.Elems[0])
	}
	elemSwift := e.swiftType(elemTy)
	if len(x.Elems) == 0 {
		return fmt.Sprintf("[%s]()", elemSwift), false, nil
	}
	elems := make([]string, len(x.Elems))
	for i, el := range x.Elems {
		ev, exited, d := e.emitExpr(el, indent)
		if d != nil || exited {
			return "", exited, d
		}
		elems[i] = e.convertExpr(ev, swiftLibExprTypeOf(el), elemTy, indent)
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%slet %s: [%s] = [%s]\n", indent, tmp, elemSwift, strings.Join(elems, ", "))
	return tmp, false, nil
}

func (e *swiftLibEmitter) emitTupleExpr(x *spec.IRTuple, indent string) (string, bool, *spec.Diag) {
	if len(x.Elems) == 0 {
		return "FariUnit()", false, nil
	}
	var elemTys []spec.Type
	if tt, ok := e.unwrapAlias(x.Type).(*spec.TTuple); ok && len(tt.Elems) == len(x.Elems) {
		elemTys = tt.Elems
	} else {
		elemTys = make([]spec.Type, len(x.Elems))
		for i, el := range x.Elems {
			elemTys[i] = swiftLibExprTypeOf(el)
		}
	}
	args := make([]string, len(x.Elems))
	for i, el := range x.Elems {
		ev, exited, d := e.emitExpr(el, indent)
		if d != nil || exited {
			return "", exited, d
		}
		ev = e.convertExpr(ev, swiftLibExprTypeOf(el), elemTys[i], indent)
		args[i] = fmt.Sprintf("f%d: %s", i, ev)
	}
	return fmt.Sprintf("%s(%s)", e.swiftType(&spec.TTuple{Elems: elemTys}), strings.Join(args, ", ")), false, nil
}

func (e *swiftLibEmitter) emitIfExpr(x *spec.IRIf, indent string) (string, bool, *spec.Diag) {
	cond, exited, d := e.emitExpr(x.Cond, indent)
	if d != nil || exited {
		return "", exited, d
	}
	cond = e.convertExpr(cond, swiftLibExprTypeOf(x.Cond), &spec.TPrim{Kind: spec.PrimBool}, indent)
	var tv, ev string
	var thenExited, elseExited bool
	var td, ed *spec.Diag
	thenBytes := e.captureBody(func() {
		tv, thenExited, td = e.emitExpr(x.Then, indent+"    ")
	})
	if td != nil {
		return "", false, td
	}
	if thenExited && swiftLibIsUnitType(x.Type) && swiftLibIsPureUnitConst(x.Else) {
		fmt.Fprintf(&e.body, "%sif %s {\n", indent, cond)
		e.body.Write(thenBytes)
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return "FariUnit()", false, nil
	}
	elseBytes := e.captureBody(func() {
		ev, elseExited, ed = e.emitExpr(x.Else, indent+"    ")
	})
	if ed != nil {
		return "", false, ed
	}
	if thenExited && elseExited {
		fmt.Fprintf(&e.body, "%sif %s {\n", indent, cond)
		e.body.Write(thenBytes)
		fmt.Fprintf(&e.body, "%s} else {\n", indent)
		e.body.Write(elseBytes)
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return "", true, nil
	}
	resVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%slet %s: %s\n%sif %s {\n", indent, resVar, e.swiftType(x.Type), indent, cond)
	e.body.Write(thenBytes)
	if !thenExited {
		tv = e.convertExpr(tv, swiftLibExprTypeOf(x.Then), x.Type, indent+"    ")
		fmt.Fprintf(&e.body, "%s    %s = %s\n", indent, resVar, tv)
	}
	fmt.Fprintf(&e.body, "%s} else {\n", indent)
	e.body.Write(elseBytes)
	if !elseExited {
		ev = e.convertExpr(ev, swiftLibExprTypeOf(x.Else), x.Type, indent+"    ")
		fmt.Fprintf(&e.body, "%s    %s = %s\n", indent, resVar, ev)
	}
	fmt.Fprintf(&e.body, "%s}\n", indent)
	return resVar, false, nil
}

func (e *swiftLibEmitter) emitApplyExpr(x *spec.IRApply, indent string) (string, bool, *spec.Diag) {
	if x.Callee != nil {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "indirect closure call not supported in swift_library target")
	}
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		av, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = av
	}
	fnName := e.refrainSwiftName(x.FnName)
	if e.opt.Namespace != "" {
		fnName = "Self." + fnName
	}
	callArgs := make([]string, len(args))
	if callee, ok := e.refrains[x.FnName]; ok {
		sub := swiftLibMakeParamSubst(callee.Params, x.TypeArgs)
		for i := range args {
			argVal := args[i]
			if i < len(callee.Args) {
				wantTy := swiftLibSubstType(callee.Args[i].Type, sub)
				argVal = e.convertExpr(argVal, swiftLibExprTypeOf(x.Args[i]), wantTy, indent)
				pName := callee.Args[i].Name
				if pName != "" && pName != "_" && !swiftLibIsPositionalFieldName(pName) {
					callArgs[i] = fmt.Sprintf("%s: %s", swiftLibLowerIdent(pName), argVal)
					continue
				}
			}
			callArgs[i] = argVal
		}
	} else {
		copy(callArgs, args)
	}
	tmp := e.freshTmp()
	if x.Type != nil {
		fmt.Fprintf(&e.body, "%slet %s: %s = try %s(%s)\n", indent, tmp, e.swiftType(x.Type), fnName, strings.Join(callArgs, ", "))
	} else {
		fmt.Fprintf(&e.body, "%slet %s = try %s(%s)\n", indent, tmp, fnName, strings.Join(callArgs, ", "))
	}
	return tmp, false, nil
}

func (e *swiftLibEmitter) emitFieldExpr(x *spec.IRField, indent string) (string, bool, *spec.Diag) {
	tgt, exited, d := e.emitExpr(x.Target, indent)
	if d != nil || exited {
		return "", exited, d
	}
	if _, isRec := e.unwrapAlias(swiftLibExprTypeOf(x.Target)).(*spec.TRecord); isRec {
		rv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sguard let %s = %s[%s] else {\n%s    throw %s.runtime(%s)\n%s}\n",
			indent, rv, tgt, swiftLibQuoteString(x.Field), indent, e.errorTypeRef(), swiftLibQuoteString("missing record field "+x.Field), indent)
		fieldSwift := e.swiftType(x.Type)
		if fieldSwift == "any Sendable" {
			return rv, false, nil
		}
		vv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sguard let %s = %s as? %s else {\n%s    throw %s.runtime(%s)\n%s}\n",
			indent, vv, rv, fieldSwift, indent, e.errorTypeRef(), swiftLibQuoteString("invalid type for record field "+x.Field), indent)
		return vv, false, nil
	}
	return fmt.Sprintf("%s.%s", tgt, swiftLibLowerIdent(x.Field)), false, nil
}

func (e *swiftLibEmitter) emitRecordExpr(x *spec.IRRecord, indent string) (string, bool, *spec.Diag) {
	if x.Nominal == nil {
		recTy, ok := e.unwrapAlias(x.Type).(*spec.TRecord)
		if !ok {
			return "FariUnit()", false, nil
		}
		if len(x.Fields) == 0 {
			return "[String: any Sendable]()", false, nil
		}
		fieldTypes := make(map[string]spec.Type, len(recTy.Fields))
		for _, f := range recTy.Fields {
			fieldTypes[f.Name] = f.Type
		}
		entries := make([]string, 0, len(x.Fields))
		for _, f := range x.Fields {
			fv, exited, d := e.emitExpr(f.Value, indent)
			if d != nil || exited {
				return "", exited, d
			}
			ft := fieldTypes[f.Name]
			if ft == nil {
				ft = swiftLibExprTypeOf(f.Value)
			}
			fv = e.convertExpr(fv, swiftLibExprTypeOf(f.Value), ft, indent)
			entries = append(entries, fmt.Sprintf("%s: %s", swiftLibQuoteString(f.Name), fv))
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s: [String: any Sendable] = [%s]\n", indent, tmp, strings.Join(entries, ", "))
		return tmp, false, nil
	}

	byName := make(map[string]spec.ExprIR, len(x.Fields))
	for _, f := range x.Fields {
		if f.Name != "" {
			byName[f.Name] = f.Value
		}
	}
	var ordered []spec.ExprIR
	var fieldNames []string
	rd, rdDefined := e.records[x.Nominal.Name]
	if rdDefined && len(byName) == len(rd.Fields) {
		ordered = make([]spec.ExprIR, len(rd.Fields))
		fieldNames = make([]string, len(rd.Fields))
		for i, f := range rd.Fields {
			ordered[i] = byName[f.Name]
			fieldNames[i] = swiftLibLowerIdent(f.Name)
		}
	} else if x.Nominal.Name == "Ruling" && len(byName) == 3 {
		ordered = []spec.ExprIR{byName["verdict"], byName["reason"], byName["recourse"]}
		fieldNames = []string{"verdict", "reason", "recourse"}
	} else {
		ordered = make([]spec.ExprIR, len(x.Fields))
		fieldNames = make([]string, len(x.Fields))
		for i, f := range x.Fields {
			ordered[i] = f.Value
			if rdDefined && i < len(rd.Fields) {
				fieldNames[i] = swiftLibLowerIdent(rd.Fields[i].Name)
			} else {
				fieldNames[i] = swiftLibLowerIdent(f.Name)
			}
		}
	}
	nom, hasNom := e.unwrapAlias(x.Type).(*spec.TNominal)
	var sub map[string]spec.Type
	if rdDefined && hasNom {
		sub = swiftLibMakeParamSubst(rd.Params, nom.Args)
	}
	args := make([]string, len(ordered))
	for i, fv := range ordered {
		v, exited, d := e.emitExpr(fv, indent)
		if d != nil || exited {
			return "", exited, d
		}
		if rdDefined && i < len(rd.Fields) {
			v = e.convertExpr(v, swiftLibExprTypeOf(fv), swiftLibSubstType(rd.Fields[i].Type, sub), indent)
		}
		args[i] = fmt.Sprintf("%s: %s", fieldNames[i], v)
	}

	typeName := swiftLibTypeIdent(x.Nominal.Name)
	if hasNom {
		if rdDefined {
			if nParams := len(swiftLibTypeParamBinders(rd.Params)); nParams > 0 {
				if targs := swiftLibTypeArgsOf(nom); len(targs) >= nParams {
					st := make([]string, nParams)
					for i := 0; i < nParams; i++ {
						st[i] = e.swiftType(targs[i])
					}
					typeName = fmt.Sprintf("%s<%s>", typeName, strings.Join(st, ", "))
				}
			}
		} else if x.Nominal.Name == "Ruling" {
			if targs := swiftLibTypeArgsOf(nom); len(targs) >= 4 {
				typeName = fmt.Sprintf("Ruling<%s, %s, %s, %s>",
					e.swiftType(targs[0]), e.swiftType(targs[1]), e.swiftType(targs[2]), e.swiftType(targs[3]))
			}
		}
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%slet %s = try %s(%s)\n", indent, tmp, typeName, strings.Join(args, ", "))
	return tmp, false, nil
}

func (e *swiftLibEmitter) validatePayload(val string, actualTy, wantTy spec.Type, indent string) string {
	val = e.convertExpr(val, actualTy, wantTy, indent)
	if wantTy != nil && e.needsValidation(wantTy) {
		pv := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s = %s\n", indent, pv, val)
		e.emitValidationStmt(pv, wantTy, indent)
		return pv
	}
	return val
}

func (e *swiftLibEmitter) emitCtorExpr(x *spec.IRCtor, indent string) (string, bool, *spec.Diag) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = v
	}

	if cd, ok := e.choices[x.Choice.Name]; ok {
		typeName := swiftLibTypeIdent(cd.ID.Name)
		if x.Type != nil {
			if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok && nom.ID.Name == cd.ID.Name {
				typeName = e.swiftType(nom)
			}
		}
		caseName := swiftLibLowerIdent(x.Variant)
		if swiftLibIsNullaryChoice(cd) {
			return fmt.Sprintf("%s.%s", typeName, caseName), false, nil
		}
		var vIR *spec.VariantIR
		for i := range cd.Variants {
			if cd.Variants[i].Name == x.Variant {
				vIR = &cd.Variants[i]
				break
			}
		}
		if vIR == nil || len(vIR.Fields) == 0 {
			return fmt.Sprintf("%s.%s", typeName, caseName), false, nil
		}
		var sub map[string]spec.Type
		if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok {
			sub = swiftLibMakeParamSubst(cd.Params, nom.Args)
		}
		callArgs := make([]string, len(args))
		for i := range args {
			argVal := args[i]
			if i < len(vIR.Fields) {
				wantTy := swiftLibSubstType(vIR.Fields[i].Type, sub)
				argVal = e.validatePayload(argVal, swiftLibExprTypeOf(x.Args[i]), wantTy, indent)
				if swiftLibVariantFieldIsPositional(vIR.Fields[i]) {
					callArgs[i] = argVal
				} else {
					callArgs[i] = fmt.Sprintf("%s: %s", swiftLibLowerIdent(vIR.Fields[i].Name), argVal)
				}
			} else {
				callArgs[i] = argVal
			}
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s = %s.%s(%s)\n", indent, tmp, typeName, caseName, strings.Join(callArgs, ", "))
		return tmp, false, nil
	}

	u := e.unwrapAlias(x.Type)
	if optTy, ok := u.(*spec.TOption); ok || x.Choice.Name == "Option" {
		var elemTy spec.Type
		elemSwift := "any Sendable"
		if optTy != nil {
			elemTy = optTy.Elem
			elemSwift = e.swiftType(elemTy)
		}
		switch x.Variant {
		case "None":
			if len(args) != 0 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Option.None expects 0 arguments, got %d", len(args))
			}
			return fmt.Sprintf("Option<%s>.none", elemSwift), false, nil
		case "Some":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Option.Some expects 1 argument, got %d", len(args))
			}
			pv := e.validatePayload(args[0], swiftLibExprTypeOf(x.Args[0]), elemTy, indent)
			return fmt.Sprintf("Option<%s>.some(%s)", elemSwift, pv), false, nil
		}
	}
	if resTy, ok := u.(*spec.TResult); ok || x.Choice.Name == "Result" {
		var okTy, errTy spec.Type
		okSwift, errSwift := "any Sendable", "any Sendable"
		if resTy != nil {
			okTy, errTy = resTy.Ok, resTy.Err
			okSwift, errSwift = e.swiftType(okTy), e.swiftType(errTy)
		}
		switch x.Variant {
		case "Ok":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Result.Ok expects 1 argument, got %d", len(args))
			}
			pv := e.validatePayload(args[0], swiftLibExprTypeOf(x.Args[0]), okTy, indent)
			return fmt.Sprintf("Result<%s, %s>.ok(%s)", okSwift, errSwift, pv), false, nil
		case "Err":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Result.Err expects 1 argument, got %d", len(args))
			}
			pv := e.validatePayload(args[0], swiftLibExprTypeOf(x.Args[0]), errTy, indent)
			return fmt.Sprintf("Result<%s, %s>.err(%s)", okSwift, errSwift, pv), false, nil
		}
	}
	if x.Choice.Name == "Verdict" {
		gS, wS, eS := "any Sendable", "any Sendable", "any Sendable"
		var targs []spec.Type
		if nom, ok := u.(*spec.TNominal); ok {
			targs = swiftLibTypeArgsOf(nom)
			if len(targs) >= 3 {
				gS, wS, eS = e.swiftType(targs[0]), e.swiftType(targs[1]), e.swiftType(targs[2])
			}
		}
		argTy := func(i int) spec.Type {
			if i < len(targs) {
				return targs[i]
			}
			return nil
		}
		switch x.Variant {
		case "Grant":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Grant expects 1 argument, got %d", len(args))
			}
			pv := e.validatePayload(args[0], swiftLibExprTypeOf(x.Args[0]), argTy(0), indent)
			return fmt.Sprintf("Verdict<%s, %s, %s>.grant(%s)", gS, wS, eS, pv), false, nil
		case "Deny":
			if len(args) != 0 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Deny expects 0 arguments, got %d", len(args))
			}
			return fmt.Sprintf("Verdict<%s, %s, %s>.deny", gS, wS, eS), false, nil
		case "Defer":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Defer expects 1 argument, got %d", len(args))
			}
			pv := e.validatePayload(args[0], swiftLibExprTypeOf(x.Args[0]), argTy(1), indent)
			return fmt.Sprintf("Verdict<%s, %s, %s>.`defer`(%s)", gS, wS, eS, pv), false, nil
		case "Escalate":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Escalate expects 1 argument, got %d", len(args))
			}
			pv := e.validatePayload(args[0], swiftLibExprTypeOf(x.Args[0]), argTy(2), indent)
			return fmt.Sprintf("Verdict<%s, %s, %s>.escalate(%s)", gS, wS, eS, pv), false, nil
		}
	}
	if x.Choice.Name == "RangeError" || x.Choice.Name == "ArithError" {
		return fmt.Sprintf("%s.%s", x.Choice.Name, swiftLibLowerIdent(x.Variant)), false, nil
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unknown choice %q in swift_library target", x.Choice.Name)
}

// --- Case / Pattern Matching ---

func (e *swiftLibEmitter) emitCaseExpr(x *spec.IRCase, indent string) (string, bool, *spec.Diag) {
	scVars := make([]string, len(x.Scrutinees))
	scTypes := make([]spec.Type, len(x.Scrutinees))
	for i, s := range x.Scrutinees {
		sv, exited, d := e.emitExpr(s, indent)
		if d != nil || exited {
			return "", exited, d
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s = %s\n", indent, tmp, sv)
		scVars[i] = tmp
		if s != nil {
			scTypes[i] = s.IRType()
		}
	}
	if len(x.Arms) == 0 {
		fmt.Fprintf(&e.body, "%sthrow %s.runtime(\"non-exhaustive match\")\n", indent, e.errorTypeRef())
		return "", true, nil
	}
	if e.canEmitNativeSwitch(x, scTypes) {
		return e.emitNativeSwitch(x, scVars, scTypes, indent)
	}
	return e.emitSequentialCase(x, scVars, scTypes, indent)
}

func (e *swiftLibEmitter) canEmitNativeSwitch(x *spec.IRCase, scTypes []spec.Type) bool {
	if len(x.Scrutinees) == 0 {
		return false
	}
	for _, arm := range x.Arms {
		if arm.Guard != nil || arm.IsRest || len(arm.Patterns) != len(scTypes) {
			return false
		}
		for i, pat := range arm.Patterns {
			if !e.canEmitSwiftPattern(pat, scTypes[i]) {
				return false
			}
		}
	}
	return true
}

func (e *swiftLibEmitter) canEmitSwiftPattern(pat spec.Pattern, valType spec.Type) bool {
	if pat == nil {
		return true
	}
	switch pt := pat.(type) {
	case *spec.WildPat, *spec.VarPat:
		return true
	case *spec.LitPat:
		if e.isBoundedQuantityNominal(valType) {
			return false
		}
		_, ok := swiftLibAstLit(pt.Expr)
		return ok
	case *spec.RangePat:
		if e.isBoundedQuantityNominal(valType) {
			return false
		}
		_, lok := swiftLibAstLit(pt.Low)
		_, hok := swiftLibAstLit(pt.High)
		return lok && hok
	case *spec.CtorPat:
		info, d := e.resolveCtorPat(pt, valType)
		if d != nil {
			return false
		}
		for fi, ap := range pt.Args {
			if !e.canEmitSwiftPattern(ap, info.argTypes[fi]) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (e *swiftLibEmitter) isArmWildcardOnly(arm spec.IRCaseArm) bool {
	if arm.Guard != nil {
		return false
	}
	for _, p := range arm.Patterns {
		switch pt := p.(type) {
		case *spec.WildPat:
		case *spec.VarPat:
			if pt.Name != "" && pt.Name != "_" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (e *swiftLibEmitter) isArmIrrefutable(arm spec.IRCaseArm) bool {
	if arm.Guard != nil {
		return false
	}
	for _, p := range arm.Patterns {
		switch p.(type) {
		case *spec.WildPat, *spec.VarPat:
		default:
			return false
		}
	}
	return true
}

func (e *swiftLibEmitter) renderSwiftPattern(pat spec.Pattern, valType spec.Type, binds *[]string, restores *[]func()) (string, *spec.Diag) {
	if pat == nil {
		return "_", nil
	}
	switch pt := pat.(type) {
	case *spec.WildPat:
		return "_", nil
	case *spec.VarPat:
		if pt.Name == "" || pt.Name == "_" {
			return "_", nil
		}
		bn, restore := e.bindLocal(pt.Name)
		*binds = append(*binds, bn)
		*restores = append(*restores, restore)
		return "let " + bn, nil
	case *spec.LitPat:
		lit, ok := swiftLibAstLit(pt.Expr)
		if !ok {
			return "", spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported literal pattern in swift_library target")
		}
		return lit, nil
	case *spec.RangePat:
		lo, lok := swiftLibAstLit(pt.Low)
		hi, hok := swiftLibAstLit(pt.High)
		if !lok || !hok {
			return "", spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported range pattern in swift_library target")
		}
		return fmt.Sprintf("%s...%s", lo, hi), nil
	case *spec.CtorPat:
		info, d := e.resolveCtorPat(pt, valType)
		if d != nil {
			return "", d
		}
		if len(pt.Args) == 0 {
			return "." + info.swiftCase, nil
		}
		parts := make([]string, len(pt.Args))
		for fi, ap := range pt.Args {
			subPat, d := e.renderSwiftPattern(ap, info.argTypes[fi], binds, restores)
			if d != nil {
				return "", d
			}
			if info.labels[fi] != "" {
				parts[fi] = fmt.Sprintf("%s: %s", info.labels[fi], subPat)
			} else {
				parts[fi] = subPat
			}
		}
		return fmt.Sprintf(".%s(%s)", info.swiftCase, strings.Join(parts, ", ")), nil
	default:
		return "", spec.NewDiag(spec.ErrTarget, pat.PatSpan(), "unsupported pattern %T in swift_library target", pat)
	}
}

func (e *swiftLibEmitter) emitNativeSwitch(x *spec.IRCase, scVars []string, scTypes []spec.Type, indent string) (string, bool, *spec.Diag) {
	resVar := e.freshTmp()
	anyArmValue := false
	allArmsExited := true
	var armDiag *spec.Diag
	exhaustive := e.isSwitchExhaustiveInSwift(x, scTypes)

	armsBytes := e.captureBody(func() {
		for ai, arm := range x.Arms {
			var binds []string
			var restores []func()
			var header string
			if ai == len(x.Arms)-1 && e.isArmWildcardOnly(arm) {
				header = "default:"
			} else {
				parts := make([]string, len(arm.Patterns))
				for i, p := range arm.Patterns {
					sp, d := e.renderSwiftPattern(p, scTypes[i], &binds, &restores)
					if d != nil {
						armDiag = d
						for ri := len(restores) - 1; ri >= 0; ri-- {
							restores[ri]()
						}
						return
					}
					parts[i] = sp
				}
				if len(parts) == 1 {
					header = fmt.Sprintf("case %s:", parts[0])
				} else {
					header = fmt.Sprintf("case (%s):", strings.Join(parts, ", "))
				}
			}

			fmt.Fprintf(&e.body, "%s%s\n", indent, header)
			bodyIndent := indent + "    "
			for _, bn := range binds {
				fmt.Fprintf(&e.body, "%s_ = %s\n", bodyIndent, bn)
			}
			if arm.Body != nil {
				bv, armExited, d := e.emitExpr(arm.Body, bodyIndent)
				for ri := len(restores) - 1; ri >= 0; ri-- {
					restores[ri]()
				}
				if d != nil {
					armDiag = d
					return
				}
				if !armExited {
					allArmsExited = false
					anyArmValue = true
					bv = e.convertExpr(bv, swiftLibExprTypeOf(arm.Body), x.Type, bodyIndent)
					fmt.Fprintf(&e.body, "%s%s = %s\n", bodyIndent, resVar, bv)
				}
			} else {
				for ri := len(restores) - 1; ri >= 0; ri-- {
					restores[ri]()
				}
				allArmsExited = false
				anyArmValue = true
				fmt.Fprintf(&e.body, "%s%s = FariUnit()\n", bodyIndent, resVar)
			}
		}
		if !exhaustive {
			fmt.Fprintf(&e.body, "%sdefault:\n%s    throw %s.runtime(\"non-exhaustive match\")\n", indent, indent, e.errorTypeRef())
		}
	})
	if armDiag != nil {
		return "", false, armDiag
	}

	if anyArmValue {
		fmt.Fprintf(&e.body, "%slet %s: %s\n", indent, resVar, e.swiftType(x.Type))
	}
	if len(scVars) == 1 {
		fmt.Fprintf(&e.body, "%sswitch %s {\n", indent, scVars[0])
	} else {
		fmt.Fprintf(&e.body, "%sswitch (%s) {\n", indent, strings.Join(scVars, ", "))
	}
	e.body.Write(armsBytes)
	fmt.Fprintf(&e.body, "%s}\n", indent)
	if allArmsExited {
		return "", true, nil
	}
	return resVar, false, nil
}

func (e *swiftLibEmitter) emitSequentialCase(x *spec.IRCase, scVars []string, scTypes []spec.Type, indent string) (string, bool, *spec.Diag) {
	resVar := e.freshTmp()
	matchedVar := e.freshTmp()
	anyArmValue := false
	var armDiag *spec.Diag
	armsBytes := e.captureBody(func() {
		for _, arm := range x.Arms {
			fmt.Fprintf(&e.body, "%sif !%s {\n", indent, matchedVar)
			curIndent := indent + "    "
			closes := 0
			var restores []func()
			for i, pat := range arm.Patterns {
				if i >= len(scVars) {
					break
				}
				nextIndent, c, d := e.emitSeqPattern(scVars[i], scTypes[i], pat, curIndent, &restores)
				if d != nil {
					armDiag = d
					for ri := len(restores) - 1; ri >= 0; ri-- {
						restores[ri]()
					}
					return
				}
				curIndent = nextIndent
				closes += c
			}
			guardExited := false
			if arm.Guard != nil {
				gv, exited, d := e.emitExpr(arm.Guard, curIndent)
				if d != nil {
					armDiag = d
					for ri := len(restores) - 1; ri >= 0; ri-- {
						restores[ri]()
					}
					return
				}
				guardExited = exited
				if !guardExited {
					gv = e.convertExpr(gv, swiftLibExprTypeOf(arm.Guard), &spec.TPrim{Kind: spec.PrimBool}, curIndent)
					fmt.Fprintf(&e.body, "%sif %s {\n", curIndent, gv)
					curIndent += "    "
					closes++
				}
			}
			if !guardExited {
				if arm.Body != nil {
					bv, armExited, d := e.emitExpr(arm.Body, curIndent)
					if d != nil {
						armDiag = d
						for ri := len(restores) - 1; ri >= 0; ri-- {
							restores[ri]()
						}
						return
					}
					if !armExited && !arm.IsRest {
						anyArmValue = true
						bv = e.convertExpr(bv, swiftLibExprTypeOf(arm.Body), x.Type, curIndent)
						fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = true\n", curIndent, resVar, bv, curIndent, matchedVar)
					}
				} else if !arm.IsRest {
					fmt.Fprintf(&e.body, "%s%s = true\n", curIndent, matchedVar)
				}
			}
			for ri := len(restores) - 1; ri >= 0; ri-- {
				restores[ri]()
			}
			for c := closes; c > 0; c-- {
				fmt.Fprintf(&e.body, "%s}\n", indent+strings.Repeat("    ", c))
			}
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	})
	if armDiag != nil {
		return "", false, armDiag
	}
	if anyArmValue {
		fmt.Fprintf(&e.body, "%svar %s: %s? = nil\n", indent, resVar, e.swiftType(x.Type))
	}
	fmt.Fprintf(&e.body, "%svar %s = false\n", indent, matchedVar)
	e.body.Write(armsBytes)
	fmt.Fprintf(&e.body, "%sif !%s {\n%s    throw %s.runtime(\"non-exhaustive match\")\n%s}\n",
		indent, matchedVar, indent, e.errorTypeRef(), indent)
	if !anyArmValue {
		return "FariUnit()", false, nil
	}
	outTmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%sguard let %s = %s else {\n%s    throw %s.runtime(\"non-exhaustive match\")\n%s}\n",
		indent, outTmp, resVar, indent, e.errorTypeRef(), indent)
	return outTmp, false, nil
}

func (e *swiftLibEmitter) emitSeqPattern(valExpr string, valType spec.Type, pat spec.Pattern, indent string, restores *[]func()) (string, int, *spec.Diag) {
	if pat == nil {
		return indent, 0, nil
	}
	switch pt := pat.(type) {
	case *spec.WildPat:
		return indent, 0, nil
	case *spec.VarPat:
		if pt.Name != "" && pt.Name != "_" {
			vn, restore := e.bindLocal(pt.Name)
			*restores = append(*restores, restore)
			fmt.Fprintf(&e.body, "%slet %s = %s\n%s_ = %s\n", indent, vn, valExpr, indent, vn)
		}
		return indent, 0, nil
	case *spec.LitPat:
		lit, ok := swiftLibAstLit(pt.Expr)
		if !ok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported literal pattern in swift_library target")
		}
		fmt.Fprintf(&e.body, "%sif %s == %s {\n", indent, e.uint64ValueExpr(valExpr, valType), lit)
		return indent + "    ", 1, nil
	case *spec.RangePat:
		lo, lok := swiftLibAstLit(pt.Low)
		hi, hok := swiftLibAstLit(pt.High)
		if !lok || !hok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported range pattern in swift_library target")
		}
		lhs := e.uint64ValueExpr(valExpr, valType)
		fmt.Fprintf(&e.body, "%sif %s >= %s && %s <= %s {\n", indent, lhs, lo, lhs, hi)
		return indent + "    ", 1, nil
	case *spec.ContainsPat:
		phrases, ok := e.mod.Phrases[pt.SetName]
		if !ok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unknown phrase set %q in swift_library target", pt.SetName)
		}
		if len(phrases) == 0 {
			fmt.Fprintf(&e.body, "%sif false {\n", indent)
			return indent + "    ", 1, nil
		}
		strExpr := valExpr
		if nom, ok := e.unwrapAlias(valType).(*spec.TNominal); ok && nom.ID.Name == "Line" {
			strExpr = valExpr + ".rawValue"
		}
		conds := make([]string, len(phrases))
		for i, ph := range phrases {
			conds[i] = fmt.Sprintf("%s.contains(%s)", strExpr, swiftLibQuoteString(ph))
		}
		fmt.Fprintf(&e.body, "%sif %s {\n", indent, strings.Join(conds, " || "))
		return indent + "    ", 1, nil
	case *spec.TuplePat:
		tt, ok := e.unwrapAlias(valType).(*spec.TTuple)
		if !ok || len(tt.Elems) != len(pt.Elems) {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "tuple pattern arity mismatch in swift_library target")
		}
		cur := indent
		closes := 0
		for i, sub := range pt.Elems {
			next, c, d := e.emitSeqPattern(fmt.Sprintf("%s.f%d", valExpr, i), tt.Elems[i], sub, cur, restores)
			if d != nil {
				return "", 0, d
			}
			cur = next
			closes += c
		}
		return cur, closes, nil
	case *spec.CtorPat:
		info, d := e.resolveCtorPat(pt, valType)
		if d != nil {
			return "", 0, d
		}
		if info.nullary {
			fmt.Fprintf(&e.body, "%sif %s == .%s {\n", indent, valExpr, info.swiftCase)
			return indent + "    ", 1, nil
		}
		if len(pt.Args) == 0 {
			fmt.Fprintf(&e.body, "%sif case .%s = %s {\n", indent, info.swiftCase, valExpr)
			return indent + "    ", 1, nil
		}
		tmps := make([]string, len(pt.Args))
		patParts := make([]string, len(pt.Args))
		for fi := range pt.Args {
			tmps[fi] = e.freshTmp()
			if info.labels[fi] != "" {
				patParts[fi] = fmt.Sprintf("%s: let %s", info.labels[fi], tmps[fi])
			} else {
				patParts[fi] = "let " + tmps[fi]
			}
		}
		fmt.Fprintf(&e.body, "%sif case .%s(%s) = %s {\n", indent, info.swiftCase, strings.Join(patParts, ", "), valExpr)
		cur := indent + "    "
		closes := 1
		for fi, argPat := range pt.Args {
			fmt.Fprintf(&e.body, "%s_ = %s\n", cur, tmps[fi])
			next, c, d := e.emitSeqPattern(tmps[fi], info.argTypes[fi], argPat, cur, restores)
			if d != nil {
				return "", 0, d
			}
			cur = next
			closes += c
		}
		return cur, closes, nil
	default:
		return "", 0, spec.NewDiag(spec.ErrTarget, pat.PatSpan(), "unsupported pattern %T in swift_library target", pat)
	}
}

// --- Primitives & Literals ---

func (e *swiftLibEmitter) optionElemType(optTy, seqTy spec.Type) spec.Type {
	if optTy != nil {
		if o, ok := e.unwrapAlias(optTy).(*spec.TOption); ok && o.Elem != nil {
			return o.Elem
		}
	}
	if seqTy != nil {
		if sq, ok := e.unwrapAlias(seqTy).(*spec.TSeq); ok && sq.Elem != nil {
			return sq.Elem
		}
	}
	return nil
}

func (e *swiftLibEmitter) seqElemType(types ...spec.Type) spec.Type {
	for _, t := range types {
		if t == nil {
			continue
		}
		if sq, ok := e.unwrapAlias(t).(*spec.TSeq); ok && sq.Elem != nil {
			return sq.Elem
		}
	}
	return nil
}

func (e *swiftLibEmitter) emitEq(a, b string, lt, rt spec.Type, neg bool, indent string) string {
	if e.isUint64Backed(lt) && e.isUint64Backed(rt) && e.swiftType(lt) != e.swiftType(rt) {
		a = e.uint64ValueExpr(a, lt)
		b = e.uint64ValueExpr(b, rt)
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

func (e *swiftLibEmitter) emitOrd(op, a, b string, lt, rt spec.Type) string {
	if e.isUint64Backed(lt) && e.isUint64Backed(rt) && e.swiftType(lt) != e.swiftType(rt) {
		a = e.uint64ValueExpr(a, lt)
		b = e.uint64ValueExpr(b, rt)
	}
	return fmt.Sprintf("(%s %s %s)", a, op, b)
}

func (e *swiftLibEmitter) emitOverflowArith(x *spec.IRPrim, lhs, rhs, methodCall, errCase, errMsg, indent string) string {
	ov := e.freshTmp()
	fmt.Fprintf(&e.body, "%slet %s = %s.%s(%s)\n", indent, ov, lhs, methodCall, rhs)
	if resTy, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok {
		okSwift, errSwift := e.swiftType(resTy.Ok), e.swiftType(resTy.Err)
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s: Result<%s, %s> = %s.overflow ? .err(.%s) : .ok(%s.partialValue)\n",
			indent, tmp, okSwift, errSwift, ov, errCase, ov)
		return tmp
	}
	fmt.Fprintf(&e.body, "%sif %s.overflow {\n%s    throw %s.runtime(%s)\n%s}\n",
		indent, ov, indent, e.errorTypeRef(), swiftLibQuoteString(errMsg), indent)
	return e.convertExpr(ov+".partialValue", spec.NewUInt(), x.Type, indent)
}

func (e *swiftLibEmitter) emitPrim(x *spec.IRPrim, indent string) (string, bool, *spec.Diag) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = v
	}
	asStr := func(i int) string {
		if i < len(x.Args) && x.Args[i] != nil {
			if nom, ok := e.unwrapAlias(x.Args[i].IRType()).(*spec.TNominal); ok && nom.ID.Name == "Line" {
				return args[i] + ".rawValue"
			}
		}
		return args[i]
	}
	asU64 := func(i int) string {
		if i < len(x.Args) {
			return e.uint64ValueExpr(args[i], swiftLibExprTypeOf(x.Args[i]))
		}
		return args[i]
	}

	switch x.Op {
	case "line":
		if len(args) == 1 {
			tmp := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = try Line(%s)\n", indent, tmp, args[0])
			return tmp, false, nil
		}
	case "parse_line":
		if len(args) == 1 {
			if resTy, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok {
				errSwift := e.swiftType(resTy.Err)
				tmp := e.freshTmp()
				fmt.Fprintf(&e.body, "%slet %s: Result<Line, %s>\n%sdo {\n%s    %s = .ok(try Line(%s))\n%s} catch {\n",
					indent, tmp, errSwift, indent, indent, tmp, args[0], indent)
				if errSwift == "String" {
					fmt.Fprintf(&e.body, "%s    %s = .err(String(describing: error))\n%s}\n", indent, tmp, indent)
				} else {
					fmt.Fprintf(&e.body, "%s    %s = .err(.outOfRange)\n%s}\n", indent, tmp, indent)
				}
				return tmp, false, nil
			}
			tmp := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = try Line.parse(%s)\n", indent, tmp, args[0])
			return tmp, false, nil
		}
	case "+", "add", "checked_add":
		if len(args) == 2 {
			return e.emitOverflowArith(x, asU64(0), asU64(1), "addingReportingOverflow", "overflow", "uint64 overflow in "+x.Op, indent), false, nil
		}
	case "-", "sub", "checked_sub":
		if len(args) == 2 {
			return e.emitOverflowArith(x, asU64(0), asU64(1), "subtractingReportingOverflow", "underflow", "uint64 underflow in "+x.Op, indent), false, nil
		}
	case "*", "mul", "checked_mul":
		if len(args) == 2 {
			return e.emitOverflowArith(x, asU64(0), "by: "+asU64(1), "multipliedReportingOverflow", "overflow", "uint64 overflow in "+x.Op, indent), false, nil
		}
	case "/", "div", "checked_div":
		if len(args) == 2 {
			bv := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s: UInt64 = %s\n", indent, bv, asU64(1))
			if resTy, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok {
				tmp := e.freshTmp()
				fmt.Fprintf(&e.body, "%slet %s: Result<%s, %s> = (%s == 0) ? .err(.divideByZero) : .ok(%s / %s)\n",
					indent, tmp, e.swiftType(resTy.Ok), e.swiftType(resTy.Err), bv, asU64(0), bv)
				return tmp, false, nil
			}
			fmt.Fprintf(&e.body, "%sif %s == 0 {\n%s    throw %s.runtime(\"division by zero\")\n%s}\n",
				indent, bv, indent, e.errorTypeRef(), indent)
			return e.convertExpr(fmt.Sprintf("(%s / %s)", asU64(0), bv), spec.NewUInt(), x.Type, indent), false, nil
		}
	case "%", "mod":
		if len(args) == 2 {
			bv := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s: UInt64 = %s\n%sif %s == 0 {\n%s    throw %s.runtime(\"modulo by zero\")\n%s}\n",
				indent, bv, asU64(1), indent, bv, indent, e.errorTypeRef(), indent)
			return e.convertExpr(fmt.Sprintf("(%s %% %s)", asU64(0), bv), spec.NewUInt(), x.Type, indent), false, nil
		}
	case "eq", "==", "same_tokens", "same_receipt", "same_source":
		if len(args) == 2 {
			return e.emitEq(args[0], args[1], swiftLibExprTypeOf(x.Args[0]), swiftLibExprTypeOf(x.Args[1]), false, indent), false, nil
		}
	case "neq", "!=":
		if len(args) == 2 {
			return e.emitEq(args[0], args[1], swiftLibExprTypeOf(x.Args[0]), swiftLibExprTypeOf(x.Args[1]), true, indent), false, nil
		}
	case "lt", "<":
		if len(args) == 2 {
			return e.emitOrd("<", args[0], args[1], swiftLibExprTypeOf(x.Args[0]), swiftLibExprTypeOf(x.Args[1])), false, nil
		}
	case "lte", "<=":
		if len(args) == 2 {
			return e.emitOrd("<=", args[0], args[1], swiftLibExprTypeOf(x.Args[0]), swiftLibExprTypeOf(x.Args[1])), false, nil
		}
	case "gt", ">":
		if len(args) == 2 {
			return e.emitOrd(">", args[0], args[1], swiftLibExprTypeOf(x.Args[0]), swiftLibExprTypeOf(x.Args[1])), false, nil
		}
	case "gte", ">=":
		if len(args) == 2 {
			return e.emitOrd(">=", args[0], args[1], swiftLibExprTypeOf(x.Args[0]), swiftLibExprTypeOf(x.Args[1])), false, nil
		}
	case "and", "&&":
		if len(args) == 2 {
			return fmt.Sprintf("(%s && %s)", args[0], args[1]), false, nil
		}
	case "or", "||":
		if len(args) == 2 {
			return fmt.Sprintf("(%s || %s)", args[0], args[1]), false, nil
		}
	case "not", "!":
		if len(args) == 1 {
			return fmt.Sprintf("(!%s)", args[0]), false, nil
		}
	case "contains":
		if len(args) == 2 {
			return fmt.Sprintf("%s.contains(%s)", asStr(0), asStr(1)), false, nil
		}
	case "contains_question":
		if len(args) == 1 {
			return fmt.Sprintf("%s.contains(\"?\")", asStr(0)), false, nil
		}
	case "len":
		if len(args) == 1 {
			argTy := swiftLibExprTypeOf(x.Args[0])
			if e.isStringType(argTy) {
				return fmt.Sprintf("UInt64(%s.utf8.count)", asStr(0)), false, nil
			}
			if nom, ok := e.unwrapAlias(argTy).(*spec.TNominal); ok && nom.ID.Name == "Line" {
				return fmt.Sprintf("UInt64(%s.rawValue.utf8.count)", args[0]), false, nil
			}
			return fmt.Sprintf("UInt64(%s.count)", args[0]), false, nil
		}
	case "head":
		if len(args) == 1 {
			elemTy := e.optionElemType(x.Type, swiftLibExprTypeOf(x.Args[0]))
			sv, rv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = %s\n%slet %s: Option<%s> = %s.first.map { .some($0) } ?? .none\n",
				indent, sv, args[0], indent, rv, e.swiftType(elemTy), sv)
			return rv, false, nil
		}
	case "first_of":
		if len(args) == 1 {
			sv, ev := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = %s\n%sguard let %s = %s.first else {\n%s    throw %s.runtime(\"first_of on empty sequence\")\n%s}\n",
				indent, sv, args[0], indent, ev, sv, indent, e.errorTypeRef(), indent)
			return ev, false, nil
		}
	case "at":
		if len(args) == 2 {
			sv, iv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = %s\n%slet %s: UInt64 = %s\n%sif %s >= UInt64(%s.count) {\n%s    throw %s.runtime(\"index \\(%s) out of bounds (len \\(%s.count))\")\n%s}\n",
				indent, sv, args[0], indent, iv, asU64(1), indent, iv, sv, indent, e.errorTypeRef(), iv, sv, indent)
			return fmt.Sprintf("%s[Int(%s)]", sv, iv), false, nil
		}
	case "get":
		if len(args) == 2 {
			elemTy := e.optionElemType(x.Type, swiftLibExprTypeOf(x.Args[0]))
			sv, iv, rv := e.freshTmp(), e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = %s\n%slet %s: UInt64 = %s\n%slet %s: Option<%s> = (%s < UInt64(%s.count)) ? .some(%s[Int(%s)]) : .none\n",
				indent, sv, args[0], indent, iv, asU64(1), indent, rv, e.swiftType(elemTy), iv, sv, sv, iv)
			return rv, false, nil
		}
	case "append":
		if len(args) == 2 {
			elemTy := e.seqElemType(x.Type, swiftLibExprTypeOf(x.Args[0]), swiftLibExprTypeOf(x.Args[1]))
			wantSeq := &spec.TSeq{Elem: elemTy}
			aExpr := e.convertExpr(args[0], swiftLibExprTypeOf(x.Args[0]), wantSeq, indent)
			bExpr := e.convertExpr(args[1], swiftLibExprTypeOf(x.Args[1]), wantSeq, indent)
			ov := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s: [%s] = %s + %s\n", indent, ov, e.swiftType(elemTy), aExpr, bExpr)
			return ov, false, nil
		}
	case "narrow":
		if len(args) >= 1 {
			elemTy := e.optionElemType(x.Type, nil)
			elemSwift := "UInt64"
			if elemTy != nil {
				elemSwift = e.swiftType(elemTy)
			}
			vv := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s: UInt64 = %s\n", indent, vv, asU64(0))
			if len(args) >= 3 {
				rv := e.freshTmp()
				fmt.Fprintf(&e.body, "%slet %s: Option<%s>\n%sif %s < %s || %s > %s {\n%s    %s = .none\n%s} else {\n",
					indent, rv, elemSwift, indent, vv, asU64(1), vv, asU64(2), indent, rv, indent)
				wrapped := e.convertExpr(vv, spec.NewUInt(), elemTy, indent+"    ")
				fmt.Fprintf(&e.body, "%s    %s = .some(%s)\n%s}\n", indent, rv, wrapped, indent)
				return rv, false, nil
			}
			wrapped := e.convertExpr(vv, spec.NewUInt(), elemTy, indent)
			return fmt.Sprintf("Option<%s>.some(%s)", elemSwift, wrapped), false, nil
		}
	case "fields":
		if len(args) == 1 {
			switch it := e.unwrapAlias(swiftLibExprTypeOf(x.Args[0])).(type) {
			case *spec.TRecord:
				return args[0], false, nil
			case *spec.TNominal:
				if rd, ok := e.records[it.ID.Name]; ok {
					if len(rd.Fields) == 0 {
						return "[String: any Sendable]()", false, nil
					}
					rv, tmp := e.freshTmp(), e.freshTmp()
					fmt.Fprintf(&e.body, "%slet %s = %s\n", indent, rv, args[0])
					entries := make([]string, len(rd.Fields))
					for i, f := range rd.Fields {
						entries[i] = fmt.Sprintf("%s: %s.%s", swiftLibQuoteString(f.Name), rv, swiftLibLowerIdent(f.Name))
					}
					fmt.Fprintf(&e.body, "%slet %s: [String: any Sendable] = [%s]\n", indent, tmp, strings.Join(entries, ", "))
					return tmp, false, nil
				}
				if it.ID.Name == "Ruling" {
					rv, tmp := e.freshTmp(), e.freshTmp()
					fmt.Fprintf(&e.body, "%slet %s = %s\n%slet %s: [String: any Sendable] = [\"verdict\": %s.verdict, \"reason\": %s.reason, \"recourse\": %s.recourse]\n",
						indent, rv, args[0], indent, tmp, rv, rv, rv)
					return tmp, false, nil
				}
			}
		}
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unsupported primitive %q in swift_library target", x.Op)
}

func swiftLibAstLit(expr spec.Expr) (string, bool) {
	switch lit := expr.(type) {
	case *spec.BoolLitExpr:
		return strconv.FormatBool(lit.Value), true
	case *spec.IntLitExpr:
		return lit.Raw, true
	case *spec.StringLitExpr:
		return swiftLibQuoteString(lit.Value), true
	default:
		return "", false
	}
}

func (e *swiftLibEmitter) constToSwift(c *spec.IRConst, indent string) string {
	switch c.Kind {
	case spec.ConstUnit:
		return "FariUnit()"
	case spec.ConstBool:
		return strconv.FormatBool(c.Bool)
	case spec.ConstInt:
		if e.isBoundedQuantityNominal(c.Type) {
			tmp := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = try %s(%d)\n", indent, tmp, e.swiftType(c.Type), c.Uint)
			return tmp
		}
		if p, ok := e.unwrapAlias(c.Type).(*spec.TPrim); ok {
			if p.Kind == spec.PrimToken {
				return fmt.Sprintf("UInt16(%d)", c.Uint)
			}
			if p.Kind == spec.PrimGlyph {
				return fmt.Sprintf("UInt8(%d)", c.Uint)
			}
		}
		return fmt.Sprintf("UInt64(%d)", c.Uint)
	case spec.ConstString:
		return swiftLibQuoteString(c.Str)
	case spec.ConstBytes:
		if len(c.Bytes) == 0 {
			return "Data()"
		}
		bs := make([]string, len(c.Bytes))
		for i, b := range c.Bytes {
			bs[i] = fmt.Sprintf("0x%02x", b)
		}
		return fmt.Sprintf("Data([%s])", strings.Join(bs, ", "))
	default:
		return "FariUnit()"
	}
}
