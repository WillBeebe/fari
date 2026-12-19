package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// SwiftOptions configures zero-dependency Foundation-only Swift 6 library
// emission for Fari 4 pure modules.
type SwiftOptions struct {
	// Namespace optionally wraps all generated types, choices, records,
	// decisions, and refrains inside `public enum <Namespace>: Sendable { ... }`.
	// When empty, declarations are emitted at file scope.
	Namespace string
	// SourceDigest optionally overrides the embedded source SHA-256 hex digest.
	SourceDigest string
	// OptimizeTable is accepted for API symmetry with LibraryOptions.
	OptimizeTable bool
	// MaxFiniteEnum overrides the finite enumeration ceiling (defaults to
	// mod.Profile.MaxFiniteEnum or spec.DefaultMaxFiniteEnum).
	MaxFiniteEnum int
}

// EmitSwiftLibrary lowers a checked Fari 4 ModuleIR into deterministic,
// zero-dependency Foundation-only Swift 6 source (`Sendable`, `Equatable`,
// `Hashable`, `Codable`, bounded `validate() throws`, Swift keyword backtick
// escaping, and optional `public enum <Namespace>` wrapping).
func EmitSwiftLibrary(mod *spec.ModuleIR, opt SwiftOptions) ([]byte, *spec.Diag) {
	if !swiftLibValidNamespace(opt.Namespace) {
		return nil, spec.NewDiag(
			spec.ErrTarget,
			spec.Span{},
			"invalid Swift namespace %q",
			opt.Namespace,
		)
	}
	if d := checkModuleEffects(mod, unsupportedLibraryEffects, "swift_library"); d != nil {
		return nil, d
	}

	e := swiftLibNewEmitter(mod, opt)
	if d := e.emitAll(); d != nil {
		return nil, d
	}
	return e.assemble(), nil
}

type swiftLibEmitter struct {
	mod          *spec.ModuleIR
	opt          SwiftOptions
	maxEnum      int
	sourceDigest string

	body       bytes.Buffer
	extensions bytes.Buffer

	records  map[string]spec.RecordDefIR
	choices  map[string]spec.ChoiceDefIR
	types    map[string]spec.TypeDefIR
	refrains map[string]spec.RefrainIR

	needUnit        bool
	needOption      bool
	needResult      bool
	needVerdict     bool
	needRuling      bool
	needLine        bool
	needRangeError  bool
	needArithError  bool
	needValidateAny bool
	needTuples      map[int]bool
	tmpSeq          int

	typeParams map[string]bool
	curRet     spec.Type
	localEnv   map[string]string
	localUsed  map[string]int
}

func swiftLibNewEmitter(mod *spec.ModuleIR, opt SwiftOptions) *swiftLibEmitter {
	maxEnum := opt.MaxFiniteEnum
	if maxEnum <= 0 {
		maxEnum = mod.Profile.MaxFiniteEnum
	}
	if maxEnum <= 0 {
		maxEnum = spec.DefaultMaxFiniteEnum
	}
	digest := opt.SourceDigest
	if digest == "" {
		digest = mod.Interface.SourceDigest
	}
	if digest == "" && mod.Source != nil && len(mod.Source.Bytes) > 0 {
		sum := sha256.Sum256(mod.Source.Bytes)
		digest = hex.EncodeToString(sum[:])
	}

	e := &swiftLibEmitter{
		mod:          mod,
		opt:          opt,
		maxEnum:      maxEnum,
		sourceDigest: digest,
		records:      make(map[string]spec.RecordDefIR, len(mod.Records)),
		choices:      make(map[string]spec.ChoiceDefIR, len(mod.Choices)),
		types:        make(map[string]spec.TypeDefIR, len(mod.Types)),
		refrains:     make(map[string]spec.RefrainIR, len(mod.Refrains)),
		needTuples:   make(map[int]bool),
	}
	for _, r := range mod.Records {
		e.records[r.ID.Name] = r
	}
	for _, c := range mod.Choices {
		e.choices[c.ID.Name] = c
	}
	for _, t := range mod.Types {
		e.types[t.ID.Name] = t
	}
	for _, ref := range mod.Refrains {
		e.refrains[ref.Name] = ref
	}
	return e
}

func (e *swiftLibEmitter) nsPrefix() string {
	if e.opt.Namespace == "" {
		return ""
	}
	return e.opt.Namespace + "."
}

func (e *swiftLibEmitter) errorTypeRef() string {
	return "FariError"
}

func (e *swiftLibEmitter) extErrorTypeRef() string {
	return e.nsPrefix() + "FariError"
}

func (e *swiftLibEmitter) freshTmp() string {
	e.tmpSeq++
	return fmt.Sprintf("_f4v%d", e.tmpSeq)
}

func (e *swiftLibEmitter) pushTypeParams(params []spec.Binder) func() {
	prev := e.typeParams
	next := make(map[string]bool, len(params))
	for _, b := range params {
		if swiftLibIsTypeKind(b.Kind) {
			next[b.Name] = true
		}
	}
	e.typeParams = next
	return func() { e.typeParams = prev }
}

func (e *swiftLibEmitter) captureBody(fn func()) []byte {
	prev := e.body
	e.body = bytes.Buffer{}
	defer func() { e.body = prev }()
	fn()
	return append([]byte(nil), e.body.Bytes()...)
}

func (e *swiftLibEmitter) emitAll() *spec.Diag {
	e.scanPreludeNeeds()
	e.emitPrelude()

	for _, td := range e.mod.Types {
		e.emitTypeDef(td)
	}
	for _, cd := range e.mod.Choices {
		e.emitChoiceDef(cd)
	}
	for _, rd := range e.mod.Records {
		e.emitRecordDef(rd)
	}
	for _, ref := range e.mod.Refrains {
		if d := e.emitRefrain(ref); d != nil {
			return d
		}
	}

	if e.sourceDigest != "" {
		staticKw := ""
		if e.opt.Namespace != "" {
			staticKw = "static "
		}
		fmt.Fprintf(&e.body, "// sourceSHA256 is the exact SHA-256 digest of the Fari 4 source.\npublic %slet sourceSHA256: String = %s\n",
			staticKw, swiftLibQuoteString(e.sourceDigest))
	}
	return nil
}

