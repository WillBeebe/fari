package ui

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func formatJSFloat64(f float64) string {
	switch {
	case math.IsNaN(f):
		return "Number.NaN"
	case math.IsInf(f, 1):
		return "Number.POSITIVE_INFINITY"
	case math.IsInf(f, -1):
		return "Number.NEGATIVE_INFINITY"
	case f == 0 && math.Signbit(f):
		return "(-0)"
	default:
		s := strconv.FormatFloat(f, 'g', -1, 64)
		if strings.HasPrefix(s, "-") {
			return "(" + s + ")"
		}
		return s
	}
}

func emitJSExpr(e *ir.Expr, prog *ir.Program) (string, error) {
	if e == nil {
		return "null", nil
	}
	switch e.Kind {
	case ir.ExprConst:
		switch e.ConstKind {
		case ir.ConstUnit:
			return "null", nil
		case ir.ConstBool:
			if e.BoolVal {
				return "true", nil
			}
			return "false", nil
		case ir.ConstInt, ir.ConstFixed, ir.ConstTimestamp, ir.ConstDuration:
			return fmt.Sprintf("%d", e.IntVal), nil
		case ir.ConstUInt:
			return fmt.Sprintf("%d", e.UintVal), nil
		case ir.ConstFloat64:
			return formatJSFloat64(e.FloatVal), nil
		case ir.ConstString:
			return jsStr(e.StrVal), nil
		case ir.ConstBytes:
			return jsStr(hex.EncodeToString(e.BytesVal)), nil
		default:
			return "", ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI constant kind %q", e.ConstKind)
		}
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		name := e.Name
		if e.Target != nil && e.Target.Kind == ir.ExprVar {
			name = e.Target.Name
		}
		return jsIdent(name), nil
	case ir.ExprDrop:
		return "null", nil
	case ir.ExprLet:
		valJS, err := emitJSExpr(e.Value, prog)
		if err != nil {
			return "", err
		}
		bodyJS, err := emitJSExpr(e.Body, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((%s) => (%s))(%s)", jsIdent(e.Name), bodyJS, valJS), nil
	case ir.ExprBlock:
		var b strings.Builder
		b.WriteString("(() => {\n")
		for _, st := range e.Stmts {
			stJS, err := emitJSStmt(st, prog)
			if err != nil {
				return "", err
			}
			b.WriteString(stJS)
		}
		tail := e.Body
		if tail == nil {
			tail = e.Value
		}
		if tail != nil {
			tailJS, err := emitJSExpr(tail, prog)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "  return %s;\n", tailJS)
		}
		b.WriteString("})()")
		return b.String(), nil
	case ir.ExprIf:
		condJS, err := emitJSExpr(e.Cond, prog)
		if err != nil {
			return "", err
		}
		thenJS, err := emitJSExpr(e.Then, prog)
		if err != nil {
			return "", err
		}
		elJS := "null"
		if e.Else != nil {
			elJS, err = emitJSExpr(e.Else, prog)
			if err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("((%s) ? (%s) : (%s))", condJS, thenJS, elJS), nil
	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		scrutJS, err := emitJSExpr(scrut, prog)
		if err != nil {
			return "", err
		}
		var scrutType *ir.Type
		if scrut != nil {
			scrutType = scrut.Type
		}
		var b strings.Builder
		b.WriteString("((_sv) => {\n")
		for _, arm := range e.Arms {
			cond, binds, err := emitJSPattern(arm.Pattern, "_sv", scrutType, prog)
			if err != nil {
				return "", err
			}
			bodyJS, err := emitJSExpr(arm.Body, prog)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "  if (%s) {\n%s", cond, binds)
			if arm.Guard != nil {
				guardJS, err := emitJSExpr(arm.Guard, prog)
				if err != nil {
					return "", err
				}
				fmt.Fprintf(&b, "    if (%s) return %s;\n", guardJS, bodyJS)
			} else {
				fmt.Fprintf(&b, "    return %s;\n", bodyJS)
			}
			b.WriteString("  }\n")
		}
		fmt.Fprintf(&b, "  throw FariUIError.boundary('non-exhaustive match', 'match');\n})(%s)", scrutJS)
		return b.String(), nil
	case ir.ExprReturn:
		return emitJSExpr(e.Value, prog)
	case ir.ExprTuple, ir.ExprSeqLit:
		parts := make([]string, len(e.Args))
		for i, a := range e.Args {
			p, err := emitJSExpr(a, prog)
			if err != nil {
				return "", err
			}
			parts[i] = p
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case ir.ExprTupleIndex:
		tJS, err := emitJSExpr(e.Target, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s)[%d]", tJS, e.Index), nil
	case ir.ExprRecord:
		parts := make([]string, len(e.Fields))
		for i, f := range e.Fields {
			fv, err := emitJSExpr(f.Value, prog)
			if err != nil {
				return "", err
			}
			parts[i] = fmt.Sprintf("[%s, %s]", jsStr(f.Name), fv)
		}
		return "_rec([" + strings.Join(parts, ", ") + "])", nil
	case ir.ExprRecordUpdate:
		tJS, err := emitJSExpr(e.Target, prog)
		if err != nil {
			return "", err
		}
		parts := make([]string, len(e.Fields))
		for i, f := range e.Fields {
			fv, err := emitJSExpr(f.Value, prog)
			if err != nil {
				return "", err
			}
			parts[i] = fmt.Sprintf("[%s, %s]", jsStr(f.Name), fv)
		}
		return fmt.Sprintf("_recUpdate(%s, [%s])", tJS, strings.Join(parts, ", ")), nil
	case ir.ExprField:
		tJS, err := emitJSExpr(e.Target, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s)[%s]", tJS, jsStr(e.Field)), nil
	case ir.ExprChoice:
		parts := []string{fmt.Sprintf("['_variant', %s]", jsStr(e.Variant))}
		for _, f := range e.Fields {
			if isUnsafeJSKey(f.Name) {
				return "", ir.NewDiag(ir.ErrSyntax, f.Span, "forbidden choice field key %q", f.Name)
			}
			fv, err := emitJSExpr(f.Value, prog)
			if err != nil {
				return "", err
			}
			parts = append(parts, fmt.Sprintf("[%s, %s]", jsStr(f.Name), fv))
		}
		if len(e.Args) > 0 {
			vFields, ok := resolveChoiceVariantFields(prog, e.Type, e.TypeName, e.Variant, len(e.Args))
			if !ok {
				return "", ir.NewDiag(ir.ErrTarget, e.Span, "cannot resolve positional choice %q.%q with %d args", e.TypeName, e.Variant, len(e.Args))
			}
			for i, a := range e.Args {
				if isUnsafeJSKey(vFields[i].Name) {
					return "", ir.NewDiag(ir.ErrSyntax, e.Span, "forbidden choice field key %q", vFields[i].Name)
				}
				av, err := emitJSExpr(a, prog)
				if err != nil {
					return "", err
				}
				parts = append(parts, fmt.Sprintf("[%s, %s]", jsStr(vFields[i].Name), av))
			}
		}
		return "_rec([" + strings.Join(parts, ", ") + "])", nil
	case ir.ExprOptionSome:
		vJS, err := emitJSExpr(e.Value, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("{ _opt: 'some', value: %s }", vJS), nil
	case ir.ExprOptionNone:
		return "{ _opt: 'none' }", nil
	case ir.ExprOptionIsSome:
		tJS, err := emitJSExpr(e.Target, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((%s)?._opt === 'some')", tJS), nil
	case ir.ExprOptionUnwrapOr:
		defExpr := e.Value
		if defExpr == nil && len(e.Args) > 0 {
			defExpr = e.Args[0]
		}
		defJS, err := emitJSExpr(defExpr, prog)
		if err != nil {
			return "", err
		}
		tJS, err := emitJSExpr(e.Target, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((_o) => _o && _o._opt === 'some' ? _o.value : (%s))(%s)", defJS, tJS), nil
	case ir.ExprResultOk:
		vJS, err := emitJSExpr(e.Value, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("{ ok: %s }", vJS), nil
	case ir.ExprResultErr:
		vJS, err := emitJSExpr(e.Value, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("{ err: %s }", vJS), nil
	case ir.ExprUnary:
		op := e.Value
		if op == nil {
			op = e.Target
		}
		opJS, err := emitJSExpr(op, prog)
		if err != nil {
			return "", err
		}
		switch e.UnaryOp {
		case ir.OpNot:
			return fmt.Sprintf("(!(%s))", opJS), nil
		case ir.OpNeg:
			return emitJSInt(prog, e.Type, fmt.Sprintf("(-(%s))", opJS)), nil
		case ir.OpAbs:
			return emitJSInt(prog, e.Type, fmt.Sprintf("Math.abs(%s)", opJS)), nil
		case ir.OpBitNot:
			return fmt.Sprintf("_bitNot(%s%s)", opJS, jsIntWidth(prog, e.Type)), nil
		case ir.OpFloatIsNaN:
			return fmt.Sprintf("Number.isNaN(%s)", opJS), nil
		case ir.OpFloatIsInf:
			return fmt.Sprintf("((_x) => !Number.isFinite(_x) && !Number.isNaN(_x))(%s)", opJS), nil
		default:
			return "", ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI unary op %q", e.UnaryOp)
		}
	case ir.ExprBinary:
		l, err := emitJSExpr(e.Left, prog)
		if err != nil {
			return "", err
		}
		r, err := emitJSExpr(e.Right, prog)
		if err != nil {
			return "", err
		}
		isFloat := isFloatExpr(prog, e) || isFloatExpr(prog, e.Left) || isFloatExpr(prog, e.Right)
		switch e.BinOp {
		case ir.OpEq:
			return fmt.Sprintf("_deepEqual(%s, %s)", l, r), nil
		case ir.OpNe:
			return fmt.Sprintf("(!_deepEqual(%s, %s))", l, r), nil
		case ir.OpAnd:
			return fmt.Sprintf("((%s) && (%s))", l, r), nil
		case ir.OpOr:
			return fmt.Sprintf("((%s) || (%s))", l, r), nil
		case ir.OpLt:
			return fmt.Sprintf("(_cmpVals(%s, %s) < 0)", l, r), nil
		case ir.OpLe:
			return fmt.Sprintf("(_cmpVals(%s, %s) <= 0)", l, r), nil
		case ir.OpGt:
			return fmt.Sprintf("(_cmpVals(%s, %s) > 0)", l, r), nil
		case ir.OpGe:
			return fmt.Sprintf("(_cmpVals(%s, %s) >= 0)", l, r), nil
		case ir.OpAdd:
			return emitJSIntBin(prog, e.Type, "+", l, r), nil
		case ir.OpSub:
			return emitJSIntBin(prog, e.Type, "-", l, r), nil
		case ir.OpMul:
			return emitJSIntBin(prog, e.Type, "*", l, r), nil
		case ir.OpDiv:
			return emitJSInt(prog, e.Type, fmt.Sprintf("_checkedDiv(%s, %s, %t)", l, r, isFloat)), nil
		case ir.OpMod:
			if isFloat {
				return "", ir.NewDiag(ir.ErrTarget, e.Span, "unsupported float64 binary op %q", e.BinOp)
			}
			return fmt.Sprintf("_checkedMod(%s, %s)", l, r), nil
		case ir.OpBitAnd:
			return fmt.Sprintf("_bitBin('&', %s, %s)", l, r), nil
		case ir.OpBitOr:
			return fmt.Sprintf("_bitBin('|', %s, %s)", l, r), nil
		case ir.OpBitXor:
			return fmt.Sprintf("_bitBin('^', %s, %s)", l, r), nil
		case ir.OpShl:
			return fmt.Sprintf("_bitBin('<<', %s, %s%s)", l, r, jsIntWidth(prog, e.Type)), nil
		case ir.OpShr:
			return fmt.Sprintf("_bitBin('>>', %s, %s%s)", l, r, jsIntWidth(prog, e.Type)), nil
		default:
			return "", ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI binary op %q", e.BinOp)
		}
	case ir.ExprCast:
		src := e.Value
		if src == nil {
			src = e.Target
		}
		srcJS, err := emitJSExpr(src, prog)
		if err != nil {
			return "", err
		}
		if rt := resolveTypeShallow(prog, e.Type); rt != nil {
			switch rt.Kind {
			case ir.TypeUtf8:
				return fmt.Sprintf("_valStr(%s)", srcJS), nil
			case ir.TypeInt8:
				return fmt.Sprintf("_castInt(%s, -128, 128)", srcJS), nil
			case ir.TypeInt16:
				return fmt.Sprintf("_castInt(%s, -32768, 32768)", srcJS), nil
			case ir.TypeInt32:
				return fmt.Sprintf("_castInt(%s, -2147483648, 2147483648)", srcJS), nil
			case ir.TypeInt64:
				return fmt.Sprintf("_castInt(%s, -9223372036854775808, 9223372036854775808)", srcJS), nil
			case ir.TypeUInt8:
				return fmt.Sprintf("_castUint(%s, 256)", srcJS), nil
			case ir.TypeUInt16:
				return fmt.Sprintf("_castUint(%s, 65536)", srcJS), nil
			case ir.TypeUInt32:
				return fmt.Sprintf("_castUint(%s, 4294967296)", srcJS), nil
			case ir.TypeUInt64:
				return fmt.Sprintf("_castUint(%s, 18446744073709551616)", srcJS), nil
			case ir.TypeResult:
				return "", ir.NewDiag(ir.ErrTarget, e.Span, "checked Result cast is not supported in UI runtime")
			}
		}
		return srcJS, nil
	case ir.ExprFold:
		targetJS, err := emitJSExpr(e.Target, prog)
		if err != nil {
			return "", err
		}
		initJS, err := emitJSExpr(e.Init, prog)
		if err != nil {
			return "", err
		}
		stepJS, err := emitJSExpr(e.Step, prog)
		if err != nil {
			return "", err
		}
		accVar := jsIdent(e.AccVar)
		if accVar == "" {
			accVar = "_acc"
		}
		elemVar := jsIdent(e.ElemVar)
		if elemVar == "" {
			elemVar = "_elem"
		}
		idxDecl := ""
		if e.IndexVar != "" {
			idxDecl = fmt.Sprintf("const %s = _fi; ", jsIdent(e.IndexVar))
		}
		limitCheck := ""
		if e.MaxSteps > 0 {
			limitCheck = fmt.Sprintf("if (_seq.length > %d) throw FariUIError.budget('fold input length exceeds MaxSteps %d', 'fold'); ", e.MaxSteps, e.MaxSteps)
		}
		return fmt.Sprintf("(() => { const _seq = %s || []; %slet %s = %s; try { for (let _fi = 0; _fi < _seq.length; _fi++) { %sconst %s = _seq[_fi]; %s = %s; } } catch (_fb) { if (_fb && _fb.__fariFoldBreak) return _fb.value; throw _fb; } return %s; })()",
			targetJS, limitCheck, accVar, initJS, idxDecl, elemVar, accVar, stepJS, accVar), nil
	case ir.ExprFoldContinue:
		return emitJSExpr(e.Value, prog)
	case ir.ExprFoldBreak:
		vJS, err := emitJSExpr(e.Value, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(() => { throw { __fariFoldBreak: true, value: %s }; })()", vJS), nil
	case ir.ExprCollectionOp:
		return emitJSCollOp(e, prog)
	case ir.ExprStringOp:
		return emitJSStringOp(e, prog)
	case ir.ExprCall:
		args := make([]string, len(e.Args))
		for i, a := range e.Args {
			aJS, err := emitJSExpr(a, prog)
			if err != nil {
				return "", err
			}
			args[i] = aJS
		}
		return fmt.Sprintf("_fn_%s(%s)", jsIdent(e.Name), strings.Join(args, ", ")), nil
	case ir.ExprMakeClosure:
		params := make([]string, len(e.Params))
		for i, p := range e.Params {
			params[i] = jsIdent(p.Name)
		}
		bodyJS, err := emitJSExpr(e.Body, prog)
		if err != nil {
			return "", err
		}
		if len(e.Captures) == 0 {
			return fmt.Sprintf("((%s) => (%s))", strings.Join(params, ", "), bodyJS), nil
		}
		capNames := make([]string, len(e.Captures))
		capVals := make([]string, len(e.Captures))
		for i, c := range e.Captures {
			capNames[i] = jsIdent(c.Name)
			cv, err := emitJSExpr(c.Value, prog)
			if err != nil {
				return "", err
			}
			capVals[i] = cv
		}
		return fmt.Sprintf("((%s) => (%s) => (%s))(%s)",
			strings.Join(capNames, ", "), strings.Join(params, ", "), bodyJS, strings.Join(capVals, ", ")), nil
	case ir.ExprCallClosure:
		tJS, err := emitJSExpr(e.Target, prog)
		if err != nil {
			return "", err
		}
		args := make([]string, len(e.Args))
		for i, a := range e.Args {
			aJS, err := emitJSExpr(a, prog)
			if err != nil {
				return "", err
			}
			args[i] = aJS
		}
		return fmt.Sprintf("(%s)(%s)", tJS, strings.Join(args, ", ")), nil
	default:
		return "", ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI IR expression kind %q", e.Kind)
	}
}

func isFloatExpr(prog *ir.Program, e *ir.Expr) bool {
	if e == nil {
		return false
	}
	if e.Kind == ir.ExprConst && e.ConstKind == ir.ConstFloat64 {
		return true
	}
	rt := resolveTypeShallow(prog, e.Type)
	return rt != nil && rt.Kind == ir.TypeFloat64
}

// emitJSInt is the client-side counterpart of Evaluator.checkInt.
func emitJSInt(prog *ir.Program, t *ir.Type, valJS string) string {
	bits, signed, ok := intWidth(prog, t)
	if !ok {
		return valJS
	}
	return fmt.Sprintf("_checkInt(%s, %s)", valJS, jsIntRange(bits, signed))
}

func emitJSIntBin(prog *ir.Program, t *ir.Type, op, l, r string) string {
	bits, signed, ok := intWidth(prog, t)
	if !ok {
		return fmt.Sprintf("((%s) %s (%s))", l, op, r)
	}
	return fmt.Sprintf("_intBin('%s', %s, %s, %s)", op, l, r, jsIntRange(bits, signed))
}

// jsIntRange is the "min, max" of an integer type; float64 cannot hold the 64-bit limits, so
// those are BigInt literals.
func jsIntRange(bits uint, signed bool) string {
	suffix := ""
	if bits == 64 {
		suffix = "n"
	}
	if signed {
		return fmt.Sprintf("%d%s, %d%s", int64(-1)<<(bits-1), suffix, uint64(1)<<(bits-1)-1, suffix)
	}
	return fmt.Sprintf("0, %d%s", uint64(math.MaxUint64)>>(64-bits), suffix)
}

// jsIntWidth is the trailing ", bits, signed" arguments of the client's bit operations.
func jsIntWidth(prog *ir.Program, t *ir.Type) string {
	bits, signed, ok := intWidth(prog, t)
	if !ok {
		return ""
	}
	return fmt.Sprintf(", %d, %t", bits, signed)
}

// emitJSBounded is the client-side counterpart of Evaluator.boundedOut.
func emitJSBounded(e *ir.Expr, prog *ir.Program, outJS string) (string, error) {
	okT, errT := checkedOutput(prog, e)
	if okT == nil {
		return outJS, nil
	}
	errJS, err := emitJSExpr(boundsErrExpr(prog, errT, opName(e), e.Span), prog)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("_bounded(%s, %d, %d, %s)", outJS, okT.Min, okT.Max, errJS), nil
}

func emitJSSlice(e *ir.Expr, prog *ir.Program, fn, target, lo, hi string) (string, error) {
	if okT, _ := checkedOutput(prog, e); okT != nil {
		return emitJSBounded(e, prog, fmt.Sprintf("_trySlice(%s, %s, %s, %s)", fn, target, lo, hi))
	}
	return fmt.Sprintf("%s(%s, %s, %s)", fn, target, lo, hi), nil
}

func emitJSCollOp(e *ir.Expr, prog *ir.Program) (string, error) {
	t, err := emitJSExpr(e.Target, prog)
	if err != nil {
		return "", err
	}
	argJS := func(i int) (string, error) {
		if i >= len(e.Args) {
			return "", ir.NewDiag(ir.ErrSyntax, e.Span, "collection op %s missing argument %d", e.CollOp, i)
		}
		return emitJSExpr(e.Args[i], prog)
	}
	switch e.CollOp {
	case ir.CollSeqLen:
		return fmt.Sprintf("((%s || []).length)", t), nil
	case ir.CollSeqGet:
		idx, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((_s, _i) => (_i >= 0 && _i < _s.length ? { _opt: 'some', value: _s[_i] } : { _opt: 'none' }))(%s || [], %s)", t, idx), nil
	case ir.CollSeqAppend:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("[...(%s || []), %s]", t, a0))
	case ir.CollSeqConcat:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("[...(%s || []), ...(%s || [])]", t, a0))
	case ir.CollSeqReverse:
		return fmt.Sprintf("[...(%s || [])].reverse()", t), nil
	case ir.CollSeqSlice:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		a1, err := argJS(1)
		if err != nil {
			return "", err
		}
		return emitJSSlice(e, prog, "_seqSlice", t, a0, a1)
	case ir.CollSeqFilter:
		fn, err := emitJSCallable(e, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s || []).filter(%s)", t, fn), nil
	case ir.CollSeqMap:
		fn, err := emitJSCallable(e, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s || []).map(%s)", t, fn), nil
	case ir.CollSeqZip:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_seqZip(%s, %s)", t, a0), nil
	case ir.CollSeqPartition:
		fn, err := emitJSCallable(e, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_seqPartition(%s, %s)", t, fn), nil
	case ir.CollSeqDistinct:
		if e.KeyFn != nil {
			kfn, err := emitJSExpr(e.KeyFn, prog)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("_seqDistinct(%s, %s)", t, kfn), nil
		}
		if e.Closure != nil || e.Name != "" {
			kfn, err := emitJSCallable(e, prog)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("_seqDistinct(%s, %s)", t, kfn), nil
		}
		return fmt.Sprintf("_seqDistinct(%s, null)", t), nil
	case ir.CollSeqSort:
		desc := e.SortOrder == ir.OrderDesc
		arity := sortCallableArityForJS(e, prog)
		if arity == 2 {
			cmpFn, err := emitJSCallable(e, prog)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("_seqSortCmp(%s, %s, %t)", t, cmpFn, desc), nil
		}
		if e.KeyFn != nil || e.Closure != nil || e.Name != "" {
			var kfn string
			var err error
			if e.KeyFn != nil {
				kfn, err = emitJSExpr(e.KeyFn, prog)
			} else {
				kfn, err = emitJSCallable(e, prog)
			}
			if err != nil {
				return "", err
			}
			if desc {
				return fmt.Sprintf("[...(%s || [])].sort((a, b) => _cmpVals((%s)(b), (%s)(a)))", t, kfn, kfn), nil
			}
			return fmt.Sprintf("[...(%s || [])].sort((a, b) => _cmpVals((%s)(a), (%s)(b)))", t, kfn, kfn), nil
		}
		if desc {
			return fmt.Sprintf("[...(%s || [])].sort((a, b) => _cmpVals(b, a))", t), nil
		}
		return fmt.Sprintf("[...(%s || [])].sort((a, b) => _cmpVals(a, b))", t), nil
	case ir.CollMapNew:
		return "Object.create(null)", nil
	case ir.CollMapLen:
		return fmt.Sprintf("Object.keys(%s || {}).length", t), nil
	case ir.CollMapHas:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Object.prototype.hasOwnProperty.call(%s || {}, _valStr(%s))", t, a0), nil
	case ir.CollMapGet:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("((_m, _k) => Object.prototype.hasOwnProperty.call(_m, _k) ? { _opt: 'some', value: _m[_k] } : { _opt: 'none' })(%s || {}, _valStr(%s))", t, a0), nil
	case ir.CollMapPut:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		a1, err := argJS(1)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("_recUpdate(%s, [[_valStr(%s), %s]])", t, a0, a1))
	case ir.CollMapDelete:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_mapDelete(%s, _valStr(%s))", t, a0), nil
	case ir.CollMapKeys:
		return fmt.Sprintf("_mapKeys(%s)", t), nil
	case ir.CollMapEntries:
		return fmt.Sprintf("_mapEntries(%s)", t), nil
	case ir.CollSetNew:
		return "[]", nil
	case ir.CollSetLen:
		return fmt.Sprintf("((%s || []).length)", t), nil
	case ir.CollSetHas:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_setHas(%s, %s)", t, a0), nil
	case ir.CollSetAdd:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("_setAdd(%s, %s)", t, a0))
	case ir.CollSetRemove:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_setRemove(%s, %s)", t, a0), nil
	case ir.CollSetUnion:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("_setUnion(%s, %s)", t, a0))
	case ir.CollSetIntersect:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("_setIntersect(%s, %s)", t, a0))
	case ir.CollSetDiff:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("_setDiff(%s, %s)", t, a0))
	case ir.CollSetItems:
		return fmt.Sprintf("[...(%s || [])]", t), nil
	case ir.CollQueueNew:
		return "[]", nil
	case ir.CollQueueLen:
		return fmt.Sprintf("((%s || []).length)", t), nil
	case ir.CollQueuePush:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("[...(%s || []), %s]", t, a0))
	case ir.CollQueuePeek:
		return fmt.Sprintf("((_q) => _q.length > 0 ? { _opt: 'some', value: _q[0] } : { _opt: 'none' })(%s || [])", t), nil
	case ir.CollQueuePop:
		mode := queuePopMode(prog, e.Type)
		return fmt.Sprintf("_queuePop(%s, %s)", t, jsStr(mode)), nil
	default:
		return "", ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI collection op %q", e.CollOp)
	}
}

