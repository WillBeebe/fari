package eval

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// ActorEvent records one observable deterministic P3 actor, mailbox, or supervision event.
type ActorEvent struct {
	Seq       uint64 `json:"seq"`
	ClockMS   int64  `json:"clock_ms"`
	Kind      string `json:"kind"` // spawn, send, drop, backpressure, handle, ask, reply, stale_epoch, fail, restart, stop, supervisor_exhausted, cancel_ticket
	ActorID   string `json:"actor_id,omitempty"`
	ActorName string `json:"actor_name,omitempty"`
	Epoch     uint64 `json:"epoch,omitempty"`
	FromID    string `json:"from_id,omitempty"`
	TicketID  string `json:"ticket_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// MailboxMessage represents one bounded, sender-ordered message in an actor's mailbox.
type MailboxMessage struct {
	ID            string `json:"id"`
	FromActorID   string `json:"from_actor_id"`
	TargetActorID string `json:"target_actor_id"`
	TargetEpoch   uint64 `json:"target_epoch"`
	MessageName   string `json:"message_name"`
	Payload       Value  `json:"payload"`
	EnqueuedAtMS  int64  `json:"enqueued_at_ms"`
	SenderSeq     uint64 `json:"sender_seq"`
	ReplyTicketID string `json:"reply_ticket_id,omitempty"`
	IsAsk         bool   `json:"is_ask,omitempty"`
}

// ActorTicket tracks a pending ask/effect ticket owned by an actor or caller.
type ActorTicket struct {
	TicketID    string       `json:"ticket_id"`
	ActorID     string       `json:"actor_id"`
	ActorEpoch  uint64       `json:"actor_epoch"`
	Status      TicketStatus `json:"status"`
	Reply       *Value       `json:"reply,omitempty"`
	CancelCause string       `json:"cancel_cause,omitempty"`
}

// ActorInstance holds the live bounded state of one spawned actor.
type ActorInstance struct {
	ID             string
	Name           string
	Decl           *ir.ActorDecl
	State          Value
	Epoch          uint64
	Alive          bool
	Mailbox        []MailboxMessage
	SenderLastSeq  map[string]uint64
	Budget         Limits
	InitialBudget  Limits
	Usage          Usage
	Capabilities   map[string]bool
	SupervisorName string
	ChildName      string
}

// ChannelInstance holds a bounded FIFO channel for P3 Send/Select.
type ChannelInstance struct {
	ID     string
	Cap    uint64
	Queue  []Value
	Closed bool
}

// SupervisorInstance manages a bounded supervision tree over declared child actors.
type SupervisorInstance struct {
	Spec           *ir.SupervisorSpec
	RestartTimesMS []int64
	ChildOrder     []string
	ChildActors    map[string]string // childName -> current actorID
	Exhausted      bool
	TerminalReason string
}

// SupervisionAction summarizes the deterministic result of handling a child actor failure.
type SupervisionAction struct {
	Supervisor       string   `json:"supervisor"`
	Strategy         string   `json:"strategy"`
	FailedChild      string   `json:"failed_child"`
	Restarted        []string `json:"restarted,omitempty"`
	Stopped          []string `json:"stopped,omitempty"`
	CancelledTickets []string `json:"cancelled_tickets,omitempty"`
	Exhausted        bool     `json:"exhausted,omitempty"`
	OnExhausted      string   `json:"on_exhausted,omitempty"`
}

// ActorStepResult captures the outcome of processing one mailbox message on an actor.
type ActorStepResult struct {
	ActorID   string `json:"actor_id"`
	Epoch     uint64 `json:"epoch"`
	Processed bool   `json:"processed"`
	Rejected  bool   `json:"rejected,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Reply     Value  `json:"reply,omitempty"`
	NextState Value  `json:"next_state,omitempty"`
	Usage     Usage  `json:"usage"`
}

// ActorSystemOptions configures a deterministic P3 ActorSystem.
type ActorSystemOptions struct {
	Limits       *Limits
	ClockMS      int64
	Capabilities map[string]bool
	EffectStub   EffectStubFunc
	ReplayMode   bool
}

// ActorSystem runs bounded P3 actors, supervision trees, mailboxes, channels, and
// epoch-pinned tickets deterministically under a virtual clock.
type ActorSystem struct {
	prog          *ir.Program
	limits        Limits
	clockMS       int64
	capabilities  map[string]bool
	effectStub    EffectStubFunc
	replayMode    bool
	actors        map[string]*ActorInstance
	actorOrder    []string
	supervisors   map[string]*SupervisorInstance
	channels      map[string]*ChannelInstance
	tickets       map[string]*ActorTicket
	nextActorSeq  uint64
	nextMsgSeq    uint64
	nextTicketSeq uint64
	nextEventSeq  uint64
	events        []ActorEvent
	senderSeqs    map[string]uint64 // sender->target monotonic per-sender counter
}

