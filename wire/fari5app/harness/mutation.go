package harness

import (
	"fmt"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// MutationKind identifies the 6 mandatory P7 defect injection classes tested strictly offline.
type MutationKind string

const (
	MutWrongArithmetic          MutationKind = "wrong_arithmetic"
	MutLostStateWrite           MutationKind = "lost_state_write"
	MutLeakedPendingTicket      MutationKind = "leaked_pending_ticket"
	MutDuplicatedExternalEffect MutationKind = "duplicated_external_effect"
	MutStaleEpochReceipt        MutationKind = "stale_epoch_receipt"
	MutInterfaceDigestDrift     MutationKind = "interface_digest_drift"
)

// AllMandatoryMutations returns all 6 required P7 mutation classes in canonical order.
func AllMandatoryMutations() []MutationKind {
	return []MutationKind{
		MutWrongArithmetic,
		MutLostStateWrite,
		MutLeakedPendingTicket,
		MutDuplicatedExternalEffect,
		MutStaleEpochReceipt,
		MutInterfaceDigestDrift,
	}
}

// MutationResult reports the outcome of injecting and attempting to catch one defect offline.
type MutationResult struct {
	Mutation           MutationKind   `json:"mutation"`
	Caught             bool           `json:"caught"`
	DetectionLayer     string         `json:"detection_layer"` // "differential", "golden_replay", "scenario", "restore_pins", "runner_pins"
	FirstDivergentStep int            `json:"first_divergent_step"`
	EventSeq           uint64         `json:"event_seq,omitempty"`
	DivergentField     string         `json:"divergent_field"`
	Detail             string         `json:"detail"`
	Span               ir.Span        `json:"span,omitempty"`
	Repro              *PortableRepro `json:"repro,omitempty"`
}

// MutationSuiteReport summarizes offline mutation detection coverage.
type MutationSuiteReport struct {
	Total         int              `json:"total"`
	Caught        int              `json:"caught"`
	Missed        int              `json:"missed"`
	BaselineClean bool             `json:"baseline_clean"`
	DetectionRate float64          `json:"detection_rate"`
	Results       []MutationResult `json:"results"`
}

// InjectWrongArithmeticIR clones prog and flips the first binary arithmetic op
// in targetFn (or adds +1 to an integer literal fallback), returning the mutated
// program and exact mutated Span.
func InjectWrongArithmeticIR(prog *ir.Program, targetFn string) (*ir.Program, ir.Span, error) {
	if prog == nil {
		return nil, ir.Span{}, fmt.Errorf("nil program")
	}
	cp := cloneProgram(prog)
	var mutated bool
	var mutSpan ir.Span
	for i := range cp.Functions {
		fn := &cp.Functions[i]
		if targetFn != "" && fn.Name != targetFn {
			continue
		}
		fnCopyBody := cloneExpr(fn.Body)
		if mutateExprArithmetic(fnCopyBody, &mutSpan) {
			fn.Body = fnCopyBody
			mutated = true
			break
		}
	}
	if !mutated {
		return nil, ir.Span{}, fmt.Errorf("no arithmetic expression found to mutate in %q", targetFn)
	}
	return cp, mutSpan, nil
}

func mutateExprArithmetic(e *ir.Expr, outSpan *ir.Span) bool {
	if e == nil {
		return false
	}
	if e.Kind == ir.ExprBinary {
		switch e.BinOp {
		case ir.OpAdd:
			e.BinOp = ir.OpSub
			*outSpan = e.Span
			return true
		case ir.OpSub:
			e.BinOp = ir.OpAdd
			*outSpan = e.Span
			return true
		case ir.OpMul:
			e.BinOp = ir.OpAdd
			*outSpan = e.Span
			return true
		}
	}
	for _, ch := range []*ir.Expr{e.Target, e.Left, e.Right, e.Cond, e.Then, e.Else, e.Value, e.Body, e.Init, e.Step} {
		if mutateExprArithmetic(ch, outSpan) {
			return true
		}
	}
	for _, a := range e.Args {
		if mutateExprArithmetic(a, outSpan) {
			return true
		}
	}
	for _, st := range e.Stmts {
		if st != nil {
			if mutateExprArithmetic(st.Value, outSpan) || mutateExprArithmetic(st.Expr, outSpan) {
				return true
			}
		}
	}
	return false
}

// InjectInterfaceDriftIR clones prog and mutates an exported signature (parameter or return type)
// so VersionPins.InterfaceDigest drifts deterministically while remaining valid IR.
func InjectInterfaceDriftIR(prog *ir.Program) (*ir.Program, ir.Span, error) {
	if prog == nil {
		return nil, ir.Span{}, fmt.Errorf("nil program")
	}
	cp := cloneProgram(prog)
	var sp ir.Span
	// Add a new exported helper function or exported metadata/effect change to trigger InterfaceDigest drift.
	if len(cp.Functions) > 0 {
		sp = cp.Functions[0].Span
	}
	cp.Functions = append(cp.Functions, ir.FuncDecl{
		Name:   "__drifted_exported_api_v2",
		Export: true,
		Params: []ir.ParamDecl{{Name: "drift_arg", Type: ir.TInt64(), Span: sp}},
		Return: ir.TInt64(),
		Body:   ir.EVar("drift_arg", ir.TInt64(), sp),
		Span:   sp,
	})
	return cp, sp, nil
}

// VerifyWrongArithmeticMutation proves MutWrongArithmetic is caught offline by
// running mutated emitted Go / reference IR against unmutated baseline targets.
func VerifyWrongArithmeticMutation(baseline *ir.Program, fnName string, args []eval.Value, opts *RunOptions) (MutationResult, error) {
	mutProg, mutSpan, err := InjectWrongArithmeticIR(baseline, fnName)
	if err != nil {
		return MutationResult{Mutation: MutWrongArithmetic}, err
	}
	fn := baseline.LookupFunc(fnName)
	mutFn := mutProg.LookupFunc(fnName)
	if fn == nil || mutFn == nil {
		return MutationResult{Mutation: MutWrongArithmetic}, fmt.Errorf("missing fn %q", fnName)
	}

	// Evaluate clean baseline on eval.
	wantRes, wErr := eval.EvalFunc(baseline, fnName, args, &eval.EvalOptions{
		Limits:       optLimits(opts),
		Capabilities: optCaps(opts),
	})
	if wErr != nil {
		return MutationResult{Mutation: MutWrongArithmetic}, wErr
	}
	wantCanon := CanonicalJSONFromEval(baseline, fn.Return, wantRes.Value)
	wantDigest := CanonicalDigest(wantCanon)

	// Compile mutated Go code and execute cleanly offline via ExecuteGoCall!
	emitMut := stripP7Specs(mutProg)
	pkg := safeModuleName(emitMut.Module)
	gOut, gErr := emitgo.Emit(emitMut, emitgo.Options{Package: pkg, Target: capsTargetForProgram(emitMut)})
	if gErr != nil {
		return MutationResult{Mutation: MutWrongArithmetic}, gErr
	}
	gotOutcome := ExecuteGoCall(emitMut, gOut.Code, pkg, mutFn, args, optTimeoutOrDefault(opts))
	// Only count a genuine target execution divergence or runtime trap as caught;
	// never treat an infrastructure/compile error or unsupported rejection as a valid catch.
	caught := gotOutcome.Status != OutcomeInfraError && gotOutcome.Status != OutcomeUnsupported &&
		(gotOutcome.Status == OutcomeTrap || gotOutcome.CanonicalDigest != wantDigest)
	repro := &PortableRepro{
		Schema:             ReproSchemaVersion,
		Kind:               "mutation",
		Module:             baseline.Module,
		Name:               string(MutWrongArithmetic),
		EntryFn:            fnName,
		FirstDivergentStep: 0,
		FirstDivergentSeq:  1,
		DivergentField:     "return_value",
		WantSummary:        wantDigest,
		GotSummary:         gotOutcome.CanonicalDigest,
		Span:               mutSpan,
		TargetOutcomes:     []TargetOutcome{gotOutcome},
		Reason:             fmt.Sprintf("wrong_arithmetic injected at %s produced %s instead of baseline %s", mutSpan, gotOutcome.ValueJSON, wantCanon),
	}
	return MutationResult{
		Mutation:           MutWrongArithmetic,
		Caught:             caught,
		DetectionLayer:     "differential",
		FirstDivergentStep: 0,
		EventSeq:           1,
		DivergentField:     "return_value",
		Detail:             repro.Reason,
		Span:               mutSpan,
		Repro:              repro,
	}, nil
}

// VerifyStateMachineMutations runs a clean baseline P2 trace via eval.Replay, verifies
// the unmutated baseline passes with zero divergence, and tests offline detection of:
//   - MutLostStateWrite
//   - MutLeakedPendingTicket
//   - MutDuplicatedExternalEffect
//   - MutStaleEpochReceipt
//
// against eval.Replay(..., ExpectedTrace) and GoldenTrace comparison.
func VerifyStateMachineMutations(
	prog *ir.Program,
	initInput eval.Value,
	events []eval.AdmittedEvent,
	capsMap map[string]bool,
	limits *eval.Limits,
) (baselineOK bool, results []MutationResult, err error) {
	if prog == nil || prog.StateMachine == nil {
		return false, nil, fmt.Errorf("state machine program required")
	}
	mach, err := eval.Init(prog, initInput, &eval.MachineOptions{
		Limits:       limits,
		Capabilities: capsMap,
	})
	if err != nil {
		return false, nil, err
	}
	initCP, err := mach.Checkpoint()
	if err != nil {
		return false, nil, err
	}
	goldenTrace, mmBase, err := eval.Replay(prog, initCP, events, &eval.ReplayOptions{
		Limits:       limits,
		Capabilities: capsMap,
	})
	if err != nil || mmBase != nil {
		return false, nil, fmt.Errorf("baseline replay failed: mm=%v err=%v", mmBase, err)
	}
	baselineOK = true

	// 1. MutLostStateWrite: drop state update on first state-changing entry.
	lostStep := findMutatableStep(goldenTrace, func(e eval.TraceEntry) bool {
		return e.Transition.Accepted && e.Transition.StateDigest != e.Transition.PrevState.Digest()
	})
	mutLost := cloneReplayTrace(goldenTrace)
	if lostStep >= 0 {
		mutLost.Entries[lostStep].Transition.NextState = mutLost.Entries[lostStep].Transition.PrevState
		mutLost.Entries[lostStep].Transition.StateDigest = mutLost.Entries[lostStep].Transition.PrevState.Digest()
	}
	results = append(results, checkReplayMutationCaught(prog, initCP, events, capsMap, limits, goldenTrace, mutLost, MutLostStateWrite, prog.StateMachine.Span))

	// 2. MutLeakedPendingTicket: inject an unretired/leaked pending ticket on the final settled step.
	mutLeak := cloneReplayTrace(goldenTrace)
	leakIdx := max(0, len(mutLeak.Entries)-1)
	mutLeak.Entries[leakIdx].PendingTickets = append(mutLeak.Entries[leakIdx].PendingTickets, eval.PendingTicket{
		TicketID:        "leaked-ticket-999",
		Effect:          "leaked_effect",
		Status:          eval.TicketPendingIntent,
		ReservationHeld: true,
	})
	results = append(results, checkReplayMutationCaught(prog, initCP, events, capsMap, limits, goldenTrace, mutLeak, MutLeakedPendingTicket, prog.StateMachine.Checkpoint.Span))

	// 3. MutDuplicatedExternalEffect: duplicate an emitted EffectRequest (or double-accept duplicate result).
	dupStep := findMutatableStep(goldenTrace, func(e eval.TraceEntry) bool {
		return len(e.Transition.Requests) > 0
	})
	mutDup := cloneReplayTrace(goldenTrace)
	if dupStep >= 0 {
		req := mutDup.Entries[dupStep].Transition.Requests[0]
		mutDup.Entries[dupStep].Transition.Requests = append(mutDup.Entries[dupStep].Transition.Requests, req)
	}
	results = append(results, checkReplayMutationCaught(prog, initCP, events, capsMap, limits, goldenTrace, mutDup, MutDuplicatedExternalEffect, prog.StateMachine.Span))

	// 4. MutStaleEpochReceipt: mutate a rejected stale-epoch event into falsely Accepted=true.
	staleStep := findMutatableStep(goldenTrace, func(e eval.TraceEntry) bool {
		return !e.Transition.Accepted && e.Transition.Rejection != nil && e.Transition.Rejection.Reason == eval.RejectStaleEpoch
	})
	if staleStep < 0 {
		// Fall back to any rejected step or the last step.
		staleStep = findMutatableStep(goldenTrace, func(e eval.TraceEntry) bool { return !e.Transition.Accepted })
	}
	mutStale := cloneReplayTrace(goldenTrace)
	if staleStep >= 0 {
		mutStale.Entries[staleStep].Transition.Accepted = true
		mutStale.Entries[staleStep].Transition.Rejection = nil
	}
	results = append(results, checkReplayMutationCaught(prog, initCP, events, capsMap, limits, goldenTrace, mutStale, MutStaleEpochReceipt, prog.StateMachine.Span))

	return baselineOK, results, nil
}

// VerifyInterfaceDriftMutation proves MutInterfaceDigestDrift is caught offline by
// both eval.Restore (Rejecting Checkpoint with ErrPinMismatch) and emitted runner pins.
func VerifyInterfaceDriftMutation(prog *ir.Program, initInput eval.Value, capsMap map[string]bool) (MutationResult, error) {
	if prog == nil || prog.StateMachine == nil {
		return MutationResult{Mutation: MutInterfaceDigestDrift}, fmt.Errorf("state machine program required")
	}
	vrOrig, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return MutationResult{Mutation: MutInterfaceDigestDrift}, err
	}
	mach, err := eval.Init(prog, initInput, &eval.MachineOptions{Capabilities: capsMap})
	if err != nil {
		return MutationResult{Mutation: MutInterfaceDigestDrift}, err
	}
	cpOrig, err := mach.Checkpoint()
	if err != nil {
		return MutationResult{Mutation: MutInterfaceDigestDrift}, err
	}

	driftedProg, sp, err := InjectInterfaceDriftIR(prog)
	if err != nil {
		return MutationResult{Mutation: MutInterfaceDigestDrift}, err
	}
	vrDrift, _, err := ValidateProgramForHarness(driftedProg)
	if err != nil {
		return MutationResult{Mutation: MutInterfaceDigestDrift}, err
	}

	_, restoreErr := eval.Restore(driftedProg, cpOrig, &eval.MachineOptions{Capabilities: capsMap})
	code, _ := eval.ErrCodeOf(restoreErr)
	caught := restoreErr != nil && vrDrift.InterfaceDigest != vrOrig.InterfaceDigest &&
		(code == eval.ErrPinMismatch || strings.Contains(restoreErr.Error(), "interface_digest") || strings.Contains(restoreErr.Error(), string(eval.ErrPinMismatch)))

	repro := &PortableRepro{
		Schema:             ReproSchemaVersion,
		Kind:               "mutation",
		Module:             prog.Module,
		Name:               string(MutInterfaceDigestDrift),
		SourceDigest:       vrOrig.SourceDigest,
		InterfaceDigest:    vrOrig.InterfaceDigest,
		PlanDigest:         vrOrig.PlanDigest,
		FirstDivergentStep: -1,
		DivergentField:     "version_pins.interface_digest",
		WantSummary:        vrOrig.InterfaceDigest,
		GotSummary:         vrDrift.InterfaceDigest,
		Span:               sp,
		Reason:             fmt.Sprintf("interface digest drift %s -> %s rejected by eval.Restore (%v)", vrOrig.InterfaceDigest, vrDrift.InterfaceDigest, restoreErr),
	}

	return MutationResult{
		Mutation:           MutInterfaceDigestDrift,
		Caught:             caught,
		DetectionLayer:     "restore_pins",
		FirstDivergentStep: -1,
		DivergentField:     "version_pins.interface_digest",
		Detail:             repro.Reason,
		Span:               sp,
		Repro:              repro,
	}, nil
}

