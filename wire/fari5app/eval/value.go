package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

// CanonicalNaNBits is the deterministic IEEE-754 quiet NaN bit pattern used under NaNCanonical.
const CanonicalNaNBits uint64 = 0x7ff8000000000000

// ValueKind identifies the runtime representation tag of a Value.
type ValueKind string

const (
	ValUnit         ValueKind = "unit"
	ValBool         ValueKind = "bool"
	ValInt          ValueKind = "int"
	ValUInt         ValueKind = "uint"
	ValFixed        ValueKind = "fixed"
	ValFloat64      ValueKind = "float64"
	ValTimestamp    ValueKind = "timestamp"
	ValDuration     ValueKind = "duration"
	ValString       ValueKind = "string"
	ValBytes        ValueKind = "bytes"
	ValSeq          ValueKind = "seq"
	ValMap          ValueKind = "map"
	ValSet          ValueKind = "set"
	ValQueue        ValueKind = "queue"
	ValPQueue       ValueKind = "pqueue"
	ValTuple        ValueKind = "tuple"
	ValRecord       ValueKind = "record"
	ValChoice       ValueKind = "choice"
	ValArena        ValueKind = "arena"
	ValRef          ValueKind = "ref"
	ValOption       ValueKind = "option"
	ValResult       ValueKind = "result"
	ValClosure      ValueKind = "closure"
	ValJson         ValueKind = "json"
	ValJsonPresence ValueKind = "json_presence"
	ValTicket       ValueKind = "ticket"
	ValActorRef     ValueKind = "actor_ref"
	ValContinuation ValueKind = "continuation"
	ValChannel      ValueKind = "channel"
	ValHostHandle   ValueKind = "host_handle"
	ValMillionID    ValueKind = "million_id"
	ValMillion8     ValueKind = "million8"
	ValBandBin      ValueKind = "band_bin"
	ValLevelCode    ValueKind = "level_code"
)

// NamedValue holds a deterministic name->Value pair (record/variant/capture fields).
type NamedValue struct {
	Name  string `json:"name"`
	Value Value  `json:"value"`
}

// MapEntry holds one deterministic key-value entry in a ValMap.
type MapEntry struct {
	Key   Value `json:"key"`
	Value Value `json:"value"`
}

// PQueueItem holds one element inside a deterministic priority queue.
// Seq provides FIFO tie-breaking when two items have equal priority.
type PQueueItem struct {
	Elem        Value  `json:"elem"`
	Priority    Value  `json:"priority,omitempty"`
	HasPriority bool   `json:"has_priority,omitempty"`
	Seq         uint64 `json:"seq"`
}

// ClosureVal represents a defunctionalized runtime closure (tag + immutable captures + body).
type ClosureVal struct {
	Tag      string         `json:"tag"`
	Params   []ir.ParamDecl `json:"params,omitempty"`
	Captures []NamedValue   `json:"captures,omitempty"`
	Body     *ir.Expr       `json:"-"`
	Type     *ir.Type       `json:"-"`
	Once     bool           `json:"once,omitempty"`
	Consumed bool           `json:"consumed,omitempty"`
}

// JsonField is one key-value member of a canonical JsonVal object.
type JsonField struct {
	Key   string   `json:"key"`
	Value *JsonVal `json:"value"`
}

// JsonVal is a deterministic, bounded JSON value distinguishing Missing, Null, and typed values.
type JsonVal struct {
	Kind   ir.JsonKind `json:"kind"`
	Bool   bool        `json:"bool,omitempty"`
	Number string      `json:"number,omitempty"` // exact canonical decimal representation
	Str    string      `json:"str,omitempty"`
	Array  []*JsonVal  `json:"array,omitempty"`
	Object []JsonField `json:"object,omitempty"`
}

