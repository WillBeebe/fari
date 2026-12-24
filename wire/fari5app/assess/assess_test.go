package assess

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	if len(brokenFA.Symbols) != 1 || brokenFA.Symbols[0].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected broken.go parse error symbol to be StatusUnknown, got %+v", brokenFA.Symbols)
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

	compiledSrc := "fari 5\nexport application comp\n// 3\n// 4\n// 5\n"
	verifiedSrc := "fari 5\nexport application ver\n// 3\n// 4\n// 5\n// 6\n// 7\n// 8\n// 9\n// 10\n"
	// 1. Orphaned candidate .fari (10 lines) - NOT live replacement!
	writeTestFile(t, filepath.Join(dir, "draft.fari"), "fari 5\nexport application draft\n// 3\n// 4\n// 5\n// 6\n// 7\n// 8\n// 9\n// 10\n")
	// 2. Compiled-only .fari (5 lines) - NOT live replacement!
	writeTestFile(t, filepath.Join(dir, "compiled.fari"), compiledSrc)
	// 3. Replay-equivalent .fari pinned via EvidencePin (10 lines) - NOT live replacement!
	writeTestFile(t, filepath.Join(dir, "verified.fari"), verifiedSrc)
	// 4. Live replacement .fari (20 lines) paired with generated Go output
	var liveLines strings.Builder
	liveLines.WriteString("fari 5\nexport conversation live\n")
	for i := 3; i <= 20; i++ {
		liveLines.WriteString("// line\n")
	}
	liveSrc := liveLines.String()
	writeTestFile(t, filepath.Join(dir, "live.fari"), liveSrc)
	writeTestFile(t, filepath.Join(dir, "live_gen.go"), "// Code generated by faric from Fari source 5.0.0. DO NOT EDIT.\npackage live\n")
	// 5. Remaining handwritten prod Go (80 lines)
	var hostLines strings.Builder
	hostLines.WriteString("package host\nfunc f() uint64 {\n")
	for i := 3; i <= 78; i++ {
		hostLines.WriteString("\t_ = uint64(1)\n")
	}
	hostLines.WriteString("\treturn 1\n}\n")
	writeTestFile(t, filepath.Join(dir, "host.go"), hostLines.String())

	// First: WITHOUT explicit validated pins, sibling live_gen.go MUST NOT promote live.fari to live-replacement!
	unpinned, err := Assess(Options{RootPath: dir})
	if err != nil {
		t.Fatalf("unpinned Assess failed: %v", err)
	}
	if unpinned.Summary.Adoption.AdoptionScorePct != 0 || unpinned.Summary.Adoption.AttestedLiveFariLines != 0 {
		t.Fatalf("sibling generated file without attested evidence pin must stay 0%% live, got %+v", unpinned.Summary.Adoption)
	}
	if unpinned.Summary.Adoption.AuthoredFariProdSharePct != 36.0 {
		t.Fatalf("expected AuthoredFariProdSharePct=36.00 (45/125) even before live proof, got %.2f", unpinned.Summary.Adoption.AuthoredFariProdSharePct)
	}

	// Second: provide explicit validated pins with matching source SHA-256 and trace digests.
	traceA := strings.Repeat("a", 64)
	traceB := strings.Repeat("b", 64)
	m, err := Assess(Options{
		RootPath: dir,
		EvidencePins: []EvidencePin{
			{Path: "compiled.fari", Level: EvidenceCompiles, SourceSHA256: shaHexStr(compiledSrc)},
			{Path: "verified.fari", Level: EvidenceReplayEquivalent, SourceSHA256: shaHexStr(verifiedSrc), TraceDigest: traceA},
			{Path: "live.fari", Level: EvidenceLiveReplacement, NativeLinesRetired: 25, SourceSHA256: shaHexStr(liveSrc), TraceDigest: traceB},
		},
	})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(m.RejectedEvidence) != 0 {
		t.Fatalf("expected 0 rejected evidence pins, got %+v", m.RejectedEvidence)
	}

	// Live Fari prod = 20 lines; TotalMaintained = 45 Fari prod + 80 host = 125 lines -> AdoptionScore = 20 / 125 = 16.00%
	// AuthoredFariProdSharePct = 45 / 125 = 36.00%; Candidate EligibleUpperBoundAppPct = (45 + 79) / 125 = 99.20%
	a := m.Summary.Adoption
	if a.AdoptionScorePct != 16.0 || a.AttestedLiveFariLines != 20 {
		t.Fatalf("expected AdoptionScorePct=16.00 and AttestedLiveFariLines=20, got %.2f / %d (adoption=%+v)",
			a.AdoptionScorePct, a.AttestedLiveFariLines, a)
	}
	if a.AuthoredFariProdSharePct != 36.0 {
		t.Fatalf("expected AuthoredFariProdSharePct=36.00, got %.2f", a.AuthoredFariProdSharePct)
	}
	if a.EligibleUpperBoundAppPct != 99.2 {
		t.Fatalf("expected EligibleUpperBoundAppPct=99.20, got %.2f", a.EligibleUpperBoundAppPct)
	}
	if a.AttestedNativeLinesRetired != 25 {
		t.Fatalf("expected AttestedNativeLinesRetired=25, got %d", a.AttestedNativeLinesRetired)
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
	if a.GapTo50PctLines1To1 != 43 {
		// ceil(125/2) - 20 = 63 - 20 = 43
		t.Fatalf("expected GapTo50PctLines1To1=43, got %d", a.GapTo50PctLines1To1)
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

func TestReadOnlySmokeRepository(t *testing.T) {
	// Locate repository root relative to wire/fari5app/assess
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(repoRoot, "wire", "go.mod")); err != nil {
		t.Skipf("repository root not found at %s: %v", repoRoot, err)
	}

	beforeStatus := gitOutput(t, repoRoot, "status", "--porcelain=v1", "--", "wire/fari5app/assess")
	expectedHead := strings.TrimSpace(gitOutput(t, repoRoot, "rev-parse", "HEAD"))

	m, err := Assess(Options{
		RootPath: repoRoot,
		Target:   ProfileAll,
	})
	if err != nil {
		t.Fatalf("Assess(repository) failed: %v", err)
	}

	afterStatus := gitOutput(t, repoRoot, "status", "--porcelain=v1", "--", "wire/fari5app/assess")
	if beforeStatus != afterStatus {
		t.Fatalf("assess modified target repository!\nbefore:\n%s\nafter:\n%s", beforeStatus, afterStatus)
	}

	if len(m.Repositories) != 1 || m.Repositories[0].HeadSHA != expectedHead {
		t.Fatalf("expected git HEAD %q, got %+v", expectedHead, m.Repositories)
	}
	if m.Summary.Totals.Files < 100 {
		t.Fatalf("expected >=100 tracked files in repository, got %d", m.Summary.Totals.Files)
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

	// Conservation invariant on RemainingHostCodeLines across statuses + overhead.
	app := m.Summary.AppProfile
	appSum := app.EligibleLines + app.BlockedLines + app.NativeHostLines + app.UnknownLines + app.NonSymbolOverheadLines
	if appSum != m.Summary.Adoption.RemainingHostCodeLines {
		t.Fatalf("app line conservation broken: %d != hw_prod %d", appSum, m.Summary.Adoption.RemainingHostCodeLines)
	}
	f50 := m.Summary.Fari50Baseline
	f50Sum := f50.EligibleLines + f50.BlockedLines + f50.NativeHostLines + f50.UnknownLines + f50.NonSymbolOverheadLines
	if f50Sum != m.Summary.Adoption.RemainingHostCodeLines {
		t.Fatalf("fari50 line conservation broken: %d != hw_prod %d", f50Sum, m.Summary.Adoption.RemainingHostCodeLines)
	}
	if m.Summary.Adoption.NewFariUniqueLines > m.Summary.Adoption.NewFariLines {
		t.Fatalf("NewFariUniqueLines (%d) > NewFariLines (%d)",
			m.Summary.Adoption.NewFariUniqueLines, m.Summary.Adoption.NewFariLines)
	}
	if m.Summary.Adoption.AdoptionScorePct != 0 {
		t.Fatalf("expected 0.00%% AdoptionScorePct without validated evidence pins, got %.2f%%",
			m.Summary.Adoption.AdoptionScorePct)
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

func shaHexStr(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestMultiRepoFixtureDuplicatesOverlapEvidenceAndDenominators(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()

	initGitRepo := func(name string) string {
		p := filepath.Join(ws, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		runCmd(t, p, "git", "init")
		runCmd(t, p, "git", "config", "user.email", "test@example.com")
		runCmd(t, p, "git", "config", "user.name", "Test")
		return p
	}

	sharedFari := "fari 5\nexport application shared_rule\nexport pure fn ok(x: Int64) -> Int64\nx + 1\nend\n"
	sharedGo := "package shared\n\nfunc PureShared(x uint64) uint64 {\n\treturn x / 2\n}\n"
	liveAlphaFari := "fari 5\nexport application alpha_live\nexport pure fn score(x: Int64) -> Int64\nx + 2\nend\n"
	compBetaFari := "fari 5\nexport application beta_comp\nexport pure fn check(x: Int64) -> Bool\nx > 0\nend\n"

	// Repo 1: repo-alpha (with linked worktree repo-alpha-wt that must be excluded)
	alpha := initGitRepo("repo-alpha")
	writeTestFile(t, filepath.Join(alpha, "shared.fari"), sharedFari)
	writeTestFile(t, filepath.Join(alpha, "live.fari"), liveAlphaFari)
	writeTestFile(t, filepath.Join(alpha, "live_gen.go"), "// Code generated by faric from Fari source 5.0.0. DO NOT EDIT.\npackage alpha\n")
	writeTestFile(t, filepath.Join(alpha, "shared_pure.go"), sharedGo)
	// Overlapping blockers + pointer/unknown/host constructs inside Go file:
	writeTestFile(t, filepath.Join(alpha, "logic.go"), `package alpha

import (
	"fmt"
	"os"
	"strings"
)

func OverlapCandidate(items []string) uint64 {
	var total uint64
	for _, it := range items {
		norm := strings.ToLower(it)
		if strings.Contains(norm, "ok") {
			total = total + 1
		}
	}
	return total
}

func PointerBlocked(p *uint64) uint64 {
	return *p + 1
}

func UnknownExternal(x string) string {
	return fmt.Sprintf("v=%s", x)
}

func HostRead(p string) ([]byte, error) {
	return os.ReadFile(p)
}
`)
	// Excluded files: tests, demos, examples, docs HTML, protobuf generated
	writeTestFile(t, filepath.Join(alpha, "logic_test.go"), "package alpha\nfunc TestX() {}\n")
	writeTestFile(t, filepath.Join(alpha, "demo", "demo.go"), "package demo\nfunc RunDemo() uint64 { return 1 }\n")
	writeTestFile(t, filepath.Join(alpha, "examples", "sample.fari"), "fari 5\nexport application ex\n")
	writeTestFile(t, filepath.Join(alpha, "docs", "guide.html"), "<html><body><table><tr><td>Doc</td></tr></table></body></html>\n")
	writeTestFile(t, filepath.Join(alpha, "proto.pb.go"), "package alpha\nfunc Pb() {}\n")
	// Unsupported language in prod -> must stay Unknown/Unassessed
	writeTestFile(t, filepath.Join(alpha, "native.rs"), "pub fn kernel(x: u64) -> u64 { x }\n")
	runCmd(t, alpha, "git", "add", ".")
	runCmd(t, alpha, "git", "commit", "-m", "init alpha")

	// Linked worktree sharing git-common-dir with repo-alpha -> excluded completely
	wt := filepath.Join(ws, "repo-alpha-wt")
	runCmd(t, alpha, "git", "worktree", "add", "-b", "wt", wt)

	// Repo 2: repo-beta (duplicates shared.fari and shared_pure.go, plus its own compiled.fari)
	beta := initGitRepo("repo-beta")
	writeTestFile(t, filepath.Join(beta, "shared.fari"), sharedFari)
	writeTestFile(t, filepath.Join(beta, "shared_pure.go"), sharedGo)
	writeTestFile(t, filepath.Join(beta, "compiled.fari"), compBetaFari)
	runCmd(t, beta, "git", "add", ".")
	runCmd(t, beta, "git", "commit", "-m", "init beta")

	// Repo 3: private repo-priv
	priv := initGitRepo("repo-priv")
	writeTestFile(t, filepath.Join(priv, "priv.go"), "package priv\nfunc P(x uint64) uint64 { return x / 2 }\n")
	runCmd(t, priv, "git", "add", ".")
	runCmd(t, priv, "git", "commit", "-m", "init priv")

	validTrace := strings.Repeat("c", 64)
	staleSHA := strings.Repeat("d", 64)

	m, err := Assess(Options{
		RootPath:      ws,
		WorkspaceMode: true,
		PrivateRepos:  []string{"repo-priv"},
		EvidencePins: []EvidencePin{
			// Valid live-replacement on repo-alpha/live.fari
			{Repo: "repo-alpha", Path: "live.fari", Level: EvidenceLiveReplacement, NativeLinesRetired: 12, SourceSHA256: shaHexStr(liveAlphaFari), TraceDigest: validTrace},
			// Valid compiles on repo-beta/compiled.fari (must NOT advance adoption score!)
			{Repo: "repo-beta", Path: "compiled.fari", Level: EvidenceCompiles, SourceSHA256: shaHexStr(compBetaFari)},
			// Valid live-replacement on both copies of duplicate shared.fari -> raw=2x, unique=1x!
			{Repo: "repo-alpha", Path: "shared.fari", Level: EvidenceLiveReplacement, NativeLinesRetired: 10, SourceSHA256: shaHexStr(sharedFari), TraceDigest: validTrace},
			{Repo: "repo-beta", Path: "shared.fari", Level: EvidenceLiveReplacement, NativeLinesRetired: 10, SourceSHA256: shaHexStr(sharedFari), TraceDigest: validTrace},
			// False / stale pins that MUST all be rejected:
			{Path: "shared.fari", Level: EvidenceCompiles, SourceSHA256: shaHexStr(sharedFari)},                                                                                                            // ambiguous across repos
			{Repo: "repo-alpha", Path: "live.fari", Level: EvidenceLiveReplacement, NativeLinesRetired: 99, SourceSHA256: staleSHA, TraceDigest: validTrace},                                               // stale sha
			{Repo: "repo-beta", Path: "compiled.fari", Level: EvidenceReplayEquivalent, SourceSHA256: shaHexStr(compBetaFari), TraceDigest: strings.Repeat("0", 64)},                                       // zero trace digest
			{Repo: "repo-beta", Path: "compiled.fari", Level: EvidenceCompiles, NativeLinesRetired: 5, SourceSHA256: shaHexStr(compBetaFari)},                                                              // retired lines on non-live
			{Repo: "repo-alpha", Path: "examples/sample.fari", Level: EvidenceLiveReplacement, NativeLinesRetired: 5, SourceSHA256: shaHexStr("fari 5\nexport application ex\n"), TraceDigest: validTrace}, // non-prod fari
			{Repo: "repo-alpha", Path: "logic_test.go", Level: EvidenceCompiles, SourceSHA256: shaHexStr("package alpha\nfunc TestX() {}\n")},                                                              // test file
			{Repo: "repo-alpha", Path: "logic.go", Symbol: "HostRead", Level: EvidenceCompiles, SourceSHA256: "dead"},                                                                                      // invalid sha / ineligible
			{Repo: "repo-alpha", Path: "logic.go", Level: EvidenceLiveReplacement, NativeLinesRetired: 10, SourceSHA256: "bad", TraceDigest: validTrace},                                                   // hw_prod live rejection
		},
	})
	if err != nil {
		t.Fatalf("Assess multi-repo fixture failed: %v", err)
	}

	// 1. Duplicate worktree excluded
	if len(m.ExcludedWorktrees) != 1 || m.ExcludedWorktrees[0].Repo != "repo-alpha-wt" {
		t.Fatalf("expected repo-alpha-wt excluded, got %+v", m.ExcludedWorktrees)
	}
	// 2. Rejected pins recorded without corrupting counters
	if len(m.RejectedEvidence) != 8 {
		t.Fatalf("expected 8 rejected evidence pins, got %d: %+v", len(m.RejectedEvidence), m.RejectedEvidence)
	}

	a := m.Summary.Adoption
	// Authored prod .fari: shared(5L)*2 + live(5L) + compiled(5L) = 20 raw, 15 unique (shared counted once!).
	// examples/sample.fari MUST NOT be included in NewFariLines OR NewFariUniqueLines!
	if a.NewFariLines != 20 || a.NewFariUniqueLines != 15 {
		t.Fatalf("expected NewFariLines=20 NewFariUniqueLines=15, got %d / %d", a.NewFariLines, a.NewFariUniqueLines)
	}
	// Attested live: shared(5L)*2 + live(5L) = 15 raw, 10 unique; compiled.fari stays non-live!
	if a.AttestedLiveFariLines != 15 || a.AttestedLiveFariUniqueLines != 10 {
		t.Fatalf("expected AttestedLiveFariLines=15 unique=10, got %d / %d", a.AttestedLiveFariLines, a.AttestedLiveFariUniqueLines)
	}
	// Retired native lines (attested): 12 + 10 + 10 = 32 raw; 12 + 10 = 22 unique!
	if a.AttestedNativeLinesRetired != 32 || a.AttestedNativeLinesRetiredUnique != 22 {
		t.Fatalf("expected AttestedNativeLinesRetired=32 unique=22, got %d / %d", a.AttestedNativeLinesRetired, a.AttestedNativeLinesRetiredUnique)
	}
	if a.TotalMaintainedSizeLines != a.NewFariLines+a.RemainingHostCodeLines {
		t.Fatalf("TotalMaintainedSizeLines mismatch: %d != %d + %d", a.TotalMaintainedSizeLines, a.NewFariLines, a.RemainingHostCodeLines)
	}

	// 3. Check symbol classifications inside logic.go + native.rs + excluded paths
	var logicFA, rustFA, docHTMLFA, demoFA *FileAssessment
	for i := range m.Files {
		fa := &m.Files[i]
		if fa.Repo != "repo-alpha" {
			continue
		}
		switch fa.Path {
		case "logic.go":
			logicFA = fa
		case "native.rs":
			rustFA = fa
		case "docs/guide.html":
			docHTMLFA = fa
		case "demo/demo.go":
			demoFA = fa
		}
	}
	if docHTMLFA == nil || docHTMLFA.Category != CatDocsAndMeta {
		t.Fatalf("expected docs/guide.html in CatDocsAndMeta, got %+v", docHTMLFA)
	}
	if demoFA == nil || demoFA.Category != CatHandwrittenCodeTest {
		t.Fatalf("expected demo/demo.go excluded in CatHandwrittenCodeTest, got %+v", demoFA)
	}
	if rustFA == nil || rustFA.UnknownLines != rustFA.Lines || rustFA.AppProfileEligibleLines != 0 {
		t.Fatalf("expected native.rs unassessed as UnknownLines=%d, got %+v", rustFA.Lines, rustFA)
	}
	syms := symByName(logicFA.Symbols)
	if syms["OverlapCandidate"].AppProfileStatus != StatusEligible || syms["OverlapCandidate"].OverlapDedupedLinesFari50 == 0 {
		t.Fatalf("expected OverlapCandidate eligible in AppProfile with >0 overlap dedup, got %+v", syms["OverlapCandidate"])
	}
	if syms["PointerBlocked"].AppProfileStatus != StatusBlocked {
		t.Fatalf("expected PointerBlocked StatusBlocked in AppProfile, got %+v", syms["PointerBlocked"])
	}
	if syms["UnknownExternal"].AppProfileStatus != StatusBlocked && syms["UnknownExternal"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected UnknownExternal blocked/unknown (not eligible!), got %+v", syms["UnknownExternal"])
	}
	if syms["HostRead"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected HostRead StatusNativeHost, got %+v", syms["HostRead"])
	}

	// 4. Verify overlapping dedup invariant & line conservation
	app := m.Summary.AppProfile
	if app.DedupBlockedLines > app.RawBlockerLines {
		t.Fatalf("App DedupBlockedLines (%d) > RawBlockerLines (%d)", app.DedupBlockedLines, app.RawBlockerLines)
	}
	if app.EligibleLines+app.BlockedLines+app.NativeHostLines+app.UnknownLines+app.NonSymbolOverheadLines != a.RemainingHostCodeLines {
		t.Fatalf("line conservation failed: %+v vs hw_prod=%d", app, a.RemainingHostCodeLines)
	}
	// Candidate eligible deduplicates shared_pure.go (3 eligible symbol lines in PureShared * 2 copies -> unique subtracts 3L)
	if app.EligibleUniqueLines != app.EligibleLines-3 {
		t.Fatalf("expected EligibleUniqueLines (%d) == EligibleLines (%d) - 3 for duplicate shared_pure.go",
			app.EligibleUniqueLines, app.EligibleLines)
	}

	// 5. Distinct metrics in Markdown (attested, not proven)
	md := FormatMarkdown(m)
	for _, want := range []string{
		"Live-Replacement Adoption Score (Attested)",
		"Actual Authored Production Fari Share",
		"Static Candidate Eligible Upper Bound",
		"Native Lines Retired (Attested Raw / SHA-256 Unique)",
		"Rejected / Unverified Evidence Pins",
		"stale_source_sha256",
		"ambiguous_path_across_repos",
		"Unknown / Unassessed Prod Code",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "(Proven)") || strings.Contains(md, "Proven Coverage") || strings.Contains(md, "(Validated Raw") {
		t.Fatalf("markdown must label externally asserted pins as attested, not proven/validated:\n%s", md)
	}
}

func TestNoFalse5989InflationAndUnknownSeparation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Regression test reproducing the patterns that inflated the prior 59.89% claim:
	// 1) Sibling _gen.go without EvidencePin must NOT become live-replacement.
	// 2) Go pointers (*T), interfaces (any/interface{}), and unmodeled external imports
	//    must NOT be reported as P1-P7 AppProfile eligible.
	// 3) examples/ Go code and docs/*.html must NOT enter hw_prod.
	writeTestFile(t, filepath.Join(dir, "policy.fari"), "fari 5\nexport application pol\nexport pure fn ok(x: Int64) -> Int64\nx\nend\n")
	writeTestFile(t, filepath.Join(dir, "policy_gen.go"), "// Code generated by faric from Fari source 5.0.0. DO NOT EDIT.\npackage pol\n")
	writeTestFile(t, filepath.Join(dir, "compiler_like.go"), `package comp

import "go/ast"

type NodeState struct {
	Root *ast.File
	Meta any
}

func WalkAST(n ast.Node, out *[]string) int {
	if n == nil {
		return 0
	}
	return len(*out)
}
`)
	writeTestFile(t, filepath.Join(dir, "examples", "sample.go"), "package main\nfunc Sample(x uint64) uint64 { return x / 2 }\n")
	writeTestFile(t, filepath.Join(dir, "docs", "spec.html"), "<html><table><tr><td>Spec</td></tr></table></html>\n")

	m, err := Assess(Options{RootPath: dir})
	if err != nil {
		t.Fatal(err)
	}
	a := m.Summary.Adoption
	if a.AdoptionScorePct != 0 || a.AttestedLiveFariLines != 0 {
		t.Fatalf("expected 0%% attested live adoption without explicit pin, got %+v", a)
	}
	if a.AuthoredFariProdSharePct == 0 {
		t.Fatalf("expected non-zero authored Fari prod share for policy.fari")
	}
	if m.Summary.AppProfile.EligibleLines != 0 {
		t.Fatalf("expected 0 candidate eligible lines for pointer/interface/external-AST compiler_like.go + excluded examples/docs, got %d (files=%+v)",
			m.Summary.AppProfile.EligibleLines, m.Files)
	}
	if a.EligibleUpperBoundAppPct != a.AuthoredFariProdSharePct {
		t.Fatalf("when 0 hw_prod lines are candidate-eligible, upper bound (%.2f) must equal authored share (%.2f)",
			a.EligibleUpperBoundAppPct, a.AuthoredFariProdSharePct)
	}
}

func TestReview94GoReceiversLocalTypesPythonStdlibAndTargetValidation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Item 4: invalid TargetProfile must fail closed in Assess.
	if _, err := Assess(Options{RootPath: dir, Target: TargetProfile("bogus")}); err == nil {
		t.Fatalf("expected Assess to reject invalid TargetProfile %q", "bogus")
	}

	// Item 1 & Item 2: Go pointer/external/generic receivers & local body types (ValueSpec, TypeSpec, CompositeLit, make, new, FuncLit, conversion).
	writeTestFile(t, filepath.Join(dir, "recv_and_body.go"), `package sample

import "go/ast"

type State struct {
	N uint64
}

type Box[T uint64] struct {
	V T
}

func (s *State) StepPtr(n uint64) uint64 {
	return n / 2
}

func (s State) StepVal(n uint64) uint64 {
	return n / 2
}

func (f *ast.File) NodeCount() uint64 {
	return 1
}

func (b Box[T]) GetVal() uint64 {
	return 1
}

func LocalAnySlice() uint64 {
	var xs []any
	_ = xs
	return 1
}

func LocalEmptyInterface() uint64 {
	var x interface{}
	_ = x
	return 1
}

func LocalMakeAny() uint64 {
	xs := make([]any, 0)
	_ = xs
	return 1
}

func LocalNewPtr() uint64 {
	p := new(State)
	_ = p
	return 1
}

func LocalCompositeAny() uint64 {
	xs := []any{}
	_ = xs
	return 1
}

func LocalFloatVar() uint64 {
	var f float64
	_ = f
	return 1
}

func LocalTypeDecl() uint64 {
	type inner struct {
		v any
	}
	var x inner
	_ = x
	return 1
}

func LocalFuncLitAny() uint64 {
	fn := func(v any) uint64 { return 1 }
	_ = fn
	return 1
}

func LocalTypeConvAny() uint64 {
	v := (interface{})(uint64(1))
	_ = v
	return 1
}
`)

	// Item 3: Python stdlib PhaseP1 blockers (json, collections, itertools, functools, decimal, datetime/time),
	// dead `re.` branch (`from re import match` and `import re as rx`), host modules (`logging`, `ctypes`, `threading`),
	// word-boundary safety (`pos(` must not match `os`), and `<module>` skip guard on test/generated Python.
	writeTestFile(t, filepath.Join(dir, "py_stdlib.py"), `import json
import collections
import decimal
import datetime
import logging
import os
from re import match

def pure_pos(x):
    return pos(x)

def decode_cfg(raw: str):
    return json.loads(raw)

def count_items(xs):
    return collections.deque(xs)

def exact_price(s):
    return decimal.Decimal(s)

def add_delta(d):
    return datetime.timedelta(seconds=d)

def check_regex(s):
    return match("^[a-z]+$", s)

def emit_log(msg):
    logging.info(msg)
`)
	// Module-level generated & test Python files with no def/class (`len(blocks) == 0`) must skip blocker scan.
	writeTestFile(t, filepath.Join(dir, "gen_mod.py"), "# Code generated by faric from Fari source 5.0.0. DO NOT EDIT.\nX = json.loads('{}')\n")
	writeTestFile(t, filepath.Join(dir, "test_mod.py"), "import os\nX = os.getenv('K')\n")

	m, err := Assess(Options{RootPath: dir, Target: ProfileAll})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}

	byPath := map[string]FileAssessment{}
	for _, f := range m.Files {
		byPath[f.Path] = f
	}

	// Verify Item 1 & Item 2 (Go)
	goSyms := symByName(byPath["recv_and_body.go"].Symbols)
	assertGo := func(name string, wantF50, wantApp SymbolStatus, wantTag string) {
		t.Helper()
		s, ok := goSyms[name]
		if !ok {
			t.Fatalf("missing Go symbol %s in %+v", name, byPath["recv_and_body.go"].Symbols)
		}
		if s.Fari50Status != wantF50 || s.AppProfileStatus != wantApp {
			t.Fatalf("Go symbol %s: got (f50=%s, app=%s), want (f50=%s, app=%s); blockers=%+v",
				name, s.Fari50Status, s.AppProfileStatus, wantF50, wantApp, s.BlockerSpans)
		}
		if wantTag != "" {
			found := false
			for _, b := range s.BlockerSpans {
				if b.Tag == wantTag {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("Go symbol %s missing blocker tag %q; got %+v", name, wantTag, s.BlockerSpans)
			}
		}
	}
	assertGo("(*State).StepPtr", StatusBlocked, StatusBlocked, "f5_0_pointers")
	assertGo("(State).StepVal", StatusEligible, StatusEligible, "")
	assertGo("(*ast.File).NodeCount", StatusUnknown, StatusUnknown, "unknown_external_dep")
	assertGo("(Box).GetVal", StatusBlocked, StatusBlocked, "app_unsupported_go_generics")
	assertGo("LocalAnySlice", StatusBlocked, StatusBlocked, "f5_0_dynamic_interface")
	assertGo("LocalEmptyInterface", StatusBlocked, StatusBlocked, "f5_0_dynamic_interface")
	assertGo("LocalMakeAny", StatusBlocked, StatusBlocked, "f5_0_dynamic_interface")
	assertGo("LocalNewPtr", StatusBlocked, StatusBlocked, "f5_0_pointers")
	assertGo("LocalCompositeAny", StatusBlocked, StatusBlocked, "f5_0_dynamic_interface")
	assertGo("LocalFloatVar", StatusBlocked, StatusEligible, "f5_0_floats")
	assertGo("LocalTypeDecl", StatusBlocked, StatusBlocked, "f5_0_dynamic_interface")
	assertGo("LocalFuncLitAny", StatusBlocked, StatusBlocked, "f5_0_dynamic_interface")
	assertGo("LocalTypeConvAny", StatusBlocked, StatusBlocked, "f5_0_dynamic_interface")

	// Verify Item 3 (Python)
	pySyms := symByName(byPath["py_stdlib.py"].Symbols)
	assertPy := func(name string, wantF50, wantApp SymbolStatus, wantPhase Phase, wantTag string) {
		t.Helper()
		s, ok := pySyms[name]
		if !ok {
			t.Fatalf("missing Python symbol %s in %+v", name, byPath["py_stdlib.py"].Symbols)
		}
		if s.Fari50Status != wantF50 || s.AppProfileStatus != wantApp || (wantPhase != "" && s.ResolvedInPhase != wantPhase) {
			t.Fatalf("Python symbol %s: got (f50=%s, app=%s, phase=%s), want (f50=%s, app=%s, phase=%s); blockers=%+v",
				name, s.Fari50Status, s.AppProfileStatus, s.ResolvedInPhase, wantF50, wantApp, wantPhase, s.BlockerSpans)
		}
		if wantTag != "" {
			found := false
			for _, b := range s.BlockerSpans {
				if b.Tag == wantTag {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("Python symbol %s missing blocker tag %q; got %+v", name, wantTag, s.BlockerSpans)
			}
		}
	}
	assertPy("pure_pos", StatusEligible, StatusEligible, PhaseBaseline, "")
	assertPy("decode_cfg", StatusBlocked, StatusEligible, PhaseP1, "p1_json_codec")
	assertPy("count_items", StatusBlocked, StatusEligible, PhaseP1, "f5_0_runtime_collections")
	assertPy("exact_price", StatusBlocked, StatusEligible, PhaseP1, "p1_fixed_point")
	assertPy("add_delta", StatusBlocked, StatusEligible, PhaseP1, "p1_time_units")
	assertPy("check_regex", StatusBlocked, StatusEligible, PhaseP1, "f5_0_regex")
	assertPy("emit_log", StatusNativeHost, StatusNativeHost, PhaseNativeHost, "host_logging")

	// Verify `<module>` skip guard on generated and test Python files.
	for _, p := range []string{"gen_mod.py", "test_mod.py"} {
		fa := byPath[p]
		if len(fa.Symbols) != 1 || fa.Symbols[0].Name != "<module>" {
			t.Fatalf("expected single <module> symbol for %s, got %+v", p, fa.Symbols)
		}
		if len(fa.Symbols[0].BlockerSpans) != 0 {
			t.Fatalf("expected blocker scan skipped for non-prod <module> %s, got blockers=%+v", p, fa.Symbols[0].BlockerSpans)
		}
	}
}

func TestHybridFaricAppAndJSMarkers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Hybrid `/* BEGIN faric app ...` file with top-level functions in both regions.
	writeTestFile(t, filepath.Join(dir, "hybrid_app.js"), `/* BEGIN faric app -experimental-app -profile js -global __demoPolicy demo_policy.fari */
export function genAppFn(a, b) {
  return checked_add(a, b);
}
/* END faric app */

export function authoredPure(a, b) {
  return checked_add(a, b);
}

export function authoredRaw(x, y) {
  return x + y;
}
`)

	// 2. Hybrid IIFE-wrapped `/* BEGIN faric app ...` file matching nectere/internal/server/assets/js/*.js.
	writeTestFile(t, filepath.Join(dir, "iife_app.js"), `/* BEGIN faric app -experimental-app -profile js -global __nectereStorePolicy 00_store_policy.fari */
// Source SHA256: 0000000000000000000000000000000000000000000000000000000000000000
(function (globalScope) {
  'use strict';
  globalScope.__nectereStorePolicy = { ok: true };
})(typeof globalThis !== 'undefined' ? globalThis : this);
/* END faric app */
(function (root) {
  'use strict';
  root.__nectere = root.__nectere || {};
})(typeof window !== 'undefined' ? window : globalThis);
`)

	// 3. Hybrid IIFE-wrapped `/* BEGIN faric js ...` file with native browser DOM access.
	writeTestFile(t, filepath.Join(dir, "iife_js.js"), `/* BEGIN faric js -format iife -global __nectereHandoffsPolicy 01_handoffs_policy.fari */
// Code generated by faric from Fari source 4. DO NOT EDIT.
(function (globalScope) {
  'use strict';
  globalScope.__nectereHandoffsPolicy = { ok: true };
})(typeof globalThis !== 'undefined' ? globalThis : this);
/* END faric js */
(function (root) {
  'use strict';
  if (typeof window !== 'undefined' && window.document) { root.__nectere = root.__nectere || {}; }
})(typeof window !== 'undefined' ? window : globalThis);
`)

	// 4. Pure generated `/* BEGIN faric app ...` file with only trailing blank lines.
	writeTestFile(t, filepath.Join(dir, "pure_app.js"), `/* BEGIN faric app -experimental-app -profile js -global __purePolicy pure_policy.fari */
// Source SHA256: 1111111111111111111111111111111111111111111111111111111111111111
(function (globalScope) {
  globalScope.__purePolicy = {};
})(globalThis);
/* END faric app */

`)

	// 5. Authored preamble followed by `/* BEGIN faric app ...` block within header scan window.
	writeTestFile(t, filepath.Join(dir, "authored_before_app.js"), `export function preamblePure(a, b) {
  return checked_add(a, b);
}
/* BEGIN faric app -experimental-app -profile js -global __midPolicy mid.fari */
export function midGen(a, b) {
  return a + b;
}
/* END faric app */
`)

	m, err := Assess(Options{RootPath: dir, Target: ProfileAll})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	byPath := map[string]FileAssessment{}
	for _, f := range m.Files {
		byPath[f.Path] = f
	}

	ha := byPath["hybrid_app.js"]
	if ha.Category != CatFariGenerated || ha.GeneratorMarker != "faric_app_iife_block_hybrid" {
		t.Fatalf("hybrid_app.js: got cat=%s marker=%q, want fari_generated/faric_app_iife_block_hybrid", ha.Category, ha.GeneratorMarker)
	}
	if !ha.HasMixedRegions || len(ha.MixedRegions) != 2 {
		t.Fatalf("hybrid_app.js: expected 2 mixed regions, got hasMixed=%v regions=%+v", ha.HasMixedRegions, ha.MixedRegions)
	}
	if ha.MixedRegions[0].Kind != "generated" || ha.MixedRegions[0].StartLine != 1 || ha.MixedRegions[0].EndLine != 5 ||
		ha.MixedRegions[1].Kind != "authored" || ha.MixedRegions[1].StartLine != 6 || ha.MixedRegions[1].EndLine != 13 {
		t.Fatalf("hybrid_app.js unexpected mixed regions: %+v", ha.MixedRegions)
	}
	haSyms := symByName(ha.Symbols)
	if haSyms["genAppFn"].Fari50Status != StatusGenerated || haSyms["genAppFn"].AppProfileStatus != StatusGenerated {
		t.Fatalf("expected genAppFn StatusGenerated, got %+v", haSyms["genAppFn"])
	}
	if haSyms["authoredPure"].Fari50Status != StatusEligible || haSyms["authoredPure"].AppProfileStatus != StatusEligible {
		t.Fatalf("expected authoredPure re-attributed StatusEligible, got %+v", haSyms["authoredPure"])
	}
	if haSyms["authoredRaw"].Fari50Status != StatusBlocked || haSyms["authoredRaw"].AppProfileStatus != StatusEligible || haSyms["authoredRaw"].ResolvedInPhase != PhaseP1 {
		t.Fatalf("expected authoredRaw re-attributed PhaseP1/Eligible, got %+v", haSyms["authoredRaw"])
	}

	ia := byPath["iife_app.js"]
	if ia.Category != CatFariGenerated || ia.GeneratorMarker != "faric_app_iife_block_hybrid" || !ia.HasMixedRegions {
		t.Fatalf("iife_app.js unexpected classification: cat=%s marker=%q mixed=%v", ia.Category, ia.GeneratorMarker, ia.HasMixedRegions)
	}
	if len(ia.MixedRegions) != 2 ||
		ia.MixedRegions[0].Kind != "generated" || ia.MixedRegions[0].StartLine != 1 || ia.MixedRegions[0].EndLine != 7 ||
		ia.MixedRegions[1].Kind != "authored" || ia.MixedRegions[1].StartLine != 8 || ia.MixedRegions[1].EndLine != 11 {
		t.Fatalf("iife_app.js unexpected mixed regions: %+v", ia.MixedRegions)
	}
	iaSyms := symByName(ia.Symbols)
	if iaSyms["<generated>"].AppProfileStatus != StatusGenerated || iaSyms["<generated>"].StartLine != 1 || iaSyms["<generated>"].EndLine != 7 {
		t.Fatalf("iife_app.js expected <generated> 1..7 StatusGenerated, got %+v", iaSyms["<generated>"])
	}
	if iaSyms["<module>"].AppProfileStatus != StatusEligible || iaSyms["<module>"].StartLine != 8 || iaSyms["<module>"].EndLine != 11 {
		t.Fatalf("iife_app.js expected authored IIFE <module> 8..11 StatusEligible, got %+v", iaSyms["<module>"])
	}

	ij := byPath["iife_js.js"]
	if ij.Category != CatFariGenerated || ij.GeneratorMarker != "faric_js_iife_block_hybrid" || !ij.HasMixedRegions {
		t.Fatalf("iife_js.js unexpected classification: cat=%s marker=%q mixed=%v", ij.Category, ij.GeneratorMarker, ij.HasMixedRegions)
	}
	if len(ij.MixedRegions) != 2 ||
		ij.MixedRegions[0].Kind != "generated" || ij.MixedRegions[0].StartLine != 1 || ij.MixedRegions[0].EndLine != 7 ||
		ij.MixedRegions[1].Kind != "authored" || ij.MixedRegions[1].StartLine != 8 || ij.MixedRegions[1].EndLine != 11 {
		t.Fatalf("iife_js.js unexpected mixed regions: %+v", ij.MixedRegions)
	}
	ijSyms := symByName(ij.Symbols)
	if ijSyms["<generated>"].AppProfileStatus != StatusGenerated || ijSyms["<generated>"].StartLine != 1 || ijSyms["<generated>"].EndLine != 7 {
		t.Fatalf("iife_js.js expected <generated> 1..7 StatusGenerated, got %+v", ijSyms["<generated>"])
	}
	if ijSyms["<module>"].AppProfileStatus != StatusNativeHost || ijSyms["<module>"].StartLine != 8 || ijSyms["<module>"].EndLine != 11 {
		t.Fatalf("iife_js.js expected authored IIFE <module> 8..11 StatusNativeHost, got %+v", ijSyms["<module>"])
	}

	pa := byPath["pure_app.js"]
	if pa.Category != CatFariGenerated || pa.GeneratorMarker != "faric_app_iife_block_hybrid" || pa.HasMixedRegions {
		t.Fatalf("pure_app.js: expected non-mixed fari_generated, got cat=%s marker=%q mixed=%v regs=%+v", pa.Category, pa.GeneratorMarker, pa.HasMixedRegions, pa.MixedRegions)
	}

	ab := byPath["authored_before_app.js"]
	if ab.Category != CatFariGenerated || !ab.HasMixedRegions || len(ab.MixedRegions) != 2 {
		t.Fatalf("authored_before_app.js unexpected classification: cat=%s mixed=%v regs=%+v", ab.Category, ab.HasMixedRegions, ab.MixedRegions)
	}
	if ab.MixedRegions[0].Kind != "authored" || ab.MixedRegions[0].StartLine != 1 || ab.MixedRegions[0].EndLine != 3 ||
		ab.MixedRegions[1].Kind != "generated" || ab.MixedRegions[1].StartLine != 4 || ab.MixedRegions[1].EndLine != 8 {
		t.Fatalf("authored_before_app.js unexpected mixed regions: %+v", ab.MixedRegions)
	}
	abSyms := symByName(ab.Symbols)
	if abSyms["preamblePure"].AppProfileStatus != StatusEligible || abSyms["midGen"].AppProfileStatus != StatusGenerated {
		t.Fatalf("authored_before_app.js unexpected symbol attribution: %+v", abSyms)
	}

	if got := len(m.Summary.MixedRegionFiles); got != 4 {
		t.Fatalf("expected 4 mixed region files, got %d (%+v)", got, m.Summary.MixedRegionFiles)
	}
	if got := m.Summary.ByCategory[CatFariGenerated]; got.Files != 5 || got.Lines != 31 {
		t.Fatalf("expected CatFariGenerated Files=5 Lines=31, got %+v", got)
	}
	if got := m.Summary.ByCategory[CatHandwrittenCodeProd]; got.Files != 0 || got.Lines != 19 {
		t.Fatalf("expected CatHandwrittenCodeProd Files=0 Lines=19, got %+v", got)
	}
	if m.Summary.Adoption.RemainingHostCodeLines != 19 || m.Summary.Adoption.RemainingHostCodeUniqueLines != 19 ||
		m.Summary.Adoption.FariGeneratedLines != 31 || m.Summary.Adoption.TotalMaintainedSizeLines != 19 {
		t.Fatalf("unexpected mixed-region adoption totals: %+v", m.Summary.Adoption)
	}
	var catLineSum, catNBSum int
	var catByteSum int64
	for _, cs := range m.Summary.ByCategory {
		catLineSum += cs.Lines
		catNBSum += cs.Nonblank
		catByteSum += cs.Bytes
	}
	if catLineSum != m.Summary.Totals.Lines || catNBSum != m.Summary.Totals.Nonblank || catByteSum != m.Summary.Totals.Bytes {
		t.Fatalf("category totals do not conserve file totals: cat=(%d,%d,%d) total=%+v", catLineSum, catNBSum, catByteSum, m.Summary.Totals)
	}
	if app := m.Summary.AppProfile; app.EligibleLines+app.BlockedLines+app.NativeHostLines+app.UnknownLines+app.NonSymbolOverheadLines != 19 {
		t.Fatalf("AppProfile lines do not sum to RemainingHostCodeLines=19: %+v", app)
	}
	if len(m.Summary.ByLanguage) != 1 || m.Summary.ByLanguage[0].FariGeneratedLines != 31 || m.Summary.ByLanguage[0].ProdLines != 19 {
		t.Fatalf("unexpected ByLanguage split: %+v", m.Summary.ByLanguage)
	}
}

func TestGoPureStdlibAllowlist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "pure_stdlib.go"), `package stdlibpure

import (
	"encoding/binary"
	"encoding/hex"
	"math/bits"
	"unicode/utf8"

	"github.com/example/unmodeled"
)

func HexEncode(b []byte) string {
	return hex.EncodeToString(b)
}

func DecodeU64(b []byte) uint64 {
	return binary.BigEndian.Uint64(b)
}

func CountLeadingZeros(v uint64) uint64 {
	return uint64(bits.LeadingZeros64(v))
}

func ValidUTF8(b []byte) bool {
	return utf8.Valid(b)
}

func BinaryWriteStream(dst []byte, v uint64) error {
	_ = dst
	return binary.Write(nil, binary.BigEndian, v)
}

func BinaryReadStream(v uint64) error {
	_ = v
	return binary.Read(nil, binary.BigEndian, nil)
}

func HexEncoderStream() any {
	return hex.NewEncoder(nil)
}

func HexDecoderStream() any {
	return hex.NewDecoder(nil)
}

func HexDumperStream() any {
	return hex.Dumper(nil)
}

func CallExternal(v uint64) uint64 {
	return unmodeled.Eval(v)
}
`)

	m, err := Assess(Options{RootPath: dir, Target: ProfileAll})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(m.Files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(m.Files))
	}
	syms := symByName(m.Files[0].Symbols)

	for _, name := range []string{"HexEncode", "DecodeU64", "CountLeadingZeros", "ValidUTF8"} {
		s, ok := syms[name]
		if !ok {
			t.Fatalf("missing Go symbol %s", name)
		}
		if s.Fari50Status != StatusEligible || s.AppProfileStatus != StatusEligible || len(s.BlockerSpans) != 0 {
			t.Fatalf("symbol %s should be pure-stdlib eligible with zero blockers, got (f50=%s app=%s blockers=%+v)",
				name, s.Fari50Status, s.AppProfileStatus, s.BlockerSpans)
		}
	}

	for _, name := range []string{"BinaryWriteStream", "BinaryReadStream", "HexEncoderStream", "HexDecoderStream", "HexDumperStream"} {
		s, ok := syms[name]
		if !ok {
			t.Fatalf("missing Go stream symbol %s", name)
		}
		if s.Fari50Status != StatusUnknown || s.AppProfileStatus != StatusUnknown {
			t.Fatalf("stream symbol %s should be StatusUnknown, got (f50=%s app=%s blockers=%+v)",
				name, s.Fari50Status, s.AppProfileStatus, s.BlockerSpans)
		}
		foundIO := false
		for _, b := range s.BlockerSpans {
			if b.Tag == "unknown_io_stream" {
				foundIO = true
				break
			}
		}
		if !foundIO {
			t.Fatalf("stream symbol %s missing unknown_io_stream blocker, got %+v", name, s.BlockerSpans)
		}
	}

	ext, ok := syms["CallExternal"]
	if !ok {
		t.Fatalf("missing Go symbol CallExternal")
	}
	if ext.Fari50Status != StatusUnknown || ext.AppProfileStatus != StatusUnknown {
		t.Fatalf("CallExternal should remain StatusUnknown, got (f50=%s app=%s)", ext.Fari50Status, ext.AppProfileStatus)
	}
	if len(ext.BlockerSpans) != 1 || ext.BlockerSpans[0].Tag != "unknown_external_dep" {
		t.Fatalf("CallExternal should report unknown_external_dep, got %+v", ext.BlockerSpans)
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

func TestAssessSkipsUnstagedDeletedTrackedFile(t *testing.T) {
	dir := t.TempDir()
	runCmd(t, dir, "git", "init", "-q")
	runCmd(t, dir, "git", "config", "user.email", "test@example.com")
	runCmd(t, dir, "git", "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "keep.go"), []byte("package p\n\nfunc Keep() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gone.go"), []byte("package p\n\nfunc Gone() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, dir, "git", "add", "keep.go", "gone.go")
	runCmd(t, dir, "git", "commit", "-q", "-m", "init")
	if err := os.Remove(filepath.Join(dir, "gone.go")); err != nil {
		t.Fatal(err)
	}
	m, err := Assess(Options{RootPath: dir})
	if err != nil {
		t.Fatalf("Assess failed with unstaged deleted tracked file: %v", err)
	}
	for _, f := range m.Files {
		if f.Path == "gone.go" {
			t.Fatalf("deleted file gone.go unexpectedly included in manifest")
		}
	}
}
