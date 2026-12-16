package link

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/nexum/v3/nex"
)

type dialoguePins struct {
	a, b    nex.Identity
	ap, bp  nex.Public
	binding string
}

func newDialoguePins(t *testing.T) dialoguePins {
	t.Helper()
	key := func() (nex.Identity, nex.Public) {
		t.Helper()
		id, err := nex.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := id.Public()
		if err != nil {
			t.Fatal(err)
		}
		return id, pub
	}
	a, ap := key()
	b, bp := key()
	return dialoguePins{a, b, ap, bp, nex.Hash([]string{"transfer-42", "ada", "luna", "verse"})}
}

func (p dialoguePins) endpoints(t *testing.T) (*Dialogue, *Dialogue) {
	t.Helper()
	a, err := NewDialogue(p.binding, true, p.a, p.bp)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewDialogue(p.binding, false, p.b, p.ap)
	if err != nil {
		t.Fatal(err)
	}
	return a, b
}

func TestDialogueOverChannel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	left, right, _ := openChannels(t, ctx)
	pins := newDialoguePins(t)
	for _, tc := range []struct {
		request, reply string
		response       []uint16
	}{
		{"say", "echo", []uint16{0, 1, 2}}, {"teach", "refer", slices.Repeat([]uint16{15}, 256)}, {"say", "which", nil},
	} {
		a, b := pins.endpoints(t)
		send := func(src, dst *Dialogue, tx, rx *Channel, kind string, symbols []uint16) Receipt {
			t.Helper()
			wire, want, err := src.Sign(kind, symbols)
			if err != nil {
				t.Fatal(err)
			}
			if err := tx.Send(wire); err != nil {
				t.Fatal(err)
			}
			delivered, err := rx.Receive()
			if err != nil {
				t.Fatal(err)
			}
			got, err := dst.Receive(delivered)
			if err != nil || !reflect.DeepEqual(got, want) || got.Tokens == nil || !slices.Equal(got.Tokens, symbols) ||
				got.Kind != kind || !isHex(got.ID, 64) || !isHex(got.Root, 64) {
				t.Fatal(got, want, err)
			}
			return got
		}
		q := send(a, b, left, right, tc.request, slices.Repeat([]uint16{15}, 256))
		ans := send(b, a, right, left, tc.reply, tc.response)
		if q.Seq != 1 || q.From != "a" || q.ReplyTo != "" || ans.Seq != 2 || ans.From != "b" ||
			ans.ReplyTo != q.ID || q.ID == ans.ID || q.Root == ans.Root {
			t.Fatal("broken dialogue", q, ans)
		}
		for _, d := range []*Dialogue{a, b} {
			if _, _, err := d.Sign("say", []uint16{1}); err == nil {
				t.Fatal("third turn")
			}
			if _, err := d.Receive(nil); err == nil {
				t.Fatal("reopened completed exchange")
			}
		}
	}
}

func TestDialoguePinsAndOwnership(t *testing.T) {
	p := newDialoguePins(t)
	reject := func(binding string, self nex.Identity, peer nex.Public) {
		t.Helper()
		if d, err := NewDialogue(binding, true, self, peer); err == nil || d != nil {
			t.Fatal("accepted invalid pins")
		}
	}
	for _, binding := range []string{"", strings.Repeat("z", 64), strings.ToUpper(p.binding)} {
		reject(binding, p.a, p.bp)
	}
	reject(p.binding, nex.Identity{}, p.bp)
	reject(p.binding, p.a, nex.Public{})
	reject(p.binding, p.a, p.ap)
	reject(p.binding, p.a, nex.Public{Signing: p.ap.Signing, Encryption: p.bp.Encryption})
	reject(p.binding, p.a, nex.Public{Signing: make([]byte, 32), Encryption: p.bp.Encryption})
	a, b := p.endpoints(t)
	clear(p.a.Signing)
	clear(p.b.Encryption)
	clear(p.ap.Signing)
	clear(p.bp.Encryption)
	input := []uint16{1}
	wire, local, err := a.Sign("say", input)
	if err != nil {
		t.Fatal(err)
	}
	input[0] = 2
	if local.Tokens[0] != 1 {
		t.Fatal("receipt aliases caller input")
	}
	local.Tokens[0] = 3
	received, err := b.Receive(wire)
	if err != nil || received.Tokens[0] != 1 {
		t.Fatal(received, err)
	}
	received.ID = "bad"
	if _, ans, err := b.Sign("echo", received.Tokens); err != nil || ans.ReplyTo != local.ID {
		t.Fatal(ans, err)
	}
}

