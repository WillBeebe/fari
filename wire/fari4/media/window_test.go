package media

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
)

var ms = Clock{"wall", 1, 1000}

func config(tracks ...Track) Config {
	return Config{Scope: "call", Audience: "viewer", Epoch: 1, Clock: ms, Interval: Interval{0, 100},
		Tracks: tracks, MaxEvents: 16, MaxBytes: 4096}
}

func open(t *testing.T, c Config) (*Window, map[string]Permit) {
	t.Helper()
	w, err := NewWindow(c)
	if err != nil {
		t.Fatal(err)
	}
	p := make(map[string]Permit)
	for _, tr := range c.Tracks {
		p[tr.ID], err = w.Permit(tr.ID, c.Audience)
		if err != nil {
			t.Fatal(err)
		}
	}
	return w, p
}

func image() ImageInfo {
	return ImageInfo{Width: 128, Height: 72, Orientation: 1, ColorSpace: "sRGB"}
}

func sample(kind Kind) Measurement {
	m := Measurement{Ref: "ref", Epoch: 1, Seq: 1, Interval: Interval{0, 20}, Bytes: 16}
	switch kind {
	case Text:
		m.Text = &TextInfo{UTF8: "hello", Revision: 1}
		m.Bytes = 0
	case Image:
		i := image()
		m.Image = &i
	case Video:
		m.Video = &VideoInfo{Frame: image(), DecodeOrder: 1}
	case Audio:
		m.Audio = &AudioInfo{Rate: 16000, Channels: 1, Frames: 320, Layout: "mono"}
		m.Bytes = 640
	}
	return m
}

func mustUpdate(u Update, err error) Update {
	if err != nil {
		panic(err)
	}
	return u
}

func TestMapInterval(t *testing.T) {
	for _, tc := range []struct {
		from       Clock
		m          *Mapping
		span, want Interval
		fail       bool
	}{
		{ms, nil, Interval{0, 1}, Interval{0, 1}, false},
		{Clock{"video", 1, 3}, &Mapping{Offset: 10, Error: 1}, Interval{-1, 1}, Interval{-325, 345}, false},
		{Clock{"audio", 1, 48000}, &Mapping{}, Interval{0, 960}, Interval{0, 20}, false},
		{Clock{"audio", 1, 48000}, nil, Interval{0, 960}, Interval{}, true},
		{Clock{"wall", 1, 48000}, nil, Interval{0, 960}, Interval{}, true},
		{Clock{"wall", 1, 0}, nil, Interval{0, 960}, Interval{}, true},
		{Clock{"video", 1, 1}, &Mapping{}, Interval{0, math.MaxInt64}, Interval{}, true},
		{Clock{"video", 1, 1000}, &Mapping{Error: math.MaxUint64}, Interval{-1, 0}, Interval{}, true},
		{ms, nil, Interval{1, 1}, Interval{}, true},
	} {
		got, err := MapInterval(tc.from, ms, tc.m, tc.span)
		if (err != nil) != tc.fail || got != tc.want {
			t.Errorf("%+v: %v, %v", tc, got, err)
		}
	}
}

func TestUncertainClockAndWatermark(t *testing.T) {
	c := config(Track{ID: "mic", Kind: Audio, Source: "microphone", Clock: Clock{"capture", 1, 16000}})
	if _, err := NewWindow(c); !errors.Is(err, ErrClock) {
		t.Fatal(err)
	}
	c.Tracks[0].Mapping = &Mapping{Offset: 5, Error: 2}
	w, p := open(t, c)
	// Track declarations are frozen on admission.
	c.Tracks[0].Mapping.Error = 0
	m := sample(Audio)
	m.Interval = Interval{0, 320}
	u := mustUpdate(w.Observe(p["mic"], m))
	if !u.Preview || u.Uncertain || u.Evidence[0].Mapped != (Interval{3, 27}) || u.Evidence[0].Uncertainty != 2 {
		t.Fatal(u)
	}
	if u := mustUpdate(w.Advance(p["mic"], 1, 1520)); u.Final {
		t.Fatal("ignored mapping error")
	}
	if _, err := w.Advance(p["mic"], 1, 1519); err != ErrLate {
		t.Fatal(err)
	}
	if u := mustUpdate(w.Advance(p["mic"], 1, 1552)); !u.Final || u.Abstain {
		t.Fatal(u)
	}

	c.Tracks[0].Mapping = &Mapping{Error: 1}
	w, p = open(t, c)
	mustUpdate(w.Observe(p["mic"], m))
	if u := mustUpdate(w.Advance(p["mic"], 1, 1616)); !u.Final || !u.Abstain || !u.Uncertain {
		t.Fatal(u)
	}
}

