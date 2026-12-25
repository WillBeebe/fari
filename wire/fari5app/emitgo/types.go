package emitgo

import (
	"fmt"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (e *emitter) resolveAlias(t *ir.Type) *ir.Type {
	seen := make(map[string]bool)
	cur := t
	for cur != nil && cur.Kind == ir.TypeNamed {
		if seen[cur.Name] {
			return cur
		}
		seen[cur.Name] = true
		td := e.prog.LookupType(cur.Name)
		if td == nil || td.Body == nil || td.Opaque || len(td.Params) > 0 {
			return cur
		}
		if td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice {
			return td.Body
		}
		cur = td.Body
	}
	return cur
}

func (e *emitter) canonicalTypeKey(t *ir.Type) string {
	if t == nil {
		return "Unit"
	}
	rt := e.resolveAlias(t)
	if rt == nil {
		return "Unit"
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool, ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return string(rt.Kind)
	case ir.TypeFixed:
		return fmt.Sprintf("Fixed_%d_%d_%s", rt.Scale, rt.Precision, rt.Rounding)
	case ir.TypeFloat64:
		if rt.Float != nil {
			return fmt.Sprintf("Float64_%s_%s_%s", rt.Float.NaN, rt.Float.Inf, rt.Float.Rounding)
		}
		return "Float64"
	case ir.TypeTimestamp:
		return "Timestamp_" + string(rt.Unit)
	case ir.TypeDuration:
		return "Duration_" + string(rt.Unit)
	case ir.TypeUtf8:
		return "Utf8"
	case ir.TypeBytes:
		return "Bytes"
	case ir.TypeSeq:
		return "Seq[" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeMap:
		return "Map[" + e.canonicalTypeKey(rt.Key) + "," + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeSet:
		return "Set[" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeQueue:
		return "Queue[" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypePQueue:
		return "PQueue[" + e.canonicalTypeKey(rt.Elem) + "," + e.canonicalTypeKey(rt.Priority) + "," + string(rt.Order) + "]"
	case ir.TypeArena:
		return "Arena[" + rt.Name + ":" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeRef:
		return "Ref[" + rt.Name + ":" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeOption:
		return "Option[" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeResult:
		return "Result[" + e.canonicalTypeKey(rt.Elem) + "," + e.canonicalTypeKey(rt.Err) + "]"
	case ir.TypeJsonValue:
		return "JsonValue"
	case ir.TypeJsonPresence:
		return "JsonPresence[" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeTicket:
		return "Ticket[" + rt.EffectName + ":" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeActorRef:
		return "ActorRef[" + rt.Name + ":" + e.canonicalTypeKey(rt.Msg) + "->" + e.canonicalTypeKey(rt.Reply) + "]"
	case ir.TypeContinuation:
		return "Continuation[" + rt.Name + ":" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeChannel:
		return "Channel[" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeTuple:
		parts := make([]string, len(rt.Elems))
		for i, el := range rt.Elems {
			parts[i] = e.canonicalTypeKey(el)
		}
		return "Tuple[" + strings.Join(parts, ",") + "]"
	case ir.TypeRecord:
		if nm := e.namedBodies[rt]; nm != "" {
			return "NamedRecord:" + nm
		}
		if rt.Name != "" && e.typeNames[rt.Name] != "" {
			return "NamedRecord:" + rt.Name
		}
		parts := make([]string, len(rt.Fields))
		for i, f := range rt.Fields {
			parts[i] = fmt.Sprintf("%s:%s:%s:%v", f.Name, f.JsonName, e.canonicalTypeKey(f.Type), f.OmitIfMissing)
		}
		return "Record[" + rt.Name + "{" + strings.Join(parts, ";") + "}]"
	case ir.TypeChoice:
		if nm := e.namedBodies[rt]; nm != "" {
			return "NamedChoice:" + nm
		}
		if rt.Name != "" && e.typeNames[rt.Name] != "" {
			return "NamedChoice:" + rt.Name
		}
		parts := make([]string, len(rt.Variants))
		for i, v := range rt.Variants {
			fparts := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				fparts[j] = fmt.Sprintf("%s:%s", f.Name, e.canonicalTypeKey(f.Type))
			}
			parts[i] = fmt.Sprintf("%d:%s(%s)", v.Tag, v.Name, strings.Join(fparts, ","))
		}
		return "Choice[" + rt.Name + "{" + strings.Join(parts, "|") + "}]"
	case ir.TypeNamed:
		if len(rt.Elems) > 0 {
			args := make([]string, len(rt.Elems))
			for i, el := range rt.Elems {
				args[i] = e.canonicalTypeKey(el)
			}
			return "Named:" + rt.Name + "[" + strings.Join(args, ",") + "]"
		}
		return "Named:" + rt.Name
	case ir.TypeVar:
		return "Var:" + rt.Name
	case ir.TypeClosure:
		pStrs := make([]string, len(rt.Params))
		for i, p := range rt.Params {
			pStrs[i] = e.canonicalTypeKey(p)
		}
		return fmt.Sprintf("Closure(%s)->%s:%v:%s", strings.Join(pStrs, ","), e.canonicalTypeKey(rt.Return), rt.Once, rt.Effects.String())
	case ir.TypeMillion8:
		return "Million8<" + rt.Name + ">"
	default:
		return string(rt.Kind)
	}
}

func classifyGoTypeShape(kind ir.TypeKind, tupleArity int) (kindClass, goName, helper string) {
	switch kind {
	case ir.TypeUnit, ir.TypeNever:
		return "direct", "F5Unit", "unit"
	case ir.TypeBool:
		return "direct", "bool", ""
	case ir.TypeInt8:
		return "direct", "int8", ""
	case ir.TypeInt16:
		return "direct", "int16", ""
	case ir.TypeInt32:
		return "direct", "int32", ""
	case ir.TypeInt64:
		return "direct", "int64", ""
	case ir.TypeUInt8:
		return "direct", "uint8", ""
	case ir.TypeUInt16:
		return "direct", "uint16", ""
	case ir.TypeUInt32:
		return "direct", "uint32", ""
	case ir.TypeUInt64:
		return "direct", "uint64", ""
	case ir.TypeFixed:
		return "direct", "F5Fixed", "fixed"
	case ir.TypeFloat64:
		return "direct", "float64", ""
	case ir.TypeTimestamp:
		return "direct", "F5Timestamp", "time"
	case ir.TypeDuration:
		return "direct", "F5Duration", "time"
	case ir.TypeUtf8:
		return "direct", "string", ""
	case ir.TypeBytes:
		return "direct", "[]byte", ""
	case ir.TypeSeq:
		return "seq", "", ""
	case ir.TypeMap:
		return "wrap2", "F5Map", "map"
	case ir.TypeSet:
		return "wrap1", "F5Set", "set"
	case ir.TypeQueue:
		return "wrap1", "F5Queue", "queue"
	case ir.TypePQueue:
		return "pqueue", "", "pqueue"
	case ir.TypeArena:
		return "wrap1", "F5Arena", "arena"
	case ir.TypeRef:
		return "wrap1", "F5Ref", "arena"
	case ir.TypeOption:
		return "wrap1", "F5Option", "option"
	case ir.TypeResult:
		return "result", "", "result"
	case ir.TypeJsonValue:
		return "direct", "F5JsonValue", "json"
	case ir.TypeJsonPresence:
		return "wrap1", "F5JsonPresence", "json"
	case ir.TypeTuple:
		if tupleArity == 0 {
			return "direct", "F5Unit", "unit"
		}
		if tupleArity == 1 {
			return "tuple1", "", ""
		}
		return "tupleN", "", ""
	case ir.TypeNamed:
		return "named", "", ""
	case ir.TypeVar:
		return "var", "", ""
	case ir.TypeRecord:
		return "record", "", ""
	case ir.TypeChoice:
		return "choice", "", ""
	case ir.TypeClosure:
		return "closure", "", ""
	case ir.TypeTicket:
		return "wrap1", "F5Ticket", "p2p3types"
	case ir.TypeActorRef:
		return "actor_ref", "", "p2p3types"
	case ir.TypeContinuation:
		return "wrap1", "F5Continuation", "p2p3types"
	case ir.TypeChannel:
		return "wrap1", "F5Channel", "p2p3types"
	case ir.TypeMillionID:
		return "direct", "F5MillionID", "million8"
	case ir.TypeMillion8:
		return "direct", "F5Million8", "million8"
	case ir.TypeBandBin:
		return "direct", "F5BandBin", "million8"
	case ir.TypeLevelCode:
		return "direct", "F5LevelCode", "million8"
	default:
		return "direct", "F5Unit", "unit"
	}
}

