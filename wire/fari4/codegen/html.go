// The HTML target lowers a checked surface to straight-line Go, bounded loops,
// and typed constructors. The embedded plan is data for the browser only.
// Render never parses the plan, executes templates, or invokes a host callback.
package codegen

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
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

// ErrUnsupportedProfile is returned when a codegen target does not support
// the surface's declared profile (for example, surface-v3 on Swift).
var ErrUnsupportedProfile = errors.New("unsupported surface profile")

// UnsupportedProfileError wraps ErrUnsupportedProfile with target, profile, and ABI details.
type UnsupportedProfileError struct {
	Target  string
	Profile string
	ABI     string
}

func (e *UnsupportedProfileError) Error() string {
	return fmt.Sprintf("%s  %s target does not support surface profile %q (%s)", spec.ErrTarget, e.Target, e.Profile, e.ABI)
}

func (e *UnsupportedProfileError) Unwrap() error { return ErrUnsupportedProfile }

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
	if p.Profile != surface.Profile && p.Profile != surface.ProfileV3 {
		return nil, &UnsupportedProfileError{Target: "go_html", Profile: p.Profile, ABI: p.ABI}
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
		profile: p.Profile, limits: p.Limits,
		intent: exportIdent(p.Intent), input: exportIdent(p.Input),
		inputDef: p.Input, intentDef: p.Intent,
		variants: map[string]string{}, tables: map[string]string{}, modelTypes: plan.Types,
	}
	for _, dep := range []string{"bytes", "encoding/json", "errors", "fmt", "html", "strconv", "strings", "unicode/utf8"} {
		e.useImport(dep)
	}
	e.line("const FariTarget = %q", spec.TargetGoHTML)
	e.line("const FariABI = %q", p.ABI)
	e.line("const FariProfile = %q", p.Profile)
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
	profile       string
	limits        surface.ProfileLimits
	input, intent string
	inputDef      string
	loop          string
	loopWindow    string
	loopOrdinal   int
	variants      map[string]string // Choice paths currently refined by a match.
	tables        map[string]string
	intentDef     string
	modelTypes    map[string]any
	ordinal       int
}

func (e *htmlEmitter) line(f string, args ...any) { fmt.Fprintf(&e.body, f+"\n", args...) }

func (e *htmlEmitter) isV3() bool { return e.profile == surface.ProfileV3 }

