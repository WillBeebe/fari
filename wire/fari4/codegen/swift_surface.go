// The Swift surface target lowers a checked Fari 4 surface to zero-dependency
// Swift 6 code wrapped in `public enum <Namespace>`. Render never parses the
// embedded plan or invokes dynamic callbacks; the plan JSON is contract data
// whose SHA-256 matches EmitGoHTML byte-for-byte.
package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

var swiftSurfIdentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var swiftSurfForbiddenNamespaces = map[string]bool{
	"_":               true,
	"Any":             true,
	"AppKit":          true,
	"Binding":         true,
	"Bool":            true,
	"Codable":         true,
	"Combine":         true,
	"Data":            true,
	"Double":          true,
	"Equatable":       true,
	"Error":           true,
	"Foundation":      true,
	"Frame":           true,
	"Hashable":        true,
	"Int":             true,
	"MachineStore":    true,
	"MenuContentView": true,
	"Node":            true,
	"NodeKind":        true,
	"Protocol":        true,
	"Self":            true,
	"Sendable":        true,
	"String":          true,
	"SurfaceError":    true,
	"SurfaceView":     true,
	"Swift":           true,
	"SwiftUI":         true,
	"Type":            true,
	"UInt16":          true,
}

var swiftSurfReservedTypes = map[string]bool{
	"Binding":         true,
	"CodingKeys":      true,
	"Frame":           true,
	"MachineStore":    true,
	"MenuContentView": true,
	"Node":            true,
	"NodeKind":        true,
	"SurfaceError":    true,
	"SurfaceView":     true,
}

var swiftSurfReservedFields = map[string]bool{
	"fariTag":  true,
	"validate": true,
}

var swiftSurfKeywords = map[string]bool{
	"Any":             true,
	"Protocol":        true,
	"Self":            true,
	"Type":            true,
	"actor":           true,
	"any":             true,
	"as":              true,
	"associatedtype":  true,
	"async":           true,
	"await":           true,
	"borrowing":       true,
	"break":           true,
	"case":            true,
	"catch":           true,
	"class":           true,
	"consuming":       true,
	"continue":        true,
	"default":         true,
	"defer":           true,
	"deinit":          true,
	"do":              true,
	"else":            true,
	"enum":            true,
	"extension":       true,
	"fallthrough":     true,
	"false":           true,
	"fileprivate":     true,
	"for":             true,
	"func":            true,
	"guard":           true,
	"if":              true,
	"import":          true,
	"in":              true,
	"init":            true,
	"inout":           true,
	"internal":        true,
	"is":              true,
	"isolated":        true,
	"let":             true,
	"nil":             true,
	"nonisolated":     true,
	"open":            true,
	"operator":        true,
	"package":         true,
	"precedencegroup": true,
	"private":         true,
	"protocol":        true,
	"public":          true,
	"repeat":          true,
	"rethrows":        true,
	"return":          true,
	"self":            true,
	"sending":         true,
	"some":            true,
	"static":          true,
	"struct":          true,
	"subscript":       true,
	"super":           true,
	"switch":          true,
	"throw":           true,
	"throws":          true,
	"true":            true,
	"try":             true,
	"typealias":       true,
	"var":             true,
	"where":           true,
	"while":           true,
}

// EmitSwiftSurface always checks the complete source via surface.Compile.
// Callers cannot substitute arbitrary plan bytes, type definitions, effect
// summaries, or source hashes. When namespace is empty, it defaults to
// PascalCase of the exported surface entry name.
func EmitSwiftSurface(src []byte, namespace string) ([]byte, error) {
	p, err := surface.Compile(src)
	if err != nil {
		return nil, err
	}
	if d := checkModuleEffects(p.Module, unsupportedLibraryEffects, "swift"); d != nil {
		return nil, d
	}
	if p.Profile != surface.Profile {
		return nil, &UnsupportedProfileError{Target: "swift", Profile: p.Profile, ABI: p.ABI}
	}
	ns := namespace
	if ns == "" {
		ns = swiftSurfPascal(p.Entry)
	}
	if !swiftSurfValidNamespace(ns) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid Swift surface namespace %q", namespace)
	}

	var plan struct {
		Body   []any
		Tables map[string]map[string]string
		Types  map[string]any
	}
	if err := json.Unmarshal(p.PlanJSON, &plan); err != nil {
		return nil, err
	}

	e := &swiftSurfEmitter{
		prog:          p,
		ns:            ns,
		sourceDigest:  fmt.Sprintf("%x", sha256.Sum256(src)),
		planDigest:    fmt.Sprintf("%x", sha256.Sum256(p.PlanJSON)),
		planTypes:     plan.Types,
		planTables:    plan.Tables,
		types:         map[string]spec.TypeDefIR{},
		choices:       map[string]spec.ChoiceDefIR{},
		records:       map[string]spec.RecordDefIR{},
		tables:        map[string]string{},
		matchBindings: map[string]string{},
	}
	for _, td := range p.Module.Types {
		e.types[td.ID.Name] = td
	}
	for _, cd := range p.Module.Choices {
		e.choices[cd.ID.Name] = cd
	}
	for _, rd := range p.Module.Records {
		e.records[rd.ID.Name] = rd
	}

	if err := e.checkNames(); err != nil {
		return nil, err
	}

	e.emitHeader()
	e.emitMetadata()
	e.emitErrorType()
	e.emitTables()
	e.emitTypes()
	e.emitBoundaryCodecs()
	if p.Machine != nil {
		if err := e.emitMachine(); err != nil {
			return nil, err
		}
	}
	e.emitFrameAndRender(plan.Body)
	e.emitUIAdapters()
	e.emitRuntimeHelpers()
	e.line("}")

	return e.out.Bytes(), nil
}

