package stylesheet

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestCompile(t *testing.T) {
	src := `fari 4
export stylesheet aurora_graph
rule "html[data-theme=aurora] .g-node[data-bucket=ok] .node-bg, :root"
 token fb_card = "#fff"
 background_image = "linear-gradient(90deg, #fff, rgb(1 2 3 / 50%))"
 stroke_width = "calc(2px + var(--size))"
end
media "(max-width: 720px)"
 rule "html[data-theme=aurora] > .node:hover"
  opacity = "0.5"
 end
end
end
`
	p, err := Compile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := ":root"
	if p.Entry != "aurora_graph" || p.Rules != 2 || p.Declarations != 4 || !strings.Contains(string(p.CSS), want) || !strings.Contains(string(p.CSS), "  --fb-card: #fff;\n") || !strings.Contains(string(p.CSS), "@media (max-width: 720px) {") {
		t.Fatalf("unexpected program: %+v\n%s", p, p.CSS)
	}
	p2, err := Compile([]byte(src))
	if err != nil || string(p.CSS) != string(p2.CSS) {
		t.Fatal("nondeterministic output", err)
	}
}
func TestReject(t *testing.T) {
	cases := []string{
		`rule "a, body { color: red }"`, `rule "a, > body"`, `rule "a,,body"`, `rule "a[foo=bar]body"`, `rule "a:not(.x, > body)"`,
	}
	for _, header := range cases {
		src := "fari 4\nexport stylesheet test\n" + header + "\ncolor = \"red\"\nend\nend\n"
		if _, err := Compile([]byte(src)); err == nil {
			t.Errorf("accepted %s", header)
		}
	}
	decls := []string{`color = "red; background: blue"`, `color = "url (https://example.com)"`, `color = "red!important"`, `color = "red/*x*/"`, `color = "var(--x"`, `color = "red\evil"`, `not_a_property = "red"`, `background-color = "red"`, `color = "red" extra`, `token color = "red";`, "color = \"red\"\ncolor = \"blue\""}
	for _, decl := range decls {
		src := "fari 4\nexport stylesheet test\nrule \".x\"\n" + decl + "\nend\nend\n"
		if _, err := Compile([]byte(src)); err == nil {
			t.Errorf("accepted %s", decl)
		}
	}
	for _, src := range []string{"fari 4\nexport stylesheet x\nend\n", "fari 4\nexport stylesheet x\nrule \".x\"\ncolor = \"red\"\nend\n", "fari 4\nexport stylesheet x\nmedia \"(max-width: 1px)\"\nend\nend\n", "fari 4\nexport stylesheet x\nrule \".x\"\nend\nend\n"} {
		if _, err := Compile([]byte(src)); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
}
func TestIsStylesheet(t *testing.T) {
	for _, src := range []string{"fari 4\nexport stylesheet x\n", "fari 4\nexport stylesheet\nrule \"x\"\n", "fari 4\nexport\nstylesheet x\n"} {
		if !IsStylesheet([]byte(src)) {
			t.Errorf("not detected %q", src)
		}
	}
	for _, src := range []string{"fari 4\nexport fn foo() returns Text\nreturn \"export stylesheet\"\nend\n", "fari 4\n# export stylesheet x\n"} {
		if IsStylesheet([]byte(src)) {
			t.Errorf("false positive %q", src)
		}
	}
}

func TestFunctionalPseudo(t *testing.T) {
	for _, sel := range []string{`.item:nth-child(2)`, `.item:nth-of-type(2n + 1)`, `.item:nth-last-child(odd)`, `.item:not(.a, .b)`, `.card:has(> .title)`, `.item:has(+ .item, ~ .other)`} {
		src := "fari 4\nexport stylesheet test\nrule \"" + sel + "\"\ncolor = \"red\"\nend\nend\n"
		if _, err := Compile([]byte(src)); err != nil {
			t.Errorf("selector %q: %v", sel, err)
		}
	}
	for _, sel := range []string{`.item:nth-child(2, body)`, `.item:nth-child(2)body`, `.item:nth-child(2; color:red)`, `.item:nth-child(2n +)`, `.card:has(> > .title)`, `.card:has(>, .title)`} {
		src := "fari 4\nexport stylesheet test\nrule \"" + sel + "\"\ncolor = \"red\"\nend\nend\n"
		if _, err := Compile([]byte(src)); err == nil {
			t.Errorf("accepted selector %q", sel)
		}
	}
}

func TestResponsivePalette(t *testing.T) {
	for _, condition := range []string{"(min-width: 900px)", "(max-width: 412px)", "(prefers-reduced-motion: reduce)"} {
		src := `fari 4
export stylesheet dark
media "` + condition + `"
rule ".light"
  stop_color = "var(--edge)"
  stop_opacity = "0.5"
  color_scheme = "dark"
end
end
end
`
		p, err := Compile([]byte(src))
		if err != nil || !strings.Contains(string(p.CSS), "@media "+condition+" {") {
			t.Fatalf("media %s: %v", condition, err)
		}
		if _, err := Compile([]byte(strings.Replace(src, condition, "(min-width: 123px) {", 1))); err == nil {
			t.Fatal("accepted malformed media condition")
		}
	}
}

func TestKeyframesContainerExtendedMediaAndValues(t *testing.T) {
	src := `fari 4
export stylesheet full
keyframes "pulse-dot"
  stop "0%, 100%"
    opacity = "0.4"
    transform = "scale(1)"
  end
  stop "50%"
    opacity = "1"
    transform = "scale(1.2)"
  end
end
container "(width < 452px)"
  rule ".card"
    display = "block"
    padding_inline = "8px"
  end
end
media "(hover: none), (pointer: coarse)"
  rule ".btn[data-tier=\"1\"]"
    display = "none" important
  end
end
media "(prefers-color-scheme: light) and (min-width: 720px)"
  rule "body"
    webkit_font_smoothing = "antialiased"
    font_family = "-apple-system, \"Segoe UI\", sans-serif"
  end
end
rule ".icon[fill^=\"url(\"]::before, .seg:not([fill^=\"url(\"])"
  content = "\"\u00b7 \""
  background = "url('/logo.svg') center / 56% no-repeat"
end
end
`
	p, err := Compile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	css := string(p.CSS)
	for _, want := range []string{
		"@keyframes pulse-dot {",
		"  0%, 100% {",
		"  50% {",
		"@container (width < 452px) {",
		"    padding-inline: 8px;",
		"@media (hover: none), (pointer: coarse) {",
		`  .btn[data-tier="1"] {`,
		"    display: none !important;",
		"@media (prefers-color-scheme: light) and (min-width: 720px) {",
		"    -webkit-font-smoothing: antialiased;",
		`    font-family: -apple-system, "Segoe UI", sans-serif;`,
		`.icon[fill^="url("]::before, .seg:not([fill^="url("]) {`,
		"  content: \"· \";",
		"  background: url('/logo.svg') center / 56% no-repeat;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %q in:\n%s", want, css)
		}
	}
}

