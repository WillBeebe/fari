package ir

import (
	"fmt"
	"strings"
)

// UseDiscipline specifies resource/value ownership constraints.
type UseDiscipline string

const (
	UseReusable UseDiscipline = "reusable"
	UseAffine   UseDiscipline = "affine"
	UseLinear   UseDiscipline = "linear"
)

const maxTypeDepth = 512

// TimeUnit specifies explicit units for Timestamp and Duration values.
type TimeUnit string

const (
	TimeNS TimeUnit = "ns"
	TimeUS TimeUnit = "us"
	TimeMS TimeUnit = "ms"
	TimeS  TimeUnit = "s"
)

// Valid reports whether u is a supported time unit.
func (u TimeUnit) Valid() bool {
	return w5ValidBounded16(string(u), irw5IsValidTimeUnit)
}

// RoundingMode specifies deterministic rounding behavior for Fixed and Float64.
type RoundingMode string

const (
	RoundHalfEven RoundingMode = "half_even"
	RoundHalfUp   RoundingMode = "half_up"
	RoundTrunc    RoundingMode = "trunc"
	RoundFloor    RoundingMode = "floor"
	RoundCeil     RoundingMode = "ceil"
)

// Valid reports whether r is a supported rounding mode.
func (r RoundingMode) Valid() bool {
	return w5ValidBounded16(string(r), irw5IsValidRoundingMode)
}

// CastRounding is the rounding that the types of a numeric cast name: a Fixed
// target's own, otherwise that of the type being cast. Both types are resolved,
// and float is the policy in force for src.
func CastRounding(src, dst *Type, float Float64Policy) RoundingMode {
	switch {
	case dst != nil && dst.Kind == TypeFixed:
		return dst.Rounding
	case src != nil && src.Kind == TypeFixed:
		return src.Rounding
	case src != nil && src.Kind == TypeFloat64:
		return float.Rounding
	}
	return ""
}

// NaNPolicy defines handling of IEEE-754 NaN values under the opt-in Float64 profile.
type NaNPolicy string

const (
	NaNReject    NaNPolicy = "reject"
	NaNCanonical NaNPolicy = "canonical"
	NaNAllow     NaNPolicy = "allow"
)

// InfPolicy defines handling of IEEE-754 Inf values under the opt-in Float64 profile.
type InfPolicy string

const (
	InfReject InfPolicy = "reject"
	InfAllow  InfPolicy = "allow"
)

// Float64Policy explicitly governs exceptional values and rounding for opt-in Float64.
type Float64Policy struct {
	NaN      NaNPolicy    `json:"nan"`
	Inf      InfPolicy    `json:"inf"`
	Rounding RoundingMode `json:"rounding"`
}

// DefaultFloat64Policy returns the conservative deterministic Float64 policy.
func DefaultFloat64Policy() Float64Policy {
	return Float64Policy{
		NaN:      NaNReject,
		Inf:      InfReject,
		Rounding: RoundHalfEven,
	}
}

// SortOrder specifies ascending or descending order for Sort and PQueue.
type SortOrder string

const (
	OrderAsc  SortOrder = "asc"
	OrderDesc SortOrder = "desc"
)

// TypeKind enumerates every type constructor in the Fari 5 Application Profile.
type TypeKind string

const (
	TypeUnit         TypeKind = "Unit"
	TypeNever        TypeKind = "Never"
	TypeBool         TypeKind = "Bool"
	TypeInt8         TypeKind = "Int8"
	TypeInt16        TypeKind = "Int16"
	TypeInt32        TypeKind = "Int32"
	TypeInt64        TypeKind = "Int64"
	TypeUInt8        TypeKind = "UInt8"
	TypeUInt16       TypeKind = "UInt16"
	TypeUInt32       TypeKind = "UInt32"
	TypeUInt64       TypeKind = "UInt64"
	TypeFixed        TypeKind = "Fixed"
	TypeFloat64      TypeKind = "Float64"
	TypeTimestamp    TypeKind = "Timestamp"
	TypeDuration     TypeKind = "Duration"
	TypeUtf8         TypeKind = "Utf8"
	TypeBytes        TypeKind = "Bytes"
	TypeSeq          TypeKind = "Seq"
	TypeMap          TypeKind = "Map"
	TypeSet          TypeKind = "Set"
	TypeQueue        TypeKind = "Queue"
	TypePQueue       TypeKind = "PQueue"
	TypeTuple        TypeKind = "Tuple"
	TypeRecord       TypeKind = "Record"
	TypeChoice       TypeKind = "Choice"
	TypeArena        TypeKind = "Arena"
	TypeRef          TypeKind = "Ref"
	TypeOption       TypeKind = "Option"
	TypeResult       TypeKind = "Result"
	TypeClosure      TypeKind = "Closure"
	TypeJsonValue    TypeKind = "JsonValue"
	TypeJsonPresence TypeKind = "JsonPresence"
	TypeNamed        TypeKind = "Named"
	TypeVar          TypeKind = "Var"
	TypeTicket       TypeKind = "Ticket"
	TypeActorRef     TypeKind = "ActorRef"
	TypeContinuation TypeKind = "Continuation"
	TypeChannel      TypeKind = "Channel"
	TypeHostHandle   TypeKind = "HostHandle"
	TypeMillionID    TypeKind = "MillionID"
	TypeMillion8     TypeKind = "Million8"
	TypeBandBin      TypeKind = "BandBin"
	TypeLevelCode    TypeKind = "LevelCode"
)