// NewActorSystem verifies prog and constructs a deterministic bounded ActorSystem.
func NewActorSystem(prog *ir.Program, opts *ActorSystemOptions) (*ActorSystem, error) {
	if prog == nil {
		return nil, newErr(ErrInvalidProgram, ir.Span{}, "program is nil")
	}
	vr, diags := ir.Verify(prog)
	if diags.HasErrors() || !vr.Valid {
		return nil, &EvalError{
			Code:    ErrInvalidProgram,
			Message: fmt.Sprintf("program %q failed IR verification: %s", prog.Module, diags.Error()),
			Diags:   diags,
		}
	}
	lim := LimitsFromProfile(prog.Profile, nil)
	var clockMS int64
	var caps map[string]bool
	var stub EffectStubFunc
	var replayMode bool
	if opts != nil {
		if opts.Limits != nil {
			lim = MergeLimits(lim, opts.Limits)
		}
		clockMS = opts.ClockMS
		if len(opts.Capabilities) > 0 {
			caps = make(map[string]bool, len(opts.Capabilities))
			for k, v := range opts.Capabilities {
				caps[k] = v
			}
		}
		stub = opts.EffectStub
		replayMode = opts.ReplayMode
	}
	return &ActorSystem{
		prog:         prog,
		limits:       lim,
		clockMS:      clockMS,
		capabilities: caps,
		effectStub:   stub,
		replayMode:   replayMode,
		actors:       make(map[string]*ActorInstance),
		supervisors:  make(map[string]*SupervisorInstance),
		channels:     make(map[string]*ChannelInstance),
		tickets:      make(map[string]*ActorTicket),
		senderSeqs:   make(map[string]uint64),
	}, nil
}

// ClockMS returns the system's current virtual clock in milliseconds.
func (as *ActorSystem) ClockMS() int64 { return as.clockMS }

// AdvanceClock advances the virtual clock monotonically by deltaMS.
func (as *ActorSystem) AdvanceClock(deltaMS int64) {
	if deltaMS > 0 {
		as.clockMS += deltaMS
	}
}

// Events returns a copy of all observable actor/supervision events recorded in order.
func (as *ActorSystem) Events() []ActorEvent {
	out := make([]ActorEvent, len(as.events))
	copy(out, as.events)
	return out
}

func (as *ActorSystem) logEvent(ev ActorEvent) {
	as.nextEventSeq++
	ev.Seq = as.nextEventSeq
	ev.ClockMS = as.clockMS
	as.events = append(as.events, ev)
}

func (as *ActorSystem) aliveActorCount() int {
	n := 0
	for _, a := range as.actors {
		if a.Alive {
			n++
		}
	}
	return n
}

// Actor looks up a live or stopped actor instance by ID.
func (as *ActorSystem) Actor(id string) (*ActorInstance, bool) {
	a, ok := as.actors[id]
	return a, ok
}

// Supervisor looks up a running supervisor instance by name.
func (as *ActorSystem) Supervisor(name string) (*SupervisorInstance, bool) {
	s, ok := as.supervisors[name]
	return s, ok
}

// SupervisorChildRef returns an up-to-date ActorRef (with current epoch) for a supervised child.
func (as *ActorSystem) SupervisorChildRef(supName, childName string) (Value, error) {
	sup, ok := as.supervisors[supName]
	if !ok {
		return Value{}, newErr(ErrScope, ir.Span{}, "supervisor %q not found", supName)
	}
	cid, ok := sup.ChildActors[childName]
	if !ok {
		return Value{}, newErr(ErrActorNotFound, ir.Span{}, "child %q not found in supervisor %q", childName, supName)
	}
	inst, ok := as.actors[cid]
	if !ok {
		return Value{}, newErr(ErrActorNotFound, ir.Span{}, "actor %q not found", cid)
	}
	return ActorRefVal(inst.ID, inst.Name, inst.Epoch), nil
}

// CreateChannel creates a bounded FIFO channel for Send/Select.
func (as *ActorSystem) CreateChannel(id string, cap uint64) Value {
	if cap == 0 {
		cap = 16
	}
	as.channels[id] = &ChannelInstance{ID: id, Cap: cap}
	return ChannelVal(id, cap)
}

// SendChannel enqueues v onto a bounded channel, failing with ErrActorBackpressure when full.
func (as *ActorSystem) SendChannel(chID string, v Value) error {
	ch, ok := as.channels[chID]
	if !ok {
		return newErr(ErrScope, ir.Span{}, "channel %q not found", chID)
	}
	if ch.Closed {
		return newErr(ErrCancelled, ir.Span{}, "channel %q is closed", chID)
	}
	if uint64(len(ch.Queue)) >= ch.Cap {
		return newErr(ErrActorBackpressure, ir.Span{}, "channel %q capacity %d exhausted", chID, ch.Cap)
	}
	ch.Queue = append(ch.Queue, v.Clone())
	return nil
}

