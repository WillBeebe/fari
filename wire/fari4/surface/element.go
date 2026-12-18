package surface

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// scalar reads a literal or checked scalar field. Static bounds travel with
// the value, so text escaping and numeric ranges can be proved before output.
func (p *compiler) scalar(env scope) (any, *typ) {
	tok := p.cur()
	switch tok.Kind {
	case spec.TokString:
		p.pos++
		s, e := strconv.Unquote(tok.Raw)
		if e != nil || !utf8.ValidString(s) || strings.ContainsAny(s, "\r\x00") {
			fail(spec.ErrType, tok.Span, "invalid surface string")
		}
		kind := "ascii"
		for _, c := range s {
			if c > 127 {
				kind = "utf8"
				break
			}
		}
		return s, &typ{kind: kind, low: len(s), high: len(s), size: sat(6*len(s) + 2)}
	case spec.TokInt:
		p.pos++
		n, e := strconv.ParseUint(tok.Raw, 10, 53)
		if e != nil || uint64(int(n)) != n {
			fail(spec.ErrBound, tok.Span, "expected exact integer literal")
		}
		return int(n), &typ{kind: "range", low: int(n), high: int(n), size: len(tok.Raw)}
	case spec.TokTrue, spec.TokFalse:
		p.pos++
		return tok.Kind == spec.TokTrue, boolean
	}
	r := p.path(env)
	return []any{"get", r.path}, r.t
}

func (p *compiler) action(env scope) ([]any, int) {
	tok := p.cur()
	name := p.ident(true)
	fs, ok := p.types[p.plan.Intent].cases[name]
	if !ok {
		fail(spec.ErrType, tok.Span, "unknown intent %s", name)
	}
	fields := map[string]any{}
	if len(fs) > 0 || p.cur().Kind == spec.TokLParen {
		p.expect("(")
		p.skip()
		for i, f := range fs {
			if i > 0 {
				p.expect(",")
				p.skip()
			}
			arg := p.cur()
			v, t := p.scalar(env)
			target := f.t
			switch target.kind {
			case "ascii", "utf8", "bool", "range":
			case "enum":
				if p.plan.Machine == nil || target != t {
					fail(spec.ErrType, arg.Span, "expected a matching enum field on a machine surface")
				}
			default:
				fail(spec.ErrType, arg.Span, "expected scalar intent field %s", f.name)
			}
			if (target.kind != t.kind && !(target.kind == "utf8" && t.kind == "ascii")) || t.low < target.low || t.high > target.high {
				fail(spec.ErrType, arg.Span, "intent argument does not fit field %s", f.name)
			}
			fields[f.name] = v
		}
		p.skip()
		p.expect(")")
	}
	return []any{name, fields}, len(fs) + 1
}

func (p *compiler) token() string {
	t := p.cur()
	if t.Kind != spec.TokString {
		fail(spec.ErrType, t.Span, "class must be a checked literal, table lookup or flag")
	}
	v, _ := p.scalar(nil)
	s := v.(string)
	if !classToken.MatchString(s) || len(s) > MaxLabel {
		fail(spec.ErrType, t.Span, "invalid class token")
	}
	return s
}

func (p *compiler) classPart(env scope) (any, int) {
	tok := p.cur()
	if tok.Kind == spec.TokString {
		s := p.token()
		return s, len(s)
	}
	name := p.ident(false)
	p.expect("(")
	v := p.path(env)
	if name == "flag" {
		if v.t.kind != "bool" {
			fail(spec.ErrType, tok.Span, "flag requires a Bool")
		}
		p.expect(",")
		s := p.token()
		p.expect(")")
		return []any{"flag", v.path, s}, len(s)
	}
	p.expect(")")
	n := p.table(tok, v.t)
	return []any{"lookup", name, v.path}, n
}

func (p *compiler) classes(env scope) (any, int, int) {
	if !p.take("classes") {
		v, n := p.classPart(env)
		return v, n, 1
	}
	p.expect("(")
	p.skip()
	parts := []any{"classes"}
	n := 0
	for {
		v, width := p.classPart(env)
		if len(parts) > 1 {
			n++
		}
		n = sat(n + width)
		parts = append(parts, v)
		p.skip()
		if !p.take(",") {
			break
		}
		p.skip()
	}
	p.expect(")")
	return parts, n, len(parts)
}

