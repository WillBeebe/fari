package emitgo

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// jsonCodecTypeKey builds a collision-free key for generated application-language
// JSON encoders and decoders, incorporating all bounds, scale/precision/rounding,
// float policies, and field JSON metadata.
func (e *emitter) jsonCodecTypeKey(t *ir.Type, seen map[string]bool) string {
	if t == nil {
		return "nil"
	}
	if t.Kind == ir.TypeNamed {
		if seen[t.Name] {
			return "Cycle:" + t.Name
		}
		if td := e.prog.LookupType(t.Name); td != nil && td.Body != nil {
			seen[t.Name] = true
			bodyKey := e.jsonCodecTypeKey(td.Body, seen)
			delete(seen, t.Name)
			return fmt.Sprintf("Named(%s,op=%v)=%s", t.Name, td.Opaque, bodyKey)
		}
		return "Named:" + t.Name
	}
	switch t.Kind {
	case ir.TypeFixed:
		return fmt.Sprintf("Fixed(%d,%d,%s)", t.Scale, t.Precision, t.Rounding)
	case ir.TypeFloat64:
		fp := ir.DefaultFloat64Policy()
		if t.Float != nil {
			fp = *t.Float
		}
		return fmt.Sprintf("Float64(%s,%s)", fp.NaN, fp.Inf)
	case ir.TypeTimestamp, ir.TypeDuration:
		return fmt.Sprintf("%s(%s)", t.Kind, t.Unit)
	case ir.TypeUtf8, ir.TypeBytes:
		return fmt.Sprintf("%s(%d,%d)", t.Kind, t.Min, t.Max)
	case ir.TypeJsonValue:
		return fmt.Sprintf("JsonValue(%d,%d)", t.MaxDepth, t.Max)
	case ir.TypeJsonPresence:
		return fmt.Sprintf("JsonPresence[%s]", e.jsonCodecTypeKey(t.Elem, seen))
	case ir.TypeOption:
		return fmt.Sprintf("Option[%s]", e.jsonCodecTypeKey(t.Elem, seen))
	case ir.TypeResult:
		return fmt.Sprintf("Result[%s,%s]", e.jsonCodecTypeKey(t.Elem, seen), e.jsonCodecTypeKey(t.Err, seen))
	case ir.TypeSeq:
		return fmt.Sprintf("Seq(%d,%d)[%s]", t.Min, t.Max, e.jsonCodecTypeKey(t.Elem, seen))
	case ir.TypeSet, ir.TypeQueue:
		return fmt.Sprintf("%s(%d)[%s]", t.Kind, t.Max, e.jsonCodecTypeKey(t.Elem, seen))
	case ir.TypeMap:
		return fmt.Sprintf("Map(%d)[%s,%s]", t.Max, e.jsonCodecTypeKey(t.Key, seen), e.jsonCodecTypeKey(t.Elem, seen))
	case ir.TypeTuple:
		parts := make([]string, len(t.Elems))
		for i, el := range t.Elems {
			parts[i] = e.jsonCodecTypeKey(el, seen)
		}
		return "Tuple[" + strings.Join(parts, ",") + "]"
	case ir.TypeRecord:
		if nm := e.namedBodies[t]; nm != "" {
			return "NamedRec:" + nm
		}
		parts := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			parts[i] = fmt.Sprintf("%s|%s|%v|%s", f.Name, f.JsonName, f.OmitIfMissing, e.jsonCodecTypeKey(f.Type, seen))
		}
		return fmt.Sprintf("Rec(%v){%s}", t.JSONClosed, strings.Join(parts, ";"))
	case ir.TypeChoice:
		if nm := e.namedBodies[t]; nm != "" {
			return "NamedCh:" + nm
		}
		parts := make([]string, len(t.Variants))
		for i, vr := range t.Variants {
			fparts := make([]string, len(vr.Fields))
			for j, f := range vr.Fields {
				fparts[j] = fmt.Sprintf("%s|%s|%v|%s", f.Name, f.JsonName, f.OmitIfMissing, e.jsonCodecTypeKey(f.Type, seen))
			}
			parts[i] = fmt.Sprintf("%s(%s)", vr.Name, strings.Join(fparts, ","))
		}
		return fmt.Sprintf("Ch(%v){%s}", t.JSONString, strings.Join(parts, "|"))
	default:
		return string(t.Kind)
	}
}

func quotedVariants(t *ir.Type) string {
	names := make([]string, len(t.Variants))
	for i, v := range t.Variants {
		names[i] = fmt.Sprintf("%q", v.Name)
	}
	return strings.Join(names, ", ")
}

func (e *emitter) jsonFail(sp ir.Span, format string, args ...any) string {
	e.diags.Add(ir.NewDiag(ir.ErrTarget, sp, "go: "+format, args...).WithTarget(string(e.target)))
	return ""
}

