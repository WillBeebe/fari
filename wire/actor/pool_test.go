package actor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func TestPoolSpawnLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// v0 mesh rejects pool spawn and keeps 64-actor limit.
	m0, err := NewMesh(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m0.Close()
	if err := m0.SpawnPool("choir", 4, meshEcho); err == nil {
		t.Fatal("v0 mesh accepted SpawnPool")
	}
	if _, err := m0.SendGroup("ada", "choir", "r", "say", []uint16{1}); err == nil {
		t.Fatal("v0 mesh accepted SendGroup")
	}

	// 16,384 pool members succeed; 16,385th actor or pool rejected.
	m1, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m1.Close()
	if err := m1.SpawnPool("choir", limits.V1.Actors, meshEcho); err != nil {
		t.Fatalf("spawn %d pool members failed: %v", limits.V1.Actors, err)
	}
	if err := m1.Spawn("extra", meshEcho); err == nil {
		t.Fatal("spawned 16,385th singleton actor")
	}
	if err := m1.SpawnPool("extra_pool", 1, meshEcho); err == nil {
		t.Fatal("spawned 16,385th pool actor")
	}

	// Singleton + pool cap and boundary validation.
	m2, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if err := m2.Spawn("conductor", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m2.SpawnPool("choir", limits.V1.Actors, meshEcho); err == nil {
		t.Fatal("singleton + 16,384 pool exceeded cap")
	}
	if err := m2.SpawnPool("choir", limits.V1.Actors-1, meshEcho); err != nil {
		t.Fatalf("singleton + 16,383 pool failed: %v", err)
	}
	if err := m2.Spawn("overflow", meshEcho); err == nil {
		t.Fatal("exceeded 16,384 actor cap")
	}

	m3, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m3.Close()
	for _, tc := range []struct {
		name  string
		count int
	}{
		{"", 2},
		{"bad-name", 2},
		{"choir", 0},
		{"choir", -1},
		{"choir", limits.V1.Actors + 1},
		{strings.Repeat("a", 61), 11}, // len("a..a[10]") == 65 > 64
	} {
		if err := m3.SpawnPool(tc.name, tc.count, meshEcho); err == nil {
			t.Fatalf("accepted invalid pool %+v", tc)
		}
	}
	if err := m3.SpawnPool(strings.Repeat("a", 61), 10, meshEcho); err != nil {
		t.Fatalf("rejected 64-char max member name: %v", err)
	}
	if err := m3.Spawn(strings.Repeat("a", 61), meshEcho); err == nil {
		t.Fatal("singleton collided with existing pool name")
	}
	if err := m3.Spawn("solo", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m3.SpawnPool("solo", 2, meshEcho); err == nil {
		t.Fatal("pool collided with existing singleton name")
	}

	// Script Execute vs ExecuteV1 pool spawn caps.
	if err := Execute(nil, io.Discard, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		return s.SpawnPool("choir", 2, "singer")
	}, func(Incoming) (Reply, error) { return Reply{}, nil }); err == nil {
		t.Fatal("v0 Script accepted SpawnPool")
	}

	if err := ExecuteV1(nil, io.Discard, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		if err := s.SpawnPool("choir", limits.V1.Actors, "singer"); err != nil {
			return err
		}
		if err := s.Spawn("extra", "extra"); err == nil {
			return errors.New("script allowed 16,385th actor")
		}
		// Return error to bypass render check since no exchanges ran.
		return errors.New("ok_spawn_verified")
	}, func(Incoming) (Reply, error) { return Reply{}, nil }); err == nil || err.Error() != "ok_spawn_verified" {
		t.Fatalf("unexpected ExecuteV1 spawn result: %v", err)
	}
}