// RecvChannel dequeues the front element of a channel if non-empty.
func (as *ActorSystem) RecvChannel(chID string) (Value, bool) {
	ch, ok := as.channels[chID]
	if !ok || len(ch.Queue) == 0 {
		return Value{}, false
	}
	v := ch.Queue[0]
	ch.Queue = ch.Queue[1:]
	return v, true
}

// Spawn creates a bounded actor instance for actorName, enforcing MaxActors and initial state validation.
func (as *ActorSystem) Spawn(actorName string, initOverride *Value, budgetOverride *ir.BudgetSpec) (Value, error) {
	decl := as.prog.LookupActor(actorName)
	if decl == nil {
		return Value{}, newErr(ErrActorNotFound, ir.Span{}, "actor %q not declared", actorName)
	}
	if as.limits.MaxActors > 0 && as.aliveActorCount() >= as.limits.MaxActors {
		return Value{}, newErr(ErrActorLimitExceeded, decl.Span, "active actor count reached MaxActors limit %d", as.limits.MaxActors)
	}

	actorLim := LimitsFromProfile(as.prog.Profile, &decl.Budget)
	if budgetOverride != nil {
		bLim := LimitsFromProfile(as.prog.Profile, budgetOverride)
		actorLim = MergeLimits(actorLim, &bLim)
	}
	actorLim = MergeLimits(as.limits, &actorLim)

	initState, err := as.computeActorInitState(decl, initOverride, actorLim)
	if err != nil {
		return Value{}, err
	}

	as.nextActorSeq++
	id := fmt.Sprintf("actor-%s-%d", decl.Name, as.nextActorSeq)
	capsCopy := make(map[string]bool, len(as.capabilities))
	for k, v := range as.capabilities {
		capsCopy[k] = v
	}
	inst := &ActorInstance{
		ID:            id,
		Name:          decl.Name,
		Decl:          decl,
		State:         initState,
		Epoch:         1,
		Alive:         true,
		SenderLastSeq: make(map[string]uint64),
		Budget:        actorLim,
		InitialBudget: actorLim,
		Capabilities:  capsCopy,
	}
	as.actors[id] = inst
	as.actorOrder = append(as.actorOrder, id)
	as.logEvent(ActorEvent{Kind: "spawn", ActorID: id, ActorName: decl.Name, Epoch: inst.Epoch})
	return ActorRefVal(id, decl.Name, inst.Epoch), nil
}

func (as *ActorSystem) computeActorInitState(decl *ir.ActorDecl, initOverride *Value, lim Limits) (Value, error) {
	var st Value
	if initOverride != nil {
		st = initOverride.Clone()
	} else if decl.InitExpr != nil {
		sess := newEvalSession(as.prog, lim, &EvalOptions{
			Limits:       &lim,
			ClockMS:      as.clockMS,
			Capabilities: as.capabilities,
			EffectStub:   as.effectStub,
			ActorSystem:  as,
			ReplayMode:   as.replayMode,
		})
		v, err := sess.evalExpr(newEnvFrame(nil), decl.InitExpr)
		if err != nil {
			return Value{}, err
		}
		st = v
	} else {
		st = UnitVal()
	}
	if decl.StateType != nil {
		nv, err := ValidateValue(as.prog, decl.StateType, st, "actor."+decl.Name+".init", decl.Span)
		if err != nil {
			return Value{}, err
		}
		st = nv
	}
	return st, nil
}

// StartSupervisor instantiates a SupervisorSpec and spawns all declared children in order
// with their declared BudgetShare and non-escalating capabilities.
func (as *ActorSystem) StartSupervisor(supName string) (*SupervisorInstance, error) {
	var spec *ir.SupervisorSpec
	for i := range as.prog.Supervisors {
		if as.prog.Supervisors[i].Name == supName {
			spec = &as.prog.Supervisors[i]
			break
		}
	}
	if spec == nil {
		return nil, newErr(ErrScope, ir.Span{}, "supervisor %q not declared", supName)
	}
	sup := &SupervisorInstance{
		Spec:        spec,
		ChildOrder:  make([]string, 0, len(spec.Children)),
		ChildActors: make(map[string]string, len(spec.Children)),
	}
	for _, ch := range spec.Children {
		b := ch.BudgetShare
		ref, err := as.Spawn(ch.Actor, nil, &b)
		if err != nil {
			// Clean up any already-spawned children so zero orphans remain.
			for _, spawnedID := range sup.ChildActors {
				as.stopActor(spawnedID, "supervisor_init_failed")
			}
			return nil, err
		}
		inst := as.actors[ref.ActorID]
		inst.SupervisorName = spec.Name
		inst.ChildName = ch.Name
		sup.ChildOrder = append(sup.ChildOrder, ch.Name)
		sup.ChildActors[ch.Name] = ref.ActorID
	}
	as.supervisors[spec.Name] = sup
	return sup, nil
}

