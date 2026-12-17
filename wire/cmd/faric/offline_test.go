package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Build the public compiler as a user with no cached external modules.
func standaloneCompiler(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "faric")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly", "GOMODCACHE="+filepath.Join(dir, "modules"), "GOPROXY=off", "GOSUMDB=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline faric build: %v\n%s", err, out)
	}
	return bin
}

func TestOfflineDecisionCompiler(t *testing.T) {
	bin := standaloneCompiler(t)
	dir := t.TempDir()
	t.Setenv("FARI_WIRE", dir)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOMODCACHE", filepath.Join(dir, "modules"))
	src := "../../../examples/fari2/task_tier.fari"
	if out, err := exec.Command(bin, "check", src).CombinedOutput(); err != nil || !strings.Contains(string(out), "OK") {
		t.Fatalf("offline check: %v\n%s", err, out)
	}
	file := filepath.Join(dir, "policy.go")
	if out, err := exec.Command(bin, "go", "-package", "policy", "-o", file, src).CombinedOutput(); err != nil {
		t.Fatalf("offline emission: %v\n%s", err, out)
	}
	cmd := exec.Command("go", "build", file)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline build: %v\n%s", err, out)
	}
}
