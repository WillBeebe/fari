package hedge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/link"
)

func testRunDigest(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func newTestPool(t *testing.T, lanes int) *link.PairPool {
	t.Helper()
	pool, err := link.NewPairPoolV1(t.Context(), lanes)
	if err != nil {
		t.Fatalf("NewPairPoolV1: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestCodecInlineDigestAndUTF8(t *testing.T) {
	multiByte := strings.Repeat("日本語🚀é", 400) // > 2047 bytes UTF-8
	if !utf8.ValidString(multiByte) || len(multiByte) <= MaxInlineBytes {
		t.Fatalf("unexpected fixture len=%d", len(multiByte))
	}
	boundary2047 := strings.Repeat("a", MaxInlineBytes-3) + "é!" // 2044 + 2 + 1 = 2047 bytes
	if len(boundary2047) != MaxInlineBytes {
		t.Fatalf("boundary len=%d, want %d", len(boundary2047), MaxInlineBytes)
	}
	boundary2048 := boundary2047 + "x"

	cases := []struct {
		name       string
		payload    []byte
		wantTag    byte
		wantTokens int
	}{
		{"empty", []byte{}, FrameTagInline, 2},
		{"short_ascii", []byte("hello world"), FrameTagInline, 24},
		{"max_inline_2047_utf8", []byte(boundary2047), FrameTagInline, limits.V1.FrameSymbols},
		{"min_digest_2048_utf8", []byte(boundary2048), FrameTagDigest, 66},
		{"large_utf8", []byte(multiByte), FrameTagDigest, 66},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokens, err := EncodeFrame(tc.payload)
			if err != nil {
				t.Fatalf("EncodeFrame: %v", err)
			}
			if len(tokens) != tc.wantTokens {
				t.Fatalf("len(tokens) = %d, want %d", len(tokens), tc.wantTokens)
			}
			for i, tok := range tokens {
				if tok > 15 {
					t.Fatalf("token %d = %d > 15", i, tok)
				}
			}
			tag, inline, digest, err := DecodeFrameHeader(tokens)
			if err != nil {
				t.Fatalf("DecodeFrameHeader: %v", err)
			}
			if tag != tc.wantTag {
				t.Fatalf("tag = 0x%02x, want 0x%02x", tag, tc.wantTag)
			}
			if tag == FrameTagInline {
				if string(inline) != string(tc.payload) {
					t.Fatalf("inline mismatch")
				}
				if gotInline, err := DecodeInlineFrame(tokens); err != nil || string(gotInline) != string(tc.payload) {
					t.Fatalf("DecodeInlineFrame: %v", err)
				}
			} else {
				if digest != sha256.Sum256(tc.payload) {
					t.Fatalf("digest mismatch")
				}
				if _, err := DecodeInlineFrame(tokens); err == nil {
					t.Fatal("DecodeInlineFrame unexpectedly accepted digest frame")
				}
			}
			verified, err := VerifyFramePayload(tokens, tc.payload)
			if err != nil {
				t.Fatalf("VerifyFramePayload: %v", err)
			}
			if string(verified) != string(tc.payload) {
				t.Fatalf("verified payload mismatch")
			}
		})
	}
}

func TestCodecRejectsInvalidAndTampered(t *testing.T) {
	inlineToks, _ := EncodeFrame([]byte("signed payload"))
	bigPayload := bytes.Repeat([]byte("Ω"), 1500) // 3000 bytes
	digestToks, _ := EncodeFrame(bigPayload)

	badFrames := []struct {
		name   string
		tokens []uint16
		expect []byte
	}{
		{"nil", nil, nil},
		{"odd", []uint16{0, 0, 1}, nil},
		{"too_long", make([]uint16, limits.V1.FrameSymbols+2), nil},
		{"symbol_16", []uint16{0, 16}, nil},
		{"unknown_tag", []uint16{0, 2, 4, 1}, nil},
		{"digest_short", []uint16{0, 1, 0, 0}, bigPayload},
		{"digest_long", append(slices.Clone(digestToks), 0, 0), bigPayload},
		{"inline_tamper", func() []uint16 {
			cp := slices.Clone(inlineToks)
			cp[3] ^= 1
			return cp
		}(), []byte("signed payload")},
		{"inline_empty_expected_mismatch", func() []uint16 {
			toks, _ := EncodeFrame([]byte("nonempty"))
			return toks
		}(), nil},
		{"digest_payload_tamper", digestToks, func() []byte {
			cp := slices.Clone(bigPayload)
			cp[len(cp)-1] ^= 0xff
			return cp
		}()},
		{"digest_token_tamper", func() []uint16 {
			cp := slices.Clone(digestToks)
			cp[10] ^= 1
			return cp
		}(), bigPayload},
		{"digest_noncanonical_small_payload", digestToks, []byte("small")},
	}
	for _, tc := range badFrames {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := VerifyFramePayload(tc.tokens, tc.expect); err == nil {
				t.Fatalf("VerifyFramePayload(%s) unexpectedly succeeded", tc.name)
			}
		})
	}
}

func TestReserveBudgetLimitsAndOverflow(t *testing.T) {
	b, err := ReserveBudget([]int{5, 5}, 2, 3)
	if err != nil {
		t.Fatalf("ReserveBudget(5,5): %v", err)
	}
	if b.Actors != 12 || b.MaxRounds != 5 || b.MaxTickets != 30 {
		t.Fatalf("unexpected budget: %+v", b)
	}

	// Exact actor cap: 2 + 16382 = 16384 == limits.V1.Actors
	if b, err := ReserveBudget([]int{limits.V1.Actors - 2}, 1, 1); err != nil || b.Actors != limits.V1.Actors {
		t.Fatalf("exact actor cap failed: %+v, %v", b, err)
	}
	if _, err := ReserveBudget([]int{limits.V1.Actors - 1}, 1, 1); err == nil {
		t.Fatal("accepted actors > limits.V1.Actors")
	}

	// Exact ticket cap: (1 + 1*(32768-1)) * (1 + 1) = 65536 == limits.V1.Tickets
	if b, err := ReserveBudget([]int{1}, 1, 32768); err != nil || b.MaxTickets != limits.V1.Tickets {
		t.Fatalf("exact ticket cap failed: %+v, %v", b, err)
	}
	if _, err := ReserveBudget([]int{1}, 1, 32769); err == nil {
		t.Fatal("accepted tickets > limits.V1.Tickets")
	}

	// Overflow and invalid inputs.
	for _, tc := range []struct {
		name  string
		tiers []int
		keep  int
		depth int
	}{
		{"empty_tiers", nil, 1, 1},
		{"zero_voice_tier", []int{5, 0}, 1, 1},
		{"zero_keep", []int{5}, 0, 1},
		{"zero_depth", []int{5}, 1, 0},
		{"maxint_keep_depth", []int{1}, math.MaxInt, math.MaxInt},
		{"maxint_voice", []int{math.MaxInt}, 1, 1},
		{"overflow_sum_voices", []int{1 << 60, 1 << 60}, 1, 1},
		{"overflow_rounds_mul", []int{1}, 1 << 40, 1 << 40},
	} {
		if _, err := ReserveBudget(tc.tiers, tc.keep, tc.depth); err == nil {
			t.Errorf("%s: unexpectedly succeeded", tc.name)
		}
	}
}

