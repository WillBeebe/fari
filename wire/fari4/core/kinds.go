package core

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"math/big"
	"strconv"
	"strings"
)

// resolveStaticArg resolves a surface StaticArgAST guided by its expected Kind.
func (c *checker) resolveStaticArg(arg spec.StaticArgAST, expected spec.Kind, k *staticEnv, depth int) (spec.StaticVal, bool) {
	switch expected.Tag {
	case spec.KindType:
		if arg.Nat != nil || arg.Effects != nil {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Type static argument, got non-Type"))
			return spec.StaticVal{}, false
		}
		if arg.Type == nil {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Type static argument, got %q", arg.Raw))
			return spec.StaticVal{}, false
		}
		ty := c.resolveTypeExpr(arg.Type, k, depth)
		return spec.StaticVal{Kind: expected, Type: ty}, true

	case spec.KindData:
		if arg.Nat != nil || arg.Effects != nil {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Data static argument, got non-Type"))
			return spec.StaticVal{}, false
		}
		if arg.Type == nil {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Data static argument, got %q", arg.Raw))
			return spec.StaticVal{}, false
		}
		ty := c.resolveTypeExpr(arg.Type, k, depth)
		if ty != nil && !c.typeSatisfiesPredicate(ty, spec.PredData) {
			c.addDiag(spec.NewDiag(
				spec.ErrKind,
				arg.Span,
				"type %s does not satisfy Data (required for Data kind parameter)",
				ty,
			))
			return spec.StaticVal{Kind: expected, Type: ty}, false
		}
		return spec.StaticVal{Kind: expected, Type: ty}, true

	case spec.KindNat:
		if arg.Nat != nil {
			ne, ok := c.resolveNatAST(arg.Nat, k)
			return spec.StaticVal{Kind: expected, Nat: ne}, ok
		}
		if arg.Raw != "" {
			if n, ok := new(big.Int).SetString(arg.Raw, 10); ok && n.Sign() >= 0 {
				return spec.StaticVal{Kind: expected, Nat: spec.NatBig(n)}, true
			}
			if b, ok := k.lookupVar(arg.Raw); ok && b.Kind.Tag == spec.KindNat {
				return spec.StaticVal{Kind: expected, Nat: spec.NatVar(k.resolveSkolemName(arg.Raw))}, true
			}
		}
		if nt, ok := arg.Type.(*spec.NamedTypeExpr); ok && nt.Module == "" && len(nt.Args) == 0 {
			if b, ok := k.lookupVar(nt.Name); ok && b.Kind.Tag == spec.KindNat {
				return spec.StaticVal{Kind: expected, Nat: spec.NatVar(k.resolveSkolemName(nt.Name))}, true
			}
		}
		c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Nat static argument"))
		return spec.StaticVal{}, false

	case spec.KindDim:
		name := staticArgRawName(arg)
		if name == "" {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Dim static argument"))
			return spec.StaticVal{}, false
		}
		if d, ok := c.resolveDimName(name, k, arg.Span); ok {
			return spec.StaticVal{Kind: expected, Dim: d}, true
		}
		return spec.StaticVal{}, false

	case spec.KindRow:
		if arg.Effects != nil && len(arg.Effects.Items) == 0 && arg.Effects.Tail == "" && arg.Effects.Var == "" {
			return spec.StaticVal{Kind: expected, Row: &spec.TRecord{}}, true
		}
		if arg.Type != nil {
			if rt, ok := arg.Type.(*spec.RecordTypeExpr); ok {
				ty := c.resolveTypeExpr(rt, k, depth)
				if rec, ok := ty.(*spec.TRecord); ok {
					return spec.StaticVal{Kind: expected, Row: rec}, true
				}
			}
			if nt, ok := arg.Type.(*spec.NamedTypeExpr); ok && nt.Module == "" && len(nt.Args) == 0 {
				if b, ok := k.lookupVar(nt.Name); ok && b.Kind.Tag == spec.KindRow {
					return spec.StaticVal{Kind: expected, Row: &spec.TRecord{Tail: k.resolveSkolemName(nt.Name)}}, true
				}
			}
		}
		c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Row static argument"))
		return spec.StaticVal{}, false

	case spec.KindEffects:
		if arg.Effects != nil {
			return spec.StaticVal{Kind: expected, Effects: c.resolveEffectRow(arg.Effects, k)}, true
		}
		if nt, ok := arg.Type.(*spec.NamedTypeExpr); ok && nt.Module == "" && len(nt.Args) == 0 {
			if b, ok := k.lookupVar(nt.Name); ok && b.Kind.Tag == spec.KindEffects {
				return spec.StaticVal{Kind: expected, Effects: spec.EffectRow{Tail: k.resolveSkolemName(nt.Name)}}, true
			}
		}
		c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Effects static argument"))
		return spec.StaticVal{}, false

	case spec.KindLabel:
		if arg.Effects != nil {
			readers := make([]string, 0, len(arg.Effects.Items))
			for _, it := range arg.Effects.Items {
				readers = append(readers, it.Kind)
			}
			return spec.StaticVal{Kind: expected, Label: c.resolveLabelNames(readers, k)}, true
		}
		name := staticArgRawName(arg)
		if name == "" {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Label static argument"))
			return spec.StaticVal{}, false
		}
		return spec.StaticVal{Kind: expected, Label: c.resolveLabelNames([]string{name}, k)}, true

	case spec.KindScope:
		name := staticArgRawName(arg)
		if name == "" {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Scope static argument"))
			return spec.StaticVal{}, false
		}
		if b, ok := k.lookupVar(name); ok && b.Kind.Tag != spec.KindScope {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected Scope static argument, got %s of kind %s", name, b.Kind))
			return spec.StaticVal{}, false
		}
		return spec.StaticVal{Kind: expected, Scope: spec.ScopeID(k.resolveSkolemName(name))}, true

	case spec.KindState:
		name := staticArgRawName(arg)
		if name == "" {
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "expected State<%s> static argument", expected.Protocol))
			return spec.StaticVal{}, false
		}
		if b, ok := k.lookupVar(name); ok {
			if b.Kind.Tag == spec.KindState && (expected.Protocol == "" || b.Kind.Protocol == expected.Protocol) {
				return spec.StaticVal{Kind: expected, State: k.resolveSkolemName(name)}, true
			}
			c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "static variable %q has kind %s, expected %s", name, b.Kind, expected))
			return spec.StaticVal{}, false
		}
		if expected.Protocol != "" {
			if pd, ok := c.protocolDefs[expected.Protocol]; ok && len(pd.Transitions)+len(pd.Terminals) > 0 {
				if !protocolHasState(pd, name) {
					c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "state %q is not a state of protocol %s", name, expected.Protocol))
					return spec.StaticVal{}, false
				}
			} else if decl, okD := c.protocolDecls[expected.Protocol]; okD && len(decl.Transitions)+len(decl.Terminals) > 0 {
				if !protocolDeclHasState(decl, name) {
					c.addDiag(spec.NewDiag(spec.ErrKind, arg.Span, "state %q is not a state of protocol %s", name, expected.Protocol))
					return spec.StaticVal{}, false
				}
			}
		}
		return spec.StaticVal{Kind: expected, State: name}, true
	}
	return spec.StaticVal{}, false
}