func (e *emitter) goType(t *ir.Type) string {
	if t == nil {
		e.useHelper("unit")
		return "F5Unit"
	}
	kindClass, goName, helper := classifyGoTypeShape(t.Kind, len(t.Elems))
	if helper != "" {
		e.useHelper(helper)
	}
	switch kindClass {
	case "direct":
		return goName
	case "wrap1":
		return fmt.Sprintf("%s[%s]", goName, e.goType(t.Elem))
	case "wrap2":
		return fmt.Sprintf("%s[%s, %s]", goName, e.goType(t.Key), e.goType(t.Elem))
	case "seq":
		return "[]" + e.goType(t.Elem)
	case "pqueue":
		prioT := t.Priority
		if prioT == nil {
			prioT = t.Elem
		}
		return fmt.Sprintf("F5PQueue[%s, %s]", e.goType(t.Elem), e.goType(prioT))
	case "result":
		return fmt.Sprintf("F5Result[%s, %s]", e.goType(t.Elem), e.goType(t.Err))
	case "tuple1":
		return e.goType(t.Elems[0])
	case "tupleN":
		e.tupleArities[len(t.Elems)] = true
		args := make([]string, len(t.Elems))
		for i, el := range t.Elems {
			args[i] = e.goType(el)
		}
		return fmt.Sprintf("F5Tuple%d[%s]", len(t.Elems), strings.Join(args, ", "))
	case "named":
		td := e.prog.LookupType(t.Name)
		if td != nil {
			if !td.Opaque && td.Body != nil && len(td.Params) == 0 && td.Body.Kind != ir.TypeRecord && td.Body.Kind != ir.TypeChoice {
				if e.typeNames[t.Name] != "" {
					return e.typeNames[t.Name]
				}
				return e.goType(td.Body)
			}
			if e.typeNames[t.Name] != "" {
				if len(t.Elems) > 0 {
					args := make([]string, len(t.Elems))
					for i, el := range t.Elems {
						args[i] = e.goType(el)
					}
					return fmt.Sprintf("%s[%s]", e.typeNames[t.Name], strings.Join(args, ", "))
				}
				return e.typeNames[t.Name]
			}
		}
		return toSafeFrag(t.Name)
	case "var":
		return toSafeFrag(t.Name)
	case "record":
		if nm := e.namedBodies[t]; nm != "" && e.typeNames[nm] != "" {
			e.ensureNamedStructBodyEmitted(nm, t)
			return e.typeNames[nm]
		}
		if t.Name != "" && e.typeNames[t.Name] != "" {
			e.ensureNamedStructBodyEmitted(t.Name, t)
			return e.typeNames[t.Name]
		}
		key := e.canonicalTypeKey(t)
		if name, ok := e.anonTypes[key]; ok {
			return name
		}
		name := e.allocTopName("f5Rec_"+toSafeFrag(t.Name)+fmt.Sprintf("_%d", e.allocID()), false)
		e.anonTypes[key] = name
		e.emitRecordDecl(name, t, nil)
		return name
	case "choice":
		if nm := e.namedBodies[t]; nm != "" && e.typeNames[nm] != "" {
			e.ensureNamedStructBodyEmitted(nm, t)
			return e.typeNames[nm]
		}
		if t.Name != "" && e.typeNames[t.Name] != "" {
			e.ensureNamedStructBodyEmitted(t.Name, t)
			return e.typeNames[t.Name]
		}
		key := e.canonicalTypeKey(t)
		if name, ok := e.anonTypes[key]; ok {
			return name
		}
		name := e.allocTopName("f5Choice_"+toSafeFrag(t.Name)+fmt.Sprintf("_%d", e.allocID()), false)
		e.anonTypes[key] = name
		e.emitChoiceDecl(name, t, nil)
		return name
	case "closure":
		return e.ensureClosureType(t)
	case "actor_ref":
		return fmt.Sprintf("F5ActorRef[%s, %s]", e.goType(t.Msg), e.goType(t.Reply))
	default:
		e.useHelper("unit")
		return "F5Unit"
	}
}

func (e *emitter) closureSigKey(params []*ir.Type, ret *ir.Type, eff ir.EffectRow, once bool) string {
	ps := make([]string, len(params))
	for i, p := range params {
		ps[i] = e.canonicalTypeKey(p)
	}
	// Closure values with the same signature & effects share one carrier type (tagged union over ClosureTags).
	// `Once` discipline is verified statically and enforced at runtime per value instance if needed.
	_ = once
	return fmt.Sprintf("(%s)->%s:%s", strings.Join(ps, ","), e.canonicalTypeKey(ret), eff.String())
}

func (e *emitter) ensureClosureType(t *ir.Type) string {
	sigKey := e.closureSigKey(t.Params, t.Return, t.Effects, t.Once)
	if _, ok := e.closureSigTypes[sigKey]; !ok {
		e.closureSigTypes[sigKey] = t
	}
	if name, ok := e.closureSigs[sigKey]; ok {
		return name
	}
	name := e.allocTopName(fmt.Sprintf("f5ClosureSig_%d", e.allocID()), false)
	e.closureSigs[sigKey] = name

	var b strings.Builder
	f5json := e.useImport("f5json", "encoding/json")
	_ = f5json

	var paramList []string
	if !t.Effects.IsPure() {
		paramList = append(paramList, "rt *f5Runtime")
		e.needsP2P3Runtime = true
	}
	paramList = append(paramList, "f5Depth int")
	for i, p := range t.Params {
		paramList = append(paramList, fmt.Sprintf("p%d %s", i, e.goType(p)))
	}
	retGo := e.goType(t.Return)

	fmt.Fprintf(&b, "type %s struct {\n", name)
	fmt.Fprintf(&b, "\tTag string `json:\"tag\"`\n")
	fmt.Fprintf(&b, "\tEnv %s.RawMessage `json:\"env,omitempty\"`\n", f5json)
	fmt.Fprintf(&b, "\tOnce bool `json:\"once,omitempty\"`\n")
	fmt.Fprintf(&b, "\tused *bool\n")
	fmt.Fprintf(&b, "\tfn func(%s) %s\n", strings.Join(paramList, ", "), retGo)
	b.WriteString("}\n\n")
	e.typesBuf.WriteString(b.String())
	return name
}

func (e *emitter) ensureNamedStructBodyEmitted(name string, t *ir.Type) {
	if e.emittedAnon[name] {
		return
	}
	e.emittedAnon[name] = true
	goName := e.typeNames[name]
	td := e.prog.LookupType(name)
	var typeParams []string
	if td != nil {
		typeParams = td.Params
	}
	switch t.Kind {
	case ir.TypeRecord:
		e.emitRecordDecl(goName, t, typeParams)
	case ir.TypeChoice:
		e.emitChoiceDecl(goName, t, typeParams)
	}
}

