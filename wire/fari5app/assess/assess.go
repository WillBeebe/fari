package assess

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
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
	if target == "" {
		target = ProfileAll
	}
	maxBytes := opts.MaxFileBytes
	if maxBytes <= 0 {
		maxBytes = (16 << 20) + 1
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
	for _, r := range repos {
		isGit := r.rev.HeadSHA != "" || r.rev.CommonGitDir != ""
		relPaths, err := listRepoFiles(ctx, r.path, isGit, opts.IncludeUntracked)
		if err != nil {
			return nil, fmt.Errorf("assess: list files in %s: %w", r.path, err)
		}
		for _, rel := range relPaths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			fullPath := filepath.Join(r.path, filepath.FromSlash(rel))
			data, err := readBoundedFile(fullPath, maxBytes)
			if err != nil {
				return nil, fmt.Errorf("assess: read %s: %w", fullPath, err)
			}
			ext, lang := detectExtAndLang(rel)
			isBin := bytes.IndexByte(data, 0) >= 0 || binaryExts[ext]
			var lines []string
			var nonblank int
			if !isBin {
				lines, nonblank = splitLines(data)
			}
			rawFiles = append(rawFiles, &scannedRawFile{
				repo:      r.rev.Repo,
				repoRoot:  r.path,
				relPath:   rel,
				ext:       ext,
				language:  lang,
				lines:     lines,
				lineCount: len(lines),
				nonblank:  nonblank,
				byteSize:  int64(len(data)),
				sha256Hex: sha256Hex(data),
				isBinary:  isBin,
				data:      data,
			})
		}
	}

	classifyScannedFiles(rawFiles)

	// Index generated artifacts and evidence pins to resolve 4-stage evidence levels.
	fariGeneratedStems := make(map[string]bool)
	for _, rf := range rawFiles {
		if rf.category == CatFariGenerated {
			dir := filepath.ToSlash(filepath.Dir(rf.relPath))
			base := filepath.Base(rf.relPath)
			stem := strings.TrimSuffix(base, rf.ext)
			stem = strings.TrimSuffix(stem, "_gen")
			stem = strings.TrimSuffix(stem, ".gen")
			fariGeneratedStems[rf.repo+"|"+dir+"|"+stem] = true
			if strings.Contains(rf.genMarker, ".fari") {
				// Also index explicit source filename referenced in generator marker if present.
				for _, tok := range strings.Fields(rf.genMarker) {
					if strings.HasSuffix(tok, ".fari") {
						refStem := strings.TrimSuffix(filepath.Base(tok), ".fari")
						fariGeneratedStems[rf.repo+"|"+dir+"|"+refStem] = true
					}
				}
			}
		}
	}

	pinByFile, pinBySym := indexEvidencePins(opts.EvidencePins)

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
			fileAssessments[idx] = assessOneFile(rf, langFilter, fariGeneratedStems, pinByFile, pinBySym)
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
					fileAssessments[idx] = assessOneFile(rf, langFilter, fariGeneratedStems, pinByFile, pinBySym)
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

	m := &Manifest{
		SchemaVersion:     SchemaVersion,
		RootPath:          absRoot,
		Mode:              mode,
		TargetProfile:     target,
		LanguageFilter:    filterList,
		ReadOnlyVerified:  true,
		Repositories:      revs,
		ExcludedWorktrees: excludedWT,
		Summary:           summary,
		PublicSubset:      publicSummary,
		Files:             fileAssessments,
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

func assessOneFile(
	rf *scannedRawFile,
	langFilter map[string]bool,
	fariGeneratedStems map[string]bool,
	pinByFile, pinBySym map[string]EvidencePin,
) FileAssessment {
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
	resolveFileAndSymbolEvidence(&fa, rf, fariGeneratedStems, pinByFile, pinBySym)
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
	if sym.StartLine <= 0 {
		sym.StartLine = 1
	}
	if sym.EndLine < sym.StartLine {
		sym.EndLine = sym.StartLine
	}
	sym.Lines = sym.EndLine - sym.StartLine + 1

	f50, app, rawAll := DeduplicateBlockers(sym.BlockerSpans, sym.StartLine, sym.EndLine)
	rawApp := 0
	respSet := make(map[string]bool)
	maxPhase := PhaseBaseline
	hasNativeHost := false
	for _, b := range sym.BlockerSpans {
		if b.NativeHost || b.Phase == PhaseNativeHost {
			hasNativeHost = true
			respSet[b.Tag] = true
			s, e := b.StartLine, b.EndLine
			if s < sym.StartLine {
				s = sym.StartLine
			}
			if e > sym.EndLine {
				e = sym.EndLine
			}
			if e >= s {
				rawApp += e - s + 1
			}
		} else if phaseRank(b.Phase) > phaseRank(maxPhase) {
			maxPhase = b.Phase
		}
	}

	sym.DedupBlockerSpansFari50 = f50
	sym.DedupBlockerSpansApp = app
	sym.RawBlockerLines = rawAll
	sym.DedupBlockedLinesFari50 = CountSpanLines(f50)
	sym.DedupBlockedLinesApp = CountSpanLines(app)
	sym.OverlapDedupedLinesFari50 = rawAll - sym.DedupBlockedLinesFari50
	if rawApp >= sym.DedupBlockedLinesApp {
		sym.OverlapDedupedLinesApp = rawApp - sym.DedupBlockedLinesApp
	}

	if len(respSet) > 0 {
		resps := make([]string, 0, len(respSet))
		for k := range respSet {
			resps = append(resps, k)
		}
		sort.Strings(resps)
		sym.NativeResponsibilities = resps
	}

	switch cat {
	case CatFariGenerated, CatOtherGenOrVendor:
		sym.Fari50Status = StatusGenerated
		sym.AppProfileStatus = StatusGenerated
		return
	case CatHandwrittenCodeTest:
		sym.Fari50Status = StatusTest
		sym.AppProfileStatus = StatusTest
		return
	}

	if hasNativeHost {
		sym.Fari50Status = StatusNativeHost
		sym.AppProfileStatus = StatusNativeHost
		sym.ResolvedInPhase = PhaseNativeHost
		return
	}

	if len(sym.BlockerSpans) == 0 {
		sym.Fari50Status = StatusEligible
		sym.AppProfileStatus = StatusEligible
		sym.ResolvedInPhase = PhaseBaseline
		sym.EvidenceLevel = EvidenceCandidate
		return
	}

	sym.Fari50Status = StatusBlocked
	sym.AppProfileStatus = StatusEligible
	sym.ResolvedInPhase = maxPhase
	sym.EvidenceLevel = EvidenceCandidate
}

func applyMixedRegionsToSymbols(fa *FileAssessment, rf *scannedRawFile) {
	if !rf.hasMixed || len(rf.mixedRegs) == 0 {
		return
	}
	recomputed := false
	for i := range fa.Symbols {
		sym := &fa.Symbols[i]
		inAuthored := false
		for _, reg := range rf.mixedRegs {
			if reg.Kind == "authored" && sym.StartLine >= reg.StartLine && sym.EndLine <= reg.EndLine {
				inAuthored = true
				break
			}
		}
		if inAuthored && sym.AppProfileStatus == StatusGenerated {
			finalizeSymbol(sym, CatHandwrittenCodeProd, true)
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
	eligF50 := 0
	eligApp := 0
	nativeLines := 0
	respSet := make(map[string]bool)

	for _, sym := range fa.Symbols {
		allF50 = append(allF50, sym.DedupBlockerSpansFari50...)
		allApp = append(allApp, sym.DedupBlockerSpansApp...)
		rawF50 += sym.RawBlockerLines
		switch sym.Fari50Status {
		case StatusEligible:
			eligF50 += sym.Lines
		}
		switch sym.AppProfileStatus {
		case StatusEligible:
			eligApp += sym.Lines
		case StatusNativeHost:
			nativeLines += sym.Lines
		}
		for _, r := range sym.NativeResponsibilities {
			respSet[r] = true
		}
	}

	if eligF50 > fa.Lines {
		eligF50 = fa.Lines
	}
	if eligApp > fa.Lines {
		eligApp = fa.Lines
	}
	if nativeLines > fa.Lines {
		nativeLines = fa.Lines
	}
	fa.Fari50EligibleLines = eligF50
	fa.AppProfileEligibleLines = eligApp
	fa.NativeHostLines = nativeLines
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

func indexEvidencePins(pins []EvidencePin) (map[string]EvidencePin, map[string]EvidencePin) {
	byFile := make(map[string]EvidencePin)
	bySym := make(map[string]EvidencePin)
	for _, p := range pins {
		normPath := filepath.ToSlash(strings.TrimSpace(p.Path))
		if normPath == "" {
			continue
		}
		if p.Symbol != "" {
			bySym[normPath+"::"+p.Symbol] = p
		} else {
			byFile[normPath] = p
		}
	}
	return byFile, bySym
}

func resolveFileAndSymbolEvidence(
	fa *FileAssessment,
	rf *scannedRawFile,
	fariGenStems map[string]bool,
	pinByFile, pinBySym map[string]EvidencePin,
) {
	repoSlash := fa.Repo + "/" + fa.Path
	var filePin *EvidencePin
	if p, ok := pinByFile[fa.Path]; ok {
		filePin = &p
	} else if p, ok := pinByFile[repoSlash]; ok {
		filePin = &p
	}

	if fa.Category == CatFariSource {
		if fa.FariScope == "prod_or_site" {
			dir := filepath.ToSlash(filepath.Dir(fa.Path))
			stem := strings.TrimSuffix(filepath.Base(fa.Path), ".fari")
			if filePin != nil {
				fa.EvidenceLevel = filePin.Level
				fa.NativeLinesRetired = filePin.NativeLinesRetired
			} else if fariGenStems[fa.Repo+"|"+dir+"|"+stem] {
				fa.EvidenceLevel = EvidenceLiveReplacement
			} else {
				fa.EvidenceLevel = EvidenceCandidate
			}
		} else {
			fa.EvidenceLevel = EvidenceNone
		}
		for i := range fa.Symbols {
			fa.Symbols[i].EvidenceLevel = fa.EvidenceLevel
		}
		return
	}

	if fa.Category != CatHandwrittenCodeProd {
		return
	}

	bestRank := 0
	bestLevel := EvidenceNone
	for i := range fa.Symbols {
		sym := &fa.Symbols[i]
		if p, ok := pinBySym[fa.Path+"::"+sym.Name]; ok {
			sym.EvidenceLevel = p.Level
			fa.NativeLinesRetired += p.NativeLinesRetired
		} else if p, ok := pinBySym[repoSlash+"::"+sym.Name]; ok {
			sym.EvidenceLevel = p.Level
			fa.NativeLinesRetired += p.NativeLinesRetired
		} else if filePin != nil && sym.AppProfileStatus == StatusEligible {
			sym.EvidenceLevel = filePin.Level
		}
		if r := EvidenceRank(sym.EvidenceLevel); r > bestRank {
			bestRank = r
			bestLevel = sym.EvidenceLevel
		}
	}
	if filePin != nil {
		if filePin.NativeLinesRetired > fa.NativeLinesRetired {
			fa.NativeLinesRetired = filePin.NativeLinesRetired
		}
		if EvidenceRank(filePin.Level) >= bestRank {
			bestLevel = filePin.Level
		}
	}
	fa.EvidenceLevel = bestLevel
}

func phaseRank(p Phase) int {
	switch p {
	case PhaseBaseline:
		return 0
	case PhaseP1:
		return 1
	case PhaseP2:
		return 2
	case PhaseP3:
		return 3
	case PhaseP4:
		return 4
	case PhaseP5:
		return 5
	case PhaseP6:
		return 6
	case PhaseP7:
		return 7
	default:
		return 8
	}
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

	var liveFariProdLines, fariProdLines, fariGenLines, hwProdLines, hwTestLines, otherGenCodeLines int
	var nativeRetiredTotal int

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
		phase      Phase
		nativeHost bool
		files      map[string]bool
		symbols    int
		rawHits    int
		dedupLines int
	}
	tagMap := make(map[string]*tagAgg)
	var mixedFiles []string

	for _, fa := range files {
		if includeRepo != nil && !includeRepo[fa.Repo] {
			continue
		}

		totals.Files++
		totals.Lines += fa.Lines
		totals.Nonblank += fa.Nonblank
		totals.Bytes += fa.Bytes

		cs := byCat[fa.Category]
		cs.Files++
		cs.Lines += fa.Lines
		cs.Nonblank += fa.Nonblank
		cs.Bytes += fa.Bytes
		byCat[fa.Category] = cs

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

		switch fa.Category {
		case CatFariSource:
			nativeRetiredTotal += fa.NativeLinesRetired
			dedup.FariSourceRawFiles++
			dedup.FariSourceRawLines += fa.Lines
			if !seenFari[fa.SHA256] {
				seenFari[fa.SHA256] = true
				dedup.FariSourceUniqFiles++
				dedup.FariSourceUniqLines += fa.Lines
			}
			if fa.FariScope == "prod_or_site" {
				fariProdLines += fa.Lines
				if fa.EvidenceLevel == EvidenceLiveReplacement {
					liveFariProdLines += fa.Lines
				}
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
			hwProdLines += fa.Lines
			nativeRetiredTotal += fa.NativeLinesRetired
			ls.ProdFiles++
			ls.ProdLines += fa.Lines
			ls.Symbols += len(fa.Symbols)
			ls.Fari50EligibleLines += fa.Fari50EligibleLines
			ls.AppEligibleLines += fa.AppProfileEligibleLines
			ls.DedupBlockedLinesFari50 += fa.DedupBlockedLinesFari50
			ls.DedupBlockedLinesApp += fa.DedupBlockedLinesApp
			ls.NativeHostLines += fa.NativeHostLines

			if fa.Fari50EligibleLines > 0 {
				f50Elig.EligibleFiles++
				f50Elig.EligibleLines += fa.Fari50EligibleLines
			}
			if fa.AppProfileEligibleLines > 0 {
				appElig.EligibleFiles++
				appElig.EligibleLines += fa.AppProfileEligibleLines
			}
			f50Elig.RawBlockerLines += fa.RawBlockerLines
			f50Elig.DedupBlockedLines += fa.DedupBlockedLinesFari50
			appElig.DedupBlockedLines += fa.DedupBlockedLinesApp

			if st, ok := stages[fa.EvidenceLevel]; ok {
				st.files++
			}

			fileKey := fa.Repo + "/" + fa.Path
			perFileTagSpans := make(map[string][]LineSpan)

			for _, sym := range fa.Symbols {
				if sym.Fari50Status == StatusEligible {
					f50Elig.EligibleSymbols++
					ls.Fari50EligibleSymbols++
				} else if sym.Fari50Status == StatusBlocked {
					f50Elig.BlockedSymbols++
				} else if sym.Fari50Status == StatusNativeHost {
					f50Elig.NativeHostSymbols++
				}

				if sym.AppProfileStatus == StatusEligible {
					appElig.EligibleSymbols++
					ls.AppEligibleSymbols++
					if sym.Fari50Status == StatusBlocked && sym.ResolvedInPhase != "" {
						appElig.UnlockedByPhase[string(sym.ResolvedInPhase)] += sym.Lines
					}
				} else if sym.AppProfileStatus == StatusBlocked {
					appElig.BlockedSymbols++
				} else if sym.AppProfileStatus == StatusNativeHost {
					appElig.NativeHostSymbols++
					ls.NativeHostSymbols++
				}

				if st, ok := stages[sym.EvidenceLevel]; ok {
					st.symbols++
					st.lines += sym.Lines
				}

				appElig.RawBlockerLines += sym.DedupBlockedLinesApp + sym.OverlapDedupedLinesApp

				seenSymTags := make(map[string]bool)
				for _, b := range sym.BlockerSpans {
					agg, ok := tagMap[b.Tag]
					if !ok {
						agg = &tagAgg{
							phase:      b.Phase,
							nativeHost: b.NativeHost || b.Phase == PhaseNativeHost,
							files:      make(map[string]bool),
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
	adoptionDenom := liveFariProdLines + hwProdLines
	allCodeDenom := byCat[CatFariSource].Lines + fariGenLines + otherGenCodeLines + hwProdLines + hwTestLines

	adoption := AdoptionMetrics{
		NativeLinesRetired:       nativeRetiredTotal,
		NewFariLines:             fariProdLines,
		NewFariUniqueLines:       dedup.FariSourceUniqLines,
		RemainingHostCodeLines:   hwProdLines,
		TotalMaintainedSizeLines: totalMaintained,
		FariGeneratedLines:       fariGenLines,
		TestLinesExcluded:        hwTestLines,
	}
	if adoptionDenom > 0 {
		adoption.AdoptionScorePct = round2(100.0 * float64(liveFariProdLines) / float64(adoptionDenom))
		// Gap to 50% at 1:1 replacement and 0.6:1 Fari-to-native line compression.
		half := int(math.Ceil(float64(adoptionDenom) / 2.0))
		if half > liveFariProdLines {
			adoption.GapTo50PctLines1To1 = half - liveFariProdLines
		}
		if hwProdLines > liveFariProdLines {
			// (L + 0.6*N) >= 0.5*(L + R - 0.4*N) => 0.8*N >= 0.5*(R - L) => N = 0.625*(R - L)
			adoption.GapTo50PctLines06Ratio = int(math.Ceil(0.625 * float64(hwProdLines-liveFariProdLines)))
		}
		adoption.PotentialFari50BaselinePct = round2(100.0 * float64(liveFariProdLines+f50Elig.EligibleLines) / float64(adoptionDenom))
		adoption.PotentialAppProfilePct = round2(100.0 * float64(liveFariProdLines+appElig.EligibleLines) / float64(adoptionDenom))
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

	var blockers, hostResps []BlockerSummary
	for tag, agg := range tagMap {
		bs := BlockerSummary{
			Tag:               tag,
			Phase:             agg.phase,
			NativeHost:        agg.nativeHost,
			Files:             len(agg.files),
			Symbols:           agg.symbols,
			RawHits:           agg.rawHits,
			DeduplicatedLines: agg.dedupLines,
		}
		if agg.nativeHost {
			hostResps = append(hostResps, bs)
		} else {
			blockers = append(blockers, bs)
		}
	}
	sortBlockerSummaries(blockers)
	sortBlockerSummaries(hostResps)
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
	fmt.Fprintf(&b, "- **Schema:** `%s` | **Target:** `%s` | **Mode:** `%s` | **Read-Only:** `%t`\n",
		m.SchemaVersion, m.TargetProfile, m.Mode, m.ReadOnlyVerified)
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

	b.WriteString("\n## 2. Adoption Score & Maintained Size (Live Replacements Only)\n\n")
	b.WriteString("| Metric | Value |\n|---|---:|\n")
	fmt.Fprintf(&b, "| **Live-Replacement Adoption Score** | **%.2f%%** (`all_code`: %.2f%%) |\n",
		a.AdoptionScorePct, a.AdoptionAllCodePct)
	fmt.Fprintf(&b, "| Native Lines Retired (Verified) | %d |\n", a.NativeLinesRetired)
	fmt.Fprintf(&b, "| New Fari Prod Lines (Raw / SHA-256 Unique) | %d / %d |\n", a.NewFariLines, a.NewFariUniqueLines)
	fmt.Fprintf(&b, "| Remaining Native Host Code (Prod) | %d |\n", a.RemainingHostCodeLines)
	fmt.Fprintf(&b, "| Total Maintained Production Size | %d |\n", a.TotalMaintainedSizeLines)
	fmt.Fprintf(&b, "| Fari-Generated Code (Excluded from Adoption) | %d |\n", a.FariGeneratedLines)
	fmt.Fprintf(&b, "| Test Code (Excluded from Prod Denominator) | %d |\n", a.TestLinesExcluded)
	fmt.Fprintf(&b, "| Remaining Gap to 50%% (1:1 / 0.6:1 compression) | %d / %d native lines |\n",
		a.GapTo50PctLines1To1, a.GapTo50PctLines06Ratio)

	b.WriteString("\n## 3. Fari 5.0 Baseline vs P1-P7 Application Profile\n\n")
	b.WriteString("| Lens | Eligible Files | Eligible Symbols | Eligible LOC (% Prod) | Dedup Blocked LOC | Raw Blocker Hits | Overlap Deduped |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| **Fari 5.0 Baseline** | %d | %d | %d (%.2f%%) | %d | %d | %d |\n",
		s.Fari50Baseline.EligibleFiles, s.Fari50Baseline.EligibleSymbols,
		s.Fari50Baseline.EligibleLines, s.Fari50Baseline.PctEligibleOfHWProd,
		s.Fari50Baseline.DedupBlockedLines, s.Fari50Baseline.RawBlockerLines, s.Fari50Baseline.OverlapDedupedLines)
	fmt.Fprintf(&b, "| **P1-P7 App Profile** | %d | %d | %d (%.2f%%) | %d | %d | %d |\n",
		s.AppProfile.EligibleFiles, s.AppProfile.EligibleSymbols,
		s.AppProfile.EligibleLines, s.AppProfile.PctEligibleOfHWProd,
		s.AppProfile.DedupBlockedLines, s.AppProfile.RawBlockerLines, s.AppProfile.OverlapDedupedLines)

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

	b.WriteString("\n## 5. Language Inventory\n\n")
	b.WriteString("| Language | Files | Total LOC | Prod LOC | Test LOC | Fari-Gen LOC | Fari 5.0 Elig LOC | P1-P7 Elig LOC | Native Host LOC |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, ls := range s.ByLanguage {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %d | %d | %d | %d |\n",
			ls.Language, ls.Files, ls.Lines, ls.ProdLines, ls.TestLines, ls.FariGeneratedLines,
			ls.Fari50EligibleLines, ls.AppEligibleLines, ls.NativeHostLines)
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

	if len(s.MixedRegionFiles) > 0 {
		b.WriteString("\n## 8. Mixed Generated & Authored Files\n\n")
		for _, mf := range s.MixedRegionFiles {
			fmt.Fprintf(&b, "- `%s`\n", mf)
		}
	}

	if s.ContentDedup.DuplicateFiles > 0 {
		b.WriteString("\n## 9. Content-Deduplicated View\n\n")
		fmt.Fprintf(&b, "- Raw: %d files / %d lines | Unique SHA-256: %d files / %d lines | Duplicates: %d files / %d lines\n",
			s.ContentDedup.RawFiles, s.ContentDedup.RawLines,
			s.ContentDedup.UniqueFiles, s.ContentDedup.UniqueLines,
			s.ContentDedup.DuplicateFiles, s.ContentDedup.DuplicateLines)
	}

	if m.PublicSubset != nil {
		ps := m.PublicSubset
		b.WriteString("\n## 10. Public Subset (Excluding Private Repositories)\n\n")
		fmt.Fprintf(&b, "- Public Adoption: **%.2f%%** | Prod Remaining Host: %d LOC | Fari 5.0 Eligible: %d LOC | P1-P7 App Eligible: %d LOC\n",
			ps.Adoption.AdoptionScorePct, ps.Adoption.RemainingHostCodeLines,
			ps.Fari50Baseline.EligibleLines, ps.AppProfile.EligibleLines)
	}

	return b.String()
}
