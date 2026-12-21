package media

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/WillBeebe/fari/wire/fari4/media/internal/windowpolicy"
)

var (
	ErrPermit        = errors.New("media: invalid permit")
	ErrEpoch         = errors.New("media: wrong epoch")
	ErrClosed        = errors.New("media: window already settled")
	ErrLate          = errors.New("media: producer already passed this time")
	ErrOutside       = errors.New("media: observation outside window")
	ErrDuplicate     = errors.New("media: sequence already consumed")
	ErrSequence      = errors.New("media: record the missing sequence first")
	ErrSuperseded    = errors.New("media: caption revision already superseded")
	ErrBackpressure  = errors.New("media: retry or declare a gap before advancing")
	ErrRetryMismatch = errors.New("media: retry differs from refused recording delivery")
)

type Config struct {
	Scope, Audience     string
	Epoch               uint64
	Clock               Clock
	Interval            Interval
	Tracks              []Track
	MaxEvents, MaxBytes uint64
	Recording           bool
	MaxUncertaintyPPM   uint64 // zero allows the full 0..1,000,000 result range
}

// Update is an independent snapshot. A newer revision revokes any preview.
// Final and Cancelled are mutually exclusive, one-shot terminal events.
type Update struct {
	Scope, Audience                    string
	Epoch                              uint64
	Clock                              Clock
	Interval                           Interval
	Recordable                         bool
	Preview, Final, Abstain, Cancelled bool
	Revision, PeakBytes, RetainedBytes uint64
	Gaps, Dropped, Superseded          uint64
	Uncertain                          bool
	RequestMore                        []string
	Evidence                           []Measurement
	lineage                            *lineage
}

// Window is owned by the trusted host. Copies share the same settlement state.
type Window struct{ *window }

// Permit is a bearer capability minted by a Window for a specific track.
// A source reference alone is never accepted in lieu of a permit.
type Permit struct {
	owner  *window
	stream *stream
}

type stream struct {
	Track
	next           uint64
	retryThrough   uint64 // highest recording sequence refused for loss or capacity
	gapThrough     uint64 // unpinned deliveries through here require explicit gaps
	watermark      int64
	advanced, done bool
	captionsLost   bool // cannot safely preview after revision history overflow
}

type captionKey struct {
	track string
	span  Interval
}

// Each stream belongs to one window and epoch. Keep a fixed-size fingerprint,
// never the refused payload or a pointer into caller-owned metadata.
type retryKey struct {
	track *stream
	seq   uint64
}

type retryIdentity struct {
	span   Interval
	digest [sha256.Size]byte
}

func identifyRetry(m Measurement) (retryIdentity, error) {
	// Admission has already validated and bounded all fields and supplied the
	// source identity and derived caption boundaries. Results must be empty.
	m.Results = nil
	b, err := json.Marshal(m)
	if err != nil {
		return retryIdentity{}, err
	}
	return retryIdentity{m.Interval, sha256.Sum256(b)}, nil
}

type window struct {
	mu      sync.Mutex
	cfg     Config
	tracks  map[string]*stream
	events  []Measurement
	revoked map[captionKey]uint64 // latest dropped revision per interval
	retries map[retryKey]retryIdentity

	revision, retained, peak, gaps, dropped, superseded uint64
	closed, sealed, recordable                          bool
	pending                                             map[*operation]struct{}
}

