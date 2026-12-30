package emitotp

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (e *emitter) emitTypeValidators(out *strings.Builder) {
	types := make([]ir.TypeDecl, len(e.prog.Types))
	copy(types, e.prog.Types)
	sort.Slice(types, func(i, j int) bool { return types[i].Name < types[j].Name })
	for _, td := range types {
		if td.Body == nil {
			continue
		}
		fnName := "valid_" + sanitizeErlIdent(td.Name)
		fmt.Fprintf(out, "%s(V) ->\n    %s.\n\n", fnName, e.typeCheckExpr("V", td.Body, map[string]bool{td.Name: true}))
	}
}

func (e *emitter) typeCheckExpr(v string, t *ir.Type, seen map[string]bool) string {
	if t == nil {
		return "true"
	}
	switch t.Kind {
	case ir.TypeUnit:
		return fmt.Sprintf("(%s =:= ok)", v)
	case ir.TypeNever:
		return "false"
	case ir.TypeBool:
		return fmt.Sprintf("is_boolean(%s)", v)
	case ir.TypeInt8:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= -128 andalso %s =< 127)", v, v, v)
	case ir.TypeInt16:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= -32768 andalso %s =< 32767)", v, v, v)
	case ir.TypeInt32:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= -2147483648 andalso %s =< 2147483647)", v, v, v)
	case ir.TypeInt64:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= -9223372036854775808 andalso %s =< 9223372036854775807)", v, v, v)
	case ir.TypeUInt8:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= 0 andalso %s =< 255)", v, v, v)
	case ir.TypeUInt16:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= 0 andalso %s =< 65535)", v, v, v)
	case ir.TypeUInt32:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= 0 andalso %s =< 4294967295)", v, v, v)
	case ir.TypeUInt64:
		return fmt.Sprintf("(is_integer(%s) andalso %s >= 0 andalso %s =< 18446744073709551615)", v, v, v)
	case ir.TypeFixed:
		if t.Precision > 0 && t.Precision < 19 {
			lim := pow10Int64(t.Precision) - 1
			return fmt.Sprintf("(is_tuple(%s) andalso tuple_size(%s) =:= 3 andalso element(1, %s) =:= fixed andalso is_integer(element(2, %s)) andalso element(2, %s) >= -%d andalso element(2, %s) =< %d)", v, v, v, v, v, lim, v, lim)
		}
		return fmt.Sprintf("(is_tuple(%s) andalso tuple_size(%s) =:= 3 andalso element(1, %s) =:= fixed andalso is_integer(element(2, %s)))", v, v, v, v)
	case ir.TypeTimestamp, ir.TypeDuration:
		return fmt.Sprintf("is_integer(%s)", v)
	case ir.TypeUtf8:
		return fmt.Sprintf("(is_binary(%s) andalso byte_size(%s) >= %d andalso byte_size(%s) =< %d andalso (%s =:= unicode:characters_to_binary(%s, utf8, utf8)))",
			v, v, t.Min, v, t.Max, v, v)
	case ir.TypeBytes:
		return fmt.Sprintf("(is_binary(%s) andalso byte_size(%s) >= %d andalso byte_size(%s) =< %d)", v, v, t.Min, v, t.Max)
	case ir.TypeSeq:
		elemVar := e.freshVar("El")
		return fmt.Sprintf("(is_list(%s) andalso length(%s) >= %d andalso length(%s) =< %d andalso lists:all(fun(%s) -> %s end, %s))",
			v, v, t.Min, v, t.Max, elemVar, e.typeCheckExpr(elemVar, t.Elem, seen), v)
	case ir.TypeMap:
		return fmt.Sprintf("(is_map(%s) andalso map_size(%s) =< %d)", v, v, t.Max)
	case ir.TypeSet, ir.TypeQueue:
		return fmt.Sprintf("(is_list(%s) andalso length(%s) =< %d)", v, v, t.Max)
	case ir.TypePQueue:
		return fmt.Sprintf("(is_map(%s) andalso maps:is_key(items, %s) andalso length(maps:get(items, %s)) =< %d)", v, v, v, t.Max)
	case ir.TypeArena:
		return fmt.Sprintf("(is_map(%s) andalso maps:is_key(entries, %s) andalso maps:is_key(cap, %s))", v, v, v)
	case ir.TypeRef:
		return fmt.Sprintf("(is_tuple(%s) andalso tuple_size(%s) =:= 2 andalso element(1, %s) =:= ref)", v, v, v)
	case ir.TypeJsonValue:
		return fmt.Sprintf("(%s =:= null orelse is_boolean(%s) orelse is_integer(%s) orelse is_binary(%s) orelse is_list(%s) orelse is_map(%s) orelse (is_tuple(%s) andalso tuple_size(%s) =:= 2 andalso element(1, %s) =:= fari_json_dec andalso is_binary(element(2, %s))))", v, v, v, v, v, v, v, v, v, v)
	case ir.TypeJsonPresence:
		inner := e.freshVar("JP")
		return fmt.Sprintf("(%s =:= missing orelse %s =:= null orelse (is_tuple(%s) andalso tuple_size(%s) =:= 2 andalso element(1, %s) =:= value andalso (fun(%s) -> %s end)(element(2, %s))))",
			v, v, v, v, v, inner, e.typeCheckExpr(inner, t.Elem, seen), v)
	case ir.TypeClosure:
		return fmt.Sprintf("is_function(%s, %d)", v, len(t.Params))
	case ir.TypeTicket:
		return fmt.Sprintf("(is_tuple(%s) andalso tuple_size(%s) =:= 5 andalso element(1, %s) =:= fari_ticket)", v, v, v)
	case ir.TypeActorRef:
		return fmt.Sprintf("(is_pid(%s) orelse (is_tuple(%s) andalso tuple_size(%s) =:= 4 andalso element(1, %s) =:= actor_ref andalso is_pid(element(2, %s))))", v, v, v, v, v)
	case ir.TypeFloat64, ir.TypeChannel, ir.TypeHostHandle:
		return e.fail(t.Span, "unsupported type %s in runtime validator on erlang_otp", t.Kind)
	case ir.TypeOption:
		inner := e.freshVar("Opt")
		return fmt.Sprintf("(%s =:= none orelse (is_tuple(%s) andalso tuple_size(%s) =:= 2 andalso element(1, %s) =:= some andalso (fun(%s) -> %s end)(element(2, %s))))",
			v, v, v, v, inner, e.typeCheckExpr(inner, t.Elem, seen), v)
	case ir.TypeResult:
		inner := e.freshVar("Res")
		return fmt.Sprintf("(is_tuple(%s) andalso tuple_size(%s) =:= 2 andalso ((element(1, %s) =:= ok andalso (fun(%s) -> %s end)(element(2, %s))) orelse (element(1, %s) =:= err andalso (fun(%s) -> %s end)(element(2, %s)))))",
			v, v, v, inner, e.typeCheckExpr(inner, t.Elem, seen), v, v, inner, e.typeCheckExpr(inner, t.Err, seen), v)
	case ir.TypeTuple:
		checks := []string{fmt.Sprintf("is_tuple(%s)", v), fmt.Sprintf("tuple_size(%s) =:= %d", v, len(t.Elems))}
		for i, el := range t.Elems {
			checks = append(checks, e.typeCheckExpr(fmt.Sprintf("element(%d, %s)", i+1, v), el, seen))
		}
		return "(" + strings.Join(checks, " andalso ") + ")"
	case ir.TypeRecord:
		checks := []string{fmt.Sprintf("is_map(%s)", v), fmt.Sprintf("map_size(%s) =:= %d", v, len(t.Fields))}
		for _, f := range t.Fields {
			fv := e.freshVar(f.Name)
			checks = append(checks, fmt.Sprintf("(maps:is_key(%s, %s) andalso (fun(%s) -> %s end)(maps:get(%s, %s)))",
				otpAtom(f.Name), v, fv, e.typeCheckExpr(fv, f.Type, seen), otpAtom(f.Name), v))
		}
		return "(" + strings.Join(checks, " andalso ") + ")"
	case ir.TypeChoice:
		var branches []string
		for _, vr := range t.Variants {
			if len(vr.Fields) == 0 {
				branches = append(branches, fmt.Sprintf("(%s =:= %s)", v, otpAtom(vr.Name)))
			} else {
				sub := []string{
					fmt.Sprintf("is_tuple(%s)", v),
					fmt.Sprintf("tuple_size(%s) =:= %d", v, len(vr.Fields)+1),
					fmt.Sprintf("element(1, %s) =:= %s", v, otpAtom(vr.Name)),
				}
				for i, f := range vr.Fields {
					fv := e.freshVar(f.Name)
					sub = append(sub, fmt.Sprintf("(fun(%s) -> %s end)(element(%d, %s))", fv, e.typeCheckExpr(fv, f.Type, seen), i+2, v))
				}
				branches = append(branches, "("+strings.Join(sub, " andalso ")+")")
			}
		}
		if len(branches) == 0 {
			return "false"
		}
		return "(" + strings.Join(branches, " orelse ") + ")"
	case ir.TypeNamed:
		if seen[t.Name] {
			return "true"
		}
		if _, ok := e.types[t.Name]; ok {
			return fmt.Sprintf("valid_%s(%s)", sanitizeErlIdent(t.Name), v)
		}
		return "true"
	default:
		return "true"
	}
}

