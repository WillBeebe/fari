package stylesheet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func runPy3StyleCheck(t *testing.T, code, stubs []byte, script string) string {
	t.Helper()
	py3, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not found: %v", err)
	}
	dir := t.TempDir()
	modPath := filepath.Join(dir, "tokens.py")
	if err := os.WriteFile(modPath, code, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(py3, "-m", "py_compile", modPath).CombinedOutput(); err != nil {
		t.Fatalf("py_compile failed: %v\n%s\n%s", err, out, code)
	}
	if len(stubs) > 0 {
		stubPath := filepath.Join(dir, "tokens.pyi")
		if err := os.WriteFile(stubPath, stubs, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(py3, "-c", fmt.Sprintf("import ast, pathlib; ast.parse(pathlib.Path(%q).read_text('utf-8'))", stubPath)).CombinedOutput(); err != nil {
			t.Fatalf("stub ast.parse failed: %v\n%s\n%s", err, out, stubs)
		}
	}
	if script == "" {
		return ""
	}
	runPath := filepath.Join(dir, "check.py")
	if err := os.WriteFile(runPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py3, runPath)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 check failed: %v\n%s", err, out)
	}
	return string(out)
}

func TestCompilePythonBasicDeterminismAndRuntime(t *testing.T) {
	src := []byte(`fari 4
export stylesheet aurora_graph
rule ":root"
  token fb_card = "#fff"
  token panel_alpha = "#0f8c"
  token bg_panel = "#171925"
  token overlay = "#0417138a"
  token accent = "rgb(16, 185, 129)"
  token shadow_tint = "rgba(0, 0, 0, 0.3)"
  token space_sm = "8px"
  token radius_md = "1.5rem"
  token line_height = "1.5"
  token font_sans = "Avenir Next, system-ui, sans-serif"
  token class = "12px"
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

	got1, err := CompilePython(src, "ui.theme")
	if err != nil {
		t.Fatalf("CompilePython(1): %v", err)
	}
	got2, err := CompilePython(src, "ui.theme")
	if err != nil {
		t.Fatalf("CompilePython(2): %v", err)
	}
	if !bytes.Equal(got1, got2) {
		t.Fatalf("CompilePython output is non-deterministic")
	}

	stubs, err := CompilePythonStubs(src, "ui.theme")
	if err != nil {
		t.Fatalf("CompilePythonStubs: %v", err)
	}

	sum := sha256.Sum256(src)
	wantSHA := hex.EncodeToString(sum[:])

	out := runPy3StyleCheck(t, got1, stubs, fmt.Sprintf(`
import math
import tokens as tk

assert tk.FARI_TARGET == "python"
assert tk.FARI_PACKAGE == "ui.theme"
assert tk.ENTRY == "aurora_graph"
assert tk.SOURCE_SHA256 == %q

assert tk.Raw.space_sm == "8px"
assert tk.Raw.compact_gap == "0.5rem"
assert tk.Raw.font_sans == "Avenir Next, system-ui, sans-serif"
assert tk.Raw.class_ == "12px"

assert math.isclose(tk.Metrics.space_sm, 8.0)
assert math.isclose(tk.Metrics.radius_md, 24.0)  # 1.5 * 16
assert math.isclose(tk.Metrics.compact_gap, 8.0) # 0.5 * 16
assert math.isclose(tk.Metrics.line_height, 1.5)
assert math.isclose(tk.Metrics.class_, 12.0)

assert math.isclose(tk.Colors.fb_card.r, 1.0)
assert math.isclose(tk.Colors.fb_card.g, 1.0)
assert math.isclose(tk.Colors.fb_card.b, 1.0)
assert math.isclose(tk.Colors.fb_card.a, 1.0)
assert math.isclose(tk.Colors.shadow_tint.a, 0.3, rel_tol=1e-4)
assert tk.Colors.bg_panel.css == "#171925"
assert len(tk.Colors.accent.rgba_tuple()) == 4

assert tk.font_sans == tk.Raw.font_sans
assert tk.space_sm == tk.Metrics.space_sm
assert tk.bg_panel == tk.Colors.bg_panel
print("STYLE_OK")
`, wantSHA))
	if !strings.Contains(out, "STYLE_OK") {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestCompilePythonDiagnosticsAndBadPackage(t *testing.T) {
	valid := []byte("fari 4\nexport stylesheet demo\nrule \":root\"\n  token gap = \"4px\"\nend\nend\n")
	if _, err := CompilePython(valid, "for"); err == nil {
		t.Fatalf("expected error for keyword package name")
	}
	if _, err := CompilePython(valid, "1bad"); err == nil {
		t.Fatalf("expected error for invalid package name")
	}

	invalid := []byte("fari 4\nexport stylesheet bad\nrule \"div\"\n  bad_prop = \"url(http://evil)\"\nend\nend\n")
	_, cssErr := Compile(invalid)
	_, pyErr := CompilePython(invalid, "")
	if cssErr == nil || pyErr == nil {
		t.Fatalf("expected diagnostics from both Compile (%v) and CompilePython (%v)", cssErr, pyErr)
	}
	if d1, ok1 := cssErr.(*spec.Diag); ok1 {
		if d2, ok2 := pyErr.(*spec.Diag); !ok2 || d1.Code != d2.Code {
			t.Fatalf("diagnostic mismatch: css=%v py=%v", cssErr, pyErr)
		}
	}
}

func TestCompilePythonLayersAndThemesRuntime(t *testing.T) {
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
  container "(width < 480px)"
    rule ":root"
      token space_md = "12px"
      token compact_gap = "0.5rem"
    end
  end
end
end
`)
	got, err := CompilePython(src, "ui.tokens")
	if err != nil {
		t.Fatalf("CompilePython failed: %v", err)
	}
	stubs, err := CompilePythonStubs(src, "ui.tokens")
	if err != nil {
		t.Fatalf("CompilePythonStubs failed: %v", err)
	}
	out := runPy3StyleCheck(t, got, stubs, `
import math
import tokens as tk

assert tk.LAYERS == ("base", "tokens", "components", "utilities")
assert tk.THEMES == ("dark", "light")
assert tk.CSSVars.surface == "--surface"
assert tk.CSSVars.space_md == "--space-md"
assert tk.Raw.surface == "#ffffff"
assert math.isclose(tk.Metrics.space_md, 16.0)
assert math.isclose(tk.Metrics.compact_gap, 8.0)

assert tk.Themes.dark.Raw.surface == "#0f172a"
assert tk.Themes.dark.CSSVars.surface == "--surface"
assert tk.Themes.dark.Colors.surface.css == "#0f172a"
assert math.isclose(tk.Themes.dark.Metrics.dark_only, 4.0)
assert tk.Themes.light.Raw.surface == "#f8fafc"
assert tk.Themes.light.Colors.surface.css == "#f8fafc"

for sym in ("LAYERS", "THEMES", "CSSVars", "Themes"):
    assert sym in tk.__all__
print("LAYERS_THEMES_OK")
`)
	if !strings.Contains(out, "LAYERS_THEMES_OK") {
		t.Fatalf("unexpected python output: %s", out)
	}
}
