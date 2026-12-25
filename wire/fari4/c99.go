package fari4

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/motion"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/stylesheet"
	"github.com/WillBeebe/fari/wire/fari4/surface"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/web"
)

const c99MaxSeqCap uint64 = 256

// C99Options configures standalone, zero-Go-runtime ISO C99 emission for Fari 4.
type C99Options struct {
	// Prefix is prepended to all exported C99 identifiers ("<Prefix>_<name>").
	// When empty, "fari" is used. Must start with an ASCII letter, contain only
	// ASCII letters, digits, or '_', and must not contain "__".
	Prefix string
}

// C99Output holds the deterministic generated ISO C99 header (.h) and standalone
// source (.c). Both compile cleanly under:
//
//	gcc -std=c99 -Wall -Wextra -Werror -pedantic -O2
//
// Source embeds the include-guarded Header declarations so callers may compile
// Source under any filename alongside Header or in a unity build.
type C99Output struct {
	Header []byte
	Source []byte
}

// CompileC99 checks and independently rechecks a pure Fari 4 module and lowers
// it to standalone, zero-Go-runtime, zero-heap-allocation ISO C99 (.h + .c).
// Choice tags are 1-based (0 is reserved invalid) and exported functions use a
// status-code + out-pointer ABI that writes *out only after success.
func CompileC99(src []byte, opt C99Options) (*C99Output, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "c99 target requires a fari 4 source file")
	}
	if motion.Detect(src) != "" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "use the declared motion target")
	}
	if stylesheet.IsStylesheet(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a stylesheet requires the CSS target; use faric css file.fari")
	}
	if web.IsWeb(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a web app requires the web target; use faric web, faric build, or faric run")
	}
	if surface.IsSurface(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a surface requires the HTML target; use faric go -html -package <name> file.fari")
	}
	prefix, err := c99NormalizePrefix(opt.Prefix)
	if err != nil {
		return nil, err
	}

	p := normalizeProfile(spec.DefaultProfile(), spec.TargetGoLibrary)
	p.Target = spec.TargetGoLibrary
	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	if len(mod.TopLevel) > 0 {
		return nil, spec.NewDiag(spec.ErrTarget, mod.TopLevel[0].IRSpan(), "c99 target requires a pure library module without top-level statements")
	}

	em := newC99Emitter(mod, src, prefix)
	if d := em.admit(); d != nil {
		return nil, d
	}
	hdr, code, d := em.generate()
	if d != nil {
		return nil, d
	}
	return &C99Output{Header: hdr, Source: code}, nil
}

func c99NormalizePrefix(raw string) (string, error) {
	if raw == "" {
		return "fari", nil
	}
	t := strings.TrimRight(raw, "_")
	if t == "" || !c99IsAlpha(t[0]) {
		return "", spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid C99 prefix %q: must start with an ASCII letter", raw)
	}
	for i := 1; i < len(t); i++ {
		if !c99IsAlpha(t[i]) && !c99IsDigit(t[i]) && t[i] != '_' {
			return "", spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid C99 prefix %q: invalid character %q", raw, t[i])
		}
	}
	if strings.Contains(t, "__") {
		return "", spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid C99 prefix %q: double underscore '__' is reserved in C99", raw)
	}
	return t, nil
}

func c99IsAlpha(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func c99IsDigit(c byte) bool { return c >= '0' && c <= '9' }

func c99FNV(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func c99Frag(s string) string {
	var b strings.Builder
	prev := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c99IsAlpha(c) || c99IsDigit(c) {
			b.WriteByte(c)
			prev = false
		} else if !prev {
			b.WriteByte('_')
			prev = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return fmt.Sprintf("x%x", c99FNV(s))
	}
	if c99IsDigit(out[0]) {
		out = "n" + out
	}
	return out
}

var c99Keywords = map[string]bool{
	"auto": true, "break": true, "case": true, "char": true, "const": true,
	"continue": true, "default": true, "do": true, "double": true, "else": true,
	"enum": true, "extern": true, "float": true, "for": true, "goto": true,
	"if": true, "inline": true, "int": true, "long": true, "register": true,
	"restrict": true, "return": true, "short": true, "signed": true, "sizeof": true,
	"static": true, "struct": true, "switch": true, "typedef": true, "union": true,
	"unsigned": true, "void": true, "volatile": true, "while": true,
	"bool": true, "true": true, "false": true, "NULL": true, "size_t": true,
	"class": true, "namespace": true, "new": true, "delete": true, "this": true,
	"template": true, "operator": true, "export": true, "and": true, "or": true,
	"not": true, "xor": true, "private": true, "public": true, "protected": true,
	"try": true, "catch": true, "throw": true, "using": true, "virtual": true,
}

func c99Field(name string, used map[string]bool) string {
	base := c99Frag(name)
	if c99Keywords[base] || strings.HasPrefix(base, "_") || strings.Contains(base, "__") {
		base += "_f"
	}
	cand := base
	for used[cand] {
		cand = fmt.Sprintf("%s_%x", base, c99FNV(name))
		if used[cand] {
			cand += "1"
		}
	}
	used[cand] = true
	return cand
}

type c99Variant struct {
	name       string
	cTag       string
	cUnion     string
	fields     []spec.FieldIR
	fieldNames []string
}

type c99Type struct {
	key        string
	cName      string
	decl       string
	nullary    bool
	fieldNames map[string]string
	variants   map[string]*c99Variant
	varOrder   []*c99Variant
	seqCap     uint64
}

type c99Emitter struct {
	mod       *spec.ModuleIR
	src       []byte
	prefix    string
	upPref    string
	srcDigest string
	seq       int

	types    map[string]spec.TypeDefIR
	records  map[string]spec.RecordDefIR
	choices  map[string]spec.ChoiceDefIR
	refrains map[string]spec.RefrainIR

	typeByKey  map[string]*c99Type
	typeOrder  []*c99Type
	usedGlobal map[string]bool
	fnExport   map[string]string
	fnImpl     map[string]string

	needStr      bool
	needBytes    bool
	needArithErr bool
	needRangeErr bool
	needUTF8     bool
	needASCII    bool
	needLine     bool
	needU128     bool
	needStrOps   bool
	valHelpers   map[string]string
	valDefs      bytes.Buffer
	eqHelpers    map[string]string
	eqDefs       bytes.Buffer
	firstDiag    *spec.Diag
}

func newC99Emitter(mod *spec.ModuleIR, src []byte, prefix string) *c99Emitter {
	dg := moduleSourceDigest(mod, src)
	if dg == "" {
		sum := sha256.Sum256(src)
		dg = hex.EncodeToString(sum[:])
	}
	e := &c99Emitter{
		mod:        mod,
		src:        src,
		prefix:     prefix,
		upPref:     strings.ToUpper(prefix),
		srcDigest:  dg,
		types:      make(map[string]spec.TypeDefIR, len(mod.Types)),
		records:    make(map[string]spec.RecordDefIR, len(mod.Records)),
		choices:    make(map[string]spec.ChoiceDefIR, len(mod.Choices)),
		refrains:   make(map[string]spec.RefrainIR, len(mod.Refrains)),
		typeByKey:  make(map[string]*c99Type),
		usedGlobal: make(map[string]bool),
		fnExport:   make(map[string]string),
		fnImpl:     make(map[string]string),
		valHelpers: make(map[string]string),
		eqHelpers:  make(map[string]string),
	}
	for _, t := range mod.Types {
		e.types[t.ID.Name] = t
	}
	for _, r := range mod.Records {
		e.records[r.ID.Name] = r
	}
	for _, c := range mod.Choices {
		e.choices[c.ID.Name] = c
	}
	for _, rf := range mod.Refrains {
		e.refrains[rf.Name] = rf
	}
	return e
}

func (e *c99Emitter) nextID() int { e.seq++; return e.seq }

func (e *c99Emitter) fail(sp spec.Span, format string, args ...any) {
	if e.firstDiag == nil {
		e.firstDiag = spec.NewDiag(spec.ErrTarget, sp, format, args...)
	}
}

func (e *c99Emitter) reserve(base, orig string) string {
	cand := base
	if e.usedGlobal[cand] {
		cand = fmt.Sprintf("%s_h%x", base, c99FNV(orig))
		for e.usedGlobal[cand] {
			cand = fmt.Sprintf("%s_%d", cand, e.nextID())
		}
	}
	e.usedGlobal[cand] = true
	return cand
}

func (e *c99Emitter) stType() string        { return e.prefix + "_status" }
func (e *c99Emitter) st(name string) string { return e.upPref + "_" + name }
func (e *c99Emitter) strType() string       { e.needStr = true; return e.prefix + "_str" }
func (e *c99Emitter) bytesType() string     { e.needBytes = true; return e.prefix + "_bytes" }

func (e *c99Emitter) unwrap(t spec.Type) spec.Type {
	for depth := 0; depth < 64 && t != nil; depth++ {
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		nom, ok := t.(*spec.TNominal)
		if !ok {
			return t
		}
		if td, ok := e.types[nom.ID.Name]; ok {
			if len(td.Params) > 0 {
				return t
			}
			t = td.Body
			continue
		}
		return t
	}
	return t
}

func (e *c99Emitter) isLineType(t spec.Type) bool {
	for depth := 0; depth < 64 && t != nil; depth++ {
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		nom, ok := t.(*spec.TNominal)
		if !ok {
			return false
		}
		if nom.ID.Name == "Line" {
			return true
		}
		td, ok := e.types[nom.ID.Name]
		if !ok || len(td.Params) > 0 {
			return false
		}
		t = td.Body
	}
	return false
}

func c99NullaryChoice(cd spec.ChoiceDefIR) bool {
	if len(cd.Variants) == 0 {
		return false
	}
	for _, v := range cd.Variants {
		if len(v.Fields) > 0 {
			return false
		}
	}
	return true
}

func c99NatConst(n spec.NatExpr) (uint64, bool) {
	v, ok := n.IsConst()
	if !ok || v == nil || !v.IsUint64() {
		return 0, false
	}
	return v.Uint64(), true
}

func (e *c99Emitter) isExported(ref spec.RefrainIR) bool {
	return ref.Export || ref.IsDecision
}

func (e *c99Emitter) admit() *spec.Diag {
	e.usedGlobal[e.prefix+"_status"] = true
	e.usedGlobal[e.prefix+"_str"] = true
	e.usedGlobal[e.prefix+"_bytes"] = true
	e.usedGlobal[e.prefix+"_ArithError"] = true
	e.usedGlobal[e.prefix+"_RangeError"] = true

	for _, td := range e.mod.Types {
		if len(td.Params) > 0 {
			return spec.NewDiag(spec.ErrTarget, td.Span, "c99 target does not support generic type %q", td.ID.Name)
		}
	}
	for _, cd := range e.mod.Choices {
		if len(cd.Params) > 0 || cd.IsGADT {
			return spec.NewDiag(spec.ErrTarget, cd.Span, "c99 target does not support generic or GADT choice %q", cd.ID.Name)
		}
		for _, v := range cd.Variants {
			if len(v.Exist) > 0 {
				return spec.NewDiag(spec.ErrTarget, v.Span, "c99 target does not support existential choice variant %s.%s", cd.ID.Name, v.Name)
			}
		}
	}
	for _, rd := range e.mod.Records {
		if len(rd.Params) > 0 {
			return spec.NewDiag(spec.ErrTarget, rd.Span, "c99 target does not support generic record %q", rd.ID.Name)
		}
	}
	for _, ref := range e.mod.Refrains {
		if len(ref.Params) > 0 {
			return spec.NewDiag(spec.ErrTarget, ref.Span, "c99 target does not support generic refrain %q", ref.Name)
		}
		if ref.Effects.Tail != "" {
			return spec.NewDiag(spec.ErrTarget, ref.Span, "c99 target does not support polymorphic effects on %q", ref.Name)
		}
		for _, eff := range ref.Effects.Items {
			if eff.Kind != spec.EffFail {
				return spec.NewDiag(spec.ErrTarget, ref.Span, "c99 target does not support effect %s on %q", eff.Kind, ref.Name)
			}
		}
		if ref.IsRecursive {
			return spec.NewDiag(spec.ErrTarget, ref.Span, "c99 target does not support recursive refrain %q", ref.Name)
		}
	}

	for _, cd := range e.mod.Choices {
		e.registerType(&spec.TNominal{ID: cd.ID}, cd.Span)
	}
	for _, rd := range e.mod.Records {
		e.registerType(&spec.TNominal{ID: rd.ID}, rd.Span)
	}
	for _, ref := range e.mod.Refrains {
		for _, a := range ref.Args {
			e.registerType(a.Type, a.Span)
		}
		e.registerType(ref.Ret, ref.Span)
		e.fnImpl[ref.Name] = fmt.Sprintf("f4_fn_%s_%d", c99Frag(ref.Name), e.nextID())
		if e.isExported(ref) {
			e.fnExport[ref.Name] = e.reserve(e.prefix+"_"+c99Frag(ref.Name), "fn:"+ref.Name)
		}
	}
	return e.firstDiag
}

func (e *c99Emitter) isUnit(t spec.Type) bool {
	u := e.unwrap(t)
	if u == nil {
		return true
	}
	switch x := u.(type) {
	case *spec.TPrim:
		return x.Kind == spec.PrimUnit || x.Kind == spec.PrimNever
	case *spec.TTuple:
		return len(x.Elems) == 0
	}
	return false
}

func (e *c99Emitter) isScalar(t spec.Type) bool {
	u := e.unwrap(t)
	if u == nil {
		return true
	}
	switch x := u.(type) {
	case *spec.TPrim, *spec.TQuantity, *spec.TFin:
		return true
	case *spec.TNominal:
		if x.ID.Name == "ArithError" || x.ID.Name == "RangeError" {
			return true
		}
		if cd, ok := e.choices[x.ID.Name]; ok {
			return c99NullaryChoice(cd)
		}
	}
	return false
}

func (e *c99Emitter) isUintBacked(t spec.Type) bool {
	switch x := e.unwrap(t).(type) {
	case *spec.TQuantity, *spec.TFin:
		return true
	case *spec.TPrim:
		return x.Kind == spec.PrimToken || x.Kind == spec.PrimGlyph
	}
	return false
}

func (e *c99Emitter) isStringBacked(t spec.Type) bool {
	if e.isLineType(t) {
		return true
	}
	if b, ok := e.unwrap(t).(*spec.TBytes); ok {
		return b.Kind == spec.BytesAscii || b.Kind == spec.BytesUtf8
	}
	return false
}

func (e *c99Emitter) isRawBytes(t spec.Type) bool {
	if b, ok := e.unwrap(t).(*spec.TBytes); ok {
		return b.Kind == spec.BytesRaw
	}
	return false
}

func (e *c99Emitter) typeKey(t spec.Type) string {
	u := e.unwrap(t)
	if u == nil {
		return "Unit"
	}
	switch x := u.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit, spec.PrimNever:
			return "Unit"
		case spec.PrimBool:
			return "Bool"
		default:
			return "U16"
		}
	case *spec.TQuantity, *spec.TFin:
		return "U64"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "Bytes"
		}
		return "Str"
	case *spec.TSeq:
		hi, _ := c99NatConst(x.High)
		return fmt.Sprintf("Seq[%s,%d]", e.typeKey(x.Elem), hi)
	case *spec.TOption:
		return "Opt[" + e.typeKey(x.Elem) + "]"
	case *spec.TResult:
		return "Res[" + e.typeKey(x.Ok) + "," + e.typeKey(x.Err) + "]"
	case *spec.TTuple:
		if len(x.Elems) == 0 {
			return "Unit"
		}
		ps := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			ps[i] = e.typeKey(el)
		}
		return "Tup[" + strings.Join(ps, ",") + "]"
	case *spec.TRecord:
		ps := make([]string, len(x.Fields))
		for i, f := range x.Fields {
			ps[i] = f.Name + ":" + e.typeKey(f.Type)
		}
		return "Rec{" + strings.Join(ps, ",") + "}"
	case *spec.TNominal:
		if x.ID.Name == "Line" {
			return "Str"
		}
		if x.ID.Name == "ArithError" || x.ID.Name == "RangeError" {
			return x.ID.Name
		}
		return "Nom:" + x.ID.Name
	default:
		return u.String()
	}
}

