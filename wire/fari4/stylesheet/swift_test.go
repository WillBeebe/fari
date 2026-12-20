package stylesheet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestCompileSwiftBasicAndDeterminism(t *testing.T) {
	src := []byte(`fari 4
export stylesheet aurora_graph
rule ":root"
  token fb_card = "#fff"
  token panel_alpha = "#0f8c"
  token bg_panel = "#171925"
  token overlay = "#0417138a"
  token accent = "rgb(16, 185, 129)"
  token accent_pct = "rgb(100%, 50%, 0%)"
  token tint = "rgb(1 2 3 / 50%)"
  token shadow_tint = "rgba(0, 0, 0, 0.3)"
  token space_sm = "8px"
  token space_half = ".5px"
  token space_neg = "-4px"
  token radius_md = "1.5rem"
  token radius_zero = "0px"
  token line_height = "1.5"
  token font_sans = "Avenir Next, system-ui, sans-serif"
  token card_bg_ref = "var(--bg-panel)"
  token hero_grad = "linear-gradient(90deg, #fff, rgb(1 2 3 / 50%))"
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

	got, err := CompileSwift(src, "")
	if err != nil {
		t.Fatalf("CompileSwift failed: %v", err)
	}
	got2, err := CompileSwift(src, "")
	if err != nil || !bytes.Equal(got, got2) {
		t.Fatalf("nondeterministic Swift output: %v", err)
	}

	sum := sha256.Sum256(src)
	wantSHA := hex.EncodeToString(sum[:])

	s := string(got)
	wants := []string{
		"public enum AuroraGraphTokens: Sendable {",
		`public static let entry: String = "aurora_graph"`,
		`public static let sourceSHA256: String = "` + wantSHA + `"`,
		"public enum Raw: Sendable {",
		`public static let fbCard: String = "#fff"`,
		`public static let spaceSm: String = "8px"`,
		`public static let radiusMd: String = "1.5rem"`,
		`public static let fontSans: String = "Avenir Next, system-ui, sans-serif"`,
		`public static let cardBgRef: String = "var(--bg-panel)"`,
		`public static let heroGrad: String = "linear-gradient(90deg, #fff, rgb(1 2 3 / 50%))"`,
		`public static let compactGap: String = "0.5rem"`,
		`public static let spaceSm: CGFloat = 8`,
		`public static let spaceHalf: CGFloat = 0.5`,
		`public static let spaceNeg: CGFloat = -4`,
		`public static let radiusMd: CGFloat = 24`,
		`public static let radiusZero: CGFloat = 0`,
		`public static let lineHeight: CGFloat = 1.5`,
		`public static let compactGap: CGFloat = 8`,
		"public enum Metrics: Sendable {",
		"#if canImport(SwiftUI)",
		"public static var fbCard: Color {",
		"Color(.sRGB, red: 1, green: 1, blue: 1, opacity: 1)",
		"public static var tint: Color {",
		"opacity: 0.5)",
		"public static var shadowTint: Color {",
		"Color(.sRGB, red: 0, green: 0, blue: 0, opacity: 0.3)",
		"public static var accentPct: Color {",
		"Color(.sRGB, red: 1, green: 0.5, blue: 0, opacity: 1)",
		"public enum Colors: Sendable {",
	}
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("missing expected Swift snippet %q in:\n%s", w, s)
		}
	}
	// Ordinary CSS properties must not leak as design tokens, and media override must not clobber base token.
	if strings.Contains(s, "backgroundColor") || strings.Contains(s, `spaceSm: String = "4px"`) || strings.Contains(s, `spaceSm: CGFloat = 4`) {
		t.Errorf("unexpected property or media override in Swift output:\n%s", s)
	}

	custom, err := CompileSwift(src, "AuroraPalette")
	if err != nil {
		t.Fatalf("CompileSwift custom namespace failed: %v", err)
	}
	if !strings.Contains(string(custom), "public enum AuroraPalette: Sendable {") {
		t.Fatalf("missing custom namespace in:\n%s", custom)
	}

	// Exercise concurrent CompileSwift calls under -race on shared src bytes.
	const workers = 8
	errs := make(chan error, workers)
	for range workers {
		go func() {
			out, err := CompileSwift(src, "")
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(out, got) {
				errs <- spec.NewDiag(spec.ErrTarget, spec.Span{}, "concurrent output mismatch")
				return
			}
			errs <- nil
		}()
	}
	for range workers {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompileSwiftDiagnosticsParity(t *testing.T) {
	invalidCases := []string{
		"not a stylesheet",
		"fari 4\nexport stylesheet BadName\nrule \".x\"\ncolor = \"red\"\nend\nend\n",
		"fari 4\nexport stylesheet x\nend\n",
		"fari 4\nexport stylesheet x\nrule \".x\"\ncolor = \"red\"\nend\n",
		"fari 4\nexport stylesheet x\nmedia \"(max-width: 1px)\"\nend\nend\n",
		"fari 4\nexport stylesheet x\nrule \".x\"\nend\nend\n",
		"fari 4\nexport stylesheet test\nrule \"a, body { color: red }\"\ncolor = \"red\"\nend\nend\n",
		"fari 4\nexport stylesheet test\nrule \".x\"\ncolor = \"url (https://example.com)\"\nend\nend\n",
		"fari 4\nexport stylesheet test\nrule \".x\"\nnot_a_property = \"red\"\nend\nend\n",
		"fari 4\nexport stylesheet test\nrule \".x\"\ncolor = \"red\"\ncolor = \"blue\"\nend\nend\n",
		"fari 4\nexport stylesheet test\nrule \".x\"\ncolor = \"\x00\"\nend\nend\n",
	}
	for _, src := range invalidCases {
		_, wantErr := Compile([]byte(src))
		if wantErr == nil {
			t.Fatalf("expected Compile to reject %q", src)
		}
		_, gotErr := CompileSwift([]byte(src), "")
		if gotErr == nil {
			t.Fatalf("CompileSwift accepted invalid input %q", src)
		}
		if gotErr.Error() != wantErr.Error() {
			t.Errorf("diagnostic mismatch for %q:\ngot:  %v\nwant: %v", src, gotErr, wantErr)
		}
		gotCode, gotOK := spec.DiagCodeOf(gotErr)
		wantCode, wantOK := spec.DiagCodeOf(wantErr)
		if gotOK != wantOK || gotCode != wantCode {
			t.Errorf("diagnostic code mismatch for %q: got (%v, %v) want (%v, %v)", src, gotCode, gotOK, wantCode, wantOK)
		}
	}

	validSrc := []byte("fari 4\nexport stylesheet ok\nrule \":root\"\n  token c = \"#fff\"\nend\nend\n")
	for _, badNS := range []string{"123bad", "bad name", "enum", "Color", "Raw", "CSSVars", "Metrics", "Colors", "Layers", "Themes", "String", "_", "Foo{}"} {
		if _, err := CompileSwift(validSrc, badNS); err == nil {
			t.Errorf("CompileSwift accepted invalid namespace %q", badNS)
		}
	}
}

func TestCompileSwiftLayersAndThemesParity(t *testing.T) {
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
	got, err := CompileSwift(src, "")
	if err != nil {
		t.Fatalf("CompileSwift failed: %v", err)
	}
	got2, err := CompileSwift(src, "")
	if err != nil || !bytes.Equal(got, got2) {
		t.Fatalf("nondeterministic Swift output: %v", err)
	}
	s := string(got)
	for _, want := range []string{
		`public enum LayeredAuroraTokens: Sendable {`,
		`public static let layers: [String] = ["base", "tokens", "components", "utilities"]`,
		`public enum CSSVars: Sendable {`,
		`public static let surface: String = "--surface"`,
		`public static let spaceMd: String = "--space-md"`,
		`public static let surface: String = "#ffffff"`,
		`public static let spaceMd: CGFloat = 16`,
		`public static let mobileGap: CGFloat = 8`,
		`public enum Themes: Sendable {`,
		`public static let names: [String] = ["dark", "light"]`,
		`public enum Dark: Sendable {`,
		`public static let surface: String = "#0f172a"`,
		`public static let darkOnly: CGFloat = 4`,
		`public enum Light: Sendable {`,
		`public static let surface: String = "#f8fafc"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in Swift output:\n%s", want, s)
		}
	}
}

func TestCompileSwiftEdgeCasesAndHygiene(t *testing.T) {
	src := []byte(`fari 4
export stylesheet edge_case
rule ":root"
  token default = "#abc"
  token class = "12px"
  token self = "4px"
  token init = "1rem"
  token entry = "custom"
  token foo_1 = "10px"
  token foo1 = "20px"
  token bad_hex = "#12345"
  token bad_rgb = "rgb(var(--r), 0, 0)"
  token mixed_rgb = "rgb(1, 2 3)"
  token bad_num = "1_000px"
  token huge_num = "1e999px"
  token multi_space = "8px 16px"
  token pct = "50%"
  token neg_zero = "-0px"
end
end
`)
	got, err := CompileSwift(src, "")
	if err != nil {
		t.Fatalf("CompileSwift edge cases failed: %v", err)
	}
	s := string(got)
	for _, want := range []string{
		"public enum EdgeCaseTokens: Sendable {",
		"public static let `default`: String = \"#abc\"",
		"public static var `default`: Color {",
		"public static let `class`: CGFloat = 12",
		"public static let selfToken: CGFloat = 4",
		"public static let initToken: CGFloat = 16",
		"public static let entryToken: String = \"custom\"",
		"public static let foo1: CGFloat = 10",
		"public static let foo1_2: CGFloat = 20",
		"public static let badHex: String = \"#12345\"",
		"public static let badRgb: String = \"rgb(var(--r), 0, 0)\"",
		"public static let mixedRgb: String = \"rgb(1, 2 3)\"",
		"public static let badNum: String = \"1_000px\"",
		"public static let hugeNum: String = \"1e999px\"",
		"public static let multiSpace: String = \"8px 16px\"",
		"public static let pct: String = \"50%\"",
		"public static let negZero: CGFloat = 0",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing expected Swift output %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "-0") && strings.Contains(s, "negZero: CGFloat = -0") {
		t.Errorf("negative zero emitted in:\n%s", s)
	}

	// Valid stylesheet with zero token declarations must still produce valid Swift 6.
	emptyTokenSrc := []byte("fari 4\nexport stylesheet plain_rules\nrule \".btn\"\n  padding = \"8px 16px\"\n  color = \"#ffffff\"\nend\nend\n")
	emptySwift, err := CompileSwift(emptyTokenSrc, "")
	if err != nil {
		t.Fatalf("CompileSwift empty-token stylesheet failed: %v", err)
	}
	for _, want := range []string{
		"public enum PlainRulesTokens: Sendable {",
		`public static let entry: String = "plain_rules"`,
		"public enum Raw: Sendable {}",
		"public enum Metrics: Sendable {}",
		"public enum Colors: Sendable {}",
	} {
		if !strings.Contains(string(emptySwift), want) {
			t.Errorf("missing %q in empty-token Swift output:\n%s", want, emptySwift)
		}
	}
}

func TestCompileSwiftAfterKeyframesAndContainer(t *testing.T) {
	src := []byte(`fari 4
export stylesheet layered_tokens
keyframes "pulse-dot"
  stop "0%, 100%"
    token space_sm = "99px"
    opacity = "0.4"
    transform = "scale(1)"
  end
  stop "50%"
    opacity = "1"
    transform = "scale(1.2)"
  end
end
container "(width < 452px)"
  rule ":root"
    token space_sm = "4px"
    token bg_panel = "#222222"
    token container_gap = "6px"
    padding_inline = "8px"
  end
end
media "(max-width: 720px)"
  rule ":root"
    token bg_panel = "#333333"
    token media_gap = "10px"
  end
end
rule ":root"
  token bg_panel = "#171925"
  token space_sm = "12px"
  token font_ui = "Avenir Next, sans-serif"
  color_scheme = "dark"
end
rule ".card"
  token card_border = "#445566"
  border_color = "var(--card-border)"
end
end
`)

	got, err := CompileSwift(src, "")
	if err != nil {
		t.Fatalf("CompileSwift failed: %v", err)
	}
	s := string(got)
	for _, want := range []string{
		"public enum LayeredTokensTokens: Sendable {",
		`public static let bgPanel: String = "#171925"`,
		`public static let spaceSm: String = "12px"`,
		`public static let fontUi: String = "Avenir Next, sans-serif"`,
		`public static let cardBorder: String = "#445566"`,
		`public static let containerGap: String = "6px"`,
		`public static let mediaGap: String = "10px"`,
		`public static let spaceSm: CGFloat = 12`,
		`public static let containerGap: CGFloat = 6`,
		`public static let mediaGap: CGFloat = 10`,
		"public static var bgPanel: Color {",
		"public static var cardBorder: Color {",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing expected Swift snippet %q in:\n%s", want, s)
		}
	}
	for _, unwanted := range []string{
		`spaceSm: String = "4px"`,
		`spaceSm: CGFloat = 4`,
		`spaceSm: String = "99px"`,
		`spaceSm: CGFloat = 99`,
		`bgPanel: String = "#222222"`,
		`bgPanel: String = "#333333"`,
	} {
		if strings.Contains(s, unwanted) {
			t.Errorf("container/media/keyframes override leaked over base token (%q) in:\n%s", unwanted, s)
		}
	}
}

func TestCompileSwiftGameThemes(t *testing.T) {
	for _, rel := range []string{
		filepath.Join("..", "..", "..", "games", "checkers", "theme.fari"),
		filepath.Join("..", "..", "..", "games", "tell", "theme.fari"),
	} {
		data, err := os.ReadFile(rel)
		if err != nil {
			continue
		}
		out, err := CompileSwift(data, "")
		if err != nil {
			t.Fatalf("CompileSwift(%s): %v", rel, err)
		}
		if len(out) == 0 {
			t.Fatalf("CompileSwift(%s) emitted empty output", rel)
		}
	}
}

func TestCompileSwiftCompilesWithSwiftUI(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skipf("real swiftc + -framework SwiftUI check requires darwin (current OS: %s)", runtime.GOOS)
	}
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		if out, xcErr := exec.Command("xcrun", "--find", "swiftc").Output(); xcErr == nil {
			swiftc = strings.TrimSpace(string(out))
		}
	}
	if swiftc == "" {
		t.Fatal("swiftc not found on darwin host")
	}

	src := []byte(`fari 4
export stylesheet aurora_ui
rule ":root"
  token fb_card = "#fff"
  token accent = "rgb(16, 185, 129)"
  token overlay = "#0417138a"
  token tint = "rgb(1 2 3 / 50%)"
  token space_md = "16px"
  token radius_sm = "0.5rem"
  token font_sans = "Avenir Next, system-ui, sans-serif"
  token default = "#112233"
  token class = "12px"
end
end
`)
	swiftBytes, err := CompileSwift(src, "")
	if err != nil {
		t.Fatalf("CompileSwift failed: %v", err)
	}

	dir := t.TempDir()
	tokensPath := filepath.Join(dir, "AuroraUITokens.swift")
	mainPath := filepath.Join(dir, "main.swift")
	binPath := filepath.Join(dir, "tokens_check")

	if err := os.WriteFile(tokensPath, swiftBytes, 0600); err != nil {
		t.Fatal(err)
	}

	driver := `import CoreGraphics
import SwiftUI

func assertEqual<T: Equatable>(_ a: T, _ b: T, _ label: String) {
    if a != b {
        fatalError("\(label): got \(a), want \(b)")
    }
}

assertEqual(AuroraUiTokens.sourceSHA256.count, 64, "sourceSHA256")
assertEqual(AuroraUiTokens.entry, "aurora_ui", "entry")
assertEqual(AuroraUiTokens.Raw.fbCard, "#fff", "Raw.fbCard")
assertEqual(AuroraUiTokens.Raw.spaceMd, "16px", "Raw.spaceMd")
assertEqual(AuroraUiTokens.Raw.radiusSm, "0.5rem", "Raw.radiusSm")
assertEqual(AuroraUiTokens.Raw.fontSans, "Avenir Next, system-ui, sans-serif", "Raw.fontSans")
assertEqual(AuroraUiTokens.fontSans, "Avenir Next, system-ui, sans-serif", "fontSans")
assertEqual(AuroraUiTokens.spaceMd, CGFloat(16), "spaceMd")
assertEqual(AuroraUiTokens.Metrics.spaceMd, CGFloat(16), "Metrics.spaceMd")
assertEqual(AuroraUiTokens.radiusSm, CGFloat(8), "radiusSm")
assertEqual(AuroraUiTokens.Metrics.radiusSm, CGFloat(8), "Metrics.radiusSm")
assertEqual(AuroraUiTokens.` + "`class`" + `, CGFloat(12), "keyword metric")

let sendColor: @Sendable () -> Color = { AuroraUiTokens.fbCard }
let sendAlt: @Sendable () -> Color = { AuroraUiTokens.Colors.tint }
_ = (sendColor(), sendAlt(), AuroraUiTokens.` + "`default`" + `)

struct PreviewView: View {
    var body: some View {
        Text(AuroraUiTokens.fontSans)
            .padding(AuroraUiTokens.spaceMd)
            .foregroundColor(AuroraUiTokens.fbCard)
            .background(AuroraUiTokens.Colors.accent)
            .overlay(
                RoundedRectangle(cornerRadius: AuroraUiTokens.Metrics.radiusSm)
                    .stroke(AuroraUiTokens.overlay, lineWidth: 1)
            )
    }
}
_ = PreviewView.self
print("OK")
`
	if err := os.WriteFile(mainPath, []byte(driver), 0600); err != nil {
		t.Fatal(err)
	}

	args := []string{"-swift-version", "6"}
	if sdkOut, sdkErr := exec.Command("xcrun", "--show-sdk-path").Output(); sdkErr == nil {
		if sdk := strings.TrimSpace(string(sdkOut)); sdk != "" {
			args = append(args, "-sdk", sdk)
		}
	}

	typecheckArgs := append(append([]string(nil), args...), "-typecheck", tokensPath)
	if out, err := exec.Command(swiftc, typecheckArgs...).CombinedOutput(); err != nil {
		t.Fatalf("swiftc -typecheck failed: %v\n%s\n\nGenerated Swift:\n%s", err, out, swiftBytes)
	}

	compileArgs := append(append([]string(nil), args...), "-framework", "SwiftUI", "-o", binPath, tokensPath, mainPath)
	if out, err := exec.Command(swiftc, compileArgs...).CombinedOutput(); err != nil {
		t.Fatalf("swiftc compilation failed: %v\n%s\n\nGenerated Swift:\n%s", err, out, swiftBytes)
	}

	runOut, err := exec.Command(binPath).CombinedOutput()
	if err != nil {
		t.Fatalf("compiled Swift binary failed: %v\n%s", err, runOut)
	}
	if string(runOut) != "OK\n" {
		t.Fatalf("unexpected binary output: %q", runOut)
	}
}

