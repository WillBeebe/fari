package actor

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

func scriptSeats(s *Script, names ...string) error {
	for _, name := range names {
		if err := s.Spawn(name, name+"_role"); err != nil {
			return err
		}
	}
	return nil
}

func TestScriptPrivateConversations(t *testing.T) {
	// Two senders address the same two listeners. Both listeners must be
	// executing before either may answer the first request.
	turns := []struct {
		from, to string
		previous uint16
	}{
		{"ada", "luna", 0}, {"ada", "somerville", 0},
		{"neo", "luna", 0}, {"neo", "somerville", 0},
		{"ada", "luna", 1}, {"ada", "somerville", 2},
		{"neo", "luna", 3}, {"neo", "somerville", 4},
	}
	for range 2 { // The next execution must start without prior mail.
		entered := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
		handle := func(in Incoming) (Reply, error) {
			if len(in.Tokens) != 1 || in.Tokens[0] < 1 || int(in.Tokens[0]) > len(turns) {
				return Reply{}, errors.New("unexpected actor input")
			}
			i := int(in.Tokens[0]) - 1
			turn := turns[i]
			if in.From != turn.from || in.To != turn.to || in.Kind != "say" || in.Role != turn.to+"_role" ||
				len(in.Observation)+len(in.Decision) != 0 || in.Confidence != 0 {
				return Reply{}, fmt.Errorf("wrong actor scope %+v", in)
			}
			if i < 2 {
				close(entered[i])
				select {
				case <-entered[1-i]:
				case <-time.After(5 * time.Second):
					return Reply{}, errors.New("listeners did not run independently")
				}
			}
			if turn.previous == 0 && len(in.Previous) != 0 || turn.previous != 0 && !slices.Equal(in.Previous, []uint16{turn.previous}) {
				return Reply{}, fmt.Errorf("wrong history for %s to %s: got %v", in.From, in.To, in.Previous)
			}
			clear(in.Tokens) // Must not corrupt the next turn's Previous.
			return Reply{Kind: "refer", Tokens: []uint16{turn.previous}, Line: 12}, nil
		}
		program := func(s *Script) error {
			if err := scriptSeats(s, "ada", "neo", "luna", "somerville"); err != nil {
				return err
			}
			for i, turn := range turns {
				if err := s.Send(turn.from, turn.to, fmt.Sprintf("turn%d", i), "say", "", []uint16{uint16(i + 1)}); err != nil {
					return err
				}
			}
			for i := len(turns) - 1; i >= 0; i-- {
				got, err := s.Await(fmt.Sprintf("turn%d", i))
				if err != nil {
					return err
				}
				if !slices.Equal(got, []uint16{turns[i].previous}) {
					return fmt.Errorf("wrong reply to turn %d", i)
				}
				clear(got) // The transcript must retain the verified reply.
			}
			return nil
		}
		var out bytes.Buffer
		if err := Execute([]string{"-json"}, &out, io.Discard, meshTestDigest, "", 0, program, handle); err != nil {
			t.Fatal(err)
		}
		results, err := DecodeResults(out.Bytes())
		if err != nil || len(results) != len(turns) {
			t.Fatal(len(results), err)
		}
		for pos, r := range results {
			i := len(turns) - 1 - pos
			if !slices.Equal(r.Request.Tokens, []uint16{uint16(i + 1)}) || !slices.Equal(r.Response.Tokens, []uint16{turns[i].previous}) {
				t.Fatal("mutated transcript", r)
			}
		}
	}
}

