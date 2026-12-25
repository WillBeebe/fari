package core

import (
	"fmt"
	"math"
	"math/big"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

type usesEffectHook interface {
	CheckEffect(required spec.Effect, declared spec.EffectRow, span spec.Span) *spec.Diag
	CheckEffectRow(required, declared spec.EffectRow, span spec.Span) *spec.Diag
}

type varBinding struct {
	Name      string
	Type      spec.Type
	Origin    spec.OriginID // non-empty for affine/linear bindings tracked in delta
	LenVar    string        // non-empty for Seq/Bytes bindings (e.g. "len#xs")
	RefID     string        // non-empty for frame receipt bindings
	RefTyp    *spec.TRef    // receipt metadata for $r / @r projections
	IsPart    bool          // true if receipt is an incomplete <part> (cannot use $r)
	IsCancel  bool          // true if receipt is a <cancel> (cannot cite or use $r)
	TailOrig  spec.OriginID // for <part> bindings: the Tail origin created by this part
	Span      spec.Span
	IsOuter   bool // marks binding from enclosing scope when checking a closure
	UseCount  int
	FromParam bool
}

type usingSlot struct {
	Name   string
	Origin spec.OriginID
	SlotID int
	Type   spec.Type
	Span   spec.Span
}

// checkCtx holds the local judgment contexts (K; Φ; Γ; Δ; p; ε; B; X).
type checkCtx struct {
	k           *staticEnv
	facts       []spec.Constraint
	gamma       map[string]*varBinding
	delta       map[spec.OriginID]spec.ResourceEntry
	consumed    map[spec.OriginID]spec.ResourceEntry
	pc          spec.Label
	allowedEff  spec.EffectRow
	observedEff spec.EffectRow
	cost        spec.CostSummary
	exits       spec.ExitMap
	retType     spec.Type
	circuit     spec.ScopeID
	senderTail  map[string]spec.OriginID
	questionAns map[string]spec.OriginID // question FrameID -> Answer OriginID
	frameRefs   map[string]*varBinding   // FrameID -> receipt binding
	usingSlots  []usingSlot
	control     spec.ControlSummary
	loopLabel   string
	inGuard     bool
	unreachable bool
	boundHere   map[string]bool

	// Closure capture tracking (non-nil only inside a closure body).
	isClosure    bool
	closureOnce  bool
	parentCtx    *checkCtx
	capturedList []spec.IRCapture
	capturedRes  []spec.ResourceEntry
	capturedSeen map[string]bool

	// Decision ruling tracking.
	isDecision   bool
	recourseList []spec.ExprIR
}

func newCheckCtx(k *staticEnv, ret spec.Type, allowedEff spec.EffectRow, circuit spec.ScopeID) *checkCtx {
	return &checkCtx{
		k:           k,
		pc:          spec.PublicLabel(),
		allowedEff:  allowedEff,
		observedEff: spec.PureEffects(),
		cost:        spec.CostSummary{},
		retType:     ret,
		circuit:     circuit,
		control: spec.ControlSummary{
			CaptureLabel: spec.PublicLabel(),
			RequiredSink: spec.NoReadersLabel(),
		},
	}
}

func cloneBindingMap(src map[string]*varBinding) map[string]*varBinding {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]*varBinding, len(src))
	for k, b := range src {
		cp := *b
		dst[k] = &cp
	}
	return dst
}

func (ctx *checkCtx) clone() *checkCtx {
	return &checkCtx{
		k:            ctx.k.clone(),
		facts:        append([]spec.Constraint(nil), ctx.facts...),
		gamma:        cloneBindingMap(ctx.gamma),
		delta:        cloneMap(ctx.delta),
		consumed:     cloneMap(ctx.consumed),
		pc:           ctx.pc,
		allowedEff:   ctx.allowedEff,
		observedEff:  ctx.observedEff,
		cost:         ctx.cost.Clone(),
		exits:        ctx.exits.Clone(),
		retType:      ctx.retType,
		circuit:      ctx.circuit,
		senderTail:   cloneMap(ctx.senderTail),
		questionAns:  cloneMap(ctx.questionAns),
		frameRefs:    cloneBindingMap(ctx.frameRefs),
		usingSlots:   append([]usingSlot(nil), ctx.usingSlots...),
		control:      ctx.control,
		loopLabel:    ctx.loopLabel,
		inGuard:      ctx.inGuard,
		unreachable:  ctx.unreachable,
		isClosure:    ctx.isClosure,
		closureOnce:  ctx.closureOnce,
		parentCtx:    ctx.parentCtx,
		capturedList: append([]spec.IRCapture(nil), ctx.capturedList...),
		capturedRes:  append([]spec.ResourceEntry(nil), ctx.capturedRes...),
		capturedSeen: cloneMap(ctx.capturedSeen),
		isDecision:   ctx.isDecision,
	}
}

func (ctx *checkCtx) addFact(con spec.Constraint) {
	s := con.String()
	for _, f := range ctx.facts {
		if f.String() == s {
			return
		}
	}
	ctx.facts = append(ctx.facts, con)
}

func (ctx *checkCtx) purgeFactsFor(name string) {
	if ctx == nil || name == "" || name == "_" || len(ctx.facts) == 0 {
		return
	}
	vName := "val#" + name
	lName := "len#" + name
	kept := ctx.facts[:0]
	for _, f := range ctx.facts {
		if constraintMentionsVar(f, vName) || constraintMentionsVar(f, lName) {
			continue
		}
		kept = append(kept, f)
	}
	ctx.facts = kept
}

func (ctx *checkCtx) addUnshadowedFactsFrom(src *checkCtx) {
	if src == nil {
		return
	}
	for _, f := range src.facts {
		if !factMentionsBound(f, src.boundHere) {
			ctx.addFact(f)
		}
	}
}

func (ctx *checkCtx) snapshotExitState(resLbl spec.Label) spec.ExitState {
	live := make(map[spec.OriginID]spec.ResourceEntry, len(ctx.delta))
	for o, e := range ctx.delta {
		if !e.Consumed {
			live[o] = e
		}
	}
	return spec.ExitState{
		Live:        live,
		ResultLabel: resLbl,
		PC:          ctx.pc,
		Facts:       append([]spec.Constraint(nil), ctx.facts...),
		Cost:        ctx.cost.Clone(),
	}
}

func (c *checker) addExit(ctx *checkCtx, kind spec.ExitKind, state spec.ExitState, span spec.Span) {
	if ctx.exits == nil {
		ctx.exits = make(spec.ExitMap, 1)
	}
	if existing, ok := ctx.exits[kind]; ok {
		joined, diag := c.joinExitStates(existing, state, span)
		c.addDiag(diag)
		ctx.exits[kind] = joined
		return
	}
	ctx.exits[kind] = state
}

func (c *checker) joinExitStates(a, b spec.ExitState, span spec.Span) (spec.ExitState, *spec.Diag) {
	if c.deps.Uses != nil {
		return c.deps.Uses.JoinExits(a, b, span)
	}
	return fallbackJoinExits(a, b, span)
}

func (c *checker) joinExitMaps(a, b spec.ExitMap, span spec.Span) (spec.ExitMap, []*spec.Diag) {
	if c.deps.Uses != nil {
		return c.deps.Uses.JoinExitMaps(a, b, span)
	}
	out := a.Clone()
	if out == nil && len(b) > 0 {
		out = make(spec.ExitMap, len(b))
	}
	var diags []*spec.Diag
	for k, bs := range b {
		if as, ok := out[k]; ok {
			j, d := fallbackJoinExits(as, bs, span)
			if d != nil {
				diags = append(diags, d)
			}
			out[k] = j
		} else {
			out[k] = bs.Clone()
		}
	}
	return out, diags
}

