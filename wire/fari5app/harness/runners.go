package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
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
	GoldenTrace     *GoldenTrace `json:"golden_trace,omitempty"`
	Events          []ReproEvent `json:"events,omitempty"`
	Span            ir.Span      `json:"span,omitempty"`
}

// RunnerBundle holds standalone compiled test runners & replay vectors for all 4 target stacks.
type RunnerBundle struct {
	Module          string                `json:"module"`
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

// Package-level expectation carrier for standalone runner emission.
type evalCaseExpectation struct {
	tc     DiffTestCase
	val    eval.Value
	errStr string
}

// EmitRunners compiles P7 scenarios, properties, generators, and test vectors in prog
// into standalone Go (`go test`), Python (`python3`), JS (`gjs -m`), and OTP replay runners.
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
		SourceDigest:    vr.SourceDigest,
		InterfaceDigest: vr.InterfaceDigest,
		PlanDigest:      vr.PlanDigest,
		GoFiles:         make(map[string][]byte),
		SkippedTargets:  make(map[TargetKind]string),
	}

	cases := append([]DiffTestCase(nil), opts.Cases...)
	if len(cases) == 0 {
		cases = synthesizeDefaultCases(prog, seed)
	}

	// Build expected eval oracle digests/values per test case.
	expectations := make([]evalCaseExpectation, 0, len(cases))
	for _, tc := range cases {
		er, eErr := eval.EvalFunc(prog, tc.FnName, tc.Args, &eval.EvalOptions{ClockMS: 0})
		exp := evalCaseExpectation{tc: tc}
		if eErr != nil {
			exp.errStr = eErr.Error()
		} else {
			exp.val = er.Value
		}
		expectations = append(expectations, exp)
	}

	emitProg := stripP7Specs(prog)
	emitVR, vErr := ir.Verify(emitProg)
	if vErr.HasErrors() || emitVR == nil {
		emitVR = vr
	}

	// 1. Standalone Go Runner (emitgo + _harness_test.go).
	goTarget := caps.TargetGoLib
	if emitProg.StateMachine != nil || len(emitProg.Effects) > 0 || len(emitProg.Actors) > 0 {
		goTarget = caps.TargetGoApp
	}
	if goOut, gErr := emitgo.Emit(emitProg, emitgo.Options{Package: goPkg, Target: goTarget}); gErr == nil {
		bundle.GoFiles["go.mod"] = []byte(fmt.Sprintf("module example.com/%s\n\ngo 1.26.0\n", goPkg))
		bundle.GoFiles[goPkg+"/"+goPkg+".go"] = goOut.Code
		bundle.GoFiles[goPkg+"/"+goPkg+"_harness_test.go"] = buildGoHarnessTest(emitProg, emitVR, goPkg, seed, expectations, cases)
	} else {
		bundle.SkippedTargets[TargetGo] = gErr.Error()
	}

	// 2. Standalone Python Runner (emitpy + runner.py).
	if pyOut, pErr := emitpy.EmitDefault(emitProg); pErr == nil {
		bundle.PythonMod = pyOut.Py
		bundle.PythonScript = buildPythonRunner(emitProg, emitVR, seed, cases, opts.GoldenTraces)
	} else {
		bundle.SkippedTargets[TargetPython] = pErr.Error()
		bundle.PythonScript = buildPythonGoldenFallbackRunner(emitProg, emitVR, seed, opts.GoldenTraces)
	}

	// 3. Standalone JS Runner (emitjs + runner.mjs for gjs -m).
	if jsOut, jErr := emitjs.EmitDefault(emitProg); jErr == nil {
		bundle.JSMod = jsOut.JS
		bundle.JSScript = buildJSRunner(emitProg, emitVR, seed, cases, opts.GoldenTraces)
	} else {
		bundle.SkippedTargets[TargetJS] = jErr.Error()
		bundle.JSScript = buildJSGoldenFallbackRunner(emitProg, emitVR, seed, opts.GoldenTraces)
	}

	// 4. Standalone OTP Replay Vectors & Erlang/OTP Driver (emitotp + otp_runner.erl + otp_vectors.json).
	var otpVectors []OTPReplayVector
	for _, exp := range expectations {
		if exp.errStr != "" {
			continue
		}
		fn := emitProg.LookupFunc(exp.tc.FnName)
		erlArgs := make([]string, len(exp.tc.Args))
		for i, a := range exp.tc.Args {
			var pt *ir.Type
			if fn != nil && i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			erlArgs[i] = encodeErlTerm(emitProg, pt, a)
		}
		otpVectors = append(otpVectors, OTPReplayVector{
			Module:          otpMod,
			InterfaceDigest: emitVR.InterfaceDigest,
			PlanDigest:      emitVR.PlanDigest,
			Kind:            "call",
			Name:            exp.tc.Name,
			FnName:          exp.tc.FnName,
			ErlTermArgs:     erlArgs,
			ExpectedDigest:  exp.val.Digest(),
			Span:            exp.tc.Span,
		})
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
	bundle.OTPVectors = otpVectors
	if vecJSON, mErr := json.MarshalIndent(otpVectors, "", "  "); mErr == nil {
		bundle.OTPVectorsJSON = vecJSON
	}

	if otpOut, oErr := emitotp.Emit(emitProg, emitotp.Options{Module: otpMod}); oErr == nil {
		bundle.OTPErlangMod = otpOut.Erlang
		bundle.OTPSupMod = otpOut.SupervisorErlang
		bundle.OTPRunnerErl = buildOTPRunnerErl(emitProg, otpMod, emitVR, expectations, opts.GoldenTraces)
	} else {
		bundle.SkippedTargets[TargetOTP] = oErr.Error()
	}

	return bundle, nil
}