// FieldDecl declares one named field in a Record, Choice variant, or Closure env.
type FieldDecl struct {
	Name          string `json:"name"`
	Type          *Type  `json:"type"`
	JsonName      string `json:"json_name,omitempty"`
	OmitIfMissing bool   `json:"omit_if_missing,omitempty"`
	Span          Span   `json:"span,omitempty"`
}

// VariantDecl declares one constructor of a closed Choice (ADT).
type VariantDecl struct {
	Name   string      `json:"name"`
	Tag    uint32      `json:"tag"` // 1-based canonical tag; 0 is reserved invalid
	Fields []FieldDecl `json:"fields,omitempty"`
	Span   Span        `json:"span,omitempty"`
}

// ClosureVariant describes one defunctionalized closure specialization tag and its immutable captures.
type ClosureVariant struct {
	Tag         string      `json:"tag"`
	EnvFields   []FieldDecl `json:"env_fields,omitempty"`
	MaxEnvBytes uint64      `json:"max_env_bytes,omitempty"`
	Span        Span        `json:"span,omitempty"`
}

// Type represents a statically bounded, normalized Fari 5 application type.
type Type struct {
	Kind TypeKind `json:"kind"`

	Name      string `json:"name,omitempty"`
	NominalID string `json:"nominal_id,omitempty"`

	// Bounds for Utf8, Bytes, Seq, Map, Set, Queue, PQueue, Arena, Channel, JsonValue.
	Min      uint64 `json:"min,omitempty"`
	Max      uint64 `json:"max,omitempty"`
	MaxDepth uint64 `json:"max_depth,omitempty"`

	// Fixed-point parameters.
	Scale     uint8        `json:"scale,omitempty"`
	Precision uint8        `json:"precision,omitempty"`
	Rounding  RoundingMode `json:"rounding,omitempty"`

	// Opt-in Float64 policy.
	Float *Float64Policy `json:"float,omitempty"`

	// Time unit for Timestamp / Duration.
	Unit TimeUnit `json:"unit,omitempty"`

	// Composite / generic parameters.
	Key      *Type         `json:"key,omitempty"`
	Elem     *Type         `json:"elem,omitempty"`
	Err      *Type         `json:"err,omitempty"`
	Priority *Type         `json:"priority,omitempty"`
	Order    SortOrder     `json:"order,omitempty"`
	Elems    []*Type       `json:"elems,omitempty"`
	Fields   []FieldDecl   `json:"fields,omitempty"`
	Variants []VariantDecl `json:"variants,omitempty"`
	// JSONString makes a Choice without payloads a JSON string, the variant's name,
	// in place of an object with a "variant" key.
	JSONString bool `json:"json_string,omitempty"`
	// JSONClosed makes json_decode refuse keys that a Record does not declare.
	JSONClosed bool `json:"json_closed,omitempty"`

	// Defunctionalized closure metadata.
	Params          []*Type          `json:"params,omitempty"`
	Return          *Type            `json:"return,omitempty"`
	Effects         EffectRow        `json:"effects,omitempty"`
	ClosureTag      string           `json:"closure_tag,omitempty"`
	ClosureVariants []ClosureVariant `json:"closure_variants,omitempty"`
	MaxEnvBytes     uint64           `json:"max_env_bytes,omitempty"`
	Once            bool             `json:"once,omitempty"`

	// ActorRef / Ticket / Continuation metadata.
	Msg        *Type  `json:"msg,omitempty"`
	Reply      *Type  `json:"reply,omitempty"`
	EffectName string `json:"effect_name,omitempty"`

	// Ownership and type-variable constraints.
	Use       UseDiscipline `json:"use,omitempty"`
	NeedsData bool          `json:"needs_data,omitempty"`
	NeedsEq   bool          `json:"needs_eq,omitempty"`
	NeedsOrd  bool          `json:"needs_ord,omitempty"`

	Span Span `json:"span,omitempty"`
}

