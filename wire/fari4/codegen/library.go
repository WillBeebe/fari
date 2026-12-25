package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/format"
	"go/token"
	"math"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// LibraryOptions configures pure stdlib-only Go library emission for Fari 4.
type LibraryOptions struct {
	// Package is the Go package name for the generated file. Must be a valid
	// importable Go identifier (not "_" or "main").
	Package string
	// OptimizeTable enables precomputed table lookup lowering for closed pure
	// decisions whose finite input domain cardinality is <= MaxFiniteEnum.
	OptimizeTable bool
	// MaxFiniteEnum overrides the finite enumeration ceiling (defaults to
	// mod.Profile.MaxFiniteEnum or spec.DefaultMaxFiniteEnum).
	MaxFiniteEnum int
	// SourceDigest optionally overrides the embedded source SHA-256 hex digest.
	SourceDigest string
	// SkipFormat skips go/format.Source when the caller will format later or
	// pass the source straight to go build.
	SkipFormat bool
	// Link is set only by the checked module loader.
	Link *GoLink
}

// GoLink binds compiled calls to separately built Go packages. Referencing a
// versioned exported symbol makes a stale dependency fail at go build time.
type GoLink struct {
	InterfaceDigest string
	Imports         []GoImport
}

type GoImport struct {
	Path, InterfaceDigest string
	Functions             []string
}

// EmitGoLibrary lowers a checked Fari 4 ModuleIR into deterministic,
// gofmt-canonical, stdlib-only Go library source with checked boundary
// validators, 1-based choice tags (zero value is never valid), and defensive
// slice copying. Fixed PCM chunks are values with signed 16-bit samples in
// Frames[frame][channel]. The field tag carries the sample rate in Hz.
func EmitGoLibrary(mod *spec.ModuleIR, opt LibraryOptions) ([]byte, *spec.Diag) {
	return emitGoLibrary(mod, opt, false)
}

func emitGoLibrary(mod *spec.ModuleIR, opt LibraryOptions, async bool) ([]byte, *spec.Diag) {
	if !token.IsIdentifier(opt.Package) || opt.Package == "_" || opt.Package == "main" {
		return nil, spec.NewDiag(
			spec.ErrTarget,
			spec.Span{},
			"expected an importable Go package name, got %q",
			opt.Package,
		)
	}
	if d := checkModuleEffects(mod, spec.TargetGoLibrary, "go_library"); d != nil {
		return nil, d
	}
	if d := checkTargetIR(mod, spec.TargetGoLibrary); d != nil {
		return nil, d
	}

	e := newLibEmitter(mod, opt)
	if opt.Link != nil {
		if d := e.linkImports(); d != nil {
			return nil, d
		}
	}
	if d := e.checkGoNames(async); d != nil {
		return nil, d
	}
	if d := e.emitAll(); d != nil {
		return nil, d
	}

	if async {
		e.useImport("context")
		e.useImport("errors")
		e.body.WriteString(goActorRuntime)
	}
	raw := e.assemble()
	if opt.SkipFormat {
		return raw, nil
	}
	formatted, err := format.Source(raw)
	if err != nil {
		return nil, spec.NewDiag(
			spec.ErrTarget,
			spec.Span{},
			"internal codegen format error: %v",
			err,
		)
	}
	return formatted, nil
}

type libEmitter struct {
	mod          *spec.ModuleIR
	opt          LibraryOptions
	maxEnum      int
	sourceDigest string

	imports  map[string]bool
	external map[string]string
	body     bytes.Buffer

	// Lookup tables by nominal name.
	records  map[string]spec.RecordDefIR
	choices  map[string]spec.ChoiceDefIR
	types    map[string]spec.TypeDefIR
	refrains map[string]spec.RefrainIR

	// Track which prelude generic types and helpers are needed/emitted.
	needValidateAny bool
	needOption      bool
	needResult      bool
	needVerdict     bool
	needRuling      bool
	needLine        bool
	emittedBoolIdx  bool
	tmpSeq          int

	// Active Go type parameter names (Fari binder names of KindType/KindData)
	// and enclosing refrain return type for the declaration currently emitted.
	typeParams    map[string]bool
	curRet        spec.Type
	machineLocals bool

	// Source bindings can shadow one another or share a Go spelling.
	refrainIDs map[string]bool
	localIDs   map[string]string
	usedIDs    map[string]bool
	bindings   []localBinding
}

func newLibEmitter(mod *spec.ModuleIR, opt LibraryOptions) *libEmitter {
	maxEnum := opt.MaxFiniteEnum
	if maxEnum <= 0 {
		maxEnum = mod.Profile.MaxFiniteEnum
	}
	if maxEnum <= 0 {
		maxEnum = spec.DefaultMaxFiniteEnum
	}
	digest := opt.SourceDigest
	if digest == "" {
		digest = mod.Interface.SourceDigest
	}
	if digest == "" && mod.Source != nil && len(mod.Source.Bytes) > 0 {
		sum := sha256.Sum256(mod.Source.Bytes)
		digest = hex.EncodeToString(sum[:])
	}

	e := &libEmitter{
		mod:          mod,
		opt:          opt,
		maxEnum:      maxEnum,
		sourceDigest: digest,
		imports:      make(map[string]bool),
		records:      make(map[string]spec.RecordDefIR, len(mod.Records)),
		choices:      make(map[string]spec.ChoiceDefIR, len(mod.Choices)),
		types:        make(map[string]spec.TypeDefIR, len(mod.Types)),
		refrains:     make(map[string]spec.RefrainIR, len(mod.Refrains)),
	}
	for _, r := range mod.Records {
		e.records[r.ID.Name] = r
	}
	for _, c := range mod.Choices {
		e.choices[c.ID.Name] = c
	}
	for _, t := range mod.Types {
		e.types[t.ID.Name] = t
	}
	for _, ref := range mod.Refrains {
		e.refrains[ref.Name] = ref
	}
	e.refrainIDs = make(map[string]bool, len(mod.Refrains))
	for _, ref := range mod.Refrains {
		e.refrainIDs[e.refrainGoName(ref.Name)] = true
	}
	return e
}

func (e *libEmitter) useImport(pkg string) {
	e.imports[pkg] = true
}

