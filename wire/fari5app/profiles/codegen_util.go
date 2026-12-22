package profiles

import (
	"fmt"
	"go/format"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type emitContext struct {
	prog      *ir.Program
	pkgName   string
	selected  []ProfileKind
	verifyRes *ir.VerifyResult
}

func newEmitContext(prog *ir.Program, pkgName string, selected []ProfileKind, verifyRes *ir.VerifyResult) *emitContext {
	return &emitContext{
		prog:      prog,
		pkgName:   pkgName,
		selected:  selected,
		verifyRes: verifyRes,
	}
}

func (c *emitContext) hasProfile(p ProfileKind) bool {
	for _, s := range c.selected {
		if s == p {
			return true
		}
	}
	return false
}

func formatGoFile(name string, src []byte) ([]byte, error) {
	formatted, err := format.Source(src)
	if err != nil {
		return nil, fmt.Errorf("gofmt %s failed: %w\n--- source ---\n%s", name, err, string(src))
	}
	return formatted, nil
}

func sanitizeGoPackage(module string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(module) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && b.Len() > 0) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "fariapp"
	}
	res := b.String()
	if isGoKeyword(res) {
		res += "app"
	}
	return res
}

func isValidGoIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !unicode.IsLetter(r) && r != '_' {
				return false
			}
		} else {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
				return false
			}
		}
	}
	return true
}

func isGoKeyword(s string) bool {
	switch s {
	case "break", "case", "chan", "const", "continue", "default", "defer", "else",
		"fallthrough", "for", "func", "go", "goto", "if", "import", "interface",
		"map", "package", "range", "return", "select", "struct", "switch", "type", "var":
		return true
	default:
		return false
	}
}

// goExported converts snake_case / kebab-case / dot.case into a Go exported PascalCase identifier.
func goExported(name string) string {
	if name == "" {
		return "Unnamed"
	}
	var parts []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			parts = append(parts, cur.String())
			cur.Reset()
		}
	}
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(parts) == 0 {
		return "Unnamed"
	}
	var out strings.Builder
	for _, p := range parts {
		runes := []rune(p)
		if len(runes) == 0 {
			continue
		}
		upper := strings.ToUpper(p)
		switch upper {
		case "ID", "URL", "HTTP", "RPC", "JSON", "CLI", "API", "SQL", "KV", "MS", "NS", "US", "UTC", "CAS", "SHA256":
			out.WriteString(upper)
		default:
			runes[0] = unicode.ToUpper(runes[0])
			out.WriteString(string(runes))
		}
	}
	res := out.String()
	if len(res) > 0 && unicode.IsDigit(rune(res[0])) {
		res = "X" + res
	}
	return res
}

// goUnexported converts a name into a valid unexported camelCase Go identifier.
func goUnexported(name string) string {
	exp := goExported(name)
	runes := []rune(exp)
	if len(runes) == 0 {
		return "v"
	}
	runes[0] = unicode.ToLower(runes[0])
	res := string(runes)
	if isGoKeyword(res) {
		res += "Val"
	}
	return res
}

// jsCamel converts snake_case / kebab-case to JavaScript/TypeScript camelCase.
func jsCamel(name string) string {
	exp := goExported(name)
	runes := []rune(exp)
	if len(runes) == 0 {
		return "fn"
	}
	// Lowercase leading acronym cleanly (e.g. ID -> id, HTTPClient -> httpClient)
	i := 0
	for i < len(runes) && unicode.IsUpper(runes[i]) {
		if i > 0 && i+1 < len(runes) && unicode.IsLower(runes[i+1]) {
			break
		}
		runes[i] = unicode.ToLower(runes[i])
		i++
	}
	res := string(runes)
	switch res {
	case "default", "delete", "class", "function", "import", "export", "return", "switch", "case", "new", "in", "of":
		res += "Op"
	}
	return res
}

