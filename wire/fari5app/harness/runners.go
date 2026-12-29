package harness

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// RunnerOptions configures standalone test runner emission across Go, Python, JS, and OTP.
type RunnerOptions struct {
	GoPackage    string
	OTPModule    string
	Seed         uint64
	GoldenTraces []*GoldenTrace
	Cases        []DiffTestCase
	// Targets optionally restricts emitted runners to specific targets (defaults to go, python, js, otp).
	Targets []TargetKind
}

// DiffTestCase pairs a target function call with deterministic arguments.
type DiffTestCase struct {
	Name   string       `json:"name"`
	FnName string       `json:"fn_name"`
	Args   []eval.Value `json:"args"`
	Span   ir.Span      `json:"span,omitempty"`
}

// OTPReplayVector captures one portable Erlang/OTP replay/call verification vector.
type OTPReplayVector struct {
	Module          string       `json:"module"`
	InterfaceDigest string       `json:"interface_digest"`
	PlanDigest      string       `json:"plan_digest"`
	Kind            string       `json:"kind"` // "call", "scenario", "replay"
	Name            string       `json:"name"`
	FnName          string       `json:"fn_name,omitempty"`
	ErlTermArgs     []string     `json:"erl_term_args,omitempty"`
	ExpectedDigest  string       `json:"expected_digest,omitempty"`
	ExpectedTrap    bool         `json:"expected_trap,omitempty"`
	ExpectedError   string       `json:"expected_error,omitempty"`
	GoldenTrace     *GoldenTrace `json:"golden_trace,omitempty"`
	Events          []ReproEvent `json:"events,omitempty"`
	Span            ir.Span      `json:"span,omitempty"`
}

// RunnerBundle holds standalone compiled test runners & replay vectors for all 4 target stacks.
type RunnerBundle struct {
	Module          string                `json:"module"`
	GoPackage       string                `json:"go_package,omitempty"`
	OTPModule       string                `json:"otp_module,omitempty"`
	SourceDigest    string                `json:"source_digest"`
	InterfaceDigest string                `json:"interface_digest"`
	PlanDigest      string                `json:"plan_digest"`
	GoFiles         map[string][]byte     `json:"go_files,omitempty"`
	PythonScript    []byte                `json:"python_script,omitempty"`
	PythonMod       []byte                `json:"python_mod,omitempty"`
	JSScript        []byte                `json:"js_script,omitempty"`
	JSMod           []byte                `json:"js_mod,omitempty"`
	OTPErlangMod    []byte                `json:"otp_erlang_mod,omitempty"`
	OTPSupMod       []byte                `json:"otp_sup_mod,omitempty"`
	OTPRunnerErl    []byte                `json:"otp_runner_erl,omitempty"`
	OTPVectorsJSON  []byte                `json:"otp_vectors_json,omitempty"`
	OTPVectors      []OTPReplayVector     `json:"otp_vectors,omitempty"`
	SkippedTargets  map[TargetKind]string `json:"skipped_targets,omitempty"`
}

// Files returns a self-consistent relative-path file map ready to write to a runner directory.
// Every emitted script's import/module path matches its sibling filename in this map.
func (b *RunnerBundle) Files() map[string][]byte {
	if b == nil {
		return nil
	}
	files := make(map[string][]byte, len(b.GoFiles)+8)
	for rel, content := range b.GoFiles {
		files[rel] = content
	}
	if len(b.PythonMod) > 0 {
		files["fari_mod.py"] = b.PythonMod
	}
	if len(b.PythonScript) > 0 {
		files["harness_test.py"] = b.PythonScript
	}
	if len(b.JSMod) > 0 {
		files["mod.mjs"] = b.JSMod
	}
	if len(b.JSScript) > 0 {
		files["harness_test.mjs"] = b.JSScript
	}
	otpMod := b.OTPModule
	if otpMod == "" {
		otpMod = safeModuleName(b.Module)
	}
	if len(b.OTPErlangMod) > 0 {
		files[otpMod+".erl"] = b.OTPErlangMod
	}
	if len(b.OTPSupMod) > 0 {
		files[otpMod+"_sup.erl"] = b.OTPSupMod
	}
	if len(b.OTPRunnerErl) > 0 {
		files[otpMod+"_harness.erl"] = b.OTPRunnerErl
	}
	if len(b.OTPVectorsJSON) > 0 {
		files["otp_vectors.json"] = b.OTPVectorsJSON
	}
	return files
}

// Package-level expectation carrier for standalone runner emission.
type evalCaseExpectation struct {
	tc       DiffTestCase
	val      eval.Value
	errStr   string
	trapCode string
	wantJSON string
}

