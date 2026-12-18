package codegen

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (e *libEmitter) refrainGoName(name string) string {
	if ref, ok := e.refrains[name]; ok && !ref.Export && !ref.IsDecision {
		return lowerIdent(name)
	}
	return exportIdent(name)
}

func (e *libEmitter) emitRefrain(ref spec.RefrainIR) *spec.Diag {
	goName := e.refrainGoName(ref.Name)
	retTy := e.goType(ref.Ret)
	zeroRet := e.zeroValue(ref.Ret)

	params := make([]string, 0, len(ref.Args))
	for _, a := range ref.Args {
		params = append(params, fmt.Sprintf("%s %s", lowerIdent(a.Name), e.goType(a.Type)))
	}

	if e.opt.OptimizeTable && ref.IsDecision {
		if emitted, d := e.tryEmitTableDecision(ref, goName, params, retTy, zeroRet); d != nil {
			return d
		} else if emitted {
			return nil
		}
	}

	fmt.Fprintf(&e.body, "// %s evaluates the Fari 4 %s %q with checked inbound validation.\nfunc %s(%s) (%s, error) {\n",
		goName, refrainKindWord(ref.IsDecision), ref.Name, goName, strings.Join(params, ", "), retTy)
	for _, a := range ref.Args {
		e.emitValidationReturnZero(lowerIdent(a.Name), a.Type, zeroRet, "\t")
	}
	resExpr, d := e.emitExpr(ref.Body, "\t", zeroRet)
	if d != nil {
		return d
	}
	fmt.Fprintf(&e.body, "\treturn %s, nil\n}\n\n", e.copyExpr(resExpr, ref.Ret))
	return nil
}

func refrainKindWord(isDecision bool) string {
	if isDecision {
		return "decision"
	}
	return "refrain"
}

// finiteDim describes one finite dimension of a decision's input domain.
type finiteDim struct {
	paramName  string // Fari parameter name
	fieldName  string // empty for direct parameter; record field name otherwise
	accessExpr string // Go expression yielding 0-based index
	card       int
	isBool     bool
	choiceName string
	variants   []string
}

func mulBounded(total, factor, max int) (int, bool) {
	if total <= 0 || factor <= 0 || max <= 0 || total > max/factor {
		return 0, false
	}
	return total * factor, true
}

func scrutineeMatchesDim(expr spec.ExprIR, dim finiteDim) bool {
	if expr == nil {
		return false
	}
	if dim.fieldName == "" {
		switch x := expr.(type) {
		case *spec.IRVar:
			return x.Name == dim.paramName
		case *spec.IRMove:
			return x.Name == dim.paramName
		case *spec.IRCopy:
			return x.Name == dim.paramName
		default:
			return false
		}
	}
	fld, ok := expr.(*spec.IRField)
	if !ok || fld.Field != dim.fieldName {
		return false
	}
	return scrutineeMatchesDim(fld.Target, finiteDim{paramName: dim.paramName})
}

