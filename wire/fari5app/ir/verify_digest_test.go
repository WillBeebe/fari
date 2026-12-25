package ir

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"
	"testing"
)

func refEncodeNode(n canonNode) []byte {
	var body []byte
	switch n.form {
	case canonText:
		body = append(body, canonText)
		body = append(body, n.text...)
	case canonUint:
		body = append(body, canonUint)
		body = appendUvarint(body, n.u)
	case canonList:
		body = append(body, canonList)
		for _, ch := range n.children {
			body = append(body, refEncodeNode(ch)...)
		}
	}
	var out []byte
	out = appendUvarint(out, uint64(len(body)))
	return append(out, body...)
}

func refHashCanon(domain string, root canonNode) string {
	var buf []byte
	buf = append(buf, domain...)
	buf = append(buf, 0)
	buf = append(buf, refEncodeNode(root)...)
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}

func TestHashCanonSingleBufferMatchesReference(t *testing.T) {
	longText := strings.Repeat("x", 200) // forces multi-byte uvarint payloadLen
	nodes := []struct {
		name string
		node canonNode
	}{
		{name: "zero_value_node", node: canonNode{}},
		{name: "empty_text", node: cText("")},
		{name: "long_text_multibyte_len", node: cText(longText)},
		{name: "uint_zero", node: cUint(0)},
		{name: "uint_max", node: cUint(math.MaxUint64)},
		{name: "int_min", node: cInt(math.MinInt64)},
		{name: "empty_list", node: cList()},
		{
			name: "nested_mixed",
			node: cList(
				cText("hdr"),
				canonNode{},
				cBool(true),
				cUint(1<<55|7),
				cList(cText(longText), cInt(-42)),
			),
		},
	}
	for _, tc := range nodes {
		t.Run(tc.name, func(t *testing.T) {
			pl := tc.node.pLen()
			wantBytes := refEncodeNode(tc.node)
			if gotPl := len(wantBytes) - uvarintLen(uint64(pl)); pl != gotPl {
				t.Fatalf("pLen() = %d, want %d", pl, gotPl)
			}
			gotHash := hashCanon("test/domain/1", tc.node)
			wantHash := refHashCanon("test/domain/1", tc.node)
			if gotHash != wantHash {
				t.Fatalf("hashCanon = %s, want %s", gotHash, wantHash)
			}
			// Verify exact single-buffer capacity without reallocation.
			capWant := len("test/domain/1") + 1 + uvarintLen(uint64(pl)) + pl
			buf := make([]byte, 0, capWant)
			buf = append(buf, "test/domain/1"...)
			buf = append(buf, 0)
			buf = encodeCanonNode(buf, tc.node)
			if cap(buf) != capWant || len(buf) != capWant {
				t.Fatalf("single-buffer mismatch: len=%d cap=%d want=%d", len(buf), cap(buf), capWant)
			}
		})
	}
}

func makeVerifyDigestSampleProgram(lineOffset int) *Program {
	sp := Span{
		File:  "sample.fari",
		Start: Pos{Offset: lineOffset*10 + 1, Line: lineOffset, Col: 1},
		End:   Pos{Offset: lineOffset*10 + 9, Line: lineOffset, Col: 9},
	}
	p := NewProgram("digest_sample")
	p.Source = NewSourceFile("sample.fari", []byte("fari 5\nexport application digest_sample\n"))
	p.Types = []TypeDecl{
		{
			Name:   "Pair",
			Export: true,
			Body: TRecord("",
				FieldDecl{Name: "a", Type: TInt64(), Span: sp},
				FieldDecl{Name: "b", Type: TInt64(), Span: sp},
			),
			Span: sp,
		},
	}
	p.Functions = []FuncDecl{
		{
			Name:       "sum_pair",
			Export:     true,
			IsDecision: true,
			Params: []ParamDecl{
				{Name: "a", Type: TInt64(), Span: sp},
				{Name: "b", Type: TInt64(), Span: sp},
			},
			Return: TInt64(),
			Body: EBinary(
				OpAdd,
				EVar("a", TInt64(), sp),
				EVar("b", TInt64(), sp),
				TInt64(),
				sp,
			),
			Span: sp,
		},
	}
	return p
}

