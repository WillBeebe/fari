package assess

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMergeSpansAndDeduplicateBlockers(t *testing.T) {
	t.Parallel()
	spans := []LineSpan{
		{StartLine: 15, EndLine: 30},
		{StartLine: 18, EndLine: 20},
		{StartLine: 22, EndLine: 25},
		{StartLine: 28, EndLine: 35},
		{StartLine: 40, EndLine: 42},
		{StartLine: 43, EndLine: 44}, // adjacent to 40..42, stays distinct interval
	}
	merged := MergeSpans(spans)
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged intervals, got %d: %+v", len(merged), merged)
	}
	if merged[0] != (LineSpan{StartLine: 15, EndLine: 35, Lines: 21}) {
		t.Fatalf("unexpected merged[0]: %+v", merged[0])
	}
	if merged[1] != (LineSpan{StartLine: 40, EndLine: 42, Lines: 3}) {
		t.Fatalf("unexpected merged[1]: %+v", merged[1])
	}
	if merged[2] != (LineSpan{StartLine: 43, EndLine: 44, Lines: 2}) {
		t.Fatalf("unexpected merged[2]: %+v", merged[2])
	}
	if got := CountSpanLines(spans); got != 26 {
		t.Fatalf("expected 26 unique lines, got %d", got)
	}

	blockers := []BlockerSpan{
		{Tag: "f5_0_loops", StartLine: 12, EndLine: 16, Phase: PhaseP1},
		{Tag: "f5_0_raw_arith", StartLine: 14, EndLine: 14, Phase: PhaseP1},
		{Tag: "host_fs_io", StartLine: 14, EndLine: 15, Phase: PhaseNativeHost, NativeHost: true},
	}
	f50, app, raw := DeduplicateBlockers(blockers, 10, 20)
	if raw != 8 {
		t.Fatalf("expected raw=8 (5+1+2), got %d", raw)
	}
	if CountSpanLines(f50) != 5 {
		t.Fatalf("expected Fari 5.0 deduplicated=5, got %d (%+v)", CountSpanLines(f50), f50)
	}
	if CountSpanLines(app) != 2 {
		t.Fatalf("expected App Profile deduplicated=2, got %d (%+v)", CountSpanLines(app), app)
	}
}

