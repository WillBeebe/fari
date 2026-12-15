package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"

	"github.com/WillBeebe/nexum/v3/decision"
	"github.com/WillBeebe/nexum/v3/nex"
)

const protocol = "fari/stream/v0"

type token uint16

// The default JSON decoder silently converts a null array element to zero.
func (t *token) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseUint(string(b), 10, 16)
	*t = token(n)
	return err
}

type turn struct {
	From    string  `json:"from"`
	Tokens  []token `json:"tokens"`
	Kind    string  `json:"kind"`
	ReplyTo string  `json:"reply_to,omitempty"`
	Salt    string  `json:"salt"`
}

func isHex(s string, size int) bool {
	_, err := hex.DecodeString(s)
	return len(s) == size && err == nil
}

func (t turn) valid() bool {
	return (t.From == "a" || t.From == "b") && t.Tokens != nil && len(t.Tokens) <= 256 &&
		(t.ReplyTo == "" || isHex(t.ReplyTo, 64)) && isHex(t.Salt, 32)
}

func decode(data []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid Fari frame JSON")
	}
	return nil
}

// Only the opening, sequence and signature cross the circuit. Both endpoints
// construct the same Nexum record from their own pins and verified prefix.
type envelope struct {
	turn
	Seq       int    `json:"seq"`
	Signature []byte `json:"sig"`
}

type receipt struct {
	turn
	Seq         int    `json:"seq"`
	ID          string `json:"id"`
	Root        string `json:"root"`
	Bytes       int    `json:"bytes"`
	SealedBytes int    `json:"estimated_sealed_bytes"`
	PacketBytes int    `json:"estimated_packet_bytes"`
}

type replica struct {
	graph   *decision.Graph
	ledger  string
	author  map[string]string
	seq     int
	last    string
	seen    map[string]reference
	pending map[string]fragment
}

func newReplica(call, bundle string, a, b nex.Public) (*replica, error) {
	ledger := nex.Hash([]string{protocol, call, bundle, a.ID(), b.ID()})
	g, err := decision.New(ledger, []nex.Public{a, b})
	if err != nil {
		return nil, err
	}
	return &replica{graph: g, ledger: ledger, author: map[string]string{"a": a.ID(), "b": b.ID()},
		seen: make(map[string]reference), pending: make(map[string]fragment)}, nil
}

func (r *replica) record(t turn) decision.Record {
	author := r.author[t.From]
	rec := decision.Record{
		Ledger: r.ledger, Author: author, Scope: nex.Hash([]string{protocol, t.From}),
		Content: nex.Hash(struct {
			Seq  int
			Turn turn
		}{r.seq + 1, t}),
		Previous: r.graph.Head(author),
	}
	// On consecutive turns by the same author, Previous already cites last.
	if r.last != "" && rec.Previous != r.last {
		rec.Parents = []string{r.last}
	}
	// A reply can cite an older turn. Bind it in the graph in addition to
	// the signed body, avoiding duplicate edges. Both ends sort identically.
	if t.ReplyTo != "" && t.ReplyTo != r.last && t.ReplyTo != rec.Previous {
		rec.Parents = append(rec.Parents, t.ReplyTo)
		slices.Sort(rec.Parents)
	}
	return rec
}

func (r *replica) admit(n decision.Node, t turn) error {
	if err := r.graph.Merge([]decision.Node{n}); err != nil {
		return err
	}
	r.seq++
	r.last = n.ID()
	r.advance(t)
	return nil
}

func (r *replica) sign(t turn, key nex.Identity) ([]byte, error) {
	if err := r.check(t); err != nil {
		return nil, err
	}
	n, err := decision.Sign(key, r.record(t))
	if err != nil {
		return nil, err
	}
	if err := r.admit(n, t); err != nil {
		return nil, err
	}
	return json.Marshal(envelope{t, r.seq, n.Signature})
}

func (r *replica) open(from string, data []byte) (receipt, error) {
	var e envelope
	if err := decode(data, &e); err != nil {
		return receipt{}, err
	}
	// Our two endpoints use one encoding. Reject duplicate fields and aliases
	// even when encoding/json would have produced the same signed object.
	canonical, err := json.Marshal(e)
	if err != nil || !bytes.Equal(data, canonical) {
		return receipt{}, errors.New("noncanonical envelope")
	}
	if e.From != from || e.Seq != r.seq+1 {
		return receipt{}, errors.New("unexpected sender, sequence or opening")
	}
	if err := r.check(e.turn); err != nil {
		return receipt{}, err
	}
	n := decision.Node{Record: r.record(e.turn), Signature: e.Signature}
	if err := r.admit(n, e.turn); err != nil {
		return receipt{}, err
	}
	return receipt{turn: e.turn, Seq: r.seq, ID: r.last, Root: r.graph.Root(), Bytes: len(data)}, nil
}