func (e *swiftLibEmitter) scanPreludeNeeds() {
	var walkType func(t spec.Type)
	walkType = func(t spec.Type) {
		if t == nil {
			return
		}
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		switch x := t.(type) {
		case *spec.TPrim:
			if x.Kind == spec.PrimUnit || x.Kind == spec.PrimNever {
				e.needUnit = true
			}
		case *spec.TOption:
			e.needOption = true
			walkType(x.Elem)
		case *spec.TResult:
			e.needResult = true
			walkType(x.Ok)
			walkType(x.Err)
		case *spec.TSeq:
			walkType(x.Elem)
		case *spec.TTuple:
			if len(x.Elems) == 0 {
				e.needUnit = true
			} else {
				e.needTuples[len(x.Elems)] = true
			}
			for _, el := range x.Elems {
				walkType(el)
			}
		case *spec.TRecord:
			for _, f := range x.Fields {
				walkType(f.Type)
			}
		case *spec.TFn:
			for _, p := range x.Params {
				walkType(p)
			}
			walkType(x.Ret)
		case *spec.TNominal:
			switch x.ID.Name {
			case "Verdict":
				e.needVerdict = true
			case "Ruling":
				e.needVerdict = true
				e.needRuling = true
				e.needLine = true
			case "Line":
				e.needLine = true
			case "RangeError":
				e.needRangeError = true
			case "ArithError":
				e.needArithError = true
			}
			for _, a := range x.Args {
				if swiftLibIsTypeKind(a.Kind) {
					walkType(a.Type)
				}
			}
		}
	}

	var walkExpr func(expr spec.ExprIR)
	walkExpr = func(expr spec.ExprIR) {
		if expr == nil {
			return
		}
		walkType(expr.IRType())
		switch x := expr.(type) {
		case *spec.IRConst:
			if x.Kind == spec.ConstUnit {
				e.needUnit = true
			}
		case *spec.IRDrop:
			e.needUnit = true
		case *spec.IRLet:
			walkType(x.BindTy)
			walkExpr(x.Value)
			walkExpr(x.Body)
		case *spec.IRSeq:
			for _, s := range x.Steps {
				walkExpr(s)
			}
		case *spec.IRTuple:
			if len(x.Elems) == 0 {
				e.needUnit = true
			} else {
				e.needTuples[len(x.Elems)] = true
			}
			for _, el := range x.Elems {
				walkExpr(el)
			}
		case *spec.IRList:
			for _, el := range x.Elems {
				walkExpr(el)
			}
		case *spec.IRRecord:
			if x.Nominal != nil && x.Nominal.Name == "Ruling" {
				e.needVerdict = true
				e.needRuling = true
				e.needLine = true
			}
			for _, f := range x.Fields {
				walkExpr(f.Value)
			}
		case *spec.IRCtor:
			switch x.Choice.Name {
			case "Option":
				e.needOption = true
			case "Result":
				e.needResult = true
			case "Verdict":
				e.needVerdict = true
			case "RangeError":
				e.needRangeError = true
			case "ArithError":
				e.needArithError = true
			}
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *spec.IRField:
			walkExpr(x.Target)
		case *spec.IRCase:
			for _, s := range x.Scrutinees {
				walkExpr(s)
			}
			for _, arm := range x.Arms {
				walkExpr(arm.Guard)
				walkExpr(arm.Body)
			}
		case *spec.IRIf:
			walkExpr(x.Cond)
			walkExpr(x.Then)
			walkExpr(x.Else)
		case *spec.IRApply:
			walkExpr(x.Callee)
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *spec.IRPrim:
			switch x.Op {
			case "line", "parse_line":
				e.needLine = true
			case "head", "get", "narrow":
				e.needOption = true
			}
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *spec.IRClosure:
			walkExpr(x.Body)
		case *spec.IRReturn:
			walkExpr(x.Value)
		case *spec.IRCoerce:
			walkType(x.From)
			walkType(x.To)
			walkExpr(x.Value)
		case *spec.IRHandle:
			walkExpr(x.Body)
			walkExpr(x.Handler)
		case *spec.IREncore:
			walkExpr(x.Body)
			walkExpr(x.Handler)
		case *spec.IRRepeat:
			walkExpr(x.Body)
		case *spec.IRUsing:
			walkExpr(x.Value)
			walkExpr(x.Body)
		case *spec.IRScope:
			walkExpr(x.Issuer)
			walkExpr(x.Body)
		case *spec.IRServe:
			walkExpr(x.Value)
		}
	}

	for _, td := range e.mod.Types {
		walkType(td.Body)
	}
	for _, cd := range e.mod.Choices {
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				walkType(f.Type)
			}
		}
	}
	for _, rd := range e.mod.Records {
		for _, f := range rd.Fields {
			walkType(f.Type)
		}
	}
	for _, ref := range e.mod.Refrains {
		for _, a := range ref.Args {
			walkType(a.Type)
		}
		walkType(ref.Ret)
		walkExpr(ref.Body)
	}
	for _, expr := range e.mod.TopLevel {
		walkExpr(expr)
	}

	if _, ok := e.types["Line"]; ok {
		e.needLine = false
	}
	if _, ok := e.choices["Option"]; ok {
		e.needOption = false
	}
	if _, ok := e.choices["Result"]; ok {
		e.needResult = false
	}
	if _, ok := e.choices["Verdict"]; ok {
		e.needVerdict = false
	}
	if _, ok := e.records["Ruling"]; ok {
		e.needRuling = false
	}
	if _, ok := e.choices["RangeError"]; ok {
		e.needRangeError = false
	}
	if _, ok := e.choices["ArithError"]; ok {
		e.needArithError = false
	}
}

func (e *swiftLibEmitter) registerValidatable(typeName string) {
	e.needValidateAny = true
	fmt.Fprintf(&e.extensions, "extension %s%s: _FariValidatable {}\n", e.nsPrefix(), typeName)
}

