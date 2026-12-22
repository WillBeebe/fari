package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type stateMachineTargetResult struct {
	Outcome            TargetOutcome
	Matched            bool
	FirstDivergentStep int
	FirstDivergentSeq  uint64
	DivergentField     string
	WantSummary        string
	GotSummary         string
	Reason             string
}

type smStepOutcome struct {
	Accepted      bool
	ReplyKind     string
	FailureReason string
	State         any
	HasReply      bool
	Reply         any
}

func stateMachineStepErrType(prog *ir.Program, sm *ir.StateMachineSpec) *ir.Type {
	if prog == nil || sm == nil {
		return nil
	}
	stepFn := prog.LookupFunc(sm.StepFn)
	if stepFn == nil {
		return nil
	}
	rt := resolveAliasProg(prog, stepFn.Return)
	if rt != nil && rt.Kind == ir.TypeResult {
		return rt.Err
	}
	return nil
}

func runStateMachineTarget(
	prog *ir.Program,
	initVal eval.Value,
	recorded []eval.AdmittedEvent,
	faults []ir.FaultInjectionSpec,
	evalTrace *eval.ReplayTrace,
	tg TargetKind,
	opts *RunOptions,
) stateMachineTargetResult {
	if !IsKnownTarget(tg) {
		msg := fmt.Sprintf("unsupported target %q (supported: eval, go, python, js, otp)", tg)
		return stateMachineTargetResult{
			Outcome:            unsupportedTargetOutcome(tg, msg),
			Matched:            false,
			FirstDivergentStep: -1,
			DivergentField:     "target_unsupported",
			GotSummary:         msg,
			Reason:             msg,
		}
	}

	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, tg); !ok {
		return stateMachineTargetResult{
			Outcome:            out,
			Matched:            false,
			FirstDivergentStep: -1,
			DivergentField:     "target_unsupported",
			GotSummary:         out.Error,
			Reason:             out.Error,
		}
	}

	if reason := unsupportedStateMachineFeatureReason(recorded, evalTrace, faults, tg); reason != "" {
		out := unsupportedTargetOutcome(tg, reason)
		return stateMachineTargetResult{
			Outcome:            out,
			Matched:            false,
			FirstDivergentStep: -1,
			DivergentField:     "target_unsupported",
			GotSummary:         reason,
			Reason:             reason,
		}
	}

	hasCorrupt := false
	for _, f := range faults {
		if f.Kind == ir.FaultCorruptPayload {
			hasCorrupt = true
			break
		}
	}

	timeout := optTimeoutOrDefault(opts)
	switch tg {
	case TargetGo:
		pkg := safeModuleName(emitProg.Module)
		gOut, err := emitgo.Emit(emitProg, emitgo.Options{Package: pkg, Target: caps.TargetGoApp})
		if err != nil {
			out := classifyEmitError(TargetGo, err)
			return stateMachineTargetResult{
				Outcome:            out,
				Matched:            false,
				FirstDivergentStep: -1,
				DivergentField:     divergentFieldForOutcome(out),
				GotSummary:         out.Error,
				Reason:             out.Error,
			}
		}
		return ExecuteGoStateMachine(emitProg, gOut.Code, pkg, initVal, recorded, hasCorrupt, evalTrace, timeout)

	case TargetOTP:
		mod := safeModuleName(emitProg.Module)
		oOut, err := emitotp.Emit(emitProg, emitotp.Options{Module: mod})
		if err != nil {
			out := classifyEmitError(TargetOTP, err)
			return stateMachineTargetResult{
				Outcome:            out,
				Matched:            false,
				FirstDivergentStep: -1,
				DivergentField:     divergentFieldForOutcome(out),
				GotSummary:         out.Error,
				Reason:             out.Error,
			}
		}
		return ExecuteOTPStateMachine(emitProg, oOut.Erlang, mod, initVal, recorded, evalTrace, optErlBin(opts), optErlcBin(opts), timeout)

	default:
		msg := fmt.Sprintf("target %q does not support state-machine scenario execution", tg)
		return stateMachineTargetResult{
			Outcome:            unsupportedTargetOutcome(tg, msg),
			Matched:            false,
			FirstDivergentStep: -1,
			DivergentField:     "target_unsupported",
			GotSummary:         msg,
			Reason:             msg,
		}
	}
}

func divergentFieldForOutcome(o TargetOutcome) string {
	switch effectiveOutcomeStatus(o) {
	case OutcomeUnsupported:
		return "target_unsupported"
	case OutcomeInfraError:
		return "target_infra_error"
	default:
		return "state_digest"
	}
}

func unsupportedStateMachineFeatureReason(
	recorded []eval.AdmittedEvent,
	evalTrace *eval.ReplayTrace,
	faults []ir.FaultInjectionSpec,
	tg TargetKind,
) string {
	for _, ev := range recorded {
		if ev.Kind != eval.EventInput {
			return fmt.Sprintf("%s state-machine harness supports EventInput transitions and offline replay with zero live effects, but does not support P2 lifecycle event %q (seq=%d); supported on eval", tg, ev.Kind, ev.Seq)
		}
	}
	if evalTrace != nil {
		for _, entry := range evalTrace.Entries {
			if len(entry.Transition.Requests) > 0 || len(entry.PendingTickets) > 0 {
				return fmt.Sprintf("%s state-machine harness does not support suspended P2 external effect requests or continuations (step=%d); supported on eval", tg, entry.Index)
			}
			if !entry.Transition.Accepted {
				return fmt.Sprintf("%s state-machine harness does not support rejected P2 lifecycle transition at step %d; supported on eval", tg, entry.Index)
			}
		}
	}
	for _, f := range faults {
		if f.Kind == ir.FaultExhaustBudget {
			return fmt.Sprintf("%s state-machine harness does not support FaultExhaustBudget step-granularity injection; supported on eval", tg)
		}
		if f.Kind == ir.FaultCorruptPayload && tg != TargetGo {
			return fmt.Sprintf("%s state-machine harness does not support checkpoint tampering validation; supported on eval and go", tg)
		}
	}
	return ""
}