func protocolDeclHasState(pd *spec.ProtocolDecl, state string) bool {
	for _, t := range pd.Terminals {
		if t == state {
			return true
		}
	}
	for _, tr := range pd.Transitions {
		if tr.From == state || tr.To == state {
			return true
		}
	}
	return false
}

func protocolHasState(pd *spec.ProtocolDefIR, state string) bool {
	for _, t := range pd.Terminals {
		if t == state {
			return true
		}
	}
	for _, tr := range pd.Transitions {
		if tr.From == state || tr.To == state {
			return true
		}
	}
	return false
}

func (c *checker) resolveDimName(name string, k *staticEnv, span spec.Span) (spec.Dim, bool) {
	switch name {
	case "One":
		return spec.DimOne(), true
	case "Percent":
		return spec.DimBase(spec.DimBasePercent), true
	case "ms", "Ms", "MS":
		return spec.DimBase(spec.DimBaseMS), true
	case "bytes", "Bytes":
		return spec.DimBase(spec.DimBaseBytes), true
	case "items", "Items":
		return spec.DimBase(spec.DimBaseItems), true
	case "symbols", "Symbols":
		return spec.DimBase(spec.DimBaseSymbols), true
	case "pcm_frames", "PCMFrames":
		return spec.DimBase(spec.DimBasePCMFrames), true
	}
	if b, ok := k.lookupVar(name); ok {
		if b.Kind.Tag == spec.KindDim {
			return spec.DimVar(k.resolveSkolemName(name)), true
		}
		c.addDiag(spec.NewDiag(spec.ErrKind, span, "expected Dim, got %q of kind %s", name, b.Kind))
		return spec.Dim{}, false
	}
	// Allow nominal base dimension names when lowercase or declared.
	if len(name) > 0 && name[0] >= 'a' && name[0] <= 'z' {
		return spec.DimBase(name), true
	}
	c.addDiag(spec.NewDiag(spec.ErrKind, span, "unknown dimension %q", name))
	return spec.Dim{}, false
}

