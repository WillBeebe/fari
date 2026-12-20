package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func motionSource(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "field.fari")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMotionCLIEmitsDeterministically(t *testing.T) {
	path := motionSource(t, "fari 4\nexport canvas draw\ninput x\ninput y\nline(x,y,x+1,y,1)\nend\n")
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one.js"), filepath.Join(dir, "two.js")
	if err := command([]string{"canvas", "-o", one, path}); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"canvas", "-o", two, path}); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(one)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(two)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) == 0 {
		t.Fatal("canvas command emitted no JavaScript")
	}
	if string(first) != string(second) {
		t.Fatal("repeated compilation was not deterministic")
	}
}

func TestMotionCLIAcceptsCheckAndExplainAndRejectsWrongTarget(t *testing.T) {
	path := motionSource(t, "fari 4\nexport animation tick\ninput x\noutput x = x+1\nend\n")
	if err := command([]string{"check", path}); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"explain", path}); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"animation", path}); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"canvas", path}); err == nil {
		t.Fatal("canvas accepted animation source")
	}
	if err := command([]string{"go", path}); err == nil {
		t.Fatal("Go target accepted motion source")
	}
	if err := command([]string{"rust", path}); err == nil {
		t.Fatal("Rust target accepted motion source")
	}
}

func TestMotionCLIRejectsInvalidInputAndExistingOutput(t *testing.T) {
	bad := motionSource(t, "fari 4\nexport canvas draw\nline(1,2)\nend\n")
	if err := command([]string{"canvas", bad}); err == nil {
		t.Fatal("invalid motion source compiled")
	}
	good := motionSource(t, "fari 4\nexport canvas draw\nline(0,0,1,1,1)\nend\n")
	existing := filepath.Join(t.TempDir(), "out.js")
	if err := os.WriteFile(existing, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"canvas", "-o", existing, good}); err == nil {
		t.Fatal("overwrote existing output")
	}
	got, err := os.ReadFile(existing)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "keep" {
		t.Fatalf("existing output changed: %q", got)
	}
}

