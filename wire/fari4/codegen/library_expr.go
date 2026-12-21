package codegen

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// isReservedGoValueIdent reports whether a lowered Go identifier would collide
// with emitter temporaries/helpers, standard library imports used by emitted
// Go code, or Go's predeclared universe identifiers.
func isReservedGoValueIdent(id string) bool {
	if strings.HasPrefix(id, "f4v") || strings.HasPrefix(id, "f4_") || strings.HasPrefix(id, "fariTable_") {
		return true
	}
	switch id {
	case "err", "init", "boolIdx", "f4ValidateAny", "f4Validatable",
		// Standard library package identifiers imported by emitted Go code.
		"bits", "bytes", "context", "errors", "fmt", "strings", "utf8",
		// Go predeclared constants, types, and built-in functions.
		"true", "false", "iota", "nil",
		"any", "bool", "byte", "comparable", "complex64", "complex128",
		"error", "float32", "float64", "int", "int8", "int16", "int32", "int64",
		"rune", "string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"append", "cap", "clear", "close", "complex", "copy", "delete", "imag",
		"len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover":
		return true
	}
	return false
}

func (e *libEmitter) refrainGoName(name string) string {
	// Only explicit exports belong to a pinned module. Legacy standalone
	// libraries also expose decisions used by their existing Go adapters.
	if ref, ok := e.refrains[name]; ok && !ref.Export && (!ref.IsDecision || e.opt.Link != nil) {
		id := lowerIdent(name)
		if isReservedGoValueIdent(id) {
			return fmt.Sprintf("f4_fn_%x", name)
		}
		return id
	}
	return exportIdent(name)
}

type localBinding struct {
	name, previous string
}

// Allocate once per binding. A match binder named firstId must never capture
// a reference to first_id, even though both lower to firstId. Go declarations
// may outlive their source scope when we flatten nested expressions.
func (e *libEmitter) bindLocal(name string) string {
	id := lowerIdent(name)
	if isReservedGoValueIdent(id) || (e.machineLocals && id != name) {
		id = fmt.Sprintf("f4_local_%x", name)
	}
	if e.usedIDs[id] || e.refrainIDs[id] {
		id = e.freshTmp()
	}
	e.usedIDs[id] = true
	e.bindings = append(e.bindings, localBinding{name, e.localIDs[name]})
	e.localIDs[name] = id
	return id
}

func (e *libEmitter) restoreLocals(depth int) {
	for len(e.bindings) > depth {
		i := len(e.bindings) - 1
		b := e.bindings[i]
		e.bindings = e.bindings[:i]
		e.localIDs[b.name] = b.previous
	}
}

func (e *libEmitter) localIdent(name string) string {
	return e.localIDs[name]
}

func (e *libEmitter) ctorParamIdent(name string) string {
	id := lowerIdent(name)
	if isReservedGoValueIdent(id) {
		return fmt.Sprintf("f4_param_%x", name)
	}
	return id
}

func (e *libEmitter) emitRefrain(ref spec.RefrainIR) *spec.Diag {
	return e.emitRefrainNamed(ref, e.refrainGoName(ref.Name))
}

