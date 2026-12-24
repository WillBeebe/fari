// Fari 2 line tokenization, numeric/unit literal parsing, and clause scanners.

package compiler

import (
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/compiler/internal/lexpolicy"
	"github.com/WillBeebe/fari/wire/internal/kindpolicy"
)

// encodeUint64 returns the canonical big-endian base-16 nibble encoding of n:
// 0 -> [0], and n > 0 -> shortest 1..16-symbol slice with leading nibble 1..15.
func encodeUint64(n uint64) []uint16 {
	return lexpolicy.EncodeUint64Nibbles(n)
}

func parseNumberOrUnit(l line, raw string) (valKind, uint64, []uint16, error) {
	pos, err := lexpolicy.TrySplitNumberAndUnitPos(raw)
	if err != nil {
		return kindUntagged, 0, nil, l.err("invalid decimal integer %q", raw)
	}
	digits, suffix := raw[:pos], raw[pos:]
	if suffix == "" {
		n, err := parseDecimalUint64(l, digits)
		if err != nil {
			return kindUntagged, 0, nil, err
		}
		return kindPlain, n, encodeUint64(n), nil
	}
	badPunct, err := lexpolicy.TryHasInvalidUnitPunct(suffix)
	if err != nil || badPunct {
		return kindUntagged, 0, nil, l.err("invalid decimal integer %q", raw)
	}
	n, err := parseDecimalUint64(l, digits)
	if err != nil {
		return kindUntagged, 0, nil, err
	}
	us, ok := kindpolicy.LookupUnit(suffix)
	if !ok {
		return kindUntagged, 0, nil, l.err("unknown unit suffix %q in %q", suffix, raw)
	}
	sc, err := lexpolicy.TryScaleUint64Checked(n, us.Factor())
	if err != nil || !sc.Ok {
		return kindUntagged, 0, nil, l.err("unit literal %q exceeds uint64 range", raw)
	}
	return valKind(us.Kind()), sc.Scaled, encodeUint64(sc.Scaled), nil
}

