package uses

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// ReusableBinding records a reusable value in Gamma.
type ReusableBinding struct {
	Name  string
	Type  spec.Type
	Label spec.Label
	Scope spec.ScopeID
	Span  spec.Span
}

// Context tracks reusable bindings (Gamma), affine/linear resources (Delta) keyed by
// stable OriginID, variable-to-origin aliases, and the current control-flow label PC.
type Context struct {
	Gamma      map[string]ReusableBinding
	Delta      map[spec.OriginID]spec.ResourceEntry
	Bindings   map[string]spec.OriginID // variable/alias name -> OriginID in Delta
	PC         spec.Label
	nextOrigin uint64
}

// NewContext creates an empty resource tracking context under control label pc.
func NewContext(pc spec.Label) *Context {
	return &Context{
		Gamma:    make(map[string]ReusableBinding),
		Delta:    make(map[spec.OriginID]spec.ResourceEntry),
		Bindings: make(map[string]spec.OriginID),
		PC:       pc,
	}
}

// Clone returns a deep copy of ctx for branching analysis.
func (ctx *Context) Clone() *Context {
	out := &Context{
		Gamma:      make(map[string]ReusableBinding, len(ctx.Gamma)),
		Delta:      make(map[spec.OriginID]spec.ResourceEntry, len(ctx.Delta)),
		Bindings:   make(map[string]spec.OriginID, len(ctx.Bindings)),
		PC:         ctx.PC,
		nextOrigin: ctx.nextOrigin,
	}
	for k, v := range ctx.Gamma {
		out.Gamma[k] = v
	}
	for k, v := range ctx.Delta {
		out.Delta[k] = v
	}
	for k, v := range ctx.Bindings {
		out.Bindings[k] = v
	}
	return out
}

// Bind inserts a value into Gamma (if reusable) or Delta (if affine/linear) under a fresh OriginID.
func (ctx *Context) Bind(name string, typ spec.Type, scope spec.ScopeID, state string, span spec.Span) spec.OriginID {
	inner, lbl := unwrapTypeLabel(typ)
	disc := spec.UseReusable
	if inner != nil {
		disc = inner.Discipline()
	}
	if disc == spec.UseReusable {
		if name != "" {
			ctx.Gamma[name] = ReusableBinding{
				Name:  name,
				Type:  typ,
				Label: lbl,
				Scope: scope,
				Span:  span,
			}
			delete(ctx.Bindings, name)
		}
		return ""
	}
	ctx.nextOrigin++
	origin := spec.OriginID(fmt.Sprintf("orig#%d", ctx.nextOrigin))
	ctx.Delta[origin] = spec.ResourceEntry{
		Origin:     origin,
		Binding:    name,
		Type:       typ,
		Discipline: disc,
		Scope:      scope,
		State:      state,
		Span:       span,
	}
	if name != "" {
		ctx.Bindings[name] = origin
		delete(ctx.Gamma, name)
	}
	return origin
}

// Alias binds newName to the same underlying OriginID (or Gamma entry) as existingName.
// Moving either alias consumes the shared OriginID and detects double-use through the other.
// Maintains the disjointness invariant between Gamma and Bindings.
func (ctx *Context) Alias(newName, existingName string) bool {
	if newName == "" {
		return false
	}
	if origin, ok := ctx.Bindings[existingName]; ok {
		ctx.Bindings[newName] = origin
		delete(ctx.Gamma, newName)
		return true
	}
	if rb, ok := ctx.Gamma[existingName]; ok {
		rb.Name = newName
		ctx.Gamma[newName] = rb
		delete(ctx.Bindings, newName)
		return true
	}
	return false
}

