package conformance

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/notation"
)

func TestConformance_Ch06_07(t *testing.T) {
	runChapters(t, "06", "07")
}

func init() {
	registerCase("T06-01", c06_T06_01)
	registerCase("T06-02", c06_T06_02)
	registerCase("T06-03", c06_T06_03)
	registerCase("T06-04", c06_T06_04)
	registerCase("T06-05", c06_T06_05)
	registerCase("T06-06", c06_T06_06)
	registerCase("T06-07", c06_T06_07)
	registerCase("T06-08", c06_T06_08)
	registerCase("T06-09", c06_T06_09)
	registerCase("T06-10", c06_T06_10)
	registerCase("T06-11", c06_T06_11)
	registerCase("T06-12", c06_T06_12)
	registerCase("T06-13", c06_T06_13)
	registerCase("T06-14", c06_T06_14)
	registerCase("T06-15", c06_T06_15)

	registerCase("T07-01", c06_T07_01)
	registerCase("T07-02", c06_T07_02)
	registerCase("T07-03", c06_T07_03)
	registerCase("T07-04", c06_T07_04)
	registerCase("T07-05", c06_T07_05)
	registerCase("T07-06", c06_T07_06)
	registerCase("T07-07", c06_T07_07)
	registerCase("T07-08", c06_T07_08)
	registerCase("T07-09", c06_T07_09)
	registerCase("T07-10", c06_T07_10)
}

func c06_T06_01(t *testing.T, tc CatalogCase) {
	u65 := spelling.EncodeUInt(65)
	aToks, err := spelling.EncodeAscii("A")
	if err != nil {
		t.Fatalf("%s EncodeAscii(\"A\"): %v", tc.ID, err)
	}
	if !spelling.SameTokens(u65, aToks) {
		t.Fatalf("%s expected same_tokens(%v, %v) == true", tc.ID, u65, aToks)
	}
	if got := notation.Spell(u65); got != "<04><01>" {
		t.Fatalf("%s expected <04><01>, got %s", tc.ID, got)
	}

	src := `fari 4
decision check_tokens() -> Bool ! {}
    return same_tokens(<04><01>, <04><01>)
end
`
	assertAdmitSource(t, tc, src, defaultProf())
	res, err := fari4.Play([]byte(src), "check_tokens", defaultProf())
	if err != nil {
		t.Fatalf("%s Play: %v", tc.ID, err)
	}
	if !res.Value.Bool {
		t.Fatalf("%s expected Play result true, got %+v", tc.ID, res.Value)
	}

	// Nearest-invalid companion: typed equality across distinct semantic types is rejected.
	badEq := `fari 4
refrain bad_eq() -> Bool ! {}
    return eq(65, "A")
end
`
	_, err = fari4.CheckWithProfile([]byte(badEq), tc.ID+"_companion.fari", defaultProf())
	if code, ok := extractDiagCode(err); !ok || code != spec.ErrType {
		t.Fatalf("%s companion eq(65,\"A\") expected F4-TYPE, got %v", tc.ID, err)
	}
}

func c06_T06_02(t *testing.T, tc CatalogCase) {
	badSrc := `fari 4
refrain bad_eq() -> Bool ! {}
    return eq(65, "A")
end
`
	assertRejectSource(t, tc, badSrc, defaultProf())

	// Nearest-valid companions: common comparable types admit cleanly.
	validUInt := `fari 4
refrain ok_uint() -> Bool ! {}
    return eq(65, 65)
end
`
	assertAdmitSource(t, tc, validUInt, defaultProf())

	validAscii := `fari 4
refrain ok_ascii() -> Bool ! {}
    return eq("A", "A")
end
`
	assertAdmitSource(t, tc, validAscii, defaultProf())
}

func c06_T06_03(t *testing.T, tc CatalogCase) {
	got, err := spelling.DecodeAscii([]uint16{4, 1})
	if err != nil || got != "A" {
		t.Fatalf("%s DecodeAscii(<04><01>) = (%q, %v), want (\"A\", nil)", tc.ID, got, err)
	}
	reenc, err := spelling.EncodeAscii(got)
	if err != nil || !spelling.SameTokens(reenc, []uint16{4, 1}) {
		t.Fatalf("%s EncodeAscii(\"A\") = (%v, %v), want [4 1]", tc.ID, reenc, err)
	}

	src := `fari 4
refrain dec_ascii() -> Result<Ascii<1, 1>, DecodeFault> ! {}
    return decode::<Ascii<1, 1>>(<04><01>)
end
`
	assertAdmitSource(t, tc, src, defaultProf())

	// Nearest-invalid companion: valid nibbles encoding non-printable ASCII 0x1f must fail.
	if _, err := spelling.DecodeAscii([]uint16{1, 15}); err == nil {
		t.Fatalf("%s expected non-printable 0x1f rejection", tc.ID)
	}
}