// Value is the canonical runtime value representation for the Fari 5 Reference Evaluator.
type Value struct {
	Kind ValueKind `json:"kind"`

	// Scalar payloads.
	Width       ir.TypeKind      `json:"width,omitempty"` // Int8..Int64, UInt8..UInt64
	BoolVal     bool             `json:"bool_val,omitempty"`
	IntVal      int64            `json:"int_val,omitempty"`
	UintVal     uint64           `json:"uint_val,omitempty"`
	Scale       uint8            `json:"scale,omitempty"`
	Precision   uint8            `json:"precision,omitempty"`
	Rounding    ir.RoundingMode  `json:"rounding,omitempty"`
	FloatVal    float64          `json:"float_val,omitempty"`
	FloatBits   uint64           `json:"float_bits,omitempty"` // exact IEEE-754 bits for canonical NaN/signed zero
	FloatPolicy ir.Float64Policy `json:"float_policy,omitempty"`
	TimeUnit    ir.TimeUnit      `json:"time_unit,omitempty"`
	StrVal      string           `json:"str_val,omitempty"`
	BytesVal    []byte           `json:"bytes_val,omitempty"`

	// Collections & composites.
	Cap      uint64       `json:"cap,omitempty"`
	Elems    []Value      `json:"elems,omitempty"`
	Entries  []MapEntry   `json:"entries,omitempty"`
	PQItems  []PQueueItem `json:"pq_items,omitempty"`
	PQOrder  ir.SortOrder `json:"pq_order,omitempty"`
	PQNextID uint64       `json:"pq_next_id,omitempty"`

	// Records, Choices, Arenas, Refs.
	TypeName string       `json:"type_name,omitempty"`
	Variant  string       `json:"variant,omitempty"`
	Tag      uint32       `json:"tag,omitempty"`
	Fields   []NamedValue `json:"fields,omitempty"`
	RefIndex uint64       `json:"ref_index,omitempty"`

	// Option, Result, Json, JsonPresence.
	IsSome   bool        `json:"is_some,omitempty"`
	IsOk     bool        `json:"is_ok,omitempty"`
	Inner    *Value      `json:"inner,omitempty"`
	Json     *JsonVal    `json:"json,omitempty"`
	Presence ir.JsonKind `json:"presence,omitempty"`

	// Closure.
	Closure *ClosureVal `json:"closure,omitempty"`

	// P2/P3 opaque handles & IDs (serializable except HostHandle/Channel).
	TicketID       string `json:"ticket_id,omitempty"`
	OperationID    string `json:"operation_id,omitempty"`
	EffectName     string `json:"effect_name,omitempty"`
	ActorID        string `json:"actor_id,omitempty"`
	ActorName      string `json:"actor_name,omitempty"`
	Epoch          uint64 `json:"epoch,omitempty"`
	ContinuationID string `json:"continuation_id,omitempty"`
	ChannelID      string `json:"channel_id,omitempty"`
	HandleKind     string `json:"handle_kind,omitempty"`
	HandleID       string `json:"handle_id,omitempty"`

	// Million8 payloads.
	Million8Schema string   `json:"million8_schema,omitempty"`
	Million8IDs    []uint32 `json:"million8_ids,omitempty"`
}

// --- Value Constructors ---

func UnitVal() Value         { return Value{Kind: ValUnit} }
func BoolVal(b bool) Value   { return Value{Kind: ValBool, BoolVal: b} }
func Int8Val(v int8) Value   { return Value{Kind: ValInt, Width: ir.TypeInt8, IntVal: int64(v)} }
func Int16Val(v int16) Value { return Value{Kind: ValInt, Width: ir.TypeInt16, IntVal: int64(v)} }
func Int32Val(v int32) Value { return Value{Kind: ValInt, Width: ir.TypeInt32, IntVal: int64(v)} }
func Int64Val(v int64) Value { return Value{Kind: ValInt, Width: ir.TypeInt64, IntVal: v} }
func UInt8Val(v uint8) Value { return Value{Kind: ValUInt, Width: ir.TypeUInt8, UintVal: uint64(v)} }
func UInt16Val(v uint16) Value {
	return Value{Kind: ValUInt, Width: ir.TypeUInt16, UintVal: uint64(v)}
}
func UInt32Val(v uint32) Value {
	return Value{Kind: ValUInt, Width: ir.TypeUInt32, UintVal: uint64(v)}
}
func UInt64Val(v uint64) Value { return Value{Kind: ValUInt, Width: ir.TypeUInt64, UintVal: v} }

func IntValWithKind(v int64, k ir.TypeKind) Value {
	return Value{Kind: ValInt, Width: k, IntVal: v}
}

func UIntValWithKind(v uint64, k ir.TypeKind) Value {
	return Value{Kind: ValUInt, Width: k, UintVal: v}
}

func FixedVal(unscaled int64, scale, precision uint8, rounding ir.RoundingMode) Value {
	if rounding == "" {
		rounding = ir.RoundHalfEven
	}
	return Value{Kind: ValFixed, IntVal: unscaled, Scale: scale, Precision: precision, Rounding: rounding}
}

func Float64Val(f float64, policy ir.Float64Policy) Value {
	if math.IsNaN(f) && policy.NaN == ir.NaNCanonical {
		f = math.Float64frombits(CanonicalNaNBits)
	}
	return Value{Kind: ValFloat64, FloatVal: f, FloatBits: math.Float64bits(f), FloatPolicy: policy}
}

func TimestampVal(v int64, unit ir.TimeUnit) Value {
	return Value{Kind: ValTimestamp, IntVal: v, TimeUnit: unit}
}

func DurationVal(v int64, unit ir.TimeUnit) Value {
	return Value{Kind: ValDuration, IntVal: v, TimeUnit: unit}
}

