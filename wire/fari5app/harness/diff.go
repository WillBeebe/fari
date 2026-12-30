package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// DifferentialResult captures cross-target execution outcomes and divergence diagnostics.
type DifferentialResult struct {
	Matched   bool            `json:"matched"`
	FnName    string          `json:"fn_name"`
	Outcomes  []TargetOutcome `json:"outcomes"`
	EvalValue eval.Value      `json:"eval_value"`
	Reason    string          `json:"reason,omitempty"`
	Repro     *PortableRepro  `json:"repro,omitempty"`
}

// BatchCallCase pairs one deterministic function invocation for multi-case differential runs.
type BatchCallCase struct {
	Name    string       `json:"name"`
	FnName  string       `json:"fn_name"`
	Args    []eval.Value `json:"args"`
	ClockMS int64        `json:"clock_ms,omitempty"`
	Span    ir.Span      `json:"span,omitempty"`
}

// BatchCaseResult records the cross-target differential outcome for one BatchCallCase.
type BatchCaseResult struct {
	Case      BatchCallCase   `json:"case"`
	Matched   bool            `json:"matched"`
	Outcomes  []TargetOutcome `json:"outcomes"`
	EvalValue eval.Value      `json:"eval_value"`
	Reason    string          `json:"reason,omitempty"`
}

// RunDifferentialCall executes fnName(args...) on TargetEval plus every requested target
// (TargetGo, TargetPython, TargetJS, TargetOTP, TargetWasm) strictly offline, comparing canonicalized
// results (or genuine Fari runtime trap parity) and emitting a PortableRepro with exact
// Span on any divergence, unsupported target, or infrastructure/compile error.
func RunDifferentialCall(prog *ir.Program, fnName string, args []eval.Value, opts *RunOptions) (*DifferentialResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return nil, err
	}
	fn := prog.LookupFunc(fnName)
	if fn == nil {
		return nil, fmt.Errorf("function %q not found", fnName)
	}

	targets := AllSupportedTargets()
	if opts != nil && len(opts.Targets) > 0 {
		targets = NormalizeTargets(opts.Targets)
	}

	timeout := optTimeoutOrDefault(opts)
	wantOutcome, evalVal := evalCallOutcome(prog, vr, fn, args, opts)

	outcomes := []TargetOutcome{wantOutcome}
	var mismatches []string
	if wantOutcome.Status == OutcomeInfraError {
		mismatches = append(mismatches, fmt.Sprintf("eval infrastructure error: %s", wantOutcome.Error))
	}

	for _, tg := range targets {
		if tg == TargetEval {
			continue
		}
		var out TargetOutcome
		switch tg {
		case TargetGo:
			out = runGoSingleCall(prog, fn, args, optCaps(opts), timeout)
		case TargetPython:
			out = runPythonSingleCall(prog, fn, args, optPyBin(opts), timeout)
		case TargetJS:
			out = runJSSingleCall(prog, fn, args, optJSBin(opts), timeout)
		case TargetOTP:
			out = runOTPSingleCall(prog, fn, args, optCaps(opts), optErlBin(opts), optErlcBin(opts), timeout)
		case TargetWasm:
			out = runWasmBatch(prog, []BatchCallCase{{Name: fnName, FnName: fnName, Args: args}}, optJSBin(opts), timeout)[0]
		default:
			out = unsupportedTargetOutcome(tg, fmt.Sprintf("unsupported target %q (supported: eval, go, python, js, otp, wasm)", tg))
		}
		outcomes = append(outcomes, out)
		if mm := compareOutcomes(wantOutcome, out); mm != "" {
			mismatches = append(mismatches, mm)
		}
	}

	res := &DifferentialResult{
		Matched:   len(mismatches) == 0,
		FnName:    fnName,
		Outcomes:  outcomes,
		EvalValue: evalVal,
	}
	if !res.Matched {
		res.Reason = strings.Join(mismatches, "; ")
		inputs := make([]NamedInput, len(args))
		for i, a := range args {
			nm := fmt.Sprintf("arg%d", i)
			if i < len(fn.Params) {
				nm = fn.Params[i].Name
			}
			inputs[i] = NamedInput{Name: nm, Value: a.Clone()}
		}
		divField := "differential_output"
		gotSummary := ""
		for _, o := range outcomes[1:] {
			if mm := compareOutcomes(wantOutcome, o); mm != "" {
				gotSummary = formatOutcomeSummary(o)
				switch o.Status {
				case OutcomeUnsupported:
					divField = "target_unsupported"
				case OutcomeInfraError:
					divField = "target_infra_error"
				}
				break
			}
		}
		res.Repro = &PortableRepro{
			Schema:             ReproSchemaVersion,
			Kind:               "differential",
			Module:             prog.Module,
			Name:               fnName,
			EntryFn:            fnName,
			Seed:               optSeed(opts),
			SourceDigest:       vr.SourceDigest,
			InterfaceDigest:    vr.InterfaceDigest,
			PlanDigest:         vr.PlanDigest,
			Inputs:             inputs,
			FirstDivergentStep: 0,
			FirstDivergentSeq:  1,
			DivergentField:     divField,
			WantSummary:        formatOutcomeSummary(wantOutcome),
			GotSummary:         gotSummary,
			Span:               fn.Span,
			TargetOutcomes:     outcomes,
			OriginalLen:        len(inputs),
			MinimizedLen:       len(inputs),
			Reason:             res.Reason,
		}
	}
	return res, nil
}