func (e *swiftLibEmitter) emitPrelude() {
	e.body.WriteString(`public enum FariError: Error, Sendable, Equatable, Hashable, CustomStringConvertible {
    case validation(String)
    case runtime(String)

    public var description: String {
        switch self {
        case .validation(let message):
            return message
        case .runtime(let message):
            return message
        }
    }
}

`)

	if e.needUnit {
		e.body.WriteString(`public struct FariUnit: Sendable, Equatable, Hashable, Codable {
    public init() {}

    public func validate() throws {}
}

`)
		e.registerValidatable("FariUnit")
	}

	if len(e.needTuples) > 0 {
		arities := make([]int, 0, len(e.needTuples))
		for n := range e.needTuples {
			arities = append(arities, n)
		}
		sort.Ints(arities)
		for _, n := range arities {
			e.emitTupleStruct(n)
		}
	}

	if e.needRangeError {
		e.emitBuiltinErrorEnum("RangeError")
	}
	if e.needArithError {
		e.emitBuiltinErrorEnum("ArithError")
	}

	if e.needOption {
		e.needValidateAny = true
		e.body.WriteString(`public enum Option<T> {
    case none
    case some(T)

    public func validate() throws {
        switch self {
        case .none:
            break
        case .some(let value):
            try _fariValidateAny(value)
        }
    }

    fileprivate enum CodingKeys: String, CodingKey {
        case _fariTag = "tag"
        case f4k_value = "value"
    }
}

`)
		qn := e.nsPrefix() + "Option"
		fmt.Fprintf(&e.extensions, `extension %s: _FariValidatable {}
extension %s: Sendable where T: Sendable {}
extension %s: Equatable where T: Equatable {}
extension %s: Hashable where T: Hashable {}
extension %s: Codable where T: Codable {
    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        let tag = try container.decode(String.self, forKey: ._fariTag)
        switch tag {
        case "None":
            self = .none
        case "Some":
            let value = try container.decode(T.self, forKey: .f4k_value)
            self = .some(value)
        default:
            throw DecodingError.dataCorruptedError(forKey: ._fariTag, in: container, debugDescription: "invalid Option tag: \(tag)")
        }
        try self.validate()
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .none:
            try container.encode("None", forKey: ._fariTag)
        case .some(let value):
            try container.encode("Some", forKey: ._fariTag)
            try container.encode(value, forKey: .f4k_value)
        }
    }
}

`, qn, qn, qn, qn, qn)
	}

	if e.needResult {
		e.needValidateAny = true
		e.body.WriteString(`public enum Result<T, E> {
    case ok(T)
    case err(E)

    public func validate() throws {
        switch self {
        case .ok(let value):
            try _fariValidateAny(value)
        case .err(let error):
            try _fariValidateAny(error)
        }
    }

    fileprivate enum CodingKeys: String, CodingKey {
        case _fariTag = "tag"
        case f4k_value = "value"
    }
}

`)
		qn := e.nsPrefix() + "Result"
		fmt.Fprintf(&e.extensions, `extension %s: _FariValidatable {}
extension %s: Sendable where T: Sendable, E: Sendable {}
extension %s: Equatable where T: Equatable, E: Equatable {}
extension %s: Hashable where T: Hashable, E: Hashable {}
extension %s: Codable where T: Codable, E: Codable {
    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        let tag = try container.decode(String.self, forKey: ._fariTag)
        switch tag {
        case "Ok":
            let value = try container.decode(T.self, forKey: .f4k_value)
            self = .ok(value)
        case "Err":
            let error = try container.decode(E.self, forKey: .f4k_value)
            self = .err(error)
        default:
            throw DecodingError.dataCorruptedError(forKey: ._fariTag, in: container, debugDescription: "invalid Result tag: \(tag)")
        }
        try self.validate()
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .ok(let value):
            try container.encode("Ok", forKey: ._fariTag)
            try container.encode(value, forKey: .f4k_value)
        case .err(let error):
            try container.encode("Err", forKey: ._fariTag)
            try container.encode(error, forKey: .f4k_value)
        }
    }
}

`, qn, qn, qn, qn, qn)
	}

	if e.needLine {
		e.emitLineType("Line", 1, 1024)
	}

	if e.needVerdict {
		e.needValidateAny = true
		e.body.WriteString("public enum Verdict<G, W, E> {\n" +
			"    case grant(G)\n" +
			"    case deny\n" +
			"    case `defer`(W)\n" +
			"    case escalate(E)\n\n" +
			"    public func validate() throws {\n" +
			"        switch self {\n" +
			"        case .grant(let value):\n" +
			"            try _fariValidateAny(value)\n" +
			"        case .deny:\n" +
			"            break\n" +
			"        case .`defer`(let value):\n" +
			"            try _fariValidateAny(value)\n" +
			"        case .escalate(let value):\n" +
			"            try _fariValidateAny(value)\n" +
			"        }\n" +
			"    }\n\n" +
			"    fileprivate enum CodingKeys: String, CodingKey {\n" +
			"        case _fariTag = \"tag\"\n" +
			"        case f4k_value = \"value\"\n" +
			"    }\n" +
			"}\n\n")
		qn := e.nsPrefix() + "Verdict"
		fmt.Fprintf(&e.extensions, "extension %s: _FariValidatable {}\n"+
			"extension %s: Sendable where G: Sendable, W: Sendable, E: Sendable {}\n"+
			"extension %s: Equatable where G: Equatable, W: Equatable, E: Equatable {}\n"+
			"extension %s: Hashable where G: Hashable, W: Hashable, E: Hashable {}\n"+
			"extension %s: Codable where G: Codable, W: Codable, E: Codable {\n"+
			"    public init(from decoder: Decoder) throws {\n"+
			"        let container = try decoder.container(keyedBy: CodingKeys.self)\n"+
			"        let tag = try container.decode(String.self, forKey: ._fariTag)\n"+
			"        switch tag {\n"+
			"        case \"Grant\":\n"+
			"            self = .grant(try container.decode(G.self, forKey: .f4k_value))\n"+
			"        case \"Deny\":\n"+
			"            self = .deny\n"+
			"        case \"Defer\":\n"+
			"            self = .`defer`(try container.decode(W.self, forKey: .f4k_value))\n"+
			"        case \"Escalate\":\n"+
			"            self = .escalate(try container.decode(E.self, forKey: .f4k_value))\n"+
			"        default:\n"+
			"            throw DecodingError.dataCorruptedError(forKey: ._fariTag, in: container, debugDescription: \"invalid Verdict tag: \\(tag)\")\n"+
			"        }\n"+
			"        try self.validate()\n"+
			"    }\n\n"+
			"    public func encode(to encoder: Encoder) throws {\n"+
			"        try self.validate()\n"+
			"        var container = encoder.container(keyedBy: CodingKeys.self)\n"+
			"        switch self {\n"+
			"        case .grant(let value):\n"+
			"            try container.encode(\"Grant\", forKey: ._fariTag)\n"+
			"            try container.encode(value, forKey: .f4k_value)\n"+
			"        case .deny:\n"+
			"            try container.encode(\"Deny\", forKey: ._fariTag)\n"+
			"        case .`defer`(let value):\n"+
			"            try container.encode(\"Defer\", forKey: ._fariTag)\n"+
			"            try container.encode(value, forKey: .f4k_value)\n"+
			"        case .escalate(let value):\n"+
			"            try container.encode(\"Escalate\", forKey: ._fariTag)\n"+
			"            try container.encode(value, forKey: .f4k_value)\n"+
			"        }\n"+
			"    }\n"+
			"}\n\n", qn, qn, qn, qn, qn)
	}

	if e.needRuling {
		e.needValidateAny = true
		e.body.WriteString(`public struct Ruling<G, W, E, Next> {
    public let verdict: Verdict<G, W, E>
    public let reason: Line
    public let recourse: [Next]

    public init(verdict: Verdict<G, W, E>, reason: Line, recourse: [Next]) throws {
        self.verdict = verdict
        self.reason = reason
        self.recourse = recourse
        try self.validate()
    }

    public func validate() throws {
        try self.verdict.validate()
        try self.reason.validate()
        for el in self.recourse {
            try _fariValidateAny(el)
        }
    }

    fileprivate enum CodingKeys: String, CodingKey {
        case verdict = "verdict"
        case reason = "reason"
        case recourse = "recourse"
    }
}

`)
		qn := e.nsPrefix() + "Ruling"
		fmt.Fprintf(&e.extensions, `extension %s: _FariValidatable {}
extension %s: Sendable where G: Sendable, W: Sendable, E: Sendable, Next: Sendable {}
extension %s: Equatable where G: Equatable, W: Equatable, E: Equatable, Next: Equatable {}
extension %s: Hashable where G: Hashable, W: Hashable, E: Hashable, Next: Hashable {}
extension %s: Codable where G: Codable, W: Codable, E: Codable, Next: Codable {
    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.verdict = try container.decode(%sVerdict<G, W, E>.self, forKey: .verdict)
        self.reason = try container.decode(%sLine.self, forKey: .reason)
        self.recourse = try container.decode([Next].self, forKey: .recourse)
        try self.validate()
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(self.verdict, forKey: .verdict)
        try container.encode(self.reason, forKey: .reason)
        try container.encode(self.recourse, forKey: .recourse)
    }
}

`, qn, qn, qn, qn, qn, e.nsPrefix(), e.nsPrefix())
	}
}

