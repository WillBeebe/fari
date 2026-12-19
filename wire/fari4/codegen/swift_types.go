package codegen

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// swiftLibKeywords lists Swift 6 keywords that must be backtick-escaped when
// emitted as identifiers in generated Swift source.
var swiftLibKeywords = map[string]bool{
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

// swiftLibUnbacktickableKeywords lists Swift reserved tokens that cannot be
// reliably used as member/type identifiers even when wrapped in backticks.
var swiftLibUnbacktickableKeywords = map[string]bool{
	"Protocol":  true,
	"Self":      true,
	"Type":      true,
	"_":         true,
	"deinit":    true,
	"init":      true,
	"self":      true,
	"subscript": true,
	"super":     true,
}

// swiftLibForbiddenNamespaces lists names rejected for SwiftOptions.Namespace
// because they collide with Swift/Foundation standard types or reserved words.
var swiftLibForbiddenNamespaces = map[string]bool{
	"Any":        true,
	"Array":      true,
	"Bool":       true,
	"Codable":    true,
	"Data":       true,
	"Dictionary": true,
	"Double":     true,
	"Equatable":  true,
	"Error":      true,
	"FariError":  true,
	"Foundation": true,
	"Hashable":   true,
	"Int":        true,
	"Protocol":   true,
	"Self":       true,
	"Sendable":   true,
	"String":     true,
	"Swift":      true,
	"Type":       true,
	"UInt16":     true,
	"UInt64":     true,
	"UInt8":      true,
	"Void":       true,
	"_":          true,
}

func swiftLibValidNamespace(ns string) bool {
	if ns == "" {
		return true
	}
	if swiftLibKeywords[ns] || swiftLibForbiddenNamespaces[ns] {
		return false
	}
	for i, r := range ns {
		if i == 0 {
			if !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_') {
				return false
			}
		} else {
			if !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_') {
				return false
			}
		}
	}
	return true
}

func swiftLibIsTypeKind(k spec.Kind) bool {
	return k.Tag == spec.KindType || k.Tag == spec.KindData
}

func swiftLibIsPositionalFieldName(name string) bool {
	if len(name) < 2 || name[0] != '_' {
		return false
	}
	for i := 1; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

func swiftLibVariantFieldName(f spec.FieldIR, idx int) string {
	if f.Name == "" || f.Name == "_" || swiftLibIsPositionalFieldName(f.Name) {
		return fmt.Sprintf("f%d", idx)
	}
	return f.Name
}

func swiftLibVariantFieldIsPositional(f spec.FieldIR) bool {
	return f.Name == "" || f.Name == "_" || swiftLibIsPositionalFieldName(f.Name)
}

func swiftLibSanitizeRunes(s string) (string, bool) {
	var b strings.Builder
	changed := false
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
			changed = true
		}
	}
	return b.String(), changed
}

func swiftLibEscapeIdent(raw string) string {
	if raw == "" {
		return "f4Value"
	}
	if swiftLibUnbacktickableKeywords[raw] {
		return "f4_" + raw
	}
	if swiftLibKeywords[raw] {
		return "`" + raw + "`"
	}
	return raw
}

func swiftLibStartsWithDigit(s string) bool {
	return len(s) > 0 && s[0] >= '0' && s[0] <= '9'
}

// swiftLibRawTypeIdent converts a Fari identifier to an un-backticked UpperCamelCase Swift identifier.
func swiftLibRawTypeIdent(s string) string {
	if s == "" {
		return "F4Type"
	}
	if swiftLibIsPositionalFieldName(s) {
		return "F" + s[1:]
	}
	clean, changed := swiftLibSanitizeRunes(s)
	parts := strings.Split(clean, "_")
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
	if res == "" || swiftLibStartsWithDigit(res) || changed {
		return "F4_" + res
	}
	if swiftLibUnbacktickableKeywords[res] {
		return "F4_" + res
	}
	return res
}

