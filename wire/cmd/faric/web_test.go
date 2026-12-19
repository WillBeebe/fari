package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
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
