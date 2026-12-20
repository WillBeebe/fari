package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const cssSource = `fari 4
export stylesheet aurora
rule "html[data-theme=aurora]"
  token canvas = "#101820"
  background_color = "var(--canvas)"
end
end
`

func TestCSSCompilerFacadeAndCLI(t *testing.T) {
	src := []byte(cssSource)
	want := []byte("html[data-theme=aurora] {\n  --canvas: #101820;\n  background-color: var(--canvas);\n}\n")
	if err := compiler.Check(src); err != nil {
		t.Fatalf("check stylesheet: %v", err)
	}
	for name, compile := range map[string]func([]byte) ([]byte, error){
		"compiler": compiler.CompileCSS,
		"fari4":    fari4.CompileCSS,
	} {
		got, err := compile(src)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s compile = %q, %v; want %q", name, got, err, want)
		}
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "aurora.fari")
	if err := os.WriteFile(input, src, 0600); err != nil {
		t.Fatal(err)
	}
	stdout, err := captureCommandStdout(t, []string{"css", input})
	if err != nil || stdout != string(want) {
		t.Fatalf("faric css stdout = %q, %v", stdout, err)
	}
	output := filepath.Join(dir, "aurora.css")
	if err := command([]string{"css", "-o", output, input}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("faric css -o = %q, %v", got, err)
	}
	if err := command([]string{"css", "-o", output, input}); err == nil {
		t.Fatal("faric css overwrote existing output")
	}
	for _, args := range [][]string{
		{"go"}, {"go", "-package", "p"}, {"go", "-html", "-package", "p"},
		{"rust"}, {"build", "-target", "go"}, {"build", "-target", "rust"},
	} {
		args = append(args, input)
		if err := command(args); err == nil || !strings.Contains(err.Error(), "faric css") {
			t.Fatalf("%v should direct stylesheet to CSS target, got %v", args, err)
		}
	}
	for name, compile := range map[string]func() ([]byte, error){
		"Go library": func() ([]byte, error) {
			return compiler.CompileGoLibrary(src, compiler.GoLibraryOptions{Package: "p"})
		},
		"Go HTML": func() ([]byte, error) { return compiler.CompileGoHTML(src, "p") },
		"Fari 4 library": func() ([]byte, error) {
			return fari4.CompileGoLibrary(src, codegen.LibraryOptions{Package: "p"}, spec.DefaultProfile())
		},
		"Fari 4 HTML": func() ([]byte, error) { return fari4.CompileGoHTML(src, "p") },
	} {
		if _, err := compile(); err == nil || !strings.Contains(err.Error(), "faric css") {
			t.Errorf("%s API should direct stylesheet to CSS target, got %v", name, err)
		}
	}
}

func TestCSSExplainMetadata(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "aurora.fari")
	if err := os.WriteFile(input, []byte(cssSource), 0600); err != nil {
		t.Fatal(err)
	}
	textOut, err := captureCommandStdout(t, []string{"explain", input})
	if err != nil || !strings.Contains(textOut, "stylesheet_entry: aurora") || !strings.Contains(textOut, "target=css rules=1 declarations=2") {
		t.Fatalf("text explain metadata = %q, %v", textOut, err)
	}
	jsonOut, err := captureCommandStdout(t, []string{"explain", "-json", input})
	if err != nil {
		t.Fatal(err)
	}
	var report spec.ExplainReport
	if err := json.Unmarshal([]byte(jsonOut), &report); err != nil {
		t.Fatalf("invalid explain JSON: %v", err)
	}
	css, err := compiler.CompileCSS([]byte(cssSource))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(css)
	if report.Module != input || report.Dimensions["stylesheet_entry"] != "aurora" || report.InterfaceDigest != hex.EncodeToString(digest[:]) || !strings.Contains(report.CostContributors["stylesheet"], "output_sha256="+hex.EncodeToString(digest[:])) {
		t.Fatalf("missing stylesheet explanation fields: %+v", report)
	}
}

func TestCSSLayersPropertiesThemesCLI(t *testing.T) {
	const layeredSrc = `fari 4
export stylesheet layered_theme
layer base, tokens, components, utilities
property --accent <color>
  inherits = false
  initial_value = "#10b981"
end
layer "tokens"
  rule ":root"
    token surface = "#ffffff"
  end
  theme dark
    rule ":root"
      token surface = "#0f172a"
    end
  end
end
layer "components"
  media "(max-width: 720px)"
    rule ".card"
      background_color = "var(--surface)"
    end
  end
end
end
`
	dir := t.TempDir()
	input := filepath.Join(dir, "layered.fari")
	if err := os.WriteFile(input, []byte(layeredSrc), 0600); err != nil {
		t.Fatal(err)
	}
	stdout, err := captureCommandStdout(t, []string{"css", input})
	if err != nil {
		t.Fatalf("faric css failed: %v", err)
	}
	for _, want := range []string{
		"@layer base, tokens, components, utilities;",
		"@property --accent {",
		`syntax: "<color>";`,
		"inherits: false;",
		"initial-value: #10b981;",
		"@layer tokens {",
		"@media (prefers-color-scheme: dark) {",
		`[data-theme="dark"] {`,
		"@layer components {",
		"  @media (max-width: 720px) {",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %q in faric css stdout:\n%s", want, stdout)
		}
	}
	explainOut, err := captureCommandStdout(t, []string{"explain", input})
	if err != nil || !strings.Contains(explainOut, "stylesheet_entry: layered_theme") {
		t.Fatalf("faric explain failed: %q, %v", explainOut, err)
	}
}