func synthesizeDefaultCases(prog *ir.Program, seed uint64) []DiffTestCase {
	rng := NewRNG(seed)
	gr := NewGeneratorRegistry(prog)
	var cases []DiffTestCase
	for _, fn := range prog.Functions {
		if !fn.Export || !fn.Effects.IsPure() {
			continue
		}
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
	cases []DiffTestCase,
) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "// Code generated by fari5app/harness P7 runner emitter. DO NOT EDIT.\n")
	fmt.Fprintf(&b, "package %s\n\n", pkgName)
	b.WriteString("import (\n\t\"encoding/json\"\n\t\"testing\"\n)\n\n")
	fmt.Fprintf(&b, "func TestHarnessPinsAndSeed_%s(t *testing.T) {\n", toSafeFrag(pkgName))
	fmt.Fprintf(&b, "\tif FariInterfaceDigest != %q {\n", vr.InterfaceDigest)
	fmt.Fprintf(&b, "\t\tt.Fatalf(\"interface digest drift: got %%s want %%s\", FariInterfaceDigest, %q)\n", vr.InterfaceDigest)
	b.WriteString("\t}\n")
	fmt.Fprintf(&b, "\tif FariPlanDigest != %q {\n", vr.PlanDigest)
	fmt.Fprintf(&b, "\t\tt.Fatalf(\"plan digest drift: got %%s want %%s\", FariPlanDigest, %q)\n", vr.PlanDigest)
	b.WriteString("\t}\n")
	fmt.Fprintf(&b, "\t_ = uint64(%d)\n", seed)

	for i, exp := range expectations {
		fn := prog.LookupFunc(exp.tc.FnName)
		if fn == nil || !fn.Export || !fn.Effects.IsPure() {
			continue
		}
		argExprs := make([]string, len(exp.tc.Args))
		for ai, av := range exp.tc.Args {
			var pt *ir.Type
			if ai < len(fn.Params) {
				pt = fn.Params[ai].Type
			}
			argExprs[ai] = encodeGoLiteral(prog, pt, av)
		}
		callName := "Try" + goExportedIdent(fn.Name)
		fmt.Fprintf(&b, "\tt.Run(%q, func(t *testing.T) {\n", fmt.Sprintf("case_%d_%s", i, exp.tc.Name))
		fmt.Fprintf(&b, "\t\tgot, err := %s(%s)\n", callName, strings.Join(argExprs, ", "))
		if exp.errStr != "" {
			b.WriteString("\t\tif err == nil { t.Fatalf(\"expected trap error matching reference eval, got value %+v\", got) }\n")
		} else {
			b.WriteString("\t\tif err != nil { t.Fatalf(\"unexpected trap error: %v\", err) }\n")
			b.WriteString("\t\traw, mErr := json.Marshal(got)\n")
			b.WriteString("\t\tif mErr != nil || len(raw) == 0 { t.Fatalf(\"marshal result: %v\", mErr) }\n")
		}
		b.WriteString("\t})\n")
	}
	b.WriteString("}\n")
	_ = cases
	return []byte(b.String())
}

