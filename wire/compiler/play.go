package compiler

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/grammar"
)

// PlayEvent is a source step, a frame payload, or a rendered result.
// Frame fields follow the native JSON trace but carry no signed receipt.
type PlayEvent struct {
	Step      int      `json:"step,omitempty"`
	Test      *bool    `json:"test,omitempty"`
	Iteration int      `json:"iteration,omitempty"`
	Line      int      `json:"Line,omitempty"`
	Name      string   `json:"Name,omitempty"`
	From      string   `json:"From,omitempty"`
	Kind      string   `json:"Kind,omitempty"`
	Tokens    []uint16 `json:"Tokens,omitempty"`
	Output    string   `json:"output,omitempty"`
}

type player struct {
	score      *conversationTrace
	version    int
	vars       map[string][]uint16
	sets       map[string]wordSet
	tallies    map[string]*playTally
	events     []PlayEvent
	work, size int

	check    grammar.Checker
	refs     map[string]string
	parts    map[string][]uint16
	current  *refrainDecl
	depth    int
	routes   map[string]string
	ruling   string
	recourse []string
}

// Play interprets the checked source with its declared inputs. It returns the
// trace up to the point of failure and never starts a server or opens a handset.
func Play(src []byte, decision string) ([]PlayEvent, error) {
	return play(src, decision, nil)
}

func play(src []byte, decision string, score *conversationTrace) ([]PlayEvent, error) {
	if fari5.IsFari5(src) {
		if err := Check(src); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("F5-TARGET: a conversation needs timed host events, use faric run -target go with a replay")
	}
	if syntax.IsFari4(src) {
		return playFari4(src, decision, score)
	}
	c, err := parseSource(src)
	if err != nil {
		return nil, err
	}
	p := &player{score: score, version: c.version, vars: make(map[string][]uint16), sets: c.sets}
	if c.actorProgram {
		err = p.playActors(c)
	} else {
		err = p.stream(c, decision)
	}
	// An explicit fail "" must still be visible to a JSON player. Preserve
	// the empty message inside the evaluator for recourse bindings.
	if err != nil && err.Error() == "" {
		err = errors.New("Fari execution failed")
	}
	return p.events, err
}

// Neither interpreter limits nor host errors may be swallowed by recourse.
// Return and break similarly unwind blocks until their enclosing call or loop.
type playStop struct{ error }
type playReturn []uint16

func (playReturn) Error() string { return "return outside refrain" }

var playBreak = errors.New("break outside loop")

func recoverable(err error) bool {
	switch err.(type) {
	case playStop, playReturn:
		return false
	}
	return err != nil && err != playBreak
}

func (p *player) spend(n int) error {
	if n < 0 || n > 4_000_000-p.work {
		return playStop{errors.New("player work limit exceeded")}
	}
	p.work += n
	return nil
}

func (p *player) emit(e PlayEvent) error {
	cost := len(e.Tokens) + len(e.Output) + len(e.Name) + len(e.From) + len(e.Kind)
	if len(p.events) >= 10_000 || cost > 256_000-p.size {
		return playStop{errors.New("player trace limit exceeded")}
	}
	p.size += cost
	p.events = append(p.events, e)
	return nil
}

func (p *player) step(n int) error {
	if n == 0 {
		return nil
	}
	return p.emit(PlayEvent{Step: n})
}

