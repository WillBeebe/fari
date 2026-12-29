package harness

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func resolveScenarioTargets(sc ir.ScenarioSpec, opts *RunOptions) []TargetKind {
	if opts != nil && len(opts.Targets) > 0 {
		return NormalizeTargets(opts.Targets)
	}
	if sc.Differential {
		return AllSupportedTargets()
	}
	return []TargetKind{TargetEval}
}

func withResolvedTargets(opts *RunOptions, targets []TargetKind, seed uint64) *RunOptions {
	var cp RunOptions
	if opts != nil {
		cp = *opts
	}
	cp.Targets = targets
	if cp.Seed == 0 && seed != 0 {
		cp.Seed = seed
	}
	return &cp
}

func firstUnknownTarget(targets []TargetKind) (TargetKind, bool) {
	for _, tg := range targets {
		if !IsKnownTarget(tg) {
			return tg, true
		}
	}
	return "", false
}

func isStaticTargetFailure(res *ScenarioResult) bool {
	if res == nil {
		return false
	}
	if res.Repro != nil && (res.Repro.DivergentField == "target_unsupported" || res.Repro.DivergentField == "target_infra_error") {
		return true
	}
	for _, o := range res.TargetOutcomes {
		if o.Status == OutcomeUnsupported || o.Status == OutcomeInfraError {
			return true
		}
	}
	return false
}

// RunScenario executes sc against prog using the reference evaluator plus EVERY requested
// target in opts.Targets (or all supported targets when sc.Differential is true and opts.Targets
// is unset). Requested non-reference targets always execute target code or fail closed with an
// explicit OutcomeUnsupported/OutcomeInfraError reason; never silently skipped.
// On behavioral failure, RunScenario automatically delta-debugs failing events into a minimal PortableRepro.
func RunScenario(prog *ir.Program, sc ir.ScenarioSpec, givens []GivenBinding, opts *RunOptions) (*ScenarioResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return nil, err
	}

	if sc.Seed == 0 && opts != nil && opts.Seed != 0 {
		sc.Seed = opts.Seed
	}
	targets := resolveScenarioTargets(sc, opts)
	effOpts := withResolvedTargets(opts, targets, sc.Seed)

	clk := NewVirtualClock(sc.VirtualClockInit)
	evalRes, err := evalScenarioOnce(prog, vr, sc, givens, clk, targets, effOpts)
	if err != nil {
		return nil, err
	}
	if evalRes.Passed || len(sc.Events) <= 1 || (opts != nil && opts.GoldenTrace != nil) || isStaticTargetFailure(evalRes) {
		return evalRes, nil
	}

	shrinkMax := optShrinkMax(opts, 50)
	minSC, shrinkSteps, minRes, shrinkErr := shrinkScenarioSpecWithBaseline(sc, evalRes, shrinkMax, func(cand ir.ScenarioSpec) (*ScenarioResult, error) {
		candClk := NewVirtualClock(cand.VirtualClockInit)
		return evalScenarioOnce(prog, vr, cand, givens, candClk, targets, effOpts)
	})
	if shrinkErr == nil && minRes != nil && !minRes.Passed && minRes.Repro != nil {
		minRes.Repro.ShrinkSteps = shrinkSteps
		minRes.Repro.OriginalLen = len(sc.Events)
		minRes.Repro.MinimizedLen = len(minSC.Events)
		minRes.Repro.Seed = sc.Seed
		evalRes.Repro = minRes.Repro
	}
	return evalRes, nil
}

func evalScenarioOnce(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	givens []GivenBinding,
	clk *VirtualClock,
	targets []TargetKind,
	opts *RunOptions,
) (*ScenarioResult, error) {
	if badTg, hasUnknown := firstUnknownTarget(targets); hasUnknown {
		msg := fmt.Sprintf("unsupported target %q (supported: eval, go, python, js, otp)", badTg)
		out := unsupportedTargetOutcome(badTg, msg)
		rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, nil, -1, 0, "target_unsupported", "supported target", msg, msg, sc.Span)
		rep.TargetOutcomes = []TargetOutcome{out}
		return &ScenarioResult{
			Scenario:       sc.Name,
			Passed:         false,
			VirtualClock:   clk,
			TargetOutcomes: []TargetOutcome{out},
			Repro:          rep,
			Error:          msg,
		}, nil
	}

	givenVals, givenTypes, err := evaluateGivens(prog, givens, clk.NowMS(), optLimits(opts), optCaps(opts))
	if err != nil {
		return nil, err
	}
	if prog.StateMachine != nil {
		return runStateMachineScenario(prog, vr, sc, givenVals, clk, targets, opts)
	}
	return runFunctionalScenario(prog, vr, sc, givenVals, givenTypes, clk, targets, opts)
}

