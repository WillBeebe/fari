package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/internal/observation"
)

// A third execution path runs the checked transition directly. It shares
// neither target's generated match, record or mailbox implementation.
func reference(t *testing.T, mod *spec.ModuleIR, tr trace) []report {
	t.Helper()
	call := func(fn string, args ...interp.Value) interp.Value {
		res, err := interp.Eval(mod, fn, args, interp.DefaultConfig())
		if err != nil {
			t.Fatalf("interpret %s: %v", fn, err)
		}
		return res.Value
	}
	tags := map[string]interp.Value{}
	for _, choice := range mod.Choices {
		if choice.ID.Name == "Lane" {
			for _, v := range choice.Variants {
				tags[v.Name] = interp.CtorVal(choice.ID, v.Name, v.Tag)
			}
		}
	}
	s := call("initial", interp.UintVal(tr.Epoch))
	var out []report
	for _, event := range tr.Events {
		e := interp.RecordVal(map[string]interp.Value{
			"lane": tags[event.Lane], "valid": interp.BoolVal(!event.Invalid),
			"epoch": interp.UintVal(event.Epoch), "seq": interp.UintVal(event.Seq),
			"level": interp.UintVal(event.Level), "cue": interp.StringVal(event.Cue),
		})
		step := call("next_turn", s, e)
		s = step.Fields["state"]
		reply := step.Fields["reply"].Fields
		out = append(out, report{State: reply["status"].Str, Verdict: reply["verdict"].Str})
	}
	return out
}

func TestConversationSchedules(t *testing.T) {
	requireOTP(t, "bash")
	src, err := os.ReadFile(actorFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("original", func(t *testing.T) {
		checkSchedules(t, actorFile)
	})
	t.Run("decimal_pattern", func(t *testing.T) {
		// This equivalent equality arm once matched octal 01000 (512)
		// in Go. Rebuild both native targets from the modified source.
		old := []byte("let tone1 = pcm1 >= 1000")
		if bytes.Count(src, old) != 1 {
			t.Fatal("expected one second-slot audio threshold in actor.fari")
		}
		variant := bytes.Replace(src, old, []byte(`let tone1 = match pcm1
        01000 -> true
        _     -> pcm1 > 1000
    end`), 1)
		path := filepath.Join(t.TempDir(), "decimal.fari")
		if err := os.WriteFile(path, variant, 0600); err != nil {
			t.Fatal(err)
		}
		checkSchedules(t, path)
	})
}

// Both builds use temporary Go overlays. The original also checks that the
// generated Go actor is identical to the one checked into the repository.
func checkSchedules(t *testing.T, path string) {
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := fari4.CheckWithProfile(src, path, spec.DefaultProfile())
	if err != nil {
		t.Fatal(err)
	}
	type m = observation.Measurement
	lanes := [][]m{
		{{Lane: "Cue", Cue: "together"}},
		{{Lane: "Still", Level: 128}},
		{{Lane: "Video", Level: 32}, {Lane: "Video", Seq: 1, Level: 224}},
		{{Lane: "Audio"}, {Lane: "Audio", Seq: 1, Level: 1000}},
	}
	var input, output, stderr bytes.Buffer
	var want [][]report
	add := func(tr trace, expected []report) {
		if replies := reference(t, mod, tr); !slices.Equal(replies, expected) {
			t.Fatalf("trace %+v: interpreter returned %v, want %v", tr, replies, expected)
		}
		if err := json.NewEncoder(&input).Encode(tr); err != nil {
			t.Fatal(err)
		}
		want = append(want, expected)
	}
	complete := func(verdict string) []report {
		return []report{
			{State: "waiting"}, {State: "waiting"}, {State: "waiting"}, {State: "waiting"},
			{State: "waiting"}, {State: "ready"}, {State: "complete", Verdict: verdict},
		}
	}
	// The original seven-event counterexample had two loud slots. Exactly
	// one is needed for a verdict, so neither match nor mismatch is valid.
	raw, err := os.ReadFile("testdata/decimal-trace.json")
	if err != nil {
		t.Fatal(err)
	}
	witness, err := parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	add(witness, complete("unclear"))

	var visit func([]m, [4]int)
	visit = func(prefix []m, next [4]int) {
		if len(prefix) == 6 {
			add(trace{Events: append(prefix, m{Lane: "Seal"})}, complete("match"))
			return
		}
		for i, lane := range lanes {
			if next[i] == len(lane) {
				continue
			}
			event := lane[next[i]]
			more := next
			more[i]++
			visit(append(prefix, event), more)
		}
	}
	before := len(want)
	visit(nil, [4]int{})
	if n := len(want) - before; n != 180 {
		t.Fatalf("generated %d schedules, want 180", n)
	}
	add(trace{Events: []m{
		{Lane: "Cue", Epoch: 1}, {Lane: "Video", Seq: 1}, {Lane: "Still", Level: 256},
		{Lane: "Audio", Level: 32769}, {Lane: "Cue", Cue: "apart"}, {Lane: "Cue", Cue: "together"},
		{Lane: "Audio", Level: 32768}, {Lane: "Audio", Seq: 1}, {Lane: "Audio", Seq: 2},
		{Lane: "Stop"}, {Lane: "Seal"}, {Lane: "Stop", Epoch: 1},
	}}, []report{
		{State: "wrong_epoch"}, {State: "gap"}, {State: "invalid"},
		{State: "invalid"}, {State: "waiting"}, {State: "duplicate"},
		{State: "waiting"}, {State: "waiting"}, {State: "full"},
		{State: "cancelled"}, {State: "late"}, {State: "wrong_epoch"},
	})
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	args := []string{"../../../scripts/build-observation.sh", dir}
	if path != actorFile {
		args = append(args, path)
	}
	if log, err := exec.CommandContext(ctx, "bash", args...).CombinedOutput(); err != nil {
		t.Fatalf("build actors: %v: %s", err, log)
	}
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(dir, "clean"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input.Bytes()), &output, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("replay actors: %v: %s", err, &stderr)
	}
	dec := json.NewDecoder(&output)
	for i, expected := range want {
		var actual result
		if err := dec.Decode(&actual); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(actual.Go, expected) || !slices.Equal(actual.OTP, expected) {
			line := bytes.Split(input.Bytes(), []byte{'\n'})[i]
			t.Fatalf("schedule %d, want %v, got %+v\nreplay %s", i, expected, actual, line)
		}
	}
	if err := dec.Decode(new(result)); err != io.EOF {
		t.Fatalf("unexpected trailing replay output: %v", err)
	}
}
