package hunt

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/harness"
)

// gen writes random programs. Everything it builds is meant to type-check;
// the caller drops the few that the verifier still refuses.
type gen struct {
	r       *harness.RNG
	decls   []string
	records []*typ
	choices []*typ
	names   int
	host    bool // use Float64 and regular expressions, which Erlang declines
	small   bool // stay within what WebAssembly compiles

	// The types and sizes the current function draws from. Few of each, so
	// that values made in one place fit in another.
	ints, fixed          []*typ
	textSizes, collSizes []uint64
}

// palette picks new types and sizes for the next function.
func (g *gen) palette() {
	g.ints = []*typ{pick(g.r, ints), pick(g.r, ints), pick(g.r, ints)}
	g.fixed = []*typ{pick(g.r, fixedTypes)}
	g.textSizes = []uint64{pick(g.r, textSizes), pick(g.r, textSizes)}
	g.collSizes = []uint64{pick(g.r, collSizes), pick(g.r, collSizes)}
}

func newGen(r *harness.RNG, small bool) *gen {
	g := &gen{r: r, small: small, host: r.Uint64n(3) == 0, ints: ints, fixed: fixedTypes, textSizes: textSizes, collSizes: collSizes}
	enum := &typ{kind: kChoice, name: "C0", jsonForm: g.chance(50)}
	for i := range 2 + g.n(3) {
		enum.variants = append(enum.variants, variant{name: fmt.Sprintf("E%d", i)})
	}
	g.declare(enum)
	for i := range 2 {
		rec := &typ{kind: kRecord, name: fmt.Sprintf("R%d", i), jsonForm: g.chance(50)}
		for j := range 1 + g.n(3) {
			rec.fields = append(rec.fields, field{fmt.Sprintf("f%d", j), g.orderable(1)})
		}
		g.declare(rec)
	}
	sum := &typ{kind: kChoice, name: "C1"}
	for i := range 2 + g.n(2) {
		v := variant{name: fmt.Sprintf("S%d", i)}
		for j := range g.n(3) {
			v.fields = append(v.fields, field{fmt.Sprintf("p%d", j), g.orderable(1)})
		}
		sum.variants = append(sum.variants, v)
	}
	g.declare(sum)
	return g
}

func (g *gen) n(limit int) int            { return int(g.r.Uint64n(uint64(limit))) }
func (g *gen) chance(of100 int) bool      { return g.n(100) < of100 }
func (g *gen) fresh(prefix string) string { g.names++; return fmt.Sprintf("%s%d", prefix, g.names) }

func (g *gen) declare(t *typ) {
	var b strings.Builder
	if t.kind == kRecord {
		b.WriteString("export record " + t.name)
		if t.jsonForm {
			b.WriteString(` json "closed"`)
		}
		b.WriteString("\n")
		for _, f := range t.fields {
			b.WriteString("  " + f.name + ": " + f.t.name + "\n")
		}
		g.records = append(g.records, t)
	} else {
		b.WriteString("export choice " + t.name)
		if t.jsonForm {
			b.WriteString(` json "string"`)
		}
		b.WriteString("\n")
		for _, v := range t.variants {
			b.WriteString("  " + v.name)
			for i, f := range v.fields {
				b.WriteString([]string{"(", ", "}[min(i, 1)] + f.name + ": " + f.t.name)
			}
			if len(v.fields) > 0 {
				b.WriteString(")")
			}
			b.WriteString("\n")
		}
		g.choices = append(g.choices, t)
	}
	b.WriteString("end\n")
	g.decls = append(g.decls, b.String())
}

var (
	textSizes  = []uint64{1, 2, 4, 8, 16}
	collSizes  = []uint64{1, 2, 3, 5}
	fixedTypes = []*typ{fixedOf(2, 9, "half_even"), fixedOf(2, 9, "half_up"), fixedOf(0, 4, "trunc"), fixedOf(3, 18, "floor"), fixedOf(1, 6, "ceil")}
)

// orderable is a type usable with <, sort and as a key.
func (g *gen) orderable(d int) *typ {
	switch n := g.n(20); {
	case n < 9:
		return pick(g.r, g.ints)
	case n < 10:
		return tBool
	case n < 13:
		return textOf(pick(g.r, g.textSizes))
	case n < 14:
		return bytesOf(pick(g.r, g.textSizes))
	case n < 15:
		return pick(g.r, g.fixed)
	case n < 16:
		return pick(g.r, []*typ{tTime, tDur})
	}
	if d <= 0 {
		return pick(g.r, g.ints)
	}
	switch g.n(4) {
	case 0:
		return optionOf(g.orderable(d - 1))
	case 1:
		return tupleOf(g.orderable(d-1), g.orderable(d-1))
	case 2:
		if len(g.records) > 1 {
			return pick(g.r, g.records)
		}
	}
	if len(g.choices) > 1 {
		return pick(g.r, g.choices)
	}
	return g.choices[0]
}