func newScenarioRepro(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	entryFn string,
	inputs []NamedInput,
	step int,
	seq uint64,
	field, want, got, reason string,
	sp ir.Span,
) *PortableRepro {
	return &PortableRepro{
		Schema:             ReproSchemaVersion,
		Kind:               "scenario",
		Module:             prog.Module,
		Name:               sc.Name,
		EntryFn:            entryFn,
		Seed:               sc.Seed,
		SourceDigest:       vr.SourceDigest,
		InterfaceDigest:    vr.InterfaceDigest,
		PlanDigest:         vr.PlanDigest,
		Inputs:             inputs,
		Faults:             append([]ir.FaultInjectionSpec(nil), sc.Faults...),
		FirstDivergentStep: step,
		FirstDivergentSeq:  seq,
		DivergentField:     field,
		WantSummary:        want,
		GotSummary:         got,
		Span:               sp,
		OriginalLen:        len(sc.Events),
		MinimizedLen:       len(sc.Events),
		Reason:             reason,
	}
}

func runStateMachineScenario(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	givenVals []NamedInput,
	clk *VirtualClock,
	targets []TargetKind,
	opts *RunOptions,
) (*ScenarioResult, error) {
	initVal := eval.UnitVal()
	if opts != nil && opts.InitialMachineInput != nil {
		initVal = opts.InitialMachineInput.Clone()
	} else if len(givenVals) > 0 {
		initVal = givenVals[0].Value.Clone()
	} else if prog.StateMachine.InputType != nil {
		rng := NewRNG(sc.Seed ^ 1)
		if genVal, gErr := NewGeneratorRegistry(prog).GenerateType(prog.StateMachine.InputType, 0, rng, 0); gErr == nil {
			initVal = genVal
		}
	}

	capsMap := optCaps(opts)
	limits := optLimits(opts)

	mach, err := eval.Init(prog, initVal, &eval.MachineOptions{
		Limits:       limits,
		Capabilities: capsMap,
		ClockMS:      clk.NowMS(),
	})
	if err != nil {
		return &ScenarioResult{
			Scenario:     sc.Name,
			Passed:       false,
			VirtualClock: clk,
			Error:        err.Error(),
			Repro:        newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, -1, 0, "machine_init", "valid initialization", err.Error(), err.Error(), prog.StateMachine.Span),
		}, nil
	}

	initCP, err := mach.Checkpoint()
	if err != nil {
		return nil, err
	}

	rawEvents := make([]eval.AdmittedEvent, len(sc.Events))
	rawSpans := make([]ir.Span, len(sc.Events))
	for i, evSpec := range sc.Events {
		ts := clk.InitialMS + int64(evSpec.AtMS)
		var pl eval.Value
		if evSpec.Payload != nil {
			pl, err = EvalExprWithEnv(prog, evSpec.Payload, givenVals, nil, &eval.EvalOptions{
				Limits:       limits,
				ClockMS:      ts,
				Capabilities: capsMap,
			})
			if err != nil {
				return nil, fmt.Errorf("scenario %s event[%d] payload eval: %w", sc.Name, i, err)
			}
		}
		rawEvents[i] = eval.AdmittedEvent{
			Seq:         uint64(i + 1),
			Kind:        eval.EventKind(evSpec.Kind),
			TimestampMS: ts,
			Payload:     pl,
		}
		rawSpans[i] = evSpec.Span
	}

	schedule, appliedFaults := BuildFaultedSchedule(rawEvents, rawSpans, sc.Faults, clk)

	var recorded []eval.AdmittedEvent
	var spansUsed []ir.Span
	var lastTicketID, lastOpID string
	var faultFailure *PortableRepro

	for i, pEv := range schedule {
		ev := pEv.Event
		switch ev.Kind {
		case eval.EventDispatchConfirmed, eval.EventEffectResult, eval.EventPreDispatchRefusal,
			eval.EventDeliveryUncertain, eval.EventCancelTicket, eval.EventReconcile:
			if ev.TicketID == "" && lastTicketID != "" {
				ev.TicketID = lastTicketID
				ev.OperationID = lastOpID
			}
			if ev.Epoch == 0 {
				cpNow, _ := mach.Checkpoint()
				ev.Epoch = cpNow.Epoch
			}
		}

		var stepLim *eval.Limits
		if pEv.BudgetTight {
			stepLim = &eval.Limits{MaxSteps: 1}
		}

		if pEv.Corrupt {
			if cpSnap, cpErr := mach.Checkpoint(); cpErr == nil {
				tampered := cpSnap.Clone()
				tampered.Epoch += 777
				if _, rErr := eval.Restore(prog, tampered, &eval.MachineOptions{Capabilities: capsMap}); rErr == nil {
					faultFailure = newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, i, ev.Seq, "checkpoint_digest",
						"tampered checkpoint rejected", "tampered checkpoint accepted",
						"FaultCorruptPayload was not rejected by eval.Restore", pEv.Span)
					break
				}
			}
		}

		clk.AdvanceTo(ev.TimestampMS)
		tr, stepErr := mach.Step(ev, stepLim)
		if stepErr != nil {
			faultFailure = newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, i, ev.Seq, "step_error",
				"deterministic transition", stepErr.Error(), stepErr.Error(), pEv.Span)
			break
		}
		for _, req := range tr.Requests {
			lastTicketID = req.TicketID
			lastOpID = req.OperationID
		}
		recorded = append(recorded, ev)
		spansUsed = append(spansUsed, pEv.Span)

		if pEv.CrashAfter {
			cpMid, cpErr := mach.Checkpoint()
			if cpErr != nil {
				return nil, cpErr
			}
			mach, err = eval.Restore(prog, cpMid, &eval.MachineOptions{Limits: limits, Capabilities: capsMap})
			if err != nil {
				return nil, fmt.Errorf("crash-restart restore failed at step %d: %w", i, err)
			}
			advEv := eval.AdmittedEvent{
				Seq:         uint64(len(recorded) + 1),
				Kind:        eval.EventAdvanceEpoch,
				TimestampMS: clk.NowMS(),
			}
			if _, advErr := mach.Step(advEv, nil); advErr != nil {
				return nil, advErr
			}
			recorded = append(recorded, advEv)
			spansUsed = append(spansUsed, pEv.Span)
		}
	}

	for i := range recorded {
		recorded[i].Seq = uint64(i + 1)
	}

	stVal := mach.State()
	res := &ScenarioResult{
		Scenario:      sc.Name,
		Passed:        true,
		VirtualClock:  clk,
		AppliedFaults: appliedFaults,
		EvalValue:     &stVal,
	}

	if faultFailure != nil {
		faultFailure.Events = reproEventsFromAdmitted(recorded, spansUsed)
		res.Passed = false
		res.Repro = faultFailure
		res.Error = faultFailure.Reason
		return res, nil
	}

	replayTrace, mm, rErr := eval.Replay(prog, initCP, recorded, &eval.ReplayOptions{Limits: limits, Capabilities: capsMap})
	if rErr != nil {
		res.Passed = false
		res.Error = rErr.Error()
		res.Repro = newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, 0, 1, "replay", "offline replay succeeds", rErr.Error(), rErr.Error(), sc.Span)
		res.Repro.Kind = "replay"
		res.Repro.Events = reproEventsFromAdmitted(recorded, spansUsed)
		return res, nil
	}
	res.ReplayTrace = replayTrace
	res.GoldenTrace = GoldenTraceFromReplay(sc.Name, replayTrace, spansUsed)

	// Record eval target outcome with canonical step digests.
	evalFinalCanon := CanonicalJSONFromEval(prog, prog.StateMachine.StateType, replayTrace.FinalCheckpoint.State)
	evalFinalJSON, _ := json.Marshal(evalFinalCanon)
	evalStepDigs := make([]string, len(replayTrace.Entries))
	for i, e := range replayTrace.Entries {
		evalStepDigs[i] = CanonicalDigest(CanonicalJSONFromEval(prog, prog.StateMachine.StateType, e.Transition.NextState))
	}
	res.TargetOutcomes = []TargetOutcome{{
		Target:            TargetEval,
		Status:            OutcomeOK,
		Passed:            true,
		ValueJSON:         string(evalFinalJSON),
		CanonicalDigest:   CanonicalDigest(evalFinalCanon),
		TraceDigest:       replayTrace.TraceDigest,
		CheckpointDigest:  replayTrace.FinalCheckpoint.CheckpointDigest,
		TransitionDigests: evalStepDigs,
		ElapsedVirtualMS:  clk.NowMS() - clk.InitialMS,
		ExitCode:          0,
	}}

	if mm == nil && opts != nil && opts.GoldenTrace != nil {
		mm = CompareGoldenTraces(opts.GoldenTrace, res.GoldenTrace)
	}
	if mm != nil {
		sp := sc.Span
		if mm.StepIndex >= 0 && mm.StepIndex < len(spansUsed) {
			sp = spansUsed[mm.StepIndex]
		}
		res.Passed = false
		res.Error = mm.Error()
		res.Repro = buildReplayRepro(prog, vr, sc, givenVals, recorded, spansUsed, mm, sp)
		return res, nil
	}

	assertEnv := append(append([]NamedInput{}, givenVals...), NamedInput{Name: "state", Value: stVal})
	evaluateScenarioAssertionsEval(prog, vr, sc, givenVals, recorded, spansUsed, assertEnv, clk.NowMS(), opts, res)

	// Execute every requested non-reference target (or fail explicitly with OutcomeUnsupported/OutcomeInfraError).
	if hasNonEvalTargets(targets) {
		var firstFail *stateMachineTargetResult
		for _, tg := range targets {
			if tg == TargetEval {
				continue
			}
			smRes := runStateMachineTarget(prog, initVal, recorded, sc.Faults, replayTrace, tg, opts)
			res.TargetOutcomes = append(res.TargetOutcomes, smRes.Outcome)
			if !smRes.Matched && firstFail == nil {
				cp := smRes
				firstFail = &cp
			}
		}
		if firstFail != nil && res.Passed {
			sp := sc.Span
			if firstFail.FirstDivergentStep >= 0 && firstFail.FirstDivergentStep < len(spansUsed) {
				sp = spansUsed[firstFail.FirstDivergentStep]
			}
			res.Passed = false
			res.Error = firstFail.Reason
			rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals,
				firstFail.FirstDivergentStep, firstFail.FirstDivergentSeq,
				firstFail.DivergentField, firstFail.WantSummary, firstFail.GotSummary, firstFail.Reason, sp)
			rep.Kind = "differential"
			rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
			rep.TargetOutcomes = append([]TargetOutcome(nil), res.TargetOutcomes...)
			res.Repro = rep
		} else if firstFail != nil && res.Repro != nil {
			res.Repro.TargetOutcomes = append([]TargetOutcome(nil), res.TargetOutcomes...)
		}
	}

	return res, nil
}

