package harness

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitAndExecuteStandaloneRunnersAll4Targets(t *testing.T) {
	prog := buildRichDataProgram()
	cases := []DiffTestCase{
		{
			Name:   "pkt_score",
			FnName: "score_packet",
			Args: []eval.Value{
				eval.RecordVal("Packet",
					eval.NamedValue{Name: "label", Value: eval.StringVal("node-a")},
					eval.NamedValue{Name: "ev", Value: eval.ChoiceVal("NetEvent", "Score", 2, eval.NamedValue{Name: "delta", Value: eval.Int32Val(42)})},
					eval.NamedValue{Name: "flags", Value: eval.SeqVal(8, eval.Int32Val(1), eval.Int32Val(2))},
				),
			},
			Span: testSpan("rich_data.fari", 10, 1),
		},
		{
			Name:   "pkt_ping",
			FnName: "score_packet",
			Args: []eval.Value{
				eval.RecordVal("Packet",
					eval.NamedValue{Name: "label", Value: eval.StringVal("node-b")},
					eval.NamedValue{Name: "ev", Value: eval.ChoiceVal("NetEvent", "Ping", 1)},
					eval.NamedValue{Name: "flags", Value: eval.SeqVal(8)},
				),
			},
			Span: testSpan("rich_data.fari", 11, 1),
		},
	}

	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "richdata",
		OTPModule: "rich_data_otp",
		Seed:      101,
		Cases:     cases,
	})
	if err != nil {
		t.Fatalf("EmitRunners failed: %v", err)
	}
	if len(bundle.SkippedTargets) != 0 {
		t.Fatalf("expected all 4 runners emitted for rich_data, got skipped=%v", bundle.SkippedTargets)
	}
	if len(bundle.OTPVectors) != 2 || !strings.Contains(string(bundle.OTPVectorsJSON), `"interface_digest"`) {
		t.Fatalf("expected 2 OTP replay vectors with interface digest, got len=%d", len(bundle.OTPVectors))
	}

	// 1. Execute standalone Go runner via `GOPROXY=off go test -v -race -count=1`.
	goDir := t.TempDir()
	for relPath, content := range bundle.GoFiles {
		full := filepath.Join(goDir, relPath)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, content, 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	goCmd := exec.Command("go", "test", "-v", "-race", "-count=1", "./...")
	goCmd.Dir = goDir
	goCmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	goOut, err := goCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("standalone Go runner failed (%v):\n%s", err, goOut)
	}
	t.Logf("STANDALONE_GO_RUNNER ok cwd=%s\n%s", goDir, string(goOut))

	// 2. Execute standalone Python runner via `python3`.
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
	pyOut, err := pyCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("standalone Python runner failed (%v):\n%s", err, pyOut)
	}
	var pyParsed struct {
		Results []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(pyOut))), &pyParsed); err != nil || len(pyParsed.Results) != 2 || !pyParsed.Results[0].OK {
		t.Fatalf("unexpected Python runner output: %s err=%v", pyOut, err)
	}
	t.Logf("STANDALONE_PYTHON_RUNNER ok: %s", strings.TrimSpace(string(pyOut)))

	// 3. Execute standalone JS runner via `gjs -m`.
	jsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(jsDir, "mod.mjs"), bundle.JSMod, 0o600); err != nil {
		t.Fatalf("write mod.mjs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(jsDir, "runner.mjs"), bundle.JSScript, 0o600); err != nil {
		t.Fatalf("write runner.mjs: %v", err)
	}
	gjsBin, err := exec.LookPath("gjs")
	if err != nil {
		t.Fatalf("gjs required in PATH: %v", err)
	}
	jsCmd := exec.Command(gjsBin, "-m", filepath.Join(jsDir, "runner.mjs"))
	jsCmd.Dir = jsDir
	jsOut, err := jsCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("standalone gjs runner failed (%v):\n%s", err, jsOut)
	}
	if strings.TrimSpace(string(jsOut)) != strings.TrimSpace(string(pyOut)) {
		t.Fatalf("standalone JS vs Python canonical runner output mismatch:\nJS: %s\nPy: %s", jsOut, pyOut)
	}
	t.Logf("STANDALONE_JS_RUNNER ok: %s", strings.TrimSpace(string(jsOut)))

	// 4. Execute standalone OTP Erlang runner via `erlc` + `erl -noshell`.
	erlcPath, err := findBeamTool("", "erlc")
	if err != nil {
		t.Fatalf("erlc required: %v", err)
	}
	erlPath, err := findBeamTool("", "erl")
	if err != nil {
		t.Fatalf("erl required: %v", err)
	}
	otpDir := t.TempDir()
	erlModFile := filepath.Join(otpDir, "rich_data_otp.erl")
	erlRunFile := filepath.Join(otpDir, "rich_data_otp_harness.erl")
	if err := os.WriteFile(erlModFile, bundle.OTPErlangMod, 0o600); err != nil {
		t.Fatalf("write erl mod: %v", err)
	}
	if err := os.WriteFile(erlRunFile, bundle.OTPRunnerErl, 0o600); err != nil {
		t.Fatalf("write erl runner: %v", err)
	}
	cCmd := exec.Command(erlcPath, "-o", otpDir, erlModFile, erlRunFile)
	cCmd.Dir = otpDir
	if cOut, cErr := cCmd.CombinedOutput(); cErr != nil {
		t.Fatalf("erlc runner compile failed (%v):\n%s", cErr, cOut)
	}
	rCmd := exec.Command(erlPath, "-noshell", "+S", "1:1", "-pa", otpDir, "-s", "rich_data_otp_harness", "run")
	rCmd.Dir = otpDir
	rOut, rErr := rCmd.CombinedOutput()
	if rErr != nil || !strings.Contains(string(rOut), "OTP_HARNESS_OK") {
		t.Fatalf("erl harness run failed (%v):\n%s", rErr, rOut)
	}
	t.Logf("STANDALONE_OTP_RUNNER ok: %s", strings.TrimSpace(string(rOut)))
}

