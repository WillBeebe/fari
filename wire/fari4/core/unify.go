package core

import (
	"math/big"
	"sort"
	"sync"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// ufNode is one slot in the indexed union-find table for TMeta variables.
// Each node tracks its parent link, union-by-rank, scope-level tag (for O(1)
// skolem escape checking), and bound concrete solution once solved.
type ufNode struct {
	parent   int
	rank     uint8
	level    int
	hasLevel bool
	solution spec.Type
	meta     *spec.TMeta
}

// natHullState tracks covariant/contravariant interval bounds on a Nat meta
// solved through isSubtype so multiple subtyping checks compute a sound hull.
type natHullState struct {
	hasLower bool
	lower    spec.NatExpr // max of all lo_i <= ?n
	hasUpper bool
	upper    spec.NatExpr // min of all ?n <= hi_j
	pinned   bool
}

// labelHullState tracks reader-set flow bounds on a Label meta solved through
// isSubtype so multiple covariant checks compute the reader-set Meet hull.
type labelHullState struct {
	hasSub bool
	sub    spec.Label // Meet (reader intersection) of all sub_i <= ?l
	hasSup bool
	sup    spec.Label // Union of all ?l <= sup_j
	pinned bool
}

type checkerAux struct {
	uf             []ufNode
	natHulls       map[string]*natHullState
	labelHulls     map[string]*labelHullState
	aliasNodeCount map[string]int
}

var checkerAuxStore sync.Map // *checker -> *checkerAux

func (c *checker) aux() *checkerAux {
	if v, ok := checkerAuxStore.Load(c); ok {
		return v.(*checkerAux)
	}
	a := &checkerAux{
		natHulls:       map[string]*natHullState{},
		labelHulls:     map[string]*labelHullState{},
		aliasNodeCount: map[string]int{},
	}
	actual, _ := checkerAuxStore.LoadOrStore(c, a)
	return actual.(*checkerAux)
}

func (c *checker) releaseAux() {
	checkerAuxStore.Delete(c)
}

func (c *checker) ufEnsure(id int, m *spec.TMeta) *ufNode {
	if id <= 0 {
		return nil
	}
	a := c.aux()
	if id >= len(a.uf) {
		if id < cap(a.uf) {
			a.uf = a.uf[:id+1]
		} else {
			newCap := id + 1
			if cap(a.uf)*2 > newCap {
				newCap = cap(a.uf) * 2
			}
			grown := make([]ufNode, id+1, newCap)
			copy(grown, a.uf)
			a.uf = grown
		}
	}
	n := &a.uf[id]
	if n.parent == 0 {
		n.parent = id
	}
	if m != nil && n.meta == nil {
		n.meta = m
	}
	if !n.hasLevel {
		n.level = c.metaLevel(id)
		n.hasLevel = true
	} else if cur := c.metaLevel(id); cur < n.level {
		n.level = cur
	}
	if m != nil && m.Solution != nil && n.solution == nil && n.parent == id {
		if sm, ok := m.Solution.(*spec.TMeta); ok && sm.ID > 0 && sm.ID != id {
			c.ufEnsure(sm.ID, sm)
			n = &a.uf[id]
			n.parent = sm.ID
		} else if _, isMeta := m.Solution.(*spec.TMeta); !isMeta {
			n.solution = m.Solution
		}
	}
	return n
}

// ufFindRoot returns the canonical representative ID of meta id with iterative
// path compression and synchronized TMeta.Solution pointers.
func (c *checker) ufFindRoot(id int, m *spec.TMeta) int {
	if id <= 0 {
		return 0
	}
	a := c.aux()
	c.ufEnsure(id, m)
	cur := id
	for {
		n := c.ufEnsure(cur, nil)
		if n.parent == cur && n.meta != nil && n.meta.Solution != nil && n.solution == nil {
			if sm, ok := n.meta.Solution.(*spec.TMeta); ok && sm.ID > 0 && sm.ID != cur {
				c.ufEnsure(sm.ID, sm)
				a.uf[cur].parent = sm.ID
				cur = sm.ID
				continue
			} else if _, isMeta := n.meta.Solution.(*spec.TMeta); !isMeta {
				n.solution = n.meta.Solution
			}
		}
		if n.parent == cur {
			break
		}
		cur = n.parent
	}
	root := cur
	rootNode := &a.uf[root]
	for cur = id; cur != root; {
		n := &a.uf[cur]
		next := n.parent
		n.parent = root
		if n.meta != nil {
			if rootNode.solution != nil {
				n.meta.Solution = rootNode.solution
			} else if rootNode.meta != nil && n.meta != rootNode.meta {
				n.meta.Solution = rootNode.meta
			}
		}
		cur = next
	}
	return root
}

func (c *checker) ufLevel(id int) int {
	if id <= 0 {
		return c.skolemDepth
	}
	root := c.ufFindRoot(id, nil)
	return c.aux().uf[root].level
}

func (c *checker) ufLowerLevel(id, maxLvl int) {
	if id <= 0 {
		return
	}
	root := c.ufFindRoot(id, nil)
	n := &c.aux().uf[root]
	if maxLvl < n.level {
		n.level = maxLvl
	}
	c.lowerMetaLevel(root, maxLvl)
}

// derefMeta resolves m through the indexed union-find with path compression.
func (c *checker) derefMeta(m *spec.TMeta) spec.Type {
	if m == nil {
		return nil
	}
	if m.ID <= 0 {
		return spec.Deref(m)
	}
	root := c.ufFindRoot(m.ID, m)
	rn := &c.aux().uf[root]
	if rn.solution != nil {
		if sm, ok := rn.solution.(*spec.TMeta); ok && sm.ID > 0 && sm.ID != root {
			res := c.derefMeta(sm)
			if _, isM := res.(*spec.TMeta); !isM {
				rn.solution = res
				if rn.meta != nil {
					rn.meta.Solution = res
				}
			}
			return res
		}
		return rn.solution
	}
	if rn.meta != nil {
		return rn.meta
	}
	return m
}

// derefHead follows top-level TMeta union-find links and local GADT type
// equalities in O(alpha(N)) without deep-copying child type AST nodes.
func (c *checker) derefHead(t spec.Type, k *staticEnv) spec.Type {
	if t == nil {
		return nil
	}
	for iter := 0; iter < 64; iter++ {
		switch x := t.(type) {
		case *spec.TMeta:
			next := c.derefMeta(x)
			if next == t {
				return t
			}
			t = next
		case *spec.TVar:
			if k != nil {
				if eq, ok := k.typeEqs[x.Name]; ok && eq != nil && !spec.EqualType(eq, x) {
					t = eq
					continue
				}
			}
			return t
		case *spec.TLabeled:
			if x.Label.Kind == spec.LabelPublic {
				t = x.Inner
				continue
			}
			return t
		default:
			return t
		}
	}
	return t
}

// resolveNat resolves all solved nat metas (with path compression) and local GADT nat equalities inside n.
func (c *checker) resolveNat(n spec.NatExpr, k *staticEnv) spec.NatExpr {
	if len(n.Terms) == 0 {
		return n
	}
	changed := true
	cur := n
	for iter := 0; changed && iter < 32; iter++ {
		changed = false
		var env map[string]spec.NatExpr
		for _, t := range cur.Terms {
			if sol, ok := c.natMetaSol[t.Var]; ok {
				if env == nil {
					env = make(map[string]spec.NatExpr, len(cur.Terms))
				}
				env[t.Var] = sol
				changed = true
			} else if k != nil {
				if eq, ok := k.natEqs[t.Var]; ok {
					if env == nil {
						env = make(map[string]spec.NatExpr, len(cur.Terms))
					}
					env[t.Var] = eq
					changed = true
				}
			}
		}
		if changed {
			cur = cur.Subst(env)
		}
	}
	// Path-compress single nat meta chains when no local GADT eqs or hull metas interfered.
	if k == nil && len(c.aux().natHulls) == 0 {
		if mv, ok := singleNatMeta(n); ok && !cur.Equal(n) {
			if prev, exists := c.natMetaSol[mv]; exists && !prev.Equal(cur) {
				c.natMetaSol[mv] = cur
			}
		}
	}
	return cur
}

func (c *checker) resolveDim(d spec.Dim) spec.Dim {
	if d.Var != "" {
		orig := d.Var
		hops := 0
		for hops < 32 && d.Var != "" {
			sol, ok := c.dimMetaSol[d.Var]
			if !ok {
				break
			}
			d = sol
			hops++
		}
		if hops > 1 {
			c.dimMetaSol[orig] = d
		}
		if d.Var != "" {
			return d
		}
	}
	if len(d.Entries) == 0 || len(c.dimMetaSol) == 0 {
		return d
	}
	changed := false
	for _, e := range d.Entries {
		if len(e.Base) > 1 && e.Base[0] == '$' {
			if _, ok := c.dimMetaSol[e.Base[1:]]; ok {
				changed = true
				break
			}
		}
	}
	if !changed {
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
	if l.Kind != spec.LabelVar {
		return l
	}
	orig := l.Var
	hops := 0
	for hops < 32 && l.Kind == spec.LabelVar {
		sol, ok := c.lblMetaSol[l.Var]
		if !ok {
			break
		}
		l = sol
		hops++
	}
	if hops > 1 && len(c.aux().labelHulls) == 0 {
		c.lblMetaSol[orig] = l
	}
	return l
}

func (c *checker) resolveScope(sc spec.ScopeID) spec.ScopeID {
	if !isMetaName(string(sc)) {
		return sc
	}
	orig := string(sc)
	hops := 0
	for hops < 32 && isMetaName(string(sc)) {
		sol, ok := c.scpMetaSol[string(sc)]
		if !ok {
			break
		}
		sc = sol
		hops++
	}
	if hops > 1 {
		c.scpMetaSol[orig] = sc
	}
	return sc
}

func (c *checker) resolveState(st string) string {
	if !isMetaName(st) {
		return st
	}
	orig := st
	hops := 0
	for hops < 32 && isMetaName(st) {
		sol, ok := c.stMetaSol[st]
		if !ok {
			break
		}
		st = sol
		hops++
	}
	if hops > 1 {
		c.stMetaSol[orig] = st
	}
	return st
}

func (c *checker) resolveEffectRowVal(r spec.EffectRow) spec.EffectRow {
	if len(r.Items) == 0 && r.Tail == "" {
		return r
	}
	needItems := false
	for _, e := range r.Items {
		if isMetaName(e.Index) {
			if _, ok := c.scpMetaSol[e.Index]; ok {
				needItems = true
				break
			}
		}
	}
	origTail := r.Tail
	_, hasTailSol := c.effMetaSol[origTail]
	if !needItems && !hasTailSol {
		return r
	}
	items := make([]spec.Effect, 0, len(r.Items)+2)
	for _, e := range r.Items {
		idx := e.Index
		if isMetaName(idx) {
			if sc, ok := c.scpMetaSol[idx]; ok {
				idx = string(c.resolveScope(sc))
			}
		}
		items = append(items, spec.Effect{Kind: e.Kind, Index: idx})
	}
	tail := origTail
	var tailAdded []spec.Effect
	hops := 0
	for hops < 32 && tail != "" {
		sol, ok := c.effMetaSol[tail]
		if !ok {
			break
		}
		for _, se := range sol.Items {
			idx := se.Index
			if isMetaName(idx) {
				if sc, okSc := c.scpMetaSol[idx]; okSc {
					idx = string(c.resolveScope(sc))
				}
			}
			eff := spec.Effect{Kind: se.Kind, Index: idx}
			items = append(items, eff)
			tailAdded = append(tailAdded, eff)
		}
		tail = sol.Tail
		hops++
	}
	if hops > 1 && origTail != "" {
		c.effMetaSol[origTail] = spec.NewEffectRow(tailAdded, tail)
	}
	return spec.NewEffectRow(items, tail)
}

// resolveRecordHead flattens solved row-meta tail chains (with path compression)
// without deep-copying field types.
func (c *checker) resolveRecordHead(r *spec.TRecord, k *staticEnv) *spec.TRecord {
	if r == nil {
		return nil
	}
	tail := r.Tail
	tailID := r.TailID
	resolvedTail := tail
	if resolvedTail != "" && k != nil {
		resolvedTail = k.resolveSkolemName(resolvedTail)
	}
	if tailID == 0 || c.rowMetaSol[tailID] == nil {
		if resolvedTail == tail {
			return r
		}
		return &spec.TRecord{Fields: r.Fields, Tail: resolvedTail, TailID: 0}
	}
	fields := make([]spec.RowField, len(r.Fields), len(r.Fields)+4)
	copy(fields, r.Fields)
	var tailFields []spec.RowField
	origTailID := tailID
	visited := map[int]bool{}
	hops := 0
	for tailID > 0 {
		if visited[tailID] {
			break
		}
		visited[tailID] = true
		sol, ok := c.rowMetaSol[tailID]
		if !ok || sol == nil {
			break
		}
		fields = append(fields, sol.Fields...)
		tailFields = append(tailFields, sol.Fields...)
		tail = sol.Tail
		tailID = sol.TailID
		hops++
	}
	if hops > 1 && origTailID > 0 {
		sort.SliceStable(tailFields, func(i, j int) bool { return tailFields[i].Name < tailFields[j].Name })
		c.rowMetaSol[origTailID] = &spec.TRecord{Fields: tailFields, Tail: tail, TailID: tailID}
	}
	if tail != "" && k != nil {
		tail = k.resolveSkolemName(tail)
	}
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
	return &spec.TRecord{Fields: fields, Tail: tail, TailID: tailID}
}

func (c *checker) resolveRecord(r *spec.TRecord, k *staticEnv) *spec.TRecord {
	if r == nil {
		return nil
	}
	flat := c.resolveRecordHead(r, k)
	changed := flat != r
	var fields []spec.RowField
	for i, f := range flat.Fields {
		rf := c.resolveType(f.Type, k)
		if rf != f.Type {
			if !changed {
				changed = true
			}
			if fields == nil {
				fields = make([]spec.RowField, len(flat.Fields))
				copy(fields, flat.Fields[:i])
			}
		}
		if fields != nil {
			fields[i] = spec.RowField{Name: f.Name, Type: rf}
		}
	}
	if !changed {
		return flat
	}
	if fields == nil {
		return flat
	}
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
	return &spec.TRecord{Fields: fields, Tail: flat.Tail, TailID: flat.TailID}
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

// resolveType follows solved TMeta union-find chains, side-table metas, and
// local GADT equalities using copy-on-write structural sharing so unchanged
// subtrees incur zero allocations.
func (c *checker) resolveType(t spec.Type, k *staticEnv) spec.Type {
	if t == nil {
		return nil
	}
	t = c.derefHead(t, k)
	switch x := t.(type) {
	case *spec.TVar, *spec.TMeta, *spec.TPrim:
		return x
	case *spec.TQuantity:
		dm := c.resolveDim(x.Dim)
		lo := c.resolveNat(x.Low, k)
		hi := c.resolveNat(x.High, k)
		if dm.Equal(x.Dim) && lo.Equal(x.Low) && hi.Equal(x.High) {
			return x
		}
		return &spec.TQuantity{Dim: dm, Low: lo, High: hi}
	case *spec.TFin:
		n := c.resolveNat(x.N, k)
		if n.Equal(x.N) {
			return x
		}
		return &spec.TFin{N: n}
	case *spec.TSeq:
		el := c.resolveType(x.Elem, k)
		lo := c.resolveNat(x.Low, k)
		hi := c.resolveNat(x.High, k)
		if el == x.Elem && lo.Equal(x.Low) && hi.Equal(x.High) {
			return x
		}
		return &spec.TSeq{Elem: el, Low: lo, High: hi}
	case *spec.TBytes:
		lo := c.resolveNat(x.Low, k)
		hi := c.resolveNat(x.High, k)
		if lo.Equal(x.Low) && hi.Equal(x.High) {
			return x
		}
		return &spec.TBytes{Kind: x.Kind, Low: lo, High: hi}
	case *spec.TTuple:
		var elems []spec.Type
		for i, e := range x.Elems {
			re := c.resolveType(e, k)
			if re != e && elems == nil {
				elems = make([]spec.Type, len(x.Elems))
				copy(elems, x.Elems[:i])
			}
			if elems != nil {
				elems[i] = re
			}
		}
		if elems == nil {
			return x
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		return c.resolveRecord(x, k)
	case *spec.TOption:
		el := c.resolveType(x.Elem, k)
		if el == x.Elem {
			return x
		}
		return &spec.TOption{Elem: el}
	case *spec.TResult:
		okT := c.resolveType(x.Ok, k)
		errT := c.resolveType(x.Err, k)
		if okT == x.Ok && errT == x.Err {
			return x
		}
		return &spec.TResult{Ok: okT, Err: errT}
	case *spec.TNominal:
		if len(x.Args) == 0 {
			return x
		}
		changed := false
		args := make([]spec.StaticVal, len(x.Args))
		for i, a := range x.Args {
			ra := c.resolveStaticVal(a, k)
			args[i] = ra
			if !changed && !ra.Equal(a) {
				changed = true
			}
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Args = args
		return &cp
	case *spec.TFn:
		var params []spec.Type
		for i, p := range x.Params {
			rp := c.resolveType(p, k)
			if rp != p && params == nil {
				params = make([]spec.Type, len(x.Params))
				copy(params, x.Params[:i])
			}
			if params != nil {
				params[i] = rp
			}
		}
		ret := c.resolveType(x.Ret, k)
		eff := c.resolveEffectRowVal(x.Effects)
		capLbl := c.resolveLabel(x.Control.CaptureLabel)
		reqLbl := c.resolveLabel(x.Control.RequiredSink)
		if params == nil && ret == x.Ret && eff.Equal(x.Effects) &&
			capLbl.Equal(x.Control.CaptureLabel) && reqLbl.Equal(x.Control.RequiredSink) {
			return x
		}
		cp := *x
		if params != nil {
			cp.Params = params
		}
		cp.Ret = ret
		cp.Effects = eff
		cp.Control.CaptureLabel = capLbl
		cp.Control.RequiredSink = reqLbl
		return &cp
	case *spec.TExists:
		kSans := k
		if k != nil && (len(k.typeEqs) > 0 || len(k.natEqs) > 0) {
			_, hasT := k.typeEqs[x.Binder.Name]
			_, hasN := k.natEqs[x.Binder.Name]
			if hasT || hasN {
				kSans = k.clone()
				delete(kSans.typeEqs, x.Binder.Name)
				delete(kSans.natEqs, x.Binder.Name)
			}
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
		in := c.resolveType(x.Inner, k)
		lbl := c.resolveLabel(x.Label)
		if lbl.Kind == spec.LabelPublic {
			return in
		}
		if in == x.Inner && lbl.Equal(x.Label) {
			return x
		}
		return spec.WrapLabel(in, lbl)
	case *spec.TIndex:
		kt := c.resolveType(x.Key, k)
		vt := c.resolveType(x.Value, k)
		cp := c.resolveNat(x.Cap, k)
		if kt == x.Key && vt == x.Value && cp.Equal(x.Cap) {
			return x
		}
		return &spec.TIndex{Key: kt, Value: vt, Cap: cp}
	case *spec.TSet:
		kt := c.resolveType(x.Key, k)
		cp := c.resolveNat(x.Cap, k)
		if kt == x.Key && cp.Equal(x.Cap) {
			return x
		}
		return &spec.TSet{Key: kt, Cap: cp}
	case *spec.TTree:
		el := c.resolveType(x.Elem, k)
		dp := c.resolveNat(x.Depth, k)
		nd := c.resolveNat(x.Nodes, k)
		if el == x.Elem && dp.Equal(x.Depth) && nd.Equal(x.Nodes) {
			return x
		}
		return &spec.TTree{Elem: el, Depth: dp, Nodes: nd}
	case *spec.TInstant:
		cl := c.resolveScope(x.Clock)
		if cl == x.Clock {
			return x
		}
		return &spec.TInstant{Clock: cl}
	case *spec.TRef:
		cc := c.resolveScope(x.Circuit)
		lo := c.resolveNat(x.Low, k)
		hi := c.resolveNat(x.High, k)
		if cc == x.Circuit && lo.Equal(x.Low) && hi.Equal(x.High) {
			return x
		}
		cp := *x
		cp.Circuit = cc
		cp.Low = lo
		cp.High = hi
		return &cp
	case *spec.TAnswer:
		cc := c.resolveScope(x.Circuit)
		if cc == x.Circuit {
			return x
		}
		cp := *x
		cp.Circuit = cc
		return &cp
	case *spec.TTail:
		cc := c.resolveScope(x.Circuit)
		al := c.resolveNat(x.AccLen, k)
		if cc == x.Circuit && al.Equal(x.AccLen) {
			return x
		}
		cp := *x
		cp.Circuit = cc
		cp.AccLen = al
		return &cp
	case *spec.TEndpoint:
		cc := c.resolveScope(x.Circuit)
		st := c.resolveState(x.State)
		if cc == x.Circuit && st == x.State {
			return x
		}
		cp := *x
		cp.Circuit = cc
		cp.State = st
		return &cp
	case *spec.TActor:
		ms := c.resolveScope(x.Mesh)
		if ms == x.Mesh {
			return x
		}
		cp := *x
		cp.Mesh = ms
		return &cp
	case *spec.TTicket:
		ms := c.resolveScope(x.Mesh)
		pl := c.resolveType(x.Payload, k)
		if ms == x.Mesh && pl == x.Payload {
			return x
		}
		cp := *x
		cp.Mesh = ms
		cp.Payload = pl
		return &cp
	case *spec.TRound:
		ms := c.resolveScope(x.Mesh)
		nv := c.resolveNat(x.N, k)
		pl := c.resolveType(x.Payload, k)
		if ms == x.Mesh && nv.Equal(x.N) && pl == x.Payload {
			return x
		}
		cp := *x
		cp.Mesh = ms
		cp.N = nv
		cp.Payload = pl
		return &cp
	case *spec.TReply:
		ms := c.resolveScope(x.Mesh)
		pl := c.resolveType(x.Payload, k)
		if ms == x.Mesh && pl == x.Payload {
			return x
		}
		cp := *x
		cp.Mesh = ms
		cp.Payload = pl
		return &cp
	case *spec.TTally:
		rid := c.resolveScope(x.RoundID)
		nv := c.resolveNat(x.N, k)
		if rid == x.RoundID && nv.Equal(x.N) {
			return x
		}
		return &spec.TTally{RoundID: rid, N: nv}
	case *spec.TPermit:
		sc := c.resolveScope(x.Scope)
		aud := c.resolveLabel(x.Audience)
		if sc == x.Scope && aud.Equal(x.Audience) {
			return x
		}
		cp := *x
		cp.Scope = sc
		cp.Audience = aud
		return &cp
	case *spec.TWriter:
		sc := c.resolveScope(x.Scope)
		if sc == x.Scope {
			return x
		}
		return &spec.TWriter{Scope: sc}
	case *spec.TOwner:
		sc := c.resolveScope(x.Scope)
		if sc == x.Scope {
			return x
		}
		return &spec.TOwner{Scope: sc}
	case *spec.TStart:
		sc := c.resolveScope(x.Scope)
		if sc == x.Scope {
			return x
		}
		return &spec.TStart{Scope: sc}
	case *spec.TProposal:
		sc := c.resolveScope(x.Scope)
		if sc == x.Scope {
			return x
		}
		return &spec.TProposal{Scope: sc}
	case *spec.THead:
		sc := c.resolveScope(x.Scope)
		if sc == x.Scope {
			return x
		}
		return &spec.THead{Scope: sc}
	case *spec.TCredential:
		sc := c.resolveScope(x.Scope)
		if sc == x.Scope {
			return x
		}
		return &spec.TCredential{Scope: sc}
	case *spec.TReservation:
		pid := c.resolveScope(x.PlanID)
		if pid == x.PlanID {
			return x
		}
		return &spec.TReservation{PlanID: pid, Cap: x.Cap}
	case *spec.TSnapshot:
		sc := c.resolveScope(x.Scope)
		el := c.resolveType(x.Elem, k)
		if sc == x.Scope && el == x.Elem {
			return x
		}
		return &spec.TSnapshot{Scope: sc, Rev: x.Rev, Elem: el}
	case *spec.TPatch:
		sc := c.resolveScope(x.Scope)
		el := c.resolveType(x.Elem, k)
		if sc == x.Scope && el == x.Elem {
			return x
		}
		return &spec.TPatch{Scope: sc, From: x.From, To: x.To, Elem: el}
	case *spec.TEvent:
		sc := c.resolveScope(x.Scope)
		el := c.resolveType(x.Elem, k)
		if sc == x.Scope && el == x.Elem {
			return x
		}
		return &spec.TEvent{Scope: sc, ID: x.ID, Elem: el}
	case *spec.TAudio:
		rt := c.resolveNat(x.Rate, k)
		ch := c.resolveNat(x.Channels, k)
		fr := c.resolveNat(x.Frames, k)
		if rt.Equal(x.Rate) && ch.Equal(x.Channels) && fr.Equal(x.Frames) {
			return x
		}
		return &spec.TAudio{Kind: x.Kind, Rate: rt, Channels: ch, Frames: fr}
	case *spec.TCodec:
		el := c.resolveType(x.Elem, k)
		al := c.resolveType(x.Alphabet, k)
		lo := c.resolveNat(x.Low, k)
		hi := c.resolveNat(x.High, k)
		if el == x.Elem && al == x.Alphabet && lo.Equal(x.Low) && hi.Equal(x.High) {
			return x
		}
		return &spec.TCodec{Elem: el, Alphabet: al, Low: lo, High: hi, DescID: x.DescID}
	case *spec.TPreserved:
		el := c.resolveType(x.Elem, k)
		if el == x.Elem {
			return x
		}
		return &spec.TPreserved{Elem: el, DescID: x.DescID}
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

// unify performs first-order structural unification with indexed union-find
// path compression, O(1) per-leaf scope-level skolem escape checking,
// row unification (lacks + single open tail + cycle rejection), and effect unification.
func (c *checker) unify(a, b spec.Type, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	a = c.derefHead(a, k)
	b = c.derefHead(b, k)
	if a == nil || b == nil {
		return nil
	}
	if a == b {
		return nil
	}

	if ma, ok := a.(*spec.TMeta); ok {
		return c.solveMeta(ma, b, k, span)
	}
	if mb, ok := b.(*spec.TMeta); ok {
		return c.solveMeta(mb, a, k, span)
	}

	// Handle TLabeled unification symmetrically via unifyLabel so unpinned
	// label hulls with provisional Public solutions are pinned rather than unwrapped.
	if la, okA := a.(*spec.TLabeled); okA {
		if lb, okB := b.(*spec.TLabeled); okB {
			if d := c.unifyLabel(la.Label, lb.Label, span); d != nil {
				return d
			}
			return c.unify(la.Inner, lb.Inner, k, facts, span)
		}
		if d := c.unifyLabel(la.Label, spec.PublicLabel(), span); d != nil {
			return d
		}
		return c.unify(la.Inner, b, k, facts, span)
	}
	if lb, okB := b.(*spec.TLabeled); okB {
		if d := c.unifyLabel(spec.PublicLabel(), lb.Label, span); d != nil {
			return d
		}
		return c.unify(a, lb.Inner, k, facts, span)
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
		putMap(&kSk.skolems, sk, x.Binder.Kind)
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
	other = c.derefHead(other, k)
	if other == nil {
		return nil
	}
	rootA := c.ufFindRoot(m.ID, m)
	a := c.aux()
	nodeA := &a.uf[rootA]
	if nodeA.solution != nil {
		return c.unify(nodeA.solution, other, k, nil, span)
	}

	// Fast O(alpha(N)) union-by-rank when unifying two unsolved TMetas.
	if om, ok := other.(*spec.TMeta); ok {
		rootB := c.ufFindRoot(om.ID, om)
		if rootA == rootB {
			return nil
		}
		nodeB := &a.uf[rootB]
		if nodeB.solution != nil {
			return c.solveMeta(nodeA.meta, nodeB.solution, k, span)
		}
		minLvl := nodeA.level
		if nodeB.level < minLvl {
			minLvl = nodeB.level
		}
		// Preserve KindData requirement on the surviving root if either meta requires Data.
		aData := nodeA.meta != nil && nodeA.meta.Kind.Tag == spec.KindData
		bData := nodeB.meta != nil && nodeB.meta.Kind.Tag == spec.KindData
		parent, child := rootA, rootB
		switch {
		case bData && !aData:
			parent, child = rootB, rootA
		case aData && !bData:
			parent, child = rootA, rootB
		case nodeA.rank < nodeB.rank:
			parent, child = rootB, rootA
		case nodeA.rank == nodeB.rank:
			a.uf[rootA].rank++
		}
		a.uf[child].parent = parent
		a.uf[parent].level = minLvl
		c.lowerMetaLevel(parent, minLvl)
		if a.uf[child].meta != nil && a.uf[parent].meta != nil {
			a.uf[child].meta.Solution = a.uf[parent].meta
		}
		return nil
	}

	mLvl := nodeA.level
	if d := c.occursEscapeAndLower(rootA, mLvl, other, k, span); d != nil {
		return d
	}
	if nodeA.meta != nil && nodeA.meta.Kind.Tag == spec.KindData {
		if !c.typeSatisfiesPredicate(c.resolveType(other, k), spec.PredData) {
			return spec.NewDiag(spec.ErrKind, span, "type %s does not satisfy Data kind", other)
		}
	}
	// Re-fetch nodeA in case slice grew during occursEscapeAndLower.
	nodeA = &c.aux().uf[rootA]
	nodeA.solution = other
	if nodeA.meta != nil {
		nodeA.meta.Solution = other
	}
	m.Solution = other
	return nil
}

// checkNameSkolemEscape checks in O(1) whether name is an existential skolem
// whose scope-level tag exceeds maxLvl.
func (c *checker) checkNameSkolemEscape(maxLvl int, name, val string, span spec.Span) *spec.Diag {
	if name == "" || len(c.skolemLevels) == 0 {
		return nil
	}
	if skLvl, ok := c.skolemLevels[name]; ok && skLvl > maxLvl {
		return spec.NewDiag(spec.ErrEscape, span, "existential skolem %q escapes scope into %s", name, val)
	}
	return nil
}

func (c *checker) checkNatSkolemEscape(maxLvl int, n spec.NatExpr, span spec.Span) *spec.Diag {
	if len(c.skolemLevels) == 0 || len(n.Terms) == 0 {
		return nil
	}
	for _, t := range n.Terms {
		if skLvl, ok := c.skolemLevels[t.Var]; ok && skLvl > maxLvl {
			return spec.NewDiag(spec.ErrEscape, span, "existential skolem %q escapes scope into %s", t.Var, n.String())
		}
	}
	return nil
}

func (c *checker) checkDimSkolemEscape(maxLvl int, d spec.Dim, span spec.Span) *spec.Diag {
	if len(c.skolemLevels) == 0 {
		return nil
	}
	if d.Var != "" {
		if dDiag := c.checkNameSkolemEscape(maxLvl, d.Var, d.String(), span); dDiag != nil {
			return dDiag
		}
	}
	for _, e := range d.Entries {
		if len(e.Base) > 1 && e.Base[0] == '$' {
			if dDiag := c.checkNameSkolemEscape(maxLvl, e.Base[1:], d.String(), span); dDiag != nil {
				return dDiag
			}
		}
	}
	return nil
}

func (c *checker) checkLabelSkolemEscape(maxLvl int, l spec.Label, span spec.Span) *spec.Diag {
	if len(c.skolemLevels) == 0 || l.Kind != spec.LabelVar {
		return nil
	}
	return c.checkNameSkolemEscape(maxLvl, l.Var, l.String(), span)
}

func (c *checker) checkEffSkolemEscape(maxLvl int, r spec.EffectRow, span spec.Span) *spec.Diag {
	if len(c.skolemLevels) == 0 {
		return nil
	}
	if r.Tail != "" {
		if d := c.checkNameSkolemEscape(maxLvl, r.Tail, r.String(), span); d != nil {
			return d
		}
	}
	for _, e := range r.Items {
		if e.Index != "" {
			if d := c.checkNameSkolemEscape(maxLvl, e.Index, r.String(), span); d != nil {
				return d
			}
		}
	}
	return nil
}

// occursEscapeAndLower performs occurs check against targetRoot, O(1) per-leaf
// scope-level skolem escape verification against maxLvl, and embedded meta
// level lowering in a single linear pass.
func (c *checker) occursEscapeAndLower(targetRoot, maxLvl int, t spec.Type, k *staticEnv, span spec.Span) *spec.Diag {
	return c.walkMetaCheck(targetRoot, maxLvl, true, t, k, span)
}

func (c *checker) checkScopeMeta(maxLvl int, checkEscape bool, sc spec.ScopeID, ctxStr string, span spec.Span) *spec.Diag {
	s := string(sc)
	if s == "" {
		return nil
	}
	if checkEscape {
		if d := c.checkNameSkolemEscape(maxLvl, s, ctxStr, span); d != nil {
			return d
		}
	}
	if isMetaName(s) {
		c.lowerNamedMetaLevel(s, maxLvl)
	}
	return nil
}

func (c *checker) checkNatMeta(maxLvl int, checkEscape bool, n spec.NatExpr, span spec.Span) *spec.Diag {
	if checkEscape {
		if d := c.checkNatSkolemEscape(maxLvl, n, span); d != nil {
			return d
		}
	}
	c.lowerNatMetas(n, maxLvl)
	return nil
}

func (c *checker) checkLabelMeta(maxLvl int, checkEscape bool, l spec.Label, span spec.Span) *spec.Diag {
	if checkEscape {
		if d := c.checkLabelSkolemEscape(maxLvl, l, span); d != nil {
			return d
		}
	}
	if l.Kind == spec.LabelVar && isMetaName(l.Var) {
		c.lowerNamedMetaLevel(l.Var, maxLvl)
	}
	return nil
}

func (c *checker) walkMetaCheck(targetRoot, maxLvl int, checkEscape bool, t spec.Type, k *staticEnv, span spec.Span) *spec.Diag {
	if t == nil {
		return nil
	}
	t = c.derefHead(t, k)
	switch x := t.(type) {
	case *spec.TMeta:
		r := c.ufFindRoot(x.ID, x)
		if targetRoot > 0 && r == targetRoot {
			return spec.NewDiag(spec.ErrType, span, "infinite recursive type in occurs check: ?%d = %s", targetRoot, x)
		}
		c.ufLowerLevel(r, maxLvl)
		return nil
	case *spec.TVar:
		if checkEscape {
			return c.checkNameSkolemEscape(maxLvl, x.Name, x.String(), span)
		}
		return nil
	case *spec.TPrim:
		return nil
	case *spec.TQuantity:
		if checkEscape {
			if d := c.checkDimSkolemEscape(maxLvl, x.Dim, span); d != nil {
				return d
			}
		}
		if isMetaName(x.Dim.Var) {
			c.lowerNamedMetaLevel(x.Dim.Var, maxLvl)
		}
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Low, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.High, span)
	case *spec.TFin:
		return c.checkNatMeta(maxLvl, checkEscape, x.N, span)
	case *spec.TSeq:
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span); d != nil {
			return d
		}
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Low, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.High, span)
	case *spec.TBytes:
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Low, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.High, span)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, e, k, span); d != nil {
				return d
			}
		}
		return nil
	case *spec.TRecord:
		r := c.resolveRecordHead(x, k)
		if r.Tail != "" {
			if checkEscape {
				if d := c.checkNameSkolemEscape(maxLvl, r.Tail, r.String(), span); d != nil {
					return d
				}
			}
			if isMetaName(r.Tail) {
				c.lowerNamedMetaLevel(r.Tail, maxLvl)
			}
		}
		if r.TailID > 0 {
			c.lowerRowMetaLevel(r.TailID, maxLvl)
		}
		for _, f := range r.Fields {
			if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, f.Type, k, span); d != nil {
				return d
			}
		}
		return nil
	case *spec.TOption:
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span)
	case *spec.TResult:
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Ok, k, span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Err, k, span)
	case *spec.TNominal:
		for _, a := range x.Args {
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, a.Type, k, span); d != nil {
					return d
				}
			case spec.KindNat:
				if d := c.checkNatMeta(maxLvl, checkEscape, a.Nat, span); d != nil {
					return d
				}
			case spec.KindDim:
				if checkEscape {
					if d := c.checkDimSkolemEscape(maxLvl, a.Dim, span); d != nil {
						return d
					}
				}
				if isMetaName(a.Dim.Var) {
					c.lowerNamedMetaLevel(a.Dim.Var, maxLvl)
				}
			case spec.KindRow:
				if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, a.Row, k, span); d != nil {
					return d
				}
			case spec.KindEffects:
				if checkEscape {
					if d := c.checkEffSkolemEscape(maxLvl, a.Effects, span); d != nil {
						return d
					}
				}
				if isMetaName(a.Effects.Tail) {
					c.lowerNamedMetaLevel(a.Effects.Tail, maxLvl)
				}
			case spec.KindLabel:
				if d := c.checkLabelMeta(maxLvl, checkEscape, a.Label, span); d != nil {
					return d
				}
			case spec.KindScope:
				if d := c.checkScopeMeta(maxLvl, checkEscape, a.Scope, string(a.Scope), span); d != nil {
					return d
				}
			case spec.KindState:
				if checkEscape {
					if d := c.checkNameSkolemEscape(maxLvl, a.State, a.State, span); d != nil {
						return d
					}
				}
				if isMetaName(a.State) {
					c.lowerNamedMetaLevel(a.State, maxLvl)
				}
			}
		}
		return nil
	case *spec.TFn:
		for _, p := range x.Params {
			if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, p, k, span); d != nil {
				return d
			}
		}
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Ret, k, span); d != nil {
			return d
		}
		if checkEscape {
			if d := c.checkEffSkolemEscape(maxLvl, x.Effects, span); d != nil {
				return d
			}
		}
		if isMetaName(x.Effects.Tail) {
			c.lowerNamedMetaLevel(x.Effects.Tail, maxLvl)
		}
		if d := c.checkLabelMeta(maxLvl, checkEscape, x.Control.CaptureLabel, span); d != nil {
			return d
		}
		return c.checkLabelMeta(maxLvl, checkEscape, x.Control.RequiredSink, span)
	case *spec.TExists:
		for _, w := range x.Where {
			if checkEscape && w.RowVar != "" {
				if d := c.checkNameSkolemEscape(maxLvl, w.RowVar, x.String(), span); d != nil {
					return d
				}
			}
			if w.TypeArg != nil {
				if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, w.TypeArg, k, span); d != nil {
					return d
				}
			}
			if w.Constraint != nil {
				if checkEscape {
					if d := c.checkConstraintSkolemEscape(maxLvl, *w.Constraint, span); d != nil {
						return d
					}
				}
				c.lowerConstraintMetas(*w.Constraint, maxLvl)
			}
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Body, k, span)
	case *spec.TLabeled:
		if d := c.checkLabelMeta(maxLvl, checkEscape, x.Label, span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Inner, k, span)
	case *spec.TIndex:
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Key, k, span); d != nil {
			return d
		}
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Value, k, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.Cap, span)
	case *spec.TSet:
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Key, k, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.Cap, span)
	case *spec.TTree:
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span); d != nil {
			return d
		}
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Depth, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.Nodes, span)
	case *spec.TRef:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Circuit, x.String(), span); d != nil {
			return d
		}
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Low, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.High, span)
	case *spec.TTail:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Circuit, x.String(), span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.AccLen, span)
	case *spec.TEndpoint:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Circuit, x.String(), span); d != nil {
			return d
		}
		if checkEscape {
			if d := c.checkNameSkolemEscape(maxLvl, x.State, x.String(), span); d != nil {
				return d
			}
		}
		if isMetaName(x.State) {
			c.lowerNamedMetaLevel(x.State, maxLvl)
		}
		return nil
	case *spec.TTicket:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Mesh, x.String(), span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Payload, k, span)
	case *spec.TRound:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Mesh, x.String(), span); d != nil {
			return d
		}
		if d := c.checkNatMeta(maxLvl, checkEscape, x.N, span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Payload, k, span)
	case *spec.TReply:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Mesh, x.String(), span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Payload, k, span)
	case *spec.TTally:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.RoundID, x.String(), span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.N, span)
	case *spec.TPermit:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Scope, x.String(), span); d != nil {
			return d
		}
		return c.checkLabelMeta(maxLvl, checkEscape, x.Audience, span)
	case *spec.TSnapshot:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Scope, x.String(), span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span)
	case *spec.TPatch:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Scope, x.String(), span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span)
	case *spec.TEvent:
		if d := c.checkScopeMeta(maxLvl, checkEscape, x.Scope, x.String(), span); d != nil {
			return d
		}
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span)
	case *spec.TAudio:
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Rate, span); d != nil {
			return d
		}
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Channels, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.Frames, span)
	case *spec.TCodec:
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span); d != nil {
			return d
		}
		if d := c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Alphabet, k, span); d != nil {
			return d
		}
		if d := c.checkNatMeta(maxLvl, checkEscape, x.Low, span); d != nil {
			return d
		}
		return c.checkNatMeta(maxLvl, checkEscape, x.High, span)
	case *spec.TPreserved:
		return c.walkMetaCheck(targetRoot, maxLvl, checkEscape, x.Elem, k, span)
	default:
		if sc, ok := typeScopeID(t); ok {
			return c.checkScopeMeta(maxLvl, checkEscape, sc, t.String(), span)
		}
	}
	return nil
}

