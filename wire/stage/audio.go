package stage

import (
	"io"
	"strconv"

	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/score"
)

// WithSource supplies the exact file bytes for audio. Keep source separate
// from the digest binding the selected decision and effective inputs to a call.
func WithSource(source string, program Program) Program {
	return func(s *Session) error {
		if s.record {
			s.performance = score.NewPerformance(source)
			s.sequences = make(map[string]int)
			if len(s.Input) != 0 {
				s.NamedInput("", s.Input)
			}
		}
		return program(s)
	}
}

// Decision records the selected entry point in a multi-decision file.
func (s *Session) Decision(name string) {
	if s.performance != nil {
		s.performance.Event("decision", name)
	}
}

// NamedInput records effective input words in source declaration order.
func (s *Session) NamedInput(name string, tokens []uint16) {
	if s.performance != nil {
		s.performance.Event("input", name, notation.Spell(tokens))
	}
}

// Ruling includes the final recourse ladder, even on a path with no frames.
func (s *Session) Ruling(kind string, value any, reason string, recourse []string) {
	if s.performance != nil && (kind != "" || len(recourse) > 0) {
		s.performance.Ruling(kind, value, reason, recourse)
	}
}

func (s *Session) recordFrame(line int, name string, payload []uint16, r link.Receipt) {
	if s.performance == nil {
		return
	}
	// Input to the end frame is only its final chunk. The tape separately
	// receives the assembled utterance. Random receipt IDs never enter audio.
	parent := s.sequences[r.ReplyTo]
	s.sequences[r.ID] = r.Seq
	s.performance.Event(r.Kind, strconv.Itoa(r.Seq), r.From, strconv.Itoa(line),
		name, notation.Spell(payload), strconv.Itoa(parent))
}

func (s *Session) renderScore(w io.Writer) error {
	if s.performance == nil {
		// A direct caller of Execute can still render a tape without source.
		return s.tape.Render(w)
	}
	return s.performance.Render(w, &s.tape)
}

func (s *Session) releaseScore() {
	s.performance = nil
	s.sequences = nil
	s.tape.Reset()
}