// RunDifferentialBatch compiles each requested target once for prog and executes all cases
// in deterministic order, comparing every case against the reference evaluator.
func RunDifferentialBatch(prog *ir.Program, cases []BatchCallCase, opts *RunOptions) ([]BatchCaseResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return nil, err
	}

	targets := AllSupportedTargets()
	if opts != nil && len(opts.Targets) > 0 {
		targets = NormalizeTargets(opts.Targets)
	}
	timeout := optTimeoutOrDefault(opts)

	evalOutcomes := make([]TargetOutcome, len(cases))
	evalVals := make([]eval.Value, len(cases))
	for i, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		if fn == nil {
			return nil, fmt.Errorf("case %d (%s): function %q not found", i, tc.Name, tc.FnName)
		}
		caseOpts := opts
		if tc.ClockMS != 0 {
			caseOpts = withClockMS(opts, tc.ClockMS)
		}
		evalOutcomes[i], evalVals[i] = evalCallOutcome(prog, vr, fn, tc.Args, caseOpts)
	}

	nonEval := make([]TargetKind, 0, len(targets))
	for _, tg := range targets {
		if tg != TargetEval {
			nonEval = append(nonEval, tg)
		}
	}

	perTarget := make(map[TargetKind][]TargetOutcome, len(nonEval))
	for _, tg := range nonEval {
		switch tg {
		case TargetGo:
			perTarget[tg] = runGoBatch(prog, cases, optCaps(opts), timeout)
		case TargetPython:
			perTarget[tg] = runPythonBatch(prog, cases, optPyBin(opts), timeout)
		case TargetJS:
			perTarget[tg] = runJSBatch(prog, cases, optJSBin(opts), timeout)
		case TargetOTP:
			perTarget[tg] = runOTPBatch(prog, cases, optCaps(opts), optErlBin(opts), optErlcBin(opts), timeout)
		case TargetWasm:
			perTarget[tg] = runWasmBatch(prog, cases, optJSBin(opts), timeout)
		default:
			u := unsupportedTargetOutcome(tg, fmt.Sprintf("unsupported target %q (supported: eval, go, python, js, otp, wasm)", tg))
			perTarget[tg] = repeatOutcome(u, len(cases))
		}
	}

	results := make([]BatchCaseResult, len(cases))
	for i, tc := range cases {
		want := evalOutcomes[i]
		outcomes := make([]TargetOutcome, 0, 1+len(nonEval))
		outcomes = append(outcomes, want)
		var mismatches []string
		if want.Status == OutcomeInfraError {
			mismatches = append(mismatches, fmt.Sprintf("eval infrastructure error: %s", want.Error))
		}
		for _, tg := range nonEval {
			outs := perTarget[tg]
			var got TargetOutcome
			if i < len(outs) {
				got = outs[i]
			} else {
				got = infraErrorOutcome(tg, 1, fmt.Sprintf("missing batch outcome for case %d (%s)", i, tc.Name))
			}
			outcomes = append(outcomes, got)
			if mm := compareOutcomes(want, got); mm != "" {
				mismatches = append(mismatches, mm)
			}
		}
		results[i] = BatchCaseResult{
			Case:      tc,
			Matched:   len(mismatches) == 0,
			Outcomes:  outcomes,
			EvalValue: evalVals[i],
			Reason:    strings.Join(mismatches, "; "),
		}
	}
	return results, nil
}

func evalCallOutcome(prog *ir.Program, vr *ir.VerifyResult, fn *ir.FuncDecl, args []eval.Value, opts *RunOptions) (TargetOutcome, eval.Value) {
	evalRes, evalErr := eval.EvalFunc(prog, fn.Name, args, &eval.EvalOptions{
		Limits:       optLimits(opts),
		ClockMS:      optClockMS(opts),
		Capabilities: optCaps(opts),
		Verified:     vr,
	})
	if evalErr != nil {
		status := OutcomeInfraError
		trapCode := evaluatorTrapCode(evalErr)
		if trapCode != "" {
			status = OutcomeTrap
		}
		return TargetOutcome{
			Target:   TargetEval,
			Status:   status,
			TrapCode: trapCode,
			Passed:   false,
			ExitCode: 1,
			Error:    evalErr.Error(),
		}, eval.Value{}
	}
	canon := CanonicalJSONFromEval(prog, fn.Return, evalRes.Value)
	rawCanon, _ := json.Marshal(canon)
	return TargetOutcome{
		Target:          TargetEval,
		Status:          OutcomeOK,
		Passed:          true,
		ValueJSON:       string(rawCanon),
		CanonicalDigest: CanonicalDigest(canon),
		TraceDigest:     vr.PlanDigest,
		ExitCode:        0,
	}, evalRes.Value
}

