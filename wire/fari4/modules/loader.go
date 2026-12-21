package modules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"regexp"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

// Options.Module is the logical Go import path. Root holds <module>.json
// and, for full builds, <module>.fari for each dependency.
type Options struct {
	Module         string
	Package        string
	Root           fs.FS
	InterfacesOnly bool // editor check, never returns a Go artifact
}

type Result struct {
	Interface Interface
	Explain   spec.ExplainReport
	Go        []byte
}

type loader struct {
	Options
	profile spec.Profile
	active  map[string]bool
	loaded  map[string]dependency
}

type dependency struct {
	Interface
	height int // longest path from this module to a leaf, inclusive
}

const (
	maxModules        = 64
	maxDepth          = 16
	maxInterfaceBytes = 4 << 20
)

var (
	modulePath = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*\.[a-z0-9-]+(/[A-Za-z0-9][A-Za-z0-9_-]*)+$`)
	hexDigest  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	valueName  = regexp.MustCompile(`^([a-z]|_[a-zA-Z0-9_])[a-zA-Z0-9_]*$`)
	typeName   = regexp.MustCompile(`^[A-Z][a-zA-Z0-9_]*$`)
)

func validPath(path string) bool {
	return len(path) <= 256 && modulePath.MatchString(path) && !strings.Contains(path, "..") && !strings.Contains(path, "/vendor/")
}

// Compile uses one resolution and target-admission pipeline for check,
// explain, interface publication and Go library emission.
func Compile(src []byte, name string, opts Options) (*Result, error) {
	p := spec.DefaultProfile()
	p.Target = spec.TargetGoLibrary
	l := loader{Options: opts, profile: p, active: map[string]bool{opts.Module: true}, loaded: map[string]dependency{}}
	pkg := opts.Package
	if pkg == "" {
		pkg = "policy"
	}
	return l.compile(src, name, opts.Module, pkg)
}

func (l *loader) compile(src []byte, name, id, pkg string) (*Result, error) {
	file, ds := syntax.Parse(src, name, l.profile)
	if ds.HasErrors() {
		return nil, ds.Err()
	}
	if !validPath(id) {
		return nil, spec.NewDiag(spec.ErrTarget, file.Header, "invalid -module %q, expected a Go import path such as example.org/team/policy", id)
	}
	file.Module = id
	if len(file.Stmts) != 0 {
		return nil, spec.NewDiag(spec.ErrTarget, file.Stmts[0].StmtSpan(), "module libraries forbid top-level statements")
	}
	var local []spec.Decl
	var imports []spec.Decl
	var signatures []spec.RefrainIR
	var pins []Pin
	var link codegen.GoLink
	seen, functions := map[string]bool{}, map[string]bool{}
	for _, d := range file.Decls {
		switch x := d.(type) {
		case *spec.ImportDecl:
			if x.Alias != "" {
				return nil, spec.NewDiag(spec.ErrTarget, x.Span, "module imports are unqualified, aliases are unsupported")
			}
			if seen[x.Path] {
				return nil, spec.NewDiag(spec.ErrType, x.Span, "duplicate import %q", x.Path)
			}
			seen[x.Path] = true
			pin := Pin{Module: x.Path, Digest: x.Hash}
			dep, err := l.load(id, pin, x.Span)
			if err != nil {
				return nil, spec.NewDiag(spec.ErrTarget, x.Span, "cannot import %q: %v", x.Path, err)
			}
			pins = append(pins, pin)
			imp := codegen.GoImport{Path: x.Path, InterfaceDigest: x.Hash}
			for _, a := range dep.Types {
				imports = append(imports, &spec.TypeDecl{Name: a.Name, Body: a.Type.expr(x.Span), Span: x.Span})
			}
			for _, pr := range dep.Protocols {
				imports = append(imports, pr.declaration(x.Span))
			}
			for _, fn := range dep.Functions {
				if functions[fn.Name] {
					return nil, spec.NewDiag(spec.ErrType, x.Span, "ambiguous imported function %q", fn.Name)
				}
				functions[fn.Name] = true
				rf, err := fn.signature(x.Span)
				if err != nil {
					return nil, err
				}
				signatures = append(signatures, rf)
				imp.Functions = append(imp.Functions, fn.Name)
			}
			link.Imports = append(link.Imports, imp)
			continue
		case *spec.TypeDecl:
			if reservedValueType(x.Name) {
				return nil, spec.NewDiag(spec.ErrTarget, x.Span, "module alias cannot shadow ABI type %q", x.Name)
			}
		case *spec.RefrainDecl, *spec.ProtocolDecl:
		case *spec.ChoiceDecl:
			if x.Export {
				return nil, spec.NewDiag(spec.ErrTarget, x.Span, "module ABI does not support exported choices")
			}
		case *spec.RecordDecl:
			if x.Export {
				return nil, spec.NewDiag(spec.ErrTarget, x.Span, "module ABI does not support exported records")
			}
		default:
			return nil, spec.NewDiag(spec.ErrTarget, d.DeclSpan(), "unsupported declaration in a module library")
		}
		local = append(local, d)
	}
	if len(signatures)+len(imports)+len(local) > l.profile.MaxDecls {
		return nil, spec.NewDiag(spec.ErrLimit, file.Header, "resolved declarations exceed profile cap %d", l.profile.MaxDecls)
	}
	file.Decls = append(imports, local...)
	mod, err := fari4.CheckResolved(file, l.profile, signatures)
	if err != nil {
		return nil, err
	}
	sort.Slice(pins, func(i, j int) bool { return pins[i].Module < pins[j].Module })
	iface, err := publish(mod, pins)
	if err != nil {
		return nil, err
	}
	if _, d := codegen.CheckTargetAdmission(mod, l.profile.Target); d != nil {
		return nil, d
	}
	link.InterfaceDigest = iface.InterfaceDigest
	source, d := codegen.EmitGoLibrary(mod, codegen.LibraryOptions{Package: pkg, Link: &link})
	if d != nil {
		return nil, d
	}
	if l.InterfacesOnly {
		source = nil
	}
	rep := fari4.ExplainModule(mod)
	rep.InterfaceDigest = iface.InterfaceDigest
	rep.Imports = make(map[string]string, len(pins))
	for _, pin := range pins {
		rep.Imports[pin.Module] = pin.Digest
	}
	return &Result{Interface: iface, Explain: rep, Go: source}, nil
}

func validateEdge(importer string, pin Pin) error {
	id := pin.Module
	if !validPath(id) {
		return fmt.Errorf("invalid module path %q", id)
	}
	// Go restricts access to the subtree above the last internal segment.
	// This is an edge property, so check even when the provider is cached.
	if i := strings.LastIndex(id+"/", "/internal/"); i >= 0 && !strings.HasPrefix(importer+"/", id[:i+1]) {
		return fmt.Errorf("%q cannot import Go internal package %q", importer, id)
	}
	if !hexDigest.MatchString(pin.Digest) {
		return fmt.Errorf("expected a pinned lowercase SHA-256 interface digest")
	}
	return nil
}

func (l *loader) readDescriptor(id string, iface any) error {
	data, err := l.read(id+".json", maxInterfaceBytes)
	if err != nil {
		return err
	}
	decode := json.NewDecoder(bytes.NewReader(data))
	decode.DisallowUnknownFields()
	if err := decode.Decode(iface); err != nil {
		return fmt.Errorf("invalid interface: %w", err)
	}
	if decode.Decode(new(any)) != io.EOF {
		return fmt.Errorf("trailing data after interface")
	}
	return nil
}

// load verifies the pinned descriptor even when a source file is present.
// Verification of a provider body is a separate compilation, so private
// names, local binders and source paths never become caller declarations.
func (l *loader) load(importer string, pin Pin, span spec.Span) (Contract, error) {
	if err := validateEdge(importer, pin); err != nil {
		return Contract{}, err
	}
	id := pin.Module
	if l.active[id] {
		return Contract{}, fmt.Errorf("cyclic import of %q", id)
	}
	if cached, ok := l.loaded[id]; ok {
		if pin.Digest != cached.InterfaceDigest {
			return Contract{}, fmt.Errorf("conflicting pins for %q", id)
		}
		// A shared subtree may have been checked via a shorter route.
		if len(l.active)+cached.height > maxDepth {
			return Contract{}, fmt.Errorf("module graph exceeds %d levels", maxDepth)
		}
		return cached.Contract, nil
	}
	if len(l.active) >= maxDepth || len(l.active)+len(l.loaded) >= maxModules {
		return Contract{}, fmt.Errorf("module graph exceeds %d levels or %d modules", maxDepth, maxModules)
	}
	l.active[id] = true
	defer delete(l.active, id)
	var iface Interface
	if err := l.readDescriptor(id, &iface); err != nil {
		return Contract{}, err
	}
	c := iface.Contract
	if c.Module != id || c.ABI != ABI || c.Ownership != "reusable" || c.Target != l.profile.Target || c.Profile != l.profile.Name || c.ProfileDigest != digest(l.profile) {
		return Contract{}, fmt.Errorf("incompatible module identity, ABI, ownership or target profile for %q", id)
	}
	if !hexDigest.MatchString(iface.SourceDigest) || digest(c) != iface.InterfaceDigest || pin.Digest != iface.InterfaceDigest {
		return Contract{}, fmt.Errorf("interface digest mismatch for %q, expected %s", id, pin.Digest)
	}
	if err := c.validate(l.profile, span); err != nil {
		return Contract{}, err
	}
	if l.InterfacesOnly {
		for _, sub := range c.Imports {
			if _, err := l.load(id, sub, span); err != nil {
				return Contract{}, err
			}
		}
	} else {
		src, err := l.read(id+".fari", int64(l.profile.Wire.SourceBytes))
		if err != nil {
			return Contract{}, err
		}
		verified, err := l.compile(src, id+".fari", id, "policy")
		if err != nil {
			return Contract{}, err
		}
		if verified.Interface.InterfaceDigest != pin.Digest {
			return Contract{}, fmt.Errorf("provider %q has changed interface, expected %s, got %s", id, pin.Digest, verified.Interface.InterfaceDigest)
		}
	}
	height := 1
	for _, sub := range c.Imports {
		height = max(height, 1+l.loaded[sub.Module].height)
	}
	l.loaded[id] = dependency{Interface: iface, height: height}
	return c, nil
}

func (l *loader) read(path string, max int64) ([]byte, error) {
	if l.Root == nil {
		return nil, fmt.Errorf("missing -modules directory")
	}
	f, err := l.Root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, max)
	}
	return data, nil
}

func (c Contract) validate(p spec.Profile, span spec.Span) error {
	if len(c.Types)+len(c.Protocols)+len(c.Functions)+len(c.Imports) > p.MaxDecls {
		return fmt.Errorf("interface exceeds declaration limit")
	}
	for i, pin := range c.Imports {
		if i > 0 && c.Imports[i-1].Module >= pin.Module {
			return fmt.Errorf("duplicate or out-of-order dependency %q", pin.Module)
		}
	}
	for i, a := range c.Types {
		if len(a.Name) > spec.DefaultMaxIdentLen || !typeName.MatchString(a.Name) || reservedValueType(a.Name) || i > 0 && c.Types[i-1].Name >= a.Name {
			return fmt.Errorf("invalid imported type %q", a.Name)
		}
		if _, err := a.Type.resolve(span); err != nil {
			return err
		}
	}
	deps := fari4.DefaultDeps()
	for i, pr := range c.Protocols {
		if len(pr.Name) > spec.DefaultMaxIdentLen || !typeName.MatchString(pr.Name) || i > 0 && c.Protocols[i-1].Name >= pr.Name {
			return fmt.Errorf("invalid imported protocol %q", pr.Name)
		}
		for _, tr := range pr.Transitions {
			// Lowering to a source declaration re-derives the codec. Verify
			// its pinned identity first, even in a body-free editor check.
			var expected string
			if tr.Payload != nil {
				typ, err := tr.Payload.resolve(span)
				if err != nil {
					return err
				}
				desc, d := deps.Codecs.DerivePacked1(typ, "nibbles", span)
				if d != nil {
					return d
				}
				expected = desc.Digest
			}
			if tr.CodecID != expected {
				return fmt.Errorf("incompatible payload codec in %s at %s", pr.Name, tr.From)
			}
		}
	}
	for i, fn := range c.Functions {
		if len(fn.Name) > spec.DefaultMaxIdentLen || !valueName.MatchString(fn.Name) || i > 0 && c.Functions[i-1].Name >= fn.Name {
			return fmt.Errorf("invalid imported function %q", fn.Name)
		}
		if !fn.Effects.IsPure() {
			return spec.NewDiag(spec.ErrEffect, span, "unsupported imported effects for %s", fn.Name)
		}
		if _, err := fn.signature(span); err != nil {
			return err
		}
		cs := fn.Cost
		if work := cs.Cumulative["steps"]; work == nil || work.Sign() <= 0 {
			return fmt.Errorf("missing or nonpositive work bound for %s", fn.Name)
		}
		for i, dims := range []map[string]*big.Int{cs.Cumulative, cs.Peak, cs.DeltaLow, cs.DeltaHigh} {
			if dims == nil {
				return fmt.Errorf("missing resource summary for %s", fn.Name)
			}
			for k, n := range dims {
				if k == "" || n == nil || i < 2 && n.Sign() < 0 {
					return fmt.Errorf("invalid resource summary for %s", fn.Name)
				}
			}
		}
		if d := deps.Cost.CheckAdmission(cs, p, span); d != nil {
			return d
		}
	}
	return nil
}

func (fn Function) signature(span spec.Span) (spec.RefrainIR, error) {
	rf := spec.RefrainIR{Name: fn.Name, IsDecision: fn.Decision, Export: true, Effects: fn.Effects, Cost: fn.Cost, Span: span,
		Control: spec.ControlSummary{CaptureLabel: spec.PublicLabel(), RequiredSink: spec.NoReadersLabel()}}
	for i, a := range fn.Args {
		typ, err := a.resolve(span)
		if err != nil {
			return rf, err
		}
		rf.Args = append(rf.Args, spec.ParamIR{Name: fmt.Sprintf("arg%d", i), Type: typ, Span: span})
	}
	var err error
	rf.Ret, err = fn.Return.resolve(span)
	return rf, err
}

func (pr Protocol) declaration(span spec.Span) *spec.ProtocolDecl {
	d := &spec.ProtocolDecl{Name: pr.Name, Roles: pr.Roles, Terminals: pr.Terminals, Span: span}
	for _, tr := range pr.Transitions {
		t := spec.ProtocolTransitionAST{From: tr.From, Deadline: tr.Deadline, Sender: tr.Sender, Receiver: tr.Receiver, Act: tr.Act, To: tr.To, RefName: tr.RefLabel, Span: span}
		if tr.Payload != nil {
			t.Payload = tr.Payload.expr(span)
		}
		d.Transitions = append(d.Transitions, t)
	}
	return d
}
