package sessions

import (
	"errors"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/internal/roundpolicy"
)

// VerifiedReply is one verified actor response in a round.
type VerifiedReply struct {
	RoundID spec.ScopeID
	Sender  string
	Act     string // e.g., "say", "refer", "which", "clarify", "echo"
	Payload string // empty string represents an empty payload
}

// IsAbstention reports whether r is an abstention in a tally:
// an empty `which` is an abstention; an empty `refer` is substantive.
func (r VerifiedReply) IsAbstention() bool {
	abstains, err := roundpolicy.Abstains(r.Act == "which", r.Payload == "")
	return err == nil && abstains
}

// AllResult is the outcome of the `all` round settlement operator.
type AllResult struct {
	Agreed  bool
	Word    string
	Missing bool
}

// All requires exactly expectedN distinct-sender verified replies to be present
// and agree on the same payload. Rejects excess replies (> expectedN) and deduplicates Sender.
func All(replies []VerifiedReply, expectedN int) AllResult {
	members := uint64(max(0, expectedN))
	admission, err := roundpolicy.AdmitRound(members, uint64(len(replies)), true)
	if err != nil {
		return AllResult{}
	}
	switch admission {
	case roundpolicy.RoundAdmissionEmptyRound:
		return AllResult{Missing: true}
	case roundpolicy.RoundAdmissionCollect:
	default:
		return AllResult{}
	}
	seenSender := make(map[string]string, len(replies))
	var first string
	var distinct uint64
	conflict, same := false, true
	for _, r := range replies {
		if r.Sender != "" {
			if prev, dup := seenSender[r.Sender]; dup {
				if prev != r.Payload {
					conflict = true
					break
				}
				continue
			}
			seenSender[r.Sender] = r.Payload
		}
		if distinct == 0 {
			first = r.Payload
		}
		same = same && r.Payload == first
		distinct++
	}
	settlement, err := roundpolicy.SettleAll(members, distinct, conflict, same)
	if err != nil {
		return AllResult{}
	}
	switch settlement {
	case roundpolicy.SettlementAgreed:
		return AllResult{Agreed: true, Word: first}
	case roundpolicy.SettlementMissing:
		return AllResult{Missing: true}
	default:
		return AllResult{}
	}
}

// AnyResult represents Result<Option<VerifiedReply>, error> for the `any` operator.
// Present=true with Winner.Payload=="" is Some(empty) (T05-24), distinct from
// Present=false, Fault=nil which is None (T05-25).
type AnyResult struct {
	Present bool
	Winner  *VerifiedReply
	Fault   error
}

// Any settles a round by returning the first verified reply as Some(winner),
// or None when no winner arrived before deadline without a terminal fault.
func Any(replies []VerifiedReply, fault error) AnyResult {
	outcome, err := roundpolicy.SettleAny(len(replies) != 0, fault != nil)
	if err != nil {
		return AnyResult{Fault: err}
	}
	switch outcome {
	case roundpolicy.AnyOutcomeFault:
		return AnyResult{Fault: fault}
	case roundpolicy.AnyOutcomeNoWinner:
		return AnyResult{}
	case roundpolicy.AnyOutcomeWinner:
		w := replies[0]
		return AnyResult{Present: true, Winner: &w}
	default:
		return AnyResult{Fault: errors.New("invalid any outcome")}
	}
}

// Count counts distinct-sender verified replies whose payload equals word (rawMatches <= R).
func Count(replies []VerifiedReply, word string) int {
	seenSender := make(map[string]bool, len(replies))
	n := 0
	for _, r := range replies {
		if r.Sender != "" {
			if seenSender[r.Sender] {
				continue
			}
			seenSender[r.Sender] = true
		}
		if r.Payload == word {
			n++
		}
	}
	return n
}

// Tally holds opaque settled counts indexed by RoundID (Chapter 05, T05-26..T05-29).
// Invariants: 0 <= matches <= Substantive (V) <= Responses (R) <= Members (N),
// and sum(Counts) == Substantive.
type Tally struct {
	RoundID     spec.ScopeID
	Members     int            // N
	Responses   int            // R
	Substantive int            // V
	Abstentions int            // R - V (empty which frames)
	Counts      map[string]int // substantive vote counts per payload
}

// NewTally settles a round of verified replies into a round-indexed Tally,
// rejecting excess replies, cross-round replies, and duplicate Sender votes.
func NewTally(roundID spec.ScopeID, members int, replies []VerifiedReply, span spec.Span) (*Tally, *spec.Diag) {
	if members < 0 {
		return nil, spec.NewDiag(spec.ErrBound, span,
			"round member count %d must be non-negative", members)
	}
	admission, err := roundpolicy.AdmitRound(uint64(members), uint64(len(replies)), false)
	if err != nil {
		return nil, policyFailure(span, err)
	}
	switch admission {
	case roundpolicy.RoundAdmissionExcessReplies:
		return nil, spec.NewDiag(spec.ErrBound, span,
			"verified response count %d exceeds round member count %d", len(replies), members)
	case roundpolicy.RoundAdmissionCollect:
	default:
		return nil, policyFailure(span, nil)
	}
	t := &Tally{
		RoundID:   roundID,
		Members:   members,
		Responses: len(replies),
		Counts:    make(map[string]int),
	}
	seenSender := make(map[string]bool, len(replies))
	for _, r := range replies {
		action, err := roundpolicy.ClassifyReply(r.RoundID != "" && r.RoundID != roundID,
			seenSender[r.Sender], r.Act == "which", r.Payload == "")
		if err != nil {
			return nil, policyFailure(span, err)
		}
		switch action {
		case roundpolicy.ReplyActionForeignRound:
			return nil, spec.NewDiag(spec.ErrScope, span,
				"reply from %q belongs to round %q, not tally round %q", r.Sender, r.RoundID, roundID)
		case roundpolicy.ReplyActionDuplicateSender:
			return nil, spec.NewDiag(spec.ErrProtocol, span,
				"duplicate verified reply from sender %q in round %q", r.Sender, roundID)
		case roundpolicy.ReplyActionAbstain:
			t.Abstentions++
		case roundpolicy.ReplyActionCountVote:
			t.Substantive++
			t.Counts[r.Payload]++
		default:
			return nil, policyFailure(span, nil)
		}
		if r.Sender != "" {
			seenSender[r.Sender] = true
		}
	}
	return t, nil
}

