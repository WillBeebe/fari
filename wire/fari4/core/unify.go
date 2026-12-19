package core

import (
	"math/big"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// resolveNat resolves all solved nat metas and local GADT nat equalities inside n.
func (c *checker) resolveNat(n spec.NatExpr, k *staticEnv) spec.NatExpr {
	changed := true
	cur := n
	for iter := 0; changed && iter < 32; iter++ {
		changed = false
		env := map[string]spec.NatExpr{}
		for _, t := range cur.Terms {
			if sol, ok := c.natMetaSol[t.Var]; ok {
				env[t.Var] = sol
				changed = true
			} else if k != nil {
				if eq, ok := k.natEqs[t.Var]; ok {
					env[t.Var] = eq
					changed = true
				}
			}
		}
		if changed {
			cur = cur.Subst(env)
		}
	}
	return cur
}

func (c *checker) resolveDim(d spec.Dim) spec.Dim {
	if d.Var != "" {
		if sol, ok := c.dimMetaSol[d.Var]; ok {
			return c.resolveDim(sol)
		}
		return d
	}
	if len(d.Entries) == 0 || len(c.dimMetaSol) == 0 {
		return d
	}
	res := spec.DimOne()
	for _, e := range d.Entries {
		if len(e.Base) > 1 && e.Base[0] == '$' {
			if sol, ok := c.dimMetaSol[e.Base[1:]]; ok {
				sol = c.resolveDim(sol)
				for i := 0; i < e.Exp; i++ {
					res = res.Mul(sol)
				}
				for i := 0; i < -e.Exp; i++ {
					res = res.Div(sol)
				}
				continue
			}
		}
		res = res.Mul(spec.Dim{Entries: []spec.DimEntry{e}})
	}
	return res
}

func (c *checker) resolveLabel(l spec.Label) spec.Label {
	for iter := 0; iter < 16 && l.Kind == spec.LabelVar; iter++ {
		sol, ok := c.lblMetaSol[l.Var]
		if !ok {
			break
		}
		l = sol
	}
	return l
}

func (c *checker) resolveScope(sc spec.ScopeID) spec.ScopeID {
	for iter := 0; iter < 16 && isMetaName(string(sc)); iter++ {
		sol, ok := c.scpMetaSol[string(sc)]
		if !ok {
			break
		}
		sc = sol
	}
	return sc
}

func (c *checker) resolveState(st string) string {
	for iter := 0; iter < 16 && isMetaName(st); iter++ {
		sol, ok := c.stMetaSol[st]
		if !ok {
			break
		}
		st = sol
	}
	return st
}

func (c *checker) resolveEffectRowVal(r spec.EffectRow) spec.EffectRow {
	items := make([]spec.Effect, 0, len(r.Items))
	for _, e := range r.Items {
		idx := e.Index
		if isMetaName(idx) {
			if sc, ok := c.scpMetaSol[idx]; ok {
				idx = string(c.resolveScope(sc))
			}
		}
		items = append(items, spec.Effect{Kind: e.Kind, Index: idx})
	}
	tail := r.Tail
	for iter := 0; iter < 16 && tail != ""; iter++ {
		sol, ok := c.effMetaSol[tail]
		if !ok {
			break
		}
		items = append(items, sol.Items...)
		tail = sol.Tail
	}
	return spec.NewEffectRow(items, tail)
}

func (c *checker) resolveRecord(r *spec.TRecord, k *staticEnv) *spec.TRecord {
	if r == nil {
		return nil
	}
	fields := make([]spec.RowField, 0, len(r.Fields))
	for _, f := range r.Fields {
		fields = append(fields, spec.RowField{Name: f.Name, Type: c.resolveType(f.Type, k)})
	}
	tail := r.Tail
	tailID := r.TailID
	visited := map[int]bool{}
	for tailID > 0 {
		if visited[tailID] {
			break
		}
		visited[tailID] = true
		sol, ok := c.rowMetaSol[tailID]
		if !ok || sol == nil {
			break
		}
		for _, f := range sol.Fields {
			fields = append(fields, spec.RowField{Name: f.Name, Type: c.resolveType(f.Type, k)})
		}
		tail = sol.Tail
		tailID = sol.TailID
	}
	if tail != "" && k != nil {
		tail = k.resolveSkolemName(tail)
	}
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
	return &spec.TRecord{Fields: fields, Tail: tail, TailID: tailID}
}

func (c *checker) resolveStaticVal(v spec.StaticVal, k *staticEnv) spec.StaticVal {
	out := v
	switch v.Kind.Tag {
	case spec.KindType, spec.KindData:
		out.Type = c.resolveType(v.Type, k)
	case spec.KindNat:
		out.Nat = c.resolveNat(v.Nat, k)
	case spec.KindDim:
		out.Dim = c.resolveDim(v.Dim)
	case spec.KindRow:
		out.Row = c.resolveRecord(v.Row, k)
	case spec.KindEffects:
		out.Effects = c.resolveEffectRowVal(v.Effects)
	case spec.KindLabel:
		out.Label = c.resolveLabel(v.Label)
	case spec.KindScope:
		out.Scope = c.resolveScope(v.Scope)
	case spec.KindState:
		out.State = c.resolveState(v.State)
	}
	return out
}

// resolveType follows solved TMeta chains, side-table metas, and local GADT equalities.
func (c *checker) resolveType(t spec.Type, k *staticEnv) spec.Type {
	if t == nil {
		return nil
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TVar:
		if k != nil {
			if eq, ok := k.typeEqs[x.Name]; ok && !spec.EqualType(eq, x) {
				return c.resolveType(eq, k)
			}
		}
		return x
	case *spec.TMeta, *spec.TPrim:
		return x
	case *spec.TQuantity:
		return &spec.TQuantity{
			Dim:  c.resolveDim(x.Dim),
			Low:  c.resolveNat(x.Low, k),
			High: c.resolveNat(x.High, k),
		}
	case *spec.TFin:
		return &spec.TFin{N: c.resolveNat(x.N, k)}
	case *spec.TSeq:
		return &spec.TSeq{
			Elem: c.resolveType(x.Elem, k),
			Low:  c.resolveNat(x.Low, k),
			High: c.resolveNat(x.High, k),
		}
	case *spec.TBytes:
		return &spec.TBytes{
			Kind: x.Kind,
			Low:  c.resolveNat(x.Low, k),
			High: c.resolveNat(x.High, k),
		}
	case *spec.TTuple:
		elems := make([]spec.Type, len(x.Elems))
		for i, e := range x.Elems {
			elems[i] = c.resolveType(e, k)
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		return c.resolveRecord(x, k)
	case *spec.TOption:
		return &spec.TOption{Elem: c.resolveType(x.Elem, k)}
	case *spec.TResult:
		return &spec.TResult{Ok: c.resolveType(x.Ok, k), Err: c.resolveType(x.Err, k)}
	case *spec.TNominal:
		args := make([]spec.StaticVal, len(x.Args))
		for i, a := range x.Args {
			args[i] = c.resolveStaticVal(a, k)
		}
		cp := *x
		cp.Args = args
		return &cp
	case *spec.TFn:
		params := make([]spec.Type, len(x.Params))
		for i, p := range x.Params {
			params[i] = c.resolveType(p, k)
		}
		cp := *x
		cp.Params = params
		cp.Ret = c.resolveType(x.Ret, k)
		cp.Effects = c.resolveEffectRowVal(x.Effects)
		cp.Control.CaptureLabel = c.resolveLabel(x.Control.CaptureLabel)
		cp.Control.RequiredSink = c.resolveLabel(x.Control.RequiredSink)
		return &cp
	case *spec.TExists:
		kSans := k
		if k != nil {
			kSans = k.clone()
			delete(kSans.typeEqs, x.Binder.Name)
			delete(kSans.natEqs, x.Binder.Name)
		}
		where := make([]spec.Predicate, len(x.Where))
		for i, w := range x.Where {
			where[i] = c.resolvePredicate(w, kSans)
		}
		return &spec.TExists{
			Binder: x.Binder,
			Where:  where,
			Body:   c.resolveType(x.Body, kSans),
		}
	case *spec.TLabeled:
		return spec.WrapLabel(c.resolveType(x.Inner, k), c.resolveLabel(x.Label))
	case *spec.TIndex:
		return &spec.TIndex{Key: c.resolveType(x.Key, k), Value: c.resolveType(x.Value, k), Cap: c.resolveNat(x.Cap, k)}
	case *spec.TSet:
		return &spec.TSet{Key: c.resolveType(x.Key, k), Cap: c.resolveNat(x.Cap, k)}
	case *spec.TTree:
		return &spec.TTree{Elem: c.resolveType(x.Elem, k), Depth: c.resolveNat(x.Depth, k), Nodes: c.resolveNat(x.Nodes, k)}
	case *spec.TInstant:
		return &spec.TInstant{Clock: c.resolveScope(x.Clock)}
	case *spec.TRef:
		cp := *x
		cp.Circuit = c.resolveScope(x.Circuit)
		cp.Low = c.resolveNat(x.Low, k)
		cp.High = c.resolveNat(x.High, k)
		return &cp
	case *spec.TAnswer:
		cp := *x
		cp.Circuit = c.resolveScope(x.Circuit)
		return &cp
	case *spec.TTail:
		cp := *x
		cp.Circuit = c.resolveScope(x.Circuit)
		cp.AccLen = c.resolveNat(x.AccLen, k)
		return &cp
	case *spec.TEndpoint:
		cp := *x
		cp.Circuit = c.resolveScope(x.Circuit)
		cp.State = c.resolveState(x.State)
		return &cp
	case *spec.TActor:
		cp := *x
		cp.Mesh = c.resolveScope(x.Mesh)
		return &cp
	case *spec.TTicket:
		cp := *x
		cp.Mesh = c.resolveScope(x.Mesh)
		cp.Payload = c.resolveType(x.Payload, k)
		return &cp
	case *spec.TRound:
		cp := *x
		cp.Mesh = c.resolveScope(x.Mesh)
		cp.N = c.resolveNat(x.N, k)
		cp.Payload = c.resolveType(x.Payload, k)
		return &cp
	case *spec.TReply:
		cp := *x
		cp.Mesh = c.resolveScope(x.Mesh)
		cp.Payload = c.resolveType(x.Payload, k)
		return &cp
	case *spec.TTally:
		return &spec.TTally{RoundID: c.resolveScope(x.RoundID), N: c.resolveNat(x.N, k)}
	case *spec.TPermit:
		cp := *x
		cp.Scope = c.resolveScope(x.Scope)
		cp.Audience = c.resolveLabel(x.Audience)
		return &cp
	case *spec.TWriter:
		return &spec.TWriter{Scope: c.resolveScope(x.Scope)}
	case *spec.TOwner:
		return &spec.TOwner{Scope: c.resolveScope(x.Scope)}
	case *spec.TStart:
		return &spec.TStart{Scope: c.resolveScope(x.Scope)}
	case *spec.TProposal:
		return &spec.TProposal{Scope: c.resolveScope(x.Scope)}
	case *spec.THead:
		return &spec.THead{Scope: c.resolveScope(x.Scope)}
	case *spec.TCredential:
		return &spec.TCredential{Scope: c.resolveScope(x.Scope)}
	case *spec.TReservation:
		return &spec.TReservation{PlanID: c.resolveScope(x.PlanID), Cap: x.Cap}
	case *spec.TSnapshot:
		return &spec.TSnapshot{Scope: c.resolveScope(x.Scope), Rev: x.Rev, Elem: c.resolveType(x.Elem, k)}
	case *spec.TPatch:
		return &spec.TPatch{Scope: c.resolveScope(x.Scope), From: x.From, To: x.To, Elem: c.resolveType(x.Elem, k)}
	case *spec.TEvent:
		return &spec.TEvent{Scope: c.resolveScope(x.Scope), ID: x.ID, Elem: c.resolveType(x.Elem, k)}
	case *spec.TAudio:
		return &spec.TAudio{
			Kind:     x.Kind,
			Rate:     c.resolveNat(x.Rate, k),
			Channels: c.resolveNat(x.Channels, k),
			Frames:   c.resolveNat(x.Frames, k),
		}
	case *spec.TCodec:
		return &spec.TCodec{
			Elem:     c.resolveType(x.Elem, k),
			Alphabet: c.resolveType(x.Alphabet, k),
			Low:      c.resolveNat(x.Low, k),
			High:     c.resolveNat(x.High, k),
			DescID:   x.DescID,
		}
	case *spec.TPreserved:
		return &spec.TPreserved{Elem: c.resolveType(x.Elem, k), DescID: x.DescID}
	default:
		return t
	}
}

func occursMeta(id int, t spec.Type) bool {
	if t == nil {
		return false
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TMeta:
		return x.ID == id
	case *spec.TSeq:
		return occursMeta(id, x.Elem)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if occursMeta(id, e) {
				return true
			}
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			if occursMeta(id, f.Type) {
				return true
			}
		}
	case *spec.TOption:
		return occursMeta(id, x.Elem)
	case *spec.TResult:
		return occursMeta(id, x.Ok) || occursMeta(id, x.Err)
	case *spec.TNominal:
		for _, a := range x.Args {
			if (a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData) && occursMeta(id, a.Type) {
				return true
			}
			if a.Kind.Tag == spec.KindRow && occursMeta(id, a.Row) {
				return true
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			if occursMeta(id, p) {
				return true
			}
		}
		return occursMeta(id, x.Ret)
	case *spec.TExists:
		for _, w := range x.Where {
			if w.TypeArg != nil && occursMeta(id, w.TypeArg) {
				return true
			}
		}
		return occursMeta(id, x.Body)
	case *spec.TLabeled:
		return occursMeta(id, x.Inner)
	case *spec.TIndex:
		return occursMeta(id, x.Key) || occursMeta(id, x.Value)
	case *spec.TSet:
		return occursMeta(id, x.Key)
	case *spec.TTree:
		return occursMeta(id, x.Elem)
	case *spec.TTicket:
		return occursMeta(id, x.Payload)
	case *spec.TRound:
		return occursMeta(id, x.Payload)
	case *spec.TReply:
		return occursMeta(id, x.Payload)
	case *spec.TSnapshot:
		return occursMeta(id, x.Elem)
	case *spec.TPatch:
		return occursMeta(id, x.Elem)
	case *spec.TEvent:
		return occursMeta(id, x.Elem)
	case *spec.TCodec:
		return occursMeta(id, x.Elem) || occursMeta(id, x.Alphabet)
	case *spec.TPreserved:
		return occursMeta(id, x.Elem)
	}
	return false
}

func (c *checker) occursRowMetaInType(id int, t spec.Type) bool {
	if t == nil {
		return false
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TRecord:
		r := c.resolveRecord(x, nil)
		if r.TailID == id {
			return true
		}
		for _, f := range r.Fields {
			if c.occursRowMetaInType(id, f.Type) {
				return true
			}
		}
	case *spec.TTuple:
		for _, e := range x.Elems {
			if c.occursRowMetaInType(id, e) {
				return true
			}
		}
	case *spec.TSeq:
		return c.occursRowMetaInType(id, x.Elem)
	case *spec.TOption:
		return c.occursRowMetaInType(id, x.Elem)
	case *spec.TResult:
		return c.occursRowMetaInType(id, x.Ok) || c.occursRowMetaInType(id, x.Err)
	case *spec.TFn:
		for _, p := range x.Params {
			if c.occursRowMetaInType(id, p) {
				return true
			}
		}
		return c.occursRowMetaInType(id, x.Ret)
	case *spec.TLabeled:
		return c.occursRowMetaInType(id, x.Inner)
	}
	return false
}

func (c *checker) recordLacks(tailName string, tailID int, field string, k *staticEnv) bool {
	if tailID > 0 && c.rowMetaLack[tailID][field] {
		return true
	}
	if tailName != "" {
		if c.rowLacks[tailName][field] {
			return true
		}
		if k != nil && k.lacks[tailName][field] {
			return true
		}
	}
	return false
}

func (c *checker) addRowMetaLacks(tailID int, field string) {
	if c.rowMetaLack[tailID] == nil {
		c.rowMetaLack[tailID] = map[string]bool{}
	}
	c.rowMetaLack[tailID][field] = true
}

// unify performs first-order structural unification with occurs checks,
// row unification (lacks + single open tail + cycle rejection), and effect unification.
func (c *checker) unify(a, b spec.Type, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	a = c.resolveType(a, k)
	b = c.resolveType(b, k)
	if a == nil || b == nil {
		return nil
	}
	if spec.EqualType(a, b) {
		return nil
	}

	if ma, ok := a.(*spec.TMeta); ok {
		return c.solveMeta(ma, b, k, span)
	}
	if mb, ok := b.(*spec.TMeta); ok {
		return c.solveMeta(mb, a, k, span)
	}

	switch x := a.(type) {
	case *spec.TVar:
		if y, ok := b.(*spec.TVar); ok && x.Name == y.Name {
			return nil
		}
		return spec.NewDiag(spec.ErrType, span, "type mismatch: cannot unify rigid type %s with %s", a, b).
			WithExpectedInferred(b.String(), a.String())

	case *spec.TPrim:
		if y, ok := b.(*spec.TPrim); ok && x.Kind == y.Kind && x.Alphabet == y.Alphabet {
			return nil
		}
		return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b).
			WithExpectedInferred(b.String(), a.String())

	case *spec.TQuantity:
		y, ok := b.(*spec.TQuantity)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		if d := c.unifyDim(x.Dim, y.Dim, span); d != nil {
			return d
		}
		if d := c.unifyNat(x.Low, y.Low, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.High, y.High, k, facts, span)

	case *spec.TFin:
		y, ok := b.(*spec.TFin)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		return c.unifyNat(x.N, y.N, k, facts, span)

	case *spec.TSeq:
		y, ok := b.(*spec.TSeq)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		if d := c.unify(x.Elem, y.Elem, k, facts, span); d != nil {
			return d
		}
		if d := c.unifyNat(x.Low, y.Low, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.High, y.High, k, facts, span)

	case *spec.TBytes:
		y, ok := b.(*spec.TBytes)
		if !ok || x.Kind != y.Kind {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		if d := c.unifyNat(x.Low, y.Low, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.High, y.High, k, facts, span)

	case *spec.TTuple:
		y, ok := b.(*spec.TTuple)
		if !ok || len(x.Elems) != len(y.Elems) {
			return spec.NewDiag(spec.ErrType, span, "tuple type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		for i := range x.Elems {
			if d := c.unify(x.Elems[i], y.Elems[i], k, facts, span); d != nil {
				return d
			}
		}
		return nil

	case *spec.TRecord:
		y, ok := b.(*spec.TRecord)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "record type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		return c.unifyRecord(x, y, k, facts, span)

	case *spec.TOption:
		y, ok := b.(*spec.TOption)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		return c.unify(x.Elem, y.Elem, k, facts, span)

	case *spec.TResult:
		y, ok := b.(*spec.TResult)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		if d := c.unify(x.Ok, y.Ok, k, facts, span); d != nil {
			return d
		}
		return c.unify(x.Err, y.Err, k, facts, span)

	case *spec.TNominal:
		y, ok := b.(*spec.TNominal)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: nominal %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		if x.ID != y.ID {
			return spec.NewDiag(
				spec.ErrType,
				span,
				"distinct nominal types: %s and %s are incompatible",
				x.ID, y.ID,
			).WithExpectedInferred(y.String(), x.String())
		}
		if len(x.Args) != len(y.Args) {
			return spec.NewDiag(spec.ErrType, span, "nominal type argument count mismatch: %s vs %s", a, b)
		}
		for i := range x.Args {
			if d := c.unifyStaticVal(x.Args[i], y.Args[i], k, facts, span); d != nil {
				return d
			}
		}
		return nil

	case *spec.TFn:
		y, ok := b.(*spec.TFn)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "function type mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		if x.Once != y.Once {
			return spec.NewDiag(spec.ErrUse, span, "closure use discipline mismatch: %s vs %s", a, b).
				WithExpectedInferred(b.String(), a.String())
		}
		if len(x.Params) != len(y.Params) {
			return spec.NewDiag(spec.ErrType, span, "function arity mismatch: %s vs %s", a, b)
		}
		for i := range x.Params {
			if d := c.unify(x.Params[i], y.Params[i], k, facts, span); d != nil {
				return d
			}
		}
		if d := c.unify(x.Ret, y.Ret, k, facts, span); d != nil {
			return d
		}
		return c.unifyEffectRow(x.Effects, y.Effects, span)

	case *spec.TExists:
		y, ok := b.(*spec.TExists)
		if !ok || !x.Binder.Kind.Equal(y.Binder.Kind) {
			return spec.NewDiag(spec.ErrType, span, "existential type mismatch: %s vs %s", a, b)
		}
		if len(x.Where) != len(y.Where) {
			return spec.NewDiag(spec.ErrType, span, "existential constraint count mismatch: %s vs %s", a, b)
		}
		c.skolemDepth++
		defer func() { c.skolemDepth-- }()
		sk := c.freshSkolem(x.Binder.Name)
		c.registerSkolem(sk, c.skolemDepth)
		kSk := newStaticEnv(nil)
		if k != nil {
			kSk = k.clone()
		}
		kSk.skolems[sk] = x.Binder.Kind
		kSk.addBinder(spec.Binder{Name: sk, Kind: x.Binder.Kind, Span: span})
		subX := newSubstMap()
		subY := newSubstMap()
		sv := makeRigidStaticVal(sk, x.Binder.Kind)
		subX.bind(x.Binder.Name, sv)
		subY.bind(y.Binder.Name, sv)
		for i := range x.Where {
			px := subX.applyPredicate(x.Where[i])
			py := subY.applyPredicate(y.Where[i])
			if d := c.unifyPredicate(px, py, kSk, facts, span); d != nil {
				return d
			}
		}
		return c.unify(subX.applyType(x.Body), subY.applyType(y.Body), kSk, facts, span)

	case *spec.TLabeled:
		y, ok := b.(*spec.TLabeled)
		if !ok {
			if x.Label.Kind == spec.LabelPublic {
				return c.unify(x.Inner, b, k, facts, span)
			}
			return spec.NewDiag(spec.ErrFlow, span, "label mismatch: %s vs %s", a, b)
		}
		if d := c.unifyLabel(x.Label, y.Label, span); d != nil {
			return d
		}
		return c.unify(x.Inner, y.Inner, k, facts, span)

	case *spec.TIndex:
		y, ok := b.(*spec.TIndex)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unify(x.Key, y.Key, k, facts, span); d != nil {
			return d
		}
		if d := c.unify(x.Value, y.Value, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.Cap, y.Cap, k, facts, span)

	case *spec.TSet:
		y, ok := b.(*spec.TSet)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unify(x.Key, y.Key, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.Cap, y.Cap, k, facts, span)

	case *spec.TTree:
		y, ok := b.(*spec.TTree)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unify(x.Elem, y.Elem, k, facts, span); d != nil {
			return d
		}
		if d := c.unifyNat(x.Depth, y.Depth, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.Nodes, y.Nodes, k, facts, span)

	case *spec.TTicket:
		y, ok := b.(*spec.TTicket)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Mesh, y.Mesh, span); d != nil {
			return d
		}
		if (x.ID != "" && y.ID != "" && x.ID != y.ID) ||
			(x.From != "" && y.From != "" && x.From != y.From) ||
			(x.To != "" && y.To != "" && x.To != y.To) {
			return spec.NewDiag(spec.ErrScope, span, "ticket identity mismatch: %s vs %s", x, y)
		}
		return c.unify(x.Payload, y.Payload, k, facts, span)

	case *spec.TRound:
		y, ok := b.(*spec.TRound)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Mesh, y.Mesh, span); d != nil {
			return d
		}
		if (x.ID != "" && y.ID != "" && x.ID != y.ID) ||
			(x.From != "" && y.From != "" && x.From != y.From) ||
			(x.Pool != "" && y.Pool != "" && x.Pool != y.Pool) {
			return spec.NewDiag(spec.ErrScope, span, "round identity mismatch: %s vs %s", x, y)
		}
		if d := c.unifyNat(x.N, y.N, k, facts, span); d != nil {
			return d
		}
		return c.unify(x.Payload, y.Payload, k, facts, span)

	case *spec.TReply:
		y, ok := b.(*spec.TReply)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Mesh, y.Mesh, span); d != nil {
			return d
		}
		if (x.ID != "" && y.ID != "" && x.ID != y.ID) ||
			(x.From != "" && y.From != "" && x.From != y.From) ||
			(x.To != "" && y.To != "" && x.To != y.To) {
			return spec.NewDiag(spec.ErrScope, span, "reply identity mismatch: %s vs %s", x, y)
		}
		return c.unify(x.Payload, y.Payload, k, facts, span)

	case *spec.TInstant:
		y, ok := b.(*spec.TInstant)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Clock, y.Clock, span)

	case *spec.TRef:
		y, ok := b.(*spec.TRef)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Circuit, y.Circuit, span); d != nil {
			return d
		}
		if x.FrameID != "" && y.FrameID != "" && x.FrameID != y.FrameID {
			return spec.NewDiag(spec.ErrScope, span, "receipt identity mismatch: %s vs %s", x, y)
		}
		if x.Sender != "" && y.Sender != "" && x.Sender != y.Sender {
			return spec.NewDiag(spec.ErrScope, span, "receipt sender mismatch: %s vs %s", x, y)
		}
		if x.Kind != "" && y.Kind != "" && x.Kind != y.Kind {
			return spec.NewDiag(spec.ErrProtocol, span, "receipt act kind mismatch: %s vs %s", x, y)
		}
		if d := c.unifyNat(x.Low, y.Low, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.High, y.High, k, facts, span)

	case *spec.TAnswer:
		y, ok := b.(*spec.TAnswer)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Circuit, y.Circuit, span); d != nil {
			return d
		}
		if (x.FrameID != "" && y.FrameID != "" && x.FrameID != y.FrameID) ||
			(x.Peer != "" && y.Peer != "" && x.Peer != y.Peer) {
			return spec.NewDiag(spec.ErrScope, span, "answer right identity mismatch: %s vs %s", x, y)
		}
		return nil

	case *spec.TTail:
		y, ok := b.(*spec.TTail)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Circuit, y.Circuit, span); d != nil {
			return d
		}
		if (x.Sender != "" && y.Sender != "" && x.Sender != y.Sender) ||
			(x.FrameID != "" && y.FrameID != "" && x.FrameID != y.FrameID) {
			return spec.NewDiag(spec.ErrScope, span, "tail identity mismatch: %s vs %s", x, y)
		}
		return c.unifyNat(x.AccLen, y.AccLen, k, facts, span)

	case *spec.TEndpoint:
		y, ok := b.(*spec.TEndpoint)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Circuit, y.Circuit, span); d != nil {
			return d
		}
		if x.Protocol != "" && y.Protocol != "" && x.Protocol != y.Protocol {
			return spec.NewDiag(spec.ErrProtocol, span, "protocol mismatch: %s vs %s", x.Protocol, y.Protocol)
		}
		if x.Role != "" && y.Role != "" && x.Role != y.Role {
			return spec.NewDiag(spec.ErrProtocol, span, "endpoint role mismatch: %s vs %s", x.Role, y.Role)
		}
		return c.unifyState(x.State, y.State, span)

	case *spec.TPermit:
		y, ok := b.(*spec.TPermit)
		if !ok || x.Kind != y.Kind {
			return spec.NewDiag(spec.ErrAuth, span, "permit mismatch: %s vs %s", a, b)
		}
		if x.Reusable != y.Reusable {
			return spec.NewDiag(spec.ErrAuth, span, "permit reusability mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Scope, y.Scope, span); d != nil {
			return d
		}
		return c.unifyLabel(x.Audience, y.Audience, span)

	case *spec.TWriter:
		y, ok := b.(*spec.TWriter)
		if !ok {
			return spec.NewDiag(spec.ErrAuth, span, "writer type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Scope, y.Scope, span)

	case *spec.TOwner:
		y, ok := b.(*spec.TOwner)
		if !ok {
			return spec.NewDiag(spec.ErrAuth, span, "owner type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Scope, y.Scope, span)

	case *spec.TStart:
		y, ok := b.(*spec.TStart)
		if !ok {
			return spec.NewDiag(spec.ErrAuth, span, "start gesture type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Scope, y.Scope, span)

	case *spec.TProposal:
		y, ok := b.(*spec.TProposal)
		if !ok {
			return spec.NewDiag(spec.ErrAuth, span, "proposal type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Scope, y.Scope, span)

	case *spec.THead:
		y, ok := b.(*spec.THead)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "head type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Scope, y.Scope, span)

	case *spec.TCredential:
		y, ok := b.(*spec.TCredential)
		if !ok {
			return spec.NewDiag(spec.ErrAuth, span, "credential type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Scope, y.Scope, span)

	case *spec.TReservation:
		y, ok := b.(*spec.TReservation)
		if !ok || x.Cap != y.Cap {
			return spec.NewDiag(spec.ErrScope, span, "reservation mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.PlanID, y.PlanID, span)

	case *spec.TSnapshot:
		y, ok := b.(*spec.TSnapshot)
		if !ok || x.Rev != y.Rev {
			return spec.NewDiag(spec.ErrScope, span, "snapshot mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Scope, y.Scope, span); d != nil {
			return d
		}
		return c.unify(x.Elem, y.Elem, k, facts, span)

	case *spec.TPatch:
		y, ok := b.(*spec.TPatch)
		if !ok || x.From != y.From || x.To != y.To {
			return spec.NewDiag(spec.ErrScope, span, "patch mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Scope, y.Scope, span); d != nil {
			return d
		}
		return c.unify(x.Elem, y.Elem, k, facts, span)

	case *spec.TEvent:
		y, ok := b.(*spec.TEvent)
		if !ok || x.ID != y.ID {
			return spec.NewDiag(spec.ErrScope, span, "event mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.Scope, y.Scope, span); d != nil {
			return d
		}
		return c.unify(x.Elem, y.Elem, k, facts, span)

	case *spec.TAudio:
		y, ok := b.(*spec.TAudio)
		if !ok || x.Kind != y.Kind {
			return spec.NewDiag(spec.ErrType, span, "audio type mismatch: %s vs %s", a, b)
		}
		if x.Kind == "PCM" {
			if d := c.unifyNat(x.Rate, y.Rate, k, facts, span); d != nil {
				return d
			}
			if d := c.unifyNat(x.Channels, y.Channels, k, facts, span); d != nil {
				return d
			}
			return c.unifyNat(x.Frames, y.Frames, k, facts, span)
		}
		return nil

	case *spec.TCodec:
		y, ok := b.(*spec.TCodec)
		if !ok || (x.DescID != "" && y.DescID != "" && x.DescID != y.DescID) {
			return spec.NewDiag(spec.ErrCodec, span, "codec mismatch: %s vs %s", a, b)
		}
		if d := c.unify(x.Elem, y.Elem, k, facts, span); d != nil {
			return d
		}
		if d := c.unify(x.Alphabet, y.Alphabet, k, facts, span); d != nil {
			return d
		}
		if d := c.unifyNat(x.Low, y.Low, k, facts, span); d != nil {
			return d
		}
		return c.unifyNat(x.High, y.High, k, facts, span)

	case *spec.TPreserved:
		y, ok := b.(*spec.TPreserved)
		if !ok || (x.DescID != "" && y.DescID != "" && x.DescID != y.DescID) {
			return spec.NewDiag(spec.ErrCodec, span, "preserved spelling mismatch: %s vs %s", a, b)
		}
		return c.unify(x.Elem, y.Elem, k, facts, span)

	case *spec.TTally:
		y, ok := b.(*spec.TTally)
		if !ok {
			return spec.NewDiag(spec.ErrType, span, "type mismatch: %s vs %s", a, b)
		}
		if d := c.unifyScope(x.RoundID, y.RoundID, span); d != nil {
			return d
		}
		return c.unifyNat(x.N, y.N, k, facts, span)

	case *spec.TActor:
		y, ok := b.(*spec.TActor)
		if !ok || x.Role != y.Role || x.Mode != y.Mode {
			return spec.NewDiag(spec.ErrRole, span, "actor type mismatch: %s vs %s", a, b)
		}
		return c.unifyScope(x.Mesh, y.Mesh, span)
	}

	return spec.NewDiag(spec.ErrType, span, "type mismatch: cannot unify %s with %s", a, b).
		WithExpectedInferred(b.String(), a.String())
}

func (c *checker) solveMeta(m *spec.TMeta, other spec.Type, k *staticEnv, span spec.Span) *spec.Diag {
	other = c.resolveType(other, k)
	if other == nil {
		return nil
	}
	if om, ok := other.(*spec.TMeta); ok && om.ID == m.ID {
		return nil
	}
	if occursMeta(m.ID, other) {
		return spec.NewDiag(spec.ErrType, span, "infinite recursive type in occurs check: ?%d = %s", m.ID, other)
	}
	mLvl := c.metaLevel(m.ID)
	if d := c.checkTypeSkolemEscape(mLvl, other, span); d != nil {
		return d
	}
	if m.Kind.Tag == spec.KindData {
		if _, isMeta := other.(*spec.TMeta); !isMeta && !c.typeSatisfiesPredicate(other, spec.PredData) {
			return spec.NewDiag(spec.ErrKind, span, "type %s does not satisfy Data kind", other)
		}
	}
	c.lowerEmbeddedMetaLevels(other, mLvl)
	m.Solution = other
	return nil
}

func (c *checker) checkTypeSkolemEscape(maxLvl int, t spec.Type, span spec.Span) *spec.Diag {
	if t == nil {
		return nil
	}
	for sk, skLvl := range c.skolemLevels {
		if skLvl > maxLvl && containsStaticName(t, sk) {
			return spec.NewDiag(spec.ErrEscape, span, "existential skolem %q escapes scope into %s", sk, t)
		}
	}
	return nil
}

func (c *checker) checkNamedSkolemEscape(maxLvl int, check func(sk string) bool, val string, span spec.Span) *spec.Diag {
	for sk, skLvl := range c.skolemLevels {
		if skLvl > maxLvl && check(sk) {
			return spec.NewDiag(spec.ErrEscape, span, "existential skolem %q escapes scope into %s", sk, val)
		}
	}
	return nil
}

func (c *checker) lowerEmbeddedMetaLevels(t spec.Type, maxLvl int) {
	if t == nil {
		return
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TMeta:
		c.lowerMetaLevel(x.ID, maxLvl)
	case *spec.TQuantity:
		c.lowerNatMetas(x.Low, maxLvl)
		c.lowerNatMetas(x.High, maxLvl)
		if isMetaName(x.Dim.Var) {
			c.lowerNamedMetaLevel(x.Dim.Var, maxLvl)
		}
	case *spec.TFin:
		c.lowerNatMetas(x.N, maxLvl)
	case *spec.TSeq:
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
		c.lowerNatMetas(x.Low, maxLvl)
		c.lowerNatMetas(x.High, maxLvl)
	case *spec.TBytes:
		c.lowerNatMetas(x.Low, maxLvl)
		c.lowerNatMetas(x.High, maxLvl)
	case *spec.TTuple:
		for _, e := range x.Elems {
			c.lowerEmbeddedMetaLevels(e, maxLvl)
		}
	case *spec.TRecord:
		if x.TailID > 0 {
			c.lowerRowMetaLevel(x.TailID, maxLvl)
		}
		if isMetaName(x.Tail) {
			c.lowerNamedMetaLevel(x.Tail, maxLvl)
		}
		for _, f := range x.Fields {
			c.lowerEmbeddedMetaLevels(f.Type, maxLvl)
		}
	case *spec.TOption:
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
	case *spec.TResult:
		c.lowerEmbeddedMetaLevels(x.Ok, maxLvl)
		c.lowerEmbeddedMetaLevels(x.Err, maxLvl)
	case *spec.TNominal:
		for _, a := range x.Args {
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				c.lowerEmbeddedMetaLevels(a.Type, maxLvl)
			case spec.KindNat:
				c.lowerNatMetas(a.Nat, maxLvl)
			case spec.KindDim:
				if isMetaName(a.Dim.Var) {
					c.lowerNamedMetaLevel(a.Dim.Var, maxLvl)
				}
			case spec.KindRow:
				c.lowerEmbeddedMetaLevels(a.Row, maxLvl)
			case spec.KindEffects:
				if isMetaName(a.Effects.Tail) {
					c.lowerNamedMetaLevel(a.Effects.Tail, maxLvl)
				}
			case spec.KindLabel:
				if a.Label.Kind == spec.LabelVar && isMetaName(a.Label.Var) {
					c.lowerNamedMetaLevel(a.Label.Var, maxLvl)
				}
			case spec.KindScope:
				if isMetaName(string(a.Scope)) {
					c.lowerNamedMetaLevel(string(a.Scope), maxLvl)
				}
			case spec.KindState:
				if isMetaName(a.State) {
					c.lowerNamedMetaLevel(a.State, maxLvl)
				}
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			c.lowerEmbeddedMetaLevels(p, maxLvl)
		}
		c.lowerEmbeddedMetaLevels(x.Ret, maxLvl)
		if isMetaName(x.Effects.Tail) {
			c.lowerNamedMetaLevel(x.Effects.Tail, maxLvl)
		}
		if x.Control.CaptureLabel.Kind == spec.LabelVar && isMetaName(x.Control.CaptureLabel.Var) {
			c.lowerNamedMetaLevel(x.Control.CaptureLabel.Var, maxLvl)
		}
		if x.Control.RequiredSink.Kind == spec.LabelVar && isMetaName(x.Control.RequiredSink.Var) {
			c.lowerNamedMetaLevel(x.Control.RequiredSink.Var, maxLvl)
		}
	case *spec.TExists:
		for _, w := range x.Where {
			if w.TypeArg != nil {
				c.lowerEmbeddedMetaLevels(w.TypeArg, maxLvl)
			}
			if w.Constraint != nil {
				c.lowerConstraintMetas(*w.Constraint, maxLvl)
			}
		}
		c.lowerEmbeddedMetaLevels(x.Body, maxLvl)
	case *spec.TLabeled:
		if x.Label.Kind == spec.LabelVar && isMetaName(x.Label.Var) {
			c.lowerNamedMetaLevel(x.Label.Var, maxLvl)
		}
		c.lowerEmbeddedMetaLevels(x.Inner, maxLvl)
	case *spec.TIndex:
		c.lowerEmbeddedMetaLevels(x.Key, maxLvl)
		c.lowerEmbeddedMetaLevels(x.Value, maxLvl)
		c.lowerNatMetas(x.Cap, maxLvl)
	case *spec.TSet:
		c.lowerEmbeddedMetaLevels(x.Key, maxLvl)
		c.lowerNatMetas(x.Cap, maxLvl)
	case *spec.TTree:
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
		c.lowerNatMetas(x.Depth, maxLvl)
		c.lowerNatMetas(x.Nodes, maxLvl)
	case *spec.TRef:
		if isMetaName(string(x.Circuit)) {
			c.lowerNamedMetaLevel(string(x.Circuit), maxLvl)
		}
		c.lowerNatMetas(x.Low, maxLvl)
		c.lowerNatMetas(x.High, maxLvl)
	case *spec.TTail:
		if isMetaName(string(x.Circuit)) {
			c.lowerNamedMetaLevel(string(x.Circuit), maxLvl)
		}
		c.lowerNatMetas(x.AccLen, maxLvl)
	case *spec.TEndpoint:
		if isMetaName(string(x.Circuit)) {
			c.lowerNamedMetaLevel(string(x.Circuit), maxLvl)
		}
		if isMetaName(x.State) {
			c.lowerNamedMetaLevel(x.State, maxLvl)
		}
	case *spec.TTicket:
		if isMetaName(string(x.Mesh)) {
			c.lowerNamedMetaLevel(string(x.Mesh), maxLvl)
		}
		c.lowerEmbeddedMetaLevels(x.Payload, maxLvl)
	case *spec.TRound:
		if isMetaName(string(x.Mesh)) {
			c.lowerNamedMetaLevel(string(x.Mesh), maxLvl)
		}
		c.lowerNatMetas(x.N, maxLvl)
		c.lowerEmbeddedMetaLevels(x.Payload, maxLvl)
	case *spec.TReply:
		if isMetaName(string(x.Mesh)) {
			c.lowerNamedMetaLevel(string(x.Mesh), maxLvl)
		}
		c.lowerEmbeddedMetaLevels(x.Payload, maxLvl)
	case *spec.TSnapshot:
		if isMetaName(string(x.Scope)) {
			c.lowerNamedMetaLevel(string(x.Scope), maxLvl)
		}
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
	case *spec.TPatch:
		if isMetaName(string(x.Scope)) {
			c.lowerNamedMetaLevel(string(x.Scope), maxLvl)
		}
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
	case *spec.TEvent:
		if isMetaName(string(x.Scope)) {
			c.lowerNamedMetaLevel(string(x.Scope), maxLvl)
		}
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
	case *spec.TAudio:
		c.lowerNatMetas(x.Rate, maxLvl)
		c.lowerNatMetas(x.Channels, maxLvl)
		c.lowerNatMetas(x.Frames, maxLvl)
	case *spec.TCodec:
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
		c.lowerEmbeddedMetaLevels(x.Alphabet, maxLvl)
		c.lowerNatMetas(x.Low, maxLvl)
		c.lowerNatMetas(x.High, maxLvl)
	case *spec.TPreserved:
		c.lowerEmbeddedMetaLevels(x.Elem, maxLvl)
	}
}

func (c *checker) lowerNatMetas(n spec.NatExpr, maxLvl int) {
	for _, t := range n.Terms {
		if isMetaName(t.Var) {
			c.lowerNamedMetaLevel(t.Var, maxLvl)
		}
	}
}

func (c *checker) lowerConstraintMetas(con spec.Constraint, maxLvl int) {
	c.lowerNatMetas(con.Left, maxLvl)
	c.lowerNatMetas(con.Right, maxLvl)
	for _, ch := range con.Children {
		c.lowerConstraintMetas(ch, maxLvl)
	}
}

func (c *checker) resolvePredicate(p spec.Predicate, k *staticEnv) spec.Predicate {
	out := p
	if p.TypeArg != nil {
		out.TypeArg = c.resolveType(p.TypeArg, k)
	}
	if p.Constraint != nil {
		rc := c.resolveConstraint(*p.Constraint, k)
		out.Constraint = &rc
	}
	return out
}

func (c *checker) resolveConstraint(con spec.Constraint, k *staticEnv) spec.Constraint {
	out := con
	switch con.Tag {
	case spec.ConLeq, spec.ConEq, spec.ConNeq:
		out.Left = c.resolveNat(con.Left, k)
		out.Right = c.resolveNat(con.Right, k)
	case spec.ConMod:
		out.Left = c.resolveNat(con.Left, k)
	case spec.ConAnd, spec.ConOr, spec.ConNot:
		out.Children = make([]spec.Constraint, len(con.Children))
		for i, ch := range con.Children {
			out.Children[i] = c.resolveConstraint(ch, k)
		}
	}
	return out
}

func (c *checker) unifyPredicate(px, py spec.Predicate, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	if px.Kind != py.Kind || px.Field != py.Field || (px.Constraint == nil) != (py.Constraint == nil) {
		return spec.NewDiag(spec.ErrType, span, "existential predicate mismatch")
	}
	if px.RowVar != "" || py.RowVar != "" {
		if d := c.unifyRecord(&spec.TRecord{Tail: px.RowVar}, &spec.TRecord{Tail: py.RowVar}, k, facts, span); d != nil {
			return d
		}
	}
	if px.TypeArg != nil || py.TypeArg != nil {
		if d := c.unify(px.TypeArg, py.TypeArg, k, facts, span); d != nil {
			return d
		}
	}
	if px.Constraint != nil {
		return c.unifyConstraint(*px.Constraint, *py.Constraint, k, facts, span)
	}
	return nil
}

func (c *checker) unifyConstraint(a, b spec.Constraint, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	if a.Tag != b.Tag || a.Mod != b.Mod || a.Rem != b.Rem || len(a.Children) != len(b.Children) {
		return spec.NewDiag(spec.ErrBound, span, "existential constraint mismatch: %s vs %s", a, b)
	}
	if a.Tag == spec.ConLeq || a.Tag == spec.ConEq || a.Tag == spec.ConNeq || a.Tag == spec.ConMod {
		if d := c.unifyNat(a.Left, b.Left, k, facts, span); d != nil {
			return d
		}
		if a.Tag != spec.ConMod {
			if d := c.unifyNat(a.Right, b.Right, k, facts, span); d != nil {
				return d
			}
		}
	}
	for i := range a.Children {
		if d := c.unifyConstraint(a.Children[i], b.Children[i], k, facts, span); d != nil {
			return d
		}
	}
	return nil
}

// unifyRecord implements row unification with lacks constraints, single open tail,
// duplicate label rejection (T01-07), and recursive row occurs check (T02-06).
func (c *checker) unifyRecord(a, b *spec.TRecord, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	a = c.resolveRecord(a, k)
	b = c.resolveRecord(b, k)

	// Reject duplicate labels in either input.
	if _, dup := spec.SortRowFields(a.Fields); dup != "" {
		return spec.NewDiag(spec.ErrRow, span, "duplicate row label %q in %s", dup, a)
	}
	if _, dup := spec.SortRowFields(b.Fields); dup != "" {
		return spec.NewDiag(spec.ErrRow, span, "duplicate row label %q in %s", dup, b)
	}

	aMap := make(map[string]spec.Type, len(a.Fields))
	for _, f := range a.Fields {
		aMap[f.Name] = f.Type
	}
	bMap := make(map[string]spec.Type, len(b.Fields))
	for _, f := range b.Fields {
		bMap[f.Name] = f.Type
	}

	// Unify common fields and partition remainders.
	var onlyA, onlyB []spec.RowField
	for _, f := range a.Fields {
		if bt, ok := bMap[f.Name]; ok {
			if d := c.unify(f.Type, bt, k, facts, span); d != nil {
				return d
			}
		} else {
			onlyA = append(onlyA, f)
		}
	}
	for _, f := range b.Fields {
		if _, ok := aMap[f.Name]; !ok {
			onlyB = append(onlyB, f)
		}
	}

	// Check lacks constraints on tails against fields present in the same record.
	for _, f := range a.Fields {
		if a.TailID > 0 {
			c.addRowMetaLacks(a.TailID, f.Name)
		}
	}
	for _, f := range b.Fields {
		if b.TailID > 0 {
			c.addRowMetaLacks(b.TailID, f.Name)
		}
	}

	// Case 1: Both closed.
	if a.Tail == "" && a.TailID == 0 && b.Tail == "" && b.TailID == 0 {
		if len(onlyA) > 0 || len(onlyB) > 0 {
			return spec.NewDiag(
				spec.ErrRow,
				span,
				"record fields mismatch (no implicit width conversion): %s vs %s",
				a, b,
			).WithExpectedInferred(b.String(), a.String())
		}
		return nil
	}

	// Case 2: Same flexible tail or same rigid tail with non-empty remainder -> recursive row (T02-06)!
	if a.TailID > 0 && a.TailID == b.TailID {
		if len(onlyA) > 0 || len(onlyB) > 0 {
			return spec.NewDiag(spec.ErrRow, span, "recursive row occurs check failed: %s vs %s", a, b)
		}
		return nil
	}
	if a.Tail != "" && a.Tail == b.Tail {
		if len(onlyA) > 0 || len(onlyB) > 0 {
			return spec.NewDiag(spec.ErrRow, span, "recursive row occurs check failed for %s: %s vs %s", a.Tail, a, b)
		}
		return nil
	}

	// Case 3: Both flexible distinct tails.
	if a.TailID > 0 && b.TailID > 0 {
		for _, f := range onlyB {
			if c.recordLacks("", a.TailID, f.Name, k) {
				return spec.NewDiag(spec.ErrRow, span, "duplicate row label %q violates lacks constraint", f.Name)
			}
			if c.occursRowMetaInType(a.TailID, f.Type) {
				return spec.NewDiag(spec.ErrRow, span, "recursive row occurs check failed on field %q", f.Name)
			}
		}
		for _, f := range onlyA {
			if c.recordLacks("", b.TailID, f.Name, k) {
				return spec.NewDiag(spec.ErrRow, span, "duplicate row label %q violates lacks constraint", f.Name)
			}
			if c.occursRowMetaInType(b.TailID, f.Type) {
				return spec.NewDiag(spec.ErrRow, span, "recursive row occurs check failed on field %q", f.Name)
			}
		}
		shared := c.freshRowMeta()
		minLvl := c.rowMetaLevel(a.TailID)
		if bLvl := c.rowMetaLevel(b.TailID); bLvl < minLvl {
			minLvl = bLvl
		}
		c.lowerRowMetaLevel(shared, minLvl)
		for lbl := range c.rowMetaLack[a.TailID] {
			c.addRowMetaLacks(shared, lbl)
		}
		for lbl := range c.rowMetaLack[b.TailID] {
			c.addRowMetaLacks(shared, lbl)
		}
		for _, f := range onlyA {
			c.addRowMetaLacks(shared, f.Name)
		}
		for _, f := range onlyB {
			c.addRowMetaLacks(shared, f.Name)
		}
		solA := &spec.TRecord{Fields: onlyB, TailID: shared}
		solB := &spec.TRecord{Fields: onlyA, TailID: shared}
		if d := c.checkTypeSkolemEscape(c.rowMetaLevel(a.TailID), solA, span); d != nil {
			return d
		}
		if d := c.checkTypeSkolemEscape(c.rowMetaLevel(b.TailID), solB, span); d != nil {
			return d
		}
		c.lowerEmbeddedMetaLevels(solA, c.rowMetaLevel(a.TailID))
		c.lowerEmbeddedMetaLevels(solB, c.rowMetaLevel(b.TailID))
		c.rowMetaSol[a.TailID] = solA
		c.rowMetaSol[b.TailID] = solB
		return nil
	}

	// Case 4: a has flexible tail, b does not.
	if a.TailID > 0 {
		if len(onlyA) > 0 {
			return spec.NewDiag(spec.ErrRow, span, "record %s lacks required field %q", b, onlyA[0].Name)
		}
		for _, f := range onlyB {
			if c.recordLacks("", a.TailID, f.Name, k) {
				return spec.NewDiag(spec.ErrRow, span, "duplicate row label %q violates lacks constraint", f.Name)
			}
			if c.occursRowMetaInType(a.TailID, f.Type) {
				return spec.NewDiag(spec.ErrRow, span, "recursive row occurs check failed on field %q", f.Name)
			}
		}
		solA := &spec.TRecord{Fields: onlyB, Tail: b.Tail}
		if d := c.checkTypeSkolemEscape(c.rowMetaLevel(a.TailID), solA, span); d != nil {
			return d
		}
		c.lowerEmbeddedMetaLevels(solA, c.rowMetaLevel(a.TailID))
		c.rowMetaSol[a.TailID] = solA
		return nil
	}

	// Case 5: b has flexible tail, a does not.
	if b.TailID > 0 {
		if len(onlyB) > 0 {
			return spec.NewDiag(spec.ErrRow, span, "record %s lacks required field %q", a, onlyB[0].Name)
		}
		for _, f := range onlyA {
			if c.recordLacks("", b.TailID, f.Name, k) {
				return spec.NewDiag(spec.ErrRow, span, "duplicate row label %q violates lacks constraint", f.Name)
			}
			if c.occursRowMetaInType(b.TailID, f.Type) {
				return spec.NewDiag(spec.ErrRow, span, "recursive row occurs check failed on field %q", f.Name)
			}
		}
		solB := &spec.TRecord{Fields: onlyA, Tail: a.Tail}
		if d := c.checkTypeSkolemEscape(c.rowMetaLevel(b.TailID), solB, span); d != nil {
			return d
		}
		c.lowerEmbeddedMetaLevels(solB, c.rowMetaLevel(b.TailID))
		c.rowMetaSol[b.TailID] = solB
		return nil
	}

	// Case 6: Rigid tails only, different tails or mismatched fields.
	return spec.NewDiag(spec.ErrRow, span, "cannot unify incompatible rigid rows %s and %s", a, b)
}

func (c *checker) unifyDim(a, b spec.Dim, span spec.Span) *spec.Diag {
	a = c.resolveDim(a)
	b = c.resolveDim(b)
	if a.Equal(b) {
		return nil
	}
	if isMetaName(a.Var) {
		if dimMentions(b, a.Var) {
			return spec.NewDiag(spec.ErrUnit, span, "cyclic dimension equation %s = %s", a, b)
		}
		lvl := c.namedMetaLevel(a.Var)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return dimMentions(b, sk) }, b.String(), span); d != nil {
			return d
		}
		if isMetaName(b.Var) {
			c.lowerNamedMetaLevel(b.Var, lvl)
		}
		c.dimMetaSol[a.Var] = b
		return nil
	}
	if isMetaName(b.Var) {
		if dimMentions(a, b.Var) {
			return spec.NewDiag(spec.ErrUnit, span, "cyclic dimension equation %s = %s", b, a)
		}
		lvl := c.namedMetaLevel(b.Var)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return dimMentions(a, sk) }, a.String(), span); d != nil {
			return d
		}
		c.dimMetaSol[b.Var] = a
		return nil
	}
	return spec.NewDiag(
		spec.ErrUnit,
		span,
		"dimension mismatch: %s is incompatible with %s",
		a, b,
	).WithExpectedInferred(b.String(), a.String())
}

func (c *checker) unifyNat(a, b spec.NatExpr, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	a = c.resolveNat(a, k)
	b = c.resolveNat(b, k)
	if a.Equal(b) {
		return nil
	}
	// Single-meta solve: ?n = expr.
	if mv, ok := singleNatMeta(a); ok {
		if natMentions(b, mv) {
			return spec.NewDiag(spec.ErrBound, span, "cyclic Nat equation %s == %s", a, b)
		}
		lvl := c.namedMetaLevel(mv)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return natMentions(b, sk) }, b.String(), span); d != nil {
			return d
		}
		c.lowerNatMetas(b, lvl)
		c.natMetaSol[mv] = b
		return nil
	}
	if mv, ok := singleNatMeta(b); ok {
		if natMentions(a, mv) {
			return spec.NewDiag(spec.ErrBound, span, "cyclic Nat equation %s == %s", a, b)
		}
		lvl := c.namedMetaLevel(mv)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return natMentions(a, sk) }, a.String(), span); d != nil {
			return d
		}
		c.lowerNatMetas(a, lvl)
		c.natMetaSol[mv] = a
		return nil
	}
	// Try to prove a == b from current path facts via Bounds prover.
	if _, proved, diag := c.proveConstraint(facts, spec.CEq(a, b), span); proved {
		return nil
	} else if diag != nil {
		return diag
	}
	return spec.NewDiag(spec.ErrBound, span, "cannot prove index equality %s == %s", a, b).
		WithConstraint(spec.CEq(a, b).String())
}

func singleNatMeta(n spec.NatExpr) (string, bool) {
	if len(n.Terms) == 1 && isMetaName(n.Terms[0].Var) &&
		n.Terms[0].Coeff.Cmp(big.NewInt(1)) == 0 &&
		(n.Const == nil || n.Const.Sign() == 0) {
		return n.Terms[0].Var, true
	}
	return "", false
}

func (c *checker) unifyLabel(a, b spec.Label, span spec.Span) *spec.Diag {
	a = c.resolveLabel(a)
	b = c.resolveLabel(b)
	if a.Equal(b) {
		return nil
	}
	if a.Kind == spec.LabelVar && isMetaName(a.Var) {
		lvl := c.namedMetaLevel(a.Var)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return labelMentions(b, sk) }, b.String(), span); d != nil {
			return d
		}
		if b.Kind == spec.LabelVar && isMetaName(b.Var) {
			c.lowerNamedMetaLevel(b.Var, lvl)
		}
		c.lblMetaSol[a.Var] = b
		return nil
	}
	if b.Kind == spec.LabelVar && isMetaName(b.Var) {
		lvl := c.namedMetaLevel(b.Var)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return labelMentions(a, sk) }, a.String(), span); d != nil {
			return d
		}
		c.lblMetaSol[b.Var] = a
		return nil
	}
	return spec.NewDiag(spec.ErrFlow, span, "label mismatch: %s vs %s", a, b)
}

func (c *checker) unifyScope(a, b spec.ScopeID, span spec.Span) *spec.Diag {
	a = c.resolveScope(a)
	b = c.resolveScope(b)
	if a == b || a == "" || b == "" {
		return nil
	}
	if isMetaName(string(a)) {
		lvl := c.namedMetaLevel(string(a))
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return string(b) == sk }, string(b), span); d != nil {
			return d
		}
		if isMetaName(string(b)) {
			c.lowerNamedMetaLevel(string(b), lvl)
		}
		c.scpMetaSol[string(a)] = b
		return nil
	}
	if isMetaName(string(b)) {
		lvl := c.namedMetaLevel(string(b))
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return string(a) == sk }, string(a), span); d != nil {
			return d
		}
		c.scpMetaSol[string(b)] = a
		return nil
	}
	return spec.NewDiag(spec.ErrScope, span, "scope identity mismatch: %s vs %s", a, b)
}

