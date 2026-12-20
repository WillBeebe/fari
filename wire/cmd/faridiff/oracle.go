package main

import (
	"cmp"
	"strconv"
)

// Evaluate the small generator grammar before rendering either Fari source.
// A shared front-end or interpreter bug can affect the source and its control
// identically. This oracle never supplies observations to the sampler.
func (e expr) replies(state uint64, events []event) []reply {
	out := make([]reply, len(events))
	for i, ev := range events {
		hit := e.test(state, ev)
		if hit {
			state = ev.Value
		}
		out[i] = reply{Value: state, Flag: hit}
	}
	return out
}

func (e expr) test(old uint64, ev event) bool {
	sub := func(i int) bool { return e.kids[i].test(old, ev) }
	switch e.op {
	case "", "ordinal":
		return ev.Flag
	case "not":
		return !sub(0)
	case "and":
		return sub(0) && sub(1)
	case "or":
		return sub(0) || sub(1)
	case "if":
		if sub(0) {
			return sub(1)
		}
		return sub(2)
	case "capture":
		return old == ev.Value
	case "guardAnd", "guardOr":
		if old == 0 {
			return e.op == "guardOr"
		}
		return ev.Value/old > 1
	}

	number := func(x string) uint64 {
		switch x {
		case "old":
			return old
		case "value":
			return ev.Value
		case "length":
			return uint64(len(ev.Text))
		}
		n, err := strconv.ParseUint(x, 10, 64)
		if err != nil {
			panic(err)
		}
		return n
	}
	var order int
	if e.left == "text" {
		literal, err := strconv.Unquote(e.right)
		if err != nil {
			panic(err)
		}
		order = cmp.Compare(ev.Text, literal)
	} else {
		order = cmp.Compare(number(e.left), number(e.right))
	}
	switch e.op {
	case "==", "match":
		return order == 0
	case "!=":
		return order != 0
	case "<":
		return order < 0
	case ">":
		return order > 0
	case "<=":
		return order <= 0
	case ">=":
		return order >= 0
	}
	panic("unknown generator operator " + e.op)
}
