package codegen

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (e *jsLibEmitter) bindLocal(fariName string) (string, func()) {
	base := jsSafeIdent(fariName)
	if e.localUsed == nil {
		e.localUsed = make(map[string]int)
	}
	if e.localEnv == nil {
		e.localEnv = make(map[string]string)
	}
	prev, hadPrev := e.localEnv[fariName]
	count := e.localUsed[base]
	e.localUsed[base] = count + 1
	jsName := base
	if count > 0 {
		jsName = fmt.Sprintf("%s_%d", base, count+1)
	}
	e.localEnv[fariName] = jsName
	return jsName, func() {
		if hadPrev {
			e.localEnv[fariName] = prev
		} else {
			delete(e.localEnv, fariName)
		}
	}
}

func (e *jsLibEmitter) lookupLocal(fariName string) string {
	if e.localEnv != nil {
		if v, ok := e.localEnv[fariName]; ok {
			return v
		}
	}
	return jsSafeIdent(fariName)
}

func (e *jsLibEmitter) emitRefrain(ref spec.RefrainIR) *spec.Diag {
	e.recordMapSpan(ref.Span)
	prevRet := e.curRet
	e.curRet = ref.Ret
	defer func() { e.curRet = prevRet }()

	prevEnv, prevUsed := e.localEnv, e.localUsed
	e.localEnv = make(map[string]string, len(ref.Args))
	e.localUsed = make(map[string]int, len(ref.Args))
	defer func() {
		e.localEnv, e.localUsed = prevEnv, prevUsed
	}()

	fnName := jsCamelIdent(ref.Name)
	exp := ""
	if ref.Export || ref.IsDecision {
		exp = e.exportPrefix()
		e.addExport(fnName)
	}

	params := make([]string, len(ref.Args))
	for i, a := range ref.Args {
		pn := jsSafeIdent(a.Name)
		if e.localUsed[pn] > 0 {
			pn = fmt.Sprintf("%s_%d", pn, e.localUsed[pn]+1)
		}
		e.localUsed[pn] = 1
		e.localEnv[a.Name] = pn
		params[i] = pn
	}

	if e.opt.JSDoc {
		e.body.WriteString("/**\n")
		for i, a := range ref.Args {
			fmt.Fprintf(&e.body, " * @param {%s} %s\n", e.tsType(a.Type), params[i])
		}
		fmt.Fprintf(&e.body, " * @returns {%s}\n */\n", e.tsType(ref.Ret))
	}

	// Fast path: packed TypedArray LUT for closed pure finite decisions when -table enabled.
	if e.opt.OptimizeTable && e.caps.SupportsSwitchTable && len(ref.Params) == 0 {
		if emitted, d := e.tryEmitJSLUTDecision(ref, fnName, exp, params); d != nil {
			return d
		} else if emitted {
			return nil
		}
	}

	fmt.Fprintf(&e.body, "%sfunction %s(%s) {\n", exp, fnName, strings.Join(params, ", "))
	for i, a := range ref.Args {
		if a.Type != nil {
			chk := e.jsValidateExpr(params[i], a.Type, jsQuote(ref.Name+"."+a.Name))
			if chk != params[i] {
				fmt.Fprintf(&e.body, "  %s = %s;\n", params[i], chk)
			}
		}
	}
	resExpr, exited, d := e.emitExpr(ref.Body, "  ")
	if d != nil {
		return d
	}
	if !exited {
		resExpr = e.convertJSExpr(resExpr, jsExprTypeOf(ref.Body), ref.Ret)
		fmt.Fprintf(&e.body, "  return %s;\n", resExpr)
	}
	e.body.WriteString("}\n\n")
	return nil
}

type jsLUTDim struct {
	paramIdx int
	isBool   bool
	choice   spec.ChoiceDefIR
	card     int
}