func StringVal(s string) Value { return Value{Kind: ValString, StrVal: s} }

func BytesVal(b []byte) Value {
	cp := make([]byte, len(b))
	copy(cp, b)
	return Value{Kind: ValBytes, BytesVal: cp}
}

func SeqVal(cap uint64, elems ...Value) Value {
	cp := make([]Value, len(elems))
	for i, e := range elems {
		cp[i] = e.Clone()
	}
	return Value{Kind: ValSeq, Cap: cap, Elems: cp}
}

func MapVal(cap uint64, entries ...MapEntry) Value {
	out := Value{Kind: ValMap, Cap: cap}
	for _, ent := range entries {
		out = mapPutSorted(out, ent.Key.Clone(), ent.Value.Clone())
	}
	return out
}

func SetVal(cap uint64, elems ...Value) Value {
	out := Value{Kind: ValSet, Cap: cap}
	for _, el := range elems {
		out = setAddSorted(out, el.Clone())
	}
	return out
}

func QueueVal(cap uint64, elems ...Value) Value {
	cp := make([]Value, len(elems))
	for i, e := range elems {
		cp[i] = e.Clone()
	}
	return Value{Kind: ValQueue, Cap: cap, Elems: cp}
}

func PQueueVal(cap uint64, order ir.SortOrder) Value {
	if order == "" {
		order = ir.OrderAsc
	}
	return Value{Kind: ValPQueue, Cap: cap, PQOrder: order}
}

func TupleVal(elems ...Value) Value {
	cp := make([]Value, len(elems))
	for i, e := range elems {
		cp[i] = e.Clone()
	}
	return Value{Kind: ValTuple, Elems: cp}
}

func RecordVal(typeName string, fields ...NamedValue) Value {
	cp := make([]NamedValue, len(fields))
	for i, f := range fields {
		cp[i] = NamedValue{Name: f.Name, Value: f.Value.Clone()}
	}
	return Value{Kind: ValRecord, TypeName: typeName, Fields: cp}
}

func ChoiceVal(typeName, variant string, tag uint32, fields ...NamedValue) Value {
	cp := make([]NamedValue, len(fields))
	for i, f := range fields {
		cp[i] = NamedValue{Name: f.Name, Value: f.Value.Clone()}
	}
	return Value{Kind: ValChoice, TypeName: typeName, Variant: variant, Tag: tag, Fields: cp}
}

func ArenaVal(name string, cap uint64, elems ...Value) Value {
	cp := make([]Value, len(elems))
	for i, e := range elems {
		cp[i] = e.Clone()
	}
	return Value{Kind: ValArena, TypeName: name, Cap: cap, Elems: cp}
}

func RefVal(arenaName string, idx uint64) Value {
	return Value{Kind: ValRef, TypeName: arenaName, RefIndex: idx}
}

func OptionSome(v Value) Value {
	cp := v.Clone()
	return Value{Kind: ValOption, IsSome: true, Inner: &cp}
}

func OptionNone() Value {
	return Value{Kind: ValOption, IsSome: false}
}

func ResultOk(v Value) Value {
	cp := v.Clone()
	return Value{Kind: ValResult, IsOk: true, Inner: &cp}
}

func ResultErr(v Value) Value {
	cp := v.Clone()
	return Value{Kind: ValResult, IsOk: false, Inner: &cp}
}

func JsonValOf(j *JsonVal) Value {
	return Value{Kind: ValJson, Json: j.Clone()}
}

func JsonPresenceMissing() Value {
	return Value{Kind: ValJsonPresence, Presence: ir.JsonMissing}
}

func JsonPresenceNull() Value {
	return Value{Kind: ValJsonPresence, Presence: ir.JsonNull}
}

func JsonPresenceValue(kind ir.JsonKind, v Value) Value {
	cp := v.Clone()
	return Value{Kind: ValJsonPresence, Presence: kind, Inner: &cp}
}

func TicketVal(ticketID, opID, effectName string, epoch uint64) Value {
	return Value{Kind: ValTicket, TicketID: ticketID, OperationID: opID, EffectName: effectName, Epoch: epoch}
}

func ActorRefVal(actorID, actorName string, epoch uint64) Value {
	return Value{Kind: ValActorRef, ActorID: actorID, ActorName: actorName, Epoch: epoch}
}

func ContinuationVal(id, effectName string, epoch uint64, captures ...NamedValue) Value {
	cp := make([]NamedValue, len(captures))
	for i, c := range captures {
		cp[i] = NamedValue{Name: c.Name, Value: c.Value.Clone()}
	}
	return Value{Kind: ValContinuation, ContinuationID: id, EffectName: effectName, Epoch: epoch, Fields: cp}
}