func compareOutcomes(want, got TargetOutcome) string {
	wantSt := effectiveOutcomeStatus(want)
	gotSt := effectiveOutcomeStatus(got)
	wantCode := canonicalTrapCode(want.TrapCode, want.Error)
	gotCode := canonicalTrapCode(got.TrapCode, got.Error)
	verdict := w5CompareOutcomesVerdict(
		wantSt, gotSt,
		wantCode == "", gotCode == "", wantCode == gotCode,
		want.CanonicalDigest == got.CanonicalDigest,
	)
	switch verdict {
	case "got_unsupported":
		return fmt.Sprintf("%s unsupported: %s", got.Target, got.Error)
	case "got_infra":
		return fmt.Sprintf("%s infrastructure/compile error: %s", got.Target, got.Error)
	case "want_infra":
		return fmt.Sprintf("eval infrastructure error: %s", want.Error)
	case "status_mismatch":
		return fmt.Sprintf("%s trap/status mismatch: eval=%s (%s) target=%s (%s)",
			got.Target, wantSt, want.Error, gotSt, got.Error)
	case "trap_mismatch":
		return fmt.Sprintf("%s trap code mismatch: eval=%s (%s) target=%s (%s)",
			got.Target, wantCode, want.Error, gotCode, got.Error)
	case "value_mismatch":
		return fmt.Sprintf("%s value mismatch: want %s got %s",
			got.Target, want.ValueJSON, got.ValueJSON)
	default:
		return ""
	}
}

func effectiveOutcomeStatus(o TargetOutcome) OutcomeStatus {
	return w5EffectiveOutcomeStatus(o)
}

func formatOutcomeSummary(o TargetOutcome) string {
	st := effectiveOutcomeStatus(o)
	if st == OutcomeOK {
		return fmt.Sprintf("%s:%s %s", o.Target, st, o.ValueJSON)
	}
	return fmt.Sprintf("%s:%s (%s)", o.Target, st, o.Error)
}

func unsupportedTargetOutcome(tg TargetKind, msg string) TargetOutcome {
	return TargetOutcome{
		Target:   tg,
		Status:   OutcomeUnsupported,
		Passed:   false,
		ExitCode: 2,
		Error:    msg,
	}
}

func infraErrorOutcome(tg TargetKind, exitCode int, msg string) TargetOutcome {
	exitCode = w5InfraExitCode(exitCode)
	return TargetOutcome{
		Target:   tg,
		Status:   OutcomeInfraError,
		Passed:   false,
		ExitCode: exitCode,
		Error:    msg,
	}
}

func trapOutcome(tg TargetKind, code, msg string) TargetOutcome {
	return TargetOutcome{
		Target:   tg,
		Status:   OutcomeTrap,
		TrapCode: canonicalTrapCode(code, msg),
		Passed:   false,
		ExitCode: 1,
		Error:    msg,
	}
}

func repeatOutcome(o TargetOutcome, n int) []TargetOutcome {
	out := make([]TargetOutcome, n)
	for i := range out {
		out[i] = o
	}
	return out
}

func checkTargetAdmission(emitProg *ir.Program, tg TargetKind) (TargetOutcome, bool) {
	var ct caps.TargetKind
	switch tg {
	case TargetGo:
		ct = capsTargetForProgram(emitProg)
	case TargetPython:
		ct = caps.TargetPython
	case TargetJS:
		ct = caps.TargetJSESM
	case TargetOTP:
		ct = caps.TargetErlangOTP
	default:
		return unsupportedTargetOutcome(tg, fmt.Sprintf("unsupported target %q (supported: eval, go, python, js, otp)", tg)), false
	}
	rep, diags := caps.Default().Admit(emitProg, ct)
	if diags.HasErrors() || rep == nil || !rep.Admitted {
		return unsupportedTargetOutcome(tg, fmt.Sprintf("%s target rejected program: %s", tg, diags.Error())), false
	}
	return TargetOutcome{}, true
}

func classifyEmitError(tg TargetKind, err error) TargetOutcome {
	if err == nil {
		return TargetOutcome{}
	}
	var goErr *emitgo.EmitError
	if errors.As(err, &goErr) {
		for _, d := range goErr.Diagnostics {
			if d != nil && d.Code == ir.ErrTarget {
				return unsupportedTargetOutcome(tg, err.Error())
			}
		}
	}
	var diagList ir.DiagList
	if errors.As(err, &diagList) {
		for _, d := range diagList {
			if d != nil && d.Code == ir.ErrTarget {
				return unsupportedTargetOutcome(tg, err.Error())
			}
		}
	}
	if strings.Contains(err.Error(), string(ir.ErrTarget)) {
		return unsupportedTargetOutcome(tg, err.Error())
	}
	return infraErrorOutcome(tg, 1, err.Error())
}

