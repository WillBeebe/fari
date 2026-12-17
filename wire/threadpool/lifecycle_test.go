package threadpool_test

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WillBeebe/fari/wire/threadpool"
)

func TestGoexitReplacesWorkerAndReleasesLane(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
	}{
		{"same and other lanes", []string{"a", "b"}},
		{"other lane only", []string{"b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The only worker exits after the next jobs have been queued.
				// Progress must not depend on another submission to start a worker.
				p, err := threadpool.NewPool(t.Context(), 1, 2)
				if err != nil {
					t.Fatal(err)
				}
				defer p.Close()
				started, release := make(chan struct{}), make(chan struct{})
				head, err := p.SubmitKey("a", func(context.Context) error {
					close(started)
					<-release
					runtime.Goexit()
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				<-started
				var tails []*threadpool.Future
				ran := make([]bool, len(tc.keys))
				for i, key := range tc.keys {
					f, err := p.SubmitKey(key, func(context.Context) error {
						ran[i] = true
						return nil
					})
					if err != nil {
						close(release)
						t.Fatal(err)
					}
					tails = append(tails, f)
				}
				close(release)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if err := head.Await(ctx); !errors.Is(err, threadpool.ErrTaskPanicked) {
					t.Errorf("Goexit result = %v, want ErrTaskPanicked", err)
				}
				for i, f := range tails {
					if err := f.Await(ctx); err != nil || !ran[i] {
						t.Errorf("queued job on lane %q after Goexit: %v", tc.keys[i], err)
					}
				}
			})
		})
	}
}

func TestTimedOutWorkerRetainsLaneUntilItReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := threadpool.NewPool(t.Context(), 2, 4)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		started, release := make(chan struct{}), make(chan struct{})
		head, err := p.SubmitKey("a", func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			<-release // cleanup is still part of the serialized callback
			return ctx.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		<-started
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := head.Await(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("timed out await = %v", err)
		}
		ran := false
		tail, err := p.SubmitKey("a", func(context.Context) error {
			ran = true
			return nil
		})
		if err != nil {
			close(release)
			t.Fatal(err)
		}
		other, err := p.SubmitKey("b", func(context.Context) error { return nil })
		if err != nil {
			close(release)
			t.Fatal(err)
		}
		if err := other.Await(t.Context()); err != nil {
			t.Error(err)
		}
		synctest.Wait()
		if ran {
			t.Error("next job entered the lane during cleanup")
		}
		close(release)
		if err := tail.Await(t.Context()); err != nil || !ran {
			t.Fatalf("next job after cleanup: ran=%v err=%v", ran, err)
		}
	})
}

func TestParentCancellationDrainsKeyedAndSharedJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p, err := threadpool.NewPool(ctx, 1, 3)
		if err != nil {
			t.Fatal(err)
		}
		started, stopping, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		head, err := p.SubmitKey("a", func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			close(stopping)
			<-release
			return ctx.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		<-started
		var queue []*threadpool.Future
		for _, key := range []string{"a", "b", ""} {
			f, err := p.SubmitKey(key, func(context.Context) error {
				t.Error("drained callback executed")
				return nil
			})
			if err != nil {
				close(release)
				t.Fatal(err)
			}
			queue = append(queue, f)
		}
		cancel()
		<-stopping
		if _, err := p.Submit(func(context.Context) error { return nil }); !errors.Is(err, threadpool.ErrPoolClosed) {
			t.Errorf("admission after cancellation: %v", err)
		}
		for _, f := range queue {
			if err := f.Await(t.Context()); !errors.Is(err, context.Canceled) {
				t.Errorf("drained future = %v", err)
			}
		}
		joined := false
		go func() {
			p.Close()
			joined = true
		}()
		synctest.Wait()
		if joined {
			t.Error("Close returned before the active callback")
		}
		close(release)
		synctest.Wait()
		if err := head.Await(t.Context()); !joined || !errors.Is(err, context.Canceled) {
			t.Fatalf("joined=%v active future=%v", joined, err)
		}
	})
}
