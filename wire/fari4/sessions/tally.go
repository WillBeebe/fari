package sessions

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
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
	return r.Act == "which" && r.Payload == ""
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
	if expectedN <= 0 {
		return AllResult{Missing: true}
	}
	if len(replies) > expectedN {
		return AllResult{Agreed: false}
	}
	seenSender := make(map[string]string, len(replies))
	unique := make([]VerifiedReply, 0, len(replies))
	for _, r := range replies {
		if r.Sender != "" {
			if prev, dup := seenSender[r.Sender]; dup {
				if prev != r.Payload {
					return AllResult{Agreed: false}
				}
				continue
			}
			seenSender[r.Sender] = r.Payload
		}
		unique = append(unique, r)
	}
	if len(unique) < expectedN {
		return AllResult{Missing: true}
	}
	first := unique[0].Payload
	for i := 1; i < len(unique); i++ {
		if unique[i].Payload != first {
			return AllResult{Agreed: false}
		}
	}
	return AllResult{Agreed: true, Word: first}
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
	if fault != nil {
		return AnyResult{Fault: fault}
	}
	if len(replies) == 0 {
		return AnyResult{Present: false}
	}
	w := replies[0]
	return AnyResult{Present: true, Winner: &w}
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
	if len(replies) > members {
		return nil, spec.NewDiag(spec.ErrBound, span,
			"verified response count %d exceeds round member count %d", len(replies), members)
	}
	t := &Tally{
		RoundID:   roundID,
		Members:   members,
		Responses: len(replies),
		Counts:    make(map[string]int),
	}
	seenSender := make(map[string]bool, len(replies))
	for _, r := range replies {
		if r.RoundID != "" && r.RoundID != roundID {
			return nil, spec.NewDiag(spec.ErrScope, span,
				"reply from %q belongs to round %q, not tally round %q", r.Sender, r.RoundID, roundID)
		}
		if r.Sender != "" {
			if seenSender[r.Sender] {
				return nil, spec.NewDiag(spec.ErrProtocol, span,
					"duplicate verified reply from sender %q in round %q", r.Sender, roundID)
			}
			seenSender[r.Sender] = true
		}
		if r.IsAbstention() {
			t.Abstentions++
			continue
		}
		t.Substantive++
		t.Counts[r.Payload]++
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

// Quorum checks 1 <= q <= N (else F4-BOUND, T05-28) and V >= q.
func (t *Tally) Quorum(q uint64, span spec.Span) (bool, *spec.Diag) {
	if q == 0 {
		return false, spec.NewDiag(spec.ErrBound, span, "quorum must be positive (got 0)").
			WithConstraint("q >= 1")
	}
	if t == nil {
		return false, nil
	}
	if t.Members < 0 || q > uint64(t.Members) {
		return false, spec.NewDiag(spec.ErrBound, span,
			"quorum %d exceeds round member count %d", q, t.Members).
			WithConstraint("1 <= q <= N")
	}
	return uint64(t.Substantive) >= q, nil
}

// Majority checks q >= 1 (else F4-BOUND, T05-28), V >= q, and matches > floor(V/2).
func (t *Tally) Majority(word string, q uint64, span spec.Span) (bool, *spec.Diag) {
	ok, diag := t.Quorum(q, span)
	if diag != nil || !ok {
		return false, diag
	}
	return t.Matches(word) > t.Substantive/2, nil
}

// Unanimity checks q >= 1 (else F4-BOUND), V >= q, and matches == V.
func (t *Tally) Unanimity(word string, q uint64, span spec.Span) (bool, *spec.Diag) {
	ok, diag := t.Quorum(q, span)
	if diag != nil || !ok {
		return false, diag
	}
	return t.Matches(word) == t.Substantive, nil
}

// Veto reports whether at least one substantive vote matched word.
func (t *Tally) Veto(word string) bool {
	return t.Matches(word) >= 1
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
