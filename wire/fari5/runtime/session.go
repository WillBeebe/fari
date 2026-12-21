package runtime

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/media"
)

// Binding is supplied by the host after checking the call, its producers
// and the audience's current grants. Absence from Sources denies access.
// The host verifies signed samples before Observe and calls Cancel on revoke.
type Binding struct {
	Scope, Audience string
	Epoch           uint64
	Clock           media.Clock
	Interval        media.Interval
	Sources         map[string]media.Track
	MaxBytes        uint64 // optional tighter host quota
	replay          bool   // set only by Replay, never from JSON
}

// Reply omits all source handles and buffer contents. A final answer
// conveys evidence only. It cannot confer authority to perform an edit.
type Reply struct {
	Status, Verdict                    string
	Revision, PeakBytes, Gaps, Dropped uint64
	Receipt, Pending, Worker, Request  uint64
	Effect                             string
}

type Session struct{ *owner }
type owner struct {
	mu                sync.Mutex
	contract          Contract
	tracks            map[string]Track
	permits           map[string]media.Permit
	receipt, revision uint64
	jobs              []Ticket
	window            *media.Window
	step              Transition
	stop              *time.Timer
	deadline          time.Time
	done              chan struct{}
	terminal          Reply
}

// Done closes once on settlement, including an idle deadline expiry.
// A host displaying a preview must also listen here for its revocation.
func (s *Session) Done() <-chan struct{} { return s.done }

// Terminal returns the existing terminal reply, or false while open.
// Reading it cannot run an effect or publish another transition.
func (s *Session) Terminal() (Reply, bool) {
	select {
	case <-s.done:
		return s.terminal, true
	default:
		return Reply{}, false
	}
}

func withinError(clock media.Clock, ticks, ms uint64) bool {
	// Compare the full rational values without overflowing host timestamps.
	n := new(big.Int).SetUint64(ticks)
	n.Mul(n, new(big.Int).SetUint64(clock.Num))
	n.Mul(n, big.NewInt(1000))
	d := new(big.Int).SetUint64(ms)
	d.Mul(d, new(big.Int).SetUint64(clock.Den))
	return n.Cmp(d) <= 0
}

// Bind is the entry point for trusted compiler output. Grants preserve
// the media package's private transform lineage. Copying a Session shares
// ownership and can never duplicate the right to settle a window.
func Bind(c Contract, b Binding, step Transition) (*Session, error) {
	if step == nil || c.DeadlineMS == 0 || c.DeadlineMS > 86400000 {
		return nil, media.ErrInvalid
	}
	if b.Audience != c.Audience {
		return nil, media.ErrPermit
	}
	if b.Clock.ID != c.Clock {
		return nil, media.ErrClock
	}
	c = c.Clone()
	cfg := media.Config{Scope: b.Scope, Audience: c.Audience, Epoch: b.Epoch, Clock: b.Clock, Interval: b.Interval, MaxEvents: c.Events, MaxBytes: c.Bytes, Recording: c.Recording}
	if b.MaxBytes > 0 {
		cfg.MaxBytes = min(cfg.MaxBytes, b.MaxBytes)
	}
	o := &owner{contract: c, tracks: make(map[string]Track), permits: make(map[string]media.Permit), jobs: make([]Ticket, c.WorkerCount()), step: step, done: make(chan struct{})}
	limits := make(map[string]uint64)
	for _, m := range c.Mappings {
		limits[m.Clock] = m.MaxErrorMS
	}
	for _, t := range c.Tracks {
		grant, ok := b.Sources[t.Source]
		if !ok || grant.Kind != t.Kind || grant.Source != "" && grant.Source != t.Source || grant.ID != "" && grant.ID != t.ID {
			return nil, fmt.Errorf("track %s: %w", t.ID, media.ErrPermit)
		}
		grant.ID, grant.Source = t.ID, t.Source
		if grant.Clock == (media.Clock{}) {
			grant.Clock = b.Clock
		}
		if grant.Clock.ID != t.Clock {
			return nil, media.ErrClock
		}
		if t.Clock != c.Clock {
			limit, ok := limits[t.Clock]
			if !ok || grant.Mapping == nil || !withinError(b.Clock, grant.Mapping.Error, limit) {
				return nil, media.ErrClock
			}
		}
		cfg.Tracks = append(cfg.Tracks, grant)
		o.tracks[t.ID] = t
	}
	w, err := media.NewWindow(cfg)
	if err != nil {
		return nil, err
	}
	o.window = w
	for _, t := range c.Tracks {
		p, err := w.Permit(t.ID, c.Audience)
		if err != nil {
			w.Cancel()
			return nil, err
		}
		o.permits[t.ID] = p
	}
	lifetime := time.Duration(c.DeadlineMS) * time.Millisecond
	if b.replay {
		return &Session{o}, nil
	}
	o.deadline = time.Now().Add(lifetime)
	s := &Session{o}
	o.mu.Lock()
	o.stop = time.AfterFunc(lifetime, func() { s.Cancel() })
	o.mu.Unlock()
	return s, nil
}