func (e *libEmitter) freshTmp() string {
	e.tmpSeq++
	return fmt.Sprintf("f4v%d", e.tmpSeq)
}

func (e *libEmitter) pushTypeParams(params []spec.Binder) func() {
	prev := e.typeParams
	next := make(map[string]bool, len(params))
	for _, b := range params {
		if isGoTypeKind(b.Kind) {
			next[b.Name] = true
		}
	}
	e.typeParams = next
	return func() { e.typeParams = prev }
}

func (e *libEmitter) captureBody(fn func()) []byte {
	prev := e.body
	e.body = bytes.Buffer{}
	defer func() { e.body = prev }()
	fn()
	return append([]byte(nil), e.body.Bytes()...)
}

func (e *libEmitter) emitAll() *spec.Diag {
	e.scanPreludeNeeds()
	e.emitPrelude()

	for _, td := range e.mod.Types {
		if e.opt.Link != nil && !td.Export && !td.Opaque {
			continue
		}
		e.emitTypeDef(td)
	}
	for _, cd := range e.mod.Choices {
		e.emitChoiceDef(cd)
	}
	for _, rd := range e.mod.Records {
		e.emitRecordDef(rd)
	}
	for _, ref := range e.mod.Refrains {
		if d := e.emitRefrain(ref); d != nil {
			return d
		}
	}

	if e.sourceDigest != "" {
		fmt.Fprintf(&e.body, "// SourceSHA256 is the exact SHA-256 digest of the Fari 4 source.\nconst SourceSHA256 = %q\n\n", e.sourceDigest)
	}
	return nil
}

// walkLibraryType visits every component that the Go library emitter lowers.
// Named declarations are visited separately, so recursive names are leaves.
func walkLibraryType(root spec.Type, visit func(spec.Type)) {
	var walkType func(t spec.Type)
	walkType = func(t spec.Type) {
		if t == nil {
			return
		}
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		visit(t)
		switch x := t.(type) {
		case *spec.TOption:
			walkType(x.Elem)
		case *spec.TResult:
			walkType(x.Ok)
			walkType(x.Err)
		case *spec.TSeq:
			walkType(x.Elem)
		case *spec.TTuple:
			for _, el := range x.Elems {
				walkType(el)
			}
		case *spec.TRecord:
			for _, f := range x.Fields {
				walkType(f.Type)
			}
		case *spec.TFn:
			for _, p := range x.Params {
				walkType(p)
			}
			walkType(x.Ret)
		case *spec.TNominal:
			for _, a := range x.Args {
				if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
					walkType(a.Type)
				}
			}
		}
	}
	walkType(root)
}

func (e *libEmitter) scanPreludeNeeds() {
	visit := func(t spec.Type) {
		switch x := t.(type) {
		case *spec.TOption:
			e.needOption = true
		case *spec.TResult:
			e.needResult = true
		case *spec.TNominal:
			switch x.ID.Name {
			case "Verdict":
				e.needVerdict = true
			case "Ruling":
				e.needVerdict = true
				e.needRuling = true
				e.needLine = true
			case "Line":
				e.needLine = true
			}
		}
	}
	walkType := func(t spec.Type) { walkLibraryType(t, visit) }

	var walkExpr func(expr spec.ExprIR)
	walkExpr = func(expr spec.ExprIR) {
		if expr == nil {
			return
		}
		walkType(expr.IRType())
		switch x := expr.(type) {
		case *spec.IRLet:
			walkType(x.BindTy)
			walkExpr(x.Value)
			walkExpr(x.Body)
		case *spec.IRSeq:
			for _, s := range x.Steps {
				walkExpr(s)
			}
		case *spec.IRTuple:
			for _, el := range x.Elems {
				walkExpr(el)
			}
		case *spec.IRList:
			for _, el := range x.Elems {
				walkExpr(el)
			}
		case *spec.IRRecord:
			if x.Nominal != nil && x.Nominal.Name == "Ruling" {
				e.needVerdict = true
				e.needRuling = true
				e.needLine = true
			}
			for _, f := range x.Fields {
				walkExpr(f.Value)
			}
		case *spec.IRCtor:
			switch x.Choice.Name {
			case "Option":
				e.needOption = true
			case "Result":
				e.needResult = true
			case "Verdict":
				e.needVerdict = true
			}
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *spec.IRField:
			walkExpr(x.Target)
		case *spec.IRCase:
			for _, s := range x.Scrutinees {
				walkExpr(s)
			}
			for _, arm := range x.Arms {
				walkExpr(arm.Guard)
				walkExpr(arm.Body)
			}
		case *spec.IRIf:
			walkExpr(x.Cond)
			walkExpr(x.Then)
			walkExpr(x.Else)
		case *spec.IRApply:
			walkExpr(x.Callee)
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *spec.IRPrim:
			if x.Op == "line" || x.Op == "parse_line" {
				e.needLine = true
			}
			if x.Op == "head" || x.Op == "get" {
				e.needOption = true
			}
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *spec.IRClosure:
			walkExpr(x.Body)
		case *spec.IRReturn:
			walkExpr(x.Value)
		case *spec.IRCoerce:
			walkType(x.From)
			walkType(x.To)
			walkExpr(x.Value)
		case *spec.IRHandle:
			walkExpr(x.Body)
			walkExpr(x.Handler)
		case *spec.IREncore:
			walkExpr(x.Body)
			walkExpr(x.Handler)
		case *spec.IRRepeat:
			walkExpr(x.Body)
		case *spec.IRUsing:
			walkExpr(x.Value)
			walkExpr(x.Body)
		case *spec.IRScope:
			walkExpr(x.Issuer)
			walkExpr(x.Body)
		case *spec.IRServe:
			walkExpr(x.Value)
		}
	}

	for _, td := range e.mod.Types {
		walkType(td.Body)
	}
	for _, cd := range e.mod.Choices {
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				walkType(f.Type)
			}
		}
	}
	for _, rd := range e.mod.Records {
		for _, f := range rd.Fields {
			walkType(f.Type)
		}
	}
	for _, ref := range e.mod.Refrains {
		for _, a := range ref.Args {
			walkType(a.Type)
		}
		walkType(ref.Ret)
		walkExpr(ref.Body)
	}
	for _, expr := range e.mod.TopLevel {
		walkExpr(expr)
	}
	if _, ok := e.types["Line"]; ok {
		e.needLine = false
	}
	if _, ok := e.choices["Option"]; ok {
		e.needOption = false
	}
	if _, ok := e.choices["Result"]; ok {
		e.needResult = false
	}
	if _, ok := e.choices["Verdict"]; ok {
		e.needVerdict = false
	}
	if _, ok := e.records["Ruling"]; ok {
		e.needRuling = false
	}
}