func c06_T06_04(t *testing.T, tc CatalogCase) {
	got, err := spelling.DecodeUInt([]uint16{4, 1})
	if err != nil || got != 65 {
		t.Fatalf("%s DecodeUInt(<04><01>) = (%d, %v), want (65, nil)", tc.ID, got, err)
	}
	reenc := spelling.EncodeUInt(got)
	if !spelling.SameTokens(reenc, []uint16{4, 1}) {
		t.Fatalf("%s EncodeUInt(65) = %v, want [4 1]", tc.ID, reenc)
	}

	src := `fari 4
refrain dec_uint() -> Result<UInt, DecodeFault> ! {}
    return decode::<UInt>(<04><01>)
end
`
	assertAdmitSource(t, tc, src, defaultProf())

	// Nearest boundary valid UInt: zero is a single <00>.
	if z, err := spelling.DecodeUInt([]uint16{0}); err != nil || z != 0 {
		t.Fatalf("%s DecodeUInt(<00>) = (%d, %v), want (0, nil)", tc.ID, z, err)
	}
}

func c06_T06_05(t *testing.T, tc CatalogCase) {
	if got, err := spelling.DecodeUInt([]uint16{0, 1}); err == nil {
		t.Fatalf("%s DecodeUInt(<00><01>) unexpectedly succeeded: %d", tc.ID, got)
	}
	// Nearest-valid companions: single-nibble 0 and minimal 1 without leading zero.
	if v, err := spelling.DecodeUInt([]uint16{1}); err != nil || v != 1 {
		t.Fatalf("%s nearest-valid DecodeUInt(<01>) = (%d, %v), want (1, nil)", tc.ID, v, err)
	}
	if v, err := spelling.DecodeUInt([]uint16{0}); err != nil || v != 0 {
		t.Fatalf("%s nearest-valid DecodeUInt(<00>) = (%d, %v), want (0, nil)", tc.ID, v, err)
	}
}

func c06_T06_06(t *testing.T, tc CatalogCase) {
	if got, err := spelling.DecodeAscii([]uint16{16, 1}); err == nil {
		t.Fatalf("%s DecodeAscii(<16><01>) unexpectedly succeeded: %q", tc.ID, got)
	}
	// Nearest-valid companions: valid nibble pairs in printable ASCII 32..126.
	if got, err := spelling.DecodeAscii([]uint16{4, 1}); err != nil || got != "A" {
		t.Fatalf("%s nearest-valid DecodeAscii(<04><01>) = (%q, %v), want (\"A\", nil)", tc.ID, got, err)
	}
	if got, err := spelling.DecodeAscii([]uint16{7, 14}); err != nil || got != "~" {
		t.Fatalf("%s nearest-valid DecodeAscii(<07><14>) = (%q, %v), want (\"~\", nil)", tc.ID, got, err)
	}
}

func c06_T06_07(t *testing.T, tc CatalogCase) {
	if got, err := spelling.DecodeAscii([]uint16{4}); err == nil {
		t.Fatalf("%s DecodeAscii(<04>) unexpectedly succeeded: %q", tc.ID, got)
	}
	// Nearest-valid companions: even nibble counts (0 and 2 nibbles).
	if got, err := spelling.DecodeAscii([]uint16{4, 1}); err != nil || got != "A" {
		t.Fatalf("%s nearest-valid DecodeAscii(<04><01>) = (%q, %v), want (\"A\", nil)", tc.ID, got, err)
	}
	if got, err := spelling.DecodeAscii(nil); err != nil || got != "" {
		t.Fatalf("%s nearest-valid DecodeAscii(nil) = (%q, %v), want (\"\", nil)", tc.ID, got, err)
	}
}

func c06_T06_08(t *testing.T, tc CatalogCase) {
	if got, err := spelling.DecodeBool([]uint16{2}); err == nil {
		t.Fatalf("%s DecodeBool(<02>) unexpectedly succeeded: %v", tc.ID, got)
	}
	// Nearest-valid companions: <00> -> false, <01> -> true.
	if got, err := spelling.DecodeBool([]uint16{0}); err != nil || got {
		t.Fatalf("%s nearest-valid DecodeBool(<00>) = (%v, %v), want (false, nil)", tc.ID, got, err)
	}
	if got, err := spelling.DecodeBool([]uint16{1}); err != nil || !got {
		t.Fatalf("%s nearest-valid DecodeBool(<01>) = (%v, %v), want (true, nil)", tc.ID, got, err)
	}
}