func (e *c99Emitter) registerRecordStruct(key, baseName string, fields []spec.FieldIR, depth int) *c99Type {
	if ti, ok := e.typeByKey[key]; ok {
		return ti
	}
	for _, f := range fields {
		e.registerTypeDepth(f.Type, f.Span, depth+1)
	}
	cName := e.reserve(baseName, key)
	fn := make(map[string]string, len(fields))
	used := make(map[string]bool)
	var b strings.Builder
	fmt.Fprintf(&b, "typedef struct %s {\n", cName)
	if len(fields) == 0 {
		b.WriteString("    uint8_t unit_val;\n")
	} else {
		for _, f := range fields {
			cf := c99Field(f.Name, used)
			fn[f.Name] = cf
			fmt.Fprintf(&b, "    %s %s;\n", e.cType(f.Type), cf)
		}
	}
	fmt.Fprintf(&b, "} %s;\n", cName)
	ti := &c99Type{key: key, cName: cName, decl: b.String(), fieldNames: fn}
	e.typeByKey[key] = ti
	e.typeOrder = append(e.typeOrder, ti)
	return ti
}

func (e *c99Emitter) registerType(t spec.Type, sp spec.Span) *c99Type {
	return e.registerTypeDepth(t, sp, 0)
}

func (e *c99Emitter) registerTypeDepth(t spec.Type, sp spec.Span, depth int) *c99Type {
	if t == nil {
		return nil
	}
	if depth > 64 {
		e.fail(sp, "c99 target exceeded maximum type nesting depth")
		return nil
	}
	u := e.unwrap(t)
	if u == nil {
		return nil
	}
	switch x := u.(type) {
	case *spec.TPrim, *spec.TQuantity, *spec.TFin:
		return nil
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			e.needBytes = true
		} else {
			e.needStr = true
		}
		return nil
	case *spec.TSeq:
		hi, ok := c99NatConst(x.High)
		if !ok || hi > c99MaxSeqCap {
			e.fail(sp, "c99 target requires Seq with constant max <= %d, got %s", c99MaxSeqCap, x)
			return nil
		}
		key := e.typeKey(x)
		if ti, ok := e.typeByKey[key]; ok {
			return ti
		}
		e.registerTypeDepth(x.Elem, sp, depth+1)
		cName := e.reserve(fmt.Sprintf("%s_seq_%d", e.prefix, len(e.typeOrder)+1), key)
		arrCap := hi
		if arrCap == 0 {
			arrCap = 1
		}
		decl := fmt.Sprintf("typedef struct %s {\n    size_t len;\n    %s data[%d];\n} %s;\n", cName, e.cType(x.Elem), arrCap, cName)
		ti := &c99Type{key: key, cName: cName, decl: decl, seqCap: hi}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case *spec.TOption:
		key := e.typeKey(x)
		if ti, ok := e.typeByKey[key]; ok {
			return ti
		}
		e.registerTypeDepth(x.Elem, sp, depth+1)
		cName := e.reserve(fmt.Sprintf("%s_opt_%d", e.prefix, len(e.typeOrder)+1), key)
		decl := fmt.Sprintf("typedef struct %s {\n    bool is_some;\n    %s value;\n} %s;\n", cName, e.cType(x.Elem), cName)
		ti := &c99Type{key: key, cName: cName, decl: decl}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case *spec.TResult:
		key := e.typeKey(x)
		if ti, ok := e.typeByKey[key]; ok {
			return ti
		}
		e.registerTypeDepth(x.Ok, sp, depth+1)
		e.registerTypeDepth(x.Err, sp, depth+1)
		cName := e.reserve(fmt.Sprintf("%s_res_%d", e.prefix, len(e.typeOrder)+1), key)
		decl := fmt.Sprintf("typedef struct %s {\n    bool is_ok;\n    union {\n        %s ok;\n        %s err;\n    } data;\n} %s;\n", cName, e.cType(x.Ok), e.cType(x.Err), cName)
		ti := &c99Type{key: key, cName: cName, decl: decl}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case *spec.TTuple:
		if len(x.Elems) == 0 {
			return nil
		}
		key := e.typeKey(x)
		if ti, ok := e.typeByKey[key]; ok {
			return ti
		}
		for _, el := range x.Elems {
			e.registerTypeDepth(el, sp, depth+1)
		}
		cName := e.reserve(fmt.Sprintf("%s_tup_%d", e.prefix, len(e.typeOrder)+1), key)
		var b strings.Builder
		fmt.Fprintf(&b, "typedef struct %s {\n", cName)
		for i, el := range x.Elems {
			fmt.Fprintf(&b, "    %s f%d;\n", e.cType(el), i)
		}
		fmt.Fprintf(&b, "} %s;\n", cName)
		ti := &c99Type{key: key, cName: cName, decl: b.String()}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case *spec.TRecord:
		if x.Tail != "" || x.TailID > 0 {
			e.fail(sp, "c99 target does not support open row record %s", x)
			return nil
		}
		fields := make([]spec.FieldIR, len(x.Fields))
		for i, f := range x.Fields {
			fields[i] = spec.FieldIR{Name: f.Name, Type: f.Type, Span: sp}
		}
		return e.registerRecordStruct(e.typeKey(x), fmt.Sprintf("%s_rec_%d", e.prefix, len(e.typeOrder)+1), fields, depth)
	case *spec.TNominal:
		if x.ID.Name == "Line" {
			e.needStr = true
			return nil
		}
		if x.ID.Name == "ArithError" {
			e.needArithErr = true
			return nil
		}
		if x.ID.Name == "RangeError" {
			e.needRangeErr = true
			return nil
		}
		if rd, ok := e.records[x.ID.Name]; ok {
			return e.registerRecordStruct("Nom:"+rd.ID.Name, e.prefix+"_"+c99Frag(rd.ID.Name), rd.Fields, depth)
		}
		if cd, ok := e.choices[x.ID.Name]; ok {
			key := "Nom:" + cd.ID.Name
			if ti, ok := e.typeByKey[key]; ok {
				return ti
			}
			for _, v := range cd.Variants {
				for _, f := range v.Fields {
					e.registerTypeDepth(f.Type, f.Span, depth+1)
				}
			}
			cName := e.reserve(e.prefix+"_"+c99Frag(cd.ID.Name), key)
			nullary := c99NullaryChoice(cd)
			tagEnum := cName
			if !nullary {
				tagEnum = e.reserve(cName+"_tag", key+":tag")
			}
			inv := e.reserve(cName+"_INVALID", key+":inv")
			var b strings.Builder
			fmt.Fprintf(&b, "typedef enum %s {\n    %s = 0", tagEnum, inv)
			vMap := make(map[string]*c99Variant, len(cd.Variants))
			vOrd := make([]*c99Variant, 0, len(cd.Variants))
			usedU := make(map[string]bool)
			for i, v := range cd.Variants {
				cTag := e.reserve(cName+"_"+c99Frag(v.Name), key+":"+v.Name)
				fmt.Fprintf(&b, ",\n    %s = %d", cTag, i+1)
				cv := &c99Variant{name: v.Name, cTag: cTag, fields: v.Fields}
				if len(v.Fields) > 0 {
					cv.cUnion = c99Field(v.Name, usedU)
					cv.fieldNames = make([]string, len(v.Fields))
					usedF := make(map[string]bool)
					for fi, f := range v.Fields {
						nm := f.Name
						if nm == "" {
							nm = fmt.Sprintf("f%d", fi)
						}
						cv.fieldNames[fi] = c99Field(nm, usedF)
					}
				}
				vMap[v.Name] = cv
				vOrd = append(vOrd, cv)
			}
			fmt.Fprintf(&b, "\n} %s;\n", tagEnum)
			if !nullary {
				fmt.Fprintf(&b, "typedef struct %s {\n    %s tag;\n    union {\n", cName, tagEnum)
				for _, cv := range vOrd {
					if len(cv.fields) == 0 {
						continue
					}
					b.WriteString("        struct {\n")
					for fi, f := range cv.fields {
						fmt.Fprintf(&b, "            %s %s;\n", e.cType(f.Type), cv.fieldNames[fi])
					}
					fmt.Fprintf(&b, "        } %s;\n", cv.cUnion)
				}
				fmt.Fprintf(&b, "    } data;\n} %s;\n", cName)
			}
			ti := &c99Type{key: key, cName: cName, decl: b.String(), nullary: nullary, variants: vMap, varOrder: vOrd}
			e.typeByKey[key] = ti
			e.typeOrder = append(e.typeOrder, ti)
			return ti
		}
		e.fail(sp, "c99 target does not support nominal type %q", x.ID.Name)
		return nil
	default:
		e.fail(sp, "c99 target does not support type %s", u)
		return nil
	}
}