func TestMarksFromScoresFailClosedAndDeterminism(t *testing.T) {
	valid := JudgeScores{
		Sound:       []float64{0.30, 0.72, 0.90},
		Done:        []float64{0.20, 0.60, 0.85},
		Choice:      []float64{0.20, 0.25, 0.45},
		NoneOfAbove: 0.10,
	}
	mr, err := MarksFromScores(valid, 40, 3)
	if err != nil {
		t.Fatalf("MarksFromScores valid: %v", err)
	}
	// Take 0 denied (30 < 40). Survivors: take 2 (choice 0.45), take 1 (choice 0.25), none 0.10 -> totalAlive = 0.80.
	// nobody = round(100 * 0.10 / 0.80) = 13; lead = round(100 * (0.45 - 0.25) / 0.80) = 25; done = 85.
	if mr.Marks.Survivors != 2 || mr.Marks.Nobody != 13 || mr.Marks.Lead != 25 || mr.Marks.Done != 85 {
		t.Fatalf("unexpected marks: %+v", mr.Marks)
	}
	if !mr.Takes[0].Denied || mr.Takes[1].Denied || mr.Takes[2].Denied {
		t.Fatalf("unexpected denied flags: %+v", mr.Takes)
	}
	if !slices.Equal(mr.Ranked, []int{2, 1}) || mr.TopIndex != 2 {
		t.Fatalf("unexpected ranking: ranked=%v top=%d", mr.Ranked, mr.TopIndex)
	}

	// All denied -> survivors 0, nobody 100, done 0, lead 0, BestSound preserved.
	allDenied := JudgeScores{
		Sound:       []float64{0.10, 0.35},
		Done:        []float64{0.10, 0.20},
		Choice:      []float64{0.30, 0.50},
		NoneOfAbove: 0.20,
	}
	mr0, err := MarksFromScores(allDenied, 40, 2)
	if err != nil {
		t.Fatalf("allDenied failed: %v", err)
	}
	if mr0.Marks.Survivors != 0 || mr0.Marks.Nobody != 100 || mr0.Marks.Done != 0 || mr0.Marks.Lead != 0 || mr0.TopIndex != -1 || mr0.BestSound != 35 {
		t.Fatalf("unexpected allDenied result: %+v", mr0)
	}

	// All choice mass on denied take, NoneOfAbove == 0 -> safe totalAlive == 0 -> nobody 100.
	zeroMassAlive := JudgeScores{
		Sound:       []float64{0.10, 0.60},
		Done:        []float64{0.10, 0.50},
		Choice:      []float64{1.0, 0.0},
		NoneOfAbove: 0.0,
	}
	mrZero, err := MarksFromScores(zeroMassAlive, 40, 2)
	if err != nil || mrZero.Marks.Survivors != 1 || mrZero.Marks.Nobody != 100 || mrZero.Marks.Lead != 0 {
		t.Fatalf("zeroMassAlive unexpected: %+v, err=%v", mrZero, err)
	}

	// Ranking determinism: SoundPct desc -> Choice desc -> DonePct desc -> VoiceIndex asc.
	tie := JudgeScores{
		Sound:       []float64{0.70, 0.80, 0.80, 0.80},
		Done:        []float64{0.50, 0.40, 0.60, 0.60},
		Choice:      []float64{0.25, 0.25, 0.25, 0.25},
		NoneOfAbove: 0.0,
	}
	mrTie, err := MarksFromScores(tie, 40, 4)
	if err != nil || !slices.Equal(mrTie.Ranked, []int{2, 3, 1, 0}) {
		t.Fatalf("tie ranking = %v (err=%v), want [2 3 1 0]", mrTie.Ranked, err)
	}

	// SoundPct takes precedence over Choice, matching docs/hedges.md and beam ranking.
	// When SoundPct disagrees with Choice (take 0 has highest Sound 0.90, take 1 has highest Choice 0.55),
	// Ranked puts take 0 first, Done comes from take 0, and Lead is 0 (no choice lead on top Sound).
	disagree := JudgeScores{
		Sound:       []float64{0.90, 0.65, 0.55},
		Done:        []float64{0.70, 0.80, 0.60},
		Choice:      []float64{0.20, 0.55, 0.15},
		NoneOfAbove: 0.10,
	}
	mrDis, err := MarksFromScores(disagree, 40, 3)
	if err != nil {
		t.Fatalf("disagree MarksFromScores: %v", err)
	}
	if !slices.Equal(mrDis.Ranked, []int{0, 1, 2}) || mrDis.TopIndex != 0 || mrDis.Marks.Done != 70 || mrDis.Marks.Lead != 0 {
		t.Fatalf("unexpected sound-first ranking/marks: ranked=%v top=%d marks=%+v", mrDis.Ranked, mrDis.TopIndex, mrDis.Marks)
	}

	// Equal SoundPct breaks ties by Choice desc before DonePct and VoiceIndex.
	soundTie := JudgeScores{
		Sound:       []float64{0.80, 0.80},
		Done:        []float64{0.90, 0.60},
		Choice:      []float64{0.30, 0.60},
		NoneOfAbove: 0.10,
	}
	mrST, err := MarksFromScores(soundTie, 40, 2)
	if err != nil || !slices.Equal(mrST.Ranked, []int{1, 0}) || mrST.TopIndex != 1 {
		t.Fatalf("sound-tie ranking = %v top=%d (err=%v), want [1 0] top=1", mrST.Ranked, mrST.TopIndex, err)
	}

	// Fail-closed invalid inputs.
	badCases := []struct {
		name  string
		s     JudgeScores
		floor uint64
		n     int
	}{
		{"zero_takes", valid, 40, 0},
		{"bad_floor", valid, 101, 3},
		{"short_sound", JudgeScores{[]float64{0.5}, []float64{0.5, 0.5}, []float64{0.5, 0.5}, 0}, 40, 2},
		{"short_done", JudgeScores{[]float64{0.5, 0.5}, []float64{0.5}, []float64{0.5, 0.5}, 0}, 40, 2},
		{"short_choice", JudgeScores{[]float64{0.5, 0.5}, []float64{0.5, 0.5}, []float64{0.5}, 0.5}, 40, 2},
		{"nan_sound", JudgeScores{[]float64{math.NaN()}, []float64{0.5}, []float64{0.5}, 0.5}, 40, 1},
		{"inf_done", JudgeScores{[]float64{0.5}, []float64{math.Inf(1)}, []float64{0.5}, 0.5}, 40, 1},
		{"neginf_choice", JudgeScores{[]float64{0.5}, []float64{0.5}, []float64{math.Inf(-1)}, 0.5}, 40, 1},
		{"nan_none", JudgeScores{[]float64{0.5}, []float64{0.5}, []float64{0.5}, math.NaN()}, 40, 1},
		{"neg_sound", JudgeScores{[]float64{-0.01}, []float64{0.5}, []float64{0.5}, 0.5}, 40, 1},
		{"over1_done", JudgeScores{[]float64{0.5}, []float64{1.01}, []float64{0.5}, 0.5}, 40, 1},
		{"over1_none", JudgeScores{[]float64{0.5}, []float64{0.5}, []float64{0.0}, 1.01}, 40, 1},
		{"sum_too_low", JudgeScores{[]float64{0.5}, []float64{0.5}, []float64{0.4}, 0.4}, 40, 1},
		{"sum_too_high", JudgeScores{[]float64{0.5}, []float64{0.5}, []float64{0.7}, 0.5}, 40, 1},
	}
	for _, tc := range badCases {
		if _, err := MarksFromScores(tc.s, tc.floor, tc.n); err == nil {
			t.Errorf("%s: unexpectedly accepted", tc.name)
		}
	}
}

