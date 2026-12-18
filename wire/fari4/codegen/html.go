// The HTML target lowers a checked surface to straight-line Go, bounded loops,
// and typed constructors. The embedded plan is data for the browser only.
// Render never parses the plan, executes templates, or invokes a host callback.
package codegen

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

// EmitGoHTML always checks the complete source. Callers cannot substitute
// arbitrary plan bytes, type definitions, effect summaries, or source hashes.
func EmitGoHTML(src []byte, pkg string) ([]byte, error) {
	if !token.IsIdentifier(pkg) || pkg == "_" || pkg == "main" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "expected an importable Go package name, got %q", pkg)
	}
	p, err := surface.Compile(src)
	if err != nil {
		return nil, err
	}
	if d := checkModuleEffects(p.Module, unsupportedLibraryEffects, "go_html"); d != nil {
		return nil, d
	}
	var plan struct {
		Body   []any
		Tables map[string]map[string]string
		Types  map[string]any
	}
	if err := json.Unmarshal(p.PlanJSON, &plan); err != nil {
		return nil, err
	}
	opt := LibraryOptions{Package: pkg, SourceDigest: fmt.Sprintf("%x", sha256.Sum256(src))}
	e := &htmlEmitter{
		libEmitter: newLibEmitter(p.Module, opt), machine: p.Machine,
		intent: exportIdent(p.Intent), input: exportIdent(p.Input), intentDef: p.Intent,
		variants: map[string]string{}, tables: map[string]string{}, modelTypes: plan.Types,
	}
	for _, dep := range []string{"bytes", "encoding/json", "errors", "fmt", "html", "strconv", "strings", "unicode/utf8"} {
		e.useImport(dep)
	}
	e.line("const FariTarget = %q", spec.TargetGoHTML)
	e.line("const FariABI = %q", p.ABI)
	e.line("const FariProfile = %q", surface.Profile)
	e.line("const FariContractSHA256 = %q", fmt.Sprintf("%x", sha256.Sum256(p.PlanJSON)))
	e.line("const SourceSHA256 = %q", opt.SourceDigest)
	e.line("func PlanJSON() string { return %q }", p.PlanJSON)
	// Helpers are already folded to finite tables in the checked plan.
	// Keep the ordinary immutable data constructors and validators.
	for i, name := range slices.Sorted(maps.Keys(plan.Tables)) {
		fn := fmt.Sprintf("f4Table%d", i)
		e.tables[name] = fn
		e.line("func %s(name string) string {switch name {", fn)
		table := plan.Tables[name]
		for _, key := range slices.Sorted(maps.Keys(table)) {
			e.line("case %q:return %q", key, table[key])
		}
		e.line("};return \"\"}")
	}
	for _, td := range p.Module.Types {
		if _, ok := plan.Types[td.ID.Name]; !ok {
			continue
		}
		e.emitTypeDef(td)
	}
	for _, cd := range p.Module.Choices {
		if _, ok := plan.Types[cd.ID.Name]; !ok {
			continue
		}
		for _, v := range cd.Variants {
			if err := htmlFieldNames(v.Fields, exportIdent(v.Name)); err != nil {
				return nil, err
			}
		}
		e.emitChoiceDef(cd)
	}
	for _, rd := range p.Module.Records {
		if _, ok := plan.Types[rd.ID.Name]; !ok {
			continue
		}
		if err := htmlFieldNames(rd.Fields, ""); err != nil {
			return nil, err
		}
		e.emitRecordDef(rd)
	}
	e.emitHTMLCodecs()
	if p.Machine != nil {
		if err := e.emitMachine(p.Machine); err != nil {
			return nil, err
		}
	}
	e.emitFrame(plan.Body)
	data, err := format.Source(e.assemble())
	if err == nil {
		_, err = parser.ParseFile(token.NewFileSet(), "surface.go", data, parser.DeclarationErrors)
	}
	if err != nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid or conflicting Go names in surface: %v", err)
	}
	return data, nil
}