func (c *checker) checkConstraintSkolemEscape(maxLvl int, con spec.Constraint, span spec.Span) *spec.Diag {
	if len(c.skolemLevels) == 0 {
		return nil
	}
	if d := c.checkNatSkolemEscape(maxLvl, con.Left, span); d != nil {
		return d
	}
	if d := c.checkNatSkolemEscape(maxLvl, con.Right, span); d != nil {
		return d
	}
	for _, ch := range con.Children {
		if d := c.checkConstraintSkolemEscape(maxLvl, ch, span); d != nil {
			return d
		}
	}
	return nil
}

func (c *checker) checkTypeSkolemEscape(maxLvl int, t spec.Type, span spec.Span) *spec.Diag {
	if t == nil || len(c.skolemLevels) == 0 {
		return nil
	}
	return c.walkMetaCheck(0, maxLvl, true, t, nil, span)
}

func (c *checker) lowerEmbeddedMetaLevels(t spec.Type, maxLvl int) {
	_ = c.walkMetaCheck(0, maxLvl, false, t, nil, spec.Span{})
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
	a = c.resolveRecordHead(a, k)
	b = c.resolveRecordHead(b, k)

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
		if d := c.checkDimSkolemEscape(lvl, b, span); d != nil {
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
		if d := c.checkDimSkolemEscape(lvl, a, span); d != nil {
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

func (c *checker) isUnsolvedSingleNatMeta(n spec.NatExpr) bool {
	mv, ok := singleNatMeta(n)
	if !ok {
		return false
	}
	if h := c.aux().natHulls[mv]; h != nil {
		return false
	}
	_, solved := c.natMetaSol[mv]
	return !solved
}

// pinNatHullsIn pins every unpinned Nat hull meta (except `except`) that
// resolveNat(n, k) would substitute, freezing each to its current provisional
// solution so later subtyping bounds cannot invalidate compound equations or proofs.
func (c *checker) pinNatHullsIn(n spec.NatExpr, except string, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	if len(n.Terms) == 0 || len(c.aux().natHulls) == 0 {
		return nil
	}
	return c.pinNatHullsWalk(n, except, k, facts, span, map[string]bool{})
}

func (c *checker) pinNatHullsWalk(n spec.NatExpr, except string, k *staticEnv, facts []spec.Constraint, span spec.Span, visited map[string]bool) *spec.Diag {
	a := c.aux()
	for _, t := range n.Terms {
		v := t.Var
		if v == except || visited[v] {
			continue
		}
		visited[v] = true
		if sol, ok := c.natMetaSol[v]; ok {
			if d := c.pinNatHullsWalk(sol, except, k, facts, span, visited); d != nil {
				return d
			}
			if h := a.natHulls[v]; h != nil && !h.pinned {
				cur := c.resolveNat(sol, k)
				if d := c.pinNatHull(v, h, cur, k, facts, span); d != nil {
					return d
				}
			}
		} else if k != nil {
			if eq, ok := k.natEqs[v]; ok {
				if d := c.pinNatHullsWalk(eq, except, k, facts, span, visited); d != nil {
					return d
				}
			}
		}
	}
	return nil
}

func (c *checker) isUnsolvedSingleLabelMeta(l spec.Label) bool {
	if l.Kind != spec.LabelVar || !isMetaName(l.Var) {
		return false
	}
	if h := c.aux().labelHulls[l.Var]; h != nil {
		return false
	}
	_, solved := c.lblMetaSol[l.Var]
	return !solved
}

// pinLabelHullsIn pins every unpinned Label hull meta (except `except`) that
// resolveLabel(l) would substitute so later Meets cannot invalidate a consumed label.
func (c *checker) pinLabelHullsIn(l spec.Label, except string, span spec.Span) *spec.Diag {
	if l.Kind != spec.LabelVar || len(c.aux().labelHulls) == 0 {
		return nil
	}
	return c.pinLabelHullsWalk(l, except, span, map[string]bool{})
}

func (c *checker) pinLabelHullsWalk(l spec.Label, except string, span spec.Span, visited map[string]bool) *spec.Diag {
	if l.Kind != spec.LabelVar || l.Var == except || visited[l.Var] {
		return nil
	}
	visited[l.Var] = true
	sol, ok := c.lblMetaSol[l.Var]
	if !ok {
		return nil
	}
	if d := c.pinLabelHullsWalk(sol, except, span, visited); d != nil {
		return d
	}
	if h := c.aux().labelHulls[l.Var]; h != nil && !h.pinned {
		cur := c.resolveLabel(sol)
		if d := c.pinLabelHull(l.Var, h, cur, span); d != nil {
			return d
		}
	}
	return nil
}

// pinHullsInType pins all unpinned Nat and Label hull metas reachable in t
// before resolveType/joinTypes bakes their provisional solutions into a result type.
func (c *checker) pinHullsInType(t spec.Type, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	a := c.aux()
	if t == nil || (len(a.natHulls) == 0 && len(a.labelHulls) == 0) {
		return nil
	}
	t = c.derefHead(t, k)
	switch x := t.(type) {
	case *spec.TVar, *spec.TMeta, *spec.TPrim:
		return nil
	case *spec.TQuantity:
		if d := c.pinNatHullsIn(x.Low, "", k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.High, "", k, facts, span)
	case *spec.TFin:
		return c.pinNatHullsIn(x.N, "", k, facts, span)
	case *spec.TSeq:
		if d := c.pinHullsInType(x.Elem, k, facts, span); d != nil {
			return d
		}
		if d := c.pinNatHullsIn(x.Low, "", k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.High, "", k, facts, span)
	case *spec.TBytes:
		if d := c.pinNatHullsIn(x.Low, "", k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.High, "", k, facts, span)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if d := c.pinHullsInType(e, k, facts, span); d != nil {
				return d
			}
		}
		return nil
	case *spec.TRecord:
		r := c.resolveRecordHead(x, k)
		for _, f := range r.Fields {
			if d := c.pinHullsInType(f.Type, k, facts, span); d != nil {
				return d
			}
		}
		return nil
	case *spec.TOption:
		return c.pinHullsInType(x.Elem, k, facts, span)
	case *spec.TResult:
		if d := c.pinHullsInType(x.Ok, k, facts, span); d != nil {
			return d
		}
		return c.pinHullsInType(x.Err, k, facts, span)
	case *spec.TNominal:
		for _, arg := range x.Args {
			switch arg.Kind.Tag {
			case spec.KindType, spec.KindData:
				if d := c.pinHullsInType(arg.Type, k, facts, span); d != nil {
					return d
				}
			case spec.KindNat:
				if d := c.pinNatHullsIn(arg.Nat, "", k, facts, span); d != nil {
					return d
				}
			case spec.KindRow:
				if arg.Row != nil {
					if d := c.pinHullsInType(arg.Row, k, facts, span); d != nil {
						return d
					}
				}
			case spec.KindLabel:
				if d := c.pinLabelHullsIn(arg.Label, "", span); d != nil {
					return d
				}
			}
		}
		return nil
	case *spec.TFn:
		for _, p := range x.Params {
			if d := c.pinHullsInType(p, k, facts, span); d != nil {
				return d
			}
		}
		if d := c.pinHullsInType(x.Ret, k, facts, span); d != nil {
			return d
		}
		if d := c.pinLabelHullsIn(x.Control.CaptureLabel, "", span); d != nil {
			return d
		}
		return c.pinLabelHullsIn(x.Control.RequiredSink, "", span)
	case *spec.TLabeled:
		if d := c.pinLabelHullsIn(x.Label, "", span); d != nil {
			return d
		}
		return c.pinHullsInType(x.Inner, k, facts, span)
	case *spec.TIndex:
		if d := c.pinHullsInType(x.Key, k, facts, span); d != nil {
			return d
		}
		if d := c.pinHullsInType(x.Value, k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.Cap, "", k, facts, span)
	case *spec.TSet:
		if d := c.pinHullsInType(x.Key, k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.Cap, "", k, facts, span)
	case *spec.TTree:
		if d := c.pinHullsInType(x.Elem, k, facts, span); d != nil {
			return d
		}
		if d := c.pinNatHullsIn(x.Depth, "", k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.Nodes, "", k, facts, span)
	case *spec.TPermit:
		return c.pinLabelHullsIn(x.Audience, "", span)
	case *spec.TCodec:
		if d := c.pinHullsInType(x.Elem, k, facts, span); d != nil {
			return d
		}
		if d := c.pinHullsInType(x.Alphabet, k, facts, span); d != nil {
			return d
		}
		if d := c.pinNatHullsIn(x.Low, "", k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.High, "", k, facts, span)
	case *spec.TPreserved:
		return c.pinHullsInType(x.Elem, k, facts, span)
	case *spec.TSnapshot:
		return c.pinHullsInType(x.Elem, k, facts, span)
	case *spec.TPatch:
		return c.pinHullsInType(x.Elem, k, facts, span)
	case *spec.TEvent:
		return c.pinHullsInType(x.Elem, k, facts, span)
	case *spec.TTicket:
		return c.pinHullsInType(x.Payload, k, facts, span)
	case *spec.TRound:
		if d := c.pinHullsInType(x.Payload, k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.N, "", k, facts, span)
	case *spec.TReply:
		return c.pinHullsInType(x.Payload, k, facts, span)
	case *spec.TTally:
		return c.pinNatHullsIn(x.N, "", k, facts, span)
	case *spec.TTail:
		return c.pinNatHullsIn(x.AccLen, "", k, facts, span)
	case *spec.TRef:
		if d := c.pinNatHullsIn(x.Low, "", k, facts, span); d != nil {
			return d
		}
		return c.pinNatHullsIn(x.High, "", k, facts, span)
	case *spec.TAudio:
		if x.Kind == "PCM" {
			if d := c.pinNatHullsIn(x.Rate, "", k, facts, span); d != nil {
				return d
			}
			if d := c.pinNatHullsIn(x.Channels, "", k, facts, span); d != nil {
				return d
			}
			return c.pinNatHullsIn(x.Frames, "", k, facts, span)
		}
		return nil
	}
	return nil
}

func (c *checker) unifyNat(a, b spec.NatExpr, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	if a.Equal(b) {
		return nil
	}
	// If either side is a hull-flexible Nat meta, pin it consistently against its accumulated hull.
	mvA, okA := singleNatMeta(a)
	mvB, okB := singleNatMeta(b)
	var hA, hB *natHullState
	if okA {
		if h := c.aux().natHulls[mvA]; h != nil && !h.pinned {
			hA = h
		}
	}
	if okB {
		if h := c.aux().natHulls[mvB]; h != nil && !h.pinned {
			hB = h
		}
	}
	if hA != nil && hB != nil {
		if mvA == mvB {
			return nil
		}
		if d := c.pinNatHullsIn(c.natMetaSol[mvA], mvA, k, facts, span); d != nil {
			return d
		}
		if d := c.pinNatHullsIn(c.natMetaSol[mvB], mvB, k, facts, span); d != nil {
			return d
		}
		va := c.resolveNat(c.natMetaSol[mvA], k)
		vb := c.resolveNat(c.natMetaSol[mvB], k)
		target := va
		if ok, _ := c.natOrderedLeq(va, vb, facts, span); ok {
			target = vb
		}
		if d := c.pinNatHull(mvA, hA, target, k, facts, span); d != nil {
			return d
		}
		return c.pinNatHull(mvB, hB, target, k, facts, span)
	}
	if hA != nil && !c.isUnsolvedSingleNatMeta(b) {
		if d := c.pinNatHullsIn(b, mvA, k, facts, span); d != nil {
			return d
		}
		rb := c.resolveNat(b, k)
		return c.pinNatHull(mvA, hA, rb, k, facts, span)
	}
	if hB != nil && !c.isUnsolvedSingleNatMeta(a) {
		if d := c.pinNatHullsIn(a, mvB, k, facts, span); d != nil {
			return d
		}
		ra := c.resolveNat(a, k)
		return c.pinNatHull(mvB, hB, ra, k, facts, span)
	}
	// Pin any unpinned hull metas that resolveNat will substitute into compound
	// expressions (or when pairing a hull meta with a fresh unsolved meta).
	if d := c.pinNatHullsIn(a, "", k, facts, span); d != nil {
		return d
	}
	if d := c.pinNatHullsIn(b, "", k, facts, span); d != nil {
		return d
	}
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
		if d := c.checkNatSkolemEscape(lvl, b, span); d != nil {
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
		if d := c.checkNatSkolemEscape(lvl, a, span); d != nil {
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

func (c *checker) pinNatHull(mv string, h *natHullState, target spec.NatExpr, k *staticEnv, facts []spec.Constraint, span spec.Span) *spec.Diag {
	if natMentions(target, mv) {
		return spec.NewDiag(spec.ErrBound, span, "cyclic Nat equation %s == %s", mv, target)
	}
	if d := c.pinNatHullsIn(target, mv, k, facts, span); d != nil {
		return d
	}
	target = c.resolveNat(target, k)
	if natMentions(target, mv) {
		return spec.NewDiag(spec.ErrBound, span, "cyclic Nat equation %s == %s", mv, target)
	}
	lvl := c.namedMetaLevel(mv)
	if d := c.checkNatSkolemEscape(lvl, target, span); d != nil {
		return d
	}
	if h.hasLower {
		if d := c.pinNatHullsIn(h.lower, mv, k, facts, span); d != nil {
			return d
		}
		lo := c.resolveNat(h.lower, k)
		if !lo.Equal(target) && !evalConstConstraint(spec.CLeq(lo, target)) {
			if _, ok, diag := c.proveConstraint(facts, spec.CLeq(lo, target), span); !ok {
				return diag
			}
		}
	}
	if h.hasUpper {
		if d := c.pinNatHullsIn(h.upper, mv, k, facts, span); d != nil {
			return d
		}
		hi := c.resolveNat(h.upper, k)
		if !target.Equal(hi) && !evalConstConstraint(spec.CLeq(target, hi)) {
			if _, ok, diag := c.proveConstraint(facts, spec.CLeq(target, hi), span); !ok {
				return diag
			}
		}
	}
	c.lowerNatMetas(target, lvl)
	h.pinned = true
	c.natMetaSol[mv] = target
	return nil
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
	if a.Equal(b) {
		return nil
	}
	var hA, hB *labelHullState
	if a.Kind == spec.LabelVar && isMetaName(a.Var) {
		if h := c.aux().labelHulls[a.Var]; h != nil && !h.pinned {
			hA = h
		}
	}
	if b.Kind == spec.LabelVar && isMetaName(b.Var) {
		if h := c.aux().labelHulls[b.Var]; h != nil && !h.pinned {
			hB = h
		}
	}
	if hA != nil && hB != nil {
		if a.Var == b.Var {
			return nil
		}
		if d := c.pinLabelHullsIn(c.lblMetaSol[a.Var], a.Var, span); d != nil {
			return d
		}
		if d := c.pinLabelHullsIn(c.lblMetaSol[b.Var], b.Var, span); d != nil {
			return d
		}
		target := c.resolveLabel(c.lblMetaSol[a.Var]).Meet(c.resolveLabel(c.lblMetaSol[b.Var]))
		if d := c.pinLabelHull(a.Var, hA, target, span); d != nil {
			return d
		}
		return c.pinLabelHull(b.Var, hB, target, span)
	}
	if hA != nil && !c.isUnsolvedSingleLabelMeta(b) {
		if d := c.pinLabelHullsIn(b, a.Var, span); d != nil {
			return d
		}
		return c.pinLabelHull(a.Var, hA, c.resolveLabel(b), span)
	}
	if hB != nil && !c.isUnsolvedSingleLabelMeta(a) {
		if d := c.pinLabelHullsIn(a, b.Var, span); d != nil {
			return d
		}
		return c.pinLabelHull(b.Var, hB, c.resolveLabel(a), span)
	}
	if d := c.pinLabelHullsIn(a, "", span); d != nil {
		return d
	}
	if d := c.pinLabelHullsIn(b, "", span); d != nil {
		return d
	}
	a = c.resolveLabel(a)
	b = c.resolveLabel(b)
	if a.Equal(b) {
		return nil
	}
	if a.Kind == spec.LabelVar && isMetaName(a.Var) {
		lvl := c.namedMetaLevel(a.Var)
		if d := c.checkLabelSkolemEscape(lvl, b, span); d != nil {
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
		if d := c.checkLabelSkolemEscape(lvl, a, span); d != nil {
			return d
		}
		c.lblMetaSol[b.Var] = a
		return nil
	}
	return spec.NewDiag(spec.ErrFlow, span, "label mismatch: %s vs %s", a, b)
}

func (c *checker) pinLabelHull(mv string, h *labelHullState, target spec.Label, span spec.Span) *spec.Diag {
	if d := c.pinLabelHullsIn(target, mv, span); d != nil {
		return d
	}
	target = c.resolveLabel(target)
	lvl := c.namedMetaLevel(mv)
	if d := c.checkLabelSkolemEscape(lvl, target, span); d != nil {
		return d
	}
	if h.hasSub {
		if d := c.pinLabelHullsIn(h.sub, mv, span); d != nil {
			return d
		}
		if !c.resolveLabel(h.sub).FlowsTo(target) {
			return spec.NewDiag(spec.ErrFlow, span, "information flow violation: cannot pin label %s to %s (must accept %s)", mv, target, h.sub)
		}
	}
	if h.hasSup {
		if d := c.pinLabelHullsIn(h.sup, mv, span); d != nil {
			return d
		}
		if !target.FlowsTo(c.resolveLabel(h.sup)) {
			return spec.NewDiag(spec.ErrFlow, span, "information flow violation: cannot pin label %s to %s (must flow to %s)", mv, target, h.sup)
		}
	}
	if target.Kind == spec.LabelVar && isMetaName(target.Var) {
		c.lowerNamedMetaLevel(target.Var, lvl)
	}
	h.pinned = true
	c.lblMetaSol[mv] = target
	return nil
}

func (c *checker) unifyScope(a, b spec.ScopeID, span spec.Span) *spec.Diag {
	a = c.resolveScope(a)
	b = c.resolveScope(b)
	if a == b || a == "" || b == "" {
		return nil
	}
	if isMetaName(string(a)) {
		lvl := c.namedMetaLevel(string(a))
		if d := c.checkNameSkolemEscape(lvl, string(b), string(b), span); d != nil {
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
		if d := c.checkNameSkolemEscape(lvl, string(a), string(a), span); d != nil {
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
		if d := c.checkNameSkolemEscape(lvl, b, b, span); d != nil {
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
		if d := c.checkNameSkolemEscape(lvl, a, a, span); d != nil {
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
		if d := c.checkEffSkolemEscape(lvl, b, span); d != nil {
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
		if d := c.checkEffSkolemEscape(lvl, a, span); d != nil {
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
		if d := c.checkEffSkolemEscape(c.namedMetaLevel(a.Tail), solA, span); d != nil {
			return d
		}
		if d := c.checkEffSkolemEscape(c.namedMetaLevel(b.Tail), solB, span); d != nil {
			return d
		}
		c.effMetaSol[a.Tail] = solA
		c.effMetaSol[b.Tail] = solB
		return nil
	}
	if isMetaName(a.Tail) && len(onlyA) == 0 {
		solA := spec.NewEffectRow(onlyB, b.Tail)
		if d := c.checkEffSkolemEscape(c.namedMetaLevel(a.Tail), solA, span); d != nil {
			return d
		}
		c.effMetaSol[a.Tail] = solA
		return nil
	}
	if isMetaName(b.Tail) && len(onlyB) == 0 {
		solB := spec.NewEffectRow(onlyA, a.Tail)
		if d := c.checkEffSkolemEscape(c.namedMetaLevel(b.Tail), solB, span); d != nil {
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
			if d := c.checkEffSkolemEscape(lvl, sol, span); d != nil {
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
