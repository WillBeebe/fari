package codegen

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/codegen/internal/codegenw5"
)

func TestWave5CodegenBoundaryCapsAndUTF8(t *testing.T) {
	// Attention kind & windowed evaluation at caps, cap+1, non-ASCII, invalid UTF-8.
	if got := ParseAttentionKind("  Question_Answered  "); got != AttentionQuestionAnswered {
		t.Fatalf("ParseAttentionKind trimmed = %v, want QuestionAnswered", got)
	}
	if got := ParseAttentionKind(strings.Repeat("a", 4096)); got != AttentionOther {
		t.Fatalf("ParseAttentionKind(4096) = %v, want Other", got)
	}
	if got := ParseAttentionKind(strings.Repeat(" ", 4098) + "pending_permission"); got != AttentionPendingPermission {
		t.Fatalf("ParseAttentionKind(4098 spaces) = %v, want PendingPermission", got)
	}
	if got := ParseAttentionKind("\xff\xfequestion_answered"); got != AttentionOther {
		t.Fatalf("ParseAttentionKind(invalid utf8) = %v, want Other", got)
	}

	if _, err := codegenw5.TryParseAttentionKind(strings.Repeat("a", 4097)); err == nil {
		t.Fatal("expected TryParseAttentionKind to reject >4096 bytes")
	}
	if _, err := codegenw5.TryParseAttentionKind("\xff\xfe"); err == nil {
		t.Fatal("expected TryParseAttentionKind to reject invalid UTF-8")
	}

	cfg := AttentionWindowConfig{
		WindowBytes:    16,
		OverlapBytes:   4,
		StrideBytes:    8,
		MaxPhraseBytes: 5,
		Phrases:        []string{"Alert", "café"},
	}
	ok, err := EvalAttentionWindowed("other", "no match here, ALERT!", cfg)
	if err != nil || !ok {
		t.Fatalf("EvalAttentionWindowed = (%v, %v), want (true, nil)", ok, err)
	}
	// Body exceeding 4096 (cap+1) falls back cleanly preserving parity.
	longBody := strings.Repeat("x", 4097) + "CAFÉ"
	ok, err = EvalAttentionWindowed("other", longBody, cfg)
	if err != nil || !ok {
		t.Fatalf("EvalAttentionWindowed(4097+café) = (%v, %v), want (true, nil)", ok, err)
	}

	// Guide role, tier, line validation at cap=1024, cap+1=1025, non-ASCII, invalid UTF-8.
	valid1024 := strings.Repeat("é", 512) // 1024 UTF-8 bytes
	if err := validateGuideLine(valid1024); err != nil {
		t.Fatalf("validateGuideLine(1024B UTF-8) unexpected err: %v", err)
	}
	if err := validateGuideLine(valid1024 + "a"); err == nil {
		t.Fatal("expected validateGuideLine(1025B) to fail")
	}
	if err := validateGuideLine("ok\nbad"); err == nil {
		t.Fatal("expected validateGuideLine(LF) to fail")
	}
	if err := validateGuideLine("\xff\xfe"); err == nil {
		t.Fatal("expected validateGuideLine(invalid UTF-8) to fail")
	}
	if _, err := codegenw5.TryValidateGuideLine("\xff"); err == nil {
		t.Fatal("expected TryValidateGuideLine to reject invalid UTF-8")
	}

	// VLQ encode/decode parity including negative, large 64-bit, truncated, invalid, overflow.
	for _, v := range []int{0, 1, -1, 15, -16, 123456, -987654, (1 << 62) - 1, -(1 << 62) + 1, math.MinInt64} {
		var b strings.Builder
		encodeVLQ(&b, v)
		got, next, err := decodeVLQ(b.String(), 0)
		if v == math.MinInt64 {
			if err != nil || got != 0 || next == 0 {
				t.Fatalf("VLQ(MinInt64) got (%d, %d, %v)", got, next, err)
			}
			continue
		}
		if err != nil || got != v || next != b.Len() {
			t.Fatalf("VLQ roundtrip(%d): got (%d, %d, %v) encoded=%q", v, got, next, err, b.String())
		}
	}
	if _, _, err := decodeVLQ("", 0); err == nil {
		t.Fatal("expected decodeVLQ empty to error")
	}
	if _, _, err := decodeVLQ("\x80", 0); err == nil {
		t.Fatal("expected decodeVLQ invalid high byte to error")
	}
	if _, _, err := decodeVLQ(strings.Repeat("g", 20), 0); err == nil {
		t.Fatal("expected decodeVLQ overflow to error")
	}

	// Identifier sanitizers: caps, cap+1, non-ASCII UTF-8, invalid UTF-8, keywords.
	if got := pySanitizeIdent("def"); got != "def_" {
		t.Fatalf("pySanitizeIdent(def) = %q, want def_", got)
	}
	if got := pySanitizeIdent("café"); got != "caf_" {
		t.Fatalf("pySanitizeIdent(café) = %q, want caf_", got)
	}
	if got := pySanitizeIdent("\xff"); got != "_" {
		t.Fatalf("pySanitizeIdent(\\xff) = %q, want _", got)
	}
	if got := pyFieldIdent("_12"); got != "f12" {
		t.Fatalf("pyFieldIdent(_12) = %q, want f12", got)
	}
	if got := pyVarIdent("_f4_x"); got != "v__f4_x" {
		t.Fatalf("pyVarIdent(_f4_x) = %q, want v__f4_x", got)
	}
	if got := pyTypeIdent("Option"); got != "F4_Option" {
		t.Fatalf("pyTypeIdent(Option) = %q, want F4_Option", got)
	}
	if got := pyFuncIdent("dict"); got != "f4_dict" {
		t.Fatalf("pyFuncIdent(dict) = %q, want f4_dict", got)
	}
	longPy := "0" + strings.Repeat("a", 1024) // cap+1 = 1025
	if got := pySanitizeIdent(longPy); got != "_"+longPy {
		t.Fatalf("pySanitizeIdent(cap+1) mismatch len=%d", len(got))
	}

	if clean, changed := swiftLibSanitizeRunes("hi-é!"); !changed || clean != "hi___" {
		t.Fatalf("swiftLibSanitizeRunes(hi-é!) = (%q, %v)", clean, changed)
	}
	if clean, changed := swiftLibSanitizeRunes("hi-\xff!"); !changed || clean != "hi___" {
		t.Fatalf("swiftLibSanitizeRunes(invalid utf8) = (%q, %v)", clean, changed)
	}
	if got := swiftLibEscapeIdent("Protocol"); got != "f4_Protocol" {
		t.Fatalf("swiftLibEscapeIdent(Protocol) = %q", got)
	}
	if got := swiftLibEscapeIdent("class"); got != "`class`" {
		t.Fatalf("swiftLibEscapeIdent(class) = %q", got)
	}
	if got := jsSafeIdent("__proto__"); got != "___proto__" {
		t.Fatalf("jsSafeIdent(__proto__) = %q", got)
	}
	if got := otpBinary("hi\xff"); got != "<<104,105,255>>" {
		t.Fatalf("otpBinary(hi\\xff) = %q", got)
	}
	if !isHex64(strings.Repeat("aF", 32)) || isHex64(strings.Repeat("a", 65)) {
		t.Fatal("isHex64 boundary failed")
	}
	if !isLowerHexSHA256(strings.Repeat("a0", 32)) || isLowerHexSHA256(strings.Repeat("A0", 32)) {
		t.Fatal("isLowerHexSHA256 boundary failed")
	}
	if v, ok := mulBounded(100, 200, 20000); !ok || v != 20000 {
		t.Fatalf("mulBounded(exact) = (%d, %v)", v, ok)
	}
	if v, ok := mulBounded(100, 201, 20000); ok || v != 0 {
		t.Fatalf("mulBounded(overflow) = (%d, %v)", v, ok)
	}
}