// Type constructors.
func TUnit() *Type                   { return &Type{Kind: TypeUnit} }
func TNever() *Type                  { return &Type{Kind: TypeNever} }
func TBool() *Type                   { return &Type{Kind: TypeBool} }
func TInt8() *Type                   { return &Type{Kind: TypeInt8} }
func TInt16() *Type                  { return &Type{Kind: TypeInt16} }
func TInt32() *Type                  { return &Type{Kind: TypeInt32} }
func TInt64() *Type                  { return &Type{Kind: TypeInt64} }
func TUInt8() *Type                  { return &Type{Kind: TypeUInt8} }
func TUInt16() *Type                 { return &Type{Kind: TypeUInt16} }
func TUInt32() *Type                 { return &Type{Kind: TypeUInt32} }
func TUInt64() *Type                 { return &Type{Kind: TypeUInt64} }
func TTimestamp(unit TimeUnit) *Type { return &Type{Kind: TypeTimestamp, Unit: unit} }
func TDuration(unit TimeUnit) *Type  { return &Type{Kind: TypeDuration, Unit: unit} }
func TUtf8(min, max uint64) *Type    { return &Type{Kind: TypeUtf8, Min: min, Max: max} }
func TBytes(min, max uint64) *Type   { return &Type{Kind: TypeBytes, Min: min, Max: max} }
func TSeq(elem *Type, min, max uint64) *Type {
	return &Type{Kind: TypeSeq, Elem: elem, Min: min, Max: max}
}
func TMap(key, elem *Type, max uint64) *Type {
	return &Type{Kind: TypeMap, Key: key, Elem: elem, Max: max}
}
func TSet(elem *Type, max uint64) *Type   { return &Type{Kind: TypeSet, Elem: elem, Max: max} }
func TQueue(elem *Type, max uint64) *Type { return &Type{Kind: TypeQueue, Elem: elem, Max: max} }
func TPQueue(elem, prio *Type, order SortOrder, max uint64) *Type {
	return &Type{Kind: TypePQueue, Elem: elem, Priority: prio, Order: order, Max: max}
}
func TTuple(elems ...*Type) *Type { return &Type{Kind: TypeTuple, Elems: elems} }
func TRecord(name string, fields ...FieldDecl) *Type {
	return &Type{Kind: TypeRecord, Name: name, Fields: fields}
}
func TChoice(name string, variants ...VariantDecl) *Type {
	return &Type{Kind: TypeChoice, Name: name, Variants: variants}
}
func TArena(name string, elem *Type, max uint64) *Type {
	return &Type{Kind: TypeArena, Name: name, Elem: elem, Max: max}
}
func TRef(arenaName string, elem *Type) *Type {
	return &Type{Kind: TypeRef, Name: arenaName, Elem: elem}
}
func TOption(elem *Type) *Type    { return &Type{Kind: TypeOption, Elem: elem} }
func TResult(ok, err *Type) *Type { return &Type{Kind: TypeResult, Elem: ok, Err: err} }
func TJsonValue(maxDepth, maxNodes uint64) *Type {
	return &Type{Kind: TypeJsonValue, MaxDepth: maxDepth, Max: maxNodes}
}
func TJsonPresence(elem *Type) *Type          { return &Type{Kind: TypeJsonPresence, Elem: elem} }
func TNamed(name string, args ...*Type) *Type { return &Type{Kind: TypeNamed, Name: name, Elems: args} }
func TVar(name string, use UseDiscipline) *Type {
	return &Type{Kind: TypeVar, Name: name, Use: use}
}
func TFixed(scale, precision uint8, rounding RoundingMode) *Type {
	return &Type{Kind: TypeFixed, Scale: scale, Precision: precision, Rounding: rounding}
}
func TFloat64(policy Float64Policy) *Type {
	p := policy
	return &Type{Kind: TypeFloat64, Float: &p}
}
func TClosure(tag string, params []*Type, ret *Type, effects EffectRow, maxEnvBytes uint64, once bool, variants ...ClosureVariant) *Type {
	use := UseReusable
	if once {
		use = UseLinear
	}
	return &Type{
		Kind:            TypeClosure,
		ClosureTag:      tag,
		Params:          params,
		Return:          ret,
		Effects:         effects,
		MaxEnvBytes:     maxEnvBytes,
		Once:            once,
		ClosureVariants: variants,
		Use:             use,
	}
}
func TTicket(effectName string, result *Type) *Type {
	return &Type{Kind: TypeTicket, EffectName: effectName, Elem: result, Use: UseLinear}
}
func TActorRef(name string, msg, reply *Type) *Type {
	return &Type{Kind: TypeActorRef, Name: name, Msg: msg, Reply: reply}
}
func TContinuation(id string, result *Type) *Type {
	return &Type{Kind: TypeContinuation, Name: id, Elem: result}
}
func TChannel(elem *Type, maxQueue uint64) *Type {
	return &Type{Kind: TypeChannel, Elem: elem, Max: maxQueue}
}
func THostHandle(kind string) *Type {
	return &Type{Kind: TypeHostHandle, Name: kind, Use: UseLinear}
}
func TMillionID() *Type { return &Type{Kind: TypeMillionID} }
func TMillion8(schema string) *Type {
	return &Type{Kind: TypeMillion8, Name: schema}
}
func TBandBin() *Type   { return &Type{Kind: TypeBandBin} }
func TLevelCode() *Type { return &Type{Kind: TypeLevelCode} }