func pow10Int64(p uint8) int64 {
	r := int64(1)
	for range p {
		r *= 10
	}
	return r
}

func (e *emitter) emitFunc(out *strings.Builder, fn ir.FuncDecl) {
	e.vars = make(map[string]string, len(fn.Params))
	e.varTypes = make(map[string]*ir.Type, len(fn.Params))
	e.loopStack = nil
	e.earlyRet = false
	e.propCatch = false
	args := make([]string, len(fn.Params))
	for i, p := range fn.Params {
		args[i] = e.bind(p.Name)
		if p.Type != nil {
			e.varTypes[p.Name] = p.Type
		}
	}
	var body string
	if fn.Body == nil {
		body = "ok"
	} else {
		body = e.expr(fn.Body, true)
		if exprUsesComp(fn.Body) {
			body = "fari_comp_scope(fun() -> " + body + " end)"
		}
	}
	if e.propCatch {
		body = "try " + body + " catch throw:{fari_propagate, _PropErr} -> _PropErr end"
	}
	if e.earlyRet {
		body = "try " + body + " catch throw:{fari_return, _RetVal} -> _RetVal end"
	}
	fmt.Fprintf(out, "f_%s(%s) ->\n    %s.\n\n", fn.Name, strings.Join(args, ", "), body)
}

func (e *emitter) expr(ex *ir.Expr, tail bool) string {
	var pre []string
	res := e.emitExpr(ex, tail, &pre)
	return wrapPrelude(pre, res)
}

// operands emits expressions that are evaluated left to right. Code that one of
// them needs to run first goes into pre, ahead of the values before it, so
// those values are bound to variables there to keep their turn.
func (e *emitter) operands(pre *[]string, exprs ...*ir.Expr) []string {
	out := make([]string, len(exprs))
	for i, ex := range exprs {
		mark := len(*pre)
		out[i] = e.emitExpr(ex, false, pre)
		if len(*pre) == mark {
			continue
		}
		var earlier []string
		for j := range i {
			out[j] = e.pin(&earlier, out[j])
		}
		*pre = slices.Insert(*pre, mark, earlier...)
	}
	return out
}

// pin makes sure code is evaluated once, now, and returns what stands for its value.
func (e *emitter) pin(pre *[]string, code string) string {
	if isErlAtomic(code) {
		return code
	}
	v := e.freshVar("Arg")
	*pre = append(*pre, fmt.Sprintf("%s = %s", v, code))
	return v
}

