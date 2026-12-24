package codegen

import (
	"fmt"
	"go/token"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari4/codegen/internal/codegenw5"
	"github.com/WillBeebe/fari/wire/fari4/internal/targetpolicy"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// CheckGoPCM validates a PCM layout at a Go declaration or module boundary.
func CheckGoPCM(a *spec.TAudio, span spec.Span) *spec.Diag {
	// Zero is an invalid dimension. Use it for unresolved or unrepresentable
	// values too, so the Fari decision sees only exact uint64 sizes.
	dimension := func(n spec.NatExpr) uint64 {
		if v, ok := n.IsConst(); ok && v.IsUint64() {
			return v.Uint64()
		}
		return 0
	}
	admission, err := targetpolicy.GoPcm(dimension(a.Rate), dimension(a.Channels), dimension(a.Frames))
	if err != nil {
		return spec.NewDiag(spec.ErrTarget, span, "Go PCM admission failed: %v", err)
	}
	switch admission.Tag() {
	case targetpolicy.PCMAdmissionTagInvalidShape:
		return spec.NewDiag(spec.ErrTarget, span, "Go PCM requires positive, constant uint64 rate, channels and frames, got %s", a)
	case targetpolicy.PCMAdmissionTagOversized:
		limit, _ := admission.OversizedLimit()
		return spec.NewDiag(spec.ErrTarget, span, "Go PCM supports at most %d samples per chunk (channels × frames), got %s", limit, a)
	case targetpolicy.PCMAdmissionTagFits:
		return nil
	default:
		return spec.NewDiag(spec.ErrTarget, span, "invalid Go PCM admission for %s", a)
	}
}

func isGoTypeKind(k spec.Kind) bool {
	return k.Tag == spec.KindType || k.Tag == spec.KindData
}

func typeParamBinders(params []spec.Binder) []string {
	var names []string
	for _, b := range params {
		if isGoTypeKind(b.Kind) {
			names = append(names, exportIdent(b.Name))
		}
	}
	return names
}

func typeParamDecl(params []spec.Binder) string {
	names := typeParamBinders(params)
	if len(names) == 0 {
		return ""
	}
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = n + " any"
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func typeParamArgs(params []spec.Binder) string {
	names := typeParamBinders(params)
	if len(names) == 0 {
		return ""
	}
	return "[" + strings.Join(names, ", ") + "]"
}

func choiceCtorBinders(cd spec.ChoiceDefIR, v spec.VariantIR) []spec.Binder {
	if len(v.RetArgs) == 0 || len(v.RetArgs) != len(cd.Params) {
		var out []spec.Binder
		for _, b := range cd.Params {
			if isGoTypeKind(b.Kind) {
				out = append(out, b)
			}
		}
		return out
	}
	used := make(map[string]bool)
	inRet := make(map[string]bool)
	for i, ra := range v.RetArgs {
		if isGoTypeKind(cd.Params[i].Kind) {
			collectFreeTypeVars(ra.Type, used)
			collectFreeTypeVars(ra.Type, inRet)
		}
	}
	for _, f := range v.Fields {
		collectFreeTypeVars(f.Type, used)
	}
	seen := make(map[string]bool)
	var out []spec.Binder
	for _, b := range cd.Params {
		if isGoTypeKind(b.Kind) && used[b.Name] && !seen[b.Name] {
			seen[b.Name] = true
			out = append(out, b)
		}
	}
	for _, b := range v.Exist {
		if isGoTypeKind(b.Kind) && inRet[b.Name] && !seen[b.Name] {
			seen[b.Name] = true
			out = append(out, b)
		}
	}
	return out
}

func collectFreeTypeVars(t spec.Type, out map[string]bool) {
	if t == nil {
		return
	}
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TVar:
		if isGoTypeKind(x.Kind) {
			out[x.Name] = true
		}
	case *spec.TSeq:
		collectFreeTypeVars(x.Elem, out)
	case *spec.TOption:
		collectFreeTypeVars(x.Elem, out)
	case *spec.TResult:
		collectFreeTypeVars(x.Ok, out)
		collectFreeTypeVars(x.Err, out)
	case *spec.TTuple:
		for _, el := range x.Elems {
			collectFreeTypeVars(el, out)
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			collectFreeTypeVars(f.Type, out)
		}
	case *spec.TNominal:
		for _, a := range x.Args {
			if isGoTypeKind(a.Kind) {
				collectFreeTypeVars(a.Type, out)
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			collectFreeTypeVars(p, out)
		}
		collectFreeTypeVars(x.Ret, out)
	}
}

func makeParamSubst(params []spec.Binder, args []spec.StaticVal) map[string]spec.Type {
	sub := make(map[string]spec.Type, len(params))
	for i, b := range params {
		if i < len(args) && isGoTypeKind(b.Kind) && args[i].Type != nil {
			sub[b.Name] = args[i].Type
		}
	}
	return sub
}

func substType(t spec.Type, sub map[string]spec.Type) spec.Type {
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
		return &spec.TSeq{Elem: substType(x.Elem, sub), Low: x.Low, High: x.High}
	case *spec.TOption:
		return &spec.TOption{Elem: substType(x.Elem, sub)}
	case *spec.TResult:
		return &spec.TResult{Ok: substType(x.Ok, sub), Err: substType(x.Err, sub)}
	case *spec.TTuple:
		elems := make([]spec.Type, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = substType(el, sub)
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		fields := make([]spec.RowField, len(x.Fields))
		for i, f := range x.Fields {
			fields[i] = spec.RowField{Name: f.Name, Type: substType(f.Type, sub)}
		}
		return &spec.TRecord{Fields: fields, Tail: x.Tail, TailID: x.TailID}
	case *spec.TNominal:
		if len(x.Args) == 0 {
			return x
		}
		args := make([]spec.StaticVal, len(x.Args))
		copy(args, x.Args)
		for i, a := range args {
			if isGoTypeKind(a.Kind) {
				args[i].Type = substType(a.Type, sub)
			}
		}
		return &spec.TNominal{ID: x.ID, Opaque: x.Opaque, Args: args, Derives: x.Derives, Use: x.Use}
	default:
		return inner
	}
}

func matchTypeBindings(pat, actual spec.Type, out map[string]spec.Type) {
	if pat == nil || actual == nil {
		return
	}
	pat, _ = spec.UnwrapLabel(spec.Deref(pat))
	actual, _ = spec.UnwrapLabel(spec.Deref(actual))
	switch p := pat.(type) {
	case *spec.TVar:
		if isGoTypeKind(p.Kind) {
			if _, exists := out[p.Name]; !exists {
				out[p.Name] = actual
			}
		}
	case *spec.TSeq:
		if a, ok := actual.(*spec.TSeq); ok {
			matchTypeBindings(p.Elem, a.Elem, out)
		}
	case *spec.TOption:
		if a, ok := actual.(*spec.TOption); ok {
			matchTypeBindings(p.Elem, a.Elem, out)
		}
	case *spec.TResult:
		if a, ok := actual.(*spec.TResult); ok {
			matchTypeBindings(p.Ok, a.Ok, out)
			matchTypeBindings(p.Err, a.Err, out)
		}
	case *spec.TTuple:
		if a, ok := actual.(*spec.TTuple); ok && len(p.Elems) == len(a.Elems) {
			for i := range p.Elems {
				matchTypeBindings(p.Elems[i], a.Elems[i], out)
			}
		}
	case *spec.TNominal:
		if a, ok := actual.(*spec.TNominal); ok && p.ID.Name == a.ID.Name && len(p.Args) == len(a.Args) {
			for i := range p.Args {
				if isGoTypeKind(p.Args[i].Kind) && isGoTypeKind(a.Args[i].Kind) {
					matchTypeBindings(p.Args[i].Type, a.Args[i].Type, out)
				}
			}
		}
	}
}

func (e *libEmitter) isOpaqueBytesEq(t spec.Type) bool {
	if t == nil {
		return false
	}
	nom, ok := e.unwrapAlias(t).(*spec.TNominal)
	if !ok {
		return false
	}
	td, ok := e.types[nom.ID.Name]
	if !ok || !td.Opaque || !td.Derives[spec.PredEq] {
		return false
	}
	tb, ok := e.unwrapAlias(td.Body).(*spec.TBytes)
	return ok && tb.Kind == spec.BytesRaw
}

func (e *libEmitter) isRawBytes(t spec.Type) bool {
	if t == nil {
		return false
	}
	tb, ok := e.unwrapAlias(t).(*spec.TBytes)
	return ok && tb.Kind == spec.BytesRaw
}

func (e *libEmitter) isUint64Backed(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TQuantity, *spec.TFin:
		return true
	case *spec.TNominal:
		if td, ok := e.types[x.ID.Name]; ok && !td.Opaque {
			_, isQty := spec.Deref(td.Body).(*spec.TQuantity)
			return isQty
		}
	}
	return false
}

func isNeverType(t spec.Type) bool {
	if t == nil {
		return false
	}
	in, _ := spec.UnwrapLabel(spec.Deref(t))
	p, ok := in.(*spec.TPrim)
	return ok && p.Kind == spec.PrimNever
}

func exprTypeOf(expr spec.ExprIR) spec.Type {
	if expr == nil {
		return nil
	}
	return expr.IRType()
}

func isPositionalFieldName(name string) bool {
	if len(name) >= 2 && len(name) <= 1024 {
		if ok, err := codegenw5.TryIsPositionalFieldName([]byte(name)); err == nil {
			return ok
		}
	}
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

func sanitizeIdentRunes(s string) (string, bool) {
	var b strings.Builder
	changed := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
			changed = true
		}
	}
	return b.String(), changed
}

