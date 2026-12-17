package compiler

import (
	"bytes"
	"fmt"
	"strconv"
	"unicode"
	"unicode/utf8"
)

var smallNumStrs = [16]string{
	"0", "1", "2", "3", "4", "5", "6", "7",
	"8", "9", "10", "11", "12", "13", "14", "15",
}

const (
	goIndentTabs     = "\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t"                                 // 16 tabs
	rustIndentSpaces = "                                                                " // 64 spaces (16*4)
	hexDigits        = "0123456789abcdef"
	zeroHex64        = "0000000000000000000000000000000000000000000000000000000000000000"
)

func writeNumbers(b *bytes.Buffer, tokens []uint16) {
	if len(tokens) == 0 {
		return
	}
	b.Grow(len(tokens) * 4)
	var scratch [20]byte
	for i, t := range tokens {
		if i > 0 {
			b.WriteString(", ")
		}
		if t < 16 {
			b.WriteString(smallNumStrs[t])
		} else {
			b.Write(strconv.AppendUint(scratch[:0], uint64(t), 10))
		}
	}
}

func appendNumbers(dst []byte, tokens []uint16) []byte {
	for i, t := range tokens {
		if i > 0 {
			dst = append(dst, ',', ' ')
		}
		if t < 16 {
			dst = append(dst, smallNumStrs[t]...)
		} else {
			dst = strconv.AppendUint(dst, uint64(t), 10)
		}
	}
	return dst
}

func formatNumbers(tokens []uint16) string {
	if len(tokens) == 0 {
		return ""
	}
	if len(tokens) == 1 && tokens[0] < 16 {
		return smallNumStrs[tokens[0]]
	}
	var stack [128]byte
	buf := stack[:0]
	if need := len(tokens) * 4; need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = appendNumbers(buf, tokens)
	return string(buf)
}

func isIdent(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	c0 := s[0]
	if c0 < 'a' || c0 > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

func writeGoIndent(b *bytes.Buffer, depth int) {
	for depth > 0 {
		n := min(depth, len(goIndentTabs))
		b.WriteString(goIndentTabs[:n])
		depth -= n
	}
}

func writeRustIndent(b *bytes.Buffer, depth int) {
	for depth > 0 {
		n := min(depth, 16)
		b.WriteString(rustIndentSpaces[:n*4])
		depth -= n
	}
}

func writeSpaces(b *bytes.Buffer, n int) {
	for n > 0 {
		k := min(n, len(rustIndentSpaces))
		b.WriteString(rustIndentSpaces[:k])
		n -= k
	}
}

func writeAlignedPairs(b *bytes.Buffer, indent string, keys, vals []string, suffix string, align bool) {
	n := min(len(keys), len(vals))
	if n == 0 {
		return
	}
	maxKey := 0
	if align {
		for i := range n {
			if len(keys[i]) > maxKey {
				maxKey = len(keys[i])
			}
		}
	}
	for i := range n {
		b.WriteString(indent)
		b.WriteString(keys[i])
		if align {
			writeSpaces(b, maxKey-len(keys[i])+1)
		} else {
			b.WriteByte(' ')
		}
		b.WriteString(vals[i])
		b.WriteString(suffix)
		b.WriteByte('\n')
	}
}

func formatHex64ID(n int) string {
	if n < 0 {
		return fmt.Sprintf("%064x", n)
	}
	var buf [64]byte
	copy(buf[:], zeroHex64)
	u := uint64(n)
	for i := 63; u > 0; i-- {
		buf[i] = hexDigits[u&15]
		u >>= 4
	}
	return string(buf[:])
}

func isPrintableASCII(s string, limit int) (tooLong, badChar bool) {
	if limit >= 0 && len(s) > limit {
		return true, false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 32 || ch > 126 || ch == '"' {
			return false, true
		}
	}
	return false, false
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\v' || b == '\f'
}

func skipSpacePrefix(s string) int {
	i := 0
	for i < len(s) {
		c := s[i]
		if isASCIISpace(c) {
			i++
			continue
		}
		if c >= utf8.RuneSelf {
			r, w := utf8.DecodeRuneInString(s[i:])
			if unicode.IsSpace(r) {
				i += w
				continue
			}
		}
		break
	}
	return i
}

// splitFirstField splits s into its first whitespace-delimited field and the
// remaining tail with leading whitespace skipped, matching strings.Fields.
func splitFirstField(s string) (field, rest string) {
	start := skipSpacePrefix(s)
	i := start
	for i < len(s) {
		c := s[i]
		if isASCIISpace(c) {
			break
		}
		if c >= utf8.RuneSelf {
			r, w := utf8.DecodeRuneInString(s[i:])
			if unicode.IsSpace(r) {
				break
			}
			i += w
			continue
		}
		i++
	}
	field = s[start:i]
	if i >= len(s) {
		return field, ""
	}
	next := i + skipSpacePrefix(s[i:])
	return field, s[next:]
}

func firstTwoFields(s string) (w1, w2 string) {
	w1, rest := splitFirstField(s)
	if rest == "" {
		return w1, ""
	}
	w2, _ = splitFirstField(rest)
	return w1, w2
}
