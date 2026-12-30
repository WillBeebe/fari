package hunt

import (
	"fmt"
	"slices"
	"strings"
)

type choice struct {
	weight int
	op     string
	write  func() *node
}

// smallOps are the forms WebAssembly compiles. Those it takes only for some
// types check for that themselves.
var smallOps = []string{
	"", "if", "match", "block", "fold", "repeat", "unwrap_or", "call", "propagate", "tuple", "record", "record-update", "choice",
	"compare", "equal", "logic", "not", "is-some", "text-test", "float-test", "int~", "int-neg", "int-abs", "fixed-neg", "fixed-abs",
	"float64-neg", "float64-abs", "text-len", "len", "some", "seq-get", "byte-at", "ok", "err", "seq", "seq-append",
}

// expr writes an expression of type t, at most d levels deep.
func (b *body) expr(t *typ, d int) *node {
	b.fuel--
	if d <= 0 || b.fuel < 0 {
		return b.atom(t)
	}
	all := append(b.general(t, d), b.specific(t, d)...)
	total := 0
	for _, c := range all {
		total += c.weight
	}
	at := b.n(total)
	for _, c := range all {
		if at -= c.weight; at < 0 {
			n := c.write()
			if n.op == "" {
				n.op = c.op
			}
			return n
		}
	}
	panic("unreachable")
}

// general lists the forms that can produce any type.
func (b *body) general(t *typ, d int) []choice {
	atom := 1
	if b.inScope(t.is) != nil {
		atom = 7
	}
	cs := []choice{
		{atom, "", func() *node { return b.atom(t) }},
		{3, "if", func() *node {
			return mk(t, "", "(if ", b.operand(tBool, d-1), " then ", b.under(t, d-1), " else ", b.under(t, d-1), " end)")
		}},
		{3, "match", func() *node { return b.match(t, d) }},
		{1, "block", func() *node {
			return b.block(t, func() *node {
				b.statement()
				return b.expr(t, d-1)
			})
		}},
		{2, "fold", func() *node { return b.fold(t, d) }},
		{1, "repeat", func() *node { return b.repeat(t, d) }},
		{2, "unwrap_or", func() *node {
			return mk(t, "", "unwrap_or(", b.named(optionOf(t), d-1), ", ", b.expr(t, d-1), ")")
		}},
	}
	// Read a part of something already in scope.
	var reads []*node
	for _, v := range b.scope {
		if v.args != nil {
			if v.t.is(t) {
				cs = append(cs, choice{4, "call-closure", func() *node {
					return mk(t, "", v.name+"(", b.expr(v.args[0], d-1), ")")
				}})
			}
			continue
		}
		for i, e := range v.t.elems {
			if e.is(t) {
				reads = append(reads, mk(t, "tuple-index", fmt.Sprintf("%s.%d", v.name, i)))
			}
		}
		for _, f := range v.t.fields {
			if f.t.is(t) {
				reads = append(reads, mk(t, "field", v.name+"."+f.name))
			}
		}
	}
	if len(reads) > 0 {
		cs = append(cs, choice{4, "", func() *node { return pick(b.r, reads) }})
	}
	for _, h := range b.helpers {
		if h.ret.is(t) {
			cs = append(cs, choice{8, "call", func() *node {
				src := []any{h, "("}
				for i, p := range h.params {
					src = append(src, strings.Repeat(", ", min(i, 1)), b.expr(p.t, d-1))
				}
				return mk(t, "", append(src, ")")...)
			}})
		}
	}
	if b.closures == 0 && b.ret.kind == kResult {
		cs = append(cs, choice{3, "propagate", func() *node {
			return mk(t, "", b.named(resultOf(t, b.ret.key), d-1), "?")
		}})
	}
	return cs
}