// tryEmitTableDecision lowers a closed pure decision whose finite input product
// is <= maxEnum into a precomputed array lookup table.
func (e *libEmitter) tryEmitTableDecision(ref spec.RefrainIR, goName string, params []string, retTy, zeroRet string) (bool, *spec.Diag) {
	if len(ref.Args) == 0 {
		return false, nil
	}
	var dims []finiteDim
	total := 1
	appendDim := func(paramName, fieldName, accessBase string, t spec.Type) bool {
		u := e.unwrapAlias(t)
		switch x := u.(type) {
		case *spec.TPrim:
			if x.Kind != spec.PrimBool {
				return false
			}
			var ok bool
			if total, ok = mulBounded(total, 2, e.maxEnum); !ok {
				return false
			}
			dims = append(dims, finiteDim{
				paramName:  paramName,
				fieldName:  fieldName,
				accessExpr: fmt.Sprintf("boolIdx(%s)", accessBase),
				card:       2,
				isBool:     true,
			})
			return true
		case *spec.TNominal:
			cd, ok := e.choices[x.ID.Name]
			if !ok || !isNullaryChoice(cd) {
				return false
			}
			if total, ok = mulBounded(total, len(cd.Variants), e.maxEnum); !ok {
				return false
			}
			vars := make([]string, len(cd.Variants))
			for i, v := range cd.Variants {
				vars[i] = v.Name
			}
			dims = append(dims, finiteDim{
				paramName:  paramName,
				fieldName:  fieldName,
				accessExpr: fmt.Sprintf("int(%s) - 1", accessBase),
				card:       len(cd.Variants),
				choiceName: cd.ID.Name,
				variants:   vars,
			})
			return true
		default:
			return false
		}
	}

	for _, a := range ref.Args {
		aname := lowerIdent(a.Name)
		u := e.unwrapAlias(a.Type)
		if nom, ok := u.(*spec.TNominal); ok {
			if rd, ok := e.records[nom.ID.Name]; ok {
				for _, f := range rd.Fields {
					if !appendDim(a.Name, f.Name, aname+"."+lowerIdent(f.Name), f.Type) {
						return false, nil
					}
				}
				continue
			}
		}
		if !appendDim(a.Name, "", aname, u) {
			return false, nil
		}
	}
	if len(dims) == 0 || total <= 0 || total > e.maxEnum {
		return false, nil
	}

	// Only optimize if body is an IRCase (or IRReturn wrapping IRCase) whose
	// scrutinees match dims in exact order; otherwise fall back to emitCase.
	body := ref.Body
	if ret, ok := body.(*spec.IRReturn); ok {
		body = ret.Value
	}
	cs, ok := body.(*spec.IRCase)
	if !ok || len(cs.Scrutinees) != len(dims) {
		return false, nil
	}
	for i, dim := range dims {
		if !scrutineeMatchesDim(cs.Scrutinees[i], dim) {
			return false, nil
		}
	}

	entries := make([]string, total)
	tuple := make([]int, len(dims))
	for idx := 0; idx < total; idx++ {
		rem := idx
		for d := len(dims) - 1; d >= 0; d-- {
			tuple[d] = rem % dims[d].card
			rem /= dims[d].card
		}
		var matched *spec.IRCaseArm
		for i := range cs.Arms {
			arm := &cs.Arms[i]
			if arm.Guard != nil || arm.IsRest {
				return false, nil
			}
			if matchFiniteTuple(dims, tuple, arm.Patterns) {
				matched = arm
				break
			}
		}
		if matched == nil {
			return false, nil
		}
		lit, ok := e.constExprToGo(matched.Body)
		if !ok {
			return false, nil
		}
		entries[idx] = lit
	}

	hasBool := false
	for _, d := range dims {
		if d.isBool {
			hasBool = true
			break
		}
	}
	if hasBool && !e.emittedBoolIdx {
		e.emittedBoolIdx = true
		fmt.Fprintf(&e.body, "func boolIdx(b bool) int {\n\tif b {\n\t\treturn 1\n\t}\n\treturn 0\n}\n\n")
	}

	tableName := fmt.Sprintf("fariTable_%s", goName)
	fmt.Fprintf(&e.body, "// %s is the precomputed %d-entry lookup table for %s.\nvar %s = [%d]%s{\n",
		tableName, total, goName, tableName, total, retTy)
	for _, entry := range entries {
		fmt.Fprintf(&e.body, "\t%s,\n", entry)
	}
	fmt.Fprintf(&e.body, "}\n\n")

	idxExpr := ""
	stride := 1
	for d := len(dims) - 1; d >= 0; d-- {
		term := dims[d].accessExpr
		if stride > 1 {
			term = fmt.Sprintf("(%s)*%d", term, stride)
		}
		if idxExpr == "" {
			idxExpr = term
		} else {
			idxExpr = term + " + " + idxExpr
		}
		stride *= dims[d].card
	}

	fmt.Fprintf(&e.body, "// %s evaluates the Fari 4 decision %q via a %d-entry lookup table after inbound validation.\nfunc %s(%s) (%s, error) {\n",
		goName, ref.Name, total, goName, strings.Join(params, ", "), retTy)
	for _, a := range ref.Args {
		e.emitValidationReturnZero(lowerIdent(a.Name), a.Type, zeroRet, "\t")
	}
	lookup := fmt.Sprintf("%s[%s]", tableName, idxExpr)
	fmt.Fprintf(&e.body, "\treturn %s, nil\n}\n\n", e.copyExpr(lookup, ref.Ret))
	return true, nil
}

