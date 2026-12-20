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

func TestAsyncElixirClient(t *testing.T) {
	const actor = "../../internal/observation/internal/mediapolicy/actor.fari"
	dir := t.TempDir()
	client, server := filepath.Join(dir, "client.ex"), filepath.Join(dir, "probe.erl")
	if err := command([]string{"erlang", "-elixir", client, actor}); err == nil {
		t.Fatal("Elixir client accepted without -async")
	}
	run := func(path string) error {
		return command([]string{"erlang", "-async", "-elixir", path, "-o", server, actor})
	}
	if err := run("client.txt"); err == nil {
		t.Fatal("invalid client path accepted")
	}
	if err := run(client); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(client)
	if err != nil || !bytes.Contains(src, []byte("@server :probe")) {
		t.Fatalf("client does not target generated module: %v", err)
	}
	retry := filepath.Join(dir, "retry.ex")
	if err := run(retry); err == nil {
		t.Fatal("overwrote existing server")
	}
	if _, err := os.Stat(retry); !os.IsNotExist(err) {
		t.Fatalf("client should be rolled back after server write failure: %v", err)
	}
}
