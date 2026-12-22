package eval

import (
	"fmt"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// OrchestrationEvent records one observable deterministic P3 orchestration event
// (arrival order, winner, cancelled branches, late ignored answers, retries, deadlines).
type OrchestrationEvent struct {
	ClockMS  int64  `json:"clock_ms"`
	Kind     string `json:"kind"` // select_winner, race_winner, branch_cancelled, quorum_reached, quorum_late_ignored, deadline_exceeded, retry_backoff, cancel, compensate
	Branch   string `json:"branch,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Attempt  uint64 `json:"attempt,omitempty"`
	Observed int    `json:"observed,omitempty"`
}

// ScheduledOutcome provides deterministic arrival timing and optional injected result/failure
// for testing/replaying P3 Race, Quorum, Select, and Deadline expressions.
type ScheduledOutcome struct {
	ArrivalMS int64  `json:"arrival_ms"`
	HasValue  bool   `json:"has_value,omitempty"`
	Value     Value  `json:"value,omitempty"`
	FailErr   string `json:"fail_err,omitempty"`
}

// OrchestrationSchedule supplies deterministic arrival order and simulated ticket outcomes
// without wall-clock nondeterminism or background goroutines.
type OrchestrationSchedule struct {
	BranchArrivals map[string]ScheduledOutcome `json:"branch_arrivals,omitempty"`
	TicketOutcomes map[string]ScheduledOutcome `json:"ticket_outcomes,omitempty"`
}

func (ev *evalSession) recordOrch(kind, branch, detail string, attempt uint64, observed int) {
	ev.orchEvents = append(ev.orchEvents, OrchestrationEvent{
		ClockMS:  ev.clockMS,
		Kind:     kind,
		Branch:   branch,
		Detail:   detail,
		Attempt:  attempt,
		Observed: observed,
	})
}

func (ev *evalSession) ensureActors() (*ActorSystem, error) {
	if ev.actors != nil {
		return ev.actors, nil
	}
	as, err := NewActorSystem(ev.prog, &ActorSystemOptions{
		Limits:       &ev.budget.limits,
		ClockMS:      ev.clockMS,
		Capabilities: ev.capabilities,
		EffectStub:   ev.effectStub,
		ReplayMode:   ev.replayMode,
	})
	if err != nil {
		return nil, err
	}
	ev.actors = as
	return as, nil
}

func (ev *evalSession) evalOrchestration(env *envFrame, e *ir.Expr) (Value, error) {
	switch e.Kind {
	case ir.ExprSpawn:
		as, err := ev.ensureActors()
		if err != nil {
			return Value{}, err
		}
		var initOverride *Value
		if e.Init != nil {
			iv, err := ev.evalExpr(env, e.Init)
			if err != nil {
				return Value{}, err
			}
			initOverride = &iv
		}
		ref, err := as.Spawn(e.Actor, initOverride, e.Budget)
		if err != nil {
			return Value{}, err
		}
		ev.recordOrch("spawn", e.Actor, ref.ActorID, 0, 0)
		return ref, nil

	case ir.ExprSend:
		return ev.evalSendExpr(env, e)

	case ir.ExprAsk:
		return ev.evalAskExpr(env, e)

	case ir.ExprSelect:
		return ev.evalSelectExpr(env, e)

	case ir.ExprRace:
		return ev.evalRaceExpr(env, e)

	case ir.ExprJoin:
		return ev.evalJoinExpr(env, e)

	case ir.ExprQuorum:
		return ev.evalQuorumExpr(env, e)

	case ir.ExprDeadline:
		return ev.evalDeadlineExpr(env, e)

	case ir.ExprRetry:
		return ev.evalRetryExpr(env, e)

	case ir.ExprCompensate:
		return ev.evalCompensateExpr(env, e)

	case ir.ExprCancel:
		return ev.evalCancelExpr(env, e)

	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unsupported orchestration expr %q", e.Kind)
	}
}

func (ev *evalSession) evalSendExpr(env *envFrame, e *ir.Expr) (Value, error) {
	target, err := ev.evalExpr(env, e.Target)
	if err != nil {
		return Value{}, err
	}
	msg, err := ev.evalExpr(env, e.Value)
	if err != nil {
		return Value{}, err
	}
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult

	as, err := ev.ensureActors()
	if err != nil {
		return Value{}, err
	}
	switch target.Kind {
	case ValActorRef:
		err = as.Send("eval", target, e.Name, msg)
	case ValChannel:
		err = as.SendChannel(target.ChannelID, msg)
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "send target must be ActorRef or Channel, got %s", target.Kind)
	}
	if err != nil {
		if isResult {
			code, _ := ErrCodeOf(err)
			if code == "" {
				code = ErrActorBackpressure
			}
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, code, err.Error())), nil
		}
		return Value{}, err
	}
	if isResult {
		return ResultOk(UnitVal()), nil
	}
	return UnitVal(), nil
}

func (ev *evalSession) evalAskExpr(env *envFrame, e *ir.Expr) (Value, error) {
	target, err := ev.evalExpr(env, e.Target)
	if err != nil {
		return Value{}, err
	}
	msg, err := ev.evalExpr(env, e.Value)
	if err != nil {
		return Value{}, err
	}
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult

	as, err := ev.ensureActors()
	if err != nil {
		return Value{}, err
	}
	reply, err := as.Ask("eval", target, e.Name, msg, e.TimeoutMS)
	if err != nil {
		if isResult {
			code, _ := ErrCodeOf(err)
			if code == "" {
				code = ErrCancelled
			}
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, code, err.Error())), nil
		}
		return Value{}, err
	}
	if isResult {
		return ResultOk(reply), nil
	}
	return reply, nil
}

func snapshotEnvConsumed(env *envFrame) map[*runtimeBinding]bool {
	snap := make(map[*runtimeBinding]bool)
	for cur := env; cur != nil; cur = cur.parent {
		for _, b := range cur.vars {
			snap[b] = b.consumed
		}
	}
	return snap
}

func restoreEnvConsumed(snap map[*runtimeBinding]bool) {
	for b, c := range snap {
		b.consumed = c
	}
}

func (ev *evalSession) evalSelectExpr(env *envFrame, e *ir.Expr) (Value, error) {
	type readyArm struct {
		index    int
		arm      ir.SelectArm
		payload  Value
		arrival  int64
		consumed map[*runtimeBinding]bool
	}
	var ready []readyArm
	initConsumed := snapshotEnvConsumed(env)

	for i, arm := range e.SelectArms {
		restoreEnvConsumed(initConsumed)
		src, err := ev.evalExpr(env, arm.Source)
		if err != nil {
			restoreEnvConsumed(initConsumed)
			return Value{}, err
		}
		payload, ok, arrival := ev.pollSelectSource(src)
		if !ok {
			continue
		}
		armEnv := newEnvFrame(env)
		if arm.BindVar != "" {
			armEnv.define(arm.BindVar, payload.Clone(), nil, false, arm.Span)
		}
		if arm.Guard != nil {
			gv, err := ev.evalExpr(armEnv, arm.Guard)
			if err != nil {
				restoreEnvConsumed(initConsumed)
				return Value{}, err
			}
			if gv.Kind != ValBool || !gv.BoolVal {
				continue
			}
		}
		ready = append(ready, readyArm{index: i, arm: arm, payload: payload, arrival: arrival, consumed: snapshotEnvConsumed(env)})
	}

	if len(ready) == 0 {
		restoreEnvConsumed(initConsumed)
		if e.Else != nil {
			ev.recordOrch("select_else", "", "no_ready_arm", 0, 0)
			return ev.evalExpr(newEnvFrame(env), e.Else)
		}
		return Value{}, newErr(ErrSelectEmpty, e.Span, "select has no ready arm and no else branch")
	}

	// Deterministic tie-breaking: earliest arrival time, then TieBreak policy ("name" or declaration order).
	sort.SliceStable(ready, func(i, j int) bool {
		if ready[i].arrival != ready[j].arrival {
			return ready[i].arrival < ready[j].arrival
		}
		if e.TieBreak == "name" {
			return ready[i].arm.Name < ready[j].arm.Name
		}
		return ready[i].index < ready[j].index
	})

	win := ready[0]
	restoreEnvConsumed(win.consumed)
	if win.arrival > ev.clockMS {
		ev.clockMS = win.arrival
	}
	ev.recordOrch("select_winner", win.arm.Name, fmt.Sprintf("arm_index=%d", win.index), 0, win.index)

	winEnv := newEnvFrame(env)
	if win.arm.BindVar != "" {
		winEnv.define(win.arm.BindVar, win.payload.Clone(), nil, false, win.arm.Span)
	}
	return ev.evalExpr(winEnv, win.arm.Body)
}

func (ev *evalSession) pollSelectSource(src Value) (Value, bool, int64) {
	switch src.Kind {
	case ValChannel:
		if ev.actors != nil {
			if v, ok := ev.actors.RecvChannel(src.ChannelID); ok {
				return v, true, ev.clockMS
			}
		}
		return Value{}, false, 0
	case ValTicket:
		if ev.schedule != nil {
			if so, ok := ev.schedule.TicketOutcomes[src.TicketID]; ok && so.HasValue {
				return so.Value.Clone(), true, so.ArrivalMS
			}
		}
		if ev.machine != nil {
			if pt, ok := ev.machine.tickets[src.TicketID]; ok && pt.Status == TicketSettled && pt.Result != nil {
				return pt.Result.Clone(), true, ev.clockMS
			}
		}
		if ev.actors != nil {
			if tkt, ok := ev.actors.tickets[src.TicketID]; ok && tkt.Status == TicketSettled && tkt.Reply != nil {
				return tkt.Reply.Clone(), true, ev.clockMS
			}
		}
		return Value{}, false, 0
	case ValActorRef:
		if ev.actors != nil {
			if inst, ok := ev.actors.actors[src.ActorID]; ok && inst.Alive && len(inst.Mailbox) > 0 {
				res, err := ev.actors.ProcessNext(src.ActorID)
				if err == nil && res.Processed {
					return res.Reply, true, ev.clockMS
				}
			}
		}
		return Value{}, false, 0
	default:
		return Value{}, false, 0
	}
}

type orderedBranch struct {
	index   int
	branch  ir.ConcurrentBranch
	arrival int64
	hasSch  bool
	sched   ScheduledOutcome
}

func (ev *evalSession) orderBranches(branches []ir.ConcurrentBranch, tieBreak string) []orderedBranch {
	out := make([]orderedBranch, len(branches))
	for i, br := range branches {
		ob := orderedBranch{index: i, branch: br, arrival: ev.clockMS}
		if ev.schedule != nil {
			if sc, ok := ev.schedule.BranchArrivals[br.Name]; ok {
				ob.hasSch = true
				ob.sched = sc
				ob.arrival = sc.ArrivalMS
			}
		}
		out[i] = ob
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].arrival != out[j].arrival {
			return out[i].arrival < out[j].arrival
		}
		if tieBreak == "name" {
			return out[i].branch.Name < out[j].branch.Name
		}
		return out[i].index < out[j].index
	})
	return out
}

func (ev *evalSession) evalScheduledBranch(env *envFrame, ob orderedBranch) (Value, error) {
	if ob.hasSch {
		if ob.sched.ArrivalMS > ev.clockMS {
			ev.clockMS = ob.sched.ArrivalMS
		}
		if err := ev.checkDeadline(ob.branch.Span); err != nil {
			return Value{}, err
		}
		if ob.sched.FailErr != "" {
			return Value{}, newErr(ErrCancelled, ob.branch.Span, "branch %q failed: %s", ob.branch.Name, ob.sched.FailErr)
		}
		if ob.sched.HasValue {
			return ob.sched.Value.Clone(), nil
		}
	}
	return ev.evalExpr(newEnvFrame(env), ob.branch.Expr)
}

func (ev *evalSession) evalRaceExpr(env *envFrame, e *ir.Expr) (Value, error) {
	ordered := ev.orderBranches(e.Branches, e.TieBreak)
	var lastErr error
	for idx, ob := range ordered {
		v, err := ev.evalScheduledBranch(env, ob)
		if err != nil {
			lastErr = err
			continue
		}
		ev.recordOrch("race_winner", ob.branch.Name, fmt.Sprintf("index=%d", ob.index), 0, idx)
		// Cancel all remaining losing branches deterministically.
		for j := idx + 1; j < len(ordered); j++ {
			ev.recordOrch("branch_cancelled", ordered[j].branch.Name, "race_lost", 0, j)
		}
		return v, nil
	}
	if lastErr != nil {
		return Value{}, lastErr
	}
	return Value{}, newErr(ErrRaceFailed, e.Span, "all %d race branches failed", len(e.Branches))
}

func (ev *evalSession) evalJoinExpr(env *envFrame, e *ir.Expr) (Value, error) {
	results := make([]Value, len(e.Branches))
	for i, br := range e.Branches {
		ob := orderedBranch{index: i, branch: br, arrival: ev.clockMS}
		if ev.schedule != nil {
			if sc, ok := ev.schedule.BranchArrivals[br.Name]; ok {
				ob.hasSch = true
				ob.sched = sc
				ob.arrival = sc.ArrivalMS
			}
		}
		v, err := ev.evalScheduledBranch(env, ob)
		if err != nil {
			// Cancel remaining siblings on failure.
			for j := i + 1; j < len(e.Branches); j++ {
				ev.recordOrch("branch_cancelled", e.Branches[j].Name, "join_sibling_failed", 0, j)
			}
			return Value{}, err
		}
		results[i] = v
	}
	if rt := resolveNamed(ev.prog, e.Type); rt != nil && rt.Kind == ir.TypeSeq {
		return Value{Kind: ValSeq, Cap: rt.Max, Elems: results}, nil
	}
	return TupleVal(results...), nil
}

func (ev *evalSession) evalQuorumExpr(env *envFrame, e *ir.Expr) (Value, error) {
	ordered := ev.orderBranches(e.Branches, e.TieBreak)
	outRT := resolveNamed(ev.prog, e.Type)
	isResult := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isResult {
		okRT = resolveNamed(ev.prog, outRT.Elem)
	}
	capLim := uint64(len(e.Branches))
	if okRT != nil && okRT.Kind == ir.TypeSeq && okRT.Max > 0 {
		capLim = okRT.Max
	}

	latePolicy := e.LatePolicy
	if latePolicy == "" {
		latePolicy = "cancel"
	}

	var collected []Value
	var failures []string

	for idx, ob := range ordered {
		// Once quorum K is reached, enforce LatePolicy on remaining branches!
		if uint64(len(collected)) >= e.Quorum {
			switch latePolicy {
			case "drain":
				if uint64(len(collected)) >= capLim {
					ev.recordOrch("quorum_late_ignored", ob.branch.Name, "capacity_cap", 0, idx)
					continue
				}
				v, err := ev.evalScheduledBranch(env, ob)
				if err == nil {
					collected = append(collected, v)
				}
				continue
			case "ignore":
				ev.recordOrch("quorum_late_ignored", ob.branch.Name, "late_after_quorum", 0, idx)
				continue
			default: // "cancel"
				ev.recordOrch("branch_cancelled", ob.branch.Name, "quorum_reached", 0, idx)
				continue
			}
		}

		v, err := ev.evalScheduledBranch(env, ob)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", ob.branch.Name, err))
			continue
		}
		collected = append(collected, v)
		if uint64(len(collected)) == e.Quorum {
			ev.recordOrch("quorum_reached", ob.branch.Name, fmt.Sprintf("k=%d/%d", e.Quorum, len(e.Branches)), 0, idx)
		}
	}

	if uint64(len(collected)) < e.Quorum {
		msg := fmt.Sprintf("quorum K=%d/%d failed (got %d successes, %d failures: %v)", e.Quorum, len(e.Branches), len(collected), len(failures), failures)
		if isResult {
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrQuorumFailed, msg)), nil
		}
		return Value{}, newErr(ErrQuorumFailed, e.Span, "%s", msg)
	}

	seqVal := Value{Kind: ValSeq, Cap: capLim, Elems: collected}
	if err := ev.budget.chargeAlloc(seqVal.ApproxBytes(), e.Span); err != nil {
		return Value{}, err
	}
	if isResult {
		return ResultOk(seqVal), nil
	}
	return seqVal, nil
}

func (ev *evalSession) evalDeadlineExpr(env *envFrame, e *ir.Expr) (Value, error) {
	dv, err := ev.evalExpr(env, e.Value)
	if err != nil {
		return Value{}, err
	}
	var newDeadlineMS int64
	switch dv.Kind {
	case ValDuration:
		ms, err := convertTimeUnit(dv.IntVal, dv.TimeUnit, ir.TimeMS, e.Value.Span)
		if err != nil {
			return Value{}, err
		}
		newDeadlineMS = ev.clockMS + ms
	case ValTimestamp:
		ms, err := convertTimeUnit(dv.IntVal, dv.TimeUnit, ir.TimeMS, e.Value.Span)
		if err != nil {
			return Value{}, err
		}
		newDeadlineMS = ms
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Value.Span, "deadline value must be Duration or Timestamp, got %s", dv.Kind)
	}

	prevHas, prevDL := ev.hasDeadline, ev.deadlineMS
	if !prevHas || newDeadlineMS < prevDL {
		ev.hasDeadline = true
		ev.deadlineMS = newDeadlineMS
	}
	defer func() {
		ev.hasDeadline = prevHas
		ev.deadlineMS = prevDL
	}()

	val, err := ev.evalExpr(newEnvFrame(env), e.Body)
	if err != nil {
		if code, ok := ErrCodeOf(err); ok && code == ErrDeadlineExceeded {
			ev.recordOrch("deadline_exceeded", "", fmt.Sprintf("clock=%dms deadline=%dms", ev.clockMS, newDeadlineMS), 0, 0)
			if e.Else != nil {
				// Restore parent deadline before evaluating timeout Else fallback.
				ev.hasDeadline = prevHas
				ev.deadlineMS = prevDL
				return ev.evalExpr(newEnvFrame(env), e.Else)
			}
			if rt := resolveNamed(ev.prog, e.Type); rt != nil {
				if rt.Kind == ir.TypeOption {
					return OptionNone(), nil
				}
				if rt.Kind == ir.TypeResult {
					return ResultErr(makeErrorValue(ev.prog, rt.Err, ErrDeadlineExceeded, err.Error())), nil
				}
			}
		}
		return Value{}, err
	}
	if e.Else == nil {
		if rt := resolveNamed(ev.prog, e.Type); rt != nil {
			if rt.Kind == ir.TypeOption && val.Kind != ValOption {
				return OptionSome(val), nil
			}
			if rt.Kind == ir.TypeResult && val.Kind != ValResult {
				return ResultOk(val), nil
			}
		}
	}
	return val, nil
}

func computeBackoffMS(p *ir.RetryPolicy, attempt uint64) uint64 {
	if p == nil || p.InitialBackoffMS == 0 {
		return 0
	}
	var delay uint64
	switch p.Backoff {
	case ir.BackoffLinear:
		delay = p.InitialBackoffMS * attempt
	case ir.BackoffExponential:
		shift := attempt - 1
		if shift > 30 {
			shift = 30
		}
		delay = p.InitialBackoffMS << shift
	default: // BackoffFixed or empty
		delay = p.InitialBackoffMS
	}
	if p.MaxBackoffMS > 0 && delay > p.MaxBackoffMS {
		delay = p.MaxBackoffMS
	}
	return delay
}

func isRetryableMsg(policy *ir.RetryPolicy, msg string) bool {
	if policy == nil || len(policy.RetryableErrors) == 0 {
		return true
	}
	for _, r := range policy.RetryableErrors {
		if r == msg || r == "*" {
			return true
		}
	}
	return false
}

func (ev *evalSession) evalRetryExpr(env *envFrame, e *ir.Expr) (Value, error) {
	pol := e.RetryPolicy
	if pol == nil || pol.MaxAttempts == 0 {
		return Value{}, newErr(ErrBoundsViolation, e.Span, "retry requires positive MaxAttempts")
	}
	if pol.MaxAttempts > 1 && !pol.IdempotentOnly {
		return Value{}, newErr(ErrDeliveryUncertain, e.Span, "retry with MaxAttempts=%d requires IdempotentOnly=true", pol.MaxAttempts)
	}

	var lastVal Value
	var lastErr error
	for attempt := uint64(1); attempt <= pol.MaxAttempts; attempt++ {
		if err := ev.checkDeadline(e.Span); err != nil {
			return Value{}, err
		}
		ev.pushCompScope()
		v, err := ev.evalExpr(newEnvFrame(env), e.Body)
		if err == nil {
			if v.Kind == ValResult && !v.IsOk {
				ev.popCompScope(true, "retry_attempt_err")
				lastVal = v
				errKey := ""
				if v.Inner != nil {
					if v.Inner.Kind == ValString {
						errKey = v.Inner.StrVal
					} else {
						errKey = v.Inner.String()
					}
				}
				if attempt < pol.MaxAttempts && isRetryableMsg(pol, errKey) {
					backoff := computeBackoffMS(pol, attempt)
					ev.clockMS += int64(backoff)
					if ev.actors != nil {
						ev.actors.AdvanceClock(int64(backoff))
					}
					ev.recordOrch("retry_backoff", "", fmt.Sprintf("err=%s backoff=%dms", errKey, backoff), attempt, 0)
					continue
				}
				return v, nil
			}
			ev.popCompScope(false, "")
			return v, nil
		}
		if _, isCtrl := err.(*ctrlSignal); isCtrl {
			ev.popCompScope(false, "")
			return Value{}, err
		}
		ev.popCompScope(true, err.Error())
		lastErr = err
		code, _ := ErrCodeOf(err)
		if code == ErrBudgetExceeded || code == ErrWorkExceeded || code == ErrMemoryExceeded || code == ErrDeadlineExceeded || code == ErrCancelled {
			return Value{}, err
		}
		if attempt < pol.MaxAttempts && isRetryableMsg(pol, string(code)) {
			backoff := computeBackoffMS(pol, attempt)
			ev.clockMS += int64(backoff)
			if ev.actors != nil {
				ev.actors.AdvanceClock(int64(backoff))
			}
			ev.recordOrch("retry_backoff", "", fmt.Sprintf("code=%s backoff=%dms", code, backoff), attempt, 0)
			continue
		}
		return Value{}, err
	}
	if lastErr != nil {
		return Value{}, lastErr
	}
	return lastVal, nil
}

func (ev *evalSession) evalCompensateExpr(env *envFrame, e *ir.Expr) (Value, error) {
	var arg Value
	hasArg := false
	if e.CompArg != nil {
		v, err := ev.evalExpr(env, e.CompArg)
		if err != nil {
			return Value{}, err
		}
		arg = v
		hasArg = true
	}
	dc := deferredComp{
		compensator: e.Compensator,
		arg:         arg,
		hasArg:      hasArg,
		span:        e.Span,
	}
	// Register on enclosing scope so later sibling/parent failure also compensates this action in LIFO order.
	ev.registerDefer(dc)

	val, err := ev.evalExpr(env, e.Value)
	if err != nil {
		if _, isCtrl := err.(*ctrlSignal); !isCtrl {
			ev.recordOrch("compensate", e.Compensator, err.Error(), 0, 0)
			return Value{}, err
		}
		return Value{}, err
	}
	return val, nil
}

func (ev *evalSession) removeEmittedEffect(ticketID string) {
	if ticketID == "" || len(ev.emittedEffects) == 0 {
		return
	}
	kept := ev.emittedEffects[:0]
	for _, req := range ev.emittedEffects {
		if req.TicketID != ticketID {
			kept = append(kept, req)
		}
	}
	ev.emittedEffects = kept
}

func (ev *evalSession) evalCancelExpr(env *envFrame, e *ir.Expr) (Value, error) {
	target, err := ev.evalExpr(env, e.Target)
	if err != nil {
		return Value{}, err
	}
	reason := e.Reason
	if reason == "" {
		reason = "explicit_cancel"
	}
	switch target.Kind {
	case ValTicket:
		if ev.machine != nil {
			if pt, ok := ev.machine.lookupTicket(target.TicketID, target.OperationID); ok {
				if pt.Status != TicketSettled {
					if pt.Status == TicketPendingIntent {
						ev.removeEmittedEffect(pt.TicketID)
						if pt.ReservationHeld {
							ev.machine.releaseUnspentReservation(pt)
						}
					}
					pt.Status = TicketCancelled
					pt.CancelReason = reason
				}
			}
		} else {
			ev.removeEmittedEffect(target.TicketID)
		}
		if ev.actors != nil {
			_ = ev.actors.CancelTicket(target.TicketID, reason)
		}
		ev.recordOrch("cancel", target.TicketID, reason, 0, 0)
		return UnitVal(), nil
	case ValActorRef:
		if ev.actors != nil {
			ev.actors.stopActor(target.ActorID, reason)
		}
		ev.recordOrch("cancel", target.ActorID, reason, 0, 0)
		return UnitVal(), nil
	case ValContinuation:
		if ev.machine != nil {
			for _, pt := range ev.machine.tickets {
				if pt.ContinuationID == target.ContinuationID && isActiveTicketStatus(pt.Status) {
					if pt.Status == TicketPendingIntent {
						ev.removeEmittedEffect(pt.TicketID)
						if pt.ReservationHeld {
							ev.machine.releaseUnspentReservation(pt)
						}
					}
					pt.Status = TicketCancelled
					pt.CancelReason = reason
				}
			}
		}
		ev.recordOrch("cancel", target.ContinuationID, reason, 0, 0)
		return UnitVal(), nil
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "cancel requires Ticket, ActorRef, or Continuation, got %s", target.Kind)
	}
}
