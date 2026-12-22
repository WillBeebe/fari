package emitgo

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (e *emitter) emitP2AndP3() {
	if len(e.prog.Effects) > 0 || e.prog.StateMachine != nil || len(e.prog.Actors) > 0 || len(e.prog.Supervisors) > 0 {
		e.needsP2P3Runtime = true
	}
	if len(e.prog.Effects) > 0 {
		e.emitEffectsTableAndHost()
	}
	if e.prog.StateMachine != nil {
		e.emitStateMachine()
	}
	for i := range e.prog.Actors {
		e.emitActorDecl(&e.prog.Actors[i])
	}
	for i := range e.prog.Supervisors {
		e.emitSupervisorDecl(&e.prog.Supervisors[i])
	}
}

func (e *emitter) emitEffectsTableAndHost() {
	f5ctx := e.useImport("f5ctx", "context")
	f5json := e.useImport("f5json", "encoding/json")
	f5fmt := e.useImport("f5fmt", "fmt")

	var b strings.Builder
	b.WriteString("var f5EffectSpecs = map[string]F5EffectSpec{\n")
	for _, ef := range e.prog.Effects {
		fmt.Fprintf(&b, "\t%q: {Name: %q, Capability: %q, MaxCalls: %d, MaxRequestBytes: %d, MaxResultBytes: %d, DeadlineMS: %d, Delivery: %q, Idempotent: %v, MaxAttempts: %d, InitBackoffMS: %d, MaxBackoffMS: %d, Backoff: %q},\n",
			ef.Name, ef.Name, ef.RequiredCapability, ef.MaxCalls, ef.MaxRequestBytes, ef.MaxResultBytes, ef.DeadlineMS,
			string(ef.Delivery), ef.Idempotent, ef.Retry.MaxAttempts, ef.Retry.InitialBackoffMS, ef.Retry.MaxBackoffMS, string(ef.Retry.Backoff))
	}
	b.WriteString("}\n\n")

	b.WriteString("type F5EffectHandlers struct {\n")
	for _, ef := range e.prog.Effects {
		reqGo := e.goType(ef.RequestType)
		resGo := e.goType(ef.ResultType)
		fnField := "On" + toExportedIdent(ef.Name)
		fmt.Fprintf(&b, "\t%s func(ctx %s.Context, req %s) (%s, error)\n", fnField, f5ctx, reqGo, resGo)
	}
	b.WriteString("\tOnReconcile func(ctx " + f5ctx + ".Context, req F5EffectRequest) (F5EffectResponse, error)\n")
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func (h *F5EffectHandlers) CallEffect(ctx %s.Context, req F5EffectRequest) (F5EffectResponse, error) {\n", f5ctx)
	b.WriteString("\tswitch req.Effect {\n")
	for _, ef := range e.prog.Effects {
		reqGo := e.goType(ef.RequestType)
		fnField := "On" + toExportedIdent(ef.Name)
		fmt.Fprintf(&b, "\tcase %q:\n", ef.Name)
		fmt.Fprintf(&b, "\t\tif h.%s == nil { return F5EffectResponse{}, %s.Errorf(\"missing handler for effect %s\") }\n", fnField, f5fmt, ef.Name)
		fmt.Fprintf(&b, "\t\tvar r %s\n", reqGo)
		fmt.Fprintf(&b, "\t\tif len(req.Payload) > 0 { if err := %s.Unmarshal(req.Payload, &r); err != nil { return F5EffectResponse{}, err } }\n", f5json)
		fmt.Fprintf(&b, "\t\tout, err := h.%s(ctx, r)\n", fnField)
		b.WriteString("\t\tif err != nil { return F5EffectResponse{}, err }\n")
		fmt.Fprintf(&b, "\t\tb, err := %s.Marshal(out)\n", f5json)
		b.WriteString("\t\treturn F5EffectResponse{Payload: b}, err\n")
	}
	b.WriteString("\tdefault:\n")
	fmt.Fprintf(&b, "\t\treturn F5EffectResponse{}, %s.Errorf(\"undeclared effect %%q\", req.Effect)\n\t}\n}\n\n", f5fmt)

	fmt.Fprintf(&b, "func (h *F5EffectHandlers) ReconcileEffect(ctx %s.Context, req F5EffectRequest) (F5EffectResponse, error) {\n", f5ctx)
	b.WriteString("\tif h.OnReconcile != nil { return h.OnReconcile(ctx, req) }\n")
	fmt.Fprintf(&b, "\treturn F5EffectResponse{}, %s.Errorf(\"no reconcile handler configured\")\n}\n\n", f5fmt)

	e.p2p3Buf.WriteString(b.String())
}

func (e *emitter) emitStateMachine() {
	sm := e.prog.StateMachine
	f5json := e.useImport("f5json", "encoding/json")
	f5fmt := e.useImport("f5fmt", "fmt")
	f5slices := e.useImport("f5slices", "slices")
	f5atomic := e.useImport("f5atomic", "sync/atomic")
	f5ctx := e.useImport("f5ctx", "context")
	f5strconv := e.useImport("f5strconv", "strconv")
	f5strings := e.useImport("f5strings", "strings")
	e.needsP2P3Runtime = true

	inputT := sm.InputType
	if inputT == nil {
		inputT = ir.TUnit()
	}
	eventT := sm.EventType
	if eventT == nil {
		eventT = ir.TUnit()
	}
	replyT := sm.ReplyType
	if replyT == nil {
		replyT = ir.TUnit()
	}
	stateGo := e.goType(sm.StateType)
	ckptStateGo := stateGo
	if sm.Checkpoint.StateType != nil {
		ckptStateGo = e.goType(sm.Checkpoint.StateType)
	}
	inputGo := e.goType(inputT)
	eventGo := e.goType(eventT)
	replyGo := e.goType(replyT)

	var b strings.Builder
	fmt.Fprintf(&b, "type F5Checkpoint struct {\n")
	fmt.Fprintf(&b, "\tABI            string                `json:\"abi\"`\n")
	fmt.Fprintf(&b, "\tPins           F5VersionPins         `json:\"pins\"`\n")
	fmt.Fprintf(&b, "\tState          %s                    `json:\"state\"`\n", ckptStateGo)
	fmt.Fprintf(&b, "\tStepCount      uint64                `json:\"step_count\"`\n")
	fmt.Fprintf(&b, "\tRemainingSteps uint64                `json:\"remaining_steps\"`\n")
	fmt.Fprintf(&b, "\tMaxCalls       uint64                `json:\"max_calls,omitempty\"`\n")
	fmt.Fprintf(&b, "\tRemainingCalls uint64                `json:\"remaining_calls,omitempty\"`\n")
	fmt.Fprintf(&b, "\tPendingTickets []F5PendingTicket     `json:\"pending_tickets,omitempty\"`\n")
	fmt.Fprintf(&b, "\tContinuations  []F5ContinuationFrame `json:\"continuations,omitempty\"`\n")
	fmt.Fprintf(&b, "\tEpoch          uint64                `json:\"epoch,omitempty\"`\n")
	fmt.Fprintf(&b, "\tNextTicketSeq  uint64                `json:\"next_ticket_seq,omitempty\"`\n")
	fmt.Fprintf(&b, "\tEffectCalls    map[string]uint64     `json:\"effect_calls,omitempty\"`\n")
	fmt.Fprintf(&b, "\tCounters       map[string]int64      `json:\"counters,omitempty\"`\n")
	fmt.Fprintf(&b, "\tDigest         string                `json:\"digest\"`\n")
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func f5SealCheckpoint(c *F5Checkpoint) error {\n")
	b.WriteString("\tc.Digest = \"\"\n")
	fmt.Fprintf(&b, "\traw, err := %s.Marshal(c)\n", f5json)
	b.WriteString("\tif err != nil { return err }\n")
	b.WriteString("\tc.Digest = f5HashHex(raw)\n\treturn nil\n}\n\n")

	fmt.Fprintf(&b, "type F5StepOutcome struct {\n\tAccepted bool\n\tReplyKind string\n\tFailureReason string\n\tState %s\n\tReply %s\n\tStepCount uint64\n\tRemainingSteps uint64\n\tPendingTickets []F5PendingTicket\n}\n\n",
		stateGo, replyGo)
	fmt.Fprintf(&b, "type F5ReplayResult struct {\n\tFinalState %s\n\tStepsExecuted uint64\n\tExternalHostInvocations uint64\n\tCheckpoint F5Checkpoint\n}\n\n",
		stateGo)

	fmt.Fprintf(&b, "type F5StateMachine struct {\n")
	fmt.Fprintf(&b, "\tState          %s\n", stateGo)
	fmt.Fprintf(&b, "\tLimits         F5Limits\n")
	fmt.Fprintf(&b, "\tBudget         F5Budget\n")
	fmt.Fprintf(&b, "\tPins           F5VersionPins\n")
	fmt.Fprintf(&b, "\tEpoch          uint64\n")
	fmt.Fprintf(&b, "\tStepCount      uint64\n")
	fmt.Fprintf(&b, "\tPendingTickets []F5PendingTicket\n")
	fmt.Fprintf(&b, "\tContinuations  []F5ContinuationFrame\n")
	fmt.Fprintf(&b, "\tCounters       map[string]int64\n")
	fmt.Fprintf(&b, "\trt             *f5Runtime\n")
	b.WriteString("}\n\n")

	contBodyTypes := make(map[string]*ir.Type, len(sm.Continuations))
	for _, cont := range sm.Continuations {
		cFn := fmt.Sprintf("f5Cont_%s", toSafeFrag(cont.ID))
		resT := cont.ResumeType
		if resT == nil {
			resT = ir.TUnit()
		}
		var capTypeDecls []string
		for _, lf := range cont.LiveCaptures {
			capTypeDecls = append(capTypeDecls, fmt.Sprintf("%s %s `json:%q`", toExportedIdent(lf.Name), e.goType(lf.Type), lf.Name))
		}
		fmt.Fprintf(&b, "func %s(f5rt *f5Runtime, capJSON %s.RawMessage, resJSON %s.RawMessage) (any, error) {\n\t_ = f5rt\n\tf5Depth := 0\n\t_ = f5Depth\n", cFn, f5json, f5json)
		cScope := newLexScope(nil)
		if len(capTypeDecls) > 0 {
			fmt.Fprintf(&b, "\tvar caps struct {\n\t\t%s\n\t}\n", strings.Join(capTypeDecls, "\n\t\t"))
			fmt.Fprintf(&b, "\tif len(capJSON) > 0 { if err := %s.Unmarshal(capJSON, &caps); err != nil { return nil, err } }\n", f5json)
			for _, lf := range cont.LiveCaptures {
				lb := cScope.declare(e, lf.Name, lf.Type, false)
				lb.goVar = "caps." + toExportedIdent(lf.Name)
			}
		}
		if cont.ResumeParam != "" {
			rb := cScope.declare(e, cont.ResumeParam, resT, false)
			fmt.Fprintf(&b, "\tvar %s %s\n", rb.goVar, e.goType(resT))
			fmt.Fprintf(&b, "\tif len(resJSON) > 0 { if err := %s.Unmarshal(resJSON, &%s); err != nil { return nil, err } }\n\t_ = %s\n", f5json, rb.goVar, rb.goVar)
		}
		if cont.Body != nil {
			ec := &exprCompiler{em: e, fn: &ir.FuncDecl{Name: "continuation:" + cont.ID, Effects: ir.NewEffectRow(string(ir.EffAwait), string(ir.EffCheckpoint)), Return: ir.TUnit()}, hasRT: true, out: &b}
			bt := ec.exprType(cScope, cont.Body)
			contBodyTypes[cont.ID] = bt
			rv := fmt.Sprintf("_contV_%d", e.allocID())
			fmt.Fprintf(&b, "\tvar %s %s\n", rv, e.goType(bt))
			_ = ec.emitExprTo(cScope, rv, cont.Body, bt)
			fmt.Fprintf(&b, "\treturn %s, nil\n", rv)
		} else {
			b.WriteString("\treturn F5Unit{}, nil\n")
		}
		b.WriteString("}\n\n")
	}

	initFn := e.prog.LookupFunc(sm.InitFn)
	fmt.Fprintf(&b, "func InitStateMachine(input %s, limits F5Limits, host F5EffectHost) (_ *F5StateMachine, err error) {\n", inputGo)
	b.WriteString("\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif te, ok := r.(F5TrapError); ok { err = te; return }\n\t\t\tpanic(r)\n\t\t}\n\t}()\n")
	if vFn := e.ensureValidator(inputT); vFn != "" {
		fmt.Fprintf(&b, "\tif err := %s(input); err != nil { return nil, err }\n", vFn)
	}
	fmt.Fprintf(&b, "\tif limits.MaxSteps == 0 { limits.MaxSteps = %d }\n", sm.Budget.MaxSteps)
	fmt.Fprintf(&b, "\tif limits.MaxSteps > %d { return nil, %s.Errorf(\"limits.MaxSteps %%d exceeds spec max %d\", limits.MaxSteps) }\n",
		sm.Budget.MaxSteps, f5fmt, sm.Budget.MaxSteps)
	if sm.Budget.MaxCalls > 0 {
		fmt.Fprintf(&b, "\tif limits.MaxCalls == 0 { limits.MaxCalls = %d }\n", sm.Budget.MaxCalls)
		fmt.Fprintf(&b, "\tif limits.MaxCalls > %d { return nil, %s.Errorf(\"limits.MaxCalls %%d exceeds spec max %d\", limits.MaxCalls) }\n",
			sm.Budget.MaxCalls, f5fmt, sm.Budget.MaxCalls)
	}
	if sm.Checkpoint.PendingTicketsBound > 0 {
		fmt.Fprintf(&b, "\tif limits.MaxPendingTickets == 0 { limits.MaxPendingTickets = %d }\n", sm.Checkpoint.PendingTicketsBound)
		fmt.Fprintf(&b, "\tif limits.MaxPendingTickets > %d { return nil, %s.Errorf(\"limits.MaxPendingTickets %%d exceeds bound %d\", limits.MaxPendingTickets) }\n",
			sm.Checkpoint.PendingTicketsBound, f5fmt, sm.Checkpoint.PendingTicketsBound)
	}
	b.WriteString("\trt := newF5Runtime(host)\n")
	b.WriteString("\tif limits.MaxCalls > 0 { rt.shared.mu.Lock(); rt.shared.hasCallBudget = true; rt.shared.remainingCalls = limits.MaxCalls; rt.shared.mu.Unlock() }\n")
	fmt.Fprintf(&b, "\tinitState, initErr := %s\n", e.emitSMInitCall(initFn, sm))
	b.WriteString("\tif initErr != nil { rt.Close(); return nil, initErr }\n")
	b.WriteString("\tremCalls := limits.MaxCalls\n")
	b.WriteString("\tif limits.MaxCalls > 0 { rt.shared.mu.Lock(); remCalls = rt.shared.remainingCalls; rt.shared.mu.Unlock() }\n")
	b.WriteString("\treturn &F5StateMachine{\n\t\tState: initState,\n\t\tLimits: limits,\n\t\tBudget: F5Budget{RemainingSteps: limits.MaxSteps, RemainingCalls: remCalls},\n\t\tPins: F5CurrentPins(),\n\t\tEpoch: 1,\n\t\tCounters: make(map[string]int64),\n\t\trt: rt,\n\t}, nil\n}\n\n")

	stepFn := e.prog.LookupFunc(sm.StepFn)
	fmt.Fprintf(&b, "func (m *F5StateMachine) Step(admittedEvent %s, remainingBudget *F5Budget) (F5StepOutcome, error) {\n\treturn m.stepInternal(admittedEvent, remainingBudget, nil, false)\n}\n\n", eventGo)
	fmt.Fprintf(&b, "func (m *F5StateMachine) StepWithObservations(admittedEvent %s, remainingBudget *F5Budget, observations []F5RecordedEvent) (F5StepOutcome, error) {\n\treturn m.stepInternal(admittedEvent, remainingBudget, observations, true)\n}\n\n", eventGo)
	fmt.Fprintf(&b, "func (m *F5StateMachine) stepInternal(admittedEvent %s, remainingBudget *F5Budget, observations []F5RecordedEvent, hasObs bool) (out F5StepOutcome, err error) {\n", eventGo)
	b.WriteString("\tif m.Counters == nil { m.Counters = make(map[string]int64) }\n")
	if vFn := e.ensureValidator(eventT); vFn != "" {
		fmt.Fprintf(&b, "\tif err := %s(admittedEvent); err != nil { m.Counters[\"events_rejected\"]++; return out, err }\n", vFn)
	}
	b.WriteString("\tif m.rt == nil { m.rt = newF5Runtime(nil) }\n")
	b.WriteString("\tprevBudget := m.Budget\n\tstepBudget := m.Budget\n")
	fmt.Fprintf(&b, "\tif remainingBudget != nil {\n\t\tif (m.Limits.MaxSteps > 0 && remainingBudget.RemainingSteps > m.Limits.MaxSteps) || remainingBudget.RemainingSteps > m.Budget.RemainingSteps {\n\t\t\tm.Counters[\"events_rejected\"]++\n\t\t\treturn out, %s.Errorf(\"remaining steps %%d exceeds remaining budget %%d\", remainingBudget.RemainingSteps, m.Budget.RemainingSteps)\n\t\t}\n\t\tif (m.Limits.MaxCalls > 0 && remainingBudget.RemainingCalls > m.Limits.MaxCalls) || remainingBudget.RemainingCalls > m.Budget.RemainingCalls {\n\t\t\tm.Counters[\"events_rejected\"]++\n\t\t\treturn out, %s.Errorf(\"remaining calls %%d exceeds remaining budget %%d\", remainingBudget.RemainingCalls, m.Budget.RemainingCalls)\n\t\t}\n\t\tstepBudget = *remainingBudget\n\t}\n", f5fmt, f5fmt)
	fmt.Fprintf(&b, "\tif stepBudget.RemainingSteps == 0 { m.Counters[\"events_rejected\"]++; return out, %s.Errorf(\"budget exhausted: remaining steps == 0\") }\n", f5fmt)
	fmt.Fprintf(&b, "\tptBound := uint64(%d)\n\tif m.Limits.MaxPendingTickets > 0 && (ptBound == 0 || m.Limits.MaxPendingTickets < ptBound) { ptBound = m.Limits.MaxPendingTickets }\n", sm.Checkpoint.PendingTicketsBound)
	fmt.Fprintf(&b, "\tif ptBound > 0 && f5ActivePendingCount(m.PendingTickets) > ptBound { m.Counters[\"events_rejected\"]++; return out, %s.Errorf(\"pending tickets %%d exceeds bound %%d\", f5ActivePendingCount(m.PendingTickets), ptBound) }\n", f5fmt)
	b.WriteString("\tprevState := m.State\n\tprevStepCount := m.StepCount\n")
	fmt.Fprintf(&b, "\tprevPending := %s.Clone(m.PendingTickets)\n\tprevConts := %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\tm.rt.shared.mu.Lock()\n")
	b.WriteString("\tm.rt.shared.epoch = m.Epoch\n\tif m.rt.shared.epoch == 0 { m.rt.shared.epoch = 1; m.Epoch = 1 }\n")
	fmt.Fprintf(&b, "\tprevSharedPending := %s.Clone(m.rt.shared.pending)\n", f5slices)
	fmt.Fprintf(&b, "\tm.rt.shared.continuations = %s.Clone(m.Continuations)\n\tprevSharedConts := %s.Clone(m.rt.shared.continuations)\n", f5slices, f5slices)
	b.WriteString("\tprevSharedCalls := make(map[string]uint64, len(m.rt.shared.effectCalls))\n\tfor k, v := range m.rt.shared.effectCalls { prevSharedCalls[k] = v }\n")
	b.WriteString("\tprevHasBudget := m.rt.shared.hasCallBudget\n\tprevSharedRemCalls := m.rt.shared.remainingCalls\n\tprevTicketSeq := m.rt.shared.ticketSeq\n")
	b.WriteString("\tvar prevReplayFeed, prevReplayReconcile map[string][]F5RecordedEvent\n")
	b.WriteString("\tif m.rt.shared.replayMode {\n\t\tprevReplayFeed = f5CloneEventMap(m.rt.shared.replayFeed)\n\t\tprevReplayReconcile = f5CloneEventMap(m.rt.shared.replayReconcile)\n\t}\n")
	b.WriteString("\tm.rt.shared.inStep = true\n\tm.rt.shared.stepCancels = nil\n\tm.rt.shared.stagedLaunches = nil\n\tm.rt.shared.stagedEffects = nil\n\tm.rt.shared.stepRecorded = nil\n\tm.rt.shared.stepReservedTickets = make(map[string]bool)\n")
	b.WriteString("\tm.rt.shared.hasStepObs = hasObs\n\tm.rt.shared.stepObsFeed = nil\n\tm.rt.shared.stepObsReconcile = nil\n")
	b.WriteString("\tif hasObs {\n\t\tm.rt.shared.stepObsFeed = make(map[string][]F5RecordedEvent)\n\t\tm.rt.shared.stepObsReconcile = make(map[string][]F5RecordedEvent)\n\t\tfor _, oev := range observations {\n\t\t\tswitch oev.Kind {\n\t\t\tcase \"reconcile\":\n\t\t\t\tm.rt.shared.stepObsReconcile[oev.Effect] = append(m.rt.shared.stepObsReconcile[oev.Effect], oev)\n\t\t\tdefault:\n\t\t\t\tm.rt.shared.stepObsFeed[oev.Effect] = append(m.rt.shared.stepObsFeed[oev.Effect], oev)\n\t\t\t}\n\t\t}\n\t}\n")
	b.WriteString("\tif m.Limits.MaxCalls > 0 {\n\t\tm.rt.shared.hasCallBudget = true\n\t\tm.rt.shared.remainingCalls = stepBudget.RemainingCalls\n\t}\n")
	b.WriteString("\tm.rt.shared.mu.Unlock()\n")
	b.WriteString("\tm.Budget = F5Budget{RemainingSteps: stepBudget.RemainingSteps - 1, RemainingCalls: stepBudget.RemainingCalls}\n")
	b.WriteString("\trollback := func(countReject bool, restoreTicketSeq bool) {\n\t\tm.State = prevState\n\t\tm.StepCount = prevStepCount\n\t\tm.Budget = F5Budget{RemainingSteps: prevBudget.RemainingSteps - 1, RemainingCalls: prevBudget.RemainingCalls}\n\t\tm.PendingTickets = prevPending\n\t\tm.Continuations = prevConts\n\t\tif countReject { m.Counters[\"events_rejected\"]++ }\n\t\tm.rt.shared.mu.Lock()\n\t\tm.rt.shared.pending = prevSharedPending\n\t\tm.rt.shared.continuations = prevSharedConts\n\t\tm.rt.shared.effectCalls = prevSharedCalls\n\t\tm.rt.shared.hasCallBudget = prevHasBudget\n\t\tm.rt.shared.remainingCalls = prevSharedRemCalls\n\t\tif restoreTicketSeq { m.rt.shared.ticketSeq = prevTicketSeq }\n\t\tif m.rt.shared.replayMode {\n\t\t\tm.rt.shared.replayFeed = prevReplayFeed\n\t\t\tm.rt.shared.replayReconcile = prevReplayReconcile\n\t\t}\n\t\tm.rt.shared.inStep = false\n\t\tm.rt.shared.hasStepObs = false\n\t\tm.rt.shared.stepObsFeed = nil\n\t\tm.rt.shared.stepObsReconcile = nil\n\t\tm.rt.shared.stepReservedTickets = nil\n\t\tm.rt.shared.stagedLaunches = nil\n\t\tm.rt.shared.stagedEffects = nil\n\t\tm.rt.shared.stepRecorded = nil\n\t\tcancels := m.rt.shared.stepCancels\n\t\tm.rt.shared.stepCancels = nil\n\t\tm.rt.shared.mu.Unlock()\n\t\tfor _, cf := range cancels { if cf != nil { cf() } }\n\t\tif remainingBudget != nil { *remainingBudget = F5Budget{RemainingSteps: stepBudget.RemainingSteps - 1, RemainingCalls: stepBudget.RemainingCalls} }\n\t}\n")
	fmt.Fprintf(&b, "\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif te, ok := r.(F5TrapError); ok { rollback(true, true); out = F5StepOutcome{Accepted: false, State: m.State, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}; err = te; return }\n\t\t\tpanic(r)\n\t\t}\n\t}()\n", f5slices)
	fmt.Fprintf(&b, "\tnextState, replyVal, replyKind, isAppErr, appErrReason := %s\n", e.emitSMStepCall(stepFn, sm))
	fmt.Fprintf(&b, "\tif isAppErr {\n\t\trollback(false, true)\n\t\tm.Counters[\"events_admitted\"]++\n\t\treturn F5StepOutcome{Accepted: true, ReplyKind: \"failed\", FailureReason: appErrReason, State: m.State, Reply: replyVal, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}, nil\n\t}\n", f5slices)
	b.WriteString("\tm.rt.shared.mu.Lock()\n")
	b.WriteString("\tstagedSync := m.rt.shared.stagedEffects\n\tm.rt.shared.stagedEffects = nil\n\tisReplay := m.rt.shared.replayMode\n")
	b.WriteString("\tactiveNow := f5ActivePendingCount(m.rt.shared.pending)\n\tif !isReplay { activeNow += uint64(len(stagedSync)) }\n")
	fmt.Fprintf(&b, "\tif ptBound > 0 && activeNow > ptBound {\n\t\tm.rt.shared.mu.Unlock()\n\t\trollback(true, true)\n\t\treturn F5StepOutcome{Accepted: false, State: m.State, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}, %s.Errorf(\"pending tickets %%d exceeds bound %%d\", activeNow, ptBound)\n\t}\n", f5slices, f5fmt)
	fmt.Fprintf(&b, "\tif !isReplay && len(stagedSync) > 1 {\n\t\tm.rt.shared.mu.Unlock()\n\t\trollback(true, true)\n\t\treturn F5StepOutcome{Accepted: false, State: m.State, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}, %s.Errorf(\"multiple (%%d) synchronous non-ticket effects in one live Step cannot execute atomically; use Ticket<...> effects\", len(stagedSync))\n\t}\n", f5slices, f5fmt)
	b.WriteString("\tm.rt.shared.mu.Unlock()\n")
	b.WriteString("\tfor _, se := range stagedSync {\n\t\tif sErr := se.run(); sErr != nil {\n")
	fmt.Fprintf(&b, "\t\t\tif isReplay || f5IsPreDispatchRefusal(sErr) {\n\t\t\t\trollback(true, isReplay)\n\t\t\t\treturn F5StepOutcome{Accepted: false, State: m.State, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}, sErr\n\t\t\t}\n", f5slices)
	// Delivery uncertain: reject step & leave state unchanged, but keep the call charged,
	// flush recorded outcome, and persist an "uncertain" ticket with original ID/op/capability/request!
	b.WriteString("\t\t\tuncertainPt := F5PendingTicket{\n\t\t\t\tID:             se.ticketID,\n\t\t\t\tEffect:         se.effect,\n\t\t\t\tCapability:     se.capability,\n\t\t\t\tRequest:        se.reqRaw,\n\t\t\t\tContinuationID: se.contID,\n\t\t\t\tOperationID:    se.opID,\n\t\t\t\tEpoch:          se.epoch,\n\t\t\t\tStatus:         \"uncertain\",\n\t\t\t\tReason:         sErr.Error(),\n\t\t\t\tDone:           false,\n\t\t\t}\n")
	b.WriteString("\t\t\tm.State = prevState\n\t\t\tm.StepCount = prevStepCount\n\t\t\tm.Counters[\"events_rejected\"]++\n")
	b.WriteString("\t\t\tm.PendingTickets = append(prevPending, uncertainPt)\n")
	b.WriteString("\t\t\tm.rt.shared.mu.Lock()\n")
	b.WriteString("\t\t\tkeptConts := prevConts\n\t\t\tif se.contID != \"\" {\n\t\t\t\tfor _, fr := range m.rt.shared.continuations {\n\t\t\t\t\tif fr.TicketID == se.ticketID { keptConts = append(keptConts, fr) }\n\t\t\t\t}\n\t\t\t}\n")
	b.WriteString("\t\t\tm.Continuations = keptConts\n")
	fmt.Fprintf(&b, "\t\t\tm.rt.shared.pending = %s.Clone(m.PendingTickets)\n\t\t\tm.rt.shared.continuations = %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\t\t\tprevSharedCalls[se.effect]++\n\t\t\tm.rt.shared.effectCalls = prevSharedCalls\n")
	b.WriteString("\t\t\tm.Budget.RemainingSteps = prevBudget.RemainingSteps - 1\n")
	b.WriteString("\t\t\tstepRemCalls := stepBudget.RemainingCalls\n")
	b.WriteString("\t\t\tif m.rt.shared.hasCallBudget {\n\t\t\t\tif prevBudget.RemainingCalls > 0 { m.Budget.RemainingCalls = prevBudget.RemainingCalls - 1 } else { m.Budget.RemainingCalls = 0 }\n\t\t\t\tif stepRemCalls > 0 { stepRemCalls-- }\n\t\t\t\tm.rt.shared.remainingCalls = m.Budget.RemainingCalls\n\t\t\t} else {\n\t\t\t\tm.Budget.RemainingCalls = prevBudget.RemainingCalls\n\t\t\t}\n")
	b.WriteString("\t\t\tif len(m.rt.shared.stepRecorded) > 0 {\n\t\t\t\tm.rt.shared.recorded = append(m.rt.shared.recorded, m.rt.shared.stepRecorded...)\n\t\t\t\tm.rt.shared.stepRecorded = nil\n\t\t\t}\n")
	b.WriteString("\t\t\tm.rt.shared.inStep = false\n\t\t\tm.rt.shared.hasStepObs = false\n\t\t\tm.rt.shared.stepObsFeed = nil\n\t\t\tm.rt.shared.stepObsReconcile = nil\n\t\t\tm.rt.shared.stepReservedTickets = nil\n\t\t\tm.rt.shared.stagedLaunches = nil\n\t\t\tm.rt.shared.stagedEffects = nil\n")
	b.WriteString("\t\t\tcancels := m.rt.shared.stepCancels\n\t\t\tm.rt.shared.stepCancels = nil\n\t\t\tm.rt.shared.mu.Unlock()\n")
	b.WriteString("\t\t\tfor _, cf := range cancels { if cf != nil { cf() } }\n")
	b.WriteString("\t\t\tif remainingBudget != nil { *remainingBudget = F5Budget{RemainingSteps: stepBudget.RemainingSteps - 1, RemainingCalls: stepRemCalls} }\n")
	fmt.Fprintf(&b, "\t\t\treturn F5StepOutcome{Accepted: false, State: m.State, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}, sErr\n\t\t}\n", f5slices)
	b.WriteString("\t\tm.rt.shared.mu.Lock()\n\t\tm.rt.shared.continuations = f5RemoveContinuationByTicket(m.rt.shared.continuations, se.ticketID)\n\t\tm.rt.shared.mu.Unlock()\n\t}\n")
	b.WriteString("\tm.rt.shared.mu.Lock()\n")
	fmt.Fprintf(&b, "\tm.PendingTickets = %s.Clone(m.rt.shared.pending)\n", f5slices)
	fmt.Fprintf(&b, "\tm.Continuations = %s.Clone(m.rt.shared.continuations)\n", f5slices)
	b.WriteString("\tm.Budget.RemainingSteps = prevBudget.RemainingSteps - 1\n")
	b.WriteString("\tstepRemCalls := stepBudget.RemainingCalls\n")
	b.WriteString("\tif m.rt.shared.hasCallBudget {\n\t\tstepRemCalls = m.rt.shared.remainingCalls\n\t\tusedCalls := stepBudget.RemainingCalls - stepRemCalls\n\t\tm.Budget.RemainingCalls = prevBudget.RemainingCalls - usedCalls\n\t\tm.rt.shared.remainingCalls = m.Budget.RemainingCalls\n\t} else {\n\t\tm.Budget.RemainingCalls = prevBudget.RemainingCalls\n\t}\n")
	b.WriteString("\tif len(m.rt.shared.stepRecorded) > 0 {\n\t\tm.rt.shared.recorded = append(m.rt.shared.recorded, m.rt.shared.stepRecorded...)\n\t\tm.rt.shared.stepRecorded = nil\n\t}\n")
	b.WriteString("\tlaunches := m.rt.shared.stagedLaunches\n\tm.rt.shared.stagedLaunches = nil\n\tm.rt.shared.stepCancels = nil\n\tm.rt.shared.inStep = false\n\tm.rt.shared.hasStepObs = false\n\tm.rt.shared.stepObsFeed = nil\n\tm.rt.shared.stepObsReconcile = nil\n\tm.rt.shared.stepReservedTickets = nil\n")
	b.WriteString("\tm.rt.shared.mu.Unlock()\n")
	b.WriteString("\tm.StepCount = prevStepCount + 1\n\tm.State = nextState\n\tm.Counters[\"events_admitted\"]++\n")
	b.WriteString("\tif remainingBudget != nil { *remainingBudget = F5Budget{RemainingSteps: stepBudget.RemainingSteps - 1, RemainingCalls: stepRemCalls} }\n")
	b.WriteString("\tfor _, sl := range launches { if sl.launch != nil { sl.launch() } }\n")
	fmt.Fprintf(&b, "\treturn F5StepOutcome{Accepted: true, ReplyKind: replyKind, State: m.State, Reply: replyVal, StepCount: m.StepCount, RemainingSteps: m.Budget.RemainingSteps, PendingTickets: %s.Clone(m.PendingTickets)}, nil\n}\n\n", f5slices)

	fmt.Fprintf(&b, "func (m *F5StateMachine) AdvanceEpoch() uint64 {\n")
	b.WriteString("\tm.Epoch++\n\tm.rt.shared.mu.Lock()\n\tm.rt.shared.epoch = m.Epoch\n")
	b.WriteString("\tvar toCancel []func()\n")
	b.WriteString("\tfor i := range m.PendingTickets {\n\t\tif !m.PendingTickets[i].Done && m.PendingTickets[i].Epoch < m.Epoch {\n\t\t\tm.PendingTickets[i].Done = true\n\t\t\tm.PendingTickets[i].Status = \"cancelled\"\n\t\t\tm.PendingTickets[i].Reason = \"epoch_advanced\"\n\t\t\tm.Continuations = f5RemoveContinuationByTicket(m.Continuations, m.PendingTickets[i].ID)\n\t\t\tif cf := m.rt.shared.ticketCancels[m.PendingTickets[i].ID]; cf != nil {\n\t\t\t\ttoCancel = append(toCancel, cf)\n\t\t\t\tdelete(m.rt.shared.ticketCancels, m.PendingTickets[i].ID)\n\t\t\t}\n\t\t}\n\t}\n")
	fmt.Fprintf(&b, "\tm.rt.shared.pending = %s.Clone(m.PendingTickets)\n\tm.rt.shared.continuations = %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\tm.rt.shared.recorded = append(m.rt.shared.recorded, F5RecordedEvent{Kind: \"advance_epoch\", Epoch: m.Epoch})\n")
	b.WriteString("\tm.rt.shared.mu.Unlock()\n\tfor _, cf := range toCancel { cf() }\n\treturn m.Epoch\n}\n\n")

	fmt.Fprintf(&b, "func (m *F5StateMachine) CancelTicket(ticketID, reason string) error {\n")
	b.WriteString("\tidx := -1\n\tfor i := range m.PendingTickets { if m.PendingTickets[i].ID == ticketID { idx = i; break } }\n")
	fmt.Fprintf(&b, "\tif idx < 0 { m.Counters[\"events_rejected\"]++; return %s.Errorf(\"ticket %%q not found\", ticketID) }\n", f5fmt)
	fmt.Fprintf(&b, "\tif m.PendingTickets[idx].Status == \"settled\" { m.Counters[\"events_rejected\"]++; return %s.Errorf(\"cannot cancel already-settled ticket %%q\", ticketID) }\n", f5fmt)
	b.WriteString("\tm.PendingTickets[idx].Done = true\n\tm.PendingTickets[idx].Status = \"cancelled\"\n\tm.PendingTickets[idx].Reason = reason\n")
	b.WriteString("\tm.Continuations = f5RemoveContinuationByTicket(m.Continuations, ticketID)\n")
	b.WriteString("\tm.rt.shared.mu.Lock()\n\tcf := m.rt.shared.ticketCancels[ticketID]\n\tdelete(m.rt.shared.ticketCancels, ticketID)\n")
	fmt.Fprintf(&b, "\tm.rt.shared.pending = %s.Clone(m.PendingTickets)\n\tm.rt.shared.continuations = %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\tm.rt.shared.recorded = append(m.rt.shared.recorded, F5RecordedEvent{Kind: \"cancel_ticket\", TicketID: ticketID, OperationID: m.PendingTickets[idx].OperationID, Effect: m.PendingTickets[idx].Effect, Epoch: m.PendingTickets[idx].Epoch, Reason: reason})\n")
	b.WriteString("\tm.rt.shared.mu.Unlock()\n\tif cf != nil { cf() }\n\treturn nil\n}\n\n")

	fmt.Fprintf(&b, "func (m *F5StateMachine) validateTicketSettlement(ticketID, contID string, expectedEpoch uint64, resLen uint64) (int, error) {\n")
	fmt.Fprintf(&b, "\tcheckPt := func(i int) (int, error) {\n\t\tpt := m.PendingTickets[i]\n\t\tif pt.Epoch != 0 && pt.Epoch != m.Epoch { return -1, %s.Errorf(\"stale epoch %%d on ticket %%s (current %%d)\", pt.Epoch, pt.ID, m.Epoch) }\n\t\tif expectedEpoch != 0 && expectedEpoch != m.Epoch { return -1, %s.Errorf(\"stale event epoch %%d on ticket %%s (current %%d)\", expectedEpoch, pt.ID, m.Epoch) }\n\t\tswitch pt.Status {\n\t\tcase \"settled\": return -1, %s.Errorf(\"duplicate result rejected: ticket %%s already settled\", pt.ID)\n\t\tcase \"cancelled\": return -1, %s.Errorf(\"result rejected: ticket %%s cancelled (%%s)\", pt.ID, pt.Reason)\n\t\tcase \"refused\": return -1, %s.Errorf(\"result rejected: ticket %%s refused (%%s)\", pt.ID, pt.Reason)\n\t\t}\n\t\tif spec, ok := f5EffectSpecs[pt.Effect]; ok && spec.MaxResultBytes > 0 && resLen > spec.MaxResultBytes {\n\t\t\treturn -1, %s.Errorf(\"effect %%s result %%d bytes exceeds MaxResultBytes %%d\", pt.Effect, resLen, spec.MaxResultBytes)\n\t\t}\n\t\treturn i, nil\n\t}\n", f5fmt, f5fmt, f5fmt, f5fmt, f5fmt, f5fmt)
	b.WriteString("\tif ticketID != \"\" {\n\t\tfor i := range m.PendingTickets {\n\t\t\tif m.PendingTickets[i].ID == ticketID { return checkPt(i) }\n\t\t}\n")
	fmt.Fprintf(&b, "\t\treturn -1, %s.Errorf(\"ticket %%q not found\", ticketID)\n\t}\n", f5fmt)
	b.WriteString("\tif contID != \"\" {\n\t\tfor i := range m.PendingTickets {\n\t\t\tif !m.PendingTickets[i].Done && m.PendingTickets[i].ContinuationID == contID { return checkPt(i) }\n\t\t}\n\t\tfor _, fr := range m.Continuations {\n\t\t\tif fr.ID == contID && fr.TicketID == \"\" { return -1, nil }\n\t\t}\n\t\tfor i := len(m.PendingTickets) - 1; i >= 0; i-- {\n\t\t\tif m.PendingTickets[i].ContinuationID == contID { return checkPt(i) }\n\t\t}\n\t}\n\treturn -1, nil\n}\n\n")

	fmt.Fprintf(&b, "func (m *F5StateMachine) SettleTicket(ticketID string, expectedEpoch uint64, resultJSON []byte) (out any, err error) {\n")
	fmt.Fprintf(&b, "\tif m.Counters == nil { m.Counters = make(map[string]int64) }\n\tif ticketID == \"\" { m.Counters[\"events_rejected\"]++; return nil, %s.Errorf(\"ticket ID is required for settlement\") }\n", f5fmt)
	b.WriteString("\tidx, err := m.validateTicketSettlement(ticketID, \"\", expectedEpoch, uint64(len(resultJSON)))\n")
	b.WriteString("\tif err != nil { m.Counters[\"events_rejected\"]++; return nil, err }\n")
	fmt.Fprintf(&b, "\tif idx < 0 { m.Counters[\"events_rejected\"]++; return nil, %s.Errorf(\"ticket %%q not found\", ticketID) }\n", f5fmt)
	fmt.Fprintf(&b, "\tprevState := m.State\n\tprevPending := %s.Clone(m.PendingTickets)\n\tprevConts := %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif te, ok := r.(F5TrapError); ok {\n\t\t\t\tm.State = prevState\n\t\t\t\tm.PendingTickets = prevPending\n\t\t\t\tm.Continuations = prevConts\n\t\t\t\tm.Counters[\"events_rejected\"]++\n\t\t\t\tout = nil\n\t\t\t\terr = te\n\t\t\t\treturn\n\t\t\t}\n\t\t\tpanic(r)\n\t\t}\n\t}()\n")
	b.WriteString("\tcontID := m.PendingTickets[idx].ContinuationID\n")
	b.WriteString("\tvar appErr bool\n\tif contID != \"\" {\n\t\tout, appErr, err = m.resumeContinuationLocked(ticketID, contID, resultJSON)\n\t\tif err != nil { m.State = prevState; m.PendingTickets = prevPending; m.Continuations = prevConts; m.Counters[\"events_rejected\"]++; return nil, err }\n\t\tif appErr { m.State = prevState; m.PendingTickets = prevPending; m.Continuations = prevConts; m.Counters[\"events_admitted\"]++; return out, nil }\n\t}\n")
	b.WriteString("\tm.PendingTickets[idx].Done = true\n\tm.PendingTickets[idx].Status = \"settled\"\n")
	b.WriteString("\tm.rt.shared.mu.Lock()\n\tdelete(m.rt.shared.ticketCancels, ticketID)\n")
	fmt.Fprintf(&b, "\tm.rt.shared.pending = %s.Clone(m.PendingTickets)\n\tm.rt.shared.continuations = %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\tm.rt.shared.mu.Unlock()\n\tm.Counters[\"events_admitted\"]++\n\treturn out, nil\n}\n\n")

	fmt.Fprintf(&b, "func (m *F5StateMachine) Resume(contID string, resumeValJSON []byte) (out any, err error) {\n")
	b.WriteString("\tif m.Counters == nil { m.Counters = make(map[string]int64) }\n")
	b.WriteString("\tidx, err := m.validateTicketSettlement(\"\", contID, 0, uint64(len(resumeValJSON)))\n")
	b.WriteString("\tif err != nil { m.Counters[\"events_rejected\"]++; return nil, err }\n")
	fmt.Fprintf(&b, "\tprevState := m.State\n\tprevPending := %s.Clone(m.PendingTickets)\n\tprevConts := %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif te, ok := r.(F5TrapError); ok {\n\t\t\t\tm.State = prevState\n\t\t\t\tm.PendingTickets = prevPending\n\t\t\t\tm.Continuations = prevConts\n\t\t\t\tm.Counters[\"events_rejected\"]++\n\t\t\t\tout = nil\n\t\t\t\terr = te\n\t\t\t\treturn\n\t\t\t}\n\t\t\tpanic(r)\n\t\t}\n\t}()\n")
	b.WriteString("\ttid := \"\"\n\tif idx >= 0 { tid = m.PendingTickets[idx].ID }\n")
	b.WriteString("\tvar appErr bool\n\tout, appErr, err = m.resumeContinuationLocked(tid, contID, resumeValJSON)\n")
	b.WriteString("\tif err != nil { m.State = prevState; m.PendingTickets = prevPending; m.Continuations = prevConts; m.Counters[\"events_rejected\"]++; return nil, err }\n")
	b.WriteString("\tif appErr { m.State = prevState; m.PendingTickets = prevPending; m.Continuations = prevConts; m.Counters[\"events_admitted\"]++; return out, nil }\n")
	b.WriteString("\tif idx >= 0 {\n\t\tm.PendingTickets[idx].Done = true\n\t\tm.PendingTickets[idx].Status = \"settled\"\n")
	b.WriteString("\t\tm.rt.shared.mu.Lock()\n\t\tdelete(m.rt.shared.ticketCancels, m.PendingTickets[idx].ID)\n")
	fmt.Fprintf(&b, "\t\tm.rt.shared.pending = %s.Clone(m.PendingTickets)\n\t\tm.rt.shared.continuations = %s.Clone(m.Continuations)\n", f5slices, f5slices)
	b.WriteString("\t\tm.rt.shared.mu.Unlock()\n\t}\n\tm.Counters[\"events_admitted\"]++\n\treturn out, nil\n}\n\n")

	fmt.Fprintf(&b, "func (m *F5StateMachine) resumeContinuationLocked(ticketID, contID string, resumeValJSON []byte) (any, bool, error) {\n")
	b.WriteString("\tfound := -1\n")
	b.WriteString("\tif ticketID != \"\" {\n\t\tfor i, fr := range m.Continuations { if fr.ID == contID && fr.TicketID == ticketID { found = i; break } }\n\t}\n")
	b.WriteString("\tif found < 0 {\n\t\tfor i, fr := range m.Continuations { if fr.ID == contID && fr.TicketID == \"\" { found = i; break } }\n\t}\n")
	b.WriteString("\tif found < 0 && ticketID == \"\" {\n\t\tfor i, fr := range m.Continuations { if fr.ID == contID { found = i; break } }\n\t}\n")
	fmt.Fprintf(&b, "\tif found < 0 { return nil, false, %s.Errorf(\"unknown or inactive continuation %%q\", contID) }\n", f5fmt)
	b.WriteString("\tfr := m.Continuations[found]\n\t_ = fr\n\tswitch contID {\n")
	stateKey := e.canonicalTypeKey(sm.StateType)
	for _, cont := range sm.Continuations {
		cFn := fmt.Sprintf("f5Cont_%s", toSafeFrag(cont.ID))
		fmt.Fprintf(&b, "\tcase %q:\n\t\tout, err := %s(m.rt, fr.Captures, resumeValJSON)\n", cont.ID, cFn)
		b.WriteString("\t\tif err != nil { return nil, false, err }\n")
		bt := contBodyTypes[cont.ID]
		rbt := e.resolveAlias(bt)
		switch {
		case rbt != nil && rbt.Kind == ir.TypeResult:
			okElem := e.resolveAlias(rbt.Elem)
			if okElem != nil && okElem.Kind == ir.TypeTuple && len(okElem.Elems) == 2 && e.canonicalTypeKey(okElem.Elems[0]) == stateKey {
				fmt.Fprintf(&b, "\t\tres := out.(%s)\n\t\tif !res.Ok { return out, true, nil }\n\t\tm.State = res.Val.F0\n", e.goType(bt))
			} else if okElem != nil && e.canonicalTypeKey(okElem) == stateKey {
				fmt.Fprintf(&b, "\t\tres := out.(%s)\n\t\tif !res.Ok { return out, true, nil }\n\t\tm.State = res.Val\n", e.goType(bt))
			} else {
				fmt.Fprintf(&b, "\t\tres := out.(%s)\n\t\tif !res.Ok { return out, true, nil }\n", e.goType(bt))
			}
		case rbt != nil && rbt.Kind == ir.TypeTuple && len(rbt.Elems) == 2 && e.canonicalTypeKey(rbt.Elems[0]) == stateKey:
			fmt.Fprintf(&b, "\t\tm.State = out.(%s).F0\n", e.goType(bt))
		case rbt != nil && e.canonicalTypeKey(rbt) == stateKey:
			fmt.Fprintf(&b, "\t\tm.State = out.(%s)\n", stateGo)
		}
		b.WriteString("\t\tm.Continuations = append(m.Continuations[:found], m.Continuations[found+1:]...)\n\t\treturn out, false, nil\n")
	}
	fmt.Fprintf(&b, "\tdefault:\n\t\treturn nil, false, %s.Errorf(\"undeclared continuation %%q\", contID)\n\t}\n}\n\n", f5fmt)

	fmt.Fprintf(&b, "func (m *F5StateMachine) Checkpoint() ([]byte, error) {\n")
	if sm.Checkpoint.PendingTicketsBound > 0 {
		fmt.Fprintf(&b, "\tif f5ActivePendingCount(m.PendingTickets) > %d { return nil, %s.Errorf(\"pending tickets exceed bound %d\") }\n",
			sm.Checkpoint.PendingTicketsBound, f5fmt, sm.Checkpoint.PendingTicketsBound)
	}
	b.WriteString("\tvar nextSeq uint64\n\tvar effCalls map[string]uint64\n\tif m.rt != nil && m.rt.shared != nil {\n\t\tm.rt.shared.mu.Lock()\n\t\tnextSeq = m.rt.shared.ticketSeq\n\t\tif len(m.rt.shared.effectCalls) > 0 {\n\t\t\teffCalls = make(map[string]uint64, len(m.rt.shared.effectCalls))\n\t\t\tfor k, v := range m.rt.shared.effectCalls { effCalls[k] = v }\n\t\t}\n\t\tm.rt.shared.mu.Unlock()\n\t}\n")
	fmt.Fprintf(&b, "\tck := F5Checkpoint{\n\t\tABI: FariABI,\n\t\tPins: F5CurrentPins(),\n\t\tState: m.State,\n\t\tStepCount: m.StepCount,\n\t\tRemainingSteps: m.Budget.RemainingSteps,\n\t\tMaxCalls: m.Limits.MaxCalls,\n\t\tRemainingCalls: m.Budget.RemainingCalls,\n\t\tPendingTickets: %s.Clone(m.PendingTickets),\n\t\tContinuations: %s.Clone(m.Continuations),\n\t\tEpoch: m.Epoch,\n\t\tNextTicketSeq: nextSeq,\n\t\tEffectCalls: effCalls,\n\t\tCounters: m.Counters,\n\t}\n",
		f5slices, f5slices)
	b.WriteString("\tif err := f5SealCheckpoint(&ck); err != nil { return nil, err }\n")
	fmt.Fprintf(&b, "\treturn %s.Marshal(ck)\n}\n\n", f5json)

	fmt.Fprintf(&b, "func RestoreStateMachine(raw []byte, expectedPins *F5VersionPins, host F5EffectHost) (*F5StateMachine, error) {\n\tvar ck F5Checkpoint\n")
	fmt.Fprintf(&b, "\tif err := %s.Unmarshal(raw, &ck); err != nil { return nil, err }\n", f5json)
	fmt.Fprintf(&b, "\tif ck.ABI != FariABI { return nil, %s.Errorf(\"checkpoint ABI mismatch: got %%q want %%q\", ck.ABI, FariABI) }\n", f5fmt)
	b.WriteString("\twantDig := ck.Digest\n\tvar checkCk F5Checkpoint = ck\n\tif err := f5SealCheckpoint(&checkCk); err != nil { return nil, err }\n")
	fmt.Fprintf(&b, "\tif wantDig == \"\" || checkCk.Digest != wantDig { return nil, %s.Errorf(\"checkpoint digest mismatch (tampered)\") }\n", f5fmt)
	b.WriteString("\tcur := F5CurrentPins()\n\tif !f5MatchPins(ck.Pins, cur, true) {\n")
	fmt.Fprintf(&b, "\t\treturn nil, %s.Errorf(\"checkpoint version pin mismatch\")\n\t}\n", f5fmt)
	b.WriteString("\tif expectedPins != nil && !f5MatchPins(ck.Pins, *expectedPins, false) {\n")
	fmt.Fprintf(&b, "\t\treturn nil, %s.Errorf(\"checkpoint expected version pin mismatch\")\n\t}\n", f5fmt)
	if sm.Checkpoint.PendingTicketsBound > 0 {
		fmt.Fprintf(&b, "\tif f5ActivePendingCount(ck.PendingTickets) > %d { return nil, %s.Errorf(\"restored pending tickets %%d exceeds bound %d\", f5ActivePendingCount(ck.PendingTickets)) }\n",
			sm.Checkpoint.PendingTicketsBound, f5fmt, sm.Checkpoint.PendingTicketsBound)
	}
	b.WriteString("\trestoredEpoch := ck.Epoch\n\tif restoredEpoch == 0 { restoredEpoch = 1 }\n")
	b.WriteString("\trt := newF5Runtime(host)\n\tctrs := ck.Counters\n\tif ctrs == nil { ctrs = make(map[string]int64) }\n")
	fmt.Fprintf(&b, "\trt.shared.mu.Lock()\n\trt.shared.epoch = restoredEpoch\n\trt.shared.pending = %s.Clone(ck.PendingTickets)\n\trt.shared.continuations = %s.Clone(ck.Continuations)\n\tfor k, v := range ck.EffectCalls { rt.shared.effectCalls[k] = v }\n\tmaxSeq := max(ck.NextTicketSeq, uint64(len(ck.PendingTickets)))\n\tfor _, pt := range ck.PendingTickets {\n\t\tif %s.HasPrefix(pt.ID, \"tk_\") {\n\t\t\tif n, err := %s.ParseUint(%s.TrimPrefix(pt.ID, \"tk_\"), 10, 64); err == nil && n > maxSeq { maxSeq = n }\n\t\t}\n\t}\n\trt.shared.ticketSeq = maxSeq\n\tif ck.MaxCalls > 0 { rt.shared.hasCallBudget = true; rt.shared.remainingCalls = ck.RemainingCalls }\n\trt.shared.mu.Unlock()\n",
		f5slices, f5slices, f5strings, f5strconv, f5strings)
	fmt.Fprintf(&b, "\treturn &F5StateMachine{\n\t\tState: ck.State,\n\t\tLimits: F5Limits{MaxSteps: %d, MaxCalls: ck.MaxCalls, MaxPendingTickets: %d},\n\t\tBudget: F5Budget{RemainingSteps: ck.RemainingSteps, RemainingCalls: ck.RemainingCalls},\n\t\tPins: ck.Pins,\n\t\tEpoch: restoredEpoch,\n\t\tStepCount: ck.StepCount,\n\t\tPendingTickets: ck.PendingTickets,\n\t\tContinuations: ck.Continuations,\n\t\tCounters: ctrs,\n\t\trt: rt,\n\t}, nil\n}\n\n",
		sm.Budget.MaxSteps, sm.Checkpoint.PendingTicketsBound)

	fmt.Fprintf(&b, "type f5ForbidHost struct{ calls *%s.Uint64 }\nfunc (h f5ForbidHost) CallEffect(_ %s.Context, req F5EffectRequest) (F5EffectResponse, error) { if h.calls != nil { h.calls.Add(1) }; return F5EffectResponse{}, %s.Errorf(\"forbidden live effect %%q during replay\", req.Effect) }\nfunc (h f5ForbidHost) ReconcileEffect(_ %s.Context, req F5EffectRequest) (F5EffectResponse, error) { if h.calls != nil { h.calls.Add(1) }; return F5EffectResponse{}, %s.Errorf(\"forbidden live reconcile %%q during replay\", req.Effect) }\n\n",
		f5atomic, f5ctx, f5fmt, f5ctx, f5fmt)

	fmt.Fprintf(&b, "func ReplayStateMachine(checkpointRaw []byte, expectedPins *F5VersionPins, events []F5RecordedEvent) (*F5ReplayResult, error) {\n")
	b.WriteString("\tvar hostCalls " + f5atomic + ".Uint64\n\tm, err := RestoreStateMachine(checkpointRaw, expectedPins, f5ForbidHost{calls: &hostCalls})\n\tif err != nil { return nil, err }\n\tdefer m.Close()\n")
	b.WriteString("\tm.rt.shared.mu.Lock()\n\tm.rt.shared.replayMode = true\n\tm.rt.shared.replayFeed = make(map[string][]F5RecordedEvent)\n\tm.rt.shared.replayReconcile = make(map[string][]F5RecordedEvent)\n")
	b.WriteString("\tfor _, ev := range events {\n\t\tswitch ev.Kind {\n\t\tcase \"effect_result\":\n\t\t\tm.rt.shared.replayFeed[ev.Effect] = append(m.rt.shared.replayFeed[ev.Effect], ev)\n\t\tcase \"reconcile\":\n\t\t\tm.rt.shared.replayReconcile[ev.Effect] = append(m.rt.shared.replayReconcile[ev.Effect], ev)\n\t\t}\n\t}\n\tm.rt.shared.mu.Unlock()\n")
	b.WriteString("\tvar steps uint64\n\tfor _, ev := range events {\n\t\tswitch ev.Kind {\n\t\tcase \"\", \"event\":\n")
	fmt.Fprintf(&b, "\t\t\tvar admitted %s\n", eventGo)
	fmt.Fprintf(&b, "\t\t\tif len(ev.EventJSON) > 0 { if err := %s.Unmarshal(ev.EventJSON, &admitted); err != nil { return nil, err } }\n", f5json)
	b.WriteString("\t\t\tif _, err := m.Step(admitted, nil); err != nil { return nil, err }\n\t\t\tsteps++\n")
	b.WriteString("\t\tcase \"cancel_ticket\":\n\t\t\tif err := m.CancelTicket(ev.TicketID, ev.Reason); err != nil { return nil, err }\n")
	b.WriteString("\t\tcase \"advance_epoch\":\n\t\t\tm.AdvanceEpoch()\n")
	b.WriteString("\t\tcase \"settle_ticket\":\n\t\t\tif _, err := m.SettleTicket(ev.TicketID, ev.Epoch, ev.Response); err != nil { return nil, err }\n")
	b.WriteString("\t\tcase \"effect_result\", \"reconcile\":\n\t\t\tcontinue\n")
	fmt.Fprintf(&b, "\t\tdefault:\n\t\t\treturn nil, %s.Errorf(\"unknown recorded event kind %%q\", ev.Kind)\n\t\t}\n\t}\n", f5fmt)
	b.WriteString("\tm.rt.shared.wg.Wait()\n")
	b.WriteString("\tckRaw, err := m.Checkpoint()\n\tif err != nil { return nil, err }\n")
	fmt.Fprintf(&b, "\tvar ck F5Checkpoint\n\t_ = %s.Unmarshal(ckRaw, &ck)\n", f5json)
	b.WriteString("\treturn &F5ReplayResult{FinalState: m.State, StepsExecuted: steps, ExternalHostInvocations: hostCalls.Load(), Checkpoint: ck}, nil\n}\n\n")
	b.WriteString("func (m *F5StateMachine) Close() { if m != nil && m.rt != nil { m.rt.Close() } }\n\n")

	e.p2p3Buf.WriteString(b.String())
}

func (e *emitter) emitSMInitCall(fn *ir.FuncDecl, sm *ir.StateMachineSpec) string {
	stateGo := e.goType(sm.StateType)
	callee := e.implFuncName(fn.Name)
	var args []string
	if !fn.Effects.IsPure() {
		args = append(args, "rt")
	}
	args = append(args, "0")
	if len(fn.Params) >= 1 && sm.InputType != nil {
		args = append(args, "input")
	}
	if len(fn.Params) >= 2 {
		args = append(args, "limits")
	}
	call := fmt.Sprintf("%s(%s)", callee, strings.Join(args, ", "))
	retR := e.resolveAlias(fn.Return)
	if retR != nil && retR.Kind == ir.TypeResult {
		e.useImport("f5fmt", "fmt")
		return fmt.Sprintf("func() (%s, error) { r := %s; if !r.Ok { return *new(%s), f5fmt.Errorf(\"init failed: %%v\", r.Err) }; return r.Val, nil }()",
			stateGo, call, stateGo)
	}
	return fmt.Sprintf("func() (%s, error) { return %s, nil }()", stateGo, call)
}

func (e *emitter) emitSMStepCall(fn *ir.FuncDecl, sm *ir.StateMachineSpec) string {
	stateGo := e.goType(sm.StateType)
	replyT := sm.ReplyType
	if replyT == nil {
		replyT = ir.TUnit()
	}
	replyGo := e.goType(replyT)
	callee := e.implFuncName(fn.Name)
	var args []string
	if !fn.Effects.IsPure() {
		args = append(args, "m.rt")
	}
	args = append(args, "0")
	switch len(fn.Params) {
	case 1:
		p0 := e.resolveAlias(fn.Params[0].Type)
		if e.canonicalTypeKey(p0) == e.canonicalTypeKey(sm.StateType) {
			args = append(args, "m.State")
		} else {
			args = append(args, "admittedEvent")
		}
	case 2:
		args = append(args, "m.State", "admittedEvent")
	case 3:
		args = append(args, "m.State", "admittedEvent", "m.Budget")
	}
	call := fmt.Sprintf("%s(%s)", callee, strings.Join(args, ", "))
	retR := e.resolveAlias(fn.Return)
	f5fmt := e.useImport("f5fmt", "fmt")

	isPair := func(t *ir.Type) bool {
		rt := e.resolveAlias(t)
		return rt != nil && rt.Kind == ir.TypeTuple && len(rt.Elems) == 2 && sm.ReplyType != nil
	}

	if retR != nil && retR.Kind == ir.TypeResult {
		if isPair(retR.Elem) {
			return fmt.Sprintf("func() (%s, %s, string, bool, string) { r := %s; if !r.Ok { return m.State, *new(%s), \"failed\", true, %s.Sprint(r.Err) }; return r.Val.F0, r.Val.F1, \"terminal\", false, \"\" }()",
				stateGo, replyGo, call, replyGo, f5fmt)
		}
		return fmt.Sprintf("func() (%s, %s, string, bool, string) { r := %s; if !r.Ok { return m.State, *new(%s), \"failed\", true, %s.Sprint(r.Err) }; return r.Val, %s, \"provisional\", false, \"\" }()",
			stateGo, replyGo, call, replyGo, f5fmt, e.zeroExpr(replyT))
	}
	if isPair(retR) {
		return fmt.Sprintf("func() (%s, %s, string, bool, string) { r := %s; return r.F0, r.F1, \"terminal\", false, \"\" }()", stateGo, replyGo, call)
	}
	return fmt.Sprintf("func() (%s, %s, string, bool, string) { return %s, %s, \"provisional\", false, \"\" }()", stateGo, replyGo, call, e.zeroExpr(replyT))
}

func (c *exprCompiler) isTicketType(t *ir.Type) bool {
	rt := c.em.resolveAlias(t)
	return rt != nil && rt.Kind == ir.TypeTicket
}

func (c *exprCompiler) isDiscardablePerformExpr(scope *lexScope, e *ir.Expr) bool {
	if e == nil {
		return false
	}
	switch e.Kind {
	case ir.ExprPerform:
		return !c.isTicketType(c.exprType(scope, e))
	case ir.ExprIf:
		return c.isDiscardablePerformExpr(scope, e.Then) || (e.Else != nil && c.isDiscardablePerformExpr(scope, e.Else))
	case ir.ExprBlock:
		tail := e.Body
		if tail == nil {
			tail = e.Value
		}
		return tail != nil && c.isDiscardablePerformExpr(scope, tail)
	case ir.ExprMatch:
		for _, arm := range e.Arms {
			if c.isDiscardablePerformExpr(scope, arm.Body) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (c *exprCompiler) emitCaptureJSON(scope *lexScope, e *ir.Expr) string {
	if e == nil || e.ContinuationID == "" {
		return "nil"
	}
	var names []string
	seen := make(map[string]bool)
	addName := func(n string) {
		if n == "" || seen[n] {
			return
		}
		if scope.lookup(n) != nil {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, n := range e.LiveCaptures {
		addName(n)
	}
	if len(names) == 0 && c.em.prog != nil && c.em.prog.StateMachine != nil {
		for _, cont := range c.em.prog.StateMachine.Continuations {
			if cont.ID == e.ContinuationID {
				for _, lf := range cont.LiveCaptures {
					addName(lf.Name)
				}
				break
			}
		}
	}
	if len(names) == 0 {
		return "nil"
	}
	f5json := c.em.useImport("f5json", "encoding/json")
	c.em.useHelper("trap")
	capVar := fmt.Sprintf("_capRaw_%d", c.em.allocID())
	errVar := fmt.Sprintf("_capErr_%d", c.em.allocID())
	var entries []string
	for _, n := range names {
		entries = append(entries, fmt.Sprintf("%q: %s", n, scope.lookup(n).goVar))
	}
	fmt.Fprintf(c.out, "%s, %s := %s.Marshal(map[string]any{%s})\n", capVar, errVar, f5json, strings.Join(entries, ", "))
	fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", errVar, string(ir.ErrSerializable), errVar)
	return capVar
}

func (c *exprCompiler) emitDiscardedPerformExpr(scope *lexScope, e *ir.Expr) bool {
	if e == nil {
		return false
	}
	switch e.Kind {
	case ir.ExprPerform:
		if c.isTicketType(c.exprType(scope, e)) {
			_, term := c.emitExpr(scope, e)
			return term
		}
		c.em.needsP2P3Runtime = true
		c.em.useHelper("p2p3types")
		reqExpr := e.Value
		if reqExpr == nil && len(e.Args) > 0 {
			reqExpr = e.Args[0]
		}
		reqV := "F5Unit{}"
		if reqExpr != nil {
			v, term := c.emitExpr(scope, reqExpr)
			if term {
				return true
			}
			reqV = v
		}
		capV := c.emitCaptureJSON(scope, e)
		errVar := fmt.Sprintf("_effErr_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := f5rt.performEffectDiscarded(f5rt.ctx, f5EffectSpecs[%q], %s, %d, %q, %s)\n",
			errVar, e.Effect, reqV, e.TimeoutMS, e.ContinuationID, capV)
		c.em.useHelper("trap")
		fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", errVar, string(ir.ErrEffect), errVar)
		return false

	case ir.ExprIf:
		condVal, condTerm := c.emitExpr(scope, e.Cond)
		if condTerm {
			return true
		}
		fmt.Fprintf(c.out, "if %s {\n", condVal)
		thenTerm := c.emitDiscardedPerformExpr(newLexScope(scope), e.Then)
		elseTerm := false
		if e.Else != nil {
			c.out.WriteString("} else {\n")
			elseTerm = c.emitDiscardedPerformExpr(newLexScope(scope), e.Else)
		}
		c.out.WriteString("}\n")
		return thenTerm && e.Else != nil && elseTerm

	case ir.ExprBlock:
		c.out.WriteString("{\n")
		sub := newLexScope(scope)
		term := false
		for i, st := range e.Stmts {
			if st.Kind == ir.StmtLet && st.Value != nil && st.Value.Kind == ir.ExprPerform &&
				!c.isTicketType(c.exprType(sub, st.Value)) && !irStmtsOrExprsUseVar(st.Name, e.Stmts[i+1:], e.Body, e.Value) {
				term = c.emitUnusedPerformLet(sub, st)
			} else {
				_, term = c.emitStmtWithDiscard(sub, st, true)
			}
			if term {
				break
			}
		}
		if !term {
			tail := e.Body
			if tail == nil {
				tail = e.Value
			}
			if tail != nil {
				term = c.emitDiscardedPerformExpr(sub, tail)
			}
		}
		c.out.WriteString("}\n")
		return term

	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		return c.emitMatchExprTo(scope, "", scrut, e.Arms, ir.TUnit(), false)

	default:
		v, term := c.emitExpr(scope, e)
		if !term {
			fmt.Fprintf(c.out, "_ = %s\n", v)
		}
		return term
	}
}

func (c *exprCompiler) emitUnusedPerformLet(scope *lexScope, st *ir.Stmt) bool {
	t := st.Type
	if t == nil {
		t = c.exprType(scope, st.Value)
	}
	if term := c.emitDiscardedPerformExpr(scope, st.Value); term {
		return true
	}
	b := scope.declare(c.em, st.Name, t, st.Mutable)
	fmt.Fprintf(c.out, "var %s %s = %s\n_ = %s\n", b.goVar, c.em.goType(t), c.em.zeroExpr(t), b.goVar)
	return false
}

func irStmtsOrExprsUseVar(name string, stmts []*ir.Stmt, exprs ...*ir.Expr) bool {
	for _, st := range stmts {
		if irStmtUsesVar(name, st) {
			return true
		}
		// Stop scanning if a subsequent statement re-declares the same local name.
		if st != nil && st.Kind == ir.StmtLet && st.Name == name {
			return false
		}
	}
	for _, e := range exprs {
		if irExprUsesVar(name, e) {
			return true
		}
	}
	return false
}

func irStmtUsesVar(name string, st *ir.Stmt) bool {
	if st == nil {
		return false
	}
	if st.Kind == ir.StmtAssign && st.Name == name {
		return true
	}
	if irExprUsesVar(name, st.Value) || irExprUsesVar(name, st.Expr) || irExprUsesVar(name, st.Cond) {
		return true
	}
	if irStmtsOrExprsUseVar(name, st.Then) || irStmtsOrExprsUseVar(name, st.Else) || irStmtsOrExprsUseVar(name, st.Body) {
		return true
	}
	for _, arm := range st.Arms {
		if !irPatternBindsVar(name, arm.Pattern) && (irExprUsesVar(name, arm.Guard) || irExprUsesVar(name, arm.Body)) {
			return true
		}
	}
	return false
}

func irPatternBindsVar(name string, p *ir.Pattern) bool {
	if p == nil {
		return false
	}
	if p.Kind == ir.PatVar && p.Name == name {
		return true
	}
	for _, s := range p.Sub {
		if irPatternBindsVar(name, s) {
			return true
		}
	}
	for _, fp := range p.Fields {
		if irPatternBindsVar(name, fp.Pattern) {
			return true
		}
	}
	return false
}

func irExprUsesVar(name string, e *ir.Expr) bool {
	if e == nil {
		return false
	}
	switch e.Kind {
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy, ir.ExprDrop:
		return e.Name == name
	case ir.ExprLet:
		if irExprUsesVar(name, e.Value) {
			return true
		}
		if e.Name == name {
			return false
		}
		return irExprUsesVar(name, e.Body)
	case ir.ExprBlock:
		return irStmtsOrExprsUseVar(name, e.Stmts, e.Body, e.Value)
	case ir.ExprMakeClosure:
		for _, capB := range e.Captures {
			if capB.Name == name || irExprUsesVar(name, capB.Value) {
				return true
			}
		}
		return false
	}
	for _, sub := range []*ir.Expr{e.Left, e.Right, e.Cond, e.Then, e.Else, e.Target, e.Value, e.Init, e.Step, e.Body, e.Closure, e.KeyFn, e.CompArg} {
		if irExprUsesVar(name, sub) {
			return true
		}
	}
	for _, capName := range e.LiveCaptures {
		if capName == name {
			return true
		}
	}
	for _, a := range e.Args {
		if irExprUsesVar(name, a) {
			return true
		}
	}
	for _, f := range e.Fields {
		if irExprUsesVar(name, f.Value) {
			return true
		}
	}
	for _, arm := range e.Arms {
		if !irPatternBindsVar(name, arm.Pattern) && (irExprUsesVar(name, arm.Guard) || irExprUsesVar(name, arm.Body)) {
			return true
		}
	}
	for _, br := range e.Branches {
		if irExprUsesVar(name, br.Expr) {
			return true
		}
	}
	for _, sa := range e.SelectArms {
		if irExprUsesVar(name, sa.Source) {
			return true
		}
		if sa.BindVar != name && (irExprUsesVar(name, sa.Guard) || irExprUsesVar(name, sa.Body)) {
			return true
		}
	}
	for _, li := range e.Inits {
		if irExprUsesVar(name, li.Value) {
			return true
		}
	}
	return false
}

func (c *exprCompiler) emitP2ExprTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	c.em.needsP2P3Runtime = true
	c.em.useHelper("p2p3types")
	rtOut := c.em.resolveAlias(targetType)
	switch e.Kind {
	case ir.ExprPerform:
		reqExpr := e.Value
		if reqExpr == nil && len(e.Args) > 0 {
			reqExpr = e.Args[0]
		}
		reqV := "F5Unit{}"
		if reqExpr != nil {
			v, term := c.emitExpr(scope, reqExpr)
			if term {
				return true
			}
			reqV = v
		}
		if rtOut != nil && rtOut.Kind == ir.TypeTicket {
			f5ctx := c.em.useImport("f5ctx", "context")
			resGo := c.em.goType(rtOut.Elem)
			tkVar := fmt.Sprintf("_tk_%d", c.em.allocID())
			doneVar := fmt.Sprintf("_tkDone_%d", c.em.allocID())
			stVar := fmt.Sprintf("_tkState_%d", c.em.allocID())
			tidVar := fmt.Sprintf("_tkID_%d", c.em.allocID())
			opVar := fmt.Sprintf("_tkOp_%d", c.em.allocID())
			rawVar := fmt.Sprintf("_tkRaw_%d", c.em.allocID())
			rerrVar := fmt.Sprintf("_tkResErr_%d", c.em.allocID())
			capV := c.emitCaptureJSON(scope, e)
			c.em.useHelper("trap")
			fmt.Fprintf(c.out, "var %s F5Ticket[%s]\n{\n", tkVar, resGo)
			fmt.Fprintf(c.out, "\ttctx, tcancel := %s.WithCancel(f5rt.ctx)\n", f5ctx)
			fmt.Fprintf(c.out, "\t%s, %s, %s, %s := f5rt.reserveTicketEffect(f5EffectSpecs[%q], %s, %q, %s, tcancel)\n",
				tidVar, opVar, rawVar, rerrVar, e.Effect, reqV, e.ContinuationID, capV)
			fmt.Fprintf(c.out, "\tif %s != nil { tcancel(); panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n",
				rerrVar, string(ir.ErrEffect), rerrVar)
			fmt.Fprintf(c.out, "\t%s := make(chan struct{})\n", doneVar)
			fmt.Fprintf(c.out, "\t%s := &f5TicketState[%s]{doneCh: %s}\n", stVar, resGo, doneVar)
			fmt.Fprintf(c.out, "\t%s = F5Ticket[%s]{ID: %s, Effect: %q, doneCh: %s, state: %s, cancel: tcancel, rt: f5rt}\n",
				tkVar, resGo, tidVar, e.Effect, doneVar, stVar)
			fmt.Fprintf(c.out, "\tf5rt.dispatchOrStageTicket(f5EffectSpecs[%q], %s, %s, func(v bool) { %s.staged.Store(v) }, func() {\n\t\tdefer tcancel()\n\t\tdefer %s.closeDone()\n\t\tvar res %s\n", e.Effect, tidVar, opVar, stVar, stVar, resGo)
			fmt.Fprintf(c.out, "\t\t_, err := f5rt.performEffectReserved(tctx, f5EffectSpecs[%q], %s, %s, %s, &res, %d, %q, true, false)\n",
				e.Effect, tidVar, opVar, rawVar, e.TimeoutMS, e.ContinuationID)
			fmt.Fprintf(c.out, "\t\t%s.mu.Lock(); %s.val = res; %s.err = err; %s.ready = true; %s.mu.Unlock()\n\t})\n}\n", stVar, stVar, stVar, stVar, stVar)
			if target != "" {
				fmt.Fprintf(c.out, "%s = %s\n", target, tkVar)
			}
			return false
		}
		if target == "" {
			capV := c.emitCaptureJSON(scope, e)
			errVar := fmt.Sprintf("_effErr_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s := f5rt.performEffectDiscarded(f5rt.ctx, f5EffectSpecs[%q], %s, %d, %q, %s)\n",
				errVar, e.Effect, reqV, e.TimeoutMS, e.ContinuationID, capV)
			c.em.useHelper("trap")
			fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", errVar, string(ir.ErrEffect), errVar)
			return false
		}
		resVar := fmt.Sprintf("_effRes_%d", c.em.allocID())
		errVar := fmt.Sprintf("_effErr_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s\n", resVar, c.em.goType(targetType))
		fmt.Fprintf(c.out, "_, %s := f5rt.performEffect(f5rt.ctx, f5EffectSpecs[%q], %s, &%s, %d, %q)\n",
			errVar, e.Effect, reqV, resVar, e.TimeoutMS, e.ContinuationID)
		c.em.useHelper("trap")
		fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n", errVar, string(ir.ErrEffect), errVar)
		fmt.Fprintf(c.out, "%s = %s\n", target, resVar)
		return false

	case ir.ExprCheckpoint:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		isRes := rtOut != nil && rtOut.Kind == ir.TypeResult
		okT := rtOut
		if isRes {
			okT = c.em.resolveAlias(rtOut.Elem)
		}
		switch okT.Kind {
		case ir.TypeBytes:
			f5json := c.em.useImport("f5json", "encoding/json")
			rawV := fmt.Sprintf("_ckB_%d", c.em.allocID())
			envV := fmt.Sprintf("_ckEnv_%d", c.em.allocID())
			errV := fmt.Sprintf("_ckE_%d", c.em.allocID())
			fmt.Fprintf(c.out, "var %s []byte\n%s, %s := %s.Marshal(%s)\n", envV, rawV, errV, f5json, v)
			fmt.Fprintf(c.out, "if %s == nil { %s, %s = f5SealExprCheckpoint(%s) }\n", errV, envV, errV, rawV)
			if isRes {
				fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[[]byte, %s]{Ok: false, Err: %s} } else { %s = F5Result[[]byte, %s]{Ok: true, Val: %s} }\n",
					errV, target, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "checkpoint failed"),
					target, c.em.goType(rtOut.Err), envV)
			} else {
				fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = %s\n", errV, string(ir.ErrSerializable), errV, target, envV)
			}
		case ir.TypeUnit:
			if isRes {
				fmt.Fprintf(c.out, "%s = F5Result[F5Unit, %s]{Ok: true, Val: F5Unit{}}\n", target, c.em.goType(rtOut.Err))
			} else {
				fmt.Fprintf(c.out, "_ = %s\n%s = F5Unit{}\n", v, target)
			}
		default:
			if isRes {
				fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), v)
			} else {
				fmt.Fprintf(c.out, "%s = %s\n", target, v)
			}
		}
		return false

	case ir.ExprRestore:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		isRes := rtOut != nil && rtOut.Kind == ir.TypeResult
		stateT := rtOut
		if isRes {
			stateT = c.em.resolveAlias(rtOut.Elem)
		}
		schemaVer := "1"
		if c.em.prog.Metadata != nil && c.em.prog.Metadata["schema_version"] != "" {
			schemaVer = c.em.prog.Metadata["schema_version"]
		}
		pinErr := ""
		var expPinsLit string
		if e.ExpectedPins != nil {
			if e.ExpectedPins.SourceDigest != "" && e.ExpectedPins.SourceDigest != c.em.sourceDigest {
				pinErr = "source digest pin mismatch"
			} else if e.ExpectedPins.InterfaceDigest != "" && e.ExpectedPins.InterfaceDigest != c.em.interfaceDigest {
				pinErr = "interface digest pin mismatch"
			} else if e.ExpectedPins.PlanDigest != "" && e.ExpectedPins.PlanDigest != c.em.planDigest {
				pinErr = "plan digest pin mismatch"
			} else if e.ExpectedPins.SchemaVersion != "" && e.ExpectedPins.SchemaVersion != schemaVer {
				pinErr = "schema version pin mismatch"
			} else if e.ExpectedPins.CompilerProfile != "" && e.ExpectedPins.CompilerProfile != c.em.prog.Profile.Name {
				pinErr = "compiler profile pin mismatch"
			}
			expPinsLit = fmt.Sprintf("&F5VersionPins{SourceDigest: %q, InterfaceDigest: %q, PlanDigest: %q, SchemaVersion: %q, CompilerProfile: %q}",
				e.ExpectedPins.SourceDigest, e.ExpectedPins.InterfaceDigest, e.ExpectedPins.PlanDigest, e.ExpectedPins.SchemaVersion, e.ExpectedPins.CompilerProfile)
		} else {
			expPinsLit = "nil"
		}
		if pinErr != "" {
			if isRes {
				fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, pinErr))
				return false
			}
			fmt.Fprintf(c.out, "panic(F5TrapError{Code: %q, Message: %q})\n", string(ir.ErrProtocol), pinErr)
			return false
		}
		srcT := c.em.resolveAlias(c.exprType(scope, e.Value))
		outV := fmt.Sprintf("_rst_%d", c.em.allocID())
		errV := fmt.Sprintf("_rstE_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s\nvar %s error\n", outV, c.em.goType(stateT), errV)
		f5json := c.em.useImport("f5json", "encoding/json")
		if srcT.Kind == ir.TypeBytes || srcT.Kind == ir.TypeUtf8 {
			stRawV := fmt.Sprintf("_rstRaw_%d", c.em.allocID())
			fmt.Fprintf(c.out, "var %s []byte\n%s, %s = f5OpenExprCheckpoint([]byte(%s), %s)\n", stRawV, stRawV, errV, v, expPinsLit)
			fmt.Fprintf(c.out, "if %s == nil { %s = %s.Unmarshal(%s, &%s) }\n", errV, errV, f5json, stRawV, outV)
		} else {
			fmt.Fprintf(c.out, "if rb, me := %s.Marshal(%s); me != nil { %s = me } else { %s = %s.Unmarshal(rb, &%s) }\n", f5json, v, errV, errV, f5json, outV)
		}
		if isRes {
			fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[%s, %s]{Ok: false, Err: %s} } else { %s = F5Result[%s, %s]{Ok: true, Val: %s} }\n",
				errV, target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "restore failed"),
				target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), outV)
		} else {
			fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = %s\n", errV, string(ir.ErrProtocol), errV, target, outV)
		}
		return false

	case ir.ExprReconcile:
		tkV, term1 := c.emitExpr(scope, e.Target)
		if term1 {
			return true
		}
		opV, term2 := c.emitExpr(scope, e.Value)
		if term2 {
			return true
		}
		resGo := c.em.goType(rtOut.Elem)
		valVar := fmt.Sprintf("_recV_%d", c.em.allocID())
		errVar := fmt.Sprintf("_recE_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := %s.Await()\n", valVar, errVar, tkV)
		if rtOut.Kind == ir.TypeResult || rtOut.Kind == ir.TypeOption {
			f5fmt := c.em.useImport("f5fmt", "fmt")
			f5json := c.em.useImport("f5json", "encoding/json")
			fmt.Fprintf(c.out, "if %s != nil && f5rt != nil {\n", errVar)
			fmt.Fprintf(c.out, "\tif rr, re, handled := f5rt.reconcileEffect(%s.ID, %s.Effect, %s.Sprint(%s), %s); handled {\n", tkV, tkV, f5fmt, opV, errVar)
			fmt.Fprintf(c.out, "\t\tif re != nil { %s = re } else if rr.Err != \"\" { %s = %s.Errorf(\"%%s\", rr.Err) } else if len(rr.Payload) > 0 { %s = %s.Unmarshal(rr.Payload, &%s) } else { %s = nil }\n\t}\n}\n",
				errVar, errVar, f5fmt, errVar, f5json, valVar, errVar)
			if rtOut.Kind == ir.TypeResult {
				fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[%s, %s]{Ok: false, Err: %s} } else { %s = F5Result[%s, %s]{Ok: true, Val: %s} }\n",
					errVar, target, resGo, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "reconcile failed"),
					target, resGo, c.em.goType(rtOut.Err), valVar)
			} else {
				fmt.Fprintf(c.out, "if %s != nil { %s = F5Option[%s]{Some: false} } else { %s = F5Option[%s]{Some: true, Val: %s} }\n",
					errVar, target, resGo, target, resGo, valVar)
			}
		} else {
			fmt.Fprintf(c.out, "_ = %s\nif %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = %s\n",
				opV, errVar, string(ir.ErrEffect), errVar, target, valVar)
		}
		return false
	}
	return false
}
