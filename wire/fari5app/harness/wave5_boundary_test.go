package harness

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/harness/internal/harnessw5"
)

func TestWave5HarnessBoundaries(t *testing.T) {
	// Target validation cap=16 and cap+1=17 + invalid UTF-8.
	if ok, err := harnessw5.TryIsKnownTarget("otp"); err != nil || !ok {
		t.Fatalf("TryIsKnownTarget(otp) = (%v, %v), want true", ok, err)
	}
	if ok, err := harnessw5.TryIsKnownTarget(strings.Repeat("x", 16)); err != nil || ok {
		t.Fatalf("TryIsKnownTarget(16 bytes) = (%v, %v), want false", ok, err)
	}
	if _, err := harnessw5.TryIsKnownTarget(strings.Repeat("x", 17)); err == nil {
		t.Fatal("TryIsKnownTarget(17 bytes) must return explicit error")
	}
	if _, err := harnessw5.TryIsKnownTarget("\xff"); err == nil {
		t.Fatal("TryIsKnownTarget(invalid UTF-8) must return explicit error")
	}
	if IsKnownTarget(TargetKind(strings.Repeat("x", 40))) {
		t.Fatal("IsKnownTarget(40 bytes) must return false without trapping")
	}

	// VirtualClock AdvanceBy saturating boundary at MaxInt64.
	if step, err := harnessw5.TryAdvanceClockBy(math.MaxInt64-5, 100); err != nil || !step.Ticked || step.NewMs != math.MaxInt64 {
		t.Fatalf("TryAdvanceClockBy saturate = (%+v, %v), want NewMs=MaxInt64 Ticked=true", step, err)
	}
	if step, err := harnessw5.TryAdvanceClockBy(-10, 25); err != nil || !step.Ticked || step.NewMs != 15 {
		t.Fatalf("TryAdvanceClockBy(-10, 25) = (%+v, %v), want NewMs=15 Ticked=true", step, err)
	}

	// Scenario static field classification at cap=64, cap+1=65, UTF-8 preservation.
	if ok, err := harnessw5.TryIsScenarioSetupOrStaticField("assertion_eval:step1"); err != nil || !ok {
		t.Fatalf("TryIsScenarioSetupOrStaticField(assertion_eval:step1) = (%v, %v), want true", ok, err)
	}
	if ok, err := harnessw5.TryIsScenarioSetupOrStaticField("assertion_eval:" + strings.Repeat("π", 10)); err != nil || !ok {
		t.Fatalf("TryIsScenarioSetupOrStaticField UTF-8 prefix = (%v, %v), want true", ok, err)
	}
	if _, err := harnessw5.TryIsScenarioSetupOrStaticField(strings.Repeat("a", 65)); err == nil {
		t.Fatal("TryIsScenarioSetupOrStaticField(65 bytes) must return explicit error")
	}
	if !isScenarioSetupOrStaticField("assertion_eval:" + strings.Repeat("x", 80)) {
		t.Fatal("adapter must preserve assertion_eval: prefix semantics past 64 bytes")
	}

	// PlanFaultStep defaults & timeout ticket cancellation.
	if plan, err := harnessw5.TryPlanFaultStep("delay", 0, false); err != nil || !plan.DelayEvent || plan.DelayMs != 100 {
		t.Fatalf("TryPlanFaultStep(delay, 0) = (%+v, %v), want DelayEvent=true DelayMs=100", plan, err)
	}
	if plan, err := harnessw5.TryPlanFaultStep("timeout", 0, true); err != nil || !plan.TimeoutEvent || !plan.CancelTicket || plan.DelayMs != 60000 {
		t.Fatalf("TryPlanFaultStep(timeout, 0, true) = (%+v, %v), want DelayMs=60000 CancelTicket=true", plan, err)
	}

	// Outcome comparison verdicts & runner envelope classification.
	if v, err := harnessw5.TryCompareOutcomesVerdict(harnessw5.OutcomeCmpInput{
		WantStatus: "trap", GotStatus: "trap", WantTrapEmpty: false, GotTrapEmpty: false, TrapEq: false,
	}); err != nil || v != "trap_mismatch" {
		t.Fatalf("TryCompareOutcomesVerdict trap mismatch = (%q, %v), want trap_mismatch", v, err)
	}
	if st, err := harnessw5.TryClassifyRunnerEnvelope(false, true, false); err != nil || st != "trap" {
		t.Fatalf("TryClassifyRunnerEnvelope trap = (%q, %v), want trap", st, err)
	}
	if c, err := harnessw5.TryClampMonotonicClockMs(500, 300); err != nil || c != 500 {
		t.Fatalf("TryClampMonotonicClockMs(500, 300) = (%d, %v), want 500", c, err)
	}
}