func TestGoAnalyzerSymbolInventoryAndEligibility(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "policy.go"), `package policy

import (
	"context"
	"net/http"
	"os"
	"strings"
)

func PureQuotaRatio(used, cap uint64) uint64 {
	if cap == 0 {
		return 0
	}
	return used / cap
}

func FoldCountAndNormalize(items []string) uint64 {
	var total uint64
	for _, it := range items {
		norm := strings.ToLower(it)
		if strings.Contains(norm, "ok") {
			total = total + 1
		}
	}
	return total
}

func SelectWorker(ctx context.Context, ch <-chan uint64) uint64 {
	_, cancel := context.WithTimeout(ctx, 0)
	defer cancel()
	select {
	case v := <-ch:
		return v
	default:
		return 0
	}
}

func RouteHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func ListenHost() error {
	return http.ListenAndServe(":8080", nil)
}

func ReadHostFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func MutualEven(n uint64) bool {
	if n == 0 {
		return true
	}
	return MutualOdd(n)
}

func MutualOdd(n uint64) bool {
	if n == 0 {
		return false
	}
	return MutualEven(n)
}
`)

	writeTestFile(t, filepath.Join(dir, "policy_test.go"), `package policy

import "testing"

func TestPure(t *testing.T) {
	if PureQuotaRatio(10, 2) != 5 {
		t.Fatal("bad ratio")
	}
}
`)

	writeTestFile(t, filepath.Join(dir, "broken.go"), `package policy
func Broken( {
`)

	m, err := Assess(Options{RootPath: dir})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}

	var policyFA, testFA, brokenFA *FileAssessment
	for i := range m.Files {
		switch m.Files[i].Path {
		case "policy.go":
			policyFA = &m.Files[i]
		case "policy_test.go":
			testFA = &m.Files[i]
		case "broken.go":
			brokenFA = &m.Files[i]
		}
	}
	if policyFA == nil || testFA == nil || brokenFA == nil {
		t.Fatalf("missing expected assessed files: %+v", m.Files)
	}
	if testFA.Category != CatHandwrittenCodeTest {
		t.Fatalf("expected policy_test.go to be test category, got %s", testFA.Category)
	}
	if len(brokenFA.ParseErrors) == 0 {
		t.Fatalf("expected parse error on broken.go")
	}

	symMap := map[string]SymbolAssessment{}
	for _, sym := range policyFA.Symbols {
		symMap[sym.Name] = sym
	}

	assertSym := func(name string, f50, app SymbolStatus, phase Phase) SymbolAssessment {
		s, ok := symMap[name]
		if !ok {
			t.Fatalf("missing symbol %s in %+v", name, policyFA.Symbols)
		}
		if s.Fari50Status != f50 || s.AppProfileStatus != app {
			t.Fatalf("symbol %s status mismatch: got (f50=%s, app=%s), want (f50=%s, app=%s); blockers=%+v",
				name, s.Fari50Status, s.AppProfileStatus, f50, app, s.BlockerSpans)
		}
		if phase != "" && s.ResolvedInPhase != phase {
			t.Fatalf("symbol %s resolved phase=%s, want %s", name, s.ResolvedInPhase, phase)
		}
		return s
	}

	assertSym("PureQuotaRatio", StatusEligible, StatusEligible, PhaseBaseline)
	foldSym := assertSym("FoldCountAndNormalize", StatusBlocked, StatusEligible, PhaseP1)
	if foldSym.OverlapDedupedLinesFari50 == 0 {
		t.Fatalf("expected overlapping loop+arith+strings blockers inside FoldCountAndNormalize to deduplicate >0 lines, got %+v", foldSym)
	}
	if foldSym.DedupBlockedLinesFari50 >= foldSym.RawBlockerLines {
		t.Fatalf("expected dedup (%d) < raw (%d)", foldSym.DedupBlockedLinesFari50, foldSym.RawBlockerLines)
	}
	assertSym("SelectWorker", StatusBlocked, StatusEligible, PhaseP3)
	assertSym("RouteHealth", StatusBlocked, StatusEligible, PhaseP4)
	assertSym("ListenHost", StatusNativeHost, StatusNativeHost, PhaseNativeHost)
	readSym := assertSym("ReadHostFile", StatusNativeHost, StatusNativeHost, PhaseNativeHost)
	if len(readSym.NativeResponsibilities) == 0 || readSym.NativeResponsibilities[0] != "host_fs_io" {
		t.Fatalf("expected host_fs_io on ReadHostFile, got %+v", readSym.NativeResponsibilities)
	}
	assertSym("MutualEven", StatusBlocked, StatusEligible, PhaseP6)
	assertSym("MutualOdd", StatusBlocked, StatusEligible, PhaseP6)
}