func (e *c99Emitter) cType(t spec.Type) string {
	u := e.unwrap(t)
	if u == nil {
		return "uint8_t"
	}
	switch x := u.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimBool:
			return "bool"
		case spec.PrimToken, spec.PrimGlyph:
			return "uint16_t"
		default:
			return "uint8_t"
		}
	case *spec.TQuantity, *spec.TFin:
		return "uint64_t"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return e.bytesType()
		}
		return e.strType()
	case *spec.TNominal:
		if x.ID.Name == "Line" {
			return e.strType()
		}
		if x.ID.Name == "ArithError" {
			e.needArithErr = true
			return e.prefix + "_ArithError"
		}
		if x.ID.Name == "RangeError" {
			e.needRangeErr = true
			return e.prefix + "_RangeError"
		}
	}
	if ti := e.registerType(u, spec.Span{}); ti != nil {
		return ti.cName
	}
	return "uint8_t"
}

func (e *c99Emitter) zeroInit(name string, t spec.Type, ind string, out *bytes.Buffer) {
	u := e.unwrap(t)
	if p, ok := u.(*spec.TPrim); ok && p.Kind == spec.PrimBool {
		fmt.Fprintf(out, "%s%s = false;\n", ind, name)
		return
	}
	if e.isScalar(t) {
		fmt.Fprintf(out, "%s%s = (%s)0;\n", ind, name, e.cType(t))
		return
	}
	fmt.Fprintf(out, "%sf4_zero(&%s, sizeof(%s));\n", ind, name, name)
}

func (e *c99Emitter) ensureValidate(t spec.Type) string {
	isLine := e.isLineType(t)
	u := e.unwrap(t)
	if u == nil {
		return ""
	}
	var key string
	switch x := u.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimGlyph && x.Alphabet > 0 {
			key = fmt.Sprintf("Glyph:%d", x.Alphabet)
		} else {
			return ""
		}
	case *spec.TQuantity:
		lo, lok := c99NatConst(x.Low)
		hi, hok := c99NatConst(x.High)
		if !lok && !hok {
			return ""
		}
		if lok && hok && lo == 0 && hi == math.MaxUint64 {
			return ""
		}
		key = fmt.Sprintf("Qty:%v:%d:%v:%d", lok, lo, hok, hi)
	case *spec.TFin:
		n, ok := c99NatConst(x.N)
		if !ok {
			return ""
		}
		key = fmt.Sprintf("Fin:%d", n)
	case *spec.TBytes:
		lo, lok := c99NatConst(x.Low)
		hi, hok := c99NatConst(x.High)
		key = fmt.Sprintf("Bytes:%d:%v:%v:%d:%v:%d", x.Kind, isLine, lok, lo, hok, hi)
	case *spec.TSeq:
		lo, lok := c99NatConst(x.Low)
		hi, hok := c99NatConst(x.High)
		key = fmt.Sprintf("Seq:%s:%v:%d:%v:%d:%s", e.typeKey(x), lok, lo, hok, hi, e.ensureValidate(x.Elem))
	case *spec.TOption:
		ef := e.ensureValidate(x.Elem)
		if ef == "" {
			return ""
		}
		key = "Opt:" + e.typeKey(x) + ":" + ef
	case *spec.TResult:
		okF, errF := e.ensureValidate(x.Ok), e.ensureValidate(x.Err)
		if okF == "" && errF == "" {
			return ""
		}
		key = "Res:" + e.typeKey(x) + ":" + okF + ":" + errF
	case *spec.TTuple:
		var ps []string
		any := false
		for _, el := range x.Elems {
			ef := e.ensureValidate(el)
			if ef != "" {
				any = true
			}
			ps = append(ps, ef)
		}
		if !any {
			return ""
		}
		key = "Tup:" + e.typeKey(x) + ":" + strings.Join(ps, ",")
	case *spec.TRecord:
		var ps []string
		any := false
		for _, f := range x.Fields {
			ef := e.ensureValidate(f.Type)
			if ef != "" {
				any = true
			}
			ps = append(ps, ef)
		}
		if !any {
			return ""
		}
		key = "Rec:" + e.typeKey(x) + ":" + strings.Join(ps, ",")
	case *spec.TNominal:
		if x.ID.Name == "Line" {
			key = "Line"
		} else if x.ID.Name == "ArithError" || x.ID.Name == "RangeError" {
			key = x.ID.Name
		} else if rd, ok := e.records[x.ID.Name]; ok {
			var ps []string
			any := false
			for _, f := range rd.Fields {
				ef := e.ensureValidate(f.Type)
				if ef != "" {
					any = true
				}
				ps = append(ps, ef)
			}
			if !any {
				return ""
			}
			key = "NomRec:" + rd.ID.Name + ":" + strings.Join(ps, ",")
		} else if _, ok := e.choices[x.ID.Name]; ok {
			key = "NomCh:" + x.ID.Name
		} else {
			return ""
		}
	default:
		return ""
	}
	if fn, ok := e.valHelpers[key]; ok {
		return fn
	}
	fn := fmt.Sprintf("f4_val_%d", e.nextID())
	e.valHelpers[key] = fn
	ct := e.cType(t)
	st := e.stType()
	okC := e.st("OK")
	var b bytes.Buffer
	fmt.Fprintf(&b, "static inline %s %s(%s v) {\n", st, fn, ct)
	switch x := u.(type) {
	case *spec.TPrim:
		fmt.Fprintf(&b, "    if (v >= %du) { return %s; }\n", x.Alphabet, e.st("ERR_BOUNDS"))
	case *spec.TQuantity:
		if lo, lok := c99NatConst(x.Low); lok && lo > 0 {
			fmt.Fprintf(&b, "    if (v < UINT64_C(%d)) { return %s; }\n", lo, e.st("ERR_BOUNDS"))
		}
		if hi, hok := c99NatConst(x.High); hok && hi < math.MaxUint64 {
			fmt.Fprintf(&b, "    if (v > UINT64_C(%d)) { return %s; }\n", hi, e.st("ERR_BOUNDS"))
		}
	case *spec.TFin:
		n, _ := c99NatConst(x.N)
		fmt.Fprintf(&b, "    if (v >= UINT64_C(%d)) { return %s; }\n", n, e.st("ERR_BOUNDS"))
	case *spec.TBytes:
		fmt.Fprintf(&b, "    if (v.len > 0 && v.data == NULL) { return %s; }\n", e.st("ERR_INVALID_ARG"))
		if lo, lok := c99NatConst(x.Low); lok && lo > 0 {
			fmt.Fprintf(&b, "    if (v.len < (size_t)UINT64_C(%d)) { return %s; }\n", lo, e.st("ERR_BOUNDS"))
		}
		if hi, hok := c99NatConst(x.High); hok {
			fmt.Fprintf(&b, "    if (v.len > (size_t)UINT64_C(%d)) { return %s; }\n", hi, e.st("ERR_BOUNDS"))
		}
		if isLine {
			e.needLine = true
			fmt.Fprintf(&b, "    if (!f4_line_valid(v.data, v.len)) { return %s; }\n", e.st("ERR_INVALID_LINE"))
		} else if x.Kind == spec.BytesAscii {
			e.needASCII = true
			fmt.Fprintf(&b, "    if (!f4_ascii_valid(v.data, v.len)) { return %s; }\n", e.st("ERR_INVALID_ASCII"))
		} else if x.Kind == spec.BytesUtf8 {
			e.needUTF8 = true
			fmt.Fprintf(&b, "    if (!f4_utf8_valid((const unsigned char *)v.data, v.len)) { return %s; }\n", e.st("ERR_INVALID_UTF8"))
		}
	case *spec.TSeq:
		if lo, lok := c99NatConst(x.Low); lok && lo > 0 {
			fmt.Fprintf(&b, "    if (v.len < (size_t)UINT64_C(%d)) { return %s; }\n", lo, e.st("ERR_BOUNDS"))
		}
		if hi, hok := c99NatConst(x.High); hok {
			fmt.Fprintf(&b, "    if (v.len > (size_t)UINT64_C(%d)) { return %s; }\n", hi, e.st("ERR_BOUNDS"))
		}
		if ef := e.ensureValidate(x.Elem); ef != "" {
			fmt.Fprintf(&b, "    { size_t i; for (i = 0; i < v.len; i++) { %s s = %s(v.data[i]); if (s != %s) { return s; } } }\n", st, ef, okC)
		}
	case *spec.TOption:
		ef := e.ensureValidate(x.Elem)
		fmt.Fprintf(&b, "    if (v.is_some) { return %s(v.value); }\n", ef)
	case *spec.TResult:
		if okF := e.ensureValidate(x.Ok); okF != "" {
			fmt.Fprintf(&b, "    if (v.is_ok) { return %s(v.data.ok); }\n", okF)
		}
		if errF := e.ensureValidate(x.Err); errF != "" {
			fmt.Fprintf(&b, "    if (!v.is_ok) { return %s(v.data.err); }\n", errF)
		}
	case *spec.TTuple:
		for i, el := range x.Elems {
			if ef := e.ensureValidate(el); ef != "" {
				fmt.Fprintf(&b, "    { %s s = %s(v.f%d); if (s != %s) { return s; } }\n", st, ef, i, okC)
			}
		}
	case *spec.TRecord:
		ti := e.registerType(x, spec.Span{})
		for _, f := range x.Fields {
			if ef := e.ensureValidate(f.Type); ef != "" {
				fmt.Fprintf(&b, "    { %s s = %s(v.%s); if (s != %s) { return s; } }\n", st, ef, ti.fieldNames[f.Name], okC)
			}
		}
	case *spec.TNominal:
		if x.ID.Name == "Line" {
			e.needLine = true
			fmt.Fprintf(&b, "    if (v.len < 1 || v.len > 1024 || v.data == NULL || !f4_line_valid(v.data, v.len)) { return %s; }\n", e.st("ERR_INVALID_LINE"))
		} else if x.ID.Name == "ArithError" || x.ID.Name == "RangeError" {
			fmt.Fprintf(&b, "    if ((int)v < 1 || (int)v > 4) { return %s; }\n", e.st("ERR_INVALID_ARG"))
		} else if rd, ok := e.records[x.ID.Name]; ok {
			ti := e.registerType(x, spec.Span{})
			for _, f := range rd.Fields {
				if ef := e.ensureValidate(f.Type); ef != "" {
					fmt.Fprintf(&b, "    { %s s = %s(v.%s); if (s != %s) { return s; } }\n", st, ef, ti.fieldNames[f.Name], okC)
				}
			}
		} else if _, ok := e.choices[x.ID.Name]; ok {
			ti := e.registerType(x, spec.Span{})
			if ti.nullary {
				fmt.Fprintf(&b, "    if ((int)v < 1 || (int)v > %d) { return %s; }\n", len(ti.varOrder), e.st("ERR_INVALID_ARG"))
			} else {
				b.WriteString("    switch (v.tag) {\n")
				for _, cv := range ti.varOrder {
					fmt.Fprintf(&b, "    case %s:\n", cv.cTag)
					for fi, f := range cv.fields {
						if ef := e.ensureValidate(f.Type); ef != "" {
							fmt.Fprintf(&b, "        { %s s = %s(v.data.%s.%s); if (s != %s) { return s; } }\n",
								st, ef, cv.cUnion, cv.fieldNames[fi], okC)
						}
					}
					fmt.Fprintf(&b, "        return %s;\n", okC)
				}
				fmt.Fprintf(&b, "    default: return %s;\n    }\n", e.st("ERR_INVALID_ARG"))
			}
		}
	}
	fmt.Fprintf(&b, "    return %s;\n}\n\n", okC)
	e.valDefs.Write(b.Bytes())
	return fn
}