func TestPoolGroupSendAdmissionAndTicketCap(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// 129 pool members x 508 rounds = 65,532 tickets (<= 65,536, each queue <= 512).
	// Round 0 blocks in the handler (only 129 handset pairs); rounds 1..507 stay queued.
	const members = 129
	var active atomic.Int32
	allEntered := make(chan struct{})
	m, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.Spawn("conductor", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnPool("choir", members, func(hctx context.Context, msg Message) (Reply, error) {
		if active.Add(1) == members {
			close(allEntered)
		}
		<-hctx.Done()
		return Reply{}, hctx.Err()
	}); err != nil {
		t.Fatal(err)
	}

	gf0, err := m.SendGroup("conductor", "choir", "r0", "say", []uint16{1})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-allEntered:
	case <-ctx.Done():
		t.Fatal("timed out waiting for pool handlers to enter:", ctx.Err())
	}

	// Queue rounds r1..r507 (507 * 129 = 65,403; total 65,532 tickets).
	const totalRounds = 508
	groupFutures := []*GroupFuture{gf0}
	for r := 1; r < totalRounds; r++ {
		gf, err := m.SendGroup("conductor", "choir", fmt.Sprintf("r%d", r), "say", []uint16{1})
		if err != nil {
			t.Fatalf("round %d rejected at %d tickets: %v", r, r*members, err)
		}
		groupFutures = append(groupFutures, gf)
	}
	if got := len(m.tickets); got != totalRounds*members {
		t.Fatalf("expected %d tickets, got %d", totalRounds*members, got)
	}

	// Next group send (65,532 + 129 = 65,661 > 65,536) must fail atomically.
	if _, err := m.SendGroup("conductor", "choir", "overflow", "say", []uint16{1}); err == nil {
		t.Fatal("accepted group send exceeding v1 ticket cap")
	}
	if len(m.tickets) != totalRounds*members || m.groups["overflow"] {
		t.Fatal("rejected group send mutated mesh ticket state")
	}

	// Fill the remaining 4 tickets up to exactly 65,536 via singleton sends.
	var singles []*Future
	for i := range limits.V1.Tickets - totalRounds*members {
		f, err := m.Send("conductor", fmt.Sprintf("choir[%d]", i), fmt.Sprintf("tail%d", i), "say", []uint16{2})
		if err != nil {
			t.Fatalf("tail singleton %d failed: %v", i, err)
		}
		singles = append(singles, f)
	}
	if len(m.tickets) != limits.V1.Tickets {
		t.Fatalf("expected %d tickets, got %d", limits.V1.Tickets, len(m.tickets))
	}
	// choir[4] only has 507 queued (< 512), so rejection must be from the 65,536 cap.
	if _, err := m.Send("conductor", "choir[4]", "over_cap", "say", []uint16{2}); err == nil {
		t.Fatal("accepted 65,537th ticket")
	}

	m.Close()
	for i, gf := range groupFutures {
		if _, err := gf.AwaitAll(t.Context(), 0); !errors.Is(err, context.Canceled) {
			t.Fatalf("group future %d did not observe cancel: %v", i, err)
		}
	}
	for i, f := range singles {
		if _, err := f.Await(t.Context()); !errors.Is(err, context.Canceled) {
			t.Fatalf("single future %d did not observe cancel: %v", i, err)
		}
	}
}

func TestPoolGroupSendAtomicityAndValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	m, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	blocked := make(chan struct{})
	if err := m.Spawn("conductor", meshEcho); err != nil {
		t.Fatal(err)
	}
	if err := m.SpawnPool("choir", limits.V1.Actors-1, func(hctx context.Context, msg Message) (Reply, error) {
		if msg.Index == 0 {
			close(blocked)
			<-hctx.Done()
			return Reply{}, hctx.Err()
		}
		return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 1}, nil
	}); err != nil {
		t.Fatal(err)
	}

	// Block choir[0] (1 handset pair) and fill its 512-slot mailbox.
	if _, err := m.Send("conductor", "choir[0]", "head", "say", []uint16{1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for i := range limits.V1.MailboxDepth {
		if _, err := m.Send("conductor", "choir[0]", fmt.Sprintf("fill%d", i), "say", []uint16{1}); err != nil {
			t.Fatalf("fill %d failed: %v", i, err)
		}
	}
	beforeTickets := len(m.tickets)

	// Group send across 16,383 members must fail atomically without touching choir[1..16382].
	if _, err := m.SendGroup("conductor", "choir", "round", "say", []uint16{1}); err == nil {
		t.Fatal("accepted group send when choir[0] mailbox was full")
	}
	if len(m.tickets) != beforeTickets || m.groups["round"] {
		t.Fatal("failed group send consumed tickets")
	}
	if m.boxes["choir[1]"].queued() != 0 || m.boxes["choir[16382]"].queued() != 0 {
		t.Fatal("failed group send enqueued partial member requests")
	}

	// Invalid SendGroup / Send combinations.
	for _, tc := range []struct {
		from, toPool, ticket, kind string
		tokens                     []uint16
	}{
		{"choir", "choir", "t1", "say", []uint16{1}},                       // from is a pool
		{"choir[1]", "choir", "t2", "say", []uint16{1}},                    // member of destination pool
		{"conductor", "conductor", "t3", "say", []uint16{1}},               // destination is singleton
		{"conductor", "choir[1]", "t4", "say", []uint16{1}},                // destination is member
		{"conductor", "choir", strings.Repeat("t", 60), "say", []uint16{1}}, // t..t[16382] > 64 chars
		{"conductor", "choir", "t5", "echo", []uint16{1}},                  // bad kind
		{"conductor", "choir", "t6", "say", nil},                           // empty payload
		{"conductor", "choir", "t7", "say", make([]uint16, limits.V1.FrameSymbols+1)},
		{"conductor", "choir", "t8", "say", []uint16{16}},
	} {
		if _, err := m.SendGroup(tc.from, tc.toPool, tc.ticket, tc.kind, tc.tokens); err == nil {
			t.Fatalf("accepted invalid group send %+v", tc)
		}
	}
	if _, err := m.Send("conductor", "choir", "solo_pool", "say", []uint16{1}); err == nil {
		t.Fatal("singleton Send accepted pool name as recipient")
	}
	if _, err := m.Send("choir[1]", "choir[1]", "self", "say", []uint16{1}); err == nil {
		t.Fatal("accepted self-send on pool member")
	}
}

func TestPoolGroupAwaitAll(t *testing.T) {
	// Success: all N return identical tokens (even across <echo>/<refer>), trace in ascending index order.
	var jsonOut bytes.Buffer
	err := ExecuteV1([]string{"-json"}, &jsonOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		if err := s.Spawn("conductor", "lead"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 5, "singer"); err != nil {
			return err
		}
		if err := s.SendGroup("conductor", "choir", "round", "say", "", []uint16{4, 1}); err != nil {
			return err
		}
		// Unawaited group ticket cannot expose Replied/Members yet.
		if _, err := s.Replied("round"); err == nil {
			return errors.New("read replied before await")
		}
		if _, err := s.Members("round"); err == nil {
			return errors.New("read members before await")
		}
		if _, err := s.Await("round"); err == nil {
			return errors.New("plain Await accepted group ticket")
		}

		got, err := s.AwaitGroupAll("round", 5*time.Second)
		if err != nil {
			return err
		}
		if !slices.Equal(got, []uint16{4, 1}) {
			return fmt.Errorf("unexpected all reply %v", got)
		}
		replied, err := s.Replied("round")
		if err != nil || replied != 5 {
			return fmt.Errorf("replied=%d err=%v", replied, err)
		}
		members, err := s.Members("round")
		if err != nil || members != 5 {
			return fmt.Errorf("members=%d err=%v", members, err)
		}
		// Double consumption must fail.
		if _, err := s.AwaitGroupAll("round", 0); err == nil {
			return errors.New("double awaited group ticket")
		}

		// Solo exchange with indexed member and Previous verification.
		if err := s.Send("conductor", "choir[3]", "solo", "say", "", []uint16{9, 9}); err != nil {
			return err
		}
		prev, err := s.Await("solo")
		if err != nil {
			return err
		}
		if !slices.Equal(prev, []uint16{4, 1}) {
			return fmt.Errorf("expected choir[3] previous [4 1], got %v", prev)
		}
		return nil
	}, func(in Incoming) (Reply, error) {
		if slices.Equal(in.Tokens, []uint16{9, 9}) {
			if in.Index != 3 || in.To != "choir[3]" {
				return Reply{}, fmt.Errorf("bad solo member %d %s", in.Index, in.To)
			}
			return Reply{Kind: "refer", Tokens: in.Previous, Line: 20}, nil
		}
		if in.To != fmt.Sprintf("choir[%d]", in.Index) {
			return Reply{}, fmt.Errorf("index/name mismatch %d vs %s", in.Index, in.To)
		}
		kind := "echo"
		if in.Index%2 == 1 {
			kind = "refer"
		}
		return Reply{Kind: kind, Tokens: in.Tokens, Line: 10 + in.Index}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify v1 JSON trace order and v0 rejection of indexed/grouped results.
	results, err := DecodeResultsV1(jsonOut.Bytes())
	if err != nil || len(results) != 6 {
		t.Fatalf("DecodeResultsV1 got %d results, err=%v", len(results), err)
	}
	for i := range 5 {
		r := results[i]
		if r.Group != "round" || r.Await != "all" || r.To != fmt.Sprintf("choir[%d]", i) || r.Ticket != fmt.Sprintf("round[%d]", i) {
			t.Fatalf("unexpected group result[%d]: %+v", i, r)
		}
	}
	if results[5].Group != "" || results[5].Await != "" || results[5].To != "choir[3]" || results[5].Ticket != "solo" {
		t.Fatalf("unexpected solo result: %+v", results[5])
	}
	if _, err := DecodeResults(jsonOut.Bytes()); err == nil {
		t.Fatal("v0 DecodeResults accepted v1 pool trace")
	}

	// Failure cases for AwaitGroupAll: disagreement, member failure, and late member.
	for _, tc := range []struct {
		name   string
		within time.Duration
	}{
		{"disagree", 5 * time.Second},
		{"member_fail", 5 * time.Second},
		{"late", 40 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releaseSlow := make(chan struct{})
			var out bytes.Buffer
			err := ExecuteV1([]string{"-json"}, &out, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
				defer close(releaseSlow)
				if err := s.Spawn("conductor", "lead"); err != nil {
					return err
				}
				if err := s.SpawnPool("choir", 4, "singer"); err != nil {
					return err
				}
				if err := s.SendGroup("conductor", "choir", "round", "say", "", []uint16{1}); err != nil {
					return err
				}
				_, err := s.AwaitGroupAll("round", tc.within)
				return err
			}, func(in Incoming) (Reply, error) {
				switch tc.name {
				case "disagree":
					if in.Index == 2 {
						return Reply{Kind: "echo", Tokens: []uint16{2}, Line: 1}, nil
					}
				case "member_fail":
					if in.Index == 1 {
						return Reply{}, errors.New("singer failed")
					}
				case "late":
					if in.Index == 3 {
						<-releaseSlow
					}
				}
				return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil
			})
			if err == nil || out.Len() != 0 {
				t.Fatalf("%s unexpectedly succeeded or emitted output: err=%v out=%q", tc.name, err, out.String())
			}
		})
	}
}

