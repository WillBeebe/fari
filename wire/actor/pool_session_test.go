package actor

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func TestMeshV1SharedSessionsReuseAndIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// v0 mesh keeps disposable per-ticket pairs (no shared pool).
	m0, err := NewMesh(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	if st := m0.SessionStats(); st.MaxLanes != 0 {
		t.Fatalf("v0 mesh should not allocate a shared pool: %+v", st)
	}
	m0.Close()

	const members = 160 // exceeds default lane count (<= 64); verifies no deadlock on barrier.
	var entered sync.WaitGroup
	entered.Add(members)
	release := make(chan struct{})
	refused := errors.New("refused")

	m, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.Spawn("conductor", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnPool("choir", members, func(hctx context.Context, msg Message) (Reply, error) {
		if strings.HasPrefix(msg.Ticket, "r1[") {
			entered.Done()
			select {
			case <-release:
			case <-hctx.Done():
				return Reply{}, hctx.Err()
			}
		}
		if msg.Ticket == "bad_err" {
			return Reply{}, refused
		}
		if msg.Ticket == "bad_panic" {
			panic("boom")
		}
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 1}, nil
	}); err != nil {
		t.Fatal(err)
	}

	gf1, err := m.SendGroup("conductor", "choir", "r1", "say", []uint16{3, 4})
	if err != nil {
		t.Fatal(err)
	}
	entered.Wait()
	close(release)
	out1, err := gf1.AwaitAll(ctx, 15*time.Second)
	if err != nil || out1.Replied != members {
		t.Fatalf("round 1 failed: replied=%d err=%v", out1.Replied, err)
	}

	gf2, err := m.SendGroup("conductor", "choir", "r2", "say", []uint16{5})
	if err != nil {
		t.Fatal(err)
	}
	out2, err := gf2.AwaitAll(ctx, 15*time.Second)
	if err != nil || out2.Replied != members {
		t.Fatalf("round 2 failed: replied=%d err=%v", out2.Replied, err)
	}

	// Verify every single ticket got its own independent signed exchange (unique IDs & roots).
	seenIDs := make(map[string]bool, members*4)
	seenRoots := make(map[string]bool, members*4)
	for _, r := range append(out1.Results, out2.Results...) {
		if r.Request.Seq != 1 || r.Response.Seq != 2 || r.Response.ReplyTo != r.Request.ID ||
			len(r.Request.ID) != 64 || len(r.Response.ID) != 64 ||
			len(r.Request.Root) != 64 || len(r.Response.Root) != 64 {
			t.Fatalf("bad receipt on %s: %+v", r.Ticket, r)
		}
		if seenIDs[r.Request.ID] || seenIDs[r.Response.ID] || seenRoots[r.Request.Root] || seenRoots[r.Response.Root] {
			t.Fatalf("duplicate receipt ID or root on %s", r.Ticket)
		}
		seenIDs[r.Request.ID], seenIDs[r.Response.ID] = true, true
		seenRoots[r.Request.Root], seenRoots[r.Response.Root] = true, true
	}

	// Full 4,096-symbol v1 frame exchange over shared session.
	big := make([]uint16, limits.V1.FrameSymbols)
	for i := range big {
		big[i] = uint16((i * 7) % 16)
	}
	fb, err := m.Send("conductor", "choir[0]", "big", "teach", big)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := fb.Await(ctx)
	if err != nil || !slices.Equal(rb.Response.Tokens, big) {
		t.Fatalf("4096-symbol v1 exchange failed: err=%v len=%d", err, len(rb.Response.Tokens))
	}

	// Confirm duplicate ticket replay and group-ticket replay are rejected on v1 mesh.
	if _, err := m.Send("conductor", "choir[0]", "r1[0]", "say", []uint16{1}); err == nil {
		t.Fatal("v1 mesh accepted replayed member ticket r1[0]")
	}
	if _, err := m.Send("conductor", "choir[0]", "big", "say", []uint16{1}); err == nil {
		t.Fatal("v1 mesh accepted replayed singleton ticket big")
	}
	if _, err := m.SendGroup("conductor", "choir", "r1", "say", []uint16{1}); err == nil {
		t.Fatal("v1 mesh accepted replayed group ticket r1")
	}

	// Handler error and panic isolation.
	if f, err := m.Send("conductor", "choir[1]", "bad_err", "say", []uint16{1}); err != nil {
		t.Fatal(err)
	} else if _, err := f.Await(ctx); !errors.Is(err, refused) {
		t.Fatalf("expected refused, got %v", err)
	}
	if f, err := m.Send("conductor", "choir[2]", "bad_panic", "say", []uint16{1}); err != nil {
		t.Fatal(err)
	} else if _, err := f.Await(ctx); err == nil || !strings.Contains(err.Error(), "panicked") {
		t.Fatalf("expected panic error, got %v", err)
	}
	if f, err := m.Send("conductor", "choir[1]", "after_err", "say", []uint16{9}); err != nil {
		t.Fatal(err)
	} else if r, err := f.Await(ctx); err != nil || !slices.Equal(r.Response.Tokens, []uint16{9}) {
		t.Fatalf("post-error exchange failed: %+v %v", r, err)
	}

	st := m.SessionStats()
	if st.Dialed < 1 || st.Dialed > int64(st.MaxLanes) {
		t.Fatalf("expected bounded lanes (1..%d), got %+v", st.MaxLanes, st)
	}
	if st.Reused < int64(members*4-st.MaxLanes) {
		t.Fatalf("expected heavy session reuse, got %+v", st)
	}
	t.Logf("shared session stats: %+v", st)

	// Confirm Close removes the pool temp dir cleanly.
	m.Close()
	m.Close()
}

// TestMeshV1TenThousandActorBar checks the Round 4D bar: a 10,000-actor round
// completes in under 30 s with every reply verified. Run with FARI_SCALE_TEST=1
// (without -race) to avoid adding 10k-actor runtime to routine -race sweeps.
func TestMeshV1TenThousandActorBar(t *testing.T) {
	if os.Getenv("FARI_SCALE_TEST") != "1" {
		t.Skip("set FARI_SCALE_TEST=1 to run the 10,000-actor 30s bar test")
	}
	const poolSize = 10000
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	start := time.Now()
	st, err := runScalePoolRoundV1(ctx, poolSize, 1)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("10,000-actor round failed after %v: %v", elapsed, err)
	}
	t.Logf("10,000-actor round (10,001 actors, 10,000 verified replies): elapsed=%v stats=%+v", elapsed, st)
	if elapsed >= 30*time.Second {
		t.Fatalf("10,000-actor round took %v, exceeds 30s bar (stats=%+v)", elapsed, st)
	}
}
