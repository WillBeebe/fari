package score

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"slices"

	"github.com/WillBeebe/fari/wire/limits"
)

// Event is one operation as recorded by the executing program.
type Event struct {
	Kind   string
	Fields []string
}

const maxEvents = 1 << 20
const maxEventFields = 1 << 16

// Performance starts with the complete source in acoustic notation, then the
// actual execution in the same alphabet and the sustained handset/choir score.
// Source, inputs and results can be recovered. Keep recordings private.
type Performance struct {
	source  string
	events  []Event
	cadence []uint16
}

func NewPerformance(source string) *Performance { return &Performance{source: source} }

// Event records one deterministic, length-delimited instruction and its values.
// Do not supply random receipt IDs, signature salts or session roots.
func (p *Performance) Event(kind string, fields ...string) {
	p.events = append(p.events, Event{kind, slices.Clone(fields)})
}

// walk uses one spelling for the size pass and the streaming write pass.
func (p *Performance) walk(out *cellWriter) (uint64, error) {
	if len(p.events) > maxEvents {
		return 0, fmt.Errorf("too many acoustic events")
	}
	var cells uint64
	number := func(n int) {
		if out != nil {
			out.number(n)
			return
		}
		var b [binary.MaxVarintLen64]byte
		cells += uint64(binary.PutUvarint(b[:], uint64(n)))
	}
	text := func(s string) error {
		if len(s) > limits.V1.SourceBytes {
			return fmt.Errorf("acoustic field too long")
		}
		number(len(s))
		if out != nil {
			out.text(s)
			return out.err
		}
		cells += cellCount(s)
		return nil
	}
	number(len(p.events))
	for _, event := range p.events {
		if len(event.Fields) > maxEventFields {
			return 0, fmt.Errorf("too many acoustic event fields")
		}
		number(len(event.Fields))
		if err := text(event.Kind); err != nil {
			return 0, err
		}
		for _, field := range event.Fields {
			if err := text(field); err != nil {
				return 0, err
			}
		}
	}
	return cells, nil
}

// Ruling preserves the actual ruling and ordered alternatives, even if the
// execution produced no wire frames. The longer closing notes distinguish
// resolution, refusal, suspension and escalation by ear.
func (p *Performance) Ruling(kind string, value any, reason string, recourse []string) {
	if kind != "" {
		p.Event(kind, fmt.Sprint(value), reason)
	}
	for _, step := range recourse {
		p.Event("recourse", step)
	}
	switch kind {
	case "grant":
		p.cadence = []uint16{1, 3, 5, 8}
	case "deny":
		p.cadence = []uint16{8, 6, 3, 1}
	case "defer":
		p.cadence = []uint16{1, 5, 4, 5}
	case "escalate":
		p.cadence = []uint16{5, 8, 12, 15}
	}
}

// Render writes one RIFF or RF64 stream. A nil tape renders the source and
// optional events alone. Rendering never invokes the program.
func (p *Performance) Render(w io.Writer, tape *Tape) error {
	if len(p.source) == 0 || len(p.source) > limits.V1.SourceBytes {
		return fmt.Errorf("invalid Fari source length %d", len(p.source))
	}
	if tape == nil {
		tape = NewTape(limits.V1)
	}
	ending := NewTape(limits.V1)
	if len(p.cadence) > 0 {
		if err := ending.Append(Phrase{From: "b", Kind: "say", Tokens: p.cadence}); err != nil {
			return err
		}
	}
	n, err := totalDataBytes(tape.pulses)
	if err != nil {
		return err
	}
	tail, err := totalDataBytes(ending.pulses)
	if err != nil {
		return err
	}
	if n > math.MaxUint64-tail {
		return fmt.Errorf("score size overflow")
	}
	n += tail
	prefix := sourcePrefix(p.source)
	cells, err := p.walk(nil)
	if err != nil {
		return err
	}
	cells += uint64(len(prefix)) + cellCount(p.source)
	if cells > (math.MaxUint64-n)/cellBytes {
		return fmt.Errorf("score size overflow")
	}
	if err := header64(w, n+cells*cellBytes); err != nil {
		return err
	}
	var out cellWriter
	out.w = w
	out.raw(prefix)
	out.text(p.source)
	if _, err := p.walk(&out); err != nil {
		return err
	}
	if err := out.flush(); err != nil {
		return err
	}
	if err := tape.renderPCM(w); err != nil {
		return err
	}
	return ending.renderPCM(w)
}
