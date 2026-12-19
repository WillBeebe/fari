package stylesheet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestCompileJSBasicDeterminismAndFormats(t *testing.T) {
	src := []byte(`fari 4
export stylesheet aurora_graph
rule ":root"
  token bg_panel = "#171925"
  token accent = "rgb(16, 185, 129)"
  token shadow_tint = "rgba(0, 0, 0, 0.3)"
  token space_sm = "8px"
  token radius_md = "1.5rem"
  token line_height = "1.5"
  token font_sans = "Avenir Next, system-ui, sans-serif"
  background_color = "var(--bg-panel)"
end
media "(max-width: 720px)"
  rule ":root"
    token space_sm = "4px"
    token compact_gap = "0.5rem"
  end
end
end
`)

	out1, err := CompileJS(src, JSOptions{Format: JSFormatESM, EmitDTS: true, JSDoc: true})
	if err != nil {
		t.Fatalf("CompileJS(esm) failed: %v", err)
	}
	out2, err := CompileJS(src, JSOptions{Format: JSFormatESM, EmitDTS: true, JSDoc: true})
	if err != nil || !bytes.Equal(out1.Code, out2.Code) || !bytes.Equal(out1.DTS, out2.DTS) {
		t.Fatalf("nondeterministic JS stylesheet output: %v", err)
	}

	sum := sha256.Sum256(src)
	wantSHA := hex.EncodeToString(sum[:])
	if out1.SourceSHA256 != wantSHA || out1.Entry != "aurora_graph" {
		t.Fatalf("metadata mismatch: entry=%q sha=%q", out1.Entry, out1.SourceSHA256)
	}

	code := string(out1.Code)
	for _, want := range []string{
		"// @ts-check",
		"'use strict';",
		`export const entry = "aurora_graph";`,
		`export const sourceSHA256 = "` + wantSHA + `";`,
		"export const raw = Object.freeze(",
		`"bgPanel": "#171925"`,
		`"spaceSm": "8px"`,
		`"compactGap": "0.5rem"`,
		"export const cssVars = Object.freeze(",
		`"bgPanel": "--bg-panel"`,
		`"spaceSm": "--space-sm"`,
		"export const metrics = Object.freeze(",
		`"spaceSm": 8`,
		`"radiusMd": 24`,
		`"lineHeight": 1.5`,
		`"compactGap": 8`,
		"export const colors = Object.freeze(",
		`"bgPanel": Object.freeze({ raw: "#171925"`,
		`"shadowTint": Object.freeze({ raw: "rgba(0, 0, 0, 0.3)", r: 0, g: 0, b: 0, a: 0.3 })`,
		"export default tokens;",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("missing expected JS snippet %q in:\n%s", want, code)
		}
	}
	for _, bad := range []string{"eval(", "innerHTML", "backgroundColor", `"spaceSm": "4px"`} {
		if strings.Contains(code, bad) {
			t.Errorf("unexpected %q in JS stylesheet output", bad)
		}
	}

	dts := string(out1.DTS)
	for _, want := range []string{
		"export interface FariColorToken",
		`export declare const entry: "aurora_graph";`,
		`export declare const sourceSHA256: "` + wantSHA + `";`,
		`"bgPanel": "--bg-panel";`,
		`"radiusMd": number;`,
		`"bgPanel": FariColorToken;`,
		"export default tokens;",
	} {
		if !strings.Contains(dts, want) {
			t.Errorf("missing expected .d.ts snippet %q in:\n%s", want, dts)
		}
	}

	// Verify CJS and IIFE module envelopes.
	cjs, err := CompileJS(src, JSOptions{Format: JSFormatCJS})
	if err != nil {
		t.Fatalf("CompileJS(cjs): %v", err)
	}
	if !strings.Contains(string(cjs.Code), "module.exports = tokens;") || strings.Contains(string(cjs.Code), "export const") {
		t.Fatalf("unexpected CJS output:\n%s", cjs.Code)
	}

	iife, err := CompileJS(src, JSOptions{Format: JSFormatIIFE, Global: "AuroraPalette"})
	if err != nil {
		t.Fatalf("CompileJS(iife): %v", err)
	}
	if !strings.Contains(string(iife.Code), `globalScope["AuroraPalette"] = tokens;`) || strings.Contains(string(iife.Code), "export const") {
		t.Fatalf("unexpected IIFE output:\n%s", iife.Code)
	}

	// Invalid format / invalid IIFE global rejected cleanly.
	if _, err := CompileJS(src, JSOptions{Format: "amd"}); err == nil {
		t.Fatal("expected error for unsupported format")
	}
	if _, err := CompileJS(src, JSOptions{Format: JSFormatIIFE, Global: "constructor"}); err == nil {
		t.Fatal("expected error for reserved IIFE global")
	}
}
