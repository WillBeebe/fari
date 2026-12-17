package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/internal/compare"
)

// Exercise real code generators, both compilers, the Rust C ABI and live pairs.
func TestDualNative(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Go and Rust programs")
	}
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skip("rustc unavailable")
	}
	if out, _ := exec.Command("go", "env", "CGO_ENABLED").Output(); strings.TrimSpace(string(out)) != "1" {
		t.Skip("needs cgo")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	dir := t.TempDir()
	file, exe := filepath.Join(dir, "test.fari"), filepath.Join(dir, "test")
	src := `fari 1
input <04><08>
begin = a <part> "H"
hello = a <end> "i" @begin
heard = b <echo> $hello @hello
reply = a <say> $input
if input == reply
    expect hello == heard
    serve / $heard
else
    guess = b <which> @reply
    repair = a <clarify> $hello @guess
end
check = b <say> "H"
expect check == reply`
	if err := os.WriteFile(file, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"build", "-o", exe, file}); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	wav := filepath.Join(dir, "test.wav")
	if err := compare.Streams(exe, exe+"-rust", []string{"-text", "-plan", "-wav", wav}, &out, &diag, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Hi\nHi\nH\nH\n" || diag.String() != "{\"/\":\"Hi\\n\"}\n" {
		t.Fatalf("got %q, %q", out.String(), diag.String())
	}
	out.Reset()
	diag.Reset()
	err = compare.Streams(exe, exe+"-rust", []string{"-input", "<04><09>", "-plan", "-wav", wav + ".bad"}, &out, &diag, nil)
	if err == nil || strings.Count(err.Error(), "expect check == reply failed") != 2 || out.Len() != 0 || diag.Len() != 0 {
		t.Fatalf("expected two failed checks, got %v", err)
	}
	if _, err := os.Stat(wav + ".bad"); !os.IsNotExist(err) {
		t.Fatal("published failed score")
	}
}
