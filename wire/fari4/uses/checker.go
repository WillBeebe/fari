package uses

import (
	"fmt"
	"math/big"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Compile-time check that Checker implements spec.UseChecker.
var _ spec.UseChecker = (*Checker)(nil)

// Checker implements Package D (wire/fari4/uses): exit-map algebra, linear/affine
// ownership, generative scope escape, effects/authority, IFC, retry admissibility,
// closure capture, and patch composition.
type Checker struct {
	// Optional nominal field/body resolver so ContainsCredential / Release inspect
	// zero-arg nominal wrappers (e.g. `record CredBox { c: Credential<S> }`).
	NominalResolver func(*spec.TNominal) []spec.Type
}

// NewChecker returns a new Fari 4 use/resource/effect/IFC checker.
func NewChecker() *Checker {
	return &Checker{}
}

// JoinExits joins two reachable ExitStates of the same ExitKind.
// Keeps common facts, intersects affine rights (recording forfeited origins in Dropped),
// requires matching linear origins in compatible states (else F4-USE),
// merges costs via pointwise max / interval hull, and intersects reader sets (PC and ResultLabel).
func (c *Checker) JoinExits(a, b spec.ExitState, span spec.Span) (spec.ExitState, *spec.Diag) {
	out := spec.ExitState{
		Live:        make(map[spec.OriginID]spec.ResourceEntry),
		ResultLabel: a.ResultLabel.Meet(b.ResultLabel),
		PC:          a.PC.Meet(b.PC),
		Facts:       intersectConstraints(a.Facts, b.Facts),
		Cost:        joinCost(a.Cost, b.Cost),
	}

	droppedSet := make(map[spec.OriginID]struct{})
	for _, id := range a.Dropped {
		droppedSet[id] = struct{}{}
	}
	for _, id := range b.Dropped {
		droppedSet[id] = struct{}{}
	}

	// Collect all origin IDs in deterministic order.
	allOrigins := make(map[spec.OriginID]struct{}, len(a.Live)+len(b.Live))
	for id, e := range a.Live {
		if !e.Consumed {
			allOrigins[id] = struct{}{}
		}
	}
	for id, e := range b.Live {
		if !e.Consumed {
			allOrigins[id] = struct{}{}
		}
	}
	sortedIDs := sortedOriginIDs(allOrigins)

	for _, id := range sortedIDs {
		ea, oka := a.Live[id]
		if oka && ea.Consumed {
			oka = false
		}
		eb, okb := b.Live[id]
		if okb && eb.Consumed {
			okb = false
		}

		switch {
		case oka && okb:
			// Present in both branches.
			disc := ea.Discipline.Combine(eb.Discipline)
			innerA, lblA := unwrapTypeLabel(ea.Type)
			innerB, lblB := unwrapTypeLabel(eb.Type)

			var mismatch string
			switch {
			case ea.Scope != eb.Scope:
				mismatch = fmt.Sprintf("incompatible scopes (%q vs %q)", ea.Scope, eb.Scope)
			case ea.State != eb.State:
				mismatch = fmt.Sprintf("incompatible states (%q vs %q)", ea.State, eb.State)
			case ea.UsingSlot != eb.UsingSlot:
				mismatch = fmt.Sprintf("incompatible using slots (%d vs %d)", ea.UsingSlot, eb.UsingSlot)
			case innerA != nil && innerB != nil && !spec.EqualType(innerA, innerB):
				mismatch = fmt.Sprintf("incompatible types (%s vs %s)", innerA, innerB)
			}

			if mismatch != "" {
				if disc == spec.UseLinear {
					d := spec.NewDiag(spec.ErrUse, span,
						"linear resource %q has %s across branches", id, mismatch).
						WithOrigin(string(id)).
						WithRelated(ea.Span, "first branch").
						WithRelated(eb.Span, "second branch")
					return spec.ExitState{}, d
				}
				if disc == spec.UseAffine {
					// Incompatible affine states cannot be unified; forfeit the affine right.
					droppedSet[id] = struct{}{}
					continue
				}
			}

			merged := ea
			merged.Discipline = disc
			if merged.Binding == "" {
				merged.Binding = eb.Binding
			}
			baseType := innerA
			if baseType == nil {
				baseType = innerB
			}
			if baseType != nil {
				merged.Type = spec.WrapLabel(baseType, lblA.Meet(lblB))
			}
			out.Live[id] = merged

		case oka && !okb:
			if ea.Discipline == spec.UseLinear {
				d := spec.NewDiag(spec.ErrUse, span,
					"linear resource %q is live on one branch but consumed on the other", id).
					WithOrigin(string(id)).
					WithRelated(ea.Span, "linear resource live here")
				if eb.Consumed && !eb.ConsumedAt.IsZero() {
					d.WithRelated(eb.ConsumedAt, "consumed on other branch here")
				}
				return spec.ExitState{}, d
			}
			if ea.Discipline == spec.UseAffine {
				droppedSet[id] = struct{}{}
			}

		case !oka && okb:
			if eb.Discipline == spec.UseLinear {
				d := spec.NewDiag(spec.ErrUse, span,
					"linear resource %q is consumed on one branch but live on the other", id).
					WithOrigin(string(id)).
					WithRelated(eb.Span, "linear resource live here")
				if ea.Consumed && !ea.ConsumedAt.IsZero() {
					d.WithRelated(ea.ConsumedAt, "consumed on other branch here")
				}
				return spec.ExitState{}, d
			}
			if eb.Discipline == spec.UseAffine {
				droppedSet[id] = struct{}{}
			}
		}
	}

	if len(droppedSet) > 0 {
		out.Dropped = sortedOriginIDs(droppedSet)
	}
	return out, nil
}

// JoinExitMaps merges two ExitMaps by ExitKind in deterministic order.
func (c *Checker) JoinExitMaps(a, b spec.ExitMap, span spec.Span) (spec.ExitMap, []*spec.Diag) {
	if len(a) == 0 && len(b) == 0 {
		return nil, nil
	}
	out := make(spec.ExitMap, len(a)+len(b))
	var diags []*spec.Diag

	seen := make(map[spec.ExitKind]struct{}, len(a)+len(b))
	for k := range a {
		seen[k] = struct{}{}
	}
	for k := range b {
		seen[k] = struct{}{}
	}
	keys := make([]spec.ExitKind, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Tag != keys[j].Tag {
			return keys[i].Tag < keys[j].Tag
		}
		return keys[i].Label < keys[j].Label
	})

	for _, k := range keys {
		ea, oka := a[k]
		eb, okb := b[k]
		switch {
		case oka && okb:
			joined, d := c.JoinExits(ea, eb, span)
			if d != nil {
				diags = append(diags, d)
			} else {
				out[k] = joined
			}
		case oka:
			out[k] = ea.Clone()
		case okb:
			out[k] = eb.Clone()
		}
	}
	return out, diags
}

