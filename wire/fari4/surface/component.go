package surface

import (
	"maps"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

// componentStart uses the ordinary parser's declaration spans to distinguish
// surface declarations from identifiers inside existing pure declarations.
// The preliminary parse may diagnose component syntax; its earlier complete
// declarations still supply the lexical boundaries needed here.
func componentStart(src []byte, ts []spec.Token, end int, prof spec.Profile) int {
	var candidates []int
	for i := 1; i+2 < end; i++ {
		if ts[i-1].Kind == spec.TokNewline && ts[i].Raw == "component" &&
			lowerName.MatchString(ts[i+1].Raw) && ts[i+2].Raw == "(" {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return end
	}
	file, _ := syntax.Parse(src[:ts[end].Span.Start.Offset], "", prof)
	for _, i := range candidates {
		offset := ts[i].Span.Start.Offset
		nested := false
		for _, d := range file.Decls {
			span := d.DeclSpan()
			if span.Start.Offset < offset && offset < span.End.Offset {
				nested = true
				break
			}
		}
		if !nested {
			return i
		}
	}
	return end
}

// Components contain source tokens, never runtime plan nodes. Expansion uses a
// fresh lexical environment whose parameter paths refer to the caller's paths.
type component struct {
	params []componentParam
	body   []spec.Token
	span   spec.Span
}
type componentParam struct {
	name, typeName string
	span           spec.Span
}

const maxComponentDepth = 32
const maxComponentExpansions = 4096

func (p *compiler) readComponents() {
	for p.take("component") {
		sp := p.cur().Span
		name := p.ident(false)
		if _, ok := p.components[name]; ok {
			fail(spec.ErrShadow, sp, "duplicate component %s", name)
		}
		p.expect("(")
		var params []componentParam
		seen := map[string]bool{}
		if p.cur().Raw != ")" {
			for {
				ps := p.cur().Span
				param := p.ident(false)
				if seen[param] {
					fail(spec.ErrShadow, ps, "duplicate parameter %s", param)
				}
				seen[param] = true
				p.expect(":")
				typ := p.ident(true)
				params = append(params, componentParam{param, typ, ps})
				if !p.take(",") {
					break
				}
			}
		}
		p.expect(")")
		p.newline()
		start := p.pos
		depth := 0
		parenDepth := 0
		lineStart := true
		for {
			tok := p.cur()
			if tok.Kind == spec.TokEOF {
				fail(spec.ErrSyntax, tok.Span, "unterminated component %s", name)
			}
			switch tok.Kind {
			case spec.TokLParen:
				parenDepth++
			case spec.TokRParen:
				if parenDepth > 0 {
					parenDepth--
				}
			}
			if lineStart && parenDepth == 0 {
				switch tok.Raw {
				case "end":
					if depth == 0 {
						body := append([]spec.Token(nil), p.ts[start:p.pos]...)
						body = append(body, spec.Token{Kind: spec.TokEOF, Span: tok.Span})
						p.components[name] = component{params, body, sp}
						p.pos++
						p.newline()
						goto next
					}
					depth--
				case "group", "when", "each", "match",
					"landmark", "disclosure", "form", "table", "thead", "tbody", "tr", "td", "dialog", "svg", "svg_g":
					depth++
				}
			}
			lineStart = tok.Kind == spec.TokNewline
			p.pos++
		}
	next:
	}
}

func (p *compiler) useComponent(env scope, depth, keyBytes int, parentKind string, sp spec.Span) ([]any, work) {
	name := p.ident(false)
	c, ok := p.components[name]
	if !ok {
		fail(spec.ErrType, sp, "unknown component %s", name)
	}
	p.expect("(")
	args := make([]ref, 0, len(c.params))
	if p.cur().Raw != ")" {
		for {
			args = append(args, p.path(env))
			if !p.take(",") {
				break
			}
		}
	}
	p.expect(")")
	if len(args) != len(c.params) {
		fail(spec.ErrType, sp, "component %s expects %d arguments", name, len(c.params))
	}
	return p.expandComponent(name, c, args, env, depth, keyBytes, parentKind, sp)
}

func (p *compiler) expandComponent(name string, c component, args []ref, caller scope, depth, keyBytes int, parentKind string, sp spec.Span) ([]any, work) {
	if p.componentStack[name] {
		fail(spec.ErrType, sp, "recursive component %s", name)
	}
	if len(p.componentStack) >= maxComponentDepth || p.expansions >= maxComponentExpansions {
		fail(spec.ErrBudget, sp, "component expansion limit exceeded")
	}
	p.expansions++
	env := scope{}
	// Retain match refinements without exposing the caller's lexical names.
	for k, v := range caller {
		if len(k) >= 7 && k[:7] == "#match:" {
			env[k] = v
		}
	}
	for i, param := range c.params {
		if args[i].t != p.named(param.typeName, param.span, 0) {
			fail(spec.ErrType, sp, "component %s argument %s has wrong type", name, param.name)
		}
		env[param.name] = args[i]
	}
	oldTS, oldPos := p.ts, p.pos
	p.ts, p.pos = c.body, 0
	p.componentStack[name] = true
	nodes, w := p.block(env, depth, keyBytes, parentKind)
	if p.cur().Kind != spec.TokEOF {
		fail(spec.ErrSyntax, p.cur().Span, "unexpected token in component")
	}
	delete(p.componentStack, name)
	p.ts, p.pos = oldTS, oldPos
	return nodes, w
}

// Validate every declaration, including unreachable components. Isolate the
// generated schema and lookup tables so unused declarations do not affect ABI.
func (p *compiler) validateComponents() {
	oldTypes, oldSchema, oldTables, oldInputs := p.types, p.plan.Types, p.plan.Tables, p.tableInput
	oldInLoop, oldLoopCount, oldExpansions := p.inLoop, p.loopCount, p.expansions
	p.types = maps.Clone(p.types)
	p.plan.Types = maps.Clone(p.plan.Types)
	p.plan.Tables = maps.Clone(p.plan.Tables)
	p.tableInput = maps.Clone(p.tableInput)
	for _, name := range slices.Sorted(maps.Keys(p.components)) {
		c := p.components[name]
		p.inLoop = false
		p.loopCount = 0
		args := make([]ref, len(c.params))
		for i, param := range c.params {
			args[i] = ref{param.name, p.named(param.typeName, param.span, 0)}
		}
		p.expandComponent(name, c, args, nil, 0, 0, "*", c.span)
	}
	p.types, p.plan.Types, p.plan.Tables, p.tableInput = oldTypes, oldSchema, oldTables, oldInputs
	p.inLoop, p.loopCount, p.expansions = oldInLoop, oldLoopCount, oldExpansions
}