func TestPythonCSSHTMLJSTSAnalyzers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "scorer.py"), `"""Module docstring with os.read and lambda shouldn't count."""
import os
import torch

def pure_score(a: int, b: int) -> int:
    # comment with eval("x") ignored
    return a + b * 2

def with_closure(xs):
    return list(map(lambda x: x + 1, xs))

async def fetch_async(x):
    return await x

class Runner:
    def run_host(self, path):
        with open(path) as f:
            return os.path.exists(path)

    def run_ml(self, t):
        return torch.tensor(t)
`)

	writeTestFile(t, filepath.Join(dir, "style.css"), `.btn {
  display: flex;
  color: var(--fg);
  padding: 8px;
}

.grid-ext {
  display: grid;
  place-content: center;
  & .inner {
    color: oklch(0.6 0.2 240);
  }
}

@font-face {
  font-family: "Custom";
  src: url("https://example.com/font.woff2");
}
`)

	writeTestFile(t, filepath.Join(dir, "panel.html"), `<form action="/submit" method="post">
  <input type="text" name="job" />
</form>

<table>
  <tr><td>Row</td></tr>
</table>

<script>
  document.body.innerHTML = "bad";
</script>
`)

	writeTestFile(t, filepath.Join(dir, "view.ts"), `import { useState } from 'react';

export function pureChecked(a: number, b: number): number {
  return checked_add(a, b);
}

export function withArrayMap(xs: number[]): number[] {
  return xs.map(x => x + 1);
}

export async function streamEvents(url: string) {
  const es = new EventSource(url);
  return await Promise.resolve(es);
}

export function unsafeDom(el: HTMLElement) {
  el.innerHTML = "<b>hi</b>";
}
`)

	m, err := Assess(Options{RootPath: dir})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}

	byPath := map[string]FileAssessment{}
	for _, f := range m.Files {
		byPath[f.Path] = f
	}

	// Python assertions
	py := byPath["scorer.py"]
	pySyms := symByName(py.Symbols)
	if pySyms["pure_score"].Fari50Status != StatusEligible {
		t.Fatalf("expected pure_score eligible in Fari 5.0 (docstring/comment ignored), got %+v", pySyms["pure_score"])
	}
	if pySyms["with_closure"].Fari50Status != StatusBlocked || pySyms["with_closure"].AppProfileStatus != StatusEligible || pySyms["with_closure"].ResolvedInPhase != PhaseP1 {
		t.Fatalf("unexpected with_closure status: %+v", pySyms["with_closure"])
	}
	if pySyms["fetch_async"].ResolvedInPhase != PhaseP2 {
		t.Fatalf("expected fetch_async P2, got %+v", pySyms["fetch_async"])
	}
	if pySyms["Runner.run_host"].AppProfileStatus != StatusNativeHost || pySyms["Runner.run_ml"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected Runner methods native_host, got %+v", pySyms)
	}

	// CSS assertions
	css := byPath["style.css"]
	cssSyms := symByName(css.Symbols)
	if cssSyms[".btn"].Fari50Status != StatusEligible {
		t.Fatalf("expected .btn eligible under Fari 5.0 CSS, got %+v", cssSyms[".btn"])
	}
	if cssSyms[".grid-ext"].Fari50Status != StatusBlocked || cssSyms[".grid-ext"].AppProfileStatus != StatusEligible || cssSyms[".grid-ext"].ResolvedInPhase != PhaseP5 {
		t.Fatalf("expected .grid-ext unlocked in P5, got %+v", cssSyms[".grid-ext"])
	}
	if cssSyms["@font-face"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected @font-face native_host, got %+v", cssSyms["@font-face"])
	}

	// HTML assertions
	html := byPath["panel.html"]
	htmlSyms := symByName(html.Symbols)
	if htmlSyms["<form>"].Fari50Status != StatusEligible {
		t.Fatalf("expected <form> eligible in Fari 5.0, got %+v", htmlSyms["<form>"])
	}
	if htmlSyms["<table>"].Fari50Status != StatusBlocked || htmlSyms["<table>"].ResolvedInPhase != PhaseP5 {
		t.Fatalf("expected <table> unlocked in P5, got %+v", htmlSyms["<table>"])
	}
	if htmlSyms["<script>"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected <script> native_host, got %+v", htmlSyms["<script>"])
	}

	// TS assertions (note react import flags TSX/JSX only when JSX or react imported; here react IS imported!)
	ts := byPath["view.ts"]
	tsSyms := symByName(ts.Symbols)
	if tsSyms["unsafeDom"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected unsafeDom native_host, got %+v", tsSyms["unsafeDom"])
	}
	if len(ts.Symbols) < 4 {
		t.Fatalf("expected 4 symbols in view.ts, got %d", len(ts.Symbols))
	}

	// Also verify pure JS without React import differentiates Fari 5.0 vs P1 vs P5 cleanly.
	dirJS := t.TempDir()
	writeTestFile(t, filepath.Join(dirJS, "pure.js"), `export function addSafe(a, b) {
  return checked_add(a, b);
}

export function rawSum(a, b) {
  return a + b;
}

export function drawBox(ctx) {
  ctx.fillRect(0, 0, 10, 10);
}
`)
	mjs, err := Assess(Options{RootPath: dirJS})
	if err != nil {
		t.Fatal(err)
	}
	jsSyms := symByName(mjs.Files[0].Symbols)
	if jsSyms["addSafe"].Fari50Status != StatusEligible {
		t.Fatalf("expected addSafe eligible in Fari 5.0 JS, got %+v", jsSyms["addSafe"])
	}
	if jsSyms["rawSum"].Fari50Status != StatusBlocked || jsSyms["rawSum"].ResolvedInPhase != PhaseP1 {
		t.Fatalf("expected rawSum P1, got %+v", jsSyms["rawSum"])
	}
	if jsSyms["drawBox"].Fari50Status != StatusBlocked || jsSyms["drawBox"].ResolvedInPhase != PhaseP5 {
		t.Fatalf("expected drawBox P5, got %+v", jsSyms["drawBox"])
	}
}

