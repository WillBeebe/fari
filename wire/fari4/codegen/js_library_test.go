package codegen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func assertSafeJSOutput(t *testing.T, code []byte) {
	t.Helper()
	s := string(code)
	if !strings.Contains(s, "'use strict';") {
		t.Fatalf("emitted JS missing 'use strict';")
	}
	for _, forbidden := range []string{"innerHTML", "outerHTML", "document.write", "eval(", "new Function("} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("emitted JS contains forbidden unsafe primitive %q", forbidden)
		}
	}
}

func TestEmitJSLibraryStreamPolicyDeterminismAndTables(t *testing.T) {
	path := filepath.Join("..", "..", "grammar", "stream_policy.fari")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read stream_policy.fari: %v", err)
	}
	mod := checkTestModule(t, string(raw), spec.TargetJS)

	// Verify byte-for-byte determinism across all module formats.
	for _, format := range []JSFormat{JSFormatESM, JSFormatCJS, JSFormatIIFE} {
		opt := JSOptions{
			Format:        format,
			Global:        "StreamPolicy",
			EmitDTS:       true,
			JSDoc:         true,
			OptimizeTable: true,
			SourceMap:     true,
			SourceFile:    "stream_policy.fari",
		}
		out1, diag := EmitJSLibrary(mod, opt)
		if diag != nil {
			t.Fatalf("format=%s first emit failed: %v", format, diag)
		}
		out2, diag := EmitJSLibrary(mod, opt)
		if diag != nil {
			t.Fatalf("format=%s second emit failed: %v", format, diag)
		}
		if !bytes.Equal(out1.Code, out2.Code) {
			t.Fatalf("format=%s non-deterministic JS output", format)
		}
		if !bytes.Equal(out1.DTS, out2.DTS) {
			t.Fatalf("format=%s non-deterministic .d.ts output", format)
		}
		if !bytes.Equal(out1.SourceMap, out2.SourceMap) {
			t.Fatalf("format=%s non-deterministic sourcemap output", format)
		}
		assertSafeJSOutput(t, out1.Code)

		code := string(out1.Code)
		if !strings.HasPrefix(code, "// @ts-check\n") {
			t.Errorf("format=%s missing // @ts-check header", format)
		}
		switch format {
		case JSFormatESM:
			if !strings.Contains(code, "export const FARI_TARGET = \"js\";") {
				t.Errorf("esm missing export const FARI_TARGET")
			}
		case JSFormatCJS:
			if !strings.Contains(code, "module.exports = Object.freeze({") {
				t.Errorf("cjs missing module.exports")
			}
			if strings.Contains(code, "\nexport ") {
				t.Errorf("cjs must not emit ESM export keywords")
			}
		case JSFormatIIFE:
			if !strings.Contains(code, "globalScope[\"StreamPolicy\"] = Object.freeze({") {
				t.Errorf("iife missing globalScope assignment")
			}
		}

		// Verify packed TypedArray LUTs emitted when OptimizeTable is enabled.
		if !strings.Contains(code, "new Uint8Array([") {
			t.Errorf("format=%s expected packed Uint8Array LUT for closed decisions in stream_policy.fari", format)
		}
		// Verify Packed1 codec and nibble helpers are emitted.
		for _, want := range []string{
			"PACKED1_DIGESTS",
			"function bytesToNibbles(",
			"function nibblesToBytes(",
			"class FariError extends Error",
			"function _parseStrictJSON(",
			"function _utf8ByteLen(",
			"function _checkLine(",
			"function isValidSender(",
			"function isMultipartKind(",
			"function checkFrame(",
			"function validateCheckInput(",
			"function encodePacked1CheckInput(",
			"function decodePacked1CheckInput(",
			"BigInt(",
		} {
			if !strings.Contains(code, want) {
				t.Errorf("format=%s missing expected symbol/snippet %q", format, want)
			}
		}

		// Verify .d.ts declarations cover key types & functions.
		dts := string(out1.DTS)
		for _, want := range []string{
			"export declare const FARI_CONTRACT_SHA256:",
			"export type CheckOutcome =",
			"export interface CheckInput {",
			"export declare function checkFrame(",
			"export declare function encodePacked1CheckInput(",
			"export declare function decodePacked1CheckInput(",
		} {
			if !strings.Contains(dts, want) {
				t.Errorf("format=%s .d.ts missing %q", format, want)
			}
		}

		// Verify valid Source Map v3 JSON with decodable VLQ mappings mapped from spec.Span.
		var sm SourceMapV3
		if err := json.Unmarshal(out1.SourceMap, &sm); err != nil {
			t.Fatalf("format=%s invalid sourcemap JSON: %v", format, err)
		}
		if sm.Version != 3 || len(sm.Sources) != 1 || sm.Sources[0] != "stream_policy.fari" || sm.Mappings == "" {
			t.Fatalf("format=%s unexpected sourcemap payload: %+v", format, sm)
		}
		segs, err := sm.DecodeMappings()
		if err != nil {
			t.Fatalf("format=%s DecodeMappings failed: %v", format, err)
		}
		if len(segs) == 0 {
			t.Fatalf("format=%s expected at least one decoded mapping segment", format)
		}
		foundNamed := false
		for _, seg := range segs {
			if seg.Span.Start.Line <= 0 || seg.Span.Start.Col <= 0 {
				t.Fatalf("format=%s invalid decoded span: %+v", format, seg)
			}
			if seg.Name == "checkFrame" {
				foundNamed = true
			}
		}
		if !foundNamed {
			t.Errorf("format=%s expected named checkFrame segment in source map, got names=%v", format, sm.Names)
		}
	}

	// Verify non-LUT mode omits packed TypedArray LUTs, defaults SourceMap off, and compiles cleanly.
	noLUT, diag := EmitJSLibrary(mod, JSOptions{Format: JSFormatESM, OptimizeTable: false})
	if diag != nil {
		t.Fatalf("OptimizeTable=false emit failed: %v", diag)
	}
	if len(noLUT.SourceMap) != 0 {
		t.Fatalf("SourceMap defaulted on; expected empty bytes")
	}
	assertSafeJSOutput(t, noLUT.Code)
	if strings.Contains(string(noLUT.Code), "_LUT_") {
		t.Fatalf("OptimizeTable=false unexpectedly emitted LUT tables")
	}

	// Verify FARI_CONTRACT_SHA256 & SOURCE_SHA256 parity across all targets via BackendPlan.
	for _, otherTarget := range []spec.TargetKind{spec.TargetGoLibrary, spec.TargetSwift, spec.TargetPython} {
		otherPlan, d := BuildBackendPlan(mod, PlanOptions{Target: otherTarget})
		if d != nil {
			t.Fatalf("BuildBackendPlan(%s) failed: %v", otherTarget, d)
		}
		if noLUT.FARIContractSHA256 != otherPlan.FARIContractSHA256() {
			t.Fatalf("FARIContractSHA256 mismatch JS=%s vs %s=%s", noLUT.FARIContractSHA256, otherTarget, otherPlan.FARIContractSHA256())
		}
		if noLUT.SourceSHA256 != otherPlan.SourceSHA256() {
			t.Fatalf("SourceSHA256 mismatch JS=%s vs %s=%s", noLUT.SourceSHA256, otherTarget, otherPlan.SourceSHA256())
		}
	}
}

