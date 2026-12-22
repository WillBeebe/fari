// Package emitjs compiles verified Fari 5 Application IR programs (fari.application/1)
// into 100% standalone ES2022 JavaScript modules (.mjs) and TypeScript declarations (.d.ts).
// Every emission is strictly gated through caps.Admit(..., caps.TargetJSESM) and fails closed
// at exact IR source spans on unsupported features, types, effects, or reserved identifiers.
package emitjs

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Options configures JS ES2022 and TypeScript .d.ts code generation.
type Options struct {
	Registry        *caps.Registry
	SourceComments  bool
	IncludeMetadata bool
	SkipDTS         bool
}

// Output holds the emitted ES2022 module, TypeScript definitions, capability report,
// verification digests, and any diagnostics.
type Output struct {
	JS          []byte
	DTS         []byte
	Report      *caps.AdmissionReport
	Verify      *ir.VerifyResult
	Diagnostics ir.DiagList
}

// EmitDefault compiles prog using default emission options.
func EmitDefault(prog *ir.Program) (*Output, error) {
	return Emit(prog, Options{
		IncludeMetadata: true,
	})
}

// Emit verifies prog via ir.Verify and gates it through caps.Admit(..., caps.TargetJSESM)
// before emitting standalone ES2022 (.mjs) and TypeScript (.d.ts) outputs.
func Emit(prog *ir.Program, opts Options) (*Output, error) {
	out := &Output{}
	if prog == nil {
		out.Diagnostics.Add(ir.NewDiag(ir.ErrSyntax, ir.Span{}, "nil ir.Program"))
		return out, out.Diagnostics.Err()
	}

	reg := opts.Registry
	if reg == nil {
		reg = caps.Default()
	}
	report, diags := reg.Admit(prog, caps.TargetJSESM)
	out.Report = report
	out.Diagnostics = diags
	if report == nil || !report.Admitted || diags.HasErrors() {
		return out, diags.Err()
	}

	vr, vdiags := ir.Verify(prog)
	out.Verify = vr
	if vdiags.HasErrors() {
		out.Diagnostics = append(out.Diagnostics, vdiags...)
		return out, out.Diagnostics.Err()
	}

	em := newEmitter(prog, vr, opts)
	em.collectClosures()

	var jsBuf bytes.Buffer
	em.emitHeader(&jsBuf)
	jsBuf.WriteString(jsRuntimePrelude)
	jsBuf.WriteByte('\n')

	if prog.Profile.MaxLoopSteps > 0 {
		fmt.Fprintf(&jsBuf, "const _FARI_MAX_LOOP_STEPS = %dn;\n", prog.Profile.MaxLoopSteps)
	} else {
		jsBuf.WriteString("const _FARI_MAX_LOOP_STEPS = 0n;\n")
	}
	if prog.Profile.MaxAllocBytes > 0 {
		fmt.Fprintf(&jsBuf, "const _FARI_MAX_ALLOC_BYTES = %dn;\n\n", prog.Profile.MaxAllocBytes)
	} else {
		jsBuf.WriteString("const _FARI_MAX_ALLOC_BYTES = 0n;\n\n")
	}

	var bodyBuf bytes.Buffer
	em.emitTypeDescriptors(&bodyBuf)
	em.emitClosures(&bodyBuf)
	for i := range prog.Functions {
		em.emitFunction(&bodyBuf, &prog.Functions[i])
	}

	if em.diags.HasErrors() {
		out.Diagnostics = append(out.Diagnostics, em.diags...)
		return out, out.Diagnostics.Err()
	}
	em.emitSchemaConstants(&jsBuf)
	jsBuf.Write(bodyBuf.Bytes())
	out.JS = jsBuf.Bytes()

	if !opts.SkipDTS {
		dtsBytes, dtsDiags := emitDTS(prog, vr, opts)
		if dtsDiags.HasErrors() {
			out.Diagnostics = append(out.Diagnostics, dtsDiags...)
			return out, out.Diagnostics.Err()
		}
		out.DTS = dtsBytes
	}

	return out, nil
}