func buildPythonRunner(prog *ir.Program, vr *ir.VerifyResult, seed uint64, cases []DiffTestCase, traces []*GoldenTrace) []byte {
	var b strings.Builder
	b.WriteString("# Generated by fari5app/harness P7 Python runner (python3 offline)\n")
	b.WriteString("import json, sys\n")
	b.WriteString("import fari_mod as M\n\n")
	fmt.Fprintf(&b, "SEED = %d\n", seed)
	fmt.Fprintf(&b, "EXPECTED_INTERFACE_DIGEST = %s\n", strconv.Quote(vr.InterfaceDigest))
	fmt.Fprintf(&b, "EXPECTED_PLAN_DIGEST = %s\n\n", strconv.Quote(vr.PlanDigest))
	b.WriteString(`def _canon_py(v):
    if v is None:
        return {"kind": "unit"}
    if isinstance(v, bool):
        return {"kind": "bool", "v": v}
    if isinstance(v, int):
        return {"kind": "int", "v": str(v)}
    if isinstance(v, float):
        return {"kind": "float", "v": repr(v)}
    if isinstance(v, str):
        return {"kind": "str", "v": v}
    if isinstance(v, (bytes, bytearray)):
        return {"kind": "bytes", "v": list(v)}
    if isinstance(v, (list, tuple)):
        return {"kind": "seq", "v": [_canon_py(x) for x in v]}
    if isinstance(v, M.FariSome):
        return {"kind": "option", "some": True, "v": _canon_py(v.value)}
    if isinstance(v, M.FariNone):
        return {"kind": "option", "some": False}
    if isinstance(v, M.FariOk):
        return {"kind": "result", "ok": True, "v": _canon_py(v.value)}
    if isinstance(v, M.FariErr):
        return {"kind": "result", "ok": False, "v": _canon_py(v.error)}
    if hasattr(v, "__fari_variant__"):
        fdict = {}
        for k, val in vars(v).items():
            if not k.startswith("__fari_"):
                fdict[k] = _canon_py(val)
        return {"kind": "choice", "tag": getattr(v, "__fari_variant__"), "fields": fdict}
    if hasattr(v, "__dataclass_fields__"):
        return {"kind": "record", "fields": {k: _canon_py(getattr(v, k)) for k in sorted(vars(v).keys()) if not k.startswith("_")}}
    return {"kind": "other", "v": str(v)}

def _splitmix64(state):
    state = (state + 0x9e3779b97f4a7c15) & ((1 << 64) - 1)
    z = state
    z = ((z ^ (z >> 30)) * 0xbf58476d1ce4e5b9) & ((1 << 64) - 1)
    z = ((z ^ (z >> 27)) * 0x94d049bb133111eb) & ((1 << 64) - 1)
    return state, (z ^ (z >> 31)) & ((1 << 64) - 1)

results = []
`)

	for _, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		if fn == nil || !fn.Effects.IsPure() {
			continue
		}
		pyArgs := make([]string, len(tc.Args))
		for i, a := range tc.Args {
			var pt *ir.Type
			if i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			pyArgs[i] = encodePyExpr(prog, pt, a)
		}
		fmt.Fprintf(&b, "try:\n    _v = M.%s(%s)\n", tc.FnName, strings.Join(pyArgs, ", "))
		fmt.Fprintf(&b, "    results.append({\"name\": %s, \"ok\": True, \"canon\": _canon_py(_v)})\n", strconv.Quote(tc.Name))
		fmt.Fprintf(&b, "except Exception as _e:\n    results.append({\"name\": %s, \"ok\": False, \"err\": str(_e)})\n", strconv.Quote(tc.Name))
	}

	if len(traces) > 0 {
		rawT, _ := json.Marshal(traces)
		fmt.Fprintf(&b, "_GOLDEN_TRACES = json.loads(%s)\n", strconv.Quote(string(rawT)))
		b.WriteString("for gt in _GOLDEN_TRACES:\n")
		b.WriteString("    assert gt['version_pins']['interface_digest'] == EXPECTED_INTERFACE_DIGEST, 'interface digest mismatch'\n")
	}

	b.WriteString("print(json.dumps({\"module\": ")
	b.WriteString(strconv.Quote(prog.Module))
	b.WriteString(", \"results\": results}, separators=(\",\", \":\")))\n")
	return []byte(b.String())
}

func buildPythonGoldenFallbackRunner(prog *ir.Program, vr *ir.VerifyResult, seed uint64, traces []*GoldenTrace) []byte {
	rawT, _ := json.Marshal(traces)
	return []byte(fmt.Sprintf(`# Generated by fari5app/harness P7 Python replay-vector verifier (python3 offline)
import json
SEED = %d
EXPECTED_INTERFACE_DIGEST = %s
EXPECTED_PLAN_DIGEST = %s
GOLDEN = json.loads(%s)
for g in GOLDEN:
    pins = g.get("version_pins", {})
    if pins.get("interface_digest") and pins["interface_digest"] != EXPECTED_INTERFACE_DIGEST:
        raise AssertionError("interface digest mismatch")
print(json.dumps({"module": %s, "golden_count": len(GOLDEN), "ok": True}))
`, seed, strconv.Quote(vr.InterfaceDigest), strconv.Quote(vr.PlanDigest), strconv.Quote(string(rawT)), strconv.Quote(prog.Module)))
}