func (e *c99Emitter) ensureEq(t spec.Type) string {
	key := e.typeKey(t)
	if fn, ok := e.eqHelpers[key]; ok {
		return fn
	}
	fn := fmt.Sprintf("f4_eq_%d", e.nextID())
	e.eqHelpers[key] = fn
	u := e.unwrap(t)
	ct := e.cType(t)
	var b bytes.Buffer
	fmt.Fprintf(&b, "static inline bool %s(%s a, %s b) {\n", fn, ct, ct)
	switch x := u.(type) {
	case *spec.TSeq:
		ef := e.ensureEq(x.Elem)
		fmt.Fprintf(&b, "    size_t i;\n    if (a.len != b.len) { return false; }\n    for (i = 0; i < a.len; i++) { if (!%s(a.data[i], b.data[i])) { return false; } }\n    return true;\n", ef)
	case *spec.TOption:
		fmt.Fprintf(&b, "    if (a.is_some != b.is_some) { return false; }\n    if (!a.is_some) { return true; }\n    return %s(a.value, b.value);\n", e.ensureEq(x.Elem))
	case *spec.TResult:
		fmt.Fprintf(&b, "    if (a.is_ok != b.is_ok) { return false; }\n    return a.is_ok ? %s(a.data.ok, b.data.ok) : %s(a.data.err, b.data.err);\n", e.ensureEq(x.Ok), e.ensureEq(x.Err))
	case *spec.TTuple:
		for i, el := range x.Elems {
			fmt.Fprintf(&b, "    if (!%s(a.f%d, b.f%d)) { return false; }\n", e.ensureEq(el), i, i)
		}
		b.WriteString("    return true;\n")
	case *spec.TRecord:
		ti := e.registerType(x, spec.Span{})
		if len(x.Fields) == 0 {
			b.WriteString("    (void)a; (void)b;\n")
		}
		for _, f := range x.Fields {
			cf := ti.fieldNames[f.Name]
			fmt.Fprintf(&b, "    if (!%s(a.%s, b.%s)) { return false; }\n", e.ensureEq(f.Type), cf, cf)
		}
		b.WriteString("    return true;\n")
	case *spec.TNominal:
		if rd, ok := e.records[x.ID.Name]; ok {
			ti := e.registerType(x, spec.Span{})
			if len(rd.Fields) == 0 {
				b.WriteString("    (void)a; (void)b;\n")
			}
			for _, f := range rd.Fields {
				cf := ti.fieldNames[f.Name]
				fmt.Fprintf(&b, "    if (!%s(a.%s, b.%s)) { return false; }\n", e.ensureEq(f.Type), cf, cf)
			}
			b.WriteString("    return true;\n")
		} else if _, ok := e.choices[x.ID.Name]; ok {
			ti := e.registerType(x, spec.Span{})
			if ti.nullary {
				b.WriteString("    return a == b;\n")
			} else {
				b.WriteString("    if (a.tag != b.tag) { return false; }\n    switch (a.tag) {\n")
				for _, cv := range ti.varOrder {
					fmt.Fprintf(&b, "    case %s:\n", cv.cTag)
					for fi, f := range cv.fields {
						cf := cv.fieldNames[fi]
						fmt.Fprintf(&b, "        if (!%s(a.data.%s.%s, b.data.%s.%s)) { return false; }\n",
							e.ensureEq(f.Type), cv.cUnion, cf, cv.cUnion, cf)
					}
					b.WriteString("        return true;\n")
				}
				b.WriteString("    default: return true;\n    }\n")
			}
		} else {
			b.WriteString("    return f4_mem_eq(a.data, a.len, b.data, b.len);\n")
		}
	default:
		if e.isStringBacked(u) || e.isRawBytes(u) {
			b.WriteString("    return f4_mem_eq(a.data, a.len, b.data, b.len);\n")
		} else {
			b.WriteString("    return a == b;\n")
		}
	}
	b.WriteString("}\n\n")
	e.eqDefs.Write(b.Bytes())
	return fn
}

type c99Fn struct {
	em       *c99Emitter
	ref      spec.RefrainIR
	hasRet   bool
	body     bytes.Buffer
	locals   map[string]string
	usedDone bool
	breaks   []string
	labels   []string
	usedBrk  []bool
}

func (f *c99Fn) tmp(t spec.Type, ind string) string {
	nm := fmt.Sprintf("t_%d", f.em.nextID())
	fmt.Fprintf(&f.body, "%s%s %s;\n", ind, f.em.cType(t), nm)
	f.em.zeroInit(nm, t, ind, &f.body)
	fmt.Fprintf(&f.body, "%s(void)%s;\n", ind, nm)
	return nm
}

func (f *c99Fn) retErr(st, ind string) {
	f.usedDone = true
	fmt.Fprintf(&f.body, "%sf4_st = %s; goto f4_done;\n", ind, st)
}

func (f *c99Fn) check(expr, ind string) {
	f.usedDone = true
	fmt.Fprintf(&f.body, "%s{ %s f4_cs = %s; if (f4_cs != %s) { f4_st = f4_cs; goto f4_done; } }\n",
		ind, f.em.stType(), expr, f.em.st("OK"))
}

func (f *c99Fn) assign(dst string, dstT spec.Type, src string, srcT spec.Type, ind string) {
	du := f.em.unwrap(dstT)
	su := f.em.unwrap(srcT)
	if ds, ok := du.(*spec.TSeq); ok {
		if ss, ok := su.(*spec.TSeq); ok {
			dhi, _ := c99NatConst(ds.High)
			shi, _ := c99NatConst(ss.High)
			if dhi != shi {
				fmt.Fprintf(&f.body, "%sif (%s.len > (size_t)UINT64_C(%d)) { ", ind, src, dhi)
				f.retErr(f.em.st("ERR_BOUNDS"), "")
				fmt.Fprintf(&f.body, "%s}\n%s%s.len = %s.len;\n", ind, ind, dst, src)
				ix := fmt.Sprintf("i_%d", f.em.nextID())
				fmt.Fprintf(&f.body, "%s{ size_t %s; for (%s = 0; %s < %s.len; %s++) {\n", ind, ix, ix, ix, src, ix)
				f.assign(fmt.Sprintf("%s.data[%s]", dst, ix), ds.Elem, fmt.Sprintf("%s.data[%s]", src, ix), ss.Elem, ind+"    ")
				fmt.Fprintf(&f.body, "%s} }\n", ind)
				return
			}
		}
	}
	if f.em.isRawBytes(dstT) && f.em.isStringBacked(srcT) {
		fmt.Fprintf(&f.body, "%s%s.data = (const uint8_t *)%s.data;\n%s%s.len = %s.len;\n", ind, dst, src, ind, dst, src)
		return
	}
	if f.em.isStringBacked(dstT) && f.em.isRawBytes(srcT) {
		fmt.Fprintf(&f.body, "%s%s.data = (const char *)%s.data;\n%s%s.len = %s.len;\n", ind, dst, src, ind, dst, src)
		return
	}
	if f.em.isUintBacked(dstT) && f.em.isUintBacked(srcT) && f.em.cType(dstT) != f.em.cType(srcT) {
		fmt.Fprintf(&f.body, "%s%s = (%s)(%s);\n", ind, dst, f.em.cType(dstT), src)
		return
	}
	fmt.Fprintf(&f.body, "%s%s = %s;\n", ind, dst, src)
}

