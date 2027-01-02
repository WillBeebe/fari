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
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs/internal/emitjsw5"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Options configures JS ES2022 and TypeScript .d.ts code generation.
type Options struct {
	Registry        *caps.Registry
	Verified        *ir.VerifyResult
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
	var (
		report *caps.AdmissionReport
		vr     *ir.VerifyResult
		diags  ir.DiagList
	)
	if opts.Verified != nil {
		vr = opts.Verified
		report, diags = reg.AdmitPreverified(prog, caps.TargetJSESM, vr)
	} else {
		report, vr, diags = reg.AdmitWithVerify(prog, caps.TargetJSESM)
	}
	out.Report = report
	out.Verify = vr
	out.Diagnostics = diags
	if report == nil || !report.Admitted || diags.HasErrors() {
		return out, diags.Err()
	}
	if prog.UsesMillion8() {
		d := ir.NewDiag(ir.ErrTarget, ir.Span{}, "target %s does not support Million8 decoding/types", caps.TargetJSESM).WithTarget(string(caps.TargetJSESM))
		out.Diagnostics = append(out.Diagnostics, d)
		return out, out.Diagnostics.Err()
	}
	if vr == nil || !vr.Valid || vr.Diagnostics.HasErrors() {
		if vr != nil && vr.Diagnostics.HasErrors() {
			out.Diagnostics = append(out.Diagnostics, vr.Diagnostics...)
		} else {
			out.Diagnostics = append(out.Diagnostics, ir.NewDiag(ir.ErrTarget, ir.Span{}, "target %s requires valid verified IR", caps.TargetJSESM).WithTarget(string(caps.TargetJSESM)))
		}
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

func checkJSUnicodeRunes(name string) bool {
	for i, r := range name {
		if i == 0 {
			if r != '_' && r != '$' && !unicode.IsLetter(r) {
				return false
			}
		} else if r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func isJSScopeBuiltin(name string) bool {
	if len(name) == 0 || len(name) > 256 || !utf8.ValidString(name) {
		return false
	}
	res, err := emitjsw5.TryIsJsScopeBuiltin(name)
	return err == nil && res
}

func resolveJSOverflow(pol ir.OverflowPolicy) ir.OverflowPolicy {
	if s, err := emitjsw5.TryResolveOverflow(string(pol)); err == nil {
		return ir.OverflowPolicy(s)
	}
	if pol == "" {
		return ir.OverflowChecked
	}
	return pol
}

func resolveJSRounding(exprRnd, typeRnd ir.RoundingMode) ir.RoundingMode {
	if s, err := emitjsw5.TryResolveRounding(string(exprRnd), string(typeRnd)); err == nil {
		return ir.RoundingMode(s)
	}
	if exprRnd != "" {
		return exprRnd
	}
	if typeRnd != "" {
		return typeRnd
	}
	return ir.RoundHalfEven
}

func resolveJSTimeUnit(u, fallback ir.TimeUnit) ir.TimeUnit {
	if s, err := emitjsw5.TryResolveTimeUnit(string(u), string(fallback)); err == nil {
		return ir.TimeUnit(s)
	}
	if u != "" {
		return u
	}
	if fallback != "" {
		return fallback
	}
	return ir.TimeMS
}

func isValidJSIdent(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	if len(name) <= 256 {
		st, err := emitjsw5.TryClassifyJsIdent(name)
		if err == nil {
			switch st.Tag {
			case "IdentValid":
				return true
			case "IdentInvalid":
				return false
			case "IdentNeedsUnicode":
				return checkJSUnicodeRunes(name)
			}
		}
	}
	// Checked fallback for valid UTF-8 identifiers > 256 bytes (no JS keyword exceeds 16 bytes).
	if strings.HasPrefix(name, "_fari") || strings.HasPrefix(name, "__fari") {
		return false
	}
	return checkJSUnicodeRunes(name)
}

func jsQuote(s string) string {
	if len(s) <= 256 && utf8.ValidString(s) {
		if res, err := emitjsw5.TryQuoteJsStr(s); err == nil && res.Ok {
			return res.Val
		}
	}
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		esc, err := emitjsw5.TryEscapeJsRune(uint32(r))
		if err == nil {
			if esc.Kind.Tag == "EscLiteral" {
				b.WriteString(esc.Text)
			} else {
				b.WriteRune(r)
			}
			continue
		}
		if r < 0x20 || r == 0x7f {
			fmt.Fprintf(&b, `\u%04x`, r)
		} else {
			b.WriteRune(r)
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
	if isPrim, err := emitjsw5.TryJsIsPrimitiveSchemaKind(string(r.Kind)); err == nil && isPrim {
		return fmt.Sprintf(`{"kind":%s}`, jsQuote(string(r.Kind)))
	}
	switch r.Kind {
	case ir.TypeFixed:
		rounding := resolveJSRounding(r.Rounding, "")
		return fmt.Sprintf(`{"kind":"Fixed","scale":%d,"precision":%d,"rounding":%s}`, r.Scale, r.Precision, jsQuote(string(rounding)))
	case ir.TypeFloat64:
		pol := em.effectiveFloatPolicy(r)
		return fmt.Sprintf(`{"kind":"Float64","nan":%s,"inf":%s,"rounding":%s}`,
			jsQuote(string(pol.NaN)), jsQuote(string(pol.Inf)), jsQuote(string(pol.Rounding)))
	case ir.TypeTimestamp, ir.TypeDuration:
		unit := resolveJSTimeUnit(r.Unit, "")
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
		form := ""
		if r.JSONClosed {
			form = `"jsonClosed":true,`
		}
		return fmt.Sprintf(`{"kind":"Record",%s"name":%s,"fields":[%s]}`, form, jsQuote(recName), strings.Join(fields, ","))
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
		form := ""
		if r.JSONString {
			form = `"jsonString":true,`
		}
		return fmt.Sprintf(`{"kind":"Choice",%s"name":%s,"variants":[%s]}`, form, jsQuote(chName), strings.Join(vars, ","))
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

func cleanIdent(s string) string {
	if len(s) <= 256 && utf8.ValidString(s) {
		if res, err := emitjsw5.TryCleanJsIdent(s); err == nil && res.Ok {
			return res.Val
		}
	}
	if s == "" {
		return "v"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func cloneStrMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneEnv(m map[string]*ir.Type) map[string]*ir.Type {
	out := make(map[string]*ir.Type, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func exprUsesPropagate(e *ir.Expr) bool {
	found := false
	ir.WalkExpr(e, func(cur *ir.Expr) bool {
		if cur.Kind == ir.ExprMakeClosure {
			return false
		}
		if cur.Kind == ir.ExprPropagate {
			found = true
			return false
		}
		return true
	})
	return found
}

func (em *emitter) inferRepeatBreakType(body *ir.Expr, label string, env map[string]*ir.Type) *ir.Type {
	if body == nil {
		return nil
	}
	var walk func(cur *ir.Expr, curEnv map[string]*ir.Type) *ir.Type
	var walkStmts func(stmts []*ir.Stmt, curEnv map[string]*ir.Type) *ir.Type
	walkStmts = func(stmts []*ir.Stmt, curEnv map[string]*ir.Type) *ir.Type {
		for _, st := range stmts {
			if st == nil {
				continue
			}
			switch st.Kind {
			case ir.StmtLet:
				if t := walk(st.Value, curEnv); t != nil {
					return t
				}
				bt := st.Type
				if bt == nil {
					bt = em.inferExpr(curEnv, st.Value)
				}
				curEnv[st.Name] = bt
			case ir.StmtAssign, ir.StmtExpr, ir.StmtReturn:
				for _, sub := range []*ir.Expr{st.Expr, st.Value} {
					if t := walk(sub, curEnv); t != nil {
						return t
					}
				}
			case ir.StmtIf:
				if t := walk(st.Cond, curEnv); t != nil {
					return t
				}
				if t := walkStmts(st.Then, cloneEnv(curEnv)); t != nil {
					return t
				}
				if t := walkStmts(st.Else, cloneEnv(curEnv)); t != nil {
					return t
				}
			case ir.StmtMatch:
				scrut := st.Expr
				if scrut == nil {
					scrut = st.Value
				}
				if t := walk(scrut, curEnv); t != nil {
					return t
				}
				scrutT := em.inferExpr(curEnv, scrut)
				for _, arm := range st.Arms {
					aEnv := cloneEnv(curEnv)
					em.bindPatternTypes(arm.Pattern, scrutT, aEnv)
					if t := walk(arm.Guard, aEnv); t != nil {
						return t
					}
					if t := walk(arm.Body, aEnv); t != nil {
						return t
					}
				}
			case ir.StmtRepeat:
				if label != "" {
					if t := walkStmts(st.Body, cloneEnv(curEnv)); t != nil {
						return t
					}
				}
			}
		}
		return nil
	}
	walk = func(cur *ir.Expr, curEnv map[string]*ir.Type) *ir.Type {
		if cur == nil || cur.Kind == ir.ExprMakeClosure {
			return nil
		}
		if cur.Kind == ir.ExprRepeat {
			if label == "" {
				return nil
			}
			rEnv := cloneEnv(curEnv)
			for _, b := range cur.Inits {
				bt := b.Type
				if bt == nil {
					bt = em.inferExpr(rEnv, b.Value)
				}
				rEnv[b.Name] = bt
			}
			return walk(cur.Body, rEnv)
		}
		if cur.Kind == ir.ExprBreak && cur.Label == label {
			if cur.Value == nil {
				return nil
			}
			bt := em.resolveType(em.inferExpr(curEnv, cur.Value))
			if bt != nil && bt.Kind != ir.TypeNever && bt.Kind != ir.TypeUnit {
				return bt
			}
			return nil
		}
		if cur.Kind == ir.ExprLet {
			if t := walk(cur.Value, curEnv); t != nil {
				return t
			}
			bt := em.letBindType(curEnv, cur)
			if cur.Body != nil {
				lEnv := cloneEnv(curEnv)
				if cur.Name != "" {
					lEnv[cur.Name] = bt
				}
				return walk(cur.Body, lEnv)
			}
			if cur.Name != "" {
				curEnv[cur.Name] = bt
			}
			return nil
		}
		if cur.Kind == ir.ExprBlock {
			bEnv := cloneEnv(curEnv)
			if t := walkStmts(cur.Stmts, bEnv); t != nil {
				return t
			}
			if t := walk(cur.Body, bEnv); t != nil {
				return t
			}
			return walk(cur.Value, bEnv)
		}
		if cur.Kind == ir.ExprMatch {
			scrut := cur.Target
			if scrut == nil {
				scrut = cur.Value
			}
			if t := walk(scrut, curEnv); t != nil {
				return t
			}
			scrutT := em.inferExpr(curEnv, scrut)
			for _, arm := range cur.Arms {
				aEnv := cloneEnv(curEnv)
				em.bindPatternTypes(arm.Pattern, scrutT, aEnv)
				if t := walk(arm.Guard, aEnv); t != nil {
					return t
				}
				if t := walk(arm.Body, aEnv); t != nil {
					return t
				}
			}
			return nil
		}
		if cur.Kind == ir.ExprFold {
			for _, sub := range []*ir.Expr{cur.Target, cur.Init} {
				if t := walk(sub, curEnv); t != nil {
					return t
				}
			}
			fEnv := cloneEnv(curEnv)
			if cur.AccVar != "" {
				fEnv[cur.AccVar] = em.inferExpr(curEnv, cur.Init)
			}
			if tSeq := em.resolveType(em.inferExpr(curEnv, cur.Target)); tSeq != nil && cur.ElemVar != "" {
				if tSeq.Kind == ir.TypeMap {
					fEnv[cur.ElemVar] = ir.TTuple(tSeq.Key, tSeq.Elem)
				} else {
					fEnv[cur.ElemVar] = tSeq.Elem
				}
			}
			return walk(cur.Step, fEnv)
		}
		for _, sub := range []*ir.Expr{cur.Target, cur.Cond, cur.Then, cur.Else, cur.Value, cur.Left, cur.Right, cur.Body, cur.Init, cur.Closure, cur.KeyFn} {
			if t := walk(sub, curEnv); t != nil {
				return t
			}
		}
		for _, a := range cur.Args {
			if t := walk(a, curEnv); t != nil {
				return t
			}
		}
		for _, fi := range cur.Fields {
			if t := walk(fi.Value, curEnv); t != nil {
				return t
			}
		}
		return nil
	}
	return walk(body, cloneEnv(env))
}

func (em *emitter) bindPatternTypes(p *ir.Pattern, t *ir.Type, env map[string]*ir.Type) {
	if p == nil {
		return
	}
	rt := em.resolveType(t)
	switch p.Kind {
	case ir.PatVar:
		env[p.Name] = rt
	case ir.PatTuple:
		if rt != nil && rt.Kind == ir.TypeTuple {
			for i, s := range p.Sub {
				if i < len(rt.Elems) {
					em.bindPatternTypes(s, rt.Elems[i], env)
				}
			}
		}
	case ir.PatRecord:
		if rt != nil && rt.Kind == ir.TypeRecord {
			fmap := make(map[string]*ir.Type, len(rt.Fields))
			for _, f := range rt.Fields {
				fmap[f.Name] = f.Type
			}
			for _, fp := range p.Fields {
				em.bindPatternTypes(fp.Pattern, fmap[fp.Name], env)
			}
		}
	case ir.PatChoice:
		if (rt == nil || rt.Kind != ir.TypeChoice) && p.TypeName != "" {
			rt = em.resolveType(ir.TNamed(p.TypeName))
		}
		if rt != nil && rt.Kind == ir.TypeChoice {
			for _, v := range rt.Variants {
				if v.Name == p.Name {
					for i, s := range p.Sub {
						if i < len(v.Fields) {
							em.bindPatternTypes(s, v.Fields[i].Type, env)
						}
					}
					fmap := make(map[string]*ir.Type, len(v.Fields))
					for _, f := range v.Fields {
						fmap[f.Name] = f.Type
					}
					for _, fp := range p.Fields {
						em.bindPatternTypes(fp.Pattern, fmap[fp.Name], env)
					}
					break
				}
			}
		}
	case ir.PatSome:
		if rt != nil && rt.Kind == ir.TypeOption && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Elem, env)
		}
	case ir.PatOk:
		if rt != nil && rt.Kind == ir.TypeResult && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Elem, env)
		}
	case ir.PatErr:
		if rt != nil && rt.Kind == ir.TypeResult && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Err, env)
		}
	case ir.PatJsonPresence:
		if rt != nil && rt.Kind == ir.TypeJsonPresence && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Elem, env)
		} else if len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt, env)
		}
	}
}

func exprAlwaysTransfersControl(e *ir.Expr) bool {
	if e == nil {
		return false
	}
	cls, err := emitjsw5.TryJsCtrlExprKind(string(e.Kind))
	if err != nil {
		return false
	}
	switch cls {
	case 1:
		return true
	case 2:
		if exprAlwaysTransfersControl(e.Value) {
			return true
		}
		return e.Body != nil && exprAlwaysTransfersControl(e.Body)
	case 3:
		if stmtsAlwaysTransferControl(e.Stmts) {
			return true
		}
		if e.Body != nil {
			return exprAlwaysTransfersControl(e.Body)
		}
		if e.Value != nil {
			return exprAlwaysTransfersControl(e.Value)
		}
		return false
	case 4:
		return e.Else != nil && exprAlwaysTransfersControl(e.Then) && exprAlwaysTransfersControl(e.Else)
	case 5:
		if len(e.Arms) == 0 {
			return false
		}
		for _, arm := range e.Arms {
			if arm.Guard != nil || !exprAlwaysTransfersControl(arm.Body) {
				return false
			}
		}
		return true
	}
	return false
}

func stmtAlwaysTransfersControl(st *ir.Stmt) bool {
	if st == nil {
		return false
	}
	cls, err := emitjsw5.TryJsCtrlStmtKind(string(st.Kind))
	if err != nil {
		return false
	}
	switch cls {
	case 1:
		return true
	case 2:
		e := st.Expr
		if e == nil {
			e = st.Value
		}
		return exprAlwaysTransfersControl(e)
	case 3:
		return exprAlwaysTransfersControl(st.Value)
	case 4:
		return len(st.Else) > 0 && stmtsAlwaysTransferControl(st.Then) && stmtsAlwaysTransferControl(st.Else)
	case 5:
		if len(st.Arms) == 0 {
			return false
		}
		for _, arm := range st.Arms {
			if arm.Guard != nil || !exprAlwaysTransfersControl(arm.Body) {
				return false
			}
		}
		return true
	}
	return false
}

func stmtsAlwaysTransferControl(stmts []*ir.Stmt) bool {
	for _, st := range stmts {
		if stmtAlwaysTransfersControl(st) {
			return true
		}
	}
	return false
}
