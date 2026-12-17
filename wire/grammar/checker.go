// Package grammar checks Fari frame sequences independently of signing and transport.
package grammar

import (
	"errors"
	"fmt"
	"maps"

	"github.com/WillBeebe/fari/wire/limits"
)

// Both replicas validate frame grammar against their own admitted prefix.
// Retain identifiers and lengths, never the token payload in the bridge.
type reference struct {
	sender, kind string
	answered     bool
}

type fragment struct {
	tail string
	size int
}

// Checker applies the Fari frame grammar without opening a circuit or
// retaining payloads. The zero value represents an empty v0 conversation.
// Use NewCheckerV1 for Fari 2 / fari/stream/v1 limits, and Clone to fork the
// state before checking alternate control paths.
type Checker struct {
	seen    map[string]reference
	pending map[string]fragment
	lim     *limits.Limits
}

// NewCheckerV1 returns a Checker configured with Fari 2 / fari/stream/v1 limits.
func NewCheckerV1() Checker {
	return Checker{lim: &limits.V1}
}

func (c *Checker) bounds() *limits.Limits {
	if c.lim == nil {
		return &limits.V0
	}
	return c.lim
}

// Limits returns a copy of the profile that was selected when the checker was created.
func (c Checker) Limits() limits.Limits {
	if c.lim == nil {
		return limits.V0
	}
	return *c.lim
}

// Clone returns an independent snapshot preserving protocol limits.
func (c Checker) Clone() Checker {
	var seen map[string]reference
	if len(c.seen) > 0 {
		seen = maps.Clone(c.seen)
	}
	var pending map[string]fragment
	if len(c.pending) > 0 {
		pending = maps.Clone(c.pending)
	}
	return Checker{seen: seen, pending: pending, lim: c.lim}
}

// Retain deletes any recorded frame ID not present in keep.
func (c *Checker) Retain(keep map[string]bool) {
	for id := range c.seen {
		if !keep[id] {
			delete(c.seen, id)
		}
	}
}

type joinUndo struct {
	id    string
	added bool
}

// Join OR-joins other's answered state into c across matching frames and merges
// disjoint frame records. Both checkers must have no unfinished streams and the
// same protocol limits. On error, c is left unchanged.
func (c *Checker) Join(other Checker) error {
	if len(c.pending) != 0 || len(other.pending) != 0 {
		return errors.New("cannot join checkers with unfinished streams")
	}
	bc, bo := c.bounds(), other.bounds()
	if bc != bo && *bc != *bo {
		return errors.New("cannot join checkers with mismatched limits")
	}
	if len(other.seen) == 0 {
		return nil
	}
	if len(c.seen) == 0 {
		c.seen = maps.Clone(other.seen)
		return nil
	}
	var undoBuf [16]joinUndo
	undo := undoBuf[:0]
	for id, ref := range other.seen {
		if cur, ok := c.seen[id]; ok {
			if cur.sender != ref.sender || cur.kind != ref.kind {
				for _, u := range undo {
					if u.added {
						delete(c.seen, u.id)
					} else {
						prev := c.seen[u.id]
						prev.answered = false
						c.seen[u.id] = prev
					}
				}
				return errors.New("cannot join checkers with conflicting frame history")
			}
			if !cur.answered && ref.answered {
				cur.answered = true
				c.seen[id] = cur
				undo = append(undo, joinUndo{id: id})
			}
		} else {
			c.seen[id] = ref
			undo = append(undo, joinUndo{id: id, added: true})
		}
	}
	return nil
}

// Accept checks and records one frame. Each synthetic id must be a fresh
// 64-digit hex string. Use an empty replyTo for frames without a reference.
// A rejected frame leaves the admitted prefix unchanged.
func (c *Checker) Accept(from, kind string, count int, replyTo, id string) error {
	return c.AcceptVerified(from, kind, count, replyTo, id, nil)
}

// AcceptVerified checks all preconditions before calling verify, then advances
// the prefix only on success. The callback must not modify the checker.
func (c *Checker) AcceptVerified(from, kind string, count int, replyTo, id string, verify func() error) error {
	if !isHex(id, 64) {
		return errors.New("invalid frame ID")
	}
	if _, ok := c.seen[id]; ok {
		return errors.New("duplicate frame ID")
	}
	if err := c.Check(from, kind, count, replyTo); err != nil {
		return err
	}
	if verify != nil {
		if err := verify(); err != nil {
			return err
		}
	}
	c.advance(id, from, kind, count, replyTo)
	return nil
}

// Finish reports an unfinished stream on either side. An unanswered question
// is legal and is distinct from unfinished speech.
func (c *Checker) Finish() error {
	if len(c.pending) != 0 {
		return errors.New("unfinished stream requires end or cancel")
	}
	return nil
}

// Check validates a pending frame without advancing the conversation.
func (r *Checker) Check(from, kind string, n int, replyTo string) error {
	lim := r.bounds()
	if (from != "a" && from != "b") || n < 0 || n > lim.FrameSymbols {
		return errors.New("invalid frame")
	}
	var ref reference
	var found bool
	if replyTo != "" {
		if !isHex(replyTo, 64) {
			return errors.New("invalid frame")
		}
		ref, found = r.seen[replyTo]
		if !found {
			return errors.New("unknown reference in this circuit")
		}
	}
	var p fragment
	var open bool
	if len(r.pending) > 0 {
		p, open = r.pending[from]
	}

	if kind == "part" || kind == "end" || kind == "cancel" {
		if !open && kind != "part" {
			return errors.New("no pending stream for this sender")
		}
		if open && replyTo != p.tail {
			return errors.New("expected the latest part from this sender")
		}
		if p.size+n > lim.StreamSymbols {
			return fmt.Errorf("stream exceeds %d tokens", lim.StreamSymbols)
		}
		if kind == "cancel" && n > 0 {
			return errors.New("cancel carries no tokens")
		}
		if kind == "part" && n == 0 {
			return errors.New("empty part")
		}
		if open {
			return nil // Only continuations and terminals can cite a part.
		}
	}
	if ref.kind == "part" || ref.kind == "cancel" {
		return errors.New("cannot cite unfinished or cancelled speech")
	}
	switch kind {
	case "say", "teach", "part":
		if n == 0 {
			return errors.New("empty utterance")
		}
	case "refer", "echo":
		if !found {
			return errors.New("missing reference")
		}
	case "which":
		if !found || ref.sender == from || ref.kind == "which" {
			return errors.New("which must cite a peer utterance")
		}
	case "clarify":
		if ref.kind != "which" || ref.sender == from || ref.answered || n == 0 {
			return errors.New("clarify must answer a pending peer question with tokens")
		}
	default:
		return errors.New("unknown Fari frame kind")
	}
	return nil
}

// Runtime replicas advance only after signature verification and graph merge.
func (r *Checker) advance(id, from, kind string, n int, replyTo string) {
	if r.seen == nil {
		r.seen = make(map[string]reference)
	}
	r.seen[id] = reference{sender: from, kind: kind}
	switch kind {
	case "part":
		if r.pending == nil {
			r.pending = make(map[string]fragment)
		}
		r.pending[from] = fragment{id, r.pending[from].size + n}
	case "end", "cancel":
		delete(r.pending, from)
	case "clarify":
		q := r.seen[replyTo]
		q.answered = true
		r.seen[replyTo] = q
	}
}

func isHex(s string, size int) bool {
	if len(s) != size || size&1 != 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c-'0' > 9 && (c|0x20)-'a' > 5 {
			return false
		}
	}
	return true
}
