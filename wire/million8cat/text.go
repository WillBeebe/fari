package million8cat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxJSONNestingDepth = 64

// CaptionRecord is the strict JSON payload carried inside CaptionsBytes1 windows.
type CaptionRecord struct {
	CueID      string `json:"cue_id"`
	StartPTSNS int64  `json:"start_pts_ns"`
	EndPTSNS   int64  `json:"end_pts_ns"`
	Revision   uint64 `json:"revision"`
	Final      bool   `json:"final"`
	Text       string `json:"text"`
}

// PaddedWindowWords returns the exact Million8 word count (1..144) required to
// frame tokenCount byte-codec payload tokens plus the 1-lane length prefix.
func PaddedWindowWords(tokenCount int) (int, error) {
	if tokenCount < 0 || tokenCount > MaxTextWindowTokens {
		return 0, fmt.Errorf("million8cat: text window token count %d outside 0..%d", tokenCount, MaxTextWindowTokens)
	}
	return (tokenCount + Lanes) / Lanes, nil
}

// EncodeByteWindow encodes data (at most 1151 bytes) into 1..144 Million8 words
// with lane 0 holding len(data), lanes 1..len(data) holding exact byte values,
// and remaining trailing pad lanes set to 0. Trailing 0x00 data bytes are preserved.
func EncodeByteWindow(data []byte) ([]Word, error) {
	nWords, err := PaddedWindowWords(len(data))
	if err != nil {
		return nil, err
	}
	words := make([]Word, nWords)
	words[0][0] = ID(len(data))
	for i, b := range data {
		flat := i + 1
		words[flat/Lanes][flat%Lanes] = ID(b)
	}
	return words, nil
}

// DecodeByteWindow validates and decodes a framed byte window of 1..144 words.
// Every lane across all words must be < Count, lane 0 must be <= 1151,
// len(words) must equal PaddedWindowWords(count), every payload ID must be <= 255,
// and every trailing pad lane must be 0.
func DecodeByteWindow(words []Word) ([]byte, error) {
	if len(words) < 1 || len(words) > MaxWindowWords {
		return nil, fmt.Errorf("million8cat: byte window requires 1..%d words, got %d", MaxWindowWords, len(words))
	}
	for i, w := range words {
		if err := w.Validate(); err != nil {
			return nil, fmt.Errorf("million8cat: byte window word %d: %w", i, err)
		}
	}
	count := int(words[0][0])
	wantWords, err := PaddedWindowWords(count)
	if err != nil {
		return nil, fmt.Errorf("million8cat: invalid byte window length prefix: %w", err)
	}
	if len(words) != wantWords {
		return nil, fmt.Errorf("million8cat: byte window length prefix %d requires %d words, got %d", count, wantWords, len(words))
	}
	out := make([]byte, count)
	for flat := 1; flat <= count; flat++ {
		id := words[flat/Lanes][flat%Lanes]
		if id > 255 {
			return nil, fmt.Errorf("million8cat: byte window payload lane %d value %d exceeds 255", flat, id)
		}
		out[flat-1] = byte(id)
	}
	totalLanes := len(words) * Lanes
	for flat := count + 1; flat < totalLanes; flat++ {
		if id := words[flat/Lanes][flat%Lanes]; id != 0 {
			return nil, fmt.Errorf("million8cat: non-zero padding lane %d value %d", flat, id)
		}
	}
	return out, nil
}

