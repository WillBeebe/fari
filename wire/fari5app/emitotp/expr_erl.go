package emitotp

import (
	"fmt"
	"maps"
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
		return fmt.Sprintf("(is_tuple(%s) andalso tuple_size(%s) =:= 3 andalso element(1, %s) =:= fixed)", v, v, v)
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
	case ir.TypePQueue, ir.TypeArena:
		return fmt.Sprintf("is_map(%s)", v)
	case ir.TypeRef:
		return fmt.Sprintf("(is_tuple(%s) andalso tuple_size(%s) =:= 2 andalso element(1, %s) =:= ref)", v, v, v)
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

func (e *emitter) emitFunc(out *strings.Builder, fn ir.FuncDecl) {
	e.vars = make(map[string]string, len(fn.Params))
	e.earlyRet = false
	e.propCatch = false
	args := make([]string, len(fn.Params))
	for i, p := range fn.Params {
		args[i] = e.bind(p.Name)
	}
	var body string
	if fn.Body == nil {
		body = "ok"
	} else {
		body = e.expr(fn.Body, true)
	}
	if e.propCatch {
		body = "try " + body + " catch throw:{fari_propagate, _PropErr} -> _PropErr end"
	}
	if e.earlyRet {
		body = "try " + body + " catch throw:{fari_return, _RetVal} -> _RetVal end"
	}
	fmt.Fprintf(out, "f_%s(%s) ->\n    %s.\n\n", fn.Name, strings.Join(args, ", "), body)
}

func (e *emitter) emitActors(out *strings.Builder) {
	if len(e.prog.Actors) == 0 && e.prog.StateMachine == nil {
		out.WriteString("init_app_state(_Opts) -> #{}.\n\n")
		out.WriteString("dispatch_app_turn(Event, State) ->\n    {#{status => <<\"ok\">>, effect => <<\"none\">>, payload => maps:get(payload, Event, ok), receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State}.\n\n")
		return
	}

	// Emit init_app_state/1 and per-actor init/handlers.
	var initClauses []string
	var handlerClauses []string
	var smFallback string

	for _, a := range e.prog.Actors {
		e.vars = make(map[string]string)
		initVal := "ok"
		if a.InitExpr != nil {
			initVal = e.expr(a.InitExpr, true)
		}
		aSan := sanitizeErlIdent(a.Name)
		fmt.Fprintf(out, "actor_%s_init() ->\n    %s.\n\n", aSan, initVal)
		initClauses = append(initClauses, fmt.Sprintf("init_app_state(#{actor := %s}) -> actor_%s_init()", otpAtom(a.Name), aSan))

		for _, h := range a.Handlers {
			e.vars = make(map[string]string)
			e.earlyRet = false
			e.propCatch = false
			stVar := e.bind("state")
			pName := h.ParamName
			if pName == "" {
				pName = "msg"
			}
			msgVar := e.bind(pName)
			hBody := "ok"
			if h.Body != nil {
				hBody = e.expr(h.Body, true)
			}
			if e.propCatch {
				hBody = "try " + hBody + " catch throw:{fari_propagate, _PropErr} -> _PropErr end"
			}
			if e.earlyRet {
				hBody = "try " + hBody + " catch throw:{fari_return, _RetVal} -> _RetVal end"
			}
			fmt.Fprintf(out, "actor_%s_handle_%s(%s, %s) ->\n    %s.\n\n", aSan, sanitizeErlIdent(h.Name), stVar, msgVar, hBody)
			msgAtom := h.MessageName
			if msgAtom == "" {
				msgAtom = h.Name
			}
			handlerClauses = append(handlerClauses, fmt.Sprintf(`        %s ->
            NextApp = actor_%s_handle_%s(maps:get(app_state, State), _HandlerArg),
            {#{status => <<"accepted">>, effect => <<"handle">>, reply => NextApp, app_state => NextApp, receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State#{app_state := NextApp}}`,
				otpAtom(msgAtom), aSan, sanitizeErlIdent(h.Name)))
		}
	}

	if e.prog.StateMachine != nil {
		sm := e.prog.StateMachine
		initClauses = append(initClauses, fmt.Sprintf("init_app_state(_Opts) -> f_%s()", sm.InitFn))
		stepFn := e.funcs[sm.StepFn]
		if stepFn != nil && len(stepFn.Params) >= 2 {
			smFallback = fmt.Sprintf(`            NextApp = f_%s(maps:get(app_state, State), maps:get(payload, Event, Event)),
            {#{status => <<"accepted">>, effect => <<"step">>, reply => NextApp, app_state => NextApp, receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State#{app_state := NextApp}}`, sm.StepFn)
		} else if stepFn != nil && len(stepFn.Params) == 1 {
			smFallback = fmt.Sprintf(`            NextApp = f_%s(maps:get(app_state, State)),
            {#{status => <<"accepted">>, effect => <<"step">>, reply => NextApp, app_state => NextApp, receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State#{app_state := NextApp}}`, sm.StepFn)
		}
	} else {
		initClauses = append(initClauses, fmt.Sprintf("init_app_state(_Opts) -> actor_%s_init()", sanitizeErlIdent(e.prog.Actors[0].Name)))
	}

	out.WriteString(strings.Join(initClauses, ";\n") + ".\n\n")
	if len(handlerClauses) == 0 && smFallback == "" {
		out.WriteString("dispatch_app_turn(Event, State) ->\n    {#{status => <<\"accepted\">>, effect => <<\"none\">>, payload => maps:get(payload, Event, ok), app_state => maps:get(app_state, State), receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State}.\n\n")
	} else if len(handlerClauses) == 0 {
		fmt.Fprintf(out, "dispatch_app_turn(Event, State) ->\n%s.\n\n", smFallback)
	} else {
		defaultBody := "            {#{status => <<\"accepted\">>, effect => <<\"none\">>, payload => _Payload, app_state => maps:get(app_state, State), receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State}"
		if smFallback != "" {
			defaultBody = smFallback
		}
		out.WriteString(`dispatch_app_turn(Event, State) ->
    _Payload = maps:get(payload, Event, ok),
    {_HandlerTag, _HandlerArg} = case maps:find(handler, Event) of
        {ok, _H} -> {_H, _Payload};
        error ->
            case maps:find(message, Event) of
                {ok, _M} -> {_M, _Payload};
                error ->
                    case _Payload of
                        {_TagAtom, _SingleArg} when is_atom(_TagAtom) -> {_TagAtom, _SingleArg};
                        _TagAtom when is_atom(_TagAtom) -> {_TagAtom, ok};
                        _ when is_tuple(_Payload), tuple_size(_Payload) >= 2 -> {element(1, _Payload), _Payload};
                        _ -> {undefined, _Payload}
                    end
            end
    end,
    case _HandlerTag of
`)
		out.WriteString(strings.Join(handlerClauses, ";\n") + ";\n")
		fmt.Fprintf(out, "        _ ->\n%s\n    end.\n\n", defaultBody)
	}
}

func (e *emitter) expr(ex *ir.Expr, tail bool) string {
	if ex == nil {
		return "ok"
	}
	val := func(sub *ir.Expr) string { return e.expr(sub, false) }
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
		outer := maps.Clone(e.vars)
		rhs := val(ex.Value)
		v := e.bind(ex.Name)
		if ex.Body == nil {
			return fmt.Sprintf("begin %s = %s, ok end", v, rhs)
		}
		body := e.expr(ex.Body, tail)
		e.vars = outer
		return fmt.Sprintf("begin %s = %s, %s end", v, rhs, body)
	case ir.ExprBlock:
		return e.blockExpr(ex, tail)
	case ir.ExprIf:
		cond := val(ex.Cond)
		thenS := e.expr(ex.Then, tail)
		elseS := "ok"
		if ex.Else != nil {
			elseS = e.expr(ex.Else, tail)
		}
		return fmt.Sprintf("case %s of true -> %s; false -> %s end", cond, thenS, elseS)
	case ir.ExprMatch:
		return e.matchExpr(ex, tail)
	case ir.ExprReturn:
		if tail {
			return e.expr(ex.Value, true)
		}
		e.earlyRet = true
		return fmt.Sprintf("throw({fari_return, %s})", val(ex.Value))
	case ir.ExprTuple:
		parts := make([]string, len(ex.Args))
		for i, a := range ex.Args {
			parts[i] = val(a)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case ir.ExprTupleIndex:
		return fmt.Sprintf("element(%d, %s)", ex.Index+1, val(ex.Target))
	case ir.ExprRecord:
		parts := make([]string, len(ex.Fields))
		for i, f := range ex.Fields {
			parts[i] = fmt.Sprintf("%s => %s", otpAtom(f.Name), val(f.Value))
		}
		return "#{" + strings.Join(parts, ", ") + "}"
	case ir.ExprRecordUpdate:
		parts := make([]string, len(ex.Fields))
		for i, f := range ex.Fields {
			parts[i] = fmt.Sprintf("%s := %s", otpAtom(f.Name), val(f.Value))
		}
		return fmt.Sprintf("(%s)#{%s}", val(ex.Target), strings.Join(parts, ", "))
	case ir.ExprField:
		return fmt.Sprintf("maps:get(%s, %s)", otpAtom(ex.Field), val(ex.Target))
	case ir.ExprChoice:
		if len(ex.Args) == 0 && len(ex.Fields) == 0 {
			return otpAtom(ex.Variant)
		}
		if len(ex.Fields) > 0 {
			parts := []string{otpAtom(ex.Variant)}
			for _, f := range ex.Fields {
				parts = append(parts, val(f.Value))
			}
			return "{" + strings.Join(parts, ", ") + "}"
		}
		parts := []string{otpAtom(ex.Variant)}
		for _, a := range ex.Args {
			parts = append(parts, val(a))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case ir.ExprOptionSome:
		return fmt.Sprintf("{some, %s}", val(ex.Value))
	case ir.ExprOptionNone:
		return "none"
	case ir.ExprOptionIsSome:
		return fmt.Sprintf("(case %s of {some, _} -> true; none -> false end)", val(ex.Target))
	case ir.ExprOptionUnwrapOr:
		ov := e.freshVar("OptV")
		return fmt.Sprintf("(case %s of {some, %s} -> %s; none -> %s end)", val(ex.Target), ov, ov, val(ex.Value))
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
		return e.jsonLitExpr(ex)
	case ir.ExprJsonOp:
		return e.jsonOpExpr(ex)
	case ir.ExprUnary:
		return e.unaryExpr(ex)
	case ir.ExprBinary:
		return e.binaryExpr(ex)
	case ir.ExprCast:
		return e.expr(ex.Value, tail)
	case ir.ExprFold:
		return e.foldExpr(ex)
	case ir.ExprFoldContinue:
		return fmt.Sprintf("{continue, %s}", val(ex.Value))
	case ir.ExprFoldBreak:
		return fmt.Sprintf("{break, %s}", val(ex.Value))
	case ir.ExprRepeat:
		return e.repeatExpr(ex)
	case ir.ExprBreak:
		v := "ok"
		if ex.Value != nil {
			v = val(ex.Value)
		}
		return fmt.Sprintf("{break, %s}", v)
	case ir.ExprContinue:
		args := make([]string, len(ex.Args))
		for i, a := range ex.Args {
			args[i] = val(a)
		}
		return fmt.Sprintf("{continue, [%s]}", strings.Join(args, ", "))
	case ir.ExprSeqLit:
		parts := make([]string, len(ex.Args))
		for i, a := range ex.Args {
			parts[i] = val(a)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case ir.ExprCollectionOp:
		return e.collectionOpExpr(ex)
	case ir.ExprStringOp:
		return e.stringOpExpr(ex)
	case ir.ExprBytesOp:
		return e.bytesOpExpr(ex)
	case ir.ExprTimeOp:
		return e.timeOpExpr(ex)
	case ir.ExprCall:
		args := make([]string, len(ex.Args))
		for i, a := range ex.Args {
			args[i] = val(a)
		}
		return fmt.Sprintf("f_%s(%s)", ex.Name, strings.Join(args, ", "))
	case ir.ExprMakeClosure:
		return e.makeClosureExpr(ex)
	case ir.ExprCallClosure:
		args := make([]string, len(ex.Args))
		for i, a := range ex.Args {
			args[i] = val(a)
		}
		return fmt.Sprintf("(%s)(%s)", val(ex.Target), strings.Join(args, ", "))
	case ir.ExprPerform:
		req := "ok"
		if ex.Value != nil {
			req = val(ex.Value)
		} else if len(ex.Args) > 0 {
			req = val(ex.Args[0])
		}
		return fmt.Sprintf("#{effect => %s, request => %s, status => dispatched}", otpAtom(ex.Effect), req)
	case ir.ExprCheckpoint:
		return fmt.Sprintf("#{source_sha256 => source_sha256(), interface_sha256 => interface_sha256(), plan_sha256 => plan_sha256(), state => %s}", val(ex.Value))
	case ir.ExprRestore:
		return fmt.Sprintf("maps:get(state, %s)", val(ex.Value))
	case ir.ExprReconcile:
		return fmt.Sprintf("#{reconciled => true, ticket => %s, op_id => %s}", val(ex.Target), val(ex.Value))
	case ir.ExprSpawn:
		initV := "ok"
		if ex.Init != nil {
			initV = val(ex.Init)
		}
		return fmt.Sprintf("{actor_ref, %s, %s}", otpAtom(ex.Actor), initV)
	case ir.ExprSend:
		return fmt.Sprintf("begin _ = %s, _ = %s, ok end", val(ex.Target), val(ex.Value))
	case ir.ExprAsk:
		return fmt.Sprintf("request(%s, %s, %d)", val(ex.Target), val(ex.Value), maxUint64(ex.TimeoutMS, 5000))
	case ir.ExprSelect:
		return e.selectExpr(ex)
	case ir.ExprRace:
		return e.raceExpr(ex)
	case ir.ExprJoin:
		return e.joinExpr(ex)
	case ir.ExprQuorum:
		return e.quorumExpr(ex)
	case ir.ExprDeadline:
		elseV := "{err, timeout}"
		if ex.Else != nil {
			elseV = val(ex.Else)
		}
		return fmt.Sprintf("fari_deadline(%s, fun() -> %s end, fun() -> %s end)", val(ex.Value), val(ex.Body), elseV)
	case ir.ExprRetry:
		maxAtt := uint64(1)
		backoffMS := uint64(0)
		if ex.RetryPolicy != nil && ex.RetryPolicy.MaxAttempts > 0 {
			maxAtt = ex.RetryPolicy.MaxAttempts
			backoffMS = ex.RetryPolicy.InitialBackoffMS
		}
		return fmt.Sprintf("fari_retry(%d, %d, fun() -> %s end)", maxAtt, backoffMS, val(ex.Body))
	case ir.ExprCompensate:
		argV := "ok"
		if ex.CompArg != nil {
			argV = val(ex.CompArg)
		}
		cv := e.freshVar("CompAct")
		return fmt.Sprintf("begin %s = %s, _ = %s, %s end", cv, val(ex.Value), argV, cv)
	case ir.ExprCancel:
		return fmt.Sprintf("begin _ = %s, ok end", val(ex.Target))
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
		return fmt.Sprintf("{fixed, %d, %d}", ex.IntVal, ex.Scale)
	case ir.ConstTimestamp, ir.ConstDuration:
		return strconv.FormatInt(ex.IntVal, 10)
	case ir.ConstString:
		return otpBinary(ex.StrVal)
	case ir.ConstBytes:
		return otpRawBytes(ex.BytesVal)
	default:
		return "ok"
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

func (e *emitter) blockExpr(ex *ir.Expr, tail bool) string {
	outer := maps.Clone(e.vars)
	defer func() { e.vars = outer }()
	var steps []string
	for _, st := range ex.Stmts {
		steps = append(steps, e.stmt(st))
	}
	if ex.Body != nil {
		steps = append(steps, e.expr(ex.Body, tail))
	} else if ex.Value != nil {
		steps = append(steps, e.expr(ex.Value, tail))
	}
	if len(steps) == 0 {
		return "ok"
	}
	return "begin\n        " + strings.Join(steps, ",\n        ") + "\n    end"
}

func (e *emitter) stmt(st *ir.Stmt) string {
	if st == nil {
		return "ok"
	}
	switch st.Kind {
	case ir.StmtLet:
		rhs := e.expr(st.Value, false)
		v := e.bind(st.Name)
		return fmt.Sprintf("%s = %s", v, rhs)
	case ir.StmtAssign:
		rhs := e.expr(st.Value, false)
		v := e.bind(st.Name)
		return fmt.Sprintf("%s = %s", v, rhs)
	case ir.StmtExpr:
		return e.expr(st.Expr, false)
	case ir.StmtReturn:
		e.earlyRet = true
		v := "ok"
		if st.Value != nil {
			v = e.expr(st.Value, false)
		}
		return fmt.Sprintf("throw({fari_return, %s})", v)
	case ir.StmtIf:
		cond := e.expr(st.Cond, false)
		tStmts := e.stmtList(st.Then)
		eStmts := e.stmtList(st.Else)
		return fmt.Sprintf("case %s of true -> %s; false -> %s end", cond, tStmts, eStmts)
	case ir.StmtDeferCompensate:
		v := "ok"
		if st.Value != nil {
			v = e.expr(st.Value, false)
		}
		return fmt.Sprintf("begin _ = %s, {deferred_compensation, %s} end", v, otpAtom(st.Compensator))
	default:
		return "ok"
	}
}

func (e *emitter) stmtList(stmts []*ir.Stmt) string {
	if len(stmts) == 0 {
		return "ok"
	}
	outer := maps.Clone(e.vars)
	defer func() { e.vars = outer }()
	parts := make([]string, len(stmts))
	for i, s := range stmts {
		parts[i] = e.stmt(s)
	}
	return "begin " + strings.Join(parts, ", ") + " end"
}

func (e *emitter) matchExpr(ex *ir.Expr, tail bool) string {
	scrut := ex.Target
	if scrut == nil {
		scrut = ex.Value
	}
	sv := e.expr(scrut, false)
	var arms []string
	for _, arm := range ex.Arms {
		outer := maps.Clone(e.vars)
		var guards []string
		pat := e.pattern(arm.Pattern, &guards)
		if arm.Guard != nil {
			guards = append(guards, e.expr(arm.Guard, false))
		}
		guardClause := ""
		if len(guards) > 0 {
			guardClause = " when " + strings.Join(guards, ", ")
		}
		body := e.expr(arm.Body, tail)
		arms = append(arms, fmt.Sprintf("%s%s -> %s", pat, guardClause, body))
		e.vars = outer
	}
	return fmt.Sprintf("case %s of\n        %s\n    end", sv, strings.Join(arms, ";\n        "))
}

func (e *emitter) pattern(p *ir.Pattern, guards *[]string) string {
	if p == nil {
		return "_"
	}
	switch p.Kind {
	case ir.PatWildcard:
		return "_"
	case ir.PatVar:
		return e.bind(p.Name)
	case ir.PatConst:
		return e.constExpr(p.Const)
	case ir.PatRange:
		v := e.freshVar("Rng")
		*guards = append(*guards, fmt.Sprintf("%s >= %s", v, e.constExpr(p.Low)), fmt.Sprintf("%s =< %s", v, e.constExpr(p.High)))
		return v
	case ir.PatTuple:
		ps := make([]string, len(p.Sub))
		for i, s := range p.Sub {
			ps[i] = e.pattern(s, guards)
		}
		return "{" + strings.Join(ps, ", ") + "}"
	case ir.PatRecord:
		fs := make([]string, len(p.Fields))
		for i, f := range p.Fields {
			fs[i] = fmt.Sprintf("%s := %s", otpAtom(f.Name), e.pattern(f.Pattern, guards))
		}
		return "#{" + strings.Join(fs, ", ") + "}"
	case ir.PatSome:
		sub := "_"
		if len(p.Sub) > 0 {
			sub = e.pattern(p.Sub[0], guards)
		}
		return fmt.Sprintf("{some, %s}", sub)
	case ir.PatNone:
		return "none"
	case ir.PatOk:
		sub := "_"
		if len(p.Sub) > 0 {
			sub = e.pattern(p.Sub[0], guards)
		}
		return fmt.Sprintf("{ok, %s}", sub)
	case ir.PatErr:
		sub := "_"
		if len(p.Sub) > 0 {
			sub = e.pattern(p.Sub[0], guards)
		}
		return fmt.Sprintf("{err, %s}", sub)
	case ir.PatJsonPresence:
		switch p.JsonState {
		case ir.JsonMissing:
			return "missing"
		case ir.JsonNull:
			return "null"
		default:
			sub := "_"
			if len(p.Sub) > 0 {
				sub = e.pattern(p.Sub[0], guards)
			}
			return fmt.Sprintf("{value, %s}", sub)
		}
	case ir.PatChoice:
		if len(p.Sub) == 0 && len(p.Fields) == 0 {
			return otpAtom(p.Name)
		}
		parts := []string{otpAtom(p.Name)}
		for _, s := range p.Sub {
			parts = append(parts, e.pattern(s, guards))
		}
		for _, f := range p.Fields {
			parts = append(parts, e.pattern(f.Pattern, guards))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return "_"
	}
}

func (e *emitter) unaryExpr(ex *ir.Expr) string {
	arg := ex.Value
	if arg == nil && len(ex.Args) > 0 {
		arg = ex.Args[0]
	}
	v := e.expr(arg, false)
	switch ex.UnaryOp {
	case ir.OpNot:
		return fmt.Sprintf("(not %s)", v)
	case ir.OpNeg:
		return fmt.Sprintf("(-(%s))", v)
	case ir.OpAbs:
		return fmt.Sprintf("abs(%s)", v)
	case ir.OpBitNot:
		return fmt.Sprintf("(bnot %s)", v)
	default:
		return v
	}
}

func (e *emitter) binaryExpr(ex *ir.Expr) string {
	l := e.expr(ex.Left, false)
	r := e.expr(ex.Right, false)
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

func (e *emitter) foldExpr(ex *ir.Expr) string {
	collExpr := ex.Target
	if collExpr == nil && len(ex.Args) > 0 {
		collExpr = ex.Args[0]
	}
	collV := e.expr(collExpr, false)
	initV := e.expr(ex.Init, false)

	outer := maps.Clone(e.vars)
	elName := ex.ElemVar
	if elName == "" {
		elName = "_el"
	}
	accName := ex.AccVar
	if accName == "" {
		accName = "_acc"
	}
	elVar := e.bind(elName)
	accVar := e.bind(accName)
	idxVar := "_"
	if ex.IndexVar != "" {
		idxVar = e.bind(ex.IndexVar)
	}
	stepCode := e.expr(ex.Step, true)
	e.vars = outer

	// Normalize FoldContinue/FoldBreak or plain accumulator expression.
	stepFn := fmt.Sprintf("fun(%s, %s, %s) -> case %s of {continue, _NextAcc} -> {continue, _NextAcc}; {break, _FinalAcc} -> {break, _FinalAcc}; _PlainAcc -> {continue, _PlainAcc} end end",
		elVar, accVar, idxVar, stepCode)
	return fmt.Sprintf("fari_fold(%s, %s, %s, %d)", collV, initV, stepFn, ex.MaxSteps)
}

func (e *emitter) repeatExpr(ex *ir.Expr) string {
	outer := maps.Clone(e.vars)
	initVals := make([]string, len(ex.Inits))
	paramVars := make([]string, len(ex.Inits))
	for i, in := range ex.Inits {
		initVals[i] = e.expr(in.Value, false)
		paramVars[i] = e.bind(in.Name)
	}
	bodyCode := e.expr(ex.Body, true)
	e.vars = outer
	return fmt.Sprintf("fari_repeat([%s], fun([%s]) -> %s end, %d)",
		strings.Join(initVals, ", "), strings.Join(paramVars, ", "), bodyCode, ex.MaxIters)
}

func (e *emitter) makeClosureExpr(ex *ir.Expr) string {
	outer := maps.Clone(e.vars)
	var capLets []string
	for _, c := range ex.Captures {
		val := e.expr(c.Value, false)
		cv := e.bind(c.Name)
		capLets = append(capLets, fmt.Sprintf("%s = %s", cv, val))
	}
	params := make([]string, len(ex.Params))
	for i, p := range ex.Params {
		params[i] = e.bind(p.Name)
	}
	body := e.expr(ex.Body, true)
	e.vars = outer
	prefix := ""
	if len(capLets) > 0 {
		prefix = strings.Join(capLets, ", ") + ", "
	}
	return fmt.Sprintf("begin %sfun(%s) -> %s end end", prefix, strings.Join(params, ", "), body)
}

func (e *emitter) collectionOpExpr(ex *ir.Expr) string {
	target := ""
	if ex.Target != nil {
		target = e.expr(ex.Target, false)
	}
	args := make([]string, len(ex.Args))
	for i, a := range ex.Args {
		args[i] = e.expr(a, false)
	}
	switch ex.CollOp {
	case ir.CollSeqLen, ir.CollSetLen, ir.CollQueueLen:
		return fmt.Sprintf("length(%s)", target)
	case ir.CollSeqGet:
		return fmt.Sprintf("lists:nth((%s) + 1, %s)", args[0], target)
	case ir.CollSeqAppend:
		return fmt.Sprintf("(%s ++ [%s])", target, args[0])
	case ir.CollSeqConcat:
		return fmt.Sprintf("(%s ++ %s)", target, args[0])
	case ir.CollSeqReverse:
		return fmt.Sprintf("lists:reverse(%s)", target)
	case ir.CollSeqMap:
		fn := e.collCallable(ex)
		return fmt.Sprintf("lists:map(%s, %s)", fn, target)
	case ir.CollSeqFilter:
		fn := e.collCallable(ex)
		return fmt.Sprintf("lists:filter(%s, %s)", fn, target)
	case ir.CollSeqPartition:
		fn := e.collCallable(ex)
		return fmt.Sprintf("lists:partition(%s, %s)", fn, target)
	case ir.CollSeqZip:
		return fmt.Sprintf("lists:zip(%s, %s)", target, args[0])
	case ir.CollSeqSort:
		if ex.SortOrder == ir.OrderDesc {
			return fmt.Sprintf("lists:reverse(lists:sort(%s))", target)
		}
		return fmt.Sprintf("lists:sort(%s)", target)
	case ir.CollSeqDistinct:
		return fmt.Sprintf("fari_distinct(%s)", target)
	case ir.CollSeqSlice:
		return fmt.Sprintf("lists:sublist(%s, (%s) + 1, (%s) - (%s))", target, args[0], args[1], args[0])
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
		return fmt.Sprintf("(%s)#{%s => %s}", target, args[0], args[1])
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
		return fmt.Sprintf("ordsets:add_element(%s, %s)", args[0], target)
	case ir.CollSetRemove:
		return fmt.Sprintf("ordsets:del_element(%s, %s)", args[0], target)
	case ir.CollSetUnion:
		return fmt.Sprintf("ordsets:union(%s, %s)", target, args[0])
	case ir.CollSetIntersect:
		return fmt.Sprintf("ordsets:intersection(%s, %s)", target, args[0])
	case ir.CollSetDiff:
		return fmt.Sprintf("ordsets:subtract(%s, %s)", target, args[0])
	case ir.CollSetItems:
		return fmt.Sprintf("ordsets:to_list(%s)", target)
	case ir.CollQueueNew:
		return "[]"
	case ir.CollQueuePush:
		return fmt.Sprintf("(%s ++ [%s])", target, args[0])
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
		return "#{items => []}"
	case ir.CollPQueueLen:
		return fmt.Sprintf("length(maps:get(items, %s))", target)
	case ir.CollPQueuePush:
		item := args[0]
		if len(args) >= 2 {
			item = fmt.Sprintf("{%s, %s}", args[1], args[0])
		}
		return fmt.Sprintf("fari_pqueue_push(%s, %s)", target, item)
	case ir.CollPQueuePop:
		return e.popShapeExpr(target, func(cVar string) string {
			return fmt.Sprintf("fari_pqueue_pop(%s)", cVar)
		}, e.resolveType(ex.Type))
	case ir.CollPQueuePeek:
		return fmt.Sprintf("fari_pqueue_peek(%s)", target)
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
		return fmt.Sprintf("fari_arena_set(%s, %s, %s)", target, args[0], args[1])
	default:
		return e.fail(ex.Span, "unsupported collection op %s", ex.CollOp)
	}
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
		if outType.Elem != nil && outType.Elem.Kind == ir.TypeTuple && len(outType.Elem.Elems) == 2 {
			return fmt.Sprintf("begin %s = %s, %s end", popC, target, popExpr)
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
	if outType != nil {
		if outType.Kind == ir.TypeResult && outType.Elem != nil && outType.Elem.Kind == ir.TypeTuple && len(outType.Elem.Elems) == 2 {
			return fmt.Sprintf("fari_arena_alloc(%s, %s)", target, nodeExpr)
		}
		if outType.Kind == ir.TypeTuple && len(outType.Elems) == 2 {
			return fmt.Sprintf("begin %s = %s, case fari_arena_alloc(%s, %s) of {ok, {%s, %s}} -> {%s, {ok, %s}}; {err, _} = %s -> {%s, %s} end end",
				allocA, target, allocA, nodeExpr, nextA, refV, nextA, refV, errV, allocA, errV)
		}
	}
	return fmt.Sprintf("case fari_arena_alloc(%s, %s) of {ok, {_, %s}} -> {ok, %s}; {err, _} = %s -> %s end", target, nodeExpr, refV, refV, errV, errV)
}

func (e *emitter) collCallable(ex *ir.Expr) string {
	if ex.Closure != nil {
		return e.expr(ex.Closure, false)
	}
	if ex.Name != "" {
		return fmt.Sprintf("fun f_%s/1", ex.Name)
	}
	return "fun(X) -> X end"
}

func (e *emitter) stringOpExpr(ex *ir.Expr) string {
	var ops []string
	if ex.Target != nil {
		ops = append(ops, e.expr(ex.Target, false))
	}
	for _, a := range ex.Args {
		ops = append(ops, e.expr(a, false))
	}
	switch ex.StringOp {
	case ir.StrByteLen:
		return fmt.Sprintf("byte_size(%s)", ops[0])
	case ir.StrScalarLen:
		return fmt.Sprintf("length(unicode:characters_to_list(%s, utf8))", ops[0])
	case ir.StrByteAt:
		return fmt.Sprintf("(case (%s) < byte_size(%s) of true -> {some, binary:at(%s, %s)}; false -> none end)", ops[1], ops[0], ops[0], ops[1])
	case ir.StrScalarAt:
		return fmt.Sprintf("fari_scalar_at(%s, %s)", ops[0], ops[1])
	case ir.StrByteSlice:
		return fmt.Sprintf("binary:part(%s, %s, (%s) - (%s))", ops[0], ops[1], ops[2], ops[1])
	case ir.StrScalarSlice:
		return fmt.Sprintf("unicode:characters_to_binary(lists:sublist(unicode:characters_to_list(%s, utf8), (%s) + 1, (%s) - (%s)))", ops[0], ops[1], ops[2], ops[1])
	case ir.StrContains:
		return fmt.Sprintf("(binary:match(%s, %s) =/= nomatch)", ops[0], ops[1])
	case ir.StrStartsWith:
		return fmt.Sprintf("fari_starts_with(%s, %s)", ops[0], ops[1])
	case ir.StrEndsWith:
		return fmt.Sprintf("fari_ends_with(%s, %s)", ops[0], ops[1])
	case ir.StrTrim:
		return fmt.Sprintf("string:trim(%s)", ops[0])
	case ir.StrSplit:
		return fmt.Sprintf("binary:split(%s, %s, [global])", ops[0], ops[1])
	case ir.StrJoin:
		return fmt.Sprintf("iolist_to_binary(lists:join(%s, %s))", ops[1], ops[0])
	case ir.StrConcat:
		return fmt.Sprintf("<<(%s)/binary, (%s)/binary>>", ops[0], ops[1])
	case ir.StrEq:
		return fmt.Sprintf("(%s =:= %s)", ops[0], ops[1])
	case ir.StrToBytes:
		return ops[0]
	case ir.StrFromBytes:
		bv := e.freshVar("UtfB")
		return fmt.Sprintf("(case unicode:characters_to_binary(%s, utf8, utf8) of %s when is_binary(%s) -> {ok, %s}; _ -> {err, <<\"invalid_utf8\">>} end)", ops[0], bv, bv, bv)
	default:
		return e.fail(ex.Span, "unsupported string op %s", ex.StringOp)
	}
}

func (e *emitter) bytesOpExpr(ex *ir.Expr) string {
	var ops []string
	if ex.Target != nil {
		ops = append(ops, e.expr(ex.Target, false))
	}
	for _, a := range ex.Args {
		ops = append(ops, e.expr(a, false))
	}
	switch ex.BytesOp {
	case ir.BytesLen:
		return fmt.Sprintf("byte_size(%s)", ops[0])
	case ir.BytesAt:
		return fmt.Sprintf("(case (%s) < byte_size(%s) of true -> {some, binary:at(%s, %s)}; false -> none end)", ops[1], ops[0], ops[0], ops[1])
	case ir.BytesSlice:
		return fmt.Sprintf("binary:part(%s, %s, (%s) - (%s))", ops[0], ops[1], ops[2], ops[1])
	case ir.BytesConcat:
		return fmt.Sprintf("<<(%s)/binary, (%s)/binary>>", ops[0], ops[1])
	case ir.BytesEq:
		return fmt.Sprintf("(%s =:= %s)", ops[0], ops[1])
	case ir.BytesHexEncode:
		return fmt.Sprintf("binary:encode_hex(%s, lowercase)", ops[0])
	case ir.BytesHexDecode:
		return fmt.Sprintf("try {ok, binary:decode_hex(%s)} catch _:_ -> {err, <<\"invalid_hex\">>} end", ops[0])
	default:
		return e.fail(ex.Span, "unsupported bytes op %s", ex.BytesOp)
	}
}

func (e *emitter) timeOpExpr(ex *ir.Expr) string {
	var ops []string
	if ex.Target != nil {
		ops = append(ops, e.expr(ex.Target, false))
	}
	for _, a := range ex.Args {
		ops = append(ops, e.expr(a, false))
	}
	switch ex.TimeOp {
	case ir.TimeAdd, ir.DurationAdd:
		return fmt.Sprintf("((%s) + (%s))", ops[0], ops[1])
	case ir.TimeSub, ir.TimeDiff, ir.DurationSub:
		return fmt.Sprintf("((%s) - (%s))", ops[0], ops[1])
	case ir.DurationMul:
		return fmt.Sprintf("((%s) * (%s))", ops[0], ops[1])
	case ir.DurationDiv:
		return fmt.Sprintf("((%s) div (%s))", ops[0], ops[1])
	case ir.TimeCompare:
		return fmt.Sprintf("(if %s < %s -> -1; %s > %s -> 1; true -> 0 end)", ops[0], ops[1], ops[0], ops[1])
	case ir.TimeUnixMillis, ir.TimeFromUnixMS, ir.DurationToUnit, ir.DurationFromUnit:
		return ops[0]
	default:
		return e.fail(ex.Span, "unsupported time op %s", ex.TimeOp)
	}
}

func (e *emitter) jsonLitExpr(ex *ir.Expr) string {
	switch ex.JsonKind {
	case ir.JsonMissing:
		return "missing"
	case ir.JsonNull:
		return "null"
	case ir.JsonBool, ir.JsonNumber, ir.JsonString:
		return fmt.Sprintf("{value, %s}", e.expr(ex.Value, false))
	case ir.JsonArray:
		parts := make([]string, len(ex.Args))
		for i, a := range ex.Args {
			parts[i] = e.expr(a, false)
		}
		return "{value, [" + strings.Join(parts, ", ") + "]}"
	case ir.JsonObject:
		parts := make([]string, len(ex.Fields))
		for i, f := range ex.Fields {
			parts[i] = fmt.Sprintf("%s => %s", otpBinary(f.Name), e.expr(f.Value, false))
		}
		return "{value, #{" + strings.Join(parts, ", ") + "}}"
	default:
		return "null"
	}
}

func (e *emitter) jsonOpExpr(ex *ir.Expr) string {
	in := ex.Value
	if in == nil {
		in = ex.Target
	}
	if in == nil && len(ex.Args) > 0 {
		in = ex.Args[0]
	}
	switch ex.JsonOp {
	case ir.JsonEncode:
		return fmt.Sprintf("{ok, iolist_to_binary(json:encode(%s))}", e.expr(in, false))
	case ir.JsonDecode:
		return fmt.Sprintf("try {ok, json:decode(%s)} catch _:_ -> {err, <<\"invalid_json\">>} end", e.expr(in, false))
	case ir.JsonPresenceOf:
		return fmt.Sprintf("fari_json_presence(%s, %s)", e.expr(in, false), otpBinary(ex.Field))
	case ir.JsonGetField:
		return fmt.Sprintf("maps:get(%s, %s, missing)", otpBinary(ex.Field), e.expr(in, false))
	default:
		return e.fail(ex.Span, "unsupported json op %s", ex.JsonOp)
	}
}

func (e *emitter) selectExpr(ex *ir.Expr) string {
	var clauses []string
	for _, arm := range ex.SelectArms {
		outer := maps.Clone(e.vars)
		src := e.expr(arm.Source, false)
		bv := e.freshVar("Sel")
		if arm.BindVar != "" {
			bv = e.bind(arm.BindVar)
		}
		body := e.expr(arm.Body, false)
		if arm.Guard != nil {
			body = fmt.Sprintf("(case %s of true -> %s; false -> throw(fari_select_skip) end)", e.expr(arm.Guard, false), body)
		}
		clauses = append(clauses, fmt.Sprintf("{%s, fun(%s) -> %s end}", src, bv, body))
		e.vars = outer
	}
	return fmt.Sprintf("fari_select([%s], %d)", strings.Join(clauses, ", "), maxUint64(ex.DeadlineMS, 5000))
}

func (e *emitter) raceExpr(ex *ir.Expr) string {
	fns := make([]string, len(ex.Branches))
	for i, br := range ex.Branches {
		fns[i] = fmt.Sprintf("fun() -> %s end", e.expr(br.Expr, false))
	}
	return fmt.Sprintf("fari_race([%s], %d)", strings.Join(fns, ", "), maxUint64(ex.DeadlineMS, 5000))
}

func (e *emitter) joinExpr(ex *ir.Expr) string {
	fns := make([]string, len(ex.Branches))
	for i, br := range ex.Branches {
		fns[i] = fmt.Sprintf("fun() -> %s end", e.expr(br.Expr, false))
	}
	return fmt.Sprintf("fari_join([%s], %d)", strings.Join(fns, ", "), maxUint64(ex.DeadlineMS, 5000))
}

func (e *emitter) quorumExpr(ex *ir.Expr) string {
	fns := make([]string, len(ex.Branches))
	for i, br := range ex.Branches {
		fns[i] = fmt.Sprintf("fun() -> %s end", e.expr(br.Expr, false))
	}
	wrapResult := ex.Type != nil && ex.Type.Kind == ir.TypeResult
	return fmt.Sprintf("fari_quorum(%d, [%s], %d, %t)", ex.Quorum, strings.Join(fns, ", "), maxUint64(ex.DeadlineMS, 5000), wrapResult)
}

func (e *emitter) emitHelperLib(out *strings.Builder) {
	out.WriteString(`%% --- Bounded Collections, String, JSON & P3 Concurrency Helpers ---
-compile({nowarn_unused_function, [
    fari_fold/4, fari_repeat/3, fari_repeat_loop/4, fari_distinct/1, fari_distinct/3,
    fari_pqueue_push/2, fari_pqueue_pop/1, fari_pqueue_peek/1,
    fari_arena_alloc/2, fari_arena_get/2, fari_arena_set/3,
    fari_scalar_at/2, fari_starts_with/2, fari_ends_with/2, fari_json_presence/2,
    fari_select/2, fari_deadline/3, fari_retry/3, fari_retry_loop/4,
    fari_race/2, fari_race_wait/4, fari_join/2, fari_join_wait/5,
    fari_quorum/4, fari_quorum_wait/8, fari_retire_workers/2, fari_drain_tag/1
]}).

fari_fold(Coll, Acc, StepFn, MaxSteps) ->
    Items = case is_map(Coll) of
        true -> lists:sort(maps:to_list(Coll));
        false -> Coll
    end,
    fari_fold_loop(Items, Acc, 0, StepFn, MaxSteps).

fari_fold_loop([], Acc, _Idx, _StepFn, _MaxSteps) -> Acc;
fari_fold_loop(_Items, Acc, Idx, _StepFn, MaxSteps) when Idx >= MaxSteps -> Acc;
fari_fold_loop([H | T], Acc, Idx, StepFn, MaxSteps) ->
    case StepFn(H, Acc, Idx) of
        {break, FinalAcc} -> FinalAcc;
        {continue, NextAcc} -> fari_fold_loop(T, NextAcc, Idx + 1, StepFn, MaxSteps)
    end.

fari_repeat(Args, BodyFn, MaxIters) ->
    fari_repeat_loop(Args, BodyFn, 0, MaxIters).

fari_repeat_loop(Args, _BodyFn, Iter, MaxIters) when Iter >= MaxIters ->
    case Args of [H | _] -> H; [] -> ok end;
fari_repeat_loop(Args, BodyFn, Iter, MaxIters) ->
    case BodyFn(Args) of
        {break, Val} -> Val;
        {continue, NextArgs} -> fari_repeat_loop(NextArgs, BodyFn, Iter + 1, MaxIters);
        Other -> Other
    end.

fari_distinct(List) ->
    fari_distinct(List, #{}, []).

fari_distinct([], _Seen, Acc) -> lists:reverse(Acc);
fari_distinct([H | T], Seen, Acc) ->
    case maps:is_key(H, Seen) of
        true -> fari_distinct(T, Seen, Acc);
        false -> fari_distinct(T, Seen#{H => true}, [H | Acc])
    end.

fari_pqueue_push(#{items := Items} = PQ, Elem) ->
    PQ#{items := lists:sort([Elem | Items])}.

fari_pqueue_pop(#{items := []}) -> none;
fari_pqueue_pop(#{items := [H | T]} = PQ) -> {some, {H, PQ#{items := T}}}.

fari_pqueue_peek(#{items := []}) -> none;
fari_pqueue_peek(#{items := [H | _]}) -> {some, H}.

fari_arena_alloc(#{next := Next, cap := Cap, entries := Entries} = Arena, Node) ->
    case map_size(Entries) >= Cap of
        true -> {err, ok};
        false ->
            Ref = {ref, Next},
            {ok, {Arena#{next := Next + 1, entries := Entries#{Next => Node}}, Ref}}
    end.

fari_arena_get(#{entries := Entries}, {ref, Id}) ->
    case maps:find(Id, Entries) of
        {ok, Node} -> {some, Node};
        error -> none
    end.

fari_arena_set(#{entries := Entries} = Arena, {ref, Id}, Node) ->
    case maps:is_key(Id, Entries) of
        true -> Arena#{entries := Entries#{Id := Node}};
        false -> Arena
    end.

fari_scalar_at(Bin, Idx) ->
    Scalars = unicode:characters_to_list(Bin, utf8),
    case Idx >= 0 andalso Idx < length(Scalars) of
        true -> {some, lists:nth(Idx + 1, Scalars)};
        false -> none
    end.

fari_starts_with(Bin, Prefix) ->
    PLen = byte_size(Prefix),
    case Bin of
        <<Prefix:PLen/binary, _/binary>> -> true;
        _ -> false
    end.

fari_ends_with(Bin, Suffix) ->
    BLen = byte_size(Bin),
    SLen = byte_size(Suffix),
    case BLen >= SLen of
        true ->
            Skip = BLen - SLen,
            case Bin of
                <<_:Skip/binary, Suffix:SLen/binary>> -> true;
                _ -> false
            end;
        false -> false
    end.

fari_json_presence(Map, Key) when is_map(Map) ->
    case maps:find(Key, Map) of
        error -> missing;
        {ok, null} -> null;
        {ok, Val} -> {value, Val}
    end;
fari_json_presence(_, _) -> missing.

fari_select([], _DeadlineMS) -> {err, no_ready_arm};
fari_select([{Src, Handler} | Rest], DeadlineMS) ->
    try Handler(Src)
    catch _:_ -> fari_select(Rest, DeadlineMS) end.

fari_deadline(MS, BodyFn, ElseFn) ->
    Parent = self(),
    Ref = make_ref(),
    {Pid, MRef} = spawn_monitor(fun() -> Parent ! {Ref, BodyFn()} end),
    receive
        {Ref, Res} ->
            demonitor(MRef, [flush]),
            Res;
        {'DOWN', MRef, process, Pid, _Reason} ->
            ElseFn()
    after MS ->
        demonitor(MRef, [flush]),
        exit(Pid, kill),
        ElseFn()
    end.

fari_retry(MaxAttempts, BackoffMS, BodyFn) ->
    fari_retry_loop(1, MaxAttempts, BackoffMS, BodyFn).

fari_retry_loop(Attempt, MaxAttempts, BackoffMS, BodyFn) ->
    Res = BodyFn(),
    case Res of
        {err, _} when Attempt < MaxAttempts ->
            case BackoffMS > 0 of
                true -> timer:sleep(BackoffMS);
                false -> ok
            end,
            fari_retry_loop(Attempt + 1, MaxAttempts, BackoffMS, BodyFn);
        _ -> Res
    end.

fari_race(Fns, DeadlineMS) ->
    Parent = self(),
    Tag = make_ref(),
    Workers = lists:map(fun({Idx, Fn}) ->
        {Pid, MRef} = spawn_monitor(fun() -> Parent ! {Tag, Idx, Fn()} end),
        {Idx, Pid, MRef}
    end, lists:zip(lists:seq(1, length(Fns)), Fns)),
    fari_race_wait(Tag, Workers, length(Workers), DeadlineMS).

fari_race_wait(_Tag, _Workers, 0, _DeadlineMS) -> {err, all_failed};
fari_race_wait(Tag, Workers, Remaining, DeadlineMS) ->
    receive
        {Tag, _Idx, Val} ->
            fari_retire_workers(Tag, Workers),
            Val;
        {'DOWN', _MRef, process, _Pid, normal} ->
            fari_race_wait(Tag, Workers, Remaining, DeadlineMS);
        {'DOWN', _MRef, process, _Pid, _Err} ->
            fari_race_wait(Tag, Workers, Remaining - 1, DeadlineMS)
    after DeadlineMS ->
        fari_retire_workers(Tag, Workers),
        {err, timeout}
    end.

fari_join(Fns, DeadlineMS) ->
    Parent = self(),
    Tag = make_ref(),
    Workers = lists:map(fun({Idx, Fn}) ->
        {Pid, MRef} = spawn_monitor(fun() -> Parent ! {Tag, Idx, Fn()} end),
        {Idx, Pid, MRef}
    end, lists:zip(lists:seq(1, length(Fns)), Fns)),
    fari_join_wait(Tag, Workers, #{}, length(Workers), DeadlineMS).

fari_join_wait(Tag, Workers, Acc, 0, _DeadlineMS) ->
    fari_retire_workers(Tag, Workers),
    list_to_tuple([maps:get(I, Acc) || I <- lists:seq(1, length(Workers))]);
fari_join_wait(Tag, Workers, Acc, Remaining, DeadlineMS) ->
    receive
        {Tag, Idx, Val} ->
            fari_join_wait(Tag, Workers, Acc#{Idx => Val}, Remaining - 1, DeadlineMS);
        {'DOWN', _MRef, process, _Pid, normal} ->
            fari_join_wait(Tag, Workers, Acc, Remaining, DeadlineMS);
        {'DOWN', _MRef, process, _Pid, _Err} ->
            fari_retire_workers(Tag, Workers),
            {err, join_failed}
    after DeadlineMS ->
        fari_retire_workers(Tag, Workers),
        {err, timeout}
    end.

fari_quorum(K, Fns, DeadlineMS, WrapResult) ->
    Parent = self(),
    Tag = make_ref(),
    N = length(Fns),
    Workers = lists:map(fun({Idx, Fn}) ->
        {Pid, MRef} = spawn_monitor(fun() -> Parent ! {Tag, Idx, Fn()} end),
        {Idx, Pid, MRef}
    end, lists:zip(lists:seq(1, N), Fns)),
    fari_quorum_wait(Tag, Workers, K, N, [], 0, DeadlineMS, WrapResult).

fari_quorum_wait(Tag, Workers, K, _N, Answers, _Failed, _DeadlineMS, WrapResult) when length(Answers) >= K ->
    fari_retire_workers(Tag, Workers),
    case WrapResult of
        true -> {ok, Answers};
        false -> Answers
    end;
fari_quorum_wait(Tag, Workers, K, N, _Answers, Failed, _DeadlineMS, WrapResult) when N - Failed < K ->
    fari_retire_workers(Tag, Workers),
    case WrapResult of
        true -> {err, quorum_failed};
        false -> erlang:error(quorum_failed)
    end;
fari_quorum_wait(Tag, Workers, K, N, Answers, Failed, DeadlineMS, WrapResult) ->
    receive
        {Tag, _Idx, {err, _}} ->
            fari_quorum_wait(Tag, Workers, K, N, Answers, Failed + 1, DeadlineMS, WrapResult);
        {Tag, _Idx, {ok, Val}} ->
            fari_quorum_wait(Tag, Workers, K, N, Answers ++ [Val], Failed, DeadlineMS, WrapResult);
        {Tag, _Idx, Val} ->
            fari_quorum_wait(Tag, Workers, K, N, Answers ++ [Val], Failed, DeadlineMS, WrapResult);
        {'DOWN', _MRef, process, _Pid, normal} ->
            fari_quorum_wait(Tag, Workers, K, N, Answers, Failed, DeadlineMS, WrapResult);
        {'DOWN', _MRef, process, _Pid, _Err} ->
            fari_quorum_wait(Tag, Workers, K, N, Answers, Failed + 1, DeadlineMS, WrapResult)
    after DeadlineMS ->
        fari_retire_workers(Tag, Workers),
        case WrapResult of
            true -> {err, timeout};
            false -> erlang:error(timeout)
        end
    end.

fari_retire_workers(Tag, Workers) ->
    lists:foreach(fun({_Idx, Pid, MRef}) ->
        demonitor(MRef, [flush]),
        case is_process_alive(Pid) of
            true -> exit(Pid, kill);
            false -> ok
        end
    end, Workers),
    fari_drain_tag(Tag).

fari_drain_tag(Tag) ->
    receive
        {Tag, _, _} -> fari_drain_tag(Tag)
    after 0 ->
        ok
    end.
`)
}
