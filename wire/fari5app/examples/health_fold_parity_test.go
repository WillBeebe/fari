package examples

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

//go:embed health_fold.fari
var healthFoldSource []byte

type canonicalHealthSummary struct {
	Processed    uint32 `json:"processed"`
	Healthy      uint32 `json:"healthy"`
	Faults       uint32 `json:"faults"`
	Streak       uint32 `json:"streak"`
	MaxStreak    uint32 `json:"max_streak"`
	StoppedEarly bool   `json:"stopped_early"`
}

type targetOutcome struct {
	Name    string                  `json:"name"`
	OK      bool                    `json:"ok"`
	Code    string                  `json:"code,omitempty"`
	Summary *canonicalHealthSummary `json:"summary,omitempty"`
	Score   string                  `json:"score,omitempty"`
}

func makeSampleValues(samples []string) eval.Value {
	elems := make([]eval.Value, len(samples))
	for i, s := range samples {
		tag := uint32(1)
		if s == "Fault" {
			tag = 2
		}
		elems[i] = eval.ChoiceVal("HealthSample", s, tag)
	}
	return eval.SeqVal(uint64(len(elems)), elems...)
}

func fieldByName(fields []eval.NamedValue, name string) eval.Value {
	for _, f := range fields {
		if f.Name == name {
			return f.Value
		}
	}
	return eval.Value{}
}

func decodeEvalSummary(t *testing.T, v eval.Value) canonicalHealthSummary {
	t.Helper()
	if v.Kind != eval.ValRecord {
		t.Fatalf("expected ValRecord, got %s (%#v)", v.Kind, v)
	}
	return canonicalHealthSummary{
		Processed:    uint32(fieldByName(v.Fields, "processed").UintVal),
		Healthy:      uint32(fieldByName(v.Fields, "healthy").UintVal),
		Faults:       uint32(fieldByName(v.Fields, "faults").UintVal),
		Streak:       uint32(fieldByName(v.Fields, "streak").UintVal),
		MaxStreak:    uint32(fieldByName(v.Fields, "max_streak").UintVal),
		StoppedEarly: fieldByName(v.Fields, "stopped_early").BoolVal,
	}
}

func runEvalHealthCases(t *testing.T, cr *frontend.CompileResult) []targetOutcome {
	t.Helper()
	prog := cr.Program
	lim := eval.DefaultLimits()
	opts := &eval.EvalOptions{Limits: &lim}

	var alt64 []string
	for i := range 64 {
		if i%2 == 0 {
			alt64 = append(alt64, "Healthy")
		} else {
			alt64 = append(alt64, "Fault")
		}
	}
	prefix65 := append([]string{"Healthy", "Healthy", "Healthy"}, alt64[:62]...)

	var outcomes []targetOutcome
	foldCase := func(name string, samples []string) targetOutcome {
		res, err := eval.EvalFunc(prog, "fold_health", []eval.Value{makeSampleValues(samples)}, opts)
		if err != nil {
			return targetOutcome{Name: name, OK: false, Code: err.Error()}
		}
		sum := decodeEvalSummary(t, res.Value)
		return targetOutcome{Name: name, OK: true, Summary: &sum}
	}
	jsonCase := func(name string, raw string) targetOutcome {
		res, err := eval.EvalFunc(prog, "parse_and_fold_json", []eval.Value{eval.StringVal(raw)}, opts)
		if err != nil {
			return targetOutcome{Name: name, OK: false, Code: err.Error()}
		}
		if !res.Value.IsOk {
			return targetOutcome{Name: name, OK: false, Code: "JSON_ERR"}
		}
		sum := decodeEvalSummary(t, *res.Value.Inner)
		return targetOutcome{Name: name, OK: true, Summary: &sum}
	}
	scoreCase := func(name string, base, delta int64) targetOutcome {
		res, err := eval.EvalFunc(prog, "checked_score", []eval.Value{eval.Int64Val(base), eval.Int64Val(delta)}, opts)
		if err != nil {
			return targetOutcome{Name: name, OK: false, Code: err.Error()}
		}
		return targetOutcome{Name: name, OK: true, Score: strconv.FormatInt(res.Value.IntVal, 10)}
	}

	outcomes = append(outcomes,
		foldCase("empty", nil),
		foldCase("partial_hfhh", []string{"Healthy", "Fault", "Healthy", "Healthy"}),
		foldCase("early_stop_hhhf", []string{"Healthy", "Healthy", "Healthy", "Fault"}),
		foldCase("exact_64", alt64),
		foldCase("reject_65_pre_eval", prefix65),
		jsonCase("json_valid_hf", `[{"healthy":true},{"healthy":false},{"healthy":true},{"healthy":true}]`),
		jsonCase("json_bad_elem", `[{"healthy":true},{"healthy":"bad"}]`),
		jsonCase("json_trailing_suffix", `[] trailing`),
		scoreCase("near_limit_ok", math.MaxInt64-5, 5),
		scoreCase("near_limit_overflow", math.MaxInt64, 1),
	)
	return outcomes
}

