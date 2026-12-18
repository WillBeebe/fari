package spelling

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/notation"
)

// SameTokens reports whether two erased token sequences are identical (T06-01).
func SameTokens(a, b []uint16) bool {
	return slices.Equal(a, b)
}

// SameSource reports whether two source byte slices are byte-for-byte identical.
func SameSource(a, b []byte) bool {
	return bytes.Equal(a, b)
}

// NarrowTokenToGlyph64 narrows a wire Token (0..65535) to a Fari 3 source glyph (0..63).
func NarrowTokenToGlyph64(tok uint16) (uint8, error) {
	if tok > notation.MaxSymbol64 {
		return 0, fmt.Errorf("token %d exceeds Glyph<64> ceiling %d", tok, notation.MaxSymbol64)
	}
	return uint8(tok), nil
}

// NarrowTokenToGlyph16 narrows a wire Token (0..65535) to a nibble glyph (0..15).
func NarrowTokenToGlyph16(tok uint16) (uint8, error) {
	if tok > notation.MaxSymbol {
		return 0, fmt.Errorf("token %d exceeds Glyph<16> ceiling %d", tok, notation.MaxSymbol)
	}
	return uint8(tok), nil
}

// NarrowGlyph64ToGlyph16 narrows a Glyph<64> (0..63) to a Glyph<16> (0..15).
func NarrowGlyph64ToGlyph16(g uint8) (uint8, error) {
	if g > notation.MaxSymbol {
		return 0, fmt.Errorf("glyph %d exceeds Glyph<16> ceiling %d", g, notation.MaxSymbol)
	}
	return g, nil
}

// WidenGlyph16ToGlyph64 widens a Glyph<16> to a Glyph<64>.
func WidenGlyph16ToGlyph64(g uint8) (uint8, error) {
	if g > notation.MaxSymbol {
		return 0, fmt.Errorf("invalid Glyph<16> value %d", g)
	}
	return g, nil
}

// WidenGlyphToToken widens a Glyph<64> to a wire Token.
func WidenGlyphToToken(g uint8) (uint16, error) {
	if g > notation.MaxSymbol64 {
		return 0, fmt.Errorf("invalid Glyph<64> value %d", g)
	}
	return uint16(g), nil
}

// EncodeBool encodes a Boolean as a single canonical nibble: <00> or <01>.
func EncodeBool(b bool) []uint16 {
	if b {
		return []uint16{1}
	}
	return []uint16{0}
}

// DecodeBool decodes a canonical Boolean from exactly one nibble (<00> or <01>).
// Rejects empty input, extra tokens, and non-canonical values such as <02> (T06-08).
func DecodeBool(tokens []uint16) (bool, error) {
	if len(tokens) != 1 {
		return false, fmt.Errorf("canonical Bool requires 1 nibble, got %d", len(tokens))
	}
	switch tokens[0] {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, fmt.Errorf("non-canonical Bool symbol <%02d>", tokens[0])
	}
}

// EncodeUInt encodes an unsigned 64-bit integer as 1..16 hexadecimal nibbles,
// most significant first. Zero is encoded as a single <00>.
func EncodeUInt(v uint64) []uint16 {
	if v == 0 {
		return []uint16{0}
	}
	var buf [16]uint16
	n := 0
	for v > 0 {
		buf[n] = uint16(v & 0x0f)
		v >>= 4
		n++
	}
	out := make([]uint16, n)
	for i := 0; i < n; i++ {
		out[i] = buf[n-1-i]
	}
	return out
}

// DecodeUInt decodes a canonical unsigned 64-bit integer from 1..16 hex nibbles,
// most significant first. Rejects empty input, leading zeroes (<00><01>, T06-05),
// high symbols (>= 16), and overflow (> 16 nibbles). <04><01> decodes to 65 (T06-04).
func DecodeUInt(tokens []uint16) (uint64, error) {
	if len(tokens) == 0 {
		return 0, errors.New("canonical UInt cannot be empty")
	}
	if len(tokens) > 16 {
		return 0, fmt.Errorf("canonical UInt overflow: %d nibbles exceeds 16", len(tokens))
	}
	if len(tokens) > 1 && tokens[0] == 0 {
		return 0, errors.New("canonical UInt rejects leading zero")
	}
	var v uint64
	for i, tok := range tokens {
		if tok > notation.MaxSymbol {
			return 0, fmt.Errorf("canonical UInt symbol %d (%d) is not a nibble", i, tok)
		}
		v = (v << 4) | uint64(tok)
	}
	return v, nil
}

// EncodeAscii encodes printable ASCII (bytes 32..126) as two nibbles per byte,
// high nibble first. Rejects any byte outside 32..126.
func EncodeAscii(s string) ([]uint16, error) {
	out := make([]uint16, 0, len(s)*2)
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 32 || b > 126 {
			return nil, fmt.Errorf("non-printable ASCII byte 0x%02x at offset %d", b, i)
		}
		hi, lo := notation.ByteSymbols(b)
		out = append(out, hi, lo)
	}
	return out, nil
}