func matchFiniteTuple(dims []finiteDim, tuple []int, pats []spec.Pattern) bool {
	if len(pats) != len(dims) {
		return false
	}
	for i, p := range pats {
		switch pt := p.(type) {
		case *spec.WildPat, *spec.VarPat:
			continue
		case *spec.CtorPat:
			if dims[i].isBool || len(pt.Args) > 0 {
				return false
			}
			if pt.Qualifier != "" && pt.Qualifier != dims[i].choiceName {
				return false
			}
			if dims[i].variants[tuple[i]] != pt.Name {
				return false
			}
		case *spec.LitPat:
			if !dims[i].isBool {
				return false
			}
			bl, ok := pt.Expr.(*spec.BoolLitExpr)
			if !ok {
				return false
			}
			want := 0
			if bl.Value {
				want = 1
			}
			if tuple[i] != want {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (e *libEmitter) constExprToGo(expr spec.ExprIR) (string, bool) {
	if expr == nil {
		return "", false
	}
	switch x := expr.(type) {
	case *spec.IRReturn:
		return e.constExprToGo(x.Value)
	case *spec.IRConst:
		return e.constToGo(x), true
	case *spec.IRCtor:
		cd, ok := e.choices[x.Choice.Name]
		if !ok {
			return "", false
		}
		goName := exportIdent(cd.ID.Name)
		vExp := exportIdent(x.Variant)
		if isNullaryChoice(cd) {
			return fmt.Sprintf("%s%s", goName, vExp), true
		}
		vPrefix := lowerIdent(x.Variant)
		var vIR *spec.VariantIR
		for i := range cd.Variants {
			if cd.Variants[i].Name == x.Variant {
				vIR = &cd.Variants[i]
				break
			}
		}
		if vIR == nil || len(vIR.Fields) != len(x.Args) {
			return "", false
		}
		fields := make([]string, 0, len(x.Args)+1)
		fields = append(fields, fmt.Sprintf("tag: %sTag%s", goName, vExp))
		for fi, a := range x.Args {
			av, ok := e.constExprToGo(a)
			if !ok {
				return "", false
			}
			fname := variantFieldName(vIR.Fields[fi], fi)
			fields = append(fields, fmt.Sprintf("%s_%s: %s", vPrefix, lowerIdent(fname), av))
		}
		return fmt.Sprintf("%s{%s}", goName, strings.Join(fields, ", ")), true
	case *spec.IRPrim:
		if x.Op == "line" && len(x.Args) == 1 {
			if c, ok := x.Args[0].(*spec.IRConst); ok && c.Kind == spec.ConstString {
				return fmt.Sprintf("mustLine(%q)", c.Str), true
			}
		}
		return "", false
	case *spec.IRCoerce:
		inner, ok := e.constExprToGo(x.Value)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("%s(%s)", e.goType(x.To), inner), true
	default:
		return "", false
	}
}

func (e *libEmitter) emitExpr(expr spec.ExprIR, indent, zeroRet string) (string, *spec.Diag) {
	if expr == nil {
		return "struct{}{}", nil
	}
	switch x := expr.(type) {
	case *spec.IRConst:
		return e.constToGo(x), nil
	case *spec.IRVar:
		return lowerIdent(x.Name), nil
	case *spec.IRMove:
		return lowerIdent(x.Name), nil
	case *spec.IRCopy:
		return e.copyExpr(lowerIdent(x.Name), x.Type), nil
	case *spec.IRDrop:
		return "struct{}{}", nil
	case *spec.IRReturn:
		return e.emitExpr(x.Value, indent, zeroRet)
	case *spec.IRLet:
		val, d := e.emitExpr(x.Value, indent, zeroRet)
		if d != nil {
			return "", d
		}
		ln := lowerIdent(x.Name)
		fmt.Fprintf(&e.body, "%s%s := %s\n%s_ = %s\n", indent, ln, val, indent, ln)
		return e.emitExpr(x.Body, indent, zeroRet)
	case *spec.IRSeq:
		last := "struct{}{}"
		for _, s := range x.Steps {
			v, d := e.emitExpr(s, indent, zeroRet)
			if d != nil {
				return "", d
			}
			last = v
		}
		return last, nil
	case *spec.IRField:
		tgt, d := e.emitExpr(x.Target, indent, zeroRet)
		if d != nil {
			return "", d
		}
		return fmt.Sprintf("%s.%s", tgt, lowerIdent(x.Field)), nil
	case *spec.IRRecord:
		return e.emitRecordExpr(x, indent, zeroRet)
	case *spec.IRCtor:
		return e.emitCtorExpr(x, indent, zeroRet)
	case *spec.IRIf:
		cond, d := e.emitExpr(x.Cond, indent, zeroRet)
		if d != nil {
			return "", d
		}
		resVar := e.freshTmp()
		fmt.Fprintf(&e.body, "%svar %s %s\n%sif %s {\n", indent, resVar, e.goType(x.Type), indent, cond)
		tv, d := e.emitExpr(x.Then, indent+"\t", zeroRet)
		if d != nil {
			return "", d
		}
		fmt.Fprintf(&e.body, "%s\t%s = %s\n%s} else {\n", indent, resVar, tv, indent)
		ev, d := e.emitExpr(x.Else, indent+"\t", zeroRet)
		if d != nil {
			return "", d
		}
		fmt.Fprintf(&e.body, "%s\t%s = %s\n%s}\n", indent, resVar, ev, indent)
		return resVar, nil
	case *spec.IRCase:
		return e.emitCaseExpr(x, indent, zeroRet)
	case *spec.IRPrim:
		return e.emitPrim(x, indent, zeroRet)
	case *spec.IRApply:
		if x.Callee != nil {
			return "", spec.NewDiag(spec.ErrTarget, x.Span, "indirect closure call not supported in go_library target")
		}
		args := make([]string, len(x.Args))
		for i, a := range x.Args {
			av, d := e.emitExpr(a, indent, zeroRet)
			if d != nil {
				return "", d
			}
			args[i] = av
		}
		fnName := e.refrainGoName(x.FnName)
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := %s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, tmp, fnName, strings.Join(args, ", "), indent, indent, zeroRet, indent)
		return tmp, nil
	case *spec.IRCoerce:
		v, d := e.emitExpr(x.Value, indent, zeroRet)
		if d != nil {
			return "", d
		}
		return fmt.Sprintf("%s(%s)", e.goType(x.To), v), nil
	default:
		return "", spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "unsupported expression %T in go_library target", expr)
	}
}

func (e *libEmitter) emitRecordExpr(x *spec.IRRecord, indent, zeroRet string) (string, *spec.Diag) {
	if x.Nominal == nil {
		return "struct{}{}", nil
	}
	byName := make(map[string]spec.ExprIR, len(x.Fields))
	for _, f := range x.Fields {
		if f.Name != "" {
			byName[f.Name] = f.Value
		}
	}
	var ordered []spec.ExprIR
	if rd, ok := e.records[x.Nominal.Name]; ok && len(byName) == len(rd.Fields) {
		ordered = make([]spec.ExprIR, len(rd.Fields))
		for i, f := range rd.Fields {
			ordered[i] = byName[f.Name]
		}
	} else if x.Nominal.Name == "Ruling" && len(byName) == 3 {
		ordered = []spec.ExprIR{byName["verdict"], byName["reason"], byName["recourse"]}
	} else {
		ordered = make([]spec.ExprIR, len(x.Fields))
		for i, f := range x.Fields {
			ordered[i] = f.Value
		}
	}
	args := make([]string, len(ordered))
	for i, fv := range ordered {
		v, d := e.emitExpr(fv, indent, zeroRet)
		if d != nil {
			return "", d
		}
		args[i] = v
	}
	goName := exportIdent(x.Nominal.Name)
	if x.Nominal.Name == "Ruling" {
		if _, defined := e.records["Ruling"]; !defined {
			if nom, ok := e.unwrapAlias(x.Type).(*spec.TNominal); ok {
				if targs := typeArgsOf(nom); len(targs) >= 4 {
					goName = fmt.Sprintf("Ruling[%s, %s, %s, %s]",
						e.goType(targs[0]), e.goType(targs[1]), e.goType(targs[2]), e.goType(targs[3]))
				}
			}
		}
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s, err := New%s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
		indent, tmp, goName, strings.Join(args, ", "), indent, indent, zeroRet, indent)
	return tmp, nil
}

func (e *libEmitter) emitCtorExpr(x *spec.IRCtor, indent, zeroRet string) (string, *spec.Diag) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, d := e.emitExpr(a, indent, zeroRet)
		if d != nil {
			return "", d
		}
		args[i] = v
	}
	if cd, ok := e.choices[x.Choice.Name]; ok {
		goName := exportIdent(cd.ID.Name)
		vExp := exportIdent(x.Variant)
		if isNullaryChoice(cd) {
			return fmt.Sprintf("%s%s", goName, vExp), nil
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := New%s%s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, tmp, goName, vExp, strings.Join(args, ", "), indent, indent, zeroRet, indent)
		return tmp, nil
	}

	u := e.unwrapAlias(x.Type)
	if optTy, ok := u.(*spec.TOption); ok || x.Choice.Name == "Option" {
		elemGo := "any"
		if optTy != nil {
			elemGo = e.goType(optTy.Elem)
		}
		switch x.Variant {
		case "None":
			if len(args) != 0 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Option.None expects 0 arguments, got %d", len(args))
			}
			return fmt.Sprintf("None[%s]()", elemGo), nil
		case "Some":
			if len(args) != 1 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Option.Some expects 1 argument, got %d", len(args))
			}
			if optTy != nil {
				e.emitValidationReturnZero(args[0], optTy.Elem, zeroRet, indent)
			}
			return fmt.Sprintf("Some[%s](%s)", elemGo, args[0]), nil
		}
	}
	if resTy, ok := u.(*spec.TResult); ok || x.Choice.Name == "Result" {
		okGo, errGo := "any", "any"
		if resTy != nil {
			okGo, errGo = e.goType(resTy.Ok), e.goType(resTy.Err)
		}
		switch x.Variant {
		case "Ok":
			if len(args) != 1 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Result.Ok expects 1 argument, got %d", len(args))
			}
			if resTy != nil {
				e.emitValidationReturnZero(args[0], resTy.Ok, zeroRet, indent)
			}
			return fmt.Sprintf("Ok[%s, %s](%s)", okGo, errGo, args[0]), nil
		case "Err":
			if len(args) != 1 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Result.Err expects 1 argument, got %d", len(args))
			}
			if resTy != nil {
				e.emitValidationReturnZero(args[0], resTy.Err, zeroRet, indent)
			}
			return fmt.Sprintf("Err[%s, %s](%s)", okGo, errGo, args[0]), nil
		}
	}
	if x.Choice.Name == "Verdict" {
		gGo, wGo, eGo := "any", "any", "any"
		var targs []spec.Type
		if nom, ok := u.(*spec.TNominal); ok {
			targs = typeArgsOf(nom)
			if len(targs) >= 3 {
				gGo, wGo, eGo = e.goType(targs[0]), e.goType(targs[1]), e.goType(targs[2])
			}
		}
		switch x.Variant {
		case "Grant":
			if len(args) != 1 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Grant expects 1 argument, got %d", len(args))
			}
			if len(targs) >= 1 {
				e.emitValidationReturnZero(args[0], targs[0], zeroRet, indent)
			}
			return fmt.Sprintf("VerdictGrant[%s, %s, %s](%s)", gGo, wGo, eGo, args[0]), nil
		case "Deny":
			if len(args) != 0 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Deny expects 0 arguments, got %d", len(args))
			}
			return fmt.Sprintf("VerdictDeny[%s, %s, %s]()", gGo, wGo, eGo), nil
		case "Defer":
			if len(args) != 1 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Defer expects 1 argument, got %d", len(args))
			}
			if len(targs) >= 2 {
				e.emitValidationReturnZero(args[0], targs[1], zeroRet, indent)
			}
			return fmt.Sprintf("VerdictDefer[%s, %s, %s](%s)", gGo, wGo, eGo, args[0]), nil
		case "Escalate":
			if len(args) != 1 {
				return "", spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Escalate expects 1 argument, got %d", len(args))
			}
			if len(targs) >= 3 {
				e.emitValidationReturnZero(args[0], targs[2], zeroRet, indent)
			}
			return fmt.Sprintf("VerdictEscalate[%s, %s, %s](%s)", gGo, wGo, eGo, args[0]), nil
		}
	}
	return "", spec.NewDiag(spec.ErrTarget, x.Span, "unknown choice %q in codegen", x.Choice.Name)
}