// goTypeExpr maps an *ir.Type to its standalone Go type expression.
func (c *emitContext) goTypeExpr(t *ir.Type) string {
	if t == nil {
		return "struct{}"
	}
	switch t.Kind {
	case ir.TypeUnit, ir.TypeNever:
		return "struct{}"
	case ir.TypeBool:
		return "bool"
	case ir.TypeInt8:
		return "int8"
	case ir.TypeInt16:
		return "int16"
	case ir.TypeInt32:
		return "int32"
	case ir.TypeInt64, ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration:
		return "int64"
	case ir.TypeUInt8:
		return "uint8"
	case ir.TypeUInt16:
		return "uint16"
	case ir.TypeUInt32:
		return "uint32"
	case ir.TypeUInt64:
		return "uint64"
	case ir.TypeFloat64:
		return "float64"
	case ir.TypeUtf8:
		return "string"
	case ir.TypeBytes:
		return "[]byte"
	case ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypePQueue, ir.TypeArena:
		return "[]" + c.goTypeExpr(t.Elem)
	case ir.TypeMap:
		return "map[" + c.goTypeExpr(t.Key) + "]" + c.goTypeExpr(t.Elem)
	case ir.TypeOption:
		return "*" + c.goTypeExpr(t.Elem)
	case ir.TypeRef:
		return "uint64"
	case ir.TypeJsonValue:
		return "any"
	case ir.TypeJsonPresence:
		return fmt.Sprintf("JsonPresence[%s]", c.goTypeExpr(t.Elem))
	case ir.TypeResult:
		return fmt.Sprintf("ResultValue[%s, %s]", c.goTypeExpr(t.Elem), c.goTypeExpr(t.Err))
	case ir.TypeNamed:
		return goExported(t.Name)
	case ir.TypeRecord:
		if t.Name != "" && c.prog.LookupType(t.Name) != nil {
			return goExported(t.Name)
		}
		var b strings.Builder
		b.WriteString("struct {\n")
		for _, f := range t.Fields {
			jn := f.JsonName
			if jn == "" {
				jn = f.Name
			}
			tag := jn
			if f.OmitIfMissing {
				tag += ",omitempty"
			}
			fmt.Fprintf(&b, "\t%s %s `json:%q`\n", goExported(f.Name), c.goTypeExpr(f.Type), tag)
		}
		b.WriteString("}")
		return b.String()
	case ir.TypeChoice:
		if t.Name != "" && c.prog.LookupType(t.Name) != nil {
			return goExported(t.Name)
		}
		return "struct { Tag string `json:\"tag\"` }"
	case ir.TypeTuple:
		var b strings.Builder
		b.WriteString("struct {\n")
		for i, e := range t.Elems {
			fmt.Fprintf(&b, "\tF%d %s `json:\"f%d\"`\n", i, c.goTypeExpr(e), i)
		}
		b.WriteString("}")
		return b.String()
	case ir.TypeTicket, ir.TypeActorRef, ir.TypeContinuation:
		return "string"
	default:
		return "any"
	}
}