func (e *jsLibEmitter) tryEmitJSLUTDecision(ref spec.RefrainIR, fnName, exp string, params []string) (bool, *spec.Diag) {
	cs := jsExtractTopLevelCase(ref.Body)
	if cs == nil || len(cs.Scrutinees) == 0 || len(cs.Arms) == 0 {
		return false, nil
	}
	paramByName := make(map[string]int, len(ref.Args))
	for i, a := range ref.Args {
		paramByName[a.Name] = i
	}
	dims := make([]jsLUTDim, len(cs.Scrutinees))
	total := 1
	for i, s := range cs.Scrutinees {
		varName, ok := jsExprVarName(s)
		if !ok {
			return false, nil
		}
		pIdx, found := paramByName[varName]
		if !found {
			return false, nil
		}
		u := e.unwrapAlias(ref.Args[pIdx].Type)
		switch ty := u.(type) {
		case *spec.TPrim:
			if ty.Kind != spec.PrimBool {
				return false, nil
			}
			hi, lo := bits.Mul(uint(total), 2)
			if hi != 0 || lo > uint(e.maxEnum) || lo > math.MaxInt {
				return false, nil
			}
			total = int(lo)
			dims[i] = jsLUTDim{paramIdx: pIdx, isBool: true, card: 2}
		case *spec.TNominal:
			cd, ok := e.choices[ty.ID.Name]
			if !ok || !isNullaryChoice(cd) || len(cd.Variants) == 0 {
				return false, nil
			}
			hi, lo := bits.Mul(uint(total), uint(len(cd.Variants)))
			if hi != 0 || lo > uint(e.maxEnum) || lo > math.MaxInt {
				return false, nil
			}
			total = int(lo)
			dims[i] = jsLUTDim{paramIdx: pIdx, choice: cd, card: len(cd.Variants)}
		default:
			return false, nil
		}
	}

	armExprs := make([]string, len(cs.Arms))
	for i, arm := range cs.Arms {
		if arm.Guard != nil {
			return false, nil
		}
		lit, ok := e.jsStaticArmExpr(arm.Body, ref.Ret)
		if !ok {
			return false, nil
		}
		armExprs[i] = lit
	}

	dag, ok := e.plan.SwitchDAGFor(cs)
	if !ok || dag == nil {
		dag, _, _ = BuildCaseSwitchDAG(e.mod, cs, e.mod.Profile)
	}
	if dag == nil {
		return false, nil
	}

	palette := make([]string, 0)
	palIdx := make(map[string]int)
	table := make([]int, total)
	coords := make([]int, len(dims))
	for row := 0; row < total; row++ {
		armIdx, ok := evalJSLUTSwitchDAG(dag, dims, coords)
		if !ok || armIdx < 0 || armIdx >= len(armExprs) {
			return false, nil
		}
		lit := armExprs[armIdx]
		pi, exists := palIdx[lit]
		if !exists {
			pi = len(palette)
			palIdx[lit] = pi
			palette = append(palette, lit)
		}
		table[row] = pi
		for d := len(coords) - 1; d >= 0; d-- {
			coords[d]++
			if coords[d] < dims[d].card {
				break
			}
			coords[d] = 0
		}
	}
	if len(palette) > 32767 {
		return false, nil
	}
	typedArr := "Uint8Array"
	if len(palette) > 255 {
		typedArr = "Int16Array"
	}

	tblVals := make([]string, len(table))
	for i, v := range table {
		tblVals[i] = strconv.Itoa(v)
	}
	fmt.Fprintf(&e.body, "const _lutPal_%s = Object.freeze([%s]);\n", fnName, strings.Join(palette, ", "))
	fmt.Fprintf(&e.body, "const _lut_%s = new %s([%s]);\n", fnName, typedArr, strings.Join(tblVals, ", "))
	fmt.Fprintf(&e.body, "%sfunction %s(%s) {\n", exp, fnName, strings.Join(params, ", "))
	for i, a := range ref.Args {
		chk := e.jsValidateExpr(params[i], a.Type, jsQuote(ref.Name+"."+a.Name))
		if chk != params[i] {
			fmt.Fprintf(&e.body, "  %s = %s;\n", params[i], chk)
		}
	}
	idxTerms := make([]string, len(dims))
	stride := 1
	for i := len(dims) - 1; i >= 0; i-- {
		d := dims[i]
		var coordExpr string
		if d.isBool {
			coordExpr = fmt.Sprintf("(%s ? 1 : 0)", params[d.paramIdx])
		} else {
			coordExpr = fmt.Sprintf("(%s._tag - 1)", params[d.paramIdx])
		}
		if stride == 1 {
			idxTerms[i] = coordExpr
		} else {
			idxTerms[i] = fmt.Sprintf("(%s * %d)", coordExpr, stride)
		}
		stride *= d.card
	}
	fmt.Fprintf(&e.body, "  return _lutPal_%s[_lut_%s[%s]];\n}\n\n", fnName, fnName, strings.Join(idxTerms, " + "))
	return true, nil
}

func evalJSLUTSwitchDAG(dag *bounds.SwitchDAG, dims []jsLUTDim, coords []int) (int, bool) {
	idx := dag.Root
	for steps := 0; steps <= len(dag.Nodes); steps++ {
		if idx < 0 || idx >= len(dag.Nodes) {
			return -1, false
		}
		nd := dag.Nodes[idx]
		switch nd.Kind {
		case bounds.SwitchNodeLeaf:
			return nd.ArmIndex, nd.ArmIndex >= 0
		case bounds.SwitchNodeBool:
			if len(nd.Path.Fields) != 0 || nd.Path.Column < 0 || nd.Path.Column >= len(dims) {
				return -1, false
			}
			if coords[nd.Path.Column] == 1 {
				idx = nd.TrueTarget
			} else {
				idx = nd.FalseTarget
			}
		case bounds.SwitchNodeCtor:
			if len(nd.Path.Fields) != 0 || nd.Path.Column < 0 || nd.Path.Column >= len(dims) {
				return -1, false
			}
			vName := dims[nd.Path.Column].choice.Variants[coords[nd.Path.Column]].Name
			next := nd.DefaultTarget
			for _, cc := range nd.CtorCases {
				if !cc.IsTuple && cc.Ctor == vName {
					next = cc.Target
					break
				}
			}
			idx = next
		default:
			return -1, false
		}
	}
	return -1, false
}

func (e *jsLibEmitter) jsStaticArmExpr(expr spec.ExprIR, wantTy spec.Type) (string, bool) {
	for expr != nil {
		switch x := expr.(type) {
		case *spec.IRReturn:
			expr = x.Value
		case *spec.IRSeq:
			if len(x.Steps) == 1 {
				expr = x.Steps[0]
				continue
			}
			return "", false
		case *spec.IRConst:
			switch x.Kind {
			case spec.ConstBool:
				return strconv.FormatBool(x.Bool), true
			case spec.ConstString:
				return jsQuote(x.Str), true
			case spec.ConstInt:
				if e.isU64Type(wantTy) || e.isU64Type(x.Type) {
					return fmt.Sprintf("%dn", x.Uint), true
				}
				return strconv.FormatUint(x.Uint, 10), true
			}
			return "", false
		case *spec.IRCtor:
			if len(x.Args) == 0 {
				if x.Variant == "None" {
					return "None", true
				}
				return jsSafeIdent(x.Variant), true
			}
			return "", false
		default:
			return "", false
		}
	}
	return "", false
}

