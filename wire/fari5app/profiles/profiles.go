package profiles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// ManifestSchemaVersion identifies the canonical profile bundle manifest schema.
const ManifestSchemaVersion = "fari5app.profiles/1"

// ProfileKind identifies one of the six P4 application output profiles.
type ProfileKind string

const (
	ProfileService  ProfileKind = "service"
	ProfileWorkflow ProfileKind = "workflow"
	ProfileStore    ProfileKind = "store"
	ProfileProtocol ProfileKind = "protocol"
	ProfileCLI      ProfileKind = "cli"
	ProfileClient   ProfileKind = "client"
)

// AllProfiles returns all six P4 application profiles in canonical deterministic order.
func AllProfiles() []ProfileKind {
	return []ProfileKind{
		ProfileService,
		ProfileWorkflow,
		ProfileStore,
		ProfileProtocol,
		ProfileCLI,
		ProfileClient,
	}
}

// ParseProfile parses a profile name into a validated ProfileKind.
func ParseProfile(name string) (ProfileKind, error) {
	switch ProfileKind(strings.ToLower(strings.TrimSpace(name))) {
	case ProfileService:
		return ProfileService, nil
	case ProfileWorkflow:
		return ProfileWorkflow, nil
	case ProfileStore:
		return ProfileStore, nil
	case ProfileProtocol:
		return ProfileProtocol, nil
	case ProfileCLI:
		return ProfileCLI, nil
	case ProfileClient:
		return ProfileClient, nil
	default:
		return "", fmt.Errorf("unknown P4 application profile %q", name)
	}
}

// Options configures P4 application profile generation from a unified *ir.Program.
type Options struct {
	// PackageName sets the emitted Go package name. Defaults to a sanitized version of prog.Module.
	PackageName string
	// Profiles restricts emission to the requested profiles. When empty, all profiles present in prog are emitted.
	Profiles []ProfileKind
	// RequireAll fails closed when any requested profile (or any of all 6 when Profiles is empty) has no spec in prog.
	RequireAll bool
	// EmitJSClient controls emission of client.mjs and client.d.ts alongside client.go (defaults to true).
	EmitJSClient *bool
	// Target specifies the capability registry target used for admission (defaults to caps.TargetGoApp).
	Target caps.TargetKind
	// Registry optionally overrides caps.Default().
	Registry *caps.Registry
}

// GeneratedFile represents one emitted artifact in a profile Bundle.
type GeneratedFile struct {
	Path     string      `json:"path"`
	Profile  ProfileKind `json:"profile,omitempty"`
	Language string      `json:"language"` // "go", "js", "ts", "json"
	Content  []byte      `json:"-"`
	SHA256   string      `json:"sha256"`
	Bytes    int         `json:"bytes"`
}

// HostBoundarySpec documents responsibilities retained strictly by the native host.
type HostBoundarySpec struct {
	OwnsListeners         bool `json:"owns_listeners"`
	OwnsDatabaseDrivers   bool `json:"owns_database_drivers"`
	OwnsCredentialsAuth   bool `json:"owns_credentials_auth"`
	OwnsDurableCommits    bool `json:"owns_durable_commits"`
	OwnsFilesystemProcess bool `json:"owns_filesystem_process"`
	ExplicitMigrationGate bool `json:"explicit_migration_gate"`
}

// ProfileManifest is the deterministic, digest-pinned build manifest for an emitted P4 bundle.
type ProfileManifest struct {
	ABI             string           `json:"abi"`
	SchemaVersion   string           `json:"schema_version"`
	Module          string           `json:"module"`
	PackageName     string           `json:"package_name"`
	Target          caps.TargetKind  `json:"target"`
	SourceDigest    string           `json:"source_digest"`
	InterfaceDigest string           `json:"interface_digest"`
	PlanDigest      string           `json:"plan_digest"`
	Profiles        []ProfileKind    `json:"profiles"`
	ZeroNexumDeps   bool             `json:"zero_nexum_deps"`
	HostBoundaries  HostBoundarySpec `json:"host_boundaries"`
	Files           []GeneratedFile  `json:"files"`
}

// Bundle contains all deterministically generated source files and manifest metadata.
type Bundle struct {
	Manifest ProfileManifest          `json:"manifest"`
	Files    []GeneratedFile          `json:"files"`
	ByPath   map[string]GeneratedFile `json:"-"`
	Explain  *ir.ExplainReport        `json:"explain,omitempty"`
}

