package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/cmd/faricheck/internal/editionw5"
)

const editionInventoryRelPath = "docs/fari-edition-inventory.json"

var allowedExceptionCategories = map[string]bool{
	"fari4_stylesheet":        true,
	"legacy_example_guide":    true,
	"pinned_test_fixture":     true,
	"pinned_selfhost_policy":  true,
	"legacy_site_policy":      true,
	"quarantined_python_sdk":  true,
	"fari4_web_game_surface":  true,
	"fari5_selfhost_spec_dsl": true,
}

type editionInventory struct {
	Schema           string             `json:"schema"`
	DefaultEdition   int                `json:"default_edition"`
	PolicySummary    string             `json:"policy_summary"`
	ModuleVersioning moduleVersioning   `json:"module_versioning"`
	Exceptions       []editionException `json:"exceptions"`
}

type moduleVersioning struct {
	ProductReleaseLine string       `json:"product_release_line"`
	PublishedProducts  []string     `json:"published_product_tags"`
	Modules            []moduleSpec `json:"modules"`
	WireSchemas        []string     `json:"wire_schemas"`
}

type moduleSpec struct {
	Path                                string          `json:"path"`
	Dir                                 string          `json:"dir"`
	Status                              string          `json:"status"`
	MajorSuffix                         string          `json:"major_suffix"`
	ReleaseLine                         string          `json:"release_line"`
	NextUnusedTag                       string          `json:"next_unused_tag"`
	ProductMapping                      string          `json:"product_mapping"`
	V5MigrationRequiresBreakingDecision bool            `json:"v5_migration_requires_breaking_decision,omitempty"`
	HistoricalNonSIVTags                []historicalTag `json:"historical_non_siv_tags,omitempty"`
	WireSchemas                         []string        `json:"wire_schemas,omitempty"`
}

type historicalTag struct {
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
	Note   string `json:"note"`
}

type editionException struct {
	Path         string `json:"path"`
	Edition      int    `json:"edition"`
	Category     string `json:"category"`
	Owner        string `json:"owner"`
	Reason       string `json:"reason"`
	ExitCriteria string `json:"exit_criteria"`
}

func resolveEditionRepoRoot(args []string) (string, error) {
	if len(args) > 1 {
		return "", usageError{errors.New("usage: faricheck editions [REPO_ROOT]")}
	}
	if len(args) == 1 {
		if args[0] == "" {
			return "", usageError{errors.New("usage: faricheck editions [REPO_ROOT]")}
		}
		return filepath.Abs(args[0])
	}
	for _, cand := range []string{".", ".."} {
		if _, err := os.Stat(filepath.Join(cand, filepath.FromSlash(editionInventoryRelPath))); err == nil {
			return filepath.Abs(cand)
		}
	}
	return "", fmt.Errorf("could not locate %s from current working directory", editionInventoryRelPath)
}

func editions(args []string, out io.Writer) error {
	root, err := resolveEditionRepoRoot(args)
	if err != nil {
		return err
	}
	return checkEditions(root, out)
}

