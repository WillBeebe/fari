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
        case B of
            Left -> [fari_coordinator:cancel(Owner, Ref) || _ <- lists:seq(1,64)];
            _ -> ok
        end,
        blocked()
    end, Ref),
    receive {cancel, Ref} -> error(stale_cancel) after 0 -> ok end,
    queued_response(Start),
    restart_after_advancing_epoch(Start),
    ok.

%% Suspend the serial owner only. Verify that the response reaches the
%% bounded queue before the deadline, and the tick arrives before resume.
queued_response(#{call := Call, binding := Left, answer := Answer} = Start) ->
    Parent = self(),
    S = Start#{call := Call#{work_by := 400, drain_by := 2000}},
    Submit = fun(C,B,_) ->
        {accepted, 1, fun(_) ->
            Parent ! {ready, B, self()},
            receive respond -> {response, C, B, 1, 2, true, Answer} end
        end}
    end,
    Runner = spawn_link(fun() -> Parent ! {self(), fari_coordinator:run(S, Submit)} end),
    Pid = receive {ready, Left, L} -> L after 1000 -> error(left_not_ready) end,
    receive {ready, _, _} -> ok after 1000 -> error(right_not_ready) end,
    {links, [Tree]} = process_info(Pid, links),
    {dictionary, Dict} = process_info(Tree, dictionary),
    [Owner | _] = proplists:get_value('$ancestors', Dict),
    true = erlang:suspend_process(Owner),
    try
        Pid ! respond,
        wait_until(fun() ->
            {messages, Queue} = process_info(Owner, messages),
            lists:any(fun({_,_,tick}) -> true; (_) -> false end, Queue)
        end, 500),
        {messages, Messages} = process_info(Owner, messages),
        [At] = [T || {_, T, {left, P, #{signal := 'Response'}, _}} <- Messages, P =:= Pid],
        true = At < 400
    after
        erlang:resume_process(Owner)
    end,
    {ok, Trace} = receive {Runner, Result} -> Result after 2000 -> error(no_result) end,
    {_, #{snapshot := #{outcome := 'LeftWon'}}} = lists:last(Trace).

wait_until(_, 0) -> error(condition_timeout);
wait_until(F, N) ->
    case F() of true -> ok; false -> timer:sleep(2), wait_until(F, N-1) end.

restart_after_advancing_epoch(#{call := #{epoch := Epoch} = Call, other := Right} = Start) ->
    {ok, Tree} = coord:start_supervisor(Epoch, 2),
    {ok, Pid, Epoch} = coord:worker(Tree),
    {reply,{ok,#{decision := 'Applied'}}} = coord:request(Pid, Start, 1000),
    Fault = Start#{signal := 'Fault', seq := 1},
    {reply,{ok,#{decision := 'Applied'}}} = coord:request(Pid, Fault, 1000),
    {reply,{ok,#{snapshot := #{continuation := 'Finished'}}}} =
        coord:request(Pid, Fault#{binding := Right}, 1000),
    Next = Epoch + 1,
    S = Start#{call := Call#{epoch := Next}},
    A = S#{signal := 'Accepted', seq := 1, request_receipt := 11},
    D = A#{signal := 'Response', seq := 2, verified := true, response_receipt := 111},
    {reply,{ok,#{left_effect := 'Submit', right_effect := 'Submit'}}} = coord:request(Pid,S,1000),
    {reply,{ok,#{decision := 'Applied'}}} = coord:request(Pid,A,1000),
    {reply,{ok,#{snapshot := #{outcome := 'LeftWon'}}}} = coord:request(Pid,D,1000),
    {ok, Pid, Next} = coord:worker(Tree),
    exit(Pid, kill),
    wait_until(fun() ->
        case coord:worker(Tree) of {ok, Q, _} when Q =/= Pid -> true; _ -> false end
    end, 200),
    Fresh = Next + 1,
    {ok, Replacement, Fresh} = coord:worker(Tree),
    lists:foreach(fun(E) ->
        {reply,{ok,#{decision := 'Stale', left_effect := 'NoEffect', right_effect := 'NoEffect',
                     snapshot := #{continuation := 'Idle', left := #{response_receipt := 0}}}}} =
            coord:request(Replacement, E, 1000)
    end, [S,A,D]),
    {reply,{ok,#{decision := 'Applied'}}} =
        coord:request(Replacement, S#{call := Call#{epoch := Fresh}}, 1000),
    ok = gen_server:stop(Tree).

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
