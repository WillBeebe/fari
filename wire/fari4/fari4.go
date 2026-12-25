// Package fari4 is the top-level facade for the opt-in Fari 4 type system and
// compiler pipeline (docs/fari4/09-compiler.md). It wires all nine Fari 4
// specialist packages (syntax, core, bounds, uses, sessions, spelling, cost,
// interp, and codegen) behind one checked API while leaving Fari 1–3 untouched.
package fari4

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/motion"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/stylesheet"
	"github.com/WillBeebe/fari/wire/fari4/surface"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/uses"
	"github.com/WillBeebe/fari/wire/fari4/web"
)

// DefaultDeps constructs the real specialist implementations for all five
// cross-package checker dependencies (bounds, uses, sessions, spelling, cost).
func DefaultDeps() spec.CheckerDeps {
	return spec.CheckerDeps{
		Bounds:   bounds.NewProver(),
		Uses:     uses.NewChecker(),
		Sessions: sessions.NewChecker(),
		Codecs:   spelling.NewRegistry(),
		Cost:     cost.NewAnalyzer(),
	}
}

// Check parses, type-checks, elaborates, and independently rechecks a Fari 4
// source buffer under the default reference-v1 profile.
func Check(src []byte) error {
	if target := motion.Detect(src); target != "" {
		_, err := motion.Compile(src, target)
		return err
	}
	if stylesheet.IsStylesheet(src) {
		_, err := stylesheet.Compile(src)
		return err
	}
	if web.IsWeb(src) {
		_, err := web.Compile(src, web.Options{})
		return err
	}
	if surface.IsSurface(src) {
		_, err := surface.Compile(src)
		return err
	}
	_, err := CheckWithProfile(src, "", spec.DefaultProfile())
	return err
}

// CompileCSS checks a Fari 4 stylesheet and returns deterministic CSS.
func CompileCSS(src []byte) ([]byte, error) {
	p, err := stylesheet.Compile(src)
	if err != nil {
		return nil, err
	}
	return p.CSS, nil
}

// CompileSwift checks src and lowers it to deterministic, zero-dependency
// Swift 6 source:
//   - stylesheets (`export stylesheet`) -> SwiftUI/CoreGraphics design token enums,
//   - surfaces (`export surface`) -> checked Swift 6 UI models, bindings, state
//     machines, and AppKit/SwiftUI views,
//   - pure Fari 4 modules -> Foundation-only Swift 6 types, decisions, and refrains.
func CompileSwift(src []byte, opt codegen.SwiftOptions) ([]byte, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "Swift target requires a fari 4 source file")
	}
	if motion.Detect(src) != "" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "use the declared motion target")
	}
	if web.IsWeb(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a web app requires the web target; use faric web, faric build, or faric run")
	}
	if stylesheet.IsStylesheet(src) {
		return stylesheet.CompileSwift(src, opt.Namespace)
	}
	if surface.IsSurface(src) {
		return codegen.EmitSwiftSurface(src, opt.Namespace)
	}
	p := normalizeProfile(spec.DefaultProfile(), spec.TargetSwift)
	p.Target = spec.TargetSwift

	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	if opt.SourceDigest == "" {
		opt.SourceDigest = moduleSourceDigest(mod, src)
	}
	out, diag := codegen.EmitSwiftLibrary(mod, opt)
	if diag != nil {
		return nil, diag
	}
	return out, nil
}

// CompileWeb compiles a Fari 4 web application into a stdlib-only Go HTTP server.
func CompileWeb(src, css []byte) ([]byte, error) {
	p, err := web.Compile(src, web.Options{CSS: css})
	if err != nil {
		return nil, err
	}
	return p.Go, nil
}

// WebStyleRefs returns the relative .fari stylesheet paths declared by a web app.
func WebStyleRefs(src []byte) ([]string, error) {
	return web.StyleRefs(src)
}

// CompileGame emits a standalone browser program with a headless factory.
func CompileGame(src []byte) ([]byte, error) {
	p, err := motion.Compile(src, string(spec.TargetGame))
	if err != nil {
		return nil, err
	}
	return p.JS, nil
}