// value is any type that can cross a function boundary.
func (g *gen) value(d int) *typ {
	if d <= 0 || g.chance(45) {
		if g.host && g.chance(12) {
			return tFloat
		}
		return g.orderable(d)
	}
	kind := g.n(8)
	if g.small && (kind == 3 || kind == 4) {
		kind = 0
	}
	switch kind {
	case 0, 1, 2:
		return seqOf(g.value(d-1), pick(g.r, g.collSizes))
	case 3:
		return mapOf(g.orderable(0), g.value(d-1), pick(g.r, g.collSizes))
	case 4:
		return setOf(g.orderable(d-1), pick(g.r, g.collSizes))
	case 5:
		return optionOf(g.value(d - 1))
	case 6:
		return resultOf(g.value(d-1), pick(g.r, []*typ{tUnit, tU8, textOf(4)}))
	}
	return tupleOf(g.value(d-1), g.value(d-1))
}

// unit writes one function to test, sometimes with a helper.
func (g *gen) unit(name string) *unit {
	u := &unit{}
	g.palette()
	if g.chance(35) {
		h := g.function("h_"+name, nil)
		u.helpers = append(u.helpers, h)
	}
	u.entry = g.function(name, u.helpers)
	u.dropHelpers()
	return u
}

func (g *gen) function(name string, helpers []*fn) *fn {
	f := &fn{name: name}
	b := &body{gen: g, helpers: helpers, fuel: 20 + g.n(40)}
	for range 1 + g.n(3) {
		p := param{g.fresh("a"), g.value(2)}
		f.params = append(f.params, p)
		b.scope = append(b.scope, binding{name: p.name, t: p.t})
	}
	aim := g.n(100)
	if g.small {
		aim = max(aim, 12)
	}
	switch {
	case aim < 12: // decode one of several texts, chosen by an argument
		which := param{g.fresh("a"), tU8}
		f.params = append(f.params, which)
		b.scope = append(b.scope, binding{name: which.name, t: which.t})
		of := g.value(2)
		if g.r.Bool() { // strings are where JSON readers differ most
			of = pick(g.r, []*typ{textOf(8), textOf(16), optionOf(textOf(16)), seqOf(textOf(8), 3)})
		}
		f.ret = resultOf(of, tUnit)
	case aim < 60:
		f.ret = g.anyKind()
	case len(helpers) > 0:
		f.ret = helpers[0].ret
	default:
		f.ret = b.value(2)
	}
	b.ret = f.ret
	f.body = b.block(f.ret, func() *node {
		for range g.n(3) {
			b.statement()
		}
		if aim < 12 {
			return b.decode(f.ret, 3)
		}
		if forms := b.specific(f.ret, 4); aim < 60 && len(forms) > 0 {
			c := pick(b.r, forms) // whatever its weight, so that no operation stays rare
			n := c.write()
			if n.op == "" {
				n.op = c.op
			}
			return n
		}
		return b.expr(f.ret, 4)
	})
	return f
}

// anyKind picks among the kinds of type evenly.
func (g *gen) anyKind() *typ {
	size := pick(g.r, g.collSizes)
	if g.small {
		real := pick(g.r, fixedTypes)
		if g.host && g.r.Bool() {
			real = tFloat
		}
		return pick(g.r, []*typ{tBool, tBool, pick(g.r, ints), pick(g.r, ints), real, optionOf(g.value(1)), optionOf(tU8), seqOf(g.value(1), size), g.value(2)})
	}
	switch g.n(15) {
	case 0:
		return tBool
	case 1, 2:
		return pick(g.r, ints)
	case 3:
		return pick(g.r, fixedTypes)
	case 4:
		if g.host {
			return tFloat
		}
		return tU64
	case 5:
		return pick(g.r, []*typ{tTime, tDur, tI64, tI8}) // the last two for ratios and comparisons
	case 6, 7:
		return textOf(pick(g.r, textSizes))
	case 8:
		return bytesOf(pick(g.r, textSizes))
	case 9:
		return optionOf(pick(g.r, []*typ{tU8, tU32, textOf(8), g.value(1)}))
	case 10:
		return resultOf(pick(g.r, []*typ{pick(g.r, ints), textOf(8)}), tUnit)
	case 11:
		return mapOf(g.orderable(1), g.value(1), size)
	case 12:
		return setOf(g.orderable(1), size)
	}
	return seqOf(pick(g.r, []*typ{textOf(4), tupleOf(g.orderable(0), g.value(0)), g.orderable(1), g.value(1)}), size)
}