// CheckDischarged verifies no live linear origin remains (affine origins are dropped).
func (c *Checker) CheckDischarged(live map[spec.OriginID]spec.ResourceEntry, allowed map[spec.OriginID]bool, span spec.Span) ([]spec.OriginID, []*spec.Diag) {
	ids := make([]spec.OriginID, 0, len(live))
	for id := range live {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	var dropped []spec.OriginID
	var diags []*spec.Diag
	for _, id := range ids {
		e := live[id]
		if e.Consumed || allowed[id] {
			continue
		}
		switch e.Discipline {
		case spec.UseAffine:
			dropped = append(dropped, id)
		case spec.UseLinear:
			d := spec.NewDiag(spec.ErrUse, span,
				"linear resource %q (%s) was not discharged before scope exit",
				id, formatBinding(e.Binding, e.Type)).
				WithOrigin(string(id))
			if !e.Span.IsZero() {
				d.WithRelated(e.Span, "linear resource created here")
			}
			diags = append(diags, d)
		}
	}
	return dropped, diags
}

// CheckScopeEscape verifies no resource, nested type, closure, existential, or effect
// escapes generative scope s (F4-SCOPE).
func (c *Checker) CheckScopeEscape(scope spec.ScopeID, t spec.Type, eff spec.EffectRow, span spec.Span) *spec.Diag {
	if scope == "" {
		return nil
	}
	if typeContainsScope(t, scope) {
		return spec.NewDiag(spec.ErrScope, span,
			"generative scope %q escapes via type %s", scope, t.String()).
			WithOrigin(string(scope))
	}
	if effectRowContainsScope(eff, scope) {
		return spec.NewDiag(spec.ErrScope, span,
			"generative scope %q escapes via effect row %s", scope, eff.String()).
			WithOrigin(string(scope))
	}
	return nil
}

// CheckClosureCapture checks whether a Fn (reusable) or Once closure may capture entries.
// Fn rejects affine/linear captures (T04-01); Once moves captures and rejects already-consumed
// or duplicate linear/affine origins (T04-02).
func (c *Checker) CheckClosureCapture(once bool, captures []spec.ResourceEntry, span spec.Span) *spec.Diag {
	seen := make(map[spec.OriginID]spec.ResourceEntry, len(captures))
	for _, e := range captures {
		if e.Consumed {
			d := spec.NewDiag(spec.ErrUse, span,
				"closure captures already-consumed resource %q", e.Origin).
				WithOrigin(string(e.Origin))
			if !e.ConsumedAt.IsZero() {
				d.WithRelated(e.ConsumedAt, "previously consumed here")
			}
			return d
		}
		if e.Type != nil && ContainsCustodySecretWith(e.Type, c.NominalResolver) {
			d := spec.NewDiag(spec.ErrFlow, span,
				"closure cannot capture private custody secret %q (%s)", e.Binding, e.Type).
				WithOrigin(string(e.Origin))
			if !e.Span.IsZero() {
				d.WithRelated(e.Span, "custody secret declared here")
			}
			return d
		}
		disc := e.Discipline
		if e.Type != nil {
			disc = disc.Combine(e.Type.Discipline())
		}
		if disc != spec.UseReusable {
			if !once {
				d := spec.NewDiag(spec.ErrUse, span,
					"reusable Fn closure cannot capture %s resource %q; use Once closure instead",
					disc, e.Origin).
					WithOrigin(string(e.Origin))
				if !e.Span.IsZero() {
					d.WithRelated(e.Span, "resource declared here")
				}
				return d
			}
			if e.Origin != "" {
				if prev, dup := seen[e.Origin]; dup {
					d := spec.NewDiag(spec.ErrUse, span,
						"Once closure captures %s resource %q more than once",
						disc, e.Origin).
						WithOrigin(string(e.Origin)).
						WithRelated(prev.Span, "first captured here")
					if !e.Span.IsZero() {
						d.WithRelated(e.Span, "duplicate capture here")
					}
					return d
				}
				seen[e.Origin] = e
			}
		}
	}
	return nil
}

// CheckPatchCompose verifies patch p1 (from1->to1) composes with p2 (from2->to2)
// in the same generative scope with matching adjacent revisions (F4-SCOPE, T07-10).
func (c *Checker) CheckPatchCompose(p1, p2 *spec.TPatch, span spec.Span) (*spec.TPatch, *spec.Diag) {
	if p1 == nil || p2 == nil {
		return nil, spec.NewDiag(spec.ErrScope, span, "cannot compose nil patch")
	}
	if p1.Scope != p2.Scope {
		return nil, spec.NewDiag(spec.ErrScope, span,
			"cannot compose patches from distinct scopes %q and %q", p1.Scope, p2.Scope).
			WithOrigin(string(p1.Scope)).
			WithExpectedInferred(string(p1.Scope), string(p2.Scope))
	}
	if p1.To != p2.From {
		return nil, spec.NewDiag(spec.ErrScope, span,
			"cannot compose non-adjacent patches: first ends at revision %q but second starts at %q",
			p1.To, p2.From).
			WithOrigin(string(p1.Scope)).
			WithExpectedInferred(p1.To, p2.From)
	}
	if !spec.EqualType(p1.Elem, p2.Elem) {
		return nil, spec.NewDiag(spec.ErrType, span,
			"cannot compose patches with mismatched element types %s and %s",
			p1.Elem, p2.Elem).
			WithExpectedInferred(fmt.Sprint(p1.Elem), fmt.Sprint(p2.Elem))
	}
	return &spec.TPatch{
		Scope: p1.Scope,
		From:  p1.From,
		To:    p2.To,
		Elem:  p1.Elem,
	}, nil
}

func intersectConstraints(a, b []spec.Constraint) []spec.Constraint {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	bSet := make(map[string]struct{}, len(b))
	for _, c := range b {
		bSet[c.String()] = struct{}{}
	}
	seen := make(map[string]struct{})
	var out []spec.Constraint
	for _, c := range a {
		s := c.String()
		if _, ok := bSet[s]; ok {
			if _, dup := seen[s]; !dup {
				seen[s] = struct{}{}
				out = append(out, c)
			}
		}
	}
	return out
}

var bigZero = big.NewInt(0)

func joinCost(a, b spec.CostSummary) spec.CostSummary {
	out := spec.CostSummary{Depth: a.Depth}
	if b.Depth > out.Depth {
		out.Depth = b.Depth
	}
	out.Cumulative = joinMaxMap(a.Cumulative, b.Cumulative)
	out.Peak = joinMaxMap(a.Peak, b.Peak)

	// Interval hull for signed live deltas: min(DeltaLow), max(DeltaHigh).
	nDelta := len(a.DeltaLow) + len(b.DeltaLow) + len(a.DeltaHigh) + len(b.DeltaHigh)
	if nDelta == 0 {
		return out
	}
	keys := make(map[string]struct{}, nDelta)
	for k := range a.DeltaLow {
		keys[k] = struct{}{}
	}
	for k := range b.DeltaLow {
		keys[k] = struct{}{}
	}
	for k := range a.DeltaHigh {
		keys[k] = struct{}{}
	}
	for k := range b.DeltaHigh {
		keys[k] = struct{}{}
	}
	out.DeltaLow = make(map[string]*big.Int, len(keys))
	out.DeltaHigh = make(map[string]*big.Int, len(keys))
	for k := range keys {
		al := bigOrZero(a.DeltaLow[k])
		bl := bigOrZero(b.DeltaLow[k])
		if al.Cmp(bl) <= 0 {
			out.DeltaLow[k] = new(big.Int).Set(al)
		} else {
			out.DeltaLow[k] = new(big.Int).Set(bl)
		}
		ah := bigOrZero(a.DeltaHigh[k])
		bh := bigOrZero(b.DeltaHigh[k])
		if ah.Cmp(bh) >= 0 {
			out.DeltaHigh[k] = new(big.Int).Set(ah)
		} else {
			out.DeltaHigh[k] = new(big.Int).Set(bh)
		}
	}
	return out
}

func joinMaxMap(a, b map[string]*big.Int) map[string]*big.Int {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	dst := make(map[string]*big.Int, len(a)+len(b))
	for k, v := range a {
		if v != nil {
			dst[k] = new(big.Int).Set(v)
		}
	}
	for k, bv := range b {
		if bv == nil {
			continue
		}
		av := dst[k]
		if av == nil {
			av = bigZero
		}
		if bv.Cmp(av) > 0 {
			dst[k] = new(big.Int).Set(bv)
		} else if dst[k] == nil {
			dst[k] = big.NewInt(0)
		}
	}
	return dst
}

func bigOrZero(v *big.Int) *big.Int {
	if v == nil {
		return bigZero
	}
	return v
}

func sortedOriginIDs(m map[spec.OriginID]struct{}) []spec.OriginID {
	out := make([]spec.OriginID, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func formatBinding(binding string, t spec.Type) string {
	if binding != "" && t != nil {
		return fmt.Sprintf("%s: %s", binding, t)
	}
	if binding != "" {
		return binding
	}
	if t != nil {
		return t.String()
	}
	return "resource"
}

func effectRowContainsScope(eff spec.EffectRow, scope spec.ScopeID) bool {
	s := string(scope)
	for _, e := range eff.Items {
		if e.Index == s {
			return true
		}
	}
	return false
}

func unwrapTypeLabel(t spec.Type) (spec.Type, spec.Label) {
	lbl := spec.PublicLabel()
	for {
		t = spec.Deref(t)
		lt, ok := t.(*spec.TLabeled)
		if !ok {
			return t, lbl
		}
		lbl = lbl.Meet(lt.Label)
		t = lt.Inner
	}
}

func typeContainsScope(t spec.Type, scope spec.ScopeID) bool {
	t = spec.Deref(t)
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *spec.TVar:
		return x.Kind.Tag == spec.KindScope && x.Name == string(scope)
	case *spec.TSeq:
		return typeContainsScope(x.Elem, scope)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if typeContainsScope(e, scope) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		for _, f := range x.Fields {
			if typeContainsScope(f.Type, scope) {
				return true
			}
		}
		return false
	case *spec.TOption:
		return typeContainsScope(x.Elem, scope)
	case *spec.TResult:
		return typeContainsScope(x.Ok, scope) || typeContainsScope(x.Err, scope)
	case *spec.TNominal:
		for _, a := range x.Args {
			if a.Kind.Tag == spec.KindScope && a.Scope == scope {
				return true
			}
			if (a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData) && typeContainsScope(a.Type, scope) {
				return true
			}
			if a.Kind.Tag == spec.KindEffects && effectRowContainsScope(a.Effects, scope) {
				return true
			}
			if a.Kind.Tag == spec.KindRow && a.Row != nil && typeContainsScope(a.Row, scope) {
				return true
			}
		}
		return false
	case *spec.TFn:
		for _, p := range x.Params {
			if typeContainsScope(p, scope) {
				return true
			}
		}
		if typeContainsScope(x.Ret, scope) {
			return true
		}
		return effectRowContainsScope(x.Effects, scope)
	case *spec.TExists:
		for _, w := range x.Where {
			if typeContainsScope(w.TypeArg, scope) {
				return true
			}
		}
		return typeContainsScope(x.Body, scope)
	case *spec.TLabeled:
		return typeContainsScope(x.Inner, scope)
	case *spec.TIndex:
		return typeContainsScope(x.Key, scope) || typeContainsScope(x.Value, scope)
	case *spec.TSet:
		return typeContainsScope(x.Key, scope)
	case *spec.TTree:
		return typeContainsScope(x.Elem, scope)
	case *spec.TInstant:
		return x.Clock == scope
	case *spec.TRef:
		return x.Circuit == scope
	case *spec.TAnswer:
		return x.Circuit == scope
	case *spec.TTail:
		return x.Circuit == scope
	case *spec.TEndpoint:
		return x.Circuit == scope
	case *spec.TActor:
		return x.Mesh == scope
	case *spec.TTicket:
		return x.Mesh == scope || typeContainsScope(x.Payload, scope)
	case *spec.TRound:
		return x.Mesh == scope || typeContainsScope(x.Payload, scope)
	case *spec.TReply:
		return x.Mesh == scope || typeContainsScope(x.Payload, scope)
	case *spec.TTally:
		return x.RoundID == scope
	case *spec.TPermit:
		return x.Scope == scope
	case *spec.TWriter:
		return x.Scope == scope
	case *spec.TOwner:
		return x.Scope == scope
	case *spec.TStart:
		return x.Scope == scope
	case *spec.TProposal:
		return x.Scope == scope
	case *spec.THead:
		return x.Scope == scope
	case *spec.TCredential:
		return x.Scope == scope
	case *spec.TReservation:
		return x.PlanID == scope
	case *spec.TSnapshot:
		return x.Scope == scope || typeContainsScope(x.Elem, scope)
	case *spec.TPatch:
		return x.Scope == scope || typeContainsScope(x.Elem, scope)
	case *spec.TEvent:
		return x.Scope == scope || typeContainsScope(x.Elem, scope)
	case *spec.TCodec:
		return typeContainsScope(x.Elem, scope) || typeContainsScope(x.Alphabet, scope)
	case *spec.TPreserved:
		return typeContainsScope(x.Elem, scope)
	default:
		return false
	}
}