// Send delivers a typed message to targetRef, enforcing epoch pinning, mailbox limit,
// backpressure policy, and per-sender FIFO ordering.
func (as *ActorSystem) Send(senderID string, targetRef Value, messageName string, payload Value) error {
	inst, ok := as.actors[targetRef.ActorID]
	if !ok {
		return newErr(ErrActorNotFound, ir.Span{}, "actor %q not found", targetRef.ActorID)
	}
	if !inst.Alive {
		return newErr(ErrCancelled, inst.Decl.Span, "actor %q is stopped", inst.ID)
	}
	if inst.Decl.RestartEpochPin && targetRef.Epoch != 0 && targetRef.Epoch != inst.Epoch {
		as.logEvent(ActorEvent{
			Kind: "stale_epoch", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch,
			FromID: senderID, Reason: fmt.Sprintf("ref epoch %d != actor epoch %d", targetRef.Epoch, inst.Epoch),
		})
		return newErr(ErrStaleEpoch, inst.Decl.Span, "stale ActorRef epoch %d for %s (current epoch %d)", targetRef.Epoch, inst.ID, inst.Epoch)
	}
	if inst.Decl.MessageType != nil {
		nv, err := ValidateValue(as.prog, inst.Decl.MessageType, payload, "send."+inst.Name, inst.Decl.Span)
		if err != nil {
			return err
		}
		payload = nv
	}
	if inst.Budget.MaxAllocBytes > 0 && payload.ApproxBytes() > inst.Budget.MaxAllocBytes {
		return newErr(ErrMemoryExceeded, inst.Decl.Span, "message payload size %d bytes exceeds actor %q MaxAllocBytes %d", payload.ApproxBytes(), inst.ID, inst.Budget.MaxAllocBytes)
	}
	if uint64(len(inst.Mailbox)) >= inst.Decl.MailboxLimit {
		bp := inst.Decl.Backpressure
		if bp == "" {
			bp = ir.BackpressureReject
		}
		switch bp {
		case ir.BackpressureDropNewest:
			as.logEvent(ActorEvent{
				Kind: "drop", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch,
				FromID: senderID, Reason: "mailbox_full_drop_newest",
			})
			return nil
		default:
			as.logEvent(ActorEvent{
				Kind: "backpressure", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch,
				FromID: senderID, Reason: string(bp),
			})
			return newErr(ErrActorBackpressure, inst.Decl.Span, "actor %q mailbox full (%d/%d, policy=%s)", inst.ID, len(inst.Mailbox), inst.Decl.MailboxLimit, bp)
		}
	}

	key := senderID + "->" + inst.ID
	as.senderSeqs[key]++
	as.nextMsgSeq++
	msg := MailboxMessage{
		ID:            fmt.Sprintf("msg-%d", as.nextMsgSeq),
		FromActorID:   senderID,
		TargetActorID: inst.ID,
		TargetEpoch:   inst.Epoch,
		MessageName:   messageName,
		Payload:       payload.Clone(),
		EnqueuedAtMS:  as.clockMS,
		SenderSeq:     as.senderSeqs[key],
	}
	inst.Mailbox = append(inst.Mailbox, msg)
	as.logEvent(ActorEvent{
		Kind: "send", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch,
		FromID: senderID, Detail: msg.ID,
	})
	return nil
}

// Ask sends a request to targetRef with a tracked epoch-pinned ticket, processes the message
// deterministically, and returns the typed reply (or triggers supervision on abnormal failure).
func (as *ActorSystem) Ask(senderID string, targetRef Value, messageName string, payload Value, timeoutMS uint64) (Value, error) {
	inst, ok := as.actors[targetRef.ActorID]
	if !ok {
		return Value{}, newErr(ErrActorNotFound, ir.Span{}, "actor %q not found", targetRef.ActorID)
	}
	if !inst.Alive {
		return Value{}, newErr(ErrCancelled, inst.Decl.Span, "actor %q is stopped", inst.ID)
	}
	if inst.Decl.RestartEpochPin && targetRef.Epoch != 0 && targetRef.Epoch != inst.Epoch {
		as.logEvent(ActorEvent{
			Kind: "stale_epoch", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch,
			FromID: senderID, Reason: fmt.Sprintf("ask ref epoch %d != actor epoch %d", targetRef.Epoch, inst.Epoch),
		})
		return Value{}, newErr(ErrStaleEpoch, inst.Decl.Span, "stale ActorRef epoch %d for ask on %s (current %d)", targetRef.Epoch, inst.ID, inst.Epoch)
	}
	prevLen := len(inst.Mailbox)
	if err := as.Send(senderID, targetRef, messageName, payload); err != nil {
		return Value{}, err
	}
	// If BackpressureDropNewest dropped the message silently, mailbox did not grow.
	if len(inst.Mailbox) == prevLen {
		return Value{}, newErr(ErrActorBackpressure, inst.Decl.Span, "ask dropped by mailbox backpressure on %s", inst.ID)
	}

	as.nextTicketSeq++
	tktID := fmt.Sprintf("atkt-%d-%d", inst.Epoch, as.nextTicketSeq)
	tkt := &ActorTicket{
		TicketID:   tktID,
		ActorID:    inst.ID,
		ActorEpoch: inst.Epoch,
		Status:     TicketPendingIntent,
	}
	as.tickets[tktID] = tkt
	last := &inst.Mailbox[len(inst.Mailbox)-1]
	last.ReplyTicketID = tktID
	last.IsAsk = true
	as.logEvent(ActorEvent{Kind: "ask", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch, FromID: senderID, TicketID: tktID})

	// Process queued messages up through this ask deterministically.
	for len(inst.Mailbox) > 0 {
		stepRes, err := as.ProcessNext(inst.ID)
		if err != nil {
			tkt.Status = TicketCancelled
			tkt.CancelCause = err.Error()
			return Value{}, err
		}
		if tkt.Status == TicketSettled && tkt.Reply != nil {
			return tkt.Reply.Clone(), nil
		}
		if tkt.Status == TicketCancelled {
			return Value{}, newErr(ErrCancelledTicket, inst.Decl.Span, "ask ticket %s cancelled: %s", tktID, tkt.CancelCause)
		}
		_ = stepRes
	}
	return Value{}, newErr(ErrCancelledTicket, inst.Decl.Span, "ask ticket %s did not settle", tktID)
}

