package codegen

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/codegen/internal/codegenw5"
)

func w5IsASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func w5ValidUTF8Cap(s string, maxBytes int) bool {
	return len(s) <= maxBytes && utf8.ValidString(s)
}

// AttentionKind is a 1-based closed choice for whole-field attention kind
// assignment (docs/fari4/08-programs.md). Zero value is invalid.
type AttentionKind uint8

const (
	AttentionQuestionAnswered  AttentionKind = 1
	AttentionPendingPermission AttentionKind = 2
	AttentionOther             AttentionKind = 3
)

// IsValid reports whether k is a valid non-zero AttentionKind.
func (k AttentionKind) IsValid() bool {
	return k >= AttentionQuestionAnswered && k <= AttentionOther
}

// ParseAttentionKind assigns the closed AttentionKind from the **whole** kind
// field (never from a body fragment).
func ParseAttentionKind(whole string) AttentionKind {
	if len(whole) <= 4096 && w5IsASCII(whole) {
		k, err := codegenw5.TryParseAttentionKind(whole)
		if err == nil {
			return AttentionKind(k)
		}
	}
	switch strings.TrimSpace(strings.ToLower(whole)) {
	case "question_answered", "questionanswered":
		return AttentionQuestionAnswered
	case "pending_permission", "pendingpermission":
		return AttentionPendingPermission
	default:
		return AttentionOther
	}
}

// AttentionWindowConfig configures overlapping-window phrase scanning for
// AttentionOther bodies (docs/fari4/08-programs.md).
type AttentionWindowConfig struct {
	WindowBytes    int
	OverlapBytes   int
	StrideBytes    int
	MaxPhraseBytes int
	Phrases        []string
}

// Validate checks window >= P, overlap >= P-1 (when P > 0), overlap >= 0,
// 0 < stride <= window - overlap, and that every phrase (both raw and
// lowercased) fits within MaxPhraseBytes.
func (c AttentionWindowConfig) Validate() error {
	dimErr, err := codegenw5.TryValidateAttentionWindowDims(
		int64(c.WindowBytes),
		int64(c.OverlapBytes),
		int64(c.StrideBytes),
		int64(c.MaxPhraseBytes),
	)
	if err != nil {
		return err
	}
	if err := attentionDimError(dimErr, c); err != nil {
		return err
	}
	for i, p := range c.Phrases {
		if len(p) > c.MaxPhraseBytes {
			return fmt.Errorf("invalid attention window config: phrase[%d] length %d exceeds max_phrase_bytes %d", i, len(p), c.MaxPhraseBytes)
		}
		if lp := strings.ToLower(p); len(lp) > c.MaxPhraseBytes {
			return fmt.Errorf("invalid attention window config: lowercased phrase[%d] length %d exceeds max_phrase_bytes %d", i, len(lp), c.MaxPhraseBytes)
		}
	}
	return nil
}

func attentionDimError(dimErr uint8, c AttentionWindowConfig) error {
	switch dimErr {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("invalid attention window config: stride %d must be > 0", c.StrideBytes)
	case 2:
		return fmt.Errorf("invalid attention window config: max phrase bytes %d must be >= 0", c.MaxPhraseBytes)
	case 3:
		return fmt.Errorf("invalid attention window config: window %d must be >= max phrase bytes %d and > 0", c.WindowBytes, c.MaxPhraseBytes)
	case 4:
		return fmt.Errorf("invalid attention window config: overlap %d must be >= 0", c.OverlapBytes)
	case 5:
		return fmt.Errorf("invalid attention window config: overlap %d must be >= max_phrase_bytes-1 (%d)", c.OverlapBytes, c.MaxPhraseBytes-1)
	case 6:
		return fmt.Errorf("invalid attention window config: overlap %d must be < window %d", c.OverlapBytes, c.WindowBytes)
	case 7:
		return fmt.Errorf("invalid attention window config: stride %d exceeds window-overlap (%d)", c.StrideBytes, c.WindowBytes-c.OverlapBytes)
	default:
		return fmt.Errorf("invalid attention window config: unexpected dim status %d", dimErr)
	}
}

// EvalAttentionWindowed evaluates whether a task summary is actionable:
//   - Assigns AttentionKind from the whole kind field.
//   - Validates the window configuration (overlap >= P-1, window >= P,
//     0 < stride <= window - overlap, all phrases <= P bytes).
//   - Suppresses QuestionAnswered -> false even when body matches a question (T08-09).
//   - Returns true for PendingPermission even when body is empty (T08-10).
//   - For Other, scans body in overlapping windows and combines hits with OR.
func EvalAttentionWindowed(wholeKind string, body string, cfg AttentionWindowConfig) (bool, error) {
	if err := cfg.Validate(); err != nil {
		return false, err
	}
	kind := ParseAttentionKind(wholeKind)
	return EvalAttentionKindWindowed(kind, body, cfg)
}

// EvalAttentionKindWindowed evaluates a pre-parsed AttentionKind with windowed
// scanning for AttentionOther.
func EvalAttentionKindWindowed(kind AttentionKind, body string, cfg AttentionWindowConfig) (bool, error) {
	if !kind.IsValid() {
		return false, errors.New("invalid AttentionKind: zero or unknown tag")
	}
	if err := cfg.Validate(); err != nil {
		return false, err
	}
	if len(body) <= 4096 && len(cfg.Phrases) <= 64 && w5IsASCII(body) {
		allASCII := true
		for _, p := range cfg.Phrases {
			if len(p) > 256 || !w5IsASCII(p) {
				allASCII = false
				break
			}
		}
		if allASCII {
			res, err := codegenw5.TryEvalAttentionAscii(
				uint8(kind),
				body,
				int64(cfg.WindowBytes),
				int64(cfg.OverlapBytes),
				int64(cfg.StrideBytes),
				int64(cfg.MaxPhraseBytes),
				cfg.Phrases,
			)
			if err != nil {
				return false, err
			}
			if !res.Ok {
				if res.ErrKind == 8 {
					idx := int(res.ErrIdx)
					return false, fmt.Errorf("invalid attention window config: phrase[%d] length %d exceeds max_phrase_bytes %d", idx, len(cfg.Phrases[idx]), cfg.MaxPhraseBytes)
				}
				if res.ErrKind == 9 {
					return false, errors.New("invalid AttentionKind")
				}
				return false, attentionDimError(res.ErrKind, cfg)
			}
			return res.Actionable, nil
		}
	}
	switch kind {
	case AttentionQuestionAnswered:
		// T08-09: already answered stays suppressed even when body matches.
		return false, nil
	case AttentionPendingPermission:
		// T08-10: pending permission is actionable even with empty text.
		return true, nil
	case AttentionOther:
		if len(cfg.Phrases) == 0 || len(body) == 0 {
			return false, nil
		}
		normBody := strings.ToLower(body)
		normPhrases := make([]string, 0, len(cfg.Phrases))
		for _, p := range cfg.Phrases {
			if p == "" {
				continue
			}
			normPhrases = append(normPhrases, strings.ToLower(p))
		}
		if len(normPhrases) == 0 {
			return false, nil
		}
		step := cfg.StrideBytes
		for start := 0; start < len(normBody); start += step {
			end := start + cfg.WindowBytes
			if end > len(normBody) {
				end = len(normBody)
			}
			win := normBody[start:end]
			for _, p := range normPhrases {
				if strings.Contains(win, p) {
					return true, nil
				}
			}
			if end == len(normBody) {
				break
			}
		}
		return false, nil
	default:
		return false, errors.New("invalid AttentionKind")
	}
}
