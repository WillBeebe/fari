package interp

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/limits"
)

type envEntry struct {
	val   Value
	moved bool
}

type envFrame struct {
	parent  *envFrame
	entries map[string]*envEntry
}

func newEnvFrame(parent *envFrame) *envFrame {
	return &envFrame{
		parent:  parent,
		entries: make(map[string]*envEntry),
	}
}

func (e *envFrame) lookup(name string) (*envEntry, bool) {
	for cur := e; cur != nil; cur = cur.parent {
		if ent, ok := cur.entries[name]; ok {
			return ent, true
		}
	}
	return nil, false
}

func (e *envFrame) bind(name string, v Value) {
	e.entries[name] = &envEntry{val: v}
}

type frameRefKey struct {
	circuit spec.ScopeID
	ref     string
}

type liveOrigin struct {
	origin       spec.OriginID
	discipline   spec.UseDiscipline
	owner        string
	scope        spec.ScopeID
	state        string
	inUsing      bool
	circuitOwned bool
}

type stepOutcome struct {
	val         Value
	exit        spec.ExitKind
	failCode    string
	failMsg     string
	failPayload *Value
	abortReason string
}

func normalOutcome(v Value) stepOutcome {
	v.Provenance = ProvenanceSimulated
	return stepOutcome{val: v, exit: spec.NormalExit()}
}

// Runtime executes spec.ModuleIR under small-step / debug-rechecking operational
// semantics: <term, env, live origins, admitted prefix, trace, budget>.
//
// Ownership invariant (checked at every step when cfg.CheckInvariants is true):
// Every non-reusable origin returned by eval() in a normal/return value or
// failPayload carries +1 in tempOrigins until transferred into an envFrame,
// consumed by a primitive, or discarded. Every live linear origin has total
// owner count 1 across active/suspended envFrames, tempOrigins, and
// circuit-owned stream tails (unless managed by an enclosing using slot).
// Every live affine origin has total owner count <= 1.
type Runtime struct {
	mod             *spec.ModuleIR
	cfg             Config
	refrains        map[string]*spec.RefrainIR
	baseEnv         *envFrame
	env             *envFrame
	callFrames      []*envFrame
	liveOrigins     map[spec.OriginID]*liveOrigin
	consumedOrigins map[spec.OriginID]bool
	droppedOrigins  map[spec.OriginID]bool
	tempOrigins     map[spec.OriginID]int // in-flight temporaries not yet bound to env
	circuits        map[spec.ScopeID]*grammar.Checker
	frameRefs       map[frameRefKey]string
	trace           []TraceEvent
	served          map[string]Value
	cost            CostCounters
	stepLimit       uint64
	traceLimit      int
	callDepth       map[string]uint64
	currentDepth    uint64
	stepChecks      int
	nextFrameSeq    uint64
	nextOriginSeq   uint64
}

// NewRuntime constructs a fresh Runtime for mod and cfg.
func NewRuntime(mod *spec.ModuleIR, cfg Config) *Runtime {
	stepLimit := cfg.MaxSteps
	if stepLimit == 0 && mod != nil && mod.Profile.MaxExpandedSteps > 0 {
		stepLimit = mod.Profile.MaxExpandedSteps
	}
	if stepLimit == 0 {
		stepLimit = spec.DefaultMaxExpandedSteps
	}
	traceLimit := cfg.MaxTraceEvents
	if traceLimit <= 0 {
		traceLimit = 1024
	}
	refrains := make(map[string]*spec.RefrainIR)
	if mod != nil {
		for i := range mod.Refrains {
			r := &mod.Refrains[i]
			refrains[r.Name] = r
		}
	}
	base := newEnvFrame(nil)
	return &Runtime{
		mod:             mod,
		cfg:             cfg,
		refrains:        refrains,
		baseEnv:         base,
		env:             base,
		liveOrigins:     make(map[spec.OriginID]*liveOrigin),
		consumedOrigins: make(map[spec.OriginID]bool),
		droppedOrigins:  make(map[spec.OriginID]bool),
		tempOrigins:     make(map[spec.OriginID]int),
		circuits:        make(map[spec.ScopeID]*grammar.Checker),
		frameRefs:       make(map[frameRefKey]string),
		served:          make(map[string]Value),
		stepLimit:       stepLimit,
		traceLimit:      traceLimit,
		callDepth:       make(map[string]uint64),
	}
}