func (e *libEmitter) emitCaseExpr(x *spec.IRCase, indent, zeroRet string) (string, *spec.Diag) {
	scVars := make([]string, len(x.Scrutinees))
	scTypes := make([]spec.Type, len(x.Scrutinees))
	for i, s := range x.Scrutinees {
		sv, d := e.emitExpr(s, indent, zeroRet)
		if d != nil {
			return "", d
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s := %s\n%s_ = %s\n", indent, tmp, sv, indent, tmp)
		scVars[i] = tmp
		if s != nil {
			scTypes[i] = s.IRType()
		}
	}
	resVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%svar %s %s\n", indent, resVar, e.goType(x.Type))
	if len(x.Arms) == 0 {
		e.useImport("errors")
		fmt.Fprintf(&e.body, "%sreturn %s, errors.New(\"non-exhaustive match\")\n", indent, zeroRet)
		return resVar, nil
	}

	matchedVar := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s := false\n", indent, matchedVar)
	for _, arm := range x.Arms {
		fmt.Fprintf(&e.body, "%sif !%s {\n", indent, matchedVar)
		armIndent := indent + "\t"
		curIndent := armIndent
		closes := 0
		for i, pat := range arm.Patterns {
			if i >= len(scVars) {
				break
			}
			nextIndent, c, d := e.emitPattern(scVars[i], scTypes[i], pat, curIndent)
			if d != nil {
				return "", d
			}
			curIndent = nextIndent
			closes += c
		}
		if arm.Guard != nil {
			gv, d := e.emitExpr(arm.Guard, curIndent, zeroRet)
			if d != nil {
				return "", d
			}
			fmt.Fprintf(&e.body, "%sif %s {\n", curIndent, gv)
			curIndent += "\t"
			closes++
		}
		if arm.Body != nil {
			bv, d := e.emitExpr(arm.Body, curIndent, zeroRet)
			if d != nil {
				return "", d
			}
			if !arm.IsRest {
				fmt.Fprintf(&e.body, "%s%s = %s\n%s%s = true\n", curIndent, resVar, bv, curIndent, matchedVar)
			}
		} else if !arm.IsRest {
			fmt.Fprintf(&e.body, "%s%s = true\n", curIndent, matchedVar)
		}
		for c := closes; c > 0; c-- {
			fmt.Fprintf(&e.body, "%s}\n", indent+strings.Repeat("\t", c))
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
	}
	e.useImport("errors")
	fmt.Fprintf(&e.body, "%sif !%s {\n%s\treturn %s, errors.New(\"non-exhaustive match\")\n%s}\n",
		indent, matchedVar, indent, zeroRet, indent)
	return resVar, nil
}

func (e *libEmitter) emitPattern(valExpr string, valType spec.Type, pat spec.Pattern, indent string) (string, int, *spec.Diag) {
	if pat == nil {
		return indent, 0, nil
	}
	switch pt := pat.(type) {
	case *spec.WildPat:
		return indent, 0, nil
	case *spec.VarPat:
		if pt.Name != "" && pt.Name != "_" {
			vn := lowerIdent(pt.Name)
			fmt.Fprintf(&e.body, "%s%s := %s\n%s_ = %s\n", indent, vn, valExpr, indent, vn)
		}
		return indent, 0, nil
	case *spec.LitPat:
		litGo, ok := astLitToGo(pt.Expr)
		if !ok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported literal pattern in go_library target")
		}
		fmt.Fprintf(&e.body, "%sif %s == %s {\n", indent, valExpr, litGo)
		return indent + "\t", 1, nil
	case *spec.RangePat:
		loGo, lok := astLitToGo(pt.Low)
		hiGo, hok := astLitToGo(pt.High)
		if !lok || !hok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unsupported range pattern in go_library target")
		}
		fmt.Fprintf(&e.body, "%sif %s >= %s && %s <= %s {\n", indent, valExpr, loGo, valExpr, hiGo)
		return indent + "\t", 1, nil
	case *spec.ContainsPat:
		phrases, ok := e.mod.Phrases[pt.SetName]
		if !ok {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unknown phrase set %q in go_library target", pt.SetName)
		}
		if len(phrases) == 0 {
			fmt.Fprintf(&e.body, "%sif false {\n", indent)
			return indent + "\t", 1, nil
		}
		e.useImport("strings")
		conds := make([]string, len(phrases))
		for i, ph := range phrases {
			conds[i] = fmt.Sprintf("strings.Contains(%s, %q)", valExpr, ph)
		}
		fmt.Fprintf(&e.body, "%sif %s {\n", indent, strings.Join(conds, " || "))
		return indent + "\t", 1, nil
	case *spec.CtorPat:
		return e.emitCtorPattern(valExpr, valType, pt, indent)
	default:
		return "", 0, spec.NewDiag(spec.ErrTarget, pat.PatSpan(), "unsupported pattern %T in go_library target", pat)
	}
}

