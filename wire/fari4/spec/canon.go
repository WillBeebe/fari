package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec/internal/specw5"
)

// Domain separators for Fari 4 identity hashes (Chapter 09).
const (
	DomainTypes     = "fari/types/1"
	DomainInterface = "fari/interface/1"
	DomainCodec     = "fari/codec/1"
	DomainProof     = "fari/proof/1"
)

// Canonical tree node forms (Chapter 09).
const (
	CanonText uint8 = 0
	CanonUint uint8 = 1
	CanonList uint8 = 2
)

// CanonNode is one node of the length-prefixed canonical identity tree.
type CanonNode struct {
	Form     uint8
	Text     string
	Uint     uint64
	BigUint  *big.Int // optional magnitude when exceeding uint64 (encoded as minimal LEB128)
	Children []CanonNode
}

// CText constructs a UTF-8 text canonical node.
func CText(s string) CanonNode { return CanonNode{Form: CanonText, Text: s} }

// CUint constructs an unsigned integer canonical node.
func CUint(v uint64) CanonNode { return CanonNode{Form: CanonUint, Uint: v} }

// CInt constructs a signed integer node as [sign, magnitude] without negative zero.
// sign is 0 for nonnegative and 1 for negative.
func CInt(v int64) CanonNode {
	if v < 0 {
		// Handle math.MinInt64 without overflow.
		mag := uint64(-(v + 1)) + 1
		return CList(CUint(1), CUint(mag))
	}
	return CList(CUint(0), CUint(uint64(v)))
}

// CBigInt constructs a signed arbitrary-precision integer node as [sign, magnitude] without -0.
func CBigInt(v *big.Int) CanonNode {
	if v == nil || v.Sign() == 0 {
		return CList(CUint(0), CUint(0))
	}
	sign := uint64(0)
	mag := new(big.Int).Abs(v)
	if v.Sign() < 0 {
		sign = 1
	}
	if mag.IsUint64() {
		return CList(CUint(sign), CUint(mag.Uint64()))
	}
	return CList(CUint(sign), CanonNode{Form: CanonUint, BigUint: mag})
}

// CList constructs a list canonical node.
func CList(children ...CanonNode) CanonNode { return CanonNode{Form: CanonList, Children: children} }

// CMapEntry is one key/value pair for CMap.
type CMapEntry struct {
	Key string
	Val CanonNode
}

// CMap constructs a canonical record list sorted by UTF-8 key bytes, rejecting duplicates.
func CMap(entries []CMapEntry) (CanonNode, error) {
	cp := make([]CMapEntry, len(entries))
	copy(cp, entries)
	sort.Slice(cp, func(i, j int) bool { return cp[i].Key < cp[j].Key })
	children := make([]CanonNode, len(cp))
	for i, e := range cp {
		if i > 0 && e.Key == cp[i-1].Key {
			return CanonNode{}, fmt.Errorf("duplicate canonical map key %q", e.Key)
		}
		if !utf8.ValidString(e.Key) {
			return CanonNode{}, fmt.Errorf("invalid UTF-8 canonical map key")
		}
		children[i] = CList(CText(e.Key), e.Val)
	}
	return CList(children...), nil
}

// AppendMinimalUvarint appends a minimal unsigned base-128 little-endian integer.
func AppendMinimalUvarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

// AppendMinimalBigUint appends a minimal unsigned LEB128 representation of a nonnegative big.Int.
func AppendMinimalBigUint(dst []byte, v *big.Int) []byte {
	if v == nil || v.Sign() == 0 {
		return append(dst, 0)
	}
	if v.IsUint64() {
		return AppendMinimalUvarint(dst, v.Uint64())
	}
	rem := new(big.Int).Set(v)
	mask := big.NewInt(0x7f)
	chunk := new(big.Int)
	for rem.Sign() > 0 {
		chunk.And(rem, mask)
		b := byte(chunk.Uint64())
		rem.Rsh(rem, 7)
		if rem.Sign() > 0 {
			b |= 0x80
		}
		dst = append(dst, b)
	}
	return dst
}

// DecodeMinimalUvarint decodes a minimal unsigned LEB128 uint64, rejecting non-minimal
// encodings (such as 0x81 0x00), truncation, and overflow past 64 bits.
func DecodeMinimalUvarint(src []byte) (uint64, int, error) {
	// Quote canon.go:135-137 (5f8549f): index 10 always overflows a uint64 uvarint,
	// so passing at most 11 bytes preserves exact 5f8549f overflow/minimal/truncation semantics.
	bound := src
	if len(bound) > 11 {
		bound = bound[:11]
	}
	res, err := specw5.TryDecodeMinimalUvarint(bound)
	if err != nil {
		return 0, 0, err
	}
	switch res.Status {
	case 0:
		return res.Val, int(res.Consumed), nil
	case 1:
		return 0, 0, errors.New("uvarint overflow")
	case 2:
		return 0, 0, errors.New("non-minimal uvarint encoding")
	default:
		return 0, 0, errors.New("truncated uvarint")
	}
}

// Encode serializes n as minimal-varint-length followed by [form byte | body].
func (n CanonNode) Encode() ([]byte, error) {
	var payload []byte
	switch n.Form {
	case CanonText:
		if !utf8.ValidString(n.Text) {
			return nil, errors.New("invalid UTF-8 in canonical text node")
		}
		payload = make([]byte, 1+len(n.Text))
		payload[0] = CanonText
		copy(payload[1:], n.Text)
	case CanonUint:
		payload = append(payload, CanonUint)
		if n.BigUint != nil {
			if n.BigUint.Sign() < 0 {
				return nil, errors.New("negative BigUint in canonical uint node")
			}
			payload = AppendMinimalBigUint(payload, n.BigUint)
		} else {
			payload = AppendMinimalUvarint(payload, n.Uint)
		}
	case CanonList:
		payload = append(payload, CanonList)
		for _, ch := range n.Children {
			enc, err := ch.Encode()
			if err != nil {
				return nil, err
			}
			payload = append(payload, enc...)
		}
	default:
		return nil, fmt.Errorf("unknown canonical node form %d", n.Form)
	}
	out := AppendMinimalUvarint(nil, uint64(len(payload)))
	out = append(out, payload...)
	return out, nil
}

// DomainPreimage builds ASCII domain || 0x00 || encoded canonical tree.
func DomainPreimage(domain string, root CanonNode) ([]byte, error) {
	for i := 0; i < len(domain); i++ {
		if domain[i] == 0 || domain[i] >= 0x80 {
			return nil, fmt.Errorf("domain must be non-NUL ASCII: %q", domain)
		}
	}
	body, err := root.Encode()
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(domain)+1+len(body))
	out = append(out, domain...)
	out = append(out, 0)
	out = append(out, body...)
	return out, nil
}

// DomainHash returns the lowercase hex SHA-256 of DomainPreimage(domain, root).
func DomainHash(domain string, root CanonNode) (string, error) {
	pre, err := DomainPreimage(domain, root)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(pre)
	return hex.EncodeToString(sum[:]), nil
}