func (e *emitter) emitDeclaredTypes() {
	for _, td := range e.prog.Types {
		goName := e.typeNames[td.Name]
		if td.Opaque && td.Body == nil {
			fmt.Fprintf(&e.typesBuf, "type %s struct{}\n\n", goName)
			continue
		}
		if td.Body == nil {
			continue
		}
		if td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice {
			e.ensureNamedStructBodyEmitted(td.Name, td.Body)
			continue
		}
		bodyGo := e.goType(td.Body)
		tp := ""
		if len(td.Params) > 0 {
			ps := make([]string, len(td.Params))
			for i, p := range td.Params {
				ps[i] = toSafeFrag(p) + " any"
			}
			tp = "[" + strings.Join(ps, ", ") + "]"
		}
		if td.Opaque {
			fmt.Fprintf(&e.typesBuf, "type %s%s %s\n\n", goName, tp, bodyGo)
		} else {
			fmt.Fprintf(&e.typesBuf, "type %s%s = %s\n\n", goName, tp, bodyGo)
		}
	}
}

func (e *emitter) recordFieldMap(t *ir.Type) map[string]string {
	key := e.canonicalTypeKey(t)
	if m, ok := e.recordFields[key]; ok {
		return m
	}
	rt := e.resolveAlias(t)
	if rt == nil || rt.Kind != ir.TypeRecord {
		return nil
	}
	// Populate fields deterministically.
	m := make(map[string]string, len(rt.Fields))
	used := map[string]bool{}
	for _, f := range rt.Fields {
		cand := toExportedIdent(f.Name)
		name := cand
		for k := 2; used[name] || name == "MarshalJSON" || name == "UnmarshalJSON"; k++ {
			name = fmt.Sprintf("%s_%d", cand, k)
		}
		used[name] = true
		m[f.Name] = name
	}
	e.recordFields[key] = m
	return m
}

func (e *emitter) choiceMetaMap(t *ir.Type) map[string]choiceVariantMeta {
	key := e.canonicalTypeKey(t)
	if m, ok := e.choiceMeta[key]; ok {
		return m
	}
	// Ensure type is registered/emitted first if needed.
	_ = e.goType(t)
	if m, ok := e.choiceMeta[key]; ok {
		return m
	}
	return nil
}

func (e *emitter) emitRecordDecl(goName string, t *ir.Type, typeParams []string) {
	key := e.canonicalTypeKey(t)
	fMap := e.recordFieldMap(t)

	tpDecl := ""
	tpUse := ""
	if len(typeParams) > 0 {
		decls := make([]string, len(typeParams))
		uses := make([]string, len(typeParams))
		for i, p := range typeParams {
			sp := toSafeFrag(p)
			decls[i] = sp + " any"
			uses[i] = sp
		}
		tpDecl = "[" + strings.Join(decls, ", ") + "]"
		tpUse = "[" + strings.Join(uses, ", ") + "]"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "type %s%s struct {\n", goName, tpDecl)
	needsCustomJSON := false
	for _, f := range t.Fields {
		goF := fMap[f.Name]
		fGoT := e.goType(f.Type)
		jName := f.JsonName
		if jName == "" {
			jName = f.Name
		}
		rt := e.resolveAlias(f.Type)
		if f.OmitIfMissing || (rt != nil && rt.Kind == ir.TypeJsonPresence) {
			needsCustomJSON = true
		}
		fmt.Fprintf(&b, "\t%s %s `json:%q`\n", goF, fGoT, jName)
	}
	b.WriteString("}\n\n")

	// Custom JSON handling when any field is OmitIfMissing or JsonPresence, ensuring absent vs null fidelity.
	if needsCustomJSON {
		f5json := e.useImport("f5json", "encoding/json")
		f5fmt := e.useImport("f5fmt", "fmt")
		e.useHelper("json")

		fmt.Fprintf(&b, "func (r %s%s) MarshalJSON() ([]byte, error) {\n", goName, tpUse)
		fmt.Fprintf(&b, "\tm := make(map[string]%s.RawMessage, %d)\n", f5json, len(t.Fields))
		for _, f := range t.Fields {
			goF := fMap[f.Name]
			jName := f.JsonName
			if jName == "" {
				jName = f.Name
			}
			rt := e.resolveAlias(f.Type)
			if rt != nil && rt.Kind == ir.TypeJsonPresence {
				fmt.Fprintf(&b, "\tswitch r.%s.State {\n", goF)
				fmt.Fprintf(&b, "\tcase F5JsonPresentMissing:\n")
				if !f.OmitIfMissing {
					fmt.Fprintf(&b, "\t\tm[%q] = %s.RawMessage(\"null\")\n", jName, f5json)
				}
				fmt.Fprintf(&b, "\tcase F5JsonPresentNull:\n")
				fmt.Fprintf(&b, "\t\tm[%q] = %s.RawMessage(\"null\")\n", jName, f5json)
				fmt.Fprintf(&b, "\tdefault:\n")
				fmt.Fprintf(&b, "\t\traw, err := %s.Marshal(r.%s.Val)\n", f5json, goF)
				b.WriteString("\t\tif err != nil { return nil, err }\n")
				fmt.Fprintf(&b, "\t\tm[%q] = raw\n", jName)
				b.WriteString("\t}\n")
			} else if f.OmitIfMissing {
				omitCond := ""
				switch {
				case rt != nil && rt.Kind == ir.TypeOption:
					omitCond = fmt.Sprintf("r.%s.Some", goF)
				case rt != nil && rt.Kind == ir.TypeJsonValue:
					omitCond = fmt.Sprintf("r.%s.Kind != F5JsonKindMissing", goF)
				case rt != nil && (rt.Kind == ir.TypeSeq || rt.Kind == ir.TypeBytes || rt.Kind == ir.TypeUtf8):
					omitCond = fmt.Sprintf("len(r.%s) > 0", goF)
				case rt != nil && rt.Kind == ir.TypeMap:
					omitCond = fmt.Sprintf("len(r.%s.Entries) > 0", goF)
				case rt != nil && (rt.Kind == ir.TypeSet || rt.Kind == ir.TypeQueue || rt.Kind == ir.TypePQueue):
					omitCond = fmt.Sprintf("len(r.%s.Items) > 0", goF)
				default:
					f5ref := e.useImport("f5reflect", "reflect")
					omitCond = fmt.Sprintf("!%s.ValueOf(r.%s).IsZero()", f5ref, goF)
				}
				fmt.Fprintf(&b, "\tif %s {\n", omitCond)
				fmt.Fprintf(&b, "\t\traw, err := %s.Marshal(r.%s)\n", f5json, goF)
				b.WriteString("\t\tif err != nil { return nil, err }\n")
				fmt.Fprintf(&b, "\t\tm[%q] = raw\n", jName)
				b.WriteString("\t}\n")
			} else {
				fmt.Fprintf(&b, "\tif raw, err := %s.Marshal(r.%s); err != nil {\n\t\treturn nil, err\n\t} else {\n\t\tm[%q] = raw\n\t}\n", f5json, goF, jName)
			}
		}
		fmt.Fprintf(&b, "\treturn %s.Marshal(m)\n", f5json)
		b.WriteString("}\n\n")

		fmt.Fprintf(&b, "func (r *%s%s) UnmarshalJSON(data []byte) error {\n", goName, tpUse)
		fmt.Fprintf(&b, "\tvar raw map[string]%s.RawMessage\n", f5json)
		fmt.Fprintf(&b, "\tif err := %s.Unmarshal(data, &raw); err != nil { return err }\n", f5json)
		for _, f := range t.Fields {
			goF := fMap[f.Name]
			jName := f.JsonName
			if jName == "" {
				jName = f.Name
			}
			rt := e.resolveAlias(f.Type)
			if rt != nil && rt.Kind == ir.TypeJsonPresence {
				fmt.Fprintf(&b, "\tif vRaw, ok := raw[%q]; !ok {\n", jName)
				fmt.Fprintf(&b, "\t\tr.%s = F5JsonPresence[%s]{State: F5JsonPresentMissing}\n", goF, e.goType(rt.Elem))
				fmt.Fprintf(&b, "\t} else if string(vRaw) == \"null\" {\n")
				fmt.Fprintf(&b, "\t\tr.%s = F5JsonPresence[%s]{State: F5JsonPresentNull}\n", goF, e.goType(rt.Elem))
				fmt.Fprintf(&b, "\t} else {\n")
				fmt.Fprintf(&b, "\t\tvar vv %s\n", e.goType(rt.Elem))
				fmt.Fprintf(&b, "\t\tif err := %s.Unmarshal(vRaw, &vv); err != nil { return err }\n", f5json)
				fmt.Fprintf(&b, "\t\tr.%s = F5JsonPresence[%s]{State: F5JsonPresentValue, Val: vv}\n", goF, e.goType(rt.Elem))
				b.WriteString("\t}\n")
			} else if f.OmitIfMissing {
				fmt.Fprintf(&b, "\tif vRaw, ok := raw[%q]; ok {\n", jName)
				fmt.Fprintf(&b, "\t\tif err := %s.Unmarshal(vRaw, &r.%s); err != nil { return err }\n", f5json, goF)
				if rt != nil && rt.Kind == ir.TypeJsonValue {
					fmt.Fprintf(&b, "\t} else {\n\t\tr.%s = F5JsonValue{Kind: F5JsonKindMissing}\n", goF)
				}
				b.WriteString("\t}\n")
			} else {
				fmt.Fprintf(&b, "\tif vRaw, ok := raw[%q]; ok {\n", jName)
				fmt.Fprintf(&b, "\t\tif err := %s.Unmarshal(vRaw, &r.%s); err != nil { return err }\n", f5json, goF)
				fmt.Fprintf(&b, "\t} else {\n")
				fmt.Fprintf(&b, "\t\treturn %s.Errorf(\"missing required field %s\")\n", f5fmt, jName)
				b.WriteString("\t}\n")
			}
		}
		b.WriteString("\treturn nil\n}\n\n")
	}
	e.recordFields[key] = fMap
	e.typesBuf.WriteString(b.String())
}