func runFunctionalScenario(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	givenVals []NamedInput,
	givenTypes map[string]*ir.Type,
	clk *VirtualClock,
	targets []TargetKind,
	opts *RunOptions,
) (*ScenarioResult, error) {
	capsMap := optCaps(opts)
	limits := optLimits(opts)
	needNonEval := hasNonEvalTargets(targets)

	res := &ScenarioResult{
		Scenario:     sc.Name,
		Passed:       true,
		VirtualClock: clk,
	}

	env := append([]NamedInput{}, givenVals...)
	envTypes := make(map[string]*ir.Type, len(givenTypes)+2)
	for k, v := range givenTypes {
		envTypes[k] = v
	}
	var recorded []eval.AdmittedEvent
	var spansUsed []ir.Span
	var lastVal eval.Value
	executedNonEval := false

	for i, evSpec := range sc.Events {
		clk.AdvanceTo(sc.VirtualClockInit + int64(evSpec.AtMS))
		var pl eval.Value
		if evSpec.Payload != nil {
			var err error
			pl, err = EvalExprWithEnv(prog, evSpec.Payload, env, nil, &eval.EvalOptions{
				Limits: limits, ClockMS: clk.NowMS(), Capabilities: capsMap,
			})
			if err != nil {
				res.Passed = false
				res.Error = fmt.Sprintf("event[%d] error: %v", i, err)
				rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, i, uint64(i+1), "event_eval", "valid evaluation", err.Error(), res.Error, evSpec.Span)
				rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
				res.Repro = rep
				return res, nil
			}
		}

		recorded = append(recorded, eval.AdmittedEvent{
			Seq: uint64(i + 1), Kind: eval.EventKind(evSpec.Kind), TimestampMS: clk.NowMS(), Payload: pl,
		})
		spansUsed = append(spansUsed, evSpec.Span)

		targetFn := ""
		if prog.LookupFunc(evSpec.Kind) != nil {
			targetFn = evSpec.Kind
		} else if sc.EntryFn != "" && prog.LookupFunc(sc.EntryFn) != nil && (evSpec.Kind == "call" || evSpec.Kind == "input") {
			targetFn = sc.EntryFn
		}
		if targetFn != "" {
			fn := prog.LookupFunc(targetFn)
			callArgs := resolveScenarioCallArgs(fn, pl, evSpec.Payload != nil, givenVals, opts, len(sc.Events))
			if len(callArgs) != len(fn.Params) {
				msg := fmt.Sprintf("scenario %q event[%d] call %q requires %d arg(s), resolved %d", sc.Name, i, targetFn, len(fn.Params), len(callArgs))
				res.Passed = false
				res.Error = msg
				rep := newScenarioRepro(prog, vr, sc, targetFn, givenVals, i, uint64(i+1), "call_args",
					fmt.Sprintf("%d arg(s) for %s", len(fn.Params), targetFn),
					fmt.Sprintf("%d arg(s) resolved", len(callArgs)),
					msg, evSpec.Span)
				rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
				res.Repro = rep
				return res, nil
			}
			v, ok, ranDiff, err := invokeScenarioFunc(prog, vr, sc, targetFn, callArgs, givenVals, recorded, spansUsed, i, evSpec.Span, clk.NowMS(), targets, opts, res)
			if err != nil {
				return nil, err
			}
			if ranDiff {
				executedNonEval = true
			}
			if !ok {
				return res, nil
			}
			lastVal = v
			env = upsertNamedInput(env, "last_result", lastVal)
			if fn.Return != nil {
				envTypes["last_result"] = fn.Return
			}
		}
	}

	if sc.EntryFn != "" && len(sc.Events) == 0 {
		if fn := prog.LookupFunc(sc.EntryFn); fn != nil {
			callArgs := resolveScenarioCallArgs(fn, eval.Value{}, false, givenVals, opts, 0)
			if len(callArgs) != len(fn.Params) {
				msg := fmt.Sprintf("scenario %q entry %q requires %d arg(s), resolved %d", sc.Name, sc.EntryFn, len(fn.Params), len(callArgs))
				res.Passed = false
				res.Error = msg
				rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, 0, 1, "call_args",
					fmt.Sprintf("%d arg(s) for %s", len(fn.Params), sc.EntryFn),
					fmt.Sprintf("%d arg(s) resolved", len(callArgs)),
					msg, sc.Span)
				rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
				res.Repro = rep
				return res, nil
			}
			v, ok, ranDiff, err := invokeScenarioFunc(prog, vr, sc, sc.EntryFn, callArgs, givenVals, recorded, spansUsed, 0, sc.Span, clk.NowMS(), targets, opts, res)
			if err != nil {
				return nil, err
			}
			if ranDiff {
				executedNonEval = true
			}
			if !ok {
				return res, nil
			}
			lastVal = v
			env = upsertNamedInput(env, "result", lastVal)
			if fn.Return != nil {
				envTypes["result"] = fn.Return
			}
		}
	}

	if lastVal.Kind != "" {
		cp := lastVal.Clone()
		res.EvalValue = &cp
	}

	evaluateScenarioAssertionsEval(prog, vr, sc, givenVals, recorded, spansUsed, env, clk.NowMS(), opts, res)

	// When non-reference targets are requested, also execute every scenario assertion on all requested targets.
	if needNonEval && res.Passed && len(sc.Assertions) > 0 {
		ranAssertions, aErr := verifyScenarioAssertionsOnTargets(prog, vr, sc, givenVals, recorded, spansUsed, env, envTypes, clk.NowMS(), targets, opts, res)
		if aErr != nil {
			return nil, aErr
		}
		if ranAssertions {
			executedNonEval = true
		}
	}

	// Refuse to claim PASS when non-reference targets were requested but zero calls/assertions executed on them.
	if needNonEval && res.Passed && !executedNonEval {
		var outs []TargetOutcome
		outs = append(outs, TargetOutcome{Target: TargetEval, Status: OutcomeOK, Passed: true, ExitCode: 0})
		var msgs []string
		for _, tg := range targets {
			if tg == TargetEval {
				continue
			}
			msg := fmt.Sprintf("scenario %q executed 0 function calls and 0 assertions on requested target %q; refusing to claim PASS without target execution", sc.Name, tg)
			outs = append(outs, unsupportedTargetOutcome(tg, msg))
			msgs = append(msgs, msg)
		}
		res.Passed = false
		res.TargetOutcomes = outs
		res.Error = strings.Join(msgs, "; ")
		rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, -1, 0, "target_unsupported", "executable scenario call or assertion", res.Error, res.Error, sc.Span)
		rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
		rep.TargetOutcomes = outs
		res.Repro = rep
		return res, nil
	}

	if !needNonEval && len(res.TargetOutcomes) == 0 && res.Passed {
		res.TargetOutcomes = []TargetOutcome{{
			Target:           TargetEval,
			Status:           OutcomeOK,
			Passed:           true,
			TraceDigest:      vr.PlanDigest,
			ElapsedVirtualMS: clk.NowMS() - clk.InitialMS,
			ExitCode:         0,
		}}
	}

	return res, nil
}