// CompileGameGo compiles a headless Fari 4 game module to a stdlib-only Go package.
func CompileGameGo(src []byte, pkg string) ([]byte, error) {
	p, err := motion.CompileGameGo(src, pkg)
	if err != nil {
		return nil, err
	}
	return p.Go, nil
}

// CompileCanvas compiles a Fari motion canvas program to a static JavaScript function.
func CompileCanvas(src []byte) ([]byte, error) {
	p, err := motion.Compile(src, string(spec.TargetCanvas))
	if err != nil {
		return nil, err
	}
	return p.JS, nil
}

// CompileAnimation compiles a Fari motion animation program to a static JavaScript function.
func CompileAnimation(src []byte) ([]byte, error) {
	p, err := motion.Compile(src, string(spec.TargetAnimation))
	if err != nil {
		return nil, err
	}
	return p.JS, nil
}

// CheckWithProfile runs the full Fari 4 front-end pipeline on src under prof:
//  1. bounded lexing and recursive-descent parsing (syntax.Parse),
//  2. kind/type/bound/use/effect/session/cost checking and ANF elaboration (core.Check),
//  3. independent inference-free kernel rechecking and proof replay (core.Recheck).
func CheckWithProfile(src []byte, name string, prof spec.Profile) (*spec.ModuleIR, error) {
	return checkWithProfile(src, name, prof, nil)
}

func checkWithProfile(src []byte, name string, prof spec.Profile, admit func(*spec.File) error) (*spec.ModuleIR, error) {
	if motion.Detect(src) != "" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "use the declared motion target")
	}
	if stylesheet.IsStylesheet(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a stylesheet requires the CSS target; use faric css file.fari")
	}
	if web.IsWeb(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a web app requires the web target; use faric web, faric build, or faric run")
	}
	// A surface has its own checked plan, in addition to the pure module.
	// Do not return a partial ModuleIR to an ordinary execution target.
	if surface.IsSurface(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a surface requires the HTML target; use faric go -html -package <name> file.fari")
	}
	p := normalizeProfile(prof, spec.TargetCheck)

	file, parseDiags := syntax.Parse(src, name, p)
	if parseDiags.HasErrors() {
		return nil, parseDiags.Err()
	}
	if admit != nil {
		if err := admit(file); err != nil {
			return nil, err
		}
	}
	return CheckResolved(file, p, nil)
}

// CheckResolved elaborates and independently rechecks a parsed module using
// only the body-free signatures resolved by the pinned module loader.
func CheckResolved(file *spec.File, p spec.Profile, imports []spec.RefrainIR) (*spec.ModuleIR, error) {
	normalizeProtocolCitations(file)
	deps := DefaultDeps()
	mod, checkDiags := core.CheckWithImportedRefrains(file, deps, p, imports)
	if checkDiags.HasErrors() {
		return nil, checkDiags.Err()
	}

	registerModuleCodecs(deps.Codecs, mod)
	if recheckDiags := core.RecheckWithImports(mod, deps, p, imports); recheckDiags.HasErrors() {
		return nil, recheckDiags.Err()
	}
	return mod, nil
}

// VerifyModule independently rechecks an explicit ModuleIR using core.Recheck
// with real specialist dependencies (DefaultDeps) and mod.Profile.
func VerifyModule(mod *spec.ModuleIR) error {
	if mod == nil {
		return spec.NewDiag(spec.ErrProof, spec.Span{}, "nil ModuleIR")
	}
	prof := mod.Profile
	if isZeroProfile(prof) {
		prof = spec.DefaultProfile()
	}
	return VerifyModuleWithProfile(mod, prof)
}

// VerifyModuleWithProfile independently rechecks mod under prof using
// core.Recheck and DefaultDeps. Profile changes that invalidate proofs or
// primitive work-table entries fail verification with F4-PROOF / F4-BUDGET / F4-TARGET.
func VerifyModuleWithProfile(mod *spec.ModuleIR, prof spec.Profile) error {
	if mod == nil {
		return spec.NewDiag(spec.ErrProof, spec.Span{}, "nil ModuleIR")
	}
	p := normalizeProfile(prof, spec.TargetCheck)
	deps := DefaultDeps()
	registerModuleCodecs(deps.Codecs, mod)
	return core.Recheck(mod, deps, p).Err()
}

