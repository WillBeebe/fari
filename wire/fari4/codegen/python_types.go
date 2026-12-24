package codegen

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/codegen/internal/codegenw5"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// PythonOptions configures deterministic, stdlib-only Python 3.11+ code emission.
type PythonOptions struct {
	// Package sets the optional Python module/package label embedded in metadata.
	Package string
	// Stubs populates PythonOutput.Stubs with matching PEP 484 .pyi type stubs.
	Stubs bool
	// Async additionally emits Async* Protocol interfaces and async store/helper wrappers.
	Async bool
	// OptimizeTable lowers small closed finite pure decisions into flat tuple LUTs.
	OptimizeTable bool
	// SourceDigest optionally overrides the embedded SOURCE_SHA256 digest.
	SourceDigest string
	// MaxFiniteEnum overrides the finite lookup table ceiling (defaults to 4096).
	MaxFiniteEnum int
}

// PythonOutput bundles generated Python 3.11+ source, optional .pyi stubs,
// and canonical target-independent contract metadata.
type PythonOutput struct {
	Code               []byte
	Stubs              []byte
	SourceSHA256       string
	FARIContractSHA256 string
	PlanJSON           []byte
}

func pyIsKeyword(s string) bool {
	if len(s) > 8 || !w5ValidUTF8Cap(s, 1024) {
		return false
	}
	ok, err := codegenw5.TryIsPyKeyword(s)
	return err == nil && ok
}

// Built-in Python runtime/typing names that generated top-level user symbols must not shadow.
var pyReservedTopNames = map[string]bool{
	"Any": true, "ArithError": true, "Awaitable": true, "Callable": true,
	"ClassVar": true, "Deny": true, "Defer": true, "Err": true, "Escalate": true,
	"FariBoundaryError": true, "FariBudgetError": true, "FariError": true,
	"FariRuntimeError": true, "FariUnit": true, "FariValidationError": true,
	"Final": true, "Generic": true, "Grant": true, "IntEnum": true, "Line": true,
	"Literal": true, "Mapping": true, "NONE": true, "Never": true, "NoReturn": true,
	"None_": true, "Ok": true, "Option": true, "OptionNone": true, "Protocol": true,
	"RangeError": true, "Result": true, "Ruling": true, "Sequence": true, "Some": true,
	"StrEnum": true, "TypeAlias": true, "TypeVar": true, "UNIT": true, "Verdict": true,
	"assert_never": true, "bool": true, "bytes": true, "canonical_json": true,
	"dataclass": true, "dict": true, "float": true, "frozenset": true, "hashlib": true,
	"int": true, "json": true, "list": true, "object": true, "set": true,
	"sha256_hex": true, "str": true, "tuple": true, "type": true,
}

func pyValidPackage(pkg string) bool {
	if w5ValidUTF8Cap(pkg, 1024) {
		if ok, err := codegenw5.TryPyValidPackage(pkg); err == nil {
			return ok
		}
	}
	if pkg == "" {
		return true
	}
	for _, seg := range strings.Split(pkg, ".") {
		if seg == "" || pyIsKeyword(seg) {
			return false
		}
		for i := 0; i < len(seg); i++ {
			b := seg[i]
			ok := (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_' || (i > 0 && b >= '0' && b <= '9')
			if !ok {
				return false
			}
		}
	}
	return true
}

func pySanitizeIdent(s string) string {
	if w5ValidUTF8Cap(s, 1024) {
		if res, err := codegenw5.TryPySanitizeIdent(s); err == nil && res.Ok {
			return string(res.Out)
		}
	}
	if s == "" {
		return "v"
	}
	var b strings.Builder
	for i, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if i == 0 && r >= '0' && r <= '9' {
			b.WriteByte('_')
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "v"
	}
	if pyIsKeyword(out) {
		out += "_"
	}
	return out
}

func pyFieldIdent(s string) string {
	if w5ValidUTF8Cap(s, 1024) {
		if res, err := codegenw5.TryPyWrapIdent(0, s); err == nil && res.Ok {
			return string(res.Out)
		}
	}
	if isPositionalFieldName(s) {
		return "f" + s[1:]
	}
	out := pySanitizeIdent(s)
	if out == "fari_tag" || out == "tag" || out == "validate" || out == "to_json_obj" || out == "from_json_obj" {
		return out + "_"
	}
	return out
}

func pyVarIdent(s string) string {
	if w5ValidUTF8Cap(s, 1024) {
		if res, err := codegenw5.TryPyWrapIdent(1, s); err == nil && res.Ok {
			return string(res.Out)
		}
	}
	if s == "" || s == "_" {
		return "_unused"
	}
	out := pySanitizeIdent(s)
	if strings.HasPrefix(out, "_f4_") {
		return "v_" + out
	}
	return out
}

func pyTypeIdent(s string) string {
	if w5ValidUTF8Cap(s, 1024) {
		if res, err := codegenw5.TryPyWrapIdent(2, s); err == nil && res.Ok {
			return string(res.Out)
		}
	}
	out := pySanitizeIdent(s)
	if pyReservedTopNames[out] {
		return "F4_" + out
	}
	return out
}

func pyFuncIdent(s string) string {
	if w5ValidUTF8Cap(s, 1024) {
		if res, err := codegenw5.TryPyWrapIdent(3, s); err == nil && res.Ok {
			return string(res.Out)
		}
	}
	out := pySanitizeIdent(s)
	if pyReservedTopNames[out] {
		return "f4_" + out
	}
	return out
}

func pyPascalIdent(s string) string {
	clean, _ := sanitizeIdentRunes(s)
	parts := strings.Split(clean, "_")
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		rs := []rune(p)
		rs[0] = unicode.ToUpper(rs[0])
		b.WriteString(string(rs))
	}
	res := b.String()
	if res == "" {
		return "Fari"
	}
	if res[0] >= '0' && res[0] <= '9' {
		res = "F" + res
	}
	if pyIsKeyword(res) {
		res += "_"
	}
	return res
}

