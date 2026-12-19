package spelling

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// alphaEnv assigns de Bruijn levels (0, 1, 2, ...) to bound static variables so
// alpha-equivalent declarations hash identically regardless of binder names,
// shadowing, or binder ordering swaps, without colliding with free names.
// It uses a persistent linked list so nested bind/bindAll avoid O(B^2) full-map copies.
type alphaNode struct {
	name   string
	level  uint64
	parent *alphaNode
}

type alphaEnv struct {
	head *alphaNode
	next uint64
}

func newAlphaEnv() alphaEnv { return alphaEnv{} }

func (e alphaEnv) bind(name string) alphaEnv {
	head := e.head
	if name != "" {
		head = &alphaNode{name: name, level: e.next, parent: head}
	}
	return alphaEnv{head: head, next: e.next + 1}
}

func (e alphaEnv) bindAll(binders []spec.Binder) alphaEnv {
	if len(binders) == 0 {
		return e
	}
	head := e.head
	next := e.next
	for _, b := range binders {
		if b.Name != "" {
			head = &alphaNode{name: b.Name, level: next, parent: head}
		}
		next++
	}
	return alphaEnv{head: head, next: next}
}

func (e alphaEnv) lookup(name string) (uint64, bool) {
	if name == "" {
		return 0, false
	}
	for cur := e.head; cur != nil; cur = cur.parent {
		if cur.name == name {
			return cur.level, true
		}
	}
	return 0, false
}

func (e alphaEnv) canonName(name string) spec.CanonNode {
	if idx, ok := e.lookup(name); ok {
		return spec.CList(spec.CText("bv"), spec.CUint(idx))
	}
	return spec.CList(spec.CText("fv"), spec.CText(name))
}

func (e alphaEnv) sortKey(name string) string {
	if idx, ok := e.lookup(name); ok {
		return "b:" + strconv.FormatUint(idx, 10)
	}
	return "f:" + name
}

// ComputeSourceDigest returns the lowercase hex SHA-256 of the exact source bytes,
// including comments and whitespace.
func ComputeSourceDigest(source []byte) string {
	sum := sha256.Sum256(source)
	return hex.EncodeToString(sum[:])
}

