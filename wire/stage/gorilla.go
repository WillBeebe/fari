package stage

import (
	"errors"
	"math/bits"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/timeline"
)

// MemoryPlan is comparable so the two native targets can agree on the
// namespace, retention, codec settings and amount of decoding before commit.
type MemoryPlan struct {
	Name                  string
	Page, Retain, Decoded int
	Events                uint64
}

var namespace = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (p MemoryPlan) store(base timeline.Store, version StreamVersion) (timeline.Store, error) {
	if base.Dir == "" || base.Seat == "" {
		return base, errors.New("memory requires -memory DIR -seat NAME")
	}
	if !namespace.MatchString(p.Name) || p.Page < 1 || p.Page > version.bounds().MemoryPageRows || p.Retain < 1 || p.Retain > timeline.MaxIndexRows {
		return base, errors.New("invalid memory declaration")
	}
	base.Dir = filepath.Join(base.Dir, p.Name)
	return base, nil
}

func (s *Session) Gorilla(name string, retain, page int) error {
	if s.history != nil {
		return errors.New("memory already configured")
	}
	plan := MemoryPlan{Name: name, Retain: retain, Page: page}
	store, err := plan.store(s.store, s.version)
	if err != nil {
		return err
	}
	w, err := store.Window(retain)
	if err != nil {
		return err
	}
	s.history = &history{head: w.Head.Digest, plan: plan, window: w}
	if s.performance != nil {
		s.performance.Event("memory", name, strconv.Itoa(retain), strconv.Itoa(page))
	}
	return nil
}

// Lesson carries tokens only. A new signed frame must be received before
// either word can be cited by ID in this conversation.
type Lesson struct{ Observation, Decision link.Receipt }

// DecodeWord restores the exact symbols of a sentinel-prefixed timeline word.
func DecodeWord(v uint64) ([]uint16, error) {
	n := (bits.Len64(v) - 1) / 4
	if n < 1 || v>>(4*n) != 1 {
		return nil, errors.New("expected a 1..15 symbol memory word")
	}
	out := make([]uint16, n)
	for j := n - 1; j >= 0; j-- {
		out[j] = uint16(v & 15)
		v >>= 4
	}
	return out, nil
}

// Recent steps through a bounded suffix in order. A break skips the rest
// without decoding any later pages. Uncommitted writes remain invisible.
func (s *Session) Recent(count, step int) (Lesson, bool, error) {
	var lesson Lesson
	if s.history == nil || s.history.window == nil || count < 1 || count > s.version.bounds().LoopCount || step < 0 || step >= count {
		return lesson, false, errors.New("invalid memory iteration")
	}
	h := s.history
	n := min(uint64(count), uint64(h.plan.Retain), h.window.Head.Events)
	if uint64(step) >= n {
		return lesson, false, nil
	}
	row, err := h.window.AtFromEnd(int(n) - 1 - step)
	if err != nil {
		return lesson, false, err
	}
	lesson.Observation.Tokens, err = DecodeWord(row.Observation)
	if err != nil {
		return lesson, false, err
	}
	lesson.Decision.Tokens, err = DecodeWord(row.Decision)
	if s.performance != nil && err == nil {
		s.performance.Event("recent", strconv.Itoa(step), notation.Spell(lesson.Observation.Tokens),
			notation.Spell(lesson.Decision.Tokens), strconv.FormatFloat(row.Confidence, 'g', -1, 64))
	}
	return lesson, err == nil, err
}