func pySnakeIdent(s string) string {
	if s == "" {
		return "fari"
	}
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1])) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	for strings.Contains(out, "__") {
		out = strings.ReplaceAll(out, "__", "_")
	}
	if out == "" {
		out = "fari"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	if pyIsKeyword(out) {
		out += "_"
	}
	return out
}

func pyQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&b, `\x%02x`, s[i])
			i++
			continue
		}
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
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else if r >= 0xd800 && r <= 0xdfff {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else if r <= 0x7e {
				b.WriteByte(byte(r))
			} else if r <= 0xffff {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				fmt.Fprintf(&b, `\U%08x`, r)
			}
		}
		i += size
	}
	b.WriteByte('"')
	return b.String()
}

func pyBytesLit(data []byte) string {
	var b strings.Builder
	b.Grow(len(data) + 3)
	b.WriteString(`b"`)
	for _, c := range data {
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
			if c >= 0x20 && c <= 0x7e {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func pyVariantClassName(choiceName, variantName string) string {
	return pyTypeIdent(choiceName) + "_" + pySanitizeIdent(variantName)
}

func pyChoiceTagEnumName(choiceName string) string {
	return pyTypeIdent(choiceName) + "Tag"
}

func pyTypeParamNames(params []spec.Binder) []string {
	var out []string
	seen := make(map[string]bool)
	for _, b := range params {
		if isGoTypeKind(b.Kind) {
			name := pyTypeIdent(b.Name)
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

func pyGenericSuffix(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "[" + strings.Join(names, ", ") + "]"
}

func pyIsBuiltInNominal(name string) bool {
	if !w5ValidUTF8Cap(name, 64) {
		return false
	}
	ok, err := codegenw5.TryPyIsBuiltinNominal(name)
	return err == nil && ok
}

func (e *pyLibEmitter) isNominalQuantityAlias(name string) (spec.TypeDefIR, *spec.TQuantity, bool) {
	td, ok := e.types[name]
	if !ok || len(typeParamBinders(td.Params)) > 0 {
		return spec.TypeDefIR{}, nil, false
	}
	inner := e.unwrapNonQuantityAlias(td.Body)
	q, ok := inner.(*spec.TQuantity)
	if !ok {
		return spec.TypeDefIR{}, nil, false
	}
	return td, q, true
}

func (e *pyLibEmitter) unwrapNonQuantityAlias(t spec.Type) spec.Type {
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
		t = substType(td.Body, makeParamSubst(td.Params, nom.Args))
	}
	return t
}

func (e *pyLibEmitter) unwrapAlias(t spec.Type) spec.Type {
	return e.unwrapNonQuantityAlias(t)
}

// nominalQuantityName reports whether t directly names a nominal Quantity/Range wrapper class
// (e.g., `type Score = Range<0, 100>`).
func (e *pyLibEmitter) nominalQuantityName(t spec.Type) (string, *spec.TQuantity, bool) {
	if t == nil {
		return "", nil, false
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	nom, ok := t.(*spec.TNominal)
	if !ok || len(nom.Args) > 0 {
		return "", nil, false
	}
	_, q, ok := e.isNominalQuantityAlias(nom.ID.Name)
	if !ok {
		return "", nil, false
	}
	return nom.ID.Name, q, true
}

// isIntBacked reports whether t represents an integer/quantity/fin/glyph/token value in Python.
func (e *pyLibEmitter) isIntBacked(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TQuantity, *spec.TFin:
		return true
	case *spec.TPrim:
		return x.Kind == spec.PrimGlyph || x.Kind == spec.PrimToken
	}
	return false
}

func (e *pyLibEmitter) isRawBytes(t spec.Type) bool {
	if t == nil {
		return false
	}
	tb, ok := e.unwrapAlias(t).(*spec.TBytes)
	return ok && tb.Kind == spec.BytesRaw
}

func (e *pyLibEmitter) isStringBacked(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TBytes:
		return x.Kind != spec.BytesRaw
	case *spec.TNominal:
		return x.ID.Name == "Line"
	}
	return false
}

func (e *pyLibEmitter) pyType(t spec.Type) string {
	if t == nil {
		return "Any"
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	switch x := t.(type) {
	case *spec.TVar:
		if isGoTypeKind(x.Kind) {
			return pyTypeIdent(x.Name)
		}
		return "Any"
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return "FariUnit"
		case spec.PrimNever:
			return "Never"
		case spec.PrimBool:
			return "bool"
		case spec.PrimToken, spec.PrimGlyph:
			return "int"
		default:
			return "Any"
		}
	case *spec.TQuantity, *spec.TFin:
		return "int"
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "bytes"
		}
		return "str"
	case *spec.TSeq:
		return "tuple[" + e.pyType(x.Elem) + ", ...]"
	case *spec.TTuple:
		if len(x.Elems) == 0 {
			return "tuple[()]"
		}
		parts := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			parts[i] = e.pyType(el)
		}
		return "tuple[" + strings.Join(parts, ", ") + "]"
	case *spec.TRecord:
		return "dict[str, Any]"
	case *spec.TOption:
		return "Option[" + e.pyType(x.Elem) + "]"
	case *spec.TResult:
		return "Result[" + e.pyType(x.Ok) + ", " + e.pyType(x.Err) + "]"
	case *spec.TFn:
		params := make([]string, len(x.Params))
		for i, p := range x.Params {
			params[i] = e.pyType(p)
		}
		return fmt.Sprintf("Callable[[%s], %s]", strings.Join(params, ", "), e.pyType(x.Ret))
	case *spec.TIndex:
		return fmt.Sprintf("dict[%s, %s]", e.pyType(x.Key), e.pyType(x.Value))
	case *spec.TSet:
		return fmt.Sprintf("frozenset[%s]", e.pyType(x.Key))
	case *spec.TExists:
		return e.pyType(x.Body)
	case *spec.TNominal:
		return e.pyNominalType(x)
	default:
		return "Any"
	}
}

func (e *pyLibEmitter) pyNominalType(x *spec.TNominal) string {
	name := x.ID.Name
	typeArgs := func() []string {
		var out []string
		for _, a := range x.Args {
			if isGoTypeKind(a.Kind) {
				out = append(out, e.pyType(a.Type))
			}
		}
		return out
	}
	switch name {
	case "Option":
		args := typeArgs()
		if len(args) == 1 {
			return "Option[" + args[0] + "]"
		}
		return "Option[Any]"
	case "Result":
		args := typeArgs()
		if len(args) == 2 {
			return "Result[" + args[0] + ", " + args[1] + "]"
		}
		return "Result[Any, Any]"
	case "Verdict":
		args := typeArgs()
		for len(args) < 3 {
			args = append(args, "Any")
		}
		return fmt.Sprintf("Verdict[%s, %s, %s]", args[0], args[1], args[2])
	case "Ruling":
		args := typeArgs()
		for len(args) < 4 {
			args = append(args, "Any")
		}
		return fmt.Sprintf("Ruling[%s, %s, %s, %s]", args[0], args[1], args[2], args[3])
	case "Line":
		return "Line"
	case "RangeError":
		return "RangeError"
	case "ArithError":
		return "ArithError"
	}
	if _, _, ok := e.isNominalQuantityAlias(name); ok {
		return pyTypeIdent(name)
	}
	if td, ok := e.types[name]; ok {
		args := typeArgs()
		if len(args) > 0 && len(typeParamBinders(td.Params)) > 0 {
			return pyTypeIdent(name) + "[" + strings.Join(args, ", ") + "]"
		}
		return pyTypeIdent(name)
	}
	if cd, ok := e.choices[name]; ok {
		args := typeArgs()
		if len(args) > 0 && len(typeParamBinders(cd.Params)) > 0 {
			return pyTypeIdent(name) + "[" + strings.Join(args, ", ") + "]"
		}
		return pyTypeIdent(name)
	}
	if rd, ok := e.records[name]; ok {
		args := typeArgs()
		if len(args) > 0 && len(typeParamBinders(rd.Params)) > 0 {
			return pyTypeIdent(name) + "[" + strings.Join(args, ", ") + "]"
		}
		return pyTypeIdent(name)
	}
	return pyTypeIdent(name)
}

func (e *pyLibEmitter) pyTypeArgsFromStatic(args []spec.StaticVal) []string {
	var out []string
	for _, a := range args {
		if isGoTypeKind(a.Kind) {
			out = append(out, e.pyType(a.Type))
		}
	}
	return out
}

func (e *pyLibEmitter) pyDefaultQuantityBounds(q *spec.TQuantity) (uint64, uint64, string) {
	lo, hi, ok := constUint64Bounds(q.Low, q.High)
	if !ok {
		lo, hi = 0, math.MaxUint64
	}
	dim := q.Dim.String()
	if dim == "" {
		dim = "1"
	}
	return lo, hi, dim
}

func (e *pyLibEmitter) collectAllTypeVars() []string {
	set := make(map[string]bool)
	addBinders := func(bs []spec.Binder) {
		for _, b := range bs {
			if isGoTypeKind(b.Kind) {
				set[pyTypeIdent(b.Name)] = true
			}
		}
	}
	for _, td := range e.mod.Types {
		addBinders(td.Params)
	}
	for _, rd := range e.mod.Records {
		addBinders(rd.Params)
	}
	for _, cd := range e.mod.Choices {
		addBinders(cd.Params)
		for _, v := range cd.Variants {
			addBinders(v.Exist)
		}
	}
	for _, rf := range e.mod.Refrains {
		addBinders(rf.Params)
	}
	// Built-in generic type variables.
	for _, name := range []string{"_T", "_E", "_G", "_W", "_Next"} {
		set[name] = true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// computeChoiceVariantAliases determines which payload-choice variant names are safe
// to export directly as unqualified aliases (e.g. `Circle = Shape_Circle`) without
// colliding with any choice/record/type/refrain/reserved/other-variant identifier.
func (e *pyLibEmitter) computeChoiceVariantAliases() map[string]string {
	blocked := make(map[string]bool)
	for k := range pyReservedTopNames {
		blocked[k] = true
	}
	for _, td := range e.mod.Types {
		blocked[pyTypeIdent(td.ID.Name)] = true
	}
	for _, rd := range e.mod.Records {
		blocked[pyTypeIdent(rd.ID.Name)] = true
	}
	for _, cd := range e.mod.Choices {
		blocked[pyTypeIdent(cd.ID.Name)] = true
		blocked[pyChoiceTagEnumName(cd.ID.Name)] = true
		if !isNullaryChoice(cd) {
			for _, v := range cd.Variants {
				blocked[pyVariantClassName(cd.ID.Name, v.Name)] = true
			}
		}
	}
	for _, rf := range e.mod.Refrains {
		blocked[pyFuncIdent(rf.Name)] = true
	}

	variantCount := make(map[string]int)
	for _, cd := range e.mod.Choices {
		if isNullaryChoice(cd) {
			continue
		}
		for _, v := range cd.Variants {
			variantCount[pySanitizeIdent(v.Name)]++
		}
	}

	aliases := make(map[string]string) // key: choiceName + "." + variantName -> alias name
	for _, cd := range e.mod.Choices {
		if isNullaryChoice(cd) {
			continue
		}
		for _, v := range cd.Variants {
			alias := pySanitizeIdent(v.Name)
			if variantCount[alias] == 1 && !blocked[alias] {
				aliases[cd.ID.Name+"."+v.Name] = alias
			}
		}
	}
	return aliases
}

// resolveChoiceForCtor resolves a constructor name (possibly qualified with its choice type)
// into the owning ChoiceDefIR and VariantIR, supporting built-in and module choices.
func (e *pyLibEmitter) resolveChoiceForCtor(ctorName string, expected spec.Type) (choiceName string, cd spec.ChoiceDefIR, v spec.VariantIR, isBuiltin bool, ok bool) {
	switch ctorName {
	case "None", "Some":
		return "Option", spec.ChoiceDefIR{}, spec.VariantIR{Name: ctorName}, true, true
	case "Ok", "Err":
		return "Result", spec.ChoiceDefIR{}, spec.VariantIR{Name: ctorName}, true, true
	case "Grant", "Deny", "Defer", "Escalate":
		return "Verdict", spec.ChoiceDefIR{}, spec.VariantIR{Name: ctorName}, true, true
	case "Ruling":
		return "Ruling", spec.ChoiceDefIR{}, spec.VariantIR{Name: ctorName}, true, true
	}
	if expected != nil {
		if nom, isNom := e.unwrapAlias(expected).(*spec.TNominal); isNom {
			if c, found := e.choices[nom.ID.Name]; found {
				for _, vr := range c.Variants {
					if vr.Name == ctorName {
						return c.ID.Name, c, vr, false, true
					}
				}
			}
		}
	}
	// Fallback: deterministic lookup across choices sorted by name.
	names := make([]string, 0, len(e.choices))
	for k := range e.choices {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		c := e.choices[name]
		for _, vr := range c.Variants {
			if vr.Name == ctorName {
				return c.ID.Name, c, vr, false, true
			}
		}
	}
	return "", spec.ChoiceDefIR{}, spec.VariantIR{}, false, false
}

func pySortedFields(rd spec.RecordDefIR, plan *BackendPlan) []spec.FieldIR {
	// Keep declaration order for Python dataclass construction, while PlanField provides FieldID order.
	return rd.Fields
}

type pyFiniteDim struct {
	kind     string // "bool", "choice", "fin", "range"
	size     int
	lo       uint64
	choiceCD spec.ChoiceDefIR
	nomQty   string
}

func (e *pyLibEmitter) finiteDimForType(t spec.Type, maxCells int) (pyFiniteDim, bool) {
	if t == nil {
		return pyFiniteDim{}, false
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	if qName, q, isNomQ := e.nominalQuantityName(t); isNomQ {
		lo, hi, ok := constUint64Bounds(q.Low, q.High)
		if !ok || hi < lo || hi-lo >= uint64(maxCells) {
			return pyFiniteDim{}, false
		}
		return pyFiniteDim{kind: "range", size: int(hi-lo) + 1, lo: lo, nomQty: qName}, true
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return pyFiniteDim{kind: "bool", size: 2}, true
		}
		if x.Kind == spec.PrimGlyph && x.Alphabet > 0 && x.Alphabet <= maxCells {
			return pyFiniteDim{kind: "fin", size: x.Alphabet}, true
		}
	case *spec.TFin:
		if c, ok := x.N.IsConst(); ok && c.IsUint64() && c.Uint64() > 0 && c.Uint64() <= uint64(maxCells) {
			return pyFiniteDim{kind: "fin", size: int(c.Uint64())}, true
		}
	case *spec.TQuantity:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok || hi < lo || hi-lo >= uint64(maxCells) {
			return pyFiniteDim{}, false
		}
		return pyFiniteDim{kind: "range", size: int(hi-lo) + 1, lo: lo}, true
	case *spec.TNominal:
		if cd, ok := e.choices[x.ID.Name]; ok && isNullaryChoice(cd) && len(cd.Variants) > 0 && len(cd.Variants) <= maxCells {
			return pyFiniteDim{kind: "choice", size: len(cd.Variants), choiceCD: cd}, true
		}
	}
	return pyFiniteDim{}, false
}

func evalSwitchDAGPoint(dag *bounds.SwitchDAG, dims []pyFiniteDim, coords []int) (int, bool) {
	cur := dag.Root
	for steps := 0; steps < len(dag.Nodes)+4; steps++ {
		if cur < 0 || cur >= len(dag.Nodes) {
			return -1, false
		}
		node := dag.Nodes[cur]
		switch node.Kind {
		case bounds.SwitchNodeLeaf:
			return node.ArmIndex, true
		case bounds.SwitchNodeBool:
			if len(node.Path.Fields) != 0 || node.Path.Column >= len(dims) || dims[node.Path.Column].kind != "bool" {
				return -1, false
			}
			if coords[node.Path.Column] == 0 {
				cur = node.FalseTarget
			} else {
				cur = node.TrueTarget
			}
		case bounds.SwitchNodeIntRange:
			if len(node.Path.Fields) != 0 || node.Path.Column >= len(dims) {
				return -1, false
			}
			dim := dims[node.Path.Column]
			val := new(big.Int).SetUint64(dim.lo + uint64(coords[node.Path.Column]))
			next := node.DefaultTarget
			for _, ic := range node.IntCases {
				lo, lok := new(big.Int).SetString(ic.Low, 10)
				hi, hok := new(big.Int).SetString(ic.High, 10)
				if lok && hok && val.Cmp(lo) >= 0 && val.Cmp(hi) <= 0 {
					next = ic.Target
					break
				}
			}
			cur = next
		case bounds.SwitchNodeCtor:
			if len(node.Path.Fields) != 0 || node.Path.Column >= len(dims) || dims[node.Path.Column].kind != "choice" {
				return -1, false
			}
			cd := dims[node.Path.Column].choiceCD
			vName := cd.Variants[coords[node.Path.Column]].Name
			next := node.DefaultTarget
			for _, cc := range node.CtorCases {
				if cc.Ctor == vName {
					next = cc.Target
					break
				}
			}
			cur = next
		default:
			return -1, false
		}
	}
	return -1, false
}

func (e *pyLibEmitter) tryConstPyExpr(expr spec.ExprIR, wantTy spec.Type) (string, bool) {
	if expr == nil {
		return "UNIT", true
	}
	switch x := expr.(type) {
	case *spec.IRReturn:
		return e.tryConstPyExpr(x.Value, wantTy)
	case *spec.IRConst:
		return e.constToPy(x, wantTy), true
	case *spec.IRCoerce:
		return e.tryConstPyExpr(x.Value, wantTy)
	case *spec.IRCtor:
		return e.tryConstCtorPy(x, wantTy)
	case *spec.IRTuple:
		if len(x.Elems) == 0 {
			return "()", true
		}
		parts := make([]string, len(x.Elems))
		var elemTys []spec.Type
		if tt, ok := e.unwrapAlias(wantTy).(*spec.TTuple); ok && len(tt.Elems) == len(x.Elems) {
			elemTys = tt.Elems
		}
		for i, el := range x.Elems {
			var et spec.Type
			if i < len(elemTys) {
				et = elemTys[i]
			}
			pe, ok := e.tryConstPyExpr(el, et)
			if !ok {
				return "", false
			}
			parts[i] = pe
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)", true
		}
		return "(" + strings.Join(parts, ", ") + ")", true
	case *spec.IRList:
		if len(x.Elems) == 0 {
			return "()", true
		}
		var elemTy spec.Type
		if sq, ok := e.unwrapAlias(wantTy).(*spec.TSeq); ok {
			elemTy = sq.Elem
		}
		parts := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			pe, ok := e.tryConstPyExpr(el, elemTy)
			if !ok {
				return "", false
			}
			parts[i] = pe
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)", true
		}
		return "(" + strings.Join(parts, ", ") + ")", true
	case *spec.IRRecord:
		if x.Nominal == nil {
			return "", false
		}
		rd, ok := e.records[x.Nominal.Name]
		if !ok {
			return "", false
		}
		byName := make(map[string]spec.ExprIR, len(x.Fields))
		for _, f := range x.Fields {
			byName[f.Name] = f.Value
		}
		args := make([]string, len(rd.Fields))
		for i, f := range rd.Fields {
			fv, exists := byName[f.Name]
			if !exists {
				return "", false
			}
			pe, ok := e.tryConstPyExpr(fv, f.Type)
			if !ok {
				return "", false
			}
			args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(f.Name), pe)
		}
		return fmt.Sprintf("%s(%s)", pyTypeIdent(rd.ID.Name), strings.Join(args, ", ")), true
	case *spec.IRPrim:
		if x.Op == "line" && len(x.Args) == 1 {
			if c, ok := x.Args[0].(*spec.IRConst); ok && c.Kind == spec.ConstString {
				return fmt.Sprintf("Line(%s)", pyQuote(c.Str)), true
			}
		}
		return "", false
	default:
		return "", false
	}
}

