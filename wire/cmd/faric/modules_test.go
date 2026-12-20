package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/modules"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestAsyncModulesCLI(t *testing.T) {
	const base = "example.org/replay/"
	const fixtures = "../../fari4/modules/testdata/"
	const consumer = fixtures + "votes.fari"
	dir := t.TempDir()
	file := filepath.Join(dir, base+"policy.fari")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(fixtures + "policy.fari")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, src, 0600); err != nil {
		t.Fatal(err)
	}
	contract := filepath.Join(dir, base+"policy.json")
	if err := command([]string{"interface", "-module", base + "policy", "-o", contract, file}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(contract)
	if err != nil {
		t.Fatal(err)
	}
	var iface modules.Interface
	if err := json.Unmarshal(data, &iface); err != nil {
		t.Fatal(err)
	}
	args := func(op string, flags ...string) []string {
		cmd := []string{op, "-module", base + "votes", "-modules", dir}
		return append(append(cmd, flags...), consumer)
	}
	if _, err := captureCommandStdout(t, args("check")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "votes.go")
	if err := command(args("go", "-package", "votes", "-o", dst)); err != nil {
		t.Fatal(err)
	}
	code, err := os.ReadFile(dst)
	if err != nil || !bytes.Contains(code, []byte("f4_dep_0.Accepts(")) {
		t.Fatalf("missing checked import: %v\n%s", err, code)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	report, err := captureCommandStdout(t, args("explain", "-interfaces-only", "-json"))
	if err != nil {
		t.Fatal(err)
	}
	var rep spec.ExplainReport
	if err := json.Unmarshal([]byte(report), &rep); err != nil || rep.Imports[base+"policy"] != iface.InterfaceDigest || rep.Module != base+"votes" {
		t.Fatalf("explain: %v\n%s", err, report)
	}
	if _, err := captureCommandStdout(t, args("check", "-interfaces-only")); err != nil {
		t.Fatal(err)
	}
	var diagnostic string
	for _, cmd := range [][]string{args("check"), args("explain"), args("interface"), args("go", "-package", "votes")} {
		_, err := captureCommandStdout(t, cmd)
		if err == nil || !strings.Contains(err.Error(), "votes.fari:2:1") {
			t.Fatalf("%v: %v", cmd, err)
		}
		if diagnostic != "" && err.Error() != diagnostic {
			t.Fatalf("build/editor disagreement:\n%s\n%s", diagnostic, err)
		}
		diagnostic = err.Error()
	}
	for _, cmd := range [][]string{
		{"interface", consumer},
		{"check", "-modules", dir, consumer},
		{"check", consumer},
		{"explain", consumer},
		args("go"),
		args("go", "-package", "votes", "-async"),
	} {
		if _, err := captureCommandStdout(t, cmd); err == nil {
			t.Fatalf("%v should have failed", cmd)
		}
	}
}
