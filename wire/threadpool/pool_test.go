package threadpool_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fari "github.com/WillBeebe/fari/wire/threadpool"
)

func TestPoolConcurrentAndKeyedFIFO(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool, err := fari.NewPool(ctx, 3, 64)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if pool.Workers() != 3 {
		t.Fatalf("Workers() = %d, want 3", pool.Workers())
	}

	// Unkeyed tasks saturate all 3 workers without exceeding 3.
	var active, arrived, peak atomic.Int32
	barrier := make(chan struct{})
	var futures []*fari.Future
	for range 3 {
		f, err := pool.Submit(func(ctx context.Context) error {
			n := active.Add(1)
			defer active.Add(-1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			if arrived.Add(1) == 3 {
				close(barrier)
			}
			select {
			case <-barrier:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		futures = append(futures, f)
	}
	for _, f := range futures {
		if err := f.Await(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if peak.Load() != 3 {
		t.Fatalf("peak = %d, want 3", peak.Load())
	}

	// Keyed lanes stay strictly FIFO while distinct keys run concurrently.
	var mu sync.Mutex
	seen := map[string][]int{}
	var keyed []*fari.Future
	both := make(chan struct{})
	var firstKeys atomic.Int32
	for _, key := range []string{"call-a", "call-b"} {
		for seq := range 4 {
			k, n := key, seq
			f, err := pool.SubmitKey(k, func(ctx context.Context) error {
				if n == 0 {
					if firstKeys.Add(1) == 2 {
						close(both)
					}
					select {
					case <-both:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				mu.Lock()
				seen[k] = append(seen[k], n)
				mu.Unlock()
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			keyed = append(keyed, f)
		}
	}
	for _, f := range keyed {
		if err := f.Await(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"call-a", "call-b"} {
		if !slices.Equal(seen[key], []int{0, 1, 2, 3}) {
			t.Fatalf("lane %s ran out of order: %v", key, seen[key])
		}
	}
}

func TestPoolBoundsPanicsAndClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := fari.NewPool(ctx, 0, 1); err == nil {
		t.Fatal("accepted 0 workers")
	}
	if _, err := fari.NewPool(ctx, fari.MaxPoolWorkers+1, 1); err == nil {
		t.Fatal("accepted too many workers")
	}
	if _, err := fari.NewPool(ctx, 1, 0); err == nil {
		t.Fatal("accepted 0 queue")
	}
	if _, err := fari.NewPool(ctx, 1, fari.MaxPoolQueue+1); err == nil {
		t.Fatal("accepted oversized queue")
	}

	pool, err := fari.NewPool(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Submit(nil); err == nil {
		t.Fatal("accepted nil task")
	}
	started, release := make(chan struct{}), make(chan struct{})
	running, err := pool.Submit(func(ctx context.Context) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	q1, err := pool.Submit(func(context.Context) error { panic("secret payload") })
	if err != nil {
		t.Fatal(err)
	}
	var ranWithdrawn atomic.Bool
	q2, err := pool.Submit(func(context.Context) error {
		ranWithdrawn.Store(true)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Submit(func(context.Context) error { return nil }); !errors.Is(err, fari.ErrPoolFull) {
		t.Fatalf("expected ErrPoolFull, got %v", err)
	}

	canceled, stop := context.WithCancel(ctx)
	stop()
	if err := q2.Await(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	dup := *q1
	close(release)
	if err := running.Await(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q1.Await(ctx); !errors.Is(err, fari.ErrTaskPanicked) {
		t.Fatalf("expected ErrTaskPanicked, got %v", err)
	}
	if err := dup.Await(ctx); err == nil {
		t.Fatal("value copy reused consumed future")
	}
	// Worker stays alive after panic, and withdrawn task never executed.
	probe, err := pool.Submit(func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := probe.Await(ctx); err != nil {
		t.Fatal(err)
	}
	if ranWithdrawn.Load() {
		t.Fatal("withdrawn task executed")
	}

	// Block worker, queue a task, close concurrently, and verify drain.
	started2 := make(chan struct{})
	f1, err := pool.Submit(func(ctx context.Context) error {
		close(started2)
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started2
	f2, err := pool.Submit(func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(pool.Close)
	}
	wg.Wait()
	for _, f := range []*fari.Future{f1, f2} {
		if err := f.Await(t.Context()); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after Close, got %v", err)
		}
	}
	if _, err := pool.Submit(func(context.Context) error { return nil }); !errors.Is(err, fari.ErrPoolClosed) {
		t.Fatalf("expected ErrPoolClosed, got %v", err)
	}
}

func TestPoolWideWakeup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pool, err := fari.NewPool(ctx, 4, 32)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var arrived atomic.Int32
	allReady := make(chan struct{})
	futs := make([]*fari.Future, 4)
	for i := range 4 {
		futs[i], err = pool.Submit(func(ctx context.Context) error {
			if arrived.Add(1) == 4 {
				close(allReady)
			}
			select {
			case <-allReady:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range futs {
		if err := f.Await(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func BenchmarkThreadPoolSubmit(b *testing.B) {
	pool, err := fari.NewPool(b.Context(), 4, 256)
	if err != nil {
		b.Fatal(err)
	}
	defer pool.Close()
	fn := func(context.Context) error { return nil }
	b.ReportAllocs()
	for b.Loop() {
		f, err := pool.Submit(fn)
		if err != nil {
			b.Fatal(err)
		}
		if err := f.Await(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}
