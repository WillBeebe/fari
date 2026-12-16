package link

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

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
