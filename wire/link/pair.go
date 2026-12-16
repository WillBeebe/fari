// Package link carries Fari frames over a disposable pair of local Comlink
// handsets and verifies each turn against both Nexum replicas.
package link

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/internal/handset"
	"github.com/WillBeebe/nexum/v3/circuit"
	"github.com/WillBeebe/nexum/v3/nex"
)

type peer struct {
	phone  *handset.Phone
	events chan handset.Event
	key    nex.Identity
	*replica
}

func number(name string) string { return "mother00" + strings.Repeat(name, 120) }

func connect(ctx context.Context, dir string, issuer circuit.Identity, self, other string) (*peer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id, err := circuit.NewIdentity()
	if err != nil {
		return nil, err
	}
	pub, err := id.Public()
	if err != nil {
		return nil, err
	}
	cred, err := circuit.Mint(issuer, number(self), pub)
	if err != nil {
		return nil, err
	}
	cfg := handset.Config{
		Identity: id, Credential: cred,
		Roots: map[string]string{"mother00": base64.StdEncoding.EncodeToString(cred.Mother)},
		Local: &handset.LocalConfig{Dir: dir, Peers: []string{number(other)}, Only: true},
	}
	key, err := nex.NewIdentity() // Decision key separate from disposable handset.
	if err != nil {
		return nil, err
	}
	p := &peer{key: key, events: make(chan handset.Event, 8)}
	p.phone, err = handset.Connect(ctx, cfg, "", "", "", func(e handset.Event) {
		select {
		case p.events <- e:
		case <-ctx.Done():
		}
	})
	return p, err
}

func (p *peer) receive(ctx context.Context, call, kind, from string) (handset.Event, error) {
	select {
	case e := <-p.events:
		if e.Call != call || e.Type != kind || e.Packet.From != number(from) {
			return handset.Event{}, errors.New("unexpected handset event")
		}
		return e, nil
	case <-ctx.Done():
		return handset.Event{}, ctx.Err()
	}
}

func pair(parent context.Context, proto string, a, b *peer, bundle string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	call, err := a.phone.Dial(ctx, number("b"))
	if err != nil {
		return "", err
	}
	if _, err := b.receive(ctx, call, "ring", "a"); err != nil {
		return "", err
	}
	if err := b.phone.Act(ctx, call, "answer", ""); err != nil {
		return "", err
	}
	if _, err := a.receive(ctx, call, "answer", "b"); err != nil {
		return "", err
	}
	ap, err := a.key.Public()
	if err != nil {
		return "", err
	}
	bp, err := b.key.Public()
	if err != nil {
		return "", err
	}
	for _, p := range []*peer{a, b} {
		p.replica, err = newReplicaWithProtocol(proto, call, bundle, ap, bp)
		if err != nil {
			return "", err
		}
	}
	return call, nil
}

func transfer(parent context.Context, call string, sender, receiver *peer, t turn) (receipt, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	raw, err := sender.sign(t, sender.key)
	if err != nil {
		return receipt{}, err
	}
	if err := sender.phone.Act(ctx, call, "say", string(raw)); err != nil {
		return receipt{}, err
	}
	event, err := receiver.receive(ctx, call, "say", t.From)
	if err != nil {
		return receipt{}, err
	}
	out, err := receiver.open(t.From, []byte(event.Text))
	if err != nil {
		return receipt{}, err
	}
	if out.Root != sender.graph.Root() || out.ID != sender.last {
		return receipt{}, errors.New("replicas diverged")
	}
	// The handset clears Body before notifying us. Estimate compact packet
	// size using the pinned circuit format (12-byte nonce, 16-byte tag).
	// A base64 field has the same encoded length for any bytes of that size.
	out.SealedBytes = out.Bytes + 12 + 16
	event.Packet.Body = make([]byte, out.SealedBytes)
	encoded, err := json.Marshal(event.Packet)
	if err != nil {
		return receipt{}, err
	}
	out.PacketBytes = len(encoded)
	return out, nil
}

// Pair exists only during the callback passed to WithPair. Sends are serialized.
type Pair struct{ s *session }

type session struct {
	ctx    context.Context
	lim    limits.Limits
	mu     sync.Mutex
	closed bool
	call   string
	a, b   *peer
	parts  map[string][]uint16
}

// WithPair binds a disposable fari/stream/v0 conversation to a SHA-256 digest in
// hex. It closes both handsets and removes their sockets when fn returns.
func WithPair(bundle string, fn func(*Pair) error) error {
	return WithPairContext(context.Background(), bundle, fn)
}

// WithPairV1 binds a disposable fari/stream/v1 conversation to a SHA-256 digest in hex.
func WithPairV1(bundle string, fn func(*Pair) error) error {
	return WithPairContextV1(context.Background(), bundle, fn)
}