func TestSharedCaptureClock(t *testing.T) {
	mic := Track{ID: "mic", Source: "audio", Kind: Audio, Clock: Clock{"capture", 1, 1000}, Mapping: &Mapping{Offset: 10}}
	cam := Track{ID: "cam", Source: "video", Kind: Video, Clock: mic.Clock, Mapping: &Mapping{Offset: 10}}
	open(t, config(mic, cam))
	cam.Clock.Den++
	if _, err := NewWindow(config(mic, cam)); err != ErrClock {
		t.Fatal(err)
	}
	cam.Clock = mic.Clock
	cam.Mapping.Offset++
	if _, err := NewWindow(config(mic, cam)); err != ErrClock {
		t.Fatal(err)
	}
}

func TestFourTrackWindow(t *testing.T) {
	w, p := open(t, config(Track{ID: "mic", Kind: Audio, Source: "input"}, Track{ID: "cue", Kind: Text, Source: "captions"},
		Track{ID: "still", Kind: Image, Source: "photo", Recordable: true}, Track{ID: "film", Kind: Video, Source: "clip"}))
	// Decode order differs from presentation order. Neither timing nor frame
	// durations can be reconstructed from arrival sequence.
	f := sample(Video)
	f.Interval = Interval{30, 40}
	mustUpdate(w.Observe(p["film"], f))
	f.Seq, f.Video.DecodeOrder = 2, 2
	f.Interval = Interval{0, 30}
	mustUpdate(w.Observe(p["film"], f))
	mustUpdate(w.Observe(p["still"], sample(Image)))
	a := sample(Audio)
	if u := mustUpdate(w.Observe(p["mic"], a)); u.Preview || u.Final {
		t.Fatal(u)
	}
	c := sample(Text)
	c.Text.Partial = true
	first := mustUpdate(w.Observe(p["cue"], c))
	if !first.Preview || first.Recordable || len(first.Evidence) != 5 {
		t.Fatal(first)
	}
	if _, err := w.Observe(p["cue"], c); err != ErrDuplicate {
		t.Fatal(err)
	}
	c.Seq = 2
	if _, err := w.Observe(p["cue"], c); err != ErrSuperseded {
		t.Fatal(err)
	}
	c.Text.Revision, c.Text.Partial, c.Text.UTF8 = 2, false, "updated"
	u := mustUpdate(w.Observe(p["cue"], c))
	if !u.Preview || u.Revision <= first.Revision || u.Superseded != 1 || u.RetainedBytes != 640+3*16+7 {
		t.Fatal(u)
	}
	if first.Evidence[4].Text.UTF8 != "hello" || !first.Evidence[4].Text.Partial {
		t.Fatal("mutated earlier preview")
	}
	for _, id := range []string{"cue", "still", "mic"} {
		if u := mustUpdate(w.Advance(p[id], 1, 100)); u.Final || u.Preview {
			t.Fatal("early settlement")
		}
	}
	if _, err := w.Observe(p["cue"], c); err != ErrLate {
		t.Fatal(err)
	}
	u = mustUpdate(w.Advance(p["film"], 1, 100))
	if !u.Final || u.Preview || u.Abstain || u.Evidence[4].Text.UTF8 != "updated" ||
		u.Evidence[0].Video.DecodeOrder != 1 || u.Evidence[0].Interval.Start != 30 || u.Evidence[1].Interval.End != 30 {
		t.Fatal(u)
	}
	if _, err := w.Advance(p["mic"], 1, 100); err != ErrClosed {
		t.Fatal("second settlement", err)
	}
	if _, err := w.Cancel(); err != ErrClosed {
		t.Fatal("cancel after commit", err)
	}
	if h := w.Health(); !h.Closed || h.RetainedBytes != 0 || h.PeakBytes != u.PeakBytes {
		t.Fatal(h)
	}
}