func (e *swiftLibEmitter) emitBuiltinErrorEnum(name string) {
	fmt.Fprintf(&e.body, `public enum %s: String, Sendable, Equatable, Hashable, Codable, CaseIterable {
    case overflow = "Overflow"
    case underflow = "Underflow"
    case divideByZero = "DivideByZero"
    case outOfRange = "OutOfRange"

    public func validate() throws {}
}

`, name)
	e.registerValidatable(name)
}

func (e *swiftLibEmitter) emitTupleStruct(arity int) {
	e.needValidateAny = true
	name := swiftLibTupleTypeName(arity)
	tparams := make([]string, arity)
	for i := 0; i < arity; i++ {
		tparams[i] = fmt.Sprintf("F%d", i)
	}
	fmt.Fprintf(&e.body, "public struct %s<%s> {\n", name, strings.Join(tparams, ", "))
	for i := 0; i < arity; i++ {
		fmt.Fprintf(&e.body, "    public let f%d: F%d\n", i, i)
	}
	initParams := make([]string, arity)
	for i := 0; i < arity; i++ {
		initParams[i] = fmt.Sprintf("f%d: F%d", i, i)
	}
	fmt.Fprintf(&e.body, "\n    public init(%s) {\n", strings.Join(initParams, ", "))
	for i := 0; i < arity; i++ {
		fmt.Fprintf(&e.body, "        self.f%d = f%d\n", i, i)
	}
	fmt.Fprintf(&e.body, "    }\n\n    public func validate() throws {\n")
	for i := 0; i < arity; i++ {
		fmt.Fprintf(&e.body, "        try _fariValidateAny(self.f%d)\n", i)
	}
	fmt.Fprintf(&e.body, "    }\n}\n\n")

	qn := e.nsPrefix() + name
	fmt.Fprintf(&e.extensions, "extension %s: _FariValidatable {}\n", qn)
	for _, proto := range []string{"Sendable", "Equatable", "Hashable", "Codable"} {
		fmt.Fprintf(&e.extensions, "extension %s: %s %s {}\n", qn, proto, swiftLibTypeParamWhere(tparams, proto))
	}
	e.extensions.WriteByte('\n')
}

func (e *swiftLibEmitter) emitLineType(name string, lo, hi uint64) {
	fmt.Fprintf(&e.body, `// %s is an opaque validated UTF-8 single-line string (%d..%d bytes, no NUL/CR/LF).
public struct %s: Sendable, Equatable, Hashable, Codable, CustomStringConvertible {
    public let rawValue: String

    public init(_ rawValue: String) throws {
        self.rawValue = rawValue
        try self.validate()
    }

    public static func parse(_ rawValue: String) throws -> %s {
        try %s(rawValue)
    }

    public var description: String {
        self.rawValue
    }

    public func validate() throws {
        let count = UInt64(self.rawValue.utf8.count)
        if count < %d || count > %d {
            throw %s.validation("invalid %s: byte length \(count) outside [%d,%d]")
        }
        if self.rawValue.utf8.contains(where: { $0 == 0x00 || $0 == 0x0D || $0 == 0x0A }) {
            throw %s.validation("invalid %s: contains forbidden NUL, CR, or LF")
        }
    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(String.self)
        try self.init(raw)
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.singleValueContainer()
        try container.encode(self.rawValue)
    }
}

`, name, lo, hi, name, name, name, lo, hi, e.errorTypeRef(), name, lo, hi, e.errorTypeRef(), name)
	e.registerValidatable(name)
}

