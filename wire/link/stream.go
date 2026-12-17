package link

import (
	"errors"

	"github.com/WillBeebe/fari/wire/grammar"
)

// Checker is the transport-independent grammar checker. Its zero value selects v0.
type Checker = grammar.Checker

// NewCheckerV1 selects the Fari 2 grammar limits.
func NewCheckerV1() Checker { return grammar.NewCheckerV1() }

func (r *replica) check(t turn) error {
	if t.Tokens == nil || !isHex(t.Salt, 32) {
		return errors.New("invalid frame")
	}
	return r.Check(t.From, t.Kind, len(t.Tokens), t.ReplyTo)
}
