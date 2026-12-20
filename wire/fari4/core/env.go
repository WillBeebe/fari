package core

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// checker holds all module-level and elaboration state during Check().
type checker struct {
	file *spec.File
	deps spec.CheckerDeps
	prof spec.Profile
	mod  *spec.ModuleIR

	diags spec.DiagList

	// Counters for fresh metas, origins, scopes, skolems, proofs, frames.
	nextMeta     int
	nextRowMeta  int
	nextOrigin   int
	nextScope    int
	nextSkolem   int
	nextProof    int
	nextFrame    int
	nextLineage  uint64
	typeNodes    int
	instances    int
	instanceSeen map[string]bool

	// Lexical existential skolem depth tracking for unification escape prevention.
	skolemDepth     int
	skolemLevels    map[string]int
	metaLevels      map[int]int
	namedMetaLevels map[string]int
	rowMetaLevels   map[int]int

	// Module symbol tables.
	typeDecls     map[string]*spec.TypeDecl
	recordDecls   map[string]*spec.RecordDecl
	choiceDecls   map[string]*spec.ChoiceDecl
	protocolDecls map[string]*spec.ProtocolDecl
	refrainDecls  map[string]*spec.RefrainDecl
	inputDecls    map[string]*spec.InputDecl
	poolDecls     map[string]*spec.PoolDecl
	actorDecls    map[string]*spec.ActorDecl
	phrases       map[string][]string

	// Resolved IR declarations indexed by name.
	typeDefs     map[string]*spec.TypeDefIR
	recordDefs   map[string]*spec.RecordDefIR
	choiceDefs   map[string]*spec.ChoiceDefIR
	protocolDefs map[string]*spec.ProtocolDefIR
	refrainSigs  map[string]*refrainSig
	imports      []spec.RefrainIR
	inputTypes   map[string]spec.Type

	// Constructor lookup: variantName -> list of owning choices (unqualified resolution).
	ctorIndex map[string][]*ctorEntry

	// Alias expansion tracking (cycle detection + nesting cap).
	aliasExpanding map[string]bool

	// Global/module-level collected actor sends for mesh admission.
	actorSends   []spec.ActorSendSpec
	pendingQueue map[string]uint64

	// Unification side-tables for row tails, nat metas, effect metas, label metas.
	rowMetaSol  map[int]*spec.TRecord
	rowLacks    map[string]map[string]bool // row var name -> lacked labels
	rowMetaLack map[int]map[string]bool    // row meta ID -> lacked labels
	natMetaSol  map[string]spec.NatExpr    // "?n1" -> solved NatExpr
	effMetaSol  map[string]spec.EffectRow  // "?e1" -> solved EffectRow
	lblMetaSol  map[string]spec.Label      // "?l1" -> solved Label
	dimMetaSol  map[string]spec.Dim        // "?d1" -> solved Dim
	scpMetaSol  map[string]spec.ScopeID    // "?s1" -> solved ScopeID
	stMetaSol   map[string]string          // "?t1" -> solved State

	// Explain report accumulators.
	ownershipEvents []spec.OwnershipEvent
	coverageSums    []spec.CoverageSummary
	explainDims     map[string]string
	explainEffects  map[string]string
	explainCosts    map[string]string

	// Proof certificate store.
	proofs    []spec.ProofCert
	proofByID map[string]spec.ProofCert

	// Call graph edges for recursion & higher-order cycle checking.
	callEdges    map[string]map[string]spec.Span
	selfCalls    map[string][]selfCallInfo
	inActorRole  string // nonempty when checking an actor handler
	inActorMode  string // "serial" or "threaded"
	currentFn    string
	currentFnSig *refrainSig
}

type selfCallInfo struct {
	TypeArgs []spec.StaticVal
	Span     spec.Span
}

type ctorEntry struct {
	Choice  *spec.ChoiceDefIR
	Variant *spec.VariantIR
}

type refrainSig struct {
	Name       string
	Export     bool
	IsDecision bool
	Params     []spec.Binder
	Where      []spec.Predicate
	Args       []spec.ParamIR
	Ret        spec.Type
	Effects    spec.EffectRow
	Depth      *uint64
	Span       spec.Span
}

// staticEnv holds kinded static binders (K) and local GADT type/nat equalities.
type staticEnv struct {
	binders   map[string]spec.Binder
	skolems   map[string]spec.Kind
	preds     map[string]map[spec.PredicateKind]bool
	lacks     map[string]map[string]bool
	typeEqs   map[string]spec.Type    // local GADT type equalities (var -> type)
	natEqs    map[string]spec.NatExpr // local GADT nat equalities
	skAliases map[string]string       // surface open static name -> freshened skolem
	scopes    map[spec.ScopeID]bool   // active lexical scopes
	protocols map[string]*spec.ProtocolDefIR
}

func newStaticEnv(protos map[string]*spec.ProtocolDefIR) *staticEnv {
	return &staticEnv{
		binders:   map[string]spec.Binder{},
		skolems:   map[string]spec.Kind{},
		preds:     map[string]map[spec.PredicateKind]bool{},
		lacks:     map[string]map[string]bool{},
		typeEqs:   map[string]spec.Type{},
		natEqs:    map[string]spec.NatExpr{},
		skAliases: map[string]string{},
		scopes:    map[spec.ScopeID]bool{},
		protocols: protos,
	}
}

func (k *staticEnv) clone() *staticEnv {
	out := &staticEnv{
		binders:   make(map[string]spec.Binder, len(k.binders)),
		skolems:   make(map[string]spec.Kind, len(k.skolems)),
		preds:     make(map[string]map[spec.PredicateKind]bool, len(k.preds)),
		lacks:     make(map[string]map[string]bool, len(k.lacks)),
		typeEqs:   make(map[string]spec.Type, len(k.typeEqs)),
		natEqs:    make(map[string]spec.NatExpr, len(k.natEqs)),
		skAliases: make(map[string]string, len(k.skAliases)),
		scopes:    make(map[spec.ScopeID]bool, len(k.scopes)),
		protocols: k.protocols,
	}
	for n, b := range k.binders {
		out.binders[n] = b
	}
	for n, kd := range k.skolems {
		out.skolems[n] = kd
	}
	for n, pm := range k.preds {
		cp := make(map[spec.PredicateKind]bool, len(pm))
		for pk, v := range pm {
			cp[pk] = v
		}
		out.preds[n] = cp
	}
	for n, lm := range k.lacks {
		cp := make(map[string]bool, len(lm))
		for f, v := range lm {
			cp[f] = v
		}
		out.lacks[n] = cp
	}
	for n, ty := range k.typeEqs {
		out.typeEqs[n] = ty
	}
	for n, ne := range k.natEqs {
		out.natEqs[n] = ne
	}
	for n, sk := range k.skAliases {
		out.skAliases[n] = sk
	}
	for s, v := range k.scopes {
		out.scopes[s] = v
	}
	return out
}

