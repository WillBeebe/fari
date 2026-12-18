package conformance

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// CatalogCase mirrors one entry in docs/fari4/conformance/cases.json.
type CatalogCase struct {
	ID      string `json:"id"`
	Chapter string `json:"chapter"`
	Outcome string `json:"outcome"`
	Code    string `json:"code,omitempty"`
	Given   string `json:"given"`
	Expect  string `json:"expect"`
}

// CaseFunc executes one conformance scenario against the real Fari 4 implementation.
type CaseFunc func(t *testing.T, tc CatalogCase)

var (
	regMu    sync.Mutex
	registry = map[string]CaseFunc{}
)

func registerCase(id string, fn CaseFunc) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := registry[id]; dup {
		panic("duplicate conformance case registration: " + id)
	}
	registry[id] = fn
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// wire/fari4/conformance/harness_test.go -> repo root
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func loadCatalog(t *testing.T) []CatalogCase {
	t.Helper()
	p := filepath.Join(repoRoot(t), "docs", "fari4", "conformance", "cases.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read catalog %s: %v", p, err)
	}
	var cases []CatalogCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("parse catalog %s: %v", p, err)
	}
	if len(cases) != 121 {
		t.Fatalf("expected 121 catalog cases in cases.json, got %d", len(cases))
	}
	return cases
}

func runChapters(t *testing.T, chapters ...string) {
	t.Helper()
	want := make(map[string]bool, len(chapters))
	for _, ch := range chapters {
		want[ch] = true
	}
	cases := loadCatalog(t)
	ran := 0
	for _, tc := range cases {
		if len(want) > 0 && !want[tc.Chapter] {
			continue
		}
		tc := tc
		t.Run(tc.ID, func(t *testing.T) {
			regMu.Lock()
			fn, ok := registry[tc.ID]
			regMu.Unlock()
			if !ok {
				t.Fatalf("missing conformance implementation for %s (%s): given=%q expect=%q", tc.ID, tc.Outcome, tc.Given, tc.Expect)
			}
			fn(t, tc)
		})
		ran++
	}
	if ran == 0 {
		t.Fatalf("no catalog cases matched chapters %v", chapters)
	}
}

func extractDiagCode(err error) (spec.DiagCode, bool) {
	if err == nil {
		return "", false
	}
	if code, ok := spec.DiagCodeOf(err); ok {
		return code, true
	}
	var d *spec.Diag
	if errors.As(err, &d) && d != nil {
		return d.Code, true
	}
	var dl spec.DiagList
	if errors.As(err, &dl) && len(dl) > 0 && dl[0] != nil {
		return dl[0].Code, true
	}
	return "", false
}

func allDiagCodes(err error) []spec.DiagCode {
	if err == nil {
		return nil
	}
	var dl spec.DiagList
	if errors.As(err, &dl) {
		out := make([]spec.DiagCode, 0, len(dl))
		for _, d := range dl {
			if d != nil {
				out = append(out, d.Code)
			}
		}
		return out
	}
	if c, ok := extractDiagCode(err); ok {
		return []spec.DiagCode{c}
	}
	return nil
}

// assertAdmitSource checks and rechecks src end-to-end and asserts zero errors.
func assertAdmitSource(t *testing.T, tc CatalogCase, src string, prof spec.Profile) *spec.ModuleIR {
	t.Helper()
	mod, err := fari4.CheckWithProfile([]byte(src), tc.ID+".fari", prof)
	if err != nil {
		t.Fatalf("%s expected admit (%s), got error: %v\nsource:\n%s", tc.ID, tc.Expect, err, src)
	}
	if mod == nil {
		t.Fatalf("%s expected non-nil ModuleIR", tc.ID)
	}
	return mod
}

// assertRejectErr enforces Chapter 10 strict diagnostic matching:
// - parse failure (F4-SYNTAX) cannot satisfy a type/static rejection,
// - F4-LIMIT cannot satisfy a non-limit expected contradiction,
// - primary/present diagnostic must match tc.Code.
func assertRejectErr(t *testing.T, tc CatalogCase, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s expected reject %s (%s), got nil (admitted)", tc.ID, tc.Code, tc.Expect)
	}
	want := spec.DiagCode(tc.Code)
	codes := allDiagCodes(err)
	if len(codes) == 0 {
		t.Fatalf("%s expected diagnostic %s, got untyped error: %v", tc.ID, want, err)
	}
	primary := codes[0]
	if primary == spec.ErrSyntax && want != spec.ErrSyntax {
		t.Fatalf("%s: parse failure F4-SYNTAX cannot satisfy required %s: %v", tc.ID, want, err)
	}
	if primary == spec.ErrLimit && want != spec.ErrLimit {
		t.Fatalf("%s: conservative F4-LIMIT cannot satisfy required %s: %v", tc.ID, want, err)
	}
	for _, c := range codes {
		if c == want {
			return
		}
	}
	t.Fatalf("%s expected diagnostic %s (%s), got codes %v: %v", tc.ID, want, tc.Expect, codes, err)
}

// assertRejectSource runs the full front-end pipeline and verifies strict tc.Code rejection.
func assertRejectSource(t *testing.T, tc CatalogCase, src string, prof spec.Profile) {
	t.Helper()
	_, err := fari4.CheckWithProfile([]byte(src), tc.ID+".fari", prof)
	assertRejectErr(t, tc, err)
}

func assertRejectDiag(t *testing.T, tc CatalogCase, d *spec.Diag) {
	t.Helper()
	if d == nil {
		assertRejectErr(t, tc, nil)
		return
	}
	assertRejectErr(t, tc, d)
}

func defaultProf() spec.Profile { return spec.DefaultProfile() }

// TestAll121CasesRegistered asserts a strict bijection between
// docs/fari4/conformance/cases.json (121 entries) and registered test cases.
func TestAll121CasesRegistered(t *testing.T) {
	cases := loadCatalog(t)
	want := make(map[string]bool, len(cases))
	for _, tc := range cases {
		want[tc.ID] = true
		regMu.Lock()
		_, ok := registry[tc.ID]
		regMu.Unlock()
		if !ok {
			t.Errorf("catalog case %s (%s) is not registered", tc.ID, tc.Outcome)
		}
	}
	regMu.Lock()
	defer regMu.Unlock()
	for id := range registry {
		if !want[id] {
			t.Errorf("registered case %s does not exist in cases.json", id)
		}
	}
	if len(registry) != 121 {
		t.Fatalf("expected 121 registered cases, got %d", len(registry))
	}
}