func parseDecimalUint64(l line, raw string) (uint64, error) {
	if !utf8.ValidString(raw) {
		return 0, l.err("invalid decimal integer %q", raw)
	}
	if len(raw) > 64 {
		return 0, l.err("decimal integer %q exceeds uint64 range", raw)
	}
	res, err := lexpolicy.TryParseDecimalUint64(raw)
	if err != nil {
		return 0, l.err("invalid decimal integer %q", raw)
	}
	if res.Ok {
		return res.Val, nil
	}
	switch res.ErrKind {
	case 1:
		return 0, l.err("expected unsigned decimal integer")
	case 3:
		return 0, l.err("leading zeros are not allowed in decimal integer %q", raw)
	case 4:
		return 0, l.err("decimal integer %q exceeds uint64 range", raw)
	default:
		return 0, l.err("invalid decimal integer %q", raw)
	}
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

func isWordStart(b byte) bool { return lexpolicy.IsWordStart(b) }
func isWordCont(b byte) bool  { return lexpolicy.IsWordCont(b) }
func isGlyphGroup(s string, i int) bool {
	if i < 0 {
		return false
	}
	ok, err := lexpolicy.TryIsGlyphGroup(s, uint64(i))
	return err == nil && ok
}

func lexLine(l line, s string) ([]tok, error) {
	res, err := lexpolicy.TryLexLineSpans(s)
	if err != nil {
		return nil, l.err("line exceeds lexer UTF-8 or size bounds: %v", err)
	}
	if !res.Ok {
		switch res.ErrKind.Tag {
		case lexpolicy.LexErrKind_LexErrUnterminatedString().Tag:
			return nil, l.err("unterminated string literal")
		case lexpolicy.LexErrKind_LexErrMalformedGlyph().Tag:
			return nil, l.err("malformed glyph literal near %q", s[res.ErrOff:])
		default:
			return nil, l.err("unexpected character %q", res.ErrByte)
		}
	}
	out := make([]tok, len(res.Tokens))
	for i, sp := range res.Tokens {
		var k tokKind
		switch sp.Kind.Tag {
		case lexpolicy.LexTokKind_TokWord().Tag:
			k = tokWord
		case lexpolicy.LexTokKind_TokNum().Tag:
			k = tokNum
		case lexpolicy.LexTokKind_TokString().Tag:
			k = tokString
		case lexpolicy.LexTokKind_TokGlyph().Tag:
			k = tokGlyph
		default:
			k = tokOp
		}
		out[i] = tok{kind: k, off: sp.Off, text: s[sp.Start:sp.Stop]}
	}
	return out, nil
}

func toksToSpans(toks []tok) (string, []lexpolicy.LexTokSpan) {
	spans := make([]lexpolicy.LexTokSpan, len(toks))
	total := 0
	for _, t := range toks {
		total += len(t.text)
	}
	buf := make([]byte, 0, total)
	for i, t := range toks {
		start := uint32(len(buf))
		buf = append(buf, t.text...)
		stop := uint32(len(buf))
		var lk lexpolicy.LexTokKind
		switch t.kind {
		case tokWord:
			lk = lexpolicy.LexTokKind_TokWord()
		case tokNum:
			lk = lexpolicy.LexTokKind_TokNum()
		case tokString:
			lk = lexpolicy.LexTokKind_TokString()
		case tokGlyph:
			lk = lexpolicy.LexTokKind_TokGlyph()
		default:
			lk = lexpolicy.LexTokKind_TokOp()
		}
		spans[i] = lexpolicy.LexTokSpan{Kind: lk, Off: t.off, Start: start, Stop: stop}
	}
	return string(buf), spans
}

func splitTopLevel(l line, toks []tok, sep string) ([][]tok, error) {
	raw, spans := toksToSpans(toks)
	res, err := lexpolicy.TrySplitTopLevelSpans(spans, raw, sep)
	if err != nil {
		return nil, l.err("token sequence exceeds lexer bounds: %v", err)
	}
	if !res.Ok {
		if res.ErrKind.Tag == lexpolicy.LexErrKind_LexErrUnexpectedCloseParen().Tag {
			return nil, l.err("unexpected ')'")
		}
		return nil, l.err("unclosed '('")
	}
	parts := make([][]tok, len(res.Parts))
	for i, sl := range res.Parts {
		parts[i] = toks[sl.Start:sl.Stop]
	}
	return parts, nil
}

func isWordHead(s, w string) bool {
	ok, err := lexpolicy.TryIsWordHead(s, w)
	return err == nil && ok
}

func findTopLevelTokWord(l line, toks []tok, word string) (int, error) {
	raw, spans := toksToSpans(toks)
	res, err := lexpolicy.TryFindTopLevelTokWord(spans, raw, word)
	if err != nil {
		return -1, l.err("token sequence exceeds lexer bounds: %v", err)
	}
	if !res.Ok {
		return -1, l.err("duplicate %q", word)
	}
	return int(res.Idx), nil
}

func findTopLevelBecause(s string) int {
	return findTopLevelWord(s, "because")
}

func findTopLevelWord(s, word string) int {
	if len(word) == 0 {
		return -1
	}
	idx, err := lexpolicy.TryFindTopLevelWord(s, word)
	if err != nil {
		return -1
	}
	return int(idx)
}

func isAssignHead(s string) bool {
	ok, err := lexpolicy.TryIsAssignHead(s)
	return err == nil && ok
}

func splitMatchArrow(l line) (string, string, error) {
	s := l.text
	res, err := lexpolicy.TrySplitMatchArrowPos(s)
	if err != nil {
		return "", "", l.err("line exceeds lexer UTF-8 or size bounds: %v", err)
	}
	if !res.Ok {
		switch res.ErrKind.Tag {
		case lexpolicy.LexErrKind_LexErrUnexpectedCloseParen().Tag:
			return "", "", l.err("unexpected ')'")
		case lexpolicy.LexErrKind_LexErrUnterminatedString().Tag:
			return "", "", l.err("unterminated string literal")
		default:
			return "", "", l.err("expected '->' in match row")
		}
	}
	pos := int(res.SplitPos)
	return s[:pos], trimASCIIOrSpace(s[pos+2:]), nil
}

func trimASCIIOrSpace(s string) string {
	b := trimSpaceBytes([]byte(s))
	return string(b)
}