// DecodeAscii decodes printable ASCII from two nibbles per byte, high nibble first.
// Rejects odd length (T06-07), non-nibble symbols (T06-06), and bytes outside 32..126.
// <04><01> decodes to "A" (T06-03).
func DecodeAscii(tokens []uint16) (string, error) {
	if len(tokens)%2 != 0 {
		return "", fmt.Errorf("canonical Ascii requires even nibble count, got %d", len(tokens))
	}
	out := make([]byte, len(tokens)/2)
	for i := 0; i < len(tokens); i += 2 {
		hi, lo := tokens[i], tokens[i+1]
		if hi > notation.MaxSymbol {
			return "", fmt.Errorf("canonical Ascii non-nibble symbol %d at index %d", hi, i)
		}
		if lo > notation.MaxSymbol {
			return "", fmt.Errorf("canonical Ascii non-nibble symbol %d at index %d", lo, i+1)
		}
		b := byte(hi<<4 | lo)
		if b < 32 || b > 126 {
			return "", fmt.Errorf("decoded byte 0x%02x outside printable ASCII 32..126", b)
		}
		out[i/2] = b
	}
	return string(out), nil
}

// Preserved pairs a decoded semantic value with its exact original wire spelling
// under a preserving codec descriptor D (Chapter 06: Preserved<T, D>).
// Laws:
//   - Reemit(DecodePreserved(w)) == w for accepted w
//   - Value(DecodePreserved(Encode(x))) == x for valid x
type Preserved[T any] struct {
	value  T
	raw    []uint16
	desc   spec.CodecDescriptor
	intact bool
}

// NewPreserved constructs an intact Preserved<T,D> pairing value with a defensive copy of raw.
func NewPreserved[T any](value T, raw []uint16, desc spec.CodecDescriptor) Preserved[T] {
	return Preserved[T]{
		value:  value,
		raw:    slices.Clone(raw),
		desc:   desc,
		intact: true,
	}
}

// Value returns the decoded semantic value.
func (p Preserved[T]) Value() T { return p.value }

// Descriptor returns the codec descriptor under which the spelling was preserved.
func (p Preserved[T]) Descriptor() spec.CodecDescriptor { return p.desc }

// Intact reports whether the pairing between semantic value and original spelling is intact.
func (p Preserved[T]) Intact() bool { return p.intact }

// Reemit returns a defensive copy of the original token spelling if intact.
func (p Preserved[T]) Reemit() ([]uint16, error) {
	if !p.intact {
		return nil, errors.New("preserved spelling invalidated")
	}
	return slices.Clone(p.raw), nil
}

// DecodePreserved decodes raw tokens with decodeFn and preserves the exact original spelling.
func DecodePreserved[T any](raw []uint16, desc spec.CodecDescriptor, decodeFn func([]uint16) (T, error)) (Preserved[T], error) {
	v, err := decodeFn(raw)
	if err != nil {
		var zero Preserved[T]
		return zero, err
	}
	return NewPreserved(v, raw, desc), nil
}

// EncodeNectereGrammar packs grammar bytes into big-endian uint16 tokens, two bytes per token,
// with a single terminal zero pad byte when len(src) is odd. Rejects interior NUL bytes so
// terminal zero padding is unambiguous.
func EncodeNectereGrammar(src []byte) ([]uint16, error) {
	for i, b := range src {
		if b == 0 {
			return nil, fmt.Errorf("nectere grammar forbids NUL byte at offset %d", i)
		}
	}
	tokens := make([]uint16, 0, (len(src)+1)/2)
	for i := 0; i < len(src); i += 2 {
		hi := uint16(src[i])
		var lo uint16
		if i+1 < len(src) {
			lo = uint16(src[i+1])
		}
		tokens = append(tokens, (hi<<8)|lo)
	}
	return tokens, nil
}

// DecodeNectereGrammar unpacks big-endian uint16 tokens (2 bytes per token) and strips
// an optional single terminal zero pad byte. Rejects non-terminal NUL bytes and double-zero
// trailing tokens.
func DecodeNectereGrammar(tokens []uint16) ([]byte, error) {
	if len(tokens) == 0 {
		return []byte{}, nil
	}
	out := make([]byte, 0, len(tokens)*2)
	for i, tok := range tokens {
		hi := byte(tok >> 8)
		lo := byte(tok & 0xff)
		if hi == 0 {
			return nil, fmt.Errorf("nectere grammar unexpected NUL high byte at token %d", i)
		}
		out = append(out, hi)
		if lo == 0 {
			if i != len(tokens)-1 {
				return nil, fmt.Errorf("nectere grammar unexpected interior NUL low byte at token %d", i)
			}
			// Terminal zero pad: omit from decoded bytes.
			continue
		}
		out = append(out, lo)
	}
	return out, nil
}

// NectereGrammarDescriptor returns the preserving CodecDescriptor for Nectere's packed grammar.
func NectereGrammarDescriptor(maxTokens uint64) spec.CodecDescriptor {
	desc := spec.CodecDescriptor{
		Family:    "nectere_grammar",
		Version:   "1",
		TypeName:  "NectereGrammar",
		Carrier:   "tokens",
		Canonical: false,
		MinUnits:  0,
		MaxUnits:  maxTokens,
	}
	root := spec.CList(
		spec.CText(desc.Family),
		spec.CText(desc.Version),
		spec.CText(desc.Carrier),
		spec.CUint(maxTokens),
	)
	if h, err := spec.DomainHash(spec.DomainCodec, root); err == nil {
		desc.Digest = h
	}
	return desc
}

// DecodePreservedGrammar decodes Nectere packed grammar tokens into Preserved<[]byte, D>.
func DecodePreservedGrammar(tokens []uint16, desc spec.CodecDescriptor) (Preserved[[]byte], error) {
	return DecodePreserved(tokens, desc, DecodeNectereGrammar)
}
