package hunt

import (
	"fmt"
	"strings"
)

func (b *body) index(d int) *node {
	if b.chance(60) {
		return mk(tU64, "literal", fmt.Sprintf("%du64", b.n(6)))
	}
	return b.expr(tU64, d)
}

// span is a start and an end, in order when both are constants, as the
// verifier demands.
func (b *body) span(d int) *node {
	if b.chance(60) {
		lo := b.n(5)
		return mk(tU64, "literal", fmt.Sprintf("%du64, %du64", lo, lo+b.n(5)))
	}
	from := b.expr(tU64, d)
	return mk(tU64, "span", from, ", ", b.let(tU64, b.expr(tU64, d)))
}

func (b *body) textForms(t *typ, d int) []choice {
	cs := []choice{
		{5, "text-slice", func() *node {
			op := pick(b.r, []string{"byte_slice", "scalar_slice"})
			return b.checked(t, "text-"+op, b.named(b.text(), d-1), "."+op+"(", b.span(d-1), ")")
		}},
		{3, "text-trim", func() *node { return mk(t, "", b.named(t, d-1), ".trim()") }},
		{4, "text-concat-checked", func() *node {
			return b.checked(t, "text-concat", b.named(b.text(), d-1), ".concat(", b.named(b.text(), d-1), ")")
		}},
		{2, "text-from-bytes", func() *node { return b.checked(t, "text-from-bytes", "from_bytes(", b.named(bytesOf(t.max), d-1), ")") }},
		{3, "text-join", func() *node {
			return b.checked(t, "text-join", "str_join(", b.named(seqOf(textOf(4), pick(b.r, b.collSizes)), d-1), ", ", b.named(textOf(2), d-1), ")")
		}},
		{2, "json-encode", func() *node { return b.checked(t, "json-encode", "json_encode(", b.named(b.value(2), d-1), ")") }},
	}
	if b.host {
		cs = append(cs, choice{2, "regex-replace", func() *node {
			return b.checked(t, "regex-replace", "regex_replace("+quote(pick(b.r, patterns))+", ", b.named(b.text(), d-1), ", ", b.named(textOf(2), d-1), ", max_input_bytes: 64, max_steps: 100000)")
		}})
	}
	if t.max >= 2 {
		cs = append(cs,
			choice{4, "text-concat", func() *node {
				return mk(t, "", b.named(textOf(t.max/2), d-1), ".concat(", b.named(textOf(t.max/2), d-1), ")")
			}},
			choice{2, "hex-encode", func() *node { return mk(t, "", b.named(bytesOf(t.max/2), d-1), ".hex_encode()") }})
	}
	return cs
}

func (b *body) bytesForms(t *typ, d int) []choice {
	cs := []choice{
		{4, "bytes-from-text", func() *node { return mk(t, "", b.named(textOf(t.max), d-1), ".to_bytes()") }},
		{4, "bytes-slice", func() *node {
			return b.checked(t, "bytes-slice", b.named(b.near(bytesOf(pick(b.r, b.textSizes)), anyType), d-1), ".slice(", b.span(d-1), ")")
		}},
		{3, "hex-decode", func() *node { return b.checked(t, "hex-decode", "hex_decode(", b.named(b.text(), d-1), ")") }},
	}
	if t.max >= 2 {
		cs = append(cs, choice{4, "bytes-concat", func() *node {
			return mk(t, "", b.named(bytesOf(t.max/2), d-1), ".concat(", b.named(bytesOf(t.max/2), d-1), ")")
		}})
	}
	return cs
}