func NewWindow(c Config) (*Window, error) {
	if !label(c.Scope) || !label(c.Audience) || c.Epoch == 0 || c.Interval.Start >= c.Interval.End ||
		c.MaxEvents == 0 || c.MaxEvents > 4096 || c.MaxBytes == 0 || len(c.Tracks) == 0 || len(c.Tracks) > 64 ||
		c.MaxUncertaintyPPM > 1_000_000 {
		return nil, ErrInvalid
	}
	if c.MaxUncertaintyPPM == 0 {
		c.MaxUncertaintyPPM = 1_000_000
	}
	if _, err := alignment(c.Clock, c.Clock, nil); err != nil {
		return nil, err
	}
	tracks := make(map[string]*stream, len(c.Tracks))
	type mappedClock struct {
		Clock
		Mapping
	}
	clocks := make(map[string]mappedClock)
	recordable := true
	ancestry := 0
	for _, t := range c.Tracks {
		if !label(t.ID) || !label(t.Source) || tracks[t.ID] != nil || t.Kind < Text || t.Kind > Video {
			return nil, ErrInvalid
		}
		if t.parents != nil {
			if !t.parents.allows(c.Scope, c.Audience, t) {
				return nil, ErrPermit
			}
			ancestry += t.parents.size
			if ancestry > maxAncestry {
				return nil, ErrInvalid
			}
		}
		if t.Clock == (Clock{}) {
			t.Clock = c.Clock
		}
		mapping, err := alignment(t.Clock, c.Clock, t.Mapping)
		if err != nil {
			return nil, err
		}
		mc := mappedClock{t.Clock, mapping}
		if prev, ok := clocks[t.Clock.ID]; ok && prev != mc {
			return nil, ErrClock
		}
		clocks[t.Clock.ID] = mc
		allowed, err := windowpolicy.Authorized(true, c.Recording, t.Recordable)
		if err != nil || !allowed {
			return nil, ErrPermit
		}
		recordable = recordable && t.Recordable
		t.ID = strings.Clone(t.ID)
		t.Source = strings.Clone(t.Source)
		t.Clock.ID = strings.Clone(t.Clock.ID)
		t.Mapping = clonePtr(t.Mapping)
		tracks[t.ID] = &stream{Track: t, next: 1}
	}
	c.Tracks = nil
	c.Scope = strings.Clone(c.Scope)
	c.Audience = strings.Clone(c.Audience)
	c.Clock.ID = strings.Clone(c.Clock.ID)
	return &Window{&window{cfg: c, tracks: tracks, recordable: recordable, pending: make(map[*operation]struct{})}}, nil
}

func (w *Window) Permit(track, audience string) (Permit, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return Permit{}, ErrClosed
	}
	t := w.tracks[track]
	if t == nil {
		return Permit{}, ErrPermit
	}
	allowed, err := windowpolicy.Authorized(w.cfg.Audience == audience, w.cfg.Recording, t.Recordable)
	if err != nil || !allowed {
		return Permit{}, ErrPermit
	}
	return Permit{w.window, t}, nil
}

func (w *window) check(p Permit, epoch uint64) error {
	if p.owner != w || p.stream == nil {
		return ErrPermit
	}
	if epoch != w.cfg.Epoch {
		return ErrEpoch
	}
	if w.closed {
		return ErrClosed
	}
	return nil
}

// Read returns an independent copy of one retained measurement for the bearer.
func (w *Window) Read(p Permit, epoch, seq uint64) (Measurement, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.check(p, epoch); err != nil {
		return Measurement{}, err
	}
	if i := w.find(p.stream.ID, seq); i >= 0 {
		return w.events[i].clone(), nil
	}
	return Measurement{}, ErrInvalid
}

func (w *window) find(track string, seq uint64) int {
	for i, m := range w.events {
		if m.Track == track && m.Seq == seq {
			return i
		}
	}
	return -1
}

func (w *window) mapSpan(t *stream, span Interval) (Interval, error) {
	mapped, err := MapInterval(t.Clock, w.cfg.Clock, t.Mapping, span)
	if err != nil {
		return Interval{}, err
	}
	if mapped.End <= w.cfg.Interval.Start || mapped.Start >= w.cfg.Interval.End {
		return Interval{}, ErrOutside
	}
	return mapped, nil
}

func (w *window) gap(n uint64) {
	w.gaps += min(n, math.MaxUint64-w.gaps)
}