// A target may keep a decision private behind a narrower public boundary.
func (e *libEmitter) emitRefrainNamed(ref spec.RefrainIR, goName string) *spec.Diag {
	defer e.pushTypeParams(ref.Params)()
	prevRet := e.curRet
	e.curRet = ref.Ret
	defer func() { e.curRet = prevRet }()

	tpDecl := typeParamDecl(ref.Params)
	retTy := e.goType(ref.Ret)
	zeroRet := e.zeroValue(ref.Ret)

	e.localIDs = make(map[string]string)
	e.usedIDs = make(map[string]bool)
	e.bindings = e.bindings[:0]
	params := make([]string, 0, len(ref.Args))
	for _, a := range ref.Args {
		params = append(params, fmt.Sprintf("%s %s", e.bindLocal(a.Name), e.goType(a.Type)))
	}

	if e.opt.OptimizeTable && ref.IsDecision {
		if emitted, d := e.tryEmitTableDecision(ref, goName, params, retTy, zeroRet); d != nil {
			return d
		} else if emitted {
			return nil
		}
	}

	fmt.Fprintf(&e.body, "// %s evaluates the Fari 4 %s %q with checked inbound validation.\nfunc %s%s(%s) (%s, error) {\n",
		goName, refrainKindWord(ref.IsDecision), ref.Name, goName, tpDecl, strings.Join(params, ", "), retTy)
	for _, a := range ref.Args {
		e.emitValidationReturnZero(e.localIdent(a.Name), a.Type, zeroRet, "\t")
	}
	resExpr, exited, d := e.emitExpr(ref.Body, "\t", zeroRet)
	if d != nil {
		return d
	}
	if !exited {
		resExpr = e.convertExpr(resExpr, exprTypeOf(ref.Body), ref.Ret, "\t", zeroRet)
		fmt.Fprintf(&e.body, "\treturn %s, nil\n", e.copyExpr(resExpr, ref.Ret))
	}
	fmt.Fprintf(&e.body, "}\n\n")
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
	if len(ref.Args) == 0 || len(typeParamBinders(ref.Params)) > 0 {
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
		aname := e.localIdent(a.Name)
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
		e.emitValidationReturnZero(e.localIdent(a.Name), a.Type, zeroRet, "\t")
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
		goName := e.typeIdent(cd.ID.Name)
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
		ctorType := goName
		if x.Type != nil {
			ctorType = e.goType(x.Type)
		}
		return fmt.Sprintf("%s{%s}", ctorType, strings.Join(fields, ", ")), true
	case *spec.IRPrim:
		if x.Op == "line" && len(x.Args) == 1 {
			if c, ok := x.Args[0].(*spec.IRConst); ok && c.Kind == spec.ConstString {
				return fmt.Sprintf(e.prelude("@mustLine(%q)"), c.Str), true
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

func isUnitType(t spec.Type) bool {
	if t == nil {
		return false
	}
	in, _ := spec.UnwrapLabel(spec.Deref(t))
	p, ok := in.(*spec.TPrim)
	return ok && p.Kind == spec.PrimUnit
}

func isPureUnitConst(expr spec.ExprIR) bool {
	if expr == nil {
		return true
	}
	c, ok := expr.(*spec.IRConst)
	return ok && c.Kind == spec.ConstUnit
}

func (e *libEmitter) isStringType(t spec.Type) bool {
	if t == nil {
		return false
	}
	tb, ok := e.unwrapAlias(t).(*spec.TBytes)
	return ok && tb.Kind != spec.BytesRaw
}

func (e *libEmitter) convertExpr(expr string, actualTy, wantTy spec.Type, indent, zeroRet string) string {
	if wantTy == nil || actualTy == nil || isNeverType(actualTy) {
		return expr
	}
	wantGo := e.goType(wantTy)
	actualGo := e.goType(actualTy)
	if wantGo == actualGo || wantGo == "any" {
		return expr
	}
	if e.goType(e.unwrapAlias(actualTy)) == e.goType(e.unwrapAlias(wantTy)) {
		return expr
	}
	if e.isUint64Backed(wantTy) && e.isUint64Backed(actualTy) {
		return fmt.Sprintf("%s(%s)", wantGo, expr)
	}
	if (e.isRawBytes(wantTy) && e.isStringType(actualTy)) || (e.isStringType(wantTy) && e.isRawBytes(actualTy)) {
		return fmt.Sprintf("%s(%s)", wantGo, expr)
	}
	e.useImport("errors")
	inTmp := e.freshTmp()
	outTmp := e.freshTmp()
	okTmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%svar %s %s = %s\n%s%s, %s := any(%s).(%s)\n%sif !%s {\n%s\treturn %s, errors.New(\"type refinement mismatch\")\n%s}\n",
		indent, inTmp, actualGo, expr, indent, outTmp, okTmp, inTmp, wantGo, indent, okTmp, indent, zeroRet, indent)
	return outTmp
}

func (e *libEmitter) emitExpr(expr spec.ExprIR, indent, zeroRet string) (string, bool, *spec.Diag) {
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
		valTy := exprTypeOf(x.Value)
		if valTy == nil {
			valTy = x.Type
		}
		retTy := e.curRet
		if retTy == nil {
			retTy = valTy
		}
		val = e.convertExpr(val, valTy, retTy, indent, zeroRet)
		fmt.Fprintf(&e.body, "%sreturn %s, nil\n", indent, e.copyExpr(val, retTy))
		return "", true, nil
	case *spec.IRLet:
		val, exited, d := e.emitExpr(x.Value, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		if x.Name == "" || x.Name == "_" {
			if e.isUint64Backed(x.BindTy) {
				val = fmt.Sprintf("%s(%s)", e.goType(x.BindTy), val)
			}
			fmt.Fprintf(&e.body, "%s_ = %s\n", indent, val)
		} else {
			val = e.convertExpr(val, exprTypeOf(x.Value), x.BindTy, indent, zeroRet)
			defer e.restoreLocals(len(e.bindings))
			ln := e.bindLocal(x.Name)
			if e.isUint64Backed(x.BindTy) {
				// An untyped literal in a short declaration defaults to Go
				// int, which loses the checked UInt range and ABI.
				fmt.Fprintf(&e.body, "%svar %s %s = %s\n", indent, ln, e.goType(x.BindTy), val)
			} else {
				fmt.Fprintf(&e.body, "%s%s := %s\n", indent, ln, val)
			}
			fmt.Fprintf(&e.body, "%s_ = %s\n", indent, ln)
		}
		return e.emitExpr(x.Body, indent, zeroRet)
	case *spec.IRSeq:
		last := "struct{}{}"
		for i, s := range x.Steps {
			v, exited, d := e.emitExpr(s, indent, zeroRet)
			if d != nil || exited {
				return "", exited, d
			}
			// A partially returning if can produce a Unit temporary. A
			// non-final expression still evaluates even when its result is
			// discarded. Explicitly consume it before emitting the next step.
			if i+1 < len(x.Steps) && v != "struct{}{}" && v != "" {
				if t := exprTypeOf(s); e.isUint64Backed(t) {
					v = fmt.Sprintf("%s(%s)", e.goType(t), v)
				}
				fmt.Fprintf(&e.body, "%s_ = %s\n", indent, v)
			}
			last = v
		}
		return last, false, nil
	case *spec.IRField:
		return e.emitFieldExpr(x, indent, zeroRet)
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
			ev = e.convertExpr(ev, exprTypeOf(el), elemTys[i], indent, zeroRet)
			fields[i] = fmt.Sprintf("F%d: %s", i, ev)
		}
		return fmt.Sprintf("%s{%s}", e.goType(&spec.TTuple{Elems: elemTys}), strings.Join(fields, ", ")), false, nil
	case *spec.IRRecord:
		return e.emitRecordExpr(x, indent, zeroRet)
	case *spec.IRCtor:
		return e.emitCtorExpr(x, indent, zeroRet)
	case *spec.IRIf:
		cond, exited, d := e.emitExpr(x.Cond, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		cond = e.convertExpr(cond, exprTypeOf(x.Cond), &spec.TPrim{Kind: spec.PrimBool}, indent, zeroRet)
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
			tv = e.convertExpr(tv, exprTypeOf(x.Then), x.Type, indent+"\t", zeroRet)
			fmt.Fprintf(&e.body, "%s\t%s = %s\n", indent, resVar, tv)
		}
		fmt.Fprintf(&e.body, "%s} else {\n", indent)
		e.body.Write(elseBytes)
		if !elseExited {
			ev = e.convertExpr(ev, exprTypeOf(x.Else), x.Type, indent+"\t", zeroRet)
			fmt.Fprintf(&e.body, "%s\t%s = %s\n", indent, resVar, ev)
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return resVar, false, nil
	case *spec.IRCase:
		return e.emitCaseExpr(x, indent, zeroRet)
	case *spec.IRPrim:
		return e.emitPrim(x, indent, zeroRet)
	case *spec.IRApply:
		if x.Callee != nil {
			return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "indirect closure call not supported in go_library target")
		}
		args := make([]string, len(x.Args))
		for i, a := range x.Args {
			av, exited, d := e.emitExpr(a, indent, zeroRet)
			if d != nil || exited {
				return "", exited, d
			}
			args[i] = av
		}
		fnName := e.refrainGoName(x.FnName)
		if imported := e.external[x.FnName]; imported != "" {
			fnName = imported
		}
		if callee, ok := e.refrains[x.FnName]; ok {
			sub := makeParamSubst(callee.Params, x.TypeArgs)
			if nParams := len(typeParamBinders(callee.Params)); nParams > 0 {
				var gt []string
				for _, ta := range x.TypeArgs {
					if isGoTypeKind(ta.Kind) {
						gt = append(gt, e.goType(ta.Type))
					}
				}
				if len(gt) == nParams {
					fnName = fmt.Sprintf("%s[%s]", fnName, strings.Join(gt, ", "))
				}
			}
			for i := range args {
				if i < len(callee.Args) {
					wantTy := substType(callee.Args[i].Type, sub)
					args[i] = e.convertExpr(args[i], exprTypeOf(x.Args[i]), wantTy, indent, zeroRet)
				}
			}
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := %s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, tmp, fnName, strings.Join(args, ", "), indent, indent, zeroRet, indent)
		return tmp, false, nil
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
		return "", false, spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "unsupported expression %T in go_library target", expr)
	}
}

func (e *libEmitter) emitFieldExpr(x *spec.IRField, indent, zeroRet string) (string, bool, *spec.Diag) {
	tgt, exited, d := e.emitExpr(x.Target, indent, zeroRet)
	if d != nil || exited {
		return "", exited, d
	}
	if _, isRec := e.unwrapAlias(exprTypeOf(x.Target)).(*spec.TRecord); isRec {
		e.useImport("errors")
		mv := e.freshTmp()
		rv := e.freshTmp()
		ok1 := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s := %s\n%s%s, %s := %s[%q]\n%sif !%s {\n%s\treturn %s, errors.New(%q)\n%s}\n",
			indent, mv, tgt, indent, rv, ok1, mv, x.Field, indent, ok1, indent, zeroRet, "missing record field "+x.Field, indent)
		fieldGo := e.goType(x.Type)
		if fieldGo == "any" {
			return rv, false, nil
		}
		vv := e.freshTmp()
		ok2 := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, %s := %s.(%s)\n%sif !%s {\n%s\treturn %s, errors.New(%q)\n%s}\n",
			indent, vv, ok2, rv, fieldGo, indent, ok2, indent, zeroRet, "invalid type for record field "+x.Field, indent)
		return vv, false, nil
	}
	return fmt.Sprintf("%s.%s", tgt, lowerIdent(x.Field)), false, nil
}

func (e *libEmitter) emitRecordExpr(x *spec.IRRecord, indent, zeroRet string) (string, bool, *spec.Diag) {
	if x.Nominal == nil {
		recTy, ok := e.unwrapAlias(x.Type).(*spec.TRecord)
		if !ok {
			return "struct{}{}", false, nil
		}
		if len(x.Fields) == 0 {
			return "map[string]any{}", false, nil
		}
		fieldTypes := make(map[string]spec.Type, len(recTy.Fields))
		for _, f := range recTy.Fields {
			fieldTypes[f.Name] = f.Type
		}
		entries := make([]string, 0, len(x.Fields))
		for _, f := range x.Fields {
			fv, exited, d := e.emitExpr(f.Value, indent, zeroRet)
			if d != nil || exited {
				return "", exited, d
			}
			ft := fieldTypes[f.Name]
			if ft == nil {
				ft = exprTypeOf(f.Value)
			}
			fv = e.convertExpr(fv, exprTypeOf(f.Value), ft, indent, zeroRet)
			if ftGo := e.goType(ft); ftGo != "any" {
				tv := e.freshTmp()
				fmt.Fprintf(&e.body, "%svar %s %s = %s\n", indent, tv, ftGo, fv)
				fv = tv
			}
			entries = append(entries, fmt.Sprintf("%q: %s", f.Name, fv))
		}
		return fmt.Sprintf("map[string]any{%s}", strings.Join(entries, ", ")), false, nil
	}
	byName := make(map[string]spec.ExprIR, len(x.Fields))
	for _, f := range x.Fields {
		if f.Name != "" {
			byName[f.Name] = f.Value
		}
	}
	var ordered []spec.ExprIR
	rd, rdDefined := e.records[x.Nominal.Name]
	if rdDefined && len(byName) == len(rd.Fields) {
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
	nom, hasNom := e.unwrapAlias(x.Type).(*spec.TNominal)
	var sub map[string]spec.Type
	if rdDefined && hasNom {
		sub = makeParamSubst(rd.Params, nom.Args)
	}
	args := make([]string, len(ordered))
	for i, fv := range ordered {
		v, exited, d := e.emitExpr(fv, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		if rdDefined && i < len(rd.Fields) {
			v = e.convertExpr(v, exprTypeOf(fv), substType(rd.Fields[i].Type, sub), indent, zeroRet)
		}
		args[i] = v
	}
	goName := e.typeIdent(x.Nominal.Name)
	if hasNom {
		if rdDefined {
			if nParams := len(typeParamBinders(rd.Params)); nParams > 0 {
				if targs := typeArgsOf(nom); len(targs) >= nParams {
					gt := make([]string, nParams)
					for i := 0; i < nParams; i++ {
						gt[i] = e.goType(targs[i])
					}
					goName = fmt.Sprintf("%s[%s]", goName, strings.Join(gt, ", "))
				}
			}
		} else if x.Nominal.Name == "Ruling" {
			if targs := typeArgsOf(nom); len(targs) >= 4 {
				goName = fmt.Sprintf("%s[%s, %s, %s, %s]", goName,
					e.goType(targs[0]), e.goType(targs[1]), e.goType(targs[2]), e.goType(targs[3]))
			}
		}
	}
	tmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s, err := %s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
		indent, tmp, constructorIdent(goName), strings.Join(args, ", "), indent, indent, zeroRet, indent)
	return tmp, false, nil
}

func (e *libEmitter) ctorSubst(cd spec.ChoiceDefIR, v spec.VariantIR, resTy spec.Type, args []spec.ExprIR) map[string]spec.Type {
	sub := make(map[string]spec.Type)
	if nom, ok := e.unwrapAlias(resTy).(*spec.TNominal); ok {
		if len(v.RetArgs) == len(cd.Params) && len(cd.Params) > 0 && len(nom.Args) == len(cd.Params) {
			for i := range v.RetArgs {
				if isGoTypeKind(cd.Params[i].Kind) && isGoTypeKind(nom.Args[i].Kind) {
					matchTypeBindings(v.RetArgs[i].Type, nom.Args[i].Type, sub)
				}
			}
		} else {
			for k, val := range makeParamSubst(cd.Params, nom.Args) {
				sub[k] = val
			}
		}
	}
	for i := 0; i < len(v.Fields) && i < len(args); i++ {
		matchTypeBindings(v.Fields[i].Type, exprTypeOf(args[i]), sub)
	}
	return sub
}

func (e *libEmitter) validatePreludePayload(val string, actualTy, wantTy spec.Type, indent, zeroRet string) string {
	val = e.convertExpr(val, actualTy, wantTy, indent, zeroRet)
	if wantTy != nil && e.needsValidation(wantTy) {
		pv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s := %s\n", indent, pv, val)
		e.emitValidationReturnZero(pv, wantTy, zeroRet, indent)
		return pv
	}
	return val
}

func (e *libEmitter) emitCtorExpr(x *spec.IRCtor, indent, zeroRet string) (string, bool, *spec.Diag) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = v
	}
	if cd, ok := e.choices[x.Choice.Name]; ok {
		goName := e.typeIdent(cd.ID.Name)
		vExp := exportIdent(x.Variant)
		if isNullaryChoice(cd) {
			return fmt.Sprintf("%s%s", goName, vExp), false, nil
		}
		var vIR *spec.VariantIR
		for i := range cd.Variants {
			if cd.Variants[i].Name == x.Variant {
				vIR = &cd.Variants[i]
				break
			}
		}
		callName := constructorIdent(goName) + vExp
		if vIR != nil {
			sub := e.ctorSubst(cd, *vIR, x.Type, x.Args)
			ctorBinders := choiceCtorBinders(cd, *vIR)
			if len(ctorBinders) > 0 {
				targs := make([]string, 0, len(ctorBinders))
				allFound := true
				for _, b := range ctorBinders {
					if bt, exists := sub[b.Name]; exists && bt != nil {
						targs = append(targs, e.goType(bt))
					} else {
						allFound = false
						break
					}
				}
				if allFound {
					callName = fmt.Sprintf("%s[%s]", callName, strings.Join(targs, ", "))
				}
			}
			for i := range args {
				if i < len(vIR.Fields) {
					args[i] = e.convertExpr(args[i], exprTypeOf(x.Args[i]), substType(vIR.Fields[i].Type, sub), indent, zeroRet)
				}
			}
		}
		tmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s, err := %s(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n",
			indent, tmp, callName, strings.Join(args, ", "), indent, indent, zeroRet, indent)
		return tmp, false, nil
	}

	u := e.unwrapAlias(x.Type)
	if optTy, ok := u.(*spec.TOption); ok || x.Choice.Name == "Option" {
		var elemTy spec.Type
		elemGo := "any"
		if optTy != nil {
			elemTy = optTy.Elem
			elemGo = e.goType(elemTy)
		}
		switch x.Variant {
		case "None":
			if len(args) != 0 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Option.None expects 0 arguments, got %d", len(args))
			}
			return fmt.Sprintf(e.prelude("@None[%s]()"), elemGo), false, nil
		case "Some":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Option.Some expects 1 argument, got %d", len(args))
			}
			pv := e.validatePreludePayload(args[0], exprTypeOf(x.Args[0]), elemTy, indent, zeroRet)
			return fmt.Sprintf(e.prelude("@Some[%s](%s)"), elemGo, pv), false, nil
		}
	}
	if resTy, ok := u.(*spec.TResult); ok || x.Choice.Name == "Result" {
		var okTy, errTy spec.Type
		okGo, errGo := "any", "any"
		if resTy != nil {
			okTy, errTy = resTy.Ok, resTy.Err
			okGo, errGo = e.goType(okTy), e.goType(errTy)
		}
		switch x.Variant {
		case "Ok":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Result.Ok expects 1 argument, got %d", len(args))
			}
			pv := e.validatePreludePayload(args[0], exprTypeOf(x.Args[0]), okTy, indent, zeroRet)
			return fmt.Sprintf(e.prelude("@Ok[%s, %s](%s)"), okGo, errGo, pv), false, nil
		case "Err":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Result.Err expects 1 argument, got %d", len(args))
			}
			pv := e.validatePreludePayload(args[0], exprTypeOf(x.Args[0]), errTy, indent, zeroRet)
			return fmt.Sprintf(e.prelude("@Err[%s, %s](%s)"), okGo, errGo, pv), false, nil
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
			pv := e.validatePreludePayload(args[0], exprTypeOf(x.Args[0]), argTy(0), indent, zeroRet)
			return fmt.Sprintf(e.prelude("@VerdictGrant[%s, %s, %s](%s)"), gGo, wGo, eGo, pv), false, nil
		case "Deny":
			if len(args) != 0 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Deny expects 0 arguments, got %d", len(args))
			}
			return fmt.Sprintf(e.prelude("@VerdictDeny[%s, %s, %s]()"), gGo, wGo, eGo), false, nil
		case "Defer":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Defer expects 1 argument, got %d", len(args))
			}
			pv := e.validatePreludePayload(args[0], exprTypeOf(x.Args[0]), argTy(1), indent, zeroRet)
			return fmt.Sprintf(e.prelude("@VerdictDefer[%s, %s, %s](%s)"), gGo, wGo, eGo, pv), false, nil
		case "Escalate":
			if len(args) != 1 {
				return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "Verdict.Escalate expects 1 argument, got %d", len(args))
			}
			pv := e.validatePreludePayload(args[0], exprTypeOf(x.Args[0]), argTy(2), indent, zeroRet)
			return fmt.Sprintf(e.prelude("@VerdictEscalate[%s, %s, %s](%s)"), gGo, wGo, eGo, pv), false, nil
		}
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unknown choice %q in codegen", x.Choice.Name)
}