func TestEvidenceLadderAndAdoptionScore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Orphaned candidate .fari (10 lines) - NOT live replacement!
	writeTestFile(t, filepath.Join(dir, "draft.fari"), "fari 5\nexport application draft\n// 3\n// 4\n// 5\n// 6\n// 7\n// 8\n// 9\n// 10\n")
	// 2. Compiled-only .fari (5 lines) - NOT live replacement!
	writeTestFile(t, filepath.Join(dir, "compiled.fari"), "fari 5\nexport application comp\n// 3\n// 4\n// 5\n")
	// 3. Replay-equivalent .fari pinned via EvidencePin (10 lines) - NOT live replacement!
	writeTestFile(t, filepath.Join(dir, "verified.fari"), "fari 5\nexport application ver\n// 3\n// 4\n// 5\n// 6\n// 7\n// 8\n// 9\n// 10\n")
	// 4. Live replacement .fari (20 lines) paired with generated Go output
	var liveLines strings.Builder
	liveLines.WriteString("fari 5\nexport conversation live\n")
	for i := 3; i <= 20; i++ {
		liveLines.WriteString("// line\n")
	}
	writeTestFile(t, filepath.Join(dir, "live.fari"), liveLines.String())
	writeTestFile(t, filepath.Join(dir, "live_gen.go"), "// Code generated by faric from Fari source 5.0.0. DO NOT EDIT.\npackage live\n")
	// 5. Remaining handwritten prod Go (80 lines)
	var hostLines strings.Builder
	hostLines.WriteString("package host\nfunc f() uint64 {\n")
	for i := 3; i <= 78; i++ {
		hostLines.WriteString("\t_ = uint64(1)\n")
	}
	hostLines.WriteString("\treturn 1\n}\n")
	writeTestFile(t, filepath.Join(dir, "host.go"), hostLines.String())

	m, err := Assess(Options{
		RootPath: dir,
		EvidencePins: []EvidencePin{
			{Path: "compiled.fari", Level: EvidenceCompiles},
			{Path: "verified.fari", Level: EvidenceReplayEquivalent},
			{Path: "live.fari", Level: EvidenceLiveReplacement, NativeLinesRetired: 25},
		},
	})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}

	// Live Fari prod = 20 lines; Remaining host = 80 lines -> AdoptionScore = 20 / (20 + 80) = 20.00%
	// Notice draft.fari (candidate, 10L), compiled.fari (compiles, 5L), and verified.fari (replay-equivalent, 10L) do NOT inflate 20%!
	a := m.Summary.Adoption
	if a.AdoptionScorePct != 20.0 {
		t.Fatalf("expected AdoptionScorePct=20.00 (only live-replacement counts), got %.2f (adoption=%+v)", a.AdoptionScorePct, a)
	}
	if a.NativeLinesRetired != 25 {
		t.Fatalf("expected NativeLinesRetired=25, got %d", a.NativeLinesRetired)
	}
	if a.NewFariLines != 45 {
		t.Fatalf("expected NewFariLines=45 (10+5+10+20), got %d", a.NewFariLines)
	}
	if a.RemainingHostCodeLines != 80 {
		t.Fatalf("expected RemainingHostCodeLines=80, got %d", a.RemainingHostCodeLines)
	}
	if a.TotalMaintainedSizeLines != 125 {
		t.Fatalf("expected TotalMaintainedSizeLines=125, got %d", a.TotalMaintainedSizeLines)
	}
	if a.GapTo50PctLines1To1 != 30 {
		// (20 + 80)/2 - 20 = 30
		t.Fatalf("expected GapTo50PctLines1To1=30, got %d", a.GapTo50PctLines1To1)
	}

	// Verify all 4 evidence stages are populated cleanly.
	stageMap := map[EvidenceLevel]EvidenceStageSummary{}
	for _, st := range m.Summary.EvidenceStages {
		stageMap[st.Level] = st
	}
	if stageMap[EvidenceLiveReplacement].Lines != 20 {
		t.Fatalf("expected live-replacement lines=20, got %+v", stageMap[EvidenceLiveReplacement])
	}
	if stageMap[EvidenceReplayEquivalent].Lines != 10 {
		t.Fatalf("expected replay-equivalent lines=10, got %+v", stageMap[EvidenceReplayEquivalent])
	}
	if stageMap[EvidenceCompiles].Lines != 5 {
		t.Fatalf("expected compiles lines=5, got %+v", stageMap[EvidenceCompiles])
	}
	if stageMap[EvidenceCandidate].Files == 0 {
		t.Fatalf("expected candidate stage files > 0, got %+v", stageMap[EvidenceCandidate])
	}
}

