package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/score"
)

func TestWebCLIAndExamples(t *testing.T) {
	dir := t.TempDir()
	theme := "fari 4\nexport stylesheet t\nrule \"body\"\n  margin = \"0\"\nend\nend\n"
	app := "fari 4\nexport web demo\n  title \"Demo\"\n  style \"theme.fari\"\n  page /\n    h1 \"Hi\"\n  end\nend\n"
	if err := os.WriteFile(filepath.Join(dir, "theme.fari"), []byte(theme), 0600); err != nil {
		t.Fatal(err)
	}
	appPath := filepath.Join(dir, "app.fari")
	if err := os.WriteFile(appPath, []byte(app), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"check", appPath}); err != nil {
		t.Fatalf("faric check web: %v", err)
	}
	jsonOut, err := captureCommandStdout(t, []string{"explain", "-json", appPath})
	if err != nil {
		t.Fatalf("faric explain web: %v", err)
	}
	var rep spec.ExplainReport
	if err := json.Unmarshal([]byte(jsonOut), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Dimensions["web_entry"] != "demo" || rep.InferredEffects["demo"] != "serve<http>" || rep.Dimensions["styles"] != "theme.fari" {
		t.Fatalf("unexpected explain report: %+v", rep)
	}
	outGo := filepath.Join(dir, "server.go")
	if err := command([]string{"web", "-o", outGo, appPath}); err != nil {
		t.Fatalf("faric web -o: %v", err)
	}
	raw, err := os.ReadFile(outGo)
	if err != nil || !strings.Contains(string(raw), "margin: 0;") || !strings.Contains(string(raw), "script-src 'none'") {
		t.Fatalf("unexpected generated server.go: %v", err)
	}
	for _, args := range [][]string{{"css"}, {"go"}, {"rust"}, {"game"}, {"build", "-target", "rust"}, {"build", "-target", "both"}} {
		args = append(args, appPath)
		if err := command(args); err == nil {
			t.Errorf("expected error for %v", args)
		}
	}
	if err := command([]string{"web", filepath.Join(dir, "theme.fari")}); err == nil {
		t.Error("faric web should reject stylesheet input")
	}

	// Verify checked-in examples parse and check cleanly.
	for _, ex := range []string{"../../../web/hello.fari", "../../../web/todo/app.fari"} {
		if err := command([]string{"check", ex}); err != nil {
			t.Errorf("example %s failed check: %v", ex, err)
		}
	}
}

func TestWebCLIModeFlagsAndBundles(t *testing.T) {
	dir := t.TempDir()
	theme := "fari 4\nexport stylesheet t\nrule \"body\"\n  margin = \"0\"\nend\nend\n"
	app := "fari 4\nexport web demo\n  title \"Demo\"\n  style \"theme.fari\"\n  state n = 0\n  action /inc\n    inc n\n    redirect /\n  end\n  page /\n    h1 \"Hi {n}\"\n    form /inc\n      button \"+\"\n    end\n  end\nend\n"
	if err := os.WriteFile(filepath.Join(dir, "theme.fari"), []byte(theme), 0600); err != nil {
		t.Fatal(err)
	}
	appPath := filepath.Join(dir, "app.fari")
	if err := os.WriteFile(appPath, []byte(app), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. Flag validation errors.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{}, "usage: faric web"},
		{[]string{"-mode", "bogus", appPath}, "unsupported -mode"},
		{[]string{"-runtime", "bogus", appPath}, "unsupported -runtime"},
		{[]string{"-o", filepath.Join(dir, "bad.txt"), appPath}, "expected a .go output file"},
	} {
		var out, errBuf bytes.Buffer
		err := runWebCommand(tc.args, &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("runWebCommand(%v) = %v, want %q", tc.args, err, tc.want)
		}
	}

	// 2. -mode hydrate -sourcemap -outdir
	hyDir := filepath.Join(dir, "hy_out")
	if err := runWebCommand([]string{"-mode", "hydrate", "-sourcemap", "-outdir", hyDir, appPath}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("hydrate outdir failed: %v", err)
	}
	entries, err := os.ReadDir(hyDir)
	if err != nil {
		t.Fatal(err)
	}
	var seenGo, seenJS, seenMap, seenCSS, seenMan bool
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == "server.go":
			seenGo = true
		case name == "manifest.json":
			seenMan = true
		case strings.HasPrefix(name, "app.") && strings.HasSuffix(name, ".mjs"):
			seenJS = true
		case strings.HasPrefix(name, "app.") && strings.HasSuffix(name, ".mjs.map"):
			seenMap = true
		case strings.HasPrefix(name, "style.") && strings.HasSuffix(name, ".css"):
			seenCSS = true
		}
	}
	if !seenGo || !seenJS || !seenMap || !seenCSS || !seenMan {
		t.Fatalf("incomplete hydrate bundle: go=%v js=%v map=%v css=%v man=%v", seenGo, seenJS, seenMap, seenCSS, seenMan)
	}

	// 3. -mode spa -single-file -o app.html
	spaHTML := filepath.Join(dir, "app.html")
	if err := runWebCommand([]string{"-mode", "spa", "-single-file", "-o", spaHTML, appPath}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("spa single-file failed: %v", err)
	}
	rawSPA, err := os.ReadFile(spaHTML)
	if err != nil || !strings.Contains(string(rawSPA), `http-equiv="Content-Security-Policy"`) || !strings.Contains(string(rawSPA), "sha256-") {
		t.Fatalf("unexpected spa html: err=%v", err)
	}

	// 4. -mode embed -package demowidget -outdir
	embDir := filepath.Join(dir, "emb_out")
	if err := runWebCommand([]string{"-mode", "embed", "-package", "demowidget", "-outdir", embDir, appPath}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("embed outdir failed: %v", err)
	}
	embGo, err := os.ReadFile(filepath.Join(embDir, "demowidget.go"))
	if err != nil || !strings.Contains(string(embGo), "package demowidget") {
		t.Fatalf("unexpected embed go: err=%v", err)
	}

	// 5. -runtime hybrid to stdout
	var hyOut bytes.Buffer
	if err := runWebCommand([]string{"-mode", "hydrate", "-runtime", "hybrid", appPath}, &hyOut, &bytes.Buffer{}); err != nil {
		t.Fatalf("hydrate hybrid stdout failed: %v", err)
	}
	if !strings.Contains(hyOut.String(), `const FariRuntime = "hybrid"`) {
		t.Fatal("missing hybrid runtime marker")
	}

	// 6. .wav input works through runWebCommand
	wavPath := filepath.Join(dir, "demo.wav")
	wf, err := os.Create(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := score.NewPerformance(app).Render(wf, nil); err != nil {
		wf.Close()
		t.Fatal(err)
	}
	wf.Close()
	var wavOut bytes.Buffer
	if err := runWebCommand([]string{"-mode", "ssr", wavPath}, &wavOut, &bytes.Buffer{}); err != nil {
		t.Fatalf("runWebCommand on .wav failed: %v", err)
	}
	if !strings.Contains(wavOut.String(), `const FariEntry = "demo"`) {
		t.Fatal("unexpected .wav web output")
	}
}

