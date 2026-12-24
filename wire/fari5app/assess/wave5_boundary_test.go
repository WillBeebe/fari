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
		paddedOuterOnly := strings.Repeat(" ", 200) + "SHA256:" + hexUp + strings.Repeat(" ", 200)
		got, ok = normalizeDigest(paddedOuterOnly)
		if !ok || got != hexLo {
			t.Fatalf("normalizeDigest >256B outer-padded = (%q, %v), want (%q, true)", got, ok, hexLo)
		}
		// Zero digest, short, invalid hex, invalid UTF-8, and double-prefixed (>256B and <=256B) must be rejected.
		for _, bad := range []string{
			strings.Repeat("0", 64),
			"sha256:" + strings.Repeat("0", 64),
			strings.Repeat("a", 63),
			strings.Repeat("a", 65),
			strings.Repeat("g", 64),
			string([]byte{0xff}) + hexLo,
			"sha256:sha256:" + strings.Repeat("a", 64),
			strings.Repeat(" ", 200) + "sha256:sha256:" + strings.Repeat("a", 64),
			"sha256:" + strings.Repeat(" ", 260) + "sha256:" + strings.Repeat("a", 64),
			"sha256:" + strings.Repeat(" ", 260) + "sha256:" + strings.Repeat("a", 57),
			"sha256:" + strings.Repeat(" ", 260) + strings.Repeat("0", 64),
			strings.Repeat("a", 300),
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
		// Oversized (>256B) and invalid-UTF-8 selectors on known stdlib packages must match 5f8549f parity.
		longSel := strings.Repeat("A", 257)
		if sp, ok := classifyGoImportSelector("os", longSel, 1, 1); !ok || sp.Tag != "host_fs_io" || sp.Phase != PhaseNativeHost || !sp.NativeHost || sp.Detail != "os."+longSel+" filesystem responsibility" {
			t.Fatalf("os.<257B> mismatch: %+v %v", sp, ok)
		}
		if sp, ok := classifyGoImportSelector("strings", longSel, 1, 1); !ok || sp.Tag != "f5_0_string_ops" || sp.Phase != PhaseP1 || sp.Detail != "strings."+longSel+" requires P1 string transforms" {
			t.Fatalf("strings.<257B> mismatch: %+v %v", sp, ok)
		}
		if _, ok := classifyGoImportSelector("errors", longSel, 1, 1); ok {
			t.Fatalf("errors.<257B> should be baseline eligible (matched=false)")
		}
		if _, ok := classifyGoImportSelector("path/filepath", longSel, 1, 1); ok {
			t.Fatalf("path/filepath.<257B> should be baseline eligible (matched=false)")
		}
		if sp, ok := classifyGoImportSelector("fmt", "Print"+longSel, 2, 2); !ok || sp.Tag != "host_fs_io" || sp.Phase != PhaseNativeHost || !sp.NativeHost || sp.Detail != "fmt.Print"+longSel+" stdio/writer IO" {
			t.Fatalf("fmt.Print<257B> mismatch: %+v %v", sp, ok)
		}
		if sp, ok := classifyGoImportSelector("fmt", "Sprintf"+longSel, 2, 2); !ok || sp.Tag != "unknown_external_dep" || sp.Phase != PhaseUnknown || !sp.Unknown || sp.Detail != "fmt.Sprintf"+longSel+" unmodeled formatting/IO" {
			t.Fatalf("fmt.Sprintf<257B> mismatch: %+v %v", sp, ok)
		}
		badSel := "X" + string([]byte{0xff})
		if sp, ok := classifyGoImportSelector("net/http", badSel, 3, 3); !ok || sp.Tag != "p4_service_route" || sp.Phase != PhaseP4 || sp.Detail != "http."+badSel+" route/handler modeling requires P4" {
			t.Fatalf("net/http.<badUTF8> mismatch: %+v %v", sp, ok)
		}
		if sp, ok := classifyGoImportSelector("fmt", "Fscan"+badSel, 3, 3); !ok || sp.Tag != "host_fs_io" || sp.Phase != PhaseNativeHost || sp.Detail != "fmt.Fscan"+badSel+" stdio/writer IO" {
			t.Fatalf("fmt.Fscan<badUTF8> mismatch: %+v %v", sp, ok)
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
		// Oversized (>512B) and invalid-UTF-8 JS imports with react/preact/lit/empty roots must not hit exact exemptions.
		for _, tc := range []struct {
			pkg        string
			wantDetail string
		}{
			{"react/" + strings.Repeat("x", 520), "unassessed JS/TS package import: "},
			{"preact/" + strings.Repeat("x", 520), "unassessed JS/TS package import: "},
			{"lit/" + strings.Repeat("x", 520), "unassessed JS/TS package import: "},
			{"/" + strings.Repeat("x", 520), "unassessed JS/TS package import: "},
			{"node:/" + strings.Repeat("x", 520), "unmodeled Node built-in import: "},
			{"node:react/" + strings.Repeat("x", 520), "unmodeled Node built-in import: "},
			{"@scope/pkg/" + strings.Repeat("x", 520), "unassessed JS/TS package import: "},
			{"react/" + string([]byte{0xff}), "unassessed JS/TS package import: "},
			{"/" + string([]byte{0xff}), "unassessed JS/TS package import: "},
		} {
			sp, ok := classifyJSImportedPackage(tc.pkg, 8)
			if !ok || sp.Tag != "unknown_external_dep" || sp.Phase != PhaseUnknown || !sp.Unknown || sp.Detail != tc.wantDetail+tc.pkg {
				t.Fatalf("classifyJSImportedPackage(%q) = (%+v, %v), want unknown_external_dep with detail prefix %q", tc.pkg, sp, ok, tc.wantDetail)
			}
		}
		if _, ok := classifyJSImportedPackage("./"+strings.Repeat("x", 520), 9); ok {
			t.Fatalf("long relative ./ import should return matched=false")
		}
		if sp, ok := classifyJSImportedPackage("node:fs/"+string([]byte{0xff}), 9); !ok || sp.Tag != "host_fs_io" || sp.Phase != PhaseNativeHost {
			t.Fatalf("node:fs/<badUTF8> mismatch: %+v %v", sp, ok)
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
