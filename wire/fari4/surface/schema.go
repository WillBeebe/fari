package surface

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Keep source aliases and named payload fields for the public JSON schema.
// An expanded core type alone loses those names.
type typ struct {
	kind      string
	low, high int
	wire      any
	elem      *typ
	fields    map[string]*typ
	cases     map[string][]field
	size      int // conservative compact JSON byte bound
	values    int // includes record, choice, window and scalar values
}
type field struct {
	name string
	t    *typ
}

var boolean = &typ{kind: "bool", wire: "Bool", size: 5, values: 1}
var classToken = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`)

func safeName(name string, span spec.Span) {
	switch name {
	case "", "constructor", "prototype", "__proto__":
		fail(spec.ErrType, span, "invalid surface name %q", name)
	}
}

func (p *compiler) collect(file *spec.File, mod *spec.ModuleIR) {
	if len(file.Stmts) != 0 {
		fail(spec.ErrTarget, file.Stmts[0].StmtSpan(), "no top-level operations on the HTML target")
	}
	for _, r := range mod.Refrains {
		if len(r.Effects.Items) > 0 || r.Effects.Tail != "" {
			fail(spec.ErrEffect, r.Span, "surface helper %s must be pure", r.Name)
		}
	}
	for _, decl := range file.Decls {
		var name string
		switch d := decl.(type) {
		case *spec.TypeDecl:
			if d.Opaque || len(d.Params) > 0 {
				fail(spec.ErrTarget, d.Span, "opaque and generic surface types are unsupported")
			}
			name = d.Name
		case *spec.RecordDecl:
			if len(d.Params) > 0 {
				fail(spec.ErrTarget, d.Span, "generic surface records are unsupported")
			}
			name = d.Name
		case *spec.ChoiceDecl:
			if len(d.Params) > 0 {
				fail(spec.ErrTarget, d.Span, "generic surface choices are unsupported")
			}
			name = d.Name
		case *spec.RefrainDecl:
			safeName(d.Name, d.Span)
			if d.Name == p.plan.Entry || d.Name == "classes" || d.Name == "flag" || d.Name == "nonempty" {
				fail(spec.ErrShadow, d.Span, "reserved surface name %s", d.Name)
			}
			p.helpers[d.Name] = d
			continue
		default:
			fail(spec.ErrTarget, decl.DeclSpan(), "surface modules accept only data declarations and pure refrains")
		}
		if _, duplicate := p.defs[name]; duplicate || name == "Bool" {
			fail(spec.ErrShadow, decl.DeclSpan(), "duplicate type %s", name)
		}
		p.defs[name] = decl
	}
}

func (p *compiler) named(name string, span spec.Span, depth int) *typ {
	if name == "Bool" {
		return boolean
	}
	if t, ok := p.types[name]; ok {
		if t == nil {
			fail(spec.ErrType, span, "cyclic surface type %s", name)
		}
		return t
	}
	if depth > spec.DefaultMaxTypeNesting {
		fail(spec.ErrLimit, span, "surface schema nesting exceeds limit")
	}
	p.types[name] = nil
	t := &typ{values: 1}
	var schema any
	switch d := p.defs[name].(type) {
	case *spec.TypeDecl:
		u := p.resolve(d.Body, depth+1)
		if u.kind == "choice" || u.kind == "enum" || u.kind == "record" {
			fail(spec.ErrType, d.Span, "use a named record or choice directly")
		}
		*t = *u
		schema = u.wire
	case *spec.RecordDecl:
		t.kind = "record"
		t.fields = map[string]*typ{}
		fs := map[string]any{}
		t.size = 2
		for _, f := range d.Fields {
			safeName(f.Name, f.Span)
			if _, dup := fs[f.Name]; dup {
				fail(spec.ErrRow, f.Span, "duplicate field %s", f.Name)
			}
			ft := p.resolve(f.Type, depth+1)
			t.fields[f.Name] = ft
			fs[f.Name] = ft.wire
			t.size = sat(t.size + len(f.Name) + 4 + ft.size)
			t.values = sat(t.values + ft.values)
		}
		schema = []any{"record", fs}
	case *spec.ChoiceDecl:
		t.kind = "enum"
		if name == p.plan.Intent || (p.plan.Machine != nil && name == p.plan.Machine.State) {
			t.kind = "choice"
		}
		t.cases = map[string][]field{}
		variants := map[string]any{}
		tags := []any{"enum"}
		for _, v := range d.Variants {
			if v.Returns != nil {
				fail(spec.ErrType, v.Span, "indexed choices are unsupported")
			}
			if _, dup := variants[v.Name]; dup {
				fail(spec.ErrShadow, v.Span, "duplicate variant %s", v.Name)
			}
			tags = append(tags, v.Name)
			n := len(v.Name) + 11
			count := 1
			fields := map[string]any{}
			var fs []field
			for _, f := range v.Payload {
				safeName(f.Name, f.Span)
				if _, dup := fields[f.Name]; dup || f.Name == "tag" {
					fail(spec.ErrRow, f.Span, "duplicate or reserved choice field %s", f.Name)
				}
				t.kind = "choice"
				ft := p.resolve(f.Type, depth+1)
				fields[f.Name] = ft.wire
				fs = append(fs, field{f.Name, ft})
				n = sat(n + len(f.Name) + 4 + ft.size)
				count = sat(count + ft.values)
			}
			t.cases[v.Name] = fs
			variants[v.Name] = fields
			t.size = max(n, t.size)
			t.values = max(count, t.values)
		}
		if len(variants) == 0 {
			fail(spec.ErrType, d.Span, "empty choice")
		}
		schema = tags
		if t.kind == "choice" {
			schema = []any{"choice", variants}
		}
	default:
		fail(spec.ErrType, span, "unknown surface data type %s", name)
	}
	t.wire = name
	p.plan.Types[name] = schema
	p.types[name] = t
	return t
}

func nat(a spec.StaticArgAST) int {
	if a.Nat == nil || a.Nat.Op != "const" {
		fail(spec.ErrBound, a.Span, "surface bounds must be integer literals")
	}
	n, err := strconv.ParseUint(a.Nat.Value, 10, 53)
	if err != nil || uint64(int(n)) != n {
		fail(spec.ErrBound, a.Span, "bound must be an exact integer on both hosts")
	}
	return int(n)
}

func (p *compiler) resolve(x spec.TypeExpr, depth int) *typ {
	if x == nil {
		fail(spec.ErrType, spec.Span{}, "missing type")
	}
	if depth > spec.DefaultMaxTypeNesting {
		fail(spec.ErrLimit, x.TypeSpan(), "surface schema nesting exceeds limit")
	}
	if _, label := x.(*spec.LabeledTypeExpr); label {
		fail(spec.ErrFlow, x.TypeSpan(), "only viewer-scoped data may enter a surface")
	}
	t, ok := x.(*spec.NamedTypeExpr)
	if !ok || t.Module != "" {
		fail(spec.ErrType, x.TypeSpan(), "expected closed surface data")
	}
	if len(t.Args) == 0 {
		return p.named(t.Name, t.Span, depth)
	}
	if len(t.Args) != 2 {
		fail(spec.ErrType, t.Span, "expected a bounded surface type")
	}
	hi := nat(t.Args[1])
	switch t.Name {
	case "Window":
		if hi > p.limits.MaxWindow {
			fail(spec.ErrBudget, t.Span, "window exceeds %d items", p.limits.MaxWindow)
		}
		elem := p.resolve(t.Args[0].Type, depth+1)
		return &typ{kind: "window", high: hi, elem: elem, wire: []any{"window", elem.wire, hi}, size: sat(2 + hi*(elem.size+1)), values: sat(1 + hi*elem.values)}
	case "Ascii", "Utf8", "Range":
		lo := nat(t.Args[0])
		if lo > hi {
			fail(spec.ErrBound, t.Span, "inverted surface bounds")
		}
		kind := strings.ToLower(t.Name)
		size := len(strconv.Itoa(hi))
		if kind != "range" {
			if hi > p.limits.MaxText {
				fail(spec.ErrBudget, t.Span, "surface text exceeds %d bytes", p.limits.MaxText)
			}
			size = sat(2 + 6*hi)
		}
		return &typ{kind: kind, low: lo, high: hi, wire: []any{kind, lo, hi}, size: size, values: 1}
	}
	fail(spec.ErrType, t.Span, "unsupported surface type %s", t.Name)
	return nil
}

// Only exhaustive unary matches returning literal tokens can become tables.
// Core has already checked their pure bodies, types and coverage. No callback
// or dynamic code is placed in the plan.
func (p *compiler) table(tok spec.Token, input *typ) int {
	d := p.helpers[tok.Raw]
	if d == nil || len(d.Params) > 0 || len(d.Args) != 1 || len(d.Body) != 1 || input.kind != "enum" ||
		p.resolve(d.Args[0].Type, 0) != input {
		fail(spec.ErrType, tok.Span, "expected unary enum helper %s", tok.Raw)
	}
	if p.tableInput[tok.Raw] == nil {
		out := p.resolve(d.Ret, 0)
		if out.kind != "ascii" && out.kind != "utf8" {
			fail(spec.ErrType, d.Span, "class helpers must return text")
		}
		ret, _ := d.Body[0].(*spec.ReturnStmt)
		if ret == nil {
			fail(spec.ErrType, d.Span, "expected return match")
		}
		m, _ := ret.Value.(*spec.MatchExpr)
		if m == nil || len(m.Scrutinees) != 1 {
			fail(spec.ErrType, d.Span, "expected unary match")
		}
		v, _ := m.Scrutinees[0].(*spec.IdentExpr)
		if v == nil || v.Name != d.Args[0].Name || v.Prefix != 0 {
			fail(spec.ErrType, d.Span, "match the helper argument directly")
		}
		entries := map[string]string{}
		for _, arm := range m.Arms {
			if len(arm.Patterns) != 1 || arm.Guard != nil {
				fail(spec.ErrType, arm.Span, "unsupported table pattern")
			}
			c, _ := arm.Patterns[0].(*spec.CtorPat)
			s, _ := arm.Body.(*spec.StringLitExpr)
			if c == nil || s == nil || !classToken.MatchString(s.Value) || len(s.Value) > p.limits.MaxLabel {
				fail(spec.ErrType, arm.Span, "expected enum case returning one literal class token")
			}
			if _, ok := input.cases[c.Name]; !ok {
				fail(spec.ErrType, arm.Span, "invalid enum case")
			}
			entries[c.Name] = s.Value
		}
		if len(entries) != len(input.cases) {
			fail(spec.ErrCover, d.Span, "incomplete class table")
		}
		p.tableInput[tok.Raw] = input
		p.plan.Tables[tok.Raw] = entries
	}
	n := 0
	for _, s := range p.plan.Tables[tok.Raw] {
		n = max(n, len(s))
	}
	return n
}
