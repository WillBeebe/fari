package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func realSiteDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "site"))
	if err != nil {
		t.Fatal(err)
	}
	if !isSiteRoot(dir) {
		t.Fatalf("expected site root at %s", dir)
	}
	return dir
}

// cloneSiteDir copies all checked-in site assets into a temporary directory
// (hardlinking or copying large media files so tests never touch site/).
func cloneSiteDir(t *testing.T, srcRoot string) string {
	t.Helper()
	dstRoot := t.TempDir()
	for _, sub := range []string{"fonts", "player", "listen", "memoria", "memoria/fonts"} {
		if err := os.MkdirAll(filepath.Join(dstRoot, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range assets {
		rel := filepath.FromSlash(name)
		src := filepath.Join(srcRoot, rel)
		dst := filepath.Join(dstRoot, rel)
		if strings.HasSuffix(name, ".mp4") || strings.HasSuffix(name, ".m4a") || strings.HasSuffix(name, ".jpg") {
			if err := os.Link(src, dst); err == nil {
				continue
			}
		}
		if err := copyFile(src, dst); err != nil {
			t.Fatalf("copy %s: %v", name, err)
		}
	}
	return dstRoot
}

func gunzipFile(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	data, err := io.ReadAll(gr)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func collectFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestFarisiteCheckRealSite(t *testing.T) {
	siteDir := realSiteDir(t)
	var out bytes.Buffer
	if err := run([]string{"-check", "-site", siteDir}, &out); err != nil {
		t.Fatalf("farisite -check failed: %v", err)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("OK (%d assets verified)", len(assets))) {
		t.Fatalf("unexpected check output: %q", out.String())
	}
}

func TestFarisiteBuildAndPythonParity(t *testing.T) {
	siteDir := realSiteDir(t)
	goDist := filepath.Join(t.TempDir(), "dist")

	var out bytes.Buffer
	if err := run([]string{"-site", siteDir, "-out", goDist}, &out); err != nil {
		t.Fatalf("farisite build failed: %v", err)
	}
	if !strings.Contains(out.String(), fmt.Sprintf("(%d assets)", len(assets))) {
		t.Fatalf("unexpected build output: %q", out.String())
	}

	gotFiles := collectFiles(t, goDist)
	if len(gotFiles) != len(assets) {
		t.Fatalf("dist has %d files, want %d", len(gotFiles), len(assets))
	}
	wantWasm := gunzipFile(t, filepath.Join(siteDir, "player", "fari.wasm.gz"))
	for _, name := range assets {
		if name == "player/fari.wasm.gz" {
			got, ok := gotFiles["player/fari.wasm"]
			if !ok {
				t.Fatalf("missing decompressed player/fari.wasm")
			}
			if !bytes.Equal(got, wantWasm) {
				t.Fatalf("player/fari.wasm does not match gunzipped fari.wasm.gz")
			}
			continue
		}
		want, err := os.ReadFile(filepath.Join(siteDir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		got, ok := gotFiles[name]
		if !ok {
			t.Fatalf("missing dist asset %s", name)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("dist asset %s differs from source", name)
		}
	}

	// Verify byte-for-byte parity against site/build.py when python3 is installed.
	if _, err := exec.LookPath("python3"); err == nil {
		pySite := cloneSiteDir(t, siteDir)
		if err := copyFile(filepath.Join(siteDir, "build.py"), filepath.Join(pySite, "build.py")); err != nil {
			t.Fatal(err)
		}
		pyCheck := exec.Command("python3", "-B", "build.py", "--check")
		pyCheck.Dir = pySite
		if pyCheckOut, err := pyCheck.CombinedOutput(); err != nil {
			t.Fatalf("python3 build.py --check failed: %v\n%s", err, pyCheckOut)
		}
		pyBuild := exec.Command("python3", "-B", "build.py")
		pyBuild.Dir = pySite
		if pyBuildOut, err := pyBuild.CombinedOutput(); err != nil {
			t.Fatalf("python3 build.py failed: %v\n%s", err, pyBuildOut)
		}

		pyDistFiles := collectFiles(t, filepath.Join(pySite, "dist"))
		if len(pyDistFiles) != len(gotFiles) {
			t.Fatalf("parity mismatch: farisite emitted %d files, build.py emitted %d files", len(gotFiles), len(pyDistFiles))
		}
		for name, pyData := range pyDistFiles {
			goData, ok := gotFiles[name]
			if !ok {
				t.Fatalf("build.py emitted %s which farisite omitted", name)
			}
			if !bytes.Equal(goData, pyData) {
				t.Fatalf("byte-for-byte parity mismatch on %s", name)
			}
		}
	}
}

func TestFarisiteBriefSyncAndHTMLParity(t *testing.T) {
	siteDir := cloneSiteDir(t, realSiteDir(t))
	// Check sync when agents.md contains &, <, >, ", '.
	newBrief := "# Brief & \"Quotes\" 'Apostrophe' <tag>\n"
	if err := os.WriteFile(filepath.Join(siteDir, "agents.md"), []byte(newBrief), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run([]string{"-check", "-site", siteDir}, &out); err == nil || !strings.Contains(err.Error(), "differs from agents.md") {
		t.Fatalf("expected brief mismatch error, got %v", err)
	}

	out.Reset()
	if err := run([]string{"-sync", "-check", "-site", siteDir}, &out); err != nil {
		t.Fatalf("farisite -sync -check failed: %v", err)
	}
	if !strings.Contains(out.String(), "Synced #agent-instructions") || !strings.Contains(out.String(), fmt.Sprintf("OK (%d assets verified)", len(assets))) {
		t.Fatalf("unexpected sync output: %q", out.String())
	}

	htmlBytes, err := os.ReadFile(filepath.Join(siteDir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	wantEmbedded := "# Brief &amp; \"Quotes\" 'Apostrophe' &lt;tag&gt;\n"
	if !strings.Contains(string(htmlBytes), wantEmbedded) {
		t.Fatalf("index.html did not preserve quote=False HTML escaping, got snippet missing %q", wantEmbedded)
	}

	out.Reset()
	if err := run([]string{"-check", "-site", siteDir}, &out); err != nil {
		t.Fatalf("follow-up -check after -sync failed: %v", err)
	}
}

func TestFarisiteValidationRejects(t *testing.T) {
	baseSite := realSiteDir(t)

	t.Run("missing_and_empty_asset", func(t *testing.T) {
		dir := cloneSiteDir(t, baseSite)
		if err := os.Remove(filepath.Join(dir, "robots.txt")); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "robots.txt") {
			t.Fatalf("expected missing robots.txt error, got %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "robots.txt"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "robots.txt") {
			t.Fatalf("expected empty robots.txt error, got %v", err)
		}
	})

	t.Run("listen_timeline_validation", func(t *testing.T) {
		makeWorkload := func(topics int, events int, lane any, at float64) []byte {
			tList := make([]string, topics)
			for i := range tList {
				tList[i] = "t"
			}
			eList := make([]map[string]any, events)
			for i := range eList {
				eAt := float64(i)
				if i == events-1 {
					eAt = at
				}
				l := any(0)
				if i == 0 {
					l = lane
				}
				eList[i] = map[string]any{
					"at": eAt, "end": 180.0, "lane": l,
					"op": "task_dispatch", "outcome": "", "dissent": false, "run": 1,
				}
			}
			payload := map[string]any{
				"topics":   tList,
				"events":   eList,
				"captions": []map[string]any{{"at": 0.1, "lane": -1, "text": "ok"}},
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			return append([]byte("window.FARI_WORKLOAD = "), append(raw, ';')...)
		}

		cases := []struct {
			name string
			src  []byte
		}{
			{"missing_prefix", []byte("const x = {};")},
			{"bad_topics", makeWorkload(14, 169, 0, 168)},
			{"bad_events", makeWorkload(15, 168, 0, 167)},
			{"lane_float", makeWorkload(15, 169, 1.5, 168)},
			{"lane_out_of_range", makeWorkload(15, 169, 16, 168)},
			{"time_out_of_bounds", makeWorkload(15, 169, 0, 181)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := cloneSiteDir(t, baseSite)
				if err := os.WriteFile(filepath.Join(dir, "listen", "timeline.js"), tc.src, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil {
					t.Fatalf("%s: expected error, got nil", tc.name)
				}
			})
		}
	})

	t.Run("invalid_vercel_json", func(t *testing.T) {
		dir := cloneSiteDir(t, baseSite)
		if err := os.WriteFile(filepath.Join(dir, "vercel.json"), []byte("{bad"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil {
			t.Fatal("expected vercel.json parse error")
		}
	})

	t.Run("disallowed_term_boundary", func(t *testing.T) {
		dir := cloneSiteDir(t, baseSite)
		// "grandmother" does not begin with word boundary before "mother".
		if err := os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("User-agent: grandmother\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"-check", "-site", dir}, io.Discard); err != nil {
			t.Fatalf("unexpected disallowed hit for grandmother: %v", err)
		}
		// "Shadow Identity" matches \bshadow identit case-insensitively.
		if err := os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("User-agent: Shadow Identity\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "disallowed term") {
			t.Fatalf("expected disallowed term error, got %v", err)
		}
	})

	t.Run("corrupt_wasm", func(t *testing.T) {
		dir := cloneSiteDir(t, baseSite)
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		_, _ = gw.Write([]byte("notwasm"))
		_ = gw.Close()
		if err := os.WriteFile(filepath.Join(dir, "player", "fari.wasm.gz"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "-wasm") {
			t.Fatalf("expected invalid player module error, got %v", err)
		}
	})

	t.Run("engineering_and_surface_contracts", func(t *testing.T) {
		t.Run("missing_engineering_plate", func(t *testing.T) {
			dir := cloneSiteDir(t, baseSite)
			engPath := filepath.Join(dir, "engineering.html")
			raw, err := os.ReadFile(engPath)
			if err != nil {
				t.Fatal(err)
			}
			edited := strings.ReplaceAll(string(raw), `data-bp-id="cat-far-004"`, `data-bp-id="removed"`)
			if err := os.WriteFile(engPath, []byte(edited), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "cat-far-004") {
				t.Fatalf("expected missing plate error, got %v", err)
			}
		})

		t.Run("prototype_reference_rejected", func(t *testing.T) {
			dir := cloneSiteDir(t, baseSite)
			engPath := filepath.Join(dir, "engineering.html")
			raw, err := os.ReadFile(engPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(engPath, append(raw, []byte("<!-- fari-perf -->")...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "prototype") {
				t.Fatalf("expected prototype ref error, got %v", err)
			}
		})

		t.Run("duplicate_id_rejected", func(t *testing.T) {
			dir := cloneSiteDir(t, baseSite)
			engPath := filepath.Join(dir, "engineering.html")
			raw, err := os.ReadFile(engPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(engPath, append(raw, []byte(`<div id="dwg-01"></div>`)...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "duplicate id") {
				t.Fatalf("expected duplicate id error, got %v", err)
			}
		})

		t.Run("broken_ecosystem_rail_rejected", func(t *testing.T) {
			dir := cloneSiteDir(t, baseSite)
			idxPath := filepath.Join(dir, "index.html")
			raw, err := os.ReadFile(idxPath)
			if err != nil {
				t.Fatal(err)
			}
			edited := strings.Replace(string(raw), ">Nexum</a>", ">Reordered</a>", 1)
			if edited == string(raw) {
				t.Fatal("test fixture missing >Nexum</a> in ecosystem rail")
			}
			if err := os.WriteFile(idxPath, []byte(edited), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"-check", "-site", dir}, io.Discard); err == nil || !strings.Contains(err.Error(), "ecosystem rail") {
				t.Fatalf("expected ecosystem rail error, got %v", err)
			}
		})
	})

	t.Run("cli_errors", func(t *testing.T) {
		for _, args := range [][]string{
			{"-bogus"},
			{"extra-arg"},
			{"-site", t.TempDir()},
		} {
			if err := run(args, io.Discard); err == nil {
				t.Errorf("expected error for args %v", args)
			}
		}
	})
}

func TestFarisiteWasmBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("builds js/wasm binary")
	}
	siteDir := cloneSiteDir(t, realSiteDir(t))
	wireDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wireDir, "cmd", "fariplay"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wireDir, "go.mod"), []byte("module example.com/testwire\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wireDir, "cmd", "fariplay", "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run([]string{"-wasm", "-check", "-site", siteDir, "-wire", wireDir}, &out); err != nil {
		t.Fatalf("farisite -wasm -check failed: %v", err)
	}
	wasm := gunzipFile(t, filepath.Join(siteDir, "player", "fari.wasm.gz"))
	if !bytes.HasPrefix(wasm, []byte("\x00asm")) {
		t.Fatalf("rebuilt wasm missing magic header")
	}
}
