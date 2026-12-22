package eval

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// snapshot/restore internal machine state so rejected or failed steps NEVER leak partial state.
type machineSnapshot struct {
	state             Value
	epoch             uint64
	clockMS           int64
	nextOpSeq         uint64
	tickets           map[string]*PendingTicket
	ticketOrder       []string
	effectCallsByName map[string]uint64
	counters          map[string]uint64
}

func (m *Machine) takeSnapshot() machineSnapshot {
	tCopy := make(map[string]*PendingTicket, len(m.tickets))
	for k, v := range m.tickets {
		c := v.Clone()
		tCopy[k] = &c
	}
	cCopy := make(map[string]uint64, len(m.counters))
	for k, v := range m.counters {
		cCopy[k] = v
	}
	ecCopy := make(map[string]uint64, len(m.effectCallsByName))
	for k, v := range m.effectCallsByName {
		ecCopy[k] = v
	}
	return machineSnapshot{
		state:             m.state.Clone(),
		epoch:             m.epoch,
		clockMS:           m.clockMS,
		nextOpSeq:         m.nextOpSeq,
		tickets:           tCopy,
		ticketOrder:       append([]string(nil), m.ticketOrder...),
		effectCallsByName: ecCopy,
		counters:          cCopy,
	}
}

func (m *Machine) rollback(snap machineSnapshot) {
	m.state = snap.state
	m.epoch = snap.epoch
	m.clockMS = snap.clockMS
	m.nextOpSeq = snap.nextOpSeq
	m.tickets = snap.tickets
	m.ticketOrder = snap.ticketOrder
	m.effectCallsByName = snap.effectCallsByName
	m.counters = snap.counters
}