func c06_T06_09(t *testing.T, tc CatalogCase) {
	reg := spelling.NewRegistry()
	doorID := spec.NominalID{Module: "main", Name: "Door"}
	reg.RegisterChoice(spec.ChoiceDefIR{
		ID: doorID,
		Variants: []spec.VariantIR{
			{Name: "Closed", Tag: 0},
			{
				Name: "Open",
				Tag:  1,
				Fields: []spec.FieldIR{
					{Name: "label", Type: &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(8)}},
				},
			},
		},
	})
	doorT := &spec.TNominal{ID: doorID}

	raw, err := reg.EncodePacked1(doorT, spelling.ChoiceValue{Tag: 1, Fields: []any{"A"}})
	if err != nil {
		t.Fatalf("%s EncodePacked1(Open(\"A\")): %v", tc.ID, err)
	}
	if hex.EncodeToString(raw) != "010141" {
		t.Fatalf("%s Open(\"A\") bytes = %x, want 010141", tc.ID, raw)
	}
	glyphs := spelling.BytesToNibbles(raw)
	if got := notation.Spell(glyphs); got != "<00><01><00><01><04><01>" {
		t.Fatalf("%s Open(\"A\") glyphs = %s, want <00><01><00><01><04><01>", tc.ID, got)
	}
	backBytes, err := spelling.NibblesToBytes(glyphs)
	if err != nil || !bytes.Equal(backBytes, raw) {
		t.Fatalf("%s NibblesToBytes mismatch: %v %v", tc.ID, backBytes, err)
	}
	dec, err := reg.DecodePacked1(doorT, backBytes)
	if err != nil || !reflect.DeepEqual(dec, spelling.ChoiceValue{Tag: 1, Fields: []any{"A"}}) {
		t.Fatalf("%s DecodePacked1(01 01 41) = (%#v, %v)", tc.ID, dec, err)
	}

	// Verify Chapter 06 Window<Door, 32> nibble bound = 2*(1 + 32*10) = 642.
	winT := &spec.TSeq{Elem: doorT, Low: spec.NatConst(0), High: spec.NatConst(32)}
	winDesc, diag := reg.DerivePacked1(winT, "nibbles", spec.Span{})
	if diag != nil || winDesc.MaxUnits != 642 {
		t.Fatalf("%s Window<Door,32> nibbles = (%+v, %v), want MaxUnits=642", tc.ID, winDesc, diag)
	}

	// Nearest companion: Closed (tag 0) encodes to single byte 0x00 and Fari 4 source derives [2, 20] nibbles.
	closedRaw, err := reg.EncodePacked1(doorT, spelling.ChoiceValue{Tag: 0})
	if err != nil || !bytes.Equal(closedRaw, []byte{0x00}) {
		t.Fatalf("%s EncodePacked1(Closed) = (%x, %v), want 00", tc.ID, closedRaw, err)
	}
	src := `fari 4
choice Door
    Closed
    Open(label: Ascii<1, 8>)
end

refrain door_codec() -> Unit ! {}
    _ = derive_packed1::<Door>()
    return ()
end
`
	mod := assertAdmitSource(t, tc, src, defaultProf())
	if len(mod.CodecDescs) != 1 || mod.CodecDescs[0].MinUnits != 2 || mod.CodecDescs[0].MaxUnits != 20 {
		t.Fatalf("%s unexpected CodecDescs: %+v", tc.ID, mod.CodecDescs)
	}
}

func c06_T06_10(t *testing.T, tc CatalogCase) {
	reg := spelling.NewRegistry()
	asciiT := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(8)}
	utf8T := &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(1), High: spec.NatConst(8)}

	if v, err := reg.DecodePacked1(asciiT, []byte{0x81, 0x00, 'A'}); err == nil {
		t.Fatalf("%s Ascii accepted non-minimal length 81 00: %#v", tc.ID, v)
	}
	if v, err := reg.DecodePacked1(utf8T, []byte{0x81, 0x00, 'A'}); err == nil {
		t.Fatalf("%s Utf8 accepted non-minimal length 81 00: %#v", tc.ID, v)
	}

	// Nearest-valid companion: minimal length 0x01 followed by 'A'.
	gotA, err := reg.DecodePacked1(asciiT, []byte{0x01, 'A'})
	if err != nil || gotA != "A" {
		t.Fatalf("%s nearest-valid Ascii decode = (%#v, %v), want \"A\"", tc.ID, gotA, err)
	}
	gotU, err := reg.DecodePacked1(utf8T, []byte{0x01, 'A'})
	if err != nil || gotU != "A" {
		t.Fatalf("%s nearest-valid Utf8 decode = (%#v, %v), want \"A\"", tc.ID, gotU, err)
	}
}

