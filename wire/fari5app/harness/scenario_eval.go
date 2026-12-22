package harness

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// RunScenario executes sc against prog using the reference evaluator (plus offline replay
// and cross-target differential verification when requested), returning ScenarioResult.
// On failure, RunScenario automatically delta-debugs failing events into a minimal PortableRepro.
func RunScenario(prog *ir.Program, sc ir.ScenarioSpec, givens []GivenBinding, opts *RunOptions) (*ScenarioResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return nil, err
	}

	clk := NewVirtualClock(sc.VirtualClockInit)
	evalRes, err := evalScenarioOnce(prog, vr, sc, givens, clk, opts)
	if err != nil {
		return nil, err
	}
	if evalRes.Passed || len(sc.Events) <= 1 || (opts != nil && opts.GoldenTrace != nil) {
		return evalRes, nil
	}

	minSC, shrinkSteps, minRes, shrinkErr := ShrinkScenarioSpec(sc, 50, func(cand ir.ScenarioSpec) (*ScenarioResult, error) {
		candClk := NewVirtualClock(cand.VirtualClockInit)
		return evalScenarioOnce(prog, vr, cand, givens, candClk, opts)
	})
	if shrinkErr == nil && minRes != nil && minRes.Repro != nil {
		minRes.Repro.ShrinkSteps = shrinkSteps
		minRes.Repro.OriginalLen = len(sc.Events)
		minRes.Repro.MinimizedLen = len(minSC.Events)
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
	opts *RunOptions,
) (*ScenarioResult, error) {
	givenVals, err := evaluateGivens(prog, givens, clk.NowMS(), optLimits(opts), optCaps(opts))
	if err != nil {
		return nil, err
	}
	if prog.StateMachine != nil {
		return runStateMachineScenario(prog, vr, sc, givenVals, clk, opts)
	}
	return runFunctionalScenario(prog, vr, sc, givenVals, clk, opts)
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
		return res, nil
	}
	res.ReplayTrace = replayTrace
	res.GoldenTrace = GoldenTraceFromReplay(sc.Name, replayTrace, spansUsed)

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
	evaluateScenarioAssertions(prog, vr, sc, givenVals, recorded, spansUsed, assertEnv, clk.NowMS(), opts, res)
	return res, nil
}

func runFunctionalScenario(
	prog *ir.Program,
	vr *ir.VerifyResult,
	sc ir.ScenarioSpec,
	givenVals []NamedInput,
	clk *VirtualClock,
	opts *RunOptions,
) (*ScenarioResult, error) {
	capsMap := optCaps(opts)
	limits := optLimits(opts)

	res := &ScenarioResult{
		Scenario:     sc.Name,
		Passed:       true,
		VirtualClock: clk,
	}

	env := append([]NamedInput{}, givenVals...)
	var recorded []eval.AdmittedEvent
	var spansUsed []ir.Span
	var lastVal eval.Value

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
				res.Repro = newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, i, uint64(i+1), "event_eval", "valid evaluation", err.Error(), res.Error, evSpec.Span)
				return res, nil
			}
		}

		targetFn := ""
		if prog.LookupFunc(evSpec.Kind) != nil {
			targetFn = evSpec.Kind
		} else if sc.EntryFn != "" && prog.LookupFunc(sc.EntryFn) != nil && (evSpec.Kind == "call" || evSpec.Kind == "input") {
			targetFn = sc.EntryFn
		}
		if targetFn != "" {
			fn := prog.LookupFunc(targetFn)
			callArgs := resolveScenarioCallArgs(fn, pl, evSpec.Payload != nil, givenVals, opts, len(sc.Events))
			if len(callArgs) == len(fn.Params) {
				v, ok, err := invokeScenarioFunc(prog, vr, sc, targetFn, callArgs, givenVals, i, evSpec.Span, clk.NowMS(), opts, res)
				if err != nil {
					return nil, err
				}
				if !ok {
					return res, nil
				}
				lastVal = v
				env = upsertNamedInput(env, "last_result", lastVal)
			}
		}

		recorded = append(recorded, eval.AdmittedEvent{
			Seq: uint64(i + 1), Kind: eval.EventKind(evSpec.Kind), TimestampMS: clk.NowMS(), Payload: pl,
		})
		spansUsed = append(spansUsed, evSpec.Span)
	}

	if sc.EntryFn != "" && len(sc.Events) == 0 {
		if fn := prog.LookupFunc(sc.EntryFn); fn != nil {
			callArgs := resolveScenarioCallArgs(fn, eval.Value{}, false, givenVals, opts, 0)
			if len(callArgs) == len(fn.Params) {
				v, ok, err := invokeScenarioFunc(prog, vr, sc, sc.EntryFn, callArgs, givenVals, 0, sc.Span, clk.NowMS(), opts, res)
				if err != nil {
					return nil, err
				}
				if !ok {
					return res, nil
				}
				lastVal = v
				env = upsertNamedInput(env, "result", lastVal)
			}
		}
	}

	if lastVal.Kind != "" {
		cp := lastVal.Clone()
		res.EvalValue = &cp
	}

	evaluateScenarioAssertions(prog, vr, sc, givenVals, recorded, spansUsed, env, clk.NowMS(), opts, res)
	return res, nil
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
	step int,
	sp ir.Span,
	clockMS int64,
	opts *RunOptions,
	res *ScenarioResult,
) (eval.Value, bool, error) {
	if sc.Differential && opts != nil && len(opts.Targets) > 1 {
		dr, dErr := RunDifferentialCall(prog, fnName, args, opts)
		if dErr != nil {
			return eval.Value{}, false, dErr
		}
		res.TargetOutcomes = dr.Outcomes
		if !dr.Matched {
			res.Passed = false
			res.Error = dr.Reason
			res.Repro = dr.Repro
			res.Repro.Span = sp
			res.Repro.FirstDivergentStep = step
			res.Repro.FirstDivergentSeq = uint64(step + 1)
			return eval.Value{}, false, nil
		}
		return dr.EvalValue, true, nil
	}

	er, fErr := eval.EvalFunc(prog, fnName, args, &eval.EvalOptions{
		Limits: optLimits(opts), ClockMS: clockMS, Capabilities: optCaps(opts),
	})
	if fErr != nil {
		res.Passed = false
		res.Error = fErr.Error()
		res.Repro = newScenarioRepro(prog, vr, sc, fnName, givenVals, step, uint64(step+1), "eval_error", "no runtime error", fErr.Error(), fErr.Error(), sp)
		return eval.Value{}, false, nil
	}
	return er.Value, true, nil
}