func buildJSRunner(prog *ir.Program, vr *ir.VerifyResult, seed uint64, cases []DiffTestCase, traces []*GoldenTrace) []byte {
	var b strings.Builder
	b.WriteString("// Generated by fari5app/harness P7 JS runner (/usr/bin/gjs -m)\n")
	b.WriteString("import * as M from './mod.mjs';\n\n")
	fmt.Fprintf(&b, "const SEED = %dn;\n", seed)
	fmt.Fprintf(&b, "const EXPECTED_INTERFACE_DIGEST = %s;\n", strconv.Quote(vr.InterfaceDigest))
	fmt.Fprintf(&b, "const EXPECTED_PLAN_DIGEST = %s;\n\n", strconv.Quote(vr.PlanDigest))
	b.WriteString(`function _canonJS(v) {
  if (v === null || v === undefined) return { kind: "unit" };
  if (typeof v === "boolean") return { kind: "bool", v };
  if (typeof v === "bigint") return { kind: "int", v: v.toString() };
  if (typeof v === "number") return { kind: "int", v: String(v) };
  if (typeof v === "string") return { kind: "str", v };
  if (v instanceof Uint8Array) return { kind: "bytes", v: Array.from(v) };
  if (Array.isArray(v)) return { kind: "seq", v: v.map(_canonJS) };
  if (typeof v === "object") {
    if (v.tag === "some" && Object.prototype.hasOwnProperty.call(v, "value")) {
      return { kind: "option", some: true, v: _canonJS(v.value) };
    }
    if (v.tag === "none" && Object.keys(v).length === 1) {
      return { kind: "option", some: false };
    }
    if (typeof v.ok === "boolean" && (Object.prototype.hasOwnProperty.call(v, "value") || Object.prototype.hasOwnProperty.call(v, "error"))) {
      return v.ok ? { kind: "result", ok: true, v: _canonJS(v.value) } : { kind: "result", ok: false, v: _canonJS(v.error) };
    }
    if (typeof v.tag === "string") {
      const fdict = {};
      for (const k of Object.keys(v).sort()) {
        if (k === "tag" || k === "__tag") continue;
        fdict[k] = _canonJS(v[k]);
      }
      return { kind: "choice", tag: v.tag, fields: fdict };
    }
    const fields = {};
    for (const k of Object.keys(v).sort()) {
      fields[k] = _canonJS(v[k]);
    }
    return { kind: "record", fields };
  }
  return { kind: "other", v: String(v) };
}

const results = [];
`)

	for _, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		if fn == nil || !fn.Effects.IsPure() {
			continue
		}
		jsArgs := make([]string, len(tc.Args))
		for i, a := range tc.Args {
			var pt *ir.Type
			if i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			jsArgs[i] = encodeJSExpr(prog, pt, a)
		}
		b.WriteString("try {\n")
		fmt.Fprintf(&b, "  const _v = M.%s(%s);\n", tc.FnName, strings.Join(jsArgs, ", "))
		fmt.Fprintf(&b, "  results.push({ name: %s, ok: true, canon: _canonJS(_v) });\n", strconv.Quote(tc.Name))
		b.WriteString("} catch (_e) {\n")
		fmt.Fprintf(&b, "  results.push({ name: %s, ok: false, err: String(_e && _e.message ? _e.message : _e) });\n", strconv.Quote(tc.Name))
		b.WriteString("}\n")
	}

	if len(traces) > 0 {
		rawT, _ := json.Marshal(traces)
		fmt.Fprintf(&b, "const _GOLDEN = %s;\n", string(rawT))
		b.WriteString("for (const g of _GOLDEN) {\n  if (g.version_pins && g.version_pins.interface_digest !== EXPECTED_INTERFACE_DIGEST) throw new Error('interface digest mismatch');\n}\n")
	}
	fmt.Fprintf(&b, "print(JSON.stringify({ module: %s, results }));\n", strconv.Quote(prog.Module))
	return []byte(b.String())
}

func buildJSGoldenFallbackRunner(prog *ir.Program, vr *ir.VerifyResult, seed uint64, traces []*GoldenTrace) []byte {
	rawT, _ := json.Marshal(traces)
	return []byte(fmt.Sprintf(`// Generated by fari5app/harness P7 JS replay-vector verifier (/usr/bin/gjs -m)
const SEED = %dn;
const EXPECTED_INTERFACE_DIGEST = %s;
const GOLDEN = %s;
for (const g of GOLDEN) {
  if (g.version_pins && g.version_pins.interface_digest !== EXPECTED_INTERFACE_DIGEST) {
    throw new Error("interface digest mismatch");
  }
}
print(JSON.stringify({ module: %s, golden_count: GOLDEN.length, ok: true }));
`, seed, strconv.Quote(vr.InterfaceDigest), string(rawT), strconv.Quote(prog.Module)))
}