// Use accesses binding name either by Move (consuming affine/linear origin) or Copy
// (requiring Copy/Data/Reusable discipline). Detects double-use through aliases with ConsumedAt.
func (ctx *Context) Use(name string, span spec.Span, move bool) (spec.ResourceEntry, *spec.Diag) {
	if rb, ok := ctx.Gamma[name]; ok {
		return spec.ResourceEntry{
			Binding:    rb.Name,
			Type:       rb.Type,
			Discipline: spec.UseReusable,
			Scope:      rb.Scope,
			Span:       rb.Span,
		}, nil
	}
	origin, ok := ctx.Bindings[name]
	if !ok {
		return spec.ResourceEntry{}, spec.NewDiag(spec.ErrUse, span, "unknown resource binding %q", name)
	}
	entry, exists := ctx.Delta[origin]
	if !exists {
		return spec.ResourceEntry{}, spec.NewDiag(spec.ErrUse, span, "missing origin %q for binding %q", origin, name).
			WithOrigin(string(origin))
	}
	if entry.Consumed {
		d := spec.NewDiag(spec.ErrUse, span,
			"resource %q (%s) already consumed", name, origin).
			WithOrigin(string(origin))
		if !entry.ConsumedAt.IsZero() {
			msg := "previously consumed here"
			if entry.ConsumedMsg != "" {
				msg = entry.ConsumedMsg
			}
			d.WithRelated(entry.ConsumedAt, "%s", msg)
		}
		return spec.ResourceEntry{}, d
	}
	if !move {
		if !entry.Discipline.CanCopy() {
			d := spec.NewDiag(spec.ErrUse, span,
				"cannot copy %s resource %q (%s); requires Copy/Data discipline",
				entry.Discipline, name, origin).
				WithOrigin(string(origin))
			if !entry.Span.IsZero() {
				d.WithRelated(entry.Span, "resource bound here")
			}
			return spec.ResourceEntry{}, d
		}
		return entry, nil
	}
	// Move consumes the origin.
	entry.Consumed = true
	entry.ConsumedAt = span
	entry.ConsumedMsg = fmt.Sprintf("moved via %q", name)
	ctx.Delta[origin] = entry
	return entry, nil
}

// ConsumeOrigin directly consumes a resource by OriginID.
func (ctx *Context) ConsumeOrigin(origin spec.OriginID, span spec.Span, reason string) (spec.ResourceEntry, *spec.Diag) {
	entry, ok := ctx.Delta[origin]
	if !ok {
		return spec.ResourceEntry{}, spec.NewDiag(spec.ErrUse, span, "unknown resource origin %q", origin).
			WithOrigin(string(origin))
	}
	if entry.Consumed {
		d := spec.NewDiag(spec.ErrUse, span, "resource origin %q already consumed", origin).
			WithOrigin(string(origin))
		if !entry.ConsumedAt.IsZero() {
			d.WithRelated(entry.ConsumedAt, "previously consumed here")
		}
		return spec.ResourceEntry{}, d
	}
	entry.Consumed = true
	entry.ConsumedAt = span
	entry.ConsumedMsg = reason
	ctx.Delta[origin] = entry
	return entry, nil
}

// Inspect performs a nonescaping loan on a live resource, returning a copyable projection
// labeled with the meet of the resource's label, the projection's label, and ctx.PC.
func (ctx *Context) Inspect(name string, projectionType spec.Type, span spec.Span) (spec.Type, *spec.Diag) {
	var resLabel spec.Label
	if rb, ok := ctx.Gamma[name]; ok {
		resLabel = rb.Label
	} else if origin, ok := ctx.Bindings[name]; ok {
		entry, exists := ctx.Delta[origin]
		if !exists {
			return nil, spec.NewDiag(spec.ErrUse, span, "missing origin %q for binding %q", origin, name).
				WithOrigin(string(origin))
		}
		if entry.Consumed {
			d := spec.NewDiag(spec.ErrUse, span,
				"cannot inspect already-consumed resource %q (%s)", name, origin).
				WithOrigin(string(origin))
			if !entry.ConsumedAt.IsZero() {
				d.WithRelated(entry.ConsumedAt, "previously consumed here")
			}
			return nil, d
		}
		_, resLabel = unwrapTypeLabel(entry.Type)
	} else {
		return nil, spec.NewDiag(spec.ErrUse, span, "cannot inspect unknown binding %q", name)
	}

	inner, projLabel := unwrapTypeLabel(projectionType)
	if inner == nil {
		return nil, spec.NewDiag(spec.ErrUse, span, "inspect projection type must be non-nil")
	}
	if !inner.Discipline().CanCopy() {
		return nil, spec.NewDiag(spec.ErrUse, span,
			"inspect projection %s must be copyable (reusable), got %s",
			projectionType, inner.Discipline())
	}
	if ContainsCredential(inner) {
		return nil, spec.NewDiag(spec.ErrFlow, span,
			"inspect projection cannot expose opaque Credential")
	}
	combined := resLabel.Meet(projLabel).Meet(ctx.PC)
	return spec.WrapLabel(inner, combined), nil
}