// --- Go single & batch execution ---

func runGoSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, granted map[string]bool, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetGo); !ok {
		return out
	}
	goTarget := capsTargetForProgram(emitProg)
	pkg := safeModuleName(emitProg.Module)
	gOut, err := emitgo.Emit(emitProg, emitgo.Options{Package: pkg, Target: goTarget})
	if err != nil {
		return classifyEmitError(TargetGo, err)
	}
	return executeGoBatch(emitProg, gOut.Code, pkg, oneCall(fn, args), granted, timeout)[0]
}

func runGoBatch(prog *ir.Program, cases []BatchCallCase, granted map[string]bool, timeout time.Duration) []TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetGo); !ok {
		return repeatOutcome(out, len(cases))
	}
	goTarget := capsTargetForProgram(emitProg)
	pkg := safeModuleName(emitProg.Module)
	gOut, err := emitgo.Emit(emitProg, emitgo.Options{Package: pkg, Target: goTarget})
	if err != nil {
		return repeatOutcome(classifyEmitError(TargetGo, err), len(cases))
	}
	return executeGoBatch(emitProg, gOut.Code, pkg, cases, granted, timeout)
}

// ExecuteGoCall compiles generated Go package source `goCode` in an isolated temp module,
// calls fn(args...), and returns a canonical TargetOutcome. Exported so offline mutation
// tests can pass mutated Go source directly into the differential harness.
func ExecuteGoCall(prog *ir.Program, goCode []byte, pkg string, fn *ir.FuncDecl, args []eval.Value, timeout time.Duration) TargetOutcome {
	outs := ExecuteGoBatch(prog, goCode, pkg, oneCall(fn, args), timeout)
	if len(outs) == 0 {
		return infraErrorOutcome(TargetGo, 1, "no Go batch outcome returned")
	}
	return outs[0]
}

// ExecuteGoBatch compiles generated Go package source `goCode` once in an isolated temp module
// and executes all cases in deterministic order.
func ExecuteGoBatch(prog *ir.Program, goCode []byte, pkg string, cases []BatchCallCase, timeout time.Duration) []TargetOutcome {
	return executeGoBatch(prog, goCode, pkg, cases, nil, timeout)
}

func oneCall(fn *ir.FuncDecl, args []eval.Value) []BatchCallCase {
	return []BatchCallCase{{Name: fn.Name, FnName: fn.Name, Args: args, Span: fn.Span}}
}