func buildOTPRunnerErl(
	prog *ir.Program,
	otpMod string,
	vr *ir.VerifyResult,
	expectations []evalCaseExpectation,
	traces []*GoldenTrace,
) []byte {
	runnerMod := otpMod + "_harness"
	var b strings.Builder
	fmt.Fprintf(&b, "%%%% Generated by fari5app/harness P7 OTP replay/test runner.\n")
	fmt.Fprintf(&b, "-module('%s').\n", runnerMod)
	b.WriteString("-export([run/0]).\n\n")
	b.WriteString("run() ->\n")
	fmt.Fprintf(&b, "    M = '%s',\n", otpMod)
	fmt.Fprintf(&b, "    IfDigest = M:interface_sha256(),\n")
	fmt.Fprintf(&b, "    PlanDigest = M:plan_sha256(),\n")
	fmt.Fprintf(&b, "    true = (IfDigest =:= <<%q>>),\n", vr.InterfaceDigest)
	fmt.Fprintf(&b, "    true = (PlanDigest =:= <<%q>>),\n", vr.PlanDigest)

	for _, exp := range expectations {
		fn := prog.LookupFunc(exp.tc.FnName)
		if fn == nil || !fn.Export || !fn.Effects.IsPure() {
			continue
		}
		erlArgs := make([]string, len(exp.tc.Args))
		for i, a := range exp.tc.Args {
			var pt *ir.Type
			if i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			erlArgs[i] = encodeErlTerm(prog, pt, a)
		}
		call := fmt.Sprintf("M:f_%s(%s)", exp.tc.FnName, strings.Join(erlArgs, ", "))
		if exp.errStr != "" {
			fmt.Fprintf(&b, "    (try %s of _ -> exit({expected_trap, %q}) catch _:_ -> ok end),\n", call, exp.tc.Name)
		} else {
			wantErl := encodeErlTerm(prog, fn.Return, exp.val)
			fmt.Fprintf(&b, "    Got_%s = %s,\n", sanitizeRunnerIdent(exp.tc.Name), call)
			fmt.Fprintf(&b, "    Want_%s = %s,\n", sanitizeRunnerIdent(exp.tc.Name), wantErl)
			fmt.Fprintf(&b, "    case Got_%s =:= Want_%s of\n", sanitizeRunnerIdent(exp.tc.Name), sanitizeRunnerIdent(exp.tc.Name))
			fmt.Fprintf(&b, "        true -> ok;\n")
			fmt.Fprintf(&b, "        false -> io:format(\"OTP_DIVERGENCE case=%s want=~p got=~p~n\", [Want_%s, Got_%s]), halt(2)\n",
				exp.tc.Name, sanitizeRunnerIdent(exp.tc.Name), sanitizeRunnerIdent(exp.tc.Name))
			b.WriteString("    end,\n")
		}
	}
	fmt.Fprintf(&b, "    io:format(\"OTP_HARNESS_OK module=%s cases=%d golden=%d~n\"),\n", otpMod, len(expectations), len(traces))
	b.WriteString("    halt(0).\n")
	return []byte(b.String())
}

// CanonicalJSONFromEval converts an eval.Value into our target-neutral canonical JSON object
// matching _canonPy / _canonJS / Go normalization so all 5 runtimes compare identically.
func CanonicalJSONFromEval(prog *ir.Program, t *ir.Type, v eval.Value) any {
	switch v.Kind {
	case eval.ValUnit:
		return map[string]any{"kind": "unit"}
	case eval.ValBool:
		return map[string]any{"kind": "bool", "v": v.BoolVal}
	case eval.ValInt:
		return map[string]any{"kind": "int", "v": strconv.FormatInt(v.IntVal, 10)}
	case eval.ValUInt:
		return map[string]any{"kind": "int", "v": strconv.FormatUint(v.UintVal, 10)}
	case eval.ValFloat64:
		return map[string]any{"kind": "float", "v": fmt.Sprintf("%g", v.FloatVal)}
	case eval.ValFixed:
		return map[string]any{"kind": "fixed", "v": strconv.FormatInt(v.IntVal, 10), "scale": v.Scale}
	case eval.ValTimestamp, eval.ValDuration:
		return map[string]any{"kind": "int", "v": strconv.FormatInt(v.IntVal, 10)}
	case eval.ValString:
		return map[string]any{"kind": "str", "v": v.StrVal}
	case eval.ValBytes:
		arr := make([]int, len(v.BytesVal))
		for i, by := range v.BytesVal {
			arr[i] = int(by)
		}
		return map[string]any{"kind": "bytes", "v": arr}
	case eval.ValSeq, eval.ValTuple:
		arr := make([]any, len(v.Elems))
		rt := resolveAliasProg(prog, t)
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil {
				if rt.Kind == ir.TypeSeq {
					et = rt.Elem
				} else if rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
					et = rt.Elems[i]
				}
			}
			arr[i] = CanonicalJSONFromEval(prog, et, el)
		}
		return map[string]any{"kind": "seq", "v": arr}
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return map[string]any{"kind": "option", "some": false}
		}
		var et *ir.Type
		if rt := resolveAliasProg(prog, t); rt != nil {
			et = rt.Elem
		}
		return map[string]any{"kind": "option", "some": true, "v": CanonicalJSONFromEval(prog, et, *v.Inner)}
	case eval.ValResult:
		rt := resolveAliasProg(prog, t)
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			return map[string]any{"kind": "result", "ok": true, "v": CanonicalJSONFromEval(prog, okT, *v.Inner)}
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		return map[string]any{"kind": "result", "ok": false, "v": CanonicalJSONFromEval(prog, errT, errV)}
	case eval.ValRecord:
		fields := make(map[string]any, len(v.Fields))
		rt := resolveAliasProg(prog, t)
		for _, f := range v.Fields {
			fields[f.Name] = CanonicalJSONFromEval(prog, lookupFieldType(rt, f.Name), f.Value)
		}
		return map[string]any{"kind": "record", "fields": fields}
	case eval.ValChoice:
		fields := make(map[string]any, len(v.Fields))
		rt := resolveAliasProg(prog, t)
		for _, f := range v.Fields {
			fields[f.Name] = CanonicalJSONFromEval(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value)
		}
		return map[string]any{"kind": "choice", "tag": v.Variant, "fields": fields}
	default:
		return map[string]any{"kind": "other", "v": v.String()}
	}
}