// EmitRunners compiles P7 scenarios, properties, generators, and test vectors in prog
// into standalone Go (`go test`), Python (`python3`), JS (`gjs -m`), and OTP replay runners.
// Targets that do not support the program are recorded in SkippedTargets with the exact reason
// and do NOT emit fake passing fallback runners.
func EmitRunners(prog *ir.Program, opts RunnerOptions) (*RunnerBundle, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	vr, _, err := ValidateProgramForHarness(prog)
	if err != nil {
		return nil, err
	}

	seed := opts.Seed
	if seed == 0 {
		if len(prog.Scenarios) > 0 && prog.Scenarios[0].Seed != 0 {
			seed = prog.Scenarios[0].Seed
		} else {
			seed = 1
		}
	}

	goPkg := opts.GoPackage
	if goPkg == "" {
		goPkg = safeModuleName(prog.Module)
	}
	otpMod := opts.OTPModule
	if otpMod == "" {
		otpMod = safeModuleName(prog.Module)
	}

	bundle := &RunnerBundle{
		Module:          prog.Module,
		GoPackage:       goPkg,
		OTPModule:       otpMod,
		SourceDigest:    vr.SourceDigest,
		InterfaceDigest: vr.InterfaceDigest,
		PlanDigest:      vr.PlanDigest,
		GoFiles:         make(map[string][]byte),
		SkippedTargets:  make(map[TargetKind]string),
	}

	wantTargets := map[TargetKind]bool{
		TargetGo:     true,
		TargetPython: true,
		TargetJS:     true,
		TargetOTP:    true,
	}
	if len(opts.Targets) > 0 {
		wantTargets = make(map[TargetKind]bool, len(opts.Targets))
		for _, tg := range NormalizeTargets(opts.Targets) {
			if tg == TargetEval {
				continue
			}
			if !IsKnownTarget(tg) {
				bundle.SkippedTargets[tg] = fmt.Sprintf("unsupported target %q (supported: eval, go, python, js, otp)", tg)
				continue
			}
			wantTargets[tg] = true
		}
	}

	cases := append([]DiffTestCase(nil), opts.Cases...)
	if len(cases) == 0 {
		cases = synthesizeDefaultCases(prog, seed)
	}

	// Build expected eval oracle digests/values per test case in deterministic order.
	expectations := make([]evalCaseExpectation, 0, len(cases))
	for _, tc := range cases {
		er, eErr := eval.EvalFunc(prog, tc.FnName, tc.Args, &eval.EvalOptions{ClockMS: 0})
		exp := evalCaseExpectation{tc: tc}
		if eErr != nil {
			exp.errStr = eErr.Error()
			exp.trapCode = evaluatorTrapCode(eErr)
			if exp.trapCode == "" {
				// A missing code would allow any target trap to pass.
				return nil, fmt.Errorf("case %q failed reference evaluation: %w", tc.Name, eErr)
			}
		} else {
			exp.val = er.Value
			var retT *ir.Type
			if fn := prog.LookupFunc(tc.FnName); fn != nil {
				retT = fn.Return
			}
			raw, _ := json.Marshal(CanonicalJSONFromEval(prog, retT, er.Value))
			exp.wantJSON = string(raw)
		}
		expectations = append(expectations, exp)
	}

	emitProg := stripP7Specs(prog)
	emitVR, vErr := ir.Verify(emitProg)
	if vErr.HasErrors() || emitVR == nil {
		emitVR = vr
	}

	// 1. Standalone Go Runner (emitgo + _harness_test.go).
	if wantTargets[TargetGo] {
		goTarget := capsTargetForProgram(emitProg)
		if goOut, gErr := emitgo.Emit(emitProg, emitgo.Options{Package: goPkg, Target: goTarget}); gErr == nil {
			if testSrc, hErr := buildGoHarnessTest(emitProg, emitVR, goPkg, seed, expectations, opts.GoldenTraces); hErr == nil {
				bundle.GoFiles["go.mod"] = []byte(fmt.Sprintf("module example.com/%s\n\ngo 1.24\n", goPkg))
				bundle.GoFiles[goPkg+"/"+goPkg+".go"] = goOut.Code
				bundle.GoFiles[goPkg+"/"+goPkg+"_harness_test.go"] = testSrc
			} else {
				bundle.SkippedTargets[TargetGo] = hErr.Error()
			}
		} else {
			bundle.SkippedTargets[TargetGo] = gErr.Error()
		}
	}

	// 2. Standalone Python Runner (emitpy + harness_test.py). No fake ok:true fallback on rejection.
	if wantTargets[TargetPython] {
		if pyOut, pErr := emitpy.EmitDefault(emitProg); pErr == nil {
			if pyScript, hErr := buildPythonRunner(emitProg, emitVR, seed, expectations, opts.GoldenTraces); hErr == nil {
				bundle.PythonMod = pyOut.Py
				bundle.PythonScript = pyScript
			} else {
				bundle.SkippedTargets[TargetPython] = hErr.Error()
			}
		} else {
			bundle.SkippedTargets[TargetPython] = pErr.Error()
		}
	}

	// 3. Standalone JS Runner (emitjs + harness_test.mjs for gjs -m). No fake ok:true fallback on rejection.
	if wantTargets[TargetJS] {
		if jsOut, jErr := emitjs.EmitDefault(emitProg); jErr == nil {
			if jsScript, hErr := buildJSRunner(emitProg, emitVR, seed, expectations, opts.GoldenTraces); hErr == nil {
				bundle.JSMod = jsOut.JS
				bundle.JSScript = jsScript
			} else {
				bundle.SkippedTargets[TargetJS] = hErr.Error()
			}
		} else {
			bundle.SkippedTargets[TargetJS] = jErr.Error()
		}
	}

	// 4. Standalone OTP Replay Vectors & Erlang/OTP Driver (emitotp + <mod>_harness.erl + otp_vectors.json).
	if wantTargets[TargetOTP] {
		if otpOut, oErr := emitotp.Emit(emitProg, emitotp.Options{Module: otpMod}); oErr == nil {
			var otpVectors []OTPReplayVector
			var vecEncErr error
			for _, exp := range expectations {
				fn := emitProg.LookupFunc(exp.tc.FnName)
				erlArgs := make([]string, len(exp.tc.Args))
				for i, a := range exp.tc.Args {
					var pt *ir.Type
					if fn != nil && i < len(fn.Params) {
						pt = fn.Params[i].Type
					}
					enc, eErr := encodeErlTerm(emitProg, pt, a)
					if eErr != nil {
						vecEncErr = eErr
						break
					}
					erlArgs[i] = enc
				}
				if vecEncErr != nil {
					break
				}
				vec := OTPReplayVector{
					Module:          otpMod,
					InterfaceDigest: emitVR.InterfaceDigest,
					PlanDigest:      emitVR.PlanDigest,
					Kind:            "call",
					Name:            exp.tc.Name,
					FnName:          exp.tc.FnName,
					ErlTermArgs:     erlArgs,
					Span:            exp.tc.Span,
				}
				if exp.errStr != "" {
					vec.ExpectedTrap = true
					vec.ExpectedError = exp.errStr
				} else {
					vec.ExpectedDigest = exp.val.Digest()
				}
				otpVectors = append(otpVectors, vec)
			}
			for _, gt := range opts.GoldenTraces {
				if gt == nil {
					continue
				}
				otpVectors = append(otpVectors, OTPReplayVector{
					Module:          otpMod,
					InterfaceDigest: emitVR.InterfaceDigest,
					PlanDigest:      emitVR.PlanDigest,
					Kind:            "replay",
					Name:            gt.Scenario,
					ExpectedDigest:  gt.Digest,
					GoldenTrace:     gt,
				})
			}
			if vecEncErr != nil {
				bundle.SkippedTargets[TargetOTP] = vecEncErr.Error()
			} else if otpRunner, rErr := buildOTPRunnerErl(emitProg, otpMod, emitVR, expectations, opts.GoldenTraces); rErr != nil {
				bundle.SkippedTargets[TargetOTP] = rErr.Error()
			} else {
				bundle.OTPVectors = otpVectors
				if vecJSON, mErr := json.MarshalIndent(otpVectors, "", "  "); mErr == nil {
					bundle.OTPVectorsJSON = vecJSON
				}
				bundle.OTPErlangMod = otpOut.Erlang
				bundle.OTPSupMod = otpOut.SupervisorErlang
				bundle.OTPRunnerErl = otpRunner
			}
		} else {
			bundle.SkippedTargets[TargetOTP] = oErr.Error()
		}
	}

	return bundle, nil
}