func verifyScenarioAssertionsOnTargets(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	givenVals []NamedInput,
	recorded []eval.AdmittedEvent,
	spansUsed []ir.Span,
	env []NamedInput,
	envTypes map[string]*ir.Type,
	clockMS int64,
	targets []TargetKind,
	opts *RunOptions,
	res *ScenarioResult,
) (bool, error) {
	if len(sc.Assertions) == 0 {
		return false, nil
	}
	wrapped := cloneProgram(prog)
	wrapped.Scenarios = nil
	wrapped.Properties = nil
	wrapped.Generators = nil

	params := make([]ir.ParamDecl, len(env))
	args := make([]eval.Value, len(env))
	paramTypes := make(map[string]*ir.Type, len(env))
	for i, in := range env {
		pt := envTypes[in.Name]
		if pt == nil {
			pt = in.TypeFromValue()
		}
		if pt == nil {
			pt = ir.TInt64()
		}
		params[i] = ir.ParamDecl{Name: in.Name, Type: pt, Span: sc.Span}
		args[i] = in.Value.Clone()
		paramTypes[in.Name] = pt
	}

	cases := make([]BatchCallCase, 0, len(sc.Assertions))
	assertIndices := make([]int, 0, len(sc.Assertions))
	for idx, as := range sc.Assertions {
		if as.Expr == nil {
			continue
		}
		fnName := fmt.Sprintf("fari_scen_assert_%d", idx)
		wrapped.Functions = append(wrapped.Functions, ir.FuncDecl{
			Name:   fnName,
			Export: true,
			Params: params,
			Return: ir.TBool(),
			Body:   resolveVarTypes(cloneExpr(as.Expr), wrapped, paramTypes),
			Span:   as.Span,
		})
		cases = append(cases, BatchCallCase{
			Name:    as.Name,
			FnName:  fnName,
			Args:    args,
			ClockMS: clockMS,
			Span:    as.Span,
		})
		assertIndices = append(assertIndices, idx)
	}
	if len(cases) == 0 {
		return false, nil
	}

	batchRes, err := RunDifferentialBatch(wrapped, cases, withClockMS(opts, clockMS))
	if err != nil {
		return false, err
	}
	for bIdx, br := range batchRes {
		res.TargetOutcomes = mergeTargetOutcomes(res.TargetOutcomes, br.Outcomes)
		if !br.Matched {
			origIdx := assertIndices[bIdx]
			as := sc.Assertions[origIdx]
			if origIdx < len(res.Assertions) {
				res.Assertions[origIdx].Passed = false
				res.Assertions[origIdx].Message = br.Reason
			}
			failStep := max(0, len(recorded)-1)
			failSpan := as.Span
			if failSpan.File == "" && failStep < len(spansUsed) {
				failSpan = spansUsed[failStep]
			}
			divField := "differential_output"
			gotSum := br.Reason
			for _, o := range br.Outcomes[1:] {
				if o.Status == OutcomeUnsupported {
					divField = "target_unsupported"
					gotSum = formatOutcomeSummary(o)
					break
				}
				if o.Status == OutcomeInfraError {
					divField = "target_infra_error"
					gotSum = formatOutcomeSummary(o)
					break
				}
				if mm := compareOutcomes(br.Outcomes[0], o); mm != "" {
					gotSum = formatOutcomeSummary(o)
					break
				}
			}
			res.Passed = false
			res.Error = fmt.Sprintf("assertion %q failed target verification: %s", as.Name, br.Reason)
			rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, failStep, uint64(failStep+1), divField, formatOutcomeSummary(br.Outcomes[0]), gotSum, res.Error, failSpan)
			rep.Kind = "differential"
			rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
			rep.TargetOutcomes = append([]TargetOutcome(nil), res.TargetOutcomes...)
			res.Repro = rep
			return true, nil
		}
	}
	return true, nil
}

