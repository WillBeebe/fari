package sessions_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/limits"
)

func hexID(n int) string {
	return fmt.Sprintf("%064x", n)
}

// TestStreamStateDifferentialAgainstGrammar runs 600 deterministically generated
// valid and invalid two-peer sequences (300 under v1 limits, 300 under v0 limits)
// across all 9 acts, both senders, boundary lengths, stale/missing/wrong refs,
// Clone/Join branch merges, and Finish, verifying exact accept/reject parity with
// wire/grammar.Checker.
func TestStreamStateDifferentialAgainstGrammar(t *testing.T) {
	acts := []string{"say", "teach", "refer", "echo", "which", "clarify", "part", "end", "cancel"}
	senders := []string{"a", "b"}
	sp := spec.Span{File: "diff.fari"}

	for _, isV1 := range []bool{true, false} {
		modeName := "v0"
		lim := limits.V0
		if isV1 {
			modeName = "v1"
			lim = limits.V1
		}
		t.Run(modeName, func(t *testing.T) {
			rng := rand.New(rand.NewSource(42 + int64(lim.FrameSymbols)))
			frameCap := lim.FrameSymbols
			streamCap := lim.StreamSymbols

			for seq := 0; seq < 300; seq++ {
				var g grammar.Checker
				var s *sessions.StreamState
				if isV1 {
					g = grammar.NewCheckerV1()
					s = sessions.NewStreamStateV1("diff-c")
				} else {
					s = sessions.NewStreamStateV0("diff-c")
				}

				var admitted []string
				nextID := 1
				steps := 15 + rng.Intn(25)

				for step := 0; step < steps; step++ {
					// Periodically test Clone + Join divergence when no open tails exist.
					if step > 0 && step%10 == 0 {
						gClone := g.Clone()
						sClone := s.Clone()
						gJoinErr := g.Join(gClone)
						sJoinDiag := s.Join(sClone, sp)
						if (gJoinErr == nil) != (sJoinDiag == nil) {
							t.Fatalf("seq %d step %d Join mismatch: grammar=%v stream=%v", seq, step, gJoinErr, sJoinDiag)
						}
					}

					sender := senders[rng.Intn(2)]
					act := acts[rng.Intn(len(acts))]

					// Choose lengths covering 0, 1, small, F-1, F, F+1, and stream-cap boundaries.
					var n int
					switch rng.Intn(8) {
					case 0:
						n = 0
					case 1:
						n = 1
					case 2:
						n = frameCap
					case 3:
						n = frameCap + 1
					case 4:
						n = frameCap - 1
					case 5:
						// Try to trigger stream cap boundary if tail is open.
						if tail, ok := s.Pending[sender]; ok && int(tail.MaxAcc) < streamCap {
							rem := streamCap - int(tail.MaxAcc)
							if rem <= frameCap {
								n = rem + rng.Intn(2) // rem or rem+1
							} else {
								n = frameCap
							}
						} else {
							n = 1 + rng.Intn(16)
						}
					default:
						n = 1 + rng.Intn(32)
					}

					// Choose replyTo: empty, latest tail, random admitted, or unknown hex ID.
					replyTo := ""
					switch rng.Intn(5) {
					case 0:
						replyTo = ""
					case 1:
						if tail, ok := s.Pending[sender]; ok {
							replyTo = tail.TailID
						} else if len(admitted) > 0 {
							replyTo = admitted[rng.Intn(len(admitted))]
						}
					case 2, 3:
						if len(admitted) > 0 {
							replyTo = admitted[rng.Intn(len(admitted))]
						}
					case 4:
						replyTo = hexID(999999 + rng.Intn(100)) // unknown valid-hex ref
					}

					id := hexID(nextID)
					nextID++

					gErr := g.Accept(sender, act, n, replyTo, id)
					_, sDiag := s.Step(spec.FrameStepReq{
						Circuit: "diff-c",
						Sender:  sender,
						Kind:    act,
						MinLen:  uint64(n),
						MaxLen:  uint64(n),
						RefID:   replyTo,
						FrameID: id,
						Span:    sp,
					})

					if (gErr == nil) != (sDiag == nil) {
						t.Fatalf("seq %d step %d mismatch (sender=%s act=%s n=%d ref=%q): grammar=%v | stream=%v",
							seq, step, sender, act, n, replyTo, gErr, sDiag)
					}
					if gErr == nil {
						admitted = append(admitted, id)
					}
				}

				gFinErr := g.Finish()
				sFinDiag := s.Finish(sp)
				if (gFinErr == nil) != (sFinDiag == nil) {
					t.Fatalf("seq %d Finish mismatch: grammar=%v | stream=%v", seq, gFinErr, sFinDiag)
				}
			}
		})
	}
}