func c06_T06_11(t *testing.T, tc CatalogCase) {
	badSrc := `fari 4
refrain open_codec<R: Row>() -> Unit ! {}
    _ = derive_packed1::<{id: Bool, ..R}>()
    return ()
end
`
	assertRejectSource(t, tc, badSrc, defaultProf())

	reg := spelling.NewRegistry()
	openRow := &spec.TRecord{
		Fields: []spec.RowField{{Name: "id", Type: &spec.TPrim{Kind: spec.PrimBool}}},
		Tail:   "R",
	}
	_, diag := reg.DerivePacked1(openRow, "bytes", spec.Span{})
	assertRejectDiag(t, tc, diag)

	// Nearest-valid companion: closed record derives Packed1 cleanly.
	validSrc := `fari 4
refrain closed_codec() -> Codec<{id: Bool}, Glyph<16>, 2, 2> ! {}
    return derive_packed1::<{id: Bool}>()
end
`
	assertAdmitSource(t, tc, validSrc, defaultProf())
}

func c06_T06_12(t *testing.T, tc CatalogCase) {
	badSrc := `fari 4
refrain stream_too_big(s: Ascii<1, 65536>) -> Unit ! {}
    _ = encode::<legacy_ascii>(s, "stream")
    return ()
end
`
	assertRejectSource(t, tc, badSrc, defaultProf())

	reg := spelling.NewRegistry()
	bigAscii := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(65536)}
	diag := reg.CheckWireFit(bigAscii, "legacy_ascii", true, defaultProf(), spec.Span{})
	assertRejectDiag(t, tc, diag)
	if !strings.Contains(diag.Message, "131072") {
		t.Fatalf("%s expected 131072 symbols in diagnostic, got: %s", tc.ID, diag.Message)
	}

	// Nearest-valid companions: Ascii<1,32768> fits one 65536-symbol stream; Ascii<1,2048> fits one 4096-symbol frame.
	validStream := `fari 4
refrain stream_fits(s: Ascii<1, 32768>) -> Unit ! {}
    _ = encode::<legacy_ascii>(s, "stream")
    return ()
end
`
	assertAdmitSource(t, tc, validStream, defaultProf())

	validFrame := `fari 4
refrain frame_fits(s: Ascii<1, 2048>) -> Unit ! {}
    _ = encode::<legacy_ascii>(s)
    return ()
end
`
	assertAdmitSource(t, tc, validFrame, defaultProf())
}

func c06_T06_13(t *testing.T, tc CatalogCase) {
	src := `fari 4
refrain max_payload_pcm() -> PCM<32000, 2, 16777216> ! {}
    return payload_pcm(65536)
end
`
	mod := assertAdmitSource(t, tc, src, defaultProf())
	if got := mod.Explain.CostContributors["payload_pcm_bytes"]; got != "67108864" {
		t.Fatalf("%s payload_pcm_bytes = %q, want 67108864", tc.ID, got)
	}

	cells, pcmBytes, ms, ok := spelling.PayloadPCMBytes(65536)
	if !ok || cells != 131072 || pcmBytes != 67108864 || ms != 524288 {
		t.Fatalf("%s PayloadPCMBytes(65536) = (%d, %d, %d, %v), want (131072, 67108864, 524288, true)",
			tc.ID, cells, pcmBytes, ms, ok)
	}

	// Nearest-invalid companion: 65537 tokens exceeds stream audio score cap with F4-SIZE.
	if _, _, _, ok := spelling.PayloadPCMBytes(65537); ok {
		t.Fatalf("%s PayloadPCMBytes(65537) should fail", tc.ID)
	}
	overSrc := `fari 4
refrain over_payload_pcm() -> Unit ! {}
    _ = payload_pcm(65537)
    return ()
end
`
	_, err := fari4.CheckWithProfile([]byte(overSrc), tc.ID+"_companion.fari", defaultProf())
	if code, ok := extractDiagCode(err); !ok || code != spec.ErrSize {
		t.Fatalf("%s companion payload_pcm(65537) expected F4-SIZE, got %v", tc.ID, err)
	}
}