// inScope returns the type of some variable that fits, or nil.
func (b *body) inScope(fits func(*typ) bool) *typ {
	var found []*typ
	for _, v := range b.scope {
		if v.args == nil && fits(v.t) {
			found = append(found, v.t)
		}
	}
	if len(found) == 0 || b.chance(20) {
		return nil
	}
	return pick(b.r, found)
}

// near is t, or more often a type of the same kind that a variable has.
func (b *body) near(t *typ, fits func(*typ) bool) *typ {
	if s := b.inScope(func(s *typ) bool { return s.kind == t.kind && fits(s) }); s != nil {
		return s
	}
	return t
}

func anyType(*typ) bool { return true }

// These prefer the types of variables, which is what makes a result depend on
// the arguments.
func (b *body) value(d int) *typ {
	if t := b.inScope(func(t *typ) bool { return t.kind != kQueue && t.kind != kPQueue }); t != nil {
		return t
	}
	return b.gen.value(d)
}

func (b *body) orderable(d int) *typ {
	if t := b.inScope(ordered); t != nil {
		return t
	}
	return b.gen.orderable(d)
}

func (b *body) anInt() *typ {
	if t := b.inScope(func(t *typ) bool { return t.kind == kInt || t.kind == kUInt }); t != nil {
		return t
	}
	return pick(b.r, b.ints)
}

type binding struct {
	name string
	t    *typ
	mut  bool
	args []*typ // set for a closure, whose result is t
}

// body writes one function body.
type body struct {
	*gen
	scope    []binding
	cur      *node // the block that receives statements
	helpers  []*fn
	ret      *typ
	closures int // closures being written; return and ? cannot leave one
	fuel     int
}

func mk(t *typ, op string, src ...any) *node { return &node{t: t, op: op, src: src} }

// block writes an expression with its own statements and scope.
func (b *body) block(t *typ, write func() *node) *node {
	outer, depth := b.cur, len(b.scope)
	blk := &node{t: t, op: "block"}
	b.cur = blk
	blk.src = []any{write()}
	b.cur, b.scope = outer, b.scope[:depth:depth]
	if len(blk.stmts) == 0 {
		return blk.src[0].(*node)
	}
	return blk
}

func (b *body) under(t *typ, d int, vars ...binding) *node {
	return b.block(t, func() *node {
		b.scope = append(b.scope, vars...)
		return b.expr(t, d)
	})
}

func (b *body) add(src ...any) { b.cur.stmts = append(b.cur.stmts, &stmt{src: src}) }

func (b *body) let(t *typ, val *node) *node {
	name := b.fresh("v")
	b.add("let "+name+": "+t.name+" = ", val)
	b.scope = append(b.scope, binding{name: name, t: t})
	return mk(t, "var", name)
}

// named returns a variable of exactly type t, declaring one if needed. Method
// receivers and match subjects need it because Fari infers them without context.
func (b *body) named(t *typ, d int) *node {
	n := b.expr(t, d)
	if n.op == "var" {
		return n
	}
	return b.let(t, n)
}

// operand is an expression in a place with no expected type.
func (b *body) operand(t *typ, d int) *node {
	if t.kind == kInt || t.kind == kUInt || t.kind == kBool {
		return b.expr(t, d)
	}
	return b.named(t, d)
}

func (b *body) statement() {
	switch b.n(6) {
	case 0, 1:
		t := b.value(1)
		b.let(t, b.expr(t, 2))
	case 2: // a mutable variable, changed on one path
		t := b.value(1)
		v := b.let(t, b.expr(t, 1))
		s := b.cur.stmts[len(b.cur.stmts)-1]
		b.scope[len(b.scope)-1].mut = true
		s.src[0] = "let mut " + strings.TrimPrefix(s.src[0].(string), "let ")
		cond := b.expr(tBool, 2)
		b.add("if ", cond, " then\n"+v.src[0].(string)+" = ", b.under(t, 2), "\nend")
	case 3: // an early return
		if b.closures == 0 {
			cond := b.expr(tBool, 2)
			b.add("if ", cond, " then\nreturn ", b.under(b.ret, 1), "\nend")
		}
	case 4: // a closure value
		if b.small {
			return
		}
		arg, out := b.value(0), b.value(0)
		name := b.fresh("k")
		b.add("let "+name+" = ", b.lambda(out, 2, arg))
		b.scope = append(b.scope, binding{name: name, t: out, args: []*typ{arg}})
	}
}