func TestEmitJSLibraryNumericSafetyTypesAndSwitchDAG(t *testing.T) {
	const src = `fari 4

choice Packet
    Ping(seq: Range<0, 100>, payload: Bytes<0, 16>)
    Big(count: UInt, label: Utf8<1, 32>)
    Empty
end

record Envelope
    id : Range<0, 1000>
    total : UInt
    tag : Ascii<1, 16>
    raw : Bytes<0, 32>
end

decision classify(p: Packet) -> Range<0, 3> ! {}
    return match p
        Ping(0, _) -> 1
        Ping(_, _) -> 2
        Big(0, _) -> 0
        Big(_, _) -> 3
        Empty -> 0
    end
end

decision tuple_or(p: (Bool, Bool)) -> Bool ! {}
    return match p
        (true, _) -> true
        (false, true) -> true
        (false, false) -> false
    end
end

decision open_uint(n: UInt) -> Bool ! {}
    return match n
        0 -> true
        1 -> true
        _ -> false
    end
end
`
	mod := checkTestModule(t, src, spec.TargetJS)
	out, diag := EmitJSLibrary(mod, JSOptions{Format: JSFormatESM, EmitDTS: true, OptimizeTable: true})
	if diag != nil {
		t.Fatalf("EmitJSLibrary failed: %v", diag)
	}
	assertSafeJSOutput(t, out.Code)
	code := string(out.Code)
	dts := string(out.DTS)

	// Verify safe53 number vs bigint u64 split in both JS runtime validators and .d.ts.
	for _, want := range []string{
		"_checkSafeInt(",
		"_checkU64(",
		"_copyBytes(",
		"_checkAscii(",
		"_checkUtf8(",
		"PacketTags",
		"Object.freeze({ tag: \"Empty\", _tag:",
		"function classify(",
		"function tupleOr(",
		"function openUint(",
		"case \"Ping\":",
		"case \"Big\":",
		"case \"Empty\":",
		"0n",
		"1n",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("emitted JS missing %q", want)
		}
	}

	for _, want := range []string{
		"readonly \"id\": number;",
		"readonly \"total\": bigint;",
		"readonly \"raw\": Uint8Array;",
		"export declare function classify(",
		"export declare function tupleOr(",
		"export declare function openUint(",
	} {
		if !strings.Contains(dts, want) {
			t.Errorf("emitted .d.ts missing %q", want)
		}
	}

	// Verify strict validator guards are present in the runtime.
	for _, guard := range []string{
		"duplicate JSON key",
		"bare null is forbidden",
		"forbidden key",
		"unpaired high UTF-16 surrogate",
		"Number.isSafeInteger",
		"typeof v !== 'bigint'",
		"new Uint8Array(v.buffer, v.byteOffset, v.byteLength).slice()",
	} {
		if !strings.Contains(code, guard) {
			t.Errorf("emitted JS runtime missing safety guard %q", guard)
		}
	}
}

