package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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
	for _, args := range [][]string{
		{"-check", "-site", siteDir},
		{"check", "-site", siteDir},
	} {
		var out bytes.Buffer
		if err := run(args, &out); err != nil {
			t.Fatalf("farisite %v failed: %v", args, err)
		}
		if !strings.Contains(out.String(), fmt.Sprintf("OK (%d assets verified)", len(assets))) {
			t.Fatalf("unexpected check output for %v: %q", args, out.String())
		}
	}
}

func TestFarisiteBuildAndSubcommandParity(t *testing.T) {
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

	subDist := filepath.Join(t.TempDir(), "sub-dist")
	out.Reset()
	if err := run([]string{"build", "-site", siteDir, "-out", subDist}, &out); err != nil {
		t.Fatalf("farisite build subcommand failed: %v", err)
	}
	subFiles := collectFiles(t, subDist)
	if len(subFiles) != len(gotFiles) {
		t.Fatalf("subcommand dist has %d files, want %d", len(subFiles), len(gotFiles))
	}
	for name, want := range gotFiles {
		if !bytes.Equal(subFiles[name], want) {
			t.Fatalf("subcommand dist mismatch on %s", name)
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
			{"unknown-subcmd"},
			{"build", "extra-arg"},
			{"check", "-out", "/tmp/x"},
			{"audit", "a", "b"},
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

	out.Reset()
	if err := run([]string{"wasm-refresh", "-site", siteDir, "-wire", wireDir}, &out); err != nil {
		t.Fatalf("farisite wasm-refresh failed: %v", err)
	}
	if !strings.Contains(out.String(), "Refreshed player/fari.wasm.gz") {
		t.Fatalf("unexpected wasm-refresh output: %q", out.String())
	}
}

type railItem struct {
	label string
	href  string
}

func extractRail(t *testing.T, src string) []railItem {
	t.Helper()
	nav := ecoNavRE.FindStringSubmatch(src)
	if len(nav) < 2 {
		t.Fatal("missing Catena ecosystem rail")
	}
	linkRE := regexp.MustCompile(`<a\b[^>]*\bhref="([^"]+)"[^>]*>([^<]+)</a>`)
	matches := linkRE.FindAllStringSubmatch(nav[1], -1)
	items := make([]railItem, 0, len(matches))
	for _, m := range matches {
		items = append(items, railItem{label: m[2], href: m[1]})
	}
	return items
}

func TestAssetInventoryIncludesEngineeringAndSharedAssets(t *testing.T) {
	siteDir := realSiteDir(t)
	if len(assets) != 86 {
		t.Fatalf("len(assets) = %d, want 86", len(assets))
	}
	expectedText := []string{
		"engineering.html", "fonts.css", "verify.js", "tokens.css", "shell.css", "blueprint.css",
		"ecosystem.js", "identity.css", "identity.js", "device-dark.svg", "device-light.svg",
		"memoria/engineering.html", "memoria/fonts.css", "memoria/tokens.css", "memoria/shell.css",
		"memoria/blueprint.css", "memoria/style.css", "memoria/ecosystem.js", "memoria/site.js",
		"memoria/identity.css", "memoria/identity.js", "memoria/device-dark.svg", "memoria/device-light.svg",
		"memoria/favicon.svg", "memoria/fonts/newsreader-OFL.txt", "memoria/fonts/instrument-sans-OFL.txt",
		"memoria/fonts/ibm-plex-mono-OFL.txt",
	}
	for _, name := range expectedText {
		if !slices.Contains(assets, name) {
			t.Errorf("missing %s from assets", name)
		}
		if !slices.Contains(textAssets, name) {
			t.Errorf("missing %s from textAssets", name)
		}
		info, err := os.Stat(filepath.Join(siteDir, filepath.FromSlash(name)))
		if err != nil || info.IsDir() {
			t.Errorf("missing file %s: %v", name, err)
		}
	}

	expectedBin := append([]string{
		"memoria/favicon.png", "memoria/favicon.ico",
		"memoria/fonts/newsreader-italic.woff2", "memoria/fonts/instrument-sans.woff2",
		"memoria/fonts/ibm-plex-mono-400.woff2", "memoria/fonts/ibm-plex-mono-500.woff2",
		"memoria/fonts/ibm-plex-mono-600.woff2",
	}, fontAssets...)
	for _, bin := range expectedBin {
		if !slices.Contains(assets, bin) {
			t.Errorf("missing %s from assets", bin)
		}
		if slices.Contains(textAssets, bin) {
			t.Errorf("binary %s must not be in textAssets", bin)
		}
		info, err := os.Stat(filepath.Join(siteDir, filepath.FromSlash(bin)))
		if err != nil || info.IsDir() {
			t.Errorf("missing binary file %s: %v", bin, err)
		}
	}
}

func TestHomepagePreservesViewsAndCatenaRail(t *testing.T) {
	siteDir := realSiteDir(t)
	raw, err := os.ReadFile(filepath.Join(siteDir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, tok := range []string{
		`id="dialogue"`, `id="inspector"`, `id="faric"`, `id="guide"`,
		`id="agent-instructions"`, `id="fari-5"`, `id="loop"`,
		`href="/player/"`, `href="/listen/"`, `href="/memoria/"`,
		`href="./engineering.html"`, `href="/agents.md"`,
	} {
		if !strings.Contains(src, tok) {
			t.Errorf("index.html missing %s", tok)
		}
	}
	wantRail := []railItem{
		{"Fari", "./index.html"},
		{"Catena", "https://catena.fyi/"},
		{"Nectere", "https://nectere.fyi/"},
		{"Cogitamus", "https://cogitamus.fyi/"},
		{"Comlink", "https://comlink.fyi/"},
		{"Nexum", "https://nexum.fyi/"},
		{"Memoria", "https://fari.fyi/memoria/"},
		{"Eventum", "https://eventum.fyi/"},
		{"Overview", "./index.html"},
		{"Engineering", "./engineering.html"},
		{"README", "https://github.com/WillBeebe/fari#readme"},
	}
	if got := extractRail(t, src); !slices.Equal(got, wantRail) {
		t.Fatalf("index.html rail = %v, want %v", got, wantRail)
	}
}

func TestEngineeringPageContractsAndSoundFrequencies(t *testing.T) {
	siteDir := realSiteDir(t)
	raw, err := os.ReadFile(filepath.Join(siteDir, "engineering.html"))
	if err != nil {
		t.Fatal(err)
	}
	eng := string(raw)
	if !strings.Contains(eng, `<body data-root="." data-project="fari" data-page="engineering">`) {
		t.Error("engineering.html missing body data contract")
	}
	for _, asset := range []string{`href="./tokens.css"`, `href="./shell.css"`, `href="./blueprint.css"`, `src="./ecosystem.js"`} {
		if !strings.Contains(eng, asset) {
			t.Errorf("engineering.html missing %s", asset)
		}
	}
	wantRailSlice := []railItem{
		{"Catena", "https://catena.fyi/engineering.html"},
		{"Nectere", "https://nectere.fyi/engineering.html"},
		{"Cogitamus", "https://cogitamus.fyi/engineering.html"},
		{"Comlink", "https://comlink.fyi/engineering.html"},
		{"Nexum", "https://nexum.fyi/engineering.html"},
		{"Memoria", "https://fari.fyi/memoria/engineering.html"},
		{"Eventum", "https://eventum.fyi/engineering.html"},
	}
	if got := extractRail(t, eng); len(got) < 8 || !slices.Equal(got[1:8], wantRailSlice) {
		t.Fatalf("engineering.html rail[1:8] = %v, want %v", got, wantRailSlice)
	}
	for _, section := range []string{`id="loop"`, `id="fari-5"`, `id="notes"`} {
		if !strings.Contains(eng, section) {
			t.Errorf("engineering.html missing %s", section)
		}
	}
	for _, plate := range []string{"cat-far-001", "cat-far-002", "cat-far-003", "cat-far-004"} {
		if !strings.Contains(eng, `data-bp-id="`+plate+`"`) {
			t.Errorf("engineering.html missing plate %s", plate)
		}
	}
	for _, forbidden := range []string{"../shared/", "../catena/", "fari-perf", "~/repos/", "fairi.fyi", `id="agent-brief"`} {
		if strings.Contains(eng, forbidden) {
			t.Errorf("engineering.html must not contain %q", forbidden)
		}
	}

	soundPath := filepath.Join(filepath.Dir(siteDir), "wire", "notation", "sound.go")
	soundRaw, err := os.ReadFile(soundPath)
	if err != nil {
		t.Fatal(err)
	}
	goBlock := regexp.MustCompile(`(?s)var milliHz = \[\.\.\.\]uint32\{(.*?)\}`).FindStringSubmatch(string(soundRaw))
	if len(goBlock) < 2 {
		t.Fatal("missing milliHz table in wire/notation/sound.go")
	}
	numRE := regexp.MustCompile(`\b\d+\b`)
	parseNums := func(s string) []int {
		strs := numRE.FindAllString(s, -1)
		out := make([]int, len(strs))
		for i, v := range strs {
			n, err := strconv.Atoi(v)
			if err != nil {
				t.Fatal(err)
			}
			out[i] = n
		}
		return out
	}
	goFreqs := parseNums(goBlock[1])
	if len(goFreqs) != 64 {
		t.Fatalf("len(goFreqs) = %d, want 64", len(goFreqs))
	}
	jsBlock := regexp.MustCompile(`(?s)const MILLI_HZ = \[(.*?)\];`).FindStringSubmatch(eng)
	if len(jsBlock) < 2 {
		t.Fatal("missing MILLI_HZ in engineering.html")
	}
	jsFreqs := parseNums(jsBlock[1])
	if !slices.Equal(jsFreqs, goFreqs) {
		t.Fatalf("engineering.html MILLI_HZ differs from wire/notation/sound.go")
	}
}

func TestMemoriaPreservesReplayAndAddsCatenaRail(t *testing.T) {
	siteDir := realSiteDir(t)
	memRaw, err := os.ReadFile(filepath.Join(siteDir, "memoria", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	mem := string(memRaw)
	if !strings.Contains(mem, `<base href="/memoria/">`) {
		t.Error("memoria/index.html missing base href")
	}
	wantRail := []railItem{
		{"Memoria", "/memoria/"},
		{"Catena", "https://catena.fyi/"},
		{"Nectere", "https://nectere.fyi/"},
		{"Cogitamus", "https://cogitamus.fyi/"},
		{"Fari", "https://fari.fyi/"},
		{"Comlink", "https://comlink.fyi/"},
		{"Nexum", "https://nexum.fyi/"},
		{"Eventum", "https://eventum.fyi/"},
		{"Overview", "/memoria/"},
		{"Engineering", "/memoria/engineering.html"},
		{"README", "https://github.com/WillBeebe/memoria#readme"},
	}
	if got := extractRail(t, mem); !slices.Equal(got, wantRail) {
		t.Fatalf("memoria/index.html rail = %v, want %v", got, wantRail)
	}
	for _, tok := range []string{
		`data-project="memoria" data-page="index"`, `data-cid-mount="memoria"`, `id="loop"`,
		"https://eventum.fyi/", "./engineering.html", "./fonts.css", "./style.css", "./site.js", "./ecosystem.js",
		"./replay.html", "./pulse.html", "./speculate.html", "./neighborhood.html", "./partners.html", "./balance.html", "./invite.html",
		`id="p0"`, `id="p1"`, `id="p2"`, `id="p3"`, `id="p4"`, `id="p5"`,
	} {
		if !strings.Contains(mem, tok) {
			t.Errorf("memoria/index.html missing %s", tok)
		}
	}
	if regexp.MustCompile(`@[a-z]+@`).MatchString(mem) {
		t.Error("memoria/index.html contains unreplaced placeholder")
	}
	if strings.Contains(mem, "memoria.fyi") {
		t.Error("memoria/index.html contains memoria.fyi")
	}

	memEngRaw, err := os.ReadFile(filepath.Join(siteDir, "memoria", "engineering.html"))
	if err != nil {
		t.Fatal(err)
	}
	memEng := string(memEngRaw)
	if strings.Contains(memEng, "<base") {
		t.Error("memoria/engineering.html must not contain <base")
	}
	for _, tok := range []string{
		`data-project="memoria" data-page="engineering"`, `id="loop"`,
		"CAT-MEM-001", "CAT-MEM-002", "CAT-MEM-003", "CAT-MEM-004",
		`data-bp-id="cat-mem-001"`, `data-bp-id="cat-mem-002"`, `data-bp-id="cat-mem-003"`, `data-bp-id="cat-mem-004"`,
	} {
		if !strings.Contains(memEng, tok) {
			t.Errorf("memoria/engineering.html missing %s", tok)
		}
	}
	if strings.Contains(memEng, "memoria.fyi") {
		t.Error("memoria/engineering.html contains memoria.fyi")
	}
}