func (e *pyLibEmitter) tryConstCtorPy(x *spec.IRCtor, wantTy spec.Type) (string, bool) {
	expected := x.Type
	if expected == nil {
		expected = wantTy
	}
	if expected == nil && x.Choice.Name != "" {
		expected = &spec.TNominal{ID: x.Choice}
	}
	choiceName, cd, v, isBuiltin, ok := e.resolveChoiceForCtor(x.Variant, expected)
	if !ok {
		return "", false
	}
	if isBuiltin {
		switch x.Variant {
		case "None":
			return "NONE", true
		case "Deny":
			return "Deny()", true
		case "Some", "Ok", "Err", "Grant", "Defer", "Escalate":
			if len(x.Args) != 1 {
				return "", false
			}
			a, ok := e.tryConstPyExpr(x.Args[0], nil)
			if !ok {
				return "", false
			}
			return fmt.Sprintf("%s(%s)", x.Variant, a), true
		case "Ruling":
			if len(x.Args) != 3 {
				return "", false
			}
			a0, ok0 := e.tryConstPyExpr(x.Args[0], nil)
			a1, ok1 := e.tryConstPyExpr(x.Args[1], nil)
			a2, ok2 := e.tryConstPyExpr(x.Args[2], nil)
			if !ok0 || !ok1 || !ok2 {
				return "", false
			}
			return fmt.Sprintf("Ruling(%s, %s, %s)", a0, a1, a2), true
		}
		return "", false
	}
	if isNullaryChoice(cd) {
		return fmt.Sprintf("%s.%s", pyTypeIdent(choiceName), pySanitizeIdent(v.Name)), true
	}
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		var ft spec.Type
		if i < len(v.Fields) {
			ft = v.Fields[i].Type
		}
		pe, ok := e.tryConstPyExpr(a, ft)
		if !ok {
			return "", false
		}
		if i < len(v.Fields) {
			args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(variantFieldName(v.Fields[i], i)), pe)
		} else {
			args[i] = pe
		}
	}
	return fmt.Sprintf("%s(%s)", pyVariantClassName(choiceName, v.Name), strings.Join(args, ", ")), true
}