// isErlAtomic reports whether code is a variable, a number or a plain atom.
func isErlAtomic(code string) bool {
	return code != "" && strings.IndexFunc(code, func(r rune) bool {
		return r != '_' && r != '@' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) == -1
}

func fieldValues(fields []ir.FieldInit) []*ir.Expr {
	out := make([]*ir.Expr, len(fields))
	for i, f := range fields {
		out[i] = f.Value
	}
	return out
}

// opOperands lists the operands of a data operation in evaluation order.
func opOperands(ex *ir.Expr) []*ir.Expr {
	var out []*ir.Expr
	if ex.Target != nil {
		out = append(out, ex.Target)
	}
	if ex.Value != nil {
		out = append(out, ex.Value)
	}
	return append(out, ex.Args...)
}

func (e *emitter) emitExpr(ex *ir.Expr, tail bool, pre *[]string) string {
	if ex == nil {
		return "ok"
	}
	val := func(sub *ir.Expr) string { return e.emitExpr(sub, false, pre) }
	switch ex.Kind {
	case ir.ExprConst:
		return e.constExpr(ex)
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if v, ok := e.vars[ex.Name]; ok {
			return v
		}
		return e.fail(ex.Span, "unbound variable %q", ex.Name)
	case ir.ExprDrop:
		return "ok"
	case ir.ExprLet:
		rhs := val(ex.Value)
		sc := newLocalScope(1)
		e.saveLocalShadow(sc, ex.Name)
		v := e.bind(ex.Name)
		if ex.Type != nil {
			e.varTypes[ex.Name] = ex.Type
		} else if vt := e.exprTypeOf(ex.Value); vt != nil {
			e.varTypes[ex.Name] = vt
		}
		*pre = append(*pre, fmt.Sprintf("%s = %s", v, rhs))
		if ex.Body == nil {
			e.restoreLocalShadows(sc)
			return "ok"
		}
		body := e.emitExpr(ex.Body, tail, pre)
		e.restoreLocalShadows(sc)
		return body
	case ir.ExprBlock:
		return e.blockExpr(ex, tail, pre)
	case ir.ExprIf:
		return e.ifExpr(ex.Cond, ex.Then, ex.Else, tail, pre)
	case ir.ExprMatch:
		scrut := ex.Target
		if scrut == nil {
			scrut = ex.Value
		}
		return e.matchExpr(scrut, ex.Arms, false, tail, pre)
	case ir.ExprReturn:
		if tail {
			return e.emitExpr(ex.Value, true, pre)
		}
		e.earlyRet = true
		return fmt.Sprintf("throw({fari_return, %s})", val(ex.Value))
	case ir.ExprTuple:
		return "{" + strings.Join(e.operands(pre, ex.Args...), ", ") + "}"
	case ir.ExprTupleIndex:
		return fmt.Sprintf("element(%d, %s)", ex.Index+1, val(ex.Target))
	case ir.ExprRecord:
		parts := e.operands(pre, fieldValues(ex.Fields)...)
		for i, f := range ex.Fields {
			parts[i] = fmt.Sprintf("%s => %s", otpAtom(f.Name), parts[i])
		}
		return "#{" + strings.Join(parts, ", ") + "}"
	case ir.ExprRecordUpdate:
		ops := e.operands(pre, append([]*ir.Expr{ex.Target}, fieldValues(ex.Fields)...)...)
		tgt, parts := ops[0], ops[1:]
		for i, f := range ex.Fields {
			parts[i] = fmt.Sprintf("%s := %s", otpAtom(f.Name), parts[i])
		}
		return fmt.Sprintf("(%s)#{%s}", tgt, strings.Join(parts, ", "))
	case ir.ExprField:
		return fmt.Sprintf("maps:get(%s, %s)", otpAtom(ex.Field), val(ex.Target))
	case ir.ExprChoice:
		if len(ex.Args) == 0 && len(ex.Fields) == 0 {
			return otpAtom(ex.Variant)
		}
		if len(ex.Fields) > 0 {
			fieldMap := make(map[string]string, len(ex.Fields))
			values := e.operands(pre, fieldValues(ex.Fields)...)
			parts := []string{otpAtom(ex.Variant)}
			ordered, found := e.choiceVariantFields(ex.TypeName, ex.Type, ex.Variant)
			// The tuple holds the fields as declared, but they are evaluated as written.
			reordered := false
			if found && len(ordered) == len(ex.Fields) {
				for i, f := range ex.Fields {
					reordered = reordered || ordered[i].Name != f.Name
				}
			}
			for i, f := range ex.Fields {
				if reordered {
					values[i] = e.pin(pre, values[i])
				}
				fieldMap[f.Name] = values[i]
			}
			if found && len(ordered) == len(ex.Fields) {
				for _, decl := range ordered {
					if v, ok := fieldMap[decl.Name]; ok {
						parts = append(parts, v)
					}
				}
			}
			if len(parts) == 1 {
				for _, f := range ex.Fields {
					parts = append(parts, fieldMap[f.Name])
				}
			}
			return "{" + strings.Join(parts, ", ") + "}"
		}
		parts := []string{otpAtom(ex.Variant)}
		parts = append(parts, e.operands(pre, ex.Args...)...)
		return "{" + strings.Join(parts, ", ") + "}"
	case ir.ExprOptionSome:
		return fmt.Sprintf("{some, %s}", val(ex.Value))
	case ir.ExprOptionNone:
		return "none"
	case ir.ExprOptionIsSome:
		return fmt.Sprintf("(case %s of {some, _} -> true; none -> false end)", val(ex.Target))
	case ir.ExprOptionUnwrapOr:
		// The fallback runs whether or not it is needed.
		ops := e.operands(pre, ex.Target, ex.Value)
		ov, fb := e.freshVar("OptV"), e.freshVar("OptFb")
		return fmt.Sprintf("(case {%s, %s} of {{some, %s}, _} -> %s; {none, %s} -> %s end)", ops[0], ops[1], ov, ov, fb, fb)
	case ir.ExprResultOk:
		return fmt.Sprintf("{ok, %s}", val(ex.Value))
	case ir.ExprResultErr:
		return fmt.Sprintf("{err, %s}", val(ex.Value))
	case ir.ExprPropagate:
		e.propCatch = true
		pv := e.freshVar("Prop")
		ep := e.freshVar("ErrP")
		return fmt.Sprintf("(case %s of {ok, %s} -> %s; {err, _} = %s -> throw({fari_propagate, %s}) end)", val(ex.Value), pv, pv, ep, ep)
	case ir.ExprJsonLit:
		return e.jsonLitExpr(ex, pre)
	case ir.ExprJsonOp:
		return e.jsonOpExpr(ex, pre)
	case ir.ExprUnary:
		return e.unaryExpr(ex, pre)
	case ir.ExprBinary:
		return e.binaryExpr(ex, pre)
	case ir.ExprCast:
		return e.castExpr(ex, pre)
	case ir.ExprFold:
		return e.foldExpr(ex, pre)
	case ir.ExprFoldContinue:
		return fmt.Sprintf("{continue, %s}", val(ex.Value))
	case ir.ExprFoldBreak:
		return fmt.Sprintf("{break, %s}", val(ex.Value))
	case ir.ExprRepeat:
		return e.repeatExpr(ex, pre)
	case ir.ExprBreak:
		v := "ok"
		if ex.Value != nil {
			v = val(ex.Value)
		}
		return e.emitBreak(ex.Label, v)
	case ir.ExprContinue:
		return e.emitContinue(ex.Label, ex.Args, pre)
	case ir.ExprSeqLit:
		return "[" + strings.Join(e.operands(pre, ex.Args...), ", ") + "]"
	case ir.ExprCollectionOp:
		return e.collectionOpExpr(ex, pre)
	case ir.ExprStringOp:
		return e.stringOpExpr(ex, pre)
	case ir.ExprBytesOp:
		return e.bytesOpExpr(ex, pre)
	case ir.ExprRegexOp:
		return e.fail(ex.Span, "regex op %q is unsupported on erlang_otp", ex.RegexOp)
	case ir.ExprTimeOp:
		return e.timeOpExpr(ex, pre)
	case ir.ExprCall:
		fn := e.funcs[ex.Name]
		if fn == nil {
			return e.fail(ex.Span, "call references undeclared function %q", ex.Name)
		}
		return fmt.Sprintf("f_%s(%s)", ex.Name, strings.Join(e.operands(pre, ex.Args...), ", "))
	case ir.ExprMakeClosure:
		return e.makeClosureExpr(ex, pre)
	case ir.ExprCallClosure:
		ops := e.operands(pre, append([]*ir.Expr{ex.Target}, ex.Args...)...)
		return fmt.Sprintf("(%s)(%s)", ops[0], strings.Join(ops[1:], ", "))
	case ir.ExprPerform:
		return e.performExpr(ex, pre)
	case ir.ExprCheckpoint:
		return e.checkpointExpr(ex, pre)
	case ir.ExprRestore:
		return e.restoreExpr(ex, pre)
	case ir.ExprReconcile:
		return e.reconcileExpr(ex, pre)
	case ir.ExprSpawn:
		if e.actors[ex.Actor] == nil {
			return e.fail(ex.Span, "spawn references undeclared actor %q", ex.Actor)
		}
		initOpt := "none"
		if ex.Init != nil {
			initOpt = fmt.Sprintf("{init_val, %s}", val(ex.Init))
		}
		return fmt.Sprintf("fari_spawn(%s, %s)", otpAtom(ex.Actor), initOpt)
	case ir.ExprSend:
		if ex.Target != nil && ex.Target.Type != nil {
			if rt := e.resolveType(ex.Target.Type); rt != nil && rt.Kind == ir.TypeChannel {
				return e.fail(ex.Span, "send over Channel is unsupported on erlang_otp")
			}
		}
		hOpt := "undefined"
		if ex.Name != "" {
			hOpt = otpAtom(ex.Name)
		}
		wrapRes := false
		errVal := "ok"
		if rt := e.resolveType(ex.Type); rt != nil && rt.Kind == ir.TypeResult {
			wrapRes = true
			errVal = e.makeErrorErl(rt.Err, "E-ACTOR-BACKPRESSURE", "send failed")
		}
		ops := e.operands(pre, ex.Target, ex.Value)
		return fmt.Sprintf("fari_send(%s, %s, %s, %t, %s)", ops[0], hOpt, ops[1], wrapRes, errVal)
	case ir.ExprAsk:
		hOpt := "undefined"
		if ex.Name != "" {
			hOpt = otpAtom(ex.Name)
		}
		wrapRes := false
		errVal := "ok"
		if rt := e.resolveType(ex.Type); rt != nil && rt.Kind == ir.TypeResult {
			wrapRes = true
			errVal = e.makeErrorErl(rt.Err, "E-ACTOR-BACKPRESSURE", "ask failed")
		}
		ops := e.operands(pre, ex.Target, ex.Value)
		return fmt.Sprintf("fari_ask(%s, %s, %s, %s, %t, %s)", ops[0], hOpt, ops[1], otpDeadlineArg(ex.TimeoutMS), wrapRes, errVal)
	case ir.ExprSelect:
		return e.selectExpr(ex, pre)
	case ir.ExprRace:
		return e.raceExpr(ex, pre)
	case ir.ExprJoin:
		return e.joinExpr(ex, pre)
	case ir.ExprQuorum:
		return e.quorumExpr(ex, pre)
	case ir.ExprDeadline:
		return e.deadlineExpr(ex, pre)
	case ir.ExprRetry:
		return e.retryExpr(ex, pre)
	case ir.ExprCompensate:
		return e.compensateExpr(ex, pre)
	case ir.ExprCancel:
		return fmt.Sprintf("fari_cancel(%s)", val(ex.Target))
	default:
		return e.fail(ex.Span, "unsupported expression kind %q", ex.Kind)
	}
}

func maxUint64(v, def uint64) uint64 {
	if v == 0 {
		return def
	}
	return v
}

func (e *emitter) constExpr(ex *ir.Expr) string {
	switch ex.ConstKind {
	case ir.ConstUnit:
		return "ok"
	case ir.ConstBool:
		return strconv.FormatBool(ex.BoolVal)
	case ir.ConstInt:
		return strconv.FormatInt(ex.IntVal, 10)
	case ir.ConstUInt:
		return strconv.FormatUint(ex.UintVal, 10)
	case ir.ConstFixed:
		scale := ex.Scale
		if rt := e.resolveType(ex.Type); rt != nil && rt.Kind == ir.TypeFixed {
			scale = rt.Scale
		}
		return fmt.Sprintf("{fixed, %d, %d}", ex.IntVal, scale)
	case ir.ConstTimestamp, ir.ConstDuration:
		return strconv.FormatInt(ex.IntVal, 10)
	case ir.ConstString:
		return otpBinary(ex.StrVal)
	case ir.ConstBytes:
		return otpRawBytes(ex.BytesVal)
	case ir.ConstFloat64:
		return e.fail(ex.Span, "Float64 constant is unsupported on erlang_otp")
	default:
		return e.fail(ex.Span, "unsupported constant kind %q", ex.ConstKind)
	}
}

func otpBinary(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return r < 32 || r > 126 }) == -1 {
		return "<<" + strconv.Quote(s) + ">>"
	}
	b := make([]string, len(s))
	for i := range len(s) {
		b[i] = strconv.Itoa(int(s[i]))
	}
	return "<<" + strings.Join(b, ",") + ">>"
}