// Eval evaluates the named refrain in mod with args under cfg.
func Eval(mod *spec.ModuleIR, fnName string, args []Value, cfg Config) (*Result, error) {
	if mod == nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "nil ModuleIR")
	}
	if err := rejectCustodyModule(mod); err != nil {
		return nil, err
	}
	rt := NewRuntime(mod, cfg)
	ref, ok := rt.refrains[fnName]
	if !ok {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unknown refrain %q", fnName)
	}
	if len(args) != len(ref.Args) {
		return nil, spec.NewDiag(spec.ErrType, ref.Span, "refrain %q expects %d args, got %d", fnName, len(ref.Args), len(args))
	}

	// Register any input defaults into top-level baseEnv.
	for _, inp := range mod.Inputs {
		if inp.Default != nil {
			out, err := rt.eval(inp.Default)
			if err != nil {
				return nil, err
			}
			if out.exit.Tag == spec.ExitNormal {
				if err := rt.registerValueOrigins(out.val, inp.Name, true, inp.Span); err != nil {
					return nil, err
				}
				rt.baseEnv.bind(inp.Name, out.val)
				rt.releaseTemp(out.val)
			} else {
				rt.releaseOutcomeTemp(out)
			}
		}
	}

	// Register all non-reusable origins (including inside composites) and stage
	// each argument as an in-flight temp before invoking callRefrain.
	callArgs := make([]Value, len(args))
	for i, p := range ref.Args {
		v := args[i]
		v.Provenance = ProvenanceSimulated
		if err := rt.registerValueOrigins(v, p.Name, false, p.Span); err != nil {
			return nil, err
		}
		rt.holdTemp(v)
		callArgs[i] = v
	}

	out, err := rt.callRefrain(ref, callArgs, ref.Span)
	if err != nil {
		return nil, err
	}
	rt.releaseOutcomeTemp(out)

	// On return/normal/fail exit, verify no linear origins were leaked outside the outcome.
	if err := rt.checkReturnOrigins(out, ref.Span); err != nil {
		return nil, err
	}

	return rt.buildResult(out), nil
}

// EvalModule executes top-level script statements in mod under cfg, returning
// the simulated frame trace, served routes, final value, cost counters, and live-origin audit.
func EvalModule(mod *spec.ModuleIR, cfg Config) (*Result, error) {
	if mod == nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "nil ModuleIR")
	}
	if err := rejectCustodyModule(mod); err != nil {
		return nil, err
	}
	rt := NewRuntime(mod, cfg)

	for _, inp := range mod.Inputs {
		if inp.Default != nil {
			out, err := rt.eval(inp.Default)
			if err != nil {
				return nil, err
			}
			if out.exit.Tag != spec.ExitNormal {
				rt.releaseOutcomeTemp(out)
				if err := rt.checkReturnOrigins(out, inp.Span); err != nil {
					return nil, err
				}
				return rt.buildResult(out), nil
			}
			if err := rt.registerValueOrigins(out.val, inp.Name, true, inp.Span); err != nil {
				return nil, err
			}
			rt.baseEnv.bind(inp.Name, out.val)
			rt.releaseTemp(out.val)
		}
	}

	last := normalOutcome(UnitVal())
	for i, stmt := range mod.TopLevel {
		out, err := rt.eval(stmt)
		if err != nil {
			return nil, err
		}
		if out.exit.Tag != spec.ExitNormal {
			last = out
			break
		}
		if i < len(mod.TopLevel)-1 {
			if derr := rt.discardTempValue(out.val, stmt.IRSpan()); derr != nil {
				return nil, derr
			}
		} else {
			last = out
		}
	}
	rt.releaseOutcomeTemp(last)

	if err := rt.checkReturnOrigins(last, spec.Span{}); err != nil {
		return nil, err
	}
	return rt.buildResult(last), nil
}