// ensureAppJsonEncoder emits a type-directed application-language JSON encoder
// matching eval/json_ops.go without altering Go host struct tags or MarshalJSON methods.
func (e *emitter) ensureAppJsonEncoder(t *ir.Type, sp ir.Span) string {
	if t == nil {
		return e.jsonFail(sp, "cannot JSON-encode unresolved type")
	}
	rt := e.resolveAlias(t)
	if rt == nil {
		return e.jsonFail(sp, "cannot JSON-encode unresolved type %s", t.Kind)
	}
	key := e.jsonCodecTypeKey(t, map[string]bool{})
	if fn, ok := e.jsonEncFuncs[key]; ok {
		return fn
	}
	// Fail closed on non-serializable or unsupported types before emitting.
	switch rt.Kind {
	case ir.TypeNever, ir.TypeClosure, ir.TypeTicket, ir.TypeActorRef, ir.TypeChannel,
		ir.TypeHostHandle, ir.TypeArena, ir.TypeContinuation, ir.TypePQueue, ir.TypeVar:
		return e.jsonFail(sp, "unsupported type %s in json_encode", rt.Kind)
	}

	e.useHelper("json")
	e.useHelper("app_json")
	fn := e.allocTopName(fmt.Sprintf("f5AppJsonEnc_%d", e.allocID()), false)
	e.jsonEncFuncs[key] = fn
	goT := e.goType(t)

	var b strings.Builder
	fmt.Fprintf(&b, "func %s(v %s) (F5JsonValue, error) {\n", fn, goT)
	switch rt.Kind {
	case ir.TypeUnit:
		b.WriteString("\t_ = v\n\treturn F5JsonValue{Kind: F5JsonKindNull}, nil\n")
	case ir.TypeBool:
		b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindBool, Bool: bool(v)}, nil\n")
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\treturn F5JsonValue{Kind: F5JsonKindNumber, NumRaw: %s.FormatInt(int64(v), 10)}, nil\n", f5strconv)
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\treturn F5JsonValue{Kind: F5JsonKindNumber, NumRaw: %s.FormatUint(uint64(v), 10)}, nil\n", f5strconv)
	case ir.TypeFixed:
		e.useHelper("fixed")
		e.useHelper("app_json_fixed")
		fmt.Fprintf(&b, "\treturn F5JsonValue{Kind: F5JsonKindNumber, NumRaw: f5AppJsonFormatFixed(int64(v), %d)}, nil\n", rt.Scale)
	case ir.TypeFloat64:
		f5math := e.useImport("f5math", "math")
		f5fmt := e.useImport("f5fmt", "fmt")
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\tfv := float64(v)\n")
		fmt.Fprintf(&b, "\tif %s.IsNaN(fv) || %s.IsInf(fv, 0) {\n", f5math, f5math)
		fmt.Fprintf(&b, "\t\treturn F5JsonValue{}, %s.Errorf(\"cannot JSON-encode non-finite Float64\")\n\t}\n", f5fmt)
		fmt.Fprintf(&b, "\treturn F5JsonValue{Kind: F5JsonKindNumber, NumRaw: %s.FormatFloat(fv, 'g', -1, 64), Num: fv}, nil\n", f5strconv)
	case ir.TypeTimestamp, ir.TypeDuration:
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\treturn F5JsonValue{Kind: F5JsonKindNumber, NumRaw: %s.FormatInt(int64(v), 10)}, nil\n", f5strconv)
	case ir.TypeUtf8:
		f5utf8 := e.useImport("f5utf8", "unicode/utf8")
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\ts := string(v)\n")
		fmt.Fprintf(&b, "\tif !%s.ValidString(s) { return F5JsonValue{}, %s.Errorf(\"invalid UTF-8 string\") }\n", f5utf8, f5fmt)
		b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindString, Str: s}, nil\n")
	case ir.TypeBytes:
		f5hex := e.useImport("f5hex", "encoding/hex")
		fmt.Fprintf(&b, "\treturn F5JsonValue{Kind: F5JsonKindString, Str: %s.EncodeToString([]byte(v))}, nil\n", f5hex)
	case ir.TypeRef:
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\treturn F5JsonValue{Kind: F5JsonKindNumber, NumRaw: %s.FormatUint(v.Index, 10)}, nil\n", f5strconv)
	case ir.TypeJsonValue:
		b.WriteString("\treturn f5AppJsonCanonicalize(F5JsonValue(v)), nil\n")
	case ir.TypeJsonPresence:
		elemEnc := e.ensureAppJsonEncoder(rt.Elem, sp)
		if elemEnc == "" {
			return ""
		}
		b.WriteString("\tif v.State == F5JsonPresentMissing || v.State == F5JsonPresentNull {\n")
		b.WriteString("\t\treturn F5JsonValue{Kind: F5JsonKindNull}, nil\n\t}\n")
		fmt.Fprintf(&b, "\treturn %s(v.Val)\n", elemEnc)
	case ir.TypeOption:
		elemEnc := e.ensureAppJsonEncoder(rt.Elem, sp)
		if elemEnc == "" {
			return ""
		}
		b.WriteString("\tif !v.Some {\n\t\treturn F5JsonValue{Kind: F5JsonKindNull}, nil\n\t}\n")
		fmt.Fprintf(&b, "\treturn %s(v.Val)\n", elemEnc)
	case ir.TypeResult:
		okEnc := e.ensureAppJsonEncoder(rt.Elem, sp)
		errEnc := e.ensureAppJsonEncoder(rt.Err, sp)
		if okEnc == "" || errEnc == "" {
			return ""
		}
		b.WriteString("\tif v.Ok {\n")
		fmt.Fprintf(&b, "\t\tiv, err := %s(v.Val)\n\t\tif err != nil { return F5JsonValue{}, err }\n", okEnc)
		b.WriteString("\t\treturn F5JsonValue{Kind: F5JsonKindObject, Fields: []F5JsonKV{{Key: \"ok\", Val: iv}}}, nil\n")
		b.WriteString("\t}\n")
		fmt.Fprintf(&b, "\tiv, err := %s(v.Err)\n\tif err != nil { return F5JsonValue{}, err }\n", errEnc)
		b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindObject, Fields: []F5JsonKV{{Key: \"err\", Val: iv}}}, nil\n")
	case ir.TypeSeq:
		elemEnc := e.ensureAppJsonEncoder(rt.Elem, sp)
		if elemEnc == "" {
			return ""
		}
		b.WriteString("\tarr := make([]F5JsonValue, len(v))\n")
		b.WriteString("\tfor i, el := range v {\n")
		fmt.Fprintf(&b, "\t\tje, err := %s(el)\n\t\tif err != nil { return F5JsonValue{}, err }\n", elemEnc)
		b.WriteString("\t\tarr[i] = je\n\t}\n")
		b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindArray, Array: arr}, nil\n")
	case ir.TypeSet, ir.TypeQueue:
		elemEnc := e.ensureAppJsonEncoder(rt.Elem, sp)
		if elemEnc == "" {
			return ""
		}
		b.WriteString("\tarr := make([]F5JsonValue, len(v.Items))\n")
		b.WriteString("\tfor i, el := range v.Items {\n")
		fmt.Fprintf(&b, "\t\tje, err := %s(el)\n\t\tif err != nil { return F5JsonValue{}, err }\n", elemEnc)
		b.WriteString("\t\tarr[i] = je\n\t}\n")
		b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindArray, Array: arr}, nil\n")
	case ir.TypeMap:
		valEnc := e.ensureAppJsonEncoder(rt.Elem, sp)
		if valEnc == "" {
			return ""
		}
		keyRT := e.resolveAlias(rt.Key)
		f5sort := e.useImport("f5sort", "sort")
		f5utf8 := e.useImport("f5utf8", "unicode/utf8")
		f5fmt := e.useImport("f5fmt", "fmt")
		b.WriteString("\tkvs := make([]F5JsonKV, 0, len(v.Entries))\n")
		b.WriteString("\tfor _, ent := range v.Entries {\n")
		switch {
		case keyRT != nil && keyRT.Kind == ir.TypeUtf8:
			b.WriteString("\t\tkStr := string(ent.Key)\n")
		case keyRT != nil && keyRT.Kind == ir.TypeUnit:
			b.WriteString("\t\tkStr := \"()\"\n")
		case keyRT != nil && keyRT.Kind == ir.TypeBytes:
			f5hex := e.useImport("f5hex", "encoding/hex")
			fmt.Fprintf(&b, "\t\tkStr := \"0x\" + %s.EncodeToString([]byte(ent.Key))\n", f5hex)
		case keyRT != nil && keyRT.Kind == ir.TypeFixed:
			e.useHelper("fixed")
			e.useHelper("app_json_fixed")
			fmt.Fprintf(&b, "\t\tkStr := f5AppJsonFormatFixed(int64(ent.Key), %d)\n", keyRT.Scale)
		case keyRT != nil && keyRT.Kind == ir.TypeTimestamp:
			fmt.Fprintf(&b, "\t\tkStr := %s.Sprintf(\"Timestamp(%%d%s)\", int64(ent.Key))\n", f5fmt, keyRT.Unit)
		case keyRT != nil && keyRT.Kind == ir.TypeDuration:
			fmt.Fprintf(&b, "\t\tkStr := %s.Sprintf(\"Duration(%%d%s)\", int64(ent.Key))\n", f5fmt, keyRT.Unit)
		case keyRT != nil && keyRT.Kind == ir.TypeFloat64:
			f5strconv := e.useImport("f5strconv", "strconv")
			fmt.Fprintf(&b, "\t\tkStr := %s.FormatFloat(float64(ent.Key), 'g', -1, 64)\n", f5strconv)
		default:
			fmt.Fprintf(&b, "\t\tkStr := %s.Sprint(ent.Key)\n", f5fmt)
		}
		fmt.Fprintf(&b, "\t\tif !%s.ValidString(kStr) { return F5JsonValue{}, %s.Errorf(\"invalid UTF-8 map key\") }\n", f5utf8, f5fmt)
		fmt.Fprintf(&b, "\t\tjv, err := %s(ent.Val)\n\t\tif err != nil { return F5JsonValue{}, err }\n", valEnc)
		b.WriteString("\t\tkvs = append(kvs, F5JsonKV{Key: kStr, Val: jv})\n\t}\n")
		fmt.Fprintf(&b, "\t%s.Slice(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })\n", f5sort)
		b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindObject, Fields: kvs}, nil\n")
	case ir.TypeTuple:
		if len(rt.Elems) == 0 {
			b.WriteString("\t_ = v\n\treturn F5JsonValue{Kind: F5JsonKindArray, Array: make([]F5JsonValue, 0)}, nil\n")
		} else if len(rt.Elems) == 1 {
			elEnc := e.ensureAppJsonEncoder(rt.Elems[0], sp)
			if elEnc == "" {
				return ""
			}
			fmt.Fprintf(&b, "\tje, err := %s(v)\n\tif err != nil { return F5JsonValue{}, err }\n", elEnc)
			b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindArray, Array: []F5JsonValue{je}}, nil\n")
		} else {
			fmt.Fprintf(&b, "\tarr := make([]F5JsonValue, %d)\n", len(rt.Elems))
			for i, el := range rt.Elems {
				elEnc := e.ensureAppJsonEncoder(el, sp)
				if elEnc == "" {
					return ""
				}
				fmt.Fprintf(&b, "\tif je, err := %s(v.F%d); err != nil { return F5JsonValue{}, err } else { arr[%d] = je }\n", elEnc, i, i)
			}
			b.WriteString("\treturn F5JsonValue{Kind: F5JsonKindArray, Array: arr}, nil\n")
		}
	case ir.TypeRecord:
		fMap := e.recordFieldMap(t)
		f5sort := e.useImport("f5sort", "sort")
		fmt.Fprintf(&b, "\tkvs := make([]F5JsonKV, 0, %d)\n", len(rt.Fields))
		for _, f := range rt.Fields {
			goF := fMap[f.Name]
			jKey := f.Name
			if f.JsonName != "" {
				jKey = f.JsonName
			}
			ft := e.resolveAlias(f.Type)
			fEnc := e.ensureAppJsonEncoder(f.Type, sp)
			if fEnc == "" {
				return ""
			}
			if ft != nil && ft.Kind == ir.TypeJsonPresence {
				fmt.Fprintf(&b, "\tif v.%s.State != F5JsonPresentMissing {\n", goF)
				fmt.Fprintf(&b, "\t\tjv, err := %s(v.%s)\n\t\tif err != nil { return F5JsonValue{}, err }\n", fEnc, goF)
				fmt.Fprintf(&b, "\t\tkvs = append(kvs, F5JsonKV{Key: %q, Val: jv})\n\t}\n", jKey)
			} else if f.OmitIfMissing && ft != nil && ft.Kind == ir.TypeOption {
				fmt.Fprintf(&b, "\tif v.%s.Some {\n", goF)
				fmt.Fprintf(&b, "\t\tjv, err := %s(v.%s)\n\t\tif err != nil { return F5JsonValue{}, err }\n", fEnc, goF)
				fmt.Fprintf(&b, "\t\tkvs = append(kvs, F5JsonKV{Key: %q, Val: jv})\n\t}\n", jKey)
			} else {
				fmt.Fprintf(&b, "\tif jv, err := %s(v.%s); err != nil { return F5JsonValue{}, err } else { kvs = append(kvs, F5JsonKV{Key: %q, Val: jv}) }\n", fEnc, goF, jKey)
			}
		}
		fmt.Fprintf(&b, "\t%s.Slice(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })\n", f5sort)
		b.WriteString("\t_ = v\n\treturn F5JsonValue{Kind: F5JsonKindObject, Fields: kvs}, nil\n")
	case ir.TypeChoice:
		if rt.JSONString {
			f5fmt := e.useImport("f5fmt", "fmt")
			fmt.Fprintf(&b, "\tswitch v.Tag {\n\tcase %s:\n", quotedVariants(rt))
			b.WriteString("\t\treturn F5JsonValue{Kind: F5JsonKindString, Str: string(v.Tag)}, nil\n\t}\n")
			fmt.Fprintf(&b, "\treturn F5JsonValue{}, %s.Errorf(\"invalid choice variant tag %%q\", v.Tag)\n", f5fmt)
			break
		}
		meta := e.choiceMetaMap(t)
		f5sort := e.useImport("f5sort", "sort")
		f5fmt := e.useImport("f5fmt", "fmt")
		b.WriteString("\tswitch v.Tag {\n")
		for _, vr := range rt.Variants {
			m := meta[vr.Name]
			fmt.Fprintf(&b, "\tcase %q:\n", vr.Name)
			fmt.Fprintf(&b, "\t\tkvs := make([]F5JsonKV, 0, %d)\n", len(m.Fields)+1)
			fmt.Fprintf(&b, "\t\tkvs = append(kvs, F5JsonKV{Key: \"variant\", Val: F5JsonValue{Kind: F5JsonKindString, Str: %q}})\n", vr.Name)
			if m.PayloadStruct != "" {
				fmt.Fprintf(&b, "\t\tif v.%s == nil { return F5JsonValue{}, %s.Errorf(\"choice variant %s missing payload\") }\n", m.GoField, f5fmt, vr.Name)
				for _, f := range m.Fields {
					fg := m.FieldGo[f.Name]
					jKey := f.Name
					if f.JsonName != "" {
						jKey = f.JsonName
					}
					if jKey == "variant" {
						return e.jsonFail(sp, "choice variant %s field %q collides with JSON discriminator \"variant\"", vr.Name, f.Name)
					}
					if jKey == "variant" {
						return e.jsonFail(sp, "choice variant %s field %q collides with JSON discriminator \"variant\"", vr.Name, f.Name)
					}
					ft := e.resolveAlias(f.Type)
					fEnc := e.ensureAppJsonEncoder(f.Type, sp)
					if fEnc == "" {
						return ""
					}
					if ft != nil && ft.Kind == ir.TypeJsonPresence {
						fmt.Fprintf(&b, "\t\tif v.%s.%s.State != F5JsonPresentMissing {\n", m.GoField, fg)
						fmt.Fprintf(&b, "\t\t\tjv, err := %s(v.%s.%s)\n\t\t\tif err != nil { return F5JsonValue{}, err }\n", fEnc, m.GoField, fg)
						fmt.Fprintf(&b, "\t\t\tkvs = append(kvs, F5JsonKV{Key: %q, Val: jv})\n\t\t}\n", jKey)
					} else if f.OmitIfMissing && ft != nil && ft.Kind == ir.TypeOption {
						fmt.Fprintf(&b, "\t\tif v.%s.%s.Some {\n", m.GoField, fg)
						fmt.Fprintf(&b, "\t\t\tjv, err := %s(v.%s.%s)\n\t\t\tif err != nil { return F5JsonValue{}, err }\n", fEnc, m.GoField, fg)
						fmt.Fprintf(&b, "\t\t\tkvs = append(kvs, F5JsonKV{Key: %q, Val: jv})\n\t\t}\n", jKey)
					} else {
						fmt.Fprintf(&b, "\t\tif jv, err := %s(v.%s.%s); err != nil { return F5JsonValue{}, err } else { kvs = append(kvs, F5JsonKV{Key: %q, Val: jv}) }\n", fEnc, m.GoField, fg, jKey)
					}
				}
			}
			fmt.Fprintf(&b, "\t\t%s.Slice(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })\n", f5sort)
			b.WriteString("\t\treturn F5JsonValue{Kind: F5JsonKindObject, Fields: kvs}, nil\n")
		}
		b.WriteString("\tdefault:\n")
		fmt.Fprintf(&b, "\t\treturn F5JsonValue{}, %s.Errorf(\"invalid choice variant tag %%q\", v.Tag)\n", f5fmt)
		b.WriteString("\t}\n")
	default:
		return e.jsonFail(sp, "unsupported type %s in json_encode", rt.Kind)
	}
	b.WriteString("}\n\n")
	e.typesBuf.WriteString(b.String())
	return fn
}