func TestEmitJSLibraryTargetAdmissionAndOptionsValidation(t *testing.T) {
	const pureSrc = `fari 4

decision flip(b: Bool) -> Bool ! {}
    return not b
end
`
	mod := checkTestModule(t, pureSrc, spec.TargetJS)

	// Invalid format rejected cleanly.
	if _, d := EmitJSLibrary(mod, JSOptions{Format: "umd"}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for invalid format, got %v", d)
	}
	// Invalid IIFE global rejected cleanly.
	if _, d := EmitJSLibrary(mod, JSOptions{Format: JSFormatIIFE, Global: "123Bad"}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for invalid global, got %v", d)
	}
	if _, d := EmitJSLibrary(mod, JSOptions{Format: JSFormatIIFE, Global: "__proto__"}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for reserved global __proto__, got %v", d)
	}

	// Reserved JS keys (__proto__/constructor/prototype) rejected by TargetJS admission.
	badMod := &spec.ModuleIR{
		Module: "bad_keys",
		Records: []spec.RecordDefIR{
			{
				ID: spec.NominalID{Module: "bad_keys", Name: "Exploit"},
				Fields: []spec.FieldIR{
					{Name: "__proto__", Type: &spec.TPrim{Kind: spec.PrimBool}},
				},
			},
		},
	}
	if _, d := EmitJSLibrary(badMod, JSOptions{}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for __proto__ field, got %v", d)
	}

	// Live wire effects (EffSend) rejected by TargetJS admission.
	effMod := &spec.ModuleIR{
		Module: "live_eff",
		Refrains: []spec.RefrainIR{
			{
				Name:    "emit_frame",
				Ret:     &spec.TPrim{Kind: spec.PrimUnit},
				Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend}}, ""),
			},
		},
	}
	if _, d := EmitJSLibrary(effMod, JSOptions{}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for EffSend under TargetJS, got %v", d)
	}
}