func (b *body) lambda(out *typ, d int, args ...*typ) *node {
	var vars []binding
	var sig []string
	for _, a := range args {
		v := binding{name: b.fresh("x"), t: a}
		vars = append(vars, v)
		sig = append(sig, v.name+": "+a.name)
	}
	// A closure cannot see a mutable variable or another closure.
	outer := b.scope
	b.scope = nil
	for _, v := range outer {
		if !v.mut && v.args == nil {
			b.scope = append(b.scope, v)
		}
	}
	b.closures++
	n := b.under(out, d, vars...)
	b.closures--
	b.scope = outer
	return mk(&typ{name: "closure"}, "closure", "fn("+strings.Join(sig, ", ")+") -> "+out.name+" => ", n)
}

func (b *body) atom(t *typ) *node {
	var found []string
	for _, v := range b.scope {
		if v.args == nil && v.t.is(t) {
			found = append(found, v.name)
		}
	}
	if len(found) > 0 && !b.chance(8) {
		return mk(t, "var", pick(b.r, found))
	}
	return b.literal(t, 0)
}

func (b *body) literal(t *typ, d int) *node {
	lit := func(src ...any) *node { return mk(t, "literal", src...) }
	list := func(open string, ts []*typ, end string) *node {
		src := []any{open}
		for i, e := range ts {
			if i > 0 {
				src = append(src, ", ")
			}
			src = append(src, b.atomOr(e, d+1))
		}
		return lit(append(src, end)...)
	}
	switch t.kind {
	case kUnit:
		return lit("()")
	case kBool:
		return lit(strconv.FormatBool(b.r.Bool()))
	case kInt:
		return lit(intText(t, signed(b.r, t.bits)))
	case kUInt:
		return lit(fmt.Sprintf("%du%d", unsigned(b.r, t.bits), t.bits))
	case kFixed:
		return lit(fmt.Sprintf("fixed(%d, %d)", pick(b.r, []int{0, 1, -1, 5, -5, 15, 25, -25, 100, 999, 9999}), t.scale))
	case kFloat:
		return lit(pick(b.r, []string{"0.0", "1.0", "0.5", "2.5", "0.1", "1e21", "1e-7", "3.999", "255.0", "1e300"}))
	case kTime:
		return lit(fmt.Sprintf("timestamp(%d, ms)", pick(b.r, []int64{0, 1, -1, 1_700_000_000_123})))
	case kDur:
		return lit(fmt.Sprintf("duration(%d, ms)", pick(b.r, []int64{0, 1, -1, 1500, -60000})))
	case kText:
		return lit(quote(boundedText(b.r, t.max)))
	case kBytes:
		return lit("b" + quoteBytes(boundedText(b.r, t.max)))
	case kOption:
		if b.chance(30) || d > 2 {
			return lit("None")
		}
		return lit("Some(", b.atomOr(t.elem, d+1), ")")
	case kResult:
		if b.chance(30) {
			return lit("Err(", b.atomOr(t.key, d+1), ")")
		}
		return lit("Ok(", b.atomOr(t.elem, d+1), ")")
	case kSeq:
		n := b.n(int(min(t.max, 3)) + 1)
		if d > 2 {
			n = 0
		}
		ts := make([]*typ, n)
		for i := range ts {
			ts[i] = t.elem
		}
		return list("[", ts, "]")
	case kMap:
		return lit("map_new()")
	case kSet:
		return lit("set_new()")
	case kQueue:
		return lit("queue_new()")
	case kPQueue:
		return lit("pqueue_new()")
	case kTuple:
		return list("(", t.elems, ")")
	case kRecord:
		src := []any{t.name + " { "}
		for i, f := range t.fields {
			src = append(src, strings.Repeat(", ", min(i, 1))+f.name+": ", b.atomOr(f.t, d+1))
		}
		return lit(append(src, " }")...)
	default:
		v := pick(b.r, t.variants)
		if len(v.fields) == 0 {
			return lit(t.name + "." + v.name)
		}
		ts := make([]*typ, len(v.fields))
		for i, f := range v.fields {
			ts[i] = f.t
		}
		return list(t.name+"."+v.name+"(", ts, ")")
	}
}

func (b *body) atomOr(t *typ, d int) *node {
	if d > 3 || b.chance(20) {
		return b.literal(t, d)
	}
	return b.atom(t)
}

func intText(t *typ, v int64) string {
	if v < 0 {
		return fmt.Sprintf("(%di%d)", v, t.bits)
	}
	return fmt.Sprintf("%di%d", v, t.bits)
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteString("\\" + string(r))
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\x%02x", r)
		case r < 0x7f || r > 0xffff:
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, "\\u%04x", r)
		}
	}
	return b.String() + `"`
}

func quoteBytes(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := range len(s) {
		if c := s[i]; c < 0x20 || c >= utf8.RuneSelf-1 || c == '"' || c == '\\' {
			fmt.Fprintf(&b, "\\x%02x", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String() + `"`
}
