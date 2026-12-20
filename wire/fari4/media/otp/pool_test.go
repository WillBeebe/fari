package otp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/media"
)

func withOTP(t *testing.T) context.Context {
	t.Helper()
	for _, name := range []string{"erl", "erlc"} {
		if _, err := exec.LookPath(name); err != nil {
			if os.Getenv("FARI_REQUIRE_OTP") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s", name)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func task(v uint64) media.Task {
	return media.Task{Kind: media.Level, Source: media.SourceRef{Kind: media.Image}, Value: v, Budget: 1, ModelRevision: Revision}
}

func TestSupervisedFeatures(t *testing.T) {
	ctx := withOTP(t)
	p, err := New(ctx, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// Check independent outcomes for every possible input and exercise
	// concurrent, correlated responses from four supervised actors.
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for v := uint64(i); v <= 255; v += 4 {
				r, err := p.Work(ctx, task(v))
				uncertainty := uint64(100_000)
				if v >= 120 && v < 136 {
					uncertainty = 1_000_000
				} else if v >= 96 && v < 160 {
					uncertainty = 500_000
				}
				if err != nil || r.Value != v/128 || r.Cost != 1 || r.UncertaintyPPM != uncertainty || r.ModelRevision != Revision {
					t.Errorf("level %d: %+v, %v", v, r, err)
					return
				}
			}
		})
	}
	wg.Wait()
	if _, err := p.Work(ctx, task(256)); !errors.Is(err, media.ErrEffect) {
		t.Fatal(err)
	}
	bad := task(1)
	bad.ModelRevision = "unknown"
	if _, err := p.Work(ctx, bad); !errors.Is(err, media.ErrEffect) {
		t.Fatal(err)
	}
	w, err := media.NewWindow(media.Config{Scope: "call", Audience: "user", Epoch: 5,
		Clock: media.Clock{ID: "wall", Num: 1, Den: 1000}, Interval: media.Interval{End: 10},
		Tracks: []media.Track{{ID: "still", Source: "photo", Kind: media.Image}}, MaxBytes: 64, MaxEvents: 1, MaxUncertaintyPPM: 900_000})
	if err != nil {
		t.Fatal(err)
	}
	permit, err := w.Permit("still", "user")
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.Observe(permit, media.Measurement{Epoch: 5, Seq: 1, Interval: media.Interval{End: 10}, Ref: "frame", Bytes: 64, Value: 128,
		Image: &media.ImageInfo{Width: 8, Height: 8, Orientation: 1, ColorSpace: "gray8"}})
	if err != nil {
		t.Fatal(err)
	}
	u, err := w.Perceive(ctx, permit, media.Request{Epoch: 5, Seq: 1, Kind: media.Level, ModelRevision: Revision, Budget: 1}, p.Work)
	if err != nil || !u.Uncertain || u.Evidence[0].Results[0].Source.Ref != "frame" {
		t.Fatal(u, err)
	}
	u, err = w.Advance(permit, 5, 10)
	if err != nil || !u.Final || !u.Abstain {
		t.Fatal(u, err)
	}
}

// Inject faults only into the compiled child process. The production
// supervisor, broker, framing, cancellation and Go driver stay unchanged.
func faultingWorker(ctx context.Context, dir string) error {
	if err := compile(ctx, dir); err != nil {
		return err
	}
	path := filepath.Join(dir, "fari_media_level.erl")
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	target := []byte("Result = case valid_Event(Event) of")
	if !bytes.Contains(src, target) {
		return errors.New("missing OTP worker entry")
	}
	src = bytes.Replace(src, target, []byte("case maps:get(brightness, Event) of 0 -> timer:sleep(60000); 1 -> exit(test_fault); _ -> ok end, Result = case valid_Event(Event) of"), 1)
	if err := os.WriteFile(path, src, 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "erlc", "-Werror", "fari_media_level.erl")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("test actor: %w: %s", err, out)
	}
	return nil
}

func TestCancelAndWorkerFault(t *testing.T) {
	ctx := withOTP(t)
	p, err := start(ctx, 1, faultingWorker)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	waitForSlots := func(want int) {
		t.Helper()
		for {
			p.mu.Lock()
			n := len(p.pending)
			p.mu.Unlock()
			if n == want {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("actor slot did not settle", ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := p.Work(child, task(0)); done <- err }()
	waitForSlots(1)
	if _, err := p.Work(ctx, task(255)); err != media.ErrBackpressure {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	waitForSlots(0)
	if _, err := p.Work(ctx, task(1)); err != media.ErrEffect {
		t.Fatal(err)
	}
	if r, err := p.Work(ctx, task(255)); err != nil || r.Value != 1 {
		t.Fatal("pool failed to recover", r, err)
	}
	p.Close()
	if _, err := p.Work(ctx, task(255)); err != ErrStopped {
		t.Fatal(err)
	}
}