func ChannelVal(id string, cap uint64) Value {
	return Value{Kind: ValChannel, ChannelID: id, Cap: cap}
}

func HostHandleVal(kind, id string) Value {
	return Value{Kind: ValHostHandle, HandleKind: kind, HandleID: id}
}

func MillionIDVal(id uint32) Value {
	return Value{Kind: ValMillionID, UintVal: uint64(id)}
}

func Million8Val(schema string, ids [8]uint32) Value {
	if schema == "" {
		schema = million8cat.SchemaRaw
	}
	cp := make([]uint32, 8)
	copy(cp, ids[:])
	return Value{Kind: ValMillion8, Million8Schema: schema, Million8IDs: cp}
}

func BandBinVal(v uint32) Value {
	return Value{Kind: ValBandBin, UintVal: uint64(v)}
}

func LevelCodeVal(v uint32) Value {
	return Value{Kind: ValLevelCode, UintVal: uint64(v)}
}

// Field looks up a named field on a ValRecord or ValChoice.
func (v Value) Field(name string) (Value, bool) {
	for _, f := range v.Fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return Value{}, false
}

// Clone returns a deep copy of j.
func (j *JsonVal) Clone() *JsonVal {
	if j == nil {
		return nil
	}
	out := &JsonVal{
		Kind:   j.Kind,
		Bool:   j.Bool,
		Number: j.Number,
		Str:    j.Str,
	}
	if len(j.Array) > 0 {
		out.Array = make([]*JsonVal, len(j.Array))
		for i, e := range j.Array {
			out.Array[i] = e.Clone()
		}
	}
	if len(j.Object) > 0 {
		out.Object = make([]JsonField, len(j.Object))
		for i, f := range j.Object {
			out.Object[i] = JsonField{Key: f.Key, Value: f.Value.Clone()}
		}
	}
	return out
}

// Clone returns a deep copy of v.
func (v Value) Clone() Value {
	out := v
	if len(v.BytesVal) > 0 {
		out.BytesVal = make([]byte, len(v.BytesVal))
		copy(out.BytesVal, v.BytesVal)
	}
	if len(v.Million8IDs) > 0 {
		out.Million8IDs = make([]uint32, len(v.Million8IDs))
		copy(out.Million8IDs, v.Million8IDs)
	}
	if len(v.Elems) > 0 {
		out.Elems = make([]Value, len(v.Elems))
		for i, e := range v.Elems {
			out.Elems[i] = e.Clone()
		}
	}
	if len(v.Entries) > 0 {
		out.Entries = make([]MapEntry, len(v.Entries))
		for i, ent := range v.Entries {
			out.Entries[i] = MapEntry{Key: ent.Key.Clone(), Value: ent.Value.Clone()}
		}
	}
	if len(v.PQItems) > 0 {
		out.PQItems = make([]PQueueItem, len(v.PQItems))
		for i, it := range v.PQItems {
			out.PQItems[i] = PQueueItem{
				Elem:        it.Elem.Clone(),
				Priority:    it.Priority.Clone(),
				HasPriority: it.HasPriority,
				Seq:         it.Seq,
			}
		}
	}
	if len(v.Fields) > 0 {
		out.Fields = make([]NamedValue, len(v.Fields))
		for i, f := range v.Fields {
			out.Fields[i] = NamedValue{Name: f.Name, Value: f.Value.Clone()}
		}
	}
	if v.Inner != nil {
		cp := v.Inner.Clone()
		out.Inner = &cp
	}
	if v.Json != nil {
		out.Json = v.Json.Clone()
	}
	if v.Closure != nil {
		cl := *v.Closure
		if len(v.Closure.Captures) > 0 {
			cl.Captures = make([]NamedValue, len(v.Closure.Captures))
			for i, c := range v.Closure.Captures {
				cl.Captures[i] = NamedValue{Name: c.Name, Value: c.Value.Clone()}
			}
		}
		if len(v.Closure.Params) > 0 {
			cl.Params = append([]ir.ParamDecl(nil), v.Closure.Params...)
		}
		out.Closure = &cl
	}
	return out
}