// NarrowPC narrows the current control label by condLabel (returning the previous PC).
func (ctx *Context) NarrowPC(condLabel spec.Label) spec.Label {
	prev := ctx.PC
	ctx.PC = ctx.PC.Meet(condLabel)
	return prev
}

// RestorePC restores a previously saved control label at a postdominating join.
func (ctx *Context) RestorePC(prev spec.Label) {
	ctx.PC = prev
}

// ToExitState snapshots the current Context into a spec.ExitState.
func (ctx *Context) ToExitState(resultLabel spec.Label) spec.ExitState {
	es := spec.NewExitState(ctx.PC)
	es.ResultLabel = resultLabel.Meet(ctx.PC)
	for id, e := range ctx.Delta {
		es.Live[id] = e
	}
	return es
}

// CallStage tracks left-to-right call-argument evaluation so that if a later argument
// fails (try/fail), any earlier moved linear temporary that lacks cleanup/transfer
// is reported as F4-USE (T04-03), and discarding linear error payloads on try is rejected (T04-04).
type CallStage struct {
	ctx    *Context
	staged []spec.ResourceEntry
	span   spec.Span
}

// NewCallStage begins left-to-right argument staging for a call expression.
func NewCallStage(ctx *Context, span spec.Span) *CallStage {
	return &CallStage{ctx: ctx, span: span}
}

// EvalArg evaluates the next call argument, moving linear/affine handles into the stage.
func (cs *CallStage) EvalArg(name string, span spec.Span, move bool) *spec.Diag {
	entry, d := cs.ctx.Use(name, span, move)
	if d != nil {
		return d
	}
	if move && entry.Origin != "" && entry.Discipline != spec.UseReusable {
		cs.staged = append(cs.staged, entry)
	}
	return nil
}

// FailArg handles a failure (try/fail) while evaluating a subsequent call argument.
// Reports F4-USE if any earlier staged linear argument is uncleaned/untransferred (T04-03),
// or if a linear error payload is discarded without being handled/transferred (T04-04).
func (cs *CallStage) FailArg(code string, errPayloadType spec.Type, errHandled bool, span spec.Span) *spec.Diag {
	for _, e := range cs.staged {
		if e.Discipline == spec.UseLinear && e.UsingSlot == 0 {
			d := spec.NewDiag(spec.ErrUse, span,
				"argument failure %q leaks previously moved linear argument %q without cleanup or transfer",
				code, e.Origin).
				WithOrigin(string(e.Origin))
			if !e.Span.IsZero() {
				d.WithRelated(e.Span, "linear argument staged here")
			}
			return d
		}
	}
	if errPayloadType != nil && errPayloadType.Discipline() == spec.UseLinear && !errHandled {
		return spec.NewDiag(spec.ErrUse, span,
			"try/fail edge %q discards linear error payload %s without transfer to handler",
			code, errPayloadType)
	}
	// Call never executed; return any staged using-registered resources to their slot
	// so the enclosing UsingScope.Drain closes them once on exit.
	for _, e := range cs.staged {
		if e.UsingSlot != 0 {
			if cur, ok := cs.ctx.Delta[e.Origin]; ok && cur.Consumed && cur.UsingSlot == e.UsingSlot {
				cur.Consumed = false
				cur.ConsumedAt = spec.Span{}
				cur.ConsumedMsg = ""
				cs.ctx.Delta[e.Origin] = cur
			}
		}
	}
	cs.staged = nil
	return nil
}

// Invoke completes the call, transferring all staged arguments to the callee.
func (cs *CallStage) Invoke() {
	cs.staged = nil
}

