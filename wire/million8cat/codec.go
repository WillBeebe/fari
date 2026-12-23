// Package million8cat defines the stdlib-only Million8 codec, byte-window
// framing, strict JSON observation record codecs, and the immutable catena8_v1
// observation schema catalog.
//
// This package intentionally imports only the Go standard library so it can be
// embedded across compiler, runtime, and offline verification tools without
// pulling external or sibling wire dependencies.
package million8cat

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

const (
	Profile             = "fari/million8/v1"
	CatalogID           = "catena8_v1"
	Count               = 1_000_000
	MaxID               = 999_999
	Lanes               = 8
	WordBytes           = 20
	LiteralBytes        = 64
	MaxWindowWords      = 144
	MaxWindowIDs        = 1152
	MaxTextWindowTokens = 1151
	ByteCodecName       = "cogitamus-byte-codec/v1"

	idBits        = 20
	idMask        = (1 << idBits) - 1
	literalPerID  = 8 // "<000000>"
	byteCodecSalt = "cogitamus-text-codec/v1\x00" + Profile + "\x00" + ByteCodecName + "\x00256"
)

// ID names a single Million8 glyph in [0, Count).
type ID uint32

// Word is an ordered 8-lane Million8 word. An all-zero Word is valid, so
// callers must always check returned errors.
type Word [Lanes]ID

var byteCodecPin string

func init() {
	sum := sha256.Sum256([]byte(byteCodecSalt))
	byteCodecPin = hex.EncodeToString(sum[:])
}

// Valid reports whether id is in the legal range [0, MaxID].
func (id ID) Valid() bool {
	return id < Count
}

// Validate rejects any lane outside [0, MaxID].
func (w Word) Validate() error {
	for i, id := range w {
		if !id.Valid() {
			return fmt.Errorf("million8cat: glyph %d at lane %d outside 0..%d", id, i, MaxID)
		}
	}
	return nil
}

// Pack encodes eight unsigned 20-bit IDs, most significant bit first, into 20 bytes.
func (w Word) Pack() ([WordBytes]byte, error) {
	var dst [WordBytes]byte
	if err := w.Validate(); err != nil {
		return dst, err
	}
	var acc uint32
	var n, j int
	for _, id := range w {
		acc = (acc << idBits) | uint32(id)
		n += idBits
		for n >= 8 {
			n -= 8
			dst[j] = byte(acc >> n)
			j++
		}
	}
	return dst, nil
}

// Pack encodes a single Word into 20 bytes.
func Pack(w Word) ([WordBytes]byte, error) {
	return w.Pack()
}

// Unpack decodes exactly one 20-byte MSB-first Million8 word. Reserved IDs
// (>= 1,000,000) and wrong lengths are rejected.
func Unpack(data []byte) (Word, error) {
	var w Word
	if len(data) != WordBytes {
		return w, fmt.Errorf("million8cat: word needs %d bytes, got %d", WordBytes, len(data))
	}
	var acc uint32
	var n, j int
	for _, b := range data {
		acc = (acc << 8) | uint32(b)
		n += 8
		if n >= idBits {
			n -= idBits
			w[j] = ID((acc >> n) & idMask)
			j++
		}
	}
	if err := w.Validate(); err != nil {
		return Word{}, err
	}
	return w, nil
}

// PackWords validates and packs a sequence of words into len(words)*20 bytes.
func PackWords(words []Word) ([]byte, error) {
	out := make([]byte, len(words)*WordBytes)
	for i, w := range words {
		packed, err := w.Pack()
		if err != nil {
			return nil, fmt.Errorf("million8cat: word %d: %w", i, err)
		}
		copy(out[i*WordBytes:], packed[:])
	}
	return out, nil
}

// UnpackWords unpacks a byte slice whose length is a multiple of 20 bytes,
// validating every decoded word.
func UnpackWords(data []byte) ([]Word, error) {
	if len(data)%WordBytes != 0 {
		return nil, fmt.Errorf("million8cat: packed words length %d not a multiple of %d", len(data), WordBytes)
	}
	n := len(data) / WordBytes
	out := make([]Word, n)
	for i := range n {
		w, err := Unpack(data[i*WordBytes : (i+1)*WordBytes])
		if err != nil {
			return nil, fmt.Errorf("million8cat: word %d: %w", i, err)
		}
		out[i] = w
	}
	return out, nil
}

// Spell formats eight adjacent 6-digit zero-padded ASCII glyphs (<000000>...).
func (w Word) Spell() (string, error) {
	if err := w.Validate(); err != nil {
		return "", err
	}
	var buf [LiteralBytes]byte
	for i, v := range w {
		off := i * literalPerID
		buf[off] = '<'
		buf[off+literalPerID-1] = '>'
		for k := literalPerID - 2; k > 0; k-- {
			buf[off+k] = '0' + byte(v%10)
			v /= 10
		}
	}
	return string(buf[:]), nil
}

// Spell formats a single Word as 64 ASCII bytes.
func Spell(w Word) (string, error) {
	return w.Spell()
}

// Parse accepts only the exact 64-byte ASCII spelling produced by Spell.
func Parse(text string) (Word, error) {
	var w Word
	if len(text) != LiteralBytes {
		return w, fmt.Errorf("million8cat: spelling requires %d ASCII bytes (<000000>x8), got %d", LiteralBytes, len(text))
	}
	for i := range w {
		off := i * literalPerID
		if text[off] != '<' || text[off+literalPerID-1] != '>' {
			return Word{}, fmt.Errorf("million8cat: invalid delimiters at lane %d", i)
		}
		var v ID
		for j := 1; j < literalPerID-1; j++ {
			c := text[off+j]
			if c < '0' || c > '9' {
				return Word{}, fmt.Errorf("million8cat: invalid digit at byte %d", off+j)
			}
			v = v*10 + ID(c-'0')
		}
		w[i] = v
	}
	return w, nil
}

// BundleDigest derives the vocabulary pin sha256(Profile + "\x00" + raw32) from
// a strict 64-character lower-case hexadecimal SHA-256 schema digest.
func BundleDigest(schemaDigest string) (string, error) {
	var raw [sha256.Size]byte
	if len(schemaDigest) != 2*sha256.Size {
		return "", fmt.Errorf("million8cat: schema digest must be 64 lower-case hex digits")
	}
	if _, err := hex.Decode(raw[:], []byte(schemaDigest)); err != nil || hex.EncodeToString(raw[:]) != schemaDigest {
		return "", fmt.Errorf("million8cat: noncanonical schema digest")
	}
	return bundleDigestFromRaw(raw), nil
}

// BundleDigestOf computes the vocabulary pin directly from canonical schema bytes.
func BundleDigestOf(schemaBytes []byte) string {
	return bundleDigestFromRaw(sha256.Sum256(schemaBytes))
}

func bundleDigestFromRaw(raw [sha256.Size]byte) string {
	payload := make([]byte, 0, len(Profile)+1+sha256.Size)
	payload = append(payload, Profile...)
	payload = append(payload, 0)
	payload = append(payload, raw[:]...)
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// ByteCodecPin returns the canonical SHA-256 pin for the cogitamus-byte-codec/v1
// text-window carrier under fari/million8/v1.
func ByteCodecPin() string {
	return byteCodecPin
}
