package actor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"
)

func TestScriptAwaitGroupAnyResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		winner *Reply
		within time.Duration
		cancel bool
	}{
		{name: "empty winner", winner: &Reply{Kind: "refer", Line: 3}},
		{name: "nonempty winner", winner: &Reply{Kind: "echo", Tokens: []uint16{7}, Line: 4}},
		{name: "all failed"},
		{name: "round deadline", within: 10 * time.Millisecond},
		{name: "script cancelled", cancel: true},
		{name: "invalid duration", within: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			hosts := HostHandlers{"voice/say": func(ctx context.Context, in Incoming) (Reply, error) {
				if tc.within > 0 || tc.cancel {
					<-ctx.Done()
					return Reply{}, ctx.Err()
				}
				if tc.winner == nil || in.Index != 1 {
					return Reply{}, errors.New("no reply")
				}
				return *tc.winner, nil
			}}
			wantReplies := 0
			if tc.winner != nil {
				wantReplies = 1
			}
			program := func(s *Script) error {
				if err := s.Control("host", "voice", "say", 0); err != nil {
					return err
				}
				if err := s.Spawn("caller", "lead"); err != nil {
					return err
				}
				if err := s.SpawnPool("voices", 2, "voice"); err != nil {
					return err
				}
				if err := s.SendGroup("caller", "voices", "round", "say", "", []uint16{5}); err != nil {
					return err
				}
				if tc.cancel {
					cancel()
				}
				winner, present, err := s.AwaitGroupAnyResult("round", tc.within)
				if present != (tc.winner != nil) || (err != nil) != (tc.cancel || tc.within < 0) {
					t.Fatalf("winner=%+v present=%t err=%v", winner, present, err)
				}
				if tc.cancel && !errors.Is(err, context.Canceled) {
					t.Fatalf("want script cancellation, got %v", err)
				}
				if present {
					if winner.From != "caller" || winner.To != "voices[1]" || winner.Ticket != "round[1]" ||
						winner.Group != "round" || winner.Await != "any" || winner.Response.Kind != tc.winner.Kind ||
						!slices.Equal(winner.Request.Tokens, []uint16{5}) || !slices.Equal(winner.Response.Tokens, tc.winner.Tokens) {
						t.Fatalf("unexpected winner %+v", winner)
					}
					// A caller editing its copy must not affect the published trace.
					winner.Request.Tokens[0] = 0
					if len(winner.Response.Tokens) > 0 {
						winner.Response.Tokens[0] = 0
					}
				}
				if n, err := s.Replied("round"); n != wantReplies || err != nil {
					t.Fatalf("replied=%d err=%v", n, err)
				}
				if n, err := s.Members("round"); n != 2 || err != nil {
					t.Fatalf("members=%d err=%v", n, err)
				}
				if _, err := s.AwaitGroupAny("round", 0); err == nil {
					t.Fatal("legacy API accepted an already consumed group")
				}
				if _, present, err := s.AwaitGroupAnyResult("round", 0); err == nil || present {
					t.Fatal("result API accepted an already consumed group")
				}
				return nil
			}
			var out bytes.Buffer
			err := ExecuteV1WithHostsContext(ctx, []string{"-json"}, &out, io.Discard, meshTestDigest, "", 0, program, nil, hosts)
			if tc.cancel {
				if !errors.Is(err, context.Canceled) || out.Len() != 0 {
					t.Fatalf("cancelled execution err=%v trace=%q", err, out.String())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			trace, err := DecodeResultsV1(out.Bytes())
			if err != nil || len(trace) != wantReplies {
				t.Fatalf("trace=%+v err=%v", trace, err)
			}
			if tc.winner != nil && (!slices.Equal(trace[0].Request.Tokens, []uint16{5}) ||
				!slices.Equal(trace[0].Response.Tokens, tc.winner.Tokens)) {
				t.Fatalf("published trace changed after editing winner: %+v", trace)
			}
		})
	}
}
