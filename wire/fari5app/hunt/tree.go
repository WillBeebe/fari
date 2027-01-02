package hunt

import (
	"fmt"
	"strings"
)

type kind int

const (
	kUnit kind = iota
	kBool
	kInt
	kUInt
	kFixed
	kFloat
	kTime
	kDur
	kText
	kBytes
	kOption
	kResult
	kSeq
	kMap
	kSet
	kQueue
	kPQueue
	kTuple
	kRecord
	kChoice
)

// typ is a Fari type. Two types are the same exactly when their names are.
type typ struct {
	kind     kind
	name     string // as written in source
	bits     int
	max      uint64
	scale    int
	elem     *typ // also the Ok type and the map value
	key      *typ // also the Err type and the queue priority
	elems    []*typ
	fields   []field
	variants []variant
	jsonForm bool // a choice that JSON writes as a string, or a record that refuses other keys
}

type field struct {
	name string
	t    *typ
}

type variant struct {
	name   string
	fields []field
}

func (t *typ) is(o *typ) bool { return t.name == o.name }

func scalar(k kind, name string, bits int) *typ { return &typ{kind: k, name: name, bits: bits} }

var (
	tUnit  = scalar(kUnit, "Unit", 0)
	tBool  = scalar(kBool, "Bool", 0)
	tI8    = scalar(kInt, "Int8", 8)
	tI16   = scalar(kInt, "Int16", 16)
	tI32   = scalar(kInt, "Int32", 32)
	tI64   = scalar(kInt, "Int64", 64)
	tU8    = scalar(kUInt, "UInt8", 8)
	tU16   = scalar(kUInt, "UInt16", 16)
	tU32   = scalar(kUInt, "UInt32", 32)
	tU64   = scalar(kUInt, "UInt64", 64)
	tFloat = scalar(kFloat, "Float64", 0)
	tTime  = scalar(kTime, "Timestamp<ms>", 0)
	tDur   = scalar(kDur, "Duration<ms>", 0)
	ints   = []*typ{tI8, tI16, tI32, tI64, tU8, tU16, tU32, tU64}
)

func fixedOf(scale, precision int, rounding string) *typ {
	return &typ{kind: kFixed, scale: scale, name: fmt.Sprintf("Fixed<%d, %d, %s>", scale, precision, rounding)}
}

func textOf(max uint64) *typ {
	return &typ{kind: kText, max: max, name: fmt.Sprintf("Utf8<0, %d>", max)}
}

func bytesOf(max uint64) *typ {
	return &typ{kind: kBytes, max: max, name: fmt.Sprintf("Bytes<0, %d>", max)}
}

func optionOf(t *typ) *typ {
	return &typ{kind: kOption, elem: t, name: "Option<" + t.name + ">"}
}

func resultOf(ok, err *typ) *typ {
	return &typ{kind: kResult, elem: ok, key: err, name: "Result<" + ok.name + ", " + err.name + ">"}
}

func seqOf(t *typ, max uint64) *typ {
	return &typ{kind: kSeq, elem: t, max: max, name: fmt.Sprintf("Seq<%s, 0, %d>", t.name, max)}
}

func mapOf(k, v *typ, max uint64) *typ {
	return &typ{kind: kMap, key: k, elem: v, max: max, name: fmt.Sprintf("Map<%s, %s, %d>", k.name, v.name, max)}
}

func setOf(t *typ, max uint64) *typ {
	return &typ{kind: kSet, elem: t, max: max, name: fmt.Sprintf("Set<%s, %d>", t.name, max)}
}

func queueOf(t *typ, max uint64) *typ {
	return &typ{kind: kQueue, elem: t, max: max, name: fmt.Sprintf("Queue<%s, %d>", t.name, max)}
}

func pqueueOf(t, prio *typ, order string, max uint64) *typ {
	return &typ{kind: kPQueue, elem: t, key: prio, max: max, name: fmt.Sprintf("PQueue<%s, %s, %s, %d>", t.name, prio.name, order, max)}
}