func TestRunAllFourRulingsAndTree(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 4)

	t.Run("deny_then_widen_to_grant", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Digest = testRunDigest("widen-grant")
		cfg.Keep = 2
		cfg.Depth = 3
		cfg.Ladder = []Tier{
			{Name: "fast", Voices: []Voice{
				VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
					return fmt.Sprintf("weak-%d", r.VoiceIndex), nil
				}),
				VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
					return fmt.Sprintf("weak-%d", r.VoiceIndex), nil
				}),
			}},
			{Name: "elders", Voices: []Voice{
				VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
					return "strong-A", nil
				}),
				VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
					return "strong-B", nil
				}),
			}},
		}
		cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
			if req.Tier == 0 {
				// Both below floor (40%) -> both Screen rulings are "deny", survivors=0 -> widen.
				return JudgeScores{
					Sound:       []float64{0.20, 0.35},
					Done:        []float64{0.10, 0.10},
					Choice:      []float64{0.30, 0.40},
					NoneOfAbove: 0.30,
				}, nil
			}
			// Tier 1 clears floor and meets stop (80%).
			return JudgeScores{
				Sound:       []float64{0.92, 0.65},
				Done:        []float64{0.88, 0.50},
				Choice:      []float64{0.75, 0.15},
				NoneOfAbove: 0.10,
			}, nil
		})

		res, err := Run(ctx, pool, cfg, "Solve step by step")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Ruling != "grant" || res.Value != "top" || res.WinningTake == nil || res.WinningTake.Answer != "strong-A" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if res.Level != 2 || len(res.Rounds) != 2 {
			t.Fatalf("got level=%d rounds=%d, want 2, 2", res.Level, len(res.Rounds))
		}
		r0, r1 := res.Rounds[0], res.Rounds[1]
		if r0.Takes[0].Screen.Ruling != "deny" || r0.Takes[1].Screen.Ruling != "deny" || !r0.Widened {
			t.Fatalf("expected all-deny widen on round 0: %+v", r0)
		}
		if r0.Ruling.Ruling != "escalate" || r0.Ruling.Value != "next-tier" {
			t.Fatalf("round 0 ruling = %+v, want escalate next-tier", r0.Ruling)
		}
		if r1.Anchor != AnchorRound || r1.ParentRoundID != r0.ID || r1.Tier != 1 {
			t.Fatalf("round 1 anchor mismatch: %+v", r1)
		}
		if r1.ParentReceiptID != r0.JudgeRespReceipt.ID || r1.ParentReceiptRoot != r0.JudgeRespReceipt.Root {
			t.Fatalf("round 1 did not bind to round 0 judge receipt")
		}
		if res.TreeRoot == "" || r0.RoundRoot == "" || r1.RoundRoot == "" {
			t.Fatal("missing round/tree root")
		}
	})

	t.Run("defer_keep_and_depth_spent_best_so_far", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Keep = 2
		cfg.Depth = 2
		cfg.Ladder = []Tier{{
			Name: "pool",
			Voices: []Voice{
				VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
					if r.Depth == 1 {
						return "branch-A", nil
					}
					return fmt.Sprintf("leaf-%s-v0", r.BaseTake), nil
				}),
				VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
					if r.Depth == 1 {
						return "branch-B", nil
					}
					return fmt.Sprintf("leaf-%s-v1", r.BaseTake), nil
				}),
				VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
					if r.Depth == 1 {
						return "branch-C", nil
					}
					return fmt.Sprintf("leaf-%s-v2", r.BaseTake), nil
				}),
			},
		}}
		cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
			if req.Depth == 1 {
				// Close race (lead < 25%) -> defer "keep" top 2 (branch-B sound 70, branch-C sound 60; branch-A pruned).
				return JudgeScores{
					Sound:       []float64{0.55, 0.70, 0.60},
					Done:        []float64{0.40, 0.50, 0.45},
					Choice:      []float64{0.20, 0.36, 0.34},
					NoneOfAbove: 0.10,
				}, nil
			}
			// Depth 2 (depth_left=0): neither hits stop=80%, so both defer "top" ("depth spent, best so far").
			if req.BaseTake == "branch-B" {
				return JudgeScores{
					Sound:       []float64{0.73, 0.60, 0.50},
					Done:        []float64{0.70, 0.50, 0.40},
					Choice:      []float64{0.60, 0.20, 0.10},
					NoneOfAbove: 0.10,
				}, nil
			}
			return JudgeScores{
				Sound:       []float64{0.84, 0.60, 0.50},
				Done:        []float64{0.75, 0.50, 0.40},
				Choice:      []float64{0.65, 0.15, 0.10},
				NoneOfAbove: 0.10,
			}, nil
		})

		res, err := Run(ctx, pool, cfg, "Compare candidates")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Ruling != "defer" || res.Value != "top" || !strings.Contains(res.Reason, "depth spent") {
			t.Fatalf("unexpected depth-spent ruling: %+v", res)
		}
		if res.WinningTake == nil || res.WinningTake.Answer != "leaf-branch-C-v0" || res.WinningTake.SoundPct != 84 {
			t.Fatalf("unexpected winning best-so-far take: %+v", res.WinningTake)
		}
		if res.Levels[0].Nominees != 2 || res.Levels[0].Kept != 2 || len(res.Rounds) != 3 {
			t.Fatalf("unexpected beam stats: levels=%+v rounds=%d", res.Levels, len(res.Rounds))
		}
	})
}

