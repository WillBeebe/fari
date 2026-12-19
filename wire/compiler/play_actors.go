package compiler

import (
	"fmt"
	"slices"
)

// actorPlayer runs the checked handlers on one deterministic schedule. A
// delivery completes before the next submission, except for paused mailboxes.
// No threads, network, persistent storage or wall-clock delays are involved.
type actorPlayer struct {
	*player
	spawns   map[string]actorSpawn
	handlers map[string]actorHandler
	previous map[[2]string][]uint16 // receiver and sender
	paused   map[string][]actorOp
	pending  map[string]*playRound
}

type playRound struct {
	members int
	replies []PlayEvent // successful replies in member order
	failure error       // first failed delivery, fatal only for singleton or all
}

func (p *player) playActors(c *compiler) error {
	prog, err := c.checkedActors()
	if err != nil {
		return err
	}
	if prog.memory != "" {
		return fmt.Errorf("line %d: actor memory requires a native Fari run", prog.memoryLine)
	}
	if len(prog.hostHandlers) > 0 {
		return fmt.Errorf("line %d: host-answered actor roles require a native Fari run", prog.hostHandlers[0].line)
	}
	if len(prog.hedges) > 0 {
		return fmt.Errorf("line %d: hedges require a native Fari run", prog.hedges[0].num)
	}
	if len(prog.ladders) > 0 {
		return fmt.Errorf("line %d: ladders require a native Fari run", prog.ladders[0].num)
	}
	p.tallies = make(map[string]*playTally)
	a := actorPlayer{
		player:   p,
		spawns:   make(map[string]actorSpawn),
		handlers: make(map[string]actorHandler),
		previous: make(map[[2]string][]uint16),
		paused:   make(map[string][]actorOp),
		pending:  make(map[string]*playRound),
	}
	for _, pool := range prog.threadPools {
		if err := p.step(pool.line); err != nil {
			return err
		}
	}
	for _, sup := range prog.supervisors {
		if err := p.step(sup.line); err != nil {
			return err
		}
	}
	for _, s := range prog.spawns {
		if err := p.step(s.line); err != nil {
			return err
		}
		a.spawns[s.name] = s
	}
	for _, h := range prog.handlers {
		a.handlers[h.role+"/"+h.kind] = h
	}

	// The compiler stores both arms inline. Skip to the matching else/end
	// without evaluating conditions or emitting steps in an untaken arm.
	skip := 0
	for _, op := range prog.ops {
		if skip > 0 {
			switch op.opKind {
			case actorOpIf:
				skip++
			case actorOpElse:
				if skip == 1 {
					skip = 0
				}
			case actorOpEnd:
				skip--
			}
			continue
		}
		switch op.opKind {
		case actorOpIf:
			ok, err := p.condition(&instruction{line: op.line, cond: op.cond})
			if err != nil {
				return op.err("%v", err)
			}
			if !ok {
				skip = 1
			}
		case actorOpElse:
			skip = 1
		case actorOpEnd:
		default:
			if err := a.run(op); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *actorPlayer) run(op actorOp) error {
	switch op.opKind {
	case actorOpExpect:
		return a.instruction(&instruction{line: op.line, op: "expect", cond: op.cond, reason: op.reason, expectText: op.expectText})
	case actorOpBind:
		return a.instruction(&instruction{line: op.line, op: "bind", name: op.bind, expr: op.bindExpr})
	case actorOpFail:
		return a.instruction(&instruction{line: op.line, op: "fail", expr: op.reason})
	}
	if err := a.step(op.num); err != nil {
		return err
	}
	switch op.opKind {
	case actorOpRest:
		return nil
	case actorOpGroupAwait, actorOpGroupTally:
		return a.await(op)
	case actorOpLegacy, actorOpGroupSend:
		if op.control.op != "" {
			return a.control(op.control)
		}
		if op.from == "" {
			return a.await(op)
		}
		if op.payload.ref != "" {
			op.payload.tokens = a.vars[op.payload.ref]
		}
		if len(op.payload.tokens) == 0 {
			return op.err("empty request")
		}
		if a.score != nil {
			a.score.frame(op.num, op.from, op.kind, op.payload.tokens, op.ticket, "")
		}
		if err := a.emit(PlayEvent{Line: op.num, From: "a", Name: op.from, Kind: op.kind, Tokens: op.payload.tokens}); err != nil {
			return err
		}
		if queue, paused := a.paused[op.to]; paused {
			a.paused[op.to] = append(queue, op)
			return nil
		}
		return a.deliver(op)
	default:
		return op.err("unsupported actor operation")
	}
}

func (a *actorPlayer) control(c actorControl) error {
	switch c.op {
	case "pause":
		a.paused[c.name] = nil
		return nil
	case "resume":
	case "migrate":
		if err := a.emit(PlayEvent{Output: "Mailbox moved locally. No connection to " + c.arg + "."}); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported actor control %q", c.op)
	}
	queue := a.paused[c.name]
	delete(a.paused, c.name)
	for _, msg := range queue {
		if err := a.deliver(msg); err != nil {
			return err
		}
	}
	return nil
}

func (a *actorPlayer) deliver(op actorOp) error {
	base, index, _, _ := parseIndexedRef(op.to)
	s := a.spawns[base]
	h := a.handlers[s.role+"/"+op.kind]
	round := &playRound{members: 1}
	a.pending[op.ticket] = round
	if op.opKind != actorOpGroupSend {
		return a.receive(round, op, h, op.to, index)
	}
	round.members = s.poolSize
	// Expand lazily so even a very large pool is subject to the event budget.
	for i := range s.poolSize {
		if err := a.receive(round, op, h, fmt.Sprintf("%s[%d]", op.to, i), i); err != nil {
			return err
		}
	}
	return nil
}

func (a *actorPlayer) receive(round *playRound, op actorOp, h actorHandler, to string, index int) error {
	if err := a.spend(len(op.payload.tokens)); err != nil {
		return err
	}
	if err := a.step(h.line); err != nil {
		return err
	}
	key := [2]string{to, op.from}
	outer := a.vars
	defer func() { a.vars = outer }()
	a.vars = map[string][]uint16{
		"previous": a.previous[key],
		"index":    playNumber(uint64(index)),
		h.param:    op.payload.tokens,
	}
	r := h.body
	for r.kind == "" {
		ok, err := a.condition(&instruction{
			line: r.line, cond: r.cond, left: r.left, test: r.op, right: r.right,
		})
		if err != nil {
			if !recoverable(err) {
				return err
			}
			if round.failure == nil {
				round.failure = r.err("%s: %v", to, err)
			}
			if err := a.step(r.num); err != nil {
				return err
			}
			return a.emit(PlayEvent{Output: fmt.Sprintf("%s could not reply: %v", to, err)})
		}
		if ok {
			r = r.yes
		} else {
			r = r.no
		}
	}
	if err := a.step(r.num); err != nil {
		return err
	}
	word := r.value.tokens
	if r.value.ref != "" {
		word = a.vars[r.value.ref]
	}
	reply := PlayEvent{Line: r.num, From: "b", Name: to, Kind: r.kind, Tokens: word}
	if a.score != nil {
		a.score.frame(r.num, to, r.kind, word, "", op.ticket)
	}
	if err := a.emit(reply); err != nil {
		return err
	}
	a.previous[key] = op.payload.tokens
	round.replies = append(round.replies, reply)
	return nil
}

func (a *actorPlayer) await(op actorOp) error {
	round := a.pending[op.ticket]
	delete(a.pending, op.ticket)
	if round.failure != nil && (op.opKind == actorOpLegacy || op.awaitMode == "all") {
		return round.failure
	}
	replies := round.replies
	var word []uint16
	if len(replies) > 0 {
		word = replies[0].Tokens
	}
	if op.opKind != actorOpLegacy {
		replied := len(replies)
		switch {
		case op.opKind == actorOpGroupTally:
			t := &playTally{counts: make(map[string]uint64)}
			for _, r := range replies {
				if r.Kind == "which" && len(r.Tokens) == 0 {
					continue // Abstentions are replies, but do not count as votes.
				}
				t.cast++
				t.counts[numbers(r.Tokens)]++
			}
			a.tallies[op.bind] = t
		case op.awaitMode == "any":
			replied = min(1, len(replies))
		case op.awaitMode == "all":
			for i, r := range replies {
				if !slices.Equal(r.Tokens, word) {
					return op.err("await %s all: member %d disagreed", op.ticket, i)
				}
			}
		case op.awaitMode == "count":
			target, err := a.eval(op.countExpr)
			if err != nil {
				return op.err("%v", err)
			}
			var count uint64
			for _, r := range replies {
				if slices.Equal(r.Tokens, target) {
					count++
				}
			}
			word = playNumber(count)
		}
		a.vars["@members:"+op.ticket] = playNumber(uint64(round.members))
		a.vars["@replied:"+op.ticket] = playNumber(uint64(replied))
	}
	if op.bind != "" && op.opKind != actorOpGroupTally {
		a.vars[op.bind] = word
	}
	return nil
}

type playTally struct {
	cast   uint64
	counts map[string]uint64
}

func (p *player) voteCount(t *playTally, e *expr) (uint64, error) {
	if e == nil {
		return t.cast, nil
	}
	word, err := p.eval(e)
	if err != nil {
		return 0, err
	}
	if err := p.spend(len(word)); err != nil {
		return 0, err
	}
	return t.counts[numbers(word)], nil
}

func (p *player) countTally(e *expr) ([]uint16, error) {
	n, err := p.voteCount(p.tallies[e.name], e.left)
	if err != nil {
		return nil, err
	}
	return playNumber(n), nil
}

func (p *player) vote(cd *cond) (bool, error) {
	t := p.tallies[cd.setName]
	n, err := p.voteCount(t, cd.left)
	if err != nil {
		return false, err
	}
	if cd.op == "veto" {
		return n > 0, nil
	}
	q, err := p.numeric(cd.right)
	if err != nil {
		return false, err
	}
	if cd.op == "quorum" {
		return n >= q, nil
	}
	if q == 0 {
		return false, fmt.Errorf("%s quorum must be at least 1", cd.op)
	}
	if cd.op == "majority" {
		return t.cast >= q && n > t.cast/2, nil
	}
	return t.cast >= q && n == t.cast, nil
}
