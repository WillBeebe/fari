package picture

import (
	"github.com/WillBeebe/fari/wire/internal/mediasegment"
	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/nexum/v3/nex"
)

// Words holds the 144 tile descriptions of one frame in schema order.
type Words = [144]million.Word

// MaxFrames bounds each endpoint to 128 signed turns.
const MaxFrames = 64

// ErrClosed indicates an exhausted, interrupted or previously failed segment.
var ErrClosed = mediasegment.ErrClosed

// Sender signs two ordered turns per frame. Copies share state.
// The zero value is closed.
type Sender struct{ tx *mediasegment.Segment }

// Receiver only releases complete frames. Copies share state.
// The zero value is closed.
type Receiver struct{ rx *mediasegment.Segment }

// NewSender pins the ordered peers and the picture schema. Agree on a fresh
// call ID before every segment. This endpoint cannot detect ID reuse across
// restarts. A new segment always begins at a frame boundary.
func NewSender(callID string, sender, receiver nex.Public) (*Sender, error) {
	s, err := mediasegment.New(callID, Bundle, sender, receiver, MaxFrames)
	if err != nil {
		return nil, err
	}
	return &Sender{tx: s}, nil
}

// NewReceiver uses the same trusted configuration as NewSender. Never
// derive these pins or the call ID from an incoming frame.
func NewReceiver(callID string, sender, receiver nex.Public) (*Receiver, error) {
	s, err := mediasegment.New(callID, Bundle, sender, receiver, MaxFrames)
	if err != nil {
		return nil, err
	}
	return &Receiver{rx: s}, nil
}

// Sign returns two consecutive say envelopes of 72 tile words each. Send
// both in order over a private authenticated channel. If delivery is uncertain,
// close both endpoints and start a fresh segment. Errors retire the segment.
func (s *Sender) Sign(key nex.Identity, frame Words) ([2][]byte, error) {
	if s == nil {
		return [2][]byte{}, ErrClosed
	}
	var raw [2][]byte
	if err := s.tx.Sign(key, frame[:], raw[:]); err != nil {
		return [2][]byte{}, err
	}
	return raw, nil
}

// Open verifies both turns and every tile before returning the frame. Any
// error discards the entire frame and retires the segment.
func (r *Receiver) Open(raw [2][]byte) (Words, error) {
	if r == nil {
		return Words{}, ErrClosed
	}
	var w Words
	if err := r.rx.Open(raw[:], w[:]); err != nil {
		return Words{}, err
	}
	return w, nil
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
