package hunt

import (
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
)

// reducer makes a failing function smaller while it keeps failing in the same
// way. Every round tries many smaller versions at once, in one program.
type reducer struct {
	h    *hunter
	fail *failure
}

const maxRounds = 60

func (r *reducer) reduce(u *unit) *unit {
	for range maxRounds {
		next := r.first(r.smaller(u))
		if next == nil {
			break
		}
		u = next.u
	}
	for range maxRounds {
		if r.first(simplerCalls(u, r.fail.args)) == nil {
			break
		}
	}
	return u
}

// first returns the earliest valid candidate that still fails the same way,
// and adopts its call as the failing one.
func (r *reducer) first(cands []*job) *job {
	for chunk := range slices.Chunk(cands, 64) {
		valid := make([]bool, len(chunk))
		inParallel(len(chunk), 4, func(i int) {
			_, err := compile(r.fail.decls, chunk[i].u.text())
			valid[i] = err == nil
		})
		var try []*job
		for i, c := range chunk {
			if valid[i] {
				try = append(try, c)
			}
		}
		if len(try) == 0 {
			continue
		}
		if c := r.search(try); c != nil {
			return c
		}
	}
	return nil
}

func (r *reducer) search(cands []*job) *job {
	fails, _, whole := r.h.batch(r.fail.decls, r.fail.target, cands)
	if whole && len(cands) > 1 { // one bad candidate spoils them all
		mid := len(cands) / 2
		if c := r.search(cands[:mid]); c != nil {
			return c
		}
		return r.search(cands[mid:])
	}
	for i, f := range fails {
		if f != nil && f.kind == r.fail.kind {
			r.fail = f
			return cands[i]
		}
	}
	return nil
}

// smaller lists shorter versions of u, shortest first. Not all are valid.
func (r *reducer) smaller(u *unit) []*job {
	size := len(u.text())
	seen := map[string]bool{}
	var out []*job
	var sizes = map[*job]int{}
	try := func(edit func(c *unit, nodes map[*node]*node, args []eval.Value) []eval.Value) {
		c, nodes := u.clone()
		args := edit(c, nodes, slices.Clone(r.fail.args))
		c.dropHelpers()
		text := c.text()
		if args == nil && len(c.entry.params) > 0 || len(text) >= size || seen[text] {
			return
		}
		seen[text] = true
		j := &job{u: c, calls: [][]eval.Value{args}}
		sizes[j] = len(text)
		out = append(out, j)
	}
	for fi, f := range u.fns() {
		for i, p := range f.params { // drop a parameter nothing reads
			if f != u.entry {
				continue
			}
			try(func(c *unit, _ map[*node]*node, args []eval.Value) []eval.Value {
				e := c.entry
				if e.mentions(p.name) {
					return nil
				}
				e.params = slices.Delete(e.params, i, i+1)
				return slices.Delete(args, i, i+1)
			})
		}
		f.body.walk(func(n *node) {
			replace := func(with *node) {
				try(func(_ *unit, nodes map[*node]*node, args []eval.Value) []eval.Value {
					at := nodes[n]
					if w := nodes[with]; w != nil {
						with = w
					}
					*at = node{t: n.t, op: with.op, stmts: with.stmts, src: with.src}
					return args
				})
			}
			for _, lit := range smallest(n.t) {
				replace(mk(n.t, "literal", lit))
			}
			n.walk(func(d *node) {
				if d != n && d.t.is(n.t) {
					replace(d)
				}
			})
			for i := range n.stmts {
				try(func(_ *unit, nodes map[*node]*node, args []eval.Value) []eval.Value {
					nodes[n].stmts = slices.Delete(nodes[n].stmts, i, i+1)
					return args
				})
				// Write the variable's value where it is read instead.
				first, _ := n.stmts[i].src[0].(string)
				name, isLet := strings.CutPrefix(first, "let ")
				if name, _, _ = strings.Cut(name, ":"); !isLet || len(n.stmts[i].src) != 2 {
					continue
				}
				try(func(c *unit, nodes map[*node]*node, args []eval.Value) []eval.Value {
					at := nodes[n]
					val, ok := at.stmts[i].src[1].(*node)
					if !ok {
						return nil
					}
					at.stmts = slices.Delete(at.stmts, i, i+1)
					uses := 0
					c.fns()[fi].body.walk(func(v *node) {
						if v.op == "var" && v.src[0] == name {
							uses++
							*v = *val
						}
					})
					if uses != 1 {
						return nil
					}
					return args
				})
			}
			// Return an inner value directly.
			if f == u.entry && n != f.body {
				try(func(c *unit, nodes map[*node]*node, args []eval.Value) []eval.Value {
					at := nodes[n]
					body := &node{t: at.t, op: "block", src: []any{at}}
					for _, s := range c.entry.body.stmts {
						if slices.Contains(s.src, any(at)) {
							break
						}
						body.stmts = append(body.stmts, s)
					}
					c.entry.ret, c.entry.body = at.t, body
					return args
				})
			}
		})
	}
	slices.SortStableFunc(out, func(a, b *job) int { return sizes[a] - sizes[b] })
	return out
}

func (f *fn) mentions(name string) bool {
	u := unit{entry: &fn{name: "x", ret: f.ret, body: f.body}}
	return slices.Contains(strings.FieldsFunc(u.text(), func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}), name)
}

func (u *unit) dropHelpers() {
	var b strings.Builder
	u.entry.body.write(&b, "")
	u.helpers = slices.DeleteFunc(u.helpers, func(h *fn) bool { return !strings.Contains(b.String(), h.name+"(") })
}