func c06_T06_14(t *testing.T, tc CatalogCase) {
	answerPath := filepath.Join(repoRoot(t), "examples", "fari3", "answer.fari")
	src, err := os.ReadFile(answerPath)
	if err != nil {
		t.Fatalf("%s read %s: %v", tc.ID, answerPath, err)
	}
	bLen, gMatches, cells, pcmBytes, ms := spelling.SourcePCMBytes(src)
	if bLen != 189 || gMatches != 5 || cells != 216 || pcmBytes != 110592 || ms != 864 {
		t.Fatalf("%s SourcePCMBytes = (B=%d, G=%d, cells=%d, pcm=%d, ms=%d), want (189, 5, 216, 110592, 864)",
			tc.ID, bLen, gMatches, cells, pcmBytes, ms)
	}

	ss, err := spelling.RenderSourceScore(src)
	if err != nil {
		t.Fatalf("%s RenderSourceScore: %v", tc.ID, err)
	}
	const wavHeaderBytes = 44
	if gotPCM := uint64(len(ss.WAV) - wavHeaderBytes); gotPCM != 110592 {
		t.Fatalf("%s measured PCM bytes = %d, want 110592", tc.ID, gotPCM)
	}
	recovered, err := ss.ReadSource()
	if err != nil || !spelling.SameSource(recovered, src) {
		t.Fatalf("%s ReadSource round-trip mismatch: err=%v", tc.ID, err)
	}

	// Verify Fari 4 source_pcm() reports consistent formula sizing.
	f4Src := `fari 4
refrain self_pcm() -> PCM<32000, 2, 16000> ! {}
    return source_pcm()
end
`
	_, _, _, wantSelfPCM, _ := spelling.SourcePCMBytes([]byte(f4Src))
	mod, err := fari4.CheckWithProfile([]byte(f4Src), tc.ID+"_f4.fari", defaultProf())
	if err != nil {
		t.Fatalf("%s source_pcm() CheckWithProfile: %v", tc.ID, err)
	}
	if got := mod.Explain.CostContributors["source_pcm_bytes"]; got == "" {
		t.Fatalf("%s missing source_pcm_bytes in Explain", tc.ID)
	} else if wantSelfPCM != 512*125 || got != "64000" {
		t.Fatalf("%s self source_pcm_bytes = %q (formula=%d), want 64000", tc.ID, got, wantSelfPCM)
	}
}

func c06_T06_15(t *testing.T, tc CatalogCase) {
	badReturnSrc := `fari 4
refrain pass_decoded<S: Scope>(ev: DecodedEvent<say>) -> Ref<S, f1, a, say> ! {}
    return ev
end
`
	assertRejectSource(t, tc, badReturnSrc, defaultProf())

	badVerifySrc := `fari 4
refrain verify_decoded(ev: DecodedEvent<say>) -> Bool ! {}
    return verify_receipt(ev)
end
`
	assertRejectSource(t, tc, badVerifySrc, defaultProf())

	assertRejectDiag(t, tc, spelling.CheckLiveReceipt(&spec.TDecodedEvent{Kind: "say"}, spec.Span{}))
	assertRejectDiag(t, tc, spelling.CheckLiveReceipt(&spec.TSimulatedReceipt{Kind: "say"}, spec.Span{}))

	// Nearest-valid companion: live Ref receipt passes both return and verify_receipt.
	validSrc := `fari 4
refrain pass_live<S: Scope>(r: Ref<S, f1, a, say>) -> Bool ! {}
    return verify_receipt(r)
end
`
	assertAdmitSource(t, tc, validSrc, defaultProf())
}

func c06_T07_01(t *testing.T, tc CatalogCase) {
	src := `fari 4
refrain mem_trace() -> Unit ! {}
    alloc(48)
    free(32)
    alloc(40)
    free(56)
    return ()
end
`
	mod := assertAdmitSource(t, tc, src, defaultProf())
	cs := mod.Refrains[0].Cost
	if got := cs.Cumulative["alloc_bytes"].Int64(); got != 88 {
		t.Fatalf("%s C = %d, want 88", tc.ID, got)
	}
	if got := cs.Peak["alloc_bytes"].Int64(); got != 56 {
		t.Fatalf("%s P = %d, want 56", tc.ID, got)
	}
	if got := cs.DeltaLow["alloc_bytes"].Int64(); got != 0 {
		t.Fatalf("%s DeltaLow = %d, want 0", tc.ID, got)
	}
	if got := cs.DeltaHigh["alloc_bytes"].Int64(); got != 0 {
		t.Fatalf("%s DeltaHigh = %d, want 0", tc.ID, got)
	}

	// Profile restricting peak memory to 64 accepts; total allocation 64 rejects with F4-BUDGET.
	peakProf := defaultProf()
	peakProf.MaxPeakAllocBytes = 64
	assertAdmitSource(t, tc, src, peakProf)

	totalProf := defaultProf()
	totalProf.MaxTotalAllocBytes = 64
	_, err := fari4.CheckWithProfile([]byte(src), tc.ID+"_total64.fari", totalProf)
	if code, ok := extractDiagCode(err); !ok || code != spec.ErrBudget {
		t.Fatalf("%s total=64 expected F4-BUDGET, got %v", tc.ID, err)
	}

	// Also verify explicit KiB unit literals scale consistently (88 KiB, peak 56 KiB, delta 0).
	kibSrc := `fari 4
refrain mem_trace_kib() -> Unit ! {}
    alloc(48KiB)
    free(32KiB)
    alloc(40KiB)
    free(56KiB)
    return ()
end
`
	kibMod := assertAdmitSource(t, tc, kibSrc, defaultProf())
	kibCS := kibMod.Refrains[0].Cost
	if got := kibCS.Cumulative["alloc_bytes"].Int64(); got != 88*1024 {
		t.Fatalf("%s KiB C = %d, want %d", tc.ID, got, 88*1024)
	}
	if got := kibCS.Peak["alloc_bytes"].Int64(); got != 56*1024 {
		t.Fatalf("%s KiB P = %d, want %d", tc.ID, got, 56*1024)
	}
	if got := kibCS.DeltaHigh["alloc_bytes"].Int64(); got != 0 {
		t.Fatalf("%s KiB Delta = %d, want 0", tc.ID, got)
	}
}

