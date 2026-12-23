package modules

import (
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

// ApplicationABI identifies exported Fari 5 Application Profile v1 modules.
// It is strictly disjoint from fari.conversation/1, fari.conversation/2, and pure fari.go_library/1 modules.
const ApplicationABI = ir.ABI

// ApplicationABI2 identifies exported Fari 5 Application Profile v2 modules with native Million8 support.
const ApplicationABI2 = ir.ABI2

func isSupportedApplicationABI(abi string) bool {
	return abi == ApplicationABI || abi == ApplicationABI2
}

// ApplicationInterface describes a verified, content-addressed fari.application/1
// or fari.application/2 provider without leaking implementation bodies or filesystem paths.
type ApplicationInterface struct {
	ABI string `json:"abi"`
	Pin
	SourceDigest    string           `json:"source_digest"`
	CanonicalSource string           `json:"canonical_source_digest"`
	PlanDigest      string           `json:"plan_digest"`
	Profile         ir.Profile       `json:"profile"`
	ProfileDigest   string           `json:"profile_digest"`
	Imports         []ir.ImportPin   `json:"imports,omitempty"`
	Explain         ir.ExplainReport `json:"explain"`
}

// DescribeApplication verifies p and builds its canonical fari.application/1 or
// fari.application/2 descriptor using p.EffectiveABI() without altering v1 descriptors.
func DescribeApplication(id string, p *ir.Program) (ApplicationInterface, error) {
	if !validPath(id) || p == nil {
		return ApplicationInterface{}, fmt.Errorf("invalid application module %q", id)
	}
	if p.ABI != "" && !isSupportedApplicationABI(p.ABI) {
		return ApplicationInterface{}, fmt.Errorf("incompatible application ABI %q for %q", p.ABI, id)
	}
	effABI := p.EffectiveABI()
	if p.ABI == ApplicationABI2 && effABI != ApplicationABI2 {
		return ApplicationInterface{}, fmt.Errorf("incompatible application ABI %q for %q (expected %q)", p.ABI, id, effABI)
	}
	vr, diags := ir.Verify(p)
	if diags.HasErrors() || vr == nil || !vr.Valid {
		return ApplicationInterface{}, fmt.Errorf("verify application %q: %s", id, diags.Error())
	}
	exp, err := ir.Explain(p)
	if err != nil {
		return ApplicationInterface{}, fmt.Errorf("explain application %q: %w", id, err)
	}
	normExp := *exp
	normExp.ABI = effABI
	normExp.Imports = normalizeAppImports(exp.Imports)
	imports := normalizeAppImports(p.Imports)

	return ApplicationInterface{
		ABI:             effABI,
		Pin:             Pin{Module: id, Digest: vr.InterfaceDigest},
		SourceDigest:    vr.SourceDigest,
		CanonicalSource: exp.CanonicalSourceDigest,
		PlanDigest:      vr.PlanDigest,
		Profile:         p.Profile,
		ProfileDigest:   digest(p.Profile),
		Imports:         imports,
		Explain:         normExp,
	}, nil
}

type loadedApp struct {
	iface  ApplicationInterface
	prog   *ir.Program
	height int
}

type appLoader struct {
	root   fs.FS
	active map[string]bool
	loaded map[string]loadedApp
}

func normalizeAppDigest(s string) string {
	return strings.TrimPrefix(s, "sha256:")
}

// VerifyApplicationInterface validates a pinned fari.application/1 descriptor
// (and all transitive dependency descriptor pins in root) without reading or
// compiling provider implementation sources.
func VerifyApplicationInterface(root fs.FS, importer string, pin Pin) (ApplicationInterface, error) {
	if root == nil {
		return ApplicationInterface{}, fmt.Errorf("application module root is nil")
	}
	if !validPath(importer) {
		return ApplicationInterface{}, fmt.Errorf("invalid importer %q", importer)
	}
	al := &appLoader{
		root:   root,
		active: map[string]bool{},
		loaded: map[string]loadedApp{},
	}
	return al.verifyDescriptorRecursive(importer, pin, "")
}

func (al *appLoader) verifyDescriptorRecursive(importer string, pin Pin, expectedSource string) (ApplicationInterface, error) {
	if err := validateEdge(importer, pin); err != nil {
		return ApplicationInterface{}, err
	}
	if expectedSource != "" && !hexDigest.MatchString(expectedSource) {
		return ApplicationInterface{}, fmt.Errorf("expected a pinned lowercase SHA-256 source digest for %q", pin.Module)
	}
	if al.active[pin.Module] {
		return ApplicationInterface{}, fmt.Errorf("cyclic application import of %q", pin.Module)
	}
	if cached, ok := al.loaded[pin.Module]; ok {
		if pin.Digest != cached.iface.Pin.Digest {
			return ApplicationInterface{}, fmt.Errorf("conflicting application pins for %q", pin.Module)
		}
		if expectedSource != "" && cached.iface.SourceDigest != expectedSource {
			return ApplicationInterface{}, fmt.Errorf("conflicting application source digest for %q: expected %s, got %s", pin.Module, expectedSource, cached.iface.SourceDigest)
		}
		if len(al.active)+cached.height > maxDepth {
			return ApplicationInterface{}, fmt.Errorf("application module graph exceeds %d levels", maxDepth)
		}
		return cached.iface, nil
	}
	if len(al.active) >= maxDepth || len(al.active)+len(al.loaded) >= maxModules {
		return ApplicationInterface{}, fmt.Errorf("application module graph exceeds %d levels or %d modules", maxDepth, maxModules)
	}
	al.active[pin.Module] = true
	defer delete(al.active, pin.Module)

	iface, err := readAndCheckAppDescriptor(al.root, pin)
	if err != nil {
		return ApplicationInterface{}, err
	}
	if expectedSource != "" && iface.SourceDigest != expectedSource {
		return ApplicationInterface{}, fmt.Errorf("application %q source digest mismatch: expected %s, got %s", pin.Module, expectedSource, iface.SourceDigest)
	}
	height := 1
	seen := make(map[string]bool, len(iface.Imports))
	for _, imp := range iface.Imports {
		if seen[imp.Module] {
			return ApplicationInterface{}, fmt.Errorf("application %q duplicate import %q", pin.Module, imp.Module)
		}
		seen[imp.Module] = true
		subPin := Pin{Module: imp.Module, Digest: normalizeAppDigest(imp.InterfaceDigest)}
		subSrc := normalizeAppDigest(imp.SourceDigest)
		if _, err := al.verifyDescriptorRecursive(pin.Module, subPin, subSrc); err != nil {
			return ApplicationInterface{}, fmt.Errorf("application %q dependency %q: %w", pin.Module, imp.Module, err)
		}
		height = max(height, 1+al.loaded[imp.Module].height)
	}
	al.loaded[pin.Module] = loadedApp{iface: iface, height: height}
	return iface, nil
}

func readAndCheckAppDescriptor(root fs.FS, pin Pin) (ApplicationInterface, error) {
	l := loader{Options: Options{Root: root}}
	var iface ApplicationInterface
	if err := l.readDescriptor(pin.Module, &iface); err != nil {
		return ApplicationInterface{}, err
	}
	if !isSupportedApplicationABI(iface.ABI) {
		return ApplicationInterface{}, fmt.Errorf("incompatible application ABI %q for %q (want %q or %q)", iface.ABI, pin.Module, ApplicationABI, ApplicationABI2)
	}
	if iface.Pin != pin || !hexDigest.MatchString(iface.SourceDigest) || !hexDigest.MatchString(iface.CanonicalSource) || !hexDigest.MatchString(iface.PlanDigest) {
		return ApplicationInterface{}, fmt.Errorf("application interface mismatch for %q", pin.Module)
	}
	if iface.ProfileDigest != digest(iface.Profile) {
		return ApplicationInterface{}, fmt.Errorf("application profile digest mismatch for %q", pin.Module)
	}
	if iface.Explain.ABI != iface.ABI ||
		iface.Explain.Module == "" ||
		iface.Explain.InterfaceDigest != pin.Digest ||
		iface.Explain.PlanDigest != iface.PlanDigest ||
		iface.Explain.SourceDigest != iface.SourceDigest ||
		iface.Explain.CanonicalSourceDigest != iface.CanonicalSource ||
		!appImportsEqual(iface.Imports, iface.Explain.Imports) {
		return ApplicationInterface{}, fmt.Errorf("inconsistent application explain metadata for %q", pin.Module)
	}
	switch iface.ABI {
	case ApplicationABI:
		if iface.Explain.Work.UsesMillion8 || len(iface.Explain.Million8Schemas) > 0 {
			return ApplicationInterface{}, fmt.Errorf("application %q declares %s with Million8 metadata", pin.Module, iface.ABI)
		}
	case ApplicationABI2:
		if !iface.Explain.Work.UsesMillion8 {
			return ApplicationInterface{}, fmt.Errorf("application %q declares %s without uses_million8 metadata", pin.Module, iface.ABI)
		}
		for i, schema := range iface.Explain.Million8Schemas {
			if i > 0 && iface.Explain.Million8Schemas[i-1] >= schema {
				return ApplicationInterface{}, fmt.Errorf("application %q has unsorted or duplicate Million8 schema %q", pin.Module, schema)
			}
			if _, ok := million8cat.LookupSchema(schema); !ok {
				return ApplicationInterface{}, fmt.Errorf("application %q references unknown Million8 schema %q", pin.Module, schema)
			}
		}
	}
	seen := make(map[string]bool, len(iface.Imports))
	for _, imp := range iface.Imports {
		if seen[imp.Module] {
			return ApplicationInterface{}, fmt.Errorf("application %q duplicate dependency %q", pin.Module, imp.Module)
		}
		seen[imp.Module] = true
		subPin := Pin{Module: imp.Module, Digest: normalizeAppDigest(imp.InterfaceDigest)}
		if err := validateEdge(pin.Module, subPin); err != nil {
			return ApplicationInterface{}, fmt.Errorf("application %q invalid dependency %q: %w", pin.Module, imp.Module, err)
		}
		if imp.SourceDigest != "" && !hexDigest.MatchString(normalizeAppDigest(imp.SourceDigest)) {
			return ApplicationInterface{}, fmt.Errorf("application %q invalid source digest for dependency %q", pin.Module, imp.Module)
		}
	}
	return iface, nil
}

// LoadApplication verifies an application provider descriptor and source against pin.
// It rejects conversation descriptors, pure library descriptors, tampered JSON metadata,
// incompatible interface edits, and unauthorized internal package imports.
func LoadApplication(root fs.FS, importer string, pin Pin) (*ir.Program, error) {
	if root == nil {
		return nil, fmt.Errorf("application module root is nil")
	}
	if !validPath(importer) {
		return nil, fmt.Errorf("invalid importer %q", importer)
	}
	al := &appLoader{
		root:   root,
		active: map[string]bool{},
		loaded: map[string]loadedApp{},
	}
	return al.loadRecursive(importer, pin, "")
}

func (al *appLoader) loadRecursive(importer string, pin Pin, expectedSource string) (*ir.Program, error) {
	if err := validateEdge(importer, pin); err != nil {
		return nil, err
	}
	if expectedSource != "" && !hexDigest.MatchString(expectedSource) {
		return nil, fmt.Errorf("expected a pinned lowercase SHA-256 source digest for %q", pin.Module)
	}
	if al.active[pin.Module] {
		return nil, fmt.Errorf("cyclic application import of %q", pin.Module)
	}
	if cached, ok := al.loaded[pin.Module]; ok {
		if pin.Digest != cached.iface.Pin.Digest {
			return nil, fmt.Errorf("conflicting application pins for %q", pin.Module)
		}
		if expectedSource != "" && (cached.iface.SourceDigest != expectedSource || ir.ComputeSourceDigest(cached.prog) != expectedSource) {
			return nil, fmt.Errorf("conflicting application source digest for %q", pin.Module)
		}
		if len(al.active)+cached.height > maxDepth {
			return nil, fmt.Errorf("application module graph exceeds %d levels", maxDepth)
		}
		return cached.prog, nil
	}
	if len(al.active) >= maxDepth || len(al.active)+len(al.loaded) >= maxModules {
		return nil, fmt.Errorf("application module graph exceeds %d levels or %d modules", maxDepth, maxModules)
	}
	al.active[pin.Module] = true
	defer delete(al.active, pin.Module)

	iface, err := readAndCheckAppDescriptor(al.root, pin)
	if err != nil {
		return nil, err
	}
	if expectedSource != "" && iface.SourceDigest != expectedSource {
		return nil, fmt.Errorf("application %q descriptor source digest mismatch: expected %s, got %s", pin.Module, expectedSource, iface.SourceDigest)
	}

	l := loader{Options: Options{Root: al.root}}
	path := pin.Module + ".fari"
	src, err := l.read(path, frontend.MaxSource)
	if err != nil {
		return nil, err
	}
	if !frontend.IsApplication(src) {
		return nil, fmt.Errorf("module %q source is not %s", pin.Module, ApplicationABI)
	}
	res, diags := frontend.Compile(path, src)
	if diags.HasErrors() || res == nil || res.Program == nil {
		return nil, fmt.Errorf("compile application %q: %s", pin.Module, diags.Error())
	}
	checked, err := DescribeApplication(pin.Module, res.Program)
	if err != nil {
		return nil, err
	}
	if checked.ABI != iface.ABI || checked.Pin != pin || checked.ProfileDigest != iface.ProfileDigest ||
		checked.Explain.Module != iface.Explain.Module ||
		checked.Explain.Work.UsesMillion8 != iface.Explain.Work.UsesMillion8 ||
		!slices.Equal(checked.Explain.Million8Schemas, iface.Explain.Million8Schemas) ||
		!reflect.DeepEqual(checked.Profile, iface.Profile) ||
		!appImportsEqual(checked.Imports, iface.Imports) ||
		!maps.Equal(checked.Explain.TypeBounds, iface.Explain.TypeBounds) ||
		!maps.Equal(checked.Explain.InferredEffects, iface.Explain.InferredEffects) ||
		!slices.Equal(checked.Explain.DeclaredEffects, iface.Explain.DeclaredEffects) {
		return nil, fmt.Errorf("provider %q has changed application interface", pin.Module)
	}
	if expectedSource != "" && checked.SourceDigest != expectedSource {
		return nil, fmt.Errorf("provider %q source digest changed: expected %s, got %s", pin.Module, expectedSource, checked.SourceDigest)
	}

	height := 1
	seen := make(map[string]bool, len(res.Program.Imports))
	for _, imp := range res.Program.Imports {
		if seen[imp.Module] {
			return nil, fmt.Errorf("application %q duplicate import %q", pin.Module, imp.Module)
		}
		seen[imp.Module] = true
		subPin := Pin{Module: imp.Module, Digest: normalizeAppDigest(imp.InterfaceDigest)}
		subSrc := normalizeAppDigest(imp.SourceDigest)
		if _, err := al.loadRecursive(pin.Module, subPin, subSrc); err != nil {
			return nil, fmt.Errorf("application %q dependency %q: %w", pin.Module, imp.Module, err)
		}
		height = max(height, 1+al.loaded[imp.Module].height)
	}
	al.loaded[pin.Module] = loadedApp{iface: iface, prog: res.Program, height: height}
	return res.Program, nil
}

func normalizeAppImports(in []ir.ImportPin) []ir.ImportPin {
	if len(in) == 0 {
		return nil
	}
	out := make([]ir.ImportPin, len(in))
	for i, imp := range in {
		imp.Span = ir.Span{}
		out[i] = imp
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Module != out[j].Module {
			return out[i].Module < out[j].Module
		}
		if out[i].InterfaceDigest != out[j].InterfaceDigest {
			return out[i].InterfaceDigest < out[j].InterfaceDigest
		}
		return out[i].SourceDigest < out[j].SourceDigest
	})
	return out
}

func appImportsEqual(a, b []ir.ImportPin) bool {
	return reflect.DeepEqual(normalizeAppImports(a), normalizeAppImports(b))
}
