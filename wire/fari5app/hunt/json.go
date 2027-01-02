package hunt

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// json writes text that is usually a value of type t and sometimes nearly one.
func (b *body) json(t *typ, d int) string {
	if b.chance(6) || d == 0 && b.chance(10) {
		return pick(b.r, []string{"null", "1", "-0", "01", "1.0", "1e2", "\"\"", "[]", "{}", "tru", "NaN", " 1 ", "[1,]", "\"\\ud800\"", "\"\t\"", "9223372036854775808", "18446744073709551616", "\u00a01", "1 1", "{\"a\":1,\"a\":2}"})
	}
	list := func(n int, item func(int) string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = item(i)
		}
		return strings.Join(parts, pick(b.r, []string{",", ", ", " ,\n"}))
	}
	object := func(fs []field) []string {
		var out []string
		for _, f := range fs {
			if !b.chance(5) {
				out = append(out, fmt.Sprintf("%q:%s", f.name, b.json(f.t, d+1)))
			}
			if b.chance(4) {
				out = append(out, `"extra":0`)
			}
		}
		return out
	}
	switch t.kind {
	case kBool:
		return pick(b.r, []string{"true", "false"})
	case kInt:
		return fmt.Sprint(signed(b.r, t.bits))
	case kUInt:
		return fmt.Sprint(unsigned(b.r, t.bits))
	case kFixed:
		return pick(b.r, []string{"0", "1", "\"1.25\"", "1.25", "-0.5", "\"0\"", "125"})
	case kFloat:
		return pick(b.r, []string{"0", "-0.0", "1.5", "1e400", "0.1", "1E+2", "1e-7"})
	case kText:
		var out strings.Builder
		for _, r := range boundedText(b.r, t.max) {
			switch {
			case r < 0x20 || r == '"' || r == '\\' || b.chance(10): // any character may be escaped
				for _, unit := range utf16.Encode([]rune{r}) {
					fmt.Fprintf(&out, "\\u%04x", unit)
				}
			default:
				out.WriteRune(r)
			}
		}
		if b.chance(25) { // forms that JSON or Unicode restricts
			out.WriteString(pick(b.r, []string{`\/`, `\b\f\n\r\t`, `\ud83d\ude00`, `\ud83d`, `\ude00`, `\ude00\ud83d`, `\u12`, `\x41`, `\U0041`, "\t"}))
		}
		return `"` + out.String() + `"`
	case kOption:
		if b.chance(40) {
			return "null"
		}
		return b.json(t.elem, d+1)
	case kSeq, kSet:
		return "[" + list(b.n(int(t.max)+2), func(int) string { return b.json(t.elem, d+1) }) + "]"
	case kTuple:
		return "[" + list(len(t.elems), func(i int) string { return b.json(t.elems[i], d+1) }) + "]"
	case kRecord:
		return "{" + strings.Join(object(t.fields), ",") + "}"
	case kChoice:
		v := pick(b.r, t.variants)
		if t.jsonForm != b.chance(5) {
			return fmt.Sprintf("%q", v.name)
		}
		return "{" + strings.Join(append(object(v.fields), fmt.Sprintf(`"variant":%q`, v.name)), ",") + "}"
	}
	return pick(b.r, []string{"null", "{}", "[]", "0"})
}
