// Package observation experiments with a bounded audiovisual question.
// The host owns raw media. Only measurements cross the actor mailbox.
package observation

import (
	"context"
	"errors"
	"image"
	"image/color"
	"strings"
	"unicode/utf8"

	policy "github.com/WillBeebe/fari/wire/internal/observation/internal/mediapolicy"
)

// Event is an immutable measurement. Epoch identifies one 40 ms observation.
// Slot zero covers the first 20 ms, slot one the second, on a shared source
// clock. The producer supplies the alignment, independently of delivery time.
type Event = policy.Event

// SourceSHA256 pins each replay to the actor that produced the Go library.
const SourceSHA256 = policy.SourceSHA256

// Measurement is the language-independent input to a replay. The tag names
// come from the Lane choice. All timestamps are relative to the same epoch.
type Measurement struct {
	Epoch   uint64 `json:"epoch"`
	Seq     uint64 `json:"seq"`
	Level   uint64 `json:"level"`
	Lane    string `json:"lane"`
	Cue     string `json:"cue"`
	Invalid bool   `json:"invalid"`
}

// Trace captures a concrete delivery order. Each replay starts a fresh actor.
type Trace struct {
	Epoch  uint64        `json:"epoch"`
	Events []Measurement `json:"events"`
}

var lanes = map[string]policy.Lane{
	"Cue": policy.LaneCue, "Still": policy.LaneStill, "Video": policy.LaneVideo,
	"Audio": policy.LaneAudio, "Seal": policy.LaneSeal, "Stop": policy.LaneStop,
}

func FromMeasurement(m Measurement) (Event, error) {
	lane, ok := lanes[m.Lane]
	if !ok {
		return Event{}, errors.New("unknown measurement lane")
	}
	return policy.NewEvent(m.Epoch, m.Seq, m.Level, lane, !m.Invalid, m.Cue)
}

// MeasurementOf records the same typed value sent to the live actor.
func MeasurementOf(e Event) Measurement {
	m := Measurement{Epoch: e.Epoch(), Seq: e.Seq(), Level: e.Level(), Invalid: !e.Valid(), Cue: e.Cue()}
	for name, lane := range lanes {
		if lane == e.Lane() {
			m.Lane = name
			break
		}
	}
	return m
}

func sample(epoch, seq uint64, lane policy.Lane, valid bool, level uint64, cue string) Event {
	// Host constructors already bound every field. A zero Event fails
	// actor admission if a later schema change breaks that invariant.
	e, _ := policy.NewEvent(epoch, seq, level, lane, valid, cue)
	return e
}

// Cue accepts at most 48 bytes of UTF-8. Unknown words yield an unclear verdict.
func Cue(epoch uint64, text string) Event {
	if len(text) > 48 || !utf8.ValidString(text) {
		return sample(epoch, 0, policy.LaneCue, false, 0, "")
	}
	return sample(epoch, 0, policy.LaneCue, true, 0, strings.Clone(text))
}

// Still gives the reference brightness for the flash.
func Still(epoch uint64, src image.Image) Event {
	return luminance(epoch, 0, policy.LaneStill, src)
}

// Video samples one ordered frame. Both image inputs are at most 64×64.
func Video(epoch, slot uint64, src image.Image) Event {
	return luminance(epoch, slot, policy.LaneVideo, src)
}

func luminance(epoch, slot uint64, lane policy.Lane, src image.Image) Event {
	e := sample(epoch, slot, lane, false, 0, "")
	if src == nil {
		return e
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if b.Empty() || w < 1 || w > 64 || h < 1 || h > 64 {
		return e
	}
	var sum uint64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			sum += uint64(color.GrayModel.Convert(src.At(x, y)).(color.Gray).Y)
		}
	}
	return sample(epoch, slot, lane, true, sum/uint64(w*h), "")
}

// AudioBlock is the Fari-declared layout of one 20 ms slot.
type AudioBlock = policy.AudioBlock

// Pin the host decoder independently. Changing only the PCM rate is an
// incompatible change even when the generated array shape stays identical.
var _ struct {
	Frames [320][1]int16 `fari:"pcm,16000"`
} = AudioBlock{}

// Audio accepts a dynamic mono PCM16 input at 16 kHz.
func Audio(epoch, slot uint64, samples []int16) Event {
	var block AudioBlock
	if len(samples) != len(block.Frames) {
		return sample(epoch, slot, policy.LaneAudio, false, 0, "")
	}
	for i, sample := range samples {
		block.Frames[i][0] = sample
	}
	return MeasureAudio(epoch, slot, block)
}

// MeasureAudio keeps the raw block on the producer side of the mailbox.
func MeasureAudio(epoch, slot uint64, block AudioBlock) Event {
	var sum uint64
	for _, frame := range block.Frames {
		v := int32(frame[0])
		if v < 0 {
			v = -v
		}
		sum += uint64(v)
	}
	return sample(epoch, slot, policy.LaneAudio, true, sum/uint64(len(block.Frames)), "")
}

func End(epoch uint64) Event    { return sample(epoch, 0, policy.LaneSeal, true, 0, "") }
func Cancel(epoch uint64) Event { return sample(epoch, 0, policy.LaneStop, true, 0, "") }

// Report corresponds to an event in receive order. Only a complete end
// fence can produce a verdict. Err denotes a policy or adapter failure.
type Report struct {
	State, Verdict string
	Err            error
}

// Open starts a single owner with a two-event mailbox. Senders block when
// full. Drain reports concurrently, close the input after the last send,
// and select on ctx.Done when sending. Closing never implies End. Cancel
// retires the epoch, while cancelling ctx stops the owner, even if blocked.
func Open(ctx context.Context, epoch uint64) (chan<- Event, <-chan Report) {
	return policy.OpenActor(ctx, epoch, func(reply policy.Reply, err error) Report {
		if errors.Is(err, policy.ErrInvalidEvent) {
			return Report{State: "invalid"}
		}
		return Report{State: reply.Status(), Verdict: reply.Verdict(), Err: err}
	})
}
