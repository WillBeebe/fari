package profiles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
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
		diags.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "emit types.go: %v", err))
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

// WriteToDir writes every generated file in b under dir, refusing path traversal.
func (b *Bundle) WriteToDir(dir string) error {
	if b == nil {
		return fmt.Errorf("cannot write nil bundle")
	}
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("target directory must not be empty")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve target directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", absDir, err)
	}
	for _, f := range b.Files {
		if f.Path == "" || filepath.IsAbs(f.Path) || strings.Contains(f.Path, "\\") {
			return fmt.Errorf("unsafe generated file path %q", f.Path)
		}
		clean := filepath.Clean(f.Path)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("path traversal rejected for %q", f.Path)
		}
		dst := filepath.Join(absDir, clean)
		rel, err := filepath.Rel(absDir, dst)
		if err != nil || strings.HasPrefix(rel, "..") {
			return fmt.Errorf("resolved path %q escapes %q", dst, absDir)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("mkdir parent for %s: %w", dst, err)
		}
		if err := os.WriteFile(dst, f.Content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dst, err)
		}
	}
	return nil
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