// WithPairContext bounds the handshake and every transfer by ctx and the
// existing per-operation timeout under fari/stream/v0. The callback must honor
// ctx while working between sends. Cancellation never retries an uncertain delivery.
func WithPairContext(ctx context.Context, bundle string, fn func(*Pair) error) error {
	return withPairContext(ctx, ProtocolV0, bundle, fn)
}

// WithPairContextV1 is the Fari 2 / fari/stream/v1 variant of WithPairContext.
func WithPairContextV1(ctx context.Context, bundle string, fn func(*Pair) error) error {
	return withPairContext(ctx, ProtocolV1, bundle, fn)
}

func withPairContext(ctx context.Context, proto, bundle string, fn func(*Pair) error) error {
	lim, err := limitsForProtocol(proto)
	if err != nil {
		return err
	}
	if ctx == nil {
		return errors.New("missing pair context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn == nil {
		return errors.New("missing pair callback")
	}
	if !isHex(bundle, 64) {
		return errors.New("-bundle requires a SHA-256 hex digest")
	}
	// Keep Unix socket paths short even when TMPDIR is long on macOS.
	dir, err := os.MkdirTemp("/tmp", "fari-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	issuer, err := circuit.NewIdentity()
	if err != nil {
		return err
	}
	pairErr := func(err error) error {
		if stopped := ctx.Err(); stopped != nil {
			return stopped
		}
		return err
	}
	a, err := connect(ctx, dir, issuer, "a", "b")
	if err != nil {
		return pairErr(err)
	}
	defer a.phone.Close()
	b, err := connect(ctx, dir, issuer, "b", "a")
	if err != nil {
		return pairErr(err)
	}
	defer b.phone.Close()
	call, err := pair(ctx, proto, a, b, bundle)
	if err != nil {
		return pairErr(err)
	}
	s := &session{ctx: ctx, lim: lim, call: call, a: a, b: b, parts: make(map[string][]uint16)}
	defer func() {
		s.mu.Lock()
		s.closed = true
		s.a, s.b = nil, nil
		s.ctx = nil
		s.parts = nil
		s.mu.Unlock()
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fn(&Pair{s}); err != nil {
		return err
	}
	return ctx.Err()
}

// Receipt is the receiver's verified view. Part tokens are provisional.
// For an end, Tokens includes all preceding parts of the same stream.
type Receipt struct {
	ID, Root, From, Kind, ReplyTo string
	Seq                           int
	Tokens                        []uint16
}

// Send delivers one frame from "a" or "b". Omit a reference with "".
// A local grammar rejection is recoverable. Once a delivery is uncertain,
// this pair refuses further sends.
func (p *Pair) Send(from, kind string, tokens []uint16, replyTo string) (Receipt, error) {
	if p == nil || p.s == nil {
		return Receipt{}, errors.New("closed circuit")
	}
	maxTokens := p.s.lim.FrameSymbols
	if maxTokens == 0 {
		maxTokens = limits.V0.FrameSymbols
	}
	if len(tokens) > maxTokens {
		return Receipt{}, errors.New("invalid frame")
	}
	var salt [16]byte
	rand.Read(salt[:])
	t := turn{
		From: from, Kind: kind, ReplyTo: replyTo,
		Salt: hex.EncodeToString(salt[:]), Tokens: make([]token, len(tokens)),
	}
	for i, v := range tokens {
		t.Tokens[i] = token(v)
	}
	s := p.s
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.deliver(t)
	if err != nil {
		return Receipt{}, err
	}
	out := Receipt{
		ID: r.ID, Root: r.Root, From: r.From, Kind: r.Kind, ReplyTo: r.ReplyTo,
		Seq: r.Seq, Tokens: make([]uint16, len(r.Tokens)),
	}
	for i, v := range r.Tokens {
		out.Tokens[i] = uint16(v)
	}
	switch r.Kind {
	case "part":
		// Returning the part must not give the caller access to later assembly.
		s.parts[r.From] = append(s.parts[r.From], out.Tokens...)
	case "end":
		out.Tokens = append(s.parts[r.From], out.Tokens...)
		delete(s.parts, r.From)
	case "cancel":
		delete(s.parts, r.From)
	}
	return out, nil
}

// The caller holds mu or owns the session exclusively (Bridge).
func (s *session) deliver(t turn) (receipt, error) {
	if s.closed {
		return receipt{}, errors.New("closed circuit")
	}
	if err := s.ctx.Err(); err != nil {
		return receipt{}, err
	}
	sender, receiver := s.a, s.b
	if t.From == "b" {
		sender, receiver = s.b, s.a
	}
	if err := sender.check(t); err != nil {
		return receipt{}, err
	}
	r, err := transfer(s.ctx, s.call, sender, receiver, t)
	if stopped := s.ctx.Err(); stopped != nil {
		s.closed = true
		return receipt{}, stopped
	}
	if err != nil {
		s.closed = true
	}
	return r, err
}
