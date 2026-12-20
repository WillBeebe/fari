package actor

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"testing"
	"time"
)

// Gate the second handler until the first has published its verified reply.
// Await only after both replies exist. Waiter scheduling must never pick the winner.
func TestAwaitGroupAnyFirstVerified(t *testing.T) {
	// Make it especially likely that a new waiter for the last member
	// would win a waiter race. Publication order is independent of this setting.
	old := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(old)
	gate := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	hosts := HostHandlers{"voice/say": func(ctx context.Context, in Incoming) (Reply, error) {
		if in.Index == 1 {
			select {
			case <-ctx.Done():
				return Reply{}, ctx.Err()
			case <-gate:
			}
		}
		return Reply{Kind: "echo", Tokens: []uint16{uint16(in.Index + 1)}, Line: 1}, nil
	}}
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
		copyOfGroup := *s.groupPending["round"]
		for i, f := range copyOfGroup.futures {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-f.req.ready:
			}
			if f.req.err != nil {
				return f.req.err
			}
			if i == 0 {
				close(gate)
			}
		}
		winner, present, err := s.AwaitGroupAnyResult("round", 0)
		if err != nil {
			return err
		}
		if _, err := copyOfGroup.AwaitAny(ctx, 0); err == nil {
			return fmt.Errorf("copied round settled twice")
		}
		if !present || winner.To != "voices[0]" {
			return fmt.Errorf("first verified voices[0], got %q, present %t", winner.To, present)
		}
		return nil
	}
	if err := ExecuteV1WithHostsContext(ctx, []string{"-json"}, io.Discard, io.Discard, meshTestDigest, "", 0, program, nil, hosts); err != nil {
		t.Fatal(err)
	}
}