func (rt *Runtime) releaseOutcomeTemp(out stepOutcome) {
	if out.exit.Tag == spec.ExitNormal || out.exit.Tag == spec.ExitReturn {
		rt.releaseTemp(out.val)
	}
	if out.failPayload != nil {
		rt.releaseTemp(*out.failPayload)
	}
}

func (rt *Runtime) buildResult(out stepOutcome) *Result {
	out.val.Provenance = ProvenanceSimulated
	audit := rt.buildAudit()
	return &Result{
		Value:       out.val,
		Exit:        out.exit,
		FailCode:    out.failCode,
		FailMsg:     out.failMsg,
		FailPayload: out.failPayload,
		AbortReason: out.abortReason,
		Trace:       append([]TraceEvent(nil), rt.trace...),
		Served:      rt.served,
		Cost:        rt.cost,
		Audit:       audit,
		Provenance:  ProvenanceSimulated,
	}
}

func (rt *Runtime) buildAudit() OriginAudit {
	audit := OriginAudit{StepChecks: rt.stepChecks}
	for id, lo := range rt.liveOrigins {
		if lo.discipline == spec.UseLinear {
			audit.LiveLinear = append(audit.LiveLinear, id)
		} else if lo.discipline == spec.UseAffine {
			audit.LiveAffine = append(audit.LiveAffine, id)
		}
	}
	for id := range rt.consumedOrigins {
		audit.Consumed = append(audit.Consumed, id)
	}
	for id := range rt.droppedOrigins {
		audit.Dropped = append(audit.Dropped, id)
	}
	sort.Slice(audit.LiveLinear, func(i, j int) bool { return audit.LiveLinear[i] < audit.LiveLinear[j] })
	sort.Slice(audit.LiveAffine, func(i, j int) bool { return audit.LiveAffine[i] < audit.LiveAffine[j] })
	sort.Slice(audit.Consumed, func(i, j int) bool { return audit.Consumed[i] < audit.Consumed[j] })
	sort.Slice(audit.Dropped, func(i, j int) bool { return audit.Dropped[i] < audit.Dropped[j] })
	return audit
}

// step debits 1 unit of fuel and runs per-step injective live-origin verification.
func (rt *Runtime) step(span spec.Span) error {
	if err := rt.debitSteps(1, span); err != nil {
		return err
	}
	if rt.cfg.CheckInvariants {
		return rt.checkLiveOriginInvariant(span)
	}
	return nil
}

func (rt *Runtime) debitSteps(n uint64, span spec.Span) error {
	if n == 0 {
		return nil
	}
	if rt.cost.Steps >= rt.stepLimit || n > rt.stepLimit-rt.cost.Steps {
		return spec.NewDiag(spec.ErrBudget, span, "step budget exhausted (limit %d)", rt.stepLimit)
	}
	rt.cost.Steps += n
	return nil
}

func (rt *Runtime) registerOrigin(id spec.OriginID, disc spec.UseDiscipline, owner string, scope spec.ScopeID, state string, span spec.Span) error {
	if id == "" || disc == spec.UseReusable {
		return nil
	}
	if _, exists := rt.liveOrigins[id]; exists {
		return spec.NewDiag(spec.ErrUse, span, "duplicate live origin %q", id).WithOrigin(string(id))
	}
	if rt.consumedOrigins[id] {
		return spec.NewDiag(spec.ErrUse, span, "origin %q already consumed", id).WithOrigin(string(id))
	}
	if rt.droppedOrigins[id] {
		return spec.NewDiag(spec.ErrUse, span, "origin %q already dropped", id).WithOrigin(string(id))
	}
	rt.liveOrigins[id] = &liveOrigin{
		origin:     id,
		discipline: disc,
		owner:      owner,
		scope:      scope,
		state:      state,
	}
	return nil
}