// ApproxBytes returns a deterministic conservative memory/wire size estimate in bytes.
func (v Value) ApproxBytes() uint64 {
	switch v.Kind {
	case ValUnit:
		return 1
	case ValBool:
		return 1
	case ValInt:
		switch v.Width {
		case ir.TypeInt8:
			return 1
		case ir.TypeInt16:
			return 2
		case ir.TypeInt32:
			return 4
		default:
			return 8
		}
	case ValUInt:
		switch v.Width {
		case ir.TypeUInt8:
			return 1
		case ir.TypeUInt16:
			return 2
		case ir.TypeUInt32:
			return 4
		default:
			return 8
		}
	case ValFixed, ValFloat64, ValTimestamp, ValDuration:
		return 8
	case ValString:
		return 16 + uint64(len(v.StrVal))
	case ValBytes:
		return 16 + uint64(len(v.BytesVal))
	case ValSeq, ValSet, ValQueue, ValTuple, ValArena:
		total := uint64(16)
		for _, e := range v.Elems {
			total += e.ApproxBytes()
		}
		return total
	case ValMap:
		total := uint64(16)
		for _, ent := range v.Entries {
			total += ent.Key.ApproxBytes() + ent.Value.ApproxBytes()
		}
		return total
	case ValPQueue:
		total := uint64(16)
		for _, it := range v.PQItems {
			total += it.Elem.ApproxBytes() + 8
			if it.HasPriority {
				total += it.Priority.ApproxBytes()
			}
		}
		return total
	case ValRecord, ValChoice:
		total := uint64(16 + len(v.TypeName) + len(v.Variant))
		for _, f := range v.Fields {
			total += uint64(len(f.Name)) + f.Value.ApproxBytes()
		}
		return total
	case ValRef:
		return uint64(16 + len(v.TypeName))
	case ValOption, ValResult, ValJsonPresence:
		if v.Inner != nil {
			return 8 + v.Inner.ApproxBytes()
		}
		return 8
	case ValJson:
		return approxJsonBytes(v.Json)
	case ValClosure:
		if v.Closure == nil {
			return 16
		}
		total := uint64(24 + len(v.Closure.Tag))
		for _, c := range v.Closure.Captures {
			total += uint64(len(c.Name)) + c.Value.ApproxBytes()
		}
		return total
	case ValTicket:
		return uint64(24 + len(v.TicketID) + len(v.OperationID) + len(v.EffectName))
	case ValActorRef:
		return uint64(24 + len(v.ActorID) + len(v.ActorName))
	case ValContinuation:
		total := uint64(24 + len(v.ContinuationID) + len(v.EffectName))
		for _, f := range v.Fields {
			total += uint64(len(f.Name)) + f.Value.ApproxBytes()
		}
		return total
	case ValChannel:
		return uint64(16 + len(v.ChannelID))
	case ValHostHandle:
		return uint64(16 + len(v.HandleKind) + len(v.HandleID))
	case ValMillionID, ValBandBin, ValLevelCode:
		return 4
	case ValMillion8:
		return uint64(32 + len(v.Million8Schema) + len(v.Million8IDs)*4)
	default:
		return 16
	}
}

func approxJsonBytes(j *JsonVal) uint64 {
	if j == nil {
		return 4
	}
	switch j.Kind {
	case ir.JsonMissing, ir.JsonNull, ir.JsonBool:
		return 8
	case ir.JsonNumber:
		return 8 + uint64(len(j.Number))
	case ir.JsonString:
		return 8 + uint64(len(j.Str))
	case ir.JsonArray:
		total := uint64(16)
		for _, e := range j.Array {
			total += approxJsonBytes(e)
		}
		return total
	case ir.JsonObject:
		total := uint64(16)
		for _, f := range j.Object {
			total += 8 + uint64(len(f.Key)) + approxJsonBytes(f.Value)
		}
		return total
	default:
		return 8
	}
}

