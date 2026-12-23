package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exercise the public gate against a package that ordinary go test reports as
// passing. The CLI suite runs first, so no media implementations are needed.
func TestMediaGate(t *testing.T) {
	dir := t.TempDir()
	checker := filepath.Join(dir, "faricheck.exe")
	if out, err := goCommand("build", "-mod=readonly", "-o", checker, ".").CombinedOutput(); err != nil {
		t.Fatalf("build faricheck: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/probe\n\ngo 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(dir, "cmd", "faric")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	const src = `package main
import "testing"
func TestMediaOffline(t *testing.T) {}
func TestMediaRejected(t *testing.T) {}
func TestOfflineDecisionCompiler(t *testing.T) {}
`
	for _, tc := range []struct{ name, before, after, problem string }{
		{"missing", "func TestMediaOffline(t *testing.T) {}", "", "missing passes [TestMediaOffline]"},
		{"renamed", "TestMediaRejected", "TestMediaRejectedOld", "missing passes [TestMediaRejected]"},
		{"skipped", "TestOfflineDecisionCompiler(t *testing.T) {}", "TestOfflineDecisionCompiler(t *testing.T) { t.Skip() }", "skipped [TestOfflineDecisionCompiler]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := strings.Replace(src, tc.before, tc.after, 1)
			if err := os.WriteFile(filepath.Join(pkg, "media_test.go"), []byte(fixture), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(checker, "media")
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.problem) {
				t.Fatalf("want nonzero exit and %q, got %v\n%s", tc.problem, err, out)
			}
		})
	}
}

func TestMediaSuitesPolicy(t *testing.T) {
	byPkg := map[string]suite{}
	for _, s := range mediaSuites {
		byPkg[s.pkg] = s
	}
	cli, ok := byPkg["./cmd/faric"]
	if !ok {
		t.Fatal("missing ./cmd/faric suite")
	}
	for _, req := range []string{"TestMediaOffline", "TestMediaRejected", "TestOfflineDecisionCompiler"} {
		if !slices.Contains(cli.required, req) {
			t.Fatalf("./cmd/faric missing required test %q", req)
		}
	}
	for _, pkg := range []string{"./million", "./spectral", "./picture"} {
		s, ok := byPkg[pkg]
		if !ok {
			t.Fatalf("missing %s suite", pkg)
		}
		if !s.race {
			t.Fatalf("suite %s must run with -race", pkg)
		}
		if len(s.required) == 0 {
			t.Fatalf("suite %s has no required tests", pkg)
		}
	}
}

func TestMediaRaceSuiteEnforcement(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/mediaprobe\n\ngo 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(dir, "million")
	if err := os.MkdirAll(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	const src = `package million
import "testing"
func TestVectors(t *testing.T) {}
func TestReject(t *testing.T) {}
`
	suites := []suite{{
		pkg:      "./million",
		race:     true,
		required: []string{"TestVectors", "TestReject"},
	}}
	writeTest := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(pkgDir, "million_test.go"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeTest(src)
	var out bytes.Buffer
	if err := runMediaSuites(dir, &out, suites, []string{"./million"}); err != nil {
		t.Fatalf("valid suite failed: %v\n%s", err, out.String())
	}
	for _, tc := range []struct{ name, before, after, problem string }{
		{"missing", "func TestVectors(t *testing.T) {}", "", "missing passes [TestVectors]"},
		{"renamed", "TestReject", "TestRejectRenamed", "missing passes [TestReject]"},
		{"skipped", "TestReject(t *testing.T) {}", "TestReject(t *testing.T) { t.Skip() }", "skipped [TestReject]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTest(strings.Replace(src, tc.before, tc.after, 1))
			out.Reset()
			err := runMediaSuites(dir, &out, suites, nil)
			if err == nil || !strings.Contains(err.Error(), tc.problem) {
				t.Fatalf("want %q, got %v", tc.problem, err)
			}
		})
	}
}
