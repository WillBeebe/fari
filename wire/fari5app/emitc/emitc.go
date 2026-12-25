// Package emitc compiles verified pure/compute Fari 5 Application IR programs
// (fari.application/1) into standalone, zero-Go-runtime, zero-heap-allocation
// ISO C99 source (.c) and header (.h) artifacts.
//
// Every emitted translation unit compiles cleanly under:
//
//	gcc -std=c99 -Wall -Wextra -Werror -pedantic -O2
//
// Unsupported constructs (effects, actors, state machines, Million8, dynamic
// collections, closures, JSON, regex, host handles) fail closed with F5-TARGET
// diagnostics at the offending IR span.
package emitc

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

const (
	// targetName identifies this backend in ir.Diag.Target fields.
	targetName = "c99"

	// defaultPrefix is used when Options.Prefix is empty, matching fari4.CompileC99.
	defaultPrefix = "fari"

	// maxStaticStructBytes caps the conservative LP64 static byte size of any
	// emitted C99 composite type (1 MiB) so fixed-capacity inline structs (such
	// as nested Seq) never overflow the C call stack.
	maxStaticStructBytes uint64 = 1 << 20
)

// Options configures standalone ISO C99 emission.
type Options struct {
	// Prefix is prepended to all exported C99 identifiers (as "<Prefix>_<name>").
	// When empty, "fari" is used. Must start with an ASCII letter, contain only
	// ASCII letters, digits, or '_', and must not contain "__".
	Prefix string

	// Verified optionally supplies a precomputed ir.VerifyResult from ir.Verify
	// (or caps.AdmitWithVerify) so callers avoid verifying prog twice.
	Verified *ir.VerifyResult
}

// Output holds the deterministic generated C99 header, standalone C99 source,
// and pinned verification digests.
type Output struct {
	Header          []byte
	Source          []byte
	SourceDigest    string
	InterfaceDigest string
	PlanDigest      string
}

// EmitError reports fail-closed IR verification, admission, or emission diagnostics.
type EmitError struct {
	Diagnostics ir.DiagList
}

func (e *EmitError) Error() string {
	if e == nil || len(e.Diagnostics) == 0 {
		return "emitc: emission failed"
	}
	return e.Diagnostics.Error()
}

// Emit verifies prog (unless opts.Verified is supplied), enforces C99 target
// admission fail-closed, and returns deterministic ISO C99 Header and Source bytes.
//
// The emitted Source embeds the include-guarded Header declarations so callers may
// compile Source directly under any filename (e.g. separate compilation or unity
// build alongside Header) without requiring a specific header basename.
func Emit(prog *ir.Program, opts Options) (*Output, error) {
	if prog == nil {
		d := ir.NewDiag(ir.ErrSyntax, ir.Span{}, "program is nil").WithTarget(targetName)
		return nil, &EmitError{Diagnostics: ir.DiagList{d}}
	}

	prefix, errDiag := normalizePrefix(opts.Prefix)
	if errDiag != nil {
		return nil, &EmitError{Diagnostics: ir.DiagList{errDiag}}
	}

	var rep *caps.AdmissionReport
	var admDiags ir.DiagList
	vr := opts.Verified
	if vr != nil && (!vr.Valid || vr.Diagnostics.HasErrors()) {
		_, admDiags = caps.AdmitPreverified(prog, caps.TargetGoLib, vr)
		return nil, &EmitError{Diagnostics: admDiags.Sort()}
	}
	if vr != nil && vr.SourceDigest != "" && vr.InterfaceDigest != "" && vr.PlanDigest != "" {
		rep, admDiags = caps.AdmitPreverified(prog, caps.TargetGoLib, vr)
	} else {
		rep, vr, admDiags = caps.AdmitWithVerify(prog, caps.TargetGoLib)
	}
	if rep == nil || !rep.Admitted || admDiags.HasErrors() || vr == nil || !vr.Valid {
		return nil, &EmitError{Diagnostics: admDiags.Sort()}
	}

	em := newEmitter(prog, vr, prefix)
	em.admitProgram()
	if em.diags.HasErrors() {
		return nil, &EmitError{Diagnostics: em.diags.Sort()}
	}

	hdr, src, err := em.generate()
	if err != nil {
		return nil, err
	}
	return &Output{
		Header:          hdr,
		Source:          src,
		SourceDigest:    vr.SourceDigest,
		InterfaceDigest: vr.InterfaceDigest,
		PlanDigest:      vr.PlanDigest,
	}, nil
}

