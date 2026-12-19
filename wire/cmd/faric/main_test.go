package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/limits"
)

func TestNativeConversation(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a native executable")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	src := filepath.Join(module, "..", "examples", "repair.fari")
	tmp := t.TempDir()
	exe := filepath.Join(tmp, "duet")
	if err := command([]string{"build", "-target", "go", "-o", exe, src}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		args  []string
		names []string
	}{
		{"repair", nil, []string{"opening", "song", "reading", "dissent", "question", "answer", "heard"}},
		{"agree", []string{"-input", "<01><03><05><00><10><09><08><05>"}, []string{"opening", "song", "reading", "coda", "close"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wav := filepath.Join(tmp, tc.name+".wav")
			cmd := exec.Command(exe, append([]string{"-json", "-wav", wav}, tc.args...)...)
			cmd.Dir = tmp
			cmd.Env = []string{"PATH=" + tmp}
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, got)
			}
			lines := bytes.Split(bytes.TrimSpace(got), []byte("\n"))
			if len(lines) != len(tc.names) {
				t.Fatalf("%s", got)
			}
			prev := ""
			for i, line := range lines {
				var r struct {
					Name, Root, ID, ReplyTo string
					Seq                     int
					Tokens                  []uint16
				}
				if err := json.Unmarshal(line, &r); err != nil {
					t.Fatal(err)
				}
				if r.Seq != i+1 || r.Name != tc.names[i] || r.ReplyTo != prev || len(r.Root) != 64 || len(r.ID) != 64 {
					t.Fatalf("unexpected receipt: %s", line)
				}
				if slices.Contains([]string{"song", "answer", "heard"}, r.Name) && !slices.Equal(r.Tokens, []uint16{1, 3, 5, 0, 10, 9, 8, 5}) {
					t.Fatalf("expected complete phrase: %s", line)
				}
				prev = r.ID
			}
			data, err := os.ReadFile(wav)
			if err != nil || len(data) <= 44 || string(data[:4]) != "RIFF" {
				t.Fatalf("invalid wav %v", err)
			}
		})
	}
	if out, err := exec.Command(exe, "-input", "").CombinedOutput(); err == nil || !strings.Contains(string(out), "at least one input symbol") {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestGoOutput(t *testing.T) {
	source := "../../../examples/first.fari"
	dest := filepath.Join(t.TempDir(), "source.go")
	if err := command([]string{"check", source}); err != nil {
		t.Fatal(err)
	}
	args := []string{"go", "-o", dest, source}
	if err := command(args); err != nil {
		t.Fatal(err)
	}
	if err := command(args); !os.IsExist(err) {
		t.Fatal("refuse to overwrite output", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil || !bytes.Contains(data, []byte("package main")) {
		t.Fatal("expected Go main", err)
	}
	for _, args := range [][]string{{}, {"check", "foo.go"}, {"go", "-o", source, source}, {"run"}, {"unknown", source}} {
		if err := command(args); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestEncoreInput(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs native encore")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	src := filepath.Join(module, "..", "examples", "encore.fari")
	exe := filepath.Join(t.TempDir(), "encore")
	if err := command([]string{"build", "-target", "go", "-o", exe, src}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		name string
		from string
	}{
		{nil, "twist", "a"}, {[]string{"-input", "<07><11>"}, "echo", "b"},
	} {
		out, err := exec.Command(exe, append([]string{"-json"}, tc.args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
		var r struct{ Name, From string }
		if len(lines) != 3 || json.Unmarshal(lines[2], &r) != nil || r.Name != tc.name || r.From != tc.from {
			t.Fatalf("wrong ending: %s", out)
		}
	}
}

func TestFari2LargeSourceCLI(t *testing.T) {
	dir := t.TempDir()
	pad := strings.Repeat("#", limits.V0.SourceBytes+4096) + "\n"
	f2 := filepath.Join(dir, "big2.fari")
	if err := os.WriteFile(f2, []byte(pad+"fari 2\nx = a <say> \"ok\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"check", f2}); err != nil {
		t.Fatalf("faric check >1 MiB fari 2 failed: %v", err)
	}
	goOut := filepath.Join(dir, "big2.go")
	if err := command([]string{"go", "-o", goOut, f2}); err != nil {
		t.Fatalf("faric go >1 MiB fari 2 failed: %v", err)
	}
	data, err := os.ReadFile(goOut)
	if err != nil || !bytes.Contains(data, []byte("Fari source 2")) {
		t.Fatalf("missing Fari source 2 banner: %v", err)
	}

	f1 := filepath.Join(dir, "big1.fari")
	if err := os.WriteFile(f1, []byte("fari 1\nx = a <say> \"ok\"\n"+pad), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"check", f1}); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("expected 1 MiB error for fari 1, got %v", err)
	}

	exact16 := make([]byte, limits.V1.SourceBytes)
	const head = "fari 2\nx = a <say> \"ok\"\n"
	copy(exact16, head)
	for i := len(head); i < len(exact16); i++ {
		exact16[i] = '#'
	}
	f16 := filepath.Join(dir, "exact16.fari")
	if err := os.WriteFile(f16, exact16, 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"check", f16}); err != nil {
		t.Fatalf("faric check exact 16 MiB fari 2 failed: %v", err)
	}

	fOver := filepath.Join(dir, "over16.fari")
	if err := os.WriteFile(fOver, append(exact16, '#'), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"check", fOver}); err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatalf("expected 16 MiB error for fari 2, got %v", err)
	}
}

func TestGameCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.fari")
	output := filepath.Join(dir, "demo.js")
	if err := os.WriteFile(path, []byte("fari 4\nexport game demo\nfn start()\nend\nend\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"check", path}, {"explain", path}, {"game", "-o", output, path}} {
		if err := command(args); err != nil {
			t.Fatal(err)
		}
	}
	if err := command([]string{"canvas", path}); err == nil {
		t.Fatal("accepted game for canvas")
	}
	if b, err := os.ReadFile(output); err != nil || !bytes.Contains(b, []byte("function fari_demo()")) {
		t.Fatalf("missing game output: %v", err)
	}
}

func TestJSAndPythonCommandsAndGate(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join("..", "..", "grammar", "stream_policy.fari")
	src, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatal(err)
	}

	// Gate wrappers expose parity with CompileSwift / CompileGoHTML.
	jsOut, err := compiler.CompileJS(src, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true})
	if err != nil {
		t.Fatalf("compiler.CompileJS: %v", err)
	}
	if len(jsOut.Code) == 0 || len(jsOut.DTS) == 0 {
		t.Fatalf("compiler.CompileJS returned empty code or dts")
	}
	pyOut, err := compiler.CompilePython(src, codegen.PythonOptions{Package: "stream.policy", Stubs: true})
	if err != nil {
		t.Fatalf("compiler.CompilePython: %v", err)
	}
	if len(pyOut.Code) == 0 || len(pyOut.Stubs) == 0 {
		t.Fatalf("compiler.CompilePython returned empty code or stubs")
	}

	// CLI dispatch via command(): js, python, py alias, and -h help.
	if err := command([]string{"js", "-h"}); err != nil {
		t.Fatalf("command(js -h): %v", err)
	}
	if err := command([]string{"python", "-h"}); err != nil {
		t.Fatalf("command(python -h): %v", err)
	}
	if err := command([]string{"py", "-h"}); err != nil {
		t.Fatalf("command(py -h): %v", err)
	}

	outMjs := filepath.Join(dir, "policy.mjs")
	if err := command([]string{"js", "-dts", "-o", outMjs, policyPath}); err != nil {
		t.Fatalf("command(js): %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "policy.d.ts")); err != nil {
		t.Fatalf("expected sibling policy.d.ts: %v", err)
	}

	outPy := filepath.Join(dir, "policy.py")
	if err := command([]string{"python", "-stubs", "-o", outPy, policyPath}); err != nil {
		t.Fatalf("command(python): %v", err)
	}
	outPyAlias := filepath.Join(dir, "policy_alias.py")
	if err := command([]string{"py", "-stubs", "-o", outPyAlias, policyPath}); err != nil {
		t.Fatalf("command(py): %v", err)
	}
	bPy, err := os.ReadFile(outPy)
	if err != nil {
		t.Fatal(err)
	}
	bAlias, err := os.ReadFile(outPyAlias)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bPy, bAlias) {
		t.Fatalf("python and py alias produced different output")
	}
	if !bytes.Contains(bPy, []byte("FARI_CONTRACT_SHA256")) {
		t.Fatalf("expected FARI_CONTRACT_SHA256 in python output")
	}
	bJSSrc, err := os.ReadFile(outMjs)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(bJSSrc, []byte("FARI_CONTRACT_SHA256")) {
		t.Fatalf("expected FARI_CONTRACT_SHA256 in js output")
	}
}