func (c *checker) resolveNatAST(na *spec.NatAST, k *staticEnv) (spec.NatExpr, bool) {
	if na == nil {
		return spec.NatConst(0), false
	}
	switch na.Op {
	case "const":
		v, ok := new(big.Int).SetString(na.Value, 10)
		if !ok || v.Sign() < 0 {
			c.addDiag(spec.NewDiag(spec.ErrBound, na.Span, "invalid Nat constant %q", na.Value))
			return spec.NatConst(0), false
		}
		ne := spec.NatBig(v)
		if !ne.CheckCoeffBits(c.prof.MaxCoeffBits) {
			c.addDiag(spec.NewDiag(spec.ErrLimit, na.Span, "Nat constant exceeds %d-bit cap", c.prof.MaxCoeffBits))
			return spec.NatConst(0), false
		}
		return ne, true

	case "var":
		b, ok := k.lookupVar(na.Value)
		if !ok {
			// Check if raw integer string leaked into var
			if v, err := strconv.ParseUint(na.Value, 10, 64); err == nil {
				return spec.NatConst(v), true
			}
			c.addDiag(spec.NewDiag(spec.ErrKind, na.Span, "unbound Nat variable %q", na.Value))
			return spec.NatConst(0), false
		}
		if b.Kind.Tag != spec.KindNat {
			c.addDiag(spec.NewDiag(spec.ErrKind, na.Span, "static variable %q has kind %s, expected Nat", na.Value, b.Kind))
			return spec.NatConst(0), false
		}
		return spec.NatVar(k.resolveSkolemName(na.Value)), true

	case "len":
		return spec.NatVar("len#" + na.Value), true

	case "+":
		l, lok := c.resolveNatAST(na.Left, k)
		r, rok := c.resolveNatAST(na.Right, k)
		if !lok || !rok {
			return spec.NatConst(0), false
		}
		res := l.Add(r)
		if !res.CheckCoeffBits(c.prof.MaxCoeffBits) {
			c.addDiag(spec.NewDiag(spec.ErrLimit, na.Span, "Nat expression coefficient exceeds %d bits", c.prof.MaxCoeffBits))
			return spec.NatConst(0), false
		}
		return res, true

	case "-":
		l, lok := c.resolveNatAST(na.Left, k)
		r, rok := c.resolveNatAST(na.Right, k)
		if !lok || !rok {
			return spec.NatConst(0), false
		}
		res := l.Sub(r)
		if lv, ok := res.IsConst(); ok && lv.Sign() < 0 {
			c.addDiag(spec.NewDiag(spec.ErrBound, na.Span, "Nat subtraction underflows below zero (%s)", lv))
			return spec.NatConst(0), false
		}
		return res, true

	case "*":
		l, lok := c.resolveNatAST(na.Left, k)
		r, rok := c.resolveNatAST(na.Right, k)
		if !lok || !rok {
			return spec.NatConst(0), false
		}
		res, affineOK := l.MulAffine(r)
		if !affineOK {
			// T03-15: N*M with two free unknowns is outside the affine index language -> F4-BOUND.
			c.addDiag(spec.NewDiag(
				spec.ErrBound,
				na.Span,
				"nonlinear Nat product (%s) * (%s) is outside the affine index language",
				l, r,
			))
			return spec.NatConst(0), false
		}
		if !res.CheckCoeffBits(c.prof.MaxCoeffBits) {
			c.addDiag(spec.NewDiag(spec.ErrLimit, na.Span, "Nat expression coefficient exceeds %d bits", c.prof.MaxCoeffBits))
			return spec.NatConst(0), false
		}
		return res, true
	}
	c.addDiag(spec.NewDiag(spec.ErrBound, na.Span, "unsupported Nat operator %q", na.Op))
	return spec.NatConst(0), false
}

