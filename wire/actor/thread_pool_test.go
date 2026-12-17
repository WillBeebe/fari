package actor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMeshSharedPoolBoundsConcurrencyAndPreservesFIFO(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	m, err := NewMesh(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.AddPool("stage", 2); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnWith("caller", SpawnOptions{Pool: "stage"}, meshEcho); err != nil {
		t.Fatal(err)
	}

	var current, peak atomic.Int32
	twoActive := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	order := map[string][]string{}

	handler := func(ctx context.Context, msg Message) (Reply, error) {
		n := current.Add(1)
		for {
			prev := peak.Load()
			if n <= prev || peak.CompareAndSwap(prev, n) {
				break
			}
		}
		if n == 2 {
			once.Do(func() { close(twoActive) })
		}
		select {
		case <-twoActive:
		case <-ctx.Done():
			current.Add(-1)
			return Reply{}, ctx.Err()
		}
		mu.Lock()
		order[msg.To] = append(order[msg.To], msg.Ticket)
		mu.Unlock()
		current.Add(-1)
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 9}, nil
	}

	names := []string{"w0", "w1", "w2", "w3"}
	for _, name := range names {
		if err := m.SpawnWith(name, SpawnOptions{Pool: "stage"}, handler); err != nil {
			t.Fatal(err)
		}
	}
	var futures []*Future
	for round := range 2 {
		for _, name := range names {
			ticket := fmt.Sprintf("%s_%d", name, round)
			f, err := m.Send("caller", name, ticket, "say", []uint16{uint16(round + 1)})
			if err != nil {
				t.Fatal(err)
			}
			futures = append(futures, f)
		}
	}
	for _, f := range futures {
		if _, err := f.Await(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if peak.Load() != 2 {
		t.Fatalf("expected peak concurrency 2 on pool stage, got %d", peak.Load())
	}
	for _, name := range names {
		want := []string{name + "_0", name + "_1"}
		if !slices.Equal(order[name], want) {
			t.Fatalf("actor %s order %v, want %v", name, order[name], want)
		}
	}
}

func TestMeshMultithreadedActorRunsConcurrently(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	m, err := NewMesh(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Spawn("caller", meshEcho); err != nil {
		t.Fatal(err)
	}

	const width = 3
	var current, arrived, peak atomic.Int32
	allIn := make(chan struct{})
	handler := func(ctx context.Context, msg Message) (Reply, error) {
		n := current.Add(1)
		defer current.Add(-1)
		for {
			prev := peak.Load()
			if n <= prev || peak.CompareAndSwap(prev, n) {
				break
			}
		}
		if arrived.Add(1) == width {
			close(allIn)
		}
		select {
		case <-allIn:
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		}
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 12}, nil
	}
	if err := m.SpawnWith("echoes", SpawnOptions{Threads: width}, handler); err != nil {
		t.Fatal(err)
	}
	futures := make([]*Future, width)
	for i := range width {
		f, err := m.Send("caller", "echoes", fmt.Sprintf("t%d", i), "say", []uint16{uint16(i + 1)})
		if err != nil {
			t.Fatal(err)
		}
		futures[i] = f
	}
	for i := width - 1; i >= 0; i-- {
		got, err := futures[i].Await(ctx)
		if err != nil || !slices.Equal(got.Response.Tokens, []uint16{uint16(i + 1)}) {
			t.Fatalf("t%d: got %+v err %v", i, got, err)
		}
	}
	if peak.Load() != width {
		t.Fatalf("peak concurrency %d, want %d", peak.Load(), width)
	}
}

func TestMeshPoolValidationAndShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	m, err := NewMesh(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	for _, bad := range []struct {
		name string
		size int
	}{
		{"", 1}, {"Bad", 1}, {"ok", 0}, {"ok", -1}, {"ok", maxThreads + 1},
	} {
		if err := m.AddPool(bad.name, bad.size); err == nil {
			t.Fatalf("accepted invalid pool %+v", bad)
		}
	}
	if err := m.AddPool("small", 1); err != nil {
		t.Fatal(err)
	}
	if err := m.AddPool("small", 1); err == nil {
		t.Fatal("accepted duplicate pool")
	}
	if err := m.AddPool("too_big", maxThreads); err == nil {
		t.Fatal("exceeded total worker thread limit")
	}
	if err := m.Spawn("small", meshEcho); err == nil {
		t.Fatal("actor collided with pool name")
	}
	if err := m.Spawn("caller", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m.AddPool("caller", 1); err == nil {
		t.Fatal("pool collided with actor name")
	}
	if err := m.SpawnWith("ghost", SpawnOptions{Pool: "missing"}, meshEcho); err == nil {
		t.Fatal("accepted unknown pool")
	}
	if err := m.SpawnWith("wide", SpawnOptions{Pool: "small", Threads: 2}, meshEcho); err == nil {
		t.Fatal("accepted actor wider than pool")
	}
	if err := m.SpawnWith("neg", SpawnOptions{Threads: -1}, meshEcho); err == nil {
		t.Fatal("accepted negative thread count")
	}
	if err := m.SpawnWith("huge", SpawnOptions{Threads: maxThreads}, meshEcho); err == nil {
		t.Fatal("exceeded total thread limit with unpooled actor")
	}

	started := make(chan struct{})
	block := func(ctx context.Context, msg Message) (Reply, error) {
		if msg.Ticket == "first" {
			close(started)
		}
		<-ctx.Done()
		return Reply{}, ctx.Err()
	}
	if err := m.SpawnWith("worker_a", SpawnOptions{Pool: "small"}, block); err != nil {
		t.Fatal(err)
	}
	first, err := m.Send("caller", "worker_a", "first", "teach", []uint16{1})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	queued, err := m.Send("caller", "worker_a", "queued", "teach", []uint16{2})
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	for _, f := range []*Future{first, queued} {
		if _, err := f.Await(t.Context()); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	}
	if err := m.AddPool("closed", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("AddPool after Close: %v", err)
	}
}

func TestMeshV1ActorPoolSharesThreadPool(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	m, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	// v1 supports thread pools wider than v0's 64-thread cap (lazy worker spawn).
	if err := m.AddPool("wide", 128); err != nil {
		t.Fatalf("v1 AddPool(128): %v", err)
	}
	if err := m.AddPool("stage", 3); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnPoolWith("stage", 2, SpawnOptions{}, meshEcho); err == nil {
		t.Fatal("actor pool collided with thread pool name")
	}
	if err := m.Spawn("caller", meshEcho); err != nil {
		t.Fatal(err)
	}

	var current, peak atomic.Int32
	threeIn := make(chan struct{})
	var once sync.Once
	handler := func(ctx context.Context, msg Message) (Reply, error) {
		n := current.Add(1)
		defer current.Add(-1)
		for {
			prev := peak.Load()
			if n <= prev || peak.CompareAndSwap(prev, n) {
				break
			}
		}
		if n == 3 {
			once.Do(func() { close(threeIn) })
		}
		select {
		case <-threeIn:
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		}
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 10}, nil
	}
	if err := m.SpawnPoolWith("choir", 12, SpawnOptions{Pool: "stage"}, handler); err != nil {
		t.Fatal(err)
	}
	if err := m.AddPool("choir", 1); err == nil {
		t.Fatal("thread pool collided with actor pool name")
	}
	gf, err := m.SendGroup("caller", "choir", "round", "say", []uint16{5})
	if err != nil {
		t.Fatal(err)
	}
	out, err := gf.AwaitAll(ctx, 10*time.Second)
	if err != nil || out.Replied != 12 {
		t.Fatalf("AwaitAll: replied=%d err=%v", out.Replied, err)
	}
	if peak.Load() != 3 {
		t.Fatalf("expected peak concurrency 3 across 12 choir members, got %d", peak.Load())
	}

	// Multithreaded Fari 2 actor pool member runs concurrently and omits Previous.
	var arrived atomic.Int32
	bothIn := make(chan struct{})
	v1Handle := func(in Incoming) (Reply, error) {
		if len(in.Previous) != 0 {
			return Reply{}, errors.New("multithreaded pool member saw non-empty previous")
		}
		if arrived.Add(1) == 2 {
			close(bothIn)
		}
		select {
		case <-bothIn:
		case <-time.After(5 * time.Second):
			return Reply{}, errors.New("multithreaded pool member did not overlap")
		}
		return Reply{Kind: "echo", Tokens: in.Tokens, Line: 12}, nil
	}
	v1Prog := func(s *Script) error {
		for _, fn := range []func() error{
			func() error { return s.Control("pool", "stage", "", 2) },
			func() error { return s.Spawn("caller", "lead") },
			func() error { return s.Control("assign", "echoes", "stage", 0) },
			func() error { return s.Control("threads", "echoes", "", 2) },
			func() error { return s.SpawnPool("echoes", 2, "mirror") },
			func() error { return s.Send("caller", "echoes[0]", "t1", "say", "", []uint16{1}) },
			func() error { return s.Send("caller", "echoes[0]", "t2", "say", "", []uint16{2}) },
		} {
			if err := fn(); err != nil {
				return err
			}
		}
		for _, tc := range []struct {
			ticket string
			tok    uint16
		}{{"t1", 1}, {"t2", 2}} {
			got, err := s.Await(tc.ticket)
			if err != nil || !slices.Equal(got, []uint16{tc.tok}) {
				return fmt.Errorf("%s: got %v err %v", tc.ticket, got, err)
			}
		}
		return nil
	}
	if err := ExecuteV1(nil, io.Discard, io.Discard, meshTestDigest, "", 0, v1Prog, v1Handle); err != nil {
		t.Fatal(err)
	}

	// SendGroup rejects unspawned assign/threads configuration.
	danglingGroup := func(s *Script) error {
		if err := s.Control("pool", "stage", "", 2); err != nil {
			return err
		}
		if err := s.Control("assign", "unused", "stage", 0); err != nil {
			return err
		}
		if err := s.Spawn("caller", "lead"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 2, "mirror"); err != nil {
			return err
		}
		return s.SendGroup("caller", "choir", "g1", "say", "", []uint16{1})
	}
	if err := ExecuteV1(nil, io.Discard, io.Discard, meshTestDigest, "", 0, danglingGroup, v1Handle); err == nil || !strings.Contains(err.Error(), "spawn every actor") {
		t.Fatalf("expected dangling group send error, got %v", err)
	}
}

func TestMeshV1CloseDrainsQueuedGroupFuturesOnThreadPool(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	m, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddPool("one", 1); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("caller", meshEcho); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	var once sync.Once
	if err := m.SpawnPoolWith("choir", 4, SpawnOptions{Pool: "one"}, func(ctx context.Context, msg Message) (Reply, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return Reply{}, ctx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	gf, err := m.SendGroup("caller", "choir", "g", "say", []uint16{1})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	m.Close()
	count, out, err := gf.AwaitCount(t.Context(), []uint16{1}, time.Second)
	if err != nil || count != 0 || out.Replied != 0 {
		// GroupFuture omits canceled members when caller context is still live; ensure it returns promptly.
		t.Fatalf("AwaitCount after Close: count=%d replied=%d err=%v", count, out.Replied, err)
	}
}

func TestScriptPoolsAndMultithreadedControls(t *testing.T) {
	// Shared pool preserves per-sender previous; multithreaded actor runs concurrently with nil previous.
	var arrived atomic.Int32
	bothIn := make(chan struct{})
	handle := func(in Incoming) (Reply, error) {
		if in.Role == "mirror" {
			if len(in.Previous) != 0 {
				return Reply{}, errors.New("multithreaded handler saw non-empty previous")
			}
			if arrived.Add(1) == 2 {
				close(bothIn)
			}
			select {
			case <-bothIn:
			case <-time.After(5 * time.Second):
				return Reply{}, errors.New("multithreaded handler did not overlap")
			}
			return Reply{Kind: "echo", Tokens: in.Tokens, Line: 10}, nil
		}
		if slices.Equal(in.Tokens, in.Previous) {
			return Reply{Kind: "refer", Tokens: []uint16{9}, Line: 11}, nil
		}
		return Reply{Kind: "echo", Tokens: in.Tokens, Line: 12}, nil
	}
	program := func(s *Script) error {
		for _, fn := range []func() error{
			func() error { return s.Control("pool", "stage", "", 2) },
			func() error { return s.Control("assign", "caller", "stage", 0) },
			func() error { return s.Spawn("caller", "lead") },
			func() error { return s.Control("assign", "worker_a", "stage", 0) },
			func() error { return s.Spawn("worker_a", "singer") },
			func() error { return s.Control("assign", "echoes", "stage", 0) },
			func() error { return s.Control("threads", "echoes", "", 2) },
			func() error { return s.Spawn("echoes", "mirror") },
			func() error { return s.Send("caller", "worker_a", "s1", "say", "", []uint16{1}) },
			func() error { return s.Send("caller", "worker_a", "s2", "say", "", []uint16{1}) },
			func() error { return s.Send("caller", "echoes", "m1", "say", "", []uint16{2}) },
			func() error { return s.Send("caller", "echoes", "m2", "say", "", []uint16{3}) },
		} {
			if err := fn(); err != nil {
				return err
			}
		}
		for _, want := range []struct {
			ticket string
			tok    uint16
		}{{"m2", 3}, {"m1", 2}, {"s1", 1}, {"s2", 9}} {
			got, err := s.Await(want.ticket)
			if err != nil || !slices.Equal(got, []uint16{want.tok}) {
				return fmt.Errorf("%s: got %v err %v", want.ticket, got, err)
			}
		}
		return nil
	}
	var out bytes.Buffer
	if err := Execute([]string{"-json"}, &out, io.Discard, meshTestDigest, "", 0, program, handle); err != nil {
		t.Fatal(err)
	}
	results, err := DecodeResults(out.Bytes())
	if err != nil || len(results) != 4 {
		t.Fatalf("results=%d err=%v", len(results), err)
	}

	// Durable mailbox works with pooled serial actors, rejects multithreaded actors.
	dir := filepath.Join(t.TempDir(), "box")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	durablePool := func(s *Script) error {
		if err := s.Control("pool", "stage", "", 1); err != nil {
			return err
		}
		if err := s.Control("supervisor", "house", "", 1); err != nil {
			return err
		}
		if err := s.Control("assign", "caller", "stage", 0); err != nil {
			return err
		}
		if err := s.Spawn("caller", "singer"); err != nil {
			return err
		}
		if err := s.Control("assign", "worker_a", "stage", 0); err != nil {
			return err
		}
		if err := s.Control("watch", "worker_a", "house", 0); err != nil {
			return err
		}
		if err := s.Spawn("worker_a", "singer"); err != nil {
			return err
		}
		if err := s.Send("caller", "worker_a", "t1", "say", "", []uint16{4}); err != nil {
			return err
		}
		_, err := s.Await("t1")
		return err
	}
	if err := Execute([]string{"-mailbox", dir}, io.Discard, io.Discard, meshTestDigest, "", 0, durablePool, handle); err != nil {
		t.Fatalf("durable pooled actor failed: %v", err)
	}
	durableThreaded := func(s *Script) error {
		if err := s.Spawn("caller", "singer"); err != nil {
			return err
		}
		if err := s.Control("threads", "echoes", "", 2); err != nil {
			return err
		}
		return s.Spawn("echoes", "mirror")
	}
	threadedDir := filepath.Join(t.TempDir(), "threaded")
	if err := os.Mkdir(threadedDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := Execute([]string{"-mailbox", threadedDir}, io.Discard, io.Discard, meshTestDigest, "", 0, durableThreaded, handle); err == nil || !strings.Contains(err.Error(), "do not support -mailbox") {
		t.Fatalf("expected durable rejection, got %v", err)
	}
	// Dangling assign without Spawn fails before Send.
	dangling := func(s *Script) error {
		if err := s.Control("pool", "stage", "", 1); err != nil {
			return err
		}
		if err := s.Control("assign", "unused", "stage", 0); err != nil {
			return err
		}
		if err := s.Spawn("caller", "singer"); err != nil {
			return err
		}
		if err := s.Spawn("worker_a", "singer"); err != nil {
			return err
		}
		return s.Send("caller", "worker_a", "t1", "say", "", []uint16{1})
	}
	if err := Execute(nil, io.Discard, io.Discard, meshTestDigest, "", 0, dangling, handle); err == nil || !strings.Contains(err.Error(), "spawn every actor") {
		t.Fatalf("expected dangling control error, got %v", err)
	}
}
