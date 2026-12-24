package assess

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/assess/internal/assessw5"
)

func isValidEvidenceLevel(lvl EvidenceLevel) bool {
	s := string(lvl)
	if len(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	ok, err := assessw5.TryIsValidEvidenceLevel(s)
	if err != nil {
		panic(fmt.Sprintf("assessw5.TryIsValidEvidenceLevel: %v", err))
	}
	return ok
}

func normalizeDigest(raw string) (string, bool) {
	if !utf8.ValidString(raw) {
		return "", false
	}
	s := raw
	if len(s) > 256 {
		s = strings.TrimSpace(s)
		if len(s) > 256 {
			if len(s) < 7 || !strings.EqualFold(s[:7], "sha256:") {
				return "", false
			}
			s = strings.TrimSpace(s[7:])
			if len(s) != 64 || strings.EqualFold(s[:7], "sha256:") {
				return "", false
			}
		}
	}
	out, err := assessw5.TryNormalizeSha256Digest(s)
	if err != nil {
		panic(fmt.Sprintf("assessw5.TryNormalizeSha256Digest: %v", err))
	}
	if !out.Ok {
		return "", false
	}
	return out.Normalized, true
}

func applyEvidencePins(files []FileAssessment, pins []EvidencePin) []RejectedEvidencePin {
	byRepoPath := make(map[string]int, len(files))
	byRelPath := make(map[string][]int, len(files))
	for i := range files {
		fa := &files[i]
		byRepoPath[fa.Repo+"/"+fa.Path] = i
		byRelPath[fa.Path] = append(byRelPath[fa.Path], i)
		initDefaultEvidence(fa)
	}

	if len(pins) == 0 {
		return nil
	}

	var rejected []RejectedEvidencePin
	fileSymRetired := make(map[int]map[string]int)
	filePinRetired := make(map[int]int)

	for _, pin := range pins {
		if !isValidEvidenceLevel(pin.Level) {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "invalid_evidence_level"})
			continue
		}
		if pin.NativeLinesRetired < 0 {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "negative_native_lines_retired"})
			continue
		}
		if pin.NativeLinesRetired > 0 && pin.Level != EvidenceLiveReplacement {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "native_lines_retired_requires_live_replacement"})
			continue
		}

		normPath := filepath.ToSlash(strings.TrimSpace(pin.Path))
		normPath = strings.TrimPrefix(normPath, "./")
		if normPath == "" {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "empty_path"})
			continue
		}

		idx := -1
		if repo := strings.TrimSpace(pin.Repo); repo != "" {
			key := repo + "/" + strings.TrimPrefix(normPath, repo+"/")
			if found, ok := byRepoPath[key]; ok {
				idx = found
			} else {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "target_not_found"})
				continue
			}
		} else if found, ok := byRepoPath[normPath]; ok {
			idx = found
		} else {
			matches := byRelPath[normPath]
			switch len(matches) {
			case 0:
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "target_not_found"})
				continue
			case 1:
				idx = matches[0]
			default:
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "ambiguous_path_across_repos"})
				continue
			}
		}

		fa := &files[idx]
		if fa.Category == CatFariSource {
			if fa.FariScope != "prod_or_site" {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "target_non_prod_fari_scope"})
				continue
			}
		} else if fa.Category == CatHandwrittenCodeProd || (fa.HasMixedRegions && authoredCategoryForPath(fa.Path) == CatHandwrittenCodeProd) {
			if pin.Level == EvidenceLiveReplacement {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "live_replacement_requires_prod_fari_source"})
				continue
			}
		} else {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "target_not_prod_code"})
			continue
		}

		// Source digest verification + external attestation format checks:
		// compiles+ binds exact on-disk source SHA-256; replay-equivalent and
		// live-replacement also require a valid non-zero externally attested
		// trace digest (format-checked, not re-executed by assess).
		if strings.TrimSpace(pin.SourceSHA256) != "" {
			srcHex, ok := normalizeDigest(pin.SourceSHA256)
			if !ok {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "invalid_source_sha256"})
				continue
			}
			if srcHex != strings.ToLower(fa.SHA256) {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "stale_source_sha256"})
				continue
			}
		} else if EvidenceRank(pin.Level) >= EvidenceRank(EvidenceCompiles) {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "missing_source_sha256"})
			continue
		}

		if strings.TrimSpace(pin.TraceDigest) != "" {
			if _, ok := normalizeDigest(pin.TraceDigest); !ok {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "invalid_trace_digest"})
				continue
			}
		} else if EvidenceRank(pin.Level) >= EvidenceRank(EvidenceReplayEquivalent) {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "missing_trace_digest"})
			continue
		}

		if pin.Symbol != "" {
			matched := false
			ineligible := false
			for i := range fa.Symbols {
				sym := &fa.Symbols[i]
				if sym.Name != pin.Symbol {
					continue
				}
				matched = true
				if fa.Category == CatHandwrittenCodeProd && sym.AppProfileStatus != StatusEligible {
					ineligible = true
					break
				}
				if EvidenceRank(pin.Level) > EvidenceRank(sym.EvidenceLevel) {
					sym.EvidenceLevel = pin.Level
				}
			}
			if !matched {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "symbol_not_found"})
				continue
			}
			if ineligible {
				rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "symbol_not_eligible"})
				continue
			}
			if pin.NativeLinesRetired > 0 {
				m := fileSymRetired[idx]
				if m == nil {
					m = make(map[string]int)
					fileSymRetired[idx] = m
				}
				if pin.NativeLinesRetired > m[pin.Symbol] {
					m[pin.Symbol] = pin.NativeLinesRetired
				}
			}
			if fa.Category == CatFariSource {
				// Symbol-scoped pin on a Fari file: file evidence reflects the lowest verified
				// symbol or retains existing rank only if all symbols match; keep file level
				// conservative (do not promote unverified sibling declarations to live).
				refreshFariFileLevelFromSymbols(fa)
			} else {
				refreshProdFileLevelFromSymbols(fa)
			}
			continue
		}

		// File-level pin
		if fa.Category == CatHandwrittenCodeProd && fa.AppProfileEligibleLines == 0 {
			rejected = append(rejected, RejectedEvidencePin{Pin: pin, Reason: "no_eligible_symbols_in_file"})
			continue
		}
		if EvidenceRank(pin.Level) > EvidenceRank(fa.EvidenceLevel) {
			fa.EvidenceLevel = pin.Level
		}
		if fa.Category == CatFariSource {
			for i := range fa.Symbols {
				if EvidenceRank(pin.Level) > EvidenceRank(fa.Symbols[i].EvidenceLevel) {
					fa.Symbols[i].EvidenceLevel = pin.Level
				}
			}
		} else {
			for i := range fa.Symbols {
				if fa.Symbols[i].AppProfileStatus == StatusEligible && EvidenceRank(pin.Level) > EvidenceRank(fa.Symbols[i].EvidenceLevel) {
					fa.Symbols[i].EvidenceLevel = pin.Level
				}
			}
			refreshProdFileLevelFromSymbols(fa)
		}
		if pin.NativeLinesRetired > filePinRetired[idx] {
			filePinRetired[idx] = pin.NativeLinesRetired
		}
	}

	for idx := range files {
		symTotal := 0
		for _, n := range fileSymRetired[idx] {
			symTotal += n
		}
		fMax := filePinRetired[idx]
		if symTotal > fMax {
			files[idx].AttestedNativeLinesRetired = symTotal
		} else {
			files[idx].AttestedNativeLinesRetired = fMax
		}
	}

	sort.Slice(rejected, func(i, j int) bool {
		if rejected[i].Pin.Path != rejected[j].Pin.Path {
			return rejected[i].Pin.Path < rejected[j].Pin.Path
		}
		if rejected[i].Pin.Symbol != rejected[j].Pin.Symbol {
			return rejected[i].Pin.Symbol < rejected[j].Pin.Symbol
		}
		return rejected[i].Reason < rejected[j].Reason
	})
	return rejected
}