func (f *c99Fn) emitExpr(ex spec.ExprIR, ind string) (string, bool) {
	if ex == nil {
		return "0", false
	}
	f.em.registerType(ex.IRType(), ex.IRSpan())
	switch x := ex.(type) {
	case *spec.IRConst:
		switch x.Kind {
		case spec.ConstUnit:
			return "0", false
		case spec.ConstBool:
			if x.Bool {
				return "true", false
			}
			return "false", false
		case spec.ConstInt:
			return fmt.Sprintf("((%s)UINT64_C(%d))", f.em.cType(x.Type), x.Uint), false
		case spec.ConstString:
			sv := f.tmp(&spec.TBytes{Kind: spec.BytesUtf8}, ind)
			fmt.Fprintf(&f.body, "%s%s.data = %s;\n%s%s.len = (size_t)%d;\n", ind, sv, c99Quote(x.Str), ind, sv, len(x.Str))
			return sv, false
		case spec.ConstBytes:
			bv := f.tmp(&spec.TBytes{Kind: spec.BytesRaw}, ind)
			if len(x.Bytes) == 0 {
				return bv, false
			}
			arr := fmt.Sprintf("f4_b_%d", f.em.nextID())
			fmt.Fprintf(&f.body, "%sstatic const uint8_t %s[%d] = {", ind, arr, len(x.Bytes))
			for i, by := range x.Bytes {
				if i > 0 {
					f.body.WriteString(", ")
				}
				fmt.Fprintf(&f.body, "%du", by)
			}
			f.body.WriteString("};\n")
			fmt.Fprintf(&f.body, "%s%s.data = %s;\n%s%s.len = (size_t)%d;\n", ind, bv, arr, ind, bv, len(x.Bytes))
			return bv, false
		default:
			f.em.fail(x.Span, "c99 target does not support constant kind %d", x.Kind)
			return "0", false
		}
	case *spec.IRVar:
		return f.lookup(x.Name, x.Span), false
	case *spec.IRMove:
		return f.lookup(x.Name, x.Span), false
	case *spec.IRCopy:
		return f.lookup(x.Name, x.Span), false
	case *spec.IRDrop:
		return "0", false
	case *spec.IRReturn:
		f.usedDone = true
		if x.Value != nil {
			vv, ex := f.emitExpr(x.Value, ind)
			if ex {
				return "", true
			}
			if f.hasRet {
				f.assign("f4_ret", f.ref.Ret, vv, x.Value.IRType(), ind)
			}
		}
		fmt.Fprintf(&f.body, "%sf4_st = %s; goto f4_done;\n", ind, f.em.st("OK"))
		return "", true
	case *spec.IRFail:
		f.retErr(f.em.st("ERR_FAIL"), ind)
		return "", true
	case *spec.IRAbort:
		f.retErr(f.em.st("ERR_FAIL"), ind)
		return "", true
	case *spec.IRLet:
		vv, ex := f.emitExpr(x.Value, ind)
		if ex {
			return "", true
		}
		bt := x.BindTy
		if bt == nil && x.Value != nil {
			bt = x.Value.IRType()
		}
		f.em.registerType(bt, x.Span)
		cv := fmt.Sprintf("v_%s_%d", c99Frag(x.Name), f.em.nextID())
		fmt.Fprintf(&f.body, "%s%s %s;\n", ind, f.em.cType(bt), cv)
		f.assign(cv, bt, vv, exprTy(x.Value), ind)
		fmt.Fprintf(&f.body, "%s(void)%s;\n", ind, cv)
		prev, had := f.locals[x.Name]
		f.locals[x.Name] = cv
		res, bEx := f.emitExpr(x.Body, ind)
		if had {
			f.locals[x.Name] = prev
		} else {
			delete(f.locals, x.Name)
		}
		return res, bEx
	case *spec.IRSeq:
		last := "0"
		for _, s := range x.Steps {
			v, ex := f.emitExpr(s, ind)
			if ex {
				return "", true
			}
			last = v
		}
		return last, false
	case *spec.IRTuple:
		if len(x.Elems) == 0 {
			return "0", false
		}
		tt, ok := f.em.unwrap(x.Type).(*spec.TTuple)
		if !ok {
			elems := make([]spec.Type, len(x.Elems))
			for i, el := range x.Elems {
				elems[i] = el.IRType()
			}
			tt = &spec.TTuple{Elems: elems}
		}
		tv := f.tmp(tt, ind)
		for i, el := range x.Elems {
			ev, ex := f.emitExpr(el, ind)
			if ex {
				return "", true
			}
			f.assign(fmt.Sprintf("%s.f%d", tv, i), tt.Elems[i], ev, el.IRType(), ind)
		}
		return tv, false
	case *spec.IRList:
		st, ok := f.em.unwrap(x.Type).(*spec.TSeq)
		if !ok {
			f.em.fail(x.Span, "c99 target requires Seq type on list literal")
			return "0", false
		}
		hi, _ := c99NatConst(st.High)
		if uint64(len(x.Elems)) > hi {
			f.retErr(f.em.st("ERR_BOUNDS"), ind)
			return "", true
		}
		sv := f.tmp(st, ind)
		for i, el := range x.Elems {
			ev, ex := f.emitExpr(el, ind)
			if ex {
				return "", true
			}
			f.assign(fmt.Sprintf("%s.data[%d]", sv, i), st.Elem, ev, el.IRType(), ind)
		}
		fmt.Fprintf(&f.body, "%s%s.len = (size_t)%d;\n", ind, sv, len(x.Elems))
		return sv, false
	case *spec.IRRecord:
		ti := f.em.registerType(x.Type, x.Span)
		if ti == nil {
			f.em.fail(x.Span, "c99 target missing record type for literal")
			return "0", false
		}
		rv := f.tmp(x.Type, ind)
		ftMap := make(map[string]spec.Type)
		if x.Nominal != nil {
			if rd, ok := f.em.records[x.Nominal.Name]; ok {
				for _, fld := range rd.Fields {
					ftMap[fld.Name] = fld.Type
				}
			}
		} else if sr, ok := f.em.unwrap(x.Type).(*spec.TRecord); ok {
			for _, fld := range sr.Fields {
				ftMap[fld.Name] = fld.Type
			}
		}
		for _, fv := range x.Fields {
			ev, ex := f.emitExpr(fv.Value, ind)
			if ex {
				return "", true
			}
			ft := ftMap[fv.Name]
			f.assign(fmt.Sprintf("%s.%s", rv, ti.fieldNames[fv.Name]), ft, ev, exprTy(fv.Value), ind)
		}
		return rv, false
	case *spec.IRField:
		tv, ex := f.emitExpr(x.Target, ind)
		if ex {
			return "", true
		}
		tu := f.em.unwrap(exprTy(x.Target))
		if _, ok := tu.(*spec.TTuple); ok {
			if idx, err := strconv.Atoi(x.Field); err == nil {
				return fmt.Sprintf("%s.f%d", tv, idx), false
			}
		}
		ti := f.em.registerType(tu, x.Span)
		if ti == nil || ti.fieldNames == nil {
			f.em.fail(x.Span, "c99 target cannot project field %q", x.Field)
			return "0", false
		}
		return fmt.Sprintf("%s.%s", tv, ti.fieldNames[x.Field]), false
	case *spec.IRCtor:
		return f.emitCtor(x, ind)
	case *spec.IRIf:
		cv, ex := f.emitExpr(x.Cond, ind)
		if ex {
			return "", true
		}
		unit := f.em.isUnit(x.Type)
		var out string
		if !unit {
			out = f.tmp(x.Type, ind)
		}
		fmt.Fprintf(&f.body, "%sif (%s) {\n", ind, cv)
		tv, tEx := f.emitExpr(x.Then, ind+"    ")
		if !tEx && !unit {
			f.assign(out, x.Type, tv, exprTy(x.Then), ind+"    ")
		}
		fmt.Fprintf(&f.body, "%s} else {\n", ind)
		ev, eEx := f.emitExpr(x.Else, ind+"    ")
		if !eEx && !unit {
			f.assign(out, x.Type, ev, exprTy(x.Else), ind+"    ")
		}
		fmt.Fprintf(&f.body, "%s}\n", ind)
		if tEx && eEx {
			return "", true
		}
		if unit {
			return "0", false
		}
		return out, false
	case *spec.IRCase:
		return f.emitCase(x, ind)
	case *spec.IRPrim:
		return f.emitPrim(x, ind)
	case *spec.IRApply:
		if x.Callee != nil {
			f.em.fail(x.Span, "c99 target does not support indirect closure calls")
			return "0", false
		}
		callee, ok := f.em.refrains[x.FnName]
		if !ok {
			f.em.fail(x.Span, "c99 target cannot call unknown refrain %q", x.FnName)
			return "0", false
		}
		args := make([]string, len(x.Args))
		for i, a := range x.Args {
			av, ex := f.emitExpr(a, ind)
			if ex {
				return "", true
			}
			if i < len(callee.Args) && f.em.cType(callee.Args[i].Type) != f.em.cType(exprTy(a)) {
				tv := f.tmp(callee.Args[i].Type, ind)
				f.assign(tv, callee.Args[i].Type, av, exprTy(a), ind)
				av = tv
			}
			args[i] = av
		}
		if f.em.isUnit(callee.Ret) {
			f.check(fmt.Sprintf("%s(%s)", f.em.fnImpl[callee.Name], strings.Join(args, ", ")), ind)
			return "0", false
		}
		rv := f.tmp(callee.Ret, ind)
		args = append(args, "&"+rv)
		f.check(fmt.Sprintf("%s(%s)", f.em.fnImpl[callee.Name], strings.Join(args, ", ")), ind)
		return rv, false
	case *spec.IRCoerce:
		vv, ex := f.emitExpr(x.Value, ind)
		if ex {
			return "", true
		}
		if f.em.cType(x.To) != f.em.cType(exprTy(x.Value)) {
			tv := f.tmp(x.To, ind)
			f.assign(tv, x.To, vv, exprTy(x.Value), ind)
			return tv, false
		}
		return vv, false
	case *spec.IRRepeat:
		id := f.em.nextID()
		iv := fmt.Sprintf("r_%d", id)
		lbl := fmt.Sprintf("f4_brk_%d", id)
		f.breaks = append(f.breaks, lbl)
		f.labels = append(f.labels, x.Label)
		f.usedBrk = append(f.usedBrk, false)
		fmt.Fprintf(&f.body, "%s{ uint64_t %s; for (%s = 0; %s < UINT64_C(%d); %s++) {\n", ind, iv, iv, iv, x.Count, iv)
		_, _ = f.emitExpr(x.Body, ind+"    ")
		fmt.Fprintf(&f.body, "%s} }\n", ind)
		used := f.usedBrk[len(f.usedBrk)-1]
		f.breaks = f.breaks[:len(f.breaks)-1]
		f.labels = f.labels[:len(f.labels)-1]
		f.usedBrk = f.usedBrk[:len(f.usedBrk)-1]
		if used {
			fmt.Fprintf(&f.body, "%s%s: (void)0;\n", ind, lbl)
		}
		return "0", false
	case *spec.IRBreak:
		for i := len(f.breaks) - 1; i >= 0; i-- {
			if x.Label == "" || f.labels[i] == x.Label {
				f.usedBrk[i] = true
				fmt.Fprintf(&f.body, "%sgoto %s;\n", ind, f.breaks[i])
				return "", true
			}
		}
		f.em.fail(x.Span, "break outside repeat loop")
		return "0", false
	default:
		f.em.fail(ex.IRSpan(), "c99 target does not support expression %T", ex)
		return "0", false
	}
}

func (f *c99Fn) lookup(name string, sp spec.Span) string {
	if cv, ok := f.locals[name]; ok {
		return cv
	}
	f.em.fail(sp, "undefined variable %q", name)
	return "0"
}

func (f *c99Fn) emitCtor(x *spec.IRCtor, ind string) (string, bool) {
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		av, ex := f.emitExpr(a, ind)
		if ex {
			return "", true
		}
		args[i] = av
	}
	if x.Choice.Name == "ArithError" || x.Choice.Name == "RangeError" {
		if x.Choice.Name == "ArithError" {
			f.em.needArithErr = true
		} else {
			f.em.needRangeErr = true
		}
		return f.em.prefix + "_" + x.Choice.Name + "_" + c99Frag(x.Variant), false
	}
	if opt, ok := f.em.unwrap(x.Type).(*spec.TOption); ok || x.Choice.Name == "Option" {
		ov := f.tmp(x.Type, ind)
		if x.Variant == "Some" && len(args) == 1 {
			fmt.Fprintf(&f.body, "%s%s.is_some = true;\n", ind, ov)
			var et spec.Type
			if opt != nil {
				et = opt.Elem
			}
			f.assign(ov+".value", et, args[0], exprTy(x.Args[0]), ind)
		}
		return ov, false
	}
	if res, ok := f.em.unwrap(x.Type).(*spec.TResult); ok || x.Choice.Name == "Result" {
		rv := f.tmp(x.Type, ind)
		if x.Variant == "Ok" && len(args) == 1 {
			fmt.Fprintf(&f.body, "%s%s.is_ok = true;\n", ind, rv)
			var et spec.Type
			if res != nil {
				et = res.Ok
			}
			f.assign(rv+".data.ok", et, args[0], exprTy(x.Args[0]), ind)
		} else if x.Variant == "Err" && len(args) == 1 {
			var et spec.Type
			if res != nil {
				et = res.Err
			}
			f.assign(rv+".data.err", et, args[0], exprTy(x.Args[0]), ind)
		}
		return rv, false
	}
	ti := f.em.registerType(&spec.TNominal{ID: x.Choice}, x.Span)
	if ti == nil {
		f.em.fail(x.Span, "c99 target does not support choice constructor %s.%s", x.Choice.Name, x.Variant)
		return "0", false
	}
	cv := ti.variants[x.Variant]
	if cv == nil {
		f.em.fail(x.Span, "unknown variant %s.%s", x.Choice.Name, x.Variant)
		return "0", false
	}
	if ti.nullary {
		return cv.cTag, false
	}
	out := f.tmp(x.Type, ind)
	fmt.Fprintf(&f.body, "%s%s.tag = %s;\n", ind, out, cv.cTag)
	for i, av := range args {
		if i < len(cv.fields) {
			f.assign(fmt.Sprintf("%s.data.%s.%s", out, cv.cUnion, cv.fieldNames[i]), cv.fields[i].Type, av, exprTy(x.Args[i]), ind)
		}
	}
	return out, false
}

func (f *c99Fn) emitCase(x *spec.IRCase, ind string) (string, bool) {
	scruts := make([]string, len(x.Scrutinees))
	stys := make([]spec.Type, len(x.Scrutinees))
	for i, s := range x.Scrutinees {
		sv, ex := f.emitExpr(s, ind)
		if ex {
			return "", true
		}
		st := exprTy(s)
		tv := f.tmp(st, ind)
		f.assign(tv, st, sv, st, ind)
		scruts[i] = tv
		stys[i] = st
	}
	unit := f.em.isUnit(x.Type)
	var out string
	if !unit {
		out = f.tmp(x.Type, ind)
	}
	endLbl := fmt.Sprintf("f4_mend_%d", f.em.nextID())
	usedEnd := false
	for _, arm := range x.Arms {
		saved := make(map[string]string, len(f.locals))
		for k, v := range f.locals {
			saved[k] = v
		}
		cur := ind
		closes := 0
		for i, pat := range arm.Patterns {
			if i >= len(scruts) {
				break
			}
			cur, closes = f.emitPat(scruts[i], stys[i], pat, cur, closes)
		}
		if arm.Guard != nil {
			gv, gEx := f.emitExpr(arm.Guard, cur)
			if gEx {
				for k := closes - 1; k >= 0; k-- {
					fmt.Fprintf(&f.body, "%s}\n", ind+strings.Repeat("    ", k))
				}
				f.locals = saved
				continue
			}
			fmt.Fprintf(&f.body, "%sif (%s) {\n", cur, gv)
			cur += "    "
			closes++
		}
		bv, bEx := f.emitExpr(arm.Body, cur)
		if !bEx {
			if !unit {
				f.assign(out, x.Type, bv, exprTy(arm.Body), cur)
			}
			usedEnd = true
			fmt.Fprintf(&f.body, "%sgoto %s;\n", cur, endLbl)
		}
		for k := closes - 1; k >= 0; k-- {
			fmt.Fprintf(&f.body, "%s}\n", ind+strings.Repeat("    ", k))
		}
		f.locals = saved
	}
	f.retErr(f.em.st("ERR_MATCH"), ind)
	if !usedEnd {
		return "", true
	}
	fmt.Fprintf(&f.body, "%s%s: (void)0;\n", ind, endLbl)
	if unit {
		return "0", false
	}
	return out, false
}

