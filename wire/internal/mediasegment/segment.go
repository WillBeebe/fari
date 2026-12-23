// Package mediasegment provides ordered, one-way, bounded Fari/v1 sessions.
// The media packages fix the vocabulary, observation dimensions and lifetime.
package mediasegment

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"sync"

	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

var ErrClosed = errors.New("media: segment closed")

// Segment is shared by copies of one endpoint. Never copy a Segment.
type Segment struct {
	mu        sync.Mutex
	next      *stream.Stream
	sender    string
	remaining int
}

// New pins an ordered pair for at most limit observations.
func New(callID, bundle string, sender, receiver nex.Public, limit int) (*Segment, error) {
	if limit < 1 {
		return nil, errors.New("media: invalid segment size")
	}
	for _, peer := range []nex.Public{sender, receiver} {
		if peer.Validate() != nil || bytes.Equal(peer.Signing, make([]byte, ed25519.PublicKeySize)) {
			return nil, errors.New("media: invalid peer")
		}
	}
	st, err := stream.NewV1(callID, bundle, sender, receiver)
	if err != nil {
		return nil, err
	}
	return &Segment{next: st, sender: sender.ID(), remaining: limit}, nil
}

// step serializes complete observations, including all turns and application
// checks. A rejected second turn must also retire the first turn's transcript.
func (s *Segment) step(words []million.Word, raw [][]byte, turn func([]million.Word, *[]byte) error) error {
	if s == nil {
		return ErrClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.next == nil {
		return ErrClosed
	}
	if len(raw) == 0 || len(words) == 0 || len(words)%len(raw) != 0 {
		s.next = nil
		return errors.New("media: invalid observation size")
	}
	n := len(words) / len(raw)
	for i := range raw {
		if err := turn(words[i*n:(i+1)*n], &raw[i]); err != nil {
			s.next = nil
			return err
		}
	}
	s.remaining--
	if s.remaining == 0 {
		s.next = nil
	}
	return nil
}

// Sign writes ordered envelopes to private scratch space. Discard it on error.
func (s *Segment) Sign(key nex.Identity, words []million.Word, raw [][]byte) error {
	return s.step(words, raw, func(part []million.Word, out *[]byte) error {
		packed := make([]byte, 0, len(part)*million.Size)
		for _, w := range part {
			b, err := w.Pack()
			if err != nil {
				return err
			}
			packed = append(packed, b[:]...)
		}
		msg, _, err := s.next.SignAs(s.sender, key, "say", spelling.BytesToNibbles(packed), "")
		if err != nil {
			return err
		}
		*out = msg
		return nil
	})
}

// Open decodes into private scratch space. Only a successful return authorizes
// release of any of these words to the calling application.
func (s *Segment) Open(raw [][]byte, words []million.Word) error {
	return s.step(words, raw, func(part []million.Word, in *[]byte) error {
		f, err := s.next.Open(s.sender, *in)
		if err != nil {
			return err
		}
		if f.Kind != "say" || f.ReplyTo != "" || len(f.Tokens) != len(part)*million.Tokens {
			return errors.New("media: invalid observation turn")
		}
		b, err := spelling.NibblesToBytes(f.Tokens)
		if err != nil {
			return err
		}
		for i := range part {
			part[i], err = million.Unpack(b[i*million.Size : (i+1)*million.Size])
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// Close retires the transcript, including when delivery is uncertain.
func (s *Segment) Close() {
	if s != nil {
		s.mu.Lock()
		s.next = nil
		s.mu.Unlock()
	}
}
