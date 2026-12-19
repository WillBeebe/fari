// Package hedge drives bounded beam-search Fari hedges over link.PairPool.Exchange
// using policies compiled from examples/fari2/hedge_policy.fari.
package hedge

//go:generate sh -c "go run ../cmd/faric go -package hedge ../../examples/fari2/hedge_policy.fari > policy_gen.go.tmp && mv policy_gen.go.tmp policy_gen.go || { rm -f policy_gen.go.tmp; exit 1; }"

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WillBeebe/fari/wire/link"
)

// AnchorKind identifies how a hedge round was anchored in the search tree.
type AnchorKind string

const (
	AnchorRoot  AnchorKind = "root"
	AnchorTake  AnchorKind = "take"
	AnchorRound AnchorKind = "round"
)

// VoiceRequest carries one prompt turn sent to a voice inside a hedge round.
type VoiceRequest struct {
	RunDigest  string
	RoundID    int
	Depth      int
	Tier       int
	VoiceIndex int
	Question   string
	BaseTake   string
	Receipt    link.Receipt
}

// Voice answers a hedge question or refines a prior take. Errors returned by
// Ask (when the parent run context is active and transport succeeded) omit that
// voice from the round without failing the hedge.
type Voice interface {
	Ask(ctx context.Context, req VoiceRequest) (string, error)
}

// VoiceFunc adapts a function to the Voice interface.
type VoiceFunc func(ctx context.Context, req VoiceRequest) (string, error)

// Ask implements Voice.
func (f VoiceFunc) Ask(ctx context.Context, req VoiceRequest) (string, error) {
	return f(ctx, req)
}

// JudgeTake describes one replied take sent to the Judge for marking.
type JudgeTake struct {
	VoiceIndex      int    `json:"voice_index"`
	Answer          string `json:"answer"`
	ReqReceiptID    string `json:"req_receipt_id"`
	RespReceiptID   string `json:"resp_receipt_id"`
	RespReceiptRoot string `json:"resp_receipt_root"`
}

// JudgeRequest carries all replied takes of one round to the Judge.
type JudgeRequest struct {
	RunDigest string       `json:"run_digest"`
	RoundID   int          `json:"round_id"`
	Depth     int          `json:"depth"`
	Tier      int          `json:"tier"`
	Question  string       `json:"question"`
	BaseTake  string       `json:"base_take,omitempty"`
	Takes     []JudgeTake  `json:"takes"`
	Receipt   link.Receipt `json:"-"`
}

// Judge marks all replied takes in a round with Sound, Done, Choice, and
// NoneOfAbove probabilities in [0, 1].
type Judge interface {
	Judge(ctx context.Context, req JudgeRequest) (JudgeScores, error)
}

// JudgeFunc adapts a function to the Judge interface.
type JudgeFunc func(ctx context.Context, req JudgeRequest) (JudgeScores, error)

// Judge implements Judge.
func (f JudgeFunc) Judge(ctx context.Context, req JudgeRequest) (JudgeScores, error) {
	return f(ctx, req)
}

// Tier is one capability rung of a flat escalation ladder.
type Tier struct {
	Name   string
	Voices []Voice
}

// Config configures a bounded hedge execution.
type Config struct {
	// Digest optionally supplies a 64-char lowercase hex SHA-256 run digest.
	// When empty, Run generates a fresh cryptographic digest per execution.
	Digest string

	Ladder       []Tier
	Judge        Judge
	Keep         int
	Depth        int
	Floor        uint64
	WidenAt      uint64
	Stop         uint64
	Clear        uint64
	RoundTimeout time.Duration
	JudgeTimeout time.Duration
}

// DefaultConfig returns the policy defaults matching hedge_policy.fari.
func DefaultConfig() Config {
	return Config{
		Keep:         2,
		Depth:        3,
		Floor:        40,
		WidenAt:      50,
		Stop:         80,
		Clear:        25,
		RoundTimeout: 10 * time.Second,
	}
}

// Take holds one verified voice response and its compiled Screen outcome.
type Take struct {
	ID            int
	RoundID       int
	Depth         int
	Tier          int
	VoiceIndex    int
	Answer        string
	PayloadDigest string
	SoundPct      uint64
	DonePct       uint64
	ChoiceProb    float64
	Screen        ScreenResult
	Denied        bool
	ReqReceipt    link.Receipt
	RespReceipt   link.Receipt
}

// VoiceAttempt records the outcome of asking one voice in a round, including
// omitted stragglers and non-fatal voice errors.
type VoiceAttempt struct {
	VoiceIndex int
	Replied    bool
	TimedOut   bool
	Error      string
	TakeID     int // -1 when omitted
}

