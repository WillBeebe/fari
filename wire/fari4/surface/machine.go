package surface

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Machine is the data-only transition table for fari.html/2. Every state and
// event tag pair has exactly one result. Runtime values never index a code path
// other than a checked pair and the field comparisons in its expression.
type Machine struct {
	State   string                    `json:"state"`
	Update  string                    `json:"update"`
	Initial map[string]any            `json:"initial"`
	Cases   map[string]map[string]any `json:"cases"`
}

func (p *compiler) machineHeader() *Machine {
	sp := p.cur().Span
	name := p.ident(false)
	p.expect("from")
	initial := p.ident(true)
	d := p.helpers[name]
	if d == nil || !d.IsDecision || len(d.Args) != 2 || len(d.Params) > 0 || len(d.Where) > 0 || d.Depth != nil || len(d.Body) != 1 {
		fail(spec.ErrType, sp, "using requires a pure, two-argument decision returning a match")
	}
	// Resolve the state name before building the input schema. A nullary
	// state choice uses the same tagged wire shape as a state with fields.
	named := func(x spec.TypeExpr) string {
		t, ok := x.(*spec.NamedTypeExpr)
		if !ok || t.Module != "" || len(t.Args) > 0 {
			fail(spec.ErrType, d.Span, "expected a named state or event choice")
		}
		return t.Name
	}
	state := named(d.Args[0].Type)
	if state == p.plan.Intent || named(d.Args[1].Type) != p.plan.Intent || named(d.Ret) != state || d.Args[0].Name == d.Args[1].Name {
		fail(spec.ErrType, d.Span, "expected %s(state: S, event: %s) -> S with distinct choice types", name, p.plan.Intent)
	}
	return &Machine{State: state, Update: name, Initial: map[string]any{"tag": initial}, Cases: map[string]map[string]any{}}
}

func machineTags(t *typ, sp spec.Span, limits ProfileLimits) []string {
	if t.kind != "choice" {
		fail(spec.ErrType, sp, "state and event must be tagged choices")
	}
	if t.size > limits.MaxMachineBytes || t.values > limits.MaxIntentValues {
		fail(spec.ErrBudget, sp, "state or event exceeds %d bytes or %d values", limits.MaxMachineBytes, limits.MaxIntentValues)
	}
	names := slices.Sorted(maps.Keys(t.cases))
	for _, tag := range names {
		for _, f := range t.cases[tag] {
			switch f.t.kind {
			case "ascii", "utf8", "range", "bool", "enum":
			default:
				fail(spec.ErrType, sp, "machine payload %s.%s must be scalar", tag, f.name)
			}
		}
	}
	return names
}

// Lower the checked source match directly. Retain source order for overlapping
// wildcard arms and independently establish total coverage of the tag product.
func (p *compiler) lowerMachine(event *typ) {
	m := p.plan.Machine
	d := p.helpers[m.Update]
	state := p.named(m.State, d.Span, 0)
	states, events := machineTags(state, d.Span, p.limits), machineTags(event, d.Span, p.limits)
	if len(states) > p.limits.MaxMachinePairs/len(events) {
		fail(spec.ErrBudget, d.Span, "state/event product exceeds %d pairs", p.limits.MaxMachinePairs)
	}
	if fs, ok := state.cases[m.Initial["tag"].(string)]; !ok || len(fs) != 0 {
		fail(spec.ErrType, d.Span, "initial state must be a nullary constructor of %s", m.State)
	}
	ret, ok := d.Body[0].(*spec.ReturnStmt)
	if !ok {
		fail(spec.ErrType, d.Span, "machine decision must return a match")
	}
	match, ok := ret.Value.(*spec.MatchExpr)
	if !ok || len(match.Scrutinees) != 2 {
		fail(spec.ErrType, d.Span, "expected match on state and event")
	}
	for i, x := range match.Scrutinees {
		ref, ok := x.(*spec.IdentExpr)
		if !ok || ref.Prefix != 0 || ref.Name != d.Args[i].Name {
			fail(spec.ErrType, d.Span, "match state and event in parameter order")
		}
	}
	for _, s := range states {
		m.Cases[s] = map[string]any{}
	}
	remaining := p.limits.MaxPlan
	for _, arm := range match.Arms {
		if len(arm.Patterns) != 2 || arm.Guard != nil || arm.Body == nil {
			fail(spec.ErrType, arm.Span, "expected two unguarded constructor or wildcard patterns")
		}
		ctx := transition{state: state, args: d.Args, vars: scope{}, maxDepth: p.limits.MaxMachineDepth}
		ss := ctx.pattern(arm.Patterns[0], state, states, "state")
		es := ctx.pattern(arm.Patterns[1], event, events, "event")
		result := ctx.result(arm.Body, 0)
		// Charge the expanded table before materializing it. One wildcard
		// can replicate a large decision tree across every reachable pair.
		encoded, err := json.Marshal(result)
		if err != nil {
			fail(spec.ErrTarget, arm.Span, "cannot serialize transition")
		}
		added := false
		for _, s := range ss {
			for _, e := range es {
				if _, used := m.Cases[s][e]; used {
					continue
				}
				remaining -= len(encoded) + len(e) + 3
				if remaining < 0 {
					fail(spec.ErrBudget, arm.Span, "expanded transition table exceeds %d bytes", p.limits.MaxPlan)
				}
				m.Cases[s][e] = result
				added = true
			}
		}
		if !added {
			fail(spec.ErrShadow, arm.Span, "unreachable transition arm")
		}
	}
	for _, s := range states {
		for _, e := range events {
			if _, ok := m.Cases[s][e]; !ok {
				fail(spec.ErrCover, d.Span, "missing transition for %s and %s", s, e)
			}
		}
	}
}