func fallbackJoinExits(a, b spec.ExitState, span spec.Span) (spec.ExitState, *spec.Diag) {
	out := spec.NewExitState(a.PC.Meet(b.PC))
	out.ResultLabel = a.ResultLabel.Meet(b.ResultLabel)
	for o, ea := range a.Live {
		if eb, ok := b.Live[o]; ok {
			if ea.Discipline == spec.UseLinear && ea.State != eb.State {
				return out, spec.NewDiag(spec.ErrUse, span, "linear resource %s has incompatible states across branches", o)
			}
			out.Live[o] = ea
		} else {
			if ea.Discipline == spec.UseLinear {
				return out, spec.NewDiag(spec.ErrUse, span, "linear resource %s (%s) not consistently handled across branches", ea.Binding, o)
			}
			out.Dropped = append(out.Dropped, o)
		}
	}
	for o, eb := range b.Live {
		if _, ok := a.Live[o]; !ok {
			if eb.Discipline == spec.UseLinear {
				return out, spec.NewDiag(spec.ErrUse, span, "linear resource %s (%s) not consistently handled across branches", eb.Binding, o)
			}
			out.Dropped = append(out.Dropped, o)
		}
	}
	// Keep common facts.
	for _, fa := range a.Facts {
		for _, fb := range b.Facts {
			if fa.String() == fb.String() {
				out.Facts = append(out.Facts, fa)
				break
			}
		}
	}
	return out, nil
}

