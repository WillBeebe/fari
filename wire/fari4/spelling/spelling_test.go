package spelling

import (
	"bytes"
	"encoding/hex"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/notation"
)

func TestLegacyCodecsConformance(t *testing.T) {
	// T06-01: same_tokens of encodings of 65 and "A" is true.
	u65 := EncodeUInt(65)
	aToks, err := EncodeAscii("A")
	if err != nil {
		t.Fatalf("EncodeAscii(A): %v", err)
	}
	if !SameTokens(u65, aToks) {
		t.Fatalf("T06-01: expected SameTokens(%v, %v) == true", u65, aToks)
	}

	// T06-03: decode ASCII from <04><01> -> "A"
	if got, err := DecodeAscii([]uint16{4, 1}); err != nil || got != "A" {
		t.Fatalf("T06-03: DecodeAscii(<04><01>) = (%q, %v), want (\"A\", nil)", got, err)
	}

	// T06-04: decode canonical UInt from <04><01> -> 65
	if got, err := DecodeUInt([]uint16{4, 1}); err != nil || got != 65 {
		t.Fatalf("T06-04: DecodeUInt(<04><01>) = (%d, %v), want (65, nil)", got, err)
	}

	// T06-05: decode canonical UInt from <00><01> -> reject leading zero
	if _, err := DecodeUInt([]uint16{0, 1}); err == nil {
		t.Fatalf("T06-05: expected leading zero rejection")
	}
	// Additional UInt rejections: empty, high symbol, overflow.
	for _, bad := range [][]uint16{
		{},
		{16},
		{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	} {
		if _, err := DecodeUInt(bad); err == nil {
			t.Fatalf("DecodeUInt(%v) should fail", bad)
		}
	}
	// UInt canonical round-trip for boundary values.
	for _, v := range []uint64{0, 1, 15, 16, 65, 255, 65535, math.MaxUint64} {
		enc := EncodeUInt(v)
		dec, err := DecodeUInt(enc)
		if err != nil || dec != v {
			t.Fatalf("UInt round-trip %d: enc=%v dec=(%d,%v)", v, enc, dec, err)
		}
	}

	// T06-06: decode ASCII from <16><01> -> reject non-nibble
	if _, err := DecodeAscii([]uint16{16, 1}); err == nil {
		t.Fatalf("T06-06: expected non-nibble rejection")
	}
	// T06-07: decode ASCII from <04> -> reject odd length
	if _, err := DecodeAscii([]uint16{4}); err == nil {
		t.Fatalf("T06-07: expected odd length rejection")
	}
	// Non-printable ASCII rejected both ways.
	if _, err := EncodeAscii("\x1f"); err == nil {
		t.Fatalf("expected non-printable ASCII encode rejection")
	}
	if _, err := DecodeAscii([]uint16{1, 15}); err == nil {
		t.Fatalf("expected non-printable ASCII decode rejection")
	}

	// T06-08: decode Bool from <02> -> reject non-canonical Boolean
	if _, err := DecodeBool([]uint16{2}); err == nil {
		t.Fatalf("T06-08: expected non-canonical Bool rejection")
	}
	if _, err := DecodeBool(nil); err == nil {
		t.Fatalf("expected empty Bool rejection")
	}
	for _, b := range []bool{false, true} {
		enc := EncodeBool(b)
		dec, err := DecodeBool(enc)
		if err != nil || dec != b {
			t.Fatalf("Bool round-trip %v failed: %v %v", b, dec, err)
		}
	}
}

func TestExhaustiveGlyphsAndTokens(t *testing.T) {
	reg := NewRegistry()
	g16 := &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16}
	g64 := &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}
	tokT := &spec.TPrim{Kind: spec.PrimToken}

	// Exhaust all 64 glyphs.
	for g := uint8(0); g < 64; g++ {
		tok, err := WidenGlyphToToken(g)
		if err != nil || tok != uint16(g) {
			t.Fatalf("WidenGlyphToToken(%d) = (%d, %v)", g, tok, err)
		}
		n64, err := NarrowTokenToGlyph64(tok)
		if err != nil || n64 != g {
			t.Fatalf("NarrowTokenToGlyph64(%d) = (%d, %v)", tok, n64, err)
		}
		n16, err := NarrowGlyph64ToGlyph16(g)
		if g < 16 && (err != nil || n16 != g) {
			t.Fatalf("NarrowGlyph64ToGlyph16(%d) = (%d, %v)", g, n16, err)
		}
		if g >= 16 && err == nil {
			t.Fatalf("NarrowGlyph64ToGlyph16(%d) should fail", g)
		}

		// Packed1 Glyph<64> round-trip.
		b, err := reg.EncodePacked1(g64, g)
		if err != nil || len(b) != 1 || b[0] != g {
			t.Fatalf("EncodePacked1(Glyph<64>, %d) = (%v, %v)", g, b, err)
		}
		v, err := reg.DecodePacked1(g64, b)
		if err != nil || v.(uint8) != g {
			t.Fatalf("DecodePacked1(Glyph<64>, %v) = (%v, %v)", b, v, err)
		}
		if g < 16 {
			b16, err := reg.EncodePacked1(g16, g)
			if err != nil {
				t.Fatalf("EncodePacked1(Glyph<16>, %d): %v", g, err)
			}
			v16, err := reg.DecodePacked1(g16, b16)
			if err != nil || v16.(uint8) != g {
				t.Fatalf("DecodePacked1(Glyph<16>, %v) = (%v, %v)", b16, v16, err)
			}
		} else {
			if _, err := reg.DecodePacked1(g16, []byte{g}); err == nil {
				t.Fatalf("DecodePacked1(Glyph<16>, %d) should fail", g)
			}
		}
	}

	// Exhaust all 65,536 uint16 tokens.
	for i := 0; i <= math.MaxUint16; i++ {
		tok := uint16(i)
		_, err64 := NarrowTokenToGlyph64(tok)
		if (tok <= 63) != (err64 == nil) {
			t.Fatalf("NarrowTokenToGlyph64(%d) err=%v", tok, err64)
		}
		_, err16 := NarrowTokenToGlyph16(tok)
		if (tok <= 15) != (err16 == nil) {
			t.Fatalf("NarrowTokenToGlyph16(%d) err=%v", tok, err16)
		}
		b, err := reg.EncodePacked1(tokT, tok)
		if err != nil || len(b) != 2 {
			t.Fatalf("EncodePacked1(Token, %d) = (%v, %v)", tok, b, err)
		}
		v, err := reg.DecodePacked1(tokT, b)
		if err != nil || v.(uint16) != tok {
			t.Fatalf("DecodePacked1(Token, %d) = (%v, %v)", tok, v, err)
		}
	}
}

