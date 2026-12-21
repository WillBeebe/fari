package coordinator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Transport starts one exact call. It must honor ctx, verify receipts against
// the given call and binding, and report when all work for the attempt stops.
// Each submit and await callback is called at most once per attempt.
type Transport func(ctx context.Context, call Call, binding Binding) Submission

// Submission reports Accepted with a nonzero request receipt and Await,
// Refused before delivery, or Uncertain. A zero Retry declines another try.
// A nonzero proposal always goes back through Fari for authorization.
type Submission struct {
	Signal         Signal
	RequestReceipt uint64
	Await          func(context.Context) Delivery
	Retry          Binding
}

// Delivery reports a verified Response, a settled Fault or Timeout, or a
// Replaced channel. Return the authenticated call and binding from the
// delivery. RequestReceipt must cite the exact accepted request.
type Delivery struct {
	Call                            Call
	Binding                         Binding
	Signal                          Signal
	RequestReceipt, ResponseReceipt uint64
	Verified                        bool
	Value                           Payload
	Reason                          string
}

// ErrDrainTimeout reports a hard retirement. The local tickets are closed,
// but the transport failed to acknowledge shutdown within the total budget.
var ErrDrainTimeout = errors.New("coordinator drain deadline expired")

type worker struct {
	cancel context.CancelFunc
	done   bool
	retry  Binding
}

func bindingOf(t Ticket) Binding {
	b := t.Binding()
	return Binding{b.Peer(), b.Channel(), b.Attempt(), b.Permit()}
}

type publication struct {
	slot    int
	stopped bool
	event   Event
}

// Two workers can each publish admission, delivery and stop. A retry only
// starts after its predecessor's stop has been consumed. Three more slots
// cover the work cutoff, hard cutoff and parent cancellation. No publisher
// can block after the owner retires.
const inboxSize = 2*3 + 3

type inbox struct {
	ctx       context.Context
	origin    time.Time
	mu        sync.Mutex
	cancelled bool
	queue     chan publication
	observed  uint64 // read only by the serial owner, including rejected events
}

// Stamp and enqueue under the same lock. A descheduled owner must observe
// publication order, including every result already queued before a cutoff.
func (q *inbox) publish(item publication) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item.event.At = uint64(time.Since(q.origin).Milliseconds())
	if q.ctx.Err() != nil && !q.cancelled {
		q.cancelled = true
		q.queue <- publication{slot: -1, event: Event{Signal: Cancel, Call: item.event.Call, At: item.event.At}}
	}
	if item.event.Signal != Cancel {
		q.queue <- item
	}
}

func (q *inbox) launch(slot int, end time.Time, c Call, b Binding, submit Transport) worker {
	ctx, cancel := context.WithDeadline(q.ctx, end)
	send := func(e Event) { q.publish(publication{slot: slot, event: e}) }
	go func() {
		defer q.publish(publication{slot: slot, stopped: true, event: Event{Call: c}})
		if ctx.Err() != nil || !time.Now().Before(end) {
			send(Event{Call: c, Binding: b, Seq: 1, Signal: Refused})
			return
		}
		a := submit(ctx, c, b)
		e := Event{Call: c, Binding: b, Seq: 1, Signal: a.Signal, RequestReceipt: a.RequestReceipt}
		switch a.Signal {
		case Accepted:
			if a.RequestReceipt == 0 {
				e.Signal = Uncertain
				send(e)
				return
			}
			send(e)
		case Refused, Uncertain:
			e.Other = a.Retry
			send(e)
			return
		default:
			// Unknown submission status never restores authority.
			e.Signal = Uncertain
			send(e)
			return
		}
		if a.Await == nil {
			return
		}
		d := a.Await(ctx)
		// Never relabel a delayed delivery, or allow a worker to publish
		// a result on behalf of its sibling even if the IDs collide.
		if d.Call != c || d.Binding != b {
			return
		}
		switch d.Signal {
		case Response, Fault, Timeout, Replaced:
			result := Event{Call: d.Call, Binding: d.Binding, Seq: 2, Signal: d.Signal, RequestReceipt: d.RequestReceipt,
				ResponseReceipt: d.ResponseReceipt, Verified: d.Verified, Value: d.Value, Reason: d.Reason}
			// A malformed transport result leaves the ticket for stopped
			// to settle as a fault or drain acknowledgement.
			if _, err := result.lower(); err == nil {
				send(result)
			}
		}
	}()
	return worker{cancel: cancel}
}

