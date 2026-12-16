package supervise

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func add(t *testing.T, tree *Tree, name, parent string, limit int) {
	t.Helper()
	if err := tree.Add(name, parent, limit); err != nil {
		t.Fatalf("add %q: %v", name, err)
	}
}

func TestOneForOneEscalation(t *testing.T) {
	tree := New()
	add(t, tree, "root", "", 1)
	add(t, tree, "singers", "root", 1)
	add(t, tree, "luna", "singers", 1)
	add(t, tree, "ada", "singers", 0)
	calls := 0
	cause := errors.New("private failure")
	err := tree.Run(t.Context(), "luna", func() error {
		calls++
		switch calls {
		case 1:
			panic("private panic")
		case 2:
			return fmt.Errorf("resume: %w", Retry(cause))
		}
		return nil
	})
	want := []Event{
		{Name: "luna", Supervisor: "luna", Used: 1, Limit: 1},
		{Name: "luna", Supervisor: "singers", Used: 1, Limit: 1},
	}
	if err != nil || calls != 3 || !slices.Equal(tree.Events(), want) {
		t.Fatal(err, calls, tree.Events())
	}
	// A consumer may edit its snapshot without changing the live trace.
	tree.Events()[0].Supervisor = "mutated"

	calls = 0
	err = tree.Run(t.Context(), "ada", func() error { calls++; return Retry(cause) })
	want = append(want, Event{Name: "ada", Supervisor: "root", Used: 1, Limit: 1})
	if calls != 2 || !errors.Is(err, ErrExhausted) || !errors.Is(err, cause) || !slices.Equal(tree.Events(), want) {
		t.Fatal(err, calls, tree.Events())
	}
	// Success and a fresh job never replenish spent budgets.
	calls = 0
	err = tree.Run(t.Context(), "luna", func() error { calls++; panic("private panic") })
	if calls != 1 || !errors.Is(err, ErrExhausted) || !errors.Is(err, ErrPanic) || strings.Contains(err.Error(), "private") || !slices.Equal(tree.Events(), want) {
		t.Fatal(err, calls, tree.Events())
	}
}

func TestUnmarkedErrorsAreTerminal(t *testing.T) {
	tree := New()
	add(t, tree, "luna", "", 3)
	transport := errors.New("unknown delivery status")
	for _, fail := range []error{transport, fmt.Errorf("send: %w", transport), errors.Join(transport, Retry(errors.New("other"))), Retry(nil)} {
		calls := 0
		got := tree.Run(t.Context(), "luna", func() error { calls++; return fail })
		if calls != 1 || got != fail || len(tree.Events()) != 0 {
			t.Fatal(calls, got, tree.Events())
		}
	}
}

func TestConcurrentSiblingsShareBudgetWithoutInterruptingEachOther(t *testing.T) {
	tree := New()
	add(t, tree, "root", "", 7)
	add(t, tree, "singers", "root", 1)
	add(t, tree, "ongoing", "singers", 0)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		ended <- tree.Run(ctx, "ongoing", func() error {
			close(started)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
				return nil
			}
		})
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := tree.Run(ctx, "ongoing", func() error { return nil }); !errors.Is(err, ErrRunning) {
		t.Fatal(err)
	}
	const count = 32
	results := make(chan error, count)
	gate := make(chan struct{})
	for i := range count {
		name := fmt.Sprintf("voice%d", i)
		add(t, tree, name, "singers", 0)
		go func() {
			<-gate
			first := true
			results <- tree.Run(ctx, name, func() error {
				// Reading the trace from a worker must not deadlock.
				_ = tree.Events()
				if first {
					first = false
					return Retry(errors.New("restart"))
				}
				return nil
			})
		}()
	}
	close(gate)
	successes := 0
	for range count {
		select {
		case err := <-results:
			if err == nil {
				successes++
			} else if !errors.Is(err, ErrExhausted) {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	events := tree.Events()
	if successes != 8 || len(events) != 8 || events[0].Supervisor != "singers" {
		t.Fatal(successes, events)
	}
	seen := map[string]bool{}
	for i, e := range events {
		if seen[e.Name] || e.Name == "ongoing" || i > 0 && (e.Supervisor != "root" || e.Used != i || e.Limit != 7) {
			t.Fatal(events)
		}
		seen[e.Name] = true
	}
	select {
	case err := <-ended:
		t.Fatalf("sibling stopped early: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestCancellationWaitsForShutdown(t *testing.T) {
	tree := New()
	add(t, tree, "luna", "", 1)
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{})
	cleaned := make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		ended <- tree.Run(ctx, "luna", func() error {
			close(started)
			<-ctx.Done()
			defer close(cleaned)
			return Retry(errors.New("do not rerun"))
		})
	}()
	<-started
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-cleaned:
	default:
		t.Fatal("activation still owns worker state")
	}
	if err := tree.Run(ctx, "luna", func() error { t.Error("started canceled job"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := tree.Run(t.Context(), "luna", func() error { return nil }); err != nil || len(tree.Events()) != 0 {
		t.Fatal(err, tree.Events())
	}
}

func TestGoexitCannotExitSupervisor(t *testing.T) {
	tree := New()
	add(t, tree, "luna", "", 1)
	err := tree.Run(t.Context(), "luna", func() error { runtime.Goexit(); return nil })
	if !errors.Is(err, errExited) || len(tree.Events()) != 0 {
		t.Fatal(err, tree.Events())
	}
}

func TestRegistration(t *testing.T) {
	var tree Tree
	add(t, &tree, "root", "", 0)
	for _, tc := range []struct {
		name, parent string
		limit        int
	}{
		{"", "", 0}, {"bad name", "", 1}, {"root", "", 42}, {"child", "missing", 1}, {"loop", "loop", 0}, {"child", "root", -1},
	} {
		if err := tree.Add(tc.name, tc.parent, tc.limit); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	if err := tree.Run(t.Context(), "missing", func() error { return nil }); err == nil {
		t.Fatal("unknown worker")
	}
	if err := tree.Run(t.Context(), "root", nil); err == nil {
		t.Fatal("missing activation")
	}
	add(t, &tree, "child", "root", 0)
	err := tree.Run(t.Context(), "child", func() error { return Retry(errors.New("fault")) })
	if !errors.Is(err, ErrExhausted) || len(tree.Events()) != 0 {
		t.Fatal(err)
	}
}
