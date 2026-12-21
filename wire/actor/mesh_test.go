package actor

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/link"
)

var meshTestDigest = strings.Repeat("ac", 32)

func meshEcho(_ context.Context, msg Message) (Reply, error) {
	return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 8}, nil
}

func testMesh(t *testing.T, handler Handler) *Mesh {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	m, err := NewMesh(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if err := m.Spawn("ada", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("luna", handler); err != nil {
		t.Fatal(err)
	}
	return m
}

func meshSubmit(t *testing.T, m *Mesh, to, ticket string, tokens ...uint16) *Future {
	t.Helper()
	f, err := m.Send("ada", to, ticket, "teach", tokens)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestMeshSerialAndIndependent(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var order []string
	m := testMesh(t, func(ctx context.Context, msg Message) (Reply, error) {
		order = append(order, msg.Ticket)
		if msg.From != "ada" || msg.To != "luna" || msg.Receipt.Kind != "teach" || msg.Receipt.Seq != 1 || len(msg.Receipt.ID) != 64 {
			return Reply{}, errors.New("missing verified request")
		}
		if msg.Ticket == "first" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return Reply{}, ctx.Err()
			}
		}
		// Mutating local state must not change the original receipt.
		msg.Receipt.Tokens[0]++
		return Reply{Kind: "refer", Tokens: msg.Receipt.Tokens, Line: 17}, nil
	})
	if err := m.Spawn("neo", meshEcho); err != nil {
		t.Fatal(err)
	}
	first := meshSubmit(t, m, "luna", "first", 1)
	select {
	case <-started:
	case <-m.ctx.Done():
		t.Fatal(m.ctx.Err())
	}
	payload := []uint16{2, 3}
	second := meshSubmit(t, m, "luna", "second", payload...)
	payload[0] = 15
	// Neo must complete before Luna can even finish her first request.
	independent, err := m.Send("luna", "neo", "parallel", "say", []uint16{7})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := independent.Await(m.ctx); err != nil || got.Response.Kind != "echo" || !slices.Equal(got.Response.Tokens, []uint16{7}) {
		t.Fatal(got, err)
	}
	close(release)

	duplicate := *second
	got, err := second.Await(m.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := duplicate.Await(m.ctx); err == nil {
		t.Fatal("copy reused a consumed future")
	}
	if !slices.Equal(order, []string{"first", "second"}) {
		t.Fatal("non-FIFO delivery", order)
	}
	r, s := got.Request, got.Response
	if got.From != "ada" || got.To != "luna" || got.Ticket != "second" || got.ReplyLine != 17 ||
		r.From != "a" || r.Seq != 1 || r.ReplyTo != "" || r.Kind != "teach" || !slices.Equal(r.Tokens, []uint16{2, 3}) ||
		s.From != "b" || s.Seq != 2 || s.ReplyTo != r.ID || s.Kind != "refer" || !slices.Equal(s.Tokens, []uint16{3, 3}) ||
		len(s.ID) != 64 || len(r.Root) != 64 || len(s.Root) != 64 || r.Root == s.Root || r.ID == s.ID {
		t.Fatalf("bad verified exchange %+v", got)
	}
	if got, err := first.Await(m.ctx); err != nil || got.Ticket != "first" || got.Request.ID == r.ID {
		t.Fatal(got, err)
	}
}

func TestMeshFailureIsolation(t *testing.T) {
	refused := errors.New("declined")
	m := testMesh(t, func(_ context.Context, msg Message) (Reply, error) {
		switch msg.Ticket {
		case "refuse":
			return Reply{}, refused
		case "panic":
			panic("failed handler")
		case "kind":
			return Reply{Kind: "say", Line: 2}, nil
		case "length":
			return Reply{Kind: "refer", Line: 2, Tokens: make([]uint16, 257)}, nil
		case "glyph":
			return Reply{Kind: "echo", Line: 2, Tokens: []uint16{16}}, nil
		case "line":
			return Reply{Kind: "which"}, nil
		}
		return Reply{Kind: "which", Line: 3}, nil
	})
	for _, ticket := range []string{"refuse", "panic", "kind", "length", "glyph", "line"} {
		f := meshSubmit(t, m, "luna", ticket, 1)
		got, err := f.Await(m.ctx)
		if err == nil || ticket == "refuse" && !errors.Is(err, refused) || got.Response.ID != "" || got.Request.ID != "" {
			t.Fatal(ticket, got, err)
		}
	}
	f := meshSubmit(t, m, "luna", "valid", 15)
	got, err := f.Await(m.ctx)
	if err != nil || got.Response.Kind != "which" || got.Response.Tokens == nil || len(got.Response.Tokens) != 0 {
		t.Fatal(got, err)
	}
}

func TestMeshTimeoutWithdrawsWork(t *testing.T) {
	started := make(chan struct{})
	m := testMesh(t, func(ctx context.Context, msg Message) (Reply, error) {
		switch msg.Ticket {
		case "slow":
			close(started)
			<-ctx.Done()
			return Reply{}, ctx.Err()
		case "withdrawn":
			t.Error("canceled queued request reached its handler")
		}
		return meshEcho(ctx, msg)
	})
	slow := meshSubmit(t, m, "luna", "slow", 0)
	select {
	case <-started:
	case <-m.ctx.Done():
		t.Fatal(m.ctx.Err())
	}
	queued := meshSubmit(t, m, "luna", "withdrawn", 1)
	canceled, stop := context.WithCancel(m.ctx)
	stop()
	if _, err := queued.Await(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	timeout, cancel := context.WithTimeout(m.ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := slow.Await(timeout); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := slow.Await(m.ctx); err == nil {
		t.Fatal("timeout did not consume future")
	}
	if _, err := meshSubmit(t, m, "luna", "next", 1).Await(m.ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMeshRejectsInvalidWork(t *testing.T) {
	for _, digest := range []string{"", strings.Repeat("z", 64)} {
		if _, err := NewMesh(t.Context(), digest); err == nil {
			t.Fatal("invalid digest")
		}
	}
	m := testMesh(t, meshEcho)
	for _, bad := range []string{"ada", "Ada", "a-b", "_one", "", strings.Repeat("a", 65)} {
		if err := m.Spawn(bad, meshEcho); err == nil {
			t.Fatal("invalid spawn", bad)
		}
	}
	if err := m.Spawn("no_handler", nil); err == nil {
		t.Fatal("nil handler")
	}
	for _, tc := range []struct {
		from, to, ticket, kind string
		tokens                 []uint16
	}{
		{"ada", "ada", "valid", "say", []uint16{1}},
		{"ada", "missing", "valid", "say", []uint16{1}},
		{"missing", "ada", "valid", "say", []uint16{1}},
		{"ada", "luna", "!", "say", []uint16{1}},
		{"ada", "luna", "valid", "echo", []uint16{1}},
		{"ada", "luna", "valid", "say", nil},
		{"ada", "luna", "valid", "say", make([]uint16, 257)},
		{"ada", "luna", "valid", "say", []uint16{16}},
	} {
		if _, err := m.Send(tc.from, tc.to, tc.ticket, tc.kind, tc.tokens); err == nil {
			t.Fatal("accepted", tc)
		}
	}
	valid := meshSubmit(t, m, "luna", "valid", make([]uint16, 256)...)
	if _, err := valid.Await(m.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send("luna", "ada", "valid", "say", []uint16{0}); err == nil {
		t.Fatal("reused a global ticket")
	}
}

func TestMeshBoundsAndShutdown(t *testing.T) {
	started := make(chan struct{})
	block := func(ctx context.Context, msg Message) (Reply, error) {
		if msg.Ticket == "running" {
			close(started)
		}
		<-ctx.Done()
		return Reply{}, ctx.Err()
	}
	m := testMesh(t, block)
	for i := range 62 {
		if err := m.Spawn(fmt.Sprintf("worker%d", i), block); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Spawn("extra", block); err == nil {
		t.Fatal("spawned 65 actors")
	}
	futures := []*Future{meshSubmit(t, m, "luna", "running", 0)}
	select {
	case <-started:
	case <-m.ctx.Done():
		t.Fatal(m.ctx.Err())
	}
	for i := range 32 {
		futures = append(futures, meshSubmit(t, m, "luna", fmt.Sprintf("waiting%d", i), 0))
	}
	if _, err := m.Send("ada", "luna", "retry", "say", []uint16{1}); err == nil {
		t.Fatal("overfilled mailbox")
	}
	futures = append(futures, meshSubmit(t, m, "worker0", "retry", 0))
	for i := len(futures); i < 256; i++ {
		futures = append(futures, meshSubmit(t, m, fmt.Sprintf("worker%d", i/32), fmt.Sprintf("other%d", i), 0))
	}
	if _, err := m.Send("ada", "worker15", "overflow", "say", []uint16{1}); err == nil {
		t.Fatal("accepted 257 submissions")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(m.Close)
	}
	wg.Wait()
	for i, f := range futures {
		select {
		case <-f.req.ready:
		default:
			t.Fatal("abandoned future", i)
		}
		if _, err := f.Await(t.Context()); !errors.Is(err, context.Canceled) {
			t.Fatal(i, err)
		}
	}
	if _, err := m.Send("ada", "luna", "closed", "say", []uint16{1}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Spawn("closed", meshEcho); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestMeshPairCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := link.WithPairContext(ctx, meshTestDigest, func(pair *link.Pair) error {
		req, err := pair.Send("a", "say", []uint16{1}, "")
		if err != nil {
			return err
		}
		cancel()
		if _, err := pair.Send("b", "which", nil, req.ID); !errors.Is(err, context.Canceled) {
			t.Fatal("reply after cancellation", err)
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	err = link.WithPairContext(ctx, meshTestDigest, func(*link.Pair) error {
		t.Fatal("opened canceled pair")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestGroupAwaitBoundedGoroutines(t *testing.T) {
	for _, members := range []int{32, 64} {
		t.Run(fmt.Sprint(members), func(t *testing.T) {
			checkGroupWaiters(t, members, false)
		})
	}
	t.Run("cancel", func(t *testing.T) { checkGroupWaiters(t, 64, true) })
}

func checkGroupWaiters(t *testing.T, members int, cancelWait bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	m, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Spawn("lead", meshEcho); err != nil {
		t.Fatal(err)
	}
	const width = 4
	if err := m.AddPool("workers", width); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, members)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	if err := m.SpawnPoolWith("choir", members, SpawnOptions{Pool: "workers", Threads: width}, func(ctx context.Context, msg Message) (Reply, error) {
		ready <- struct{}{}
		<-gate
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 1}, nil
	}); err != nil {
		t.Fatal(err)
	}
	gf, err := m.SendGroup("lead", "choir", "round", "say", []uint16{1})
	if err != nil {
		t.Fatal(err)
	}
	// The scheduler starts workers and their transports lazily. Measure
	// only the wait once all lanes that can be running are at the gate.
	for range width {
		select {
		case <-ready:
		case i := <-gf.done:
			t.Fatalf("member %d finished before the barrier: %v", i, gf.futures[i].req.err)
		case <-ctx.Done():
			t.Fatal("workers never reached barrier", ctx.Err())
		}
	}
	before := runtime.NumGoroutine()
	wait, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := gf.AwaitAll(wait, 5*time.Second)
		done <- err
	}()
	time.Sleep(10 * time.Millisecond)
	during := runtime.NumGoroutine()
	if delta := during - before; delta > 16 {
		t.Fatalf("AwaitAll spawned %d goroutines for %d members (want bounded <= 16)", delta, members)
	}
	if !cancelWait {
		release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return
	}
	// Leave every lane occupied until the waiter has returned. Each active
	// or queued member must then be able to publish exactly once.
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait: %v", err)
	}
	release()
	seen := make([]bool, members)
	for range members {
		select {
		case i := <-gf.done:
			if seen[i] || !gf.futures[i].req.taken.Load() {
				t.Fatalf("duplicate or unconsumed member %d", i)
			}
			seen[i] = true
		case <-ctx.Done():
			t.Fatal("members did not drain after cancellation")
		}
	}
}

func BenchmarkGroupAwait(b *testing.B) {
	for _, tc := range []struct {
		name string
		any  bool
	}{
		{"AwaitAll_32", false},
		{"AwaitAny_32", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			ctx := b.Context()
			m, err := NewMeshV1(ctx, meshTestDigest)
			if err != nil {
				b.Fatal(err)
			}
			defer m.Close()
			if err := m.Spawn("lead", meshEcho); err != nil {
				b.Fatal(err)
			}
			if err := m.AddPool("tp", 8); err != nil {
				b.Fatal(err)
			}
			if err := m.SpawnPoolWith("choir", 32, SpawnOptions{Pool: "tp", Threads: 8}, meshEcho); err != nil {
				b.Fatal(err)
			}
			tokens := []uint16{1, 2, 3, 4}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ticket := fmt.Sprintf("r%d", i)
				gf, err := m.SendGroup("lead", "choir", ticket, "say", tokens)
				if err != nil {
					b.Fatal(err)
				}
				if tc.any {
					if _, err := gf.AwaitAny(ctx, 5*time.Second); err != nil {
						b.Fatal(err)
					}
				} else {
					if _, err := gf.AwaitAll(ctx, 5*time.Second); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
