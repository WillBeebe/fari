package main

import (
	"bytes"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/internal/compare"
	"github.com/WillBeebe/fari/wire/timeline"
)

func TestDualMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("native Go and Rust integration")
	}
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skip("needs rustc")
	}
	if b, _ := exec.Command("go", "env", "CGO_ENABLED").Output(); strings.TrimSpace(string(b)) != "1" {
		t.Skip("needs cgo")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	dir := t.TempDir()
	exe := filepath.Join(dir, "observe")
	src := filepath.Join(module, "..", "examples", "remember.fari")
	if err := command([]string{"build", "-o", exe, src}); err != nil {
		t.Fatal(err)
	}
	store := timeline.Store{Dir: dir, Seat: "demo"}
	args := []string{"-memory", dir, "-seat", "demo"}
	run := func(extra ...string) string {
		var out bytes.Buffer
		if err := compare.Streams(exe, exe+"-rust", append(args, extra...), &out, io.Discard, nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	check := func(count uint64) {
		h, err := store.Read(nil)
		if err != nil || h.Events != count {
			t.Fatalf("expected %d committed events, got %+v %v", count, h, err)
		}
	}
	run("-plan")
	check(0)
	if !strings.Contains(run(), "question") {
		t.Fatal("cold path")
	}
	check(1)
	for _, bin := range []string{exe, exe + "-rust"} {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "reprise") {
			t.Fatalf("%s: %v %s", bin, err, out)
		}
	}
	check(1)
	if !strings.Contains(run("-input", "<04><11>"), "question") {
		t.Fatal("conflated different word lengths")
	}
	check(2)
	if out, err := exec.Command(exe, "-memory", dir, "-seat", "other").CombinedOutput(); err != nil || !strings.Contains(string(out), "question") {
		t.Fatalf("seat isolation %s %v", out, err)
	}
	check(2)
}
