package ir

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
)

const (
	DomainTypes     = "fari/app/types/1"
	DomainInterface = "fari/app/interface/1"
	DomainPlan      = "fari/app/plan/1"
)

const (
	canonText uint8 = 0
	canonUint uint8 = 1
	canonList uint8 = 2
)

type canonNode struct {
	form     uint8
	text     string
	u        uint64
	children []canonNode
}

func cText(s string) canonNode { return canonNode{form: canonText, text: s} }
func cUint(u uint64) canonNode { return canonNode{form: canonUint, u: u} }
func cBool(b bool) canonNode {
	if b {
		return cUint(1)
	}
	return cUint(0)
}
func cList(ch ...canonNode) canonNode { return canonNode{form: canonList, children: ch} }
func cInt(v int64) canonNode {
	if v < 0 {
		mag := uint64(-(v + 1)) + 1
		return cList(cUint(1), cUint(mag))
	}
	return cList(cUint(0), cUint(uint64(v)))
}

func appendUvarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func encodeCanonNode(dst []byte, n canonNode) []byte {
	var payload []byte
	switch n.form {
	case canonText:
		payload = make([]byte, 1+len(n.text))
		payload[0] = canonText
		copy(payload[1:], n.text)
	case canonUint:
		payload = make([]byte, 1, 11)
		payload[0] = canonUint
		payload = appendUvarint(payload, n.u)
	case canonList:
		payload = []byte{canonList}
		for _, ch := range n.children {
			payload = encodeCanonNode(payload, ch)
		}
	}
	dst = appendUvarint(dst, uint64(len(payload)))
	return append(dst, payload...)
}

func hashCanon(domain string, root canonNode) string {
	var buf []byte
	buf = append(buf, domain...)
	buf = append(buf, 0)
	buf = encodeCanonNode(buf, root)
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}

// CanonicalSourceBytes returns a BOM-free, LF-normalized copy with trailing newline on non-empty input.
func CanonicalSourceBytes(src []byte) []byte {
	trimmed := bytes.TrimPrefix(src, []byte{0xef, 0xbb, 0xbf})
	out := make([]byte, 0, len(trimmed)+1)
	for i := 0; i < len(trimmed); i++ {
		b := trimmed[i]
		if b == '\r' {
			out = append(out, '\n')
			if i+1 < len(trimmed) && trimmed[i+1] == '\n' {
				i++
			}
			continue
		}
		out = append(out, b)
	}
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return out
}