func (e *libEmitter) writeHelpers(out *bytes.Buffer) {
	if e.needValidateAny {
		out.WriteString(`type f4Validator interface {
	Validate() error
}

func f4ValidateAny(v any) error {
	if vv, ok := v.(f4Validator); ok {
		return vv.Validate()
	}
	return nil
}

`)
	}
}

// Only standalone libraries expose prelude types and constructors. In a
// linked module these names must stay private even if a replacement body
// introduces a helper with the same spelling as a pinned export. Expand
// markers in static templates before substituting any user-supplied text.
func (e *libEmitter) prelude(template string) string {
	prefix := ""
	if e.opt.Link != nil {
		prefix = "f4_builtin_"
	}
	return strings.ReplaceAll(template, "@", prefix)
}

func (e *libEmitter) emitPrelude() {
	if e.needOption || e.needResult || e.needVerdict || e.needRuling {
		e.needValidateAny = true
	}

	if e.needOption {
		e.useImport("errors")
		e.body.WriteString(e.prelude(`// OptionTag is a 1-based tag for Option[T]; zero value is invalid.
type @OptionTag uint8

const (
	@OptionTagNone @OptionTag = 1
	@OptionTagSome @OptionTag = 2
)

// Option represents an explicit optional value. Its zero value is invalid.
type @Option[T any] struct {
	tag   @OptionTag
	value T
}

// None constructs an empty Option[T].
func @None[T any]() @Option[T] {
	return @Option[T]{tag: @OptionTagNone}
}

// Some constructs a populated Option[T].
func @Some[T any](v T) @Option[T] {
	return @Option[T]{tag: @OptionTagSome, value: v}
}

// Tag returns the 1-based OptionTag.
func (o @Option[T]) Tag() @OptionTag { return o.tag }

// IsValid reports whether o was constructed with a valid non-zero tag.
func (o @Option[T]) IsValid() bool {
	return o.tag == @OptionTagNone || o.tag == @OptionTagSome
}

// Validate checks that o has a valid non-zero tag and, when Some, a valid inner payload.
func (o @Option[T]) Validate() error {
	switch o.tag {
	case @OptionTagNone:
		return nil
	case @OptionTagSome:
		return f4ValidateAny(o.value)
	default:
		return errors.New("invalid Option: uninitialized zero tag")
	}
}

// Unwrap returns the contained value and true iff o is Some.
func (o @Option[T]) Unwrap() (T, bool) {
	if o.tag == @OptionTagSome {
		return o.value, true
	}
	var zero T
	return zero, false
}

`))
	}

	if e.needResult {
		e.useImport("errors")
		e.body.WriteString(e.prelude(`// ResultTag is a 1-based tag for Result[T, E]; zero value is invalid.
type @ResultTag uint8

const (
	@ResultTagOk  @ResultTag = 1
	@ResultTagErr @ResultTag = 2
)

// Result represents an explicit Ok/Err sum. Its zero value is invalid.
type @Result[T any, E any] struct {
	tag @ResultTag
	ok  T
	err E
}

// Ok constructs a successful Result[T, E].
func @Ok[T any, E any](v T) @Result[T, E] {
	return @Result[T, E]{tag: @ResultTagOk, ok: v}
}

// Err constructs a failed Result[T, E].
func @Err[T any, E any](e E) @Result[T, E] {
	return @Result[T, E]{tag: @ResultTagErr, err: e}
}

// Tag returns the 1-based ResultTag.
func (r @Result[T, E]) Tag() @ResultTag { return r.tag }

// IsValid reports whether r was constructed with a valid non-zero tag.
func (r @Result[T, E]) IsValid() bool {
	return r.tag == @ResultTagOk || r.tag == @ResultTagErr
}

// Validate checks that r has a valid non-zero tag and a valid active payload.
func (r @Result[T, E]) Validate() error {
	switch r.tag {
	case @ResultTagOk:
		return f4ValidateAny(r.ok)
	case @ResultTagErr:
		return f4ValidateAny(r.err)
	default:
		return errors.New("invalid Result: uninitialized zero tag")
	}
}

// OkValue returns the Ok payload and true iff r is Ok.
func (r @Result[T, E]) OkValue() (T, bool) {
	if r.tag == @ResultTagOk {
		return r.ok, true
	}
	var zero T
	return zero, false
}

// ErrValue returns the Err payload and true iff r is Err.
func (r @Result[T, E]) ErrValue() (E, bool) {
	if r.tag == @ResultTagErr {
		return r.err, true
	}
	var zero E
	return zero, false
}

`))
	}

	if e.needLine {
		e.emitLineType("Line", 1, 1024)
	}

	if e.needVerdict {
		e.useImport("errors")
		e.body.WriteString(e.prelude(`// VerdictTag is a 1-based tag for Verdict[G, W, E]; zero value is invalid.
type @VerdictTag uint8

const (
	@VerdictTagGrant    @VerdictTag = 1
	@VerdictTagDeny     @VerdictTag = 2
	@VerdictTagDefer    @VerdictTag = 3
	@VerdictTagEscalate @VerdictTag = 4
)

// Verdict is a closed 4-way ruling outcome. Denial is a valid value distinct from error.
type @Verdict[G any, W any, E any] struct {
	tag      @VerdictTag
	grant    G
	deferVal W
	escalate E
}

func @VerdictGrant[G any, W any, E any](g G) @Verdict[G, W, E] {
	return @Verdict[G, W, E]{tag: @VerdictTagGrant, grant: g}
}

func @VerdictDeny[G any, W any, E any]() @Verdict[G, W, E] {
	return @Verdict[G, W, E]{tag: @VerdictTagDeny}
}

func @VerdictDefer[G any, W any, E any](w W) @Verdict[G, W, E] {
	return @Verdict[G, W, E]{tag: @VerdictTagDefer, deferVal: w}
}

func @VerdictEscalate[G any, W any, E any](e E) @Verdict[G, W, E] {
	return @Verdict[G, W, E]{tag: @VerdictTagEscalate, escalate: e}
}

func (v @Verdict[G, W, E]) Tag() @VerdictTag { return v.tag }

func (v @Verdict[G, W, E]) IsValid() bool {
	return v.tag >= @VerdictTagGrant && v.tag <= @VerdictTagEscalate
}

// Validate checks that v has a valid tag and a valid active branch payload.
func (v @Verdict[G, W, E]) Validate() error {
	switch v.tag {
	case @VerdictTagGrant:
		return f4ValidateAny(v.grant)
	case @VerdictTagDeny:
		return nil
	case @VerdictTagDefer:
		return f4ValidateAny(v.deferVal)
	case @VerdictTagEscalate:
		return f4ValidateAny(v.escalate)
	default:
		return errors.New("invalid Verdict: uninitialized zero tag")
	}
}

func (v @Verdict[G, W, E]) GrantValue() (G, bool) {
	if v.tag == @VerdictTagGrant {
		return v.grant, true
	}
	var zero G
	return zero, false
}

func (v @Verdict[G, W, E]) DeferValue() (W, bool) {
	if v.tag == @VerdictTagDefer {
		return v.deferVal, true
	}
	var zero W
	return zero, false
}

func (v @Verdict[G, W, E]) EscalateValue() (E, bool) {
	if v.tag == @VerdictTagEscalate {
		return v.escalate, true
	}
	var zero E
	return zero, false
}

`))
	}

	if e.needRuling {
		e.body.WriteString(e.prelude(`// Ruling pairs a Verdict with a validated Line reason and defensive-copied recourse ladder.
type @Ruling[G any, W any, E any, Next any] struct {
	verdict  @Verdict[G, W, E]
	reason   @Line
	recourse []Next
}

// NewRuling constructs a validated Ruling, copying and validating the recourse slice.
func @NewRuling[G any, W any, E any, Next any](verdict @Verdict[G, W, E], reason @Line, recourse []Next) (@Ruling[G, W, E, Next], error) {
	var cp []Next
	if len(recourse) > 0 {
		cp = make([]Next, len(recourse))
		copy(cp, recourse)
	}
	r := @Ruling[G, W, E, Next]{verdict: verdict, reason: reason, recourse: cp}
	if err := r.Validate(); err != nil {
		return @Ruling[G, W, E, Next]{}, err
	}
	return r, nil
}

func (r @Ruling[G, W, E, Next]) Verdict() @Verdict[G, W, E] { return r.verdict }
func (r @Ruling[G, W, E, Next]) Reason() @Line              { return r.reason }
func (r @Ruling[G, W, E, Next]) Recourse() []Next {
	if len(r.recourse) == 0 {
		return nil
	}
	cp := make([]Next, len(r.recourse))
	copy(cp, r.recourse)
	return cp
}

// Validate checks verdict, reason, and every element of recourse.
func (r @Ruling[G, W, E, Next]) Validate() error {
	if err := r.verdict.Validate(); err != nil {
		return err
	}
	if err := r.reason.Validate(); err != nil {
		return err
	}
	for _, el := range r.recourse {
		if err := f4ValidateAny(el); err != nil {
			return err
		}
	}
	return nil
}

`))
	}
}

