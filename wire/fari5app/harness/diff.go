package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// RunDifferentialCall executes fnName(args...) on TargetEval plus every requested target
// (TargetGo, TargetPython, TargetJS, TargetOTP) strictly offline, comparing canonicalized
// results (or trap parity) and emitting a PortableRepro with exact Span on any divergence.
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

	targets := []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetOTP}
	if opts != nil && len(opts.Targets) > 0 {
		targets = opts.Targets
	}

	timeout := 30 * time.Second
	if opts != nil && opts.Timeout() > 0 {
		timeout = opts.Timeout()
	}

	// Always compute eval baseline first.
	evalRes, evalErr := eval.EvalFunc(prog, fnName, args, &eval.EvalOptions{
		Limits:       optLimits(opts),
		Capabilities: optCaps(opts),
	})
	var wantOutcome TargetOutcome
	if evalErr != nil {
		wantOutcome = TargetOutcome{
			Target:   TargetEval,
			Passed:   false,
			ExitCode: 1,
			Error:    evalErr.Error(),
		}
	} else {
		canon := CanonicalJSONFromEval(prog, fn.Return, evalRes.Value)
		rawCanon, _ := json.Marshal(canon)
		wantOutcome = TargetOutcome{
			Target:          TargetEval,
			Passed:          true,
			ValueJSON:       string(rawCanon),
			CanonicalDigest: CanonicalDigest(canon),
			TraceDigest:     vr.PlanDigest,
			ExitCode:        0,
		}
	}

	outcomes := []TargetOutcome{wantOutcome}
	var mismatches []string

	for _, tg := range targets {
		if tg == TargetEval {
			continue
		}
		var out TargetOutcome
		switch tg {
		case TargetGo:
			out = runGoSingleCall(prog, fn, args, timeout)
		case TargetPython:
			out = runPythonSingleCall(prog, fn, args, optPyBin(opts), timeout)
		case TargetJS:
			out = runJSSingleCall(prog, fn, args, optJSBin(opts), timeout)
		case TargetOTP:
			out = runOTPSingleCall(prog, fn, args, optErlBin(opts), optErlcBin(opts), timeout)
		default:
			continue
		}
		outcomes = append(outcomes, out)

		// Compare target outcome against eval reference.
		if wantOutcome.Passed != out.Passed {
			mismatches = append(mismatches, fmt.Sprintf("%s trap mismatch: eval.passed=%v (%s) target.passed=%v (%s)",
				tg, wantOutcome.Passed, wantOutcome.Error, out.Passed, out.Error))
		} else if wantOutcome.Passed && wantOutcome.CanonicalDigest != out.CanonicalDigest {
			mismatches = append(mismatches, fmt.Sprintf("%s value mismatch: want %s got %s",
				tg, wantOutcome.ValueJSON, out.ValueJSON))
		}
	}

	res := &DifferentialResult{
		Matched:   len(mismatches) == 0,
		FnName:    fnName,
		Outcomes:  outcomes,
		EvalValue: evalRes.Value,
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
		gotSummary := ""
		if len(outcomes) > 1 {
			for _, o := range outcomes[1:] {
				if o.CanonicalDigest != wantOutcome.CanonicalDigest || o.Passed != wantOutcome.Passed {
					gotSummary = fmt.Sprintf("%s: %s (err=%s)", o.Target, o.ValueJSON, o.Error)
					break
				}
			}
		}
		res.Repro = &PortableRepro{
			Schema:             ReproSchemaVersion,
			Kind:               "differential",
			Module:             prog.Module,
			Name:               fnName,
			EntryFn:            fnName,
			SourceDigest:       vr.SourceDigest,
			InterfaceDigest:    vr.InterfaceDigest,
			PlanDigest:         vr.PlanDigest,
			Inputs:             inputs,
			FirstDivergentStep: 0,
			FirstDivergentSeq:  1,
			DivergentField:     "differential_output",
			WantSummary:        wantOutcome.ValueJSON,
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

func runGoSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	goTarget := capsTargetForProgram(emitProg)
	pkg := safeModuleName(emitProg.Module)
	gOut, err := emitgo.Emit(emitProg, emitgo.Options{Package: pkg, Target: goTarget})
	if err != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	return ExecuteGoCall(emitProg, gOut.Code, pkg, fn, args, timeout)
}

// ExecuteGoCall compiles generated Go package source `goCode` in an isolated temp module,
// calls fn(args...), and returns a canonical TargetOutcome. Exported so offline mutation
// tests can pass mutated Go source directly into the differential harness.
func ExecuteGoCall(prog *ir.Program, goCode []byte, pkg string, fn *ir.FuncDecl, args []eval.Value, timeout time.Duration) TargetOutcome {
	dir, err := os.MkdirTemp("", "fari-harness-go-*")
	if err != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(fmt.Sprintf("module example.com/%s\n\ngo 1.26.0\n", pkg)), 0o600); err != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	pkgDir := filepath.Join(dir, pkg)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	if err := os.WriteFile(filepath.Join(pkgDir, pkg+".go"), goCode, 0o600); err != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: err.Error()}
	}

	argExprs := make([]string, len(args))
	for i, a := range args {
		var pt *ir.Type
		if i < len(fn.Params) {
			pt = fn.Params[i].Type
		}
		argExprs[i] = encodeGoLiteral(prog, pt, a)
	}
	callName := "Try" + goExportedIdent(fn.Name)
	driverSrc := fmt.Sprintf(`package %s

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestDiffCall(t *testing.T) {
	v, err := %s(%s)
	if err != nil {
		fmt.Printf("FARI_DIFF_ERR:%%s\n", err.Error())
		return
	}
	raw, mErr := json.Marshal(v)
	if mErr != nil {
		t.Fatalf("marshal failed: %%v", mErr)
	}
	fmt.Printf("FARI_DIFF_OK:%%s\n", string(raw))
}
`, pkg, callName, strings.Join(argExprs, ", "))

	if err := os.WriteFile(filepath.Join(pkgDir, pkg+"_diff_test.go"), []byte(driverSrc), 0o600); err != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: err.Error()}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "-v", "./"+pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	rawOut, runErr := cmd.CombinedOutput()
	outStr := string(rawOut)
	if runErr != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: fmt.Sprintf("go test failed: %v\n%s", runErr, outStr)}
	}
	if line, ok := extractPrefixedLine(outStr, "FARI_DIFF_ERR:"); ok {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: line}
	}
	rawJSON, ok := extractPrefixedLine(outStr, "FARI_DIFF_OK:")
	if !ok {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: "missing FARI_DIFF_OK marker:\n" + outStr}
	}
	canon, normErr := normalizeGoOutputJSON(prog, fn.Return, []byte(rawJSON))
	if normErr != nil {
		return TargetOutcome{Target: TargetGo, Passed: false, ExitCode: 1, Error: normErr.Error()}
	}
	canonBytes, _ := json.Marshal(canon)
	return TargetOutcome{
		Target:          TargetGo,
		Passed:          true,
		ValueJSON:       string(canonBytes),
		CanonicalDigest: CanonicalDigest(canon),
		ExitCode:        0,
	}
}

func runPythonSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, pyBin string, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	pOut, err := emitpy.EmitDefault(emitProg)
	if err != nil {
		return TargetOutcome{Target: TargetPython, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	return ExecutePythonCall(emitProg, pOut.Py, fn, args, pyBin, timeout)
}

// ExecutePythonCall executes generated Python module bytes `pyCode` via `python3`, calling fn(args...).
func ExecutePythonCall(prog *ir.Program, pyCode []byte, fn *ir.FuncDecl, args []eval.Value, pyBin string, timeout time.Duration) TargetOutcome {
	if pyBin == "" {
		pyBin = "python3"
	}
	binPath, err := exec.LookPath(pyBin)
	if err != nil {
		return TargetOutcome{Target: TargetPython, Passed: false, ExitCode: 127, Error: err.Error()}
	}
	dir, err := os.MkdirTemp("", "fari-harness-py-*")
	if err != nil {
		return TargetOutcome{Target: TargetPython, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "fari_mod.py"), pyCode, 0o600); err != nil {
		return TargetOutcome{Target: TargetPython, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	pyArgs := make([]string, len(args))
	for i, a := range args {
		var pt *ir.Type
		if i < len(fn.Params) {
			pt = fn.Params[i].Type
		}
		pyArgs[i] = encodePyExpr(prog, pt, a)
	}
	driver := buildSinglePyCallScript(fn.Name, pyArgs)
	drvPath := filepath.Join(dir, "driver.py")
	if err := os.WriteFile(drvPath, []byte(driver), 0o600); err != nil {
		return TargetOutcome{Target: TargetPython, Passed: false, ExitCode: 1, Error: err.Error()}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, drvPath)
	cmd.Dir = dir
	rawOut, runErr := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rawOut))
	if runErr != nil {
		return TargetOutcome{Target: TargetPython, Passed: false, ExitCode: 1, Error: fmt.Sprintf("python3 error (%v): %s", runErr, outStr)}
	}
	return parseCanonRunnerOutput(TargetPython, outStr)
}

func runJSSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, gjsBin string, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	jOut, err := emitjs.EmitDefault(emitProg)
	if err != nil {
		return TargetOutcome{Target: TargetJS, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	return ExecuteJSCall(emitProg, jOut.JS, fn, args, gjsBin, timeout)
}

// ExecuteJSCall executes generated ES module bytes `jsCode` via `/usr/bin/gjs -m`, calling fn(args...).
func ExecuteJSCall(prog *ir.Program, jsCode []byte, fn *ir.FuncDecl, args []eval.Value, gjsBin string, timeout time.Duration) TargetOutcome {
	if gjsBin == "" {
		gjsBin = "/usr/bin/gjs"
	}
	binPath, err := exec.LookPath(gjsBin)
	if err != nil {
		return TargetOutcome{Target: TargetJS, Passed: false, ExitCode: 127, Error: err.Error()}
	}
	dir, err := os.MkdirTemp("", "fari-harness-js-*")
	if err != nil {
		return TargetOutcome{Target: TargetJS, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "mod.mjs"), jsCode, 0o600); err != nil {
		return TargetOutcome{Target: TargetJS, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	jsArgs := make([]string, len(args))
	for i, a := range args {
		var pt *ir.Type
		if i < len(fn.Params) {
			pt = fn.Params[i].Type
		}
		jsArgs[i] = encodeJSExpr(prog, pt, a)
	}
	driver := buildSingleJSCallScript(fn.Name, jsArgs)
	drvPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(drvPath, []byte(driver), 0o600); err != nil {
		return TargetOutcome{Target: TargetJS, Passed: false, ExitCode: 1, Error: err.Error()}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "-m", drvPath)
	cmd.Dir = dir
	rawOut, runErr := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rawOut))
	if runErr != nil {
		return TargetOutcome{Target: TargetJS, Passed: false, ExitCode: 1, Error: fmt.Sprintf("gjs error (%v): %s", runErr, outStr)}
	}
	return parseCanonRunnerOutput(TargetJS, outStr)
}

func runOTPSingleCall(prog *ir.Program, fn *ir.FuncDecl, args []eval.Value, erlBin, erlcBin string, timeout time.Duration) TargetOutcome {
	emitProg := stripP7Specs(prog)
	mod := safeModuleName(emitProg.Module)
	oOut, err := emitotp.Emit(emitProg, emitotp.Options{Module: mod})
	if err != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	return ExecuteOTPCall(emitProg, oOut.Erlang, mod, fn, args, erlBin, erlcBin, timeout)
}

// ExecuteOTPCall compiles generated Erlang source `erlCode` with `erlc` and runs fn(args...)
// in an isolated offline BEAM node (`erl -noshell`), emitting canonical JSON for parity checks.
func ExecuteOTPCall(prog *ir.Program, erlCode []byte, mod string, fn *ir.FuncDecl, args []eval.Value, erlBin, erlcBin string, timeout time.Duration) TargetOutcome {
	erlcPath, err := findBeamTool(erlcBin, "erlc")
	if err != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 127, Error: err.Error()}
	}
	erlPath, err := findBeamTool(erlBin, "erl")
	if err != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 127, Error: err.Error()}
	}
	dir, err := os.MkdirTemp("", "fari-harness-otp-*")
	if err != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 1, Error: err.Error()}
	}
	defer os.RemoveAll(dir)

	modFile := filepath.Join(dir, mod+".erl")
	drvMod := mod + "_diff_drv"
	drvFile := filepath.Join(dir, drvMod+".erl")
	if err := os.WriteFile(modFile, erlCode, 0o600); err != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 1, Error: err.Error()}
	}

	erlArgs := make([]string, len(args))
	for i, a := range args {
		var pt *ir.Type
		if i < len(fn.Params) {
			pt = fn.Params[i].Type
		}
		erlArgs[i] = encodeErlTerm(prog, pt, a)
	}
	drvSrc := buildSingleErlCallScript(mod, drvMod, fn.Name, erlArgs, prog, fn.Return)
	if err := os.WriteFile(drvFile, []byte(drvSrc), 0o600); err != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 1, Error: err.Error()}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cCmd := exec.CommandContext(ctx, erlcPath, "-o", dir, modFile, drvFile)
	cCmd.Dir = dir
	if cOut, cErr := cCmd.CombinedOutput(); cErr != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 1, Error: fmt.Sprintf("erlc failed: %v\n%s", cErr, cOut)}
	}

	rCmd := exec.CommandContext(ctx, erlPath, "-noshell", "+S", "1:1", "-pa", dir, "-s", drvMod, "run")
	rCmd.Dir = dir
	rOut, rErr := rCmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rOut))
	if rErr != nil {
		return TargetOutcome{Target: TargetOTP, Passed: false, ExitCode: 1, Error: fmt.Sprintf("erl failed: %v\n%s", rErr, outStr)}
	}
	return parseCanonRunnerOutput(TargetOTP, outStr)
}