// CompileGoLibrary checks src under prof for TargetGoLibrary and lowers it to
// deterministic, gofmt-canonical, stdlib-only Go library source with checked
// boundary validators and 1-based choice tags.
func CompileGoLibrary(src []byte, opt codegen.LibraryOptions, prof spec.Profile) ([]byte, error) {
	p := normalizeProfile(prof, spec.TargetGoLibrary)
	p.Target = spec.TargetGoLibrary

	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	if opt.SourceDigest == "" {
		opt.SourceDigest = moduleSourceDigest(mod, src)
	}
	out, diag := codegen.EmitGoLibrary(mod, opt)
	if diag != nil {
		return nil, diag
	}
	return out, nil
}

// CompileGoCustody checks src under the closed versioned go-custody-v1 profile
// (TargetGoCustody), runs independent kernel Recheck(), and emits a deterministic,
// narrow package-private Go custody host driver with ABI fari.custody/1.
func CompileGoCustody(src []byte, opt codegen.CustodyOptions, prof spec.Profile) ([]byte, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody target requires a fari 4 source file")
	}
	if motion.Detect(src) != "" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody target forbids motion programs")
	}
	if stylesheet.IsStylesheet(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody target forbids stylesheets")
	}
	if web.IsWeb(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody target forbids web applications")
	}
	if surface.IsSurface(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody target forbids HTML surfaces")
	}
	p := prof
	if isZeroProfile(p) {
		p = spec.GoCustodyProfile()
	}
	if p.Target != spec.TargetGoCustody || p.Name != spec.CustodyProfileName {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody requires closed profile %q and target %q", spec.CustodyProfileName, spec.TargetGoCustody)
	}
	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	if opt.SourceDigest == "" {
		opt.SourceDigest = moduleSourceDigest(mod, src)
	}
	out, diag := codegen.EmitGoCustody(mod, opt)
	if diag != nil {
		return nil, diag
	}
	return out, nil
}

// CompileGoHTML checks a complete Fari 4 surface under dashboard-v1 and
// emits a self-contained HTML renderer, typed bindings, and a static plan.
func CompileGoHTML(src []byte, pkg string) ([]byte, error) {
	if stylesheet.IsStylesheet(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a stylesheet requires the CSS target; use faric css file.fari")
	}
	if web.IsWeb(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a web app requires the web target; use faric web, faric build, or faric run")
	}
	return codegen.EmitGoHTML(src, pkg)
}

// CompileGoExec checks src under prof for TargetGoExec and lowers it to a
// standalone Go main program embedding the exact source bytes and SHA-256 digest.
func CompileGoExec(src []byte, prof spec.Profile) ([]byte, error) {
	return compileGoExec(src, prof, false)
}

// CompileGoExecUnformatted checks src under prof for TargetGoExec and lowers it to
// a standalone Go main program without running go/format.Source.
func CompileGoExecUnformatted(src []byte, prof spec.Profile) ([]byte, error) {
	return compileGoExec(src, prof, true)
}

func compileGoExec(src []byte, prof spec.Profile, skipFormat bool) ([]byte, error) {
	p := normalizeProfile(prof, spec.TargetGoExec)
	p.Target = spec.TargetGoExec

	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	digest := moduleSourceDigest(mod, src)
	execMod := normalizeModuleForRuntime(mod, false)
	var out []byte
	var diag *spec.Diag
	if skipFormat {
		out, diag = codegen.EmitGoExecUnformatted(execMod, src, digest)
	} else {
		out, diag = codegen.EmitGoExec(execMod, src, digest)
	}
	if diag != nil {
		return nil, diag
	}
	return out, nil
}

// CompileRust checks src first so real front-end diagnostics surface, then
// returns codegen.EmitRust's honest F4-TARGET diagnostic (Rust is unimplemented
// in the initial Fari 4 release).
func CompileRust(src []byte, prof spec.Profile) ([]byte, error) {
	p := normalizeProfile(prof, spec.TargetCheck)
	p.Target = spec.TargetCheck

	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	out, diag := codegen.EmitRust(mod)
	if diag != nil {
		return nil, diag
	}
	return out, nil
}