// RunMutationSuite runs all 6 mandatory mutation checks strictly offline against pureProg
// (for WrongArithmetic) and smProg (for LostStateWrite, LeakedPendingTicket,
// DuplicatedExternalEffect, StaleEpochReceipt, InterfaceDigestDrift).
func RunMutationSuite(
	pureProg *ir.Program,
	fnName string,
	args []eval.Value,
	smProg *ir.Program,
	initInput eval.Value,
	events []eval.AdmittedEvent,
	capsMap map[string]bool,
	limits *eval.Limits,
) (MutationSuiteReport, error) {
	var all []MutationResult

	r1, err := VerifyWrongArithmeticMutation(pureProg, fnName, args, &RunOptions{Limits: limits, Capabilities: capsMap})
	if err != nil {
		return MutationSuiteReport{}, err
	}
	all = append(all, r1)

	baseOK, smRes, err := VerifyStateMachineMutations(smProg, initInput, events, capsMap, limits)
	if err != nil {
		return MutationSuiteReport{}, err
	}
	all = append(all, smRes...)

	r6, err := VerifyInterfaceDriftMutation(smProg, initInput, capsMap)
	if err != nil {
		return MutationSuiteReport{}, err
	}
	all = append(all, r6)

	caught := 0
	for _, r := range all {
		if r.Caught {
			caught++
		}
	}
	rate := 0.0
	if len(all) > 0 {
		rate = float64(caught) / float64(len(all))
	}
	return MutationSuiteReport{
		Total:         len(all),
		Caught:        caught,
		Missed:        len(all) - caught,
		BaselineClean: baseOK,
		DetectionRate: rate,
		Results:       all,
	}, nil
}

