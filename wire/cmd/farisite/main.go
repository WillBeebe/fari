// Command farisite builds and verifies the dependency-free public Fari site.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var playerAssets = []string{
	"player/index.html",
	"player/player.css",
	"player/player.js",
	"player/sound.js",
	"player/examples.js",
	"player/execution.js",
	"player/worker.js",
	"player/syntax.js",
}

var listenAssets = []string{
	"listen/index.html",
	"listen/listen.css",
	"listen/listen.js",
	"listen/graph.js",
	"listen/timeline.js",
}

var memoriaAssets = []string{
	"memoria/index.html",
	"memoria/engineering.html",
	"memoria/fonts.css",
	"memoria/tokens.css",
	"memoria/shell.css",
	"memoria/blueprint.css",
	"memoria/style.css",
	"memoria/ecosystem.js",
	"memoria/site.js",
	"memoria/memoria.svg",
	"memoria/identity.css",
	"memoria/identity.js",
	"memoria/device-dark.svg",
	"memoria/device-light.svg",
	"memoria/favicon.svg",
	"memoria/favicon.png",
	"memoria/favicon.ico",
	"memoria/fonts/newsreader-italic.woff2",
	"memoria/fonts/instrument-sans.woff2",
	"memoria/fonts/ibm-plex-mono-400.woff2",
	"memoria/fonts/ibm-plex-mono-500.woff2",
	"memoria/fonts/ibm-plex-mono-600.woff2",
	"memoria/fonts/newsreader-OFL.txt",
	"memoria/fonts/instrument-sans-OFL.txt",
	"memoria/fonts/ibm-plex-mono-OFL.txt",
	"memoria/replay.html",
	"memoria/pulse.html",
	"memoria/speculate.html",
	"memoria/neighborhood.html",
	"memoria/partners.html",
	"memoria/balance.html",
	"memoria/invite.html",
}

var fontAssets = []string{
	"fonts/instrument-serif.woff2",
	"fonts/instrument-serif-italic.woff2",
	"fonts/instrument-sans.woff2",
	"fonts/ibm-plex-mono-400.woff2",
	"fonts/ibm-plex-mono-500.woff2",
	"fonts/ibm-plex-mono-600.woff2",
	"fonts/instrument-serif-OFL.txt",
	"fonts/instrument-sans-OFL.txt",
	"fonts/ibm-plex-mono-OFL.txt",
}

var assets = buildAssetsList()

var textAssets = buildTextAssetsList()

func buildAssetsList() []string {
	out := make([]string, 0, len(playerAssets)+len(listenAssets)+len(memoriaAssets)+len(fontAssets)+32)
	out = append(out, playerAssets...)
	out = append(out, listenAssets...)
	out = append(out, memoriaAssets...)
	out = append(out, fontAssets...)
	out = append(out,
		"listen/classic.m4a",
		"listen/symphony.m4a",
		"listen/voices.m4a",
		"listen/cathedral.mp4",
		"listen/one-throat.mp4",
		"listen/cathedral.jpg",
		"listen/one-throat.jpg",
		"player/wasm_exec.js",
		"player/LICENSE",
		"player/fari.wasm.gz",
		"index.html",
		"engineering.html",
		"fonts.css",
		"style.css",
		"identity.css",
		"verify.js",
		"site.js",
		"identity.js",
		"tokens.css",
		"shell.css",
		"blueprint.css",
		"ecosystem.js",
		"agents.md",
		"logo.svg",
		"device-dark.svg",
		"device-light.svg",
		"favicon.svg",
		"favicon.png",
		"favicon.ico",
		"vercel.json",
		"robots.txt",
		"sitemap.xml",
	)
	return out
}

