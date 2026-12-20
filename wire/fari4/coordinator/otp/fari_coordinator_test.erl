-module(fari_coordinator_test).
-export([run/1]).

answer(C, B, Value) ->
    N = maps:get(peer, B),
    {accepted, N, fun(_) ->
        {response, C, B, N, N+100, true, #{value => Value, reason => <<>>}}
    end}.

blocked() -> receive after infinity -> exit(unreachable) end.

run(#{call := Call, binding := Left, other := Right} = Start) ->
    %% No external submission is allowed before validated admission.
    Never = fun(_,_,_) -> error(invalid_dispatch) end,
    {error, invalid_start} = fari_coordinator:run(Start#{binding := Right}, Never),
    {error, invalid_start} = fari_coordinator:run(Start#{call := Call#{operation := 'Missing'}}, Never),

    %% First verified empty reply, including sender and both receipts.
    lists:foreach(fun({Winner, Slot, Outcome}) ->
        {S, _} = check(Start, Outcome, fun(C,B,_) when B =:= Winner -> answer(C,B,'Empty');
                                         (_,_,_) -> {accepted, 123, fun(_) -> blocked() end}
                                      end),
        #{Slot := #{binding := Winner, request_receipt := N, response_receipt := M,
                    answer := #{value := 'Empty'}}} = S,
        N = maps:get(peer, Winner),
        M = N + 100
    end, [{Left,left,'LeftWon'}, {Right,right,'RightWon'}]),

    Both = Start#{call := Call#{join := 'AllAgree'}},
    {#{left := #{retried := true}, right := #{retried := true}}, 4} =
        check(Both, 'Agreement', fun
            (_, B, _) when B =:= Left -> {refused, B#{attempt := 2}};
            (_, B, _) when B =:= Right -> {uncertain, B#{attempt := 2, permit := 10}};
            (C, B, _) -> answer(C,B,'Ready')
        end),
    %% Stale authenticated results, spent permits, a dead submitter and a
    %% dead waiter cannot win, strand a ticket or resubmit on supervisor restart.
    {_, 2} = check(Start, 'NoWinner', fun
        (_, B, _) when B =:= Left -> {uncertain, B#{attempt := 2}};
        (C, B, _) -> answer(C#{epoch := 1}, B, 'Ready')
    end),
    {_, 2} = check(Start, 'NoWinner', fun
        (_, B, _) when B =:= Left -> exit(normal);
        (_, _, _) -> {accepted, 1, fun(_) -> exit(normal) end}
    end),
    {_, 2} = check(Start, 'NoWinner', fun
        (C, B, _) when B =:= Left -> answer(C, Right, 'Ready');
        (C, B, _) -> answer(C, B, 'Unknown')
    end),
    check(Start, 'ChannelChanged', fun(C,B,_) ->
        {accepted, 1, fun(_) -> {'Replaced',C,B} end}
    end),

    Short = Start#{call := Call#{work_by := 80, drain_by := 250}},
    check(Short, 'Deadline', fun(_,_,_) -> blocked() end),
    check(Short, hard, fun(_,_,_) -> process_flag(trap_exit,true), blocked() end),
    Owner = self(),
    Ref = make_ref(),
    check(Start, 'Cancelled', fun(_,B,_) ->
        case B of Left -> fari_coordinator:cancel(Owner, Ref); _ -> ok end,
        blocked()
    end, Ref),
    ok.

%% Re-run the recorded order with no submitter. Monitor completion also
%% implies all temporary workers have terminated, including on forced drain.
check(Start, Expected, Submit) -> check(Start, Expected, Submit, make_ref()).
check(#{call := #{epoch := Epoch}} = Start, Expected, Submit, Ref) ->
    Jobs = ets:new(jobs, [set,public]),
    Result = fari_coordinator:run(Start, fun(C,B,Wait) ->
        true = Wait > 0 andalso Wait =< maps:get(work_by, C),
        true = ets:insert_new(Jobs,{self(), B}),
        Submit(C,B,Wait)
    end, Ref),
    {Outcome, Trace} = case Expected of
        hard -> {error, drain_timeout, T} = Result, {'Deadline', T};
        _ -> {ok, T} = Result, {Expected, T}
    end,
    {ok, Replay} = coord:start_link(Epoch, 2),
    lists:foreach(fun({Event, Reply}) ->
        {reply, {ok, Reply}} = coord:request(Replay, Event, 1000)
    end, Trace),
    ok = coord:stop(Replay),
    {_, #{snapshot := #{outcome := Outcome, continuation := 'Finished'} = State}} = lists:last(Trace),
    false = lists:any(fun(Slot) ->
        lists:member(maps:get(phase, maps:get(Slot, State)), ['Offered','Live','Draining'])
    end, [left,right]),
    Workers = ets:tab2list(Jobs),
    true = ets:delete(Jobs),
    [] = [P || {P,_} <- Workers, is_process_alive(P)],
    true = length(Workers) =< 4,
    {State, length(Workers)}.