// executeGoBatch runs functions that reach a host with one that grants exactly the
// granted capabilities and, like an evaluator without a stub, performs nothing.
func executeGoBatch(prog *ir.Program, goCode []byte, pkg string, cases []BatchCallCase, granted map[string]bool, timeout time.Duration) []TargetOutcome {
	if len(cases) == 0 {
		return nil
	}
	goPath, err := findTool("", "go")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetGo, 127, err.Error()), len(cases))
	}
	dir, err := os.MkdirTemp("", "fari-harness-go-*")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetGo, 1, err.Error()), len(cases))
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(fmt.Sprintf("module example.com/%s\n\ngo 1.24\n", pkg)), 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetGo, 1, err.Error()), len(cases))
	}
	pkgDir := filepath.Join(dir, pkg)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetGo, 1, err.Error()), len(cases))
	}
	if err := os.WriteFile(filepath.Join(pkgDir, pkg+".go"), goCode, 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetGo, 1, err.Error()), len(cases))
	}

	var drv strings.Builder
	hosted := func(name string) bool {
		return len(granted) > 0 && bytes.Contains(goCode, []byte("\nfunc "+name+"WithHost(host F5EffectHost"))
	}
	needsHost := slices.ContainsFunc(cases, func(tc BatchCallCase) bool { return hosted(emitgo.ExportedIdent(tc.FnName)) })
	hostImport := ""
	if needsHost {
		hostImport = "\t\"context\"\n"
	}
	fmt.Fprintf(&drv, "package %s\n\nimport (\n%s\t\"encoding/json\"\n\t\"fmt\"\n\t\"math\"\n\t\"reflect\"\n\t\"strings\"\n\t\"testing\"\n)\n\n", pkg, hostImport)
	drv.WriteString(goSafeJSONHelper)
	if needsHost {
		fmt.Fprintf(&drv, goGrantingHost, granted)
	}
	drv.WriteString("\nfunc TestDiffBatch(t *testing.T) {\n")
	for idx, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		if fn == nil {
			return repeatOutcome(infraErrorOutcome(TargetGo, 1, fmt.Sprintf("function %q not found", tc.FnName)), len(cases))
		}
		argExprs := make([]string, len(tc.Args))
		for i, a := range tc.Args {
			var pt *ir.Type
			if i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			enc, encErr := encodeGoLiteral(prog, pt, a)
			if encErr != nil {
				if isUnsupportedEncodingErr(encErr) {
					return repeatOutcome(unsupportedTargetOutcome(TargetGo, encErr.Error()), len(cases))
				}
				return repeatOutcome(infraErrorOutcome(TargetGo, 1, encErr.Error()), len(cases))
			}
			argExprs[i] = enc
		}
		fmt.Fprintf(&drv, "\tfunc() {\n")
		if fn.Export {
			callName := "Try" + emitgo.ExportedIdent(fn.Name)
			if name := emitgo.ExportedIdent(fn.Name); hosted(name) {
				callName = name + "WithHost"
				argExprs = slices.Insert(argExprs, 0, "F5EffectHost(f5HarnessHost{})")
			}
			fmt.Fprintf(&drv, "\t\tv, err := %s(%s)\n", callName, strings.Join(argExprs, ", "))
		} else {
			retGo := goTypeExpr(prog, fn.Return)
			callName := "fn_" + toSafeFrag(fn.Name)
			fmt.Fprintf(&drv, "\t\tv, err := func() (ret %s, err error) {\n", retGo)
			drv.WriteString("\t\t\tdefer func() {\n\t\t\t\tif r := recover(); r != nil {\n\t\t\t\t\tif te, ok := r.(F5TrapError); ok { err = te; return }\n\t\t\t\t\tpanic(r)\n\t\t\t\t}\n\t\t\t}()\n")
			fmt.Fprintf(&drv, "\t\t\treturn %s(%s), nil\n\t\t}()\n", callName, strings.Join(argExprs, ", "))
		}
		fmt.Fprintf(&drv, "\t\tif err != nil {\n\t\t\tif te, ok := err.(F5TrapError); ok {\n\t\t\t\tfmt.Printf(\"FARI_DIFF_CASE:%d:TRAP:%%s:%%s\\n\", te.Code, te.Message)\n\t\t\t} else {\n\t\t\t\tfmt.Printf(\"FARI_DIFF_CASE:%d:INFRA:%%s\\n\", err.Error())\n\t\t\t}\n\t\t\treturn\n\t\t}\n", idx, idx)
		drv.WriteString("\t\traw, mErr := f5HarnessSafeMarshal(v)\n\t\tif mErr != nil {\n\t\t\tt.Fatalf(\"marshal failed: %v\", mErr)\n\t\t}\n")
		fmt.Fprintf(&drv, "\t\tfmt.Printf(\"FARI_DIFF_CASE:%d:OK:%%s\\n\", string(raw))\n", idx)
		drv.WriteString("\t}()\n")
	}
	drv.WriteString("}\n")

	if err := os.WriteFile(filepath.Join(pkgDir, pkg+"_diff_test.go"), []byte(drv.String()), 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetGo, 1, err.Error()), len(cases))
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, goPath, "test", "-count=1", "-v", "./"+pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	rawOut, runErr := cmd.CombinedOutput()
	outStr := string(rawOut)
	if runErr != nil {
		return repeatOutcome(infraErrorOutcome(TargetGo, 1, fmt.Sprintf("go test failed: %v\n%s", runErr, outStr)), len(cases))
	}

	results := make([]TargetOutcome, len(cases))
	seen := make([]bool, len(cases))
	for _, line := range strings.Split(outStr, "\n") {
		tr := strings.TrimSpace(line)
		if !strings.HasPrefix(tr, "FARI_DIFF_CASE:") {
			continue
		}
		rest := strings.TrimPrefix(tr, "FARI_DIFF_CASE:")
		c1 := strings.IndexByte(rest, ':')
		if c1 <= 0 {
			continue
		}
		idx, iErr := strconv.Atoi(rest[:c1])
		if iErr != nil || idx < 0 || idx >= len(cases) {
			continue
		}
		tail := rest[c1+1:]
		if strings.HasPrefix(tail, "TRAP:") {
			trapBody := strings.TrimPrefix(tail, "TRAP:")
			code, msg := "", trapBody
			if sep := strings.IndexByte(trapBody, ':'); sep >= 0 {
				code = strings.TrimSpace(trapBody[:sep])
				msg = strings.TrimSpace(trapBody[sep+1:])
			}
			fullMsg := trapBody
			if code != "" && msg != "" {
				fullMsg = code + ": " + msg
			}
			results[idx] = trapOutcome(TargetGo, canonicalTrapCode(code, msg), fullMsg)
			seen[idx] = true
		} else if strings.HasPrefix(tail, "INFRA:") {
			results[idx] = infraErrorOutcome(TargetGo, 1, strings.TrimPrefix(tail, "INFRA:"))
			seen[idx] = true
		} else if strings.HasPrefix(tail, "OK:") {
			rawJSON := strings.TrimPrefix(tail, "OK:")
			fn := prog.LookupFunc(cases[idx].FnName)
			canon, normErr := normalizeGoOutputJSON(prog, fn.Return, []byte(rawJSON))
			if normErr != nil {
				results[idx] = infraErrorOutcome(TargetGo, 1, normErr.Error())
			} else {
				canonBytes, _ := json.Marshal(canon)
				results[idx] = TargetOutcome{
					Target:          TargetGo,
					Status:          OutcomeOK,
					Passed:          true,
					ValueJSON:       string(canonBytes),
					CanonicalDigest: CanonicalDigest(canon),
					ExitCode:        0,
				}
			}
			seen[idx] = true
		}
	}
	for i := range results {
		if !seen[i] {
			results[i] = infraErrorOutcome(TargetGo, 1, fmt.Sprintf("missing FARI_DIFF_CASE:%d marker:\n%s", i, outStr))
		}
	}
	return results
}