func (e *swiftLibEmitter) emitTypeDef(td spec.TypeDefIR) {
	defer e.pushTypeParams(td.Params)()
	swiftName := swiftLibTypeIdent(td.ID.Name)
	body := spec.Deref(td.Body)
	body, _ = spec.UnwrapLabel(body)

	if td.Opaque && td.ID.Name == "Line" {
		lo, hi := uint64(1), uint64(1024)
		if tb, ok := body.(*spec.TBytes); ok {
			if c, ok := tb.Low.IsConst(); ok && c.IsUint64() {
				lo = c.Uint64()
			}
			if c, ok := tb.High.IsConst(); ok && c.IsUint64() {
				hi = c.Uint64()
			}
		}
		e.emitLineType(swiftName, lo, hi)
		return
	}

	if td.Opaque {
		e.emitOpaqueType(swiftName, td, body)
		return
	}

	if q, ok := body.(*spec.TQuantity); ok {
		e.emitBoundedQuantityType(swiftName, q)
		return
	}

	tpDecl := swiftLibTypeParamDecl(td.Params)
	fmt.Fprintf(&e.body, "// %s is a type alias for %s.\npublic typealias %s%s = %s\n\n",
		swiftName, body.String(), swiftName, tpDecl, e.swiftType(body))
}

func (e *swiftLibEmitter) emitBoundedQuantityType(swiftName string, q *spec.TQuantity) {
	lo, hi, hasBounds := swiftLibConstUint64Bounds(q.Low, q.High)
	cond := ""
	if hasBounds {
		cond = swiftLibUint64RangeCond("self.rawValue", lo, hi)
	}
	fmt.Fprintf(&e.body, `// %s is a bounded integer type (%s).
public struct %s: Sendable, Equatable, Hashable, Codable, Comparable {
    public let rawValue: UInt64

    public init(_ rawValue: UInt64) throws {
        self.rawValue = rawValue
        try self.validate()
    }

    public static func < (lhs: %s, rhs: %s) -> Bool {
        lhs.rawValue < rhs.rawValue
    }

    public func validate() throws {
`, swiftName, q.String(), swiftName, swiftName, swiftName)
	if cond != "" {
		fmt.Fprintf(&e.body, "        if %s {\n            throw %s.validation(\"invalid %s: \\(self.rawValue) outside [%d,%d]\")\n        }\n",
			cond, e.errorTypeRef(), swiftName, lo, hi)
	}
	fmt.Fprintf(&e.body, `    }

    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(UInt64.self)
        try self.init(raw)
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.singleValueContainer()
        try container.encode(self.rawValue)
    }
}

`)
	e.registerValidatable(swiftName)
}

func (e *swiftLibEmitter) emitOpaqueType(swiftName string, td spec.TypeDefIR, body spec.Type) {
	tparams := swiftLibTypeParamBinders(td.Params)
	tpDecl := swiftLibTypeParamDecl(td.Params)
	body = e.unwrapAlias(body)

	switch b := body.(type) {
	case *spec.TBytes:
		lo, hi := uint64(0), uint64(math.MaxUint64)
		if c, ok := b.Low.IsConst(); ok && c.IsUint64() {
			lo = c.Uint64()
		}
		if c, ok := b.High.IsConst(); ok && c.IsUint64() {
			hi = c.Uint64()
		}
		if b.Kind == spec.BytesRaw {
			cond := swiftLibUint64RangeCond("UInt64(self.rawValue.count)", lo, hi)
			conform := ""
			if len(tparams) == 0 {
				conform = ": Sendable, Equatable, Hashable, Codable"
			}
			fmt.Fprintf(&e.body, "// %s is an opaque bounded byte value (%d..%d bytes).\npublic struct %s%s%s {\n",
				swiftName, lo, hi, swiftName, tpDecl, conform)
			fmt.Fprintf(&e.body, `    public let rawValue: Data

    public init(_ rawValue: Data) throws {
        self.rawValue = rawValue
        try self.validate()
    }

    public func validate() throws {
`)
			if cond != "" {
				fmt.Fprintf(&e.body, "        if %s {\n            throw %s.validation(\"invalid %s: length \\(self.rawValue.count) outside [%d,%d]\")\n        }\n",
					cond, e.errorTypeRef(), swiftName, lo, hi)
			}
			fmt.Fprintf(&e.body, "    }\n")
			if len(tparams) == 0 {
				fmt.Fprintf(&e.body, `
    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(Data.self)
        try self.init(raw)
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.singleValueContainer()
        try container.encode(self.rawValue)
    }
`)
			}
			fmt.Fprintf(&e.body, "}\n\n")
			e.registerValidatable(swiftName)
			if len(tparams) > 0 {
				e.emitGenericWrapperExtensions(swiftName, tparams, "Data", "rawValue")
			}
			return
		}

		cond := swiftLibUint64RangeCond("UInt64(self.rawValue.utf8.count)", lo, hi)
		conform := ": CustomStringConvertible"
		if len(tparams) == 0 {
			conform = ": Sendable, Equatable, Hashable, Codable, CustomStringConvertible"
		}
		fmt.Fprintf(&e.body, "// %s is an opaque validated string (%d..%d bytes).\npublic struct %s%s%s {\n",
			swiftName, lo, hi, swiftName, tpDecl, conform)
		fmt.Fprintf(&e.body, `    public let rawValue: String

    public init(_ rawValue: String) throws {
        self.rawValue = rawValue
        try self.validate()
    }

    public var description: String {
        self.rawValue
    }

    public func validate() throws {
`)
		if cond != "" {
			fmt.Fprintf(&e.body, "        if %s {\n            throw %s.validation(\"invalid %s: length \\(self.rawValue.utf8.count) outside [%d,%d]\")\n        }\n",
				cond, e.errorTypeRef(), swiftName, lo, hi)
		}
		if b.Kind == spec.BytesAscii {
			fmt.Fprintf(&e.body, "        if !self.rawValue.utf8.allSatisfy({ $0 <= 0x7F }) {\n            throw %s.validation(\"invalid %s: non-ASCII byte\")\n        }\n",
				e.errorTypeRef(), swiftName)
		}
		fmt.Fprintf(&e.body, "    }\n")
		if len(tparams) == 0 {
			fmt.Fprintf(&e.body, `
    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(String.self)
        try self.init(raw)
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.singleValueContainer()
        try container.encode(self.rawValue)
    }
`)
		}
		fmt.Fprintf(&e.body, "}\n\n")
		e.registerValidatable(swiftName)
		if len(tparams) > 0 {
			e.emitGenericWrapperExtensions(swiftName, tparams, "String", "rawValue")
		}
	default:
		innerTy := e.swiftType(body)
		canHashCode := !e.containsOpenRow(body, 0)
		conform := ""
		if len(tparams) == 0 {
			if canHashCode {
				conform = ": Sendable, Equatable, Hashable, Codable"
			} else {
				conform = ": Sendable"
			}
		}
		fmt.Fprintf(&e.body, "// %s is an opaque nominal type.\npublic struct %s%s%s {\n",
			swiftName, swiftName, tpDecl, conform)
		fmt.Fprintf(&e.body, "    public let value: %s\n\n    public init(_ value: %s) throws {\n        self.value = value\n        try self.validate()\n    }\n\n    public func validate() throws {\n",
			innerTy, innerTy)
		e.emitValidationStmt("self.value", body, "        ")
		fmt.Fprintf(&e.body, "    }\n")
		if len(tparams) == 0 && canHashCode {
			fmt.Fprintf(&e.body, `
    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(%s.self)
        try self.init(raw)
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.singleValueContainer()
        try container.encode(self.value)
    }
`, innerTy)
		}
		fmt.Fprintf(&e.body, "}\n\n")
		e.registerValidatable(swiftName)
		if len(tparams) > 0 {
			e.emitGenericWrapperExtensions(swiftName, tparams, e.swiftTypeQualified(body, true), "value")
		}
	}
}