// Play checks src under prof for TargetPlay and evaluates it in the reference
// small-step interpreter (with ProvenanceSimulated and per-step origin audits).
// When fnName is non-empty, that refrain/decision is invoked with no arguments;
// when fnName is empty, top-level statements run if present, otherwise a single
// zero-arg decision, zero-arg "main", or sole zero-arg refrain is evaluated.
func Play(src []byte, fnName string, prof spec.Profile) (*interp.Result, error) {
	return PlayWithArgs(src, fnName, nil, prof)
}

// PlayWithArgs checks src under prof for TargetPlay and evaluates fnName with
// explicit arguments in the reference small-step interpreter.
func PlayWithArgs(src []byte, fnName string, args []interp.Value, prof spec.Profile) (*interp.Result, error) {
	p := normalizeProfile(prof, spec.TargetPlay)
	p.Target = spec.TargetPlay

	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	runMod := normalizeModuleForRuntime(mod, true)

	cfg := interp.DefaultConfig()
	if p.MaxExpandedSteps > 0 {
		cfg.MaxSteps = p.MaxExpandedSteps
	}
	cfg.Phrases = runMod.Phrases

	if fnName != "" {
		return interp.Eval(runMod, fnName, args, cfg)
	}
	if len(args) > 0 {
		if target, ok := selectDefaultRefrain(runMod, len(args)); ok {
			return interp.Eval(runMod, target, args, cfg)
		}
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "PlayWithArgs requires a refrain name when passing %d argument(s)", len(args))
	}
	if len(runMod.TopLevel) > 0 {
		return interp.EvalModule(runMod, cfg)
	}
	if target, ok := selectDefaultRefrain(runMod, 0); ok {
		return interp.Eval(runMod, target, nil, cfg)
	}
	return interp.EvalModule(runMod, cfg)
}

func selectDefaultRefrain(mod *spec.ModuleIR, arity int) (string, bool) {
	if mod == nil {
		return "", false
	}
	var decisions []string
	for _, r := range mod.Refrains {
		if r.IsDecision && len(r.Args) == arity {
			decisions = append(decisions, r.Name)
		}
	}
	if len(decisions) == 1 {
		return decisions[0], true
	}
	for _, r := range mod.Refrains {
		if r.Name == "main" && len(r.Args) == arity {
			return r.Name, true
		}
	}
	if len(mod.Refrains) == 1 && len(mod.Refrains[0].Args) == arity {
		return mod.Refrains[0].Name, true
	}
	return "", false
}

func registerModuleCodecs(reg spec.CodecRegistry, mod *spec.ModuleIR) {
	if r, ok := reg.(*spelling.Registry); ok && r != nil {
		r.RegisterModule(mod)
	}
}

func moduleSourceDigest(mod *spec.ModuleIR, src []byte) string {
	if mod != nil {
		if mod.Interface.SourceDigest != "" {
			return mod.Interface.SourceDigest
		}
		if mod.Source != nil && mod.Source.SHA256 != "" {
			return mod.Source.SHA256
		}
	}
	if len(src) > 0 {
		return spelling.ComputeSourceDigest(src)
	}
	return ""
}

func isZeroProfile(prof spec.Profile) bool {
	return prof.Name == "" &&
		prof.Primitives == nil &&
		prof.MaxTypeNesting == 0 &&
		prof.MaxStaticBinders == 0 &&
		prof.MaxOpenRowTails == 0 &&
		prof.MaxTypeNodes == 0 &&
		prof.MaxClosedInstances == 0 &&
		prof.MaxCoeffBits == 0 &&
		prof.MaxConstraintsPerBody == 0 &&
		prof.MaxProofStepsAndSplits == 0 &&
		prof.MaxFiniteEnum == 0 &&
		prof.MaxExpandedSteps == 0 &&
		prof.MaxTokensPerFile == 0 &&
		prof.MaxParseNesting == 0 &&
		prof.MaxDecls == 0 &&
		prof.MaxMountedOccurrences == 0 &&
		prof.Wire.FrameSymbols == 0
}