func mergeTargetOutcomes(existing, incoming []TargetOutcome) []TargetOutcome {
	if len(existing) == 0 {
		return append([]TargetOutcome(nil), incoming...)
	}
	if len(incoming) == 0 {
		return existing
	}
	byTarget := make(map[TargetKind]int, len(existing)+len(incoming))
	out := make([]TargetOutcome, len(existing))
	copy(out, existing)
	for i, o := range out {
		byTarget[o.Target] = i
	}
	for _, inc := range incoming {
		idx, ok := byTarget[inc.Target]
		if !ok {
			byTarget[inc.Target] = len(out)
			out = append(out, inc)
			continue
		}
		// Preserve any prior non-OK failure rather than masking it with a later OK outcome.
		if effectiveOutcomeStatus(out[idx]) == OutcomeOK && out[idx].Passed {
			out[idx] = inc
		} else if effectiveOutcomeStatus(inc) != OutcomeOK || !inc.Passed {
			out[idx] = inc
		}
	}
	return out
}

func resolveScenarioCallArgs(fn *ir.FuncDecl, pl eval.Value, hasPl bool, givenVals []NamedInput, opts *RunOptions, numEvents int) []eval.Value {
	if numEvents == 0 && opts != nil && len(opts.InitialFuncArgs) == len(fn.Params) {
		return opts.InitialFuncArgs
	}
	if len(fn.Params) == 1 && hasPl {
		return []eval.Value{pl}
	}
	if len(fn.Params) == len(givenVals) {
		out := make([]eval.Value, len(givenVals))
		for i, g := range givenVals {
			out[i] = g.Value
		}
		return out
	}
	if len(fn.Params) == 1 && len(givenVals) == 1 {
		return []eval.Value{givenVals[0].Value}
	}
	return nil
}