// ComputeSourceDigest computes the SHA-256 hex digest of exact source bytes.
func ComputeSourceDigest(prog *Program) string {
	if prog == nil || prog.Source == nil {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	if prog.Source.SHA256 != "" && len(prog.Source.Bytes) == 0 {
		return prog.Source.SHA256
	}
	sum := sha256.Sum256(prog.Source.Bytes)
	return hex.EncodeToString(sum[:])
}

// ComputeCanonicalSourceDigest computes the SHA-256 hex digest of canonicalized source bytes.
func ComputeCanonicalSourceDigest(prog *Program) string {
	if prog == nil || prog.Source == nil {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(CanonicalSourceBytes(prog.Source.Bytes))
	return hex.EncodeToString(sum[:])
}

// ComputeInterfaceDigest returns the deterministic SHA-256 digest of p's public contract.
// Private function bodies, comments, and source spans are excluded so interface-compatible
// implementation edits preserve InterfaceDigest while changing PlanDigest.
func ComputeInterfaceDigest(prog *Program) string {
	if prog == nil {
		return hashCanon(DomainInterface, cText("nil"))
	}
	imports := make([]ImportPin, len(prog.Imports))
	copy(imports, prog.Imports)
	sort.Slice(imports, func(i, j int) bool { return imports[i].Module < imports[j].Module })
	importNodes := make([]canonNode, len(imports))
	for i, im := range imports {
		importNodes[i] = cList(cText(im.Module), cText(im.InterfaceDigest), cText(im.SourceDigest))
	}

	var pubTypes []TypeDecl
	for _, td := range prog.Types {
		if td.Export {
			pubTypes = append(pubTypes, td)
		}
	}
	sort.Slice(pubTypes, func(i, j int) bool { return pubTypes[i].Name < pubTypes[j].Name })
	typeNodes := make([]canonNode, len(pubTypes))
	for i, td := range pubTypes {
		typeNodes[i] = canonTypeDecl(td)
	}

	var pubFuncs []FuncDecl
	for _, fn := range prog.Functions {
		if fn.Export || fn.IsDecision {
			pubFuncs = append(pubFuncs, fn)
		}
	}
	sort.Slice(pubFuncs, func(i, j int) bool { return pubFuncs[i].Name < pubFuncs[j].Name })
	funcNodes := make([]canonNode, len(pubFuncs))
	for i, fn := range pubFuncs {
		funcNodes[i] = canonFuncSig(fn)
	}

	effects := make([]EffectDecl, len(prog.Effects))
	copy(effects, prog.Effects)
	sort.Slice(effects, func(i, j int) bool { return effects[i].Name < effects[j].Name })
	effNodes := make([]canonNode, len(effects))
	for i, ef := range effects {
		effNodes[i] = canonEffectDecl(ef)
	}

	var smNode canonNode
	if prog.StateMachine != nil {
		sm := prog.StateMachine
		smNode = cList(
			cText(sm.InitFn), cText(sm.StepFn),
			canonType(sm.InputType), canonType(sm.StateType), canonType(sm.EventType), canonType(sm.ReplyType),
			canonBudget(sm.Budget),
			canonCheckpoint(sm.Checkpoint),
		)
	}

	actors := make([]ActorDecl, 0, len(prog.Actors))
	for _, a := range prog.Actors {
		if a.Export {
			actors = append(actors, a)
		}
	}
	sort.Slice(actors, func(i, j int) bool { return actors[i].Name < actors[j].Name })
	actorNodes := make([]canonNode, len(actors))
	for i, a := range actors {
		actorNodes[i] = cList(
			cText(a.Name), canonType(a.StateType), canonType(a.MessageType), canonType(a.ReplyType),
			cUint(a.MailboxLimit), cText(string(a.Backpressure)), cBool(a.PerSenderOrder), cBool(a.RestartEpochPin),
			canonEffectRow(a.Effects), canonBudget(a.Budget),
		)
	}

	services := make([]ServiceSpec, len(prog.Services))
	copy(services, prog.Services)
	sort.Slice(services, func(i, j int) bool { return services[i].Name < services[j].Name })
	svcNodes := make([]canonNode, len(services))
	for i, s := range services {
		svcNodes[i] = canonService(s)
	}

	workflows := make([]WorkflowSpec, len(prog.Workflows))
	copy(workflows, prog.Workflows)
	sort.Slice(workflows, func(i, j int) bool { return workflows[i].Name < workflows[j].Name })
	wfNodes := make([]canonNode, len(workflows))
	for i, w := range workflows {
		wfNodes[i] = canonWorkflow(w)
	}

	stores := make([]StoreSpec, len(prog.Stores))
	copy(stores, prog.Stores)
	sort.Slice(stores, func(i, j int) bool { return stores[i].Name < stores[j].Name })
	storeNodes := make([]canonNode, len(stores))
	for i, st := range stores {
		storeNodes[i] = canonStore(st)
	}

	protos := make([]ProtocolSpec, len(prog.Protocols))
	copy(protos, prog.Protocols)
	sort.Slice(protos, func(i, j int) bool { return protos[i].Name < protos[j].Name })
	protoNodes := make([]canonNode, len(protos))
	for i, pr := range protos {
		protoNodes[i] = canonProtocol(pr)
	}

	clis := make([]CLISpec, len(prog.CLIs))
	copy(clis, prog.CLIs)
	sort.Slice(clis, func(i, j int) bool { return clis[i].Name < clis[j].Name })
	cliNodes := make([]canonNode, len(clis))
	for i, c := range clis {
		cliNodes[i] = canonCLI(c)
	}

	clients := make([]ClientSpec, len(prog.Clients))
	copy(clients, prog.Clients)
	sort.Slice(clients, func(i, j int) bool { return clients[i].Name < clients[j].Name })
	clientNodes := make([]canonNode, len(clients))
	for i, cl := range clients {
		clientNodes[i] = canonClient(cl)
	}

	uis := make([]UISpec, len(prog.UIs))
	copy(uis, prog.UIs)
	sort.Slice(uis, func(i, j int) bool { return uis[i].Name < uis[j].Name })
	uiNodes := make([]canonNode, len(uis))
	for i, u := range uis {
		uiNodes[i] = canonUISig(u)
	}

	root := cList(
		cText(prog.ABI),
		cText(prog.Edition),
		cText(prog.Module),
		canonProfile(prog.Profile),
		cList(importNodes...),
		cList(typeNodes...),
		cList(funcNodes...),
		cList(effNodes...),
		smNode,
		cList(actorNodes...),
		cList(svcNodes...),
		cList(wfNodes...),
		cList(storeNodes...),
		cList(protoNodes...),
		cList(cliNodes...),
		cList(clientNodes...),
		cList(uiNodes...),
	)
	return hashCanon(DomainInterface, root)
}

// ComputePlanDigest returns the deterministic SHA-256 digest of the complete checked IR plan
// (including all function bodies, continuations, actors, supervisors, UI trees, and P7 specs,
// excluding non-semantic source spans).
func ComputePlanDigest(prog *Program) string {
	if prog == nil {
		return hashCanon(DomainPlan, cText("nil"))
	}
	types := make([]TypeDecl, len(prog.Types))
	copy(types, prog.Types)
	sort.Slice(types, func(i, j int) bool { return types[i].Name < types[j].Name })
	typeNodes := make([]canonNode, len(types))
	for i, td := range types {
		typeNodes[i] = canonTypeDecl(td)
	}

	funcs := make([]FuncDecl, len(prog.Functions))
	copy(funcs, prog.Functions)
	sort.Slice(funcs, func(i, j int) bool { return funcs[i].Name < funcs[j].Name })
	funcNodes := make([]canonNode, len(funcs))
	for i, fn := range funcs {
		funcNodes[i] = cList(canonFuncSig(fn), canonExpr(fn.Body))
	}

	var contNodes []canonNode
	if prog.StateMachine != nil {
		conts := make([]ContinuationDecl, len(prog.StateMachine.Continuations))
		copy(conts, prog.StateMachine.Continuations)
		sort.Slice(conts, func(i, j int) bool { return conts[i].ID < conts[j].ID })
		for _, c := range conts {
			caps := make([]canonNode, len(c.LiveCaptures))
			for j, f := range c.LiveCaptures {
				caps[j] = canonFieldDecl(f)
			}
			contNodes = append(contNodes, cList(
				cText(c.ID), cText(c.Name), cText(c.PendingEffect),
				cText(c.ResumeParam), canonType(c.ResumeType),
				cList(caps...), canonExpr(c.Body),
			))
		}
	}

	actors := make([]ActorDecl, len(prog.Actors))
	copy(actors, prog.Actors)
	sort.Slice(actors, func(i, j int) bool { return actors[i].Name < actors[j].Name })
	actorNodes := make([]canonNode, len(actors))
	for i, a := range actors {
		hNodes := make([]canonNode, len(a.Handlers))
		for j, h := range a.Handlers {
			hNodes[j] = cList(cText(h.Name), cText(h.MessageName), cText(h.ParamName), canonType(h.ParamType), canonEffectRow(h.Effects), canonExpr(h.Body))
		}
		actorNodes[i] = cList(
			cText(a.Name), cBool(a.Export), canonType(a.StateType), canonExpr(a.InitExpr),
			canonType(a.MessageType), canonType(a.ReplyType), cUint(a.MailboxLimit),
			cText(string(a.Backpressure)), cBool(a.PerSenderOrder), cBool(a.RestartEpochPin),
			canonEffectRow(a.Effects), canonBudget(a.Budget), cList(hNodes...),
		)
	}

	sups := make([]SupervisorSpec, len(prog.Supervisors))
	copy(sups, prog.Supervisors)
	sort.Slice(sups, func(i, j int) bool { return sups[i].Name < sups[j].Name })
	supNodes := make([]canonNode, len(sups))
	for i, sp := range sups {
		cNodes := make([]canonNode, len(sp.Children))
		for j, ch := range sp.Children {
			cNodes[j] = cList(cText(ch.Name), cText(ch.Actor), cText(string(ch.Restart)), canonBudget(ch.BudgetShare), cUint(ch.ShutdownDeadlineMS))
		}
		supNodes[i] = cList(cText(sp.Name), cBool(sp.Export), cText(string(sp.Strategy)), cUint(sp.MaxRestarts), cUint(sp.WindowMS), cBool(sp.EpochIncrementOnRestart), cText(sp.OnExhausted), cList(cNodes...))
	}

	uis := make([]UISpec, len(prog.UIs))
	copy(uis, prog.UIs)
	sort.Slice(uis, func(i, j int) bool { return uis[i].Name < uis[j].Name })
	uiNodes := make([]canonNode, len(uis))
	for i, u := range uis {
		uiNodes[i] = canonUIFull(u)
	}

	root := cList(
		cText(ComputeInterfaceDigest(prog)),
		cList(typeNodes...),
		cList(funcNodes...),
		cList(contNodes...),
		cList(actorNodes...),
		cList(supNodes...),
		cList(uiNodes...),
		cUint(uint64(len(prog.Scenarios))),
		cUint(uint64(len(prog.Properties))),
		cUint(uint64(len(prog.Generators))),
	)
	return hashCanon(DomainPlan, root)
}

func canonProfile(p Profile) canonNode {
	return cList(
		cText(p.Name), cText(p.Target),
		cUint(p.MaxLoopSteps), cUint(p.MaxAllocBytes),
		cUint(uint64(p.MaxCallDepth)), cUint(uint64(p.MaxTypeNodes)),
		cUint(uint64(p.MaxActors)), cUint(uint64(p.MaxPendingTickets)),
		cBool(p.AllowFloat64), cText(string(p.Float64.NaN)), cText(string(p.Float64.Inf)), cText(string(p.Float64.Rounding)),
		cBool(p.RequireSerializableCheckpoints),
	)
}

func canonEffectRow(er EffectRow) canonNode {
	norm := NewEffectRow(er...)
	ch := make([]canonNode, len(norm))
	for i, n := range norm {
		ch[i] = cText(n)
	}
	return cList(ch...)
}

func canonFieldDecl(f FieldDecl) canonNode {
	return cList(cText(f.Name), canonType(f.Type), cText(f.JsonName), cBool(f.OmitIfMissing))
}

func canonTypeDecl(td TypeDecl) canonNode {
	ps := make([]canonNode, len(td.Params))
	for i, p := range td.Params {
		ps[i] = cText(p)
	}
	return cList(cText(td.Name), cBool(td.Export), cBool(td.Opaque), cList(ps...), canonType(td.Body))
}

func canonType(t *Type) canonNode {
	if t == nil {
		return cText("nil")
	}
	var extra []canonNode
	extra = append(extra, cText(string(t.Kind)), cText(t.Name), cText(t.NominalID), cUint(t.Min), cUint(t.Max), cUint(t.MaxDepth))
	switch t.Kind {
	case TypeFixed:
		extra = append(extra, cUint(uint64(t.Scale)), cUint(uint64(t.Precision)), cText(string(t.Rounding)))
	case TypeFloat64:
		if t.Float != nil {
			extra = append(extra, cText(string(t.Float.NaN)), cText(string(t.Float.Inf)), cText(string(t.Float.Rounding)))
		}
	case TypeTimestamp, TypeDuration:
		extra = append(extra, cText(string(t.Unit)))
	case TypeSeq, TypeSet, TypeQueue, TypeArena, TypeRef, TypeOption, TypeJsonPresence, TypeChannel, TypeContinuation:
		extra = append(extra, canonType(t.Elem))
	case TypeMap:
		extra = append(extra, canonType(t.Key), canonType(t.Elem))
	case TypeResult:
		extra = append(extra, canonType(t.Elem), canonType(t.Err))
	case TypePQueue:
		extra = append(extra, canonType(t.Elem), canonType(t.Priority), cText(string(t.Order)))
	case TypeTuple, TypeNamed:
		ch := make([]canonNode, len(t.Elems))
		for i, e := range t.Elems {
			ch[i] = canonType(e)
		}
		extra = append(extra, cList(ch...))
	case TypeRecord:
		fs := make([]canonNode, len(t.Fields))
		for i, f := range t.Fields {
			fs[i] = canonFieldDecl(f)
		}
		extra = append(extra, cList(fs...))
	case TypeChoice:
		vs := make([]canonNode, len(t.Variants))
		for i, v := range t.Variants {
			fs := make([]canonNode, len(v.Fields))
			for j, f := range v.Fields {
				fs[j] = canonFieldDecl(f)
			}
			vs[i] = cList(cText(v.Name), cUint(uint64(v.Tag)), cList(fs...))
		}
		extra = append(extra, cList(vs...))
	case TypeClosure:
		ps := make([]canonNode, len(t.Params))
		for i, p := range t.Params {
			ps[i] = canonType(p)
		}
		vs := make([]canonNode, len(t.ClosureVariants))
		for i, cv := range t.ClosureVariants {
			fs := make([]canonNode, len(cv.EnvFields))
			for j, f := range cv.EnvFields {
				fs[j] = canonFieldDecl(f)
			}
			vs[i] = cList(cText(cv.Tag), cUint(cv.MaxEnvBytes), cList(fs...))
		}
		extra = append(extra, cText(t.ClosureTag), cBool(t.Once), cUint(t.MaxEnvBytes), cList(ps...), canonType(t.Return), canonEffectRow(t.Effects), cList(vs...))
	case TypeTicket:
		extra = append(extra, cText(t.EffectName), canonType(t.Elem))
	case TypeActorRef:
		extra = append(extra, canonType(t.Msg), canonType(t.Reply))
	case TypeVar:
		extra = append(extra, cText(string(t.Use)), cBool(t.NeedsData), cBool(t.NeedsEq), cBool(t.NeedsOrd))
	}
	return cList(extra...)
}

func canonFuncSig(fn FuncDecl) canonNode {
	ps := make([]canonNode, len(fn.Params))
	for i, p := range fn.Params {
		ps[i] = cList(cText(p.Name), canonType(p.Type))
	}
	return cList(cText(fn.Name), cBool(fn.Export), cBool(fn.IsDecision), cList(ps...), canonType(fn.Return), canonEffectRow(fn.Effects), cUint(fn.MaxWork))
}

func canonRetry(r RetryPolicy) canonNode {
	errs := append([]string(nil), r.RetryableErrors...)
	sort.Strings(errs)
	es := make([]canonNode, len(errs))
	for i, e := range errs {
		es[i] = cText(e)
	}
	return cList(cUint(r.MaxAttempts), cUint(r.InitialBackoffMS), cUint(r.MaxBackoffMS), cText(string(r.Backoff)), cBool(r.IdempotentOnly), cList(es...))
}

func canonEffectDecl(ef EffectDecl) canonNode {
	return cList(
		cText(ef.Name), cText(string(ef.Kind)),
		canonType(ef.RequestType), canonType(ef.ResultType),
		cText(ef.RequiredCapability),
		cUint(ef.MaxCalls), cUint(ef.MaxRequestBytes), cUint(ef.MaxResultBytes), cUint(ef.DeadlineMS),
		canonRetry(ef.Retry), cText(string(ef.Delivery)), cText(ef.CompensatingEffect), cBool(ef.Idempotent),
	)
}

func canonBudget(b BudgetSpec) canonNode {
	keys := make([]string, 0, len(b.ChargeTable))
	for k := range b.ChargeTable {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ct := make([]canonNode, len(keys))
	for i, k := range keys {
		ct[i] = cList(cText(k), cUint(b.ChargeTable[k]))
	}
	return cList(cUint(b.MaxSteps), cUint(b.MaxAllocBytes), cUint(b.MaxCalls), cUint(b.MaxOutputBytes), cUint(b.MaxWallTimeMS), cUint(b.MaxPendingTickets), cList(ct...))
}

func canonCheckpoint(cp CheckpointSchema) canonNode {
	cs := make([]canonNode, len(cp.Counters))
	for i, f := range cp.Counters {
		cs[i] = canonFieldDecl(f)
	}
	migs := append([]string(nil), cp.AllowedMigrations...)
	sort.Strings(migs)
	ms := make([]canonNode, len(migs))
	for i, m := range migs {
		ms[i] = cText(m)
	}
	return cList(canonType(cp.StateType), cUint(cp.PendingTicketsBound), canonType(cp.EventType), cList(cs...), cBool(cp.RequireExactPins), cList(ms...))
}

func canonService(s ServiceSpec) canonNode {
	routes := make([]RouteSpec, len(s.Routes))
	copy(routes, s.Routes)
	sort.Slice(routes, func(i, j int) bool { return routes[i].Name < routes[j].Name })
	rs := make([]canonNode, len(routes))
	for i, r := range routes {
		rs[i] = cList(cText(r.Name), cText(r.Method), cText(r.Path), canonType(r.InputType), canonType(r.OutputType), canonType(r.ErrorType), cText(r.HandlerFn), cText(r.AuthRequirement), canonEffectRow(r.Effects))
	}
	return cList(cText(s.Name), cText(s.Version), cText(s.StoreRef), canonBudget(s.Limits), cList(rs...))
}

func canonWorkflow(w WorkflowSpec) canonNode {
	ss := make([]canonNode, len(w.Steps))
	for i, st := range w.Steps {
		ss[i] = cList(cText(st.Name), cText(st.Fn), cText(st.Compensator), canonRetry(st.Retry), cUint(st.TimeoutMS))
	}
	return cList(cText(w.Name), canonType(w.InputType), canonType(w.StateType), canonType(w.OutputType), cText(w.CompensationOrder), canonCheckpoint(w.Checkpoint), cList(ss...))
}

func canonStore(s StoreSpec) canonNode {
	es := make([]canonNode, len(s.Entities))
	for i, e := range s.Entities {
		es[i] = cList(cText(e.Name), canonType(e.KeyType), canonType(e.ValueType), cUint(e.MaxRecords))
	}
	ms := make([]canonNode, len(s.Migrations))
	for i, m := range s.Migrations {
		ms[i] = cList(cText(m.ID), cText(m.FromVersion), cText(m.ToVersion), cBool(m.RequiresHostApproval), cBool(m.Reversible))
	}
	return cList(cText(s.Name), cText(string(s.Kind)), cText(s.Version), cList(es...), cList(ms...))
}

func canonProtocol(p ProtocolSpec) canonNode {
	ts := make([]canonNode, len(p.Transitions))
	for i, t := range p.Transitions {
		ts[i] = cList(cText(t.From), cText(t.Sender), cText(t.Receiver), cText(t.MessageName), canonType(t.PayloadType), cUint(t.DeadlineMS), cText(t.To))
	}
	return cList(cText(p.Name), cText(p.InitialState), cList(ts...))
}

func canonCLI(c CLISpec) canonNode {
	cmds := make([]canonNode, len(c.Commands))
	for i, cmd := range c.Commands {
		cmds[i] = cList(cText(cmd.Name), cText(cmd.HandlerFn), cText(cmd.RouteRef))
	}
	return cList(cText(c.Name), cList(cmds...))
}

func canonClient(c ClientSpec) canonNode {
	eps := make([]canonNode, len(c.Endpoints))
	for i, ep := range c.Endpoints {
		eps[i] = cList(cText(ep.Name), cText(ep.RouteRef), canonType(ep.InputType), canonType(ep.OutputType), canonType(ep.ErrorType), canonRetry(ep.Retry), cUint(ep.TimeoutMS))
	}
	return cList(cText(c.Name), cText(c.TargetService), cText(c.AuthScheme), cList(eps...))
}

func canonUISig(u UISpec) canonNode {
	cs := make([]canonNode, len(u.Components))
	for i, c := range u.Components {
		cs[i] = cList(cText(c.Name), canonType(c.StateType), canonType(c.EventType), cBool(c.KeyedPatching))
	}
	ss := make([]canonNode, len(u.Streams))
	for i, s := range u.Streams {
		ss[i] = cList(cText(s.Name), cText(string(s.Transport)), cText(s.Channel), canonType(s.EventType), cUint(s.QueueLimit))
	}
	return cList(cText(u.Name), cBool(u.Interactive), cText(u.RootComponent), cBool(u.EscapeHTML), cBool(u.KeyboardNav), cBool(u.ReducedMotion), cList(cs...), cList(ss...))
}

func canonUIFull(u UISpec) canonNode {
	cs := make([]canonNode, len(u.Components))
	for i, c := range u.Components {
		ds := make([]canonNode, len(c.Derived))
		for j, d := range c.Derived {
			ds[j] = cList(cText(d.Name), canonType(d.ResultType), canonExpr(d.Expr))
		}
		hs := make([]canonNode, len(c.Handlers))
		for j, h := range c.Handlers {
			hs[j] = cList(cText(h.EventName), cText(h.ParamName), canonType(h.ParamType), canonEffectRow(h.Effects), canonExpr(h.Body))
		}
		cs[i] = cList(cText(c.Name), canonType(c.StateType), canonExpr(c.InitExpr), cList(ds...), cList(hs...))
	}
	return cList(canonUISig(u), cList(cs...))
}

func canonExpr(e *Expr) canonNode {
	if e == nil {
		return cText("nil")
	}
	var fields []canonNode
	fields = append(fields,
		cText(string(e.Kind)), canonType(e.Type),
		cText(string(e.ConstKind)), cBool(e.BoolVal), cInt(e.IntVal), cUint(e.UintVal),
		cText(strconv.FormatUint(math.Float64bits(e.FloatVal), 16)),
		cText(e.StrVal), cText(hex.EncodeToString(e.BytesVal)), cUint(uint64(e.Scale)),
		cText(e.Name), cText(e.TypeName), cText(e.Variant), cText(e.Field), cText(e.Label), cInt(int64(e.Index)), cBool(e.Mutable),
		cText(string(e.UnaryOp)), cText(string(e.BinOp)), cText(string(e.Overflow)), cText(string(e.Rounding)), cBool(e.Checked),
		cText(e.ElemVar), cText(e.AccVar), cText(e.IndexVar), cUint(e.MaxSteps), cUint(e.MaxIters),
		cText(string(e.CollOp)), cText(string(e.StringOp)), cText(string(e.BytesOp)), cText(string(e.RegexOp)),
		cText(string(e.JsonKind)), cText(string(e.JsonOp)), cText(string(e.TimeOp)), cText(string(e.TimeUnit)),
		cText(string(e.SortOrder)), cUint(e.Capacity), cText(e.Pattern), cUint(e.MaxInputBytes),
		cText(e.ClosureTag), cBool(e.Once),
		cText(e.Effect), cText(e.ContinuationID), cUint(e.TimeoutMS), cBool(e.IncludePending),
		cText(e.Actor), cUint(e.Quorum), cText(e.TieBreak), cText(e.LatePolicy), cText(e.Compensator), cText(e.Reason), cUint(e.DeadlineMS),
	)
	for _, sub := range []*Expr{e.Target, e.Cond, e.Then, e.Else, e.Value, e.Left, e.Right, e.Body, e.Init, e.Step, e.Closure, e.KeyFn, e.CompArg} {
		fields = append(fields, canonExpr(sub))
	}
	argNodes := make([]canonNode, len(e.Args))
	for i, a := range e.Args {
		argNodes[i] = canonExpr(a)
	}
	fields = append(fields, cList(argNodes...))

	initNodes := make([]canonNode, len(e.Inits))
	for i, in := range e.Inits {
		initNodes[i] = cList(cText(in.Name), canonType(in.Type), canonExpr(in.Value), cBool(in.Mutable))
	}
	fields = append(fields, cList(initNodes...))

	fieldNodes := make([]canonNode, len(e.Fields))
	for i, f := range e.Fields {
		fieldNodes[i] = cList(cText(f.Name), canonExpr(f.Value))
	}
	fields = append(fields, cList(fieldNodes...))

	armNodes := make([]canonNode, len(e.Arms))
	for i, arm := range e.Arms {
		armNodes[i] = cList(canonPattern(arm.Pattern), canonExpr(arm.Guard), canonExpr(arm.Body))
	}
	fields = append(fields, cList(armNodes...))

	stmtNodes := make([]canonNode, len(e.Stmts))
	for i, st := range e.Stmts {
		stmtNodes[i] = canonStmt(st)
	}
	fields = append(fields, cList(stmtNodes...))

	brNodes := make([]canonNode, len(e.Branches))
	for i, br := range e.Branches {
		brNodes[i] = cList(cText(br.Name), canonExpr(br.Expr))
	}
	fields = append(fields, cList(brNodes...))

	saNodes := make([]canonNode, len(e.SelectArms))
	for i, sa := range e.SelectArms {
		saNodes[i] = cList(cText(sa.Name), canonExpr(sa.Source), cText(sa.BindVar), canonExpr(sa.Guard), canonExpr(sa.Body))
	}
	fields = append(fields, cList(saNodes...))

	capNodes := make([]canonNode, len(e.Captures))
	for i, cb := range e.Captures {
		capNodes[i] = cList(cText(cb.Name), canonType(cb.Type), canonExpr(cb.Value))
	}
	fields = append(fields, cList(capNodes...))

	return cList(fields...)
}

func canonStmt(st *Stmt) canonNode {
	if st == nil {
		return cText("nil")
	}
	thNodes := make([]canonNode, len(st.Then))
	for i, s := range st.Then {
		thNodes[i] = canonStmt(s)
	}
	elNodes := make([]canonNode, len(st.Else))
	for i, s := range st.Else {
		elNodes[i] = canonStmt(s)
	}
	bNodes := make([]canonNode, len(st.Body))
	for i, s := range st.Body {
		bNodes[i] = canonStmt(s)
	}
	return cList(
		cText(string(st.Kind)), cText(st.Name), canonType(st.Type),
		canonExpr(st.Value), canonExpr(st.Expr), canonExpr(st.Cond),
		cList(thNodes...), cList(elNodes...), cList(bNodes...),
		cText(st.Label), cUint(st.MaxIters), cBool(st.Mutable), cText(st.Compensator),
	)
}

func canonPattern(p *Pattern) canonNode {
	if p == nil {
		return cText("nil")
	}
	sub := make([]canonNode, len(p.Sub))
	for i, s := range p.Sub {
		sub[i] = canonPattern(s)
	}
	fs := make([]canonNode, len(p.Fields))
	for i, f := range p.Fields {
		fs[i] = cList(cText(f.Name), canonPattern(f.Pattern))
	}
	return cList(
		cText(string(p.Kind)), cText(p.Name), cText(p.TypeName),
		canonExpr(p.Const), canonExpr(p.Low), canonExpr(p.High),
		cText(string(p.JsonState)), cList(sub...), cList(fs...),
	)
}

// FormatTypeDigest returns the standalone canonical digest of a Type under fari/app/types/1.
func FormatTypeDigest(t *Type) string {
	if t == nil {
		return ""
	}
	return fmt.Sprintf("sha256:%s", hashCanon(DomainTypes, canonType(t)))
}