func (e *libEmitter) emitCtorPattern(valExpr string, valType spec.Type, pt *spec.CtorPat, indent string) (string, int, *spec.Diag) {
	u := e.unwrapAlias(valType)
	choiceName := pt.Qualifier
	if choiceName == "" {
		if nom, ok := u.(*spec.TNominal); ok {
			choiceName = nom.ID.Name
		}
	}

	// User-defined choice.
	if cd, ok := e.choices[choiceName]; ok {
		goName := exportIdent(cd.ID.Name)
		vExp := exportIdent(pt.Name)
		if isNullaryChoice(cd) {
			if len(pt.Args) > 0 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "nullary constructor %s.%s takes no pattern arguments", choiceName, pt.Name)
			}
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
		if vIR == nil {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unknown variant %s.%s", choiceName, pt.Name)
		}
		if len(pt.Args) != len(vIR.Fields) {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "variant %s.%s expects %d pattern args, got %d", choiceName, pt.Name, len(vIR.Fields), len(pt.Args))
		}
		fmt.Fprintf(&e.body, "%sif %s.Tag() == %sTag%s {\n", indent, valExpr, goName, vExp)
		cur := indent + "\t"
		closes := 1
		for fi, argPat := range pt.Args {
			fExp := exportIdent(variantFieldName(vIR.Fields[fi], fi))
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, _ := %s.%s%s()\n%s_ = %s\n", cur, pv, valExpr, vExp, fExp, cur, pv)
			next, c, d := e.emitPattern(pv, vIR.Fields[fi].Type, argPat, cur)
			if d != nil {
				return "", 0, d
			}
			cur = next
			closes += c
		}
		return cur, closes, nil
	}

	// Prelude Option.
	if optTy, ok := u.(*spec.TOption); ok || choiceName == "Option" || (choiceName == "" && (pt.Name == "None" || pt.Name == "Some")) {
		var elemTy spec.Type
		if optTy != nil {
			elemTy = optTy.Elem
		}
		switch pt.Name {
		case "None":
			if len(pt.Args) != 0 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Option.None takes 0 arguments")
			}
			fmt.Fprintf(&e.body, "%sif %s.Tag() == OptionTagNone {\n", indent, valExpr)
			return indent + "\t", 1, nil
		case "Some":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Option.Some takes 1 argument")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.Unwrap(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, elemTy, pt.Args[0], indent+"\t")
			return next, 1 + c, d
		}
	}

	// Prelude Result.
	if resTy, ok := u.(*spec.TResult); ok || choiceName == "Result" || (choiceName == "" && (pt.Name == "Ok" || pt.Name == "Err")) {
		var okTy, errTy spec.Type
		if resTy != nil {
			okTy, errTy = resTy.Ok, resTy.Err
		}
		switch pt.Name {
		case "Ok":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Result.Ok takes 1 argument")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.OkValue(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, okTy, pt.Args[0], indent+"\t")
			return next, 1 + c, d
		case "Err":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Result.Err takes 1 argument")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.ErrValue(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, errTy, pt.Args[0], indent+"\t")
			return next, 1 + c, d
		}
	}

	// Prelude Verdict.
	if choiceName == "Verdict" || (choiceName == "" && (pt.Name == "Grant" || pt.Name == "Deny" || pt.Name == "Defer" || pt.Name == "Escalate")) {
		var targs []spec.Type
		if nom, ok := u.(*spec.TNominal); ok {
			targs = typeArgsOf(nom)
		}
		argTy := func(i int) spec.Type {
			if i < len(targs) {
				return targs[i]
			}
			return nil
		}
		switch pt.Name {
		case "Deny":
			if len(pt.Args) != 0 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Deny takes 0 arguments")
			}
			fmt.Fprintf(&e.body, "%sif %s.Tag() == VerdictTagDeny {\n", indent, valExpr)
			return indent + "\t", 1, nil
		case "Grant":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Grant takes 1 argument")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.GrantValue(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, argTy(0), pt.Args[0], indent+"\t")
			return next, 1 + c, d
		case "Defer":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Defer takes 1 argument")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.DeferValue(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, argTy(1), pt.Args[0], indent+"\t")
			return next, 1 + c, d
		case "Escalate":
			if len(pt.Args) != 1 {
				return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Escalate takes 1 argument")
			}
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.EscalateValue(); ok {\n%s\t_ = %s\n", indent, pv, valExpr, indent, pv)
			next, c, d := e.emitPattern(pv, argTy(2), pt.Args[0], indent+"\t")
			return next, 1 + c, d
		}
	}

	return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "unknown constructor pattern %q in go_library target", pt.Name)
}

