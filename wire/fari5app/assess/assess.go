package assess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/assess/internal/assessw5"
)

var fariDeclRe = regexp.MustCompile(`^(?:export\s+)?(fn|decision|actor|rule|token|type|record|choice|conversation|application|workflow|service|store|route|stylesheet|surface|view|component|scenario)\s+([A-Za-z_][A-Za-z0-9_.-]*)`)

// Assess inspects a repository or multi-repo workspace strictly read-only and
// returns a deterministic, canonical Manifest covering Fari 5.0 baseline and
// P1-P7 Application Profile eligibility.
func Assess(opts Options) (*Manifest, error) {
	if strings.TrimSpace(opts.RootPath) == "" {
		return nil, errors.New("assess: RootPath is required")
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	target := opts.Target
	switch target {
	case "":
		target = ProfileAll
	case ProfileAll, ProfileFari50, ProfileApp:
	default:
		return nil, fmt.Errorf("assess: unsupported TargetProfile %q (want %q, %q, or %q)",
			target, ProfileAll, ProfileFari50, ProfileApp)
	}
	maxBytes := opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}

	absRoot, err := filepath.Abs(opts.RootPath)
	if err != nil {
		return nil, err
	}

	mode, repos, excludedWT, err := discoverRepos(ctx, opts)
	if err != nil {
		return nil, err
	}

	langFilter := make(map[string]bool)
	var filterList []string
	for _, l := range opts.Languages {
		norm := strings.ToLower(strings.TrimSpace(l))
		if norm != "" {
			langFilter[norm] = true
			filterList = append(filterList, norm)
		}
	}
	sort.Strings(filterList)

	var rawFiles []*scannedRawFile
	for ri := range repos {
		r := &repos[ri]
		relPaths, err := listRepoFiles(ctx, r.path, r.isGit, opts.IncludeUntracked)
		if err != nil {
			return nil, fmt.Errorf("assess: list files in %s: %w", r.path, err)
		}
		for _, rel := range relPaths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			fullPath := filepath.Join(r.path, filepath.FromSlash(rel))
			if !r.isGit && r.preSnap.checkValid {
				if stSnap, stErr := statFileSnap(fullPath, false); stErr == nil {
					r.preSnap.fileStats[rel] = stSnap
				} else {
					r.preSnap.checkValid = false
				}
			}
			ext, lang := detectExtAndLang(rel)
			res, err := readFileChecked(fullPath, maxBytes, binaryExts[ext])
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, fmt.Errorf("assess: read %s: %w", fullPath, err)
			}
			var lines []string
			var lineCount, nonblank int
			if res.truncated {
				lines = res.headerLines
				lineCount = res.lineCount
				nonblank = res.nonblank
			} else if !res.isBinary {
				lines, nonblank = splitLines(res.data)
				lineCount = len(lines)
			}
			rawFiles = append(rawFiles, &scannedRawFile{
				repo:      r.rev.Repo,
				repoRoot:  r.path,
				relPath:   rel,
				ext:       ext,
				language:  lang,
				lines:     lines,
				lineCount: lineCount,
				nonblank:  nonblank,
				byteSize:  res.byteSize,
				sha256Hex: res.sha256Hex,
				isBinary:  res.isBinary,
				truncated: res.truncated,
				data:      res.data,
			})
		}
	}

	classifyScannedFiles(rawFiles)

	fileAssessments := make([]FileAssessment, len(rawFiles))
	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	if len(rawFiles) < workers {
		workers = len(rawFiles)
	}
	if workers <= 1 {
		for idx, rf := range rawFiles {
			fileAssessments[idx] = assessOneFile(rf, langFilter)
		}
	} else {
		ch := make(chan int, len(rawFiles))
		for idx := range rawFiles {
			ch <- idx
		}
		close(ch)
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				for idx := range ch {
					rf := rawFiles[idx]
					fileAssessments[idx] = assessOneFile(rf, langFilter)
				}
			}()
		}
		wg.Wait()
	}

	sort.Slice(fileAssessments, func(i, j int) bool {
		if fileAssessments[i].Repo != fileAssessments[j].Repo {
			return fileAssessments[i].Repo < fileAssessments[j].Repo
		}
		return fileAssessments[i].Path < fileAssessments[j].Path
	})

	// Content SHA-256 deduplication across sorted files.
	seenSHA := make(map[string]string, len(fileAssessments))
	for i := range fileAssessments {
		fa := &fileAssessments[i]
		key := fa.Repo + "/" + fa.Path
		if first, dup := seenSHA[fa.SHA256]; dup {
			fa.DuplicateOf = first
		} else {
			seenSHA[fa.SHA256] = key
		}
	}

	rejectedEvidence := applyEvidencePins(fileAssessments, opts.EvidencePins)

	revs := make([]GitRevision, len(repos))
	publicMap := make(map[string]bool, len(repos))
	hasPrivate := false
	for i, r := range repos {
		revs[i] = r.rev
		publicMap[r.rev.Repo] = r.rev.Public
		if !r.rev.Public {
			hasPrivate = true
		}
	}

	summary := buildScopeSummary(fileAssessments, nil)
	var publicSummary *ScopeSummary
	if hasPrivate {
		ps := buildScopeSummary(fileAssessments, publicMap)
		publicSummary = &ps
	}

	roVerified, roDetail := verifyAllReposReadOnly(ctx, repos)

	m := &Manifest{
		SchemaVersion:       SchemaVersion,
		RootPath:            absRoot,
		Mode:                mode,
		TargetProfile:       target,
		LanguageFilter:      filterList,
		ReadOnlyVerified:    roVerified,
		ReadOnlyCheckDetail: roDetail,
		Repositories:        revs,
		ExcludedWorktrees:   excludedWT,
		RejectedEvidence:    rejectedEvidence,
		Summary:             summary,
		PublicSubset:        publicSummary,
		Files:               fileAssessments,
	}
	if err := populateManifestSHA256(m); err != nil {
		return nil, err
	}
	return m, nil
}

func shouldSkipBlockerScan(rf *scannedRawFile) bool {
	if rf.hasMixed {
		return false
	}
	return rf.category == CatHandwrittenCodeTest ||
		rf.category == CatFariGenerated ||
		rf.category == CatOtherGenOrVendor
}

