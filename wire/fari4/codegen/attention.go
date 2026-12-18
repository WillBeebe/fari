package codegen

import (
	"errors"
	"fmt"
	"strings"
)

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
	if c.StrideBytes <= 0 {
		return fmt.Errorf("invalid attention window config: stride %d must be > 0", c.StrideBytes)
	}
	if c.MaxPhraseBytes < 0 {
		return fmt.Errorf("invalid attention window config: max phrase bytes %d must be >= 0", c.MaxPhraseBytes)
	}
	if c.WindowBytes < c.MaxPhraseBytes || c.WindowBytes <= 0 {
		return fmt.Errorf("invalid attention window config: window %d must be >= max phrase bytes %d and > 0", c.WindowBytes, c.MaxPhraseBytes)
	}
	if c.OverlapBytes < 0 {
		return fmt.Errorf("invalid attention window config: overlap %d must be >= 0", c.OverlapBytes)
	}
	if c.MaxPhraseBytes > 0 && c.OverlapBytes < c.MaxPhraseBytes-1 {
		return fmt.Errorf("invalid attention window config: overlap %d must be >= max_phrase_bytes-1 (%d)", c.OverlapBytes, c.MaxPhraseBytes-1)
	}
	if c.OverlapBytes >= c.WindowBytes {
		return fmt.Errorf("invalid attention window config: overlap %d must be < window %d", c.OverlapBytes, c.WindowBytes)
	}
	if c.StrideBytes > c.WindowBytes-c.OverlapBytes {
		return fmt.Errorf("invalid attention window config: stride %d exceeds window-overlap (%d)", c.StrideBytes, c.WindowBytes-c.OverlapBytes)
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