func astLitToGo(expr spec.Expr) (string, bool) {
	switch lit := expr.(type) {
	case *spec.BoolLitExpr:
		return strconv.FormatBool(lit.Value), true
	case *spec.IntLitExpr:
		return lit.Raw, true
	case *spec.StringLitExpr:
		return strconv.Quote(lit.Value), true
	default:
		return "", false
	}
}

func (e *libEmitter) emitPrim(x *spec.IRPrim, indent, zeroRet string) (string, *spec.Diag) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, d := e.emitExpr(a, indent, zeroRet)
		if d != nil {
			return "", d
		}
		args[i] = v
	}
	asStr := func(i int) string {
		if i < len(x.Args) && x.Args[i] != nil {
			if nom, ok := e.unwrapAlias(x.Args[i].IRType()).(*spec.TNominal); ok && nom.ID.Name == "Line" {
				return args[i] + ".String()"
			}
		}
		return args[i]
	}
	switch x.Op {
	case "line":
		if len(args) == 1 {
			return fmt.Sprintf("mustLine(%s)", args[0]), nil
		}
	case "parse_line":
		if len(args) == 1 {
			if resTy, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok && e.goType(resTy.Err) == "string" {
				tmp := e.freshTmp()
				lv := e.freshTmp()
				fmt.Fprintf(&e.body, "%svar %s Result[Line, string]\n%sif %s, err := ParseLine(%s); err != nil {\n%s\t%s = Err[Line, string](err.Error())\n%s} else {\n%s\t%s = Ok[Line, string](%s)\n%s}\n",
					indent, tmp, indent, lv, args[0], indent, tmp, indent, indent, tmp, lv, indent)
				return tmp, nil
			}
			tmp := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, err := ParseLine(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
				indent, tmp, args[0], indent, indent, zeroRet, indent)
			return tmp, nil
		}
	case "eq", "==":
		if len(args) == 2 {
			return fmt.Sprintf("(%s == %s)", args[0], args[1]), nil
		}
	case "neq", "!=":
		if len(args) == 2 {
			return fmt.Sprintf("(%s != %s)", args[0], args[1]), nil
		}
	case "lt", "<":
		if len(args) == 2 {
			return fmt.Sprintf("(%s < %s)", args[0], args[1]), nil
		}
	case "lte", "<=":
		if len(args) == 2 {
			return fmt.Sprintf("(%s <= %s)", args[0], args[1]), nil
		}
	case "gt", ">":
		if len(args) == 2 {
			return fmt.Sprintf("(%s > %s)", args[0], args[1]), nil
		}
	case "gte", ">=":
		if len(args) == 2 {
			return fmt.Sprintf("(%s >= %s)", args[0], args[1]), nil
		}
	case "and", "&&":
		if len(args) == 2 {
			return fmt.Sprintf("(%s && %s)", args[0], args[1]), nil
		}
	case "or", "||":
		if len(args) == 2 {
			return fmt.Sprintf("(%s || %s)", args[0], args[1]), nil
		}
	case "not", "!":
		if len(args) == 1 {
			return fmt.Sprintf("(!%s)", args[0]), nil
		}
	case "contains":
		if len(args) == 2 {
			e.useImport("strings")
			return fmt.Sprintf("strings.Contains(%s, %s)", asStr(0), asStr(1)), nil
		}
	case "contains_question":
		if len(args) == 1 {
			e.useImport("strings")
			return fmt.Sprintf("strings.Contains(%s, \"?\")", asStr(0)), nil
		}
	case "len":
		if len(args) == 1 {
			return fmt.Sprintf("uint64(len(%s))", asStr(0)), nil
		}
	case "checked_add":
		if len(args) == 2 {
			return fmt.Sprintf("(%s + %s)", args[0], args[1]), nil
		}
	case "checked_sub":
		if len(args) == 2 {
			return fmt.Sprintf("(%s - %s)", args[0], args[1]), nil
		}
	}
	return "", spec.NewDiag(spec.ErrTarget, x.Span, "unsupported primitive %q in go_library target", x.Op)
}

func (e *libEmitter) constToGo(c *spec.IRConst) string {
	switch c.Kind {
	case spec.ConstUnit:
		return "struct{}{}"
	case spec.ConstBool:
		return strconv.FormatBool(c.Bool)
	case spec.ConstInt:
		if nom, ok := spec.Deref(c.Type).(*spec.TNominal); ok {
			return fmt.Sprintf("%s(%d)", exportIdent(nom.ID.Name), c.Uint)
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