type swiftSurfEmitter struct {
	prog           *surface.Program
	ns             string
	sourceDigest   string
	planDigest     string
	planTypes      map[string]any
	planTables     map[string]map[string]string
	types          map[string]spec.TypeDefIR
	choices        map[string]spec.ChoiceDefIR
	records        map[string]spec.RecordDefIR
	tables         map[string]string
	loop           string
	loopWindowPath string
	matchBindings  map[string]string
	ordinal        int
	matchCounter   int
	out            bytes.Buffer
}

func (e *swiftSurfEmitter) line(format string, args ...any) {
	if len(args) == 0 {
		e.out.WriteString(format)
		e.out.WriteByte('\n')
		return
	}
	fmt.Fprintf(&e.out, format+"\n", args...)
}

func (e *swiftSurfEmitter) checkNames() error {
	for _, td := range e.prog.Module.Types {
		if _, ok := e.planTypes[td.ID.Name]; !ok {
			continue
		}
		if err := swiftSurfCheckTypeName(td.ID.Name, td.Span); err != nil {
			return err
		}
	}
	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok {
			continue
		}
		if err := swiftSurfCheckTypeName(cd.ID.Name, cd.Span); err != nil {
			return err
		}
		seenCases := map[string]string{}
		for _, v := range cd.Variants {
			cname := swiftSurfCaseIdent(v.Name)
			if prev, dup := seenCases[cname]; dup {
				return spec.NewDiag(spec.ErrTarget, v.Span, "variants %q and %q collide in Swift as %q", prev, v.Name, cname)
			}
			seenCases[cname] = v.Name
			if err := swiftSurfCheckFields(v.Fields); err != nil {
				return err
			}
		}
	}
	for _, rd := range e.prog.Module.Records {
		if _, ok := e.planTypes[rd.ID.Name]; !ok {
			continue
		}
		if err := swiftSurfCheckTypeName(rd.ID.Name, rd.Span); err != nil {
			return err
		}
		if err := swiftSurfCheckFields(rd.Fields); err != nil {
			return err
		}
	}
	return nil
}

func swiftSurfCheckTypeName(name string, span spec.Span) error {
	if swiftSurfReservedTypes[name] || swiftSurfKeywords[name] || !swiftSurfIdentRe.MatchString(name) {
		return spec.NewDiag(spec.ErrTarget, span, "surface type %q conflicts with a generated Swift name", name)
	}
	return nil
}

func swiftSurfCheckFields(fields []spec.FieldIR) error {
	seen := map[string]string{}
	for _, f := range fields {
		sf := swiftSurfFieldRaw(f.Name)
		if swiftSurfReservedFields[sf] {
			return spec.NewDiag(spec.ErrTarget, f.Span, "field %q conflicts with a generated Swift member", f.Name)
		}
		if prev, dup := seen[sf]; dup {
			return spec.NewDiag(spec.ErrTarget, f.Span, "fields %q and %q collide in Swift as %q", prev, f.Name, sf)
		}
		seen[sf] = f.Name
	}
	return nil
}

func (e *swiftSurfEmitter) emitHeader() {
	e.line("// Code generated by fari4/codegen.EmitSwiftSurface; DO NOT EDIT.")
	e.line("// Source SHA256: %s", e.sourceDigest)
	e.line("")
	e.line("import Foundation")
	e.line("#if canImport(Combine)")
	e.line("import Combine")
	e.line("#endif")
	e.line("#if canImport(AppKit)")
	e.line("import AppKit")
	e.line("#endif")
	e.line("#if canImport(SwiftUI)")
	e.line("import SwiftUI")
	e.line("#endif")
	e.line("")
	e.line("public enum %s: Sendable {", e.ns)
}

func (e *swiftSurfEmitter) emitMetadata() {
	e.line("    public static let fariTarget: Swift.String = \"swift\"")
	e.line("    public static let fariABI: Swift.String = %s", swiftSurfQuote(e.prog.ABI))
	e.line("    public static let fariProfile: Swift.String = %s", swiftSurfQuote(e.prog.Profile))
	e.line("    public static let fariContractSHA256: Swift.String = %s", swiftSurfQuote(e.planDigest))
	e.line("    public static let sourceSHA256: Swift.String = %s", swiftSurfQuote(e.sourceDigest))
	e.line("    public static let planJSON: Swift.String = %s", swiftSurfQuote(string(e.prog.PlanJSON)))
	e.line("")
}

func (e *swiftSurfEmitter) emitErrorType() {
	e.line("    public enum SurfaceError: Swift.Error, Swift.Equatable, Swift.Sendable, Swift.CustomStringConvertible {")
	e.line("        case validation(Swift.String)")
	e.line("        case boundary(Swift.String)")
	e.line("        case budget(Swift.String)")
	e.line("        case render(Swift.String)")
	e.line("        case machine(Swift.String)")
	e.line("")
	e.line("        public var description: Swift.String {")
	e.line("            switch self {")
	e.line("            case .validation(let msg): return \"validation: \\(msg)\"")
	e.line("            case .boundary(let msg): return \"boundary: \\(msg)\"")
	e.line("            case .budget(let msg): return \"budget: \\(msg)\"")
	e.line("            case .render(let msg): return \"render: \\(msg)\"")
	e.line("            case .machine(let msg): return \"machine: \\(msg)\"")
	e.line("            }")
	e.line("        }")
	e.line("    }")
	e.line("")
}

