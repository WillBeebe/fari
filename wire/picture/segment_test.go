package picture_test

import (
	"errors"
	"testing"

	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/fari/wire/picture"
	"github.com/WillBeebe/fari/wire/spectral"
	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

type pair struct {
	key  nex.Identity
	a, b nex.Public
}

func newPair(t *testing.T) pair {
	t.Helper()
	peer := func() (nex.Identity, nex.Public) {
		key, err := nex.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := key.Public()
		if err != nil {
			t.Fatal(err)
		}
		return key, pub
	}
	k, a := peer()
	_, b := peer()
	return pair{k, a, b}
}

func (k pair) segment(t *testing.T, id string) (*picture.Sender, *picture.Receiver) {
	t.Helper()
	tx, err := picture.NewSender(id, k.a, k.b)
	if err != nil {
		t.Fatal(err)
	}
	rx, err := picture.NewReceiver(id, k.a, k.b)
	if err != nil {
		t.Fatal(err)
	}
	return tx, rx
}

func tiles() (f picture.Words) {
	for i := range f {
		f[i] = million.Word{million.ID(1 + i), 1, 63, 64, 65535, 65536, 999998, 999999}
	}
	return f
}

func TestFrameRotation(t *testing.T) {
	k := newPair(t)
	tx, rx := k.segment(t, "video-1")
	check, err := stream.NewV1("video-1", picture.Bundle, k.a, k.b)
	if err != nil {
		t.Fatal(err)
	}
	f := tiles()
	for i := range picture.MaxFrames {
		f[0][1] = million.ID(i)
		raw, err := tx.Sign(k.key, f)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			for half, msg := range raw {
				turn, err := check.Open(k.a.ID(), msg)
				if err != nil || turn.Kind != "say" || turn.ReplyTo != "" || len(turn.Tokens) != 2880 {
					t.Fatalf("unexpected half %d: %v", half, err)
				}
				for j := range 72 {
					word, err := million.FromTokens(turn.Tokens[j*40 : (j+1)*40])
					if err != nil || word != f[72*half+j] {
						t.Fatalf("tile %d in half %d", j, half)
					}
				}
			}
		}
		if got, err := rx.Open(raw); err != nil || got != f {
			t.Fatalf("frame %d: %v", i, err)
		}
	}
	if _, err := tx.Sign(k.key, f); !errors.Is(err, picture.ErrClosed) {
		t.Fatal("sender exceeded bound", err)
	}
	if _, err := rx.Open([2][]byte{}); !errors.Is(err, picture.ErrClosed) {
		t.Fatal("receiver exceeded bound", err)
	}
	next, peer := k.segment(t, "video-2")
	raw, err := next.Sign(k.key, f)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := peer.Open(raw); err != nil || got != f {
		t.Fatal("rotation", err)
	}
}

func TestIncompleteFrameCannotEscape(t *testing.T) {
	k := newPair(t)
	for _, test := range []string{"missing-second", "swapped", "corrupt-second", "foreign-second", "replayed", "wrong-id"} {
		t.Run(test, func(t *testing.T) {
			tx, rx := k.segment(t, test)
			raw, err := tx.Sign(k.key, tiles())
			if err != nil {
				t.Fatal(err)
			}
			switch test {
			case "missing-second":
				raw[1] = nil
			case "swapped":
				raw[0], raw[1] = raw[1], raw[0]
			case "corrupt-second":
				raw[1] = raw[1][:len(raw[1])-1]
			case "foreign-second":
				other, _ := k.segment(t, test+"-foreign")
				extra, e := other.Sign(k.key, tiles())
				if e != nil {
					t.Fatal(e)
				}
				raw[1] = extra[1]
			case "replayed":
				if _, err := rx.Open(raw); err != nil {
					t.Fatal(err)
				}
			case "wrong-id":
				_, rx = k.segment(t, test+"-new")
			}
			assertRetired(t, rx, raw)
		})
	}
}

func assertRetired(t *testing.T, rx *picture.Receiver, raw [2][]byte) {
	t.Helper()
	copy := *rx
	if got, err := rx.Open(raw); err == nil || got != (picture.Words{}) {
		t.Fatal("partial frame escaped", err)
	}
	if _, err := copy.Open(raw); !errors.Is(err, picture.ErrClosed) {
		t.Fatal("receiver stayed open", err)
	}
}

func TestRejectSignedFrame(t *testing.T) {
	k := newPair(t)
	for _, id := range []string{"audio-bundle", "bad-size", "invalid-id", "wrong-kind", "bad-nibble"} {
		t.Run(id, func(t *testing.T) {
			_, rx := k.segment(t, id)
			bundle := picture.Bundle
			if id == "audio-bundle" {
				bundle = spectral.Bundle
			}
			st, err := stream.NewV1(id, bundle, k.a, k.b)
			if err != nil {
				t.Fatal(err)
			}
			tokens := make([]uint16, 2880)
			tokens[4] = 1
			first, err := st.Sign(k.key, "say", tokens, "")
			if err != nil {
				t.Fatal(err)
			}
			kind := "say"
			switch id {
			case "bad-size":
				tokens = tokens[:2840]
			case "invalid-id":
				for j := len(tokens) - 5; j < len(tokens); j++ {
					tokens[j] = 15
				}
			case "wrong-kind":
				kind = "teach"
			case "bad-nibble":
				tokens[len(tokens)-1] = 16
			}
			second, err := st.Sign(k.key, kind, tokens, "")
			if err != nil {
				t.Fatal(err)
			}
			assertRetired(t, rx, [2][]byte{first, second})
		})
	}
}

func TestInvalidTileRetiresSender(t *testing.T) {
	k := newPair(t)
	tx, rx := k.segment(t, "invalid")
	defer rx.Close()
	f := tiles()
	f[143][7] = million.Count
	copy := *tx
	if b, err := tx.Sign(k.key, f); err == nil || b[0] != nil || b[1] != nil {
		t.Fatal("partial transmission", err)
	}
	if _, err := copy.Sign(k.key, tiles()); !errors.Is(err, picture.ErrClosed) {
		t.Fatal("sender stayed open", err)
	}
}

func TestConcurrentFrameDelivery(t *testing.T) {
	k := newPair(t)
	tx, rx := k.segment(t, "concurrent")
	defer tx.Close()
	raw, err := tx.Sign(k.key, tiles())
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan bool, 2)
	for range 2 {
		go func(r picture.Receiver) {
			got, err := r.Open(raw)
			if err != nil && got != (picture.Words{}) {
				t.Error("partial frame")
			}
			results <- (err == nil && got == tiles())
		}(*rx)
	}
	if (<-results) == (<-results) {
		t.Fatal("expected one full frame")
	}
}
