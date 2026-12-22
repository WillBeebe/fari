package emitotp

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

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
			callExpr := fmt.Sprintf("actor_%s_handle_%s(maps:get(app_state, State), _HandlerArg)", aSan, sanitizeErlIdent(h.Name))
			turnBody := e.emitTurnStateUpdate("            ", callExpr, "handle", a.StateType, a.ReplyType, h.Body)
			handlerClauses = append(handlerClauses, fmt.Sprintf("        %s ->\n%s", otpAtom(msgAtom), turnBody))
		}
	}

	if e.prog.StateMachine != nil {
		sm := e.prog.StateMachine
		initClauses = append(initClauses, fmt.Sprintf("init_app_state(_Opts) -> f_%s()", sm.InitFn))
		stepFn := e.funcs[sm.StepFn]
		if stepFn != nil && len(stepFn.Params) >= 2 {
			callExpr := fmt.Sprintf("f_%s(maps:get(app_state, State), maps:get(payload, Event, Event))", sm.StepFn)
			smFallback = e.emitTurnStateUpdate("            ", callExpr, "step", sm.StateType, stepFn.Return, stepFn.Body)
		} else if stepFn != nil && len(stepFn.Params) == 1 {
			callExpr := fmt.Sprintf("f_%s(maps:get(app_state, State))", sm.StepFn)
			smFallback = e.emitTurnStateUpdate("            ", callExpr, "step", sm.StateType, stepFn.Return, stepFn.Body)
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

type actorTurnReturnKind uint8

const (
	turnReturnDynamic actorTurnReturnKind = iota
	turnReturnTwoTuple
	turnReturnResultTwoTuple
	turnReturnStateOnly
	turnReturnResultStateOnly
	turnReturnReplyOnly
)

// emitTurnStateUpdate emits Erlang turn dispatch code that unpacks {NextState, Reply}
// 2-tuple returns (and Result<...> wrappers) so app_state stores only NextState
// while preserving reply compatibility and exposing unpacked reply_value.
func (e *emitter) emitTurnStateUpdate(indent, callExpr, effectAtom string, stateType, replyType *ir.Type, body *ir.Expr) string {
	kind := e.classifyTurnReturn(stateType, replyType, body)
	replyExpr := func(rawVar, nextVar, replyVar string) string {
		return fmt.Sprintf(`%s{#{status => <<"accepted">>, effect => <<"%s">>, reply => %s, reply_value => %s, app_state => %s, receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State#{app_state := %s}}`,
			indent, effectAtom, rawVar, replyVar, nextVar, nextVar)
	}
	errExpr := func(errVar string) string {
		return fmt.Sprintf(`%s{#{status => <<"rejected">>, effect => <<"none">>, reason => <<"handler_error">>, error => %s, app_state => maps:get(app_state, State), receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State}`,
			indent, errVar)
	}

	rawVar := e.freshVar("RawRes")
	nextVar := e.freshVar("NextApp")
	repVar := e.freshVar("ReplyVal")

	switch kind {
	case turnReturnTwoTuple:
		return fmt.Sprintf("%s%s = %s,\n%s{%s, %s} = %s,\n%s",
			indent, rawVar, callExpr,
			indent, nextVar, repVar, rawVar,
			replyExpr(rawVar, nextVar, repVar))
	case turnReturnResultTwoTuple:
		okVar := e.freshVar("OkInner")
		errVar := e.freshVar("ErrVal")
		return fmt.Sprintf("%s%s = %s,\n%scase %s of\n%s    {ok, %s} ->\n%s        {%s, %s} = %s,\n%s;\n%s    {err, %s} ->\n%s\n%send",
			indent, rawVar, callExpr,
			indent, rawVar,
			indent, okVar,
			indent, nextVar, repVar, okVar,
			replyExpr(okVar, nextVar, repVar),
			indent, errVar,
			errExpr(errVar),
			indent)
	case turnReturnStateOnly:
		return fmt.Sprintf("%s%s = %s,\n%s",
			indent, rawVar, callExpr,
			replyExpr(rawVar, rawVar, rawVar))
	case turnReturnResultStateOnly:
		okVar := e.freshVar("OkState")
		errVar := e.freshVar("ErrVal")
		return fmt.Sprintf("%s%s = %s,\n%scase %s of\n%s    {ok, %s} ->\n%s;\n%s    {err, %s} ->\n%s\n%send",
			indent, rawVar, callExpr,
			indent, rawVar,
			indent, okVar,
			replyExpr(okVar, okVar, okVar),
			indent, errVar,
			errExpr(errVar),
			indent)
	case turnReturnReplyOnly:
		prevVar := e.freshVar("PrevApp")
		return fmt.Sprintf("%s%s = maps:get(app_state, State),\n%s%s = %s,\n%s",
			indent, prevVar,
			indent, rawVar, callExpr,
			replyExpr(rawVar, prevVar, rawVar))
	default:
		// Runtime fallback when handler body IR lacks explicit types (e.g. synthetic AST):
		// verify candidate state via typeCheckExpr rather than blindly splitting tagged Choices.
		if stateType == nil {
			return fmt.Sprintf("%s%s = %s,\n%s",
				indent, rawVar, callExpr,
				replyExpr(rawVar, rawVar, rawVar))
		}
		prevVar := e.freshVar("PrevApp")
		candVar := e.freshVar("CandSt")
		checkVar := e.freshVar("CheckSt")
		c1Var := e.freshVar("Cand1")
		stCheck := e.typeCheckExpr(candVar, stateType, map[string]bool{})
		resSt := e.resolveType(stateType)
		isTupleState := resSt != nil && resSt.Kind == ir.TypeTuple && len(resSt.Elems) == 2
		if isTupleState {
			return fmt.Sprintf("%s%s = maps:get(app_state, State),\n%s%s = %s,\n%s%s = fun(%s) -> %s end,\n%s{%s, %s} = case %s(%s) of\n%s    true -> {%s, %s};\n%s    false ->\n%s        case is_tuple(%s) andalso tuple_size(%s) =:= 2 of\n%s            true ->\n%s                %s = element(1, %s),\n%s                case %s(%s) of true -> {%s, element(2, %s)}; false -> {%s, %s} end;\n%s            false -> {%s, %s}\n%s        end\n%send,\n%s",
				indent, prevVar,
				indent, rawVar, callExpr,
				indent, checkVar, candVar, stCheck,
				indent, nextVar, repVar, checkVar, rawVar,
				indent, rawVar, rawVar,
				indent,
				indent, rawVar, rawVar,
				indent,
				indent, c1Var, rawVar,
				indent, checkVar, c1Var, c1Var, rawVar, prevVar, rawVar,
				indent, prevVar, rawVar,
				indent,
				indent,
				replyExpr(rawVar, nextVar, repVar))
		}
		return fmt.Sprintf("%s%s = maps:get(app_state, State),\n%s%s = %s,\n%s%s = fun(%s) -> %s end,\n%s{%s, %s} = case is_tuple(%s) andalso tuple_size(%s) =:= 2 of\n%s    true ->\n%s        %s = element(1, %s),\n%s        case %s(%s) of\n%s            true -> {%s, element(2, %s)};\n%s            false -> case %s(%s) of true -> {%s, %s}; false -> {%s, %s} end\n%s        end;\n%s    false ->\n%s        case %s(%s) of true -> {%s, %s}; false -> {%s, %s} end\n%send,\n%s",
			indent, prevVar,
			indent, rawVar, callExpr,
			indent, checkVar, candVar, stCheck,
			indent, nextVar, repVar, rawVar, rawVar,
			indent,
			indent, c1Var, rawVar,
			indent, checkVar, c1Var,
			indent, c1Var, rawVar,
			indent, checkVar, rawVar, rawVar, rawVar, prevVar, rawVar,
			indent,
			indent,
			indent, checkVar, rawVar, rawVar, rawVar, prevVar, rawVar,
			indent,
			replyExpr(rawVar, nextVar, repVar))
	}
}

func (e *emitter) classifyTurnReturn(stateType, replyType *ir.Type, body *ir.Expr) actorTurnReturnKind {
	retT := e.inferBodyType(body)
	isRes := false
	innerT := retT
	if res := e.resolveType(retT); res != nil && res.Kind == ir.TypeResult {
		isRes = true
		innerT = res.Elem
	}
	resInner := e.resolveType(innerT)
	stRes := e.resolveType(stateType)
	isTupleState := stRes != nil && stRes.Kind == ir.TypeTuple && len(stRes.Elems) == 2

	if resInner != nil && resInner.Kind == ir.TypeTuple && len(resInner.Elems) == 2 && !e.typesEqual(stateType, resInner) {
		if isRes {
			return turnReturnResultTwoTuple
		}
		return turnReturnTwoTuple
	}
	if innerT == nil && body != nil {
		if twoTuple, wrappedRes := e.bodyLooksLikeTwoTuple(body); twoTuple && !isTupleState {
			if wrappedRes {
				return turnReturnResultTwoTuple
			}
			return turnReturnTwoTuple
		}
	}
	if resInner != nil && stateType != nil && e.typesEqual(resInner, stateType) {
		if isRes {
			return turnReturnResultStateOnly
		}
		return turnReturnStateOnly
	}
	if !isRes && resInner != nil && stateType != nil && replyType != nil && e.typesEqual(resInner, replyType) && !e.typesEqual(stateType, replyType) {
		return turnReturnReplyOnly
	}
	return turnReturnDynamic
}

func (e *emitter) inferBodyType(ex *ir.Expr) *ir.Type {
	if ex == nil {
		return nil
	}
	if ex.Type != nil {
		return ex.Type
	}
	switch ex.Kind {
	case ir.ExprBlock:
		if ex.Body != nil {
			return e.inferBodyType(ex.Body)
		}
		if ex.Value != nil {
			return e.inferBodyType(ex.Value)
		}
	case ir.ExprReturn, ir.ExprCast:
		return e.inferBodyType(ex.Value)
	case ir.ExprIf:
		if t := e.inferBodyType(ex.Then); t != nil {
			return t
		}
		return e.inferBodyType(ex.Else)
	case ir.ExprMatch:
		for _, arm := range ex.Arms {
			if t := e.inferBodyType(arm.Body); t != nil {
				return t
			}
		}
	case ir.ExprRecord:
		if ex.TypeName != "" {
			return ir.TNamed(ex.TypeName)
		}
	case ir.ExprTuple:
		elems := make([]*ir.Type, len(ex.Args))
		for i, a := range ex.Args {
			at := e.inferBodyType(a)
			if at == nil {
				return nil
			}
			elems[i] = at
		}
		return ir.TTuple(elems...)
	}
	return nil
}

func (e *emitter) bodyLooksLikeTwoTuple(ex *ir.Expr) (twoTuple bool, wrappedResult bool) {
	if ex == nil {
		return false, false
	}
	switch ex.Kind {
	case ir.ExprBlock:
		if ex.Body != nil {
			return e.bodyLooksLikeTwoTuple(ex.Body)
		}
		if ex.Value != nil {
			return e.bodyLooksLikeTwoTuple(ex.Value)
		}
	case ir.ExprReturn, ir.ExprCast:
		return e.bodyLooksLikeTwoTuple(ex.Value)
	case ir.ExprIf:
		if ok, res := e.bodyLooksLikeTwoTuple(ex.Then); ok {
			return ok, res
		}
		return e.bodyLooksLikeTwoTuple(ex.Else)
	case ir.ExprMatch:
		for _, arm := range ex.Arms {
			if ok, res := e.bodyLooksLikeTwoTuple(arm.Body); ok {
				return ok, res
			}
		}
	case ir.ExprResultOk:
		innerTuple, _ := e.bodyLooksLikeTwoTuple(ex.Value)
		return innerTuple, innerTuple
	case ir.ExprTuple:
		return len(ex.Args) == 2, false
	}
	return false, false
}

func (e *emitter) typesEqual(a, b *ir.Type) bool {
	return e.typesEqualSeen(a, b, map[string]bool{})
}

func (e *emitter) typesEqualSeen(a, b *ir.Type, seen map[string]bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind == ir.TypeNamed && b.Kind == ir.TypeNamed {
		if a.Name != "" && b.Name != "" {
			return a.Name == b.Name
		}
	}
	ra := e.resolveType(a)
	rb := e.resolveType(b)
	if ra == nil || rb == nil {
		return ra == rb
	}
	if a.Kind == ir.TypeNamed && b.Kind != ir.TypeNamed && rb.Kind != ir.TypeNamed {
		key := a.Name + "::" + rb.String()
		if seen[key] {
			return true
		}
		seen[key] = true
	}
	if b.Kind == ir.TypeNamed && a.Kind != ir.TypeNamed && ra.Kind != ir.TypeNamed {
		key := ra.String() + "::" + b.Name
		if seen[key] {
			return true
		}
		seen[key] = true
	}
	if ra.Kind != rb.Kind {
		return false
	}
	if ra.Kind == ir.TypeTuple {
		if len(ra.Elems) != len(rb.Elems) {
			return false
		}
		for i := range ra.Elems {
			if !e.typesEqualSeen(ra.Elems[i], rb.Elems[i], seen) {
				return false
			}
		}
		return true
	}
	return ra.String() == rb.String()
}
