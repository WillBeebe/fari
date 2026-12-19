package main

import (
	"os"
	"path/filepath"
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