func TestRunLargeUTF8Payloads(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 2)

	longQ := "Question: " + strings.Repeat("こんにちは世界🌟", 300) // > 2047 bytes
	longA := "Answer: " + strings.Repeat("ΔλΩ🚀", 350)       // > 2047 bytes
	shortA := "Short UTF-8 ✓"

	cfg := DefaultConfig()
	cfg.Keep = 1
	cfg.Depth = 2
	cfg.Ladder = []Tier{{
		Name: "mixed",
		Voices: []Voice{
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Question != longQ {
					return "", fmt.Errorf("question corrupted")
				}
				if r.Depth == 1 {
					return longA, nil
				}
				if r.BaseTake != longA {
					return "", fmt.Errorf("base take corrupted")
				}
				return longA + "-refined", nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				return shortA, nil
			}),
		},
	}}
	cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
		if req.Depth == 1 {
			// Refine longA.
			return JudgeScores{
				Sound:       []float64{0.78, 0.50},
				Done:        []float64{0.60, 0.40},
				Choice:      []float64{0.70, 0.20},
				NoneOfAbove: 0.10,
			}, nil
		}
		return JudgeScores{
			Sound:       []float64{0.94, 0.50},
			Done:        []float64{0.90, 0.40},
			Choice:      []float64{0.80, 0.10},
			NoneOfAbove: 0.10,
		}, nil
	})

	res, err := Run(ctx, pool, cfg, longQ)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Ruling != "grant" || res.WinningTake == nil || res.WinningTake.Answer != longA+"-refined" {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Verify wire frames used digest tag for >2047 B and inline tag for <=2047 B.
	r0 := res.Rounds[0]
	tagReq, _, _, err := DecodeFrameHeader(r0.Takes[0].ReqReceipt.Tokens)
	if err != nil || tagReq != FrameTagDigest {
		t.Fatalf("long request frame tag = 0x%02x (err=%v), want FrameTagDigest", tagReq, err)
	}
	tagRespLong, _, _, err := DecodeFrameHeader(r0.Takes[0].RespReceipt.Tokens)
	if err != nil || tagRespLong != FrameTagDigest {
		t.Fatalf("long response frame tag = 0x%02x (err=%v), want FrameTagDigest", tagRespLong, err)
	}
	tagRespShort, inlineShort, _, err := DecodeFrameHeader(r0.Takes[1].RespReceipt.Tokens)
	if err != nil || tagRespShort != FrameTagInline || string(inlineShort) != shortA {
		t.Fatalf("short response frame tag = 0x%02x inline=%q (err=%v)", tagRespShort, inlineShort, err)
	}
}

func TestRunConcurrencyTimeoutOmittedAndZeroReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// Fewer lanes (2) than concurrent voices (5) must still run all voices concurrently.
	pool := newTestPool(t, 2)

	t.Run("partial_timeout_and_voice_error_omitted", func(t *testing.T) {
		var fastReady sync.WaitGroup
		fastReady.Add(3)
		cfg := DefaultConfig()
		cfg.Keep = 1
		cfg.Depth = 1
		cfg.RoundTimeout = 600 * time.Millisecond
		cfg.Ladder = []Tier{{
			Name: "concurrent",
			Voices: []Voice{
				VoiceFunc(func(vctx context.Context, _ VoiceRequest) (string, error) {
					fastReady.Done()
					fastReady.Wait()
					return "fast-0", nil
				}),
				VoiceFunc(func(vctx context.Context, _ VoiceRequest) (string, error) {
					fastReady.Done()
					fastReady.Wait()
					return "fast-1", nil
				}),
				VoiceFunc(func(vctx context.Context, _ VoiceRequest) (string, error) {
					fastReady.Done()
					fastReady.Wait()
					return "fast-2", nil
				}),
				VoiceFunc(func(vctx context.Context, _ VoiceRequest) (string, error) {
					return "", errors.New("non-fatal voice refusal")
				}),
				VoiceFunc(func(vctx context.Context, _ VoiceRequest) (string, error) {
					<-vctx.Done() // straggler canceled by RoundTimeout
					return "", vctx.Err()
				}),
			},
		}}
		cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
			if len(req.Takes) != 3 {
				return JudgeScores{}, fmt.Errorf("expected 3 takes, got %d", len(req.Takes))
			}
			return JudgeScores{
				Sound:       []float64{0.91, 0.70, 0.65},
				Done:        []float64{0.88, 0.50, 0.45},
				Choice:      []float64{0.70, 0.15, 0.10},
				NoneOfAbove: 0.05,
			}, nil
		})

		res, err := Run(ctx, pool, cfg, "Concurrent fanout")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Ruling != "grant" || res.WinningTake == nil || res.WinningTake.Answer != "fast-0" {
			t.Fatalf("unexpected result: %+v", res)
		}
		r0 := res.Rounds[0]
		if len(r0.Takes) != 3 || len(r0.Attempts) != 5 {
			t.Fatalf("got takes=%d attempts=%d, want 3, 5", len(r0.Takes), len(r0.Attempts))
		}
		if r0.Attempts[3].Replied || r0.Attempts[3].TimedOut || r0.Attempts[3].Error == "" {
			t.Fatalf("expected voice 3 non-fatal error attempt, got %+v", r0.Attempts[3])
		}
		if r0.Attempts[4].Replied || !r0.Attempts[4].TimedOut {
			t.Fatalf("expected voice 4 timeout attempt, got %+v", r0.Attempts[4])
		}
	})

	t.Run("zero_reply_round_widens_then_grants", func(t *testing.T) {
		var judgeCalled atomic.Int32
		cfg := DefaultConfig()
		cfg.Keep = 1
		cfg.Depth = 2
		cfg.RoundTimeout = 400 * time.Millisecond
		cfg.Ladder = []Tier{
			{Name: "dead", Voices: []Voice{
				VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "", errors.New("v0 down") }),
				VoiceFunc(func(vctx context.Context, _ VoiceRequest) (string, error) { <-vctx.Done(); return "", vctx.Err() }),
			}},
			{Name: "backup", Voices: []Voice{
				VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "recovered", nil }),
			}},
		}
		cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
			judgeCalled.Add(1)
			if req.Tier == 0 {
				t.Fatal("judge should not be called for 0-reply round")
			}
			return JudgeScores{
				Sound:       []float64{0.95},
				Done:        []float64{0.92},
				Choice:      []float64{0.90},
				NoneOfAbove: 0.10,
			}, nil
		})

		res, err := Run(ctx, pool, cfg, "Recover from 0-reply round")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if judgeCalled.Load() != 1 || res.Ruling != "grant" || res.WinningTake.Answer != "recovered" {
			t.Fatalf("unexpected result: judgeCalled=%d res=%+v", judgeCalled.Load(), res)
		}
		if res.Rounds[0].JudgeCalled || res.Rounds[0].Ruling.Ruling != "escalate" || res.Rounds[0].Ruling.Value != "next-tier" {
			t.Fatalf("round 0 unexpected: %+v", res.Rounds[0])
		}
	})
}

