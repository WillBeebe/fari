package coordinator

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func startEvent() Event {
	return Event{
		Signal:  Start,
		Call:    Call{Epoch: 7, Invocation: 21, Operation: StatusOf, TaskID: [16]byte{0: 123, 15: 42}, Join: FirstVerified, WorkBy: 1000, DrainBy: 2000},
		Binding: Binding{11, 41, 1, 8}, Other: Binding{22, 42, 1, 9},
	}
}

func checkFinished(t *testing.T, tr Trace, want Outcome) {
	t.Helper()
	last := tr.Replies[len(tr.Replies)-1].Snapshot()
	if last.Outcome() != want || last.Continuation() != Finished {
		t.Fatalf("unexpected final snapshot %+v, want outcome %d", last, want)
	}
	for _, v := range []Ticket{last.Left(), last.Right()} {
		switch v.Phase() {
		case Offered, Live, Draining:
			t.Fatalf("leaked ticket %+v", v)
		}
	}
	replay, err := Replay(tr.Epoch, tr.Events)
	if err != nil || !slices.Equal(replay.Replies, tr.Replies) {
		t.Fatalf("replay changed recorded order or decisions: %v", err)
	}
}

// Both workers publish before the owner wakes up. The second reply cannot
// overtake the first, even when the owner only wakes up after a cutoff.
func TestRunQueuedFirstVerified(t *testing.T) {
	start := startEvent()
	bindings := [2]Binding{start.Binding, start.Other}
	for first, want := range []Outcome{LeftWon, RightWon} {
		q := inbox{ctx: t.Context(), origin: time.Now().Add(-10 * time.Millisecond), queue: make(chan publication, inboxSize)}
		workers := [2]worker{{cancel: func() {}}, {cancel: func() {}}}
		tr := Trace{Epoch: start.Call.Epoch}
		step, err := tr.advance(start)
		if err != nil {
			t.Fatal(err)
		}
		for i, b := range bindings {
			q.publish(publication{slot: i, event: Event{
				Call: start.Call, Signal: Accepted, Binding: b, Seq: 1, RequestReceipt: b.Peer,
			}})
		}
		for i, slot := range []int{first, 1 - first} {
			b := bindings[slot]
			q.publish(publication{slot: slot, event: Event{
				Call: start.Call, Signal: Response, Binding: b, Seq: 2, Verified: true,
				RequestReceipt: b.Peer, ResponseReceipt: b.Peer + 100, Value: []Payload{Empty, Ready}[i],
			}})
		}
		for i := range bindings {
			q.publish(publication{slot: i, stopped: true, event: Event{Call: start.Call}})
		}
		q.origin = time.Now().Add(-time.Duration(start.Call.WorkBy) * time.Millisecond)
		q.publish(publication{slot: -1, event: Event{Signal: Tick, Call: start.Call}})
		if len(q.queue) != 7 {
			t.Fatal("worker publications missing")
		}
		for step.Snapshot().Continuation() != Finished && len(q.queue) > 0 {
			e := q.next(step.Snapshot(), start.Call, &workers)
			step, err = tr.advance(e)
			if err != nil {
				t.Fatal(err)
			}
		}
		checkFinished(t, tr, want)
		w, ok := tr.Winner()
		if !ok || w.Answer().Value() != Empty || tr.Events[3].At < 10 || tr.Events[3].At >= start.Call.WorkBy {
			t.Fatalf("incorrect ordering or publication time: %+v", tr.Events)
		}
	}
}

func TestRunRefusalDuringDrain(t *testing.T) {
	start := startEvent()
	launched := make(chan struct{})
	tr, err := Run(t.Context(), start, func(ctx context.Context, c Call, b Binding) Submission {
		if b == start.Other {
			close(launched)
			<-ctx.Done()
			return Submission{Signal: Refused}
		}
		return Submission{Signal: Accepted, RequestReceipt: 1, Await: func(ctx context.Context) Delivery {
			select {
			case <-launched:
			case <-ctx.Done():
				return Delivery{Call: c, Binding: b, Signal: Fault}
			}
			return Delivery{Call: c, Binding: b, Signal: Response, Verified: true, RequestReceipt: 1, ResponseReceipt: 111, Value: Ready}
		}}
	})
	if err != nil {
		t.Fatal(err)
	}
	checkFinished(t, tr, LeftWon)
	restores := 0
	for _, r := range tr.Replies {
		if r.RightEffect() == RestorePermit {
			restores++
		}
	}
	if restores != 1 || !tr.Replies[len(tr.Replies)-1].Snapshot().Right().Unspent() {
		t.Fatalf("confirmed pre-send refusal should restore exactly once: %+v", tr.Replies)
	}
}