func (c *checker) checkDischarged(live map[spec.OriginID]spec.ResourceEntry, allowed map[spec.OriginID]bool, span spec.Span) ([]spec.OriginID, []*spec.Diag) {
	if c.deps.Uses != nil {
		return c.deps.Uses.CheckDischarged(live, allowed, span)
	}
	var dropped []spec.OriginID
	var diags []*spec.Diag
	keys := make([]spec.OriginID, 0, len(live))
	for k := range live {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, o := range keys {
		e := live[o]
		if e.Consumed || allowed[o] {
			continue
		}
		if e.Discipline == spec.UseLinear {
			diags = append(diags, spec.NewDiag(
				spec.ErrUse,
				span,
				"undischarged linear resource %q (%s)",
				e.Binding, o,
			).WithOrigin(string(o)).WithRelated(e.Span, "bound here"))
		} else if e.Discipline == spec.UseAffine {
			dropped = append(dropped, o)
		}
	}
	return dropped, diags
}

func (c *checker) checkFlow(valLbl, pc, sink spec.Label, span spec.Span, reason string) *spec.Diag {
	valLbl = c.resolveLabel(valLbl)
	pc = c.resolveLabel(pc)
	sink = c.resolveLabel(sink)
	if c.deps.Uses != nil {
		return c.deps.Uses.CheckFlow(valLbl, pc, sink, span, reason)
	}
	eff := valLbl.Meet(pc)
	if !eff.FlowsTo(sink) {
		return spec.NewDiag(
			spec.ErrFlow,
			span,
			"information flow violation (%s): %s cannot flow to audience %s",
			reason, eff, sink,
		)
	}
	return nil
}

func (c *checker) checkScopeEscape(scope spec.ScopeID, t spec.Type, eff spec.EffectRow, span spec.Span) *spec.Diag {
	if c.deps.Uses != nil {
		if d := c.deps.Uses.CheckScopeEscape(scope, t, eff, span); d != nil {
			return d
		}
	}
	if containsStaticName(t, string(scope)) || effMentions(eff, string(scope)) {
		return spec.NewDiag(
			spec.ErrScope,
			span,
			"generative scope %s escapes its lexical lifetime in %s",
			scope, t,
		)
	}
	return nil
}

func (c *checker) recordEffect(ctx *checkCtx, eff spec.Effect, span spec.Span) {
	if isMetaName(eff.Index) {
		if sc, ok := c.scpMetaSol[eff.Index]; ok {
			eff.Index = string(c.resolveScope(sc))
		}
	}
	row := spec.NewEffectRow([]spec.Effect{eff}, "")
	if u, ok := ctx.observedEff.Union(row); ok {
		ctx.observedEff = u
	}
	allowed := c.resolveEffectRowVal(ctx.allowedEff)
	if !isMetaName(eff.Index) && !effHasMeta(allowed) {
		if eh, ok := c.deps.Uses.(usesEffectHook); ok && eh != nil {
			if d := eh.CheckEffect(eff, allowed, span); d != nil {
				c.addDiag(d)
			}
			return
		}
	}
	if d := c.subEffectRow(row, ctx.allowedEff, span); d != nil {
		c.addDiag(d)
	}
}

func (c *checker) recordEffectRow(ctx *checkCtx, eff spec.EffectRow, span spec.Span) {
	eff = c.resolveEffectRowVal(eff)
	if eff.IsPure() {
		return
	}
	if u, ok := ctx.observedEff.Union(eff); ok {
		ctx.observedEff = u
	}
	allowed := c.resolveEffectRowVal(ctx.allowedEff)
	if !effHasMeta(eff) && !effHasMeta(allowed) {
		if eh, ok := c.deps.Uses.(usesEffectHook); ok && eh != nil {
			if d := eh.CheckEffectRow(eff, allowed, span); d != nil {
				c.addDiag(d)
			}
			return
		}
	}
	if d := c.subEffectRow(eff, ctx.allowedEff, span); d != nil {
		c.addDiag(d)
	}
}

func (c *checker) chargePrimCost(ctx *checkCtx, op string, elemBound uint64, span spec.Span) {
	pc, ok := c.prof.PrimitiveCostOf(op)
	if !ok {
		c.addDiag(spec.NewDiag(
			spec.ErrTarget,
			span,
			"primitive %q is absent from profile %q work table",
			op, c.prof.Name,
		))
		return
	}
	steps := pc.Steps + pc.PerElement*elemBound
	delta := spec.CostSummary{
		Cumulative: map[string]*big.Int{"steps": new(big.Int).SetUint64(steps)},
		Depth:      1,
	}
	if pc.AllocBytes > 0 {
		b := new(big.Int).SetUint64(pc.AllocBytes)
		delta.Cumulative["alloc_bytes"] = new(big.Int).Set(b)
		delta.DeltaLow = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
		delta.DeltaHigh = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
		delta.Peak = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
	}
	ctx.cost = c.costSeq(ctx.cost, delta)
}

func (c *checker) costSeq(a, b spec.CostSummary) spec.CostSummary {
	if c.deps.Cost != nil {
		return c.deps.Cost.Seq(a, b)
	}
	if a.IsZero() {
		return b.Clone()
	}
	if b.IsZero() {
		return a.Clone()
	}
	out := a.Clone()
	if len(b.Cumulative) > 0 {
		if out.Cumulative == nil {
			out.Cumulative = make(map[string]*big.Int, len(b.Cumulative))
		}
		for k, v := range b.Cumulative {
			if out.Cumulative[k] == nil {
				out.Cumulative[k] = new(big.Int).Set(v)
			} else {
				out.Cumulative[k] = new(big.Int).Add(out.Cumulative[k], v)
			}
		}
	}
	if len(b.DeltaLow) > 0 {
		if out.DeltaLow == nil {
			out.DeltaLow = make(map[string]*big.Int, len(b.DeltaLow))
		}
		for k, v := range b.DeltaLow {
			if out.DeltaLow[k] == nil {
				out.DeltaLow[k] = new(big.Int).Set(v)
			} else {
				out.DeltaLow[k] = new(big.Int).Add(out.DeltaLow[k], v)
			}
		}
	}
	if len(b.DeltaHigh) > 0 {
		if out.DeltaHigh == nil {
			out.DeltaHigh = make(map[string]*big.Int, len(b.DeltaHigh))
		}
		for k, v := range b.DeltaHigh {
			if out.DeltaHigh[k] == nil {
				out.DeltaHigh[k] = new(big.Int).Set(v)
			} else {
				out.DeltaHigh[k] = new(big.Int).Add(out.DeltaHigh[k], v)
			}
		}
	}
	if len(b.Peak) > 0 {
		if out.Peak == nil {
			out.Peak = make(map[string]*big.Int, len(b.Peak))
		}
		for k, pb := range b.Peak {
			da := a.DeltaHigh[k]
			var cand *big.Int
			if da == nil {
				cand = new(big.Int).Set(pb)
			} else {
				cand = new(big.Int).Add(da, pb)
			}
			pa := out.Peak[k]
			if pa == nil || cand.Cmp(pa) > 0 {
				out.Peak[k] = cand
			}
		}
	}
	out.Depth = a.Depth + b.Depth
	return out
}

func (c *checker) costBranch(a, b spec.CostSummary) spec.CostSummary {
	if c.deps.Cost != nil {
		return c.deps.Cost.Branch(a, b)
	}
	if a.IsZero() {
		return b.Clone()
	}
	if b.IsZero() {
		return a.Clone()
	}
	out := a.Clone()
	if len(b.Cumulative) > 0 {
		if out.Cumulative == nil {
			out.Cumulative = make(map[string]*big.Int, len(b.Cumulative))
		}
		for k, v := range b.Cumulative {
			if out.Cumulative[k] == nil || v.Cmp(out.Cumulative[k]) > 0 {
				out.Cumulative[k] = new(big.Int).Set(v)
			}
		}
	}
	if len(b.Peak) > 0 {
		if out.Peak == nil {
			out.Peak = make(map[string]*big.Int, len(b.Peak))
		}
		for k, v := range b.Peak {
			if out.Peak[k] == nil || v.Cmp(out.Peak[k]) > 0 {
				out.Peak[k] = new(big.Int).Set(v)
			}
		}
	}
	if b.Depth > out.Depth {
		out.Depth = b.Depth
	}
	return out
}

func (c *checker) costLoop(body spec.CostSummary, count uint64) spec.CostSummary {
	if c.deps.Cost != nil {
		return c.deps.Cost.Loop(body, count)
	}
	if count == 0 || body.IsZero() {
		return spec.CostSummary{}
	}
	var out spec.CostSummary
	cnt := new(big.Int).SetUint64(count)
	if len(body.Cumulative) > 0 {
		out.Cumulative = make(map[string]*big.Int, len(body.Cumulative))
		for k, v := range body.Cumulative {
			out.Cumulative[k] = new(big.Int).Mul(v, cnt)
		}
	}
	if len(body.DeltaLow) > 0 {
		out.DeltaLow = make(map[string]*big.Int, len(body.DeltaLow))
		for k, v := range body.DeltaLow {
			out.DeltaLow[k] = new(big.Int).Mul(v, cnt)
		}
	}
	if len(body.DeltaHigh) > 0 {
		out.DeltaHigh = make(map[string]*big.Int, len(body.DeltaHigh))
		for k, v := range body.DeltaHigh {
			out.DeltaHigh[k] = new(big.Int).Mul(v, cnt)
		}
	}
	if len(body.Peak) > 0 {
		out.Peak = make(map[string]*big.Int, len(body.Peak))
		for k, p := range body.Peak {
			pk := new(big.Int).Set(p)
			if dh := body.DeltaHigh[k]; dh != nil && dh.Sign() > 0 && count > 1 {
				pk.Add(pk, new(big.Int).Mul(dh, new(big.Int).SetUint64(count-1)))
			}
			out.Peak[k] = pk
		}
	}
	out.Depth = body.Depth * count
	return out
}

// bindVar inserts a binding into Γ (reusable) or Δ (affine/linear), attaching
// sequence length witnesses and arithmetic interval facts into Φ.
func (c *checker) bindVar(ctx *checkCtx, name string, ty spec.Type, reuseOrig spec.OriginID, span spec.Span) *varBinding {
	ty = c.resolveType(ty, ctx.k)
	disc := c.typeDiscipline(ty)
	var orig spec.OriginID
	if disc != spec.UseReusable {
		if reuseOrig != "" {
			orig = reuseOrig
		} else {
			orig = c.freshOrigin(name)
		}
		sc, _ := typeScopeID(ty)
		state := ""
		if ep, ok := unwrapNoLabel(ty).(*spec.TEndpoint); ok {
			state = ep.State
		}
		putMap(&ctx.delta, orig, spec.ResourceEntry{
			Origin:     orig,
			Binding:    name,
			Type:       ty,
			Discipline: disc,
			Scope:      sc,
			State:      state,
			Span:       span,
		})
		c.recordOwnership(span, "bind", orig, name, disc.String())
	}

	b := &varBinding{
		Name:   name,
		Type:   ty,
		Origin: orig,
		Span:   span,
	}

	if name != "_" && name != "" {
		ctx.purgeFactsFor(name)
		if ctx.boundHere == nil {
			ctx.boundHere = map[string]bool{}
		}
		ctx.boundHere[name] = true
	}

	// Register sequence / bytes length witness & quantity bounds in Φ.
	inner := unwrapNoLabel(ty)
	switch x := inner.(type) {
	case *spec.TSeq:
		lv := "len#" + name
		b.LenVar = lv
		nv := spec.NatVar(lv)
		if x.Low.Equal(x.High) {
			ctx.facts = append(ctx.facts, spec.CEq(nv, x.Low))
		} else {
			ctx.facts = append(ctx.facts, spec.CLeq(x.Low, nv), spec.CLeq(nv, x.High))
		}
	case *spec.TBytes:
		lv := "len#" + name
		b.LenVar = lv
		nv := spec.NatVar(lv)
		if x.Low.Equal(x.High) {
			ctx.facts = append(ctx.facts, spec.CEq(nv, x.Low))
		} else {
			ctx.facts = append(ctx.facts, spec.CLeq(x.Low, nv), spec.CLeq(nv, x.High))
		}
	case *spec.TQuantity:
		nv := spec.NatVar("val#" + name)
		if x.Low.Equal(x.High) {
			ctx.facts = append(ctx.facts, spec.CEq(nv, x.Low))
		} else {
			ctx.facts = append(ctx.facts, spec.CLeq(x.Low, nv), spec.CLeq(nv, x.High))
		}
	case *spec.TFin:
		nv := spec.NatVar("val#" + name)
		ctx.facts = append(ctx.facts, spec.CLeq(spec.NatConst(0), nv), spec.CLt(nv, x.N))
	case *spec.TRef:
		b.RefID = x.FrameID
		b.RefTyp = x
		if x.FrameID != "" {
			putMap(&ctx.frameRefs, x.FrameID, b)
		}
	}

	if name != "_" && name != "" {
		putMap(&ctx.gamma, name, b)
	}
	return b
}

type freeVarRef struct {
	Name string
	Span spec.Span
}

// hasLexicalVar reports whether name is bound in ctx or an enclosing closure scope.
func hasLexicalVar(ctx *checkCtx, name string) bool {
	for cur := ctx; cur != nil; cur = cur.parentCtx {
		if _, ok := cur.gamma[name]; ok {
			return true
		}
	}
	return false
}

// collectClosureFreeVars returns unique free variable names referenced in x
// in deterministic source order, respecting shadowing by parameters, patterns,
// local bindings, and nested closures (T04-02).
func collectClosureFreeVars(x *spec.ClosureExpr) []freeVarRef {
	bound := make(map[string]bool, len(x.Params))
	for _, p := range x.Params {
		if p.Name != "" && p.Name != "_" {
			bound[p.Name] = true
		}
	}
	seen := map[string]bool{}
	var out []freeVarRef

	cloneBound := func(src map[string]bool) map[string]bool {
		cp := make(map[string]bool, len(src)+4)
		for k, v := range src {
			cp[k] = v
		}
		return cp
	}
	addRef := func(name string, span spec.Span, b map[string]bool) {
		if name == "" || name == "_" || b[name] || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, freeVarRef{Name: name, Span: span})
	}

	var walkExpr func(e spec.Expr, b map[string]bool)
	var walkStmts func(stmts []spec.Stmt, b map[string]bool)
	var walkPat func(p spec.Pattern, b map[string]bool)

	walkPat = func(p spec.Pattern, b map[string]bool) {
		if p == nil {
			return
		}
		switch pt := p.(type) {
		case *spec.VarPat:
			if pt.Name != "" && pt.Name != "_" {
				b[pt.Name] = true
			}
		case *spec.LitPat:
			walkExpr(pt.Expr, b)
		case *spec.RangePat:
			walkExpr(pt.Low, b)
			walkExpr(pt.High, b)
		case *spec.CtorPat:
			for _, a := range pt.Args {
				walkPat(a, b)
			}
		case *spec.TuplePat:
			for _, el := range pt.Elems {
				walkPat(el, b)
			}
		}
	}

	walkStmts = func(stmts []spec.Stmt, b map[string]bool) {
		for _, st := range stmts {
			if st == nil {
				continue
			}
			switch s := st.(type) {
			case *spec.BindStmt:
				walkExpr(s.Value, b)
				walkPat(s.Pattern, b)
			case *spec.ReturnStmt:
				walkExpr(s.Value, b)
			case *spec.ExprStmt:
				walkExpr(s.Expr, b)
			case *spec.IfStmt:
				walkExpr(s.Cond, b)
				walkStmts(s.Then, cloneBound(b))
				walkStmts(s.Else, cloneBound(b))
			case *spec.RepeatStmt:
				walkStmts(s.Body, cloneBound(b))
			case *spec.EncoreStmt:
				walkStmts(s.Body, cloneBound(b))
				hb := cloneBound(b)
				if s.ErrVar != "" && s.ErrVar != "_" {
					hb[s.ErrVar] = true
				}
				walkStmts(s.Handler, hb)
			case *spec.RecourseHandlerStmt:
				walkStmts(s.Body, cloneBound(b))
				hb := cloneBound(b)
				if s.ErrVar != "" && s.ErrVar != "_" {
					hb[s.ErrVar] = true
				}
				walkStmts(s.Handler, hb)
			case *spec.RecourseNoteStmt:
				walkExpr(s.Value, b)
			case *spec.UsingStmt:
				walkExpr(s.Value, b)
				ub := cloneBound(b)
				if s.Name != "" && s.Name != "_" {
					ub[s.Name] = true
				}
				walkStmts(s.Body, ub)
			case *spec.ScopeStmt:
				walkExpr(s.Issuer, b)
				walkStmts(s.Body, cloneBound(b))
			case *spec.OpenStmt:
				walkExpr(s.Target, b)
				ob := cloneBound(b)
				if s.Binding != "" && s.Binding != "_" {
					ob[s.Binding] = true
				}
				walkStmts(s.Body, ob)
			case *spec.ExpectStmt:
				walkExpr(s.Cond, b)
			case *spec.ServeStmt:
				walkExpr(s.Value, b)
			case *spec.RulingStmt:
				walkExpr(s.Payload, b)
				walkExpr(s.Reason, b)
			case *spec.FailStmt:
				walkExpr(s.Message, b)
			case *spec.FrameStmt:
				walkExpr(s.Payload, b)
				if s.Ref != "" {
					addRef(s.Ref, s.Span, b)
				}
				if s.Target != "" && s.Target != "_" {
					b[s.Target] = true
				}
			}
		}
	}

	walkExpr = func(e spec.Expr, b map[string]bool) {
		if e == nil {
			return
		}
		switch ex := e.(type) {
		case *spec.IdentExpr:
			if ex.Prefix == 0 && ex.Name == "None" {
				return
			}
			addRef(ex.Name, ex.Span, b)
		case *spec.TupleExpr:
			for _, el := range ex.Elems {
				walkExpr(el, b)
			}
		case *spec.ListExpr:
			for _, el := range ex.Elems {
				walkExpr(el, b)
			}
		case *spec.RecordExpr:
			walkExpr(ex.Spread, b)
			for _, f := range ex.Fields {
				walkExpr(f.Value, b)
			}
		case *spec.FieldAccessExpr:
			walkExpr(ex.Target, b)
		case *spec.CallExpr:
			walkExpr(ex.Callee, b)
			for _, a := range ex.Args {
				walkExpr(a, b)
			}
			for _, na := range ex.NamedArgs {
				walkExpr(na.Value, b)
			}
		case *spec.UnaryExpr:
			walkExpr(ex.Expr, b)
		case *spec.BinaryExpr:
			walkExpr(ex.Left, b)
			walkExpr(ex.Right, b)
		case *spec.IfExpr:
			walkExpr(ex.Cond, b)
			walkExpr(ex.Then, b)
			walkExpr(ex.Else, b)
		case *spec.MatchExpr:
			for _, sc := range ex.Scrutinees {
				walkExpr(sc, b)
			}
			for _, arm := range ex.Arms {
				ab := cloneBound(b)
				for _, pt := range arm.Patterns {
					walkPat(pt, ab)
				}
				walkExpr(arm.Guard, ab)
				walkExpr(arm.Body, ab)
				walkStmts(arm.Stmts, ab)
			}
		case *spec.ClosureExpr:
			cb := cloneBound(b)
			for _, p := range ex.Params {
				if p.Name != "" && p.Name != "_" {
					cb[p.Name] = true
				}
			}
			if len(ex.Stmts) > 0 {
				walkStmts(ex.Stmts, cb)
			} else {
				walkExpr(ex.Body, cb)
			}
		case *spec.PackExpr:
			walkExpr(ex.Value, b)
		case *spec.OpenExpr:
			walkExpr(ex.Target, b)
			ob := cloneBound(b)
			if ex.Binding != "" && ex.Binding != "_" {
				ob[ex.Binding] = true
			}
			walkExpr(ex.Body, ob)
		case *spec.FrameExpr:
			walkExpr(ex.Payload, b)
			if ex.Ref != "" {
				addRef(ex.Ref, ex.Span, b)
			}
		case *spec.AscribeExpr:
			walkExpr(ex.Expr, b)
		case *spec.SendActorExpr:
			walkExpr(ex.Target, b)
			walkExpr(ex.Payload, b)
		case *spec.AwaitExpr:
			walkExpr(ex.Target, b)
			walkExpr(ex.Timeout, b)
		case *spec.TallyExpr:
			walkExpr(ex.Target, b)
			walkExpr(ex.Word, b)
			walkExpr(ex.Quorum, b)
		}
	}

	if len(x.Stmts) > 0 {
		walkStmts(x.Stmts, bound)
	} else {
		walkExpr(x.Body, bound)
	}
	return out
}