func (rt *Runtime) consumeOrigin(id spec.OriginID, span spec.Span) error {
	if id == "" {
		return nil
	}
	if rt.consumedOrigins[id] {
		return spec.NewDiag(spec.ErrUse, span, "duplicate move/consume of origin %q", id).WithOrigin(string(id))
	}
	if rt.droppedOrigins[id] {
		return spec.NewDiag(spec.ErrUse, span, "use of dropped origin %q", id).WithOrigin(string(id))
	}
	if _, ok := rt.liveOrigins[id]; !ok {
		return spec.NewDiag(spec.ErrUse, span, "consume of unregistered origin %q", id).WithOrigin(string(id))
	}
	delete(rt.liveOrigins, id)
	rt.consumedOrigins[id] = true
	return nil
}

func (rt *Runtime) dropOrigin(id spec.OriginID, span spec.Span) error {
	if id == "" {
		return nil
	}
	lo, ok := rt.liveOrigins[id]
	if !ok {
		if rt.consumedOrigins[id] || rt.droppedOrigins[id] {
			return spec.NewDiag(spec.ErrUse, span, "duplicate drop of origin %q", id).WithOrigin(string(id))
		}
		return nil
	}
	if lo.discipline == spec.UseLinear && !lo.inUsing {
		return spec.NewDiag(spec.ErrUse, span, "cannot drop linear origin %q without discharge", id).WithOrigin(string(id))
	}
	delete(rt.liveOrigins, id)
	rt.droppedOrigins[id] = true
	return nil
}

// walkValue traverses v in deterministic order, descending into non-consumed
// closure captures, composites, and existential payloads.
func walkValue(v Value, fn func(Value)) {
	fn(v)
	switch v.Kind {
	case ValTuple, ValList, ValCtor:
		for _, el := range v.Elems {
			walkValue(el, fn)
		}
	case ValRecord:
		keys := make([]string, 0, len(v.Fields))
		for k := range v.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walkValue(v.Fields[k], fn)
		}
	case ValExistential:
		if v.Inner != nil {
			walkValue(*v.Inner, fn)
		}
	case ValClosure:
		if v.Closure != nil && !v.Closure.Consumed {
			keys := make([]string, 0, len(v.Closure.Captures))
			for k := range v.Closure.Captures {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walkValue(v.Closure.Captures[k], fn)
			}
		}
	}
}

func valueScopeAndState(v Value) (spec.ScopeID, string) {
	if v.Handle != nil {
		return v.Handle.Scope, v.Handle.State
	}
	if v.Patch != nil {
		return v.Patch.Scope, v.Patch.To
	}
	if v.Tally != nil {
		return v.Tally.Round, ""
	}
	return "", ""
}

// firstNonReusableOrigin returns the first non-reusable origin found anywhere in v.
func firstNonReusableOrigin(v Value) (spec.OriginID, spec.UseDiscipline, bool) {
	var foundID spec.OriginID
	var foundDisc spec.UseDiscipline
	var found bool
	walkValue(v, func(cur Value) {
		if !found && cur.Origin != "" && cur.Discipline != spec.UseReusable {
			foundID = cur.Origin
			foundDisc = cur.Discipline
			found = true
		}
	})
	return foundID, foundDisc, found
}

func hasNonReusableOrigin(v Value) bool {
	_, _, ok := firstNonReusableOrigin(v)
	return ok
}