func (e *emitter) emitChoiceDecl(goName string, t *ir.Type, typeParams []string) {
	key := e.canonicalTypeKey(t)
	vMeta := make(map[string]choiceVariantMeta, len(t.Variants))

	tpDecl := ""
	tpUse := ""
	if len(typeParams) > 0 {
		decls := make([]string, len(typeParams))
		uses := make([]string, len(typeParams))
		for i, p := range typeParams {
			sp := toSafeFrag(p)
			decls[i] = sp + " any"
			uses[i] = sp
		}
		tpDecl = "[" + strings.Join(decls, ", ") + "]"
		tpUse = "[" + strings.Join(uses, ", ") + "]"
	}

	var b strings.Builder
	usedTop := map[string]bool{"Tag": true, "MarshalJSON": true, "UnmarshalJSON": true}

	// Emit payload structs for variants that carry fields.
	for idx, v := range t.Variants {
		tagNum := v.Tag
		if tagNum == 0 {
			tagNum = uint32(idx + 1)
		}
		goField := toExportedIdent(v.Name)
		for k := 2; usedTop[goField]; k++ {
			goField = fmt.Sprintf("%s_%d", goField, k)
		}
		usedTop[goField] = true

		fGoMap := make(map[string]string, len(v.Fields))
		var payloadStruct string
		if len(v.Fields) > 0 {
			payloadStruct = fmt.Sprintf("%s_%sData", goName, toExportedIdent(v.Name))
			for e.usedTopNames[payloadStruct] {
				payloadStruct = fmt.Sprintf("%s_%d", payloadStruct, e.allocID())
			}
			e.usedTopNames[payloadStruct] = true

			fmt.Fprintf(&b, "type %s%s struct {\n", payloadStruct, tpDecl)
			usedF := map[string]bool{}
			for _, f := range v.Fields {
				fn := toExportedIdent(f.Name)
				for k := 2; usedF[fn]; k++ {
					fn = fmt.Sprintf("%s_%d", fn, k)
				}
				usedF[fn] = true
				fGoMap[f.Name] = fn
				jName := f.JsonName
				if jName == "" {
					jName = f.Name
				}
				fmt.Fprintf(&b, "\t%s %s `json:%q`\n", fn, e.goType(f.Type), jName)
			}
			b.WriteString("}\n\n")
		}
		vMeta[v.Name] = choiceVariantMeta{
			IRName:        v.Name,
			TagNum:        tagNum,
			GoField:       goField,
			PayloadStruct: payloadStruct,
			Fields:        v.Fields,
			FieldGo:       fGoMap,
		}
	}

	fmt.Fprintf(&b, "type %s%s struct {\n", goName, tpDecl)
	b.WriteString("\tTag string `json:\"tag\"`\n")
	for _, v := range t.Variants {
		m := vMeta[v.Name]
		if m.PayloadStruct != "" {
			fmt.Fprintf(&b, "\t%s *%s%s `json:%q`\n", m.GoField, m.PayloadStruct, tpUse, strings.ToLower(v.Name)+",omitempty")
		}
	}
	b.WriteString("}\n\n")

	// Emit canonical JSON codec (`{"tag": "<Variant>", "fields": {...}}`) for strict variant tag validation.
	f5json := e.useImport("f5json", "encoding/json")
	f5fmt := e.useImport("f5fmt", "fmt")

	fmt.Fprintf(&b, "func (c %s%s) MarshalJSON() ([]byte, error) {\n", goName, tpUse)
	b.WriteString("\tswitch c.Tag {\n")
	for _, v := range t.Variants {
		m := vMeta[v.Name]
		fmt.Fprintf(&b, "\tcase %q:\n", v.Name)
		if m.PayloadStruct == "" {
			fmt.Fprintf(&b, "\t\treturn %s.Marshal(struct{ Tag string `json:\"tag\"` }{Tag: c.Tag})\n", f5json)
		} else {
			fmt.Fprintf(&b, "\t\treturn %s.Marshal(struct{ Tag string `json:\"tag\"`; Fields *%s%s `json:\"fields,omitempty\"` }{Tag: c.Tag, Fields: c.%s})\n", f5json, m.PayloadStruct, tpUse, m.GoField)
		}
	}
	b.WriteString("\tdefault:\n")
	fmt.Fprintf(&b, "\t\treturn nil, %s.Errorf(\"invalid variant tag %%q for %s\", c.Tag)\n", f5fmt, t.Name)
	b.WriteString("\t}\n}\n\n")

	fmt.Fprintf(&b, "func (c *%s%s) UnmarshalJSON(data []byte) error {\n", goName, tpUse)
	fmt.Fprintf(&b, "\tvar env struct { Tag string `json:\"tag\"`; Fields %s.RawMessage `json:\"fields\"` }\n", f5json)
	fmt.Fprintf(&b, "\tif err := %s.Unmarshal(data, &env); err != nil { return err }\n", f5json)
	fmt.Fprintf(&b, "\t*c = %s%s{Tag: env.Tag}\n", goName, tpUse)
	b.WriteString("\tswitch env.Tag {\n")
	for _, v := range t.Variants {
		m := vMeta[v.Name]
		fmt.Fprintf(&b, "\tcase %q:\n", v.Name)
		if m.PayloadStruct != "" {
			fmt.Fprintf(&b, "\t\tvar f %s%s\n", m.PayloadStruct, tpUse)
			fmt.Fprintf(&b, "\t\tif len(env.Fields) == 0 || string(env.Fields) == \"null\" { return %s.Errorf(\"variant %s.%s requires fields\") }\n", f5fmt, t.Name, v.Name)
			fmt.Fprintf(&b, "\t\tif err := %s.Unmarshal(env.Fields, &f); err != nil { return err }\n", f5json)
			fmt.Fprintf(&b, "\t\tc.%s = &f\n", m.GoField)
		}
		b.WriteString("\t\treturn nil\n")
	}
	b.WriteString("\tdefault:\n")
	fmt.Fprintf(&b, "\t\treturn %s.Errorf(\"unknown variant tag %%q for %s\", env.Tag)\n", f5fmt, t.Name)
	b.WriteString("\t}\n}\n\n")

	// Convenience constructors for Choice variants (`Make<Type>_<Variant>` or `<Type>_<Variant>`).
	if len(typeParams) == 0 {
		for _, v := range t.Variants {
			m := vMeta[v.Name]
			ctorName := e.allocTopName(goName+"_"+toExportedIdent(v.Name), true)
			var cParams, cArgs []string
			for _, f := range v.Fields {
				fn := m.FieldGo[f.Name]
				cParams = append(cParams, fmt.Sprintf("%s %s", "arg_"+toSafeFrag(f.Name), e.goType(f.Type)))
				cArgs = append(cArgs, fmt.Sprintf("%s: %s", fn, "arg_"+toSafeFrag(f.Name)))
			}
			fmt.Fprintf(&b, "func %s(%s) %s {\n", ctorName, strings.Join(cParams, ", "), goName)
			if m.PayloadStruct == "" {
				fmt.Fprintf(&b, "\treturn %s{Tag: %q}\n", goName, v.Name)
			} else {
				fmt.Fprintf(&b, "\treturn %s{Tag: %q, %s: &%s{%s}}\n", goName, v.Name, m.GoField, m.PayloadStruct, strings.Join(cArgs, ", "))
			}
			b.WriteString("}\n\n")
		}
	}

	e.choiceMeta[key] = vMeta
	e.typesBuf.WriteString(b.String())
}