// ensureAppJsonDecoder emits a strict type-directed application-language JSON decoder
// matching eval/json_ops.go without altering Go host struct tags or UnmarshalJSON methods.
func (e *emitter) ensureAppJsonDecoder(t *ir.Type, sp ir.Span) string {
	if t == nil {
		return e.jsonFail(sp, "cannot JSON-decode unresolved type")
	}
	rt := e.resolveAlias(t)
	if rt == nil {
		return e.jsonFail(sp, "cannot JSON-decode unresolved type %s", t.Kind)
	}
	key := e.jsonCodecTypeKey(t, map[string]bool{})
	if fn, ok := e.jsonDecFuncs[key]; ok {
		return fn
	}
	// Fail closed on types not decodable by normative eval/json_ops.go.
	switch rt.Kind {
	case ir.TypeNever, ir.TypeClosure, ir.TypeTicket, ir.TypeActorRef, ir.TypeChannel,
		ir.TypeHostHandle, ir.TypeArena, ir.TypeContinuation, ir.TypePQueue,
		ir.TypeSet, ir.TypeQueue, ir.TypeRef, ir.TypeVar:
		return e.jsonFail(sp, "unsupported target type %s in json_decode", rt.Kind)
	}

	e.useHelper("json")
	e.useHelper("app_json")
	fn := e.allocTopName(fmt.Sprintf("f5AppJsonDec_%d", e.allocID()), false)
	e.jsonDecFuncs[key] = fn
	goT := e.goType(t)

	var b strings.Builder
	fmt.Fprintf(&b, "func %s(j F5JsonValue) (%s, error) {\n", fn, goT)
	fmt.Fprintf(&b, "\tvar zero %s\n", goT)
	switch rt.Kind {
	case ir.TypeUnit:
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindNull { return zero, %s.Errorf(\"expected null for Unit\") }\n", f5fmt)
		b.WriteString("\treturn zero, nil\n")
	case ir.TypeBool:
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindBool { return zero, %s.Errorf(\"expected bool\") }\n", f5fmt)
		fmt.Fprintf(&b, "\treturn %s(j.Bool), nil\n", goT)
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		bits := 64
		switch rt.Kind {
		case ir.TypeInt8:
			bits = 8
		case ir.TypeInt16:
			bits = 16
		case ir.TypeInt32:
			bits = 32
		}
		f5fmt := e.useImport("f5fmt", "fmt")
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindNumber { return zero, %s.Errorf(\"expected JSON integer for %s\") }\n", f5fmt, rt.Kind)
		fmt.Fprintf(&b, "\tiv, err := %s.ParseInt(j.NumRaw, 10, %d)\n", f5strconv, bits)
		b.WriteString("\tif err != nil { return zero, err }\n")
		fmt.Fprintf(&b, "\treturn %s(iv), nil\n", goT)
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		bits := 64
		switch rt.Kind {
		case ir.TypeUInt8:
			bits = 8
		case ir.TypeUInt16:
			bits = 16
		case ir.TypeUInt32:
			bits = 32
		}
		f5fmt := e.useImport("f5fmt", "fmt")
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindNumber { return zero, %s.Errorf(\"expected JSON unsigned integer for %s\") }\n", f5fmt, rt.Kind)
		fmt.Fprintf(&b, "\tuv, err := %s.ParseUint(j.NumRaw, 10, %d)\n", f5strconv, bits)
		b.WriteString("\tif err != nil { return zero, err }\n")
		fmt.Fprintf(&b, "\treturn %s(uv), nil\n", goT)
	case ir.TypeFixed:
		e.useHelper("fixed")
		e.useHelper("app_json_fixed")
		f5fmt := e.useImport("f5fmt", "fmt")
		rm := string(rt.Rounding)
		if rm == "" {
			rm = string(ir.RoundHalfEven)
		}
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindNumber { return zero, %s.Errorf(\"expected JSON number for Fixed\") }\n", f5fmt)
		fmt.Fprintf(&b, "\tfv, err := f5AppJsonParseFixed(j.NumRaw, %d, %d, %q)\n", rt.Scale, rt.Precision, rm)
		b.WriteString("\tif err != nil { return zero, err }\n")
		fmt.Fprintf(&b, "\treturn %s(fv), nil\n", goT)
	case ir.TypeFloat64:
		f5fmt := e.useImport("f5fmt", "fmt")
		f5strconv := e.useImport("f5strconv", "strconv")
		f5math := e.useImport("f5math", "math")
		fp := ir.DefaultFloat64Policy()
		if rt.Float != nil {
			fp = *rt.Float
		}
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindNumber { return zero, %s.Errorf(\"expected JSON number for Float64\") }\n", f5fmt)
		fmt.Fprintf(&b, "\tfv, err := %s.ParseFloat(j.NumRaw, 64)\n", f5strconv)
		b.WriteString("\tif err != nil { return zero, err }\n")
		if fp.NaN == ir.NaNReject || fp.NaN == "" {
			fmt.Fprintf(&b, "\tif %s.IsNaN(fv) { return zero, %s.Errorf(\"NaN rejected by Float64Policy\") }\n", f5math, f5fmt)
		} else if fp.NaN == ir.NaNCanonical {
			fmt.Fprintf(&b, "\tif %s.IsNaN(fv) { fv = %s.Float64frombits(0x7ff8000000000000) }\n", f5math, f5math)
		}
		if fp.Inf == ir.InfReject || fp.Inf == "" {
			fmt.Fprintf(&b, "\tif %s.IsInf(fv, 0) { return zero, %s.Errorf(\"Inf rejected by Float64Policy\") }\n", f5math, f5fmt)
		}
		fmt.Fprintf(&b, "\treturn %s(fv), nil\n", goT)
	case ir.TypeTimestamp, ir.TypeDuration:
		f5fmt := e.useImport("f5fmt", "fmt")
		f5strconv := e.useImport("f5strconv", "strconv")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindNumber { return zero, %s.Errorf(\"expected JSON integer for %s\") }\n", f5fmt, rt.Kind)
		fmt.Fprintf(&b, "\tiv, err := %s.ParseInt(j.NumRaw, 10, 64)\n", f5strconv)
		b.WriteString("\tif err != nil { return zero, err }\n")
		fmt.Fprintf(&b, "\treturn %s(iv), nil\n", goT)
	case ir.TypeUtf8:
		f5fmt := e.useImport("f5fmt", "fmt")
		f5utf8 := e.useImport("f5utf8", "unicode/utf8")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindString { return zero, %s.Errorf(\"expected JSON string for Utf8\") }\n", f5fmt)
		fmt.Fprintf(&b, "\tif !%s.ValidString(j.Str) { return zero, %s.Errorf(\"invalid UTF-8 string\") }\n", f5utf8, f5fmt)
		if rt.Min > 0 {
			fmt.Fprintf(&b, "\tif uint64(len(j.Str)) < %d { return zero, %s.Errorf(\"utf8 length below min %d\") }\n", rt.Min, f5fmt, rt.Min)
		}
		fmt.Fprintf(&b, "\tif uint64(len(j.Str)) > %d { return zero, %s.Errorf(\"utf8 length exceeds max %d\") }\n", rt.Max, f5fmt, rt.Max)
		fmt.Fprintf(&b, "\treturn %s(j.Str), nil\n", goT)
	case ir.TypeBytes:
		f5fmt := e.useImport("f5fmt", "fmt")
		f5hex := e.useImport("f5hex", "encoding/hex")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindString { return zero, %s.Errorf(\"expected JSON hex string for Bytes\") }\n", f5fmt)
		fmt.Fprintf(&b, "\traw, err := %s.DecodeString(j.Str)\n", f5hex)
		b.WriteString("\tif err != nil { return zero, err }\n")
		if rt.Min > 0 {
			fmt.Fprintf(&b, "\tif uint64(len(raw)) < %d { return zero, %s.Errorf(\"bytes length below min %d\") }\n", rt.Min, f5fmt, rt.Min)
		}
		fmt.Fprintf(&b, "\tif uint64(len(raw)) > %d { return zero, %s.Errorf(\"bytes length exceeds max %d\") }\n", rt.Max, f5fmt, rt.Max)
		fmt.Fprintf(&b, "\treturn %s(raw), nil\n", goT)
	case ir.TypeJsonValue:
		fmt.Fprintf(&b, "\tif err := f5AppJsonValidateBounds(j, %d, %d); err != nil { return zero, err }\n", rt.MaxDepth, rt.Max)
		fmt.Fprintf(&b, "\treturn %s(f5AppJsonCanonicalize(j)), nil\n", goT)
	case ir.TypeJsonPresence:
		elemDec := e.ensureAppJsonDecoder(rt.Elem, sp)
		if elemDec == "" {
			return ""
		}
		fmt.Fprintf(&b, "\tif j.Kind == F5JsonKindMissing { return %s{State: F5JsonPresentMissing}, nil }\n", goT)
		fmt.Fprintf(&b, "\tif j.Kind == F5JsonKindNull { return %s{State: F5JsonPresentNull}, nil }\n", goT)
		fmt.Fprintf(&b, "\tval, err := %s(j)\n\tif err != nil { return zero, err }\n", elemDec)
		fmt.Fprintf(&b, "\treturn %s{State: F5JsonPresentValue, Val: val}, nil\n", goT)
	case ir.TypeOption:
		elemDec := e.ensureAppJsonDecoder(rt.Elem, sp)
		if elemDec == "" {
			return ""
		}
		fmt.Fprintf(&b, "\tif j.Kind == F5JsonKindNull { return %s{Some: false}, nil }\n", goT)
		fmt.Fprintf(&b, "\tval, err := %s(j)\n\tif err != nil { return zero, err }\n", elemDec)
		fmt.Fprintf(&b, "\treturn %s{Some: true, Val: val}, nil\n", goT)
	case ir.TypeResult:
		okDec := e.ensureAppJsonDecoder(rt.Elem, sp)
		errDec := e.ensureAppJsonDecoder(rt.Err, sp)
		if okDec == "" || errDec == "" {
			return ""
		}
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindObject || len(j.Fields) != 1 { return zero, %s.Errorf(\"expected single-key Result object\") }\n", f5fmt)
		b.WriteString("\tswitch j.Fields[0].Key {\n")
		b.WriteString("\tcase \"ok\":\n")
		fmt.Fprintf(&b, "\t\tval, err := %s(j.Fields[0].Val)\n\t\tif err != nil { return zero, err }\n", okDec)
		fmt.Fprintf(&b, "\t\treturn %s{Ok: true, Val: val}, nil\n", goT)
		b.WriteString("\tcase \"err\":\n")
		fmt.Fprintf(&b, "\t\tev, err := %s(j.Fields[0].Val)\n\t\tif err != nil { return zero, err }\n", errDec)
		fmt.Fprintf(&b, "\t\treturn %s{Ok: false, Err: ev}, nil\n", goT)
		b.WriteString("\tdefault:\n")
		fmt.Fprintf(&b, "\t\treturn zero, %s.Errorf(\"expected Result key ok or err, got %%q\", j.Fields[0].Key)\n", f5fmt)
		b.WriteString("\t}\n")
	case ir.TypeSeq:
		elemDec := e.ensureAppJsonDecoder(rt.Elem, sp)
		if elemDec == "" {
			return ""
		}
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindArray { return zero, %s.Errorf(\"expected JSON array for Seq\") }\n", f5fmt)
		if rt.Min > 0 {
			fmt.Fprintf(&b, "\tif uint64(len(j.Array)) < %d { return zero, %s.Errorf(\"seq length below min %d\") }\n", rt.Min, f5fmt, rt.Min)
		}
		fmt.Fprintf(&b, "\tif uint64(len(j.Array)) > %d { return zero, %s.Errorf(\"seq length exceeds max %d\") }\n", rt.Max, f5fmt, rt.Max)
		fmt.Fprintf(&b, "\tout := make(%s, len(j.Array))\n", goT)
		b.WriteString("\tfor i, el := range j.Array {\n")
		fmt.Fprintf(&b, "\t\tdv, err := %s(el)\n\t\tif err != nil { return zero, err }\n", elemDec)
		b.WriteString("\t\tout[i] = dv\n\t}\n")
		b.WriteString("\treturn out, nil\n")
	case ir.TypeTuple:
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindArray || len(j.Array) != %d { return zero, %s.Errorf(\"expected JSON array of length %d for Tuple\") }\n", len(rt.Elems), f5fmt, len(rt.Elems))
		if len(rt.Elems) == 0 {
			b.WriteString("\treturn zero, nil\n")
		} else if len(rt.Elems) == 1 {
			elDec := e.ensureAppJsonDecoder(rt.Elems[0], sp)
			if elDec == "" {
				return ""
			}
			fmt.Fprintf(&b, "\tdv, err := %s(j.Array[0])\n\tif err != nil { return zero, err }\n", elDec)
			fmt.Fprintf(&b, "\treturn %s(dv), nil\n", goT)
		} else {
			fmt.Fprintf(&b, "\tvar out %s\n", goT)
			for i, el := range rt.Elems {
				elDec := e.ensureAppJsonDecoder(el, sp)
				if elDec == "" {
					return ""
				}
				fmt.Fprintf(&b, "\tif dv, err := %s(j.Array[%d]); err != nil { return zero, err } else { out.F%d = dv }\n", elDec, i, i)
			}
			b.WriteString("\treturn out, nil\n")
		}
	case ir.TypeMap:
		e.useHelper("map")
		e.useHelper("option")
		valDec := e.ensureAppJsonDecoder(rt.Elem, sp)
		if valDec == "" {
			return ""
		}
		keyRT := e.resolveAlias(rt.Key)
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindObject { return zero, %s.Errorf(\"expected JSON object for Map\") }\n", f5fmt)
		fmt.Fprintf(&b, "\tif uint64(len(j.Fields)) > %d { return zero, %s.Errorf(\"map length exceeds max %d\") }\n", rt.Max, f5fmt, rt.Max)
		b.WriteString("\tbyKey, err := f5AppJsonBuildObjMap(j.Fields)\n\tif err != nil { return zero, err }\n\t_ = byKey\n")
		keyGo := e.goType(rt.Key)
		valGo := e.goType(rt.Elem)
		fmt.Fprintf(&b, "\tout := F5Map[%s, %s]{Entries: make([]F5MapEntry[%s, %s], 0, len(j.Fields))}\n", keyGo, valGo, keyGo, valGo)
		if keyRT != nil && keyRT.Kind == ir.TypeUtf8 {
			keyDec := e.ensureAppJsonDecoder(rt.Key, sp)
			if keyDec == "" {
				return ""
			}
			cmpFn := e.ensureCmpFunc(rt.Key)
			b.WriteString("\tfor _, kv := range j.Fields {\n")
			fmt.Fprintf(&b, "\t\tkvKey, err := %s(F5JsonValue{Kind: F5JsonKindString, Str: kv.Key})\n\t\tif err != nil { return zero, err }\n", keyDec)
			fmt.Fprintf(&b, "\t\tkvVal, err := %s(kv.Val)\n\t\tif err != nil { return zero, err }\n", valDec)
			fmt.Fprintf(&b, "\t\tout = f5MapPut(out, kvKey, kvVal, %s)\n\t}\n", cmpFn)
		} else {
			fmt.Fprintf(&b, "\tif len(j.Fields) > 0 { return zero, %s.Errorf(\"Map JSON decode requires Utf8 key type\") }\n", f5fmt)
		}
		fmt.Fprintf(&b, "\treturn %s(out), nil\n", goT)
	case ir.TypeRecord:
		fMap := e.recordFieldMap(t)
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindObject { return zero, %s.Errorf(\"expected JSON object for Record\") }\n", f5fmt)
		b.WriteString("\tbyKey, err := f5AppJsonBuildObjMap(j.Fields)\n\tif err != nil { return zero, err }\n")
		fmt.Fprintf(&b, "\tvar out %s\n", goT)
		for _, f := range rt.Fields {
			goF := fMap[f.Name]
			jKey := f.Name
			if f.JsonName != "" {
				jKey = f.JsonName
			}
			ft := e.resolveAlias(f.Type)
			fDec := e.ensureAppJsonDecoder(f.Type, sp)
			if fDec == "" {
				return ""
			}
			fmt.Fprintf(&b, "\tif rawF, ok := byKey[%q]; !ok {\n", jKey)
			if ft != nil && ft.Kind == ir.TypeJsonPresence {
				fmt.Fprintf(&b, "\t\tout.%s = %s{State: F5JsonPresentMissing}\n", goF, e.goType(f.Type))
			} else if f.OmitIfMissing && ft != nil && ft.Kind == ir.TypeOption {
				fmt.Fprintf(&b, "\t\tout.%s = %s{Some: false}\n", goF, e.goType(f.Type))
			} else {
				fmt.Fprintf(&b, "\t\treturn zero, %s.Errorf(\"missing required JSON field %s\")\n", f5fmt, jKey)
			}
			b.WriteString("\t} else {\n")
			fmt.Fprintf(&b, "\t\tdv, err := %s(rawF)\n\t\tif err != nil { return zero, err }\n", fDec)
			fmt.Fprintf(&b, "\t\tout.%s = dv\n\t}\n", goF)
			if rt.JSONClosed {
				fmt.Fprintf(&b, "\tdelete(byKey, %q)\n", jKey)
			}
		}
		if rt.JSONClosed {
			fmt.Fprintf(&b, "\tif len(byKey) > 0 { return zero, %s.Errorf(\"undeclared JSON keys for Record\") }\n", f5fmt)
		}
		b.WriteString("\t_ = byKey\n\treturn out, nil\n")
	case ir.TypeChoice:
		if rt.JSONString {
			f5fmt := e.useImport("f5fmt", "fmt")
			fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindString { return zero, %s.Errorf(\"expected JSON string for Choice\") }\n", f5fmt)
			fmt.Fprintf(&b, "\tswitch j.Str {\n\tcase %s:\n\t\tzero.Tag = j.Str\n\t\treturn zero, nil\n\t}\n", quotedVariants(rt))
			fmt.Fprintf(&b, "\treturn zero, %s.Errorf(\"unknown Choice variant %%q\", j.Str)\n", f5fmt)
			break
		}
		meta := e.choiceMetaMap(t)
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif j.Kind != F5JsonKindObject { return zero, %s.Errorf(\"expected JSON object for Choice\") }\n", f5fmt)
		b.WriteString("\tbyKey, err := f5AppJsonBuildObjMap(j.Fields)\n\tif err != nil { return zero, err }\n")
		fmt.Fprintf(&b, "\tvNode, ok := byKey[\"variant\"]\n\tif !ok || vNode.Kind != F5JsonKindString { return zero, %s.Errorf(\"Choice JSON object missing string variant\") }\n", f5fmt)
		b.WriteString("\tswitch vNode.Str {\n")
		for _, vr := range rt.Variants {
			m := meta[vr.Name]
			hasTagJson := false
			for _, f := range m.Fields {
				jKey := f.Name
				if f.JsonName != "" {
					jKey = f.JsonName
				}
				if jKey == "tag" {
					hasTagJson = true
					break
				}
			}
			fmt.Fprintf(&b, "\tcase %q:\n", vr.Name)
			if !hasTagJson {
				fmt.Fprintf(&b, "\t\tif _, hasTag := byKey[\"tag\"]; hasTag { return zero, %s.Errorf(\"undeclared Choice key tag on %s\") }\n", f5fmt, vr.Name)
			}
			if m.PayloadStruct == "" {
				fmt.Fprintf(&b, "\t\treturn %s{Tag: %q}, nil\n", goT, vr.Name)
			} else {
				fmt.Fprintf(&b, "\t\tp := new(%s)\n", m.PayloadStruct)
				for _, f := range m.Fields {
					fg := m.FieldGo[f.Name]
					jKey := f.Name
					if f.JsonName != "" {
						jKey = f.JsonName
					}
					if jKey == "variant" {
						return e.jsonFail(sp, "choice variant %s field %q collides with JSON discriminator \"variant\"", vr.Name, f.Name)
					}
					ft := e.resolveAlias(f.Type)
					fDec := e.ensureAppJsonDecoder(f.Type, sp)
					if fDec == "" {
						return ""
					}
					fmt.Fprintf(&b, "\t\tif rawF, ok := byKey[%q]; !ok {\n", jKey)
					if ft != nil && ft.Kind == ir.TypeJsonPresence {
						fmt.Fprintf(&b, "\t\t\tp.%s = %s{State: F5JsonPresentMissing}\n", fg, e.goType(f.Type))
					} else if f.OmitIfMissing && ft != nil && ft.Kind == ir.TypeOption {
						fmt.Fprintf(&b, "\t\t\tp.%s = %s{Some: false}\n", fg, e.goType(f.Type))
					} else {
						fmt.Fprintf(&b, "\t\t\treturn zero, %s.Errorf(\"missing variant field %s\")\n", f5fmt, jKey)
					}
					b.WriteString("\t\t} else {\n")
					fmt.Fprintf(&b, "\t\t\tdv, err := %s(rawF)\n\t\t\tif err != nil { return zero, err }\n", fDec)
					fmt.Fprintf(&b, "\t\t\tp.%s = dv\n\t\t}\n", fg)
				}
				fmt.Fprintf(&b, "\t\treturn %s{Tag: %q, %s: p}, nil\n", goT, vr.Name, m.GoField)
			}
		}
		b.WriteString("\tdefault:\n")
		fmt.Fprintf(&b, "\t\treturn zero, %s.Errorf(\"unknown Choice variant %%q\", vNode.Str)\n", f5fmt)
		b.WriteString("\t}\n")
	default:
		return e.jsonFail(sp, "unsupported target type %s in json_decode", rt.Kind)
	}
	b.WriteString("}\n\n")
	e.typesBuf.WriteString(b.String())
	return fn
}

func emitAppJsonRuntimeHelpers(f5json, f5bytes, f5sort, f5io, f5fmt, f5math, f5strconv, f5utf8 string) string {
	return `func f5AppJsonValidFiniteNum(raw string) bool {
	n := len(raw)
	if n == 0 {
		return false
	}
	i := 0
	if raw[i] == '-' {
		i++
		if i >= n {
			return false
		}
	}
	if raw[i] == '0' {
		i++
	} else if raw[i] >= '1' && raw[i] <= '9' {
		for i < n && raw[i] >= '0' && raw[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < n && raw[i] == '.' {
		i++
		if i >= n || raw[i] < '0' || raw[i] > '9' {
			return false
		}
		for i < n && raw[i] >= '0' && raw[i] <= '9' {
			i++
		}
	}
	if i < n && (raw[i] == 'e' || raw[i] == 'E') {
		i++
		if i < n && (raw[i] == '+' || raw[i] == '-') {
			i++
		}
		if i >= n || raw[i] < '0' || raw[i] > '9' {
			return false
		}
		for i < n && raw[i] >= '0' && raw[i] <= '9' {
			i++
		}
	}
	if i != n {
		return false
	}
	fv, err := ` + f5strconv + `.ParseFloat(raw, 64)
	return err == nil && !` + f5math + `.IsNaN(fv) && !` + f5math + `.IsInf(fv, 0)
}

// f5AppJsonUnpairedSurrogate reports whether raw escapes half of a UTF-16 pair. No Unicode
// text can hold one, and encoding/json would silently replace it.
func f5AppJsonUnpairedSurrogate(raw []byte) bool {
	unit := func(i int) uint64 {
		if i+6 > len(raw) || raw[i] != '\\' || raw[i+1] != 'u' {
			return 0
		}
		v, _ := ` + f5strconv + `.ParseUint(string(raw[i+2:i+6]), 16, 16)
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

func f5AppJsonParseStrict(raw []byte) (F5JsonValue, error) {
	if !` + f5utf8 + `.Valid(raw) {
		return F5JsonValue{}, ` + f5fmt + `.Errorf("JSON input is not valid UTF-8")
	}
	if f5AppJsonUnpairedSurrogate(raw) {
		return F5JsonValue{}, ` + f5fmt + `.Errorf("JSON input escapes an unpaired surrogate")
	}
	dec := ` + f5json + `.NewDecoder(` + f5bytes + `.NewReader(raw))
	dec.UseNumber()
	jv, err := f5AppJsonDecodeNext(dec)
	if err != nil {
		return F5JsonValue{}, err
	}
	if _, err := dec.Token(); err != ` + f5io + `.EOF {
		return F5JsonValue{}, ` + f5fmt + `.Errorf("unexpected trailing content after JSON value")
	}
	return jv, nil
}

func f5AppJsonDecodeNext(dec *` + f5json + `.Decoder) (F5JsonValue, error) {
	tok, err := dec.Token()
	if err != nil {
		return F5JsonValue{}, err
	}
	switch t := tok.(type) {
	case nil:
		return F5JsonValue{Kind: F5JsonKindNull}, nil
	case bool:
		return F5JsonValue{Kind: F5JsonKindBool, Bool: t}, nil
	case ` + f5json + `.Number:
		f, _ := t.Float64()
		return F5JsonValue{Kind: F5JsonKindNumber, NumRaw: t.String(), Num: f}, nil
	case string:
		return F5JsonValue{Kind: F5JsonKindString, Str: t}, nil
	case ` + f5json + `.Delim:
		switch t {
		case '[':
			arr := make([]F5JsonValue, 0)
			for dec.More() {
				el, err := f5AppJsonDecodeNext(dec)
				if err != nil {
					return F5JsonValue{}, err
				}
				arr = append(arr, el)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != ` + f5json + `.Delim(']') {
				return F5JsonValue{}, ` + f5fmt + `.Errorf("unclosed JSON array")
			}
			return F5JsonValue{Kind: F5JsonKindArray, Array: arr}, nil
		case '{':
			kvs := make([]F5JsonKV, 0)
			seen := make(map[string]bool)
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return F5JsonValue{}, err
				}
				key, ok := kt.(string)
				if !ok {
					return F5JsonValue{}, ` + f5fmt + `.Errorf("JSON object key must be string")
				}
				if seen[key] {
					return F5JsonValue{}, ` + f5fmt + `.Errorf("duplicate JSON object key %q", key)
				}
				seen[key] = true
				val, err := f5AppJsonDecodeNext(dec)
				if err != nil {
					return F5JsonValue{}, err
				}
				kvs = append(kvs, F5JsonKV{Key: key, Val: val})
			}
			endTok, err := dec.Token()
			if err != nil || endTok != ` + f5json + `.Delim('}') {
				return F5JsonValue{}, ` + f5fmt + `.Errorf("unclosed JSON object")
			}
			` + f5sort + `.Slice(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })
			return F5JsonValue{Kind: F5JsonKindObject, Fields: kvs}, nil
		default:
			return F5JsonValue{}, ` + f5fmt + `.Errorf("unexpected JSON delimiter %q", t)
		}
	default:
		return F5JsonValue{}, ` + f5fmt + `.Errorf("unexpected JSON token %T", tok)
	}
}

func f5AppJsonCanonicalize(v F5JsonValue) F5JsonValue {
	switch v.Kind {
	case "", F5JsonKindNull, F5JsonKindMissing:
		return F5JsonValue{Kind: F5JsonKindNull}
	case F5JsonKindBool, F5JsonKindString:
		return v
	case F5JsonKindNumber:
		if v.NumRaw == "" && !` + f5math + `.IsNaN(v.Num) && !` + f5math + `.IsInf(v.Num, 0) {
			v.NumRaw = ` + f5strconv + `.FormatFloat(v.Num, 'g', -1, 64)
		}
		return v
	case F5JsonKindArray:
		arr := make([]F5JsonValue, len(v.Array))
		for i, el := range v.Array {
			arr[i] = f5AppJsonCanonicalize(el)
		}
		return F5JsonValue{Kind: F5JsonKindArray, Array: arr}
	case F5JsonKindObject:
		kvs := make([]F5JsonKV, 0, len(v.Fields))
		for _, kv := range v.Fields {
			kvs = append(kvs, F5JsonKV{Key: kv.Key, Val: f5AppJsonCanonicalize(kv.Val)})
		}
		` + f5sort + `.Slice(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })
		return F5JsonValue{Kind: F5JsonKindObject, Fields: kvs}
	default:
		return v
	}
}

func f5AppJsonWriteString(buf *` + f5bytes + `.Buffer, s string) error {
	if !` + f5utf8 + `.ValidString(s) {
		return ` + f5fmt + `.Errorf("invalid UTF-8 JSON string")
	}
	var tmp ` + f5bytes + `.Buffer
	enc := ` + f5json + `.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	b := tmp.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	buf.Write(b)
	return nil
}

func f5AppJsonWriteCanonical(buf *` + f5bytes + `.Buffer, v F5JsonValue) error {
	switch v.Kind {
	case "", F5JsonKindNull, F5JsonKindMissing:
		buf.WriteString("null")
		return nil
	case F5JsonKindBool:
		if v.Bool {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case F5JsonKindNumber:
		raw := v.NumRaw
		if raw == "" {
			if ` + f5math + `.IsNaN(v.Num) || ` + f5math + `.IsInf(v.Num, 0) {
				return ` + f5fmt + `.Errorf("cannot JSON-encode non-finite number")
			}
			raw = ` + f5strconv + `.FormatFloat(v.Num, 'g', -1, 64)
		} else if !f5AppJsonValidFiniteNum(raw) {
			return ` + f5fmt + `.Errorf("cannot JSON-encode invalid or non-finite number %q", raw)
		}
		buf.WriteString(raw)
		return nil
	case F5JsonKindString:
		return f5AppJsonWriteString(buf, v.Str)
	case F5JsonKindArray:
		buf.WriteByte('[')
		for i, el := range v.Array {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := f5AppJsonWriteCanonical(buf, el); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case F5JsonKindObject:
		kvs := append([]F5JsonKV(nil), v.Fields...)
		` + f5sort + `.Slice(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })
		buf.WriteByte('{')
		for i, kv := range kvs {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := f5AppJsonWriteString(buf, kv.Key); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := f5AppJsonWriteCanonical(buf, kv.Val); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	default:
		return ` + f5fmt + `.Errorf("unknown json kind %q", v.Kind)
	}
}

func f5AppJsonMarshalCanonical(v F5JsonValue) ([]byte, error) {
	var buf ` + f5bytes + `.Buffer
	if err := f5AppJsonWriteCanonical(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func f5AppJsonValidateBounds(v F5JsonValue, maxDepth, maxNodes uint64) error {
	var nodes uint64
	var walk func(cur F5JsonValue, depth uint64) error
	walk = func(cur F5JsonValue, depth uint64) error {
		if cur.Kind == F5JsonKindMissing {
			return ` + f5fmt + `.Errorf("JsonValue cannot hold Missing")
		}
		if maxDepth > 0 && depth > maxDepth {
			return ` + f5fmt + `.Errorf("json depth %d exceeds max %d", depth, maxDepth)
		}
		nodes++
		if maxNodes > 0 && nodes > maxNodes {
			return ` + f5fmt + `.Errorf("json nodes %d exceed max %d", nodes, maxNodes)
		}
		switch cur.Kind {
		case "", F5JsonKindNull, F5JsonKindBool:
			return nil
		case F5JsonKindNumber:
			raw := cur.NumRaw
			if raw == "" {
				if ` + f5math + `.IsNaN(cur.Num) || ` + f5math + `.IsInf(cur.Num, 0) {
					return ` + f5fmt + `.Errorf("non-finite JSON number")
				}
				raw = ` + f5strconv + `.FormatFloat(cur.Num, 'g', -1, 64)
			}
			if !f5AppJsonValidFiniteNum(raw) {
				return ` + f5fmt + `.Errorf("invalid or non-finite JSON number %q", raw)
			}
			return nil
		case F5JsonKindString:
			if !` + f5utf8 + `.ValidString(cur.Str) {
				return ` + f5fmt + `.Errorf("invalid UTF-8 in JSON string")
			}
			return nil
		case F5JsonKindArray:
			for _, el := range cur.Array {
				if err := walk(el, depth+1); err != nil {
					return err
				}
			}
			return nil
		case F5JsonKindObject:
			seen := make(map[string]bool, len(cur.Fields))
			for _, kv := range cur.Fields {
				if !` + f5utf8 + `.ValidString(kv.Key) {
					return ` + f5fmt + `.Errorf("invalid UTF-8 in JSON object key")
				}
				if seen[kv.Key] {
					return ` + f5fmt + `.Errorf("duplicate JSON object key %q", kv.Key)
				}
				seen[kv.Key] = true
				if err := walk(kv.Val, depth+1); err != nil {
					return err
				}
			}
			return nil
		default:
			return ` + f5fmt + `.Errorf("unknown JSON kind %q", cur.Kind)
		}
	}
	return walk(v, 1)
}

func f5AppJsonBuildObjMap(fields []F5JsonKV) (map[string]F5JsonValue, error) {
	m := make(map[string]F5JsonValue, len(fields))
	for _, kv := range fields {
		if kv.Val.Kind == F5JsonKindMissing {
			continue
		}
		if _, dup := m[kv.Key]; dup {
			return nil, ` + f5fmt + `.Errorf("duplicate JSON object key %q", kv.Key)
		}
		m[kv.Key] = kv.Val
	}
	return m, nil
}

`
}

func emitAppJsonPresenceHelper() string {
	return `func f5AppJsonPresenceTyped[T any](v F5JsonValue, field string, dec func(F5JsonValue) (T, error)) F5JsonPresence[T] {
	fv, ok := f5JsonLookup(v, field)
	if !ok {
		return F5JsonPresence[T]{State: F5JsonPresentMissing}
	}
	if fv.Kind == F5JsonKindNull {
		return F5JsonPresence[T]{State: F5JsonPresentNull}
	}
	out, err := dec(fv)
	if err != nil {
		panic(F5TrapError{Code: "F5-JSON", Message: err.Error()})
	}
	return F5JsonPresence[T]{State: F5JsonPresentValue, Val: out}
}

`
}

func emitAppJsonOptionHelper() string {
	return `func f5AppJsonOptionField[T any](v F5JsonValue, field string, dec func(F5JsonValue) (T, error)) F5Option[T] {
	fv, ok := f5JsonLookup(v, field)
	if !ok || fv.Kind == F5JsonKindNull {
		return F5Option[T]{Some: false}
	}
	out, err := dec(fv)
	if err != nil {
		return F5Option[T]{Some: false}
	}
	return F5Option[T]{Some: true, Val: out}
}

`
}

func emitAppJsonFixedHelpers(f5big, f5fmt, f5strconv, f5strings string) string {
	return `func f5AppJsonFormatFixed(unscaled int64, scale uint8) string {
	if scale == 0 {
		return ` + f5strconv + `.FormatInt(unscaled, 10)
	}
	neg := unscaled < 0
	var mag uint64
	if neg {
		mag = uint64(-(unscaled + 1)) + 1
	} else {
		mag = uint64(unscaled)
	}
	s := ` + f5strconv + `.FormatUint(mag, 10)
	sc := int(scale)
	if len(s) <= sc {
		s = ` + f5strings + `.Repeat("0", sc-len(s)+1) + s
	}
	split := len(s) - sc
	res := s[:split] + "." + s[split:]
	if neg {
		res = "-" + res
	}
	return res
}

func f5AppJsonParseFixed(lex string, scale, prec uint8, rnd string) (F5Fixed, error) {
	if len(lex) > 4096 {
		return 0, ` + f5fmt + `.Errorf("decimal literal too long")
	}
	if idx := ` + f5strings + `.IndexAny(lex, "eE"); idx >= 0 {
		exp, err := ` + f5strconv + `.Atoi(lex[idx+1:])
		if err != nil || exp > 1000 || exp < -1000 {
			return 0, ` + f5fmt + `.Errorf("decimal exponent out of range %q", lex)
		}
	}
	rat, ok := new(` + f5big + `.Rat).SetString(lex)
	if !ok {
		return 0, ` + f5fmt + `.Errorf("invalid decimal %q", lex)
	}
	scaledNum := new(` + f5big + `.Int).Mul(rat.Num(), f5Pow10Big(scale))
	q, err := f5DivRoundBig(scaledNum, rat.Denom(), rnd)
	if err != nil {
		return 0, err
	}
	minB, maxB := f5FixedBounds(prec)
	if q.Cmp(minB) < 0 || q.Cmp(maxB) > 0 {
		return 0, ` + f5fmt + `.Errorf("fixed value out of range for precision %d", prec)
	}
	return F5Fixed(q.Int64()), nil
}

`
}
