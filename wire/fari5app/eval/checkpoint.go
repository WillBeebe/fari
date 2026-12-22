package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// CheckpointSchemaVersion identifies the serialized checkpoint format.
const CheckpointSchemaVersion = "fari.checkpoint/1"

// ReplyKind classifies a state-machine transition reply per the P2 contract.
type ReplyKind string

const (
	ReplyNone        ReplyKind = ""
	ReplyProvisional ReplyKind = "provisional"
	ReplyTerminal    ReplyKind = "terminal"
	ReplyAbstained   ReplyKind = "abstained"
	ReplyCancelled   ReplyKind = "cancelled"
	ReplyFailed      ReplyKind = "failed"
)

// Reply is the observable reply emitted by a state-machine transition.
type Reply struct {
	Kind   ReplyKind `json:"kind"`
	Value  Value     `json:"value,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

// TicketStatus tracks the exact lifecycle of an authorized effect request across
// crash/restart, uncertain delivery, cancellation, and settlement.
type TicketStatus string

const (
	TicketPendingIntent         TicketStatus = "pending_intent"
	TicketDispatched            TicketStatus = "dispatched"
	TicketUncertain             TicketStatus = "uncertain"
	TicketHeldForReconciliation TicketStatus = "held_for_reconciliation"
	TicketSettled               TicketStatus = "settled"
	TicketCancelled             TicketStatus = "cancelled"
	TicketRefused               TicketStatus = "refused"
)

// EffectRequest is an ordered host-authorized work request produced by a transition.
type EffectRequest struct {
	TicketID       string               `json:"ticket_id"`
	OperationID    string               `json:"operation_id"`
	Effect         string               `json:"effect"`
	Capability     string               `json:"capability"`
	Request        Value                `json:"request"`
	Epoch          uint64               `json:"epoch"`
	Attempt        uint64               `json:"attempt"`
	Delivery       ir.DeliverySemantics `json:"delivery"`
	Idempotent     bool                 `json:"idempotent,omitempty"`
	DeadlineMS     uint64               `json:"deadline_ms"`
	ContinuationID string               `json:"continuation_id,omitempty"`
	Compensation   bool                 `json:"compensation,omitempty"`
}

// PendingTicket is the durable record of an effect ticket persisted in Checkpoints.
type PendingTicket struct {
	TicketID        string               `json:"ticket_id"`
	OperationID     string               `json:"operation_id"`
	Effect          string               `json:"effect"`
	Capability      string               `json:"capability"`
	Request         Value                `json:"request"`
	Epoch           uint64               `json:"epoch"`
	Attempt         uint64               `json:"attempt"`
	MaxAttempts     uint64               `json:"max_attempts"`
	Delivery        ir.DeliverySemantics `json:"delivery"`
	Idempotent      bool                 `json:"idempotent,omitempty"`
	DeadlineMS      uint64               `json:"deadline_ms"`
	CreatedAtMS     int64                `json:"created_at_ms"`
	Status          TicketStatus         `json:"status"`
	ReservationHeld bool                 `json:"reservation_held"`
	ContinuationID  string               `json:"continuation_id,omitempty"`
	LiveCaptures    []NamedValue         `json:"live_captures,omitempty"`
	Compensation    bool                 `json:"compensation,omitempty"`
	RefusalReason   string               `json:"refusal_reason,omitempty"`
	CancelReason    string               `json:"cancel_reason,omitempty"`
	Result          *Value               `json:"result,omitempty"`
}

// Clone returns a deep copy of pt.
func (pt PendingTicket) Clone() PendingTicket {
	out := pt
	out.Request = pt.Request.Clone()
	if len(pt.LiveCaptures) > 0 {
		out.LiveCaptures = make([]NamedValue, len(pt.LiveCaptures))
		for i, c := range pt.LiveCaptures {
			out.LiveCaptures[i] = NamedValue{Name: c.Name, Value: c.Value.Clone()}
		}
	}
	if pt.Result != nil {
		cp := pt.Result.Clone()
		out.Result = &cp
	}
	return out
}

// EventKind classifies admitted state-machine events.
type EventKind string

const (
	EventInput              EventKind = "input"
	EventEffectResult       EventKind = "effect_result"
	EventPreDispatchRefusal EventKind = "pre_dispatch_refusal"
	EventDispatchConfirmed  EventKind = "dispatch_confirmed"
	EventDeliveryUncertain  EventKind = "delivery_uncertain"
	EventReconcile          EventKind = "reconcile"
	EventCancelTicket       EventKind = "cancel_ticket"
	EventTick               EventKind = "tick"
	EventAdvanceEpoch       EventKind = "advance_epoch"
)

// AdmittedEvent is a typed, explicitly ordered event delivered to Machine.Step or Replay.
type AdmittedEvent struct {
	Seq                uint64    `json:"seq"`
	Kind               EventKind `json:"kind"`
	TimestampMS        int64     `json:"timestamp_ms"`
	Epoch              uint64    `json:"epoch,omitempty"`
	Payload            Value     `json:"payload,omitempty"`
	TicketID           string    `json:"ticket_id,omitempty"`
	OperationID        string    `json:"operation_id,omitempty"`
	Reason             string    `json:"reason,omitempty"`
	ProofOfNonDelivery bool      `json:"proof_of_non_delivery,omitempty"`
	ReconcileOutcome   string    `json:"reconcile_outcome,omitempty"` // "delivered" | "not_delivered" | "unknown"
}

// Clone returns a deep copy of ev.
func (ev AdmittedEvent) Clone() AdmittedEvent {
	out := ev
	out.Payload = ev.Payload.Clone()
	return out
}

// RejectionReason gives a canonical observable reason why an event or effect was rejected.
type RejectionReason string

const (
	RejectDuplicateResult    RejectionReason = "duplicate_result"
	RejectCancelledTicket    RejectionReason = "cancelled_ticket"
	RejectStaleEpoch         RejectionReason = "stale_epoch"
	RejectTicketNotFound     RejectionReason = "ticket_not_found"
	RejectUnauthorized       RejectionReason = "unauthorized"
	RejectPreDispatchRefused RejectionReason = "pre_dispatch_refused"
	RejectDeliveryUncertain  RejectionReason = "delivery_uncertain"
	RejectInvalidEvent       RejectionReason = "invalid_event"
	RejectResultTooLarge     RejectionReason = "result_too_large"
	RejectBudgetExceeded     RejectionReason = "budget_exceeded"
	RejectEvalError          RejectionReason = "eval_error"
)

// Rejection records an observable non-mutating rejection of an admitted event or delivery.
type Rejection struct {
	Code                  ErrCode         `json:"code"`
	Reason                RejectionReason `json:"reason"`
	Message               string          `json:"message"`
	TicketID              string          `json:"ticket_id,omitempty"`
	OperationID           string          `json:"operation_id,omitempty"`
	ExpectedEpoch         uint64          `json:"expected_epoch,omitempty"`
	GotEpoch              uint64          `json:"got_epoch,omitempty"`
	ReservationReleased   bool            `json:"reservation_released,omitempty"`
	HeldForReconciliation bool            `json:"held_for_reconciliation,omitempty"`
	BudgetUsed            Usage           `json:"budget_used"`
}

// Transition is the deterministic outcome of one Machine.Step invocation.
type Transition struct {
	Accepted      bool                 `json:"accepted"`
	EventSeq      uint64               `json:"event_seq"`
	EventKind     EventKind            `json:"event_kind"`
	PrevState     Value                `json:"prev_state"`
	NextState     Value                `json:"next_state"`
	Requests      []EffectRequest      `json:"requests,omitempty"`
	Reply         Reply                `json:"reply,omitempty"`
	Compensations []CompensationRecord `json:"compensations,omitempty"`
	BudgetUsed    Usage                `json:"budget_used"`
	Rejection     *Rejection           `json:"rejection,omitempty"`
	Epoch         uint64               `json:"epoch"`
	ClockMS       int64                `json:"clock_ms"`
	StateDigest   string               `json:"state_digest"`
}

// Checkpoint is the serializable, pin-bound restart snapshot for a P2 state machine.
type Checkpoint struct {
	Schema            string            `json:"schema"`
	Module            string            `json:"module"`
	State             Value             `json:"state"`
	PendingTickets    []PendingTicket   `json:"pending_tickets,omitempty"`
	Counters          map[string]uint64 `json:"counters,omitempty"`
	EffectCallsByName map[string]uint64 `json:"effect_calls_by_name,omitempty"`
	Epoch             uint64            `json:"epoch"`
	ClockMS           int64             `json:"clock_ms"`
	NextOpSeq         uint64            `json:"next_op_seq"`
	LastEvent         *AdmittedEvent    `json:"last_event,omitempty"`
	MaxEventSeq       uint64            `json:"max_event_seq,omitempty"`
	VersionPins       ir.VersionPins    `json:"version_pins"`
	CheckpointDigest  string            `json:"checkpoint_digest"`
}

// Clone returns a deep copy of cp.
func (cp Checkpoint) Clone() Checkpoint {
	out := cp
	out.State = cp.State.Clone()
	if len(cp.PendingTickets) > 0 {
		out.PendingTickets = make([]PendingTicket, len(cp.PendingTickets))
		for i, pt := range cp.PendingTickets {
			out.PendingTickets[i] = pt.Clone()
		}
	}
	if len(cp.Counters) > 0 {
		out.Counters = make(map[string]uint64, len(cp.Counters))
		for k, v := range cp.Counters {
			out.Counters[k] = v
		}
	}
	if len(cp.EffectCallsByName) > 0 {
		out.EffectCallsByName = make(map[string]uint64, len(cp.EffectCallsByName))
		for k, v := range cp.EffectCallsByName {
			out.EffectCallsByName[k] = v
		}
	}
	if cp.LastEvent != nil {
		ev := cp.LastEvent.Clone()
		out.LastEvent = &ev
	}
	return out
}

// AuthorityChecker evaluates current host capability authority before effect delivery
// or post-crash redelivery (Failure Windows 1 and 2).
type AuthorityChecker func(effectName, requiredCapability string, req EffectRequest) (allowed bool, reason string)

// CheckpointMigration is an explicit, named, tested migration authorizing checkpoint
// restore across a VersionPins change (Failure Window 5).
type CheckpointMigration struct {
	ID      string
	Migrate func(cp Checkpoint, targetProg *ir.Program) (Checkpoint, error)
}

// MachineOptions configures P2 state-machine initialization and restoration.
type MachineOptions struct {
	Limits       *Limits
	InitialEpoch uint64
	ClockMS      int64
	Capabilities map[string]bool
	Authority    AuthorityChecker
	Migration    *CheckpointMigration
	ActorSystem  *ActorSystem
	ReplayMode   bool
}

// Machine executes a verified *ir.Program's P2 StateMachine deterministically,
// enforcing budgets, atomic checkpoints, version pins, and all 5 P2 failure windows.
type Machine struct {
	prog              *ir.Program
	spec              *ir.StateMachineSpec
	pins              ir.VersionPins
	limits            Limits
	state             Value
	epoch             uint64
	clockMS           int64
	nextOpSeq         uint64
	tickets           map[string]*PendingTicket
	ticketOrder       []string
	effectCallsByName map[string]uint64
	counters          map[string]uint64
	lastEvent         *AdmittedEvent
	maxEventSeq       uint64
	capabilities      map[string]bool
	authority         AuthorityChecker
	actors            *ActorSystem
	replayMode        bool
	history           []Transition
}

// ComputeVersionPins computes the exact deterministic VersionPins for prog.
func ComputeVersionPins(prog *ir.Program) ir.VersionPins {
	if prog == nil {
		return ir.VersionPins{}
	}
	schemaVer := "1"
	if prog.Metadata != nil && prog.Metadata["schema_version"] != "" {
		schemaVer = prog.Metadata["schema_version"]
	}
	return ir.VersionPins{
		SourceDigest:    ir.ComputeSourceDigest(prog),
		InterfaceDigest: ir.ComputeInterfaceDigest(prog),
		PlanDigest:      ir.ComputePlanDigest(prog),
		SchemaVersion:   schemaVer,
		CompilerProfile: prog.Profile.Name,
	}
}

// CheckVersionPins compares saved checkpoint pins against target program pins and
// returns a deterministic list of mismatched pin fields (empty when identical).
func CheckVersionPins(saved, target ir.VersionPins) []string {
	var diffs []string
	if saved.SourceDigest != target.SourceDigest {
		diffs = append(diffs, fmt.Sprintf("source_digest: saved=%s target=%s", saved.SourceDigest, target.SourceDigest))
	}
	if saved.InterfaceDigest != target.InterfaceDigest {
		diffs = append(diffs, fmt.Sprintf("interface_digest: saved=%s target=%s", saved.InterfaceDigest, target.InterfaceDigest))
	}
	if saved.PlanDigest != target.PlanDigest {
		diffs = append(diffs, fmt.Sprintf("plan_digest: saved=%s target=%s", saved.PlanDigest, target.PlanDigest))
	}
	if saved.SchemaVersion != target.SchemaVersion {
		diffs = append(diffs, fmt.Sprintf("schema_version: saved=%s target=%s", saved.SchemaVersion, target.SchemaVersion))
	}
	if saved.CompilerProfile != target.CompilerProfile {
		diffs = append(diffs, fmt.Sprintf("compiler_profile: saved=%s target=%s", saved.CompilerProfile, target.CompilerProfile))
	}
	return diffs
}

func computeCheckpointDigest(cp Checkpoint) (string, error) {
	clone := cp.Clone()
	clone.CheckpointDigest = ""
	raw, err := json.Marshal(clone)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// SealCheckpoint computes and attaches the canonical SHA-256 CheckpointDigest.
func SealCheckpoint(cp Checkpoint) (Checkpoint, error) {
	dig, err := computeCheckpointDigest(cp)
	if err != nil {
		return Checkpoint{}, err
	}
	out := cp.Clone()
	out.CheckpointDigest = dig
	return out, nil
}

// Init verifies prog, validates input against StateMachine.InputType BEFORE running InitFn,
// executes InitFn under limits, validates the resulting initial state, and returns a live Machine.
func Init(prog *ir.Program, input Value, opts *MachineOptions) (*Machine, error) {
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
	if prog.StateMachine == nil {
		return nil, newErr(ErrInvalidProgram, ir.Span{}, "program %q does not declare a StateMachine", prog.Module)
	}
	sm := prog.StateMachine
	initFn := prog.LookupFunc(sm.InitFn)
	if initFn == nil {
		return nil, newErr(ErrInvalidProgram, sm.Span, "state_machine InitFn %q not found", sm.InitFn)
	}

	lim := LimitsFromProfile(prog.Profile, &sm.Budget)
	if opts != nil && opts.Limits != nil {
		lim = MergeLimits(lim, opts.Limits)
	}

	var initArgs []Value
	var inputBytes uint64
	if len(initFn.Params) > 0 {
		inType := sm.InputType
		if inType == nil {
			inType = initFn.Params[0].Type
		}
		nv, err := ValidateValue(prog, inType, input, "init.input", sm.Span)
		if err != nil {
			return nil, err
		}
		inputBytes = nv.ApproxBytes()
		if lim.MaxAllocBytes > 0 && inputBytes > lim.MaxAllocBytes {
			return nil, newErr(ErrMemoryExceeded, sm.Span, "init input arguments size %d bytes exceeds MaxAllocBytes %d", inputBytes, lim.MaxAllocBytes)
		}
		initArgs = []Value{nv}
	} else if sm.InputType != nil {
		nv, err := ValidateValue(prog, sm.InputType, input, "init.input", sm.Span)
		if err != nil {
			return nil, err
		}
		inputBytes = nv.ApproxBytes()
		if lim.MaxAllocBytes > 0 && inputBytes > lim.MaxAllocBytes {
			return nil, newErr(ErrMemoryExceeded, sm.Span, "init input arguments size %d bytes exceeds MaxAllocBytes %d", inputBytes, lim.MaxAllocBytes)
		}
	}

	epoch := uint64(1)
	var clockMS int64
	var caps map[string]bool
	var auth AuthorityChecker
	var actors *ActorSystem
	replayMode := false
	if opts != nil {
		if opts.InitialEpoch > 0 {
			epoch = opts.InitialEpoch
		}
		clockMS = opts.ClockMS
		if len(opts.Capabilities) > 0 {
			caps = make(map[string]bool, len(opts.Capabilities))
			for k, v := range opts.Capabilities {
				caps[k] = v
			}
		}
		auth = opts.Authority
		actors = opts.ActorSystem
		replayMode = opts.ReplayMode
	}

	sess := newEvalSession(prog, lim, &EvalOptions{
		Limits:       &lim,
		ClockMS:      clockMS,
		Capabilities: caps,
		ActorSystem:  actors,
		ReplayMode:   replayMode,
	})
	sess.epoch = epoch
	sess.replayMode = replayMode
	if actors != nil && replayMode {
		prevActorReplay := actors.replayMode
		actors.replayMode = true
		defer func() { actors.replayMode = prevActorReplay }()
	}
	if err := sess.budget.chargeAlloc(inputBytes, initFn.Span); err != nil {
		return nil, err
	}

	rawState, err := sess.callFunction(initFn, initArgs, initFn.Span)
	if err != nil {
		return nil, err
	}
	stateVal := rawState
	if rawState.Kind == ValResult {
		if !rawState.IsOk {
			return nil, newErr(ErrInvalidInput, initFn.Span, "InitFn returned Err(%s)", rawState.Inner.String())
		}
		stateVal = *rawState.Inner
	}
	if sm.StateType != nil {
		nv, err := ValidateValue(prog, sm.StateType, stateVal, "init.state", sm.Span)
		if err != nil {
			return nil, err
		}
		stateVal = nv
	}

	m := &Machine{
		prog:              prog,
		spec:              sm,
		pins:              ComputeVersionPins(prog),
		limits:            lim,
		state:             stateVal,
		epoch:             epoch,
		clockMS:           clockMS,
		tickets:           make(map[string]*PendingTicket),
		effectCallsByName: make(map[string]uint64),
		counters: map[string]uint64{
			"steps_total":           sess.budget.usage.Steps,
			"events_admitted":       0,
			"events_rejected":       0,
			"effect_calls":          0,
			"reservations_held":     0,
			"reservations_released": 0,
		},
		capabilities: caps,
		authority:    auth,
		actors:       actors,
		replayMode:   replayMode,
	}
	return m, nil
}

// State returns a deep clone of the current visible machine state.
func (m *Machine) State() Value { return m.state.Clone() }

// Epoch returns the machine's current execution epoch.
func (m *Machine) Epoch() uint64 { return m.epoch }

// ClockMS returns the machine's current virtual clock in milliseconds.
func (m *Machine) ClockMS() int64 { return m.clockMS }

// VersionPins returns the machine's pinned program identity.
func (m *Machine) VersionPins() ir.VersionPins { return m.pins }

// PendingTickets returns a deterministic sorted copy of all tracked tickets.
func (m *Machine) PendingTickets() []PendingTicket {
	out := make([]PendingTicket, 0, len(m.tickets))
	for _, id := range m.ticketOrder {
		if pt, ok := m.tickets[id]; ok {
			out = append(out, pt.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TicketID < out[j].TicketID })
	return out
}

// ActivePendingCount returns the count of non-terminal tickets (pending_intent, dispatched, uncertain, held_for_reconciliation).
func (m *Machine) ActivePendingCount() uint64 {
	var n uint64
	for _, pt := range m.tickets {
		if isActiveTicketStatus(pt.Status) {
			n++
		}
	}
	return n
}

func isActiveTicketStatus(st TicketStatus) bool {
	return st == TicketPendingIntent || st == TicketDispatched || st == TicketUncertain || st == TicketHeldForReconciliation
}

// Ticket looks up one ticket by ID.
func (m *Machine) Ticket(id string) (PendingTicket, bool) {
	pt, ok := m.tickets[id]
	if !ok {
		return PendingTicket{}, false
	}
	return pt.Clone(), true
}

// SetAuthority updates the current host authority checker (e.g., to simulate post-crash capability revocation).
func (m *Machine) SetAuthority(auth AuthorityChecker, caps map[string]bool) {
	m.authority = auth
	if caps != nil {
		m.capabilities = make(map[string]bool, len(caps))
		for k, v := range caps {
			m.capabilities[k] = v
		}
	}
}

// Checkpoint captures an atomic, serializable, digest-protected snapshot of state,
// pending tickets, counters, epoch, last admitted event, and exact VersionPins.
func (m *Machine) Checkpoint() (Checkpoint, error) {
	if m.prog.Profile.RequireSerializableCheckpoints && m.spec.StateType != nil {
		if ok, reason := ir.IsSerializable(m.prog, m.spec.StateType); !ok {
			return Checkpoint{}, newErr(ErrCheckpointInvalid, m.spec.Span, "state type is not serializable: %s", reason)
		}
	}
	countersCopy := make(map[string]uint64, len(m.counters))
	for k, v := range m.counters {
		countersCopy[k] = v
	}
	callsCopy := make(map[string]uint64, len(m.effectCallsByName))
	for k, v := range m.effectCallsByName {
		callsCopy[k] = v
	}
	cp := Checkpoint{
		Schema:            CheckpointSchemaVersion,
		Module:            m.prog.Module,
		State:             m.state.Clone(),
		PendingTickets:    m.PendingTickets(),
		Counters:          countersCopy,
		EffectCallsByName: callsCopy,
		Epoch:             m.epoch,
		ClockMS:           m.clockMS,
		NextOpSeq:         m.nextOpSeq,
		VersionPins:       m.pins,
	}
	if m.lastEvent != nil {
		ev := m.lastEvent.Clone()
		cp.LastEvent = &ev
	}
	if m.maxEventSeq > 0 && (m.lastEvent == nil || m.maxEventSeq > m.lastEvent.Seq) {
		cp.MaxEventSeq = m.maxEventSeq
	}
	dig, err := computeCheckpointDigest(cp)
	if err != nil {
		return Checkpoint{}, newErr(ErrCheckpointInvalid, m.spec.Span, "failed computing checkpoint digest: %v", err)
	}
	cp.CheckpointDigest = dig
	return cp, nil
}

// Restore reconstructs a Machine from a Checkpoint, enforcing Failure Window 5
// (exact VersionPins verification unless an explicit allowed Migration is supplied)
// and preserving all pending tickets with their exact original OperationIDs (Window 2).
func Restore(prog *ir.Program, cp Checkpoint, opts *MachineOptions) (*Machine, error) {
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
	if prog.StateMachine == nil {
		return nil, newErr(ErrInvalidProgram, ir.Span{}, "program %q does not declare a StateMachine", prog.Module)
	}
	sm := prog.StateMachine
	if cp.Schema != CheckpointSchemaVersion {
		return nil, newErr(ErrCheckpointInvalid, sm.Checkpoint.Span, "unsupported checkpoint schema %q (expected %q)", cp.Schema, CheckpointSchemaVersion)
	}
	// Verify checkpoint digest integrity before trusting any field.
	if cp.CheckpointDigest == "" {
		return nil, newErr(ErrCheckpointInvalid, sm.Checkpoint.Span, "checkpoint missing required CheckpointDigest")
	}
	wantDig, err := computeCheckpointDigest(cp)
	if err != nil {
		return nil, newErr(ErrCheckpointInvalid, sm.Checkpoint.Span, "failed verifying checkpoint digest: %v", err)
	}
	if cp.CheckpointDigest != wantDig {
		return nil, newErr(ErrCheckpointInvalid, sm.Checkpoint.Span, "checkpoint digest mismatch: got %s, computed %s", cp.CheckpointDigest, wantDig)
	}

	targetPins := ComputeVersionPins(prog)
	diffs := CheckVersionPins(cp.VersionPins, targetPins)
	if len(diffs) > 0 {
		// Failure Window 5: never silently resume under mismatched pins.
		if opts == nil || opts.Migration == nil {
			return nil, newErr(ErrPinMismatch, sm.Checkpoint.Span, "checkpoint version pin mismatch (%s); explicit tested migration required", strings.Join(diffs, "; "))
		}
		mig := opts.Migration
		allowed := false
		for _, id := range sm.Checkpoint.AllowedMigrations {
			if id == mig.ID {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, newErr(ErrPinMismatch, sm.Checkpoint.Span, "migration %q is not listed in Checkpoint.AllowedMigrations (%v)", mig.ID, sm.Checkpoint.AllowedMigrations)
		}
		if mig.Migrate == nil {
			return nil, newErr(ErrPinMismatch, sm.Checkpoint.Span, "migration %q has nil Migrate function", mig.ID)
		}
		migrated, err := mig.Migrate(cp.Clone(), prog)
		if err != nil {
			return nil, newErr(ErrPinMismatch, sm.Checkpoint.Span, "migration %q failed: %v", mig.ID, err)
		}
		migrated.VersionPins = targetPins
		cp = migrated
	}

	stateVal := cp.State.Clone()
	if sm.StateType != nil {
		nv, err := ValidateValue(prog, sm.StateType, stateVal, "restore.state", sm.Checkpoint.Span)
		if err != nil {
			return nil, newErr(ErrCheckpointInvalid, sm.Checkpoint.Span, "restored state invalid: %v", err)
		}
		stateVal = nv
	}

	lim := LimitsFromProfile(prog.Profile, &sm.Budget)
	if opts != nil && opts.Limits != nil {
		lim = MergeLimits(lim, opts.Limits)
	}
	if lim.MaxAllocBytes > 0 && stateVal.ApproxBytes() > lim.MaxAllocBytes {
		return nil, newErr(ErrMemoryExceeded, sm.Checkpoint.Span, "restored state size %d bytes exceeds MaxAllocBytes %d", stateVal.ApproxBytes(), lim.MaxAllocBytes)
	}
	var caps map[string]bool
	var auth AuthorityChecker
	var actors *ActorSystem
	replayMode := false
	if opts != nil {
		if len(opts.Capabilities) > 0 {
			caps = make(map[string]bool, len(opts.Capabilities))
			for k, v := range opts.Capabilities {
				caps[k] = v
			}
		}
		auth = opts.Authority
		actors = opts.ActorSystem
		replayMode = opts.ReplayMode
	}

	tickets := make(map[string]*PendingTicket, len(cp.PendingTickets))
	order := make([]string, 0, len(cp.PendingTickets))
	var activeCount uint64
	for _, pt := range cp.PendingTickets {
		if pt.TicketID == "" || pt.OperationID == "" {
			return nil, newErr(ErrCheckpointInvalid, sm.Checkpoint.Span, "restored ticket missing TicketID or OperationID")
		}
		if _, dup := tickets[pt.TicketID]; dup {
			return nil, newErr(ErrCheckpointInvalid, sm.Checkpoint.Span, "duplicate ticket %q in checkpoint", pt.TicketID)
		}
		cloned := pt.Clone()
		tickets[pt.TicketID] = &cloned
		order = append(order, pt.TicketID)
		if isActiveTicketStatus(cloned.Status) {
			activeCount++
		}
	}
	if sm.Checkpoint.PendingTicketsBound > 0 && activeCount > sm.Checkpoint.PendingTicketsBound {
		return nil, newErr(ErrBoundsViolation, sm.Checkpoint.Span, "restored active pending tickets %d exceeds bound %d", activeCount, sm.Checkpoint.PendingTicketsBound)
	}

	counters := make(map[string]uint64, len(cp.Counters))
	for k, v := range cp.Counters {
		counters[k] = v
	}
	calls := make(map[string]uint64, len(cp.EffectCallsByName))
	for k, v := range cp.EffectCallsByName {
		calls[k] = v
	}

	m := &Machine{
		prog:              prog,
		spec:              sm,
		pins:              targetPins,
		limits:            lim,
		state:             stateVal,
		epoch:             cp.Epoch,
		clockMS:           cp.ClockMS,
		nextOpSeq:         cp.NextOpSeq,
		tickets:           tickets,
		ticketOrder:       order,
		effectCallsByName: calls,
		counters:          counters,
		capabilities:      caps,
		authority:         auth,
		actors:            actors,
		replayMode:        replayMode,
	}
	if cp.LastEvent != nil {
		ev := cp.LastEvent.Clone()
		m.lastEvent = &ev
		m.maxEventSeq = ev.Seq
	}
	if cp.MaxEventSeq > m.maxEventSeq {
		m.maxEventSeq = cp.MaxEventSeq
	}
	return m, nil
}

// AuthorizeRedelivery rechecks current host authority for a restored pending_intent ticket
// before redelivering after a crash (Failure Window 2). It preserves the original OperationID.
// If authority was revoked, it refuses delivery cleanly and releases the unspent reservation.
func (m *Machine) AuthorizeRedelivery(ticketID string) (EffectRequest, *Rejection, error) {
	pt, ok := m.tickets[ticketID]
	if !ok {
		return EffectRequest{}, nil, newErr(ErrTicketNotFound, m.spec.Span, "ticket %q not found", ticketID)
	}
	if pt.Epoch != m.epoch {
		rej := &Rejection{
			Code:          ErrStaleEpoch,
			Reason:        RejectStaleEpoch,
			Message:       fmt.Sprintf("ticket %q epoch %d != current epoch %d", ticketID, pt.Epoch, m.epoch),
			TicketID:      pt.TicketID,
			OperationID:   pt.OperationID,
			ExpectedEpoch: m.epoch,
			GotEpoch:      pt.Epoch,
		}
		return EffectRequest{}, rej, newErr(ErrStaleEpoch, m.spec.Span, "%s", rej.Message)
	}
	if pt.Status != TicketPendingIntent {
		return EffectRequest{}, nil, newErr(ErrDeliveryUncertain, m.spec.Span, "ticket %q status %q is not pending_intent; use Reconcile/Retry", ticketID, pt.Status)
	}
	req := EffectRequest{
		TicketID:       pt.TicketID,
		OperationID:    pt.OperationID, // Exact original OperationID preserved!
		Effect:         pt.Effect,
		Capability:     pt.Capability,
		Request:        pt.Request.Clone(),
		Epoch:          pt.Epoch,
		Attempt:        pt.Attempt,
		Delivery:       pt.Delivery,
		Idempotent:     pt.Idempotent,
		DeadlineMS:     pt.DeadlineMS,
		ContinuationID: pt.ContinuationID,
		Compensation:   pt.Compensation,
	}
	allowed, reason := m.checkHostAuthority(pt.Effect, pt.Capability, req)
	if !allowed {
		// Authority revoked post-crash: refuse before delivery and release unspent reservation.
		pt.Status = TicketRefused
		pt.RefusalReason = reason
		released := m.releaseUnspentReservation(pt)
		rej := &Rejection{
			Code:                ErrEffectUnauthorized,
			Reason:              RejectUnauthorized,
			Message:             fmt.Sprintf("redelivery of %s (op %s) refused on authority recheck: %s", pt.TicketID, pt.OperationID, reason),
			TicketID:            pt.TicketID,
			OperationID:         pt.OperationID,
			ReservationReleased: released,
		}
		m.counters["events_rejected"]++
		return EffectRequest{}, rej, nil
	}
	pt.Status = TicketDispatched
	return req, nil, nil
}

func (m *Machine) checkHostAuthority(effectName, requiredCap string, req EffectRequest) (bool, string) {
	if m.authority != nil {
		return m.authority(effectName, requiredCap, req)
	}
	if requiredCap == "" {
		return true, ""
	}
	if m.capabilities == nil || !m.capabilities[requiredCap] {
		return false, fmt.Sprintf("missing required host capability %q", requiredCap)
	}
	return true, ""
}

func (m *Machine) releaseUnspentReservation(pt *PendingTicket) bool {
	if pt == nil || !pt.ReservationHeld {
		return false
	}
	pt.ReservationHeld = false
	if m.effectCallsByName[pt.Effect] > 0 {
		m.effectCallsByName[pt.Effect]--
	}
	if m.counters["effect_calls"] > 0 {
		m.counters["effect_calls"]--
	}
	if m.counters["reservations_held"] > 0 {
		m.counters["reservations_held"]--
	}
	m.counters["reservations_released"]++
	return true
}