func TestRunJudgeErrorAndInvalidScoresFailClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 2)

	badJudges := []struct {
		name  string
		judge Judge
		jto   time.Duration
	}{
		{
			name: "judge_error",
			judge: JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
				return JudgeScores{}, errors.New("judge backend error")
			}),
		},
		{
			name: "judge_nan",
			judge: JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
				return JudgeScores{Sound: []float64{math.NaN()}, Done: []float64{0.9}, Choice: []float64{0.9}, NoneOfAbove: 0.1}, nil
			}),
		},
		{
			name: "judge_inf",
			judge: JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
				return JudgeScores{Sound: []float64{0.9}, Done: []float64{math.Inf(1)}, Choice: []float64{0.9}, NoneOfAbove: 0.1}, nil
			}),
		},
		{
			name: "judge_bad_len",
			judge: JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
				return JudgeScores{Sound: []float64{0.9, 0.8}, Done: []float64{0.9}, Choice: []float64{0.9}, NoneOfAbove: 0.1}, nil
			}),
		},
		{
			name: "judge_timeout",
			jto:  40 * time.Millisecond,
			judge: JudgeFunc(func(jctx context.Context, _ JudgeRequest) (JudgeScores, error) {
				<-jctx.Done()
				return JudgeScores{}, jctx.Err()
			}),
		},
	}

	for _, tc := range badJudges {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Keep = 1
			cfg.Depth = 2
			cfg.JudgeTimeout = tc.jto
			cfg.Ladder = []Tier{{Name: "p", Voices: []Voice{
				VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "candidate", nil }),
			}}}
			cfg.Judge = tc.judge

			res, err := Run(ctx, pool, cfg, "Judge fail closed")
			if err != nil {
				t.Fatalf("expected fail-closed ruling, got uncatchable error: %v", err)
			}
			if res.Ruling != "escalate" || res.Value != "caller" || res.WinningTake != nil {
				t.Fatalf("got (%q, %q, take=%v), want escalate caller", res.Ruling, res.Value, res.WinningTake)
			}
			if !res.Rounds[0].JudgeCalled || res.Rounds[0].JudgeError == "" {
				t.Fatalf("expected recorded judge error on round 0: %+v", res.Rounds[0])
			}
		})
	}
}

func TestRunLadderExhaustionFailClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 2)

	cfg := DefaultConfig()
	cfg.Keep = 1
	cfg.Depth = 4
	cfg.Ladder = []Tier{
		{Name: "t0", Voices: []Voice{VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "t0", nil })}},
		{Name: "t1", Voices: []Voice{VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "t1", nil })}},
	}
	cfg.Judge = JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
		// nobody 60% >= widenAt 50% on every tier -> tries to escalate next-tier even though depth_left > 0.
		return JudgeScores{Sound: []float64{0.60}, Done: []float64{0.50}, Choice: []float64{0.40}, NoneOfAbove: 0.60}, nil
	})

	res, err := Run(ctx, pool, cfg, "Exhaust ladder")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Ruling != "escalate" || res.Value != "caller" || res.Level != 2 || len(res.Rounds) != 2 {
		t.Fatalf("expected ladder exhaustion at level 2 -> escalate caller, got %+v", res)
	}
	if !strings.Contains(res.Rounds[1].Ruling.Reason, "ladder exhausted") {
		t.Fatalf("expected ladder exhausted reason, got %q", res.Rounds[1].Ruling.Reason)
	}
}

func TestRunMultiGrantTieBreak(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 4)

	cfg := DefaultConfig()
	cfg.Keep = 3
	cfg.Depth = 2
	cfg.Ladder = []Tier{{
		Name: "voices",
		Voices: []Voice{
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "branch-0", nil
				}
				return r.BaseTake + "-leaf", nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "branch-1", nil
				}
				return r.BaseTake + "-alt", nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "branch-2", nil
				}
				return r.BaseTake + "-other", nil
			}),
		},
	}}
	cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
		if req.Depth == 1 {
			// Equal choices (lead=0 < clear) -> defer "keep" for all 3 branches.
			// Scores: branch-0=0.70, branch-1=0.65, branch-2=0.60 -> deterministic order Round 1 (branch-0), Round 2 (branch-1), Round 3 (branch-2).
			return JudgeScores{
				Sound:       []float64{0.70, 0.65, 0.60},
				Done:        []float64{0.50, 0.50, 0.50},
				Choice:      []float64{0.30, 0.30, 0.30},
				NoneOfAbove: 0.10,
			}, nil
		}
		// All three level-2 rounds grant (done >= 80%):
		// Round 1 (branch-0): sound 85%
		// Round 2 (branch-1): sound 92% -> highest sound & lowest round ID vs Round 3
		// Round 3 (branch-2): sound 92% (tie on sound with Round 2!)
		sound0 := 0.85
		if req.BaseTake == "branch-1" || req.BaseTake == "branch-2" {
			sound0 = 0.92
		}
		return JudgeScores{
			Sound:       []float64{sound0, 0.50, 0.50},
			Done:        []float64{0.90, 0.40, 0.40},
			Choice:      []float64{0.80, 0.10, 0.05},
			NoneOfAbove: 0.05,
		}, nil
	})

	res, err := Run(ctx, pool, cfg, "Multi-grant tie break")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Ruling != "grant" || res.WinningRoundID != 2 || res.WinningTake == nil || res.WinningTake.Answer != "branch-1-leaf" {
		t.Fatalf("got winning round=%d take=%v, want round 2 branch-1-leaf", res.WinningRoundID, res.WinningTake)
	}
	if len(res.Rounds) != 4 || !res.Rounds[2].Won || res.Rounds[1].Won || res.Rounds[3].Won {
		t.Fatalf("unexpected Won flags across rounds")
	}
}

type tamperExchanger struct {
	inner             exchanger
	tamperVoiceReq    bool
	tamperVoiceResp   bool
	tamperJudgeReq    bool
	tamperJudgeResp   bool
	recordAllBindings bool
	mu                sync.Mutex
	bindings          []string
}

func (e *tamperExchanger) Exchange(
	ctx context.Context,
	binding, reqKind string,
	reqTokens []uint16,
	handle func(link.Receipt) (string, []uint16, error),
) (link.Receipt, link.Receipt, error) {
	if e.recordAllBindings {
		e.mu.Lock()
		e.bindings = append(e.bindings, binding)
		e.mu.Unlock()
	}
	isJudge := e.tamperJudgeReq || e.tamperJudgeResp
	wrappedHandle := func(rec link.Receipt) (string, []uint16, error) {
		if e.tamperVoiceReq || (isJudge && e.tamperJudgeReq && len(e.bindings) > 1) {
			cp := rec
			cp.Tokens = slices.Clone(rec.Tokens)
			cp.Tokens[len(cp.Tokens)-1] ^= 1
			rec = cp
		}
		return handle(rec)
	}
	reqRec, respRec, err := e.inner.Exchange(ctx, binding, reqKind, reqTokens, wrappedHandle)
	if err != nil {
		return reqRec, respRec, err
	}
	if e.tamperVoiceResp || (isJudge && e.tamperJudgeResp && len(e.bindings) > 1) {
		respRec.Tokens = slices.Clone(respRec.Tokens)
		respRec.Tokens[len(respRec.Tokens)-1] ^= 1
	}
	return reqRec, respRec, nil
}