func TestRunFirstVerifiedAndDrain(t *testing.T) {
	start := startEvent()
	var active, calls atomic.Int32
	ready := make(chan struct{})
	tr, err := Run(t.Context(), start, func(ctx context.Context, c Call, b Binding) Submission {
		calls.Add(1)
		if c != start.Call {
			t.Error("wrong call")
		}
		return Submission{Signal: Accepted, RequestReceipt: b.Peer, Await: func(ctx context.Context) Delivery {
			active.Add(1)
			defer active.Add(-1)
			if b == start.Binding {
				close(ready)
				<-ctx.Done()
				return Delivery{Call: c, Binding: b, Signal: Response, Verified: true, RequestReceipt: b.Peer, ResponseReceipt: 99, Value: Ready}
			}
			select {
			case <-ready:
			case <-ctx.Done():
				return Delivery{Call: c, Binding: b, Signal: Fault}
			}
			return Delivery{Call: c, Binding: b, Signal: Response, Verified: true, RequestReceipt: b.Peer, ResponseReceipt: 88, Value: Empty}
		}}
	})
	if err != nil {
		t.Fatal(err)
	}
	checkFinished(t, tr, RightWon)
	w, ok := tr.Winner()
	if !ok || bindingOf(w) != start.Other || w.RequestReceipt() != 22 || w.ResponseReceipt() != 88 || w.Answer().Value() != Empty {
		t.Fatalf("lost empty winner or receipts %+v", w)
	}
	if calls.Load() != 2 || active.Load() != 0 {
		t.Fatalf("external work repeated or pending: calls=%d active=%d", calls.Load(), active.Load())
	}
}

func TestRunRetriesAndAgreement(t *testing.T) {
	start := startEvent()
	start.Call.Join = AllAgree
	var calls atomic.Int32
	tr, err := Run(t.Context(), start, func(ctx context.Context, c Call, b Binding) Submission {
		calls.Add(1)
		if b.Attempt == 1 {
			b.Attempt++
			if b.Peer == start.Binding.Peer {
				return Submission{Signal: Refused, Retry: b}
			}
			b.Permit++
			return Submission{Signal: Uncertain, Retry: b}
		}
		return Submission{Signal: Accepted, RequestReceipt: b.Peer, Await: func(ctx context.Context) Delivery {
			return Delivery{Call: c, Binding: b, Signal: Response, Verified: true, RequestReceipt: b.Peer, ResponseReceipt: b.Peer + 100, Value: Blocked, Reason: "awaiting review"}
		}}
	})
	if err != nil {
		t.Fatal(err)
	}
	checkFinished(t, tr, Agreement)
	if calls.Load() != 4 {
		t.Fatalf("expected exactly four submissions, got %d", calls.Load())
	}
	if _, ok := tr.Winner(); ok {
		t.Fatal("all-join claimed an individual winner")
	}
}

func TestRunNoAuthorityAndMalformedResponse(t *testing.T) {
	start := startEvent()
	var calls atomic.Int32
	tr, err := Run(t.Context(), start, func(ctx context.Context, c Call, b Binding) Submission {
		calls.Add(1)
		if b == start.Binding {
			b.Attempt++
			return Submission{Signal: Uncertain, Retry: b}
		}
		return Submission{Signal: Accepted, RequestReceipt: b.Peer, Await: func(ctx context.Context) Delivery {
			return Delivery{Call: c, Binding: b, Signal: Response, Verified: true, RequestReceipt: b.Peer, ResponseReceipt: 123, Value: Blocked, Reason: "\x1f"}
		}}
	})
	if err != nil {
		t.Fatal(err)
	}
	checkFinished(t, tr, NoWinner)
	if calls.Load() != 2 {
		t.Fatal("reused spent authority")
	}
	if !slices.ContainsFunc(tr.Replies, func(r Reply) bool { return r.Decision() == NoAuthority }) {
		t.Fatal("missing rejection")
	}
	for i, e := range tr.Events {
		if i > 0 && e.At < tr.Events[i-1].At {
			t.Fatalf("time went backwards at event %d", i)
		}
	}
}

