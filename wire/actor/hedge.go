package actor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/limits"
)

const (
	// HedgeMaxInlineBytes is the maximum payload carried directly inside one
	// fari/stream/v1 frame alongside the 1-byte framing tag:
	// (1 + 2047) bytes * 2 nibbles/byte = 4096 = limits.V1.FrameSymbols.
	HedgeMaxInlineBytes = 2047

	// HedgeFrameInline identifies a frame carrying raw inline payload bytes.
	HedgeFrameInline byte = 0x00
	// HedgeFrameDigest identifies a frame carrying a 32-byte SHA-256 digest
	// commitment for payloads larger than HedgeMaxInlineBytes.
	HedgeFrameDigest byte = 0x01
)

// HedgeTake describes one verified replied take sent to a hedge judge or kept
// as a ranked surviving candidate.
type HedgeTake struct {
	Index           int      `json:"index"`
	To              string   `json:"to,omitempty"`
	Tokens          []uint16 `json:"tokens,omitempty"`
	Text            string   `json:"text,omitempty"`
	ReqReceiptID    string   `json:"req_receipt_id,omitempty"`
	RespReceiptID   string   `json:"resp_receipt_id,omitempty"`
	RespReceiptRoot string   `json:"resp_receipt_root,omitempty"`
	Sound           uint64   `json:"sound,omitempty"`
	Done            uint64   `json:"done,omitempty"`
	Denied          bool     `json:"denied,omitempty"`
}

func cloneHedgeTake(t HedgeTake) HedgeTake {
	t.Tokens = slices.Clone(t.Tokens)
	return t
}

// HedgeJudgeInput is the JSON payload encoded into a judge <say> request frame.
type HedgeJudgeInput struct {
	Floor uint64      `json:"floor"`
	Takes []HedgeTake `json:"takes"`
}

// HedgeJudgeReply is the JSON payload returned in a judge reply frame.
// Sound holds per-take whole percentages (0..100) aligned with Takes.
// Done optionally holds per-take completion percentages (0..100); when empty,
// Done defaults to 0. Nobody and Lead hold whole-percent round metrics (0..100).
// Any judge-supplied survivor count is ignored; EvalHedgeMarks filters
// sound < floor deterministically in the runtime.
type HedgeJudgeReply struct {
	Sound  []uint64 `json:"sound"`
	Done   []uint64 `json:"done,omitempty"`
	Nobody uint64   `json:"nobody"`
	Lead   uint64   `json:"lead"`
}

// HedgeMarks holds validated, runtime-filtered and ranked marks for one round.
type HedgeMarks struct {
	survivors []HedgeTake
	nobody    uint64
	done      uint64
	lead      uint64
	bestSound uint64
}

// ZeroHedgeMarks returns the marks for a 0-reply round without calling a judge.
func ZeroHedgeMarks() HedgeMarks {
	return HedgeMarks{nobody: 100}
}

// Survivors returns the count of verified takes with sound >= floor.
func (m HedgeMarks) Survivors() uint64 { return uint64(len(m.survivors)) }

// Nobody returns the whole-percent none-of-the-above score (100 if no survivors).
func (m HedgeMarks) Nobody() uint64 { return m.nobody }

// Done returns the top survivor's whole-percent completion score (0 if none).
func (m HedgeMarks) Done() uint64 { return m.done }

// Lead returns the whole-percent lead margin (0 if no survivors).
func (m HedgeMarks) Lead() uint64 { return m.lead }

// Top returns a clone of the highest-ranked surviving take, if any.
func (m HedgeMarks) Top() (HedgeTake, bool) {
	if len(m.survivors) == 0 {
		return HedgeTake{}, false
	}
	return cloneHedgeTake(m.survivors[0]), true
}

// Leaders returns clones of up to keep highest-ranked surviving takes.
func (m HedgeMarks) Leaders(keep int) []HedgeTake {
	if keep <= 0 || len(m.survivors) == 0 {
		return nil
	}
	n := min(keep, len(m.survivors))
	out := make([]HedgeTake, n)
	for i := range n {
		out[i] = cloneHedgeTake(m.survivors[i])
	}
	return out
}

// TopSound returns the top survivor's sound percentage, or 0 if no survivors.
func (m HedgeMarks) TopSound() uint64 {
	if len(m.survivors) == 0 {
		return 0
	}
	return m.survivors[0].Sound
}