func TestRunUncatchableWireAndTamperErrors(t *testing.T) {
	t.Run("closed_pair_pool_fails_immediately", func(t *testing.T) {
		pool, err := link.NewPairPoolV1(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		pool.Close()

		cfg := DefaultConfig()
		cfg.Keep = 1
		cfg.Depth = 1
		cfg.Ladder = []Tier{{Name: "p", Voices: []Voice{
			VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "ok", nil }),
		}}}
		cfg.Judge = JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
			return JudgeScores{Sound: []float64{0.9}, Done: []float64{0.9}, Choice: []float64{0.9}, NoneOfAbove: 0.1}, nil
		})

		if _, err := Run(t.Context(), pool, cfg, "closed pool"); err == nil {
			t.Fatal("expected uncatchable error on closed PairPool")
		}
	})

	t.Run("parent_ctx_canceled_fails_immediately", func(t *testing.T) {
		pool := newTestPool(t, 2)
		runCtx, cancel := context.WithCancel(t.Context())
		cfg := DefaultConfig()
		cfg.Keep = 1
		cfg.Depth = 1
		cfg.Ladder = []Tier{{Name: "p", Voices: []Voice{
			VoiceFunc(func(vctx context.Context, _ VoiceRequest) (string, error) {
				cancel()
				<-vctx.Done()
				return "", vctx.Err()
			}),
		}}}
		cfg.Judge = JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
			return JudgeScores{Sound: []float64{0.9}, Done: []float64{0.9}, Choice: []float64{0.9}, NoneOfAbove: 0.1}, nil
		})

		if _, err := Run(runCtx, pool, cfg, "cancel parent"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	for _, tc := range []struct {
		name            string
		tamperVoiceReq  bool
		tamperVoiceResp bool
		tamperJudgeReq  bool
		tamperJudgeResp bool
	}{
		{"voice_req_tamper", true, false, false, false},
		{"voice_resp_tamper", false, true, false, false},
		{"judge_req_tamper", false, false, true, false},
		{"judge_resp_tamper", false, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := newTestPool(t, 2)
			ex := &tamperExchanger{
				inner:             pool,
				tamperVoiceReq:    tc.tamperVoiceReq,
				tamperVoiceResp:   tc.tamperVoiceResp,
				tamperJudgeReq:    tc.tamperJudgeReq,
				tamperJudgeResp:   tc.tamperJudgeResp,
				recordAllBindings: true,
			}
			cfg := DefaultConfig()
			cfg.Keep = 1
			cfg.Depth = 1
			cfg.Ladder = []Tier{{Name: "p", Voices: []Voice{
				VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "answer", nil }),
			}}}
			cfg.Judge = JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
				return JudgeScores{Sound: []float64{0.9}, Done: []float64{0.9}, Choice: []float64{0.9}, NoneOfAbove: 0.1}, nil
			})

			if _, err := runWithExchanger(t.Context(), ex, cfg, "tamper check"); err == nil {
				t.Fatalf("%s: expected uncatchable integrity error", tc.name)
			}
		})
	}
}

func TestRunParentBindingAndTreeRootCommitsAllRounds(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 4)

	cfg := DefaultConfig()
	cfg.Digest = testRunDigest("tree-root-binding")
	cfg.Keep = 2
	cfg.Depth = 2
	cfg.Ladder = []Tier{{
		Name: "p",
		Voices: []Voice{
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Receipt.ID == "" || r.Receipt.Root == "" {
					return "", errors.New("missing receipt on VoiceRequest")
				}
				if r.Depth == 1 {
					return "keep-0", nil
				}
				return r.BaseTake + "-0", nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "keep-1", nil
				}
				return r.BaseTake + "-1", nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "pruned-2", nil
				}
				return r.BaseTake + "-2", nil
			}),
		},
	}}
	cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
		if req.Receipt.ID == "" || req.Receipt.Root == "" {
			return JudgeScores{}, errors.New("missing receipt on JudgeRequest")
		}
		if req.Depth == 1 {
			return JudgeScores{
				Sound:       []float64{0.75, 0.70, 0.45},
				Done:        []float64{0.60, 0.55, 0.30},
				Choice:      []float64{0.35, 0.35, 0.20},
				NoneOfAbove: 0.10,
			}, nil
		}
		if req.BaseTake == "keep-0" {
			return JudgeScores{
				Sound:       []float64{0.93, 0.50, 0.30},
				Done:        []float64{0.90, 0.40, 0.20},
				Choice:      []float64{0.80, 0.10, 0.05},
				NoneOfAbove: 0.05,
			}, nil
		}
		return JudgeScores{
			Sound:       []float64{0.65, 0.50, 0.30},
			Done:        []float64{0.50, 0.40, 0.20},
			Choice:      []float64{0.50, 0.25, 0.15},
			NoneOfAbove: 0.10,
		}, nil
	})

	res, err := Run(ctx, pool, cfg, "Bind tree")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Rounds) != 3 || res.WinningRoundID != 1 {
		t.Fatalf("got rounds=%d winningRound=%d, want 3, 1", len(res.Rounds), res.WinningRoundID)
	}

	// Verify child rounds bind to parent take receipt ID & root AND parent judge receipt.
	r0, r1, r2 := res.Rounds[0], res.Rounds[1], res.Rounds[2]
	if r1.Anchor != AnchorTake || r1.ParentTakeID != r0.Takes[0].ID ||
		r1.ParentReceiptID != r0.Takes[0].RespReceipt.ID || r1.ParentReceiptRoot != r0.Takes[0].RespReceipt.Root {
		t.Fatalf("round 1 parent receipt binding mismatch: %+v", r1)
	}
	if r2.Anchor != AnchorTake || r2.ParentTakeID != r0.Takes[1].ID ||
		r2.ParentReceiptID != r0.Takes[1].RespReceipt.ID || r2.ParentReceiptRoot != r0.Takes[1].RespReceipt.Root {
		t.Fatalf("round 2 parent receipt binding mismatch: %+v", r2)
	}
	if r1.ParentBinding == r2.ParentBinding || r1.JudgeBinding == r2.JudgeBinding {
		t.Fatal("distinct branches must have distinct parent and judge bindings")
	}

	// Verify TreeRoot commits to non-winning/pruned branches and takes (including denied take).
	mutated := res
	mutated.Rounds = slices.Clone(res.Rounds)
	mutated.Rounds[2].Takes = slices.Clone(res.Rounds[2].Takes)
	mutated.Rounds[2].Takes[2].RespReceipt.ID = "deadbeef"
	mutated.Rounds[2].RoundRoot = computeRoundRoot(&mutated.Rounds[2])
	if computeTreeRoot(cfg.Digest, cfg, mutated) == res.TreeRoot {
		t.Fatal("TreeRoot did not change when non-winning branch denied take receipt changed")
	}

	// Verify JudgeBinding sensitivity to take response receipt ID.
	altBind := hashFields("fari/hedge/v1/judge", cfg.Digest, fmt.Sprintf("%d", r0.ID), fmt.Sprintf("%d", r0.Depth), fmt.Sprintf("%d", r0.Tier), r0.ParentBinding,
		"0", r0.Takes[0].ReqReceipt.ID, r0.Takes[0].RespReceipt.ID, r0.Takes[0].RespReceipt.Root,
		"1", r0.Takes[1].ReqReceipt.ID, r0.Takes[1].RespReceipt.ID, r0.Takes[1].RespReceipt.Root,
		"2", r0.Takes[2].ReqReceipt.ID, r0.Takes[2].RespReceipt.ID, r0.Takes[2].RespReceipt.Root,
	)
	if altBind != r0.JudgeBinding {
		t.Fatalf("JudgeBinding mismatch: got %s, want %s", r0.JudgeBinding, altBind)
	}
	tamperJudgeBind := hashFields("fari/hedge/v1/judge", cfg.Digest, fmt.Sprintf("%d", r0.ID), fmt.Sprintf("%d", r0.Depth), fmt.Sprintf("%d", r0.Tier), r0.ParentBinding,
		"0", r0.Takes[0].ReqReceipt.ID, "tampered-resp-id", r0.Takes[0].RespReceipt.Root,
		"1", r0.Takes[1].ReqReceipt.ID, r0.Takes[1].RespReceipt.ID, r0.Takes[1].RespReceipt.Root,
		"2", r0.Takes[2].ReqReceipt.ID, r0.Takes[2].RespReceipt.ID, r0.Takes[2].RespReceipt.Root,
	)
	if tamperJudgeBind == r0.JudgeBinding {
		t.Fatal("JudgeBinding failed to commit to take response receipt ID")
	}
}