func (b *body) optionForms(t *typ, d int) []choice {
	cs := []choice{
		{6, "some", func() *node { return mk(t, "", "Some(", b.expr(t.elem, d-1), ")") }},
		{5, "seq-get", func() *node {
			return mk(t, "", b.named(b.near(seqOf(t.elem, pick(b.r, b.collSizes)), func(s *typ) bool { return s.elem.is(t.elem) }), d-1), ".get(", b.index(d-1), ")")
		}},
		{3, "map-get", func() *node {
			m := b.near(mapOf(b.orderable(1), t.elem, pick(b.r, b.collSizes)), func(m *typ) bool { return m.elem.is(t.elem) })
			return mk(t, "", b.named(m, d-1), ".get(", b.expr(m.key, d-1), ")")
		}},
	}
	if t.elem.kind != kFloat && t.elem.kind != kResult {
		cs = append(cs,
			choice{2, "queue-peek", func() *node { return mk(t, "", b.named(queueOf(t.elem, pick(b.r, b.collSizes)), d-1), ".peek()") }},
			choice{3, "pqueue-peek", func() *node {
				q := pqueueOf(t.elem, b.anInt(), pick(b.r, []string{"asc", "desc"}), pick(b.r, b.collSizes))
				return mk(t, "", b.named(q, d-1), ".peek()")
			}},
			choice{2, "pqueue-pop", func() *node {
				q := pqueueOf(t.elem, b.anInt(), pick(b.r, []string{"asc", "desc"}), pick(b.r, b.collSizes))
				return mk(t, "", b.named(tupleOf(t, q), 0), ".0")
			}})
	}
	switch {
	case t.elem.is(tU8):
		cs = append(cs, choice{4, "byte-at", func() *node {
			if b.r.Bool() {
				return mk(t, "bytes-at", b.named(b.near(bytesOf(pick(b.r, b.textSizes)), anyType), d-1), ".at(", b.index(d-1), ")")
			}
			return mk(t, "", b.named(b.text(), d-1), ".byte_at(", b.index(d-1), ")")
		}})
	case t.elem.is(tU32):
		cs = append(cs, choice{4, "scalar-at", func() *node { return mk(t, "", b.named(b.text(), d-1), ".scalar_at(", b.index(d-1), ")") }})
	case t.elem.kind == kText && b.host:
		cs = append(cs, choice{4, "regex-find", func() *node {
			return mk(t, "", "regex_find("+quote(pick(b.r, patterns))+", ", b.named(textOf(t.elem.max), d-1), ", max_input_bytes: 64, max_steps: 100000)")
		}})
	}
	return cs
}

func (b *body) resultForms(t *typ, d int) []choice {
	cs := []choice{
		{6, "ok", func() *node { return mk(t, "", "Ok(", b.expr(t.elem, d-1), ")") }},
		{3, "err", func() *node { return mk(t, "", "Err(", b.expr(t.key, d-1), ")") }},
	}
	if !t.key.is(tUnit) {
		return cs
	}
	switch t.elem.kind {
	case kInt, kUInt:
		cs = append(cs, choice{4, "cast-checked", func() *node {
			from := b.anInt()
			if b.host && b.chance(30) {
				from = tFloat
			}
			return mk(t, "cast-checked-"+from.kindName(), "(", b.operand(from, d-1), " as "+t.name+")")
		}})
	case kText:
		cs = append(cs, choice{4, "text-from-bytes", func() *node { return mk(t, "", "from_bytes(", b.named(bytesOf(t.elem.max), d-1), ")") }})
	}
	if t.elem.kind != kQueue && t.elem.kind != kPQueue {
		cs = append(cs, choice{5, "json-decode", func() *node { return b.decode(t, d) }})
	}
	return cs
}

// decode reads JSON that some argument chooses, or that json_encode wrote.
func (b *body) decode(t *typ, d int) *node {
	text := textOf(256)
	var raw *node
	if b.chance(25) { // what one backend writes, every backend must read
		raw = b.let(text, b.checked(text, "json-encode", "json_encode(", b.named(t.elem, d-1), ")"))
	} else {
		var which []string
		for _, v := range b.scope {
			if v.args == nil && v.t.kind == kUInt {
				which = append(which, v.name)
			}
		}
		if len(which) == 0 {
			raw = b.let(text, mk(text, "json-text", jsonLiteral(b.json(t.elem, 0))))
		} else {
			list := seqOf(text, 6)
			src := []any{"["}
			for i := range 6 {
				src = append(src, strings.Repeat(", ", min(i, 1)), mk(text, "json-text", jsonLiteral(b.json(t.elem, 0))))
			}
			all := b.let(list, mk(list, "seq", append(src, "]")...))
			raw = b.let(text, mk(text, "unwrap_or", "unwrap_or(", all, ".get(("+pick(b.r, which)+" as UInt64) % 6u64), \"\")"))
		}
	}
	return mk(t, "json-decode", "json_decode<"+t.elem.name+">(", raw, ")")
}

// jsonLiteral quotes text, or an empty string if it does not fit.
func jsonLiteral(s string) string {
	if len(s) > 256 {
		s = ""
	}
	return quote(s)
}