func assessOneFile(rf *scannedRawFile, langFilter map[string]bool) FileAssessment {
	if rf.truncated {
		fa := baseFileAssessment(rf)
		switch rf.category {
		case CatFariSource:
			fa.Fari50EligibleLines = fa.Lines
			fa.AppProfileEligibleLines = fa.Lines
			fa.ParseErrors = []string{"file exceeds max_file_bytes; declaration scan skipped"}
			return fa
		case CatHandwrittenCodeProd:
			fa.ParseErrors = []string{"file exceeds max_file_bytes; symbol scan skipped"}
			if fa.Lines > 0 {
				sym := SymbolAssessment{
					Name:      "<file>",
					Kind:      "module",
					StartLine: 1,
					EndLine:   fa.Lines,
					Lines:     fa.Lines,
					BlockerSpans: []BlockerSpan{{
						Tag:       "unknown_file_exceeds_limit",
						StartLine: 1,
						EndLine:   fa.Lines,
						Phase:     PhaseUnknown,
						Unknown:   true,
						Detail:    "file exceeds max_file_bytes; full SHA-256 and line count computed streaming",
					}},
				}
				finalizeSymbol(&sym, rf.category, false)
				fa.Symbols = []SymbolAssessment{sym}
			}
			finalizeFileFromSymbols(&fa)
			return fa
		default:
			finalizeFileFromSymbols(&fa)
			return fa
		}
	}
	var fa FileAssessment
	shouldAnalyzeSymbols := len(langFilter) == 0 || langFilter[rf.language]
	if shouldAnalyzeSymbols {
		switch rf.language {
		case "go":
			fa = analyzeGoFile(rf)
		case "python":
			fa = analyzePythonFile(rf)
		case "css":
			fa = analyzeCSSFile(rf)
		case "html":
			fa = analyzeHTMLFile(rf)
		case "js", "ts":
			fa = analyzeJSOrTSFile(rf)
		case "fari":
			fa = analyzeFariFile(rf)
		default:
			fa = baseFileAssessment(rf)
			finalizeFileFromSymbols(&fa)
		}
	} else {
		fa = baseFileAssessment(rf)
		finalizeFileFromSymbols(&fa)
	}

	applyMixedRegionsToSymbols(&fa, rf)
	return fa
}

func baseFileAssessment(f *scannedRawFile) FileAssessment {
	return FileAssessment{
		Repo:            f.repo,
		Path:            f.relPath,
		Language:        f.language,
		Ext:             f.ext,
		Category:        f.category,
		FariScope:       f.fariScope,
		OtherSubtype:    f.otherSub,
		Lines:           f.lineCount,
		Nonblank:        f.nonblank,
		Bytes:           f.byteSize,
		SHA256:          f.sha256Hex,
		Truncated:       f.truncated,
		GeneratorMarker: f.genMarker,
		HasMixedRegions: f.hasMixed,
		MixedRegions:    f.mixedRegs,
	}
}

func analyzeFariFile(f *scannedRawFile) FileAssessment {
	fa := baseFileAssessment(f)
	for i, line := range f.lines {
		trim := strings.TrimSpace(line)
		if m := fariDeclRe.FindStringSubmatch(trim); m != nil {
			ln := i + 1
			sym := SymbolAssessment{
				Name:             m[2],
				Kind:             m[1],
				StartLine:        ln,
				EndLine:          ln,
				Lines:            1,
				Fari50Status:     StatusEligible,
				AppProfileStatus: StatusEligible,
				ResolvedInPhase:  PhaseBaseline,
			}
			fa.Symbols = append(fa.Symbols, sym)
		}
	}
	fa.Fari50EligibleLines = fa.Lines
	fa.AppProfileEligibleLines = fa.Lines
	return fa
}

func finalizeSymbol(sym *SymbolAssessment, cat Category, _ bool) {
	respSet := make(map[string]bool)
	for _, b := range sym.BlockerSpans {
		if b.NativeHost || b.Phase == PhaseNativeHost {
			respSet[b.Tag] = true
		}
	}
	if len(respSet) > 0 {
		resps := make([]string, 0, len(respSet))
		for k := range respSet {
			resps = append(resps, k)
		}
		sort.Strings(resps)
		sym.NativeResponsibilities = resps
	}

	catStr := string(cat)
	if len(sym.BlockerSpans) <= 4096 && len(catStr) <= 64 && utf8.ValidString(catStr) {
		if bIn, ok := toW5Blockers(sym.BlockerSpans); ok {
			res, err := assessw5.TryFinalizeSymbol(int64(sym.StartLine), int64(sym.EndLine), catStr, bIn)
			if err != nil {
				panic(fmt.Sprintf("assessw5.TryFinalizeSymbol: %v", err))
			}
			if res.Ok {
				out := res.Val
				sym.StartLine = int(out.StartLine)
				sym.EndLine = int(out.EndLine)
				sym.Lines = int(out.Lines)
				sym.DedupBlockerSpansFari50 = fromW5Spans(out.Fari50Spans)
				sym.DedupBlockerSpansApp = fromW5Spans(out.AppSpans)
				sym.RawBlockerLines = int(out.RawBlockerLines)
				sym.DedupBlockedLinesFari50 = int(out.DedupBlockedFari50)
				sym.DedupBlockedLinesApp = int(out.DedupBlockedApp)
				sym.OverlapDedupedLinesFari50 = int(out.OverlapDedupedFari50)
				sym.OverlapDedupedLinesApp = int(out.OverlapDedupedApp)
				sym.Fari50Status = SymbolStatus(out.Fari50Status)
				sym.AppProfileStatus = SymbolStatus(out.AppProfileStatus)
				if out.ResolvedInPhase != "" {
					sym.ResolvedInPhase = Phase(out.ResolvedInPhase)
				}
				sym.EvidenceLevel = EvidenceLevel(out.EvidenceLevel)
				return
			}
		}
	}
	finalizeSymbolFallback(sym, cat)
}

func finalizeSymbolFallback(sym *SymbolAssessment, cat Category) {
	if sym.StartLine <= 0 {
		sym.StartLine = 1
	}
	if sym.EndLine < sym.StartLine {
		sym.EndLine = sym.StartLine
	}
	sym.Lines = sym.EndLine - sym.StartLine + 1
	f50, app, rawAll := DeduplicateBlockers(sym.BlockerSpans, sym.StartLine, sym.EndLine)
	rawApp, maxPhase := 0, PhaseBaseline
	var hasNativeHost, hasUnknown, hasAppBlocked bool
	for _, b := range sym.BlockerSpans {
		isHost := b.NativeHost || b.Phase == PhaseNativeHost
		isUnknown := b.Unknown || b.Phase == PhaseUnknown
		isAppBlocked := b.BlockedInApp || b.Phase == PhaseUnsupported
		switch {
		case isHost:
			hasNativeHost = true
		case isUnknown:
			hasUnknown = true
		case isAppBlocked:
			hasAppBlocked = true
		case phaseRank(b.Phase) > phaseRank(maxPhase):
			maxPhase = b.Phase
		}
		if isHost || isUnknown || isAppBlocked {
			s, e := max(b.StartLine, sym.StartLine), min(b.EndLine, sym.EndLine)
			if e >= s {
				rawApp += e - s + 1
			}
		}
	}
	sym.DedupBlockerSpansFari50, sym.DedupBlockerSpansApp, sym.RawBlockerLines = f50, app, rawAll
	sym.DedupBlockedLinesFari50, sym.DedupBlockedLinesApp = CountSpanLines(f50), CountSpanLines(app)
	sym.OverlapDedupedLinesFari50 = rawAll - sym.DedupBlockedLinesFari50
	if rawApp >= sym.DedupBlockedLinesApp {
		sym.OverlapDedupedLinesApp = rawApp - sym.DedupBlockedLinesApp
	}
	switch {
	case cat == CatFariGenerated || cat == CatOtherGenOrVendor:
		sym.Fari50Status, sym.AppProfileStatus, sym.EvidenceLevel = StatusGenerated, StatusGenerated, EvidenceNone
	case cat == CatHandwrittenCodeTest:
		sym.Fari50Status, sym.AppProfileStatus, sym.EvidenceLevel = StatusTest, StatusTest, EvidenceNone
	case hasNativeHost:
		sym.Fari50Status, sym.AppProfileStatus, sym.ResolvedInPhase, sym.EvidenceLevel = StatusNativeHost, StatusNativeHost, PhaseNativeHost, EvidenceNone
	case hasUnknown:
		sym.Fari50Status, sym.AppProfileStatus, sym.ResolvedInPhase, sym.EvidenceLevel = StatusUnknown, StatusUnknown, PhaseUnknown, EvidenceNone
	case hasAppBlocked:
		sym.Fari50Status, sym.AppProfileStatus, sym.ResolvedInPhase, sym.EvidenceLevel = StatusBlocked, StatusBlocked, PhaseUnsupported, EvidenceNone
	case len(sym.BlockerSpans) == 0:
		sym.Fari50Status, sym.AppProfileStatus, sym.ResolvedInPhase, sym.EvidenceLevel = StatusEligible, StatusEligible, PhaseBaseline, EvidenceCandidate
	default:
		sym.Fari50Status, sym.AppProfileStatus, sym.ResolvedInPhase, sym.EvidenceLevel = StatusBlocked, StatusEligible, maxPhase, EvidenceCandidate
	}
}