func (e *emitter) ensureEqFunc(t *ir.Type) string {
	key := e.canonicalTypeKey(t)
	if fn, ok := e.eqFuncs[key]; ok {
		return fn
	}
	if rt := e.resolveAlias(t); rt != nil && rt.Kind == ir.TypeBytes {
		fn := e.allocTopName(fmt.Sprintf("f5Eq_%d", e.allocID()), false)
		e.eqFuncs[key] = fn
		goT := e.goType(t)
		f5bytes := e.useImport("f5bytes", "bytes")
		fmt.Fprintf(&e.typesBuf, "func %s(a, b %s) bool { return %s.Equal(a, b) }\n\n", fn, goT, f5bytes)
		return fn
	}
	cmp := e.ensureCmpFunc(t)
	if cmp != "" {
		fn := e.allocTopName(fmt.Sprintf("f5Eq_%d", e.allocID()), false)
		e.eqFuncs[key] = fn
		goT := e.goType(t)
		fmt.Fprintf(&e.typesBuf, "func %s(a, b %s) bool { return %s(a, b) == 0 }\n\n", fn, goT, cmp)
		return fn
	}
	// Fallback structural equality using JSON comparison if unordered.
	fn := e.allocTopName(fmt.Sprintf("f5Eq_%d", e.allocID()), false)
	e.eqFuncs[key] = fn
	goT := e.goType(t)
	f5json := e.useImport("f5json", "encoding/json")
	f5bytes := e.useImport("f5bytes", "bytes")
	fmt.Fprintf(&e.typesBuf, "func %s(a, b %s) bool {\n", fn, goT)
	fmt.Fprintf(&e.typesBuf, "\tba, ea := %s.Marshal(a)\n\tbb, eb := %s.Marshal(b)\n", f5json, f5json)
	fmt.Fprintf(&e.typesBuf, "\treturn ea == nil && eb == nil && %s.Equal(ba, bb)\n}\n\n", f5bytes)
	return fn
}

func (e *emitter) ensureCmpFunc(t *ir.Type) string {
	key := e.canonicalTypeKey(t)
	if fn, ok := e.cmpFuncs[key]; ok {
		return fn
	}
	rt := e.resolveAlias(t)
	if rt == nil {
		return ""
	}
	fn := e.allocTopName(fmt.Sprintf("f5Cmp_%d", e.allocID()), false)
	e.cmpFuncs[key] = fn
	goT := e.goType(t)

	var b strings.Builder
	fmt.Fprintf(&b, "func %s(a, b %s) int {\n", fn, goT)
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever:
		b.WriteString("\t_, _ = a, b\n\treturn 0\n")
	case ir.TypeBool:
		b.WriteString("\tif a == b { return 0 }\n\tif !a { return -1 }\n\treturn 1\n")
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration,
		ir.TypeMillionID, ir.TypeBandBin, ir.TypeLevelCode:
		b.WriteString("\tif a < b { return -1 }\n\tif a > b { return 1 }\n\treturn 0\n")
	case ir.TypeMillion8:
		b.WriteString("\tfor i := 0; i < 8; i++ {\n\t\tif a[i] < b[i] { return -1 }\n\t\tif a[i] > b[i] { return 1 }\n\t}\n\treturn 0\n")
	case ir.TypeFloat64:
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(&b, "\tif %s.IsNaN(a) && %s.IsNaN(b) { return 0 }\n", f5math, f5math)
		fmt.Fprintf(&b, "\tif %s.IsNaN(a) { return 1 }\n\tif %s.IsNaN(b) { return -1 }\n", f5math, f5math)
		b.WriteString("\tif a < b { return -1 }\n\tif a > b { return 1 }\n\treturn 0\n")
	case ir.TypeUtf8:
		f5str := e.useImport("f5strings", "strings")
		fmt.Fprintf(&b, "\treturn %s.Compare(a, b)\n", f5str)
	case ir.TypeBytes:
		f5bytes := e.useImport("f5bytes", "bytes")
		fmt.Fprintf(&b, "\treturn %s.Compare(a, b)\n", f5bytes)
	case ir.TypeRef:
		f5str := e.useImport("f5strings", "strings")
		fmt.Fprintf(&b, "\tif c := %s.Compare(a.Arena, b.Arena); c != 0 { return c }\n", f5str)
		b.WriteString("\tif a.Index < b.Index { return -1 }\n\tif a.Index > b.Index { return 1 }\n")
		b.WriteString("\tif a.Gen < b.Gen { return -1 }\n\tif a.Gen > b.Gen { return 1 }\n\treturn 0\n")
	case ir.TypeOption:
		b.WriteString("\tif !a.Some && !b.Some { return 0 }\n\tif !a.Some { return -1 }\n\tif !b.Some { return 1 }\n")
		elemCmp := e.ensureCmpFunc(rt.Elem)
		fmt.Fprintf(&b, "\treturn %s(a.Val, b.Val)\n", elemCmp)
	case ir.TypeTuple:
		if len(rt.Elems) == 0 {
			b.WriteString("\t_, _ = a, b\n\treturn 0\n")
		} else if len(rt.Elems) == 1 {
			elCmp := e.ensureCmpFunc(rt.Elems[0])
			fmt.Fprintf(&b, "\treturn %s(a, b)\n", elCmp)
		} else {
			for i, el := range rt.Elems {
				elCmp := e.ensureCmpFunc(el)
				fmt.Fprintf(&b, "\tif c := %s(a.F%d, b.F%d); c != 0 { return c }\n", elCmp, i, i)
			}
			b.WriteString("\treturn 0\n")
		}
	case ir.TypeRecord:
		fMap := e.recordFieldMap(t)
		for _, f := range rt.Fields {
			goF := fMap[f.Name]
			fCmp := e.ensureCmpFunc(f.Type)
			fmt.Fprintf(&b, "\tif c := %s(a.%s, b.%s); c != 0 { return c }\n", fCmp, goF, goF)
		}
		b.WriteString("\t_, _ = a, b\n\treturn 0\n")
	case ir.TypeChoice:
		meta := e.choiceMetaMap(t)
		// Order by canonical TagNum, then field-by-field.
		var variants []choiceVariantMeta
		for _, v := range rt.Variants {
			variants = append(variants, meta[v.Name])
		}
		sort.Slice(variants, func(i, j int) bool { return variants[i].TagNum < variants[j].TagNum })
		b.WriteString("\ttagRank := func(tag string) uint32 {\n\t\tswitch tag {\n")
		for _, m := range variants {
			fmt.Fprintf(&b, "\t\tcase %q: return %d\n", m.IRName, m.TagNum)
		}
		b.WriteString("\t\tdefault: return 0\n\t\t}\n\t}\n")
		b.WriteString("\tra, rb := tagRank(a.Tag), tagRank(b.Tag)\n")
		b.WriteString("\tif ra < rb { return -1 }\n\tif ra > rb { return 1 }\n")
		b.WriteString("\tswitch a.Tag {\n")
		for _, m := range variants {
			if len(m.Fields) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\tcase %q:\n", m.IRName)
			fmt.Fprintf(&b, "\t\tif a.%s == nil && b.%s == nil { return 0 }\n", m.GoField, m.GoField)
			fmt.Fprintf(&b, "\t\tif a.%s == nil { return -1 }\n\t\tif b.%s == nil { return 1 }\n", m.GoField, m.GoField)
			for _, f := range m.Fields {
				fg := m.FieldGo[f.Name]
				fCmp := e.ensureCmpFunc(f.Type)
				fmt.Fprintf(&b, "\t\tif c := %s(a.%s.%s, b.%s.%s); c != 0 { return c }\n", fCmp, m.GoField, fg, m.GoField, fg)
			}
			b.WriteString("\t\treturn 0\n")
		}
		b.WriteString("\t}\n\treturn 0\n")
	default:
		b.WriteString("\t_, _ = a, b\n\treturn 0\n")
	}
	b.WriteString("}\n\n")
	e.typesBuf.WriteString(b.String())
	return fn
}