func TestPreservedAndNectereGrammar(t *testing.T) {
	desc := NectereGrammarDescriptor(4096)
	if desc.Digest == "" {
		t.Fatalf("expected non-empty NectereGrammarDescriptor digest")
	}
	for _, sample := range []string{"", "a", "ab", `{"role":"implement","tier":"standard"}`, `{"k": 01}`} {
		toks, err := EncodeNectereGrammar([]byte(sample))
		if err != nil {
			t.Fatalf("EncodeNectereGrammar(%q): %v", sample, err)
		}
		p, err := DecodePreservedGrammar(toks, desc)
		if err != nil {
			t.Fatalf("DecodePreservedGrammar(%q): %v", sample, err)
		}
		if string(p.Value()) != sample {
			t.Fatalf("Value() = %q, want %q", p.Value(), sample)
		}
		re, err := p.Reemit()
		if err != nil || !SameTokens(re, toks) {
			t.Fatalf("Reemit() = (%v, %v), want %v", re, err, toks)
		}
	}
	// Reject NUL bytes in grammar input and interior NUL in token stream.
	if _, err := EncodeNectereGrammar([]byte("a\x00b")); err == nil {
		t.Fatalf("expected NUL rejection")
	}
	if _, err := DecodeNectereGrammar([]uint16{0x4100, 0x4243}); err == nil {
		t.Fatalf("expected interior NUL rejection")
	}
}