// Generate validates prog via ir.Verify, caps.Admit, and P4 cross-profile soundness
// checks, then deterministically generates standalone Go (and JS/TS client) outputs
// from the unified *ir.Program with zero Nexum dependency.
func Generate(prog *ir.Program, opts Options) (*Bundle, ir.DiagList) {
	if prog == nil {
		return nil, ir.DiagList{ir.NewDiag(ir.ErrSyntax, ir.Span{}, "profiles.Generate requires a non-nil *ir.Program")}
	}

	target := opts.Target
	if target == "" {
		target = caps.TargetGoApp
	}
	reg := opts.Registry
	if reg == nil {
		reg = caps.Default()
	}

	// Step 1: Independent IR verification and capability-registry target admission.
	verifyRes, irDiags := ir.Verify(prog)
	var diags ir.DiagList
	if irDiags.HasErrors() {
		diags.Add(irDiags...)
	}
	admitRep, admitDiags := reg.Admit(prog, target)
	if admitDiags.HasErrors() {
		diags.Add(admitDiags...)
	}
	if diags.HasErrors() || admitRep == nil || !admitRep.Admitted {
		return nil, diags.Sort()
	}

	// Step 2: Determine requested profiles and verify target feature admission for each.
	selected, selDiags := resolveSelectedProfiles(prog, opts, reg, target)
	if selDiags.HasErrors() {
		return nil, selDiags.Sort()
	}

	// Step 3: Deep P4 cross-profile validation.
	pkgName := opts.PackageName
	if pkgName == "" {
		pkgName = sanitizeGoPackage(prog.Module)
	}
	if !isValidGoIdent(pkgName) || isGoKeyword(pkgName) {
		diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "invalid Go package name %q", pkgName))
		return nil, diags.Sort()
	}

	p4Diags := validateProfiles(prog, selected)
	if p4Diags.HasErrors() {
		return nil, p4Diags.Sort()
	}

	emitJS := true
	if opts.EmitJSClient != nil {
		emitJS = *opts.EmitJSClient
	}

	ctx := newEmitContext(prog, pkgName, selected, verifyRes)

	var files []GeneratedFile
	addFile := func(path string, prof ProfileKind, lang string, raw []byte) {
		sum := sha256.Sum256(raw)
		files = append(files, GeneratedFile{
			Path:     path,
			Profile:  prof,
			Language: lang,
			Content:  raw,
			SHA256:   hex.EncodeToString(sum[:]),
			Bytes:    len(raw),
		})
	}

	// Always emit shared types, boundary validators, errors, trace recorder, and compiled IR functions.
	typesSrc, err := ctx.emitTypesGo()
	if err != nil {
		var ce *irCompileError
		if errors.As(err, &ce) && ce != nil {
			diags.Add(ir.NewDiag(ce.Code, ce.Span, "%s", ce.Msg))
		} else {
			diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit types.go: %v", err))
		}
		return nil, diags.Sort()
	}
	addFile("types.go", "", "go", typesSrc)

	for _, prof := range selected {
		switch prof {
		case ProfileStore:
			src, err := ctx.emitStoreGo()
			if err != nil {
				diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit store.go: %v", err))
				return nil, diags.Sort()
			}
			addFile("store.go", ProfileStore, "go", src)
		case ProfileService:
			src, err := ctx.emitServiceGo()
			if err != nil {
				diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit service.go: %v", err))
				return nil, diags.Sort()
			}
			addFile("service.go", ProfileService, "go", src)
		case ProfileWorkflow:
			src, err := ctx.emitWorkflowGo()
			if err != nil {
				diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit workflow.go: %v", err))
				return nil, diags.Sort()
			}
			addFile("workflow.go", ProfileWorkflow, "go", src)
		case ProfileProtocol:
			src, err := ctx.emitProtocolGo()
			if err != nil {
				diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit protocol.go: %v", err))
				return nil, diags.Sort()
			}
			addFile("protocol.go", ProfileProtocol, "go", src)
		case ProfileCLI:
			src, err := ctx.emitCLIGo()
			if err != nil {
				diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit cli.go: %v", err))
				return nil, diags.Sort()
			}
			addFile("cli.go", ProfileCLI, "go", src)
		case ProfileClient:
			src, err := ctx.emitClientGo()
			if err != nil {
				diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit client.go: %v", err))
				return nil, diags.Sort()
			}
			addFile("client.go", ProfileClient, "go", src)
			if emitJS {
				mjsSrc, err := ctx.emitClientJS()
				if err != nil {
					diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit client.mjs: %v", err))
					return nil, diags.Sort()
				}
				addFile("client.mjs", ProfileClient, "js", mjsSrc)
				dtsSrc, err := ctx.emitClientDTS()
				if err != nil {
					diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit client.d.ts: %v", err))
					return nil, diags.Sort()
				}
				addFile("client.d.ts", ProfileClient, "ts", dtsSrc)
			}
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})

	manifest := ProfileManifest{
		ABI:             prog.ABI,
		SchemaVersion:   ManifestSchemaVersion,
		Module:          prog.Module,
		PackageName:     pkgName,
		Target:          target,
		SourceDigest:    verifyRes.SourceDigest,
		InterfaceDigest: verifyRes.InterfaceDigest,
		PlanDigest:      verifyRes.PlanDigest,
		Profiles:        selected,
		ZeroNexumDeps:   true,
		HostBoundaries: HostBoundarySpec{
			OwnsListeners:         true,
			OwnsDatabaseDrivers:   true,
			OwnsCredentialsAuth:   true,
			OwnsDurableCommits:    true,
			OwnsFilesystemProcess: true,
			ExplicitMigrationGate: true,
		},
		Files: append([]GeneratedFile(nil), files...),
	}

	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "marshal manifest.json: %v", err))
		return nil, diags.Sort()
	}
	manifestJSON = append(manifestJSON, '\n')
	addFile("manifest.json", "", "json", manifestJSON)
	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})

	byPath := make(map[string]GeneratedFile, len(files))
	for _, f := range files {
		byPath[f.Path] = f
	}

	return &Bundle{
		Manifest: manifest,
		Files:    files,
		ByPath:   byPath,
		Explain:  verifyRes.Explain,
	}, nil
}