// lookupVar finds a variable in ctx or captures it from an enclosing closure scope.
func (c *checker) lookupVar(ctx *checkCtx, name string, span spec.Span) (*varBinding, bool) {
	if b, ok := ctx.gamma[name]; ok {
		return b, true
	}
	if ctx.isClosure && ctx.parentCtx != nil {
		if pb, ok := c.lookupVar(ctx.parentCtx, name, span); ok {
			// Record closure capture once per free outer name.
			if !ctx.capturedSeen[name] {
				if ctx.capturedSeen == nil {
					ctx.capturedSeen = make(map[string]bool, 4)
				}
				ctx.capturedSeen[name] = true
				_, lbl := spec.UnwrapLabel(pb.Type)
				ctx.control.CaptureLabel = ctx.control.CaptureLabel.Meet(lbl)
				disc := c.typeDiscipline(pb.Type)
				move := disc != spec.UseReusable
				ctx.capturedList = append(ctx.capturedList, spec.IRCapture{
					Name:   name,
					Origin: pb.Origin,
					Move:   move,
					Type:   pb.Type,
				})
				var entry spec.ResourceEntry
				if move && pb.Origin != "" {
					if e, ok := ctx.parentCtx.delta[pb.Origin]; ok && !e.Consumed {
						entry = e
						// Transfer ownership of captured linear/affine resource into closure.
						e.Consumed = true
						e.ConsumedAt = span
						e.ConsumedMsg = "captured by closure"
						putMap(&ctx.parentCtx.consumed, pb.Origin, e)
						delete(ctx.parentCtx.delta, pb.Origin)
						putMap(&ctx.delta, pb.Origin, spec.ResourceEntry{
							Origin:     pb.Origin,
							Binding:    name,
							Type:       pb.Type,
							Discipline: disc,
							Scope:      e.Scope,
							State:      e.State,
							Span:       span,
						})
					} else {
						c.addDiag(spec.NewDiag(
							spec.ErrUse,
							span,
							"captured resource %q was already consumed",
							name,
						).WithOrigin(string(pb.Origin)))
						entry = spec.ResourceEntry{
							Origin:     pb.Origin,
							Binding:    name,
							Type:       pb.Type,
							Discipline: disc,
							Span:       span,
						}
					}
				} else {
					sc, _ := typeScopeID(pb.Type)
					entry = spec.ResourceEntry{
						Origin:     pb.Origin,
						Binding:    name,
						Type:       pb.Type,
						Discipline: disc,
						Scope:      sc,
						Span:       span,
					}
				}
				ctx.capturedRes = append(ctx.capturedRes, entry)
			}
			cp := *pb
			cp.IsOuter = true
			putMap(&ctx.gamma, name, &cp)
			return &cp, true
		}
	}
	return nil, false
}