// ExecuteGoStateMachine compiles generated Go state-machine source `goCode` in an isolated
// temp module with a forbidden-effect host (zero live application effects), runs every
// EventInput step plus Checkpoint/Restore/ReplayStateMachine, and compares step-by-step
// canonical state digests against evalTrace. Exported for offline mutation/negative tests.
func ExecuteGoStateMachine(
	prog *ir.Program,
	goCode []byte,
	pkg string,
	initVal eval.Value,
	recorded []eval.AdmittedEvent,
	testCorruptCheckpoint bool,
	evalTrace *eval.ReplayTrace,
	timeout time.Duration,
) stateMachineTargetResult {
	sm := prog.StateMachine
	if sm == nil {
		out := infraErrorOutcome(TargetGo, 1, "program has no StateMachine")
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", Reason: out.Error}
	}
	goPath, err := findTool("", "go")
	if err != nil {
		out := infraErrorOutcome(TargetGo, 127, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	dir, err := os.MkdirTemp("", "fari-harness-gosm-*")
	if err != nil {
		out := infraErrorOutcome(TargetGo, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(fmt.Sprintf("module example.com/%s\n\ngo 1.24\n", pkg)), 0o600); err != nil {
		out := infraErrorOutcome(TargetGo, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	pkgDir := filepath.Join(dir, pkg)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		out := infraErrorOutcome(TargetGo, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	if err := os.WriteFile(filepath.Join(pkgDir, pkg+".go"), goCode, 0o600); err != nil {
		out := infraErrorOutcome(TargetGo, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	inputT := sm.InputType
	if inputT == nil {
		inputT = ir.TUnit()
	}
	eventT := sm.EventType
	if eventT == nil {
		eventT = ir.TUnit()
	}
	initExpr, encErr := encodeGoLiteral(prog, inputT, initVal)
	if encErr != nil {
		out := unsupportedTargetOutcome(TargetGo, encErr.Error())
		if !isUnsupportedEncodingErr(encErr) {
			out = infraErrorOutcome(TargetGo, 1, encErr.Error())
		}
		divField := "target_unsupported"
		if out.Status == OutcomeInfraError {
			divField = "target_infra_error"
		}
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: divField, GotSummary: out.Error, Reason: out.Error}
	}
	evExprs := make([]string, len(recorded))
	for i, ev := range recorded {
		enc, eErr := encodeGoLiteral(prog, eventT, ev.Payload)
		if eErr != nil {
			out := unsupportedTargetOutcome(TargetGo, eErr.Error())
			if !isUnsupportedEncodingErr(eErr) {
				out = infraErrorOutcome(TargetGo, 1, eErr.Error())
			}
			divField := "target_unsupported"
			if out.Status == OutcomeInfraError {
				divField = "target_infra_error"
			}
			return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: i, DivergentField: divField, GotSummary: out.Error, Reason: out.Error}
		}
		evExprs[i] = enc
	}

	var drv strings.Builder
	fmt.Fprintf(&drv, "package %s\n\n", pkg)
	drv.WriteString(`import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

`)
	drv.WriteString(goSafeJSONHelper)
	drv.WriteString(`
type harnessNoEffectsHost struct{}

func (harnessNoEffectsHost) CallEffect(_ context.Context, req F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, fmt.Errorf("FORBIDDEN_LIVE_EFFECT: %s", req.Effect)
}

func (harnessNoEffectsHost) ReconcileEffect(_ context.Context, req F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, fmt.Errorf("FORBIDDEN_LIVE_RECONCILE: %s", req.Effect)
}

func TestGoStateMachineHarness(t *testing.T) {
`)
	fmt.Fprintf(&drv, "\tm, err := InitStateMachine(%s, F5Limits{}, harnessNoEffectsHost{})\n", initExpr)
	drv.WriteString("\tif err != nil {\n\t\tfmt.Printf(\"FARI_SM_INIT_TRAP:%s\\n\", err.Error())\n\t\treturn\n\t}\n\tdefer m.Close()\n")
	drv.WriteString("\tinitCP, cpErr := m.Checkpoint()\n\tif cpErr != nil {\n\t\tt.Fatalf(\"checkpoint failed: %v\", cpErr)\n\t}\n")
	drv.WriteString("\trestored, rErr := RestoreStateMachine(initCP, nil, harnessNoEffectsHost{})\n\tif rErr != nil {\n\t\tt.Fatalf(\"restore failed: %v\", rErr)\n\t}\n\trestored.Close()\n")
	if testCorruptCheckpoint {
		drv.WriteString("\tvar tampered F5Checkpoint\n\tif uErr := json.Unmarshal(initCP, &tampered); uErr != nil { t.Fatalf(\"unmarshal cp: %v\", uErr) }\n")
		drv.WriteString("\ttampered.StepCount += 777\n\ttRaw, _ := json.Marshal(tampered)\n")
		drv.WriteString("\tif badM, badErr := RestoreStateMachine(tRaw, nil, harnessNoEffectsHost{}); badErr == nil {\n\t\tbadM.Close()\n\t\tt.Fatalf(\"tampered checkpoint was accepted by RestoreStateMachine\")\n\t}\n")
	}
	fmt.Fprintf(&drv, "\tevents := []%s{%s}\n", goTypeExpr(prog, eventT), strings.Join(evExprs, ", "))
	drv.WriteString("\trecEvents := make([]F5RecordedEvent, 0, len(events))\n")
	drv.WriteString("\tfor i, ev := range events {\n")
	drv.WriteString("\t\tevRaw, mErr := json.Marshal(ev)\n\t\tif mErr != nil { t.Fatalf(\"marshal ev %d: %v\", i, mErr) }\n")
	drv.WriteString("\t\trecEvents = append(recEvents, F5RecordedEvent{Kind: \"event\", EventJSON: evRaw})\n")
	drv.WriteString("\t\tout, sErr := m.Step(ev, nil)\n\t\tif sErr != nil {\n\t\t\tfmt.Printf(\"FARI_SM_STEP:%d:TRAP:%s\\n\", i, sErr.Error())\n\t\t\treturn\n\t\t}\n")
	drv.WriteString("\t\tstepPayload := map[string]any{\"accepted\": out.Accepted, \"reply_kind\": out.ReplyKind, \"failure_reason\": out.FailureReason, \"state\": out.State, \"reply\": out.Reply}\n")
	drv.WriteString("\t\tstRaw, sMErr := f5HarnessSafeMarshal(stepPayload)\n\t\tif sMErr != nil { t.Fatalf(\"marshal step %d outcome: %v\", i, sMErr) }\n")
	drv.WriteString("\t\tfmt.Printf(\"FARI_SM_STEP:%d:OK:%s\\n\", i, string(stRaw))\n")
	drv.WriteString("\t}\n")
	drv.WriteString("\trep, repErr := ReplayStateMachine(initCP, nil, recEvents)\n\tif repErr != nil { t.Fatalf(\"ReplayStateMachine failed: %v\", repErr) }\n")
	drv.WriteString("\tif rep.ExternalHostInvocations != 0 { t.Fatalf(\"ReplayStateMachine invoked external host %d times\", rep.ExternalHostInvocations) }\n")
	drv.WriteString("\tif rep.StepsExecuted != uint64(len(events)) { t.Fatalf(\"ReplayStateMachine steps=%d want=%d\", rep.StepsExecuted, len(events)) }\n")
	drv.WriteString("\tliveFinal, _ := f5HarnessSafeMarshal(m.State)\n\trepFinal, _ := f5HarnessSafeMarshal(rep.FinalState)\n")
	drv.WriteString("\tif string(liveFinal) != string(repFinal) { t.Fatalf(\"ReplayStateMachine final state diverged from live Step: live=%s replay=%s\", liveFinal, repFinal) }\n")
	drv.WriteString("\tfmt.Printf(\"FARI_SM_FINAL:%s\\n\", string(liveFinal))\n")
	drv.WriteString("\tfmt.Printf(\"FARI_SM_CP:%s\\n\", rep.Checkpoint.Digest)\n")
	drv.WriteString("}\n")

	if err := os.WriteFile(filepath.Join(pkgDir, pkg+"_sm_test.go"), []byte(drv.String()), 0o600); err != nil {
		out := infraErrorOutcome(TargetGo, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, goPath, "test", "-count=1", "-v", "./"+pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	rawOut, runErr := cmd.CombinedOutput()
	outStr := string(rawOut)
	if runErr != nil {
		out := infraErrorOutcome(TargetGo, 1, fmt.Sprintf("go state-machine test failed: %v\n%s", runErr, outStr))
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	if initTrap, ok := extractPrefixedLine(outStr, "FARI_SM_INIT_TRAP:"); ok {
		out := trapOutcome(TargetGo, canonicalTrapCode("", initTrap), initTrap)
		return stateMachineTargetResult{
			Outcome:            out,
			Matched:            false,
			FirstDivergentStep: -1,
			DivergentField:     "machine_init",
			WantSummary:        "valid initialization",
			GotSummary:         initTrap,
			Reason:             fmt.Sprintf("go state-machine init trapped: %s", initTrap),
		}
	}

	stepJSONs := make([]string, len(recorded))
	stepSeen := make([]bool, len(recorded))
	for _, line := range strings.Split(outStr, "\n") {
		tr := strings.TrimSpace(line)
		if !strings.HasPrefix(tr, "FARI_SM_STEP:") {
			continue
		}
		rest := strings.TrimPrefix(tr, "FARI_SM_STEP:")
		c1 := strings.IndexByte(rest, ':')
		if c1 <= 0 {
			continue
		}
		idx, iErr := strconv.Atoi(rest[:c1])
		if iErr != nil || idx < 0 || idx >= len(recorded) {
			continue
		}
		tail := rest[c1+1:]
		if strings.HasPrefix(tail, "TRAP:") {
			msg := strings.TrimPrefix(tail, "TRAP:")
			out := trapOutcome(TargetGo, canonicalTrapCode("", msg), msg)
			return stateMachineTargetResult{
				Outcome:            out,
				Matched:            false,
				FirstDivergentStep: idx,
				FirstDivergentSeq:  recorded[idx].Seq,
				DivergentField:     "step_trap",
				WantSummary:        "accepted transition",
				GotSummary:         msg,
				Reason:             fmt.Sprintf("go state-machine trapped at step %d: %s", idx, msg),
			}
		}
		if strings.HasPrefix(tail, "OK:") {
			stepJSONs[idx] = strings.TrimPrefix(tail, "OK:")
			stepSeen[idx] = true
		}
	}

	finalRaw, hasFinal := extractPrefixedLine(outStr, "FARI_SM_FINAL:")
	cpDig, _ := extractPrefixedLine(outStr, "FARI_SM_CP:")
	if !hasFinal {
		out := infraErrorOutcome(TargetGo, 1, "missing FARI_SM_FINAL marker:\n"+outStr)
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	stepOutcomes := make([]smStepOutcome, len(recorded))
	for i := range recorded {
		if !stepSeen[i] {
			out := infraErrorOutcome(TargetGo, 1, fmt.Sprintf("missing FARI_SM_STEP:%d marker", i))
			return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: i, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
		}
		var parsedStep struct {
			Accepted      bool            `json:"accepted"`
			ReplyKind     string          `json:"reply_kind"`
			FailureReason string          `json:"failure_reason"`
			State         json.RawMessage `json:"state"`
			Reply         json.RawMessage `json:"reply"`
		}
		if uErr := json.Unmarshal([]byte(stepJSONs[i]), &parsedStep); uErr != nil {
			out := infraErrorOutcome(TargetGo, 1, fmt.Sprintf("decode go sm step %d outcome: %v", i, uErr))
			return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: i, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
		}
		stCanon, nErr := normalizeGoOutputJSON(prog, sm.StateType, parsedStep.State)
		if nErr != nil {
			out := infraErrorOutcome(TargetGo, 1, fmt.Sprintf("step %d state: %v", i, nErr))
			return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: i, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
		}
		var repCanon any
		hasReply := false
		if parsedStep.ReplyKind == string(eval.ReplyTerminal) {
			repT := sm.ReplyType
			if repT == nil {
				repT = ir.TUnit()
			}
			rc, rErr := normalizeGoOutputJSON(prog, repT, parsedStep.Reply)
			if rErr != nil {
				out := infraErrorOutcome(TargetGo, 1, fmt.Sprintf("step %d reply: %v", i, rErr))
				return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: i, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
			}
			repCanon = rc
			hasReply = true
		}
		stepOutcomes[i] = smStepOutcome{
			Accepted:      parsedStep.Accepted,
			ReplyKind:     parsedStep.ReplyKind,
			FailureReason: parsedStep.FailureReason,
			State:         stCanon,
			HasReply:      hasReply,
			Reply:         repCanon,
		}
	}
	finalCanon, nErr := normalizeGoOutputJSON(prog, sm.StateType, []byte(finalRaw))
	if nErr != nil {
		out := infraErrorOutcome(TargetGo, 1, nErr.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	return compareStateMachineSteps(prog, TargetGo, sm, stateMachineStepErrType(prog, sm), stepOutcomes, finalCanon, cpDig, recorded, evalTrace)
}

// ExecuteOTPStateMachine compiles generated Erlang source `erlCode` with `erlc` and runs
// InitFn + every EventInput StepFn in an offline BEAM node (`erl -noshell`), comparing
// step-by-step canonical state digests against evalTrace. Exported for negative/mutation tests.
func ExecuteOTPStateMachine(
	prog *ir.Program,
	erlCode []byte,
	mod string,
	initVal eval.Value,
	recorded []eval.AdmittedEvent,
	evalTrace *eval.ReplayTrace,
	erlBin, erlcBin string,
	timeout time.Duration,
) stateMachineTargetResult {
	sm := prog.StateMachine
	if sm == nil {
		out := infraErrorOutcome(TargetOTP, 1, "program has no StateMachine")
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", Reason: out.Error}
	}
	erlcPath, err := findBeamTool(erlcBin, "erlc")
	if err != nil {
		out := infraErrorOutcome(TargetOTP, 127, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	erlPath, err := findBeamTool(erlBin, "erl")
	if err != nil {
		out := infraErrorOutcome(TargetOTP, 127, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	dir, err := os.MkdirTemp("", "fari-harness-otpsm-*")
	if err != nil {
		out := infraErrorOutcome(TargetOTP, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	defer os.RemoveAll(dir)

	modFile := filepath.Join(dir, mod+".erl")
	drvMod := mod + "_sm_drv"
	drvFile := filepath.Join(dir, drvMod+".erl")
	if err := os.WriteFile(modFile, erlCode, 0o600); err != nil {
		out := infraErrorOutcome(TargetOTP, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	drvSrc, encErr := buildOTPSMDriverScript(mod, drvMod, prog, initVal, recorded)
	if encErr != nil {
		out := unsupportedTargetOutcome(TargetOTP, encErr.Error())
		if !isUnsupportedEncodingErr(encErr) {
			out = infraErrorOutcome(TargetOTP, 1, encErr.Error())
		}
		divField := "target_unsupported"
		if out.Status == OutcomeInfraError {
			divField = "target_infra_error"
		}
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: divField, GotSummary: out.Error, Reason: out.Error}
	}
	if err := os.WriteFile(drvFile, []byte(drvSrc), 0o600); err != nil {
		out := infraErrorOutcome(TargetOTP, 1, err.Error())
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cCmd := exec.CommandContext(ctx, erlcPath, "-o", dir, modFile, drvFile)
	cCmd.Dir = dir
	if cOut, cErr := cCmd.CombinedOutput(); cErr != nil {
		out := infraErrorOutcome(TargetOTP, 1, fmt.Sprintf("erlc state-machine compile failed: %v\n%s", cErr, cOut))
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	rCmd := exec.CommandContext(ctx, erlPath, erlExecArgs(dir, drvMod, "run")...)
	rCmd.Dir = dir
	rOut, rErr := rCmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rOut))
	if rErr != nil {
		out := infraErrorOutcome(TargetOTP, 1, fmt.Sprintf("erl state-machine run failed: %v\n%s", rErr, outStr))
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}

	lines := strings.Split(outStr, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	type otpSMStepJSON struct {
		Accepted  bool   `json:"accepted"`
		ReplyKind string `json:"reply_kind"`
		HasReply  bool   `json:"has_reply"`
		State     any    `json:"state"`
		Reply     any    `json:"reply"`
	}
	var parsed struct {
		OK    bool            `json:"ok"`
		Trap  bool            `json:"trap"`
		Infra bool            `json:"infra"`
		Code  string          `json:"code"`
		Step  int             `json:"step"`
		Err   string          `json:"err"`
		Steps []otpSMStepJSON `json:"steps"`
		Final any             `json:"final"`
	}
	dec := json.NewDecoder(strings.NewReader(last))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		out := infraErrorOutcome(TargetOTP, 1, fmt.Sprintf("unmarshal otp sm output (%v): %s", err, outStr))
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	if !parsed.OK {
		if parsed.Trap && !parsed.Infra {
			out := trapOutcome(TargetOTP, canonicalTrapCode(parsed.Code, parsed.Err), parsed.Err)
			var seq uint64
			if parsed.Step >= 0 && parsed.Step < len(recorded) {
				seq = recorded[parsed.Step].Seq
			}
			return stateMachineTargetResult{
				Outcome:            out,
				Matched:            false,
				FirstDivergentStep: parsed.Step,
				FirstDivergentSeq:  seq,
				DivergentField:     "step_trap",
				WantSummary:        "accepted transition",
				GotSummary:         parsed.Err,
				Reason:             fmt.Sprintf("otp state-machine trapped at step %d: %s", parsed.Step, parsed.Err),
			}
		}
		out := infraErrorOutcome(TargetOTP, 1, parsed.Err)
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: parsed.Step, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	if len(parsed.Steps) != len(recorded) {
		out := infraErrorOutcome(TargetOTP, 1, fmt.Sprintf("otp sm returned %d steps, expected %d", len(parsed.Steps), len(recorded)))
		return stateMachineTargetResult{Outcome: out, Matched: false, FirstDivergentStep: -1, DivergentField: "target_infra_error", GotSummary: out.Error, Reason: out.Error}
	}
	stepOutcomes := make([]smStepOutcome, len(parsed.Steps))
	for i, s := range parsed.Steps {
		so := smStepOutcome{
			Accepted:  s.Accepted,
			ReplyKind: s.ReplyKind,
			State:     normalizeCanonFloatObj(s.State),
			HasReply:  s.HasReply,
		}
		if s.HasReply {
			so.Reply = normalizeCanonFloatObj(s.Reply)
		}
		stepOutcomes[i] = so
	}
	finalNorm := normalizeCanonFloatObj(parsed.Final)
	return compareStateMachineSteps(prog, TargetOTP, sm, stateMachineStepErrType(prog, sm), stepOutcomes, finalNorm, "", recorded, evalTrace)
}

func buildOTPSMDriverScript(mod, drvMod string, prog *ir.Program, initVal eval.Value, recorded []eval.AdmittedEvent) (string, error) {
	sm := prog.StateMachine
	initFn := prog.LookupFunc(sm.InitFn)
	stepFn := prog.LookupFunc(sm.StepFn)
	stateSchema := goSchemaToErlLiteral(prog, sm.StateType, map[string]bool{})
	replySchema := goSchemaToErlLiteral(prog, sm.ReplyType, map[string]bool{})
	errSchema := "#{kind => other}"

	initArgs := "[]"
	if initFn != nil && len(initFn.Params) >= 1 {
		enc, err := encodeErlTerm(prog, initFn.Params[0].Type, initVal)
		if err != nil {
			return "", err
		}
		initArgs = "[" + enc + "]"
	}
	initResult := false
	if initFn != nil {
		if rt := resolveAliasProg(prog, initFn.Return); rt != nil && rt.Kind == ir.TypeResult {
			initResult = true
		}
	}

	stepResult := false
	stepPair := false
	stepArity := 2
	if stepFn != nil {
		stepArity = len(stepFn.Params)
		rt := resolveAliasProg(prog, stepFn.Return)
		if rt != nil && rt.Kind == ir.TypeResult {
			stepResult = true
			errSchema = goSchemaToErlLiteral(prog, rt.Err, map[string]bool{})
			rt = resolveAliasProg(prog, rt.Elem)
		}
		stateNotTuple := sm.StateType == nil || resolveAliasProg(prog, sm.StateType).Kind != ir.TypeTuple
		if rt != nil && rt.Kind == ir.TypeTuple && len(rt.Elems) == 2 && stateNotTuple {
			stepPair = true
		}
	}

	evTerms := make([]string, len(recorded))
	for i, ev := range recorded {
		enc, err := encodeErlTerm(prog, sm.EventType, ev.Payload)
		if err != nil {
			return "", err
		}
		evTerms[i] = enc
	}

	var b strings.Builder
	fmt.Fprintf(&b, "-module('%s').\n-export([run/0]).\n\n", drvMod)
	b.WriteString("run() ->\n")
	fmt.Fprintf(&b, "    Mod = '%s',\n", mod)
	fmt.Fprintf(&b, "    StateSchema = %s,\n", stateSchema)
	fmt.Fprintf(&b, "    ReplySchema = %s,\n", replySchema)
	fmt.Fprintf(&b, "    ErrSchema = %s,\n", errSchema)
	b.WriteString("    case code:ensure_loaded(Mod) of\n")
	b.WriteString("        {module, Mod} ->\n")
	fmt.Fprintf(&b, "            InitArgs = %s,\n", initArgs)
	fmt.Fprintf(&b, "            case erlang:function_exported(Mod, 'f_%s', length(InitArgs)) of\n", sm.InitFn)
	b.WriteString("                false ->\n")
	b.WriteString("                    io:format(\"{\\\"ok\\\":false,\\\"infra\\\":true,\\\"step\\\":-1,\\\"err\\\":\\\"missing init function\\\"}\\n\"),\n")
	b.WriteString("                    halt(0);\n")
	b.WriteString("                true ->\n")
	fmt.Fprintf(&b, "                    try apply(Mod, 'f_%s', InitArgs) of\n", sm.InitFn)
	b.WriteString("                        RawInit ->\n")
	if initResult {
		b.WriteString("                            case RawInit of\n")
		b.WriteString("                                {ok, S0} -> run_steps(Mod, S0, [" + strings.Join(evTerms, ", ") + "], 0, [], StateSchema, ReplySchema, ErrSchema);\n")
		b.WriteString("                                {err, IErr} ->\n")
		b.WriteString("                                    IMsg = iolist_to_binary(io_lib:format(\"init_err:~p\", [IErr])),\n")
		b.WriteString("                                    io:format(\"{\\\"ok\\\":false,\\\"trap\\\":true,\\\"step\\\":-1,\\\"err\\\":\\\"~s\\\"}\\n\", [escape_json(IMsg)]),\n")
		b.WriteString("                                    halt(0)\n")
		b.WriteString("                            end\n")
	} else {
		fmt.Fprintf(&b, "                            run_steps(Mod, RawInit, [%s], 0, [], StateSchema, ReplySchema, ErrSchema)\n", strings.Join(evTerms, ", "))
	}
	b.WriteString("                    catch\n")
	b.WriteString("                        IClass:IReason ->\n")
	b.WriteString("                            IMsg2 = iolist_to_binary(io_lib:format(\"~p:~p\", [IClass, IReason])),\n")
	b.WriteString("                            case classify_fari_trap(IClass, IReason) of\n")
	b.WriteString("                                {trap, ICode} -> io:format(\"{\\\"ok\\\":false,\\\"trap\\\":true,\\\"code\\\":\\\"~s\\\",\\\"step\\\":-1,\\\"err\\\":\\\"~s\\\"}\\n\", [ICode, escape_json(IMsg2)]);\n")
	b.WriteString("                                infra -> io:format(\"{\\\"ok\\\":false,\\\"infra\\\":true,\\\"step\\\":-1,\\\"err\\\":\\\"~s\\\"}\\n\", [escape_json(IMsg2)])\n")
	b.WriteString("                            end,\n")
	b.WriteString("                            halt(0)\n")
	b.WriteString("                    end\n")
	b.WriteString("            end;\n")
	b.WriteString("        LoadErr ->\n")
	b.WriteString("            LMsg = iolist_to_binary(io_lib:format(\"load_failed:~p\", [LoadErr])),\n")
	b.WriteString("            io:format(\"{\\\"ok\\\":false,\\\"infra\\\":true,\\\"step\\\":-1,\\\"err\\\":\\\"~s\\\"}\\n\", [escape_json(LMsg)]),\n")
	b.WriteString("            halt(0)\n")
	b.WriteString("    end.\n\n")

	b.WriteString("run_steps(_Mod, FinalSt, [], _Idx, AccRev, StateSchema, _ReplySchema, _ErrSchema) ->\n")
	b.WriteString("    Steps = lists:reverse(AccRev),\n")
	b.WriteString("    FinalJson = encode_canon(FinalSt, StateSchema),\n")
	b.WriteString("    io:format(\"{\\\"ok\\\":true,\\\"steps\\\":[~s],\\\"final\\\":~s}\\n\", [iolist_to_binary(lists:join(<<\",\">>, Steps)), FinalJson]),\n")
	b.WriteString("    halt(0);\n")
	b.WriteString("run_steps(Mod, CurSt, [Ev | Rest], Idx, AccRev, StateSchema, ReplySchema, ErrSchema) ->\n")
	callArgs := "[CurSt, Ev]"
	if stepArity == 1 {
		callArgs = "[CurSt]"
	}
	fmt.Fprintf(&b, "    StepArgs = %s,\n", callArgs)
	fmt.Fprintf(&b, "    case erlang:function_exported(Mod, 'f_%s', length(StepArgs)) of\n", sm.StepFn)
	b.WriteString("        false ->\n")
	b.WriteString("            io:format(\"{\\\"ok\\\":false,\\\"infra\\\":true,\\\"step\\\":~p,\\\"err\\\":\\\"missing step function\\\"}\\n\", [Idx]),\n")
	b.WriteString("            halt(0);\n")
	b.WriteString("        true ->\n")
	fmt.Fprintf(&b, "            try apply(Mod, 'f_%s', StepArgs) of\n", sm.StepFn)
	b.WriteString("                RawOut ->\n")
	switch {
	case stepResult && stepPair:
		b.WriteString("                    case RawOut of\n")
		b.WriteString("                        {ok, {NextSt, Rep}} ->\n")
		b.WriteString("                            StepJson = iolist_to_binary([<<\"{\\\"accepted\\\":true,\\\"reply_kind\\\":\\\"terminal\\\",\\\"has_reply\\\":true,\\\"state\\\":\">>, encode_canon(NextSt, StateSchema), <<\",\\\"reply\\\":\">>, encode_canon(Rep, ReplySchema), <<\"}\">>]),\n")
		b.WriteString("                            run_steps(Mod, NextSt, Rest, Idx + 1, [StepJson | AccRev], StateSchema, ReplySchema, ErrSchema);\n")
		b.WriteString("                        {err, SErr} ->\n")
		b.WriteString("                            StepJson = iolist_to_binary([<<\"{\\\"accepted\\\":true,\\\"reply_kind\\\":\\\"failed\\\",\\\"has_reply\\\":true,\\\"state\\\":\">>, encode_canon(CurSt, StateSchema), <<\",\\\"reply\\\":\">>, encode_canon(SErr, ErrSchema), <<\"}\">>]),\n")
		b.WriteString("                            run_steps(Mod, CurSt, Rest, Idx + 1, [StepJson | AccRev], StateSchema, ReplySchema, ErrSchema)\n")
		b.WriteString("                    end\n")
	case stepResult:
		b.WriteString("                    case RawOut of\n")
		b.WriteString("                        {ok, NextSt} ->\n")
		b.WriteString("                            StepJson = iolist_to_binary([<<\"{\\\"accepted\\\":true,\\\"reply_kind\\\":\\\"provisional\\\",\\\"has_reply\\\":false,\\\"state\\\":\">>, encode_canon(NextSt, StateSchema), <<\"}\">>]),\n")
		b.WriteString("                            run_steps(Mod, NextSt, Rest, Idx + 1, [StepJson | AccRev], StateSchema, ReplySchema, ErrSchema);\n")
		b.WriteString("                        {err, SErr} ->\n")
		b.WriteString("                            StepJson = iolist_to_binary([<<\"{\\\"accepted\\\":true,\\\"reply_kind\\\":\\\"failed\\\",\\\"has_reply\\\":true,\\\"state\\\":\">>, encode_canon(CurSt, StateSchema), <<\",\\\"reply\\\":\">>, encode_canon(SErr, ErrSchema), <<\"}\">>]),\n")
		b.WriteString("                            run_steps(Mod, CurSt, Rest, Idx + 1, [StepJson | AccRev], StateSchema, ReplySchema, ErrSchema)\n")
		b.WriteString("                    end\n")
	case stepPair:
		b.WriteString("                    {NextSt, Rep} = RawOut,\n")
		b.WriteString("                    StepJson = iolist_to_binary([<<\"{\\\"accepted\\\":true,\\\"reply_kind\\\":\\\"terminal\\\",\\\"has_reply\\\":true,\\\"state\\\":\">>, encode_canon(NextSt, StateSchema), <<\",\\\"reply\\\":\">>, encode_canon(Rep, ReplySchema), <<\"}\">>]),\n")
		b.WriteString("                    run_steps(Mod, NextSt, Rest, Idx + 1, [StepJson | AccRev], StateSchema, ReplySchema, ErrSchema)\n")
	default:
		b.WriteString("                    NextSt = RawOut,\n")
		b.WriteString("                    StepJson = iolist_to_binary([<<\"{\\\"accepted\\\":true,\\\"reply_kind\\\":\\\"provisional\\\",\\\"has_reply\\\":false,\\\"state\\\":\">>, encode_canon(NextSt, StateSchema), <<\"}\">>]),\n")
		b.WriteString("                    run_steps(Mod, NextSt, Rest, Idx + 1, [StepJson | AccRev], StateSchema, ReplySchema, ErrSchema)\n")
	}
	b.WriteString("            catch\n")
	b.WriteString("                SClass:SReason ->\n")
	b.WriteString("                    SMsg2 = iolist_to_binary(io_lib:format(\"~p:~p\", [SClass, SReason])),\n")
	b.WriteString("                    case classify_fari_trap(SClass, SReason) of\n")
	b.WriteString("                        {trap, SCode} -> io:format(\"{\\\"ok\\\":false,\\\"trap\\\":true,\\\"code\\\":\\\"~s\\\",\\\"step\\\":~p,\\\"err\\\":\\\"~s\\\"}\\n\", [SCode, Idx, escape_json(SMsg2)]);\n")
	b.WriteString("                        infra -> io:format(\"{\\\"ok\\\":false,\\\"infra\\\":true,\\\"step\\\":~p,\\\"err\\\":\\\"~s\\\"}\\n\", [Idx, escape_json(SMsg2)])\n")
	b.WriteString("                    end,\n")
	b.WriteString("                    halt(0)\n")
	b.WriteString("            end\n")
	b.WriteString("    end.\n\n")
	b.WriteString(erlTrapClassifier)
	b.WriteByte('\n')
	b.WriteString(erlCanonHelper)
	return b.String(), nil
}

func compareStateMachineSteps(
	prog *ir.Program,
	tg TargetKind,
	sm *ir.StateMachineSpec,
	stepErrType *ir.Type,
	gotSteps []smStepOutcome,
	gotFinal any,
	cpDig string,
	recorded []eval.AdmittedEvent,
	evalTrace *eval.ReplayTrace,
) stateMachineTargetResult {
	stateType := sm.StateType
	replyType := sm.ReplyType
	digests := make([]string, len(gotSteps))
	for i, st := range gotSteps {
		digests[i] = CanonicalDigest(st.State)
	}
	finalBytes, _ := json.Marshal(gotFinal)
	finalDig := CanonicalDigest(gotFinal)

	out := TargetOutcome{
		Target:            tg,
		Status:            OutcomeOK,
		Passed:            true,
		ValueJSON:         string(finalBytes),
		CanonicalDigest:   finalDig,
		CheckpointDigest:  cpDig,
		TransitionDigests: digests,
		ExitCode:          0,
	}

	if evalTrace != nil {
		for i, entry := range evalTrace.Entries {
			if i >= len(gotSteps) {
				msg := fmt.Sprintf("%s state-machine missing step %d", tg, i)
				out.Passed = false
				out.Error = msg
				return stateMachineTargetResult{
					Outcome:            out,
					Matched:            false,
					FirstDivergentStep: i,
					FirstDivergentSeq:  entry.Event.Seq,
					DivergentField:     "state_digest",
					WantSummary:        fmt.Sprintf("step %d present", i),
					GotSummary:         "missing",
					Reason:             msg,
				}
			}
			gotStep := gotSteps[i]
			wantCanon := CanonicalJSONFromEval(prog, stateType, entry.Transition.NextState)
			wantDig := CanonicalDigest(wantCanon)
			if digests[i] != wantDig {
				wantJSON, _ := json.Marshal(wantCanon)
				gotJSON, _ := json.Marshal(gotStep.State)
				msg := fmt.Sprintf("%s state-machine diverged at step %d (seq=%d): want %s got %s",
					tg, i, entry.Event.Seq, string(wantJSON), string(gotJSON))
				out.Passed = false
				out.Error = msg
				return stateMachineTargetResult{
					Outcome:            out,
					Matched:            false,
					FirstDivergentStep: i,
					FirstDivergentSeq:  entry.Event.Seq,
					DivergentField:     "state_digest",
					WantSummary:        string(wantJSON),
					GotSummary:         string(gotJSON),
					Reason:             msg,
				}
			}
			if gotStep.Accepted != entry.Transition.Accepted {
				msg := fmt.Sprintf("%s state-machine accepted mismatch at step %d (seq=%d): want %v got %v",
					tg, i, entry.Event.Seq, entry.Transition.Accepted, gotStep.Accepted)
				out.Passed = false
				out.Error = msg
				return stateMachineTargetResult{
					Outcome:            out,
					Matched:            false,
					FirstDivergentStep: i,
					FirstDivergentSeq:  entry.Event.Seq,
					DivergentField:     "accepted",
					WantSummary:        strconv.FormatBool(entry.Transition.Accepted),
					GotSummary:         strconv.FormatBool(gotStep.Accepted),
					Reason:             msg,
				}
			}
			wantReplyKind := string(entry.Transition.Reply.Kind)
			if gotStep.ReplyKind != wantReplyKind {
				msg := fmt.Sprintf("%s state-machine reply_kind mismatch at step %d (seq=%d): want %q got %q",
					tg, i, entry.Event.Seq, wantReplyKind, gotStep.ReplyKind)
				out.Passed = false
				out.Error = msg
				return stateMachineTargetResult{
					Outcome:            out,
					Matched:            false,
					FirstDivergentStep: i,
					FirstDivergentSeq:  entry.Event.Seq,
					DivergentField:     "reply_kind",
					WantSummary:        wantReplyKind,
					GotSummary:         gotStep.ReplyKind,
					Reason:             msg,
				}
			}
			switch entry.Transition.Reply.Kind {
			case eval.ReplyTerminal:
				wantRepCanon := CanonicalJSONFromEval(prog, replyType, entry.Transition.Reply.Value)
				wantRepDig := CanonicalDigest(wantRepCanon)
				gotRepDig := ""
				if gotStep.HasReply {
					gotRepDig = CanonicalDigest(gotStep.Reply)
				}
				if !gotStep.HasReply || gotRepDig != wantRepDig {
					wantRepJSON, _ := json.Marshal(wantRepCanon)
					gotRepJSON := []byte("<missing>")
					if gotStep.HasReply {
						gotRepJSON, _ = json.Marshal(gotStep.Reply)
					}
					msg := fmt.Sprintf("%s state-machine reply mismatch at step %d (seq=%d): want %s got %s",
						tg, i, entry.Event.Seq, string(wantRepJSON), string(gotRepJSON))
					out.Passed = false
					out.Error = msg
					return stateMachineTargetResult{
						Outcome:            out,
						Matched:            false,
						FirstDivergentStep: i,
						FirstDivergentSeq:  entry.Event.Seq,
						DivergentField:     "reply_value",
						WantSummary:        string(wantRepJSON),
						GotSummary:         string(gotRepJSON),
						Reason:             msg,
					}
				}
			case eval.ReplyFailed:
				if gotStep.HasReply {
					wantErrCanon := CanonicalJSONFromEval(prog, stepErrType, entry.Transition.Reply.Value)
					if CanonicalDigest(gotStep.Reply) != CanonicalDigest(wantErrCanon) {
						wantErrJSON, _ := json.Marshal(wantErrCanon)
						gotErrJSON, _ := json.Marshal(gotStep.Reply)
						msg := fmt.Sprintf("%s state-machine failed reply mismatch at step %d (seq=%d): want %s got %s",
							tg, i, entry.Event.Seq, string(wantErrJSON), string(gotErrJSON))
						out.Passed = false
						out.Error = msg
						return stateMachineTargetResult{
							Outcome:            out,
							Matched:            false,
							FirstDivergentStep: i,
							FirstDivergentSeq:  entry.Event.Seq,
							DivergentField:     "reply_value",
							WantSummary:        string(wantErrJSON),
							GotSummary:         string(gotErrJSON),
							Reason:             msg,
						}
					}
				} else if entry.Transition.Reply.Value.Kind == eval.ValString && gotStep.FailureReason != entry.Transition.Reply.Value.StrVal {
					msg := fmt.Sprintf("%s state-machine failure reason mismatch at step %d (seq=%d): want %q got %q",
						tg, i, entry.Event.Seq, entry.Transition.Reply.Value.StrVal, gotStep.FailureReason)
					out.Passed = false
					out.Error = msg
					return stateMachineTargetResult{
						Outcome:            out,
						Matched:            false,
						FirstDivergentStep: i,
						FirstDivergentSeq:  entry.Event.Seq,
						DivergentField:     "reply_value",
						WantSummary:        entry.Transition.Reply.Value.StrVal,
						GotSummary:         gotStep.FailureReason,
						Reason:             msg,
					}
				}
			}
		}
		wantFinalCanon := CanonicalJSONFromEval(prog, stateType, evalTrace.FinalCheckpoint.State)
		wantFinalDig := CanonicalDigest(wantFinalCanon)
		if finalDig != wantFinalDig {
			wantJSON, _ := json.Marshal(wantFinalCanon)
			msg := fmt.Sprintf("%s state-machine final state diverged: want %s got %s", tg, string(wantJSON), string(finalBytes))
			out.Passed = false
			out.Error = msg
			stepIdx := len(recorded)
			var seq uint64
			if len(recorded) > 0 {
				stepIdx = len(recorded) - 1
				seq = recorded[stepIdx].Seq
			}
			return stateMachineTargetResult{
				Outcome:            out,
				Matched:            false,
				FirstDivergentStep: stepIdx,
				FirstDivergentSeq:  seq,
				DivergentField:     "final_state",
				WantSummary:        string(wantJSON),
				GotSummary:         string(finalBytes),
				Reason:             msg,
			}
		}
	}

	return stateMachineTargetResult{
		Outcome:            out,
		Matched:            true,
		FirstDivergentStep: -1,
	}
}