// match writes a match over some subject, with t in every arm.
func (b *body) match(t *typ, d int) *node {
	arm := func(vars ...binding) *node { return b.under(t, d-1, vars...) }
	bind := func(of *typ) binding { return binding{name: b.fresh("m"), t: of} }
	bindAll := func(fs []field) (string, []binding) {
		var names []string
		var vars []binding
		for _, f := range fs {
			v := bind(f.t)
			names, vars = append(names, v.name), append(vars, v)
		}
		return strings.Join(names, ", "), vars
	}
	switch b.n(7) {
	case 0:
		s := b.named(b.near(optionOf(b.value(1)), anyType), d-1)
		v := bind(s.t.elem)
		return mk(t, "match-option", "match ", s, "\nSome("+v.name+") -> ", arm(v), "\nNone -> ", arm(), "\nend")
	case 1:
		s := b.named(b.near(resultOf(b.value(1), b.anInt()), anyType), d-1)
		v, e := bind(s.t.elem), bind(s.t.key)
		return mk(t, "match-result", "match ", s, "\nOk("+v.name+") -> ", arm(v), "\nErr("+e.name+") -> ", arm(e), "\nend")
	case 2, 3:
		s := b.named(b.near(pick(b.r, b.choices), anyType), d-1)
		src := []any{"match ", s}
		for i, v := range s.t.variants {
			if i > 0 && i == len(s.t.variants)-1 && b.chance(30) {
				src = append(src, "\n_ -> ", arm())
				continue
			}
			names, vars := bindAll(v.fields)
			if names != "" {
				names = "(" + names + ")"
			}
			src = append(src, "\n"+s.t.name+"."+v.name+names+" -> ", arm(vars...))
		}
		return mk(t, "match-choice", append(src, "\nend")...)
	case 4:
		it := b.anInt()
		s := b.named(it, d-1)
		src := []any{"match ", s}
		if b.chance(40) { // a guard sees the bound value
			v := bind(it)
			guard := b.block(tBool, func() *node {
				b.scope = append(b.scope, v)
				b.fuel -= 3
				return b.compareAtoms(it)
			})
			src = append(src, "\n"+v.name+" when ", guard, " -> ", arm(v))
		}
		lo := b.n(100)
		src = append(src, fmt.Sprintf("\n%d..%d -> ", lo, lo+b.n(20)), arm(), "\n0 -> ", arm(), "\n_ -> ", arm(), "\nend")
		return mk(t, "match-int", src...)
	case 5:
		s := b.named(b.text(), d-1)
		return mk(t, "match-text", "match ", s, "\n"+quote(boundedText(b.r, s.t.max))+" -> ", arm(), "\n_ -> ", arm(), "\nend")
	default:
		s := b.named(tupleOf(tBool, b.value(1)), d-1)
		v := bind(s.t.elems[1])
		return mk(t, "match-tuple", "match ", s, "\n(true, "+v.name+") -> ", arm(v), "\n_ -> ", arm(), "\nend")
	}
}

func (b *body) compareAtoms(t *typ) *node {
	return mk(tBool, "compare", "(", b.atom(t), " "+pick(b.r, []string{"<", "<=", ">", ">=", "==", "!="})+" ", b.atom(t), ")")
}

func (b *body) fold(t *typ, d int) *node {
	var over *typ
	item := b.orderable(0)
	elem, max := item, pick(b.r, b.collSizes)
	kind := b.n(6)
	if b.small {
		kind = 5
	}
	switch kind {
	case 0:
		over = setOf(item, max)
	case 1:
		v := b.value(0)
		over, elem = mapOf(item, v, max), tupleOf(item, v)
	case 2:
		over = queueOf(item, max)
	default:
		elem = b.value(1)
		over = seqOf(elem, max)
	}
	if c := b.inScope(func(s *typ) bool { return s.kind == kSeq || s.kind == kMap || s.kind == kSet || s.kind == kQueue }); c != nil {
		over, max, elem = c, c.max, c.elem
		if c.kind == kMap {
			elem = tupleOf(c.key, c.elem)
		}
	}
	s := b.named(over, d-1)
	start := b.expr(t, d-1)
	acc, el, ix := binding{name: b.fresh("m"), t: t}, binding{name: b.fresh("m"), t: elem}, binding{name: b.fresh("m"), t: tU64}
	step := b.block(t, func() *node {
		b.scope = append(b.scope, acc, el, ix)
		if b.chance(35) {
			return mk(t, "fold-break", "if ", b.expr(tBool, d-1), " then fold_break(", b.under(t, d-2), ") else fold_continue(", b.under(t, d-1), ") end")
		}
		return b.expr(t, d-1)
	})
	return mk(t, "fold-"+strings.ToLower(over.name[:strings.IndexByte(over.name, '<')]),
		"(fold ", s, " init ", start, fmt.Sprintf(" max_steps %d |%s, %s, %s|\n", max, acc.name, el.name, ix.name), step, "\nend)")
}

