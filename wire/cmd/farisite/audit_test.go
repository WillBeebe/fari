package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/cmd/farisite/auditpolicy"
)

func TestFarisiteAuditRealSite(t *testing.T) {
	siteDir := realSiteDir(t)
	repoDir := filepath.Dir(siteDir)
	distDir := filepath.Join(t.TempDir(), "dist")

	if err := run([]string{"build", "-site", siteDir, "-out", distDir}, &bytes.Buffer{}); err != nil {
		t.Fatalf("farisite build failed: %v", err)
	}

	builtHome, err := os.ReadFile(filepath.Join(distDir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, href := range []string{`href="./engineering.html"`, `href="https://nectere.fyi/#loop"`, `href="https://eventum.fyi/"`} {
		if !strings.Contains(string(builtHome), href) {
			t.Errorf("built dist/index.html missing %s", href)
		}
	}

	var out bytes.Buffer
	if err := run([]string{"audit", "-repo", repoDir, distDir}, &out); err != nil {
		t.Fatalf("farisite audit failed: %v", err)
	}
	if !strings.Contains(out.String(), "Checked public pages, links and README plates.") {
		t.Fatalf("unexpected audit output: %q", out.String())
	}
}

func TestHasPrivateCopy(t *testing.T) {
	if hasPrivateCopy(`ok /tmp/nx-<uid>/log and <script id="guides-data" type="application/json">{"alias":"Luna"}</script>`) {
		t.Fatal("allowed /tmp/nx-<uid>/ and guides-data Luna should pass")
	}
	for _, bad := range []string{
		"see ~/repos/secret",
		"path /tmp/leak.txt",
		"Elora draft",
		"editorial Luna note",
		"https://github.com/WillBeebe/comlink-client/blob/main/x",
	} {
		if !hasPrivateCopy(bad) {
			t.Errorf("expected hasPrivateCopy(%q) = true", bad)
		}
	}
}

func TestCheckPageContracts(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	goodPage := filepath.Join(root, "engineering.html")
	err := os.WriteFile(goodPage, []byte(`<!doctype html><html><body>
		<svg><defs><linearGradient id="g1"></linearGradient></defs><rect fill="url(#g1)"/></svg>
		<a id="sec" href="#sec">ok</a>
		<a href="./ok.txt">asset</a>
		<script src="/_vercel/insights/script.js"></script>
		<textarea>ignored &bogus; <div id="sec"></div></textarea>
		<p>&mdash; &nbsp;</p>
	</body></html>`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	issues, err := checkPage(root, goodPage)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Fatalf("expected no issues on good page, got %v", issues)
	}

	badPage := filepath.Join(root, "engineering.html")
	err = os.WriteFile(badPage, []byte(`<!doctype html><html><body>
		<div id="dup"></div><div id="dup"></div>
		<svg><rect fill="url(#missingPaint)"/></svg>
		<a href="#missingAnchor">broken</a>
		<a href="./missing.js">broken</a>
		<p>&notanentity;</p>
		<p>/Users/alice/secret</p>
	</body></html>`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	issues, err = checkPage(root, badPage)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(issues, "\n")
	for _, want := range []string{
		"private, stale or prototype reference",
		"unknown HTML entity &notanentity;",
		"duplicate id: dup",
		"unknown SVG paint or marker id: missingPaint",
		"missing target: #missingAnchor",
		"unpublished local link: ./missing.js",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected issue %q in:\n%s", want, joined)
		}
	}
}

func TestCheckBannerSVG(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "stack-light.svg")
	if err := os.WriteFile(good, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 840 176"><rect id="r1" width="10" height="10"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	issues, err := checkBanner(good)
	if err != nil || len(issues) != 0 {
		t.Fatalf("expected clean banner, got issues=%v err=%v", issues, err)
	}

	bad := filepath.Join(dir, "bad.svg")
	if err := os.WriteFile(bad, []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><g id="x"/><g id="x" onclick="alert(1)"/><script/><a href="https://evil.test"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	issues, err = checkBanner(bad)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(issues, "\n")
	for _, want := range []string{
		"expected an 840 × 176 SVG",
		"duplicate SVG id",
		"active SVG content",
		"active or external SVG attribute",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing banner issue %q in:\n%s", want, joined)
		}
	}
}

func TestAuditPolicyAndSiteReleaseRejects(t *testing.T) {
	v, err := auditpolicy.EvaluatePageHygiene(true, true, true, true, true)
	if err != nil || v.Tag() != auditpolicy.AuditVerdictTagAuditPass {
		t.Fatalf("expected AuditPass, got %v err=%v", v, err)
	}
	vFail, err := auditpolicy.EvaluateBannerSvg(true, true, false, true)
	if err != nil || vFail.Tag() != auditpolicy.AuditVerdictTagAuditFail {
		t.Fatalf("expected AuditFail, got %v err=%v", vFail, err)
	}

	distDir := t.TempDir()
	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# No plates\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errs, err := auditPublicSite(distDir, repoDir)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(errs, "\n")
	for _, want := range []string{
		"missing published asset: index.html",
		"README: missing light plate",
		"README: missing dark plate",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected audit error %q in:\n%s", want, joined)
		}
	}
}

func TestMemoriaCSSGeneratedHeadersAndFarisiteCSSCheck(t *testing.T) {
	siteDir := realSiteDir(t)
	for _, name := range []string{"tokens", "shell", "blueprint", "identity", "style"} {
		cssPath := filepath.Join(siteDir, "memoria", name+".css")
		raw, err := os.ReadFile(cssPath)
		if err != nil {
			t.Fatal(err)
		}
		wantHdr := "/* Code generated by faricss. Sources: " + name + ".fari. DO NOT EDIT. */\n"
		if !strings.HasPrefix(string(raw), wantHdr) {
			t.Errorf("memoria/%s.css missing header %q", name, strings.TrimSpace(wantHdr))
		}
		fariPath := filepath.Join(siteDir, "memoria", name+".fari")
		if _, err := os.Stat(fariPath); err != nil {
			t.Errorf("missing memoria/%s.fari: %v", name, err)
		}
	}

	// Confirm faricss-generated header regex used by faric assess matches every memoria/*.css.
	faricssRe := regexp.MustCompile(`^/\*\s*Code generated by faricss\.`)
	for _, name := range []string{"tokens", "shell", "blueprint", "identity", "style"} {
		raw, _ := os.ReadFile(filepath.Join(siteDir, "memoria", name+".css"))
		if !faricssRe.Match(raw) {
			t.Errorf("memoria/%s.css does not match faric assess faricss pattern", name)
		}
	}

	var out bytes.Buffer
	if err := run([]string{"css", "-check", "-site", siteDir}, &out); err != nil {
		t.Fatalf("farisite css -check failed: %v", err)
	}
	if !strings.Contains(out.String(), "Verified 12 Fari CSS stylesheets.") {
		t.Fatalf("unexpected css -check output: %q", out.String())
	}
}
