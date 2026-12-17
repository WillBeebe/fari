// Package notation defines the literal and acoustic spellings of Fari symbols.
// No learned tokenizer or natural-language text enters a frame.
package notation

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/limits"
)

const (
	MaxSymbol   = 15 // Fari 1 and Fari 2
	MaxSymbol64 = 63 // Fari 3
)

var glyphTable = [16]string{
	"<00>", "<01>", "<02>", "<03>",
	"<04>", "<05>", "<06>", "<07>",
	"<08>", "<09>", "<10>", "<11>",
	"<12>", "<13>", "<14>", "<15>",
}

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
	for len(s) >= 4 {
		v, ok := Glyph(s)
		if !ok || v > upper {
			return nil, fmt.Errorf("expected <00> through <%02d> at symbol %d", upper, len(out)+1)
		}
		out = append(out, v)
		s = s[4:]
	}
	if len(s) > 0 {
		return nil, fmt.Errorf("expected <00> through <%02d> at symbol %d", upper, len(out)+1)
	}
	return out, nil
}

// Glyph reads one <00> through <63> at the start of s.
func Glyph(s string) (uint16, bool) {
	if len(s) < 4 {
		return 0, false
	}
	_ = s[3]
	d1, d2 := s[1]-'0', s[2]-'0'
	if s[0] != '<' || s[3] != '>' || d1 > 6 || d2 > 9 || (d1 == 6 && d2 > 3) {
		return 0, false
	}
	return uint16(10*d1 + d2), true
}

// ByteSymbols is the same high-then-low nibble order used by text literals.
func ByteSymbols(b byte) (uint16, uint16) { return uint16(b >> 4), uint16(b & 15) }

func Spell(tokens []uint16) string {
	if len(tokens) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(4 * len(tokens))
	var buf [8]byte
	for _, v := range tokens {
		if v < uint16(len(glyphTable)) {
			b.WriteString(glyphTable[v])
			continue
		}
		buf[0] = '<'
		num := strconv.AppendUint(buf[:1], uint64(v), 10)
		num = append(num, '>')
		b.Write(num)
	}
	return b.String()
}