func checkEditions(repoRoot string, out io.Writer) error {
	invPath := filepath.Join(repoRoot, filepath.FromSlash(editionInventoryRelPath))
	raw, err := os.ReadFile(invPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", editionInventoryRelPath, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var inv editionInventory
	if err := dec.Decode(&inv); err != nil {
		return fmt.Errorf("decode %s: %w", editionInventoryRelPath, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("decode %s: trailing JSON content", editionInventoryRelPath)
	}

	var errs []string
	if inv.Schema != "fari.edition-inventory/1" {
		errs = append(errs, fmt.Sprintf("inventory schema = %q, want %q", inv.Schema, "fari.edition-inventory/1"))
	}
	if inv.DefaultEdition != 5 {
		errs = append(errs, fmt.Sprintf("inventory default_edition = %d, want 5", inv.DefaultEdition))
	}

	errs = append(errs, validateModuleVersioning(repoRoot, inv.ModuleVersioning)...)

	exMap := make(map[string]editionException, len(inv.Exceptions))
	for i, ex := range inv.Exceptions {
		clean := filepath.ToSlash(filepath.Clean(ex.Path))
		if ex.Path == "" || clean != ex.Path || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || clean == ".." {
			errs = append(errs, fmt.Sprintf("exceptions[%d]: invalid relative path %q", i, ex.Path))
			continue
		}
		if _, dup := exMap[ex.Path]; dup {
			errs = append(errs, fmt.Sprintf("exceptions[%d]: duplicate path %q", i, ex.Path))
			continue
		}
		if ex.Category != "" && !allowedExceptionCategories[ex.Category] {
			errs = append(errs, fmt.Sprintf("exception %q: unknown category %q", ex.Path, ex.Category))
		}
		if strings.TrimSpace(ex.ExitCriteria) == "" {
			errs = append(errs, fmt.Sprintf("exception %q: missing exit_criteria", ex.Path))
		}
		exMap[ex.Path] = ex
	}

	var files []string
	walkErr := filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "runs", "dist", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".fari") {
			rel, err := filepath.Rel(repoRoot, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if walkErr != nil {
		return fmt.Errorf("walk %s: %w", repoRoot, walkErr)
	}
	sort.Strings(files)

	seen := make(map[string]bool, len(files))
	fari5Count := 0
	exceptionCount := 0
	for _, rel := range files {
		seen[rel] = true
		ed, isCSS, err := inspectFariSource(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: inspect: %v", rel, err))
			continue
		}
		ex, hasEx := exMap[rel]
		verdict := editionw5.EvaluateFile(
			int32(ed),
			isCSS,
			hasEx,
			strings.TrimSpace(ex.Owner) != "",
			strings.TrimSpace(ex.Reason) != "",
			allowedExceptionCategories[ex.Category],
			hasEx && ex.Edition == ed,
			hasEx && ex.Category == "fari4_stylesheet",
		)
		switch verdict.Tag {
		case "AllowedFari5":
			fari5Count++
		case "AllowedException":
			exceptionCount++
		default:
			errs = append(errs, fmt.Sprintf("%s (edition=%d, stylesheet=%v): policy verdict %s", rel, ed, isCSS, verdict.Tag))
		}
	}

	var orphans []string
	for p := range exMap {
		if !seen[p] {
			orphans = append(orphans, p)
		}
	}
	sort.Strings(orphans)
	for _, p := range orphans {
		errs = append(errs, fmt.Sprintf("orphan exception %q does not exist on disk", p))
	}

	if len(errs) > 0 {
		sort.Strings(errs)
		return fmt.Errorf("edition/versioning policy check failed with %d error(s):\n  - %s", len(errs), strings.Join(errs, "\n  - "))
	}

	fmt.Fprintf(out, "faricheck editions: OK (total=%d, fari5=%d, exceptions=%d, modules=%d, policy=editionw5@%.12s)\n",
		len(files), fari5Count, exceptionCount, len(inv.ModuleVersioning.Modules), editionw5.FariSourceDigest)
	return nil
}

func validateModuleVersioning(repoRoot string, mv moduleVersioning) []string {
	var errs []string
	if len(mv.Modules) == 0 {
		return []string{"module_versioning.modules must not be empty"}
	}
	if len(mv.WireSchemas) == 0 {
		errs = append(errs, "module_versioning.wire_schemas must not be empty")
	}

	hasGit := false
	if _, err := os.Stat(filepath.Join(repoRoot, ".git")); err == nil {
		if _, err := exec.LookPath("git"); err == nil {
			hasGit = true
		}
	}

	foundWire := false
	for _, m := range mv.Modules {
		if m.Path == "github.com/WillBeebe/fari/wire" {
			foundWire = true
		}
		if m.Path == "" || m.Dir == "" || m.NextUnusedTag == "" {
			errs = append(errs, fmt.Sprintf("module %+v: path, dir, and next_unused_tag are required", m))
			continue
		}
		hasSuffix, suffixMajor, suffixErr := parseModuleMajorSuffix(m.Path)
		if suffixErr != nil {
			errs = append(errs, fmt.Sprintf("module %q: %v", m.Path, suffixErr))
			continue
		}
		wantSuffix := ""
		if hasSuffix {
			wantSuffix = fmt.Sprintf("/v%d", suffixMajor)
		}
		if m.MajorSuffix != wantSuffix {
			errs = append(errs, fmt.Sprintf("module %q: major_suffix=%q disagrees with module path suffix %q", m.Path, m.MajorSuffix, wantSuffix))
		}

		if m.Status == "active" {
			gotPath, err := readGoModModulePath(filepath.Join(repoRoot, filepath.FromSlash(m.Dir), "go.mod"))
			if err != nil {
				errs = append(errs, fmt.Sprintf("module %q: read %s/go.mod: %v", m.Path, m.Dir, err))
			} else if gotPath != m.Path {
				errs = append(errs, fmt.Sprintf("module %q: %s/go.mod declares %q", m.Path, m.Dir, gotPath))
			}
		}

		tagPrefix, tagMajor, err := parseNestedSemverTag(m.NextUnusedTag)
		if err != nil {
			errs = append(errs, fmt.Sprintf("module %q: next_unused_tag %q: %v", m.Path, m.NextUnusedTag, err))
		} else {
			if tagPrefix != m.Dir+"/" {
				errs = append(errs, fmt.Sprintf("module %q: next_unused_tag %q prefix %q != %q", m.Path, m.NextUnusedTag, tagPrefix, m.Dir+"/"))
			}
			v := editionw5.EvaluateModuleTag(hasSuffix, int32(suffixMajor), int32(tagMajor), false)
			if v.Tag != "TagValid" {
				errs = append(errs, fmt.Sprintf("module %q: next_unused_tag %q rejected by editionw5 (%s)", m.Path, m.NextUnusedTag, v.Tag))
			}
			if hasGit && gitTagExists(repoRoot, m.NextUnusedTag) {
				errs = append(errs, fmt.Sprintf("module %q: next_unused_tag %q already exists as a git tag", m.Path, m.NextUnusedTag))
			}
		}

		for _, ht := range m.HistoricalNonSIVTags {
			if !isLowerHex40(ht.Commit) {
				errs = append(errs, fmt.Sprintf("module %q: historical tag %q commit %q is not a 40-char lowercase SHA", m.Path, ht.Tag, ht.Commit))
			}
			hPrefix, hMajor, err := parseNestedSemverTag(ht.Tag)
			if err != nil {
				errs = append(errs, fmt.Sprintf("module %q: historical tag %q: %v", m.Path, ht.Tag, err))
				continue
			}
			if hPrefix != m.Dir+"/" {
				errs = append(errs, fmt.Sprintf("module %q: historical tag %q prefix %q != %q", m.Path, ht.Tag, hPrefix, m.Dir+"/"))
			}
			hv := editionw5.EvaluateModuleTag(hasSuffix, int32(suffixMajor), int32(hMajor), true)
			if hv.Tag != "TagHistoricalNonSIV" {
				errs = append(errs, fmt.Sprintf("module %q: historical tag %q verdict = %s, want TagHistoricalNonSIV", m.Path, ht.Tag, hv.Tag))
			}
			// Verify that an unarchived tag at the same major would be rejected by SIV policy.
			if nv := editionw5.EvaluateModuleTag(hasSuffix, int32(suffixMajor), int32(hMajor), false); nv.Tag != "TagInvalidSIV" {
				errs = append(errs, fmt.Sprintf("module %q: non-archived major v%d unexpectedly got %s", m.Path, hMajor, nv.Tag))
			}
			if hasGit && gitTagExists(repoRoot, ht.Tag) {
				gotCommit, err := gitTagCommit(repoRoot, ht.Tag)
				if err != nil {
					errs = append(errs, fmt.Sprintf("module %q: resolve tag %q: %v", m.Path, ht.Tag, err))
				} else if gotCommit != ht.Commit {
					errs = append(errs, fmt.Sprintf("module %q: git tag %q points to %s, inventory records %s", m.Path, ht.Tag, gotCommit, ht.Commit))
				}
			}
		}
	}
	if !foundWire {
		errs = append(errs, `module_versioning.modules missing "github.com/WillBeebe/fari/wire"`)
	}
	return errs
}

func inspectFariSource(path string) (edition int, isStylesheet bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if edition == 0 && strings.HasPrefix(line, "fari ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				n, convErr := strconv.Atoi(fields[1])
				if convErr != nil {
					return -1, false, fmt.Errorf("invalid fari header %q", line)
				}
				edition = n
				continue
			}
		}
		if line == "export stylesheet" || strings.HasPrefix(line, "export stylesheet ") {
			isStylesheet = true
		}
		if edition != 0 && (strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "pure ") || strings.HasPrefix(line, "record ") || strings.HasPrefix(line, "choice ") || strings.HasPrefix(line, "type ") || strings.HasPrefix(line, "opaque ")) {
			break
		}
	}
	return edition, isStylesheet, sc.Err()
}

