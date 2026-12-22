package profiles

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// irCompileError preserves exact source span information when a P4-referenced
// Fari function uses an unsupported construct or invalid operation.
type irCompileError struct {
	Code ir.DiagCode
	Span ir.Span
	Msg  string
}

func (e *irCompileError) Error() string {
	return e.Msg
}

func newIRCompileError(sp ir.Span, format string, args ...any) error {
	return &irCompileError{
		Code: ir.ErrTarget,
		Span: sp,
		Msg:  fmt.Sprintf(format, args...),
	}
}

// funcEmitter compiles one ir.FuncDecl imperatively into Fn<Name>Checked (returning (Ret, error))
// plus thin wrapper Fn<Name> (preserving backwards-compatible Go signatures for direct callers).
// Statements emit directly into the enclosing Go function body without nested IIFE closures,
// operands are snapshotted strictly left-to-right before evaluating subsequent sub-expressions,
// StmtReturn / ExprReturn always exits the enclosing Fari function, and checked arithmetic/cast
// errors propagate cleanly without panicking inside service/workflow handlers.
type funcEmitter struct {
	c        *emitContext
	fn       ir.FuncDecl
	retT     string
	buf      strings.Builder
	tmpSeq   int
	varSeq   int
	indentLv int
}

func isReservedGoParamIdent(name string) bool {
	if isGoKeyword(name) {
		return true
	}
	switch name {
	case "", "err", "_zero", "_fariRes", "_fariErr",
		// Imported packages in generated types.go:
		"bytes", "sha256", "hex", "json", "errors", "fmt", "io",
		"math", "big", "reflect", "strconv", "strings", "sync", "utf8",
		// Go predeclared types, constants, and built-in functions:
		"bool", "byte", "rune", "string",
		"int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"float32", "float64", "complex64", "complex128",
		"comparable", "any", "error",
		"true", "false", "iota", "nil",
		"append", "cap", "clear", "close", "complex", "copy", "delete",
		"imag", "len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover":
		return true
	default:
		return false
	}
}

func uniqueGoParamIdent(raw string, used map[string]bool) string {
	base := goUnexported(raw)
	if isReservedGoParamIdent(base) {
		base = "p_" + base
	}
	if !used[base] && !isReservedGoParamIdent(base) {
		used[base] = true
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if !used[cand] && !isReservedGoParamIdent(cand) {
			used[cand] = true
			return cand
		}
	}
}

func (c *emitContext) emitCompiledFunc(b *strings.Builder, fn ir.FuncDecl) error {
	goName := "Fn" + goExported(fn.Name)
	checkedName := goName + "Checked"
	var params []string
	var callArgs []string
	varScope := make(map[string]string, len(fn.Params))
	varTypes := make(map[string]*ir.Type, len(fn.Params))
	usedParams := make(map[string]bool, len(fn.Params))
	for _, p := range fn.Params {
		pName := uniqueGoParamIdent(p.Name, usedParams)
		varScope[p.Name] = pName
		varTypes[p.Name] = p.Type
		params = append(params, fmt.Sprintf("%s %s", pName, c.goTypeExpr(p.Type)))
		callArgs = append(callArgs, pName)
	}
	retType := c.goTypeExpr(fn.Return)
	fe := &funcEmitter{
		c:        c,
		fn:       fn,
		retT:     retType,
		indentLv: 1,
	}

	var bodyStr string
	if fn.Body != nil {
		resExpr, terminated, err := fe.emitExpr(fn.Body, varScope, varTypes)
		if err != nil {
			return err
		}
		if !terminated {
			resExpr = fe.adaptGoType(resExpr, fn.Body.Type, fn.Return)
			fe.linef("return %s, nil", resExpr)
		}
		bodyStr = fe.buf.String()
	} else {
		bodyStr = "\treturn _zero, nil\n"
	}

	fmt.Fprintf(b, "// %s is compiled directly from Fari IR function %q with checked Fari semantics.\n", checkedName, fn.Name)
	fmt.Fprintf(b, "func %s(%s) (%s, error) {\n\tvar _zero %s\n\t_ = _zero\n%s}\n\n",
		checkedName, strings.Join(params, ", "), retType, retType, bodyStr)

	fmt.Fprintf(b, "// %s invokes %s and panics only if a direct unchecked Go caller triggers a Fari runtime error.\n", goName, checkedName)
	fmt.Fprintf(b, "func %s(%s) %s {\n\t_fariRes, _fariErr := %s(%s)\n\tif _fariErr != nil {\n\t\tpanic(_fariErr)\n\t}\n\treturn _fariRes\n}\n\n",
		goName, strings.Join(params, ", "), retType, checkedName, strings.Join(callArgs, ", "))
	return nil
}

func (fe *funcEmitter) nextTmp(prefix string) string {
	fe.tmpSeq++
	return fmt.Sprintf("_%s%d", prefix, fe.tmpSeq)
}

func (fe *funcEmitter) nextVar(name string) string {
	fe.varSeq++
	base := goUnexported(name)
	if base == "" {
		base = "v"
	}
	return fmt.Sprintf("_v_%s_%d", base, fe.varSeq)
}

func (fe *funcEmitter) pad() string {
	return strings.Repeat("\t", fe.indentLv)
}

func (fe *funcEmitter) linef(format string, args ...any) {
	fe.buf.WriteString(fe.pad())
	fmt.Fprintf(&fe.buf, format, args...)
	fe.buf.WriteByte('\n')
}

func (fe *funcEmitter) isNeverType(t *ir.Type) bool {
	rt := resolveType(fe.c.prog, t)
	return rt != nil && rt.Kind == ir.TypeNever
}

// adaptGoType converts a compiled Go expression between underlying primitives/slices and
// nominal Go defined type aliases (e.g. string <-> Label) when Fari types match structurally.
func (fe *funcEmitter) adaptGoType(expr string, fromT, toT *ir.Type) string {
	if toT == nil || expr == "" || expr == "nil" {
		return expr
	}
	toGo := fe.c.goTypeExpr(toT)
	if fromT != nil && fe.c.goTypeExpr(fromT) == toGo {
		return expr
	}
	toRT := resolveType(fe.c.prog, toT)
	if toRT == nil {
		return expr
	}
	fromRT := resolveType(fe.c.prog, fromT)
	if fromRT != nil && fromRT.Kind != toRT.Kind {
		return expr
	}
	switch toRT.Kind {
	case ir.TypeBool, ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeFloat64, ir.TypeTimestamp, ir.TypeDuration,
		ir.TypeUtf8, ir.TypeBytes:
		return fmt.Sprintf("%s(%s)", toGo, expr)
	case ir.TypeRecord, ir.TypeChoice:
		if fromRT != nil && (fromRT == toRT || (resolveDeclGoName(fe.c.prog, fromT, fromRT.Name) != "" &&
			resolveDeclGoName(fe.c.prog, fromT, fromRT.Name) == resolveDeclGoName(fe.c.prog, toT, toRT.Name))) {
			return fmt.Sprintf("%s(%s)", toGo, expr)
		}
	case ir.TypeTuple:
		if fromRT != nil && len(fromRT.Elems) == len(toRT.Elems) {
			same := true
			for i := range toRT.Elems {
				if fe.c.goTypeExpr(fromRT.Elems[i]) != fe.c.goTypeExpr(toRT.Elems[i]) {
					same = false
					break
				}
			}
			if same {
				return fmt.Sprintf("%s(%s)", toGo, expr)
			}
		}
	case ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypeArena:
		if fromRT != nil && fromRT.Elem != nil && toRT.Elem != nil &&
			fe.c.goTypeExpr(fromRT.Elem) == fe.c.goTypeExpr(toRT.Elem) {
			return fmt.Sprintf("%s(%s)", toGo, expr)
		}
	case ir.TypeMap:
		if fromRT != nil && fromRT.Key != nil && toRT.Key != nil && fromRT.Elem != nil && toRT.Elem != nil &&
			fe.c.goTypeExpr(fromRT.Key) == fe.c.goTypeExpr(toRT.Key) &&
			fe.c.goTypeExpr(fromRT.Elem) == fe.c.goTypeExpr(toRT.Elem) {
			return fmt.Sprintf("%s(%s)", toGo, expr)
		}
	case ir.TypePQueue:
		if fromRT != nil && fromRT.Elem != nil && toRT.Elem != nil &&
			fromRT.Order == toRT.Order &&
			fe.c.goTypeExpr(fromRT.Elem) == fe.c.goTypeExpr(toRT.Elem) &&
			((fromRT.Priority == nil && toRT.Priority == nil) ||
				(fromRT.Priority != nil && toRT.Priority != nil &&
					fe.c.goTypeExpr(fromRT.Priority) == fe.c.goTypeExpr(toRT.Priority))) {
			return fmt.Sprintf("%s(%s)", toGo, expr)
		}
	}
	return expr
}

