package link

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/nexum/v3/nex"
)

func TestPairReceiptAndLifetime(t *testing.T) {
	var saved Pair
	done := errors.New("callback complete")
	err := WithPair(nex.Hash("native pair"), func(p *Pair) error {
		saved = *p
		var last Receipt
		send := func(from, kind string, tokens []uint16, ref string) Receipt {
			t.Helper()
			r, err := p.Send(from, kind, tokens, ref)
			if err != nil {
				t.Fatal(err)
			}
			if r.From != from || r.Kind != kind || r.ReplyTo != ref ||
				!isHex(r.ID, 64) || !isHex(r.Root, 64) || r.ID == last.ID ||
				r.Root == last.Root || r.Seq != last.Seq+1 {
				t.Fatalf("bad verified receipt %+v after %+v", r, last)
			}
			last = r
			return r
		}
		a := send("a", "part", []uint16{1, 2}, "")
		b := send("b", "part", []uint16{7}, "")
		a.Tokens[0] = 99 // Caller-owned slices must never affect reassembly.
		if _, err := p.Send("b", "refer", nil, a.ID); err == nil {
			t.Fatal("cited an unfinished part")
		}
		a2 := send("a", "part", []uint16{3}, a.ID)
		if _, err := p.Send("a", "end", nil, a.ID); err == nil {
			t.Fatal("ended from a stale fragment")
		}
		send("b", "cancel", nil, b.ID)
		end := send("a", "end", []uint16{65535}, a2.ID)
		if !slices.Equal(end.Tokens, []uint16{1, 2, 3, 65535}) {
			t.Fatalf("end lost or mixed a fragment: %v", end.Tokens)
		}
		b2 := send("b", "part", []uint16{9}, end.ID)
		if got := send("b", "end", nil, b2.ID); !slices.Equal(got.Tokens, []uint16{9}) {
			t.Fatalf("cancel leaked into next stream: %v", got.Tokens)
		}
		q := send("b", "which", nil, end.ID)
		send("a", "clarify", end.Tokens, q.ID)
		if _, err := p.Send("a", "clarify", end.Tokens, q.ID); err == nil {
			t.Fatal("answered a question twice")
		}
		return done
	})
	if !errors.Is(err, done) {
		t.Fatalf("lost callback error: %v", err)
	}
	for _, p := range []*Pair{nil, {}, &saved} {
		if _, err := p.Send("a", "say", []uint16{1}, ""); err == nil {
			t.Fatal("sent without a live pair")
		}
	}
}