// CompareValue defines the canonical deterministic total ordering over Fari 5 values.
// Returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareValue(a, b Value) (int, error) {
	if a.Kind != b.Kind {
		return 0, newErr(ErrTypeMismatch, ir.Span{}, "cannot compare values of different kinds %s and %s", a.Kind, b.Kind)
	}
	switch a.Kind {
	case ValUnit:
		return 0, nil
	case ValBool:
		if a.BoolVal == b.BoolVal {
			return 0, nil
		}
		if !a.BoolVal && b.BoolVal {
			return -1, nil
		}
		return 1, nil
	case ValInt:
		if a.IntVal < b.IntVal {
			return -1, nil
		}
		if a.IntVal > b.IntVal {
			return 1, nil
		}
		return 0, nil
	case ValUInt:
		if a.UintVal < b.UintVal {
			return -1, nil
		}
		if a.UintVal > b.UintVal {
			return 1, nil
		}
		return 0, nil
	case ValFixed:
		if a.Scale != b.Scale {
			return 0, newErr(ErrTypeMismatch, ir.Span{}, "cannot compare Fixed values with different scales %d vs %d", a.Scale, b.Scale)
		}
		if a.IntVal < b.IntVal {
			return -1, nil
		}
		if a.IntVal > b.IntVal {
			return 1, nil
		}
		return 0, nil
	case ValFloat64:
		af, bf := a.FloatVal, b.FloatVal
		aNaN, bNaN := math.IsNaN(af), math.IsNaN(bf)
		if aNaN || bNaN {
			if a.FloatPolicy.NaN == ir.NaNReject || b.FloatPolicy.NaN == ir.NaNReject {
				return 0, newErr(ErrFloatPolicy, ir.Span{}, "NaN rejected in comparison under NaN=reject policy")
			}
			if aNaN && bNaN {
				return 0, nil
			}
			if aNaN {
				return 1, nil
			}
			return -1, nil
		}
		// IEEE-754: -0.0 == +0.0.
		if af == bf {
			return 0, nil
		}
		if af < bf {
			return -1, nil
		}
		return 1, nil
	case ValTimestamp, ValDuration:
		if a.TimeUnit != b.TimeUnit {
			return 0, newErr(ErrTypeMismatch, ir.Span{}, "cannot compare %s with mismatched units %q vs %q", a.Kind, a.TimeUnit, b.TimeUnit)
		}
		if a.IntVal < b.IntVal {
			return -1, nil
		}
		if a.IntVal > b.IntVal {
			return 1, nil
		}
		return 0, nil
	case ValString:
		return strings.Compare(a.StrVal, b.StrVal), nil
	case ValBytes:
		return bytes.Compare(a.BytesVal, b.BytesVal), nil
	case ValRef:
		if c := strings.Compare(a.TypeName, b.TypeName); c != 0 {
			return c, nil
		}
		if a.RefIndex < b.RefIndex {
			return -1, nil
		}
		if a.RefIndex > b.RefIndex {
			return 1, nil
		}
		return 0, nil
	case ValTuple, ValSeq, ValSet, ValQueue:
		minLen := len(a.Elems)
		if len(b.Elems) < minLen {
			minLen = len(b.Elems)
		}
		for i := 0; i < minLen; i++ {
			c, err := CompareValue(a.Elems[i], b.Elems[i])
			if err != nil {
				return 0, err
			}
			if c != 0 {
				return c, nil
			}
		}
		if len(a.Elems) < len(b.Elems) {
			return -1, nil
		}
		if len(a.Elems) > len(b.Elems) {
			return 1, nil
		}
		return 0, nil
	case ValOption:
		if !a.IsSome && !b.IsSome {
			return 0, nil
		}
		if !a.IsSome {
			return -1, nil
		}
		if !b.IsSome {
			return 1, nil
		}
		return CompareValue(*a.Inner, *b.Inner)
	case ValResult:
		if a.IsOk != b.IsOk {
			if a.IsOk {
				return -1, nil
			}
			return 1, nil
		}
		return CompareValue(*a.Inner, *b.Inner)
	case ValRecord:
		if len(a.Fields) != len(b.Fields) {
			if len(a.Fields) < len(b.Fields) {
				return -1, nil
			}
			return 1, nil
		}
		for i := range a.Fields {
			if c := strings.Compare(a.Fields[i].Name, b.Fields[i].Name); c != 0 {
				return c, nil
			}
			c, err := CompareValue(a.Fields[i].Value, b.Fields[i].Value)
			if err != nil {
				return 0, err
			}
			if c != 0 {
				return c, nil
			}
		}
		return 0, nil
	case ValChoice:
		if a.Tag != b.Tag {
			if a.Tag < b.Tag {
				return -1, nil
			}
			return 1, nil
		}
		if c := strings.Compare(a.Variant, b.Variant); c != 0 {
			return c, nil
		}
		if len(a.Fields) != len(b.Fields) {
			if len(a.Fields) < len(b.Fields) {
				return -1, nil
			}
			return 1, nil
		}
		for i := range a.Fields {
			c, err := CompareValue(a.Fields[i].Value, b.Fields[i].Value)
			if err != nil {
				return 0, err
			}
			if c != 0 {
				return c, nil
			}
		}
		return 0, nil
	case ValMap:
		minLen := len(a.Entries)
		if len(b.Entries) < minLen {
			minLen = len(b.Entries)
		}
		for i := 0; i < minLen; i++ {
			ck, err := CompareValue(a.Entries[i].Key, b.Entries[i].Key)
			if err != nil {
				return 0, err
			}
			if ck != 0 {
				return ck, nil
			}
			cv, err := CompareValue(a.Entries[i].Value, b.Entries[i].Value)
			if err != nil {
				return 0, err
			}
			if cv != 0 {
				return cv, nil
			}
		}
		if len(a.Entries) < len(b.Entries) {
			return -1, nil
		}
		if len(a.Entries) > len(b.Entries) {
			return 1, nil
		}
		return 0, nil
	case ValTicket:
		if c := strings.Compare(a.TicketID, b.TicketID); c != 0 {
			return c, nil
		}
		if c := strings.Compare(a.OperationID, b.OperationID); c != 0 {
			return c, nil
		}
		if a.Epoch < b.Epoch {
			return -1, nil
		}
		if a.Epoch > b.Epoch {
			return 1, nil
		}
		return 0, nil
	case ValActorRef:
		if c := strings.Compare(a.ActorID, b.ActorID); c != 0 {
			return c, nil
		}
		if a.Epoch < b.Epoch {
			return -1, nil
		}
		if a.Epoch > b.Epoch {
			return 1, nil
		}
		return 0, nil
	case ValJson:
		return compareJsonVal(a.Json, b.Json), nil
	case ValJsonPresence:
		if c := strings.Compare(string(a.Presence), string(b.Presence)); c != 0 {
			return c, nil
		}
		if a.Inner == nil && b.Inner == nil {
			return 0, nil
		}
		if a.Inner == nil {
			return -1, nil
		}
		if b.Inner == nil {
			return 1, nil
		}
		return CompareValue(*a.Inner, *b.Inner)
	case ValMillionID, ValBandBin, ValLevelCode:
		if a.UintVal < b.UintVal {
			return -1, nil
		}
		if a.UintVal > b.UintVal {
			return 1, nil
		}
		return 0, nil
	case ValMillion8:
		sa := a.Million8Schema
		if sa == "" {
			sa = million8cat.SchemaRaw
		}
		sb := b.Million8Schema
		if sb == "" {
			sb = million8cat.SchemaRaw
		}
		if sa != sb {
			return 0, newErr(ErrTypeMismatch, ir.Span{}, "cannot compare Million8 values with different schemas %q and %q", sa, sb)
		}
		minLen := len(a.Million8IDs)
		if len(b.Million8IDs) < minLen {
			minLen = len(b.Million8IDs)
		}
		for i := 0; i < minLen; i++ {
			if a.Million8IDs[i] < b.Million8IDs[i] {
				return -1, nil
			}
			if a.Million8IDs[i] > b.Million8IDs[i] {
				return 1, nil
			}
		}
		if len(a.Million8IDs) < len(b.Million8IDs) {
			return -1, nil
		}
		if len(a.Million8IDs) > len(b.Million8IDs) {
			return 1, nil
		}
		return 0, nil
	default:
		return 0, newErr(ErrTypeMismatch, ir.Span{}, "value kind %s is not comparable", a.Kind)
	}
}