func tupleOf(ts ...*typ) *typ {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.name
	}
	return &typ{kind: kTuple, elems: ts, name: "(" + strings.Join(names, ", ") + ")"}
}

// node is one expression. Its source is text and child expressions in order; a
// block also has statements, written before them.
type node struct {
	t     *typ
	op    string // what it exercises, for telling findings apart
	stmts []*stmt
	src   []any // string, *node or *fn
}

// stmt is one statement of a block. src is as in node.
type stmt struct{ src []any }

type param struct {
	name string
	t    *typ
}

type fn struct {
	name   string
	params []param
	ret    *typ
	body   *node
}

// unit is one function under test with the helpers it calls.
type unit struct {
	entry   *fn
	helpers []*fn
}

func (u *unit) fns() []*fn { return append(append([]*fn(nil), u.helpers...), u.entry) }

func (n *node) write(b *strings.Builder, tag string) {
	if len(n.stmts) > 0 {
		b.WriteString("do\n")
		for _, s := range n.stmts {
			writeParts(b, s.src, tag)
			b.WriteString("\n")
		}
		writeParts(b, n.src, tag)
		b.WriteString("\nend")
		return
	}
	writeParts(b, n.src, tag)
}

func writeParts(b *strings.Builder, parts []any, tag string) {
	for _, p := range parts {
		switch p := p.(type) {
		case string:
			b.WriteString(p)
		case *node:
			p.write(b, tag)
		case *fn:
			b.WriteString(p.name + tag)
		}
	}
}

// write renders the unit with every function name ending in tag, so that
// variants of one unit can share a program.
func (u *unit) write(b *strings.Builder, tag string) {
	for _, f := range u.fns() {
		if f == u.entry {
			b.WriteString("export ")
		}
		b.WriteString("pure fn " + f.name + tag + "(")
		for i, p := range f.params {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(p.name + ": " + p.t.name)
		}
		b.WriteString(") -> " + f.ret.name + "\n")
		body := *f.body
		for _, s := range body.stmts {
			writeParts(b, s.src, tag)
			b.WriteString("\n")
		}
		writeParts(b, body.src, tag)
		b.WriteString("\nend\n\n")
	}
}

func (u *unit) text() string {
	var b strings.Builder
	u.write(&b, "")
	return b.String()
}

// clone copies the unit and reports where each expression went.
func (u *unit) clone() (*unit, map[*node]*node) {
	fns, nodes := map[*fn]*fn{}, map[*node]*node{}
	out := &unit{}
	for _, f := range u.fns() {
		c := &fn{name: f.name, params: append([]param(nil), f.params...), ret: f.ret}
		fns[f] = c
		c.body = f.body.clone(fns, nodes)
		if f == u.entry {
			out.entry = c
		} else {
			out.helpers = append(out.helpers, c)
		}
	}
	return out, nodes
}

func (n *node) clone(fns map[*fn]*fn, nodes map[*node]*node) *node {
	c := &node{t: n.t, op: n.op, src: cloneParts(n.src, fns, nodes)}
	for _, s := range n.stmts {
		c.stmts = append(c.stmts, &stmt{src: cloneParts(s.src, fns, nodes)})
	}
	nodes[n] = c
	return c
}

func cloneParts(parts []any, fns map[*fn]*fn, nodes map[*node]*node) []any {
	out := make([]any, len(parts))
	for i, p := range parts {
		switch p := p.(type) {
		case *node:
			out[i] = p.clone(fns, nodes)
		case *fn:
			out[i] = p
			if c := fns[p]; c != nil {
				out[i] = c
			}
		default:
			out[i] = p
		}
	}
	return out
}

// children lists the direct subexpressions, statements first.
func (n *node) children() []*node {
	var out []*node
	add := func(parts []any) {
		for _, p := range parts {
			if c, ok := p.(*node); ok {
				out = append(out, c)
			}
		}
	}
	for _, s := range n.stmts {
		add(s.src)
	}
	add(n.src)
	return out
}

func (n *node) walk(visit func(*node)) {
	visit(n)
	for _, c := range n.children() {
		c.walk(visit)
	}
}