func TestDialogueRejectedTurnIsTerminal(t *testing.T) {
	p := newDialoguePins(t)
	for _, tc := range []struct {
		kind   string
		tokens []uint16
	}{
		{"say", nil}, {"teach", []uint16{16}}, {"say", make([]uint16, 257)}, {"part", []uint16{1}}, {"echo", []uint16{2}},
	} {
		a, _ := p.endpoints(t)
		if _, _, err := a.Sign(tc.kind, tc.tokens); err == nil {
			t.Fatal("accepted request", tc)
		}
		if _, _, err := a.Sign("say", []uint16{2}); err == nil {
			t.Fatal("reused rejected dialogue")
		}
	}
	a, b := p.endpoints(t)
	if _, _, err := b.Sign("echo", nil); err == nil {
		t.Fatal("replied before receipt")
	}
	if _, err := a.Receive(nil); err == nil {
		t.Fatal("received before sending")
	}
	a, b = p.endpoints(t)
	wire, _, err := a.Sign("say", []uint16{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Receive(wire); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Receive(wire); err == nil {
		t.Fatal("replay")
	}
	if _, _, err := b.Sign("echo", nil); err == nil {
		t.Fatal("continued after replay")
	}
	_, b = p.endpoints(t)
	if _, err := b.Receive(wire); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Sign("say", []uint16{1}); err == nil {
		t.Fatal("nonreply")
	}
	for _, d := range []*Dialogue{nil, {}} {
		if _, _, err := d.Sign("say", []uint16{1}); err == nil {
			t.Fatal("uninitialized endpoint")
		}
		if _, err := d.Receive(wire); err == nil {
			t.Fatal("uninitialized endpoint")
		}
	}
}

func TestDialogueChecksBindingAndWire(t *testing.T) {
	p := newDialoguePins(t)
	a, _ := p.endpoints(t)
	wire, _, err := a.Sign("teach", []uint16{3})
	if err != nil {
		t.Fatal(err)
	}
	other := newDialoguePins(t)
	for _, tc := range []struct {
		binding string
		peer    nex.Public
	}{
		{nex.Hash("different transfer"), p.ap}, {p.binding, other.ap},
	} {
		b, err := NewDialogue(tc.binding, false, p.b, tc.peer)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Receive(wire); err == nil {
			t.Fatal("accepted wrong binding or author")
		}
	}
	changed := func(edit func(*envelope)) []byte {
		var e envelope
		if err := decode(wire, &e); err != nil {
			t.Fatal(err)
		}
		edit(&e)
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, bad := range [][]byte{
		nil, make([]byte, 2049), append(bytes.Clone(wire), ' '),
		changed(func(e *envelope) { e.Tokens[0]++ }),
		changed(func(e *envelope) { e.Signature[0] ^= 1 }),
		changed(func(e *envelope) { e.From = "b" }),
		changed(func(e *envelope) { e.Seq++ }),
		changed(func(e *envelope) { e.ReplyTo = nex.Hash("other") }),
	} {
		_, b := p.endpoints(t)
		if got, err := b.Receive(bad); err == nil || got.ID != "" {
			t.Fatal("accepted invalid envelope")
		}
		if _, err := b.Receive(wire); err == nil {
			t.Fatal("reused failed endpoint")
		}
	}
	// These are valid, correctly signed v0 stream turns outside the actor
	// dialogue's vocabulary. The broad stream grammar alone is insufficient.
	for _, turn := range []turn{
		{From: "a", Kind: "part", Tokens: []token{1}, Salt: strings.Repeat("a", 32)},
		{From: "a", Kind: "say", Tokens: []token{16}, Salt: strings.Repeat("b", 32)},
	} {
		a, b := p.endpoints(t)
		raw, err := a.state.next.sign(turn, p.a)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Receive(raw); err == nil {
			t.Fatal("accepted non-dialogue frame")
		}
	}
}

func TestDialogueCannotForkCopies(t *testing.T) {
	p := newDialoguePins(t)
	a, _ := p.endpoints(t)
	copyOfA := *a
	done := make(chan error, 2)
	for _, endpoint := range []*Dialogue{a, &copyOfA} {
		go func() { _, _, err := endpoint.Sign("say", []uint16{1}); done <- err }()
	}
	first, second := <-done, <-done
	if (first == nil) == (second == nil) {
		t.Fatalf("expected one admitted turn, got %v, %v", first, second)
	}
}

func TestDialogueV1BoundariesAndSeparation(t *testing.T) {
	p := newDialoguePins(t)
	endpointsV1 := func() (*Dialogue, *Dialogue) {
		a, err := NewDialogueV1(p.binding, true, p.a, p.bp)
		if err != nil {
			t.Fatal(err)
		}
		b, err := NewDialogueV1(p.binding, false, p.b, p.ap)
		if err != nil {
			t.Fatal(err)
		}
		return a, b
	}

	// Cross-protocol rejection on 1-token frame.
	a0, b0 := p.endpoints(t)
	a1, b1 := endpointsV1()
	wire0, _, err := a0.Sign("say", []uint16{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b1.Receive(wire0); err == nil {
		t.Fatal("v1 dialogue accepted v0 envelope")
	}
	wire1, _, err := a1.Sign("say", []uint16{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b0.Receive(wire1); err == nil {
		t.Fatal("v0 dialogue accepted v1 envelope")
	}

	// 4,096 symbols accepted in request and reply; > 2,048 B canonical wire.
	a1, b1 = endpointsV1()
	maxToks := slices.Repeat([]uint16{15}, limits.V1.FrameSymbols)
	reqWire, reqReceipt, err := a1.Sign("say", maxToks)
	if err != nil {
		t.Fatalf("v1 dialogue Sign 4096 failed: %v", err)
	}
	if len(reqWire) <= limits.V0.EnvelopeBytes || len(reqWire) > limits.V1.EnvelopeBytes {
		t.Fatalf("unexpected v1 dialogue envelope size %d", len(reqWire))
	}
	gotReq, err := b1.Receive(reqWire)
	if err != nil || !reflect.DeepEqual(gotReq, reqReceipt) {
		t.Fatalf("v1 dialogue Receive 4096 failed: %v", err)
	}
	repWire, repReceipt, err := b1.Sign("echo", maxToks)
	if err != nil {
		t.Fatalf("v1 dialogue reply 4096 failed: %v", err)
	}
	gotRep, err := a1.Receive(repWire)
	if err != nil || !reflect.DeepEqual(gotRep, repReceipt) {
		t.Fatalf("v1 dialogue Receive reply 4096 failed: %v", err)
	}

	// Reject 4,097 symbols in Sign and 32,769 bytes in Receive.
	a1, b1 = endpointsV1()
	if _, _, err := a1.Sign("say", make([]uint16, limits.V1.FrameSymbols+1)); err == nil {
		t.Fatal("v1 dialogue accepted 4097 symbols")
	}
	if _, err := b1.Receive(make([]byte, limits.V1.EnvelopeBytes+1)); err == nil {
		t.Fatal("v1 dialogue accepted 32769 bytes")
	}
}