func sortCallableArityForJS(e *ir.Expr, prog *ir.Program) int {
	if e.Closure != nil && e.Closure.Kind == ir.ExprMakeClosure {
		return len(e.Closure.Params)
	}
	if e.Name != "" && prog != nil {
		if fn := prog.LookupFunc(e.Name); fn != nil {
			return len(fn.Params)
		}
	}
	return 1
}

func emitJSCallable(e *ir.Expr, prog *ir.Program) (string, error) {
	if e.Closure != nil {
		return emitJSExpr(e.Closure, prog)
	}
	if e.Name != "" {
		return "_fn_" + jsIdent(e.Name), nil
	}
	return "", ir.NewDiag(ir.ErrScope, e.Span, "missing callable for %s", e.CollOp)
}

func emitJSStringOp(e *ir.Expr, prog *ir.Program) (string, error) {
	e = withTarget(e)
	t, err := emitJSExpr(e.Target, prog)
	if err != nil {
		return "", err
	}
	argJS := func(i int) (string, error) {
		if i >= len(e.Args) {
			return "", ir.NewDiag(ir.ErrSyntax, e.Span, "string op %s missing argument %d", e.StringOp, i)
		}
		return emitJSExpr(e.Args[i], prog)
	}
	switch e.StringOp {
	case ir.StrByteLen:
		return fmt.Sprintf("_utf8ByteLen(String(%s))", t), nil
	case ir.StrScalarLen:
		return fmt.Sprintf("Array.from(String(%s)).length", t), nil
	case ir.StrByteAt:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_strByteAt(String(%s), %s)", t, a0), nil
	case ir.StrScalarAt:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("_strScalarAt(String(%s), %s)", t, a0), nil
	case ir.StrByteSlice:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		a1, err := argJS(1)
		if err != nil {
			return "", err
		}
		return emitJSSlice(e, prog, "_strByteSlice", fmt.Sprintf("String(%s)", t), a0, a1)
	case ir.StrScalarSlice:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		a1, err := argJS(1)
		if err != nil {
			return "", err
		}
		return emitJSSlice(e, prog, "_strScalarSlice", fmt.Sprintf("String(%s)", t), a0, a1)
	case ir.StrSplit:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		if partMax := splitPartMax(prog, e); partMax > 0 {
			return emitJSBounded(e, prog, fmt.Sprintf("_strSplit(String(%s), String(%s), %d)", t, a0, partMax))
		}
		return emitJSBounded(e, prog, fmt.Sprintf("_strSplit(String(%s), String(%s))", t, a0))
	case ir.StrJoin:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("((%s || []).map(_valStr).join(String(%s)))", t, a0))
	case ir.StrTrim:
		return fmt.Sprintf("String(%s).trim()", t), nil
	case ir.StrConcat:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return emitJSBounded(e, prog, fmt.Sprintf("(String(%s) + String(%s))", t, a0))
	case ir.StrContains:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("String(%s).includes(String(%s))", t, a0), nil
	case ir.StrStartsWith:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("String(%s).startsWith(String(%s))", t, a0), nil
	case ir.StrEndsWith:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("String(%s).endsWith(String(%s))", t, a0), nil
	case ir.StrEq:
		a0, err := argJS(0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(String(%s) === String(%s))", t, a0), nil
	default:
		return "", ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI string op %q", e.StringOp)
	}
}

