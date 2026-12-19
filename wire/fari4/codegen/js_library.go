package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// JSFormat selects the JavaScript module envelope emitted by EmitJSLibrary and EmitJSSurface.
type JSFormat string

const (
	JSFormatESM  JSFormat = "esm"
	JSFormatCJS  JSFormat = "cjs"
	JSFormatIIFE JSFormat = "iife"
)

// JSOptions configures deterministic, zero-dependency ES2022 code emission.
type JSOptions struct {
	// Format selects module output format: "esm" (default), "cjs", or "iife".
	Format JSFormat
	// Global sets the IIFE global property name when Format == "iife".
	Global string
	// EmitDTS populates JSOutput.DTS with TypeScript declaration definitions.
	EmitDTS bool
	// JSDoc adds // @ts-check and JSDoc type annotations directly in the emitted JS.
	JSDoc bool
	// OptimizeTable emits packed TypedArray LUTs (Uint8Array / Int16Array) for
	// small closed finite pure decisions when supported by TargetCaps.
	OptimizeTable bool
	// SourceMap populates JSOutput.SourceMap with a Source Map v3 VLQ JSON payload.
	SourceMap bool
	// SourceFile overrides the source file path recorded in the source map.
	SourceFile string
	// SourceDigest optionally overrides the embedded SOURCE_SHA256 digest.
	SourceDigest string
	// MaxFiniteEnum overrides the finite lookup table ceiling.
	MaxFiniteEnum int
}

// JSOutput bundles generated ES2022 code, optional TypeScript declarations,
// optional v3 VLQ source map, and canonical contract metadata.
type JSOutput struct {
	Code               []byte
	DTS                []byte
	SourceMap          []byte
	SourceSHA256       string
	FARIContractSHA256 string
	PlanJSON           []byte
}

var jsIdentRe = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

var jsKeywords = map[string]bool{
	"__proto__": true, "constructor": true, "prototype": true,
	"arguments": true, "await": true, "break": true, "case": true, "catch": true,
	"class": true, "const": true, "continue": true, "debugger": true, "default": true,
	"delete": true, "do": true, "else": true, "enum": true, "eval": true, "export": true,
	"extends": true, "false": true, "finally": true, "for": true, "function": true,
	"if": true, "implements": true, "import": true, "in": true, "instanceof": true,
	"interface": true, "let": true, "new": true, "null": true, "package": true,
	"private": true, "protected": true, "public": true, "return": true, "static": true,
	"super": true, "switch": true, "this": true, "throw": true, "true": true, "try": true,
	"typeof": true, "undefined": true, "var": true, "void": true, "while": true,
	"with": true, "yield": true,
}

func normalizeJSOptions(opt JSOptions, defaultGlobal string) (JSOptions, *spec.Diag) {
	out := opt
	if out.Format == "" {
		out.Format = JSFormatESM
	}
	switch out.Format {
	case JSFormatESM, JSFormatCJS, JSFormatIIFE:
	default:
		return out, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unsupported JS format %q (want esm, cjs, or iife)", opt.Format)
	}
	if out.Global == "" {
		out.Global = defaultGlobal
	}
	if out.Global == "" {
		out.Global = "FariModule"
	}
	if out.Format == JSFormatIIFE && (!jsIdentRe.MatchString(out.Global) || jsKeywords[out.Global]) {
		return out, spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid JS IIFE global identifier %q", opt.Global)
	}
	return out, nil
}

// EmitJSLibrary lowers a checked Fari 4 ModuleIR via the shared BackendPlan +
// TargetCaps + SwitchDAG contract into deterministic, zero-dependency ES2022
// JavaScript (with optional .d.ts, JSDoc, packed TypedArray LUTs, Packed1 codec,
// and v3 VLQ source map).
func EmitJSLibrary(mod *spec.ModuleIR, opt JSOptions) (*JSOutput, *spec.Diag) {
	if mod == nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "js target requires a non-nil ModuleIR")
	}
	defaultGlobal := jsPascalIdent(mod.Module)
	if defaultGlobal == "" || defaultGlobal == "Main" {
		defaultGlobal = "FariModule"
	}
	opt, diag := normalizeJSOptions(opt, defaultGlobal)
	if diag != nil {
		return nil, diag
	}

	plan, diag := BuildBackendPlan(mod, PlanOptions{
		Target:        spec.TargetJS,
		SourceDigest:  opt.SourceDigest,
		MaxFiniteEnum: opt.MaxFiniteEnum,
	})
	if diag != nil {
		return nil, diag
	}

	e := newJSLibEmitter(mod, plan, opt)
	if d := e.emitAll(); d != nil {
		return nil, d
	}
	return e.finish(), nil
}