func TestEmitJSLibraryJSONDecoderParityTagAndComposites(t *testing.T) {
	const src = `fari 4

choice Item
    Empty
    Loaded(count: UInt, raw: Bytes<0, 16>)
end

record Bundle
    item      : Item
    opt_count : Option<UInt>
    opt_raw   : Option<Bytes<0, 16>>
    pair      : (UInt, Bytes<0, 16>)
    outcome   : Result<UInt, Bytes<0, 16>>
end

decision ok_bundle(b: Bundle) -> Bool ! {}
    return true
end
`
	mod := checkTestModule(t, src, spec.TargetJS)
	out, diag := EmitJSLibrary(mod, JSOptions{Format: JSFormatESM, EmitDTS: true})
	if diag != nil {
		t.Fatalf("EmitJSLibrary failed: %v", diag)
	}
	assertSafeJSOutput(t, out.Code)
	code := string(out.Code)

	// 1. Verify _decodeItemObj accepts optional matching _tag for both nullary and payload variants
	//    (matching validateItem and choice constructors).
	idx := strings.Index(code, "function _decodeItemObj(")
	if idx < 0 {
		t.Fatalf("missing _decodeItemObj in emitted JS")
	}
	endIdx := strings.Index(code[idx:], "function decodeItem(")
	if endIdx < 0 {
		t.Fatalf("missing decodeItem after _decodeItemObj")
	}
	decChoice := code[idx : idx+endIdx]
	for _, want := range []string{
		"const _hasTag = _HAS_OWN.call(raw, '_tag');",
		"if (_hasTag && raw._tag !== 1) throw FariError.boundary('invalid _tag for Item.Empty', path);",
		"if (_ks.length !== (_hasTag ? 2 : 1)) throw FariError.boundary('wrong field count for Item.Empty', path);",
		"if (_hasTag && raw._tag !== 2) throw FariError.boundary('invalid _tag for Item.Loaded', path);",
		"if (_ks.length !== (_hasTag ? 4 : 3)) throw FariError.boundary('wrong field count for Item.Loaded', path);",
		"BigInt(_n)",
		"if (_b instanceof Uint8Array) return _copyBytes(_b, 0, 16,",
		"if (!Array.isArray(_b)) throw FariError.boundary('expected byte array',",
	} {
		if !strings.Contains(decChoice, want) {
			t.Errorf("_decodeItemObj missing %q\nbody:\n%s", want, decChoice)
		}
	}

	// 2. Verify _decodeBundleObj recursively decodes Option<UInt>, Option<Bytes>, (UInt, Bytes),
	//    and Result<UInt, Bytes> with BigInt and byte-array coercion rather than falling back to jsValidateExpr.
	bIdx := strings.Index(code, "function _decodeBundleObj(")
	if bIdx < 0 {
		t.Fatalf("missing _decodeBundleObj in emitted JS")
	}
	bEnd := strings.Index(code[bIdx:], "function decodeBundle(")
	if bEnd < 0 {
		t.Fatalf("missing decodeBundle after _decodeBundleObj")
	}
	decRec := code[bIdx : bIdx+bEnd]

	// Expect 3 BigInt(_n) coercions (opt_count, pair[0], outcome Ok) and 3 byte-array decoders (opt_raw, pair[1], outcome Err).
	if got := strings.Count(decRec, "BigInt(_n)"); got != 3 {
		t.Errorf("_decodeBundleObj BigInt(_n) count = %d, want 3 (Option<UInt>, Tuple[0], Result.Ok)\nbody:\n%s", got, decRec)
	}
	if got := strings.Count(decRec, "expected byte array"); got != 3 {
		t.Errorf("_decodeBundleObj byte-array decoder count = %d, want 3 (Option<Bytes>, Tuple[1], Result.Err)\nbody:\n%s", got, decRec)
	}
	for _, want := range []string{
		"_decodeItemObj(raw[\"item\"],",
		"if (_o.tag === 'Some' && _ks.length === 2 && _HAS_OWN.call(_o, 'value'))",
		"if (!Array.isArray(_tp) || _tp.length !== 2) throw FariError.boundary('expected 2-tuple',",
		"if (_r.tag === 'Ok' && _ks.length === 2 && _HAS_OWN.call(_r, 'value'))",
		"if (_r.tag === 'Err' && _ks.length === 2 && _HAS_OWN.call(_r, 'error'))",
	} {
		if !strings.Contains(decRec, want) {
			t.Errorf("_decodeBundleObj missing %q\nbody:\n%s", want, decRec)
		}
	}
}
