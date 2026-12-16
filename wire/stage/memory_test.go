package stage

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

func TestFailedConversationDoesNotWriteMemory(t *testing.T) {
	dir := t.TempDir()
	args := []string{"-memory", dir, "-seat", "demo"}
	fail := errors.New("deliberate rejection")
	err := Execute(args, io.Discard, io.Discard, strings.Repeat("9", 64), nil, func(s *Session) error {
		if err := s.Remember(2, []uint16{1}, []uint16{2}, .8); err != nil {
			return err
		}
		if found, err := s.Recalls(3, []uint16{1}, []uint16{2}, 0); err != nil || found {
			t.Fatalf("read a provisional write: %v", err)
		}
		return fail
	})
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
	h, err := (timeline.Store{Dir: dir, Seat: "demo"}).Read(nil)
	if err != nil || h.Events != 0 {
		t.Fatalf("leaked history: %v %+v", err, h)
	}
}

func TestNewestDecisionWins(t *testing.T) {
	store := timeline.Store{Dir: t.TempDir(), Seat: "test"}
	events := make([]timeline.Event, timeline.MaxBlock)
	for i := range events {
		events[i] = timeline.Event{Time: uint64(i), Observation: 0x10, Decision: 0x11, Confidence: .95}
	}
	events[0].Observation = 0x12
	h, err := store.Append("", events)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(h.Digest, []timeline.Event{{Time: 5000, Observation: 0x10, Decision: 0x13, Confidence: .25}}); err != nil {
		t.Fatal(err)
	}
	var s Session
	if err := s.load(store); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		a, b uint16
		min  float64
		want bool
	}{
		{2, 1, .8, false}, {0, 1, .8, false}, {0, 3, .3, false}, {0, 3, .25, true},
	} {
		ok, err := s.Recalls(2, []uint16{tc.a}, []uint16{tc.b}, tc.min)
		if err != nil || ok != tc.want {
			t.Fatal(tc, ok, err)
		}
	}
	if err := s.Remember(1, make([]uint16, 16), []uint16{1}, 1); err == nil {
		t.Fatal("oversized word")
	}
	if err := s.Remember(1, nil, []uint16{1}, 1); err == nil {
		t.Fatal("empty word")
	}
}