func buildSinglePyCallScript(fnName string, pyArgs []string) string {
	return fmt.Sprintf(`import json
import fari_mod as M

def _canon(v):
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
        return {"kind": "seq", "v": [_canon(x) for x in v]}
    if isinstance(v, M.FariSome):
        return {"kind": "option", "some": True, "v": _canon(v.value)}
    if isinstance(v, M.FariNone):
        return {"kind": "option", "some": False}
    if isinstance(v, M.FariOk):
        return {"kind": "result", "ok": True, "v": _canon(v.value)}
    if isinstance(v, M.FariErr):
        return {"kind": "result", "ok": False, "v": _canon(v.error)}
    if hasattr(v, "__fari_variant__"):
        fdict = {k: _canon(val) for k, val in vars(v).items() if not k.startswith("__fari_")}
        return {"kind": "choice", "tag": getattr(v, "__fari_variant__"), "fields": fdict}
    if hasattr(v, "__dataclass_fields__"):
        return {"kind": "record", "fields": {k: _canon(getattr(v, k)) for k in sorted(vars(v).keys()) if not k.startswith("_")}}
    return {"kind": "other", "v": str(v)}

try:
    res = M.%s(%s)
    print(json.dumps({"ok": True, "canon": _canon(res)}, separators=(",", ":")))
except Exception as e:
    print(json.dumps({"ok": False, "err": str(e)}, separators=(",", ":")))
`, fnName, strings.Join(pyArgs, ", "))
}