// useVar reads or moves a variable, emitting explicit IRVar/IRCopy or IRMove.
func (c *checker) useVar(ctx *checkCtx, name string, span spec.Span) (spec.ExprIR, spec.Type) {
	b, ok := c.lookupVar(ctx, name, span)
	if !ok {
		// Check module-level input declarations.
		if inTy, okIn := c.inputTypes[name]; okIn {
			return &spec.IRVar{Name: name, Type: inTy, Span: span}, inTy
		}
		// Check top-level refrains as first-class function values!
		if sig, okFn := c.refrainSigs[name]; okFn {
			if len(sig.Params) > 0 {
				c.addDiag(spec.NewDiag(
					spec.ErrInfer,
					span,
					"polymorphic refrain %q requires explicit call or instantiation",
					name,
				))
			}
			ps := make([]spec.Type, len(sig.Args))
			for i, a := range sig.Args {
				ps[i] = a.Type
			}
			ft := &spec.TFn{
				Params:  ps,
				Ret:     sig.Ret,
				Effects: sig.Effects,
				Control: c.refrainControl(name),
			}
			return &spec.IRVar{Name: name, Type: ft, Span: span}, ft
		}
		c.addDiag(spec.NewDiag(spec.ErrType, span, "unbound identifier %q", name))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRVar{Name: name, Type: u, Span: span}, u
	}

	ty := c.resolveType(b.Type, ctx.k)
	if b.Origin == "" {
		b.UseCount++
		if b.UseCount > 1 {
			c.recordOwnership(span, "copy", "", name, "reusable copy")
			return &spec.IRCopy{Name: name, Type: ty, Span: span}, ty
		}
		return &spec.IRVar{Name: name, Type: ty, Span: span}, ty
	}

	// Affine or linear resource!
	if ctx.inGuard {
		c.addDiag(spec.NewDiag(
			spec.ErrUse,
			span,
			"cannot move %s binding %q inside a match guard",
			c.typeDiscipline(ty), name,
		).WithOrigin(string(b.Origin)))
		return &spec.IRVar{Name: name, Origin: b.Origin, Type: ty, Span: span}, ty
	}
	entry, live := ctx.delta[b.Origin]
	if !live || entry.Consumed {
		diag := spec.NewDiag(
			spec.ErrUse,
			span,
			"%s resource %q has already been consumed or moved",
			c.typeDiscipline(ty), name,
		).WithOrigin(string(b.Origin))
		if prev, okPrev := ctx.consumed[b.Origin]; okPrev && !prev.ConsumedAt.IsZero() {
			diag.WithRelated(prev.ConsumedAt, "previously consumed here")
		}
		c.addDiag(diag)
		return &spec.IRMove{Name: name, Origin: b.Origin, Type: ty, Span: span}, ty
	}
	entry.Consumed = true
	entry.ConsumedAt = span
	entry.ConsumedMsg = "moved"
	putMap(&ctx.consumed, b.Origin, entry)
	delete(ctx.delta, b.Origin)
	c.recordOwnership(span, "move", b.Origin, name, entry.Discipline.String())
	return &spec.IRMove{Name: name, Origin: b.Origin, Type: ty, Span: span}, ty
}

func (c *checker) refrainControl(name string) spec.ControlSummary {
	for _, r := range c.mod.Refrains {
		if r.Name == name {
			return r.Control
		}
	}
	return spec.ControlSummary{
		CaptureLabel: spec.PublicLabel(),
		RequiredSink: spec.NoReadersLabel(),
	}
}

func (c *checker) preseedRefrainControls() {
	summaries := map[string]spec.ControlSummary{}
	edges := map[string][]string{}
	var order []string
	for _, d := range c.file.Decls {
		rd, ok := d.(*spec.RefrainDecl)
		if !ok || rd == nil {
			continue
		}
		order = append(order, rd.Name)
		sig := c.refrainSigs[rd.Name]
		paramPermits := map[string]spec.Label{}
		paramNames := map[string]bool{}
		if sig != nil {
			for _, a := range sig.Args {
				paramNames[a.Name] = true
				if pm, okP := unwrapNoLabel(a.Type).(*spec.TPermit); okP {
					paramPermits[a.Name] = pm.Audience
				}
			}
		}
		ctrl := spec.ControlSummary{
			CaptureLabel: spec.PublicLabel(),
			RequiredSink: spec.NoReadersLabel(),
		}
		edgeSeen := map[string]bool{}
		c.collectDirectControlStmts(rd.Body, paramNames, paramPermits, &ctrl, &edges, rd.Name, edgeSeen)
		summaries[rd.Name] = ctrl
	}
	changed := true
	for changed {
		changed = false
		for _, caller := range order {
			cur := summaries[caller]
			next := cur
			for _, callee := range edges[caller] {
				next = mergeControlSummaries(next, summaries[callee])
			}
			if !controlSummaryEqual(cur, next) {
				summaries[caller] = next
				changed = true
			}
		}
	}
	for _, name := range order {
		c.mod.Refrains = append(c.mod.Refrains, spec.RefrainIR{
			Name:    name,
			Control: summaries[name],
		})
	}
}

func controlSummaryEqual(a, b spec.ControlSummary) bool {
	return a.HasLatentSink == b.HasLatentSink &&
		a.InActorHandler == b.InActorHandler &&
		a.ReadsPrevious == b.ReadsPrevious &&
		a.SendsMessage == b.SendsMessage &&
		a.CaptureLabel.Equal(b.CaptureLabel) &&
		a.RequiredSink.Equal(b.RequiredSink)
}

func (c *checker) propagateRefrainControls() {
	idxByName := make(map[string]int, len(c.mod.Refrains))
	for i := range c.mod.Refrains {
		idxByName[c.mod.Refrains[i].Name] = i
	}
	changed := true
	for changed {
		changed = false
		for i := range c.mod.Refrains {
			caller := c.mod.Refrains[i].Name
			cur := c.mod.Refrains[i].Control
			next := cur
			for callee := range c.callEdges[caller] {
				if j, ok := idxByName[callee]; ok {
					next = mergeControlSummaries(next, c.mod.Refrains[j].Control)
				}
			}
			if !controlSummaryEqual(cur, next) {
				c.mod.Refrains[i].Control = next
				changed = true
			}
		}
	}
}