func (e *swiftLibEmitter) emitGenericWrapperExtensions(swiftName string, tparams []string, innerTy, prop string) {
	qn := e.nsPrefix() + swiftName
	fmt.Fprintf(&e.extensions, "extension %s: Sendable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Sendable"))
	fmt.Fprintf(&e.extensions, "extension %s: Equatable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Equatable"))
	fmt.Fprintf(&e.extensions, "extension %s: Hashable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Hashable"))
	fmt.Fprintf(&e.extensions, `extension %s: Codable %s {
    public init(from decoder: Decoder) throws {
        let container = try decoder.singleValueContainer()
        let raw = try container.decode(%s.self)
        try self.init(raw)
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.singleValueContainer()
        try container.encode(self.%s)
    }
}

`, qn, swiftLibTypeParamWhere(tparams, "Codable"), innerTy, prop)
}

func (e *swiftLibEmitter) choiceFieldJSONKey(f spec.FieldIR, idx int) string {
	key := swiftLibVariantFieldName(f, idx)
	if key == "tag" {
		return "_field_tag"
	}
	return key
}

func (e *swiftLibEmitter) emitChoiceDef(cd spec.ChoiceDefIR) {
	defer e.pushTypeParams(cd.Params)()
	swiftName := swiftLibTypeIdent(cd.ID.Name)
	tparams := swiftLibTypeParamBinders(cd.Params)
	tpDecl := swiftLibTypeParamDecl(cd.Params)

	if swiftLibIsNullaryChoice(cd) {
		fmt.Fprintf(&e.body, "// %s is a closed Fari 4 choice.\npublic enum %s: String, Sendable, Equatable, Hashable, Codable, CaseIterable {\n",
			swiftName, swiftName)
		for _, v := range cd.Variants {
			fmt.Fprintf(&e.body, "    case %s = %s\n", swiftLibLowerIdent(v.Name), swiftLibQuoteString(v.Name))
		}
		fmt.Fprintf(&e.body, "\n    public func validate() throws {}\n}\n\n")
		e.registerValidatable(swiftName)
		return
	}

	canHashCode := true
	for _, v := range cd.Variants {
		for _, f := range v.Fields {
			if e.containsOpenRow(f.Type, 0) {
				canHashCode = false
			}
		}
	}

	indirectKw := ""
	if e.isRecursiveChoice(cd) {
		indirectKw = "indirect "
	}
	conform := ""
	if len(tparams) == 0 {
		if canHashCode {
			conform = ": Sendable, Equatable, Hashable, Codable"
		} else {
			conform = ": Sendable"
		}
	}

	fmt.Fprintf(&e.body, "// %s is a closed Fari 4 tagged choice.\npublic %senum %s%s%s {\n",
		swiftName, indirectKw, swiftName, tpDecl, conform)
	for _, v := range cd.Variants {
		caseName := swiftLibLowerIdent(v.Name)
		if len(v.Fields) == 0 {
			fmt.Fprintf(&e.body, "    case %s\n", caseName)
			continue
		}
		parts := make([]string, len(v.Fields))
		for fi, f := range v.Fields {
			ty := e.swiftType(f.Type)
			if swiftLibVariantFieldIsPositional(f) {
				parts[fi] = ty
			} else {
				parts[fi] = fmt.Sprintf("%s: %s", swiftLibLowerIdent(f.Name), ty)
			}
		}
		fmt.Fprintf(&e.body, "    case %s(%s)\n", caseName, strings.Join(parts, ", "))
	}

	// validate() throws
	fmt.Fprintf(&e.body, "\n    public func validate() throws {\n")
	if len(cd.Variants) == 0 {
		fmt.Fprintf(&e.body, "    }\n")
	} else {
		fmt.Fprintf(&e.body, "        switch self {\n")
		for _, v := range cd.Variants {
			caseName := swiftLibLowerIdent(v.Name)
			anyNeedVal := false
			for _, f := range v.Fields {
				if e.needsValidation(f.Type) {
					anyNeedVal = true
					break
				}
			}
			if !anyNeedVal {
				fmt.Fprintf(&e.body, "        case .%s:\n            break\n", caseName)
				continue
			}
			patParts := make([]string, len(v.Fields))
			bindNames := make([]string, len(v.Fields))
			for fi, f := range v.Fields {
				if e.needsValidation(f.Type) {
					bn := fmt.Sprintf("_f%d", fi)
					bindNames[fi] = bn
					if swiftLibVariantFieldIsPositional(f) {
						patParts[fi] = "let " + bn
					} else {
						patParts[fi] = fmt.Sprintf("%s: let %s", swiftLibLowerIdent(f.Name), bn)
					}
				} else {
					if swiftLibVariantFieldIsPositional(f) {
						patParts[fi] = "_"
					} else {
						patParts[fi] = fmt.Sprintf("%s: _", swiftLibLowerIdent(f.Name))
					}
				}
			}
			fmt.Fprintf(&e.body, "        case .%s(%s):\n", caseName, strings.Join(patParts, ", "))
			for fi, f := range v.Fields {
				if bindNames[fi] != "" {
					e.emitValidationStmt(bindNames[fi], f.Type, "            ")
				}
			}
		}
		fmt.Fprintf(&e.body, "        }\n    }\n")
	}

	if canHashCode {
		// Emit fileprivate CodingKeys inside the enum so both inline and extension Codable can use it.
		var uniqueKeys []string
		seenKeys := map[string]bool{"tag": true}
		for _, v := range cd.Variants {
			for fi, f := range v.Fields {
				jk := e.choiceFieldJSONKey(f, fi)
				if !seenKeys[jk] {
					seenKeys[jk] = true
					uniqueKeys = append(uniqueKeys, jk)
				}
			}
		}
		fmt.Fprintf(&e.body, "\n    fileprivate enum CodingKeys: String, CodingKey {\n")
		fmt.Fprintf(&e.body, "        case _fariTag = \"tag\"\n")
		for _, jk := range uniqueKeys {
			fmt.Fprintf(&e.body, "        case %s = %s\n", swiftLibCodingKeyIdent(jk), swiftLibQuoteString(jk))
		}
		fmt.Fprintf(&e.body, "    }\n")

		if len(tparams) == 0 {
			e.emitChoiceCodableMethods(&e.body, cd, swiftName, false)
		}
	}

	fmt.Fprintf(&e.body, "}\n\n")
	e.registerValidatable(swiftName)

	if len(tparams) > 0 {
		qn := e.nsPrefix() + swiftName
		fmt.Fprintf(&e.extensions, "extension %s: Sendable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Sendable"))
		if canHashCode {
			fmt.Fprintf(&e.extensions, "extension %s: Equatable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Equatable"))
			fmt.Fprintf(&e.extensions, "extension %s: Hashable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Hashable"))
			fmt.Fprintf(&e.extensions, "extension %s: Codable %s {\n", qn, swiftLibTypeParamWhere(tparams, "Codable"))
			e.emitChoiceCodableMethods(&e.extensions, cd, swiftName, true)
			fmt.Fprintf(&e.extensions, "}\n\n")
		} else {
			e.extensions.WriteByte('\n')
		}
	}
}