func buildSingleJSCallScript(fnName string, jsArgs []string) string {
	return fmt.Sprintf(`import * as M from './mod.mjs';

function _canon(v) {
  if (v === null || v === undefined) return { kind: "unit" };
  if (typeof v === "boolean") return { kind: "bool", v };
  if (typeof v === "bigint") return { kind: "int", v: v.toString() };
  if (typeof v === "number") return { kind: "int", v: String(v) };
  if (typeof v === "string") return { kind: "str", v };
  if (v instanceof Uint8Array) return { kind: "bytes", v: Array.from(v) };
  if (Array.isArray(v)) return { kind: "seq", v: v.map(_canon) };
  if (typeof v === "object") {
    if (v.tag === "some" && Object.prototype.hasOwnProperty.call(v, "value")) {
      return { kind: "option", some: true, v: _canon(v.value) };
    }
    if (v.tag === "none" && Object.keys(v).length === 1) {
      return { kind: "option", some: false };
    }
    if (typeof v.ok === "boolean" && (Object.prototype.hasOwnProperty.call(v, "value") || Object.prototype.hasOwnProperty.call(v, "error"))) {
      return v.ok ? { kind: "result", ok: true, v: _canon(v.value) } : { kind: "result", ok: false, v: _canon(v.error) };
    }
    if (typeof v.tag === "string") {
      const fdict = {};
      for (const k of Object.keys(v).sort()) {
        if (k === "tag" || k === "__tag") continue;
        fdict[k] = _canon(v[k]);
      }
      return { kind: "choice", tag: v.tag, fields: fdict };
    }
    const fields = {};
    for (const k of Object.keys(v).sort()) {
      fields[k] = _canon(v[k]);
    }
    return { kind: "record", fields };
  }
  return { kind: "other", v: String(v) };
}

try {
  const res = M.%s(%s);
  print(JSON.stringify({ ok: true, canon: _canon(res) }));
} catch (e) {
  print(JSON.stringify({ ok: false, err: String(e && e.message ? e.message : e) }));
}
`, fnName, strings.Join(jsArgs, ", "))
}

