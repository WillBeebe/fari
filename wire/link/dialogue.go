package link

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/WillBeebe/nexum/v3/nex"
)

// Dialogue is one endpoint of one signed request and its signed reply.
// The caller transports the wire envelopes on an authenticated channel.
// Copies share the same two turns. Any rejected operation ends the exchange.
type Dialogue struct{ state *dialogueState }

type dialogueState struct {
	mu       sync.Mutex
	caller   bool
	self     nex.Identity
	next     *replica
	alphabet token
}

// NewDialogue pins both actors in caller/callee order under fari/stream/v0.
// The application must bind a fresh transfer ID, actor names and ticket into
// the shared digest. This two-turn replica alone cannot detect reuse across
// separate restarts.
func NewDialogue(binding string, caller bool, self nex.Identity, peer nex.Public) (*Dialogue, error) {
	return newDialogue(ProtocolV0, binding, caller, self, peer, 16)
}

// NewDialogueV1 pins both actors in caller/callee order under fari/stream/v1.
func NewDialogueV1(binding string, caller bool, self nex.Identity, peer nex.Public) (*Dialogue, error) {
	return newDialogue(ProtocolV1, binding, caller, self, peer, 16)
}

// NewDialogue64 uses the Fari 3 alphabet over the scaled v1 transport.
// Its independent dialogue domain keeps even narrow turns version-bound.
func NewDialogue64(binding string, caller bool, self nex.Identity, peer nex.Public) (*Dialogue, error) {
	return newDialogue(ProtocolV1, binding, caller, self, peer, 64)
}

func newDialogue(proto, binding string, caller bool, self nex.Identity, peer nex.Public, alphabet token) (*Dialogue, error) {
	if !isHex(binding, 64) || binding != strings.ToLower(binding) {
		return nil, errors.New("expected a lowercase SHA-256 dialogue binding")
	}
	local, err := self.Public()
	if err != nil {
		return nil, err
	}
	if peer.Validate() != nil || bytes.Equal(peer.Signing, make([]byte, ed25519.PublicKeySize)) {
		return nil, errors.New("invalid dialogue peer")
	}
	a, b := local, peer
	if !caller {
		a, b = b, a
	}
	domain := "fari/dialogue/1"
	if alphabet == 64 {
		domain = "fari/dialogue/64"
	}
	call := nex.Hash([]string{domain, binding})
	replica, err := newReplicaWithProtocol(proto, call, binding, a, b)
	if err != nil {
		return nil, err
	}
	key := nex.Identity{Signing: slices.Clone(self.Signing), Encryption: slices.Clone(self.Encryption)}
	return &Dialogue{state: &dialogueState{caller: caller, self: key, next: replica, alphabet: alphabet}}, nil
}

// Close wipes any remaining private signing key material and retires the dialogue.
func (d *Dialogue) close() {
	if d == nil || d.state == nil {
		return
	}
	s := d.state
	s.mu.Lock()
	clear(s.self.Signing)
	clear(s.self.Encryption)
	s.next = nil
	s.mu.Unlock()
}

// Sign opens the request on side a or replies to the verified request on b.
// The receipt records local admission. Delivery still requires peer verification.
func (d *Dialogue) Sign(kind string, tokens []uint16) ([]byte, Receipt, error) {
	return d.step(true, kind, tokens, nil)
}

// Receive verifies the opposite actor's signature and the exact shared prefix.
func (d *Dialogue) Receive(wire []byte) (Receipt, error) {
	_, r, err := d.step(false, "", nil, wire)
	return r, err
}

func dialogueTurn(t turn, from, previous string, maxTokens int, alphabet token) bool {
	if t.From != from || t.ReplyTo != previous || t.Tokens == nil || len(t.Tokens) > maxTokens {
		return false
	}
	for _, symbol := range t.Tokens {
		if symbol >= alphabet {
			return false
		}
	}
	if from == "a" {
		return len(t.Tokens) > 0 && (t.Kind == "say" || t.Kind == "teach")
	}
	return t.Kind == "echo" || t.Kind == "refer" || t.Kind == "which"
}

var errDialogue = errors.New("invalid or consumed dialogue turn")

func (d *Dialogue) step(sign bool, kind string, tokens []uint16, wire []byte) ([]byte, Receipt, error) {
	if d == nil || d.state == nil {
		return nil, Receipt{}, errDialogue
	}
	s := d.state
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.next
	if r == nil {
		return nil, Receipt{}, errDialogue
	}
	// Consume the turn up front. Only a successfully admitted request
	// reopens the replica for its one permitted response.
	s.next = nil
	defer func() {
		if sign || s.next == nil {
			clear(s.self.Signing)
			clear(s.self.Encryption)
		}
	}()
	request := r.seq == 0
	if (s.caller == request) != sign {
		return nil, Receipt{}, errDialogue
	}
	from := "a"
	if !request {
		from = "b"
	}
	lim := r.Limits()
	var t turn
	if sign {
		if len(tokens) > lim.FrameSymbols {
			return nil, Receipt{}, errDialogue
		}
		t = turn{From: from, Kind: kind, ReplyTo: r.last, Tokens: make([]token, len(tokens))}
		for i, symbol := range tokens {
			t.Tokens[i] = token(symbol)
		}
		if !dialogueTurn(t, from, r.last, lim.FrameSymbols, s.alphabet) {
			return nil, Receipt{}, errDialogue
		}
		var salt [16]byte
		rand.Read(salt[:])
		t.Salt = hex.EncodeToString(salt[:])
		var err error
		wire, err = r.sign(t, s.self)
		if err != nil {
			return nil, Receipt{}, err
		}
	} else {
		// Reject oversized payloads before JSON parsing (2 KiB for v0, 32 KiB for v1).
		if len(wire) > lim.EnvelopeBytes {
			return nil, Receipt{}, errDialogue
		}
		var e envelope
		if decode(wire, &e) != nil || !dialogueTurn(e.turn, from, r.last, lim.FrameSymbols, s.alphabet) {
			return nil, Receipt{}, errDialogue
		}
		received, err := r.open(from, wire)
		if err != nil {
			return nil, Receipt{}, err
		}
		t = received.turn
	}
	out := Receipt{ID: r.last, Root: r.graph.Root(), From: t.From, Kind: t.Kind, ReplyTo: t.ReplyTo, Seq: r.seq, Tokens: make([]uint16, len(t.Tokens))}
	for i, symbol := range t.Tokens {
		out.Tokens[i] = uint16(symbol)
	}
	if request {
		s.next = r
	}
	return wire, out, nil
}