func TestRejectExtendedCSS(t *testing.T) {
	cases := []string{
		`keyframes "none"` + "\n" + `stop "from"` + "\n" + `opacity = "0"` + "\nend\nend\n",
		`keyframes "empty"` + "\nend\n",
		`keyframes "bad"` + "\n" + `stop "150%"` + "\n" + `opacity = "0"` + "\nend\nend\n",
		`keyframes "bad"` + "\n" + `rule ".x"` + "\n" + `opacity = "0"` + "\nend\nend\n",
		`container "(width < 400px)"` + "\nend\n",
		`container "bad; {}"` + "\n" + `rule ".x"` + "\n" + `color = "red"` + "\nend\nend\n",
		`media "(hover: hover),"` + "\n" + `rule ".x"` + "\n" + `color = "red"` + "\nend\nend\n",
		`media "screen and (min-width: 1px)"` + "\n" + `rule ".x"` + "\n" + `color = "red"` + "\nend\nend\n",
		`media "(min-width: 1px)"` + "\n" + `media "(max-width: 2px)"` + "\n" + `rule ".x"` + "\n" + `color = "red"` + "\nend\nend\nend\n",
		`rule ".x"` + "\n" + `background = "url('https://evil.example/a.png')"` + "\nend\n",
		`rule ".x"` + "\n" + `background = "url('//evil.example/a.png')"` + "\nend\n",
		`rule ".x"` + "\n" + `background = "url('/../secret')"` + "\nend\n",
		`rule ".x"` + "\n" + `background = "url('data:image/svg+xml,x')"` + "\nend\n",
		`rule ".x"` + "\n" + `background = "url(/logo.svg)"` + "\nend\n",
		`rule ".x"` + "\n" + `background = "url ('/logo.svg')"` + "\nend\n",
		`rule ".x"` + "\n" + `width = "expression(1+1)"` + "\nend\n",
		`rule ".x"` + "\n" + `token x = "1" important` + "\nend\n",
		`rule ".x"` + "\n" + `content = "\"\u0000\""` + "\nend\n",
		`rule ".x"` + "\n" + `content = "\"\ud800\""` + "\nend\n",
		`rule ".x"` + "\n" + `content = "\n"` + "\nend\n",
		`rule "a[foo=\"bar\"]body"` + "\n" + `color = "red"` + "\nend\n",
		`rule "a[foo=\"b]r\"]"` + "\n" + `color = "red"` + "\nend\n",
	}
	for _, body := range cases {
		src := "fari 4\nexport stylesheet bad\n" + body + "end\n"
		if _, err := Compile([]byte(src)); err == nil {
			t.Errorf("accepted invalid stylesheet:\n%s", body)
		}
	}
}