func TestCaptionGraphemesAndIsolation(t *testing.T) {
	w, p := open(t, config(Track{ID: "cue", Kind: Text, Source: "captions"}))
	m := sample(Text)
	m.Text = &TextInfo{UTF8: "e\u0301👩‍🚀", Revision: 1, Normalization: "NFD", Spans: []Span{{0, 3}, {3, 14}}, Graphemes: []int{0, 1, 2}}
	u := mustUpdate(w.Observe(p["cue"], m))
	bounds := []int{0, 3, 14}
	if !slices.Equal(u.Evidence[0].Text.Graphemes, bounds) || u.RetainedBytes != 14 {
		t.Fatal(u.Evidence[0].Text)
	}
	m.Text.Spans[0].Start = 1
	u.Evidence[0].Text.Graphemes[0] = 3
	u.Evidence[0].Text.UTF8 = "changed"
	r, err := w.Read(p["cue"], 1, 1)
	if err != nil || r.Text.UTF8 != m.Text.UTF8 || r.Text.Spans[0].Start != 0 || !slices.Equal(r.Text.Graphemes, bounds) {
		t.Fatal(r, err)
	}
	b, _ := json.Marshal(w.Health())
	if strings.Contains(string(b), "captions") || strings.Contains(string(b), m.Text.UTF8) {
		t.Fatalf("sensitive health data: %s", b)
	}
	for _, bad := range []TextInfo{
		{UTF8: "e\u0301", Revision: 2, Spans: []Span{{0, 1}}},
		{UTF8: "e\u0301", Revision: 2, Normalization: "NFC"},
		{UTF8: "👩‍🚀", Revision: 2, Spans: []Span{{0, 4}}},
		{UTF8: "\xff", Revision: 2}, {UTF8: "x", Revision: 0}, {UTF8: strings.Repeat("x", 4097), Revision: 2},
	} {
		m.Seq, m.Text = 2, &bad
		if _, err := w.Observe(p["cue"], m); err != ErrInvalid {
			t.Fatal(err)
		}
	}
}

func TestAuthorityAndBounds(t *testing.T) {
	c := config(Track{ID: "mic", Source: "audio", Kind: Audio})
	w, p := open(t, c)
	other, _ := open(t, c)
	a := sample(Audio)
	if _, err := other.Observe(p["mic"], a); err != ErrPermit {
		t.Fatal(err)
	}
	if _, err := w.Permit("mic", "observer"); err != ErrPermit {
		t.Fatal(err)
	}
	if _, err := w.Read(Permit{}, 1, 1); err != ErrPermit {
		t.Fatal(err)
	}
	if _, err := w.Advance(p["mic"], 2, 1); err != ErrEpoch {
		t.Fatal(err)
	}
	if _, err := w.Observe(p["mic"], sample(Image)); err != ErrInvalid {
		t.Fatal(err)
	}
	c.Recording = true
	if _, err := NewWindow(c); err != ErrPermit {
		t.Fatal(err)
	}
	for _, bad := range []func(*Measurement){
		func(m *Measurement) { m.Audio.Frames-- },
		func(m *Measurement) { m.Audio.Channels++ },
		func(m *Measurement) { m.Audio.Origin = math.MaxUint64 },
		func(m *Measurement) { m.Seq = math.MaxUint64 },
		func(m *Measurement) { m.Track = "film" },
		func(m *Measurement) { m.Source.Recordable = true },
		func(m *Measurement) { m.Image = &ImageInfo{} },
	} {
		m := sample(Audio)
		bad(&m)
		if _, err := w.Observe(p["mic"], m); err != ErrInvalid {
			t.Fatal(err)
		}
	}
	for _, span := range []Interval{{-20, 0}, {100, 120}} {
		a.Interval = span
		if _, err := w.Observe(p["mic"], a); err != ErrOutside {
			t.Fatal(err)
		}
	}
	mustUpdate(w.Advance(p["mic"], 1, 1))
	if _, err := w.Observe(p["mic"], sample(Audio)); err != ErrLate {
		t.Fatal(err)
	}
	if u := mustUpdate(w.Advance(p["mic"], 1, 100)); !u.Final || !u.Abstain {
		t.Fatal(u)
	}
}

