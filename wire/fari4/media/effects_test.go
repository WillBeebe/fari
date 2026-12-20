package media

import (
	"context"
	"errors"
	"testing"
	"time"
)

func request(kind Effect) Request {
	return Request{Epoch: 1, Seq: 1, Kind: kind, ModelRevision: "model-v1", Budget: 10}
}

func TestRegionAuthorityAndResultLineage(t *testing.T) {
	w, ps := open(t, config(Track{ID: "still", Source: "photo", Kind: Image}))
	p := ps["still"]
	m := sample(Image)
	m.Value = 231
	m.Image.Crop = &Rect{X: 16, Y: 10, Width: 50, Height: 50}
	u := mustUpdate(w.Observe(p, m))
	m.Image.Crop.Width = 112
	worker := func(_ context.Context, task Task) (Result, error) {
		if task.Source != u.Evidence[0].Source || task.Source.Audience != "viewer" || task.Source.Recordable || task.Region.Width != 10 ||
			task.Source.Scope != "call" || task.Source.Source != "photo" || task.Value != 0 {
			t.Fatal(task)
		}
		task.Region.Width = 100
		// A worker cannot choose a different source or increase its authority.
		return Result{Source: SourceRef{Recordable: true, Audience: "other"}, ModelRevision: "model-v1", Value: 17, Cost: 10, Region: task.Region}, nil
	}
	req := request(OCR)
	req.Region = &Rect{X: 16, Y: 10, Width: 51, Height: 10}
	if _, err := w.Perceive(t.Context(), p, req, worker); err != ErrPermit {
		t.Fatal(err)
	}
	req.Region = &Rect{X: 17, Y: 10, Width: 10, Height: 10}
	v := mustUpdate(w.Perceive(t.Context(), p, req, worker))
	if !v.Preview || v.Revision <= u.Revision || v.Recordable || len(v.Evidence[0].Results) != 1 {
		t.Fatal(v)
	}
	result := v.Evidence[0].Results[0]
	if result.Source != u.Evidence[0].Source || result.Value != 17 || result.Cost != 10 || *result.Region != *req.Region || result.Kind != OCR {
		t.Fatal(result)
	}
	if _, err := w.Perceive(t.Context(), p, req, worker); err != ErrDuplicate {
		t.Fatal(err)
	}
	result.Region.Width = 30
	z := mustUpdate(w.Advance(p, 1, 100))
	if !z.Final || z.Abstain || z.Evidence[0].Results[0].Region.Width != 10 {
		t.Fatal(z)
	}
}

func TestLevelRequiresOriginalMeasurementRegion(t *testing.T) {
	w, ps := open(t, config(Track{ID: "cam", Source: "video", Kind: Video}))
	p := ps["cam"]
	m := sample(Video)
	m.Value = 151
	crop := Rect{X: 10, Y: 15, Width: 80, Height: 40}
	m.Video.Frame.Crop = &crop
	mustUpdate(w.Observe(p, m))
	req := request(Level)
	req.Region = &Rect{X: 10, Y: 15, Width: 30, Height: 20}
	calls := 0
	worker := func(_ context.Context, task Task) (Result, error) {
		calls++
		if task.Region == nil || *task.Region != crop || task.Value != 151 {
			t.Fatal(task)
		}
		return Result{ModelRevision: task.ModelRevision, Cost: 1, Value: 1}, nil
	}
	if _, err := w.Perceive(t.Context(), p, req, worker); err != ErrPermit || calls != 0 {
		t.Fatalf("attributed whole-crop brightness to a subregion: %d dispatches, %v", calls, err)
	}
	req.Region = nil
	u := mustUpdate(w.Perceive(t.Context(), p, req, worker))
	if !u.Preview || calls != 1 || *u.Evidence[0].Results[0].Region != crop {
		t.Fatal(u)
	}
}