func TestCrossTargetDifferentialAll5BackendsAndProperty(t *testing.T) {
	// 1. Differential 64-bit arithmetic across Eval, Go, Python, JS (BigInt), and OTP.
	arithProg := buildArithmeticProgram()
	opts := &RunOptions{
		Targets: []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetOTP},
	}

	diffArith, err := RunDifferentialCall(arithProg, "add_i64", []eval.Value{eval.Int64Val(10000000000), eval.Int64Val(2345678901)}, opts)
	if err != nil {
		t.Fatalf("RunDifferentialCall(add_i64) error: %v", err)
	}
	if !diffArith.Matched || len(diffArith.Outcomes) != 5 {
		t.Fatalf("expected all 5 targets to match on add_i64, got matched=%v reason=%s outcomes=%+v",
			diffArith.Matched, diffArith.Reason, diffArith.Outcomes)
	}

	// 2. Differential rich Choice + Record + Result across Eval, Go, Python, JS, OTP.
	richProg := buildRichDataProgram()
	pktScore := eval.RecordVal("Packet",
		eval.NamedValue{Name: "label", Value: eval.StringVal("diff")},
		eval.NamedValue{Name: "ev", Value: eval.ChoiceVal("NetEvent", "Score", 2, eval.NamedValue{Name: "delta", Value: eval.Int32Val(-7)})},
		eval.NamedValue{Name: "flags", Value: eval.SeqVal(8, eval.Int32Val(9))},
	)
	diffRich, err := RunDifferentialCall(richProg, "score_packet", []eval.Value{pktScore}, opts)
	if err != nil {
		t.Fatalf("RunDifferentialCall(score_packet) error: %v", err)
	}
	if !diffRich.Matched || len(diffRich.Outcomes) != 5 {
		t.Fatalf("expected all 5 targets to match on score_packet, got matched=%v reason=%s outcomes=%+v",
			diffRich.Matched, diffRich.Reason, diffRich.Outcomes)
	}

	// 3. Differential PropertySpec (`Differential: true`) running Python + JS + Go + OTP + Eval on bounded generated inputs.
	sp := testSpan("diff_prop.fari", 10, 1)
	arithProg.Generators = []ir.GeneratorSpec{
		{Name: "small", Kind: ir.GenIntRange, OutputType: ir.TInt64(), MinInt: -50, MaxInt: 50, Span: sp},
	}
	diffProp := ir.PropertySpec{
		Name: "diff_add_comm",
		Quantifiers: []ir.GeneratorBinding{
			{Name: "a", Type: ir.TInt64(), Generator: "small", Span: sp},
			{Name: "b", Type: ir.TInt64(), Generator: "small", Span: sp},
		},
		Invariant: &ir.Expr{
			Kind:  ir.ExprBinary,
			BinOp: ir.OpEq,
			Left: &ir.Expr{
				Kind: ir.ExprCall, Name: "add_i64",
				Args: []*ir.Expr{ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp)},
				Type: ir.TInt64(), Span: sp,
			},
			Right: &ir.Expr{
				Kind: ir.ExprCall, Name: "add_i64",
				Args: []*ir.Expr{ir.EVar("b", ir.TInt64(), sp), ir.EVar("a", ir.TInt64(), sp)},
				Type: ir.TInt64(), Span: sp,
			},
			Type: ir.TBool(), Span: sp,
		},
		MaxCases:       4,
		ShrinkMaxSteps: 10,
		Differential:   true,
		Span:           sp,
	}
	pRes, err := RunProperty(arithProg, diffProp, 777, opts)
	if err != nil || !pRes.Passed || pRes.CasesRun != 4 {
		t.Fatalf("differential RunProperty failed: err=%v res=%+v", err, pRes)
	}
}