// ComputeTypeDigests returns per-declaration SHA-256 digests under fari/types/1.
func (r *Registry) ComputeTypeDigests(mod *spec.ModuleIR) (map[string]string, error) {
	if mod == nil {
		return map[string]string{}, nil
	}
	out := make(map[string]string, len(mod.Types)+len(mod.Records)+len(mod.Choices))
	for _, td := range mod.Types {
		env := newAlphaEnv().bindAll(td.Params)
		bodyNode, err := canonType(td.Body, env)
		if err != nil {
			return nil, fmt.Errorf("type digest %s: %w", td.ID, err)
		}
		node := spec.CList(
			spec.CText("type"),
			spec.CText(td.ID.Module),
			spec.CText(td.ID.Name),
			spec.CUint(td.ID.Lineage),
			boolCanon(td.Opaque),
			canonBinders(td.Params),
			bodyNode,
			canonPredSet(td.Derives),
		)
		h, err := spec.DomainHash(spec.DomainTypes, node)
		if err != nil {
			return nil, fmt.Errorf("type digest %s: %w", td.ID, err)
		}
		out[td.ID.String()] = h
	}
	for _, rec := range mod.Records {
		env := newAlphaEnv().bindAll(rec.Params)
		fields := make([]spec.CanonNode, len(rec.Fields))
		for i, f := range rec.Fields {
			ft, err := canonType(f.Type, env)
			if err != nil {
				return nil, fmt.Errorf("record digest %s field %s: %w", rec.ID, f.Name, err)
			}
			fields[i] = spec.CList(
				spec.CText(f.Name),
				spec.CUint(uint64(f.FieldID)),
				ft,
			)
		}
		node := spec.CList(
			spec.CText("record"),
			spec.CText(rec.ID.Module),
			spec.CText(rec.ID.Name),
			spec.CUint(rec.ID.Lineage),
			canonBinders(rec.Params),
			spec.CList(fields...),
			spec.CUint(uint64(rec.Use)),
			canonPredSet(rec.Derives),
		)
		h, err := spec.DomainHash(spec.DomainTypes, node)
		if err != nil {
			return nil, fmt.Errorf("record digest %s: %w", rec.ID, err)
		}
		out[rec.ID.String()] = h
	}
	for _, ch := range mod.Choices {
		env := newAlphaEnv().bindAll(ch.Params)
		variants := make([]spec.CanonNode, len(ch.Variants))
		for i, v := range ch.Variants {
			venv := env.bindAll(v.Exist)
			vfields := make([]spec.CanonNode, len(v.Fields))
			for j, f := range v.Fields {
				ft, err := canonType(f.Type, venv)
				if err != nil {
					return nil, fmt.Errorf("choice digest %s variant %s field %s: %w", ch.ID, v.Name, f.Name, err)
				}
				vfields[j] = spec.CList(
					spec.CText(f.Name),
					spec.CUint(uint64(f.FieldID)),
					ft,
				)
			}
			retArgs := make([]spec.CanonNode, len(v.RetArgs))
			for j, ra := range v.RetArgs {
				rn, err := canonStaticVal(ra, venv)
				if err != nil {
					return nil, fmt.Errorf("choice digest %s variant %s retArg %d: %w", ch.ID, v.Name, j, err)
				}
				retArgs[j] = rn
			}
			variants[i] = spec.CList(
				spec.CText(v.Name),
				spec.CUint(uint64(v.Tag)),
				canonBinders(v.Exist),
				spec.CList(vfields...),
				spec.CList(retArgs...),
			)
		}
		node := spec.CList(
			spec.CText("choice"),
			spec.CText(ch.ID.Module),
			spec.CText(ch.ID.Name),
			spec.CUint(ch.ID.Lineage),
			boolCanon(ch.IsGADT),
			canonBinders(ch.Params),
			spec.CList(variants...),
			spec.CUint(uint64(ch.Use)),
			canonPredSet(ch.Derives),
		)
		h, err := spec.DomainHash(spec.DomainTypes, node)
		if err != nil {
			return nil, fmt.Errorf("choice digest %s: %w", ch.ID, err)
		}
		out[ch.ID.String()] = h
	}
	return out, nil
}