func TestRunConfigValidationAndEscalateDepthZero(t *testing.T) {
	pool := newTestPool(t, 2)
	okVoice := VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "ok", nil })
	okJudge := JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
		return JudgeScores{Sound: []float64{0.60}, Done: []float64{0.50}, Choice: []float64{0.40}, NoneOfAbove: 0.60}, nil
	})

	base := DefaultConfig()
	base.Keep = 1
	base.Depth = 1
	base.Ladder = []Tier{{Name: "p", Voices: []Voice{okVoice}}}
	base.Judge = okJudge

	if _, err := Run(t.Context(), nil, base, "q"); err == nil {
		t.Fatal("accepted nil pool")
	}
	if _, err := Run(nil, pool, base, "q"); err == nil {
		t.Fatal("accepted nil ctx")
	}
	badCfg := base
	badCfg.Judge = nil
	if _, err := Run(t.Context(), pool, badCfg, "q"); err == nil {
		t.Fatal("accepted nil judge")
	}
	badCfg = base
	badCfg.Floor = 101
	if _, err := Run(t.Context(), pool, badCfg, "q"); err == nil {
		t.Fatal("accepted Floor > 100")
	}
	badCfg = base
	badCfg.RoundTimeout = -time.Second
	if _, err := Run(t.Context(), pool, badCfg, "q"); err == nil {
		t.Fatal("accepted negative RoundTimeout")
	}
	badCfg = base
	badCfg.Digest = "BADHEX"
	if _, err := Run(t.Context(), pool, badCfg, "q"); err == nil {
		t.Fatal("accepted invalid Digest")
	}
	badCfg = base
	badCfg.Ladder = []Tier{{Name: "p", Voices: []Voice{nil}}}
	if _, err := Run(t.Context(), pool, badCfg, "q"); err == nil {
		t.Fatal("accepted nil Voice")
	}

	// Valid depth=1 (depth_left=0) with nobody >= widenAt -> escalate "caller" ("none fit, no depth").
	res, err := Run(t.Context(), pool, base, "nobody likes any take")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Ruling != "escalate" || res.Value != "caller" || res.WinningTake != nil || !strings.Contains(res.Reason, "no depth") {
		t.Fatalf("expected escalate caller (no depth), got %+v", res)
	}

	// Also cover Floor == 0 explicitly (all takes accepted at 0% sound).
	zeroFloor := base
	zeroFloor.Floor = 0
	zeroFloor.Stop = 0
	zeroFloor.WidenAt = 100
	zeroFloor.Judge = JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
		return JudgeScores{Sound: []float64{0.0}, Done: []float64{0.0}, Choice: []float64{1.0}, NoneOfAbove: 0.0}, nil
	})
	res0, err := Run(t.Context(), pool, zeroFloor, "zero floor")
	if err != nil || res0.Ruling != "grant" {
		t.Fatalf("zeroFloor got (%+v, %v), want grant", res0, err)
	}
}

func TestRunBeamPrunedLevelAndTicketBudgetAccounting(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 4)

	cfg := DefaultConfig()
	cfg.Keep = 2
	cfg.Depth = 3
	cfg.Ladder = []Tier{{
		Name: "p",
		Voices: []Voice{
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				return fmt.Sprintf("d%d-r%d-v0", r.Depth, r.RoundID), nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				return fmt.Sprintf("d%d-r%d-v1", r.Depth, r.RoundID), nil
			}),
		},
	}}
	cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
		switch req.Depth {
		case 1:
			// Close -> defer keep (2 nominees -> Round 1 and Round 2).
			return JudgeScores{Sound: []float64{0.75, 0.70}, Done: []float64{0.50, 0.50}, Choice: []float64{0.45, 0.45}, NoneOfAbove: 0.10}, nil
		case 2:
			// Round 1 (base d1-r0-v0) has higher sound (0.78, 0.76) -> keeps both!
			// Round 2 (base d1-r0-v1) has lower sound (0.50, 0.45) -> beam-pruned completely!
			if req.BaseTake == "d1-r0-v0" {
				return JudgeScores{Sound: []float64{0.78, 0.76}, Done: []float64{0.50, 0.50}, Choice: []float64{0.45, 0.45}, NoneOfAbove: 0.10}, nil
			}
			return JudgeScores{Sound: []float64{0.50, 0.45}, Done: []float64{0.40, 0.40}, Choice: []float64{0.45, 0.45}, NoneOfAbove: 0.10}, nil
		default:
			return JudgeScores{Sound: []float64{0.92, 0.60}, Done: []float64{0.90, 0.50}, Choice: []float64{0.80, 0.10}, NoneOfAbove: 0.10}, nil
		}
	})

	res, err := Run(ctx, pool, cfg, "Beam pruning level 2")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Ruling != "grant" || res.Level != 3 || len(res.Rounds) != 5 {
		t.Fatalf("unexpected result: ruling=%s level=%d rounds=%d", res.Ruling, res.Level, len(res.Rounds))
	}
	if !res.Rounds[2].BeamPruned || res.Rounds[1].BeamPruned {
		t.Fatalf("expected Round 2 BeamPruned=true and Round 1 BeamPruned=false: r1=%v r2=%v", res.Rounds[1].BeamPruned, res.Rounds[2].BeamPruned)
	}
	if res.Budget.MaxTickets != 15 || res.TicketsUsed != 15 {
		t.Fatalf("got budget=%+v ticketsUsed=%d, want 15/15", res.Budget, res.TicketsUsed)
	}
}