func normalizeProfile(prof spec.Profile, defaultTarget spec.TargetKind) spec.Profile {
	if isZeroProfile(prof) {
		target := prof.Target
		if target == "" {
			target = defaultTarget
		}
		if target == spec.TargetGoCustody {
			return spec.GoCustodyProfile()
		}
		p := spec.DefaultProfile()
		if target != "" {
			p.Target = target
		}
		return p
	}
	if prof.Target == "" && defaultTarget != "" {
		prof.Target = defaultTarget
	}
	return prof
}

// runtimeNormalizer bridges cross-package IR conventions between core, interp,
// and codegen.EmitGoExec on a freshly cloned copy without mutating the checked
// ModuleIR returned by CheckWithProfile:
//   - Canonicalizes non-64-hex IRFrameSend.FrameID and aligns IRFrameSend.Ref
//     citations (target name or core FrameID) to matching 64-hex IDs for
//     wire/grammar.Checker.
//   - Propagates assembled glyph payload counts onto IRFrameSend for EmitGoExec
//     and binds frame target names + desugars IRPrim("expect") for interp.
type runtimeNormalizer struct {
	forInterp    bool
	seq          int
	targetToHex  map[string]string
	idToHex      map[string]string
	targetGlyphs map[string][]uint16
	openParts    map[string][]uint16
}

func normalizeModuleForRuntime(mod *spec.ModuleIR, forInterp bool) *spec.ModuleIR {
	if mod == nil {
		return nil
	}
	out := *mod
	n := &runtimeNormalizer{
		forInterp:    forInterp,
		targetToHex:  make(map[string]string),
		idToHex:      make(map[string]string),
		targetGlyphs: make(map[string][]uint16),
		openParts:    make(map[string][]uint16),
	}
	for _, inp := range mod.Inputs {
		if g, ok := n.extractStaticGlyphs(inp.Default); ok {
			n.targetGlyphs[inp.Name] = g
		}
	}
	if len(mod.Refrains) > 0 {
		out.Refrains = make([]spec.RefrainIR, len(mod.Refrains))
		for i, r := range mod.Refrains {
			r.Body = n.normExpr(r.Body)
			out.Refrains[i] = r
		}
	}
	if len(mod.TopLevel) > 0 {
		out.TopLevel = n.normStepSlice(mod.TopLevel)
	}
	return &out
}

func (n *runtimeNormalizer) normStepSlice(steps []spec.ExprIR) []spec.ExprIR {
	if len(steps) == 0 {
		return nil
	}
	if !n.forInterp {
		out := make([]spec.ExprIR, len(steps))
		for i, st := range steps {
			out[i] = n.normExpr(st)
		}
		return out
	}
	return []spec.ExprIR{n.normSeqForInterp(steps)}
}

