// Package emitgo emits standalone, gofmt-formatted, stdlib-only Go 1.26 packages
// for admitted Fari 5 Application IR programs (`fari.application/1`).
package emitgo

import (
	"fmt"
	"go/format"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Options configures Go package generation.
type Options struct {
	// Package overrides the emitted Go `package <name>` declaration.
	// When empty, a sanitized identifier derived from prog.Module (or "app") is used.
	Package string

	// Target selects the Go capability target ("go_app" or "go_lib").
	// Defaults to caps.TargetGoApp.
	Target caps.TargetKind

	// SkipFormat skips go/format.Source on the generated Go output when true.
	SkipFormat bool

	// Verified optionally supplies pre-verified program digests so newEmitter avoids
	// recomputing SourceDigest, InterfaceDigest, and PlanDigest.
	Verified *ir.VerifyResult
}

// Output holds the emitted standalone Go source code and pinned digests.
type Output struct {
	Package         string
	Target          caps.TargetKind
	Code            []byte
	SourceDigest    string
	InterfaceDigest string
	PlanDigest      string
	Admission       *caps.AdmissionReport
}

// EmitError reports fail-closed IR verification, capability admission, or emission diagnostics.
type EmitError struct {
	Target      caps.TargetKind
	Diagnostics ir.DiagList
}

func (e *EmitError) Error() string {
	if e == nil || len(e.Diagnostics) == 0 {
		return "emitgo: admission or emission failed"
	}
	return e.Diagnostics.Error()
}

// ExportedIdent returns the deterministic Go exported identifier derived from a Fari IR name.
func ExportedIdent(name string) string {
	return toExportedIdent(name)
}

// Emit gates prog through caps.Admit(prog, target) and generates standalone, gofmt-formatted,
// stdlib-only Go code with zero external or Nexum dependencies.
func Emit(prog *ir.Program, opts Options) (*Output, error) {
	target := opts.Target
	if target == "" {
		target = caps.TargetGoApp
	}

	if prog == nil {
		d := ir.NewDiag(ir.ErrSyntax, ir.Span{}, "program is nil")
		return nil, &EmitError{Target: target, Diagnostics: ir.DiagList{d}}
	}

	vr := opts.Verified
	var rep *caps.AdmissionReport
	var diags ir.DiagList
	if vr != nil {
		rep, diags = caps.AdmitPreverified(prog, target, vr)
	} else {
		rep, vr, diags = caps.AdmitWithVerify(prog, target)
	}
	if !rep.Admitted || diags.HasErrors() {
		return nil, &EmitError{Target: target, Diagnostics: diags}
	}

	if target != caps.TargetGoApp && target != caps.TargetGoLib {
		d := ir.NewDiag(ir.ErrTarget, ir.Span{}, "emitgo supports Go targets (%s, %s), got %q", caps.TargetGoApp, caps.TargetGoLib, target)
		return nil, &EmitError{Target: target, Diagnostics: ir.DiagList{d}}
	}

	pkgName, pkgDiag := resolvePackageName(opts.Package, prog.Module)
	if pkgDiag != nil {
		return nil, &EmitError{Target: target, Diagnostics: ir.DiagList{pkgDiag}}
	}

	em := newEmitter(prog, target, pkgName, rep, vr)
	src, emitErr := em.generate()
	if emitErr != nil {
		return nil, emitErr
	}

	var code []byte
	if opts.SkipFormat {
		code = []byte(src)
	} else {
		formatted, err := format.Source([]byte(src))
		if err != nil {
			d := ir.NewDiag(ir.ErrTarget, ir.Span{}, "generated Go failed gofmt: %v\n%s", err, src)
			return nil, &EmitError{Target: target, Diagnostics: ir.DiagList{d}}
		}
		code = formatted
	}

	return &Output{
		Package:         pkgName,
		Target:          target,
		Code:            code,
		SourceDigest:    em.sourceDigest,
		InterfaceDigest: em.interfaceDigest,
		PlanDigest:      em.planDigest,
		Admission:       rep,
	}, nil
}

// EmitGo is an alias for Emit.
func EmitGo(prog *ir.Program, opts Options) (*Output, error) {
	return Emit(prog, opts)
}

func isGoKeyword(s string) bool {
	switch s {
	case "break", "case", "chan", "const", "continue",
		"default", "defer", "else", "fallthrough", "for",
		"func", "go", "goto", "if", "import",
		"interface", "map", "package", "range", "return",
		"select", "struct", "switch", "type", "var":
		return true
	default:
		return false
	}
}

func isReservedRuntimeTopName(s string) bool {
	switch s {
	case "FariABI", "FariEdition", "FariModule", "FariTarget",
		"FariSourceDigest", "FariInterfaceDigest", "FariPlanDigest",
		"F5TrapError", "F5Unit", "F5Fixed", "F5Timestamp", "F5Duration",
		"F5Option", "F5Result", "F5Map", "F5MapEntry", "F5Set",
		"F5Queue", "F5PQueue", "F5PQueueItem", "F5Arena", "F5Ref",
		"F5JsonKind", "F5JsonValue", "F5JsonKV", "F5JsonPresence",
		"F5Ticket", "F5ActorRef", "F5Continuation", "F5Channel",
		"F5Limits", "F5Budget", "F5VersionPins", "F5CurrentPins",
		"F5PendingTicket", "F5ContinuationFrame", "F5Checkpoint",
		"F5EffectRequest", "F5EffectResponse", "F5EffectHost",
		"F5PreDispatchRefusalError", "F5EffectHandlers",
		"F5RecordedEvent", "F5StepOutcome", "F5ReplayResult",
		"F5StateMachine", "F5ActorSystem", "F5Float64Policy",
		"F5RoundingMode", "F5MillionID", "F5Million8",
		"F5BandBin", "F5LevelCode":
		return true
	default:
		return false
	}
}

func resolvePackageName(explicit, module string) (string, *ir.Diag) {
	if explicit != "" {
		if !isValidGoIdent(explicit) || isGoKeyword(explicit) || explicit == "_" || explicit == "init" {
			return "", ir.NewDiag(ir.ErrTarget, ir.Span{}, "invalid Go package name %q", explicit)
		}
		return explicit, nil
	}
	raw := strings.ToLower(strings.TrimSpace(module))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && b.Len() > 0) || r == '_' {
			b.WriteRune(r)
		} else if r == '-' || r == '/' || r == '.' {
			b.WriteByte('_')
		}
	}
	cand := strings.Trim(b.String(), "_")
	if cand == "" || (cand[0] >= '0' && cand[0] <= '9') {
		cand = "fariapp"
	}
	if isGoKeyword(cand) || cand == "init" || cand == "main" {
		cand = "pkg_" + cand
	}
	return cand, nil
}

