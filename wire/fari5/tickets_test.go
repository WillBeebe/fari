package fari5

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/media"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

const twoWorkers = `fari 5
export conversation compare
    window pts audience reader events 2 bytes 4608 deadline 5000 ms
    track left Image<64,36,gray8> count 1 from one clock pts read reader
    track right Image<64,36,gray8> count 1 from two clock pts read reader
    measure a = level left 0 model brightness-v1 budget 2
    measure b = level right 0 model brightness-v1 budget 2
    preview answer
    final answer after all
end

decision answer
    return if a == b then Yes else No
end
`

// Complete the second job first. A response cannot free another slot,
// even when their projections and model names are identical.
func TestWorkerReceipts(t *testing.T) {
	p, err := Compile([]byte(twoWorkers), "compare")
	requireOK(t, err)
	h := host{b: binding("timing")}
	h.b.Sources = map[string]media.Track{"one": {Kind: media.Image}, "two": {Kind: media.Image}}
	var events []rt.Event
	c, step, err := p.Reference(7)
	requireOK(t, err)
	s, err := rt.Bind(c, h.b, func(e rt.Event) (rt.Outcome, error) {
		events = append(events, e)
		return step(e)
	})
	requireOK(t, err)
	defer s.Cancel()
	for _, id := range []string{"left", "right"} {
		_, err := s.Observe(id, *h.event("still").Measurement)
		requireOK(t, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var releases [2]chan struct{}
	results := make(chan rt.Reply, 2)
	for i, name := range []string{"a", "b"} {
		started, release := make(chan struct{}), make(chan struct{})
		releases[i] = release
		go func() {
			r, err := s.Perceive(ctx, name, 7, 1, func(ctx context.Context, task media.Task) (media.Result, error) {
				close(started)
				select {
				case <-ctx.Done():
					return media.Result{}, ctx.Err()
				case <-release:
					return media.Result{ModelRevision: task.ModelRevision, Value: 1, Cost: 1}, nil
				}
			})
			if err != nil {
				t.Errorf("worker %s: %v", name, err)
			}
			results <- r
		}()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if r := send(t, s, &h, "close left", "close right"); r.Pending != 2 || r.Receipt != 6 || r.Status != "waiting" {
		t.Fatal(r)
	}
	for _, i := range []int{1, 0} {
		close(releases[i])
		r := <-results
		if r.Effect != "complete" || r.Request != uint64(3+i) || r.Receipt != uint64(8-i) || r.Worker != uint64(i+1) || r.Pending != uint64(i) {
			t.Fatal(r)
		}
	}
	if r, ok := s.Terminal(); !ok || r.Verdict != "yes" {
		t.Fatal(r)
	}
	if !slices.Equal(s.Workers(), []rt.Ticket{{Request: 3, Response: 8}, {Request: 4, Response: 7}}) {
		t.Fatal(s.Workers())
	}

	wrong := events[6]
	wrong.Request = 3
	duplicate := events[2]
	duplicate.Receipt = 7
	early := events[7]
	early.Receipt = 7
	replay := events[6]
	replay.Receipt = 8
	// Exercise the actor independently of the host. Each refused input
	// leaves both the receipt and every job unchanged.
	trace := slices.Insert(slices.Clone(events), 6, wrong, duplicate, early)
	trace = slices.Insert(trace, len(trace)-1, replay)
	_, step, err = p.Reference(7)
	requireOK(t, err)
	var last rt.Outcome
	for i, e := range trace {
		out, err := step(e)
		requireOK(t, err)
		if i == 6 || i == 7 || i == 8 || i == 10 {
			if out.Status != "late" || out.Effect != "none" || out.Receipt != last.Receipt || !slices.Equal(out.Jobs, last.Jobs) {
				t.Fatal(i, out)
			}
		} else if out.Status == "late" {
			t.Fatal(i, out)
		}
		last = out
	}
	failed := slices.Clone(events)
	failed[6].Failed = true
	_, step, err = p.Reference(7)
	requireOK(t, err)
	for _, e := range failed {
		last, err = step(e)
		requireOK(t, err)
	}
	if last.Status != "abstain" || !last.Jobs[1].Failed {
		t.Fatal(last)
	}
	nativeParity(t, p, [][]rt.Event{events, trace, failed})
}

func TestLostDispatchReceiptStopsWorker(t *testing.T) {
	p, err := Compile([]byte(twoWorkers), "compare")
	requireOK(t, err)
	h := host{b: binding("timing")}
	h.b.Sources = map[string]media.Track{"one": {Kind: media.Image}, "two": {Kind: media.Image}}
	c, step, err := p.Reference(7)
	requireOK(t, err)
	s, err := rt.Bind(c, h.b, func(e rt.Event) (rt.Outcome, error) {
		out, err := step(e)
		if out.Effect == "dispatch" {
			out.Jobs[0].Request = 0
		}
		return out, err
	})
	requireOK(t, err)
	defer s.Cancel()
	_, err = s.Observe("left", *h.event("still").Measurement)
	requireOK(t, err)
	calls := 0
	worker := func(context.Context, media.Task) (media.Result, error) { calls++; return media.Result{}, nil }
	if _, err := s.Perceive(t.Context(), "a", 7, 1, worker); err == nil {
		t.Fatal("accepted lost request")
	}
	if r, ok := s.Terminal(); !ok || r.Status != "cancelled" || r.Pending != 0 || r.Receipt != 1 {
		t.Fatal(r)
	}
	if _, err := s.Perceive(t.Context(), "a", 7, 1, worker); !errors.Is(err, media.ErrClosed) || calls != 0 {
		t.Fatal(calls, err)
	}
}