func (n *runtimeNormalizer) normSeqForInterp(steps []spec.ExprIR) spec.ExprIR {
	if len(steps) == 0 {
		return &spec.IRConst{Kind: spec.ConstUnit, Type: &spec.TPrim{Kind: spec.PrimUnit}}
	}
	head := steps[0]
	tail := steps[1:]

	if fs, ok := head.(*spec.IRFrameSend); ok {
		normFS, assembled, hasAssembled := n.normFrameSend(fs)
		if len(tail) == 0 {
			return normFS
		}
		rest := n.normSeqForInterp(tail)
		if normFS.Target == "" {
			return &spec.IRSeq{
				Steps: []spec.ExprIR{normFS, rest},
				Type:  rest.IRType(),
				Span:  normFS.Span.Merge(rest.IRSpan()),
			}
		}
		if hasAssembled {
			gTy := &spec.TSeq{
				Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64},
				Low:  spec.NatConst(uint64(len(assembled))),
				High: spec.NatConst(uint64(len(assembled))),
			}
			letNode := &spec.IRLet{
				Name:   normFS.Target,
				BindTy: gTy,
				Value: &spec.IRConst{
					Kind:   spec.ConstGlyphWord,
					Glyphs: assembled,
					Type:   gTy,
					Span:   normFS.Span,
				},
				Body: rest,
				Type: rest.IRType(),
				Span: normFS.Span.Merge(rest.IRSpan()),
			}
			return &spec.IRSeq{
				Steps: []spec.ExprIR{normFS, letNode},
				Type:  rest.IRType(),
				Span:  normFS.Span.Merge(rest.IRSpan()),
			}
		}
		if normFS.Payload != nil {
			n.seq++
			tmpName := fmt.Sprintf("__f4_payload_%d", n.seq)
			origPayload := normFS.Payload
			normFS.Payload = &spec.IRVar{Name: tmpName, Type: origPayload.IRType(), Span: origPayload.IRSpan()}
			innerLet := &spec.IRLet{
				Name:   normFS.Target,
				BindTy: origPayload.IRType(),
				Value:  &spec.IRVar{Name: tmpName, Type: origPayload.IRType(), Span: normFS.Span},
				Body:   rest,
				Type:   rest.IRType(),
				Span:   normFS.Span.Merge(rest.IRSpan()),
			}
			return &spec.IRLet{
				Name:   tmpName,
				BindTy: origPayload.IRType(),
				Value:  origPayload,
				Body: &spec.IRSeq{
					Steps: []spec.ExprIR{normFS, innerLet},
					Type:  rest.IRType(),
					Span:  normFS.Span.Merge(rest.IRSpan()),
				},
				Type: rest.IRType(),
				Span: normFS.Span.Merge(rest.IRSpan()),
			}
		}
		return &spec.IRLet{
			Name:   normFS.Target,
			BindTy: normFS.Type,
			Value:  normFS,
			Body:   rest,
			Type:   rest.IRType(),
			Span:   normFS.Span.Merge(rest.IRSpan()),
		}
	}

	normHead := n.normExpr(head)
	if len(tail) == 0 {
		return normHead
	}
	rest := n.normSeqForInterp(tail)
	if seq, ok := rest.(*spec.IRSeq); ok {
		combined := make([]spec.ExprIR, 0, 1+len(seq.Steps))
		combined = append(combined, normHead)
		combined = append(combined, seq.Steps...)
		return &spec.IRSeq{
			Steps: combined,
			Type:  rest.IRType(),
			Span:  normHead.IRSpan().Merge(rest.IRSpan()),
		}
	}
	return &spec.IRSeq{
		Steps: []spec.ExprIR{normHead, rest},
		Type:  rest.IRType(),
		Span:  normHead.IRSpan().Merge(rest.IRSpan()),
	}
}

func (n *runtimeNormalizer) normFrameSend(s *spec.IRFrameSend) (*spec.IRFrameSend, []uint16, bool) {
	cp := *s
	cp.Glyphs = append([]uint16(nil), s.Glyphs...)
	if cp.Payload != nil {
		cp.Payload = n.normExpr(cp.Payload)
	}

	n.seq++
	rawID := cp.FrameID
	if rawID == "" {
		rawID = cp.Target
	}
	if rawID == "" {
		rawID = fmt.Sprintf("seq/%d", n.seq)
	}
	hexID := canonicalFrameIDHex(rawID)
	if s.FrameID != "" {
		n.idToHex[s.FrameID] = hexID
	}
	if cp.Target != "" {
		n.targetToHex[cp.Target] = hexID
	}
	cp.FrameID = hexID

	if cp.Ref != "" {
		refKey := strings.TrimPrefix(cp.Ref, "@")
		if h, ok := n.targetToHex[refKey]; ok {
			cp.Ref = h
		} else if h, ok := n.idToHex[refKey]; ok {
			cp.Ref = h
		} else if !isHex64(refKey) {
			cp.Ref = canonicalFrameIDHex(refKey)
		}
	}

	frameGlyphs := append([]uint16(nil), cp.Glyphs...)
	if len(frameGlyphs) == 0 && cp.Payload != nil {
		if g, ok := n.extractStaticGlyphs(cp.Payload); ok {
			frameGlyphs = g
			if !n.forInterp {
				cp.Glyphs = g
			}
		}
	}

	sender := cp.Sender
	if sender == "" {
		sender = "a"
	}
	var assembled []uint16
	var hasAssembled bool
	switch cp.Kind {
	case "part":
		n.openParts[sender] = append(n.openParts[sender], frameGlyphs...)
		if cp.Target != "" && len(frameGlyphs) > 0 {
			n.targetGlyphs[cp.Target] = append([]uint16(nil), frameGlyphs...)
			assembled = n.targetGlyphs[cp.Target]
			hasAssembled = true
		}
	case "end":
		assembled = append(append([]uint16(nil), n.openParts[sender]...), frameGlyphs...)
		delete(n.openParts, sender)
		if cp.Target != "" {
			n.targetGlyphs[cp.Target] = assembled
		}
		hasAssembled = true
	case "cancel":
		delete(n.openParts, sender)
	default:
		if len(frameGlyphs) > 0 {
			assembled = append([]uint16(nil), frameGlyphs...)
			if cp.Target != "" {
				n.targetGlyphs[cp.Target] = assembled
			}
			hasAssembled = true
		}
	}

	return &cp, assembled, hasAssembled
}