func (e *swiftLibEmitter) emitChoiceCodableMethods(out *bytes.Buffer, cd spec.ChoiceDefIR, swiftName string, inExtension bool) {
	fmt.Fprintf(out, `
    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        let tag = try container.decode(String.self, forKey: ._fariTag)
        switch tag {
`)
	for _, v := range cd.Variants {
		caseName := swiftLibLowerIdent(v.Name)
		fmt.Fprintf(out, "        case %s:\n", swiftLibQuoteString(v.Name))
		if len(v.Fields) == 0 {
			fmt.Fprintf(out, "            self = .%s\n", caseName)
			continue
		}
		args := make([]string, len(v.Fields))
		for fi, f := range v.Fields {
			jk := e.choiceFieldJSONKey(f, fi)
			ck := swiftLibCodingKeyIdent(jk)
			vn := fmt.Sprintf("_f%d", fi)
			ty := e.swiftTypeForDecode(f.Type, inExtension)
			fmt.Fprintf(out, "            let %s = try container.decode(%s.self, forKey: .%s)\n", vn, ty, ck)
			if swiftLibVariantFieldIsPositional(f) {
				args[fi] = vn
			} else {
				args[fi] = fmt.Sprintf("%s: %s", swiftLibLowerIdent(f.Name), vn)
			}
		}
		fmt.Fprintf(out, "            self = .%s(%s)\n", caseName, strings.Join(args, ", "))
	}
	fmt.Fprintf(out, `        default:
            throw DecodingError.dataCorruptedError(forKey: ._fariTag, in: container, debugDescription: "invalid %s tag: \(tag)")
        }
        try self.validate()
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.container(keyedBy: CodingKeys.self)
`, swiftName)
	if len(cd.Variants) > 0 {
		fmt.Fprintf(out, "        switch self {\n")
		for _, v := range cd.Variants {
			caseName := swiftLibLowerIdent(v.Name)
			if len(v.Fields) == 0 {
				fmt.Fprintf(out, "        case .%s:\n            try container.encode(%s, forKey: ._fariTag)\n",
					caseName, swiftLibQuoteString(v.Name))
				continue
			}
			patParts := make([]string, len(v.Fields))
			for fi, f := range v.Fields {
				vn := fmt.Sprintf("_f%d", fi)
				if swiftLibVariantFieldIsPositional(f) {
					patParts[fi] = "let " + vn
				} else {
					patParts[fi] = fmt.Sprintf("%s: let %s", swiftLibLowerIdent(f.Name), vn)
				}
			}
			fmt.Fprintf(out, "        case .%s(%s):\n", caseName, strings.Join(patParts, ", "))
			fmt.Fprintf(out, "            try container.encode(%s, forKey: ._fariTag)\n", swiftLibQuoteString(v.Name))
			for fi, f := range v.Fields {
				jk := e.choiceFieldJSONKey(f, fi)
				ck := swiftLibCodingKeyIdent(jk)
				fmt.Fprintf(out, "            try container.encode(_f%d, forKey: .%s)\n", fi, ck)
			}
		}
		fmt.Fprintf(out, "        }\n")
	}
	fmt.Fprintf(out, "    }\n")
}

func (e *swiftLibEmitter) swiftTypeForDecode(t spec.Type, inExtension bool) string {
	return e.swiftTypeQualified(t, inExtension)
}