// smallest lists the plainest values of t.
func smallest(t *typ) []string {
	switch t.kind {
	case kUnit:
		return []string{"()"}
	case kBool:
		return []string{"true", "false"}
	case kInt:
		return []string{intText(t, 0), intText(t, 1)}
	case kUInt:
		n := strings.TrimPrefix(t.name, "UInt")
		return []string{"0u" + n, "1u" + n}
	case kFixed:
		return []string{"fixed(0, " + string(rune('0'+t.scale)) + ")", "fixed(1, " + string(rune('0'+t.scale)) + ")"}
	case kFloat:
		return []string{"0.0", "1.0"}
	case kTime:
		return []string{"timestamp(0, ms)"}
	case kDur:
		return []string{"duration(0, ms)"}
	case kText:
		return []string{`""`, `"a"`}
	case kBytes:
		return []string{`b""`, `b"a"`}
	case kOption:
		return []string{"None"}
	case kSeq:
		return []string{"[]"}
	case kMap:
		return []string{"map_new()"}
	case kSet:
		return []string{"set_new()"}
	case kQueue:
		return []string{"queue_new()"}
	case kPQueue:
		return []string{"pqueue_new()"}
	case kResult:
		var out []string
		for _, s := range smallest(t.elem) {
			out = append(out, "Ok("+s+")")
		}
		for _, s := range smallest(t.key) {
			out = append(out, "Err("+s+")")
		}
		return out
	}
	return nil
}

// simplerCalls lists calls of u with one argument made simpler.
func simplerCalls(u *unit, args []eval.Value) []*job {
	var out []*job
	for i, a := range args {
		for _, v := range simpler(a) {
			next := slices.Clone(args)
			next[i] = v
			out = append(out, &job{u: u, calls: [][]eval.Value{next}})
		}
	}
	return out
}

func simpler(v eval.Value) []eval.Value {
	var out []eval.Value
	switch v.Kind {
	case eval.ValBool:
		if v.BoolVal {
			out = append(out, eval.BoolVal(false))
		}
	case eval.ValUInt:
		for _, n := range []uint64{0, 1, 2, v.UintVal / 2, v.UintVal - 1} {
			if n < v.UintVal {
				c := v
				c.UintVal = n
				out = append(out, c)
			}
		}
	case eval.ValInt, eval.ValFixed, eval.ValTimestamp, eval.ValDuration:
		toward := v.IntVal - 1
		if v.IntVal < 0 {
			toward = v.IntVal + 1
		}
		for _, n := range []int64{0, 1, -1, v.IntVal / 2, toward} {
			// Strictly nearer to zero, with 1 simpler than -1.
			if n > min(v.IntVal, -v.IntVal-1) && n < max(v.IntVal, -v.IntVal) {
				c := v
				c.IntVal = n
				out = append(out, c)
			}
		}
	case eval.ValFloat64:
		for _, f := range []float64{0, 1} {
			if v.FloatVal != f && (v.FloatVal != 0 && v.FloatVal != 1 || f < v.FloatVal) {
				out = append(out, eval.Float64Val(f, v.FloatPolicy))
			}
		}
	case eval.ValString:
		rs := []rune(v.StrVal)
		for i, r := range rs {
			out = append(out, eval.StringVal(string(slices.Concat(rs[:i], rs[i+1:]))))
			if r != 'a' {
				c := slices.Clone(rs)
				c[i] = 'a'
				out = append(out, eval.StringVal(string(c)))
			}
		}
	case eval.ValBytes:
		for i, b := range v.BytesVal {
			out = append(out, eval.BytesVal(slices.Concat(v.BytesVal[:i], v.BytesVal[i+1:])))
			if b != 'a' {
				c := slices.Clone(v.BytesVal)
				c[i] = 'a'
				out = append(out, eval.BytesVal(c))
			}
		}
	case eval.ValOption, eval.ValResult:
		if v.Inner == nil {
			break
		}
		if v.IsSome {
			out = append(out, eval.OptionNone())
		}
		for _, in := range simpler(*v.Inner) {
			c := v
			c.Inner = &in
			out = append(out, c)
		}
	case eval.ValSeq, eval.ValSet, eval.ValTuple:
		if v.Kind != eval.ValTuple {
			for i := range v.Elems {
				c := v
				c.Elems = slices.Concat(v.Elems[:i], v.Elems[i+1:])
				out = append(out, c)
			}
		}
		for i, e := range v.Elems {
			for _, s := range simpler(e) {
				c := v
				c.Elems = slices.Clone(v.Elems)
				c.Elems[i] = s
				if v.Kind == eval.ValSet {
					if c.Elems = distinct(c.Elems); len(c.Elems) < len(v.Elems) {
						continue // the same as dropping one
					}
				}
				out = append(out, c)
			}
		}
	case eval.ValMap:
		for i, e := range v.Entries {
			c := v
			c.Entries = slices.Concat(v.Entries[:i], v.Entries[i+1:])
			out = append(out, c)
			for _, s := range simpler(e.Value) {
				c := v
				c.Entries = slices.Clone(v.Entries)
				c.Entries[i].Value = s
				out = append(out, c)
			}
		}
	case eval.ValRecord, eval.ValChoice:
		for i, f := range v.Fields {
			for _, s := range simpler(f.Value) {
				c := v
				c.Fields = slices.Clone(v.Fields)
				c.Fields[i].Value = s
				out = append(out, c)
			}
		}
	}
	return out
}