// Once a worker has returned, an unfilled obligation must be settled.
// Rejected evidence and failed retry proposals cannot strand a ticket.
func (w *worker) stopped(c Call, t Ticket, k Continuation) (Event, bool) {
	if !w.done || (k == Drain && t.Phase() != Draining) {
		return Event{}, false
	}
	e := Event{Call: c, Binding: bindingOf(t), Seq: t.Seq(), Signal: Fault}
	switch t.Phase() {
	case Draining:
		e.Signal = Drained
	case Restored, Retired:
		e.Signal = GiveUp
		if w.retry != (Binding{}) {
			e.Signal, e.Other = Retry, w.retry
			w.retry = Binding{}
		}
	case Offered:
		// The submitter exited before it acknowledged delivery. Preserve
		// uncertainty even if it used runtime.Goexit instead of returning.
		e.Signal = Uncertain
	case Live:
	default:
		return Event{}, false
	}
	return e, true
}

func (q *inbox) next(s State, call Call, workers *[2]worker) Event {
	tickets := [2]Ticket{s.Left(), s.Right()}
	for {
		for i, t := range tickets {
			if e, ok := workers[i].stopped(call, t, s.Continuation()); ok {
				e.At = q.observed
				return e
			}
		}
		item := <-q.queue
		q.observed = item.event.At
		if item.slot < 0 {
			return item.event
		}
		w := &workers[item.slot]
		if item.stopped {
			w.cancel()
			w.done = true
			continue
		}
		w.retry = item.event.Other
		return item.event
	}
}

// Run executes one two-member group. The caller supplies a fresh Start at
// offset zero. The returned trace records the observed order even when two
// workers finish concurrently. Cancelled and Deadline are protocol outcomes.
func Run(ctx context.Context, start Event, submit Transport) (Trace, error) {
	if err := ctx.Err(); err != nil {
		return Trace{}, err
	}
	if start.Signal != Start || start.At != 0 || submit == nil {
		return Trace{}, errors.New("expected Start at time zero and a transport")
	}
	origin := time.Now()
	call := start.Call
	trace := Trace{Epoch: call.Epoch}
	step, err := trace.advance(start)
	if err != nil {
		return trace, err
	}
	if step.Decision() != Applied {
		return trace, fmt.Errorf("start rejected: %d", step.Decision())
	}
	workEnd := origin.Add(time.Duration(call.WorkBy) * time.Millisecond)
	hardEnd := origin.Add(time.Duration(call.DrainBy) * time.Millisecond)
	q := inbox{ctx: ctx, origin: origin, queue: make(chan publication, inboxSize)}
	tick := func() { q.publish(publication{slot: -1, event: Event{Signal: Tick, Call: call}}) }
	work := time.AfterFunc(time.Until(workEnd), tick)
	hard := time.AfterFunc(time.Until(hardEnd), tick)
	stopCancel := context.AfterFunc(ctx, func() { q.publish(publication{slot: -1, event: Event{Signal: Cancel, Call: call}}) })
	defer work.Stop()
	defer hard.Stop()
	defer stopCancel()
	var workers [2]worker
	defer func() {
		for _, w := range workers {
			if w.cancel != nil {
				w.cancel()
			}
		}
	}()
	for {
		s := step.Snapshot()
		tickets := [2]Ticket{s.Left(), s.Right()}
		for i, effect := range [2]Effect{step.LeftEffect(), step.RightEffect()} {
			switch effect {
			case Submit:
				workers[i] = q.launch(i, workEnd, call, bindingOf(tickets[i]), submit)
			case CancelAndDrain, ForceRetire:
				workers[i].cancel()
			}
		}
		if s.Continuation() == Finished {
			if step.LeftEffect() == ForceRetire || step.RightEffect() == ForceRetire {
				return trace, ErrDrainTimeout
			}
			return trace, nil
		}
		next := q.next(s, call, &workers)
		step, err = trace.advance(next)
		if err != nil {
			return trace, err
		}
	}
}