func invokeScenarioFunc(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	fnName string,
	args []eval.Value,
	givenVals []NamedInput,
	recorded []eval.AdmittedEvent,
	spansUsed []ir.Span,
	step int,
	sp ir.Span,
	clockMS int64,
	targets []TargetKind,
	opts *RunOptions,
	res *ScenarioResult,
) (eval.Value, bool, bool, error) {
	if hasNonEvalTargets(targets) {
		dr, dErr := RunDifferentialCall(prog, fnName, args, withClockMS(opts, clockMS))
		if dErr != nil {
			return eval.Value{}, false, true, dErr
		}
		res.TargetOutcomes = mergeTargetOutcomes(res.TargetOutcomes, dr.Outcomes)
		if !dr.Matched {
			res.Passed = false
			res.Error = dr.Reason
			res.Repro = dr.Repro
			res.Repro.Span = sp
			res.Repro.Seed = sc.Seed
			res.Repro.FirstDivergentStep = step
			res.Repro.FirstDivergentSeq = uint64(step + 1)
			res.Repro.Events = reproEventsFromAdmitted(recorded, spansUsed)
			return eval.Value{}, false, true, nil
		}
		if len(dr.Outcomes) > 0 && dr.Outcomes[0].Status != OutcomeOK {
			res.Passed = false
			res.Error = dr.Outcomes[0].Error
			rep := newScenarioRepro(prog, vr, sc, fnName, givenVals, step, uint64(step+1), "eval_error", "no runtime trap", dr.Outcomes[0].Error, dr.Outcomes[0].Error, sp)
			rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
			rep.TargetOutcomes = dr.Outcomes
			res.Repro = rep
			return eval.Value{}, false, true, nil
		}
		return dr.EvalValue, true, true, nil
	}

	er, fErr := eval.EvalFunc(prog, fnName, args, &eval.EvalOptions{
		Limits: optLimits(opts), ClockMS: clockMS, Capabilities: optCaps(opts),
	})
	if fErr != nil {
		res.Passed = false
		res.Error = fErr.Error()
		rep := newScenarioRepro(prog, vr, sc, fnName, givenVals, step, uint64(step+1), "eval_error", "no runtime error", fErr.Error(), fErr.Error(), sp)
		rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
		res.Repro = rep
		return eval.Value{}, false, false, nil
	}
	return er.Value, true, false, nil
}