var jsStrictKeywords = map[string]bool{
	"arguments": true, "await": true, "break": true, "case": true, "catch": true,
	"class": true, "const": true, "continue": true, "debugger": true, "default": true,
	"delete": true, "do": true, "else": true, "enum": true, "eval": true,
	"export": true, "extends": true, "false": true, "finally": true, "for": true,
	"function": true, "if": true, "implements": true, "import": true, "in": true,
	"instanceof": true, "interface": true, "let": true, "new": true, "null": true,
	"package": true, "private": true, "protected": true, "public": true, "return": true,
	"static": true, "super": true, "switch": true, "this": true, "throw": true,
	"true": true, "try": true, "typeof": true, "var": true, "void": true,
	"while": true, "with": true, "yield": true, "undefined": true, "NaN": true,
	"Infinity": true, "globalThis": true, "Object": true, "Array": true, "Math": true,
	"BigInt": true, "Number": true, "String": true, "Boolean": true, "Uint8Array": true,
	"Error": true, "RegExp": true, "JSON": true, "FariRuntimeError": true,
}

func isValidJSIdent(name string) bool {
	if name == "" || jsStrictKeywords[name] || strings.HasPrefix(name, "_fari") || strings.HasPrefix(name, "__fari") {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if r != '_' && r != '$' && !unicode.IsLetter(r) {
				return false
			}
		} else {
			if r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return false
			}
		}
	}
	return true
}

func jsQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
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

func propAccess(obj, name string) string {
	if isValidJSIdent(name) {
		return obj + "." + name
	}
	return obj + "[" + jsQuote(name) + "]"
}

func propKey(name string) string {
	if isValidJSIdent(name) {
		return name
	}
	return jsQuote(name)
}

func (em *emitter) emitHeader(buf *bytes.Buffer) {
	if !em.opts.IncludeMetadata {
		return
	}
	buf.WriteString("// Code generated by fari5app/emitjs (ES2022 standalone module). DO NOT EDIT.\n")
	fmt.Fprintf(buf, "// module: %s | abi: %s | edition: %s\n", em.prog.Module, em.prog.ABI, em.prog.Edition)
	if em.verify != nil {
		fmt.Fprintf(buf, "// source_digest: %s\n", em.verify.SourceDigest)
		fmt.Fprintf(buf, "// interface_digest: %s\n", em.verify.InterfaceDigest)
		fmt.Fprintf(buf, "// plan_digest: %s\n", em.verify.PlanDigest)
	}
	buf.WriteByte('\n')
}

func (em *emitter) schemaRef(t *ir.Type) string {
	if t == nil {
		return "null"
	}
	if t.Kind == ir.TypeNamed && t.Name != "" && em.prog.LookupType(t.Name) != nil {
		return fmt.Sprintf("_FARI_TYPES[%s]", jsQuote(t.Name))
	}
	if t.Name != "" && (t.Kind == ir.TypeRecord || t.Kind == ir.TypeChoice) && em.prog.LookupType(t.Name) != nil {
		return fmt.Sprintf("_FARI_TYPES[%s]", jsQuote(t.Name))
	}
	raw := em.typeSchemaJSON(t, map[string]bool{})
	if id, ok := em.schemaByJSON[raw]; ok {
		return id
	}
	id := fmt.Sprintf("_FARI_SCH_%d", len(em.schemaList))
	em.schemaByJSON[raw] = id
	em.schemaList = append(em.schemaList, schemaEntry{id: id, rawJSON: raw})
	return id
}

func (em *emitter) emitSchemaConstants(buf *bytes.Buffer) {
	if len(em.schemaList) == 0 {
		return
	}
	for _, s := range em.schemaList {
		fmt.Fprintf(buf, "const %s = %s;\n", s.id, s.rawJSON)
	}
	buf.WriteByte('\n')
}

