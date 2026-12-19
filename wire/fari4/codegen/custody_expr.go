package codegen

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (e *custodyEmitter) natExprToGo(ne spec.NatExpr, span spec.Span) (string, *spec.Diag) {
	if c, ok := ne.IsConst(); ok {
		if c.Sign() < 0 || !c.IsUint64() {
			return "", spec.NewDiag(spec.ErrBound, span, "static Nat %s out of uint64 range", ne)
		}
		return strconv.FormatUint(c.Uint64(), 10), nil
	}
	var terms []string
	if ne.Const != nil && ne.Const.Sign() != 0 {
		if ne.Const.Sign() < 0 || !ne.Const.IsUint64() {
			return "", spec.NewDiag(spec.ErrBound, span, "static Nat constant %s out of uint64 range", ne)
		}
		terms = append(terms, strconv.FormatUint(ne.Const.Uint64(), 10))
	}
	for _, term := range ne.Terms {
		coeff := term.Coeff
		if coeff == nil || coeff.Sign() == 0 {
			continue
		}
		goVar, ok := e.natParams[term.Var]
		if !ok {
			return "", spec.NewDiag(spec.ErrTarget, span, "unresolved static Nat parameter %q in go_custody codegen", term.Var)
		}
		if coeff.Cmp(big.NewInt(1)) == 0 {
			terms = append(terms, goVar)
		} else if coeff.Sign() > 0 && coeff.IsUint64() {
			terms = append(terms, fmt.Sprintf("(%d * %s)", coeff.Uint64(), goVar))
		} else {
			return "", spec.NewDiag(spec.ErrBound, span, "unsupported coefficient %s in static Nat %s", coeff, ne)
		}
	}
	if len(terms) == 0 {
		return "0", nil
	}
	if len(terms) == 1 {
		return terms[0], nil
	}
	return "(" + strings.Join(terms, " + ") + ")", nil
}

