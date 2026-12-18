package spec

import (
	"bytes"
	"math/big"
	"testing"
)

func TestNatExprNormalization(t *testing.T) {
	n := NatVar("N")
	lhs := n.Scale(big.NewInt(2)).Add(NatConst(3))
	rhs := n.Add(NatConst(3)).Add(n)
	if !lhs.Equal(rhs) {
		t.Fatalf("expected 2*N+3 == N+3+N, got %s vs %s", lhs, rhs)
	}
	if _, ok := NatVar("N").MulAffine(NatVar("M")); ok {
		t.Fatal("expected N*M to be rejected by MulAffine")
	}
	bigC := new(big.Int).Lsh(big.NewInt(1), 257)
	if NatBig(bigC).CheckCoeffBits(DefaultMaxCoeffBits) {
		t.Fatal("expected 257-bit coeff to fail 256-bit cap")
	}
}

func TestDimGroup(t *testing.T) {
	ms := DimBase(DimBaseMS)
	if !ms.Div(ms).IsOne() {
		t.Fatal("ms/ms should be One")
	}
	if ms.Equal(DimBase(DimBaseBytes)) {
		t.Fatal("ms must not equal bytes")
	}
}

func TestLabelLattice(t *testing.T) {
	pub := PublicLabel()
	team := SetLabel("alice", "bob")
	alice := SetLabel("alice")
	if !pub.FlowsTo(team) || !team.FlowsTo(alice) {
		t.Fatal("expected reader set shrinking to be allowed")
	}
	if alice.FlowsTo(pub) || alice.FlowsTo(team) {
		t.Fatal("expected reader set widening to be forbidden")
	}
	if !team.Meet(SetLabel("bob", "carol")).Equal(SetLabel("bob")) {
		t.Fatal("unexpected meet")
	}
}

func TestMinimalUvarintAndCanon(t *testing.T) {
	if _, _, err := DecodeMinimalUvarint([]byte{0x81, 0x00}); err == nil {
		t.Fatal("expected non-minimal uvarint 0x81 0x00 to be rejected")
	}
	if !bytes.Equal(AppendMinimalUvarint(nil, 1), []byte{0x01}) {
		t.Fatal("unexpected minimal uvarint for 1")
	}
	n1, err := CMap([]CMapEntry{{Key: "b", Val: CUint(2)}, {Key: "a", Val: CUint(1)}})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := CMap([]CMapEntry{{Key: "a", Val: CUint(1)}, {Key: "b", Val: CUint(2)}})
	if err != nil {
		t.Fatal(err)
	}
	h1, err := DomainHash(DomainTypes, n1)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := DomainHash(DomainTypes, n2)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("canonical map order changed hash: %s vs %s", h1, h2)
	}
	h3, err := DomainHash(DomainInterface, n1)
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h3 {
		t.Fatal("distinct domains must produce distinct hashes")
	}
	if _, err := CMap([]CMapEntry{{Key: "a", Val: CUint(1)}, {Key: "a", Val: CUint(2)}}); err == nil {
		t.Fatal("expected duplicate canonical map key error")
	}
}

func TestDiagCodesAndProfile(t *testing.T) {
	if len(AllDiagCodes()) != 25 {
		t.Fatalf("expected 25 normative F4-* families, got %d", len(AllDiagCodes()))
	}
	p := DefaultProfile()
	if p.MaxStaticBinders != 32 || p.MaxTypeNesting != 64 || p.Wire.FrameSymbols != 4096 || p.Wire.StreamSymbols != 65536 {
		t.Fatalf("unexpected default profile: %+v", p)
	}
}