func TestPacked1ConformanceAndNested(t *testing.T) {
	reg := NewRegistry()

	// T06-09: Choice with tag 0 Closed, tag 1 Open(Ascii<1,8>).
	// Open("A") -> bytes 01 01 41, glyphs <00><01><00><01><04><01>.
	// Window<32> max 2*(1 + 32*10) = 642 symbols.
	doorID := spec.NominalID{Module: "main", Name: "Door"}
	reg.RegisterChoice(spec.ChoiceDefIR{
		ID: doorID,
		Variants: []spec.VariantIR{
			{Name: "Closed", Tag: 0},
			{Name: "Open", Tag: 1, Fields: []spec.FieldIR{
				{Name: "label", Type: &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(8)}},
			}},
		},
	})
	doorT := &spec.TNominal{ID: doorID}
	doorDesc, diag := reg.DerivePacked1(doorT, "bytes", spec.Span{})
	if diag != nil {
		t.Fatalf("DerivePacked1(Door): %v", diag)
	}
	if doorDesc.MinUnits != 1 || doorDesc.MaxUnits != 10 {
		t.Fatalf("Door byte bounds = [%d,%d], want [1,10]", doorDesc.MinUnits, doorDesc.MaxUnits)
	}

	raw, err := reg.EncodePacked1(doorT, ChoiceValue{Tag: 1, Fields: []any{"A"}})
	if err != nil {
		t.Fatalf("T06-09 EncodePacked1: %v", err)
	}
	if hex.EncodeToString(raw) != "010141" {
		t.Fatalf("T06-09 bytes = %x, want 010141", raw)
	}
	glyphs := BytesToNibbles(raw)
	if got := notation.Spell(glyphs); got != "<00><01><00><01><04><01>" {
		t.Fatalf("T06-09 glyphs = %s, want <00><01><00><01><04><01>", got)
	}
	backBytes, err := NibblesToBytes(glyphs)
	if err != nil || !bytes.Equal(backBytes, raw) {
		t.Fatalf("NibblesToBytes round-trip failed: %v %v", backBytes, err)
	}
	dec, err := reg.DecodePacked1(doorT, backBytes)
	if err != nil || !reflect.DeepEqual(dec, ChoiceValue{Tag: 1, Fields: []any{"A"}}) {
		t.Fatalf("T06-09 DecodePacked1 = (%v, %v)", dec, err)
	}

	winT := &spec.TSeq{Elem: doorT, Low: spec.NatConst(0), High: spec.NatConst(32)}
	winDesc, diag := reg.DerivePacked1(winT, "nibbles", spec.Span{})
	if diag != nil {
		t.Fatalf("DerivePacked1(Window<Door,32>): %v", diag)
	}
	if winDesc.MaxUnits != 642 {
		t.Fatalf("T06-09 Window<32> max symbols = %d, want 642", winDesc.MaxUnits)
	}

	// T06-10: Packed1 text with length one encoded by 81 00 -> reject non-minimal length.
	asciiT := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(8)}
	if _, err := reg.DecodePacked1(asciiT, []byte{0x81, 0x00, 'A'}); err == nil {
		t.Fatalf("T06-10: expected non-minimal length 81 00 rejection")
	}

	// T06-11: Derive Packed1 for an open row -> F4-CODEC.
	openRow := &spec.TRecord{
		Fields: []spec.RowField{{Name: "x", Type: &spec.TPrim{Kind: spec.PrimBool}}},
		Tail:   "r",
	}
	if _, d := reg.DerivePacked1(openRow, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("T06-11: expected F4-CODEC for open row, got %v", d)
	}

	// Reject functions, capabilities, opaque without approved codec, duplicate field IDs/tags.
	fnT := &spec.TFn{Params: []spec.Type{&spec.TPrim{Kind: spec.PrimBool}}, Ret: &spec.TPrim{Kind: spec.PrimBool}}
	if _, d := reg.DerivePacked1(fnT, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for function, got %v", d)
	}
	if _, d := reg.DerivePacked1(&spec.TCredential{Scope: "s"}, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for capability, got %v", d)
	}
	opaqueID := spec.NominalID{Module: "m", Name: "Secret"}
	if _, d := reg.DerivePacked1(&spec.TNominal{ID: opaqueID, Opaque: true}, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for unapproved opaque, got %v", d)
	}
	reg.RegisterOpaqueCodec(opaqueID, spec.CodecDescriptor{Family: "Packed1", MinUnits: 4, MaxUnits: 4, Digest: "abc"})
	if desc, d := reg.DerivePacked1(&spec.TNominal{ID: opaqueID, Opaque: true}, "bytes", spec.Span{}); d != nil || desc.MaxUnits != 4 {
		t.Fatalf("expected approved opaque to derive, got (%v, %v)", desc, d)
	}

	// Nested record with out-of-order field IDs, Tuple, Vec (equal-endpoint Seq), Option, Result, Quantity.
	recID := spec.NominalID{Module: "main", Name: "Packet"}
	reg.RegisterRecord(spec.RecordDefIR{
		ID: recID,
		Fields: []spec.FieldIR{
			{Name: "second", FieldID: 2, Type: &spec.TOption{Elem: spec.NewRange(spec.NatConst(10), spec.NatConst(20))}},
			{Name: "first", FieldID: 1, Type: &spec.TTuple{Elems: []spec.Type{
				&spec.TPrim{Kind: spec.PrimUnit},
				&spec.TPrim{Kind: spec.PrimBool},
				&spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16}, Low: spec.NatConst(2), High: spec.NatConst(2)},
			}}},
			{Name: "third", FieldID: 3, Type: &spec.TResult{
				Ok:  &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: spec.NatConst(16)},
				Err: &spec.TPrim{Kind: spec.PrimBool},
			}},
		},
	})
	recT := &spec.TNominal{ID: recID}
	val := map[string]any{
		"first":  []any{struct{}{}, true, []any{uint8(3), uint8(15)}},
		"second": ChoiceValue{Tag: 1, Fields: []any{uint64(15)}},
		"third":  ChoiceValue{Tag: 0, Fields: []any{"héllo"}},
	}
	enc, err := reg.EncodePacked1(recT, val)
	if err != nil {
		t.Fatalf("EncodePacked1(Packet): %v", err)
	}
	got, err := reg.DecodePacked1(recT, enc)
	if err != nil || !reflect.DeepEqual(got, val) {
		t.Fatalf("DecodePacked1(Packet) = (%#v, %v), want %#v", got, err, val)
	}
	// Mutation tests: trailing byte, truncation, bad bool, out-of-range quantity.
	if _, err := reg.DecodePacked1(recT, append(append([]byte(nil), enc...), 0x00)); err == nil {
		t.Fatalf("expected trailing bytes rejection")
	}
	if _, err := reg.DecodePacked1(recT, enc[:len(enc)-1]); err == nil {
		t.Fatalf("expected truncation rejection")
	}
	// Extra field and missing field rejected on nominal record encode.
	if _, err := reg.EncodePacked1(recT, map[string]any{
		"first":  val["first"],
		"second": val["second"],
		"third":  val["third"],
		"extra":  true,
	}); err == nil {
		t.Fatalf("expected extra field rejection on nominal record")
	}
	if _, err := reg.EncodePacked1(recT, map[string]any{"first": val["first"]}); err == nil {
		t.Fatalf("expected missing field rejection on nominal record")
	}
	// Bad bool, out-of-range quantity, unknown tag, invalid UTF-8, non-printable ASCII.
	if _, err := reg.DecodePacked1(&spec.TPrim{Kind: spec.PrimBool}, []byte{2}); err == nil {
		t.Fatalf("expected non-canonical Bool byte rejection")
	}
	if _, err := reg.DecodePacked1(spec.NewRange(spec.NatConst(10), spec.NatConst(20)), []byte{0, 0, 0, 0, 0, 0, 0, 9}); err == nil {
		t.Fatalf("expected out-of-range quantity decode rejection")
	}
	if _, err := reg.EncodePacked1(spec.NewRange(spec.NatConst(10), spec.NatConst(20)), uint64(21)); err == nil {
		t.Fatalf("expected out-of-range quantity encode rejection")
	}
	if _, err := reg.EncodePacked1(doorT, ChoiceValue{Tag: 99}); err == nil {
		t.Fatalf("expected unknown choice tag encode rejection")
	}
	if _, err := reg.DecodePacked1(doorT, []byte{99}); err == nil {
		t.Fatalf("expected unknown choice tag decode rejection")
	}
	if _, err := reg.DecodePacked1(&spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimBool}}, []byte{2}); err == nil {
		t.Fatalf("expected unknown Option tag rejection")
	}
	if _, err := reg.DecodePacked1(&spec.TResult{Ok: &spec.TPrim{Kind: spec.PrimBool}, Err: &spec.TPrim{Kind: spec.PrimBool}}, []byte{2}); err == nil {
		t.Fatalf("expected unknown Result tag rejection")
	}
	utf8T := &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: spec.NatConst(8)}
	if _, err := reg.DecodePacked1(utf8T, []byte{0x02, 0xff, 0xfe}); err == nil {
		t.Fatalf("expected invalid UTF-8 decode rejection")
	}
	if _, err := reg.DecodePacked1(asciiT, []byte{0x01, 0x7f}); err == nil {
		t.Fatalf("expected non-printable ASCII decode rejection")
	}
}