func TestOverloadAndRecording(t *testing.T) {
	c := config(Track{ID: "cam", Kind: Video, Source: "film", Recordable: true})
	c.MaxEvents, c.MaxBytes = 1, 16
	for _, record := range []bool{false, true} {
		c.Recording = record
		w, ps := open(t, c)
		p := ps["cam"]
		m := sample(Video)
		mustUpdate(w.Observe(p, m))
		m.Seq, m.Interval = 2, Interval{20, 50}
		if record {
			if _, err := w.Observe(p, m); err != ErrBackpressure {
				t.Fatal(err)
			}
			if _, err := w.Advance(p, 1, 100); err != ErrBackpressure {
				t.Fatal(err)
			}
			u := mustUpdate(w.Gap(p, 1, 2, m.Interval))
			if u.Gaps != 1 || u.Dropped != 0 || u.Evidence[0].Seq != 1 {
				t.Fatal(u)
			}
		} else {
			u := mustUpdate(w.Observe(p, m))
			if u.Gaps != 1 || u.Dropped != 1 || u.Evidence[0].Seq != 2 {
				t.Fatal(u)
			}
			m.Seq, m.Bytes = 4, math.MaxUint64
			u = mustUpdate(w.Observe(p, m))
			if u.Gaps != 3 || u.Dropped != 2 || u.Evidence[0].Seq != 2 {
				t.Fatal(u)
			}
		}
		if u := mustUpdate(w.Advance(p, 1, 100)); !u.Final || !u.Abstain || u.PeakBytes != 16 {
			t.Fatal(u)
		}
	}
}

func TestRecordingTracksHighestRefusedSequence(t *testing.T) {
	c := config(Track{ID: "cam", Kind: Video, Source: "film", Recordable: true})
	c.Recording = true
	for _, gap := range []bool{false, true} {
		w, ps := open(t, c)
		p := ps["cam"]
		frame := func(seq uint64) Measurement {
			m := sample(Video)
			m.Seq, m.Video.DecodeOrder = seq, seq
			m.Interval = Interval{int64(seq-1) * 20, int64(seq) * 20}
			return m
		}
		for _, seq := range []uint64{3, 2} {
			if _, err := w.Observe(p, frame(seq)); err != ErrSequence {
				t.Fatal(err)
			}
		}
		for _, seq := range []uint64{1, 2, 3} {
			if u, err := w.Advance(p, 1, 100); err != ErrBackpressure || u.Final {
				t.Fatalf("advanced with outstanding delivery %d: %+v %v", seq, u, err)
			}
			if gap && seq == 2 {
				mustUpdate(w.Gap(p, 1, seq, frame(seq).Interval))
			} else {
				mustUpdate(w.Observe(p, frame(seq)))
			}
		}
		u := mustUpdate(w.Advance(p, 1, 100))
		if !u.Final || u.Abstain != gap || (u.Gaps == 1) != gap {
			t.Fatal(u)
		}
	}
}