func (e *libEmitter) emitLineType(name string, lo, hi uint64) {
	e.useImport("errors")
	e.useImport("fmt")
	e.useImport("strings")
	e.useImport("unicode/utf8")
	fmt.Fprintf(&e.body, e.prelude(`// @%s is an opaque validated UTF-8 single-line string (%d..%d bytes, no NUL/CR/LF).
// Its zero value is invalid.
type @%s struct {
	raw   string
	valid bool
}

// Parse%s validates s and constructs a %s.
func @Parse%s(s string) (@%s, error) {
	if uint64(len(s)) < %d || uint64(len(s)) > %d {
		return @%s{}, fmt.Errorf("invalid %s: byte length %%d outside [%d,%d]", len(s))
	}
	if !utf8.ValidString(s) {
		return @%s{}, errors.New("invalid %s: not valid UTF-8")
	}
	if strings.ContainsAny(s, "\x00\r\n") {
		return @%s{}, errors.New("invalid %s: contains forbidden NUL, CR, or LF")
	}
	return @%s{raw: s, valid: true}, nil
}

// New%s is an alias for Parse%s.
func @New%s(s string) (@%s, error) {
	return @Parse%s(s)
}

func @must%s(s string) @%s {
	v, err := @Parse%s(s)
	if err != nil {
		panic(err)
	}
	return v
}

// String returns the validated string value.
func (l @%s) String() string { return l.raw }

// IsValid reports whether l is a valid %s.
func (l @%s) IsValid() bool {
	if !l.valid {
		return false
	}
	if uint64(len(l.raw)) < %d || uint64(len(l.raw)) > %d {
		return false
	}
	if !utf8.ValidString(l.raw) || strings.ContainsAny(l.raw, "\x00\r\n") {
		return false
	}
	return true
}

// Validate returns an error if l is invalid or zero-initialized.
func (l @%s) Validate() error {
	if !l.IsValid() {
		return errors.New("invalid %s")
	}
	return nil
}

`), name, lo, hi, name,
		name, name, name, name, lo, hi, name, name, lo, hi,
		name, name, name, name, name,
		name, name, name, name, name,
		name, name, name,
		name, name, name, lo, hi,
		name, name)
}