func (c *checker) resolveEffectRow(ea *spec.EffectRowAST, k *staticEnv) spec.EffectRow {
	if ea == nil {
		return spec.PureEffects()
	}
	if ea.Var != "" {
		b, ok := k.lookupVar(ea.Var)
		if !ok || b.Kind.Tag != spec.KindEffects {
			c.addDiag(spec.NewDiag(spec.ErrKind, ea.Span, "effect variable %q must have kind Effects", ea.Var))
			return spec.PureEffects()
		}
		return spec.EffectRow{Tail: k.resolveSkolemName(ea.Var)}
	}
	items := make([]spec.Effect, 0, len(ea.Items))
	for _, it := range ea.Items {
		ek, ok := parseEffectKind(it.Kind)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrEffect, it.Span, "unknown effect %q", it.Kind))
			continue
		}
		idx := it.Index
		if idx != "" {
			idx = k.resolveSkolemName(idx)
		}
		items = append(items, spec.Effect{Kind: ek, Index: idx})
	}
	tail := ea.Tail
	if tail != "" {
		b, ok := k.lookupVar(tail)
		if !ok || b.Kind.Tag != spec.KindEffects {
			c.addDiag(spec.NewDiag(spec.ErrKind, ea.Span, "effect row tail %q must have kind Effects", tail))
		}
		tail = k.resolveSkolemName(tail)
	}
	return spec.NewEffectRow(items, tail)
}

func parseEffectKind(s string) (spec.EffectKind, bool) {
	switch spec.EffectKind(s) {
	case spec.EffRead, spec.EffPropose, spec.EffCommit, spec.EffSend, spec.EffAwait,
		spec.EffSupervise, spec.EffClock, spec.EffPresent, spec.EffPlay, spec.EffRecord,
		spec.EffPublish, spec.EffFail, spec.EffRelease:
		return spec.EffectKind(s), true
	default:
		return "", false
	}
}

func (c *checker) resolveLabelAST(la spec.LabelAST, k *staticEnv) spec.Label {
	return c.resolveLabelNames(la.Readers, k)
}

func (c *checker) resolveLabelNames(readers []string, k *staticEnv) spec.Label {
	if len(readers) == 0 {
		return spec.NoReadersLabel()
	}
	if len(readers) == 1 {
		r := readers[0]
		switch r {
		case "Public":
			return spec.PublicLabel()
		case "NoReaders":
			return spec.NoReadersLabel()
		}
		if b, ok := k.lookupVar(r); ok && b.Kind.Tag == spec.KindLabel {
			return spec.VarLabel(k.resolveSkolemName(r))
		}
	}
	return spec.SetLabel(readers...)
}

func clonePredMap(m map[spec.PredicateKind]bool) map[spec.PredicateKind]bool {
	out := make(map[spec.PredicateKind]bool, len(m))
	for k, v := range m {
		if v {
			out[k] = true
		}
	}
	return out
}