func accepts(t Track, m media.Measurement) bool {
	switch t.Kind {
	case media.Audio:
		a := m.Audio
		return a != nil && a.Channels == t.Channels && a.Rate == t.Rate && a.Frames == t.Frames &&
			((a.Layout == "mono" && t.Channels == 1) || (a.Layout == "stereo" && t.Channels == 2)) &&
			m.Bytes >= 2*t.Frames*t.Channels && m.Value <= 32768
	case media.Image, media.Video:
		img := m.Image
		if t.Kind == media.Video && m.Video != nil {
			img = &m.Video.Frame
		}
		return img != nil && img.Width == t.Width && img.Height == t.Height && img.ColorSpace == "gray8" &&
			m.Bytes >= t.Width*t.Height && m.Value <= 255*t.Width*t.Height
	case media.Text:
		return m.Text != nil && uint64(len(m.Text.UTF8)) <= t.TextBytes
	}
	return false
}

func (s *Session) Observe(id string, m media.Measurement) (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expired() {
		return Reply{}, media.ErrClosed
	}
	t, ok := s.tracks[id]
	if !ok {
		return Reply{}, media.ErrPermit
	}
	if !accepts(t, m) {
		return Reply{}, media.ErrInvalid
	}
	return s.publish(s.window.Observe(s.permits[id], m))
}

func (s *Session) Advance(id string, epoch uint64, through int64) (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expired() {
		return Reply{}, media.ErrClosed
	}
	return s.publish(s.window.Advance(s.permits[id], epoch, through))
}

func (s *Session) Gap(id string, epoch, seq uint64, span media.Interval) (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expired() {
		return Reply{}, media.ErrClosed
	}
	return s.publish(s.window.Gap(s.permits[id], epoch, seq, span))
}

func (s *Session) Cancel() (Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.publish(s.window.Cancel())
}

func (s *Session) expired() bool {
	if s.deadline.IsZero() || time.Now().Before(s.deadline) {
		return false
	}
	s.publish(s.window.Cancel())
	return true
}

// Workers returns a detached snapshot in declaration order. It contains
// only the actor's receipt pairs, never media handles or results.
func (s *Session) Workers() []Ticket {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.jobs)
}

// Perceive runs one source-declared effect outside the owner lock.
// The window stamps its result and retires obsolete work on replacement.
// An error can accompany a terminal abstention, so consume both returns.
func (s *Session) Perceive(ctx context.Context, name string, epoch, seq uint64, worker media.Worker) (Reply, error) {
	var m Measure
	var slot uint64
	for _, v := range s.contract.Measures {
		if v.Op != "level" {
			continue
		}
		slot++
		if v.Name == name {
			m = v
			break
		}
	}
	if m.Track == "" {
		return Reply{}, media.ErrEffect
	}
	req := media.Request{Epoch: epoch, Seq: seq, Kind: media.Level, ModelRevision: m.Model, Budget: m.Budget}
	if ctx == nil || worker == nil || s.deadline.IsZero() {
		return Reply{}, media.ErrEffect
	}
	// A measurement authorizes at most one attempt for the whole window.
	// Replacing a frame or failing a worker cannot replenish that budget.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expired() {
		return Reply{}, media.ErrClosed
	}
	if _, err := s.window.Read(s.permits[m.Track], epoch, seq); err != nil {
		return Reply{}, err
	}
	if s.jobs[slot-1].Request != 0 {
		return Reply{}, media.ErrDuplicate
	}
	var request uint64
	var dispatchErr error
	ctx, cancel := context.WithDeadline(ctx, s.deadline)
	defer cancel()
	u, err := s.window.Perceive(ctx, s.permits[m.Track], req, func(ctx context.Context, task media.Task) (media.Result, error) {
		// Window has reserved the operation and released its own lock.
		// Keep admission and completion serialized with watermarks, but
		// release ownership around the actual (possibly panicking) worker.
		health := s.window.Health()
		dispatch, e := s.admit(media.Update{Epoch: epoch, Revision: s.revision, PeakBytes: health.PeakBytes, Gaps: health.Gaps, Dropped: health.Dropped}, nil, slot, 0)
		if e != nil {
			dispatchErr = e
			return media.Result{}, e
		}
		request = dispatch.Receipt
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			// Revoke while the media operation is still pending, before
			// a worker returning across the cutoff can seal the window.
			s.expired()
		}()
		// The window stores gray sums for distance. A Level worker expects
		// mean intensity (0..255) within the exact admitted region.
		region := task.Source.Region
		area := region.Width * region.Height
		if area == 0 || task.Value > 255*area {
			return media.Result{}, media.ErrEffect
		}
		task.Value /= area
		return worker(ctx, task)
	})
	if dispatchErr != nil {
		return Reply{}, dispatchErr
	}
	return s.admit(u, err, slot, request)
}