func TestRunRejectsMisdirectedDelivery(t *testing.T) {
	start := startEvent()
	for _, change := range []func(*Delivery){
		func(d *Delivery) { d.Call.Epoch-- },
		func(d *Delivery) { d.Call.Invocation-- },
		func(d *Delivery) { d.Call.TaskID[0]++ },
		func(d *Delivery) { d.Binding.Channel++ },
		func(d *Delivery) { d.Binding.Attempt++ },
		func(d *Delivery) { d.Binding.Permit++ },
		func(d *Delivery) { d.Binding = start.Other },
	} {
		tr, err := Run(t.Context(), start, func(ctx context.Context, c Call, b Binding) Submission {
			// Each peer uses its own receipt namespace. A match on a bare ID
			// cannot be used to recover the original invocation or sender.
			return Submission{Signal: Accepted, RequestReceipt: 1, Await: func(context.Context) Delivery {
				d := Delivery{Call: c, Binding: b, Signal: Response, Verified: true,
					RequestReceipt: 1, ResponseReceipt: 2, Value: Empty}
				if b == start.Other {
					d.Signal = Fault
				} else {
					change(&d)
				}
				return d
			}}
		})
		if err != nil {
			t.Fatal(err)
		}
		checkFinished(t, tr, NoWinner)
	}
}

func TestRunLostSubmitterRetiresAuthority(t *testing.T) {
	tr, err := Run(t.Context(), startEvent(), func(context.Context, Call, Binding) Submission {
		runtime.Goexit()
		return Submission{}
	})
	if err != nil {
		t.Fatal(err)
	}
	checkFinished(t, tr, NoWinner)
	retired := 0
	for i, r := range tr.Replies {
		for _, e := range []Effect{r.LeftEffect(), r.RightEffect()} {
			if e == RestorePermit {
				t.Fatal("restored a permit without proof of refusal")
			}
			if e == RetireAttempt {
				if tr.Events[i].Signal != Uncertain {
					t.Fatalf("retired on %+v", tr.Events[i])
				}
				retired++
			}
		}
	}
	if retired != 2 {
		t.Fatalf("retired %d attempts, want 2", retired)
	}
}

func TestRunMissingAdmissionReceiptRetiresAuthority(t *testing.T) {
	tr, err := Run(t.Context(), startEvent(), func(context.Context, Call, Binding) Submission {
		return Submission{Signal: Accepted, Await: func(context.Context) Delivery {
			t.Error("awaited an unbound attempt")
			return Delivery{}
		}}
	})
	if err != nil {
		t.Fatal(err)
	}
	checkFinished(t, tr, NoWinner)
	retired := 0
	for _, r := range tr.Replies {
		for _, e := range []Effect{r.LeftEffect(), r.RightEffect()} {
			if e == RetireAttempt {
				retired++
			}
		}
	}
	if retired != 2 {
		t.Fatalf("retired %d attempts, want 2", retired)
	}
}

func TestRunTimeoutCancelAndHardRetirement(t *testing.T) {
	for _, want := range []Outcome{Deadline, Cancelled} {
		start := startEvent()
		ctx, cancel := context.WithCancel(t.Context())
		if want == Deadline {
			start.Call.WorkBy = 15
		}
		var active atomic.Int32
		tr, err := Run(ctx, start, func(ctx context.Context, c Call, b Binding) Submission {
			active.Add(1)
			defer active.Add(-1)
			if want == Cancelled {
				cancel()
			}
			<-ctx.Done()
			return Submission{Signal: Uncertain}
		})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		checkFinished(t, tr, want)
		if active.Load() != 0 {
			t.Fatal("returned before cancellation was acknowledged")
		}
	}

	start := startEvent()
	start.Call.WorkBy, start.Call.DrainBy = 30, 60
	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	tr, err := Run(ctx, start, func(context.Context, Call, Binding) Submission {
		<-release
		return Submission{Signal: Uncertain}
	})
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("missing hard retirement: %v", err)
	}
	checkFinished(t, tr, Deadline)
}

func TestRejectInvalidInputBeforeDispatch(t *testing.T) {
	start := startEvent()
	for _, modify := range []func(*Event){
		func(e *Event) { e.Call.Operation = Operation(99) },
		func(e *Event) { e.Call.WorkBy = e.Call.DrainBy },
		func(e *Event) { e.Call.DrainBy = 60001 },
		func(e *Event) { e.Binding.Peer = e.Other.Peer },
		func(e *Event) { e.Binding.Channel = 0 },
	} {
		bad := start
		modify(&bad)
		if _, err := Run(t.Context(), bad, func(context.Context, Call, Binding) Submission {
			t.Error("submitted invalid request")
			return Submission{Signal: Refused}
		}); err == nil {
			t.Fatal("bad call accepted")
		}
	}
}