func TestDroppedAndPartialCaptions(t *testing.T) {
	c := config(Track{ID: "cue", Kind: Text, Source: "captions"})
	c.MaxBytes = 5
	for _, drop := range []bool{false, true} {
		w, p := open(t, c)
		m := sample(Text)
		m.Text.Partial = true
		mustUpdate(w.Observe(p["cue"], m))
		if drop {
			m.Seq, m.Text.Revision, m.Text.UTF8 = 2, 2, "larger"
			u := mustUpdate(w.Observe(p["cue"], m))
			if u.Preview || u.RetainedBytes != 0 || u.Superseded != 1 || u.Gaps != 1 {
				t.Fatal(u)
			}
		}
		u := mustUpdate(w.Advance(p["cue"], 1, 100))
		if !u.Final || !u.Abstain {
			t.Fatal(u)
		}
	}
}

func TestRevokedCaptionRequiresNewRevision(t *testing.T) {
	c := config(Track{ID: "cue", Kind: Text, Source: "captions"})
	c.MaxBytes, c.MaxEvents = 5, 1
	w, ps := open(t, c)
	p := ps["cue"]
	m := sample(Text)
	mustUpdate(w.Observe(p, m))
	m.Seq, m.Text.Revision, m.Text.UTF8 = 2, 2, "corrected"
	if u := mustUpdate(w.Observe(p, m)); u.Preview || u.Dropped != 1 || u.Superseded != 1 {
		t.Fatal(u)
	}
	for _, revision := range []uint64{1, 2} {
		m.Seq, m.Text.Revision, m.Text.UTF8 = 3, revision, "hello"
		if u, err := w.Observe(p, m); err != ErrSuperseded || u.Preview {
			t.Fatalf("revived caption %d: %+v %v", revision, u, err)
		}
	}
	m.Text.Revision, m.Text.UTF8 = 3, "new"
	if u := mustUpdate(w.Observe(p, m)); !u.Preview || u.Evidence[0].Text.UTF8 != "new" || u.Gaps != 1 {
		t.Fatal(u)
	}
	if u := mustUpdate(w.Advance(p, 1, 100)); !u.Abstain || len(w.revoked) != 0 {
		t.Fatal(u)
	}
}

func TestBoundedCaptionRevocationHistory(t *testing.T) {
	c := config(Track{ID: "cue", Kind: Text, Source: "captions"})
	c.MaxBytes, c.MaxEvents = 5, 1
	w, ps := open(t, c)
	p := ps["cue"]
	m := sample(Text)
	m.Text.UTF8, m.Text.Revision = "oversize", 2
	mustUpdate(w.Observe(p, m))
	m.Seq, m.Interval = 2, Interval{20, 40}
	mustUpdate(w.Observe(p, m))
	m.Seq, m.Text.Revision, m.Text.UTF8 = 3, 1, "old"
	u := mustUpdate(w.Observe(p, m))
	if u.Preview || u.Dropped != 3 || u.Gaps != 3 || len(w.revoked) > 1 {
		t.Fatal(u)
	}
	if u := mustUpdate(w.Advance(p, 1, 100)); !u.Abstain {
		t.Fatal(u)
	}
}

func TestRecordingGapRevokesCaption(t *testing.T) {
	c := config(Track{ID: "cue", Kind: Text, Source: "captions", Recordable: true})
	c.MaxBytes, c.Recording = 5, true
	w, ps := open(t, c)
	p := ps["cue"]
	m := sample(Text)
	mustUpdate(w.Observe(p, m))
	m.Seq, m.Text.Revision, m.Text.UTF8 = 2, 2, "oversized"
	if _, err := w.Observe(p, m); err != ErrBackpressure {
		t.Fatal(err)
	}
	u := mustUpdate(w.Gap(p, 1, 2, m.Interval))
	if u.Preview || u.RetainedBytes != 0 || u.Gaps != 1 || u.Dropped != 0 || u.Superseded != 1 {
		t.Fatal(u)
	}
	m.Seq, m.Text.Revision, m.Text.UTF8 = 3, 3, "late"
	if _, err := w.Observe(p, m); err != ErrSuperseded {
		t.Fatal(err)
	}
	m.Interval = Interval{20, 40}
	if u := mustUpdate(w.Observe(p, m)); !u.Preview || u.Gaps != 1 {
		t.Fatal(u)
	}
	if u := mustUpdate(w.Advance(p, 1, 100)); !u.Abstain || len(u.Evidence) != 1 || u.Evidence[0].Seq != 3 {
		t.Fatal(u)
	}
}

