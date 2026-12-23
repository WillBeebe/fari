package spectral_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/fari/wire/spectral"
	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

type peers struct {
	a, b nex.Identity
	p, q nex.Public
}

func newPeers(t *testing.T) peers {
	t.Helper()
	identity := func() (nex.Identity, nex.Public) {
		k, err := nex.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		p, err := k.Public()
		if err != nil {
			t.Fatal(err)
		}
		return k, p
	}
	a, p := identity()
	b, q := identity()
	return peers{a, b, p, q}
}

func (k peers) pair(t *testing.T, id string) (*spectral.Sender, *spectral.Receiver) {
	t.Helper()
	tx, err := spectral.NewSender(id, k.p, k.q)
	if err != nil {
		t.Fatal(err)
	}
	rx, err := spectral.NewReceiver(id, k.p, k.q)
	if err != nil {
		t.Fatal(err)
	}
	return tx, rx
}

func TestSegmentBoundary(t *testing.T) {
	k := newPeers(t)
	tx, rx := k.pair(t, "segment-1")
	if spectral.MaxTurns != 512 {
		t.Fatal("unexpected segment length")
	}
	var packet []byte
	for i := range spectral.MaxTurns {
		w := million.Word{million.ID(i), 1, 63, 64, 65535, 65536, 999998, 999999}
		var err error
		packet, err = tx.Sign(k.a, w)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := rx.Open(packet); err != nil || got != w {
			t.Fatalf("hop %d got %v, %v", i, got, err)
		}
	}
	if _, err := tx.Sign(k.a, million.Word{}); !errors.Is(err, spectral.ErrClosed) {
		t.Fatal("sender exceeded bound", err)
	}
	if _, err := rx.Open(packet); !errors.Is(err, spectral.ErrClosed) {
		t.Fatal("receiver exceeded bound", err)
	}
	next, peer := k.pair(t, "segment-2")
	packet, err := next.Sign(k.a, million.Word{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := peer.Open(packet); err != nil || got != (million.Word{}) {
		t.Fatalf("restart %v, %v", got, err)
	}
}

func TestSegmentInvalidSetup(t *testing.T) {
	k := newPeers(t)
	for _, id := range []string{"", "  ", "\xff"} {
		if _, err := spectral.NewReceiver(id, k.p, k.q); err == nil {
			t.Fatal("accepted invalid id")
		}
	}
	zero := k.q
	zero.Signing = make([]byte, len(k.q.Signing))
	for _, q := range []nex.Public{{}, k.p, zero} {
		if _, err := spectral.NewSender("setup", k.p, q); err == nil {
			t.Fatal("accepted invalid peer")
		}
	}
}

func TestSegmentSenderErrorsAreTerminal(t *testing.T) {
	k := newPeers(t)
	for _, tc := range []struct {
		name string
		key  nex.Identity
		word million.Word
	}{
		{"wrong-author", k.b, million.Word{}},
		{"reserved", k.a, million.Word{million.Count}},
	} {
		tx, _ := k.pair(t, tc.name)
		if b, e := tx.Sign(tc.key, tc.word); e == nil || len(b) != 0 {
			t.Fatalf("%s signed invalid input", tc.name)
		}
		if _, e := tx.Sign(k.a, million.Word{}); !errors.Is(e, spectral.ErrClosed) {
			t.Fatalf("%s stayed open", tc.name)
		}
	}
}

func TestSegmentRejectsAndRetires(t *testing.T) {
	k := newPeers(t)
	tokens := make([]uint16, million.Tokens)
	for _, name := range []string{"wrong-bundle", "next-call", "wrong-direction", "teach", "bad-length", "non-nibble", "reserved", "malformed", "replayed", "skipped"} {
		t.Run(name, func(t *testing.T) {
			id, bundle, kind, key, tok := name, spectral.Bundle, "say", k.a, tokens
			_, rx := k.pair(t, id)
			switch name {
			case "wrong-bundle":
				bundle = strings.Repeat("a", 64)
			case "next-call":
				id += "-other"
			case "wrong-direction":
				key = k.b
			case "teach":
				kind = "teach"
			case "bad-length":
				tok = tokens[:len(tokens)-1]
			case "non-nibble":
				tok = append([]uint16{16}, tokens[1:]...)
			case "reserved":
				tok = append([]uint16{15, 15, 15, 15, 15}, tokens[5:]...)
			}
			source, err := stream.NewV1(id, bundle, k.p, k.q)
			if err != nil {
				t.Fatal(err)
			}
			msg, err := source.Sign(key, kind, tok, "")
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "malformed":
				msg = msg[:len(msg)-1]
			case "replayed":
				if _, err := rx.Open(msg); err != nil {
					t.Fatal(err)
				}
			case "skipped":
				msg, err = source.Sign(key, kind, tok, "")
				if err != nil {
					t.Fatal(err)
				}
			}
			if w, err := rx.Open(msg); err == nil || w != (million.Word{}) {
				t.Fatalf("returned %v, %v", w, err)
			}
			if _, err := rx.Open(msg); !errors.Is(err, spectral.ErrClosed) {
				t.Fatal("receiver stayed open", err)
			}
		})
	}
}

func TestSegmentCopiesAndClose(t *testing.T) {
	k := newPeers(t)
	tx, rx := k.pair(t, "aborted")
	otherTx, otherRx := *tx, *rx
	tx.Close()
	rx.Close()
	otherTx.Close()
	otherRx.Close()
	for _, s := range []*spectral.Sender{nil, {}, &otherTx} {
		if _, e := s.Sign(k.a, million.Word{}); !errors.Is(e, spectral.ErrClosed) {
			t.Fatal(e)
		}
	}
	for _, r := range []*spectral.Receiver{nil, {}, &otherRx} {
		if _, e := r.Open(nil); !errors.Is(e, spectral.ErrClosed) {
			t.Fatal(e)
		}
	}
}

func TestSegmentConcurrentDuplicate(t *testing.T) {
	k := newPeers(t)
	tx, rx := k.pair(t, "concurrent")
	msg, e := tx.Sign(k.a, million.Word{42})
	if e != nil {
		t.Fatal(e)
	}
	ch := make(chan error, 2)
	for range 2 {
		go func(copy spectral.Receiver) { _, err := copy.Open(msg); ch <- err }(*rx)
	}
	first, second := <-ch, <-ch
	if (first == nil) == (second == nil) {
		t.Fatalf("expected exactly one success, got %v and %v", first, second)
	}
	if _, e := rx.Open(msg); !errors.Is(e, spectral.ErrClosed) {
		t.Fatal("copy forked state", e)
	}
}