type jsLibEmitter struct {
	mod     *spec.ModuleIR
	plan    *BackendPlan
	caps    TargetCaps
	opt     JSOptions
	maxEnum int

	types    map[string]spec.TypeDefIR
	records  map[string]spec.RecordDefIR
	choices  map[string]spec.ChoiceDefIR
	refrains map[string]spec.RefrainIR

	body    bytes.Buffer
	dts     bytes.Buffer
	exports []string
	expSet  map[string]bool

	localEnv  map[string]string
	localUsed map[string]int
	curRet    spec.Type
	tmpSeq    int

	srcLines []jsSourceMapEntry
}

type jsSourceMapEntry struct {
	genLine int
	srcLine int
}

func newJSLibEmitter(mod *spec.ModuleIR, plan *BackendPlan, opt JSOptions) *jsLibEmitter {
	maxEnum := opt.MaxFiniteEnum
	if maxEnum <= 0 {
		maxEnum = mod.Profile.MaxFiniteEnum
	}
	if maxEnum <= 0 {
		maxEnum = spec.DefaultMaxFiniteEnum
	}
	e := &jsLibEmitter{
		mod:      mod,
		plan:     plan,
		caps:     plan.Caps(),
		opt:      opt,
		maxEnum:  maxEnum,
		types:    make(map[string]spec.TypeDefIR, len(mod.Types)),
		records:  make(map[string]spec.RecordDefIR, len(mod.Records)),
		choices:  make(map[string]spec.ChoiceDefIR, len(mod.Choices)),
		refrains: make(map[string]spec.RefrainIR, len(mod.Refrains)),
		expSet:   make(map[string]bool),
	}
	for _, td := range mod.Types {
		e.types[td.ID.Name] = td
	}
	for _, rd := range mod.Records {
		e.records[rd.ID.Name] = rd
	}
	for _, cd := range mod.Choices {
		e.choices[cd.ID.Name] = cd
	}
	for _, ref := range mod.Refrains {
		e.refrains[ref.Name] = ref
	}
	return e
}

func (e *jsLibEmitter) addExport(name string) {
	if name == "" || e.expSet[name] {
		return
	}
	e.expSet[name] = true
	e.exports = append(e.exports, name)
}

func (e *jsLibEmitter) exportPrefix() string {
	if e.opt.Format == JSFormatESM {
		return "export "
	}
	return ""
}

func (e *jsLibEmitter) freshTmp() string {
	e.tmpSeq++
	return fmt.Sprintf("_t%d", e.tmpSeq)
}

func (e *jsLibEmitter) recordMapSpan(sp spec.Span) {
	if !e.opt.SourceMap || sp.Start.Line <= 0 {
		return
	}
	genLine := bytes.Count(e.body.Bytes(), []byte("\n"))
	e.srcLines = append(e.srcLines, jsSourceMapEntry{genLine: genLine, srcLine: sp.Start.Line - 1})
}

func (e *jsLibEmitter) emitAll() *spec.Diag {
	e.emitMetadata()
	e.emitValidateRuntime()
	e.emitPhrases()
	e.emitTypesAndRecords()
	e.emitPacked1Codecs()
	for _, ref := range e.mod.Refrains {
		if d := e.emitRefrain(ref); d != nil {
			return d
		}
	}
	if e.opt.EmitDTS {
		e.emitLibraryDTS()
	}
	return nil
}

func (e *jsLibEmitter) emitMetadata() {
	exp := e.exportPrefix()
	if e.opt.JSDoc {
		e.body.WriteString("/** @type {string} */\n")
	}
	fmt.Fprintf(&e.body, "%sconst FARI_TARGET = %s;\n", exp, jsQuote(string(spec.TargetJS)))
	fmt.Fprintf(&e.body, "%sconst FARI_ABI = %s;\n", exp, jsQuote(BackendPlanABI))
	fmt.Fprintf(&e.body, "%sconst SOURCE_SHA256 = %s;\n", exp, jsQuote(e.plan.SourceSHA256()))
	fmt.Fprintf(&e.body, "%sconst FARI_CONTRACT_SHA256 = %s;\n", exp, jsQuote(e.plan.FARIContractSHA256()))
	fmt.Fprintf(&e.body, "%sconst PLAN_JSON = %s;\n\n", exp, jsQuote(e.plan.PlanJSONString()))
	e.addExport("FARI_TARGET")
	e.addExport("FARI_ABI")
	e.addExport("SOURCE_SHA256")
	e.addExport("FARI_CONTRACT_SHA256")
	e.addExport("PLAN_JSON")
}

func (e *jsLibEmitter) emitPhrases() {
	if len(e.mod.Phrases) == 0 {
		return
	}
	names := make([]string, 0, len(e.mod.Phrases))
	for k := range e.mod.Phrases {
		names = append(names, k)
	}
	sort.Strings(names)
	e.body.WriteString("const _PHRASES = Object.freeze(Object.assign(Object.create(null), {\n")
	for _, name := range names {
		vals := e.mod.Phrases[name]
		quoted := make([]string, len(vals))
		for i, v := range vals {
			quoted[i] = jsQuote(v)
		}
		fmt.Fprintf(&e.body, "  %s: Object.freeze([%s]),\n", jsQuote(name), strings.Join(quoted, ", "))
	}
	e.body.WriteString("}));\n\n")
}

