package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/internal/compare"
	"github.com/WillBeebe/fari/wire/stage"
	"github.com/WillBeebe/fari/wire/timeline"
)

func TestNativeMemoryLoops(t *testing.T) {
	if testing.Short() {
		t.Skip("native target integration")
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
	store := timeline.Store{Dir: filepath.Join(dir, "sensory"), Seat: "demo"}
	args := []string{"-memory", dir, "-seat", "demo"}
	run := func(exe string, extra ...string) (string, stage.Plan) {
		t.Helper()
		var out, diag bytes.Buffer
		if err := compare.Streams(exe, exe+"-rust", append(args, extra...), &out, &diag, nil); err != nil {
			t.Fatal(err)
		}
		var p stage.Plan
		if diag.Len() != 0 {
			if err := json.Unmarshal(diag.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
		}
		return out.String(), p
	}
	exe := filepath.Join(dir, "learn")
	if err := command([]string{"build", "-o", exe, filepath.Join(module, "..", "examples", "afterimage.fari")}); err != nil {
		t.Fatal(err)
	}
	out, plan := run(exe, "-plan")
	if len(plan.Writes) != 3 || strings.Count(out, "question") != 3 {
		t.Fatal(out, plan)
	}
	if _, err := os.Stat(store.Dir); !os.IsNotExist(err) {
		t.Fatal("plan created files")
	}
	run(exe)
	head, err := store.Read(nil)
	if err != nil || head.Events != 3 || head.Blocks != 1 {
		t.Fatal(head, err)
	}
	out, plan = run(exe, "-plan")
	if len(plan.Writes) != 0 || plan.Memory.Decoded != 3 || strings.Count(out, "motif") != 3 {
		t.Fatal(plan, out)
	}
	// The outer repeat reuses the original receipt. Breaking from the
	// inner loop must skip the next three pages on every iteration.
	src := filepath.Join(dir, "stop.fari")
	if err := os.WriteFile(src, []byte(`fari 1
memory sensory
    codec gorilla
    retain 8
    page 2
    persist
end
cue = a <say><00>
repeat 2
    for obs answer in sensory last 8
        heard = a <say> $obs
        decision = b <echo> $answer @heard
        if recalled $heard $decision 0.75
            echo = b <echo> $cue @cue
            break
        end
    end
end`), 0600); err != nil {
		t.Fatal(err)
	}
	rows := make([]timeline.Event, 8)
	for i := range rows {
		rows[i] = timeline.Event{Time: head.Last + uint64(i), Observation: uint64(0x11 + i), Decision: 0x19, Confidence: .8}
	}
	head, err = store.AppendIndexed(head.Digest, rows, 2)
	if err != nil {
		t.Fatal(err)
	}
	exe = filepath.Join(dir, "stop")
	if err := command([]string{"build", "-o", exe, src}); err != nil {
		t.Fatal(err)
	}
	out, plan = run(exe, "-plan")
	if strings.Count(out, "<say><01>") != 2 || strings.Count(out, "<echo><00>") != 2 || plan.Memory.Decoded != 2 || plan.Head != head.Digest {
		t.Fatal(out, plan)
	}
	if err := compare.Streams(exe, exe+"-rust", nil, io.Discard, io.Discard, nil); err == nil {
		t.Fatal("persistent memory ran without a root")
	}
}
