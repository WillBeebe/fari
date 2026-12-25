package spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"
	"unicode/utf8"
)

func refEncodeUvarint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

func refEncodeBigUint(v *big.Int) []byte {
	if v == nil || v.Sign() == 0 {
		return []byte{0}
	}
	rem := new(big.Int).Set(v)
	mask := big.NewInt(0x7f)
	chunk := new(big.Int)
	var out []byte
	for rem.Sign() > 0 {
		chunk.And(rem, mask)
		b := byte(chunk.Uint64())
		rem.Rsh(rem, 7)
		if rem.Sign() > 0 {
			b |= 0x80
		}
		out = append(out, b)
	}
	return out
}

func refEncodeNode(n CanonNode) ([]byte, error) {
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
			payload = append(payload, refEncodeBigUint(n.BigUint)...)
		} else {
			payload = append(payload, refEncodeUvarint(n.Uint)...)
		}
	case CanonList:
		payload = append(payload, CanonList)
		for _, ch := range n.Children {
			enc, err := refEncodeNode(ch)
			if err != nil {
				return nil, err
			}
			payload = append(payload, enc...)
		}
	default:
		return nil, fmt.Errorf("unknown canonical node form %d", n.Form)
	}
	out := refEncodeUvarint(uint64(len(payload)))
	return append(out, payload...), nil
}

func TestCanonEncodeAndDomainParity(t *testing.T) {
	big64 := new(big.Int).Lsh(big.NewInt(1), 64)
	big70 := new(big.Int).Lsh(big.NewInt(1), 70)
	big130 := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 130), big.NewInt(123456789))
	bigZero := big.NewInt(0)

	// Build a deeply nested list (>64 list nodes) to exercise slice growth past the stack [64]int buffer.
	deep := CText("leaf")
	for i := 0; i < 80; i++ {
		deep = CList(CUint(uint64(i)), deep)
	}

	// Build a large node (>512 bytes) to exercise the streaming sha256 path in DomainHash.
	largeText := strings.Repeat("abcdefghij", 100) // 1000 bytes
	large := CList(CText(largeText), CanonNode{Form: CanonUint, BigUint: big130}, deep)

	cases := []struct {
		name string
		node CanonNode
	}{
		{"empty_text", CText("")},
		{"ascii_text", CText("hello")},
		{"utf8_text", CText("café-🚀-日本語")},
		{"uint_0", CUint(0)},
		{"uint_127", CUint(127)},
		{"uint_128", CUint(128)},
		{"uint_16383", CUint(16383)},
		{"uint_16384", CUint(16384)},
		{"uint_max", CUint(math.MaxUint64)},
		{"big_zero", CanonNode{Form: CanonUint, BigUint: bigZero}},
		{"big_small", CanonNode{Form: CanonUint, BigUint: big.NewInt(300)}},
		{"big_2p64", CanonNode{Form: CanonUint, BigUint: big64}},
		{"big_2p70", CanonNode{Form: CanonUint, BigUint: big70}},
		{"big_2p130", CanonNode{Form: CanonUint, BigUint: big130}},
		{"empty_list", CList()},
		{"mixed_list", CList(CText(""), CUint(0x3fff), CInt(-1), CInt(math.MinInt64), CBigInt(new(big.Int).Neg(big130)))},
		{"multi_byte_payload_len", CText(strings.Repeat("x", 200))},
		{"deep_nested", deep},
		{"large_streaming", large},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, err := refEncodeNode(tc.node)
			if err != nil {
				t.Fatalf("refEncodeNode failed: %v", err)
			}
			got, err := tc.node.Encode()
			if err != nil {
				t.Fatalf("Encode failed: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("Encode mismatch: got %x, want %x", got, want)
			}

			for _, domain := range []string{"", DomainTypes, DomainProof} {
				pre, err := DomainPreimage(domain, tc.node)
				if err != nil {
					t.Fatalf("DomainPreimage(%q) failed: %v", domain, err)
				}
				wantPre := append(append([]byte(domain), 0), want...)
				if !bytes.Equal(pre, wantPre) {
					t.Fatalf("DomainPreimage(%q) mismatch", domain)
				}
				sum := sha256.Sum256(wantPre)
				wantHash := hex.EncodeToString(sum[:])
				gotHash, err := DomainHash(domain, tc.node)
				if err != nil {
					t.Fatalf("DomainHash(%q) failed: %v", domain, err)
				}
				if gotHash != wantHash {
					t.Fatalf("DomainHash(%q) = %s, want %s", domain, gotHash, wantHash)
				}
			}
		})
	}
}

func TestCanonEncodeErrors(t *testing.T) {
	badNodes := []struct {
		name string
		node CanonNode
	}{
		{"invalid_utf8", CText(string([]byte{0xff, 0xfe}))},
		{"nested_invalid_utf8", CList(CText("ok"), CText("\x80"))},
		{"negative_biguint", CanonNode{Form: CanonUint, BigUint: big.NewInt(-1)}},
		{"unknown_form", CanonNode{Form: 99}},
		{"nested_unknown_form", CList(CanonNode{Form: 3})},
	}
	for _, tc := range badNodes {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.node.Encode(); err == nil {
				t.Fatalf("Encode expected error")
			}
			if _, err := DomainPreimage(DomainTypes, tc.node); err == nil {
				t.Fatalf("DomainPreimage expected error")
			}
			if _, err := DomainHash(DomainTypes, tc.node); err == nil {
				t.Fatalf("DomainHash expected error")
			}
		})
	}
	for _, badDomain := range []string{"bad\x00domain", "bad\x80domain"} {
		if _, err := DomainPreimage(badDomain, CText("x")); err == nil {
			t.Fatalf("DomainPreimage(%q) expected error", badDomain)
		}
		if _, err := DomainHash(badDomain, CText("x")); err == nil {
			t.Fatalf("DomainHash(%q) expected error", badDomain)
		}
	}
}

func TestCanonEncodeSingleAlloc(t *testing.T) {
	node := CList(CText("proof_obligation"), CList(CList(CText("con_leq"), CUint(0), CUint(64))), CText("ok"))
	allocs := testing.AllocsPerRun(100, func() {
		if _, err := node.Encode(); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 1 {
		t.Fatalf("expected <=1 alloc for Encode, got %v", allocs)
	}
	preAllocs := testing.AllocsPerRun(100, func() {
		if _, err := DomainPreimage(DomainProof, node); err != nil {
			t.Fatal(err)
		}
	})
	if preAllocs > 1 {
		t.Fatalf("expected <=1 alloc for DomainPreimage, got %v", preAllocs)
	}
	pre, err := DomainPreimage(DomainProof, node)
	if err != nil {
		t.Fatal(err)
	}
	baseHashAllocs := testing.AllocsPerRun(100, func() {
		sum := sha256.Sum256(pre)
		_ = hex.EncodeToString(sum[:])
	})
	hashAllocs := testing.AllocsPerRun(100, func() {
		if _, err := DomainHash(DomainProof, node); err != nil {
			t.Fatal(err)
		}
	})
	if hashAllocs > baseHashAllocs {
		t.Fatalf("expected <=%v allocs for small DomainHash (baseline sha256+hex), got %v", baseHashAllocs, hashAllocs)
	}
}