func (e *swiftSurfEmitter) emitTables() {
	for i, name := range slices.Sorted(maps.Keys(e.planTables)) {
		fn := fmt.Sprintf("_f4Table%d", i)
		e.tables[name] = fn
		e.line("    private static func %s(_ tag: Swift.String) -> Swift.String {", fn)
		e.line("        switch tag {")
		table := e.planTables[name]
		for _, key := range slices.Sorted(maps.Keys(table)) {
			e.line("        case %s: return %s", swiftSurfQuote(key), swiftSurfQuote(table[key]))
		}
		e.line("        default: return \"\"")
		e.line("        }")
		e.line("    }")
		e.line("")
	}
}

func (e *swiftSurfEmitter) isTaggedChoice(cd spec.ChoiceDefIR) bool {
	if !isNullaryChoice(cd) {
		return true
	}
	if cd.ID.Name == e.prog.Intent {
		return true
	}
	if e.prog.Machine != nil && cd.ID.Name == e.prog.Machine.State {
		return true
	}
	return false
}

func (e *swiftSurfEmitter) unwrapType(t spec.Type) spec.Type {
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

func (e *swiftSurfEmitter) swiftType(t spec.Type) string {
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return "Swift.Bool"
		}
	case *spec.TBytes:
		return "Swift.String"
	case *spec.TQuantity:
		return "Swift.Int"
	case *spec.TSeq:
		return "[" + e.swiftType(x.Elem) + "]"
	case *spec.TNominal:
		if _, ok := e.planTypes[x.ID.Name]; ok {
			return x.ID.Name
		}
		if td, ok := e.types[x.ID.Name]; ok {
			return e.swiftType(td.Body)
		}
		return x.ID.Name
	}
	return "Swift.String"
}

func (e *swiftSurfEmitter) emitTypes() {
	for _, td := range e.prog.Module.Types {
		if _, ok := e.planTypes[td.ID.Name]; !ok {
			continue
		}
		e.line("    public typealias %s = %s", td.ID.Name, e.swiftType(td.Body))
		e.line("    public static func validate%s(_ value: %s) throws {", td.ID.Name, td.ID.Name)
		e.emitValidateExpr("value", td.Body, td.ID.Name, "        ")
		e.line("    }")
		e.line("")
	}
	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok {
			continue
		}
		e.emitChoice(cd)
	}
	for _, rd := range e.prog.Module.Records {
		if _, ok := e.planTypes[rd.ID.Name]; !ok {
			continue
		}
		e.emitRecord(rd)
	}
}

func (e *swiftSurfEmitter) emitValidateExpr(expr string, t spec.Type, label, indent string) {
	u := e.unwrapType(t)
	switch x := u.(type) {
	case *spec.TPrim:
		// Bool is always valid.
	case *spec.TQuantity:
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok {
			e.line("%stry _validateRange(%s, min: %d, max: %d, field: %s)", indent, expr, lo, hi, swiftSurfQuote(label))
		}
	case *spec.TBytes:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxText)
		}
		if x.Kind == spec.BytesAscii {
			e.line("%stry _validateAscii(%s, minBytes: %d, maxBytes: %d, field: %s)", indent, expr, lo, hi, swiftSurfQuote(label))
		} else {
			e.line("%stry _validateUtf8(%s, minBytes: %d, maxBytes: %d, field: %s)", indent, expr, lo, hi, swiftSurfQuote(label))
		}
	case *spec.TSeq:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxWindow)
		}
		e.line("%sif %s.count < %d || %s.count > %d {", indent, expr, lo, expr, hi)
		e.line("%s    throw SurfaceError.validation(\"%s count \\(%s.count) outside [%d,%d]\")", indent, label, expr, lo, hi)
		e.line("%s}", indent)
		e.line("%sfor _elem in %s {", indent, expr)
		e.emitValidateExpr("_elem", x.Elem, label+"[]", indent+"    ")
		e.line("%s}", indent)
	case *spec.TNominal:
		if _, ok := e.choices[x.ID.Name]; ok {
			e.line("%stry %s.validate()", indent, expr)
		} else if _, ok := e.records[x.ID.Name]; ok {
			e.line("%stry %s.validate()", indent, expr)
		}
	}
}