// Matches returns the number of substantive votes for word.
func (t *Tally) Matches(word string) int {
	if t == nil {
		return 0
	}
	return t.Counts[word]
}

// voteRank preserves signed int comparison in Fari UInt, even for a manually
// constructed Tally with negative counts. Quorum uses the original uint64 cast.
func voteRank(n int) uint64 {
	return uint64(int64(n)) ^ (1 << 63)
}

func (t *Tally) evaluate(rule roundpolicy.VoteRule, word string, q uint64, span spec.Span) (bool, *spec.Diag) {
	var members, voters, support int
	if t != nil {
		members, voters = max(0, t.Members), t.Substantive
		if rule != roundpolicy.VoteRuleQuorum {
			support = t.Matches(word)
		}
	}
	outcome, err := roundpolicy.EvaluateVote(rule, t != nil, q, uint64(members), uint64(voters),
		voteRank(support), voteRank(voters/2), voteRank(voters))
	if err != nil {
		return false, policyFailure(span, err)
	}
	switch outcome {
	case roundpolicy.VoteOutcomeZeroQuorum:
		return false, spec.NewDiag(spec.ErrBound, span, "quorum must be positive (got 0)").
			WithConstraint("q >= 1")
	case roundpolicy.VoteOutcomeExcessQuorum:
		return false, spec.NewDiag(spec.ErrBound, span,
			"quorum %d exceeds round member count %d", q, t.Members).
			WithConstraint("1 <= q <= N")
	case roundpolicy.VoteOutcomeFailed:
		return false, nil
	case roundpolicy.VoteOutcomePassed:
		return true, nil
	default:
		return false, policyFailure(span, nil)
	}
}

// Quorum checks 1 <= q <= N (else F4-BOUND, T05-28) and V >= q.
func (t *Tally) Quorum(q uint64, span spec.Span) (bool, *spec.Diag) {
	return t.evaluate(roundpolicy.VoteRuleQuorum, "", q, span)
}

// Majority checks q >= 1 (else F4-BOUND, T05-28), V >= q, and matches > floor(V/2).
func (t *Tally) Majority(word string, q uint64, span spec.Span) (bool, *spec.Diag) {
	return t.evaluate(roundpolicy.VoteRuleMajority, word, q, span)
}

// Unanimity checks q >= 1 (else F4-BOUND), V >= q, and matches == V.
func (t *Tally) Unanimity(word string, q uint64, span spec.Span) (bool, *spec.Diag) {
	return t.evaluate(roundpolicy.VoteRuleUnanimity, word, q, span)
}

// Veto reports whether at least one substantive vote matched word.
func (t *Tally) Veto(word string) bool {
	veto, err := roundpolicy.HasVeto(uint64(max(0, t.Matches(word))))
	return err == nil && veto
}

// Ratio returns (t.Matches(word), denom.Substantive) after verifying both tallies
// belong to the same round (else F4-SCOPE, T05-29).
func (t *Tally) Ratio(word string, denom *Tally, span spec.Span) (num, den int, diag *spec.Diag) {
	if t == nil || denom == nil {
		return 0, 0, spec.NewDiag(spec.ErrProtocol, span, "tally ratio requires non-nil tallies")
	}
	if t.RoundID != denom.RoundID {
		return 0, 0, spec.NewDiag(spec.ErrScope, span,
			"cannot combine tally counts across different rounds (%q vs %q)", t.RoundID, denom.RoundID)
	}
	return t.Matches(word), denom.Substantive, nil
}

// CheckTallyQuorum implements spec.SessionChecker.CheckTallyQuorum:
// rejects literal quorum == 0 with F4-BOUND (T05-28) and cross-round mixing with F4-SCOPE (T05-29).
func (c *Checker) CheckTallyQuorum(roundA, roundB spec.ScopeID, hasRoundB bool, quorum *uint64, span spec.Span) *spec.Diag {
	if quorum != nil && *quorum == 0 {
		return spec.NewDiag(spec.ErrBound, span, "quorum must be positive (got 0)").
			WithConstraint("quorum >= 1")
	}
	if hasRoundB && roundA != roundB {
		return spec.NewDiag(spec.ErrScope, span,
			"cannot mix tally numerator from round %q with denominator from round %q", roundA, roundB)
	}
	return nil
}
