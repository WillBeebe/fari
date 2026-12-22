package modules

import (
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// ApplicationABI identifies exported Fari 5 Application Profile modules.
// It is strictly disjoint from fari.conversation/1 and pure fari.go_library/1 modules.
const ApplicationABI = ir.ABI

// ApplicationInterface describes a verified, content-addressed fari.application/1
// provider without leaking implementation bodies or filesystem paths.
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

// DescribeApplication verifies p and builds its canonical fari.application/1 descriptor.
func DescribeApplication(id string, p *ir.Program) (ApplicationInterface, error) {
	if !validPath(id) || p == nil {
		return ApplicationInterface{}, fmt.Errorf("invalid application module %q", id)
	}
	if p.ABI != "" && p.ABI != ApplicationABI {
		return ApplicationInterface{}, fmt.Errorf("incompatible application ABI %q for %q", p.ABI, id)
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
	normExp.ABI = ApplicationABI
	normExp.Imports = normalizeAppImports(exp.Imports)
	imports := normalizeAppImports(p.Imports)

	return ApplicationInterface{
		ABI:             ApplicationABI,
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

// VerifyApplicationInterface validates a pinned fari.application/1 descriptor
// (and its transitive descriptor pins if present in root) without reading or
// compiling provider implementation sources.
func VerifyApplicationInterface(root fs.FS, importer string, pin Pin) (ApplicationInterface, error) {
	if root == nil {
		return ApplicationInterface{}, fmt.Errorf("application module root is nil")
	}
	if !validPath(importer) {
		return ApplicationInterface{}, fmt.Errorf("invalid importer %q", importer)
	}
	l := loader{
		Options: Options{Root: root, InterfacesOnly: true},
		active:  map[string]bool{},
		loaded:  map[string]dependency{},
	}
	return l.verifyApplicationDescriptorRecursive(importer, pin)
}

func (l *loader) verifyApplicationDescriptorRecursive(importer string, pin Pin) (ApplicationInterface, error) {
	if err := validateEdge(importer, pin); err != nil {
		return ApplicationInterface{}, err
	}
	if l.active[pin.Module] {
		return ApplicationInterface{}, fmt.Errorf("cyclic application import of %q", pin.Module)
	}
	if len(l.active) >= maxDepth {
		return ApplicationInterface{}, fmt.Errorf("application module graph exceeds %d levels", maxDepth)
	}
	l.active[pin.Module] = true
	defer delete(l.active, pin.Module)

	iface, err := l.readAndCheckAppDescriptor(pin)
	if err != nil {
		return ApplicationInterface{}, err
	}
	for _, imp := range iface.Imports {
		subPin := Pin{Module: imp.Module, Digest: imp.InterfaceDigest}
		if err := validateEdge(pin.Module, subPin); err != nil {
			return ApplicationInterface{}, fmt.Errorf("application %q invalid import %q: %w", pin.Module, imp.Module, err)
		}
		if _, statErr := fs.Stat(l.Root, imp.Module+".json"); statErr == nil {
			if _, err := l.verifyApplicationDescriptorRecursive(pin.Module, subPin); err != nil {
				return ApplicationInterface{}, fmt.Errorf("application %q dependency %q: %w", pin.Module, imp.Module, err)
			}
		}
	}
	return iface, nil
}

func (l *loader) readAndCheckAppDescriptor(pin Pin) (ApplicationInterface, error) {
	var iface ApplicationInterface
	if err := l.readDescriptor(pin.Module, &iface); err != nil {
		return ApplicationInterface{}, err
	}
	if iface.ABI != ApplicationABI {
		return ApplicationInterface{}, fmt.Errorf("incompatible application ABI %q for %q (want %q)", iface.ABI, pin.Module, ApplicationABI)
	}
	if iface.Pin != pin || !hexDigest.MatchString(iface.SourceDigest) || !hexDigest.MatchString(iface.PlanDigest) {
		return ApplicationInterface{}, fmt.Errorf("application interface mismatch for %q", pin.Module)
	}
	if iface.ProfileDigest != digest(iface.Profile) {
		return ApplicationInterface{}, fmt.Errorf("application profile digest mismatch for %q", pin.Module)
	}
	if iface.Explain.ABI != ApplicationABI || iface.Explain.InterfaceDigest != pin.Digest ||
		iface.Explain.PlanDigest != iface.PlanDigest || iface.Explain.SourceDigest != iface.SourceDigest {
		return ApplicationInterface{}, fmt.Errorf("inconsistent application explain metadata for %q", pin.Module)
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
	l := loader{
		Options: Options{Root: root},
		active:  map[string]bool{},
		loaded:  map[string]dependency{},
	}
	return l.loadApplicationRecursive(importer, pin)
}

func (l *loader) loadApplicationRecursive(importer string, pin Pin) (*ir.Program, error) {
	if err := validateEdge(importer, pin); err != nil {
		return nil, err
	}
	if l.active[pin.Module] {
		return nil, fmt.Errorf("cyclic application import of %q", pin.Module)
	}
	if len(l.active) >= maxDepth {
		return nil, fmt.Errorf("application module graph exceeds %d levels", maxDepth)
	}
	l.active[pin.Module] = true
	defer delete(l.active, pin.Module)

	iface, err := l.readAndCheckAppDescriptor(pin)
	if err != nil {
		return nil, err
	}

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
		!reflect.DeepEqual(checked.Profile, iface.Profile) ||
		!appImportsEqual(checked.Imports, iface.Imports) ||
		!maps.Equal(checked.Explain.TypeBounds, iface.Explain.TypeBounds) ||
		!maps.Equal(checked.Explain.InferredEffects, iface.Explain.InferredEffects) ||
		!slices.Equal(checked.Explain.DeclaredEffects, iface.Explain.DeclaredEffects) {
		return nil, fmt.Errorf("provider %q has changed application interface", pin.Module)
	}

	for _, imp := range res.Program.Imports {
		subPin := Pin{Module: imp.Module, Digest: imp.InterfaceDigest}
		if err := validateEdge(pin.Module, subPin); err != nil {
			return nil, fmt.Errorf("application %q invalid import %q: %w", pin.Module, imp.Module, err)
		}
		if _, statErr := fs.Stat(l.Root, imp.Module+".json"); statErr == nil {
			if _, err := l.loadApplicationRecursive(pin.Module, subPin); err != nil {
				return nil, fmt.Errorf("application %q dependency %q: %w", pin.Module, imp.Module, err)
			}
		}
	}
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