// String formats t in canonical human-readable Fari 5 syntax.
func (t *Type) String() string {
	return t.stringVisited(0, nil)
}

func (t *Type) stringVisited(depth int, seen map[*Type]bool) string {
	if t == nil {
		return "<nil>"
	}
	if depth > maxTypeDepth {
		return "<max-depth>"
	}
	if seen != nil && seen[t] {
		return "<cycle>"
	}
	switch t.Kind {
	case TypeUnit, TypeNever, TypeBool, TypeInt8, TypeInt16, TypeInt32, TypeInt64,
		TypeUInt8, TypeUInt16, TypeUInt32, TypeUInt64,
		TypeMillionID, TypeBandBin, TypeLevelCode:
		return string(t.Kind)
	case TypeMillion8:
		return fmt.Sprintf("Million8<%s>", t.Name)
	case TypeFixed:
		if t.Precision > 0 {
			return fmt.Sprintf("Fixed<%d,%d,%s>", t.Scale, t.Precision, t.Rounding)
		}
		return fmt.Sprintf("Fixed<%d>", t.Scale)
	case TypeFloat64:
		if t.Float != nil {
			return fmt.Sprintf("Float64<%s,%s,%s>", t.Float.NaN, t.Float.Inf, t.Float.Rounding)
		}
		return "Float64"
	case TypeTimestamp:
		return fmt.Sprintf("Timestamp<%s>", t.Unit)
	case TypeDuration:
		return fmt.Sprintf("Duration<%s>", t.Unit)
	case TypeUtf8:
		if t.Min > 0 {
			return fmt.Sprintf("Utf8<%d,%d>", t.Min, t.Max)
		}
		return fmt.Sprintf("Utf8<%d>", t.Max)
	case TypeBytes:
		if t.Min > 0 {
			return fmt.Sprintf("Bytes<%d,%d>", t.Min, t.Max)
		}
		return fmt.Sprintf("Bytes<%d>", t.Max)
	case TypeJsonValue:
		return fmt.Sprintf("JsonValue<%d,%d>", t.MaxDepth, t.Max)
	case TypeVar:
		return t.Name
	case TypeHostHandle:
		return fmt.Sprintf("HostHandle<%s>", t.Name)
	case TypeRecord, TypeChoice:
		if t.Name != "" {
			return t.Name
		}
		return string(t.Kind)
	}
	if seen == nil {
		seen = make(map[*Type]bool)
	}
	seen[t] = true
	defer delete(seen, t)
	switch t.Kind {
	case TypeSeq:
		elem := t.Elem.stringVisited(depth+1, seen)
		if t.Min > 0 {
			return fmt.Sprintf("Seq<%s,%d,%d>", elem, t.Min, t.Max)
		}
		return fmt.Sprintf("Seq<%s,%d>", elem, t.Max)
	case TypeMap:
		return fmt.Sprintf("Map<%s,%s,%d>", t.Key.stringVisited(depth+1, seen), t.Elem.stringVisited(depth+1, seen), t.Max)
	case TypeSet:
		return fmt.Sprintf("Set<%s,%d>", t.Elem.stringVisited(depth+1, seen), t.Max)
	case TypeQueue:
		return fmt.Sprintf("Queue<%s,%d>", t.Elem.stringVisited(depth+1, seen), t.Max)
	case TypePQueue:
		return fmt.Sprintf("PQueue<%s,%s,%s,%d>", t.Elem.stringVisited(depth+1, seen), t.Priority.stringVisited(depth+1, seen), t.Order, t.Max)
	case TypeTuple:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = e.stringVisited(depth+1, seen)
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case TypeArena:
		return fmt.Sprintf("Arena<%s,%d>", t.Elem.stringVisited(depth+1, seen), t.Max)
	case TypeRef:
		if t.Name != "" {
			return fmt.Sprintf("Ref<%s>", t.Name)
		}
		return fmt.Sprintf("Ref<%s>", t.Elem.stringVisited(depth+1, seen))
	case TypeOption:
		return fmt.Sprintf("Option<%s>", t.Elem.stringVisited(depth+1, seen))
	case TypeResult:
		return fmt.Sprintf("Result<%s,%s>", t.Elem.stringVisited(depth+1, seen), t.Err.stringVisited(depth+1, seen))
	case TypeClosure:
		params := make([]string, len(t.Params))
		for i, p := range t.Params {
			params[i] = p.stringVisited(depth+1, seen)
		}
		mode := "Fn"
		if t.Once {
			mode = "Once"
		}
		return fmt.Sprintf("%s(%s) -> %s ! %s", mode, strings.Join(params, ", "), t.Return.stringVisited(depth+1, seen), t.Effects.String())
	case TypeJsonPresence:
		return fmt.Sprintf("JsonPresence<%s>", t.Elem.stringVisited(depth+1, seen))
	case TypeNamed:
		if len(t.Elems) == 0 {
			return t.Name
		}
		args := make([]string, len(t.Elems))
		for i, a := range t.Elems {
			args[i] = a.stringVisited(depth+1, seen)
		}
		return fmt.Sprintf("%s<%s>", t.Name, strings.Join(args, ","))
	case TypeTicket:
		return fmt.Sprintf("Ticket<%s,%s>", t.EffectName, t.Elem.stringVisited(depth+1, seen))
	case TypeActorRef:
		return fmt.Sprintf("ActorRef<%s,%s>", t.Msg.stringVisited(depth+1, seen), t.Reply.stringVisited(depth+1, seen))
	case TypeContinuation:
		return fmt.Sprintf("Continuation<%s,%s>", t.Name, t.Elem.stringVisited(depth+1, seen))
	case TypeChannel:
		return fmt.Sprintf("Channel<%s,%d>", t.Elem.stringVisited(depth+1, seen), t.Max)
	default:
		return string(t.Kind)
	}
}

