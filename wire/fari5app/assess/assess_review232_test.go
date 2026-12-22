package assess

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReview232JSRequireNodeBuiltinsAndDestructuredParams(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "bank_like.cjs"), `'use strict'
const assert = require('node:assert/strict')
const { createHash } = require('node:crypto')
const {
  connect: netConnect,
} = require('node:net')
const os = require('os')
const { format: utilFmt } = require('node:util')
const ext = require('thirdparty-lib')
// const fakeCrypto = require('node:crypto')

const sha = b => createHash('sha256').update(b).digest('hex')

function compile(model, {keep = 850, period = 8, floor = 500000} = {}) {
  assert.equal(model.kind, 'v1')
  const id = createHash('sha256').update(String(keep + period + floor)).digest('hex')
  return id
}

function ledger(items) {
  assert(items.length > 0, 'empty')
  return items.length
}

const arrowDestructured = ({a = 1, b = {}} = {}) => {
  assert(a > 0)
  return a + 1
}

function useNet(port) {
  return netConnect(port)
}

function useOS() {
  return os.cpus()
}

function useUnmodeledNode(v) {
  return utilFmt('%s', v)
}

function useExternalCJS(v) {
  return ext.run(v)
}

function pureWithCommentedFake(v) {
  return fakeCrypto(v)
}

function promote(a, b) {
  return checked_add(a, b)
}

module.exports = { sha, compile, ledger, arrowDestructured, useNet, useOS, useUnmodeledNode, useExternalCJS, pureWithCommentedFake, promote }
`)

	writeTestFile(t, filepath.Join(dir, "esm_multi.mjs"), `import defPkg, {
  helper as h,
} from 'external-esm-pkg'
import { randomBytes } from 'node:crypto'

export function callDef(x) {
  return defPkg(x)
}

export function callNamed(x) {
  return h(x)
}

export function callCrypto(n) {
  return randomBytes(n)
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

	cjs := byPath["bank_like.cjs"]
	syms := symByName(cjs.Symbols)
	assertSym := func(name string, wantApp SymbolStatus, wantTag string) SymbolAssessment {
		t.Helper()
		s, ok := syms[name]
		if !ok {
			t.Fatalf("missing JS symbol %q in %+v", name, cjs.Symbols)
		}
		if s.AppProfileStatus != wantApp {
			t.Fatalf("JS symbol %q: got app=%s, want %s (span=%d..%d, blockers=%+v)",
				name, s.AppProfileStatus, wantApp, s.StartLine, s.EndLine, s.BlockerSpans)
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
				t.Fatalf("JS symbol %q missing tag %q; blockers=%+v", name, wantTag, s.BlockerSpans)
			}
		}
		return s
	}

	assertSym("sha", StatusNativeHost, "host_crypto")
	comp := assertSym("compile", StatusNativeHost, "host_crypto")
	if comp.Lines < 4 {
		t.Fatalf("destructured-param function compile must span its full body, got %d..%d (%d lines)",
			comp.StartLine, comp.EndLine, comp.Lines)
	}
	assertSym("ledger", StatusBlocked, "app_unsupported_exceptions")
	arr := assertSym("arrowDestructured", StatusBlocked, "app_unsupported_exceptions")
	if arr.Lines < 4 {
		t.Fatalf("destructured-param arrow function must span full body, got %d..%d (%d lines)",
			arr.StartLine, arr.EndLine, arr.Lines)
	}
	assertSym("useNet", StatusNativeHost, "host_net_http")
	assertSym("useOS", StatusNativeHost, "host_process_exec")
	assertSym("useUnmodeledNode", StatusUnknown, "unknown_external_dep")
	assertSym("useExternalCJS", StatusUnknown, "unknown_external_dep")
	assertSym("pureWithCommentedFake", StatusEligible, "")
	assertSym("promote", StatusEligible, "")

	esm := symByName(byPath["esm_multi.mjs"].Symbols)
	if esm["callDef"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected ESM default import callDef unknown, got %+v", esm["callDef"])
	}
	if esm["callNamed"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected ESM multiline aliased import callNamed unknown, got %+v", esm["callNamed"])
	}
	if esm["callCrypto"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected ESM node:crypto callCrypto native_host, got %+v", esm["callCrypto"])
	}
}

func TestReview232PythonParenthesizedAndCommaImports(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "imports.py"), `import os, sys
import json, third_party_mod as tpm
from custom_ext import (alpha, beta as b)
from urllib.request import (
    # multiline parenthesized import
    urlopen,
    Request as HttpReq,
)
import math, \
    random

def uses_sys():
    return sys.exit(1)

def uses_os():
    return os.getcwd()

def uses_tpm(x):
    return tpm.transform(x)

def uses_json(raw):
    return json.loads(raw)

def uses_single_paren_a(x):
    return alpha(x)

def uses_single_paren_b(x):
    return b(x)

def uses_multi_paren_url(u):
    return urlopen(u)

def uses_multi_paren_req(u):
    return HttpReq(u)

def uses_backslash_random():
    return random.randint(1, 5)

def pure_fn(a: int, b: int) -> int:
    return a + b
`)

	writeTestFile(t, filepath.Join(dir, "wildcard.py"), `from external_star_pkg import *

def calls_star(x):
    return mystery(x)
`)

	m, err := Assess(Options{RootPath: dir})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	byPath := map[string]FileAssessment{}
	for _, f := range m.Files {
		byPath[f.Path] = f
	}

	syms := symByName(byPath["imports.py"].Symbols)
	check := func(name string, want StatusCheck) {
		t.Helper()
		s, ok := syms[name]
		if !ok {
			t.Fatalf("missing Python symbol %q", name)
		}
		if s.AppProfileStatus != want.app {
			t.Fatalf("Python symbol %q: got app=%s, want %s (blockers=%+v)", name, s.AppProfileStatus, want.app, s.BlockerSpans)
		}
		if want.phase != "" && s.ResolvedInPhase != want.phase {
			t.Fatalf("Python symbol %q: got phase=%s, want %s", name, s.ResolvedInPhase, want.phase)
		}
	}

	check("uses_sys", StatusCheck{app: StatusNativeHost})
	check("uses_os", StatusCheck{app: StatusNativeHost})
	check("uses_tpm", StatusCheck{app: StatusUnknown})
	check("uses_json", StatusCheck{app: StatusEligible, phase: PhaseP1})
	check("uses_single_paren_a", StatusCheck{app: StatusUnknown})
	check("uses_single_paren_b", StatusCheck{app: StatusUnknown})
	check("uses_multi_paren_url", StatusCheck{app: StatusNativeHost})
	check("uses_multi_paren_req", StatusCheck{app: StatusNativeHost})
	check("uses_backslash_random", StatusCheck{app: StatusNativeHost})
	check("pure_fn", StatusCheck{app: StatusEligible, phase: PhaseBaseline})

	starSyms := symByName(byPath["wildcard.py"].Symbols)
	if starSyms["calls_star"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected Python wildcard import symbol unknown, got %+v", starSyms["calls_star"])
	}
}

type StatusCheck struct {
	app   SymbolStatus
	phase Phase
}

func TestReview232GoImportDerivationDotAndUnresolvable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeTestFile(t, filepath.Join(dir, "derived.go"), `package sample

import (
	"math/rand/v2"
	"gopkg.in/yaml.v3"
	"github.com/example/go-foo"
	"github.com/example/go-sqlite3"
	myalias "github.com/example/hyphen-aliased"
)

func UseRandV2() int {
	return rand.IntN(10)
}

func UseYamlV3(b []byte) error {
	return yaml.Unmarshal(b, nil)
}

func UseGoPrefix(x uint64) uint64 {
	return foo.Compute(x)
}

func UseGoSQLite() string {
	return sqlite3.Version()
}

func UseAliasedHyphen(x uint64) uint64 {
	return myalias.Transform(x)
}

func PureHelper(x uint64) uint64 {
	return x / 2
}
`)

	writeTestFile(t, filepath.Join(dir, "unresolvable_hyphen.go"), `package sample

import (
	"os"
	"github.com/example/my-hyphen-pkg"
)

func SeemsPure(x uint64) uint64 {
	return x / 2
}

func HostStillHost(p string) ([]byte, error) {
	return os.ReadFile(p)
}
`)

	writeTestFile(t, filepath.Join(dir, "dot_import.go"), `package sample

import . "example.com/dotpkg"

func UsesDot(x uint64) uint64 {
	return Hidden(x)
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

	dSyms := symByName(byPath["derived.go"].Symbols)
	if dSyms["UseRandV2"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected math/rand/v2 UseRandV2 native_host, got %+v", dSyms["UseRandV2"])
	}
	if dSyms["UseYamlV3"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected gopkg.in/yaml.v3 UseYamlV3 unknown, got %+v", dSyms["UseYamlV3"])
	}
	if dSyms["UseGoPrefix"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected go-foo UseGoPrefix unknown, got %+v", dSyms["UseGoPrefix"])
	}
	if dSyms["UseGoSQLite"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected go-sqlite3 UseGoSQLite native_host, got %+v", dSyms["UseGoSQLite"])
	}
	if dSyms["UseAliasedHyphen"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected aliased hyphen UseAliasedHyphen unknown, got %+v", dSyms["UseAliasedHyphen"])
	}
	if dSyms["PureHelper"].AppProfileStatus != StatusEligible {
		t.Fatalf("expected PureHelper eligible when all imports derive cleanly, got %+v", dSyms["PureHelper"])
	}

	hSyms := symByName(byPath["unresolvable_hyphen.go"].Symbols)
	if hSyms["SeemsPure"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected unresolvable unaliased hyphen import to mark file symbol unknown, got %+v", hSyms["SeemsPure"])
	}
	if hSyms["HostStillHost"].AppProfileStatus != StatusNativeHost {
		t.Fatalf("expected native_host priority preserved over unknown import, got %+v", hSyms["HostStillHost"])
	}

	dotSyms := symByName(byPath["dot_import.go"].Symbols)
	if dotSyms["UsesDot"].AppProfileStatus != StatusUnknown {
		t.Fatalf("expected dot import to mark file symbol unknown, got %+v", dotSyms["UsesDot"])
	}
}

func TestReview232SplitLinesTruncationGitErrorsReadOnlyAndAttestedJSON(t *testing.T) {
	t.Parallel()

	// 1. splitLines edge cases (including "\n" -> 1 line, 0 nonblank)
	for _, tc := range []struct {
		name     string
		data     string
		wantLen  int
		wantNonB int
	}{
		{"empty", "", 0, 0},
		{"single_lf", "\n", 1, 0},
		{"single_crlf", "\r\n", 1, 0},
		{"two_lf", "\n\n", 2, 0},
		{"spaces_lf", "   \t \n", 1, 0},
		{"one_line_lf", "hello\n", 1, 1},
		{"two_lines_no_trailing", "a\nb", 2, 2},
		{"blank_middle", "a\n\nb\n", 3, 2},
	} {
		lines, nonblank := splitLines([]byte(tc.data))
		if len(lines) != tc.wantLen || nonblank != tc.wantNonB {
			t.Fatalf("splitLines(%s): got (%d lines, %d nonblank), want (%d, %d)",
				tc.name, len(lines), nonblank, tc.wantLen, tc.wantNonB)
		}
	}

	// 2. Truncation guard: full SHA-256 & line counts without aborting workspace with large assets
	truncDir := t.TempDir()
	binAsset := bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 256) // 1024 bytes binary
	if err := os.WriteFile(filepath.Join(truncDir, "weights.f32"), binAsset, 0o644); err != nil {
		t.Fatal(err)
	}
	var bigGo strings.Builder
	bigGo.WriteString("package big\n\n")
	for i := 0; i < 12; i++ {
		bigGo.WriteString("func Pure(x uint64) uint64 { return x / 2 }\n")
	}
	bigGoStr := bigGo.String()
	writeTestFile(t, filepath.Join(truncDir, "big.go"), bigGoStr)

	bigGenStr := "// Code generated by faric from Fari source 5.0.0. DO NOT EDIT.\npackage big\n" + strings.Repeat("// pad\n", 30)
	writeTestFile(t, filepath.Join(truncDir, "big_gen.go"), bigGenStr)

	bigJSONStr := "{\n" + strings.Repeat("  \"k\": 1,\n", 20) + "  \"end\": true\n}\n"
	writeTestFile(t, filepath.Join(truncDir, "big.json"), bigJSONStr)

	fariLive := "fari 5\nexport application ok\nexport pure fn f(x: Int64) -> Int64\nx\nend\n"
	writeTestFile(t, filepath.Join(truncDir, "ok.fari"), fariLive)

	mTrunc, err := Assess(Options{
		RootPath:     truncDir,
		MaxFileBytes: 128,
		EvidencePins: []EvidencePin{{
			Path:               "ok.fari",
			Level:              EvidenceLiveReplacement,
			NativeLinesRetired: 10,
			SourceSHA256:       shaHexStr(fariLive),
			TraceDigest:        strings.Repeat("a", 64),
		}},
	})
	if err != nil {
		t.Fatalf("Assess with large assets exceeding MaxFileBytes failed: %v", err)
	}
	if !mTrunc.ReadOnlyVerified || mTrunc.ReadOnlyCheckDetail != "unversioned_files_unchanged" {
		t.Fatalf("expected unversioned ReadOnlyVerified=true, got %v (%q)", mTrunc.ReadOnlyVerified, mTrunc.ReadOnlyCheckDetail)
	}

	byPath := map[string]FileAssessment{}
	for _, f := range mTrunc.Files {
		byPath[f.Path] = f
	}
	binSum := sha256.Sum256(binAsset)
	wantBinHex := hex.EncodeToString(binSum[:])
	if wf := byPath["weights.f32"]; !wf.Truncated || wf.Bytes != 1024 || wf.SHA256 != wantBinHex || wf.Lines != 0 {
		t.Fatalf("large binary asset mishandled: %+v (want sha=%s)", wf, wantBinHex)
	}
	wantGoLines, wantGoNonB := splitLines([]byte(bigGoStr))
	if bg := byPath["big.go"]; !bg.Truncated || bg.Bytes != int64(len(bigGoStr)) || bg.SHA256 != shaHexStr(bigGoStr) ||
		bg.Lines != len(wantGoLines) || bg.Nonblank != wantGoNonB || bg.AppProfileEligibleLines != 0 || bg.UnknownLines != bg.Lines {
		t.Fatalf("oversized prod Go file must be StatusUnknown with exact full SHA256/lines, got %+v", bg)
	}
	if bgen := byPath["big_gen.go"]; !bgen.Truncated || bgen.Category != CatFariGenerated || bgen.SHA256 != shaHexStr(bigGenStr) {
		t.Fatalf("oversized generated Go file should preserve CatFariGenerated and exact full SHA256, got %+v", bgen)
	}
	wantJSONLines, wantJSONNonB := splitLines([]byte(bigJSONStr))
	if bj := byPath["big.json"]; !bj.Truncated || bj.SHA256 != shaHexStr(bigJSONStr) || bj.Lines != len(wantJSONLines) || bj.Nonblank != wantJSONNonB {
		t.Fatalf("oversized JSON file line/hash mismatch: got %+v want (%dL/%dNB)", bj, len(wantJSONLines), wantJSONNonB)
	}

	// 3. Attested JSON keys (no "proven_*" keys in JSON)
	rawJSON, err := MarshalCanonicalJSON(mTrunc)
	if err != nil {
		t.Fatalf("MarshalCanonicalJSON failed: %v", err)
	}
	jsonText := string(rawJSON)
	for _, wantKey := range []string{
		`"attested_live_fari_lines":`,
		`"attested_live_fari_unique_lines":`,
		`"attested_coverage_lines":`,
		`"attested_native_lines_retired":`,
		`"attested_native_lines_retired_unique":`,
		`"read_only_verified":true`,
	} {
		if !strings.Contains(jsonText, wantKey) {
			t.Fatalf("canonical JSON missing %s:\n%s", wantKey, jsonText)
		}
	}
	for _, banned := range []string{`"proven_live_fari_lines"`, `"proven_coverage_lines"`} {
		if strings.Contains(jsonText, banned) {
			t.Fatalf("canonical JSON must not claim %s for externally attested pins", banned)
		}
	}
	var decoded Manifest
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("unmarshal manifest failed: %v", err)
	}

	// 4. Real ReadOnlyVerified negative detection (Git repo + unversioned dir)
	gitDir := t.TempDir()
	runCmd(t, gitDir, "git", "init")
	runCmd(t, gitDir, "git", "config", "user.email", "test@example.com")
	runCmd(t, gitDir, "git", "config", "user.name", "Test")
	writeTestFile(t, filepath.Join(gitDir, "a.go"), "package a\nfunc F(x uint64) uint64 { return x / 2 }\n")
	runCmd(t, gitDir, "git", "add", ".")
	runCmd(t, gitDir, "git", "commit", "-m", "init")

	mGit, err := Assess(Options{RootPath: gitDir})
	if err != nil {
		t.Fatalf("Assess(gitDir) failed: %v", err)
	}
	if !mGit.ReadOnlyVerified || mGit.ReadOnlyCheckDetail != "git_head_status_index_unchanged" {
		t.Fatalf("expected git ReadOnlyVerified=true, got %v (%q)", mGit.ReadOnlyVerified, mGit.ReadOnlyCheckDetail)
	}

	rev, snap, isGit, err := inspectGitRepo(context.Background(), gitDir, "gitDir", map[string]bool{})
	if err != nil || !isGit {
		t.Fatalf("inspectGitRepo failed: err=%v isGit=%v", err, isGit)
	}
	dRepo := discoveredRepo{rev: rev, path: gitDir, isGit: true, preSnap: snap}
	// Mutate worktree between pre-scan and post-scan verification -> must report ReadOnlyVerified=false!
	writeTestFile(t, filepath.Join(gitDir, "mutated.txt"), "changed during scan\n")
	if ok, detail := verifyRepoReadOnly(context.Background(), dRepo); ok || detail != "git_status_changed_during_scan" {
		t.Fatalf("expected verifyRepoReadOnly to detect concurrent worktree mutation, got ok=%v detail=%q", ok, detail)
	}

	// 5. Failed git status & failed git ls-files fail closed (never read as clean / never fall back to WalkDir)
	badGit := t.TempDir()
	runCmd(t, badGit, "git", "init")
	runCmd(t, badGit, "git", "config", "user.email", "test@example.com")
	runCmd(t, badGit, "git", "config", "user.name", "Test")
	writeTestFile(t, filepath.Join(badGit, "ok.go"), "package ok\nfunc Ok(x uint64) uint64 { return x / 2 }\n")
	runCmd(t, badGit, "git", "add", ".")
	runCmd(t, badGit, "git", "commit", "-m", "init")
	// Corrupt .git/index so git status and git ls-files both fail while rev-parse --is-inside-work-tree succeeds.
	if err := os.WriteFile(filepath.Join(badGit, ".git", "index"), []byte("CORRUPT_INDEX_DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := inspectGitRepo(context.Background(), badGit, "badGit", map[string]bool{}); err == nil {
		t.Fatalf("expected inspectGitRepo to fail closed when git status fails, not report clean")
	}
	if _, err := listRepoFiles(context.Background(), badGit, true, false); err == nil {
		t.Fatalf("expected listRepoFiles to fail closed when git ls-files fails, not fall back to WalkDir")
	}
	if _, err := Assess(Options{RootPath: badGit}); err == nil {
		t.Fatalf("expected Assess to fail closed on corrupt git repo")
	}
}