func (f *c99Fn) emitPat(val string, ty spec.Type, pat spec.Pattern, ind string, closes int) (string, int) {
	if pat == nil {
		return ind, closes
	}
	u := f.em.unwrap(ty)
	switch pt := pat.(type) {
	case *spec.WildPat:
		return ind, closes
	case *spec.VarPat:
		if pt.Name != "" && pt.Name != "_" {
			cv := fmt.Sprintf("v_%s_%d", c99Frag(pt.Name), f.em.nextID())
			fmt.Fprintf(&f.body, "%s{\n", ind)
			in := ind + "    "
			fmt.Fprintf(&f.body, "%s%s %s = %s;\n%s(void)%s;\n", in, f.em.cType(ty), cv, val, in, cv)
			f.locals[pt.Name] = cv
			return in, closes + 1
		}
		return ind, closes
	case *spec.LitPat:
		switch lit := pt.Expr.(type) {
		case *spec.BoolLitExpr:
			fmt.Fprintf(&f.body, "%sif (%s == %t) {\n", ind, val, lit.Value)
		case *spec.IntLitExpr:
			n, _, d := bounds.ParseUnitLiteral(lit.Raw, lit.Suffix, lit.Span)
			if d != nil || !n.IsUint64() {
				f.em.fail(pt.Span, "unsupported integer literal pattern in c99 target")
				return ind, closes
			}
			fmt.Fprintf(&f.body, "%sif ((uint64_t)(%s) == UINT64_C(%d)) {\n", ind, val, n.Uint64())
		case *spec.StringLitExpr:
			f.em.needStr = true
			fmt.Fprintf(&f.body, "%sif (f4_mem_eq(%s.data, %s.len, %s, (size_t)%d)) {\n", ind, val, val, c99Quote(lit.Value), len(lit.Value))
		default:
			f.em.fail(pt.Span, "unsupported literal pattern in c99 target")
			return ind, closes
		}
		return ind + "    ", closes + 1
	case *spec.RangePat:
		li, lok := pt.Low.(*spec.IntLitExpr)
		hi, hok := pt.High.(*spec.IntLitExpr)
		if !lok || !hok {
			f.em.fail(pt.Span, "unsupported range pattern in c99 target")
			return ind, closes
		}
		ln, _, ld := bounds.ParseUnitLiteral(li.Raw, li.Suffix, li.Span)
		hn, _, hd := bounds.ParseUnitLiteral(hi.Raw, hi.Suffix, hi.Span)
		if ld != nil || hd != nil || !ln.IsUint64() || !hn.IsUint64() {
			f.em.fail(pt.Span, "unsupported range pattern bounds in c99 target")
			return ind, closes
		}
		lv, hv := ln.Uint64(), hn.Uint64()
		if lv == 0 {
			fmt.Fprintf(&f.body, "%sif ((uint64_t)(%s) <= UINT64_C(%d)) {\n", ind, val, hv)
		} else {
			fmt.Fprintf(&f.body, "%sif ((uint64_t)(%s) >= UINT64_C(%d) && (uint64_t)(%s) <= UINT64_C(%d)) {\n", ind, val, lv, val, hv)
		}
		return ind + "    ", closes + 1
	case *spec.ContainsPat:
		phrases, ok := f.em.mod.Phrases[pt.SetName]
		if !ok {
			f.em.fail(pt.Span, "unknown phrase set %q", pt.SetName)
			return ind, closes
		}
		if len(phrases) == 0 {
			fmt.Fprintf(&f.body, "%sif (false) {\n", ind)
			return ind + "    ", closes + 1
		}
		f.em.needStrOps = true
		conds := make([]string, len(phrases))
		for i, ph := range phrases {
			conds[i] = fmt.Sprintf("f4_mem_contains(%s.data, %s.len, %s, (size_t)%d)", val, val, c99Quote(ph), len(ph))
		}
		fmt.Fprintf(&f.body, "%sif (%s) {\n", ind, strings.Join(conds, " || "))
		return ind + "    ", closes + 1
	case *spec.TuplePat:
		tt, ok := u.(*spec.TTuple)
		if !ok || len(tt.Elems) != len(pt.Elems) {
			f.em.fail(pt.Span, "tuple pattern mismatch")
			return ind, closes
		}
		cur, cl := ind, closes
		for i, sub := range pt.Elems {
			cur, cl = f.emitPat(fmt.Sprintf("%s.f%d", val, i), tt.Elems[i], sub, cur, cl)
		}
		return cur, cl
	case *spec.CtorPat:
		chName := pt.Qualifier
		if chName == "" {
			if nom, ok := u.(*spec.TNominal); ok {
				chName = nom.ID.Name
			}
		}
		if opt, ok := u.(*spec.TOption); ok || chName == "Option" {
			if pt.Name == "None" {
				fmt.Fprintf(&f.body, "%sif (!%s.is_some) {\n", ind, val)
				return ind + "    ", closes + 1
			}
			fmt.Fprintf(&f.body, "%sif (%s.is_some) {\n", ind, val)
			var et spec.Type
			if opt != nil {
				et = opt.Elem
			}
			if len(pt.Args) == 1 {
				return f.emitPat(val+".value", et, pt.Args[0], ind+"    ", closes+1)
			}
			return ind + "    ", closes + 1
		}
		if res, ok := u.(*spec.TResult); ok || chName == "Result" {
			if pt.Name == "Ok" {
				fmt.Fprintf(&f.body, "%sif (%s.is_ok) {\n", ind, val)
				var et spec.Type
				if res != nil {
					et = res.Ok
				}
				if len(pt.Args) == 1 {
					return f.emitPat(val+".data.ok", et, pt.Args[0], ind+"    ", closes+1)
				}
				return ind + "    ", closes + 1
			}
			fmt.Fprintf(&f.body, "%sif (!%s.is_ok) {\n", ind, val)
			var et spec.Type
			if res != nil {
				et = res.Err
			}
			if len(pt.Args) == 1 {
				return f.emitPat(val+".data.err", et, pt.Args[0], ind+"    ", closes+1)
			}
			return ind + "    ", closes + 1
		}
		if chName == "ArithError" || chName == "RangeError" {
			if chName == "ArithError" {
				f.em.needArithErr = true
			} else {
				f.em.needRangeErr = true
			}
			fmt.Fprintf(&f.body, "%sif (%s == %s_%s_%s) {\n", ind, val, f.em.prefix, chName, c99Frag(pt.Name))
			return ind + "    ", closes + 1
		}
		ti := f.em.registerType(&spec.TNominal{ID: spec.NominalID{Name: chName}}, pt.Span)
		if ti == nil || ti.variants[pt.Name] == nil {
			f.em.fail(pt.Span, "unsupported constructor pattern %s.%s", chName, pt.Name)
			return ind, closes
		}
		cv := ti.variants[pt.Name]
		if ti.nullary {
			fmt.Fprintf(&f.body, "%sif (%s == %s) {\n", ind, val, cv.cTag)
			return ind + "    ", closes + 1
		}
		fmt.Fprintf(&f.body, "%sif (%s.tag == %s) {\n", ind, val, cv.cTag)
		cur, cl := ind+"    ", closes+1
		for i, sub := range pt.Args {
			if i < len(cv.fields) {
				cur, cl = f.emitPat(fmt.Sprintf("%s.data.%s.%s", val, cv.cUnion, cv.fieldNames[i]), cv.fields[i].Type, sub, cur, cl)
			}
		}
		return cur, cl
	default:
		f.em.fail(pat.PatSpan(), "unsupported pattern %T in c99 target", pat)
		return ind, closes
	}
}