func jsExtractTopLevelCase(expr spec.ExprIR) *spec.IRCase {
	for expr != nil {
		switch x := expr.(type) {
		case *spec.IRCase:
			return x
		case *spec.IRReturn:
			expr = x.Value
		case *spec.IRSeq:
			if len(x.Steps) == 1 {
				expr = x.Steps[0]
				continue
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

func jsExprVarName(expr spec.ExprIR) (string, bool) {
	switch x := expr.(type) {
	case *spec.IRVar:
		return x.Name, true
	case *spec.IRMove:
		return x.Name, true
	case *spec.IRCopy:
		return x.Name, true
	default:
		return "", false
	}
}

func jsExprTypeOf(expr spec.ExprIR) spec.Type {
	if expr == nil {
		return nil
	}
	return expr.IRType()
}

func (e *jsLibEmitter) convertJSExpr(expr string, actualTy, wantTy spec.Type) string {
	if wantTy == nil || actualTy == nil {
		return expr
	}
	wantU64 := e.isU64Type(wantTy)
	actualU64 := e.isU64Type(actualTy)
	if wantU64 && !actualU64 {
		return fmt.Sprintf("BigInt(%s)", expr)
	}
	if !wantU64 && actualU64 {
		if _, ok := e.jsNumericInfo(wantTy); ok {
			return fmt.Sprintf("Number(%s)", expr)
		}
	}
	return expr
}

func (e *jsLibEmitter) emitExpr(expr spec.ExprIR, indent string) (string, bool, *spec.Diag) {
	if expr == nil {
		return "undefined", false, nil
	}
	switch x := expr.(type) {
	case *spec.IRConst:
		return e.constToJS(x), false, nil
	case *spec.IRVar:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRMove:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRCopy:
		return e.lookupLocal(x.Name), false, nil
	case *spec.IRDrop:
		return "undefined", false, nil
	case *spec.IRReturn:
		val, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		retTy := e.curRet
		if retTy == nil {
			retTy = x.Type
		}
		val = e.convertJSExpr(val, jsExprTypeOf(x.Value), retTy)
		fmt.Fprintf(&e.body, "%sreturn %s;\n", indent, val)
		return "", true, nil
	case *spec.IRLet:
		val, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		if x.Name == "" || x.Name == "_" {
			fmt.Fprintf(&e.body, "%svoid (%s);\n", indent, val)
			return e.emitExpr(x.Body, indent)
		}
		val = e.convertJSExpr(val, jsExprTypeOf(x.Value), x.BindTy)
		ln, restore := e.bindLocal(x.Name)
		defer restore()
		fmt.Fprintf(&e.body, "%sconst %s = %s;\n", indent, ln, val)
		return e.emitExpr(x.Body, indent)
	case *spec.IRSeq:
		last := "undefined"
		for _, s := range x.Steps {
			v, exited, d := e.emitExpr(s, indent)
			if d != nil || exited {
				return "", exited, d
			}
			last = v
		}
		return last, false, nil
	case *spec.IRField:
		tgt, exited, d := e.emitExpr(x.Target, indent)
		if d != nil || exited {
			return "", exited, d
		}
		return fmt.Sprintf("%s[%s]", tgt, jsQuote(x.Field)), false, nil
	case *spec.IRList:
		elems := make([]string, len(x.Elems))
		var elemTy spec.Type
		if sq, ok := e.unwrapAlias(x.Type).(*spec.TSeq); ok {
			elemTy = sq.Elem
		}
		for i, el := range x.Elems {
			v, exited, d := e.emitExpr(el, indent)
			if d != nil || exited {
				return "", exited, d
			}
			elems[i] = e.convertJSExpr(v, jsExprTypeOf(el), elemTy)
		}
		return fmt.Sprintf("Object.freeze([%s])", strings.Join(elems, ", ")), false, nil
	case *spec.IRTuple:
		if len(x.Elems) == 0 {
			return "undefined", false, nil
		}
		elems := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			v, exited, d := e.emitExpr(el, indent)
			if d != nil || exited {
				return "", exited, d
			}
			elems[i] = v
		}
		return fmt.Sprintf("Object.freeze([%s])", strings.Join(elems, ", ")), false, nil
	case *spec.IRRecord:
		assigns := make([]string, len(x.Fields))
		for i, f := range x.Fields {
			v, exited, d := e.emitExpr(f.Value, indent)
			if d != nil || exited {
				return "", exited, d
			}
			assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), v)
		}
		if x.Nominal != nil {
			if _, ok := e.records[x.Nominal.Name]; ok {
				return fmt.Sprintf("create%s({ %s })", jsPascalIdent(x.Nominal.Name), strings.Join(assigns, ", ")), false, nil
			}
		}
		return fmt.Sprintf("Object.freeze({ %s })", strings.Join(assigns, ", ")), false, nil
	case *spec.IRCtor:
		args := make([]string, len(x.Args))
		for i, a := range x.Args {
			v, exited, d := e.emitExpr(a, indent)
			if d != nil || exited {
				return "", exited, d
			}
			args[i] = v
		}
		switch x.Variant {
		case "None":
			return "None", false, nil
		case "Some":
			return fmt.Sprintf("Some(%s)", strings.Join(args, ", ")), false, nil
		case "Ok":
			return fmt.Sprintf("Ok(%s)", strings.Join(args, ", ")), false, nil
		case "Err":
			return fmt.Sprintf("Err(%s)", strings.Join(args, ", ")), false, nil
		}
		vIdent := jsSafeIdent(x.Variant)
		if len(args) == 0 {
			return vIdent, false, nil
		}
		return fmt.Sprintf("%s(%s)", vIdent, strings.Join(args, ", ")), false, nil
	case *spec.IRIf:
		return e.emitIfExpr(x, indent)
	case *spec.IRCase:
		return e.emitCaseViaSwitchDAG(x, indent)
	case *spec.IRPrim:
		return e.emitPrimExpr(x, indent)
	case *spec.IRApply:
		return e.emitApplyExpr(x, indent)
	case *spec.IRClosure:
		return e.emitClosureExpr(x, indent)
	case *spec.IRCoerce:
		v, exited, d := e.emitExpr(x.Value, indent)
		if d != nil || exited {
			return "", exited, d
		}
		fromTy := x.From
		if fromTy == nil {
			fromTy = jsExprTypeOf(x.Value)
		}
		return e.convertJSExpr(v, fromTy, x.To), false, nil
	case *spec.IRFail:
		msg := jsQuote(x.Code)
		if x.Message != nil {
			v, exited, d := e.emitExpr(x.Message, indent)
			if d != nil || exited {
				return "", exited, d
			}
			msg = v
		}
		fmt.Fprintf(&e.body, "%sthrow new FariError(%s, String(%s));\n", indent, jsQuote(x.Code), msg)
		return "", true, nil
	case *spec.IRRepeat:
		ctr := e.freshTmp()
		fmt.Fprintf(&e.body, "%sfor (let %s = 0; %s < %d; %s++) {\n", indent, ctr, ctr, x.Count, ctr)
		_, _, d := e.emitExpr(x.Body, indent+"  ")
		if d != nil {
			return "", false, d
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return "undefined", false, nil
	case *spec.IRBreak:
		fmt.Fprintf(&e.body, "%sbreak;\n", indent)
		return "", true, nil
	case *spec.IRHandle:
		resTmp := e.freshTmp()
		errTmp := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s;\n%stry {\n", indent, resTmp, indent)
		bv, bEx, d := e.emitExpr(x.Body, indent+"  ")
		if d != nil {
			return "", false, d
		}
		if !bEx {
			fmt.Fprintf(&e.body, "%s  %s = %s;\n", indent, resTmp, bv)
		}
		fmt.Fprintf(&e.body, "%s} catch (%s) {\n", indent, errTmp)
		if x.ErrVar != "" {
			en, restore := e.bindLocal(x.ErrVar)
			defer restore()
			fmt.Fprintf(&e.body, "%s  const %s = %s instanceof Error ? %s.message : String(%s);\n", indent, en, errTmp, errTmp, errTmp)
		}
		hv, hEx, d := e.emitExpr(x.Handler, indent+"  ")
		if d != nil {
			return "", false, d
		}
		if !hEx {
			fmt.Fprintf(&e.body, "%s  %s = %s;\n", indent, resTmp, hv)
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return resTmp, false, nil
	default:
		return "", false, spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "unsupported expression %T in js target", expr)
	}
}

func (e *jsLibEmitter) constToJS(x *spec.IRConst) string {
	switch x.Kind {
	case spec.ConstUnit:
		return "undefined"
	case spec.ConstBool:
		return strconv.FormatBool(x.Bool)
	case spec.ConstInt:
		if e.isU64Type(x.Type) {
			return fmt.Sprintf("%dn", x.Uint)
		}
		return strconv.FormatUint(x.Uint, 10)
	case spec.ConstString:
		return jsQuote(x.Str)
	case spec.ConstBytes:
		parts := make([]string, len(x.Bytes))
		for i, b := range x.Bytes {
			parts[i] = strconv.Itoa(int(b))
		}
		return fmt.Sprintf("new Uint8Array([%s])", strings.Join(parts, ", "))
	case spec.ConstGlyphWord:
		parts := make([]string, len(x.Glyphs))
		for i, g := range x.Glyphs {
			parts[i] = strconv.Itoa(int(g))
		}
		return fmt.Sprintf("new Uint16Array([%s])", strings.Join(parts, ", "))
	default:
		return "undefined"
	}
}

func (e *jsLibEmitter) emitIfExpr(x *spec.IRIf, indent string) (string, bool, *spec.Diag) {
	cond, exited, d := e.emitExpr(x.Cond, indent)
	if d != nil || exited {
		return "", exited, d
	}
	resTmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%slet %s;\n%sif (%s) {\n", indent, resTmp, indent, cond)
	tv, tEx, d := e.emitExpr(x.Then, indent+"  ")
	if d != nil {
		return "", false, d
	}
	if !tEx {
		fmt.Fprintf(&e.body, "%s  %s = %s;\n", indent, resTmp, e.convertJSExpr(tv, jsExprTypeOf(x.Then), x.Type))
	}
	fmt.Fprintf(&e.body, "%s} else {\n", indent)
	ev, eEx, d := e.emitExpr(x.Else, indent+"  ")
	if d != nil {
		return "", false, d
	}
	if !eEx {
		fmt.Fprintf(&e.body, "%s  %s = %s;\n", indent, resTmp, e.convertJSExpr(ev, jsExprTypeOf(x.Else), x.Type))
	}
	fmt.Fprintf(&e.body, "%s}\n", indent)
	if tEx && eEx {
		return "", true, nil
	}
	return resTmp, false, nil
}

func (e *jsLibEmitter) emitApplyExpr(x *spec.IRApply, indent string) (string, bool, *spec.Diag) {
	args := make([]string, len(x.Args))
	var calleeRef spec.RefrainIR
	hasRef := false
	if x.FnName != "" {
		calleeRef, hasRef = e.refrains[x.FnName]
	}
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		if hasRef && i < len(calleeRef.Args) {
			v = e.convertJSExpr(v, jsExprTypeOf(a), calleeRef.Args[i].Type)
		}
		args[i] = v
	}
	if x.Callee != nil {
		c, exited, d := e.emitExpr(x.Callee, indent)
		if d != nil || exited {
			return "", exited, d
		}
		return fmt.Sprintf("%s(%s)", c, strings.Join(args, ", ")), false, nil
	}
	return fmt.Sprintf("%s(%s)", jsCamelIdent(x.FnName), strings.Join(args, ", ")), false, nil
}

func (e *jsLibEmitter) emitClosureExpr(x *spec.IRClosure, indent string) (string, bool, *spec.Diag) {
	params := make([]string, len(x.Params))
	restores := make([]func(), len(x.Params))
	for i, p := range x.Params {
		pn, r := e.bindLocal(p.Name)
		params[i] = pn
		restores[i] = r
	}
	defer func() {
		for i := len(restores) - 1; i >= 0; i-- {
			restores[i]()
		}
	}()
	fnTmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%sconst %s = (%s) => {\n", indent, fnTmp, strings.Join(params, ", "))
	bv, exited, d := e.emitExpr(x.Body, indent+"  ")
	if d != nil {
		return "", false, d
	}
	if !exited {
		fmt.Fprintf(&e.body, "%s  return %s;\n", indent, bv)
	}
	fmt.Fprintf(&e.body, "%s};\n", indent)
	return fnTmp, false, nil
}

func (e *jsLibEmitter) emitPrimExpr(x *spec.IRPrim, indent string) (string, bool, *spec.Diag) {
	// Short-circuit boolean operators so RHS statements execute only when needed.
	if (x.Op == "and" || x.Op == "&&") && len(x.Args) == 2 {
		lhs, exited, d := e.emitExpr(x.Args[0], indent)
		if d != nil || exited {
			return "", exited, d
		}
		res := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s = false;\n%sif (%s) {\n", indent, res, indent, lhs)
		rhs, rEx, d := e.emitExpr(x.Args[1], indent+"  ")
		if d != nil {
			return "", false, d
		}
		if !rEx {
			fmt.Fprintf(&e.body, "%s  %s = Boolean(%s);\n", indent, res, rhs)
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return res, false, nil
	}
	if (x.Op == "or" || x.Op == "||") && len(x.Args) == 2 {
		lhs, exited, d := e.emitExpr(x.Args[0], indent)
		if d != nil || exited {
			return "", exited, d
		}
		res := e.freshTmp()
		fmt.Fprintf(&e.body, "%slet %s = true;\n%sif (!(%s)) {\n", indent, res, indent, lhs)
		rhs, rEx, d := e.emitExpr(x.Args[1], indent+"  ")
		if d != nil {
			return "", false, d
		}
		if !rEx {
			fmt.Fprintf(&e.body, "%s  %s = Boolean(%s);\n", indent, res, rhs)
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return res, false, nil
	}

	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent)
		if d != nil || exited {
			return "", exited, d
		}
		args[i] = v
	}
	numPair := func(a, b string, lt, rt spec.Type) (string, string, bool) {
		u64 := e.isU64Type(lt) || e.isU64Type(rt)
		if u64 {
			if !e.isU64Type(lt) {
				a = fmt.Sprintf("BigInt(%s)", a)
			}
			if !e.isU64Type(rt) {
				b = fmt.Sprintf("BigInt(%s)", b)
			}
		}
		return a, b, u64
	}
	switch x.Op {
	case "line", "parse_line":
		if len(args) == 1 {
			if resTy, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok && resTy != nil {
				tmp := e.freshTmp()
				fmt.Fprintf(&e.body, "%slet %s;\n%stry { %s = Ok(parseLine(%s)); } catch (_e) { %s = Err(_e instanceof Error ? _e.message : String(_e)); }\n",
					indent, tmp, indent, tmp, args[0], tmp)
				return tmp, false, nil
			}
			return fmt.Sprintf("parseLine(%s)", args[0]), false, nil
		}
	case "eq", "==":
		if len(args) == 2 {
			return e.emitJSEq(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]), false), false, nil
		}
	case "neq", "!=":
		if len(args) == 2 {
			return e.emitJSEq(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]), true), false, nil
		}
	case "lt", "<", "lte", "<=", "gt", ">", "gte", ">=":
		if len(args) == 2 {
			op := map[string]string{"lt": "<", "<": "<", "lte": "<=", "<=": "<=", "gt": ">", ">": ">", "gte": ">=", ">=": ">="}[x.Op]
			a, b, _ := numPair(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]))
			return fmt.Sprintf("(%s %s %s)", a, op, b), false, nil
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
			return fmt.Sprintf("String(%s).includes(String(%s))", args[0], args[1]), false, nil
		}
	case "contains_question":
		if len(args) == 1 {
			return fmt.Sprintf("String(%s).includes('?')", args[0]), false, nil
		}
	case "len":
		if len(args) == 1 {
			base := fmt.Sprintf("(%s instanceof Uint8Array ? %s.byteLength : typeof %s === 'string' ? _utf8ByteLen(%s) : %s.length)", args[0], args[0], args[0], args[0], args[0])
			if e.isU64Type(x.Type) {
				return fmt.Sprintf("BigInt(%s)", base), false, nil
			}
			return base, false, nil
		}
	case "head":
		if len(args) == 1 {
			return fmt.Sprintf("(%s.length > 0 ? Some(%s[0]) : None)", args[0], args[0]), false, nil
		}
	case "first_of":
		if len(args) == 1 {
			sv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sconst %s = %s;\n%sif (%s.length === 0) throw FariError.range('first_of on empty sequence');\n", indent, sv, args[0], indent, sv)
			return fmt.Sprintf("%s[0]", sv), false, nil
		}
	case "at":
		if len(args) == 2 {
			sv, iv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%sconst %s = %s;\n%sconst %s = Number(%s);\n%sif (%s < 0 || %s >= %s.length) throw FariError.range('index out of bounds');\n",
				indent, sv, args[0], indent, iv, args[1], indent, iv, iv, sv)
			return fmt.Sprintf("%s[%s]", sv, iv), false, nil
		}
	case "get":
		if len(args) == 2 {
			sv, iv := e.freshTmp(), e.freshTmp()
			fmt.Fprintf(&e.body, "%sconst %s = %s;\n%sconst %s = Number(%s);\n", indent, sv, args[0], indent, iv, args[1])
			return fmt.Sprintf("(%s >= 0 && %s < %s.length ? Some(%s[%s]) : None)", iv, iv, sv, sv, iv), false, nil
		}
	case "append":
		if len(args) == 2 {
			return fmt.Sprintf("Object.freeze([...%s, ...%s])", args[0], args[1]), false, nil
		}
	case "fields":
		if len(args) == 1 {
			return fmt.Sprintf("Object.freeze({ ...%s })", args[0]), false, nil
		}
	case "checked_add":
		if len(args) == 2 {
			a, b, u64 := numPair(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]))
			if u64 || e.isU64Type(x.Type) {
				if !u64 {
					a, b = fmt.Sprintf("BigInt(%s)", a), fmt.Sprintf("BigInt(%s)", b)
				}
				return fmt.Sprintf("_checkedAddU64(%s, %s)", a, b), false, nil
			}
			return fmt.Sprintf("_checkedAddSafe(%s, %s)", a, b), false, nil
		}
	case "checked_sub":
		if len(args) == 2 {
			a, b, u64 := numPair(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]))
			if u64 || e.isU64Type(x.Type) {
				if !u64 {
					a, b = fmt.Sprintf("BigInt(%s)", a), fmt.Sprintf("BigInt(%s)", b)
				}
				return fmt.Sprintf("_checkedSubU64(%s, %s)", a, b), false, nil
			}
			return fmt.Sprintf("_checkedSubSafe(%s, %s)", a, b), false, nil
		}
	case "checked_mul":
		if len(args) == 2 {
			a, b, u64 := numPair(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]))
			if u64 || e.isU64Type(x.Type) {
				if !u64 {
					a, b = fmt.Sprintf("BigInt(%s)", a), fmt.Sprintf("BigInt(%s)", b)
				}
				return fmt.Sprintf("_checkedMulU64(%s, %s)", a, b), false, nil
			}
			return fmt.Sprintf("_checkedMulSafe(%s, %s)", a, b), false, nil
		}
	case "checked_div":
		if len(args) == 2 {
			a, b, u64 := numPair(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]))
			if u64 || e.isU64Type(x.Type) {
				if !u64 {
					a, b = fmt.Sprintf("BigInt(%s)", a), fmt.Sprintf("BigInt(%s)", b)
				}
				return fmt.Sprintf("_checkedDivU64(%s, %s)", a, b), false, nil
			}
			return fmt.Sprintf("_checkedDivSafe(%s, %s)", a, b), false, nil
		}
	case "checked_percent":
		if len(args) == 2 {
			a, b, u64 := numPair(args[0], args[1], jsExprTypeOf(x.Args[0]), jsExprTypeOf(x.Args[1]))
			if u64 || e.isU64Type(x.Type) {
				if !u64 {
					a, b = fmt.Sprintf("BigInt(%s)", a), fmt.Sprintf("BigInt(%s)", b)
				}
				return fmt.Sprintf("_checkedDivU64(_checkedMulU64(%s, %s), 100n)", a, b), false, nil
			}
			return fmt.Sprintf("_checkedDivSafe(_checkedMulSafe(%s, %s), 100)", a, b), false, nil
		}
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unsupported primitive %q in js target", x.Op)
}