// CanonicalDigest returns the deterministic SHA-256 hex digest of a canonicalized value object.
func CanonicalDigest(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func resolveAliasProg(prog *ir.Program, t *ir.Type) *ir.Type {
	if prog == nil || t == nil {
		return t
	}
	seen := map[string]bool{}
	cur := t
	for cur != nil && cur.Kind == ir.TypeNamed {
		if seen[cur.Name] {
			return cur
		}
		seen[cur.Name] = true
		td := prog.LookupType(cur.Name)
		if td == nil || td.Body == nil {
			return cur
		}
		cur = td.Body
	}
	return cur
}

func lookupFieldType(rt *ir.Type, name string) *ir.Type {
	if rt == nil || rt.Kind != ir.TypeRecord {
		return nil
	}
	for _, f := range rt.Fields {
		if f.Name == name {
			return f.Type
		}
	}
	return nil
}

func lookupVariantFieldType(rt *ir.Type, variant, field string) *ir.Type {
	if rt == nil || rt.Kind != ir.TypeChoice {
		return nil
	}
	for _, vr := range rt.Variants {
		if vr.Name == variant {
			for _, f := range vr.Fields {
				if f.Name == field {
					return f.Type
				}
			}
		}
	}
	return nil
}

func encodeGoLiteral(prog *ir.Program, t *ir.Type, v eval.Value) string {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "F5Unit{}"
	case eval.ValBool:
		if v.BoolVal {
			return "true"
		}
		return "false"
	case eval.ValInt:
		goT := goScalarTypeName(rt, v.Width)
		return fmt.Sprintf("%s(%d)", goT, v.IntVal)
	case eval.ValUInt:
		goT := goScalarTypeName(rt, v.Width)
		return fmt.Sprintf("%s(%d)", goT, v.UintVal)
	case eval.ValString:
		return strconv.Quote(v.StrVal)
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("%d", by)
		}
		return "[]byte{" + strings.Join(parts, ", ") + "}"
	case eval.ValSeq:
		elemGo := "int64"
		var et *ir.Type
		if rt != nil && rt.Elem != nil {
			et = rt.Elem
			elemGo = goTypeExpr(prog, et)
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			elems[i] = encodeGoLiteral(prog, et, el)
		}
		return fmt.Sprintf("[]%s{%s}", elemGo, strings.Join(elems, ", "))
	case eval.ValTuple:
		if len(v.Elems) == 0 {
			return "F5Unit{}"
		}
		var typeArgs, fields []string
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil && i < len(rt.Elems) {
				et = rt.Elems[i]
			} else {
				et = irTypeOfValue(el)
			}
			typeArgs = append(typeArgs, goTypeExpr(prog, et))
			fields = append(fields, fmt.Sprintf("F%d: %s", i, encodeGoLiteral(prog, et, el)))
		}
		return fmt.Sprintf("F5Tuple%d[%s]{%s}", len(v.Elems), strings.Join(typeArgs, ", "), strings.Join(fields, ", "))
	case eval.ValOption:
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		if et == nil && v.Inner != nil {
			et = irTypeOfValue(*v.Inner)
		}
		if et == nil {
			et = ir.TInt64()
		}
		if !v.IsSome || v.Inner == nil {
			return fmt.Sprintf("F5Option[%s]{Some: false}", goTypeExpr(prog, et))
		}
		return fmt.Sprintf("F5Option[%s]{Some: true, Val: %s}", goTypeExpr(prog, et), encodeGoLiteral(prog, et, *v.Inner))
	case eval.ValResult:
		var okT, errT *ir.Type
		if rt != nil {
			okT, errT = rt.Elem, rt.Err
		}
		if okT == nil {
			okT = ir.TInt64()
		}
		if errT == nil {
			errT = ir.TUtf8(0, 64)
		}
		if v.IsOk && v.Inner != nil {
			return fmt.Sprintf("F5Result[%s, %s]{Ok: true, Val: %s}", goTypeExpr(prog, okT), goTypeExpr(prog, errT), encodeGoLiteral(prog, okT, *v.Inner))
		}
		var inner eval.Value
		if v.Inner != nil {
			inner = *v.Inner
		}
		return fmt.Sprintf("F5Result[%s, %s]{Ok: false, Err: %s}", goTypeExpr(prog, okT), goTypeExpr(prog, errT), encodeGoLiteral(prog, errT, inner))
	case eval.ValRecord:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		fields := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			fields[i] = fmt.Sprintf("%s: %s", goExportedIdent(f.Name), encodeGoLiteral(prog, lookupFieldType(rt, f.Name), f.Value))
		}
		return fmt.Sprintf("%s{%s}", goExportedIdent(tName), strings.Join(fields, ", "))
	case eval.ValChoice:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		goTName := goExportedIdent(tName)
		vCtor := goExportedIdent(v.Variant)
		if len(v.Fields) == 0 {
			return fmt.Sprintf("%s_%s()", goTName, vCtor)
		}
		var args []string
		if rt != nil && rt.Kind == ir.TypeChoice {
			for _, vr := range rt.Variants {
				if vr.Name == v.Variant {
					for _, vf := range vr.Fields {
						val := lookupNamedFieldVal(v.Fields, vf.Name)
						args = append(args, encodeGoLiteral(prog, vf.Type, val))
					}
					break
				}
			}
		}
		if len(args) == 0 {
			for _, f := range v.Fields {
				args = append(args, encodeGoLiteral(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value))
			}
		}
		return fmt.Sprintf("%s_%s(%s)", goTName, vCtor, strings.Join(args, ", "))
	default:
		return "F5Unit{}"
	}
}