func TestMixedRegionsContentDedupAndWorktreeExclusion(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()

	// Create primary git repo "fari"
	primary := filepath.Join(ws, "fari")
	if err := os.MkdirAll(primary, 0o755); err != nil {
		t.Fatal(err)
	}
	runCmd(t, primary, "git", "init")
	runCmd(t, primary, "git", "config", "user.email", "test@example.com")
	runCmd(t, primary, "git", "config", "user.name", "Test")
	writeTestFile(t, filepath.Join(primary, "hybrid.js"), `/* BEGIN faric js generated */
export function genPart(a, b) {
  return checked_add(a, b);
}
/* END faric js generated */

export function authoredPart(x, y) {
  return x + y;
}
`)
	writeTestFile(t, filepath.Join(primary, "dup.fari"), "fari 5\nexport conversation dup\n")
	runCmd(t, primary, "git", "add", ".")
	runCmd(t, primary, "git", "commit", "-m", "init")

	// Create linked worktree "fari-wt" under ws (should be excluded as duplicate worktree!)
	wt := filepath.Join(ws, "fari-wt")
	runCmd(t, primary, "git", "worktree", "add", "-b", "wt-branch", wt)

	// Create second independent public repo "nexum" with a duplicate .fari copy
	repo2 := filepath.Join(ws, "nexum")
	if err := os.MkdirAll(repo2, 0o755); err != nil {
		t.Fatal(err)
	}
	runCmd(t, repo2, "git", "init")
	runCmd(t, repo2, "git", "config", "user.email", "test@example.com")
	runCmd(t, repo2, "git", "config", "user.name", "Test")
	writeTestFile(t, filepath.Join(repo2, "dup.fari"), "fari 5\nexport conversation dup\n")
	runCmd(t, repo2, "git", "add", ".")
	runCmd(t, repo2, "git", "commit", "-m", "init")

	// Create private repo "origin-comlink"
	priv := filepath.Join(ws, "origin-comlink")
	if err := os.MkdirAll(priv, 0o755); err != nil {
		t.Fatal(err)
	}
	runCmd(t, priv, "git", "init")
	runCmd(t, priv, "git", "config", "user.email", "test@example.com")
	runCmd(t, priv, "git", "config", "user.name", "Test")
	writeTestFile(t, filepath.Join(priv, "secret.go"), "package priv\nfunc Secret(x uint64) uint64 { return x / 2 }\n")
	runCmd(t, priv, "git", "add", ".")
	runCmd(t, priv, "git", "commit", "-m", "init")

	m, err := Assess(Options{
		RootPath:      ws,
		WorkspaceMode: true,
		PrivateRepos:  []string{"origin-comlink"},
	})
	if err != nil {
		t.Fatalf("Assess workspace failed: %v", err)
	}

	if len(m.ExcludedWorktrees) != 1 || m.ExcludedWorktrees[0].Repo != "fari-wt" {
		t.Fatalf("expected linked worktree fari-wt excluded, got %+v", m.ExcludedWorktrees)
	}
	if len(m.Repositories) != 3 {
		t.Fatalf("expected 3 unique repos, got %d", len(m.Repositories))
	}
	if m.PublicSubset == nil {
		t.Fatalf("expected non-nil PublicSubset when private repo is present")
	}
	if m.PublicSubset.Totals.Files >= m.Summary.Totals.Files {
		t.Fatalf("expected public subset files (%d) < all files (%d)", m.PublicSubset.Totals.Files, m.Summary.Totals.Files)
	}
	if len(m.Summary.MixedRegionFiles) != 1 || m.Summary.MixedRegionFiles[0] != "fari/hybrid.js" {
		t.Fatalf("expected mixed region file fari/hybrid.js, got %+v", m.Summary.MixedRegionFiles)
	}
	if m.Summary.ContentDedup.FariSourceRawFiles != 2 || m.Summary.ContentDedup.FariSourceUniqFiles != 1 {
		t.Fatalf("expected raw=2, unique=1 .fari files, got %+v", m.Summary.ContentDedup)
	}

	// Verify Canonical JSON & Markdown formatting
	m2, err := Assess(Options{
		RootPath:      ws,
		WorkspaceMode: true,
		PrivateRepos:  []string{"origin-comlink"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.ManifestSHA256 == "" || m.ManifestSHA256 != m2.ManifestSHA256 {
		t.Fatalf("manifest SHA-256 not deterministic: %q vs %q", m.ManifestSHA256, m2.ManifestSHA256)
	}
	j1, err := MarshalCanonicalJSON(m)
	if err != nil {
		t.Fatal(err)
	}
	j2, err := MarshalCanonicalJSON(m2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(j1, j2) {
		t.Fatalf("canonical JSON bytes differ across deterministic runs")
	}
	var decoded Manifest
	if err := json.Unmarshal(j1, &decoded); err != nil {
		t.Fatalf("canonical JSON invalid: %v", err)
	}

	md := FormatMarkdown(m)
	for _, want := range []string{
		"# `faric assess` Codebase Eligibility Report",
		"Excluded Duplicate Worktrees",
		"Live-Replacement Adoption Score",
		"Fari 5.0 Baseline vs P1-P7 Application Profile",
		"Four-Stage Evidence Ladder",
		"Mixed Generated & Authored Files",
		"Public Subset",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown report missing section %q:\n%s", want, md)
		}
	}
}

func TestReadOnlySmokeFariV5Moonshot(t *testing.T) {
	// Locate fari-v5-moonshot root relative to wire/fari5app/assess
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(repoRoot, "wire", "go.mod")); err != nil {
		t.Skipf("fari-v5-moonshot root not found at %s: %v", repoRoot, err)
	}

	beforeStatus := gitOutput(t, repoRoot, "status", "--porcelain=v1")
	expectedHead := strings.TrimSpace(gitOutput(t, repoRoot, "rev-parse", "HEAD"))

	m, err := Assess(Options{
		RootPath: repoRoot,
		Target:   ProfileAll,
	})
	if err != nil {
		t.Fatalf("Assess(fari-v5-moonshot) failed: %v", err)
	}

	afterStatus := gitOutput(t, repoRoot, "status", "--porcelain=v1")
	if beforeStatus != afterStatus {
		t.Fatalf("assess modified target repository!\nbefore:\n%s\nafter:\n%s", beforeStatus, afterStatus)
	}

	if len(m.Repositories) != 1 || m.Repositories[0].HeadSHA != expectedHead {
		t.Fatalf("expected git HEAD %q, got %+v", expectedHead, m.Repositories)
	}
	if m.Summary.Totals.Files < 100 {
		t.Fatalf("expected >=100 tracked files in fari-v5-moonshot, got %d", m.Summary.Totals.Files)
	}

	// Conservation invariant: sum of ByCategory == Totals.
	catFiles, catLines := 0, 0
	for _, cs := range m.Summary.ByCategory {
		catFiles += cs.Files
		catLines += cs.Lines
	}
	if catFiles != m.Summary.Totals.Files || catLines != m.Summary.Totals.Lines {
		t.Fatalf("category conservation broken: sum(%dF/%dL) != totals(%dF/%dL)",
			catFiles, catLines, m.Summary.Totals.Files, m.Summary.Totals.Lines)
	}

	// Ensure deduplicated blocked lines never exceed raw blocker lines or prod lines.
	if m.Summary.Fari50Baseline.DedupBlockedLines > m.Summary.Fari50Baseline.RawBlockerLines {
		t.Fatalf("Fari 5.0 dedup (%d) > raw (%d)",
			m.Summary.Fari50Baseline.DedupBlockedLines, m.Summary.Fari50Baseline.RawBlockerLines)
	}
	if m.Summary.AppProfile.DedupBlockedLines > m.Summary.AppProfile.RawBlockerLines {
		t.Fatalf("App Profile dedup (%d) > raw (%d)",
			m.Summary.AppProfile.DedupBlockedLines, m.Summary.AppProfile.RawBlockerLines)
	}
	if m.Summary.AppProfile.EligibleLines < m.Summary.Fari50Baseline.EligibleLines {
		t.Fatalf("expected P1-P7 App Profile eligible (%d) >= Fari 5.0 baseline (%d)",
			m.Summary.AppProfile.EligibleLines, m.Summary.Fari50Baseline.EligibleLines)
	}

	md := FormatMarkdown(m)
	if !strings.Contains(md, expectedHead) {
		t.Fatalf("markdown report missing exact HEAD SHA %s", expectedHead)
	}
	if _, err := MarshalCanonicalJSON(m); err != nil {
		t.Fatalf("MarshalCanonicalJSON failed: %v", err)
	}
}

func TestOptionsEdgeCasesAndLanguageFilter(t *testing.T) {
	t.Parallel()
	if _, err := Assess(Options{}); err == nil {
		t.Fatalf("expected error on empty RootPath")
	}
	if _, err := MarshalCanonicalJSON(nil); err == nil {
		t.Fatalf("expected error on nil Manifest")
	}

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.go"), "package a\nfunc Pure(x uint64) uint64 { return x / 2 }\n")
	writeTestFile(t, filepath.Join(dir, "b.py"), "def f(x):\n    return x + 1\n")

	m, err := Assess(Options{
		RootPath:  dir,
		Target:    ProfileApp,
		Languages: []string{"go"},
	})
	if err != nil {
		t.Fatalf("Assess with Languages filter failed: %v", err)
	}
	if m.TargetProfile != ProfileApp {
		t.Fatalf("expected TargetProfile=%s, got %s", ProfileApp, m.TargetProfile)
	}
	byPath := map[string]FileAssessment{}
	for _, f := range m.Files {
		byPath[f.Path] = f
	}
	if len(byPath["a.go"].Symbols) != 1 {
		t.Fatalf("expected 1 Go symbol, got %d", len(byPath["a.go"].Symbols))
	}
	if len(byPath["b.py"].Symbols) != 0 {
		t.Fatalf("expected 0 Python symbols when filtered to go, got %d", len(byPath["b.py"].Symbols))
	}
}

func TestGitNoOptionalLocksAndRenameCounting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runCmd(t, dir, "git", "init")
	runCmd(t, dir, "git", "config", "user.email", "test@example.com")
	runCmd(t, dir, "git", "config", "user.name", "Test")

	tracked := filepath.Join(dir, "tracked.go")
	writeTestFile(t, tracked, "package main\nfunc Keep(x uint64) uint64 { return x / 2 }\n")
	orig := filepath.Join(dir, "old.go")
	writeTestFile(t, orig, "package main\nfunc MoveMe(x uint64) uint64 { return x / 2 }\n")
	runCmd(t, dir, "git", "add", ".")
	runCmd(t, dir, "git", "commit", "-m", "init")

	// Stage a rename so porcelain v1 -z emits "R  new.go\0old.go\0".
	runCmd(t, dir, "git", "mv", "old.go", "new.go")

	// Touch tracked.go's mtime without changing contents; without --no-optional-locks,
	// git status would refresh and rewrite .git/index.
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(tracked, future, future); err != nil {
		t.Fatalf("Chtimes failed: %v", err)
	}

	indexPath := filepath.Join(dir, ".git", "index")
	beforeInfo, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("stat .git/index before Assess: %v", err)
	}
	beforeBytes, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index before Assess: %v", err)
	}

	// Run Assess directly with NO intervening git status.
	m, err := Assess(Options{RootPath: dir})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}

	afterInfo, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("stat .git/index after Assess: %v", err)
	}
	afterBytes, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index after Assess: %v", err)
	}

	if !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Fatalf(".git/index mtime changed during Assess: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatalf(".git/index bytes mutated during Assess")
	}

	if len(m.Repositories) != 1 {
		t.Fatalf("expected 1 repository, got %d", len(m.Repositories))
	}
	rev := m.Repositories[0]
	if !rev.Dirty || rev.DirtyEntries != 1 {
		t.Fatalf("expected Dirty=true and DirtyEntries=1 for staged rename, got Dirty=%t DirtyEntries=%d", rev.Dirty, rev.DirtyEntries)
	}

	// Also unit-test porcelain -z entry counting across rename, copy, and normal entries.
	porcelain := []byte("R  new.go\x00old.go\x00C  copy.go\x00src.go\x00 M mod.go\x00?? untracked.go\x00")
	if got := countPorcelainZEntries(porcelain); got != 4 {
		t.Fatalf("expected 4 porcelain entries, got %d", got)
	}
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symByName(syms []SymbolAssessment) map[string]SymbolAssessment {
	out := make(map[string]SymbolAssessment, len(syms))
	for _, s := range syms {
		out[s.Name] = s
	}
	return out
}

func runCmd(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, string(out))
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--no-optional-locks", "-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}
