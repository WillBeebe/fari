package harness

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func resolvePropertyTargets(prop ir.PropertySpec, opts *RunOptions) []TargetKind {
	if opts != nil && len(opts.Targets) > 0 {
		return NormalizeTargets(opts.Targets)
	}
	if prop.Differential {
		return AllSupportedTargets()
	}
	return []TargetKind{TargetEval}
}

// RunProperty executes prop for up to prop.MaxCases generated deterministic inputs
// from seed across eval plus every requested target in opts.Targets (or all supported
// targets when prop.Differential is true and opts.Targets is unset).
// On failure, it minimizes the failing inputs within domain/generator bounds and emits
// a deterministic PortableRepro carrying the actual failing seed and exact source Span.
func RunProperty(prog *ir.Program, prop ir.PropertySpec, seed uint64, opts *RunOptions) (*PropertyResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return nil, err
	}

	if seed == 0 && opts != nil && opts.Seed != 0 {
		seed = opts.Seed
	}
	maxCases := prop.MaxCases
	if maxCases <= 0 {
		maxCases = 100
	}
	shrinkSteps := optShrinkMax(opts, prop.ShrinkMaxSteps)
	targets := resolvePropertyTargets(prop, opts)
	needNonEval := hasNonEvalTargets(targets)
	effOpts := withResolvedTargets(opts, targets, seed)

	failSpan := prop.Span
	if prop.Invariant != nil && prop.Invariant.Span.File != "" {
		failSpan = prop.Invariant.Span
	}

	res := &PropertyResult{
		Property: prop.Name,
		Passed:   true,
		Seed:     seed,
	}

	// Pre-flight check unknown targets and static target admission before running cases,
	// so unsupported targets fail explicitly even if preconditions skip every case.
	var wrapped *ir.Program
	if needNonEval {
		if badTg, hasUnknown := firstUnknownTarget(targets); hasUnknown {
			msg := fmt.Sprintf("unsupported target %q (supported: eval, go, python, js, otp)", badTg)
			out := unsupportedTargetOutcome(badTg, msg)
			res.Passed = false
			res.Error = msg
			res.TargetOutcomes = []TargetOutcome{out}
			res.Repro = &PortableRepro{
				Schema:             ReproSchemaVersion,
				Kind:               "property",
				Module:             prog.Module,
				Name:               prop.Name,
				Seed:               seed,
				SourceDigest:       vr.SourceDigest,
				InterfaceDigest:    vr.InterfaceDigest,
				PlanDigest:         vr.PlanDigest,
				FirstDivergentStep: -1,
				DivergentField:     "target_unsupported",
				WantSummary:        "supported target",
				GotSummary:         msg,
				Span:               failSpan,
				TargetOutcomes:     []TargetOutcome{out},
				Reason:             msg,
			}
			return res, nil
		}

		wrapped = wrapPropertyProgram(prog, prop)
		emitWrapped := stripP7Specs(wrapped)
		var admFails []TargetOutcome
		var admMsgs []string
		for _, tg := range targets {
			if tg == TargetEval {
				continue
			}
			if out, ok := checkTargetAdmission(emitWrapped, tg); !ok {
				admFails = append(admFails, out)
				admMsgs = append(admMsgs, out.Error)
			}
		}
		if len(admFails) > 0 {
			msg := strings.Join(admMsgs, "; ")
			res.Passed = false
			res.Error = msg
			res.TargetOutcomes = admFails
			res.Repro = &PortableRepro{
				Schema:             ReproSchemaVersion,
				Kind:               "property",
				Module:             prog.Module,
				Name:               prop.Name,
				Seed:               seed,
				SourceDigest:       vr.SourceDigest,
				InterfaceDigest:    vr.InterfaceDigest,
				PlanDigest:         vr.PlanDigest,
				FirstDivergentStep: -1,
				DivergentField:     "target_unsupported",
				WantSummary:        "admitted target",
				GotSummary:         msg,
				Span:               failSpan,
				TargetOutcomes:     admFails,
				Reason:             msg,
			}
			return res, nil
		}
	}

	gr := NewGeneratorRegistry(prog)
	rng := NewRNG(seed)
	var clk *VirtualClock
	if prop.VirtualClock {
		startMS := int64(1000)
		if opts != nil && opts.ClockMS != 0 {
			startMS = opts.ClockMS
		}
		clk = NewVirtualClock(startMS)
	}
	res.VirtualClock = clk

	evalPre := func(inputs []NamedInput, nowMS int64) bool {
		if !candidateInDomain(prog, prop, inputs) {
			return false
		}
		if prop.Precondition == nil {
			return true
		}
		preVal, pErr := EvalExprWithEnv(prog, prop.Precondition, inputs, ir.TBool(), &eval.EvalOptions{
			Limits: optLimits(opts), ClockMS: nowMS, Capabilities: optCaps(opts),
		})
		return pErr == nil && preVal.BoolVal
	}

	evalInv := func(inputs []NamedInput, nowMS int64) (pass bool, trapped bool, reason string) {
		invVal, iErr := EvalExprWithEnv(prog, prop.Invariant, inputs, ir.TBool(), &eval.EvalOptions{
			Limits: optLimits(opts), ClockMS: nowMS, Capabilities: optCaps(opts),
		})
		if iErr != nil {
			return false, true, iErr.Error()
		}
		if !invVal.BoolVal {
			return false, false, fmt.Sprintf("property %q invariant violated", prop.Name)
		}
		return true, false, ""
	}

	type admittedPropCase struct {
		caseIdx int
		nowMS   int64
		inputs  []NamedInput
	}
	admitted := make([]admittedPropCase, 0, maxCases)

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
			inputs[qi] = NamedInput{Name: qb.Name, Value: v, Type: qb.Type}
		}

		nowMS := optClockMS(opts)
		if clk != nil {
			nowMS = clk.NowMS()
		}
		if !evalPre(inputs, nowMS) {
			res.CasesSkipped++
			continue
		}
		res.CasesRun++

		ok, trapped, reason := evalInv(inputs, nowMS)
		if !ok {
			res.Passed = false
			res.Error = reason

			minInputs, usedShrinkSteps := ShrinkNamedInputs(inputs, shrinkSteps, func(cand []NamedInput) bool {
				if !evalPre(cand, nowMS) {
					return false
				}
				candPass, candTrap, _ := evalInv(cand, nowMS)
				// Preserve failure mode (invariant false vs runtime trap) during shrinking.
				return !candPass && candTrap == trapped
			})
			_, finalTrap, minReason := evalInv(minInputs, nowMS)
			if minReason != "" {
				reason = minReason
			}

			var outcomes []TargetOutcome
			if needNonEval {
				minArgs := valuesFromNamedInputs(minInputs)
				if dr, dErr := RunDifferentialCall(wrapped, "fari_prop_check", minArgs, withClockMS(effOpts, nowMS)); dErr == nil && dr != nil {
					outcomes = dr.Outcomes
				}
			} else {
				status := OutcomeOK
				if finalTrap {
					status = OutcomeTrap
				}
				outcomes = []TargetOutcome{{
					Target:   TargetEval,
					Status:   status,
					Passed:   false,
					ExitCode: 1,
					Error:    reason,
				}}
			}
			res.TargetOutcomes = outcomes

			gotSummary := "false"
			divField := "invariant"
			if finalTrap {
				gotSummary = reason
				divField = "invariant_trap"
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
				DivergentField:     divField,
				WantSummary:        "true",
				GotSummary:         gotSummary,
				Span:               failSpan,
				TargetOutcomes:     outcomes,
				ShrinkSteps:        usedShrinkSteps,
				OriginalLen:        len(inputs),
				MinimizedLen:       len(minInputs),
				Reason:             reason,
			}
			return res, nil
		}

		admitted = append(admitted, admittedPropCase{caseIdx: c, nowMS: nowMS, inputs: inputs})
	}

	if needNonEval {
		if len(admitted) == 0 {
			var outs []TargetOutcome
			outs = append(outs, TargetOutcome{Target: TargetEval, Status: OutcomeOK, Passed: true, ExitCode: 0})
			var msgs []string
			for _, tg := range targets {
				if tg == TargetEval {
					continue
				}
				msg := fmt.Sprintf("property %q admitted 0 cases (%d skipped by precondition); cannot verify target %q without executing cases", prop.Name, res.CasesSkipped, tg)
				outs = append(outs, unsupportedTargetOutcome(tg, msg))
				msgs = append(msgs, msg)
			}
			res.Passed = false
			res.Error = strings.Join(msgs, "; ")
			res.TargetOutcomes = outs
			res.Repro = &PortableRepro{
				Schema:             ReproSchemaVersion,
				Kind:               "property",
				Module:             prog.Module,
				Name:               prop.Name,
				Seed:               seed,
				SourceDigest:       vr.SourceDigest,
				InterfaceDigest:    vr.InterfaceDigest,
				PlanDigest:         vr.PlanDigest,
				FirstDivergentStep: -1,
				DivergentField:     "target_unsupported",
				WantSummary:        ">=1 admitted case",
				GotSummary:         "0 admitted cases",
				Span:               failSpan,
				TargetOutcomes:     outs,
				Reason:             res.Error,
			}
			return res, nil
		}

		batchCases := make([]BatchCallCase, len(admitted))
		for i, ac := range admitted {
			batchCases[i] = BatchCallCase{
				Name:    fmt.Sprintf("%s_case_%d", prop.Name, ac.caseIdx),
				FnName:  "fari_prop_check",
				Args:    valuesFromNamedInputs(ac.inputs),
				ClockMS: ac.nowMS,
				Span:    failSpan,
			}
		}
		batchRes, bErr := RunDifferentialBatch(wrapped, batchCases, effOpts)
		if bErr != nil {
			return nil, bErr
		}
		for i, br := range batchRes {
			res.TargetOutcomes = br.Outcomes
			if !br.Matched {
				ac := admitted[i]
				divField := "differential_output"
				isStatic := false
				for _, o := range br.Outcomes[1:] {
					if o.Status == OutcomeUnsupported {
						divField = "target_unsupported"
						isStatic = true
						break
					}
					if o.Status == OutcomeInfraError {
						divField = "target_infra_error"
						isStatic = true
						break
					}
				}

				minInputs := ac.inputs
				usedShrinkSteps := 0
				finalOutcomes := br.Outcomes
				reason := br.Reason
				if !isStatic {
					caseOpts := withClockMS(effOpts, ac.nowMS)
					minInputs, usedShrinkSteps = ShrinkNamedInputs(ac.inputs, shrinkSteps, func(cand []NamedInput) bool {
						if !evalPre(cand, ac.nowMS) {
							return false
						}
						dr, dErr := RunDifferentialCall(wrapped, "fari_prop_check", valuesFromNamedInputs(cand), caseOpts)
						return dErr == nil && dr != nil && !dr.Matched
					})
					if dr, dErr := RunDifferentialCall(wrapped, "fari_prop_check", valuesFromNamedInputs(minInputs), caseOpts); dErr == nil && dr != nil {
						if len(dr.Outcomes) > 0 {
							finalOutcomes = dr.Outcomes
						}
						if dr.Reason != "" {
							reason = dr.Reason
						}
					}
				}

				gotSummary := reason
				for _, o := range finalOutcomes[1:] {
					if mm := compareOutcomes(finalOutcomes[0], o); mm != "" {
						gotSummary = formatOutcomeSummary(o)
						break
					}
				}

				res.Passed = false
				res.Error = reason
				res.TargetOutcomes = finalOutcomes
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
					FirstDivergentStep: ac.caseIdx,
					FirstDivergentSeq:  uint64(ac.caseIdx + 1),
					DivergentField:     divField,
					WantSummary:        formatOutcomeSummary(finalOutcomes[0]),
					GotSummary:         gotSummary,
					Span:               failSpan,
					TargetOutcomes:     finalOutcomes,
					ShrinkSteps:        usedShrinkSteps,
					OriginalLen:        len(ac.inputs),
					MinimizedLen:       len(minInputs),
					Reason:             reason,
				}
				return res, nil
			}
		}
	} else {
		res.TargetOutcomes = []TargetOutcome{{
			Target:      TargetEval,
			Status:      OutcomeOK,
			Passed:      true,
			TraceDigest: vr.PlanDigest,
			ExitCode:    0,
		}}
	}

	return res, nil
}