func c06_T07_02(t *testing.T, tc CatalogCase) {
	badSrc := `fari 4
refrain ui_grid() -> Unit ! {}
    mount(32, 32)
    return ()
end
`
	_, err := fari4.CheckWithProfile([]byte(badSrc), tc.ID+".fari", spec.CompactProfile())
	assertRejectErr(t, tc, err)
	if !strings.Contains(err.Error(), "1024") {
		t.Fatalf("%s expected 1024 mounted occurrences in diagnostic, got: %v", tc.ID, err)
	}

	total, diag := cost.NewAnalyzer().CheckMounted(32, 32, spec.CompactProfile(), spec.Span{})
	if total != 1024 {
		t.Fatalf("%s CheckMounted total = %d, want 1024", tc.ID, total)
	}
	assertRejectDiag(t, tc, diag)

	// Nearest-valid companions: 2*32=64 fits compact cap 80; 32*32=1024 fits reference cap 4096.
	compactOK := `fari 4
refrain ui_grid_ok() -> Unit ! {}
    mount(2, 32)
    return ()
end
`
	assertAdmitSource(t, tc, compactOK, spec.CompactProfile())
	assertAdmitSource(t, tc, badSrc, defaultProf())
}

func c06_T07_03(t *testing.T, tc CatalogCase) {
	an := cost.NewAnalyzer()
	nodes := []spec.ActivationNode{
		{ID: "eviction"},
		{ID: "load"},
		{ID: "insert"},
	}
	edges := []spec.ActivationEdge{
		{From: "eviction", To: "load", DecreasesRank: true, FanOut: 1},
		{From: "load", To: "insert", DecreasesRank: true, FanOut: 1},
		{From: "insert", To: "eviction", DecreasesRank: true, FanOut: 1},
	}
	diag := an.CheckCausalGraph(nodes, edges, spec.Span{})
	assertRejectDiag(t, tc, diag)
	if diag.Witness == "" {
		t.Fatalf("%s expected non-empty cycle witness in F4-CAUSE diagnostic", tc.ID)
	}

	// Nearest-valid companion: break the feedback edge back to eviction.
	validEdges := edges[:2]
	if d := an.CheckCausalGraph(nodes, validEdges, spec.Span{}); d != nil {
		t.Fatalf("%s nearest-valid acyclic cache pipeline rejected: %v", tc.ID, d)
	}
}

func c06_T07_04(t *testing.T, tc CatalogCase) {
	an := cost.NewAnalyzer()
	nodes := []spec.ActivationNode{
		{ID: "parent_clock", ExternalRoot: true},
		{ID: "child", RenewsBudget: true},
	}
	edges := []spec.ActivationEdge{
		{From: "parent_clock", To: "child", DecreasesRank: true, FanOut: 1},
	}
	assertRejectDiag(t, tc, an.CheckCausalGraph(nodes, edges, spec.Span{}))

	anim, diag := cost.NewAnimation("parent_anim", 1000, 3, defaultProf(), spec.Span{})
	if diag != nil {
		t.Fatalf("%s NewAnimation: %v", tc.ID, diag)
	}
	assertRejectDiag(t, tc, anim.RequestChildRestart("child", spec.Span{}))

	// Nearest-valid companion: child consumes parent's remaining allowance without renewal.
	validNodes := []spec.ActivationNode{
		{ID: "parent_clock", ExternalRoot: true},
		{ID: "child", RenewsBudget: false},
	}
	if d := an.CheckCausalGraph(validNodes, edges, spec.Span{}); d != nil {
		t.Fatalf("%s nearest-valid non-renewing child rejected: %v", tc.ID, d)
	}
}