func otpRawBytes(raw []byte) string {
	if len(raw) == 0 {
		return "<<>>"
	}
	b := make([]string, len(raw))
	for i, c := range raw {
		b[i] = strconv.Itoa(int(c))
	}
	return "<<" + strings.Join(b, ",") + ">>"
}

func (e *emitter) unaryExpr(ex *ir.Expr, pre *[]string) string {
	arg := ex.Value
	if arg == nil && len(ex.Args) > 0 {
		arg = ex.Args[0]
	}
	v := e.emitExpr(arg, false, pre)
	argT := e.resolveType(e.exprTypeOf(arg))
	if argT == nil {
		argT = e.resolveType(ex.Type)
	}
	pol := string(ex.Overflow)
	if pol == "" {
		pol = string(ir.OverflowChecked)
	}
	switch ex.UnaryOp {
	case ir.OpNot:
		return fmt.Sprintf("(not %s)", v)
	case ir.OpNeg:
		if argT != nil && argT.Kind == ir.TypeFixed {
			return fmt.Sprintf("fari_fixed_neg(%d, %s, %s, 0)", argT.Precision, otpAtom(pol), v)
		}
		if minV, maxV, ok := intRangeForType(argT); ok {
			return fmt.Sprintf("fari_int_neg(%s, %s, %s, %s)", minV, maxV, otpAtom(pol), v)
		}
		return fmt.Sprintf("(-(%s))", v)
	case ir.OpAbs:
		if argT != nil && argT.Kind == ir.TypeFixed {
			return fmt.Sprintf("fari_fixed_abs(%d, %s, %s, 0)", argT.Precision, otpAtom(pol), v)
		}
		if minV, maxV, ok := intRangeForType(argT); ok {
			return fmt.Sprintf("fari_int_abs(%s, %s, %s, %s)", minV, maxV, otpAtom(pol), v)
		}
		return fmt.Sprintf("abs(%s)", v)
	case ir.OpBitNot:
		if _, signed, ok := intBitsForType(argT); ok && !signed {
			if _, maxV, okR := intRangeForType(argT); okR {
				return fmt.Sprintf("((bnot (%s)) band %s)", v, maxV)
			}
		}
		return fmt.Sprintf("(bnot (%s))", v)
	case ir.OpFloatIsNaN, ir.OpFloatIsInf:
		return e.fail(ex.Span, "unary op %q is unsupported on erlang_otp", ex.UnaryOp)
	default:
		return e.fail(ex.Span, "unsupported unary op %q", ex.UnaryOp)
	}
}

func (e *emitter) binaryExpr(ex *ir.Expr, pre *[]string) string {
	// Short-circuit logical ops: right side must not run when left short-circuits.
	if ex.BinOp == ir.OpAnd {
		if len(e.assignedOuterVarsExpr(ex.Right, nil)) > 0 {
			return e.ifExpr(ex.Left, ex.Right, ir.EBool(false, ex.Span), false, pre)
		}
		l := e.emitExpr(ex.Left, false, pre)
		r := e.expr(ex.Right, false)
		return fmt.Sprintf("(%s andalso %s)", l, r)
	}
	if ex.BinOp == ir.OpOr {
		if len(e.assignedOuterVarsExpr(ex.Right, nil)) > 0 {
			return e.ifExpr(ex.Left, ir.EBool(true, ex.Span), ex.Right, false, pre)
		}
		l := e.emitExpr(ex.Left, false, pre)
		r := e.expr(ex.Right, false)
		return fmt.Sprintf("(%s orelse %s)", l, r)
	}
	ops := e.operands(pre, ex.Left, ex.Right)
	l, r := ops[0], ops[1]
	lt := e.resolveType(e.exprTypeOf(ex.Left))
	pol := string(ex.Overflow)
	if pol == "" {
		pol = string(ir.OverflowChecked)
	}
	if lt != nil && lt.Kind == ir.TypeFixed {
		rnd := string(ex.Rounding)
		if rnd == "" {
			rnd = string(lt.Rounding)
		}
		if rnd == "" {
			rnd = string(ir.RoundHalfEven)
		}
		switch ex.BinOp {
		case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod:
			erlOp := map[ir.BinOp]string{ir.OpAdd: "add", ir.OpSub: "sub", ir.OpMul: "mul", ir.OpDiv: "'div'", ir.OpMod: "'rem'"}[ex.BinOp]
			return fmt.Sprintf("fari_fixed_binop(%s, %d, %d, %s, %s, %s, %s)", erlOp, lt.Scale, lt.Precision, otpAtom(rnd), otpAtom(pol), l, r)
		case ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe:
			cmpOp := map[ir.BinOp]string{ir.OpLt: "<", ir.OpLe: "=<", ir.OpGt: ">", ir.OpGe: ">="}[ex.BinOp]
			return fmt.Sprintf("(fari_fixed_cmp(%s, %s) %s 0)", l, r, cmpOp)
		}
	}
	switch ex.BinOp {
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod:
		if minV, maxV, ok := intRangeForType(lt); ok {
			erlOp := map[ir.BinOp]string{ir.OpAdd: "add", ir.OpSub: "sub", ir.OpMul: "mul", ir.OpDiv: "'div'", ir.OpMod: "'rem'"}[ex.BinOp]
			return fmt.Sprintf("fari_int_binop(%s, %s, %s, %s, %s, %s)", erlOp, minV, maxV, otpAtom(pol), l, r)
		}
	case ir.OpShl, ir.OpShr:
		if bits, signed, ok := intBitsForType(lt); ok {
			erlOp := "'bsl'"
			if ex.BinOp == ir.OpShr {
				erlOp = "'bsr'"
			}
			return fmt.Sprintf("fari_int_shift(%s, %d, %t, {%s, %s})", erlOp, bits, signed, l, r)
		}
	}
	opMap := map[ir.BinOp]string{
		ir.OpAdd:    "+",
		ir.OpSub:    "-",
		ir.OpMul:    "*",
		ir.OpDiv:    "div",
		ir.OpMod:    "rem",
		ir.OpEq:     "=:=",
		ir.OpNe:     "=/=",
		ir.OpLt:     "<",
		ir.OpLe:     "=<",
		ir.OpGt:     ">",
		ir.OpGe:     ">=",
		ir.OpAnd:    "andalso",
		ir.OpOr:     "orelse",
		ir.OpBitAnd: "band",
		ir.OpBitOr:  "bor",
		ir.OpBitXor: "bxor",
		ir.OpShl:    "bsl",
		ir.OpShr:    "bsr",
	}
	op := opMap[ex.BinOp]
	if op == "" {
		return e.fail(ex.Span, "unsupported binary op %q", ex.BinOp)
	}
	return fmt.Sprintf("(%s %s %s)", l, op, r)
}