func TestPacked1ClosedStructuralRecord(t *testing.T) {
	reg := NewRegistry()
	// Unsorted field definitions must serialize in canonical sorted Name order: a, b, x.
	recT := &spec.TRecord{
		Fields: []spec.RowField{
			{Name: "x", Type: &spec.TPrim{Kind: spec.PrimBool}},
			{Name: "a", Type: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16}},
			{Name: "b", Type: &spec.TPrim{Kind: spec.PrimToken}},
		},
	}
	in := map[string]any{"x": true, "a": uint8(7), "b": uint16(0x1234)}
	raw, err := reg.EncodePacked1(recT, in)
	if err != nil {
		t.Fatalf("EncodePacked1(closed TRecord): %v", err)
	}
	if hex.EncodeToString(raw) != "07123401" {
		t.Fatalf("closed TRecord bytes = %x, want 07123401 (sorted a,b,x)", raw)
	}
	got, err := reg.DecodePacked1(recT, raw)
	if err != nil || !reflect.DeepEqual(got, in) {
		t.Fatalf("DecodePacked1(closed TRecord) = (%#v, %v), want %#v", got, err, in)
	}
	// Missing field rejected.
	if _, err := reg.EncodePacked1(recT, map[string]any{"a": uint8(7), "x": true}); err == nil {
		t.Fatalf("expected missing field rejection on closed TRecord")
	}
	// Extra field rejected.
	if _, err := reg.EncodePacked1(recT, map[string]any{"a": uint8(7), "b": uint16(1), "x": false, "z": true}); err == nil {
		t.Fatalf("expected extra field rejection on closed TRecord")
	}
	// Duplicate field name rejected at derive time.
	dupT := &spec.TRecord{
		Fields: []spec.RowField{
			{Name: "x", Type: &spec.TPrim{Kind: spec.PrimBool}},
			{Name: "x", Type: &spec.TPrim{Kind: spec.PrimBool}},
		},
	}
	if _, d := reg.DerivePacked1(dupT, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for duplicate TRecord field name, got %v", d)
	}
}

func TestPacked1SeqOOMGuardAndCyclesAndOverflows(t *testing.T) {
	reg := NewRegistry()

	// Huge count on variable Seq<Bool, 0, MaxUint32> must return truncation error without OOM.
	seqBool := &spec.TSeq{
		Elem: &spec.TPrim{Kind: spec.PrimBool},
		Low:  spec.NatConst(0),
		High: spec.NatConst(math.MaxUint32),
	}
	if _, err := reg.DecodePacked1(seqBool, []byte{0xff, 0xff, 0xff, 0xff, 0x0f}); err == nil {
		t.Fatalf("expected truncation error for huge TSeq count")
	}
	// Huge count on fixed Vec<Bool, MaxUint32> with empty payload must fail without OOM.
	vecBool := &spec.TSeq{
		Elem: &spec.TPrim{Kind: spec.PrimBool},
		Low:  spec.NatConst(math.MaxUint32),
		High: spec.NatConst(math.MaxUint32),
	}
	if _, err := reg.DecodePacked1(vecBool, nil); err == nil {
		t.Fatalf("expected truncation error for huge fixed Vec")
	}
	// Huge count on zero-size Seq<Unit, 0, MaxUint32> must hit work cap without OOM.
	seqUnit := &spec.TSeq{
		Elem: &spec.TPrim{Kind: spec.PrimUnit},
		Low:  spec.NatConst(0),
		High: spec.NatConst(math.MaxUint32),
	}
	if _, err := reg.DecodePacked1(seqUnit, []byte{0xff, 0xff, 0xff, 0xff, 0x0f}); err == nil {
		t.Fatalf("expected work-cap error for huge zero-size Seq<Unit>")
	}
	// Nested zero-size Vec<Vec<Unit, 10000>, 10000> must also hit shared cumulative work cap.
	nestedUnit := &spec.TSeq{
		Elem: &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}, Low: spec.NatConst(10000), High: spec.NatConst(10000)},
		Low:  spec.NatConst(10000),
		High: spec.NatConst(10000),
	}
	if _, err := reg.DecodePacked1(nestedUnit, nil); err == nil {
		t.Fatalf("expected cumulative work-cap error for nested zero-size sequence")
	}
	// Small valid Seq<Unit> succeeds.
	if got, err := reg.DecodePacked1(seqUnit, []byte{0x03}); err != nil || len(got.([]any)) != 3 {
		t.Fatalf("DecodePacked1(Seq<Unit>, [3]) = (%#v, %v)", got, err)
	}

	// Direct recursive nominal cycle rejected with F4-CODEC.
	nodeID := spec.NominalID{Module: "m", Name: "Node"}
	reg.RegisterRecord(spec.RecordDefIR{
		ID: nodeID,
		Fields: []spec.FieldIR{
			{Name: "next", FieldID: 1, Type: &spec.TOption{Elem: &spec.TNominal{ID: nodeID}}},
		},
	})
	if _, d := reg.DerivePacked1(&spec.TNominal{ID: nodeID}, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for recursive nominal record, got %v", d)
	}

	// Mutual recursion A -> B -> A rejected with F4-CODEC.
	aID := spec.NominalID{Module: "m", Name: "A"}
	bID := spec.NominalID{Module: "m", Name: "B"}
	reg.RegisterChoice(spec.ChoiceDefIR{
		ID: aID,
		Variants: []spec.VariantIR{
			{Name: "Wrap", Tag: 0, Fields: []spec.FieldIR{{Name: "b", Type: &spec.TNominal{ID: bID}}}},
		},
	})
	reg.RegisterRecord(spec.RecordDefIR{
		ID:     bID,
		Fields: []spec.FieldIR{{Name: "a", FieldID: 0, Type: &spec.TNominal{ID: aID}}},
	})
	if _, d := reg.DerivePacked1(&spec.TNominal{ID: aID}, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for mutually recursive nominal types, got %v", d)
	}

	// Non-cyclic diamond DAG (Pair{left: Leaf, right: Leaf}) must still succeed.
	leafID := spec.NominalID{Module: "m", Name: "Leaf"}
	pairID := spec.NominalID{Module: "m", Name: "Pair"}
	reg.RegisterRecord(spec.RecordDefIR{
		ID:     leafID,
		Fields: []spec.FieldIR{{Name: "v", FieldID: 0, Type: &spec.TPrim{Kind: spec.PrimBool}}},
	})
	reg.RegisterRecord(spec.RecordDefIR{
		ID: pairID,
		Fields: []spec.FieldIR{
			{Name: "left", FieldID: 0, Type: &spec.TNominal{ID: leafID}},
			{Name: "right", FieldID: 1, Type: &spec.TNominal{ID: leafID}},
		},
	})
	if desc, d := reg.DerivePacked1(&spec.TNominal{ID: pairID}, "bytes", spec.Span{}); d != nil || desc.MaxUnits != 2 {
		t.Fatalf("expected diamond DAG Pair to derive (max 2), got (%v, %v)", desc, d)
	}

	// Duplicate nominal field IDs rejected with F4-CODEC.
	dupRecID := spec.NominalID{Module: "m", Name: "DupRec"}
	reg.RegisterRecord(spec.RecordDefIR{
		ID: dupRecID,
		Fields: []spec.FieldIR{
			{Name: "a", FieldID: 1, Type: &spec.TPrim{Kind: spec.PrimBool}},
			{Name: "b", FieldID: 1, Type: &spec.TPrim{Kind: spec.PrimBool}},
		},
	})
	if _, d := reg.DerivePacked1(&spec.TNominal{ID: dupRecID}, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for duplicate field IDs, got %v", d)
	}

	// Duplicate choice tags rejected with F4-CODEC.
	dupChID := spec.NominalID{Module: "m", Name: "DupCh"}
	reg.RegisterChoice(spec.ChoiceDefIR{
		ID: dupChID,
		Variants: []spec.VariantIR{
			{Name: "X", Tag: 3},
			{Name: "Y", Tag: 3},
		},
	})
	if _, d := reg.DerivePacked1(&spec.TNominal{ID: dupChID}, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for duplicate choice tags, got %v", d)
	}

	// u32 length overflow and uint64 size-sum overflow rejected with F4-CODEC.
	overU32 := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(uint64(math.MaxUint32) + 1)}
	if _, d := reg.DerivePacked1(overU32, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for u32 length overflow, got %v", d)
	}
	overSum := &spec.TSeq{
		Elem: &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(math.MaxUint32)},
		Low:  spec.NatConst(0),
		High: spec.NatConst(math.MaxUint32),
	}
	if _, d := reg.DerivePacked1(overSum, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for uint64 size-sum overflow, got %v", d)
	}
	// Unconstrained symbolic length rejected with F4-CODEC.
	symSeq := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimBool}, Low: spec.NatConst(0), High: spec.NatVar("N")}
	if _, d := reg.DerivePacked1(symSeq, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
		t.Fatalf("expected F4-CODEC for symbolic sequence length, got %v", d)
	}
}