func (e *emitter) validatorTypeKey(t *ir.Type, seen map[string]bool) string {
	if t == nil {
		return "Unit"
	}
	if t.Kind == ir.TypeNamed {
		if seen[t.Name] {
			return "Cycle:" + t.Name
		}
		if td := e.prog.LookupType(t.Name); td != nil {
			if td.Opaque || len(td.Params) > 0 || td.Body == nil {
				if len(t.Elems) > 0 {
					args := make([]string, len(t.Elems))
					for i, el := range t.Elems {
						args[i] = e.validatorTypeKey(el, seen)
					}
					return fmt.Sprintf("Named(%s,op=%v)[%s]", t.Name, td.Opaque, strings.Join(args, ","))
				}
				return fmt.Sprintf("Named(%s,op=%v)", t.Name, td.Opaque)
			}
			seen[t.Name] = true
			bodyKey := e.validatorTypeKey(td.Body, seen)
			delete(seen, t.Name)
			if td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice {
				return fmt.Sprintf("Named(%s)=%s", t.Name, bodyKey)
			}
			return bodyKey
		}
		return "Named:" + t.Name
	}
	switch t.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool, ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64, ir.TypeMillionID, ir.TypeBandBin, ir.TypeLevelCode:
		return string(t.Kind)
	case ir.TypeFixed:
		return fmt.Sprintf("Fixed(%d,%d,%s)", t.Scale, t.Precision, t.Rounding)
	case ir.TypeFloat64:
		fp := ir.DefaultFloat64Policy()
		if t.Float != nil {
			fp = *t.Float
		}
		return fmt.Sprintf("Float64(%s,%s,%s)", fp.NaN, fp.Inf, fp.Rounding)
	case ir.TypeTimestamp, ir.TypeDuration:
		return fmt.Sprintf("%s(%s)", t.Kind, t.Unit)
	case ir.TypeUtf8, ir.TypeBytes:
		return fmt.Sprintf("%s(%d,%d)", t.Kind, t.Min, t.Max)
	case ir.TypeSeq, ir.TypeSet, ir.TypeQueue:
		return fmt.Sprintf("%s(%d,%d)[%s]", t.Kind, t.Min, t.Max, e.validatorTypeKey(t.Elem, seen))
	case ir.TypeMap:
		return fmt.Sprintf("Map(%d,%d)[%s,%s]", t.Min, t.Max, e.validatorTypeKey(t.Key, seen), e.validatorTypeKey(t.Elem, seen))
	case ir.TypePQueue:
		return fmt.Sprintf("PQueue(%d,%d)[%s,%s,%s]", t.Min, t.Max, e.validatorTypeKey(t.Elem, seen), e.validatorTypeKey(t.Priority, seen), t.Order)
	case ir.TypeArena:
		return fmt.Sprintf("Arena(%s,%d)[%s]", t.Name, t.Max, e.validatorTypeKey(t.Elem, seen))
	case ir.TypeRef:
		return fmt.Sprintf("Ref(%s)[%s]", t.Name, e.validatorTypeKey(t.Elem, seen))
	case ir.TypeOption, ir.TypeJsonPresence, ir.TypeChannel, ir.TypeTicket, ir.TypeContinuation:
		return fmt.Sprintf("%s[%s]", t.Kind, e.validatorTypeKey(t.Elem, seen))
	case ir.TypeResult:
		return fmt.Sprintf("Result[%s,%s]", e.validatorTypeKey(t.Elem, seen), e.validatorTypeKey(t.Err, seen))
	case ir.TypeJsonValue:
		return fmt.Sprintf("JsonValue(%d,%d)", t.MaxDepth, t.Max)
	case ir.TypeTuple:
		if len(t.Elems) == 0 {
			return "Unit"
		}
		if len(t.Elems) == 1 {
			return "Tuple1[" + e.validatorTypeKey(t.Elems[0], seen) + "]"
		}
		parts := make([]string, len(t.Elems))
		for i, el := range t.Elems {
			parts[i] = e.validatorTypeKey(el, seen)
		}
		return "Tuple[" + strings.Join(parts, ",") + "]"
	case ir.TypeRecord:
		nm := e.namedBodies[t]
		if nm == "" {
			nm = t.Name
		}
		parts := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			parts[i] = fmt.Sprintf("%s:%s", f.Name, e.validatorTypeKey(f.Type, seen))
		}
		return "Record[" + nm + "{" + strings.Join(parts, ";") + "}]"
	case ir.TypeChoice:
		nm := e.namedBodies[t]
		if nm == "" {
			nm = t.Name
		}
		parts := make([]string, len(t.Variants))
		for i, v := range t.Variants {
			fparts := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				fparts[j] = fmt.Sprintf("%s:%s", f.Name, e.validatorTypeKey(f.Type, seen))
			}
			parts[i] = fmt.Sprintf("%d:%s(%s)", v.Tag, v.Name, strings.Join(fparts, ","))
		}
		return "Choice[" + nm + "{" + strings.Join(parts, "|") + "}]"
	case ir.TypeMillion8:
		return "Million8<" + t.Name + ">"
	default:
		return string(t.Kind)
	}
}

