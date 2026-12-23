// Package million defines an opt-in eight-glyph vocabulary over Fari v1.
// It does not change the source grammar or the meanings of existing tokens.
// Pin BundleDigest for the application schema at both ends before sending.
package million

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/WillBeebe/fari/wire/fari4/spelling"
)

const (
	Profile = "fari/million8/v1"
	Count   = 1_000_000
	Lanes   = 8
	bits    = 20
	Size    = Lanes * bits / 8
	Tokens  = 2 * Size
	literal = 8 // <000000>
)

// ID names a glyph in [0, Count). Its meaning belongs to the selected schema.
type ID uint32

// Word is ordered. An all-zero word is valid, so always check returned errors.
type Word [Lanes]ID

// BundleDigest derives the vocabulary pin for stream.NewV1. The lower-case
// schema digest must identify the exact lane order, units, mappings and any
// shared models. Never take the expected pin from an incoming message.
func BundleDigest(schemaDigest string) (string, error) {
	var raw [sha256.Size]byte
	if len(schemaDigest) != 2*len(raw) {
		return "", fmt.Errorf("schema digest must be 64 lower-case hex digits")
	}
	if _, err := hex.Decode(raw[:], []byte(schemaDigest)); err != nil || hex.EncodeToString(raw[:]) != schemaDigest {
		return "", fmt.Errorf("noncanonical schema digest")
	}
	sum := sha256.Sum256(append([]byte(Profile+"\x00"), raw[:]...))
	return hex.EncodeToString(sum[:]), nil
}

// SchemaDigest returns the canonical lower-case hex SHA-256 digest of exact
// application schema bytes. It rejects empty input and the bare carrier Profile
// identifier, which cannot stand in for an application schema.
func SchemaDigest(schema []byte) (string, error) {
	if len(schema) == 0 {
		return "", fmt.Errorf("million: schema bytes must not be empty")
	}
	if string(schema) == Profile {
		return "", fmt.Errorf("million: schema bytes must identify an application schema, not bare profile %q", Profile)
	}
	sum := sha256.Sum256(schema)
	return hex.EncodeToString(sum[:]), nil
}

// BundleDigestForSchema derives the vocabulary pin for stream.NewV1 directly
// from exact application schema bytes. This prevents passing a bare profile
// name where a 64-character schema digest is required, though callers must
// still bind application-level tokenizers or models independently.
func BundleDigestForSchema(schema []byte) (string, error) {
	digest, err := SchemaDigest(schema)
	if err != nil {
		return "", err
	}
	return BundleDigest(digest)
}

// Validate rejects reserved values. Check wider integers before converting to ID.
func (w Word) Validate() error {
	for i, id := range w {
		if id >= Count {
			return fmt.Errorf("million glyph %d at position %d outside 0..999999", id, i)
		}
	}
	return nil
}

// Pack concatenates eight unsigned 20-bit IDs, most significant bit first.
func (w Word) Pack() ([Size]byte, error) {
	var dst [Size]byte
	if err := w.Validate(); err != nil {
		return dst, err
	}
	var acc uint32
	var n, j int
	for _, id := range w {
		acc = acc<<bits | uint32(id)
		n += bits
		for n >= 8 {
			n -= 8
			dst[j] = byte(acc >> n)
			j++
		}
	}
	return dst, nil
}

// Unpack consumes exactly one word. No reserved IDs or trailing bytes are allowed.
func Unpack(data []byte) (Word, error) {
	var w Word
	if len(data) != Size {
		return w, fmt.Errorf("million word needs %d bytes, got %d", Size, len(data))
	}
	var acc uint32
	var n, j int
	for _, b := range data {
		acc = acc<<8 | uint32(b)
		n += 8
		if n >= bits {
			n -= bits
			w[j] = ID((acc >> n) & ((1 << bits) - 1))
			j++
		}
	}
	if err := w.Validate(); err != nil {
		return Word{}, err
	}
	return w, nil
}

// Spell writes eight adjacent six-digit decimal glyphs for the million reader.
func (w Word) Spell() (string, error) {
	if err := w.Validate(); err != nil {
		return "", err
	}
	var buf [literal * Lanes]byte
	for i, v := range w {
		off := i * literal
		buf[off], buf[off+literal-1] = '<', '>'
		for k := literal - 2; k > 0; k-- {
			buf[off+k] = '0' + byte(v%10)
			v /= 10
		}
	}
	return string(buf[:]), nil
}

// Parse accepts only the exact ASCII spelling emitted by Spell.
func Parse(text string) (Word, error) {
	var w Word
	if len(text) != literal*Lanes {
		return w, fmt.Errorf("million spelling requires eight <000000> glyphs")
	}
	for i := range w {
		off := literal * i
		if text[off] != '<' || text[off+literal-1] != '>' {
			return Word{}, fmt.Errorf("invalid delimiters at position %d", i)
		}
		for j := 1; j < literal-1; j++ {
			digit := text[off+j] - '0'
			if digit > 9 {
				return Word{}, fmt.Errorf("invalid digit at byte %d", off+j)
			}
			w[i] = w[i]*10 + ID(digit)
		}
	}
	return w, nil
}

// ToTokens uses the stock high-nibble-first carrier. It never casts IDs to uint16.
func (w Word) ToTokens() ([]uint16, error) {
	b, err := w.Pack()
	if err != nil {
		return nil, err
	}
	return spelling.BytesToNibbles(b[:]), nil
}

// FromTokens decodes one complete application payload from a verified frame.
// Call only after checking the pinned profile, frame kind and application context.
func FromTokens(tokens []uint16) (Word, error) {
	if len(tokens) != Tokens {
		return Word{}, fmt.Errorf("million word needs %d nibbles, got %d", Tokens, len(tokens))
	}
	raw, err := spelling.NibblesToBytes(tokens)
	if err != nil {
		return Word{}, err
	}
	return Unpack(raw)
}