func TestPacked1OpaqueCarrierAndHandlers(t *testing.T) {
	reg := NewRegistry()
	id := spec.NominalID{Module: "m", Name: "Tag4"}
	opaqueT := &spec.TNominal{ID: id, Opaque: true}

	// Register descriptor with nibble carrier (8 nibbles = 4 bytes).
	reg.RegisterOpaqueCodecWithHandler(id, spec.CodecDescriptor{
		Family:   "Packed1",
		Carrier:  "nibbles",
		MinUnits: 8,
		MaxUnits: 8,
		Digest:   "sha256:tag4-v1",
	}, OpaqueCodecHandler{
		Encode: func(val any) ([]byte, error) {
			b := val.([]byte)
			return append([]byte(nil), b...), nil
		},
		Decode: func(src []byte) (any, []byte, error) {
			if len(src) < 4 {
				return nil, nil, os.ErrInvalid
			}
			return append([]byte(nil), src[:4]...), src[4:], nil
		},
	})

	// Deriving with "nibbles" must yield 8 (not 16); "bytes" must yield 4.
	nibDesc, d := reg.DerivePacked1(opaqueT, "nibbles", spec.Span{})
	if d != nil || nibDesc.MinUnits != 8 || nibDesc.MaxUnits != 8 {
		t.Fatalf("opaque nibbles = (%v, %v), want [8,8]", nibDesc, d)
	}
	byteDesc, d := reg.DerivePacked1(opaqueT, "bytes", spec.Span{})
	if d != nil || byteDesc.MinUnits != 4 || byteDesc.MaxUnits != 4 {
		t.Fatalf("opaque bytes = (%v, %v), want [4,4]", byteDesc, d)
	}

	// End-to-end encode/decode (including nested inside a tuple).
	tupT := &spec.TTuple{Elems: []spec.Type{opaqueT, &spec.TPrim{Kind: spec.PrimBool}}}
	payload := []any{[]byte{0xde, 0xad, 0xbe, 0xef}, true}
	enc, err := reg.EncodePacked1(tupT, payload)
	if err != nil || hex.EncodeToString(enc) != "deadbeef01" {
		t.Fatalf("EncodePacked1(opaque tuple) = (%x, %v)", enc, err)
	}
	dec, err := reg.DecodePacked1(tupT, enc)
	if err != nil || !reflect.DeepEqual(dec, payload) {
		t.Fatalf("DecodePacked1(opaque tuple) = (%#v, %v)", dec, err)
	}
	// Handler returning bytes outside descriptor bounds is rejected.
	if _, err := reg.EncodePacked1(opaqueT, []byte{1, 2}); err == nil {
		t.Fatalf("expected opaque encode bounds rejection")
	}

	// Odd nibble bounds, wrong family, and empty digest rejected with F4-CODEC.
	badID := spec.NominalID{Module: "m", Name: "BadOpaque"}
	for _, desc := range []spec.CodecDescriptor{
		{Family: "Packed1", Carrier: "nibbles", MinUnits: 3, MaxUnits: 4, Digest: "d"},
		{Family: "legacy_ascii", Carrier: "bytes", MinUnits: 1, MaxUnits: 4, Digest: "d"},
		{Family: "Packed1", Carrier: "bytes", MinUnits: 1, MaxUnits: 4, Digest: ""},
		{Family: "Packed1", Carrier: "unknown", MinUnits: 1, MaxUnits: 4, Digest: "d"},
		{Family: "Packed1", Carrier: "bytes", MinUnits: 5, MaxUnits: 4, Digest: "d"},
	} {
		reg.RegisterOpaqueCodec(badID, desc)
		if _, d := reg.DerivePacked1(&spec.TNominal{ID: badID, Opaque: true}, "bytes", spec.Span{}); d == nil || d.Code != spec.ErrCodec {
			t.Fatalf("expected F4-CODEC for bad opaque desc %+v, got %v", desc, d)
		}
	}
	// Descriptor without runtime handler fails cleanly on EncodePacked1/DecodePacked1.
	noHandlerID := spec.NominalID{Module: "m", Name: "NoHandler"}
	reg.RegisterOpaqueCodec(noHandlerID, spec.CodecDescriptor{Family: "Packed1", Carrier: "bytes", MinUnits: 2, MaxUnits: 2, Digest: "d"})
	if _, err := reg.EncodePacked1(&spec.TNominal{ID: noHandlerID, Opaque: true}, []byte{1, 2}); err == nil {
		t.Fatalf("expected error encoding opaque without handler")
	}
	if _, err := reg.DecodePacked1(&spec.TNominal{ID: noHandlerID, Opaque: true}, []byte{1, 2}); err == nil {
		t.Fatalf("expected error decoding opaque without handler")
	}
}

