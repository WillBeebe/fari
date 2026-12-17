package actor

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
)

func TestMesh64AlphabetBounds(t *testing.T) {
	ctx := t.Context()
	m, err := NewMesh64(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.domain != "fari/actor/3" {
		t.Fatalf("unexpected domain %q", m.domain)
	}
	if err := m.Spawn("ada", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("luna", func(ctx context.Context, msg Message) (Reply, error) {
		if msg.Ticket == "badreply" {
			return Reply{Kind: "echo", Line: 1, Tokens: []uint16{64}}, nil
		}
		return meshEcho(ctx, msg)
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnPool("choir", 2, meshEcho); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]uint16{{64}, {65535}, make([]uint16, limits.V1.FrameSymbols+1)} {
		if _, err := m.Send("ada", "luna", "wide", "say", bad); err == nil {
			t.Fatalf("accepted invalid request of length %d", len(bad))
		}
		if _, err := m.SendGroup("ada", "choir", "round", "say", bad); err == nil {
			t.Fatalf("accepted invalid group request of length %d", len(bad))
		}
	}
	if _, err := meshSubmit(t, m, "luna", "badreply", 63).Await(ctx); err == nil {
		t.Fatal("accepted reply with <64>")
	}
	wide := make([]uint16, limits.V1.FrameSymbols)
	for i := range wide {
		wide[i] = uint16(i % 64)
	}
	r, err := meshSubmit(t, m, "luna", "wide", wide...).Await(ctx)
	if err != nil || !slices.Equal(r.Request.Tokens, wide) || !slices.Equal(r.Response.Tokens, wide) {
		t.Fatalf("maximum wide frame did not round-trip: %v", err)
	}
	var b bytes.Buffer
	if err := Render64([]Result{r}, Options{JSON: true}, &b); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeResults64(b.Bytes()); err != nil {
		t.Fatal(err)
	}
	r.Request.Tokens[0] = 64
	b.Reset()
	if err := Render64([]Result{r}, Options{JSON: true}, &b); err == nil || b.Len() != 0 {
		t.Fatal("published an invalid wide trace")
	}
}
