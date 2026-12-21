package codegen

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (e *libEmitter) optionElemType(optTy, seqTy spec.Type) spec.Type {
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

func (e *libEmitter) seqElemType(types ...spec.Type) spec.Type {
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

func (e *libEmitter) emitEq(a, b string, lt, rt spec.Type, neg bool, indent, zeroRet string) string {
	if e.isOpaqueBytesEq(lt) || e.isOpaqueBytesEq(rt) {
		if e.isOpaqueBytesEq(lt) {
			b = e.convertExpr(b, rt, lt, indent, zeroRet)
		} else {
			a = e.convertExpr(a, lt, rt, indent, zeroRet)
		}
		if neg {
			return fmt.Sprintf("(!%s.Equal(%s))", a, b)
		}
		return fmt.Sprintf("%s.Equal(%s)", a, b)
	}
	if e.isRawBytes(lt) || e.isRawBytes(rt) {
		e.useImport("bytes")
		rawTy := &spec.TBytes{Kind: spec.BytesRaw}
		a = e.convertExpr(a, lt, rawTy, indent, zeroRet)
		b = e.convertExpr(b, rt, rawTy, indent, zeroRet)
		if neg {
			return fmt.Sprintf("(!bytes.Equal(%s, %s))", a, b)
		}
		return fmt.Sprintf("bytes.Equal(%s, %s)", a, b)
	}
	if e.isUint64Backed(lt) && e.isUint64Backed(rt) && e.goType(lt) != e.goType(rt) {
		a = fmt.Sprintf("uint64(%s)", a)
		b = fmt.Sprintf("uint64(%s)", b)
	}
	if neg {
		return fmt.Sprintf("(%s != %s)", a, b)
	}
	return fmt.Sprintf("(%s == %s)", a, b)
}

func (e *libEmitter) emitOrd(op, a, b string, lt, rt spec.Type, span spec.Span) (string, bool, *spec.Diag) {
	// Go orders integer-backed choice tags by declaration position. It has
	// no relational operators on bool, where Fari orders false before true.
	if p, ok := e.unwrapAlias(lt).(*spec.TPrim); ok && p.Kind == spec.PrimBool {
		switch op {
		case "<":
			return fmt.Sprintf("(!(%s) && (%s))", a, b), false, nil
		case "<=":
			return fmt.Sprintf("(!(%s) || (%s))", a, b), false, nil
		case ">":
			return fmt.Sprintf("((%s) && !(%s))", a, b), false, nil
		case ">=":
			return fmt.Sprintf("((%s) || !(%s))", a, b), false, nil
		}
	}
	if n, ok := e.unwrapAlias(lt).(*spec.TNominal); ok {
		if _, record := e.records[n.ID.Name]; record {
			return "", false, spec.NewDiag(spec.ErrTarget, span, "go_library does not support ordering record %s", n.ID.Name)
		}
	}
	if e.isUint64Backed(lt) && e.isUint64Backed(rt) && e.goType(lt) != e.goType(rt) {
		a = fmt.Sprintf("uint64(%s)", a)
		b = fmt.Sprintf("uint64(%s)", b)
	}
	return fmt.Sprintf("(%s %s %s)", a, op, b), false, nil
}

// A proof for the right operand may depend on the left operand. Keep any
// emitted checks, calls and early returns inside the short-circuit branch.
func (e *libEmitter) emitShortCircuit(x *spec.IRPrim, indent, zeroRet string) (string, bool, *spec.Diag) {
	left, exited, d := e.emitExpr(x.Args[0], indent, zeroRet)
	if d != nil || exited {
		return "", exited, d
	}
	var right string
	body := e.captureBody(func() {
		right, exited, d = e.emitExpr(x.Args[1], indent+"\t", zeroRet)
	})
	if d != nil {
		return "", false, d
	}
	op, negate := "&&", ""
	if x.Op == "or" || x.Op == "||" {
		op, negate = "||", "!"
	}
	if len(body) == 0 && !exited {
		return fmt.Sprintf("(%s %s %s)", left, op, right), false, nil
	}
	result := e.freshTmp()
	fmt.Fprintf(&e.body, "%s%s := %s\n%sif %s%s {\n", indent, result, left, indent, negate, result)
	e.body.Write(body)
	if !exited {
		fmt.Fprintf(&e.body, "%s\t%s = %s\n", indent, result, right)
	}
	fmt.Fprintf(&e.body, "%s}\n", indent)
	return result, false, nil
}

func (e *libEmitter) emitPrim(x *spec.IRPrim, indent, zeroRet string) (string, bool, *spec.Diag) {
	switch x.Op {
	case "and", "&&", "or", "||":
		if len(x.Args) == 2 {
			return e.emitShortCircuit(x, indent, zeroRet)
		}
	}
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, exited, d := e.emitExpr(a, indent, zeroRet)
		if d != nil || exited {
			return "", exited, d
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
			return fmt.Sprintf(e.prelude("@mustLine(%s)"), args[0]), false, nil
		}
	case "parse_line":
		if len(args) == 1 {
			if resTy, ok := e.unwrapAlias(x.Type).(*spec.TResult); ok && e.goType(resTy.Err) == "string" {
				tmp := e.freshTmp()
				lv := e.freshTmp()
				fmt.Fprintf(&e.body, e.prelude("%svar %s @Result[@Line, string]\n%sif %s, err := @ParseLine(%s); err != nil {\n%s\t%s = @Err[@Line, string](err.Error())\n%s} else {\n%s\t%s = @Ok[@Line, string](%s)\n%s}\n"),
					indent, tmp, indent, lv, args[0], indent, tmp, indent, indent, tmp, lv, indent)
				return tmp, false, nil
			}
			tmp := e.freshTmp()
			fmt.Fprintf(&e.body, e.prelude("%s%s, err := @ParseLine(%s)\n%sif err != nil {\n%s\treturn %s, err\n%s}\n"),
				indent, tmp, args[0], indent, indent, zeroRet, indent)
			return tmp, false, nil
		}
	case "eq", "==":
		if len(args) == 2 {
			return e.emitEq(args[0], args[1], exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1]), false, indent, zeroRet), false, nil
		}
	case "neq", "!=":
		if len(args) == 2 {
			return e.emitEq(args[0], args[1], exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1]), true, indent, zeroRet), false, nil
		}
	case "lt", "<":
		if len(args) == 2 {
			return e.emitOrd("<", args[0], args[1], exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1]), x.Span)
		}
	case "lte", "<=":
		if len(args) == 2 {
			return e.emitOrd("<=", args[0], args[1], exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1]), x.Span)
		}
	case "gt", ">":
		if len(args) == 2 {
			return e.emitOrd(">", args[0], args[1], exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1]), x.Span)
		}
	case "gte", ">=":
		if len(args) == 2 {
			return e.emitOrd(">=", args[0], args[1], exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1]), x.Span)
		}
	case "/":
		if len(args) == 2 && e.isUint64Backed(exprTypeOf(x.Args[0])) && e.isUint64Backed(exprTypeOf(x.Args[1])) {
			// The checker proves a positive divisor. Evaluate it once and
			// defend the Go boundary even if the emitter receives bad IR.
			e.useImport("errors")
			divisor := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := uint64(%s)\n", indent, divisor, args[1])
			fmt.Fprintf(&e.body, "%sif %s == 0 { return %s, errors.New(\"division by zero\") }\n", indent, divisor, zeroRet)
			return fmt.Sprintf("(uint64(%s) / %s)", args[0], divisor), false, nil
		}
	case "not", "!":
		if len(args) == 1 {
			return fmt.Sprintf("(!%s)", args[0]), false, nil
		}
	case "contains":
		if len(args) == 2 {
			e.useImport("strings")
			return fmt.Sprintf("strings.Contains(%s, %s)", asStr(0), asStr(1)), false, nil
		}
	case "contains_question":
		if len(args) == 1 {
			e.useImport("strings")
			return fmt.Sprintf("strings.Contains(%s, \"?\")", asStr(0)), false, nil
		}
	case "len":
		if len(args) == 1 {
			return fmt.Sprintf("uint64(len(%s))", asStr(0)), false, nil
		}
	case "head":
		if len(args) == 1 {
			elemTy := e.optionElemType(x.Type, exprTypeOf(x.Args[0]))
			elemGo := e.goType(elemTy)
			sv := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, e.prelude("%s%s := %s\n%s%s := @None[%s]()\n%sif len(%s) > 0 {\n%s\t%s = @Some[%s](%s)\n%s}\n"),
				indent, sv, args[0], indent, rv, elemGo, indent, sv, indent, rv, elemGo, e.copyExpr(fmt.Sprintf("%s[0]", sv), elemTy), indent)
			return rv, false, nil
		}
	case "first_of":
		if len(args) == 1 {
			e.useImport("errors")
			sv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%sif len(%s) == 0 {\n%s\treturn %s, errors.New(\"first_of on empty sequence\")\n%s}\n",
				indent, sv, args[0], indent, sv, indent, zeroRet, indent)
			elemTy := x.Type
			if elemTy == nil {
				elemTy = e.seqElemType(exprTypeOf(x.Args[0]))
			}
			return e.copyExpr(fmt.Sprintf("%s[0]", sv), elemTy), false, nil
		}
	case "at":
		if len(args) == 2 {
			e.useImport("fmt")
			sv := e.freshTmp()
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%s%s := uint64(%s)\n%sif %s >= uint64(len(%s)) {\n%s\treturn %s, fmt.Errorf(\"index %%d out of bounds (len %%d)\", %s, len(%s))\n%s}\n",
				indent, sv, args[0], indent, iv, args[1], indent, iv, sv, indent, zeroRet, iv, sv, indent)
			elemTy := x.Type
			if elemTy == nil {
				elemTy = e.seqElemType(exprTypeOf(x.Args[0]))
			}
			return e.copyExpr(fmt.Sprintf("%s[%s]", sv, iv), elemTy), false, nil
		}
	case "get":
		if len(args) == 2 {
			elemTy := e.optionElemType(x.Type, exprTypeOf(x.Args[0]))
			elemGo := e.goType(elemTy)
			sv := e.freshTmp()
			iv := e.freshTmp()
			rv := e.freshTmp()
			fmt.Fprintf(&e.body, e.prelude("%s%s := %s\n%s%s := uint64(%s)\n%s%s := @None[%s]()\n%sif %s < uint64(len(%s)) {\n%s\t%s = @Some[%s](%s)\n%s}\n"),
				indent, sv, args[0], indent, iv, args[1], indent, rv, elemGo, indent, iv, sv, indent, rv, elemGo, e.copyExpr(fmt.Sprintf("%s[%s]", sv, iv), elemTy), indent)
			return rv, false, nil
		}
	case "append":
		if len(args) == 2 {
			elemTy := e.seqElemType(x.Type, exprTypeOf(x.Args[0]), exprTypeOf(x.Args[1]))
			elemGo := e.goType(elemTy)
			wantSeq := &spec.TSeq{Elem: elemTy}
			aExpr := e.convertExpr(args[0], exprTypeOf(x.Args[0]), wantSeq, indent, zeroRet)
			bExpr := e.convertExpr(args[1], exprTypeOf(x.Args[1]), wantSeq, indent, zeroRet)
			av := e.freshTmp()
			bv := e.freshTmp()
			ov := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n%s%s := %s\n%s%s := make([]%s, 0, len(%s)+len(%s))\n",
				indent, av, aExpr, indent, bv, bExpr, indent, ov, elemGo, av, bv)
			if e.needsCopy(elemTy) {
				iv := e.freshTmp()
				fmt.Fprintf(&e.body, "%sfor _, %s := range %s {\n%s\t%s = append(%s, %s)\n%s}\n",
					indent, iv, av, indent, ov, ov, e.copyExpr(iv, elemTy), indent)
				fmt.Fprintf(&e.body, "%sfor _, %s := range %s {\n%s\t%s = append(%s, %s)\n%s}\n",
					indent, iv, bv, indent, ov, ov, e.copyExpr(iv, elemTy), indent)
			} else {
				fmt.Fprintf(&e.body, "%s%s = append(%s, %s...)\n%s%s = append(%s, %s...)\n",
					indent, ov, ov, av, indent, ov, ov, bv)
			}
			return ov, false, nil
		}
	case "fields":
		if len(args) == 1 {
			switch it := e.unwrapAlias(exprTypeOf(x.Args[0])).(type) {
			case *spec.TRecord:
				mv := e.freshTmp()
				cp := e.freshTmp()
				kv := e.freshTmp()
				vv := e.freshTmp()
				fmt.Fprintf(&e.body, "%s%s := %s\n%s%s := make(map[string]any, len(%s))\n%sfor %s, %s := range %s {\n%s\t%s[%s] = %s\n%s}\n",
					indent, mv, args[0], indent, cp, mv, indent, kv, vv, mv, indent, cp, kv, vv, indent)
				return cp, false, nil
			case *spec.TNominal:
				if rd, ok := e.records[it.ID.Name]; ok {
					if len(rd.Fields) == 0 {
						return "map[string]any{}", false, nil
					}
					rv := e.freshTmp()
					fmt.Fprintf(&e.body, "%s%s := %s\n", indent, rv, args[0])
					entries := make([]string, len(rd.Fields))
					for i, f := range rd.Fields {
						entries[i] = fmt.Sprintf("%q: %s.%s()", f.Name, rv, exportIdent(f.Name))
					}
					return fmt.Sprintf("map[string]any{%s}", strings.Join(entries, ", ")), false, nil
				}
				if it.ID.Name == "Ruling" {
					rv := e.freshTmp()
					fmt.Fprintf(&e.body, "%s%s := %s\n", indent, rv, args[0])
					return fmt.Sprintf("map[string]any{\"verdict\": %s.Verdict(), \"reason\": %s.Reason(), \"recourse\": %s.Recourse()}", rv, rv, rv), false, nil
				}
			}
		}
	case "checked_add":
		if len(args) == 2 {
			return fmt.Sprintf("(%s + %s)", args[0], args[1]), false, nil
		}
	case "checked_sub":
		if len(args) == 2 {
			return fmt.Sprintf("(%s - %s)", args[0], args[1]), false, nil
		}
	}
	return "", false, spec.NewDiag(spec.ErrTarget, x.Span, "unsupported primitive %q in go_library target", x.Op)
}