func goTypeExpr(prog *ir.Program, t *ir.Type) string {
	if t == nil {
		return "F5Unit"
	}
	if t.Kind == ir.TypeNamed {
		td := prog.LookupType(t.Name)
		if td != nil && td.Body != nil && (td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice || td.Opaque) {
			return goExportedIdent(t.Name)
		}
		if td != nil && td.Body != nil {
			return goTypeExpr(prog, td.Body)
		}
	}
	switch t.Kind {
	case ir.TypeUnit:
		return "F5Unit"
	case ir.TypeBool:
		return "bool"
	case ir.TypeInt8:
		return "int8"
	case ir.TypeInt16:
		return "int16"
	case ir.TypeInt32:
		return "int32"
	case ir.TypeInt64:
		return "int64"
	case ir.TypeUInt8:
		return "uint8"
	case ir.TypeUInt16:
		return "uint16"
	case ir.TypeUInt32:
		return "uint32"
	case ir.TypeUInt64:
		return "uint64"
	case ir.TypeFloat64:
		return "float64"
	case ir.TypeUtf8:
		return "string"
	case ir.TypeBytes:
		return "[]byte"
	case ir.TypeSeq:
		return "[]" + goTypeExpr(prog, t.Elem)
	case ir.TypeOption:
		return "F5Option[" + goTypeExpr(prog, t.Elem) + "]"
	case ir.TypeResult:
		return fmt.Sprintf("F5Result[%s, %s]", goTypeExpr(prog, t.Elem), goTypeExpr(prog, t.Err))
	case ir.TypeTuple:
		if len(t.Elems) == 0 {
			return "F5Unit"
		}
		if len(t.Elems) == 1 {
			return goTypeExpr(prog, t.Elems[0])
		}
		parts := make([]string, len(t.Elems))
		for i, el := range t.Elems {
			parts[i] = goTypeExpr(prog, el)
		}
		return fmt.Sprintf("F5Tuple%d[%s]", len(t.Elems), strings.Join(parts, ", "))
	default:
		return goExportedIdent(t.Name)
	}
}

func goScalarTypeName(rt *ir.Type, fallback ir.TypeKind) string {
	k := fallback
	if rt != nil && rt.Kind != "" {
		k = rt.Kind
	}
	switch k {
	case ir.TypeInt8:
		return "int8"
	case ir.TypeInt16:
		return "int16"
	case ir.TypeInt32:
		return "int32"
	case ir.TypeInt64:
		return "int64"
	case ir.TypeUInt8:
		return "uint8"
	case ir.TypeUInt16:
		return "uint16"
	case ir.TypeUInt32:
		return "uint32"
	case ir.TypeUInt64:
		return "uint64"
	default:
		return "int64"
	}
}

func encodePyExpr(prog *ir.Program, t *ir.Type, v eval.Value) string {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "None"
	case eval.ValBool:
		if v.BoolVal {
			return "True"
		}
		return "False"
	case eval.ValInt:
		return strconv.FormatInt(v.IntVal, 10)
	case eval.ValUInt:
		return strconv.FormatUint(v.UintVal, 10)
	case eval.ValString:
		return strconv.Quote(v.StrVal)
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("\\x%02x", by)
		}
		return "b\"" + strings.Join(parts, "") + "\""
	case eval.ValSeq:
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			elems[i] = encodePyExpr(prog, et, el)
		}
		return "[" + strings.Join(elems, ", ") + "]"
	case eval.ValTuple:
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil && i < len(rt.Elems) {
				et = rt.Elems[i]
			}
			elems[i] = encodePyExpr(prog, et, el)
		}
		if len(elems) == 1 {
			return "(" + elems[0] + ",)"
		}
		return "(" + strings.Join(elems, ", ") + ")"
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return "M.FariNone()"
		}
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		return fmt.Sprintf("M.FariSome(%s)", encodePyExpr(prog, et, *v.Inner))
	case eval.ValResult:
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			return fmt.Sprintf("M.FariOk(%s)", encodePyExpr(prog, okT, *v.Inner))
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		return fmt.Sprintf("M.FariErr(%s)", encodePyExpr(prog, errT, errV))
	case eval.ValRecord:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		args := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			args[i] = fmt.Sprintf("%s=%s", f.Name, encodePyExpr(prog, lookupFieldType(rt, f.Name), f.Value))
		}
		return fmt.Sprintf("M.%s(%s)", tName, strings.Join(args, ", "))
	case eval.ValChoice:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		args := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			args[i] = fmt.Sprintf("%s=%s", f.Name, encodePyExpr(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value))
		}
		return fmt.Sprintf("M.%s_%s(%s)", tName, v.Variant, strings.Join(args, ", "))
	default:
		return "None"
	}
}