func (e *emitter) makeClosureExpr(ex *ir.Expr, pre *[]string) string {
	outer := maps.Clone(e.vars)
	outerT := maps.Clone(e.varTypes)
	savedLoops := e.loopStack
	savedEarly := e.earlyRet
	savedProp := e.propCatch

	captured := make([]*ir.Expr, len(ex.Captures))
	for i, c := range ex.Captures {
		captured[i] = c.Value
	}
	capVals := e.operands(pre, captured...)

	e.loopStack = nil
	e.earlyRet = false
	e.propCatch = false

	var capLets []string
	for i, c := range ex.Captures {
		cv := e.bind(c.Name)
		if c.Type != nil {
			e.varTypes[c.Name] = c.Type
		} else if ct := e.exprTypeOf(c.Value); ct != nil {
			e.varTypes[c.Name] = ct
		}
		capLets = append(capLets, fmt.Sprintf("%s = %s", cv, capVals[i]))
	}
	params := make([]string, len(ex.Params))
	for i, p := range ex.Params {
		params[i] = e.bind(p.Name)
		if p.Type != nil {
			e.varTypes[p.Name] = p.Type
		}
	}
	body := e.expr(ex.Body, true)
	if exprUsesComp(ex.Body) {
		body = "fari_comp_scope(fun() -> " + body + " end)"
	}
	if e.propCatch {
		pErr := e.freshVar("ClPropErr")
		body = fmt.Sprintf("try %s catch throw:{fari_propagate, %s} -> %s end", body, pErr, pErr)
	}
	if e.earlyRet {
		rVal := e.freshVar("ClRetVal")
		body = fmt.Sprintf("try %s catch throw:{fari_return, %s} -> %s end", body, rVal, rVal)
	}

	e.vars = outer
	e.varTypes = outerT
	e.loopStack = savedLoops
	e.earlyRet = savedEarly
	e.propCatch = savedProp

	if len(capLets) > 0 {
		*pre = append(*pre, capLets...)
	}
	return fmt.Sprintf("fun(%s) -> %s end", strings.Join(params, ", "), body)
}

func (e *emitter) collectionOpExpr(ex *ir.Expr, pre *[]string) string {
	target := ""
	exprs := ex.Args
	if ex.Target != nil {
		exprs = append([]*ir.Expr{ex.Target}, exprs...)
	}
	callable := cmp.Or(ex.KeyFn, ex.Closure)
	if callable != nil {
		exprs = append(slices.Clone(exprs), callable)
	}
	args := e.operands(pre, exprs...)
	fn := ""
	if callable != nil {
		fn, args = args[len(args)-1], args[:len(args)-1]
	}
	if ex.Target != nil {
		target, args = args[0], args[1:]
	}
	switch ex.CollOp {
	case ir.CollSeqMap, ir.CollSeqFilter, ir.CollSeqPartition, ir.CollMapHas, ir.CollMapGet, ir.CollMapDelete, ir.CollSetHas, ir.CollSetAdd, ir.CollSetRemove:
		// The Erlang function for these takes the collection last.
		if len(args) == 0 || !isErlAtomic(args[0]) {
			target = e.pin(pre, target)
		}
	}
	switch ex.CollOp {
	case ir.CollSeqLen, ir.CollSetLen, ir.CollQueueLen:
		return fmt.Sprintf("length(%s)", target)
	case ir.CollSeqGet:
		return fmt.Sprintf("fari_seq_get(%s, %s)", target, args[0])
	case ir.CollSeqAppend:
		return e.wrapCollOp(ex, fmt.Sprintf("(%s ++ [%s])", target, args[0]), "length", "seq_append")
	case ir.CollSeqConcat:
		return e.wrapCollOp(ex, fmt.Sprintf("(%s ++ %s)", target, args[0]), "length", "seq_concat")
	case ir.CollSeqReverse:
		return fmt.Sprintf("lists:reverse(%s)", target)
	case ir.CollSeqMap:
		fn := e.collCallable(ex, fn)
		return fmt.Sprintf("lists:map(%s, %s)", fn, target)
	case ir.CollSeqFilter:
		fn := e.collCallable(ex, fn)
		return fmt.Sprintf("lists:filter(%s, %s)", fn, target)
	case ir.CollSeqPartition:
		fn := e.collCallable(ex, fn)
		return fmt.Sprintf("lists:partition(%s, %s)", fn, target)
	case ir.CollSeqZip:
		return fmt.Sprintf("fari_seq_zip(%s, %s)", target, args[0])
	case ir.CollSeqSort:
		desc := ex.SortOrder == ir.OrderDesc
		if ex.KeyFn != nil {
			return fmt.Sprintf("fari_seq_sort_key(%s, %s, %t)", target, fn, desc)
		}
		if ex.Closure != nil {
			return fmt.Sprintf("fari_seq_sort_fn(%s, %s, %t)", target, fn, desc)
		}
		if ex.Name != "" {
			fn := e.funcs[ex.Name]
			if fn == nil {
				return e.fail(ex.Span, "seq_sort references undeclared function %q", ex.Name)
			}
			if len(fn.Params) == 2 {
				return fmt.Sprintf("fari_seq_sort_cmp(%s, fun f_%s/2, %t)", target, ex.Name, desc)
			}
			if len(fn.Params) == 1 {
				return fmt.Sprintf("fari_seq_sort_key(%s, fun f_%s/1, %t)", target, ex.Name, desc)
			}
			return e.fail(ex.Span, "seq_sort function %q must take 1 or 2 args, got %d", ex.Name, len(fn.Params))
		}
		return fmt.Sprintf("fari_seq_sort(%s, %t)", target, desc)
	case ir.CollSeqDistinct:
		return fmt.Sprintf("fari_distinct(%s)", target)
	case ir.CollSeqSlice:
		minL, maxL, isRes := e.collBounds(ex)
		errVal := e.resultErrErl(ex.Type, "E-BOUNDS", "seq_slice bounds violation")
		return fmt.Sprintf("fari_seq_slice(%s, %s, %s, %d, %d, %t, %s)", target, args[0], args[1], minL, maxL, isRes, errVal)
	case ir.CollMapNew:
		return "#{}"
	case ir.CollMapLen:
		return fmt.Sprintf("map_size(%s)", target)
	case ir.CollMapHas:
		return fmt.Sprintf("maps:is_key(%s, %s)", args[0], target)
	case ir.CollMapGet:
		mv := e.freshVar("MV")
		return fmt.Sprintf("(case maps:find(%s, %s) of {ok, %s} -> {some, %s}; error -> none end)", args[0], target, mv, mv)
	case ir.CollMapPut:
		return e.wrapCollOp(ex, fmt.Sprintf("(%s)#{%s => %s}", target, args[0], args[1]), "map_size", "map_put")
	case ir.CollMapDelete:
		return fmt.Sprintf("maps:remove(%s, %s)", args[0], target)
	case ir.CollMapKeys:
		return fmt.Sprintf("lists:sort(maps:keys(%s))", target)
	case ir.CollMapEntries:
		return fmt.Sprintf("lists:sort(maps:to_list(%s))", target)
	case ir.CollSetNew:
		return "[]"
	case ir.CollSetHas:
		return fmt.Sprintf("ordsets:is_element(%s, %s)", args[0], target)
	case ir.CollSetAdd:
		return e.wrapCollOp(ex, fmt.Sprintf("ordsets:add_element(%s, %s)", args[0], target), "length", "set_add")
	case ir.CollSetRemove:
		return fmt.Sprintf("ordsets:del_element(%s, %s)", args[0], target)
	case ir.CollSetUnion:
		return e.wrapCollOp(ex, fmt.Sprintf("ordsets:union(%s, %s)", target, args[0]), "length", "set_union")
	case ir.CollSetIntersect:
		return e.wrapCollOp(ex, fmt.Sprintf("ordsets:intersection(%s, %s)", target, args[0]), "length", "set_intersect")
	case ir.CollSetDiff:
		return e.wrapCollOp(ex, fmt.Sprintf("ordsets:subtract(%s, %s)", target, args[0]), "length", "set_diff")
	case ir.CollSetItems:
		return fmt.Sprintf("ordsets:to_list(%s)", target)
	case ir.CollQueueNew:
		return "[]"
	case ir.CollQueuePush:
		return e.wrapCollOp(ex, fmt.Sprintf("(%s ++ [%s])", target, args[0]), "length", "queue_push")
	case ir.CollQueuePop:
		qh := e.freshVar("QH")
		qt := e.freshVar("QT")
		return e.popShapeExpr(target, func(cVar string) string {
			return fmt.Sprintf("(case %s of [] -> none; [%s | %s] -> {some, {%s, %s}} end)", cVar, qh, qt, qh, qt)
		}, e.resolveType(ex.Type))
	case ir.CollQueuePeek:
		qh := e.freshVar("QPeek")
		return fmt.Sprintf("(case %s of [] -> none; [%s | _] -> {some, %s} end)", target, qh, qh)
	case ir.CollPQueueNew:
		order := "asc"
		hasPrio := false
		if rt := e.resolveType(ex.Type); rt != nil && rt.Kind == ir.TypePQueue {
			if rt.Order == ir.OrderDesc {
				order = "desc"
			}
			hasPrio = rt.Priority != nil
		}
		return fmt.Sprintf("#{items => [], order => %s, has_prio => %t, next_seq => 0}", order, hasPrio)
	case ir.CollPQueueLen:
		return fmt.Sprintf("length(maps:get(items, %s))", target)
	case ir.CollPQueuePush:
		pushCall := fmt.Sprintf("fari_pqueue_push(%s, %s)", target, args[0])
		if len(args) >= 2 {
			pushCall = fmt.Sprintf("fari_pqueue_push(%s, %s, %s)", target, args[0], args[1])
		}
		return e.wrapCollOp(ex, pushCall, "pqueue_len", "pqueue_push")
	case ir.CollPQueuePop:
		outRT := e.resolveType(ex.Type)
		wantPair := e.pqPopWantsPair(e.resolveType(e.exprTypeOf(ex.Target)), outRT)
		return e.popShapeExpr(target, func(cVar string) string {
			return fmt.Sprintf("fari_pqueue_pop(%s, %t)", cVar, wantPair)
		}, outRT)
	case ir.CollPQueuePeek:
		outRT := e.resolveType(ex.Type)
		wantPair := outRT != nil && outRT.Kind == ir.TypeOption && e.isPQueuePair(e.resolveType(e.exprTypeOf(ex.Target)), outRT.Elem)
		return fmt.Sprintf("fari_pqueue_peek(%s, %t)", target, wantPair)
	case ir.CollArenaNew:
		capN := ex.Capacity
		if capN == 0 && ex.Type != nil {
			capN = ex.Type.Max
		}
		return fmt.Sprintf("#{next => 1, cap => %d, entries => #{}}", capN)
	case ir.CollArenaLen:
		return fmt.Sprintf("map_size(maps:get(entries, %s))", target)
	case ir.CollArenaAlloc:
		return e.arenaAllocShapeExpr(target, args[0], e.resolveType(ex.Type))
	case ir.CollArenaGet:
		return fmt.Sprintf("fari_arena_get(%s, %s)", target, args[0])
	case ir.CollArenaSet:
		outRT := e.resolveType(ex.Type)
		isRes := outRT != nil && outRT.Kind == ir.TypeResult
		errVal := e.resultErrErl(ex.Type, "E-BOUNDS", "arena_set index out of bounds")
		return fmt.Sprintf("fari_arena_set(%s, %s, %s, %s, %t)", target, args[0], args[1], errVal, isRes)
	default:
		return e.fail(ex.Span, "unsupported collection op %s", ex.CollOp)
	}
}