func (n *runtimeNormalizer) normExpr(expr spec.ExprIR) spec.ExprIR {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *spec.IRVar:
		if strings.HasPrefix(e.Name, "$") {
			cp := *e
			cp.Name = strings.TrimPrefix(e.Name, "$")
			return &cp
		}
		return expr
	case *spec.IRFrameSend:
		cp, _, _ := n.normFrameSend(e)
		return cp
	case *spec.IRSeq:
		if n.forInterp {
			return n.normSeqForInterp(e.Steps)
		}
		cp := *e
		cp.Steps = make([]spec.ExprIR, len(e.Steps))
		for i, st := range e.Steps {
			cp.Steps[i] = n.normExpr(st)
		}
		return &cp
	case *spec.IRLet:
		cp := *e
		cp.Value = n.normExpr(e.Value)
		if g, ok := n.extractStaticGlyphs(cp.Value); ok && cp.Name != "" && cp.Name != "_" {
			n.targetGlyphs[cp.Name] = g
		}
		cp.Body = n.normExpr(e.Body)
		return &cp
	case *spec.IRTuple:
		cp := *e
		cp.Elems = n.normExprSlice(e.Elems)
		return &cp
	case *spec.IRList:
		cp := *e
		cp.Elems = n.normExprSlice(e.Elems)
		return &cp
	case *spec.IRRecord:
		cp := *e
		cp.Fields = make([]spec.IRFieldVal, len(e.Fields))
		for i, f := range e.Fields {
			cp.Fields[i] = spec.IRFieldVal{Name: f.Name, Value: n.normExpr(f.Value)}
		}
		return &cp
	case *spec.IRCtor:
		cp := *e
		cp.Args = n.normExprSlice(e.Args)
		return &cp
	case *spec.IRField:
		cp := *e
		cp.Target = n.normExpr(e.Target)
		return &cp
	case *spec.IRCase:
		cp := *e
		cp.Scrutinees = n.normExprSlice(e.Scrutinees)
		cp.Arms = make([]spec.IRCaseArm, len(e.Arms))
		for i, arm := range e.Arms {
			arm.Guard = n.normExpr(arm.Guard)
			arm.Body = n.normExpr(arm.Body)
			cp.Arms[i] = arm
		}
		return &cp
	case *spec.IRIf:
		cp := *e
		cp.Cond = n.normExpr(e.Cond)
		cp.Then = n.normExpr(e.Then)
		cp.Else = n.normExpr(e.Else)
		return &cp
	case *spec.IRApply:
		cp := *e
		cp.Callee = n.normExpr(e.Callee)
		cp.Args = n.normExprSlice(e.Args)
		return &cp
	case *spec.IRPrim:
		args := n.normExprSlice(e.Args)
		if n.forInterp && e.Op == "expect" && len(args) >= 1 {
			code := "ExpectFailed"
			for _, eff := range e.Effects.Items {
				if eff.Kind == spec.EffFail && eff.Index != "" {
					code = eff.Index
					break
				}
			}
			unitTy := &spec.TPrim{Kind: spec.PrimUnit}
			strTy := &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: spec.NatConst(64)}
			return &spec.IRIf{
				Cond: args[0],
				Then: &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy, Span: e.Span},
				Else: &spec.IRFail{
					Code:    code,
					Message: &spec.IRConst{Kind: spec.ConstString, Str: "expect failed", Type: strTy, Span: e.Span},
					Type:    unitTy,
					Span:    e.Span,
				},
				Type: unitTy,
				Span: e.Span,
			}
		}
		cp := *e
		cp.Args = args
		return &cp
	case *spec.IRClosure:
		cp := *e
		cp.Body = n.normExpr(e.Body)
		return &cp
	case *spec.IRPack:
		cp := *e
		cp.Value = n.normExpr(e.Value)
		return &cp
	case *spec.IROpen:
		cp := *e
		cp.Target = n.normExpr(e.Target)
		cp.Body = n.normExpr(e.Body)
		return &cp
	case *spec.IRHandle:
		cp := *e
		cp.Body = n.normExpr(e.Body)
		cp.Handler = n.normExpr(e.Handler)
		return &cp
	case *spec.IREncore:
		cp := *e
		cp.Body = n.normExpr(e.Body)
		cp.Handler = n.normExpr(e.Handler)
		return &cp
	case *spec.IRRepeat:
		cp := *e
		cp.Body = n.normExpr(e.Body)
		return &cp
	case *spec.IRUsing:
		cp := *e
		cp.Value = n.normExpr(e.Value)
		cp.Body = n.normExpr(e.Body)
		return &cp
	case *spec.IRScope:
		cp := *e
		cp.Issuer = n.normExpr(e.Issuer)
		cp.Body = n.normExpr(e.Body)
		return &cp
	case *spec.IRReturn:
		cp := *e
		cp.Value = n.normExpr(e.Value)
		return &cp
	case *spec.IRFail:
		cp := *e
		cp.Message = n.normExpr(e.Message)
		cp.Payload = n.normExpr(e.Payload)
		return &cp
	case *spec.IRCoerce:
		cp := *e
		cp.Value = n.normExpr(e.Value)
		return &cp
	case *spec.IRServe:
		cp := *e
		cp.Value = n.normExpr(e.Value)
		return &cp
	default:
		return expr
	}
}