func buildTextAssetsList() []string {
	out := make([]string, 0, len(playerAssets)+len(listenAssets)+len(memoriaAssets)+18)
	out = append(out, playerAssets...)
	out = append(out, listenAssets...)
	for _, name := range memoriaAssets {
		if !strings.HasSuffix(name, ".png") && !strings.HasSuffix(name, ".ico") && !strings.HasSuffix(name, ".woff2") {
			out = append(out, name)
		}
	}
	out = append(out,
		"index.html",
		"engineering.html",
		"fonts.css",
		"style.css",
		"identity.css",
		"verify.js",
		"site.js",
		"identity.js",
		"device-dark.svg",
		"device-light.svg",
		"tokens.css",
		"shell.css",
		"blueprint.css",
		"ecosystem.js",
		"agents.md",
		"robots.txt",
		"sitemap.xml",
		"vercel.json",
	)
	return out
}

// Guardrail against accidentally pulling private study lore into the public site.
var disallowedTerms = []string{
	"mother",
	"hestia",
	"luna",
	"somerville",
	"elora",
	"savitribai",
	"nausicaa",
	"ripley",
	"staircase",
	"google3",
	"shadow identit",
	"github.com/WillBeebe/nectere/fari",
	"github.com/WillBeebe/comlink/internal/handset",
	"github.com/WillBeebe/comlink/experiments/fari",
}

type disallowedRule struct {
	term string
	re   *regexp.Regexp
}

var disallowedRules = compileDisallowedRules()

func compileDisallowedRules() []disallowedRule {
	rules := make([]disallowedRule, len(disallowedTerms))
	for i, term := range disallowedTerms {
		rules[i] = disallowedRule{
			term: term,
			re:   regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(term)),
		}
	}
	return rules
}

var (
	briefRE     = regexp.MustCompile(`(?s)(<textarea id="agent-instructions"[^>]*>)(.*?)(</textarea>)`)
	workloadRE  = regexp.MustCompile(`(?s)^\s*window\.FARI_WORKLOAD\s*=\s*(.+?)\s*;?\s*$`)
	prototypeRE = regexp.MustCompile(`(?i)~/repos/|/tmp/|ecosystem-mocks|DESIGN_SYSTEM\.md|fairi\.fyi|fari-perf|\.\./shared/|\.\./catena/`)
	ecoNavRE    = regexp.MustCompile(`(?s)<nav[^>]*aria-label="Catena ecosystem"[^>]*>(.*?)</nav>`)
	ecoRailRE   = regexp.MustCompile(`(?s)Fari.*?Catena.*?Nectere.*?Cogitamus.*?Comlink.*?Nexum.*?Memoria.*?Eventum`)
	htmlIDRE    = regexp.MustCompile(`\bid="([^"]+)"`)
	htmlNoQuot  = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
)

type options struct {
	wasm     bool
	sync     bool
	check    bool
	siteRoot string
	wireRoot string
	outDir   string
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "farisite:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "build":
			return runBuildOrCheck(args[1:], false, stdout)
		case "check":
			return runBuildOrCheck(args[1:], true, stdout)
		case "audit":
			return runAudit(args[1:], stdout)
		case "wasm-refresh":
			return runWasmRefresh(args[1:], stdout)
		case "serve":
			return runServe(args[1:], stdout)
		case "css":
			return runCSS(args[1:], stdout)
		default:
			return fmt.Errorf("unknown subcommand %q (valid: build, check, audit, wasm-refresh, css, serve)", args[0])
		}
	}
	return runBuildOrCheck(args, false, stdout)
}

