package compiler

import (
	"maps"
	"regexp"
	"strconv"
	"strings"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func bound(l line, raw string, max int) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > max || strconv.Itoa(n) != raw {
		return 0, l.err("expected an integer from 1 to %d", max)
	}
	return n, nil
}

// One named persistent memory per program. Both backends configure the
// same storage before opening their first frame.
func (c *compiler) declaration() error {
	if len(c.lines) == 0 {
		return nil
	}
	l := c.lines[0]
	fields := strings.Fields(l.text)
	if fields[0] != "memory" || len(fields) > 1 && fields[1] == "=" {
		return nil
	}
	if len(fields) != 2 || !identifier.MatchString(fields[1]) || fields[1] == "input" {
		return l.err("expected memory NAME")
	}
	c.memory = fields[1]
	ins := &instruction{line: l, op: "memory", name: c.memory, page: 16}
	seen := map[string]bool{}
	c.lines = c.lines[1:]
	for len(c.lines) > 0 {
		option := c.lines[0]
		c.lines = c.lines[1:]
		f := strings.Fields(option.text)
		if option.text == "end" {
			if !seen["codec"] || !seen["persist"] || !seen["retain"] {
				return l.err("memory requires codec gorilla, retain N and persist")
			}
			c.ir = append(c.ir, ins)
			return nil
		}
		if seen[f[0]] {
			return option.err("duplicate memory option %s", f[0])
		}
		seen[f[0]] = true
		switch {
		case len(f) == 2 && f[0] == "codec" && f[1] == "gorilla":
		case option.text == "persist":
		case len(f) == 2 && (f[0] == "retain" || f[0] == "page"):
			limit := limits.V0.MemoryPageRows
			if f[0] == "retain" {
				limit = 1 << 20
			}
			n, err := bound(option, f[1], limit)
			if err != nil {
				return err
			}
			if f[0] == "retain" {
				ins.count = n
			} else {
				ins.page = n
			}
		default:
			return option.err("expected codec gorilla, retain N, page N or persist")
		}
	}
	return l.err("missing end for memory")
}

// Each iteration starts and ends without open streams. Its only new reply
// rights refer to local frames, and it cannot consume an outer question.
// Checking the body once therefore covers every iteration, including nested
// loops. The runtime creates fresh frame IDs on each trip through the body.
func (c *compiler) loop(l line, f []string) error {
	if err := c.finish(); err != nil {
		return l.err("finish streams before loop: %v", err)
	}
	ins := &instruction{line: l}
	switch {
	case f[0] == "repeat" && len(f) == 2:
		ins.op = "repeat"
	case f[0] == "for" && len(f) == 7 && f[3] == "in" && f[5] == "last":
		if c.memory == "" || f[4] != c.memory {
			return l.err("unknown memory %q", f[4])
		}
		ins.op, ins.left, ins.right = "recent", f[1], f[2]
		if f[1] == f[2] {
			return l.err("loop bindings must be distinct")
		}
		for _, name := range f[1:3] {
			if _, ok := c.names[name]; ok || name == "input" || !identifier.MatchString(name) {
				return l.err("invalid or duplicate loop binding %q", name)
			}
		}
	default:
		return l.err("expected repeat N or for observation decision in NAME last N")
	}
	n, err := bound(l, f[len(f)-1], limits.V0.LoopCount)
	if err != nil {
		return err
	}
	ins.count = n
	c.ir = append(c.ir, ins)
	outer, previous := c.names, c.outside
	c.outside = outer
	c.names = maps.Clone(outer)
	if ins.op == "recent" {
		// A decoded word may be sent, but cannot itself cite or stand in for
		// a signed receipt in the new conversation.
		c.names[ins.left] = value{count: 15}
		c.names[ins.right] = value{count: 15}
	}
	start := c.work
	if err := c.block(); err != nil {
		return err
	}
	if len(c.lines) == 0 || c.lines[0].text != "end" {
		return l.err("missing end for loop")
	}
	if c.work == start {
		return l.err("empty loop")
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams inside loop: %v", err)
	}
	c.work = start + (c.work-start)*n
	if c.work > limits.V0.ExpandedWork {
		return l.err("expanded work exceeds %d instructions", limits.V0.ExpandedWork)
	}
	c.names, c.outside = outer, previous
	c.lines = c.lines[1:]
	c.ir = append(c.ir, &instruction{op: "end"})
	return nil
}