func evaluateScenarioAssertions(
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
			res.Error = fmt.Sprintf("assertion %q failed: %s", as.Name, ar.Message)
			failStep := max(0, len(recorded)-1)
			failSpan := as.Span
			if failSpan.File == "" && failStep < len(spansUsed) {
				failSpan = spansUsed[failStep]
			}
			rep := newScenarioRepro(prog, vr, sc, sc.EntryFn, givenVals, failStep, uint64(failStep+1), "assertion:"+as.Name, "true", "false", res.Error, failSpan)
			rep.Events = reproEventsFromAdmitted(recorded, spansUsed)
			res.Repro = rep
		}
	}
}

// RunProperty executes prop for up to prop.MaxCases generated deterministic inputs
// from seed. If a counterexample violates prop.Invariant (or cross-target parity when
// prop.Differential is true), it shrinks the failing inputs within prop.ShrinkMaxSteps.
func RunProperty(prog *ir.Program, prop ir.PropertySpec, seed uint64, opts *RunOptions) (*PropertyResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return nil, err
	}

	maxCases := prop.MaxCases
	if maxCases <= 0 {
		maxCases = 100
	}
	shrinkSteps := prop.ShrinkMaxSteps
	if shrinkSteps <= 0 {
		shrinkSteps = 50
	}

	gr := NewGeneratorRegistry(prog)
	rng := NewRNG(seed)
	var clk *VirtualClock
	if prop.VirtualClock {
		clk = NewVirtualClock(1000)
	}

	res := &PropertyResult{
		Property:     prop.Name,
		Passed:       true,
		Seed:         seed,
		VirtualClock: clk,
	}

	checkCase := func(inputs []NamedInput, nowMS int64) (preOK bool, pass bool, outcomes []TargetOutcome, reason string) {
		if prop.Precondition != nil {
			preVal, pErr := EvalExprWithEnv(prog, prop.Precondition, inputs, ir.TBool(), &eval.EvalOptions{
				Limits: optLimits(opts), ClockMS: nowMS, Capabilities: optCaps(opts),
			})
			if pErr != nil || !preVal.BoolVal {
				return false, true, nil, ""
			}
		}

		invVal, iErr := EvalExprWithEnv(prog, prop.Invariant, inputs, ir.TBool(), &eval.EvalOptions{
			Limits: optLimits(opts), ClockMS: nowMS, Capabilities: optCaps(opts),
		})
		if iErr != nil {
			return true, false, nil, iErr.Error()
		}
		if !invVal.BoolVal {
			return true, false, nil, fmt.Sprintf("property %q invariant violated", prop.Name)
		}

		if prop.Differential && opts != nil && len(opts.Targets) > 1 {
			wrapped := wrapInvariantProgram(prog, prop, inputs)
			diffArgs := make([]eval.Value, len(inputs))
			for i, in := range inputs {
				diffArgs[i] = in.Value
			}
			dr, dErr := RunDifferentialCall(wrapped, "__prop_check", diffArgs, opts)
			if dErr != nil {
				return true, false, nil, dErr.Error()
			}
			if !dr.Matched {
				return true, false, dr.Outcomes, dr.Reason
			}
			return true, true, dr.Outcomes, ""
		}
		return true, true, nil, ""
	}

	for c := 0; c < maxCases; c++ {
		if clk != nil && c > 0 {
			clk.AdvanceBy(10)
		}
		inputs := make([]NamedInput, len(prop.Quantifiers))
		for qi, qb := range prop.Quantifiers {
			v, gErr := gr.GenerateBinding(qb, c, rng)
			if gErr != nil {
				return nil, fmt.Errorf("property %s case %d generator %s: %w", prop.Name, c, qb.Name, gErr)
			}
			inputs[qi] = NamedInput{Name: qb.Name, Value: v}
		}

		nowMS := int64(0)
		if clk != nil {
			nowMS = clk.NowMS()
		}
		preOK, ok, outcomes, reason := checkCase(inputs, nowMS)
		if !preOK {
			res.CasesSkipped++
			continue
		}
		res.CasesRun++
		if !ok {
			res.Passed = false
			res.Error = reason

			minInputs, usedShrinkSteps := ShrinkNamedInputs(inputs, shrinkSteps, func(cand []NamedInput) bool {
				pOK, candPass, _, _ := checkCase(cand, nowMS)
				return pOK && !candPass
			})
			_, _, finalOutcomes, minReason := checkCase(minInputs, nowMS)
			if minReason != "" {
				reason = minReason
			}
			if len(finalOutcomes) > 0 {
				outcomes = finalOutcomes
			}

			failSpan := prop.Span
			if prop.Invariant != nil && prop.Invariant.Span.File != "" {
				failSpan = prop.Invariant.Span
			}
			res.Repro = &PortableRepro{
				Schema:             ReproSchemaVersion,
				Kind:               "property",
				Module:             prog.Module,
				Name:               prop.Name,
				Seed:               seed,
				SourceDigest:       vr.SourceDigest,
				InterfaceDigest:    vr.InterfaceDigest,
				PlanDigest:         vr.PlanDigest,
				Inputs:             minInputs,
				FirstDivergentStep: c,
				FirstDivergentSeq:  uint64(c + 1),
				DivergentField:     "invariant",
				WantSummary:        "true",
				GotSummary:         "false",
				Span:               failSpan,
				TargetOutcomes:     outcomes,
				ShrinkSteps:        usedShrinkSteps,
				OriginalLen:        len(inputs),
				MinimizedLen:       len(minInputs),
				Reason:             reason,
			}
			return res, nil
		}
	}

	return res, nil
}

