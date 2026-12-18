package spelling

import (
	"bytes"
	"fmt"
	"io"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/score"
)

// Acoustic constants for 32 kHz stereo 16-bit PCM cell spelling (Chapter 06).
const (
	SourceHeaderCells   = 41 // magic (5) + byte len (4) + sha256 (32)
	SourceZeroEventCell = 1  // single extra cell encoding zero events
	FramesPerCell       = 128
	BytesPerCell        = 512 // 128 frames * 2 channels * 2 bytes
	DurationMSPerCell   = 4
)

// SourcePCMBytes computes exact source-only 32 kHz stereo 16-bit PCM size:
//   - G = number of nonoverlapping literal byte matches <00>..<63>
//   - cells = 42 + B - 3G
//   - frames = 128 * cells
//   - pcmBytes = 512 * cells
//   - durationMS = 4 * cells
//
// Example (T06-14): B=189, G=5 -> cells=216, pcmBytes=110592, durationMS=864.
func (r *Registry) SourcePCMBytes(source []byte) (bytesLen, glyphMatches, cells, pcmBytes, durationMS uint64) {
	return SourcePCMBytes(source)
}

// SourcePCMBytes is the standalone helper for exact source-only PCM sizing.
func SourcePCMBytes(source []byte) (bytesLen, glyphMatches, cells, pcmBytes, durationMS uint64) {
	bytesLen = uint64(len(source))
	s := string(source)
	for len(s) > 0 {
		if _, ok := notation.Glyph(s); ok {
			glyphMatches++
			s = s[4:]
		} else {
			s = s[1:]
		}
	}
	textCells := bytesLen - 3*glyphMatches
	cells = uint64(SourceHeaderCells+SourceZeroEventCell) + textCells
	pcmBytes = BytesPerCell * cells
	durationMS = DurationMSPerCell * cells
	return bytesLen, glyphMatches, cells, pcmBytes, durationMS
}

// PayloadPCMBytes computes exact payload-only 32 kHz stereo 16-bit PCM size:
//   - max N = 65536 (limits.V1.StreamSymbols)
//   - cells = 2 * N
//   - pcmBytes = 1024 * N
//   - durationMS = 8 * N
//
// Example (T06-13): N=65536 -> cells=131072, pcmBytes=67108864, durationMS=524288, ok=true.
func (r *Registry) PayloadPCMBytes(tokens uint64) (cells, pcmBytes, durationMS uint64, ok bool) {
	return PayloadPCMBytes(tokens)
}

// PayloadPCMBytes is the standalone helper for exact payload-only PCM sizing.
func PayloadPCMBytes(tokens uint64) (cells, pcmBytes, durationMS uint64, ok bool) {
	if tokens > uint64(limits.V1.StreamSymbols) {
		return 0, 0, 0, false
	}
	cells = 2 * tokens
	pcmBytes = BytesPerCell * cells
	durationMS = DurationMSPerCell * cells
	return cells, pcmBytes, durationMS, true
}

// SourceScore is a typed wrapper for a reversible source-only acoustic WAV recording.
type SourceScore struct {
	WAV []byte
}

// RenderSourceScore renders exact source bytes into a reversible SourceScore WAV
// using wire/score.NewPerformance.
func RenderSourceScore(source []byte) (SourceScore, error) {
	var buf bytes.Buffer
	perf := score.NewPerformance(string(source))
	if err := perf.Render(&buf, nil); err != nil {
		return SourceScore{}, fmt.Errorf("render source score: %w", err)
	}
	return SourceScore{WAV: buf.Bytes()}, nil
}

// ReadSource recovers the exact source bytes from a SourceScore WAV using wire/score.ReadSource.
func (s SourceScore) ReadSource() ([]byte, error) {
	return score.ReadSource(bytes.NewReader(s.WAV))
}

// ReadSourceFromReader recovers exact source bytes from an io.Reader WAV stream.
func ReadSourceFromReader(r io.Reader) ([]byte, error) {
	return score.ReadSource(r)
}

// PayloadScore is a typed wrapper for a reversible wire-token acoustic WAV recording.
type PayloadScore struct {
	WAV []byte
}

// RenderPayloadScore renders raw wire tokens into a PayloadScore WAV via wire/score.WriteTokens.
func RenderPayloadScore(tokens []uint16) (PayloadScore, error) {
	var buf bytes.Buffer
	if err := score.WriteTokens(&buf, tokens); err != nil {
		return PayloadScore{}, fmt.Errorf("render payload score: %w", err)
	}
	return PayloadScore{WAV: buf.Bytes()}, nil
}

// ReadTokens recovers raw wire tokens from a PayloadScore WAV via wire/score.ReadTokens.
func (p PayloadScore) ReadTokens() ([]uint16, error) {
	return score.ReadTokens(bytes.NewReader(p.WAV))
}

// CheckLiveReceipt verifies that a type is not an offline-decoded recorded event
// (*spec.TDecodedEvent) or a synthetic player receipt (*spec.TSimulatedReceipt).
// Passing either as a live receipt is rejected with F4-AUTH (T06-15).
func CheckLiveReceipt(t spec.Type, span spec.Span) *spec.Diag {
	t = spec.Deref(t)
	inner, _ := spec.UnwrapLabel(t)
	switch inner.(type) {
	case *spec.TDecodedEvent:
		return spec.NewDiag(spec.ErrAuth, span,
			"decoded recorded event %s cannot be used as a live receipt (missing live evidence)", inner)
	case *spec.TSimulatedReceipt:
		return spec.NewDiag(spec.ErrAuth, span,
			"simulated player receipt %s cannot be used as a live receipt (missing live evidence)", inner)
	default:
		return nil
	}
}