func c06_T07_05(t *testing.T, tc CatalogCase) {
	an := cost.NewAnalyzer()
	nodes := []spec.ActivationNode{
		{ID: "measure"},
		{ID: "child"},
		{ID: "resize"},
	}
	edges := []spec.ActivationEdge{
		{From: "measure", To: "child", DecreasesRank: true, FanOut: 1},
		{From: "child", To: "resize", DecreasesRank: true, FanOut: 1},
		{From: "resize", To: "measure", DecreasesRank: true, FanOut: 1},
	}
	diag := an.CheckCausalGraph(nodes, edges, spec.Span{})
	assertRejectDiag(t, tc, diag)
	if diag.Witness == "" {
		t.Fatalf("%s expected cycle witness in F4-CAUSE diagnostic", tc.ID)
	}

	// Nearest-valid companion: single-pass layout measure -> child -> resize without re-measuring parent.
	if d := an.CheckCausalGraph(nodes, edges[:2], spec.Span{}); d != nil {
		t.Fatalf("%s nearest-valid acyclic layout pass rejected: %v", tc.ID, d)
	}
}

func c06_T07_06(t *testing.T, tc CatalogCase) {
	an := cost.NewAnalyzer()
	nodes := []spec.ActivationNode{
		{ID: "ambient_clock", AmbientClock: true},
		{ID: "render"},
	}
	edges := []spec.ActivationEdge{
		{From: "ambient_clock", To: "render", DecreasesRank: true, FanOut: 1},
	}
	assertRejectDiag(t, tc, an.CheckCausalGraph(nodes, edges, spec.Span{}))

	// Nearest-valid companion: explicit external root enables the ambient clock.
	rootedNodes := []spec.ActivationNode{
		{ID: "attach", ExternalRoot: true},
		{ID: "ambient_clock", AmbientClock: true},
		{ID: "render"},
	}
	rootedEdges := []spec.ActivationEdge{
		{From: "attach", To: "ambient_clock", DecreasesRank: true, FanOut: 1},
		{From: "ambient_clock", To: "render", DecreasesRank: true, FanOut: 1},
	}
	if d := an.CheckCausalGraph(rootedNodes, rootedEdges, spec.Span{}); d != nil {
		t.Fatalf("%s nearest-valid rooted clock rejected: %v", tc.ID, d)
	}
}

func c06_T07_07(t *testing.T, tc CatalogCase) {
	surf := cost.NewSurface("main", "A")
	surf.Stage(surf.Generation, "B", cost.Rect{X: 0, Y: 0, W: 10, H: 10})
	surf.Stage(surf.Generation, "A", cost.Rect{X: 0, Y: 0, W: 10, H: 10})
	if committed := surf.Tick(100); committed || surf.CommitCount != 0 || surf.Displayed != "A" {
		t.Fatalf("%s expected zero visual commits on A->B->A, got committed=%v count=%d displayed=%q",
			tc.ID, committed, surf.CommitCount, surf.Displayed)
	}
	if surf.ActiveHandles() != 0 {
		t.Fatalf("%s expected 0 active handles after tick, got %d", tc.ID, surf.ActiveHandles())
	}

	// Nearest companion: A -> B without reverting commits exactly once.
	surfChanged := cost.NewSurface("changed", "A")
	surfChanged.Stage(surfChanged.Generation, "B", cost.Rect{X: 0, Y: 0, W: 10, H: 10})
	if committed := surfChanged.Tick(100); !committed || surfChanged.CommitCount != 1 || surfChanged.Displayed != "B" {
		t.Fatalf("%s companion A->B expected 1 commit, got committed=%v count=%d displayed=%q",
			tc.ID, committed, surfChanged.CommitCount, surfChanged.Displayed)
	}
}