func (n *runtimeNormalizer) normExprSlice(in []spec.ExprIR) []spec.ExprIR {
	if len(in) == 0 {
		return nil
	}
	out := make([]spec.ExprIR, len(in))
	for i, e := range in {
		out[i] = n.normExpr(e)
	}
	return out
}

func (n *runtimeNormalizer) extractStaticGlyphs(expr spec.ExprIR) ([]uint16, bool) {
	if expr == nil {
		return nil, false
	}
	switch e := expr.(type) {
	case *spec.IRConst:
		switch e.Kind {
		case spec.ConstGlyphWord:
			return append([]uint16(nil), e.Glyphs...), true
		case spec.ConstString:
			return spelling.BytesToNibbles([]byte(e.Str)), true
		case spec.ConstBytes:
			return spelling.BytesToNibbles(e.Bytes), true
		}
	case *spec.IRVar:
		name := strings.TrimPrefix(e.Name, "$")
		if g, ok := n.targetGlyphs[name]; ok {
			return append([]uint16(nil), g...), true
		}
	case *spec.IRCoerce:
		return n.extractStaticGlyphs(e.Value)
	}
	return nil, false
}

func canonicalFrameIDHex(s string) string {
	if isHex64(s) {
		return s
	}
	sum := sha256.Sum256([]byte("fari4/frame/1\x00" + s))
	return hex.EncodeToString(sum[:])
}

func normalizeProtocolCitations(file *spec.File) {
	if file == nil {
		return
	}
	for _, d := range file.Decls {
		pd, ok := d.(*spec.ProtocolDecl)
		if !ok || pd == nil {
			continue
		}
		for i := range pd.Transitions {
			tr := &pd.Transitions[i]
			if tr.RefName != "" {
				continue
			}
			lt, ok := tr.Payload.(*spec.LabeledTypeExpr)
			if !ok || len(lt.Label.Readers) != 1 {
				continue
			}
			ref := lt.Label.Readers[0]
			if len(ref) > 0 && ref[0] >= 'a' && ref[0] <= 'z' {
				tr.Payload = lt.Inner
				tr.RefName = ref
			}
		}
	}
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c-'0' > 9) && ((c|0x20)-'a' > 5) {
			return false
		}
	}
	return true
}