func (k *staticEnv) addBinder(b spec.Binder) {
	k.binders[b.Name] = b
	if b.Kind.Tag == spec.KindData {
		k.addPred(b.Name, spec.PredData)
	}
	if b.Kind.Tag == spec.KindScope {
		k.scopes[spec.ScopeID(b.Name)] = true
	}
}

func (k *staticEnv) addPred(typeVar string, pred spec.PredicateKind) {
	if k.preds[typeVar] == nil {
		k.preds[typeVar] = map[spec.PredicateKind]bool{}
	}
	k.preds[typeVar][pred] = true
	switch pred {
	case spec.PredData:
		k.preds[typeVar][spec.PredCopy] = true
		k.preds[typeVar][spec.PredDrop] = true
	case spec.PredCopy:
		k.preds[typeVar][spec.PredDrop] = true
	case spec.PredOrd:
		k.preds[typeVar][spec.PredEq] = true
	}
}

func (k *staticEnv) addLacks(rowVar, field string) {
	if k.lacks[rowVar] == nil {
		k.lacks[rowVar] = map[string]bool{}
	}
	k.lacks[rowVar][field] = true
}

func (k *staticEnv) lookupVar(name string) (spec.Binder, bool) {
	if k == nil {
		return spec.Binder{}, false
	}
	if mapped := k.resolveSkolemName(name); mapped != name {
		if b, ok := k.binders[mapped]; ok {
			return b, true
		}
	}
	b, ok := k.binders[name]
	return b, ok
}

func (k *staticEnv) resolveSkolemName(name string) string {
	if k == nil || name == "" {
		return name
	}
	if sk, ok := k.skAliases[name]; ok {
		return sk
	}
	return name
}

func newChecker(file *spec.File, deps spec.CheckerDeps, prof spec.Profile) *checker {
	p := effectiveProfile(prof)
	modName := "main"
	var src *spec.SourceFile
	if file != nil {
		if file.Module != "" {
			modName = file.Module
		}
		src = file.Source
	}
	return &checker{
		file: file,
		deps: deps,
		prof: p,
		mod: &spec.ModuleIR{
			Module:    modName,
			Source:    src,
			Profile:   p,
			Phrases:   map[string][]string{},
			CallGraph: map[string][]string{},
		},
		instanceSeen:    map[string]bool{},
		skolemLevels:    map[string]int{},
		metaLevels:      map[int]int{},
		namedMetaLevels: map[string]int{},
		rowMetaLevels:   map[int]int{},
		typeDecls:      map[string]*spec.TypeDecl{},
		recordDecls:    map[string]*spec.RecordDecl{},
		choiceDecls:    map[string]*spec.ChoiceDecl{},
		protocolDecls:  map[string]*spec.ProtocolDecl{},
		refrainDecls:   map[string]*spec.RefrainDecl{},
		inputDecls:     map[string]*spec.InputDecl{},
		poolDecls:      map[string]*spec.PoolDecl{},
		actorDecls:     map[string]*spec.ActorDecl{},
		phrases:        map[string][]string{},
		typeDefs:       map[string]*spec.TypeDefIR{},
		recordDefs:     map[string]*spec.RecordDefIR{},
		choiceDefs:     map[string]*spec.ChoiceDefIR{},
		protocolDefs:   map[string]*spec.ProtocolDefIR{},
		refrainSigs:    map[string]*refrainSig{},
		inputTypes:     map[string]spec.Type{},
		ctorIndex:      map[string][]*ctorEntry{},
		aliasExpanding: map[string]bool{},
		pendingQueue:   map[string]uint64{},
		rowMetaSol:     map[int]*spec.TRecord{},
		rowLacks:       map[string]map[string]bool{},
		rowMetaLack:    map[int]map[string]bool{},
		natMetaSol:     map[string]spec.NatExpr{},
		effMetaSol:     map[string]spec.EffectRow{},
		lblMetaSol:     map[string]spec.Label{},
		dimMetaSol:     map[string]spec.Dim{},
		scpMetaSol:     map[string]spec.ScopeID{},
		stMetaSol:      map[string]string{},
		explainDims:    map[string]string{},
		explainEffects: map[string]string{},
		explainCosts:   map[string]string{},
		proofByID:      map[string]spec.ProofCert{},
		callEdges:      map[string]map[string]spec.Span{},
		selfCalls:      map[string][]selfCallInfo{},
	}
}

func (c *checker) addDiag(d *spec.Diag) {
	if d != nil {
		c.diags.Add(d)
	}
}

func (c *checker) addDiags(ds []*spec.Diag) {
	for _, d := range ds {
		c.addDiag(d)
	}
}

func (c *checker) freshMeta(k spec.Kind) *spec.TMeta {
	c.nextMeta++
	if c.metaLevels != nil {
		c.metaLevels[c.nextMeta] = c.skolemDepth
	}
	return &spec.TMeta{ID: c.nextMeta, Kind: k}
}

func (c *checker) freshRowMeta() int {
	c.nextRowMeta++
	if c.rowMetaLevels != nil {
		c.rowMetaLevels[c.nextRowMeta] = c.skolemDepth
	}
	return c.nextRowMeta
}

func (c *checker) freshNatMeta() string {
	c.nextMeta++
	name := fmt.Sprintf("?n%d", c.nextMeta)
	if c.namedMetaLevels != nil {
		c.namedMetaLevels[name] = c.skolemDepth
	}
	return name
}

func (c *checker) freshEffMeta() string {
	c.nextMeta++
	name := fmt.Sprintf("?e%d", c.nextMeta)
	if c.namedMetaLevels != nil {
		c.namedMetaLevels[name] = c.skolemDepth
	}
	return name
}

func (c *checker) freshLabelMeta() string {
	c.nextMeta++
	name := fmt.Sprintf("?l%d", c.nextMeta)
	if c.namedMetaLevels != nil {
		c.namedMetaLevels[name] = c.skolemDepth
	}
	return name
}

func (c *checker) freshDimMeta() string {
	c.nextMeta++
	name := fmt.Sprintf("?d%d", c.nextMeta)
	if c.namedMetaLevels != nil {
		c.namedMetaLevels[name] = c.skolemDepth
	}
	return name
}

func (c *checker) freshScopeMeta() spec.ScopeID {
	c.nextMeta++
	name := fmt.Sprintf("?s%d", c.nextMeta)
	if c.namedMetaLevels != nil {
		c.namedMetaLevels[name] = c.skolemDepth
	}
	return spec.ScopeID(name)
}

func (c *checker) freshStateMeta() string {
	c.nextMeta++
	name := fmt.Sprintf("?t%d", c.nextMeta)
	if c.namedMetaLevels != nil {
		c.namedMetaLevels[name] = c.skolemDepth
	}
	return name
}

func (c *checker) registerSkolem(name string, level int) {
	if c.skolemLevels != nil && name != "" {
		c.skolemLevels[name] = level
	}
}

func (c *checker) metaLevel(id int) int {
	if c.metaLevels == nil {
		return c.skolemDepth
	}
	if lvl, ok := c.metaLevels[id]; ok {
		return lvl
	}
	return c.skolemDepth
}