func normalizePrefix(raw string) (string, *ir.Diag) {
	if raw == "" {
		return defaultPrefix, nil
	}
	trimmed := strings.TrimRight(raw, "_")
	if trimmed == "" {
		return "", ir.NewDiag(ir.ErrTarget, ir.Span{}, "invalid C99 prefix %q: empty after stripping trailing underscores", raw).WithTarget(targetName)
	}
	if !isASCIILetter(trimmed[0]) {
		return "", ir.NewDiag(ir.ErrTarget, ir.Span{}, "invalid C99 prefix %q: must start with an ASCII letter", raw).WithTarget(targetName)
	}
	for i := 1; i < len(trimmed); i++ {
		c := trimmed[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '_' {
			return "", ir.NewDiag(ir.ErrTarget, ir.Span{}, "invalid C99 prefix %q: invalid character %q", raw, c).WithTarget(targetName)
		}
	}
	if strings.Contains(trimmed, "__") {
		return "", ir.NewDiag(ir.ErrTarget, ir.Span{}, "invalid C99 prefix %q: double underscore '__' is reserved in C99", raw).WithTarget(targetName)
	}
	return trimmed, nil
}

func isASCIILetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isASCIIDigit(c byte) bool  { return c >= '0' && c <= '9' }

type emitter struct {
	prog    *ir.Program
	vr      *ir.VerifyResult
	prefix  string
	upPref  string
	diags   ir.DiagList
	nextSeq int

	// Runtime capability usage flags (keep generated .c lean and warning-free).
	needStr     bool
	needBytes   bool
	needU128    bool
	needSigned  bool
	needUnsign  bool
	needShift   bool
	needFixed   bool
	needFloat   bool
	needUTF8    bool
	needStrOps  bool
	needStrTrim bool
	needTime    bool
	needStringH bool

	// Registered C99 types indexed by canonical structural key.
	typeByKey   map[string]*cTypeInfo
	typeOrder   []*cTypeInfo
	namedBodies map[*ir.Type]string
	namedTypes  map[string]string // IR type name -> C99 typedef name
	usedGlobals map[string]bool   // collision check for exported C99 symbols

	// Function C names (IR name -> exported name, internal impl name).
	fnExport map[string]string
	fnImpl   map[string]string

	// Deduplicated structural eq/cmp helpers.
	eqHelpers  map[string]string
	eqDefs     bytes.Buffer
	cmpHelpers map[string]string
	cmpDefs    bytes.Buffer
	valHelpers map[string]string
	valDefs    bytes.Buffer
}

func newEmitter(prog *ir.Program, vr *ir.VerifyResult, prefix string) *emitter {
	em := &emitter{
		prog:        prog,
		vr:          vr,
		prefix:      prefix,
		upPref:      strings.ToUpper(prefix),
		typeByKey:   make(map[string]*cTypeInfo),
		namedBodies: make(map[*ir.Type]string),
		namedTypes:  make(map[string]string),
		usedGlobals: make(map[string]bool),
		fnExport:    make(map[string]string),
		fnImpl:      make(map[string]string),
		eqHelpers:   make(map[string]string),
		cmpHelpers:  make(map[string]string),
		valHelpers:  make(map[string]string),
	}
	for i := range prog.Types {
		if prog.Types[i].Body != nil {
			em.namedBodies[prog.Types[i].Body] = prog.Types[i].Name
		}
	}
	return em
}

func (e *emitter) allocID() int {
	e.nextSeq++
	return e.nextSeq
}

func (e *emitter) reject(sp ir.Span, format string, args ...any) {
	e.diags.Add(ir.NewDiag(ir.ErrTarget, sp, format, args...).WithTarget(targetName))
}

func (e *emitter) reserveGlobal(base, orig string) string {
	cand := base
	if e.usedGlobals[cand] {
		cand = fmt.Sprintf("%s_h%x", base, fnv32a(orig))
		for e.usedGlobals[cand] {
			cand = fmt.Sprintf("%s_%d", cand, e.allocID())
		}
	}
	e.usedGlobals[cand] = true
	return cand
}

func fnv32a(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func sanitizeFrag(s string) string {
	if s == "" {
		return "x"
	}
	var b strings.Builder
	b.Grow(len(s))
	prevUnder := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isASCIILetter(c) || isASCIIDigit(c) {
			b.WriteByte(c)
			prevUnder = false
		} else if !prevUnder {
			b.WriteByte('_')
			prevUnder = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return fmt.Sprintf("x%x", fnv32a(s))
	}
	if isASCIIDigit(out[0]) {
		out = "n" + out
	}
	return out
}

func cFieldIdent(name string, used map[string]bool) string {
	base := sanitizeFrag(name)
	if isReservedCIdent(base) {
		base += "_f"
	}
	cand := base
	for used[cand] {
		cand = fmt.Sprintf("%s_%x", base, fnv32a(name))
		if used[cand] {
			cand += "1"
		}
	}
	used[cand] = true
	return cand
}

var reservedCIdents = map[string]bool{
	"auto": true, "break": true, "case": true, "char": true, "const": true,
	"continue": true, "default": true, "do": true, "double": true, "else": true,
	"enum": true, "extern": true, "float": true, "for": true, "goto": true,
	"if": true, "inline": true, "int": true, "long": true, "register": true,
	"restrict": true, "return": true, "short": true, "signed": true, "sizeof": true,
	"static": true, "struct": true, "switch": true, "typedef": true, "union": true,
	"unsigned": true, "void": true, "volatile": true, "while": true,
	"bool": true, "true": true, "false": true, "NULL": true, "size_t": true,
	"int8_t": true, "int16_t": true, "int32_t": true, "int64_t": true,
	"uint8_t": true, "uint16_t": true, "uint32_t": true, "uint64_t": true,
	// C++ / C11 / iso646 reserved names for clean extern "C" inclusion.
	"alignas": true, "alignof": true, "and": true, "and_eq": true, "asm": true,
	"bitand": true, "bitor": true, "catch": true, "class": true, "compl": true,
	"constexpr": true, "delete": true, "explicit": true, "export": true,
	"friend": true, "mutable": true, "namespace": true, "new": true, "noexcept": true,
	"not": true, "not_eq": true, "nullptr": true, "operator": true, "or": true,
	"or_eq": true, "private": true, "protected": true, "public": true,
	"static_assert": true, "template": true, "this": true, "thread_local": true,
	"throw": true, "try": true, "typename": true, "using": true, "virtual": true,
	"xor": true, "xor_eq": true,
}

func isReservedCIdent(s string) bool {
	if reservedCIdents[s] {
		return true
	}
	if strings.HasPrefix(s, "_") || strings.Contains(s, "__") {
		return true
	}
	return false
}

func (e *emitter) admitProgram() {
	p := e.prog
	if p.UsesMillion8() {
		e.reject(ir.Span{}, "target c99 does not support Million8 types or operations")
	}
	if len(p.Imports) > 0 {
		e.reject(p.Imports[0].Span, "target c99 does not support external imports")
	}
	if len(p.Effects) > 0 {
		e.reject(p.Effects[0].Span, "target c99 does not support effect declarations")
	}
	if p.StateMachine != nil {
		e.reject(ir.Span{}, "target c99 does not support state machines")
	}
	if len(p.Actors) > 0 {
		e.reject(p.Actors[0].Span, "target c99 does not support actors")
	}
	if len(p.Supervisors) > 0 {
		e.reject(p.Supervisors[0].Span, "target c99 does not support supervisors")
	}
	if len(p.Services) > 0 {
		e.reject(p.Services[0].Span, "target c99 does not support services")
	}
	if len(p.Workflows) > 0 {
		e.reject(p.Workflows[0].Span, "target c99 does not support workflows")
	}
	if len(p.Stores) > 0 {
		e.reject(p.Stores[0].Span, "target c99 does not support stores")
	}
	if len(p.Protocols) > 0 {
		e.reject(p.Protocols[0].Span, "target c99 does not support protocols")
	}
	if len(p.CLIs) > 0 {
		e.reject(p.CLIs[0].Span, "target c99 does not support CLI specifications")
	}
	if len(p.Clients) > 0 {
		e.reject(p.Clients[0].Span, "target c99 does not support client specifications")
	}
	if len(p.UIs) > 0 {
		e.reject(p.UIs[0].Span, "target c99 does not support UI specifications")
	}

	// Reserve built-in exported runtime names before assigning user symbols.
	e.usedGlobals[e.prefix+"_status"] = true
	e.usedGlobals[e.prefix+"_str"] = true
	e.usedGlobals[e.prefix+"_bytes"] = true

	// Register named type declarations.
	for i := range p.Types {
		td := &p.Types[i]
		if td.Opaque {
			e.reject(td.Span, "target c99 does not support opaque type %q", td.Name)
			continue
		}
		if len(td.Params) > 0 {
			e.reject(td.Span, "target c99 does not support generic type %q", td.Name)
			continue
		}
		if td.Body == nil {
			e.reject(td.Span, "type %q has nil body", td.Name)
			continue
		}
		e.namedTypes[td.Name] = e.reserveGlobal(e.prefix+"_"+sanitizeFrag(td.Name), "type:"+td.Name)
	}
	for i := range p.Types {
		td := &p.Types[i]
		if td.Opaque || len(td.Params) > 0 || td.Body == nil {
			continue
		}
		e.registerType(td.Body, td.Span)
	}

	// Admit and register function signatures + walk bodies for type registration.
	for i := range p.Functions {
		fn := &p.Functions[i]
		for _, eff := range fn.Effects {
			if eff != "" && eff != string(ir.EffPure) && eff != string(ir.EffFail) {
				e.reject(fn.Span, "target c99 does not support effect %q on function %q", eff, fn.Name)
			}
		}
		if fn.Body == nil {
			e.reject(fn.Span, "function %q has nil body", fn.Name)
			continue
		}
		for _, param := range fn.Params {
			e.registerType(param.Type, param.Span)
		}
		if fn.Return != nil {
			e.registerType(fn.Return, fn.Span)
		}
		e.fnImpl[fn.Name] = fmt.Sprintf("f5_fn_%s_%d", sanitizeFrag(fn.Name), e.allocID())
		if fn.Export || fn.IsDecision {
			e.fnExport[fn.Name] = e.reserveGlobal(e.prefix+"_"+sanitizeFrag(fn.Name), "fn:"+fn.Name)
		}
	}
}

func (e *emitter) isExported(fn *ir.FuncDecl) bool {
	return fn.Export || fn.IsDecision
}

func (e *emitter) guardName() string {
	dg := e.vr.PlanDigest
	if len(dg) > 16 {
		dg = dg[:16]
	}
	if dg == "" {
		dg = fmt.Sprintf("%08x", fnv32a(e.prog.Module))
	}
	return fmt.Sprintf("%s_%s_H", e.upPref, strings.ToUpper(sanitizeFrag(dg)))
}

func (e *emitter) statusEnumName() string { return e.prefix + "_status" }
func (e *emitter) strTypeName() string    { return e.prefix + "_str" }
func (e *emitter) bytesTypeName() string  { return e.prefix + "_bytes" }

func (e *emitter) statusConst(suffix string) string {
	return e.upPref + "_" + suffix
}

func (e *emitter) generate() ([]byte, []byte, error) {
	// Pre-compile function bodies and public wrappers so all runtime helper flags,
	// anonymous types, and validate/cmp helpers are discovered before emitting header/source.
	var fnBodies bytes.Buffer
	for i := range e.prog.Functions {
		fn := &e.prog.Functions[i]
		e.emitFunction(&fnBodies, fn)
	}
	var fnWrappers bytes.Buffer
	for i := range e.prog.Functions {
		fn := &e.prog.Functions[i]
		if !e.isExported(fn) {
			continue
		}
		e.emitPublicWrapper(&fnWrappers, fn)
	}
	if e.diags.HasErrors() {
		return nil, nil, &EmitError{Diagnostics: e.diags.Sort()}
	}

	guard := e.guardName()

	// Build header (.h).
	var hdr bytes.Buffer
	fmt.Fprintf(&hdr, "/* Code generated by faric c99 (fari5app/emitc). DO NOT EDIT. */\n")
	fmt.Fprintf(&hdr, "/* Module: %s */\n", cCommentSafe(e.prog.Module))
	fmt.Fprintf(&hdr, "#ifndef %s\n#define %s\n\n", guard, guard)
	hdr.WriteString("#include <stdbool.h>\n#include <stddef.h>\n#include <stdint.h>\n\n")
	fmt.Fprintf(&hdr, "#define %s_SOURCE_DIGEST %s\n", e.upPref, cStringLit(e.vr.SourceDigest))
	fmt.Fprintf(&hdr, "#define %s_INTERFACE_DIGEST %s\n", e.upPref, cStringLit(e.vr.InterfaceDigest))
	fmt.Fprintf(&hdr, "#define %s_PLAN_DIGEST %s\n\n", e.upPref, cStringLit(e.vr.PlanDigest))
	hdr.WriteString("#ifdef __cplusplus\nextern \"C\" {\n#endif\n\n")

	// Status enum matching fari5app/eval.ErrCode 1:1.
	fmt.Fprintf(&hdr, "typedef enum %s {\n", e.statusEnumName())
	fmt.Fprintf(&hdr, "    %s = 0,\n", e.statusConst("OK"))
	fmt.Fprintf(&hdr, "    %s = 1,\n", e.statusConst("ERR_INVALID_INPUT"))
	fmt.Fprintf(&hdr, "    %s = 2,\n", e.statusConst("ERR_INVALID_OUTPUT"))
	fmt.Fprintf(&hdr, "    %s = 3,\n", e.statusConst("ERR_BOUNDS"))
	fmt.Fprintf(&hdr, "    %s = 4,\n", e.statusConst("ERR_BUDGET"))
	fmt.Fprintf(&hdr, "    %s = 5,\n", e.statusConst("ERR_CALL_DEPTH"))
	fmt.Fprintf(&hdr, "    %s = 6,\n", e.statusConst("ERR_OVERFLOW"))
	fmt.Fprintf(&hdr, "    %s = 7,\n", e.statusConst("ERR_DIV_BY_ZERO"))
	fmt.Fprintf(&hdr, "    %s = 8,\n", e.statusConst("ERR_SHIFT_RANGE"))
	fmt.Fprintf(&hdr, "    %s = 9,\n", e.statusConst("ERR_FLOAT_POLICY"))
	fmt.Fprintf(&hdr, "    %s = 10,\n", e.statusConst("ERR_INVALID_UTF8"))
	fmt.Fprintf(&hdr, "    %s = 11\n", e.statusConst("ERR_MATCH_FAILED"))
	fmt.Fprintf(&hdr, "} %s;\n\n", e.statusEnumName())

	if e.needStr {
		fmt.Fprintf(&hdr, "typedef struct %s {\n    const char *data;\n    size_t len;\n} %s;\n\n", e.strTypeName(), e.strTypeName())
	}
	if e.needBytes {
		fmt.Fprintf(&hdr, "typedef struct %s {\n    const uint8_t *data;\n    size_t len;\n} %s;\n\n", e.bytesTypeName(), e.bytesTypeName())
	}

	// Emit user & composite types in dependency order.
	for _, ti := range e.typeOrder {
		hdr.WriteString(ti.decl)
		hdr.WriteByte('\n')
	}

	// Emit exported function prototypes.
	for i := range e.prog.Functions {
		fn := &e.prog.Functions[i]
		if !e.isExported(fn) {
			continue
		}
		fmt.Fprintf(&hdr, "%s;\n", e.publicSignature(fn))
	}
	hdr.WriteString("\n#ifdef __cplusplus\n}\n#endif\n\n")
	fmt.Fprintf(&hdr, "#endif /* %s */\n", guard)

	// Build standalone source (.c) embedding the guarded header.
	var src bytes.Buffer
	src.Write(hdr.Bytes())
	src.WriteByte('\n')
	src.WriteString("#include <string.h>\n\n")

	maxSteps := e.prog.Profile.MaxLoopSteps
	if maxSteps == 0 {
		maxSteps = ir.DefaultMaxLoopSteps
	}
	maxDepth := e.prog.Profile.MaxCallDepth
	if maxDepth <= 0 {
		maxDepth = ir.DefaultMaxCallDepth
	}
	fmt.Fprintf(&src, "typedef struct f5_ctx {\n    uint64_t steps;\n    uint64_t max_steps;\n    int depth;\n    int max_depth;\n} f5_ctx;\n\n")
	fmt.Fprintf(&src, "#define F5_DEFAULT_MAX_STEPS UINT64_C(%d)\n", maxSteps)
	fmt.Fprintf(&src, "#define F5_DEFAULT_MAX_DEPTH %d\n\n", maxDepth)
	fmt.Fprintf(&src, "static inline %s f5_enter(f5_ctx *ctx) {\n    if (ctx->depth >= ctx->max_depth) { return %s; }\n    ctx->depth++;\n    return %s;\n}\n\n",
		e.statusEnumName(), e.statusConst("ERR_CALL_DEPTH"), e.statusConst("OK"))
	fmt.Fprintf(&src, "static inline %s f5_tick(f5_ctx *ctx) {\n    if (ctx->steps >= ctx->max_steps) { return %s; }\n    ctx->steps++;\n    return %s;\n}\n\n",
		e.statusEnumName(), e.statusConst("ERR_BUDGET"), e.statusConst("OK"))

	e.emitRuntimeHelpers(&src)

	if e.valDefs.Len() > 0 {
		src.Write(e.valDefs.Bytes())
	}
	if e.cmpDefs.Len() > 0 {
		src.Write(e.cmpDefs.Bytes())
	}
	if e.eqDefs.Len() > 0 {
		src.Write(e.eqDefs.Bytes())
	}

	// Forward-declare all static impl functions.
	for i := range e.prog.Functions {
		fn := &e.prog.Functions[i]
		fmt.Fprintf(&src, "static %s;\n", e.implSignature(fn))
	}
	if len(e.prog.Functions) > 0 {
		src.WriteByte('\n')
	}

	src.Write(fnBodies.Bytes())
	src.Write(fnWrappers.Bytes())

	return hdr.Bytes(), src.Bytes(), nil
}

func cCommentSafe(s string) string {
	s = strings.ReplaceAll(s, "*/", "* /")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func cStringLit(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '?':
			// Avoid ISO C99 trigraphs such as "??/" or "??=".
			b.WriteString(`\?`)
		default:
			if c >= 0x20 && c <= 0x7e {
				b.WriteByte(c)
			} else {
				// Use 3-digit octal so following hex digits are never swallowed by \x.
				fmt.Fprintf(&b, `\%03o`, c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func cInt64Lit(v int64) string {
	if v == -9223372036854775808 {
		return "INT64_MIN"
	}
	return "INT64_C(" + strconv.FormatInt(v, 10) + ")"
}

func cUint64Lit(v uint64) string {
	return "UINT64_C(" + strconv.FormatUint(v, 10) + ")"
}
