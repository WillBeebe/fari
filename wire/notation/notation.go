// Package notation defines the literal and acoustic spellings of Fari symbols.
// No learned tokenizer or natural-language text enters a frame.
package notation

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/limits"
)

const (
	MaxSymbol   = 15 // Fari 1 and Fari 2
	MaxSymbol64 = 63 // Fari 3
)

func Parse(s string) ([]uint16, error) {
	return ParseBounded(s, limits.V0.FrameSymbols)
}

// ParseBounded decodes glyphs under the selected source or runtime limit.
func ParseBounded(s string, maxSymbols int) ([]uint16, error) {
	return parse(s, maxSymbols, MaxSymbol)
}

// Parse64 decodes the six-bit source alphabet under the supplied length limit.
func Parse64(s string, maxSymbols int) ([]uint16, error) {
	return parse(s, maxSymbols, MaxSymbol64)
}

func parse(s string, maxSymbols int, upper uint16) ([]uint16, error) {
	if (len(s)+3)/4 > maxSymbols {
		return nil, fmt.Errorf("payload exceeds %d symbols", maxSymbols)
	}
	out := make([]uint16, 0, len(s)/4)
	for len(s) > 0 {
		v, ok := Glyph(s)
		if !ok || v > upper {
			return nil, fmt.Errorf("expected <00> through <%02d> at symbol %d", upper, len(out)+1)
		}
		out = append(out, v)
		s = s[4:]
	}
	return out, nil
}

// Glyph reads one <00> through <63> at the start of s.
func Glyph(s string) (uint16, bool) {
	if len(s) < 4 || s[0] != '<' || s[3] != '>' || s[1] < '0' || s[1] > '6' || s[2] < '0' || s[2] > '9' || s[1:3] > "63" {
		return 0, false
	}
	return uint16(10*(s[1]-'0') + s[2] - '0'), true
}

// ByteSymbols is the same high-then-low nibble order used by text literals.
func ByteSymbols(b byte) (uint16, uint16) { return uint16(b >> 4), uint16(b & 15) }

func Spell(tokens []uint16) string {
	var b strings.Builder
	for _, v := range tokens {
		fmt.Fprintf(&b, "<%02d>", v)
	}
	return b.String()
}
