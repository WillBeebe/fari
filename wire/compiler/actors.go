package compiler

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/notation"
)

// Actor programs have a checked setup phase, a sequence of nonblocking
// submissions and joins, and pure, total per-message reply handlers.
type actorProgram struct {
	memory      string
	retain      int
	supervisors []actorControl
	spawns      []actorSpawn
	handlers    []actorHandler
	ops         []actorOp
}

type actorControl struct {
	op, name, arg string
	limit         int
}

type actorSpawn struct{ name, role, supervisor string }
type actorHandler struct {
	role, kind, param string
	body              *reaction
}

type actorOp struct {
	line
	control                      actorControl
	ticket, from, to, kind, bind string
	payload                      actorValue
}

type actorValue struct {
	ref    string
	tokens []uint16
}
type reaction struct {
	line
	kind                       string
	value                      actorValue
	left, op, right, threshold string
	yes, no                    *reaction
}

var (
	actorSend      = regexp.MustCompile(`^([a-z][a-z0-9_]{0,63})\s*=\s*send\s+([a-z][a-z0-9_]{0,63})\s+to\s+([a-z][a-z0-9_]{0,63})\s+<(say|teach)>\s*(.+)$`)
	actorReply     = regexp.MustCompile(`^reply\s+<(echo|which|refer)>\s*(.*)$`)
	actorAwait     = regexp.MustCompile(`^(?:([a-z][a-z0-9_]{0,63})\s*=\s*)?await\s+([a-z][a-z0-9_]{0,63})$`)
	actorThreshold = regexp.MustCompile(`^if\s+confident\s+(0(?:\.[0-9]{1,17})?|1(?:\.0{1,17})?)$`)
)

func actorPayload(l line, v string) (actorValue, error) {
	if strings.HasPrefix(v, "$") {
		if !identifier.MatchString(v[1:]) {
			return actorValue{}, l.err("expected a message name after $")
		}
		return actorValue{ref: v[1:]}, nil
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		tokens, err := textSymbols(l, v[1:len(v)-1])
		return actorValue{tokens: tokens}, err
	}
	digits, err := notation.Parse(v)
	if err != nil {
		return actorValue{}, l.err("%v", err)
	}
	return actorValue{tokens: digits}, nil
}

func localWord(s string) bool    { return s == "observation" || s == "decision" }
func reservedWord(s string) bool { return localWord(s) || s == "previous" }

func (c *compiler) reaction(param string, depth int, owner line) (*reaction, error) {
	if len(c.lines) == 0 {
		return nil, owner.err("missing reply")
	}
	l := c.lines[0]
	c.lines = c.lines[1:]
	r := &reaction{line: l}
	valid := func(word string) bool {
		return word == param || word == "previous" || (c.memory != "" && localWord(word))
	}
	switch {
	case actorReply.MatchString(l.text):
		m := actorReply.FindStringSubmatch(l.text)
		v, err := actorPayload(l, m[2])
		if err != nil {
			return nil, err
		}
		if v.ref != "" && !valid(v.ref) {
			return nil, l.err("unknown handler word %q", v.ref)
		}
		r.kind, r.value = m[1], v
		return r, nil
	case actorThreshold.MatchString(l.text):
		if c.memory == "" {
			return nil, l.err("confidence requires actor memory")
		}
		r.threshold = actorThreshold.FindStringSubmatch(l.text)[1]
	case compare.MatchString(l.text) && strings.HasPrefix(l.text, "if"):
		m := compare.FindStringSubmatch(l.text)
		if !valid(m[2]) || !valid(m[4]) {
			return nil, l.err("unknown handler comparison word")
		}
		r.left, r.op, r.right = m[2], m[3], m[4]
	default:
		return nil, l.err("expected a reply or conditional reply")
	}
	if depth >= limits.V0.HandlerDepth {
		return nil, l.err("at most six nested conditions in a handler")
	}
	var err error
	r.yes, err = c.reaction(param, depth+1, l)
	if err != nil {
		return nil, err
	}
	if len(c.lines) == 0 || c.lines[0].text != "else" {
		return nil, l.err("every handler branch must reply, expected else")
	}
	c.lines = c.lines[1:]
	r.no, err = c.reaction(param, depth+1, l)
	if err != nil {
		return nil, err
	}
	if len(c.lines) == 0 || c.lines[0].text != "end" {
		return nil, l.err("missing end for conditional reply")
	}
	c.lines = c.lines[1:]
	return r, nil
}