func synthesizeDefaultCases(prog *ir.Program, seed uint64) []DiffTestCase {
	rng := NewRNG(seed)
	gr := NewGeneratorRegistry(prog)
	var pureFuncs []ir.FuncDecl
	for _, fn := range prog.Functions {
		if fn.Export && fn.Effects.IsPure() {
			pureFuncs = append(pureFuncs, fn)
		}
	}
	sort.Slice(pureFuncs, func(i, j int) bool {
		return pureFuncs[i].Name < pureFuncs[j].Name
	})

	var cases []DiffTestCase
	for _, fn := range pureFuncs {
		for c := 0; c < 3; c++ {
			args := make([]eval.Value, len(fn.Params))
			ok := true
			for pi, p := range fn.Params {
				v, err := gr.GenerateType(p.Type, c, rng, 0)
				if err != nil {
					ok = false
					break
				}
				args[pi] = v
			}
			if ok {
				cases = append(cases, DiffTestCase{
					Name:   fmt.Sprintf("%s_case_%d", fn.Name, c),
					FnName: fn.Name,
					Args:   args,
					Span:   fn.Span,
				})
			}
		}
	}
	return cases
}

func buildGoHarnessTest(
	prog *ir.Program,
	vr *ir.VerifyResult,
	pkgName string,
	seed uint64,
	expectations []evalCaseExpectation,
	traces []*GoldenTrace,
) ([]byte, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "// Code generated by fari5app/harness P7 runner emitter. DO NOT EDIT.\n")
	fmt.Fprintf(&b, "package %s\n\n", pkgName)
	b.WriteString("import (\n\t\"bytes\"\n\t\"encoding/json\"\n\t\"fmt\"\n\t\"math\"\n\t\"reflect\"\n\t\"strings\"\n\t\"testing\"\n)\n\n")
	b.WriteString(goSafeJSONHelper)
	b.WriteString(`
func f5HarnessCanonicalTrapCode(code, msg string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	lm := strings.ToLower(msg)
	if c == "" {
		if idx := strings.IndexByte(msg, ':'); idx > 0 && idx <= 32 {
			cand := strings.ToUpper(strings.TrimSpace(msg[:idx]))
			if sp := strings.IndexByte(cand, ' '); sp > 0 {
				cand = cand[:sp]
			}
			if strings.HasPrefix(cand, "F5-") {
				c = cand
			}
		}
	}
	if c == "F5-BOUND" || c == "" {
		if strings.Contains(lm, "division by zero") || strings.Contains(lm, "modulo by zero") {
			return "F5-DIV-ZERO"
		}
		if strings.Contains(lm, "float64policy") || strings.Contains(lm, "nan rejected") || strings.Contains(lm, "inf rejected") || strings.Contains(lm, "infinity rejected") {
			return "F5-FLOAT"
		}
		if strings.Contains(lm, "overflow") || strings.Contains(lm, "underflow") ||
			(strings.Contains(lm, "shift") && strings.Contains(lm, "out of range")) {
			return "F5-ARITH-OVERFLOW"
		}
		if strings.Contains(lm, "once closure") {
			return "F5-LINEAR"
		}
		if strings.Contains(lm, "non-exhaustive match") {
			return "F5-COVER"
		}
	}
	return c
}

func f5HarnessNormalizeJSON(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = f5HarnessNormalizeJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, el := range x {
			out[i] = f5HarnessNormalizeJSON(el)
		}
		return out
	default:
		return v
	}
}

func f5HarnessAssertEqual(t *testing.T, got, want any) {
	t.Helper()
	gotRaw, err := f5HarnessSafeMarshal(got)
	if err != nil {
		t.Fatalf("marshal got: %v", err)
	}
	wantRaw, err := f5HarnessSafeMarshal(want)
	if err != nil {
		t.Fatalf("marshal want: %v", err)
	}
	if bytes.Equal(gotRaw, wantRaw) {
		return
	}
	var gv, wv any
	gDec := json.NewDecoder(bytes.NewReader(gotRaw))
	gDec.UseNumber()
	wDec := json.NewDecoder(bytes.NewReader(wantRaw))
	wDec.UseNumber()
	if err := gDec.Decode(&gv); err != nil {
		t.Fatalf("decode got: %v", err)
	}
	if err := wDec.Decode(&wv); err != nil {
		t.Fatalf("decode want: %v", err)
	}
	if !reflect.DeepEqual(f5HarnessNormalizeJSON(gv), f5HarnessNormalizeJSON(wv)) {
		t.Fatalf("value mismatch:\nwant: %s\ngot:  %s", string(wantRaw), string(gotRaw))
	}
}

func init() {
	f5HarnessRunnerNormalizePQueue = true
}

`)
	fmt.Fprintf(&b, "func TestHarnessPinsAndSeed_%s(t *testing.T) {\n", toSafeFrag(pkgName))
	fmt.Fprintf(&b, "\tif FariInterfaceDigest != %q {\n", vr.InterfaceDigest)
	fmt.Fprintf(&b, "\t\tt.Fatalf(\"interface digest drift: got %%s want %%s\", FariInterfaceDigest, %q)\n", vr.InterfaceDigest)
	b.WriteString("\t}\n")
	fmt.Fprintf(&b, "\tif FariPlanDigest != %q {\n", vr.PlanDigest)
	fmt.Fprintf(&b, "\t\tt.Fatalf(\"plan digest drift: got %%s want %%s\", FariPlanDigest, %q)\n", vr.PlanDigest)
	b.WriteString("\t}\n")
	emittedGolden := 0
	for _, gt := range traces {
		if gt == nil {
			continue
		}
		checkedThis := false
		if gt.VersionPins.InterfaceDigest != "" {
			fmt.Fprintf(&b, "\tif %q != FariInterfaceDigest {\n\t\tt.Fatalf(\"golden trace %s interface digest drift: got %%s want %%s\", %q, FariInterfaceDigest)\n\t}\n",
				gt.VersionPins.InterfaceDigest, gt.Scenario, gt.VersionPins.InterfaceDigest)
			checkedThis = true
		}
		if gt.VersionPins.PlanDigest != "" {
			fmt.Fprintf(&b, "\tif %q != FariPlanDigest {\n\t\tt.Fatalf(\"golden trace %s plan digest drift: got %%s want %%s\", %q, FariPlanDigest)\n\t}\n",
				gt.VersionPins.PlanDigest, gt.Scenario, gt.VersionPins.PlanDigest)
			checkedThis = true
		}
		if checkedThis {
			emittedGolden++
		}
	}
	fmt.Fprintf(&b, "\t_ = uint64(%d)\n", seed)
	b.WriteString("\texecutedCases := 0\n")
	fmt.Fprintf(&b, "\tgoldenChecked := %d\n", emittedGolden)

	emittedCases := 0
	for i, exp := range expectations {
		fn := prog.LookupFunc(exp.tc.FnName)
		if fn == nil {
			return nil, fmt.Errorf("standalone go runner cannot execute case %q: function %q not found", exp.tc.Name, exp.tc.FnName)
		}
		if !fn.Effects.IsPure() {
			return nil, fmt.Errorf("standalone go runner cannot execute effectful function %q (case %q) without live effects", exp.tc.FnName, exp.tc.Name)
		}
		if !fn.Export {
			return nil, fmt.Errorf("standalone go runner cannot call unexported function %q (case %q)", exp.tc.FnName, exp.tc.Name)
		}
		argExprs := make([]string, len(exp.tc.Args))
		for ai, av := range exp.tc.Args {
			var pt *ir.Type
			if ai < len(fn.Params) {
				pt = fn.Params[ai].Type
			}
			enc, err := encodeGoLiteral(prog, pt, av)
			if err != nil {
				return nil, err
			}
			argExprs[ai] = enc
		}
		callName := "Try" + goExportedIdent(fn.Name)
		fmt.Fprintf(&b, "\tt.Run(%q, func(t *testing.T) {\n", fmt.Sprintf("case_%d_%s", i, exp.tc.Name))
		b.WriteString("\t\texecutedCases++\n")
		fmt.Fprintf(&b, "\t\tgot, err := %s(%s)\n", callName, strings.Join(argExprs, ", "))
		if exp.errStr != "" {
			b.WriteString("\t\tif err == nil { t.Fatalf(\"expected trap error matching reference eval, got value %+v\", got) }\n")
			b.WriteString("\t\tte, ok := err.(F5TrapError)\n")
			b.WriteString("\t\tif !ok { t.Fatalf(\"expected F5TrapError, got %T: %v\", err, err) }\n")
			if exp.trapCode != "" {
				b.WriteString("\t\tgotCode := f5HarnessCanonicalTrapCode(te.Code, te.Message)\n")
				fmt.Fprintf(&b, "\t\tif gotCode != %q {\n", exp.trapCode)
				fmt.Fprintf(&b, "\t\t\tt.Fatalf(\"trap code mismatch: want %s got %%s (raw code=%%q msg=%%q)\", gotCode, te.Code, te.Message)\n", exp.trapCode)
				b.WriteString("\t\t}\n")
			}
		} else {
			wantExpr, err := encodeGoLiteral(prog, fn.Return, exp.val)
			if err != nil {
				return nil, err
			}
			b.WriteString("\t\tif err != nil { t.Fatalf(\"unexpected trap error: %v\", err) }\n")
			fmt.Fprintf(&b, "\t\twant := %s\n", wantExpr)
			b.WriteString("\t\tf5HarnessAssertEqual(t, got, want)\n")
		}
		b.WriteString("\t})\n")
		emittedCases++
	}
	if emittedCases == 0 && emittedGolden == 0 {
		return nil, fmt.Errorf("standalone go runner has 0 executable cases and 0 golden trace pin checks")
	}
	b.WriteString("\tif executedCases == 0 && goldenChecked == 0 {\n\t\tt.Fatalf(\"standalone Go runner executed 0 cases\")\n\t}\n")
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

