package compiler

import (
	"fmt"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func TestLoopSyntax(t *testing.T) {
	src := []byte(`fari 1
memory sensory
    codec gorilla
    retain 4096
    persist
end
cue = a <say><09>
repeat 2
    for obs answer in sensory last 8
        heard = a <say> $obs
        proposal = b <echo> $answer @heard
        if recalled $heard $proposal 0.75
            echo = b <echo> $cue @cue
            break
        end
    end
end`)
	out, err := Generate(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		code  []byte
		attrs []string
	}{
		{out.Go, []string{`s.Gorilla("sensory", 4096, 16)`, "for range 2", "s.Recent(8, step)", "stage.Release(&v_cue)"}},
		{out.Rust, []string{`s.gorilla("sensory", 4096, 16)`, "for _ in 0..2", "s.recent(8, step)", "drop(v_cue)"}},
	} {
		prev := -1
		for _, part := range c.attrs {
			at := strings.Index(string(c.code), part)
			if at <= prev {
				t.Fatal("missing or out of order", part)
			}
			prev = at
		}
	}
	// New keywords still work as ordinary legacy receipt names.
	if _, err := Generate([]byte("fari 1\nmemory = a <say><09>\nfor = a <say><00>\nrepeat = a <say><03>")); err != nil {
		t.Fatal(err)
	}
}

func TestLoopChecks(t *testing.T) {
	const mem = "memory sensory\ncodec gorilla\nretain 8\npersist\nend\n"
	const cue = "cue = a <say><01>\n"
	for _, tc := range []struct{ src, why string }{
		{"memory ../bad\n" + cue, "memory NAME"},
		{"memory s\ncodec raw\nend\n" + cue, "codec gorilla"},
		{"memory s\ncodec gorilla\ncodec gorilla\nend\n" + cue, "duplicate"},
		{"memory s\ncodec gorilla\npersist\nend\n" + cue, "retain"},
		{"memory s\npage 4097\nend\n" + cue, "4096"},
		{"memory s\nretain 0\nend\n" + cue, "1048576"},
		{"memory s\ncodec gorilla", "missing end"},
		{"repeat 0\n" + cue + "end", "integer"},
		{"repeat 3\nend", "empty loop"},
		{"repeat 2\n" + cue, "missing end"},
		{"repeat 17\nrepeat 16\n" + cue + "end\nend", "expanded"},
		{cue + "break", "requires a loop"},
		{"repeat 2\nbreak\n" + cue + "end", "unreachable"},
		{"repeat 2\np = a <part><03>\nbreak\nend", "finish streams"},
		{"repeat 3\n" + cue + "serve / $cue\nend", "outside a loop"},
		{cue + "q = b <which> @cue\nrepeat 2\nx = a <clarify> $cue @q\nend", "this iteration"},
		{"repeat 2\n" + cue + "end\nz = b <echo> $cue @cue", "unknown payload"},
		{mem + "for x y in other last 3\n" + cue + "end", "unknown memory"},
		{mem + "for x x in sensory last 3\n" + cue + "end", "distinct"},
		{mem + "for x y in sensory last 3\nz = b <echo> $x @y\nend", "unknown receipt"},
		{mem + "for x y in sensory last 3\nremember $x $y 1\nend", "verified"},
	} {
		if _, err := Generate([]byte("fari 1\n" + tc.src)); err == nil || !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%q: wanted %s, got %v", tc.src, tc.why, err)
		}
	}
}

func TestFari2LoopLimits(t *testing.T) {
	// LoopCount boundary (repeat 4096 passes, 4097 fails).
	if _, err := Generate([]byte(fmt.Sprintf("fari 2\nrepeat %d\nx = a <say><00>\nend", limits.V1.LoopCount))); err != nil {
		t.Fatalf("exact repeat 4096 failed: %v", err)
	}
	if _, err := Generate([]byte(fmt.Sprintf("fari 2\nrepeat %d\nx = a <say><00>\nend", limits.V1.LoopCount+1))); err == nil || !strings.Contains(err.Error(), "1 to 4096") {
		t.Fatalf("expected LoopCount error, got %v", err)
	}

	// Memory recent LoopCount + MemoryPageRows (65536 passes, 65537 fails).
	mem := fmt.Sprintf("fari 2\nmemory s\ncodec gorilla\nretain 8\npage %d\npersist\nend\n", limits.V1.MemoryPageRows)
	if _, err := Generate([]byte(mem + fmt.Sprintf("for obs dec in s last %d\nx = a <say> $obs\nend", limits.V1.LoopCount))); err != nil {
		t.Fatalf("exact fari 2 memory page/last failed: %v", err)
	}
	if _, err := Generate([]byte(mem + fmt.Sprintf("for obs dec in s last %d\nx = a <say> $obs\nend", limits.V1.LoopCount+1))); err == nil || !strings.Contains(err.Error(), "1 to 4096") {
		t.Fatalf("expected recent LoopCount error, got %v", err)
	}
	overPage := fmt.Sprintf("fari 2\nmemory s\ncodec gorilla\nretain 8\npage %d\npersist\nend\ncue = a <say><00>", limits.V1.MemoryPageRows+1)
	if _, err := Generate([]byte(overPage)); err == nil || !strings.Contains(err.Error(), "1 to 65536") {
		t.Fatalf("expected MemoryPageRows error, got %v", err)
	}

	// Nested loop ExpandedWork boundary: 64 * 64 = 4096 passes, 65 * 64 = 4160 fails.
	if _, err := Generate([]byte("fari 2\nrepeat 64\nrepeat 64\nx = a <say><00>\nend\nend")); err != nil {
		t.Fatalf("exact 4096 nested loop work failed: %v", err)
	}
	if _, err := Generate([]byte("fari 2\nrepeat 65\nrepeat 64\nx = a <say><00>\nend\nend")); err == nil || !strings.Contains(err.Error(), "4096 instructions") {
		t.Fatalf("expected nested ExpandedWork error, got %v", err)
	}

	// Fari 1 retains V0 loop limits (repeat 257 fails).
	if _, err := Generate([]byte("fari 1\nrepeat 257\nx = a <say><00>\nend")); err == nil || !strings.Contains(err.Error(), "1 to 256") {
		t.Fatalf("fari 1 repeat 257: got %v", err)
	}
}