// propagateRefrainCosts folds non-self callee CostSummaries (order-independently,
// using the exact Recheck IR cost evaluator and symbolic cost.EvalCostExpr) into
// every refrain's Cost and LocalCost before Pass 4 evaluates EvalRecursionBound
// and Cost.CheckAdmission.
func (c *checker) propagateRefrainCosts() {
	if len(c.mod.Refrains) == 0 {
		return
	}
	r := newRechecker(c.mod, c.deps, c.prof)
	r.addImports(c.imports)
	for _, rf := range c.mod.Refrains {
		r.refrainByName[rf.Name] = rf
	}
	for i := range c.mod.Refrains {
		rf := &c.mod.Refrains[i]
		irCost := r.refrainBodyCost(*rf, map[string]bool{rf.Name: true})
		rf.Cost = mergeCostUpper(rf.Cost, irCost)

		// Also lower rf.Body into a symbolic spec.CostExpr (with CostSum for repeats/retries)
		// and evaluate via cost.EvalCostExpr so closed-form Faulhaber bounds enforce admission.
		ce := buildIRCostExpr(r, rf.Body, rf.Name, map[string]bool{rf.Name: true})
		iv := cost.EvalCostExpr(ce, nil, c.prof.MaxExpandedSteps)
		if iv.High != nil && iv.High.Sign() > 0 {
			curSteps := costBigOrZero(rf.Cost.Cumulative, "steps")
			if iv.High.Cmp(curSteps) > 0 {
				if rf.Cost.Cumulative == nil {
					rf.Cost.Cumulative = make(map[string]*big.Int, 1)
				}
				rf.Cost.Cumulative["steps"] = new(big.Int).Set(iv.High)
			}
		}

		if rf.IsRecursive {
			if st := costBigOrZero(rf.Cost.Cumulative, "steps"); st.IsUint64() && st.Uint64() > rf.LocalCost {
				rf.LocalCost = st.Uint64()
			} else if !st.IsUint64() && st.Sign() > 0 {
				rf.LocalCost = math.MaxUint64
			}
			r.refrainByName[rf.Name] = *rf
		}
		if st := costBigOrZero(rf.Cost.Cumulative, "steps"); st.IsUint64() {
			steps := st.Uint64()
			if steps == 0 {
				steps = 1
			}
			c.explainCosts[rf.Name] = fmt.Sprintf("steps<=%d, depth<=%d", steps, rf.Cost.Depth)
		}
		if rf.Export {
			rf.Cost = rf.Cost.Materialize()
		}
	}
}

func costExprConst(v *big.Int) spec.CostExpr {
	if v == nil || v.Sign() <= 0 {
		return spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(0)}
	}
	return spec.CostExpr{Tag: spec.CostConst, Const: new(big.Int).Set(v)}
}

func costExprAdd(children ...spec.CostExpr) spec.CostExpr {
	var nonZero []spec.CostExpr
	for _, ch := range children {
		if ch.Tag == spec.CostConst && (ch.Const == nil || ch.Const.Sign() == 0) {
			continue
		}
		nonZero = append(nonZero, ch)
	}
	if len(nonZero) == 0 {
		return spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(0)}
	}
	if len(nonZero) == 1 {
		return nonZero[0]
	}
	return spec.CostExpr{Tag: spec.CostAdd, Children: nonZero}
}

func costExprMax(children ...spec.CostExpr) spec.CostExpr {
	if len(children) == 0 {
		return spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(0)}
	}
	if len(children) == 1 {
		return children[0]
	}
	return spec.CostExpr{Tag: spec.CostMax, Children: children}
}

// buildIRCostExpr lowers an elaborated ExprIR into a symbolic spec.CostExpr
// evaluated by cost.EvalCostExpr (using CostSum for IRRepeat/IREncore).
func buildIRCostExpr(r *rechecker, ir spec.ExprIR, currentFn string, visiting map[string]bool) spec.CostExpr {
	if ir == nil {
		return spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(0)}
	}
	switch e := ir.(type) {
	case *spec.IRLet:
		return costExprAdd(
			buildIRCostExpr(r, e.Value, currentFn, visiting),
			buildIRCostExpr(r, e.Body, currentFn, visiting),
		)
	case *spec.IRSeq:
		ch := make([]spec.CostExpr, 0, len(e.Steps))
		for _, s := range e.Steps {
			ch = append(ch, buildIRCostExpr(r, s, currentFn, visiting))
		}
		return costExprAdd(ch...)
	case *spec.IRTuple:
		ch := make([]spec.CostExpr, 0, len(e.Elems))
		for _, el := range e.Elems {
			ch = append(ch, buildIRCostExpr(r, el, currentFn, visiting))
		}
		return costExprAdd(ch...)
	case *spec.IRList:
		ch := make([]spec.CostExpr, 0, len(e.Elems))
		for _, el := range e.Elems {
			ch = append(ch, buildIRCostExpr(r, el, currentFn, visiting))
		}
		return costExprAdd(ch...)
	case *spec.IRRecord:
		ch := make([]spec.CostExpr, 0, len(e.Fields))
		for _, f := range e.Fields {
			ch = append(ch, buildIRCostExpr(r, f.Value, currentFn, visiting))
		}
		return costExprAdd(ch...)
	case *spec.IRCtor:
		ch := make([]spec.CostExpr, 0, len(e.Args))
		for _, a := range e.Args {
			ch = append(ch, buildIRCostExpr(r, a, currentFn, visiting))
		}
		return costExprAdd(ch...)
	case *spec.IRField:
		return buildIRCostExpr(r, e.Target, currentFn, visiting)
	case *spec.IRCoerce:
		return buildIRCostExpr(r, e.Value, currentFn, visiting)
	case *spec.IRPack:
		return buildIRCostExpr(r, e.Value, currentFn, visiting)
	case *spec.IROpen:
		return costExprAdd(
			buildIRCostExpr(r, e.Target, currentFn, visiting),
			buildIRCostExpr(r, e.Body, currentFn, visiting),
		)
	case *spec.IRIf:
		return costExprAdd(
			buildIRCostExpr(r, e.Cond, currentFn, visiting),
			costExprMax(
				buildIRCostExpr(r, e.Then, currentFn, visiting),
				buildIRCostExpr(r, e.Else, currentFn, visiting),
			),
		)
	case *spec.IRCase:
		ch := make([]spec.CostExpr, 0, len(e.Scrutinees)+1)
		for _, sc := range e.Scrutinees {
			ch = append(ch, buildIRCostExpr(r, sc, currentFn, visiting))
		}
		if len(e.Arms) > 0 {
			arms := make([]spec.CostExpr, len(e.Arms))
			for i, a := range e.Arms {
				arms[i] = buildIRCostExpr(r, a.Body, currentFn, visiting)
			}
			ch = append(ch, costExprMax(arms...))
		}
		return costExprAdd(ch...)
	case *spec.IRHandle:
		bc := buildIRCostExpr(r, e.Body, currentFn, visiting)
		hc := buildIRCostExpr(r, e.Handler, currentFn, visiting)
		return costExprMax(bc, costExprAdd(bc, hc))
	case *spec.IREncore:
		bodyCE := buildIRCostExpr(r, e.Body, currentFn, visiting)
		lim := spec.CostExpr{Tag: spec.CostConst, Const: new(big.Int).SetUint64(e.Retries + 1)}
		loopCE := spec.CostExpr{
			Tag:      spec.CostSum,
			BoundVar: "$retry",
			Limit:    &lim,
			Children: []spec.CostExpr{bodyCE},
		}
		if e.Handler != nil {
			return costExprAdd(loopCE, buildIRCostExpr(r, e.Handler, currentFn, visiting))
		}
		return loopCE
	case *spec.IRRepeat:
		bodyCE := buildIRCostExpr(r, e.Body, currentFn, visiting)
		lim := spec.CostExpr{Tag: spec.CostConst, Const: new(big.Int).SetUint64(e.Count)}
		return spec.CostExpr{
			Tag:      spec.CostSum,
			BoundVar: "$iter",
			Limit:    &lim,
			Children: []spec.CostExpr{bodyCE},
		}
	case *spec.IRUsing:
		return costExprAdd(
			buildIRCostExpr(r, e.Value, currentFn, visiting),
			buildIRCostExpr(r, e.Body, currentFn, visiting),
		)
	case *spec.IRScope:
		return costExprAdd(
			buildIRCostExpr(r, e.Issuer, currentFn, visiting),
			buildIRCostExpr(r, e.Body, currentFn, visiting),
		)
	case *spec.IRReturn:
		return buildIRCostExpr(r, e.Value, currentFn, visiting)
	case *spec.IRFail:
		return costExprAdd(
			buildIRCostExpr(r, e.Message, currentFn, visiting),
			buildIRCostExpr(r, e.Payload, currentFn, visiting),
		)
	case *spec.IRFrameSend:
		delta := r.primTableDelta(e.Kind, 0)
		return costExprAdd(
			costExprConst(costBigOrZero(delta.Cumulative, "steps")),
			buildIRCostExpr(r, e.Payload, currentFn, visiting),
		)
	case *spec.IRServe:
		return buildIRCostExpr(r, e.Value, currentFn, visiting)
	case *spec.IRPrim:
		ch := make([]spec.CostExpr, 0, len(e.Args)+1)
		for _, a := range e.Args {
			ch = append(ch, buildIRCostExpr(r, a, currentFn, visiting))
		}
		delta := r.recheckPrimCost(e)
		ch = append(ch, costExprConst(costBigOrZero(delta.Cumulative, "steps")))
		return costExprAdd(ch...)
	case *spec.IRApply:
		ch := make([]spec.CostExpr, 0, len(e.Args)+2)
		ch = append(ch, buildIRCostExpr(r, e.Callee, currentFn, visiting))
		for _, a := range e.Args {
			ch = append(ch, buildIRCostExpr(r, a, currentFn, visiting))
		}
		if v, ok := e.Callee.(*spec.IRVar); ok {
			if callee, exists := r.refrainByName[v.Name]; exists && v.Name != currentFn && !visiting[v.Name] {
				if callee.IsRecursive {
					ch = append(ch, costExprConst(costBigOrZero(callee.Cost.Cumulative, "steps")))
				} else {
					visiting[v.Name] = true
					ch = append(ch, buildIRCostExpr(r, callee.Body, callee.Name, visiting))
					delete(visiting, v.Name)
				}
			}
		}
		return costExprAdd(ch...)
	}
	return spec.CostExpr{Tag: spec.CostConst, Const: big.NewInt(0)}
}