func initDefaultEvidence(fa *FileAssessment) {
	if fa.Category == CatFariSource {
		if fa.FariScope == "prod_or_site" {
			fa.EvidenceLevel = EvidenceCandidate
			for i := range fa.Symbols {
				fa.Symbols[i].EvidenceLevel = EvidenceCandidate
			}
		} else {
			fa.EvidenceLevel = EvidenceNone
			for i := range fa.Symbols {
				fa.Symbols[i].EvidenceLevel = EvidenceNone
			}
		}
		return
	}
	if fa.Category != CatHandwrittenCodeProd && !(fa.HasMixedRegions && authoredCategoryForPath(fa.Path) == CatHandwrittenCodeProd) {
		fa.EvidenceLevel = EvidenceNone
		return
	}
	refreshProdFileLevelFromSymbols(fa)
}

func refreshProdFileLevelFromSymbols(fa *FileAssessment) {
	bestRank, bestLevel := 0, EvidenceNone
	for off := 0; off < len(fa.Symbols); off += 4096 {
		end := min(off+4096, len(fa.Symbols))
		n := end - off
		statuses := make([]string, n)
		levels := make([]string, n)
		origLevels := make([]EvidenceLevel, n)
		for i := range n {
			st := string(fa.Symbols[off+i].AppProfileStatus)
			lv := string(fa.Symbols[off+i].EvidenceLevel)
			origLevels[i] = fa.Symbols[off+i].EvidenceLevel
			if len(st) > 32 || !utf8.ValidString(st) {
				statuses[i] = "__other__"
			} else {
				statuses[i] = st
			}
			if len(lv) > 32 || !utf8.ValidString(lv) {
				levels[i] = "__invalid__"
			} else {
				levels[i] = lv
			}
		}
		res, err := assessw5.TryRefreshProdEvidence(statuses, levels)
		if err != nil {
			panic(fmt.Sprintf("assessw5.TryRefreshProdEvidence: %v", err))
		}
		if !res.Ok || len(res.Val.SymLevels) != n {
			panic("assessw5.TryRefreshProdEvidence returned unexpected Err")
		}
		for i := range n {
			if levels[i] == "__invalid__" && statuses[i] == string(StatusEligible) {
				fa.Symbols[off+i].EvidenceLevel = origLevels[i]
			} else {
				fa.Symbols[off+i].EvidenceLevel = EvidenceLevel(res.Val.SymLevels[i])
			}
		}
		if r := EvidenceRank(EvidenceLevel(res.Val.FileLevel)); r > bestRank {
			bestRank, bestLevel = r, EvidenceLevel(res.Val.FileLevel)
		}
	}
	fa.EvidenceLevel = bestLevel
}

func refreshFariFileLevelFromSymbols(fa *FileAssessment) {
	if len(fa.Symbols) == 0 {
		return
	}
	minRank, minLevel := EvidenceRank(EvidenceLiveReplacement), EvidenceLiveReplacement
	for off := 0; off < len(fa.Symbols); off += 4096 {
		end := min(off+4096, len(fa.Symbols))
		levels := make([]string, end-off)
		for i := range levels {
			lv := string(fa.Symbols[off+i].EvidenceLevel)
			if len(lv) > 32 || !utf8.ValidString(lv) {
				levels[i] = "__invalid__"
			} else {
				levels[i] = lv
			}
		}
		chunkMin, err := assessw5.TryRefreshFariEvidence(string(EvidenceNone), levels)
		if err != nil {
			panic(fmt.Sprintf("assessw5.TryRefreshFariEvidence: %v", err))
		}
		if r := EvidenceRank(EvidenceLevel(chunkMin)); r < minRank {
			minRank, minLevel = r, EvidenceLevel(chunkMin)
		}
	}
	if minRank > EvidenceRank(fa.EvidenceLevel) {
		fa.EvidenceLevel = minLevel
	}
}