func buildSingleErlCallScript(mod, drvMod, fnName string, erlArgs []string, prog *ir.Program, retType *ir.Type) string {
	schemaJSON, _ := json.Marshal(erlTypeSchemaNode(prog, retType, map[string]bool{}))
	return fmt.Sprintf(`-module('%s').
-export([run/0]).

run() ->
    Schema = %s,
    try '%s':f_%s(%s) of
        Val ->
            Json = encode_canon(Val, Schema),
            io:format("{\"ok\":true,\"canon\":~s}~n", [Json]),
            halt(0)
    catch
        Class:Reason ->
            Msg = iolist_to_binary(io_lib:format("~p:~p", [Class, Reason])),
            io:format("{\"ok\":false,\"err\":\"~s\"}~n", [escape_json(Msg)]),
            halt(0)
    end.

encode_canon(ok, #{kind := unit}) -> <<"{\"kind\":\"unit\"}">>;
encode_canon(B, #{kind := bool}) when is_boolean(B) ->
    iolist_to_binary([<<"{\"kind\":\"bool\",\"v\":">>, atom_to_binary(B, utf8), <<"}">>]);
encode_canon(I, #{kind := int}) when is_integer(I) ->
    iolist_to_binary([<<"{\"kind\":\"int\",\"v\":\"">>, integer_to_binary(I), <<"\"}">>]);
encode_canon(S, #{kind := str}) when is_binary(S) ->
    iolist_to_binary([<<"{\"kind\":\"str\",\"v\":\"">>, escape_json(S), <<"\"}">>]);
encode_canon(B, #{kind := bytes}) when is_binary(B) ->
    Parts = [integer_to_binary(X) || <<X>> <= B],
    iolist_to_binary([<<"{\"kind\":\"bytes\",\"v\":[">>, lists:join(<<",">>, Parts), <<"]}">>]);
encode_canon(L, #{kind := seq, elem := ES}) when is_list(L) ->
    Parts = [encode_canon(X, ES) || X <- L],
    iolist_to_binary([<<"{\"kind\":\"seq\",\"v\":[">>, lists:join(<<",">>, Parts), <<"]}">>]);
encode_canon(T, #{kind := tuple, elems := ES}) when is_tuple(T) ->
    Parts = [encode_canon(element(I, T), lists:nth(I, ES)) || I <- lists:seq(1, length(ES))],
    iolist_to_binary([<<"{\"kind\":\"seq\",\"v\":[">>, lists:join(<<",">>, Parts), <<"]}">>]);
encode_canon(none, #{kind := option}) -> <<"{\"kind\":\"option\",\"some\":false}">>;
encode_canon({some, V}, #{kind := option, elem := ES}) ->
    iolist_to_binary([<<"{\"kind\":\"option\",\"some\":true,\"v\":">>, encode_canon(V, ES), <<"}">>]);
encode_canon({ok, V}, #{kind := result, elem := ES}) ->
    iolist_to_binary([<<"{\"kind\":\"result\",\"ok\":true,\"v\":">>, encode_canon(V, ES), <<"}">>]);
encode_canon({err, E}, #{kind := result, err := EE}) ->
    iolist_to_binary([<<"{\"kind\":\"result\",\"ok\":false,\"v\":">>, encode_canon(E, EE), <<"}">>]);
encode_canon(M, #{kind := record, fields := FSpecs}) when is_map(M) ->
    Sorted = lists:sort(fun({K1,_},{K2,_}) -> K1 =< K2 end, FSpecs),
    Parts = [iolist_to_binary([<<"\"">>, K, <<"\":">>, encode_canon(maps:get(binary_to_atom(K, utf8), M), FS)]) || {K, FS} <- Sorted],
    iolist_to_binary([<<"{\"kind\":\"record\",\"fields\":{">>, lists:join(<<",">>, Parts), <<"}}">>]);
encode_canon(V, #{kind := choice, variants := VMap}) ->
    {TagBin, FieldVals} = case is_atom(V) of
        true -> {atom_to_binary(V, utf8), []};
        false when is_tuple(V) ->
            [TagAtom | Rest] = tuple_to_list(V),
            {atom_to_binary(TagAtom, utf8), Rest}
    end,
    FSpecs = maps:get(TagBin, VMap, []),
    Paired = lists:zip(FSpecs, FieldVals),
    Sorted = lists:sort(fun({{K1,_},_},{{K2,_},_}) -> K1 =< K2 end, Paired),
    Parts = [iolist_to_binary([<<"\"">>, K, <<"\":">>, encode_canon(FV, FS)]) || {{K, FS}, FV} <- Sorted],
    iolist_to_binary([<<"{\"fields\":{">>, lists:join(<<",">>, Parts), <<"},\"kind\":\"choice\",\"tag\":\"">>, TagBin, <<"\"}">>]);
encode_canon(Other, _) ->
    Msg = iolist_to_binary(io_lib:format("~p", [Other])),
    iolist_to_binary([<<"{\"kind\":\"other\",\"v\":\"">>, escape_json(Msg), <<"\"}">>]).

escape_json(Bin) ->
    escape_bytes(Bin, <<>>).

escape_bytes(<<>>, Acc) -> Acc;
escape_bytes(<<$", Rest/binary>>, Acc) -> escape_bytes(Rest, <<Acc/binary, $\\, $">>);
escape_bytes(<<$\\, Rest/binary>>, Acc) -> escape_bytes(Rest, <<Acc/binary, $\\, $\\>>);
escape_bytes(<<$\n, Rest/binary>>, Acc) -> escape_bytes(Rest, <<Acc/binary, $\\, $n>>);
escape_bytes(<<$\r, Rest/binary>>, Acc) -> escape_bytes(Rest, <<Acc/binary, $\\, $r>>);
escape_bytes(<<$\t, Rest/binary>>, Acc) -> escape_bytes(Rest, <<Acc/binary, $\\, $t>>);
escape_bytes(<<C, Rest/binary>>, Acc) when C < 32 ->
    Hex = iolist_to_binary(io_lib:format("\\u~4.16.0b", [C])),
    escape_bytes(Rest, <<Acc/binary, Hex/binary>>);
escape_bytes(<<C, Rest/binary>>, Acc) -> escape_bytes(Rest, <<Acc/binary, C>>).
`, drvMod, goSchemaToErlLiteral(schemaJSON, prog, retType, map[string]bool{}), mod, fnName, strings.Join(erlArgs, ", "))
}