func valuesFromNamedInputs(inputs []NamedInput) []eval.Value {
	out := make([]eval.Value, len(inputs))
	for i, in := range inputs {
		out[i] = in.Value.Clone()
	}
	return out
}

func candidateInDomain(prog *ir.Program, prop ir.PropertySpec, inputs []NamedInput) bool {
	if len(inputs) != len(prop.Quantifiers) {
		return false
	}
	gens := make(map[string]ir.GeneratorSpec, len(prog.Generators))
	for _, g := range prog.Generators {
		gens[g.Name] = g
	}
	for i, qb := range prop.Quantifiers {
		v := inputs[i].Value
		if qb.Type != nil {
			if _, err := eval.ValidateValue(prog, qb.Type, v, qb.Name, qb.Span); err != nil {
				return false
			}
		}
		if qb.Generator != "" {
			if gs, ok := gens[qb.Generator]; ok {
				if !valueWithinGeneratorBounds(gs, v) {
					return false
				}
			}
		}
	}
	return true
}

func valueWithinGeneratorBounds(gs ir.GeneratorSpec, v eval.Value) bool {
	switch gs.Kind {
	case ir.GenIntRange:
		lo, hi := gs.MinInt, gs.MaxInt
		if hi < lo {
			hi = lo
		}
		switch v.Kind {
		case eval.ValInt:
			return v.IntVal >= lo && v.IntVal <= hi
		case eval.ValUInt:
			uLo := uint64(0)
			if lo > 0 {
				uLo = uint64(lo)
			}
			if v.UintVal < uLo {
				return false
			}
			if hi >= 0 && v.UintVal > uint64(hi) {
				return false
			}
			return true
		}
	case ir.GenUtf8:
		if v.Kind == eval.ValString {
			n := uint64(len(v.StrVal))
			if n < gs.MinLen || (gs.MaxLen > 0 && n > gs.MaxLen) {
				return false
			}
		}
	case ir.GenBytes:
		if v.Kind == eval.ValBytes {
			n := uint64(len(v.BytesVal))
			if n < gs.MinLen || (gs.MaxLen > 0 && n > gs.MaxLen) {
				return false
			}
		}
	case ir.GenSeq:
		if v.Kind == eval.ValSeq {
			n := uint64(len(v.Elems))
			if n < gs.MinLen || (gs.MaxLen > 0 && n > gs.MaxLen) {
				return false
			}
		}
	}
	return true
}

func wrapPropertyProgram(prog *ir.Program, prop ir.PropertySpec) *ir.Program {
	cloned := cloneProgram(prog)
	params := make([]ir.ParamDecl, len(prop.Quantifiers))
	env := make(map[string]*ir.Type, len(prop.Quantifiers))
	for i, qb := range prop.Quantifiers {
		pt := qb.Type
		if pt == nil {
			pt = ir.TInt64()
		}
		params[i] = ir.ParamDecl{Name: qb.Name, Type: pt, Span: prop.Span}
		env[qb.Name] = pt
	}
	cloned.Scenarios = nil
	cloned.Properties = nil
	cloned.Generators = nil
	cloned.Functions = append(cloned.Functions, ir.FuncDecl{
		Name:   "fari_prop_check",
		Export: true,
		Params: params,
		Return: ir.TBool(),
		Body:   resolveVarTypes(cloneExpr(prop.Invariant), cloned, env),
		Span:   prop.Span,
	})
	return cloned
}
