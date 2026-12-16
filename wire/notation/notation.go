// Package notation implements the fixed glyphs of fari-notation/1.
// No learned tokenizer or natural-language text enters a frame.
package notation

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func Parse(s string) ([]uint16, error) {
	if len(s) > 4*limits.V0.FrameSymbols {
		return nil, fmt.Errorf("payload exceeds %d symbols", limits.V0.FrameSymbols)
	}
	out := make([]uint16, 0, len(s)/4)
	for len(s) > 0 {
		if len(s) < 4 || s[0] != '<' || s[3] != '>' || s[1] < '0' || s[1] > '1' || s[2] < '0' || s[2] > '9' || s[1:3] > "15" {
			return nil, fmt.Errorf("expected <00> through <15> at symbol %d", len(out)+1)
		}
		out = append(out, uint16(10*(s[1]-'0')+s[2]-'0'))
		s = s[4:]
	}
	return out, nil
}

func Spell(tokens []uint16) string {
	var b strings.Builder
	for _, v := range tokens {
		fmt.Fprintf(&b, "<%02d>", v)
	}
	return b.String()
}
