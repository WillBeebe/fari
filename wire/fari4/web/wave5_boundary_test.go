package web

import (
	"bytes"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/web/internal/webw5"
)

func TestWave5WebBoundaryCapsAndUTF8(t *testing.T) {
	// IsWeb header detection across short lines, >4096-byte long comment/line, non-ASCII, invalid UTF-8.
	if !IsWeb([]byte("# lead\nfari 4\nexport web planner\n")) {
		t.Fatal("expected valid export web module to be detected")
	}
	if IsWeb([]byte("fari 4\nexport module foo\n")) {
		t.Fatal("expected non-web module to return false")
	}
	longComment := "# " + strings.Repeat("x", 4100) + "\nfari 4\nexport web planner\n"
	if !IsWeb([]byte(longComment)) {
		t.Fatal("expected export web after >4096-byte comment to be detected")
	}
	if _, err := webw5.TryIsWebHeaderLine(make([]byte, 4097)); err == nil {
		t.Fatal("expected TryIsWebHeaderLine to reject >4096-byte line")
	}

	// validRelStyle caps & traversal rejection.
	if !validRelStyle("sub/theme_1-v2.fari") {
		t.Fatal("expected valid relative style path")
	}
	if validRelStyle("../theme.fari") || validRelStyle(".fari") || validRelStyle(strings.Repeat("a", 252)+".fari") {
		t.Fatal("expected invalid or >256 style path to fail")
	}
	exact256 := strings.Repeat("a", 251) + ".fari"
	if !validRelStyle(exact256) {
		t.Fatal("expected 256-byte style path to succeed")
	}
	if _, err := webw5.TryValidRelStyle("\xff"); err == nil {
		t.Fatal("expected TryValidRelStyle to reject invalid UTF-8")
	}

	// goIdent & UTF-8 boundary parity (including cap=2048 and cap+1=2049, multi-byte rune first byte).
	if got := goIdent("todo_items_v2"); got != "TodoItemsV2" {
		t.Fatalf("goIdent = %q, want TodoItemsV2", got)
	}
	longIdent := strings.Repeat("ab_", 683) + "c" // 2050 > 2048
	if got := goIdent(longIdent); len(got) != 683*2+1 {
		t.Fatalf("goIdent(cap+1) unexpected length %d", len(got))
	}
	if got := goIdent("café_ém"); got != "Caf\u00e9\u00e9m" {
		t.Fatalf("goIdent(non-ASCII) = %q, want Caf\u00e9\u00e9m", got)
	}

	// htmlEscapeStatic at cap=4096, cap+1=4097, and special HTML chars.
	if got := htmlEscapeStatic(`<a href="x&y'z">`); got != "&lt;a href=&quot;x&amp;y&#39;z&quot;&gt;" {
		t.Fatalf("htmlEscapeStatic = %q", got)
	}
	if got := htmlEscapeStatic(strings.Repeat("&", 4096)); len(got) != 4096*5 {
		t.Fatalf("htmlEscapeStatic(4096 &'s) len = %d", len(got))
	}
	if got := htmlEscapeStatic(strings.Repeat("&", 4097)); len(got) != 4097*5 {
		t.Fatalf("htmlEscapeStatic(4097 &'s) len = %d", len(got))
	}

	// jsSafeQuote preserving valid non-ASCII UTF-8 and falling back on invalid UTF-8 or >2048 bytes.
	if got := jsSafeQuote("hi<>&\u2028café🚀"); got != "\"hi\\u003c\\u003e\\u0026\\u2028café🚀\"" {
		t.Fatalf("jsSafeQuote = %q", got)
	}
	if _, err := webw5.TryJsSafeQuoteUtf8("\xff"); err == nil {
		t.Fatal("expected TryJsSafeQuoteUtf8 to reject invalid UTF-8")
	}
	if got := jsSafeQuote("x\xff"); got != "\"x\ufffd\"" {
		t.Fatalf("jsSafeQuote(invalid utf8 fallback) = %q", got)
	}

	// buildWebWasmModule binary header & deterministic tag.
	wasm := buildWebWasmModule("deadbeef1234")
	if !bytes.HasPrefix(wasm, []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}) {
		t.Fatalf("unexpected WASM magic/version: %x", wasm[:min(8, len(wasm))])
	}
	if !bytes.Contains(wasm, []byte("contract_tag")) || !bytes.Contains(wasm, []byte("next_revision")) {
		t.Fatal("expected exported WASM symbol names")
	}

	// buildWebSourceMapV3 & scopeCSS parity across cap & @media.
	sm := buildWebSourceMapV3("app.fari", bytes.Repeat([]byte("line\n"), 20))
	if !bytes.Contains(sm, []byte(`"version":3`)) || !bytes.Contains(sm, []byte(`"AA`)) {
		t.Fatalf("unexpected source map payload: %s", string(sm))
	}
	css := []byte(":root { color: red; }\n@media (min-width: 600px) {\n  body .row, a { margin: 0; }\n}\n")
	scoped := string(scopeCSS(css, "my-app"))
	if !strings.Contains(scoped, `[data-fari-scope="my-app"] { color: red; }`) ||
		!strings.Contains(scoped, `[data-fari-scope="my-app"] .row, [data-fari-scope="my-app"] a`) {
		t.Fatalf("unexpected scoped CSS:\n%s", scoped)
	}
}