// GenerateProfile emits a single P4 profile plus shared types and manifest.
func GenerateProfile(prog *ir.Program, prof ProfileKind, opts Options) (*Bundle, ir.DiagList) {
	opts.Profiles = []ProfileKind{prof}
	opts.RequireAll = true
	return Generate(prog, opts)
}

// WriteToDir writes every generated file in b under dir using exclusive file
// creation (O_EXCL). It refuses path traversal, symlinks, duplicate paths, or
// any pre-existing target file, and rolls back all newly created files and
// directories on any write failure so partial bundles are never published.
func (b *Bundle) WriteToDir(dir string) error {
	return b.writeToDirWithHook(dir, nil)
}

// WriteFilesExclusive writes a path->bytes bundle under dir using pre-flight
// validation, O_EXCL exclusive file creation, and full rollback of newly created
// files and directories on any collision or write error.
func WriteFilesExclusive(dir string, files map[string][]byte, mode os.FileMode) error {
	if len(files) == 0 {
		return fmt.Errorf("cannot write empty file bundle")
	}
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	plannedInput := make([]GeneratedFile, 0, len(names))
	for _, k := range names {
		plannedInput = append(plannedInput, GeneratedFile{Path: k, Content: files[k]})
	}
	return writeBundleFiles(dir, plannedInput, mode, nil)
}

type plannedBundleFile struct {
	rel     string // slash-clean relative path for display/hooks
	osRel   string // platform-native relative path under os.Root
	content []byte
}

type writtenBundleFile struct {
	osRel string
	info  os.FileInfo
}

func (b *Bundle) writeToDirWithHook(dir string, beforeWrite func(rel string) error) error {
	if b == nil {
		return fmt.Errorf("cannot write nil bundle")
	}
	if len(b.Files) == 0 {
		return fmt.Errorf("cannot write empty bundle")
	}
	return writeBundleFiles(dir, b.Files, 0o644, beforeWrite)
}

