package eval

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

// resolveNamed resolves a TypeNamed chain via prog without mutating t.
func resolveNamed(prog *ir.Program, t *ir.Type) *ir.Type {
	seen := make(map[string]bool)
	for t != nil && t.Kind == ir.TypeNamed && !seen[t.Name] {
		seen[t.Name] = true
		if prog == nil {
			break
		}
		td := prog.LookupType(t.Name)
		if td == nil || td.Body == nil || td.Opaque {
			break
		}
		t = td.Body
	}
	return t
}

// ValidateValue recursively validates val against declared type typ (including all
// collection elements, suffixes, UTF-8 validity, integer widths, Fixed scale/precision,
// Float64 NaN/Inf policy, Choice variant tags/names/payloads, Record fields, and JSON
// depth/node limits). Returns a normalized copy or a deterministic *EvalError.
func ValidateValue(prog *ir.Program, typ *ir.Type, val Value, path string, sp ir.Span) (Value, error) {
	if typ == nil {
		return Value{}, newErr(ErrInvalidInput, sp, "%s: missing expected type", path)
	}
	rt := resolveNamed(prog, typ)
	if rt == nil {
		return Value{}, newErr(ErrInvalidInput, sp, "%s: unresolved type %s", path, typ)
	}
	switch rt.Kind {
	case ir.TypeUnit:
		if val.Kind != ValUnit {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Unit, got %s", path, val.Kind)
		}
		return UnitVal(), nil
	case ir.TypeNever:
		return Value{}, newErr(ErrInvalidInput, sp, "%s: cannot inhabit Never type", path)
	case ir.TypeBool:
		if val.Kind != ValBool {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Bool, got %s", path, val.Kind)
		}
		return val, nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		if val.Kind != ValInt {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected %s, got %s", path, rt.Kind, val.Kind)
		}
		if val.Width != "" && val.Width != rt.Kind {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected %s width, got %s", path, rt.Kind, val.Width)
		}
		if !signedFitsWidth(val.IntVal, rt.Kind) {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: %s value %d out of range", path, rt.Kind, val.IntVal)
		}
		return IntValWithKind(val.IntVal, rt.Kind), nil
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		if val.Kind != ValUInt {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected %s, got %s", path, rt.Kind, val.Kind)
		}
		if val.Width != "" && val.Width != rt.Kind {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected %s width, got %s", path, rt.Kind, val.Width)
		}
		if !unsignedFitsWidth(val.UintVal, rt.Kind) {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: %s value %d out of range", path, rt.Kind, val.UintVal)
		}
		return UIntValWithKind(val.UintVal, rt.Kind), nil
	case ir.TypeFixed:
		if val.Kind != ValFixed {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Fixed<%d>, got %s", path, rt.Scale, val.Kind)
		}
		if val.Scale != rt.Scale {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Fixed scale %d mismatches expected %d", path, val.Scale, rt.Scale)
		}
		if rt.Precision > 0 && !fixedFitsPrecision(val.IntVal, rt.Precision) {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Fixed value %s exceeds precision %d", path, formatFixed(val.IntVal, rt.Scale), rt.Precision)
		}
		rm := rt.Rounding
		if rm == "" {
			rm = ir.RoundHalfEven
		}
		return FixedVal(val.IntVal, rt.Scale, rt.Precision, rm), nil
	case ir.TypeFloat64:
		if prog != nil && !prog.Profile.AllowFloat64 {
			return Value{}, newErr(ErrFloatPolicy, sp, "%s: Float64 rejected without AllowFloat64 profile", path)
		}
		if val.Kind != ValFloat64 {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Float64, got %s", path, val.Kind)
		}
		policy := ir.DefaultFloat64Policy()
		if rt.Float != nil {
			policy = *rt.Float
		}
		f := val.FloatVal
		if math.IsNaN(f) {
			switch policy.NaN {
			case ir.NaNReject:
				return Value{}, newErr(ErrFloatPolicy, sp, "%s: NaN rejected under NaN=reject policy", path)
			case ir.NaNCanonical:
				f = math.Float64frombits(CanonicalNaNBits)
			}
		}
		if math.IsInf(f, 0) && policy.Inf == ir.InfReject {
			return Value{}, newErr(ErrFloatPolicy, sp, "%s: Inf rejected under Inf=reject policy", path)
		}
		return Float64Val(f, policy), nil
	case ir.TypeTimestamp:
		if val.Kind != ValTimestamp {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Timestamp<%s>, got %s", path, rt.Unit, val.Kind)
		}
		if val.TimeUnit != rt.Unit {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Timestamp unit %q mismatches expected %q", path, val.TimeUnit, rt.Unit)
		}
		return val, nil
	case ir.TypeDuration:
		if val.Kind != ValDuration {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Duration<%s>, got %s", path, rt.Unit, val.Kind)
		}
		if val.TimeUnit != rt.Unit {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Duration unit %q mismatches expected %q", path, val.TimeUnit, rt.Unit)
		}
		return val, nil
	case ir.TypeUtf8:
		if val.Kind != ValString {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Utf8, got %s", path, val.Kind)
		}
		if !utf8.ValidString(val.StrVal) {
			return Value{}, newErr(ErrInvalidUTF8, sp, "%s: invalid UTF-8 string", path)
		}
		n := uint64(len(val.StrVal))
		if n < rt.Min || n > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Utf8 byte length %d outside [%d, %d]", path, n, rt.Min, rt.Max)
		}
		return val, nil
	case ir.TypeBytes:
		if val.Kind != ValBytes {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Bytes, got %s", path, val.Kind)
		}
		n := uint64(len(val.BytesVal))
		if n < rt.Min || n > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Bytes length %d outside [%d, %d]", path, n, rt.Min, rt.Max)
		}
		return val.Clone(), nil
	case ir.TypeSeq:
		if val.Kind != ValSeq {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Seq, got %s", path, val.Kind)
		}
		n := uint64(len(val.Elems))
		if n < rt.Min || n > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Seq length %d outside [%d, %d]", path, n, rt.Min, rt.Max)
		}
		norm := make([]Value, len(val.Elems))
		for i, el := range val.Elems {
			nv, err := ValidateValue(prog, rt.Elem, el, fmt.Sprintf("%s[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			norm[i] = nv
		}
		return Value{Kind: ValSeq, Cap: rt.Max, Elems: norm}, nil
	case ir.TypeMap:
		if val.Kind != ValMap {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Map, got %s", path, val.Kind)
		}
		if uint64(len(val.Entries)) > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Map length %d exceeds max %d", path, len(val.Entries), rt.Max)
		}
		norm := Value{Kind: ValMap, Cap: rt.Max}
		for i, ent := range val.Entries {
			nk, err := ValidateValue(prog, rt.Key, ent.Key, fmt.Sprintf("%s.key[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			nv, err := ValidateValue(prog, rt.Elem, ent.Value, fmt.Sprintf("%s.val[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			if _, exists := mapLookupSorted(norm, nk); exists {
				return Value{}, newErr(ErrInvalidInput, sp, "%s: duplicate Map key %s", path, nk.String())
			}
			norm = mapPutSorted(norm, nk, nv)
		}
		return norm, nil
	case ir.TypeSet:
		if val.Kind != ValSet {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Set, got %s", path, val.Kind)
		}
		if uint64(len(val.Elems)) > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Set length %d exceeds max %d", path, len(val.Elems), rt.Max)
		}
		norm := Value{Kind: ValSet, Cap: rt.Max}
		for i, el := range val.Elems {
			ne, err := ValidateValue(prog, rt.Elem, el, fmt.Sprintf("%s[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			if setHasSorted(norm, ne) {
				return Value{}, newErr(ErrInvalidInput, sp, "%s: duplicate Set element %s", path, ne.String())
			}
			norm = setAddSorted(norm, ne)
		}
		return norm, nil
	case ir.TypeQueue:
		if val.Kind != ValQueue {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Queue, got %s", path, val.Kind)
		}
		if uint64(len(val.Elems)) > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Queue length %d exceeds max %d", path, len(val.Elems), rt.Max)
		}
		norm := make([]Value, len(val.Elems))
		for i, el := range val.Elems {
			nv, err := ValidateValue(prog, rt.Elem, el, fmt.Sprintf("%s[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			norm[i] = nv
		}
		return Value{Kind: ValQueue, Cap: rt.Max, Elems: norm}, nil
	case ir.TypePQueue:
		if val.Kind != ValPQueue {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected PQueue, got %s", path, val.Kind)
		}
		if uint64(len(val.PQItems)) > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: PQueue length %d exceeds max %d", path, len(val.PQItems), rt.Max)
		}
		order := rt.Order
		if order == "" {
			order = ir.OrderAsc
		}
		items := make([]PQueueItem, len(val.PQItems))
		var maxSeq uint64
		for i, it := range val.PQItems {
			ne, err := ValidateValue(prog, rt.Elem, it.Elem, fmt.Sprintf("%s[%d].elem", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			item := PQueueItem{Elem: ne, Seq: it.Seq}
			if rt.Priority != nil {
				if !it.HasPriority {
					return Value{}, newErr(ErrInvalidInput, sp, "%s[%d]: PQueue item missing priority", path, i)
				}
				np, err := ValidateValue(prog, rt.Priority, it.Priority, fmt.Sprintf("%s[%d].prio", path, i), sp)
				if err != nil {
					return Value{}, err
				}
				item.Priority = np
				item.HasPriority = true
			}
			if it.Seq > maxSeq {
				maxSeq = it.Seq
			}
			items[i] = item
		}
		nextID := val.PQNextID
		if nextID <= maxSeq {
			nextID = maxSeq + 1
		}
		return Value{Kind: ValPQueue, Cap: rt.Max, PQItems: items, PQOrder: order, PQNextID: nextID}, nil
	case ir.TypeTuple:
		if val.Kind != ValTuple {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Tuple, got %s", path, val.Kind)
		}
		if len(val.Elems) != len(rt.Elems) {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Tuple arity %d mismatches expected %d", path, len(val.Elems), len(rt.Elems))
		}
		norm := make([]Value, len(val.Elems))
		for i, el := range val.Elems {
			nv, err := ValidateValue(prog, rt.Elems[i], el, fmt.Sprintf("%s.%d", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			norm[i] = nv
		}
		return Value{Kind: ValTuple, Elems: norm}, nil
	case ir.TypeRecord:
		if val.Kind != ValRecord {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Record %s, got %s", path, rt.Name, val.Kind)
		}
		if val.TypeName != "" && rt.Name != "" && val.TypeName != rt.Name {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Record type %q mismatches expected %q", path, val.TypeName, rt.Name)
		}
		provided := make(map[string]Value, len(val.Fields))
		for _, f := range val.Fields {
			if _, dup := provided[f.Name]; dup {
				return Value{}, newErr(ErrInvalidInput, sp, "%s: duplicate Record field %q", path, f.Name)
			}
			provided[f.Name] = f.Value
		}
		if len(provided) != len(rt.Fields) {
			// Check for missing or unknown fields with precise error.
			declared := make(map[string]bool, len(rt.Fields))
			for _, df := range rt.Fields {
				declared[df.Name] = true
				if _, ok := provided[df.Name]; !ok {
					return Value{}, newErr(ErrInvalidInput, sp, "%s: missing Record field %q on %s", path, df.Name, rt.Name)
				}
			}
			for name := range provided {
				if !declared[name] {
					return Value{}, newErr(ErrInvalidInput, sp, "%s: unknown Record field %q on %s", path, name, rt.Name)
				}
			}
		}
		norm := make([]NamedValue, len(rt.Fields))
		for i, df := range rt.Fields {
			fv, ok := provided[df.Name]
			if !ok {
				return Value{}, newErr(ErrInvalidInput, sp, "%s: missing Record field %q on %s", path, df.Name, rt.Name)
			}
			nv, err := ValidateValue(prog, df.Type, fv, path+"."+df.Name, sp)
			if err != nil {
				return Value{}, err
			}
			norm[i] = NamedValue{Name: df.Name, Value: nv}
		}
		return Value{Kind: ValRecord, TypeName: rt.Name, Fields: norm}, nil
	case ir.TypeChoice:
		if val.Kind != ValChoice {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Choice %s, got %s", path, rt.Name, val.Kind)
		}
		if val.TypeName != "" && rt.Name != "" && val.TypeName != rt.Name {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Choice type %q mismatches expected %q", path, val.TypeName, rt.Name)
		}
		var matched *ir.VariantDecl
		for i := range rt.Variants {
			v := &rt.Variants[i]
			if val.Variant != "" && v.Name == val.Variant {
				matched = v
				break
			}
			if val.Variant == "" && val.Tag != 0 && v.Tag == val.Tag {
				matched = v
				break
			}
		}
		if matched == nil {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: unknown Choice variant %q (tag %d) for %s", path, val.Variant, val.Tag, rt.Name)
		}
		if val.Tag != 0 && val.Tag != matched.Tag {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Choice variant %s.%s tag %d mismatches declared tag %d", path, rt.Name, matched.Name, val.Tag, matched.Tag)
		}
		if len(val.Fields) != len(matched.Fields) {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Choice variant %s.%s expects %d fields, got %d", path, rt.Name, matched.Name, len(matched.Fields), len(val.Fields))
		}
		provided := make(map[string]Value, len(val.Fields))
		allNamed := true
		allUnnamed := true
		for _, f := range val.Fields {
			if f.Name == "" {
				allNamed = false
			} else {
				allUnnamed = false
				if _, dup := provided[f.Name]; dup {
					return Value{}, newErr(ErrInvalidInput, sp, "%s: duplicate field %q on variant %s.%s", path, f.Name, rt.Name, matched.Name)
				}
				provided[f.Name] = f.Value
			}
		}
		if !allNamed && !allUnnamed {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: choice variant %s.%s cannot mix named and positional fields", path, rt.Name, matched.Name)
		}
		norm := make([]NamedValue, len(matched.Fields))
		if allNamed && len(matched.Fields) > 0 {
			for i, df := range matched.Fields {
				fv, ok := provided[df.Name]
				if !ok {
					return Value{}, newErr(ErrInvalidInput, sp, "%s: missing field %q on variant %s.%s", path, df.Name, rt.Name, matched.Name)
				}
				nv, err := ValidateValue(prog, df.Type, fv, path+"."+matched.Name+"."+df.Name, sp)
				if err != nil {
					return Value{}, err
				}
				norm[i] = NamedValue{Name: df.Name, Value: nv}
			}
		} else {
			for i, df := range matched.Fields {
				nv, err := ValidateValue(prog, df.Type, val.Fields[i].Value, fmt.Sprintf("%s.%s.%s", path, matched.Name, df.Name), sp)
				if err != nil {
					return Value{}, err
				}
				norm[i] = NamedValue{Name: df.Name, Value: nv}
			}
		}
		return Value{Kind: ValChoice, TypeName: rt.Name, Variant: matched.Name, Tag: matched.Tag, Fields: norm}, nil
	case ir.TypeArena:
		if val.Kind != ValArena {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Arena %s, got %s", path, rt.Name, val.Kind)
		}
		if val.TypeName != "" && rt.Name != "" && val.TypeName != rt.Name {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Arena name %q mismatches expected %q", path, val.TypeName, rt.Name)
		}
		if uint64(len(val.Elems)) > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Arena length %d exceeds max %d", path, len(val.Elems), rt.Max)
		}
		norm := make([]Value, len(val.Elems))
		for i, el := range val.Elems {
			nv, err := ValidateValue(prog, rt.Elem, el, fmt.Sprintf("%s[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			norm[i] = nv
		}
		return Value{Kind: ValArena, TypeName: rt.Name, Cap: rt.Max, Elems: norm}, nil
	case ir.TypeRef:
		if val.Kind != ValRef {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Ref<%s>, got %s", path, rt.Name, val.Kind)
		}
		if val.TypeName != "" && rt.Name != "" && val.TypeName != rt.Name {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Ref arena %q mismatches expected %q", path, val.TypeName, rt.Name)
		}
		name := rt.Name
		if name == "" {
			name = val.TypeName
		}
		return RefVal(name, val.RefIndex), nil
	case ir.TypeOption:
		if val.Kind != ValOption {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Option, got %s", path, val.Kind)
		}
		if !val.IsSome {
			return OptionNone(), nil
		}
		if val.Inner == nil {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Option::Some has nil inner value", path)
		}
		nv, err := ValidateValue(prog, rt.Elem, *val.Inner, path+".some", sp)
		if err != nil {
			return Value{}, err
		}
		return OptionSome(nv), nil
	case ir.TypeResult:
		if val.Kind != ValResult {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Result, got %s", path, val.Kind)
		}
		if val.Inner == nil {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Result has nil inner value", path)
		}
		if val.IsOk {
			nv, err := ValidateValue(prog, rt.Elem, *val.Inner, path+".ok", sp)
			if err != nil {
				return Value{}, err
			}
			return ResultOk(nv), nil
		}
		nv, err := ValidateValue(prog, rt.Err, *val.Inner, path+".err", sp)
		if err != nil {
			return Value{}, err
		}
		return ResultErr(nv), nil
	case ir.TypeJsonValue:
		if val.Kind != ValJson || val.Json == nil {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected non-nil JsonValue, got %s", path, val.Kind)
		}
		if val.Json.Kind == ir.JsonMissing {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: JsonValue cannot hold Missing (use JsonPresence)", path)
		}
		var nodes uint64
		if err := validateJsonBounds(val.Json, 1, rt.MaxDepth, &nodes, rt.Max, path, sp); err != nil {
			return Value{}, err
		}
		return Value{Kind: ValJson, Json: canonicalizeJsonVal(val.Json)}, nil
	case ir.TypeJsonPresence:
		if val.Kind != ValJsonPresence {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected JsonPresence, got %s", path, val.Kind)
		}
		switch val.Presence {
		case ir.JsonMissing:
			return JsonPresenceMissing(), nil
		case ir.JsonNull:
			return JsonPresenceNull(), nil
		case ir.JsonBool, ir.JsonNumber, ir.JsonString, ir.JsonArray, ir.JsonObject:
			if val.Inner == nil {
				return Value{}, newErr(ErrInvalidInput, sp, "%s: JsonPresence(%s) missing inner value", path, val.Presence)
			}
			nv, err := ValidateValue(prog, rt.Elem, *val.Inner, path+".value", sp)
			if err != nil {
				return Value{}, err
			}
			return JsonPresenceValue(val.Presence, nv), nil
		default:
			return Value{}, newErr(ErrInvalidInput, sp, "%s: invalid JsonPresence state %q", path, val.Presence)
		}
	case ir.TypeClosure:
		if val.Kind != ValClosure || val.Closure == nil {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Closure, got %s", path, val.Kind)
		}
		if rt.Once != val.Closure.Once {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Closure Once=%v mismatches expected %v", path, val.Closure.Once, rt.Once)
		}
		if rt.ClosureTag != "" && val.Closure.Tag != rt.ClosureTag {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Closure tag %q mismatches expected %q", path, val.Closure.Tag, rt.ClosureTag)
		}
		return val, nil
	case ir.TypeTicket:
		if val.Kind != ValTicket {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Ticket, got %s", path, val.Kind)
		}
		if rt.EffectName != "" && val.EffectName != "" && val.EffectName != rt.EffectName {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Ticket effect %q mismatches expected %q", path, val.EffectName, rt.EffectName)
		}
		return val, nil
	case ir.TypeActorRef:
		if val.Kind != ValActorRef {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected ActorRef, got %s", path, val.Kind)
		}
		if rt.Name != "" && val.ActorName != "" && val.ActorName != rt.Name {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: ActorRef %q mismatches expected %q", path, val.ActorName, rt.Name)
		}
		return val, nil
	case ir.TypeContinuation:
		if val.Kind != ValContinuation {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Continuation, got %s", path, val.Kind)
		}
		return val, nil
	case ir.TypeChannel:
		if val.Kind != ValChannel {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Channel, got %s", path, val.Kind)
		}
		return val, nil
	case ir.TypeHostHandle:
		if val.Kind != ValHostHandle {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected HostHandle, got %s", path, val.Kind)
		}
		if rt.Name != "" && val.HandleKind != "" && val.HandleKind != rt.Name {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: HostHandle kind %q mismatches expected %q", path, val.HandleKind, rt.Name)
		}
		return val, nil
	case ir.TypeMillionID:
		if val.Kind != ValMillionID {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected MillionID, got %s", path, val.Kind)
		}
		if val.UintVal >= uint64(million8cat.Count) {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: MillionID %d out of range [0, %d]", path, val.UintVal, million8cat.MaxID)
		}
		return MillionIDVal(uint32(val.UintVal)), nil
	case ir.TypeMillion8:
		if val.Kind != ValMillion8 {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected Million8, got %s", path, val.Kind)
		}
		wantSchema := rt.Name
		if wantSchema == "" {
			wantSchema = million8cat.SchemaRaw
		}
		if _, ok := million8cat.LookupSchema(wantSchema); !ok {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: unknown Million8 schema %q", path, wantSchema)
		}
		if val.Million8Schema != "" && val.Million8Schema != wantSchema {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: Million8 schema %q mismatches expected %q", path, val.Million8Schema, wantSchema)
		}
		if len(val.Million8IDs) != million8cat.Lanes {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Million8 requires %d lanes, got %d", path, million8cat.Lanes, len(val.Million8IDs))
		}
		var ids [million8cat.Lanes]uint32
		var w million8cat.Word
		for i, id := range val.Million8IDs {
			mid := million8cat.ID(id)
			if !mid.Valid() {
				return Value{}, newErr(ErrBoundsViolation, sp, "%s: Million8 lane %d ID %d out of range [0, %d]", path, i, id, million8cat.MaxID)
			}
			ids[i] = id
			w[i] = mid
		}
		if err := w.Validate(); err != nil {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: %v", path, err)
		}
		return Million8Val(wantSchema, ids), nil
	case ir.TypeBandBin:
		if val.Kind != ValBandBin {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected BandBin, got %s", path, val.Kind)
		}
		if val.UintVal >= 100 {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: BandBin %d out of range [0, 99]", path, val.UintVal)
		}
		return BandBinVal(uint32(val.UintVal)), nil
	case ir.TypeLevelCode:
		if val.Kind != ValLevelCode {
			return Value{}, newErr(ErrInvalidInput, sp, "%s: expected LevelCode, got %s", path, val.Kind)
		}
		if val.UintVal >= uint64(million8cat.Count) {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: LevelCode %d out of range [0, %d]", path, val.UintVal, million8cat.MaxID)
		}
		return LevelCodeVal(uint32(val.UintVal)), nil
	case ir.TypeNamed:
		// Opaque named type: accept matching nominal record/value.
		return val, nil
	case ir.TypeVar:
		return val, nil
	default:
		return Value{}, newErr(ErrInvalidInput, sp, "%s: unsupported type kind %s", path, rt.Kind)
	}
}

func signedFitsWidth(v int64, k ir.TypeKind) bool {
	switch k {
	case ir.TypeInt8:
		return v >= math.MinInt8 && v <= math.MaxInt8
	case ir.TypeInt16:
		return v >= math.MinInt16 && v <= math.MaxInt16
	case ir.TypeInt32:
		return v >= math.MinInt32 && v <= math.MaxInt32
	case ir.TypeInt64:
		return true
	default:
		return false
	}
}

func unsignedFitsWidth(v uint64, k ir.TypeKind) bool {
	switch k {
	case ir.TypeUInt8:
		return v <= math.MaxUint8
	case ir.TypeUInt16:
		return v <= math.MaxUint16
	case ir.TypeUInt32:
		return v <= math.MaxUint32
	case ir.TypeUInt64:
		return true
	default:
		return false
	}
}

func fixedFitsPrecision(v int64, precision uint8) bool {
	if precision == 0 || precision >= 19 {
		return true
	}
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(precision)), nil)
	absV := new(big.Int).Abs(big.NewInt(v))
	return absV.Cmp(limit) < 0
}

func validateJsonBounds(j *JsonVal, depth, maxDepth uint64, nodes *uint64, maxNodes uint64, path string, sp ir.Span) error {
	if j == nil {
		return newErr(ErrJsonInvalid, sp, "%s: nil JSON node", path)
	}
	if maxDepth > 0 && depth > maxDepth {
		return newErr(ErrBoundsViolation, sp, "%s: JSON depth %d exceeds MaxDepth %d", path, depth, maxDepth)
	}
	*nodes++
	if maxNodes > 0 && *nodes > maxNodes {
		return newErr(ErrBoundsViolation, sp, "%s: JSON node count %d exceeds Max %d", path, *nodes, maxNodes)
	}
	switch j.Kind {
	case ir.JsonNull, ir.JsonBool:
		return nil
	case ir.JsonNumber:
		if j.Number == "" {
			return newErr(ErrJsonInvalid, sp, "%s: empty JSON number", path)
		}
		if _, err := strconv.ParseFloat(j.Number, 64); err != nil {
			return newErr(ErrJsonInvalid, sp, "%s: invalid JSON number %q", path, j.Number)
		}
		return nil
	case ir.JsonString:
		if !utf8.ValidString(j.Str) {
			return newErr(ErrInvalidUTF8, sp, "%s: invalid UTF-8 in JSON string", path)
		}
		return nil
	case ir.JsonArray:
		for i, el := range j.Array {
			if err := validateJsonBounds(el, depth+1, maxDepth, nodes, maxNodes, fmt.Sprintf("%s[%d]", path, i), sp); err != nil {
				return err
			}
		}
		return nil
	case ir.JsonObject:
		seen := make(map[string]bool, len(j.Object))
		for _, f := range j.Object {
			if !utf8.ValidString(f.Key) {
				return newErr(ErrInvalidUTF8, sp, "%s: invalid UTF-8 in JSON object key", path)
			}
			if seen[f.Key] {
				return newErr(ErrJsonInvalid, sp, "%s: duplicate JSON object key %q", path, f.Key)
			}
			seen[f.Key] = true
			if err := validateJsonBounds(f.Value, depth+1, maxDepth, nodes, maxNodes, path+"."+f.Key, sp); err != nil {
				return err
			}
		}
		return nil
	default:
		return newErr(ErrJsonInvalid, sp, "%s: invalid JSON kind %q", path, j.Kind)
	}
}

func canonicalizeJsonVal(j *JsonVal) *JsonVal {
	if j == nil {
		return nil
	}
	out := &JsonVal{
		Kind:   j.Kind,
		Bool:   j.Bool,
		Number: j.Number,
		Str:    j.Str,
	}
	if j.Kind == ir.JsonArray {
		out.Array = make([]*JsonVal, len(j.Array))
		for i, e := range j.Array {
			out.Array[i] = canonicalizeJsonVal(e)
		}
	}
	if j.Kind == ir.JsonObject {
		out.Object = make([]JsonField, len(j.Object))
		for i, f := range j.Object {
			out.Object[i] = JsonField{Key: f.Key, Value: canonicalizeJsonVal(f.Value)}
		}
		sort.Slice(out.Object, func(i, j int) bool { return out.Object[i].Key < out.Object[j].Key })
	}
	return out
}

// --- Sorted Map / Set Internal Helpers ---

func mapLookupSorted(m Value, key Value) (int, bool) {
	idx := sort.Search(len(m.Entries), func(i int) bool {
		c, err := CompareValue(m.Entries[i].Key, key)
		return err == nil && c >= 0
	})
	if idx < len(m.Entries) {
		if c, err := CompareValue(m.Entries[idx].Key, key); err == nil && c == 0 {
			return idx, true
		}
	}
	return idx, false
}

func mapPutSorted(m Value, key, val Value) Value {
	out := Value{Kind: ValMap, Cap: m.Cap}
	idx, found := mapLookupSorted(m, key)
	if found {
		out.Entries = make([]MapEntry, len(m.Entries))
		for i, e := range m.Entries {
			out.Entries[i] = MapEntry{Key: e.Key.Clone(), Value: e.Value.Clone()}
		}
		out.Entries[idx].Value = val.Clone()
		return out
	}
	out.Entries = make([]MapEntry, 0, len(m.Entries)+1)
	for i := 0; i < idx; i++ {
		out.Entries = append(out.Entries, MapEntry{Key: m.Entries[i].Key.Clone(), Value: m.Entries[i].Value.Clone()})
	}
	out.Entries = append(out.Entries, MapEntry{Key: key.Clone(), Value: val.Clone()})
	for i := idx; i < len(m.Entries); i++ {
		out.Entries = append(out.Entries, MapEntry{Key: m.Entries[i].Key.Clone(), Value: m.Entries[i].Value.Clone()})
	}
	return out
}

func mapDeleteSorted(m Value, key Value) Value {
	idx, found := mapLookupSorted(m, key)
	if !found {
		return m.Clone()
	}
	out := Value{Kind: ValMap, Cap: m.Cap, Entries: make([]MapEntry, 0, len(m.Entries)-1)}
	for i, e := range m.Entries {
		if i == idx {
			continue
		}
		out.Entries = append(out.Entries, MapEntry{Key: e.Key.Clone(), Value: e.Value.Clone()})
	}
	return out
}

func setLookupSorted(s Value, elem Value) (int, bool) {
	idx := sort.Search(len(s.Elems), func(i int) bool {
		c, err := CompareValue(s.Elems[i], elem)
		return err == nil && c >= 0
	})
	if idx < len(s.Elems) {
		if c, err := CompareValue(s.Elems[idx], elem); err == nil && c == 0 {
			return idx, true
		}
	}
	return idx, false
}

func setHasSorted(s Value, elem Value) bool {
	_, found := setLookupSorted(s, elem)
	return found
}

func setAddSorted(s Value, elem Value) Value {
	idx, found := setLookupSorted(s, elem)
	if found {
		return s.Clone()
	}
	out := Value{Kind: ValSet, Cap: s.Cap, Elems: make([]Value, 0, len(s.Elems)+1)}
	for i := 0; i < idx; i++ {
		out.Elems = append(out.Elems, s.Elems[i].Clone())
	}
	out.Elems = append(out.Elems, elem.Clone())
	for i := idx; i < len(s.Elems); i++ {
		out.Elems = append(out.Elems, s.Elems[i].Clone())
	}
	return out
}

func setRemoveSorted(s Value, elem Value) Value {
	idx, found := setLookupSorted(s, elem)
	if !found {
		return s.Clone()
	}
	out := Value{Kind: ValSet, Cap: s.Cap, Elems: make([]Value, 0, len(s.Elems)-1)}
	for i, e := range s.Elems {
		if i == idx {
			continue
		}
		out.Elems = append(out.Elems, e.Clone())
	}
	return out
}

// makeErrorValue constructs a valid runtime value matching errType for Result<T, E> fallible ops.
func makeErrorValue(prog *ir.Program, errType *ir.Type, code ErrCode, msg string) Value {
	rt := resolveNamed(prog, errType)
	if rt == nil {
		return UnitVal()
	}
	switch rt.Kind {
	case ir.TypeUnit:
		return UnitVal()
	case ir.TypeUtf8:
		s := fmt.Sprintf("%s: %s", code, msg)
		if rt.Max > 0 && uint64(len(s)) > rt.Max {
			// Truncate cleanly on UTF-8 rune boundary.
			s = truncateUTF8Bytes(s, int(rt.Max))
		}
		if uint64(len(s)) < rt.Min {
			s += strings.Repeat(" ", int(rt.Min)-len(s))
		}
		return StringVal(s)
	case ir.TypeBytes:
		b := []byte(fmt.Sprintf("%s: %s", code, msg))
		if rt.Max > 0 && uint64(len(b)) > rt.Max {
			b = b[:rt.Max]
		}
		return BytesVal(b)
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return IntValWithKind(-1, rt.Kind)
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return UIntValWithKind(1, rt.Kind)
	case ir.TypeBool:
		return BoolVal(false)
	case ir.TypeChoice:
		if len(rt.Variants) > 0 {
			v := rt.Variants[0]
			fields := make([]NamedValue, len(v.Fields))
			for i, f := range v.Fields {
				fields[i] = NamedValue{Name: f.Name, Value: makeErrorValue(prog, f.Type, code, msg)}
			}
			return ChoiceVal(rt.Name, v.Name, v.Tag, fields...)
		}
		return UnitVal()
	case ir.TypeRecord:
		fields := make([]NamedValue, len(rt.Fields))
		for i, f := range rt.Fields {
			fields[i] = NamedValue{Name: f.Name, Value: makeErrorValue(prog, f.Type, code, msg)}
		}
		return RecordVal(rt.Name, fields...)
	default:
		return UnitVal()
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return s[:n]
}