func (e *libEmitter) emitTypeDef(td spec.TypeDefIR) {
	defer e.pushTypeParams(td.Params)()
	goName := e.typeIdent(td.ID.Name)
	body := spec.Deref(td.Body)
	body, _ = spec.UnwrapLabel(body)

	if td.Opaque && td.ID.Name == "Line" {
		lo, hi := uint64(1), uint64(1024)
		if tb, ok := body.(*spec.TBytes); ok {
			if c, ok := tb.Low.IsConst(); ok && c.IsUint64() {
				lo = c.Uint64()
			}
			if c, ok := tb.High.IsConst(); ok && c.IsUint64() {
				hi = c.Uint64()
			}
		}
		e.emitLineType("Line", lo, hi)
		return
	}

	if td.Opaque {
		e.emitOpaqueType(goName, td, body)
		return
	}

	// A module's transparent Range alias must be directly assignable to
	// the uint64 signature of a separately compiled caller. Every entry
	// point still checks its original inclusive bounds.
	if q, ok := body.(*spec.TQuantity); ok && e.opt.Link == nil {
		fmt.Fprintf(&e.body, "// %s is a bounded integer type (%s).\ntype %s uint64\n\n", goName, q.String(), goName)
		if loU, hiU, ok := constUint64Bounds(q.Low, q.High); ok {
			cond := uint64RangeCond("v", loU, hiU)
			condCast := uint64RangeCond("uint64(v)", loU, hiU)
			if cond != "" {
				e.useImport("fmt")
				fmt.Fprintf(&e.body, "// New%s validates v is within [%d, %d].\nfunc New%s(v uint64) (%s, error) {\n\tif %s {\n\t\treturn 0, fmt.Errorf(\"invalid %s: %%d outside [%d,%d]\", v)\n\t}\n\treturn %s(v), nil\n}\n\n",
					goName, loU, hiU, goName, goName, cond, goName, loU, hiU, goName)
				fmt.Fprintf(&e.body, "// Validate checks that v is within [%d, %d].\nfunc (v %s) Validate() error {\n\tif %s {\n\t\treturn fmt.Errorf(\"invalid %s: %%d outside [%d,%d]\", v)\n\t}\n\treturn nil\n}\n\n",
					loU, hiU, goName, condCast, goName, loU, hiU)
			} else {
				fmt.Fprintf(&e.body, "// New%s constructs a %s.\nfunc New%s(v uint64) (%s, error) { return %s(v), nil }\n\n", goName, goName, goName, goName, goName)
				fmt.Fprintf(&e.body, "// Validate always succeeds for full-range %s.\nfunc (v %s) Validate() error { return nil }\n\n", goName, goName)
			}
		}
		return
	}

	goTy := e.goType(body)
	fmt.Fprintf(&e.body, "// %s is a type alias for %s.\ntype %s = %s\n\n", goName, body.String(), goName, goTy)
}

func (e *libEmitter) emitOpaqueType(goName string, td spec.TypeDefIR, body spec.Type) {
	e.useImport("errors")
	tpDecl := typeParamDecl(td.Params)
	fullType := goName + typeParamArgs(td.Params)
	zeroLit := fullType + "{}"
	body = e.unwrapAlias(body)
	switch b := body.(type) {
	case *spec.TBytes:
		lo, hi := uint64(0), uint64(math.MaxUint64)
		if c, ok := b.Low.IsConst(); ok && c.IsUint64() {
			lo = c.Uint64()
		}
		if c, ok := b.High.IsConst(); ok && c.IsUint64() {
			hi = c.Uint64()
		}
		lenCondB := uint64RangeCond("uint64(len(b))", lo, hi)
		lenCondS := uint64RangeCond("uint64(len(s))", lo, hi)
		lenCondRaw := uint64RangeCond("uint64(len(v.raw))", lo, hi)
		if b.Kind == spec.BytesRaw {
			fmt.Fprintf(&e.body, "// %s is an opaque bounded byte slice (%d..%d bytes).\ntype %s%s struct {\n\traw   []byte\n\tvalid bool\n}\n\n", goName, lo, hi, goName, tpDecl)
			fmt.Fprintf(&e.body, "// %s validates and defensively copies b.\nfunc %s%s(b []byte) (%s, error) {\n", constructorIdent(goName), constructorIdent(goName), tpDecl, fullType)
			if lenCondB != "" {
				e.useImport("fmt")
				fmt.Fprintf(&e.body, "\tif %s {\n\t\treturn %s, fmt.Errorf(\"invalid %s: length %%d outside [%d,%d]\", len(b))\n\t}\n", lenCondB, zeroLit, goName, lo, hi)
			}
			fmt.Fprintf(&e.body, "\tcp := make([]byte, len(b))\n\tcopy(cp, b)\n\treturn %s{raw: cp, valid: true}, nil\n}\n\n", fullType)
			fmt.Fprintf(&e.body, "// Bytes returns a defensive copy of the underlying bytes.\nfunc (v %s) Bytes() []byte {\n\tcp := make([]byte, len(v.raw))\n\tcopy(cp, v.raw)\n\treturn cp\n}\n\n", fullType)
			if td.Derives[spec.PredEq] {
				e.useImport("bytes")
				fmt.Fprintf(&e.body, "// Equal reports whether v and other are equal %s values.\nfunc (v %s) Equal(other %s) bool {\n\treturn v.valid == other.valid && bytes.Equal(v.raw, other.raw)\n}\n\n", goName, fullType, fullType)
			}
			fmt.Fprintf(&e.body, "func (v %s) IsValid() bool {\n\tif !v.valid {\n\t\treturn false\n\t}\n", fullType)
			if lenCondRaw != "" {
				fmt.Fprintf(&e.body, "\tif %s {\n\t\treturn false\n\t}\n", lenCondRaw)
			}
			fmt.Fprintf(&e.body, "\treturn true\n}\n\nfunc (v %s) Validate() error {\n\tif !v.IsValid() {\n\t\treturn errors.New(\"invalid %s\")\n\t}\n\treturn nil\n}\n\n", fullType, goName)
			return
		}
		fmt.Fprintf(&e.body, "// %s is an opaque validated string (%d..%d bytes).\ntype %s%s struct {\n\traw   string\n\tvalid bool\n}\n\n", goName, lo, hi, goName, tpDecl)
		fmt.Fprintf(&e.body, "func %s%s(s string) (%s, error) {\n", constructorIdent(goName), tpDecl, fullType)
		if lenCondS != "" {
			e.useImport("fmt")
			fmt.Fprintf(&e.body, "\tif %s {\n\t\treturn %s, fmt.Errorf(\"invalid %s: length %%d outside [%d,%d]\", len(s))\n\t}\n", lenCondS, zeroLit, goName, lo, hi)
		}
		if b.Kind == spec.BytesUtf8 {
			e.useImport("unicode/utf8")
			fmt.Fprintf(&e.body, "\tif !utf8.ValidString(s) {\n\t\treturn %s, errors.New(\"invalid %s: not valid UTF-8\")\n\t}\n", zeroLit, goName)
		} else if b.Kind == spec.BytesAscii {
			fmt.Fprintf(&e.body, "\tfor i := 0; i < len(s); i++ {\n\t\tif s[i] < 32 || s[i] > 126 {\n\t\t\treturn %s, errors.New(\"invalid %s: expected printable ASCII\")\n\t\t}\n\t}\n", zeroLit, goName)
		}
		fmt.Fprintf(&e.body, "\treturn %s{raw: s, valid: true}, nil\n}\n\nfunc (v %s) String() string { return v.raw }\n", fullType, fullType)
		fmt.Fprintf(&e.body, "func (v %s) IsValid() bool {\n\tif !v.valid {\n\t\treturn false\n\t}\n", fullType)
		if lenCondRaw != "" {
			fmt.Fprintf(&e.body, "\tif %s {\n\t\treturn false\n\t}\n", lenCondRaw)
		}
		if b.Kind == spec.BytesUtf8 {
			fmt.Fprintf(&e.body, "\tif !utf8.ValidString(v.raw) {\n\t\treturn false\n\t}\n")
		} else if b.Kind == spec.BytesAscii {
			fmt.Fprintf(&e.body, "\tfor i := 0; i < len(v.raw); i++ {\n\t\tif v.raw[i] < 32 || v.raw[i] > 126 {\n\t\t\treturn false\n\t\t}\n\t}\n")
		}
		fmt.Fprintf(&e.body, "\treturn true\n}\n\nfunc (v %s) Validate() error {\n\tif !v.IsValid() {\n\t\treturn errors.New(\"invalid %s\")\n\t}\n\treturn nil\n}\n\n", fullType, goName)
	default:
		goTy := e.goType(body)
		fmt.Fprintf(&e.body, "// %s is an opaque nominal type.\ntype %s%s struct {\n\traw   %s\n\tvalid bool\n}\n\nfunc %s%s(v %s) (%s, error) {\n",
			goName, goName, tpDecl, goTy, constructorIdent(goName), tpDecl, goTy, fullType)
		e.emitValidationReturnZero("v", body, zeroLit, "\t")
		fmt.Fprintf(&e.body, "\treturn %s{raw: %s, valid: true}, nil\n}\n\nfunc (v %s) Value() %s { return %s }\nfunc (v %s) IsValid() bool { return v.valid }\nfunc (v %s) Validate() error {\n\tif !v.valid {\n\t\treturn errors.New(\"invalid %s\")\n\t}\n",
			fullType, e.copyExpr("v", body), fullType, goTy, e.copyExpr("v.raw", body), fullType, fullType, goName)
		e.emitValidationStmt("v.raw", body, "\t")
		fmt.Fprintf(&e.body, "\treturn nil\n}\n\n")
	}
}

