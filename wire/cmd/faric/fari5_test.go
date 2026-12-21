package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestConversationCLI(t *testing.T) {
	const name = "../../../examples/fari5/caption.fari"
	src, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", name}); err != nil {
		t.Fatal(err)
	}
	formatted, err := captureCommandStdout(t, []string{"fmt", name})
	if err != nil || formatted != string(src) {
		t.Fatalf("format: %v %q", err, formatted)
	}
	data, err := captureCommandStdout(t, []string{"explain", "-json", name})
	var report spec.ExplainReport
	if err != nil || json.Unmarshal([]byte(data), &report) != nil || report.Dimensions["audience"] != "reader" || report.InterfaceDigest == "" || report.InferredEffects["host"] == "" {
		t.Fatalf("explain: %v %s", err, data)
	}
	if _, err := compiler.Play(src, "answer"); err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, tc := range []struct {
		args []string
		file string
	}{
		{[]string{"rust"}, "bad.rs"},
		{[]string{"swift"}, "bad.swift"},
		{[]string{"go", "-trace"}, "bad.go"},
		{[]string{"go", "-package", "main"}, "bad.go"},
		{[]string{"build", "-target", "both"}, "bad"},
		{[]string{"erlang", "-async", "-elixir", filepath.Join(dir, "bad.ex")}, "bad.erl"},
	} {
		args := append(tc.args, "-o", filepath.Join(dir, tc.file), name)
		err := command(args)
		if err == nil || !strings.Contains(err.Error(), "F5-TARGET") {
			t.Fatalf("%v: %v", args, err)
		}
		if _, err := os.Stat(filepath.Join(dir, tc.file)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("wrote output on refusal", entries, err)
	}
	for _, tc := range []struct {
		args []string
		file string
	}{
		{[]string{"erlang", "-async"}, "caption.erl"},
		{[]string{"go", "-async", "-package", "caption"}, "caption.go"},
	} {
		file := filepath.Join(dir, tc.file)
		if err := command(append(tc.args, "-o", file, name)); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(file); err != nil || !bytes.Contains(got, []byte(report.SourceDigest)) {
			t.Fatalf("%s: %v, missing source pin", tc.file, err)
		}
	}
	// An empty module cache must suffice for building the compiler. Running
	// generated code uses the host's installed wire/media dependencies.
	bin := standaloneCompiler(t)
	wire, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	input, err := os.ReadFile("../../../examples/fari5/caption.json")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "run", name)
	cmd.Env = append(os.Environ(), "FARI_WIRE="+wire, "GOWORK=off", "GOPROXY=off")
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil || bytes.Count(out, []byte("\n")) != 5 || !bytes.Contains(out, []byte(`"Status":"final","Verdict":"yes","Revision":4`)) {
		t.Fatalf("%v: %s", err, out)
	}
}