func (s *Session) publish(u media.Update, err error) (Reply, error) {
	return s.admit(u, err, 0, 0)
}

// Check the actor's request and response receipts before allowing a
// dispatch or publishing a result. A divergent actor loses the window.
func (s *Session) matches(e Event, o Outcome, pending int) bool {
	if e.Receipt == 0 || o.Receipt != e.Receipt || o.Status == "late" || len(o.Jobs) != len(s.jobs) {
		return false
	}
	effect := "none"
	if e.Cancelled {
		effect = "cancel"
	}
	for i, want := range s.jobs {
		if e.Worker == uint64(i+1) {
			if e.Request == 0 {
				want = Ticket{Request: e.Receipt}
				effect = "dispatch"
			} else {
				if want.Request != e.Request || want.Response != 0 || want.Retired {
					return false
				}
				want.Response = e.Receipt
				want.Failed = e.Failed
				effect = "complete"
				if e.Failed {
					effect = "fail"
				}
			}
		}
		if want.Request != 0 && want.Response == 0 && !want.Retired {
			if e.Cancelled {
				want.Retired = true
			} else {
				pending--
			}
		}
		if want != o.Jobs[i] {
			return false
		}
	}
	return effect == o.Effect && pending == 0
}

func (s *Session) admit(u media.Update, err error, worker, request uint64) (Reply, error) {
	if u.Epoch == 0 {
		return Reply{}, err
	}
	if _, closed := s.Terminal(); closed {
		return Reply{}, media.ErrClosed
	}
	if s.stop != nil && (u.Final || u.Cancelled) {
		s.stop.Stop()
	}
	event := Event{Epoch: u.Epoch, Receipt: s.receipt + 1, Worker: worker, Request: request, Failed: worker != 0 && err != nil, Revision: u.Revision, Changed: u.Preview, Finished: u.Final, Cancelled: u.Cancelled, Values: make([]Value, len(s.contract.Measures))}
	if (u.Preview || u.Final) && !u.Abstain && !u.Uncertain && u.Gaps == 0 {
		event.Valid = project(s.contract, u, event.Values)
	}
	out, stepErr := s.step(event)
	pending := s.window.Health().Pending
	if stepErr == nil && !s.matches(event, out, pending) {
		stepErr = fmt.Errorf("F5-ACTOR: inconsistent admission %d", event.Receipt)
	}
	if stepErr != nil {
		if s.stop != nil {
			s.stop.Stop()
		}
		s.window.Cancel()
		for i, t := range s.jobs {
			if t.Request != 0 && t.Response == 0 {
				s.jobs[i].Retired = true
			}
		}
		s.terminal = Reply{Status: "cancelled", Revision: u.Revision, Receipt: s.receipt, Effect: "cancel"}
		close(s.done)
		return Reply{}, errors.Join(err, stepErr)
	}
	s.receipt, s.revision = out.Receipt, u.Revision
	copy(s.jobs, out.Jobs)
	status, verdict := out.Status, out.Verdict
	if status != "preview" && status != "final" && status != "abstain" {
		verdict = ""
	}
	r := Reply{Status: status, Receipt: out.Receipt, Worker: worker, Request: request, Pending: uint64(pending), Effect: out.Effect, Verdict: verdict, Revision: u.Revision, PeakBytes: u.PeakBytes, Gaps: u.Gaps, Dropped: u.Dropped}
	if u.Final || u.Cancelled {
		s.terminal = r
		close(s.done)
	}
	return r, err
}