func emitJSStmt(st *ir.Stmt, prog *ir.Program) (string, error) {
	if st == nil {
		return "", nil
	}
	switch st.Kind {
	case ir.StmtLet:
		kw := "const"
		if st.Mutable {
			kw = "let"
		}
		valJS, err := emitJSExpr(st.Value, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("  %s %s = %s;\n", kw, jsIdent(st.Name), valJS), nil
	case ir.StmtAssign:
		valJS, err := emitJSExpr(st.Value, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("  %s = %s;\n", jsIdent(st.Name), valJS), nil
	case ir.StmtExpr:
		eJS, err := emitJSExpr(st.Expr, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("  %s;\n", eJS), nil
	case ir.StmtReturn:
		valJS, err := emitJSExpr(st.Value, prog)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("  return %s;\n", valJS), nil
	case ir.StmtIf:
		condJS, err := emitJSExpr(st.Cond, prog)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "  if (%s) {\n", condJS)
		for _, sub := range st.Then {
			subJS, err := emitJSStmt(sub, prog)
			if err != nil {
				return "", err
			}
			b.WriteString(subJS)
		}
		if len(st.Else) > 0 {
			b.WriteString("  } else {\n")
			for _, sub := range st.Else {
				subJS, err := emitJSStmt(sub, prog)
				if err != nil {
					return "", err
				}
				b.WriteString(subJS)
			}
		}
		b.WriteString("  }\n")
		return b.String(), nil
	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		scrutJS, err := emitJSExpr(scrut, prog)
		if err != nil {
			return "", err
		}
		var scrutType *ir.Type
		if scrut != nil {
			scrutType = scrut.Type
		}
		var b strings.Builder
		fmt.Fprintf(&b, "  { const _msv = %s; let _matched = false;\n", scrutJS)
		for _, arm := range st.Arms {
			cond, binds, err := emitJSPattern(arm.Pattern, "_msv", scrutType, prog)
			if err != nil {
				return "", err
			}
			bodyJS, err := emitJSExpr(arm.Body, prog)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "    if (!_matched && (%s)) {\n%s", cond, binds)
			if arm.Guard != nil {
				guardJS, err := emitJSExpr(arm.Guard, prog)
				if err != nil {
					return "", err
				}
				fmt.Fprintf(&b, "      if (%s) { _matched = true; %s; }\n", guardJS, bodyJS)
			} else {
				fmt.Fprintf(&b, "      _matched = true; %s;\n", bodyJS)
			}
			b.WriteString("    }\n")
		}
		b.WriteString("    if (!_matched) throw FariUIError.boundary('non-exhaustive match statement', 'match');\n  }\n")
		return b.String(), nil
	case ir.StmtRepeat:
		if st.MaxIters == 0 {
			return "", ir.NewDiag(ir.ErrBound, st.Span, "repeat statement requires positive max_iters")
		}
		var b strings.Builder
		prefix := ""
		if st.Label != "" {
			prefix = jsIdent(st.Label) + ": "
		}
		fmt.Fprintf(&b, "  %sfor (let _ri = 0; _ri < %d; _ri++) {\n", prefix, st.MaxIters)
		for _, sub := range st.Body {
			subJS, err := emitJSStmt(sub, prog)
			if err != nil {
				return "", err
			}
			b.WriteString(subJS)
		}
		b.WriteString("  }\n")
		return b.String(), nil
	case ir.StmtBreak:
		if st.Label != "" {
			return fmt.Sprintf("  break %s;\n", jsIdent(st.Label)), nil
		}
		return "  break;\n", nil
	case ir.StmtContinue:
		if st.Label != "" {
			return fmt.Sprintf("  continue %s;\n", jsIdent(st.Label)), nil
		}
		return "  continue;\n", nil
	default:
		return "", ir.NewDiag(ir.ErrTarget, st.Span, "unsupported UI statement kind %q", st.Kind)
	}
}

func emitJSPattern(p *ir.Pattern, target string, scrutType *ir.Type, prog *ir.Program) (string, string, error) {
	if p == nil {
		return "false", "", nil
	}
	rt := resolveTypeShallow(prog, scrutType)
	switch p.Kind {
	case ir.PatWildcard:
		return "true", "", nil
	case ir.PatVar:
		return "true", fmt.Sprintf("    const %s = %s;\n", jsIdent(p.Name), target), nil
	case ir.PatConst:
		cJS, err := emitJSExpr(p.Const, prog)
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf("_deepEqual(%s, %s)", target, cJS), "", nil
	case ir.PatRange:
		loJS, err := emitJSExpr(p.Low, prog)
		if err != nil {
			return "", "", err
		}
		hiJS, err := emitJSExpr(p.High, prog)
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf("(_cmpVals(%s, %s) >= 0 && _cmpVals(%s, %s) <= 0)", target, loJS, target, hiJS), "", nil
	case ir.PatSome:
		c := fmt.Sprintf("(%s && %s._opt === 'some')", target, target)
		if len(p.Sub) > 0 {
			var elemT *ir.Type
			if rt != nil && rt.Kind == ir.TypeOption {
				elemT = rt.Elem
			}
			sc, sb, err := emitJSPattern(p.Sub[0], target+".value", elemT, prog)
			if err != nil {
				return "", "", err
			}
			return fmt.Sprintf("(%s && %s)", c, sc), sb, nil
		}
		return c, "", nil
	case ir.PatNone:
		return fmt.Sprintf("(%s && %s._opt === 'none')", target, target), "", nil
	case ir.PatOk:
		c := fmt.Sprintf("(%s && typeof %s === 'object' && Object.prototype.hasOwnProperty.call(%s, 'ok'))", target, target, target)
		if len(p.Sub) > 0 {
			var okT *ir.Type
			if rt != nil && rt.Kind == ir.TypeResult {
				okT = rt.Elem
			}
			sc, sb, err := emitJSPattern(p.Sub[0], target+".ok", okT, prog)
			if err != nil {
				return "", "", err
			}
			return fmt.Sprintf("(%s && %s)", c, sc), sb, nil
		}
		return c, "", nil
	case ir.PatErr:
		c := fmt.Sprintf("(%s && typeof %s === 'object' && Object.prototype.hasOwnProperty.call(%s, 'err'))", target, target, target)
		if len(p.Sub) > 0 {
			var errT *ir.Type
			if rt != nil && rt.Kind == ir.TypeResult {
				errT = rt.Err
			}
			sc, sb, err := emitJSPattern(p.Sub[0], target+".err", errT, prog)
			if err != nil {
				return "", "", err
			}
			return fmt.Sprintf("(%s && %s)", c, sc), sb, nil
		}
		return c, "", nil
	case ir.PatChoice:
		conds := []string{fmt.Sprintf("(%s && %s._variant === %s)", target, target, jsStr(p.Name))}
		var bb strings.Builder
		if len(p.Sub) > 0 {
			vFields, ok := resolveChoiceVariantFields(prog, scrutType, p.TypeName, p.Name, len(p.Sub))
			if !ok {
				return "", "", ir.NewDiag(ir.ErrTarget, p.Span, "cannot resolve positional choice pattern %q with %d subpatterns", p.Name, len(p.Sub))
			}
			for i, sub := range p.Sub {
				fname := vFields[i].Name
				fc, fb, err := emitJSPattern(sub, fmt.Sprintf("%s[%s]", target, jsStr(fname)), vFields[i].Type, prog)
				if err != nil {
					return "", "", err
				}
				conds = append(conds, fmt.Sprintf("Object.prototype.hasOwnProperty.call(%s, %s)", target, jsStr(fname)), fc)
				bb.WriteString(fb)
			}
		}
		var namedFields []ir.FieldDecl
		if len(p.Fields) > 0 {
			namedFields, _ = resolveChoiceVariantFields(prog, scrutType, p.TypeName, p.Name, -1)
		}
		for _, fp := range p.Fields {
			var ft *ir.Type
			for _, fd := range namedFields {
				if fd.Name == fp.Name {
					ft = fd.Type
					break
				}
			}
			fc, fb, err := emitJSPattern(fp.Pattern, fmt.Sprintf("%s[%s]", target, jsStr(fp.Name)), ft, prog)
			if err != nil {
				return "", "", err
			}
			conds = append(conds, fmt.Sprintf("Object.prototype.hasOwnProperty.call(%s, %s)", target, jsStr(fp.Name)), fc)
			bb.WriteString(fb)
		}
		return strings.Join(conds, " && "), bb.String(), nil
	case ir.PatRecord:
		conds := []string{fmt.Sprintf("(%s && typeof %s === 'object' && !Array.isArray(%s))", target, target, target)}
		var bb strings.Builder
		for _, fp := range p.Fields {
			var ft *ir.Type
			if rt != nil && rt.Kind == ir.TypeRecord {
				for _, fd := range rt.Fields {
					if fd.Name == fp.Name {
						ft = fd.Type
						break
					}
				}
			}
			fc, fb, err := emitJSPattern(fp.Pattern, fmt.Sprintf("%s[%s]", target, jsStr(fp.Name)), ft, prog)
			if err != nil {
				return "", "", err
			}
			conds = append(conds, fmt.Sprintf("Object.prototype.hasOwnProperty.call(%s, %s)", target, jsStr(fp.Name)), fc)
			bb.WriteString(fb)
		}
		return strings.Join(conds, " && "), bb.String(), nil
	case ir.PatTuple:
		conds := []string{fmt.Sprintf("(Array.isArray(%s) && %s.length === %d)", target, target, len(p.Sub))}
		var bb strings.Builder
		for i, sub := range p.Sub {
			var et *ir.Type
			if rt != nil && rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
				et = rt.Elems[i]
			}
			sc, sb, err := emitJSPattern(sub, fmt.Sprintf("%s[%d]", target, i), et, prog)
			if err != nil {
				return "", "", err
			}
			conds = append(conds, sc)
			bb.WriteString(sb)
		}
		return strings.Join(conds, " && "), bb.String(), nil
	default:
		return "", "", ir.NewDiag(ir.ErrTarget, p.Span, "unsupported UI match pattern kind %q", p.Kind)
	}
}

func jsStr(s string) string {
	b, _ := json.Marshal(s)
	// Escape U+2028/U+2029 and </script> defensively in JS string literals.
	out := strings.ReplaceAll(string(b), "\u2028", `\u2028`)
	out = strings.ReplaceAll(out, "\u2029", `\u2029`)
	out = strings.ReplaceAll(out, "</", `<\/`)
	return out
}

func jsIdent(s string) string {
	if s == "" || isUnsafeJSKey(s) {
		return "_v"
	}
	return s
}
