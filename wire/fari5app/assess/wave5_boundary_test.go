package assess

import (
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/assess/internal/assessw5"
)

func TestWave5AssessBoundaries(t *testing.T) {
	t.Run("evidence_and_phase_ranks", func(t *testing.T) {
		if EvidenceRank(EvidenceNone) != 0 || EvidenceRank(EvidenceCandidate) != 1 ||
			EvidenceRank(EvidenceCompiles) != 2 || EvidenceRank(EvidenceReplayEquivalent) != 3 ||
			EvidenceRank(EvidenceLiveReplacement) != 4 {
			t.Fatalf("unexpected evidence ranks")
		}
		// Oversized (>64B) and invalid UTF-8 inputs must not panic and must return 0/false/10.
		big := strings.Repeat("a", 65)
		badUTF8 := string([]byte{0xff, 0xfe, 'a'})
		if EvidenceRank(EvidenceLevel(big)) != 0 || EvidenceRank(EvidenceLevel(badUTF8)) != 0 {
			t.Fatalf("oversized/invalid UTF-8 evidence level should rank 0")
		}
		if isValidEvidenceLevel(EvidenceLevel(big)) || isValidEvidenceLevel(EvidenceLevel(badUTF8)) {
			t.Fatalf("oversized/invalid UTF-8 evidence level must be invalid")
		}
		if phaseRank(PhaseBaseline) != 0 || phaseRank(PhaseP7) != 7 || phaseRank(PhaseUnsupported) != 8 ||
			phaseRank(PhaseUnknown) != 9 || phaseRank(PhaseNativeHost) != 10 ||
			phaseRank(Phase(big)) != 10 || phaseRank(Phase(badUTF8)) != 10 {
			t.Fatalf("unexpected phase ranks")
		}
	})

	t.Run("normalize_digest_boundaries", func(t *testing.T) {
		hexUp := strings.Repeat("A1B2C3D4", 8)
		hexLo := strings.ToLower(hexUp)
		got, ok := normalizeDigest("  \tSHA256:  " + hexUp + " \n")
		if !ok || got != hexLo {
			t.Fatalf("normalizeDigest valid = (%q, %v), want (%q, true)", got, ok, hexLo)
		}
		// >256 bytes with surrounding whitespace must still normalize cleanly.
		padded := strings.Repeat(" ", 200) + "sha256:" + strings.Repeat(" ", 200) + hexUp + strings.Repeat(" ", 200)
		got, ok = normalizeDigest(padded)
		if !ok || got != hexLo {
			t.Fatalf("normalizeDigest >256B padded = (%q, %v), want (%q, true)", got, ok, hexLo)
		}
		// Zero digest, short, invalid hex, invalid UTF-8 must be rejected.
		for _, bad := range []string{
			strings.Repeat("0", 64),
			"sha256:" + strings.Repeat("0", 64),
			strings.Repeat("a", 63),
			strings.Repeat("a", 65),
			strings.Repeat("g", 64),
			string([]byte{0xff}) + hexLo,
		} {
			if _, ok := normalizeDigest(bad); ok {
				t.Fatalf("normalizeDigest(%q) unexpectedly accepted", bad)
			}
		}
	})

	t.Run("merge_spans_cap_and_cap_plus_one", func(t *testing.T) {
		if MergeSpans(nil) != nil || MergeSpans([]LineSpan{{StartLine: 0, EndLine: 0}}) != nil {
			t.Fatalf("empty/non-positive spans must return nil")
		}
		// Exact cap (4096) and cap+1 (4097) disjoint spans.
		for _, n := range []int{4096, 4097} {
			in := make([]LineSpan, n)
			for i := range n {
				line := (n - i) * 2
				in[i] = LineSpan{StartLine: line, EndLine: line}
			}
			merged := MergeSpans(in)
			if len(merged) != n {
				t.Fatalf("MergeSpans(%d) len = %d, want %d", n, len(merged), n)
			}
			if CountSpanLines(in) != n {
				t.Fatalf("CountSpanLines(%d) = %d, want %d", n, CountSpanLines(in), n)
			}
		}
		// Direct Try* cap+1 check must return an error rather than panic.
		over := make([]assessw5.LineSpan, 4097)
		if _, err := assessw5.TryMergeSpans(over); err == nil {
			t.Fatalf("expected TryMergeSpans(4097) cap error")
		}
	})

	t.Run("go_and_js_import_classification_boundaries", func(t *testing.T) {
		// Standard cases and oversized/non-UTF-8 inputs (>512B pkgPath, >256B sel).
		if sp, ok := classifyGoImportSelector("os", "Getenv", 1, 1); !ok || sp.Tag != "host_process_exec" {
			t.Fatalf("unexpected os.Getenv classification: %+v %v", sp, ok)
		}
		if _, ok := classifyGoImportSelector("strings", "Contains", 1, 1); ok {
			t.Fatalf("strings.Contains should be baseline eligible")
		}
		longCrypto := "crypto/" + strings.Repeat("x", 520)
		if sp, ok := classifyGoImportSelector(longCrypto, "Hash", 2, 3); !ok || sp.Tag != "host_crypto" || sp.Detail != longCrypto+".Hash" {
			t.Fatalf("long crypto pkg mismatch: %+v %v", sp, ok)
		}
		badUTF8Pkg := "vendor/" + string([]byte{0xff, 0xfe}) + "/sqlite3"
		if sp, ok := classifyGoImportSelector(badUTF8Pkg, "Open", 4, 4); !ok || sp.Tag != "host_db_sql" {
			t.Fatalf("invalid UTF-8 sqlite pkg mismatch: %+v %v", sp, ok)
		}

		if sp, ok := classifyJSImportedPackage("node:fs/promises", 5); !ok || sp.Tag != "host_fs_io" {
			t.Fatalf("node:fs/promises mismatch: %+v %v", sp, ok)
		}
		if sp, ok := classifyJSImportedPackage("node:test", 6); !ok || sp.Tag != "host_test_harness" {
			t.Fatalf("node:test mismatch: %+v %v", sp, ok)
		}
		if sp, ok := classifyJSImportedPackage("test", 6); !ok || sp.Tag != "unknown_external_dep" {
			t.Fatalf("bare test pkg mismatch: %+v %v", sp, ok)
		}
		longNode := "node:crypto/" + strings.Repeat("z", 520)
		if sp, ok := classifyJSImportedPackage(longNode, 7); !ok || sp.Tag != "host_crypto" || !strings.HasSuffix(sp.Detail, longNode) {
			t.Fatalf("long node:crypto pkg mismatch: %+v %v", sp, ok)
		}
	})

	t.Run("ident_suffix_and_evidence_refresh_boundaries", func(t *testing.T) {
		if !hasIdentSuffix("  os.path.join(a)", "os", '.') || hasIdentSuffix("my_os.path", "os", '.') {
			t.Fatalf("hasIdentSuffix word boundary check failed")
		}
		// >4096B line fallback parity.
		longLine := strings.Repeat(" ", 4100) + "sys.exit(1)"
		if !hasIdentSuffix(longLine, "sys", '.') {
			t.Fatalf("hasIdentSuffix >4096B line failed")
		}
		// Multi-byte UTF-8 prefix before ident.
		if !hasIdentSuffix("/* 日本語 */ os.getenv('X')", "os", '.') {
			t.Fatalf("hasIdentSuffix UTF-8 prefix failed")
		}
		// Refresh prod & fari evidence with oversized/invalid custom levels preserves them cleanly.
		custom := EvidenceLevel(strings.Repeat("x", 40))
		fa := &FileAssessment{
			Category: CatHandwrittenCodeProd,
			Symbols: []SymbolAssessment{
				{AppProfileStatus: StatusEligible, EvidenceLevel: custom},
				{AppProfileStatus: StatusEligible, EvidenceLevel: EvidenceNone},
				{AppProfileStatus: StatusBlocked, EvidenceLevel: EvidenceCompiles},
			},
		}
		refreshProdFileLevelFromSymbols(fa)
		wantLvls := []EvidenceLevel{custom, EvidenceCandidate, EvidenceNone}
		gotLvls := []EvidenceLevel{fa.Symbols[0].EvidenceLevel, fa.Symbols[1].EvidenceLevel, fa.Symbols[2].EvidenceLevel}
		if !reflect.DeepEqual(gotLvls, wantLvls) || fa.EvidenceLevel != EvidenceCandidate {
			t.Fatalf("refreshProdFileLevelFromSymbols got (%v, %q), want (%v, %q)", gotLvls, fa.EvidenceLevel, wantLvls, EvidenceCandidate)
		}
	})
}