// ParseRoutingRouteText validates a strict UTF-8 single JSON object for
// RoutingBytes1 and extracts the required string field "route". Extra top-level
// fields are permitted; duplicate keys, trailing tokens, missing/non-string
// "route", and any "observation_only" value other than boolean true are rejected.
func ParseRoutingRouteText(raw []byte) (string, error) {
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("million8cat: routing record is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return "", fmt.Errorf("million8cat: invalid routing JSON: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", fmt.Errorf("million8cat: routing record must be a JSON object")
	}

	seen := make(map[string]struct{})
	var route string
	hasRoute := false

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", fmt.Errorf("million8cat: invalid routing JSON key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return "", fmt.Errorf("million8cat: expected string key in routing JSON")
		}
		if _, dup := seen[key]; dup {
			return "", fmt.Errorf("million8cat: duplicate JSON key %q in routing record", key)
		}
		seen[key] = struct{}{}

		switch key {
		case "route":
			valTok, err := dec.Token()
			if err != nil {
				return "", fmt.Errorf("million8cat: invalid route field: %w", err)
			}
			s, ok := valTok.(string)
			if !ok {
				return "", fmt.Errorf("million8cat: routing field \"route\" must be a string")
			}
			route = s
			hasRoute = true
		case "observation_only":
			valTok, err := dec.Token()
			if err != nil {
				return "", fmt.Errorf("million8cat: invalid observation_only field: %w", err)
			}
			b, ok := valTok.(bool)
			if !ok || !b {
				return "", fmt.Errorf("million8cat: routing field \"observation_only\" must be boolean true")
			}
		default:
			if err := skipStrictJSONValue(dec, 0); err != nil {
				return "", fmt.Errorf("million8cat: invalid routing field %q: %w", key, err)
			}
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return "", fmt.Errorf("million8cat: unterminated routing JSON object: %w", err)
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return "", fmt.Errorf("million8cat: expected '}' closing routing JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", fmt.Errorf("million8cat: unexpected trailing tokens after routing JSON object")
	}
	if !hasRoute {
		return "", fmt.Errorf("million8cat: routing record missing required string field \"route\"")
	}
	return route, nil
}