func encodeJSExpr(prog *ir.Program, t *ir.Type, v eval.Value) string {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "null"
	case eval.ValBool:
		if v.BoolVal {
			return "true"
		}
		return "false"
	case eval.ValInt:
		if (rt != nil && rt.Kind == ir.TypeInt64) || v.Width == ir.TypeInt64 {
			return strconv.FormatInt(v.IntVal, 10) + "n"
		}
		return strconv.FormatInt(v.IntVal, 10)
	case eval.ValUInt:
		if (rt != nil && rt.Kind == ir.TypeUInt64) || v.Width == ir.TypeUInt64 {
			return strconv.FormatUint(v.UintVal, 10) + "n"
		}
		return strconv.FormatUint(v.UintVal, 10)
	case eval.ValString:
		return strconv.Quote(v.StrVal)
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("%d", by)
		}
		return "new Uint8Array([" + strings.Join(parts, ", ") + "])"
	case eval.ValSeq, eval.ValTuple:
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil {
				if rt.Kind == ir.TypeSeq {
					et = rt.Elem
				} else if rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
					et = rt.Elems[i]
				}
			}
			elems[i] = encodeJSExpr(prog, et, el)
		}
		return "[" + strings.Join(elems, ", ") + "]"
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return `{ tag: "none" }`
		}
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		return fmt.Sprintf(`{ tag: "some", value: %s }`, encodeJSExpr(prog, et, *v.Inner))
	case eval.ValResult:
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			return fmt.Sprintf(`{ ok: true, value: %s }`, encodeJSExpr(prog, okT, *v.Inner))
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		return fmt.Sprintf(`{ ok: false, error: %s }`, encodeJSExpr(prog, errT, errV))
	case eval.ValRecord:
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = fmt.Sprintf("%s: %s", f.Name, encodeJSExpr(prog, lookupFieldType(rt, f.Name), f.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case eval.ValChoice:
		parts := []string{fmt.Sprintf("tag: %s", strconv.Quote(v.Variant))}
		for _, f := range v.Fields {
			parts = append(parts, fmt.Sprintf("%s: %s", f.Name, encodeJSExpr(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value)))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return "null"
	}
}

func encodeErlTerm(prog *ir.Program, t *ir.Type, v eval.Value) string {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "ok"
	case eval.ValBool:
		if v.BoolVal {
			return "true"
		}
		return "false"
	case eval.ValInt:
		return strconv.FormatInt(v.IntVal, 10)
	case eval.ValUInt:
		return strconv.FormatUint(v.UintVal, 10)
	case eval.ValString:
		return "<<" + strconv.Quote(v.StrVal) + "/utf8>>"
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("%d", by)
		}
		return "<<" + strings.Join(parts, ",") + ">>"
	case eval.ValSeq:
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			elems[i] = encodeErlTerm(prog, et, el)
		}
		return "[" + strings.Join(elems, ", ") + "]"
	case eval.ValTuple:
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil && i < len(rt.Elems) {
				et = rt.Elems[i]
			}
			elems[i] = encodeErlTerm(prog, et, el)
		}
		return "{" + strings.Join(elems, ", ") + "}"
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return "none"
		}
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		return fmt.Sprintf("{some, %s}", encodeErlTerm(prog, et, *v.Inner))
	case eval.ValResult:
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			return fmt.Sprintf("{ok, %s}", encodeErlTerm(prog, okT, *v.Inner))
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		return fmt.Sprintf("{err, %s}", encodeErlTerm(prog, errT, errV))
	case eval.ValRecord:
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = fmt.Sprintf("'%s' => %s", f.Name, encodeErlTerm(prog, lookupFieldType(rt, f.Name), f.Value))
		}
		return "#{" + strings.Join(parts, ", ") + "}"
	case eval.ValChoice:
		if len(v.Fields) == 0 {
			return "'" + v.Variant + "'"
		}
		parts := []string{"'" + v.Variant + "'"}
		for _, f := range v.Fields {
			parts = append(parts, encodeErlTerm(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return "ok"
	}
}

func goExportedIdent(name string) string {
	if name == "" {
		return "X"
	}
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(parts) == 0 {
		return "X"
	}
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		runes := []rune(p)
		if b.Len() == 0 && !unicode.IsLetter(runes[0]) {
			b.WriteByte('X')
		}
		if unicode.IsLetter(runes[0]) {
			runes[0] = unicode.ToUpper(runes[0])
		}
		b.WriteString(string(runes))
	}
	out := b.String()
	if out == "" {
		return "X"
	}
	if !unicode.IsUpper([]rune(out)[0]) {
		out = "X" + out
	}
	sort.Slice(parts, func(i, j int) bool { return false }) // no-op to keep sort import used cleanly if needed
	return out
}

func toSafeFrag(name string) string {
	if name == "" {
		return "anon"
	}
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func sanitizeRunnerIdent(name string) string {
	return strings.ReplaceAll(toSafeFrag(name), "-", "_")
}

func lookupNamedFieldVal(fields []eval.NamedValue, name string) eval.Value {
	for _, f := range fields {
		if f.Name == name {
			return f.Value
		}
	}
	return eval.UnitVal()
}