func buildPythonRunner(prog *ir.Program, vr *ir.VerifyResult, seed uint64, expectations []evalCaseExpectation, traces []*GoldenTrace) ([]byte, error) {
	var b strings.Builder
	b.WriteString("# Generated by fari5app/harness P7 Python runner (python3 offline)\n")
	b.WriteString("import json, math, sys\n")
	b.WriteString("import fari_mod as M\n\n")
	fmt.Fprintf(&b, "SEED = %d\n", seed)
	fmt.Fprintf(&b, "EXPECTED_INTERFACE_DIGEST = %s\n", quotePyString(vr.InterfaceDigest))
	fmt.Fprintf(&b, "EXPECTED_PLAN_DIGEST = %s\n\n", quotePyString(vr.PlanDigest))
	b.WriteString(pyCanonHelper)
	b.WriteString(`
def _canon_trap_code(code, msg):
    c = str(code or "").strip().upper()
    lm = str(msg or "").lower()
    if c in ("", "F5-BOUND"):
        if "division by zero" in lm or "modulo by zero" in lm:
            return "F5-DIV-ZERO"
        if "float64policy" in lm or "nan rejected" in lm or "inf rejected" in lm or "infinity rejected" in lm:
            return "F5-FLOAT"
        if "overflow" in lm or "underflow" in lm or ("shift" in lm and "out of range" in lm):
            return "F5-ARITH-OVERFLOW"
        if "once closure" in lm:
            return "F5-LINEAR"
        if "non-exhaustive match" in lm:
            return "F5-COVER"
    return c

def _float_equal(sa, sb):
    if sa == sb:
        return True
    if sa in ("NaN", "+Inf", "-Inf") or sb in ("NaN", "+Inf", "-Inf"):
        return sa == sb
    try:
        fa = float(sa)
        fb = float(sb)
    except ValueError:
        return False
    if math.isnan(fa) or math.isnan(fb):
        return math.isnan(fa) and math.isnan(fb)
    if fa == 0.0 and fb == 0.0:
        return (math.copysign(1.0, fa) < 0) == (math.copysign(1.0, fb) < 0)
    return fa == fb

def _canon_equal(a, b):
    if type(a) is not type(b):
        return False
    if isinstance(a, dict):
        if a.get("kind") == "float" and b.get("kind") == "float":
            return _float_equal(str(a.get("v", "")), str(b.get("v", "")))
        if set(a.keys()) != set(b.keys()):
            return False
        return all(_canon_equal(a[k], b[k]) for k in a)
    if isinstance(a, list):
        return len(a) == len(b) and all(_canon_equal(x, y) for x, y in zip(a, b))
    return a == b

results = []
failures = []
_golden_checked = 0
`)

	emittedCases := 0
	for _, exp := range expectations {
		fn := prog.LookupFunc(exp.tc.FnName)
		if fn == nil {
			return nil, fmt.Errorf("standalone python runner cannot execute case %q: function %q not found", exp.tc.Name, exp.tc.FnName)
		}
		if !fn.Effects.IsPure() {
			return nil, fmt.Errorf("standalone python runner cannot execute effectful function %q (case %q) without live effects", exp.tc.FnName, exp.tc.Name)
		}
		pyArgs := make([]string, len(exp.tc.Args))
		for i, a := range exp.tc.Args {
			var pt *ir.Type
			if i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			enc, err := encodePyExpr(prog, pt, a)
			if err != nil {
				return nil, err
			}
			pyArgs[i] = enc
		}
		retSch := jsTypeSchemaJSON(prog, fn.Return, map[string]bool{})
		wantTrap := exp.errStr != ""
		fmt.Fprintf(&b, "if not hasattr(M, %s):\n", quotePyString(exp.tc.FnName))
		fmt.Fprintf(&b, "    failures.append(%s)\n", quotePyString("missing function "+exp.tc.FnName))
		fmt.Fprintf(&b, "    results.append({\"name\": %s, \"ok\": False, \"err\": %s})\n", quotePyString(exp.tc.Name), quotePyString("missing function "+exp.tc.FnName))
		b.WriteString("else:\n    try:\n")
		fmt.Fprintf(&b, "        _v = M.%s(%s)\n", exp.tc.FnName, strings.Join(pyArgs, ", "))
		if wantTrap {
			fmt.Fprintf(&b, "        _got = _canon(_v, json.loads(%s))\n", quotePyString(retSch))
			fmt.Fprintf(&b, "        failures.append(%s + f\": expected trap, got {json.dumps(_got, sort_keys=True)}\")\n", quotePyString(exp.tc.Name))
			fmt.Fprintf(&b, "        results.append({\"name\": %s, \"ok\": False, \"canon\": _got, \"err\": \"expected trap\"})\n", quotePyString(exp.tc.Name))
		} else {
			fmt.Fprintf(&b, "        _got = _canon(_v, json.loads(%s))\n", quotePyString(retSch))
			fmt.Fprintf(&b, "        _want = json.loads(%s)\n", quotePyString(exp.wantJSON))
			b.WriteString("        if not _canon_equal(_got, _want):\n")
			fmt.Fprintf(&b, "            failures.append(f\"%s mismatch: want {json.dumps(_want, sort_keys=True)} got {json.dumps(_got, sort_keys=True)}\")\n", exp.tc.Name)
			fmt.Fprintf(&b, "            results.append({\"name\": %s, \"ok\": False, \"canon\": _got, \"want\": _want})\n", quotePyString(exp.tc.Name))
			b.WriteString("        else:\n")
			fmt.Fprintf(&b, "            results.append({\"name\": %s, \"ok\": True, \"canon\": _got})\n", quotePyString(exp.tc.Name))
		}
		b.WriteString("    except M.FariRuntimeError as _e:\n")
		if wantTrap {
			if exp.trapCode != "" {
				b.WriteString("        _got_code = _canon_trap_code(getattr(_e, \"code\", \"\"), str(_e))\n")
				fmt.Fprintf(&b, "        if _got_code != %s:\n", quotePyString(exp.trapCode))
				fmt.Fprintf(&b, "            failures.append(f\"%s trap code mismatch: want %s got {_got_code} ({_e})\")\n", exp.tc.Name, exp.trapCode)
				fmt.Fprintf(&b, "            results.append({\"name\": %s, \"ok\": False, \"err\": str(_e)})\n", quotePyString(exp.tc.Name))
				b.WriteString("        else:\n")
				fmt.Fprintf(&b, "            results.append({\"name\": %s, \"ok\": True, \"trapped\": True, \"err\": str(_e)})\n", quotePyString(exp.tc.Name))
			} else {
				fmt.Fprintf(&b, "        results.append({\"name\": %s, \"ok\": True, \"trapped\": True, \"err\": str(_e)})\n", quotePyString(exp.tc.Name))
			}
		} else {
			fmt.Fprintf(&b, "        failures.append(f\"%s unexpected trap: {_e}\")\n", exp.tc.Name)
			fmt.Fprintf(&b, "        results.append({\"name\": %s, \"ok\": False, \"err\": str(_e)})\n", quotePyString(exp.tc.Name))
		}
		b.WriteString("    except Exception as _e:\n")
		fmt.Fprintf(&b, "        failures.append(f\"%s infra error ({type(_e).__name__}): {_e}\")\n", exp.tc.Name)
		fmt.Fprintf(&b, "        results.append({\"name\": %s, \"ok\": False, \"err\": f\"{type(_e).__name__}: {_e}\"})\n", quotePyString(exp.tc.Name))
		emittedCases++
	}

	emittedGolden := 0
	for _, gt := range traces {
		if gt != nil && (gt.VersionPins.InterfaceDigest != "" || gt.VersionPins.PlanDigest != "") {
			emittedGolden++
		}
	}
	if emittedCases == 0 && emittedGolden == 0 {
		return nil, fmt.Errorf("standalone python runner has 0 executable cases and 0 golden trace pin checks")
	}

	if len(traces) > 0 {
		rawT, _ := json.Marshal(traces)
		fmt.Fprintf(&b, "_GOLDEN_TRACES = json.loads(%s)\n", quotePyString(string(rawT)))
		b.WriteString("for gt in _GOLDEN_TRACES:\n")
		b.WriteString("    pins = gt.get('version_pins', {})\n")
		b.WriteString("    if pins.get('interface_digest'):\n")
		b.WriteString("        _golden_checked += 1\n")
		b.WriteString("        if pins['interface_digest'] != EXPECTED_INTERFACE_DIGEST:\n")
		b.WriteString("            raise AssertionError('interface digest mismatch')\n")
		b.WriteString("    if pins.get('plan_digest'):\n")
		b.WriteString("        _golden_checked += 1\n")
		b.WriteString("        if pins['plan_digest'] != EXPECTED_PLAN_DIGEST:\n")
		b.WriteString("            raise AssertionError('plan digest mismatch')\n")
	}

	b.WriteString("if len(results) == 0 and _golden_checked == 0:\n    failures.append(\"standalone Python runner executed 0 cases\")\n")
	b.WriteString("print(json.dumps({\"module\": ")
	b.WriteString(quotePyString(prog.Module))
	b.WriteString(", \"results\": results}, separators=(\",\", \":\"), sort_keys=True))\n")
	b.WriteString("if failures:\n    sys.stderr.write(\"PYTHON_HARNESS_FAIL: \" + \"; \".join(failures) + \"\\n\")\n    sys.exit(1)\n")
	return []byte(b.String()), nil
}

