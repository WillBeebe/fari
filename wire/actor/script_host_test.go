package actor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScriptHostControlValidation(t *testing.T) {
	// v0 rejects Control("host", ...).
	err := Execute([]string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0,
		func(s *Script) error {
			return s.Control("host", "voice", "say", 0)
		},
		func(in Incoming) (Reply, error) { return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil },
	)
	if err == nil || !strings.Contains(err.Error(), "v1") {
		t.Fatalf("v0 Control(host) got %v, want v1 rejection", err)
	}

	// Execute and ExecuteV1 still reject nil handle.
	if err := Execute([]string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, func(*Script) error { return nil }, nil); err == nil {
		t.Fatal("Execute accepted nil handle")
	}
	if err := ExecuteV1([]string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, func(*Script) error { return nil }, nil); err == nil {
		t.Fatal("ExecuteV1 accepted nil handle")
	}
	if err := ExecuteV1WithHosts([]string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, func(*Script) error { return nil }, nil, nil); err == nil {
		t.Fatal("ExecuteV1WithHosts accepted nil handle with nil hosts")
	}

	// Control("host", ...) works without -mailbox DIR and rejects invalid role, kind, limit, duplicate, and post-start.
	hosts := HostHandlers{
		"voice/say": func(_ context.Context, in Incoming) (Reply, error) {
			return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil
		},
	}
	for _, tc := range []struct {
		name string
		fn   func(*Script) error
		want string
	}{
		{"invalid_role", func(s *Script) error { return s.Control("host", "bad-role", "say", 0) }, "invalid host"},
		{"empty_role", func(s *Script) error { return s.Control("host", "", "say", 0) }, "invalid host"},
		{"bad_kind", func(s *Script) error { return s.Control("host", "voice", "echo", 0) }, "invalid host"},
		{"nonzero_limit", func(s *Script) error { return s.Control("host", "voice", "say", 1) }, "invalid host"},
		{"duplicate", func(s *Script) error {
			if err := s.Control("host", "voice", "say", 0); err != nil {
				return err
			}
			return s.Control("host", "voice", "say", 0)
		}, "duplicate host handler for voice/say"},
		{"after_started", func(s *Script) error {
			if err := s.Spawn("a", "a"); err != nil {
				return err
			}
			if err := s.Spawn("b", "voice"); err != nil {
				return err
			}
			if err := s.Control("host", "voice", "say", 0); err != nil {
				return err
			}
			if err := s.Send("a", "b", "t1", "say", "", []uint16{1}); err != nil {
				return err
			}
			err := s.Control("host", "voice", "teach", 0)
			_, _ = s.Await("t1")
			return err
		}, "before sending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ExecuteV1WithHosts([]string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, tc.fn, nil, hosts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: got %v, want %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestScriptHostMissingHandlersAndWorkerFailClosed(t *testing.T) {
	// Missing host handler fails before first Send and before first SendGroup.
	for _, tc := range []struct {
		name  string
		hosts HostHandlers
		prog  func(*Script) error
	}{
		{
			name:  "nil_hosts_before_send",
			hosts: nil,
			prog: func(s *Script) error {
				if err := s.Control("host", "voice", "say", 0); err != nil {
					return err
				}
				if err := s.Spawn("a", "a"); err != nil {
					return err
				}
				if err := s.Spawn("b", "voice"); err != nil {
					return err
				}
				return s.Send("a", "b", "t1", "say", "", []uint16{1})
			},
		},
		{
			name:  "nil_entry_before_send_group",
			hosts: HostHandlers{"voice/say": nil},
			prog: func(s *Script) error {
				if err := s.Control("host", "voice", "say", 0); err != nil {
					return err
				}
				if err := s.Spawn("a", "a"); err != nil {
					return err
				}
				if err := s.SpawnPool("voices", 2, "voice"); err != nil {
					return err
				}
				return s.SendGroup("a", "voices", "g1", "say", "", []uint16{1})
			},
		},
		{
			name:  "missing_slot_without_sends",
			hosts: HostHandlers{},
			prog: func(s *Script) error {
				return s.Control("host", "voice", "say", 0)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dummy := func(in Incoming) (Reply, error) { return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil }
			err := ExecuteV1WithHosts([]string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, tc.prog, dummy, tc.hosts)
			if err == nil || !strings.Contains(err.Error(), "missing host handler for voice/say") {
				t.Fatalf("%s: got %v, want missing host handler for voice/say", tc.name, err)
			}
		})
	}

	// -worker fails closed on ExecuteV1WithHosts (both with non-nil and nil hosts).
	for _, h := range []HostHandlers{nil, {"voice/say": func(_ context.Context, in Incoming) (Reply, error) { return Reply{}, nil }}} {
		err := ExecuteV1WithHosts([]string{"-worker", "-mailbox", t.TempDir()}, io.Discard, io.Discard, meshTestDigest, "", 0, func(*Script) error { return nil }, func(Incoming) (Reply, error) { return Reply{}, nil }, h)
		if err == nil || !strings.Contains(err.Error(), "-worker") {
			t.Fatalf("worker mode with hosts=%v got %v", h != nil, err)
		}
	}

	// -mailbox DIR rejects durable host-answered role cleanly.
	dir := filepath.Join(t.TempDir(), "mb")
	err := ExecuteV1WithHosts([]string{"-mailbox", dir}, io.Discard, io.Discard, meshTestDigest, "", 0,
		func(s *Script) error {
			if err := s.Control("host", "voice", "say", 0); err != nil {
				return err
			}
			return s.Spawn("v", "voice")
		},
		nil,
		HostHandlers{"voice/say": func(_ context.Context, in Incoming) (Reply, error) {
			return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil
		}},
	)
	if err == nil || !strings.Contains(err.Error(), "-mailbox") {
		t.Fatalf("durable host role got %v", err)
	}
}

func TestScriptHostRoutingDeadlinesCancellationAndPrevious(t *testing.T) {
	// Mixed scripted + host singleton + host pool + previous preservation + within deadline cancellation.
	var mu sync.Mutex
	var canceledIndices []int
	var seenPrevious [][]uint16

	hosts := HostHandlers{
		"voice/say": func(ctx context.Context, in Incoming) (Reply, error) {
			if in.Index == 2 {
				<-ctx.Done()
				mu.Lock()
				canceledIndices = append(canceledIndices, in.Index)
				mu.Unlock()
				return Reply{}, ctx.Err()
			}
			if in.To == "voices[0]" {
				mu.Lock()
				seenPrevious = append(seenPrevious, slices.Clone(in.Previous))
				mu.Unlock()
			}
			out := append(slices.Clone(in.Tokens), uint16(in.Index))
			return Reply{Kind: "echo", Tokens: out, Line: 1}, nil
		},
		"judge/teach": func(ctx context.Context, in Incoming) (Reply, error) {
			if err := ctx.Err(); err != nil {
				return Reply{}, err
			}
			mu.Lock()
			seenPrevious = append(seenPrevious, slices.Clone(in.Previous))
			mu.Unlock()
			return Reply{Kind: "refer", Tokens: asciiWord("ok"), Line: 2}, nil
		},
	}
	scripted := func(in Incoming) (Reply, error) {
		if in.Role != "helper" || in.Kind != "say" {
			return Reply{}, fmt.Errorf("unexpected scripted dispatch %+v", in)
		}
		return Reply{Kind: "echo", Tokens: in.Tokens, Line: 3}, nil
	}

	var out bytes.Buffer
	err := ExecuteV1WithHosts([]string{"-json", "-timeout", "10s"}, &out, io.Discard, meshTestDigest, "", 0,
		func(s *Script) error {
			if err := s.Control("host", "voice", "say", 0); err != nil {
				return err
			}
			if err := s.Control("host", "judge", "teach", 0); err != nil {
				return err
			}
			if err := s.Spawn("conductor", "conductor"); err != nil {
				return err
			}
			if err := s.Spawn("helper", "helper"); err != nil {
				return err
			}
			if err := s.Spawn("judge", "judge"); err != nil {
				return err
			}
			if err := s.SpawnPool("voices", 3, "voice"); err != nil {
				return err
			}

			// Group send with within deadline: voices[0] and voices[1] succeed; voices[2] canceled via ctx.
			if err := s.SendGroup("conductor", "voices", "round", "say", "", []uint16{5}); err != nil {
				return err
			}
			tally, err := s.TallyGroup("round", 800*time.Millisecond)
			if err != nil {
				return err
			}
			if tally.Members() != 3 || tally.Replied() != 2 {
				t.Fatalf("tally got M=%d R=%d, want 3, 2", tally.Members(), tally.Replied())
			}

			// Second turn to voices[0] must observe Previous=[5] (threads==1).
			if err := s.Send("conductor", "voices[0]", "v0_second", "say", "", []uint16{7}); err != nil {
				return err
			}
			got0, err := s.Await("v0_second")
			if err != nil || !slices.Equal(got0, []uint16{7, 0}) {
				t.Fatalf("v0_second got %v, %v", got0, err)
			}

			// Host judge receives two turns -> second turn observes Previous=[1].
			if err := s.Send("conductor", "judge", "j1", "teach", "", []uint16{1}); err != nil {
				return err
			}
			if _, err := s.Await("j1"); err != nil {
				return err
			}
			if err := s.Send("conductor", "judge", "j2", "teach", "", []uint16{2}); err != nil {
				return err
			}
			if _, err := s.Await("j2"); err != nil {
				return err
			}

			// Scripted helper still routes to handle(Incoming) alongside host roles.
			if err := s.Send("conductor", "helper", "h1", "say", "", []uint16{9}); err != nil {
				return err
			}
			gotH, err := s.Await("h1")
			if err != nil || !slices.Equal(gotH, []uint16{9}) {
				t.Fatalf("helper got %v, %v", gotH, err)
			}
			return nil
		},
		scripted,
		hosts,
	)
	if err != nil {
		t.Fatalf("ExecuteV1WithHosts failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(canceledIndices, []int{2}) {
		t.Fatalf("expected voice[2] ctx cancellation, got %v", canceledIndices)
	}
	// seenPrevious order: voices[0] turn1 (nil), voices[0] turn2 ([5]), judge turn1 (nil), judge turn2 ([1]).
	if len(seenPrevious) != 4 || len(seenPrevious[0]) != 0 || !slices.Equal(seenPrevious[1], []uint16{5}) ||
		len(seenPrevious[2]) != 0 || !slices.Equal(seenPrevious[3], []uint16{1}) {
		t.Fatalf("unexpected previous history across host invocations: %#v", seenPrevious)
	}
}

func TestScriptHostParentContextCancellation(t *testing.T) {
	if err := ExecuteV1WithHostsContext(nil, []string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, func(*Script) error { return nil }, nil, nil); err == nil {
		t.Fatal("accepted nil context")
	}

	ctx, cancel := context.WithCancel(t.Context())
	entered := make(chan struct{})
	hostSawCancel := make(chan error, 1)

	hosts := HostHandlers{
		"voice/say": func(hctx context.Context, in Incoming) (Reply, error) {
			close(entered)
			<-hctx.Done()
			hostSawCancel <- hctx.Err()
			return Reply{}, hctx.Err()
		},
	}

	go func() {
		<-entered
		cancel()
	}()

	err := ExecuteV1WithHostsContext(ctx, []string{"-json", "-timeout", "10s"}, io.Discard, io.Discard, meshTestDigest, "", 0,
		func(s *Script) error {
			if err := s.Control("host", "voice", "say", 0); err != nil {
				return err
			}
			if err := s.Spawn("a", "a"); err != nil {
				return err
			}
			if err := s.Spawn("v", "voice"); err != nil {
				return err
			}
			if err := s.Send("a", "v", "t1", "say", "", []uint16{1}); err != nil {
				return err
			}
			_, err := s.Await("t1")
			return err
		},
		nil,
		hosts,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	select {
	case herr := <-hostSawCancel:
		if !errors.Is(herr, context.Canceled) {
			t.Fatalf("host saw %v, want context.Canceled", herr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("host handler did not observe context cancellation")
	}
}

func TestScriptHostMultithreadedOmitsPrevious(t *testing.T) {
	var seen []int
	var mu sync.Mutex
	hosts := HostHandlers{
		"voice/say": func(_ context.Context, in Incoming) (Reply, error) {
			mu.Lock()
			seen = append(seen, len(in.Previous))
			mu.Unlock()
			return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil
		},
	}
	err := ExecuteV1WithHosts([]string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0,
		func(s *Script) error {
			if err := s.Control("host", "voice", "say", 0); err != nil {
				return err
			}
			if err := s.Control("threads", "v", "", 2); err != nil {
				return err
			}
			if err := s.Spawn("a", "a"); err != nil {
				return err
			}
			if err := s.Spawn("v", "voice"); err != nil {
				return err
			}
			if err := s.Send("a", "v", "t1", "say", "", []uint16{1}); err != nil {
				return err
			}
			if _, err := s.Await("t1"); err != nil {
				return err
			}
			if err := s.Send("a", "v", "t2", "say", "", []uint16{2}); err != nil {
				return err
			}
			_, err := s.Await("t2")
			return err
		},
		nil,
		hosts,
	)
	if err != nil {
		t.Fatalf("ExecuteV1WithHosts: %v", err)
	}
	if !slices.Equal(seen, []int{0, 0}) {
		t.Fatalf("multithreaded host should omit previous, got lens %v", seen)
	}
}