func TestRecordingCorrectionPinsIdentityUntilGap(t *testing.T) {
	c := config(Track{ID: "cue", Kind: Text, Source: "captions", Recordable: true})
	c.MaxBytes, c.Recording = 5, true
	w, ps := open(t, c)
	p := ps["cue"]
	m := sample(Text)
	m.Text.UTF8 = "old"
	mustUpdate(w.Observe(p, m))
	m.Seq, m.Ref, m.Text.Revision, m.Text.UTF8 = 2, "correction", 2, "oversized"
	for range 2 {
		if _, err := w.Observe(p, m); err != ErrBackpressure {
			t.Fatal(err)
		}
	}
	for _, change := range []func(*Measurement){
		func(x *Measurement) { x.Ref = "other" },
		func(x *Measurement) { x.Interval = Interval{20, 40} },
		func(x *Measurement) { x.Text.Revision++ },
		func(x *Measurement) { x.Text.UTF8 = "x" },
		func(x *Measurement) { x.Text.Partial = true },
		func(x *Measurement) { x.Text.Spans = []Span{{0, 1}} },
		func(x *Measurement) { x.Bytes = 30 },
		func(x *Measurement) { x.Value++ },
	} {
		x := m.clone()
		change(&x)
		if _, err := w.Observe(p, x); err != ErrRetryMismatch {
			t.Fatalf("accepted alternate delivery %+v: %v", x, err)
		}
	}
	if _, err := w.Gap(p, 1, 2, Interval{20, 40}); err != ErrRetryMismatch {
		t.Fatal(err)
	}
	if u, err := w.Advance(p, 1, 100); err != ErrBackpressure || u.Final {
		t.Fatal(u, err)
	}
	mustUpdate(w.Gap(p, 1, 2, m.Interval))
	if u := mustUpdate(w.Advance(p, 1, 100)); !u.Final || !u.Abstain || u.Gaps != 1 || len(u.Evidence) != 0 || len(w.retries) != 0 {
		t.Fatal(u)
	}
}

func TestRecordingIdenticalRetryAfterSpaceReleased(t *testing.T) {
	c := config(Track{ID: "cue", Kind: Text, Source: "captions", Recordable: true}, Track{ID: "other", Kind: Text, Source: "other", Recordable: true})
	c.Recording, c.MaxBytes = true, 10
	w, ps := open(t, c)
	m := sample(Text)
	for _, p := range ps {
		mustUpdate(w.Observe(p, m))
	}
	m.Seq, m.Text.Revision, m.Text.UTF8 = 2, 2, "corrected"
	if _, err := w.Observe(ps["cue"], m); err != ErrBackpressure {
		t.Fatal(err)
	}
	m.Text.UTF8 = "x"
	mustUpdate(w.Observe(ps["other"], m))
	if _, err := w.Observe(ps["cue"], m); err != ErrRetryMismatch {
		t.Fatal(err)
	}
	m.Text.UTF8 = "corrected"
	u := mustUpdate(w.Observe(ps["cue"], m))
	if !u.Preview || len(w.retries) != 0 || u.RetainedBytes != 10 {
		t.Fatal(u)
	}
	mustUpdate(w.Advance(ps["other"], 1, 100))
	if u := mustUpdate(w.Advance(ps["cue"], 1, 100)); !u.Final || u.Abstain || u.Gaps != 0 {
		t.Fatal(u)
	}
}