func (e *swiftSurfEmitter) emitDecodeValueExpr(valExpr string, t spec.Type, label string) string {
	u := e.unwrapType(t)
	switch x := u.(type) {
	case *spec.TPrim:
		return fmt.Sprintf("try _expectBool(%s, field: %s)", valExpr, swiftSurfQuote(label))
	case *spec.TQuantity:
		return fmt.Sprintf("try _expectInt(%s, field: %s)", valExpr, swiftSurfQuote(label))
	case *spec.TBytes:
		return fmt.Sprintf("try _expectString(%s, field: %s)", valExpr, swiftSurfQuote(label))
	case *spec.TSeq:
		elemDecode := e.emitDecodeValueExpr("_el", x.Elem, label+"[]")
		return fmt.Sprintf("try _expectArray(%s, field: %s).map { _el in %s }", valExpr, swiftSurfQuote(label), elemDecode)
	case *spec.TNominal:
		if _, ok := e.choices[x.ID.Name]; ok {
			return fmt.Sprintf("try %s._decodeStrict(%s)", x.ID.Name, valExpr)
		}
		if _, ok := e.records[x.ID.Name]; ok {
			return fmt.Sprintf("try %s._decodeStrict(%s)", x.ID.Name, valExpr)
		}
	}
	return fmt.Sprintf("try _expectString(%s, field: %s)", valExpr, swiftSurfQuote(label))
}

func (e *swiftSurfEmitter) emitEncodeValueStmt(valExpr string, t spec.Type, indent string) {
	u := e.unwrapType(t)
	switch x := u.(type) {
	case *spec.TPrim:
		e.line("%sout.append(%s ? \"true\" : \"false\")", indent, valExpr)
	case *spec.TQuantity:
		e.line("%sout.append(Swift.String(%s))", indent, valExpr)
	case *spec.TBytes:
		e.line("%s_appendJSONString(%s, to: &out)", indent, valExpr)
	case *spec.TSeq:
		e.line("%sout.append(\"[\")", indent)
		e.line("%sfor (_idx, _el) in %s.enumerated() {", indent, valExpr)
		e.line("%s    if _idx > 0 { out.append(\",\") }", indent)
		e.emitEncodeValueStmt("_el", x.Elem, indent+"    ")
		e.line("%s}", indent)
		e.line("%sout.append(\"]\")", indent)
	case *spec.TNominal:
		if _, ok := e.choices[x.ID.Name]; ok {
			e.line("%stry %s._encodeJSON(into: &out)", indent, valExpr)
			return
		}
		if _, ok := e.records[x.ID.Name]; ok {
			e.line("%stry %s._encodeJSON(into: &out)", indent, valExpr)
			return
		}
		e.line("%s_appendJSONString(Swift.String(describing: %s), to: &out)", indent, valExpr)
	}
}

func (e *swiftSurfEmitter) emitChoice(cd spec.ChoiceDefIR) {
	name := cd.ID.Name
	tagged := e.isTaggedChoice(cd)
	e.line("    public enum %s: Swift.Equatable, Swift.Hashable, Swift.Sendable, Swift.Codable {", name)
	for _, v := range cd.Variants {
		cname := swiftSurfCaseDecl(v.Name)
		if len(v.Fields) == 0 {
			e.line("        case %s", cname)
		} else {
			params := make([]string, len(v.Fields))
			for i, f := range v.Fields {
				params[i] = fmt.Sprintf("%s: %s", swiftSurfFieldDecl(f.Name), e.swiftType(f.Type))
			}
			e.line("        case %s(%s)", cname, strings.Join(params, ", "))
		}
	}
	e.line("")
	e.line("        public var fariTag: Swift.String {")
	e.line("            switch self {")
	for _, v := range cd.Variants {
		cname := swiftSurfCaseRef(v.Name)
		if len(v.Fields) == 0 {
			e.line("            case .%s: return %s", cname, swiftSurfQuote(v.Name))
		} else {
			wilds := make([]string, len(v.Fields))
			for i := range v.Fields {
				wilds[i] = "_"
			}
			e.line("            case .%s(%s): return %s", cname, strings.Join(wilds, ", "), swiftSurfQuote(v.Name))
		}
	}
	e.line("            }")
	e.line("        }")
	e.line("")

	// validate()
	e.line("        public func validate() throws {")
	e.line("            switch self {")
	for _, v := range cd.Variants {
		cname := swiftSurfCaseRef(v.Name)
		if len(v.Fields) == 0 {
			e.line("            case .%s: break", cname)
			continue
		}
		binds := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			binds[i] = fmt.Sprintf("%s: let _v%d", swiftSurfFieldDecl(f.Name), i)
		}
		e.line("            case .%s(%s):", cname, strings.Join(binds, ", "))
		for i, f := range v.Fields {
			e.emitValidateExpr(fmt.Sprintf("_v%d", i), f.Type, name+"."+v.Name+"."+f.Name, "                ")
		}
		if len(v.Fields) == 0 {
			e.line("                break")
		}
	}
	e.line("            }")
	e.line("        }")
	e.line("")

	// _decodeStrict(_:)
	e.line("        internal static func _decodeStrict(_ raw: _JSONValue) throws -> %s {", name)
	if !tagged {
		e.line("            let tag = try _expectString(raw, field: %s)", swiftSurfQuote(name))
		e.line("            switch tag {")
		for _, v := range cd.Variants {
			e.line("            case %s: return .%s", swiftSurfQuote(v.Name), swiftSurfCaseRef(v.Name))
		}
		e.line("            default: throw SurfaceError.boundary(\"invalid %s tag '\\(tag)'\")", name)
		e.line("            }")
	} else {
		e.line("            let obj = try _expectObject(raw, field: %s)", swiftSurfQuote(name))
		e.line("            guard let tagVal = obj[\"tag\"] else {")
		e.line("                throw SurfaceError.boundary(\"missing tag for %s\")", name)
		e.line("            }")
		e.line("            let tag = try _expectString(tagVal, field: \"tag\")")
		e.line("            let decoded: %s", name)
		e.line("            switch tag {")
		for _, v := range cd.Variants {
			cname := swiftSurfCaseRef(v.Name)
			e.line("            case %s:", swiftSurfQuote(v.Name))
			e.line("                if obj.count != %d { throw SurfaceError.boundary(\"wrong field count for %s.%s\") }", len(v.Fields)+1, name, v.Name)
			if len(v.Fields) == 0 {
				e.line("                decoded = .%s", cname)
			} else {
				args := make([]string, len(v.Fields))
				for i, f := range v.Fields {
					e.line("                guard let _raw%d = obj[%s] else { throw SurfaceError.boundary(\"missing field %s\") }", i, swiftSurfQuote(f.Name), f.Name)
					e.line("                let _f%d = %s", i, e.emitDecodeValueExpr(fmt.Sprintf("_raw%d", i), f.Type, name+"."+v.Name+"."+f.Name))
					args[i] = fmt.Sprintf("%s: _f%d", swiftSurfFieldDecl(f.Name), i)
				}
				e.line("                decoded = .%s(%s)", cname, strings.Join(args, ", "))
			}
		}
		e.line("            default:")
		e.line("                throw SurfaceError.boundary(\"invalid %s tag '\\(tag)'\")", name)
		e.line("            }")
		e.line("            try decoded.validate()")
		e.line("            return decoded")
	}
	e.line("        }")
	e.line("")

	// _encodeJSON(into:)
	e.line("        internal func _encodeJSON(into out: inout Swift.String) throws {")
	e.line("            try validate()")
	if !tagged {
		e.line("            _appendJSONString(fariTag, to: &out)")
	} else {
		e.line("            switch self {")
		for _, v := range cd.Variants {
			cname := swiftSurfCaseRef(v.Name)
			if len(v.Fields) == 0 {
				e.line("            case .%s:", cname)
				e.line("                out.append(\"{\\\"tag\\\":\")")
				e.line("                _appendJSONString(%s, to: &out)", swiftSurfQuote(v.Name))
				e.line("                out.append(\"}\")")
			} else {
				binds := make([]string, len(v.Fields))
				for i, f := range v.Fields {
					binds[i] = fmt.Sprintf("%s: let _v%d", swiftSurfFieldDecl(f.Name), i)
				}
				e.line("            case .%s(%s):", cname, strings.Join(binds, ", "))
				e.line("                out.append(\"{\\\"tag\\\":\")")
				e.line("                _appendJSONString(%s, to: &out)", swiftSurfQuote(v.Name))
				for i, f := range v.Fields {
					e.line("                out.append(\",\")")
					e.line("                _appendJSONString(%s, to: &out)", swiftSurfQuote(f.Name))
					e.line("                out.append(\":\")")
					e.emitEncodeValueStmt(fmt.Sprintf("_v%d", i), f.Type, "                ")
				}
				e.line("                out.append(\"}\")")
			}
		}
		e.line("            }")
	}
	e.line("        }")
	e.line("")

	// Codable conformance matching exact wire shape
	e.emitChoiceCodable(cd, tagged)
	e.line("    }")
	e.line("")
}