func (c *checker) unifyState(a, b string, span spec.Span) *spec.Diag {
	a = c.resolveState(a)
	b = c.resolveState(b)
	if a == b || a == "" || b == "" {
		return nil
	}
	if isMetaName(a) {
		lvl := c.namedMetaLevel(a)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return b == sk }, b, span); d != nil {
			return d
		}
		if isMetaName(b) {
			c.lowerNamedMetaLevel(b, lvl)
		}
		c.stMetaSol[a] = b
		return nil
	}
	if isMetaName(b) {
		lvl := c.namedMetaLevel(b)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return a == sk }, a, span); d != nil {
			return d
		}
		c.stMetaSol[b] = a
		return nil
	}
	return spec.NewDiag(spec.ErrProtocol, span, "protocol state mismatch: %s vs %s", a, b)
}

func (c *checker) unifyEffectRow(a, b spec.EffectRow, span spec.Span) *spec.Diag {
	a = c.resolveEffectRowVal(a)
	b = c.resolveEffectRowVal(b)
	if a.Equal(b) {
		return nil
	}
	// If either side is a pure single effect meta {.. ?e}, solve directly.
	if len(a.Items) == 0 && isMetaName(a.Tail) {
		if effMentions(b, a.Tail) {
			return spec.NewDiag(spec.ErrEffect, span, "cyclic effect row %s = %s", a, b)
		}
		lvl := c.namedMetaLevel(a.Tail)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return effMentions(b, sk) }, b.String(), span); d != nil {
			return d
		}
		if isMetaName(b.Tail) {
			c.lowerNamedMetaLevel(b.Tail, lvl)
		}
		c.effMetaSol[a.Tail] = b
		return nil
	}
	if len(b.Items) == 0 && isMetaName(b.Tail) {
		if effMentions(a, b.Tail) {
			return spec.NewDiag(spec.ErrEffect, span, "cyclic effect row %s = %s", b, a)
		}
		lvl := c.namedMetaLevel(b.Tail)
		if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return effMentions(a, sk) }, a.String(), span); d != nil {
			return d
		}
		if isMetaName(a.Tail) {
			c.lowerNamedMetaLevel(a.Tail, lvl)
		}
		c.effMetaSol[b.Tail] = a
		return nil
	}
	// Compute items in a \ b and b \ a.
	var onlyA, onlyB []spec.Effect
	for _, e := range a.Items {
		if !b.Contains(e) {
			onlyA = append(onlyA, e)
		}
	}
	for _, e := range b.Items {
		if !a.Contains(e) {
			onlyB = append(onlyB, e)
		}
	}
	if isMetaName(a.Tail) && isMetaName(b.Tail) {
		if a.Tail == b.Tail {
			if len(onlyA) == 0 && len(onlyB) == 0 {
				return nil
			}
			return spec.NewDiag(spec.ErrEffect, span, "effect row mismatch: %s vs %s", a, b)
		}
		fresh := c.freshEffMeta()
		minLvl := c.namedMetaLevel(a.Tail)
		if bLvl := c.namedMetaLevel(b.Tail); bLvl < minLvl {
			minLvl = bLvl
		}
		c.lowerNamedMetaLevel(fresh, minLvl)
		solA := spec.NewEffectRow(onlyB, fresh)
		solB := spec.NewEffectRow(onlyA, fresh)
		if d := c.checkNamedSkolemEscape(c.namedMetaLevel(a.Tail), func(sk string) bool { return effMentions(solA, sk) }, solA.String(), span); d != nil {
			return d
		}
		if d := c.checkNamedSkolemEscape(c.namedMetaLevel(b.Tail), func(sk string) bool { return effMentions(solB, sk) }, solB.String(), span); d != nil {
			return d
		}
		c.effMetaSol[a.Tail] = solA
		c.effMetaSol[b.Tail] = solB
		return nil
	}
	if isMetaName(a.Tail) && len(onlyA) == 0 {
		solA := spec.NewEffectRow(onlyB, b.Tail)
		if d := c.checkNamedSkolemEscape(c.namedMetaLevel(a.Tail), func(sk string) bool { return effMentions(solA, sk) }, solA.String(), span); d != nil {
			return d
		}
		c.effMetaSol[a.Tail] = solA
		return nil
	}
	if isMetaName(b.Tail) && len(onlyB) == 0 {
		solB := spec.NewEffectRow(onlyA, a.Tail)
		if d := c.checkNamedSkolemEscape(c.namedMetaLevel(b.Tail), func(sk string) bool { return effMentions(solB, sk) }, solB.String(), span); d != nil {
			return d
		}
		c.effMetaSol[b.Tail] = solB
		return nil
	}
	return spec.NewDiag(spec.ErrEffect, span, "effect row mismatch: %s vs %s", a, b).
		WithExpectedInferred(b.String(), a.String())
}