func (p *player) stream(c *compiler, decision string) error {
	p.refs = make(map[string]string)
	p.parts = make(map[string][]uint16)
	p.routes = make(map[string]string)
	if p.version >= 2 {
		p.check = grammar.NewCheckerV1()
	}

	ir, defaults, inputLine, inputs := c.ir, c.defaults, c.inputLine, c.namedInputs
	decisions, err := extractDecisions(ir)
	if err != nil {
		return err
	}
	check := func(body []*instruction) error {
		if _, err := checkRulingBool(body); err != nil {
			return err
		}
		_, _, _, err := collectAndCheckRoutes(body)
		return err
	}
	if len(decisions) > 0 {
		var selected *decisionDecl
		var names []string
		for _, d := range decisions {
			if err := check(d.body); err != nil {
				return d.line.err("decision %s: %v", d.name, err)
			}
			names = append(names, d.name)
			if d.name == decision || (decision == "" && len(decisions) == 1) {
				selected = d
			}
		}
		if selected == nil {
			if decision != "" {
				return fmt.Errorf("unknown decision %q", decision)
			}
			return fmt.Errorf("select a decision (available: %s)", strings.Join(names, ", "))
		}
		if err := p.step(selected.line.num); err != nil {
			return err
		}
		maps.Copy(p.sets, selected.localSets)
		ir, defaults, inputLine, inputs = selected.body, selected.defaults, selected.inputLine, selected.namedInputs
	} else if decision != "" {
		return fmt.Errorf("unknown decision %q", decision)
	} else if err := check(ir); err != nil {
		return err
	}
	if defaults != nil {
		if err := p.step(inputLine); err != nil {
			return err
		}
		p.vars["input"] = defaults
	}
	for _, ni := range inputs {
		if err := p.step(ni.line.num); err != nil {
			return err
		}
		p.vars[ni.name] = ni.tokens
	}
	if err := p.block(ir); err != nil {
		return err
	}
	if err := p.check.Finish(); err != nil {
		return err
	}
	if p.ruling != "" {
		if err := p.emit(PlayEvent{Output: p.ruling}); err != nil {
			return err
		}
	}
	if len(p.recourse) > 0 {
		if err := p.emit(PlayEvent{Output: fmt.Sprintf("recourse: %q", p.recourse)}); err != nil {
			return err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(p.routes)) {
		if err := p.emit(PlayEvent{Output: fmt.Sprintf("%s → %q", path, p.routes[path])}); err != nil {
			return err
		}
	}
	return nil
}

func (p *player) local(body []*instruction) error {
	if err := p.spend(len(p.vars)); err != nil {
		return err
	}
	outer := p.vars
	p.vars = maps.Clone(outer)
	err := p.block(body)
	p.vars = outer
	return err
}

func (p *player) block(ir []*instruction) error {
	for index := 0; index < len(ir); index++ {
		i := ir[index]
		switch i.op {
		case "if":
			ok, err := p.condition(i)
			if err != nil {
				return err
			}
			alt, end := findBlockBounds(ir, index)
			if alt < 0 {
				alt = end
			}
			if ok {
				err = p.local(ir[index+1 : alt])
			} else if alt < end {
				err = p.local(ir[alt+1 : end])
			}
			if err != nil {
				return err
			}
			index = end
		case "repeat":
			_, end := findBlockBounds(ir, index)
			for n := 1; n <= i.count; n++ {
				if err := p.emit(PlayEvent{Step: i.num, Iteration: n}); err != nil {
					return err
				}
				err := p.local(ir[index+1 : end])
				if err == playBreak {
					break
				}
				if err != nil {
					return err
				}
			}
			index = end
		default:
			if err := p.instruction(i); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *player) condition(i *instruction) (bool, error) {
	var ok bool
	var err error
	switch {
	case i.threshold != "":
		err = playStop{i.err("recalled memory requires the native Fari runtime")}
	case i.cond != nil:
		ok, err = p.test(i.cond)
	default:
		ok = slices.Equal(p.vars[i.left], p.vars[i.right]) != (i.test == "!=")
	}
	return ok, p.traceTest(i.num, ok, err)
}

// A guard that fails to evaluate still ran. Keep its line in the trace
// without claiming a boolean result or changing the error seen by recourse.
func (p *player) traceTest(line int, ok bool, err error) error {
	event := PlayEvent{Step: line}
	if err == nil {
		event.Test = &ok
	}
	if emitErr := p.emit(event); emitErr != nil {
		return emitErr
	}
	return err
}

func (p *player) instruction(i *instruction) error {
	if plainStep(i) {
		if err := p.step(i.num); err != nil {
			return err
		}
	}
	if i.op == "expect" {
		ok, err := p.condition(i)
		if err != nil {
			return err
		}
		return p.expect(i, ok)
	}
	// On a simple statement the only guard is "unless".
	if i.cond != nil {
		skip, err := p.condition(i)
		if err != nil || skip {
			return err
		}
	}
	switch i.op {
	case "rest", "refrain":
		return nil
	case "memory", "recent", "remember":
		return playStop{i.err("persistent memory requires the native Fari runtime")}
	case "break":
		return playBreak
	case "return":
		w, err := p.eval(i.expr)
		if err != nil {
			return err
		}
		return playReturn(w)
	case "send":
		return p.send(i)
	case "serve":
		if err := p.serve(i); err != nil {
			return playStop{i.err("%v", err)}
		}
	case "bind":
		w, err := p.eval(i.expr)
		if i.reason != nil && recoverable(err) {
			w, err = p.eval(i.reason)
		}
		if err != nil {
			return err
		}
		p.vars[i.name] = w
	case "fail":
		return p.failure(i.expr)
	case "match_bind", "match_stmt":
		return p.match(i)
	case "encore", "recourse_tail":
		rows, rec := splitMatchRecourse(i.matchRows)
		var err error
		for n := 1; n <= i.count+1; n++ {
			if i.op == "encore" {
				if err := p.emit(PlayEvent{Step: i.num, Iteration: n}); err != nil {
					return err
				}
			}
			err = p.local(rows[0].body)
			if !recoverable(err) {
				return err
			}
		}
		return p.handle(rec, err)
	case "ruling":
		if p.ruling != "" {
			return errors.New("duplicate ruling")
		}
		v, err := p.value(i.expr)
		if err != nil {
			return err
		}
		reason, err := p.value(i.reason)
		if err != nil {
			return err
		}
		p.ruling = fmt.Sprintf("ruling: %s value=%q reason=%q", i.kind, v, reason)
	case "recourse_ladder":
		var items []string
		for _, item := range i.matchCols {
			v, err := p.value(item)
			if err != nil {
				return err
			}
			if v == "" {
				return errors.New("empty item in recourse ladder")
			}
			items = append(items, v)
		}
		p.recourse = append(p.recourse, items...)
	default:
		return playStop{i.err("unsupported operation %q in player", i.op)}
	}
	return nil
}

func (p *player) send(i *instruction) error {
	w := i.tokens
	if i.copyName != "" {
		w = p.vars[i.copyName]
	}
	// Synthetic references stay internal to the grammar checker. Actual word
	// lengths can differ from the conservative bounds used at compile time.
	id := fmt.Sprintf("%064x", len(p.events)+1)
	if err := p.check.Accept(i.who, i.kind, len(w), p.refs[i.reply], id); err != nil {
		return playStop{i.err("%s: %v", i.name, err)}
	}
	if p.score != nil {
		p.score.frame(i.num, i.who, i.kind, w, id, p.refs[i.reply])
	}
	p.refs[i.name] = id
	switch i.kind {
	case "part":
		p.parts[i.who] = append(p.parts[i.who], w...)
	case "end":
		w = append(p.parts[i.who], w...)
		delete(p.parts, i.who)
	case "cancel":
		delete(p.parts, i.who)
	}
	p.vars[i.name] = w
	return p.emit(PlayEvent{Line: i.num, Name: i.name, From: i.who, Kind: i.kind, Tokens: w})
}

func (p *player) serve(i *instruction) error {
	if _, exists := p.routes[i.name]; exists {
		return fmt.Errorf("duplicate route %q", i.name)
	}
	w := p.vars[i.copyName]
	maxSymbols := p.check.Limits().StreamSymbols
	if len(w) == 0 || len(w) > maxSymbols {
		return fmt.Errorf("serve requires 2 to %d symbols", maxSymbols)
	}
	if err := p.spend(len(w)); err != nil {
		return err
	}
	text, err := playValue(w, i.expr)
	if err != nil {
		return err
	}
	p.routes[i.name] = text + "\n"
	return nil
}

func playValue(w []uint16, e *expr) (string, error) {
	if e != nil && e.vkind == kindBool {
		if len(w) != 1 || w[0] > 1 {
			return "", errors.New("expected boolean")
		}
		return strconv.FormatBool(w[0] == 1), nil
	}
	return playText(w)
}

func (p *player) value(e *expr) (string, error) {
	if e == nil {
		return "", nil
	}
	w, err := p.eval(e)
	if err != nil {
		return "", err
	}
	if err := p.spend(len(w)); err != nil {
		return "", err
	}
	return playValue(w, e)
}

func (p *player) message(msg *expr) (string, error) {
	w, err := p.eval(msg)
	if err != nil {
		return "", err
	}
	if err := p.spend(len(w)); err != nil {
		return "", err
	}
	s, err := playText(w)
	if err != nil {
		return "invalid failure message", nil
	}
	return s, nil
}

func (p *player) failure(msg *expr) error {
	s, err := p.message(msg)
	if err != nil {
		return err
	}
	return errors.New(s)
}

func (p *player) expect(i *instruction, ok bool) error {
	if ok {
		return nil
	}
	source := i.expectText
	if source == "" {
		source = i.text
	}
	message := i.err("%s failed", source)
	if i.reason != nil {
		reason, err := p.message(i.reason)
		if err != nil {
			return err
		}
		return fmt.Errorf("%v: %s", message, reason)
	}
	return message
}

func (p *player) match(i *instruction) error {
	rows, rec := splitMatchRecourse(i.matchRows)
	err := p.runRows(i, rows)
	if rec == nil || !recoverable(err) {
		return err
	}
	if i.op == "match_stmt" {
		return p.handle(rec, err)
	}
	if err := p.step(rec.line.num); err != nil {
		return err
	}
	if err := p.bindError(rec, err); err != nil {
		return err
	}
	defer delete(p.vars, rec.errVar)
	return p.bindRow(i.name, rec)
}

func (p *player) runRows(i *instruction, rows []matchRow) error {
	cols := make([][]uint16, len(i.matchCols))
	for k, e := range i.matchCols {
		w, err := p.eval(e)
		if err != nil {
			return err
		}
		cols[k] = w
	}
	for _, row := range rows {
		if slices.ContainsFunc(row.cells, func(cell matchCell) bool { return cell.kind != cellWild }) {
			ok, err := p.matches(cols, row.cells)
			if err := p.traceTest(row.line.num, ok, err); err != nil {
				return err
			}
			if !ok {
				continue
			}
		} else if row.stmt == nil {
			if err := p.step(row.line.num); err != nil {
				return err
			}
		}
		if row.stmt != nil {
			return p.local([]*instruction{row.stmt})
		}
		return p.bindRow(i.name, &row)
	}
	return i.err("no matching row")
}

func (p *player) bindRow(name string, row *matchRow) error {
	if row.failExpr != nil {
		return p.failure(row.failExpr)
	}
	w, err := p.eval(row.valExpr)
	if err == nil {
		p.vars[name] = w
	}
	return err
}

func (p *player) bindError(rec *matchRow, err error) error {
	if rec.errVar != "" {
		if costErr := p.spend(2 * len(err.Error())); costErr != nil {
			return costErr
		}
		p.vars[rec.errVar] = playASCII(err.Error())
	}
	return nil
}

func (p *player) handle(rec *matchRow, err error) error {
	if rec == nil || !recoverable(err) {
		return err
	}
	if err := p.bindError(rec, err); err != nil {
		return err
	}
	defer delete(p.vars, rec.errVar)
	return p.local(rec.body)
}

func (p *player) call(d *refrainDecl, args [][]uint16) ([]uint16, error) {
	// The checked IR leaves the target nil only for a self call.
	depth := 1
	if d == nil {
		d = p.current
		depth = p.depth + 1
	}
	if err := p.step(d.line.num); err != nil {
		return nil, err
	}
	if d.recursive && depth > d.depth {
		return nil, fmt.Errorf("refrain %s exceeded depth %d", d.name, d.depth)
	}
	outer, current, level := p.vars, p.current, p.depth
	defer func() { p.vars, p.current, p.depth = outer, current, level }()
	p.current, p.depth = d, depth
	p.vars = make(map[string][]uint16, len(d.params))
	for k, name := range d.params {
		p.vars[name] = args[k]
	}
	err := p.local(d.body)
	err = p.handle(d.recourse, err)
	if w, ok := err.(playReturn); ok {
		return []uint16(w), nil
	}
	if err == nil {
		err = fmt.Errorf("refrain %s did not return", d.name)
	}
	return nil, err
}