// ComputeInterfaceDigest returns the deterministic SHA-256 under fari/interface/1.
// Alpha-numbers binders by declaration position, sorts sets, normalizes affine
// expressions, and omits source spans and comments (T09-04).
func (r *Registry) ComputeInterfaceDigest(mod *spec.ModuleIR) (string, error) {
	if mod == nil {
		return spec.DomainHash(spec.DomainInterface, spec.CList(spec.CText("empty")))
	}
	typeDigests, err := r.ComputeTypeDigests(mod)
	if err != nil {
		return "", err
	}
	tdEntries := make([]spec.CMapEntry, 0, len(typeDigests))
	for k, v := range typeDigests {
		tdEntries = append(tdEntries, spec.CMapEntry{Key: k, Val: spec.CText(v)})
	}
	tdMap, err := spec.CMap(tdEntries)
	if err != nil {
		return "", err
	}

	// Collect exported refrains sorted by name for determinism.
	exported := make([]spec.RefrainIR, 0, len(mod.Refrains))
	for _, rf := range mod.Refrains {
		if rf.Export {
			exported = append(exported, rf)
		}
	}
	sort.Slice(exported, func(i, j int) bool { return exported[i].Name < exported[j].Name })

	refNodes := make([]spec.CanonNode, len(exported))
	for i, rf := range exported {
		env := newAlphaEnv().bindAll(rf.Params)
		args := make([]spec.CanonNode, len(rf.Args))
		for j, a := range rf.Args {
			at, err := canonType(a.Type, env)
			if err != nil {
				return "", fmt.Errorf("interface refrain %s arg %d: %w", rf.Name, j, err)
			}
			args[j] = at
		}
		wheres, err := canonPredicates(rf.Where, env)
		if err != nil {
			return "", fmt.Errorf("interface refrain %s where: %w", rf.Name, err)
		}
		retNode, err := canonType(rf.Ret, env)
		if err != nil {
			return "", fmt.Errorf("interface refrain %s ret: %w", rf.Name, err)
		}
		depthNode := spec.CList(spec.CText("none"))
		if rf.Depth != nil {
			depthNode = spec.CList(spec.CText("some"), spec.CUint(*rf.Depth))
		}
		refNodes[i] = spec.CList(
			spec.CText(rf.Name),
			boolCanon(rf.IsDecision),
			canonBinders(rf.Params),
			wheres,
			spec.CList(args...),
			retNode,
			canonEffects(rf.Effects, env),
			depthNode,
			canonCostSummary(rf.Cost),
			canonControl(rf.Control, env),
		)
	}

	// Include exported protocols sorted by ID.
	protos := make([]spec.ProtocolDefIR, 0, len(mod.Protocols))
	for _, p := range mod.Protocols {
		if p.Export {
			protos = append(protos, p)
		}
	}
	sort.Slice(protos, func(i, j int) bool { return protos[i].ID.String() < protos[j].ID.String() })
	protoNodes := make([]spec.CanonNode, len(protos))
	for i, p := range protos {
		env := newAlphaEnv().bindAll(p.Params)
		tNodes := make([]spec.CanonNode, len(p.Transitions))
		for j, tr := range p.Transitions {
			pt, err := canonType(tr.Payload, env)
			if err != nil {
				return "", fmt.Errorf("interface protocol %s transition %d: %w", p.ID, j, err)
			}
			tNodes[j] = spec.CList(
				spec.CText(tr.From),
				boolCanon(tr.Deadline),
				spec.CText(tr.Sender),
				spec.CText(tr.Receiver),
				spec.CText(tr.Act),
				pt,
				spec.CText(tr.CodecID),
				spec.CText(tr.RefLabel),
				spec.CText(tr.To),
			)
		}
		protoNodes[i] = spec.CList(
			spec.CText(p.ID.Module),
			spec.CText(p.ID.Name),
			spec.CUint(p.ID.Lineage),
			canonBinders(p.Params),
			canonStringSet(p.Roles),
			spec.CList(tNodes...),
			canonStringSet(p.Terminals),
		)
	}

	root := spec.CList(
		spec.CText(mod.Module),
		tdMap,
		spec.CList(refNodes...),
		spec.CList(protoNodes...),
	)
	return spec.DomainHash(spec.DomainInterface, root)
}

func boolCanon(b bool) spec.CanonNode {
	if b {
		return spec.CUint(1)
	}
	return spec.CUint(0)
}

func canonKind(k spec.Kind) spec.CanonNode {
	return spec.CList(spec.CUint(uint64(k.Tag)), spec.CText(k.Protocol))
}

func canonBinders(binders []spec.Binder) spec.CanonNode {
	ch := make([]spec.CanonNode, len(binders))
	for i, b := range binders {
		ch[i] = spec.CList(spec.CUint(uint64(i)), canonKind(b.Kind))
	}
	return spec.CList(ch...)
}

func canonStringSet(items []string) spec.CanonNode {
	if len(items) == 0 {
		return spec.CList()
	}
	cp := append([]string(nil), items...)
	sort.Strings(cp)
	out := make([]spec.CanonNode, 0, len(cp))
	for i, s := range cp {
		if i > 0 && s == cp[i-1] {
			continue
		}
		out = append(out, spec.CText(s))
	}
	return spec.CList(out...)
}