func (e *emitter) ensureValidator(t *ir.Type) string {
	if t == nil {
		return ""
	}
	rt := e.resolveAlias(t)
	if rt == nil {
		return ""
	}
	if rt.Kind == ir.TypeTuple && len(rt.Elems) == 1 {
		return e.ensureValidator(rt.Elems[0])
	}
	// Key recursively by full type structure AND nested element bounds so lists
	// with identical outer length but different element bounds never collide.
	bKey := e.validatorTypeKey(t, map[string]bool{})
	if fn, ok := e.validFuncs[bKey]; ok {
		return fn
	}
	// Fast skip for primitive always-valid types.
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool, ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64, ir.TypeTimestamp, ir.TypeDuration, ir.TypeRef,
		ir.TypeActorRef, ir.TypeTicket, ir.TypeContinuation, ir.TypeChannel, ir.TypeClosure, ir.TypeVar:
		return ""
	case ir.TypeFixed:
		if rt.Precision == 0 {
			return ""
		}
	}

	fn := e.allocTopName(fmt.Sprintf("f5Valid_%d", e.allocID()), false)
	e.validFuncs[bKey] = fn
	goT := e.goType(t)

	var b strings.Builder
	fmt.Fprintf(&b, "func %s(v %s) error {\n", fn, goT)
	hasCheck := false
	switch rt.Kind {
	case ir.TypeFixed:
		hasCheck = true
		f5fmt := e.useImport("f5fmt", "fmt")
		e.useHelper("fixed")
		fmt.Fprintf(&b, "\tif !f5FixedFitsPrecision(int64(v), %d) {\n", rt.Precision)
		fmt.Fprintf(&b, "\t\treturn %s.Errorf(\"fixed value %%d exceeds precision %d\", int64(v))\n\t}\n", f5fmt, rt.Precision)
	case ir.TypeFloat64:
		if rt.Float != nil && (rt.Float.NaN == ir.NaNReject || rt.Float.Inf == ir.InfReject) {
			hasCheck = true
			f5math := e.useImport("f5math", "math")
			f5fmt := e.useImport("f5fmt", "fmt")
			if rt.Float.NaN == ir.NaNReject {
				fmt.Fprintf(&b, "\tif %s.IsNaN(v) { return %s.Errorf(\"NaN rejected by Float64Policy\") }\n", f5math, f5fmt)
			}
			if rt.Float.Inf == ir.InfReject {
				fmt.Fprintf(&b, "\tif %s.IsInf(v, 0) { return %s.Errorf(\"Inf rejected by Float64Policy\") }\n", f5math, f5fmt)
			}
		}
	case ir.TypeUtf8:
		hasCheck = true
		f5utf8 := e.useImport("f5utf8", "unicode/utf8")
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(&b, "\tif !%s.ValidString(v) { return %s.Errorf(\"invalid UTF-8 string\") }\n", f5utf8, f5fmt)
		if rt.Min > 0 {
			fmt.Fprintf(&b, "\tif uint64(len(v)) < %d { return %s.Errorf(\"utf8 length %%d below min %d\", len(v)) }\n", rt.Min, f5fmt, rt.Min)
		}
		if rt.Max > 0 {
			fmt.Fprintf(&b, "\tif uint64(len(v)) > %d { return %s.Errorf(\"utf8 length %%d exceeds max %d\", len(v)) }\n", rt.Max, f5fmt, rt.Max)
		}
	case ir.TypeBytes:
		if rt.Min > 0 || rt.Max > 0 {
			hasCheck = true
			f5fmt := e.useImport("f5fmt", "fmt")
			if rt.Min > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v)) < %d { return %s.Errorf(\"bytes length %%d below min %d\", len(v)) }\n", rt.Min, f5fmt, rt.Min)
			}
			if rt.Max > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v)) > %d { return %s.Errorf(\"bytes length %%d exceeds max %d\", len(v)) }\n", rt.Max, f5fmt, rt.Max)
			}
		}
	case ir.TypeMillionID, ir.TypeLevelCode:
		hasCheck = true
		e.useHelper("million8")
		b.WriteString("\tif err := f5Million8CheckID(v); err != nil { return err }\n")
	case ir.TypeBandBin:
		hasCheck = true
		e.useHelper("million8")
		b.WriteString("\tif err := f5Million8CheckBandBin(v); err != nil { return err }\n")
	case ir.TypeMillion8:
		hasCheck = true
		e.useHelper("million8")
		b.WriteString("\tif err := f5Million8ValidateWord(v); err != nil { return err }\n")
	case ir.TypeSeq:
		elemV := e.ensureValidator(rt.Elem)
		if rt.Min > 0 || rt.Max > 0 || elemV != "" {
			hasCheck = true
			f5fmt := e.useImport("f5fmt", "fmt")
			if rt.Min > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v)) < %d { return %s.Errorf(\"seq length %%d below min %d\", len(v)) }\n", rt.Min, f5fmt, rt.Min)
			}
			if rt.Max > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v)) > %d { return %s.Errorf(\"seq length %%d exceeds max %d\", len(v)) }\n", rt.Max, f5fmt, rt.Max)
			}
			if elemV != "" {
				fmt.Fprintf(&b, "\tfor _, item := range v { if err := %s(item); err != nil { return err } }\n", elemV)
			}
		}
	case ir.TypeMap:
		keyV := e.ensureValidator(rt.Key)
		valV := e.ensureValidator(rt.Elem)
		if rt.Max > 0 || keyV != "" || valV != "" {
			hasCheck = true
			f5fmt := e.useImport("f5fmt", "fmt")
			if rt.Max > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v.Entries)) > %d { return %s.Errorf(\"map length %%d exceeds max %d\", len(v.Entries)) }\n", rt.Max, f5fmt, rt.Max)
			}
			if keyV != "" || valV != "" {
				b.WriteString("\tfor _, ent := range v.Entries {\n")
				if keyV != "" {
					fmt.Fprintf(&b, "\t\tif err := %s(ent.Key); err != nil { return err }\n", keyV)
				}
				if valV != "" {
					fmt.Fprintf(&b, "\t\tif err := %s(ent.Val); err != nil { return err }\n", valV)
				}
				b.WriteString("\t}\n")
			}
		}
	case ir.TypeSet:
		elemV := e.ensureValidator(rt.Elem)
		if rt.Max > 0 || elemV != "" {
			hasCheck = true
			f5fmt := e.useImport("f5fmt", "fmt")
			if rt.Max > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v.Items)) > %d { return %s.Errorf(\"set length %%d exceeds max %d\", len(v.Items)) }\n", rt.Max, f5fmt, rt.Max)
			}
			if elemV != "" {
				fmt.Fprintf(&b, "\tfor _, item := range v.Items { if err := %s(item); err != nil { return err } }\n", elemV)
			}
		}
	case ir.TypeQueue:
		elemV := e.ensureValidator(rt.Elem)
		if rt.Max > 0 || elemV != "" {
			hasCheck = true
			f5fmt := e.useImport("f5fmt", "fmt")
			if rt.Max > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v.Items)) > %d { return %s.Errorf(\"queue length %%d exceeds max %d\", len(v.Items)) }\n", rt.Max, f5fmt, rt.Max)
			}
			if elemV != "" {
				fmt.Fprintf(&b, "\tfor _, item := range v.Items { if err := %s(item); err != nil { return err } }\n", elemV)
			}
		}
	case ir.TypePQueue:
		elemV := e.ensureValidator(rt.Elem)
		prioV := e.ensureValidator(rt.Priority)
		if rt.Max > 0 || elemV != "" || prioV != "" {
			hasCheck = true
			f5fmt := e.useImport("f5fmt", "fmt")
			if rt.Max > 0 {
				fmt.Fprintf(&b, "\tif uint64(len(v.Items)) > %d { return %s.Errorf(\"pqueue length %%d exceeds max %d\", len(v.Items)) }\n", rt.Max, f5fmt, rt.Max)
			}
			if elemV != "" || prioV != "" {
				b.WriteString("\tfor _, it := range v.Items {\n")
				if elemV != "" {
					fmt.Fprintf(&b, "\t\tif err := %s(it.Elem); err != nil { return err }\n", elemV)
				}
				if prioV != "" {
					fmt.Fprintf(&b, "\t\tif err := %s(it.Prio); err != nil { return err }\n", prioV)
				}
				b.WriteString("\t}\n")
			}
		}
	case ir.TypeArena:
		if rt.Max > 0 {
			hasCheck = true
			f5fmt := e.useImport("f5fmt", "fmt")
			fmt.Fprintf(&b, "\tif v.Store != nil && uint64(v.Store.Len()) > %d { return %s.Errorf(\"arena size %%d exceeds max %d\", v.Store.Len()) }\n", rt.Max, f5fmt, rt.Max)
		}
	case ir.TypeOption:
		if ev := e.ensureValidator(rt.Elem); ev != "" {
			hasCheck = true
			fmt.Fprintf(&b, "\tif v.Some { return %s(v.Val) }\n", ev)
		}
	case ir.TypeResult:
		ev := e.ensureValidator(rt.Elem)
		erv := e.ensureValidator(rt.Err)
		if ev != "" || erv != "" {
			hasCheck = true
			if ev != "" {
				fmt.Fprintf(&b, "\tif v.Ok { return %s(v.Val) }\n", ev)
			}
			if erv != "" {
				fmt.Fprintf(&b, "\tif !v.Ok { return %s(v.Err) }\n", erv)
			}
		}
	case ir.TypeJsonValue:
		if rt.MaxDepth > 0 || rt.Max > 0 {
			hasCheck = true
			e.useHelper("json")
			fmt.Fprintf(&b, "\tif err := v.ValidateBounds(%d, %d); err != nil { return err }\n", rt.MaxDepth, rt.Max)
		}
	case ir.TypeJsonPresence:
		if ev := e.ensureValidator(rt.Elem); ev != "" {
			hasCheck = true
			fmt.Fprintf(&b, "\tif v.State == F5JsonPresentValue { return %s(v.Val) }\n", ev)
		}
	case ir.TypeTuple:
		for i, el := range rt.Elems {
			if ev := e.ensureValidator(el); ev != "" {
				hasCheck = true
				if len(rt.Elems) == 1 {
					fmt.Fprintf(&b, "\tif err := %s(v); err != nil { return err }\n", ev)
				} else {
					fmt.Fprintf(&b, "\tif err := %s(v.F%d); err != nil { return err }\n", ev, i)
				}
			}
		}
	case ir.TypeRecord:
		fMap := e.recordFieldMap(t)
		for _, f := range rt.Fields {
			if fv := e.ensureValidator(f.Type); fv != "" {
				hasCheck = true
				fmt.Fprintf(&b, "\tif err := %s(v.%s); err != nil { return err }\n", fv, fMap[f.Name])
			}
		}
	case ir.TypeChoice:
		hasCheck = true
		meta := e.choiceMetaMap(t)
		f5fmt := e.useImport("f5fmt", "fmt")
		b.WriteString("\tswitch v.Tag {\n")
		for _, v := range rt.Variants {
			m := meta[v.Name]
			fmt.Fprintf(&b, "\tcase %q:\n", v.Name)
			if m.PayloadStruct != "" {
				fmt.Fprintf(&b, "\t\tif v.%s == nil { return %s.Errorf(\"variant %s.%s payload must not be nil\") }\n", m.GoField, f5fmt, rt.Name, v.Name)
				for _, f := range m.Fields {
					if fv := e.ensureValidator(f.Type); fv != "" {
						fmt.Fprintf(&b, "\t\tif err := %s(v.%s.%s); err != nil { return err }\n", fv, m.GoField, m.FieldGo[f.Name])
					}
				}
			}
		}
		b.WriteString("\tdefault:\n")
		fmt.Fprintf(&b, "\t\treturn %s.Errorf(\"invalid choice variant tag %%q\", v.Tag)\n", f5fmt)
		b.WriteString("\t}\n")
	}
	if !hasCheck {
		delete(e.validFuncs, bKey)
		return ""
	}
	b.WriteString("\t_ = v\n\treturn nil\n}\n\n")
	e.typesBuf.WriteString(b.String())
	return fn
}