func (e *pyLibEmitter) pyCtorCasePattern(valType spec.Type, ctorName string) (casePat string, fieldAttrs []string, fieldTys []spec.Type) {
	u := e.unwrapAlias(valType)
	switch x := u.(type) {
	case *spec.TOption:
		if ctorName == "None" {
			return "OptionNone()", nil, nil
		}
		if ctorName == "Some" {
			return "Some()", []string{"value"}, []spec.Type{x.Elem}
		}
	case *spec.TResult:
		if ctorName == "Ok" {
			return "Ok()", []string{"value"}, []spec.Type{x.Ok}
		}
		if ctorName == "Err" {
			return "Err()", []string{"error"}, []spec.Type{x.Err}
		}
	case *spec.TNominal:
		if x.ID.Name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				targs := typeArgsOf(x)
				switch ctorName {
				case "Grant":
					var t0 spec.Type
					if len(targs) > 0 {
						t0 = targs[0]
					}
					return "Grant()", []string{"value"}, []spec.Type{t0}
				case "Deny":
					return "Deny()", nil, nil
				case "Defer":
					var t1 spec.Type
					if len(targs) > 1 {
						t1 = targs[1]
					}
					return "Defer()", []string{"value"}, []spec.Type{t1}
				case "Escalate":
					var t2 spec.Type
					if len(targs) > 2 {
						t2 = targs[2]
					}
					return "Escalate()", []string{"value"}, []spec.Type{t2}
				}
			}
		}
		if x.ID.Name == "Ruling" {
			if _, defined := e.records["Ruling"]; !defined {
				return "Ruling()", []string{"verdict", "reason", "recourse"}, nil
			}
		}
	}

	choiceName, cd, v, isBuiltin, ok := e.resolveChoiceForCtor(ctorName, valType)
	if ok && !isBuiltin {
		if isNullaryChoice(cd) {
			return fmt.Sprintf("%s.%s", pyTypeIdent(choiceName), pySanitizeIdent(v.Name)), nil, nil
		}
		sub := map[string]spec.Type{}
		if nom, isNom := u.(*spec.TNominal); isNom && len(cd.Params) > 0 {
			sub = makeParamSubst(cd.Params, nom.Args)
			if len(v.RetArgs) == len(nom.Args) {
				for i := range v.RetArgs {
					if isGoTypeKind(v.RetArgs[i].Kind) && isGoTypeKind(nom.Args[i].Kind) {
						matchTypeBindings(v.RetArgs[i].Type, nom.Args[i].Type, sub)
					}
				}
			}
		}
		attrs := make([]string, len(v.Fields))
		tys := make([]spec.Type, len(v.Fields))
		for i, f := range v.Fields {
			attrs[i] = pyFieldIdent(variantFieldName(f, i))
			tys[i] = substType(f.Type, sub)
		}
		return pyVariantClassName(choiceName, v.Name) + "()", attrs, tys
	}
	switch ctorName {
	case "None":
		return "OptionNone()", nil, nil
	case "Some":
		return "Some()", []string{"value"}, nil
	case "Ok":
		return "Ok()", []string{"value"}, nil
	case "Err":
		return "Err()", []string{"error"}, nil
	case "Grant":
		return "Grant()", []string{"value"}, nil
	case "Deny":
		return "Deny()", nil, nil
	case "Defer":
		return "Defer()", []string{"value"}, nil
	case "Escalate":
		return "Escalate()", []string{"value"}, nil
	}
	return pySanitizeIdent(ctorName) + "()", nil, nil
}