// ProcessNext pops and executes the next message from actorID's mailbox in strict FIFO order.
func (as *ActorSystem) ProcessNext(actorID string) (ActorStepResult, error) {
	inst, ok := as.actors[actorID]
	if !ok {
		return ActorStepResult{}, newErr(ErrActorNotFound, ir.Span{}, "actor %q not found", actorID)
	}
	if !inst.Alive {
		return ActorStepResult{ActorID: actorID, Epoch: inst.Epoch, Rejected: true, Reason: "actor_stopped"}, nil
	}
	if len(inst.Mailbox) == 0 {
		return ActorStepResult{ActorID: actorID, Epoch: inst.Epoch, Processed: false}, nil
	}

	msg := inst.Mailbox[0]
	inst.Mailbox = inst.Mailbox[1:]

	// Epoch pinning check: reject stale messages from prior restart epochs!
	if msg.TargetEpoch != 0 && msg.TargetEpoch != inst.Epoch {
		as.logEvent(ActorEvent{
			Kind: "stale_epoch", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch,
			FromID: msg.FromActorID, TicketID: msg.ReplyTicketID, Reason: fmt.Sprintf("msg epoch %d != %d", msg.TargetEpoch, inst.Epoch),
		})
		if msg.ReplyTicketID != "" {
			if tkt, ok := as.tickets[msg.ReplyTicketID]; ok && isActiveTicketStatus(tkt.Status) {
				tkt.Status = TicketCancelled
				tkt.CancelCause = "stale_epoch"
			}
		}
		return ActorStepResult{ActorID: inst.ID, Epoch: inst.Epoch, Rejected: true, Reason: "stale_epoch"}, nil
	}
	// Per-sender order monotonicity check.
	if inst.Decl.PerSenderOrder && msg.FromActorID != "" {
		if prev, has := inst.SenderLastSeq[msg.FromActorID]; has && msg.SenderSeq <= prev {
			return ActorStepResult{ActorID: inst.ID, Epoch: inst.Epoch, Rejected: true, Reason: "out_of_order_sender"}, nil
		}
		inst.SenderLastSeq[msg.FromActorID] = msg.SenderSeq
	}

	handler := selectActorHandler(inst.Decl, msg)
	if handler == nil || handler.Body == nil {
		return ActorStepResult{ActorID: inst.ID, Epoch: inst.Epoch, Processed: true, NextState: inst.State.Clone()}, nil
	}

	// Enforce remaining per-actor step budget across turns (no unbounded loop / no leaked budget).
	remLim := inst.Budget
	if remLim.MaxSteps > 0 {
		if inst.Usage.Steps >= remLim.MaxSteps {
			err := newErr(ErrBudgetExceeded, inst.Decl.Span, "actor %q exhausted step budget %d", inst.ID, remLim.MaxSteps)
			_, _ = as.FailActor(inst.ID, true, err.Error())
			return ActorStepResult{}, err
		}
		remLim.MaxSteps -= inst.Usage.Steps
	}

	sess := newEvalSession(as.prog, remLim, &EvalOptions{
		Limits:       &remLim,
		ClockMS:      as.clockMS,
		Capabilities: inst.Capabilities,
		EffectStub:   as.effectStub,
		ActorSystem:  as,
		ReplayMode:   as.replayMode,
	})
	sess.epoch = inst.Epoch

	hEnv := newEnvFrame(nil)
	if inst.Decl.StateType != nil && handler.ParamName != "state" {
		hEnv.define("state", inst.State.Clone(), inst.Decl.StateType, false, inst.Decl.Span)
	}
	if handler.ParamName != "" {
		hEnv.define(handler.ParamName, msg.Payload.Clone(), handler.ParamType, false, handler.Span)
	}

	sess.pushCompScope()
	out, err := sess.evalExpr(hEnv, handler.Body)
	if err != nil {
		if sig, ok := err.(*ctrlSignal); ok && sig.kind == ctrlReturn {
			sess.popCompScope(false, "")
			out = sig.val
			err = nil
		} else {
			sess.popCompScope(true, err.Error())
			inst.Usage.Add(sess.budget.usage)
			if msg.ReplyTicketID != "" {
				if tkt, ok := as.tickets[msg.ReplyTicketID]; ok {
					tkt.Status = TicketCancelled
					tkt.CancelCause = err.Error()
				}
			}
			_, _ = as.FailActor(inst.ID, true, err.Error())
			return ActorStepResult{ActorID: inst.ID, Epoch: inst.Epoch, Usage: sess.budget.usage}, err
		}
	} else {
		sess.popCompScope(false, "")
	}

	inst.Usage.Add(sess.budget.usage)
	nextState, replyVal, failErr := as.extractActorHandlerOutput(inst, out)
	if failErr != nil {
		if msg.ReplyTicketID != "" {
			if tkt, ok := as.tickets[msg.ReplyTicketID]; ok {
				tkt.Status = TicketCancelled
				tkt.CancelCause = failErr.Error()
			}
		}
		_, _ = as.FailActor(inst.ID, true, failErr.Error())
		return ActorStepResult{ActorID: inst.ID, Epoch: inst.Epoch, Usage: sess.budget.usage}, failErr
	}

	inst.State = nextState
	as.logEvent(ActorEvent{Kind: "handle", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch, FromID: msg.FromActorID, Detail: handler.Name})

	if msg.ReplyTicketID != "" {
		if tkt, ok := as.tickets[msg.ReplyTicketID]; ok {
			if tkt.ActorEpoch != inst.Epoch {
				tkt.Status = TicketCancelled
				tkt.CancelCause = "stale_epoch"
			} else if tkt.Status != TicketCancelled {
				cp := replyVal.Clone()
				tkt.Status = TicketSettled
				tkt.Reply = &cp
				as.logEvent(ActorEvent{Kind: "reply", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch, TicketID: tkt.TicketID})
			}
		}
	}

	return ActorStepResult{
		ActorID:   inst.ID,
		Epoch:     inst.Epoch,
		Processed: true,
		Reply:     replyVal,
		NextState: inst.State.Clone(),
		Usage:     sess.budget.usage,
	}, nil
}

