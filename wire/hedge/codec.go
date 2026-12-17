package hedge

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"github.com/WillBeebe/fari/wire/limits"
)

const (
	// MaxInlineBytes is the largest payload carried directly inside a single
	// fari/stream/v1 frame alongside the 1-byte tag:
	// (1 + 2047) bytes * 2 nibbles/byte = 4096 = limits.V1.FrameSymbols.
	MaxInlineBytes = 2047

	// FrameTagInline marks a frame carrying raw payload bytes directly.
	FrameTagInline byte = 0x00
	// FrameTagDigest marks a frame carrying a 32-byte SHA-256 commitment to a
	// payload larger than MaxInlineBytes.
	FrameTagDigest byte = 0x01
)

// EncodeFrame encodes payload into the 16-symbol nibble alphabet (0..15) for
// transport over fari/stream/v1. Payloads <= MaxInlineBytes carry FrameTagInline
// followed by raw bytes; larger payloads carry FrameTagDigest followed by the
// 32-byte SHA-256 digest of payload.
func EncodeFrame(payload []byte) ([]uint16, error) {
	var raw []byte
	if len(payload) <= MaxInlineBytes {
		raw = make([]byte, 1+len(payload))
		raw[0] = FrameTagInline
		copy(raw[1:], payload)
	} else {
		sum := sha256.Sum256(payload)
		raw = make([]byte, 1+sha256.Size)
		raw[0] = FrameTagDigest
		copy(raw[1:], sum[:])
	}
	return bytesToNibbles(raw), nil
}

// DecodeFrameHeader validates a nibble frame and extracts either inline bytes
// (for FrameTagInline) or a 32-byte SHA-256 digest (for FrameTagDigest).
func DecodeFrameHeader(tokens []uint16) (tag byte, inline []byte, digest [sha256.Size]byte, err error) {
	if len(tokens) < 2 || len(tokens)%2 != 0 || len(tokens) > limits.V1.FrameSymbols {
		return 0, nil, digest, fmt.Errorf("invalid nibble frame length %d", len(tokens))
	}
	raw := make([]byte, len(tokens)/2)
	for i := range raw {
		hi := tokens[2*i]
		lo := tokens[2*i+1]
		if hi > 15 || lo > 15 {
			return 0, nil, digest, fmt.Errorf("frame symbol out of 0..15 range at %d", 2*i)
		}
		raw[i] = byte(hi<<4 | lo)
	}
	switch raw[0] {
	case FrameTagInline:
		return FrameTagInline, raw[1:], digest, nil
	case FrameTagDigest:
		if len(raw) != 1+sha256.Size {
			return 0, nil, digest, fmt.Errorf("invalid digest frame byte length %d", len(raw))
		}
		copy(digest[:], raw[1:])
		return FrameTagDigest, nil, digest, nil
	default:
		return 0, nil, digest, fmt.Errorf("unsupported frame tag 0x%02x", raw[0])
	}
}

// DecodeInlineFrame decodes a FrameTagInline nibble frame into a fresh byte slice.
// It rejects FrameTagDigest frames because their payload resides out of band.
func DecodeInlineFrame(tokens []uint16) ([]byte, error) {
	tag, inline, _, err := DecodeFrameHeader(tokens)
	if err != nil {
		return nil, err
	}
	if tag != FrameTagInline {
		return nil, errors.New("expected inline frame, got digest commitment")
	}
	return slices.Clone(inline), nil
}

// VerifyFramePayload validates tokens against expected on either endpoint of a
// fari/stream/v1 exchange. Inline frames require exact byte equality with
// expected; digest frames require len(expected) > MaxInlineBytes and an exact
// SHA-256 digest match.
func VerifyFramePayload(tokens []uint16, expected []byte) ([]byte, error) {
	tag, inline, digest, err := DecodeFrameHeader(tokens)
	if err != nil {
		return nil, err
	}
	switch tag {
	case FrameTagInline:
		if !bytes.Equal(inline, expected) {
			return nil, errors.New("inline frame payload mismatch")
		}
		return slices.Clone(inline), nil
	case FrameTagDigest:
		if len(expected) <= MaxInlineBytes {
			return nil, fmt.Errorf("digest commitment requires payload > %d bytes, got %d", MaxInlineBytes, len(expected))
		}
		if sha256.Sum256(expected) != digest {
			return nil, errors.New("digest commitment payload mismatch")
		}
		return slices.Clone(expected), nil
	default:
		return nil, fmt.Errorf("unsupported frame tag 0x%02x", tag)
	}
}

func bytesToNibbles(raw []byte) []uint16 {
	tokens := make([]uint16, 2*len(raw))
	for i, b := range raw {
		tokens[2*i] = uint16(b >> 4)
		tokens[2*i+1] = uint16(b & 0x0f)
	}
	return tokens
}