func parseSupervisor(l line, f []string) (actorControl, error) {
	var ctl actorControl
	if (len(f) != 4 && (len(f) != 6 || f[2] != "under" || !identifier.MatchString(f[3]))) ||
		!identifier.MatchString(f[1]) || f[len(f)-2] != "restarts" {
		return ctl, l.err("expected supervisor NAME [under PARENT] restarts LIMIT")
	}
	raw := f[len(f)-1]
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > limits.V0.Restarts || strconv.Itoa(n) != raw {
		return ctl, l.err("expected a restart limit from 0 to %d", limits.V0.Restarts)
	}
	ctl = actorControl{op: "supervisor", name: f[1], limit: n}
	if len(f) == 6 {
		ctl.arg = f[3]
	}
	return ctl, nil
}

func parseSpawn(l line, f []string) (actorSpawn, error) {
	var a actorSpawn
	if len(f) >= 4 && f[len(f)-2] == "under" {
		a.supervisor = f[len(f)-1]
		f = f[:len(f)-2]
	}
	if (len(f) != 2 && (len(f) != 4 || f[2] != "as")) || !identifier.MatchString(f[1]) ||
		!identifier.MatchString(f[len(f)-1]) || a.supervisor != "" && !identifier.MatchString(a.supervisor) {
		return a, l.err("expected spawn NAME [as ROLE] [under SUPERVISOR]")
	}
	a.name, a.role = f[1], f[len(f)-1]
	return a, nil
}