// Discipline returns the effective ownership discipline of t.
func (t *Type) Discipline() UseDiscipline {
	return t.disciplineVisited(0, nil)
}

func (t *Type) disciplineVisited(depth int, seen map[*Type]bool) UseDiscipline {
	if t == nil || depth > maxTypeDepth {
		return UseReusable
	}
	if seen != nil && seen[t] {
		return UseReusable
	}
	if t.Use != "" {
		return t.Use
	}
	switch t.Kind {
	case TypeTicket, TypeHostHandle:
		return UseLinear
	case TypeClosure:
		if t.Once {
			return UseLinear
		}
		return UseReusable
	case TypeTuple, TypeRecord, TypeChoice, TypeOption, TypeResult, TypeSeq, TypeQueue, TypePQueue, TypeSet, TypeArena, TypeJsonPresence, TypeMap:
		if seen == nil {
			seen = make(map[*Type]bool)
		}
		seen[t] = true
		defer delete(seen, t)
	default:
		return UseReusable
	}
	switch t.Kind {
	case TypeTuple:
		res := UseReusable
		for _, e := range t.Elems {
			res = combineUse(res, e.disciplineVisited(depth+1, seen))
		}
		return res
	case TypeRecord:
		res := UseReusable
		for _, f := range t.Fields {
			res = combineUse(res, f.Type.disciplineVisited(depth+1, seen))
		}
		return res
	case TypeChoice:
		res := UseReusable
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				res = combineUse(res, f.Type.disciplineVisited(depth+1, seen))
			}
		}
		return res
	case TypeOption, TypeSeq, TypeQueue, TypePQueue, TypeSet, TypeArena, TypeJsonPresence:
		return t.Elem.disciplineVisited(depth+1, seen)
	case TypeResult:
		return combineUse(t.Elem.disciplineVisited(depth+1, seen), t.Err.disciplineVisited(depth+1, seen))
	case TypeMap:
		return combineUse(t.Key.disciplineVisited(depth+1, seen), t.Elem.disciplineVisited(depth+1, seen))
	default:
		return UseReusable
	}
}

func combineUse(a, b UseDiscipline) UseDiscipline {
	return w5CombineUse(a, b)
}

// EqualType reports structural equality of two normalized types.
func EqualType(a, b *Type) bool {
	return equalTypeVisited(a, b, 0, nil)
}

