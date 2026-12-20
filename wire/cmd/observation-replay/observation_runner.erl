%% OTP 27+ transport for the compiled media actor. One VM, a fresh actor
%% for each input line, and at most two outstanding requests per actor.
-module(observation_runner).
-export([main/0]).

main() ->
    ok = io:setopts(standard_io, [binary, {encoding, unicode}]),
    try
        ok = io:put_chars(standard_io, [media_actor:source_sha256(), $\n]),
        loop(),
        halt(0)
    catch
        Class:Reason ->
            io:format(standard_error, "OTP replay failed: ~p:~p~n", [Class, Reason]),
            halt(1)
    end.

loop() ->
    case io:get_line(standard_io, "") of
        eof -> ok;
        Line when is_binary(Line) ->
            #{<<"epoch">> := Epoch, <<"events">> := Events} = json:decode(Line),
            {ok, Pid} = media_actor:start_link(Epoch),
            Reports = try replay(Pid, Events) after ok = media_actor:stop(Pid) end,
            ok = io:put_chars(standard_io, [json:encode(Reports), $\n]),
            loop()
    end.

replay(_, []) -> [];
replay(Pid, [A]) -> [await(send(Pid, A))];
replay(Pid, [A, B | Rest]) ->
    First = send(Pid, A),
    Second = send(Pid, B),
    One = await(First),
    Two = await(Second),
    [One, Two | replay(Pid, Rest)].

send(Pid, Event) ->
    media_actor:send_request(Pid, #{
        lane => lane(maps:get(<<"lane">>, Event)),
        epoch => maps:get(<<"epoch">>, Event, 0),
        seq => maps:get(<<"seq">>, Event, 0),
        cue => maps:get(<<"cue">>, Event, <<>>),
        level => maps:get(<<"level">>, Event, 0),
        valid => not maps:get(<<"invalid">>, Event, false)
    }).

%% Only the six declared atoms may cross this boundary.
lane(<<"Cue">>) -> 'Cue';
lane(<<"Still">>) -> 'Still';
lane(<<"Video">>) -> 'Video';
lane(<<"Audio">>) -> 'Audio';
lane(<<"Seal">>) -> 'Seal';
lane(<<"Stop">>) -> 'Stop'.

await(Ticket) ->
    {reply, {ok, #{status := Status, verdict := Verdict}}} =
        gen_server:wait_response(Ticket, 5000),
    true = is_binary(Status) andalso is_binary(Verdict),
    #{state => Status, verdict => Verdict}.
