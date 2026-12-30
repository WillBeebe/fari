package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type errUnsupportedEncoding struct {
	Target TargetKind
	Detail string
}

func (e *errUnsupportedEncoding) Error() string {
	return fmt.Sprintf("%s harness cannot encode value: %s", e.Target, e.Detail)
}

func isUnsupportedEncodingErr(err error) bool {
	var ue *errUnsupportedEncoding
	return errors.As(err, &ue)
}

// formatCanonFloat64 formats a float64 into its exact shortest IEEE-754 decimal
// representation, preserving NaN, +Inf, -Inf, and the sign of zero (-0 vs 0).
func formatCanonFloat64(fv float64) string {
	switch {
	case math.IsNaN(fv):
		return "NaN"
	case math.IsInf(fv, 1):
		return "+Inf"
	case math.IsInf(fv, -1):
		return "-Inf"
	case fv == 0:
		if math.Signbit(fv) {
			return "-0"
		}
		return "0"
	default:
		return strconv.FormatFloat(fv, 'g', -1, 64)
	}
}

// CanonicalJSONFromEval converts an eval.Value into our target-neutral canonical JSON object
// matching _canonPy / _canonJS / Go normalization / Erlang encode_canon so all 5 runtimes compare identically.
func CanonicalJSONFromEval(prog *ir.Program, t *ir.Type, v eval.Value) any {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return map[string]any{"kind": "unit"}
	case eval.ValBool:
		return map[string]any{"kind": "bool", "v": v.BoolVal}
	case eval.ValInt:
		return map[string]any{"kind": "int", "v": strconv.FormatInt(v.IntVal, 10)}
	case eval.ValUInt:
		return map[string]any{"kind": "int", "v": strconv.FormatUint(v.UintVal, 10)}
	case eval.ValFloat64:
		return map[string]any{"kind": "float", "v": formatCanonFloat64(v.FloatVal)}
	case eval.ValFixed:
		return map[string]any{"kind": "fixed", "v": strconv.FormatInt(v.IntVal, 10), "scale": int(v.Scale)}
	case eval.ValTimestamp, eval.ValDuration:
		return map[string]any{"kind": "int", "v": strconv.FormatInt(v.IntVal, 10)}
	case eval.ValString:
		return map[string]any{"kind": "str", "v": v.StrVal}
	case eval.ValBytes:
		arr := make([]int, len(v.BytesVal))
		for i, by := range v.BytesVal {
			arr[i] = int(by)
		}
		return map[string]any{"kind": "bytes", "v": arr}
	case eval.ValSeq, eval.ValTuple:
		arr := make([]any, len(v.Elems))
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil {
				if rt.Kind == ir.TypeSeq {
					et = rt.Elem
				} else if rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
					et = rt.Elems[i]
				}
			}
			arr[i] = CanonicalJSONFromEval(prog, et, el)
		}
		return map[string]any{"kind": "seq", "v": arr}
	case eval.ValMap:
		var kt, vt *ir.Type
		if rt != nil && rt.Kind == ir.TypeMap {
			kt, vt = rt.Key, rt.Elem
		}
		sortedEnts := sortedMapEntries(v.Entries)
		entries := make([]any, len(sortedEnts))
		for i, ent := range sortedEnts {
			entries[i] = []any{
				CanonicalJSONFromEval(prog, kt, ent.Key),
				CanonicalJSONFromEval(prog, vt, ent.Value),
			}
		}
		return map[string]any{"kind": "map", "entries": entries}
	case eval.ValSet:
		var et *ir.Type
		if rt != nil && rt.Kind == ir.TypeSet {
			et = rt.Elem
		}
		sortedEls := sortedSetElems(v.Elems)
		items := make([]any, len(sortedEls))
		for i, el := range sortedEls {
			items[i] = CanonicalJSONFromEval(prog, et, el)
		}
		return map[string]any{"kind": "set", "items": items}
	case eval.ValQueue:
		var et *ir.Type
		if rt != nil && rt.Kind == ir.TypeQueue {
			et = rt.Elem
		}
		items := make([]any, len(v.Elems))
		for i, el := range v.Elems {
			items[i] = CanonicalJSONFromEval(prog, et, el)
		}
		return map[string]any{"kind": "queue", "items": items}
	case eval.ValPQueue:
		var et, pt *ir.Type
		ord := v.PQOrder
		hasPrio := false
		if rt != nil && rt.Kind == ir.TypePQueue {
			et, pt = rt.Elem, rt.Priority
			if ord == "" && rt.Order != "" {
				ord = rt.Order
			}
			hasPrio = rt.Priority != nil
		}
		if ord == "" {
			ord = ir.OrderAsc
		}
		if !hasPrio && len(v.PQItems) > 0 && v.PQItems[0].HasPriority {
			hasPrio = true
		}
		sortedItems := sortedPQueueItems(v.PQItems, ord, hasPrio)
		items := make([]any, len(sortedItems))
		for i, it := range sortedItems {
			obj := map[string]any{
				"elem": CanonicalJSONFromEval(prog, et, it.Elem),
			}
			if hasPrio {
				obj["prio"] = CanonicalJSONFromEval(prog, pt, it.Priority)
			}
			items[i] = obj
		}
		return map[string]any{"kind": "pqueue", "order": string(ord), "items": items}
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return map[string]any{"kind": "option", "some": false}
		}
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		return map[string]any{"kind": "option", "some": true, "v": CanonicalJSONFromEval(prog, et, *v.Inner)}
	case eval.ValResult:
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			return map[string]any{"kind": "result", "ok": true, "v": CanonicalJSONFromEval(prog, okT, *v.Inner)}
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		return map[string]any{"kind": "result", "ok": false, "v": CanonicalJSONFromEval(prog, errT, errV)}
	case eval.ValRecord:
		fields := make(map[string]any, len(v.Fields))
		for _, f := range v.Fields {
			fields[f.Name] = CanonicalJSONFromEval(prog, lookupFieldType(rt, f.Name), f.Value)
		}
		return map[string]any{"kind": "record", "fields": fields}
	case eval.ValChoice:
		fields := make(map[string]any, len(v.Fields))
		for _, f := range v.Fields {
			fields[f.Name] = CanonicalJSONFromEval(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value)
		}
		return map[string]any{"kind": "choice", "tag": v.Variant, "fields": fields}
	case eval.ValTicket:
		// Each target numbers its tickets its own way; only holding one is comparable.
		return map[string]any{"kind": "ticket"}
	default:
		return map[string]any{"kind": "other", "v": v.String()}
	}
}