type erlSchema struct{}

func erlTypeSchemaNode(_ *ir.Program, _ *ir.Type, _ map[string]bool) any {
	return nil
}

func goSchemaToErlLiteral(_ []byte, prog *ir.Program, t *ir.Type, seen map[string]bool) string {
	rt := resolveAliasProg(prog, t)
	if rt == nil {
		return "#{kind => unit}"
	}
	switch rt.Kind {
	case ir.TypeUnit:
		return "#{kind => unit}"
	case ir.TypeBool:
		return "#{kind => bool}"
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64, ir.TypeTimestamp, ir.TypeDuration:
		return "#{kind => int}"
	case ir.TypeUtf8:
		return "#{kind => str}"
	case ir.TypeBytes:
		return "#{kind => bytes}"
	case ir.TypeSeq:
		return fmt.Sprintf("#{kind => seq, elem => %s}", goSchemaToErlLiteral(nil, prog, rt.Elem, seen))
	case ir.TypeTuple:
		elems := make([]string, len(rt.Elems))
		for i, el := range rt.Elems {
			elems[i] = goSchemaToErlLiteral(nil, prog, el, seen)
		}
		return fmt.Sprintf("#{kind => tuple, elems => [%s]}", strings.Join(elems, ", "))
	case ir.TypeOption:
		return fmt.Sprintf("#{kind => option, elem => %s}", goSchemaToErlLiteral(nil, prog, rt.Elem, seen))
	case ir.TypeResult:
		return fmt.Sprintf("#{kind => result, elem => %s, err => %s}",
			goSchemaToErlLiteral(nil, prog, rt.Elem, seen),
			goSchemaToErlLiteral(nil, prog, rt.Err, seen))
	case ir.TypeRecord:
		fs := make([]string, len(rt.Fields))
		for i, f := range rt.Fields {
			fs[i] = fmt.Sprintf("{<<%q>>, %s}", f.Name, goSchemaToErlLiteral(nil, prog, f.Type, seen))
		}
		return fmt.Sprintf("#{kind => record, fields => [%s]}", strings.Join(fs, ", "))
	case ir.TypeChoice:
		vs := make([]string, len(rt.Variants))
		for i, vr := range rt.Variants {
			fs := make([]string, len(vr.Fields))
			for j, f := range vr.Fields {
				fs[j] = fmt.Sprintf("{<<%q>>, %s}", f.Name, goSchemaToErlLiteral(nil, prog, f.Type, seen))
			}
			vs[i] = fmt.Sprintf("<<%q>> => [%s]", vr.Name, strings.Join(fs, ", "))
		}
		return fmt.Sprintf("#{kind => choice, variants => #{%s}}", strings.Join(vs, ", "))
	default:
		return "#{kind => other}"
	}
}