// --- Python single & batch execution ---

func runPythonSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, pyBin string, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetPython); !ok {
		return out
	}
	pOut, err := emitpy.EmitDefault(emitProg)
	if err != nil {
		return classifyEmitError(TargetPython, err)
	}
	return ExecutePythonCall(emitProg, pOut.Py, fn, args, pyBin, timeout)
}

func runPythonBatch(prog *ir.Program, cases []BatchCallCase, pyBin string, timeout time.Duration) []TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetPython); !ok {
		return repeatOutcome(out, len(cases))
	}
	pOut, err := emitpy.EmitDefault(emitProg)
	if err != nil {
		return repeatOutcome(classifyEmitError(TargetPython, err), len(cases))
	}
	return ExecutePythonBatch(emitProg, pOut.Py, cases, pyBin, timeout)
}

// ExecutePythonCall executes generated Python module bytes `pyCode` via `python3`, calling fn(args...).
func ExecutePythonCall(prog *ir.Program, pyCode []byte, fn *ir.FuncDecl, args []eval.Value, pyBin string, timeout time.Duration) TargetOutcome {
	outs := ExecutePythonBatch(prog, pyCode, []BatchCallCase{{Name: fn.Name, FnName: fn.Name, Args: args, Span: fn.Span}}, pyBin, timeout)
	if len(outs) == 0 {
		return infraErrorOutcome(TargetPython, 1, "no Python batch outcome returned")
	}
	return outs[0]
}

// ExecutePythonBatch executes generated Python module bytes `pyCode` once via `python3`
// across all cases in deterministic order.
func ExecutePythonBatch(prog *ir.Program, pyCode []byte, cases []BatchCallCase, pyBin string, timeout time.Duration) []TargetOutcome {
	if len(cases) == 0 {
		return nil
	}
	binPath, err := findTool(pyBin, "python3")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetPython, 127, err.Error()), len(cases))
	}
	dir, err := os.MkdirTemp("", "fari-harness-py-*")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetPython, 1, err.Error()), len(cases))
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "fari_mod.py"), pyCode, 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetPython, 1, err.Error()), len(cases))
	}
	driver, encErr := buildBatchPyCallScript(prog, cases)
	if encErr != nil {
		if isUnsupportedEncodingErr(encErr) {
			return repeatOutcome(unsupportedTargetOutcome(TargetPython, encErr.Error()), len(cases))
		}
		return repeatOutcome(infraErrorOutcome(TargetPython, 1, encErr.Error()), len(cases))
	}
	drvPath := filepath.Join(dir, "driver.py")
	if err := os.WriteFile(drvPath, []byte(driver), 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetPython, 1, err.Error()), len(cases))
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, drvPath)
	cmd.Dir = dir
	rawOut, runErr := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rawOut))
	if runErr != nil {
		return repeatOutcome(infraErrorOutcome(TargetPython, 1, fmt.Sprintf("python3 error (%v): %s", runErr, outStr)), len(cases))
	}
	return parseBatchCanonOutput(TargetPython, outStr, len(cases))
}

// --- JS (gjs) single & batch execution ---

func runJSSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, gjsBin string, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetJS); !ok {
		return out
	}
	jOut, err := emitjs.EmitDefault(emitProg)
	if err != nil {
		return classifyEmitError(TargetJS, err)
	}
	return ExecuteJSCall(emitProg, jOut.JS, fn, args, gjsBin, timeout)
}

func runJSBatch(prog *ir.Program, cases []BatchCallCase, gjsBin string, timeout time.Duration) []TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetJS); !ok {
		return repeatOutcome(out, len(cases))
	}
	jOut, err := emitjs.EmitDefault(emitProg)
	if err != nil {
		return repeatOutcome(classifyEmitError(TargetJS, err), len(cases))
	}
	return ExecuteJSBatch(emitProg, jOut.JS, cases, gjsBin, timeout)
}

// ExecuteJSCall executes generated ES module bytes `jsCode` via `gjs -m`, calling fn(args...).
func ExecuteJSCall(prog *ir.Program, jsCode []byte, fn *ir.FuncDecl, args []eval.Value, gjsBin string, timeout time.Duration) TargetOutcome {
	outs := ExecuteJSBatch(prog, jsCode, []BatchCallCase{{Name: fn.Name, FnName: fn.Name, Args: args, Span: fn.Span}}, gjsBin, timeout)
	if len(outs) == 0 {
		return infraErrorOutcome(TargetJS, 1, "no JS batch outcome returned")
	}
	return outs[0]
}