func c06_T07_08(t *testing.T, tc CatalogCase) {
	surf := cost.NewSurface("task-surface", "idle")
	key := cost.ShareKey{
		Op:         "classify_task",
		Params:     "v1",
		InputID:    "task-42",
		Revision:   1,
		Authority:  "surface",
		Label:      spec.PublicLabel(),
		Generation: surf.Generation,
	}
	classifyCalls := 0
	eval := func() any {
		classifyCalls++
		return "urgent"
	}
	badge, hit1 := surf.Share.GetOrCompute(key, eval)
	count, hit2 := surf.Share.GetOrCompute(key, eval)
	if hit1 || !hit2 || classifyCalls != 1 {
		t.Fatalf("%s expected shared hit on second consumer: hit1=%v hit2=%v calls=%d", tc.ID, hit1, hit2, classifyCalls)
	}
	if surf.Share.Computations != 1 || surf.Share.Materializations != 2 {
		t.Fatalf("%s got computations=%d materializations=%d, want 1 and 2",
			tc.ID, surf.Share.Computations, surf.Share.Materializations)
	}
	surf.Stage(surf.Generation, badge.(string)+"|"+count.(string), cost.Rect{X: 0, Y: 0, W: 100, H: 24})
	if committed := surf.Tick(100); !committed || surf.CommitCount != 1 {
		t.Fatalf("%s expected 1 atomic commit, got committed=%v commits=%d", tc.ID, committed, surf.CommitCount)
	}

	// Nearest-invalid companion: cross-audience reuse of a private cached computation rejects with F4-FLOW.
	privKey := key
	privKey.InputID = "task-secret"
	privKey.Label = spec.SetLabel("alice")
	surf.Share.GetOrCompute(privKey, func() any { return "private-status" })
	otherAudience := privKey
	otherAudience.Label = spec.SetLabel("bob")
	if _, _, diag := surf.Share.AttachOrReject(otherAudience, spec.Span{}); diag == nil || diag.Code != spec.ErrFlow {
		t.Fatalf("%s companion cross-audience reuse expected F4-FLOW, got %v", tc.ID, diag)
	}
}

func c06_T07_09(t *testing.T, tc CatalogCase) {
	surf := cost.NewSurface("panel", "v0")
	oldGen := surf.Generation
	if !surf.Stage(oldGen, "pending-v1", cost.Rect{X: 0, Y: 0, W: 50, H: 20}) {
		t.Fatalf("%s initial Stage failed", tc.ID)
	}
	if !surf.EnqueueDelayedReply(oldGen, 500, "reply-v2", cost.Rect{X: 0, Y: 0, W: 50, H: 20}) {
		t.Fatalf("%s initial EnqueueDelayedReply failed", tc.ID)
	}

	surf.Detach()
	if !surf.Detached || surf.Generation == oldGen || surf.ActiveHandles() != 0 {
		t.Fatalf("%s post-Detach state invalid: detached=%v gen=%d handles=%d",
			tc.ID, surf.Detached, surf.Generation, surf.ActiveHandles())
	}
	if surf.Stage(oldGen, "late-stage") || surf.EnqueueDelayedReply(oldGen, 600, "late-reply") {
		t.Fatalf("%s stale generation accepted work after Detach", tc.ID)
	}
	if committed := surf.Tick(1000); committed || surf.CommitCount != 0 || surf.Displayed != "v0" {
		t.Fatalf("%s expected zero visual work after Detach, got committed=%v count=%d displayed=%q",
			tc.ID, committed, surf.CommitCount, surf.Displayed)
	}

	// Nearest companion: without Detach, the delayed reply commits cleanly when due.
	live := cost.NewSurface("panel-live", "v0")
	live.EnqueueDelayedReply(live.Generation, 500, "reply-v2", cost.Rect{X: 0, Y: 0, W: 50, H: 20})
	if committed := live.Tick(500); !committed || live.CommitCount != 1 || live.Displayed != "reply-v2" {
		t.Fatalf("%s companion delayed reply expected 1 commit, got committed=%v count=%d displayed=%q",
			tc.ID, committed, live.CommitCount, live.Displayed)
	}
}

func c06_T07_10(t *testing.T, tc CatalogCase) {
	badSrc := `fari 4
refrain bad_patch<S: Scope>(
    p1: Patch<S, R1, R2, Bool>,
    p2: Patch<S, R3, R4, Bool>
) -> Patch<S, R1, R4, Bool> ! {}
    return compose_patch(p1, p2)
end
`
	assertRejectSource(t, tc, badSrc, defaultProf())

	p1 := cost.Patch{Scope: "s1", From: 1, To: 2, Data: "a"}
	p2 := cost.Patch{Scope: "s1", From: 3, To: 4, Data: "b"}
	_, diag := cost.ComposePatch(p1, p2, spec.Span{})
	assertRejectDiag(t, tc, diag)

	// Nearest-valid companions: adjacent patches R1->R2 + R2->R3 and 1->2 + 2->3 admit cleanly.
	validSrc := `fari 4
refrain ok_patch<S: Scope>(
    p1: Patch<S, R1, R2, Bool>,
    p2: Patch<S, R2, R3, Bool>
) -> Patch<S, R1, R3, Bool> ! {}
    return compose_patch(p1, p2)
end
`
	assertAdmitSource(t, tc, validSrc, defaultProf())

	pAdj := cost.Patch{Scope: "s1", From: 2, To: 3, Data: "b"}
	composed, diag := cost.ComposePatch(p1, pAdj, spec.Span{})
	if diag != nil || composed.From != 1 || composed.To != 3 {
		t.Fatalf("%s nearest-valid ComposePatch failed: %+v diag=%v", tc.ID, composed, diag)
	}
}
