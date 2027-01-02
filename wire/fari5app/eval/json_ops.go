package eval

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// --- Typed JSON Ops & Literals ---

func (ev *evalSession) evalJsonLit(env *envFrame, e *ir.Expr) (Value, error) {
	outRT := resolveNamed(ev.prog, e.Type)
	isPresence := outRT != nil && outRT.Kind == ir.TypeJsonPresence

	switch e.JsonKind {
	case ir.JsonMissing:
		return JsonPresenceMissing(), nil
	case ir.JsonNull:
		if isPresence {
			return JsonPresenceNull(), nil
		}
		return JsonValOf(&JsonVal{Kind: ir.JsonNull}), nil
	case ir.JsonBool:
		v := e.BoolVal
		if e.Value != nil {
			evVal, err := ev.evalExpr(env, e.Value)
			if err != nil {
				return Value{}, err
			}
			v = evVal.BoolVal
		}
		if isPresence {
			return JsonPresenceValue(ir.JsonBool, BoolVal(v)), nil
		}
		return JsonValOf(&JsonVal{Kind: ir.JsonBool, Bool: v}), nil
	case ir.JsonNumber:
		var numStr string
		var inner Value
		if e.Value != nil {
			evVal, err := ev.evalExpr(env, e.Value)
			if err != nil {
				return Value{}, err
			}
			inner = evVal
			switch evVal.Kind {
			case ValInt:
				numStr = strconv.FormatInt(evVal.IntVal, 10)
			case ValUInt:
				numStr = strconv.FormatUint(evVal.UintVal, 10)
			case ValFixed:
				numStr = formatFixed(evVal.IntVal, evVal.Scale)
			case ValFloat64:
				if math.IsNaN(evVal.FloatVal) || math.IsInf(evVal.FloatVal, 0) {
					return Value{}, newErr(ErrJsonInvalid, e.Span, "non-finite Float64 cannot be represented in JSON")
				}
				numStr = strconv.FormatFloat(evVal.FloatVal, 'g', -1, 64)
			default:
				return Value{}, newErr(ErrTypeMismatch, e.Span, "json number literal got %s", evVal.Kind)
			}
		} else if e.StrVal != "" {
			numStr = e.StrVal
			inner = StringVal(numStr)
		} else {
			numStr = strconv.FormatInt(e.IntVal, 10)
			inner = Int64Val(e.IntVal)
		}
		if isPresence {
			if outRT.Elem != nil && resolveNamed(ev.prog, outRT.Elem).Kind == ir.TypeJsonValue {
				return JsonPresenceValue(ir.JsonNumber, JsonValOf(&JsonVal{Kind: ir.JsonNumber, Number: numStr})), nil
			}
			return JsonPresenceValue(ir.JsonNumber, inner), nil
		}
		return JsonValOf(&JsonVal{Kind: ir.JsonNumber, Number: numStr}), nil
	case ir.JsonString:
		s := e.StrVal
		if e.Value != nil {
			evVal, err := ev.evalExpr(env, e.Value)
			if err != nil {
				return Value{}, err
			}
			s = evVal.StrVal
		}
		if isPresence {
			if outRT.Elem != nil && resolveNamed(ev.prog, outRT.Elem).Kind == ir.TypeJsonValue {
				return JsonPresenceValue(ir.JsonString, JsonValOf(&JsonVal{Kind: ir.JsonString, Str: s})), nil
			}
			return JsonPresenceValue(ir.JsonString, StringVal(s)), nil
		}
		return JsonValOf(&JsonVal{Kind: ir.JsonString, Str: s}), nil
	case ir.JsonArray:
		arr := make([]*JsonVal, len(e.Args))
		for i, a := range e.Args {
			av, err := ev.evalExpr(env, a)
			if err != nil {
				return Value{}, err
			}
			jv, err := valueToJsonValTyped(ev.prog, a.Type, av, a.Span)
			if err != nil {
				return Value{}, err
			}
			arr[i] = jv
		}
		res := &JsonVal{Kind: ir.JsonArray, Array: arr}
		if isPresence {
			return JsonPresenceValue(ir.JsonArray, JsonValOf(res)), nil
		}
		return JsonValOf(res), nil
	case ir.JsonObject:
		fields := make([]JsonField, len(e.Fields))
		for i, f := range e.Fields {
			fv, err := ev.evalExpr(env, f.Value)
			if err != nil {
				return Value{}, err
			}
			jv, err := valueToJsonValTyped(ev.prog, f.Value.Type, fv, f.Span)
			if err != nil {
				return Value{}, err
			}
			fields[i] = JsonField{Key: f.Name, Value: jv}
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
		res := &JsonVal{Kind: ir.JsonObject, Object: fields}
		if isPresence {
			return JsonPresenceValue(ir.JsonObject, JsonValOf(res)), nil
		}
		return JsonValOf(res), nil
	default:
		return Value{}, newErr(ErrJsonInvalid, e.Span, "unknown json literal kind %q", e.JsonKind)
	}
}

func (ev *evalSession) evalJsonOp(env *envFrame, e *ir.Expr) (Value, error) {
	if err := ev.budget.chargeSteps("json_"+string(e.JsonOp), 1, e.Span); err != nil {
		return Value{}, err
	}
	ops, err := ev.collectDataOperands(env, e)
	if err != nil {
		return Value{}, err
	}
	outRT := resolveNamed(ev.prog, e.Type)

	switch e.JsonOp {
	case ir.JsonEncode:
		var errT *ir.Type
		var okRT *ir.Type
		if outRT != nil && outRT.Kind == ir.TypeResult {
			okRT = resolveNamed(ev.prog, outRT.Elem)
			errT = outRT.Err
		}
		var inType *ir.Type
		switch {
		case e.Target != nil:
			inType = e.Target.Type
		case e.Value != nil:
			inType = e.Value.Type
		case len(e.Args) > 0 && e.Args[0] != nil:
			inType = e.Args[0].Type
		}
		jv, err := valueToJsonValTyped(ev.prog, inType, ops[0], e.Span)
		if err != nil {
			if outRT != nil && outRT.Kind == ir.TypeResult {
				return ResultErr(makeErrorValue(ev.prog, errT, ErrJsonInvalid, err.Error())), nil
			}
			return Value{}, err
		}
		var buf bytes.Buffer
		if err := writeCanonicalJson(&buf, jv); err != nil {
			return ResultErr(makeErrorValue(ev.prog, errT, ErrJsonInvalid, err.Error())), nil
		}
		raw := buf.Bytes()
		maxBytes := uint64(4096)
		if okRT != nil && okRT.Max > 0 {
			maxBytes = okRT.Max
		}
		if e.Capacity > 0 && e.Capacity < maxBytes {
			maxBytes = e.Capacity
		}
		if uint64(len(raw)) > maxBytes {
			return ResultErr(makeErrorValue(ev.prog, errT, ErrBoundsViolation, "json_encode exceeds output capacity")), nil
		}
		if err := ev.budget.chargeAlloc(uint64(len(raw))+16, e.Span); err != nil {
			return Value{}, err
		}
		if okRT != nil && okRT.Kind == ir.TypeBytes {
			return ResultOk(BytesVal(raw)), nil
		}
		return ResultOk(StringVal(string(raw))), nil

	case ir.JsonDecode:
		if outRT == nil || outRT.Kind != ir.TypeResult {
			return Value{}, newErr(ErrTypeMismatch, e.Span, "json_decode requires Result<T,E>")
		}
		var jv *JsonVal
		switch ops[0].Kind {
		case ValString:
			parsed, err := parseStrictJson([]byte(ops[0].StrVal), e.Span)
			if err != nil {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrJsonInvalid, err.Error())), nil
			}
			jv = parsed
		case ValBytes:
			parsed, err := parseStrictJson(ops[0].BytesVal, e.Span)
			if err != nil {
				return ResultErr(makeErrorValue(ev.prog, outRT.Err, ErrJsonInvalid, err.Error())), nil
			}
			jv = parsed
		case ValJson:
			jv = ops[0].Json
		default:
			return Value{}, newErr(ErrTypeMismatch, e.Span, "json_decode unsupported input %s", ops[0].Kind)
		}
		decoded, err := jsonValToTypedValue(ev.prog, outRT.Elem, jv, "json_decode", e.Span)
		if err != nil {
			code, _ := ErrCodeOf(err)
			if code == "" {
				code = ErrJsonInvalid
			}
			return ResultErr(makeErrorValue(ev.prog, outRT.Err, code, err.Error())), nil
		}
		if err := ev.budget.chargeAlloc(decoded.ApproxBytes(), e.Span); err != nil {
			return Value{}, err
		}
		return ResultOk(decoded), nil

	case ir.JsonPresenceOf, ir.JsonGetField:
		fieldName := e.Field
		if fieldName == "" && len(ops) == 2 {
			fieldName = ops[1].StrVal
		}
		target := ops[0].Json
		if target == nil || target.Kind != ir.JsonObject {
			if outRT != nil && outRT.Kind == ir.TypeOption {
				return OptionNone(), nil
			}
			if outRT != nil && outRT.Kind == ir.TypeJsonValue {
				return JsonValOf(&JsonVal{Kind: ir.JsonNull}), nil
			}
			return JsonPresenceMissing(), nil
		}
		var found *JsonVal
		for _, f := range target.Object {
			if f.Key == fieldName {
				found = f.Value
				break
			}
		}
		if found == nil {
			if outRT != nil && outRT.Kind == ir.TypeOption {
				return OptionNone(), nil
			}
			if outRT != nil && outRT.Kind == ir.TypeJsonValue {
				return JsonValOf(&JsonVal{Kind: ir.JsonNull}), nil
			}
			return JsonPresenceMissing(), nil
		}
		if found.Kind == ir.JsonNull {
			if outRT != nil && outRT.Kind == ir.TypeOption {
				return OptionNone(), nil
			}
			if outRT != nil && outRT.Kind == ir.TypeJsonValue {
				return JsonValOf(&JsonVal{Kind: ir.JsonNull}), nil
			}
			return JsonPresenceNull(), nil
		}
		if outRT != nil && outRT.Kind == ir.TypeJsonValue {
			return JsonValOf(found), nil
		}
		if outRT != nil && outRT.Kind == ir.TypeOption {
			tv, err := jsonValToTypedValue(ev.prog, outRT.Elem, found, "json_get_field."+fieldName, e.Span)
			if err != nil {
				return OptionNone(), nil
			}
			return OptionSome(tv), nil
		}
		// JsonPresence<T>
		var inner Value
		if outRT != nil && outRT.Kind == ir.TypeJsonPresence && outRT.Elem != nil {
			tv, err := jsonValToTypedValue(ev.prog, outRT.Elem, found, "json_presence."+fieldName, e.Span)
			if err != nil {
				return Value{}, err
			}
			inner = tv
		} else {
			inner = JsonValOf(found)
		}
		return JsonPresenceValue(found.Kind, inner), nil
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "unknown json op %q", e.JsonOp)
	}
}

