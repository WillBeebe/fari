package emitotp

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (e *emitter) emitActorDefaults(out *strings.Builder) {
	for _, a := range e.prog.Actors {
		aMailbox := uint64(64)
		if a.MailboxLimit > 0 {
			aMailbox = a.MailboxLimit
		}
		aBackpressure := "reject"
		if a.Backpressure != "" {
			aBackpressure = string(a.Backpressure)
		}
		aSteps := uint64(4096)
		if a.Budget.MaxSteps > 0 {
			aSteps = a.Budget.MaxSteps
		}
		profileMaxPending := uint64(1024)
		if e.prog.Profile.MaxPendingTickets > 0 {
			profileMaxPending = uint64(e.prog.Profile.MaxPendingTickets)
		}
		aMaxPending := profileMaxPending
		if a.Budget.MaxPendingTickets > 0 && a.Budget.MaxPendingTickets < aMaxPending {
			aMaxPending = a.Budget.MaxPendingTickets
		}
		fmt.Fprintf(out, `actor_default_opts(%s) ->
    maps:merge(default_actor_opts(), #{
        actor => %s,
        capacity => %d,
        mailbox_limit => %d,
        backpressure => %s,
        per_sender_order => %t,
        restart_epoch_pin => %t,
        max_steps => %d,
        max_pending_tickets => %d
    });
`, otpAtom(a.Name), otpAtom(a.Name), aMailbox, aMailbox, otpAtom(aBackpressure), a.PerSenderOrder, a.RestartEpochPin, aSteps, aMaxPending)
	}
	out.WriteString("actor_default_opts(_) ->\n    default_actor_opts().\n\n")
}