// ParseCaptionRecord validates and decodes a strict UTF-8 single JSON object
// for CaptionsBytes1. Unknown fields, duplicate keys, trailing tokens,
// observation_only != true, empty/whitespace cue_id, negative start_pts_ns,
// and end_pts_ns < start_pts_ns are rejected.
func ParseCaptionRecord(raw []byte) (CaptionRecord, error) {
	if !utf8.Valid(raw) {
		return CaptionRecord{}, fmt.Errorf("million8cat: caption record is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return CaptionRecord{}, fmt.Errorf("million8cat: invalid caption JSON: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return CaptionRecord{}, fmt.Errorf("million8cat: caption record must be a JSON object")
	}

	seen := make(map[string]struct{}, 7)
	var rec CaptionRecord

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return CaptionRecord{}, fmt.Errorf("million8cat: invalid caption JSON key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return CaptionRecord{}, fmt.Errorf("million8cat: expected string key in caption JSON")
		}
		if _, dup := seen[key]; dup {
			return CaptionRecord{}, fmt.Errorf("million8cat: duplicate JSON key %q in caption record", key)
		}
		seen[key] = struct{}{}

		valTok, err := dec.Token()
		if err != nil {
			return CaptionRecord{}, fmt.Errorf("million8cat: invalid value for caption field %q: %w", key, err)
		}

		switch key {
		case "cue_id":
			s, ok := valTok.(string)
			if !ok {
				return CaptionRecord{}, fmt.Errorf("million8cat: caption field \"cue_id\" must be a string")
			}
			rec.CueID = s
		case "start_pts_ns":
			v, err := parseStrictInt64Token(valTok, "start_pts_ns")
			if err != nil {
				return CaptionRecord{}, err
			}
			rec.StartPTSNS = v
		case "end_pts_ns":
			v, err := parseStrictInt64Token(valTok, "end_pts_ns")
			if err != nil {
				return CaptionRecord{}, err
			}
			rec.EndPTSNS = v
		case "revision":
			v, err := parseStrictUint64Token(valTok, "revision")
			if err != nil {
				return CaptionRecord{}, err
			}
			rec.Revision = v
		case "final":
			b, ok := valTok.(bool)
			if !ok {
				return CaptionRecord{}, fmt.Errorf("million8cat: caption field \"final\" must be a boolean")
			}
			rec.Final = b
		case "text":
			s, ok := valTok.(string)
			if !ok {
				return CaptionRecord{}, fmt.Errorf("million8cat: caption field \"text\" must be a string")
			}
			rec.Text = s
		case "observation_only":
			b, ok := valTok.(bool)
			if !ok || !b {
				return CaptionRecord{}, fmt.Errorf("million8cat: caption field \"observation_only\" must be boolean true")
			}
		default:
			return CaptionRecord{}, fmt.Errorf("million8cat: unknown field %q in caption record", key)
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return CaptionRecord{}, fmt.Errorf("million8cat: unterminated caption JSON object: %w", err)
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return CaptionRecord{}, fmt.Errorf("million8cat: expected '}' closing caption JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return CaptionRecord{}, fmt.Errorf("million8cat: unexpected trailing tokens after caption JSON object")
	}
	if err := validateCaptionRecord(rec); err != nil {
		return CaptionRecord{}, err
	}
	return rec, nil
}

type captionWireRecord struct {
	CueID           string `json:"cue_id"`
	StartPTSNS      int64  `json:"start_pts_ns"`
	EndPTSNS        int64  `json:"end_pts_ns"`
	Revision        uint64 `json:"revision"`
	Final           bool   `json:"final"`
	Text            string `json:"text"`
	ObservationOnly bool   `json:"observation_only"`
}

// EncodeCaptionRecord validates rec and encodes it as deterministic compact
// UTF-8 JSON (with SetEscapeHTML(false), no trailing newline) including
// "observation_only":true.
func EncodeCaptionRecord(rec CaptionRecord) ([]byte, error) {
	if err := validateCaptionRecord(rec); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(captionWireRecord{
		CueID:           rec.CueID,
		StartPTSNS:      rec.StartPTSNS,
		EndPTSNS:        rec.EndPTSNS,
		Revision:        rec.Revision,
		Final:           rec.Final,
		Text:            rec.Text,
		ObservationOnly: true,
	}); err != nil {
		return nil, fmt.Errorf("million8cat: encode caption record: %w", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func validateCaptionRecord(rec CaptionRecord) error {
	if !utf8.ValidString(rec.CueID) || strings.TrimSpace(rec.CueID) == "" {
		return fmt.Errorf("million8cat: caption cue_id must be non-empty UTF-8")
	}
	if !utf8.ValidString(rec.Text) {
		return fmt.Errorf("million8cat: caption text must be valid UTF-8")
	}
	if rec.StartPTSNS < 0 {
		return fmt.Errorf("million8cat: caption start_pts_ns %d must be >= 0", rec.StartPTSNS)
	}
	if rec.EndPTSNS < rec.StartPTSNS {
		return fmt.Errorf("million8cat: caption end_pts_ns %d < start_pts_ns %d", rec.EndPTSNS, rec.StartPTSNS)
	}
	return nil
}

func parseStrictInt64Token(tok json.Token, field string) (int64, error) {
	num, ok := tok.(json.Number)
	if !ok {
		return 0, fmt.Errorf("million8cat: caption field %q must be an integer", field)
	}
	v, err := strconv.ParseInt(string(num), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("million8cat: caption field %q invalid int64 %q", field, string(num))
	}
	return v, nil
}

func parseStrictUint64Token(tok json.Token, field string) (uint64, error) {
	num, ok := tok.(json.Number)
	if !ok {
		return 0, fmt.Errorf("million8cat: caption field %q must be an unsigned integer", field)
	}
	v, err := strconv.ParseUint(string(num), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("million8cat: caption field %q invalid uint64 %q", field, string(num))
	}
	return v, nil
}

func skipStrictJSONValue(dec *json.Decoder, depth int) error {
	if depth > maxJSONNestingDepth {
		return fmt.Errorf("JSON nesting exceeds %d", maxJSONNestingDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			kTok, err := dec.Token()
			if err != nil {
				return err
			}
			k, ok := kTok.(string)
			if !ok {
				return fmt.Errorf("expected string key in nested object")
			}
			if _, dup := seen[k]; dup {
				return fmt.Errorf("duplicate key %q in nested object", k)
			}
			seen[k] = struct{}{}
			if err := skipStrictJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return err
		}
		if endD, ok := endTok.(json.Delim); !ok || endD != '}' {
			return fmt.Errorf("expected '}' closing nested object")
		}
		return nil
	case '[':
		for dec.More() {
			if err := skipStrictJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return err
		}
		if endD, ok := endTok.(json.Delim); !ok || endD != ']' {
			return fmt.Errorf("expected ']' closing nested array")
		}
		return nil
	default:
		return fmt.Errorf("unexpected delimiter %q", d)
	}
}