func (e *swiftSurfEmitter) emitChoiceCodable(cd spec.ChoiceDefIR, tagged bool) {
	name := cd.ID.Name
	if !tagged {
		e.line("        public init(from decoder: Swift.Decoder) throws {")
		e.line("            let container = try decoder.singleValueContainer()")
		e.line("            let tag = try container.decode(Swift.String.self)")
		e.line("            switch tag {")
		for _, v := range cd.Variants {
			e.line("            case %s: self = .%s", swiftSurfQuote(v.Name), swiftSurfCaseRef(v.Name))
		}
		e.line("            default: throw SurfaceError.boundary(\"invalid %s tag '\\(tag)'\")", name)
		e.line("            }")
		e.line("        }")
		e.line("")
		e.line("        public func encode(to encoder: Swift.Encoder) throws {")
		e.line("            try validate()")
		e.line("            var container = encoder.singleValueContainer()")
		e.line("            try container.encode(fariTag)")
		e.line("        }")
		return
	}
	e.line("        public init(from decoder: Swift.Decoder) throws {")
	e.line("            let container = try decoder.container(keyedBy: _DynamicCodingKey.self)")
	e.line("            let tag = try container.decode(Swift.String.self, forKey: _DynamicCodingKey(stringValue: \"tag\"))")
	e.line("            switch tag {")
	for _, v := range cd.Variants {
		cname := swiftSurfCaseRef(v.Name)
		e.line("            case %s:", swiftSurfQuote(v.Name))
		e.line("                if container.allKeys.count != %d { throw SurfaceError.boundary(\"wrong field count for %s.%s\") }", len(v.Fields)+1, name, v.Name)
		if len(v.Fields) == 0 {
			e.line("                self = .%s", cname)
		} else {
			args := make([]string, len(v.Fields))
			for i, f := range v.Fields {
				e.line("                let _f%d = try container.decode(%s.self, forKey: _DynamicCodingKey(stringValue: %s))", i, e.swiftType(f.Type), swiftSurfQuote(f.Name))
				args[i] = fmt.Sprintf("%s: _f%d", swiftSurfFieldDecl(f.Name), i)
			}
			e.line("                self = .%s(%s)", cname, strings.Join(args, ", "))
		}
	}
	e.line("            default:")
	e.line("                throw SurfaceError.boundary(\"invalid %s tag '\\(tag)'\")", name)
	e.line("            }")
	e.line("            try self.validate()")
	e.line("        }")
	e.line("")
	e.line("        public func encode(to encoder: Swift.Encoder) throws {")
	e.line("            try validate()")
	e.line("            var container = encoder.container(keyedBy: _DynamicCodingKey.self)")
	e.line("            try container.encode(fariTag, forKey: _DynamicCodingKey(stringValue: \"tag\"))")
	e.line("            switch self {")
	for _, v := range cd.Variants {
		cname := swiftSurfCaseRef(v.Name)
		if len(v.Fields) == 0 {
			e.line("            case .%s: break", cname)
		} else {
			binds := make([]string, len(v.Fields))
			for i, f := range v.Fields {
				binds[i] = fmt.Sprintf("%s: let _v%d", swiftSurfFieldDecl(f.Name), i)
			}
			e.line("            case .%s(%s):", cname, strings.Join(binds, ", "))
			for i, f := range v.Fields {
				e.line("                try container.encode(_v%d, forKey: _DynamicCodingKey(stringValue: %s))", i, swiftSurfQuote(f.Name))
			}
		}
	}
	e.line("            }")
	e.line("        }")
}