// Round records the full execution, signed receipts, marks, and ruling of one
// round in the hedge tree.
type Round struct {
	ID                int
	Depth             int
	Tier              int
	Anchor            AnchorKind
	ParentRoundID     int // -1 for root
	ParentTakeID      int // -1 unless Anchor == AnchorTake
	ParentReceiptID   string
	ParentReceiptRoot string
	ParentBinding     string
	BaseTake          string
	Takes             []Take
	Attempts          []VoiceAttempt
	JudgeCalled       bool
	JudgeBinding      string
	JudgeReqReceipt   link.Receipt
	JudgeRespReceipt  link.Receipt
	JudgeScores       JudgeScores
	JudgeError        string
	Marks             Marks
	RankedTakeIDs     []int
	TopTakeID         int // -1 when no survivors
	Ruling            TriageResult
	Widened           bool
	Won               bool
	BeamPruned        bool
	RoundRoot         string
}

// Level summarizes one depth level of the beam search.
type Level struct {
	Depth    int
	RoundIDs []int
	Nominees int
	Kept     int
}

// Result is the complete verifiable outcome of a Run call.
type Result struct {
	Ruling         string
	Value          string
	Reason         string
	WinningTake    *Take
	WinningRoundID int // -1 when escalated without a take
	Level          int
	Rounds         []Round
	Levels         []Level
	Budget         Budget
	TicketsUsed    int
	RunDigest      string
	TreeRoot       string
}

type exchanger interface {
	Exchange(
		ctx context.Context,
		binding, reqKind string,
		reqTokens []uint16,
		handle func(link.Receipt) (replyKind string, replyTokens []uint16, err error),
	) (link.Receipt, link.Receipt, error)
}

type wireError struct {
	err error
}

func (e *wireError) Error() string { return e.err.Error() }
func (e *wireError) Unwrap() error { return e.err }

type frontierNode struct {
	anchor            AnchorKind
	parentRoundID     int
	parentTakeID      int
	parentReceiptID   string
	parentReceiptRoot string
	parentBinding     string
	baseTake          string
	tier              int
}

type nominee struct {
	roundIdx   int
	takeIdx    int // -1 for widen (AnchorRound)
	tier       int
	score      uint64
	choiceProb float64
	donePct    uint64
	voiceIdx   int
}

func reserveFrontierTickets(ticketsUsed, pendingJudges, voiceCount, maxTickets int) (int, int, error) {
	reserved := ticketsUsed + pendingJudges
	need := voiceCount + 1
	if reserved+need > maxTickets {
		return 0, 0, fmt.Errorf("ticket budget exceeded (%d + %d > %d)", reserved, need, maxTickets)
	}
	return ticketsUsed + voiceCount, pendingJudges + 1, nil
}

type voiceCallPayload struct {
	RunDigest  string `json:"run_digest"`
	RoundID    int    `json:"round_id"`
	Depth      int    `json:"depth"`
	Tier       int    `json:"tier"`
	VoiceIndex int    `json:"voice_index"`
	Question   string `json:"question"`
	BaseTake   string `json:"base_take,omitempty"`
}

// Run executes a bounded level-by-level beam-search hedge over pool.Exchange.
func Run(ctx context.Context, pool *link.PairPool, cfg Config, question string) (Result, error) {
	if pool == nil {
		return Result{}, errors.New("missing pair pool")
	}
	return runWithExchanger(ctx, pool, cfg, question)
}