func (e *libEmitter) emitChoiceDef(cd spec.ChoiceDefIR) {
	defer e.pushTypeParams(cd.Params)()
	goName := e.typeIdent(cd.ID.Name)
	tagName := goName + "Tag"
	tpDecl := typeParamDecl(cd.Params)
	fullType := goName + typeParamArgs(cd.Params)

	if isNullaryChoice(cd) {
		e.useImport("fmt")
		fmt.Fprintf(&e.body, "// %s is a closed choice with 1-based tags; its zero value is invalid.\ntype %s uint32\n\nconst (\n", goName, goName)
		for i, v := range cd.Variants {
			fmt.Fprintf(&e.body, "\t%s%s %s = %d\n", goName, exportIdent(v.Name), goName, uint32(i+1))
		}
		fmt.Fprintf(&e.body, ")\n\n")
		fmt.Fprintf(&e.body, "// IsValid reports whether v is a valid non-zero %s variant.\nfunc (v %s) IsValid() bool {\n\treturn v >= 1 && v <= %d\n}\n\n",
			goName, goName, len(cd.Variants))
		fmt.Fprintf(&e.body, "// Validate returns an error if v is not a valid %s variant.\nfunc (v %s) Validate() error {\n\tif !v.IsValid() {\n\t\treturn fmt.Errorf(\"invalid %s tag: %%d\", v)\n\t}\n\treturn nil\n}\n\n",
			goName, goName, goName)
		return
	}

	e.useImport("errors")
	fmt.Fprintf(&e.body, "// %s is a 1-based tag for %s; zero value is invalid.\ntype %s uint32\n\n", tagName, goName, tagName)
	if len(cd.Variants) > 0 {
		fmt.Fprintf(&e.body, "const (\n")
		for i, v := range cd.Variants {
			fmt.Fprintf(&e.body, "\t%s%s %s = %d\n", tagName, exportIdent(v.Name), tagName, uint32(i+1))
		}
		fmt.Fprintf(&e.body, ")\n\n")
	}

	fmt.Fprintf(&e.body, "// %s is a closed choice with 1-based tags; its zero value is invalid.\ntype %s%s struct {\n\ttag %s\n", goName, goName, tpDecl, tagName)
	for _, v := range cd.Variants {
		vPrefix := lowerIdent(v.Name)
		for fi, f := range v.Fields {
			fname := variantFieldName(f, fi)
			fmt.Fprintf(&e.body, "\t%s_%s %s\n", vPrefix, lowerIdent(fname), e.goType(f.Type))
		}
	}
	fmt.Fprintf(&e.body, "}\n\n")

	fmt.Fprintf(&e.body, "// Tag returns the 1-based variant tag.\nfunc (v %s) Tag() %s { return v.tag }\n\n", fullType, tagName)
	fmt.Fprintf(&e.body, "// IsValid reports whether v has a valid non-zero tag.\nfunc (v %s) IsValid() bool {\n\treturn v.tag >= 1 && v.tag <= %d\n}\n\n", fullType, len(cd.Variants))

	fmt.Fprintf(&e.body, "// Validate checks that v has a valid tag and valid payload fields.\nfunc (v %s) Validate() error {\n\tswitch v.tag {\n", fullType)
	for _, v := range cd.Variants {
		vPrefix := lowerIdent(v.Name)
		fmt.Fprintf(&e.body, "\tcase %s%s:\n", tagName, exportIdent(v.Name))
		for fi, f := range v.Fields {
			fname := variantFieldName(f, fi)
			e.emitValidationStmt(fmt.Sprintf("v.%s_%s", vPrefix, lowerIdent(fname)), f.Type, "\t\t")
		}
		fmt.Fprintf(&e.body, "\t\treturn nil\n")
	}
	fmt.Fprintf(&e.body, "\tdefault:\n\t\treturn errors.New(\"invalid %s: uninitialized zero or unknown tag\")\n\t}\n}\n\n", goName)

	for _, v := range cd.Variants {
		vExp := exportIdent(v.Name)
		vPrefix := lowerIdent(v.Name)

		structFieldGo := make([]string, len(v.Fields))
		for fi, f := range v.Fields {
			structFieldGo[fi] = e.goType(f.Type)
		}

		ctorBinders := choiceCtorBinders(cd, v)
		ctorTPDecl := typeParamDecl(ctorBinders)
		func() {
			defer e.pushTypeParams(ctorBinders)()
			ctorRetType := fullType
			if len(v.RetArgs) == len(cd.Params) && len(cd.Params) > 0 {
				var retTArgs []string
				for i, ra := range v.RetArgs {
					if isGoTypeKind(cd.Params[i].Kind) {
						retTArgs = append(retTArgs, e.goType(ra.Type))
					}
				}
				if len(retTArgs) > 0 {
					ctorRetType = fmt.Sprintf("%s[%s]", goName, strings.Join(retTArgs, ", "))
				} else {
					ctorRetType = goName
				}
			}
			ctorZeroLit := ctorRetType + "{}"

			params := make([]string, 0, len(v.Fields))
			useStructScope := make([]bool, len(v.Fields))
			for fi, f := range v.Fields {
				fname := variantFieldName(f, fi)
				paramGo := e.goType(f.Type)
				if structFieldGo[fi] != paramGo && structFieldGo[fi] != "any" {
					paramGo = structFieldGo[fi]
					useStructScope[fi] = true
				}
				params = append(params, fmt.Sprintf("%s %s", e.ctorParamIdent(fname), paramGo))
			}
			ctor := constructorIdent(goName) + vExp
			fmt.Fprintf(&e.body, "// %s constructs a validated %s.%s variant.\nfunc %s%s(%s) (%s, error) {\n",
				ctor, goName, vExp, ctor, ctorTPDecl, strings.Join(params, ", "), ctorRetType)
			for fi, f := range v.Fields {
				fname := variantFieldName(f, fi)
				paramName := e.ctorParamIdent(fname)
				if useStructScope[fi] {
					restore := e.pushTypeParams(cd.Params)
					e.emitValidationReturnZero(paramName, f.Type, ctorZeroLit, "\t")
					restore()
				} else {
					e.emitValidationReturnZero(paramName, f.Type, ctorZeroLit, "\t")
				}
			}
			fmt.Fprintf(&e.body, "\treturn %s{\n\t\ttag: %s%s,\n", ctorRetType, tagName, vExp)
			for fi, f := range v.Fields {
				fname := variantFieldName(f, fi)
				ln := lowerIdent(fname)
				paramName := e.ctorParamIdent(fname)
				var copied string
				if useStructScope[fi] {
					restore := e.pushTypeParams(cd.Params)
					copied = e.copyExpr(paramName, f.Type)
					restore()
				} else {
					copied = e.copyExpr(paramName, f.Type)
				}
				fmt.Fprintf(&e.body, "\t\t%s_%s: %s,\n", vPrefix, ln, copied)
			}
			fmt.Fprintf(&e.body, "\t}, nil\n}\n\n")
		}()

		for fi, f := range v.Fields {
			fname := variantFieldName(f, fi)
			ln := lowerIdent(fname)
			fExp := exportIdent(fname)
			goTy := structFieldGo[fi]
			fmt.Fprintf(&e.body, "// %s%s returns the %s payload of %s.%s.\nfunc (v %s) %s%s() (%s, bool) {\n\tif v.tag != %s%s {\n\t\tvar zero %s\n\t\treturn zero, false\n\t}\n\treturn %s, true\n}\n\n",
				vExp, fExp, fname, goName, vExp, fullType, vExp, fExp, goTy, tagName, vExp, goTy, e.copyExpr(fmt.Sprintf("v.%s_%s", vPrefix, ln), f.Type))
		}
	}
}