// swiftLibTypeIdent converts a Fari type/nominal name into a valid Swift type identifier.
func swiftLibTypeIdent(s string) string {
	raw := swiftLibRawTypeIdent(s)
	if swiftLibKeywords[raw] {
		return "`" + raw + "`"
	}
	return raw
}

// swiftLibRawLowerIdent converts a Fari identifier into an un-backticked lowerCamelCase Swift identifier.
func swiftLibRawLowerIdent(s string) string {
	if s == "" {
		return "value"
	}
	if swiftLibIsPositionalFieldName(s) {
		return "f" + s[1:]
	}
	clean, changed := swiftLibSanitizeRunes(s)
	parts := strings.Split(clean, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		if b.Len() == 0 {
			r[0] = unicode.ToLower(r[0])
		} else {
			r[0] = unicode.ToUpper(r[0])
		}
		b.WriteString(string(r))
	}
	res := b.String()
	if res == "" || res == "_" || swiftLibStartsWithDigit(res) || changed {
		return "f4_" + res
	}
	if swiftLibUnbacktickableKeywords[res] {
		return "f4_" + res
	}
	return res
}

// swiftLibLowerIdent converts a Fari value/field/case/function name into a valid Swift identifier
// with Swift keyword backtick escaping when required.
func swiftLibLowerIdent(s string) string {
	return swiftLibEscapeIdent(swiftLibRawLowerIdent(s))
}

// swiftLibCodingKeyIdent builds a collision-free Swift enum case name for CodingKeys.
func swiftLibCodingKeyIdent(jsonKey string) string {
	clean, _ := swiftLibSanitizeRunes(jsonKey)
	if clean == "" {
		return "f4_key"
	}
	return "f4k_" + clean
}