func (b *body) seqForms(t *typ, d int) []choice {
	e := t.elem
	plain := func(op string, src ...any) *node { return mk(t, op, src...) }
	cs := []choice{
		{6, "seq", func() *node {
			src := []any{"["}
			for i := range b.n(int(min(t.max, 4)) + 1) {
				if i > 0 {
					src = append(src, ", ")
				}
				src = append(src, b.expr(e, d-2))
			}
			return plain("", append(src, "]")...)
		}},
		{3, "seq-append", func() *node {
			return b.checked(t, "seq-append", b.named(t, d-1), ".append(", b.expr(e, d-1), ")")
		}},
		{3, "seq-concat", func() *node { return b.checked(t, "seq-concat", b.named(t, d-1), ".concat(", b.named(t, d-1), ")") }},
		{3, "seq-slice", func() *node {
			return b.checked(t, "seq-slice", b.named(t, d-1), ".slice(", b.span(d-1), ")")
		}},
		{2, "seq-reverse", func() *node { return plain("", b.named(t, d-1), ".reverse()") }},
		{3, "seq-filter", func() *node { return plain("", b.named(t, d-1), ".filter(", b.lambda(tBool, d-1, e), ")") }},
		{3, "seq-map", func() *node {
			from := b.value(1)
			return plain("", b.named(seqOf(from, t.max), d-1), ".map(", b.lambda(e, d-1, from), ")")
		}},
		{2, "seq-partition", func() *node {
			both := b.let(tupleOf(t, t), mk(tupleOf(t, t), "seq-partition", b.named(t, d-1), ".partition(", b.lambda(tBool, d-1, e), ")"))
			return plain("tuple-index", both, pick(b.r, []string{".0", ".1"}))
		}},
	}
	if ordered(e) {
		cs = append(cs,
			choice{2, "seq-distinct", func() *node { return plain("", b.named(t, d-1), ".distinct()") }},
			choice{4, "seq-sort", func() *node {
				return plain("", b.named(t, d-1), pick(b.r, []string{".sort()", ".sort(desc)", ".sort(order: desc)"}))
			}},
			choice{2, "set-items", func() *node { return plain("", b.named(setOf(e, t.max), d-1), ".items()") }},
			choice{2, "map-keys", func() *node { return plain("", b.named(mapOf(e, b.value(0), t.max), d-1), ".keys()") }})
	}
	cs = append(cs, choice{3, "seq-sort-key", func() *node {
		k := b.orderable(1)
		order := pick(b.r, []string{"", ", order: desc"})
		return plain("", b.named(t, d-1), ".sort(key: ", b.lambda(k, d-1, e), order+")")
	}})
	if e.kind == kTuple && len(e.elems) == 2 {
		cs = append(cs, choice{4, "seq-zip", func() *node {
			return plain("", b.named(seqOf(e.elems[0], t.max), d-1), ".zip(", b.named(seqOf(e.elems[1], t.max), d-1), ")")
		}})
		if ordered(e.elems[0]) {
			cs = append(cs, choice{4, "map-entries", func() *node {
				return plain("", b.named(mapOf(e.elems[0], e.elems[1], t.max), d-1), ".entries()")
			}})
		}
	}
	if e.kind == kText {
		cs = append(cs, choice{4, "text-split", func() *node {
			return b.checked(t, "text-split", b.named(textOf(e.max), d-1), ".split(", b.named(textOf(2), d-1), ")")
		}})
	}
	return cs
}

func ordered(t *typ) bool {
	switch t.kind {
	case kFloat, kResult, kSeq, kMap, kSet, kQueue, kPQueue:
		return false
	case kOption:
		return ordered(t.elem)
	case kTuple:
		return ordered(t.elems[0]) && ordered(t.elems[1])
	}
	return true
}

func (b *body) collForms(t *typ, d int) []choice {
	self := func() *node { return b.named(t, d-1) }
	switch t.kind {
	case kMap:
		return []choice{
			{12, "map-put", func() *node {
				return b.checked(t, "map-put", self(), ".put(", b.expr(t.key, d-1), ", ", b.expr(t.elem, d-1), ")")
			}},
			{3, "map-delete", func() *node { return mk(t, "", self(), ".delete(", b.expr(t.key, d-1), ")") }},
		}
	case kSet:
		return []choice{
			{12, "set-add", func() *node { return b.checked(t, "set-add", self(), ".add(", b.expr(t.elem, d-1), ")") }},
			{3, "set-remove", func() *node { return mk(t, "", self(), ".remove(", b.expr(t.elem, d-1), ")") }},
			{3, "set-union", func() *node { return b.checked(t, "set-union", self(), ".union(", self(), ")") }},
			{3, "set-intersect", func() *node { return mk(t, "", self(), ".intersect(", self(), ")") }},
			{3, "set-diff", func() *node { return mk(t, "", self(), ".diff(", self(), ")") }},
		}
	case kQueue:
		pop := tupleOf(optionOf(t.elem), t)
		return []choice{
			{12, "queue-push", func() *node { return b.checked(t, "queue-push", self(), ".push(", b.expr(t.elem, d-1), ")") }},
			{3, "queue-pop", func() *node { return mk(t, "", b.let(pop, mk(pop, "queue-pop", self(), ".pop()")), ".1") }},
		}
	default:
		pop := tupleOf(optionOf(t.elem), t)
		return []choice{
			{14, "pqueue-push", func() *node {
				return b.checked(t, "pqueue-push", self(), ".push(", b.expr(t.elem, d-1), ", ", b.expr(t.key, d-1), ")")
			}},
			{3, "pqueue-pop", func() *node { return mk(t, "", b.let(pop, mk(pop, "pqueue-pop", self(), ".pop()")), ".1") }},
		}
	}
}