func (c *checker) lowerMetaLevel(id, maxLvl int) {
	if c.metaLevels == nil {
		return
	}
	if cur, ok := c.metaLevels[id]; !ok || maxLvl < cur {
		c.metaLevels[id] = maxLvl
	}
}

func (c *checker) namedMetaLevel(name string) int {
	if c.namedMetaLevels == nil {
		return c.skolemDepth
	}
	if lvl, ok := c.namedMetaLevels[name]; ok {
		return lvl
	}
	return c.skolemDepth
}

func (c *checker) lowerNamedMetaLevel(name string, maxLvl int) {
	if c.namedMetaLevels == nil || name == "" {
		return
	}
	if cur, ok := c.namedMetaLevels[name]; !ok || maxLvl < cur {
		c.namedMetaLevels[name] = maxLvl
	}
}

func (c *checker) rowMetaLevel(id int) int {
	if c.rowMetaLevels == nil {
		return c.skolemDepth
	}
	if lvl, ok := c.rowMetaLevels[id]; ok {
		return lvl
	}
	return c.skolemDepth
}

func (c *checker) lowerRowMetaLevel(id, maxLvl int) {
	if c.rowMetaLevels == nil {
		return
	}
	if cur, ok := c.rowMetaLevels[id]; !ok || maxLvl < cur {
		c.rowMetaLevels[id] = maxLvl
	}
}

func (c *checker) freshOrigin(prefix string) spec.OriginID {
	c.nextOrigin++
	if prefix == "" {
		prefix = "orig"
	}
	return spec.OriginID(fmt.Sprintf("%s#%d", prefix, c.nextOrigin))
}

func (c *checker) freshScope(prefix string) spec.ScopeID {
	c.nextScope++
	if prefix == "" {
		prefix = "scope"
	}
	return spec.ScopeID(fmt.Sprintf("%s#%d", prefix, c.nextScope))
}

func (c *checker) freshSkolem(base string) string {
	c.nextSkolem++
	if base == "" {
		base = "sk"
	}
	return fmt.Sprintf("%s$%d", base, c.nextSkolem)
}

func (c *checker) freshFrameID(prefix string) string {
	c.nextFrame++
	if prefix == "" {
		prefix = "f"
	}
	return fmt.Sprintf("%s#%d", prefix, c.nextFrame)
}

func (c *checker) recordOwnership(span spec.Span, action string, origin spec.OriginID, name, detail string) {
	c.ownershipEvents = append(c.ownershipEvents, spec.OwnershipEvent{
		Span:   span,
		Action: action,
		Origin: string(origin),
		Name:   name,
		Detail: detail,
	})
}

// chargeTypeNode increments the module type-node counter and enforces MaxTypeNodes.
func (c *checker) chargeTypeNode(n int, span spec.Span) bool {
	if n <= 0 {
		return true
	}
	c.typeNodes += n
	if c.typeNodes > c.prof.MaxTypeNodes {
		if !c.diags.HasCode(spec.ErrLimit) {
			c.addDiag(spec.NewDiag(
				spec.ErrLimit,
				span,
				"normalized type nodes (%d) exceed profile cap %d",
				c.typeNodes, c.prof.MaxTypeNodes,
			))
		}
		return false
	}
	return true
}

// countTypeNodes counts structural nodes in a normalized Type.
func countTypeNodes(t spec.Type) int {
	if t == nil {
		return 0
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TSeq:
		return 1 + countTypeNodes(x.Elem)
	case *spec.TTuple:
		sum := 1
		for _, e := range x.Elems {
			sum += countTypeNodes(e)
		}
		return sum
	case *spec.TRecord:
		sum := 1
		for _, f := range x.Fields {
			sum += countTypeNodes(f.Type)
		}
		return sum
	case *spec.TOption:
		return 1 + countTypeNodes(x.Elem)
	case *spec.TResult:
		return 1 + countTypeNodes(x.Ok) + countTypeNodes(x.Err)
	case *spec.TNominal:
		sum := 1
		for _, a := range x.Args {
			if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
				sum += countTypeNodes(a.Type)
			} else if a.Kind.Tag == spec.KindRow {
				sum += countTypeNodes(a.Row)
			} else {
				sum++
			}
		}
		return sum
	case *spec.TFn:
		sum := 1 + countTypeNodes(x.Ret)
		for _, p := range x.Params {
			sum += countTypeNodes(p)
		}
		return sum
	case *spec.TExists:
		return 1 + countTypeNodes(x.Body)
	case *spec.TLabeled:
		return 1 + countTypeNodes(x.Inner)
	case *spec.TIndex:
		return 1 + countTypeNodes(x.Key) + countTypeNodes(x.Value)
	case *spec.TSet:
		return 1 + countTypeNodes(x.Key)
	case *spec.TTree:
		return 1 + countTypeNodes(x.Elem)
	case *spec.TTicket:
		return 1 + countTypeNodes(x.Payload)
	case *spec.TRound:
		return 1 + countTypeNodes(x.Payload)
	case *spec.TReply:
		return 1 + countTypeNodes(x.Payload)
	case *spec.TSnapshot:
		return 1 + countTypeNodes(x.Elem)
	case *spec.TPatch:
		return 1 + countTypeNodes(x.Elem)
	case *spec.TEvent:
		return 1 + countTypeNodes(x.Elem)
	case *spec.TCodec:
		return 1 + countTypeNodes(x.Elem) + countTypeNodes(x.Alphabet)
	case *spec.TPreserved:
		return 1 + countTypeNodes(x.Elem)
	default:
		return 1
	}
}

// typeNesting computes maximum nesting depth of a normalized Type.
func typeNesting(t spec.Type) int {
	if t == nil {
		return 0
	}
	t = spec.Deref(t)
	maxChild := 0
	bump := func(ch spec.Type) {
		if d := typeNesting(ch); d > maxChild {
			maxChild = d
		}
	}
	switch x := t.(type) {
	case *spec.TSeq:
		bump(x.Elem)
	case *spec.TTuple:
		for _, e := range x.Elems {
			bump(e)
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			bump(f.Type)
		}
	case *spec.TOption:
		bump(x.Elem)
	case *spec.TResult:
		bump(x.Ok)
		bump(x.Err)
	case *spec.TNominal:
		for _, a := range x.Args {
			if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
				bump(a.Type)
			} else if a.Kind.Tag == spec.KindRow {
				bump(a.Row)
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			bump(p)
		}
		bump(x.Ret)
	case *spec.TExists:
		bump(x.Body)
	case *spec.TLabeled:
		bump(x.Inner)
	case *spec.TIndex:
		bump(x.Key)
		bump(x.Value)
	case *spec.TSet:
		bump(x.Key)
	case *spec.TTree:
		bump(x.Elem)
	case *spec.TTicket:
		bump(x.Payload)
	case *spec.TRound:
		bump(x.Payload)
	case *spec.TReply:
		bump(x.Payload)
	case *spec.TSnapshot:
		bump(x.Elem)
	case *spec.TPatch:
		bump(x.Elem)
	case *spec.TEvent:
		bump(x.Elem)
	case *spec.TCodec:
		bump(x.Elem)
		bump(x.Alphabet)
	case *spec.TPreserved:
		bump(x.Elem)
	}
	return 1 + maxChild
}

