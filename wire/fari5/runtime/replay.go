package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/media"
)

type ReplayEvent struct {
	Op, Track   string
	Measurement *media.Measurement
	Epoch, Seq  uint64
	Through     int64
	Interval    media.Interval
	ElapsedMS   uint64
}

// Replay accepts simulated measurements only. No codec, worker or
// external action is invoked. A trace must finish or cancel the window.
func Replay(in io.Reader, out io.Writer, open func(Binding) (*Session, error)) error {
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit || !utf8.Valid(data) {
		return fmt.Errorf("F5-REPLAY: expected up to 4 MiB of UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var trace struct {
		Binding Binding
		Events  []ReplayEvent
	}
	if err := dec.Decode(&trace); err != nil {
		return fmt.Errorf("F5-REPLAY: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF || len(trace.Events) > 16384 {
		return fmt.Errorf("F5-REPLAY: expected one trace of at most 16384 events")
	}
	trace.Binding.replay = true
	s, err := open(trace.Binding)
	if err != nil {
		return err
	}
	defer s.Cancel()
	enc := json.NewEncoder(out)
	var r Reply
	var elapsed uint64
	for i, e := range trace.Events {
		if e.ElapsedMS < elapsed {
			return fmt.Errorf("F5-REPLAY: event %d moved time backwards", i)
		}
		elapsed = e.ElapsedMS
		// Wall-clock speed and output backpressure must never decide a replay.
		if elapsed >= s.contract.DeadlineMS {
			e.Op = "cancel"
		}
		switch e.Op {
		case "observe":
			if e.Measurement == nil {
				return fmt.Errorf("F5-REPLAY: event %d needs a measurement", i)
			}
			r, err = s.Observe(e.Track, *e.Measurement)
		case "gap":
			r, err = s.Gap(e.Track, e.Epoch, e.Seq, e.Interval)
		case "advance":
			r, err = s.Advance(e.Track, e.Epoch, e.Through)
		case "cancel":
			r, err = s.Cancel()
		default:
			return fmt.Errorf("F5-REPLAY: invalid event %d", i)
		}
		if err != nil {
			return fmt.Errorf("F5-REPLAY: event %d: %w", i, err)
		}
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	switch r.Status {
	case "final", "abstain", "cancelled":
		return nil
	default:
		return fmt.Errorf("F5-REPLAY: unfinished conversation")
	}
}