func (e *swiftSurfEmitter) emitRecord(rd spec.RecordDefIR) {
	name := rd.ID.Name
	e.line("    public struct %s: Swift.Equatable, Swift.Hashable, Swift.Sendable, Swift.Codable {", name)
	for _, f := range rd.Fields {
		e.line("        public var %s: %s", swiftSurfFieldDecl(f.Name), e.swiftType(f.Type))
	}
	e.line("")
	params := make([]string, len(rd.Fields))
	for i, f := range rd.Fields {
		params[i] = fmt.Sprintf("%s: %s", swiftSurfFieldDecl(f.Name), e.swiftType(f.Type))
	}
	e.line("        public init(%s) {", strings.Join(params, ", "))
	for _, f := range rd.Fields {
		fn := swiftSurfFieldDecl(f.Name)
		e.line("            self.%s = %s", fn, fn)
	}
	e.line("        }")
	e.line("")

	e.line("        public func validate() throws {")
	for _, f := range rd.Fields {
		e.emitValidateExpr("self."+swiftSurfFieldDecl(f.Name), f.Type, name+"."+f.Name, "            ")
	}
	e.line("        }")
	e.line("")

	// _decodeStrict(_:)
	e.line("        internal static func _decodeStrict(_ raw: _JSONValue) throws -> %s {", name)
	e.line("            let obj = try _expectObject(raw, field: %s)", swiftSurfQuote(name))
	e.line("            if obj.count != %d { throw SurfaceError.boundary(\"wrong field count for %s\") }", len(rd.Fields), name)
	args := make([]string, len(rd.Fields))
	for i, f := range rd.Fields {
		e.line("            guard let _raw%d = obj[%s] else { throw SurfaceError.boundary(\"missing field %s\") }", i, swiftSurfQuote(f.Name), f.Name)
		e.line("            let _f%d = %s", i, e.emitDecodeValueExpr(fmt.Sprintf("_raw%d", i), f.Type, name+"."+f.Name))
		args[i] = fmt.Sprintf("%s: _f%d", swiftSurfFieldDecl(f.Name), i)
	}
	e.line("            let decoded = %s(%s)", name, strings.Join(args, ", "))
	e.line("            try decoded.validate()")
	e.line("            return decoded")
	e.line("        }")
	e.line("")

	// _encodeJSON(into:)
	e.line("        internal func _encodeJSON(into out: inout Swift.String) throws {")
	e.line("            try validate()")
	e.line("            out.append(\"{\")")
	for i, f := range rd.Fields {
		if i > 0 {
			e.line("            out.append(\",\")")
		}
		e.line("            _appendJSONString(%s, to: &out)", swiftSurfQuote(f.Name))
		e.line("            out.append(\":\")")
		e.emitEncodeValueStmt("self."+swiftSurfFieldDecl(f.Name), f.Type, "            ")
	}
	e.line("            out.append(\"}\")")
	e.line("        }")
	e.line("")

	// Codable
	e.line("        public init(from decoder: Swift.Decoder) throws {")
	e.line("            let container = try decoder.container(keyedBy: _DynamicCodingKey.self)")
	e.line("            if container.allKeys.count != %d { throw SurfaceError.boundary(\"wrong field count for %s\") }", len(rd.Fields), name)
	for _, f := range rd.Fields {
		e.line("            self.%s = try container.decode(%s.self, forKey: _DynamicCodingKey(stringValue: %s))", swiftSurfFieldDecl(f.Name), e.swiftType(f.Type), swiftSurfQuote(f.Name))
	}
	e.line("            try self.validate()")
	e.line("        }")
	e.line("")
	e.line("        public func encode(to encoder: Swift.Encoder) throws {")
	e.line("            try validate()")
	e.line("            var container = encoder.container(keyedBy: _DynamicCodingKey.self)")
	for _, f := range rd.Fields {
		e.line("            try container.encode(self.%s, forKey: _DynamicCodingKey(stringValue: %s))", swiftSurfFieldDecl(f.Name), swiftSurfQuote(f.Name))
	}
	e.line("        }")
	e.line("    }")
	e.line("")
}

