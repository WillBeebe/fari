package spectral

import (
	"github.com/WillBeebe/fari/wire/internal/mediasegment"
	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/nexum/v3/nex"
)

// MaxTurns bounds the transcript retained by each endpoint.
const MaxTurns = 512

// ErrClosed indicates an exhausted, interrupted or previously failed segment.
var ErrClosed = mediasegment.ErrClosed

// Sender signs one word per turn. Copies share state. The zero value is closed.
type Sender struct{ tx *mediasegment.Segment }

// Receiver verifies the sender's words in order. Copies share state.
// The zero value is closed.
type Receiver struct{ rx *mediasegment.Segment }

// NewSender starts a one-way segment. Both peers must independently pin the
// same ordered identities and agree on a fresh, never-reused call ID before
// each segment. Reuse across restarts cannot be detected by this endpoint.
func NewSender(callID string, sender, receiver nex.Public) (*Sender, error) {
	s, err := mediasegment.New(callID, Bundle, sender, receiver, MaxTurns)
	if err != nil {
		return nil, err
	}
	return &Sender{tx: s}, nil
}

// NewReceiver starts the opposite endpoint with the same pins as NewSender.
// Never derive those pins or the call ID from an incoming observation.
func NewReceiver(callID string, sender, receiver nex.Public) (*Receiver, error) {
	s, err := mediasegment.New(callID, Bundle, sender, receiver, MaxTurns)
	if err != nil {
		return nil, err
	}
	return &Receiver{rx: s}, nil
}

// Sign admits a word locally. Serialize signing and delivery in hop order
// over a private authenticated channel. Any error retires this segment.
// If delivery is uncertain, close both endpoints and start a fresh segment.
func (s *Sender) Sign(key nex.Identity, w million.Word) ([]byte, error) {
	if s == nil {
		return nil, ErrClosed
	}
	var raw [1][]byte
	if err := s.tx.Sign(key, []million.Word{w}, raw[:]); err != nil {
		return nil, err
	}
	return raw[0], nil
}

// Open verifies exactly one unreferenced say turn. Any error retires this
// segment. Discard the returned word on error, since zero is a valid word.
func (r *Receiver) Open(raw []byte) (million.Word, error) {
	if r == nil {
		return million.Word{}, ErrClosed
	}
	var w [1]million.Word
	if err := r.rx.Open([][]byte{raw}, w[:]); err != nil {
		return million.Word{}, err
	}
	return w[0], nil
}

// Close retires this sender and all copies. Repeated calls are safe.
func (s *Sender) Close() {
	if s != nil {
		s.tx.Close()
	}
}

// Close retires this receiver and all copies. Repeated calls are safe.
func (r *Receiver) Close() {
	if r != nil {
		r.rx.Close()
	}
}
