// Fari 2 line tokenization, numeric/unit literal parsing, and clause scanners.

package compiler

import (
	"math/bits"
	"strings"

	"github.com/WillBeebe/fari/wire/internal/kindpolicy"
)

// encodeUint64 returns the canonical big-endian base-16 nibble encoding of n:
// 0 -> [0], and n > 0 -> shortest 1..16-symbol slice with leading nibble 1..15.
func encodeUint64(n uint64) []uint16 {
	if n < 16 {
		return nibbleTokens[n : n+1 : n+1]
	}
	var buf [16]uint16
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = uint16(n & 15)
		n >>= 4
	}
	out := make([]uint16, len(buf)-i)
	copy(out, buf[i:])
	return out
}

func parseNumberOrUnit(l line, raw string) (valKind, uint64, []uint16, error) {
	i := 0
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
		i++
	}
	digits, suffix := raw[:i], raw[i:]
	if suffix == "" {
		n, err := parseDecimalUint64(l, digits)
		if err != nil {
			return kindUntagged, 0, nil, err
		}
		return kindPlain, n, encodeUint64(n), nil
	}
	for j := 0; j < len(suffix); j++ {
		if suffix[j] == '.' || suffix[j] == '_' {
			return kindUntagged, 0, nil, l.err("invalid decimal integer %q", raw)
		}
	}
	n, err := parseDecimalUint64(l, digits)
	if err != nil {
		return kindUntagged, 0, nil, err
	}
	us, ok := kindpolicy.LookupUnit(suffix)
	if !ok {
		return kindUntagged, 0, nil, l.err("unknown unit suffix %q in %q", suffix, raw)
	}
	hi, scaled := bits.Mul64(n, us.Factor())
	if hi != 0 {
		return kindUntagged, 0, nil, l.err("unit literal %q exceeds uint64 range", raw)
	}
	return valKind(us.Kind()), scaled, encodeUint64(scaled), nil
}

func parseDecimalUint64(l line, raw string) (uint64, error) {
	if raw == "" {
		return 0, l.err("expected unsigned decimal integer")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, l.err("invalid decimal integer %q", raw)
		}
	}
	if len(raw) > 1 && raw[0] == '0' {
		return 0, l.err("leading zeros are not allowed in decimal integer %q", raw)
	}
	const maxUint64 = ^uint64(0)
	var n uint64
	for i := 0; i < len(raw); i++ {
		d := uint64(raw[i] - '0')
		if n > (maxUint64-d)/10 {
			return 0, l.err("decimal integer %q exceeds uint64 range", raw)
		}
		n = n*10 + d
	}
	return n, nil
}

func parseDecimal(l line, raw string) (uint64, []uint16, error) {
	n, err := parseDecimalUint64(l, raw)
	if err != nil {
		return 0, nil, err
	}
	return n, encodeUint64(n), nil
}

type tokKind uint8

const (
	tokWord tokKind = iota
	tokNum
	tokString
	tokGlyph
	tokOp
	tokEOF
)

type tok struct {
	kind tokKind
	off  uint32
	text string
}

func isWordStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isWordCont(b byte) bool {
	return isWordStart(b) || (b >= '0' && b <= '9')
}

func isGlyphGroup(s string, i int) bool {
	return i+3 < len(s) && s[i] == '<' && s[i+1] >= '0' && s[i+1] <= '9' && s[i+2] >= '0' && s[i+2] <= '9' && s[i+3] == '>'
}