// swiftLibQuoteString quotes s as a Swift string literal, escaping control characters safely.
func swiftLibQuoteString(s string) string {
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
		case 0:
			b.WriteString(`\0`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u{%X}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func swiftLibTypeParamBinders(params []spec.Binder) []string {
	var names []string
	for _, b := range params {
		if swiftLibIsTypeKind(b.Kind) {
			names = append(names, swiftLibTypeIdent(b.Name))
		}
	}
	return names
}

func swiftLibTypeParamDecl(params []spec.Binder) string {
	names := swiftLibTypeParamBinders(params)
	if len(names) == 0 {
		return ""
	}
	return "<" + strings.Join(names, ", ") + ">"
}

func swiftLibTypeParamWhere(names []string, proto string) string {
	if len(names) == 0 {
		return ""
	}
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = fmt.Sprintf("%s: %s", n, proto)
	}
	return "where " + strings.Join(parts, ", ")
}

func swiftLibMakeParamSubst(params []spec.Binder, args []spec.StaticVal) map[string]spec.Type {
	sub := make(map[string]spec.Type, len(params))
	for i, b := range params {
		if i < len(args) && swiftLibIsTypeKind(b.Kind) && args[i].Type != nil {
			sub[b.Name] = args[i].Type
		}
	}
	return sub
}

func swiftLibSubstType(t spec.Type, sub map[string]spec.Type) spec.Type {
	if t == nil || len(sub) == 0 {
		return t
	}
	inner, _ := spec.UnwrapLabel(spec.Deref(t))
	switch x := inner.(type) {
	case *spec.TVar:
		if rep, ok := sub[x.Name]; ok && rep != nil {
			return rep
		}
		return x
	case *spec.TSeq:
		return &spec.TSeq{Elem: swiftLibSubstType(x.Elem, sub), Low: x.Low, High: x.High}
	case *spec.TOption:
		return &spec.TOption{Elem: swiftLibSubstType(x.Elem, sub)}
	case *spec.TResult:
		return &spec.TResult{Ok: swiftLibSubstType(x.Ok, sub), Err: swiftLibSubstType(x.Err, sub)}
	case *spec.TTuple:
		elems := make([]spec.Type, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = swiftLibSubstType(el, sub)
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		fields := make([]spec.RowField, len(x.Fields))
		for i, f := range x.Fields {
			fields[i] = spec.RowField{Name: f.Name, Type: swiftLibSubstType(f.Type, sub)}
		}
		return &spec.TRecord{Fields: fields, Tail: x.Tail, TailID: x.TailID}
	case *spec.TNominal:
		if len(x.Args) == 0 {
			return x
		}
		args := make([]spec.StaticVal, len(x.Args))
		copy(args, x.Args)
		for i, a := range args {
			if swiftLibIsTypeKind(a.Kind) {
				args[i].Type = swiftLibSubstType(a.Type, sub)
			}
		}
		return &spec.TNominal{ID: x.ID, Opaque: x.Opaque, Args: args, Derives: x.Derives, Use: x.Use}
	default:
		return inner
	}
}

func swiftLibTypeArgsOf(nom *spec.TNominal) []spec.Type {
	var out []spec.Type
	for _, a := range nom.Args {
		if swiftLibIsTypeKind(a.Kind) {
			out = append(out, a.Type)
		}
	}
	return out
}

func swiftLibRulingMaxRecourse(nom *spec.TNominal) (uint64, bool) {
	for _, a := range nom.Args {
		if a.Kind.Tag == spec.KindNat {
			if c, ok := a.Nat.IsConst(); ok && c.IsUint64() {
				return c.Uint64(), true
			}
		}
	}
	return 0, false
}

func swiftLibIsNullaryChoice(cd spec.ChoiceDefIR) bool {
	if len(swiftLibTypeParamBinders(cd.Params)) > 0 {
		return false
	}
	for _, v := range cd.Variants {
		if len(v.Fields) > 0 {
			return false
		}
	}
	return len(cd.Variants) > 0
}

func swiftLibIsUnitType(t spec.Type) bool {
	if t == nil {
		return false
	}
	in, _ := spec.UnwrapLabel(spec.Deref(t))
	p, ok := in.(*spec.TPrim)
	return ok && p.Kind == spec.PrimUnit
}

func swiftLibIsNeverType(t spec.Type) bool {
	if t == nil {
		return false
	}
	in, _ := spec.UnwrapLabel(spec.Deref(t))
	p, ok := in.(*spec.TPrim)
	return ok && p.Kind == spec.PrimNever
}

func swiftLibExprTypeOf(expr spec.ExprIR) spec.Type {
	if expr == nil {
		return nil
	}
	return expr.IRType()
}

func swiftLibIsPureUnitConst(expr spec.ExprIR) bool {
	if expr == nil {
		return true
	}
	c, ok := expr.(*spec.IRConst)
	return ok && c.Kind == spec.ConstUnit
}

func swiftLibTupleTypeName(arity int) string {
	return fmt.Sprintf("FariTuple%d", arity)
}

func (e *swiftLibEmitter) isRecursiveChoice(cd spec.ChoiceDefIR) bool {
	name := cd.ID.Name
	seen := make(map[string]bool)
	var mentions func(t spec.Type, depth int) bool
	mentions = func(t spec.Type, depth int) bool {
		if t == nil || depth > swiftLibMaxAliasDepth {
			return false
		}
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		switch x := t.(type) {
		case *spec.TNominal:
			if x.ID.Name == name {
				return true
			}
			for _, a := range swiftLibTypeArgsOf(x) {
				if mentions(a, depth+1) {
					return true
				}
			}
			if seen[x.ID.Name] {
				return false
			}
			seen[x.ID.Name] = true
			if td, ok := e.types[x.ID.Name]; ok {
				return mentions(td.Body, depth+1)
			}
			if rd, ok := e.records[x.ID.Name]; ok {
				for _, f := range rd.Fields {
					if mentions(f.Type, depth+1) {
						return true
					}
				}
			}
			if other, ok := e.choices[x.ID.Name]; ok {
				for _, v := range other.Variants {
					for _, f := range v.Fields {
						if mentions(f.Type, depth+1) {
							return true
						}
					}
				}
			}
		case *spec.TOption:
			return mentions(x.Elem, depth+1)
		case *spec.TResult:
			return mentions(x.Ok, depth+1) || mentions(x.Err, depth+1)
		case *spec.TTuple:
			for _, el := range x.Elems {
				if mentions(el, depth+1) {
					return true
				}
			}
		}
		return false
	}
	for _, v := range cd.Variants {
		for _, f := range v.Fields {
			if mentions(f.Type, 0) {
				return true
			}
		}
	}
	return false
}

func (e *swiftLibEmitter) unwrapAlias(t spec.Type) spec.Type {
	for depth := 0; depth < swiftLibMaxAliasDepth && t != nil; depth++ {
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
		body := spec.Deref(td.Body)
		body, _ = spec.UnwrapLabel(body)
		if _, isQty := body.(*spec.TQuantity); isQty {
			return t
		}
		if len(td.Params) > 0 && len(nom.Args) == len(td.Params) {
			body = swiftLibSubstType(body, swiftLibMakeParamSubst(td.Params, nom.Args))
		}
		t = body
	}
	return t
}

func (e *swiftLibEmitter) isBoundedQuantityNominal(t spec.Type) bool {
	if t == nil {
		return false
	}
	nom, ok := e.unwrapAlias(t).(*spec.TNominal)
	if !ok {
		return false
	}
	td, ok := e.types[nom.ID.Name]
	if !ok || td.Opaque {
		return false
	}
	body, _ := spec.UnwrapLabel(spec.Deref(td.Body))
	_, isQty := body.(*spec.TQuantity)
	return isQty
}

func (e *swiftLibEmitter) isUint64Backed(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch u.(type) {
	case *spec.TQuantity, *spec.TFin:
		return true
	case *spec.TNominal:
		return e.isBoundedQuantityNominal(u)
	}
	return false
}

func (e *swiftLibEmitter) isRawBytes(t spec.Type) bool {
	if t == nil {
		return false
	}
	tb, ok := e.unwrapAlias(t).(*spec.TBytes)
	return ok && tb.Kind == spec.BytesRaw
}

func (e *swiftLibEmitter) isStringType(t spec.Type) bool {
	if t == nil {
		return false
	}
	tb, ok := e.unwrapAlias(t).(*spec.TBytes)
	return ok && tb.Kind != spec.BytesRaw
}

func (e *swiftLibEmitter) containsOpenRow(t spec.Type, depth int) bool {
	if t == nil || depth > swiftLibMaxAliasDepth {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TRecord:
		return true
	case *spec.TSeq:
		return e.containsOpenRow(x.Elem, depth+1)
	case *spec.TOption:
		return e.containsOpenRow(x.Elem, depth+1)
	case *spec.TResult:
		return e.containsOpenRow(x.Ok, depth+1) || e.containsOpenRow(x.Err, depth+1)
	case *spec.TTuple:
		for _, el := range x.Elems {
			if e.containsOpenRow(el, depth+1) {
				return true
			}
		}
	case *spec.TNominal:
		for _, a := range swiftLibTypeArgsOf(x) {
			if e.containsOpenRow(a, depth+1) {
				return true
			}
		}
		if rd, ok := e.records[x.ID.Name]; ok {
			for _, f := range rd.Fields {
				if e.containsOpenRow(f.Type, depth+1) {
					return true
				}
			}
		}
		if cd, ok := e.choices[x.ID.Name]; ok {
			for _, v := range cd.Variants {
				for _, f := range v.Fields {
					if e.containsOpenRow(f.Type, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (e *swiftLibEmitter) swiftType(t spec.Type) string {
	return e.swiftTypeQualified(t, false)
}

func (e *swiftLibEmitter) swiftTypeQualified(t spec.Type, qualifyNS bool) string {
	pfx := ""
	if qualifyNS {
		pfx = e.nsPrefix()
	}
	if t == nil {
		return pfx + "FariUnit"
	}
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return pfx + "FariUnit"
		case spec.PrimBool:
			return "Bool"
		case spec.PrimToken:
			return "UInt16"
		case spec.PrimGlyph:
			return "UInt8"
		default:
			return pfx + "FariUnit"
		}
	case *spec.TQuantity, *spec.TFin:
		return "UInt64"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "Data"
		}
		return "String"
	case *spec.TVar:
		if swiftLibIsTypeKind(x.Kind) && e.typeParams[x.Name] {
			return swiftLibTypeIdent(x.Name)
		}
		return "any Sendable"
	case *spec.TTuple:
		if len(x.Elems) == 0 {
			return pfx + "FariUnit"
		}
		args := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			args[i] = e.swiftTypeQualified(el, qualifyNS)
		}
		return fmt.Sprintf("%s%s<%s>", pfx, swiftLibTupleTypeName(len(x.Elems)), strings.Join(args, ", "))
	case *spec.TRecord:
		return "[String: any Sendable]"
	case *spec.TSeq:
		return "[" + e.swiftTypeQualified(x.Elem, qualifyNS) + "]"
	case *spec.TOption:
		return fmt.Sprintf("%sOption<%s>", pfx, e.swiftTypeQualified(x.Elem, qualifyNS))
	case *spec.TResult:
		return fmt.Sprintf("%sResult<%s, %s>", pfx, e.swiftTypeQualified(x.Ok, qualifyNS), e.swiftTypeQualified(x.Err, qualifyNS))
	case *spec.TNominal:
		name := pfx + swiftLibTypeIdent(x.ID.Name)
		if len(x.Args) == 0 {
			return name
		}
		var targs []string
		for _, a := range x.Args {
			if swiftLibIsTypeKind(a.Kind) {
				targs = append(targs, e.swiftTypeQualified(a.Type, qualifyNS))
			}
		}
		if len(targs) > 0 {
			return fmt.Sprintf("%s<%s>", name, strings.Join(targs, ", "))
		}
		return name
	default:
		return "any Sendable"
	}
}

// swiftLibCtorInfo holds resolved Swift case metadata for a Fari constructor pattern.
type swiftLibCtorInfo struct {
	swiftCase string
	nullary   bool
	labels    []string // empty string => positional/unlabeled
	argTypes  []spec.Type
}

func (e *swiftLibEmitter) resolveCtorPat(pt *spec.CtorPat, valType spec.Type) (swiftLibCtorInfo, *spec.Diag) {
	u := e.unwrapAlias(valType)
	choiceName := pt.Qualifier
	if choiceName == "" {
		if nom, ok := u.(*spec.TNominal); ok {
			choiceName = nom.ID.Name
		}
	}

	if cd, ok := e.choices[choiceName]; ok {
		caseName := swiftLibLowerIdent(pt.Name)
		if swiftLibIsNullaryChoice(cd) {
			if len(pt.Args) > 0 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "nullary constructor %s.%s takes no pattern arguments", choiceName, pt.Name)
			}
			return swiftLibCtorInfo{swiftCase: caseName, nullary: true}, nil
		}
		var vIR *spec.VariantIR
		for i := range cd.Variants {
			if cd.Variants[i].Name == pt.Name {
				vIR = &cd.Variants[i]
				break
			}
		}
		if vIR == nil {
			return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "unknown variant %s.%s", choiceName, pt.Name)
		}
		if len(pt.Args) != len(vIR.Fields) {
			return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "variant %s.%s expects %d pattern args, got %d", choiceName, pt.Name, len(vIR.Fields), len(pt.Args))
		}
		var sub map[string]spec.Type
		if nom, ok := u.(*spec.TNominal); ok {
			sub = swiftLibMakeParamSubst(cd.Params, nom.Args)
		}
		info := swiftLibCtorInfo{
			swiftCase: caseName,
			labels:    make([]string, len(vIR.Fields)),
			argTypes:  make([]spec.Type, len(vIR.Fields)),
		}
		for fi, f := range vIR.Fields {
			if !swiftLibVariantFieldIsPositional(f) {
				info.labels[fi] = swiftLibLowerIdent(f.Name)
			}
			info.argTypes[fi] = swiftLibSubstType(f.Type, sub)
		}
		return info, nil
	}

	if optTy, ok := u.(*spec.TOption); ok || choiceName == "Option" || (choiceName == "" && (pt.Name == "None" || pt.Name == "Some")) {
		var elemTy spec.Type
		if optTy != nil {
			elemTy = optTy.Elem
		}
		switch pt.Name {
		case "None":
			if len(pt.Args) != 0 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Option.None takes 0 arguments")
			}
			return swiftLibCtorInfo{swiftCase: "none"}, nil
		case "Some":
			if len(pt.Args) != 1 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Option.Some takes 1 argument")
			}
			return swiftLibCtorInfo{swiftCase: "some", labels: []string{""}, argTypes: []spec.Type{elemTy}}, nil
		}
	}

	if resTy, ok := u.(*spec.TResult); ok || choiceName == "Result" || (choiceName == "" && (pt.Name == "Ok" || pt.Name == "Err")) {
		var okTy, errTy spec.Type
		if resTy != nil {
			okTy, errTy = resTy.Ok, resTy.Err
		}
		switch pt.Name {
		case "Ok":
			if len(pt.Args) != 1 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Result.Ok takes 1 argument")
			}
			return swiftLibCtorInfo{swiftCase: "ok", labels: []string{""}, argTypes: []spec.Type{okTy}}, nil
		case "Err":
			if len(pt.Args) != 1 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Result.Err takes 1 argument")
			}
			return swiftLibCtorInfo{swiftCase: "err", labels: []string{""}, argTypes: []spec.Type{errTy}}, nil
		}
	}

	if choiceName == "Verdict" || (choiceName == "" && (pt.Name == "Grant" || pt.Name == "Deny" || pt.Name == "Defer" || pt.Name == "Escalate")) {
		var targs []spec.Type
		if nom, ok := u.(*spec.TNominal); ok {
			targs = swiftLibTypeArgsOf(nom)
		}
		argTy := func(i int) spec.Type {
			if i < len(targs) {
				return targs[i]
			}
			return nil
		}
		switch pt.Name {
		case "Deny":
			if len(pt.Args) != 0 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Deny takes 0 arguments")
			}
			return swiftLibCtorInfo{swiftCase: "deny"}, nil
		case "Grant":
			if len(pt.Args) != 1 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Grant takes 1 argument")
			}
			return swiftLibCtorInfo{swiftCase: "grant", labels: []string{""}, argTypes: []spec.Type{argTy(0)}}, nil
		case "Defer":
			if len(pt.Args) != 1 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Defer takes 1 argument")
			}
			return swiftLibCtorInfo{swiftCase: "`defer`", labels: []string{""}, argTypes: []spec.Type{argTy(1)}}, nil
		case "Escalate":
			if len(pt.Args) != 1 {
				return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "Verdict.Escalate takes 1 argument")
			}
			return swiftLibCtorInfo{swiftCase: "escalate", labels: []string{""}, argTypes: []spec.Type{argTy(2)}}, nil
		}
	}

	if choiceName == "RangeError" || choiceName == "ArithError" {
		if len(pt.Args) != 0 {
			return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "%s.%s takes 0 arguments", choiceName, pt.Name)
		}
		return swiftLibCtorInfo{swiftCase: swiftLibLowerIdent(pt.Name), nullary: true}, nil
	}

	return swiftLibCtorInfo{}, spec.NewDiag(spec.ErrTarget, pt.Span, "unknown constructor pattern %q in swift_library target", pt.Name)
}

