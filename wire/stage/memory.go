package stage

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"

	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/timeline"
)

// Plan is a proposal until the whole program succeeds. The dual runner
// checks both proposals before assigning a timestamp and appending once.
type Plan struct {
	StreamVersion StreamVersion `json:",omitempty"`
	Routes        Routes
	Memory        MemoryPlan
	Head          string
	Writes        []timeline.Event
}

func MemoryFlags(fs *flag.FlagSet) *timeline.Store {
	var s timeline.Store
	fs.StringVar(&s.Dir, "memory", "", "private timeline directory")
	fs.StringVar(&s.Seat, "seat", "", "timeline owner")
	return &s
}

func (p Plan) Publish(store timeline.Store, preview bool, stderr io.Writer) error {
	if p.StreamVersion != StreamV0 && p.StreamVersion != StreamV1 {
		return fmt.Errorf("unsupported stream version %d", p.StreamVersion)
	}
	if preview {
		if store.Dir != "" {
			return json.NewEncoder(stderr).Encode(p)
		}
		if len(p.Routes) > 0 {
			return json.NewEncoder(stderr).Encode(p.Routes)
		}
		return nil
	}
	if len(p.Writes) == 0 {
		return nil
	}
	t := uint64(time.Now().UnixNano())
	for i := range p.Writes {
		p.Writes[i].Time = t + uint64(i)
	}
	if p.Memory.Name != "" {
		named, err := p.Memory.store(store, p.StreamVersion)
		if err != nil {
			return err
		}
		appendIndexed := named.AppendIndexed
		if p.StreamVersion == StreamV1 {
			appendIndexed = named.AppendIndexedV1
		}
		_, err = appendIndexed(p.Head, p.Writes, p.Memory.Page)
		return err
	}
	appendBlock := store.Append
	if p.StreamVersion == StreamV1 {
		appendBlock = store.AppendV1
	}
	_, err := appendBlock(p.Head, p.Writes)
	return err
}

// Recall is bounded independently of the durable history. These slots
// contain verified complete words from previous commits, never provisional writes.
type history struct {
	head   string
	plan   MemoryPlan
	window *timeline.Window
	recent []timeline.Event
	next   int
	writes []timeline.Event
}

func (s *Session) load(store timeline.Store) error {
	if store.Dir == "" && store.Seat == "" {
		return nil
	}
	h := new(history)
	capacity := s.version.bounds().MemoryPageRows
	head, err := store.Read(func(events []timeline.Event) error {
		for _, e := range events {
			if len(h.recent) < capacity {
				h.recent = append(h.recent, e)
			} else {
				h.recent[h.next] = e
			}
			h.next = (h.next + 1) % capacity
		}
		return nil
	})
	if err != nil {
		return err
	}
	h.head = head.Digest
	s.history = h
	return nil
}

func word(tokens []uint16) (uint64, error) {
	if len(tokens) == 0 || len(tokens) > 15 {
		return 0, errors.New("memory words require 1 to 15 symbols")
	}
	v := uint64(1)
	for _, t := range tokens {
		if t > 15 {
			return 0, errors.New("invalid symbol")
		}
		v = v<<4 | uint64(t)
	}
	return v, nil
}

func (s *Session) event(obs, decision []uint16, confidence float64) (timeline.Event, error) {
	if s.history == nil {
		if err := s.load(s.store); err != nil {
			return timeline.Event{}, err
		}
	}
	if s.history == nil {
		return timeline.Event{}, errors.New("memory instructions require -memory DIR -seat NAME")
	}
	if math.IsNaN(confidence) || confidence < 0 || confidence > 1 {
		return timeline.Event{}, errors.New("confidence outside [0,1]")
	}
	a, err := word(obs)
	if err != nil {
		return timeline.Event{}, err
	}
	b, err := word(decision)
	if err != nil {
		return timeline.Event{}, err
	}
	return timeline.Event{Observation: a, Decision: b, Confidence: confidence}, nil
}

func (s *Session) Remember(line int, obs, decision []uint16, confidence float64) error {
	e, err := s.event(obs, decision, confidence)
	if err != nil {
		return fmt.Errorf("line %d: %w", line, err)
	}
	s.history.writes = append(s.history.writes, e)
	if s.performance != nil {
		s.performance.Event("remember", strconv.Itoa(line), notation.Spell(obs), notation.Spell(decision),
			strconv.FormatFloat(confidence, 'g', -1, 64))
	}
	return nil
}

// Recalls uses only the newest prior decision for this observation.
// A reversal overrides older confidence, even when the new confidence is lower.
func (s *Session) Recalls(line int, obs, decision []uint16, minimum float64) (bool, error) {
	e, err := s.event(obs, decision, minimum)
	if err != nil {
		return false, fmt.Errorf("line %d: %w", line, err)
	}
	found, err := s.history.recalls(e)
	if s.performance != nil && err == nil {
		s.performance.Event("recalls", strconv.Itoa(line), notation.Spell(obs), notation.Spell(decision),
			strconv.FormatFloat(minimum, 'g', -1, 64), strconv.FormatBool(found))
	}
	if err != nil {
		return false, fmt.Errorf("line %d: %w", line, err)
	}
	return found, nil
}

func (h *history) recalls(e timeline.Event) (bool, error) {
	if h.window != nil {
		prior, ok, err := h.window.Latest(e.Observation)
		return ok && prior.Decision == e.Decision && prior.Confidence >= e.Confidence, err
	}
	for i := 1; i <= len(h.recent); i++ {
		prior := h.recent[(h.next+len(h.recent)-i)%len(h.recent)]
		if prior.Observation == e.Observation {
			return prior.Decision == e.Decision && prior.Confidence >= e.Confidence, nil
		}
	}
	return false, nil
}
