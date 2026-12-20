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

func TestCompileJSLayersAndThemesParity(t *testing.T) {
	src := []byte(`fari 4
export stylesheet layered_aurora
layer base, tokens, components, utilities
property --accent <color>
  inherits = false
  initial_value = "#10b981"
end
layer "tokens"
  rule ":root"
    token surface = "#ffffff"
    token space_md = "16px"
  end
  theme dark
    rule ":root"
      token surface = "#0f172a"
      token dark_only = "4px"
    end
  end
  theme light
    rule ":root"
      token surface = "#f8fafc"
    end
  end
end
layer "components"
  media "(max-width: 720px)"
    rule ":root"
      token space_md = "12px"
      token mobile_gap = "0.5rem"
    end
  end
end
end
`)
	out, err := CompileJS(src, JSOptions{Format: JSFormatESM, EmitDTS: true, JSDoc: true})
	if err != nil {
		t.Fatalf("CompileJS failed: %v", err)
	}
	code := string(out.Code)
	for _, want := range []string{
		`export const layers = Object.freeze(["base", "tokens", "components", "utilities"]);`,
		`export const themes = Object.freeze(Object.assign(Object.create(null), {`,
		`"dark": Object.freeze({`,
		`"light": Object.freeze({`,
		`"surface": "#0f172a"`,
		`"surface": "#f8fafc"`,
		`"darkOnly": 4`,
		`"mobileGap": 8`,
		`const tokens = Object.freeze({ entry, sourceSHA256, raw, cssVars, metrics, colors, layers, themes });`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("missing %q in JS output:\n%s", want, code)
		}
	}
	// Base token must remain #ffffff and 16px in top-level raw/metrics.
	if !strings.Contains(code, `"surface": "#ffffff"`) || !strings.Contains(code, `"spaceMd": 16`) {
		t.Errorf("base tokens from layer missing in JS output:\n%s", code)
	}

	dts := string(out.DTS)
	for _, want := range []string{
		`export declare const layers: readonly ["base", "tokens", "components", "utilities"];`,
		`export declare const themes: Readonly<{`,
		`readonly "dark": Readonly<{`,
		`readonly "light": Readonly<{`,
		`readonly layers: typeof layers;`,
		`readonly themes: typeof themes;`,
	} {
		if !strings.Contains(dts, want) {
			t.Errorf("missing %q in .d.ts output:\n%s", want, dts)
		}
	}
}