// isPQueuePair reports whether t is an item of queue together with its
// priority, not an item that happens to be a pair.
func (e *emitter) isPQueuePair(queue, t *ir.Type) bool {
	rt := e.resolveType(t)
	return queue != nil && queue.Priority != nil && rt != nil && rt.Kind == ir.TypeTuple && len(rt.Elems) == 2 &&
		e.typesEqual(rt.Elems[0], queue.Elem) && e.typesEqual(rt.Elems[1], queue.Priority)
}

func (e *emitter) pqPopWantsPair(queue, outRT *ir.Type) bool {
	if outRT == nil {
		return false
	}
	if outRT.Kind == ir.TypeTuple && len(outRT.Elems) == 2 {
		opt := e.resolveType(outRT.Elems[0])
		return opt != nil && opt.Kind == ir.TypeOption && e.isPQueuePair(queue, opt.Elem)
	}
	if outRT.Kind != ir.TypeOption {
		return false
	}
	if e.isPQueuePair(queue, outRT.Elem) {
		return true
	}
	inner := e.resolveType(outRT.Elem)
	return inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 && e.isPQueuePair(queue, inner.Elems[0])
}

func (e *emitter) collBounds(ex *ir.Expr) (minL, maxL uint64, isRes bool) {
	outRT := e.resolveType(ex.Type)
	isRes = outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isRes {
		okRT = e.resolveType(outRT.Elem)
	}
	if okRT != nil {
		minL = okRT.Min
		maxL = okRT.Max
	}
	if ex.Capacity > 0 && (maxL == 0 || ex.Capacity < maxL) {
		maxL = ex.Capacity
	}
	return minL, maxL, isRes
}

func (e *emitter) wrapCollOp(ex *ir.Expr, valExpr, lenKind, opName string) string {
	minL, maxL, isRes := e.collBounds(ex)
	if !isRes && maxL == 0 && minL == 0 {
		return valExpr
	}
	cv := e.freshVar("CollV")
	lenExpr := fmt.Sprintf("length(%s)", cv)
	switch lenKind {
	case "map_size":
		lenExpr = fmt.Sprintf("map_size(%s)", cv)
	case "pqueue_len":
		lenExpr = fmt.Sprintf("length(maps:get(items, %s))", cv)
	}
	errVal := e.resultErrErl(ex.Type, "E-BOUNDS", opName+" capacity exceeded")
	return fmt.Sprintf("(begin %s = %s, fari_wrap_bounded(%s, %s, %d, %d, %t, %s, %s) end)",
		cv, valExpr, cv, lenExpr, minL, maxL, isRes, otpBinary(opName), errVal)
}

func (e *emitter) resolveType(t *ir.Type) *ir.Type {
	for i := 0; i < 16 && t != nil && t.Kind == ir.TypeNamed; i++ {
		td, ok := e.types[t.Name]
		if !ok || td == nil {
			break
		}
		t = td
	}
	return t
}

func (e *emitter) popShapeExpr(target string, popFn func(cVar string) string, outType *ir.Type) string {
	popC := e.freshVar("PopC")
	popItem := e.freshVar("PopItem")
	popNext := e.freshVar("PopNext")
	popExpr := popFn(popC)
	if outType != nil && outType.Kind == ir.TypeOption {
		if el := e.resolveType(outType.Elem); el != nil && el.Kind == ir.TypeTuple && len(el.Elems) == 2 {
			if second := e.resolveType(el.Elems[1]); second != nil && (second.Kind == ir.TypeQueue || second.Kind == ir.TypePQueue) {
				return fmt.Sprintf("begin %s = %s, %s end", popC, target, popExpr)
			}
		}
		return fmt.Sprintf("begin %s = %s, case %s of none -> none; {some, {%s, _}} -> {some, %s} end end", popC, target, popExpr, popItem, popItem)
	}
	return fmt.Sprintf("begin %s = %s, case %s of none -> {none, %s}; {some, {%s, %s}} -> {{some, %s}, %s} end end",
		popC, target, popExpr, popC, popItem, popNext, popItem, popNext)
}

func (e *emitter) arenaAllocShapeExpr(target, nodeExpr string, outType *ir.Type) string {
	allocA := e.freshVar("AllocA")
	nextA := e.freshVar("NextA")
	refV := e.freshVar("Ref")
	errV := e.freshVar("Err")
	var errT *ir.Type
	if outType != nil {
		if outType.Kind == ir.TypeTuple && len(outType.Elems) == 2 {
			if r := e.resolveType(outType.Elems[1]); r != nil && r.Kind == ir.TypeResult {
				errT = r.Err
			}
		} else if outType.Kind == ir.TypeResult {
			errT = outType.Err
		}
	}
	errErl := e.makeErrorErl(errT, "E-BOUNDS", "arena capacity exceeded")
	if outType != nil {
		if outType.Kind == ir.TypeResult && outType.Elem != nil && outType.Elem.Kind == ir.TypeTuple && len(outType.Elem.Elems) == 2 {
			return fmt.Sprintf("fari_arena_alloc(%s, %s, %s)", target, nodeExpr, errErl)
		}
		if outType.Kind == ir.TypeTuple && len(outType.Elems) == 2 {
			return fmt.Sprintf("begin %s = %s, case fari_arena_alloc(%s, %s, %s) of {ok, {%s, %s}} -> {%s, {ok, %s}}; {err, _} = %s -> {%s, %s} end end",
				allocA, target, allocA, nodeExpr, errErl, nextA, refV, nextA, refV, errV, allocA, errV)
		}
	}
	return fmt.Sprintf("case fari_arena_alloc(%s, %s, %s) of {ok, {_, %s}} -> {ok, %s}; {err, _} = %s -> %s end", target, nodeExpr, errErl, refV, refV, errV, errV)
}