type transition struct {
	state    *typ
	args     []spec.FieldAST
	vars     scope
	maxDepth int
}

func (c transition) pattern(pat spec.Pattern, choice *typ, tags []string, root string) []string {
	if _, ok := pat.(*spec.WildPat); ok {
		return tags
	}
	ctor, ok := pat.(*spec.CtorPat)
	if !ok || ctor.Qualifier != "" {
		fail(spec.ErrType, pat.PatSpan(), "expected a constructor or wildcard")
	}
	fields, ok := choice.cases[ctor.Name]
	if !ok || len(fields) != len(ctor.Args) {
		fail(spec.ErrType, ctor.Span, "invalid %s constructor pattern", root)
	}
	for i, arg := range ctor.Args {
		if _, wild := arg.(*spec.WildPat); wild {
			continue
		}
		v, ok := arg.(*spec.VarPat)
		if !ok {
			fail(spec.ErrType, arg.PatSpan(), "expected a field binding or wildcard")
		}
		if _, dup := c.vars[v.Name]; dup || v.Name == c.args[0].Name || v.Name == c.args[1].Name {
			fail(spec.ErrShadow, v.Span, "duplicate machine binding %s", v.Name)
		}
		c.vars[v.Name] = ref{root + "." + fields[i].name, fields[i].t}
	}
	return []string{ctor.Name}
}

func sameScalar(a, b *typ) bool {
	// Transparent scalar aliases with identical bounds have the same type.
	// Enum identity is nominal even when every case has the same spelling.
	if a.kind == "enum" {
		return a == b
	}
	return a.kind == b.kind && a.low == b.low && a.high == b.high
}

func (c transition) get(x spec.Expr) ([]any, *typ) {
	if id, ok := x.(*spec.IdentExpr); ok && id.Prefix == 0 {
		if v, ok := c.vars[id.Name]; ok {
			return []any{"get", v.path}, v.t
		}
	}
	fail(spec.ErrType, x.ExprSpan(), "transition requires a matched scalar payload field")
	return nil, nil
}

func (c transition) result(x spec.Expr, depth int) []any {
	var tag string
	var args []spec.Expr
	switch v := x.(type) {
	case *spec.IfExpr:
		if depth >= c.maxDepth {
			fail(spec.ErrBudget, v.Span, "transition comparison depth exceeds %d", c.maxDepth)
		}
		cond, ok := v.Cond.(*spec.BinaryExpr)
		if !ok || cond.Op != "==" {
			fail(spec.ErrType, v.Span, "transition condition must compare two fields for equality")
		}
		left, lt := c.get(cond.Left)
		right, rt := c.get(cond.Right)
		if !sameScalar(lt, rt) {
			fail(spec.ErrType, cond.Span, "transition comparison requires matching scalar types")
		}
		return []any{"ifEq", left, right, c.result(v.Then, depth+1), c.result(v.Else, depth+1)}
	case *spec.IdentExpr:
		if v.Prefix != 0 {
			fail(spec.ErrType, v.Span, "expected a state constructor")
		}
		if v.Name == c.args[0].Name {
			return []any{"state"}
		}
		tag = v.Name
	case *spec.CallExpr:
		ctor, ok := v.Callee.(*spec.IdentExpr)
		if !ok || ctor.Prefix != 0 || len(v.NamedArgs) > 0 || len(v.TypeArgs) > 0 {
			fail(spec.ErrType, v.Span, "expected a positional state constructor")
		}
		tag, args = ctor.Name, v.Args
	default:
		fail(spec.ErrType, x.ExprSpan(), "transition must preserve state, construct a state, or compare two fields")
	}
	fields, ok := c.state.cases[tag]
	if !ok || len(fields) != len(args) {
		fail(spec.ErrType, x.ExprSpan(), "invalid state constructor %s", tag)
	}
	payload := map[string]any{}
	for i, f := range fields {
		arg, t := c.get(args[i])
		if !sameScalar(t, f.t) {
			fail(spec.ErrType, args[i].ExprSpan(), "expected a matching scalar for %s.%s", tag, f.name)
		}
		payload[f.name] = arg
	}
	return []any{"make", tag, payload}
}