type swiftLibFiniteDomain struct {
	isBool   bool
	variants []string
}

func (e *swiftLibEmitter) finiteDomainOf(t spec.Type) (swiftLibFiniteDomain, bool) {
	if t == nil {
		return swiftLibFiniteDomain{}, false
	}
	switch u := e.unwrapAlias(t).(type) {
	case *spec.TPrim:
		if u.Kind == spec.PrimBool {
			return swiftLibFiniteDomain{isBool: true}, true
		}
	case *spec.TOption:
		return swiftLibFiniteDomain{variants: []string{"None", "Some"}}, true
	case *spec.TResult:
		return swiftLibFiniteDomain{variants: []string{"Ok", "Err"}}, true
	case *spec.TNominal:
		if cd, ok := e.choices[u.ID.Name]; ok && len(cd.Variants) > 0 {
			vs := make([]string, len(cd.Variants))
			for i, v := range cd.Variants {
				vs[i] = v.Name
			}
			return swiftLibFiniteDomain{variants: vs}, true
		}
		switch u.ID.Name {
		case "Verdict":
			return swiftLibFiniteDomain{variants: []string{"Grant", "Deny", "Defer", "Escalate"}}, true
		case "RangeError", "ArithError":
			return swiftLibFiniteDomain{variants: []string{"Overflow", "Underflow", "DivideByZero", "OutOfRange"}}, true
		}
	}
	return swiftLibFiniteDomain{}, false
}