// ExecuteJSBatch executes generated ES module bytes `jsCode` once via `gjs -m`
// across all cases in deterministic order.
func ExecuteJSBatch(prog *ir.Program, jsCode []byte, cases []BatchCallCase, gjsBin string, timeout time.Duration) []TargetOutcome {
	if len(cases) == 0 {
		return nil
	}
	binPath, err := findTool(gjsBin, "gjs")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetJS, 127, err.Error()), len(cases))
	}
	dir, err := os.MkdirTemp("", "fari-harness-js-*")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetJS, 1, err.Error()), len(cases))
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "mod.mjs"), jsCode, 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetJS, 1, err.Error()), len(cases))
	}
	driver, encErr := buildBatchJSCallScript(prog, cases)
	if encErr != nil {
		if isUnsupportedEncodingErr(encErr) {
			return repeatOutcome(unsupportedTargetOutcome(TargetJS, encErr.Error()), len(cases))
		}
		return repeatOutcome(infraErrorOutcome(TargetJS, 1, encErr.Error()), len(cases))
	}
	drvPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(drvPath, []byte(driver), 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetJS, 1, err.Error()), len(cases))
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "-m", drvPath)
	cmd.Dir = dir
	rawOut, runErr := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rawOut))
	if runErr != nil {
		return repeatOutcome(infraErrorOutcome(TargetJS, 1, fmt.Sprintf("gjs error (%v): %s", runErr, outStr)), len(cases))
	}
	return parseBatchCanonOutput(TargetJS, outStr, len(cases))
}

// --- OTP (erlc + erl) single & batch execution ---

func runOTPSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, granted map[string]bool, erlBin, erlcBin string, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetOTP); !ok {
		return out
	}
	mod := safeModuleName(emitProg.Module)
	oOut, err := emitotp.Emit(emitProg, emitotp.Options{Module: mod})
	if err != nil {
		return classifyEmitError(TargetOTP, err)
	}
	return executeOTPBatch(emitProg, oOut.Erlang, mod, oneCall(fn, args), granted, erlBin, erlcBin, timeout)[0]
}

func runOTPBatch(prog *ir.Program, cases []BatchCallCase, granted map[string]bool, erlBin, erlcBin string, timeout time.Duration) []TargetOutcome {
	emitProg := stripP7Specs(prog)
	if out, ok := checkTargetAdmission(emitProg, TargetOTP); !ok {
		return repeatOutcome(out, len(cases))
	}
	mod := safeModuleName(emitProg.Module)
	oOut, err := emitotp.Emit(emitProg, emitotp.Options{Module: mod})
	if err != nil {
		return repeatOutcome(classifyEmitError(TargetOTP, err), len(cases))
	}
	return executeOTPBatch(emitProg, oOut.Erlang, mod, cases, granted, erlBin, erlcBin, timeout)
}

// ExecuteOTPCall compiles generated Erlang source `erlCode` with `erlc` and runs fn(args...)
// in an isolated offline BEAM node (`erl -noshell`), emitting canonical JSON for parity checks.
func ExecuteOTPCall(prog *ir.Program, erlCode []byte, mod string, fn *ir.FuncDecl, args []eval.Value, erlBin, erlcBin string, timeout time.Duration) TargetOutcome {
	outs := ExecuteOTPBatch(prog, erlCode, mod, oneCall(fn, args), erlBin, erlcBin, timeout)
	if len(outs) == 0 {
		return infraErrorOutcome(TargetOTP, 1, "no OTP batch outcome returned")
	}
	return outs[0]
}

// ExecuteOTPBatch compiles generated Erlang source `erlCode` once with `erlc` and executes
// all cases in deterministic order inside a single offline BEAM invocation.
func ExecuteOTPBatch(prog *ir.Program, erlCode []byte, mod string, cases []BatchCallCase, erlBin, erlcBin string, timeout time.Duration) []TargetOutcome {
	return executeOTPBatch(prog, erlCode, mod, cases, nil, erlBin, erlcBin, timeout)
}