func (e *jsLibEmitter) emitJSEq(a, b string, lt, rt spec.Type, neg bool) string {
	op := "==="
	if neg {
		op = "!=="
	}
	ul := e.unwrapAlias(lt)
	ur := e.unwrapAlias(rt)
	if tb, ok := ul.(*spec.TBytes); ok && tb.Kind == spec.BytesRaw {
		if neg {
			return fmt.Sprintf("(!_bytesEqual(%s, %s))", a, b)
		}
		return fmt.Sprintf("_bytesEqual(%s, %s)", a, b)
	}
	if nom, ok := ul.(*spec.TNominal); ok {
		if cd, isCh := e.choices[nom.ID.Name]; isCh && isNullaryChoice(cd) {
			return fmt.Sprintf("(%s._tag %s %s._tag)", a, op, b)
		}
	}
	if nom, ok := ur.(*spec.TNominal); ok {
		if cd, isCh := e.choices[nom.ID.Name]; isCh && isNullaryChoice(cd) {
			return fmt.Sprintf("(%s._tag %s %s._tag)", a, op, b)
		}
	}
	if isCompositeJSType(ul) || isCompositeJSType(ur) {
		if neg {
			return fmt.Sprintf("(!_deepEqual(%s, %s))", a, b)
		}
		return fmt.Sprintf("_deepEqual(%s, %s)", a, b)
	}
	if e.isU64Type(lt) || e.isU64Type(rt) {
		if !e.isU64Type(lt) {
			a = fmt.Sprintf("BigInt(%s)", a)
		}
		if !e.isU64Type(rt) {
			b = fmt.Sprintf("BigInt(%s)", b)
		}
	}
	return fmt.Sprintf("(%s %s %s)", a, op, b)
}