func equalTypeVisited(a, b *Type, depth int, seen map[[2]*Type]bool) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || a.Kind != b.Kind || depth > maxTypeDepth {
		return false
	}
	switch a.Kind {
	case TypeUnit, TypeNever, TypeBool, TypeInt8, TypeInt16, TypeInt32, TypeInt64,
		TypeUInt8, TypeUInt16, TypeUInt32, TypeUInt64,
		TypeMillionID, TypeBandBin, TypeLevelCode:
		return true
	case TypeMillion8:
		return a.Name == b.Name
	case TypeFixed:
		return a.Scale == b.Scale && a.Precision == b.Precision && a.Rounding == b.Rounding
	case TypeFloat64:
		if a.Float == nil || b.Float == nil {
			return a.Float == nil && b.Float == nil
		}
		return *a.Float == *b.Float
	case TypeTimestamp, TypeDuration:
		return a.Unit == b.Unit
	case TypeUtf8, TypeBytes:
		return a.Min == b.Min && a.Max == b.Max
	case TypeJsonValue:
		return a.MaxDepth == b.MaxDepth && a.Max == b.Max
	case TypeVar:
		return a.Name == b.Name && a.Discipline() == b.Discipline()
	case TypeHostHandle:
		return a.Name == b.Name
	}
	if seen == nil {
		seen = make(map[[2]*Type]bool)
	}
	pair := [2]*Type{a, b}
	if seen[pair] {
		return true
	}
	seen[pair] = true
	defer delete(seen, pair)
	switch a.Kind {
	case TypeSeq:
		return a.Min == b.Min && a.Max == b.Max && equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	case TypeMap:
		return a.Max == b.Max && equalTypeVisited(a.Key, b.Key, depth+1, seen) && equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	case TypeSet, TypeQueue, TypeChannel:
		return a.Max == b.Max && equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	case TypePQueue:
		return a.Max == b.Max && a.Order == b.Order && equalTypeVisited(a.Elem, b.Elem, depth+1, seen) && equalTypeVisited(a.Priority, b.Priority, depth+1, seen)
	case TypeArena:
		return a.Name == b.Name && a.Max == b.Max && equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	case TypeRef:
		return a.Name == b.Name && equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	case TypeOption, TypeJsonPresence:
		return equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	case TypeResult:
		return equalTypeVisited(a.Elem, b.Elem, depth+1, seen) && equalTypeVisited(a.Err, b.Err, depth+1, seen)
	case TypeTuple:
		if len(a.Elems) != len(b.Elems) {
			return false
		}
		for i := range a.Elems {
			if !equalTypeVisited(a.Elems[i], b.Elems[i], depth+1, seen) {
				return false
			}
		}
		return true
	case TypeNamed:
		if a.Name != b.Name || len(a.Elems) != len(b.Elems) {
			return false
		}
		for i := range a.Elems {
			if !equalTypeVisited(a.Elems[i], b.Elems[i], depth+1, seen) {
				return false
			}
		}
		return true
	case TypeRecord:
		if a.Name != b.Name || a.NominalID != b.NominalID || len(a.Fields) != len(b.Fields) {
			return false
		}
		for i := range a.Fields {
			if a.Fields[i].Name != b.Fields[i].Name || !equalTypeVisited(a.Fields[i].Type, b.Fields[i].Type, depth+1, seen) {
				return false
			}
		}
		return true
	case TypeChoice:
		if a.Name != b.Name || a.NominalID != b.NominalID || len(a.Variants) != len(b.Variants) {
			return false
		}
		for i := range a.Variants {
			va, vb := a.Variants[i], b.Variants[i]
			if va.Name != vb.Name || va.Tag != vb.Tag || len(va.Fields) != len(vb.Fields) {
				return false
			}
			for j := range va.Fields {
				if va.Fields[j].Name != vb.Fields[j].Name || !equalTypeVisited(va.Fields[j].Type, vb.Fields[j].Type, depth+1, seen) {
					return false
				}
			}
		}
		return true
	case TypeClosure:
		if a.Once != b.Once || a.ClosureTag != b.ClosureTag || len(a.Params) != len(b.Params) || !equalTypeVisited(a.Return, b.Return, depth+1, seen) || !a.Effects.Equal(b.Effects) {
			return false
		}
		for i := range a.Params {
			if !equalTypeVisited(a.Params[i], b.Params[i], depth+1, seen) {
				return false
			}
		}
		return true
	case TypeTicket:
		return a.EffectName == b.EffectName && equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	case TypeActorRef:
		return a.Name == b.Name && equalTypeVisited(a.Msg, b.Msg, depth+1, seen) && equalTypeVisited(a.Reply, b.Reply, depth+1, seen)
	case TypeContinuation:
		return a.Name == b.Name && equalTypeVisited(a.Elem, b.Elem, depth+1, seen)
	default:
		return false
	}
}

// IsInt reports whether t is a signed or unsigned fixed-width integer.
func IsInt(t *Type) bool {
	return IsSignedInt(t) || IsUInt(t)
}

// IsSignedInt reports whether t is Int8..Int64.
func IsSignedInt(t *Type) bool {
	if t == nil {
		return false
	}
	info, ok := w5ClassifyTypeKind(t.Kind)
	return ok && info.IsSignedInt
}

// IsUInt reports whether t is UInt8..UInt64.
func IsUInt(t *Type) bool {
	if t == nil {
		return false
	}
	info, ok := w5ClassifyTypeKind(t.Kind)
	return ok && info.IsUint
}

