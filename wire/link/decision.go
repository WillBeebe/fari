package link

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/nexum/v3/decision"
	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	// ProtocolV0 identifies the original Fari v0 signed stream format.
	ProtocolV0 = "fari/stream/v0"
	// ProtocolV1 identifies the scaled Fari 2 signed stream format.
	ProtocolV1 = "fari/stream/v1"
)

func limitsForProtocol(proto string) (limits.Limits, error) {
	switch proto {
	case ProtocolV0:
		return limits.V0, nil
	case ProtocolV1:
		return limits.V1, nil
	default:
		return limits.Limits{}, errors.New("unknown Fari stream protocol")
	}
}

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
	if len(s) != size {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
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
	protocol string
	graph    *decision.Graph
	ledger   string
	author   map[string]string
	seq      int
	last     string
	Checker
}

func newReplica(call, bundle string, a, b nex.Public) (*replica, error) {
	return newReplicaWithProtocol(ProtocolV0, call, bundle, a, b)
}

func newReplicaWithProtocol(proto, call, bundle string, a, b nex.Public) (*replica, error) {
	lim, err := limitsForProtocol(proto)
	if err != nil {
		return nil, err
	}
	ledger := nex.Hash([]string{proto, call, bundle, a.ID(), b.ID()})
	g, err := decision.New(ledger, []nex.Public{a, b})
	if err != nil {
		return nil, err
	}
	return &replica{
		protocol: proto,
		graph:    g,
		ledger:   ledger,
		author:   map[string]string{"a": a.ID(), "b": b.ID()},
		Checker:  Checker{lim: lim},
	}, nil
}

func (r *replica) effectiveProtocol() string {
	if r.protocol == "" {
		return ProtocolV0
	}
	return r.protocol
}

func (r *replica) record(t turn) decision.Record {
	author := r.author[t.From]
	rec := decision.Record{
		Ledger: r.ledger, Author: author, Scope: nex.Hash([]string{r.effectiveProtocol(), t.From}),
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
	r.advance(r.last, t.From, t.Kind, len(t.Tokens), t.ReplyTo)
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
	if len(data) > r.bounds().EnvelopeBytes {
		return receipt{}, errors.New("oversized Fari envelope")
	}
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