func TestRecordingOutOfOrderRetryAndOverflow(t *testing.T) {
	c := config(Track{ID: "cue", Kind: Text, Source: "captions", Recordable: true})
	c.Recording, c.MaxEvents = true, 1
	w, ps := open(t, c)
	p := ps["cue"]
	m := sample(Text)
	mustUpdate(w.Observe(p, m))
	m.Seq, m.Text.Revision = 3, 3
	if _, err := w.Observe(p, m); err != ErrSequence {
		t.Fatal(err)
	}
	m.Text.Revision = 4
	if _, err := w.Observe(p, m); err != ErrRetryMismatch {
		t.Fatal(err)
	}
	m.Seq = 4
	if _, err := w.Observe(p, m); err != ErrBackpressure || len(w.retries) != 1 {
		t.Fatal(err)
	}
	// Overflow cannot be repaired by substituting another delivery, even
	// after retrying all the lower sequences. A gap revokes every possible
	// antecedent of a correction whose identity could not be retained.
	mustUpdate(w.Gap(p, 1, 2, Interval{20, 40}))
	m.Seq, m.Text.Revision = 3, 3
	mustUpdate(w.Gap(p, 1, 3, m.Interval))
	m.Seq, m.Interval = 4, Interval{40, 60}
	if _, err := w.Observe(p, m); err != ErrBackpressure {
		t.Fatal(err)
	}
	mustUpdate(w.Gap(p, 1, 4, m.Interval))
	if u := mustUpdate(w.Advance(p, 1, 100)); !u.Final || !u.Abstain || len(u.Evidence) != 0 {
		t.Fatal(u)
	}
}

func TestSingleTerminalEvent(t *testing.T) {
	w, p := open(t, config(Track{ID: "mic", Kind: Audio, Source: "audio"}))
	mustUpdate(w.Observe(p["mic"], sample(Audio)))
	copied := *w
	var wg sync.WaitGroup
	out := make(chan Update, 16)
	for i := range 16 {
		wg.Go(func() {
			var u Update
			var err error
			if i%2 == 0 {
				u, err = w.Cancel()
			} else {
				u, err = copied.Advance(p["mic"], 1, 100)
			}
			if err == nil {
				out <- u
			} else if err != ErrClosed {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(out)
	if len(out) != 1 {
		t.Fatalf("got %d terminal events", len(out))
	}
	u := <-out
	if u.Cancelled == u.Final {
		t.Fatal(u)
	}
}

func TestExactOverlap(t *testing.T) {
	// Both rounded envelopes cover [0,1), even when exact intervals
	// only touch inside that tick.
	a := Measurement{Source: SourceRef{Clock: Clock{"a", 1, 10_000}}, Interval: Interval{0, 3}}
	b := Measurement{Source: SourceRef{Clock: Clock{"b", 1, 20_000}}, Interval: Interval{6, 10}}
	u := Update{Clock: ms, Evidence: []Measurement{a, b}}
	check := func(possible, certain bool) {
		t.Helper()
		p, c, err := u.Overlap(0, 1)
		if err != nil || p != possible || c != certain {
			t.Fatalf("got (%t,%t,%v), want (%t,%t)", p, c, err, possible, certain)
		}
	}
	check(false, false)
	u.Evidence[1].Interval.Start--
	check(true, true)
	u.Evidence[1].Uncertainty = 1
	check(true, false)
	u.Evidence[1].Offset = 2
	check(false, false)
	u.Evidence[0].Uncertainty = 1
	check(true, false)
	u.Evidence[0] = u.Evidence[1]
	check(true, true)
	u.Evidence[0].Interval.Start = 10
	u.Evidence[0].Interval.End = 11
	check(false, false)
	u.Evidence[0].Offset++
	if _, _, err := u.Overlap(0, 1); err != ErrClock {
		t.Fatal("conflicting clock offsets", err)
	}
	if _, _, err := u.Overlap(0, 2); err != ErrInvalid {
		t.Fatal("invalid evidence index", err)
	}
}