func (e *emitter) collCallable(ex *ir.Expr, closure string) string {
	if closure != "" {
		return closure
	}
	if ex.Name != "" {
		if e.funcs[ex.Name] == nil {
			return e.fail(ex.Span, "collection op %s references undeclared function %q", ex.CollOp, ex.Name)
		}
		return fmt.Sprintf("fun f_%s/1", ex.Name)
	}
	return e.fail(ex.Span, "collection op %s requires closure or function name", ex.CollOp)
}

func (e *emitter) wrapStrBytesOp(ex *ir.Expr, valExpr, opName string) string {
	minL, maxL, isRes := e.collBounds(ex)
	if !isRes && maxL == 0 && minL == 0 {
		return valExpr
	}
	bv := e.freshVar("BinV")
	errVal := e.resultErrErl(ex.Type, "E-BOUNDS", opName+" length out of bounds")
	return fmt.Sprintf("(begin %s = %s, fari_wrap_bounded(%s, byte_size(%s), %d, %d, %t, %s, %s) end)",
		bv, valExpr, bv, bv, minL, maxL, isRes, otpBinary(opName), errVal)
}

func (e *emitter) stringOpExpr(ex *ir.Expr, pre *[]string) string {
	ops := e.operands(pre, opOperands(ex)...)
	minL, maxL, isRes := e.collBounds(ex)
	switch ex.StringOp {
	case ir.StrByteLen:
		return fmt.Sprintf("byte_size(%s)", ops[0])
	case ir.StrScalarLen:
		return fmt.Sprintf("length(unicode:characters_to_list(%s, utf8))", ops[0])
	case ir.StrByteAt:
		return fmt.Sprintf("fari_byte_at(%s, %s)", ops[0], ops[1])
	case ir.StrScalarAt:
		return fmt.Sprintf("fari_scalar_at(%s, %s)", ops[0], ops[1])
	case ir.StrByteSlice:
		errVal := e.resultErrErl(ex.Type, "E-BOUNDS", "byte_slice bounds violation")
		return fmt.Sprintf("fari_str_byte_slice(%s, %s, %s, %d, %d, %t, %s)", ops[0], ops[1], ops[2], minL, maxL, isRes, errVal)
	case ir.StrScalarSlice:
		errVal := e.resultErrErl(ex.Type, "E-BOUNDS", "scalar_slice bounds violation")
		return fmt.Sprintf("fari_str_scalar_slice(%s, %s, %s, %d, %d, %t, %s)", ops[0], ops[1], ops[2], minL, maxL, isRes, errVal)
	case ir.StrContains:
		return fmt.Sprintf("fari_str_contains(%s, %s)", ops[0], ops[1])
	case ir.StrStartsWith:
		return fmt.Sprintf("fari_starts_with(%s, %s)", ops[0], ops[1])
	case ir.StrEndsWith:
		return fmt.Sprintf("fari_ends_with(%s, %s)", ops[0], ops[1])
	case ir.StrTrim:
		return e.wrapStrBytesOp(ex, fmt.Sprintf("fari_str_trim(%s)", ops[0]), "trim")
	case ir.StrSplit:
		var elemMin, elemMax uint64
		outRT := e.resolveType(ex.Type)
		okRT := outRT
		if isRes && outRT != nil {
			okRT = e.resolveType(outRT.Elem)
		}
		if okRT != nil && okRT.Kind == ir.TypeSeq {
			if el := e.resolveType(okRT.Elem); el != nil && el.Kind == ir.TypeUtf8 {
				elemMin = el.Min
				elemMax = el.Max
			}
		}
		errVal := e.resultErrErl(ex.Type, "E-BOUNDS", "split bounds violation")
		return fmt.Sprintf("fari_str_split_bounded(%s, %s, %d, %d, %d, %d, %t, %s)", ops[0], ops[1], minL, maxL, elemMin, elemMax, isRes, errVal)
	case ir.StrJoin:
		if !isErlAtomic(ops[1]) {
			ops[0] = e.pin(pre, ops[0])
		}
		return e.wrapStrBytesOp(ex, fmt.Sprintf("iolist_to_binary(lists:join(%s, %s))", ops[1], ops[0]), "join")
	case ir.StrConcat:
		return e.wrapStrBytesOp(ex, fmt.Sprintf("<<(%s)/binary, (%s)/binary>>", ops[0], ops[1]), "concat")
	case ir.StrEq:
		return fmt.Sprintf("(%s =:= %s)", ops[0], ops[1])
	case ir.StrToBytes:
		return ops[0]
	case ir.StrFromBytes:
		errVal := e.resultErrErl(ex.Type, "E-INVALID-UTF8", "invalid UTF-8 bytes")
		return fmt.Sprintf("fari_str_from_bytes(%s, %d, %d, %t, %s)", ops[0], minL, maxL, isRes, errVal)
	default:
		return e.fail(ex.Span, "unsupported string op %s", ex.StringOp)
	}
}

func (e *emitter) bytesOpExpr(ex *ir.Expr, pre *[]string) string {
	ops := e.operands(pre, opOperands(ex)...)
	minL, maxL, isRes := e.collBounds(ex)
	switch ex.BytesOp {
	case ir.BytesLen:
		return fmt.Sprintf("byte_size(%s)", ops[0])
	case ir.BytesAt:
		return fmt.Sprintf("fari_byte_at(%s, %s)", ops[0], ops[1])
	case ir.BytesSlice:
		errVal := e.resultErrErl(ex.Type, "E-BOUNDS", "bytes_slice bounds violation")
		return fmt.Sprintf("fari_bytes_slice(%s, %s, %s, %d, %d, %t, %s)", ops[0], ops[1], ops[2], minL, maxL, isRes, errVal)
	case ir.BytesConcat:
		return e.wrapStrBytesOp(ex, fmt.Sprintf("<<(%s)/binary, (%s)/binary>>", ops[0], ops[1]), "bytes_concat")
	case ir.BytesEq:
		return fmt.Sprintf("(%s =:= %s)", ops[0], ops[1])
	case ir.BytesHexEncode:
		return e.wrapStrBytesOp(ex, fmt.Sprintf("binary:encode_hex(%s, lowercase)", ops[0]), "hex_encode")
	case ir.BytesHexDecode:
		errVal := e.resultErrErl(ex.Type, "E-INVALID-INPUT", "invalid hex string")
		return fmt.Sprintf("fari_bytes_hex_decode(%s, %d, %d, %t, %s)", ops[0], minL, maxL, isRes, errVal)
	default:
		return e.fail(ex.Span, "unsupported bytes op %s", ex.BytesOp)
	}
}

func (e *emitter) firstOperandExpr(ex *ir.Expr) *ir.Expr {
	if ex.Target != nil {
		return ex.Target
	}
	if ex.Value != nil {
		return ex.Value
	}
	if len(ex.Args) > 0 {
		return ex.Args[0]
	}
	return nil
}

func (e *emitter) timeOpExpr(ex *ir.Expr, pre *[]string) string {
	ops := e.operands(pre, opOperands(ex)...)
	minV, maxV, _ := intRangeForType(ir.TInt64())
	arith := func(op string) string {
		return fmt.Sprintf("fari_int_binop(%s, %s, %s, checked, %s, %s)", op, minV, maxV, ops[0], ops[1])
	}
	switch ex.TimeOp {
	case ir.TimeAdd, ir.DurationAdd:
		return arith("add")
	case ir.TimeSub, ir.TimeDiff, ir.DurationSub:
		return arith("sub")
	case ir.DurationMul:
		return arith("mul")
	case ir.DurationDiv:
		return arith("'div'")
	case ir.TimeCompare:
		return fmt.Sprintf("fari_compare(%s, %s)", ops[0], ops[1])
	case ir.TimeUnixMillis:
		srcT := e.resolveType(e.exprTypeOf(e.firstOperandExpr(ex)))
		fromU := ir.TimeMS
		if srcT != nil && srcT.Unit.Valid() {
			fromU = srcT.Unit
		}
		return fmt.Sprintf("fari_time_scale(%s, %s, ms)", ops[0], otpAtom(string(fromU)))
	case ir.TimeFromUnixMS:
		toU := ex.TimeUnit
		if toU == "" {
			if rt := e.resolveType(ex.Type); rt != nil && rt.Unit.Valid() {
				toU = rt.Unit
			}
		}
		if toU == "" {
			toU = ir.TimeMS
		}
		return fmt.Sprintf("fari_time_scale(%s, ms, %s)", ops[0], otpAtom(string(toU)))
	case ir.DurationToUnit:
		srcT := e.resolveType(e.exprTypeOf(e.firstOperandExpr(ex)))
		fromU := ir.TimeMS
		if srcT != nil && srcT.Unit.Valid() {
			fromU = srcT.Unit
		}
		toU := ex.TimeUnit
		if toU == "" {
			if rt := e.resolveType(ex.Type); rt != nil && rt.Unit.Valid() {
				toU = rt.Unit
			}
		}
		if toU == "" {
			toU = fromU
		}
		return fmt.Sprintf("fari_time_scale(%s, %s, %s)", ops[0], otpAtom(string(fromU)), otpAtom(string(toU)))
	case ir.DurationFromUnit:
		return ops[0]
	default:
		return e.fail(ex.Span, "unsupported time op %s", ex.TimeOp)
	}
}

