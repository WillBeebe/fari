package stylesheet

import (
	"strings"
	"testing"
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