// subEffectRow checks that actual effects are admitted by allowed (with meta solving).
func (c *checker) subEffectRow(actual, allowed spec.EffectRow, span spec.Span) *spec.Diag {
	actual = c.resolveEffectRowVal(actual)
	allowed = c.resolveEffectRowVal(allowed)
	if actual.SubrowOf(allowed) {
		return nil
	}
	if isMetaName(allowed.Tail) {
		var missing []spec.Effect
		for _, e := range actual.Items {
			if !allowed.Contains(e) {
				missing = append(missing, e)
			}
		}
		nextTail := actual.Tail
		if nextTail == "" {
			nextTail = c.freshEffMeta()
		}
		if len(missing) > 0 || actual.Tail != "" {
			sol := spec.NewEffectRow(missing, nextTail)
			lvl := c.namedMetaLevel(allowed.Tail)
			if d := c.checkNamedSkolemEscape(lvl, func(sk string) bool { return effMentions(sol, sk) }, sol.String(), span); d != nil {
				return d
			}
			if isMetaName(nextTail) {
				c.lowerNamedMetaLevel(nextTail, lvl)
			}
			c.effMetaSol[allowed.Tail] = sol
		}
		return nil
	}
	for _, e := range actual.Items {
		if !allowed.Contains(e) {
			return spec.NewDiag(
				spec.ErrEffect,
				span,
				"effect %s is not permitted by declared effect row %s",
				e, allowed,
			).WithExpectedInferred(allowed.String(), actual.String())
		}
	}
	return spec.NewDiag(
		spec.ErrEffect,
		span,
		"effect row %s is not contained in declared upper row %s",
		actual, allowed,
	).WithExpectedInferred(allowed.String(), actual.String())
}