func TestCheckWireFit(t *testing.T) {
	reg := NewRegistry()
	prof := spec.DefaultProfile()

	// T06-12: Ascii<1,65536> in one stream -> 131072 > 65536 -> F4-SIZE.
	bigAscii := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(65536)}
	if d := reg.CheckWireFit(bigAscii, "legacy_ascii", true, prof, spec.Span{}); d == nil || d.Code != spec.ErrSize {
		t.Fatalf("T06-12: expected F4-SIZE for Ascii<1,65536> stream, got %v", d)
	}
	// Ascii<1,2049> in one frame -> 4098 > 4096 -> F4-SIZE.
	overFrame := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(2049)}
	if d := reg.CheckWireFit(overFrame, "legacy_ascii", false, prof, spec.Span{}); d == nil || d.Code != spec.ErrSize {
		t.Fatalf("expected F4-SIZE for Ascii<1,2049> frame, got %v", d)
	}
	// Ascii<1,2048> fits in one frame (4096 <= 4096) and Ascii<1,32768> fits in one stream (65536 <= 65536).
	okFrame := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(2048)}
	if d := reg.CheckWireFit(okFrame, "legacy_ascii", false, prof, spec.Span{}); d != nil {
		t.Fatalf("expected Ascii<1,2048> to fit frame, got %v", d)
	}
	okStream := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(32768)}
	if d := reg.CheckWireFit(okStream, "legacy_ascii", true, prof, spec.Span{}); d != nil {
		t.Fatalf("expected Ascii<1,32768> to fit stream, got %v", d)
	}
	// nectere_grammar with hi == math.MaxUint64 must not overflow uint64 to 0.
	maxBytes := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(math.MaxUint64)}
	if d := reg.CheckWireFit(maxBytes, "nectere_grammar", true, prof, spec.Span{}); d == nil || d.Code != spec.ErrSize {
		t.Fatalf("expected F4-SIZE for nectere_grammar MaxUint64, got %v", d)
	}
}

func TestAcousticFormulasAndAudioWrappers(t *testing.T) {
	reg := NewRegistry()

	// T06-13: payload score of 65536 tokens -> 67108864 PCM bytes, 524288 ms.
	cells, pcm, ms, ok := reg.PayloadPCMBytes(65536)
	if !ok || cells != 131072 || pcm != 67108864 || ms != 524288 {
		t.Fatalf("T06-13: PayloadPCMBytes(65536) = (%d, %d, %d, %v)", cells, pcm, ms, ok)
	}
	if _, _, _, ok := reg.PayloadPCMBytes(65537); ok {
		t.Fatalf("PayloadPCMBytes(65537) should fail")
	}

	// T06-14: examples/fari3/answer.fari has B=189, G=5 -> 216 cells, 110592 PCM bytes, 864 ms.
	answerPath := filepath.Join("..", "..", "..", "examples", "fari3", "answer.fari")
	src, err := os.ReadFile(answerPath)
	if err != nil {
		t.Fatalf("read %s: %v", answerPath, err)
	}
	bLen, gMatches, sCells, sPCM, sMS := reg.SourcePCMBytes(src)
	if bLen != 189 || gMatches != 5 || sCells != 216 || sPCM != 110592 || sMS != 864 {
		t.Fatalf("T06-14: SourcePCMBytes = (B=%d, G=%d, cells=%d, pcm=%d, ms=%d), want (189,5,216,110592,864)",
			bLen, gMatches, sCells, sPCM, sMS)
	}

	// Round-trip through wire/score wrapper and verify exact PCM bytes (WAV = 44-byte RIFF header + PCM).
	ss, err := RenderSourceScore(src)
	if err != nil {
		t.Fatalf("RenderSourceScore: %v", err)
	}
	if uint64(len(ss.WAV)-44) != sPCM {
		t.Fatalf("measured PCM bytes = %d, predicted = %d", len(ss.WAV)-44, sPCM)
	}
	recovered, err := ss.ReadSource()
	if err != nil || !SameSource(recovered, src) {
		t.Fatalf("ReadSource round-trip mismatch: err=%v", err)
	}

	// T06-15: reject TDecodedEvent and TSimulatedReceipt as live receipt with F4-AUTH.
	if d := CheckLiveReceipt(&spec.TDecodedEvent{Kind: "say"}, spec.Span{}); d == nil || d.Code != spec.ErrAuth {
		t.Fatalf("T06-15: expected F4-AUTH for TDecodedEvent, got %v", d)
	}
	if d := CheckLiveReceipt(&spec.TSimulatedReceipt{Kind: "say"}, spec.Span{}); d == nil || d.Code != spec.ErrAuth {
		t.Fatalf("T06-15: expected F4-AUTH for TSimulatedReceipt, got %v", d)
	}
}