func evaluateScenarioAssertionsEval(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	givenVals []NamedInput,
	recorded []eval.AdmittedEvent,
	spansUsed []ir.Span,
	env []NamedInput,
	clockMS int64,
	opts *RunOptions,
	res *ScenarioResult,
) {
	for _, as := range sc.Assertions {
		ar := evaluateAssertion(prog, as, env, clockMS, optLimits(opts), optCaps(opts))
		res.Assertions = append(res.Assertions, ar)
		if !ar.Passed && res.Passed {
			res.Passed = false
			failStep := max(0, len(recorded)-1)
			failSpan := as.Span
			if failSpan.File == "" && failStep < len(spansUsed) {
				failSpan = spansUsed[failStep]
			}
			divField := "assertion:" + as.Name
			wantSum := "true"
			gotSum := "false"
			if ar.EvalError {
				res.Error = fmt.Sprintf("assertion %q evaluation error: %s", as.Name, ar.Message)
				divField = "assertion_eval:" + as.Name
				wantSum = "valid bool evaluation"
				gotSum = "eval_error: " + ar.Message
			} else {
				res.Error = fmt.Sprintf("assertion %q failed: %s", as.Name, ar.Message)
			}
			rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, failStep, uint64(failStep+1), divField, wantSum, gotSum, res.Error, failSpan)
			rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
			res.Repro = rep
		}
	}
}