func authoredCategoryForPath(relPath string) Category {
	if isDocsPath(relPath) || isTestCodePath(relPath) {
		return CatHandwrittenCodeTest
	}
	return CatHandwrittenCodeProd
}

func mixedRegionSplit(fa *FileAssessment) (authoredLines, genLines int, ok bool) {
	if !fa.HasMixedRegions || len(fa.MixedRegions) == 0 || fa.Lines <= 0 {
		return 0, 0, false
	}
	for _, reg := range fa.MixedRegions {
		if reg.Kind == "authored" {
			authoredLines += reg.Lines
		}
	}
	if authoredLines <= 0 || authoredLines >= fa.Lines {
		return 0, 0, false
	}
	return authoredLines, fa.Lines - authoredLines, true
}

func applyMixedRegionsToSymbols(fa *FileAssessment, rf *scannedRawFile) {
	if !rf.hasMixed || len(rf.mixedRegs) == 0 {
		return
	}
	authoredCat := authoredCategoryForPath(rf.relPath)
	recomputed := false
	for i := range fa.Symbols {
		sym := &fa.Symbols[i]
		inAuthored := false
		inGenerated := false
		for _, reg := range rf.mixedRegs {
			if sym.StartLine >= reg.StartLine && sym.EndLine <= reg.EndLine {
				if reg.Kind == "authored" {
					inAuthored = true
					break
				}
				if reg.Kind == "generated" {
					inGenerated = true
					break
				}
			}
		}
		if inAuthored && sym.AppProfileStatus == StatusGenerated {
			finalizeSymbol(sym, authoredCat, true)
			recomputed = true
		} else if inGenerated && sym.AppProfileStatus != StatusGenerated {
			finalizeSymbol(sym, CatFariGenerated, true)
			recomputed = true
		}
	}
	if recomputed {
		finalizeFileFromSymbols(fa)
	}
}

func finalizeFileFromSymbols(fa *FileAssessment) {
	if fa.Category == CatFariSource {
		return
	}
	var allF50, allApp []LineSpan
	rawF50 := 0
	respSet := make(map[string]bool)

	if authLines, _, split := mixedRegionSplit(fa); split {
		if len(fa.Symbols) == 0 {
			fa.Fari50EligibleLines = 0
			fa.AppProfileEligibleLines = 0
			fa.AppProfileBlockedLines = 0
			fa.NativeHostLines = 0
			fa.NonSymbolLines = 0
			fa.RawBlockerLines = 0
			fa.DedupBlockedLinesFari50 = 0
			fa.DedupBlockedLinesApp = 0
			if authoredCategoryForPath(fa.Path) == CatHandwrittenCodeProd {
				fa.UnknownLines = authLines
			} else {
				fa.UnknownLines = 0
			}
			return
		}
	} else if fa.Category == CatHandwrittenCodeProd && len(fa.Symbols) == 0 {
		fa.Fari50EligibleLines = 0
		fa.AppProfileEligibleLines = 0
		fa.AppProfileBlockedLines = 0
		fa.NativeHostLines = 0
		fa.UnknownLines = fa.Lines
		fa.NonSymbolLines = 0
		fa.RawBlockerLines = 0
		fa.DedupBlockedLinesFari50 = 0
		fa.DedupBlockedLinesApp = 0
		return
	}

	var f50EligSpans, appEligSpans, appBlockedSpans, nativeSpans, unknownSpans []LineSpan
	for _, sym := range fa.Symbols {
		allF50 = append(allF50, sym.DedupBlockerSpansFari50...)
		allApp = append(allApp, sym.DedupBlockerSpansApp...)
		rawF50 += sym.RawBlockerLines
		s := LineSpan{StartLine: sym.StartLine, EndLine: sym.EndLine}
		if sym.Fari50Status == StatusEligible {
			f50EligSpans = append(f50EligSpans, s)
		}
		switch sym.AppProfileStatus {
		case StatusEligible:
			appEligSpans = append(appEligSpans, s)
		case StatusBlocked:
			appBlockedSpans = append(appBlockedSpans, s)
		case StatusNativeHost:
			nativeSpans = append(nativeSpans, s)
		case StatusUnknown:
			unknownSpans = append(unknownSpans, s)
		}
		for _, r := range sym.NativeResponsibilities {
			respSet[r] = true
		}
	}

	// Partition symbol lines disjointly with priority: native_host > unknown > blocked > eligible.
	authLines, _, split := mixedRegionSplit(fa)
	authoredProd := split && authoredCategoryForPath(fa.Path) == CatHandwrittenCodeProd
	usedFariPart := false
	totalBucketSpans := len(nativeSpans) + len(unknownSpans) + len(appBlockedSpans) + max(len(appEligSpans), len(f50EligSpans))
	if totalBucketSpans <= 4096 {
		res, err := assessw5.TryPartitionFileLines(assessw5.FileLinePartitionIn{
			FileLines:      int64(fa.Lines),
			IsProdCat:      fa.Category == CatHandwrittenCodeProd,
			HasMixedSplit:  split,
			AuthoredLines:  int64(authLines),
			AuthoredIsProd: authoredProd,
			F50Elig:        toW5Spans(f50EligSpans),
			AppElig:        toW5Spans(appEligSpans),
			AppBlocked:     toW5Spans(appBlockedSpans),
			NativeSpans:    toW5Spans(nativeSpans),
			UnknownSpans:   toW5Spans(unknownSpans),
		})
		if err != nil {
			panic(fmt.Sprintf("assessw5.TryPartitionFileLines: %v", err))
		}
		if res.Ok {
			out := res.Val
			fa.Fari50EligibleLines = int(out.Fari50EligibleLines)
			fa.AppProfileEligibleLines = int(out.AppProfileEligibleLines)
			fa.AppProfileBlockedLines = int(out.AppProfileBlockedLines)
			fa.NativeHostLines = int(out.NativeHostLines)
			fa.UnknownLines = int(out.UnknownLines)
			fa.NonSymbolLines = int(out.NonSymbolLines)
			usedFariPart = true
		}
	}
	if !usedFariPart {
		nativeLines := CountSpanLines(nativeSpans)
		natUnk := append(append([]LineSpan(nil), nativeSpans...), unknownSpans...)
		unknownLines := CountSpanLines(natUnk) - nativeLines
		blkBase := append(append([]LineSpan(nil), natUnk...), appBlockedSpans...)
		blkAll := CountSpanLines(blkBase)
		blockedLines := blkAll - nativeLines - unknownLines
		eligApp := CountSpanLines(append(append([]LineSpan(nil), blkBase...), appEligSpans...)) - blkAll
		eligF50 := CountSpanLines(append(append([]LineSpan(nil), blkBase...), f50EligSpans...)) - blkAll
		clamp := func(v int) int { return min(max(v, 0), fa.Lines) }
		fa.Fari50EligibleLines, fa.AppProfileEligibleLines = clamp(eligF50), clamp(eligApp)
		fa.AppProfileBlockedLines, fa.NativeHostLines, fa.UnknownLines = clamp(blockedLines), clamp(nativeLines), clamp(unknownLines)
		covered := min(fa.AppProfileEligibleLines+fa.AppProfileBlockedLines+fa.NativeHostLines+fa.UnknownLines, fa.Lines)
		if split {
			if authoredProd && authLines > covered {
				fa.NonSymbolLines = authLines - covered
			} else {
				fa.NonSymbolLines = 0
			}
		} else if fa.Category == CatHandwrittenCodeProd {
			fa.NonSymbolLines = fa.Lines - covered
		} else {
			fa.NonSymbolLines = 0
		}
	}
	fa.RawBlockerLines = rawF50
	fa.DedupBlockedLinesFari50 = CountSpanLines(allF50)
	fa.DedupBlockedLinesApp = CountSpanLines(allApp)
	if len(respSet) > 0 {
		resps := make([]string, 0, len(respSet))
		for k := range respSet {
			resps = append(resps, k)
		}
		sort.Strings(resps)
		fa.NativeResponsibilities = resps
	}
}