// UsingScope manages lexical `using` cleanup slots, draining remaining slots
// exactly once in reverse registration order on all exits.
type UsingScope struct {
	ctx   *Context
	slots []usingSlot
}

type usingSlot struct {
	id      int
	origin  spec.OriginID
	active  bool
	cleanup func(spec.OriginID)
}

// NewUsingScope creates a lexical using scope bound to ctx.
func NewUsingScope(ctx *Context) *UsingScope {
	return &UsingScope{ctx: ctx}
}

// Register moves a live origin into a new cleanup slot.
// Rejects unknown, already-consumed, or already-registered origins with F4-USE.
func (u *UsingScope) Register(origin spec.OriginID, cleanup func(spec.OriginID), span spec.Span) (int, *spec.Diag) {
	entry, ok := u.ctx.Delta[origin]
	if !ok {
		return 0, spec.NewDiag(spec.ErrUse, span, "cannot register unknown origin %q in using scope", origin).
			WithOrigin(string(origin))
	}
	if entry.Consumed {
		d := spec.NewDiag(spec.ErrUse, span, "cannot register already-consumed origin %q in using scope", origin).
			WithOrigin(string(origin))
		if !entry.ConsumedAt.IsZero() {
			d.WithRelated(entry.ConsumedAt, "previously consumed here")
		}
		return 0, d
	}
	if entry.UsingSlot != 0 {
		return 0, spec.NewDiag(spec.ErrUse, span,
			"origin %q is already registered in using slot %d", origin, entry.UsingSlot).
			WithOrigin(string(origin))
	}
	slotID := len(u.slots) + 1
	entry.UsingSlot = slotID
	u.ctx.Delta[origin] = entry
	u.slots = append(u.slots, usingSlot{
		id:      slotID,
		origin:  origin,
		active:  true,
		cleanup: cleanup,
	})
	return slotID, nil
}

// Complete explicitly completes a registered slot, emptying it so Drain will not run it again.
func (u *UsingScope) Complete(origin spec.OriginID, span spec.Span) *spec.Diag {
	for i := range u.slots {
		if u.slots[i].origin == origin && u.slots[i].active {
			if _, d := u.ctx.ConsumeOrigin(origin, span, "completed in using scope"); d != nil {
				return d
			}
			u.slots[i].active = false
			if e, ok := u.ctx.Delta[origin]; ok {
				e.UsingSlot = 0
				u.ctx.Delta[origin] = e
			}
			return nil
		}
	}
	return spec.NewDiag(spec.ErrUse, span, "origin %q is not active in using scope", origin).
		WithOrigin(string(origin))
}

// Drain closes all remaining active, unconsumed slots exactly once in reverse order.
// Returns the drained OriginIDs in the exact order they were drained.
func (u *UsingScope) Drain(span spec.Span) []spec.OriginID {
	var drained []spec.OriginID
	for i := len(u.slots) - 1; i >= 0; i-- {
		if !u.slots[i].active {
			continue
		}
		u.slots[i].active = false
		origin := u.slots[i].origin
		e, ok := u.ctx.Delta[origin]
		if !ok || e.Consumed {
			if ok && e.UsingSlot != 0 {
				e.UsingSlot = 0
				u.ctx.Delta[origin] = e
			}
			continue
		}
		e.Consumed = true
		e.ConsumedAt = span
		e.ConsumedMsg = "drained by lexical using scope"
		e.UsingSlot = 0
		u.ctx.Delta[origin] = e
		if u.slots[i].cleanup != nil {
			u.slots[i].cleanup(origin)
		}
		drained = append(drained, origin)
	}
	return drained
}

// ScopeGen mints fresh, distinct generative ScopeIDs for trusted binders.
type ScopeGen struct {
	next uint64
}

// Fresh returns a new generative ScopeID that cannot unify with any prior scope.
func (g *ScopeGen) Fresh(prefix string) spec.ScopeID {
	g.next++
	if prefix == "" {
		prefix = "S"
	}
	return spec.ScopeID(fmt.Sprintf("%s#%d", prefix, g.next))
}