func (e *swiftLibEmitter) emitRecordDef(rd spec.RecordDefIR) {
	defer e.pushTypeParams(rd.Params)()
	swiftName := swiftLibTypeIdent(rd.ID.Name)
	tparams := swiftLibTypeParamBinders(rd.Params)
	tpDecl := swiftLibTypeParamDecl(rd.Params)

	canHashCode := true
	for _, f := range rd.Fields {
		if e.containsOpenRow(f.Type, 0) {
			canHashCode = false
		}
	}
	conform := ""
	if len(tparams) == 0 {
		if canHashCode {
			conform = ": Sendable, Equatable, Hashable, Codable"
		} else {
			conform = ": Sendable"
		}
	}

	fmt.Fprintf(&e.body, "// %s is an immutable Fari 4 record.\npublic struct %s%s%s {\n",
		swiftName, swiftName, tpDecl, conform)
	for _, f := range rd.Fields {
		fmt.Fprintf(&e.body, "    public let %s: %s\n", swiftLibLowerIdent(f.Name), e.swiftType(f.Type))
	}

	initParams := make([]string, len(rd.Fields))
	for i, f := range rd.Fields {
		fn := swiftLibLowerIdent(f.Name)
		initParams[i] = fmt.Sprintf("%s: %s", fn, e.swiftType(f.Type))
	}
	fmt.Fprintf(&e.body, "\n    public init(%s) throws {\n", strings.Join(initParams, ", "))
	for _, f := range rd.Fields {
		fn := swiftLibLowerIdent(f.Name)
		fmt.Fprintf(&e.body, "        self.%s = %s\n", fn, fn)
	}
	fmt.Fprintf(&e.body, "        try self.validate()\n    }\n\n")

	fmt.Fprintf(&e.body, "    public func validate() throws {\n")
	for _, f := range rd.Fields {
		e.emitValidationStmt("self."+swiftLibLowerIdent(f.Name), f.Type, "        ")
	}
	fmt.Fprintf(&e.body, "    }\n")

	if canHashCode {
		if len(rd.Fields) > 0 {
			fmt.Fprintf(&e.body, "\n    fileprivate enum CodingKeys: String, CodingKey {\n")
			for _, f := range rd.Fields {
				fmt.Fprintf(&e.body, "        case %s = %s\n", swiftLibCodingKeyIdent(f.Name), swiftLibQuoteString(f.Name))
			}
			fmt.Fprintf(&e.body, "    }\n")
		}
		if len(tparams) == 0 {
			e.emitRecordCodableMethods(&e.body, rd, false)
		}
	}

	fmt.Fprintf(&e.body, "}\n\n")
	e.registerValidatable(swiftName)

	if len(tparams) > 0 {
		qn := e.nsPrefix() + swiftName
		fmt.Fprintf(&e.extensions, "extension %s: Sendable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Sendable"))
		if canHashCode {
			fmt.Fprintf(&e.extensions, "extension %s: Equatable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Equatable"))
			fmt.Fprintf(&e.extensions, "extension %s: Hashable %s {}\n", qn, swiftLibTypeParamWhere(tparams, "Hashable"))
			fmt.Fprintf(&e.extensions, "extension %s: Codable %s {\n", qn, swiftLibTypeParamWhere(tparams, "Codable"))
			e.emitRecordCodableMethods(&e.extensions, rd, true)
			fmt.Fprintf(&e.extensions, "}\n\n")
		} else {
			e.extensions.WriteByte('\n')
		}
	}
}

func (e *swiftLibEmitter) emitRecordCodableMethods(out *bytes.Buffer, rd spec.RecordDefIR, inExtension bool) {
	if len(rd.Fields) == 0 {
		fmt.Fprintf(out, `
    public init(from decoder: Decoder) throws {
        _ = try decoder.singleValueContainer()
        try self.validate()
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.singleValueContainer()
        try container.encode([String: String]())
    }
`)
		return
	}
	fmt.Fprintf(out, `
    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
`)
	for _, f := range rd.Fields {
		fn := swiftLibLowerIdent(f.Name)
		ck := swiftLibCodingKeyIdent(f.Name)
		fmt.Fprintf(out, "        self.%s = try container.decode(%s.self, forKey: .%s)\n", fn, e.swiftTypeForDecode(f.Type, inExtension), ck)
	}
	fmt.Fprintf(out, `        try self.validate()
    }

    public func encode(to encoder: Encoder) throws {
        try self.validate()
        var container = encoder.container(keyedBy: CodingKeys.self)
`)
	for _, f := range rd.Fields {
		fn := swiftLibLowerIdent(f.Name)
		ck := swiftLibCodingKeyIdent(f.Name)
		fmt.Fprintf(out, "        try container.encode(self.%s, forKey: .%s)\n", fn, ck)
	}
	fmt.Fprintf(out, "    }\n")
}

func (e *swiftLibEmitter) assemble() []byte {
	var out bytes.Buffer
	out.WriteString("// Code generated by faric from Fari source 4. DO NOT EDIT.\n")
	if e.sourceDigest != "" {
		fmt.Fprintf(&out, "// Source SHA256: %s\n", e.sourceDigest)
	}
	out.WriteString("\nimport Foundation\n\n")

	if e.needValidateAny {
		out.WriteString(`fileprivate protocol _FariValidatable {
    func validate() throws
}

fileprivate func _fariValidateAny(_ value: Any) throws {
    if let v = value as? any _FariValidatable {
        try v.validate()
    } else if let arr = value as? [Any] {
        for el in arr {
            try _fariValidateAny(el)
        }
    }
}

`)
	}

	bodyStr := strings.TrimRight(e.body.String(), "\n")
	if e.opt.Namespace != "" {
		fmt.Fprintf(&out, "public enum %s: Sendable {\n", e.opt.Namespace)
		if bodyStr != "" {
			for _, line := range strings.Split(bodyStr, "\n") {
				if line == "" {
					out.WriteByte('\n')
				} else {
					out.WriteString("    ")
					out.WriteString(line)
					out.WriteByte('\n')
				}
			}
		}
		out.WriteString("}\n")
	} else if bodyStr != "" {
		out.WriteString(bodyStr)
		out.WriteByte('\n')
	}

	extStr := strings.TrimSpace(e.extensions.String())
	if extStr != "" {
		out.WriteByte('\n')
		out.WriteString(extStr)
		out.WriteByte('\n')
	}
	return out.Bytes()
}