func writeBundleFiles(dir string, files []GeneratedFile, mode os.FileMode, beforeWrite func(rel string) error) error {
	if mode == 0 {
		mode = 0o644
	}
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("target directory must not be empty")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve target directory: %w", err)
	}

	if st, err := os.Stat(absDir); err == nil {
		if !st.IsDir() {
			return fmt.Errorf("target path %q exists and is not a directory", dir)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat target directory %s: %w", absDir, err)
	}

	// Early path validation on every relative file path before touching disk.
	planned := make([]plannedBundleFile, 0, len(files))
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		if f.Path == "" || strings.HasPrefix(f.Path, "/") || filepath.IsAbs(f.Path) || strings.Contains(f.Path, "\\") || filepath.VolumeName(f.Path) != "" {
			return fmt.Errorf("unsafe generated file path %q", f.Path)
		}
		clean := path.Clean(f.Path)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			return fmt.Errorf("path traversal rejected for %q", f.Path)
		}
		if seen[clean] {
			return fmt.Errorf("duplicate generated file path %q", clean)
		}
		seen[clean] = true
		planned = append(planned, plannedBundleFile{
			rel:     clean,
			osRel:   filepath.FromSlash(clean),
			content: f.Content,
		})
	}

	var createdTopDirs []string
	if err := mkdirAllTracked(absDir, &createdTopDirs); err != nil {
		for i := len(createdTopDirs) - 1; i >= 0; i-- {
			_ = os.Remove(createdTopDirs[i])
		}
		return fmt.Errorf("mkdir %s: %w", absDir, err)
	}

	root, err := os.OpenRoot(absDir)
	if err != nil {
		for i := len(createdTopDirs) - 1; i >= 0; i-- {
			_ = os.Remove(createdTopDirs[i])
		}
		return fmt.Errorf("open output root %s: %w", absDir, err)
	}

	var createdSubDirs []string
	var createdFiles []writtenBundleFile
	rollback := func() {
		for i := len(createdFiles) - 1; i >= 0; i-- {
			cf := createdFiles[i]
			if cur, lerr := root.Lstat(cf.osRel); lerr == nil && os.SameFile(cf.info, cur) {
				_ = root.Remove(cf.osRel)
			}
		}
		for i := len(createdSubDirs) - 1; i >= 0; i-- {
			_ = root.Remove(createdSubDirs[i])
		}
		_ = root.Close()
		for i := len(createdTopDirs) - 1; i >= 0; i-- {
			_ = os.Remove(createdTopDirs[i])
		}
	}

	// Pre-flight check inside confined os.Root before writing any file.
	for _, p := range planned {
		if err := checkRootSubpathVacant(root, p.rel); err != nil {
			rollback()
			return err
		}
	}

	for _, p := range planned {
		if subDir := path.Dir(p.rel); subDir != "." {
			if err := mkdirAllRootTracked(root, subDir, &createdSubDirs); err != nil {
				rollback()
				return fmt.Errorf("mkdir parent for %s: %w", p.rel, err)
			}
		}
		if beforeWrite != nil {
			if err := beforeWrite(p.rel); err != nil {
				rollback()
				return err
			}
		}
		info, err := writeRootFileExclusive(root, p.osRel, p.content, mode)
		if err != nil {
			rollback()
			return fmt.Errorf("write %s: %w", p.rel, err)
		}
		createdFiles = append(createdFiles, writtenBundleFile{osRel: p.osRel, info: info})
	}
	if err := root.Close(); err != nil {
		return fmt.Errorf("close output root %s: %w", absDir, err)
	}
	return nil
}

func checkRootSubpathVacant(root *os.Root, cleanRel string) error {
	parts := strings.Split(cleanRel, "/")
	cur := ""
	for i, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		st, err := root.Lstat(cur)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspect %s: %w", cleanRel, err)
		}
		isLeaf := i == len(parts)-1
		if isLeaf {
			return fmt.Errorf("output path %q already exists (refusing to overwrite): %w", cleanRel, os.ErrExist)
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf("intermediate path %s is not a directory", cur)
		}
	}
	return nil
}

func mkdirAllRootTracked(root *os.Root, slashDir string, created *[]string) error {
	parts := strings.Split(slashDir, "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		st, err := root.Lstat(cur)
		if err == nil {
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				return fmt.Errorf("%s exists and is not a directory", cur)
			}
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		if err := root.Mkdir(cur, 0o755); err != nil {
			if st2, err2 := root.Lstat(cur); err2 == nil && st2.IsDir() {
				continue
			}
			return err
		}
		*created = append(*created, cur)
	}
	return nil
}