func TestRunDeferTopSingleBranchRefinement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 2)

	cfg := DefaultConfig()
	cfg.Keep = 2
	cfg.Depth = 2
	cfg.Ladder = []Tier{{
		Name: "p",
		Voices: []Voice{
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "clear-leader", nil
				}
				return r.BaseTake + "-refined", nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				return "runner-up", nil
			}),
		},
	}}
	cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
		if req.Depth == 1 {
			// Clear lead (0.70 - 0.15 = 0.55 / 0.95 = 58% >= clear 25%), done 60% < stop 80% -> defer "top" (single child round despite Keep=2).
			return JudgeScores{Sound: []float64{0.75, 0.50}, Done: []float64{0.60, 0.40}, Choice: []float64{0.70, 0.15}, NoneOfAbove: 0.15}, nil
		}
		return JudgeScores{Sound: []float64{0.93, 0.50}, Done: []float64{0.90, 0.40}, Choice: []float64{0.80, 0.10}, NoneOfAbove: 0.10}, nil
	})

	res, err := Run(ctx, pool, cfg, "Clear lead refinement")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Ruling != "grant" || len(res.Rounds) != 2 || res.Levels[0].Nominees != 1 || res.Levels[0].Kept != 1 {
		t.Fatalf("expected single child refinement round, got levels=%+v rounds=%d", res.Levels, len(res.Rounds))
	}
	if res.Rounds[0].Ruling.Ruling != "defer" || res.Rounds[0].Ruling.Value != "top" {
		t.Fatalf("expected round 0 ruling defer top, got %+v", res.Rounds[0].Ruling)
	}
	if res.WinningTake == nil || res.WinningTake.Answer != "clear-leader-refined" {
		t.Fatalf("unexpected winning take: %+v", res.WinningTake)
	}
}

func TestRunBeamRankingSoundFirstAndChoiceTieBreak(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 4)

	// Depth 1 returns two takes where take 0 has higher Sound (0.90) but lower Choice (0.25)
	// than take 1 (Sound 0.60, Choice 0.55). With Keep=1, beam must refine take 0 (Sound 90%).
	cfg := DefaultConfig()
	cfg.Keep = 1
	cfg.Depth = 2
	cfg.Ladder = []Tier{{
		Name: "p",
		Voices: []Voice{
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "high-sound", nil
				}
				return r.BaseTake + "-leaf", nil
			}),
			VoiceFunc(func(_ context.Context, r VoiceRequest) (string, error) {
				if r.Depth == 1 {
					return "high-choice", nil
				}
				return r.BaseTake + "-alt", nil
			}),
		},
	}}
	cfg.Judge = JudgeFunc(func(_ context.Context, req JudgeRequest) (JudgeScores, error) {
		if req.Depth == 1 {
			return JudgeScores{
				Sound:       []float64{0.90, 0.60},
				Done:        []float64{0.50, 0.50},
				Choice:      []float64{0.25, 0.55},
				NoneOfAbove: 0.20,
			}, nil
		}
		return JudgeScores{
			Sound:       []float64{0.95, 0.50},
			Done:        []float64{0.90, 0.40},
			Choice:      []float64{0.80, 0.10},
			NoneOfAbove: 0.10,
		}, nil
	})
	res, err := Run(ctx, pool, cfg, "Sound vs Choice consistency")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Ruling != "grant" || res.WinningTake == nil || res.WinningTake.Answer != "high-sound-leaf" {
		t.Fatalf("expected highest-sound branch high-sound-leaf, got %+v", res.WinningTake)
	}
}

func TestPendingJudgeTicketBudgetAccounting(t *testing.T) {
	// Simulate 3 concurrent rounds in one frontier level with voiceCount=2 and maxTickets=10
	// after 3 tickets were used on level 1:
	// Round 0 reserves 2+1 (used=5, pending=1; total reserved=6 <= 10)
	// Round 1 reserves 2+1 (used=7, pending=2; total reserved=9 <= 10)
	// Round 2 needs 2+1 against reserved=9 (9+3 = 12 > 10) -> must reject!
	used, pending, err := reserveFrontierTickets(3, 0, 2, 10)
	if err != nil || used != 5 || pending != 1 {
		t.Fatalf("round 0 reserve = (%d, %d, %v), want (5, 1, nil)", used, pending, err)
	}
	used, pending, err = reserveFrontierTickets(used, pending, 2, 10)
	if err != nil || used != 7 || pending != 2 {
		t.Fatalf("round 1 reserve = (%d, %d, %v), want (7, 2, nil)", used, pending, err)
	}
	if _, _, err := reserveFrontierTickets(used, pending, 2, 10); err == nil {
		t.Fatal("expected round 2 to fail closed when accounting for pending judge tickets")
	}

	// Verify 0-reply round does not charge a judge ticket to TicketsUsed.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := newTestPool(t, 2)
	cfg := DefaultConfig()
	cfg.Keep = 1
	cfg.Depth = 2
	cfg.Ladder = []Tier{
		{Name: "dead", Voices: []Voice{
			VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "", errors.New("fail") }),
			VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "", errors.New("fail") }),
		}},
		{Name: "live", Voices: []Voice{
			VoiceFunc(func(_ context.Context, _ VoiceRequest) (string, error) { return "ok", nil }),
		}},
	}
	cfg.Judge = JudgeFunc(func(_ context.Context, _ JudgeRequest) (JudgeScores, error) {
		return JudgeScores{Sound: []float64{0.95}, Done: []float64{0.90}, Choice: []float64{0.90}, NoneOfAbove: 0.10}, nil
	})
	res, err := Run(ctx, pool, cfg, "zero-reply skips judge ticket")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Tier 0: 2 voices + 0 judge = 2. Tier 1: 1 voice + 1 judge = 2. Total = 4 (Budget.MaxTickets = 6).
	if res.TicketsUsed != 4 || res.Budget.MaxTickets != 6 {
		t.Fatalf("got TicketsUsed=%d MaxTickets=%d, want 4/6", res.TicketsUsed, res.Budget.MaxTickets)
	}
}
