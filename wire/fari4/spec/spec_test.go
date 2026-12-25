package spec

import (
	"bytes"
	"encoding/json"
	"math"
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

func TestDiagCausalPrecedenceAndSecondaryGrouping(t *testing.T) {
	// Verify normative Chapter 09 causal precedence ordering across all 26 codes.
	expectedOrder := append([]DiagCode{ErrSyntax}, AllDiagCodes()...)
	for i := 1; i < len(expectedOrder); i++ {
		prev, cur := expectedOrder[i-1], expectedOrder[i]
		if DiagPrecedence(prev) >= DiagPrecedence(cur) {
			t.Fatalf("precedence violation: %s (%d) should precede %s (%d)", prev, DiagPrecedence(prev), cur, DiagPrecedence(cur))
		}
		if DiagTier(prev) > DiagTier(cur) {
			t.Fatalf("tier violation: %s (%d) should not have higher tier than %s (%d)", prev, DiagTier(prev), cur, DiagTier(cur))
		}
	}

	spanA := Span{File: "a.fari", Start: Pos{Offset: 10, Line: 2, Col: 1}, End: Pos{Offset: 25, Line: 2, Col: 16}}
	spanB := Span{File: "a.fari", Start: Pos{Offset: 40, Line: 4, Col: 1}, End: Pos{Offset: 55, Line: 4, Col: 16}}
	spanEarly := Span{File: "a.fari", Start: Pos{Offset: 2, Line: 1, Col: 1}, End: Pos{Offset: 8, Line: 1, Col: 7}}
	spanOtherFile := Span{File: "b.fari", Start: Pos{Offset: 50, Line: 5, Col: 1}, End: Pos{Offset: 60, Line: 5, Col: 11}}

	// Unsorted diagnostics: later-tier error at earlier offset, plus earlier-tier error at spanA,
	// plus downstream secondary errors at spanB (and zero-span proof error), plus unrelated file error.
	var dl DiagList
	dl.Add(
		NewDiag(ErrProof, Span{}, "proof replay failed downstream"),
		NewDiag(ErrEffect, spanB, "missing effect downstream"),
		NewDiag(ErrBound, spanA, "bound failure on invalid expression"),
		NewDiag(ErrType, spanA, "incompatible operand types"),
		NewDiag(ErrType, spanA, "incompatible operand types"), // exact duplicate
		NewDiag(ErrUse, spanEarly, "earlier linear misuse before type error"),
		NewDiag(ErrFlow, spanOtherFile, "independent flow error in other file"),
	)

	// Primary() must return the earliest causal premise even before Sort().
	if p := dl.Primary(); p == nil || p.Code != ErrType {
		t.Fatalf("expected Primary() = F4-TYPE, got %v", p)
	}

	// Err() sorts by Chapter 09 precedence and groups downstream secondary errors.
	err := dl.Err()
	grouped, ok := err.(DiagList)
	if !ok {
		t.Fatalf("expected DiagList from Err(), got %T", err)
	}
	// Expect 3 top-level primaries:
	// 1. F4-TYPE at spanA (with secondary F4-BOUND@spanA, F4-EFFECT@spanB, F4-PROOF@zero)
	// 2. F4-USE at spanEarly (precedes spanA in a.fari, so not downstream of spanA)
	// 3. F4-FLOW at spanOtherFile (different file, independent)
	if len(grouped) != 3 {
		t.Fatalf("expected 3 grouped primary diagnostics, got %d:\n%s", len(grouped), grouped.Error())
	}
	if grouped[0].Code != ErrType || grouped[1].Code != ErrUse || grouped[2].Code != ErrFlow {
		t.Fatalf("unexpected primary order: %s, %s, %s", grouped[0].Code, grouped[1].Code, grouped[2].Code)
	}
	if len(grouped[0].Secondary) != 3 {
		t.Fatalf("expected 3 downstream secondaries grouped under F4-TYPE, got %d: %+v", len(grouped[0].Secondary), grouped[0].Secondary)
	}
	if grouped[0].Secondary[0].Code != ErrBound || grouped[0].Secondary[1].Code != ErrEffect || grouped[0].Secondary[2].Code != ErrProof {
		t.Fatalf("unexpected secondary causal order: %s, %s, %s", grouped[0].Secondary[0].Code, grouped[0].Secondary[1].Code, grouped[0].Secondary[2].Code)
	}
	if len(grouped[0].Related) != 3 {
		t.Fatalf("expected 3 RelatedSpan notes attached for secondaries, got %d", len(grouped[0].Related))
	}
	if !grouped.HasCode(ErrEffect) || !grouped.HasCode(ErrProof) || !grouped.HasCode(ErrBound) {
		t.Fatalf("HasCode must report grouped secondary codes")
	}
	if code, ok := DiagCodeOf(err); !ok || code != ErrType {
		t.Fatalf("DiagCodeOf = (%q, %v), want (F4-TYPE, true)", code, ok)
	}
}

func TestNatExprAndConstraintStringFormatting(t *testing.T) {
	if got := (NatExpr{}).String(); got != "0" {
		t.Fatalf("empty NatExpr.String() = %q, want 0", got)
	}
	if got := NatInt(math.MinInt64).String(); got != "-9223372036854775808" {
		t.Fatalf("MinInt64 NatExpr.String() = %q", got)
	}
	expr := NatVar("n").Scale(big.NewInt(-1)).Add(NatVar("m").Scale(big.NewInt(3))).Sub(NatInt(5))
	if got := expr.String(); got != "3*m - n - 5" {
		t.Fatalf("NatExpr.String() = %q, want %q", got, "3*m - n - 5")
	}
	bigTerm := NatExpr{Const: big.NewInt(math.MinInt64), Terms: []NatTerm{{Var: "k", Coeff: big.NewInt(math.MinInt64)}}}
	if got := bigTerm.String(); got != "-9223372036854775808*k - 9223372036854775808" {
		t.Fatalf("MinInt64 coeff NatExpr.String() = %q", got)
	}

	c := CAnd(
		CTrue(),
		CFalse(),
		CLeq(NatVar("x"), NatConst(10)),
		CEq(NatVar("y"), NatInt(-2)),
		CNeq(NatVar("z"), NatConst(0)),
		CMod(NatVar("x"), 4, 1),
		COr(CNot(CTrue()), CNot(CFalse())),
	)
	want := "(true and false and x <= 10 and y == -2 and z != 0 and x mod 4 == 1 and (not(true) or not(false)))"
	if got := c.String(); got != want {
		t.Fatalf("Constraint.String() = %q, want %q", got, want)
	}
}

func TestLazyCostAndExitMapClone(t *testing.T) {
	var z CostSummary
	if !z.IsZero() {
		t.Fatalf("zero CostSummary.IsZero() = false")
	}
	zc := z.Clone()
	if !zc.IsZero() || zc.Cumulative != nil || zc.DeltaLow != nil || zc.DeltaHigh != nil || zc.Peak != nil {
		t.Fatalf("expected lazy nil maps on empty CostSummary.Clone(), got %+v", zc)
	}
	es := NewExitState(PublicLabel())
	if !es.Cost.IsZero() || es.Cost.Cumulative != nil {
		t.Fatalf("expected lazy nil CostSummary in NewExitState, got %+v", es.Cost)
	}
	xm := ExitMap{}
	if xm.Clone() != nil {
		t.Fatalf("expected nil ExitMap.Clone() on empty map")
	}
}

func TestCostSummaryMarshalJSONAndMaterialize(t *testing.T) {
	wantZero, err := json.Marshal(ZeroCost())
	if err != nil {
		t.Fatalf("marshal ZeroCost: %v", err)
	}
	if bytes.Contains(wantZero, []byte("null")) {
		t.Fatalf("ZeroCost marshaled with null: %s", wantZero)
	}

	var lazy CostSummary
	for _, tc := range []struct {
		name string
		val  any
	}{
		{"value", lazy},
		{"pointer", &lazy},
		{"cloned", lazy.Clone()},
	} {
		got, err := json.Marshal(tc.val)
		if err != nil {
			t.Fatalf("marshal %s: %v", tc.name, err)
		}
		if !bytes.Equal(got, wantZero) {
			t.Fatalf("marshal %s = %s, want %s", tc.name, got, wantZero)
		}
	}

	var roundTrip CostSummary
	if err := json.Unmarshal(wantZero, &roundTrip); err != nil {
		t.Fatalf("unmarshal zero CostSummary: %v", err)
	}
	if roundTrip.Cumulative == nil || roundTrip.DeltaLow == nil || roundTrip.DeltaHigh == nil || roundTrip.Peak == nil {
		t.Fatalf("expected non-nil maps after JSON round-trip, got %+v", roundTrip)
	}

	existingCum := map[string]*big.Int{"steps": big.NewInt(3)}
	partial := CostSummary{Cumulative: existingCum, Depth: 2}
	partialJSON, err := json.Marshal(partial)
	if err != nil {
		t.Fatalf("marshal partial: %v", err)
	}
	wantPartial, err := json.Marshal(CostSummary{
		Cumulative: map[string]*big.Int{"steps": big.NewInt(3)},
		DeltaLow:   map[string]*big.Int{},
		DeltaHigh:  map[string]*big.Int{},
		Peak:       map[string]*big.Int{},
		Depth:      2,
	})
	if err != nil {
		t.Fatalf("marshal wantPartial: %v", err)
	}
	if !bytes.Equal(partialJSON, wantPartial) {
		t.Fatalf("partial JSON = %s, want %s", partialJSON, wantPartial)
	}

	mat := partial.Materialize()
	if mat.Cumulative == nil || mat.DeltaLow == nil || mat.DeltaHigh == nil || mat.Peak == nil {
		t.Fatalf("Materialize left nil map: %+v", mat)
	}
	if mat.Depth != 2 {
		t.Fatalf("Materialize Depth = %d, want 2", mat.Depth)
	}
	// Existing non-nil map is reused; previously nil maps are freshly allocated.
	mat.Cumulative["extra"] = big.NewInt(7)
	if existingCum["extra"] == nil || existingCum["extra"].Int64() != 7 {
		t.Fatalf("Materialize unexpectedly reallocated existing non-nil Cumulative map")
	}
	mat.DeltaLow["bytes"] = big.NewInt(-1)
	if partial.DeltaLow != nil {
		t.Fatalf("Materialize mutated receiver DeltaLow")
	}
	if len(emptyCostMap) != 0 {
		t.Fatalf("emptyCostMap was mutated: %v", emptyCostMap)
	}
	if cl := ZeroCost().Clone(); cl.Cumulative != nil || cl.DeltaLow != nil || cl.DeltaHigh != nil || cl.Peak != nil {
		t.Fatalf("Clone of empty materialized CostSummary must stay lazy, got %+v", cl)
	}
}

func BenchmarkConstraintString(b *testing.B) {
	c := CAnd(
		CLeq(NatConst(0), NatVar("len#xs")),
		CLeq(NatVar("len#xs"), NatConst(64)),
		CMod(NatVar("len#xs"), 8, 0),
	)
	b.ReportAllocs()
	for b.Loop() {
		_ = c.String()
	}
}