func isValidGoIdent(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !unicode.IsLetter(r) && r != '_' {
				return false
			}
		} else if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

func toExportedIdent(name string) string {
	if name == "" {
		return "X"
	}
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(parts) == 0 {
		return "X"
	}
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		runes := []rune(p)
		if b.Len() == 0 && !unicode.IsLetter(runes[0]) {
			b.WriteByte('X')
		}
		if unicode.IsLetter(runes[0]) {
			runes[0] = unicode.ToUpper(runes[0])
		}
		b.WriteString(string(runes))
	}
	out := b.String()
	if out == "" {
		return "X"
	}
	if !unicode.IsUpper([]rune(out)[0]) {
		out = "X" + out
	}
	return out
}

func toSafeFrag(name string) string {
	if name == "" {
		return "anon"
	}
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

type choiceVariantMeta struct {
	IRName        string
	TagNum        uint32
	GoField       string
	PayloadStruct string
	Fields        []ir.FieldDecl
	FieldGo       map[string]string
}

type closureVariantEmit struct {
	Tag          string
	GoTagConst   string
	InvokeName   string
	EnvType      string
	SigKey       string
	ParamTypes   []*ir.Type
	ReturnType   *ir.Type
	Effects      ir.EffectRow
	Once         bool
	CaptureDecls []ir.CaptureBinding
	EnvFields    []ir.FieldDecl
	CapGoNames   map[string]string
	HasEnv       bool
}

type emitter struct {
	prog            *ir.Program
	target          caps.TargetKind
	pkgName         string
	admission       *caps.AdmissionReport
	sourceDigest    string
	interfaceDigest string
	planDigest      string

	nextID int

	imports map[string]string // alias -> stdlib import path
	helpers map[string]bool   // runtime helper keys

	typesBuf    strings.Builder
	closuresBuf strings.Builder
	funcsBuf    strings.Builder
	p2p3Buf     strings.Builder

	usedTopNames  map[string]bool
	typeNames     map[string]string
	namedBodies   map[*ir.Type]string
	anonTypes     map[string]string
	emittedAnon   map[string]bool
	tupleArities  map[int]bool
	recordFields  map[string]map[string]string
	choiceMeta    map[string]map[string]choiceVariantMeta
	funcNames     map[string]string
	funcImplNames map[string]string
	actorNames    map[string]string
	supNames      map[string]string

	eqFuncs      map[string]string
	cmpFuncs     map[string]string
	validFuncs   map[string]string
	jsonEncFuncs map[string]string
	jsonDecFuncs map[string]string
	reVars       map[string]string

	closureSigs     map[string]string // sigKey -> interface/wrapper Go type name
	closureSigTypes map[string]*ir.Type
	closureVariants []closureVariantEmit
	usedClosureIDs  map[string]bool

	linearAppendFuncs map[string]int
	uniqueImplNames   map[string]string
	neededUniqueImpls map[string]bool

	funcChunks         []funcChunk
	checkedImplNames   map[string]string
	neededCheckedImpls map[string]bool // functions called with a checked parameter

	needsP2P3Runtime bool
	diags            ir.DiagList
}

func newEmitter(prog *ir.Program, target caps.TargetKind, pkgName string, rep *caps.AdmissionReport, verified *ir.VerifyResult) *emitter {
	var sourceDigest, interfaceDigest, planDigest string
	if verified != nil {
		sourceDigest = verified.SourceDigest
		interfaceDigest = verified.InterfaceDigest
		planDigest = verified.PlanDigest
	}
	if sourceDigest == "" {
		sourceDigest = ir.ComputeSourceDigest(prog)
	}
	if interfaceDigest == "" {
		interfaceDigest = ir.ComputeInterfaceDigest(prog)
	}
	if planDigest == "" {
		planDigest = ir.ComputePlanDigest(prog)
	}
	return &emitter{
		prog:            prog,
		target:          target,
		pkgName:         pkgName,
		admission:       rep,
		sourceDigest:    sourceDigest,
		interfaceDigest: interfaceDigest,
		planDigest:      planDigest,
		imports:         make(map[string]string),
		helpers:         make(map[string]bool),
		usedTopNames:    make(map[string]bool),
		typeNames:       make(map[string]string),
		namedBodies:     make(map[*ir.Type]string),
		anonTypes:       make(map[string]string),
		emittedAnon:     make(map[string]bool),
		tupleArities:    make(map[int]bool),
		recordFields:    make(map[string]map[string]string),
		choiceMeta:      make(map[string]map[string]choiceVariantMeta),
		funcNames:       make(map[string]string),
		funcImplNames:   make(map[string]string),
		actorNames:      make(map[string]string),
		supNames:        make(map[string]string),
		eqFuncs:         make(map[string]string),
		cmpFuncs:        make(map[string]string),
		validFuncs:      make(map[string]string),
		jsonEncFuncs:    make(map[string]string),
		jsonDecFuncs:    make(map[string]string),
		reVars:          make(map[string]string),
		closureSigs:     make(map[string]string),
		closureSigTypes: make(map[string]*ir.Type),
		usedClosureIDs:  make(map[string]bool),
	}
}

func (e *emitter) allocID() int {
	e.nextID++
	return e.nextID
}

func (e *emitter) useImport(alias, path string) string {
	e.imports[alias] = path
	return alias
}

func (e *emitter) useHelper(key string) {
	e.helpers[key] = true
}

func (e *emitter) implFuncName(name string) string {
	if im, ok := e.funcImplNames[name]; ok {
		return im
	}
	return e.funcNames[name]
}

func (e *emitter) allocTopName(candidate string, exported bool) string {
	base := candidate
	if !exported && (base == "init" || base == "main" || isGoKeyword(base)) {
		base = "fn_" + base
	}
	if exported && isGoKeyword(base) {
		base = "X" + base
	}
	name := base
	for i := 2; e.usedTopNames[name] || isReservedRuntimeTopName(name) || isGoKeyword(name); i++ {
		name = fmt.Sprintf("%s_%d", base, i)
	}
	e.usedTopNames[name] = true
	return name
}

func (e *emitter) generate() (string, error) {
	// Pre-assign deterministic top-level Go names for declared types, functions, actors, and supervisors.
	for _, td := range e.prog.Types {
		if td.Export {
			e.typeNames[td.Name] = e.allocTopName(toExportedIdent(td.Name), true)
		} else {
			e.typeNames[td.Name] = e.allocTopName("f5UserTy_"+toSafeFrag(td.Name), false)
		}
		if td.Body != nil && (td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice) {
			e.namedBodies[td.Body] = td.Name
		}
	}
	for _, fn := range e.prog.Functions {
		if fn.Export {
			e.funcNames[fn.Name] = e.allocTopName(toExportedIdent(fn.Name), true)
		} else {
			e.funcNames[fn.Name] = e.allocTopName("fn_"+toSafeFrag(fn.Name), false)
		}
		e.funcImplNames[fn.Name] = e.allocTopName("f5Impl_"+toSafeFrag(fn.Name), false)
	}
	for _, act := range e.prog.Actors {
		if act.Export {
			e.actorNames[act.Name] = e.allocTopName(toExportedIdent(act.Name)+"Actor", true)
		} else {
			e.actorNames[act.Name] = e.allocTopName("f5UserActor_"+toSafeFrag(act.Name), false)
		}
	}
	for _, sup := range e.prog.Supervisors {
		if sup.Export {
			e.supNames[sup.Name] = e.allocTopName(toExportedIdent(sup.Name)+"Supervisor", true)
		} else {
			e.supNames[sup.Name] = e.allocTopName("f5UserSup_"+toSafeFrag(sup.Name), false)
		}
	}

	// Register ClosureVariants declared in TypeDecls / signatures upfront so serialization works cleanly.
	e.emitDeclaredTypes()

	// Emit P2 effects / state machine and P3 actors / supervisors.
	e.emitP2AndP3()
	if e.diags.HasErrors() {
		return "", &EmitError{Target: e.target, Diagnostics: e.diags}
	}

	// Emit user functions and exported safe validators.
	for i := range e.prog.Functions {
		if err := e.emitFuncDecl(&e.prog.Functions[i]); err != nil {
			return "", err
		}
	}

	// Emit on-demand unique-accumulator variants of pure linear-append helpers.
	if len(e.neededUniqueImpls) > 0 {
		emittedUnique := make(map[string]bool)
		for {
			progressed := false
			for i := range e.prog.Functions {
				fn := &e.prog.Functions[i]
				if e.neededUniqueImpls[fn.Name] && !emittedUnique[fn.Name] {
					emittedUnique[fn.Name] = true
					progressed = true
					if err := e.emitUniqueFuncImpl(fn); err != nil {
						return "", err
					}
				}
			}
			if !progressed {
				break
			}
		}
	}

	// Emit closure dispatchers after all expressions have registered MakeClosure variants.
	e.emitClosureDispatchers()
	e.writeFuncChunks()
	if e.diags.HasErrors() {
		return "", &EmitError{Target: e.target, Diagnostics: e.diags}
	}

	// Assemble runtime types & helpers referenced by any emitted buffer.
	runtimeSrc := e.buildRuntimeSection()

	var out strings.Builder
	fmt.Fprintf(&out, "// Code generated by fari5app/emitgo. DO NOT EDIT.\n")
	fmt.Fprintf(&out, "package %s\n\n", e.pkgName)

	if len(e.imports) > 0 {
		aliases := make([]string, 0, len(e.imports))
		for alias := range e.imports {
			aliases = append(aliases, alias)
		}
		sort.Strings(aliases)
		out.WriteString("import (\n")
		for _, alias := range aliases {
			fmt.Fprintf(&out, "\t%s %q\n", alias, e.imports[alias])
		}
		out.WriteString(")\n\n")
	}

	schemaVer := "1"
	if e.prog.Metadata != nil && e.prog.Metadata["schema_version"] != "" {
		schemaVer = e.prog.Metadata["schema_version"]
	}
	out.WriteString("const (\n")
	fmt.Fprintf(&out, "\tFariABI = %q\n", e.prog.EffectiveABI())
	fmt.Fprintf(&out, "\tFariEdition = %q\n", ir.Edition)
	fmt.Fprintf(&out, "\tFariModule = %q\n", e.prog.Module)
	fmt.Fprintf(&out, "\tFariTarget = %q\n", string(e.target))
	fmt.Fprintf(&out, "\tFariSchemaVersion = %q\n", schemaVer)
	fmt.Fprintf(&out, "\tFariCompilerProfile = %q\n", e.prog.Profile.Name)
	fmt.Fprintf(&out, "\tFariSourceDigest = %q\n", e.sourceDigest)
	fmt.Fprintf(&out, "\tFariInterfaceDigest = %q\n", e.interfaceDigest)
	fmt.Fprintf(&out, "\tFariPlanDigest = %q\n", e.planDigest)
	out.WriteString(")\n\n")

	if len(e.reVars) > 0 {
		patterns := make([]string, 0, len(e.reVars))
		for pat := range e.reVars {
			patterns = append(patterns, pat)
		}
		sort.Strings(patterns)
		f5re := e.useImport("f5re", "regexp")
		// Wait: if useImport was just called now, it's too late for imports block above unless regex vars were registered earlier!
		// They ARE registered in ops_data when RegexOp is emitted (which already calls useImport("f5re", "regexp")), so here f5re is already imported.
		out.WriteString("var (\n")
		for _, pat := range patterns {
			fmt.Fprintf(&out, "\t%s = %s.MustCompile(%s)\n", e.reVars[pat], f5re, strconv.Quote(pat))
		}
		out.WriteString(")\n\n")
	}

	out.WriteString(runtimeSrc)
	out.WriteString(e.typesBuf.String())
	out.WriteString(e.closuresBuf.String())
	out.WriteString(e.funcsBuf.String())
	out.WriteString(e.p2p3Buf.String())

	return out.String(), nil
}

func (e *emitter) emitFuncDecl(fn *ir.FuncDecl) error {
	goName := e.funcNames[fn.Name]
	retT := fn.Return
	if retT == nil {
		retT = ir.TUnit()
	}
	retGo := e.goType(retT)

	needsRT := !fn.Effects.IsPure()

	scope := newLexScope(nil)
	var params []string
	var paramOrder []*lexBinding
	for _, p := range fn.Params {
		b := scope.declare(e, p.Name, p.Type, false)
		params = append(params, fmt.Sprintf("%s %s", b.goVar, e.goType(p.Type)))
		paramOrder = append(paramOrder, b)
	}

	implName := e.implFuncName(fn.Name)
	var b strings.Builder
	var implParams []string
	if needsRT {
		implParams = append(implParams, "f5rt *f5Runtime")
		e.needsP2P3Runtime = true
	}
	implParams = append(implParams, "f5Depth int")
	implParams = append(implParams, params...)
	prologue := func(b *strings.Builder, masked bool) {
		if needsRT {
			b.WriteString("\t_ = f5rt\n")
		}
		b.WriteString("\tf5Depth = f5AssertDepth(f5Depth)\n")
		b.WriteString("\t_ = f5Depth\n")
		// Validate all parameters against static Fari bounds BEFORE evaluating body steps.
		e.emitParamChecks(b, fn, paramOrder, masked)
	}
	e.useHelper("depth")
	e.useHelper("trap")
	fmt.Fprintf(&b, "func %s(%s) %s {\n", implName, strings.Join(implParams, ", "), retGo)
	prologue(&b, false)
	chunk := funcChunk{fnName: fn.Name, plain: b.String()}
	b.Reset()

	// Compensation stack when fn uses compensate effect.
	hasComp := fn.Effects.Contains(string(ir.EffCompensate))
	compVar := ""
	compFailedVar := ""
	if hasComp {
		compVar = fmt.Sprintf("_f5Comp_%d", e.allocID())
		compFailedVar = fmt.Sprintf("_f5CompFailed_%d", e.allocID())
		fmt.Fprintf(&b, "\tvar %s []func()\n", compVar)
		fmt.Fprintf(&b, "\t%s := false\n", compFailedVar)
		fmt.Fprintf(&b, "\tdefer func() {\n")
		fmt.Fprintf(&b, "\t\tr := recover()\n")
		fmt.Fprintf(&b, "\t\tif r != nil { %s = true }\n", compFailedVar)
		fmt.Fprintf(&b, "\t\tif %s {\n", compFailedVar)
		fmt.Fprintf(&b, "\t\t\tfor i := len(%s) - 1; i >= 0; i-- { %s[i]() }\n", compVar, compVar)
		fmt.Fprintf(&b, "\t\t}\n")
		fmt.Fprintf(&b, "\t\tif r != nil { panic(r) }\n")
		fmt.Fprintf(&b, "\t}()\n")
	}

	ec := &exprCompiler{
		em:            e,
		fn:            fn,
		retType:       retT,
		hasRT:         needsRT,
		compVar:       compVar,
		compFailedVar: compFailedVar,
		out:           &b,
	}

	resVar := fmt.Sprintf("_f5Ret_%d", e.allocID())
	fmt.Fprintf(&b, "\tvar %s %s\n", resVar, retGo)
	terminated := ec.emitExprTo(scope, resVar, fn.Body, retT)
	if !terminated {
		ec.emitCheckResultCompensate(resVar, retT)
		fmt.Fprintf(&b, "\treturn %s\n", resVar)
	}
	b.WriteString("}\n\n")

	// Emit public/normal signature wrapper with root depth=0 (and runtime when effectful).
	fmt.Fprintf(&b, "func %s(%s) %s {\n", goName, strings.Join(params, ", "), retGo)
	var callArgs []string
	if needsRT {
		b.WriteString("\t_rt := newF5Runtime(nil)\n\tdefer _rt.Close()\n")
		callArgs = append(callArgs, "_rt")
	}
	callArgs = append(callArgs, "0")
	for _, vb := range paramOrder {
		callArgs = append(callArgs, vb.goVar)
	}
	fmt.Fprintf(&b, "\treturn %s(%s)\n", implName, strings.Join(callArgs, ", "))
	b.WriteString("}\n\n")

	// Emit host-injected wrapper for EffectHost/P3 callers if exported.
	if needsRT && fn.Export {
		withHostName := e.allocTopName(goName+"WithHost", true)
		var hostParams []string
		hostParams = append(hostParams, "host F5EffectHost")
		hostParams = append(hostParams, params...)
		fmt.Fprintf(&b, "func %s(%s) (ret %s, err error) {\n", withHostName, strings.Join(hostParams, ", "), retGo)
		fmt.Fprintf(&b, "\tdefer func() {\n\t\tif r := recover(); r != nil {\n\t\t\tif te, ok := r.(F5TrapError); ok { err = te; return }\n\t\t\tpanic(r)\n\t\t}\n\t}()\n")
		fmt.Fprintf(&b, "\t_rt := newF5Runtime(host)\n\tdefer _rt.Close()\n")
		fmt.Fprintf(&b, "\treturn %s(%s), nil\n", implName, strings.Join(callArgs, ", "))
		b.WriteString("}\n\n")
	}

	// Emit safe Try<GoName> wrapper returning (Ret, error) on exported functions.
	if fn.Export {
		tryName := e.allocTopName("Try"+goName, true)
		fmt.Fprintf(&b, "// %s validates bounds before evaluation and converts runtime traps to error.\n", tryName)
		fmt.Fprintf(&b, "func %s(%s) (ret %s, err error) {\n", tryName, strings.Join(params, ", "), retGo)
		b.WriteString("\tdefer func() {\n")
		b.WriteString("\t\tif r := recover(); r != nil {\n")
		b.WriteString("\t\t\tif te, ok := r.(F5TrapError); ok {\n")
		b.WriteString("\t\t\t\terr = te\n")
		b.WriteString("\t\t\t\treturn\n")
		b.WriteString("\t\t\t}\n")
		b.WriteString("\t\t\tpanic(r)\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t}()\n")
		argNames := make([]string, len(paramOrder))
		for i, vb := range paramOrder {
			argNames[i] = vb.goVar
		}
		fmt.Fprintf(&b, "\treturn %s(%s), nil\n", goName, strings.Join(argNames, ", "))
		b.WriteString("}\n\n")
	}

	chunk.rest = b.String()
	// Calls that pass a checked parameter are only generated for pure callees.
	if !needsRT {
		b.Reset()
		checkedName := e.checkedImplFuncName(fn.Name)
		names := make([]string, len(paramOrder))
		for i, vb := range paramOrder {
			names[i] = vb.goVar
		}
		fmt.Fprintf(&b, "func %s(%s) %s {\n", implName, strings.Join(implParams, ", "), retGo)
		fmt.Fprintf(&b, "\treturn %s(%s)\n}\n\n", checkedName, strings.Join(append([]string{"f5Depth", "0"}, names...), ", "))
		fmt.Fprintf(&b, "func %s(%s) %s {\n", checkedName, strings.Join(append([]string{"f5Depth int", "f5Checked uint64"}, params...), ", "), retGo)
		prologue(&b, true)
		chunk.masked = b.String()
	}
	e.funcChunks = append(e.funcChunks, chunk)
	return nil
}

func (e *emitter) emitUniqueFuncImpl(fn *ir.FuncDecl) error {
	pIdx, ok := e.isLinearAppendFunc(fn)
	if !ok || pIdx < 0 || pIdx >= len(fn.Params) {
		return nil
	}
	retT := fn.Return
	if retT == nil {
		retT = ir.TUnit()
	}
	retGo := e.goType(retT)

	scope := newLexScope(nil)
	var params []string
	var paramOrder []*lexBinding
	for _, p := range fn.Params {
		b := scope.declare(e, p.Name, p.Type, false)
		params = append(params, fmt.Sprintf("%s %s", b.goVar, e.goType(p.Type)))
		paramOrder = append(paramOrder, b)
	}

	implName := e.uniqueImplFuncName(fn.Name)
	var b strings.Builder
	implParams := append([]string{"f5Depth int"}, params...)
	fmt.Fprintf(&b, "func %s(%s) %s {\n", implName, strings.Join(implParams, ", "), retGo)
	b.WriteString("\tf5Depth = f5AssertDepth(f5Depth)\n")
	b.WriteString("\t_ = f5Depth\n")
	e.useHelper("depth")
	e.useHelper("trap")

	e.emitParamChecks(&b, fn, paramOrder, false)

	uniqueBinds, _ := analyzeLinearSeqUse(e, fn.Body, fn.Params[pIdx].Name, -1)
	ec := &exprCompiler{
		em:              e,
		fn:              fn,
		retType:         retT,
		out:             &b,
		uniqueBindNames: uniqueBinds,
		uniqueSeqVars:   map[string]bool{paramOrder[pIdx].goVar: true},
	}

	resVar := fmt.Sprintf("_f5Ret_%d", e.allocID())
	fmt.Fprintf(&b, "\tvar %s %s\n", resVar, retGo)
	terminated := ec.emitExprTo(scope, resVar, fn.Body, retT)
	if !terminated {
		fmt.Fprintf(&b, "\treturn %s\n", resVar)
	}
	b.WriteString("}\n\n")
	e.funcsBuf.WriteString(b.String())
	return nil
}
