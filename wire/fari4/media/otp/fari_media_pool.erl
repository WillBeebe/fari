%% One temporary supervised actor per admitted feature. A failed operation
%% is reported once. No worker or externally visible effect is replayed.
-module(fari_media_pool).
-behaviour(supervisor).
-export([main/0, init/1]).

init([]) -> {ok, {#{strategy => one_for_one}, []}}.

main() ->
    [N] = init:get_plain_arguments(),
    Limit = list_to_integer(N),
    true = Limit >= 1 andalso Limit =< 32,
    {ok, Sup} = supervisor:start_link(?MODULE, []),
    Port = open_port({fd, 0, 1}, [binary, {packet, 2}, eof]),
    true = port_command(Port, <<Limit>>),
    loop(Sup, Port, Limit, #{}).

loop(Sup, Port, Limit, Active) ->
    receive
        {Port, eof} -> halt();
        {Port, {data, <<1, Id:64, Value:8>>}} ->
            case map_size(Active) < Limit andalso not is_map_key(Id, Active) of
                true ->
                    Child = #{id => Id, start => {fari_media_level, start_link, [Id, 1]},
                              restart => temporary, shutdown => brutal_kill},
                    {ok, Pid} = supervisor:start_child(Sup, Child),
                    case fari_media_level:send_request(Pid, #{brightness => Value}) of
                        {error, _} ->
                            supervisor:terminate_child(Sup, Id),
                            true = port_command(Port, <<Id:64, 3>>),
                            loop(Sup, Port, Limit, Active);
                        Ticket -> loop(Sup, Port, Limit, Active#{Id => Ticket})
                    end;
                false ->
                    true = port_command(Port, <<Id:64, 2>>),
                    loop(Sup, Port, Limit, Active)
            end;
        {Port, {data, <<2, Id:64>>}} ->
            case maps:take(Id, Active) of
                error -> loop(Sup, Port, Limit, Active);
                {Ticket, Rest} ->
                    supervisor:terminate_child(Sup, Id),
                    gen_server:receive_response(Ticket, 0),
                    true = port_command(Port, <<Id:64, 1>>),
                    loop(Sup, Port, Limit, Rest)
            end;
        {Port, {data, _}} -> halt(2);
        Message ->
            case response(Message, maps:iterator(Active)) of
                none -> loop(Sup, Port, Limit, Active);
                {Id, Data} ->
                    supervisor:terminate_child(Sup, Id),
                    true = port_command(Port, Data),
                    loop(Sup, Port, Limit, maps:remove(Id, Active))
            end
    end.

response(Message, Iter) ->
    case maps:next(Iter) of
        none -> none;
        {Id, Ticket, Next} ->
            case gen_server:check_response(Message, Ticket) of
                no_reply -> response(Message, Next);
                {reply, {ok, #{token := Id, value := V, uncertainty := U, cost := C}}}
                    when V =< 1, U =< 1000000, C =:= 1 ->
                    {Id, <<Id:64, 0, V:8, U:32, C:8>>};
                _ -> {Id, <<Id:64, 3>>}
            end
    end.