func TestVerifyAndExplainReuseConsistentDigests(t *testing.T) {
	p1 := makeVerifyDigestSampleProgram(3)
	vr, diags := Verify(p1)
	if diags.HasErrors() || !vr.Valid {
		t.Fatalf("Verify failed: %v", diags)
	}
	if vr.Explain == nil {
		t.Fatal("VerifyResult.Explain is nil")
	}

	wantSrc := ComputeSourceDigest(p1)
	wantCanon := ComputeCanonicalSourceDigest(p1)
	wantIface := ComputeInterfaceDigest(p1)
	wantPlan := ComputePlanDigest(p1)
	if wantPlan != computePlanDigestWithInterface(p1, wantIface) {
		t.Fatalf("ComputePlanDigest != computePlanDigestWithInterface")
	}

	if vr.SourceDigest != wantSrc || vr.Explain.SourceDigest != wantSrc {
		t.Fatalf("SourceDigest mismatch: vr=%s explain=%s want=%s", vr.SourceDigest, vr.Explain.SourceDigest, wantSrc)
	}
	if vr.CanonicalSourceDigest != wantCanon || vr.Explain.CanonicalSourceDigest != wantCanon {
		t.Fatalf("CanonicalSourceDigest mismatch: vr=%s explain=%s want=%s", vr.CanonicalSourceDigest, vr.Explain.CanonicalSourceDigest, wantCanon)
	}
	if vr.InterfaceDigest != wantIface || vr.Explain.InterfaceDigest != wantIface {
		t.Fatalf("InterfaceDigest mismatch: vr=%s explain=%s want=%s", vr.InterfaceDigest, vr.Explain.InterfaceDigest, wantIface)
	}
	if vr.PlanDigest != wantPlan || vr.Explain.PlanDigest != wantPlan {
		t.Fatalf("PlanDigest mismatch: vr=%s explain=%s want=%s", vr.PlanDigest, vr.Explain.PlanDigest, wantPlan)
	}

	exOnly, err := Explain(p1)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if exOnly.PlanDigest != wantPlan || exOnly.InterfaceDigest != wantIface {
		t.Fatalf("Explain digests differ: got (%s,%s), want (%s,%s)", exOnly.InterfaceDigest, exOnly.PlanDigest, wantIface, wantPlan)
	}

	// Mutating only spans/CRLF source line endings must leave canonical/interface/plan digests invariant.
	p2 := makeVerifyDigestSampleProgram(42)
	p2.Source = NewSourceFile("renamed.fari", []byte("fari 5\r\nexport application digest_sample\r\n"))
	vr2, diags2 := Verify(p2)
	if diags2.HasErrors() || !vr2.Valid {
		t.Fatalf("Verify(p2) failed: %v", diags2)
	}
	if vr2.CanonicalSourceDigest != vr.CanonicalSourceDigest {
		t.Fatalf("CanonicalSourceDigest changed across CRLF: %s != %s", vr2.CanonicalSourceDigest, vr.CanonicalSourceDigest)
	}
	if vr2.InterfaceDigest != vr.InterfaceDigest {
		t.Fatalf("InterfaceDigest changed across spans: %s != %s", vr2.InterfaceDigest, vr.InterfaceDigest)
	}
	if vr2.PlanDigest != vr.PlanDigest {
		t.Fatalf("PlanDigest changed across spans: %s != %s", vr2.PlanDigest, vr.PlanDigest)
	}

	// Partial nil/empty fields in buildExplainReport still populate all digests safely.
	repFallback := buildExplainReport(p1, &verifyState{prog: p1}, &VerifyResult{})
	if repFallback.InterfaceDigest != wantIface || repFallback.PlanDigest != wantPlan {
		t.Fatalf("buildExplainReport fallback mismatch: got (%s,%s), want (%s,%s)", repFallback.InterfaceDigest, repFallback.PlanDigest, wantIface, wantPlan)
	}
}

func BenchmarkVerifyAndDigests(b *testing.B) {
	p := makeVerifyDigestSampleProgram(3)
	b.Run("Verify", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			vr, diags := Verify(p)
			if diags.HasErrors() || !vr.Valid {
				b.Fatalf("Verify failed: %v", diags)
			}
		}
	})
	b.Run("ComputeInterfaceDigest", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = ComputeInterfaceDigest(p)
		}
	})
	b.Run("ComputePlanDigest", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = ComputePlanDigest(p)
		}
	})
}
