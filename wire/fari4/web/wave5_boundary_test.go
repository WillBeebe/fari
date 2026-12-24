package web

import (
	"bytes"
	"strconv"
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

func TestWave5BuildWebWasmModuleBoundaryAndParity(t *testing.T) {
	refWasm := func(contractSHA string) []byte {
		tag := uint32(0)
		if len(contractSHA) >= 8 {
			if v, err := strconv.ParseUint(contractSHA[:8], 16, 32); err == nil {
				tag = uint32(v) & 0x7fffffff
			}
		}
		var lebTag []byte
		v := tag
		for {
			b := byte(v & 0x7f)
			v >>= 7
			if v == 0 && (b&0x40) == 0 {
				lebTag = append(lebTag, b)
				break
			}
			lebTag = append(lebTag, b|0x80)
		}
		var mod bytes.Buffer
		mod.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})
		mod.Write([]byte{0x01, 0x0a, 0x02, 0x60, 0x00, 0x01, 0x7f, 0x60, 0x01, 0x7f, 0x01, 0x7f})
		mod.Write([]byte{0x03, 0x03, 0x02, 0x00, 0x01})
		exp := []byte{
			0x02,
			0x0c, 'c', 'o', 'n', 't', 'r', 'a', 'c', 't', '_', 't', 'a', 'g', 0x00, 0x00,
			0x0d, 'n', 'e', 'x', 't', '_', 'r', 'e', 'v', 'i', 's', 'i', 'o', 'n', 0x00, 0x01,
		}
		mod.WriteByte(0x07)
		mod.WriteByte(byte(len(exp)))
		mod.Write(exp)
		body0 := append([]byte{0x00, 0x41}, lebTag...)
		body0 = append(body0, 0x0b)
		body1 := []byte{0x00, 0x20, 0x00, 0x41, 0x01, 0x6a, 0x0b}
		codeLen := 1 + 1 + len(body0) + 1 + len(body1)
		mod.WriteByte(0x0a)
		mod.WriteByte(byte(codeLen))
		mod.WriteByte(0x02)
		mod.WriteByte(byte(len(body0)))
		mod.Write(body0)
		mod.WriteByte(byte(len(body1)))
		mod.Write(body1)
		return mod.Bytes()
	}

	cases := []struct {
		name string
		sha  string
	}{
		{name: "empty", sha: ""},
		{name: "short", sha: "deadbee"},
		{name: "non_hex_8th_byte", sha: "0123456g"},
		{name: "utf8_129_byte_mid_rune_cut", sha: "a" + strings.Repeat("é", 64)},
		{name: "invalid_utf8_prefix", sha: "\xff\xfe012345"},
		{name: "valid_hex_invalid_utf8_suffix", sha: "deadbeef\xff"},
		{name: "valid_hex_long_utf8_suffix", sha: "deadbeef" + strings.Repeat("é", 64)},
		{name: "uppercase_hex", sha: "DEADBEEF99"},
		{name: "sleb128_sign_bit_0x40", sha: "00000040"},
		{name: "high_bit_masked_zero", sha: "80000000"},
		{name: "max_31bit_tag_0x7fffffff", sha: "ffffffff"},
	}

	zeroWasm := refWasm("")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildWebWasmModule(tc.sha)
			want := refWasm(tc.sha)
			if len(got) == 0 {
				t.Fatalf("buildWebWasmModule(%q) returned empty/nil WASM", tc.sha)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("buildWebWasmModule(%q) mismatch:\n got=%x\nwant=%x", tc.sha, got, want)
			}
		})
	}

	// Explicitly assert the two gen-1 regression triggers match the valid tag==0 module.
	if got := buildWebWasmModule("a" + strings.Repeat("é", 64)); !bytes.Equal(got, zeroWasm) {
		t.Fatalf("129-byte multi-byte UTF-8 input did not produce valid tag==0 WASM")
	}
	if got := buildWebWasmModule("\xff\xfe012345"); !bytes.Equal(got, zeroWasm) {
		t.Fatalf("invalid UTF-8 input did not produce valid tag==0 WASM")
	}

	// Direct Fari boundary check: Bytes<0, 8> accepts arbitrary 8 raw bytes and rejects 9.
	if res, err := webw5.TryBuildWebWasmModule([]byte{0xff, 0xfe, '0', '1', '2', '3', '4', '5'}); err != nil || !res.Ok || !bytes.Equal(res.Out, zeroWasm) {
		t.Fatalf("TryBuildWebWasmModule(8 raw invalid-UTF8 bytes) = (ok=%v, err=%v), want valid tag==0 WASM", res.Ok, err)
	}
	if _, err := webw5.TryBuildWebWasmModule(make([]byte, 9)); err == nil {
		t.Fatal("expected TryBuildWebWasmModule to reject >8 bytes")
	}
}