func TestFourIdentitiesAndT0904(t *testing.T) {
	reg := NewRegistry()

	src1 := []byte("fari 4\n# comment A\nexport refrain id<T: Data>(x: T) -> T = x\n")
	src2 := []byte("fari 4\n# comment B (edited)\nexport refrain id<U: Data>(x: U) -> U = x\n")

	if ComputeSourceDigest(src1) == ComputeSourceDigest(src2) {
		t.Fatalf("T09-04: expected distinct source digests after comment edit")
	}

	mod1 := &spec.ModuleIR{
		Module: "demo",
		Refrains: []spec.RefrainIR{
			{
				Export: true,
				Name:   "id",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "x", Type: &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}}},
				Ret:    &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}},
				Span:   spec.Span{File: "a.fari"},
			},
		},
	}
	mod2 := &spec.ModuleIR{
		Module: "demo",
		Refrains: []spec.RefrainIR{
			{
				Export: true,
				Name:   "id",
				Params: []spec.Binder{{Name: "U", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "x", Type: &spec.TVar{Name: "U", Kind: spec.Kind{Tag: spec.KindData}}}},
				Ret:    &spec.TVar{Name: "U", Kind: spec.Kind{Tag: spec.KindData}},
				Span:   spec.Span{File: "b.fari"},
			},
		},
	}

	iface1, err := reg.ComputeInterfaceDigest(mod1)
	if err != nil {
		t.Fatalf("ComputeInterfaceDigest(mod1): %v", err)
	}
	iface2, err := reg.ComputeInterfaceDigest(mod2)
	if err != nil {
		t.Fatalf("ComputeInterfaceDigest(mod2): %v", err)
	}
	if iface1 != iface2 {
		t.Fatalf("T09-04: expected identical interface digest across comment/span/alpha-renaming, got %s vs %s", iface1, iface2)
	}
}

