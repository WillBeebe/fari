package ui

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	f4css "github.com/WillBeebe/fari/wire/fari4/stylesheet"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestCompileStyleSheetExtendedPropertiesUTF8NestingAndScope(t *testing.T) {
	spec := ir.StyleSheetSpec{
		Name:                 "inspector_styles",
		Scope:                "job_inspector",
		ReducedMotionSupport: true,
		Tokens: map[string]string{
			"bg_surface": "#0b1020",
			"accent":     "#38bdf8",
			"arrow_icon": `"→"`,
		},
		Rules: []ir.StyleRuleSpec{
			{
				Selector: ".board-grid",
				Properties: map[string]string{
					"display":          "grid",
					"place-content":    "center space-between",
					"place-self":       "stretch center",
					"columns":          "2 280px",
					"writing-mode":     "horizontal-tb",
					"scroll-snap-type": "y mandatory",
				},
			},
			{
				Selector: ".job-card, .replay-row",
				Properties: map[string]string{
					"scroll-snap-align": "start",
					"scroll-snap-stop":  "always",
					"background-image":  "url('/assets/grid-pattern.svg')",
					"content":           `"✓ 検査 →"`,
				},
			},
			{
				// 1-level & nesting flattened against preceding base rule
				Selector: "&:hover, &[data-status=\"failed\"]",
				Properties: map[string]string{
					"border-color": "var(--accent)",
					"outline":      "2px solid var(--accent)",
				},
			},
			{
				Selector: "& > .badge",
				Properties: map[string]string{
					"place-self":   "center end",
					"writing-mode": "vertical-rl",
				},
			},
		},
	}

	compiled, err := CompileStyleSheet(spec)
	if err != nil {
		t.Fatalf("CompileStyleSheet failed: %v", err)
	}
	css := string(compiled.CSS)
	for _, want := range []string{
		`[data-fari-scope="job_inspector"] {`,
		`--accent: #38bdf8;`,
		`--arrow-icon: "→";`,
		`--bg-surface: #0b1020;`,
		`[data-fari-scope="job_inspector"] .board-grid {`,
		`place-content: center space-between;`,
		`place-self: stretch center;`,
		`columns: 2 280px;`,
		`writing-mode: horizontal-tb;`,
		`scroll-snap-type: y mandatory;`,
		`scroll-snap-align: start;`,
		`scroll-snap-stop: always;`,
		`background-image: url('/assets/grid-pattern.svg');`,
		`content: "✓ 検査 →";`,
		`[data-fari-scope="job_inspector"] .job-card:hover, [data-fari-scope="job_inspector"] .replay-row:hover, [data-fari-scope="job_inspector"] .job-card[data-status="failed"], [data-fari-scope="job_inspector"] .replay-row[data-status="failed"] {`,
		`[data-fari-scope="job_inspector"] .job-card > .badge, [data-fari-scope="job_inspector"] .replay-row > .badge {`,
		`@media (prefers-reduced-motion: reduce) {`,
		`[data-fari-scope="job_inspector"][data-reduced-motion="true"]`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("compiled CSS missing %q\n--- CSS ---\n%s", want, css)
		}
	}
	// Determinism check.
	compiled2, err := CompileStyleSheet(spec)
	if err != nil || compiled.SHA256 != compiled2.SHA256 || string(compiled.CSS) != string(compiled2.CSS) {
		t.Fatalf("CompileStyleSheet is non-deterministic")
	}
}

func TestCompileStyleSheetRejectsUnsafeURLsAndDeepNesting(t *testing.T) {
	badValues := []struct {
		name string
		prop string
		val  string
	}{
		{"data_url_single", "background-image", `url('data:image/svg+xml,<svg/>')`},
		{"data_url_double", "background-image", `url("data:text/css,body{}")`},
		{"http_url", "background-image", `url('http://evil.example/track.png')`},
		{"https_url", "background-image", `url('https://evil.example/track.png')`},
		{"proto_relative", "background-image", `url('//evil.example/a.png')`},
		{"javascript_url", "background-image", `url('javascript:alert(1)')`},
		{"traversal_url", "background-image", `url('/../secret.svg')`},
		{"unquoted_url", "background-image", `url(/logo.svg)`},
		{"spaced_url", "background-image", `url ('/logo.svg')`},
		{"expression", "width", `expression(alert(1))`},
		{"import_injection", "content", `@import url('/a.css')`},
		{"image_set", "background-image", `image-set('/a.png' 1x)`},
		{"comment_injection", "color", `red /* evil */`},
		{"semicolon_injection", "color", `red; background: blue`},
		{"bidi_override", "content", "\"ok\u202eevil\""},
		{"control_char", "content", "\"bad\x07bell\""},
		{"http_in_content", "content", `"http://exfil.example"`},
		{"data_in_content", "content", `"data:text/html,hi"`},
	}

	for _, tc := range badValues {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CompileStyleSheet(ir.StyleSheetSpec{
				Name:  "bad",
				Scope: "s",
				Rules: []ir.StyleRuleSpec{{
					Selector:   ".x",
					Properties: map[string]string{tc.prop: tc.val},
				}},
			})
			if err == nil {
				t.Fatalf("expected rejection for unsafe CSS value %s=%q", tc.prop, tc.val)
			}
		})
	}

	// Nesting rejections.
	badNestCases := [][]ir.StyleRuleSpec{
		// Orphan & with no base selector
		{{Selector: "&:hover", Properties: map[string]string{"color": "red"}}},
		// Multi-level &&
		{
			{Selector: ".card", Properties: map[string]string{"color": "white"}},
			{Selector: "&&:hover", Properties: map[string]string{"color": "red"}},
		},
		// Two & in one selector item
		{
			{Selector: ".card", Properties: map[string]string{"color": "white"}},
			{Selector: "& .inner &", Properties: map[string]string{"color": "red"}},
		},
	}
	for i, rules := range badNestCases {
		if _, err := CompileStyleSheet(ir.StyleSheetSpec{Name: "bad_nest", Rules: rules}); err == nil {
			t.Errorf("case %d: expected rejection for invalid '&' nesting", i)
		}
	}
}