func swiftLibPatCoversFiniteVal(p spec.Pattern, dom swiftLibFiniteDomain, idx int) bool {
	switch pt := p.(type) {
	case *spec.WildPat, *spec.VarPat:
		return true
	case *spec.LitPat:
		if !dom.isBool {
			return false
		}
		bl, ok := pt.Expr.(*spec.BoolLitExpr)
		if !ok {
			return false
		}
		return (idx == 1) == bl.Value
	case *spec.CtorPat:
		if dom.isBool || dom.variants[idx] != pt.Name {
			return false
		}
		for _, sub := range pt.Args {
			switch sub.(type) {
			case *spec.WildPat, *spec.VarPat:
			default:
				return false
			}
		}
		return true
	}
	return false
}

// isSwitchExhaustiveInSwift reports whether Swift's own compiler statically proves
// the switch exhaustive without needing a synthetic `default:` arm.
func (e *swiftLibEmitter) isSwitchExhaustiveInSwift(x *spec.IRCase, scTypes []spec.Type) bool {
	for _, arm := range x.Arms {
		if e.isArmIrrefutable(arm) {
			return true
		}
	}
	doms := make([]swiftLibFiniteDomain, len(scTypes))
	total := 1
	for i, t := range scTypes {
		dom, ok := e.finiteDomainOf(t)
		if !ok {
			return false
		}
		card := len(dom.variants)
		if dom.isBool {
			card = 2
		}
		if card <= 0 || total > e.maxEnum/card {
			return false
		}
		total *= card
		doms[i] = dom
	}
	tuple := make([]int, len(doms))
	for idx := 0; idx < total; idx++ {
		rem := idx
		for d := len(doms) - 1; d >= 0; d-- {
			card := len(doms[d].variants)
			if doms[d].isBool {
				card = 2
			}
			tuple[d] = rem % card
			rem /= card
		}
		covered := false
		for _, arm := range x.Arms {
			if arm.Guard != nil || len(arm.Patterns) != len(doms) {
				continue
			}
			allMatch := true
			for d := range doms {
				if !swiftLibPatCoversFiniteVal(arm.Patterns[d], doms[d], tuple[d]) {
					allMatch = false
					break
				}
			}
			if allMatch {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}