func (c *compiler) actors(digest string) (*Sources, error) {
	p := actorProgram{memory: c.memory}
	if p.memory != "" {
		p.retain = c.ir[0].count
	}
	supervisors := map[string]bool{}
	actors := map[string]actorSpawn{}
	paused := map[string]line{}
	migrated := map[string]bool{}
	handlers := map[string]bool{}
	submitted := map[string]actorOp{}
	pending := map[string]bool{}
	bindings := map[string]string{}
	queued := map[string]int{}
	for len(c.lines) > 0 {
		l := c.lines[0]
		c.lines = c.lines[1:]
		f := strings.Fields(l.text)
		switch {
		case f[0] == "supervisor" && (len(f) < 2 || f[1] != "="):
			if len(p.spawns) != 0 {
				return nil, l.err("declare supervisors before spawning actors")
			}
			ctl, err := parseSupervisor(l, f)
			if err != nil {
				return nil, err
			}
			if supervisors[ctl.name] {
				return nil, l.err("duplicate supervisor %q", ctl.name)
			}
			if ctl.arg != "" && !supervisors[ctl.arg] {
				return nil, l.err("unknown supervisor parent %q", ctl.arg)
			}
			supervisors[ctl.name] = true
			p.supervisors = append(p.supervisors, ctl)
		case len(f) > 1 && f[0] == "spawn" && f[1] != "=":
			if len(p.ops) != 0 {
				return nil, l.err("spawn actors before sending or changing actor state")
			}
			a, err := parseSpawn(l, f)
			if err != nil {
				return nil, err
			}
			if actors[a.name].name != "" {
				return nil, l.err("duplicate actor %q", a.name)
			}
			if supervisors[a.name] {
				return nil, l.err("actor %q conflicts with supervisor", a.name)
			}
			if a.supervisor != "" && !supervisors[a.supervisor] {
				return nil, l.err("unknown supervisor %q", a.supervisor)
			}
			if len(actors) >= limits.V0.Actors {
				return nil, l.err("at most %d actors", limits.V0.Actors)
			}
			actors[a.name] = a
			p.spawns = append(p.spawns, a)
		case len(f) > 1 && f[0] == "when" && f[1] != "=":
			if len(p.ops) != 0 {
				return nil, l.err("define handlers before sending")
			}
			if len(f) != 6 || !identifier.MatchString(f[1]) || f[2] != "receives" || (f[3] != "<say>" && f[3] != "<teach>") || f[4] != "as" || !identifier.MatchString(f[5]) || reservedWord(f[5]) {
				return nil, l.err("expected when ROLE receives <say> or <teach> as NAME")
			}
			role, kind, param := f[1], strings.Trim(f[3], "<>"), f[5]
			key := role + "/" + kind
			if handlers[key] {
				return nil, l.err("duplicate handler for %s", key)
			}
			handlers[key] = true
			body, err := c.reaction(param, 0, l)
			if err != nil {
				return nil, err
			}
			if len(c.lines) == 0 || c.lines[0].text != "end" {
				return nil, l.err("missing end for when")
			}
			c.lines = c.lines[1:]
			p.handlers = append(p.handlers, actorHandler{role, kind, param, body})
		case (f[0] == "pause" || f[0] == "resume" || f[0] == "migrate") && (len(f) < 2 || f[1] != "="):
			move := f[0] == "migrate"
			if (!move && len(f) != 2) || (move && (len(f) != 4 || f[2] != "to" || !identifier.MatchString(f[3]))) {
				return nil, l.err("expected pause NAME, resume NAME or migrate NAME to DESTINATION")
			}
			ctl := actorControl{op: f[0], name: f[1]}
			name := ctl.name
			if actors[name].supervisor == "" {
				return nil, l.err("%s requires a spawned, supervised actor", ctl.op)
			}
			if migrated[name] {
				return nil, l.err("actor %q already migrated", name)
			}
			_, stopped := paused[name]
			if ctl.op == "pause" {
				if stopped {
					return nil, l.err("actor %q already paused", name)
				}
				// The cut must be clear in both directions. An unawaited
				// ticket counts even if its handler may have finished.
				for ticket := range pending {
					call := submitted[ticket]
					if call.from == name || call.to == name {
						return nil, l.err("cannot pause %s with outstanding tickets", name)
					}
				}
				paused[name] = l
			} else {
				if !stopped {
					return nil, l.err("%s requires a paused actor", ctl.op)
				}
				delete(paused, name)
				if move {
					ctl.arg = f[3]
					migrated[name] = true
				}
			}
			p.ops = append(p.ops, actorOp{line: l, control: ctl})
		case actorSend.MatchString(l.text):
			m := actorSend.FindStringSubmatch(l.text)
			op := actorOp{line: l, ticket: m[1], from: m[2], to: m[3], kind: m[4]}
			if _, ok := submitted[op.ticket]; ok || bindings[op.ticket] != "" || reservedWord(op.ticket) {
				return nil, l.err("duplicate or reserved ticket %q", op.ticket)
			}
			if actors[op.from].name == "" || actors[op.to].name == "" || op.from == op.to {
				return nil, l.err("send requires distinct spawned actors")
			}
			if _, ok := paused[op.from]; ok || migrated[op.from] {
				return nil, l.err("cannot send from paused or migrated actor %q", op.from)
			}
			if !handlers[actors[op.to].role+"/"+op.kind] {
				return nil, l.err("no %s handler for %s", op.kind, op.to)
			}
			v, err := actorPayload(l, m[5])
			if err != nil {
				return nil, err
			}
			switch {
			case v.ref == "" && len(v.tokens) == 0:
				return nil, l.err("empty request")
			case localWord(v.ref):
				if p.memory == "" {
					return nil, l.err("declare actor memory before sending a sensory word")
				}
			case v.ref != "" && bindings[v.ref] != op.from:
				return nil, l.err("reply %q must have been awaited by %s", v.ref, op.from)
			}
			// The accepted program fits even if nothing starts running before await.
			queued[op.to]++
			if queued[op.to] > limits.V0.MailboxDepth {
				return nil, l.err("await a reply before exceeding %d outstanding messages to %s", limits.V0.MailboxDepth, op.to)
			}
			op.payload = v
			p.ops = append(p.ops, op)
			submitted[op.ticket] = op
			pending[op.ticket] = true
		case actorAwait.MatchString(l.text):
			m := actorAwait.FindStringSubmatch(l.text)
			bind, ticket := m[1], m[2]
			if !pending[ticket] {
				return nil, l.err("unknown or consumed ticket %q", ticket)
			}
			call := submitted[ticket]
			if _, ok := paused[call.to]; ok {
				return nil, l.err("cannot await a reply from paused actor %q", call.to)
			}
			if bind != "" {
				if _, ok := submitted[bind]; ok || bindings[bind] != "" || reservedWord(bind) {
					return nil, l.err("duplicate or reserved reply name %q", bind)
				}
				bindings[bind] = call.from
			}
			queued[call.to]--
			delete(pending, ticket)
			p.ops = append(p.ops, actorOp{line: l, ticket: ticket, bind: bind})
		default:
			return nil, l.err("expected spawn, supervisor, when, pause, resume, migrate, a named send or await")
		}
	}
	for _, a := range p.spawns {
		if l, ok := paused[a.name]; ok {
			return nil, l.err("actor %q still paused at end of program", a.name)
		}
	}
	if len(submitted) == 0 {
		return nil, fmt.Errorf("actor program requires at least one send")
	}
	for _, op := range p.ops {
		if pending[op.ticket] {
			return nil, op.err("missing await for %s", op.ticket)
		}
	}
	return emitActors(digest, p)
}
