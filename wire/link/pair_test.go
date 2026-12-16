package link

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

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