func buildJSRunner(prog *ir.Program, vr *ir.VerifyResult, seed uint64, expectations []evalCaseExpectation, traces []*GoldenTrace) ([]byte, error) {
	var b strings.Builder
	b.WriteString("// Generated by fari5app/harness P7 JS runner (gjs -m)\n")
	b.WriteString("import * as M from './mod.mjs';\n\n")
	fmt.Fprintf(&b, "const SEED = %dn;\n", seed)
	fmt.Fprintf(&b, "const EXPECTED_INTERFACE_DIGEST = %s;\n", quoteJSString(vr.InterfaceDigest))
	fmt.Fprintf(&b, "const EXPECTED_PLAN_DIGEST = %s;\n\n", quoteJSString(vr.PlanDigest))
	b.WriteString(jsCanonHelper)
	b.WriteString(`
function _canonTrapCode(code, msg) {
  const c = String(code || "").trim().toUpperCase();
  const lm = String(msg || "").toLowerCase();
  if (c === "" || c === "F5-BOUND") {
    if (lm.includes("division by zero") || lm.includes("modulo by zero")) return "F5-DIV-ZERO";
    if (lm.includes("float64policy") || lm.includes("nan rejected") || lm.includes("inf rejected") || lm.includes("infinity rejected")) return "F5-FLOAT";
    if (lm.includes("overflow") || lm.includes("underflow") || (lm.includes("shift") && lm.includes("out of range"))) return "F5-ARITH-OVERFLOW";
    if (lm.includes("once closure")) return "F5-LINEAR";
    if (lm.includes("non-exhaustive match")) return "F5-COVER";
  }
  return c;
}

function _floatEqual(sa, sb) {
  if (sa === sb) return true;
  if (sa === "NaN" || sa === "+Inf" || sa === "-Inf" || sb === "NaN" || sb === "+Inf" || sb === "-Inf") {
    return sa === sb;
  }
  const fa = Number(sa);
  const fb = Number(sb);
  if (Number.isNaN(fa) || Number.isNaN(fb)) return false;
  if (fa === 0 && fb === 0) return Object.is(fa, -0) === Object.is(fb, -0);
  return fa === fb;
}

function _canonEqual(a, b) {
  if (a === b) return true;
  if (a === null || b === null || typeof a !== typeof b) return false;
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!_canonEqual(a[i], b[i])) return false;
    }
    return true;
  }
  if (typeof a === "object") {
    if (a.kind === "float" && b.kind === "float") {
      return _floatEqual(String(a.v ?? ""), String(b.v ?? ""));
    }
    const ka = Object.keys(a);
    const kb = Object.keys(b);
    if (ka.length !== kb.length) return false;
    for (const k of ka) {
      if (!Object.prototype.hasOwnProperty.call(b, k)) return false;
      if (!_canonEqual(a[k], b[k])) return false;
    }
    return true;
  }
  return false;
}

const results = [];
const failures = [];
let _goldenChecked = 0;
`)

	emittedCases := 0
	for _, exp := range expectations {
		fn := prog.LookupFunc(exp.tc.FnName)
		if fn == nil {
			return nil, fmt.Errorf("standalone js runner cannot execute case %q: function %q not found", exp.tc.Name, exp.tc.FnName)
		}
		if !fn.Effects.IsPure() {
			return nil, fmt.Errorf("standalone js runner cannot execute effectful function %q (case %q) without live effects", exp.tc.FnName, exp.tc.Name)
		}
		if !fn.Export {
			return nil, fmt.Errorf("standalone js runner cannot call unexported function %q (case %q)", exp.tc.FnName, exp.tc.Name)
		}
		jsArgs := make([]string, len(exp.tc.Args))
		for i, a := range exp.tc.Args {
			var pt *ir.Type
			if i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			enc, err := encodeJSExpr(prog, pt, a)
			if err != nil {
				return nil, err
			}
			jsArgs[i] = enc
		}
		retSch := jsTypeSchemaJSON(prog, fn.Return, map[string]bool{})
		wantTrap := exp.errStr != ""
		fmt.Fprintf(&b, "if (typeof M[%s] !== \"function\") {\n", quoteJSString(exp.tc.FnName))
		fmt.Fprintf(&b, "  failures.push(%s);\n", quoteJSString("missing function "+exp.tc.FnName))
		fmt.Fprintf(&b, "  results.push({ name: %s, ok: false, err: %s });\n", quoteJSString(exp.tc.Name), quoteJSString("missing function "+exp.tc.FnName))
		b.WriteString("} else {\n  try {\n")
		fmt.Fprintf(&b, "    const _v = M.%s(%s);\n", exp.tc.FnName, strings.Join(jsArgs, ", "))
		if wantTrap {
			fmt.Fprintf(&b, "    const _got = _canon(_v, %s);\n", retSch)
			fmt.Fprintf(&b, "    failures.push(%s + \": expected trap, got \" + _stableJSON(_got));\n", quoteJSString(exp.tc.Name))
			fmt.Fprintf(&b, "    results.push({ name: %s, ok: false, canon: _got, err: \"expected trap\" });\n", quoteJSString(exp.tc.Name))
		} else {
			fmt.Fprintf(&b, "    const _got = _canon(_v, %s);\n", retSch)
			fmt.Fprintf(&b, "    const _want = JSON.parse(%s);\n", quoteJSString(exp.wantJSON))
			b.WriteString("    if (!_canonEqual(_got, _want)) {\n")
			fmt.Fprintf(&b, "      failures.push(%s + \" mismatch: want \" + _stableJSON(_want) + \" got \" + _stableJSON(_got));\n", quoteJSString(exp.tc.Name))
			fmt.Fprintf(&b, "      results.push({ name: %s, ok: false, canon: _got, want: _want });\n", quoteJSString(exp.tc.Name))
			b.WriteString("    } else {\n")
			fmt.Fprintf(&b, "      results.push({ name: %s, ok: true, canon: _got });\n", quoteJSString(exp.tc.Name))
			b.WriteString("    }\n")
		}
		b.WriteString("  } catch (_e) {\n")
		b.WriteString("    const _isTrap = (typeof M.FariRuntimeError === \"function\" && _e instanceof M.FariRuntimeError);\n")
		b.WriteString("    const _msg = String(_e && _e.message ? _e.message : _e);\n")
		if wantTrap {
			b.WriteString("    if (_isTrap) {\n")
			if exp.trapCode != "" {
				b.WriteString("      const _gotCode = _canonTrapCode(_e && _e.code ? _e.code : \"\", _msg);\n")
				fmt.Fprintf(&b, "      if (_gotCode !== %s) {\n", quoteJSString(exp.trapCode))
				fmt.Fprintf(&b, "        failures.push(%s + \" trap code mismatch: want %s got \" + _gotCode);\n", quoteJSString(exp.tc.Name), exp.trapCode)
				fmt.Fprintf(&b, "        results.push({ name: %s, ok: false, err: _msg });\n", quoteJSString(exp.tc.Name))
				b.WriteString("      } else {\n")
				fmt.Fprintf(&b, "        results.push({ name: %s, ok: true, trapped: true, err: _msg });\n", quoteJSString(exp.tc.Name))
				b.WriteString("      }\n")
			} else {
				fmt.Fprintf(&b, "      results.push({ name: %s, ok: true, trapped: true, err: _msg });\n", quoteJSString(exp.tc.Name))
			}
			b.WriteString("    } else {\n")
			fmt.Fprintf(&b, "      failures.push(%s + \" infra error (expected FariRuntimeError trap): \" + _msg);\n", quoteJSString(exp.tc.Name))
			fmt.Fprintf(&b, "      results.push({ name: %s, ok: false, err: _msg });\n", quoteJSString(exp.tc.Name))
			b.WriteString("    }\n")
		} else {
			fmt.Fprintf(&b, "    failures.push(%s + \" unexpected error: \" + _msg);\n", quoteJSString(exp.tc.Name))
			fmt.Fprintf(&b, "    results.push({ name: %s, ok: false, err: _msg });\n", quoteJSString(exp.tc.Name))
		}
		b.WriteString("  }\n}\n")
		emittedCases++
	}

	emittedGolden := 0
	for _, gt := range traces {
		if gt != nil && (gt.VersionPins.InterfaceDigest != "" || gt.VersionPins.PlanDigest != "") {
			emittedGolden++
		}
	}
	if emittedCases == 0 && emittedGolden == 0 {
		return nil, fmt.Errorf("standalone js runner has 0 executable cases and 0 golden trace pin checks")
	}

	if len(traces) > 0 {
		rawT, _ := json.Marshal(traces)
		fmt.Fprintf(&b, "const _GOLDEN = %s;\n", string(rawT))
		b.WriteString("for (const g of _GOLDEN) {\n")
		b.WriteString("  if (g.version_pins && g.version_pins.interface_digest) { _goldenChecked++; if (g.version_pins.interface_digest !== EXPECTED_INTERFACE_DIGEST) throw new Error('interface digest mismatch'); }\n")
		b.WriteString("  if (g.version_pins && g.version_pins.plan_digest) { _goldenChecked++; if (g.version_pins.plan_digest !== EXPECTED_PLAN_DIGEST) throw new Error('plan digest mismatch'); }\n")
		b.WriteString("}\n")
	}
	b.WriteString("if (results.length === 0 && _goldenChecked === 0) {\n  failures.push(\"standalone JS runner executed 0 cases\");\n}\n")
	fmt.Fprintf(&b, "print(_stableJSON({ module: %s, results }));\n", quoteJSString(prog.Module))
	b.WriteString("if (failures.length > 0) {\n  throw new Error(\"JS_HARNESS_FAIL: \" + failures.join(\"; \"));\n}\n")
	return []byte(b.String()), nil
}