func (b *body) repeat(t *typ, d int) *node {
	i, acc := binding{name: b.fresh("m"), t: tU32}, binding{name: b.fresh("m"), t: t}
	start := b.expr(t, d-1)
	times := 1 + b.n(4)
	next := b.under(t, d-1, i, acc)
	last := b.under(t, d-2, i, acc)
	return mk(t, "", fmt.Sprintf("(repeat max_iters %d with %s: UInt32 = 0u32, %s: %s = ", times+1, i.name, acc.name, t.name), start,
		fmt.Sprintf(" do\nif %s >= %du32 then\nbreak ", i.name, times), last, fmt.Sprintf("\nend\ncontinue(%s + 1u32, ", i.name), next, ")\nend)")
}

// checked runs an operation that may not fit t and falls back when it does not.
func (b *body) checked(t *typ, op string, call ...any) *node {
	r := b.let(resultOf(t, tUnit), mk(resultOf(t, tUnit), op, call...))
	ok := b.fresh("m")
	return mk(t, "match-result", "match ", r, "\nOk("+ok+") -> "+ok+"\nErr(_) -> ", b.atom(t), "\nend")
}

// specific lists the forms that depend on t.
func (b *body) specific(t *typ, d int) []choice {
	cs := b.forms(t, d)
	if b.small {
		cs = slices.DeleteFunc(cs, func(c choice) bool { return !slices.Contains(smallOps, c.op) })
	}
	return cs
}

func (b *body) forms(t *typ, d int) []choice {
	switch t.kind {
	case kBool:
		return b.boolForms(d)
	case kInt, kUInt:
		return b.intForms(t, d)
	case kFixed, kFloat:
		return b.realForms(t, d)
	case kText:
		return b.textForms(t, d)
	case kBytes:
		return b.bytesForms(t, d)
	case kOption:
		return b.optionForms(t, d)
	case kResult:
		return b.resultForms(t, d)
	case kSeq:
		return b.seqForms(t, d)
	case kMap, kSet, kQueue, kPQueue:
		return b.collForms(t, d)
	case kTime:
		return []choice{
			{5, "time-add", func() *node { return mk(t, "", b.named(tTime, d-1), ".add(", b.expr(tDur, d-1), ")") }},
			{4, "from-millis", func() *node { return mk(t, "", "from_unix_millis(", b.expr(tI64, d-1), ")") }},
		}
	case kDur:
		return []choice{
			{5, "duration-math", func() *node {
				return mk(t, "", b.named(tDur, d-1), "."+pick(b.r, []string{"add", "sub"})+"(", b.expr(tDur, d-1), ")")
			}},
			{5, "duration-scale", func() *node {
				return mk(t, "", b.named(tDur, d-1), "."+pick(b.r, []string{"mul", "div"})+"(", b.expr(tI64, d-1), ")")
			}},
			{4, "time-diff", func() *node { return mk(t, "", b.named(tTime, d-1), ".diff(", b.expr(tTime, d-1), ")") }},
		}
	case kTuple:
		return []choice{{12, "tuple", func() *node {
			src := []any{"("}
			for i, e := range t.elems {
				src = append(src, strings.Repeat(", ", min(i, 1)), b.expr(e, d-1))
			}
			return mk(t, "", append(src, ")")...)
		}}}
	case kRecord:
		init := func(fs []field) []any {
			var src []any
			for i, f := range fs {
				src = append(src, strings.Repeat(", ", min(i, 1))+f.name+": ", b.expr(f.t, d-1))
			}
			return append(src, " }")
		}
		return []choice{
			{10, "record", func() *node { return mk(t, "", append([]any{t.name + " { "}, init(t.fields)...)...) }},
			{5, "record-update", func() *node {
				base := b.named(t, d-1)
				return mk(t, "", append([]any{t.name + " { ..", base, ", "}, init([]field{pick(b.r, t.fields)})...)...)
			}},
		}
	case kChoice:
		return []choice{{10, "choice", func() *node {
			v := pick(b.r, t.variants)
			if len(v.fields) == 0 {
				return mk(t, "", t.name+"."+v.name)
			}
			src := []any{t.name + "." + v.name + "("}
			for i, f := range v.fields {
				src = append(src, strings.Repeat(", ", min(i, 1)), b.expr(f.t, d-1))
			}
			return mk(t, "", append(src, ")")...)
		}}}
	}
	return nil
}