// The library backend uses field names for constructor parameters and
// accessors. Reject shadowed operations and conflicting generated methods
// here, while we can still point at the original declaration.
func htmlFieldNames(fields []spec.FieldIR, prefix string) error {
	for _, f := range fields {
		switch lowerIdent(f.Name) {
		case "fmt", "errors", "utf8", "len", "uint64", "append", "nil":
			return spec.NewDiag(spec.ErrTarget, f.Span, "field %q shadows a generated Go operation", f.Name)
		}
		switch prefix + exportIdent(f.Name) {
		case "Validate", "MarshalJSON", "UnmarshalJSON", "IsValid":
			return spec.NewDiag(spec.ErrTarget, f.Span, "field %q conflicts with a generated Go method", f.Name)
		}
	}
	return nil
}

type htmlEmitter struct {
	*libEmitter
	machine       *surface.Machine
	input, intent string
	loop          string
	variants      map[string]string // Choice paths currently refined by a match.
	tables        map[string]string
	intentDef     string
	modelTypes    map[string]any
	ordinal       int
}

func (e *htmlEmitter) line(f string, args ...any) { fmt.Fprintf(&e.body, f+"\n", args...) }

func (e *htmlEmitter) emitFrame(body []any) {
	e.line("type Binding struct { Slot uint16 %s; Key string %s; Intent %s %s }", "`json:\"slot\"`", "`json:\"key\"`", e.intent, "`json:\"intent\"`")
	e.line("type Frame struct { HTML string %s; Bindings []Binding %s }", "`json:\"html\"`", "`json:\"bindings\"`")
	e.line("type Stamp struct { Scope string; Mount,Revision uint64 }")
	e.line("type Sink interface { Commit(Stamp,Frame) error }")
	e.line("// Present makes one offer to a host which checks the stamp at commit time.")
	e.line("func Present(dst Sink, at Stamp, m %s) error {", e.input)
	e.line("if dst==nil { return errors.New(\"missing presentation sink\") }")
	e.line("f,err:=Render(m); if err!=nil {return err};return dst.Commit(at,f) }")
	e.line("func DecodeModel(raw []byte)(%s,error) {", e.input)
	e.line("var m %s; if err:=f4Boundary(raw,%d);err!=nil{return m,err}", e.input, surface.MaxModel)
	e.line("if err:=json.Unmarshal(raw,&m); err!=nil{return %s{},err}; return m,nil }", e.input)
	e.line("// Render builds a complete detached frame or returns the zero frame.")
	e.line("func Render(m %s) (Frame,error) {", e.input)
	e.line("if err:=m.Validate(); err!=nil{return Frame{},err}")
	e.line("if err:=f4Budget(m,%d); err!=nil{return Frame{},err}", surface.MaxModel)
	e.line("var w strings.Builder; out:=Frame{Bindings:[]Binding{}}; elements:=0")
	e.nodes(body)
	e.line("if elements>%d || len(out.Bindings)>%d || w.Len()>%d {return Frame{},errors.New(\"surface budget exceeded\")}", surface.MaxElements, surface.MaxActions, surface.MaxHTML)
	e.line("if err:=f4Budget(out.Bindings,%d);err!=nil{return Frame{},err}", surface.MaxBindings)
	e.line("out.HTML=w.String();return out,nil }")
	e.body.WriteString(htmlHelpers)
}

// The only generated identifiers derived from paths are checked data fields.
// A loop variable always lowers to item, independent of its source spelling.
func (e *htmlEmitter) path(path string) string {
	parts := strings.Split(path, ".")
	out := "m"
	if parts[0] == e.loop {
		out = "item"
	}
	for i, field := range parts[1:] {
		out += "."
		if variant := e.variants[strings.Join(parts[:i+1], ".")]; variant != "" {
			out += lowerIdent(variant) + "_"
		}
		out += lowerIdent(field)
	}
	return out
}

func (e *htmlEmitter) value(val any) string {
	switch x := val.(type) {
	case string:
		return strconv.Quote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []any:
		switch x[0] {
		case "get":
			return e.path(x[1].(string))
		case "lookup":
			return e.tables[x[1].(string)] + "(" + e.path(x[2].(string)) + ".f4Case())"
		case "flag":
			return fmt.Sprintf("f4Flag(%s,%q)", e.path(x[1].(string)), x[2])
		case "classes":
			var parts []string
			for _, part := range x[1:] {
				parts = append(parts, e.value(part))
			}
			return "f4Classes(" + strings.Join(parts, ",") + ")"
		}
	}
	panic("unrecognized checked HTML value")
}

