package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/score"
)

func TestSixBitStreamProfile(t *testing.T) {
	for _, tc := range []struct {
		version, word string
		ok            bool
	}{
		{"1", "<15>", true}, {"2", "<15>", true}, {"3", "<15>", true},
		{"1", "<16>", false}, {"2", "<16>", false}, {"3", "<16>", true},
		{"3", "<63>", true}, {"3", "<64>", false}, {"3", "<99>", false},
		{"3", "<1>", false}, {"3", "<000>", false},
	} {
		for _, body := range []string{"x = a <say>" + tc.word, "input " + tc.word + "\nx = a <say> $input"} {
			_, err := compiler.Generate([]byte("fari " + tc.version + "\n" + body))
			if (err == nil) != tc.ok {
				t.Errorf("%s: %s, %v", tc.version, body, err)
			}
		}
	}
}

func TestDualFari3FromAudio(t *testing.T) {
	if testing.Short() {
		t.Skip("runs both native backends")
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
	wav := filepath.Join(dir, "source.wav")
	run := filepath.Join(dir, "run.wav")
	path := "../../../examples/fari3/answer.fari"
	if err := command([]string{"check", "-wav", wav, path}); err != nil {
		t.Fatal(err)
	}
	// Keep zeroes, exceed the old alphabet and vary every one of the five
	// positions. The dual runner publishes only byte-identical recordings.
	phrase := []uint16{63, 62, 0, 32, 16}
	if err := command([]string{"run", wav, "-plan", "-input", notation.Spell(phrase), "-wav", run}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(run)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	src, events, err := score.ReadPerformance(f)
	if err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(src, orig) {
		t.Fatal("source changed", err)
	}
	if len(events) != 3 || events[1].Kind != "say" || events[2].Kind != "echo" {
		t.Fatalf("%+v", events)
	}
	for _, e := range events {
		if !strings.Contains(strings.Join(e.Fields, " "), notation.Spell(phrase)) {
			t.Fatalf("lost input: %+v", e)
		}
	}
}