func valueToJsonVal(prog *ir.Program, v Value, sp ir.Span) (*JsonVal, error) {
	return valueToJsonValTyped(prog, nil, v, sp)
}

func valueToJsonValTyped(prog *ir.Program, typ *ir.Type, v Value, sp ir.Span) (*JsonVal, error) {
	var rt *ir.Type
	if typ != nil {
		rt = resolveNamed(prog, typ)
	}
	switch v.Kind {
	case ValUnit:
		return &JsonVal{Kind: ir.JsonNull}, nil
	case ValBool:
		return &JsonVal{Kind: ir.JsonBool, Bool: v.BoolVal}, nil
	case ValInt:
		return &JsonVal{Kind: ir.JsonNumber, Number: strconv.FormatInt(v.IntVal, 10)}, nil
	case ValUInt:
		return &JsonVal{Kind: ir.JsonNumber, Number: strconv.FormatUint(v.UintVal, 10)}, nil
	case ValFixed:
		return &JsonVal{Kind: ir.JsonNumber, Number: formatFixed(v.IntVal, v.Scale)}, nil
	case ValFloat64:
		if math.IsNaN(v.FloatVal) || math.IsInf(v.FloatVal, 0) {
			return nil, newErr(ErrJsonInvalid, sp, "cannot JSON-encode non-finite Float64")
		}
		return &JsonVal{Kind: ir.JsonNumber, Number: strconv.FormatFloat(v.FloatVal, 'g', -1, 64)}, nil
	case ValTimestamp, ValDuration:
		return &JsonVal{Kind: ir.JsonNumber, Number: strconv.FormatInt(v.IntVal, 10)}, nil
	case ValString:
		return &JsonVal{Kind: ir.JsonString, Str: v.StrVal}, nil
	case ValBytes:
		return &JsonVal{Kind: ir.JsonString, Str: hex.EncodeToString(v.BytesVal)}, nil
	case ValMillionID, ValMillion8, ValBandBin, ValLevelCode:
		return nil, newErr(ErrJsonInvalid, sp, "cannot JSON-encode %s: Million8 types are not JSON-serializable", v.Kind)
	case ValSeq, ValSet, ValQueue, ValTuple:
		arr := make([]*JsonVal, len(v.Elems))
		for i, el := range v.Elems {
			var elT *ir.Type
			if rt != nil {
				if v.Kind == ValTuple && rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
					elT = rt.Elems[i]
				} else if rt.Kind == ir.TypeSeq || rt.Kind == ir.TypeSet || rt.Kind == ir.TypeQueue {
					elT = rt.Elem
				}
			}
			jv, err := valueToJsonValTyped(prog, elT, el, sp)
			if err != nil {
				return nil, err
			}
			arr[i] = jv
		}
		return &JsonVal{Kind: ir.JsonArray, Array: arr}, nil
	case ValMap:
		var valT *ir.Type
		if rt != nil && rt.Kind == ir.TypeMap {
			valT = rt.Elem
		}
		fields := make([]JsonField, len(v.Entries))
		for i, ent := range v.Entries {
			kStr := ent.Key.StrVal
			if ent.Key.Kind != ValString {
				kStr = ent.Key.String()
			}
			jv, err := valueToJsonValTyped(prog, valT, ent.Value, sp)
			if err != nil {
				return nil, err
			}
			fields[i] = JsonField{Key: kStr, Value: jv}
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
		return &JsonVal{Kind: ir.JsonObject, Object: fields}, nil
	case ValRecord:
		// Respect FieldDecl.JsonName and OmitIfMissing when record declaration is known.
		var recT *ir.Type
		if rt != nil && rt.Kind == ir.TypeRecord {
			recT = rt
		} else if prog != nil && v.TypeName != "" {
			if td := prog.LookupType(v.TypeName); td != nil {
				recT = resolveNamed(prog, td.Body)
			}
		}
		fieldDecls := make(map[string]ir.FieldDecl)
		if recT != nil && recT.Kind == ir.TypeRecord {
			for _, df := range recT.Fields {
				fieldDecls[df.Name] = df
			}
		}
		fields := make([]JsonField, 0, len(v.Fields))
		for _, f := range v.Fields {
			decl := fieldDecls[f.Name]
			if f.Value.Kind == ValJsonPresence && f.Value.Presence == ir.JsonMissing {
				continue
			}
			if decl.OmitIfMissing && f.Value.Kind == ValOption && !f.Value.IsSome {
				continue
			}
			jName := f.Name
			if decl.JsonName != "" {
				jName = decl.JsonName
			}
			jv, err := valueToJsonValTyped(prog, decl.Type, f.Value, sp)
			if err != nil {
				return nil, err
			}
			fields = append(fields, JsonField{Key: jName, Value: jv})
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
		return &JsonVal{Kind: ir.JsonObject, Object: fields}, nil
	case ValChoice:
		var chT *ir.Type
		if rt != nil && rt.Kind == ir.TypeChoice {
			chT = rt
		} else if prog != nil && v.TypeName != "" {
			if td := prog.LookupType(v.TypeName); td != nil {
				chT = resolveNamed(prog, td.Body)
			}
		}
		var matched *ir.VariantDecl
		if chT != nil && chT.Kind == ir.TypeChoice {
			for i := range chT.Variants {
				if chT.Variants[i].Name == v.Variant {
					matched = &chT.Variants[i]
					break
				}
			}
		}
		if chT != nil && chT.JSONString {
			return &JsonVal{Kind: ir.JsonString, Str: v.Variant}, nil
		}
		fieldDecls := make(map[string]ir.FieldDecl)
		if matched != nil {
			for _, df := range matched.Fields {
				fieldDecls[df.Name] = df
			}
		}
		fields := make([]JsonField, 0, len(v.Fields)+1)
		fields = append(fields, JsonField{Key: "variant", Value: &JsonVal{Kind: ir.JsonString, Str: v.Variant}})
		for _, f := range v.Fields {
			decl := fieldDecls[f.Name]
			if f.Value.Kind == ValJsonPresence && f.Value.Presence == ir.JsonMissing {
				continue
			}
			if decl.OmitIfMissing && f.Value.Kind == ValOption && !f.Value.IsSome {
				continue
			}
			jName := f.Name
			if decl.JsonName != "" {
				jName = decl.JsonName
			}
			if jName == "variant" {
				return nil, newErr(ErrJsonInvalid, sp, "Choice variant %s field %q collides with discriminator \"variant\"", v.Variant, f.Name)
			}
			jv, err := valueToJsonValTyped(prog, decl.Type, f.Value, sp)
			if err != nil {
				return nil, err
			}
			fields = append(fields, JsonField{Key: jName, Value: jv})
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
		return &JsonVal{Kind: ir.JsonObject, Object: fields}, nil
	case ValOption:
		if !v.IsSome {
			return &JsonVal{Kind: ir.JsonNull}, nil
		}
		var elemT *ir.Type
		if rt != nil && rt.Kind == ir.TypeOption {
			elemT = rt.Elem
		}
		return valueToJsonValTyped(prog, elemT, *v.Inner, sp)
	case ValResult:
		var elemT, errT *ir.Type
		if rt != nil && rt.Kind == ir.TypeResult {
			elemT = rt.Elem
			errT = rt.Err
		}
		if v.IsOk {
			inner, err := valueToJsonValTyped(prog, elemT, *v.Inner, sp)
			if err != nil {
				return nil, err
			}
			return &JsonVal{Kind: ir.JsonObject, Object: []JsonField{{Key: "ok", Value: inner}}}, nil
		}
		inner, err := valueToJsonValTyped(prog, errT, *v.Inner, sp)
		if err != nil {
			return nil, err
		}
		return &JsonVal{Kind: ir.JsonObject, Object: []JsonField{{Key: "err", Value: inner}}}, nil
	case ValJson:
		return canonicalizeJsonVal(v.Json), nil
	case ValJsonPresence:
		if v.Presence == ir.JsonMissing || v.Presence == ir.JsonNull {
			return &JsonVal{Kind: ir.JsonNull}, nil
		}
		var elemT *ir.Type
		if rt != nil && rt.Kind == ir.TypeJsonPresence {
			elemT = rt.Elem
		}
		return valueToJsonValTyped(prog, elemT, *v.Inner, sp)
	case ValRef:
		return &JsonVal{Kind: ir.JsonNumber, Number: strconv.FormatUint(v.RefIndex, 10)}, nil
	default:
		return nil, newErr(ErrJsonInvalid, sp, "value kind %s is not JSON-serializable", v.Kind)
	}
}

func writeCanonicalJson(buf *bytes.Buffer, j *JsonVal) error {
	if j == nil || j.Kind == ir.JsonNull || j.Kind == ir.JsonMissing {
		buf.WriteString("null")
		return nil
	}
	switch j.Kind {
	case ir.JsonBool:
		if j.Bool {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case ir.JsonNumber:
		buf.WriteString(j.Number)
	case ir.JsonString:
		writeJsonString(buf, j.Str)
	case ir.JsonArray:
		buf.WriteByte('[')
		for i, el := range j.Array {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJson(buf, el); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case ir.JsonObject:
		sorted := make([]JsonField, len(j.Object))
		copy(sorted, j.Object)
		sort.Slice(sorted, func(i, k int) bool { return sorted[i].Key < sorted[k].Key })
		buf.WriteByte('{')
		for i, f := range sorted {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJsonString(buf, f.Key)
			buf.WriteByte(':')
			if err := writeCanonicalJson(buf, f.Value); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unknown json kind %q", j.Kind)
	}
	return nil
}

func writeJsonString(buf *bytes.Buffer, s string) {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := tmp.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	buf.Write(b)
}

// jsonUnpairedSurrogate reports whether raw escapes half of a UTF-16 pair. No Unicode
// text can hold one, and encoding/json would silently replace it.
func jsonUnpairedSurrogate(raw []byte) bool {
	unit := func(i int) uint64 {
		if i+6 > len(raw) || raw[i] != '\\' || raw[i+1] != 'u' {
			return 0
		}
		v, _ := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		return v
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		switch u := unit(i); {
		case u >= 0xD800 && u <= 0xDBFF:
			if lo := unit(i + 6); lo < 0xDC00 || lo > 0xDFFF {
				return true
			}
			i += 11
		case u >= 0xDC00 && u <= 0xDFFF:
			return true
		default:
			i++
		}
	}
	return false
}

func parseStrictJson(raw []byte, sp ir.Span) (*JsonVal, error) {
	if !utf8.Valid(raw) {
		return nil, newErr(ErrInvalidUTF8, sp, "JSON input is not valid UTF-8")
	}
	if jsonUnpairedSurrogate(raw) {
		return nil, newErr(ErrJsonInvalid, sp, "JSON input escapes an unpaired surrogate")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	jv, err := decodeNextJsonToken(dec, sp)
	if err != nil {
		return nil, err
	}
	// Reject trailing tokens after top-level JSON value.
	if _, err := dec.Token(); err != io.EOF {
		return nil, newErr(ErrJsonInvalid, sp, "unexpected trailing content after JSON value")
	}
	return jv, nil
}

func decodeNextJsonToken(dec *json.Decoder, sp ir.Span) (*JsonVal, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, newErr(ErrJsonInvalid, sp, "malformed JSON: %v", err)
	}
	return decodeFromToken(dec, tok, sp)
}

func decodeFromToken(dec *json.Decoder, tok json.Token, sp ir.Span) (*JsonVal, error) {
	switch t := tok.(type) {
	case nil:
		return &JsonVal{Kind: ir.JsonNull}, nil
	case bool:
		return &JsonVal{Kind: ir.JsonBool, Bool: t}, nil
	case json.Number:
		return &JsonVal{Kind: ir.JsonNumber, Number: t.String()}, nil
	case string:
		return &JsonVal{Kind: ir.JsonString, Str: t}, nil
	case json.Delim:
		switch t {
		case '[':
			var arr []*JsonVal
			for dec.More() {
				el, err := decodeNextJsonToken(dec, sp)
				if err != nil {
					return nil, err
				}
				arr = append(arr, el)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return nil, newErr(ErrJsonInvalid, sp, "unclosed JSON array")
			}
			return &JsonVal{Kind: ir.JsonArray, Array: arr}, nil
		case '{':
			var fields []JsonField
			seen := make(map[string]bool)
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, newErr(ErrJsonInvalid, sp, "expected JSON object key: %v", err)
				}
				key, ok := kt.(string)
				if !ok {
					return nil, newErr(ErrJsonInvalid, sp, "JSON object key must be string")
				}
				if seen[key] {
					return nil, newErr(ErrJsonInvalid, sp, "duplicate JSON object key %q", key)
				}
				seen[key] = true
				val, err := decodeNextJsonToken(dec, sp)
				if err != nil {
					return nil, err
				}
				fields = append(fields, JsonField{Key: key, Value: val})
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim('}') {
				return nil, newErr(ErrJsonInvalid, sp, "unclosed JSON object")
			}
			sort.Slice(fields, func(i, j int) bool { return fields[i].Key < fields[j].Key })
			return &JsonVal{Kind: ir.JsonObject, Object: fields}, nil
		default:
			return nil, newErr(ErrJsonInvalid, sp, "unexpected JSON delimiter %q", t)
		}
	default:
		return nil, newErr(ErrJsonInvalid, sp, "unexpected JSON token %T", tok)
	}
}

func jsonValToTypedValue(prog *ir.Program, typ *ir.Type, j *JsonVal, path string, sp ir.Span) (Value, error) {
	rt := resolveNamed(prog, typ)
	if rt == nil {
		return Value{}, newErr(ErrJsonInvalid, sp, "%s: unresolved target type", path)
	}
	resolvedName := rt.Name
	if resolvedName == "" {
		seen := make(map[string]bool)
		for cur := typ; cur != nil && cur.Kind == ir.TypeNamed; {
			if seen[cur.Name] {
				break
			}
			seen[cur.Name] = true
			resolvedName = cur.Name
			if prog == nil {
				break
			}
			td := prog.LookupType(cur.Name)
			if td == nil {
				break
			}
			cur = td.Body
		}
	}
	if j == nil {
		return Value{}, newErr(ErrJsonInvalid, sp, "%s: nil JSON value", path)
	}
	switch rt.Kind {
	case ir.TypeJsonValue:
		var nodes uint64
		if err := validateJsonBounds(j, 1, rt.MaxDepth, &nodes, rt.Max, path, sp); err != nil {
			return Value{}, err
		}
		return JsonValOf(canonicalizeJsonVal(j)), nil
	case ir.TypeJsonPresence:
		if j.Kind == ir.JsonMissing {
			return JsonPresenceMissing(), nil
		}
		if j.Kind == ir.JsonNull {
			return JsonPresenceNull(), nil
		}
		inner, err := jsonValToTypedValue(prog, rt.Elem, j, path+".value", sp)
		if err != nil {
			return Value{}, err
		}
		return JsonPresenceValue(j.Kind, inner), nil
	case ir.TypeUnit:
		if j.Kind != ir.JsonNull {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected null for Unit, got %s", path, j.Kind)
		}
		return UnitVal(), nil
	case ir.TypeBool:
		if j.Kind != ir.JsonBool {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON bool, got %s", path, j.Kind)
		}
		return BoolVal(j.Bool), nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		if j.Kind != ir.JsonNumber {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON number for %s, got %s", path, rt.Kind, j.Kind)
		}
		v, err := strconv.ParseInt(j.Number, 10, 64)
		if err != nil {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: invalid integer %q", path, j.Number)
		}
		return ValidateValue(prog, rt, IntValWithKind(v, rt.Kind), path, sp)
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		if j.Kind != ir.JsonNumber {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON number for %s, got %s", path, rt.Kind, j.Kind)
		}
		v, err := strconv.ParseUint(j.Number, 10, 64)
		if err != nil {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: invalid unsigned integer %q", path, j.Number)
		}
		return ValidateValue(prog, rt, UIntValWithKind(v, rt.Kind), path, sp)
	case ir.TypeFixed:
		if j.Kind != ir.JsonNumber {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON number for Fixed", path)
		}
		rat, ok := new(big.Rat).SetString(j.Number)
		if !ok {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: invalid decimal %q", path, j.Number)
		}
		return rationalToNumeric(prog, rat, rt, ir.OverflowChecked, rt.Rounding, sp)
	case ir.TypeFloat64:
		if j.Kind != ir.JsonNumber {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON number for Float64", path)
		}
		f, err := strconv.ParseFloat(j.Number, 64)
		if err != nil {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: invalid float %q", path, j.Number)
		}
		fp := ir.DefaultFloat64Policy()
		if rt.Float != nil {
			fp = *rt.Float
		}
		return checkFloatResult(prog, f, fp, sp, "json_decode")
	case ir.TypeTimestamp:
		if j.Kind != ir.JsonNumber {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON integer for Timestamp", path)
		}
		v, err := strconv.ParseInt(j.Number, 10, 64)
		if err != nil {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: invalid Timestamp %q", path, j.Number)
		}
		return TimestampVal(v, rt.Unit), nil
	case ir.TypeDuration:
		if j.Kind != ir.JsonNumber {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON integer for Duration", path)
		}
		v, err := strconv.ParseInt(j.Number, 10, 64)
		if err != nil {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: invalid Duration %q", path, j.Number)
		}
		return DurationVal(v, rt.Unit), nil
	case ir.TypeUtf8:
		if j.Kind != ir.JsonString {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON string, got %s", path, j.Kind)
		}
		return ValidateValue(prog, rt, StringVal(j.Str), path, sp)
	case ir.TypeBytes:
		if j.Kind != ir.JsonString {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON hex string for Bytes", path)
		}
		raw, err := hex.DecodeString(j.Str)
		if err != nil {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: invalid hex Bytes: %v", path, err)
		}
		return ValidateValue(prog, rt, BytesVal(raw), path, sp)
	case ir.TypeOption:
		if j.Kind == ir.JsonNull {
			return OptionNone(), nil
		}
		inner, err := jsonValToTypedValue(prog, rt.Elem, j, path+".some", sp)
		if err != nil {
			return Value{}, err
		}
		return OptionSome(inner), nil
	case ir.TypeResult:
		if j.Kind != ir.JsonObject || len(j.Object) != 1 {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected single-key JSON object (\"ok\" or \"err\") for Result", path)
		}
		f := j.Object[0]
		switch f.Key {
		case "ok":
			inner, err := jsonValToTypedValue(prog, rt.Elem, f.Value, path+".ok", sp)
			if err != nil {
				return Value{}, err
			}
			return ResultOk(inner), nil
		case "err":
			inner, err := jsonValToTypedValue(prog, rt.Err, f.Value, path+".err", sp)
			if err != nil {
				return Value{}, err
			}
			return ResultErr(inner), nil
		default:
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected Result key \"ok\" or \"err\", got %q", path, f.Key)
		}
	case ir.TypeSeq:
		if j.Kind != ir.JsonArray {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON array for Seq", path)
		}
		n := uint64(len(j.Array))
		if n < rt.Min || n > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Seq length %d outside [%d, %d]", path, n, rt.Min, rt.Max)
		}
		elems := make([]Value, len(j.Array))
		for i, el := range j.Array {
			v, err := jsonValToTypedValue(prog, rt.Elem, el, fmt.Sprintf("%s[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			elems[i] = v
		}
		return Value{Kind: ValSeq, Cap: rt.Max, Elems: elems}, nil
	case ir.TypeSet, ir.TypeQueue:
		if j.Kind != ir.JsonArray {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON array for %s", path, rt.Kind)
		}
		out := Value{Kind: ValQueue, Cap: rt.Max}
		if rt.Kind == ir.TypeSet {
			out.Kind = ValSet
		}
		for i, el := range j.Array {
			v, err := jsonValToTypedValue(prog, rt.Elem, el, fmt.Sprintf("%s[%d]", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			if rt.Kind == ir.TypeSet {
				out = setAddSorted(out, v) // a repeated item counts once
			} else {
				out.Elems = append(out.Elems, v)
			}
			if uint64(len(out.Elems)) > rt.Max {
				return Value{}, newErr(ErrBoundsViolation, sp, "%s: %s length exceeds max %d", path, rt.Kind, rt.Max)
			}
		}
		return out, nil
	case ir.TypeTuple:
		if j.Kind != ir.JsonArray || len(j.Array) != len(rt.Elems) {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON array of length %d for Tuple", path, len(rt.Elems))
		}
		elems := make([]Value, len(rt.Elems))
		for i, et := range rt.Elems {
			v, err := jsonValToTypedValue(prog, et, j.Array[i], fmt.Sprintf("%s.%d", path, i), sp)
			if err != nil {
				return Value{}, err
			}
			elems[i] = v
		}
		return TupleVal(elems...), nil
	case ir.TypeRecord:
		if j.Kind != ir.JsonObject {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON object for Record %s", path, rt.Name)
		}
		byKey := make(map[string]*JsonVal, len(j.Object))
		for _, f := range j.Object {
			byKey[f.Key] = f.Value
		}
		fields := make([]NamedValue, len(rt.Fields))
		for i, df := range rt.Fields {
			jKey := df.Name
			if df.JsonName != "" {
				jKey = df.JsonName
			}
			rawF, exists := byKey[jKey]
			ft := resolveNamed(prog, df.Type)
			if !exists {
				if ft != nil && ft.Kind == ir.TypeJsonPresence {
					fields[i] = NamedValue{Name: df.Name, Value: JsonPresenceMissing()}
					continue
				}
				if df.OmitIfMissing && ft != nil && ft.Kind == ir.TypeOption {
					fields[i] = NamedValue{Name: df.Name, Value: OptionNone()}
					continue
				}
				return Value{}, newErr(ErrJsonInvalid, sp, "%s: missing required JSON field %q", path, jKey)
			}
			fv, err := jsonValToTypedValue(prog, df.Type, rawF, path+"."+df.Name, sp)
			if err != nil {
				return Value{}, err
			}
			fields[i] = NamedValue{Name: df.Name, Value: fv}
			delete(byKey, jKey)
		}
		if rt.JSONClosed && len(byKey) > 0 {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: undeclared JSON keys for Record %s", path, resolvedName)
		}
		return RecordVal(resolvedName, fields...), nil
	case ir.TypeChoice:
		if rt.JSONString {
			if j.Kind != ir.JsonString {
				return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON string for Choice %s, got %s", path, rt.Name, j.Kind)
			}
			for _, vr := range rt.Variants {
				if vr.Name == j.Str {
					return ChoiceVal(resolvedName, vr.Name, vr.Tag), nil
				}
			}
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: unknown Choice variant %q on %s", path, j.Str, rt.Name)
		}
		if j.Kind != ir.JsonObject {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON object for Choice %s", path, rt.Name)
		}
		byKey := make(map[string]*JsonVal, len(j.Object))
		for _, f := range j.Object {
			byKey[f.Key] = f.Value
		}
		vNode, ok := byKey["variant"]
		if !ok || vNode.Kind != ir.JsonString {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: Choice JSON object missing string \"variant\"", path)
		}
		var matched *ir.VariantDecl
		for i := range rt.Variants {
			if rt.Variants[i].Name == vNode.Str {
				matched = &rt.Variants[i]
				break
			}
		}
		if matched == nil {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: unknown Choice variant %q on %s", path, vNode.Str, rt.Name)
		}
		hasTagJsonField := false
		for _, df := range matched.Fields {
			jKey := df.Name
			if df.JsonName != "" {
				jKey = df.JsonName
			}
			if jKey == "tag" {
				hasTagJsonField = true
				break
			}
		}
		if _, hasTag := byKey["tag"]; hasTag && !hasTagJsonField {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: undeclared Choice key \"tag\" on %s.%s (use \"variant\" discriminator)", path, rt.Name, matched.Name)
		}
		fields := make([]NamedValue, len(matched.Fields))
		for i, df := range matched.Fields {
			jKey := df.Name
			if df.JsonName != "" {
				jKey = df.JsonName
			}
			rawF, exists := byKey[jKey]
			ft := resolveNamed(prog, df.Type)
			if !exists {
				if ft != nil && ft.Kind == ir.TypeJsonPresence {
					fields[i] = NamedValue{Name: df.Name, Value: JsonPresenceMissing()}
					continue
				}
				if df.OmitIfMissing && ft != nil && ft.Kind == ir.TypeOption {
					fields[i] = NamedValue{Name: df.Name, Value: OptionNone()}
					continue
				}
				return Value{}, newErr(ErrJsonInvalid, sp, "%s: missing variant field %q", path, jKey)
			}
			fv, err := jsonValToTypedValue(prog, df.Type, rawF, path+"."+matched.Name+"."+df.Name, sp)
			if err != nil {
				return Value{}, err
			}
			fields[i] = NamedValue{Name: df.Name, Value: fv}
		}
		return ChoiceVal(resolvedName, matched.Name, matched.Tag, fields...), nil
	case ir.TypeMap:
		if j.Kind != ir.JsonObject {
			return Value{}, newErr(ErrJsonInvalid, sp, "%s: expected JSON object for Map", path)
		}
		if uint64(len(j.Object)) > rt.Max {
			return Value{}, newErr(ErrBoundsViolation, sp, "%s: Map length %d exceeds max %d", path, len(j.Object), rt.Max)
		}
		out := Value{Kind: ValMap, Cap: rt.Max}
		for _, f := range j.Object {
			kv, err := ValidateValue(prog, rt.Key, StringVal(f.Key), path+".key", sp)
			if err != nil {
				return Value{}, err
			}
			vv, err := jsonValToTypedValue(prog, rt.Elem, f.Value, path+"."+f.Key, sp)
			if err != nil {
				return Value{}, err
			}
			out = mapPutSorted(out, kv, vv)
		}
		return out, nil
	default:
		return Value{}, newErr(ErrJsonInvalid, sp, "%s: cannot JSON-decode into type %s", path, rt.Kind)
	}
}