func (e *emitter) emitActors(out *strings.Builder) {
	e.emitActorDefaults(out)
	e.emitProtocols(out)

	if len(e.prog.Actors) == 0 && e.prog.StateMachine == nil {
		out.WriteString("init_app_state(_Opts) -> #{}.\n\n")
		out.WriteString("sm_resume_cont(_ContId, _Caps, _Val) -> {err, <<\"no_state_machine\">>}.\n\n")
		out.WriteString("dispatch_app_turn(Event, State) ->\n    {#{status => <<\"rejected\">>, effect => <<\"none\">>, reason => <<\"no_handlers\">>, payload => maps:get(payload, Event, ok), receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State}.\n\n")
		return
	}

	// Emit init_app_state/1 and per-actor init/handlers.
	var initClauses []string
	var handlerClauses []string

	for _, a := range e.prog.Actors {
		e.vars = make(map[string]string)
		e.varTypes = make(map[string]*ir.Type)
		e.loopStack = nil
		initVal := "ok"
		if a.InitExpr != nil {
			initVal = e.expr(a.InitExpr, true)
		}
		aSan := sanitizeErlIdent(a.Name)
		fmt.Fprintf(out, "actor_%s_init() ->\n    %s.\n\n", aSan, initVal)
		initClauses = append(initClauses, fmt.Sprintf("init_app_state(#{actor := %s}) -> actor_%s_init()", otpAtom(a.Name), aSan))

		for _, h := range a.Handlers {
			e.vars = make(map[string]string)
			e.varTypes = make(map[string]*ir.Type)
			e.loopStack = nil
			e.earlyRet = false
			e.propCatch = false
			stVar := e.bind("state")
			if a.StateType != nil {
				e.varTypes["state"] = a.StateType
			}
			pName := h.ParamName
			if pName == "" {
				pName = "msg"
			}
			msgVar := e.bind(pName)
			if h.ParamType != nil {
				e.varTypes[pName] = h.ParamType
			} else if a.MessageType != nil {
				e.varTypes[pName] = a.MessageType
			}
			hBody := "ok"
			if h.Body != nil {
				hBody = e.expr(h.Body, true)
				if exprUsesComp(h.Body) {
					hBody = "fari_comp_scope(fun() -> " + hBody + " end)"
				}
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
			turnBody := e.emitTurnStateUpdate("            ", callExpr, "handle", true, a.StateType, a.ReplyType, nil, h.Body)
			if len(e.prog.Actors) == 1 {
				handlerClauses = append(handlerClauses, fmt.Sprintf("        {_, %s} ->\n%s", otpAtom(msgAtom), turnBody))
			} else {
				handlerClauses = append(handlerClauses, fmt.Sprintf("        {%s, %s} ->\n%s", otpAtom(a.Name), otpAtom(msgAtom), turnBody))
			}
		}
	}

	smFallback := ""
	if e.prog.StateMachine != nil {
		sm := e.prog.StateMachine
		initFn := e.funcs[sm.InitFn]
		initCall := fmt.Sprintf("f_%s()", sm.InitFn)
		if initFn != nil && len(initFn.Params) == 1 {
			initCall = fmt.Sprintf("f_%s(maps:get(input, _Opts, ok))", sm.InitFn)
		} else if initFn != nil && len(initFn.Params) >= 2 {
			initCall = fmt.Sprintf("f_%s(maps:get(input, _Opts, ok), #{max_steps => maps:get(max_steps, _Opts, 128), max_pending_tickets => maps:get(max_pending_tickets, _Opts, 4)})", sm.InitFn)
		}
		if initFn != nil {
			if rt := e.resolveType(initFn.Return); rt != nil && rt.Kind == ir.TypeResult {
				initCall = fmt.Sprintf("case %s of {ok, _SmInit} -> _SmInit; {err, _SmInitErr} -> erlang:error({fari_sm_init_failed, _SmInitErr}) end", initCall)
			}
		}
		initClauses = append(initClauses, fmt.Sprintf("init_app_state(_Opts) -> %s", initCall))

		stepFn := e.funcs[sm.StepFn]
		var stepCall string
		if stepFn != nil && len(stepFn.Params) >= 2 {
			stepCall = fmt.Sprintf("f_%s(maps:get(app_state, State), maps:get(payload, Event, Event))", sm.StepFn)
		} else if stepFn != nil && len(stepFn.Params) == 1 {
			if e.typesEqual(stepFn.Params[0].Type, sm.StateType) {
				stepCall = fmt.Sprintf("f_%s(maps:get(app_state, State))", sm.StepFn)
			} else {
				stepCall = fmt.Sprintf("f_%s(maps:get(payload, Event, Event))", sm.StepFn)
			}
		} else if stepFn != nil {
			stepCall = fmt.Sprintf("f_%s()", sm.StepFn)
		}
		if stepCall != "" {
			smUpdate := e.emitTurnStateUpdate("    ", stepCall, "step", false, sm.StateType, sm.ReplyType, stepFn.Return, stepFn.Body)
			fmt.Fprintf(out, `sm_step_turn(Event, State) ->
    put(fari_sm_new_tickets, []),
    {_SmReply0, _SmNext0} = begin
%s
    end,
    NewTks = case erase(fari_sm_new_tickets) of L when is_list(L) -> L; _ -> [] end,
    case maps:get(status, _SmReply0, undefined) of
        <<"accepted">> ->
            ActiveNow = count_all_active_tickets(maps:get(tickets, State, #{})),
            MaxPending = maps:get(max_pending_tickets, State, profile_max_pending_tickets()),
            case ActiveNow + length(NewTks) > MaxPending of
                true ->
                    lists:foreach(fun(Tk) -> catch fari_ticket_cancel(Tk) end, NewTks),
                    {#{status => <<"rejected">>, effect => <<"none">>, reason => <<"ticket_budget_exhausted">>,
                       active_tickets => ActiveNow, requested_tickets => length(NewTks),
                       max_pending_tickets => MaxPending,
                       app_state => maps:get(app_state, State),
                       receipt => maps:get(receipt, State) - 1,
                       revision => maps:get(revision, State) - 1,
                       epoch => maps:get(epoch, State),
                       steps_used => maps:get(steps_used, State) - 1,
                       tickets => maps:get(tickets, State)}, State};
                false ->
                    CurEp = maps:get(epoch, _SmNext0),
                    RecNum = maps:get(receipt, _SmNext0),
                    BaseId = maps:get(next_ticket_id, _SmNext0, 1),
                    {AddedIds, NextId1, Tks1} = lists:foldl(fun({fari_ticket, EffA, ContA, WPid, TRef}, {IdsA, TId, TsA}) ->
                        T = #{id => TId, worker => EffA, continuation => ContA, worker_pid => WPid, ref => TRef,
                              epoch => CurEp, request => RecNum, response => 0, status => active, failed => false, retired => false},
                        {[TId | IdsA], TId + 1, TsA#{TId => T}}
                    end, {[], BaseId, maps:get(tickets, _SmNext0, #{})}, NewTks),
                    SOut = _SmNext0#{next_ticket_id := NextId1, tickets := Tks1},
                    ROut = _SmReply0#{tickets := Tks1, ticket_ids => lists:reverse(AddedIds)},
                    {ROut, SOut}
            end;
        _ ->
            lists:foreach(fun(Tk) -> catch fari_ticket_cancel(Tk) end, NewTks),
            {_SmReply0, _SmNext0}
    end.

`, smUpdate)
			smFallback = "sm_step_turn(Event, State)"
		}

		// Emit StateMachine.Continuations clauses.
		if len(sm.Continuations) == 0 {
			out.WriteString("sm_resume_cont(_ContId, _Caps, _Val) -> {err, <<\"unknown_continuation\">>}.\n\n")
		} else {
			var contClauses []string
			for _, cont := range sm.Continuations {
				e.vars = make(map[string]string)
				e.varTypes = make(map[string]*ir.Type)
				e.loopStack = nil
				e.earlyRet = false
				e.propCatch = false
				var bindCaps []string
				for _, lf := range cont.LiveCaptures {
					cv := e.bind(lf.Name)
					if lf.Type != nil {
						e.varTypes[lf.Name] = lf.Type
					}
					bindCaps = append(bindCaps, fmt.Sprintf("    %s = maps:get(%s, _CapsMap)", cv, otpAtom(lf.Name)))
				}
				if cont.ResumeParam != "" {
					rv := e.bind(cont.ResumeParam)
					if cont.ResumeType != nil {
						e.varTypes[cont.ResumeParam] = cont.ResumeType
					}
					bindCaps = append(bindCaps, fmt.Sprintf("    %s = _ResumeVal", rv))
				}
				cBody := "ok"
				if cont.Body != nil {
					cBody = e.expr(cont.Body, true)
					if exprUsesComp(cont.Body) {
						cBody = "fari_comp_scope(fun() -> " + cBody + " end)"
					}
				}
				if e.propCatch {
					cBody = "try " + cBody + " catch throw:{fari_propagate, _PropErr} -> _PropErr end"
				}
				if e.earlyRet {
					cBody = "try " + cBody + " catch throw:{fari_return, _RetVal} -> _RetVal end"
				}
				prefix := ""
				if len(bindCaps) > 0 {
					prefix = strings.Join(bindCaps, ",\n") + ",\n    "
				}
				contClauses = append(contClauses, fmt.Sprintf("sm_resume_cont(%s, _CapsMap, _ResumeVal) ->\n%s{ok, %s}", otpBinary(cont.ID), prefix, cBody))
			}
			contClauses = append(contClauses, "sm_resume_cont(_ContId, _Caps, _Val) -> {err, <<\"unknown_continuation\">>}")
			out.WriteString(strings.Join(contClauses, ";\n") + ".\n\n")
		}
	} else {
		out.WriteString("sm_resume_cont(_ContId, _Caps, _Val) -> {err, <<\"no_state_machine\">>}.\n\n")
		initClauses = append(initClauses, fmt.Sprintf("init_app_state(_Opts) -> actor_%s_init()", sanitizeErlIdent(e.prog.Actors[0].Name)))
	}

	out.WriteString(strings.Join(initClauses, ";\n") + ".\n\n")
	if len(handlerClauses) == 0 && smFallback == "" {
		out.WriteString("dispatch_app_turn(Event, State) ->\n    {#{status => <<\"rejected\">>, effect => <<\"none\">>, reason => <<\"no_handlers\">>, payload => maps:get(payload, Event, ok), app_state => maps:get(app_state, State), receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State}.\n\n")
	} else if len(handlerClauses) == 0 {
		fmt.Fprintf(out, "dispatch_app_turn(Event, State) ->\n    %s.\n\n", smFallback)
	} else {
		defaultReject := `            {#{status => <<"rejected">>, effect => <<"none">>, reason => <<"unknown_handler">>, handler => _HandlerTag, payload => _Payload, app_state => maps:get(app_state, State), receipt => max(0, maps:get(receipt, State) - 1), revision => max(0, maps:get(revision, State) - 1), epoch => maps:get(epoch, State), steps_used => max(0, maps:get(steps_used, State) - 1), tickets => maps:get(tickets, State)}, State}`
		out.WriteString(`dispatch_app_turn(Event, State) ->
    _Payload = maps:get(payload, Event, ok),
    _Op = maps:get(op, Event, turn),
    _ActorName = maps:get(actor, State, undefined),
`)
		if smFallback != "" {
			fmt.Fprintf(out, `    _HasExplicitTag = maps:is_key(handler, Event) orelse maps:is_key(message, Event),
    case (_Op =:= step) orelse (_ActorName =:= undefined andalso (not _HasExplicitTag)) of
        true ->
            %s;
        false ->
`, smFallback)
		}
		out.WriteString(`    {_HandlerTag, _HandlerArg} = case maps:find(handler, Event) of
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
    case {_ActorName, _HandlerTag} of
`)
		out.WriteString(strings.Join(handlerClauses, ";\n") + ";\n")
		fmt.Fprintf(out, "        _ ->\n%s\n    end", defaultReject)
		if smFallback != "" {
			out.WriteString("\n    end.\n\n")
		} else {
			out.WriteString(".\n\n")
		}
	}
}

func (e *emitter) emitProtocols(out *strings.Builder) {
	if len(e.prog.Protocols) == 0 {
		return
	}
	for _, pr := range e.prog.Protocols {
		pSan := sanitizeErlIdent(pr.Name)
		fmt.Fprintf(out, "proto_%s_initial() -> %s.\n", pSan, otpAtom(pr.InitialState))
		if len(pr.Terminals) == 0 {
			fmt.Fprintf(out, "proto_%s_is_terminal(_) -> false.\n", pSan)
		} else {
			var tChecks []string
			for _, termS := range pr.Terminals {
				tChecks = append(tChecks, fmt.Sprintf("proto_%s_is_terminal(%s) -> true", pSan, otpAtom(termS)))
			}
			tChecks = append(tChecks, fmt.Sprintf("proto_%s_is_terminal(_) -> false", pSan))
			out.WriteString(strings.Join(tChecks, ";\n") + ".\n")
		}
		var stepClauses []string
		for _, tr := range pr.Transitions {
			stepClauses = append(stepClauses, fmt.Sprintf("proto_%s_step(%s, %s, %s, %s) -> {ok, %s}",
				pSan, otpAtom(tr.From), otpAtom(tr.Sender), otpAtom(tr.Receiver), otpAtom(tr.MessageName), otpAtom(tr.To)))
		}
		stepClauses = append(stepClauses, fmt.Sprintf("proto_%s_step(_, _, _, _) -> {err, <<\"invalid_protocol_transition\">>}", pSan))
		out.WriteString(strings.Join(stepClauses, ";\n") + ".\n\n")
	}
}

func exprUsesComp(ex *ir.Expr) bool {
	if ex == nil {
		return false
	}
	used := false
	ir.WalkExpr(ex, func(cur *ir.Expr) bool {
		if cur == nil {
			return false
		}
		if cur.Kind == ir.ExprCompensate {
			used = true
			return false
		}
		for _, st := range cur.Stmts {
			if st != nil && st.Kind == ir.StmtDeferCompensate {
				used = true
				return false
			}
		}
		return !used
	})
	return used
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
// Per Decision #339, an actor handler returning an OUTER Result::Err fails the turn
// without committing state or disclosing raw values, terminating via OTP supervision.
func (e *emitter) emitTurnStateUpdate(indent, callExpr, effectAtom string, isActorHandler bool, stateType, replyType, declaredRet *ir.Type, body *ir.Expr) string {
	kind := e.classifyTurnReturn(stateType, replyType, declaredRet, body)
	replyExpr := func(rawVar, nextVar, replyVar string) string {
		return fmt.Sprintf(`%s{#{status => <<"accepted">>, effect => <<"%s">>, reply => %s, reply_value => %s, app_state => %s, receipt => maps:get(receipt, State), revision => maps:get(revision, State), epoch => maps:get(epoch, State), steps_used => maps:get(steps_used, State), tickets => maps:get(tickets, State)}, State#{app_state := %s}}`,
			indent, effectAtom, rawVar, replyVar, nextVar, nextVar)
	}
	errExpr := func(errVar string) string {
		if isActorHandler {
			return fmt.Sprintf(`%s{fari_actor_fail, handler_err}`, indent)
		}
		return fmt.Sprintf(`%s{#{status => <<"rejected">>, effect => <<"none">>, reason => <<"handler_error">>, error => %s, app_state => maps:get(app_state, State), receipt => max(0, maps:get(receipt, State) - 1), revision => max(0, maps:get(revision, State) - 1), epoch => maps:get(epoch, State), steps_used => max(0, maps:get(steps_used, State) - 1), tickets => maps:get(tickets, State)}, State}`,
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
		if isActorHandler {
			errVar = "_"
		}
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
		if isActorHandler {
			errVar = "_"
		}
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
		// Runtime fallback when handler/step body lacks explicit return type:
		// handle outer {ok, Inner}/{err, E} first, then verify candidate state via typeCheckExpr.
		unwrappedVar := e.freshVar("UnwRes")
		errVar := e.freshVar("DynErr")
		if isActorHandler {
			errVar = "_"
		}
		if stateType == nil {
			return fmt.Sprintf("%s%s = %s,\n%scase %s of\n%s    {err, %s} ->\n%s;\n%s    {ok, %s} ->\n%s;\n%s    %s ->\n%s\n%send",
				indent, rawVar, callExpr,
				indent, rawVar,
				indent, errVar, errExpr(errVar),
				indent, unwrappedVar, replyExpr(unwrappedVar, unwrappedVar, unwrappedVar),
				indent, unwrappedVar, replyExpr(unwrappedVar, unwrappedVar, unwrappedVar),
				indent)
		}
		prevVar := e.freshVar("PrevApp")
		candVar := e.freshVar("CandSt")
		checkVar := e.freshVar("CheckSt")
		c1Var := e.freshVar("Cand1")
		stCheck := e.typeCheckExpr(candVar, stateType, map[string]bool{})
		resSt := e.resolveType(stateType)
		isTupleState := resSt != nil && resSt.Kind == ir.TypeTuple && len(resSt.Elems) == 2
		var matchInner string
		if isTupleState {
			matchInner = fmt.Sprintf(`%s        %s = fun(%s) -> %s end,
%s        {%s, %s} = case %s(%s) of
%s            true -> {%s, %s};
%s            false ->
%s                case is_tuple(%s) andalso tuple_size(%s) =:= 2 of
%s                    true ->
%s                        %s = element(1, %s),
%s                        case %s(%s) of true -> {%s, element(2, %s)}; false -> {%s, %s} end;
%s                    false -> {%s, %s}
%s                end
%s        end,
%s`,
				indent, checkVar, candVar, stCheck,
				indent, nextVar, repVar, checkVar, unwrappedVar,
				indent, unwrappedVar, unwrappedVar,
				indent,
				indent, unwrappedVar, unwrappedVar,
				indent,
				indent, c1Var, unwrappedVar,
				indent, checkVar, c1Var, c1Var, unwrappedVar, prevVar, unwrappedVar,
				indent, prevVar, unwrappedVar,
				indent,
				indent,
				replyExpr(unwrappedVar, nextVar, repVar))
		} else {
			matchInner = fmt.Sprintf(`%s        %s = fun(%s) -> %s end,
%s        {%s, %s} = case is_tuple(%s) andalso tuple_size(%s) =:= 2 of
%s            true ->
%s                %s = element(1, %s),
%s                case %s(%s) of
%s                    true -> {%s, element(2, %s)};
%s                    false -> case %s(%s) of true -> {%s, %s}; false -> {%s, %s} end
%s                end;
%s            false ->
%s                case %s(%s) of true -> {%s, %s}; false -> {%s, %s} end
%s        end,
%s`,
				indent, checkVar, candVar, stCheck,
				indent, nextVar, repVar, unwrappedVar, unwrappedVar,
				indent,
				indent, c1Var, unwrappedVar,
				indent, checkVar, c1Var,
				indent, c1Var, unwrappedVar,
				indent, checkVar, unwrappedVar, unwrappedVar, unwrappedVar, prevVar, unwrappedVar,
				indent,
				indent,
				indent, checkVar, unwrappedVar, unwrappedVar, unwrappedVar, prevVar, unwrappedVar,
				indent,
				replyExpr(unwrappedVar, nextVar, repVar))
		}
		return fmt.Sprintf("%s%s = maps:get(app_state, State),\n%s%s = %s,\n%scase %s of\n%s    {err, %s} ->\n%s;\n%s    {ok, %s} ->\n%s;\n%s    %s ->\n%s\n%send",
			indent, prevVar,
			indent, rawVar, callExpr,
			indent, rawVar,
			indent, errVar, errExpr(errVar),
			indent, unwrappedVar, matchInner,
			indent, unwrappedVar, matchInner,
			indent)
	}
}

func (e *emitter) classifyTurnReturn(stateType, replyType, declaredRet *ir.Type, body *ir.Expr) actorTurnReturnKind {
	retT := declaredRet
	if retT == nil || retT.Kind == ir.TypeNever {
		retT = e.inferBodyType(body)
	}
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
	if ex.Type != nil && ex.Type.Kind != ir.TypeNever {
		return ex.Type
	}
	switch ex.Kind {
	case ir.ExprBlock:
		if ex.Body != nil {
			if t := e.inferBodyType(ex.Body); t != nil && t.Kind != ir.TypeNever {
				return t
			}
		}
		if ex.Value != nil {
			if t := e.inferBodyType(ex.Value); t != nil && t.Kind != ir.TypeNever {
				return t
			}
		}
		if t := e.inferReturnTypeInStmts(ex.Stmts); t != nil {
			return t
		}
	case ir.ExprReturn, ir.ExprCast:
		return e.inferBodyType(ex.Value)
	case ir.ExprResultOk:
		if inner := e.inferBodyType(ex.Value); inner != nil {
			return ir.TResult(inner, nil)
		}
	case ir.ExprIf:
		if t := e.inferBodyType(ex.Then); t != nil && t.Kind != ir.TypeNever {
			return t
		}
		return e.inferBodyType(ex.Else)
	case ir.ExprMatch:
		for _, arm := range ex.Arms {
			if t := e.inferBodyType(arm.Body); t != nil && t.Kind != ir.TypeNever {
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

func (e *emitter) inferReturnTypeInStmts(stmts []*ir.Stmt) *ir.Type {
	for _, st := range stmts {
		if st == nil {
			continue
		}
		switch st.Kind {
		case ir.StmtReturn:
			if t := e.inferBodyType(st.Value); t != nil && t.Kind != ir.TypeNever {
				return t
			}
		case ir.StmtIf:
			if t := e.inferReturnTypeInStmts(st.Then); t != nil {
				return t
			}
			if t := e.inferReturnTypeInStmts(st.Else); t != nil {
				return t
			}
		case ir.StmtMatch:
			for _, arm := range st.Arms {
				if t := e.inferBodyType(arm.Body); t != nil && t.Kind != ir.TypeNever {
					return t
				}
			}
		case ir.StmtRepeat:
			if t := e.inferReturnTypeInStmts(st.Body); t != nil {
				return t
			}
		case ir.StmtExpr:
			if t := e.inferReturnTypeInExpr(st.Expr); t != nil {
				return t
			}
		}
	}
	return nil
}

func (e *emitter) inferReturnTypeInExpr(ex *ir.Expr) *ir.Type {
	if ex == nil {
		return nil
	}
	var found *ir.Type
	ir.WalkExpr(ex, func(cur *ir.Expr) bool {
		if found != nil || cur == nil {
			return false
		}
		if cur.Kind == ir.ExprMakeClosure {
			return false
		}
		if cur.Kind == ir.ExprReturn {
			if t := e.inferBodyType(cur.Value); t != nil && t.Kind != ir.TypeNever {
				found = t
				return false
			}
		}
		for _, st := range cur.Stmts {
			if t := e.inferReturnTypeInStmts([]*ir.Stmt{st}); t != nil {
				found = t
				return false
			}
		}
		return true
	})
	return found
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