// tsTypeExpr maps an *ir.Type to its TypeScript declaration type expression.
// Matches caps.TargetJSESM NumericSemantics: Int64/UInt64/Fixed/Timestamp/Duration use bigint | number JSON wire representation.
func (c *emitContext) tsTypeExpr(t *ir.Type) string {
	if t == nil {
		return "Record<string, never>"
	}
	switch t.Kind {
	case ir.TypeUnit:
		return "Record<string, never>"
	case ir.TypeNever:
		return "never"
	case ir.TypeBool:
		return "boolean"
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeFloat64:
		return "number"
	case ir.TypeInt64, ir.TypeUInt64, ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration:
		// Exact 64-bit integer values support bigint locally and number/string over JSON wire.
		return "bigint | number"
	case ir.TypeUtf8, ir.TypeBytes, ir.TypeTicket, ir.TypeActorRef, ir.TypeContinuation:
		return "string"
	case ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypePQueue, ir.TypeArena:
		return fmt.Sprintf("Array<%s>", c.tsTypeExpr(t.Elem))
	case ir.TypeMap:
		return fmt.Sprintf("Record<string, %s>", c.tsTypeExpr(t.Elem))
	case ir.TypeOption:
		return fmt.Sprintf("(%s) | null", c.tsTypeExpr(t.Elem))
	case ir.TypeResult:
		return fmt.Sprintf("{ ok: true; value: %s } | { ok: false; error: %s }", c.tsTypeExpr(t.Elem), c.tsTypeExpr(t.Err))
	case ir.TypeJsonValue:
		return "unknown"
	case ir.TypeJsonPresence:
		return fmt.Sprintf("{ state: \"missing\" | \"null\" | \"value\"; value?: %s }", c.tsTypeExpr(t.Elem))
	case ir.TypeNamed:
		return goExported(t.Name)
	case ir.TypeRecord:
		if t.Name != "" && c.prog.LookupType(t.Name) != nil {
			return goExported(t.Name)
		}
		var parts []string
		for _, f := range t.Fields {
			jn := f.JsonName
			if jn == "" {
				jn = f.Name
			}
			opt := ""
			if f.OmitIfMissing {
				opt = "?"
			}
			parts = append(parts, fmt.Sprintf("%s%s: %s", jn, opt, c.tsTypeExpr(f.Type)))
		}
		return "{ " + strings.Join(parts, "; ") + " }"
	case ir.TypeChoice:
		if t.Name != "" && c.prog.LookupType(t.Name) != nil {
			return goExported(t.Name)
		}
		var parts []string
		for _, v := range t.Variants {
			parts = append(parts, fmt.Sprintf("{ tag: %q }", v.Name))
		}
		return strings.Join(parts, " | ")
	case ir.TypeTuple:
		var parts []string
		for _, e := range t.Elems {
			parts = append(parts, c.tsTypeExpr(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return "unknown"
	}
}

// emitValidateCheck emits standalone Go validation statements for value expr `valExpr` of type `t`.
func (c *emitContext) emitValidateCheck(b *strings.Builder, valExpr string, fieldPath string, t *ir.Type, depth int) {
	if t == nil {
		return
	}
	rt := resolveType(c.prog, t)
	if t.Kind == ir.TypeNamed && c.prog.LookupType(t.Name) != nil {
		fmt.Fprintf(b, "if err := %s.Validate(); err != nil {\n\treturn fmt.Errorf(\"%s: %%w\", err)\n}\n", valExpr, fieldPath)
		return
	}
	if rt == nil {
		return
	}
	switch rt.Kind {
	case ir.TypeUtf8:
		fmt.Fprintf(b, "if !utf8.ValidString(%s) {\n\treturn fmt.Errorf(\"%s: invalid utf-8\")\n}\n", valExpr, fieldPath)
		if rt.Min > 0 {
			fmt.Fprintf(b, "if uint64(len(%s)) < %d {\n\treturn fmt.Errorf(\"%s: byte length %%d below minimum %d\", len(%s))\n}\n", valExpr, rt.Min, fieldPath, rt.Min, valExpr)
		}
		if rt.Max > 0 {
			fmt.Fprintf(b, "if uint64(len(%s)) > %d {\n\treturn fmt.Errorf(\"%s: byte length %%d exceeds maximum %d\", len(%s))\n}\n", valExpr, rt.Max, fieldPath, rt.Max, valExpr)
		}
	case ir.TypeBytes:
		if rt.Min > 0 {
			fmt.Fprintf(b, "if uint64(len(%s)) < %d {\n\treturn fmt.Errorf(\"%s: byte length %%d below minimum %d\", len(%s))\n}\n", valExpr, rt.Min, fieldPath, rt.Min, valExpr)
		}
		if rt.Max > 0 {
			fmt.Fprintf(b, "if uint64(len(%s)) > %d {\n\treturn fmt.Errorf(\"%s: byte length %%d exceeds maximum %d\", len(%s))\n}\n", valExpr, rt.Max, fieldPath, rt.Max, valExpr)
		}
	case ir.TypeFloat64:
		if rt.Float != nil {
			if rt.Float.NaN == ir.NaNReject {
				fmt.Fprintf(b, "if math.IsNaN(%s) {\n\treturn fmt.Errorf(\"%s: NaN rejected by float64 policy\")\n}\n", valExpr, fieldPath)
			}
			if rt.Float.Inf == ir.InfReject {
				fmt.Fprintf(b, "if math.IsInf(%s, 0) {\n\treturn fmt.Errorf(\"%s: Inf rejected by float64 policy\")\n}\n", valExpr, fieldPath)
			}
		}
	case ir.TypeSeq, ir.TypeSet, ir.TypeQueue, ir.TypePQueue, ir.TypeArena:
		if rt.Min > 0 {
			fmt.Fprintf(b, "if uint64(len(%s)) < %d {\n\treturn fmt.Errorf(\"%s: length %%d below minimum %d\", len(%s))\n}\n", valExpr, rt.Min, fieldPath, rt.Min, valExpr)
		}
		if rt.Max > 0 {
			fmt.Fprintf(b, "if uint64(len(%s)) > %d {\n\treturn fmt.Errorf(\"%s: length %%d exceeds maximum %d\", len(%s))\n}\n", valExpr, rt.Max, fieldPath, rt.Max, valExpr)
		}
		idxVar := fmt.Sprintf("i%d", depth)
		elVar := fmt.Sprintf("el%d", depth)
		var inner strings.Builder
		c.emitValidateCheck(&inner, elVar, fieldPath+"[elem]", rt.Elem, depth+1)
		if inner.Len() > 0 {
			fmt.Fprintf(b, "for %s, %s := range %s {\n\t_ = %s\n%s}\n", idxVar, elVar, valExpr, idxVar, inner.String())
		}
	case ir.TypeMap:
		if rt.Max > 0 {
			fmt.Fprintf(b, "if uint64(len(%s)) > %d {\n\treturn fmt.Errorf(\"%s: map size %%d exceeds maximum %d\", len(%s))\n}\n", valExpr, rt.Max, fieldPath, rt.Max, valExpr)
		}
		kVar := fmt.Sprintf("k%d", depth)
		vVar := fmt.Sprintf("v%d", depth)
		var inner strings.Builder
		c.emitValidateCheck(&inner, kVar, fieldPath+"[key]", rt.Key, depth+1)
		c.emitValidateCheck(&inner, vVar, fieldPath+"[val]", rt.Elem, depth+1)
		if inner.Len() > 0 {
			fmt.Fprintf(b, "for %s, %s := range %s {\n\t_, _ = %s, %s\n%s}\n", kVar, vVar, valExpr, kVar, vVar, inner.String())
		}
	case ir.TypeOption:
		var inner strings.Builder
		c.emitValidateCheck(&inner, "*"+valExpr, fieldPath, rt.Elem, depth+1)
		if inner.Len() > 0 {
			fmt.Fprintf(b, "if %s != nil {\n%s}\n", valExpr, inner.String())
		}
	case ir.TypeResult:
		var okInner, errInner strings.Builder
		c.emitValidateCheck(&okInner, valExpr+".Ok", fieldPath+".ok", rt.Elem, depth+1)
		c.emitValidateCheck(&errInner, valExpr+".Err", fieldPath+".err", rt.Err, depth+1)
		if okInner.Len() > 0 || errInner.Len() > 0 {
			fmt.Fprintf(b, "if %s.IsOk {\n%s} else {\n%s}\n", valExpr, okInner.String(), errInner.String())
		}
	case ir.TypeJsonPresence:
		fmt.Fprintf(b, "switch %s.State {\ncase \"missing\", \"null\":\ncase \"value\":\n\tif %s.Value == nil {\n\t\treturn fmt.Errorf(\"%s: state=value requires non-nil value\")\n\t}\n", valExpr, valExpr, fieldPath)
		c.emitValidateCheck(b, "*"+valExpr+".Value", fieldPath+".value", rt.Elem, depth+1)
		fmt.Fprintf(b, "default:\n\treturn fmt.Errorf(\"%s: invalid JsonPresence state %%q\", %s.State)\n}\n", fieldPath, valExpr)
	case ir.TypeRecord:
		for _, f := range rt.Fields {
			c.emitValidateCheck(b, valExpr+"."+goExported(f.Name), fieldPath+"."+f.Name, f.Type, depth+1)
		}
	case ir.TypeChoice:
		if len(rt.Variants) > 0 {
			fmt.Fprintf(b, "switch %s.Tag {\ncase ", valExpr)
			tags := make([]string, len(rt.Variants))
			for i, v := range rt.Variants {
				tags[i] = fmt.Sprintf("%q", v.Name)
			}
			b.WriteString(strings.Join(tags, ", "))
			fmt.Fprintf(b, ":\ndefault:\n\treturn fmt.Errorf(\"%s: unknown choice tag %%q\", %s.Tag)\n}\n", fieldPath, valExpr)
		}
	case ir.TypeTuple:
		for i, e := range rt.Elems {
			c.emitValidateCheck(b, fmt.Sprintf("%s.F%d", valExpr, i), fmt.Sprintf("%s.%d", fieldPath, i), e, depth+1)
		}
	}
}

// emitInlineValidateBlock emits a validation block calling `onErr` when `valExpr` violates static bounds or Validatable invariants.
func (c *emitContext) emitInlineValidateBlock(b *strings.Builder, valExpr, fieldPath string, t *ir.Type, onErr func(errVar string) string) {
	if t == nil {
		return
	}
	var checks strings.Builder
	c.emitValidateCheck(&checks, "_val", fieldPath, t, 0)
	if checks.Len() == 0 {
		return
	}
	fmt.Fprintf(b, "if _verr := func(_val %s) error {\n\t_ = _val\n%s\treturn nil\n}(%s); _verr != nil {\n%s\n}\n",
		c.goTypeExpr(t), checks.String(), valExpr, onErr("_verr"))
}

// resolveFieldJSONName finds field `name` (by IR Name or JsonName) in rec and returns its wire JSON key and FieldDecl.
func resolveFieldJSONName(rec *ir.Type, name string) (string, *ir.FieldDecl) {
	if rec == nil || rec.Kind != ir.TypeRecord {
		return name, nil
	}
	for i := range rec.Fields {
		f := &rec.Fields[i]
		if f.Name == name || (f.JsonName != "" && f.JsonName == name) {
			if f.JsonName != "" {
				return f.JsonName, f
			}
			return f.Name, f
		}
	}
	return name, nil
}

func referencedP4Funcs(prog *ir.Program, selected []ProfileKind) map[string]bool {
	hasProf := func(p ProfileKind) bool {
		for _, s := range selected {
			if s == p {
				return true
			}
		}
		return false
	}
	seeds := make(map[string]bool)
	if hasProf(ProfileService) {
		for _, svc := range prog.Services {
			for _, r := range svc.Routes {
				if r.HandlerFn != "" {
					seeds[r.HandlerFn] = true
				}
			}
		}
	}
	if hasProf(ProfileWorkflow) {
		for _, wf := range prog.Workflows {
			for _, st := range wf.Steps {
				if st.Fn != "" {
					seeds[st.Fn] = true
				}
				if st.Compensator != "" && prog.LookupFunc(st.Compensator) != nil {
					seeds[st.Compensator] = true
				}
			}
		}
	}
	if hasProf(ProfileCLI) {
		for _, cli := range prog.CLIs {
			for _, cmd := range cli.Commands {
				if cmd.HandlerFn != "" {
					seeds[cmd.HandlerFn] = true
				}
			}
		}
	}
	// Transitively follow ExprCall edges.
	queue := make([]string, 0, len(seeds))
	for k := range seeds {
		queue = append(queue, k)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		fn := prog.LookupFunc(cur)
		if fn == nil || fn.Body == nil {
			continue
		}
		ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
			if e.Kind == ir.ExprCall && e.Name != "" && !seeds[e.Name] {
				if prog.LookupFunc(e.Name) != nil {
					seeds[e.Name] = true
					queue = append(queue, e.Name)
				}
			}
			return true
		})
	}
	return seeds
}