func TestPoolGroupAwaitAny(t *testing.T) {
	// Winner arrives even when other members fail or block past return.
	var jsonOut bytes.Buffer
	releaseSlow := make(chan struct{})
	var once sync.Once
	err := ExecuteV1([]string{"-json"}, &jsonOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		defer once.Do(func() { close(releaseSlow) })
		if err := s.Spawn("conductor", "lead"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 4, "singer"); err != nil {
			return err
		}
		if err := s.SendGroup("conductor", "choir", "race", "say", "", []uint16{7}); err != nil {
			return err
		}
		got, err := s.AwaitGroupAny("race", 5*time.Second)
		if err != nil {
			return err
		}
		if !slices.Equal(got, []uint16{7, 2}) {
			return fmt.Errorf("unexpected winner %v", got)
		}
		replied, err := s.Replied("race")
		if err != nil || replied != 1 {
			return fmt.Errorf("replied=%d err=%v", replied, err)
		}
		members, err := s.Members("race")
		if err != nil || members != 4 {
			return fmt.Errorf("members=%d err=%v", members, err)
		}
		return nil
	}, func(in Incoming) (Reply, error) {
		switch in.Index {
		case 0:
			return Reply{}, errors.New("member 0 failed")
		case 1:
			<-releaseSlow
			return Reply{Kind: "echo", Tokens: []uint16{7, 1}, Line: 2}, nil
		case 2:
			return Reply{Kind: "echo", Tokens: []uint16{7, 2}, Line: 3}, nil
		default:
			return Reply{}, errors.New("member 3 failed")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	results, err := DecodeResultsV1(jsonOut.Bytes())
	if err != nil || len(results) != 1 || results[0].To != "choir[2]" || results[0].Group != "race" || results[0].Await != "any" {
		t.Fatalf("unexpected any trace: err=%v results=%+v", err, results)
	}

	// All fail -> empty word, Replied=0, Members=3, 0 exchanges permitted in ExecuteV1.
	jsonOut.Reset()
	err = ExecuteV1([]string{"-json"}, &jsonOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		if err := s.Spawn("conductor", "lead"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 3, "singer"); err != nil {
			return err
		}
		if err := s.SendGroup("conductor", "choir", "allfail", "say", "", []uint16{5}); err != nil {
			return err
		}
		got, err := s.AwaitGroupAny("allfail", 0)
		if err != nil {
			return err
		}
		if got == nil || len(got) != 0 {
			return fmt.Errorf("expected non-nil empty word, got %#v", got)
		}
		replied, err := s.Replied("allfail")
		if err != nil || replied != 0 {
			return fmt.Errorf("replied=%d err=%v", replied, err)
		}
		members, err := s.Members("allfail")
		if err != nil || members != 3 {
			return fmt.Errorf("members=%d err=%v", members, err)
		}
		return nil
	}, func(Incoming) (Reply, error) {
		return Reply{}, errors.New("boom")
	})
	if err != nil {
		t.Fatal(err)
	}
	if results, err := DecodeResultsV1(jsonOut.Bytes()); err != nil || len(results) != 0 {
		t.Fatalf("expected valid empty v1 trace, got len=%d err=%v", len(results), err)
	}

	// Round deadline expiry -> empty word, Replied=0, program keeps running.
	var onceTimeout sync.Once
	releaseTimeout := make(chan struct{})
	jsonOut.Reset()
	err = ExecuteV1([]string{"-json"}, &jsonOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		defer onceTimeout.Do(func() { close(releaseTimeout) })
		if err := s.Spawn("conductor", "lead"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 3, "singer"); err != nil {
			return err
		}
		if err := s.SendGroup("conductor", "choir", "slow_round", "say", "", []uint16{1}); err != nil {
			return err
		}
		got, err := s.AwaitGroupAny("slow_round", 35*time.Millisecond)
		if err != nil {
			return err
		}
		if len(got) != 0 {
			return fmt.Errorf("expected empty reply on timeout, got %v", got)
		}
		if r, err := s.Replied("slow_round"); err != nil || r != 0 {
			return fmt.Errorf("replied=%d err=%v", r, err)
		}
		if m, err := s.Members("slow_round"); err != nil || m != 3 {
			return fmt.Errorf("members=%d err=%v", m, err)
		}
		onceTimeout.Do(func() { close(releaseTimeout) })
		if err := s.Send("conductor", "choir[0]", "followup", "say", "", []uint16{9}); err != nil {
			return err
		}
		after, err := s.Await("followup")
		if err != nil || !slices.Equal(after, []uint16{9}) {
			return fmt.Errorf("followup failed: %v %v", after, err)
		}
		return nil
	}, func(in Incoming) (Reply, error) {
		if slices.Equal(in.Tokens, []uint16{1}) {
			<-releaseTimeout
		}
		return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if results, err := DecodeResultsV1(jsonOut.Bytes()); err != nil || len(results) != 1 || results[0].Ticket != "followup" {
		t.Fatalf("unexpected continuation trace: err=%v results=%+v", err, results)
	}
}

func TestPoolGroupAwaitCountAndErrors(t *testing.T) {
	// Pool of 6:
	//  0 -> "yes" ([1])
	//  1 -> error (failed)
	//  2 -> "no" ([2])
	//  3 -> "" (abstain / empty <which>)
	//  4 -> late (blocked on releaseLate until AwaitGroupCount returns)
	//  5 -> "yes" ([1])
	releaseLate := make(chan struct{})
	var once sync.Once
	var fastReady sync.WaitGroup
	fastReady.Add(5)
	var jsonOut bytes.Buffer

	err := ExecuteV1([]string{"-json"}, &jsonOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		defer once.Do(func() { close(releaseLate) })
		if err := s.Spawn("conductor", "lead"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 6, "singer"); err != nil {
			return err
		}
		if err := s.SendGroup("conductor", "choir", "vote", "say", "", []uint16{1}); err != nil {
			return err
		}
		fastReady.Wait()
		yesCount, err := s.AwaitGroupCount("vote", []uint16{1}, 250*time.Millisecond)
		if err != nil {
			return err
		}
		if yesCount != 2 {
			return fmt.Errorf("expected 2 matching yes replies, got %d", yesCount)
		}
		replied, err := s.Replied("vote")
		if err != nil || replied != 4 {
			return fmt.Errorf("expected 4 verified replies (0,2,3,5), got %d (err=%v)", replied, err)
		}
		members, err := s.Members("vote")
		if err != nil || members != 6 {
			return fmt.Errorf("expected 6 members, got %d (err=%v)", members, err)
		}
		once.Do(func() { close(releaseLate) })

		// Second round counting empty replies ("").
		if err := s.SendGroup("conductor", "choir", "empty_vote", "say", "", []uint16{2}); err != nil {
			return err
		}
		emptyCount, err := s.AwaitGroupCount("empty_vote", nil, 5*time.Second)
		if err != nil {
			return err
		}
		if emptyCount != 1 {
			return fmt.Errorf("expected 1 empty reply (choir[3]), got %d", emptyCount)
		}
		if r, err := s.Replied("empty_vote"); err != nil || r != 5 {
			return fmt.Errorf("expected 5 verified replies (0,2,3,4,5), got %d (err=%v)", r, err)
		}
		return nil
	}, func(in Incoming) (Reply, error) {
		round1 := slices.Equal(in.Tokens, []uint16{1})
		if round1 && in.Index != 4 {
			fastReady.Done()
		}
		switch in.Index {
		case 0, 5:
			return Reply{Kind: "echo", Tokens: []uint16{1}, Line: 10}, nil
		case 1:
			return Reply{}, errors.New("member 1 failed")
		case 2:
			return Reply{Kind: "refer", Tokens: []uint16{2}, Line: 11}, nil
		case 3:
			return Reply{Kind: "which", Tokens: nil, Line: 12}, nil
		case 4:
			if round1 {
				<-releaseLate
			}
			return Reply{Kind: "echo", Tokens: []uint16{1}, Line: 13}, nil
		}
		return Reply{}, errors.New("unexpected index")
	})
	if err != nil {
		t.Fatal(err)
	}

	results, err := DecodeResultsV1(jsonOut.Bytes())
	if err != nil || len(results) != 9 {
		t.Fatalf("expected 9 verified results (4+5), got %d err=%v", len(results), err)
	}
	wantRound1 := []string{"choir[0]", "choir[2]", "choir[3]", "choir[5]"}
	for i, wantTo := range wantRound1 {
		if results[i].To != wantTo || results[i].Group != "vote" || results[i].Await != "count" {
			t.Fatalf("round1[%d] = %+v, want To=%s Group=vote Await=count", i, results[i], wantTo)
		}
	}
	wantRound2 := []string{"choir[0]", "choir[2]", "choir[3]", "choir[4]", "choir[5]"}
	for i, wantTo := range wantRound2 {
		if results[4+i].To != wantTo || results[4+i].Group != "empty_vote" || results[4+i].Await != "count" {
			t.Fatalf("round2[%d] = %+v, want To=%s Group=empty_vote Await=count", i, results[4+i], wantTo)
		}
	}

	// Unawaited group ticket and negative within must fail.
	// Unawaited group ticket, negative within, member-to-member send, and RenderV1 text output.
	var textOut bytes.Buffer
	err = ExecuteV1(nil, &textOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		if err := s.Spawn("conductor", "lead"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 3, "singer"); err != nil {
			return err
		}
		if err := s.Send("choir[1]", "choir[2]", "peer", "say", "", []uint16{4, 5}); err != nil {
			return err
		}
		got, err := s.Await("peer")
		if err != nil || !slices.Equal(got, []uint16{4, 5}) {
			return fmt.Errorf("peer exchange failed: %v %v", got, err)
		}
		if err := s.SendGroup("conductor", "choir", "r", "say", "", []uint16{1}); err != nil {
			return err
		}
		n, err := s.AwaitGroupCount("r", []uint16{1}, 0)
		if err != nil || n != 3 {
			return fmt.Errorf("count=%d err=%v", n, err)
		}
		return nil
	}, func(in Incoming) (Reply, error) {
		if in.To == "choir[2]" && in.Index != 2 {
			return Reply{}, fmt.Errorf("wrong index %d for choir[2]", in.Index)
		}
		return Reply{Kind: "echo", Tokens: in.Tokens, Line: 3}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"choir[1] → choir[2]", "r[2]", "conductor → choir[2]", "4 actors  4 exchanges  8 verified frames"} {
		if !strings.Contains(textOut.String(), want) {
			t.Fatalf("missing %q in RenderV1 text output:\n%s", want, textOut.String())
		}
	}

	for _, tc := range []struct {
		name string
		fn   func(*Script) error
	}{
		{"unawaited_group", func(s *Script) error {
			if err := s.Spawn("c", "c"); err != nil {
				return err
			}
			if err := s.SpawnPool("p", 2, "p"); err != nil {
				return err
			}
			return s.SendGroup("c", "p", "r", "say", "", []uint16{1})
		}},
		{"negative_within", func(s *Script) error {
			if err := s.Spawn("c", "c"); err != nil {
				return err
			}
			if err := s.SpawnPool("p", 2, "p"); err != nil {
				return err
			}
			if err := s.SendGroup("c", "p", "r", "say", "", []uint16{1}); err != nil {
				return err
			}
			_, err := s.AwaitGroupCount("r", []uint16{1}, -time.Millisecond)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ExecuteV1(nil, io.Discard, io.Discard, meshTestDigest, "", 0, tc.fn, func(in Incoming) (Reply, error) {
				return Reply{Kind: "echo", Tokens: in.Tokens, Line: 1}, nil
			}); err == nil {
				t.Fatalf("%s unexpectedly succeeded", tc.name)
			}
		})
	}
}

func TestPoolDomainSeparation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	m0, err := NewMesh(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m0.Close()
	m1, err := NewMeshV1(ctx, meshTestDigest)
	if err != nil {
		t.Fatal(err)
	}
	defer m1.Close()
	if m0.domain != "fari/actor/1" || m1.domain != "fari/actor/2" {
		t.Fatalf("unexpected mesh domains v0=%q v1=%q", m0.domain, m1.domain)
	}
	for _, m := range []*Mesh{m0, m1} {
		if err := m.Spawn("a", meshEcho); err != nil {
			t.Fatal(err)
		}
		if err := m.Spawn("b", meshEcho); err != nil {
			t.Fatal(err)
		}
	}
	r0, err := func() (Result, error) {
		f, err := m0.Send("a", "b", "t", "say", []uint16{1})
		if err != nil {
			return Result{}, err
		}
		return f.Await(ctx)
	}()
	if err != nil {
		t.Fatal(err)
	}
	r1, err := func() (Result, error) {
		f, err := m1.Send("a", "b", "t", "say", []uint16{1})
		if err != nil {
			return Result{}, err
		}
		return f.Await(ctx)
	}()
	if err != nil {
		t.Fatal(err)
	}
	if r0.Request.Root == r1.Request.Root || r0.Response.Root == r1.Response.Root {
		t.Fatal("v0 and v1 actor exchanges produced identical Nexum roots")
	}
}