func (w *window) revokeCaption(t *stream, key captionKey, revision uint64, replace int) {
	// Keep only the revision floor. If that history fills, fail closed on
	// this track until the next window.
	if w.revoked == nil {
		w.revoked = make(map[captionKey]uint64)
	}
	if w.revoked[key] != 0 || uint64(len(w.revoked)) < w.cfg.MaxEvents {
		w.revoked[key] = revision
	} else {
		t.captionsLost = true
	}
	if replace >= 0 {
		old := w.events[replace]
		w.cancelFor(old.Source)
		w.retained -= old.Bytes
		w.events = slices.Delete(w.events, replace, replace+1)
		w.superseded++
	}
}

// Observe serializes admission. Sequence numbers count deliveries starting at
// one. A replacement caption has a new sequence and a higher revision.
func (w *Window) Observe(p Permit, m Measurement) (Update, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.check(p, m.Epoch); err != nil {
		return Update{}, err
	}
	t := p.stream
	if m.Seq == 0 || m.Seq == math.MaxUint64 || !m.validate(t.Track) {
		return Update{}, ErrInvalid
	}
	mapped, err := w.mapSpan(t, m.Interval)
	if err != nil {
		return Update{}, err
	}
	m.Track = t.ID
	m.Source = SourceRef{
		Scope: w.cfg.Scope, Audience: w.cfg.Audience, Source: t.Source, Track: t.ID, Ref: m.Ref, Recordable: t.Recordable,
		Epoch: m.Epoch, Seq: m.Seq, Clock: t.Clock, Interval: m.Interval, Kind: t.Kind,
		Transform: t.transform, parents: t.parents,
	}
	if frame := m.frame(); frame != nil {
		m.Source.Region = frame.region()
		if t.parents != nil && !t.parents.contains(*frame) {
			return Update{}, ErrPermit
		}
	}
	m.Mapped = mapped
	if t.Mapping != nil {
		m.Offset = t.Mapping.Offset
		m.Uncertainty = t.Mapping.Error
	}

	var revision, prior, credit uint64
	key := captionKey{t.ID, m.Interval}
	if m.Text != nil {
		revision = m.Text.Revision
		prior = w.revoked[key]
	}
	replace, evict := -1, -1
	for i, old := range w.events {
		if old.Track != t.ID {
			continue
		}
		if m.Text != nil && old.Interval == m.Interval {
			replace, prior, credit = i, old.Text.Revision, old.Bytes
		}
		if m.Video != nil && old.Interval.Start < m.Interval.Start && m.Bytes <= w.cfg.MaxBytes-(w.retained-old.Bytes) &&
			(evict < 0 || old.Interval.Start < w.events[evict].Interval.Start) {
			evict = i
		}
	}
	late := t.done || (t.advanced && m.Interval.Start < t.watermark)
	fits := !t.captionsLost && (replace >= 0 || uint64(len(w.events)) < w.cfg.MaxEvents) && m.Bytes <= w.cfg.MaxBytes-(w.retained-credit)
	action, err := windowpolicy.Admit(late, m.Seq, t.next, w.cfg.Recording, revision, prior, prior != 0, fits, evict >= 0)
	if err != nil {
		return Update{}, err
	}
	retry := retryKey{t, m.Seq}
	if wanted, ok := w.retries[retry]; ok {
		got, err := identifyRetry(m)
		if err != nil {
			return Update{}, err
		}
		if got != wanted {
			return Update{}, ErrRetryMismatch
		}
	} else if m.Seq >= t.next && m.Seq <= t.gapThrough {
		return Update{}, ErrBackpressure
	}
	switch action {
	case windowpolicy.ActionLate:
		return Update{}, ErrLate
	case windowpolicy.ActionDuplicate:
		return Update{}, ErrDuplicate
	case windowpolicy.ActionSuperseded:
		return Update{}, ErrSuperseded
	case windowpolicy.ActionMissing, windowpolicy.ActionPause:
		t.retryThrough = max(t.retryThrough, m.Seq)
		if _, pinned := w.retries[retry]; !pinned {
			if uint64(len(w.retries)) >= w.cfg.MaxEvents {
				// Never forget a refusal and later accept unrelated evidence.
				t.gapThrough = max(t.gapThrough, m.Seq)
				return Update{}, ErrBackpressure
			}
			id, err := identifyRetry(m)
			if err != nil {
				return Update{}, err
			}
			if w.retries == nil {
				w.retries = make(map[retryKey]retryIdentity)
			}
			w.retries[retry] = id
		}
		if action == windowpolicy.ActionMissing {
			return Update{}, ErrSequence
		}
		return Update{}, ErrBackpressure
	case windowpolicy.ActionReplace:
		if replace >= 0 {
			w.superseded++
		}
		delete(w.revoked, key)
	case windowpolicy.ActionCoalesce:
		replace = evict
		w.dropped++
		w.gap(1)
	case windowpolicy.ActionDrop:
		w.dropped++
		w.gap(1)
		if m.Text != nil {
			w.revokeCaption(t, key, revision, replace)
		}
	case windowpolicy.ActionKeep:
	default:
		return Update{}, ErrInvalid
	}
	w.gap(m.Seq - t.next)
	delete(w.retries, retry)
	t.next = m.Seq + 1
	if action != windowpolicy.ActionDrop {
		if replace >= 0 {
			old := w.events[replace]
			w.cancelFor(old.Source)
			w.retained -= old.Bytes
			w.events[replace] = m.clone()
		} else {
			w.events = append(w.events, m.clone())
		}
		w.retained += m.Bytes
		w.peak = max(w.peak, w.retained)
	}
	return w.update(true)
}

