package compiler

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/actorpolicy"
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
	var emitErr error
	emit := func(stage uint8, idx int64, f bool, args ...string) {
		if emitErr != nil {
			return
		}
		parts, err := actorpolicy.TryEmitErlSection(stage, idx, f)
		if err != nil {
			emitErr = err
			return
		}
		writeActPartsArgs(&out, 0, parts, "", nil, args...)
	}
	emit(0, 0, false, module)
	var actors []string
	for _, a := range p.spawns {
		if a.threads != 1 || a.poolSize != 0 {
			return nil, fmt.Errorf("line %d: erlang requires a singleton actor", a.line)
		}
		actors = append(actors, fmt.Sprintf("{'%s', '%s'}", a.name, a.role))
	}
	var emitReact func(*reaction, string, string)
	emitReact = func(r *reaction, param, indent string) {
		if r.kind != "" {
			emit(6, 0, false, indent, r.kind, erlangValue(r.value, param))
			return
		}
		emit(7, 0, r.op == "!=", indent, erlangValue(actorValue{ref: r.left}, param), erlangValue(actorValue{ref: r.right}, param))
		emitReact(r.yes, param, indent+"        ")
		emit(8, 0, false, indent)
		emitReact(r.no, param, indent+"        ")
		emit(9, 0, false, indent)
	}
	for _, h := range p.handlers {
		emit(1, 0, false, h.role, h.kind)
		emitReact(h.body, h.param, "    ")
		out.WriteString(";\n")
	}
	emit(2, 0, false, strings.Join(actors, ", "))
	var results []string
	for i, op := range p.ops {
		if op.opKind != actorOpLegacy || op.control.op != "" {
			return nil, op.err("erlang supports send and await only")
		}
		if op.from != "" {
			emit(3, 0, false, op.ticket, op.from, op.to, op.kind, erlangValue(op.payload, ""))
		} else {
			emit(4, int64(i), op.bind != "", op.ticket, op.bind)
			results = append(results, fmt.Sprintf("{'%s', Reply%d}", op.ticket, i))
		}
	}
	emit(5, 0, false, strings.Join(results, ", "))
	return out.Bytes(), emitErr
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