func TestCompileExtendedStylesheetDSLAndNestFlattening(t *testing.T) {
	src := `fari 5
export stylesheet p5_inspector
rule ".panel"
  display = "grid"
  place_content = "start stretch"
  columns = "2 auto"
  writing_mode = "horizontal-tb"
  scroll_snap_type = "y proximity"
  nest "&:hover, &.selected"
    place_self = "center"
    scroll_snap_align = "center"
    content = "\"⚡ 実行中 →\""
  end
  nest "& > .title"
    color = "#f8fafc"
  end
end
end
`
	compiled, err := CompileExtendedStylesheet([]byte(src), StylesheetOptions{
		Scope:                "p5_scope",
		ReducedMotionSupport: true,
	})
	if err != nil {
		t.Fatalf("CompileExtendedStylesheet failed: %v", err)
	}
	css := string(compiled.CSS)
	for _, want := range []string{
		`[data-fari-scope="p5_scope"] .panel {`,
		`place-content: start stretch;`,
		`columns: 2 auto;`,
		`writing-mode: horizontal-tb;`,
		`scroll-snap-type: y proximity;`,
		`[data-fari-scope="p5_scope"] .panel:hover, [data-fari-scope="p5_scope"] .panel.selected {`,
		`place-self: center;`,
		`scroll-snap-align: center;`,
		`content: "⚡ 実行中 →";`,
		`[data-fari-scope="p5_scope"] .panel > .title {`,
		`@media (prefers-reduced-motion: reduce) {`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("DSL CSS missing %q\n%s", want, css)
		}
	}

	// Reject 2-level nesting in DSL.
	badDeep := `fari 5
export stylesheet bad_deep
rule ".a"
  color = "red"
  nest "& .b"
    color = "blue"
    nest "& .c"
      color = "green"
    end
  end
end
end
`
	if _, err := CompileExtendedStylesheet([]byte(badDeep), StylesheetOptions{}); err == nil {
		t.Fatalf("expected rejection for 2-level nest block in DSL")
	}
}

func TestExistingRepositoryStylesheetCorpusCompatibility(t *testing.T) {
	repoRoot := filepath.Clean(filepath.Join("..", "..", ".."))
	dirs := []string{
		filepath.Join(repoRoot, "web"),
		filepath.Join(repoRoot, "site"),
		filepath.Join(repoRoot, "games"),
	}

	checked := 0
	for _, root := range dirs {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".fari") {
				return err
			}
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			if !f4css.IsStylesheet(raw) {
				return nil
			}
			checked++
			f4Prog, err := f4css.Compile(raw)
			if err != nil {
				t.Errorf("fari4 baseline stylesheet %s failed: %v", path, err)
				return nil
			}
			p5Prog, err := CompileExtendedStylesheet(raw, StylesheetOptions{})
			if err != nil {
				t.Errorf("P5 CompileExtendedStylesheet failed on existing corpus file %s: %v", path, err)
				return nil
			}
			if p5Prog.Name != f4Prog.Entry {
				t.Errorf("%s: entry name got %q want %q", path, p5Prog.Name, f4Prog.Entry)
			}
			if len(p5Prog.CSS) == 0 || p5Prog.Rules == 0 {
				t.Errorf("%s: emitted empty CSS", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if checked < 5 {
		t.Fatalf("expected to validate at least 5 existing repository stylesheets, checked=%d", checked)
	}
	t.Logf("Validated %d existing Fari 4 repository stylesheets cleanly under P5 extended stylesheet compiler", checked)
}
