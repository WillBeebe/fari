package harness

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/harness/internal/harnessw5"
)

func w5FitsUtf8(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s)
}

func w5IsKnownTarget(t TargetKind) bool {
	if !w5FitsUtf8(string(t), 16) {
		return false
	}
	ok, err := harnessw5.TryIsKnownTarget(string(t))
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryIsKnownTarget failed unexpectedly: %v", err))
	}
	return ok
}

func w5AdvanceClockTo(curMS, tsMS int64) (int64, bool) {
	step, err := harnessw5.TryAdvanceClockTo(curMS, tsMS)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryAdvanceClockTo failed unexpectedly: %v", err))
	}
	return step.NewMs, step.Ticked
}

func w5AdvanceClockBy(curMS, deltaMS int64) (int64, bool) {
	step, err := harnessw5.TryAdvanceClockBy(curMS, deltaMS)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryAdvanceClockBy failed unexpectedly: %v", err))
	}
	return step.NewMs, step.Ticked
}

func w5EffectiveOutcomeStatus(o TargetOutcome) OutcomeStatus {
	if !w5FitsUtf8(string(o.Status), 32) {
		return o.Status
	}
	st, err := harnessw5.TryEffectiveOutcomeStatus(string(o.Status), o.Passed)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryEffectiveOutcomeStatus failed unexpectedly: %v", err))
	}
	return OutcomeStatus(st)
}

func w5CompareOutcomesVerdict(wantSt, gotSt OutcomeStatus, wantTrapEmpty, gotTrapEmpty, trapEq, digestEq bool) string {
	if !w5FitsUtf8(string(wantSt), 32) || !w5FitsUtf8(string(gotSt), 32) {
		if gotSt == OutcomeUnsupported {
			return "got_unsupported"
		}
		if gotSt == OutcomeInfraError {
			return "got_infra"
		}
		if wantSt == OutcomeInfraError {
			return "want_infra"
		}
		if wantSt != gotSt {
			return "status_mismatch"
		}
		return "match"
	}
	verdict, err := harnessw5.TryCompareOutcomesVerdict(harnessw5.OutcomeCmpInput{
		WantStatus:    string(wantSt),
		GotStatus:     string(gotSt),
		WantTrapEmpty: wantTrapEmpty,
		GotTrapEmpty:  gotTrapEmpty,
		TrapEq:        trapEq,
		DigestEq:      digestEq,
	})
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryCompareOutcomesVerdict failed unexpectedly: %v", err))
	}
	return verdict
}

func w5InfraExitCode(code int) int {
	c, err := harnessw5.TryInfraExitCode(int64(code))
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryInfraExitCode failed unexpectedly: %v", err))
	}
	return int(c)
}

func w5CapsTargetKind(hasSM, hasEffects, hasActors bool) caps.TargetKind {
	k, err := harnessw5.TryCapsTargetKind(hasSM, hasEffects, hasActors)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryCapsTargetKind failed unexpectedly: %v", err))
	}
	return caps.TargetKind(k)
}

func w5OptShrinkMax(optMax, fallback int) int {
	v, err := harnessw5.TryOptShrinkMax(int64(optMax), int64(fallback))
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryOptShrinkMax failed unexpectedly: %v", err))
	}
	return int(v)
}

func w5ClassifyRunnerEnvelope(ok, trap, infra bool) OutcomeStatus {
	st, err := harnessw5.TryClassifyRunnerEnvelope(ok, trap, infra)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryClassifyRunnerEnvelope failed unexpectedly: %v", err))
	}
	return OutcomeStatus(st)
}

func w5CompareGoldenSteps(w, g GoldenStep) string {
	field, err := harnessw5.TryCompareGoldenSteps(harnessw5.GoldenStepCmpInput{
		WSeq:          w.EventSeq,
		GSeq:          g.EventSeq,
		WAccepted:     w.Accepted,
		GAccepted:     g.Accepted,
		WEpoch:        w.Epoch,
		GEpoch:        g.Epoch,
		WClockMs:      w.ClockMS,
		GClockMs:      g.ClockMS,
		StateDigestEq: w.StateDigest == g.StateDigest,
		ReplyEq:       w.ReplySummary == g.ReplySummary,
		WPendingCount: int64(w.PendingCount),
		GPendingCount: int64(g.PendingCount),
		CheckpointEq:  w.CheckpointHash == g.CheckpointHash,
	})
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryCompareGoldenSteps failed unexpectedly: %v", err))
	}
	return field
}

func w5PlanFaultStep(kind string, delayMS int64, hasTicket bool) harnessw5.FaultStepPlan {
	if !w5FitsUtf8(kind, 32) {
		return harnessw5.FaultStepPlan{}
	}
	plan, err := harnessw5.TryPlanFaultStep(kind, delayMS, hasTicket)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryPlanFaultStep failed unexpectedly: %v", err))
	}
	return plan
}

func w5ClampMonotonicClockMS(prevMS, curMS int64) int64 {
	v, err := harnessw5.TryClampMonotonicClockMs(prevMS, curMS)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryClampMonotonicClockMs failed unexpectedly: %v", err))
	}
	return v
}

func w5IsScenarioSetupOrStaticField(field string) bool {
	if field == "" {
		return false
	}
	if !w5FitsUtf8(field, 64) {
		return strings.HasPrefix(field, "assertion_eval:")
	}
	ok, err := harnessw5.TryIsScenarioSetupOrStaticField(field)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryIsScenarioSetupOrStaticField failed unexpectedly: %v", err))
	}
	return ok
}

func w5SameScenarioFailureMode(base, cand *ScenarioResult) bool {
	var baseReproNil = base == nil || base.Repro == nil
	var candReproNil = cand == nil || cand.Repro == nil
	var baseField, baseKind, candField, candKind string
	if !baseReproNil {
		baseField = base.Repro.DivergentField
		baseKind = base.Repro.Kind
	}
	if !candReproNil {
		candField = cand.Repro.DivergentField
		candKind = cand.Repro.Kind
	}
	ok, err := harnessw5.TrySameScenarioFailureMode(harnessw5.ScenarioFailureCmpInput{
		CandNil:        cand == nil,
		CandPassed:     cand != nil && cand.Passed,
		BaseNil:        base == nil,
		BaseReproNil:   baseReproNil,
		CandReproNil:   candReproNil,
		BaseFieldEmpty: baseField == "",
		FieldsEq:       candField == baseField,
		KindsBothSet:   baseKind != "" && candKind != "",
		KindsEq:        candKind == baseKind,
		BaseIsStatic:   w5IsScenarioSetupOrStaticField(baseField),
		CandIsStatic:   w5IsScenarioSetupOrStaticField(candField),
	})
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TrySameScenarioFailureMode failed unexpectedly: %v", err))
	}
	return ok
}

func w5MaxU64(a, b uint64) uint64 {
	v, err := harnessw5.TryMaxU64(a, b)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryMaxU64 failed unexpectedly: %v", err))
	}
	return v
}

func w5MaxI64(a, b int64) int64 {
	v, err := harnessw5.TryMaxI64(a, b)
	if err != nil {
		panic(fmt.Sprintf("harnessw5 TryMaxI64 failed unexpectedly: %v", err))
	}
	return v
}