func (e *libEmitter) emitRecordDef(rd spec.RecordDefIR) {
	defer e.pushTypeParams(rd.Params)()
	goName := e.typeIdent(rd.ID.Name)
	tpDecl := typeParamDecl(rd.Params)
	fullType := goName + typeParamArgs(rd.Params)
	zeroLit := fullType + "{}"

	fmt.Fprintf(&e.body, "// %s is an immutable Fari 4 record.\ntype %s%s struct {\n", goName, goName, tpDecl)
	for _, f := range rd.Fields {
		fmt.Fprintf(&e.body, "\t%s %s\n", lowerIdent(f.Name), e.goType(f.Type))
	}
	fmt.Fprintf(&e.body, "}\n\n")

	params := make([]string, 0, len(rd.Fields))
	for _, f := range rd.Fields {
		params = append(params, fmt.Sprintf("%s %s", e.ctorParamIdent(f.Name), e.goType(f.Type)))
	}
	fmt.Fprintf(&e.body, "// %s validates all fields and constructs an immutable %s.\nfunc %s%s(%s) (%s, error) {\n",
		constructorIdent(goName), goName, constructorIdent(goName), tpDecl, strings.Join(params, ", "), fullType)
	for _, f := range rd.Fields {
		e.emitValidationReturnZero(e.ctorParamIdent(f.Name), f.Type, zeroLit, "\t")
	}
	fmt.Fprintf(&e.body, "\treturn %s{\n", fullType)
	for _, f := range rd.Fields {
		ln := lowerIdent(f.Name)
		paramName := e.ctorParamIdent(f.Name)
		fmt.Fprintf(&e.body, "\t\t%s: %s,\n", ln, e.copyExpr(paramName, f.Type))
	}
	fmt.Fprintf(&e.body, "\t}, nil\n}\n\n")

	fmt.Fprintf(&e.body, "// Validate checks all fields of %s.\nfunc (r %s) Validate() error {\n", goName, fullType)
	for _, f := range rd.Fields {
		e.emitValidationStmt("r."+lowerIdent(f.Name), f.Type, "\t")
	}
	fmt.Fprintf(&e.body, "\treturn nil\n}\n\n")

	for _, f := range rd.Fields {
		ln := lowerIdent(f.Name)
		fExp := exportIdent(f.Name)
		goTy := e.goType(f.Type)
		fmt.Fprintf(&e.body, "// %s returns the %s field of %s.\nfunc (r %s) %s() %s {\n\treturn %s\n}\n\n",
			fExp, f.Name, goName, fullType, fExp, goTy, e.copyExpr("r."+ln, f.Type))
	}
}