func isCompositeJSType(t spec.Type) bool {
	switch t.(type) {
	case *spec.TOption, *spec.TResult, *spec.TTuple, *spec.TRecord, *spec.TSeq:
		return true
	case *spec.TNominal:
		return true
	}
	return false
}

// emitCaseViaSwitchDAG lowers an IRCase directly from its shared BackendPlan SwitchDAG
// into deterministic exhaustive ES2022 switch/if statements.
func (e *jsLibEmitter) emitCaseViaSwitchDAG(cs *spec.IRCase, indent string) (string, bool, *spec.Diag) {
	dag, ok := e.plan.SwitchDAGFor(cs)
	if !ok || dag == nil {
		var diags []*spec.Diag
		dag, _, diags = BuildCaseSwitchDAG(e.mod, cs, e.mod.Profile)
		for _, d := range diags {
			if d != nil && d.Code != spec.ErrShadow {
				return "", false, d
			}
		}
	}
	scrutVars := make([]string, len(cs.Scrutinees))
	scrutTypes := make([]spec.Type, len(cs.Scrutinees))
	for i, s := range cs.Scrutinees {
		v, exited, d := e.emitExpr(s, indent)
		if d != nil || exited {
			return "", exited, d
		}
		sv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sconst %s = %s;\n", indent, sv, v)
		scrutVars[i] = sv
		scrutTypes[i] = jsExprTypeOf(s)
	}
	resTmp := e.freshTmp()
	fmt.Fprintf(&e.body, "%slet %s;\n", indent, resTmp)

	if dag == nil || dag.Root < 0 || dag.Root >= len(dag.Nodes) {
		fmt.Fprintf(&e.body, "%sthrow FariError.runtime('unmatched case');\n", indent)
		return "", true, nil
	}

	if d := e.emitSwitchDAGNode(dag, dag.Root, cs, scrutVars, scrutTypes, map[string]string{}, resTmp, indent); d != nil {
		return "", false, d
	}
	return resTmp, false, nil
}

