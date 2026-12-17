package stage

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/timeline"
)

func TestStreamProfiles(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version StreamVersion
		max     int
		run     func([]string, io.Writer, io.Writer, string, []uint16, Program) error
	}{
		{"v0", StreamV0, limits.V0.FrameSymbols, Execute},
		{"v1", StreamV1, limits.V1.FrameSymbols, ExecuteV1},
		{"64", StreamV1, limits.V1.FrameSymbols, Execute64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trace bytes.Buffer
			run := func(n int, program Program) error {
				return tc.run([]string{"-input", strings.Repeat("<01>", n), "-json"}, &trace, io.Discard, strings.Repeat("a", 64), []uint16{1}, program)
			}
			err := run(tc.max, func(s *Session) error {
				if s.version != tc.version || len(s.Input) != tc.max {
					t.Fatalf("version %v, input size %d", s.version, len(s.Input))
				}
				_, err := s.Send(2, "hello", "a", "say", s.Input, "")
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			var frame struct {
				StreamVersion StreamVersion
				Tokens        []uint16
			}
			if err := json.Unmarshal(trace.Bytes(), &frame); err != nil || frame.StreamVersion != tc.version || len(frame.Tokens) != tc.max {
				t.Fatalf("version %d, tokens %d, err %v", frame.StreamVersion, len(frame.Tokens), err)
			}
			if tc.version == StreamV0 && strings.Contains(trace.String(), "StreamVersion") {
				t.Fatal("v0 trace format changed")
			}
			if err := run(tc.max+1, func(*Session) error { t.Fatal("oversize input reached program"); return nil }); err == nil {
				t.Fatal("accepted oversize input")
			}
			if err := run(1, func(s *Session) error {
				_, err := s.Send(2, "hello", "a", "say", make([]uint16, tc.max+1), "")
				return err
			}); err == nil {
				t.Fatal("accepted oversize frame")
			}
		})
	}
}

func TestV1PlanRoundTrip(t *testing.T) {
	store := timeline.Store{Dir: t.TempDir(), Seat: "sender"}
	args := []string{"-memory", store.Dir, "-seat", store.Seat, "-plan"}
	configure := func(s *Session) error {
		return s.Gorilla("study", 1024, limits.V1.MemoryPageRows)
	}
	digest := strings.Repeat("b", 64)
	if err := Execute(args, io.Discard, io.Discard, digest, nil, configure); err == nil {
		t.Fatal("v0 accepted v1 page")
	}
	var data bytes.Buffer
	err := ExecuteV1(args, io.Discard, &data, digest, nil, func(s *Session) error {
		if err := configure(s); err != nil {
			return err
		}
		return s.Remember(3, []uint16{1}, []uint16{2}, 0.8)
	})
	if err != nil {
		t.Fatal(err)
	}
	var plan Plan
	if err := json.Unmarshal(data.Bytes(), &plan); err != nil || plan.StreamVersion != StreamV1 {
		t.Fatalf("plan %s, err %v", data.Bytes(), err)
	}
	if err := plan.Publish(store, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	err = ExecuteV1(args, io.Discard, io.Discard, digest, nil, func(s *Session) error {
		if err := configure(s); err != nil {
			return err
		}
		row, ok, err := s.Recent(limits.V1.LoopCount, 0)
		if err != nil || !ok || !Equal(row.Decision.Tokens, []uint16{2}) {
			t.Fatalf("row %+v, ok %t, err %v", row, ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDecisionDigest(t *testing.T) {
	input := []uint16{1, 2}
	digest := DecisionDigest("src", "check", input)
	for _, other := range []string{
		DecisionDigest("src", "other", input),
		DecisionDigest("src", "check", []uint16{1}, []uint16{2}),
		DecisionDigest("src", "check", []uint16{2, 1}),
	} {
		if digest == other {
			t.Fatal("decision or input did not affect binding")
		}
	}
}