// Gap consumes one missing sequence explicitly, including a refused recording
// submission. A recording with a gap can only settle as an abstention.
func (w *Window) Gap(p Permit, epoch, seq uint64, span Interval) (Update, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.check(p, epoch); err != nil {
		return Update{}, err
	}
	t := p.stream
	if t.done || (t.advanced && span.Start < t.watermark) {
		return Update{}, ErrLate
	}
	if seq != t.next || seq == math.MaxUint64 {
		return Update{}, ErrSequence
	}
	if _, err := w.mapSpan(t, span); err != nil {
		return Update{}, err
	}
	retry := retryKey{t, seq}
	id, pinned := w.retries[retry]
	if pinned && id.span != span {
		return Update{}, ErrRetryMismatch
	}
	delete(w.retries, retry)
	if t.Kind == Text {
		if !pinned && seq <= t.gapThrough {
			// Retry history overflowed. Any retained caption on this track
			// could be the one corrected by a missing delivery.
			for i := len(w.events) - 1; i >= 0; i-- {
				if old := w.events[i]; old.Track == t.ID {
					w.revokeCaption(t, captionKey{t.ID, old.Interval}, math.MaxUint64, i)
				}
			}
		}
		// An explicit gap carries no revision. No later delivery can prove
		// it supersedes the missing caption for this exact interval.
		replace := slices.IndexFunc(w.events, func(m Measurement) bool {
			return m.Track == t.ID && m.Interval == span
		})
		w.revokeCaption(t, captionKey{t.ID, span}, math.MaxUint64, replace)
	}
	t.next++
	w.gap(1)
	return w.update(true)
}

// Advance certifies that no further measurement will begin before watermark,
// in this track's ticks. Clock uncertainty delays finality.
func (w *Window) Advance(p Permit, epoch uint64, watermark int64) (Update, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.check(p, epoch); err != nil {
		return Update{}, err
	}
	t := p.stream
	if t.next <= t.retryThrough {
		return Update{}, ErrBackpressure
	}
	if t.advanced && watermark < t.watermark {
		return Update{}, ErrLate
	}
	var m Mapping
	if t.Mapping != nil {
		m = *t.Mapping
	}
	through, err := project(watermark, t.Clock, w.cfg.Clock, m, false)
	if err != nil {
		return Update{}, err
	}
	t.advanced, t.watermark, t.done = true, watermark, through >= w.cfg.Interval.End
	return w.update(false)
}