func (p *compiler) element(env scope, depth, keyBytes int) ([]any, work) {
	tok := p.cur()
	kind := p.ident(false)
	tag := kind
	attrs := map[string]any{}
	children := []any{}
	var action []any
	w := work{Bounds: Bounds{Elements: 1, Depth: 1, Steps: 1}, minRoots: 1, maxRoots: 1}
	allowed := map[string]bool{"class": true, "label": true}
	switch kind {
	case "group":
		tag = "div"
		attrs["role"] = "group"
	case "progress":
		allowed["value"] = true
		allowed["max"] = true
	case "button":
		attrs["type"] = "button"
		for _, k := range []string{"title", "text", "pressed", "disabled", "activate"} {
			allowed[k] = true
		}
	case "image":
		tag = "span"
		attrs["role"] = "img"
		allowed["title"] = true
	case "text":
		tag = "span"
		allowed["value"] = true
		delete(allowed, "label")
	default:
		fail(spec.ErrTarget, tok.Span, "unsupported surface element %s", kind)
	}
	// Opening and closing tags including the optional fixed role/type.
	w.HTMLBytes = 2*len(tag) + 5 + len(attrs)*16
	p.expect("(")
	p.skip()
	seen := map[string]bool{}
	maxProgress, maxValue := 0, 0
	for p.cur().Kind != spec.TokRParen {
		pt := p.cur()
		prop := p.ident(false)
		if !allowed[prop] || seen[prop] {
			fail(spec.ErrType, pt.Span, "duplicate or unsupported %s property %s", kind, prop)
		}
		seen[prop] = true
		p.expect("=")
		key := prop
		var value any
		var width int
		switch prop {
		case "class":
			v, n, steps := p.classes(env)
			value, width = v, n
			w.Steps += steps
		case "activate":
			v, steps := p.action(env)
			action = v
			w.Actions = 1
			w.BindingBytes = 40 + max(keyBytes, 16) + p.types[p.plan.Intent].size
			w.Steps += steps
			key = "data-fari-slot"
			width = 2
		default:
			v, t := p.scalar(env)
			value = v
			w.Steps++
			switch {
			case prop == "pressed" || prop == "disabled":
				if t.kind != "bool" {
					fail(spec.ErrType, pt.Span, "%s requires Bool", prop)
				}
				if prop == "pressed" {
					key = "aria-pressed"
				}
				width = 5
			case prop == "max" || prop == "value" && kind == "progress":
				if t.kind != "range" {
					fail(spec.ErrType, pt.Span, "progress requires a range")
				}
				if prop == "max" {
					n, isLiteral := v.(int)
					if !isLiteral || n == 0 {
						fail(spec.ErrType, pt.Span, "progress max must be a positive integer literal")
					}
					maxProgress = n
				} else {
					maxValue = t.high
				}
				width = t.size
			default:
				if t.kind != "ascii" && t.kind != "utf8" {
					fail(spec.ErrType, pt.Span, "%s requires text", prop)
				}
				if t.high > MaxLabel {
					fail(spec.ErrBudget, pt.Span, "%s exceeds %d bytes", prop, MaxLabel)
				}
				if prop == "label" {
					key = "aria-label"
					if t.low == 0 {
						fail(spec.ErrType, pt.Span, "expected nonempty accessible label")
					}
					if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
						fail(spec.ErrType, pt.Span, "blank accessible label")
					}
				}
				width = 6 * t.high
				if prop == "text" || prop == "value" {
					if depth+1 >= MaxDepth {
						fail(spec.ErrBudget, pt.Span, "text exceeds plan depth %d", MaxDepth)
					}
					key = ""
					w.TextNodes++
					children = append(children, []any{"text", v})
				}
			}
		}
		if key != "" {
			w.HTMLBytes += len(key) + 4
			if prop != "activate" {
				attrs[key] = value
			}
		}
		w.HTMLBytes = sat(w.HTMLBytes + width)
		p.skip()
		if !p.take(",") {
			break
		}
		p.skip()
		if p.cur().Kind == spec.TokRParen {
			fail(spec.ErrSyntax, p.cur().Span, "expected property after comma")
		}
	}
	p.expect(")")
	if kind != "text" && !seen["label"] {
		fail(spec.ErrType, tok.Span, "%s requires a label", kind)
	}
	if kind == "button" && !seen["activate"] {
		fail(spec.ErrType, tok.Span, "button requires activate")
	}
	if kind == "text" && !seen["value"] {
		fail(spec.ErrType, tok.Span, "text requires a value")
	}
	if kind == "progress" && (!seen["value"] || !seen["max"] || maxValue > maxProgress) {
		fail(spec.ErrBound, tok.Span, "progress value must be bounded by max")
	}
	if kind == "group" {
		p.newline()
		body, b := p.block(env, depth+1, keyBytes)
		p.expect("end")
		children = body
		w = w.sum(b)
		w.minRoots, w.maxRoots = 1, 1
		w.Depth = b.Depth + 1
	}
	node := []any{"el", tag, attrs, children}
	if action != nil {
		node = append(node, action)
	}
	return node, w
}