func phaseRank(p Phase) int {
	s := string(p)
	if len(s) > 64 || !utf8.ValidString(s) {
		return 10
	}
	r, err := assessw5.TryPhaseRank(s)
	if err != nil {
		panic(fmt.Sprintf("assessw5.TryPhaseRank: %v", err))
	}
	return int(r)
}

func buildScopeSummary(files []FileAssessment, includeRepo map[string]bool) ScopeSummary {
	byCat := map[Category]CategoryStats{
		CatFariSource:          {},
		CatFariGenerated:       {},
		CatOtherGenOrVendor:    {},
		CatHandwrittenCodeProd: {},
		CatHandwrittenCodeTest: {},
		CatConfigAndData:       {},
		CatDocsAndMeta:         {},
	}
	var totals CategoryStats

	var dedup DedupContentSummary
	seenAll := make(map[string]bool)
	seenFari := make(map[string]bool)
	seenFariProd := make(map[string]bool)
	seenLiveFariProd := make(map[string]bool)
	seenHWProd := make(map[string]bool)
	seenRetiredSHA := make(map[string]bool)

	var (
		liveFariProdLines       int
		liveFariProdUniqueLines int
		attestedCoverageLines   int
		fariProdLines           int
		nonProdFariLines        int
		fariGenLines            int
		hwProdLines             int
		hwTestLines             int
		otherGenCodeLines       int
		nativeRetiredTotal      int
		nativeRetiredUnique     int
	)

	var f50Elig, appElig ProfileEligibility
	f50Elig.UnlockedByPhase = map[string]int{}
	appElig.UnlockedByPhase = map[string]int{}

	type stageAgg struct {
		files   int
		symbols int
		lines   int
	}
	stages := map[EvidenceLevel]*stageAgg{
		EvidenceCandidate:        {},
		EvidenceCompiles:         {},
		EvidenceReplayEquivalent: {},
		EvidenceLiveReplacement:  {},
	}

	langMap := make(map[string]*LanguageSummary)
	ensureLang := func(lang string) *LanguageSummary {
		if ls, ok := langMap[lang]; ok {
			return ls
		}
		ls := &LanguageSummary{Language: lang}
		langMap[lang] = ls
		return ls
	}

	type tagAgg struct {
		phase        Phase
		nativeHost   bool
		blockedInApp bool
		unknown      bool
		files        map[string]bool
		symbols      int
		rawHits      int
		dedupLines   int
	}
	tagMap := make(map[string]*tagAgg)
	var mixedFiles []string

	accumulateHWProd := func(fa *FileAssessment, ls *LanguageSummary, prodLines, symCount int, skipGenerated bool) {
		hwProdLines += prodLines
		dedup.HWProdRawFiles++
		dedup.HWProdRawLines += prodLines
		isUniqHW := !seenHWProd[fa.SHA256]
		if isUniqHW {
			seenHWProd[fa.SHA256] = true
			dedup.HWProdUniqFiles++
			dedup.HWProdUniqLines += prodLines
		}
		nativeRetiredTotal += fa.AttestedNativeLinesRetired
		if fa.AttestedNativeLinesRetired > 0 && !seenRetiredSHA[fa.SHA256] {
			seenRetiredSHA[fa.SHA256] = true
			nativeRetiredUnique += fa.AttestedNativeLinesRetired
		}

		ls.ProdLines += prodLines
		ls.Symbols += symCount
		ls.Fari50EligibleLines += fa.Fari50EligibleLines
		ls.AppEligibleLines += fa.AppProfileEligibleLines
		ls.AppBlockedLines += fa.AppProfileBlockedLines
		ls.DedupBlockedLinesFari50 += fa.DedupBlockedLinesFari50
		ls.DedupBlockedLinesApp += fa.DedupBlockedLinesApp
		ls.NativeHostLines += fa.NativeHostLines
		ls.UnknownLines += fa.UnknownLines
		ls.NonSymbolLines += fa.NonSymbolLines

		if fa.Fari50EligibleLines > 0 {
			f50Elig.EligibleFiles++
			f50Elig.EligibleLines += fa.Fari50EligibleLines
			if isUniqHW {
				f50Elig.EligibleUniqueLines += fa.Fari50EligibleLines
			}
		}
		if fa.AppProfileEligibleLines > 0 {
			appElig.EligibleFiles++
			appElig.EligibleLines += fa.AppProfileEligibleLines
			if isUniqHW {
				appElig.EligibleUniqueLines += fa.AppProfileEligibleLines
			}
		}
		f50BlockedLines := (fa.AppProfileEligibleLines - fa.Fari50EligibleLines) + fa.AppProfileBlockedLines
		if f50BlockedLines < 0 {
			f50BlockedLines = 0
		}
		f50Elig.BlockedLines += f50BlockedLines
		f50Elig.NativeHostLines += fa.NativeHostLines
		f50Elig.UnknownLines += fa.UnknownLines
		f50Elig.NonSymbolOverheadLines += fa.NonSymbolLines

		appElig.BlockedLines += fa.AppProfileBlockedLines
		appElig.NativeHostLines += fa.NativeHostLines
		appElig.UnknownLines += fa.UnknownLines
		appElig.NonSymbolOverheadLines += fa.NonSymbolLines

		f50Elig.RawBlockerLines += fa.RawBlockerLines
		f50Elig.DedupBlockedLines += fa.DedupBlockedLinesFari50
		appElig.DedupBlockedLines += fa.DedupBlockedLinesApp

		if st, ok := stages[fa.EvidenceLevel]; ok && fa.AppProfileEligibleLines > 0 {
			st.files++
		}

		fileKey := fa.Repo + "/" + fa.Path
		perFileTagSpans := make(map[string][]LineSpan)

		for _, sym := range fa.Symbols {
			if skipGenerated && sym.AppProfileStatus == StatusGenerated {
				continue
			}
			switch sym.Fari50Status {
			case StatusEligible:
				f50Elig.EligibleSymbols++
				ls.Fari50EligibleSymbols++
			case StatusBlocked:
				f50Elig.BlockedSymbols++
			case StatusNativeHost:
				f50Elig.NativeHostSymbols++
			case StatusUnknown:
				f50Elig.UnknownSymbols++
			}

			switch sym.AppProfileStatus {
			case StatusEligible:
				appElig.EligibleSymbols++
				ls.AppEligibleSymbols++
				if sym.Fari50Status == StatusBlocked && sym.ResolvedInPhase != "" {
					appElig.UnlockedByPhase[string(sym.ResolvedInPhase)] += sym.Lines
				}
				if st, ok := stages[sym.EvidenceLevel]; ok {
					st.symbols++
					st.lines += sym.Lines
				}
				if EvidenceRank(sym.EvidenceLevel) >= EvidenceRank(EvidenceCompiles) {
					attestedCoverageLines += sym.Lines
				}
			case StatusBlocked:
				appElig.BlockedSymbols++
				ls.AppBlockedSymbols++
			case StatusNativeHost:
				appElig.NativeHostSymbols++
				ls.NativeHostSymbols++
			case StatusUnknown:
				appElig.UnknownSymbols++
				ls.UnknownSymbols++
			}

			appElig.RawBlockerLines += sym.DedupBlockedLinesApp + sym.OverlapDedupedLinesApp

			seenSymTags := make(map[string]bool)
			for _, b := range sym.BlockerSpans {
				agg, ok := tagMap[b.Tag]
				if !ok {
					agg = &tagAgg{
						phase:        b.Phase,
						nativeHost:   b.NativeHost || b.Phase == PhaseNativeHost,
						blockedInApp: b.BlockedInApp || b.Phase == PhaseUnsupported,
						unknown:      b.Unknown || b.Phase == PhaseUnknown,
						files:        make(map[string]bool),
					}
					tagMap[b.Tag] = agg
				}
				agg.files[fileKey] = true
				agg.rawHits++
				if !seenSymTags[b.Tag] {
					seenSymTags[b.Tag] = true
					agg.symbols++
				}
				perFileTagSpans[b.Tag] = append(perFileTagSpans[b.Tag], LineSpan{
					StartLine: b.StartLine,
					EndLine:   b.EndLine,
				})
			}
		}
		for tag, spans := range perFileTagSpans {
			tagMap[tag].dedupLines += CountSpanLines(spans)
		}
	}

	for _, fa := range files {
		if includeRepo != nil && !includeRepo[fa.Repo] {
			continue
		}

		totals.Files++
		totals.Lines += fa.Lines
		totals.Nonblank += fa.Nonblank
		totals.Bytes += fa.Bytes

		dedup.RawFiles++
		dedup.RawLines += fa.Lines
		dedup.RawBytes += fa.Bytes
		if !seenAll[fa.SHA256] {
			seenAll[fa.SHA256] = true
			dedup.UniqueFiles++
			dedup.UniqueLines += fa.Lines
			dedup.UniqueBytes += fa.Bytes
		} else {
			dedup.DuplicateFiles++
			dedup.DuplicateLines += fa.Lines
		}

		if fa.HasMixedRegions {
			mixedFiles = append(mixedFiles, fa.Repo+"/"+fa.Path)
		}

		ls := ensureLang(fa.Language)
		ls.Files++
		ls.Lines += fa.Lines

		if authLines, genLines, split := mixedRegionSplit(&fa); split {
			authoredCat := authoredCategoryForPath(fa.Path)
			authNonblank := (fa.Nonblank * authLines) / fa.Lines
			genNonblank := fa.Nonblank - authNonblank
			authBytes := (fa.Bytes * int64(authLines)) / int64(fa.Lines)
			genBytes := fa.Bytes - authBytes

			// Count the mixed file once under its primary category while splitting
			// lines, nonblank, and bytes accurately between Fari-generated and authored.
			cs := byCat[fa.Category]
			cs.Files++
			byCat[fa.Category] = cs

			gCat := byCat[CatFariGenerated]
			gCat.Lines += genLines
			gCat.Nonblank += genNonblank
			gCat.Bytes += genBytes
			byCat[CatFariGenerated] = gCat

			aCat := byCat[authoredCat]
			aCat.Lines += authLines
			aCat.Nonblank += authNonblank
			aCat.Bytes += authBytes
			byCat[authoredCat] = aCat

			if fa.Category == CatFariGenerated {
				ls.FariGeneratedFiles++
			} else if authoredCat == CatHandwrittenCodeTest {
				ls.TestFiles++
			} else {
				ls.ProdFiles++
			}

			fariGenLines += genLines
			ls.FariGeneratedLines += genLines

			authoredSymCount := 0
			for _, sym := range fa.Symbols {
				if sym.AppProfileStatus != StatusGenerated {
					authoredSymCount++
				}
			}

			if authoredCat == CatHandwrittenCodeTest {
				hwTestLines += authLines
				ls.TestLines += authLines
				ls.Symbols += authoredSymCount
				continue
			}

			accumulateHWProd(&fa, ls, authLines, authoredSymCount, true)
			continue
		}

		cs := byCat[fa.Category]
		cs.Files++
		cs.Lines += fa.Lines
		cs.Nonblank += fa.Nonblank
		cs.Bytes += fa.Bytes
		byCat[fa.Category] = cs

		switch fa.Category {
		case CatFariSource:
			nativeRetiredTotal += fa.AttestedNativeLinesRetired
			if fa.AttestedNativeLinesRetired > 0 && !seenRetiredSHA[fa.SHA256] {
				seenRetiredSHA[fa.SHA256] = true
				nativeRetiredUnique += fa.AttestedNativeLinesRetired
			}
			dedup.FariSourceRawFiles++
			dedup.FariSourceRawLines += fa.Lines
			if !seenFari[fa.SHA256] {
				seenFari[fa.SHA256] = true
				dedup.FariSourceUniqFiles++
				dedup.FariSourceUniqLines += fa.Lines
			}
			if fa.FariScope == "prod_or_site" {
				fariProdLines += fa.Lines
				dedup.FariProdRawFiles++
				dedup.FariProdRawLines += fa.Lines
				isUniqProd := !seenFariProd[fa.SHA256]
				if isUniqProd {
					seenFariProd[fa.SHA256] = true
					dedup.FariProdUniqFiles++
					dedup.FariProdUniqLines += fa.Lines
				}
				if fa.EvidenceLevel == EvidenceLiveReplacement {
					liveFariProdLines += fa.Lines
					if !seenLiveFariProd[fa.SHA256] {
						seenLiveFariProd[fa.SHA256] = true
						liveFariProdUniqueLines += fa.Lines
					}
				}
				if EvidenceRank(fa.EvidenceLevel) >= EvidenceRank(EvidenceCompiles) {
					attestedCoverageLines += fa.Lines
				}
				ls.ProdFiles++
				ls.ProdLines += fa.Lines
				ls.Symbols += len(fa.Symbols)
				ls.Fari50EligibleSymbols += len(fa.Symbols)
				ls.Fari50EligibleLines += fa.Lines
				ls.AppEligibleSymbols += len(fa.Symbols)
				ls.AppEligibleLines += fa.Lines
				if st, ok := stages[fa.EvidenceLevel]; ok {
					st.files++
					st.symbols += len(fa.Symbols)
					st.lines += fa.Lines
				}
			} else {
				nonProdFariLines += fa.Lines
				ls.TestFiles++
				ls.TestLines += fa.Lines
				ls.Symbols += len(fa.Symbols)
			}
		case CatFariGenerated:
			fariGenLines += fa.Lines
			ls.FariGeneratedFiles++
			ls.FariGeneratedLines += fa.Lines
		case CatOtherGenOrVendor:
			if fa.OtherSubtype == "other_generated_code" {
				otherGenCodeLines += fa.Lines
			}
			ls.OtherGenVendorFiles++
			ls.OtherGenVendorLines += fa.Lines
		case CatHandwrittenCodeTest:
			hwTestLines += fa.Lines
			ls.TestFiles++
			ls.TestLines += fa.Lines
			ls.Symbols += len(fa.Symbols)
		case CatHandwrittenCodeProd:
			ls.ProdFiles++
			accumulateHWProd(&fa, ls, fa.Lines, len(fa.Symbols), false)
		}
	}

	if f50Elig.RawBlockerLines >= f50Elig.DedupBlockedLines {
		f50Elig.OverlapDedupedLines = f50Elig.RawBlockerLines - f50Elig.DedupBlockedLines
	}
	if appElig.RawBlockerLines >= appElig.DedupBlockedLines {
		appElig.OverlapDedupedLines = appElig.RawBlockerLines - appElig.DedupBlockedLines
	}
	if hwProdLines > 0 {
		f50Elig.PctEligibleOfHWProd = round2(100.0 * float64(f50Elig.EligibleLines) / float64(hwProdLines))
		appElig.PctEligibleOfHWProd = round2(100.0 * float64(appElig.EligibleLines) / float64(hwProdLines))
	}

	totalMaintained := fariProdLines + hwProdLines
	allCodeDenom := byCat[CatFariSource].Lines + fariGenLines + otherGenCodeLines + hwProdLines + hwTestLines

	adoption := AdoptionMetrics{
		AttestedLiveFariLines:            liveFariProdLines,
		AttestedLiveFariUniqueLines:      liveFariProdUniqueLines,
		AttestedCoverageLines:            attestedCoverageLines,
		AttestedNativeLinesRetired:       nativeRetiredTotal,
		AttestedNativeLinesRetiredUnique: nativeRetiredUnique,
		NewFariLines:                     fariProdLines,
		NewFariUniqueLines:               dedup.FariProdUniqLines,
		RemainingHostCodeLines:           hwProdLines,
		RemainingHostCodeUniqueLines:     dedup.HWProdUniqLines,
		TotalMaintainedSizeLines:         totalMaintained,
		FariGeneratedLines:               fariGenLines,
		TestLinesExcluded:                hwTestLines,
		NonProdCodeExcludedLines:         hwTestLines + nonProdFariLines,
		UnassessedUnknownLines:           appElig.UnknownLines + appElig.NonSymbolOverheadLines,
	}
	if totalMaintained > 0 {
		adoption.AdoptionScorePct = round2(100.0 * float64(liveFariProdLines) / float64(totalMaintained))
		adoption.AuthoredFariProdSharePct = round2(100.0 * float64(fariProdLines) / float64(totalMaintained))
		// Gap to 50% at 1:1 replacement and 0.6:1 Fari-to-native line compression,
		// anchored strictly on attested live-replacement Fari lines vs maintained total.
		half := int(math.Ceil(float64(totalMaintained) / 2.0))
		if half > liveFariProdLines {
			adoption.GapTo50PctLines1To1 = half - liveFariProdLines
		}
		if totalMaintained > 2*liveFariProdLines {
			// (L + 0.6*N) >= 0.5*(F + H - 0.4*N) => 0.8*N >= 0.5*(F+H) - L => N = 0.625*(F + H - 2*L)
			adoption.GapTo50PctLines06Ratio = int(math.Ceil(0.625 * float64(totalMaintained-2*liveFariProdLines)))
		}
		adoption.EligibleUpperBoundFari50Pct = round2(100.0 * float64(fariProdLines+f50Elig.EligibleLines) / float64(totalMaintained))
		adoption.EligibleUpperBoundAppPct = round2(100.0 * float64(fariProdLines+appElig.EligibleLines) / float64(totalMaintained))
		adoption.PotentialFari50BaselinePct = adoption.EligibleUpperBoundFari50Pct
		adoption.PotentialAppProfilePct = adoption.EligibleUpperBoundAppPct
	}
	if uniqMaint := dedup.FariProdUniqLines + dedup.HWProdUniqLines; uniqMaint > 0 {
		adoption.AuthoredFariProdUniqueSharePct = round2(100.0 * float64(dedup.FariProdUniqLines) / float64(uniqMaint))
	}
	if allCodeDenom > 0 {
		adoption.AdoptionAllCodePct = round2(100.0 * float64(liveFariProdLines) / float64(allCodeDenom))
	}

	var evidenceOut []EvidenceStageSummary
	for _, lvl := range []EvidenceLevel{EvidenceCandidate, EvidenceCompiles, EvidenceReplayEquivalent, EvidenceLiveReplacement} {
		st := stages[lvl]
		evidenceOut = append(evidenceOut, EvidenceStageSummary{
			Level:   lvl,
			Files:   st.files,
			Symbols: st.symbols,
			Lines:   st.lines,
		})
	}

	var langList []LanguageSummary
	for _, ls := range langMap {
		langList = append(langList, *ls)
	}
	sort.Slice(langList, func(i, j int) bool {
		if langList[i].Lines != langList[j].Lines {
			return langList[i].Lines > langList[j].Lines
		}
		return langList[i].Language < langList[j].Language
	})

	var blockers, hostResps, unknownReasons []BlockerSummary
	for tag, agg := range tagMap {
		bs := BlockerSummary{
			Tag:               tag,
			Phase:             agg.phase,
			NativeHost:        agg.nativeHost,
			BlockedInApp:      agg.blockedInApp,
			Unknown:           agg.unknown,
			Files:             len(agg.files),
			Symbols:           agg.symbols,
			RawHits:           agg.rawHits,
			DeduplicatedLines: agg.dedupLines,
		}
		switch {
		case agg.nativeHost:
			hostResps = append(hostResps, bs)
		case agg.unknown:
			unknownReasons = append(unknownReasons, bs)
		default:
			blockers = append(blockers, bs)
		}
	}
	sortBlockerSummaries(blockers)
	sortBlockerSummaries(hostResps)
	sortBlockerSummaries(unknownReasons)
	sort.Strings(mixedFiles)

	return ScopeSummary{
		Totals:                     totals,
		ByCategory:                 byCat,
		ContentDedup:               dedup,
		Adoption:                   adoption,
		Fari50Baseline:             f50Elig,
		AppProfile:                 appElig,
		EvidenceStages:             evidenceOut,
		ByLanguage:                 langList,
		Blockers:                   blockers,
		NativeHostResponsibilities: hostResps,
		UnknownReasons:             unknownReasons,
		MixedRegionFiles:           mixedFiles,
	}
}

