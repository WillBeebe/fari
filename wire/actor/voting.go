package actor

import (
	"errors"
	"slices"
	"time"

	"github.com/WillBeebe/fari/wire/internal/roundpolicy"
)

// Tally holds the settled replies of one group round, distinguishing explicit
// abstentions (verified empty <which> replies) from substantive votes cast.
type Tally struct {
	members int
	replied int
	cast    int // substantive votes V = replied - abstain
	votes   map[string]int
	takes   []Result
}

func cloneResult(r Result) Result {
	r.Request.Tokens = slices.Clone(r.Request.Tokens)
	r.Response.Tokens = slices.Clone(r.Response.Tokens)
	return r
}

func cloneResults(rs []Result) []Result {
	if len(rs) == 0 {
		return nil
	}
	out := make([]Result, len(rs))
	for i, r := range rs {
		out[i] = cloneResult(r)
	}
	return out
}

func voteKey(tokens []uint16) string {
	buf := make([]byte, 2*len(tokens))
	for i, tok := range tokens {
		buf[2*i] = byte(tok >> 8)
		buf[2*i+1] = byte(tok)
	}
	return string(buf)
}

// TallyGroup waits until all pool members finish or within expires, canceling
// stragglers. Failed or late members are omitted without failing the script.
// Verified replies are recorded for replied/members and appended in ascending
// member index order.
func (s *Script) TallyGroup(ticket string, within time.Duration) (Tally, error) {
	gf, err := s.takeGroup(ticket)
	if err != nil {
		return Tally{}, err
	}
	out, err := gf.AwaitSettled(s.ctx, within)
	s.groupStats[ticket] = GroupOutcome{Replied: out.Replied, Members: out.Members}
	if err != nil {
		return Tally{}, err
	}
	s.completed = append(s.completed, out.Results...)
	t := Tally{
		members: out.Members,
		replied: out.Replied,
		votes:   make(map[string]int, len(out.Results)),
		takes:   cloneResults(out.Results),
	}
	for _, r := range out.Results {
		abstains, err := roundpolicy.Abstains(r.Response.Kind == "which", len(r.Response.Tokens) == 0)
		if err != nil {
			return Tally{}, err
		}
		if abstains {
			continue
		}
		t.cast++
		t.votes[voteKey(r.Response.Tokens)]++
	}
	return t, nil
}

// Takes returns a cloned slice of all verified replies collected by TallyGroup
// in ascending member index order.
func (t Tally) Takes() []Result { return cloneResults(t.takes) }

// Replied returns the count of all verified replies R (including abstentions).
func (t Tally) Replied() int { return t.replied }

// Members returns the destination pool size M.
func (t Tally) Members() int { return t.members }

// Cast returns the count of substantive votes V = R - A (excluding abstentions).
func (t Tally) Cast() uint64 { return uint64(t.cast) }

// CountWord returns the number of substantive votes equal to word.
func (t Tally) CountWord(word []uint16) uint64 {
	return uint64(t.votes[voteKey(word)])
}

// Quorum reports whether substantive votes V >= threshold.
func (t Tally) Quorum(threshold uint64) bool {
	ok, err := roundpolicy.MeetsThreshold(t.Cast(), threshold)
	return err == nil && ok
}

// QuorumWord reports whether substantive votes matching word >= threshold.
func (t Tally) QuorumWord(word []uint16, threshold uint64) bool {
	ok, err := roundpolicy.MeetsThreshold(t.CountWord(word), threshold)
	return err == nil && ok
}

// Majority reports whether quorum >= 1, V >= quorum, and count(word) > V/2
// (equivalent to 2*count(word) > V without uint64 overflow).
func (t Tally) Majority(word []uint16, quorum uint64) (bool, error) {
	return t.evaluate(roundpolicy.VoteRuleMajority, word, quorum)
}

// Unanimous reports whether quorum >= 1, V >= quorum, and count(word) == V.
func (t Tally) Unanimous(word []uint16, quorum uint64) (bool, error) {
	return t.evaluate(roundpolicy.VoteRuleUnanimity, word, quorum)
}

func (t Tally) evaluate(rule roundpolicy.VoteRule, word []uint16, quorum uint64) (bool, error) {
	v := t.Cast()
	result, err := roundpolicy.EvaluateVote(rule, true, quorum, uint64(t.members), v, t.CountWord(word), v/2, v)
	if err != nil {
		return false, err
	}
	switch result {
	case roundpolicy.VoteOutcomeZeroQuorum:
		if rule == roundpolicy.VoteRuleMajority {
			return false, errors.New("majority quorum must be at least 1")
		}
		return false, errors.New("unanimous quorum must be at least 1")
	case roundpolicy.VoteOutcomePassed:
		return true, nil
	case roundpolicy.VoteOutcomeFailed, roundpolicy.VoteOutcomeExcessQuorum:
		// Older scripts treat an unreachable quorum as a failed vote.
		return false, nil
	default:
		return false, errors.New("invalid vote outcome")
	}
}

// Veto reports whether at least one substantive reply equaled word.
func (t Tally) Veto(word []uint16) bool {
	ok, err := roundpolicy.HasVeto(t.CountWord(word))
	return err == nil && ok
}
