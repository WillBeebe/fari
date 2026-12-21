-module(parity).
-export([check/1]).

check(Pin) ->
    Pin = timing:source_sha256(),
    {ok, Traces} = file:consult("events.terms"),
    true = length(Traces) > 0,
    lists:foreach(fun replay/1, Traces),
    %% A supervised restart cannot revive an old receipt or epoch.
    Trace = hd(Traces),
    {ok, Sup} = timing:start_supervisor(7, 2),
    {ok, Pid, 7} = timing:worker(Sup),
    Fresh = sys:get_state(Pid),
    %% Stop an effectful actor with real work outstanding.
    crash_prefix(Pid, Trace, maps:is_key(job1, Fresh)),
    Ref = erlang:monitor(process, Pid),
    exit(Pid, kill),
    receive {'DOWN', Ref, process, Pid, killed} -> ok after 5000 -> error(timeout) end,
    New = replacement(Sup, 1000),
    %% Old dispatches, completions and cancellations cannot affect the
    %% replacement or produce a second worker request.
    lists:foreach(fun({Event, _, _}) ->
        {reply, {ok, #{status := <<"late">>, effect := <<"none">>, receipt := 0}}}
            = timing:request(New, Event, 5000),
        Fresh = (sys:get_state(New))#{epoch := 7}
    end, Trace),
    gen_server:stop(Sup).

crash_prefix(Pid, [{Event, State, Reply} | Rest], HasJobs) ->
    {reply, {ok, Reply}} = timing:request(Pid, Event, 5000),
    State = sys:get_state(Pid),
    case HasJobs andalso maps:get(effect, Reply) =/= <<"dispatch">> of
        true -> crash_prefix(Pid, Rest, HasJobs);
        false -> ok
    end.

replacement(_, 0) -> error(restart_timeout);
replacement(Sup, N) ->
    case timing:worker(Sup) of
        {ok, Pid, 8} -> Pid;
        _ -> timer:sleep(2), replacement(Sup, N - 1)
    end.

replay(Events) ->
    {ok, Pid} = timing:start_link(7),
    lists:foreach(fun({Event, State, Reply}) ->
        Ticket = timing:send_request(Pid, Event),
        {reply, {ok, Reply}} = gen_server:wait_response(Ticket, 5000),
        State = sys:get_state(Pid)
    end, Events),
    timing:stop(Pid).
