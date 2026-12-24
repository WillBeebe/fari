package emitpy

import (
	"bytes"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitpy/internal/emitpyw5"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestWave5EmitPyBoundaryAndParity(t *testing.T) {
	t.Run("ident_caps_and_unicode", func(t *testing.T) {
		atCap := strings.Repeat("a", 256)
		st, err := emitpyw5.TryClassifyPyTopIdent(atCap)
		if err != nil || st.Tag != "IdentValid" {
			t.Fatalf("cap=256 top ident: got (%+v, %v), want IdentValid", st, err)
		}
		if _, err := emitpyw5.TryClassifyPyTopIdent(atCap + "b"); err == nil {
			t.Fatalf("expected error for len=257 > Utf8<0,256>")
		}
		if !isValidPyTopIdent(atCap + "b") {
			t.Fatalf("adapter isValidPyTopIdent should accept valid >256-byte ident")
		}
		if isValidPyTopIdent("_fari" + atCap) {
			t.Fatalf("adapter isValidPyTopIdent must reject >256-byte _fari prefix")
		}
		if isValidPyIdent("\xffbad") || isValidPyIdent("$bad") {
			t.Fatalf("adapter isValidPyIdent must reject invalid UTF-8 and '$'")
		}
		uni, err := emitpyw5.TryClassifyPyIdent("αβ1")
		if err != nil || uni.Tag != "IdentNeedsUnicode" {
			t.Fatalf("unicode ident: got (%+v, %v), want IdentNeedsUnicode", uni, err)
		}
		if !isValidPyIdent("αβ1") || isValidPyIdent("1α") || isValidPyIdent("€x") {
			t.Fatalf("unicode ident parity failed")
		}
		for _, kw := range []string{"False", "None", "lambda", "async", "FariRuntimeError", "_fariX", "__fariY"} {
			if isValidPyIdent(kw) {
				t.Fatalf("expected %q to be rejected as Python ident", kw)
			}
		}
		for _, modRes := range []string{"json", "math", "FariMap", "Option", "Any"} {
			if !isValidPyIdent(modRes) {
				t.Fatalf("expected %q to be valid local Python ident", modRes)
			}
			if isValidPyTopIdent(modRes) {
				t.Fatalf("expected %q to be rejected as top-level Python ident", modRes)
			}
		}
		if !isValidPyGroupName("foo_1") || !isValidPyGroupName("α1") || isValidPyGroupName("$bad") || isValidPyGroupName("\xff") {
			t.Fatalf("Python regex group name parity failed")
		}
	})

	t.Run("quote_and_clean_boundaries", func(t *testing.T) {
		// Worst-case 256 NUL bytes => 256*4 + 2 = 1026 bytes <= 2048.
		nuls := strings.Repeat("\x00", 256)
		qRes, err := emitpyw5.TryQuotePyStr(nuls)
		if err != nil || !qRes.Ok {
			t.Fatalf("256 NUL quote failed: (%+v, %v)", qRes, err)
		}
		if got, want := qRes.Val, `"`+strings.Repeat(`\x00`, 256)+`"`; got != want {
			t.Fatalf("256 NUL quote mismatch: len=%d want=%d", len(got), len(want))
		}
		if _, err := emitpyw5.TryQuotePyStr(nuls + "a"); err == nil {
			t.Fatalf("expected cap+1 error on TryQuotePyStr")
		}
		// Adapter fallback handles >256 bytes, astral code points, and invalid UTF-8 cleanly.
		longIn := strings.Repeat("a", 300) + "\"\\\n\r\t\b\f\x01\x7f\u00e9🚀"
		gotLong := pyQuote(longIn)
		wantLong := `"` + strings.Repeat("a", 300) + `\"\\\n\r\t\b\f\x01\x7f\u00e9\U0001f680"`
		if gotLong != wantLong {
			t.Fatalf("pyQuote long mismatch:\n got: %s\nwant: %s", gotLong, wantLong)
		}
		if got := pyQuote("café🚀"); got != `"caf\u00e9\U0001f680"` {
			t.Fatalf("pyQuote utf8 mismatch: got %s", got)
		}
		if got := pyQuote("a\xffb"); got != `"a\ufffdb"` {
			t.Fatalf("pyQuote invalid UTF-8 mismatch: got %s", got)
		}
		if got := cleanIdent(""); got != "v" {
			t.Fatalf("cleanIdent empty = %q, want v", got)
		}
		if got := cleanIdent("a-é$1_Z"); got != "a___1_Z" {
			t.Fatalf("cleanIdent mixed = %q, want a___1_Z", got)
		}
		longClean := strings.Repeat("x", 260) + "-é"
		if got := cleanIdent(longClean); got != strings.Repeat("x", 260)+"__" {
			t.Fatalf("cleanIdent >256 mismatch: len=%d", len(got))
		}
	})

	t.Run("regex_escape_and_surrogate_split", func(t *testing.T) {
		var b strings.Builder
		escapePyRegexRune(&b, 0, false)
		escapePyRegexRune(&b, '/', false) // Python does NOT escape '/'
		escapePyRegexRune(&b, 0xff, false)
		escapePyRegexRune(&b, 0x0100, false)
		escapePyRegexRune(&b, 0x10ffff, false)
		if got, want := b.String(), `\x00/\xff\u0100\U0010ffff`; got != want {
			t.Fatalf("escapePyRegexRune mismatch: got %q want %q", got, want)
		}
		plan, err := emitpyw5.TrySplitPyCharRange(0xd700, 0xe100)
		if err != nil || plan.Count != 2 || plan.Lo1 != 0xd700 || plan.Hi1 != 0xd7ff || plan.Lo2 != 0xe000 || plan.Hi2 != 0xe100 {
			t.Fatalf("surrogate split mismatch: (%+v, %v)", plan, err)
		}
	})

	t.Run("module_reserved_bindvar_parity", func(t *testing.T) {
		var buf bytes.Buffer
		sc := newFnScope(nil, &buf, nil)
		// "json" is valid local Python ident but module-reserved -> must produce "json_2" (exact 5f8549f parity).
		if got := sc.bindVar("json", nil); got != "json_2" {
			t.Fatalf("bindVar(json) = %q, want json_2", got)
		}
		// "lambda" is a Python keyword -> base becomes "_v_lambda".
		if got := sc.bindVar("lambda", nil); got != "_v_lambda" {
			t.Fatalf("bindVar(lambda) = %q, want _v_lambda", got)
		}
	})

	t.Run("policy_planners_and_oversized_ir_enums", func(t *testing.T) {
		if got := resolvePyTimeUnit(ir.TimeUnit("custom_over_8_bytes"), ""); got != "custom_over_8_bytes" {
			t.Fatalf("oversized time unit clobbered: got %q", got)
		}
		if got := resolvePyOverflow(ir.OverflowPolicy("custom_over_16_bytes_val")); got != "custom_over_16_bytes_val" {
			t.Fatalf("oversized overflow clobbered: got %q", got)
		}
		if got, err := emitpyw5.TryMergeFloatNanPolicy("canonical", "allow"); err != nil || got != "allow" {
			t.Fatalf("merge nan allow failed: (%q, %v)", got, err)
		}
		if got, err := emitpyw5.TryPlanPyPopShape(true, true, true); err != nil || got != "option_pair" {
			t.Fatalf("pop shape failed: (%q, %v)", got, err)
		}
	})
}
