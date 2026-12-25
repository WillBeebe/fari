package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"math/bits"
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

func uvarintLen(v uint64) int {
	if v == 0 {
		return 1
	}
	return (bits.Len64(v) + 6) / 7
}

func bigUintLen(v *big.Int) int {
	if v == nil || v.Sign() == 0 {
		return 1
	}
	return (v.BitLen() + 6) / 7
}

// AppendMinimalBigUint appends a minimal unsigned LEB128 representation of a nonnegative big.Int.
func AppendMinimalBigUint(dst []byte, v *big.Int) []byte {
	if v == nil || v.Sign() == 0 {
		return append(dst, 0)
	}
	if v.IsUint64() {
		return AppendMinimalUvarint(dst, v.Uint64())
	}
	words := v.Bits()
	totalBits := v.BitLen()
	for bit := 0; bit < totalBits; bit += 7 {
		wi := bit / bits.UintSize
		bo := uint(bit % bits.UintSize)
		chunk := uint64(words[wi] >> bo)
		if bo > bits.UintSize-7 && wi+1 < len(words) {
			chunk |= uint64(words[wi+1]) << (bits.UintSize - bo)
		}
		b := byte(chunk & 0x7f)
		if bit+7 < totalBits {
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

func (n CanonNode) encodedLen(listSizes []int) (int, []int, error) {
	var pLen int
	switch n.Form {
	case CanonText:
		if !utf8.ValidString(n.Text) {
			return 0, listSizes, errors.New("invalid UTF-8 in canonical text node")
		}
		pLen = 1 + len(n.Text)
	case CanonUint:
		if n.BigUint != nil {
			if n.BigUint.Sign() < 0 {
				return 0, listSizes, errors.New("negative BigUint in canonical uint node")
			}
			pLen = 1 + bigUintLen(n.BigUint)
		} else {
			pLen = 1 + uvarintLen(n.Uint)
		}
	case CanonList:
		idx := len(listSizes)
		listSizes = append(listSizes, 0)
		pLen = 1
		for _, ch := range n.Children {
			var cl int
			var err error
			cl, listSizes, err = ch.encodedLen(listSizes)
			if err != nil {
				return 0, listSizes, err
			}
			pLen += cl
		}
		listSizes[idx] = pLen
	default:
		return 0, listSizes, fmt.Errorf("unknown canonical node form %d", n.Form)
	}
	return uvarintLen(uint64(pLen)) + pLen, listSizes, nil
}

func (n CanonNode) appendEncoded(dst []byte, listSizes []int, idx int) ([]byte, int) {
	switch n.Form {
	case CanonText:
		dst = AppendMinimalUvarint(dst, uint64(1+len(n.Text)))
		dst = append(dst, CanonText)
		return append(dst, n.Text...), idx
	case CanonUint:
		if n.BigUint != nil {
			dst = AppendMinimalUvarint(dst, uint64(1+bigUintLen(n.BigUint)))
			dst = append(dst, CanonUint)
			return AppendMinimalBigUint(dst, n.BigUint), idx
		}
		dst = AppendMinimalUvarint(dst, uint64(1+uvarintLen(n.Uint)))
		dst = append(dst, CanonUint)
		return AppendMinimalUvarint(dst, n.Uint), idx
	case CanonList:
		pLen := listSizes[idx]
		idx++
		dst = AppendMinimalUvarint(dst, uint64(pLen))
		dst = append(dst, CanonList)
		for _, ch := range n.Children {
			dst, idx = ch.appendEncoded(dst, listSizes, idx)
		}
		return dst, idx
	}
	return dst, idx
}

type canonHashWriter struct {
	h   hash.Hash
	buf [256]byte
	n   int
}

func (w *canonHashWriter) flush() {
	if w.n > 0 {
		_, _ = w.h.Write(w.buf[:w.n])
		w.n = 0
	}
}

func (w *canonHashWriter) writeByte(b byte) {
	if w.n == len(w.buf) {
		w.flush()
	}
	w.buf[w.n] = b
	w.n++
}

func (w *canonHashWriter) writeString(s string) {
	for len(s) > 0 {
		if w.n == len(w.buf) {
			w.flush()
		}
		copied := copy(w.buf[w.n:], s)
		w.n += copied
		s = s[copied:]
	}
}

func (w *canonHashWriter) writeUvarint(v uint64) {
	if len(w.buf)-w.n < 10 {
		w.flush()
	}
	for v >= 0x80 {
		w.buf[w.n] = byte(v) | 0x80
		w.n++
		v >>= 7
	}
	w.buf[w.n] = byte(v)
	w.n++
}

func (w *canonHashWriter) writeBigUint(v *big.Int) {
	if v == nil || v.Sign() == 0 {
		w.writeByte(0)
		return
	}
	if v.IsUint64() {
		w.writeUvarint(v.Uint64())
		return
	}
	words := v.Bits()
	totalBits := v.BitLen()
	for bit := 0; bit < totalBits; bit += 7 {
		wi := bit / bits.UintSize
		bo := uint(bit % bits.UintSize)
		chunk := uint64(words[wi] >> bo)
		if bo > bits.UintSize-7 && wi+1 < len(words) {
			chunk |= uint64(words[wi+1]) << (bits.UintSize - bo)
		}
		b := byte(chunk & 0x7f)
		if bit+7 < totalBits {
			b |= 0x80
		}
		w.writeByte(b)
	}
}

func (n CanonNode) writeEncoded(w *canonHashWriter, listSizes []int, idx int) int {
	switch n.Form {
	case CanonText:
		w.writeUvarint(uint64(1 + len(n.Text)))
		w.writeByte(CanonText)
		w.writeString(n.Text)
	case CanonUint:
		if n.BigUint != nil {
			w.writeUvarint(uint64(1 + bigUintLen(n.BigUint)))
			w.writeByte(CanonUint)
			w.writeBigUint(n.BigUint)
			return idx
		}
		w.writeUvarint(uint64(1 + uvarintLen(n.Uint)))
		w.writeByte(CanonUint)
		w.writeUvarint(n.Uint)
	case CanonList:
		pLen := listSizes[idx]
		idx++
		w.writeUvarint(uint64(pLen))
		w.writeByte(CanonList)
		for _, ch := range n.Children {
			idx = ch.writeEncoded(w, listSizes, idx)
		}
	}
	return idx
}

func validateDomain(domain string) error {
	for i := 0; i < len(domain); i++ {
		if domain[i] == 0 || domain[i] >= 0x80 {
			return fmt.Errorf("domain must be non-NUL ASCII: %q", domain)
		}
	}
	return nil
}

// Encode serializes n as minimal-varint-length followed by [form byte | body].
func (n CanonNode) Encode() ([]byte, error) {
	var sizeBuf [64]int
	total, sizes, err := n.encodedLen(sizeBuf[:0])
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, total)
	out, _ = n.appendEncoded(out, sizes, 0)
	return out, nil
}

// DomainPreimage builds ASCII domain || 0x00 || encoded canonical tree.
func DomainPreimage(domain string, root CanonNode) ([]byte, error) {
	if err := validateDomain(domain); err != nil {
		return nil, err
	}
	var sizeBuf [64]int
	bodyLen, sizes, err := root.encodedLen(sizeBuf[:0])
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(domain)+1+bodyLen)
	out = append(out, domain...)
	out = append(out, 0)
	out, _ = root.appendEncoded(out, sizes, 0)
	return out, nil
}

// DomainHash returns the lowercase hex SHA-256 of DomainPreimage(domain, root).
func DomainHash(domain string, root CanonNode) (string, error) {
	if err := validateDomain(domain); err != nil {
		return "", err
	}
	var sizeBuf [64]int
	bodyLen, sizes, err := root.encodedLen(sizeBuf[:0])
	if err != nil {
		return "", err
	}
	if len(domain)+1+bodyLen <= 512 {
		var stackBuf [512]byte
		pre := append(stackBuf[:0], domain...)
		pre = append(pre, 0)
		pre, _ = root.appendEncoded(pre, sizes, 0)
		sum := sha256.Sum256(pre)
		return hex.EncodeToString(sum[:]), nil
	}
	return domainHashStreaming(domain, root, sizes), nil
}

func domainHashStreaming(domain string, root CanonNode, sizes []int) string {
	w := canonHashWriter{h: sha256.New()}
	w.writeString(domain)
	w.writeByte(0)
	root.writeEncoded(&w, sizes, 0)
	w.flush()
	var sum [sha256.Size]byte
	w.h.Sum(sum[:0])
	return hex.EncodeToString(sum[:])
}
