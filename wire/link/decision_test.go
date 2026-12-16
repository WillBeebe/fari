package link

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/nexum/v3/nex"
)

func example(i int, from string) turn {
	return turn{From: from, Kind: "say", Tokens: []token{0, token(i), 65535}, Salt: fmt.Sprintf("%032x", i+1)}
}

func TestLocalComlink(t *testing.T) {
	bundle := nex.Hash("trained bundle")
	var input, output bytes.Buffer
	turns := []turn{example(1, "a"), example(2, "a"), example(3, "b"), example(4, "a")}
	turns[2].Tokens = make([]token, 256)
	for _, v := range turns {
		if err := json.NewEncoder(&input).Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := Bridge(bundle, &input, &output); err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(&output)
	var last receipt
	for i, want := range turns {
		var got receipt
		if err := d.Decode(&got); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(envelope{want, i + 1, make([]byte, 64)})
		if !reflect.DeepEqual(got.turn, want) || got.Seq != i+1 || got.Bytes != len(raw) ||
			got.SealedBytes != got.Bytes+28 || got.PacketBytes <= got.SealedBytes ||
			!isHex(got.ID, 64) || !isHex(got.Root, 64) || last.ID == got.ID || last.Root == got.Root {
			t.Fatalf("bad receipt for turn %d: %+v", i+1, got)
		}
		last = got
	}
	if d.Decode(new(any)) != io.EOF {
		t.Fatal("unexpected output")
	}
}

func TestSignedOpening(t *testing.T) {
	key := func() (nex.Identity, nex.Public) {
		k, err := nex.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := k.Public()
		if err != nil {
			t.Fatal(err)
		}
		return k, pub
	}
	ak, a := key()
	bk, b := key()
	_, outsider := key()
	session, bundle := nex.Hash("session"), nex.Hash("trained bundle")
	fresh := func(call, pin string, author nex.Public) *replica {
		r, err := newReplica(call, pin, author, b)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	sender, receiver := fresh(session, bundle, a), fresh(session, bundle, a)
	msg := example(1, "a")
	data, err := sender.sign(msg, ak)
	if err != nil {
		t.Fatal(err)
	}
	reject := func(r *replica, from string, raw []byte) {
		t.Helper()
		root, seq, last := r.graph.Root(), r.seq, r.last
		if _, err := r.open(from, raw); err == nil || r.graph.Root() != root || r.seq != seq || r.last != last {
			t.Fatal("accepted invalid turn or changed replica")
		}
	}
	reject(fresh(session, nex.Hash("other bundle"), a), "a", data)
	reject(fresh(nex.Hash("other call"), bundle, a), "a", data)
	reject(fresh(session, bundle, outsider), "a", data)
	reject(receiver, "b", data)
	reject(receiver, "a", bytes.Replace(data, []byte(`"seq":1`), []byte(`"seq":2,"seq":1`), 1))
	reject(receiver, "a", bytes.Replace(data, []byte(`"tokens"`), []byte(`"Tokens"`), 1))
	for _, mutate := range []func(*envelope){
		func(e *envelope) { e.Tokens[1]++ },
		func(e *envelope) { e.Kind = "teach" },
		func(e *envelope) { e.Salt = strings.Repeat("f", 32) },
		func(e *envelope) { e.Signature[0] ^= 1 },
		func(e *envelope) { e.Seq++ },
		func(e *envelope) { e.From = "b" },
	} {
		var e envelope
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		mutate(&e)
		bad, _ := json.Marshal(e)
		reject(receiver, e.From, bad)
	}
	first, err := receiver.open("a", data)
	if err != nil {
		t.Fatal(err)
	}
	reject(receiver, "a", data)
	if r := receiver.record(example(2, "a")); r.Previous != first.ID || len(r.Parents) != 0 {
		t.Fatal("same-author turn must cite first via Previous exactly once")
	}
	response, err := receiver.sign(example(2, "b"), bk)
	if err != nil {
		t.Fatal(err)
	}
	second, err := sender.open("b", response)
	if err != nil {
		t.Fatal(err)
	}
	if r := sender.record(example(3, "a")); r.Previous != first.ID || len(r.Parents) != 1 || r.Parents[0] != second.ID {
		t.Fatal("missing author predecessor or causal parent")
	}
}

func TestInputBounds(t *testing.T) {
	raw, _ := json.Marshal(example(1, "a"))
	for _, invalid := range []string{"[]", "[null]", "[1.5]", "[-1]", "[65536]", "[1" + strings.Repeat(",0", 256) + "]"} {
		b := bytes.Replace(raw, []byte("[0,1,65535]"), []byte(invalid), 1)
		var v turn
		if decode(b, &v) == nil && (&replica{}).check(v) == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	for _, input := range []string{string(raw) + "{}", strings.Replace(string(raw), "salt", "other", 1)} {
		if decode([]byte(input), &turn{}) == nil {
			t.Fatal("accepted trailing value or unknown field")
		}
	}
	v := example(1, "a")
	v.Salt = ""
	if (&replica{}).check(v) == nil {
		t.Fatal("salt required")
	}
	if Bridge("bad", strings.NewReader(""), io.Discard) == nil {
		t.Fatal("accepted invalid bundle")
	}
}

func TestReplyCitesOlderNode(t *testing.T) {
	a, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	b, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	ap, err := a.Public()
	if err != nil {
		t.Fatal(err)
	}
	bp, err := b.Public()
	if err != nil {
		t.Fatal(err)
	}
	fresh := func() *replica {
		r, err := newReplica(nex.Hash("session"), nex.Hash("bundle"), ap, bp)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	left, right := fresh(), fresh()
	ids := make([]string, 3)
	for i := range ids {
		raw, err := left.sign(example(i+1, "a"), a)
		if err != nil {
			t.Fatal(err)
		}
		verified, err := right.open("a", raw)
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = verified.ID
	}
	msg := example(4, "b")
	msg.Kind, msg.ReplyTo = "refer", nex.Hash("foreign")
	if _, err := right.sign(msg, b); err == nil {
		t.Fatal("unknown reference")
	}
	msg.ReplyTo = ids[0]
	raw, err := right.sign(msg, b)
	if err != nil {
		t.Fatal(err)
	}
	altered := bytes.Replace(raw, []byte(ids[0]), []byte(ids[1]), 1)
	if _, err := left.open("b", altered); err == nil || left.seq != 3 {
		t.Fatal("accepted tampered reference or advanced the replica")
	}
	verified, err := left.open("b", raw)
	if err != nil {
		t.Fatal(err)
	}
	node, found := left.graph.Node(verified.ID)
	if !found || verified.Root != right.graph.Root() ||
		len(node.Record.Parents) != 2 || !slices.Contains(node.Record.Parents, ids[0]) ||
		!slices.Contains(node.Record.Parents, ids[2]) {
		t.Fatal("expected older reference and latest peer turn as parents")
	}
}

func TestReferenceEnvelopesV0(t *testing.T) {
	data, err := os.ReadFile("testdata/v0.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		A, B    nex.Public
		Bundle  string
		Packets []json.RawMessage
		IDs     []string
		Root    string
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	r, err := newReplica("test-call", fixture.Bundle, fixture.A, fixture.B)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := newReplicaWithProtocol(ProtocolV1, "test-call", fixture.Bundle, fixture.A, fixture.B)
	if err != nil {
		t.Fatal(err)
	}
	for i, from := range []string{"a", "b", "b", "a"} {
		var wire bytes.Buffer
		if err := json.Compact(&wire, fixture.Packets[i]); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := v1.open(from, wire.Bytes()); err == nil {
				t.Fatal("v1 replica accepted v0 fixture packet")
			}
		}
		got, err := r.open(from, wire.Bytes())
		if err != nil || got.ID != fixture.IDs[i] || got.Seq != i+1 || got.From != from {
			t.Fatalf("v0 fixture turn %d: %+v, %v", i, got, err)
		}
	}
	if r.graph.Root() != fixture.Root {
		t.Fatalf("v0 fixture root %s, got %s", fixture.Root, r.graph.Root())
	}
	if err := r.Finish(); err != nil {
		t.Fatalf("v0 fixture finish: %v", err)
	}
}

func TestReferenceEnvelopesV1(t *testing.T) {
	data, err := os.ReadFile("testdata/v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Protocol string
		Call     string
		A, B     nex.Public
		Bundle   string
		Packets  []json.RawMessage
		IDs      []string
		Root     string
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Protocol != ProtocolV1 || fixture.Call != "test-call" || len(fixture.Packets) != 5 {
		t.Fatalf("unexpected v1 fixture header: protocol=%q call=%q packets=%d", fixture.Protocol, fixture.Call, len(fixture.Packets))
	}
	r, err := newReplicaWithProtocol(fixture.Protocol, fixture.Call, fixture.Bundle, fixture.A, fixture.B)
	if err != nil {
		t.Fatal(err)
	}
	v0, err := newReplica(fixture.Call, fixture.Bundle, fixture.A, fixture.B)
	if err != nil {
		t.Fatal(err)
	}
	var assembled int
	for i, from := range []string{"a", "b", "a", "b", "b"} {
		var wire bytes.Buffer
		if err := json.Compact(&wire, fixture.Packets[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := v0.open(from, wire.Bytes()); err == nil {
			t.Fatalf("v0 replica accepted v1 fixture turn %d", i+1)
		}
		got, err := r.open(from, wire.Bytes())
		if err != nil || got.ID != fixture.IDs[i] || got.Seq != i+1 || got.From != from {
			t.Fatalf("v1 fixture turn %d: %+v, %v", i+1, got, err)
		}
		switch i {
		case 0:
			if len(got.Tokens) != 257 || got.Kind != "say" {
				t.Fatalf("turn 1 unexpected: kind=%s len=%d", got.Kind, len(got.Tokens))
			}
		case 1:
			if len(got.Tokens) != 0 || got.Kind != "which" || got.ReplyTo != fixture.IDs[0] {
				t.Fatalf("turn 2 unexpected: %+v", got)
			}
		case 2:
			if len(got.Tokens) != 4096 || got.Kind != "clarify" || got.ReplyTo != fixture.IDs[1] ||
				!slices.Contains(got.Tokens, token(65535)) || wire.Len() <= limits.V0.EnvelopeBytes || wire.Len() > limits.V1.EnvelopeBytes {
				t.Fatalf("turn 3 unexpected: kind=%s len=%d wire=%d", got.Kind, len(got.Tokens), wire.Len())
			}
		case 3:
			if len(got.Tokens) != 4096 || got.Kind != "part" {
				t.Fatalf("turn 4 unexpected: kind=%s len=%d", got.Kind, len(got.Tokens))
			}
			assembled += len(got.Tokens)
		case 4:
			if len(got.Tokens) != 1 || got.Kind != "end" || got.ReplyTo != fixture.IDs[3] {
				t.Fatalf("turn 5 unexpected: kind=%s len=%d", got.Kind, len(got.Tokens))
			}
			assembled += len(got.Tokens)
		}
	}
	if assembled != 4097 {
		t.Fatalf("expected 4097 assembled tokens in turns 4-5, got %d", assembled)
	}
	if r.graph.Root() != fixture.Root {
		t.Fatalf("v1 fixture root %s, got %s", fixture.Root, r.graph.Root())
	}
	if err := r.Finish(); err != nil {
		t.Fatalf("v1 fixture finish: %v", err)
	}
}

func TestProtocolSeparationAndV1Boundaries(t *testing.T) {
	key := func() (nex.Identity, nex.Public) {
		k, err := nex.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := k.Public()
		if err != nil {
			t.Fatal(err)
		}
		return k, pub
	}
	ak, ap := key()
	_, bp := key()
	call, bundle := "sep-call", nex.Hash("separation bundle")

	if _, err := newReplicaWithProtocol("fari/stream/v2", call, bundle, ap, bp); err == nil {
		t.Fatal("accepted unknown protocol")
	}

	// Single-token frames must not verify across v0 and v1.
	v0Tx, err := newReplica(call, bundle, ap, bp)
	if err != nil {
		t.Fatal(err)
	}
	v1Rx, err := newReplicaWithProtocol(ProtocolV1, call, bundle, ap, bp)
	if err != nil {
		t.Fatal(err)
	}
	v0Frame, err := v0Tx.sign(turn{From: "a", Kind: "say", Tokens: []token{7}, Salt: strings.Repeat("1", 32)}, ak)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v1Rx.open("a", v0Frame); err == nil || v1Rx.seq != 0 || v1Rx.last != "" {
		t.Fatal("v1 accepted v0 single-token frame")
	}

	v1Tx, err := newReplicaWithProtocol(ProtocolV1, call, bundle, ap, bp)
	if err != nil {
		t.Fatal(err)
	}
	v0Rx, err := newReplica(call, bundle, ap, bp)
	if err != nil {
		t.Fatal(err)
	}
	v1Frame, err := v1Tx.sign(turn{From: "a", Kind: "say", Tokens: []token{7}, Salt: strings.Repeat("2", 32)}, ak)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v0Rx.open("a", v1Frame); err == nil || v0Rx.seq != 0 || v0Rx.last != "" {
		t.Fatal("v0 accepted v1 single-token frame")
	}

	// Envelope cap before JSON decoding on both v0 (2048 B) and v1 (32768 B).
	oversizedV0 := make([]byte, limits.V0.EnvelopeBytes+1)
	if _, err := v0Rx.open("a", oversizedV0); err == nil || !strings.Contains(err.Error(), "oversized") {
		t.Fatalf("v0 open did not reject 2049 bytes before JSON decode: %v", err)
	}
	oversizedV1 := make([]byte, limits.V1.EnvelopeBytes+1)
	if _, err := v1Rx.open("a", oversizedV1); err == nil || !strings.Contains(err.Error(), "oversized") {
		t.Fatalf("v1 open did not reject 32769 bytes before JSON decode: %v", err)
	}
	atLimitInvalidJSON := make([]byte, limits.V1.EnvelopeBytes)
	if _, err := v1Rx.open("a", atLimitInvalidJSON); err == nil || strings.Contains(err.Error(), "oversized") {
		t.Fatalf("v1 open rejected 32768 bytes as oversized instead of decoding: %v", err)
	}

	// v0 frame & stream boundaries (256/257 and 4096/4097).
	v0A, _ := newReplica(call, bundle, ap, bp)
	v0B, _ := newReplica(call, bundle, ap, bp)
	if _, err := v0A.sign(turn{From: "a", Kind: "say", Tokens: make([]token, limits.V0.FrameSymbols+1), Salt: strings.Repeat("3", 32)}, ak); err == nil {
		t.Fatal("v0 accepted 257 tokens")
	}
	var tail string
	for i := range 16 {
		raw, err := v0A.sign(turn{From: "a", Kind: "part", ReplyTo: tail, Tokens: make([]token, limits.V0.FrameSymbols), Salt: fmt.Sprintf("%032x", i+10)}, ak)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := v0B.open("a", raw)
		if err != nil {
			t.Fatal(err)
		}
		tail = rec.ID
	}
	if _, err := v0A.sign(turn{From: "a", Kind: "end", ReplyTo: tail, Tokens: []token{1}, Salt: strings.Repeat("4", 32)}, ak); err == nil {
		t.Fatal("v0 accepted 4097 assembled tokens")
	}
	endV0, err := v0A.sign(turn{From: "a", Kind: "end", ReplyTo: tail, Tokens: []token{}, Salt: strings.Repeat("5", 32)}, ak)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v0B.open("a", endV0); err != nil {
		t.Fatal(err)
	}

	// v1 frame & stream boundaries (4096/4097 and 65536/65537).
	v1A, _ := newReplicaWithProtocol(ProtocolV1, call, bundle, ap, bp)
	v1B, _ := newReplicaWithProtocol(ProtocolV1, call, bundle, ap, bp)
	maxToks := slices.Repeat([]token{65535}, limits.V1.FrameSymbols)
	maxRaw, err := v1A.sign(turn{From: "a", Kind: "say", Tokens: maxToks, Salt: strings.Repeat("6", 32)}, ak)
	if err != nil {
		t.Fatalf("v1 sign 4096 tokens failed: %v", err)
	}
	if len(maxRaw) <= limits.V0.EnvelopeBytes || len(maxRaw) > limits.V1.EnvelopeBytes {
		t.Fatalf("unexpected v1 max canonical envelope size %d", len(maxRaw))
	}
	if _, err := v1B.open("a", maxRaw); err != nil {
		t.Fatalf("v1 open 4096 tokens failed: %v", err)
	}
	if _, err := v1A.sign(turn{From: "a", Kind: "say", Tokens: make([]token, limits.V1.FrameSymbols+1), Salt: strings.Repeat("7", 32)}, ak); err == nil {
		t.Fatal("v1 accepted 4097 tokens")
	}
	if _, err := v1B.open("a", maxRaw); err == nil {
		t.Fatal("v1 accepted replayed envelope")
	}
	tail = ""
	for i := range 16 {
		raw, err := v1A.sign(turn{From: "a", Kind: "part", ReplyTo: tail, Tokens: maxToks, Salt: fmt.Sprintf("%032x", i+100)}, ak)
		if err != nil {
			t.Fatalf("v1 part %d sign: %v", i, err)
		}
		rec, err := v1B.open("a", raw)
		if err != nil {
			t.Fatalf("v1 part %d open: %v", i, err)
		}
		tail = rec.ID
	}
	if _, err := v1A.sign(turn{From: "a", Kind: "end", ReplyTo: tail, Tokens: []token{1}, Salt: strings.Repeat("8", 32)}, ak); err == nil {
		t.Fatal("v1 accepted 65537 assembled tokens")
	}
	endV1, err := v1A.sign(turn{From: "a", Kind: "end", ReplyTo: tail, Tokens: []token{}, Salt: strings.Repeat("9", 32)}, ak)
	if err != nil {
		t.Fatalf("v1 65536 end sign: %v", err)
	}
	if _, err := v1B.open("a", endV1); err != nil {
		t.Fatalf("v1 65536 end open: %v", err)
	}
}

func TestBridgeV0AndV1(t *testing.T) {
	bundle := nex.Hash("bridge versions")

	// v0 Bridge rejects 257 tokens.
	var v0In, v0Out bytes.Buffer
	_ = json.NewEncoder(&v0In).Encode(turn{From: "a", Kind: "say", Tokens: make([]token, limits.V0.FrameSymbols+1), Salt: strings.Repeat("a", 32)})
	if err := Bridge(bundle, &v0In, &v0Out); err != nil {
		t.Fatal(err)
	}
	var rej map[string]string
	if err := json.NewDecoder(&v0Out).Decode(&rej); err != nil || rej["rejected"] == "" {
		t.Fatalf("expected v0 bridge rejection for 257 tokens, got %+v (%v)", rej, err)
	}

	// v1 BridgeV1 accepts 4096 tokens and rejects 4097 tokens.
	var v1In, v1Out bytes.Buffer
	good := turn{From: "a", Kind: "say", Tokens: slices.Repeat([]token{65535}, limits.V1.FrameSymbols), Salt: strings.Repeat("b", 32)}
	bad := turn{From: "a", Kind: "say", Tokens: make([]token, limits.V1.FrameSymbols+1), Salt: strings.Repeat("c", 32)}
	_ = json.NewEncoder(&v1In).Encode(good)
	_ = json.NewEncoder(&v1In).Encode(bad)
	if err := BridgeV1(bundle, &v1In, &v1Out); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&v1Out)
	var okRec receipt
	if err := dec.Decode(&okRec); err != nil || len(okRec.Tokens) != limits.V1.FrameSymbols {
		t.Fatalf("expected 4096-token v1 bridge receipt, got len=%d err=%v", len(okRec.Tokens), err)
	}
	rej = nil
	if err := dec.Decode(&rej); err != nil || rej["rejected"] == "" {
		t.Fatalf("expected v1 bridge rejection for 4097 tokens, got %+v (%v)", rej, err)
	}
}
