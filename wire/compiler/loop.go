package compiler

import (
	"maps"
	"regexp"
)

// Retained until Stage 1B migrates fari2.go, actors.go, and thread_pool.go to isIdent.
var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func bound(l line, raw string, max int) (int, error) {
	if len(raw) == 0 || raw[0] < '1' || raw[0] > '9' {
		return 0, l.err("expected an integer from 1 to %d", max)
	}
	n := int(raw[0] - '0')
	for i := 1; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			return 0, l.err("expected an integer from 1 to %d", max)
		}
		d := int(c - '0')
		if n > (max-d)/10 {
			return 0, l.err("expected an integer from 1 to %d", max)
		}
		n = n*10 + d
	}
	if n > max {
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
	w1, rest := splitFirstField(l.text)
	if w1 != "memory" {
		return nil
	}
	w2, tail := splitFirstField(rest)
	if w2 == "=" {
		return nil
	}
	if w2 == "" || tail != "" || !isIdent(w2) || c.checkBindName(l, w2) != nil {
		return l.err("expected memory NAME")
	}
	c.memory = w2
	ins := &instruction{line: l, op: "memory", name: c.memory, page: 16}
	var seenCodec, seenPersist, seenRetain, seenPage bool
	c.lines = c.lines[1:]
	for len(c.lines) > 0 {
		option := c.lines[0]
		c.lines = c.lines[1:]
		if option.text == "end" {
			if !seenCodec || !seenPersist || !seenRetain {
				return l.err("memory requires codec gorilla, retain N and persist")
			}
			c.ir = append(c.ir, ins)
			return nil
		}
		k, orest := splitFirstField(option.text)
		v, otail := splitFirstField(orest)
		switch k {
		case "codec":
			if seenCodec {
				return option.err("duplicate memory option %s", k)
			}
			seenCodec = true
			if v != "gorilla" || otail != "" {
				return option.err("expected codec gorilla, retain N, page N or persist")
			}
		case "persist":
			if seenPersist {
				return option.err("duplicate memory option %s", k)
			}
			seenPersist = true
			if option.text != "persist" {
				return option.err("expected codec gorilla, retain N, page N or persist")
			}
		case "retain":
			if seenRetain {
				return option.err("duplicate memory option %s", k)
			}
			seenRetain = true
			if v == "" || otail != "" {
				return option.err("expected codec gorilla, retain N, page N or persist")
			}
			n, err := bound(option, v, 1<<20)
			if err != nil {
				return err
			}
			ins.count = n
		case "page":
			if seenPage {
				return option.err("duplicate memory option %s", k)
			}
			seenPage = true
			if v == "" || otail != "" {
				return option.err("expected codec gorilla, retain N, page N or persist")
			}
			n, err := bound(option, v, c.lim.MemoryPageRows)
			if err != nil {
				return err
			}
			ins.page = n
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
func (c *compiler) loop(l line) error {
	if err := c.finish(); err != nil {
		return l.err("finish streams before loop: %v", err)
	}
	ins := &instruction{line: l}
	f0, rest := splitFirstField(l.text)
	f1, rest := splitFirstField(rest)
	var countRaw string
	switch {
	case f0 == "repeat" && f1 != "" && rest == "":
		ins.op = "repeat"
		countRaw = f1
	case f0 == "for":
		f2, r2 := splitFirstField(rest)
		f3, r3 := splitFirstField(r2)
		f4, r4 := splitFirstField(r3)
		f5, r5 := splitFirstField(r4)
		f6, tail := splitFirstField(r5)
		if f6 == "" || tail != "" || f3 != "in" || f5 != "last" {
			return l.err("expected repeat N or for observation decision in NAME last N")
		}
		if c.memory == "" || f4 != c.memory {
			return l.err("unknown memory %q", f4)
		}
		ins.op, ins.left, ins.right = "recent", f1, f2
		if f1 == f2 {
			return l.err("loop bindings must be distinct")
		}
		for _, name := range [2]string{f1, f2} {
			if !isIdent(name) || c.checkBindName(l, name) != nil {
				return l.err("invalid or duplicate loop binding %q", name)
			}
		}
		countRaw = f6
	default:
		return l.err("expected repeat N or for observation decision in NAME last N")
	}
	n, err := bound(l, countRaw, c.lim.LoopCount)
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
	c.blockDepth++
	c.loopDepth++
	err = c.block()
	c.loopDepth--
	c.blockDepth--
	if err != nil {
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
	if c.work > c.lim.ExpandedWork {
		return l.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
	}
	c.names, c.outside = outer, previous
	c.lines = c.lines[1:]
	c.ir = append(c.ir, &instruction{op: "end"})
	return nil
}