func (e *swiftSurfEmitter) emitBoundaryCodecs() {
	inName := e.prog.Input
	intentName := e.prog.Intent

	e.line("    public static func decodeModel(_ data: Foundation.Data) throws -> %s {", inName)
	e.line("        let raw = try _parseStrictJSON(data, limit: %d)", e.prog.Limits.MaxModel)
	e.line("        return try %s._decodeStrict(raw)", inName)
	e.line("    }")
	e.line("")
	e.line("    public static func decodeModel(_ json: Swift.String) throws -> %s {", inName)
	e.line("        try decodeModel(Foundation.Data(json.utf8))")
	e.line("    }")
	e.line("")
	e.line("    public static func encodeModel(_ model: %s) throws -> Foundation.Data {", inName)
	e.line("        var out = \"\"")
	e.line("        try model._encodeJSON(into: &out)")
	e.line("        let data = Foundation.Data(out.utf8)")
	e.line("        if data.count > %d { throw SurfaceError.budget(\"encoded model exceeds %d bytes\") }", e.prog.Limits.MaxModel, e.prog.Limits.MaxModel)
	e.line("        return data")
	e.line("    }")
	e.line("")

	e.line("    public static func decodeIntent(_ data: Foundation.Data) throws -> %s {", intentName)
	e.line("        let raw = try _parseStrictJSON(data, limit: %d)", e.prog.Limits.MaxMachineBytes)
	e.line("        return try %s._decodeStrict(raw)", intentName)
	e.line("    }")
	e.line("")
	e.line("    public static func decodeIntent(_ json: Swift.String) throws -> %s {", intentName)
	e.line("        try decodeIntent(Foundation.Data(json.utf8))")
	e.line("    }")
	e.line("")
	e.line("    public static func encodeIntent(_ intent: %s) throws -> Foundation.Data {", intentName)
	e.line("        var out = \"\"")
	e.line("        try intent._encodeJSON(into: &out)")
	e.line("        let data = Foundation.Data(out.utf8)")
	e.line("        if data.count > %d { throw SurfaceError.budget(\"encoded intent exceeds %d bytes\") }", e.prog.Limits.MaxMachineBytes, e.prog.Limits.MaxMachineBytes)
	e.line("        return data")
	e.line("    }")
	e.line("")

	if e.prog.Machine != nil {
		stName := e.prog.Machine.State
		e.line("    public static func decodeState(_ data: Foundation.Data) throws -> %s {", stName)
		e.line("        let raw = try _parseStrictJSON(data, limit: %d)", e.prog.Limits.MaxMachineBytes)
		e.line("        return try %s._decodeStrict(raw)", stName)
		e.line("    }")
		e.line("")
		e.line("    public static func decodeState(_ json: Swift.String) throws -> %s {", stName)
		e.line("        try decodeState(Foundation.Data(json.utf8))")
		e.line("    }")
		e.line("")
		e.line("    public static func encodeState(_ state: %s) throws -> Foundation.Data {", stName)
		e.line("        var out = \"\"")
		e.line("        try state._encodeJSON(into: &out)")
		e.line("        let data = Foundation.Data(out.utf8)")
		e.line("        if data.count > %d { throw SurfaceError.budget(\"encoded state exceeds %d bytes\") }", e.prog.Limits.MaxMachineBytes, e.prog.Limits.MaxMachineBytes)
		e.line("        return data")
		e.line("    }")
		e.line("")
	}
}

func (e *swiftSurfEmitter) emitMachine() error {
	m := e.prog.Machine
	stateCD, ok := e.choices[m.State]
	if !ok {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "missing checked machine state %s", m.State)
	}
	intentCD, ok := e.choices[e.prog.Intent]
	if !ok {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "missing checked machine intent %s", e.prog.Intent)
	}
	initTag, ok := m.Initial["tag"].(string)
	if !ok || initTag == "" {
		return spec.NewDiag(spec.ErrTarget, stateCD.Span, "missing initial state tag")
	}

	stateVariants := map[string]spec.VariantIR{}
	for _, v := range stateCD.Variants {
		stateVariants[v.Name] = v
	}
	intentVariants := map[string]spec.VariantIR{}
	for _, v := range intentCD.Variants {
		intentVariants[v.Name] = v
	}

	e.line("    private enum _Machine {")
	e.line("        static func initialState() -> %s { .%s }", m.State, swiftSurfCaseRef(initTag))
	e.line("")
	e.line("        static func update(_ state: %s, _ event: %s) throws -> %s {", m.State, e.prog.Intent, m.State)
	e.line("            try state.validate()")
	e.line("            try event.validate()")
	e.line("            let next: %s", m.State)
	e.line("            switch (state, event) {")
	for _, sTag := range slices.Sorted(maps.Keys(m.Cases)) {
		sv := stateVariants[sTag]
		for _, eTag := range slices.Sorted(maps.Keys(m.Cases[sTag])) {
			ev := intentVariants[eTag]
			expr := m.Cases[sTag][eTag]
			used := map[string]bool{}
			swiftSurfCollectMachineRefs(expr, used)
			sPat := swiftSurfMachinePattern(sv, "state", "_s_", used)
			ePat := swiftSurfMachinePattern(ev, "event", "_e_", used)
			e.line("            case (%s, %s):", sPat, ePat)
			e.emitMachineExpr(expr, stateVariants, "                ")
		}
	}
	e.line("            }")
	e.line("            try next.validate()")
	e.line("            return next")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    public static func initialState() -> %s { _Machine.initialState() }", m.State)
	e.line("")
	e.line("    public static func update(_ state: %s, _ event: %s) throws -> %s {", m.State, e.prog.Intent, m.State)
	e.line("        try _Machine.update(state, event)")
	e.line("    }")
	e.line("")
	return nil
}