func (f *c99Fn) emitPrim(x *spec.IRPrim, ind string) (string, bool) {
	if (x.Op == "and" || x.Op == "&&" || x.Op == "or" || x.Op == "||") && len(x.Args) == 2 {
		lv, ex := f.emitExpr(x.Args[0], ind)
		if ex {
			return "", true
		}
		ov := f.tmp(&spec.TPrim{Kind: spec.PrimBool}, ind)
		fmt.Fprintf(&f.body, "%s%s = %s;\n", ind, ov, lv)
		if x.Op == "and" || x.Op == "&&" {
			fmt.Fprintf(&f.body, "%sif (%s) {\n", ind, ov)
		} else {
			fmt.Fprintf(&f.body, "%sif (!%s) {\n", ind, ov)
		}
		rv, rEx := f.emitExpr(x.Args[1], ind+"    ")
		if !rEx {
			fmt.Fprintf(&f.body, "%s    %s = %s;\n", ind, ov, rv)
		}
		fmt.Fprintf(&f.body, "%s}\n", ind)
		return ov, false
	}
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		av, ex := f.emitExpr(a, ind)
		if ex {
			return "", true
		}
		args[i] = av
	}
	switch x.Op {
	case "not", "!":
		return fmt.Sprintf("(!(%s))", args[0]), false
	case "eq", "==", "neq", "!=":
		lt := exprTy(x.Args[0])
		eq := ""
		if f.em.isStringBacked(lt) || f.em.isRawBytes(lt) {
			eq = fmt.Sprintf("f4_mem_eq(%s.data, %s.len, %s.data, %s.len)", args[0], args[0], args[1], args[1])
		} else if f.em.isUintBacked(lt) {
			eq = fmt.Sprintf("((uint64_t)(%s) == (uint64_t)(%s))", args[0], args[1])
		} else if f.em.isScalar(lt) {
			eq = fmt.Sprintf("(%s == %s)", args[0], args[1])
		} else {
			eq = fmt.Sprintf("%s(%s, %s)", f.em.ensureEq(lt), args[0], args[1])
		}
		if x.Op == "neq" || x.Op == "!=" {
			return "(!" + eq + ")", false
		}
		return eq, false
	case "lt", "<", "lte", "<=", "gt", ">", "gte", ">=":
		sym := map[string]string{"lt": "<", "<": "<", "lte": "<=", "<=": "<=", "gt": ">", ">": ">", "gte": ">=", ">=": ">="}[x.Op]
		lt := exprTy(x.Args[0])
		if p, ok := f.em.unwrap(lt).(*spec.TPrim); ok && p.Kind == spec.PrimBool {
			return fmt.Sprintf("(((%s) ? 1 : 0) %s ((%s) ? 1 : 0))", args[0], sym, args[1]), false
		}
		if f.em.isStringBacked(lt) || f.em.isRawBytes(lt) {
			return fmt.Sprintf("(f4_mem_cmp(%s.data, %s.len, %s.data, %s.len) %s 0)", args[0], args[0], args[1], args[1], sym), false
		}
		if f.em.isUintBacked(lt) {
			return fmt.Sprintf("((uint64_t)(%s) %s (uint64_t)(%s))", args[0], sym, args[1]), false
		}
		return fmt.Sprintf("(%s %s %s)", args[0], sym, args[1]), false
	case "+", "add":
		return f.emitUintArith("+", args[0], args[1], ind), false
	case "-", "sub":
		return f.emitUintArith("-", args[0], args[1], ind), false
	case "*", "mul":
		return f.emitUintArith("*", args[0], args[1], ind), false
	case "/", "div":
		return f.emitUintArith("/", args[0], args[1], ind), false
	case "%", "mod":
		return f.emitUintArith("%", args[0], args[1], ind), false
	case "percent_of":
		f.em.needU128 = true
		tv := fmt.Sprintf("tu_%d", f.em.nextID())
		fmt.Fprintf(&f.body, "%suint64_t %s = 0;\n", ind, tv)
		fmt.Fprintf(&f.body, "%sif (!f4_muldiv_u64((uint64_t)(%s), (uint64_t)(%s), UINT64_C(100), &%s)) { ", ind, args[0], args[1], tv)
		f.retErr(f.em.st("ERR_OVERFLOW"), "")
		fmt.Fprintf(&f.body, "%s}\n", ind)
		return tv, false
	case "checked_add", "checked_sub", "checked_mul", "checked_div", "checked_percent", "checked_percent_of":
		if res, isRes := f.em.unwrap(x.Type).(*spec.TResult); isRes {
			errEnum := "ArithError"
			if nom, ok := f.em.unwrap(res.Err).(*spec.TNominal); ok && nom.ID.Name == "RangeError" {
				errEnum = "RangeError"
				f.em.needRangeErr = true
			} else {
				f.em.needArithErr = true
			}
			rv := f.tmp(x.Type, ind)
			av, bv := fmt.Sprintf("ca_%d", f.em.nextID()), fmt.Sprintf("cb_%d", f.em.nextID())
			fmt.Fprintf(&f.body, "%suint64_t %s = (uint64_t)(%s); uint64_t %s = (uint64_t)(%s);\n", ind, av, args[0], bv, args[1])
			ae := f.em.prefix + "_" + errEnum + "_"
			switch x.Op {
			case "checked_add":
				fmt.Fprintf(&f.body, "%sif (UINT64_MAX - %s < %s) { %s.data.err = %sOverflow; } else { %s.is_ok = true; %s.data.ok = %s + %s; }\n", ind, av, bv, rv, ae, rv, rv, av, bv)
			case "checked_sub":
				fmt.Fprintf(&f.body, "%sif (%s < %s) { %s.data.err = %sUnderflow; } else { %s.is_ok = true; %s.data.ok = %s - %s; }\n", ind, av, bv, rv, ae, rv, rv, av, bv)
			case "checked_mul":
				fmt.Fprintf(&f.body, "%sif (%s != 0 && %s > UINT64_MAX / %s) { %s.data.err = %sOverflow; } else { %s.is_ok = true; %s.data.ok = %s * %s; }\n", ind, av, bv, av, rv, ae, rv, rv, av, bv)
			case "checked_div":
				fmt.Fprintf(&f.body, "%sif (%s == 0) { %s.data.err = %sDivideByZero; } else { %s.is_ok = true; %s.data.ok = %s / %s; }\n", ind, bv, rv, ae, rv, rv, av, bv)
			case "checked_percent":
				f.em.needU128 = true
				fmt.Fprintf(&f.body, "%sif (%s == 0) { %s.data.err = %sDivideByZero; } else if (!f4_muldiv_u64(%s, UINT64_C(100), %s, &%s.data.ok)) { %s.data.err = %sOverflow; } else { %s.is_ok = true; }\n", ind, bv, rv, ae, av, bv, rv, rv, ae, rv)
			case "checked_percent_of":
				f.em.needU128 = true
				fmt.Fprintf(&f.body, "%sif (!f4_muldiv_u64(%s, %s, UINT64_C(100), &%s.data.ok)) { %s.data.err = %sOverflow; } else { %s.is_ok = true; }\n", ind, av, bv, rv, rv, ae, rv)
			}
			return rv, false
		}
		if x.Op == "checked_add" {
			return f.emitUintArith("+", args[0], args[1], ind), false
		}
		if x.Op == "checked_sub" {
			return f.emitUintArith("-", args[0], args[1], ind), false
		}
	case "contains":
		f.em.needStrOps = true
		return fmt.Sprintf("f4_mem_contains(%s.data, %s.len, %s.data, %s.len)", args[0], args[0], args[1], args[1]), false
	case "contains_question":
		f.em.needStrOps = true
		return fmt.Sprintf("f4_mem_contains(%s.data, %s.len, \"\\?\", (size_t)1)", args[0], args[0]), false
	case "len":
		return fmt.Sprintf("((uint64_t)%s.len)", args[0]), false
	case "line":
		f.em.needLine = true
		if vf := f.em.ensureValidate(x.Type); vf != "" {
			f.check(fmt.Sprintf("%s(%s)", vf, args[0]), ind)
		}
		return args[0], false
	case "parse_line":
		f.em.needLine = true
		if res, ok := f.em.unwrap(x.Type).(*spec.TResult); ok {
			rv := f.tmp(res, ind)
			vf := f.em.ensureValidate(res.Ok)
			errAssign := ""
			if f.em.isStringBacked(res.Err) {
				errAssign = fmt.Sprintf("%s.data.err.data = \"invalid line\"; %s.data.err.len = (size_t)12;", rv, rv)
			} else if nom, ok := f.em.unwrap(res.Err).(*spec.TNominal); ok && (nom.ID.Name == "RangeError" || nom.ID.Name == "ArithError") {
				if nom.ID.Name == "RangeError" {
					f.em.needRangeErr = true
				} else {
					f.em.needArithErr = true
				}
				errAssign = fmt.Sprintf("%s.data.err = %s_%s_OutOfRange;", rv, f.em.prefix, nom.ID.Name)
			} else {
				f.em.fail(x.Span, "c99 target parse_line requires string or RangeError error type in Result")
				return "0", false
			}
			if vf == "" {
				fmt.Fprintf(&f.body, "%s%s.is_ok = true; %s.data.ok = %s;\n", ind, rv, rv, args[0])
			} else {
				fmt.Fprintf(&f.body, "%sif (%s(%s) == %s) { %s.is_ok = true; %s.data.ok = %s; } else { %s }\n",
					ind, vf, args[0], f.em.st("OK"), rv, rv, args[0], errAssign)
			}
			return rv, false
		}
		if vf := f.em.ensureValidate(x.Type); vf != "" {
			f.check(fmt.Sprintf("%s(%s)", vf, args[0]), ind)
		}
		return args[0], false
	case "head":
		ov := f.tmp(x.Type, ind)
		fmt.Fprintf(&f.body, "%sif (%s.len > 0) { %s.is_some = true; %s.value = %s.data[0]; }\n", ind, args[0], ov, ov, args[0])
		return ov, false
	case "first_of":
		fmt.Fprintf(&f.body, "%sif (%s.len == 0) { ", ind, args[0])
		f.retErr(f.em.st("ERR_BOUNDS"), "")
		fmt.Fprintf(&f.body, "%s}\n", ind)
		return fmt.Sprintf("%s.data[0]", args[0]), false
	case "at":
		fmt.Fprintf(&f.body, "%sif ((uint64_t)(%s) >= (uint64_t)%s.len) { ", ind, args[1], args[0])
		f.retErr(f.em.st("ERR_BOUNDS"), "")
		fmt.Fprintf(&f.body, "%s}\n", ind)
		return fmt.Sprintf("%s.data[(size_t)(%s)]", args[0], args[1]), false
	case "get":
		ov := f.tmp(x.Type, ind)
		fmt.Fprintf(&f.body, "%sif ((uint64_t)(%s) < (uint64_t)%s.len) { %s.is_some = true; %s.value = %s.data[(size_t)(%s)]; }\n",
			ind, args[1], args[0], ov, ov, args[0], args[1])
		return ov, false
	case "append":
		st, ok := f.em.unwrap(x.Type).(*spec.TSeq)
		if !ok {
			f.em.fail(x.Span, "append requires Seq return type")
			return "0", false
		}
		hi, _ := c99NatConst(st.High)
		ov := f.tmp(st, ind)
		fmt.Fprintf(&f.body, "%sif ((uint64_t)%s.len + (uint64_t)%s.len > UINT64_C(%d)) { ", ind, args[0], args[1], hi)
		f.retErr(f.em.st("ERR_BOUNDS"), "")
		fmt.Fprintf(&f.body, "%s}\n", ind)
		ix := fmt.Sprintf("i_%d", f.em.nextID())
		fmt.Fprintf(&f.body, "%s{ size_t %s; for (%s = 0; %s < %s.len; %s++) { %s.data[%s] = %s.data[%s]; } }\n", ind, ix, ix, ix, args[0], ix, ov, ix, args[0], ix)
		fmt.Fprintf(&f.body, "%s{ size_t %s; for (%s = 0; %s < %s.len; %s++) { %s.data[%s.len + %s] = %s.data[%s]; } }\n", ind, ix, ix, ix, args[1], ix, ov, args[0], ix, args[1], ix)
		fmt.Fprintf(&f.body, "%s%s.len = %s.len + %s.len;\n", ind, ov, args[0], args[1])
		return ov, false
	}
	f.em.fail(x.Span, "c99 target does not support primitive %q", x.Op)
	return "0", false
}

func (f *c99Fn) emitUintArith(op, a, b, ind string) string {
	tv := fmt.Sprintf("tu_%d", f.em.nextID())
	fmt.Fprintf(&f.body, "%suint64_t %s = (uint64_t)(%s); uint64_t %s_b = (uint64_t)(%s);\n", ind, tv, a, tv, b)
	switch op {
	case "+":
		fmt.Fprintf(&f.body, "%sif (UINT64_MAX - %s < %s_b) { ", ind, tv, tv)
		f.retErr(f.em.st("ERR_OVERFLOW"), "")
		fmt.Fprintf(&f.body, "%s}\n%s%s += %s_b;\n", ind, ind, tv, tv)
	case "-":
		fmt.Fprintf(&f.body, "%sif (%s < %s_b) { ", ind, tv, tv)
		f.retErr(f.em.st("ERR_UNDERFLOW"), "")
		fmt.Fprintf(&f.body, "%s}\n%s%s -= %s_b;\n", ind, ind, tv, tv)
	case "*":
		fmt.Fprintf(&f.body, "%sif (%s != 0 && %s_b > UINT64_MAX / %s) { ", ind, tv, tv, tv)
		f.retErr(f.em.st("ERR_OVERFLOW"), "")
		fmt.Fprintf(&f.body, "%s}\n%s%s *= %s_b;\n", ind, ind, tv, tv)
	case "/":
		fmt.Fprintf(&f.body, "%sif (%s_b == 0) { ", ind, tv)
		f.retErr(f.em.st("ERR_DIV_BY_ZERO"), "")
		fmt.Fprintf(&f.body, "%s}\n%s%s /= %s_b;\n", ind, ind, tv, tv)
	case "%":
		fmt.Fprintf(&f.body, "%sif (%s_b == 0) { ", ind, tv)
		f.retErr(f.em.st("ERR_DIV_BY_ZERO"), "")
		fmt.Fprintf(&f.body, "%s}\n%s%s %%= %s_b;\n", ind, ind, tv, tv)
	}
	return tv
}

func exprTy(e spec.ExprIR) spec.Type {
	if e == nil {
		return nil
	}
	return e.IRType()
}

func (e *c99Emitter) sig(ref spec.RefrainIR, name string) string {
	var ps []string
	for i, a := range ref.Args {
		ps = append(ps, fmt.Sprintf("%s p_%d_%s", e.cType(a.Type), i, c99Frag(a.Name)))
	}
	if !e.isUnit(ref.Ret) {
		ps = append(ps, fmt.Sprintf("%s *out", e.cType(ref.Ret)))
	}
	if len(ps) == 0 {
		ps = []string{"void"}
	}
	return fmt.Sprintf("%s %s(%s)", e.stType(), name, strings.Join(ps, ", "))
}