// BestSound returns the maximum sound percentage across all replied takes
// (including takes filtered below floor).
func (m HedgeMarks) BestSound() uint64 { return m.bestSound }

// EncodeHedgeFrame encodes payload into the 16-symbol (0..15) nibble alphabet:
// HedgeFrameInline (0x00) + raw bytes when len(payload) <= 2047, or
// HedgeFrameDigest (0x01) + 32-byte SHA-256 digest when len(payload) > 2047.
func EncodeHedgeFrame(payload []byte) []uint16 {
	var raw []byte
	if len(payload) <= HedgeMaxInlineBytes {
		raw = make([]byte, 1+len(payload))
		raw[0] = HedgeFrameInline
		copy(raw[1:], payload)
	} else {
		sum := sha256.Sum256(payload)
		raw = make([]byte, 1+sha256.Size)
		raw[0] = HedgeFrameDigest
		copy(raw[1:], sum[:])
	}
	out := make([]uint16, 2*len(raw))
	for i, b := range raw {
		out[2*i] = uint16(b >> 4)
		out[2*i+1] = uint16(b & 0x0f)
	}
	return out
}

// DecodeHedgeFrame validates a nibble-encoded hedge frame and returns either
// inline bytes (HedgeFrameInline) or the 32-byte SHA-256 digest (HedgeFrameDigest).
func DecodeHedgeFrame(tokens []uint16) (tag byte, inline []byte, digest [sha256.Size]byte, err error) {
	if len(tokens) < 2 || len(tokens)%2 != 0 || len(tokens) > limits.V1.FrameSymbols {
		return 0, nil, digest, fmt.Errorf("invalid hedge frame length %d", len(tokens))
	}
	raw := make([]byte, len(tokens)/2)
	for i := range raw {
		hi, lo := tokens[2*i], tokens[2*i+1]
		if hi > 15 || lo > 15 {
			return 0, nil, digest, fmt.Errorf("hedge frame symbol out of 0..15 range at %d", 2*i)
		}
		raw[i] = byte(hi<<4 | lo)
	}
	switch raw[0] {
	case HedgeFrameInline:
		return HedgeFrameInline, slices.Clone(raw[1:]), digest, nil
	case HedgeFrameDigest:
		if len(raw) != 1+sha256.Size {
			return 0, nil, digest, fmt.Errorf("invalid hedge digest frame length %d", len(raw))
		}
		copy(digest[:], raw[1:])
		return HedgeFrameDigest, nil, digest, nil
	default:
		return 0, nil, digest, fmt.Errorf("unsupported hedge frame tag 0x%02x", raw[0])
	}
}

// VerifyHedgePayload verifies tokens against expected bytes for both inline
// and out-of-band SHA-256 digest frames.
func VerifyHedgePayload(tokens []uint16, expected []byte) ([]byte, error) {
	tag, inline, digest, err := DecodeHedgeFrame(tokens)
	if err != nil {
		return nil, err
	}
	switch tag {
	case HedgeFrameInline:
		if !bytes.Equal(inline, expected) {
			return nil, errors.New("hedge inline frame payload mismatch")
		}
		return inline, nil
	case HedgeFrameDigest:
		if len(expected) <= HedgeMaxInlineBytes {
			return nil, fmt.Errorf("hedge digest frame requires payload > %d bytes, got %d", HedgeMaxInlineBytes, len(expected))
		}
		if sha256.Sum256(expected) != digest {
			return nil, errors.New("hedge digest frame payload mismatch")
		}
		return slices.Clone(expected), nil
	default:
		return nil, fmt.Errorf("unsupported hedge frame tag 0x%02x", tag)
	}
}

// BuildHedgeJudgeInput builds a compact HedgeJudgeInput from verified takes.
// Printable ASCII replies are stored in Text; arbitrary symbol slices are stored
// in Tokens.
func BuildHedgeJudgeInput(takes []Result, floor uint64) HedgeJudgeInput {
	out := make([]HedgeTake, len(takes))
	for i, r := range takes {
		tk := HedgeTake{
			Index:         parseHedgeMemberIndex(r.To, i),
			To:            r.To,
			RespReceiptID: r.Response.ID,
		}
		if text, ok := decodePrintableASCII(r.Response.Tokens); ok {
			tk.Text = text
		} else {
			tk.Tokens = slices.Clone(r.Response.Tokens)
		}
		out[i] = tk
	}
	return HedgeJudgeInput{Floor: floor, Takes: out}
}