func variantFieldName(f spec.FieldIR, idx int) string {
	if f.Name == "" || f.Name == "_" || isPositionalFieldName(f.Name) {
		return fmt.Sprintf("f%d", idx)
	}
	return f.Name
}

func isNullaryChoice(cd spec.ChoiceDefIR) bool {
	if len(typeParamBinders(cd.Params)) > 0 {
		return false
	}
	for _, v := range cd.Variants {
		if len(v.Fields) > 0 {
			return false
		}
	}
	return len(cd.Variants) > 0
}

// Only exported aliases cross a module boundary. Transparent aliases are
// already expanded in the IR. Keep local nominal types and their constructors
// in the emitter's private namespace, including lowered variant names.
func (e *libEmitter) typeIdent(name string) string {
	if e.opt.Link != nil {
		_, choice := e.choices[name]
		_, record := e.records[name]
		if choice || record || e.types[name].Opaque && name != "Line" {
			return "f4_type_" + name
		}
		if !e.types[name].Export && (name == "Line" || name == "Ruling" || name == "Verdict") {
			return e.prelude("@") + name
		}
	}
	return exportIdent(name)
}

func constructorIdent(goName string) string {
	if strings.HasPrefix(goName, "f4_type_") {
		return "f4_new_" + strings.TrimPrefix(goName, "f4_type_")
	}
	if strings.HasPrefix(goName, "f4_builtin_") {
		return "f4_builtin_New" + strings.TrimPrefix(goName, "f4_builtin_")
	}
	return "New" + goName
}

