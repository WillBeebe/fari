package surface

import (
	"maps"
	"regexp"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

type ref struct {
	path string
	t    *typ
}
type scope map[string]ref

func (env scope) bind(name string, v ref, sp spec.Span) {
	if _, ok := env[name]; ok || name == "m" {
		fail(spec.ErrShadow, sp, "duplicate or reserved binding %s", name)
	}
	env[name] = v
}

func (p *compiler) cur() spec.Token {
	if p.pos >= len(p.ts) {
		return spec.Token{Kind: spec.TokEOF}
	}
	return p.ts[p.pos]
}
func (p *compiler) take(raw string) bool {
	if p.cur().Raw != raw {
		return false
	}
	p.pos++
	return true
}
func (p *compiler) expect(raw string) {
	if !p.take(raw) {
		fail(spec.ErrSyntax, p.cur().Span, "expected %q, found %q", raw, p.cur().Raw)
	}
}
func (p *compiler) skip() {
	for p.cur().Kind == spec.TokNewline {
		p.pos++
	}
}
func (p *compiler) newline() {
	if p.cur().Kind != spec.TokNewline {
		fail(spec.ErrSyntax, p.cur().Span, "expected newline")
	}
	p.skip()
}

var lowerName = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]*$`)

func (p *compiler) ident(upper bool) string {
	t := p.cur()
	if upper && t.Kind != spec.TokIdentUpper || !upper && !lowerName.MatchString(t.Raw) {
		fail(spec.ErrSyntax, t.Span, "expected identifier, found %q", t.Raw)
	}
	safeName(t.Raw, t.Span)
	p.pos++
	return t.Raw
}

// Payload variables are bound to their exact field paths only while checking
// that arm. Looking through an unrefined choice is never a legal field read.
func (p *compiler) path(env scope) ref {
	tok := p.cur()
	name := p.ident(false)
	v, ok := env[name]
	if !ok {
		fail(spec.ErrType, tok.Span, "unbound surface variable %s", name)
	}
	for p.take(".") {
		sp := p.cur().Span
		k := p.ident(false)
		f, ok := v.t.fields[k]
		if !ok {
			fail(spec.ErrType, sp, "unknown field %s on %s", k, v.path)
		}
		v = ref{v.path + "." + k, f}
	}
	return v
}

func (p *compiler) block(env scope, depth, keyBytes int, parentKind string) ([]any, work) {
	return p.blockOpt(env, depth, keyBytes, parentKind, false)
}

func (p *compiler) blockOpt(env scope, depth, keyBytes int, parentKind string, allowEmpty bool) ([]any, work) {
	if depth >= p.limits.MaxDepth {
		fail(spec.ErrBudget, p.cur().Span, "plan depth exceeds %d", p.limits.MaxDepth)
	}
	var nodes []any
	var total work
	for p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokIdentUpper && p.cur().Kind != spec.TokEOF {
		tok := p.cur()
		var node []any
		var w work
		var expanded []any
		switch {
		case p.take("use"):
			expanded, w = p.useComponent(env, depth, keyBytes, parentKind, tok.Span)
		case p.take("when"):
			op := "when"
			if p.take("nonempty") {
				op = "nonempty"
				p.expect("(")
			}
			v := p.path(env)
			if op == "nonempty" {
				p.expect(")")
			}
			if op == "nonempty" && v.t.kind != "window" || op == "when" && v.t.kind != "bool" {
				fail(spec.ErrType, tok.Span, "invalid %s condition", op)
			}
			p.newline()
			body, b := p.block(env, depth+1, keyBytes, parentKind)
			p.expect("end")
			node = []any{op, v.path, body}
			w = b
			w.minRoots = 0
			w.Steps++
		case p.take("each"):
			if p.inLoop {
				if p.limits.MaxLoops <= 1 {
					fail(spec.ErrBudget, tok.Span, "only one non-nested window is permitted")
				}
				fail(spec.ErrBudget, tok.Span, "nested windows are not permitted")
			}
			p.loopCount++
			if p.loopCount > p.limits.MaxLoops {
				if p.limits.MaxLoops <= 1 {
					fail(spec.ErrBudget, tok.Span, "only one non-nested window is permitted")
				}
				fail(spec.ErrBudget, tok.Span, "surface exceeds %d loops", p.limits.MaxLoops)
			}
			p.inLoop = true
			item := p.ident(false)
			p.expect("in")
			window := p.path(env)
			if window.t.kind != "window" {
				fail(spec.ErrType, tok.Span, "each expects a Window")
			}
			nested := maps.Clone(env)
			nested.bind(item, ref{item, window.t.elem}, tok.Span)
			p.expect("key")
			if p.cur().Raw != item || window.t.elem.kind != "record" {
				fail(spec.ErrType, p.cur().Span, "expected key from the current item")
			}
			key := p.path(nested)
			if key.t.kind != "ascii" || key.t.low < 1 || key.t.high > 96 {
				fail(spec.ErrType, tok.Span, "expected a nonempty ASCII item key up to 96 bytes")
			}
			p.newline()
			body, b := p.block(nested, depth+1, key.t.size, parentKind)
			p.inLoop = false
			p.expect("end")
			if p.plan.Profile != ProfileV3 {
				if b.minRoots != 1 || b.maxRoots != 1 || b.Actions > 1 {
					fail(spec.ErrType, tok.Span, "each requires one root and at most one action per item on every path")
				}
			} else if b.maxRoots == 0 {
				fail(spec.ErrType, tok.Span, "each requires at least one root on some path")
			}
			node = []any{"each", window.path, item, key.path, body}
			b.Steps++ // key validation
			for i := 0; i < window.t.high; i++ {
				w = w.sum(b)
			}
			w.minRoots = 0
			w.Steps++
		case p.take("match"):
			v := p.path(env)
			if v.t.kind != "choice" {
				fail(spec.ErrType, tok.Span, "match expects a tagged choice")
			}
			// Re-matching the same path inside a narrowed arm could project
			// fields from the wrong constructor in a nested generated switch.
			marker := "#match:" + v.path
			if _, ok := env[marker]; ok {
				fail(spec.ErrShadow, tok.Span, "already matching %s", v.path)
			}
			p.newline()
			arms := map[string]any{}
			for p.cur().Kind == spec.TokIdentUpper {
				sp := p.cur().Span
				pat := p.ident(true)
				fs, ok := v.t.cases[pat]
				if !ok {
					fail(spec.ErrType, sp, "unknown constructor %s", pat)
				}
				if _, dup := arms[pat]; dup {
					fail(spec.ErrShadow, sp, "duplicate arm %s", pat)
				}
				nested := maps.Clone(env)
				nested[marker] = v
				if len(fs) > 0 {
					p.expect("(")
					for i, f := range fs {
						if i > 0 {
							p.expect(",")
						}
						nested.bind(p.ident(false), ref{v.path + "." + f.name, f.t}, sp)
					}
					p.expect(")")
				}
				p.expect("->")
				p.newline()
				body, b := p.block(nested, depth+1, keyBytes, parentKind)
				if len(arms) == 0 {
					w = b
				} else {
					w = w.branch(b)
				}
				arms[pat] = body
			}
			if len(arms) != len(v.t.cases) {
				fail(spec.ErrCover, tok.Span, "non-exhaustive surface match")
			}
			p.expect("end")
			node = []any{"match", v.path, arms}
			w.Steps++
		default:
			node, w = p.element(env, depth, keyBytes, parentKind)
		}
		if expanded != nil {
			nodes = append(nodes, expanded...)
		} else {
			nodes = append(nodes, node)
		}
		total = total.sum(w)
		total.check(tok.Span, p.limits)
		p.newline()
	}
	if len(nodes) == 0 && !allowEmpty {
		fail(spec.ErrSyntax, p.cur().Span, "empty surface block")
	}
	return nodes, total
}