func readGoModModulePath(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "module ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				return strings.Trim(fields[1], `"`), nil
			}
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no module directive in %s", path)
}

func parseModuleMajorSuffix(modPath string) (bool, int, error) {
	idx := strings.LastIndexByte(modPath, '/')
	if idx < 0 {
		return false, 0, nil
	}
	last := modPath[idx+1:]
	if len(last) >= 2 && last[0] == 'v' {
		n, err := strconv.Atoi(last[1:])
		if err == nil {
			if n < 2 || strconv.Itoa(n) != last[1:] {
				return false, 0, fmt.Errorf("invalid Go major version suffix %q", last)
			}
			return true, n, nil
		}
	}
	return false, 0, nil
}

func parseNestedSemverTag(tag string) (prefix string, major int, err error) {
	idx := strings.LastIndexByte(tag, '/')
	ver := tag
	if idx >= 0 {
		prefix = tag[:idx+1]
		ver = tag[idx+1:]
	}
	if !strings.HasPrefix(ver, "v") {
		return "", 0, fmt.Errorf("tag version %q must start with v", ver)
	}
	core := strings.SplitN(ver[1:], "-", 2)[0]
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return "", 0, fmt.Errorf("tag version %q must have major.minor.patch", ver)
	}
	for _, p := range parts {
		if p == "" {
			return "", 0, fmt.Errorf("invalid semver component in %q", ver)
		}
		if _, err := strconv.Atoi(p); err != nil {
			return "", 0, fmt.Errorf("non-numeric semver component in %q", ver)
		}
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return "", 0, err
	}
	return prefix, maj, nil
}

func isLowerHex40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func gitTagExists(repoRoot, tag string) bool {
	cmd := exec.Command("git", "-C", repoRoot, "show-ref", "--verify", "--quiet", "refs/tags/"+tag)
	return cmd.Run() == nil
}

func gitTagCommit(repoRoot, tag string) (string, error) {
	out, err := exec.Command("git", "-C", repoRoot, "rev-parse", "refs/tags/"+tag+"^{commit}").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