func (e *emitter) jsonLitExpr(ex *ir.Expr, pre *[]string) string {
	rt := e.resolveType(ex.Type)
	isPresence := rt != nil && rt.Kind == ir.TypeJsonPresence
	switch ex.JsonKind {
	case ir.JsonMissing:
		return "missing"
	case ir.JsonNull:
		return "null"
	case ir.JsonBool, ir.JsonNumber, ir.JsonString:
		v := e.emitExpr(ex.Value, false, pre)
		if isPresence {
			if rt.Elem != nil && e.resolveType(rt.Elem) != nil && e.resolveType(rt.Elem).Kind == ir.TypeJsonValue {
				return fmt.Sprintf("{value, fari_to_json_term(%s)}", v)
			}
			return fmt.Sprintf("{value, %s}", v)
		}
		if ex.JsonKind == ir.JsonNumber {
			return fmt.Sprintf("fari_to_json_term(%s)", v)
		}
		return v
	case ir.JsonArray:
		parts := e.operands(pre, ex.Args...)
		for i, a := range ex.Args {
			ev := parts[i]
			if at := e.exprTypeOf(a); at != nil {
				parts[i] = fmt.Sprintf("fari_to_json_term(%s, %s)", ev, e.jsonTypeSpec(at, a.Span, false, map[string]bool{}))
			} else {
				parts[i] = fmt.Sprintf("fari_to_json_term(%s)", ev)
			}
		}
		arr := "[" + strings.Join(parts, ", ") + "]"
		if isPresence {
			if rt.Elem != nil && e.resolveType(rt.Elem) != nil && e.resolveType(rt.Elem).Kind != ir.TypeJsonValue {
				return fmt.Sprintf("{value, fari_json_decode_typed(%s, %s)}", arr, e.jsonTypeSpec(rt.Elem, ex.Span, true, map[string]bool{}))
			}
			return "{value, " + arr + "}"
		}
		return arr
	case ir.JsonObject:
		parts := e.operands(pre, fieldValues(ex.Fields)...)
		for i, f := range ex.Fields {
			ev := parts[i]
			if ft := e.exprTypeOf(f.Value); ft != nil {
				parts[i] = fmt.Sprintf("%s => fari_json_nullify_missing(fari_to_json_term(%s, %s))", otpBinary(f.Name), ev, e.jsonTypeSpec(ft, f.Span, false, map[string]bool{}))
			} else {
				parts[i] = fmt.Sprintf("%s => fari_json_nullify_missing(fari_to_json_term(%s))", otpBinary(f.Name), ev)
			}
		}
		obj := "#{" + strings.Join(parts, ", ") + "}"
		if isPresence {
			if rt.Elem != nil && e.resolveType(rt.Elem) != nil && e.resolveType(rt.Elem).Kind != ir.TypeJsonValue {
				return fmt.Sprintf("{value, fari_json_decode_typed(%s, %s)}", obj, e.jsonTypeSpec(rt.Elem, ex.Span, true, map[string]bool{}))
			}
			return "{value, " + obj + "}"
		}
		return obj
	default:
		return e.fail(ex.Span, "unsupported json literal kind %q", ex.JsonKind)
	}
}

func (e *emitter) jsonOpExpr(ex *ir.Expr, pre *[]string) string {
	in := ex.Target
	if in == nil {
		in = ex.Value
	}
	if in == nil && len(ex.Args) > 0 {
		in = ex.Args[0]
	}
	rt := e.resolveType(ex.Type)
	switch ex.JsonOp {
	case ir.JsonEncode:
		maxBytes := uint64(4096)
		if rt != nil && rt.Kind == ir.TypeResult {
			if okT := e.resolveType(rt.Elem); okT != nil && okT.Max > 0 {
				maxBytes = okT.Max
			}
		}
		if ex.Capacity > 0 && ex.Capacity < maxBytes {
			maxBytes = ex.Capacity
		}
		inT := e.exprTypeOf(in)
		inSpec := e.jsonTypeSpec(inT, ex.Span, false, map[string]bool{})
		errVal := e.resultErrErl(ex.Type, "E-JSON-INVALID", "json_encode failed")
		return fmt.Sprintf("fari_json_encode(%s, %d, %s, %s)", e.emitExpr(in, false, pre), maxBytes, errVal, inSpec)
	case ir.JsonDecode:
		var spec string
		if rt != nil && rt.Kind == ir.TypeResult && rt.Elem != nil {
			spec = e.jsonTypeSpec(rt.Elem, ex.Span, true, map[string]bool{})
		} else {
			spec = e.fail(ex.Span, "json_decode requires Result<T, E> output type")
		}
		errVal := e.resultErrErl(ex.Type, "E-JSON-INVALID", "json_decode failed")
		inT := e.resolveType(e.exprTypeOf(in))
		if inT != nil && inT.Kind == ir.TypeJsonValue {
			return fmt.Sprintf("fari_json_decode_value(%s, %s, %s)", e.emitExpr(in, false, pre), spec, errVal)
		}
		return fmt.Sprintf("fari_json_decode(%s, %s, %s)", e.emitExpr(in, false, pre), spec, errVal)
	case ir.JsonPresenceOf, ir.JsonGetField:
		if in == nil {
			return e.fail(ex.Span, "json op %s requires target JsonValue", ex.JsonOp)
		}
		var key *ir.Expr
		switch {
		case ex.Field != "":
		case ex.Target != nil && ex.Value != nil:
			key = ex.Value
		case ex.Target != nil && len(ex.Args) > 0:
			key = ex.Args[0]
		case ex.Target == nil && len(ex.Args) > 1:
			key = ex.Args[1]
		default:
			return e.fail(ex.Span, "json op %s requires field name", ex.JsonOp)
		}
		var targetExpr, keyExpr string
		if key == nil {
			targetExpr, keyExpr = e.emitExpr(in, false, pre), otpBinary(ex.Field)
		} else {
			ops := e.operands(pre, in, key)
			targetExpr, keyExpr = ops[0], ops[1]
		}
		outKind := "presence"
		fieldSpec := "any"
		if rt != nil {
			switch rt.Kind {
			case ir.TypeOption:
				outKind = "option"
				if rt.Elem != nil {
					fieldSpec = e.jsonTypeSpec(rt.Elem, ex.Span, true, map[string]bool{})
				}
			case ir.TypeJsonValue:
				outKind = "json_value"
			case ir.TypeJsonPresence:
				outKind = "presence"
				if rt.Elem != nil {
					if er := e.resolveType(rt.Elem); er == nil || er.Kind != ir.TypeJsonValue {
						fieldSpec = e.jsonTypeSpec(rt.Elem, ex.Span, true, map[string]bool{})
					}
				}
			}
		}
		if ex.JsonOp == ir.JsonPresenceOf && fieldSpec == "any" {
			return fmt.Sprintf("fari_json_presence(%s, %s, %s)", targetExpr, keyExpr, outKind)
		}
		return fmt.Sprintf("fari_json_get(%s, %s, %s, %s)", targetExpr, keyExpr, outKind, fieldSpec)
	default:
		return e.fail(ex.Span, "unsupported json op %s", ex.JsonOp)
	}
}