func TestPairStopsAfterUnverifiedDelivery(t *testing.T) {
	err := WithPair(nex.Hash("divergence"), func(p *Pair) error {
		// The sender admits the turn before the receiver notices its ledger
		// is different. A local retry would no longer share the same prefix.
		p.s.b.ledger = nex.Hash("other")
		if _, err := p.Send("a", "say", []uint16{1}, ""); err == nil {
			t.Fatal("reported success for divergent ledgers")
		}
		if p.s.a.seq != 1 || p.s.b.seq != 0 {
			t.Fatal("did not reach a partially delivered turn")
		}
		if _, err := p.Send("a", "say", []uint16{2}, ""); err == nil || p.s.a.seq != 1 {
			t.Fatal("failed to close after ambiguous delivery")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckerClonesAndRejections(t *testing.T) {
	var c Checker
	id := func(i int) string { return fmt.Sprintf("%064x", i) }
	accept := func(c *Checker, who, kind string, n int, ref, key string) {
		t.Helper()
		if err := c.Accept(who, kind, n, ref, key); err != nil {
			t.Fatalf("rejected %s %s: %v", who, kind, err)
		}
	}
	reject := func(c *Checker, who, kind string, n int, ref, key string) {
		t.Helper()
		if err := c.Accept(who, kind, n, ref, key); err == nil {
			t.Fatalf("accepted %s %s, count %d, ref %q, id %q", who, kind, n, ref, key)
		}
	}
	reject(&c, "a", "say", 1, "", strings.Repeat("x", 64))
	reject(&c, "a", "say", 1, "", "")
	reject(&c, "a", "say", -1, "", id(1))
	reject(&c, "a", "say", 257, "", id(1))
	reject(&c, "a", "say", 1, id(1), id(1))
	accept(&c, "a", "say", 1, "", id(1))
	reject(&c, "b", "which", 0, id(1), id(1))
	accept(&c, "b", "which", 0, id(1), id(2))
	accept(&c, "b", "part", 2, "", id(3))
	branch := c.Clone()
	accept(&branch, "a", "clarify", 1, id(2), id(4))
	reject(&branch, "a", "clarify", 1, id(2), id(5))
	accept(&branch, "b", "cancel", 0, id(3), id(5))
	if branch.Finish() != nil || c.Finish() == nil {
		t.Fatal("branch advanced another path's pending streams")
	}
	accept(&c, "a", "clarify", 2, id(2), id(4))
	accept(&c, "b", "end", 1, id(3), id(5))
	if err := c.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckerStreamLimit(t *testing.T) {
	var c Checker
	var tail string
	for i := 1; i <= 16; i++ {
		id := fmt.Sprintf("%064x", i)
		if err := c.Accept("a", "part", 256, tail, id); err != nil {
			t.Fatal(err)
		}
		tail = id
	}
	end := nex.Hash("end")
	if err := c.Accept("a", "end", 1, tail, end); err == nil {
		t.Fatal("admitted more than 4096 symbols")
	}
	if err := c.Accept("a", "end", 0, tail, end); err != nil {
		t.Fatal(err)
	}
}

func TestCheckerV1AndMergeAPI(t *testing.T) {
	id := func(i int) string { return fmt.Sprintf("%064x", i) }
	v1 := NewCheckerV1()
	if err := v1.Accept("a", "say", 4096, "", id(1)); err != nil {
		t.Fatalf("v1 rejected 4096 tokens: %v", err)
	}
	if err := v1.Accept("a", "say", 4097, "", id(2)); err == nil {
		t.Fatal("v1 accepted 4097 tokens")
	}
	v1Clone := v1.Clone()
	if err := v1Clone.Accept("a", "say", 4096, "", id(3)); err != nil {
		t.Fatalf("cloned v1 checker lost v1 frame limit: %v", err)
	}
	var tail string
	for i := 1; i <= 16; i++ {
		fid := id(100 + i)
		if err := v1.Accept("a", "part", 4096, tail, fid); err != nil {
			t.Fatalf("v1 part %d failed: %v", i, err)
		}
		tail = fid
	}
	if err := v1.Accept("a", "end", 1, tail, id(200)); err == nil {
		t.Fatal("v1 accepted 65537 assembled symbols")
	}
	if err := v1.Accept("a", "end", 0, tail, id(201)); err != nil {
		t.Fatalf("v1 rejected 65536 assembled symbols: %v", err)
	}

	// Retain and Join OR-join answered state across branches.
	var base Checker
	base.Retain(map[string]bool{id(1): true}) // safe no-op on nil map
	if err := base.Accept("a", "say", 1, "", id(1)); err != nil {
		t.Fatal(err)
	}
	if err := base.Accept("b", "which", 0, id(1), id(2)); err != nil {
		t.Fatal(err)
	}
	thenArm := base.Clone()
	elseArm := base.Clone()
	if err := thenArm.Accept("a", "clarify", 1, id(2), id(3)); err != nil {
		t.Fatal(err)
	}
	if err := elseArm.Accept("b", "say", 1, "", id(4)); err != nil {
		t.Fatal(err)
	}
	live := map[string]bool{id(1): true, id(2): true}
	thenArm.Retain(live)
	elseArm.Retain(live)
	if err := thenArm.Join(elseArm); err != nil {
		t.Fatalf("Join failed: %v", err)
	}
	// id(2) was answered in thenArm, so OR-join keeps it answered.
	if err := thenArm.Accept("a", "clarify", 1, id(2), id(5)); err == nil {
		t.Fatal("OR-joined checker allowed re-clarifying answered question")
	}
	// Reverse direction (unanswered base joining answered other) also sets answered.
	if err := elseArm.Join(thenArm); err != nil {
		t.Fatalf("reverse Join failed: %v", err)
	}
	if err := elseArm.Accept("a", "clarify", 1, id(2), id(6)); err == nil {
		t.Fatal("reverse OR-joined checker allowed re-clarifying answered question")
	}
	// Forgoten arm-local id(3)/id(4) can no longer be cited by Retain callers.
	if err := thenArm.Accept("b", "echo", 0, id(4), id(7)); err == nil {
		t.Fatal("retained forgotten arm-local frame")
	}

	// Join into zero Checker initializes maps safely for subsequent part frames.
	var empty Checker
	if err := empty.Join(thenArm); err != nil {
		t.Fatalf("Join into zero Checker failed: %v", err)
	}
	if err := empty.Accept("a", "part", 1, "", id(8)); err != nil {
		t.Fatalf("Accept part after Join into zero Checker failed: %v", err)
	}

	// Error cases leave receiver unchanged.
	if err := empty.Join(elseArm); err == nil {
		t.Fatal("Join succeeded with open pending stream on receiver")
	}
	var openOther Checker
	_ = openOther.Accept("a", "part", 1, "", id(1))
	if err := elseArm.Join(openOther); err == nil {
		t.Fatal("Join succeeded with open pending stream on other")
	}
	if err := elseArm.Join(NewCheckerV1()); err == nil {
		t.Fatal("Join succeeded with mismatched limits")
	}
	var conflict Checker
	_ = conflict.Accept("b", "say", 1, "", id(1))
	if err := elseArm.Join(conflict); err == nil {
		t.Fatal("Join succeeded with conflicting sender")
	}
	// Conflict must not partially mutate receiver.
	var partial, partialConflict Checker
	_ = partial.Accept("a", "say", 1, "", id(1))
	_ = partialConflict.Accept("a", "say", 1, "", id(10))
	_ = partialConflict.Accept("b", "say", 1, "", id(1))
	if err := partial.Join(partialConflict); err == nil {
		t.Fatal("Join succeeded with conflicting frame")
	}
	if err := partial.Accept("b", "echo", 0, id(10), id(11)); err == nil {
		t.Fatal("failed Join mutated receiver with disjoint frame")
	}
}

func TestPairV1Limits(t *testing.T) {
	if err := WithPair(nex.Hash("v0 rejects 257"), func(p *Pair) error {
		if _, err := p.Send("a", "say", make([]uint16, limits.V0.FrameSymbols+1), ""); err == nil {
			t.Fatal("v0 pair accepted 257 tokens")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	err := WithPairV1(nex.Hash("v1 full stream"), func(p *Pair) error {
		maxToks := slices.Repeat([]uint16{65535}, limits.V1.FrameSymbols)
		r, err := p.Send("a", "say", maxToks, "")
		if err != nil {
			return fmt.Errorf("v1 4096-token say: %w", err)
		}
		if len(r.Tokens) != limits.V1.FrameSymbols {
			return fmt.Errorf("got %d tokens, want %d", len(r.Tokens), limits.V1.FrameSymbols)
		}
		if _, err := p.Send("a", "say", make([]uint16, limits.V1.FrameSymbols+1), ""); err == nil {
			return fmt.Errorf("v1 pair accepted 4097 tokens")
		}
		var tail string
		for i := range 16 {
			part, err := p.Send("b", "part", maxToks, tail)
			if err != nil {
				return fmt.Errorf("v1 part %d: %w", i, err)
			}
			tail = part.ID
		}
		if _, err := p.Send("b", "end", []uint16{1}, tail); err == nil {
			return fmt.Errorf("v1 pair accepted 65537 assembled tokens")
		}
		end, err := p.Send("b", "end", nil, tail)
		if err != nil {
			return fmt.Errorf("v1 65536 end: %w", err)
		}
		if len(end.Tokens) != limits.V1.StreamSymbols {
			return fmt.Errorf("assembled %d tokens, want %d", len(end.Tokens), limits.V1.StreamSymbols)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