func runWithExchanger(ctx context.Context, ex exchanger, cfg Config, question string) (Result, error) {
	if ctx == nil {
		return Result{}, errors.New("missing hedge context")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if ex == nil {
		return Result{}, errors.New("missing pair pool")
	}
	if cfg.Judge == nil {
		return Result{}, errors.New("missing judge")
	}
	if cfg.Floor > 100 || cfg.WidenAt > 100 || cfg.Stop > 100 || cfg.Clear > 100 {
		return Result{}, errors.New("policy percentage thresholds must be in 0..100")
	}
	if cfg.RoundTimeout < 0 || cfg.JudgeTimeout < 0 {
		return Result{}, errors.New("timeouts must be non-negative")
	}
	budget, err := ReserveConfigBudget(cfg)
	if err != nil {
		return Result{}, err
	}
	runDigest, err := resolveRunDigest(cfg.Digest)
	if err != nil {
		return Result{}, err
	}

	var rounds []Round
	var levels []Level
	nextTakeID := 0
	ticketsUsed := 0

	rootBinding := hashFields("fari/hedge/v1/root", runDigest, question)
	frontier := []frontierNode{{
		anchor:        AnchorRoot,
		parentRoundID: -1,
		parentTakeID:  -1,
		parentBinding: rootBinding,
		tier:          0,
	}}

	var granted *Result

	for d := 1; d <= cfg.Depth && len(frontier) > 0 && granted == nil; d++ {
		roundStartIdx := len(rounds)
		levelRounds := make([]Round, len(frontier))
		pendingJudges := 0
		for i, node := range frontier {
			if node.tier < 0 || node.tier >= len(cfg.Ladder) {
				return Result{}, fmt.Errorf("internal tier index %d out of range", node.tier)
			}
			roundID := roundStartIdx + i
			voiceCount := len(cfg.Ladder[node.tier].Voices)
			var rerr error
			ticketsUsed, pendingJudges, rerr = reserveFrontierTickets(ticketsUsed, pendingJudges, voiceCount, budget.MaxTickets)
			if rerr != nil {
				return Result{}, rerr
			}
			levelRounds[i] = Round{
				ID:                roundID,
				Depth:             d,
				Tier:              node.tier,
				Anchor:            node.anchor,
				ParentRoundID:     node.parentRoundID,
				ParentTakeID:      node.parentTakeID,
				ParentReceiptID:   node.parentReceiptID,
				ParentReceiptRoot: node.parentReceiptRoot,
				ParentBinding:     node.parentBinding,
				BaseTake:          node.baseTake,
				TopTakeID:         -1,
			}
		}

		// Execute voice fan-outs for all rounds on level d concurrently.
		type fanoutResult struct {
			takes    []Take
			attempts []VoiceAttempt
			err      error
		}
		fanouts := make([]fanoutResult, len(levelRounds))
		var levelWG sync.WaitGroup
		for i := range levelRounds {
			levelWG.Add(1)
			go func(idx int) {
				defer levelWG.Done()
				takes, attempts, ferr := runVoiceFanout(ctx, ex, runDigest, &levelRounds[idx], cfg.Ladder[levelRounds[idx].Tier].Voices, question, cfg.RoundTimeout)
				fanouts[idx] = fanoutResult{takes: takes, attempts: attempts, err: ferr}
			}(i)
		}
		levelWG.Wait()

		for i, f := range fanouts {
			if f.err != nil {
				return Result{}, f.err
			}
			levelRounds[i].Attempts = f.attempts
			levelRounds[i].Takes = f.takes
			for j := range levelRounds[i].Takes {
				tid := nextTakeID
				nextTakeID++
				levelRounds[i].Takes[j].ID = tid
				for k := range levelRounds[i].Attempts {
					if levelRounds[i].Attempts[k].VoiceIndex == levelRounds[i].Takes[j].VoiceIndex {
						levelRounds[i].Attempts[k].TakeID = tid
						break
					}
				}
			}
		}

		// Evaluate judge + Screen + Triage per round (concurrently across level rounds).
		judgeErrs := make([]error, len(levelRounds))
		var judgeWG sync.WaitGroup
		for i := range levelRounds {
			if len(levelRounds[i].Takes) == 0 {
				continue
			}
			if ticketsUsed >= budget.MaxTickets {
				return Result{}, fmt.Errorf("ticket budget exceeded (%d + 1 > %d)", ticketsUsed, budget.MaxTickets)
			}
			ticketsUsed++
			judgeWG.Add(1)
			go func(idx int) {
				defer judgeWG.Done()
				judgeErrs[idx] = runRoundJudge(ctx, ex, runDigest, &levelRounds[idx], cfg, question)
			}(i)
		}
		judgeWG.Wait()

		for i := range levelRounds {
			if judgeErrs[i] != nil {
				return Result{}, judgeErrs[i]
			}
			if len(levelRounds[i].Takes) == 0 {
				if err := evaluateZeroReplyRound(&levelRounds[i], cfg); err != nil {
					return Result{}, err
				}
			}
			// Fail-closed ladder exhaustion check when Triage requests next-tier.
			if levelRounds[i].Ruling.Ruling == "escalate" && levelRounds[i].Ruling.Value == "next-tier" && levelRounds[i].Tier+1 >= len(cfg.Ladder) {
				levelRounds[i].Ruling.Value = "caller"
				levelRounds[i].Ruling.Reason = "ladder exhausted: " + levelRounds[i].Ruling.Reason
			}
		}

		// Level resolution: grants vs nominees.
		var grantIndices []int
		var nominees []nominee
		for i := range levelRounds {
			r := &levelRounds[i]
			switch {
			case r.Ruling.Ruling == "grant":
				grantIndices = append(grantIndices, i)
			case r.Ruling.Ruling == "defer" && r.Ruling.Value == "top" && d < cfg.Depth:
				if top := topTakePtr(r); top != nil {
					nominees = append(nominees, nominee{
						roundIdx:   i,
						takeIdx:    topTakeSliceIndex(r),
						tier:       r.Tier,
						score:      top.SoundPct,
						choiceProb: top.ChoiceProb,
						donePct:    top.DonePct,
						voiceIdx:   top.VoiceIndex,
					})
				}
			case r.Ruling.Ruling == "defer" && r.Ruling.Value == "keep" && d < cfg.Depth:
				limit := min(cfg.Keep, len(r.RankedTakeIDs))
				for _, tid := range r.RankedTakeIDs[:limit] {
					ti := findTakeIndexByID(r, tid)
					tk := &r.Takes[ti]
					nominees = append(nominees, nominee{
						roundIdx:   i,
						takeIdx:    ti,
						tier:       r.Tier,
						score:      tk.SoundPct,
						choiceProb: tk.ChoiceProb,
						donePct:    tk.DonePct,
						voiceIdx:   tk.VoiceIndex,
					})
				}
			case r.Ruling.Ruling == "escalate" && r.Ruling.Value == "next-tier" && d < cfg.Depth:
				var best uint64
				for _, tk := range r.Takes {
					if tk.SoundPct > best {
						best = tk.SoundPct
					}
				}
				nominees = append(nominees, nominee{
					roundIdx: i,
					takeIdx:  -1,
					tier:     r.Tier + 1,
					score:    best,
					voiceIdx: -1,
				})
			}
		}

		lv := Level{
			Depth:    d,
			RoundIDs: make([]int, len(levelRounds)),
			Nominees: len(nominees),
		}
		for i := range levelRounds {
			lv.RoundIDs[i] = levelRounds[i].ID
		}

		if len(grantIndices) > 0 {
			slices.SortFunc(grantIndices, func(a, b int) int {
				ta := topTakePtr(&levelRounds[a])
				tb := topTakePtr(&levelRounds[b])
				if ta.SoundPct != tb.SoundPct {
					if ta.SoundPct > tb.SoundPct {
						return -1
					}
					return 1
				}
				return levelRounds[a].ID - levelRounds[b].ID
			})
			winIdx := grantIndices[0]
			levelRounds[winIdx].Won = true
			frontier = nil
			rounds = append(rounds, levelRounds...)
			levels = append(levels, lv)
			winRound := &rounds[roundStartIdx+winIdx]
			winTake := cloneTake(topTakePtr(winRound))
			granted = &Result{
				Ruling:         "grant",
				Value:          winRound.Ruling.Value,
				Reason:         winRound.Ruling.Reason,
				WinningTake:    winTake,
				WinningRoundID: winRound.ID,
				Level:          d,
			}
			break
		}

		if d < cfg.Depth && len(nominees) > 0 {
			slices.SortFunc(nominees, func(a, b nominee) int {
				if a.score != b.score {
					if a.score > b.score {
						return -1
					}
					return 1
				}
				ra, rb := levelRounds[a.roundIdx].ID, levelRounds[b.roundIdx].ID
				if ra != rb {
					return ra - rb
				}
				if a.choiceProb != b.choiceProb {
					if a.choiceProb > b.choiceProb {
						return -1
					}
					return 1
				}
				if a.donePct != b.donePct {
					if a.donePct > b.donePct {
						return -1
					}
					return 1
				}
				return a.voiceIdx - b.voiceIdx
			})
			keptCount := min(cfg.Keep, len(nominees))
			kept := nominees[:keptCount]
			lv.Kept = keptCount
			keptRound := make([]bool, len(levelRounds))
			nextFrontier := make([]frontierNode, 0, keptCount)
			for _, n := range kept {
				keptRound[n.roundIdx] = true
				pr := &levelRounds[n.roundIdx]
				if n.takeIdx >= 0 {
					tk := &pr.Takes[n.takeIdx]
					parentRecID, parentRecRoot := tk.RespReceipt.ID, tk.RespReceipt.Root
					childBind := hashFields(
						"fari/hedge/v1/child-take",
						pr.ParentBinding,
						fmt.Sprintf("%d", pr.ID),
						pr.JudgeRespReceipt.ID,
						pr.JudgeRespReceipt.Root,
						parentRecID,
						parentRecRoot,
					)
					nextFrontier = append(nextFrontier, frontierNode{
						anchor:            AnchorTake,
						parentRoundID:     pr.ID,
						parentTakeID:      tk.ID,
						parentReceiptID:   parentRecID,
						parentReceiptRoot: parentRecRoot,
						parentBinding:     childBind,
						baseTake:          tk.Answer,
						tier:              n.tier,
					})
				} else {
					pr.Widened = true
					parentRecID, parentRecRoot := pr.JudgeRespReceipt.ID, pr.JudgeRespReceipt.Root
					if parentRecID == "" {
						parentRecID = pr.ParentReceiptID
						parentRecRoot = pr.ParentReceiptRoot
					}
					childBind := hashFields(
						"fari/hedge/v1/child-widen",
						pr.ParentBinding,
						fmt.Sprintf("%d", pr.ID),
						parentRecID,
						parentRecRoot,
					)
					nextFrontier = append(nextFrontier, frontierNode{
						anchor:            AnchorRound,
						parentRoundID:     pr.ID,
						parentTakeID:      -1,
						parentReceiptID:   parentRecID,
						parentReceiptRoot: parentRecRoot,
						parentBinding:     childBind,
						baseTake:          pr.BaseTake,
						tier:              n.tier,
					})
				}
			}
			for i := range levelRounds {
				if !keptRound[i] {
					levelRounds[i].BeamPruned = true
				}
			}
			frontier = nextFrontier
		} else {
			frontier = nil
		}

		rounds = append(rounds, levelRounds...)
		levels = append(levels, lv)
	}

	var out Result
	if granted != nil {
		out = *granted
	} else {
		lastLv := levels[len(levels)-1]
		var deferRoundIndices []int
		for _, rid := range lastLv.RoundIDs {
			r := &rounds[rid]
			if r.Ruling.Ruling == "defer" && topTakePtr(r) != nil {
				deferRoundIndices = append(deferRoundIndices, rid)
			}
		}
		if len(deferRoundIndices) > 0 {
			slices.SortFunc(deferRoundIndices, func(a, b int) int {
				ta := topTakePtr(&rounds[a])
				tb := topTakePtr(&rounds[b])
				if ta.SoundPct != tb.SoundPct {
					if ta.SoundPct > tb.SoundPct {
						return -1
					}
					return 1
				}
				return rounds[a].ID - rounds[b].ID
			})
			bestRound := &rounds[deferRoundIndices[0]]
			out = Result{
				Ruling:         "defer",
				Value:          bestRound.Ruling.Value,
				Reason:         bestRound.Ruling.Reason,
				WinningTake:    cloneTake(topTakePtr(bestRound)),
				WinningRoundID: bestRound.ID,
				Level:          lastLv.Depth,
			}
		} else {
			firstRound := &rounds[lastLv.RoundIDs[0]]
			reason := firstRound.Ruling.Reason
			if reason == "" {
				reason = "escalate to caller"
			}
			out = Result{
				Ruling:         "escalate",
				Value:          "caller",
				Reason:         reason,
				WinningRoundID: -1,
				Level:          lastLv.Depth,
			}
		}
	}

	for i := range rounds {
		rounds[i].RoundRoot = computeRoundRoot(&rounds[i])
	}
	out.Rounds = rounds
	out.Levels = levels
	out.Budget = budget
	out.TicketsUsed = ticketsUsed
	out.RunDigest = runDigest
	out.TreeRoot = computeTreeRoot(runDigest, cfg, out)
	return out, nil
}

func runVoiceFanout(
	runCtx context.Context,
	ex exchanger,
	runDigest string,
	round *Round,
	voices []Voice,
	question string,
	roundTimeout time.Duration,
) ([]Take, []VoiceAttempt, error) {
	var fanoutCtx context.Context
	var fanoutCancel context.CancelFunc
	if roundTimeout > 0 {
		fanoutCtx, fanoutCancel = context.WithTimeout(runCtx, roundTimeout)
	} else {
		fanoutCtx, fanoutCancel = context.WithCancel(runCtx)
	}
	defer fanoutCancel()

	type voiceSlot struct {
		take     Take
		attempt  VoiceAttempt
		replied  bool
		fatalErr error
	}
	slots := make([]voiceSlot, len(voices))
	var wg sync.WaitGroup

	for vIdx, voice := range voices {
		wg.Add(1)
		go func(idx int, v Voice) {
			defer wg.Done()
			payloadBytes, err := json.Marshal(voiceCallPayload{
				RunDigest:  runDigest,
				RoundID:    round.ID,
				Depth:      round.Depth,
				Tier:       round.Tier,
				VoiceIndex: idx,
				Question:   question,
				BaseTake:   round.BaseTake,
			})
			if err != nil {
				slots[idx].fatalErr = err
				return
			}
			reqTokens, err := EncodeFrame(payloadBytes)
			if err != nil {
				slots[idx].fatalErr = &wireError{err}
				return
			}
			binding := hashFields(
				"fari/hedge/v1/voice",
				runDigest,
				fmt.Sprintf("%d", round.ID),
				fmt.Sprintf("%d", round.Depth),
				fmt.Sprintf("%d", round.Tier),
				fmt.Sprintf("%d", idx),
				round.ParentBinding,
			)

			var ansBytes []byte
			var voiceErr error
			var wireErr error

			reqRec, respRec, exErr := ex.Exchange(fanoutCtx, binding, "say", reqTokens, func(rec link.Receipt) (string, []uint16, error) {
				if _, err := VerifyFramePayload(rec.Tokens, payloadBytes); err != nil {
					wireErr = &wireError{fmt.Errorf("voice %d request frame integrity: %w", idx, err)}
					return "", nil, wireErr
				}
				replyText, err := v.Ask(fanoutCtx, VoiceRequest{
					RunDigest:  runDigest,
					RoundID:    round.ID,
					Depth:      round.Depth,
					Tier:       round.Tier,
					VoiceIndex: idx,
					Question:   question,
					BaseTake:   round.BaseTake,
					Receipt:    rec,
				})
				if err != nil {
					voiceErr = err
					return "", nil, err
				}
				ansBytes = []byte(replyText)
				respTokens, err := EncodeFrame(ansBytes)
				if err != nil {
					wireErr = &wireError{err}
					return "", nil, wireErr
				}
				return "echo", respTokens, nil
			})

			if wireErr != nil {
				slots[idx].fatalErr = wireErr
				return
			}
			if runCtx.Err() != nil {
				slots[idx].fatalErr = runCtx.Err()
				return
			}
			if exErr != nil {
				if voiceErr != nil {
					slots[idx].attempt = VoiceAttempt{
						VoiceIndex: idx,
						TimedOut:   errors.Is(voiceErr, context.DeadlineExceeded) && fanoutCtx.Err() != nil,
						Error:      voiceErr.Error(),
						TakeID:     -1,
					}
					return
				}
				if fanoutCtx.Err() != nil {
					slots[idx].attempt = VoiceAttempt{
						VoiceIndex: idx,
						TimedOut:   true,
						Error:      fanoutCtx.Err().Error(),
						TakeID:     -1,
					}
					return
				}
				// Uncatchable wire/signature/transport/pool error.
				slots[idx].fatalErr = fmt.Errorf("voice %d wire exchange: %w", idx, exErr)
				return
			}

			if _, err := VerifyFramePayload(reqRec.Tokens, payloadBytes); err != nil {
				slots[idx].fatalErr = fmt.Errorf("voice %d caller request receipt integrity: %w", idx, err)
				return
			}
			verifiedResp, err := VerifyFramePayload(respRec.Tokens, ansBytes)
			if err != nil {
				slots[idx].fatalErr = fmt.Errorf("voice %d response frame integrity: %w", idx, err)
				return
			}
			sum := sha256.Sum256(verifiedResp)
			slots[idx] = voiceSlot{
				replied: true,
				take: Take{
					RoundID:       round.ID,
					Depth:         round.Depth,
					Tier:          round.Tier,
					VoiceIndex:    idx,
					Answer:        string(verifiedResp),
					PayloadDigest: hex.EncodeToString(sum[:]),
					ReqReceipt:    reqRec,
					RespReceipt:   respRec,
				},
				attempt: VoiceAttempt{
					VoiceIndex: idx,
					Replied:    true,
				},
			}
		}(vIdx, voice)
	}
	wg.Wait()

	attempts := make([]VoiceAttempt, len(voices))
	var takes []Take
	for i, slot := range slots {
		if slot.fatalErr != nil {
			return nil, nil, slot.fatalErr
		}
		attempts[i] = slot.attempt
		if slot.replied {
			takes = append(takes, slot.take)
		}
	}
	return takes, attempts, nil
}

func runRoundJudge(
	runCtx context.Context,
	ex exchanger,
	runDigest string,
	round *Round,
	cfg Config,
	question string,
) error {
	judgeCtx := runCtx
	var judgeCancel context.CancelFunc
	if cfg.JudgeTimeout > 0 {
		judgeCtx, judgeCancel = context.WithTimeout(runCtx, cfg.JudgeTimeout)
		defer judgeCancel()
	}

	jTakes := make([]JudgeTake, len(round.Takes))
	bindParts := make([]string, 0, 6+len(round.Takes)*4)
	bindParts = append(bindParts,
		"fari/hedge/v1/judge",
		runDigest,
		fmt.Sprintf("%d", round.ID),
		fmt.Sprintf("%d", round.Depth),
		fmt.Sprintf("%d", round.Tier),
		round.ParentBinding,
	)
	for i, tk := range round.Takes {
		jTakes[i] = JudgeTake{
			VoiceIndex:      tk.VoiceIndex,
			Answer:          tk.Answer,
			ReqReceiptID:    tk.ReqReceipt.ID,
			RespReceiptID:   tk.RespReceipt.ID,
			RespReceiptRoot: tk.RespReceipt.Root,
		}
		bindParts = append(bindParts,
			fmt.Sprintf("%d", tk.VoiceIndex),
			tk.ReqReceipt.ID,
			tk.RespReceipt.ID,
			tk.RespReceipt.Root,
		)
	}

	judgeBinding := hashFields(bindParts...)
	round.JudgeCalled = true
	round.JudgeBinding = judgeBinding

	jReq := JudgeRequest{
		RunDigest: runDigest,
		RoundID:   round.ID,
		Depth:     round.Depth,
		Tier:      round.Tier,
		Question:  question,
		BaseTake:  round.BaseTake,
		Takes:     jTakes,
	}
	reqBytes, err := json.Marshal(jReq)
	if err != nil {
		return err
	}
	reqTokens, err := EncodeFrame(reqBytes)
	if err != nil {
		return &wireError{err}
	}

	var judgeErr error
	var wireErr error
	var respBytes []byte

	reqRec, respRec, exErr := ex.Exchange(judgeCtx, judgeBinding, "say", reqTokens, func(rec link.Receipt) (string, []uint16, error) {
		if _, err := VerifyFramePayload(rec.Tokens, reqBytes); err != nil {
			wireErr = &wireError{fmt.Errorf("judge request frame integrity: %w", err)}
			return "", nil, wireErr
		}
		reqForHandler := jReq
		reqForHandler.Receipt = rec
		scores, err := cfg.Judge.Judge(judgeCtx, reqForHandler)
		if err != nil {
			judgeErr = err
			return "", nil, err
		}
		if _, err := MarksFromScores(scores, cfg.Floor, len(round.Takes)); err != nil {
			judgeErr = err
			return "", nil, err
		}
		encoded, err := json.Marshal(scores)
		if err != nil {
			judgeErr = err
			return "", nil, err
		}
		respBytes = encoded
		respTokens, err := EncodeFrame(respBytes)
		if err != nil {
			wireErr = &wireError{err}
			return "", nil, wireErr
		}
		return "echo", respTokens, nil
	})

	if wireErr != nil {
		return wireErr
	}
	if runCtx.Err() != nil {
		return runCtx.Err()
	}
	if exErr != nil {
		if judgeErr != nil || judgeCtx.Err() != nil {
			reason := ""
			if judgeErr != nil {
				reason = judgeErr.Error()
			} else {
				reason = judgeCtx.Err().Error()
			}
			round.JudgeError = reason
			round.Ruling = TriageResult{
				Ruling: "escalate",
				Value:  "caller",
				Reason: reason,
			}
			return nil
		}
		return fmt.Errorf("judge wire exchange: %w", exErr)
	}

	if _, err := VerifyFramePayload(reqRec.Tokens, reqBytes); err != nil {
		return fmt.Errorf("judge caller request receipt integrity: %w", err)
	}
	verifiedResp, err := VerifyFramePayload(respRec.Tokens, respBytes)
	if err != nil {
		return fmt.Errorf("judge response frame integrity: %w", err)
	}
	var scores JudgeScores
	if err := json.Unmarshal(verifiedResp, &scores); err != nil {
		return fmt.Errorf("decode verified judge scores: %w", err)
	}

	mr, err := MarksFromScores(scores, cfg.Floor, len(round.Takes))
	if err != nil {
		round.JudgeError = err.Error()
		round.Ruling = TriageResult{
			Ruling: "escalate",
			Value:  "caller",
			Reason: err.Error(),
		}
		return nil
	}

	round.JudgeReqReceipt = reqRec
	round.JudgeRespReceipt = respRec
	round.JudgeScores = scores
	round.Marks = mr.Marks
	for i, ts := range mr.Takes {
		round.Takes[i].SoundPct = ts.SoundPct
		round.Takes[i].DonePct = ts.DonePct
		round.Takes[i].ChoiceProb = ts.ChoiceProb
		round.Takes[i].Screen = ts.Result
		round.Takes[i].Denied = ts.Denied
	}
	round.RankedTakeIDs = make([]int, len(mr.Ranked))
	for i, ti := range mr.Ranked {
		round.RankedTakeIDs[i] = round.Takes[ti].ID
	}
	if mr.TopIndex >= 0 {
		round.TopTakeID = round.Takes[mr.TopIndex].ID
	}

	triageIn := TriageInput{
		Survivors: uint64(mr.Marks.Survivors),
		Nobody:    mr.Marks.Nobody,
		Done:      mr.Marks.Done,
		Lead:      mr.Marks.Lead,
		DepthLeft: uint64(cfg.Depth - round.Depth),
		WidenAt:   cfg.WidenAt,
		Stop:      cfg.Stop,
		Clear:     cfg.Clear,
	}
	ruling, err := Triage(triageIn)
	if err != nil {
		return err
	}
	round.Ruling = ruling
	return nil
}

func evaluateZeroReplyRound(round *Round, cfg Config) error {
	round.Marks = Marks{Survivors: 0, Nobody: 100, Done: 0, Lead: 0}
	ruling, err := Triage(TriageInput{
		Survivors: 0,
		Nobody:    100,
		Done:      0,
		Lead:      0,
		DepthLeft: uint64(cfg.Depth - round.Depth),
		WidenAt:   cfg.WidenAt,
		Stop:      cfg.Stop,
		Clear:     cfg.Clear,
	})
	if err != nil {
		return err
	}
	round.Ruling = ruling
	return nil
}

func resolveRunDigest(explicit string) (string, error) {
	if explicit == "" {
		var buf [32]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		return hex.EncodeToString(buf[:]), nil
	}
	if len(explicit) != 64 || explicit != strings.ToLower(explicit) {
		return "", errors.New("Digest must be a 64-char lowercase hex SHA-256 string")
	}
	if _, err := hex.DecodeString(explicit); err != nil {
		return "", errors.New("Digest must be valid hex")
	}
	return explicit, nil
}

func hashFields(fields ...string) string {
	h := sha256.New()
	var lenBuf [8]byte
	for _, f := range fields {
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(f)))
		h.Write(lenBuf[:])
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func topTakeSliceIndex(r *Round) int {
	if r == nil || r.TopTakeID < 0 {
		return -1
	}
	return findTakeIndexByID(r, r.TopTakeID)
}

func findTakeIndexByID(r *Round, id int) int {
	for i := range r.Takes {
		if r.Takes[i].ID == id {
			return i
		}
	}
	return -1
}

func topTakePtr(r *Round) *Take {
	idx := topTakeSliceIndex(r)
	if idx < 0 {
		return nil
	}
	return &r.Takes[idx]
}

func cloneTake(t *Take) *Take {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

func computeRoundRoot(r *Round) string {
	parts := []string{
		"fari/hedge/v1/round-root",
		fmt.Sprintf("%d", r.ID),
		fmt.Sprintf("%d", r.Depth),
		fmt.Sprintf("%d", r.Tier),
		string(r.Anchor),
		fmt.Sprintf("%d", r.ParentRoundID),
		fmt.Sprintf("%d", r.ParentTakeID),
		r.ParentReceiptID,
		r.ParentReceiptRoot,
		r.ParentBinding,
	}
	takeByVoice := make(map[int]Take, len(r.Takes))
	for _, tk := range r.Takes {
		takeByVoice[tk.VoiceIndex] = tk
	}
	for _, att := range r.Attempts {
		if tk, ok := takeByVoice[att.VoiceIndex]; ok {
			parts = append(parts,
				"take",
				fmt.Sprintf("%d", tk.ID),
				fmt.Sprintf("%d", tk.VoiceIndex),
				tk.ReqReceipt.ID,
				tk.ReqReceipt.Root,
				tk.RespReceipt.ID,
				tk.RespReceipt.Root,
				tk.PayloadDigest,
				fmt.Sprintf("%d", tk.SoundPct),
				fmt.Sprintf("%d", tk.DonePct),
				tk.Screen.Ruling,
				tk.Screen.Reason,
			)
		} else {
			parts = append(parts,
				"omitted",
				fmt.Sprintf("%d", att.VoiceIndex),
				fmt.Sprintf("%t", att.TimedOut),
				att.Error,
			)
		}
	}
	parts = append(parts,
		fmt.Sprintf("%t", r.JudgeCalled),
		r.JudgeBinding,
		r.JudgeReqReceipt.ID,
		r.JudgeReqReceipt.Root,
		r.JudgeRespReceipt.ID,
		r.JudgeRespReceipt.Root,
		r.JudgeError,
		fmt.Sprintf("%d,%d,%d,%d", r.Marks.Survivors, r.Marks.Nobody, r.Marks.Done, r.Marks.Lead),
		fmt.Sprintf("%d", r.TopTakeID),
		r.Ruling.Ruling,
		r.Ruling.Value,
		r.Ruling.Reason,
		fmt.Sprintf("%t,%t,%t", r.Widened, r.Won, r.BeamPruned),
	)
	return hashFields(parts...)
}

func computeTreeRoot(runDigest string, cfg Config, res Result) string {
	parts := []string{
		"fari/hedge/v1/tree-root",
		runDigest,
		fmt.Sprintf("%d,%d,%d,%d,%d,%d,%d",
			cfg.Keep, cfg.Depth, cfg.Floor, cfg.WidenAt, cfg.Stop, cfg.Clear, len(cfg.Ladder)),
		res.Ruling,
		res.Value,
		res.Reason,
		fmt.Sprintf("%d,%d,%d", res.WinningRoundID, res.Level, res.TicketsUsed),
	}
	if res.WinningTake != nil {
		parts = append(parts, fmt.Sprintf("%d", res.WinningTake.ID), res.WinningTake.RespReceipt.ID)
	}
	for _, r := range res.Rounds {
		parts = append(parts, r.RoundRoot)
	}
	return hashFields(parts...)
}
