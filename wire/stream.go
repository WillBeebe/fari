package main

import "errors"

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

const maxStream = 4096

func (r *replica) check(t turn) error {
	if !t.valid() {
		return errors.New("invalid frame")
	}
	ref, found := r.seen[t.ReplyTo]
	if t.ReplyTo != "" && !found {
		return errors.New("unknown reference in this circuit")
	}
	p, open := r.pending[t.From]
	n := len(t.Tokens)
	if t.Kind == "part" || t.Kind == "end" || t.Kind == "cancel" {
		if !open && t.Kind != "part" {
			return errors.New("no pending stream for this sender")
		}
		if open && t.ReplyTo != p.tail {
			return errors.New("expected the latest part from this sender")
		}
		if p.size+n > maxStream {
			return errors.New("stream exceeds 4096 tokens")
		}
		if t.Kind == "cancel" && n > 0 {
			return errors.New("cancel carries no tokens")
		}
		if t.Kind == "part" && n == 0 {
			return errors.New("empty part")
		}
		if open {
			return nil // Only continuations and terminals can cite a part.
		}
	}
	if ref.kind == "part" || ref.kind == "cancel" {
		return errors.New("cannot cite unfinished or cancelled speech")
	}
	switch t.Kind {
	case "say", "teach", "part":
		if n == 0 {
			return errors.New("empty utterance")
		}
	case "refer", "echo":
		if !found {
			return errors.New("missing reference")
		}
	case "which":
		if !found || ref.sender == t.From || ref.kind == "which" {
			return errors.New("which must cite a peer utterance")
		}
	case "clarify":
		if ref.kind != "which" || ref.sender == t.From || ref.answered || n == 0 {
			return errors.New("clarify must answer a pending peer question with tokens")
		}
	default:
		return errors.New("unknown Fari frame kind")
	}
	return nil
}

// Called only after the signature and graph merge succeed.
func (r *replica) advance(t turn) {
	r.seen[r.last] = reference{sender: t.From, kind: t.Kind}
	switch t.Kind {
	case "part":
		r.pending[t.From] = fragment{r.last, r.pending[t.From].size + len(t.Tokens)}
	case "end", "cancel":
		delete(r.pending, t.From)
	case "clarify":
		q := r.seen[t.ReplyTo]
		q.answered = true
		r.seen[t.ReplyTo] = q
	}
}