func mergeCostUpper(a, b spec.CostSummary) spec.CostSummary {
	out := a.Clone()
	if len(b.Cumulative) > 0 {
		if out.Cumulative == nil {
			out.Cumulative = make(map[string]*big.Int, len(b.Cumulative))
		}
		for k, v := range b.Cumulative {
			if v == nil {
				continue
			}
			if out.Cumulative[k] == nil || v.Cmp(out.Cumulative[k]) > 0 {
				out.Cumulative[k] = new(big.Int).Set(v)
			}
		}
	}
	if len(b.Peak) > 0 {
		if out.Peak == nil {
			out.Peak = make(map[string]*big.Int, len(b.Peak))
		}
		for k, v := range b.Peak {
			if v == nil {
				continue
			}
			if out.Peak[k] == nil || v.Cmp(out.Peak[k]) > 0 {
				out.Peak[k] = new(big.Int).Set(v)
			}
		}
	}
	if len(b.DeltaLow) > 0 {
		if out.DeltaLow == nil {
			out.DeltaLow = make(map[string]*big.Int, len(b.DeltaLow))
		}
		for k, v := range b.DeltaLow {
			if v == nil {
				continue
			}
			if out.DeltaLow[k] == nil || v.Cmp(out.DeltaLow[k]) < 0 {
				out.DeltaLow[k] = new(big.Int).Set(v)
			}
		}
	}
	if len(b.DeltaHigh) > 0 {
		if out.DeltaHigh == nil {
			out.DeltaHigh = make(map[string]*big.Int, len(b.DeltaHigh))
		}
		for k, v := range b.DeltaHigh {
			if v == nil {
				continue
			}
			if out.DeltaHigh[k] == nil || v.Cmp(out.DeltaHigh[k]) > 0 {
				out.DeltaHigh[k] = new(big.Int).Set(v)
			}
		}
	}
	if b.Depth > out.Depth {
		out.Depth = b.Depth
	}
	return out
}