func (e *htmlEmitter) emitFrame(body []any) {
	if e.isV3() {
		e.line("type Binding struct { Slot uint16 %s; Key string %s; Event string %s; ValueField string %s; Intent %s %s }",
			"`json:\"slot\"`", "`json:\"key\"`", "`json:\"event\"`", "`json:\"valueField,omitempty\"`", e.intent, "`json:\"intent\"`")
	} else {
		e.line("type Binding struct { Slot uint16 %s; Key string %s; Intent %s %s }", "`json:\"slot\"`", "`json:\"key\"`", e.intent, "`json:\"intent\"`")
	}
	e.line("type Frame struct { HTML string %s; Bindings []Binding %s }", "`json:\"html\"`", "`json:\"bindings\"`")
	e.line("type Stamp struct { Scope string; Mount,Revision uint64 }")
	e.line("type Sink interface { Commit(Stamp,Frame) error }")
	e.line("// Present makes one offer to a host which checks the stamp at commit time.")
	e.line("func Present(dst Sink, at Stamp, m %s) error {", e.input)
	e.line("if dst==nil { return errors.New(\"missing presentation sink\") }")
	e.line("f,err:=Render(m); if err!=nil {return err};return dst.Commit(at,f) }")
	e.line("func DecodeModel(raw []byte)(%s,error) {", e.input)
	e.line("var m %s; if err:=f4Boundary(raw,%d);err!=nil{return m,err}", e.input, e.limits.MaxModel)
	e.line("if err:=json.Unmarshal(raw,&m); err!=nil{return %s{},err}; return m,nil }", e.input)
	e.line("// Render builds a complete detached frame or returns the zero frame.")
	e.line("func Render(m %s) (Frame,error) {", e.input)
	e.line("if err:=m.Validate(); err!=nil{return Frame{},err}")
	e.line("if err:=f4Budget(m,%d); err!=nil{return Frame{},err}", e.limits.MaxModel)
	e.line("var w strings.Builder; out:=Frame{Bindings:[]Binding{}}; elements:=0")
	e.nodes(body)
	e.line("if elements>%d || len(out.Bindings)>%d || w.Len()>%d {return Frame{},errors.New(\"surface budget exceeded\")}", e.limits.MaxElements, e.limits.MaxActions, e.limits.MaxHTML)
	e.line("if err:=f4Budget(out.Bindings,%d);err!=nil{return Frame{},err}", e.limits.MaxBindings)
	e.line("out.HTML=w.String();return out,nil }")
	e.body.WriteString(htmlHelpers)
	if e.isV3() {
		e.body.WriteString(htmlV3Helpers)
	}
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

func (e *htmlEmitter) unwrapType(t spec.Type) spec.Type {
	for depth := 0; depth < 64 && t != nil; depth++ {
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		nom, ok := t.(*spec.TNominal)
		if !ok {
			return t
		}
		td, ok := e.types[nom.ID.Name]
		if !ok || td.Opaque {
			return t
		}
		t = td.Body
	}
	return t
}

func (e *htmlEmitter) resolveGoPathType(path string) spec.Type {
	parts := strings.Split(path, ".")
	var cur spec.Type
	if parts[0] == e.loop && e.loopWindow != "" {
		wt := e.resolveGoPathType(e.loopWindow)
		if seq, ok := e.unwrapType(wt).(*spec.TSeq); ok {
			cur = seq.Elem
		}
	} else {
		cur = &spec.TNominal{ID: spec.NominalID{Name: e.inputDef}}
	}
	for _, field := range parts[1:] {
		if cur == nil {
			return nil
		}
		nom, ok := e.unwrapType(cur).(*spec.TNominal)
		if !ok {
			return nil
		}
		if rd, ok := e.records[nom.ID.Name]; ok {
			var found spec.Type
			for _, f := range rd.Fields {
				if f.Name == field {
					found = f.Type
					break
				}
			}
			cur = found
			continue
		}
		if cd, ok := e.choices[nom.ID.Name]; ok {
			var found spec.Type
			for _, v := range cd.Variants {
				for _, f := range v.Fields {
					if f.Name == field {
						found = f.Type
						break
					}
				}
			}
			cur = found
			continue
		}
		return nil
	}
	return cur
}

func (e *htmlEmitter) isEnumPath(path string) bool {
	t := e.resolveGoPathType(path)
	if t == nil {
		return false
	}
	if nom, ok := e.unwrapType(t).(*spec.TNominal); ok {
		_, isChoice := e.choices[nom.ID.Name]
		return isChoice
	}
	return false
}

func (e *htmlEmitter) value(val any) string {
	switch x := val.(type) {
	case string:
		return strconv.Quote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case []any:
		switch x[0] {
		case "get":
			return e.path(x[1].(string))
		case "value":
			return e.value(x[1])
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
			if e.isV3() {
				ord := e.loopOrdinal
				e.loopOrdinal++
				e.line("{ seen:=map[string]bool{};for _,item:=range %s {", e.path(n[1].(string)))
				prevLoop, prevWin := e.loop, e.loopWindow
				e.loop = n[2].(string)
				e.loopWindow = n[1].(string)
				e.line("key:=%s; if key==\"\" || len(key)>96 || key[0]=='@' || seen[key]{return Frame{},errors.New(\"invalid or duplicate item key\")}; seen[key]=true", e.path(n[3].(string)))
				e.line("bkey:=fmt.Sprintf(\"%d:%%s\",key)", ord)
				e.line("_ = bkey")
				e.nodes(n[4].([]any))
				e.loop, e.loopWindow = prevLoop, prevWin
				e.line("} }")
			} else {
				e.line("seen:=map[string]bool{};for _,item:=range %s {", e.path(n[1].(string)))
				e.loop = n[2].(string)
				e.line("key:=%s; if key==\"\" || len(key)>96 || key[0]=='@' || seen[key]{return Frame{},errors.New(\"invalid or duplicate item key\")}; seen[key]=true", e.path(n[3].(string)))
				e.nodes(n[4].([]any))
				e.loop = ""
				e.line("}")
			}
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
		case "slot":
			e.slot(n)
		case "el":
			e.element(n)
		case "text":
			e.line("w.WriteString(html.EscapeString(fmt.Sprint(%s)))", e.value(n[1]))
		default:
			panic("unrecognized checked HTML node")
		}
	}
}

func (e *htmlEmitter) slot(n []any) {
	attrs := n[2].(map[string]any)
	e.ordinal++
	e.line("{elements++; slotName:=fmt.Sprint(%s)", e.value(n[1]))
	e.line("if !f4ValidSlot(slotName){return Frame{},errors.New(\"invalid slot name\")}")
	e.line("w.WriteString(\"<div\")")
	e.line("f4Attr(&w,\"data-fari-slot-mount\",slotName)")
	if p, ok := attrs["param"]; ok {
		e.line("f4Attr(&w,\"data-fari-slot-param\",%s)", e.value(p))
	}
	if cls, ok := attrs["class"]; ok {
		e.line("f4Attr(&w,\"class\",%s)", e.value(cls))
	}
	e.line("w.WriteString(\"></div>\")}")
}

func extractSurfaceStringLit(raw any) (string, bool) {
	switch x := raw.(type) {
	case string:
		return x, true
	case []any:
		if len(x) == 2 && x[0] == "value" {
			s, ok := x[1].(string)
			return s, ok
		}
	}
	return "", false
}

func (e *htmlEmitter) intentFieldValue(ft spec.Type, raw any) string {
	if lit, ok := extractSurfaceStringLit(raw); ok {
		if nom, ok := e.unwrapType(ft).(*spec.TNominal); ok {
			if cd, ok := e.choices[nom.ID.Name]; ok && isNullaryChoice(cd) {
				return exportIdent(cd.ID.Name) + exportIdent(lit)
			}
		}
	}
	return e.value(raw)
}

func htmlTagForIR(irTag string) string {
	switch irTag {
	case "checkbox":
		return "input"
	case "svg_rect":
		return "rect"
	case "svg_circle":
		return "circle"
	case "svg_line":
		return "line"
	case "svg_path":
		return "path"
	case "svg_text":
		return "text"
	case "svg_g":
		return "g"
	}
	return irTag
}

func (e *htmlEmitter) element(n []any) {
	irTag := n[1].(string)
	attrs := n[2].(map[string]any)
	key := strconv.Quote(fmt.Sprintf("@%d", e.ordinal))
	e.ordinal++
	if e.loop != "" {
		if e.isV3() {
			key = "bkey"
		} else {
			key = "key"
		}
	}
	if !e.isV3() {
		e.line("{elements++; w.WriteString(%q)", "<"+irTag)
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
						args = append(args, e.intentFieldValue(f.Type, a[1].(map[string]any)[f.Name]))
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
	if irTag == "svg" {
		e.line("svgBase:=elements")
	}
		e.nodes(n[3].([]any))
		e.line("w.WriteString(%q)}", "</"+irTag+">")
		return
	}

	tag := htmlTagForIR(irTag)
	e.line("{elements++; w.WriteString(%q)", "<"+tag)
	if irTag == "checkbox" {
		e.line("f4Attr(&w,\"type\",\"checkbox\")")
	}
	for _, name := range []string{
		"type", "role", "class", "aria-label", "title", "aria-pressed", "aria-expanded",
		"aria-live", "aria-atomic", "for", "placeholder", "min", "max", "step",
		"scope", "colspan", "width", "height", "viewBox", "preserveAspectRatio",
		"fill", "stroke", "opacity", "x", "y", "x1", "y1", "x2", "y2", "cx", "cy", "r", "rx", "ry", "transform",
	} {
		if v, ok := attrs[name]; ok {
			if name == "aria-label" {
				e.line("if strings.TrimSpace(%s)==\"\" {return Frame{},errors.New(\"blank accessible label\")}", e.value(v))
			}
			e.line("f4Attr(&w,%q,%s)", name, e.value(v))
		}
	}
	if irTag != "select" {
		if v, ok := attrs["value"]; ok {
			e.line("f4Attr(&w,\"value\",%s)", e.value(v))
		}
	}
	for _, pair := range [][2]string{
		{"strokeWidth", "stroke-width"},
		{"strokeLinecap", "stroke-linecap"},
		{"strokeLinejoin", "stroke-linejoin"},
		{"textAnchor", "text-anchor"},
		{"fontSize", "font-size"},
	} {
		if v, ok := attrs[pair[0]]; ok {
			e.line("f4Attr(&w,%q,%s)", pair[1], e.value(v))
		}
	}
	if d, ok := attrs["d"]; ok {
		e.line("dVal:=fmt.Sprint(%s); if !f4ValidSvgPath(dVal){return Frame{},errors.New(\"invalid svg path\")}; f4Attr(&w,\"d\",dVal)", e.value(d))
	}
	if rt, ok := attrs["route"]; ok {
		expr := e.value(rt)
		if arr, ok := rt.([]any); ok && len(arr) >= 2 && arr[0] == "get" && e.isEnumPath(arr[1].(string)) {
			expr += ".f4Case()"
		}
		e.line("routeVal:=fmt.Sprint(%s); if !f4ValidRoute(routeVal){return Frame{},errors.New(\"invalid route\")}; f4Attr(&w,\"href\",\"#\"); f4Attr(&w,\"data-fari-route\",routeVal)", expr)
		if prm, ok := attrs["params"]; ok {
			e.line("if pb,perr:=json.Marshal(%s); perr==nil {f4Attr(&w,\"data-fari-params\",string(pb))}", e.value(prm))
		}
	}
	if cur, ok := attrs["aria-current"]; ok {
		e.line("if %s {f4Attr(&w,\"aria-current\",\"page\")}", e.value(cur))
	}
	if ext, ok := attrs["external"]; ok {
		e.line("if %s {f4Attr(&w,\"target\",\"_blank\"); f4Attr(&w,\"rel\",\"noopener noreferrer\")}", e.value(ext))
	}
	if opn, ok := attrs["open"]; ok {
		e.line("if %s {f4Attr(&w,\"open\",\"\")}", e.value(opn))
	}
	if mod, ok := attrs["modal"]; ok {
		e.line("f4Attr(&w,\"data-fari-modal\",%s)", e.value(mod))
	}
	if chk, ok := attrs["checked"]; ok {
		e.line("if %s {f4Attr(&w,\"checked\",\"\")}", e.value(chk))
	}
	if hid, ok := attrs["hidden"]; ok {
		e.line("if %s {f4Attr(&w,\"aria-hidden\",\"true\"); f4Attr(&w,\"focusable\",\"false\")}", e.value(hid))
	}
	if srt, ok := attrs["sort"]; ok {
		expr := e.value(srt)
		if arr, ok := srt.([]any); ok && len(arr) >= 2 && arr[0] == "get" && e.isEnumPath(arr[1].(string)) {
			expr += ".f4Case()"
		}
		e.line("sortVal:=strings.ToLower(fmt.Sprint(%s)); if sortVal!=\"none\" && sortVal!=\"ascending\" && sortVal!=\"descending\" {return Frame{},errors.New(\"invalid sort direction\")}; f4Attr(&w,\"aria-sort\",sortVal)", expr)
	}

	if disabled, ok := attrs["disabled"]; ok {
		e.line("if %s {f4Attr(&w,\"disabled\",\"\")} else {", e.value(disabled))
	}
	for _, rawAct := range n[4:] {
		a := rawAct.([]any)
		name := a[0].(string)
		evName := "activate"
		if len(a) > 2 {
			evName = a[2].(string)
		}
		valField := ""
		if len(a) > 3 {
			valField = a[3].(string)
		}
		c := e.choices[e.intentDef]
		e.line("{")
		if isNullaryChoice(c) {
			e.line("act:=%s%s", e.intent, exportIdent(name))
		} else {
			var args []string
			for _, v := range c.Variants {
				if v.Name != name {
					continue
				}
				for _, f := range v.Fields {
					args = append(args, e.intentFieldValue(f.Type, a[1].(map[string]any)[f.Name]))
				}
			}
			e.line("act,err:=New%s%s(%s); if err!=nil{return Frame{},err}", e.intent, exportIdent(name), strings.Join(args, ","))
		}
		slotAttr := "data-fari-slot"
		if irTag == "input" {
			slotAttr = "data-fari-" + evName + "-slot"
		}
		e.line("slot:=uint16(len(out.Bindings));out.Bindings=append(out.Bindings,Binding{slot,%s,%q,%q,act});f4Attr(&w,%q,slot)", key, evName, valField, slotAttr)
		e.line("}")
	}
	if _, ok := attrs["disabled"]; ok {
		e.line("}")
	}
	e.line("w.WriteByte('>')")
	if irTag == "svg" {
		e.line("svgBase:=elements")
	}
	if irTag == "details" {
		if sum, ok := attrs["summary"]; ok {
			e.line("if strings.TrimSpace(%s)==\"\" {return Frame{},errors.New(\"blank disclosure summary\")}", e.value(sum))
			e.line("w.WriteString(\"<summary>\"); w.WriteString(html.EscapeString(fmt.Sprint(%s))); w.WriteString(\"</summary>\")", e.value(sum))
		}
	}
	if irTag == "select" {
		selValExpr := e.value(attrs["value"])
		opts := attrs["options"].([]any)
		if opts[0] == "enum_options" {
			enumName := opts[1].(string)
			cd := e.choices[enumName]
			if _, isStr := attrs["value"].(string); isStr {
				e.line("selVal:=%s", selValExpr)
			} else {
				e.line("selVal:=fmt.Sprint(%s.f4Case())", selValExpr)
			}
			for _, vr := range cd.Variants {
				e.line("w.WriteString(\"<option\")")
				e.line("f4Attr(&w,\"value\",%q)", vr.Name)
				e.line("if selVal==%q {w.WriteString(\" selected\")}", vr.Name)
				e.line("w.WriteByte('>'); w.WriteString(html.EscapeString(%q)); w.WriteString(\"</option>\")", vr.Name)
			}
		} else {
			optPath := opts[1].(string)
			e.line("selVal:=fmt.Sprint(%s)", selValExpr)
			hasDisabled := false
			if wt := e.resolveGoPathType(optPath); wt != nil {
				if seq, ok := e.unwrapType(wt).(*spec.TSeq); ok {
					if nom, ok := e.unwrapType(seq.Elem).(*spec.TNominal); ok {
						if rd, ok := e.records[nom.ID.Name]; ok {
							for _, f := range rd.Fields {
								if f.Name == "disabled" {
									hasDisabled = true
									break
								}
							}
						}
					}
				}
			}
			e.line("for _,opt:=range %s {", e.path(optPath))
			e.line("w.WriteString(\"<option\"); f4Attr(&w,\"value\",opt.value)")
			e.line("if opt.value==selVal {w.WriteString(\" selected\")}")
			if hasDisabled {
				e.line("if opt.disabled {w.WriteString(\" disabled\")}")
			}
			e.line("w.WriteByte('>'); w.WriteString(html.EscapeString(opt.label)); w.WriteString(\"</option>\")")
			e.line("}")
		}
	}
	e.nodes(n[3].([]any))
	if irTag == "svg" {
		e.line("if elements-svgBase>%d{return Frame{},errors.New(\"svg child budget exceeded\")}", e.limits.MaxSvgChildren)
	}
	if tag != "input" {
		e.line("w.WriteString(%q)}", "</"+tag+">")
	} else {
		e.line("}")
	}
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

const htmlV3Helpers = `
func f4ValidRoute(s string) bool {
    if len(s)==0 || len(s)>64 {return false}
    for i:=0;i<len(s);i++ {
        c:=s[i]
        if !((c>='a'&&c<='z')||(c>='A'&&c<='Z')||(c>='0'&&c<='9')||c=='_'||c=='-') {return false}
    }
    return true
}

func f4ValidSlot(s string) bool {
    if len(s)==0 || len(s)>64 {return false}
    c0:=s[0]
    if !((c0>='a'&&c0<='z')||(c0>='A'&&c0<='Z')||c0=='_') {return false}
    for i:=1;i<len(s);i++ {
        c:=s[i]
        if !((c>='a'&&c<='z')||(c>='A'&&c<='Z')||(c>='0'&&c<='9')||c=='_'||c=='-') {return false}
    }
    return true
}

func f4ValidSvgPath(s string) bool {
    if len(s)==0 || len(s)>1024 {return false}
    for i:=0;i<len(s);i++ {
        c:=s[i]
        switch {
        case c>='0'&&c<='9', c=='.', c==',', c==' ', c=='+', c=='-':
        case c=='M'||c=='m'||c=='L'||c=='l'||c=='H'||c=='h'||c=='V'||c=='v'||c=='C'||c=='c'||c=='S'||c=='s'||c=='Q'||c=='q'||c=='T'||c=='t'||c=='A'||c=='a'||c=='Z'||c=='z':
        default:
            return false
        }
    }
    return true
}
`