func runBuildOrCheck(args []string, forceCheck bool, stdout io.Writer) error {
	fs := flag.NewFlagSet("farisite", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opt options
	fs.BoolVar(&opt.wasm, "wasm", false, "rebuild the checked-in player and Go bridge from wire/ before building")
	fs.BoolVar(&opt.sync, "sync", false, "rewrite the inline setup brief in index.html from agents.md")
	if !forceCheck {
		fs.BoolVar(&opt.check, "check", false, "verify assets, vercel.json, brief parity, and hygiene without writing dist/")
	}
	fs.StringVar(&opt.siteRoot, "site", "", "path to site directory (default: auto-detected site/)")
	fs.StringVar(&opt.wireRoot, "wire", "", "path to wire module directory (default: sibling wire/)")
	if !forceCheck {
		fs.StringVar(&opt.outDir, "out", "", "output directory for built assets (default: <site>/dist)")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if forceCheck {
		opt.check = true
	}

	root, err := resolveSiteRoot(opt.siteRoot)
	if err != nil {
		return err
	}
	opt.siteRoot = root
	if opt.wireRoot == "" {
		opt.wireRoot = filepath.Join(filepath.Dir(root), "wire")
	}
	if opt.outDir == "" {
		opt.outDir = filepath.Join(root, "dist")
	}
	return execute(opt, stdout)
}

func runWasmRefresh(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("farisite wasm-refresh", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var siteRoot, wireRoot string
	fs.StringVar(&siteRoot, "site", "", "path to site directory (default: auto-detected site/)")
	fs.StringVar(&wireRoot, "wire", "", "path to wire module directory (default: sibling wire/)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	root, err := resolveSiteRoot(siteRoot)
	if err != nil {
		return err
	}
	if wireRoot == "" {
		wireRoot = filepath.Join(filepath.Dir(root), "wire")
	}
	if err := buildPlayer(root, wireRoot); err != nil {
		return err
	}
	if _, err := readAndVerifyWasm(root); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Refreshed player/fari.wasm.gz, player/wasm_exec.js, and player/LICENSE")
	return err
}

func resolveSiteRoot(explicit string) (string, error) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if !isSiteRoot(abs) {
			return "", fmt.Errorf("not a Fari site root: %s", abs)
		}
		return abs, nil
	}
	cwd, err := os.Getwd()
	if err == nil {
		for _, cand := range []string{
			cwd,
			filepath.Join(cwd, "site"),
			filepath.Join(cwd, "..", "site"),
			filepath.Join(cwd, "..", "..", "site"),
			filepath.Join(cwd, "..", "..", "..", "site"),
		} {
			if isSiteRoot(cand) {
				return filepath.Abs(cand)
			}
		}
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		for _, cand := range []string{
			filepath.Join(exeDir, "site"),
			filepath.Join(exeDir, "..", "site"),
		} {
			if isSiteRoot(cand) {
				return filepath.Abs(cand)
			}
		}
	}
	return "", errors.New("cannot locate Fari site directory; pass -site <dir>")
}

func isSiteRoot(dir string) bool {
	for _, probe := range []string{"index.html", "agents.md", "vercel.json"} {
		info, err := os.Stat(filepath.Join(dir, probe))
		if err != nil || info.IsDir() {
			return false
		}
	}
	return true
}

func execute(opt options, stdout io.Writer) error {
	if opt.wasm {
		if err := buildPlayer(opt.siteRoot, opt.wireRoot); err != nil {
			return err
		}
	}

	if err := checkAssetsPresent(opt.siteRoot); err != nil {
		return err
	}
	if err := checkListen(opt.siteRoot); err != nil {
		return err
	}
	if err := checkVercelJSON(opt.siteRoot); err != nil {
		return err
	}
	if err := checkBrief(opt.siteRoot, opt.sync, stdout); err != nil {
		return err
	}
	if err := checkHygiene(opt.siteRoot); err != nil {
		return err
	}
	if err := checkSurfaces(opt.siteRoot); err != nil {
		return err
	}
	wasmBytes, err := readAndVerifyWasm(opt.siteRoot)
	if err != nil {
		return err
	}

	if opt.check {
		tmp, err := os.MkdirTemp("", "farisite-check-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := writeDist(opt.siteRoot, tmp, wasmBytes); err != nil {
			return err
		}
		repoRoot := filepath.Dir(opt.siteRoot)
		if info, err := os.Stat(filepath.Join(repoRoot, "README.md")); err == nil && !info.IsDir() {
			if errs, err := auditPublicSite(tmp, repoRoot); err != nil {
				return err
			} else if len(errs) > 0 {
				return fmt.Errorf("public site audit failed:\n%s", strings.Join(errs, "\n"))
			}
		} else {
			if _, errs, err := auditBuiltPages(tmp); err != nil {
				return err
			} else if len(errs) > 0 {
				return fmt.Errorf("public page audit failed:\n%s", strings.Join(errs, "\n"))
			}
		}
		_, err = fmt.Fprintf(stdout, "OK (%d assets verified)\n", len(assets))
		return err
	}
	if err := writeDist(opt.siteRoot, opt.outDir, wasmBytes); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Built %s (%d assets)\n", opt.outDir, len(assets))
	return err
}

func buildPlayer(root, wire string) error {
	playerDir := filepath.Join(root, "player")
	if err := os.MkdirAll(playerDir, 0o755); err != nil {
		return err
	}

	env := append(os.Environ(), "GOOS=js", "GOARCH=wasm", "GOPROXY=off", "GOWORK=off")
	gorootCmd := exec.Command("go", "env", "GOROOT")
	gorootCmd.Dir = wire
	gorootCmd.Env = env
	gorootOut, err := gorootCmd.Output()
	if err != nil {
		return fmt.Errorf("go env GOROOT: %w", err)
	}
	goroot := strings.TrimSpace(string(gorootOut))

	tmp, err := os.MkdirTemp("", "farisite-wasm-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	wasmPath := filepath.Join(tmp, "fari.wasm")
	buildCmd := exec.Command(
		"go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
		"-o", wasmPath, "./cmd/fariplay",
	)
	buildCmd.Dir = wire
	buildCmd.Env = env
	if out, err := buildCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build fariplay wasm: %w\n%s", err, out)
	}

	rawWasm, err := os.ReadFile(wasmPath)
	if err != nil {
		return err
	}
	var gzBuf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := gw.Write(rawWasm); err != nil {
		_ = gw.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(playerDir, "fari.wasm.gz"), gzBuf.Bytes(), 0o644); err != nil {
		return err
	}

	if err := copyFile(filepath.Join(goroot, "lib", "wasm", "wasm_exec.js"), filepath.Join(playerDir, "wasm_exec.js")); err != nil {
		return err
	}

	licenseSrc := filepath.Join(goroot, "LICENSE")
	if info, err := os.Stat(licenseSrc); err != nil || info.IsDir() {
		licenseSrc = filepath.Join(filepath.Dir(goroot), "LICENSE")
	}
	licenseDst := filepath.Join(playerDir, "LICENSE")
	if info, err := os.Stat(licenseSrc); err == nil && !info.IsDir() {
		return copyFile(licenseSrc, licenseDst)
	}
	if info, err := os.Stat(licenseDst); err != nil || info.IsDir() || info.Size() == 0 {
		return fmt.Errorf("could not find Go LICENSE under %s and %s is missing", goroot, licenseDst)
	}
	return nil
}

func checkAssetsPresent(root string) error {
	var missing []string
	for _, name := range assets {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil || info.IsDir() || info.Size() == 0 {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing or empty site assets: %s", strings.Join(missing, ", "))
	}
	return nil
}

func checkListen(root string) error {
	raw, err := os.ReadFile(filepath.Join(root, "listen", "timeline.js"))
	if err != nil {
		return err
	}
	if !utf8.Valid(raw) {
		return errors.New("listen/timeline.js is not valid UTF-8")
	}
	m := workloadRE.FindSubmatch(raw)
	if m == nil {
		return errors.New("missing listen timeline")
	}

	dec := json.NewDecoder(bytes.NewReader(m[1]))
	dec.UseNumber()
	var data map[string]any
	if err := dec.Decode(&data); err != nil {
		return fmt.Errorf("invalid listen timeline JSON: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing data in listen timeline JSON")
	}

	if len(data) != 3 {
		return errors.New("expected 15 research branches")
	}
	topics, okT := data["topics"].([]any)
	events, okE := data["events"].([]any)
	captions, okC := data["captions"].([]any)
	if !okT || !okE || !okC || len(topics) != 15 {
		return errors.New("expected 15 research branches")
	}
	if len(events) != 169 || len(captions) == 0 {
		return errors.New("incomplete listen timeline")
	}

	if err := checkListenRows("events", events, []string{"at", "end", "lane", "op", "outcome", "dissent", "run"}); err != nil {
		return err
	}
	return checkListenRows("captions", captions, []string{"at", "lane", "text"})
}

func checkListenRows(kind string, rows []any, wantKeys []string) error {
	prev := 0.0
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok || !hasExactKeys(row, wantKeys) {
			return fmt.Errorf("unexpected fields or lane in listen %s", kind)
		}
		lane, ok := jsonInt(row["lane"])
		if !ok || lane < -1 || lane > 15 {
			return fmt.Errorf("unexpected fields or lane in listen %s", kind)
		}
		at, ok := jsonFloat(row["at"])
		if !ok {
			return fmt.Errorf("invalid timing in listen %s", kind)
		}
		end := 180.0
		if rawEnd, exists := row["end"]; exists {
			end, ok = jsonFloat(rawEnd)
			if !ok {
				return fmt.Errorf("invalid timing in listen %s", kind)
			}
		}
		if prev > at || at > end || end > 180.0 {
			return fmt.Errorf("invalid timing in listen %s", kind)
		}
		prev = at
	}
	return nil
}

func hasExactKeys(m map[string]any, keys []string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func jsonInt(v any) (int64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(num.String(), 10, 64)
	return i, err == nil
}

func jsonFloat(v any) (float64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(num.String(), 64)
	return f, err == nil
}

func checkVercelJSON(root string) error {
	raw, err := os.ReadFile(filepath.Join(root, "vercel.json"))
	if err != nil {
		return err
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("invalid vercel.json: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing data in vercel.json")
	}
	return nil
}

func checkBrief(root string, sync bool, stdout io.Writer) error {
	briefBytes, err := os.ReadFile(filepath.Join(root, "agents.md"))
	if err != nil {
		return err
	}
	if !utf8.Valid(briefBytes) {
		return errors.New("agents.md is not valid UTF-8")
	}
	escapedBrief := htmlNoQuot.Replace(string(briefBytes))

	indexPath := filepath.Join(root, "index.html")
	indexBytes, err := os.ReadFile(indexPath)
	if err != nil {
		return err
	}
	if !utf8.Valid(indexBytes) {
		return errors.New("index.html is not valid UTF-8")
	}
	indexSrc := string(indexBytes)
	matches := briefRE.FindAllStringSubmatchIndex(indexSrc, -1)
	if len(matches) != 1 {
		return errors.New("expected exactly one #agent-instructions textarea in index.html")
	}
	m := matches[0]
	embedded := indexSrc[m[4]:m[5]]
	if embedded == escapedBrief {
		return nil
	}
	if !sync {
		return errors.New("#agent-instructions in index.html differs from agents.md (run with -sync)")
	}
	updated := indexSrc[:m[4]] + escapedBrief + indexSrc[m[5]:]
	if err := os.WriteFile(indexPath, []byte(updated), 0o644); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Synced #agent-instructions in index.html from agents.md")
	return err
}

func checkHygiene(root string) error {
	for _, name := range textAssets {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if !utf8.Valid(raw) {
			return fmt.Errorf("%s is not valid UTF-8", name)
		}
		text := string(raw)
		for _, rule := range disallowedRules {
			if rule.re.MatchString(text) {
				return fmt.Errorf("disallowed term %q found in %s", rule.term, name)
			}
		}
	}
	return nil
}

func checkSurfaces(root string) error {
	engRaw, err := os.ReadFile(filepath.Join(root, "engineering.html"))
	if err != nil {
		return err
	}
	eng := string(engRaw)
	for _, required := range []string{
		`data-root="." data-project="fari" data-page="engineering"`,
		`href="./tokens.css"`,
		`href="./shell.css"`,
		`href="./blueprint.css"`,
		`src="./ecosystem.js"`,
		`data-bp-id="cat-far-001"`,
		`data-bp-id="cat-far-002"`,
		`data-bp-id="cat-far-003"`,
		`data-bp-id="cat-far-004"`,
		`MILLI_HZ`,
	} {
		if !strings.Contains(eng, required) {
			return fmt.Errorf("engineering.html missing required contract: %s", required)
		}
	}
	if strings.Contains(eng, `id="agent-brief"`) {
		return errors.New("engineering.html must not contain mock #agent-brief")
	}

	indexRaw, err := os.ReadFile(filepath.Join(root, "index.html"))
	if err != nil {
		return err
	}
	index := string(indexRaw)
	for _, required := range []string{
		`href="#dialogue"`,
		`href="#inspector"`,
		`href="#faric"`,
		`href="#guide"`,
		`href="./engineering.html"`,
		`href="/player/"`,
		`href="/listen/"`,
		`href="/memoria/"`,
		`href="/agents.md"`,
	} {
		if !strings.Contains(index, required) {
			return fmt.Errorf("index.html missing required navigation target: %s", required)
		}
	}
	railMatch := ecoNavRE.FindStringSubmatch(index)
	if len(railMatch) < 2 || !ecoRailRE.MatchString(railMatch[1]) {
		return errors.New("index.html ecosystem rail must list Fari, then Catena, Nectere, Cogitamus, Comlink, Nexum, Memoria, Eventum in order")
	}

	for _, name := range textAssets {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		text := string(raw)
		if prototypeRE.MatchString(text) {
			return fmt.Errorf("prototype or WIP reference found in %s", name)
		}
		if strings.HasSuffix(name, ".html") {
			seen := make(map[string]struct{})
			for _, m := range htmlIDRE.FindAllStringSubmatch(text, -1) {
				if _, dup := seen[m[1]]; dup {
					return fmt.Errorf("duplicate id %q in %s", m[1], name)
				}
				seen[m[1]] = struct{}{}
			}
		}
	}
	return nil
}

func readAndVerifyWasm(root string) ([]byte, error) {
	f, err := os.Open(filepath.Join(root, "player", "fari.wasm.gz"))
	if err != nil {
		return nil, err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("invalid player module (%w). Rebuild with -wasm", err)
	}
	defer gr.Close()

	wasm, err := io.ReadAll(gr)
	if err != nil {
		return nil, fmt.Errorf("invalid player module (%w). Rebuild with -wasm", err)
	}
	if !bytes.HasPrefix(wasm, []byte("\x00asm")) {
		return nil, errors.New("invalid player module. Rebuild with -wasm")
	}
	return wasm, nil
}

func writeDist(root, outDir string, wasmBytes []byte) error {
	if err := os.RemoveAll(outDir); err != nil {
		return err
	}
	for _, sub := range []string{"", "fonts", "player", "listen", "memoria", "memoria/fonts"} {
		if err := os.MkdirAll(filepath.Join(outDir, sub), 0o755); err != nil {
			return err
		}
	}
	for _, name := range assets {
		if name == "player/fari.wasm.gz" {
			if err := os.WriteFile(filepath.Join(outDir, "player", "fari.wasm"), wasmBytes, 0o644); err != nil {
				return err
			}
			continue
		}
		rel := filepath.FromSlash(name)
		if err := copyFile(filepath.Join(root, rel), filepath.Join(outDir, rel)); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