func (e *jsLibEmitter) finish() *JSOutput {
	var out bytes.Buffer
	if e.opt.JSDoc {
		out.WriteString("// @ts-check\n")
	}
	out.WriteString("// Code generated by faric from Fari source 4. DO NOT EDIT.\n")
	fmt.Fprintf(&out, "// Source SHA256: %s\n", e.plan.SourceSHA256())
	fmt.Fprintf(&out, "// Contract SHA256: %s\n", e.plan.FARIContractSHA256())
	if e.opt.Format == JSFormatIIFE {
		out.WriteString("(function (globalScope) {\n")
	}
	out.WriteString("'use strict';\n\n")
	headerLines := bytes.Count(out.Bytes(), []byte("\n"))
	out.Write(e.body.Bytes())

	if e.opt.Format == JSFormatCJS {
		out.WriteString("module.exports = Object.freeze({\n")
		for _, name := range e.exports {
			fmt.Fprintf(&out, "  %s,\n", name)
		}
		out.WriteString("});\n")
	} else if e.opt.Format == JSFormatIIFE {
		fmt.Fprintf(&out, "globalScope[%s] = Object.freeze({\n", jsQuote(e.opt.Global))
		for _, name := range e.exports {
			fmt.Fprintf(&out, "  %s,\n", name)
		}
		out.WriteString("});\n")
		out.WriteString("})(typeof globalThis !== 'undefined' ? globalThis : this);\n")
	}

	res := &JSOutput{
		Code:               out.Bytes(),
		SourceSHA256:       e.plan.SourceSHA256(),
		FARIContractSHA256: e.plan.FARIContractSHA256(),
		PlanJSON:           e.plan.PlanJSONBytes(),
	}
	if e.opt.EmitDTS {
		res.DTS = e.dts.Bytes()
	}
	if e.opt.SourceMap {
		srcName := e.opt.SourceFile
		if srcName == "" && e.mod.Source != nil && e.mod.Source.Name != "" {
			srcName = e.mod.Source.Name
		}
		if srcName == "" {
			srcName = "module.fari"
		}
		res.SourceMap = buildVLQSourceMap(srcName, headerLines, e.srcLines)
	}
	return res
}

// buildVLQSourceMap encodes line mappings into a standard Source Map v3 JSON payload.
func buildVLQSourceMap(sourceFile string, headerOffset int, entries []jsSourceMapEntry) []byte {
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].genLine < entries[j].genLine
	})
	var mappings strings.Builder
	prevGenLine := 0
	prevSrcLine := 0
	firstInLine := true
	for _, ent := range entries {
		gl := ent.genLine + headerOffset
		if gl < prevGenLine {
			continue
		}
		for prevGenLine < gl {
			mappings.WriteByte(';')
			prevGenLine++
			firstInLine = true
		}
		if !firstInLine {
			mappings.WriteByte(',')
		}
		// (genCol=0, srcIdx=0, srcLineDelta, srcCol=0)
		writeVLQ(&mappings, 0)
		writeVLQ(&mappings, 0)
		writeVLQ(&mappings, ent.srcLine-prevSrcLine)
		writeVLQ(&mappings, 0)
		prevSrcLine = ent.srcLine
		firstInLine = false
	}
	payload := struct {
		Version  int      `json:"version"`
		Sources  []string `json:"sources"`
		Names    []string `json:"names"`
		Mappings string   `json:"mappings"`
	}{
		Version:  3,
		Sources:  []string{sourceFile},
		Names:    []string{},
		Mappings: mappings.String(),
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
	return buf.Bytes()
}

const vlqAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

func writeVLQ(b *strings.Builder, v int) {
	var vlq uint64
	if v < 0 {
		vlq = uint64((-v)<<1) | 1
	} else {
		vlq = uint64(v) << 1
	}
	for {
		digit := vlq & 31
		vlq >>= 5
		if vlq > 0 {
			digit |= 32
		}
		b.WriteByte(vlqAlphabet[digit])
		if vlq == 0 {
			break
		}
	}
}

func jsQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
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
		case '<':
			b.WriteString(`\u003c`)
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func jsPascalIdent(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		r[0] = unicode.ToUpper(r[0])
		b.WriteString(string(r))
	}
	return b.String()
}

func jsCamelIdent(s string) string {
	if s == "" || s == "_" {
		return "_v"
	}
	parts := strings.Split(s, "_")
	var b strings.Builder
	first := true
	for _, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		if first {
			r[0] = unicode.ToLower(r[0])
			first = false
		} else {
			r[0] = unicode.ToUpper(r[0])
		}
		b.WriteString(string(r))
	}
	res := b.String()
	if res == "" {
		return "_v"
	}
	if jsKeywords[res] {
		return "_" + res
	}
	return res
}

func jsSafeIdent(name string) string {
	if name == "" || name == "_" {
		return "_v"
	}
	if jsKeywords[name] {
		return "_" + name
	}
	return name
}