func (e *c99Emitter) generate() ([]byte, []byte, *spec.Diag) {
	var impls, wraps bytes.Buffer
	for _, ref := range e.mod.Refrains {
		fc := &c99Fn{em: e, ref: ref, hasRet: !e.isUnit(ref.Ret), locals: make(map[string]string, len(ref.Args))}
		for i, a := range ref.Args {
			pn := fmt.Sprintf("p_%d_%s", i, c99Frag(a.Name))
			fc.locals[a.Name] = pn
			fmt.Fprintf(&fc.body, "    (void)%s;\n", pn)
		}
		rv, ex := fc.emitExpr(ref.Body, "    ")
		if !ex {
			if fc.hasRet {
				fc.assign("f4_ret", ref.Ret, rv, exprTy(ref.Body), "    ")
			}
			fmt.Fprintf(&fc.body, "    f4_st = %s;\n", e.st("OK"))
		}
		fmt.Fprintf(&impls, "static %s {\n    %s f4_st = %s;\n", e.sig(ref, e.fnImpl[ref.Name]), e.stType(), e.st("OK"))
		if fc.hasRet {
			fmt.Fprintf(&impls, "    %s f4_ret;\n", e.cType(ref.Ret))
			e.zeroInit("f4_ret", ref.Ret, "    ", &impls)
		}
		impls.Write(fc.body.Bytes())
		if fc.usedDone {
			impls.WriteString("f4_done:\n")
		}
		if fc.hasRet {
			fmt.Fprintf(&impls, "    if (f4_st == %s) { *out = f4_ret; }\n", e.st("OK"))
		}
		impls.WriteString("    return f4_st;\n}\n\n")

		if !e.isExported(ref) {
			continue
		}
		fmt.Fprintf(&wraps, "%s {\n", e.sig(ref, e.fnExport[ref.Name]))
		if fc.hasRet {
			fmt.Fprintf(&wraps, "    if (out == NULL) { return %s; }\n", e.st("ERR_INVALID_ARG"))
		}
		var callArgs []string
		for i, a := range ref.Args {
			pn := fmt.Sprintf("p_%d_%s", i, c99Frag(a.Name))
			callArgs = append(callArgs, pn)
			if vf := e.ensureValidate(a.Type); vf != "" {
				fmt.Fprintf(&wraps, "    { %s s = %s(%s); if (s != %s) { return s; } }\n", e.stType(), vf, pn, e.st("OK"))
			}
		}
		if fc.hasRet {
			fmt.Fprintf(&wraps, "    {\n        %s res;\n", e.cType(ref.Ret))
			e.zeroInit("res", ref.Ret, "        ", &wraps)
			callArgs = append(callArgs, "&res")
			fmt.Fprintf(&wraps, "        %s s = %s(%s);\n        if (s != %s) { return s; }\n", e.stType(), e.fnImpl[ref.Name], strings.Join(callArgs, ", "), e.st("OK"))
			if vf := e.ensureValidate(ref.Ret); vf != "" {
				fmt.Fprintf(&wraps, "        s = %s(res);\n        if (s != %s) { return s; }\n", vf, e.st("OK"))
			}
			fmt.Fprintf(&wraps, "        *out = res;\n        return %s;\n    }\n}\n\n", e.st("OK"))
		} else {
			fmt.Fprintf(&wraps, "    return %s(%s);\n}\n\n", e.fnImpl[ref.Name], strings.Join(callArgs, ", "))
		}
	}
	if e.firstDiag != nil {
		return nil, nil, e.firstDiag
	}

	dgShort := e.srcDigest
	if len(dgShort) > 16 {
		dgShort = dgShort[:16]
	}
	guard := fmt.Sprintf("%s_%s_H", e.upPref, strings.ToUpper(c99Frag(dgShort)))

	var hdr bytes.Buffer
	hdr.WriteString("/* Code generated by faric c99 (fari4). DO NOT EDIT. */\n")
	fmt.Fprintf(&hdr, "#ifndef %s\n#define %s\n\n", guard, guard)
	hdr.WriteString("#include <stdbool.h>\n#include <stddef.h>\n#include <stdint.h>\n\n")
	fmt.Fprintf(&hdr, "#define %s_SOURCE_SHA256 %s\n", e.upPref, c99Quote(e.srcDigest))
	if e.mod.Interface.InterfaceDigest != "" {
		fmt.Fprintf(&hdr, "#define %s_INTERFACE_DIGEST %s\n", e.upPref, c99Quote(e.mod.Interface.InterfaceDigest))
	}
	hdr.WriteString("\n#ifdef __cplusplus\nextern \"C\" {\n#endif\n\n")
	fmt.Fprintf(&hdr, "typedef enum %s {\n", e.stType())
	fmt.Fprintf(&hdr, "    %s = 0,\n    %s = 1,\n    %s = 2,\n    %s = 3,\n    %s = 4,\n    %s = 5,\n    %s = 6,\n    %s = 7,\n    %s = 8,\n    %s = 9,\n    %s = 10\n} %s;\n\n",
		e.st("OK"), e.st("ERR_INVALID_ARG"), e.st("ERR_OVERFLOW"), e.st("ERR_UNDERFLOW"),
		e.st("ERR_DIV_BY_ZERO"), e.st("ERR_BOUNDS"), e.st("ERR_INVALID_UTF8"),
		e.st("ERR_INVALID_ASCII"), e.st("ERR_INVALID_LINE"), e.st("ERR_FAIL"), e.st("ERR_MATCH"), e.stType())

	if e.needStr {
		fmt.Fprintf(&hdr, "typedef struct %s_str {\n    const char *data;\n    size_t len;\n} %s_str;\n\n", e.prefix, e.prefix)
	}
	if e.needBytes {
		fmt.Fprintf(&hdr, "typedef struct %s_bytes {\n    const uint8_t *data;\n    size_t len;\n} %s_bytes;\n\n", e.prefix, e.prefix)
	}
	for _, en := range []struct {
		name string
		need bool
	}{{"ArithError", e.needArithErr}, {"RangeError", e.needRangeErr}} {
		if !en.need {
			continue
		}
		fmt.Fprintf(&hdr, "typedef enum %s_%s {\n    %s_%s_INVALID = 0,\n    %s_%s_Overflow = 1,\n    %s_%s_Underflow = 2,\n    %s_%s_DivideByZero = 3,\n    %s_%s_OutOfRange = 4\n} %s_%s;\n\n",
			e.prefix, en.name, e.prefix, en.name, e.prefix, en.name, e.prefix, en.name, e.prefix, en.name, e.prefix, en.name, e.prefix, en.name)
	}
	for _, ti := range e.typeOrder {
		hdr.WriteString(ti.decl)
		hdr.WriteByte('\n')
	}
	for _, ref := range e.mod.Refrains {
		if e.isExported(ref) {
			fmt.Fprintf(&hdr, "%s;\n", e.sig(ref, e.fnExport[ref.Name]))
		}
	}
	hdr.WriteString("\n#ifdef __cplusplus\n}\n#endif\n\n")
	fmt.Fprintf(&hdr, "#endif /* %s */\n", guard)

	var code bytes.Buffer
	code.Write(hdr.Bytes())
	code.WriteByte('\n')
	e.emitRuntime(&code)
	code.Write(e.valDefs.Bytes())
	code.Write(e.eqDefs.Bytes())
	for _, ref := range e.mod.Refrains {
		fmt.Fprintf(&code, "static %s;\n", e.sig(ref, e.fnImpl[ref.Name]))
	}
	if len(e.mod.Refrains) > 0 {
		code.WriteByte('\n')
	}
	code.Write(impls.Bytes())
	code.Write(wraps.Bytes())
	return hdr.Bytes(), code.Bytes(), nil
}

func (e *c99Emitter) emitRuntime(out *bytes.Buffer) {
	if e.needLine {
		e.needUTF8 = true
	}
	out.WriteString(`static inline void f4_zero(void *p, size_t n) {
    unsigned char *b = (unsigned char *)p;
    size_t i;
    for (i = 0; i < n; i++) { b[i] = 0; }
}

`)
	if e.needStr || e.needBytes || e.needStrOps {
		out.WriteString(`static inline int f4_memcmp(const void *a, const void *b, size_t n) {
    const unsigned char *pa = (const unsigned char *)a;
    const unsigned char *pb = (const unsigned char *)b;
    size_t i;
    for (i = 0; i < n; i++) {
        if (pa[i] != pb[i]) { return (pa[i] < pb[i]) ? -1 : 1; }
    }
    return 0;
}

static inline bool f4_mem_eq(const void *a, size_t alen, const void *b, size_t blen) {
    if (alen != blen) { return false; }
    if (alen == 0) { return true; }
    return f4_memcmp(a, b, alen) == 0;
}

static inline int f4_mem_cmp(const void *a, size_t alen, const void *b, size_t blen) {
    size_t n = (alen < blen) ? alen : blen;
    if (n > 0) {
        int c = f4_memcmp(a, b, n);
        if (c != 0) { return c; }
    }
    return (alen < blen) ? -1 : ((alen > blen) ? 1 : 0);
}

`)
	}
	if e.needStrOps {
		out.WriteString(`static inline bool f4_mem_contains(const char *hay, size_t hlen, const char *needle, size_t nlen) {
    size_t i;
    if (nlen == 0) { return true; }
    if (nlen > hlen) { return false; }
    for (i = 0; i <= hlen - nlen; i++) {
        if (f4_memcmp(hay + i, needle, nlen) == 0) { return true; }
    }
    return false;
}

`)
	}
	if e.needASCII {
		out.WriteString(`static inline bool f4_ascii_valid(const char *s, size_t len) {
    size_t i;
    for (i = 0; i < len; i++) {
        unsigned char c = (unsigned char)s[i];
        if (c < 32 || c > 126) { return false; }
    }
    return true;
}

`)
	}
	if e.needUTF8 {
		out.WriteString(`static inline bool f4_utf8_valid(const unsigned char *s, size_t len) {
    size_t i = 0;
    while (i < len) {
        unsigned char c0 = s[i];
        if (c0 < 0x80) { i += 1; }
        else if (c0 >= 0xC2 && c0 <= 0xDF) {
            if (i + 2 > len || (s[i + 1] & 0xC0) != 0x80) { return false; }
            i += 2;
        } else if (c0 >= 0xE0 && c0 <= 0xEF) {
            if (i + 3 > len || (s[i + 1] & 0xC0) != 0x80 || (s[i + 2] & 0xC0) != 0x80) { return false; }
            if ((c0 == 0xE0 && s[i + 1] < 0xA0) || (c0 == 0xED && s[i + 1] >= 0xA0)) { return false; }
            i += 3;
        } else if (c0 >= 0xF0 && c0 <= 0xF4) {
            if (i + 4 > len || (s[i + 1] & 0xC0) != 0x80 || (s[i + 2] & 0xC0) != 0x80 || (s[i + 3] & 0xC0) != 0x80) { return false; }
            if ((c0 == 0xF0 && s[i + 1] < 0x90) || (c0 == 0xF4 && s[i + 1] >= 0x90)) { return false; }
            i += 4;
        } else { return false; }
    }
    return true;
}

`)
	}
	if e.needLine {
		out.WriteString(`static inline bool f4_line_valid(const char *s, size_t len) {
    size_t i;
    if (len > 0 && s == NULL) { return false; }
    for (i = 0; i < len; i++) {
        if (s[i] == '\0' || s[i] == '\r' || s[i] == '\n') { return false; }
    }
    return f4_utf8_valid((const unsigned char *)s, len);
}

`)
	}
	if e.needU128 {
		out.WriteString(`static inline bool f4_muldiv_u64(uint64_t a, uint64_t b, uint64_t d, uint64_t *out) {
    uint64_t a0 = a & UINT64_C(0xffffffff), a1 = a >> 32;
    uint64_t b0 = b & UINT64_C(0xffffffff), b1 = b >> 32;
    uint64_t p00 = a0 * b0, p01 = a0 * b1, p10 = a1 * b0, p11 = a1 * b1;
    uint64_t mid = (p00 >> 32) + (p01 & UINT64_C(0xffffffff)) + (p10 & UINT64_C(0xffffffff));
    uint64_t lo = (p00 & UINT64_C(0xffffffff)) | (mid << 32);
    uint64_t hi = p11 + (p01 >> 32) + (p10 >> 32) + (mid >> 32);
    uint64_t q = 0, r;
    int i;
    if (d == 0 || hi >= d) { return false; }
    r = hi;
    for (i = 63; i >= 0; i--) {
        uint64_t carry = r >> 63;
        r = (r << 1) | ((lo >> i) & UINT64_C(1));
        if (carry || r >= d) {
            r -= d;
            q |= (UINT64_C(1) << i);
        }
    }
    *out = q;
    return true;
}

`)
	}
}

func c99Quote(s string) string {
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
			b.WriteString(`\?`)
		default:
			if c >= 0x20 && c <= 0x7e {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, `\%03o`, c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
