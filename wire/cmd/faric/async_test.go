package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAsyncTargets(t *testing.T) {
	const actor = "../../internal/observation/internal/mediapolicy/actor.fari"
	src, err := os.ReadFile(actor)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, tc := range []struct {
		file, want string
		flags      []string
	}{
		{"probe.go", "func OpenActor", []string{"go", "-async", "-package", "probe"}},
		{"probe.erl", "-module('probe')", []string{"erlang", "-async"}},
	} {
		path := filepath.Join(dir, tc.file)
		if err := command(append(tc.flags, "-o", path, actor)); err != nil {
			t.Fatal(err)
		}
		out, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(out, []byte(tc.want)) || !bytes.Contains(out, fmt.Appendf(nil, "%x", sha256.Sum256(src))) {
			t.Fatalf("%s: expected actor and source digest, got error %v", tc.file, err)
		}
	}
	for _, args := range [][]string{
		{"go", "-async", actor},
		{"go", "-async", "-package", "probe", "-custody", actor},
		{"go", "-async", "-package", "probe", "-html", actor},
		{"go", "-async", "-package", "probe", "-func", "Else", actor},
		{"erlang", "-async", "../../../examples/actors.fari"},
	} {
		if err := command(args); err == nil || !strings.Contains(err.Error(), "-async") {
			t.Errorf("%v: expected explicit rejection, got %v", args, err)
		}
	}
	// Unsupported declarations must not disappear during IR lowering.
	bad := filepath.Join(dir, "input.fari")
	if err := os.WriteFile(bad, append(src, []byte("\ninput fallback: UInt\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"erlang", "-async", bad}); err == nil || !strings.Contains(err.Error(), "F4-TARGET") {
		t.Fatalf("mixed actor library and input: %v", err)
	}
}