func TestScriptSensorySnapshots(t *testing.T) {
	base := t.TempDir()
	stores := map[string]timeline.Store{}
	heads := map[string]timeline.Head{}
	for name, last := range map[string]timeline.Event{
		"ada":  {Time: 2, Observation: 0x10f, Decision: 0x12, Confidence: .125},
		"luna": {Time: 2, Observation: 0x134, Decision: 0x105, Confidence: .75},
	} {
		store := timeline.Store{Dir: filepath.Join(base, "ears"), Seat: name}
		head, err := store.AppendIndexed("", []timeline.Event{{Time: 1, Observation: 0x16, Decision: 0x16}, last}, 1)
		if err != nil {
			t.Fatal(err)
		}
		stores[name], heads[name] = store, head
	}
	expected := map[string]snapshot{
		"ada":  {[]uint16{0, 15}, []uint16{2}, .125},
		"luna": {[]uint16{3, 4}, []uint16{0, 5}, .75},
	}
	handle := func(in Incoming) (Reply, error) {
		own, peer := expected[in.To], expected[in.From]
		sent := peer.observation
		if in.Kind == "teach" {
			sent = peer.decision
		}
		if !slices.Equal(in.Observation, own.observation) || !slices.Equal(in.Decision, own.decision) ||
			in.Confidence != own.confidence || !slices.Equal(in.Tokens, sent) {
			return Reply{}, fmt.Errorf("wrong sensory snapshot %+v", in)
		}
		clear(in.Observation)
		clear(in.Decision)
		return Reply{Kind: "echo", Tokens: in.Tokens, Line: 4}, nil
	}
	program := func(s *Script) error {
		if err := scriptSeats(s, "ada", "luna"); err != nil {
			return err
		}
		// An independent commit after spawn must affect neither direction.
		changed, err := stores["ada"].AppendIndexed(heads["ada"].Digest, []timeline.Event{{Time: 3, Observation: 0x17, Decision: 0x18}}, 1)
		if err != nil {
			return err
		}
		heads["ada"] = changed
		if s.Send("ada", "luna", "mixed", "say", "observation", []uint16{1}) == nil || s.Send("ada", "luna", "unknown", "say", "confidence", nil) == nil {
			return errors.New("accepted mixed or unknown sensory source")
		}
		for _, turn := range []struct{ from, to, kind, source string }{
			{"ada", "luna", "say", "observation"}, {"luna", "ada", "say", "observation"},
			{"ada", "luna", "teach", "decision"}, {"luna", "ada", "teach", "decision"},
		} {
			ticket := turn.from + "_" + turn.source
			if err := s.Send(turn.from, turn.to, ticket, turn.kind, turn.source, nil); err != nil {
				return err
			}
			if _, err := s.Await(ticket); err != nil {
				return err
			}
		}
		return nil
	}
	if err := Execute([]string{"-memory", base}, io.Discard, io.Discard, meshTestDigest, "ears", 1, program, handle); err != nil {
		t.Fatal(err)
	}
	for name, store := range stores {
		if head, err := store.Read(nil); err != nil || head != heads[name] {
			t.Fatal("actor changed memory", name, head, err)
		}
	}
}

func TestScriptRejectsMissingOrMalformedMemory(t *testing.T) {
	root := t.TempDir()
	handle := func(Incoming) (Reply, error) { return Reply{}, errors.New("unexpected delivery") }
	for _, tc := range []struct {
		memory string
		retain int
		args   []string
	}{
		{"ears", 1, nil}, {"", 1, nil}, {"", 0, []string{"-memory", root}},
		{"../ears", 1, []string{"-memory", root}}, {"ears", 0, []string{"-memory", root}},
	} {
		err := Execute(tc.args, io.Discard, io.Discard, meshTestDigest, tc.memory, tc.retain, func(*Script) error {
			t.Error("started program with invalid memory", tc)
			return nil
		}, handle)
		if err == nil {
			t.Fatal("accepted invalid declaration", tc)
		}
	}
	store := timeline.Store{Dir: filepath.Join(root, "ears"), Seat: "ada"}
	var head timeline.Head
	for _, bad := range []timeline.Event{{}, {Time: 1, Decision: 0x10}, {Time: 2, Observation: 0x10}} {
		if bad.Time != 0 {
			var err error
			head, err = store.AppendIndexed(head.Digest, []timeline.Event{bad}, 1)
			if err != nil {
				t.Fatal(err)
			}
		}
		err := Execute([]string{"-memory", root}, io.Discard, io.Discard, meshTestDigest, "ears", 1, func(s *Script) error {
			err := s.Spawn("ada", "lead")
			if err == nil {
				t.Error("spawned with absent or malformed memory", bad)
			}
			return err
		}, handle)
		if err == nil {
			t.Fatal("expected snapshot error")
		}
	}
}

func TestScriptFailureDoesNotPublishPrefix(t *testing.T) {
	refused := errors.New("lesson declined")
	handle := func(in Incoming) (Reply, error) {
		if in.Kind == "teach" {
			return Reply{}, refused
		}
		return Reply{Kind: "echo", Tokens: in.Tokens, Line: 5}, nil
	}
	for _, await := range []bool{false, true} {
		program := func(s *Script) error {
			if err := scriptSeats(s, "ada", "luna"); err != nil {
				return err
			}
			if s.Send("ada", "luna", "invalid", "say", "decision", nil) == nil {
				return errors.New("used undeclared memory")
			}
			if err := s.Send("ada", "luna", "good", "say", "", []uint16{3}); err != nil {
				return err
			}
			if _, err := s.Await("good"); err != nil {
				return err
			}
			if _, err := s.Await("good"); err == nil {
				return errors.New("duplicated await")
			}
			if s.Spawn("neo", "late") == nil {
				return errors.New("admitted late actor")
			}
			if err := s.Send("ada", "luna", "bad", "teach", "", []uint16{2}); err != nil {
				return err
			}
			if !await {
				return nil
			}
			_, err := s.Await("bad")
			return err
		}
		var out bytes.Buffer
		err := Execute([]string{"-json"}, &out, io.Discard, meshTestDigest, "", 0, program, handle)
		if err == nil || out.Len() != 0 || await && !errors.Is(err, refused) || !await && !strings.Contains(err.Error(), "unconsumed") {
			t.Fatalf("await=%t err=%v output=%q", await, err, out.String())
		}
	}
}