func (e *pyLibEmitter) isClosedCtorMatch(valType spec.Type, cases []bounds.SwitchCtorCase) bool {
	if valType == nil {
		return false
	}
	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		seen[c.Ctor] = true
	}
	u := e.unwrapAlias(valType)
	switch x := u.(type) {
	case *spec.TOption:
		return seen["None"] && seen["Some"]
	case *spec.TResult:
		return seen["Ok"] && seen["Err"]
	case *spec.TNominal:
		if x.ID.Name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				return seen["Grant"] && seen["Deny"] && seen["Defer"] && seen["Escalate"]
			}
		}
		if cd, ok := e.choices[x.ID.Name]; ok && len(cd.Variants) > 0 {
			for _, v := range cd.Variants {
				if !seen[v.Name] {
					return false
				}
			}
			return true
		}
	}
	return false
}

func pyAstLit(expr spec.Expr) (string, bool) {
	switch lit := expr.(type) {
	case *spec.BoolLitExpr:
		if lit.Value {
			return "True", true
		}
		return "False", true
	case *spec.IntLitExpr:
		return lit.Raw, true
	case *spec.StringLitExpr:
		return pyQuote(lit.Value), true
	default:
		return "", false
	}
}

func (e *pyLibEmitter) constToPy(c *spec.IRConst, wantTy spec.Type) string {
	switch c.Kind {
	case spec.ConstUnit:
		return "UNIT"
	case spec.ConstBool:
		if c.Bool {
			return "True"
		}
		return "False"
	case spec.ConstInt:
		ty := c.Type
		if ty == nil {
			ty = wantTy
		}
		if qName, _, isNomQ := e.nominalQuantityName(ty); isNomQ {
			return fmt.Sprintf("%s(%d)", pyTypeIdent(qName), c.Uint)
		}
		return strconv.FormatUint(c.Uint, 10)
	case spec.ConstString:
		ty := c.Type
		if ty == nil {
			ty = wantTy
		}
		if e.isRawBytes(ty) {
			return pyBytesLit([]byte(c.Str))
		}
		if ty != nil {
			if nom, ok := e.unwrapAlias(ty).(*spec.TNominal); ok && nom.ID.Name == "Line" {
				return fmt.Sprintf("Line(%s)", pyQuote(c.Str))
			}
		}
		return pyQuote(c.Str)
	case spec.ConstBytes:
		return pyBytesLit(c.Bytes)
	case spec.ConstGlyphWord:
		if len(c.Glyphs) == 0 {
			return "()"
		}
		parts := make([]string, len(c.Glyphs))
		for i, g := range c.Glyphs {
			parts[i] = strconv.FormatUint(uint64(g), 10)
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	default:
		return "UNIT"
	}
}

func (e *pyLibEmitter) tryEmitLUTRefrain(ref spec.RefrainIR, fnName string, params, paramNames []string, retTy string) (bool, *spec.Diag) {
	if !ref.IsDecision || len(ref.Params) > 0 || len(ref.Args) == 0 {
		return false, nil
	}
	var cs *spec.IRCase
	switch b := ref.Body.(type) {
	case *spec.IRCase:
		cs = b
	case *spec.IRReturn:
		if inner, ok := b.Value.(*spec.IRCase); ok {
			cs = inner
		}
	}
	if cs == nil || len(cs.Scrutinees) != len(ref.Args) {
		return false, nil
	}
	for i, sc := range cs.Scrutinees {
		var name string
		switch s := sc.(type) {
		case *spec.IRVar:
			name = s.Name
		case *spec.IRMove:
			name = s.Name
		case *spec.IRCopy:
			name = s.Name
		default:
			return false, nil
		}
		if name != ref.Args[i].Name {
			return false, nil
		}
	}
	dag, ok := e.plan.SwitchDAGFor(cs)
	if !ok || dag == nil || dag.Root < 0 || dag.HasUncovered {
		return false, nil
	}
	armConstExprs := make([]string, len(cs.Arms))
	for i, arm := range cs.Arms {
		if arm.Guard != nil || arm.IsRest || arm.Body == nil {
			return false, nil
		}
		ce, ok := e.tryConstPyExpr(arm.Body, ref.Ret)
		if !ok {
			return false, nil
		}
		armConstExprs[i] = ce
	}

	dims := make([]pyFiniteDim, len(ref.Args))
	total := 1
	maxCells := e.maxEnum
	if maxCells <= 0 {
		maxCells = spec.DefaultMaxFiniteEnum
	}
	for i, a := range ref.Args {
		dim, ok := e.finiteDimForType(a.Type, maxCells)
		if !ok || dim.size <= 0 || total > maxCells/dim.size {
			return false, nil
		}
		dims[i] = dim
		total *= dim.size
	}

	cells := make([]string, total)
	coords := make([]int, len(dims))
	for idx := 0; idx < total; idx++ {
		armIdx, ok := evalSwitchDAGPoint(dag, dims, coords)
		if !ok || armIdx < 0 || armIdx >= len(armConstExprs) {
			return false, nil
		}
		cells[idx] = armConstExprs[armIdx]
		for d := len(dims) - 1; d >= 0; d-- {
			coords[d]++
			if coords[d] < dims[d].size {
				break
			}
			coords[d] = 0
		}
	}

	lutName := "_F4_LUT_" + strings.ToUpper(fnName)
	fmt.Fprintf(&e.body, "%s: Final[tuple[%s, ...]] = (\n", lutName, retTy)
	for i, cell := range cells {
		if i%8 == 0 {
			e.body.WriteString("    ")
		}
		e.body.WriteString(cell)
		e.body.WriteByte(',')
		if i%8 == 7 || i == len(cells)-1 {
			e.body.WriteByte('\n')
		} else {
			e.body.WriteByte(' ')
		}
	}
	e.body.WriteString(")\n\n\n")

	fmt.Fprintf(&e.body, "def %s(%s) -> %s:\n", fnName, strings.Join(params, ", "), retTy)
	for i, a := range ref.Args {
		e.emitValidateStmt(paramNames[i], a.Type, ref.Name+"."+a.Name, "    ", 0)
	}
	idxExpr := ""
	for i, dim := range dims {
		var term string
		switch dim.kind {
		case "bool":
			term = fmt.Sprintf("(1 if %s else 0)", paramNames[i])
		case "choice":
			term = fmt.Sprintf("(%s.fari_tag - 1)", paramNames[i])
		case "fin":
			term = paramNames[i]
		case "range":
			raw := paramNames[i]
			if dim.nomQty != "" {
				raw += ".value"
			} else {
				raw = "_f4_unwrap_int(" + raw + ")"
			}
			if dim.lo == 0 {
				term = raw
			} else {
				term = fmt.Sprintf("(%s - %d)", raw, dim.lo)
			}
		}
		if i == 0 {
			idxExpr = term
		} else {
			idxExpr = fmt.Sprintf("((%s) * %d + %s)", idxExpr, dim.size, term)
		}
	}
	fmt.Fprintf(&e.body, "    return %s[%s]\n\n\n", lutName, idxExpr)
	return true, nil
}
