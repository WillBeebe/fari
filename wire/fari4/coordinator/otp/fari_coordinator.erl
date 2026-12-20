%% One live two-peer call. Generate coord.erl from coordpolicy/actor.fari.
%% The generated actor owns all decisions. This host only executes effects
%% and reports observations. Never restart a worker that may have submitted.
-module(fari_coordinator).
-behaviour(supervisor).
-export([run/2, run/3, cancel/2]).
-export([init/1, start_attempt/1]).

-record(run, {origin, parent, tree, actor, actor_monitor, submit, state,
              jobs = #{}, trace = []}).

run(Start, Submit) -> run(Start, Submit, make_ref()).

%% Isolate publications and monitors from the caller's mailbox. Forward
%% at most one cancellation. Caller death also cancels the whole call.
run(#{signal := 'Start', at := 0, call := #{epoch := Epoch, drain_by := Hard}} = Start, Submit, Ref)
  when is_function(Submit, 3), is_reference(Ref),
       is_integer(Epoch), Epoch >= 0, Epoch =< 18446744073709551615,
       is_integer(Hard), Hard > 0, Hard =< 60000 ->
    Parent = self(),
    Origin = erlang:monotonic_time(millisecond),
    {Pid, Monitor} = spawn_monitor(fun() ->
        ParentMon = monitor(process, Parent),
        Result = case supervisor:start_link(?MODULE, Epoch) of
            {ok, Tree} ->
                try
                    [{actor, Actor, worker, _}] = supervisor:which_children(Tree),
                    R = #run{origin = Origin, parent = ParentMon, tree = Tree,
                             actor = Actor, actor_monitor = monitor(process, Actor),
                             submit = Submit},
                    turn(Start, R)
                after gen_server:stop(Tree) end;
            {error, _} -> {error, invalid_start}
        end,
        Parent ! {self(), Result}
    end),
    wait(Pid, Monitor, Ref);
run(_, _, _) -> {error, invalid_start}.

cancel(Pid, Ref) -> Pid ! {cancel, Ref}, ok.

wait(Pid, Monitor, Ref) ->
    receive
        {Pid, Result} -> demonitor(Monitor, [flush]), Result;
        {'DOWN', Monitor, process, Pid, Reason} -> {error, {owner_down, Reason}};
        {cancel, Ref} when is_reference(Ref) -> Pid ! cancel, wait(Pid, Monitor, undefined)
    end.

init(Epoch) ->
    Actor = #{id => actor, start => {coord, start_link, [Epoch, 2]},
              restart => temporary, shutdown => brutal_kill},
    {ok, {#{strategy => one_for_one}, [Actor]}}.

elapsed(#run{origin = T}) -> erlang:monotonic_time(millisecond) - T.

%% The generated validator rejects malformed transport answers before a
%% turn. Their worker's DOWN will still settle the unfilled obligation.
turn(#{call := Call} = Event, #run{actor = Actor, trace = Trace} = R) ->
    Timeout = max(1, maps:get(drain_by, Call, 0) - elapsed(R)),
    case coord:request(Actor, Event, Timeout) of
        {reply, {ok, #{decision := D}}} when Trace =:= [], D =/= 'Applied' ->
            {error, invalid_start};
        {reply, {ok, #{snapshot := S, left_effect := L, right_effect := H} = Reply}} ->
            R1 = R#run{state = S, trace = [{Event, Reply} | Trace]},
            R2 = effect(right, H, effect(left, L, R1)),
            case maps:get(continuation, S) of
                'Finished' when L =:= 'ForceRetire'; H =:= 'ForceRetire' ->
                    {error, drain_timeout, lists:reverse(R2#run.trace)};
                'Finished' -> {ok, lists:reverse(R2#run.trace)};
                _ -> next(R2)
            end;
        {reply, {error, invalid_event}} when Trace =:= [] -> {error, invalid_start};
        {reply, {error, invalid_event}} -> next(R);
        _ -> {error, actor_unavailable}
    end.

effect(Slot, 'Submit', #run{state = S, tree = Tree, jobs = Jobs, submit = Submit} = R) ->
    #{call := Call, Slot := #{binding := B}} = S,
    Owner = self(),
    End = R#run.origin + maps:get(work_by, Call),
    F = fun() -> attempt(Owner, Slot, Submit, End, Call, B) end,
    Child = #{id => make_ref(), restart => temporary, shutdown => brutal_kill,
              start => {?MODULE, start_attempt, [F]}},
    {ok, Pid} = supervisor:start_child(Tree, Child),
    Monitor = monitor(process, Pid),
    Pid ! launch,
    R#run{jobs = Jobs#{Slot => {Pid, Monitor, none}}};
effect(Slot, Action, #run{jobs = Jobs} = R)
  when Action =:= 'CancelAndDrain'; Action =:= 'ForceRetire' ->
    case maps:find(Slot, Jobs) of
        {ok, {Pid, _, _}} -> exit(Pid, case Action of 'ForceRetire' -> kill; _ -> shutdown end);
        error -> ok
    end,
    R;
effect(_, _, R) -> R.

%% Wait for the monitor before publishing. The monitor signal is ordered
%% after all messages from this attempt and gates admission of a retry.
start_attempt(F) -> {ok, spawn_link(fun() -> receive launch -> F() end end)}.

blank() -> #{peer => 0, channel => 0, attempt => 0, permit => 0}.
event(C, B, Seq, Signal) ->
    #{signal => Signal, call => C, binding => B, other => blank(), seq => Seq,
      request_receipt => 0, response_receipt => 0, verified => false,
      answer => #{value => 'Empty', reason => <<>>}}.

attempt(Owner, Slot, Submit, End, C, B) ->
    Send = fun(Event, Retry) -> Owner ! {Slot, self(), Event, Retry} end,
    Remaining = End - erlang:monotonic_time(millisecond),
    Admission = case Remaining > 0 of
        true -> Submit(C, B, Remaining);
        false -> {refused, none}
    end,
    case Admission of
        {accepted, N, Await} when is_integer(N), N > 0, N =< 18446744073709551615 ->
            Send((event(C,B,1,'Accepted'))#{request_receipt := N}, none),
            Wait = End - erlang:monotonic_time(millisecond),
            case Wait > 0 andalso is_function(Await, 1) of
                true ->
                    case Await(Wait) of
                        {response, C, B, Req, Resp, Verified, Answer} ->
                            Send((event(C,B,2,'Response'))#{request_receipt := Req,
                                 response_receipt := Resp, verified := Verified, answer := Answer}, none);
                        {Signal, C, B} when Signal =:= 'Timeout'; Signal =:= 'Fault'; Signal =:= 'Replaced' ->
                            Send(event(C,B,2,Signal), none);
                        _ -> ok
                    end;
                false -> ok
            end;
        {refused, Retry} -> Send(event(C,B,1,'Refused'), Retry);
        {uncertain, Retry} -> Send(event(C,B,1,'Uncertain'), Retry);
        _ -> Send(event(C,B,1,'Uncertain'), none)
    end.

publish(E, R) -> turn(E#{at => elapsed(R)}, R).

%% A DOWN can coincide with the work cutoff, or propose an invalid retry.
%% Complete any remaining obligation without waiting for a second DOWN.
next(#run{state = #{call := C, continuation := K} = S, jobs = Jobs} = R) ->
    case [T || Slot <- [left,right], not is_map_key(Slot, Jobs),
               T <- [maps:get(Slot, S)], P <- [maps:get(phase,T)],
               P =:= 'Draining' orelse (K =:= 'Collect' andalso lists:member(P, ['Restored','Retired']))] of
        [#{phase := 'Draining', binding := B, seq := Seq} | _] -> publish(event(C,B,Seq,'Drained'), R);
        [#{binding := B, seq := Seq} | _] -> publish(event(C,B,Seq,'GiveUp'), R);
        [] -> receive_event(C, K, R)
    end.

receive_event(C, K, #run{jobs = Jobs, parent = Parent, actor_monitor = Actor} = R) ->
    Cutoff = maps:get(case K of 'Collect' -> work_by; 'Drain' -> drain_by end, C),
    receive
        cancel -> publish(event(C,blank(),0,'Cancel'), R);
        {'DOWN', Parent, process, _, _} -> publish(event(C,blank(),0,'Cancel'), R);
        {'DOWN', Actor, process, _, _} -> {error, actor_unavailable};
        {'DOWN', Mon, process, Pid, _} ->
            [{Slot, Retry}] = [{K0, A} || {K0, {P, M, A}} <- maps:to_list(Jobs),
                                           P =:= Pid, M =:= Mon],
            stopped(Slot, Retry, R#run{jobs = maps:remove(Slot, Jobs)});
        {Slot, Pid, Event, Retry} ->
            {Pid, Mon, _} = maps:get(Slot, Jobs),
            publish(Event, R#run{jobs = Jobs#{Slot := {Pid, Mon, Retry}}})
    after max(0, Cutoff - elapsed(R)) ->
        publish(event(C,blank(),0,'Tick'), R)
    end.

stopped(Slot, Retry, #run{state = S} = R) ->
    #{call := C, continuation := K, Slot := #{binding := B, seq := Seq, phase := P}} = S,
    case P of
        'Offered' -> publish(event(C,B,Seq,'Uncertain'), R);
        'Live' -> publish(event(C,B,Seq,'Fault'), R);
        'Draining' -> publish(event(C,B,Seq,'Drained'), R);
        _ when K =:= 'Collect', (P =:= 'Restored' orelse P =:= 'Retired'), is_map(Retry) ->
            publish((event(C,B,Seq,'Retry'))#{other := Retry}, R);
        _ -> next(R)
    end.
