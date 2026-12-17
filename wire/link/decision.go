package link

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"

	"github.com/WillBeebe/fari/wire/internal/transcript"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/nexum/v3/decision"
	"github.com/WillBeebe/nexum/v3/nex"
)

const (
	// ProtocolV0 identifies the original Fari v0 signed stream format.
	ProtocolV0 = limits.ProtocolV0
	// ProtocolV1 identifies the scaled Fari 2 signed stream format.
	ProtocolV1 = limits.ProtocolV1
)

func limitsPtrForProtocol(proto string) (*limits.Limits, error) {
	switch proto {
	case ProtocolV0:
		return &limits.V0, nil
	case ProtocolV1:
		return &limits.V1, nil
	default:
		return nil, errors.New("unknown Fari stream protocol")
	}
}

func limitsForProtocol(proto string) (limits.Limits, error) {
	lim, err := limitsPtrForProtocol(proto)
	if err != nil {
		return limits.Limits{}, err
	}
	return *lim, nil
}

type token uint16

// The default JSON decoder silently converts a null array element to zero.
func (t *token) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseUint(string(b), 10, 16)
	*t = token(n)
	return err
}

type turn = transcript.Turn[token]

func isHex(s string, size int) bool {
	if len(s) != size || size&1 != 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c-'0' > 9 && (c|0x20)-'a' > 5 {
			return false
		}
	}
	return true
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
	if _, err := limitsPtrForProtocol(proto); err != nil {
		return nil, err
	}
	var checker Checker
	if proto == ProtocolV1 {
		checker = NewCheckerV1()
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
		Checker:  checker,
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
	return t.Record(r.effectiveProtocol(), r.ledger, author, r.graph.Head(author), r.last, r.seq+1)
}

func (r *replica) admit(n decision.Node, t turn) error {
	id, err := t.Admit(&r.Checker, r.graph, n)
	if err != nil {
		return err
	}
	r.seq++
	r.last = id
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
	raw, err := json.Marshal(envelope{t, r.seq + 1, n.Signature})
	if err != nil {
		return nil, err
	}
	if len(raw) > r.Limits().EnvelopeBytes {
		return nil, errors.New("oversized Fari envelope")
	}
	if err := r.admit(n, t); err != nil {
		return nil, err
	}
	return raw, nil
}

func (r *replica) open(from string, data []byte) (receipt, error) {
	if len(data) > r.Limits().EnvelopeBytes {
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