// IsNumeric reports whether t supports arithmetic operations.
func IsNumeric(t *Type) bool {
	if t == nil {
		return false
	}
	info, ok := w5ClassifyTypeKind(t.Kind)
	return ok && info.IsNumeric
}

// IsEq reports whether values of type t support deterministic equality.
func IsEq(prog *Program, t *Type) bool {
	return checkEqOrd(prog, t, false, map[string]bool{})
}

// IsOrderedKey reports whether t is admissible as a deterministic Map/Set/PQueue key.
func IsOrderedKey(prog *Program, t *Type) bool {
	return checkEqOrd(prog, t, true, map[string]bool{})
}

func checkEqOrd(prog *Program, t *Type, needOrd bool, seen map[string]bool) bool {
	return checkEqOrdDepth(prog, t, needOrd, seen, nil, 0)
}

func checkEqOrdDepth(prog *Program, t *Type, needOrd bool, seen map[string]bool, seenPtrs map[*Type]bool, depth int) bool {
	if t == nil || depth > maxTypeDepth {
		return false
	}
	if seenPtrs != nil && seenPtrs[t] {
		return false
	}
	switch t.Kind {
	case TypeUnit, TypeBool, TypeInt8, TypeInt16, TypeInt32, TypeInt64,
		TypeUInt8, TypeUInt16, TypeUInt32, TypeUInt64,
		TypeFixed, TypeTimestamp, TypeDuration, TypeUtf8, TypeBytes, TypeRef,
		TypeMillionID, TypeMillion8, TypeBandBin, TypeLevelCode:
		return true
	case TypeFloat64:
		if needOrd {
			return t.Float != nil && t.Float.NaN != NaNAllow
		}
		return t.Float != nil && t.Float.NaN != NaNAllow
	case TypeVar:
		if needOrd {
			return t.NeedsOrd
		}
		return t.NeedsEq || t.NeedsData || t.NeedsOrd
	}
	if seenPtrs == nil {
		seenPtrs = make(map[*Type]bool)
	}
	seenPtrs[t] = true
	defer delete(seenPtrs, t)
	switch t.Kind {
	case TypeTuple:
		for _, e := range t.Elems {
			if !checkEqOrdDepth(prog, e, needOrd, seen, seenPtrs, depth+1) {
				return false
			}
		}
		return true
	case TypeOption:
		return checkEqOrdDepth(prog, t.Elem, needOrd, seen, seenPtrs, depth+1)
	case TypeNamed:
		if seen[t.Name] {
			return true
		}
		if prog != nil {
			if td := prog.LookupType(t.Name); td != nil && td.Body != nil {
				seen[t.Name] = true
				defer delete(seen, t.Name)
				return checkEqOrdDepth(prog, td.Body, needOrd, seen, seenPtrs, depth+1)
			}
		}
		return false
	case TypeRecord:
		if t.Name != "" {
			if seen[t.Name] {
				return false
			}
			seen[t.Name] = true
			defer delete(seen, t.Name)
		}
		for _, f := range t.Fields {
			if !checkEqOrdDepth(prog, f.Type, needOrd, seen, seenPtrs, depth+1) {
				return false
			}
		}
		return true
	case TypeChoice:
		if t.Name != "" {
			if seen[t.Name] {
				return false
			}
			seen[t.Name] = true
			defer delete(seen, t.Name)
		}
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				if !checkEqOrdDepth(prog, f.Type, needOrd, seen, seenPtrs, depth+1) {
					return false
				}
			}
		}
		return true
	default:
		return false
	}
}

// IsSerializable reports whether values of type t can cross checkpoint/replay/wire boundaries.
// Live host handles, non-defunctionalized/escaping closures, and open channels are rejected.
func IsSerializable(prog *Program, t *Type) (bool, string) {
	return isSerializableVisited(prog, t, map[string]bool{})
}

func isSerializableVisited(prog *Program, t *Type, seen map[string]bool) (bool, string) {
	return isSerializableDepth(prog, t, seen, nil, 0)
}

