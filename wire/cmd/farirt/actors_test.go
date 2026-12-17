//go:build cgo && (darwin || linux)

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/WillBeebe/comlink/experiments/fari/wire/actor"
	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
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

func TestActorV2StructLayoutAndBounds(t *testing.T) {
	inSize, outSize := actorV2StructSizes()
	ptrSize := unsafe.Sizeof(uintptr(0))
	if inSize < 2*ptrSize || outSize < ptrSize {
		t.Fatalf("unexpectedly small v2 struct sizes: in=%d out=%d", inSize, outSize)
	}
	// Verify fixed [256] token buffers were replaced cleanly with pointer+length fields.
	if inSize >= 1024 || outSize >= 512 {
		t.Fatalf("v2 struct sizes appear to retain fixed [256] arrays: in=%d out=%d", inSize, outSize)
	}
	if got := fariActorsV2LayoutCheck(2, inSize, outSize); got == 0 {
		t.Fatal("FariActorsV2 accepted invalid version 2")
	}
	if got := fariActorsV2LayoutCheck(1, inSize-1, outSize); got == 0 {
		t.Fatal("FariActorsV2 accepted mismatched inputSize")
	}
	if got := fariActorsV2LayoutCheck(1, inSize, outSize-1); got == 0 {
		t.Fatal("FariActorsV2 accepted mismatched outputSize")
	}

	reply300 := make([]uint16, 300)
	if n, err := awaitTokensCapForTest(reply300, 300, limits.V1.FrameSymbols); err != nil || n != 300 {
		t.Fatalf("awaitTokensCapForTest v1 exact fit = (%d, %v), want (300, nil)", n, err)
	}
	if _, err := awaitTokensCapForTest(reply300, 299, limits.V1.FrameSymbols); err == nil || !strings.Contains(err.Error(), "exceeds output capacity") {
		t.Fatalf("awaitTokensCapForTest dstCap overflow err = %v", err)
	}
	if _, err := awaitTokensCapForTest(reply300, 300, limits.V0.FrameSymbols); err == nil || !strings.Contains(err.Error(), "exceeds 256 tokens") {
		t.Fatalf("awaitTokensCapForTest v0 limit err = %v", err)
	}
}