func runGoHealthCases(t *testing.T, goOut *emitgo.Output, dir string) []targetOutcome {
	t.Helper()
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/healthfoldrunner\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "healthfold.go"), goOut.Code, 0o644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"encoding/json"
	"math"
	"os"
	"strconv"

	hf "example.com/healthfoldrunner/pkg"
)

type summaryOut struct {
	Processed    uint32 ` + "`json:\"processed\"`" + `
	Healthy      uint32 ` + "`json:\"healthy\"`" + `
	Faults       uint32 ` + "`json:\"faults\"`" + `
	Streak       uint32 ` + "`json:\"streak\"`" + `
	MaxStreak    uint32 ` + "`json:\"max_streak\"`" + `
	StoppedEarly bool   ` + "`json:\"stopped_early\"`" + `
}

type targetOutcome struct {
	Name    string      ` + "`json:\"name\"`" + `
	OK      bool        ` + "`json:\"ok\"`" + `
	Code    string      ` + "`json:\"code,omitempty\"`" + `
	Summary *summaryOut ` + "`json:\"summary,omitempty\"`" + `
	Score   string      ` + "`json:\"score,omitempty\"`" + `
}

func toSamples(names []string) []hf.HealthSample {
	out := make([]hf.HealthSample, len(names))
	for i, n := range names {
		if n == "Fault" {
			out[i] = hf.HealthSample_Fault()
		} else {
			out[i] = hf.HealthSample_Healthy()
		}
	}
	return out
}

func toSummary(s hf.HealthSummary) *summaryOut {
	return &summaryOut{
		Processed:    s.Processed,
		Healthy:      s.Healthy,
		Faults:       s.Faults,
		Streak:       s.Streak,
		MaxStreak:    s.MaxStreak,
		StoppedEarly: s.StoppedEarly,
	}
}

func foldCase(name string, names []string) targetOutcome {
	res, err := hf.TryFoldHealth(toSamples(names))
	if err != nil {
		return targetOutcome{Name: name, OK: false, Code: err.Error()}
	}
	return targetOutcome{Name: name, OK: true, Summary: toSummary(res)}
}

func jsonCase(name, raw string) targetOutcome {
	res, err := hf.TryParseAndFoldJson(raw)
	if err != nil {
		return targetOutcome{Name: name, OK: false, Code: err.Error()}
	}
	if !res.Ok {
		return targetOutcome{Name: name, OK: false, Code: "JSON_ERR"}
	}
	return targetOutcome{Name: name, OK: true, Summary: toSummary(res.Val)}
}

func scoreCase(name string, base, delta int64) targetOutcome {
	val, err := hf.TryCheckedScore(base, delta)
	if err != nil {
		return targetOutcome{Name: name, OK: false, Code: err.Error()}
	}
	return targetOutcome{Name: name, OK: true, Score: strconv.FormatInt(val, 10)}
}

func main() {
	var alt64 []string
	for i := range 64 {
		if i%2 == 0 {
			alt64 = append(alt64, "Healthy")
		} else {
			alt64 = append(alt64, "Fault")
		}
	}
	prefix65 := append([]string{"Healthy", "Healthy", "Healthy"}, alt64[:62]...)
	out := []targetOutcome{
		foldCase("empty", nil),
		foldCase("partial_hfhh", []string{"Healthy", "Fault", "Healthy", "Healthy"}),
		foldCase("early_stop_hhhf", []string{"Healthy", "Healthy", "Healthy", "Fault"}),
		foldCase("exact_64", alt64),
		foldCase("reject_65_pre_eval", prefix65),
		jsonCase("json_valid_hf", ` + "`[{\"healthy\":true},{\"healthy\":false},{\"healthy\":true},{\"healthy\":true}]`" + `),
		jsonCase("json_bad_elem", ` + "`[{\"healthy\":true},{\"healthy\":\"bad\"}]`" + `),
		jsonCase("json_trailing_suffix", ` + "`[] trailing`" + `),
		scoreCase("near_limit_ok", math.MaxInt64-5, 5),
		scoreCase("near_limit_overflow", math.MaxInt64, 1),
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		panic(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	vetCmd := exec.Command("go", "vet", "./...")
	vetCmd.Dir = dir
	vetCmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet emitted health_fold failed: %v\n%s", err, out)
	}

	runCmd := exec.Command("go", "run", ".")
	runCmd.Dir = dir
	runCmd.Env = append(os.Environ(), "GOPROXY=off")
	raw, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run emitted health_fold failed: %v\n%s", err, raw)
	}
	var outcomes []targetOutcome
	if err := json.Unmarshal(raw, &outcomes); err != nil {
		t.Fatalf("unmarshal Go outcomes failed: %v\nraw: %s", err, raw)
	}
	return outcomes
}

func runPyHealthCases(t *testing.T, pyOut *emitpy.Output, dir string) []targetOutcome {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "health_fold.py"), pyOut.Py, 0o644); err != nil {
		t.Fatal(err)
	}
	runner := `import json
import health_fold as hf

H = hf.HealthSample_Healthy()
F = hf.HealthSample_Fault()

def to_samples(names):
    return [F if n == "Fault" else H for n in names]

def to_summary(s):
    return {
        "processed": int(s.processed),
        "healthy": int(s.healthy),
        "faults": int(s.faults),
        "streak": int(s.streak),
        "max_streak": int(s.max_streak),
        "stopped_early": bool(s.stopped_early),
    }

def fold_case(name, names):
    try:
        return {"name": name, "ok": True, "summary": to_summary(hf.fold_health(to_samples(names)))}
    except hf.FariRuntimeError as e:
        return {"name": name, "ok": False, "code": f"{e.code}: {e}"}

def json_case(name, raw):
    try:
        r = hf.parse_and_fold_json(raw)
        if not r.ok:
            return {"name": name, "ok": False, "code": "JSON_ERR"}
        return {"name": name, "ok": True, "summary": to_summary(r.value)}
    except hf.FariRuntimeError as e:
        return {"name": name, "ok": False, "code": f"{e.code}: {e}"}

def score_case(name, base, delta):
    try:
        return {"name": name, "ok": True, "score": str(hf.checked_score(base, delta))}
    except hf.FariRuntimeError as e:
        return {"name": name, "ok": False, "code": f"{e.code}: {e}"}

alt64 = ["Healthy" if i % 2 == 0 else "Fault" for i in range(64)]
prefix65 = ["Healthy", "Healthy", "Healthy"] + alt64[:62]

out = [
    fold_case("empty", []),
    fold_case("partial_hfhh", ["Healthy", "Fault", "Healthy", "Healthy"]),
    fold_case("early_stop_hhhf", ["Healthy", "Healthy", "Healthy", "Fault"]),
    fold_case("exact_64", alt64),
    fold_case("reject_65_pre_eval", prefix65),
    json_case("json_valid_hf", '[{"healthy":true},{"healthy":false},{"healthy":true},{"healthy":true}]'),
    json_case("json_bad_elem", '[{"healthy":true},{"healthy":"bad"}]'),
    json_case("json_trailing_suffix", '[] trailing'),
    score_case("near_limit_ok", (1 << 63) - 6, 5),
    score_case("near_limit_overflow", (1 << 63) - 1, 1),
]
print(json.dumps(out))
`
	runPath := filepath.Join(dir, "run_py.py")
	if err := os.WriteFile(runPath, []byte(runner), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", runPath)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 run failed: %v\n%s", err, raw)
	}
	var outcomes []targetOutcome
	if err := json.Unmarshal(raw, &outcomes); err != nil {
		t.Fatalf("unmarshal python outcomes failed: %v\nraw: %s", err, raw)
	}
	return outcomes
}

func runJSHealthCases(t *testing.T, jsOut *emitjs.Output, dir string) []targetOutcome {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "health_fold.mjs"), jsOut.JS, 0o644); err != nil {
		t.Fatal(err)
	}
	runner := `import * as hf from "./health_fold.mjs";

const H = { tag: "Healthy", __tag: 1 };
const F = { tag: "Fault", __tag: 2 };

function toSamples(names) {
  return names.map((n) => (n === "Fault" ? F : H));
}

function toSummary(s) {
  return {
    processed: Number(s.processed),
    healthy: Number(s.healthy),
    faults: Number(s.faults),
    streak: Number(s.streak),
    max_streak: Number(s.max_streak),
    stopped_early: Boolean(s.stopped_early),
  };
}

function foldCase(name, names) {
  try {
    return { name, ok: true, summary: toSummary(hf.fold_health(toSamples(names))) };
  } catch (e) {
    return { name, ok: false, code: (e.code || "ERR") + ": " + e.message };
  }
}

function jsonCase(name, raw) {
  try {
    const r = hf.parse_and_fold_json(raw);
    if (!r.ok) {
      return { name, ok: false, code: "JSON_ERR" };
    }
    return { name, ok: true, summary: toSummary(r.value) };
  } catch (e) {
    return { name, ok: false, code: (e.code || "ERR") + ": " + e.message };
  }
}

function scoreCase(name, base, delta) {
  try {
    return { name, ok: true, score: String(hf.checked_score(base, delta)) };
  } catch (e) {
    return { name, ok: false, code: (e.code || "ERR") + ": " + e.message };
  }
}

const alt64 = [];
for (let i = 0; i < 64; i++) alt64.push(i % 2 === 0 ? "Healthy" : "Fault");
const prefix65 = ["Healthy", "Healthy", "Healthy", ...alt64.slice(0, 62)];

const out = [
  foldCase("empty", []),
  foldCase("partial_hfhh", ["Healthy", "Fault", "Healthy", "Healthy"]),
  foldCase("early_stop_hhhf", ["Healthy", "Healthy", "Healthy", "Fault"]),
  foldCase("exact_64", alt64),
  foldCase("reject_65_pre_eval", prefix65),
  jsonCase("json_valid_hf", '[{"healthy":true},{"healthy":false},{"healthy":true},{"healthy":true}]'),
  jsonCase("json_bad_elem", '[{"healthy":true},{"healthy":"bad"}]'),
  jsonCase("json_trailing_suffix", '[] trailing'),
  scoreCase("near_limit_ok", 9223372036854775802n, 5n),
  scoreCase("near_limit_overflow", 9223372036854775807n, 1n),
];
print(JSON.stringify(out));
`
	runPath := filepath.Join(dir, "run_js.mjs")
	if err := os.WriteFile(runPath, []byte(runner), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("gjs", "-m", runPath)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gjs run failed: %v\n%s", err, raw)
	}
	var outcomes []targetOutcome
	if err := json.Unmarshal(raw, &outcomes); err != nil {
		t.Fatalf("unmarshal JS outcomes failed: %v\nraw: %s", err, raw)
	}
	return outcomes
}

func TestHealthFoldFourTargetParity(t *testing.T) {
	cr, diags := frontend.Compile("health_fold.fari", healthFoldSource)
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile failed: %s", diags.Error())
	}
	formatted, fmtDiags := frontend.Format(healthFoldSource)
	if fmtDiags.HasErrors() {
		t.Fatalf("frontend.Format failed: %s", fmtDiags.Error())
	}
	formatted2, fmtDiags2 := frontend.Format(formatted)
	if fmtDiags2.HasErrors() || !bytes.Equal(formatted, formatted2) {
		t.Fatalf("frontend.Format is not idempotent: %s", fmtDiags2.Error())
	}

	prog := cr.Program
	for _, target := range []caps.TargetKind{caps.TargetGoLib, caps.TargetJSESM, caps.TargetPython, caps.TargetTestRunner} {
		rep, admDiags := caps.Admit(prog, target)
		if !rep.Admitted || admDiags.HasErrors() {
			t.Fatalf("caps.Admit(%s) rejected health_fold.fari: %s", target, admDiags.Error())
		}
	}

	goOut, err := emitgo.Emit(prog, emitgo.Options{Package: "healthfold", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	jsOut, err := emitjs.EmitDefault(prog)
	if err != nil {
		t.Fatalf("emitjs.EmitDefault failed: %v", err)
	}
	pyOut, err := emitpy.EmitDefault(prog)
	if err != nil {
		t.Fatalf("emitpy.EmitDefault failed: %v", err)
	}

	tmp := t.TempDir()
	goDir := filepath.Join(tmp, "go_runner")
	pyDir := filepath.Join(tmp, "py_runner")
	jsDir := filepath.Join(tmp, "js_runner")
	for _, d := range []string{goDir, pyDir, jsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	refRes := runEvalHealthCases(t, cr)
	goRes := runGoHealthCases(t, goOut, goDir)
	pyRes := runPyHealthCases(t, pyOut, pyDir)
	jsRes := runJSHealthCases(t, jsOut, jsDir)

	targets := map[string][]targetOutcome{
		"eval": refRes,
		"go":   goRes,
		"py":   pyRes,
		"js":   jsRes,
	}

	for i, ref := range refRes {
		for tName, list := range targets {
			if len(list) != len(refRes) {
				t.Fatalf("target %s returned %d cases, want %d", tName, len(list), len(refRes))
			}
			got := list[i]
			if got.Name != ref.Name || got.OK != ref.OK {
				t.Fatalf("case %s target %s OK=%v (%s), want %v (%s)", ref.Name, tName, got.OK, got.Code, ref.OK, ref.Code)
			}
			if !reflect.DeepEqual(got.Summary, ref.Summary) {
				t.Fatalf("case %s target %s summary mismatch:\n  got:  %+v\n  want: %+v", ref.Name, tName, got.Summary, ref.Summary)
			}
			if got.Score != ref.Score {
				t.Fatalf("case %s target %s score=%q, want %q", ref.Name, tName, got.Score, ref.Score)
			}
		}
		summaryStr := "err"
		if ref.OK {
			if ref.Summary != nil {
				summaryStr = fmt.Sprintf("%+v", *ref.Summary)
			} else {
				summaryStr = "score=" + ref.Score
			}
		}
		t.Logf("PARITY [eval == go == python3 == gjs] case=%-20s ok=%-5t result=%s", ref.Name, ref.OK, summaryStr)
	}
}
