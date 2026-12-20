package actor

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func asciiWord(s string) []uint16 {
	out := make([]uint16, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		out = append(out, uint16(s[i]>>4), uint16(s[i]&15))
	}
	return out
}

func TestScriptTallyVotingMixedOutcomes(t *testing.T) {
	// Pool of 6:
	//   0: abstains (<which>, Tokens: nil)
	//   1: late (blocks until released after TallyGroup's within deadline)
	//   2: fails (returns handler error)
	//   3, 4: vote "yes"
	//   5: votes "no"
	// Expected: M=6, R=4 (idx 0,3,4,5), A=1 (idx 0), V=3, count("yes")=2, count("no")=1.
	yes := asciiWord("yes")
	no := asciiWord("no")
	block := asciiWord("block")
	releaseLate := make(chan struct{})
	var releaseOnce sync.Once
	unblockLate := func() { releaseOnce.Do(func() { close(releaseLate) }) }
	defer unblockLate()

	var out bytes.Buffer
	var tally Tally
	err := ExecuteV1([]string{"-timeout", "10s"}, &out, &bytes.Buffer{}, meshTestDigest, "", 0,
		func(s *Script) error {
			if err := s.Spawn("conductor", "conductor"); err != nil {
				return err
			}
			if err := s.SpawnPool("panel", 6, "voter"); err != nil {
				return err
			}
			if err := s.SendGroup("conductor", "panel", "round", "say", "", asciiWord("vote")); err != nil {
				return err
			}
			var err error
			tally, err = s.TallyGroup("round", 1500*time.Millisecond)
			unblockLate()
			if err != nil {
				return err
			}
			// Replied/Members available after TallyGroup.
			replied, err := s.Replied("round")
			if err != nil {
				return err
			}
			members, err := s.Members("round")
			if err != nil {
				return err
			}
			if replied != 4 || members != 6 {
				t.Fatalf("got replied=%d members=%d, want 4, 6", replied, members)
			}
			// Second TallyGroup on consumed ticket fails.
			if _, err := s.TallyGroup("round", 0); err == nil {
				t.Fatal("consumed group ticket accepted twice")
			}
			return nil
		},
		func(in Incoming) (Reply, error) {
			switch in.Index {
			case 0:
				return Reply{Kind: "which", Tokens: nil, Line: 10}, nil
			case 1:
				select {
				case <-releaseLate:
				case <-time.After(5 * time.Second):
				}
				return Reply{Kind: "echo", Tokens: yes, Line: 11}, nil
			case 2:
				return Reply{}, errors.New("member crash")
			case 3, 4:
				return Reply{Kind: "echo", Tokens: yes, Line: 12}, nil
			default:
				return Reply{Kind: "refer", Tokens: no, Line: 13}, nil
			}
		},
	)
	if err != nil {
		t.Fatalf("script failed: %v", err)
	}
	if tally.Members() != 6 || tally.Replied() != 4 || tally.Cast() != 3 {
		t.Fatalf("unexpected tally summary: M=%d R=%d V=%d", tally.Members(), tally.Replied(), tally.Cast())
	}
	if tally.CountWord(yes) != 2 || tally.CountWord(no) != 1 || tally.CountWord(nil) != 0 {
		t.Fatalf("unexpected counts: yes=%d no=%d empty=%d", tally.CountWord(yes), tally.CountWord(no), tally.CountWord(nil))
	}
	if !tally.Quorum(3) || tally.Quorum(4) {
		t.Fatal("quorum(V) mismatch")
	}
	if !tally.QuorumWord(yes, 2) || tally.QuorumWord(yes, 3) || tally.QuorumWord(nil, 1) {
		t.Fatal("quorum(WORD) mismatch")
	}
	if ok, err := tally.Majority(yes, 3); err != nil || !ok {
		t.Fatalf("majority(yes, 3): got (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := tally.Majority(yes, 4); err != nil || ok {
		t.Fatalf("majority(yes, 4) with V=3: got (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := tally.Majority(no, 1); err != nil || ok {
		t.Fatalf("majority(no, 1): got (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := tally.Unanimous(yes, 1); err != nil || ok {
		t.Fatalf("unanimous(yes, 1) with dissenting no: got (%v, %v), want (false, nil)", ok, err)
	}
	if !tally.Veto(no) || tally.Veto(block) || tally.Veto(nil) {
		t.Fatal("veto mismatch (abstention must not trigger empty veto)")
	}
	if _, err := tally.Majority(yes, 0); err == nil {
		t.Fatal("majority with quorum 0 succeeded")
	}
	if _, err := tally.Unanimous(yes, 0); err == nil {
		t.Fatal("unanimous with quorum 0 succeeded")
	}

	// Render trace, JSON, text, and WAV (including abstention <which>[]).
	results, err := DecodeResultsV1(nil)
	if err != nil {
		t.Fatalf("empty DecodeResultsV1 failed: %v", err)
	}
	_ = results
	if !strings.Contains(out.String(), "4 exchanges") {
		t.Fatalf("unexpected text trace output:\n%s", out.String())
	}
}

func TestScriptTallyUnanimousWithAbstainLateFailAndOverflowSafeMajority(t *testing.T) {
	okWord := asciiWord("ok")
	var jsonBuf bytes.Buffer
	wavPath := filepath.Join(t.TempDir(), "vote.wav")
	var tally Tally
	releaseLate := make(chan struct{})
	var releaseOnce sync.Once
	unblockLate := func() { releaseOnce.Do(func() { close(releaseLate) }) }
	defer unblockLate()

	err := ExecuteV1([]string{"-timeout", "10s", "-json", "-wav", wavPath}, &jsonBuf, &bytes.Buffer{}, meshTestDigest, "", 0,
		func(s *Script) error {
			if err := s.Spawn("conductor", "conductor"); err != nil {
				return err
			}
			if err := s.SpawnPool("voters", 4, "voter"); err != nil {
				return err
			}
			if err := s.SendGroup("conductor", "voters", "g", "teach", "", asciiWord("check")); err != nil {
				return err
			}
			var err error
			tally, err = s.TallyGroup("g", 1500*time.Millisecond)
			unblockLate()
			return err
		},
		func(in Incoming) (Reply, error) {
			switch in.Index {
			case 0:
				return Reply{Kind: "which", Tokens: nil, Line: 5}, nil // abstain
			case 1:
				select {
				case <-releaseLate:
				case <-time.After(5 * time.Second):
				}
				return Reply{Kind: "echo", Tokens: asciiWord("bad"), Line: 6}, nil
			case 2:
				return Reply{}, errors.New("failed") // fail
			default:
				return Reply{Kind: "echo", Tokens: okWord, Line: 7}, nil // only substantive vote
			}
		},
	)
	if err != nil {
		t.Fatalf("ExecuteV1 failed: %v", err)
	}
	// M=4, R=2 (idx 0, 3), A=1 (idx 0), V=1 (idx 3 voted "ok").
	if tally.Replied() != 2 || tally.Cast() != 1 {
		t.Fatalf("got R=%d V=%d, want R=2 V=1", tally.Replied(), tally.Cast())
	}
	// Unanimous over V=1 passes with quorum 1 even with abstain, late, and fail members!
	if ok, err := tally.Unanimous(okWord, 1); err != nil || !ok {
		t.Fatalf("unanimous(ok, 1): got (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := tally.Unanimous(okWord, 2); err != nil || ok {
		t.Fatalf("unanimous(ok, 2): got (%v, %v), want (false, nil)", ok, err)
	}
	decoded, err := DecodeResultsV1(jsonBuf.Bytes())
	if err != nil {
		t.Fatalf("DecodeResultsV1 failed: %v", err)
	}
	if len(decoded) != 2 || decoded[0].Await != "tally" || decoded[0].Response.Kind != "which" || len(decoded[0].Response.Tokens) != 0 {
		t.Fatalf("unexpected decoded trace: %+v", decoded)
	}
	info, err := os.Stat(wavPath)
	if err != nil || info.Size() <= 44 {
		t.Fatalf("expected non-empty WAV, got err=%v info=%v", err, info)
	}

	// Tie edge cases on Majority: V=2 requires count=2 (1 is <= 2/2 = 1).
	tie := Tally{members: 2, replied: 2, cast: 2, votes: map[string]int{voteKey(okWord): 1}}
	if ok, err := tie.Majority(okWord, 2); err != nil || ok {
		t.Fatalf("50-50 tie must not pass majority: got (%v, %v)", ok, err)
	}
	// Even all-abstain (R=3, A=3, V=0) cannot pass quorum >= 1.
	allAbstain := Tally{members: 3, replied: 3, cast: 0, votes: map[string]int{}}
	if ok, err := allAbstain.Unanimous(okWord, 1); err != nil || ok {
		t.Fatalf("all-abstain must not pass unanimous: got (%v, %v)", ok, err)
	}
}

// The legacy API treats an unreachable quorum as false and permits a
// plain zero threshold. Keep those contracts when sharing the Fari 4 rule.
func TestActorVoteBoundaries(t *testing.T) {
	word := []uint16{7}
	for members := 0; members <= 8; members++ {
		for cast := 0; cast <= members; cast++ {
			for yes := 0; yes <= cast; yes++ {
				tally := Tally{members: members, cast: cast, votes: map[string]int{voteKey(word): yes}}
				if tally.Veto(word) != (yes > 0) {
					t.Fatalf("veto with %d votes", yes)
				}
				for _, q := range []uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, ^uint64(0)} {
					majority, mErr := tally.Majority(word, q)
					unanimous, uErr := tally.Unanimous(word, q)
					quorum := uint64(cast) >= q
					eligible := q > 0 && quorum
					if tally.Quorum(q) != quorum || tally.QuorumWord(word, q) != (uint64(yes) >= q) ||
						(mErr != nil) != (q == 0) || (uErr != nil) != (q == 0) ||
						majority != (eligible && 2*yes > cast) || unanimous != (eligible && yes == cast) {
						t.Fatalf("members=%d cast=%d yes=%d quorum=%d majority=%t (%v) unanimous=%t (%v)",
							members, cast, yes, q, majority, mErr, unanimous, uErr)
					}
				}
			}
		}
	}
}
