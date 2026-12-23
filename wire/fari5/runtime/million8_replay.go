package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/media"
)

// Replay8Event represents one deterministic Million8 event in a Replay8 JSON trace.
type Replay8Event struct {
	Op, Track  string
	Sample     *ObsSample
	Epoch, Seq uint64
	Through    int64
	Interval   media.Interval
	ElapsedMS  uint64
}

// Replay8 executes a bounded, deterministic JSON trace of Million8 observation
// events (observe8, gap, advance, cancel) against open without wall-clock races.
func Replay8(in io.Reader, out io.Writer, open func(ObsBinding) (*ObsSession, error)) error {
	if in == nil || out == nil || open == nil {
		return fmt.Errorf("M8-REPLAY: invalid replay arguments")
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit || !utf8.Valid(data) {
		return fmt.Errorf("M8-REPLAY: expected up to 4 MiB of UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var trace struct {
		Binding ObsBinding
		Events  []Replay8Event
	}
	if err := dec.Decode(&trace); err != nil {
		return fmt.Errorf("M8-REPLAY: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF || len(trace.Events) > 16384 {
		return fmt.Errorf("M8-REPLAY: expected one trace of at most 16384 events")
	}
	trace.Binding.replay = true
	s, err := open(trace.Binding)
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("M8-REPLAY: open returned nil session")
	}
	defer s.Cancel()
	enc := json.NewEncoder(out)
	var r Reply
	var elapsed uint64
	for i, e := range trace.Events {
		if e.ElapsedMS < elapsed {
			return fmt.Errorf("M8-REPLAY: event %d moved time backwards", i)
		}
		elapsed = e.ElapsedMS
		if elapsed >= s.contract.DeadlineMS {
			e.Op = "cancel"
		}
		switch e.Op {
		case "observe8":
			if e.Sample == nil {
				return fmt.Errorf("M8-REPLAY: event %d needs a sample", i)
			}
			r, err = s.Observe8(e.Track, *e.Sample)
		case "gap":
			r, err = s.Gap(e.Track, e.Epoch, e.Seq, e.Interval)
		case "advance":
			r, err = s.Advance(e.Track, e.Epoch, e.Through)
		case "cancel":
			r, err = s.Cancel()
		default:
			return fmt.Errorf("M8-REPLAY: invalid event %d", i)
		}
		if err != nil {
			return fmt.Errorf("M8-REPLAY: event %d: %w", i, err)
		}
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	switch r.Status {
	case "final", "abstain", "cancelled":
		return nil
	default:
		return fmt.Errorf("M8-REPLAY: unfinished conversation")
	}
}