// EncodeHedgeJudgeRequest marshals input as JSON and encodes it via EncodeHedgeFrame.
func EncodeHedgeJudgeRequest(input HedgeJudgeInput) ([]uint16, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return EncodeHedgeFrame(raw), nil
}

// DecodeHedgeJudgeRequest decodes an inline nibble-encoded HedgeJudgeInput.
// Digest commitment frames (0x01) are rejected because their payload is out of band.
func DecodeHedgeJudgeRequest(tokens []uint16) (HedgeJudgeInput, error) {
	tag, inline, _, err := DecodeHedgeFrame(tokens)
	if err != nil {
		return HedgeJudgeInput{}, err
	}
	if tag != HedgeFrameInline {
		return HedgeJudgeInput{}, errors.New("expected inline hedge judge request, got digest frame")
	}
	var input HedgeJudgeInput
	if err := json.Unmarshal(inline, &input); err != nil {
		return HedgeJudgeInput{}, fmt.Errorf("decode hedge judge request: %w", err)
	}
	return input, nil
}

// EncodeHedgeMarks marshals reply as JSON and encodes it via EncodeHedgeFrame.
func EncodeHedgeMarks(reply HedgeJudgeReply) ([]uint16, error) {
	raw, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	return EncodeHedgeFrame(raw), nil
}

// DecodeHedgeMarks decodes and validates an inline nibble-encoded HedgeJudgeReply,
// rejecting digest frames and any percentage outside 0..100.
func DecodeHedgeMarks(tokens []uint16) (HedgeJudgeReply, error) {
	tag, inline, _, err := DecodeHedgeFrame(tokens)
	if err != nil {
		return HedgeJudgeReply{}, err
	}
	if tag != HedgeFrameInline {
		return HedgeJudgeReply{}, errors.New("expected inline hedge judge reply, got digest frame")
	}
	var reply HedgeJudgeReply
	if err := json.Unmarshal(inline, &reply); err != nil {
		return HedgeJudgeReply{}, fmt.Errorf("decode hedge judge reply: %w", err)
	}
	if err := validateHedgeJudgeReply(reply); err != nil {
		return HedgeJudgeReply{}, err
	}
	return reply, nil
}

func validateHedgeJudgeReply(reply HedgeJudgeReply) error {
	if reply.Nobody > 100 {
		return fmt.Errorf("judge nobody %d out of 0..100 range", reply.Nobody)
	}
	if reply.Lead > 100 {
		return fmt.Errorf("judge lead %d out of 0..100 range", reply.Lead)
	}
	for i, s := range reply.Sound {
		if s > 100 {
			return fmt.Errorf("judge sound[%d]=%d out of 0..100 range", i, s)
		}
	}
	if len(reply.Done) != 0 && len(reply.Done) != len(reply.Sound) {
		return fmt.Errorf("judge done length %d does not match sound length %d", len(reply.Done), len(reply.Sound))
	}
	for i, d := range reply.Done {
		if d > 100 {
			return fmt.Errorf("judge done[%d]=%d out of 0..100 range", i, d)
		}
	}
	return nil
}

// EvalHedgeMarks validates floor and judge reply percents fail-closed (0..100),
// filters out takes with sound < floor in the runtime (ignoring any judge-supplied
// survivor count), and ranks survivors by highest sound, tie-breaking by lowest
// member index.
func EvalHedgeMarks(takes []Result, floor uint64, reply []uint16) (HedgeMarks, error) {
	if len(takes) == 0 {
		return HedgeMarks{}, errors.New("expected at least 1 take to evaluate hedge marks")
	}
	if floor > 100 {
		return HedgeMarks{}, fmt.Errorf("hedge floor %d out of 0..100 range", floor)
	}
	jr, err := DecodeHedgeMarks(reply)
	if err != nil {
		return HedgeMarks{}, err
	}
	if len(jr.Sound) != len(takes) {
		return HedgeMarks{}, fmt.Errorf("judge sound length %d does not match %d takes", len(jr.Sound), len(takes))
	}

	type rankedEntry struct {
		take HedgeTake
		pos  int
	}
	entries := make([]rankedEntry, 0, len(takes))
	var bestSound uint64
	for i, r := range takes {
		sound := jr.Sound[i]
		if sound > bestSound {
			bestSound = sound
		}
		var done uint64
		if len(jr.Done) > 0 {
			done = jr.Done[i]
		}
		if sound < floor {
			continue
		}
		text, _ := decodePrintableASCII(r.Response.Tokens)
		entries = append(entries, rankedEntry{
			pos: i,
			take: HedgeTake{
				Index:           parseHedgeMemberIndex(r.To, i),
				To:              r.To,
				Tokens:          slices.Clone(r.Response.Tokens),
				Text:            text,
				ReqReceiptID:    r.Request.ID,
				RespReceiptID:   r.Response.ID,
				RespReceiptRoot: r.Response.Root,
				Sound:           sound,
				Done:            done,
			},
		})
	}
	if len(entries) == 0 {
		return HedgeMarks{nobody: 100, bestSound: bestSound}, nil
	}
	slices.SortFunc(entries, func(a, b rankedEntry) int {
		if a.take.Sound != b.take.Sound {
			if a.take.Sound > b.take.Sound {
				return -1
			}
			return 1
		}
		if a.take.Index != b.take.Index {
			return a.take.Index - b.take.Index
		}
		return a.pos - b.pos
	})
	survivors := make([]HedgeTake, len(entries))
	for i, e := range entries {
		survivors[i] = e.take
	}
	return HedgeMarks{
		survivors: survivors,
		nobody:    jr.Nobody,
		done:      survivors[0].Done,
		lead:      jr.Lead,
		bestSound: bestSound,
	}, nil
}

