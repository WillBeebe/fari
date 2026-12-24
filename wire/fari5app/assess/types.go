// Package assess implements the read-only `faric assess` multi-language
// codebase analyzer for Fari 5.0 and the P1-P7 Application Profile.
//
// It inventories repositories and workspaces by symbol and exact source line
// range, deduplicates overlapping blocker spans so every source line is counted
// at most once, distinguishes native host responsibilities from Fari compiler
// gaps, tracks the 4-stage evidence ladder (candidate -> compiles ->
// replay-equivalent -> live-replacement), and emits both a canonical JSON
// manifest and a concise Markdown report without mutating the target tree.
package assess

import (
	"context"
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/assess/internal/assessw5"
)

// SchemaVersion identifies the locked JSON manifest schema emitted by assess.
const SchemaVersion = "fari.assess/v1"

// TargetProfile selects which eligibility lens is emphasized in reports.
// Both Fari 5.0 baseline and P1-P7 Application Profile metrics are always
// computed so progress and gaps remain comparable.
type TargetProfile string

const (
	ProfileAll    TargetProfile = "all"
	ProfileFari50 TargetProfile = "fari-5.0"
	ProfileApp    TargetProfile = "p1-p7-app"
)

// Category partitions every tracked or scanned file into one mutually
// exclusive bucket aligned with the Catena codebase audit taxonomy.
type Category string

const (
	CatFariSource          Category = "fari_source"
	CatFariGenerated       Category = "fari_generated"
	CatOtherGenOrVendor    Category = "other_generated_or_vendor"
	CatHandwrittenCodeProd Category = "handwritten_code_prod"
	CatHandwrittenCodeTest Category = "handwritten_code_test"
	CatConfigAndData       Category = "config_and_data"
	CatDocsAndMeta         Category = "docs_and_meta"
)

// EvidenceLevel tracks the 4-stage verification progression for eligible or
// migrated code. Only EvidenceLiveReplacement changes the adoption score.
type EvidenceLevel string

const (
	EvidenceNone             EvidenceLevel = ""
	EvidenceCandidate        EvidenceLevel = "candidate"
	EvidenceCompiles         EvidenceLevel = "compiles"
	EvidenceReplayEquivalent EvidenceLevel = "replay-equivalent"
	EvidenceLiveReplacement  EvidenceLevel = "live-replacement"
)

// EvidenceRank orders evidence levels along the progression ladder.
func EvidenceRank(e EvidenceLevel) int {
	s := string(e)
	if len(s) > 64 || !utf8.ValidString(s) {
		return 0
	}
	r, err := assessw5.TryEvidenceRank(s)
	if err != nil {
		panic(fmt.Sprintf("assessw5.TryEvidenceRank: %v", err))
	}
	return int(r)
}

// SymbolStatus classifies an individual symbol under a given compiler profile.
type SymbolStatus string

const (
	StatusEligible   SymbolStatus = "eligible"
	StatusBlocked    SymbolStatus = "blocked"
	StatusNativeHost SymbolStatus = "native_host"
	StatusUnknown    SymbolStatus = "unknown"
	StatusTest       SymbolStatus = "test"
	StatusGenerated  SymbolStatus = "generated"
)

// Phase identifies the Fari 5 delivery phase that unlocks a feature or
// whether the construct belongs permanently to the native host shell.
type Phase string

const (
	PhaseBaseline    Phase = "baseline"
	PhaseP1          Phase = "P1"
	PhaseP2          Phase = "P2"
	PhaseP3          Phase = "P3"
	PhaseP4          Phase = "P4"
	PhaseP5          Phase = "P5"
	PhaseP6          Phase = "P6"
	PhaseP7          Phase = "P7"
	PhaseNativeHost  Phase = "native_host"
	PhaseUnsupported Phase = "unsupported"
	PhaseUnknown     Phase = "unknown"
)

// LineSpan is an inclusive 1-based source line interval [StartLine, EndLine].
type LineSpan struct {
	StartLine int `json:"start_line"`
	EndLine   int `json:"end_line"`
	Lines     int `json:"lines"`
}