func selectActorHandler(decl *ir.ActorDecl, msg MailboxMessage) *ir.ActorHandler {
	if len(decl.Handlers) == 0 {
		return nil
	}
	if msg.MessageName != "" {
		for i := range decl.Handlers {
			if decl.Handlers[i].MessageName == msg.MessageName || decl.Handlers[i].Name == msg.MessageName {
				return &decl.Handlers[i]
			}
		}
	}
	if msg.Payload.Kind == ValChoice && msg.Payload.Variant != "" {
		for i := range decl.Handlers {
			if decl.Handlers[i].MessageName == msg.Payload.Variant || decl.Handlers[i].Name == msg.Payload.Variant {
				return &decl.Handlers[i]
			}
		}
	}
	return &decl.Handlers[0]
}

func (as *ActorSystem) extractActorHandlerOutput(inst *ActorInstance, out Value) (Value, Value, error) {
	if out.Kind == ValResult {
		if !out.IsOk {
			return inst.State.Clone(), Value{}, newErr(ErrCancelled, inst.Decl.Span, "actor %s returned Err", inst.Name)
		}
		out = *out.Inner
	}
	if out.Kind == ValTuple && len(out.Elems) == 2 && inst.Decl.StateType != nil && resolveNamed(as.prog, inst.Decl.StateType).Kind != ir.TypeTuple {
		st, err := ValidateValue(as.prog, inst.Decl.StateType, out.Elems[0], "actor.state", inst.Decl.Span)
		if err == nil {
			rep := out.Elems[1]
			if inst.Decl.ReplyType != nil {
				rv, rerr := ValidateValue(as.prog, inst.Decl.ReplyType, rep, "actor.reply", inst.Decl.Span)
				if rerr != nil {
					return Value{}, Value{}, rerr
				}
				rep = rv
			}
			return st, rep, nil
		}
	}
	// Try StateType first, then ReplyType.
	if inst.Decl.StateType != nil {
		if st, err := ValidateValue(as.prog, inst.Decl.StateType, out, "actor.state", inst.Decl.Span); err == nil {
			rep := UnitVal()
			if inst.Decl.ReplyType != nil {
				if rv, rerr := ValidateValue(as.prog, inst.Decl.ReplyType, out, "actor.reply", inst.Decl.Span); rerr == nil {
					rep = rv
				}
			}
			return st, rep, nil
		}
	}
	if inst.Decl.ReplyType != nil {
		if rv, err := ValidateValue(as.prog, inst.Decl.ReplyType, out, "actor.reply", inst.Decl.Span); err == nil {
			return inst.State.Clone(), rv, nil
		}
	}
	return inst.State.Clone(), out, nil
}