func (em *emitter) emitTypeDescriptors(buf *bytes.Buffer) {
	if len(em.prog.Types) == 0 {
		buf.WriteString("const _FARI_TYPES = Object.create(null);\n\n")
		return
	}
	buf.WriteString("const _FARI_TYPES = Object.create(null);\n")
	for _, td := range em.prog.Types {
		if td.Body == nil {
			continue
		}
		fmt.Fprintf(buf, "_FARI_TYPES[%s] = %s;\n", jsQuote(td.Name), em.typeSchemaJSONNamed(td.Body, td.Name, map[string]bool{}))
	}
	buf.WriteByte('\n')
}

func (em *emitter) typeSchemaJSON(t *ir.Type, seen map[string]bool) string {
	if t != nil && t.Kind == ir.TypeNamed && t.Name != "" && em.prog.LookupType(t.Name) != nil {
		return fmt.Sprintf(`{"kind":"Named","name":%s}`, jsQuote(t.Name))
	}
	return em.typeSchemaJSONNamed(t, "", seen)
}

func (em *emitter) typeSchemaJSONNamed(t *ir.Type, declName string, seen map[string]bool) string {
	r := em.resolveType(t)
	if r == nil {
		return `{"kind":"Unit"}`
	}
	if t != nil && t.Kind == ir.TypeNamed {
		if seen[t.Name] {
			return fmt.Sprintf(`{"kind":"Named","name":%s}`, jsQuote(t.Name))
		}
		seen[t.Name] = true
		defer delete(seen, t.Name)
	}
	switch r.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool, ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return fmt.Sprintf(`{"kind":%s}`, jsQuote(string(r.Kind)))
	case ir.TypeFixed:
		rounding := r.Rounding
		if rounding == "" {
			rounding = ir.RoundHalfEven
		}
		return fmt.Sprintf(`{"kind":"Fixed","scale":%d,"precision":%d,"rounding":%s}`, r.Scale, r.Precision, jsQuote(string(rounding)))
	case ir.TypeFloat64:
		pol := ir.DefaultFloat64Policy()
		if r.Float != nil {
			pol = *r.Float
		}
		return fmt.Sprintf(`{"kind":"Float64","nan":%s,"inf":%s,"rounding":%s}`,
			jsQuote(string(pol.NaN)), jsQuote(string(pol.Inf)), jsQuote(string(pol.Rounding)))
	case ir.TypeTimestamp, ir.TypeDuration:
		unit := r.Unit
		if unit == "" {
			unit = ir.TimeMS
		}
		return fmt.Sprintf(`{"kind":%s,"unit":%s}`, jsQuote(string(r.Kind)), jsQuote(string(unit)))
	case ir.TypeUtf8, ir.TypeBytes:
		return fmt.Sprintf(`{"kind":%s,"min":%d,"max":%d}`, jsQuote(string(r.Kind)), r.Min, r.Max)
	case ir.TypeSeq:
		return fmt.Sprintf(`{"kind":"Seq","min":%d,"max":%d,"elem":%s}`, r.Min, r.Max, em.typeSchemaJSON(r.Elem, seen))
	case ir.TypeMap:
		return fmt.Sprintf(`{"kind":"Map","max":%d,"key":%s,"elem":%s}`, r.Max, em.typeSchemaJSON(r.Key, seen), em.typeSchemaJSON(r.Elem, seen))
	case ir.TypeSet, ir.TypeQueue:
		return fmt.Sprintf(`{"kind":%s,"max":%d,"elem":%s}`, jsQuote(string(r.Kind)), r.Max, em.typeSchemaJSON(r.Elem, seen))
	case ir.TypePQueue:
		order := r.Order
		if order == "" {
			order = ir.OrderAsc
		}
		return fmt.Sprintf(`{"kind":"PQueue","max":%d,"order":%s,"elem":%s,"priority":%s}`,
			r.Max, jsQuote(string(order)), em.typeSchemaJSON(r.Elem, seen), em.typeSchemaJSON(r.Priority, seen))
	case ir.TypeArena:
		return fmt.Sprintf(`{"kind":"Arena","name":%s,"max":%d,"elem":%s}`, jsQuote(r.Name), r.Max, em.typeSchemaJSON(r.Elem, seen))
	case ir.TypeRef:
		return fmt.Sprintf(`{"kind":"Ref","name":%s,"elem":%s}`, jsQuote(r.Name), em.typeSchemaJSON(r.Elem, seen))
	case ir.TypeOption, ir.TypeJsonPresence:
		return fmt.Sprintf(`{"kind":%s,"elem":%s}`, jsQuote(string(r.Kind)), em.typeSchemaJSON(r.Elem, seen))
	case ir.TypeResult:
		return fmt.Sprintf(`{"kind":"Result","elem":%s,"err":%s}`, em.typeSchemaJSON(r.Elem, seen), em.typeSchemaJSON(r.Err, seen))
	case ir.TypeJsonValue:
		return fmt.Sprintf(`{"kind":"JsonValue","maxDepth":%d,"max":%d}`, r.MaxDepth, r.Max)
	case ir.TypeTuple:
		parts := make([]string, len(r.Elems))
		for i, el := range r.Elems {
			parts[i] = em.typeSchemaJSON(el, seen)
		}
		return fmt.Sprintf(`{"kind":"Tuple","elems":[%s]}`, strings.Join(parts, ","))
	case ir.TypeRecord:
		recName := r.Name
		if recName == "" {
			recName = declName
		}
		if recName != "" {
			if seen[recName] {
				return fmt.Sprintf(`{"kind":"Named","name":%s}`, jsQuote(recName))
			}
			seen[recName] = true
			defer delete(seen, recName)
		}
		fields := make([]string, len(r.Fields))
		for i, f := range r.Fields {
			jname := f.JsonName
			if jname == "" {
				jname = f.Name
			}
			fields[i] = fmt.Sprintf(`{"name":%s,"jsonName":%s,"omitIfMissing":%t,"type":%s}`,
				jsQuote(f.Name), jsQuote(jname), f.OmitIfMissing, em.typeSchemaJSON(f.Type, seen))
		}
		return fmt.Sprintf(`{"kind":"Record","name":%s,"fields":[%s]}`, jsQuote(recName), strings.Join(fields, ","))
	case ir.TypeChoice:
		chName := r.Name
		if chName == "" {
			chName = declName
		}
		if chName != "" {
			if seen[chName] {
				return fmt.Sprintf(`{"kind":"Named","name":%s}`, jsQuote(chName))
			}
			seen[chName] = true
			defer delete(seen, chName)
		}
		vars := make([]string, len(r.Variants))
		for i, v := range r.Variants {
			vfields := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				jname := f.JsonName
				if jname == "" {
					jname = f.Name
				}
				vfields[j] = fmt.Sprintf(`{"name":%s,"jsonName":%s,"omitIfMissing":%t,"type":%s}`,
					jsQuote(f.Name), jsQuote(jname), f.OmitIfMissing, em.typeSchemaJSON(f.Type, seen))
			}
			vars[i] = fmt.Sprintf(`{"name":%s,"tag":%d,"fields":[%s]}`, jsQuote(v.Name), v.Tag, strings.Join(vfields, ","))
		}
		return fmt.Sprintf(`{"kind":"Choice","name":%s,"variants":[%s]}`, jsQuote(chName), strings.Join(vars, ","))
	case ir.TypeClosure:
		vars := make([]string, len(r.ClosureVariants))
		for i, cv := range r.ClosureVariants {
			vfields := make([]string, len(cv.EnvFields))
			for j, f := range cv.EnvFields {
				vfields[j] = fmt.Sprintf(`{"name":%s,"type":%s}`, jsQuote(f.Name), em.typeSchemaJSON(f.Type, seen))
			}
			vars[i] = fmt.Sprintf(`{"tag":%s,"fields":[%s]}`, jsQuote(cv.Tag), strings.Join(vfields, ","))
		}
		return fmt.Sprintf(`{"kind":"Closure","tag":%s,"variants":[%s]}`, jsQuote(r.ClosureTag), strings.Join(vars, ","))
	default:
		return `{"kind":"Unit"}`
	}
}