func evaluateGivens(prog *ir.Program, givens []GivenBinding, clockMS int64, limits *eval.Limits, capsMap map[string]bool) ([]NamedInput, map[string]*ir.Type, error) {
	out := make([]NamedInput, 0, len(givens))
	types := make(map[string]*ir.Type, len(givens))
	for _, g := range givens {
		v, err := EvalExprWithEnv(prog, g.Expr, out, g.Type, &eval.EvalOptions{
			Limits: limits, ClockMS: clockMS, Capabilities: capsMap,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("given %q eval failed at %s: %w", g.Name, g.Span, err)
		}
		gt := g.Type
		if gt == nil && g.Expr != nil {
			gt = g.Expr.Type
		}
		if gt == nil {
			gt = irTypeOfValue(v)
		}
		types[g.Name] = gt
		out = append(out, NamedInput{Name: g.Name, Value: v, Type: gt})
	}
	return out, types, nil
}

func evaluateAssertion(prog *ir.Program, as ir.ScenarioAssertion, env []NamedInput, clockMS int64, limits *eval.Limits, capsMap map[string]bool) AssertionResult {
	if as.Expr == nil {
		return AssertionResult{Name: as.Name, Passed: false, EvalError: true, Message: "nil assertion expr", Span: as.Span}
	}
	v, err := EvalExprWithEnv(prog, as.Expr, env, ir.TBool(), &eval.EvalOptions{
		Limits: limits, ClockMS: clockMS, Capabilities: capsMap,
	})
	if err != nil {
		return AssertionResult{Name: as.Name, Passed: false, EvalError: true, Message: err.Error(), Span: as.Span}
	}
	if !v.BoolVal {
		msg := as.Message
		if msg == "" {
			msg = "assertion evaluated to false"
		}
		return AssertionResult{Name: as.Name, Passed: false, EvalError: false, Message: msg, Span: as.Span}
	}
	return AssertionResult{Name: as.Name, Passed: true, Message: as.Message, Span: as.Span}
}

func buildReplayRepro(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	inputs []NamedInput,
	recorded []eval.AdmittedEvent,
	spans []ir.Span,
	mm *eval.ReplayMismatch,
	sp ir.Span,
) *PortableRepro {
	return &PortableRepro{
		Schema:             ReproSchemaVersion,
		Kind:               "replay",
		Module:             prog.Module,
		Name:               sc.Name,
		EntryFn:            sc.EntryFn,
		Seed:               sc.Seed,
		SourceDigest:       vr.SourceDigest,
		InterfaceDigest:    vr.InterfaceDigest,
		PlanDigest:         vr.PlanDigest,
		Inputs:             inputs,
		Events:             reproEventsFromAdmitted(recorded, spans),
		Faults:             append([]ir.FaultInjectionSpec(nil), sc.Faults...),
		FirstDivergentStep: mm.StepIndex,
		FirstDivergentSeq:  mm.EventSeq,
		DivergentField:     mm.Field,
		WantSummary:        mm.Want,
		GotSummary:         mm.Got,
		Span:               sp,
		OriginalLen:        len(sc.Events),
		MinimizedLen:       len(recorded),
		Reason:             mm.Error(),
	}
}

func reproEventsFromAdmitted(events []eval.AdmittedEvent, spans []ir.Span) []ReproEvent {
	out := make([]ReproEvent, len(events))
	for i, ev := range events {
		var sp ir.Span
		if i < len(spans) {
			sp = spans[i]
		}
		var plPtr *eval.Value
		if ev.Payload.Kind != "" && ev.Payload.Kind != eval.ValUnit {
			cp := ev.Payload.Clone()
			plPtr = &cp
		}
		out[i] = ReproEvent{
			StepIndex:  i,
			Seq:        ev.Seq,
			AtMS:       uint64(max64(0, ev.TimestampMS)),
			Kind:       string(ev.Kind),
			Payload:    plPtr,
			PayloadStr: ev.Payload.String(),
			TicketID:   ev.TicketID,
			Epoch:      ev.Epoch,
			Span:       sp,
		}
	}
	return out
}

func upsertNamedInput(env []NamedInput, name string, val eval.Value) []NamedInput {
	for i := range env {
		if env[i].Name == name {
			env[i].Value = val.Clone()
			return env
		}
	}
	return append(env, NamedInput{Name: name, Value: val.Clone()})
}
