package emitjs

import (
	"bytes"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitjs/internal/emitjsw5"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestWave5EmitJSBoundaryAndParity(t *testing.T) {
	t.Run("ident_caps_and_unicode", func(t *testing.T) {
		atCap := strings.Repeat("a", 256)
		st, err := emitjsw5.TryClassifyJsIdent(atCap)
		if err != nil || st.Tag != "IdentValid" {
			t.Fatalf("cap=256 ident: got (%+v, %v), want IdentValid", st, err)
		}
		if _, err := emitjsw5.TryClassifyJsIdent(atCap + "b"); err == nil {
			t.Fatalf("expected error for len=257 > Utf8<0,256>")
		}
		if !isValidJSIdent(atCap + "b") {
			t.Fatalf("adapter isValidJSIdent should accept valid >256-byte ident")
		}
		if isValidJSIdent("_fari" + atCap) {
			t.Fatalf("adapter isValidJSIdent must reject >256-byte _fari prefix")
		}
		if isValidJSIdent("\xffbad") {
			t.Fatalf("adapter isValidJSIdent must reject invalid UTF-8")
		}
		uni, err := emitjsw5.TryClassifyJsIdent("αβ1")
		if err != nil || uni.Tag != "IdentNeedsUnicode" {
			t.Fatalf("unicode ident: got (%+v, %v), want IdentNeedsUnicode", uni, err)
		}
		if !isValidJSIdent("αβ1") || isValidJSIdent("1α") || isValidJSIdent("€x") {
			t.Fatalf("unicode ident parity failed")
		}
		for _, kw := range []string{"arguments", "await", "class", "FariRuntimeError", "JSON", "globalThis", "_fariX", "__fariY"} {
			if isValidJSIdent(kw) {
				t.Fatalf("expected %q to be rejected as JS ident", kw)
			}
		}
		if !isValidJSGroupName("$foo_1") || !isValidJSGroupName("α1") || isValidJSGroupName("1bad") || isValidJSGroupName("\xff") {
			t.Fatalf("JS regex group name parity failed")
		}
	})

	t.Run("quote_and_clean_boundaries", func(t *testing.T) {
		// Worst-case 256 NUL bytes => 256*6 + 2 = 1538 bytes <= 2048.
		nuls := strings.Repeat("\x00", 256)
		qRes, err := emitjsw5.TryQuoteJsStr(nuls)
		if err != nil || !qRes.Ok {
			t.Fatalf("256 NUL quote failed: (%+v, %v)", qRes, err)
		}
		if got, want := qRes.Val, `"`+strings.Repeat(`\u0000`, 256)+`"`; got != want {
			t.Fatalf("256 NUL quote mismatch: len=%d want=%d", len(got), len(want))
		}
		if _, err := emitjsw5.TryQuoteJsStr(nuls + "a"); err == nil {
			t.Fatalf("expected cap+1 error on TryQuoteJsStr")
		}
		// Adapter fallback handles >256 bytes, Unicode separators, and invalid UTF-8 cleanly.
		longIn := strings.Repeat("a", 300) + "\"\\\n\r\t\b\f\u2028\u2029\x01\x7f"
		gotLong := jsQuote(longIn)
		wantLong := `"` + strings.Repeat("a", 300) + `\"\\\n\r\t\b\f\u2028\u2029\u0001\u007f"`
		if gotLong != wantLong {
			t.Fatalf("jsQuote long mismatch:\n got: %s\nwant: %s", gotLong, wantLong)
		}
		if got := jsQuote("café🚀\u2028"); got != `"café🚀\u2028"` {
			t.Fatalf("jsQuote utf8 mismatch: got %s", got)
		}
		if got := jsQuote("a\xffb"); got != "\"a\ufffdb\"" {
			t.Fatalf("jsQuote invalid UTF-8 mismatch: got %q", got)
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
		escapeJSRegexRune(&b, 0, false)
		escapeJSRegexRune(&b, '/', false)
		escapeJSRegexRune(&b, '/', true)
		escapeJSRegexRune(&b, 0x10ffff, false)
		if got, want := b.String(), `\u{0}\//\u{10ffff}`; got != want {
			t.Fatalf("escapeJSRegexRune mismatch: got %q want %q", got, want)
		}
		if res, err := emitjsw5.TryEscapeJsRegexRune(0xffffffff, false); err != nil || !res.Ok || res.Val.Text != `\u{ffffffff}` {
			t.Fatalf("max uint32 regex hex failed: (%+v, %v)", res, err)
		}
		plan, err := emitjsw5.TrySplitJsCharRange(0xd700, 0xe100)
		if err != nil || plan.Count != 2 || plan.Lo1 != 0xd700 || plan.Hi1 != 0xd7ff || plan.Lo2 != 0xe000 || plan.Hi2 != 0xe100 {
			t.Fatalf("surrogate split mismatch: (%+v, %v)", plan, err)
		}
		pureSurr, err := emitjsw5.TrySplitJsCharRange(0xd800, 0xdfff)
		if err != nil || pureSurr.Count != 0 {
			t.Fatalf("pure surrogate range should yield 0 segments: (%+v, %v)", pureSurr, err)
		}
	})

	t.Run("scope_builtin_bindvar_parity", func(t *testing.T) {
		var buf bytes.Buffer
		sc := newFnScope(nil, &buf, nil)
		// "Map" is valid JS ident but in JS scope builtins -> must produce "Map_2" (exact 5f8549f parity).
		if got := sc.bindVar("Map", nil); got != "Map_2" {
			t.Fatalf("bindVar(Map) = %q, want Map_2", got)
		}
		// "Boolean" is a strict keyword -> base becomes "_v_Boolean".
		if got := sc.bindVar("Boolean", nil); got != "_v_Boolean" {
			t.Fatalf("bindVar(Boolean) = %q, want _v_Boolean", got)
		}
	})

	t.Run("policy_planners_and_oversized_ir_enums", func(t *testing.T) {
		if got := resolveJSTimeUnit(ir.TimeUnit("custom_over_8_bytes"), ""); got != "custom_over_8_bytes" {
			t.Fatalf("oversized time unit clobbered: got %q", got)
		}
		if got := resolveJSOverflow(ir.OverflowPolicy("custom_over_16_bytes_val")); got != "custom_over_16_bytes_val" {
			t.Fatalf("oversized overflow clobbered: got %q", got)
		}
		if got, err := emitjsw5.TryMergeFloatNanPolicy("canonical", "allow"); err != nil || got != "allow" {
			t.Fatalf("merge nan allow failed: (%q, %v)", got, err)
		}
		if got, err := emitjsw5.TryPlanJsPopShape(true, true, true); err != nil || got != "option_pair" {
			t.Fatalf("pop shape failed: (%q, %v)", got, err)
		}
	})
}