func (e *emitter) defaultErrExpr(errT *ir.Type, reason string) string {
	if errT == nil {
		e.useHelper("unit")
		return "F5Unit{}"
	}
	rt := e.resolveAlias(errT)
	if rt == nil {
		e.useHelper("unit")
		return "F5Unit{}"
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever:
		e.useHelper("unit")
		return "F5Unit{}"
	case ir.TypeUtf8:
		msg := reason
		if rt.Max > 0 && uint64(len(msg)) > rt.Max {
			msg = msg[:rt.Max]
		}
		if rt.Min > 0 && uint64(len(msg)) < rt.Min {
			msg = msg + strings.Repeat(" ", int(rt.Min)-len(msg))
		}
		return fmt.Sprintf("%q", msg)
	case ir.TypeBytes:
		msg := reason
		if rt.Max > 0 && uint64(len(msg)) > rt.Max {
			msg = msg[:rt.Max]
		}
		return fmt.Sprintf("[]byte(%q)", msg)
	case ir.TypeBool:
		return "false"
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return fmt.Sprintf("%s(-1)", e.goType(errT))
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return fmt.Sprintf("%s(1)", e.goType(errT))
	case ir.TypeChoice:
		_ = e.choiceMetaMap(errT)
		for _, v := range rt.Variants {
			if len(v.Fields) == 0 {
				return fmt.Sprintf("%s{Tag: %q}", e.goType(errT), v.Name)
			}
		}
		return fmt.Sprintf("%s{}", e.goType(errT))
	case ir.TypeRecord:
		fMap := e.recordFieldMap(errT)
		var inits []string
		for _, f := range rt.Fields {
			rf := e.resolveAlias(f.Type)
			if rf != nil && rf.Kind == ir.TypeUtf8 {
				msg := reason
				if rf.Max > 0 && uint64(len(msg)) > rf.Max {
					msg = msg[:rf.Max]
				}
				inits = append(inits, fmt.Sprintf("%s: %q", fMap[f.Name], msg))
			} else if zero := e.zeroExpr(f.Type); zero != "" {
				inits = append(inits, fmt.Sprintf("%s: %s", fMap[f.Name], zero))
			}
		}
		return fmt.Sprintf("%s{%s}", e.goType(errT), strings.Join(inits, ", "))
	default:
		return e.zeroExpr(errT)
	}
}

func (e *emitter) zeroExpr(t *ir.Type) string {
	goT := e.goType(t)
	rt := e.resolveAlias(t)
	if rt == nil {
		return fmt.Sprintf("(*new(%s))", goT)
	}
	switch rt.Kind {
	case ir.TypeSeq:
		return fmt.Sprintf("make(%s, 0)", goT)
	case ir.TypeJsonValue:
		e.useHelper("json")
		return "F5JsonValue{Kind: F5JsonKindNull}"
	case ir.TypeChoice:
		for _, v := range rt.Variants {
			if len(v.Fields) == 0 {
				return fmt.Sprintf("%s{Tag: %q}", goT, v.Name)
			}
		}
	}
	return fmt.Sprintf("(*new(%s))", goT)
}