func (e *libEmitter) goType(t spec.Type) string {
	if t == nil {
		return "struct{}"
	}
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return "struct{}"
		case spec.PrimBool:
			return "bool"
		case spec.PrimToken:
			return "uint16"
		case spec.PrimGlyph:
			return "uint8"
		default:
			return "struct{}"
		}
	case *spec.TQuantity, *spec.TFin:
		return "uint64"
	case *spec.TAudio:
		if x.Kind == "PCM" {
			// checkTargetIR admits only small constant shapes. A struct tag
			// makes distinct rates non-assignable without storing extra bytes.
			return fmt.Sprintf("struct { Frames [%s][%s]int16 `fari:\"pcm,%s\"` }", x.Frames, x.Channels, x.Rate)
		}
		return "any"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "[]byte"
		}
		return "string"
	case *spec.TVar:
		if isGoTypeKind(x.Kind) && e.typeParams[x.Name] {
			return exportIdent(x.Name)
		}
		return "any"
	case *spec.TTuple:
		if len(x.Elems) == 0 {
			return "struct{}"
		}
		parts := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			parts[i] = fmt.Sprintf("F%d %s", i, e.goType(el))
		}
		return fmt.Sprintf("struct{ %s }", strings.Join(parts, "; "))
	case *spec.TRecord:
		return "map[string]any"
	case *spec.TSeq:
		return "[]" + e.goType(x.Elem)
	case *spec.TOption:
		return fmt.Sprintf(e.prelude("@Option[%s]"), e.goType(x.Elem))
	case *spec.TResult:
		return fmt.Sprintf(e.prelude("@Result[%s, %s]"), e.goType(x.Ok), e.goType(x.Err))
	case *spec.TNominal:
		name := e.typeIdent(x.ID.Name)
		if len(x.Args) == 0 {
			return name
		}
		var targs []string
		for _, a := range x.Args {
			if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
				targs = append(targs, e.goType(a.Type))
			}
		}
		if len(targs) > 0 {
			return fmt.Sprintf("%s[%s]", name, strings.Join(targs, ", "))
		}
		return name
	default:
		return "any"
	}
}

func (e *libEmitter) zeroValue(t spec.Type) string {
	if t == nil {
		return "struct{}{}"
	}
	orig := spec.Deref(t)
	orig, _ = spec.UnwrapLabel(orig)
	u := e.unwrapAlias(orig)
	switch x := u.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimBool:
			return "false"
		case spec.PrimToken, spec.PrimGlyph:
			return "0"
		default:
			return "struct{}{}"
		}
	case *spec.TQuantity, *spec.TFin:
		return "0"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "nil"
		}
		return `""`
	case *spec.TSeq, *spec.TRecord:
		return "nil"
	case *spec.TVar:
		if gt := e.goType(orig); gt != "any" {
			return fmt.Sprintf("*new(%s)", gt)
		}
		return "nil"
	case *spec.TNominal:
		if cd, ok := e.choices[x.ID.Name]; ok && isNullaryChoice(cd) {
			return "0"
		}
		if td, ok := e.types[x.ID.Name]; ok && !td.Opaque {
			if _, ok := spec.Deref(td.Body).(*spec.TQuantity); ok {
				return "0"
			}
		}
		return e.goType(orig) + "{}"
	default:
		if gt := e.goType(orig); gt == "any" {
			return "nil"
		} else {
			return gt + "{}"
		}
	}
}

func (e *libEmitter) linkImports() *spec.Diag {
	valid := func(s string) bool {
		_, err := hex.DecodeString(s)
		return len(s) == sha256.Size*2 && err == nil
	}
	if !valid(e.opt.Link.InterfaceDigest) {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid module interface digest")
	}
	e.external = make(map[string]string)
	for i, dep := range e.opt.Link.Imports {
		if !valid(dep.InterfaceDigest) {
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid interface digest for %q", dep.Path)
		}
		for _, fn := range dep.Functions {
			if _, local := e.refrains[fn]; local || e.external[fn] != "" {
				return spec.NewDiag(spec.ErrTarget, spec.Span{}, "ambiguous imported function %q", fn)
			}
			e.external[fn] = fmt.Sprintf("f4_dep_%d.%s", i, exportIdent(fn))
		}
	}
	return nil
}

func (e *libEmitter) assemble() []byte {
	var out bytes.Buffer
	out.WriteString("// Code generated by faric from Fari source 4. DO NOT EDIT.\n")
	if e.sourceDigest != "" {
		fmt.Fprintf(&out, "// Source SHA256: %s\n", e.sourceDigest)
	}
	fmt.Fprintf(&out, "\npackage %s\n\n", e.opt.Package)

	if len(e.imports) > 0 {
		imps := make([]string, 0, len(e.imports))
		for k := range e.imports {
			imps = append(imps, k)
		}
		sort.Strings(imps)
		if len(imps) == 1 {
			fmt.Fprintf(&out, "import %q\n\n", imps[0])
		} else {
			out.WriteString("import (\n")
			for _, imp := range imps {
				fmt.Fprintf(&out, "\t%q\n", imp)
			}
			out.WriteString(")\n\n")
		}
	}

	if link := e.opt.Link; link != nil {
		for i, dep := range link.Imports {
			fmt.Fprintf(&out, "import f4_dep_%d %q\n", i, dep.Path)
		}
		fmt.Fprintf(&out, "\nconst FariInterface_%s = %q\n", link.InterfaceDigest, link.InterfaceDigest)
		for i, dep := range link.Imports {
			fmt.Fprintf(&out, "const _ = f4_dep_%d.FariInterface_%s\n", i, dep.InterfaceDigest)
		}
		out.WriteByte('\n')
	}
	e.writeHelpers(&out)
	out.Write(e.body.Bytes())
	return out.Bytes()
}
