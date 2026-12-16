//go:build cgo && (darwin || linux)

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/actor"
	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

// Exercise the real Rust callback ABI independently of the source compiler.
// Each handler checks its own memory and the preceding verified message.
func TestNativeActorABI(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the native actor archive")
	}
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skip("rustc unavailable")
	}
	tmp := t.TempDir()
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	run := func(limit time.Duration, name string, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		defer cancel()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		return out
	}
	source := filepath.Join(tmp, "actors.rs")
	code := append(read("testdata/actors.rs"), read("../../compiler/actors.rs")...)
	if err := os.WriteFile(source, code, 0600); err != nil {
		t.Fatal(err)
	}
	run(2*time.Minute, "go", "build", "-mod=readonly", "-trimpath", "-buildmode=c-archive", "-o", filepath.Join(tmp, "libfarirt.a"), ".")
	bin := filepath.Join(tmp, "actors")
	run(2*time.Minute, "rustc", "--edition=2021", "-Dwarnings", source, "-L", "native="+tmp, "-l", "static=farirt", "-o", bin)
	for i, name := range []string{"box0", "box1", "box2", "box3", "sender"} {
		store := timeline.Store{Dir: filepath.Join(tmp, "lab"), Seat: name}
		// Prefix each nibble sequence with the timeline sentinel 1.
		decision := uint64(0x10 + i)
		if name == "sender" {
			decision = 0x145
		}
		row := timeline.Event{Observation: 0x1fffffffffffffff, Decision: decision, Confidence: 0.75}
		if _, err := store.AppendIndexed("", []timeline.Event{row}, 16); err != nil {
			t.Fatal(err)
		}
	}
	got, err := actor.DecodeResults(run(20*time.Second, bin, "-json", "-memory", tmp))
	if err != nil || len(got) != 8 {
		t.Fatalf("got %d exchanges: %v", len(got), err)
	}
	for i := range 4 {
		if got[2*i].Ticket != fmt.Sprintf("next%d", 3-i) || got[2*i+1].Ticket != fmt.Sprintf("first%d", 3-i) {
			t.Fatalf("wrong ticket order at pair %d", i)
		}
	}
}