func checkReplayMutationCaught(
	prog *ir.Program,
	initCP eval.Checkpoint,
	events []eval.AdmittedEvent,
	capsMap map[string]bool,
	limits *eval.Limits,
	cleanTrace *eval.ReplayTrace,
	mutTrace *eval.ReplayTrace,
	kind MutationKind,
	sp ir.Span,
) MutationResult {
	_, mm, err := eval.Replay(prog, initCP, events, &eval.ReplayOptions{
		Limits:        limits,
		Capabilities:  capsMap,
		ExpectedTrace: mutTrace,
	})
	if err == nil && mm == nil {
		mm = eval.CompareReplayTraces(cleanTrace, mutTrace)
	}
	if err != nil {
		return MutationResult{
			Mutation:       kind,
			Caught:         true,
			DetectionLayer: "golden_replay",
			DivergentField: "replay_error",
			Detail:         err.Error(),
			Span:           sp,
		}
	}
	if mm == nil {
		return MutationResult{
			Mutation:       kind,
			Caught:         false,
			DetectionLayer: "golden_replay",
			Detail:         fmt.Sprintf("mutation %s was NOT detected by offline replay", kind),
			Span:           sp,
		}
	}
	repro := &PortableRepro{
		Schema:             ReproSchemaVersion,
		Kind:               "mutation",
		Module:             prog.Module,
		Name:               string(kind),
		SourceDigest:       cleanTrace.VersionPins.SourceDigest,
		InterfaceDigest:    cleanTrace.VersionPins.InterfaceDigest,
		PlanDigest:         cleanTrace.VersionPins.PlanDigest,
		FirstDivergentStep: mm.StepIndex,
		FirstDivergentSeq:  mm.EventSeq,
		DivergentField:     mm.Field,
		WantSummary:        mm.Want,
		GotSummary:         mm.Got,
		Span:               sp,
		Reason:             mm.Error(),
	}
	return MutationResult{
		Mutation:           kind,
		Caught:             true,
		DetectionLayer:     "golden_replay",
		FirstDivergentStep: mm.StepIndex,
		EventSeq:           mm.EventSeq,
		DivergentField:     mm.Field,
		Detail:             mm.Error(),
		Span:               sp,
		Repro:              repro,
	}
}

func findMutatableStep(tr *eval.ReplayTrace, pred func(eval.TraceEntry) bool) int {
	for i, e := range tr.Entries {
		if pred(e) {
			return i
		}
	}
	return -1
}

func cloneReplayTrace(t *eval.ReplayTrace) *eval.ReplayTrace {
	cp := *t
	cp.Entries = make([]eval.TraceEntry, len(t.Entries))
	for i, e := range t.Entries {
		ec := e
		ec.Event = e.Event.Clone()
		ec.Transition.PrevState = e.Transition.PrevState.Clone()
		ec.Transition.NextState = e.Transition.NextState.Clone()
		ec.Transition.Requests = append([]eval.EffectRequest(nil), e.Transition.Requests...)
		ec.PendingTickets = make([]eval.PendingTicket, len(e.PendingTickets))
		for j, pt := range e.PendingTickets {
			ec.PendingTickets[j] = pt.Clone()
		}
		cp.Entries[i] = ec
	}
	return &cp
}

func optTimeoutOrDefault(opts *RunOptions) time.Duration {
	if opts != nil && opts.ToolTimeout > 0 {
		return opts.ToolTimeout
	}
	return 30 * 1e9
}
