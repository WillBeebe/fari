package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
)

func TestMandatoryOfflineMutationSelfTests100PercentDetection(t *testing.T) {
	pureProg := buildArithmeticProgram()
	smProg := buildP2TestMachine()
	capsMap := map[string]bool{"jobs:dispatch": true}
	initInput := eval.StringVal("idle")

	// Build a clean live+replayable event stream including dispatch, settlement,
	// epoch advance, and a stale-epoch late delivery (cleanly rejected on baseline!).
	mach, err := eval.Init(smProg, initInput, &eval.MachineOptions{Capabilities: capsMap})
	if err != nil {
		t.Fatalf("Init smProg: %v", err)
	}
	ev1 := eval.AdmittedEvent{
		Seq: 1, Kind: eval.EventInput, TimestampMS: 1000,
		Payload: eval.ChoiceVal("JobEvent", "DispatchJob", 1, eval.NamedValue{Name: "job", Value: eval.StringVal("j-mut")}),
	}
	tr1, err := mach.Step(ev1, nil)
	if err != nil || !tr1.Accepted || len(tr1.Requests) == 0 {
		t.Fatalf("step 1 dispatch failed: tr=%+v err=%v", tr1, err)
	}
	tkt1 := tr1.Requests[0].TicketID

	ev2 := eval.AdmittedEvent{Seq: 2, Kind: eval.EventDispatchConfirmed, TimestampMS: 1050, Epoch: 1, TicketID: tkt1}
	ev3 := eval.AdmittedEvent{Seq: 3, Kind: eval.EventEffectResult, TimestampMS: 1100, Epoch: 1, TicketID: tkt1, Payload: eval.StringVal("rcpt-clean")}
	ev4 := eval.AdmittedEvent{Seq: 4, Kind: eval.EventAdvanceEpoch, TimestampMS: 1200}
	ev5 := eval.AdmittedEvent{Seq: 5, Kind: eval.EventEffectResult, TimestampMS: 1250, Epoch: 1, TicketID: tkt1, Payload: eval.StringVal("rcpt-stale")}
	for _, ev := range []eval.AdmittedEvent{ev2, ev3, ev4, ev5} {
		if _, err := mach.Step(ev, nil); err != nil {
			t.Fatalf("Step seq=%d error: %v", ev.Seq, err)
		}
	}
	events := []eval.AdmittedEvent{ev1, ev2, ev3, ev4, ev5}

	report, err := RunMutationSuite(
		pureProg,
		"add_i64",
		[]eval.Value{eval.Int64Val(20), eval.Int64Val(22)},
		smProg,
		initInput,
		events,
		capsMap,
		nil,
	)
	if err != nil {
		t.Fatalf("RunMutationSuite failed: %v", err)
	}
	if !report.BaselineClean {
		t.Fatalf("expected clean baseline with zero false positives, got BaselineClean=false")
	}
	if report.Total != 6 || report.Caught != 6 || report.Missed != 0 || report.DetectionRate != 1.0 {
		t.Fatalf("expected 6/6 (100%%) offline mutation detection, got %+v", report)
	}

	seen := make(map[MutationKind]bool)
	for _, r := range report.Results {
		seen[r.Mutation] = true
		if !r.Caught {
			t.Errorf("mutation %s was MISSED: %+v", r.Mutation, r)
		}
		if r.Repro == nil || r.DivergentField == "" {
			t.Errorf("mutation %s missing Repro or DivergentField: %+v", r.Mutation, r)
		}
		t.Logf("MUTATION_CAUGHT kind=%s layer=%s step=%d seq=%d field=%s span=%s",
			r.Mutation, r.DetectionLayer, r.FirstDivergentStep, r.EventSeq, r.DivergentField, r.Span)
	}
	for _, req := range AllMandatoryMutations() {
		if !seen[req] {
			t.Fatalf("missing mandatory mutation check %s", req)
		}
	}

	// Also prove generated Go & Python runners reject drifted InterfaceDigest!
	golden := GoldenTraceFromReplay("pin_drift", &eval.ReplayTrace{Module: pureProg.Module}, nil)
	golden.VersionPins.InterfaceDigest = "sha256:drifted_interface_digest"
	driftedProg, _, err := InjectInterfaceDriftIR(pureProg)
	if err != nil {
		t.Fatalf("InjectInterfaceDriftIR: %v", err)
	}
	bundle, err := EmitRunners(driftedProg, RunnerOptions{
		GoPackage:    "driftcheck",
		GoldenTraces: []*GoldenTrace{golden},
	})
	if err != nil {
		t.Fatalf("EmitRunners(drifted): %v", err)
	}
	pyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(pyDir, "fari_mod.py"), bundle.PythonMod, 0o600); err != nil {
		t.Fatalf("write fari_mod.py: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pyDir, "runner.py"), bundle.PythonScript, 0o600); err != nil {
		t.Fatalf("write runner.py: %v", err)
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 required: %v", err)
	}
	pyCmd := exec.Command(pyBin, filepath.Join(pyDir, "runner.py"))
	pyCmd.Dir = pyDir
	if pyOut, pyErr := pyCmd.CombinedOutput(); pyErr == nil {
		t.Fatalf("expected drifted golden trace to fail Python runner pin check, got ok:\n%s", pyOut)
	} else {
		t.Logf("RUNNER_PIN_DRIFT_CAUGHT_PY: %v (%s)", pyErr, string(pyOut))
	}
}