func mkdirAllTracked(dir string, createdDirs *[]string) error {
	clean := filepath.Clean(dir)
	var missing []string
	cur := clean
	for {
		st, err := os.Lstat(cur)
		if err == nil {
			if !st.IsDir() {
				if cur == clean || st.Mode()&os.ModeSymlink != 0 {
					if st2, err2 := os.Stat(cur); err2 == nil && st2.IsDir() {
						break
					}
				}
				return fmt.Errorf("%s exists and is not a directory", cur)
			}
			break
		}
		if !os.IsNotExist(err) {
			return err
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	for i := len(missing) - 1; i >= 0; i-- {
		d := missing[i]
		if err := os.Mkdir(d, 0o755); err != nil {
			if st, serr := os.Stat(d); serr == nil && st.IsDir() {
				continue
			}
			return err
		}
		*createdDirs = append(*createdDirs, d)
	}
	return nil
}

func writeRootFileExclusive(root *os.Root, osRel string, data []byte, mode os.FileMode) (os.FileInfo, error) {
	f, err := root.OpenFile(osRel, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		_ = root.Remove(osRel)
		return nil, statErr
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		if cur, lerr := root.Lstat(osRel); lerr == nil && os.SameFile(info, cur) {
			_ = root.Remove(osRel)
		}
		if writeErr != nil {
			return nil, writeErr
		}
		return nil, closeErr
	}
	return info, nil
}

func resolveSelectedProfiles(prog *ir.Program, opts Options, reg *caps.Registry, target caps.TargetKind) ([]ProfileKind, ir.DiagList) {
	var diags ir.DiagList
	requested := opts.Profiles
	explicit := len(requested) > 0
	if !explicit {
		if opts.RequireAll {
			requested = AllProfiles()
		} else {
			for _, p := range AllProfiles() {
				if programHasProfile(prog, p) {
					requested = append(requested, p)
				}
			}
		}
	}
	if len(requested) == 0 {
		diags.Add(ir.NewDiag(ir.ErrKind, ir.Span{}, "program %q declares no P4 application profiles (service, workflow, store, protocol, cli, or client)", prog.Module))
		return nil, diags
	}

	seen := make(map[ProfileKind]bool, len(requested))
	var selected []ProfileKind
	for _, p := range requested {
		if seen[p] {
			continue
		}
		seen[p] = true
		feat, ok := profileFeatureKey(p)
		if !ok {
			diags.Add(ir.NewDiag(ir.ErrKind, ir.Span{}, "unknown profile kind %q", p))
			continue
		}
		if !reg.AllowsFeature(target, feat) {
			diags.Add(ir.NewDiag(ir.ErrTarget, ir.Span{}, "target %s does not support profile %q (missing capability %q)", target, p, feat).WithTarget(string(target)))
			continue
		}
		if !programHasProfile(prog, p) {
			if explicit || opts.RequireAll {
				diags.Add(ir.NewDiag(ir.ErrScope, ir.Span{}, "requested profile %q is not declared in program %q", p, prog.Module))
			}
			continue
		}
		selected = append(selected, p)
	}

	// Order deterministically matching AllProfiles order.
	order := map[ProfileKind]int{
		ProfileService:  0,
		ProfileWorkflow: 1,
		ProfileStore:    2,
		ProfileProtocol: 3,
		ProfileCLI:      4,
		ProfileClient:   5,
	}
	sort.Slice(selected, func(i, j int) bool {
		return order[selected[i]] < order[selected[j]]
	})
	return selected, diags
}

func programHasProfile(prog *ir.Program, p ProfileKind) bool {
	switch p {
	case ProfileService:
		return len(prog.Services) > 0
	case ProfileWorkflow:
		return len(prog.Workflows) > 0
	case ProfileStore:
		return len(prog.Stores) > 0
	case ProfileProtocol:
		return len(prog.Protocols) > 0
	case ProfileCLI:
		return len(prog.CLIs) > 0
	case ProfileClient:
		return len(prog.Clients) > 0
	default:
		return false
	}
}

func profileFeatureKey(p ProfileKind) (caps.FeatureKey, bool) {
	switch p {
	case ProfileService:
		return caps.FeatService, true
	case ProfileWorkflow:
		return caps.FeatWorkflow, true
	case ProfileStore:
		return caps.FeatStore, true
	case ProfileProtocol:
		return caps.FeatProtocol, true
	case ProfileCLI:
		return caps.FeatCLI, true
	case ProfileClient:
		return caps.FeatClient, true
	default:
		return "", false
	}
}