func lexLine(l line, s string) ([]tok, error) {
	out := make([]tok, 0, min(32, len(s)/3+2))
	i := 0
	for i < len(s) {
		ch := s[i]
		if ch == ' ' || ch == '\t' || ch == '\r' {
			i++
			continue
		}
		if ch == '"' {
			j := i + 1
			for j < len(s) && s[j] != '"' {
				j++
			}
			if j >= len(s) {
				return nil, l.err("unterminated string literal")
			}
			out = append(out, tok{kind: tokString, off: uint32(i), text: s[i+1 : j]})
			i = j + 1
			continue
		}
		if ch == '<' {
			if i+1 < len(s) && s[i+1] == '=' {
				out = append(out, tok{kind: tokOp, off: uint32(i), text: "<="})
				i += 2
				continue
			}
			if i+1 < len(s) && s[i+1] == '>' {
				out = append(out, tok{kind: tokGlyph, off: uint32(i), text: "<>"})
				i += 2
				continue
			}
			if isGlyphGroup(s, i) {
				j := i
				for isGlyphGroup(s, j) {
					j += 4
				}
				if j < len(s) && s[j] == '<' {
					return nil, l.err("malformed glyph literal near %q", s[j:])
				}
				out = append(out, tok{kind: tokGlyph, off: uint32(i), text: s[i:j]})
				i = j
				continue
			}
			out = append(out, tok{kind: tokOp, off: uint32(i), text: "<"})
			i++
			continue
		}
		if i+1 < len(s) {
			two := s[i : i+2]
			if two == "==" || two == "!=" || two == ">=" || two == "->" {
				out = append(out, tok{kind: tokOp, off: uint32(i), text: two})
				i += 2
				continue
			}
		}
		if ch == '>' || ch == '=' || ch == '|' || ch == '(' || ch == ')' || ch == ',' || ch == ':' || ch == '$' || ch == '@' || ch == '-' || ch == '+' {
			out = append(out, tok{kind: tokOp, off: uint32(i), text: s[i : i+1]})
			i++
			continue
		}
		if ch >= '0' && ch <= '9' {
			j := i + 1
			for j < len(s) && (isWordCont(s[j]) || s[j] == '.' || s[j] == '%') {
				j++
			}
			out = append(out, tok{kind: tokNum, off: uint32(i), text: s[i:j]})
			i = j
			continue
		}
		if isWordStart(ch) {
			j := i + 1
			for j < len(s) && isWordCont(s[j]) {
				j++
			}
			out = append(out, tok{kind: tokWord, off: uint32(i), text: s[i:j]})
			i = j
			continue
		}
		return nil, l.err("unexpected character %q", ch)
	}
	return out, nil
}

func splitTopLevel(l line, toks []tok, sep string) ([][]tok, error) {
	var parts [][]tok
	depth, start := 0, 0
	for i, t := range toks {
		if t.kind == tokOp {
			switch t.text {
			case "(":
				depth++
			case ")":
				depth--
				if depth < 0 {
					return nil, l.err("unexpected ')'")
				}
			case sep:
				if depth == 0 {
					parts = append(parts, toks[start:i])
					start = i + 1
				}
			}
		}
	}
	if depth != 0 {
		return nil, l.err("unclosed '('")
	}
	parts = append(parts, toks[start:])
	return parts, nil
}

func isWordHead(s, w string) bool {
	if len(s) < len(w) || s[:len(w)] != w {
		return false
	}
	return len(s) == len(w) || s[len(w)] == ' ' || s[len(w)] == '\t'
}

func findTopLevelTokWord(l line, toks []tok, word string) (int, error) {
	depth, idx := 0, -1
	for i, t := range toks {
		if t.kind == tokOp {
			if t.text == "(" {
				depth++
			} else if t.text == ")" {
				depth--
			}
		} else if depth == 0 && t.kind == tokWord && t.text == word {
			if idx >= 0 {
				return -1, l.err("duplicate %q", word)
			}
			idx = i
		}
	}
	return idx, nil
}

func findTopLevelBecause(s string) int {
	return findTopLevelWord(s, "because")
}

func findTopLevelWord(s, word string) int {
	if len(word) == 0 || !strings.Contains(s, word) {
		return -1
	}
	inStr := false
	depth := 0
	w0 := word[0]
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if s[i] == '(' {
			depth++
		} else if s[i] == ')' && depth > 0 {
			depth--
		} else if depth == 0 && s[i] == w0 && strings.HasPrefix(s[i:], word) {
			beforeOK := i == 0 || !isWordCont(s[i-1])
			afterOK := i+len(word) == len(s) || !isWordCont(s[i+len(word)])
			if beforeOK && afterOK {
				return i
			}
		}
	}
	return -1
}

func isAssignHead(s string) bool {
	i := 0
	if i >= len(s) || s[i] < 'a' || s[i] > 'z' {
		return false
	}
	i++
	for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= '0' && s[i] <= '9') || s[i] == '_') {
		i++
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r') {
		i++
	}
	return i < len(s) && s[i] == '='
}

func splitMatchArrow(l line) (string, string, error) {
	s := l.text
	inStr := false
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if s[i] == '(' {
			depth++
		} else if s[i] == ')' {
			depth--
			if depth < 0 {
				return "", "", l.err("unexpected ')'")
			}
		} else if depth == 0 && i+1 < len(s) && s[i] == '-' && s[i+1] == '>' {
			return s[:i], strings.TrimSpace(s[i+2:]), nil
		}
	}
	if inStr {
		return "", "", l.err("unterminated string literal")
	}
	return "", "", l.err("expected '->' in match row")
}