// Step processes one explicitly ordered AdmittedEvent under remainingBudget.
// State changes and newly emitted pending requests become visible atomically together;
// rejections leave application state completely unchanged while charging admission counters.
func (m *Machine) Step(ev AdmittedEvent, remainingBudget *Limits) (Transition, error) {
	if m.replayMode && m.actors != nil {
		prevActorReplay := m.actors.replayMode
		m.actors.replayMode = true
		defer func() {
			m.actors.replayMode = prevActorReplay
		}()
	}
	lim := m.limits
	if remainingBudget != nil {
		lim = MergeLimits(m.limits, remainingBudget)
	}
	prevState := m.state.Clone()
	stepClockMS := m.clockMS
	if ev.TimestampMS > stepClockMS {
		stepClockMS = ev.TimestampMS
	}

	makeReject := func(code ErrCode, reason RejectionReason, msg string, ticketID, opID string, gotEpoch uint64, rel, held bool, used Usage, updateSeq bool) Transition {
		m.counters["events_rejected"]++
		m.counters["steps_total"] += used.Steps
		if updateSeq {
			evCopy := ev.Clone()
			m.lastEvent = &evCopy
			if ev.Seq > m.maxEventSeq {
				m.maxEventSeq = ev.Seq
			}
		}
		tr := Transition{
			Accepted:   false,
			EventSeq:   ev.Seq,
			EventKind:  ev.Kind,
			PrevState:  prevState,
			NextState:  m.state.Clone(),
			BudgetUsed: used,
			Rejection: &Rejection{
				Code:                  code,
				Reason:                reason,
				Message:               msg,
				TicketID:              ticketID,
				OperationID:           opID,
				ExpectedEpoch:         m.epoch,
				GotEpoch:              gotEpoch,
				ReservationReleased:   rel,
				HeldForReconciliation: held,
				BudgetUsed:            used,
			},
			Epoch:       m.epoch,
			ClockMS:     m.clockMS,
			StateDigest: m.state.Digest(),
		}
		m.history = append(m.history, tr)
		return tr
	}

	// Enforce monotonic event sequence against the highest sequence seen so far.
	// Never overwrite m.lastEvent, m.maxEventSeq, or advance m.clockMS on a non-monotonic rejection,
	// and never allow an untagged Seq==0 event to reset the monotonic high-water mark.
	if ev.Seq > 0 && m.maxEventSeq > 0 && ev.Seq <= m.maxEventSeq {
		return makeReject(ErrInvalidInput, RejectInvalidEvent,
			fmt.Sprintf("non-monotonic event seq %d <= last seq %d", ev.Seq, m.maxEventSeq),
			ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}, false), nil
	}

	// Window 4: Epoch check on all epoch-tagged events (except EventAdvanceEpoch itself).
	if ev.Kind != EventAdvanceEpoch && ev.Epoch != 0 && ev.Epoch != m.epoch {
		return makeReject(ErrStaleEpoch, RejectStaleEpoch,
			fmt.Sprintf("stale epoch %d (current epoch %d)", ev.Epoch, m.epoch),
			ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}, true), nil
	}

	makeRejectStd := func(code ErrCode, reason RejectionReason, msg string, ticketID, opID string, gotEpoch uint64, rel, held bool, used Usage) Transition {
		return makeReject(code, reason, msg, ticketID, opID, gotEpoch, rel, held, used, true)
	}

	switch ev.Kind {
	case EventAdvanceEpoch:
		m.clockMS = stepClockMS
		// Advance epoch and cancel all prior-epoch active tickets so stale results can never apply.
		m.epoch++
		for _, pt := range m.tickets {
			if pt.Epoch < m.epoch && isActiveTicketStatus(pt.Status) {
				pt.Status = TicketCancelled
				pt.CancelReason = "epoch_advanced"
			}
		}
		return m.recordAccepted(ev, prevState, nil, Reply{Kind: ReplyProvisional, Reason: "epoch_advanced"}, nil, Usage{Steps: 1}), nil

	case EventTick:
		m.clockMS = stepClockMS
		return m.recordAccepted(ev, prevState, nil, Reply{Kind: ReplyProvisional, Reason: "tick"}, nil, Usage{Steps: 1}), nil

	case EventDispatchConfirmed:
		pt, ok := m.lookupTicket(ev.TicketID, ev.OperationID)
		if !ok {
			return makeRejectStd(ErrTicketNotFound, RejectTicketNotFound, "ticket not found for dispatch_confirmed", ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}), nil
		}
		if pt.Epoch != m.epoch {
			return makeRejectStd(ErrStaleEpoch, RejectStaleEpoch, "stale ticket epoch on dispatch_confirmed", pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
		if pt.Status != TicketPendingIntent {
			return makeRejectStd(ErrInvalidInput, RejectInvalidEvent, fmt.Sprintf("cannot confirm dispatch on ticket in status %q", pt.Status), pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
		m.clockMS = stepClockMS
		pt.Status = TicketDispatched
		return m.recordAccepted(ev, prevState, nil, Reply{Kind: ReplyProvisional, Reason: "dispatched"}, nil, Usage{Steps: 1}), nil

	case EventPreDispatchRefusal:
		// Window 1: Refused before dispatch -> record refusal, release reservation ONLY if proven unspent (pending_intent).
		pt, ok := m.lookupTicket(ev.TicketID, ev.OperationID)
		if !ok {
			return makeRejectStd(ErrTicketNotFound, RejectTicketNotFound, "ticket not found for pre_dispatch_refusal", ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}), nil
		}
		if pt.Epoch != m.epoch {
			return makeRejectStd(ErrStaleEpoch, RejectStaleEpoch, "stale ticket epoch on pre_dispatch_refusal", pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
		if pt.Status != TicketPendingIntent {
			// Cannot prove unspent if already dispatched/uncertain/settled!
			return makeRejectStd(errPreDispatchRefusedOrInvalid(pt.Status), RejectPreDispatchRefused,
				fmt.Sprintf("ticket %s status %q is not proven unspent; reservation not released", pt.TicketID, pt.Status),
				pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
		pt.Status = TicketRefused
		pt.RefusalReason = ev.Reason
		released := m.releaseUnspentReservation(pt)
		return makeRejectStd(ErrEffectUnauthorized, RejectPreDispatchRefused,
			fmt.Sprintf("pre-dispatch refusal on %s (op %s): %s", pt.TicketID, pt.OperationID, ev.Reason),
			pt.TicketID, pt.OperationID, pt.Epoch, released, false, Usage{Steps: 1}), nil

	case EventDeliveryUncertain:
		// Window 3: Delivery uncertain; keep reservation held and mark ticket uncertain.
		pt, ok := m.lookupTicket(ev.TicketID, ev.OperationID)
		if !ok {
			return makeRejectStd(ErrTicketNotFound, RejectTicketNotFound, "ticket not found for delivery_uncertain", ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}), nil
		}
		if pt.Epoch != m.epoch {
			return makeRejectStd(ErrStaleEpoch, RejectStaleEpoch, "stale ticket epoch on delivery_uncertain", pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
		if pt.Status != TicketDispatched && pt.Status != TicketPendingIntent {
			return makeRejectStd(ErrInvalidInput, RejectInvalidEvent, fmt.Sprintf("cannot mark ticket %s in status %q uncertain", pt.TicketID, pt.Status), pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
		m.clockMS = stepClockMS
		pt.Status = TicketUncertain
		return m.recordAccepted(ev, prevState, nil, Reply{Kind: ReplyProvisional, Reason: "delivery_uncertain"}, nil, Usage{Steps: 1}), nil

	case EventReconcile:
		return m.handleReconcileEvent(ev, lim, stepClockMS, prevState, makeRejectStd)

	case EventCancelTicket:
		pt, ok := m.lookupTicket(ev.TicketID, ev.OperationID)
		if !ok {
			return makeRejectStd(ErrTicketNotFound, RejectTicketNotFound, "ticket not found for cancel", ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}), nil
		}
		if pt.Status == TicketSettled {
			return makeRejectStd(ErrDuplicateTicket, RejectDuplicateResult, fmt.Sprintf("cannot cancel already-settled ticket %s", pt.TicketID), pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
		m.clockMS = stepClockMS
		wasPending := pt.Status == TicketPendingIntent
		pt.Status = TicketCancelled
		pt.CancelReason = ev.Reason
		// Cancellation does NOT undo an already-dispatched external action;
		// release reservation ONLY if the ticket was still pending_intent (proven unspent).
		if wasPending && pt.ReservationHeld {
			m.releaseUnspentReservation(pt)
		}
		return m.recordAccepted(ev, prevState, nil, Reply{Kind: ReplyCancelled, Reason: ev.Reason}, nil, Usage{Steps: 1}), nil

	case EventEffectResult:
		return m.handleEffectResultEvent(ev, lim, stepClockMS, prevState, makeRejectStd)

	case EventInput:
		return m.handleInputEvent(ev, lim, stepClockMS, prevState, makeRejectStd)

	default:
		return makeRejectStd(ErrInvalidInput, RejectInvalidEvent, fmt.Sprintf("unknown event kind %q", ev.Kind), ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}), nil
	}
}

func errPreDispatchRefusedOrInvalid(st TicketStatus) ErrCode {
	if st == TicketUncertain || st == TicketDispatched {
		return ErrDeliveryUncertain
	}
	return ErrInvalidInput
}

func (m *Machine) lookupTicket(ticketID, opID string) (*PendingTicket, bool) {
	if ticketID != "" {
		if pt, ok := m.tickets[ticketID]; ok {
			return pt, true
		}
	}
	if opID != "" {
		for _, id := range m.ticketOrder {
			if pt, ok := m.tickets[id]; ok && pt.OperationID == opID {
				return pt, true
			}
		}
	}
	return nil, false
}

func (m *Machine) handleReconcileEvent(
	ev AdmittedEvent,
	lim Limits,
	stepClockMS int64,
	prevState Value,
	makeReject func(ErrCode, RejectionReason, string, string, string, uint64, bool, bool, Usage) Transition,
) (Transition, error) {
	pt, ok := m.lookupTicket(ev.TicketID, ev.OperationID)
	if !ok {
		return makeReject(ErrTicketNotFound, RejectTicketNotFound, "ticket not found for reconcile", ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}), nil
	}
	if pt.Epoch != m.epoch {
		return makeReject(ErrStaleEpoch, RejectStaleEpoch,
			fmt.Sprintf("reconcile rejected: ticket %s epoch %d != current epoch %d", pt.TicketID, pt.Epoch, m.epoch),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
	}
	if pt.Status == TicketSettled {
		return makeReject(ErrDuplicateTicket, RejectDuplicateResult,
			fmt.Sprintf("reconcile rejected: ticket %s already settled", pt.TicketID),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
	}
	if pt.Status == TicketCancelled {
		return makeReject(ErrCancelledTicket, RejectCancelledTicket,
			fmt.Sprintf("reconcile rejected: ticket %s was cancelled", pt.TicketID),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
	}

	switch ev.ReconcileOutcome {
	case "delivered":
		resEv := ev
		resEv.Kind = EventEffectResult
		resEv.TicketID = pt.TicketID
		resEv.OperationID = pt.OperationID
		resEv.Epoch = m.epoch
		return m.handleEffectResultEvent(resEv, lim, stepClockMS, prevState, makeReject)

	case "not_delivered":
		if !ev.ProofOfNonDelivery {
			pt.Status = TicketHeldForReconciliation
			return makeReject(ErrDeliveryUncertain, RejectDeliveryUncertain,
				fmt.Sprintf("ticket %s (op %s) retry refused without proof of non-delivery; held for reconciliation", pt.TicketID, pt.OperationID),
				pt.TicketID, pt.OperationID, pt.Epoch, false, true, Usage{Steps: 1}), nil
		}
		return m.retryUncertainTicket(ev, pt, stepClockMS, prevState, makeReject)

	default:
		// Delivery still unknown: retry ONLY if effect is proven idempotent; otherwise hold for reconciliation!
		if pt.Idempotent || pt.Delivery == ir.DeliveryAtLeastOnceIdempotent {
			return m.retryUncertainTicket(ev, pt, stepClockMS, prevState, makeReject)
		}
		pt.Status = TicketHeldForReconciliation
		return makeReject(ErrDeliveryUncertain, RejectDeliveryUncertain,
			fmt.Sprintf("non-idempotent ticket %s (op %s, delivery=%s) uncertain without proof of non-delivery; held for reconciliation", pt.TicketID, pt.OperationID, pt.Delivery),
			pt.TicketID, pt.OperationID, pt.Epoch, false, true, Usage{Steps: 1}), nil
	}
}

func (m *Machine) retryUncertainTicket(
	ev AdmittedEvent,
	pt *PendingTicket,
	stepClockMS int64,
	prevState Value,
	makeReject func(ErrCode, RejectionReason, string, string, string, uint64, bool, bool, Usage) Transition,
) (Transition, error) {
	if pt.MaxAttempts > 0 && pt.Attempt >= pt.MaxAttempts {
		pt.Status = TicketHeldForReconciliation
		return makeReject(ErrRetryExhausted, RejectDeliveryUncertain,
			fmt.Sprintf("ticket %s (op %s) exhausted max attempts %d", pt.TicketID, pt.OperationID, pt.MaxAttempts),
			pt.TicketID, pt.OperationID, pt.Epoch, false, true, Usage{Steps: 1}), nil
	}
	req := EffectRequest{
		TicketID:       pt.TicketID,
		OperationID:    pt.OperationID, // Preserves exact original OperationID across retries!
		Effect:         pt.Effect,
		Capability:     pt.Capability,
		Request:        pt.Request.Clone(),
		Epoch:          pt.Epoch,
		Attempt:        pt.Attempt + 1,
		Delivery:       pt.Delivery,
		Idempotent:     pt.Idempotent,
		DeadlineMS:     pt.DeadlineMS,
		ContinuationID: pt.ContinuationID,
		Compensation:   pt.Compensation,
	}
	if allowed, reason := m.checkHostAuthority(pt.Effect, pt.Capability, req); !allowed {
		pt.Status = TicketRefused
		pt.RefusalReason = reason
		return makeReject(ErrEffectUnauthorized, RejectUnauthorized,
			fmt.Sprintf("retry of %s (op %s) unauthorized: %s", pt.TicketID, pt.OperationID, reason),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
	}
	m.clockMS = stepClockMS
	pt.Attempt++
	pt.Status = TicketPendingIntent
	return m.recordAccepted(ev, prevState, []EffectRequest{req}, Reply{Kind: ReplyProvisional, Reason: "retry_scheduled"}, nil, Usage{Steps: 1}), nil
}

func (m *Machine) handleEffectResultEvent(
	ev AdmittedEvent,
	lim Limits,
	stepClockMS int64,
	prevState Value,
	makeReject func(ErrCode, RejectionReason, string, string, string, uint64, bool, bool, Usage) Transition,
) (Transition, error) {
	pt, ok := m.lookupTicket(ev.TicketID, ev.OperationID)
	if !ok {
		return makeReject(ErrTicketNotFound, RejectTicketNotFound,
			fmt.Sprintf("ticket %q (op %q) not found", ev.TicketID, ev.OperationID),
			ev.TicketID, ev.OperationID, ev.Epoch, false, false, Usage{Steps: 1}), nil
	}
	// Window 4 checks: epoch, duplicate settlement, cancellation, refusal!
	if pt.Epoch != m.epoch || (ev.Epoch != 0 && ev.Epoch != pt.Epoch) {
		got := ev.Epoch
		if got == 0 {
			got = pt.Epoch
		}
		return makeReject(ErrStaleEpoch, RejectStaleEpoch,
			fmt.Sprintf("stale epoch %d on ticket %s (current epoch %d)", got, pt.TicketID, m.epoch),
			pt.TicketID, pt.OperationID, got, false, false, Usage{Steps: 1}), nil
	}
	if pt.Status == TicketSettled {
		return makeReject(ErrDuplicateTicket, RejectDuplicateResult,
			fmt.Sprintf("duplicate result rejected: ticket %s (op %s) already settled", pt.TicketID, pt.OperationID),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
	}
	if pt.Status == TicketCancelled {
		return makeReject(ErrCancelledTicket, RejectCancelledTicket,
			fmt.Sprintf("result rejected: ticket %s (op %s) was cancelled (%s)", pt.TicketID, pt.OperationID, pt.CancelReason),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
	}
	if pt.Status == TicketRefused {
		return makeReject(ErrEffectUnauthorized, RejectPreDispatchRefused,
			fmt.Sprintf("result rejected: ticket %s (op %s) was refused before dispatch", pt.TicketID, pt.OperationID),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
	}

	ef := m.prog.LookupEffect(pt.Effect)
	resVal := ev.Payload
	if ef != nil {
		if ef.ResultType != nil {
			nv, err := ValidateValue(m.prog, ef.ResultType, resVal, "effect_result."+ef.Name, ef.Span)
			if err != nil {
				return makeReject(ErrInvalidInput, RejectInvalidEvent,
					fmt.Sprintf("effect result payload invalid for %s: %v", ef.Name, err),
					pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
			}
			resVal = nv
		}
		if ef.MaxResultBytes > 0 && resVal.ApproxBytes() > ef.MaxResultBytes {
			return makeReject(ErrBoundsViolation, RejectResultTooLarge,
				fmt.Sprintf("effect result size %d bytes exceeds MaxResultBytes %d", resVal.ApproxBytes(), ef.MaxResultBytes),
				pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 1}), nil
		}
	}
	if lim.MaxAllocBytes > 0 && resVal.ApproxBytes() > lim.MaxAllocBytes {
		return makeReject(ErrMemoryExceeded, RejectBudgetExceeded,
			fmt.Sprintf("effect result size %d bytes exceeds MaxAllocBytes %d", resVal.ApproxBytes(), lim.MaxAllocBytes),
			pt.TicketID, pt.OperationID, pt.Epoch, false, false, Usage{Steps: 0}), nil
	}

	snap := m.takeSnapshot()
	resCopy := resVal.Clone()
	pt.Status = TicketSettled
	pt.Result = &resCopy
	pt.ReservationHeld = false
	if m.counters["reservations_held"] > 0 {
		m.counters["reservations_held"]--
	}

	sess := m.newStepSession(lim, stepClockMS)
	if pt.ContinuationID != "" {
		cont := m.lookupContinuation(pt.ContinuationID)
		if cont == nil {
			m.rollback(snap)
			return makeReject(ErrInvalidProgram, RejectEvalError,
				fmt.Sprintf("continuation %q not found", pt.ContinuationID),
				pt.TicketID, pt.OperationID, pt.Epoch, false, false, sess.budget.usage), nil
		}
		if cont.Body != nil {
			cEnv := newEnvFrame(nil)
			for _, capB := range pt.LiveCaptures {
				cEnv.define(capB.Name, capB.Value.Clone(), nil, false, cont.Span)
			}
			if cont.ResumeParam != "" {
				cEnv.define(cont.ResumeParam, resVal.Clone(), cont.ResumeType, false, cont.Span)
			}
			out, err := sess.evalExpr(cEnv, cont.Body)
			if err != nil {
				m.rollback(snap)
				code, _ := ErrCodeOf(err)
				if code == "" {
					code = ErrInvalidInput
				}
				return makeReject(code, RejectEvalError, err.Error(), pt.TicketID, pt.OperationID, pt.Epoch, false, false, sess.budget.usage), nil
			}
			nextState, reply, err := m.extractStepOutput(out)
			if err != nil {
				m.rollback(snap)
				return makeReject(ErrInvalidOutput, RejectEvalError, err.Error(), pt.TicketID, pt.OperationID, pt.Epoch, false, false, sess.budget.usage), nil
			}
			if err := sess.budget.chargeOutput(nextState.ApproxBytes()+reply.Value.ApproxBytes(), cont.Span); err != nil {
				m.rollback(snap)
				return makeReject(ErrOutputBytesExceeded, RejectBudgetExceeded, err.Error(), pt.TicketID, pt.OperationID, pt.Epoch, false, false, sess.budget.usage), nil
			}
			if reply.Kind == ReplyFailed {
				m.rollback(snap)
				m.clockMS = stepClockMS
				return m.recordAccepted(ev, prevState, nil, reply, sess.compensations, sess.budget.usage), nil
			}
			m.clockMS = stepClockMS
			m.state = nextState
			return m.recordAccepted(ev, prevState, sess.emittedEffects, reply, sess.compensations, sess.budget.usage), nil
		}
	}

	m.clockMS = stepClockMS
	return m.recordAccepted(ev, prevState, sess.emittedEffects, Reply{Kind: ReplyProvisional, Value: resVal, Reason: "effect_settled"}, sess.compensations, sess.budget.usage), nil
}

func (m *Machine) handleInputEvent(
	ev AdmittedEvent,
	lim Limits,
	stepClockMS int64,
	prevState Value,
	makeReject func(ErrCode, RejectionReason, string, string, string, uint64, bool, bool, Usage) Transition,
) (Transition, error) {
	stepFn := m.prog.LookupFunc(m.spec.StepFn)
	if stepFn == nil {
		return makeReject(ErrInvalidProgram, RejectEvalError, fmt.Sprintf("StepFn %q not found", m.spec.StepFn), "", "", ev.Epoch, false, false, Usage{}), nil
	}

	var inputBytes uint64
	var validatedEv Value
	hasEv := false
	evType := m.spec.EventType
	evSpan := stepFn.Span
	switch {
	case len(stepFn.Params) >= 2:
		if evType == nil {
			evType = stepFn.Params[1].Type
		}
		evSpan = stepFn.Params[1].Span
	case len(stepFn.Params) == 1:
		if m.spec.StateType == nil || !evalTypesEqual(m.prog, stepFn.Params[0].Type, m.spec.StateType) {
			if evType == nil {
				evType = stepFn.Params[0].Type
			}
			evSpan = stepFn.Params[0].Span
		}
	}
	if evType != nil {
		nv, err := ValidateValue(m.prog, evType, ev.Payload, "step.event", evSpan)
		if err != nil {
			code, _ := ErrCodeOf(err)
			if code == "" {
				code = ErrInvalidInput
			}
			return makeReject(code, RejectInvalidEvent, err.Error(), "", "", ev.Epoch, false, false, Usage{Steps: 0}), nil
		}
		inputBytes = nv.ApproxBytes()
		if lim.MaxAllocBytes > 0 && inputBytes > lim.MaxAllocBytes {
			return makeReject(ErrMemoryExceeded, RejectBudgetExceeded,
				fmt.Sprintf("step event payload size %d bytes exceeds MaxAllocBytes %d", inputBytes, lim.MaxAllocBytes),
				"", "", ev.Epoch, false, false, Usage{Steps: 0}), nil
		}
		validatedEv = nv
		hasEv = true
	}

	var args []Value
	switch len(stepFn.Params) {
	case 0:
		// zero-param step function
	case 1:
		if m.spec.StateType != nil && evalTypesEqual(m.prog, stepFn.Params[0].Type, m.spec.StateType) {
			args = append(args, m.state.Clone())
		} else if hasEv {
			args = append(args, validatedEv)
		} else {
			args = append(args, ev.Payload.Clone())
		}
	case 2:
		evArg := ev.Payload.Clone()
		if hasEv {
			evArg = validatedEv
		}
		args = append(args, m.state.Clone(), evArg)
	default:
		evArg := ev.Payload.Clone()
		if hasEv {
			evArg = validatedEv
		}
		budgetArg := m.makeBudgetParamValue(stepFn.Params[2].Type, lim)
		args = append(args, m.state.Clone(), evArg, budgetArg)
	}

	// Snapshot before executing step so any failure or budget violation rolls back atomically!
	snap := m.takeSnapshot()
	sess := m.newStepSession(lim, stepClockMS)
	if err := sess.budget.chargeAlloc(inputBytes, stepFn.Span); err != nil {
		m.rollback(snap)
		return makeReject(ErrMemoryExceeded, RejectBudgetExceeded, err.Error(), "", "", ev.Epoch, false, false, sess.budget.usage), nil
	}

	out, err := sess.callFunction(stepFn, args, stepFn.Span)
	if err != nil {
		m.rollback(snap)
		code, _ := ErrCodeOf(err)
		reason := RejectEvalError
		rel := false
		if code == ErrBudgetExceeded || code == ErrWorkExceeded || code == ErrMemoryExceeded || code == ErrCallDepthExceeded {
			reason = RejectBudgetExceeded
		} else if code == ErrEffectUnauthorized {
			reason = RejectUnauthorized
			rel = true // Pre-dispatch refusal: unused reservation rolled back cleanly!
		} else if code == "" {
			code = ErrInvalidInput
		}
		return makeReject(code, reason, err.Error(), "", "", ev.Epoch, rel, false, sess.budget.usage), nil
	}

	nextState, reply, err := m.extractStepOutput(out)
	if err != nil {
		m.rollback(snap)
		return makeReject(ErrInvalidOutput, RejectEvalError, err.Error(), "", "", ev.Epoch, false, false, sess.budget.usage), nil
	}
	if err := sess.budget.chargeOutput(nextState.ApproxBytes()+reply.Value.ApproxBytes(), stepFn.Span); err != nil {
		m.rollback(snap)
		return makeReject(ErrOutputBytesExceeded, RejectBudgetExceeded, err.Error(), "", "", ev.Epoch, false, false, sess.budget.usage), nil
	}
	if reply.Kind == ReplyFailed {
		m.rollback(snap)
		m.clockMS = stepClockMS
		return m.recordAccepted(ev, prevState, nil, reply, sess.compensations, sess.budget.usage), nil
	}

	m.clockMS = stepClockMS
	m.state = nextState
	return m.recordAccepted(ev, prevState, sess.emittedEffects, reply, sess.compensations, sess.budget.usage), nil
}

func evalTypesEqual(prog *ir.Program, a, b *ir.Type) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Kind == ir.TypeNamed && b.Kind == ir.TypeNamed && a.Name == b.Name {
		return true
	}
	ra := resolveNamed(prog, a)
	rb := resolveNamed(prog, b)
	if ra == nil || rb == nil {
		return false
	}
	if ra.Kind != rb.Kind || ra.NominalID != rb.NominalID || ra.Min != rb.Min || ra.Max != rb.Max || ra.MaxDepth != rb.MaxDepth ||
		ra.Scale != rb.Scale || ra.Precision != rb.Precision || ra.Rounding != rb.Rounding || ra.Unit != rb.Unit ||
		ra.Order != rb.Order || ra.EffectName != rb.EffectName || len(ra.Elems) != len(rb.Elems) ||
		len(ra.Fields) != len(rb.Fields) || len(ra.Variants) != len(rb.Variants) {
		return false
	}
	if !evalTypesEqual(prog, ra.Elem, rb.Elem) || !evalTypesEqual(prog, ra.Err, rb.Err) || !evalTypesEqual(prog, ra.Key, rb.Key) ||
		!evalTypesEqual(prog, ra.Priority, rb.Priority) || !evalTypesEqual(prog, ra.Msg, rb.Msg) || !evalTypesEqual(prog, ra.Reply, rb.Reply) {
		return false
	}
	for i := range ra.Elems {
		if !evalTypesEqual(prog, ra.Elems[i], rb.Elems[i]) {
			return false
		}
	}
	for i := range ra.Fields {
		if ra.Fields[i].Name != rb.Fields[i].Name || !evalTypesEqual(prog, ra.Fields[i].Type, rb.Fields[i].Type) {
			return false
		}
	}
	for i := range ra.Variants {
		if ra.Variants[i].Name != rb.Variants[i].Name || ra.Variants[i].Tag != rb.Variants[i].Tag || len(ra.Variants[i].Fields) != len(rb.Variants[i].Fields) {
			return false
		}
		for j := range ra.Variants[i].Fields {
			if ra.Variants[i].Fields[j].Name != rb.Variants[i].Fields[j].Name || !evalTypesEqual(prog, ra.Variants[i].Fields[j].Type, rb.Variants[i].Fields[j].Type) {
				return false
			}
		}
	}
	return true
}

func (m *Machine) makeBudgetParamValue(t *ir.Type, lim Limits) Value {
	rt := resolveNamed(m.prog, t)
	if rt == nil {
		return UnitVal()
	}
	var remCalls uint64
	if lim.MaxCalls > m.counters["effect_calls"] {
		remCalls = lim.MaxCalls - m.counters["effect_calls"]
	}
	mkNum := func(val uint64, ft *ir.Type) Value {
		rft := resolveNamed(m.prog, ft)
		if rft == nil {
			return UInt64Val(val)
		}
		switch rft.Kind {
		case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
			return UIntValWithKind(val, rft.Kind)
		case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
			return IntValWithKind(int64(val), rft.Kind)
		default:
			return UInt64Val(val)
		}
	}
	switch rt.Kind {
	case ir.TypeRecord:
		typeName := rt.Name
		if typeName == "" && t != nil && t.Kind == ir.TypeNamed {
			typeName = t.Name
		}
		fields := make([]NamedValue, 0, len(rt.Fields))
		for _, f := range rt.Fields {
			var fv Value
			switch f.Name {
			case "remaining_steps", "max_steps":
				fv = mkNum(lim.MaxSteps, f.Type)
			case "remaining_calls":
				fv = mkNum(remCalls, f.Type)
			case "max_calls":
				fv = mkNum(lim.MaxCalls, f.Type)
			case "max_alloc_bytes":
				fv = mkNum(lim.MaxAllocBytes, f.Type)
			case "max_output_bytes":
				fv = mkNum(lim.MaxOutputBytes, f.Type)
			case "max_pending_tickets":
				fv = mkNum(lim.MaxPendingTickets, f.Type)
			default:
				fv = mkNum(0, f.Type)
			}
			fields = append(fields, NamedValue{Name: f.Name, Value: fv})
		}
		return RecordVal(typeName, fields...)
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64, ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return mkNum(lim.MaxSteps, rt)
	default:
		return UnitVal()
	}
}

func (m *Machine) newStepSession(lim Limits, clockMS int64) *evalSession {
	sess := newEvalSession(m.prog, lim, &EvalOptions{
		Limits:       &lim,
		ClockMS:      clockMS,
		Capabilities: m.capabilities,
		ActorSystem:  m.actors,
	})
	sess.epoch = m.epoch
	sess.machine = m
	sess.replayMode = m.replayMode
	sess.nextOpSeq = m.nextOpSeq
	return sess
}

func (m *Machine) lookupContinuation(id string) *ir.ContinuationDecl {
	if m.spec == nil {
		return nil
	}
	for i := range m.spec.Continuations {
		if m.spec.Continuations[i].ID == id {
			return &m.spec.Continuations[i]
		}
	}
	return nil
}

func (m *Machine) extractStepOutput(out Value) (Value, Reply, error) {
	if out.Kind == ValResult {
		if !out.IsOk {
			return m.state.Clone(), Reply{Kind: ReplyFailed, Value: *out.Inner, Reason: out.Inner.String()}, nil
		}
		out = *out.Inner
	}
	if out.Kind == ValTuple && len(out.Elems) == 2 && m.spec.StateType != nil && resolveNamed(m.prog, m.spec.StateType).Kind != ir.TypeTuple {
		st, err := ValidateValue(m.prog, m.spec.StateType, out.Elems[0], "step.next_state", m.spec.Span)
		if err != nil {
			return Value{}, Reply{}, err
		}
		repVal := out.Elems[1]
		if m.spec.ReplyType != nil {
			rv, err := ValidateValue(m.prog, m.spec.ReplyType, repVal, "step.reply", m.spec.Span)
			if err != nil {
				return Value{}, Reply{}, err
			}
			repVal = rv
		}
		return st, Reply{Kind: ReplyTerminal, Value: repVal}, nil
	}
	if m.spec.StateType != nil {
		st, err := ValidateValue(m.prog, m.spec.StateType, out, "step.next_state", m.spec.Span)
		if err != nil {
			return Value{}, Reply{}, err
		}
		return st, Reply{Kind: ReplyProvisional}, nil
	}
	return out, Reply{Kind: ReplyProvisional}, nil
}

func (m *Machine) recordAccepted(ev AdmittedEvent, prevState Value, reqs []EffectRequest, reply Reply, comps []CompensationRecord, used Usage) Transition {
	m.counters["events_admitted"]++
	m.counters["steps_total"] += used.Steps
	evCopy := ev.Clone()
	m.lastEvent = &evCopy
	if ev.Seq > m.maxEventSeq {
		m.maxEventSeq = ev.Seq
	}
	tr := Transition{
		Accepted:      true,
		EventSeq:      ev.Seq,
		EventKind:     ev.Kind,
		PrevState:     prevState,
		NextState:     m.state.Clone(),
		Requests:      reqs,
		Reply:         reply,
		Compensations: comps,
		BudgetUsed:    used,
		Epoch:         m.epoch,
		ClockMS:       m.clockMS,
		StateDigest:   m.state.Digest(),
	}
	m.history = append(m.history, tr)
	return tr
}

// --- P2 Expression Evaluation Hooks (Perform, Checkpoint, Restore, Reconcile) ---

func (ev *evalSession) evalPerform(env *envFrame, e *ir.Expr) (Value, error) {
	ef := ev.prog.LookupEffect(e.Effect)
	if ef == nil {
		return Value{}, newErr(ErrScope, e.Span, "undeclared effect %q", e.Effect)
	}
	reqVal := UnitVal()
	reqExpr := e.Value
	if reqExpr == nil && len(e.Args) > 0 {
		reqExpr = e.Args[0]
	}
	if reqExpr != nil {
		v, err := ev.evalExpr(env, reqExpr)
		if err != nil {
			return Value{}, err
		}
		reqVal = v
	}
	if ef.RequestType != nil {
		nv, err := ValidateValue(ev.prog, ef.RequestType, reqVal, "perform."+ef.Name, e.Span)
		if err != nil {
			return Value{}, err
		}
		reqVal = nv
	}
	if ef.MaxRequestBytes > 0 && reqVal.ApproxBytes() > ef.MaxRequestBytes {
		return Value{}, newErr(ErrBoundsViolation, e.Span, "effect %q request size %d exceeds MaxRequestBytes %d", ef.Name, reqVal.ApproxBytes(), ef.MaxRequestBytes)
	}

	if err := ev.budget.chargeEffectCall(e.Span); err != nil {
		return Value{}, err
	}
	if ev.machine != nil {
		if ev.budget.limits.MaxCalls > 0 && ev.machine.counters["effect_calls"] >= ev.budget.limits.MaxCalls {
			return Value{}, newErr(ErrEffectLimitExceeded, e.Span, "effect calls reached MaxCalls limit %d", ev.budget.limits.MaxCalls)
		}
		if ef.MaxCalls > 0 && ev.machine.effectCallsByName[ef.Name] >= ef.MaxCalls {
			return Value{}, newErr(ErrEffectLimitExceeded, e.Span, "effect %q exceeded MaxCalls %d", ef.Name, ef.MaxCalls)
		}
		if ev.machine.spec.Checkpoint.PendingTicketsBound > 0 && ev.machine.ActivePendingCount() >= ev.machine.spec.Checkpoint.PendingTicketsBound {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "pending tickets bound %d reached", ev.machine.spec.Checkpoint.PendingTicketsBound)
		}
		if ev.budget.limits.MaxPendingTickets > 0 && ev.machine.ActivePendingCount() >= ev.budget.limits.MaxPendingTickets {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "pending tickets reached MaxPendingTickets limit %d", ev.budget.limits.MaxPendingTickets)
		}
	} else {
		if ef.MaxCalls > 0 && ev.effectCallCnt[ef.Name] >= ef.MaxCalls {
			return Value{}, newErr(ErrEffectLimitExceeded, e.Span, "effect %q exceeded MaxCalls %d", ef.Name, ef.MaxCalls)
		}
	}

	ev.nextOpSeq++
	if ev.machine != nil {
		ev.machine.nextOpSeq = ev.nextOpSeq
	}
	ticketID := fmt.Sprintf("tkt-%d-%d", ev.epoch, ev.nextOpSeq)
	opID := fmt.Sprintf("op-%s-%d-%d", ef.Name, ev.epoch, ev.nextOpSeq)
	deadline := ef.DeadlineMS
	if e.TimeoutMS > 0 && (deadline == 0 || e.TimeoutMS < deadline) {
		deadline = e.TimeoutMS
	}
	req := EffectRequest{
		TicketID:       ticketID,
		OperationID:    opID,
		Effect:         ef.Name,
		Capability:     ef.RequiredCapability,
		Request:        reqVal.Clone(),
		Epoch:          ev.epoch,
		Attempt:        1,
		Delivery:       ef.Delivery,
		Idempotent:     ef.Idempotent,
		DeadlineMS:     deadline,
		ContinuationID: e.ContinuationID,
	}

	if ev.machine != nil {
		allowed, reason := ev.machine.checkHostAuthority(ef.Name, ef.RequiredCapability, req)
		if !allowed {
			return Value{}, newErr(ErrEffectUnauthorized, e.Span, "effect %q refused before dispatch: %s", ef.Name, reason)
		}
		var caps []NamedValue
		for _, capName := range e.LiveCaptures {
			if b, ok := env.lookup(capName); ok {
				caps = append(caps, NamedValue{Name: capName, Value: b.val.Clone()})
			}
		}
		maxAtt := ef.Retry.MaxAttempts
		if maxAtt == 0 {
			maxAtt = 1
		}
		pt := &PendingTicket{
			TicketID:        ticketID,
			OperationID:     opID,
			Effect:          ef.Name,
			Capability:      ef.RequiredCapability,
			Request:         reqVal.Clone(),
			Epoch:           ev.epoch,
			Attempt:         1,
			MaxAttempts:     maxAtt,
			Delivery:        ef.Delivery,
			Idempotent:      ef.Idempotent,
			DeadlineMS:      deadline,
			CreatedAtMS:     ev.clockMS,
			Status:          TicketPendingIntent,
			ReservationHeld: true,
			ContinuationID:  e.ContinuationID,
			LiveCaptures:    caps,
		}
		ev.machine.tickets[ticketID] = pt
		ev.machine.ticketOrder = append(ev.machine.ticketOrder, ticketID)
		ev.machine.effectCallsByName[ef.Name]++
		ev.machine.counters["effect_calls"]++
		ev.machine.counters["reservations_held"]++
		ev.emittedEffects = append(ev.emittedEffects, req)

		// Inside a P2 Machine step, external effects never execute inline before
		// commit (even if an EffectStub is attached to the session): every perform
		// records a pending intent and returns a Ticket value, and emitted
		// EffectRequests become visible only in Transition.Requests after commit.
		return TicketVal(ticketID, opID, ef.Name, ev.epoch), nil
	}

	if !ev.hasCapability(ef.RequiredCapability) {
		return Value{}, newErr(ErrEffectUnauthorized, e.Span, "effect %q requires host capability %q", ef.Name, ef.RequiredCapability)
	}
	ev.effectCallCnt[ef.Name]++
	ev.emittedEffects = append(ev.emittedEffects, req)
	if rt := resolveNamed(ev.prog, e.Type); rt != nil && rt.Kind == ir.TypeTicket {
		return TicketVal(ticketID, opID, ef.Name, ev.epoch), nil
	}
	if !ev.replayMode && ev.effectStub != nil {
		resVal, err := ev.effectStub(req)
		if err != nil {
			return Value{}, err
		}
		if ef.ResultType != nil {
			resVal, err = ValidateValue(ev.prog, ef.ResultType, resVal, "effect_result."+ef.Name, e.Span)
			if err != nil {
				return Value{}, err
			}
		}
		if ef.MaxResultBytes > 0 && resVal.ApproxBytes() > ef.MaxResultBytes {
			return Value{}, newErr(ErrBoundsViolation, e.Span, "effect %q result bytes %d exceeds MaxResultBytes %d", ef.Name, resVal.ApproxBytes(), ef.MaxResultBytes)
		}
		return resVal, nil
	}
	return Value{}, newErr(ErrDeliveryUncertain, e.Span, "effect %q requires host executor or state-machine suspension", ef.Name)
}

func (ev *evalSession) evalCheckpointExpr(env *envFrame, e *ir.Expr) (Value, error) {
	stateVal, err := ev.evalExpr(env, e.Value)
	if err != nil {
		return Value{}, err
	}
	cp := Checkpoint{
		Schema:      CheckpointSchemaVersion,
		Module:      ev.prog.Module,
		State:       stateVal.Clone(),
		Epoch:       ev.epoch,
		ClockMS:     ev.clockMS,
		VersionPins: ComputeVersionPins(ev.prog),
	}
	if ev.machine != nil && e.IncludePending {
		cp.PendingTickets = ev.machine.PendingTickets()
	}
	dig, err := computeCheckpointDigest(cp)
	if err != nil {
		return Value{}, newErr(ErrCheckpointInvalid, e.Span, "checkpoint digest failed: %v", err)
	}
	cp.CheckpointDigest = dig
	raw, err := json.Marshal(cp)
	if err != nil {
		return Value{}, newErr(ErrCheckpointInvalid, e.Span, "checkpoint marshal failed: %v", err)
	}
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isResult {
		okRT = resolveNamed(ev.prog, outRT.Elem)
	}
	var ret Value
	switch {
	case okRT == nil || okRT.Kind == ir.TypeUnit:
		ret = UnitVal()
	case okRT.Kind == ir.TypeBytes:
		if okRT.Max > 0 && uint64(len(raw)) > okRT.Max {
			if isResult {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrBoundsViolation, "checkpoint exceeds Bytes max")), nil
			}
			return Value{}, newErr(ErrBoundsViolation, e.Span, "checkpoint bytes %d exceeds max %d", len(raw), okRT.Max)
		}
		ret = BytesVal(raw)
	default:
		ret = stateVal.Clone()
	}
	if isResult {
		return ResultOk(ret), nil
	}
	return ret, nil
}

func (ev *evalSession) evalRestoreExpr(env *envFrame, e *ir.Expr) (Value, error) {
	inVal, err := ev.evalExpr(env, e.Value)
	if err != nil {
		return Value{}, err
	}
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	targetT := e.Type
	if isResult {
		targetT = outRT.Elem
	}

	failRestore := func(code ErrCode, msg string) (Value, error) {
		if isResult {
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, code, msg)), nil
		}
		return Value{}, newErr(code, e.Span, "%s", msg)
	}

	var raw []byte
	switch inVal.Kind {
	case ValBytes:
		raw = inVal.BytesVal
	case ValString:
		raw = []byte(inVal.StrVal)
	case ValRecord:
		nv, err := ValidateValue(ev.prog, targetT, inVal, "restore", e.Span)
		if err != nil {
			return failRestore(ErrCheckpointInvalid, err.Error())
		}
		if isResult {
			return ResultOk(nv), nil
		}
		return nv, nil
	default:
		return failRestore(ErrCheckpointInvalid, fmt.Sprintf("unsupported restore input kind %s", inVal.Kind))
	}

	var cp Checkpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return failRestore(ErrCheckpointInvalid, fmt.Sprintf("invalid checkpoint JSON: %v", err))
	}
	if cp.Schema != CheckpointSchemaVersion {
		return failRestore(ErrCheckpointInvalid, fmt.Sprintf("unsupported checkpoint schema %q (expected %q)", cp.Schema, CheckpointSchemaVersion))
	}
	if cp.CheckpointDigest == "" {
		return failRestore(ErrCheckpointInvalid, "checkpoint missing required CheckpointDigest")
	}
	want, err := computeCheckpointDigest(cp)
	if err != nil || want != cp.CheckpointDigest {
		return failRestore(ErrCheckpointInvalid, "checkpoint digest verification failed")
	}
	expectedPins := ComputeVersionPins(ev.prog)
	if e.ExpectedPins != nil {
		expectedPins = *e.ExpectedPins
	}
	if diffs := CheckVersionPins(cp.VersionPins, expectedPins); len(diffs) > 0 {
		return failRestore(ErrPinMismatch, "checkpoint pin mismatch: "+strings.Join(diffs, "; "))
	}
	nv, err := ValidateValue(ev.prog, targetT, cp.State, "restore.state", e.Span)
	if err != nil {
		return failRestore(ErrCheckpointInvalid, err.Error())
	}
	if isResult {
		return ResultOk(nv), nil
	}
	return nv, nil
}

func (ev *evalSession) evalReconcileExpr(env *envFrame, e *ir.Expr) (Value, error) {
	tktVal, err := ev.evalExpr(env, e.Target)
	if err != nil {
		return Value{}, err
	}
	opVal, err := ev.evalExpr(env, e.Value)
	if err != nil {
		return Value{}, err
	}
	opID := opVal.StrVal
	if opVal.Kind == ValBytes {
		opID = string(opVal.BytesVal)
	} else if opVal.Kind == ValUInt {
		opID = fmt.Sprintf("%d", opVal.UintVal)
	}

	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isResult {
		okRT = resolveNamed(ev.prog, outRT.Elem)
	}
	wantOpt := okRT != nil && okRT.Kind == ir.TypeOption

	if ev.machine == nil {
		if isResult {
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrDeliveryUncertain, "reconcile requires machine state")), nil
		}
		return Value{}, newErr(ErrDeliveryUncertain, e.Span, "reconcile requires active state machine")
	}
	pt, ok := ev.machine.lookupTicket(tktVal.TicketID, opID)
	if !ok {
		if isResult {
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrTicketNotFound, "ticket not found")), nil
		}
		return Value{}, newErr(ErrTicketNotFound, e.Span, "reconcile ticket %q (op %q) not found", tktVal.TicketID, opID)
	}
	if pt.OperationID != opID && opID != "" {
		if isResult {
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrInvalidInput, "operation ID mismatch")), nil
		}
		return Value{}, newErr(ErrInvalidInput, e.Span, "reconcile operation ID %q mismatches ticket op %q", opID, pt.OperationID)
	}
	if pt.Status == TicketSettled && pt.Result != nil {
		val := pt.Result.Clone()
		if wantOpt {
			val = OptionSome(val)
		}
		if isResult {
			return ResultOk(val), nil
		}
		return val, nil
	}
	if wantOpt {
		if isResult {
			return ResultOk(OptionNone()), nil
		}
		return OptionNone(), nil
	}
	if isResult {
		return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrDeliveryUncertain, fmt.Sprintf("ticket %s still %s", pt.TicketID, pt.Status))), nil
	}
	return Value{}, newErr(ErrDeliveryUncertain, e.Span, "ticket %s still %s; cannot reconcile result", pt.TicketID, pt.Status)
}