// Public names form the Go API. Reject collisions at the declaration instead
// of silently renaming a constructor, variant, accessor or exported function.
func (e *libEmitter) checkGoNames(async bool) *spec.Diag {
	names := map[string]bool{"SourceSHA256": e.sourceDigest != ""}
	if async {
		names["OpenActor"], names["ErrInvalidEvent"] = true, true
	}
	reserve := func(name string, span spec.Span) *spec.Diag {
		if names[name] {
			return spec.NewDiag(spec.ErrTarget, span, "duplicate generated Go identifier %q", name)
		}
		names[name] = true
		return nil
	}
	for _, td := range e.mod.Types {
		if e.opt.Link != nil && !td.Export && !td.Opaque {
			continue
		}
		name := e.typeIdent(td.ID.Name)
		if d := reserve(name, td.Span); d != nil {
			return d
		}
		if _, quantity := spec.Deref(td.Body).(*spec.TQuantity); quantity && e.opt.Link == nil || td.Opaque {
			if d := reserve(constructorIdent(name), td.Span); d != nil {
				return d
			}
		}
	}
	for _, cd := range e.mod.Choices {
		name := e.typeIdent(cd.ID.Name)
		if d := reserve(name, cd.Span); d != nil {
			return d
		}
		nullary := isNullaryChoice(cd)
		prefix := name
		if !nullary {
			prefix += "Tag"
			if d := reserve(prefix, cd.Span); d != nil {
				return d
			}
		}
		for _, v := range cd.Variants {
			variant := exportIdent(v.Name)
			if d := reserve(prefix+variant, v.Span); d != nil {
				return d
			}
			if !nullary {
				if d := reserve(constructorIdent(name)+variant, v.Span); d != nil {
					return d
				}
			}
		}
	}
	for _, rd := range e.mod.Records {
		name := e.typeIdent(rd.ID.Name)
		if d := reserve(name, rd.Span); d != nil {
			return d
		}
		if d := reserve(constructorIdent(name), rd.Span); d != nil {
			return d
		}
		methods := map[string]bool{"Validate": true}
		for _, f := range rd.Fields {
			method := exportIdent(f.Name)
			if methods[method] {
				return spec.NewDiag(spec.ErrTarget, f.Span, "duplicate generated Go method %s.%s", name, method)
			}
			methods[method] = true
		}
	}
	for _, ref := range e.mod.Refrains {
		if d := reserve(e.refrainGoName(ref.Name), ref.Span); d != nil {
			return d
		}
	}
	return nil
}

func exportIdent(s string) string {
	if s == "" {
		return "X"
	}
	if isPositionalFieldName(s) {
		return "F" + s[1:]
	}
	clean, changed := sanitizeIdentRunes(s)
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
	if res == "" {
		return "X"
	}
	if changed || !token.IsIdentifier(res) || token.Lookup(res) != token.IDENT || !token.IsExported(res) {
		return "F4_" + res
	}
	return res
}

func lowerIdent(s string) string {
	if s == "" {
		return "v"
	}
	if isPositionalFieldName(s) {
		return "f" + s[1:]
	}
	clean, changed := sanitizeIdentRunes(s)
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
	if res == "" || res == "_" || changed || !token.IsIdentifier(res) || token.Lookup(res) != token.IDENT {
		return "f4_" + res
	}
	return res
}