func swiftSurfCollectMachineRefs(expr any, used map[string]bool) {
	arr, ok := expr.([]any)
	if !ok || len(arr) == 0 {
		return
	}
	switch arr[0] {
	case "get":
		if p, ok := arr[1].(string); ok {
			used[p] = true
		}
	case "make":
		if fields, ok := arr[2].(map[string]any); ok {
			for _, v := range fields {
				swiftSurfCollectMachineRefs(v, used)
			}
		}
	case "ifEq":
		swiftSurfCollectMachineRefs(arr[1], used)
		swiftSurfCollectMachineRefs(arr[2], used)
		swiftSurfCollectMachineRefs(arr[3], used)
		swiftSurfCollectMachineRefs(arr[4], used)
	}
}

func swiftSurfMachinePattern(v spec.VariantIR, root, varPrefix string, used map[string]bool) string {
	cname := swiftSurfCaseRef(v.Name)
	if len(v.Fields) == 0 {
		return "." + cname
	}
	parts := make([]string, len(v.Fields))
	for i, f := range v.Fields {
		fdecl := swiftSurfFieldDecl(f.Name)
		if used[root+"."+f.Name] {
			parts[i] = fmt.Sprintf("%s: let %s%s", fdecl, varPrefix, swiftSurfFieldRaw(f.Name))
		} else {
			parts[i] = fmt.Sprintf("%s: _", fdecl)
		}
	}
	return fmt.Sprintf(".%s(%s)", cname, strings.Join(parts, ", "))
}

func swiftSurfMachineGet(expr any) string {
	arr := expr.([]any)
	path := arr[1].(string)
	if strings.HasPrefix(path, "state.") {
		return "_s_" + swiftSurfFieldRaw(strings.TrimPrefix(path, "state."))
	}
	return "_e_" + swiftSurfFieldRaw(strings.TrimPrefix(path, "event."))
}

func (e *swiftSurfEmitter) emitMachineExpr(expr any, stateVariants map[string]spec.VariantIR, indent string) {
	arr := expr.([]any)
	switch arr[0] {
	case "state":
		e.line("%snext = state", indent)
	case "make":
		tag := arr[1].(string)
		fields := arr[2].(map[string]any)
		sv := stateVariants[tag]
		cname := swiftSurfCaseRef(tag)
		if len(sv.Fields) == 0 {
			e.line("%snext = .%s", indent, cname)
		} else {
			args := make([]string, len(sv.Fields))
			for i, f := range sv.Fields {
				args[i] = fmt.Sprintf("%s: %s", swiftSurfFieldDecl(f.Name), swiftSurfMachineGet(fields[f.Name]))
			}
			e.line("%snext = .%s(%s)", indent, cname, strings.Join(args, ", "))
		}
	case "ifEq":
		lhs := swiftSurfMachineGet(arr[1])
		rhs := swiftSurfMachineGet(arr[2])
		e.line("%sif %s == %s {", indent, lhs, rhs)
		e.emitMachineExpr(arr[3], stateVariants, indent+"    ")
		e.line("%s} else {", indent)
		e.emitMachineExpr(arr[4], stateVariants, indent+"    ")
		e.line("%s}", indent)
	}
}

func swiftSurfValidNamespace(ns string) bool {
	return swiftSurfIdentRe.MatchString(ns) && !swiftSurfForbiddenNamespaces[ns] && !swiftSurfKeywords[ns]
}

func swiftSurfPascal(s string) string {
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
	res := b.String()
	if res == "" {
		return "Surface"
	}
	return res
}

func swiftSurfCaseIdent(s string) string {
	if s == "" {
		return "unknown"
	}
	parts := strings.Split(s, "_")
	var b strings.Builder
	for i, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		if i == 0 {
			r[0] = unicode.ToLower(r[0])
		} else {
			r[0] = unicode.ToUpper(r[0])
		}
		b.WriteString(string(r))
	}
	return b.String()
}

func swiftSurfCaseDecl(s string) string {
	id := swiftSurfCaseIdent(s)
	if swiftSurfKeywords[id] {
		return "`" + id + "`"
	}
	return id
}

func swiftSurfCaseRef(s string) string {
	return swiftSurfCaseDecl(s)
}

func swiftSurfFieldRaw(s string) string {
	if s == "" {
		return "field"
	}
	parts := strings.Split(s, "_")
	var b strings.Builder
	for i, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		if i == 0 {
			r[0] = unicode.ToLower(r[0])
		} else {
			r[0] = unicode.ToUpper(r[0])
		}
		b.WriteString(string(r))
	}
	return b.String()
}

func swiftSurfFieldDecl(s string) string {
	id := swiftSurfFieldRaw(s)
	if swiftSurfKeywords[id] {
		return "`" + id + "`"
	}
	return id
}

func swiftSurfQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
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
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&b, `\u{%02X}`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