func (e *custodyEmitter) emitExpr(expr spec.ExprIR, indent, zeroRet string) (string, bool, *spec.Diag) {
	if expr == nil {
		return "struct{}{}", false, nil
	}
	switch x := expr.(type) {
	case *spec.IRConst:
		return e.constToGo(x), false, nil
	case *spec.IRVar:
		return e.localIdent(x.Name), false, nil
	case *spec.IRMove:
		return e.localIdent(x.Name), false, nil
	case *spec.IRCopy:
		return e.copyExpr(e.localIdent(x.Name), x.Type), false, nil
	case *spec.IRDrop:
		return "struct{}{}", false, nil
	case *spec.IRReturn:
		val, exited, d := e.emitExpr(x.Value, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		retTy := e.curRet
		if retTy == nil {
			retTy = exprTypeOf(x.Value)
		}
		val = e.convertExpr(val, exprTypeOf(x.Value), retTy, indent, zeroRet)
		fmt.Fprintf(&e.body, "%sreturn %s, nil\n", indent, e.copyExpr(val, retTy))
		return "", true, nil
	case *spec.IRFail:
		code := x.Code
		if code == "" {
			code = "custody_error"
		}
		fmt.Fprintf(&e.body, "%sreturn %s, errors.New(%q)\n", indent, zeroRet, "custody fail: "+code)
		return "", true, nil
	case *spec.IRLet:
		val, exited, d := e.emitExpr(x.Value, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		if x.Name == "" || x.Name == "_" {
			fmt.Fprintf(&e.body, "%s_ = %s\n", indent, val)
		} else {
			val = e.convertExpr(val, exprTypeOf(x.Value), x.BindTy, indent, zeroRet)
			ln := e.localIdent(x.Name)
			fmt.Fprintf(&e.body, "%s%s := %s\n%s_ = %s\n", indent, ln, val, indent, ln)
		}
		return e.emitExpr(x.Body, indent, zeroRet)
	case *spec.IRSeq:
		last := "struct{}{}"
		for _, s := range x.Steps {
			v, exited, d := e.emitExpr(s, indent, zeroRet)
			if d != nil || exited {
				return "", exited, d
			}
			last = v
		}
		return last, false, nil
	case *spec.IRField:
		tgt, exited, d := e.emitExpr(x.Target, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		return fmt.Sprintf("%s.%s", tgt, lowerIdent(x.Field)), false, nil
	case *spec.IRList:
		var elemTy spec.Type
		if sq, ok := e.unwrapAlias(x.Type).(*spec.TSeq); ok {
			elemTy = sq.Elem
		} else if len(x.Elems) > 0 {
			elemTy = exprTypeOf(x.Elems[0])
		}
		elemGo := e.goType(elemTy)
		if len(x.Elems) == 0 {
			return fmt.Sprintf("[]%s{}", elemGo), false, nil
		}
		elems := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			ev, exited, d := e.emitExpr(el, indent, zeroRet)
			if d != nil || exited {
				return "", exited, d
			}
			elems[i] = e.convertExpr(ev, exprTypeOf(el), elemTy, indent, zeroRet)
		}
		return fmt.Sprintf("[]%s{%s}", elemGo, strings.Join(elems, ", ")), false, nil
	case *spec.IRTuple:
		if len(x.Elems) == 0 {
			return "struct{}{}", false, nil
		}
		var elemTys []spec.Type
		if tt, ok := e.unwrapAlias(x.Type).(*spec.TTuple); ok && len(tt.Elems) == len(x.Elems) {
			elemTys = tt.Elems
		} else {
			elemTys = make([]spec.Type, len(x.Elems))
			for i, el := range x.Elems {
				elemTys[i] = exprTypeOf(el)
			}
		}
		fields := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			ev, exited, d := e.emitExpr(el, indent, zeroRet)
			if d != nil || exited {
				return "", exited, d
			}
			fields[i] = fmt.Sprintf("F%d: %s", i, e.convertExpr(ev, exprTypeOf(el), elemTys[i], indent, zeroRet))
		}
		return fmt.Sprintf("%s{%s}", e.goType(&spec.TTuple{Elems: elemTys}), strings.Join(fields, ", ")), false, nil
	case *spec.IRRecord:
		return e.emitRecordExpr(x, indent, zeroRet)
	case *spec.IRCtor:
		return e.emitCtorExpr(x, indent, zeroRet)
	case *spec.IRIf:
		return e.emitIfExpr(x, indent, zeroRet)
	case *spec.IRCase:
		return e.emitCaseExpr(x, indent, zeroRet)
	case *spec.IRPrim:
		return e.emitPrimExpr(x, indent, zeroRet)
	case *spec.IRApply:
		return e.emitApplyExpr(x, indent, zeroRet)
	case *spec.IRCoerce:
		v, exited, d := e.emitExpr(x.Value, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		fromTy := x.From
		if fromTy == nil {
			fromTy = exprTypeOf(x.Value)
		}
		return e.convertExpr(v, fromTy, x.To, indent, zeroRet), false, nil
	default:
		return "", false, spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "unsupported expression %T in go_custody target", expr)
	}
}

func (e *custodyEmitter) emitIfExpr(x *spec.IRIf, indent, zeroRet string) (string, bool, *spec.Diag) {
	cond, exited, d := e.emitExpr(x.Cond, indent, zeroRet)
	if d != nil || exited {
		return "", exited, d
	}
	var tv, ev string
	var thenExited, elseExited bool
	var td, ed *spec.Diag
	thenBytes := e.captureBody(func() {
		tv, thenExited, td = e.emitExpr(x.Then, indent+"\t", zeroRet)
	})
	if td != nil {
		return "", false, td
	}
	if thenExited && isUnitType(x.Type) && isPureUnitConst(x.Else) {
		fmt.Fprintf(&e.body, "%sif %s {\n", indent, cond)
		e.body.Write(thenBytes)
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return "struct{}{}", false, nil
	}
	elseBytes := e.captureBody(func() {
		ev, elseExited, ed = e.emitExpr(x.Else, indent+"\t", zeroRet)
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
	fmt.Fprintf(&e.body, "%svar %s %s\n%sif %s {\n", indent, resVar, e.goType(x.Type), indent, cond)
	e.body.Write(thenBytes)
	if !thenExited {
		fmt.Fprintf(&e.body, "%s\t%s = %s\n", indent, resVar, e.convertExpr(tv, exprTypeOf(x.Then), x.Type, indent+"\t", zeroRet))
	}
	fmt.Fprintf(&e.body, "%s} else {\n", indent)
	e.body.Write(elseBytes)
	if !elseExited {
		fmt.Fprintf(&e.body, "%s\t%s = %s\n", indent, resVar, e.convertExpr(ev, exprTypeOf(x.Else), x.Type, indent+"\t", zeroRet))
	}
	fmt.Fprintf(&e.body, "%s}\n", indent)
	return resVar, false, nil
}

func (e *custodyEmitter) emitApplyExpr(x *spec.IRApply, indent, zeroRet string) (string, bool, *spec.Diag) {
	if x.Callee != nil {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "indirect closure call not supported in go_custody target")
	}
	callee, ok := e.refrains[x.FnName]
	if !ok {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unknown refrain %q in go_custody target", x.FnName)
	}
	var callArgs []string
	hasTypeParams := len(typeParamBinders(callee.Params)) > 0
	if hasTypeParams {
		callArgs = append(callArgs, "d")
	}
	for i, b := range callee.Params {
		if b.Kind.Tag == spec.KindNat {
			if i >= len(x.TypeArgs) {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "missing static Nat argument %q in call to %s", b.Name, x.FnName)
			}
			ng, d := e.natExprToGo(x.TypeArgs[i].Nat, x.Span)
			if d != nil {
				return "", false, d
			}
			callArgs = append(callArgs, ng)
		}
	}
	sub := makeParamSubst(callee.Params, x.TypeArgs)
	for i, a := range x.Args {
		av, exited, d := e.emitExpr(a, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		if i < len(callee.Args) {
			av = e.convertExpr(av, exprTypeOf(a), substType(callee.Args[i].Type, sub), indent, zeroRet)
		}
		callArgs = append(callArgs, av)
	}

	fnName := e.refrainMethodName(callee)
	tmp := e.freshTmp()
	if hasTypeParams {
		fnName = e.refrainGenericFuncName(callee)
		var gt []string
		for _, ta := range x.TypeArgs {
			if isGoTypeKind(ta.Kind) {
				gt = append(gt, e.goType(ta.Type))
			}
		}
		fmt.Fprintf(&e.body, "%s%s, err := %s[%s](%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, tmp, fnName, strings.Join(gt, ", "), strings.Join(callArgs, ", "), indent, indent, zeroRet, indent)
	} else {
		fmt.Fprintf(&e.body, "%s%s, err := d.%s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, tmp, fnName, strings.Join(callArgs, ", "), indent, indent, zeroRet, indent)
	}
	return tmp, false, nil
}

func (e *custodyEmitter) emitRecordExpr(x *spec.IRRecord, indent, zeroRet string) (string, bool, *spec.Diag) {
	if x.Nominal == nil {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "structural record literal unsupported in go_custody")
	}
	rd, ok := e.records[x.Nominal.Name]
	if !ok {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unknown record %q in go_custody", x.Nominal.Name)
	}
	byName := make(map[string]spec.ExprIR, len(x.Fields))
	for _, f := range x.Fields {
		if f.Name != "" {
			byName[f.Name] = f.Value
		}
	}
	ordered := make([]spec.ExprIR, len(rd.Fields))
	for i, f := range rd.Fields {
		if v, exists := byName[f.Name]; exists {
			ordered[i] = v
		} else if i < len(x.Fields) {
			ordered[i] = x.Fields[i].Value
		}
	}
	var sub map[string]spec.Type
	if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok {
		sub = makeParamSubst(rd.Params, nom.Args)
	}
	args := make([]string, len(ordered))
	for i, fv := range ordered {
		v, exited, d := e.emitExpr(fv, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = e.convertExpr(v, exprTypeOf(fv), substType(rd.Fields[i].Type, sub), indent, zeroRet)
	}
	ctorPrefix := "New"
	if e.privateRecord[rd.ID.Name] {
		ctorPrefix = "new"
	}
	callName := ctorPrefix + exportIdent(rd.ID.Name)
	if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok && len(typeParamBinders(rd.Params)) > 0 {
		targs := typeArgsOf(nom)
		gt := make([]string, len(targs))
		for i, ta := range targs {
			gt[i] = e.goType(ta)
		}
		callName = fmt.Sprintf("%s[%s]", callName, strings.Join(gt, ", "))
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s, err := %s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
		indent, tmp, callName, strings.Join(args, ", "), indent, indent, zeroRet, indent)
	return tmp, false, nil
}

func (e *custodyEmitter) emitCtorExpr(x *spec.IRCtor, indent, zeroRet string) (string, bool, *spec.Diag) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = v
	}
	if cd, ok := e.choices[x.Choice.Name]; ok {
		isPriv := e.privateChoice[cd.ID.Name]
		goName := e.userTypeGoName(cd.ID.Name, isPriv)
		vExp := exportIdent(x.Variant)
		if isNullaryChoice(cd) {
			return goName + vExp, false, nil
		}
		ctorPrefix := "New"
		if isPriv {
			ctorPrefix = "new"
		}
		callName := ctorPrefix + exportIdent(cd.ID.Name) + vExp
		if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok && len(typeParamBinders(cd.Params)) > 0 {
			targs := typeArgsOf(nom)
			gt := make([]string, len(targs))
			for i, ta := range targs {
				gt[i] = e.goType(ta)
			}
			callName = fmt.Sprintf("%s[%s]", callName, strings.Join(gt, ", "))
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := %s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, tmp, callName, strings.Join(args, ", "), indent, indent, zeroRet, indent)
		return tmp, false, nil
	}
	u := e.unwrapAlias(x.Type)
	if optTy, ok := u.(*spec.TOption); ok || x.Choice.Name == "Option" {
		elemGo := "any"
		if optTy != nil {
			elemGo = e.goType(optTy.Elem)
		}
		switch x.Variant {
		case "None":
			return fmt.Sprintf("custodyNone[%s]()", elemGo), false, nil
		case "Some":
			if len(args) == 1 {
				return fmt.Sprintf("custodySome[%s](%s)", elemGo, args[0]), false, nil
			}
		}
	}
	if resTy, ok := u.(*spec.TResult); ok || x.Choice.Name == "Result" {
		okGo, errGo := "any", "any"
		if resTy != nil {
			okGo, errGo = e.goType(resTy.Ok), e.goType(resTy.Err)
		}
		switch x.Variant {
		case "Ok":
			if len(args) == 1 {
				return fmt.Sprintf("custodyOk[%s, %s](%s)", okGo, errGo, args[0]), false, nil
			}
		case "Err":
			if len(args) == 1 {
				return fmt.Sprintf("custodyErr[%s, %s](%s)", okGo, errGo, args[0]), false, nil
			}
		}
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unsupported constructor %s.%s in go_custody", x.Choice.Name, x.Variant)
}

func (e *custodyEmitter) emitCaseExpr(x *spec.IRCase, indent, zeroRet string) (string, bool, *spec.Diag) {
	scVars := make([]string, len(x.Scrutinees))
	scTypes := make([]spec.Type, len(x.Scrutinees))
	for i, s := range x.Scrutinees {
		sv, exited, d := e.emitExpr(s, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s := %s\n%s_ = %s\n", indent, tmp, sv, indent, tmp)
		scVars[i] = tmp
		if s != nil {
			scTypes[i] = s.IRType()
		}
	}
	if len(x.Arms) == 0 {
		fmt.Fprintf(&e.body, "%sreturn %s, errors.New(\"non-exhaustive match\")\n", indent, zeroRet)
		return "", true, nil
	}
	resVar := e.freshTmp()
	matchedVar := e.freshTmp()
	anyArmValue := false
	var armDiag *spec.Diag
	armsBytes := e.captureBody(func() {
		for _, arm := range x.Arms {
			fmt.Fprintf(&e.body, "%sif !%s {\n", indent, matchedVar)
			curIndent := indent + "\t"
			closes := 0
			for i, pat := range arm.Patterns {
				if i >= len(scVars) {
					break
				}
				nextIndent, c, d := e.emitPattern(scVars[i], scTypes[i], pat, curIndent)
				if d != nil {
					armDiag = d
					return
				}
				curIndent = nextIndent
				closes += c
			}
			guardExited := false
			if arm.Guard != nil {
				gv, exited, d := e.emitExpr(arm.Guard, curIndent, zeroRet)
				if d != nil {
					armDiag = d
					return
				}
				guardExited = exited
				if !guardExited {
					fmt.Fprintf(&e.body, "%sif %s {\n", curIndent, gv)
					curIndent += "\t"
					closes++
				}
			}
			if !guardExited {
				if arm.Body != nil {
					bv, armExited, d := e.emitExpr(arm.Body, curIndent, zeroRet)
					if d != nil {
						armDiag = d
						return
					}
					if !armExited && !arm.IsRest {
						anyArmValue = true
						bv = e.convertExpr(bv, exprTypeOf(arm.Body), x.Type, curIndent, zeroRet)
						fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = true\n", curIndent, resVar, bv, curIndent, matchedVar)
					}
				} else if !arm.IsRest {
					fmt.Fprintf(&e.body, "%s%s = true\n", curIndent, matchedVar)
				}
			}
			for c := closes; c > 0; c-- {
				fmt.Fprintf(&e.body, "%s}\n", indent+strings.Repeat("\t", c))
			}
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	})
	if armDiag != nil {
		return "", false, armDiag
	}
	if anyArmValue {
		fmt.Fprintf(&e.body, "%svar %s %s\n", indent, resVar, e.goType(x.Type))
	}
	fmt.Fprintf(&e.body, "%s%s := false\n", indent, matchedVar)
	e.body.Write(armsBytes)
	fmt.Fprintf(&e.body, "%sif !%s {\n%s\treturn %s, errors.New(\"non-exhaustive match\")\n%s}\n",
		indent, matchedVar, indent, zeroRet, indent)
	if !anyArmValue {
		return e.zeroValue(x.Type), false, nil
	}
	return resVar, false, nil
}

func (e *custodyEmitter) emitPattern(valExpr string, valType spec.Type, pat spec.Pattern, indent string) (string, int, *spec.Diag) {
	if pat == nil {
		return indent, 0, nil
	}
	switch pt := pat.(type) {
	case *spec.WildPat:
		return indent, 0, nil
	case *spec.VarPat:
		if pt.Name != "" && pt.Name != "_" {
			vn := e.localIdent(pt.Name)
			fmt.Fprintf(&e.body, "%s%s := %s\n%s_ = %s\n", indent, vn, valExpr, indent, vn)
		}
		return indent, 0, nil
	case *spec.LitPat:
		litGo, ok := astLitToGo(pt.Expr)
		if !ok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported literal pattern in go_custody")
		}
		fmt.Fprintf(&e.body, "%sif %s == %s {\n", indent, valExpr, litGo)
		return indent + "\t", 1, nil
	case *spec.RangePat:
		loGo, lok := astLitToGo(pt.Low)
		hiGo, hok := astLitToGo(pt.High)
		if !lok || !hok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported range pattern in go_custody")
		}
		fmt.Fprintf(&e.body, "%sif %s >= %s && %s <= %s {\n", indent, valExpr, loGo, valExpr, hiGo)
		return indent + "\t", 1, nil
	case *spec.TuplePat:
		tt, ok := e.unwrapAlias(valType).(*spec.TTuple)
		if !ok || len(tt.Elems) != len(pt.Elems) {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "tuple pattern arity mismatch in go_custody")
		}
		cur := indent
		closes := 0
		for i, sub := range pt.Elems {
			next, c, d := e.emitPattern(fmt.Sprintf("%s.F%d", valExpr, i), tt.Elems[i], sub, cur)
			if d != nil {
				return "", 0, d
			}
			cur = next
			closes += c
		}
		return cur, closes, nil
	case *spec.CtorPat:
		return e.emitCtorPattern(valExpr, valType, pt, indent)
	default:
		return "", 0, spec.NewDiag(spec.ErrTarget, pat.PatSpan(), "unsupported pattern %T in go_custody", pat)
	}
}

func (e *custodyEmitter) emitCtorPattern(valExpr string, valType spec.Type, pt *spec.CtorPat, indent string) (string, int, *spec.Diag) {
	u := e.unwrapAlias(valType)
	choiceName := pt.Qualifier
	if choiceName == "" {
		if nom, ok := u.(*spec.TNominal); ok {
			choiceName = nom.ID.Name
		}
	}
	if cd, ok := e.choices[choiceName]; ok {
		isPriv := e.privateChoice[cd.ID.Name]
		goName := e.userTypeGoName(cd.ID.Name, isPriv)
		vExp := exportIdent(pt.Name)
		if isNullaryChoice(cd) {
			fmt.Fprintf(&e.body, "%sif %s == %s%s {\n", indent, valExpr, goName, vExp)
			return indent + "\t", 1, nil
		}
		var vIR *spec.VariantIR
		for i := range cd.Variants {
			if cd.Variants[i].Name == pt.Name {
				vIR = &cd.Variants[i]
				break
			}
		}
		if vIR == nil || len(pt.Args) != len(vIR.Fields) {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "invalid constructor pattern %s.%s", choiceName, pt.Name)
		}
		fmt.Fprintf(&e.body, "%sif %s.Tag() == %sTag%s {\n", indent, valExpr, goName, vExp)
		var sub map[string]spec.Type
		if nom, ok := u.(*spec.TNominal); ok {
			sub = makeParamSubst(cd.Params, nom.Args)
		}
		cur := indent + "\t"
		closes := 1
		for fi, argPat := range pt.Args {
			fn := variantFieldName(vIR.Fields[fi], fi)
			accName := vExp + exportIdent(fn)
			if isPriv {
				accName = lowerIdent(vIR.Name) + exportIdent(fn)
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, _ := %s.%s()\n%s_ = %s\n", cur, pv, valExpr, accName, cur, pv)
			next, c, d := e.emitPattern(pv, substType(vIR.Fields[fi].Type, sub), argPat, cur)
			if d != nil {
				return "", 0, d
			}
			cur = next
			closes += c
		}
		return cur, closes, nil
	}
	if optTy, ok := u.(*spec.TOption); ok || choiceName == "Option" || (choiceName == "" && (pt.Name == "None" || pt.Name == "Some")) {
		var elemTy spec.Type
		if optTy != nil {
			elemTy = optTy.Elem
		}
		switch pt.Name {
		case "None":
			fmt.Fprintf(&e.body, "%sif !%s.isSome() {\n", indent, valExpr)
			return indent + "\t", 1, nil
		case "Some":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Option.Some expects 1 pattern arg")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.unwrap(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, elemTy, pt.Args[0], indent+"\t")
			return next, 1 + c, d
		}
	}
	if resTy, ok := u.(*spec.TResult); ok || choiceName == "Result" || (choiceName == "" && (pt.Name == "Ok" || pt.Name == "Err")) {
		var okTy, errTy spec.Type
		if resTy != nil {
			okTy, errTy = resTy.Ok, resTy.Err
		}
		switch pt.Name {
		case "Ok":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Result.Ok expects 1 pattern arg")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.okValue(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, okTy, pt.Args[0], indent+"\t")
			return next, 1 + c, d
		case "Err":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Result.Err expects 1 pattern arg")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.errValue(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, errTy, pt.Args[0], indent+"\t")
			return next, 1 + c, d
		}
	}
	return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unknown constructor pattern %q in go_custody", pt.Name)
}

func (e *custodyEmitter) emitPrimExpr(x *spec.IRPrim, indent, zeroRet string) (string, bool, *spec.Diag) {
	if isCustodyCodegenBannedOp(x.Op) {
		return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "primitive %q is forbidden in go_custody", x.Op)
	}
	if spec.IsReservedCustodyOp(x.Op) {
		return e.emitCustodyPrim(x, indent, zeroRet)
	}

	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = v
	}

	switch x.Op {
	case "+":
		if len(args) == 2 {
			return fmt.Sprintf("(%s + %s)", args[0], args[1]), false, nil
		}
	case "-":
		if len(args) == 2 {
			return fmt.Sprintf("(%s - %s)", args[0], args[1]), false, nil
		}
	case "*":
		if len(args) == 2 {
			return fmt.Sprintf("(%s * %s)", args[0], args[1]), false, nil
		}
	case "/":
		if len(args) == 2 {
			dv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%sif %s == 0 {\n%s\treturn %s, errors.New(\"division by zero\")\n%s}\n",
				indent, dv, args[1], indent, dv, indent, zeroRet, indent)
			return fmt.Sprintf("(%s / %s)", args[0], dv), false, nil
		}
	case "checked_add":
		if len(args) == 2 {
			e.useImport("math/bits")
			sumV := e.freshTmp()
			carryV := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, %s := bits.Add64(uint64(%s), uint64(%s), 0)\n%svar %s custodyResult[uint64, custodyRangeError]\n%sif %s != 0 {\n%s\t%s = custodyErr[uint64, custodyRangeError](custodyRangeError{})\n%s} else {\n%s\t%s = custodyOk[uint64, custodyRangeError](%s)\n%s}\n",
				indent, sumV, carryV, args[0], args[1], indent, rv, indent, carryV, indent, rv, indent, indent, rv, sumV, indent)
			return rv, false, nil
		}
	case "checked_sub":
		if len(args) == 2 {
			e.useImport("math/bits")
			diffV := e.freshTmp()
			borrowV := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, %s := bits.Sub64(uint64(%s), uint64(%s), 0)\n%svar %s custodyResult[uint64, custodyRangeError]\n%sif %s != 0 {\n%s\t%s = custodyErr[uint64, custodyRangeError](custodyRangeError{})\n%s} else {\n%s\t%s = custodyOk[uint64, custodyRangeError](%s)\n%s}\n",
				indent, diffV, borrowV, args[0], args[1], indent, rv, indent, borrowV, indent, rv, indent, indent, rv, diffV, indent)
			return rv, false, nil
		}
	case "checked_mul":
		if len(args) == 2 {
			e.useImport("math/bits")
			hiV := e.freshTmp()
			loV := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, %s := bits.Mul64(uint64(%s), uint64(%s))\n%svar %s custodyResult[uint64, custodyRangeError]\n%sif %s != 0 {\n%s\t%s = custodyErr[uint64, custodyRangeError](custodyRangeError{})\n%s} else {\n%s\t%s = custodyOk[uint64, custodyRangeError](%s)\n%s}\n",
				indent, hiV, loV, args[0], args[1], indent, rv, indent, hiV, indent, rv, indent, indent, rv, loV, indent)
			return rv, false, nil
		}
	case "checked_div":
		if len(args) == 2 {
			av := e.freshTmp()
			bv := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := uint64(%s)\n%s%s := uint64(%s)\n%svar %s custodyResult[uint64, custodyRangeError]\n%sif %s == 0 {\n%s\t%s = custodyErr[uint64, custodyRangeError](custodyRangeError{})\n%s} else {\n%s\t%s = custodyOk[uint64, custodyRangeError](%s / %s)\n%s}\n",
				indent, av, args[0], indent, bv, args[1], indent, rv, indent, bv, indent, rv, indent, indent, rv, av, bv, indent)
			return rv, false, nil
		}
	case "checked_percent", "checked_percent_of":
		if len(args) == 2 {
			e.useImport("math/bits")
			hiV := e.freshTmp()
			loV := e.freshTmp()
			qV := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, %s := bits.Mul64(uint64(%s), uint64(%s))\n%svar %s custodyResult[uint64, custodyRangeError]\n%sif %s >= 100 {\n%s\t%s = custodyErr[uint64, custodyRangeError](custodyRangeError{})\n%s} else {\n%s\t%s, _ := bits.Div64(%s, %s, 100)\n%s\t%s = custodyOk[uint64, custodyRangeError](%s)\n%s}\n",
				indent, hiV, loV, args[0], args[1], indent, rv, indent, hiV, indent, rv, indent, indent, qV, hiV, loV, indent, rv, qV, indent)
			return rv, false, nil
		}
	case "mod":
		if len(args) == 2 {
			dv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%sif %s == 0 {\n%s\treturn %s, errors.New(\"modulo by zero\")\n%s}\n",
				indent, dv, args[1], indent, dv, indent, zeroRet, indent)
			return fmt.Sprintf("(%s %% %s)", args[0], dv), false, nil
		}
	case "==", "eq":
		if len(args) == 2 {
			return fmt.Sprintf("(%s == %s)", args[0], args[1]), false, nil
		}
	case "!=", "neq":
		if len(args) == 2 {
			return fmt.Sprintf("(%s != %s)", args[0], args[1]), false, nil
		}
	case "<", "lt":
		if len(args) == 2 {
			return fmt.Sprintf("(%s < %s)", args[0], args[1]), false, nil
		}
	case "<=", "lte":
		if len(args) == 2 {
			return fmt.Sprintf("(%s <= %s)", args[0], args[1]), false, nil
		}
	case ">", "gt":
		if len(args) == 2 {
			return fmt.Sprintf("(%s > %s)", args[0], args[1]), false, nil
		}
	case ">=", "gte":
		if len(args) == 2 {
			return fmt.Sprintf("(%s >= %s)", args[0], args[1]), false, nil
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
	case "len":
		if len(args) == 1 {
			return fmt.Sprintf("uint64(len(%s))", args[0]), false, nil
		}
	case "try":
		if len(args) == 1 {
			rv := e.freshTmp()
			okV := e.freshTmp()
			isOk := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%s%s, %s := %s.okValue()\n%sif !%s {\n%s\treturn %s, errors.New(\"custody operation failed\")\n%s}\n",
				indent, rv, args[0], indent, okV, isOk, rv, indent, isOk, indent, zeroRet, indent)
			return okV, false, nil
		}
	case "expect":
		if len(args) == 1 {
			fmt.Fprintf(&e.body, "%sif !(%s) {\n%s\treturn %s, errors.New(\"custody expectation failed\")\n%s}\n",
				indent, args[0], indent, zeroRet, indent)
			return "struct{}{}", false, nil
		}
	case "copy", "move":
		if len(args) == 1 {
			return e.copyExpr(args[0], x.Type), false, nil
		}
	case "drop":
		if len(args) == 1 {
			fmt.Fprintf(&e.body, "%s_ = %s\n", indent, args[0])
			return "struct{}{}", false, nil
		}
	case "head":
		if len(args) == 1 {
			elemGo := "any"
			if opt, ok := e.unwrapAlias(x.Type).(*spec.TOption); ok {
				elemGo = e.goType(opt.Elem)
			}
			sv := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%s%s := custodyNone[%s]()\n%sif len(%s) > 0 {\n%s\t%s = custodySome[%s](%s[0])\n%s}\n",
				indent, sv, args[0], indent, rv, elemGo, indent, sv, indent, rv, elemGo, sv, indent)
			return rv, false, nil
		}
	case "first_of":
		if len(args) == 1 {
			sv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%sif len(%s) == 0 {\n%s\treturn %s, errors.New(\"first_of on empty sequence\")\n%s}\n",
				indent, sv, args[0], indent, sv, indent, zeroRet, indent)
			return fmt.Sprintf("%s[0]", sv), false, nil
		}
	case "at":
		if len(args) == 2 {
			sv := e.freshTmp()
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%s%s := uint64(%s)\n%sif %s >= uint64(len(%s)) {\n%s\treturn %s, errors.New(\"index out of bounds\")\n%s}\n",
				indent, sv, args[0], indent, iv, args[1], indent, iv, sv, indent, zeroRet, indent)
			return fmt.Sprintf("%s[%s]", sv, iv), false, nil
		}
	case "get":
		if len(args) == 2 {
			elemGo := "any"
			if opt, ok := e.unwrapAlias(x.Type).(*spec.TOption); ok {
				elemGo = e.goType(opt.Elem)
			}
			sv := e.freshTmp()
			iv := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%s%s := uint64(%s)\n%s%s := custodyNone[%s]()\n%sif %s < uint64(len(%s)) {\n%s\t%s = custodySome[%s](%s[%s])\n%s}\n",
				indent, sv, args[0], indent, iv, args[1], indent, rv, elemGo, indent, iv, sv, indent, rv, elemGo, sv, iv, indent)
			return rv, false, nil
		}
	case "append":
		if len(args) == 2 {
			elemGo := "any"
			if sq, ok := e.unwrapAlias(x.Type).(*spec.TSeq); ok {
				elemGo = e.goType(sq.Elem)
			}
			ov := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := make([]%s, 0, len(%s)+len(%s))\n%s%s = append(%s, %s...)\n%s%s = append(%s, %s...)\n",
				indent, ov, elemGo, args[0], args[1], indent, ov, ov, args[0], indent, ov, ov, args[1])
			return ov, false, nil
		}
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unsupported primitive %q in go_custody target", x.Op)
}

func (e *custodyEmitter) emitCustodyPrim(x *spec.IRPrim, indent, zeroRet string) (string, bool, *spec.Diag) {
	// Pure static & dynamic parameter checks do not touch d.host.
	switch x.Op {
	case "checkStaticParams":
		if len(x.TypeArgs) != 3 {
			return "", false, spec.NewDiag(spec.ErrKind, x.Span, "checkStaticParams expects 3 static Nat args")
		}
		bg, d := e.natExprToGo(x.TypeArgs[0].Nat, x.Span)
		if d != nil {
			return "", false, d
		}
		tg, d := e.natExprToGo(x.TypeArgs[1].Nat, x.Span)
		if d != nil {
			return "", false, d
		}
		ng, d := e.natExprToGo(x.TypeArgs[2].Nat, x.Span)
		if d != nil {
			return "", false, d
		}
		rv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := newCustodyParams(%s, %s, %s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, rv, bg, tg, ng, indent, indent, zeroRet, indent)
		return rv, false, nil
	case "checkStaticModulus":
		if len(x.TypeArgs) != 1 {
			return "", false, spec.NewDiag(spec.ErrKind, x.Span, "checkStaticModulus expects 1 static Nat arg")
		}
		bg, d := e.natExprToGo(x.TypeArgs[0].Nat, x.Span)
		if d != nil {
			return "", false, d
		}
		rv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := newCustodyModulusParams(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, rv, bg, indent, indent, zeroRet, indent)
		return rv, false, nil
	}

	// Evaluate all runtime arguments into temporaries first so validation and
	// scope checks never double-evaluate an expression.
	argVars := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		tv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s := %s\n", indent, tv, v)
		argVars[i] = tv
	}

	switch x.Op {
	case "refineParams":
		if len(argVars) != 3 {
			return "", false, spec.NewDiag(spec.ErrType, x.Span, "refineParams expects 3 args")
		}
		return fmt.Sprintf("refineCustodyParams(uint64(%s), uint64(%s), uint64(%s))", argVars[0], argVars[1], argVars[2]), false, nil
	case "refineModulus":
		if len(argVars) != 1 {
			return "", false, spec.NewDiag(spec.ErrType, x.Span, "refineModulus expects 1 arg")
		}
		return fmt.Sprintf("refineCustodyModulus(uint64(%s))", argVars[0]), false, nil
	}

	// Validate all handle/params arguments before calling d.host.
	for _, av := range argVars {
		fmt.Fprintf(&e.body, "%sif err := %s.Validate(); err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, av, indent, zeroRet, indent)
	}

	emitScopePair := func(a, b string) {
		fmt.Fprintf(&e.body, "%sif err := custodyScopeMatch(%s.h.scopeID, %s.h.scopeID); err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, a, b, indent, zeroRet, indent)
	}
	emitHostResultCall := func(method string, callArgs []string, expectedScopeVar string, resultIsResult bool) string {
		rv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := d.host.%s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, rv, method, strings.Join(callArgs, ", "), indent, indent, zeroRet, indent)
		fmt.Fprintf(&e.body, "%sif err := %s.Validate(); err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, rv, indent, zeroRet, indent)
		if expectedScopeVar != "" {
			if resultIsResult {
				okv := e.freshTmp()
				fmt.Fprintf(&e.body, "%sif %s, ok := %s.okValue(); ok {\n%s\tif err := custodyScopeMatch(%s.h.scopeID, %s.h.scopeID); err != nil {\n%s\t\treturn %s, err\n%s\t}\n%s}\n",
					indent, okv, rv, indent, expectedScopeVar, okv, indent, zeroRet, indent, indent)
			} else {
				emitScopePair(expectedScopeVar, rv)
			}
		}
		return rv
	}

	switch x.Op {
	case "beginSetup":
		return emitHostResultCall("beginSetup", argVars, argVars[1], true), false, nil
	case "finishSetup":
		emitScopePair(argVars[0], argVars[1])
		return emitHostResultCall("finishSetup", argVars, argVars[0], true), false, nil
	case "abortSetup":
		return emitHostResultCall("abortSetup", argVars, "", false), false, nil
	case "contribute":
		emitScopePair(argVars[0], argVars[1])
		emitScopePair(argVars[0], argVars[2])
		return emitHostResultCall("contribute", argVars, argVars[0], false), false, nil
	case "closeLease":
		return emitHostResultCall("closeLease", argVars, "", false), false, nil
	case "closeNextLease":
		return emitHostResultCall("closeNextLease", argVars, "", false), false, nil
	case "verifyCiphertext":
		emitScopePair(argVars[0], argVars[1])
		return emitHostResultCall("verifyCiphertext", argVars, argVars[0], true), false, nil
	case "verifyShareProof":
		emitScopePair(argVars[0], argVars[1])
		emitScopePair(argVars[0], argVars[2])
		return emitHostResultCall("verifyShareProof", argVars, argVars[0], true), false, nil
	case "combineTally":
		emitScopePair(argVars[0], argVars[1])
		emitScopePair(argVars[0], argVars[2])
		return emitHostResultCall("combineTally", argVars, argVars[0], true), false, nil
	case "beginTallyKey":
		return emitHostResultCall("beginTallyKey", argVars, argVars[1], true), false, nil
	case "decryptTally":
		emitScopePair(argVars[0], argVars[1])
		emitScopePair(argVars[0], argVars[2])
		return emitHostResultCall("decryptTally", argVars, argVars[0], true), false, nil
	case "abortTallyKey":
		return emitHostResultCall("abortTallyKey", argVars, "", false), false, nil
	case "verifyTally":
		emitScopePair(argVars[0], argVars[1])
		return emitHostResultCall("verifyTally", argVars, argVars[0], true), false, nil
	case "releaseTally":
		emitScopePair(argVars[0], argVars[1])
		return emitHostResultCall("releaseTally", argVars, argVars[0], false), false, nil
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unhandled custody operation %q in go_custody", x.Op)
}

func (e *custodyEmitter) constToGo(c *spec.IRConst) string {
	switch c.Kind {
	case spec.ConstUnit:
		return "struct{}{}"
	case spec.ConstBool:
		return strconv.FormatBool(c.Bool)
	case spec.ConstInt:
		if nom, ok := spec.Deref(c.Type).(*spec.TNominal); ok && nom.ID.Module != spec.CustodyIssuerModule {
			return fmt.Sprintf("%s(%d)", e.userTypeGoName(nom.ID.Name, false), c.Uint)
		}
		return strconv.FormatUint(c.Uint, 10)
	case spec.ConstString:
		return strconv.Quote(c.Str)
	case spec.ConstBytes:
		return fmt.Sprintf("[]byte(%q)", string(c.Bytes))
	default:
		return "struct{}{}"
	}
}