func (w *window) update(changed bool) (Update, error) {
	type coverage struct{ partial, uncertain bool }
	seen := make(map[string]coverage, len(w.tracks))
	allFinal, partial, uncertain := true, false, false
	for _, m := range w.events {
		c := seen[m.Track]
		c.partial = c.partial || (m.Text != nil && m.Text.Partial)
		c.uncertain = c.uncertain || (m.Uncertainty > 0 && (m.Mapped.Start < w.cfg.Interval.Start || m.Mapped.End > w.cfg.Interval.End))
		for _, r := range m.Results {
			c.uncertain = c.uncertain || r.UncertaintyPPM > w.cfg.MaxUncertaintyPPM
		}
		seen[m.Track] = c
	}
	var requests []string
	for id, t := range w.tracks {
		c, ok := seen[id]
		allFinal = allFinal && t.done
		partial = partial || c.partial
		uncertain = uncertain || c.uncertain
		ask, err := windowpolicy.RequestMore(!t.done, ok, c.partial, c.uncertain)
		if err != nil {
			return Update{}, err
		}
		if ask {
			requests = append(requests, id)
		}
	}
	slices.Sort(requests)
	w.sealed = allFinal
	progress, err := windowpolicy.ProgressFor(len(seen) == len(w.tracks), allFinal, partial, w.gaps, uncertain, len(w.pending) > 0)
	if err != nil {
		return Update{}, err
	}
	final := progress == windowpolicy.ProgressCommit || progress == windowpolicy.ProgressAbstain
	if changed || final {
		w.revision++
	}
	u := Update{
		Scope: w.cfg.Scope, Audience: w.cfg.Audience, Recordable: w.recordable,
		Epoch: w.cfg.Epoch, Clock: w.cfg.Clock, Interval: w.cfg.Interval,
		RequestMore: requests,
		Preview:     changed && progress == windowpolicy.ProgressPreview, Final: final, Abstain: progress == windowpolicy.ProgressAbstain,
		Revision: w.revision, RetainedBytes: w.retained, PeakBytes: w.peak, Gaps: w.gaps, Dropped: w.dropped, Superseded: w.superseded, Uncertain: uncertain,
	}
	if u.Preview || u.Final {
		u.Evidence = make([]Measurement, len(w.events))
		for i, m := range w.events {
			u.Evidence[i] = m.clone()
		}
	}
	if final {
		if !u.Abstain {
			u.lineage = w.lineage()
		}
		w.close()
	}
	return u, nil
}

// Health is the aggregate view for diagnostics. It deliberately omits source
// references, identity, content, model output and raw transcripts.
type Health struct {
	RetainedBytes, PeakBytes, Gaps, Dropped uint64
	Pending                                 int
	Closed                                  bool
}

func (w *Window) Health() Health {
	w.mu.Lock()
	defer w.mu.Unlock()
	return Health{RetainedBytes: w.retained, PeakBytes: w.peak, Gaps: w.gaps, Dropped: w.dropped, Pending: len(w.pending), Closed: w.closed}
}

func (w *window) close() {
	w.closed = true
	for _, t := range w.tracks {
		t.parents = nil
	}
	w.events = nil
	w.revoked = nil
	w.retries = nil
	w.retained = 0
	for op := range w.pending {
		op.cancel()
	}
	clear(w.pending)
}

// Cancel revokes the preview, retires permits and signals every worker.
func (w *Window) Cancel() (Update, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return Update{}, ErrClosed
	}
	w.close()
	w.revision++
	return Update{
		Scope: w.cfg.Scope, Audience: w.cfg.Audience, Recordable: w.recordable,
		Epoch: w.cfg.Epoch, Clock: w.cfg.Clock, Interval: w.cfg.Interval,
		Cancelled: true, Revision: w.revision, PeakBytes: w.peak, Gaps: w.gaps, Dropped: w.dropped, Superseded: w.superseded,
	}, nil
}