// registerValueOrigins recursively registers every non-reusable origin in v,
// propagating Handle/Patch/Tally scope metadata. When allowExisting is true,
// origins already present in rt.liveOrigins have their owner updated (while
// duplicate occurrences inside the same value v are still rejected).
func (rt *Runtime) registerValueOrigins(v Value, owner string, allowExisting bool, span spec.Span) error {
	seen := make(map[spec.OriginID]bool)
	var firstErr error
	walkValue(v, func(cur Value) {
		if firstErr != nil || cur.Origin == "" || cur.Discipline == spec.UseReusable {
			return
		}
		if seen[cur.Origin] {
			firstErr = spec.NewDiag(spec.ErrUse, span, "duplicate live origin %q in value", cur.Origin).WithOrigin(string(cur.Origin))
			return
		}
		seen[cur.Origin] = true
		scope, state := valueScopeAndState(cur)
		if lo, exists := rt.liveOrigins[cur.Origin]; exists && allowExisting {
			lo.owner = owner
			if lo.scope == "" && scope != "" {
				lo.scope = scope
			}
			if lo.state == "" && state != "" {
				lo.state = state
			}
			return
		}
		if err := rt.registerOrigin(cur.Origin, cur.Discipline, owner, scope, state, span); err != nil {
			firstErr = err
		}
	})
	return firstErr
}

// markValueInUsing marks all non-reusable origins inside v as owned by a using slot.
func (rt *Runtime) markValueInUsing(v Value, owner string) []spec.OriginID {
	var ids []spec.OriginID
	seen := make(map[spec.OriginID]bool)
	walkValue(v, func(cur Value) {
		if cur.Origin == "" || cur.Discipline == spec.UseReusable || seen[cur.Origin] {
			return
		}
		seen[cur.Origin] = true
		if lo, ok := rt.liveOrigins[cur.Origin]; ok {
			lo.inUsing = true
			lo.owner = owner
			ids = append(ids, cur.Origin)
		}
	})
	return ids
}

// dropValueOrigins atomically drops every non-reusable origin inside v.
// Fails with F4-USE without modifying state if any origin is linear (and not inUsing).
func (rt *Runtime) dropValueOrigins(v Value, span spec.Span) error {
	var toDrop []spec.OriginID
	var firstErr error
	walkValue(v, func(cur Value) {
		if firstErr != nil || cur.Origin == "" || cur.Discipline == spec.UseReusable {
			return
		}
		lo, ok := rt.liveOrigins[cur.Origin]
		if !ok {
			if rt.consumedOrigins[cur.Origin] || rt.droppedOrigins[cur.Origin] {
				firstErr = spec.NewDiag(spec.ErrUse, span, "duplicate drop of origin %q", cur.Origin).WithOrigin(string(cur.Origin))
			}
			return
		}
		if lo.discipline == spec.UseLinear && !lo.inUsing {
			firstErr = spec.NewDiag(spec.ErrUse, span, "cannot drop linear origin %q without discharge", cur.Origin).WithOrigin(string(cur.Origin))
			return
		}
		toDrop = append(toDrop, cur.Origin)
	})
	if firstErr != nil {
		return firstErr
	}
	for _, id := range toDrop {
		if err := rt.dropOrigin(id, span); err != nil {
			return err
		}
	}
	return nil
}

// discardTempValue releases an in-flight temporary's ownership counts, dropping
// any live affine origins and rejecting un-discharged linear origins (unless
// managed by an enclosing using slot).
func (rt *Runtime) discardTempValue(v Value, span spec.Span) error {
	rt.releaseTemp(v)
	var firstErr error
	walkValue(v, func(cur Value) {
		if firstErr != nil || cur.Origin == "" || cur.Discipline == spec.UseReusable {
			return
		}
		lo, ok := rt.liveOrigins[cur.Origin]
		if !ok {
			return
		}
		if lo.discipline == spec.UseLinear {
			if lo.inUsing {
				return
			}
			firstErr = spec.NewDiag(spec.ErrUse, span, "leaked linear origin %q on discard/exit", cur.Origin).WithOrigin(string(cur.Origin))
			return
		}
		if err := rt.dropOrigin(cur.Origin, span); err != nil {
			firstErr = err
		}
	})
	return firstErr
}