func (c *checker) unifyStaticVal(a, b spec.StaticVal, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	if !a.Kind.Equal(b.Kind) {
		// Allow KindType and KindData to unify when values agree.
		if !((a.Kind.Tag == spec.KindType && b.Kind.Tag == spec.KindData) ||
			(a.Kind.Tag == spec.KindData && b.Kind.Tag == spec.KindType)) {
			return spec.NewDiag(spec.ErrKind, span, "static argument kind mismatch: %s vs %s", a.Kind, b.Kind)
		}
	}
	switch a.Kind.Tag {
	case spec.KindType, spec.KindData:
		return c.unify(a.Type, b.Type, k, facts, span)
	case spec.KindNat:
		return c.unifyNat(a.Nat, b.Nat, k, facts, span)
	case spec.KindDim:
		return c.unifyDim(a.Dim, b.Dim, span)
	case spec.KindRow:
		return c.unifyRecord(a.Row, b.Row, k, facts, span)
	case spec.KindEffects:
		return c.unifyEffectRow(a.Effects, b.Effects, span)
	case spec.KindLabel:
		return c.unifyLabel(a.Label, b.Label, span)
	case spec.KindScope:
		return c.unifyScope(a.Scope, b.Scope, span)
	case spec.KindState:
		return c.unifyState(a.State, b.State, span)
	}
	return nil
}

// proveConstraint queries deps.Bounds.Prove, checks constraint cap, records the
