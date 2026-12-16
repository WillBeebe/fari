package link

import (
	"errors"
	"fmt"
	"maps"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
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

var (
	maxTokens = limits.V0.FrameSymbols
	maxStream = limits.V0.StreamSymbols
)

// Checker applies the Fari v0 frame grammar without opening a circuit or
// retaining payloads. The zero value represents an empty conversation.
// Use Clone to fork the state before checking alternate control paths.
type Checker struct {
	seen    map[string]reference
	pending map[string]fragment
}

// Clone returns an independent snapshot.
func (c Checker) Clone() Checker {
	return Checker{seen: maps.Clone(c.seen), pending: maps.Clone(c.pending)}
}

// Accept checks and records one frame. Each synthetic id must be a fresh
// 64-digit hex string. Use an empty replyTo for frames without a reference.
// A rejected frame leaves the admitted prefix unchanged.
func (c *Checker) Accept(from, kind string, count int, replyTo, id string) error {
	if !isHex(id, 64) {
		return errors.New("invalid frame ID")
	}
	if _, ok := c.seen[id]; ok {
		return errors.New("duplicate frame ID")
	}
	if err := c.checkFrame(from, kind, count, replyTo); err != nil {
		return err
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

func (r *replica) check(t turn) error {
	if t.Tokens == nil || !isHex(t.Salt, 32) {
		return errors.New("invalid frame")
	}
	return r.checkFrame(t.From, t.Kind, len(t.Tokens), t.ReplyTo)
}

func (r *Checker) checkFrame(from, kind string, n int, replyTo string) error {
	if (from != "a" && from != "b") || n < 0 || n > maxTokens || (replyTo != "" && !isHex(replyTo, 64)) {
		return errors.New("invalid frame")
	}
	ref, found := r.seen[replyTo]
	if replyTo != "" && !found {
		return errors.New("unknown reference in this circuit")
	}
	p, open := r.pending[from]

	if kind == "part" || kind == "end" || kind == "cancel" {
		if !open && kind != "part" {
			return errors.New("no pending stream for this sender")
		}
		if open && replyTo != p.tail {
			return errors.New("expected the latest part from this sender")
		}
		if p.size+n > maxStream {
			return fmt.Errorf("stream exceeds %d tokens", maxStream)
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
		r.pending = make(map[string]fragment)
	}
	r.seen[id] = reference{sender: from, kind: kind}
	switch kind {
	case "part":
		r.pending[from] = fragment{id, r.pending[from].size + n}
	case "end", "cancel":
		delete(r.pending, from)
	case "clarify":
		q := r.seen[replyTo]
		q.answered = true
		r.seen[replyTo] = q
	}
}