func (e *jsLibEmitter) emitSwitchDAGNode(
	dag *bounds.SwitchDAG,
	nodeID int,
	cs *spec.IRCase,
	scrutVars []string,
	scrutTypes []spec.Type,
	variantHint map[string]string,
	resTmp string,
	indent string,
) *spec.Diag {
	if nodeID < 0 || nodeID >= len(dag.Nodes) {
		fmt.Fprintf(&e.body, "%sthrow FariError.runtime('unreachable match arm');\n", indent)
		return nil
	}
	nd := dag.Nodes[nodeID]
	switch nd.Kind {
	case bounds.SwitchNodeLeaf:
		if nd.ArmIndex < 0 || nd.ArmIndex >= len(cs.Arms) {
			fmt.Fprintf(&e.body, "%sthrow FariError.runtime('unreachable match arm');\n", indent)
			return nil
		}
		return e.emitCaseArmBody(cs.Arms[nd.ArmIndex], cs.Type, scrutVars, scrutTypes, resTmp, indent)

	case bounds.SwitchNodeGuard:
		if nd.ArmIndex < 0 || nd.ArmIndex >= len(cs.Arms) {
			fmt.Fprintf(&e.body, "%sthrow FariError.runtime('unreachable guard arm');\n", indent)
			return nil
		}
		arm := cs.Arms[nd.ArmIndex]
		fmt.Fprintf(&e.body, "%s{\n", indent)
		restores := e.emitPatternBindings(arm.Patterns, scrutVars, scrutTypes, indent+"  ")
		gExpr, gEx, d := e.emitExpr(arm.Guard, indent+"  ")
		if d != nil {
			for i := len(restores) - 1; i >= 0; i-- {
				restores[i]()
			}
			return d
		}
		if !gEx {
			fmt.Fprintf(&e.body, "%s  if (%s) {\n", indent, gExpr)
			bv, bEx, d := e.emitExpr(arm.Body, indent+"    ")
			if d != nil {
				for i := len(restores) - 1; i >= 0; i-- {
					restores[i]()
				}
				return d
			}
			if !bEx {
				fmt.Fprintf(&e.body, "%s    %s = %s;\n", indent, resTmp, e.convertJSExpr(bv, jsExprTypeOf(arm.Body), cs.Type))
			}
			for i := len(restores) - 1; i >= 0; i-- {
				restores[i]()
			}
			fmt.Fprintf(&e.body, "%s  } else {\n", indent)
			if d := e.emitSwitchDAGNode(dag, nd.FailTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"    "); d != nil {
				return d
			}
			fmt.Fprintf(&e.body, "%s  }\n", indent)
		} else {
			for i := len(restores) - 1; i >= 0; i-- {
				restores[i]()
			}
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return nil

	case bounds.SwitchNodeBool:
		expr, _ := e.resolveSwitchPathJS(nd.Path, scrutVars, scrutTypes, variantHint)
		fmt.Fprintf(&e.body, "%sif (%s) {\n", indent, expr)
		if d := e.emitSwitchDAGNode(dag, nd.TrueTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"  "); d != nil {
			return d
		}
		fmt.Fprintf(&e.body, "%s} else {\n", indent)
		if d := e.emitSwitchDAGNode(dag, nd.FalseTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"  "); d != nil {
			return d
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return nil

	case bounds.SwitchNodeCtor:
		if len(nd.CtorCases) == 1 && nd.CtorCases[0].IsTuple {
			return e.emitSwitchDAGNode(dag, nd.CtorCases[0].Target, cs, scrutVars, scrutTypes, variantHint, resTmp, indent)
		}
		expr, _ := e.resolveSwitchPathJS(nd.Path, scrutVars, scrutTypes, variantHint)
		pathKey := nd.Path.String()
		fmt.Fprintf(&e.body, "%sswitch (%s.tag) {\n", indent, expr)
		for _, cc := range nd.CtorCases {
			fmt.Fprintf(&e.body, "%s  case %s: {\n", indent, jsQuote(cc.Ctor))
			prevHint, hadPrev := variantHint[pathKey]
			variantHint[pathKey] = cc.Ctor
			d := e.emitSwitchDAGNode(dag, cc.Target, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"    ")
			if hadPrev {
				variantHint[pathKey] = prevHint
			} else {
				delete(variantHint, pathKey)
			}
			if d != nil {
				return d
			}
			fmt.Fprintf(&e.body, "%s    break;\n%s  }\n", indent, indent)
		}
		fmt.Fprintf(&e.body, "%s  default: {\n", indent)
		if nd.DefaultTarget >= 0 {
			if d := e.emitSwitchDAGNode(dag, nd.DefaultTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"    "); d != nil {
				return d
			}
		} else {
			fmt.Fprintf(&e.body, "%s    throw FariError.runtime('unmatched choice');\n", indent)
		}
		fmt.Fprintf(&e.body, "%s    break;\n%s  }\n%s}\n", indent, indent, indent)
		return nil

	case bounds.SwitchNodeIntRange:
		expr, ty := e.resolveSwitchPathJS(nd.Path, scrutVars, scrutTypes, variantHint)
		u64 := e.isU64Type(ty)
		lit := func(s string) string {
			if u64 {
				return s + "n"
			}
			// Guard against large interval constants exceeding JS safe int on open domains.
			if bi, ok := new(big.Int).SetString(s, 10); ok && (!bi.IsUint64() || bi.Uint64() > MaxSafeJSInt) {
				u64 = true
				return s + "n"
			}
			return s
		}
		valExpr := expr
		for _, ic := range nd.IntCases {
			_ = lit(ic.Low)
			_ = lit(ic.High)
		}
		if u64 && !e.isU64Type(ty) {
			valExpr = fmt.Sprintf("BigInt(%s)", expr)
		}
		for i, ic := range nd.IntCases {
			kw := "if"
			if i > 0 {
				kw = "} else if"
			}
			var cond string
			if ic.Low == ic.High {
				cond = fmt.Sprintf("%s === %s", valExpr, lit(ic.Low))
			} else {
				cond = fmt.Sprintf("%s >= %s && %s <= %s", valExpr, lit(ic.Low), valExpr, lit(ic.High))
			}
			fmt.Fprintf(&e.body, "%s%s (%s) {\n", indent, kw, cond)
			if d := e.emitSwitchDAGNode(dag, ic.Target, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"  "); d != nil {
				return d
			}
		}
		if len(nd.IntCases) > 0 {
			fmt.Fprintf(&e.body, "%s} else {\n", indent)
			if d := e.emitSwitchDAGNode(dag, nd.DefaultTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"  "); d != nil {
				return d
			}
			fmt.Fprintf(&e.body, "%s}\n", indent)
		} else {
			return e.emitSwitchDAGNode(dag, nd.DefaultTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent)
		}
		return nil

	case bounds.SwitchNodeStringEq:
		expr, _ := e.resolveSwitchPathJS(nd.Path, scrutVars, scrutTypes, variantHint)
		fmt.Fprintf(&e.body, "%sswitch (%s) {\n", indent, expr)
		for _, sc := range nd.StringCases {
			fmt.Fprintf(&e.body, "%s  case %s: {\n", indent, jsQuote(sc.Value))
			if d := e.emitSwitchDAGNode(dag, sc.Target, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"    "); d != nil {
				return d
			}
			fmt.Fprintf(&e.body, "%s    break;\n%s  }\n", indent, indent)
		}
		fmt.Fprintf(&e.body, "%s  default: {\n", indent)
		if d := e.emitSwitchDAGNode(dag, nd.DefaultTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"    "); d != nil {
			return d
		}
		fmt.Fprintf(&e.body, "%s    break;\n%s  }\n%s}\n", indent, indent, indent)
		return nil

	case bounds.SwitchNodeContains:
		expr, _ := e.resolveSwitchPathJS(nd.Path, scrutVars, scrutTypes, variantHint)
		fmt.Fprintf(&e.body, "%sif ((_PHRASES[%s] || []).some((_p) => String(%s).includes(_p))) {\n", indent, jsQuote(nd.SetName), expr)
		if d := e.emitSwitchDAGNode(dag, nd.MatchTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"  "); d != nil {
			return d
		}
		fmt.Fprintf(&e.body, "%s} else {\n", indent)
		if d := e.emitSwitchDAGNode(dag, nd.MissTarget, cs, scrutVars, scrutTypes, variantHint, resTmp, indent+"  "); d != nil {
			return d
		}
		fmt.Fprintf(&e.body, "%s}\n", indent)
		return nil
	}
	return nil
}

func (e *jsLibEmitter) emitCaseArmBody(arm spec.IRCaseArm, caseTy spec.Type, scrutVars []string, scrutTypes []spec.Type, resTmp, indent string) *spec.Diag {
	restores := e.emitPatternBindings(arm.Patterns, scrutVars, scrutTypes, indent)
	defer func() {
		for i := len(restores) - 1; i >= 0; i-- {
			restores[i]()
		}
	}()
	bv, exited, d := e.emitExpr(arm.Body, indent)
	if d != nil {
		return d
	}
	if !exited {
		fmt.Fprintf(&e.body, "%s%s = %s;\n", indent, resTmp, e.convertJSExpr(bv, jsExprTypeOf(arm.Body), caseTy))
	}
	return nil
}

func (e *jsLibEmitter) emitPatternBindings(pats []spec.Pattern, exprs []string, tys []spec.Type, indent string) []func() {
	var restores []func()
	var walk func(p spec.Pattern, expr string, ty spec.Type)
	walk = func(p spec.Pattern, expr string, ty spec.Type) {
		if p == nil {
			return
		}
		u := e.unwrapAlias(ty)
		switch pat := p.(type) {
		case *spec.VarPat:
			if pat.Name == "" || pat.Name == "_" {
				return
			}
			ln, r := e.bindLocal(pat.Name)
			restores = append(restores, r)
			fmt.Fprintf(&e.body, "%sconst %s = %s;\n", indent, ln, expr)
		case *spec.TuplePat:
			var elemTys []spec.Type
			if tt, ok := u.(*spec.TTuple); ok {
				elemTys = tt.Elems
			}
			for i, sub := range pat.Elems {
				var st spec.Type
				if i < len(elemTys) {
					st = elemTys[i]
				}
				walk(sub, fmt.Sprintf("%s[%d]", expr, i), st)
			}
		case *spec.CtorPat:
			switch pat.Name {
			case "Some":
				if len(pat.Args) == 1 {
					var et spec.Type
					if o, ok := u.(*spec.TOption); ok {
						et = o.Elem
					}
					walk(pat.Args[0], expr+".value", et)
				}
			case "Ok":
				if len(pat.Args) == 1 {
					var et spec.Type
					if r, ok := u.(*spec.TResult); ok {
						et = r.Ok
					}
					walk(pat.Args[0], expr+".value", et)
				}
			case "Err":
				if len(pat.Args) == 1 {
					var et spec.Type
					if r, ok := u.(*spec.TResult); ok {
						et = r.Err
					}
					walk(pat.Args[0], expr+".error", et)
				}
			default:
				if nom, ok := u.(*spec.TNominal); ok {
					if cd, ok := e.choices[nom.ID.Name]; ok {
						for _, v := range cd.Variants {
							if v.Name == pat.Name {
								for i, sub := range pat.Args {
									if i < len(v.Fields) {
										walk(sub, fmt.Sprintf("%s[%s]", expr, jsQuote(v.Fields[i].Name)), v.Fields[i].Type)
									}
								}
								break
							}
						}
					}
				}
			}
		}
	}
	for i, p := range pats {
		if i < len(exprs) {
			walk(p, exprs[i], tys[i])
		}
	}
	return restores
}

func (e *jsLibEmitter) resolveSwitchPathJS(path bounds.SwitchPath, scrutVars []string, scrutTypes []spec.Type, variantHint map[string]string) (string, spec.Type) {
	if path.Column < 0 || path.Column >= len(scrutVars) {
		return "undefined", nil
	}
	expr := scrutVars[path.Column]
	ty := scrutTypes[path.Column]
	prefix := bounds.SwitchPath{Column: path.Column}
	for _, fIdx := range path.Fields {
		hint := variantHint[prefix.String()]
		u := e.unwrapAlias(ty)
		switch x := u.(type) {
		case *spec.TTuple:
			expr = fmt.Sprintf("%s[%d]", expr, fIdx)
			if fIdx < len(x.Elems) {
				ty = x.Elems[fIdx]
			} else {
				ty = nil
			}
		case *spec.TOption:
			expr = expr + ".value"
			ty = x.Elem
		case *spec.TResult:
			if hint == "Err" {
				expr = expr + ".error"
				ty = x.Err
			} else if hint == "Ok" {
				expr = expr + ".value"
				ty = x.Ok
			} else {
				expr = fmt.Sprintf("(%s.tag === 'Ok' ? %s.value : %s.error)", expr, expr, expr)
				ty = nil
			}
		case *spec.TNominal:
			if cd, ok := e.choices[x.ID.Name]; ok {
				fieldName := ""
				var ft spec.Type
				if hint != "" {
					for _, v := range cd.Variants {
						if v.Name == hint && fIdx < len(v.Fields) {
							fieldName = v.Fields[fIdx].Name
							ft = v.Fields[fIdx].Type
							break
						}
					}
				}
				if fieldName == "" {
					for _, v := range cd.Variants {
						if fIdx < len(v.Fields) {
							fieldName = v.Fields[fIdx].Name
							ft = v.Fields[fIdx].Type
							break
						}
					}
				}
				if fieldName != "" {
					expr = fmt.Sprintf("%s[%s]", expr, jsQuote(fieldName))
					ty = ft
					prefix.Fields = append(prefix.Fields, fIdx)
					continue
				}
			}
			expr = fmt.Sprintf("%s[%d]", expr, fIdx)
			ty = nil
		default:
			expr = fmt.Sprintf("%s[%d]", expr, fIdx)
			ty = nil
		}
		prefix.Fields = append(prefix.Fields, fIdx)
	}
	return expr, ty
}