func buildOTPRunnerErl(
	prog *ir.Program,
	otpMod string,
	vr *ir.VerifyResult,
	expectations []evalCaseExpectation,
	traces []*GoldenTrace,
) ([]byte, error) {
	runnerMod := otpMod + "_harness"
	var b strings.Builder
	fmt.Fprintf(&b, "%%%% Generated by fari5app/harness P7 OTP replay/test runner.\n")
	fmt.Fprintf(&b, "-module('%s').\n", runnerMod)
	b.WriteString("-export([run/0]).\n\n")
	b.WriteString("run() ->\n")
	fmt.Fprintf(&b, "    M = '%s',\n", otpMod)
	b.WriteString("    {module, M} = code:ensure_loaded(M),\n")
	b.WriteString("    IfDigest = M:interface_sha256(),\n")
	b.WriteString("    PlanDigest = M:plan_sha256(),\n")
	fmt.Fprintf(&b, "    true = (IfDigest =:= <<%q>>),\n", vr.InterfaceDigest)
	fmt.Fprintf(&b, "    true = (PlanDigest =:= <<%q>>),\n", vr.PlanDigest)

	emittedGolden := 0
	for _, gt := range traces {
		if gt == nil {
			continue
		}
		checkedThis := false
		if gt.VersionPins.InterfaceDigest != "" {
			fmt.Fprintf(&b, "    case IfDigest =:= <<%q>> of true -> ok; false -> io:format(\"OTP_PIN_DRIFT scenario=%s field=interface_digest~n\"), halt(3) end,\n",
				gt.VersionPins.InterfaceDigest, gt.Scenario)
			checkedThis = true
		}
		if gt.VersionPins.PlanDigest != "" {
			fmt.Fprintf(&b, "    case PlanDigest =:= <<%q>> of true -> ok; false -> io:format(\"OTP_PIN_DRIFT scenario=%s field=plan_digest~n\"), halt(3) end,\n",
				gt.VersionPins.PlanDigest, gt.Scenario)
			checkedThis = true
		}
		if checkedThis {
			emittedGolden++
		}
	}

	emittedCases := 0
	emittedCanonChecks := 0
	for idx, exp := range expectations {
		fn := prog.LookupFunc(exp.tc.FnName)
		if fn == nil {
			return nil, fmt.Errorf("standalone otp runner cannot execute case %q: function %q not found", exp.tc.Name, exp.tc.FnName)
		}
		if !fn.Effects.IsPure() {
			return nil, fmt.Errorf("standalone otp runner cannot execute effectful function %q (case %q) without live effects", exp.tc.FnName, exp.tc.Name)
		}
		if !fn.Export {
			return nil, fmt.Errorf("standalone otp runner cannot call unexported function %q (case %q)", exp.tc.FnName, exp.tc.Name)
		}
		erlArgs := make([]string, len(exp.tc.Args))
		for i, a := range exp.tc.Args {
			var pt *ir.Type
			if i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			enc, err := encodeErlTerm(prog, pt, a)
			if err != nil {
				return nil, err
			}
			erlArgs[i] = enc
		}
		call := fmt.Sprintf("M:'f_%s'(%s)", exp.tc.FnName, strings.Join(erlArgs, ", "))
		varSuffix := fmt.Sprintf("%d_%s", idx, sanitizeRunnerIdent(exp.tc.Name))
		if exp.errStr != "" {
			fmt.Fprintf(&b, "    true = erlang:function_exported(M, 'f_%s', %d),\n", exp.tc.FnName, len(erlArgs))
			wantCodeBin := quoteErlBinary(exp.trapCode)
			fmt.Fprintf(&b, "    (try %s of _Val_%s -> io:format(\"OTP_EXPECTED_TRAP case=%s got=~p~n\", [_Val_%s]), halt(2) catch _C_%s:_R_%s -> case classify_fari_trap(_C_%s, _R_%s) of {trap, _TC_%s} when %s =:= <<>>; _TC_%s =:= %s -> ok; {trap, _TC_%s} -> io:format(\"OTP_TRAP_MISMATCH case=%s want=%s got=~s~n\", [_TC_%s]), halt(2); infra -> io:format(\"OTP_INFRA_CRASH case=%s err=~p:~p~n\", [_C_%s, _R_%s]), halt(4) end end),\n",
				call, varSuffix, exp.tc.Name, varSuffix, varSuffix, varSuffix, varSuffix, varSuffix,
				varSuffix, wantCodeBin, varSuffix, wantCodeBin, varSuffix, exp.tc.Name, exp.trapCode, varSuffix,
				exp.tc.Name, varSuffix, varSuffix)
		} else {
			wantErl, err := encodeErlTerm(prog, fn.Return, exp.val)
			if err != nil {
				return nil, err
			}
			schemaErl := goSchemaToErlLiteral(prog, fn.Return, map[string]bool{})
			fmt.Fprintf(&b, "    Got_%s = %s,\n", varSuffix, call)
			fmt.Fprintf(&b, "    Want_%s = %s,\n", varSuffix, wantErl)
			fmt.Fprintf(&b, "    Schema_%s = %s,\n", varSuffix, schemaErl)
			fmt.Fprintf(&b, "    GotCanon_%s = iolist_to_binary(encode_canon(Got_%s, Schema_%s)),\n", varSuffix, varSuffix, varSuffix)
			fmt.Fprintf(&b, "    WantCanon_%s = iolist_to_binary(encode_canon(Want_%s, Schema_%s)),\n", varSuffix, varSuffix, varSuffix)
			fmt.Fprintf(&b, "    case GotCanon_%s =:= WantCanon_%s of\n", varSuffix, varSuffix)
			fmt.Fprintf(&b, "        true -> ok;\n")
			fmt.Fprintf(&b, "        false -> io:format(\"OTP_DIVERGENCE case=%s want=~s got=~s~n\", [WantCanon_%s, GotCanon_%s]), halt(2)\n",
				exp.tc.Name, varSuffix, varSuffix)
			b.WriteString("    end,\n")
			emittedCanonChecks++
		}
		emittedCases++
	}
	if emittedCases == 0 && emittedGolden == 0 {
		return nil, fmt.Errorf("standalone otp runner has 0 executable cases and 0 golden trace pin checks")
	}
	fmt.Fprintf(&b, "    io:format(\"OTP_HARNESS_OK module=%s cases=%d golden=%d~n\"),\n", otpMod, emittedCases, emittedGolden)
	b.WriteString("    halt(0).\n\n")
	b.WriteString(erlTrapClassifier)
	if emittedCanonChecks > 0 {
		b.WriteByte('\n')
		b.WriteString(erlCanonHelper)
	}
	return []byte(b.String()), nil
}
