package examples

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeStandaloneGoMod(t *testing.T, dir, modPath string) {
	t.Helper()
	goMod := "module " + modPath + "\n\ngo 1.26.0\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
}

func offlineGoEnv(base []string) []string {
	env := make([]string, 0, len(base)+4)
	for _, kv := range base {
		switch {
		case strings.HasPrefix(kv, "GOWORK="),
			strings.HasPrefix(kv, "GOPROXY="),
			strings.HasPrefix(kv, "GOTOOLCHAIN="),
			strings.HasPrefix(kv, "GOFLAGS="):
			continue
		default:
			env = append(env, kv)
		}
	}
	return append(env,
		"GOWORK=off",
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
		"GOFLAGS=",
	)
}

func runOfflineGo(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = offlineGoEnv(os.Environ())
	return cmd.CombinedOutput()
}

func TestExamplesStandaloneGoEnvIsolatesOuterGoWork(t *testing.T) {
	t.Parallel()

	env := offlineGoEnv([]string{
		"PATH=/usr/bin",
		"GOWORK=/tmp/outer/go.work",
		"GOPROXY=https://proxy.example.invalid",
		"GOTOOLCHAIN=auto",
		"GOFLAGS=-mod=vendor",
	})
	seen := make(map[string]int, 5)
	vals := make(map[string]string, 5)
	for _, kv := range env {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			seen[parts[0]]++
			vals[parts[0]] = parts[1]
		}
	}
	for k, want := range map[string]string{
		"GOWORK":      "off",
		"GOPROXY":     "off",
		"GOTOOLCHAIN": "local",
		"GOFLAGS":     "",
	} {
		if seen[k] != 1 || vals[k] != want {
			t.Fatalf("offlineGoEnv %s: count=%d val=%q, want count=1 val=%q", k, seen[k], vals[k], want)
		}
	}

	outerDir := t.TempDir()
	outerMod := filepath.Join(outerDir, "modA")
	if err := os.MkdirAll(outerMod, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStandaloneGoMod(t, outerMod, "example.com/ex_outer_mod")
	outerWork := filepath.Join(outerDir, "go.work")
	if err := os.WriteFile(outerWork, []byte("go 1.26.0\n\nuse ./modA\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	soloDir := t.TempDir()
	writeStandaloneGoMod(t, soloDir, "example.com/ex_isolated_solo")
	if err := os.WriteFile(filepath.Join(soloDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	modBytes, err := os.ReadFile(filepath.Join(soloDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(modBytes), "replace ") {
		t.Fatalf("standalone go.mod must not contain replace directives:\n%s", string(modBytes))
	}

	unisolated := exec.Command("go", "vet", "./...")
	unisolated.Dir = soloDir
	unisolated.Env = append(offlineGoEnv(os.Environ()), "GOWORK="+outerWork)
	if out, uErr := unisolated.CombinedOutput(); uErr == nil {
		t.Fatalf("expected unisolated go vet with outer GOWORK=%s to fail, output:\n%s", outerWork, string(out))
	}

	envCmd := exec.Command("go", "env", "GOWORK", "GOPROXY")
	envCmd.Dir = soloDir
	envCmd.Env = offlineGoEnv(append(os.Environ(), "GOWORK="+outerWork, "GOPROXY=https://proxy.example.invalid"))
	if out, eErr := envCmd.CombinedOutput(); eErr != nil || strings.TrimSpace(string(out)) != "off\noff" {
		t.Fatalf("isolated go env GOWORK GOPROXY = %q (err=%v), want off/off", string(out), eErr)
	}
	if out, vErr := runOfflineGo(soloDir, "vet", "./..."); vErr != nil {
		t.Fatalf("runOfflineGo standalone vet failed: %v\n%s", vErr, string(out))
	}
}