func (b *body) boolForms(d int) []choice {
	is := func(op string, src ...any) *node { return mk(tBool, op, src...) }
	cs := []choice{
		{10, "compare", func() *node {
			t := b.orderable(1)
			if b.small {
				t = pick(b.r, []*typ{b.anInt(), b.anInt(), b.real(), tTime, tDur, tBool, b.choices[0]})
			}
			return is("compare-"+t.kindName(), "(", b.operand(t, d-1), " "+pick(b.r, []string{"<", "<=", ">", ">=", "==", "!="})+" ", b.operand(t, d-1), ")")
		}},
		{4, "equal", func() *node {
			t := b.orderable(1)
			if b.host && b.chance(15) {
				t = tFloat
			}
			if b.small && (t.kind == kOption || t.kind == kTuple || t.kind == kRecord || t.kind == kChoice) {
				t = pick(b.r, []*typ{b.text(), bytesOf(pick(b.r, b.textSizes)), b.choices[0]})
			}
			return is("equal-"+t.kindName(), "(", b.named(t, d-1), pick(b.r, []string{" == ", " != "}), b.named(t, d-1), ")")
		}},
		{5, "logic", func() *node {
			return is("", "(", b.expr(tBool, d-1), pick(b.r, []string{" && ", " || "}), b.under(tBool, d-1), ")")
		}},
		{2, "not", func() *node { return is("", "(!", b.expr(tBool, d-1), ")") }},
		{2, "is-some", func() *node { return is("", "is_some(", b.named(b.near(optionOf(b.value(1)), anyType), d-1), ")") }},
		{4, "text-test", func() *node {
			op := pick(b.r, []string{"contains", "starts_with", "ends_with", "eq"})
			if b.small {
				op = "eq"
			}
			return is("text-"+op, b.named(b.text(), d-1), "."+op+"(", b.named(b.text(), d-1), ")")
		}},
		{2, "has", func() *node {
			k := b.orderable(1)
			c := b.near(setOf(k, pick(b.r, b.collSizes)), anyType)
			if k = c.elem; b.r.Bool() {
				c = b.near(mapOf(k, b.value(0), pick(b.r, b.collSizes)), anyType)
				k = c.key
			}
			return is("has-"+c.kindName(), b.named(c, d-1), ".has(", b.expr(k, d-1), ")")
		}},
	}
	if b.host {
		cs = append(cs,
			choice{3, "regex-match", func() *node {
				return is("", "regex_match("+quote(pick(b.r, patterns))+", ", b.named(b.text(), d-1), ", max_input_bytes: 64, max_steps: 100000)")
			}},
			choice{1, "float-test", func() *node {
				return is("", pick(b.r, []string{"is_nan(", "is_inf("}), b.named(tFloat, d-1), ")")
			}})
	}
	return cs
}

func (t *typ) kindName() string {
	name, _, _ := strings.Cut(t.name, "<")
	if t.kind == kTuple {
		name = "Tuple"
	}
	if t.kind == kRecord {
		name = "Record"
	}
	if t.kind == kChoice {
		name = "Choice"
	}
	return strings.ToLower(name)
}

func (b *body) text() *typ { return b.near(textOf(pick(b.r, b.textSizes)), anyType) }

// patterns avoid what the languages' own regular expression libraries document
// as different; Fari must hide everything else.
var patterns = []string{
	"a", "^a", "a$", "^$", "a*", "a+b?", "(a|ab)(c|b)?", "[a-c]+", "[^a]", ".", "^.*$", "a.b", "\\d+", "\\w+", "\\s", "\\S+", "\\bab\\b",
	"(?i)AB", "a{2}", "a{1,2}?", "(a)(b)?", "é", "\\.", "[[:alpha:]]", "\\pL", "(?s).", "x*$", "\\x00", "\\W",
}