func (rt *Runtime) discardTempValues(vals []Value, span spec.Span) error {
	for _, v := range vals {
		if err := rt.discardTempValue(v, span); err != nil {
			return err
		}
	}
	return nil
}

// findValueScope reports whether v (or any nested value/closure capture) carries scope target.
func findValueScope(v Value, target spec.ScopeID) (string, bool) {
	if target == "" {
		return "", false
	}
	var desc string
	var found bool
	walkValue(v, func(cur Value) {
		if found {
			return
		}
		switch cur.Kind {
		case ValHandle:
			if cur.Handle != nil && cur.Handle.Scope == target {
				desc = fmt.Sprintf("handle(%s)", cur.Origin)
				found = true
			}
		case ValPatch:
			if cur.Patch != nil && cur.Patch.Scope == target {
				desc = fmt.Sprintf("patch(%s->%s)", cur.Patch.From, cur.Patch.To)
				found = true
			}
		case ValTally:
			if cur.Tally != nil && cur.Tally.Round == target {
				desc = fmt.Sprintf("tally(%s)", cur.Tally.Round)
				found = true
			}
		case ValExistential:
			if cur.Witness.Kind.Tag == spec.KindScope && cur.Witness.Scope == target {
				desc = fmt.Sprintf("existential(%s)", target)
				found = true
			}
		}
	})
	return desc, found
}

// collectValueOrigins walks v and counts every live resource origin contained in it.
func collectValueOrigins(v Value, counts map[spec.OriginID]int) {
	walkValue(v, func(cur Value) {
		if cur.Origin != "" && cur.Discipline != spec.UseReusable {
			counts[cur.Origin]++
		}
	})
}

func (rt *Runtime) countActiveOwners() map[spec.OriginID]int {
	counts := make(map[spec.OriginID]int, len(rt.liveOrigins))
	for id, c := range rt.tempOrigins {
		if c > 0 {
			counts[id] += c
		}
	}
	visited := make(map[*envFrame]bool)
	scanChain := func(start *envFrame) {
		for f := start; f != nil && !visited[f]; f = f.parent {
			visited[f] = true
			for _, ent := range f.entries {
				if ent.moved {
					continue
				}
				collectValueOrigins(ent.val, counts)
			}
		}
	}
	scanChain(rt.env)
	for _, suspended := range rt.callFrames {
		scanChain(suspended)
	}
	for id, lo := range rt.liveOrigins {
		if lo.circuitOwned {
			counts[id]++
		}
	}
	return counts
}

// checkLiveOriginInvariant enforces the Chapter 02 injective live-origin invariant:
// - Each live linear origin has exactly one owner (unless managed by a using slot).
// - Each live affine origin has at most one owner.
func (rt *Runtime) checkLiveOriginInvariant(span spec.Span) error {
	rt.stepChecks++
	if len(rt.liveOrigins) == 0 {
		return nil
	}
	counts := rt.countActiveOwners()
	ids := make([]spec.OriginID, 0, len(rt.liveOrigins))
	for id := range rt.liveOrigins {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		lo := rt.liveOrigins[id]
		n := counts[id]
		if n > 1 {
			return spec.NewDiag(spec.ErrUse, span, "live-origin invariant violated: origin %q has %d owners (expected <= 1)", id, n).WithOrigin(string(id))
		}
		if lo.discipline == spec.UseLinear && n == 0 && !lo.inUsing {
			return spec.NewDiag(spec.ErrUse, span, "live-origin invariant violated: linear origin %q has 0 owners (leaked)", id).WithOrigin(string(id))
		}
	}
	return nil
}