func TestFailedOrUncertainEffectsAbstain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result Result
	}{
		{"wrong model", Result{ModelRevision: "other"}},
		{"budget exceeded", Result{ModelRevision: "model-v1", Cost: 11}},
		{"bad uncertainty", Result{ModelRevision: "model-v1", UncertaintyPPM: 1_000_001}},
		{"low confidence", Result{ModelRevision: "model-v1", UncertaintyPPM: 600_000}},
		{"worker failed", Result{}},
		{"context cancelled", Result{ModelRevision: "model-v1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config(Track{ID: "audio", Kind: Audio, Source: "mic"})
			c.MaxUncertaintyPPM = 500_000
			w, ps := open(t, c)
			p := ps["audio"]
			mustUpdate(w.Observe(p, sample(Audio)))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			u, err := w.Perceive(ctx, p, request(Transcribe), func(context.Context, Task) (Result, error) {
				switch tc.name {
				case "worker failed":
					panic("host failure")
				case "context cancelled":
					cancel()
				}
				return tc.result, nil
			})
			if tc.name == "low confidence" {
				if err != nil || !u.Uncertain || len(u.Evidence[0].Results) != 1 {
					t.Fatal(u, err)
				}
			} else if err == nil || u.Gaps != 1 || len(u.Evidence[0].Results) != 0 {
				t.Fatal(u, err)
			}
			if z := mustUpdate(w.Advance(p, 1, 100)); !z.Final || !z.Abstain || w.Health().Pending != 0 {
				t.Fatal(z)
			}
		})
	}
}

func TestPendingEffectsDelayOrLoseAuthority(t *testing.T) {
	for _, mode := range []string{"resolve", "cancel", "supersede"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			c := config(Track{ID: "film", Kind: Video, Source: "clip"})
			c.MaxEvents = 1
			w, ps := open(t, c)
			p := ps["film"]
			m := sample(Video)
			mustUpdate(w.Observe(p, m))
			start, release := make(chan struct{}), make(chan struct{})
			worker := func(ctx context.Context, _ Task) (Result, error) {
				close(start)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return Result{ModelRevision: "model-v1", Value: 1}, nil
			}
			type completion struct {
				u   Update
				err error
			}
			done := make(chan completion, 1)
			go func() {
				u, err := w.Perceive(ctx, p, request(TrackObjects), worker)
				done <- completion{u, err}
			}()
			select {
			case <-start:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if w.Health().Pending != 1 {
				t.Fatal("pending slot lost")
			}
			if _, err := w.Perceive(ctx, p, request(TrackObjects), worker); err != ErrDuplicate {
				t.Fatal(err)
			}
			if _, err := w.Perceive(ctx, p, request(Learned), worker); err != ErrBackpressure {
				t.Fatal(err)
			}
			switch mode {
			case "resolve":
				if u := mustUpdate(w.Advance(p, 1, 100)); u.Final {
					t.Fatal("committed with outstanding work")
				}
				if _, err := w.Perceive(ctx, p, request(Learned), worker); err != ErrLate {
					t.Fatal("accepted new work after final watermark", err)
				}
				close(release)
			case "cancel":
				if u := mustUpdate(w.Cancel()); !u.Cancelled || u.Final {
					t.Fatal(u)
				}
			case "supersede":
				m.Seq, m.Interval = 2, Interval{20, 40}
				mustUpdate(w.Observe(p, m))
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case r := <-done:
				switch mode {
				case "resolve":
					if r.err != nil || !r.u.Final || r.u.Abstain || r.u.Evidence[0].Results[0].Kind != TrackObjects {
						t.Fatal(r)
					}
				case "cancel":
					if !errors.Is(r.err, ErrClosed) || r.u.Final {
						t.Fatal(r)
					}
				case "supersede":
					if !errors.Is(r.err, ErrSuperseded) {
						t.Fatal(r)
					}
					cur, err := w.Read(p, 1, 2)
					if err != nil || len(cur.Results) > 0 {
						t.Fatal(cur, err)
					}
				}
			}
			if w.Health().Pending != 0 {
				t.Fatal("leaked effect")
			}
		})
	}
}