// HedgeParentDigest computes a lowercase SHA-256 hex digest over null-separated fields.
func HedgeParentDigest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// HedgeJudgeParentDigest binds a judge request to the round's parent digest,
// round ID, and every verified take's request/response receipt IDs and roots.
func HedgeJudgeParentDigest(parent string, roundID int, takes []Result) string {
	parts := make([]string, 0, 3+len(takes)*3)
	parts = append(parts, "fari/hedge/v1/judge", parent, strconv.Itoa(roundID))
	for _, r := range takes {
		parts = append(parts, r.Request.ID, r.Response.ID, r.Response.Root)
	}
	return HedgeParentDigest(parts...)
}

// HedgeNode is one frontier item scheduled on the next beam level.
type HedgeNode struct {
	Tier    int
	Payload []uint16
	Parent  string
}

// HedgeOutcome records one evaluated round on a beam level.
type HedgeOutcome struct {
	Ruling           string
	Marks            HedgeMarks
	RoundID          int
	Tier             int
	JudgeReceiptID   string
	JudgeReceiptRoot string
	Parent           string
	Payload          []uint16
	Reason           string
}

// ResolveHedgeLevel resolves one completed beam level:
//   - If any round ruled "grant_top" with a survivor, the highest-sound grant
//     wins (tie-break lowest RoundID).
//   - Otherwise nominations from "defer_top", "defer_leaders", and "escalate"
//     (when tier+1 < ladderLen) are ranked by descending score (tie-break lowest
//     RoundID, then lowest member index) and capped to keep when depth < maxDepth.
//   - When no next frontier exists (depth spent or all rounds unresolvable),
//     the highest-sound "defer_top"/"defer_leaders" top survivor on this level
//     is returned as fallback; otherwise reason explains why recourse runs.
func ResolveHedgeLevel(outcomes []HedgeOutcome, keep, depth, maxDepth, ladderLen int) (win *HedgeTake, next []HedgeNode, fallback *HedgeTake, reason string) {
	var grants []int
	var defers []int
	type nominee struct {
		outcomeIdx int
		take       HedgeTake
		hasTake    bool
		tier       int
		score      uint64
		voiceIdx   int
	}
	var nominees []nominee
	setReason := func(r string) {
		if reason == "" && r != "" {
			reason = r
		}
	}

	for i, o := range outcomes {
		setReason(o.Reason)
		switch o.Ruling {
		case "grant_top":
			if o.Marks.Survivors() == 0 {
				setReason("no surviving takes")
				continue
			}
			grants = append(grants, i)
		case "defer_top":
			top, ok := o.Marks.Top()
			if !ok {
				setReason("no surviving takes")
				continue
			}
			defers = append(defers, i)
			if depth < maxDepth {
				if len(top.Tokens) == 0 {
					setReason("empty deferred take payload")
					continue
				}
				nominees = append(nominees, nominee{
					outcomeIdx: i,
					take:       top,
					hasTake:    true,
					tier:       o.Tier,
					score:      top.Sound,
					voiceIdx:   top.Index,
				})
			}
		case "defer_leaders":
			leaders := o.Marks.Leaders(keep)
			if len(leaders) == 0 {
				setReason("no surviving takes")
				continue
			}
			defers = append(defers, i)
			if depth < maxDepth {
				for _, tk := range leaders {
					if len(tk.Tokens) == 0 {
						setReason("empty deferred take payload")
						continue
					}
					nominees = append(nominees, nominee{
						outcomeIdx: i,
						take:       tk,
						hasTake:    true,
						tier:       o.Tier,
						score:      tk.Sound,
						voiceIdx:   tk.Index,
					})
				}
			}
		case "escalate":
			if o.Tier+1 >= ladderLen {
				setReason("ladder exhausted")
				continue
			}
			if depth < maxDepth {
				nominees = append(nominees, nominee{
					outcomeIdx: i,
					tier:       o.Tier + 1,
					score:      o.Marks.BestSound(),
					voiceIdx:   -1,
				})
			} else {
				setReason("hedge depth exhausted")
			}
		case "deny":
			setReason("all takes denied")
		case "escalate_caller":
			setReason("escalate to caller")
		}
	}

	if len(grants) > 0 {
		slices.SortFunc(grants, func(a, b int) int {
			sa, sb := outcomes[a].Marks.TopSound(), outcomes[b].Marks.TopSound()
			if sa != sb {
				if sa > sb {
					return -1
				}
				return 1
			}
			return outcomes[a].RoundID - outcomes[b].RoundID
		})
		top, _ := outcomes[grants[0]].Marks.Top()
		return &top, nil, nil, ""
	}

	if depth < maxDepth && len(nominees) > 0 {
		slices.SortFunc(nominees, func(a, b nominee) int {
			if a.score != b.score {
				if a.score > b.score {
					return -1
				}
				return 1
			}
			ra, rb := outcomes[a.outcomeIdx].RoundID, outcomes[b.outcomeIdx].RoundID
			if ra != rb {
				return ra - rb
			}
			return a.voiceIdx - b.voiceIdx
		})
		limit := min(keep, len(nominees))
		next = make([]HedgeNode, 0, limit)
		for _, n := range nominees[:limit] {
			o := outcomes[n.outcomeIdx]
			if n.hasTake {
				parent := HedgeParentDigest(
					"fari/hedge/v1/child-take",
					o.Parent,
					strconv.Itoa(o.RoundID),
					o.JudgeReceiptID,
					o.JudgeReceiptRoot,
					n.take.RespReceiptID,
					n.take.RespReceiptRoot,
				)
				next = append(next, HedgeNode{
					Tier:    n.tier,
					Payload: slices.Clone(n.take.Tokens),
					Parent:  parent,
				})
			} else {
				parent := HedgeParentDigest(
					"fari/hedge/v1/child-widen",
					o.Parent,
					strconv.Itoa(o.RoundID),
					o.JudgeReceiptID,
					o.JudgeReceiptRoot,
				)
				next = append(next, HedgeNode{
					Tier:    n.tier,
					Payload: slices.Clone(o.Payload),
					Parent:  parent,
				})
			}
		}
		return nil, next, nil, ""
	}

	if len(defers) > 0 {
		slices.SortFunc(defers, func(a, b int) int {
			sa, sb := outcomes[a].Marks.TopSound(), outcomes[b].Marks.TopSound()
			if sa != sb {
				if sa > sb {
					return -1
				}
				return 1
			}
			return outcomes[a].RoundID - outcomes[b].RoundID
		})
		top, _ := outcomes[defers[0]].Marks.Top()
		return nil, nil, &top, ""
	}

	if reason == "" {
		reason = "hedge exhausted"
	}
	return nil, nil, nil, reason
}

func parseHedgeMemberIndex(to string, fallback int) int {
	_, rest, ok := strings.Cut(to, "[")
	if !ok || !strings.HasSuffix(rest, "]") {
		return fallback
	}
	n, err := strconv.Atoi(rest[:len(rest)-1])
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func decodePrintableASCII(tokens []uint16) (string, bool) {
	if len(tokens)%2 != 0 {
		return "", false
	}
	buf := make([]byte, len(tokens)/2)
	for i := range buf {
		hi, lo := tokens[2*i], tokens[2*i+1]
		if hi > 15 || lo > 15 {
			return "", false
		}
		ch := byte(hi<<4 | lo)
		if ch < 32 || ch > 126 {
			return "", false
		}
		buf[i] = ch
	}
	return string(buf), true
}