func (e *htmlEmitter) nodes(body []any) {
	for _, child := range body {
		n := child.([]any)
		switch n[0] {
		case "nonempty", "when":
			cond := e.path(n[1].(string))
			if n[0] == "nonempty" {
				cond = "len(" + cond + ")!=0"
			}
			e.line("if %s {", cond)
			e.nodes(n[2].([]any))
			e.line("}")
		case "each":
			e.line("seen:=map[string]bool{};for _,item:=range %s {", e.path(n[1].(string)))
			e.loop = n[2].(string)
			e.line("key:=%s; if key==\"\" || len(key)>96 || key[0]=='@' || seen[key]{return Frame{},errors.New(\"invalid or duplicate item key\")}; seen[key]=true", e.path(n[3].(string)))
			e.nodes(n[4].([]any))
			e.loop = ""
			e.line("}")
		case "match":
			path := n[1].(string)
			e.line("switch %s.f4Case(){", e.path(path))
			arms := n[2].(map[string]any)
			old := e.variants[path]
			for _, v := range slices.Sorted(maps.Keys(arms)) {
				e.line("case %q:", v)
				e.variants[path] = v
				e.nodes(arms[v].([]any))
			}
			e.variants[path] = old
			e.line("default:return Frame{},errors.New(\"unmatched choice\") }")
		case "el":
			e.element(n)
		case "text":
			e.line("w.WriteString(html.EscapeString(fmt.Sprint(%s)))", e.value(n[1]))
		default:
			panic("unrecognized checked HTML node")
		}
	}
}

func (e *htmlEmitter) element(n []any) {
	tag := n[1].(string)
	attrs := n[2].(map[string]any)
	key := strconv.Quote(fmt.Sprintf("@%d", e.ordinal))
	e.ordinal++
	if e.loop != "" {
		key = "key"
	}
	e.line("{elements++; w.WriteString(%q)", "<"+tag)
	for _, name := range []string{"type", "role", "class", "aria-label", "title", "value", "max", "aria-pressed"} {
		if v, ok := attrs[name]; ok {
			if name == "aria-label" {
				e.line("if strings.TrimSpace(%s)==\"\" {return Frame{},errors.New(\"blank accessible label\")}", e.value(v))
			}
			e.line("f4Attr(&w,%q,%s)", name, e.value(v))
		}
	}
	if disabled, ok := attrs["disabled"]; ok {
		e.line("if %s {f4Attr(&w,\"disabled\",\"\")} else {", e.value(disabled))
	}
	if len(n) > 4 {
		a := n[4].([]any)
		name := a[0].(string)
		c := e.choices[e.intentDef]
		if isNullaryChoice(c) {
			e.line("act:=%s%s", e.intent, exportIdent(name))
		} else {
			var args []string
			for _, v := range c.Variants {
				if v.Name != name {
					continue
				}
				for _, f := range v.Fields {
					args = append(args, e.value(a[1].(map[string]any)[f.Name]))
				}
			}
			e.line("act,err:=New%s%s(%s); if err!=nil{return Frame{},err}", e.intent, exportIdent(name), strings.Join(args, ","))
		}
		e.line("slot:=uint16(len(out.Bindings));out.Bindings=append(out.Bindings,Binding{slot,%s,act});f4Attr(&w,\"data-fari-slot\",slot)", key)
	}
	if _, ok := attrs["disabled"]; ok {
		e.line("}")
	}
	e.line("w.WriteByte('>')")
	e.nodes(n[3].([]any))
	e.line("w.WriteString(%q)}", "</"+tag+">")
}

const htmlHelpers = `
func f4Attr(w *strings.Builder, name string, v any) {
    w.WriteByte(' ')
    w.WriteString(name)
    w.WriteString("=\"")
    w.WriteString(html.EscapeString(fmt.Sprint(v)))
    w.WriteByte('"')
}

func f4Flag(on bool, name string) string {
    if on {return name}
    return ""
}

func f4Classes(parts ...string) string {
    live:=parts[:0]
    for _,part:=range parts{if part!=""{live=append(live,part)}}
    return strings.Join(live," ")
}
`