func sortBlockerSummaries(list []BlockerSummary) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].DeduplicatedLines != list[j].DeduplicatedLines {
			return list[i].DeduplicatedLines > list[j].DeduplicatedLines
		}
		return list[i].Tag < list[j].Tag
	})
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func populateManifestSHA256(m *Manifest) error {
	copyM := *m
	copyM.ManifestSHA256 = ""
	raw, err := json.Marshal(&copyM)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	m.ManifestSHA256 = hex.EncodeToString(sum[:])
	return nil
}

// MarshalCanonicalJSON encodes the locked assessment manifest deterministically.
func MarshalCanonicalJSON(m *Manifest) ([]byte, error) {
	if m == nil {
		return nil, errors.New("assess: nil manifest")
	}
	if m.ManifestSHA256 == "" {
		if err := populateManifestSHA256(m); err != nil {
			return nil, err
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// FormatMarkdown renders a concise, human-readable summary report of m.
func FormatMarkdown(m *Manifest) string {
	if m == nil {
		return ""
	}
	var b strings.Builder
	s := m.Summary
	a := s.Adoption

	b.WriteString("# `faric assess` Codebase Eligibility Report\n\n")
	if m.ReadOnlyCheckDetail != "" {
		fmt.Fprintf(&b, "- **Schema:** `%s` | **Target:** `%s` | **Mode:** `%s` | **Read-Only Verified:** `%t` (`%s`)\n",
			m.SchemaVersion, m.TargetProfile, m.Mode, m.ReadOnlyVerified, m.ReadOnlyCheckDetail)
	} else {
		fmt.Fprintf(&b, "- **Schema:** `%s` | **Target:** `%s` | **Mode:** `%s` | **Read-Only Verified:** `%t`\n",
			m.SchemaVersion, m.TargetProfile, m.Mode, m.ReadOnlyVerified)
	}
	fmt.Fprintf(&b, "- **Root:** `%s`\n", m.RootPath)
	fmt.Fprintf(&b, "- **Manifest SHA-256:** `%s`\n\n", m.ManifestSHA256)

	b.WriteString("## 1. Git Revision Pins\n\n")
	b.WriteString("| Repository | Branch | HEAD SHA | Dirty | Worktree | Scope |\n")
	b.WriteString("|---|---|---|---:|---|---|\n")
	for _, r := range m.Repositories {
		sha := r.HeadSHA
		if sha == "" {
			sha = "(unversioned)"
		}
		br := r.Branch
		if br == "" {
			br = "-"
		}
		wt := "primary"
		if r.IsLinkedWorktree {
			wt = "linked"
		}
		scope := "public"
		if !r.Public {
			scope = "private"
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | %t (%d) | %s | %s |\n",
			r.Repo, br, sha, r.Dirty, r.DirtyEntries, wt, scope)
	}
	if len(m.ExcludedWorktrees) > 0 {
		b.WriteString("\n**Excluded Duplicate Worktrees:**\n")
		for _, ew := range m.ExcludedWorktrees {
			fmt.Fprintf(&b, "- `%s` (`%s`): %s\n", ew.Repo, ew.HeadSHA, ew.Reason)
		}
	}

	b.WriteString("\n## 2. Production Share, Attested Replacements & Candidate Upper Bound\n\n")
	b.WriteString("| Metric | Value | Definition |\n|---|---:|---|\n")
	fmt.Fprintf(&b, "| **Live-Replacement Adoption Score (Attested)** | **%.2f%%** (`all_code`: %.2f%%) | Source-checked, externally attested `live-replacement` `.fari` prod (`%d` raw / `%d` unique L) / `total_maintained` (`trace_digest` format-checked, not re-executed) |\n",
		a.AdoptionScorePct, a.AdoptionAllCodePct, a.AttestedLiveFariLines, a.AttestedLiveFariUniqueLines)
	fmt.Fprintf(&b, "| **Actual Authored Production Fari Share** | **%.2f%%** (unique: %.2f%%) | All `prod_or_site` `.fari` (`%d` raw / `%d` unique L) / `total_maintained` |\n",
		a.AuthoredFariProdSharePct, a.AuthoredFariProdUniqueSharePct, a.NewFariLines, a.NewFariUniqueLines)
	fmt.Fprintf(&b, "| **Static Candidate Eligible Upper Bound (P1-P7 App / Fari 5.0)** | **%.2f%% / %.2f%%** | `(new_fari_lines + candidate_eligible_hw_prod) / total_maintained` (approximate static AST/regex screening ceiling, not proof) |\n",
		a.EligibleUpperBoundAppPct, a.EligibleUpperBoundFari50Pct)
	fmt.Fprintf(&b, "| Attested Coverage (Compiles+ / Replay+ / Live) | %d LOC | Source-checked, externally attested pins at `compiles` or higher (non-live does not raise adoption) |\n", a.AttestedCoverageLines)
	fmt.Fprintf(&b, "| Native Lines Retired (Attested Raw / SHA-256 Unique) | %d / %d | Externally attested on source-checked `live-replacement` pins (not re-executed) |\n", a.AttestedNativeLinesRetired, a.AttestedNativeLinesRetiredUnique)
	fmt.Fprintf(&b, "| Remaining Native Host Code (Prod Raw / SHA-256 Unique) | %d / %d | `handwritten_code_prod` excluding tests, demos, fixtures, and generated code |\n", a.RemainingHostCodeLines, a.RemainingHostCodeUniqueLines)
	fmt.Fprintf(&b, "| Total Maintained Production Size | %d | `new_fari_lines + remaining_host_code_lines` |\n", a.TotalMaintainedSizeLines)
	fmt.Fprintf(&b, "| Unknown / Unassessed Prod Code (incl. Overhead) | %d | `unknown` symbols, unanalyzed languages, parse errors, oversized files, and non-symbol lines |\n", a.UnassessedUnknownLines)
	fmt.Fprintf(&b, "| Fari-Generated Code (Excluded from Adoption) | %d | Emitted outputs; never counted as authored Fari source |\n", a.FariGeneratedLines)
	fmt.Fprintf(&b, "| Non-Prod Code Excluded (Tests, Demos, Examples, Fixtures) | %d | `handwritten_code_test` (`%d`) + non-prod `.fari` |\n", a.NonProdCodeExcludedLines, a.TestLinesExcluded)
	fmt.Fprintf(&b, "| Remaining Gap to 50%% (1:1 / 0.6:1 compression from attested live) | %d / %d native lines | Distance from `attested_live_fari_lines` to 50%% of `total_maintained` |\n",
		a.GapTo50PctLines1To1, a.GapTo50PctLines06Ratio)

	b.WriteString("\n## 3. Fari 5.0 Baseline vs P1-P7 Application Profile (Approximate Static Candidate Screening Only)\n\n")
	b.WriteString("| Lens | Eligible Files | Eligible Symbols | Eligible LOC (% HW Prod, Unique LOC) | Blocked LOC | Native Host LOC | Unknown LOC | Dedup Blocked LOC | Overlap Deduped |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| **Fari 5.0 Baseline** | %d | %d | %d (%.2f%%, uniq %d) | %d | %d | %d | %d | %d |\n",
		s.Fari50Baseline.EligibleFiles, s.Fari50Baseline.EligibleSymbols,
		s.Fari50Baseline.EligibleLines, s.Fari50Baseline.PctEligibleOfHWProd, s.Fari50Baseline.EligibleUniqueLines,
		s.Fari50Baseline.BlockedLines, s.Fari50Baseline.NativeHostLines, s.Fari50Baseline.UnknownLines,
		s.Fari50Baseline.DedupBlockedLines, s.Fari50Baseline.OverlapDedupedLines)
	fmt.Fprintf(&b, "| **P1-P7 App Profile** | %d | %d | %d (%.2f%%, uniq %d) | %d | %d | %d | %d | %d |\n",
		s.AppProfile.EligibleFiles, s.AppProfile.EligibleSymbols,
		s.AppProfile.EligibleLines, s.AppProfile.PctEligibleOfHWProd, s.AppProfile.EligibleUniqueLines,
		s.AppProfile.BlockedLines, s.AppProfile.NativeHostLines, s.AppProfile.UnknownLines,
		s.AppProfile.DedupBlockedLines, s.AppProfile.OverlapDedupedLines)

	if len(s.AppProfile.UnlockedByPhase) > 0 {
		b.WriteString("\n**Incremental Unlock by Phase (LOC):** ")
		phases := make([]string, 0, len(s.AppProfile.UnlockedByPhase))
		for k := range s.AppProfile.UnlockedByPhase {
			phases = append(phases, k)
		}
		sort.Strings(phases)
		for idx, p := range phases {
			if idx > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "`%s`: %d", p, s.AppProfile.UnlockedByPhase[p])
		}
		b.WriteString("\n")
	}

	b.WriteString("\n## 4. Four-Stage Evidence Ladder\n\n")
	b.WriteString("| Stage | Files | Symbols | Lines |\n|---|---:|---:|---:|\n")
	for _, st := range s.EvidenceStages {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d |\n", st.Level, st.Files, st.Symbols, st.Lines)
	}
	if len(m.RejectedEvidence) > 0 {
		b.WriteString("\n**Rejected / Unverified Evidence Pins:**\n")
		limit := len(m.RejectedEvidence)
		if limit > 20 {
			limit = 20
		}
		for _, rej := range m.RejectedEvidence[:limit] {
			target := rej.Pin.Path
			if rej.Pin.Repo != "" {
				target = rej.Pin.Repo + "/" + target
			}
			if rej.Pin.Symbol != "" {
				target += "::" + rej.Pin.Symbol
			}
			fmt.Fprintf(&b, "- `%s` (`%s`): rejected — `%s`\n", target, rej.Pin.Level, rej.Reason)
		}
	}

	b.WriteString("\n## 5. Language Inventory\n\n")
	b.WriteString("| Language | Files | Total LOC | Prod LOC | Test/Demo LOC | Fari-Gen LOC | Fari 5.0 Elig LOC | P1-P7 Elig LOC | Blocked LOC | Native Host LOC | Unknown LOC |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, ls := range s.ByLanguage {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d |\n",
			ls.Language, ls.Files, ls.Lines, ls.ProdLines, ls.TestLines, ls.FariGeneratedLines,
			ls.Fari50EligibleLines, ls.AppEligibleLines, ls.AppBlockedLines, ls.NativeHostLines, ls.UnknownLines)
	}

	if len(s.Blockers) > 0 {
		b.WriteString("\n## 6. Compiler Feature Blockers (Per-Tag Deduplicated; Non-Additive Across Tags)\n\n")
		b.WriteString("| Blocker Tag | Unlocked In | Files | Symbols | Raw Hits | Deduplicated LOC |\n")
		b.WriteString("|---|---|---:|---:|---:|---:|\n")
		limit := len(s.Blockers)
		if limit > 15 {
			limit = 15
		}
		for _, bl := range s.Blockers[:limit] {
			fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | %d | %d |\n",
				bl.Tag, bl.Phase, bl.Files, bl.Symbols, bl.RawHits, bl.DeduplicatedLines)
		}
	}

	if len(s.NativeHostResponsibilities) > 0 {
		b.WriteString("\n## 7. Native Host Responsibilities\n\n")
		b.WriteString("| Responsibility | Files | Symbols | Raw Hits | Deduplicated LOC |\n")
		b.WriteString("|---|---:|---:|---:|---:|\n")
		limit := len(s.NativeHostResponsibilities)
		if limit > 15 {
			limit = 15
		}
		for _, hr := range s.NativeHostResponsibilities[:limit] {
			fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d |\n",
				hr.Tag, hr.Files, hr.Symbols, hr.RawHits, hr.DeduplicatedLines)
		}
	}

	if len(s.UnknownReasons) > 0 {
		b.WriteString("\n## 8. Unknown & Unassessed Reasons\n\n")
		b.WriteString("| Reason Tag | Files | Symbols | Raw Hits | Deduplicated LOC |\n")
		b.WriteString("|---|---:|---:|---:|---:|\n")
		limit := len(s.UnknownReasons)
		if limit > 15 {
			limit = 15
		}
		for _, ur := range s.UnknownReasons[:limit] {
			fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d |\n",
				ur.Tag, ur.Files, ur.Symbols, ur.RawHits, ur.DeduplicatedLines)
		}
	}

	if len(s.MixedRegionFiles) > 0 {
		b.WriteString("\n## 9. Mixed Generated & Authored Files\n\n")
		for _, mf := range s.MixedRegionFiles {
			fmt.Fprintf(&b, "- `%s`\n", mf)
		}
	}

	if s.ContentDedup.DuplicateFiles > 0 {
		b.WriteString("\n## 10. Content-Deduplicated View\n\n")
		fmt.Fprintf(&b, "- All Files: Raw %d F / %d L | Unique SHA-256 %d F / %d L | Duplicates %d F / %d L\n",
			s.ContentDedup.RawFiles, s.ContentDedup.RawLines,
			s.ContentDedup.UniqueFiles, s.ContentDedup.UniqueLines,
			s.ContentDedup.DuplicateFiles, s.ContentDedup.DuplicateLines)
		fmt.Fprintf(&b, "- Prod Fari Source: Raw %d F / %d L | Unique SHA-256 %d F / %d L\n",
			s.ContentDedup.FariProdRawFiles, s.ContentDedup.FariProdRawLines,
			s.ContentDedup.FariProdUniqFiles, s.ContentDedup.FariProdUniqLines)
	}

	if m.PublicSubset != nil {
		ps := m.PublicSubset
		b.WriteString("\n## 11. Public Subset (Excluding Private Repositories)\n\n")
		fmt.Fprintf(&b, "- Public Attested Live-Replacement Adoption: **%.2f%%** | Public Authored Fari Prod: **%.2f%%** | Public Candidate Upper Bound: **%.2f%%** | Prod Remaining Host: %d LOC | Fari 5.0 Eligible: %d LOC | P1-P7 App Eligible: %d LOC | Unknown: %d LOC\n",
			ps.Adoption.AdoptionScorePct, ps.Adoption.AuthoredFariProdSharePct, ps.Adoption.EligibleUpperBoundAppPct,
			ps.Adoption.RemainingHostCodeLines, ps.Fari50Baseline.EligibleLines, ps.AppProfile.EligibleLines, ps.Adoption.UnassessedUnknownLines)
	}

	return b.String()
}