// emitOperand evaluates e and snapshots non-constant values into a fresh temporary variable
// so subsequent sub-expressions (such as a block mutating a local variable) cannot retroactively
// alter the already-evaluated value.
func (fe *funcEmitter) emitOperand(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type, prefix string) (string, bool, error) {
	val, term, err := fe.emitExpr(e, vars, varTypes)
	if err != nil || term {
		return "", term, err
	}
	if e == nil || e.Kind == ir.ExprConst || e.Kind == ir.ExprOptionNone || e.Kind == ir.ExprDrop {
		return val, false, nil
	}
	tmp := fe.nextTmp(prefix)
	fe.linef("%s := %s", tmp, val)
	return tmp, false, nil
}

func (fe *funcEmitter) emitExpr(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	if e == nil {
		return "", false, newIRCompileError(fe.fn.Span, "unexpected nil expression in P4 function %q", fe.fn.Name)
	}
	switch e.Kind {
	case ir.ExprConst:
		s, err := fe.emitConst(e)
		return s, false, err

	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if e.Value != nil {
			return fe.emitExpr(e.Value, vars, varTypes)
		}
		if mapped, ok := vars[e.Name]; ok {
			return mapped, false, nil
		}
		return "", false, newIRCompileError(e.Span, "unbound variable %q in P4 function %q", e.Name, fe.fn.Name)

	case ir.ExprField:
		if e.Target == nil {
			return "", false, newIRCompileError(e.Span, "field access %q requires target in P4 function %q", e.Field, fe.fn.Name)
		}
		tgt, term, err := fe.emitExpr(e.Target, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		return fmt.Sprintf("(%s).%s", tgt, goExported(e.Field)), false, nil

	case ir.ExprRecord:
		recType := e.Type
		if recType == nil && e.TypeName != "" {
			recType = ir.TNamed(e.TypeName)
		}
		tName := fe.c.goTypeExpr(recType)
		if tName == "struct{}" && e.TypeName != "" {
			tName = goExported(e.TypeName)
		}
		recDecl := resolveRecordType(fe.c.prog, recType)
		fieldTypes := make(map[string]*ir.Type)
		if recDecl != nil {
			for _, df := range recDecl.Fields {
				fieldTypes[df.Name] = df.Type
			}
		}
		var parts []string
		for _, f := range e.Fields {
			fv, term, err := fe.emitOperand(f.Value, vars, varTypes, "rf")
			if err != nil || term {
				return "", term, err
			}
			fv = fe.adaptGoType(fv, exprTypeOf(fe.c.prog, f.Value, varTypes), fieldTypes[f.Name])
			parts = append(parts, fmt.Sprintf("%s: %s", goExported(f.Name), fv))
		}
		tmp := fe.nextTmp("rec")
		fe.linef("%s := %s{%s}", tmp, tName, strings.Join(parts, ", "))
		return tmp, false, nil

	case ir.ExprRecordUpdate:
		if e.Target == nil {
			return "", false, newIRCompileError(e.Span, "record update requires target in P4 function %q", fe.fn.Name)
		}
		tgt, term, err := fe.emitOperand(e.Target, vars, varTypes, "rb")
		if err != nil || term {
			return "", term, err
		}
		recType := e.Type
		if recType == nil {
			recType = exprTypeOf(fe.c.prog, e.Target, varTypes)
		}
		recDecl := resolveRecordType(fe.c.prog, recType)
		fieldTypes := make(map[string]*ir.Type)
		if recDecl != nil {
			for _, df := range recDecl.Fields {
				fieldTypes[df.Name] = df.Type
			}
		}
		type fieldUpdate struct {
			goName string
			val    string
		}
		updates := make([]fieldUpdate, 0, len(e.Fields))
		for _, f := range e.Fields {
			fv, fTerm, err := fe.emitOperand(f.Value, vars, varTypes, "ru")
			if err != nil || fTerm {
				return "", fTerm, err
			}
			fv = fe.adaptGoType(fv, exprTypeOf(fe.c.prog, f.Value, varTypes), fieldTypes[f.Name])
			updates = append(updates, fieldUpdate{goName: goExported(f.Name), val: fv})
		}
		tmp := fe.nextTmp("rec")
		fe.linef("%s := %s", tmp, tgt)
		for _, u := range updates {
			fe.linef("%s.%s = %s", tmp, u.goName, u.val)
		}
		return tmp, false, nil

	case ir.ExprChoice:
		return fe.emitChoiceExpr(e, vars, varTypes)

	case ir.ExprSeqLit:
		tName := fe.c.goTypeExpr(e.Type)
		var elemT *ir.Type
		if rt := resolveType(fe.c.prog, e.Type); rt != nil && rt.Kind == ir.TypeSeq {
			elemT = rt.Elem
		}
		var elems []string
		for _, a := range e.Args {
			ev, term, err := fe.emitOperand(a, vars, varTypes, "se")
			if err != nil || term {
				return "", term, err
			}
			ev = fe.adaptGoType(ev, exprTypeOf(fe.c.prog, a, varTypes), elemT)
			elems = append(elems, ev)
		}
		tmp := fe.nextTmp("seq")
		fe.linef("%s := %s{%s}", tmp, tName, strings.Join(elems, ", "))
		if rt := resolveType(fe.c.prog, e.Type); rt != nil {
			if rt.Min > 0 {
				fe.linef("if uint64(len(%s)) < %d { return _zero, NewAppError(ErrCodeValidation, 400, false, \"sequence length below min %d\") }", tmp, rt.Min, rt.Min)
			}
			if rt.Max > 0 {
				fe.linef("if uint64(len(%s)) > %d { return _zero, NewAppError(ErrCodeValidation, 400, false, \"sequence length exceeds max %d\") }", tmp, rt.Max, rt.Max)
			}
		}
		return tmp, false, nil

	case ir.ExprTuple:
		tName := fe.c.goTypeExpr(e.Type)
		tupRT := resolveType(fe.c.prog, e.Type)
		var parts []string
		for i, a := range e.Args {
			av, term, err := fe.emitOperand(a, vars, varTypes, "te")
			if err != nil || term {
				return "", term, err
			}
			if tupRT != nil && tupRT.Kind == ir.TypeTuple && i < len(tupRT.Elems) {
				av = fe.adaptGoType(av, exprTypeOf(fe.c.prog, a, varTypes), tupRT.Elems[i])
			}
			parts = append(parts, fmt.Sprintf("F%d: %s", i, av))
		}
		tmp := fe.nextTmp("tup")
		fe.linef("%s := %s{%s}", tmp, tName, strings.Join(parts, ", "))
		return tmp, false, nil

	case ir.ExprTupleIndex:
		if e.Target == nil {
			return "", false, newIRCompileError(e.Span, "tuple index requires target in P4 function %q", fe.fn.Name)
		}
		tgt, term, err := fe.emitExpr(e.Target, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		return fmt.Sprintf("(%s).F%d", tgt, e.Index), false, nil

	case ir.ExprDrop:
		return "struct{}{}", false, nil

	case ir.ExprUnary:
		return fe.emitUnary(e, vars, varTypes)

	case ir.ExprBinary:
		return fe.emitBinary(e, vars, varTypes)

	case ir.ExprIf:
		if e.Cond == nil || e.Then == nil {
			return "", false, newIRCompileError(e.Span, "if expression requires cond and then branch in P4 function %q", fe.fn.Name)
		}
		cond, term, err := fe.emitExpr(e.Cond, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		if fe.isNeverType(e.Type) {
			fe.linef("if %s {", cond)
			fe.indentLv++
			if _, _, err := fe.emitExpr(e.Then, cloneVarScope(vars), cloneTypeScope(varTypes)); err != nil {
				return "", false, err
			}
			fe.indentLv--
			if e.Else != nil {
				fe.linef("} else {")
				fe.indentLv++
				if _, _, err := fe.emitExpr(e.Else, cloneVarScope(vars), cloneTypeScope(varTypes)); err != nil {
					return "", false, err
				}
				fe.indentLv--
			}
			fe.linef("}")
			return "", true, nil
		}
		retT := fe.c.goTypeExpr(e.Type)
		tmp := fe.nextTmp("if")
		fe.linef("var %s %s", tmp, retT)
		fe.linef("if %s {", cond)
		fe.indentLv++
		th, thTerm, err := fe.emitExpr(e.Then, cloneVarScope(vars), cloneTypeScope(varTypes))
		if err != nil {
			return "", false, err
		}
		if !thTerm {
			th = fe.adaptGoType(th, e.Then.Type, e.Type)
			fe.linef("%s = %s", tmp, th)
		}
		fe.indentLv--
		elTerm := false
		if e.Else != nil {
			fe.linef("} else {")
			fe.indentLv++
			el, eT, err := fe.emitExpr(e.Else, cloneVarScope(vars), cloneTypeScope(varTypes))
			if err != nil {
				return "", false, err
			}
			elTerm = eT
			if !elTerm {
				el = fe.adaptGoType(el, e.Else.Type, e.Type)
				fe.linef("%s = %s", tmp, el)
			}
			fe.indentLv--
		}
		fe.linef("}")
		return tmp, thTerm && elTerm, nil

	case ir.ExprLet:
		if e.Value == nil {
			return "", false, newIRCompileError(e.Span, "let expression %q requires value in P4 function %q", e.Name, fe.fn.Name)
		}
		val, term, err := fe.emitExpr(e.Value, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		nextVars := cloneVarScope(vars)
		nextTypes := cloneTypeScope(varTypes)
		vIdent := fe.nextVar(e.Name)
		nextVars[e.Name] = vIdent
		declT := exprTypeOf(fe.c.prog, e.Value, varTypes)
		if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
			declT = e.TypeArgs[0]
		}
		nextTypes[e.Name] = declT
		if declT != nil && !fe.isNeverType(declT) {
			val = fe.adaptGoType(val, exprTypeOf(fe.c.prog, e.Value, varTypes), declT)
			fe.linef("var %s %s = %s", vIdent, fe.c.goTypeExpr(declT), val)
		} else {
			fe.linef("%s := %s", vIdent, val)
		}
		fe.linef("_ = %s", vIdent)
		if e.Body == nil {
			return "struct{}{}", false, nil
		}
		return fe.emitExpr(e.Body, nextVars, nextTypes)

	case ir.ExprBlock:
		return fe.emitBlock(e, vars, varTypes)

	case ir.ExprCall:
		callee := fe.c.prog.LookupFunc(e.Name)
		if callee == nil {
			return "", false, newIRCompileError(e.Span, "call to unknown function %q in P4 function %q", e.Name, fe.fn.Name)
		}
		if len(e.Args) != len(callee.Params) {
			return "", false, newIRCompileError(e.Span, "call to %q expects %d arg(s), got %d", e.Name, len(callee.Params), len(e.Args))
		}
		var args []string
		for i, a := range e.Args {
			av, term, err := fe.emitOperand(a, vars, varTypes, "arg")
			if err != nil || term {
				return "", term, err
			}
			av = fe.adaptGoType(av, exprTypeOf(fe.c.prog, a, varTypes), callee.Params[i].Type)
			args = append(args, av)
		}
		tmp := fe.nextTmp("call")
		errTmp := fe.nextTmp("err")
		fe.linef("%s, %s := Fn%sChecked(%s)", tmp, errTmp, goExported(e.Name), strings.Join(args, ", "))
		fe.linef("if %s != nil { return _zero, %s }", errTmp, errTmp)
		return tmp, false, nil

	case ir.ExprCast:
		return fe.emitCast(e, vars, varTypes)

	case ir.ExprOptionNone:
		if e.Type != nil {
			return fmt.Sprintf("((%s)(nil))", fe.c.goTypeExpr(e.Type)), false, nil
		}
		return "nil", false, nil

	case ir.ExprOptionSome:
		if e.Value == nil {
			return "", false, newIRCompileError(e.Span, "Some(...) requires value in P4 function %q", fe.fn.Name)
		}
		val, term, err := fe.emitExpr(e.Value, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		elemType := exprTypeOf(fe.c.prog, e.Value, varTypes)
		if e.Type != nil {
			if optRT := resolveType(fe.c.prog, e.Type); optRT != nil && optRT.Kind == ir.TypeOption && optRT.Elem != nil {
				val = fe.adaptGoType(val, elemType, optRT.Elem)
				elemType = optRT.Elem
			}
		}
		if elemType == nil {
			return "", false, newIRCompileError(e.Span, "Some(...) requires resolved element type in P4 function %q", fe.fn.Name)
		}
		elemT := fe.c.goTypeExpr(elemType)
		tmp := fe.nextTmp("some")
		fe.linef("var %s %s = %s", tmp, elemT, val)
		return "&" + tmp, false, nil

	case ir.ExprOptionIsSome:
		tgt := e.Target
		if tgt == nil {
			tgt = e.Value
		}
		if tgt == nil {
			return "", false, newIRCompileError(e.Span, "is_some requires target in P4 function %q", fe.fn.Name)
		}
		if tgt.Kind == ir.ExprOptionNone {
			return "false", false, nil
		}
		v, term, err := fe.emitExpr(tgt, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		return fmt.Sprintf("((%s) != nil)", v), false, nil

	case ir.ExprOptionUnwrapOr:
		if e.Target == nil {
			return "", false, newIRCompileError(e.Span, "unwrap_or requires option target in P4 function %q", fe.fn.Name)
		}
		if e.Value == nil {
			return "", false, newIRCompileError(e.Span, "unwrap_or requires fallback value in P4 function %q", fe.fn.Name)
		}
		outType := e.Type
		if outType == nil {
			if tgtRT := resolveType(fe.c.prog, exprTypeOf(fe.c.prog, e.Target, varTypes)); tgtRT != nil && tgtRT.Kind == ir.TypeOption {
				outType = tgtRT.Elem
			}
		}
		if outType == nil {
			outType = exprTypeOf(fe.c.prog, e.Value, varTypes)
		}
		if outType == nil {
			return "", false, newIRCompileError(e.Span, "unwrap_or requires resolved result type in P4 function %q", fe.fn.Name)
		}
		if e.Target.Kind == ir.ExprOptionNone {
			fbVar, fTerm, err := fe.emitOperand(e.Value, vars, varTypes, "fb")
			if err != nil || fTerm {
				return "", fTerm, err
			}
			return fe.adaptGoType(fbVar, exprTypeOf(fe.c.prog, e.Value, varTypes), outType), false, nil
		}
		// Match eval/eval.go:660-672: evaluate target first, then unconditionally evaluate
		// fallback so any error or mutation in fallback propagates even when target is Some.
		optVar, term, err := fe.emitOperand(e.Target, vars, varTypes, "opt")
		if err != nil || term {
			return "", term, err
		}
		fbVar, fTerm, err := fe.emitOperand(e.Value, vars, varTypes, "fb")
		if err != nil || fTerm {
			return "", fTerm, err
		}
		retT := fe.c.goTypeExpr(outType)
		fbVar = fe.adaptGoType(fbVar, exprTypeOf(fe.c.prog, e.Value, varTypes), outType)
		resVar := fe.nextTmp("uor")
		fe.linef("var %s %s", resVar, retT)
		fe.linef("if %s != nil {", optVar)
		fe.indentLv++
		var optElemT *ir.Type
		if tgtRT := resolveType(fe.c.prog, exprTypeOf(fe.c.prog, e.Target, varTypes)); tgtRT != nil && tgtRT.Kind == ir.TypeOption {
			optElemT = tgtRT.Elem
		}
		fe.linef("%s = %s", resVar, fe.adaptGoType("*"+optVar, optElemT, outType))
		fe.indentLv--
		fe.linef("} else {")
		fe.indentLv++
		fe.linef("%s = %s", resVar, fbVar)
		fe.indentLv--
		fe.linef("}")
		return resVar, false, nil

	case ir.ExprResultOk:
		if e.Value == nil {
			return "", false, newIRCompileError(e.Span, "Ok(...) requires value in P4 function %q", fe.fn.Name)
		}
		val, term, err := fe.emitExpr(e.Value, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		if resRT := resolveType(fe.c.prog, e.Type); resRT != nil && resRT.Kind == ir.TypeResult {
			val = fe.adaptGoType(val, exprTypeOf(fe.c.prog, e.Value, varTypes), resRT.Elem)
		}
		return fmt.Sprintf("%s{IsOk: true, Ok: %s}", fe.c.goTypeExpr(e.Type), val), false, nil

	case ir.ExprResultErr:
		if e.Value == nil {
			return "", false, newIRCompileError(e.Span, "Err(...) requires value in P4 function %q", fe.fn.Name)
		}
		val, term, err := fe.emitExpr(e.Value, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		if resRT := resolveType(fe.c.prog, e.Type); resRT != nil && resRT.Kind == ir.TypeResult {
			val = fe.adaptGoType(val, exprTypeOf(fe.c.prog, e.Value, varTypes), resRT.Err)
		}
		return fmt.Sprintf("%s{IsOk: false, Err: %s}", fe.c.goTypeExpr(e.Type), val), false, nil

	case ir.ExprPropagate:
		if e.Value == nil {
			return "", false, newIRCompileError(e.Span, "`?` requires Result operand in P4 function %q", fe.fn.Name)
		}
		fnRetRT := resolveType(fe.c.prog, fe.fn.Return)
		if fnRetRT == nil || fnRetRT.Kind != ir.TypeResult {
			return "", false, newIRCompileError(e.Span, "`?` requires enclosing function %q to return Result", fe.fn.Name)
		}
		valRT := resolveType(fe.c.prog, exprTypeOf(fe.c.prog, e.Value, varTypes))
		if valRT == nil || valRT.Kind != ir.TypeResult {
			return "", false, newIRCompileError(e.Span, "`?` requires Result operand in P4 function %q", fe.fn.Name)
		}
		rv, term, err := fe.emitOperand(e.Value, vars, varTypes, "prop")
		if err != nil || term {
			return "", term, err
		}
		errExpr := fe.adaptGoType(rv+".Err", valRT.Err, fnRetRT.Err)
		fe.linef("if !%s.IsOk { return %s{IsOk: false, Err: %s}, nil }", rv, fe.retT, errExpr)
		return rv + ".Ok", false, nil

	case ir.ExprStringOp:
		return fe.emitStringOp(e, vars, varTypes)

	case ir.ExprCollectionOp:
		return fe.emitCollOp(e, vars, varTypes)

	case ir.ExprMatch:
		return fe.emitMatch(e, vars, varTypes)

	case ir.ExprReturn:
		if e.Value == nil {
			fe.linef("return _zero, nil")
			return "", true, nil
		}
		val, term, err := fe.emitExpr(e.Value, vars, varTypes)
		if err != nil || term {
			return "", term, err
		}
		val = fe.adaptGoType(val, exprTypeOf(fe.c.prog, e.Value, varTypes), fe.fn.Return)
		fe.linef("return %s, nil", val)
		return "", true, nil

	default:
		return "", false, newIRCompileError(e.Span, "unsupported IR expression kind %q in P4 function %q", e.Kind, fe.fn.Name)
	}
}

func resolveDeclGoName(prog *ir.Program, t *ir.Type, fallbackName string) string {
	cur := t
	lastName := fallbackName
	seen := make(map[string]bool)
	for cur != nil {
		if cur.Kind == ir.TypeChoice || cur.Kind == ir.TypeRecord {
			if cur.Name != "" {
				return goExported(cur.Name)
			}
			if lastName != "" {
				return goExported(lastName)
			}
			return ""
		}
		if cur.Kind != ir.TypeNamed || cur.Name == "" || seen[cur.Name] {
			break
		}
		seen[cur.Name] = true
		lastName = cur.Name
		if prog == nil {
			break
		}
		td := prog.LookupType(cur.Name)
		if td == nil {
			break
		}
		cur = td.Body
	}
	if lastName != "" {
		return goExported(lastName)
	}
	return ""
}

func (fe *funcEmitter) emitChoiceExpr(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	choiceType := e.Type
	if choiceType == nil && e.TypeName != "" {
		choiceType = ir.TNamed(e.TypeName)
	}
	ct := resolveType(fe.c.prog, choiceType)
	if ct == nil || ct.Kind != ir.TypeChoice {
		return "", false, newIRCompileError(e.Span, "cannot resolve choice type %q for variant %q in P4 function %q", e.TypeName, e.Variant, fe.fn.Name)
	}
	var vDecl *ir.VariantDecl
	for i := range ct.Variants {
		if ct.Variants[i].Name == e.Variant {
			vDecl = &ct.Variants[i]
			break
		}
	}
	if vDecl == nil {
		return "", false, newIRCompileError(e.Span, "unknown choice variant %s.%s in P4 function %q", e.TypeName, e.Variant, fe.fn.Name)
	}
	tName := fe.c.goTypeExpr(choiceType)
	if tName == "struct{}" && e.TypeName != "" {
		tName = goExported(e.TypeName)
	}
	if len(vDecl.Fields) == 0 {
		if len(e.Fields) > 0 || len(e.Args) > 0 {
			return "", false, newIRCompileError(e.Span, "unit choice variant %s.%s does not accept payload arguments", e.TypeName, e.Variant)
		}
		return fmt.Sprintf("%s{Tag: %q}", tName, e.Variant), false, nil
	}
	declGoName := resolveDeclGoName(fe.c.prog, choiceType, e.TypeName)
	if declGoName == "" {
		declGoName = tName
	}
	vStruct := declGoName + goExported(e.Variant) + "Payload"
	var parts []string
	switch {
	case len(e.Fields) > 0:
		declFields := make(map[string]*ir.FieldDecl, len(vDecl.Fields))
		for i := range vDecl.Fields {
			declFields[vDecl.Fields[i].Name] = &vDecl.Fields[i]
		}
		seen := make(map[string]bool, len(e.Fields))
		for _, f := range e.Fields {
			df, ok := declFields[f.Name]
			if !ok {
				return "", false, newIRCompileError(f.Span, "unknown field %q on choice variant %s.%s", f.Name, e.TypeName, e.Variant)
			}
			fv, term, err := fe.emitOperand(f.Value, vars, varTypes, "chf")
			if err != nil || term {
				return "", term, err
			}
			fv = fe.adaptGoType(fv, exprTypeOf(fe.c.prog, f.Value, varTypes), df.Type)
			parts = append(parts, fmt.Sprintf("%s: %s", goExported(f.Name), fv))
			seen[f.Name] = true
		}
		for _, df := range vDecl.Fields {
			if !seen[df.Name] {
				return "", false, newIRCompileError(e.Span, "missing field %q on choice variant %s.%s", df.Name, e.TypeName, e.Variant)
			}
		}
	case len(e.Args) > 0:
		if len(e.Args) != len(vDecl.Fields) {
			return "", false, newIRCompileError(e.Span, "choice variant %s.%s expects %d positional argument(s), got %d", e.TypeName, e.Variant, len(vDecl.Fields), len(e.Args))
		}
		for i, a := range e.Args {
			av, term, err := fe.emitOperand(a, vars, varTypes, "cha")
			if err != nil || term {
				return "", term, err
			}
			av = fe.adaptGoType(av, exprTypeOf(fe.c.prog, a, varTypes), vDecl.Fields[i].Type)
			parts = append(parts, fmt.Sprintf("%s: %s", goExported(vDecl.Fields[i].Name), av))
		}
	default:
		return "", false, newIRCompileError(e.Span, "choice variant %s.%s requires %d payload argument(s)", e.TypeName, e.Variant, len(vDecl.Fields))
	}
	tmp := fe.nextTmp("ch")
	fe.linef("%s := %s{Tag: %q, %s: &%s{%s}}", tmp, tName, e.Variant, goExported(e.Variant), vStruct, strings.Join(parts, ", "))
	return tmp, false, nil
}

func (fe *funcEmitter) emitConst(e *ir.Expr) (string, error) {
	if e == nil {
		return "", newIRCompileError(fe.fn.Span, "nil constant expression in P4 function %q", fe.fn.Name)
	}
	switch e.ConstKind {
	case ir.ConstUnit:
		return "struct{}{}", nil
	case ir.ConstBool:
		v := "false"
		if e.BoolVal {
			v = "true"
		}
		if e.Type != nil && fe.c.goTypeExpr(e.Type) != "bool" {
			return fmt.Sprintf("%s(%s)", fe.c.goTypeExpr(e.Type), v), nil
		}
		return v, nil
	case ir.ConstInt, ir.ConstFixed, ir.ConstTimestamp, ir.ConstDuration:
		if e.Type != nil {
			return fmt.Sprintf("%s(%d)", fe.c.goTypeExpr(e.Type), e.IntVal), nil
		}
		return fmt.Sprintf("int64(%d)", e.IntVal), nil
	case ir.ConstUInt:
		if e.Type != nil {
			return fmt.Sprintf("%s(%d)", fe.c.goTypeExpr(e.Type), e.UintVal), nil
		}
		return fmt.Sprintf("uint64(%d)", e.UintVal), nil
	case ir.ConstFloat64:
		if !fe.c.prog.Profile.AllowFloat64 {
			return "", newIRCompileError(e.Span, "Float64 constant in function %q while AllowFloat64=false", fe.fn.Name)
		}
		var lit string
		switch {
		case math.IsNaN(e.FloatVal):
			lit = "math.NaN()"
		case math.IsInf(e.FloatVal, 1):
			lit = "math.Inf(1)"
		case math.IsInf(e.FloatVal, -1):
			lit = "math.Inf(-1)"
		default:
			lit = strconv.FormatFloat(e.FloatVal, 'g', -1, 64)
		}
		if e.Type != nil {
			return fmt.Sprintf("%s(%s)", fe.c.goTypeExpr(e.Type), lit), nil
		}
		return fmt.Sprintf("float64(%s)", lit), nil
	case ir.ConstString:
		if e.Type != nil && fe.c.goTypeExpr(e.Type) != "string" {
			return fmt.Sprintf("%s(%q)", fe.c.goTypeExpr(e.Type), e.StrVal), nil
		}
		return fmt.Sprintf("%q", e.StrVal), nil
	case ir.ConstBytes:
		if e.Type != nil && fe.c.goTypeExpr(e.Type) != "[]byte" {
			return fmt.Sprintf("%s(%q)", fe.c.goTypeExpr(e.Type), string(e.BytesVal)), nil
		}
		return fmt.Sprintf("[]byte(%q)", string(e.BytesVal)), nil
	default:
		return "", newIRCompileError(e.Span, "unsupported const kind %q in P4 function %q", e.ConstKind, fe.fn.Name)
	}
}

func (fe *funcEmitter) emitUnary(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	argExpr := e.Value
	if argExpr == nil && len(e.Args) > 0 {
		argExpr = e.Args[0]
	}
	if argExpr == nil {
		return "", false, newIRCompileError(e.Span, "unary %s requires operand in P4 function %q", e.UnaryOp, fe.fn.Name)
	}
	val, term, err := fe.emitExpr(argExpr, vars, varTypes)
	if err != nil || term {
		return "", term, err
	}
	opRT := resolveType(fe.c.prog, exprTypeOf(fe.c.prog, argExpr, varTypes))
	if opRT == nil {
		opRT = resolveType(fe.c.prog, e.Type)
	}
	policy := string(e.Overflow)
	if policy == "" {
		policy = string(ir.OverflowChecked)
	}
	retT := fe.c.goTypeExpr(e.Type)

	switch e.UnaryOp {
	case ir.OpNot:
		return fmt.Sprintf("(!(%s))", val), false, nil
	case ir.OpBitNot:
		if opRT == nil || (!ir.IsSignedInt(opRT) && !ir.IsUInt(opRT)) {
			return "", false, newIRCompileError(e.Span, "bit_not unsupported on %v in P4 function %q", argExpr.Type, fe.fn.Name)
		}
		return fmt.Sprintf("%s(^(%s))", retT, val), false, nil
	case ir.OpFloatIsNaN:
		return fmt.Sprintf("math.IsNaN(float64(%s))", val), false, nil
	case ir.OpFloatIsInf:
		return fmt.Sprintf("math.IsInf(float64(%s), 0)", val), false, nil
	case ir.OpNeg, ir.OpAbs:
		if opRT == nil {
			return "", false, newIRCompileError(e.Span, "unary %s requires resolved operand type in P4 function %q", e.UnaryOp, fe.fn.Name)
		}
		tmp := fe.nextTmp("un")
		errTmp := fe.nextTmp("err")
		switch {
		case ir.IsSignedInt(opRT):
			fe.linef("%s, %s := fariUnarySigned(%q, %d, %q, int64(%s))", tmp, errTmp, string(e.UnaryOp), intBitSize(opRT.Kind), policy, val)
		case opRT.Kind == ir.TypeFixed:
			fe.linef("%s, %s := fariUnaryFixed(%q, %d, %d, %q, int64(%s))", tmp, errTmp, string(e.UnaryOp), opRT.Scale, opRT.Precision, policy, val)
		case opRT.Kind == ir.TypeDuration:
			fe.linef("%s, %s := fariUnarySigned(%q, 64, %q, int64(%s))", tmp, errTmp, string(e.UnaryOp), policy, val)
		case opRT.Kind == ir.TypeFloat64:
			nanP, infP := floatPolicyStrings(opRT)
			fe.linef("%s, %s := fariUnaryFloat(%q, %t, %q, %q, float64(%s))", tmp, errTmp, string(e.UnaryOp), fe.c.prog.Profile.AllowFloat64, nanP, infP, val)
		default:
			return "", false, newIRCompileError(e.Span, "unary %s unsupported on %s in P4 function %q", e.UnaryOp, opRT.Kind, fe.fn.Name)
		}
		fe.linef("if %s != nil { return _zero, %s }", errTmp, errTmp)
		return fmt.Sprintf("%s(%s)", retT, tmp), false, nil
	default:
		return "", false, newIRCompileError(e.Span, "unsupported unary op %q in P4 function %q", e.UnaryOp, fe.fn.Name)
	}
}

func (fe *funcEmitter) emitBinary(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	if e.Left == nil || e.Right == nil {
		return "", false, newIRCompileError(e.Span, "binary %s requires both left and right operands in P4 function %q", e.BinOp, fe.fn.Name)
	}
	// Short-circuit logical ops without closures.
	if e.BinOp == ir.OpAnd || e.BinOp == ir.OpOr {
		lv, lTerm, err := fe.emitExpr(e.Left, vars, varTypes)
		if err != nil || lTerm {
			return "", lTerm, err
		}
		tmp := fe.nextTmp("log")
		if e.BinOp == ir.OpAnd {
			fe.linef("%s := false", tmp)
			fe.linef("if %s {", lv)
		} else {
			fe.linef("%s := true", tmp)
			fe.linef("if !(%s) {", lv)
		}
		fe.indentLv++
		rv, rTerm, err := fe.emitExpr(e.Right, vars, varTypes)
		if err != nil {
			return "", false, err
		}
		if !rTerm {
			fe.linef("%s = %s", tmp, rv)
		}
		fe.indentLv--
		fe.linef("}")
		return tmp, false, nil
	}

	// Strictly snapshot left operand into a fresh temporary BEFORE evaluating right operand
	// so mutations inside e.Right (e.g. `x + do x = 2i64; x end`) cannot alter LHS.
	lv, lTerm, err := fe.emitOperand(e.Left, vars, varTypes, "lhs")
	if err != nil || lTerm {
		return "", lTerm, err
	}
	rv, rTerm, err := fe.emitOperand(e.Right, vars, varTypes, "rhs")
	if err != nil || rTerm {
		return "", rTerm, err
	}

	leftT := exprTypeOf(fe.c.prog, e.Left, varTypes)
	rightT := exprTypeOf(fe.c.prog, e.Right, varTypes)
	leftRT := resolveType(fe.c.prog, leftT)
	rightRT := resolveType(fe.c.prog, rightT)

	switch e.BinOp {
	case ir.OpEq, ir.OpNe:
		var eqExpr string
		if isDirectGoComparableScalar(leftRT) && isDirectGoComparableScalar(rightRT) {
			rvCmp := fe.adaptGoType(rv, rightT, leftT)
			eqExpr = fmt.Sprintf("((%s) == (%s))", lv, rvCmp)
		} else {
			eqExpr = fmt.Sprintf("fariDeepEqual(%s, %s)", lv, rv)
		}
		if e.BinOp == ir.OpNe {
			return "(!" + eqExpr + ")", false, nil
		}
		return eqExpr, false, nil

	case ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe:
		if !isOrderedScalar(leftRT) || !isOrderedScalar(rightRT) {
			return "", false, newIRCompileError(e.Span, "ordered comparison %s unsupported on %v vs %v in P4 function %q", e.BinOp, e.Left.Type, e.Right.Type, fe.fn.Name)
		}
		rvCmp := fe.adaptGoType(rv, rightT, leftT)
		opMap := map[ir.BinOp]string{ir.OpLt: "<", ir.OpLe: "<=", ir.OpGt: ">", ir.OpGe: ">="}
		return fmt.Sprintf("((%s) %s (%s))", lv, opMap[e.BinOp], rvCmp), false, nil

	case ir.OpBitAnd, ir.OpBitOr, ir.OpBitXor:
		if leftRT == nil || (!ir.IsSignedInt(leftRT) && !ir.IsUInt(leftRT)) {
			return "", false, newIRCompileError(e.Span, "bitwise %s requires integer operands in P4 function %q", e.BinOp, fe.fn.Name)
		}
		rvBit := fe.adaptGoType(rv, rightT, leftT)
		opMap := map[ir.BinOp]string{ir.OpBitAnd: "&", ir.OpBitOr: "|", ir.OpBitXor: "^"}
		resExpr := fmt.Sprintf("((%s) %s (%s))", lv, opMap[e.BinOp], rvBit)
		return fe.adaptGoType(resExpr, leftT, e.Type), false, nil

	case ir.OpShl, ir.OpShr:
		if leftRT == nil || rightRT == nil {
			return "", false, newIRCompileError(e.Span, "shift %s requires resolved operand types in P4 function %q", e.BinOp, fe.fn.Name)
		}
		if !ir.IsSignedInt(rightRT) && !ir.IsUInt(rightRT) {
			return "", false, newIRCompileError(e.Span, "shift count must be integer, got %s in P4 function %q", rightRT.Kind, fe.fn.Name)
		}
		shiftUnsigned := ir.IsUInt(rightRT)
		shiftSExpr := "int64(0)"
		shiftUExpr := "uint64(0)"
		if shiftUnsigned {
			shiftUExpr = fmt.Sprintf("uint64(%s)", rv)
		} else {
			shiftSExpr = fmt.Sprintf("int64(%s)", rv)
		}
		tmp := fe.nextTmp("sh")
		errTmp := fe.nextTmp("err")
		retT := fe.c.goTypeExpr(e.Type)
		switch {
		case ir.IsSignedInt(leftRT):
			fe.linef("%s, %s := fariShiftSigned(%q, %d, int64(%s), %s, %t, %s)", tmp, errTmp, string(e.BinOp), intBitSize(leftRT.Kind), lv, shiftSExpr, shiftUnsigned, shiftUExpr)
		case ir.IsUInt(leftRT):
			fe.linef("%s, %s := fariShiftUnsigned(%q, %d, uint64(%s), %s, %t, %s)", tmp, errTmp, string(e.BinOp), uintBitSize(leftRT.Kind), lv, shiftSExpr, shiftUnsigned, shiftUExpr)
		default:
			return "", false, newIRCompileError(e.Span, "shift %s requires integer LHS, got %s in P4 function %q", e.BinOp, leftRT.Kind, fe.fn.Name)
		}
		fe.linef("if %s != nil { return _zero, %s }", errTmp, errTmp)
		return fmt.Sprintf("%s(%s)", retT, tmp), false, nil

	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod:
		if leftRT == nil {
			leftRT = resolveType(fe.c.prog, e.Type)
		}
		if leftRT == nil {
			return "", false, newIRCompileError(e.Span, "arithmetic %s requires resolved operand type in P4 function %q", e.BinOp, fe.fn.Name)
		}
		policy := string(e.Overflow)
		if policy == "" {
			policy = string(ir.OverflowChecked)
		}
		tmp := fe.nextTmp("ar")
		errTmp := fe.nextTmp("err")
		retT := fe.c.goTypeExpr(e.Type)
		switch {
		case ir.IsSignedInt(leftRT):
			fe.linef("%s, %s := fariArithSigned(%q, %d, %q, int64(%s), int64(%s))", tmp, errTmp, string(e.BinOp), intBitSize(leftRT.Kind), policy, lv, rv)
		case ir.IsUInt(leftRT):
			fe.linef("%s, %s := fariArithUnsigned(%q, %d, %q, uint64(%s), uint64(%s))", tmp, errTmp, string(e.BinOp), uintBitSize(leftRT.Kind), policy, lv, rv)
		case leftRT.Kind == ir.TypeFixed:
			rounding := string(e.Rounding)
			if rounding == "" {
				rounding = string(leftRT.Rounding)
			}
			if rounding == "" {
				rounding = string(ir.RoundHalfEven)
			}
			prec := leftRT.Precision
			if rightRT != nil && rightRT.Precision > 0 && (prec == 0 || rightRT.Precision < prec) {
				prec = rightRT.Precision
			}
			fe.linef("%s, %s := fariArithFixed(%q, %d, %d, %q, %q, int64(%s), int64(%s))", tmp, errTmp, string(e.BinOp), leftRT.Scale, prec, policy, rounding, lv, rv)
		case leftRT.Kind == ir.TypeFloat64:
			nanP, infP := floatPolicyStrings(leftRT)
			fe.linef("%s, %s := fariArithFloat(%q, %t, %q, %q, float64(%s), float64(%s))", tmp, errTmp, string(e.BinOp), fe.c.prog.Profile.AllowFloat64, nanP, infP, lv, rv)
		case leftRT.Kind == ir.TypeDuration && (e.BinOp == ir.OpAdd || e.BinOp == ir.OpSub):
			fe.linef("%s, %s := fariArithSigned(%q, 64, %q, int64(%s), int64(%s))", tmp, errTmp, string(e.BinOp), policy, lv, rv)
		default:
			return "", false, newIRCompileError(e.Span, "arithmetic %s unsupported on %s in P4 function %q", e.BinOp, leftRT.Kind, fe.fn.Name)
		}
		fe.linef("if %s != nil { return _zero, %s }", errTmp, errTmp)
		return fmt.Sprintf("%s(%s)", retT, tmp), false, nil

	default:
		return "", false, newIRCompileError(e.Span, "unsupported binary op %q in P4 function %q", e.BinOp, fe.fn.Name)
	}
}

func (fe *funcEmitter) emitCast(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	if e.Value == nil {
		return "", false, newIRCompileError(e.Span, "cast requires value in P4 function %q", fe.fn.Name)
	}
	val, term, err := fe.emitExpr(e.Value, vars, varTypes)
	if err != nil || term {
		return "", term, err
	}
	srcRT := resolveType(fe.c.prog, exprTypeOf(fe.c.prog, e.Value, varTypes))
	dstRT := resolveType(fe.c.prog, e.Type)
	if srcRT == nil || dstRT == nil {
		return "", false, newIRCompileError(e.Span, "cast requires resolved source and target types in P4 function %q", fe.fn.Name)
	}
	retT := fe.c.goTypeExpr(e.Type)

	// Numeric-to-numeric cast using exact big.Rat scaling, rounding, and overflow policy.
	if ir.IsNumeric(srcRT) && ir.IsNumeric(dstRT) {
		srcKind, srcScale, srcI, srcU, srcF := numericArgBreakdown(srcRT, val)
		dstKind, dstBits, dstScale, dstPrec, dstNan, dstInf := numericTargetBreakdown(dstRT)
		policy := string(e.Overflow)
		if policy == "" {
			policy = string(ir.OverflowChecked)
		}
		rounding := string(e.Rounding)
		if rounding == "" && dstRT.Kind == ir.TypeFixed {
			rounding = string(dstRT.Rounding)
		}
		if rounding == "" {
			rounding = string(ir.RoundHalfEven)
		}
		ci := fe.nextTmp("ci")
		cu := fe.nextTmp("cu")
		cf := fe.nextTmp("cf")
		errTmp := fe.nextTmp("err")
		fe.linef("%s, %s, %s, %s := fariCastNumeric(%q, %d, %s, %s, %s, %q, %d, %d, %d, %q, %q, %q, %q, %t)",
			ci, cu, cf, errTmp,
			srcKind, srcScale, srcI, srcU, srcF,
			dstKind, dstBits, dstScale, dstPrec,
			policy, rounding, dstNan, dstInf, fe.c.prog.Profile.AllowFloat64)
		fe.linef("if %s != nil { return _zero, %s }", errTmp, errTmp)
		fe.linef("_, _, _ = %s, %s, %s", ci, cu, cf)
		switch dstKind {
		case "int", "fixed":
			return fmt.Sprintf("%s(%s)", retT, ci), false, nil
		case "uint":
			return fmt.Sprintf("%s(%s)", retT, cu), false, nil
		case "float64":
			return fmt.Sprintf("%s(%s)", retT, cf), false, nil
		}
	}

	// Explicit Timestamp / Duration unit conversion.
	if (srcRT.Kind == ir.TypeTimestamp && dstRT.Kind == ir.TypeTimestamp) ||
		(srcRT.Kind == ir.TypeDuration && dstRT.Kind == ir.TypeDuration) {
		ct := fe.nextTmp("ct")
		errTmp := fe.nextTmp("err")
		fe.linef("%s, %s := fariConvertTimeUnit(int64(%s), %q, %q)", ct, errTmp, val, string(srcRT.Unit), string(dstRT.Unit))
		fe.linef("if %s != nil { return _zero, %s }", errTmp, errTmp)
		return fmt.Sprintf("%s(%s)", retT, ct), false, nil
	}

	// Same-kind bounded string / bytes / seq or named alias cast with runtime bounds check.
	if srcRT.Kind == dstRT.Kind && (dstRT.Kind == ir.TypeUtf8 || dstRT.Kind == ir.TypeBytes || dstRT.Kind == ir.TypeSeq || dstRT.Kind == ir.TypeBool) {
		tmp := fe.nextTmp("cast")
		fe.linef("%s := %s(%s)", tmp, retT, val)
		var checkBuf strings.Builder
		fe.c.emitInlineValidateBlock(&checkBuf, tmp, "cast", e.Type, func(ev string) string {
			return fmt.Sprintf("\treturn _zero, NewAppError(ErrCodeValidation, 400, false, \"cast bounds violation: %%v\", %s)", ev)
		})
		if checkBuf.Len() > 0 {
			for _, ln := range strings.Split(strings.TrimRight(checkBuf.String(), "\n"), "\n") {
				fe.linef("%s", ln)
			}
		}
		return tmp, false, nil
	}

	return "", false, newIRCompileError(e.Span, "unsupported cast from %s to %s in P4 function %q", srcRT.Kind, dstRT.Kind, fe.fn.Name)
}

func (fe *funcEmitter) emitBlock(e *ir.Expr, vars map[string]string, varTypes map[string]*ir.Type) (string, bool, error) {
	bVars := cloneVarScope(vars)
	bTypes := cloneTypeScope(varTypes)
	neverBlock := fe.isNeverType(e.Type)
	retT := fe.c.goTypeExpr(e.Type)
	var resVar string
	if !neverBlock {
		resVar = fe.nextTmp("blk")
		fe.linef("var %s %s", resVar, retT)
	}
	fe.linef("{")
	fe.indentLv++
	tail := e.Body
	if tail == nil {
		tail = e.Value
	}
	terminated := false
	for i, st := range e.Stmts {
		if terminated {
			break
		}
		isLastValStmt := tail == nil && !neverBlock && i == len(e.Stmts)-1 &&
			st != nil && st.Kind == ir.StmtExpr && st.Expr != nil &&
			e.Type != nil && resolveType(fe.c.prog, e.Type) != nil && resolveType(fe.c.prog, e.Type).Kind != ir.TypeUnit
		if isLastValStmt {
			ex, exTerm, err := fe.emitExpr(st.Expr, bVars, bTypes)
			if err != nil {
				return "", false, err
			}
			if exTerm {
				terminated = true
			} else {
				ex = fe.adaptGoType(ex, exprTypeOf(fe.c.prog, st.Expr, bTypes), e.Type)
				fe.linef("%s = %s", resVar, ex)
			}
			continue
		}
		t, err := fe.emitStmt(st, bVars, bTypes)
		if err != nil {
			return "", false, err
		}
		if t {
			terminated = true
		}
	}
	if !terminated && tail != nil {
		bodyCode, bTerm, err := fe.emitExpr(tail, bVars, bTypes)
		if err != nil {
			return "", false, err
		}
		if bTerm {
			terminated = true
		} else if !neverBlock {
			bodyCode = fe.adaptGoType(bodyCode, exprTypeOf(fe.c.prog, tail, bTypes), e.Type)
			fe.linef("%s = %s", resVar, bodyCode)
		}
	}
	fe.indentLv--
	fe.linef("}")
	if !neverBlock {
		fe.linef("_ = %s", resVar)
	}
	return resVar, terminated, nil
}

func (fe *funcEmitter) emitStmt(st *ir.Stmt, vars map[string]string, varTypes map[string]*ir.Type) (bool, error) {
	if st == nil {
		return false, nil
	}
	switch st.Kind {
	case ir.StmtLet:
		if st.Value == nil {
			return false, newIRCompileError(st.Span, "let statement %q requires value in P4 function %q", st.Name, fe.fn.Name)
		}
		val, term, err := fe.emitExpr(st.Value, vars, varTypes)
		if err != nil || term {
			return term, err
		}
		vIdent := fe.nextVar(st.Name)
		vars[st.Name] = vIdent
		valT := exprTypeOf(fe.c.prog, st.Value, varTypes)
		bindT := st.Type
		if bindT == nil {
			bindT = valT
		}
		varTypes[st.Name] = bindT
		if st.Type != nil {
			val = fe.adaptGoType(val, valT, st.Type)
			fe.linef("var %s %s = %s", vIdent, fe.c.goTypeExpr(st.Type), val)
		} else {
			fe.linef("%s := %s", vIdent, val)
		}
		fe.linef("_ = %s", vIdent)
		return false, nil

	case ir.StmtAssign:
		if st.Value == nil {
			return false, newIRCompileError(st.Span, "assignment to %q requires value in P4 function %q", st.Name, fe.fn.Name)
		}
		val, term, err := fe.emitExpr(st.Value, vars, varTypes)
		if err != nil || term {
			return term, err
		}
		vIdent, ok := vars[st.Name]
		if !ok {
			return false, newIRCompileError(st.Span, "assignment to unbound variable %q in P4 function %q", st.Name, fe.fn.Name)
		}
		val = fe.adaptGoType(val, exprTypeOf(fe.c.prog, st.Value, varTypes), varTypes[st.Name])
		fe.linef("%s = %s", vIdent, val)
		return false, nil

	case ir.StmtExpr:
		if st.Expr == nil {
			return false, nil
		}
		ex, term, err := fe.emitExpr(st.Expr, vars, varTypes)
		if err != nil || term {
			return term, err
		}
		if ex != "" {
			fe.linef("_ = %s", ex)
		}
		return false, nil

	case ir.StmtReturn:
		if st.Value == nil {
			fe.linef("return _zero, nil")
			return true, nil
		}
		val, term, err := fe.emitExpr(st.Value, vars, varTypes)
		if err != nil || term {
			return true, err
		}
		val = fe.adaptGoType(val, exprTypeOf(fe.c.prog, st.Value, varTypes), fe.fn.Return)
		fe.linef("return %s, nil", val)
		return true, nil

	case ir.StmtIf:
		if st.Cond == nil {
			return false, newIRCompileError(st.Span, "if statement requires cond in P4 function %q", fe.fn.Name)
		}
		cond, term, err := fe.emitExpr(st.Cond, vars, varTypes)
		if err != nil || term {
			return term, err
		}
		fe.linef("if %s {", cond)
		fe.indentLv++
		thenVars := cloneVarScope(vars)
		thenTypes := cloneTypeScope(varTypes)
		thenTerm := false
		for _, s := range st.Then {
			if thenTerm {
				break
			}
			t, err := fe.emitStmt(s, thenVars, thenTypes)
			if err != nil {
				return false, err
			}
			if t {
				thenTerm = true
			}
		}
		fe.indentLv--
		elseTerm := false
		if len(st.Else) > 0 {
			fe.linef("} else {")
			fe.indentLv++
			elseVars := cloneVarScope(vars)
			elseTypes := cloneTypeScope(varTypes)
			for _, s := range st.Else {
				if elseTerm {
					break
				}
				t, err := fe.emitStmt(s, elseVars, elseTypes)
				if err != nil {
					return false, err
				}
				if t {
					elseTerm = true
				}
			}
			fe.indentLv--
		}
		fe.linef("}")
		return thenTerm && elseTerm, nil

	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		_, term, err := fe.emitMatchCore(scrut, st.Arms, ir.TUnit(), false, st.Span, vars, varTypes)
		return term, err

	default:
		return false, newIRCompileError(st.Span, "unsupported IR statement kind %q in P4 function %q", st.Kind, fe.fn.Name)
	}
}

func exprTypeOf(prog *ir.Program, e *ir.Expr, varTypes map[string]*ir.Type) *ir.Type {
	if e == nil {
		return nil
	}
	if e.Type != nil {
		return e.Type
	}
	if (e.Kind == ir.ExprVar || e.Kind == ir.ExprMove || e.Kind == ir.ExprCopy) && varTypes != nil {
		if vt, ok := varTypes[e.Name]; ok {
			return vt
		}
	}
	if e.Kind == ir.ExprChoice && e.TypeName != "" {
		return ir.TNamed(e.TypeName)
	}
	if e.Kind == ir.ExprRecord && e.TypeName != "" {
		return ir.TNamed(e.TypeName)
	}
	if e.Kind == ir.ExprCall && prog != nil {
		if fn := prog.LookupFunc(e.Name); fn != nil {
			return fn.Return
		}
	}
	return nil
}

func cloneVarScope(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		out[k] = v
	}
	return out
}

func cloneTypeScope(types map[string]*ir.Type) map[string]*ir.Type {
	out := make(map[string]*ir.Type, len(types))
	for k, v := range types {
		out[k] = v
	}
	return out
}

func floatPolicyStrings(rt *ir.Type) (string, string) {
	if rt != nil && rt.Float != nil {
		nanP := string(rt.Float.NaN)
		infP := string(rt.Float.Inf)
		if nanP == "" {
			nanP = string(ir.NaNReject)
		}
		if infP == "" {
			infP = string(ir.InfReject)
		}
		return nanP, infP
	}
	return string(ir.NaNReject), string(ir.InfReject)
}

func isDirectGoComparableScalar(rt *ir.Type) bool {
	if rt == nil {
		return false
	}
	switch rt.Kind {
	case ir.TypeBool, ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration, ir.TypeUtf8, ir.TypeFloat64:
		return true
	default:
		return false
	}
}

func isOrderedScalar(rt *ir.Type) bool {
	if rt == nil {
		return false
	}
	switch rt.Kind {
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration, ir.TypeUtf8, ir.TypeFloat64:
		return true
	default:
		return false
	}
}

func numericArgBreakdown(rt *ir.Type, expr string) (kind string, scale uint8, iExpr, uExpr, fExpr string) {
	iExpr, uExpr, fExpr = "int64(0)", "uint64(0)", "float64(0)"
	switch {
	case ir.IsSignedInt(rt):
		return "int", 0, fmt.Sprintf("int64(%s)", expr), uExpr, fExpr
	case ir.IsUInt(rt):
		return "uint", 0, iExpr, fmt.Sprintf("uint64(%s)", expr), fExpr
	case rt.Kind == ir.TypeFixed:
		return "fixed", rt.Scale, fmt.Sprintf("int64(%s)", expr), uExpr, fExpr
	default:
		return "float64", 0, iExpr, uExpr, fmt.Sprintf("float64(%s)", expr)
	}
}

func numericTargetBreakdown(rt *ir.Type) (kind string, bits int, scale, prec uint8, nanP, infP string) {
	switch {
	case ir.IsSignedInt(rt):
		return "int", intBitSize(rt.Kind), 0, 0, "", ""
	case ir.IsUInt(rt):
		return "uint", uintBitSize(rt.Kind), 0, 0, "", ""
	case rt.Kind == ir.TypeFixed:
		return "fixed", 64, rt.Scale, rt.Precision, "", ""
	default:
		n, i := floatPolicyStrings(rt)
		return "float64", 64, 0, 0, n, i
	}
}