func compareJsonVal(a, b *JsonVal) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	if a.Kind != b.Kind {
		return strings.Compare(string(a.Kind), string(b.Kind))
	}
	switch a.Kind {
	case ir.JsonMissing, ir.JsonNull:
		return 0
	case ir.JsonBool:
		if a.Bool == b.Bool {
			return 0
		}
		if !a.Bool {
			return -1
		}
		return 1
	case ir.JsonNumber:
		return strings.Compare(a.Number, b.Number)
	case ir.JsonString:
		return strings.Compare(a.Str, b.Str)
	case ir.JsonArray:
		minLen := len(a.Array)
		if len(b.Array) < minLen {
			minLen = len(b.Array)
		}
		for i := 0; i < minLen; i++ {
			if c := compareJsonVal(a.Array[i], b.Array[i]); c != 0 {
				return c
			}
		}
		if len(a.Array) < len(b.Array) {
			return -1
		}
		if len(a.Array) > len(b.Array) {
			return 1
		}
		return 0
	case ir.JsonObject:
		minLen := len(a.Object)
		if len(b.Object) < minLen {
			minLen = len(b.Object)
		}
		for i := 0; i < minLen; i++ {
			if c := strings.Compare(a.Object[i].Key, b.Object[i].Key); c != 0 {
				return c
			}
			if c := compareJsonVal(a.Object[i].Value, b.Object[i].Value); c != 0 {
				return c
			}
		}
		if len(a.Object) < len(b.Object) {
			return -1
		}
		if len(a.Object) > len(b.Object) {
			return 1
		}
		return 0
	default:
		return 0
	}
}

// EqualValue reports deterministic structural equality of two values.
func EqualValue(a, b Value) (bool, error) {
	if a.Kind == ValFloat64 && b.Kind == ValFloat64 {
		if (math.IsNaN(a.FloatVal) || math.IsNaN(b.FloatVal)) &&
			(a.FloatPolicy.NaN == ir.NaNAllow || b.FloatPolicy.NaN == ir.NaNAllow) {
			return false, nil
		}
	}
	c, err := CompareValue(a, b)
	if err != nil {
		return false, err
	}
	return c == 0, nil
}