func isSerializableDepth(prog *Program, t *Type, seen map[string]bool, seenPtrs map[*Type]bool, depth int) (bool, string) {
	if t == nil {
		return false, "nil type is not serializable"
	}
	if depth > maxTypeDepth {
		return false, fmt.Sprintf("type nesting depth exceeds limit %d", maxTypeDepth)
	}
	if seenPtrs != nil && seenPtrs[t] {
		return false, "cyclic type pointer reference cannot be serialized"
	}
	switch t.Kind {
	case TypeUnit, TypeNever, TypeBool, TypeInt8, TypeInt16, TypeInt32, TypeInt64,
		TypeUInt8, TypeUInt16, TypeUInt32, TypeUInt64,
		TypeFixed, TypeTimestamp, TypeDuration, TypeUtf8, TypeBytes, TypeJsonValue,
		TypeRef, TypeContinuation, TypeActorRef,
		TypeMillionID, TypeMillion8, TypeBandBin, TypeLevelCode:
		return true, ""
	case TypeFloat64:
		if t.Float == nil {
			return false, "Float64 without explicit NaN/Inf/rounding policy is not serializable"
		}
		return true, ""
	case TypeHostHandle:
		return false, fmt.Sprintf("host handle %q cannot be serialized in checkpoints or wire state", t.Name)
	case TypeChannel:
		return false, "live stream channel cannot be serialized in checkpoints"
	case TypeVar:
		if t.NeedsData {
			return true, ""
		}
		return false, fmt.Sprintf("unconstrained type variable %q is not guaranteed serializable", t.Name)
	}
	if seenPtrs == nil {
		seenPtrs = make(map[*Type]bool)
	}
	seenPtrs[t] = true
	defer delete(seenPtrs, t)
	switch t.Kind {
	case TypeTicket:
		// Tickets serialize only as opaque request/response IDs inside Checkpoint.PendingTickets,
		// not as raw linear handles inside arbitrary user structs unless elem is serializable.
		return isSerializableDepth(prog, t.Elem, seen, seenPtrs, depth+1)
	case TypeClosure:
		// Defunctionalized closures with explicit serializable ClosureVariants can serialize as tag+env.
		if len(t.ClosureVariants) == 0 {
			return false, "closure without defunctionalized finite variants cannot be serialized"
		}
		for _, v := range t.ClosureVariants {
			for _, f := range v.EnvFields {
				if ok, reason := isSerializableDepth(prog, f.Type, seen, seenPtrs, depth+1); !ok {
					return false, fmt.Sprintf("closure variant %s capture %s: %s", v.Tag, f.Name, reason)
				}
			}
		}
		return true, ""
	case TypeOption, TypeJsonPresence, TypeSeq, TypeSet, TypeQueue, TypeArena:
		return isSerializableDepth(prog, t.Elem, seen, seenPtrs, depth+1)
	case TypePQueue:
		if ok, reason := isSerializableDepth(prog, t.Elem, seen, seenPtrs, depth+1); !ok {
			return false, reason
		}
		if t.Priority != nil {
			return isSerializableDepth(prog, t.Priority, seen, seenPtrs, depth+1)
		}
		return true, ""
	case TypeMap:
		if ok, reason := isSerializableDepth(prog, t.Key, seen, seenPtrs, depth+1); !ok {
			return false, reason
		}
		return isSerializableDepth(prog, t.Elem, seen, seenPtrs, depth+1)
	case TypeResult:
		if ok, reason := isSerializableDepth(prog, t.Elem, seen, seenPtrs, depth+1); !ok {
			return false, reason
		}
		return isSerializableDepth(prog, t.Err, seen, seenPtrs, depth+1)
	case TypeTuple:
		for _, e := range t.Elems {
			if ok, reason := isSerializableDepth(prog, e, seen, seenPtrs, depth+1); !ok {
				return false, reason
			}
		}
		return true, ""
	case TypeRecord:
		if t.Name != "" {
			if seen[t.Name] {
				return false, fmt.Sprintf("cyclic record %q is not directly serializable without Arena/Ref", t.Name)
			}
			seen[t.Name] = true
			defer delete(seen, t.Name)
		}
		for _, f := range t.Fields {
			if ok, reason := isSerializableDepth(prog, f.Type, seen, seenPtrs, depth+1); !ok {
				return false, fmt.Sprintf("field %s: %s", f.Name, reason)
			}
		}
		return true, ""
	case TypeChoice:
		if t.Name != "" {
			if seen[t.Name] {
				return false, fmt.Sprintf("cyclic choice %q is not directly serializable without Arena/Ref", t.Name)
			}
			seen[t.Name] = true
			defer delete(seen, t.Name)
		}
		for _, v := range t.Variants {
			for _, f := range v.Fields {
				if ok, reason := isSerializableDepth(prog, f.Type, seen, seenPtrs, depth+1); !ok {
					return false, fmt.Sprintf("variant %s.%s: %s", v.Name, f.Name, reason)
				}
			}
		}
		return true, ""
	case TypeNamed:
		if seen[t.Name] {
			return false, fmt.Sprintf("cyclic type %q requires Arena/Ref", t.Name)
		}
		if prog != nil {
			if td := prog.LookupType(t.Name); td != nil && td.Body != nil {
				seen[t.Name] = true
				defer delete(seen, t.Name)
				return isSerializableDepth(prog, td.Body, seen, seenPtrs, depth+1)
			}
		}
		return false, fmt.Sprintf("unresolved named type %q", t.Name)
	default:
		return false, fmt.Sprintf("type kind %s is not serializable", t.Kind)
	}
}