func sortedMapEntries(in []eval.MapEntry) []eval.MapEntry {
	out := append([]eval.MapEntry(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		c, err := eval.CompareValue(out[i].Key, out[j].Key)
		if err != nil {
			return out[i].Key.String() < out[j].Key.String()
		}
		return c < 0
	})
	return out
}

func sortedSetElems(in []eval.Value) []eval.Value {
	out := append([]eval.Value(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		c, err := eval.CompareValue(out[i], out[j])
		if err != nil {
			return out[i].String() < out[j].String()
		}
		return c < 0
	})
	return out
}

func sortedPQueueItems(in []eval.PQueueItem, ord ir.SortOrder, hasPrio bool) []eval.PQueueItem {
	out := append([]eval.PQueueItem(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Elem, out[j].Elem
		if hasPrio || (out[i].HasPriority && out[j].HasPriority) {
			a, b = out[i].Priority, out[j].Priority
		}
		c, err := eval.CompareValue(a, b)
		if err != nil {
			if a.String() < b.String() {
				c = -1
			} else if a.String() > b.String() {
				c = 1
			}
		}
		if ord == ir.OrderDesc {
			c = -c
		}
		if c != 0 {
			return c < 0
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}

// CanonicalDigest returns the deterministic SHA-256 hex digest of a canonicalized value object.
func CanonicalDigest(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func resolveAliasProg(prog *ir.Program, t *ir.Type) *ir.Type {
	if prog == nil || t == nil {
		return t
	}
	seen := map[string]bool{}
	cur := t
	for cur != nil && cur.Kind == ir.TypeNamed {
		if seen[cur.Name] {
			return cur
		}
		seen[cur.Name] = true
		td := prog.LookupType(cur.Name)
		if td == nil || td.Body == nil {
			return cur
		}
		cur = td.Body
	}
	return cur
}

func lookupFieldType(rt *ir.Type, name string) *ir.Type {
	if rt == nil || rt.Kind != ir.TypeRecord {
		return nil
	}
	for _, f := range rt.Fields {
		if f.Name == name {
			return f.Type
		}
	}
	return nil
}

func lookupVariantFieldType(rt *ir.Type, variant, field string) *ir.Type {
	if rt == nil || rt.Kind != ir.TypeChoice {
		return nil
	}
	for _, vr := range rt.Variants {
		if vr.Name == variant {
			for _, f := range vr.Fields {
				if f.Name == field {
					return f.Type
				}
			}
		}
	}
	return nil
}

// --- Language-specific string literal encoders ---

func quotePyString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else if r > 0xffff {
				fmt.Fprintf(&b, `\U%08x`, r)
			} else if r > 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// --- Go literal encoding ---

func encodeGoLiteral(prog *ir.Program, t *ir.Type, v eval.Value) (string, error) {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "F5Unit{}", nil
	case eval.ValBool:
		if v.BoolVal {
			return "true", nil
		}
		return "false", nil
	case eval.ValInt:
		goT := goScalarTypeName(rt, v.Width)
		return fmt.Sprintf("%s(%d)", goT, v.IntVal), nil
	case eval.ValUInt:
		goT := goScalarTypeName(rt, v.Width)
		return fmt.Sprintf("%s(%d)", goT, v.UintVal), nil
	case eval.ValFloat64:
		fv := v.FloatVal
		switch {
		case math.IsNaN(fv):
			return "math.NaN()", nil
		case math.IsInf(fv, 1):
			return "math.Inf(1)", nil
		case math.IsInf(fv, -1):
			return "math.Inf(-1)", nil
		case fv == 0 && math.Signbit(fv):
			return "math.Copysign(0, -1)", nil
		}
		return fmt.Sprintf("float64(%s)", strconv.FormatFloat(fv, 'g', -1, 64)), nil
	case eval.ValFixed:
		return fmt.Sprintf("F5Fixed(%d)", v.IntVal), nil
	case eval.ValTimestamp:
		return fmt.Sprintf("F5Timestamp(%d)", v.IntVal), nil
	case eval.ValDuration:
		return fmt.Sprintf("F5Duration(%d)", v.IntVal), nil
	case eval.ValString:
		return strconv.Quote(v.StrVal), nil
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("%d", by)
		}
		return "[]byte{" + strings.Join(parts, ", ") + "}", nil
	case eval.ValSeq:
		elemGo := "int64"
		var et *ir.Type
		if rt != nil && rt.Elem != nil {
			et = rt.Elem
			elemGo = goTypeExpr(prog, et)
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			enc, err := encodeGoLiteral(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return fmt.Sprintf("[]%s{%s}", elemGo, strings.Join(elems, ", ")), nil
	case eval.ValMap:
		var kt, vt *ir.Type
		if rt != nil && rt.Kind == ir.TypeMap {
			kt, vt = rt.Key, rt.Elem
		}
		if kt == nil && len(v.Entries) > 0 {
			kt = irTypeOfValue(v.Entries[0].Key)
		}
		if vt == nil && len(v.Entries) > 0 {
			vt = irTypeOfValue(v.Entries[0].Value)
		}
		if kt == nil || vt == nil {
			return "", &errUnsupportedEncoding{Target: TargetGo, Detail: "Map missing key/value type"}
		}
		kGo, vGo := goTypeExpr(prog, kt), goTypeExpr(prog, vt)
		sortedEnts := sortedMapEntries(v.Entries)
		parts := make([]string, len(sortedEnts))
		for i, ent := range sortedEnts {
			ke, err := encodeGoLiteral(prog, kt, ent.Key)
			if err != nil {
				return "", err
			}
			ve, err := encodeGoLiteral(prog, vt, ent.Value)
			if err != nil {
				return "", err
			}
			parts[i] = fmt.Sprintf("{Key: %s, Val: %s}", ke, ve)
		}
		return fmt.Sprintf("F5Map[%s, %s]{Entries: []F5MapEntry[%s, %s]{%s}}", kGo, vGo, kGo, vGo, strings.Join(parts, ", ")), nil
	case eval.ValSet:
		var et *ir.Type
		if rt != nil && rt.Kind == ir.TypeSet {
			et = rt.Elem
		}
		if et == nil && len(v.Elems) > 0 {
			et = irTypeOfValue(v.Elems[0])
		}
		if et == nil {
			return "", &errUnsupportedEncoding{Target: TargetGo, Detail: "Set missing element type"}
		}
		eGo := goTypeExpr(prog, et)
		sortedEls := sortedSetElems(v.Elems)
		parts := make([]string, len(sortedEls))
		for i, el := range sortedEls {
			enc, err := encodeGoLiteral(prog, et, el)
			if err != nil {
				return "", err
			}
			parts[i] = enc
		}
		return fmt.Sprintf("F5Set[%s]{Items: []%s{%s}}", eGo, eGo, strings.Join(parts, ", ")), nil
	case eval.ValQueue:
		var et *ir.Type
		if rt != nil && rt.Kind == ir.TypeQueue {
			et = rt.Elem
		}
		if et == nil && len(v.Elems) > 0 {
			et = irTypeOfValue(v.Elems[0])
		}
		if et == nil {
			return "", &errUnsupportedEncoding{Target: TargetGo, Detail: "Queue missing element type"}
		}
		eGo := goTypeExpr(prog, et)
		parts := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			enc, err := encodeGoLiteral(prog, et, el)
			if err != nil {
				return "", err
			}
			parts[i] = enc
		}
		return fmt.Sprintf("F5Queue[%s]{Items: []%s{%s}}", eGo, eGo, strings.Join(parts, ", ")), nil
	case eval.ValPQueue:
		var et, pt *ir.Type
		hasPrio := false
		if rt != nil && rt.Kind == ir.TypePQueue {
			et, pt = rt.Elem, rt.Priority
			hasPrio = rt.Priority != nil
		}
		if et == nil && len(v.PQItems) > 0 {
			et = irTypeOfValue(v.PQItems[0].Elem)
		}
		if et == nil {
			return "", &errUnsupportedEncoding{Target: TargetGo, Detail: "PQueue missing element type"}
		}
		if pt == nil {
			pt = et
		}
		eGo, pGo := goTypeExpr(prog, et), goTypeExpr(prog, pt)
		parts := make([]string, len(v.PQItems))
		hasZeroSeq := false
		var maxRawSeq uint64
		for _, it := range v.PQItems {
			if it.Seq == 0 {
				hasZeroSeq = true
			}
			if it.Seq > maxRawSeq {
				maxRawSeq = it.Seq
			}
		}
		zeroBased := hasZeroSeq || (len(v.PQItems) > 0 && v.PQNextID > maxRawSeq)
		usedSeqs := make(map[uint64]bool, len(v.PQItems))
		var maxAssigned uint64
		for i, it := range v.PQItems {
			ee, err := encodeGoLiteral(prog, et, it.Elem)
			if err != nil {
				return "", err
			}
			pv := it.Elem
			if hasPrio || it.HasPriority {
				pv = it.Priority
			}
			pe, err := encodeGoLiteral(prog, pt, pv)
			if err != nil {
				return "", err
			}
			seq := it.Seq
			if zeroBased {
				seq++
			}
			if seq == 0 || usedSeqs[seq] {
				seq = maxAssigned + 1
				for usedSeqs[seq] {
					seq++
				}
			}
			usedSeqs[seq] = true
			if seq > maxAssigned {
				maxAssigned = seq
			}
			parts[i] = fmt.Sprintf("{Elem: %s, Prio: %s, Seq: %d}", ee, pe, seq)
		}
		nextSeq := v.PQNextID
		if maxAssigned > nextSeq {
			nextSeq = maxAssigned
		}
		return fmt.Sprintf("F5PQueue[%s, %s]{Items: []F5PQueueItem[%s, %s]{%s}, NextSeq: %d}", eGo, pGo, eGo, pGo, strings.Join(parts, ", "), nextSeq), nil
	case eval.ValTuple:
		if len(v.Elems) == 0 {
			return "F5Unit{}", nil
		}
		if len(v.Elems) == 1 {
			var et *ir.Type
			if rt != nil && len(rt.Elems) == 1 {
				et = rt.Elems[0]
			} else {
				et = irTypeOfValue(v.Elems[0])
			}
			return encodeGoLiteral(prog, et, v.Elems[0])
		}
		var typeArgs, fields []string
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil && i < len(rt.Elems) {
				et = rt.Elems[i]
			} else {
				et = irTypeOfValue(el)
			}
			enc, err := encodeGoLiteral(prog, et, el)
			if err != nil {
				return "", err
			}
			typeArgs = append(typeArgs, goTypeExpr(prog, et))
			fields = append(fields, fmt.Sprintf("F%d: %s", i, enc))
		}
		return fmt.Sprintf("F5Tuple%d[%s]{%s}", len(v.Elems), strings.Join(typeArgs, ", "), strings.Join(fields, ", ")), nil
	case eval.ValOption:
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		if et == nil && v.Inner != nil {
			et = irTypeOfValue(*v.Inner)
		}
		if et == nil {
			et = ir.TInt64()
		}
		if !v.IsSome || v.Inner == nil {
			return fmt.Sprintf("F5Option[%s]{Some: false}", goTypeExpr(prog, et)), nil
		}
		enc, err := encodeGoLiteral(prog, et, *v.Inner)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("F5Option[%s]{Some: true, Val: %s}", goTypeExpr(prog, et), enc), nil
	case eval.ValResult:
		var okT, errT *ir.Type
		if rt != nil {
			okT, errT = rt.Elem, rt.Err
		}
		if okT == nil {
			okT = ir.TInt64()
		}
		if errT == nil {
			errT = ir.TUtf8(0, 64)
		}
		if v.IsOk && v.Inner != nil {
			enc, err := encodeGoLiteral(prog, okT, *v.Inner)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("F5Result[%s, %s]{Ok: true, Val: %s}", goTypeExpr(prog, okT), goTypeExpr(prog, errT), enc), nil
		}
		var inner eval.Value
		if v.Inner != nil {
			inner = *v.Inner
		}
		enc, err := encodeGoLiteral(prog, errT, inner)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("F5Result[%s, %s]{Ok: false, Err: %s}", goTypeExpr(prog, okT), goTypeExpr(prog, errT), enc), nil
	case eval.ValRecord:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		fields := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			enc, err := encodeGoLiteral(prog, lookupFieldType(rt, f.Name), f.Value)
			if err != nil {
				return "", err
			}
			fields[i] = fmt.Sprintf("%s: %s", goExportedIdent(f.Name), enc)
		}
		return fmt.Sprintf("%s{%s}", goExportedIdent(tName), strings.Join(fields, ", ")), nil
	case eval.ValChoice:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		goTName := goExportedIdent(tName)
		vCtor := goExportedIdent(v.Variant)
		if len(v.Fields) == 0 {
			return fmt.Sprintf("%s_%s()", goTName, vCtor), nil
		}
		var args []string
		if rt != nil && rt.Kind == ir.TypeChoice {
			for _, vr := range rt.Variants {
				if vr.Name == v.Variant {
					for _, vf := range vr.Fields {
						val := lookupNamedFieldVal(v.Fields, vf.Name)
						enc, err := encodeGoLiteral(prog, vf.Type, val)
						if err != nil {
							return "", err
						}
						args = append(args, enc)
					}
					break
				}
			}
		}
		if len(args) == 0 {
			for _, f := range v.Fields {
				enc, err := encodeGoLiteral(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value)
				if err != nil {
					return "", err
				}
				args = append(args, enc)
			}
		}
		return fmt.Sprintf("%s_%s(%s)", goTName, vCtor, strings.Join(args, ", ")), nil
	default:
		return "", &errUnsupportedEncoding{Target: TargetGo, Detail: fmt.Sprintf("unsupported argument kind %q", v.Kind)}
	}
}

func goTypeExpr(prog *ir.Program, t *ir.Type) string {
	if t == nil {
		return "F5Unit"
	}
	if t.Kind == ir.TypeNamed {
		td := prog.LookupType(t.Name)
		if td != nil && td.Body != nil && (td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice || td.Opaque) {
			return goExportedIdent(t.Name)
		}
		if td != nil && td.Body != nil {
			return goTypeExpr(prog, td.Body)
		}
	}
	switch t.Kind {
	case ir.TypeUnit:
		return "F5Unit"
	case ir.TypeBool:
		return "bool"
	case ir.TypeInt8:
		return "int8"
	case ir.TypeInt16:
		return "int16"
	case ir.TypeInt32:
		return "int32"
	case ir.TypeInt64:
		return "int64"
	case ir.TypeTimestamp:
		return "F5Timestamp"
	case ir.TypeDuration:
		return "F5Duration"
	case ir.TypeUInt8:
		return "uint8"
	case ir.TypeUInt16:
		return "uint16"
	case ir.TypeUInt32:
		return "uint32"
	case ir.TypeUInt64:
		return "uint64"
	case ir.TypeFloat64:
		return "float64"
	case ir.TypeFixed:
		return "F5Fixed"
	case ir.TypeUtf8:
		return "string"
	case ir.TypeBytes:
		return "[]byte"
	case ir.TypeSeq:
		return "[]" + goTypeExpr(prog, t.Elem)
	case ir.TypeMap:
		return fmt.Sprintf("F5Map[%s, %s]", goTypeExpr(prog, t.Key), goTypeExpr(prog, t.Elem))
	case ir.TypeSet:
		return fmt.Sprintf("F5Set[%s]", goTypeExpr(prog, t.Elem))
	case ir.TypeQueue:
		return fmt.Sprintf("F5Queue[%s]", goTypeExpr(prog, t.Elem))
	case ir.TypePQueue:
		pt := t.Priority
		if pt == nil {
			pt = t.Elem
		}
		return fmt.Sprintf("F5PQueue[%s, %s]", goTypeExpr(prog, t.Elem), goTypeExpr(prog, pt))
	case ir.TypeOption:
		return "F5Option[" + goTypeExpr(prog, t.Elem) + "]"
	case ir.TypeResult:
		return fmt.Sprintf("F5Result[%s, %s]", goTypeExpr(prog, t.Elem), goTypeExpr(prog, t.Err))
	case ir.TypeTuple:
		if len(t.Elems) == 0 {
			return "F5Unit"
		}
		if len(t.Elems) == 1 {
			return goTypeExpr(prog, t.Elems[0])
		}
		parts := make([]string, len(t.Elems))
		for i, el := range t.Elems {
			parts[i] = goTypeExpr(prog, el)
		}
		return fmt.Sprintf("F5Tuple%d[%s]", len(t.Elems), strings.Join(parts, ", "))
	default:
		return goExportedIdent(t.Name)
	}
}

func goScalarTypeName(rt *ir.Type, fallback ir.TypeKind) string {
	k := fallback
	if rt != nil && rt.Kind != "" {
		k = rt.Kind
	}
	switch k {
	case ir.TypeInt8:
		return "int8"
	case ir.TypeInt16:
		return "int16"
	case ir.TypeInt32:
		return "int32"
	case ir.TypeInt64:
		return "int64"
	case ir.TypeUInt8:
		return "uint8"
	case ir.TypeUInt16:
		return "uint16"
	case ir.TypeUInt32:
		return "uint32"
	case ir.TypeUInt64:
		return "uint64"
	default:
		return "int64"
	}
}

// --- Python expression encoding ---

func formatPyTuple(items []string) string {
	if len(items) == 0 {
		return "()"
	}
	if len(items) == 1 {
		return "(" + items[0] + ",)"
	}
	return "(" + strings.Join(items, ", ") + ")"
}

func encodePyExpr(prog *ir.Program, t *ir.Type, v eval.Value) (string, error) {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "None", nil
	case eval.ValBool:
		if v.BoolVal {
			return "True", nil
		}
		return "False", nil
	case eval.ValInt:
		return strconv.FormatInt(v.IntVal, 10), nil
	case eval.ValUInt:
		return strconv.FormatUint(v.UintVal, 10), nil
	case eval.ValFloat64:
		switch {
		case math.IsNaN(v.FloatVal):
			return `float("nan")`, nil
		case math.IsInf(v.FloatVal, 1):
			return `float("inf")`, nil
		case math.IsInf(v.FloatVal, -1):
			return `float("-inf")`, nil
		case v.FloatVal == 0 && math.Signbit(v.FloatVal):
			return "(-0.0)", nil
		}
		s := strconv.FormatFloat(v.FloatVal, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return s, nil
	case eval.ValFixed:
		prec := v.Precision
		if prec == 0 && rt != nil {
			prec = rt.Precision
		}
		return fmt.Sprintf("M.FariFixed(value=%d, scale=%d, precision=%d)", v.IntVal, v.Scale, prec), nil
	case eval.ValTimestamp:
		u := string(v.TimeUnit)
		if u == "" {
			u = "ms"
		}
		return fmt.Sprintf("M.FariTimestamp(value=%d, unit=%s)", v.IntVal, quotePyString(u)), nil
	case eval.ValDuration:
		u := string(v.TimeUnit)
		if u == "" {
			u = "ms"
		}
		return fmt.Sprintf("M.FariDuration(value=%d, unit=%s)", v.IntVal, quotePyString(u)), nil
	case eval.ValString:
		return quotePyString(v.StrVal), nil
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("\\x%02x", by)
		}
		return "b\"" + strings.Join(parts, "") + "\"", nil
	case eval.ValSeq:
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			enc, err := encodePyExpr(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return "[" + strings.Join(elems, ", ") + "]", nil
	case eval.ValMap:
		var kt, vt *ir.Type
		capN := v.Cap
		if rt != nil && rt.Kind == ir.TypeMap {
			kt, vt = rt.Key, rt.Elem
			if rt.Max > capN {
				capN = rt.Max
			}
		}
		sortedEnts := sortedMapEntries(v.Entries)
		pairs := make([]string, len(sortedEnts))
		for i, ent := range sortedEnts {
			ke, err := encodePyExpr(prog, kt, ent.Key)
			if err != nil {
				return "", err
			}
			ve, err := encodePyExpr(prog, vt, ent.Value)
			if err != nil {
				return "", err
			}
			pairs[i] = fmt.Sprintf("(%s, %s)", ke, ve)
		}
		return fmt.Sprintf("M.FariMap(max=%d, entries=%s)", capN, formatPyTuple(pairs)), nil
	case eval.ValSet:
		var et *ir.Type
		capN := v.Cap
		if rt != nil && rt.Kind == ir.TypeSet {
			et = rt.Elem
			if rt.Max > capN {
				capN = rt.Max
			}
		}
		sortedEls := sortedSetElems(v.Elems)
		elems := make([]string, len(sortedEls))
		for i, el := range sortedEls {
			enc, err := encodePyExpr(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return fmt.Sprintf("M.FariSet(max=%d, items=%s)", capN, formatPyTuple(elems)), nil
	case eval.ValQueue:
		var et *ir.Type
		capN := v.Cap
		if rt != nil && rt.Kind == ir.TypeQueue {
			et = rt.Elem
			if rt.Max > capN {
				capN = rt.Max
			}
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			enc, err := encodePyExpr(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return fmt.Sprintf("M.FariQueue(max=%d, items=%s)", capN, formatPyTuple(elems)), nil
	case eval.ValPQueue:
		var et, pt *ir.Type
		capN := v.Cap
		ord := v.PQOrder
		hasPrio := false
		if rt != nil && rt.Kind == ir.TypePQueue {
			et, pt = rt.Elem, rt.Priority
			if rt.Max > capN {
				capN = rt.Max
			}
			if ord == "" && rt.Order != "" {
				ord = rt.Order
			}
			hasPrio = rt.Priority != nil
		}
		if ord == "" {
			ord = ir.OrderAsc
		}
		sortedItems := sortedPQueueItems(v.PQItems, ord, hasPrio)
		items := make([]string, len(sortedItems))
		nextSeq := v.PQNextID
		for i, it := range sortedItems {
			ee, err := encodePyExpr(prog, et, it.Elem)
			if err != nil {
				return "", err
			}
			pe := "None"
			if hasPrio || it.HasPriority {
				pe, err = encodePyExpr(prog, pt, it.Priority)
				if err != nil {
					return "", err
				}
			}
			seq := it.Seq
			if seq >= nextSeq {
				nextSeq = seq + 1
			}
			items[i] = fmt.Sprintf("(%s, %s, %d)", ee, pe, seq)
		}
		return fmt.Sprintf("M.FariPQueue(max=%d, order=%s, next_seq=%d, items=%s)", capN, quotePyString(string(ord)), nextSeq, formatPyTuple(items)), nil
	case eval.ValTuple:
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil && i < len(rt.Elems) {
				et = rt.Elems[i]
			}
			enc, err := encodePyExpr(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return formatPyTuple(elems), nil
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return "M.FariNone()", nil
		}
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		enc, err := encodePyExpr(prog, et, *v.Inner)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("M.FariSome(%s)", enc), nil
	case eval.ValResult:
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			enc, err := encodePyExpr(prog, okT, *v.Inner)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("M.FariOk(%s)", enc), nil
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		enc, err := encodePyExpr(prog, errT, errV)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("M.FariErr(%s)", enc), nil
	case eval.ValRecord:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		args := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			enc, err := encodePyExpr(prog, lookupFieldType(rt, f.Name), f.Value)
			if err != nil {
				return "", err
			}
			args[i] = fmt.Sprintf("%s=%s", f.Name, enc)
		}
		return fmt.Sprintf("M.%s(%s)", tName, strings.Join(args, ", ")), nil
	case eval.ValChoice:
		tName := v.TypeName
		if tName == "" && t != nil {
			tName = t.Name
		}
		args := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			enc, err := encodePyExpr(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value)
			if err != nil {
				return "", err
			}
			args[i] = fmt.Sprintf("%s=%s", f.Name, enc)
		}
		return fmt.Sprintf("M.%s_%s(%s)", tName, v.Variant, strings.Join(args, ", ")), nil
	default:
		return "", &errUnsupportedEncoding{Target: TargetPython, Detail: fmt.Sprintf("unsupported argument kind %q", v.Kind)}
	}
}

func goExportedIdent(name string) string {
	return emitgo.ExportedIdent(name)
}

func toSafeFrag(name string) string {
	if name == "" {
		return "anon"
	}
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func sanitizeRunnerIdent(name string) string {
	return strings.ReplaceAll(toSafeFrag(name), "-", "_")
}

func lookupNamedFieldVal(fields []eval.NamedValue, name string) eval.Value {
	for _, f := range fields {
		if f.Name == name {
			return f.Value
		}
	}
	return eval.UnitVal()
}