func (e *libEmitter) emitCaseExpr(x *spec.IRCase, indent, zeroRet string) (string, bool, *spec.Diag) {
	scVars := make([]string, len(x.Scrutinees))
	scTypes := make([]spec.Type, len(x.Scrutinees))
	for i, s := range x.Scrutinees {
		sv, exited, d := e.emitExpr(s, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
		}
		tmp := e.freshTmp()
		// A numeric literal defaults to Go int in a short declaration.
		// Retain its checked type for comparisons and pattern bindings.
		if c, ok := s.(*spec.IRConst); ok && c.Kind == spec.ConstInt {
			sv = fmt.Sprintf("%s(%s)", e.goType(c.Type), sv)
		}
		fmt.Fprintf(&e.body, "%s%s := %s\n%s_ = %s\n", indent, tmp, sv, indent, tmp)
		scVars[i] = tmp
		if s != nil {
			scTypes[i] = s.IRType()
		}
	}
	if len(x.Arms) == 0 {
		e.useImport("errors")
		fmt.Fprintf(&e.body, "%sreturn %s, errors.New(\"non-exhaustive match\")\n", indent, zeroRet)
		return "", true, nil
	}

	resVar := e.freshTmp()
	matchedVar := e.freshTmp()
	anyArmValue := false
	var armDiag *spec.Diag
	armsBytes := e.captureBody(func() {
		for _, arm := range x.Arms {
			scope := len(e.bindings)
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
					gv = e.convertExpr(gv, exprTypeOf(arm.Guard), &spec.TPrim{Kind: spec.PrimBool}, curIndent, zeroRet)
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
			e.restoreLocals(scope)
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
	e.useImport("errors")
	fmt.Fprintf(&e.body, "%sif !%s {\n%s\treturn %s, errors.New(\"non-exhaustive match\")\n%s}\n",
		indent, matchedVar, indent, zeroRet, indent)
	if !anyArmValue {
		return e.zeroValue(x.Type), false, nil
	}
	return resVar, false, nil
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
			vn := e.bindLocal(pt.Name)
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
	case *spec.TuplePat:
		tt, ok := e.unwrapAlias(valType).(*spec.TTuple)
		if !ok || len(tt.Elems) != len(pt.Elems) {
			return "", 0, spec.NewDiag(spec.ErrTarget, pt.Span, "tuple pattern arity mismatch in go_library target")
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
		goName := e.typeIdent(cd.ID.Name)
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
		var sub map[string]spec.Type
		if nom, ok := u.(*spec.TNominal); ok {
			sub = makeParamSubst(cd.Params, nom.Args)
		}
		cur := indent + "\t"
		closes := 1
		for fi, argPat := range pt.Args {
			fExp := exportIdent(variantFieldName(vIR.Fields[fi], fi))
			pv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s, _ := %s.%s%s()\n%s_ = %s\n", cur, pv, valExpr, vExp, fExp, cur, pv)
			next, c, d := e.emitPattern(pv, substType(vIR.Fields[fi].Type, sub), argPat, cur)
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
			fmt.Fprintf(&e.body, e.prelude("%sif %s.Tag() == @OptionTagNone {\n"), indent, valExpr)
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
			fmt.Fprintf(&e.body, e.prelude("%sif %s.Tag() == @VerdictTagDeny {\n"), indent, valExpr)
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
		// Patterns retain their source spelling in the IR. Go interprets
		// a leading zero as octal, while Fari literals are decimal.
		n, _, d := bounds.ParseUnitLiteral(lit.Raw, lit.Suffix, lit.Span)
		if d != nil {
			return "", false
		}
		return n.String(), true
	case *spec.StringLitExpr:
		return strconv.Quote(lit.Value), true
	default:
		return "", false
	}
}

func (e *libEmitter) constToGo(c *spec.IRConst) string {
	switch c.Kind {
	case spec.ConstUnit:
		return "struct{}{}"
	case spec.ConstBool:
		return strconv.FormatBool(c.Bool)
	case spec.ConstInt:
		if nom, ok := spec.Deref(c.Type).(*spec.TNominal); ok {
			return fmt.Sprintf("%s(%d)", e.typeIdent(nom.ID.Name), c.Uint)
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