func opaqueUseFromDerives(derives map[spec.PredicateKind]bool) spec.UseDiscipline {
	if derives[spec.PredData] || derives[spec.PredCopy] {
		return spec.UseReusable
	}
	if derives[spec.PredDrop] {
		return spec.UseAffine
	}
	return spec.UseLinear
}

// typeDiscipline returns the exact use discipline of t, consulting nominal declarations.
func (c *checker) typeDiscipline(t spec.Type) spec.UseDiscipline {
	return c.typeDisciplineVisited(t, map[string]bool{})
}

func (c *checker) typeDisciplineVisited(t spec.Type, visited map[string]bool) spec.UseDiscipline {
	if t == nil {
		return spec.UseReusable
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	switch x := t.(type) {
	case *spec.TNominal:
		visitKey := x.ID.String() + "|" + x.String()
		if visited[visitKey] {
			return spec.UseReusable
		}
		visited[visitKey] = true
		defer delete(visited, visitKey)
		if def, ok := c.recordDefs[x.ID.Name]; ok && def.ID == x.ID {
			if len(x.Args) > 0 && len(def.Params) == len(x.Args) {
				sub := newSubstMap()
				for i, p := range def.Params {
					sub.bind(p.Name, x.Args[i])
				}
				u := spec.UseReusable
				for _, f := range def.Fields {
					u = u.Combine(c.typeDisciplineVisited(sub.applyType(f.Type), visited))
				}
				return u
			}
			return def.Use
		}
		if def, ok := c.choiceDefs[x.ID.Name]; ok && def.ID == x.ID {
			if len(x.Args) > 0 && len(def.Params) == len(x.Args) {
				sub := newSubstMap()
				for i, p := range def.Params {
					sub.bind(p.Name, x.Args[i])
				}
				u := spec.UseReusable
				for _, v := range def.Variants {
					for _, f := range v.Fields {
						u = u.Combine(c.typeDisciplineVisited(sub.applyType(f.Type), visited))
					}
				}
				return u
			}
			return def.Use
		}
		if def, ok := c.typeDefs[x.ID.Name]; ok && def.Opaque && def.ID == x.ID {
			return opaqueUseFromDerives(def.Derives)
		}
		return x.Discipline()
	case *spec.TTuple:
		u := spec.UseReusable
		for _, e := range x.Elems {
			u = u.Combine(c.typeDisciplineVisited(e, visited))
		}
		return u
	case *spec.TOption:
		return c.typeDisciplineVisited(x.Elem, visited)
	case *spec.TResult:
		return c.typeDisciplineVisited(x.Ok, visited).Combine(c.typeDisciplineVisited(x.Err, visited))
	case *spec.TExists:
		return c.typeDisciplineVisited(x.Body, visited)
	default:
		return t.Discipline()
	}
}

// typeSatisfiesPredicate checks closed compiler-derived structural predicates
// (Copy, Drop, Data, Eq, Ord) on type t.
func (c *checker) typeSatisfiesPredicate(t spec.Type, pred spec.PredicateKind) bool {
	return c.typeSatisfiesPredicateVisited(t, pred, map[string]bool{})
}

func (c *checker) typeSatisfiesPredicateVisited(t spec.Type, pred spec.PredicateKind, visited map[string]bool) bool {
	if t == nil {
		return false
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	if _, isMeta := t.(*spec.TMeta); isMeta {
		return false
	}

	switch pred {
	case spec.PredCopy:
		return c.typeDiscipline(t).CanCopy()
	case spec.PredDrop:
		return c.typeDiscipline(t).CanDrop()
	case spec.PredData:
		if isCapabilityOrCredential(t) {
			return false
		}
		switch x := t.(type) {
		case *spec.TNominal:
			visitKey := x.ID.String() + "|" + x.String()
			if visited[visitKey] {
				return true
			}
			visited[visitKey] = true
			defer delete(visited, visitKey)
			if def, ok := c.typeDefs[x.ID.Name]; ok && def.Opaque && def.ID == x.ID {
				return def.Derives[spec.PredData]
			}
			if def, ok := c.recordDefs[x.ID.Name]; ok && def.ID == x.ID {
				if len(def.Fields) > 0 {
					sub := newSubstMap()
					for i, p := range def.Params {
						if i < len(x.Args) {
							sub.bind(p.Name, x.Args[i])
						}
					}
					for _, f := range def.Fields {
						if !c.typeSatisfiesPredicateVisited(sub.applyType(f.Type), spec.PredData, visited) {
							return false
						}
					}
					return true
				}
				return def.Derives[spec.PredData]
			}
			if def, ok := c.choiceDefs[x.ID.Name]; ok && def.ID == x.ID {
				if len(def.Variants) > 0 {
					sub := newSubstMap()
					for i, p := range def.Params {
						if i < len(x.Args) {
							sub.bind(p.Name, x.Args[i])
						}
					}
					for _, v := range def.Variants {
						for _, f := range v.Fields {
							if !c.typeSatisfiesPredicateVisited(sub.applyType(f.Type), spec.PredData, visited) {
								return false
							}
						}
					}
					return true
				}
				return def.Derives[spec.PredData]
			}
			return x.Derives[spec.PredData]
		case *spec.TSeq:
			return c.typeSatisfiesPredicateVisited(x.Elem, spec.PredData, visited)
		case *spec.TTuple:
			for _, e := range x.Elems {
				if !c.typeSatisfiesPredicateVisited(e, spec.PredData, visited) {
					return false
				}
			}
			return true
		case *spec.TRecord:
			for _, f := range x.Fields {
				if !c.typeSatisfiesPredicateVisited(f.Type, spec.PredData, visited) {
					return false
				}
			}
			return true
		case *spec.TOption:
			return c.typeSatisfiesPredicateVisited(x.Elem, spec.PredData, visited)
		case *spec.TResult:
			return c.typeSatisfiesPredicateVisited(x.Ok, spec.PredData, visited) && c.typeSatisfiesPredicateVisited(x.Err, spec.PredData, visited)
		case *spec.TIndex:
			return c.typeSatisfiesPredicateVisited(x.Key, spec.PredData, visited) && c.typeSatisfiesPredicateVisited(x.Value, spec.PredData, visited)
		case *spec.TSet:
			return c.typeSatisfiesPredicateVisited(x.Key, spec.PredData, visited)
		case *spec.TTree:
			return c.typeSatisfiesPredicateVisited(x.Elem, spec.PredData, visited)
		case *spec.TExists:
			return x.Binder.Kind.Tag != spec.KindScope && c.typeSatisfiesPredicateVisited(x.Body, spec.PredData, visited)
		default:
			return spec.IsData(t)
		}

	case spec.PredEq, spec.PredOrd:
		if isCapabilityOrCredential(t) || c.containsCustodyHandleOrPermit(t) {
			return false
		}
		switch x := t.(type) {
		case *spec.TPrim, *spec.TQuantity, *spec.TFin, *spec.TBytes:
			return true
		case *spec.TVar:
			if pred == spec.PredOrd {
				return x.Predicates[spec.PredOrd]
			}
			return x.Predicates[spec.PredEq] || x.Predicates[spec.PredOrd]
		case *spec.TSeq:
			return c.typeSatisfiesPredicate(x.Elem, pred)
		case *spec.TTuple:
			for _, e := range x.Elems {
				if !c.typeSatisfiesPredicate(e, pred) {
					return false
				}
			}
			return true
		case *spec.TRecord:
			if x.Tail != "" || x.TailID > 0 {
				return false
			}
			for _, f := range x.Fields {
				if !c.typeSatisfiesPredicate(f.Type, pred) {
					return false
				}
			}
			return true
		case *spec.TOption:
			return c.typeSatisfiesPredicate(x.Elem, pred)
		case *spec.TResult:
			return c.typeSatisfiesPredicate(x.Ok, pred) && c.typeSatisfiesPredicate(x.Err, pred)
		case *spec.TNominal:
			der := x.Derives
			if def, ok := c.typeDefs[x.ID.Name]; ok && def.Opaque && def.ID == x.ID {
				der = def.Derives
			} else if def, ok := c.recordDefs[x.ID.Name]; ok && def.ID == x.ID {
				der = def.Derives
			} else if def, ok := c.choiceDefs[x.ID.Name]; ok && def.ID == x.ID {
				der = def.Derives
			}
			if pred == spec.PredOrd {
				return der[spec.PredOrd]
			}
			return der[spec.PredEq] || der[spec.PredOrd]
		default:
			return false
		}
	}
	return false
}

func containsStaticVars(t spec.Type) bool {
	if t == nil {
		return false
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TVar, *spec.TMeta:
		return true
	case *spec.TQuantity:
		return len(x.Low.Terms) > 0 || len(x.High.Terms) > 0 || x.Dim.Var != ""
	case *spec.TFin:
		return len(x.N.Terms) > 0
	case *spec.TSeq:
		return containsStaticVars(x.Elem) || len(x.Low.Terms) > 0 || len(x.High.Terms) > 0
	case *spec.TBytes:
		return len(x.Low.Terms) > 0 || len(x.High.Terms) > 0
	case *spec.TTuple:
		for _, e := range x.Elems {
			if containsStaticVars(e) {
				return true
			}
		}
	case *spec.TRecord:
		if x.Tail != "" || x.TailID > 0 {
			return true
		}
		for _, f := range x.Fields {
			if containsStaticVars(f.Type) {
				return true
			}
		}
	case *spec.TOption:
		return containsStaticVars(x.Elem)
	case *spec.TResult:
		return containsStaticVars(x.Ok) || containsStaticVars(x.Err)
	case *spec.TNominal:
		for _, a := range x.Args {
			if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
				if containsStaticVars(a.Type) {
					return true
				}
			} else if a.Kind.Tag == spec.KindNat && len(a.Nat.Terms) > 0 {
				return true
			}
		}
	case *spec.TLabeled:
		return x.Label.Kind == spec.LabelVar || containsStaticVars(x.Inner)
	}
	return false
}

// resolveOpaqueBody looks up the underlying representation of an opaque type
// inside its defining module.
func (c *checker) resolveOpaqueBody(nom *spec.TNominal) (spec.Type, bool) {
	if nom == nil || !nom.Opaque {
		return nil, false
	}
	def, ok := c.typeDefs[nom.ID.Name]
	if !ok || !def.Opaque || def.ID != nom.ID {
		return nil, false
	}
	sub := newSubstMap()
	for i, p := range def.Params {
		if i < len(nom.Args) {
			sub.bind(p.Name, nom.Args[i])
		}
	}
	return sub.applyType(def.Body), true
}

// instantiateRecordFields returns the instantiated field types for a nominal record.
func (c *checker) instantiateRecordFields(nom *spec.TNominal) ([]spec.FieldIR, bool) {
	if nom == nil {
		return nil, false
	}
	def, ok := c.recordDefs[nom.ID.Name]
	if !ok || def.ID != nom.ID {
		return nil, false
	}
	sub := newSubstMap()
	for i, p := range def.Params {
		if i < len(nom.Args) {
			sub.bind(p.Name, nom.Args[i])
		}
	}
	out := make([]spec.FieldIR, len(def.Fields))
	for i, f := range def.Fields {
		out[i] = spec.FieldIR{
			Name:    f.Name,
			Type:    sub.applyType(f.Type),
			FieldID: f.FieldID,
			Span:    f.Span,
		}
	}
	return out, true
}

// canonicalRowString creates a stable key for closed specialization tracking.
func closedInstanceKey(fnName string, args []spec.StaticVal) string {
	var b strings.Builder
	b.WriteString(fnName)
	b.WriteByte('<')
	for i, a := range args {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(a.String())
	}
	b.WriteByte('>')
	return b.String()
}