// FailActor handles an actor failure (abnormal=true) or clean exit (abnormal=false),
// executing OTP supervision strategies (one_for_one, one_for_all, rest_for_one),
// sliding restart windows, epoch increments, and zero-orphan cleanup.
func (as *ActorSystem) FailActor(actorID string, abnormal bool, reason string) (SupervisionAction, error) {
	inst, ok := as.actors[actorID]
	if !ok {
		return SupervisionAction{}, newErr(ErrActorNotFound, ir.Span{}, "actor %q not found", actorID)
	}
	as.logEvent(ActorEvent{Kind: "fail", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch, Reason: reason})

	if inst.SupervisorName == "" {
		cancelled := as.stopActor(inst.ID, reason)
		return SupervisionAction{
			FailedChild:      inst.ID,
			Stopped:          []string{inst.ID},
			CancelledTickets: cancelled,
		}, nil
	}

	sup, ok := as.supervisors[inst.SupervisorName]
	if !ok {
		cancelled := as.stopActor(inst.ID, reason)
		return SupervisionAction{FailedChild: inst.ID, Stopped: []string{inst.ID}, CancelledTickets: cancelled}, nil
	}

	act := SupervisionAction{
		Supervisor:  sup.Spec.Name,
		Strategy:    string(sup.Spec.Strategy),
		FailedChild: inst.ChildName,
	}

	// Find child spec & index.
	childIdx := -1
	var childSpec ir.SupervisedChildSpec
	for i, ch := range sup.Spec.Children {
		if ch.Name == inst.ChildName {
			childIdx = i
			childSpec = ch
			break
		}
	}
	if childIdx < 0 {
		act.CancelledTickets = as.stopActor(inst.ID, reason)
		act.Stopped = []string{inst.ChildName}
		return act, nil
	}

	shouldRestart := func(rp ir.RestartPolicy) bool {
		switch rp {
		case ir.RestartPermanent:
			return true
		case ir.RestartTransient:
			return abnormal
		case ir.RestartTemporary:
			return false
		default:
			return false
		}
	}

	if !shouldRestart(childSpec.Restart) {
		act.CancelledTickets = as.stopActor(inst.ID, "temporary_no_restart:"+reason)
		act.Stopped = []string{childSpec.Name}
		return act, nil
	}

	// Check sliding restart window [clockMS - WindowMS, clockMS].
	winStart := as.clockMS - int64(sup.Spec.WindowMS)
	pruned := sup.RestartTimesMS[:0]
	for _, ts := range sup.RestartTimesMS {
		if ts >= winStart {
			pruned = append(pruned, ts)
		}
	}
	sup.RestartTimesMS = pruned

	if uint64(len(sup.RestartTimesMS)) >= sup.Spec.MaxRestarts {
		// Supervision restart window exhausted -> enforce OnExhausted & stop ALL children cleanly (zero orphans!).
		sup.Exhausted = true
		onEx := sup.Spec.OnExhausted
		if onEx == "" {
			onEx = "fail"
		}
		sup.TerminalReason = fmt.Sprintf("supervisor %s exhausted %d restarts in %dms (%s)", sup.Spec.Name, sup.Spec.MaxRestarts, sup.Spec.WindowMS, onEx)
		act.Exhausted = true
		act.OnExhausted = onEx
		for _, chName := range sup.ChildOrder {
			if cid, ok := sup.ChildActors[chName]; ok {
				act.CancelledTickets = append(act.CancelledTickets, as.stopActor(cid, "supervisor_exhausted")...)
				act.Stopped = append(act.Stopped, chName)
			}
		}
		as.logEvent(ActorEvent{Kind: "supervisor_exhausted", ActorName: sup.Spec.Name, Reason: sup.TerminalReason})
		return act, newErr(ErrSupervisorExhausted, sup.Spec.Span, "%s", sup.TerminalReason)
	}

	sup.RestartTimesMS = append(sup.RestartTimesMS, as.clockMS)

	// Determine affected child indices per OTP strategy.
	var affected []int
	switch sup.Spec.Strategy {
	case ir.SuperviseOneForOne:
		affected = []int{childIdx}
	case ir.SuperviseOneForAll:
		for i := range sup.Spec.Children {
			affected = append(affected, i)
		}
	case ir.SuperviseRestForOne:
		for i := childIdx; i < len(sup.Spec.Children); i++ {
			affected = append(affected, i)
		}
	}

	// Stop affected children in reverse order, cancelling all in-flight tickets cleanly.
	for i := len(affected) - 1; i >= 0; i-- {
		ch := sup.Spec.Children[affected[i]]
		if cid, ok := sup.ChildActors[ch.Name]; ok {
			act.CancelledTickets = append(act.CancelledTickets, as.stopActor(cid, "supervision_restart:"+reason)...)
		}
	}

	// Restart eligible children in declaration order, incrementing epoch and preserving original authority & budget share.
	for _, idx := range affected {
		ch := sup.Spec.Children[idx]
		if idx != childIdx && ch.Restart == ir.RestartTemporary {
			act.Stopped = append(act.Stopped, ch.Name)
			continue
		}
		cid := sup.ChildActors[ch.Name]
		oldInst := as.actors[cid]
		newEpoch := oldInst.Epoch
		if sup.Spec.EpochIncrementOnRestart {
			newEpoch++
		}
		freshState, err := as.computeActorInitState(oldInst.Decl, nil, oldInst.InitialBudget)
		if err != nil {
			return act, err
		}
		// Never grant new authority on restart: retain original Capabilities and InitialBudget.
		oldInst.State = freshState
		oldInst.Epoch = newEpoch
		oldInst.Alive = true
		oldInst.Mailbox = nil
		oldInst.SenderLastSeq = make(map[string]uint64)
		oldInst.Budget = oldInst.InitialBudget
		oldInst.Usage = Usage{}
		act.Restarted = append(act.Restarted, ch.Name)
		as.logEvent(ActorEvent{Kind: "restart", ActorID: oldInst.ID, ActorName: oldInst.Name, Epoch: oldInst.Epoch, Reason: reason})
	}
	return act, nil
}