func normalizeGoOutputJSON(prog *ir.Program, t *ir.Type, rawJSON []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	return normalizeParsedTargetValue(prog, t, parsed)
}

func normalizeParsedTargetValue(prog *ir.Program, t *ir.Type, raw any) (any, error) {
	rt := resolveAliasProg(prog, t)
	if rt == nil || rt.Kind == ir.TypeUnit {
		return map[string]any{"kind": "unit"}, nil
	}
	switch rt.Kind {
	case ir.TypeBool:
		b, _ := raw.(bool)
		return map[string]any{"kind": "bool", "v": b}, nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64, ir.TypeTimestamp, ir.TypeDuration:
		if num, ok := raw.(json.Number); ok {
			return map[string]any{"kind": "int", "v": num.String()}, nil
		}
		return map[string]any{"kind": "int", "v": fmt.Sprint(raw)}, nil
	case ir.TypeUtf8:
		s, _ := raw.(string)
		return map[string]any{"kind": "str", "v": s}, nil
	case ir.TypeBytes:
		// Go json.Marshal encodes []byte as base64 string! Decode into []int.
		if b64, ok := raw.(string); ok {
			var out []byte
			if encB64, mErr := json.Marshal(b64); mErr == nil {
				if uErr := json.Unmarshal(encB64, &out); uErr == nil {
					arr := make([]int, len(out))
					for i, by := range out {
						arr[i] = int(by)
					}
					return map[string]any{"kind": "bytes", "v": arr}, nil
				}
			}
		}
		if arr, ok := raw.([]any); ok {
			return map[string]any{"kind": "bytes", "v": arr}, nil
		}
		return map[string]any{"kind": "bytes", "v": []int{}}, nil
	case ir.TypeSeq:
		arr, _ := raw.([]any)
		out := make([]any, len(arr))
		for i, el := range arr {
			nv, err := normalizeParsedTargetValue(prog, rt.Elem, el)
			if err != nil {
				return nil, err
			}
			out[i] = nv
		}
		return map[string]any{"kind": "seq", "v": out}, nil
	case ir.TypeTuple:
		arr, _ := raw.([]any)
		out := make([]any, len(arr))
		for i, el := range arr {
			var et *ir.Type
			if i < len(rt.Elems) {
				et = rt.Elems[i]
			}
			nv, err := normalizeParsedTargetValue(prog, et, el)
			if err != nil {
				return nil, err
			}
			out[i] = nv
		}
		return map[string]any{"kind": "seq", "v": out}, nil
	case ir.TypeOption:
		m, _ := raw.(map[string]any)
		some, _ := m["some"].(bool)
		if !some {
			return map[string]any{"kind": "option", "some": false}, nil
		}
		nv, err := normalizeParsedTargetValue(prog, rt.Elem, m["val"])
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "option", "some": true, "v": nv}, nil
	case ir.TypeResult:
		m, _ := raw.(map[string]any)
		okFlag, _ := m["ok"].(bool)
		if okFlag {
			nv, err := normalizeParsedTargetValue(prog, rt.Elem, m["val"])
			if err != nil {
				return nil, err
			}
			return map[string]any{"kind": "result", "ok": true, "v": nv}, nil
		}
		nv, err := normalizeParsedTargetValue(prog, rt.Err, m["err"])
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "result", "ok": false, "v": nv}, nil
	case ir.TypeRecord:
		m, _ := raw.(map[string]any)
		fields := make(map[string]any, len(rt.Fields))
		for _, f := range rt.Fields {
			jName := f.JsonName
			if jName == "" {
				jName = f.Name
			}
			fv, exists := m[jName]
			if !exists {
				fv = m[f.Name]
			}
			nv, err := normalizeParsedTargetValue(prog, f.Type, fv)
			if err != nil {
				return nil, err
			}
			fields[f.Name] = nv
		}
		return map[string]any{"kind": "record", "fields": fields}, nil
	case ir.TypeChoice:
		m, _ := raw.(map[string]any)
		tag, _ := m["tag"].(string)
		fRaw, _ := m["fields"].(map[string]any)
		fields := make(map[string]any)
		for _, vr := range rt.Variants {
			if vr.Name == tag {
				for _, f := range vr.Fields {
					fv, _ := fRaw[f.Name]
					nv, err := normalizeParsedTargetValue(prog, f.Type, fv)
					if err != nil {
						return nil, err
					}
					fields[f.Name] = nv
				}
			}
		}
		return map[string]any{"kind": "choice", "tag": tag, "fields": fields}, nil
	default:
		return map[string]any{"kind": "other", "v": fmt.Sprint(raw)}, nil
	}
}