func TestTableLayoutProperties(t *testing.T) {
	p, err := Compile([]byte(`fari 4
export stylesheet comparisons
rule "table"
 border_collapse = "separate"
 border_spacing = "0 4px"
 caption_side = "bottom"
 empty_cells = "hide"
 table_layout = "fixed"
end
end
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"border-collapse: separate;", "border-spacing: 0 4px;", "caption-side: bottom;", "empty-cells: hide;", "table-layout: fixed;"} {
		if !strings.Contains(string(p.CSS), s) {
			t.Errorf("missing %q in %s", s, p.CSS)
		}
	}
}

func TestCompileLayersPropertiesThemesGolden(t *testing.T) {
	src := `fari 4
export stylesheet layered_aurora
layer base, tokens, components, utilities
property --accent <color>
  inherits = false
  initial_value = "#10b981"
end
property "--radius" "<length>"
  inherits = "true"
  initial_value = "8px"
end
property "--custom-any"
  syntax = "*"
  inherits = "false"
end
layer "tokens"
  rule ":root"
    token surface = "#ffffff"
    token space_md = "16px"
  end
  theme dark
    rule ":root"
      token surface = "#0f172a"
      color_scheme = "dark"
    end
  end
  theme "light"
    rule ":root"
      token surface = "#f8fafc"
      color_scheme = "light"
    end
  end
end
layer "components"
  rule ".card"
    background_color = "var(--surface)"
    border_radius = "var(--radius)"
  end
  media "(max-width: 720px)"
    rule ".card"
      padding = "8px"
    end
  end
  container "card (width < 480px)"
    rule ".card"
      display = "block"
    end
  end
end
end
`
	wantCSS := `@layer base, tokens, components, utilities;
@property --accent {
  syntax: "<color>";
  inherits: false;
  initial-value: #10b981;
}
@property --radius {
  syntax: "<length>";
  inherits: true;
  initial-value: 8px;
}
@property --custom-any {
  syntax: "*";
  inherits: false;
}
@layer tokens {
  :root {
    --surface: #ffffff;
    --space-md: 16px;
  }
  @media (prefers-color-scheme: dark) {
    :root:not([data-theme="light"]) {
      --surface: #0f172a;
      color-scheme: dark;
    }
  }
  :root[data-theme="dark"] {
    --surface: #0f172a;
    color-scheme: dark;
  }
  @media (prefers-color-scheme: light) {
    :root:not([data-theme="dark"]) {
      --surface: #f8fafc;
      color-scheme: light;
    }
  }
  :root[data-theme="light"] {
    --surface: #f8fafc;
    color-scheme: light;
  }
}
@layer components {
  .card {
    background-color: var(--surface);
    border-radius: var(--radius);
  }
  @media (max-width: 720px) {
    .card {
      padding: 8px;
    }
  }
  @container card (width < 480px) {
    .card {
      display: block;
    }
  }
}
`
	p, err := Compile([]byte(src))
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if string(p.CSS) != wantCSS {
		t.Fatalf("golden CSS mismatch:\ngot:\n%s\nwant:\n%s", p.CSS, wantCSS)
	}
	if strings.Join(p.Layers, ",") != "base,tokens,components,utilities" {
		t.Fatalf("Layers = %v, want [base tokens components utilities]", p.Layers)
	}
	if strings.Join(p.Themes, ",") != "dark,light" {
		t.Fatalf("Themes = %v, want [dark light]", p.Themes)
	}
	p2, err := Compile([]byte(src))
	if err != nil || string(p.CSS) != string(p2.CSS) {
		t.Fatalf("nondeterministic CSS output: %v", err)
	}
}

func TestThemeSelectorScopingGolden(t *testing.T) {
	src := `fari 4
export stylesheet theme_scoping
theme dark
  rule ":root .card"
    color = "#e2e8f0"
  end
  rule ":root > body"
    background_color = "#020617"
  end
  rule ":root[data-density=compact]"
    padding = "4px"
  end
  rule ":root:has(.x)"
    opacity = "0.95"
  end
  rule ":root.compact"
    margin = "0"
  end
  rule ".card"
    border_color = "#334155"
  end
  rule "html.compact .card, :root .pill"
    display = "flex"
  end
end
theme light
  rule ":root .card"
    color = "#0f172a"
  end
end
end
`
	wantCSS := `@media (prefers-color-scheme: dark) {
  :root:not([data-theme="light"]) .card {
    color: #e2e8f0;
  }
  :root:not([data-theme="light"]) > body {
    background-color: #020617;
  }
  :root:not([data-theme="light"])[data-density=compact] {
    padding: 4px;
  }
  :root:not([data-theme="light"]):has(.x) {
    opacity: 0.95;
  }
  :root:not([data-theme="light"]).compact {
    margin: 0;
  }
  :root:not([data-theme="light"]) .card {
    border-color: #334155;
  }
  html:not([data-theme="light"]).compact .card, :root:not([data-theme="light"]) .pill {
    display: flex;
  }
}
:root[data-theme="dark"] .card {
  color: #e2e8f0;
}
:root[data-theme="dark"] > body {
  background-color: #020617;
}
:root[data-theme="dark"][data-density=compact] {
  padding: 4px;
}
:root[data-theme="dark"]:has(.x) {
  opacity: 0.95;
}
:root[data-theme="dark"].compact {
  margin: 0;
}
[data-theme="dark"] .card {
  border-color: #334155;
}
html[data-theme="dark"].compact .card, :root[data-theme="dark"] .pill {
  display: flex;
}
@media (prefers-color-scheme: light) {
  :root:not([data-theme="dark"]) .card {
    color: #0f172a;
  }
}
:root[data-theme="light"] .card {
  color: #0f172a;
}
`
	p, err := Compile([]byte(src))
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if string(p.CSS) != wantCSS {
		t.Fatalf("theme scoping golden mismatch:\ngot:\n%s\nwant:\n%s", p.CSS, wantCSS)
	}
}

func TestRejectLayersPropertiesThemes(t *testing.T) {
	cases := []string{
		"layer base, base\nrule \".x\"\n  color = \"red\"\nend\n",
		"layer base, initial\nrule \".x\"\n  color = \"red\"\nend\n",
		"layer base,\nrule \".x\"\n  color = \"red\"\nend\n",
		"layer \"initial\"\n  rule \".x\"\n    color = \"red\"\n  end\nend\n",
		"layer \"empty\"\nend\n",
		"layer \"a\"\n  layer \"b\"\n    rule \".x\"\n      color = \"red\"\n    end\n  end\nend\n",
		"layer \"a\"\n  layer b, c\n  rule \".x\"\n    color = \"red\"\n  end\nend\n",
		"layer \"a\"\n  media \"(max-width: 720px)\"\n    container \"(width < 400px)\"\n      rule \".x\"\n        color = \"red\"\n      end\n    end\n  end\nend\n",
		"property \"accent\" \"<color>\"\n  inherits = \"false\"\n  initial_value = \"#fff\"\nend\n",
		"property \"--accent\" \"<evil>\"\n  inherits = \"false\"\n  initial_value = \"#fff\"\nend\n",
		"property \"--accent\" \"<color>\"\n  initial_value = \"#fff\"\nend\n",
		"property \"--accent\" \"<color>\"\n  inherits = \"false\"\nend\n",
		"property \"--accent\" \"<color>\"\n  inherits = \"maybe\"\n  initial_value = \"#fff\"\nend\n",
		"property \"--accent\" \"<color>\"\n  inherits = \"false\"\n  unknown = \"1\"\n  initial_value = \"#fff\"\nend\n",
		"property \"--accent\" \"<color>\"\n  inherits = \"false\"\n  initial_value = \"var(--other)\"\nend\n",
		"layer \"a\"\n  property \"--accent\" \"<color>\"\n    inherits = \"false\"\n    initial_value = \"#fff\"\n  end\nend\n",
		"theme neon\n  rule \":root\"\n    color = \"red\"\n  end\nend\n",
		"theme dark\nend\n",
		"media \"(max-width: 720px)\"\n  theme dark\n    rule \":root\"\n      color = \"red\"\n    end\n  end\nend\n",
	}
	for _, body := range cases {
		src := "fari 4\nexport stylesheet bad\n" + body + "end\n"
		if _, err := Compile([]byte(src)); err == nil {
			t.Errorf("accepted invalid stylesheet:\n%s", body)
		}
	}
}

func TestVendorBoxClampProperties(t *testing.T) {
	src := `fari 4
export stylesheet clamp_cards
rule ".prompt-text"
  display = "-webkit-box"
  webkit_line_clamp = "3"
  webkit_box_orient = "vertical"
end
rule ".prompt-text.expanded"
  display = "block"
  webkit_line_clamp = "unset" important
end
end
`
	p, err := Compile([]byte(src))
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	css := string(p.CSS)
	for _, want := range []string{
		"display: -webkit-box;",
		"-webkit-line-clamp: 3;",
		"-webkit-box-orient: vertical;",
		"-webkit-line-clamp: unset !important;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %q in:\n%s", want, css)
		}
	}

	reject := []string{
		"webkit_line_clamp = \"2\"\nwebkit_line_clamp = \"3\"",
		"webkit_box_orient = \"vertical\"\nwebkit_box_orient = \"horizontal\"",
		"-webkit-line-clamp = \"2\"",
		"-webkit-box-orient = \"vertical\"",
		"webkit_unknown = \"1\"",
	}
	for _, decl := range reject {
		bad := "fari 4\nexport stylesheet bad\nrule \".x\"\n" + decl + "\nend\nend\n"
		if _, err := Compile([]byte(bad)); err == nil {
			t.Errorf("accepted invalid declaration:\n%s", decl)
		}
	}
}

func TestUnicodeScalarEscapes(t *testing.T) {
	src := `fari 4
export stylesheet lock_badge
rule ".lock::before"
  content = "\"\U0001f512 \""
end
rule ".mixed::before"
  content = "\"\U0001F512 \u00b7 \U0001D400\U00000020\""
end
end
`
	p, err := Compile([]byte(src))
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	css := string(p.CSS)
	for _, want := range []string{
		"content: \"🔒 \";",
		"content: \"🔒 · 𝐀 \";",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %q in:\n%s", want, css)
		}
	}

	validLiterals := []struct {
		raw  string
		want string
	}{
		{raw: `"\U00000020"`, want: " "},
		{raw: `"\U0000007e"`, want: "~"},
		{raw: `"\U0000d7ff"`, want: "\ud7ff"},
		{raw: `"\U0000e000"`, want: "\ue000"},
		{raw: `"\U0001f512"`, want: "\U0001f512"},
		{raw: `"\U0010ffff"`, want: "\U0010ffff"},
	}
	for _, tc := range validLiterals {
		got, ok := literal(spec.Token{Kind: spec.TokString, Raw: tc.raw})
		if !ok || got != tc.want {
			t.Errorf("literal(%s) = (%q, %v), want (%q, true)", tc.raw, got, ok, tc.want)
		}
	}

	invalidEscapes := []string{
		`"\U0001f51"`,
		`"\U0001f51 "`,
		`"\U0001f51z"`,
		`"\U+001f512"`,
		`"\U-001f512"`,
		`"\U0001_512"`,
		`"\U00000000"`,
		`"\U0000001f"`,
		`"\U0000007f"`,
		`"\U0000d800"`,
		`"\U0000dbff"`,
		`"\U0000dc00"`,
		`"\U0000dfff"`,
		`"\U00110000"`,
		`"\Uffffffff"`,
		`"\\U0001f512"`,
	}
	for _, raw := range invalidEscapes {
		if got, ok := literal(spec.Token{Kind: spec.TokString, Raw: raw}); ok {
			t.Errorf("literal(%s) succeeded with %q, want failure", raw, got)
		}
		bad := "fari 4\nexport stylesheet bad\nrule \".x\"\n  content = " + raw + "\nend\nend\n"
		if _, err := Compile([]byte(bad)); err == nil {
			t.Errorf("Compile accepted invalid escape %s", raw)
		}
		quoted := `"\"` + raw[1:len(raw)-1] + `\""`
		badQuoted := "fari 4\nexport stylesheet bad\nrule \".x\"\n  content = " + quoted + "\nend\nend\n"
		if _, err := Compile([]byte(badQuoted)); err == nil {
			t.Errorf("Compile accepted invalid quoted escape %s", quoted)
		}
	}
	if _, err := Compile([]byte("fari 4\nexport stylesheet bad\nrule \".x\"\n  content = \"\\\"\\U00000080\\\"\"\nend\nend\n")); err == nil {
		t.Errorf("Compile accepted non-printable C1 control U+0080")
	}
}