func (as *ActorSystem) stopActor(actorID, reason string) []string {
	inst, ok := as.actors[actorID]
	if !ok {
		return nil
	}
	inst.Alive = false
	var cancelled []string
	// Cancel any queued ask tickets in mailbox.
	for _, m := range inst.Mailbox {
		if m.ReplyTicketID != "" {
			if tkt, ok := as.tickets[m.ReplyTicketID]; ok && isActiveTicketStatus(tkt.Status) {
				tkt.Status = TicketCancelled
				tkt.CancelCause = reason
				cancelled = append(cancelled, tkt.TicketID)
			}
		}
	}
	inst.Mailbox = nil
	// Cancel any active tickets bound to this actor.
	for _, tkt := range as.tickets {
		if tkt.ActorID == actorID && isActiveTicketStatus(tkt.Status) {
			tkt.Status = TicketCancelled
			tkt.CancelCause = reason
			cancelled = append(cancelled, tkt.TicketID)
			as.logEvent(ActorEvent{Kind: "cancel_ticket", ActorID: actorID, Epoch: tkt.ActorEpoch, TicketID: tkt.TicketID, Reason: reason})
		}
	}
	sort.Strings(cancelled)
	as.logEvent(ActorEvent{Kind: "stop", ActorID: inst.ID, ActorName: inst.Name, Epoch: inst.Epoch, Reason: reason})
	return cancelled
}

// CancelTicket explicitly cancels a tracked actor ticket so late replies are rejected.
func (as *ActorSystem) CancelTicket(ticketID, reason string) error {
	tkt, ok := as.tickets[ticketID]
	if !ok {
		return newErr(ErrTicketNotFound, ir.Span{}, "actor ticket %q not found", ticketID)
	}
	if tkt.Status == TicketSettled {
		return newErr(ErrDuplicateTicket, ir.Span{}, "actor ticket %q already settled", ticketID)
	}
	tkt.Status = TicketCancelled
	tkt.CancelCause = reason
	as.logEvent(ActorEvent{Kind: "cancel_ticket", ActorID: tkt.ActorID, Epoch: tkt.ActorEpoch, TicketID: ticketID, Reason: reason})
	return nil
}

// OrphanCheck verifies the P3 invariant: zero orphaned alive children under exhausted
// supervisors and zero active tickets referencing stopped actors or stale epochs.
func (as *ActorSystem) OrphanCheck() (orphanActors []string, orphanTickets []string) {
	for _, sup := range as.supervisors {
		if sup.Exhausted {
			for _, cid := range sup.ChildActors {
				if a, ok := as.actors[cid]; ok && a.Alive {
					orphanActors = append(orphanActors, cid)
				}
			}
		}
	}
	for id, tkt := range as.tickets {
		if !isActiveTicketStatus(tkt.Status) {
			continue
		}
		a, ok := as.actors[tkt.ActorID]
		if !ok || !a.Alive || a.Epoch != tkt.ActorEpoch {
			orphanTickets = append(orphanTickets, id)
		}
	}
	sort.Strings(orphanActors)
	sort.Strings(orphanTickets)
	return orphanActors, orphanTickets
}