func (b *body) intForms(t *typ, d int) []choice {
	arith := []string{" + ", " - ", " * ", " / ", " % ", " + ", " - "}
	cs := []choice{
		{12, "", func() *node {
			op := pick(b.r, arith)
			return mk(t, "int"+strings.ReplaceAll(op, " ", ""), "(", b.expr(t, d-1), op, b.expr(t, d-1), ")")
		}},
		{4, "", func() *node {
			op := pick(b.r, []string{" & ", " | ", " ^ "})
			return mk(t, "int"+strings.ReplaceAll(op, " ", ""), "(", b.expr(t, d-1), op, b.expr(t, d-1), ")")
		}},
		{3, "", func() *node {
			op := pick(b.r, []string{" << ", " >> "})
			by := mk(tU32, "literal", fmt.Sprintf("%du32", b.n(t.bits)))
			if b.chance(40) {
				by = b.expr(tU32, d-1)
			}
			return mk(t, "int"+strings.ReplaceAll(op, " ", ""), "(", b.expr(t, d-1), op, by, ")")
		}},
		{2, "int~", func() *node { return mk(t, "", "(~", b.expr(t, d-1), ")") }},
		{4, "", func() *node {
			from := b.anInt()
			if b.chance(20) {
				from = b.real()
			}
			if b.chance(40) && !b.small {
				return b.checked(t, "cast-checked-"+from.kindName(), b.operand(from, d-1), " as Result<"+t.name+", Unit>")
			}
			return mk(t, "cast-"+from.kindName(), "(", b.operand(from, d-1), " as "+t.name+")")
		}},
	}
	if t.kind == kInt {
		cs = append(cs,
			choice{2, "int-neg", func() *node { return mk(t, "", "(-", b.named(t, d-1), ")") }},
			choice{2, "int-abs", func() *node { return mk(t, "", "abs(", b.expr(t, d-1), ")") }})
	}
	switch t {
	case tU64:
		cs = append(cs,
			choice{3, "text-len", func() *node {
				ops := []string{".byte_len()", ".scalar_len()"}
				if b.small {
					ops = ops[:1]
				}
				return mk(t, "", b.named(b.text(), d-1), pick(b.r, ops))
			}},
			choice{4, "len", func() *node {
				c := b.collection()
				return mk(t, "len-"+c.kindName(), b.named(c, d-1), ".len()")
			}})
	case tI64:
		cs = append(cs,
			choice{2, "to-millis", func() *node { return mk(t, "", b.named(tTime, d-1), ".unix_millis()") }},
			choice{2, "duration-ratio", func() *node { return mk(t, "", b.named(tDur, d-1), ".div(", b.named(tDur, d-1), ")") }})
	case tI8:
		cs = append(cs, choice{2, "time-compare", func() *node { return mk(t, "", b.named(tTime, d-1), ".compare(", b.expr(tTime, d-1), ")") }})
	}
	return cs
}

func (b *body) collection() *typ {
	if t := b.inScope(func(t *typ) bool {
		return t.kind >= kBytes && t.kind <= kPQueue && t.kind != kOption && t.kind != kResult
	}); t != nil {
		return t
	}
	e, n := b.orderable(1), pick(b.r, b.collSizes)
	kind := b.n(6)
	if b.small {
		kind = 4 + b.n(2)
	}
	switch kind {
	case 0:
		return mapOf(e, b.value(0), n)
	case 1:
		return setOf(e, n)
	case 2:
		return queueOf(e, n)
	case 3:
		return pqueueOf(e, b.anInt(), pick(b.r, []string{"asc", "desc"}), n)
	case 4:
		return bytesOf(pick(b.r, b.textSizes))
	}
	return seqOf(b.value(1), n)
}

func (b *body) real() *typ {
	if b.host && b.r.Bool() {
		return tFloat
	}
	return pick(b.r, fixedTypes)
}

func (b *body) realForms(t *typ, d int) []choice {
	name := t.kindName()
	return []choice{
		{12, "", func() *node {
			ops := []string{" + ", " - ", " * ", " / ", " % "}
			if t.kind == kFloat {
				ops = ops[:4]
			} else if b.small {
				ops = ops[:2]
			}
			op := pick(b.r, ops)
			return mk(t, name+strings.ReplaceAll(op, " ", ""), "(", b.named(t, d-1), op, b.named(t, d-1), ")")
		}},
		{2, name + "-neg", func() *node { return mk(t, "", "(-", b.named(t, d-1), ")") }},
		{2, name + "-abs", func() *node { return mk(t, "", "abs(", b.named(t, d-1), ")") }},
		{5, "", func() *node {
			from := b.anInt()
			if b.r.Bool() {
				from = b.real()
			}
			return mk(t, "cast-"+from.kindName()+"-"+name, "(", b.operand(from, d-1), " as "+t.name+")")
		}},
	}
}
