package fari5

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

// Keep each producer in sequence while interleaving independent producers.
// 6!/(2!*2!) = 180 orders for the six observations.
func schedules() [][]string {
	streams := [][]string{{"quiet first", "loud second"}, {"dark", "bright"}, {"still"}, {"partial apart"}}
	var orders [][]string
	var visit func([]string)
	visit = func(prefix []string) {
		if len(prefix) == 6 {
			orders = append(orders, slices.Clone(prefix))
			return
		}
		for i, stream := range streams {
			if len(stream) > 0 {
				streams[i] = stream[1:]
				visit(append(prefix, stream[0]))
				streams[i] = stream
			}
		}
	}
	visit(nil)
	return orders
}

func admitted(t *testing.T, p *Program) [][]rt.Event {
	t.Helper()
	orders := schedules()
	if len(orders) != 180 {
		t.Fatal(len(orders))
	}
	var all [][]rt.Event
	for i, order := range orders {
		h := host{b: binding("timing"), level: 256}
		var events []rt.Event
		c, step, err := p.Reference(7)
		requireOK(t, err)
		// Capture only the admitted snapshot. All three executions below
		// are pure and cannot dispatch a second effect or acquire a grant.
		s, err := rt.Bind(c, h.b, func(v rt.Event) (rt.Outcome, error) {
			events = append(events, v)
			return step(v)
		})
		requireOK(t, err)
		preview := send(t, s, &h, order...)
		if preview.Status != "preview" || preview.Verdict != "no" {
			t.Fatalf("order %d: %+v", i, preview)
		}
		stale := events[len(events)-1]
		if i == 0 {
			// Exercise cancellation in addition to all 180 final answers.
			cancel := rt.Event{Epoch: 7, Receipt: stale.Receipt + 1, Revision: stale.Revision + 1, Cancelled: true, Values: make([]rt.Value, len(stale.Values))}
			all = append(all, append(slices.Clone(events), cancel, stale, cancel))
		}
		final := send(t, s, &h, "correct together", "close frames", "close speech", "close still", "close caption")
		if final.Status != "final" || final.Verdict != "yes" {
			t.Fatalf("order %d: %+v", i, final)
		}
		// Redeliver a duplicate and a delayed preview after its correction.
		// Include an old epoch and a terminal replay after settlement.
		wrong := stale
		wrong.Epoch--
		events = slices.Insert(events, 7, events[6], stale, wrong)
		all = append(all, append(events, events[len(events)-1]))
	}
	return all
}

// The reference interpreter supplies expected state and reply after every
// event. The OTP fixture uses literal terms so it also works before OTP 27.
func expected(t *testing.T, p *Program, all [][]rt.Event) ([]byte, []byte) {
	t.Helper()
	var rows, terms bytes.Buffer
	for _, events := range all {
		a, err := p.initial(7)
		requireOK(t, err)
		terms.WriteByte('[')
		for i, e := range events {
			out, err := a.turn(e)
			requireOK(t, err)
			state := a.state.Fields
			epoch, revision, closed := state["epoch"].Uint, state["revision"].Uint, state["closed"].Bool
			receipt := state["receipt"].Uint
			requireOK(t, json.NewEncoder(&rows).Encode([]any{epoch, revision, closed, receipt, out}))
			if i > 0 {
				terms.WriteString(",\n")
			}
			fmt.Fprintf(&terms, "{#{epoch=>%d,revision=>%d,receipt=>%d,worker=>%d,request=>%d,failed=>%t,changed=>%t,finished=>%t,cancelled=>%t,valid=>%t", e.Epoch, e.Revision, e.Receipt, e.Worker, e.Request, e.Failed, e.Changed, e.Finished, e.Cancelled, e.Valid)
			for j, v := range e.Values {
				if p.contract.Measures[j].Op == "text" {
					fmt.Fprintf(&terms, ",value%d=><<%q>>", j, v.Text)
				} else {
					fmt.Fprintf(&terms, ",value%d=>%d", j, v.Number)
				}
			}
			variant := strings.ToUpper(out.Verdict[:1]) + out.Verdict[1:]
			fmt.Fprintf(&terms, "},#{epoch=>%d,revision=>%d,closed=>%t,receipt=>%d", epoch, revision, closed, receipt)
			for j, job := range out.Jobs {
				fmt.Fprintf(&terms, ",job%d=>#{request=>%d,response=>%d,failed=>%t,retired=>%t}", j+1, job.Request, job.Response, job.Failed, job.Retired)
			}
			fmt.Fprintf(&terms, "},#{status=><<%q>>,verdict=>'%s',effect=><<%q>>,receipt=>%d}}", out.Status, variant, out.Effect, out.Receipt)
		}
		terms.WriteString("].\n")
	}
	return rows.Bytes(), terms.Bytes()
}

func TestNativeParity(t *testing.T) {
	p, err := Compile(example(t, "timing"), "timing")
	requireOK(t, err)
	nativeParity(t, p, admitted(t, p))
}

func nativeParity(t *testing.T, p *Program, all [][]rt.Event) {
	t.Helper()
	rows, terms := expected(t, p, all)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	t.Run("Go", func(t *testing.T) {
		dir := t.TempDir()
		src, err := p.GoLibrary("timing")
		requireOK(t, err)
		src = bytes.Replace(src, []byte("package timing\n"), []byte("package main\n"), 1)
		policy, main := filepath.Join(dir, "policy.go"), filepath.Join(dir, "main.go")
		requireOK(t, os.WriteFile(policy, src, 0600))
		driver, err := os.ReadFile("testdata/parity.go")
		requireOK(t, err)
		requireOK(t, os.WriteFile(main, driver, 0600))
		data, err := json.Marshal(all)
		requireOK(t, err)
		run := func(fault string) []byte {
			t.Helper()
			cmd := exec.CommandContext(ctx, "go", "run", "-mod=readonly", "-buildvcs=false", policy, main)
			if fault != "" {
				cmd.Args = append(cmd.Args, fault)
			}
			cmd.Stdin = bytes.NewReader(data)
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %.600s", err, got)
			}
			return got
		}
		if got := run(""); !bytes.Equal(got, rows) {
			t.Fatalf("generated Go differs from reference: got %.300s, want %.300s", got, rows)
		}
		if bytes.Equal(run("skip-write"), rows) {
			t.Fatal("missed a suppressed state write")
		}
		if p.contract.WorkerCount() > 0 && bytes.Equal(run("skip-response"), rows) {
			t.Fatal("missed a lost worker receipt")
		}
	})
	t.Run("OTP", func(t *testing.T) {
		for _, bin := range []string{"erlc", "erl"} {
			if _, err := exec.LookPath(bin); err != nil {
				if os.Getenv("FARI_REQUIRE_OTP") == "1" {
					t.Fatal(err)
				}
				t.Skip(err)
			}
		}
		dir := t.TempDir()
		src, err := p.Erlang("timing")
		requireOK(t, err)
		driver, err := os.ReadFile("testdata/parity.erl")
		requireOK(t, err)
		for name, data := range map[string][]byte{"timing.erl": src, "parity.erl": driver, "events.terms": terms} {
			requireOK(t, os.WriteFile(filepath.Join(dir, name), data, 0600))
		}
		run := func(bin string, args ...string) {
			t.Helper()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%.1800s", bin, err, out)
			}
		}
		run("erlc", "-Werror", "timing.erl", "parity.erl")
		run("erl", "+S", "2:2", "-noshell", "-pa", ".", "-eval", fmt.Sprintf("ok = parity:check(<<%q>>),halt().", p.raw))
	})
}