// isMetaName reports whether a static variable name is an internal inference meta.
func isMetaName(s string) bool {
	return strings.HasPrefix(s, "?")
}

// substMap holds simultaneous substitutions for all 9 static kinds.
type substMap struct {
	Types   map[string]spec.Type
	Nats    map[string]spec.NatExpr
	Dims    map[string]spec.Dim
	Rows    map[string]*spec.TRecord
	Effects map[string]spec.EffectRow
	Labels  map[string]spec.Label
	Scopes  map[string]spec.ScopeID
	States  map[string]string
}

func newSubstMap() *substMap {
	return &substMap{
		Types:   map[string]spec.Type{},
		Nats:    map[string]spec.NatExpr{},
		Dims:    map[string]spec.Dim{},
		Rows:    map[string]*spec.TRecord{},
		Effects: map[string]spec.EffectRow{},
		Labels:  map[string]spec.Label{},
		Scopes:  map[string]spec.ScopeID{},
		States:  map[string]string{},
	}
}

func (s *substMap) bind(name string, v spec.StaticVal) {
	switch v.Kind.Tag {
	case spec.KindType, spec.KindData:
		s.Types[name] = v.Type
	case spec.KindNat:
		s.Nats[name] = v.Nat
	case spec.KindDim:
		s.Dims[name] = v.Dim
	case spec.KindRow:
		s.Rows[name] = v.Row
	case spec.KindEffects:
		s.Effects[name] = v.Effects
	case spec.KindLabel:
		s.Labels[name] = v.Label
	case spec.KindScope:
		s.Scopes[name] = v.Scope
	case spec.KindState:
		s.States[name] = v.State
	}
}

func (s *substMap) applyNat(n spec.NatExpr) spec.NatExpr {
	if s == nil || len(s.Nats) == 0 {
		return n
	}
	return n.Subst(s.Nats)
}

func (s *substMap) applyDim(d spec.Dim) spec.Dim {
	if s == nil || len(s.Dims) == 0 {
		return d
	}
	if d.Var != "" {
		if rep, ok := s.Dims[d.Var]; ok {
			return rep
		}
		return d
	}
	if len(d.Entries) == 0 {
		return d
	}
	res := spec.DimOne()
	for _, e := range d.Entries {
		if strings.HasPrefix(e.Base, "$") {
			v := e.Base[1:]
			if rep, ok := s.Dims[v]; ok {
				for i := 0; i < e.Exp; i++ {
					res = res.Mul(rep)
				}
				for i := 0; i < -e.Exp; i++ {
					res = res.Div(rep)
				}
				continue
			}
		}
		res = res.Mul(spec.Dim{Entries: []spec.DimEntry{e}})
	}
	return res
}

func (s *substMap) applyLabel(l spec.Label) spec.Label {
	if s == nil || len(s.Labels) == 0 {
		return l
	}
	if l.Kind == spec.LabelVar {
		if rep, ok := s.Labels[l.Var]; ok {
			return rep
		}
	}
	return l
}

func (s *substMap) applyScope(sc spec.ScopeID) spec.ScopeID {
	if s == nil || len(s.Scopes) == 0 {
		return sc
	}
	if rep, ok := s.Scopes[string(sc)]; ok {
		return rep
	}
	return sc
}

func (s *substMap) applyState(st string) string {
	if s == nil || len(s.States) == 0 {
		return st
	}
	if rep, ok := s.States[st]; ok {
		return rep
	}
	return st
}

func (s *substMap) applyEffects(eff spec.EffectRow) spec.EffectRow {
	if s == nil {
		return eff
	}
	items := make([]spec.Effect, 0, len(eff.Items))
	for _, e := range eff.Items {
		idx := e.Index
		if idx != "" {
			if sc, ok := s.Scopes[idx]; ok {
				idx = string(sc)
			} else if st, ok := s.States[idx]; ok {
				idx = st
			}
		}
		items = append(items, spec.Effect{Kind: e.Kind, Index: idx})
	}
	tail := eff.Tail
	if tail != "" {
		if rep, ok := s.Effects[tail]; ok {
			items = append(items, rep.Items...)
			tail = rep.Tail
		}
	}
	return spec.NewEffectRow(items, tail)
}

func (s *substMap) applyStaticVal(v spec.StaticVal) spec.StaticVal {
	if s == nil {
		return v
	}
	out := v
	switch v.Kind.Tag {
	case spec.KindType, spec.KindData:
		out.Type = s.applyType(v.Type)
	case spec.KindNat:
		out.Nat = s.applyNat(v.Nat)
	case spec.KindDim:
		out.Dim = s.applyDim(v.Dim)
	case spec.KindRow:
		if r, ok := s.applyType(v.Row).(*spec.TRecord); ok {
			out.Row = r
		}
	case spec.KindEffects:
		out.Effects = s.applyEffects(v.Effects)
	case spec.KindLabel:
		out.Label = s.applyLabel(v.Label)
	case spec.KindScope:
		out.Scope = s.applyScope(v.Scope)
	case spec.KindState:
		out.State = s.applyState(v.State)
	}
	return out
}

func (s *substMap) applyConstraint(con spec.Constraint) spec.Constraint {
	if s == nil || len(s.Nats) == 0 {
		return con
	}
	out := con
	switch con.Tag {
	case spec.ConLeq, spec.ConEq, spec.ConNeq:
		out.Left = s.applyNat(con.Left)
		out.Right = s.applyNat(con.Right)
	case spec.ConMod:
		out.Left = s.applyNat(con.Left)
	case spec.ConAnd, spec.ConOr, spec.ConNot:
		out.Children = make([]spec.Constraint, len(con.Children))
		for i, ch := range con.Children {
			out.Children[i] = s.applyConstraint(ch)
		}
	}
	return out
}

func (s *substMap) applyPredicate(p spec.Predicate) spec.Predicate {
	out := p
	if p.RowVar != "" {
		if rep, ok := s.Rows[p.RowVar]; ok && rep != nil && rep.Tail != "" {
			out.RowVar = rep.Tail
		}
	}
	if p.TypeArg != nil {
		out.TypeArg = s.applyType(p.TypeArg)
	}
	if p.Constraint != nil {
		c2 := s.applyConstraint(*p.Constraint)
		out.Constraint = &c2
	}
	return out
}