func TestGameGoCLI(t *testing.T) {
	path := motionSource(t, "fari 4\nexport game counter\nstate n = 0\nfn bump(d)\nset n = n + d\nreturn n\nend\nend\n")
	dir := t.TempDir()
	out := filepath.Join(dir, "counter_gen.go")
	if err := command([]string{"game", "-package", "counter", "-o", out, path}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil || len(data) == 0 {
		t.Fatalf("read generated Go: %v", err)
	}
	if err := command([]string{"game", "-package", "counter", "-o", filepath.Join(dir, "bad.js"), path}); err == nil {
		t.Fatal("accepted .js output with -package")
	}
	if err := command([]string{"game", "-package", "main", "-o", filepath.Join(dir, "main.go"), path}); err == nil {
		t.Fatal("accepted non-importable package main")
	}
}

func TestGameCLIHelpersAndAudioWorklet(t *testing.T) {
	path := motionSource(t, "fari 4\nexport game counter\nstate n = 0\nfn step(d)\nset n = n + d\nreturn n\nend\nend\n")
	dir := t.TempDir()

	// 1. Flag conflict and validation errors.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-python", "-package", "counter", path}, "cannot be combined"},
		{[]string{"-python", "-format", "esm", path}, "cannot be combined"},
		{[]string{"-package", "counter", "-format", "esm", path}, "cannot be combined"},
		{[]string{"-dts", "-o", filepath.Join(dir, "c.js"), path}, "-dts requires -format esm"},
		{[]string{"-format", "esm", "-dts", path}, "requires -o"},
		{[]string{"-format", "umd", path}, "unsupported game -format"},
		{[]string{"-python", "-o", filepath.Join(dir, "bad.js"), path}, ".py output"},
		{[]string{"-format", "esm", "-o", filepath.Join(dir, "bad.py"), path}, ".mjs or .js"},
	} {
		var out, errBuf bytes.Buffer
		err := RunGameCommand(tc.args, &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("RunGameCommand(%v): want %q, got %v", tc.args, tc.want, err)
		}
	}

	// 2. -python emission and live python3 execution.
	pyOut := filepath.Join(dir, "counter_gen.py")
	if err := RunGameCommand([]string{"-python", "-o", pyOut, path}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunGameCommand -python failed: %v", err)
	}
	pyData, err := os.ReadFile(pyOut)
	if err != nil || !strings.Contains(string(pyData), "class Machine:") {
		t.Fatalf("unexpected generated Python: err=%v", err)
	}
	if pyBin, err := exec.LookPath("python3"); err == nil {
		cmd := exec.Command(pyBin, "-c", "import sys; sys.path.insert(0, sys.argv[1]); import counter_gen; m = counter_gen.new(); assert m.step(3) == 3.0; assert m.step(4) == 7.0", dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("python3 execution failed: %v\n%s", err, out)
		}
	}

	// 3. -format esm -dts sibling generation and explicit -dts=custom.d.ts.
	esmOut := filepath.Join(dir, "counter.mjs")
	if err := RunGameCommand([]string{"-format", "esm", "-dts", "-o", esmOut, path}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunGameCommand -format esm -dts failed: %v", err)
	}
	esmBytes, err := os.ReadFile(esmOut)
	if err != nil || !strings.Contains(string(esmBytes), "export function createGame()") || !strings.Contains(string(esmBytes), "snapshot: $snapshot") {
		t.Fatalf("unexpected ESM output: err=%v", err)
	}
	dtsBytes, err := os.ReadFile(filepath.Join(dir, "counter.d.ts"))
	if err != nil || !strings.Contains(string(dtsBytes), "Float64Array") {
		t.Fatalf("unexpected .d.ts output: err=%v", err)
	}

	customESM := filepath.Join(dir, "custom.mjs")
	customDTS := filepath.Join(dir, "custom_types.d.ts")
	if err := RunGameCommand([]string{"-format", "esm", "-dts", customDTS, "-o", customESM, path}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunGameCommand custom -dts failed: %v", err)
	}
	if _, err := os.Stat(customDTS); err != nil {
		t.Fatalf("missing custom .d.ts: %v", err)
	}

	// 4. Overwrite collision rolls back companion .d.ts.
	existing := filepath.Join(dir, "keep.mjs")
	if err := os.WriteFile(existing, []byte("// keep\n"), 0600); err != nil {
		t.Fatal(err)
	}
	orphanDTS := filepath.Join(dir, "keep.d.ts")
	if err := RunGameCommand([]string{"-format", "esm", "-dts", "-o", existing, path}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !os.IsExist(err) {
		t.Fatalf("expected os.IsExist, got %v", err)
	}
	if _, err := os.Stat(orphanDTS); !os.IsNotExist(err) {
		t.Fatalf("expected rollback to remove %s, stat err=%v", orphanDTS, err)
	}

	// 5. audio-worklet helper & CLI.
	awOut := filepath.Join(dir, "fari-audio-worklet.mjs")
	if err := RunAudioWorkletCommand([]string{"-o", awOut}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunAudioWorkletCommand failed: %v", err)
	}
	awBytes, err := os.ReadFile(awOut)
	if err != nil || !strings.Contains(string(awBytes), "FARI_SAMPLE_RATE = 32000") || strings.Contains(string(awBytes), "SharedArrayBuffer") {
		t.Fatalf("unexpected audio-worklet output: err=%v len=%d", err, len(awBytes))
	}
	var awStdout bytes.Buffer
	if err := RunAudioWorkletCommand([]string{"-processor", "my-synth"}, &awStdout, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunAudioWorkletCommand stdout failed: %v", err)
	}
	if !strings.Contains(awStdout.String(), `FARI_PROCESSOR_NAME = "my-synth"`) {
		t.Fatal("audio-worklet stdout missing custom processor name")
	}
	if err := RunAudioWorkletCommand([]string{"-processor", "BAD"}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("accepted invalid audio-worklet processor name")
	}
}