func executeOTPBatch(prog *ir.Program, erlCode []byte, mod string, cases []BatchCallCase, granted map[string]bool, erlBin, erlcBin string, timeout time.Duration) []TargetOutcome {
	if len(cases) == 0 {
		return nil
	}
	erlcPath, err := findBeamTool(erlcBin, "erlc")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetOTP, 127, err.Error()), len(cases))
	}
	erlPath, err := findBeamTool(erlBin, "erl")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetOTP, 127, err.Error()), len(cases))
	}
	dir, err := os.MkdirTemp("", "fari-harness-otp-*")
	if err != nil {
		return repeatOutcome(infraErrorOutcome(TargetOTP, 1, err.Error()), len(cases))
	}
	defer os.RemoveAll(dir)

	modFile := filepath.Join(dir, mod+".erl")
	drvMod := mod + "_diff_drv"
	drvFile := filepath.Join(dir, drvMod+".erl")
	if err := os.WriteFile(modFile, erlCode, 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetOTP, 1, err.Error()), len(cases))
	}

	drvSrc, encErr := buildBatchErlCallScript(mod, drvMod, prog, cases, granted)
	if encErr != nil {
		if isUnsupportedEncodingErr(encErr) {
			return repeatOutcome(unsupportedTargetOutcome(TargetOTP, encErr.Error()), len(cases))
		}
		return repeatOutcome(infraErrorOutcome(TargetOTP, 1, encErr.Error()), len(cases))
	}
	if err := os.WriteFile(drvFile, []byte(drvSrc), 0o600); err != nil {
		return repeatOutcome(infraErrorOutcome(TargetOTP, 1, err.Error()), len(cases))
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cCmd := exec.CommandContext(ctx, erlcPath, "-o", dir, modFile, drvFile)
	cCmd.Dir = dir
	if cOut, cErr := cCmd.CombinedOutput(); cErr != nil {
		return repeatOutcome(infraErrorOutcome(TargetOTP, 1, fmt.Sprintf("erlc failed: %v\n%s", cErr, cOut)), len(cases))
	}

	rCmd := exec.CommandContext(ctx, erlPath, erlExecArgs(dir, drvMod, "run")...)
	rCmd.Dir = dir
	rOut, rErr := rCmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rOut))
	if rErr != nil {
		return repeatOutcome(infraErrorOutcome(TargetOTP, 1, fmt.Sprintf("erl failed: %v\n%s", rErr, outStr)), len(cases))
	}
	return parseBatchCanonOutput(TargetOTP, outStr, len(cases))
}

func findTool(explicit, defaultName string) (string, error) {
	if explicit != "" {
		if strings.ContainsRune(explicit, os.PathSeparator) || strings.ContainsRune(explicit, '/') {
			st, err := os.Stat(explicit)
			if err != nil {
				return "", fmt.Errorf("tool %q not found: %w", explicit, err)
			}
			if st.IsDir() {
				return "", fmt.Errorf("tool %q is a directory", explicit)
			}
			return explicit, nil
		}
		p, err := exec.LookPath(explicit)
		if err != nil {
			return "", fmt.Errorf("tool %q not found in PATH: %w", explicit, err)
		}
		return p, nil
	}
	p, err := exec.LookPath(defaultName)
	if err != nil {
		return "", fmt.Errorf("%s not found in PATH", defaultName)
	}
	return p, nil
}

func findBeamTool(explicit, name string) (string, error) {
	return findTool(explicit, name)
}

func erlExecArgs(dir, mod, fn string) []string {
	args := []string{"-noshell"}
	if strings.TrimSpace(os.Getenv("ERL_FLAGS")) == "" {
		args = append(args, "+S", "1:1", "+SDcpu", "1", "+SDio", "1", "+sbwt", "none")
	}
	args = append(args, "-pa", dir, "-s", mod, fn)
	return args
}

func capsTargetForProgram(prog *ir.Program) caps.TargetKind {
	if prog == nil {
		return caps.TargetGoLib
	}
	return w5CapsTargetKind(prog.StateMachine != nil, len(prog.Effects) > 0, len(prog.Actors) > 0)
}

func (o *RunOptions) Timeout() time.Duration {
	if o == nil {
		return 0
	}
	return o.ToolTimeout
}

func optLimits(o *RunOptions) *eval.Limits {
	if o == nil {
		return nil
	}
	return o.Limits
}

func optCaps(o *RunOptions) map[string]bool {
	if o == nil {
		return nil
	}
	return o.Capabilities
}

func optSeed(o *RunOptions) uint64 {
	if o == nil {
		return 0
	}
	return o.Seed
}

func optClockMS(o *RunOptions) int64 {
	if o == nil {
		return 0
	}
	return o.ClockMS
}

func withClockMS(o *RunOptions, clockMS int64) *RunOptions {
	cp := RunOptions{}
	if o != nil {
		cp = *o
	}
	cp.ClockMS = clockMS
	return &cp
}

func optShrinkMax(o *RunOptions, fallback int) int {
	optMax := 0
	if o != nil {
		optMax = o.ShrinkMaxSteps
	}
	return w5OptShrinkMax(optMax, fallback)
}

func optPyBin(o *RunOptions) string {
	if o == nil {
		return ""
	}
	return o.PythonBin
}

func optJSBin(o *RunOptions) string {
	if o == nil {
		return ""
	}
	return o.GJSBin
}

func optErlBin(o *RunOptions) string {
	if o == nil {
		return ""
	}
	return o.ErlBin
}

func optErlcBin(o *RunOptions) string {
	if o == nil {
		return ""
	}
	return o.ErlcBin
}