func TestIdentityAlphaEquivalenceAndContractSensitivity(t *testing.T) {
	reg := NewRegistry()
	pageID := spec.NominalID{Module: "m", Name: "Page"}

	// Alpha-equivalence of parameterized nominal Page<T,N> vs Page<U,M>,
	// existentials, Dim.Var, Label.Var, Index/Set/Tree/Ref/Answer/Tail/Endpoint/Ticket/Round/Reply/Tally,
	// and swapped binder names in EffectRow & NatExpr, plus unnormalized NatExpr & reordered Where.
	makeMod := func(tv, nv, dv, lv, cv, ev string, reverseWhere bool, unnormNat bool) *spec.ModuleIR {
		nExpr := spec.NatExpr{Const: big.NewInt(0), Terms: []spec.NatTerm{{Var: nv, Coeff: big.NewInt(2)}}}
		if unnormNat {
			nExpr = spec.NatExpr{
				Const: big.NewInt(0),
				Terms: []spec.NatTerm{
					{Var: nv, Coeff: big.NewInt(1)},
					{Var: nv, Coeff: big.NewInt(1)},
					{Var: "unused_zero", Coeff: big.NewInt(0)},
				},
			}
		}
		tVar := &spec.TVar{Name: tv, Kind: spec.Kind{Tag: spec.KindData}}
		pageT := &spec.TNominal{
			ID: pageID,
			Args: []spec.StaticVal{
				{Kind: spec.Kind{Tag: spec.KindData}, Type: tVar},
				{Kind: spec.Kind{Tag: spec.KindNat}, Nat: nExpr},
			},
		}
		cLeq := spec.CLeq(spec.NatVar(ev), spec.NatConst(10))
		existsT := &spec.TExists{
			Binder: spec.Binder{Name: ev, Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &cLeq}},
			Body:   &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimBool}, Low: spec.NatVar(ev), High: spec.NatVar(ev)},
		}
		bundleT := &spec.TTuple{Elems: []spec.Type{
			&spec.TQuantity{Dim: spec.DimVar(dv), Low: spec.NatConst(0), High: nExpr},
			&spec.TLabeled{Inner: tVar, Label: spec.VarLabel(lv)},
			&spec.TIndex{Key: tVar, Value: existsT, Cap: nExpr},
			&spec.TSet{Key: tVar, Cap: nExpr},
			&spec.TTree{Elem: tVar, Depth: spec.NatConst(4), Nodes: nExpr},
			&spec.TRef{Circuit: spec.ScopeID(cv), FrameID: "f1", Sender: "a", Kind: "say", Low: spec.NatConst(1), High: nExpr},
			&spec.TAnswer{Circuit: spec.ScopeID(cv), FrameID: "f1", Peer: "b"},
			&spec.TTail{Circuit: spec.ScopeID(cv), Sender: "a", FrameID: "f2", AccLen: nExpr},
			&spec.TEndpoint{Circuit: spec.ScopeID(cv), Protocol: "P", Role: "a", State: "S0"},
			&spec.TTicket{Mesh: spec.ScopeID(cv), ID: "t1", From: "a", To: "b", Payload: tVar},
			&spec.TRound{Mesh: spec.ScopeID(cv), ID: "r1", From: "a", Pool: "p", N: nExpr, Payload: tVar},
			&spec.TReply{Mesh: spec.ScopeID(cv), ID: "t1", From: "b", To: "a", Payload: tVar},
			&spec.TTally{RoundID: spec.ScopeID(cv), N: nExpr},
		}}
		w1 := spec.Predicate{Kind: spec.PredEq, TypeArg: tVar}
		c2 := spec.CGeq(spec.NatVar(nv), spec.NatConst(1))
		w2 := spec.Predicate{Constraint: &c2}
		wheres := []spec.Predicate{w1, w2}
		if reverseWhere {
			wheres = []spec.Predicate{w2, w1}
		}
		return &spec.ModuleIR{
			Module: "m",
			Refrains: []spec.RefrainIR{{
				Export: true,
				Name:   "first",
				Params: []spec.Binder{
					{Name: tv, Kind: spec.Kind{Tag: spec.KindData}},
					{Name: nv, Kind: spec.Kind{Tag: spec.KindNat}},
					{Name: dv, Kind: spec.Kind{Tag: spec.KindDim}},
					{Name: lv, Kind: spec.Kind{Tag: spec.KindLabel}},
					{Name: cv, Kind: spec.Kind{Tag: spec.KindScope}},
				},
				Where: wheres,
				Args:  []spec.ParamIR{{Name: "p", Type: pageT}, {Name: "b", Type: bundleT}},
				Ret:   &spec.TOption{Elem: tVar},
				Effects: spec.EffectRow{Items: []spec.Effect{
					{Kind: spec.EffSend, Index: cv},
					{Kind: spec.EffRead},
				}},
			}},
		}
	}

	d1, err := reg.ComputeInterfaceDigest(makeMod("T", "N", "D", "L", "C", "x", false, false))
	if err != nil {
		t.Fatalf("d1: %v", err)
	}
	d2, err := reg.ComputeInterfaceDigest(makeMod("U", "M", "V", "K", "A", "y", true, true))
	if err != nil {
		t.Fatalf("d2: %v", err)
	}
	if d1 != d2 {
		t.Fatalf("expected alpha-equivalent / normalized digests to match: %s vs %s", d1, d2)
	}

	// GADT RetArgs sensitivity.
	reqID := spec.NominalID{Module: "m", Name: "Request"}
	makeGADT := func(ret spec.Type) *spec.ModuleIR {
		return &spec.ModuleIR{
			Module: "m",
			Choices: []spec.ChoiceDefIR{{
				Export: true,
				ID:     reqID,
				IsGADT: true,
				Params: []spec.Binder{{Name: "R", Kind: spec.Kind{Tag: spec.KindType}}},
				Variants: []spec.VariantIR{{
					Name:    "Ping",
					Tag:     0,
					RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindType}, Type: ret}},
				}},
			}},
		}
	}
	g1 := makeGADT(&spec.TPrim{Kind: spec.PrimBool})
	g2 := makeGADT(&spec.TPrim{Kind: spec.PrimUnit})
	td1, _ := reg.ComputeTypeDigests(g1)
	td2, _ := reg.ComputeTypeDigests(g2)
	if td1[reqID.String()] == td2[reqID.String()] {
		t.Fatalf("expected GADT RetArgs change to alter type digest")
	}
	id1, _ := reg.ComputeInterfaceDigest(g1)
	id2, _ := reg.ComputeInterfaceDigest(g2)
	if id1 == id2 {
		t.Fatalf("expected GADT RetArgs change to alter interface digest")
	}

	// Depth, Cost, and Control sensitivity (and CostSummary zero-value equivalence).
	base := makeMod("T", "N", "D", "L", "C", "x", false, false)
	baseZeroCost := makeMod("T", "N", "D", "L", "C", "x", false, false)
	baseZeroCost.Refrains[0].Cost = spec.ZeroCost()
	baseZeroCost.Refrains[0].Cost.Cumulative["steps"] = big.NewInt(0)
	dz1, _ := reg.ComputeInterfaceDigest(base)
	dz2, _ := reg.ComputeInterfaceDigest(baseZeroCost)
	if dz1 != dz2 {
		t.Fatalf("expected empty and zero CostSummary to hash identically")
	}

	withDepth := makeMod("T", "N", "D", "L", "C", "x", false, false)
	depth := uint64(4)
	withDepth.Refrains[0].Depth = &depth
	if dd, _ := reg.ComputeInterfaceDigest(withDepth); dd == dz1 {
		t.Fatalf("expected Depth change to alter interface digest")
	}

	withCost := makeMod("T", "N", "D", "L", "C", "x", false, false)
	withCost.Refrains[0].Cost = spec.ZeroCost()
	withCost.Refrains[0].Cost.Cumulative["steps"] = big.NewInt(5)
	if dc, _ := reg.ComputeInterfaceDigest(withCost); dc == dz1 {
		t.Fatalf("expected Cost change to alter interface digest")
	}

	withCtrl := makeMod("T", "N", "D", "L", "C", "x", false, false)
	withCtrl.Refrains[0].Control.SendsMessage = true
	if dctrl, _ := reg.ComputeInterfaceDigest(withCtrl); dctrl == dz1 {
		t.Fatalf("expected Control change to alter interface digest")
	}

	// Protocol Terminals & RefLabel sensitivity (plus terminal ordering invariance).
	makeProto := func(terminals []string, refLabel string) *spec.ModuleIR {
		return &spec.ModuleIR{
			Module: "m",
			Protocols: []spec.ProtocolDefIR{{
				Export: true,
				ID:     spec.NominalID{Module: "m", Name: "QA"},
				Roles:  []string{"a", "b"},
				Transitions: []spec.ProtocolTransitionIR{{
					From: "Start", Sender: "a", Receiver: "b", Act: "which",
					Payload: &spec.TPrim{Kind: spec.PrimBool}, RefLabel: refLabel, To: "Wait",
				}},
				Terminals: terminals,
			}},
		}
	}
	p1, _ := reg.ComputeInterfaceDigest(makeProto([]string{"Done", "Abort"}, "q"))
	p1Reordered, _ := reg.ComputeInterfaceDigest(makeProto([]string{"Abort", "Done"}, "q"))
	if p1 != p1Reordered {
		t.Fatalf("expected Protocol.Terminals ordering invariance")
	}
	if p2, _ := reg.ComputeInterfaceDigest(makeProto([]string{"Done"}, "q")); p2 == p1 {
		t.Fatalf("expected Protocol.Terminals change to alter interface digest")
	}
	if p3, _ := reg.ComputeInterfaceDigest(makeProto([]string{"Done", "Abort"}, "q2")); p3 == p1 {
		t.Fatalf("expected transition RefLabel change to alter interface digest")
	}
}