// BlockerSpan records a single detected blocker, unassessed construct, or host
// responsibility at an exact source line range inside a symbol or file.
type BlockerSpan struct {
	Tag          string `json:"tag"`
	StartLine    int    `json:"start_line"`
	EndLine      int    `json:"end_line"`
	Phase        Phase  `json:"phase_resolved"`
	NativeHost   bool   `json:"native_host"`
	BlockedInApp bool   `json:"blocked_in_app,omitempty"`
	Unknown      bool   `json:"unknown,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

// MixedRegion marks a contiguous generated or authored region in a mixed file.
type MixedRegion struct {
	Kind      string `json:"kind"` // "generated" or "authored"
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Lines     int    `json:"lines"`
	Marker    string `json:"marker,omitempty"`
}

// EvidencePin supplies externally attested evidence metadata for a file or
// symbol path (for example from an offline compilation, replay harness, or
// replacement log). Assess verifies target path, prod scope, and on-disk
// source_sha256; trace_digest shape and native_lines_retired are externally
// attested and are not re-executed by assess.
type EvidencePin struct {
	Repo               string        `json:"repo,omitempty"`
	Path               string        `json:"path"`
	Symbol             string        `json:"symbol,omitempty"`
	Level              EvidenceLevel `json:"level"`
	NativeLinesRetired int           `json:"native_lines_retired,omitempty"`
	SourceSHA256       string        `json:"source_sha256,omitempty"`
	TraceDigest        string        `json:"trace_digest,omitempty"`
}

// RejectedEvidencePin records an external evidence pin that failed validation
// (for example stale source digest, missing trace digest, ambiguous path, or
// invalid target) and therefore did not advance any migration counters.
type RejectedEvidencePin struct {
	Pin    EvidencePin `json:"pin"`
	Reason string      `json:"reason"`
}

// Options configures a read-only assessment scan.
type Options struct {
	// RootPath is a repository directory or a multi-repo workspace directory.
	RootPath string
	// WorkspaceMode forces scanning child git repositories under RootPath.
	// When false, Assess auto-detects single repo vs multi-repo workspace.
	WorkspaceMode bool
	// Target selects the primary profile perspective (default ProfileAll).
	Target TargetProfile
	// Languages optionally restricts symbol scanning to specific languages
	// (e.g. "go", "python", "css", "html", "js", "ts", "fari"). Empty means all.
	Languages []string
	// ExcludeDuplicateWorktrees omits linked git worktrees sharing a common
	// git-common-dir with a primary repository checkout (default true when nil).
	ExcludeDuplicateWorktrees *bool
	// PrivateRepos lists repository names excluded from the public subset
	// (e.g. "origin-comlink").
	PrivateRepos []string
	// IncludeUntracked scans non-ignored untracked files via git ls-files
	// --others --exclude-standard in addition to tracked files.
	IncludeUntracked bool
	// EvidencePins provides optional externally attested evidence pins.
	EvidencePins []EvidencePin
	// MaxFileBytes caps in-memory file buffering for symbol parsing (default 16 MiB).
	// Files larger than MaxFileBytes are hashed and line-counted streaming without
	// silent truncation; oversized handwritten prod code is marked StatusUnknown.
	MaxFileBytes int
	// Context controls cancellation; if nil, context.Background() is used.
	Context context.Context
}

// GitRevision captures exact Git revision metadata for a scanned repository.
type GitRevision struct {
	Repo             string `json:"repo"`
	Path             string `json:"path"`
	Branch           string `json:"branch"`
	HeadSHA          string `json:"head_sha"`
	HeadShort        string `json:"head_short"`
	Dirty            bool   `json:"dirty"`
	DirtyEntries     int    `json:"dirty_entries"`
	IsLinkedWorktree bool   `json:"is_linked_worktree"`
	CommonGitDir     string `json:"common_git_dir,omitempty"`
	Public           bool   `json:"public"`
}

// ExcludedWorktree documents a linked worktree excluded to prevent double counting.
type ExcludedWorktree struct {
	Repo         string `json:"repo"`
	Path         string `json:"path"`
	HeadSHA      string `json:"head_sha"`
	Branch       string `json:"branch"`
	CommonGitDir string `json:"common_git_dir"`
	Reason       string `json:"reason"`
}

// SymbolAssessment records symbol-level inventory, eligibility, and blockers.
type SymbolAssessment struct {
	Name                      string        `json:"name"`
	Kind                      string        `json:"kind"`
	StartLine                 int           `json:"start_line"`
	EndLine                   int           `json:"end_line"`
	Lines                     int           `json:"lines"`
	Fari50Status              SymbolStatus  `json:"fari_5_0_status"`
	AppProfileStatus          SymbolStatus  `json:"app_profile_status"`
	ResolvedInPhase           Phase         `json:"resolved_in_phase,omitempty"`
	EvidenceLevel             EvidenceLevel `json:"evidence_level,omitempty"`
	NativeResponsibilities    []string      `json:"native_responsibilities,omitempty"`
	BlockerSpans              []BlockerSpan `json:"blocker_spans,omitempty"`
	DedupBlockerSpansFari50   []LineSpan    `json:"dedup_blocker_spans_fari_5_0,omitempty"`
	DedupBlockerSpansApp      []LineSpan    `json:"dedup_blocker_spans_app_profile,omitempty"`
	RawBlockerLines           int           `json:"raw_blocker_lines"`
	DedupBlockedLinesFari50   int           `json:"dedup_blocked_lines_fari_5_0"`
	DedupBlockedLinesApp      int           `json:"dedup_blocked_lines_app_profile"`
	OverlapDedupedLinesFari50 int           `json:"overlap_deduped_lines_fari_5_0"`
	OverlapDedupedLinesApp    int           `json:"overlap_deduped_lines_app_profile"`
}

// FileAssessment captures file-level classification, spans, and deduplicated totals.
type FileAssessment struct {
	Repo                       string             `json:"repo"`
	Path                       string             `json:"path"`
	Language                   string             `json:"language"`
	Ext                        string             `json:"ext"`
	Category                   Category           `json:"category"`
	FariScope                  string             `json:"fari_scope,omitempty"`
	OtherSubtype               string             `json:"other_subtype,omitempty"`
	Lines                      int                `json:"lines"`
	Nonblank                   int                `json:"nonblank"`
	Bytes                      int64              `json:"bytes"`
	SHA256                     string             `json:"sha256"`
	Truncated                  bool               `json:"truncated,omitempty"`
	DuplicateOf                string             `json:"duplicate_of,omitempty"`
	GeneratorMarker            string             `json:"generator_marker,omitempty"`
	HasMixedRegions            bool               `json:"has_mixed_regions,omitempty"`
	MixedRegions               []MixedRegion      `json:"mixed_regions,omitempty"`
	EvidenceLevel              EvidenceLevel      `json:"evidence_level,omitempty"`
	AttestedNativeLinesRetired int                `json:"attested_native_lines_retired,omitempty"`
	Fari50EligibleLines        int                `json:"fari_5_0_eligible_lines"`
	AppProfileEligibleLines    int                `json:"app_profile_eligible_lines"`
	AppProfileBlockedLines     int                `json:"app_profile_blocked_lines"`
	RawBlockerLines            int                `json:"raw_blocker_lines"`
	DedupBlockedLinesFari50    int                `json:"dedup_blocked_lines_fari_5_0"`
	DedupBlockedLinesApp       int                `json:"dedup_blocked_lines_app_profile"`
	NativeHostLines            int                `json:"native_host_lines"`
	UnknownLines               int                `json:"unknown_lines"`
	NonSymbolLines             int                `json:"non_symbol_lines"`
	NativeResponsibilities     []string           `json:"native_responsibilities,omitempty"`
	ParseErrors                []string           `json:"parse_errors,omitempty"`
	Symbols                    []SymbolAssessment `json:"symbols,omitempty"`
}

// CategoryStats holds file/line/nonblank/byte counts for one file category.
type CategoryStats struct {
	Files    int   `json:"files"`
	Lines    int   `json:"lines"`
	Nonblank int   `json:"nonblank"`
	Bytes    int64 `json:"bytes"`
}

// AdoptionMetrics tracks the Section 2 accountability numbers together,
// separating externally attested live replacements (source-SHA-256 checked,
// trace_digest format-checked, not re-executed by assess), authored Fari
// source share, and approximate static candidate eligibility ceilings.
type AdoptionMetrics struct {
	AdoptionScorePct                 float64 `json:"adoption_score_pct"`
	AdoptionAllCodePct               float64 `json:"adoption_all_code_pct"`
	AuthoredFariProdSharePct         float64 `json:"authored_fari_prod_share_pct"`
	AuthoredFariProdUniqueSharePct   float64 `json:"authored_fari_prod_unique_share_pct"`
	AttestedLiveFariLines            int     `json:"attested_live_fari_lines"`
	AttestedLiveFariUniqueLines      int     `json:"attested_live_fari_unique_lines"`
	AttestedCoverageLines            int     `json:"attested_coverage_lines"`
	AttestedNativeLinesRetired       int     `json:"attested_native_lines_retired"`
	AttestedNativeLinesRetiredUnique int     `json:"attested_native_lines_retired_unique"`
	NewFariLines                     int     `json:"new_fari_lines"`
	NewFariUniqueLines               int     `json:"new_fari_unique_lines"`
	RemainingHostCodeLines           int     `json:"remaining_host_code_lines"`
	RemainingHostCodeUniqueLines     int     `json:"remaining_host_code_unique_lines"`
	TotalMaintainedSizeLines         int     `json:"total_maintained_size_lines"`
	FariGeneratedLines               int     `json:"fari_generated_lines"`
	TestLinesExcluded                int     `json:"test_lines_excluded"`
	NonProdCodeExcludedLines         int     `json:"non_prod_code_excluded_lines"`
	UnassessedUnknownLines           int     `json:"unassessed_unknown_lines"`
	GapTo50PctLines1To1              int     `json:"gap_to_50pct_lines_1_to_1"`
	GapTo50PctLines06Ratio           int     `json:"gap_to_50pct_lines_0_6_ratio"`
	EligibleUpperBoundAppPct         float64 `json:"eligible_upper_bound_app_pct"`
	EligibleUpperBoundFari50Pct      float64 `json:"eligible_upper_bound_fari_5_0_pct"`
	PotentialAppProfilePct           float64 `json:"potential_app_profile_pct"`
	PotentialFari50BaselinePct       float64 `json:"potential_fari_5_0_baseline_pct"`
}

// ProfileEligibility summarizes eligibility, unassessed unknowns, and deduplicated blocker spans.
type ProfileEligibility struct {
	EligibleFiles          int            `json:"eligible_files"`
	EligibleSymbols        int            `json:"eligible_symbols"`
	EligibleLines          int            `json:"eligible_lines"`
	EligibleUniqueLines    int            `json:"eligible_unique_lines"`
	BlockedSymbols         int            `json:"blocked_symbols"`
	BlockedLines           int            `json:"blocked_lines"`
	NativeHostSymbols      int            `json:"native_host_symbols"`
	NativeHostLines        int            `json:"native_host_lines"`
	UnknownSymbols         int            `json:"unknown_symbols"`
	UnknownLines           int            `json:"unknown_lines"`
	NonSymbolOverheadLines int            `json:"non_symbol_overhead_lines"`
	RawBlockerLines        int            `json:"raw_blocker_lines"`
	DedupBlockedLines      int            `json:"dedup_blocked_lines"`
	OverlapDedupedLines    int            `json:"overlap_deduped_lines"`
	PctEligibleOfHWProd    float64        `json:"pct_eligible_of_hw_prod"`
	UnlockedByPhase        map[string]int `json:"unlocked_by_phase,omitempty"`
}

// LanguageSummary aggregates metrics for one language bucket.
type LanguageSummary struct {
	Language                string `json:"language"`
	Files                   int    `json:"files"`
	Lines                   int    `json:"lines"`
	FariGeneratedFiles      int    `json:"fari_generated_files"`
	FariGeneratedLines      int    `json:"fari_generated_lines"`
	OtherGenVendorFiles     int    `json:"other_gen_vendor_files"`
	OtherGenVendorLines     int    `json:"other_gen_vendor_lines"`
	TestFiles               int    `json:"test_files"`
	TestLines               int    `json:"test_lines"`
	ProdFiles               int    `json:"prod_files"`
	ProdLines               int    `json:"prod_lines"`
	Symbols                 int    `json:"symbols"`
	Fari50EligibleSymbols   int    `json:"fari_5_0_eligible_symbols"`
	Fari50EligibleLines     int    `json:"fari_5_0_eligible_lines"`
	AppEligibleSymbols      int    `json:"app_profile_eligible_symbols"`
	AppEligibleLines        int    `json:"app_profile_eligible_lines"`
	AppBlockedSymbols       int    `json:"app_profile_blocked_symbols"`
	AppBlockedLines         int    `json:"app_profile_blocked_lines"`
	DedupBlockedLinesFari50 int    `json:"dedup_blocked_lines_fari_5_0"`
	DedupBlockedLinesApp    int    `json:"dedup_blocked_lines_app_profile"`
	NativeHostSymbols       int    `json:"native_host_symbols"`
	NativeHostLines         int    `json:"native_host_lines"`
	UnknownSymbols          int    `json:"unknown_symbols"`
	UnknownLines            int    `json:"unknown_lines"`
	NonSymbolLines          int    `json:"non_symbol_lines"`
}

// BlockerSummary summarizes one blocker or host responsibility tag across the scan.
// Note: per-tag line counts can overlap across tags; use ProfileEligibility.DedupBlockedLines
// for the globally deduplicated union.
type BlockerSummary struct {
	Tag               string `json:"tag"`
	Phase             Phase  `json:"phase_resolved"`
	NativeHost        bool   `json:"native_host"`
	BlockedInApp      bool   `json:"blocked_in_app,omitempty"`
	Unknown           bool   `json:"unknown,omitempty"`
	Files             int    `json:"files"`
	Symbols           int    `json:"symbols"`
	RawHits           int    `json:"raw_hits"`
	DeduplicatedLines int    `json:"deduplicated_lines"`
}

// EvidenceStageSummary summarizes files, symbols, and lines per evidence stage.
type EvidenceStageSummary struct {
	Level   EvidenceLevel `json:"level"`
	Files   int           `json:"files"`
	Symbols int           `json:"symbols"`
	Lines   int           `json:"lines"`
}

// DedupContentSummary reports raw vs SHA-256 content-deduplicated footprints.
type DedupContentSummary struct {
	RawFiles            int   `json:"raw_files"`
	RawLines            int   `json:"raw_lines"`
	RawBytes            int64 `json:"raw_bytes"`
	UniqueFiles         int   `json:"unique_files"`
	UniqueLines         int   `json:"unique_lines"`
	UniqueBytes         int64 `json:"unique_bytes"`
	DuplicateFiles      int   `json:"duplicate_files"`
	DuplicateLines      int   `json:"duplicate_lines"`
	FariSourceRawFiles  int   `json:"fari_source_raw_files"`
	FariSourceRawLines  int   `json:"fari_source_raw_lines"`
	FariSourceUniqFiles int   `json:"fari_source_unique_files"`
	FariSourceUniqLines int   `json:"fari_source_unique_lines"`
	FariProdRawFiles    int   `json:"fari_prod_raw_files"`
	FariProdRawLines    int   `json:"fari_prod_raw_lines"`
	FariProdUniqFiles   int   `json:"fari_prod_unique_files"`
	FariProdUniqLines   int   `json:"fari_prod_unique_lines"`
	HWProdRawFiles      int   `json:"hw_prod_raw_files"`
	HWProdRawLines      int   `json:"hw_prod_raw_lines"`
	HWProdUniqFiles     int   `json:"hw_prod_unique_files"`
	HWProdUniqLines     int   `json:"hw_prod_unique_lines"`
}

// ScopeSummary holds the complete aggregate assessment for either all repos
// or the public repository subset.
type ScopeSummary struct {
	Totals                     CategoryStats              `json:"totals"`
	ByCategory                 map[Category]CategoryStats `json:"by_category"`
	ContentDedup               DedupContentSummary        `json:"content_deduplicated"`
	Adoption                   AdoptionMetrics            `json:"adoption_metrics"`
	Fari50Baseline             ProfileEligibility         `json:"fari_5_0_baseline"`
	AppProfile                 ProfileEligibility         `json:"p1_p7_app_profile"`
	EvidenceStages             []EvidenceStageSummary     `json:"evidence_stages"`
	ByLanguage                 []LanguageSummary          `json:"by_language"`
	Blockers                   []BlockerSummary           `json:"blockers"`
	NativeHostResponsibilities []BlockerSummary           `json:"native_host_responsibilities"`
	UnknownReasons             []BlockerSummary           `json:"unknown_reasons,omitempty"`
	MixedRegionFiles           []string                   `json:"mixed_region_files,omitempty"`
}

// Manifest is the canonical JSON output of `faric assess`.
type Manifest struct {
	SchemaVersion       string                `json:"schema_version"`
	ManifestSHA256      string                `json:"manifest_sha256"`
	RootPath            string                `json:"root_path"`
	Mode                string                `json:"mode"` // "repo" or "workspace"
	TargetProfile       TargetProfile         `json:"target_profile"`
	LanguageFilter      []string              `json:"language_filter,omitempty"`
	ReadOnlyVerified    bool                  `json:"read_only_verified"`
	ReadOnlyCheckDetail string                `json:"read_only_check_detail,omitempty"`
	Repositories        []GitRevision         `json:"repositories"`
	ExcludedWorktrees   []ExcludedWorktree    `json:"excluded_worktrees,omitempty"`
	RejectedEvidence    []RejectedEvidencePin `json:"rejected_evidence,omitempty"`
	Summary             ScopeSummary          `json:"summary"`
	PublicSubset        *ScopeSummary         `json:"public_subset,omitempty"`
	Files               []FileAssessment      `json:"files"`
}

func toW5Spans(spans []LineSpan) []assessw5.LineSpan {
	if len(spans) == 0 {
		return nil
	}
	out := make([]assessw5.LineSpan, len(spans))
	for i, s := range spans {
		out[i] = assessw5.LineSpan{StartLine: int64(s.StartLine), EndLine: int64(s.EndLine), Lines: int64(s.Lines)}
	}
	return out
}

func fromW5Spans(spans []assessw5.LineSpan) []LineSpan {
	if len(spans) == 0 {
		return nil
	}
	out := make([]LineSpan, len(spans))
	for i, s := range spans {
		out[i] = LineSpan{StartLine: int(s.StartLine), EndLine: int(s.EndLine), Lines: int(s.Lines)}
	}
	return out
}

func toW5Blockers(blockers []BlockerSpan) ([]assessw5.BlockerInput, bool) {
	out := make([]assessw5.BlockerInput, len(blockers))
	for i, b := range blockers {
		p, t := string(b.Phase), b.Tag
		if len(p) > 64 || !utf8.ValidString(p) || len(t) > 64 || !utf8.ValidString(t) {
			return nil, false
		}
		out[i] = assessw5.BlockerInput{
			StartLine: int64(b.StartLine), EndLine: int64(b.EndLine),
			NativeHost: b.NativeHost, BlockedInApp: b.BlockedInApp, Unknown: b.Unknown,
			Phase: p, Tag: t,
		}
	}
	return out, true
}

// MergeSpans deduplicates overlapping source line intervals into a sorted
// slice of disjoint inclusive intervals [StartLine, EndLine].
// Adjacent spans (e.g. [1,2] and [3,4]) remain distinct intervals unless
// they overlap (next.StartLine <= cur.EndLine), while every line is counted once.
func MergeSpans(spans []LineSpan) []LineSpan {
	if len(spans) == 0 {
		return nil
	}
	if len(spans) <= 4096 {
		res, err := assessw5.TryMergeSpans(toW5Spans(spans))
		if err == nil && res.Ok {
			return fromW5Spans(res.Val)
		}
	}
	return mergeSpansFallback(spans)
}

func mergeSpansFallback(spans []LineSpan) []LineSpan {
	norm := make([]LineSpan, 0, len(spans))
	for _, s := range spans {
		if s.StartLine <= 0 && s.EndLine <= 0 {
			continue
		}
		start, end := max(s.StartLine, 1), s.EndLine
		if end < start {
			end = start
		}
		norm = append(norm, LineSpan{StartLine: start, EndLine: end, Lines: end - start + 1})
	}
	if len(norm) == 0 {
		return nil
	}
	sort.Slice(norm, func(i, j int) bool {
		if norm[i].StartLine != norm[j].StartLine {
			return norm[i].StartLine < norm[j].StartLine
		}
		return norm[i].EndLine < norm[j].EndLine
	})
	merged := []LineSpan{norm[0]}
	for _, s := range norm[1:] {
		last := &merged[len(merged)-1]
		if s.StartLine <= last.EndLine {
			if s.EndLine > last.EndLine {
				last.EndLine = s.EndLine
				last.Lines = last.EndLine - last.StartLine + 1
			}
			continue
		}
		merged = append(merged, s)
	}
	return merged
}

// CountSpanLines returns the total number of unique lines covered by spans
// after merging overlapping intervals.
func CountSpanLines(spans []LineSpan) int {
	if len(spans) == 0 {
		return 0
	}
	if len(spans) <= 4096 {
		res, err := assessw5.TryCountSpanLines(toW5Spans(spans))
		if err == nil && res.Ok {
			return int(res.Val)
		}
	}
	total := 0
	for _, s := range MergeSpans(spans) {
		total += s.Lines
	}
	return total
}

// DeduplicateBlockers computes per-tag and overall deduplicated span totals
// from a list of raw BlockerSpans, constrained optionally to [minLine, maxLine].
func DeduplicateBlockers(blockers []BlockerSpan, minLine, maxLine int) (fari50 []LineSpan, appProfile []LineSpan, rawLines int) {
	if len(blockers) == 0 {
		return nil, nil, 0
	}
	var allF50, allApp []LineSpan
	for off := 0; off < len(blockers); off += 4096 {
		chunk := blockers[off:min(off+4096, len(blockers))]
		in := make([]assessw5.BlockerInput, len(chunk))
		for i, b := range chunk {
			p := string(b.Phase)
			if len(p) > 64 || !utf8.ValidString(p) {
				p = "__other__"
			}
			in[i] = assessw5.BlockerInput{
				StartLine: int64(b.StartLine), EndLine: int64(b.EndLine),
				NativeHost: b.NativeHost, BlockedInApp: b.BlockedInApp, Unknown: b.Unknown, Phase: p,
			}
		}
		res, err := assessw5.TryDeduplicateBlockers(in, int64(minLine), int64(maxLine))
		if err != nil || !res.Ok {
			return deduplicateBlockersOverflowFallback(blockers, minLine, maxLine)
		}
		rawLines += int(res.Val.RawLines)
		allF50 = append(allF50, fromW5Spans(res.Val.Fari50)...)
		allApp = append(allApp, fromW5Spans(res.Val.AppProfile)...)
	}
	if len(blockers) <= 4096 {
		return allF50, allApp, rawLines
	}
	return MergeSpans(allF50), MergeSpans(allApp), rawLines
}

func deduplicateBlockersOverflowFallback(blockers []BlockerSpan, minLine, maxLine int) ([]LineSpan, []LineSpan, int) {
	var allF50, allApp []LineSpan
	rawLines := 0
	for _, b := range blockers {
		st, en := b.StartLine, b.EndLine
		if minLine > 0 && st < minLine {
			st = minLine
		}
		if maxLine > 0 && en > maxLine {
			en = maxLine
		}
		st = max(st, 1)
		en = max(en, st)
		sp := LineSpan{StartLine: st, EndLine: en, Lines: en - st + 1}
		rawLines += sp.Lines
		allF50 = append(allF50, sp)
		if b.NativeHost || b.Phase == PhaseNativeHost || b.BlockedInApp || b.Unknown || b.Phase == PhaseUnsupported || b.Phase == PhaseUnknown {
			allApp = append(allApp, sp)
		}
	}
	return MergeSpans(allF50), MergeSpans(allApp), rawLines
}