func (c *checker) collectDirectControlStmts(
	stmts []spec.Stmt,
	params map[string]bool,
	paramPermits map[string]spec.Label,
	ctrl *spec.ControlSummary,
	edges *map[string][]string,
	caller string,
	edgeSeen map[string]bool,
) {
	for _, st := range stmts {
		switch s := st.(type) {
		case *spec.BindStmt:
			c.collectDirectControlExpr(s.Value, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.ExprStmt:
			c.collectDirectControlExpr(s.Expr, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.ReturnStmt:
			c.collectDirectControlExpr(s.Value, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.IfStmt:
			c.collectDirectControlExpr(s.Cond, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlStmts(s.Then, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlStmts(s.Else, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.RepeatStmt:
			c.collectDirectControlStmts(s.Body, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.EncoreStmt:
			c.collectDirectControlStmts(s.Body, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlStmts(s.Handler, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.RecourseHandlerStmt:
			c.collectDirectControlStmts(s.Handler, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.UsingStmt:
			c.collectDirectControlExpr(s.Value, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlStmts(s.Body, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.ScopeStmt:
			c.collectDirectControlExpr(s.Issuer, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlStmts(s.Body, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.OpenStmt:
			c.collectDirectControlExpr(s.Target, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlStmts(s.Body, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.ExpectStmt:
			c.collectDirectControlExpr(s.Cond, params, paramPermits, ctrl, edges, caller, edgeSeen)
		case *spec.ServeStmt:
			c.collectDirectControlExpr(s.Value, params, paramPermits, ctrl, edges, caller, edgeSeen)
			ctrl.HasLatentSink = true
			ctrl.RequiredSink = spec.PublicLabel()
		case *spec.FailStmt:
			c.collectDirectControlExpr(s.Message, params, paramPermits, ctrl, edges, caller, edgeSeen)
			ctrl.HasLatentSink = true
			ctrl.RequiredSink = spec.PublicLabel()
		case *spec.FrameStmt:
			c.collectDirectControlExpr(s.Payload, params, paramPermits, ctrl, edges, caller, edgeSeen)
			ctrl.HasLatentSink = true
			ctrl.RequiredSink = spec.PublicLabel()
			ctrl.SendsMessage = true
		case *spec.RulingStmt:
			c.collectDirectControlExpr(s.Payload, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlExpr(s.Reason, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
	}
}

func (c *checker) collectDirectControlExpr(
	e spec.Expr,
	params map[string]bool,
	paramPermits map[string]spec.Label,
	ctrl *spec.ControlSummary,
	edges *map[string][]string,
	caller string,
	edgeSeen map[string]bool,
) {
	if e == nil {
		return
	}
	switch x := e.(type) {
	case *spec.CallExpr:
		for _, a := range x.Args {
			c.collectDirectControlExpr(a, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
		if id, ok := x.Callee.(*spec.IdentExpr); ok && id.Prefix == 0 && !params[id.Name] {
			switch id.Name {
			case "play", "play_cue":
				ctrl.HasLatentSink = true
				ctrl.RequiredSink = spec.PublicLabel()
			case "publish", "releaseTally":
				aud := spec.PublicLabel()
				for _, a := range x.Args {
					if aid, okA := a.(*spec.IdentExpr); okA && aid.Prefix == 0 {
						if l, okP := paramPermits[aid.Name]; okP {
							aud = l
							break
						}
					}
				}
				if ctrl.HasLatentSink {
					ctrl.RequiredSink = unionSinkLabels(ctrl.RequiredSink, aud)
				} else {
					ctrl.HasLatentSink = true
					ctrl.RequiredSink = aud
				}
			case "submit", "await", "all", "any":
				ctrl.SendsMessage = true
			default:
				if _, isRef := c.refrainSigs[id.Name]; isRef && !edgeSeen[id.Name] {
					edgeSeen[id.Name] = true
					(*edges)[caller] = append((*edges)[caller], id.Name)
				}
			}
		} else {
			c.collectDirectControlExpr(x.Callee, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
	case *spec.PreviousExpr:
		ctrl.ReadsPrevious = true
	case *spec.SendActorExpr:
		ctrl.SendsMessage = true
		c.collectDirectControlExpr(x.Target, params, paramPermits, ctrl, edges, caller, edgeSeen)
		c.collectDirectControlExpr(x.Payload, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.AwaitExpr:
		ctrl.SendsMessage = true
		c.collectDirectControlExpr(x.Target, params, paramPermits, ctrl, edges, caller, edgeSeen)
		c.collectDirectControlExpr(x.Timeout, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.FrameExpr:
		ctrl.HasLatentSink = true
		ctrl.RequiredSink = spec.PublicLabel()
		ctrl.SendsMessage = true
		c.collectDirectControlExpr(x.Payload, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.IfExpr:
		c.collectDirectControlExpr(x.Cond, params, paramPermits, ctrl, edges, caller, edgeSeen)
		c.collectDirectControlExpr(x.Then, params, paramPermits, ctrl, edges, caller, edgeSeen)
		c.collectDirectControlExpr(x.Else, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.MatchExpr:
		for _, sc := range x.Scrutinees {
			c.collectDirectControlExpr(sc, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
		for _, arm := range x.Arms {
			c.collectDirectControlExpr(arm.Guard, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlExpr(arm.Body, params, paramPermits, ctrl, edges, caller, edgeSeen)
			c.collectDirectControlStmts(arm.Stmts, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
	case *spec.BinaryExpr:
		c.collectDirectControlExpr(x.Left, params, paramPermits, ctrl, edges, caller, edgeSeen)
		c.collectDirectControlExpr(x.Right, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.UnaryExpr:
		c.collectDirectControlExpr(x.Expr, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.TupleExpr:
		for _, el := range x.Elems {
			c.collectDirectControlExpr(el, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
	case *spec.ListExpr:
		for _, el := range x.Elems {
			c.collectDirectControlExpr(el, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
	case *spec.RecordExpr:
		c.collectDirectControlExpr(x.Spread, params, paramPermits, ctrl, edges, caller, edgeSeen)
		for _, f := range x.Fields {
			c.collectDirectControlExpr(f.Value, params, paramPermits, ctrl, edges, caller, edgeSeen)
		}
	case *spec.FieldAccessExpr:
		c.collectDirectControlExpr(x.Target, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.AscribeExpr:
		c.collectDirectControlExpr(x.Expr, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.PackExpr:
		c.collectDirectControlExpr(x.Value, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.OpenExpr:
		c.collectDirectControlExpr(x.Target, params, paramPermits, ctrl, edges, caller, edgeSeen)
		c.collectDirectControlExpr(x.Body, params, paramPermits, ctrl, edges, caller, edgeSeen)
	case *spec.ClosureExpr:
		// Constructing a closure does not immediately execute its body.
	}
}

func unwrapNoLabel(t spec.Type) spec.Type {
	inner, _ := spec.UnwrapLabel(spec.Deref(t))
	return inner
}

// extractCondFacts extracts flow-sensitive arithmetic constraints for the true
// and false branches of a boolean condition (Chapter 03: Proof by observation).
func (c *checker) extractCondFacts(cond spec.Expr, ctx *checkCtx) (trueFacts, falseFacts []spec.Constraint) {
	if cond == nil {
		return nil, nil
	}
	switch x := cond.(type) {
	case *spec.UnaryExpr:
		if x.Op == "not" {
			t, f := c.extractCondFacts(x.Expr, ctx)
			return f, t
		}
	case *spec.BinaryExpr:
		switch x.Op {
		case "and":
			lt, _ := c.extractCondFacts(x.Left, ctx)
			rt, _ := c.extractCondFacts(x.Right, ctx)
			trueFacts = append(trueFacts, lt...)
			trueFacts = append(trueFacts, rt...)
			// Negated conjunction conservatively forgets unless single-sided.
			return trueFacts, nil
		case "or":
			_, lf := c.extractCondFacts(x.Left, ctx)
			_, rf := c.extractCondFacts(x.Right, ctx)
			falseFacts = append(falseFacts, lf...)
			falseFacts = append(falseFacts, rf...)
			return nil, falseFacts
		case "==", "!=", "<", "<=", ">", ">=":
			ln, lok := c.exprToNat(x.Left, ctx)
			rn, rok := c.exprToNat(x.Right, ctx)
			if !lok || !rok {
				return nil, nil
			}
			switch x.Op {
			case "==":
				return []spec.Constraint{spec.CEq(ln, rn)}, []spec.Constraint{spec.CNeq(ln, rn)}
			case "!=":
				return []spec.Constraint{spec.CNeq(ln, rn)}, []spec.Constraint{spec.CEq(ln, rn)}
			case "<":
				return []spec.Constraint{spec.CLt(ln, rn)}, []spec.Constraint{spec.CGeq(ln, rn)}
			case "<=":
				return []spec.Constraint{spec.CLeq(ln, rn)}, []spec.Constraint{spec.CLt(rn, ln)}
			case ">":
				return []spec.Constraint{spec.CLt(rn, ln)}, []spec.Constraint{spec.CLeq(ln, rn)}
			case ">=":
				return []spec.Constraint{spec.CGeq(ln, rn)}, []spec.Constraint{spec.CLt(ln, rn)}
			}
		}
	}
	return nil, nil
}

// exprToNat translates a pure affine runtime expression (`len(xs)`, `x`, literals,
// `+`, `-`, `*`) into a static NatExpr for flow-sensitive proof obligations.
func (c *checker) exprToNat(e spec.Expr, ctx *checkCtx) (spec.NatExpr, bool) {
	if e == nil {
		return spec.NatConst(0), false
	}
	switch x := e.(type) {
	case *spec.IntLitExpr:
		if x.Suffix != "" && c.deps.Bounds != nil {
			val, _, diag := c.deps.Bounds.ParseUnitLiteral(x.Raw, x.Suffix, x.Span)
			if diag != nil || val == nil {
				return spec.NatConst(0), false
			}
			return spec.NatBig(val), true
		}
		v, ok := new(big.Int).SetString(x.Raw, 10)
		if !ok {
			return spec.NatConst(0), false
		}
		return spec.NatBig(v), true
	case *spec.IdentExpr:
		if b, ok := ctx.gamma[x.Name]; ok {
			return spec.NatVar("val#" + b.Name), true
		}
		return spec.NatConst(0), false
	case *spec.CallExpr:
		if id, ok := x.Callee.(*spec.IdentExpr); ok && id.Name == "len" && len(x.Args) == 1 {
			if argID, ok2 := x.Args[0].(*spec.IdentExpr); ok2 {
				if b, ok3 := ctx.gamma[argID.Name]; ok3 && b.LenVar != "" {
					// If the binding has exact length Vec<T, N>, use its exact witness or LenVar.
					return spec.NatVar(b.LenVar), true
				}
			}
		}
	case *spec.BinaryExpr:
		l, lok := c.exprToNat(x.Left, ctx)
		r, rok := c.exprToNat(x.Right, ctx)
		if !lok || !rok {
			return spec.NatConst(0), false
		}
		switch x.Op {
		case "+":
			return l.Add(r), true
		case "-":
			return l.Sub(r), true
		case "*":
			res, ok := l.MulAffine(r)
			return res, ok
		}
	}
	return spec.NatConst(0), false
}

// seqLenExpr returns a NatExpr representing the runtime length of an argument expression.
func (c *checker) seqLenExpr(arg spec.Expr, argTy spec.Type, ctx *checkCtx) (spec.NatExpr, spec.NatExpr, spec.NatExpr) {
	inner := unwrapNoLabel(argTy)
	switch x := inner.(type) {
	case *spec.TSeq:
		if id, ok := arg.(*spec.IdentExpr); ok {
			if b, ok2 := ctx.gamma[id.Name]; ok2 && b.LenVar != "" {
				return spec.NatVar(b.LenVar), x.Low, x.High
			}
		}
		if x.Low.Equal(x.High) {
			return x.Low, x.Low, x.High
		}
		return x.Low, x.Low, x.High
	case *spec.TBytes:
		if id, ok := arg.(*spec.IdentExpr); ok {
			if b, ok2 := ctx.gamma[id.Name]; ok2 && b.LenVar != "" {
				return spec.NatVar(b.LenVar), x.Low, x.High
			}
		}
		return x.Low, x.Low, x.High
	}
	return spec.NatConst(0), spec.NatConst(0), spec.NatConst(0)
}

// maxConstUint64 extracts a constant uint64 upper bound from a NatExpr (0 if symbolic).
func maxConstUint64(n spec.NatExpr) uint64 {
	if v, ok := n.IsConst(); ok && v.Sign() >= 0 && v.IsUint64() {
		return v.Uint64()
	}
	return 0
}
