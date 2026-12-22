package compiler

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5"
)

// CompileErlang emits a local OTP gen_server for each singleton actor in a
// checked Fari 1 script. The coordinator issues asynchronous requests and
// joins their tickets in source order. Each recipient owns its sender history.
func CompileErlang(src []byte, module string) ([]byte, error) {
	if fari5.IsFari5(src) {
		p, err := fari5.Compile(src, "")
		if err != nil {
			return nil, err
		}
		return p.Erlang(module)
	}
	if !isIdent(module) {
		return nil, fmt.Errorf("invalid Erlang module name %q", module)
	}
	c, err := parseSource(src)
	if err != nil {
		return nil, err
	}
	if !c.actorProgram || c.version != 1 {
		return nil, fmt.Errorf("erlang requires a Fari 1 actor program")
	}
	p, err := c.checkedActors()
	if err != nil {
		return nil, err
	}
	if p.memory != "" || len(p.supervisors)+len(p.threadPools)+len(p.hostHandlers) > 0 {
		return nil, fmt.Errorf("erlang supports local actors with source-defined handlers only")
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "-module('%s').\n", module)
	out.WriteString(`-behaviour(gen_server).
-export([run/0, init/1, handle_call/3, handle_cast/2]).

init(Role) -> {ok, {Role, #{}}}.
handle_call({send, To, Kind, [_|_] = Word}, Ticket, State) ->
    gen_server:cast(To, {deliver, self(), Ticket, Kind, Word}),
    {noreply, State};
handle_call(_, _, State) -> {reply, {error, invalid_request}, State}.

handle_cast({deliver, Sender, Ticket, Kind, Word}, {Role, History}) ->
    Reply = react(Role, Kind, Word, maps:get(Sender, History, [])),
    gen_server:cast(Sender, {answered, Ticket, Reply}),
    {noreply, {Role, History#{Sender => Word}}};
handle_cast({answered, Ticket, Reply}, State) ->
    gen_server:reply(Ticket, {ok, Reply}),
    {noreply, State};
handle_cast(_, State) -> {noreply, State}.

with_actors([], Actors) -> perform(Actors, erlang:monotonic_time(millisecond) + 30000);
with_actors([{Name, Role}|Rest], Actors) ->
    {ok, Pid} = gen_server:start_link(?MODULE, Role, []),
    try with_actors(Rest, Actors#{Name => Pid})
    after gen_server:stop(Pid) end.
`)
	var actors []string
	for _, a := range p.spawns {
		if a.threads != 1 || a.poolSize != 0 {
			return nil, fmt.Errorf("line %d: erlang requires a singleton actor", a.line)
		}
		actors = append(actors, fmt.Sprintf("{'%s', '%s'}", a.name, a.role))
	}
	for _, h := range p.handlers {
		fmt.Fprintf(&out, "\nreact('%s', '%s', _Word, _Previous) ->\n", h.role, h.kind)
		emitErlangReaction(&out, h.body, h.param, "    ")
		out.WriteString(";\n")
	}
	out.WriteString("react(_, _, _, _) -> error(unknown_handler).\n")
	fmt.Fprintf(&out, "\nrun() -> with_actors([%s], #{}).\n\nperform(_Actors, _Deadline) ->\n", strings.Join(actors, ", "))
	var results []string
	for i, op := range p.ops {
		if op.opKind != actorOpLegacy || op.control.op != "" {
			return nil, op.err("erlang supports send and await only")
		}
		if op.from != "" {
			value := erlangValue(op.payload, "")
			fmt.Fprintf(&out, "    Ticket_%s = gen_server:send_request(maps:get('%s', _Actors), {send, maps:get('%s', _Actors), '%s', %s}),\n", op.ticket, op.from, op.to, op.kind, value)
		} else {
			result := fmt.Sprintf("Reply%d", i)
			fmt.Fprintf(&out, "    {reply, {ok, %s}} = gen_server:wait_response(Ticket_%s, max(0, _Deadline - erlang:monotonic_time(millisecond))),\n", result, op.ticket)
			if op.bind != "" {
				fmt.Fprintf(&out, "    {_, _Value_%s} = %s,\n", op.bind, result)
			}
			results = append(results, fmt.Sprintf("{'%s', %s}", op.ticket, result))
		}
	}
	fmt.Fprintf(&out, "    [%s].\n", strings.Join(results, ", "))
	return out.Bytes(), nil
}

func erlangValue(v actorValue, param string) string {
	if v.ref == "" {
		items := make([]string, len(v.tokens))
		for i, t := range v.tokens {
			items[i] = strconv.Itoa(int(t))
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	if param == "" {
		return "_Value_" + v.ref
	}
	if v.ref == param {
		return "_Word"
	}
	return "_Previous"
}
func emitErlangReaction(out *bytes.Buffer, r *reaction, param, indent string) {
	if r.kind != "" {
		fmt.Fprintf(out, "%s{'%s', %s}", indent, r.kind, erlangValue(r.value, param))
		return
	}
	op := "=:="
	if r.op == "!=" {
		op = "=/="
	}
	fmt.Fprintf(out, "%scase %s %s %s of\n%s    true ->\n", indent, erlangValue(actorValue{ref: r.left}, param), op, erlangValue(actorValue{ref: r.right}, param), indent)
	emitErlangReaction(out, r.yes, param, indent+"        ")
	fmt.Fprintf(out, ";\n%s    false ->\n", indent)
	emitErlangReaction(out, r.no, param, indent+"        ")
	fmt.Fprintf(out, "\n%send", indent)
}
