package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunPythonFlagsAndOutputs(t *testing.T) {
	py3, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not found: %v", err)
	}
	dir := t.TempDir()

	// 1. Fari 4 pure library with -package, -stubs, -async, -optimize-table, -o file.py
	f4Path := filepath.Join(dir, "policy.fari")
	f4Src := `fari 4

export choice Action derives Data, Eq
    Keep
    Drop
end

export decision decide(flag: Bool) -> Action ! {}
    return match flag
        true -> Action.Keep
        false -> Action.Drop
    end
end
`
	if err := os.WriteFile(f4Path, []byte(f4Src), 0o600); err != nil {
		t.Fatal(err)
	}
	outPy := filepath.Join(dir, "cli_policy.py")
	outPyi := filepath.Join(dir, "cli_policy.pyi")

	var stdout, stderr bytes.Buffer
	if err := pythonCommand([]string{
		"-package", "acme.policy",
		"-stubs",
		"-async",
		"-optimize-table",
		"-o", outPy,
		f4Path,
	}, &stdout, &stderr); err != nil {
		t.Fatalf("pythonCommand(f4): %v (stderr=%s)", err, stderr.String())
	}

	pyBytes, err := os.ReadFile(outPy)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", outPy, err)
	}
	pyiBytes, err := os.ReadFile(outPyi)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", outPyi, err)
	}
	if !strings.Contains(string(pyBytes), "_F4_LUT_") {
		t.Fatalf("expected -optimize-table LUT in %s", outPy)
	}
	if !strings.Contains(string(pyBytes), "AsyncFariService") {
		t.Fatalf("expected -async Async* Protocol in %s", outPy)
	}
	if !strings.Contains(string(pyiBytes), "def decide(") {
		t.Fatalf("expected decide stub in %s", outPyi)
	}
	if out, err := exec.Command(py3, "-m", "py_compile", outPy).CombinedOutput(); err != nil {
		t.Fatalf("py_compile(%s) failed: %v\n%s", outPy, err, out)
	}

	// 2. Stdout mode with -stubs emits .pyi directly to stdout
	stdout.Reset()
	stderr.Reset()
	if err := pythonCommand([]string{"-stubs", f4Path}, &stdout, &stderr); err != nil {
		t.Fatalf("pythonCommand(stdout stubs): %v", err)
	}
	if !strings.Contains(stdout.String(), "Type stubs generated") {
		t.Fatalf("expected .pyi stubs on stdout, got: %s", stdout.String())
	}

	// 3. Surface fixture via CLI
	surfPath := filepath.Join("testdata", "toggle.fari")
	surfOut := filepath.Join(dir, "toggle_surf.py")
	stdout.Reset()
	stderr.Reset()
	if err := pythonCommand([]string{"-stubs", "-async", "-o", surfOut, surfPath}, &stdout, &stderr); err != nil {
		t.Fatalf("pythonCommand(surface): %v", err)
	}
	if out, err := exec.Command(py3, "-m", "py_compile", surfOut).CombinedOutput(); err != nil {
		t.Fatalf("py_compile(surface) failed: %v\n%s", err, out)
	}

	// 4. Fari 2 legacy library with -route-adapter wsgi + .wav source recovery!
	f2Path := filepath.Join(dir, "legacy.fari")
	f2Src := "fari 2\ninput name \"world\"\nm = a <say> $name\nserve /hi $m\n"
	if err := os.WriteFile(f2Path, []byte(f2Src), 0o600); err != nil {
		t.Fatal(err)
	}
	wavPath := filepath.Join(dir, "legacy.wav")
	if _, err := writeSourceAudio(wavPath, []byte(f2Src)); err != nil {
		t.Fatalf("writeSourceAudio: %v", err)
	}
	f2Out := filepath.Join(dir, "legacy_wsgi.py")
	stdout.Reset()
	stderr.Reset()
	if err := pythonCommand([]string{"-route-adapter", "wsgi", "-stubs", "-o", f2Out, wavPath}, &stdout, &stderr); err != nil {
		t.Fatalf("pythonCommand(f2 wav wsgi): %v", err)
	}
	f2Bytes, err := os.ReadFile(f2Out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(f2Bytes), "def make_wsgi_app(") {
		t.Fatalf("expected make_wsgi_app in %s", f2Out)
	}
	if out, err := exec.Command(py3, "-m", "py_compile", f2Out).CombinedOutput(); err != nil {
		t.Fatalf("py_compile(f2Out) failed: %v\n%s", err, out)
	}

	// 5. Error paths & runPython exit codes
	if code := runPython([]string{"-route-adapter", "bogus", f2Path}); code == 0 {
		t.Fatalf("expected non-zero exit code for bogus -route-adapter")
	}
	if err := pythonCommand([]string{"-route-adapter", "wsgi", f4Path}, &stdout, &stderr); err == nil {
		t.Fatalf("expected error for -route-adapter on Fari 4 source")
	}
	if err := pythonCommand([]string{"-optimize-table", f2Path}, &stdout, &stderr); err == nil {
		t.Fatalf("expected error for -optimize-table on Fari 2 source")
	}
	if err := pythonCommand([]string{"-o", filepath.Join(dir, "bad.txt"), f4Path}, &stdout, &stderr); err == nil {
		t.Fatalf("expected error for non-.py/.pyi output extension")
	}
	if code := runPython([]string{"-o", filepath.Join(dir, "ok_exit.py"), f4Path}); code != 0 {
		t.Fatalf("expected exit code 0 for valid runPython invocation, got %d", code)
	}
}
