package emitotp

import "strings"

func (e *emitter) emitHelperP3Lib(out *strings.Builder) {
	out.WriteString(`
%% --- Effects, Tickets, Actors & P3 Orchestration Helpers ---
-compile({nowarn_unused_function, [
    fari_capture_pd/0, fari_restore_pd/1, fari_cap_allowed/1, fari_ticket_allowed/1, fari_inherit_host/1,
    fari_with_effect_handler/2, fari_with_effect_handler/3,
    fari_perform/8, fari_perform_ticket/9, fari_ticket_loop/3,
    fari_ticket_await/2, fari_ticket_poll/1, fari_ticket_cancel/1, fari_reconcile/4,
    fari_spawn/2, fari_unwrap_actor/1, fari_send/5, fari_ask/6, fari_cancel/1,
    fari_deadline_at/1, fari_rem_ms/1,
    fari_select/6, fari_select_poll/5, fari_select_scan/7, fari_select_wait/5, fari_select_unsub/2, fari_select_fail/4,
    fari_deadline/6, fari_deadline_state/7, fari_deadline_wrap/2, fari_deadline_timeout/3,
    fari_retry/5, fari_retry_state/6, fari_retry_delay/2, fari_retry_is_retryable/2, fari_retry_loop/6, fari_retry_state_loop/7,
    fari_race/4, fari_race_wait/7, fari_next_branch/4, fari_join/5, fari_join_wait/8,
    fari_quorum/8, fari_quorum_wait/12, fari_retire_workers/2, fari_drain_tag/1
]}).

fari_capture_pd() ->
    {
        get(fari_effect_handler),
        get(fari_capabilities),
        get(fari_reconcile_handler),
        get(fari_max_calls),
        get(fari_effect_calls)
    }.

fari_restore_pd({EH, Caps, RH, MaxC, Calls}) ->
    case EH of undefined -> erase(fari_effect_handler); _ -> put(fari_effect_handler, EH) end,
    case Caps of undefined -> erase(fari_capabilities); _ -> put(fari_capabilities, Caps) end,
    case RH of undefined -> erase(fari_reconcile_handler); _ -> put(fari_reconcile_handler, RH) end,
    case MaxC of undefined -> erase(fari_max_calls); _ -> put(fari_max_calls, MaxC) end,
    case Calls of undefined -> erase(fari_effect_calls); _ -> put(fari_effect_calls, Calls) end,
    ok.

%% A server started inside with_effect_handler uses that host, unless its options name one.
fari_inherit_host(Opts) ->
    lists:foldl(fun({Key, PDKey}, Acc) ->
        case get(PDKey) of
            undefined -> Acc;
            V -> maps:merge(#{Key => V}, Acc)
        end
    end, Opts, [{effect_handler, fari_effect_handler}, {capabilities, fari_capabilities},
                {reconcile_handler, fari_reconcile_handler}]).

fari_with_effect_handler(Handler, Fun) ->
    fari_with_effect_handler(Handler, #{}, Fun).

fari_with_effect_handler(Handler, Caps, Fun) when is_list(Caps), is_function(Fun, 0) ->
    fari_with_effect_handler(Handler, #{capabilities => Caps}, Fun);
fari_with_effect_handler(Handler, Opts, Fun) when is_map(Opts), is_function(Fun, 0) ->
    Saved = fari_capture_pd(),
    put(fari_effect_handler, Handler),
    case maps:find(capabilities, Opts) of
        {ok, Caps} -> put(fari_capabilities, Caps);
        error -> ok
    end,
    case maps:find(reconcile_handler, Opts) of
        {ok, RH} -> put(fari_reconcile_handler, RH);
        error -> ok
    end,
    try Fun()
    after fari_restore_pd(Saved)
    end.

fari_cap_allowed(<<>>) -> true;
fari_cap_allowed(Cap) ->
    case get(fari_capabilities) of
        undefined -> true;
        M when is_map(M) -> maps:get(Cap, M, false) =:= true;
        L when is_list(L) -> lists:member(Cap, L);
        _ -> false
    end.

fari_perform(Eff, Cap, ReqVal, MaxReqB, MaxResB, DeadlineMS, _Delivery, _Idemp) ->
    case fari_cap_allowed(Cap) of
        false -> erlang:error({fari_effect_error, Eff, missing_capability});
        true -> ok
    end,
    ReqSize = try byte_size(iolist_to_binary(json:encode(fari_to_json_term(ReqVal))))
              catch _:_ -> byte_size(term_to_binary(ReqVal)) end,
    case MaxReqB > 0 andalso ReqSize > MaxReqB of
        true -> erlang:error({fari_effect_error, Eff, request_too_large});
        false -> ok
    end,
    Handler = get(fari_effect_handler),
    case Handler of
        undefined -> erlang:error({fari_effect_error, Eff, missing_effect_handler});
        _ ->
            Invoke = fun() ->
                if
                    is_function(Handler, 2) -> Handler(Eff, ReqVal);
                    is_function(Handler, 3) -> Handler(Eff, Cap, ReqVal);
                    true -> erlang:error({fari_effect_error, Eff, invalid_effect_handler})
                end
            end,
            Raw = case DeadlineMS > 0 of
                true ->
                    Parent = self(),
                    ParentPD = fari_capture_pd(),
                    DRef = make_ref(),
                    {DPid, DMRef} = spawn_monitor(fun() ->
                        PM = monitor(process, Parent),
                        fari_restore_pd(ParentPD),
                        try Invoke() of
                            R0 ->
                                demonitor(PM, [flush]),
                                Parent ! {DRef, {ok_ret, R0}}
                        catch
                            C0:R1:S0 ->
                                demonitor(PM, [flush]),
                                Parent ! {DRef, {err_ret, C0, R1, S0}}
                        end
                    end),
                    receive
                        {DRef, {ok_ret, R0}} ->
                            demonitor(DMRef, [flush]),
                            R0;
                        {DRef, {err_ret, C0, R1, S0}} ->
                            demonitor(DMRef, [flush]),
                            erlang:raise(C0, R1, S0);
                        {'DOWN', DMRef, process, DPid, DownR} ->
                            erlang:error({fari_effect_error, Eff, DownR})
                    after DeadlineMS ->
                        demonitor(DMRef, [flush]),
                        exit(DPid, kill),
                        receive {DRef, _} -> ok after 0 -> ok end,
                        erlang:error({fari_effect_error, Eff, timeout})
                    end;
                false ->
                    Invoke()
            end,
            Val = case Raw of
                {ok, R} -> R;
                {err, ErrR} -> erlang:error({fari_effect_error, Eff, ErrR});
                {error, ErrR} -> erlang:error({fari_effect_error, Eff, ErrR});
                Direct -> Direct
            end,
            ResSize = try byte_size(iolist_to_binary(json:encode(fari_to_json_term(Val))))
                      catch _:_ -> byte_size(term_to_binary(Val)) end,
            case MaxResB > 0 andalso ResSize > MaxResB of
                true -> erlang:error({fari_effect_error, Eff, result_too_large});
                false -> Val
            end
    end.

%% With neither a handler nor a capability list there is no host to authorize the effect.
fari_ticket_allowed(Cap) ->
    case Cap =/= <<>> andalso get(fari_effect_handler) =:= undefined
             andalso get(fari_capabilities) =:= undefined of
        true -> false;
        false -> fari_cap_allowed(Cap)
    end.

fari_perform_ticket(Eff, Cap, ReqVal, MaxReqB, MaxResB, DeadlineMS, Delivery, Idemp, ContID) ->
    case fari_ticket_allowed(Cap) of
        false -> erlang:error({fari_effect_error, Eff, missing_capability});
        true -> ok
    end,
    ParentPD = fari_capture_pd(),
    Parent = self(),
    Ref = make_ref(),
    WPid = spawn(fun() ->
        PMRef = monitor(process, Parent),
        Self = self(),
        RunnerPid = spawn(fun() ->
            fari_restore_pd(ParentPD),
            Outcome = try {ok, fari_perform(Eff, Cap, ReqVal, MaxReqB, MaxResB, DeadlineMS, Delivery, Idemp)}
                      catch _Class:Reason -> {err, Reason} end,
            Self ! {runner_done, Ref, Outcome}
        end),
        RMRef = monitor(process, RunnerPid),
        fari_ticket_loop(Ref, pending, #{parent_ref => PMRef, waiters => [], cont => ContID, runner => RunnerPid, runner_ref => RMRef})
    end),
    Tk = {fari_ticket, Eff, ContID, WPid, Ref},
    case get(fari_sm_new_tickets) of
        L when is_list(L) -> put(fari_sm_new_tickets, L ++ [Tk]);
        _ -> ok
    end,
    Tk.

fari_ticket_loop(_Ref, cancelled, _Meta) -> ok;
fari_ticket_loop(Ref, State, #{parent_ref := PMRef, waiters := Waiters} = Meta) ->
    RMRef = maps:get(runner_ref, Meta, undefined),
    Runner = maps:get(runner, Meta, undefined),
    receive
        {'DOWN', PMRef, process, _, _} ->
            case is_pid(Runner) of true -> exit(Runner, kill); false -> ok end,
            ok;
        {runner_done, Ref, Outcome} ->
            lists:foreach(fun
                ({select, From, SRef}) -> From ! {fari_select_ready, SRef, Ref, Outcome};
                ({await, From, QRef}) -> From ! {fari_ticket_reply, QRef, Outcome}
            end, Waiters),
            fari_ticket_loop(Ref, {done, Outcome}, Meta#{waiters := []});
        {'DOWN', RMRef, process, _, Reason} when State =:= pending, Reason =/= normal ->
            Outcome = {err, Reason},
            lists:foreach(fun
                ({select, From, SRef}) -> From ! {fari_select_ready, SRef, Ref, Outcome};
                ({await, From, QRef}) -> From ! {fari_ticket_reply, QRef, Outcome}
            end, Waiters),
            fari_ticket_loop(Ref, {done, Outcome}, Meta#{waiters := []});
        {cancel, Ref} ->
            case is_pid(Runner) of true -> exit(Runner, kill); false -> ok end,
            lists:foreach(fun
                ({select, From, SRef}) -> From ! {fari_select_ready, SRef, Ref, {err, cancelled}};
                ({await, From, QRef}) -> From ! {fari_ticket_reply, QRef, {err, cancelled}}
            end, Waiters),
            ok;
        {await, Ref, From, QRef} ->
            case State of
                {done, Outcome} ->
                    From ! {fari_ticket_reply, QRef, Outcome},
                    fari_ticket_loop(Ref, State, Meta);
                _ ->
                    fari_ticket_loop(Ref, State, Meta#{waiters := [{await, From, QRef} | Waiters]})
            end;
        {poll, Ref, From, QRef} ->
            case State of
                {done, Outcome} -> From ! {fari_ticket_poll, QRef, {ready, Outcome}};
                _ -> From ! {fari_ticket_poll, QRef, pending}
            end,
            fari_ticket_loop(Ref, State, Meta);
        {sub, Ref, From, SRef} ->
            case State of
                {done, Outcome} ->
                    From ! {fari_select_ready, SRef, Ref, Outcome},
                    fari_ticket_loop(Ref, State, Meta);
                _ ->
                    fari_ticket_loop(Ref, State, Meta#{waiters := [{select, From, SRef} | Waiters]})
            end
    end.

fari_ticket_await({fari_ticket, _Eff, _Cont, Pid, Ref}, TimeoutMS) ->
    QRef = make_ref(),
    MRef = monitor(process, Pid),
    Pid ! {await, Ref, self(), QRef},
    receive
        {fari_ticket_reply, QRef, Outcome} ->
            demonitor(MRef, [flush]),
            Outcome;
        {'DOWN', MRef, process, Pid, Reason} ->
            {err, Reason}
    after TimeoutMS ->
        demonitor(MRef, [flush]),
        {err, timeout}
    end;
fari_ticket_await(_, _) -> {err, invalid_ticket}.

fari_ticket_poll({fari_ticket, _Eff, _Cont, Pid, Ref}) ->
    QRef = make_ref(),
    MRef = monitor(process, Pid),
    Pid ! {poll, Ref, self(), QRef},
    receive
        {fari_ticket_poll, QRef, Res} ->
            demonitor(MRef, [flush]),
            Res;
        {'DOWN', MRef, process, Pid, _Reason} ->
            {ready, {err, down}}
    after 1000 ->
        demonitor(MRef, [flush]),
        pending
    end;
fari_ticket_poll(_) -> {ready, {err, invalid_ticket}}.

fari_ticket_cancel({fari_ticket, _Eff, _Cont, Pid, Ref}) ->
    Pid ! {cancel, Ref},
    ok;
fari_ticket_cancel(_) -> erlang:error({fari_cancel_error, invalid_ticket}).

fari_reconcile(Tk, OpID, OutKind, ErrVal) ->
    case Tk of
        {fari_ticket, Eff, _Cont, _Pid, _Ref} ->
            AwaitRes = fari_ticket_await(Tk, 5000),
            Resolved = case AwaitRes of
                {ok, V} -> {ok, V};
                {err, _} ->
                    case get(fari_reconcile_handler) of
                        RH when is_function(RH, 2) ->
                            case RH(Eff, OpID) of
                                {ok, RV} -> {ok, RV};
                                {err, RE} -> {err, RE};
                                Direct -> {ok, Direct}
                            end;
                        RH when is_function(RH, 3) ->
                            case RH(Tk, Eff, OpID) of
                                {ok, RV} -> {ok, RV};
                                {err, RE} -> {err, RE};
                                Direct -> {ok, Direct}
                            end;
                        _ ->
                            {err, ErrVal}
                    end
            end,
            case OutKind of
                result -> Resolved;
                option -> case Resolved of {ok, V2} -> {some, V2}; {err, _} -> none end;
                plain -> case Resolved of {ok, V2} -> V2; {err, R2} -> erlang:error({fari_reconcile_failed, R2}) end
            end;
        _ ->
            erlang:error({fari_reconcile_failed, invalid_ticket})
    end.

fari_spawn(ActorName, InitOpt) ->
    Base = #{actor => ActorName},
    Opts = case InitOpt of
        {init_val, V} -> Base#{init_state => V};
        _ -> Base
    end,
    case start_link(1, Opts) of
        {ok, Pid} -> {actor_ref, Pid, 1, ActorName};
        {error, Reason} -> erlang:error({fari_spawn_failed, ActorName, Reason})
    end.

fari_unwrap_actor({actor_ref, Pid, Epoch, _Name}) -> {Pid, Epoch};
fari_unwrap_actor(Pid) when is_pid(Pid) -> {Pid, undefined};
fari_unwrap_actor(Other) -> erlang:error({fari_invalid_actor_ref, Other}).

fari_send(Target, HandlerOpt, Msg, WrapResult, ErrVal) ->
    try fari_unwrap_actor(Target) of
        {Pid, Epoch} ->
            Ev0 = #{op => submit, payload => Msg, notify_ready => true},
            Ev1 = case HandlerOpt of undefined -> Ev0; _ -> Ev0#{handler => HandlerOpt} end,
            Ev2 = case Epoch of undefined -> Ev1; _ -> Ev1#{epoch => Epoch} end,
            case send_request(Pid, Ev2) of
                {error, Reason} ->
                    case WrapResult of
                        true -> {err, ErrVal};
                        false -> erlang:error({fari_send_failed, Reason})
                    end;
                _ReqId ->
                    case WrapResult of true -> {ok, ok}; false -> ok end
            end
    catch error:Reason ->
        case WrapResult of
            true -> {err, ErrVal};
            false -> erlang:error(Reason)
        end
    end.

fari_ask(Target, HandlerOpt, Msg, TimeoutMS, WrapResult, ErrVal) ->
    try fari_unwrap_actor(Target) of
        {Pid, Epoch} ->
            Ev0 = #{op => submit, payload => Msg},
            Ev1 = case HandlerOpt of undefined -> Ev0; _ -> Ev0#{handler => HandlerOpt} end,
            Ev2 = case Epoch of undefined -> Ev1; _ -> Ev1#{epoch => Epoch} end,
            case request(Pid, Ev2, TimeoutMS) of
                {reply, {ok, #{status := <<"accepted">>} = Rep}} ->
                    Val = maps:get(reply_value, Rep, maps:get(reply, Rep, ok)),
                    case WrapResult of true -> {ok, Val}; false -> Val end;
                {reply, {ok, #{status := <<"rejected">>} = Rep}} ->
                    Reason = maps:get(reason, Rep, <<"rejected">>),
                    ErrPayload = maps:get(error, Rep, Reason),
                    case WrapResult of true -> {err, ErrVal}; false -> erlang:error({fari_ask_rejected, ErrPayload}) end;
                {reply, {ok, #{reason := Reason}}} ->
                    case WrapResult of true -> {err, ErrVal}; false -> erlang:error({fari_ask_rejected, Reason}) end;
                {reply, {error, Reason}} ->
                    case WrapResult of true -> {err, ErrVal}; false -> erlang:error({fari_ask_failed, Reason}) end;
                {error, Reason} ->
                    case WrapResult of true -> {err, ErrVal}; false -> erlang:error({fari_ask_failed, Reason}) end;
                timeout ->
                    case WrapResult of true -> {err, ErrVal}; false -> erlang:error(timeout) end
            end
    catch error:Reason ->
        case WrapResult of
            true -> {err, ErrVal};
            false -> erlang:error(Reason)
        end
    end.

fari_cancel({actor_ref, Pid, _Epoch, _Name}) when is_pid(Pid) ->
    catch stop(Pid),
    ok;
fari_cancel(Pid) when is_pid(Pid) ->
    catch stop(Pid),
    ok;
fari_cancel({fari_ticket, _, _, _, _} = Tk) ->
    fari_ticket_cancel(Tk);
fari_cancel(Other) ->
    erlang:error({fari_cancel_error, Other}).

fari_deadline_at(infinity) -> infinity;
fari_deadline_at(MS) when is_integer(MS) -> erlang:monotonic_time(millisecond) + max(0, MS).

fari_rem_ms(infinity) -> infinity;
fari_rem_ms(DeadlineAt) -> max(0, DeadlineAt - erlang:monotonic_time(millisecond)).

fari_select(Arms, DeadlineMS, ElseFn, TieBreak, WrapResult, ErrVal) ->
    Indexed = [{Idx, Name, SrcFn(), BodyFn} || {Idx, Name, SrcFn, BodyFn} <- Arms],
    Ordered = case TieBreak of
        name -> lists:sort(fun({_, NA, _, _}, {_, NB, _, _}) -> NA =< NB end, Indexed);
        _ -> Indexed
    end,
    lists:foreach(fun({_, _, Src, _}) ->
        case Src of
            {fari_ticket, _, _, _, _} -> ok;
            {actor_ref, P, _, _} when is_pid(P) -> ok;
            P when is_pid(P) -> ok;
            _ -> erlang:error({fari_select_error, invalid_source, Src})
        end
    end, Ordered),
    DeadlineAt = fari_deadline_at(DeadlineMS),
    fari_select_poll(Ordered, DeadlineAt, ElseFn, WrapResult, ErrVal).

fari_select_poll([], _DeadlineAt, ElseFn, WrapResult, ErrVal) ->
    fari_select_fail(no_ready_arm, ElseFn, WrapResult, ErrVal);
fari_select_poll(ActiveArms, DeadlineAt, ElseFn, WrapResult, ErrVal) ->
    fari_select_scan(ActiveArms, ActiveArms, [], DeadlineAt, ElseFn, WrapResult, ErrVal).

fari_select_scan([], _All, NextRemaining, DeadlineAt, ElseFn, WrapResult, ErrVal) ->
    case NextRemaining of
        [] -> fari_select_fail(no_ready_arm, ElseFn, WrapResult, ErrVal);
        _ ->
            case ElseFn of
                undefined ->
                    SRef = make_ref(),
                    WaitMap = lists:foldl(fun({Idx, _N, Src, BodyFn}, Acc) ->
                        case Src of
                            {fari_ticket, _, _, Pid, TRef} ->
                                Pid ! {sub, TRef, self(), SRef},
                                Acc#{TRef => {Idx, ticket, Src, BodyFn}};
                            _ ->
                                {Pid, _} = fari_unwrap_actor(Src),
                                try gen_server:call(Pid, {select_sub, SRef, self()}, 1000) of
                                    ok -> Acc#{Pid => {Idx, actor, Src, BodyFn}}
                                catch exit:_ -> Acc
                                end
                        end
                    end, #{}, NextRemaining),
                    fari_select_wait(SRef, WaitMap, DeadlineAt, {ElseFn, WrapResult}, ErrVal);
                _ ->
                    ElseFn()
            end
    end;
fari_select_scan([{Idx, Name, Src, BodyFn} | Rest], All, Acc, DeadlineAt, ElseFn, WrapResult, ErrVal) ->
    Ready = case Src of
        {fari_ticket, _, _, _, _} ->
            case fari_ticket_poll(Src) of
                {ready, {ok, V}} -> {ok, V};
                {ready, {err, _}} -> dead;
                pending -> pending
            end;
        _ ->
            {Pid, _} = fari_unwrap_actor(Src),
            try gen_server:call(Pid, pop_ready, 1000) of
                {ready, V} -> {ok, V};
                empty -> pending
            catch exit:_ -> dead
            end
    end,
    case Ready of
        {ok, Val} ->
            try BodyFn(Val) of
                Res -> Res
            catch throw:fari_select_skip ->
                NextAcc = case Src of
                    {fari_ticket, _, _, _, _} -> Acc;
                    _ -> Acc ++ [{Idx, Name, Src, BodyFn}]
                end,
                fari_select_scan(Rest, All, NextAcc, DeadlineAt, ElseFn, WrapResult, ErrVal)
            end;
        pending ->
            fari_select_scan(Rest, All, Acc ++ [{Idx, Name, Src, BodyFn}], DeadlineAt, ElseFn, WrapResult, ErrVal);
        dead ->
            fari_select_scan(Rest, All, Acc, DeadlineAt, ElseFn, WrapResult, ErrVal)
    end.

fari_select_wait(SRef, WaitMap, _DeadlineAt, {ElseFn, WrapResult}, ErrVal) when map_size(WaitMap) =:= 0 ->
    fari_select_unsub(SRef, WaitMap),
    fari_select_fail(no_ready_arm, ElseFn, WrapResult, ErrVal);
fari_select_wait(SRef, WaitMap, DeadlineAt, {ElseFn, WrapResult}, ErrVal) ->
    RemMS = fari_rem_ms(DeadlineAt),
    receive
        {fari_select_ready, SRef, SrcKey, Payload} ->
            Val = case Payload of
                {ok, PV} -> PV;
                {err, _} -> '$fari_skip_err';
                Direct -> Direct
            end,
            case {Val, maps:find(SrcKey, WaitMap)} of
                {'$fari_skip_err', {ok, {_, ticket, _, _}}} ->
                    fari_select_wait(SRef, maps:remove(SrcKey, WaitMap), DeadlineAt, {ElseFn, WrapResult}, ErrVal);
                {_, {ok, {_Idx, Kind, _Src, BodyFn}}} ->
                    try BodyFn(Val) of
                        Res ->
                            fari_select_unsub(SRef, WaitMap),
                            Res
                    catch throw:fari_select_skip ->
                        NextMap = case Kind of ticket -> maps:remove(SrcKey, WaitMap); actor -> WaitMap end,
                        fari_select_wait(SRef, NextMap, DeadlineAt, {ElseFn, WrapResult}, ErrVal)
                    end;
                _ ->
                    fari_select_wait(SRef, WaitMap, DeadlineAt, {ElseFn, WrapResult}, ErrVal)
            end
    after RemMS ->
        fari_select_unsub(SRef, WaitMap),
        fari_select_fail(timeout, ElseFn, WrapResult, ErrVal)
    end.

fari_select_unsub(SRef, WaitMap) ->
    maps:foreach(fun
        (_Key, {_Idx, actor, Src, _}) ->
            try {Pid, _} = fari_unwrap_actor(Src), gen_server:cast(Pid, {select_unsub, SRef})
            catch _:_ -> ok end;
        (_, _) -> ok
    end, WaitMap),
    ok.

fari_select_fail(Reason, ElseFn, WrapResult, ErrVal) ->
    case ElseFn of
        undefined ->
            case WrapResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_select_error, Reason})
            end;
        _ ->
            ElseFn()
    end.

fari_deadline_wrap(Res, option) -> {some, Res};
fari_deadline_wrap(Res, result) -> {ok, Res};
fari_deadline_wrap(Res, _) -> Res.

fari_deadline_timeout(ElseFn, TimeoutKind, TimeoutErr) ->
    case ElseFn of
        undefined ->
            case TimeoutKind of
                option -> none;
                result -> {err, TimeoutErr};
                _ -> erlang:error(deadline_exceeded)
            end;
        _ ->
            ElseFn()
    end.

fari_deadline(MS, BodyFn, ElseFn, WrapSuccess, TimeoutKind, TimeoutErr) ->
    EffectiveMS = if MS < 0 -> 0; true -> MS end,
    Parent = self(),
    ParentPD = fari_capture_pd(),
    Ref = make_ref(),
    {Pid, MRef} = spawn_monitor(fun() ->
        fari_restore_pd(ParentPD),
        try BodyFn() of
            Val -> Parent ! {Ref, {ok_val, Val}}
        catch
            throw:Thrown -> Parent ! {Ref, {thrown, Thrown}};
            C:R:S -> Parent ! {Ref, {raised, C, R, S}}
        end
    end),
    receive
        {Ref, {ok_val, Res}} ->
            demonitor(MRef, [flush]),
            fari_deadline_wrap(Res, WrapSuccess);
        {Ref, {thrown, Thrown}} ->
            demonitor(MRef, [flush]),
            throw(Thrown);
        {Ref, {raised, error, deadline_exceeded, _S}} ->
            demonitor(MRef, [flush]),
            fari_deadline_timeout(ElseFn, TimeoutKind, TimeoutErr);
        {Ref, {raised, C, R, S}} ->
            demonitor(MRef, [flush]),
            erlang:raise(C, R, S);
        {'DOWN', MRef, process, Pid, Reason} ->
            erlang:error({fari_deadline_body_failed, Reason})
    after EffectiveMS ->
        demonitor(MRef, [flush]),
        exit(Pid, kill),
        receive {Ref, _} -> ok after 0 -> ok end,
        fari_deadline_timeout(ElseFn, TimeoutKind, TimeoutErr)
    end.

fari_deadline_state(MS, OrigMuts, BodyFn, ElseFn, WrapSuccess, TimeoutKind, TimeoutErr) ->
    EffectiveMS = if MS < 0 -> 0; true -> MS end,
    Parent = self(),
    ParentPD = fari_capture_pd(),
    Ref = make_ref(),
    {Pid, MRef} = spawn_monitor(fun() ->
        fari_restore_pd(ParentPD),
        try BodyFn() of
            {Val, NextMuts} -> Parent ! {Ref, {ok_val, Val, NextMuts}}
        catch
            throw:Thrown -> Parent ! {Ref, {thrown, Thrown}};
            C:R:S -> Parent ! {Ref, {raised, C, R, S}}
        end
    end),
    OnTimeout = fun() ->
        case ElseFn of
            undefined -> {fari_deadline_timeout(undefined, TimeoutKind, TimeoutErr), OrigMuts};
            _ -> ElseFn()
        end
    end,
    receive
        {Ref, {ok_val, Res, NextMuts}} ->
            demonitor(MRef, [flush]),
            {fari_deadline_wrap(Res, WrapSuccess), NextMuts};
        {Ref, {thrown, Thrown}} ->
            demonitor(MRef, [flush]),
            throw(Thrown);
        {Ref, {raised, error, deadline_exceeded, _S}} ->
            demonitor(MRef, [flush]),
            OnTimeout();
        {Ref, {raised, C, R, S}} ->
            demonitor(MRef, [flush]),
            erlang:raise(C, R, S);
        {'DOWN', MRef, process, Pid, Reason} ->
            erlang:error({fari_deadline_body_failed, Reason})
    after EffectiveMS ->
        demonitor(MRef, [flush]),
        exit(Pid, kill),
        receive {Ref, _} -> ok after 0 -> ok end,
        OnTimeout()
    end.

fari_retry(MaxAttempts, _BackoffSpec, IdempOnly, _Retryable, _BodyFn) when MaxAttempts > 1, not IdempOnly ->
    erlang:error({fari_delivery_uncertain, retry_requires_idempotent});
fari_retry(MaxAttempts, BackoffSpec, _IdempOnly, Retryable, BodyFn) ->
    fari_retry_loop(1, max(1, MaxAttempts), BackoffSpec, Retryable, BodyFn, undefined).

fari_retry_state(MaxAttempts, _BackoffSpec, IdempOnly, _Retryable, _InitMuts, _BodyFn) when MaxAttempts > 1, not IdempOnly ->
    erlang:error({fari_delivery_uncertain, retry_requires_idempotent});
fari_retry_state(MaxAttempts, BackoffSpec, _IdempOnly, Retryable, InitMuts, BodyFn) ->
    fari_retry_state_loop(1, max(1, MaxAttempts), BackoffSpec, Retryable, InitMuts, BodyFn, undefined).

fari_retry_delay({Kind, InitMS, MaxMS}, Attempt) ->
    D0 = case Kind of
        linear -> InitMS * Attempt;
        exponential -> InitMS bsl min(Attempt - 1, 30);
        _ -> InitMS
    end,
    case MaxMS > 0 andalso D0 > MaxMS of true -> MaxMS; false -> D0 end.

fari_retry_is_retryable([], _Key) -> true;
fari_retry_is_retryable(AllowList, Key) ->
    KBin = if is_binary(Key) -> Key; true -> iolist_to_binary(io_lib:format("~p", [Key])) end,
    lists:any(fun(Pat) -> Pat =:= <<"*">> orelse Pat =:= KBin end, AllowList).

fari_retry_loop(Attempt, MaxAttempts, BackoffSpec, Retryable, BodyFn, _Last) ->
    AttemptRes = try {returned, fari_comp_scope(BodyFn)}
                 catch
                     throw:{fari_return, _} = CtrlR -> {ctrl_throw, CtrlR};
                     throw:{fari_propagate, _} = CtrlP -> {ctrl_throw, CtrlP};
                     throw:{fari_loop_break, _, _, _} = CtrlB -> {ctrl_throw, CtrlB};
                     throw:{fari_loop_continue, _, _, _} = CtrlC -> {ctrl_throw, CtrlC};
                     C0:R0:S0 -> {raised, C0, R0, S0}
                 end,
    case AttemptRes of
        {ctrl_throw, Ctrl} ->
            throw(Ctrl);
        {returned, {err, ErrVal} = ErrRes} when Attempt < MaxAttempts ->
            case fari_retry_is_retryable(Retryable, ErrVal) of
                true ->
                    Dly = fari_retry_delay(BackoffSpec, Attempt),
                    case Dly > 0 of true -> timer:sleep(Dly); false -> ok end,
                    fari_retry_loop(Attempt + 1, MaxAttempts, BackoffSpec, Retryable, BodyFn, ErrRes);
                false ->
                    ErrRes
            end;
        {returned, Res} ->
            Res;
        {raised, C1, R1, S1} when Attempt < MaxAttempts ->
            Fatal = (R1 =:= budget_exceeded orelse R1 =:= deadline_exceeded orelse R1 =:= cancelled),
            case (not Fatal) andalso fari_retry_is_retryable(Retryable, R1) of
                true ->
                    Dly = fari_retry_delay(BackoffSpec, Attempt),
                    case Dly > 0 of true -> timer:sleep(Dly); false -> ok end,
                    fari_retry_loop(Attempt + 1, MaxAttempts, BackoffSpec, Retryable, BodyFn, {C1, R1, S1});
                false ->
                    erlang:raise(C1, R1, S1)
            end;
        {raised, C2, R2, S2} ->
            erlang:raise(C2, R2, S2)
    end.

fari_retry_state_loop(Attempt, MaxAttempts, BackoffSpec, Retryable, CurMuts, BodyFn, _Last) ->
    AttemptRes = try fari_comp_scope(fun() ->
                     {V0, M0} = BodyFn(CurMuts),
                     case V0 of
                         {err, _} -> {err, {fari_retry_pair, V0, M0}};
                         _ -> {ok_pair, V0, M0}
                     end
                 end) of
                     {err, {fari_retry_pair, ErrRes0, M1}} -> {returned_err, ErrRes0, M1};
                     {ok_pair, Val0, M1} -> {returned_ok, Val0, M1}
                 catch
                     throw:{fari_return, _} = CtrlR -> {ctrl_throw, CtrlR};
                     throw:{fari_propagate, _} = CtrlP -> {ctrl_throw, CtrlP};
                     throw:{fari_loop_break, _, _, _} = CtrlB -> {ctrl_throw, CtrlB};
                     throw:{fari_loop_continue, _, _, _} = CtrlC -> {ctrl_throw, CtrlC};
                     C0:R0:S0 -> {raised, C0, R0, S0}
                 end,
    case AttemptRes of
        {ctrl_throw, Ctrl} ->
            throw(Ctrl);
        {returned_err, {err, ErrVal} = ErrRes, NextMuts} when Attempt < MaxAttempts ->
            case fari_retry_is_retryable(Retryable, ErrVal) of
                true ->
                    Dly = fari_retry_delay(BackoffSpec, Attempt),
                    case Dly > 0 of true -> timer:sleep(Dly); false -> ok end,
                    fari_retry_state_loop(Attempt + 1, MaxAttempts, BackoffSpec, Retryable, NextMuts, BodyFn, ErrRes);
                false ->
                    {ErrRes, NextMuts}
            end;
        {returned_err, ErrRes, NextMuts} ->
            {ErrRes, NextMuts};
        {returned_ok, Val, NextMuts} ->
            {Val, NextMuts};
        {raised, C1, R1, S1} when Attempt < MaxAttempts ->
            Fatal = (R1 =:= budget_exceeded orelse R1 =:= deadline_exceeded orelse R1 =:= cancelled),
            case (not Fatal) andalso fari_retry_is_retryable(Retryable, R1) of
                true ->
                    Dly = fari_retry_delay(BackoffSpec, Attempt),
                    case Dly > 0 of true -> timer:sleep(Dly); false -> ok end,
                    fari_retry_state_loop(Attempt + 1, MaxAttempts, BackoffSpec, Retryable, CurMuts, BodyFn, {C1, R1, S1});
                false ->
                    erlang:raise(C1, R1, S1)
            end;
        {raised, C2, R2, S2} ->
            erlang:raise(C2, R2, S2)
    end.

%% Decision #306: distinct runtime envelopes ({val, V} vs {failed, Err}).
%% A normally returned Result::Err(e) arrives as {val, {err, E}} and wins if observed first;
%% only traps/crashes/cancellations arrive as {failed, _} / DOWN and are skipped for surviving siblings.
fari_race(Fns, Ready, DeadlineMS, WrapOuterResult) ->
    Parent = self(),
    ParentPD = fari_capture_pd(),
    Tag = make_ref(),
    DeadlineAt = fari_deadline_at(DeadlineMS),
    Workers = lists:map(fun({Idx, Fn}) ->
        {Pid, MRef} = spawn_monitor(fun() ->
            fari_restore_pd(ParentPD),
            try Fn() of
                Val -> Parent ! {Tag, Idx, {val, Val}}
            catch
                C:R:S -> Parent ! {Tag, Idx, {failed, {C, R, S}}}
            end
        end),
        {Idx, Pid, MRef}
    end, lists:zip(lists:seq(1, length(Fns)), Fns)),
    fari_race_wait(Tag, Workers, Ready, length(Workers), DeadlineAt, WrapOuterResult, none).

fari_race_wait(Tag, Workers, _Ready, 0, _DeadlineAt, _WrapOuterResult, LastErr) ->
    fari_retire_workers(Tag, Workers),
    case LastErr of
        {some, {C, R, S}} -> erlang:raise(C, R, S);
        {some, E} -> erlang:error({fari_race_failed, E});
        none -> erlang:error({fari_race_failed, all_failed})
    end;
fari_race_wait(Tag, Workers, Ready, Remaining, DeadlineAt, WrapOuterResult, _LastErr) ->
    case fari_next_branch(Tag, Workers, Ready, DeadlineAt) of
        {_Idx, {ret, {val, Val}}, _Rest} ->
            fari_retire_workers(Tag, Workers),
            case WrapOuterResult of
                true -> {ok, Val};
                false -> Val
            end;
        {_Idx, {ret, {failed, Err}}, Rest} ->
            fari_race_wait(Tag, Workers, Rest, Remaining - 1, DeadlineAt, WrapOuterResult, {some, Err});
        {_Idx, {down, Reason}, Rest} ->
            fari_race_wait(Tag, Workers, Rest, Remaining - 1, DeadlineAt, WrapOuterResult, {some, Reason});
        timeout ->
            fari_retire_workers(Tag, Workers),
            erlang:error(deadline_exceeded)
    end.

%% Returns the next branch to finish. Branches in Ready never wait for anything outside
%% the program, so they are taken first and in that order; the rest as they arrive.
fari_next_branch(Tag, Workers, [Idx | Rest], DeadlineAt) ->
    {Idx, _Pid, MRef} = lists:keyfind(Idx, 1, Workers),
    receive
        {Tag, Idx, Val} -> {Idx, {ret, Val}, Rest};
        {'DOWN', MRef, process, _, Reason} when Reason =/= normal -> {Idx, {down, Reason}, Rest}
    after fari_rem_ms(DeadlineAt) ->
        timeout
    end;
fari_next_branch(Tag, Workers, [], DeadlineAt) ->
    receive
        {Tag, Idx, Val} -> {Idx, {ret, Val}, []};
        {'DOWN', MRef, process, _, Reason} when Reason =/= normal ->
            case lists:keyfind(MRef, 3, Workers) of
                {Idx, _Pid, MRef} -> {Idx, {down, Reason}, []};
                false -> fari_next_branch(Tag, Workers, [], DeadlineAt)
            end
    after fari_rem_ms(DeadlineAt) ->
        timeout
    end.

fari_join(Fns, DeadlineMS, AsSeq, WrapResult, ErrVal) ->
    Parent = self(),
    ParentPD = fari_capture_pd(),
    Tag = make_ref(),
    DeadlineAt = fari_deadline_at(DeadlineMS),
    Workers = lists:map(fun({Idx, Fn}) ->
        {Pid, MRef} = spawn_monitor(fun() ->
            fari_restore_pd(ParentPD),
            Parent ! {Tag, Idx, Fn()}
        end),
        {Idx, Pid, MRef}
    end, lists:zip(lists:seq(1, length(Fns)), Fns)),
    fari_join_wait(Tag, Workers, #{}, length(Workers), DeadlineAt, AsSeq, WrapResult, ErrVal).

fari_join_wait(Tag, Workers, Acc, 0, _DeadlineAt, AsSeq, WrapResult, _ErrVal) ->
    fari_retire_workers(Tag, Workers),
    Ordered = [maps:get(I, Acc) || I <- lists:seq(1, length(Workers))],
    Res = case AsSeq of
        true -> Ordered;
        false ->
            case Ordered of
                [Single] -> Single;
                _ -> list_to_tuple(Ordered)
            end
    end,
    case WrapResult of true -> {ok, Res}; false -> Res end;
fari_join_wait(Tag, Workers, Acc, Remaining, DeadlineAt, AsSeq, WrapResult, ErrVal) ->
    RemMS = fari_rem_ms(DeadlineAt),
    receive
        {Tag, Idx, Val} ->
            fari_join_wait(Tag, Workers, Acc#{Idx => Val}, Remaining - 1, DeadlineAt, AsSeq, WrapResult, ErrVal);
        {'DOWN', _MRef, process, _Pid, normal} ->
            fari_join_wait(Tag, Workers, Acc, Remaining, DeadlineAt, AsSeq, WrapResult, ErrVal);
        {'DOWN', _MRef, process, _Pid, _Err} ->
            fari_retire_workers(Tag, Workers),
            case WrapResult of
                true -> {err, ErrVal};
                false -> erlang:error(join_failed)
            end
    after RemMS ->
        fari_retire_workers(Tag, Workers),
        case WrapResult of
            true -> {err, ErrVal};
            false -> erlang:error(deadline_exceeded)
        end
    end.

fari_quorum(K, Fns, Ready, DeadlineMS, TieBreak, UnwrapBranchResult, WrapResult, ErrVal) ->
    Parent = self(),
    ParentPD = fari_capture_pd(),
    Tag = make_ref(),
    N = length(Fns),
    DeadlineAt = fari_deadline_at(DeadlineMS),
    Workers = lists:map(fun({Idx, Fn}) ->
        {Pid, MRef} = spawn_monitor(fun() ->
            fari_restore_pd(ParentPD),
            Parent ! {Tag, Idx, Fn()}
        end),
        {Idx, Pid, MRef}
    end, lists:zip(lists:seq(1, N), Fns)),
    fari_quorum_wait(Tag, Workers, Ready, K, N, [], 0, DeadlineAt, TieBreak, UnwrapBranchResult, WrapResult, ErrVal).

fari_quorum_wait(Tag, Workers, _Ready, K, _N, Answers, _Failed, _DeadlineAt, TieBreak, _UnwrapBr, WrapResult, _ErrVal) when length(Answers) >= K ->
    fari_retire_workers(Tag, Workers),
    Sorted = case TieBreak of
        branch_order -> lists:sort(fun({I1, _}, {I2, _}) -> I1 =< I2 end, Answers);
        _ -> Answers
    end,
    Vals = [V || {_Idx, V} <- Sorted],
    case WrapResult of
        true -> {ok, Vals};
        false -> Vals
    end;
fari_quorum_wait(Tag, Workers, _Ready, K, N, _Answers, Failed, _DeadlineAt, _TieBreak, _UnwrapBr, WrapResult, ErrVal) when N - Failed < K ->
    fari_retire_workers(Tag, Workers),
    case WrapResult of
        true -> {err, ErrVal};
        false -> erlang:error(quorum_failed)
    end;
fari_quorum_wait(Tag, Workers, Ready, K, N, Answers, Failed, DeadlineAt, TieBreak, UnwrapBr, WrapResult, ErrVal) ->
    case fari_next_branch(Tag, Workers, Ready, DeadlineAt) of
        {_Idx, {ret, {err, _}}, Rest} when UnwrapBr ->
            fari_quorum_wait(Tag, Workers, Rest, K, N, Answers, Failed + 1, DeadlineAt, TieBreak, UnwrapBr, WrapResult, ErrVal);
        {Idx, {ret, {ok, Val}}, Rest} when UnwrapBr ->
            fari_quorum_wait(Tag, Workers, Rest, K, N, Answers ++ [{Idx, Val}], Failed, DeadlineAt, TieBreak, UnwrapBr, WrapResult, ErrVal);
        {Idx, {ret, Val}, Rest} ->
            fari_quorum_wait(Tag, Workers, Rest, K, N, Answers ++ [{Idx, Val}], Failed, DeadlineAt, TieBreak, UnwrapBr, WrapResult, ErrVal);
        {_Idx, {down, _}, Rest} ->
            fari_quorum_wait(Tag, Workers, Rest, K, N, Answers, Failed + 1, DeadlineAt, TieBreak, UnwrapBr, WrapResult, ErrVal);
        timeout ->
            fari_retire_workers(Tag, Workers),
            case WrapResult of
                true -> {err, ErrVal};
                false -> erlang:error(deadline_exceeded)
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