func (s *substMap) applyType(t spec.Type) spec.Type {
	if s == nil || t == nil {
		return t
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TVar:
		if rep, ok := s.Types[x.Name]; ok {
			return rep
		}
		return x
	case *spec.TMeta:
		return x
	case *spec.TPrim:
		return x
	case *spec.TQuantity:
		return &spec.TQuantity{
			Dim:  s.applyDim(x.Dim),
			Low:  s.applyNat(x.Low),
			High: s.applyNat(x.High),
		}
	case *spec.TFin:
		return &spec.TFin{N: s.applyNat(x.N)}
	case *spec.TSeq:
		return &spec.TSeq{
			Elem: s.applyType(x.Elem),
			Low:  s.applyNat(x.Low),
			High: s.applyNat(x.High),
		}
	case *spec.TBytes:
		return &spec.TBytes{
			Kind: x.Kind,
			Low:  s.applyNat(x.Low),
			High: s.applyNat(x.High),
		}
	case *spec.TTuple:
		elems := make([]spec.Type, len(x.Elems))
		for i, e := range x.Elems {
			elems[i] = s.applyType(e)
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		fields := make([]spec.RowField, 0, len(x.Fields))
		for _, f := range x.Fields {
			fields = append(fields, spec.RowField{Name: f.Name, Type: s.applyType(f.Type)})
		}
		tail := x.Tail
		tailID := x.TailID
		if tail != "" {
			if rep, ok := s.Rows[tail]; ok && rep != nil {
				for _, rf := range rep.Fields {
					fields = append(fields, spec.RowField{Name: rf.Name, Type: s.applyType(rf.Type)})
				}
				tail = rep.Tail
				tailID = rep.TailID
			}
		}
		// Keep fields sorted; duplicates are detected later by row well-formedness check.
		sort.SliceStable(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
		return &spec.TRecord{Fields: fields, Tail: tail, TailID: tailID}
	case *spec.TOption:
		return &spec.TOption{Elem: s.applyType(x.Elem)}
	case *spec.TResult:
		return &spec.TResult{Ok: s.applyType(x.Ok), Err: s.applyType(x.Err)}
	case *spec.TNominal:
		args := make([]spec.StaticVal, len(x.Args))
		for i, a := range x.Args {
			args[i] = s.applyStaticVal(a)
		}
		cp := *x
		cp.Args = args
		return &cp
	case *spec.TFn:
		params := make([]spec.Type, len(x.Params))
		for i, p := range x.Params {
			params[i] = s.applyType(p)
		}
		cp := *x
		cp.Params = params
		cp.Ret = s.applyType(x.Ret)
		cp.Effects = s.applyEffects(x.Effects)
		cp.Control.CaptureLabel = s.applyLabel(x.Control.CaptureLabel)
		cp.Control.RequiredSink = s.applyLabel(x.Control.RequiredSink)
		return &cp
	case *spec.TExists:
		// Capture-avoiding substitution: rename binder if substitution introduces it free.
		sub := s.without(x.Binder.Name)
		binder := x.Binder
		if sub.domainMentionsInExists(x) && sub.mentionsNameInRange(x.Binder.Name) {
			fresh := freshRenamedBinder(x.Binder.Name, x, sub)
			binder.Name = fresh
			sub = sub.clone()
			sub.bind(x.Binder.Name, makeRigidStaticVal(fresh, x.Binder.Kind))
		}
		where := make([]spec.Predicate, len(x.Where))
		for i, w := range x.Where {
			where[i] = sub.applyPredicate(w)
		}
		return &spec.TExists{
			Binder: binder,
			Where:  where,
			Body:   sub.applyType(x.Body),
		}
	case *spec.TLabeled:
		return spec.WrapLabel(s.applyType(x.Inner), s.applyLabel(x.Label))
	case *spec.TIndex:
		return &spec.TIndex{Key: s.applyType(x.Key), Value: s.applyType(x.Value), Cap: s.applyNat(x.Cap)}
	case *spec.TSet:
		return &spec.TSet{Key: s.applyType(x.Key), Cap: s.applyNat(x.Cap)}
	case *spec.TTree:
		return &spec.TTree{Elem: s.applyType(x.Elem), Depth: s.applyNat(x.Depth), Nodes: s.applyNat(x.Nodes)}
	case *spec.TInstant:
		return &spec.TInstant{Clock: s.applyScope(x.Clock)}
	case *spec.TRef:
		cp := *x
		cp.Circuit = s.applyScope(x.Circuit)
		cp.Low = s.applyNat(x.Low)
		cp.High = s.applyNat(x.High)
		return &cp
	case *spec.TAnswer:
		cp := *x
		cp.Circuit = s.applyScope(x.Circuit)
		return &cp
	case *spec.TTail:
		cp := *x
		cp.Circuit = s.applyScope(x.Circuit)
		cp.AccLen = s.applyNat(x.AccLen)
		return &cp
	case *spec.TEndpoint:
		cp := *x
		cp.Circuit = s.applyScope(x.Circuit)
		cp.State = s.applyState(x.State)
		return &cp
	case *spec.TActor:
		cp := *x
		cp.Mesh = s.applyScope(x.Mesh)
		return &cp
	case *spec.TTicket:
		cp := *x
		cp.Mesh = s.applyScope(x.Mesh)
		cp.Payload = s.applyType(x.Payload)
		return &cp
	case *spec.TRound:
		cp := *x
		cp.Mesh = s.applyScope(x.Mesh)
		cp.N = s.applyNat(x.N)
		cp.Payload = s.applyType(x.Payload)
		return &cp
	case *spec.TReply:
		cp := *x
		cp.Mesh = s.applyScope(x.Mesh)
		cp.Payload = s.applyType(x.Payload)
		return &cp
	case *spec.TTally:
		return &spec.TTally{RoundID: s.applyScope(x.RoundID), N: s.applyNat(x.N)}
	case *spec.TPermit:
		cp := *x
		cp.Scope = s.applyScope(x.Scope)
		cp.Audience = s.applyLabel(x.Audience)
		return &cp
	case *spec.TWriter:
		return &spec.TWriter{Scope: s.applyScope(x.Scope)}
	case *spec.TOwner:
		return &spec.TOwner{Scope: s.applyScope(x.Scope)}
	case *spec.TStart:
		return &spec.TStart{Scope: s.applyScope(x.Scope)}
	case *spec.TProposal:
		return &spec.TProposal{Scope: s.applyScope(x.Scope)}
	case *spec.THead:
		return &spec.THead{Scope: s.applyScope(x.Scope)}
	case *spec.TCredential:
		return &spec.TCredential{Scope: s.applyScope(x.Scope)}
	case *spec.TReservation:
		return &spec.TReservation{PlanID: s.applyScope(x.PlanID), Cap: x.Cap}
	case *spec.TSnapshot:
		return &spec.TSnapshot{Scope: s.applyScope(x.Scope), Rev: x.Rev, Elem: s.applyType(x.Elem)}
	case *spec.TPatch:
		return &spec.TPatch{Scope: s.applyScope(x.Scope), From: x.From, To: x.To, Elem: s.applyType(x.Elem)}
	case *spec.TEvent:
		return &spec.TEvent{Scope: s.applyScope(x.Scope), ID: x.ID, Elem: s.applyType(x.Elem)}
	case *spec.TAudio:
		return &spec.TAudio{
			Kind:     x.Kind,
			Rate:     s.applyNat(x.Rate),
			Channels: s.applyNat(x.Channels),
			Frames:   s.applyNat(x.Frames),
		}
	case *spec.TCodec:
		return &spec.TCodec{
			Elem:     s.applyType(x.Elem),
			Alphabet: s.applyType(x.Alphabet),
			Low:      s.applyNat(x.Low),
			High:     s.applyNat(x.High),
			DescID:   x.DescID,
		}
	case *spec.TPreserved:
		return &spec.TPreserved{Elem: s.applyType(x.Elem), DescID: x.DescID}
	default:
		return t
	}
}

func (s *substMap) without(name string) *substMap {
	cp := newSubstMap()
	for k, v := range s.Types {
		if k != name {
			cp.Types[k] = v
		}
	}
	for k, v := range s.Nats {
		if k != name {
			cp.Nats[k] = v
		}
	}
	for k, v := range s.Dims {
		if k != name {
			cp.Dims[k] = v
		}
	}
	for k, v := range s.Rows {
		if k != name {
			cp.Rows[k] = v
		}
	}
	for k, v := range s.Effects {
		if k != name {
			cp.Effects[k] = v
		}
	}
	for k, v := range s.Labels {
		if k != name {
			cp.Labels[k] = v
		}
	}
	for k, v := range s.Scopes {
		if k != name {
			cp.Scopes[k] = v
		}
	}
	for k, v := range s.States {
		if k != name {
			cp.States[k] = v
		}
	}
	return cp
}

func (s *substMap) clone() *substMap {
	return s.without("")
}

func (s *substMap) mentionsNameInRange(name string) bool {
	if s == nil || name == "" {
		return false
	}
	for _, t := range s.Types {
		if containsStaticName(t, name) {
			return true
		}
	}
	for _, n := range s.Nats {
		if natMentions(n, name) {
			return true
		}
	}
	for _, d := range s.Dims {
		if dimMentions(d, name) {
			return true
		}
	}
	for _, r := range s.Rows {
		if containsStaticName(r, name) {
			return true
		}
	}
	for _, e := range s.Effects {
		if effMentions(e, name) {
			return true
		}
	}
	for _, l := range s.Labels {
		if labelMentions(l, name) {
			return true
		}
	}
	for _, sc := range s.Scopes {
		if string(sc) == name {
			return true
		}
	}
	for _, st := range s.States {
		if st == name {
			return true
		}
	}
	return false
}

func (s *substMap) domainMentionsInExists(ex *spec.TExists) bool {
	if s == nil || ex == nil {
		return false
	}
	checkKey := func(k string) bool {
		if k == ex.Binder.Name {
			return false
		}
		for _, w := range ex.Where {
			if predicateMentions(w, k) {
				return true
			}
		}
		return containsStaticName(ex.Body, k)
	}
	for k := range s.Types {
		if checkKey(k) {
			return true
		}
	}
	for k := range s.Nats {
		if checkKey(k) {
			return true
		}
	}
	for k := range s.Dims {
		if checkKey(k) {
			return true
		}
	}
	for k := range s.Rows {
		if checkKey(k) {
			return true
		}
	}
	for k := range s.Effects {
		if checkKey(k) {
			return true
		}
	}
	for k := range s.Labels {
		if checkKey(k) {
			return true
		}
	}
	for k := range s.Scopes {
		if checkKey(k) {
			return true
		}
	}
	for k := range s.States {
		if checkKey(k) {
			return true
		}
	}
	return false
}

func predicateMentions(p spec.Predicate, name string) bool {
	if p.RowVar == name {
		return true
	}
	if p.TypeArg != nil && containsStaticName(p.TypeArg, name) {
		return true
	}
	if p.Constraint != nil && constraintMentionsVar(*p.Constraint, name) {
		return true
	}
	return false
}

func typeContainsBinderOrStatic(t spec.Type, name string) bool {
	if t == nil || name == "" {
		return false
	}
	if containsStaticName(t, name) {
		return true
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TSeq:
		return typeContainsBinderOrStatic(x.Elem, name)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if typeContainsBinderOrStatic(e, name) {
				return true
			}
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			if typeContainsBinderOrStatic(f.Type, name) {
				return true
			}
		}
	case *spec.TOption:
		return typeContainsBinderOrStatic(x.Elem, name)
	case *spec.TResult:
		return typeContainsBinderOrStatic(x.Ok, name) || typeContainsBinderOrStatic(x.Err, name)
	case *spec.TNominal:
		for _, a := range x.Args {
			if (a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData) && typeContainsBinderOrStatic(a.Type, name) {
				return true
			}
			if a.Kind.Tag == spec.KindRow && typeContainsBinderOrStatic(a.Row, name) {
				return true
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			if typeContainsBinderOrStatic(p, name) {
				return true
			}
		}
		return typeContainsBinderOrStatic(x.Ret, name)
	case *spec.TExists:
		if x.Binder.Name == name {
			return true
		}
		for _, w := range x.Where {
			if w.TypeArg != nil && typeContainsBinderOrStatic(w.TypeArg, name) {
				return true
			}
		}
		return typeContainsBinderOrStatic(x.Body, name)
	case *spec.TLabeled:
		return typeContainsBinderOrStatic(x.Inner, name)
	case *spec.TIndex:
		return typeContainsBinderOrStatic(x.Key, name) || typeContainsBinderOrStatic(x.Value, name)
	case *spec.TSet:
		return typeContainsBinderOrStatic(x.Key, name)
	case *spec.TTree:
		return typeContainsBinderOrStatic(x.Elem, name)
	case *spec.TCodec:
		return typeContainsBinderOrStatic(x.Elem, name) || typeContainsBinderOrStatic(x.Alphabet, name)
	case *spec.TPreserved:
		return typeContainsBinderOrStatic(x.Elem, name)
	}
	return false
}

func freshRenamedBinder(base string, ex *spec.TExists, sub *substMap) string {
	for i := 1; ; i++ {
		cand := fmt.Sprintf("%s#%d", base, i)
		if cand == base || typeContainsBinderOrStatic(ex.Body, cand) || sub.mentionsNameInRange(cand) {
			continue
		}
		conflict := false
		for _, w := range ex.Where {
			if predicateMentions(w, cand) || (w.TypeArg != nil && typeContainsBinderOrStatic(w.TypeArg, cand)) {
				conflict = true
				break
			}
		}
		if !conflict {
			return cand
		}
	}
}

// containsStaticName reports whether static identifier `name` (skolem, scope, or var)
// appears free in type t.
func containsStaticName(t spec.Type, name string) bool {
	if t == nil || name == "" {
		return false
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TVar:
		return x.Name == name
	case *spec.TQuantity:
		return dimMentions(x.Dim, name) || natMentions(x.Low, name) || natMentions(x.High, name)
	case *spec.TFin:
		return natMentions(x.N, name)
	case *spec.TSeq:
		return containsStaticName(x.Elem, name) || natMentions(x.Low, name) || natMentions(x.High, name)
	case *spec.TBytes:
		return natMentions(x.Low, name) || natMentions(x.High, name)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if containsStaticName(e, name) {
				return true
			}
		}
	case *spec.TRecord:
		if x.Tail == name {
			return true
		}
		for _, f := range x.Fields {
			if containsStaticName(f.Type, name) {
				return true
			}
		}
	case *spec.TOption:
		return containsStaticName(x.Elem, name)
	case *spec.TResult:
		return containsStaticName(x.Ok, name) || containsStaticName(x.Err, name)
	case *spec.TNominal:
		for _, a := range x.Args {
			if staticValMentions(a, name) {
				return true
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			if containsStaticName(p, name) {
				return true
			}
		}
		if containsStaticName(x.Ret, name) || effMentions(x.Effects, name) {
			return true
		}
		if labelMentions(x.Control.CaptureLabel, name) || labelMentions(x.Control.RequiredSink, name) {
			return true
		}
	case *spec.TExists:
		if x.Binder.Name == name {
			return false
		}
		for _, w := range x.Where {
			if predicateMentions(w, name) {
				return true
			}
		}
		return containsStaticName(x.Body, name)
	case *spec.TLabeled:
		return labelMentions(x.Label, name) || containsStaticName(x.Inner, name)
	case *spec.TIndex:
		return containsStaticName(x.Key, name) || containsStaticName(x.Value, name) || natMentions(x.Cap, name)
	case *spec.TSet:
		return containsStaticName(x.Key, name) || natMentions(x.Cap, name)
	case *spec.TTree:
		return containsStaticName(x.Elem, name) || natMentions(x.Depth, name) || natMentions(x.Nodes, name)
	case *spec.TInstant:
		return string(x.Clock) == name
	case *spec.TRef:
		return string(x.Circuit) == name || natMentions(x.Low, name) || natMentions(x.High, name)
	case *spec.TAnswer:
		return string(x.Circuit) == name
	case *spec.TTail:
		return string(x.Circuit) == name || natMentions(x.AccLen, name)
	case *spec.TEndpoint:
		return string(x.Circuit) == name || x.State == name
	case *spec.TActor:
		return string(x.Mesh) == name
	case *spec.TTicket:
		return string(x.Mesh) == name || containsStaticName(x.Payload, name)
	case *spec.TRound:
		return string(x.Mesh) == name || natMentions(x.N, name) || containsStaticName(x.Payload, name)
	case *spec.TReply:
		return string(x.Mesh) == name || containsStaticName(x.Payload, name)
	case *spec.TTally:
		return string(x.RoundID) == name || natMentions(x.N, name)
	case *spec.TPermit:
		return string(x.Scope) == name || labelMentions(x.Audience, name)
	case *spec.TWriter:
		return string(x.Scope) == name
	case *spec.TOwner:
		return string(x.Scope) == name
	case *spec.TStart:
		return string(x.Scope) == name
	case *spec.TProposal:
		return string(x.Scope) == name
	case *spec.THead:
		return string(x.Scope) == name
	case *spec.TCredential:
		return string(x.Scope) == name
	case *spec.TReservation:
		return string(x.PlanID) == name
	case *spec.TSnapshot:
		return string(x.Scope) == name || containsStaticName(x.Elem, name)
	case *spec.TPatch:
		return string(x.Scope) == name || containsStaticName(x.Elem, name)
	case *spec.TEvent:
		return string(x.Scope) == name || containsStaticName(x.Elem, name)
	case *spec.TAudio:
		return natMentions(x.Rate, name) || natMentions(x.Channels, name) || natMentions(x.Frames, name)
	case *spec.TCodec:
		return containsStaticName(x.Elem, name) || containsStaticName(x.Alphabet, name) ||
			natMentions(x.Low, name) || natMentions(x.High, name)
	case *spec.TPreserved:
		return containsStaticName(x.Elem, name)
	}
	return false
}

func natMentions(n spec.NatExpr, name string) bool {
	for _, t := range n.Terms {
		if t.Var == name {
			return true
		}
	}
	return false
}

func dimMentions(d spec.Dim, name string) bool {
	if d.Var == name {
		return true
	}
	for _, e := range d.Entries {
		if e.Base == "$"+name {
			return true
		}
	}
	return false
}

func labelMentions(l spec.Label, name string) bool {
	return l.Kind == spec.LabelVar && l.Var == name
}

func effMentions(r spec.EffectRow, name string) bool {
	if r.Tail == name {
		return true
	}
	for _, e := range r.Items {
		if e.Index == name {
			return true
		}
	}
	return false
}

func staticValMentions(v spec.StaticVal, name string) bool {
	switch v.Kind.Tag {
	case spec.KindType, spec.KindData:
		return containsStaticName(v.Type, name)
	case spec.KindNat:
		return natMentions(v.Nat, name)
	case spec.KindDim:
		return dimMentions(v.Dim, name)
	case spec.KindRow:
		return containsStaticName(v.Row, name)
	case spec.KindEffects:
		return effMentions(v.Effects, name)
	case spec.KindLabel:
		return labelMentions(v.Label, name)
	case spec.KindScope:
		return string(v.Scope) == name
	case spec.KindState:
		return v.State == name
	default:
		return false
	}
}

// containsUnsolvedMeta reports whether any unsolved meta variable exists in t.
func containsUnsolvedMeta(t spec.Type) bool {
	if t == nil {
		return false
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TMeta:
		return true
	case *spec.TQuantity:
		return dimHasMeta(x.Dim) || natHasMeta(x.Low) || natHasMeta(x.High)
	case *spec.TFin:
		return natHasMeta(x.N)
	case *spec.TSeq:
		return containsUnsolvedMeta(x.Elem) || natHasMeta(x.Low) || natHasMeta(x.High)
	case *spec.TBytes:
		return natHasMeta(x.Low) || natHasMeta(x.High)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if containsUnsolvedMeta(e) {
				return true
			}
		}
	case *spec.TRecord:
		if x.TailID > 0 || isMetaName(x.Tail) {
			return true
		}
		for _, f := range x.Fields {
			if containsUnsolvedMeta(f.Type) {
				return true
			}
		}
	case *spec.TOption:
		return containsUnsolvedMeta(x.Elem)
	case *spec.TResult:
		return containsUnsolvedMeta(x.Ok) || containsUnsolvedMeta(x.Err)
	case *spec.TNominal:
		for _, a := range x.Args {
			if staticValHasMeta(a) {
				return true
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			if containsUnsolvedMeta(p) {
				return true
			}
		}
		return containsUnsolvedMeta(x.Ret) || effHasMeta(x.Effects)
	case *spec.TExists:
		return containsUnsolvedMeta(x.Body)
	case *spec.TLabeled:
		return labelHasMeta(x.Label) || containsUnsolvedMeta(x.Inner)
	case *spec.TIndex:
		return containsUnsolvedMeta(x.Key) || containsUnsolvedMeta(x.Value) || natHasMeta(x.Cap)
	case *spec.TSet:
		return containsUnsolvedMeta(x.Key) || natHasMeta(x.Cap)
	case *spec.TTree:
		return containsUnsolvedMeta(x.Elem) || natHasMeta(x.Depth) || natHasMeta(x.Nodes)
	case *spec.TInstant:
		return isMetaName(string(x.Clock))
	case *spec.TRef:
		return isMetaName(string(x.Circuit)) || natHasMeta(x.Low) || natHasMeta(x.High)
	case *spec.TAnswer:
		return isMetaName(string(x.Circuit))
	case *spec.TTail:
		return isMetaName(string(x.Circuit)) || natHasMeta(x.AccLen)
	case *spec.TEndpoint:
		return isMetaName(string(x.Circuit)) || isMetaName(x.State)
	case *spec.TActor:
		return isMetaName(string(x.Mesh))
	case *spec.TTicket:
		return isMetaName(string(x.Mesh)) || containsUnsolvedMeta(x.Payload)
	case *spec.TRound:
		return isMetaName(string(x.Mesh)) || natHasMeta(x.N) || containsUnsolvedMeta(x.Payload)
	case *spec.TReply:
		return isMetaName(string(x.Mesh)) || containsUnsolvedMeta(x.Payload)
	case *spec.TTally:
		return isMetaName(string(x.RoundID)) || natHasMeta(x.N)
	case *spec.TPermit:
		return isMetaName(string(x.Scope)) || labelHasMeta(x.Audience)
	case *spec.TWriter:
		return isMetaName(string(x.Scope))
	case *spec.TOwner:
		return isMetaName(string(x.Scope))
	case *spec.TStart:
		return isMetaName(string(x.Scope))
	case *spec.TProposal:
		return isMetaName(string(x.Scope))
	case *spec.THead:
		return isMetaName(string(x.Scope))
	case *spec.TCredential:
		return isMetaName(string(x.Scope))
	case *spec.TReservation:
		return isMetaName(string(x.PlanID))
	case *spec.TSnapshot:
		return isMetaName(string(x.Scope)) || containsUnsolvedMeta(x.Elem)
	case *spec.TPatch:
		return isMetaName(string(x.Scope)) || containsUnsolvedMeta(x.Elem)
	case *spec.TEvent:
		return isMetaName(string(x.Scope)) || containsUnsolvedMeta(x.Elem)
	case *spec.TAudio:
		return natHasMeta(x.Rate) || natHasMeta(x.Channels) || natHasMeta(x.Frames)
	case *spec.TCodec:
		return containsUnsolvedMeta(x.Elem) || containsUnsolvedMeta(x.Alphabet) ||
			natHasMeta(x.Low) || natHasMeta(x.High)
	case *spec.TPreserved:
		return containsUnsolvedMeta(x.Elem)
	}
	return false
}

func natHasMeta(n spec.NatExpr) bool {
	for _, t := range n.Terms {
		if isMetaName(t.Var) {
			return true
		}
	}
	return false
}

func dimHasMeta(d spec.Dim) bool {
	if isMetaName(d.Var) {
		return true
	}
	for _, e := range d.Entries {
		if strings.HasPrefix(e.Base, "$?") {
			return true
		}
	}
	return false
}

func labelHasMeta(l spec.Label) bool {
	return l.Kind == spec.LabelVar && isMetaName(l.Var)
}

func effHasMeta(r spec.EffectRow) bool {
	if isMetaName(r.Tail) {
		return true
	}
	for _, e := range r.Items {
		if isMetaName(e.Index) {
			return true
		}
	}
	return false
}

func staticValHasMeta(v spec.StaticVal) bool {
	switch v.Kind.Tag {
	case spec.KindType, spec.KindData:
		return containsUnsolvedMeta(v.Type)
	case spec.KindNat:
		return natHasMeta(v.Nat)
	case spec.KindDim:
		return dimHasMeta(v.Dim)
	case spec.KindRow:
		return containsUnsolvedMeta(v.Row)
	case spec.KindEffects:
		return effHasMeta(v.Effects)
	case spec.KindLabel:
		return labelHasMeta(v.Label)
	case spec.KindScope:
		return isMetaName(string(v.Scope))
	case spec.KindState:
		return isMetaName(v.State)
	}
	return false
}

var maxUInt64Big = new(big.Int).SetUint64(math.MaxUint64)

// isValidUInt64Bound checks whether a constant NatExpr fits in [0, 2^64-1].
func isValidUInt64Bound(n spec.NatExpr) bool {
	if v, ok := n.IsConst(); ok {
		return v.Sign() >= 0 && v.Cmp(maxUInt64Big) <= 0
	}
	return true
}

// isCapabilityOrCredential reports whether a type is a capability, credential,
// scoped resource, or function that can NEVER derive Data/Copy/Eq/Ord.
func isCapabilityOrCredential(t spec.Type) bool {
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	switch x := t.(type) {
	case *spec.TNominal:
		return spec.IsCustodyHandleType(x)
	case *spec.TFn, *spec.TRef, *spec.TAnswer, *spec.TTail, *spec.TEndpoint,
		*spec.TActor, *spec.TTicket, *spec.TRound, *spec.TReply, *spec.TTally,
		*spec.TPermit, *spec.TWriter, *spec.TOwner, *spec.TStart, *spec.TProposal,
		*spec.THead, *spec.TCredential, *spec.TReservation, *spec.TSnapshot,
		*spec.TPatch, *spec.TEvent, *spec.TSimulatedReceipt:
		return true
	}
	return false
}

// typeScopeID extracts the primary ScopeID of a scoped type, if any.
func typeScopeID(t spec.Type) (spec.ScopeID, bool) {
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	switch x := t.(type) {
	case *spec.TNominal:
		if spec.IsCustodyHandleType(x) && len(x.Args) > 0 && x.Args[0].Kind.Tag == spec.KindScope && x.Args[0].Scope != "" {
			return x.Args[0].Scope, true
		}
	case *spec.TInstant:
		return x.Clock, x.Clock != ""
	case *spec.TRef:
		return x.Circuit, x.Circuit != ""
	case *spec.TAnswer:
		return x.Circuit, x.Circuit != ""
	case *spec.TTail:
		return x.Circuit, x.Circuit != ""
	case *spec.TEndpoint:
		return x.Circuit, x.Circuit != ""
	case *spec.TActor:
		return x.Mesh, x.Mesh != ""
	case *spec.TTicket:
		return x.Mesh, x.Mesh != ""
	case *spec.TRound:
		return x.Mesh, x.Mesh != ""
	case *spec.TReply:
		return x.Mesh, x.Mesh != ""
	case *spec.TTally:
		return x.RoundID, x.RoundID != ""
	case *spec.TPermit:
		return x.Scope, x.Scope != ""
	case *spec.TWriter:
		return x.Scope, x.Scope != ""
	case *spec.TOwner:
		return x.Scope, x.Scope != ""
	case *spec.TStart:
		return x.Scope, x.Scope != ""
	case *spec.TProposal:
		return x.Scope, x.Scope != ""
	case *spec.THead:
		return x.Scope, x.Scope != ""
	case *spec.TCredential:
		return x.Scope, x.Scope != ""
	case *spec.TReservation:
		return x.PlanID, x.PlanID != ""
	case *spec.TSnapshot:
		return x.Scope, x.Scope != ""
	case *spec.TPatch:
		return x.Scope, x.Scope != ""
	case *spec.TEvent:
		return x.Scope, x.Scope != ""
	}
	return "", false
}