// checkFrameExit verifies that no unmoved live linear origin is dropped when f pops.
func (rt *Runtime) checkFrameExit(f *envFrame, span spec.Span) error {
	if !rt.cfg.CheckInvariants || f == nil {
		return nil
	}
	names := make([]string, 0, len(f.entries))
	for k := range f.entries {
		names = append(names, k)
	}
	sort.Strings(names)
	var leaked []spec.OriginID
	for _, k := range names {
		ent := f.entries[k]
		if ent.moved {
			continue
		}
		walkValue(ent.val, func(cur Value) {
			if cur.Origin == "" || cur.Discipline == spec.UseReusable {
				return
			}
			lo, stillLive := rt.liveOrigins[cur.Origin]
			if stillLive && lo.discipline == spec.UseLinear && !lo.inUsing {
				leaked = append(leaked, cur.Origin)
			}
		})
	}
	if len(leaked) > 0 {
		sort.Slice(leaked, func(i, j int) bool { return leaked[i] < leaked[j] })
		return spec.NewDiag(spec.ErrUse, span, "leaked linear origin %q on scope exit", leaked[0]).WithOrigin(string(leaked[0]))
	}
	return nil
}

// checkReturnOrigins verifies that on function/module exit, every remaining live
// linear origin is transferred in the returned value or failure payload (no leaked linear obligations).
func (rt *Runtime) checkReturnOrigins(out stepOutcome, span spec.Span) error {
	if !rt.cfg.CheckInvariants {
		return nil
	}
	returned := make(map[spec.OriginID]int)
	if out.exit.Tag == spec.ExitNormal || out.exit.Tag == spec.ExitReturn {
		collectValueOrigins(out.val, returned)
	}
	if out.failPayload != nil {
		collectValueOrigins(*out.failPayload, returned)
	}
	for id, c := range returned {
		if c > 1 {
			return spec.NewDiag(spec.ErrUse, span, "duplicate linear/affine origin %q in return value", id).WithOrigin(string(id))
		}
	}
	var leaked []spec.OriginID
	for id, lo := range rt.liveOrigins {
		if lo.discipline == spec.UseLinear && returned[id] == 0 {
			leaked = append(leaked, id)
		}
	}
	if len(leaked) > 0 {
		sort.Slice(leaked, func(i, j int) bool { return leaked[i] < leaked[j] })
		return spec.NewDiag(spec.ErrUse, span, "leaked linear origin %q on %s exit", leaked[0], out.exit.String()).WithOrigin(string(leaked[0]))
	}
	return nil
}

func (rt *Runtime) emitTrace(ev TraceEvent, span spec.Span) error {
	if len(rt.trace) >= rt.traceLimit {
		return spec.NewDiag(spec.ErrBudget, span, "trace event limit exceeded (%d)", rt.traceLimit)
	}
	ev.Line = span.Start.Line
	ev.Seq = len(rt.trace) + 1
	ev.Simulated = true
	ev.Provenance = ProvenanceSimulated
	rt.trace = append(rt.trace, ev)
	return nil
}

func (rt *Runtime) circuitChecker(scope spec.ScopeID) *grammar.Checker {
	if c, ok := rt.circuits[scope]; ok {
		return c
	}
	var chk grammar.Checker
	if rt.mod != nil && rt.mod.Profile.Wire == limits.V0 {
		chk = grammar.Checker{}
	} else {
		chk = grammar.NewCheckerV1()
	}
	rt.circuits[scope] = &chk
	return &chk
}

func (rt *Runtime) freshFrameID() string {
	rt.nextFrameSeq++
	return fmt.Sprintf("%064x", rt.nextFrameSeq)
}

func (rt *Runtime) freshOrigin(prefix string) spec.OriginID {
	rt.nextOriginSeq++
	return spec.OriginID(fmt.Sprintf("%s#%d", prefix, rt.nextOriginSeq))
}
