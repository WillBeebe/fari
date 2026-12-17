package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/internal/compare"
	"github.com/WillBeebe/fari/wire/timeline"
)

func TestNativeActors(t *testing.T) {
	if testing.Short() {
		t.Skip("native targets")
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
	build := func(name string) string {
		t.Helper()
		bin := filepath.Join(dir, name)
		file := filepath.Join(module, "..", "examples", name+".fari")
		if err := command([]string{"build", "-o", bin, file}); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	var out, diag bytes.Buffer
	run := func(bin string, args ...string) error {
		out.Reset()
		diag.Reset()
		return compare.Actors(bin, bin+"-rust", args, &out, &diag)
	}
	plain := build("actors")
	if err := run(plain, "-text"); err != nil || out.String() != "high\nhigh\nlow\nlow\nlow\nagain\n" {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
	circle := build("answering_circle")
	wav := filepath.Join(dir, "circle.wav")
	args := []string{"-memory", dir, "-json", "-wav", wav}
	if err := run(circle, args...); err == nil || out.Len() != 0 {
		t.Fatal("missing memory must fail before output")
	}
	if _, err := os.Stat(wav); !os.IsNotExist(err) {
		t.Fatal("failed program wrote audio")
	}
	for name, e := range map[string]timeline.Event{
		"caller":   {Observation: 0x110, Decision: 0x101, Confidence: 1},
		"worker_a": {Observation: 0x120, Decision: 0x102, Confidence: 0.75},
		"worker_b": {Observation: 0x130, Decision: 0x103, Confidence: 0.74},
	} {
		store := timeline.Store{Dir: filepath.Join(dir, "sensory"), Seat: name}
		if _, err := store.AppendIndexed("", []timeline.Event{e}, 16); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(circle, args...); err != nil {
		t.Fatal(err)
	}
	results, err := actor.DecodeResults(out.Bytes())
	if err != nil || len(results) != 4 {
		t.Fatal(err, out.String())
	}
	for i, want := range []struct {
		ticket, kind string
		req, res     []uint16
	}{
		{"right", "which", []uint16{0, 1}, []uint16{3, 0}},
		{"left", "refer", []uint16{0, 1}, []uint16{0, 2}},
		{"to_right", "echo", []uint16{3, 0}, []uint16{0, 1}},
		{"to_left", "echo", []uint16{0, 2}, []uint16{0, 1}},
	} {
		got := results[i]
		if got.Ticket != want.ticket || got.Response.Kind != want.kind || !slices.Equal(got.Request.Tokens, want.req) || !slices.Equal(got.Response.Tokens, want.res) {
			t.Errorf("exchange %d: %+v", i, got)
		}
	}
	if stat, err := os.Stat(wav); err != nil || stat.Size() <= 44 {
		t.Fatal("missing score")
	}
}