func evaluateGivens(prog *ir.Program, givens []GivenBinding, clockMS int64, limits *eval.Limits, capsMap map[string]bool) ([]NamedInput, error) {
	out := make([]NamedInput, 0, len(givens))
	for _, g := range givens {
		v, err := EvalExprWithEnv(prog, g.Expr, out, g.Type, &eval.EvalOptions{
			Limits: limits, ClockMS: clockMS, Capabilities: capsMap,
		})
		if err != nil {
			return nil, fmt.Errorf("given %q eval failed at %s: %w", g.Name, g.Span, err)
		}
		out = append(out, NamedInput{Name: g.Name, Value: v})
	}
	return out, nil
}

func evaluateAssertion(prog *ir.Program, as ir.ScenarioAssertion, env []NamedInput, clockMS int64, limits *eval.Limits, capsMap map[string]bool) AssertionResult {
	if as.Expr == nil {
		return AssertionResult{Name: as.Name, Passed: false, Message: "nil assertion expr", Span: as.Span}
	}
	v, err := EvalExprWithEnv(prog, as.Expr, env, ir.TBool(), &eval.EvalOptions{
		Limits: limits, ClockMS: clockMS, Capabilities: capsMap,
	})
	if err != nil {
		return AssertionResult{Name: as.Name, Passed: false, Message: err.Error(), Span: as.Span}
	}
	if !v.BoolVal {
		msg := as.Message
		if msg == "" {
			msg = "assertion evaluated to false"
		}
		return AssertionResult{Name: as.Name, Passed: false, Message: msg, Span: as.Span}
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

func wrapInvariantProgram(prog *ir.Program, prop ir.PropertySpec, inputs []NamedInput) *ir.Program {
	cloned := cloneProgram(prog)
	params := make([]ir.ParamDecl, len(inputs))
	env := make(map[string]*ir.Type, len(inputs))
	for i, in := range inputs {
		pt := in.TypeFromValue()
		params[i] = ir.ParamDecl{Name: in.Name, Type: pt, Span: prop.Span}
		env[in.Name] = pt
	}
	cloned.Scenarios = nil
	cloned.Properties = nil
	cloned.Functions = append(cloned.Functions, ir.FuncDecl{
		Name:   "__prop_check",
		Export: true,
		Params: params,
		Return: ir.TBool(),
		Body:   resolveVarTypes(cloneExpr(prop.Invariant), cloned, env),
		Span:   prop.Span,
	})
	return cloned
}