// Digest returns a deterministic SHA-256 hex digest of v's canonical JSON representation.
func (v Value) Digest() string {
	raw, err := json.Marshal(v)
	if err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%#v", v)))
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// MarshalJSON safely encodes Value including non-finite IEEE-754 Float64 (NaN, ±Inf, -0.0)
// via exact FloatBits so Checkpoints and digests never fail on allowed Float64 policies.
func (v Value) MarshalJSON() ([]byte, error) {
	type valueAlias Value
	cp := valueAlias(v)
	if v.Kind == ValFloat64 {
		bits := v.FloatBits
		if bits == 0 && (v.FloatVal != 0 || math.Signbit(v.FloatVal) || math.IsNaN(v.FloatVal)) {
			bits = math.Float64bits(v.FloatVal)
		}
		cp.FloatBits = bits
		if math.IsNaN(v.FloatVal) || math.IsInf(v.FloatVal, 0) {
			cp.FloatVal = 0
		}
	}
	return json.Marshal(cp)
}

// UnmarshalJSON restores Value including exact IEEE-754 Float64 bit patterns.
func (v *Value) UnmarshalJSON(data []byte) error {
	type valueAlias Value
	var alias valueAlias
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}
	*v = Value(alias)
	if v.Kind == ValFloat64 && (v.FloatBits != 0 || v.FloatVal == 0) {
		v.FloatVal = math.Float64frombits(v.FloatBits)
	}
	return nil
}

// String renders a readable summary of v for diagnostics and test diffs.
func (v Value) String() string {
	switch v.Kind {
	case ValUnit:
		return "()"
	case ValBool:
		return strconv.FormatBool(v.BoolVal)
	case ValInt:
		return strconv.FormatInt(v.IntVal, 10)
	case ValUInt:
		return strconv.FormatUint(v.UintVal, 10)
	case ValFixed:
		return formatFixed(v.IntVal, v.Scale)
	case ValFloat64:
		return strconv.FormatFloat(v.FloatVal, 'g', -1, 64)
	case ValTimestamp:
		return fmt.Sprintf("Timestamp(%d%s)", v.IntVal, v.TimeUnit)
	case ValDuration:
		return fmt.Sprintf("Duration(%d%s)", v.IntVal, v.TimeUnit)
	case ValString:
		return strconv.Quote(v.StrVal)
	case ValBytes:
		return "0x" + hex.EncodeToString(v.BytesVal)
	case ValSeq:
		parts := make([]string, len(v.Elems))
		for i, e := range v.Elems {
			parts[i] = e.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case ValOption:
		if !v.IsSome {
			return "None"
		}
		return fmt.Sprintf("Some(%s)", v.Inner.String())
	case ValResult:
		if v.IsOk {
			return fmt.Sprintf("Ok(%s)", v.Inner.String())
		}
		return fmt.Sprintf("Err(%s)", v.Inner.String())
	case ValChoice:
		if len(v.Fields) == 0 {
			return fmt.Sprintf("%s::%s", v.TypeName, v.Variant)
		}
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = fmt.Sprintf("%s=%s", f.Name, f.Value.String())
		}
		return fmt.Sprintf("%s::%s(%s)", v.TypeName, v.Variant, strings.Join(parts, ", "))
	case ValRecord:
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = fmt.Sprintf("%s: %s", f.Name, f.Value.String())
		}
		return fmt.Sprintf("%s{%s}", v.TypeName, strings.Join(parts, ", "))
	case ValTuple:
		parts := make([]string, len(v.Elems))
		for i, e := range v.Elems {
			parts[i] = e.String()
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case ValMillionID:
		return fmt.Sprintf("<%06d>", v.UintVal)
	case ValBandBin:
		return fmt.Sprintf("BandBin(%d)", v.UintVal)
	case ValLevelCode:
		return fmt.Sprintf("LevelCode(%06d)", v.UintVal)
	case ValMillion8:
		if len(v.Million8IDs) == million8cat.Lanes {
			var b strings.Builder
			for _, id := range v.Million8IDs {
				fmt.Fprintf(&b, "<%06d>", id)
			}
			return b.String()
		}
		return fmt.Sprintf("Million8<%s>(len=%d)", v.Million8Schema, len(v.Million8IDs))
	default:
		return fmt.Sprintf("%s", v.Kind)
	}
}

func formatFixed(unscaled int64, scale uint8) string {
	if scale == 0 {
		return strconv.FormatInt(unscaled, 10)
	}
	neg := unscaled < 0
	var mag uint64
	if neg {
		mag = uint64(-(unscaled + 1)) + 1
	} else {
		mag = uint64(unscaled)
	}
	s := strconv.FormatUint(mag, 10)
	sc := int(scale)
	if len(s) <= sc {
		s = strings.Repeat("0", sc-len(s)+1) + s
	}
	split := len(s) - sc
	res := s[:split] + "." + s[split:]
	if neg {
		res = "-" + res
	}
	return res
}