func parseCanonRunnerOutput(tg TargetKind, raw string) TargetOutcome {
	// Take last non-empty JSON line if tool printed prelude info.
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	var env struct {
		OK    bool   `json:"ok"`
		Canon any    `json:"canon"`
		Err   string `json:"err"`
	}
	if err := json.Unmarshal([]byte(last), &env); err != nil {
		return TargetOutcome{Target: tg, Passed: false, ExitCode: 1, Error: fmt.Sprintf("unmarshal %s output (%v): %s", tg, err, raw)}
	}
	if !env.OK {
		return TargetOutcome{Target: tg, Passed: false, ExitCode: 1, Error: env.Err}
	}
	canonBytes, _ := json.Marshal(env.Canon)
	return TargetOutcome{
		Target:          tg,
		Passed:          true,
		ValueJSON:       string(canonBytes),
		CanonicalDigest: CanonicalDigest(env.Canon),
		ExitCode:        0,
	}
}

func extractPrefixedLine(s, prefix string) (string, bool) {
	for _, line := range strings.Split(s, "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, prefix) {
			return strings.TrimPrefix(tr, prefix), true
		}
	}
	return "", false
}

func findBeamTool(explicit, name string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err == nil {
			return explicit, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	candidate := filepath.Join("/usr/local/google/home/wbeebe/.local/bin", name)
	if _, err := os.Stat(candidate); err == nil {
		return candidate, nil
	}
	return "", fmt.Errorf("%s not found in PATH or ~/.local/bin", name)
}

func capsTargetForProgram(prog *ir.Program) caps.TargetKind {
	if prog != nil && (prog.StateMachine != nil || len(prog.Effects) > 0 || len(prog.Actors) > 0) {
		return caps.TargetGoApp
	}
	return caps.TargetGoLib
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