func canonPredSet(preds map[spec.PredicateKind]bool) spec.CanonNode {
	keys := make([]string, 0, len(preds))
	for k, ok := range preds {
		if ok {
			keys = append(keys, string(k))
		}
	}
	sort.Strings(keys)
	ch := make([]spec.CanonNode, len(keys))
	for i, k := range keys {
		ch[i] = spec.CText(k)
	}
	return spec.CList(ch...)
}

func canonDim(d spec.Dim, env alphaEnv) spec.CanonNode {
	entries := make([]spec.DimEntry, 0, len(d.Entries)+1)
	entries = append(entries, d.Entries...)
	if d.Var != "" {
		entries = append(entries, spec.DimEntry{Base: "$" + d.Var, Exp: 1})
	}
	norm := spec.NormalizeDim(entries)
	type dimItem struct {
		key  string
		node spec.CanonNode
	}
	items := make([]dimItem, len(norm.Entries))
	for i, e := range norm.Entries {
		if strings.HasPrefix(e.Base, "$") {
			name := e.Base[1:]
			items[i] = dimItem{
				key:  "v:" + env.sortKey(name),
				node: spec.CList(spec.CText("dim_var"), env.canonName(name), spec.CInt(int64(e.Exp))),
			}
		} else {
			items[i] = dimItem{
				key:  "c:" + e.Base,
				node: spec.CList(spec.CText("dim_base"), spec.CText(e.Base), spec.CInt(int64(e.Exp))),
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	ch := make([]spec.CanonNode, 0, 1+len(items))
	ch = append(ch, spec.CText("dim"))
	for _, it := range items {
		ch = append(ch, it.node)
	}
	return spec.CList(ch...)
}

func canonLabel(l spec.Label, env alphaEnv) spec.CanonNode {
	switch l.Kind {
	case spec.LabelPublic:
		return spec.CList(spec.CText("label_public"))
	case spec.LabelNoReaders:
		return spec.CList(spec.CText("label_none"))
	case spec.LabelVar:
		return spec.CList(spec.CText("label_var"), env.canonName(l.Var))
	default:
		norm := spec.SetLabel(l.Readers...)
		if norm.Kind != spec.LabelSet {
			return canonLabel(norm, env)
		}
		type rItem struct {
			key  string
			node spec.CanonNode
		}
		items := make([]rItem, len(norm.Readers))
		for i, r := range norm.Readers {
			items[i] = rItem{key: env.sortKey(r), node: env.canonName(r)}
		}
		sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
		ch := make([]spec.CanonNode, 0, 1+len(items))
		ch = append(ch, spec.CText("label_set"))
		for _, it := range items {
			ch = append(ch, it.node)
		}
		return spec.CList(ch...)
	}
}

func canonNatExpr(n spec.NatExpr, env alphaEnv) spec.CanonNode {
	norm := spec.NormalizeNat(n.Const, n.Terms)
	type termItem struct {
		key  string
		node spec.CanonNode
	}
	items := make([]termItem, len(norm.Terms))
	for i, term := range norm.Terms {
		items[i] = termItem{
			key:  env.sortKey(term.Var),
			node: spec.CList(env.canonName(term.Var), spec.CBigInt(term.Coeff)),
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	terms := make([]spec.CanonNode, len(items))
	for i, it := range items {
		terms[i] = it.node
	}
	return spec.CList(spec.CText("nat"), spec.CBigInt(norm.Const), spec.CList(terms...))
}

func canonEffects(e spec.EffectRow, env alphaEnv) spec.CanonNode {
	norm := spec.NewEffectRow(e.Items, e.Tail)
	type effItem struct {
		kind     spec.EffectKind
		idxKey   string
		idxNode  spec.CanonNode
		hasIndex bool
	}
	items := make([]effItem, len(norm.Items))
	for i, it := range norm.Items {
		if it.Index == "" {
			items[i] = effItem{kind: it.Kind}
		} else {
			items[i] = effItem{
				kind:     it.Kind,
				idxKey:   env.sortKey(it.Index),
				idxNode:  env.canonName(it.Index),
				hasIndex: true,
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].kind != items[j].kind {
			return items[i].kind < items[j].kind
		}
		if items[i].hasIndex != items[j].hasIndex {
			return !items[i].hasIndex
		}
		return items[i].idxKey < items[j].idxKey
	})
	nodes := make([]spec.CanonNode, 0, len(items))
	for i, it := range items {
		if i > 0 && it.kind == items[i-1].kind && it.hasIndex == items[i-1].hasIndex && it.idxKey == items[i-1].idxKey {
			continue
		}
		if !it.hasIndex {
			nodes = append(nodes, spec.CList(spec.CText(string(it.kind)), spec.CText("")))
		} else {
			nodes = append(nodes, spec.CList(spec.CText(string(it.kind)), it.idxNode))
		}
	}
	var tailNode spec.CanonNode
	if norm.Tail == "" {
		tailNode = spec.CText("")
	} else {
		tailNode = env.canonName(norm.Tail)
	}
	return spec.CList(spec.CText("eff"), spec.CList(nodes...), tailNode)
}

func canonCostSummary(cs spec.CostSummary) spec.CanonNode {
	return spec.CList(
		spec.CText("cost"),
		canonBigIntMap(cs.Cumulative),
		canonBigIntMap(cs.DeltaLow),
		canonBigIntMap(cs.DeltaHigh),
		canonBigIntMap(cs.Peak),
		spec.CUint(cs.Depth),
	)
}

func canonBigIntMap(m map[string]*big.Int) spec.CanonNode {
	if len(m) == 0 {
		return spec.CList()
	}
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v != nil && v.Sign() != 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	ch := make([]spec.CanonNode, len(keys))
	for i, k := range keys {
		ch[i] = spec.CList(spec.CText(k), spec.CBigInt(m[k]))
	}
	return spec.CList(ch...)
}

func canonControl(c spec.ControlSummary, env alphaEnv) spec.CanonNode {
	return spec.CList(
		spec.CText("control"),
		canonLabel(c.CaptureLabel, env),
		canonLabel(c.RequiredSink, env),
		boolCanon(c.HasLatentSink),
		boolCanon(c.InActorHandler),
		boolCanon(c.ReadsPrevious),
		boolCanon(c.SendsMessage),
	)
}

func canonConstraint(c spec.Constraint, env alphaEnv) spec.CanonNode {
	ch := make([]spec.CanonNode, len(c.Children))
	for i, sub := range c.Children {
		ch[i] = canonConstraint(sub, env)
	}
	return spec.CList(
		spec.CText("con"),
		spec.CUint(uint64(c.Tag)),
		canonNatExpr(c.Left, env),
		canonNatExpr(c.Right, env),
		spec.CInt(c.Mod),
		spec.CInt(c.Rem),
		spec.CList(ch...),
	)
}

func canonPredicate(p spec.Predicate, env alphaEnv) (spec.CanonNode, error) {
	if p.Constraint != nil {
		return spec.CList(
			spec.CText("arith"),
			canonConstraint(*p.Constraint, env),
		), nil
	}
	ta, err := canonType(p.TypeArg, env)
	if err != nil {
		return spec.CanonNode{}, err
	}
	var rowNode spec.CanonNode
	if p.RowVar == "" {
		rowNode = spec.CText("")
	} else {
		rowNode = env.canonName(p.RowVar)
	}
	return spec.CList(
		spec.CText(string(p.Kind)),
		ta,
		rowNode,
		spec.CText(p.Field),
	), nil
}

func canonPredicates(preds []spec.Predicate, env alphaEnv) (spec.CanonNode, error) {
	if len(preds) == 0 {
		return spec.CList(), nil
	}
	type encNode struct {
		raw  []byte
		node spec.CanonNode
	}
	items := make([]encNode, len(preds))
	for i, p := range preds {
		n, err := canonPredicate(p, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		raw, err := n.Encode()
		if err != nil {
			return spec.CanonNode{}, err
		}
		items[i] = encNode{raw: raw, node: n}
	}
	sort.Slice(items, func(i, j int) bool { return bytes.Compare(items[i].raw, items[j].raw) < 0 })
	out := make([]spec.CanonNode, 0, len(items))
	for i, it := range items {
		if i > 0 && bytes.Equal(it.raw, items[i-1].raw) {
			continue
		}
		out = append(out, it.node)
	}
	return spec.CList(out...), nil
}

func canonStaticVal(a spec.StaticVal, env alphaEnv) (spec.CanonNode, error) {
	switch a.Kind.Tag {
	case spec.KindType, spec.KindData:
		tn, err := canonType(a.Type, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("sv_type"), canonKind(a.Kind), tn), nil
	case spec.KindNat:
		return spec.CList(spec.CText("sv_nat"), canonNatExpr(a.Nat, env)), nil
	case spec.KindDim:
		return spec.CList(spec.CText("sv_dim"), canonDim(a.Dim, env)), nil
	case spec.KindRow:
		if a.Row == nil {
			return spec.CList(spec.CText("sv_row"), spec.CList(spec.CText("nil"))), nil
		}
		rn, err := canonType(a.Row, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("sv_row"), rn), nil
	case spec.KindEffects:
		return spec.CList(spec.CText("sv_eff"), canonEffects(a.Effects, env)), nil
	case spec.KindLabel:
		return spec.CList(spec.CText("sv_label"), canonLabel(a.Label, env)), nil
	case spec.KindScope:
		return spec.CList(spec.CText("sv_scope"), env.canonName(string(a.Scope))), nil
	case spec.KindState:
		return spec.CList(spec.CText("sv_state"), canonKind(a.Kind), env.canonName(a.State)), nil
	default:
		return spec.CList(spec.CText("sv_other"), canonKind(a.Kind), spec.CText(a.String())), nil
	}
}

func canonType(t spec.Type, env alphaEnv) (spec.CanonNode, error) {
	t = spec.Deref(t)
	if t == nil {
		return spec.CList(spec.CText("nil")), nil
	}
	switch x := t.(type) {
	case *spec.TVar:
		return spec.CList(spec.CText("var"), env.canonName(x.Name), canonKind(x.Kind)), nil
	case *spec.TMeta:
		return spec.CList(spec.CText("meta"), spec.CInt(int64(x.ID)), canonKind(x.Kind)), nil
	case *spec.TPrim:
		return spec.CList(spec.CText("prim"), spec.CText(x.String())), nil
	case *spec.TQuantity:
		return spec.CList(spec.CText("qty"), canonDim(x.Dim, env), canonNatExpr(x.Low, env), canonNatExpr(x.High, env)), nil
	case *spec.TFin:
		return spec.CList(spec.CText("fin"), canonNatExpr(x.N, env)), nil
	case *spec.TSeq:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("seq"), en, canonNatExpr(x.Low, env), canonNatExpr(x.High, env)), nil
	case *spec.TBytes:
		return spec.CList(spec.CText("bytes"), spec.CUint(uint64(x.Kind)), canonNatExpr(x.Low, env), canonNatExpr(x.High, env)), nil
	case *spec.TTuple:
		ch := make([]spec.CanonNode, len(x.Elems))
		for i, e := range x.Elems {
			en, err := canonType(e, env)
			if err != nil {
				return spec.CanonNode{}, err
			}
			ch[i] = en
		}
		return spec.CList(spec.CText("tuple"), spec.CList(ch...)), nil
	case *spec.TRecord:
		fs := make([]spec.RowField, len(x.Fields))
		copy(fs, x.Fields)
		sort.Slice(fs, func(i, j int) bool { return fs[i].Name < fs[j].Name })
		ch := make([]spec.CanonNode, len(fs))
		for i, f := range fs {
			fn, err := canonType(f.Type, env)
			if err != nil {
				return spec.CanonNode{}, err
			}
			ch[i] = spec.CList(spec.CText(f.Name), fn)
		}
		var tailNode spec.CanonNode
		switch {
		case x.Tail != "":
			tailNode = env.canonName(x.Tail)
		case x.TailID > 0:
			tailNode = spec.CList(spec.CText("rt"), spec.CInt(int64(x.TailID)))
		default:
			tailNode = spec.CText("")
		}
		return spec.CList(spec.CText("record"), spec.CList(ch...), tailNode), nil
	case *spec.TOption:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("option"), en), nil
	case *spec.TResult:
		on, err := canonType(x.Ok, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		en, err := canonType(x.Err, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("result"), on, en), nil
	case *spec.TNominal:
		args := make([]spec.CanonNode, len(x.Args))
		for i, a := range x.Args {
			an, err := canonStaticVal(a, env)
			if err != nil {
				return spec.CanonNode{}, err
			}
			args[i] = an
		}
		return spec.CList(
			spec.CText("nominal"),
			spec.CText(x.ID.Module),
			spec.CText(x.ID.Name),
			spec.CUint(x.ID.Lineage),
			boolCanon(x.Opaque),
			spec.CList(args...),
		), nil
	case *spec.TFn:
		ps := make([]spec.CanonNode, len(x.Params))
		for i, p := range x.Params {
			pn, err := canonType(p, env)
			if err != nil {
				return spec.CanonNode{}, err
			}
			ps[i] = pn
		}
		rn, err := canonType(x.Ret, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		var costNode spec.CanonNode
		if x.CostVar == "" {
			costNode = spec.CText("")
		} else {
			costNode = env.canonName(x.CostVar)
		}
		return spec.CList(
			spec.CText("fn"),
			boolCanon(x.Once),
			spec.CList(ps...),
			rn,
			canonEffects(x.Effects, env),
			canonControl(x.Control, env),
			costNode,
		), nil
	case *spec.TExists:
		innerEnv := env.bind(x.Binder.Name)
		wheres, err := canonPredicates(x.Where, innerEnv)
		if err != nil {
			return spec.CanonNode{}, err
		}
		bn, err := canonType(x.Body, innerEnv)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("exists"), canonKind(x.Binder.Kind), wheres, bn), nil
	case *spec.TLabeled:
		in, err := canonType(x.Inner, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("labeled"), in, canonLabel(x.Label, env)), nil
	case *spec.TIndex:
		kn, err := canonType(x.Key, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		vn, err := canonType(x.Value, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("index"), kn, vn, canonNatExpr(x.Cap, env)), nil
	case *spec.TSet:
		kn, err := canonType(x.Key, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("set"), kn, canonNatExpr(x.Cap, env)), nil
	case *spec.TTree:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("tree"), en, canonNatExpr(x.Depth, env), canonNatExpr(x.Nodes, env)), nil
	case *spec.TInstant:
		return spec.CList(spec.CText("instant"), env.canonName(string(x.Clock))), nil
	case *spec.TRef:
		return spec.CList(spec.CText("ref"), env.canonName(string(x.Circuit)), env.canonName(x.FrameID), spec.CText(x.Sender), spec.CText(x.Kind), canonNatExpr(x.Low, env), canonNatExpr(x.High, env)), nil
	case *spec.TAnswer:
		return spec.CList(spec.CText("answer"), env.canonName(string(x.Circuit)), env.canonName(x.FrameID), spec.CText(x.Peer)), nil
	case *spec.TTail:
		return spec.CList(spec.CText("tail"), env.canonName(string(x.Circuit)), spec.CText(x.Sender), env.canonName(x.FrameID), canonNatExpr(x.AccLen, env)), nil
	case *spec.TEndpoint:
		return spec.CList(spec.CText("endpoint"), env.canonName(string(x.Circuit)), spec.CText(x.Protocol), spec.CText(x.Role), env.canonName(x.State)), nil
	case *spec.TActor:
		return spec.CList(spec.CText("actor"), env.canonName(string(x.Mesh)), spec.CText(x.Role), spec.CText(x.Mode)), nil
	case *spec.TTicket:
		pn, err := canonType(x.Payload, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("ticket"), env.canonName(string(x.Mesh)), env.canonName(x.ID), spec.CText(x.From), spec.CText(x.To), pn), nil
	case *spec.TRound:
		pn, err := canonType(x.Payload, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("round"), env.canonName(string(x.Mesh)), env.canonName(x.ID), spec.CText(x.From), spec.CText(x.Pool), canonNatExpr(x.N, env), pn), nil
	case *spec.TReply:
		pn, err := canonType(x.Payload, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("reply"), env.canonName(string(x.Mesh)), env.canonName(x.ID), spec.CText(x.From), spec.CText(x.To), pn), nil
	case *spec.TTally:
		return spec.CList(spec.CText("tally"), env.canonName(string(x.RoundID)), canonNatExpr(x.N, env)), nil
	case *spec.TPermit:
		return spec.CList(spec.CText("permit"), spec.CText(x.Kind), env.canonName(string(x.Scope)), boolCanon(x.Reusable), canonLabel(x.Audience, env)), nil
	case *spec.TWriter:
		return spec.CList(spec.CText("writer"), env.canonName(string(x.Scope))), nil
	case *spec.TOwner:
		return spec.CList(spec.CText("owner"), env.canonName(string(x.Scope))), nil
	case *spec.TStart:
		return spec.CList(spec.CText("start"), env.canonName(string(x.Scope))), nil
	case *spec.TProposal:
		return spec.CList(spec.CText("proposal"), env.canonName(string(x.Scope))), nil
	case *spec.THead:
		return spec.CList(spec.CText("head"), env.canonName(string(x.Scope))), nil
	case *spec.TCredential:
		return spec.CList(spec.CText("credential"), env.canonName(string(x.Scope))), nil
	case *spec.TReservation:
		return spec.CList(spec.CText("reservation"), env.canonName(string(x.PlanID)), spec.CUint(x.Cap)), nil
	case *spec.TSnapshot:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("snapshot"), env.canonName(string(x.Scope)), env.canonName(x.Rev), en), nil
	case *spec.TPatch:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("patch"), env.canonName(string(x.Scope)), env.canonName(x.From), env.canonName(x.To), en), nil
	case *spec.TEvent:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("event"), env.canonName(string(x.Scope)), env.canonName(x.ID), en), nil
	case *spec.TAudio:
		return spec.CList(spec.CText("audio"), spec.CText(x.Kind), canonNatExpr(x.Rate, env), canonNatExpr(x.Channels, env), canonNatExpr(x.Frames, env)), nil
	case *spec.TCodec:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		an, err := canonType(x.Alphabet, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("codec"), en, an, canonNatExpr(x.Low, env), canonNatExpr(x.High, env), spec.CText(x.DescID)), nil
	case *spec.TPreserved:
		en, err := canonType(x.Elem, env)
		if err != nil {
			return spec.CanonNode{}, err
		}
		return spec.CList(spec.CText("preserved"), en, spec.CText(x.DescID)), nil
	case *spec.TDecodedEvent:
		return spec.CList(spec.CText("decoded_event"), spec.CText(x.Kind)), nil
	case *spec.TSimulatedReceipt:
		return spec.CList(spec.CText("simulated_receipt"), spec.CText(x.Kind)), nil
	default:
		return spec.CList(spec.CText("other"), spec.CText(t.String())), nil
	}
}
