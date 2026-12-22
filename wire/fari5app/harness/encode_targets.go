package harness

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func quoteJSString(s string) string {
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
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else if r > 0xffff {
				r1, r2 := utf16.EncodeRune(r)
				fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
			} else if r > 0x7e {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func quoteErlBinary(s string) string {
	if len(s) == 0 {
		return `<<>>`
	}
	allPrintableASCII := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			allPrintableASCII = false
			break
		}
	}
	if allPrintableASCII {
		var b strings.Builder
		b.Grow(len(s) + 6)
		b.WriteString(`<<"`)
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '"':
				b.WriteString(`\"`)
			case '\\':
				b.WriteString(`\\`)
			default:
				b.WriteByte(s[i])
			}
		}
		b.WriteString(`">>`)
		return b.String()
	}
	parts := make([]string, len(s))
	for i := 0; i < len(s); i++ {
		parts[i] = strconv.Itoa(int(s[i]))
	}
	return "<<" + strings.Join(parts, ",") + ">>"
}

// --- JS expression encoding ---

func encodeJSExpr(prog *ir.Program, t *ir.Type, v eval.Value) (string, error) {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "null", nil
	case eval.ValBool:
		if v.BoolVal {
			return "true", nil
		}
		return "false", nil
	case eval.ValInt:
		if (rt != nil && rt.Kind == ir.TypeInt64) || v.Width == ir.TypeInt64 {
			return strconv.FormatInt(v.IntVal, 10) + "n", nil
		}
		return strconv.FormatInt(v.IntVal, 10), nil
	case eval.ValUInt:
		if (rt != nil && rt.Kind == ir.TypeUInt64) || v.Width == ir.TypeUInt64 {
			return strconv.FormatUint(v.UintVal, 10) + "n", nil
		}
		return strconv.FormatUint(v.UintVal, 10), nil
	case eval.ValFloat64:
		switch {
		case math.IsNaN(v.FloatVal):
			return "Number.NaN", nil
		case math.IsInf(v.FloatVal, 1):
			return "Number.POSITIVE_INFINITY", nil
		case math.IsInf(v.FloatVal, -1):
			return "Number.NEGATIVE_INFINITY", nil
		case v.FloatVal == 0 && math.Signbit(v.FloatVal):
			return "(-0.0)", nil
		}
		return strconv.FormatFloat(v.FloatVal, 'g', -1, 64), nil
	case eval.ValFixed:
		prec := v.Precision
		if prec == 0 && rt != nil {
			prec = rt.Precision
		}
		return fmt.Sprintf(`{ kind: "fixed", value: %dn, scale: %d, precision: %d }`, v.IntVal, v.Scale, prec), nil
	case eval.ValTimestamp:
		u := string(v.TimeUnit)
		if u == "" {
			u = "ms"
		}
		return fmt.Sprintf(`{ kind: "timestamp", value: %dn, unit: %s }`, v.IntVal, quoteJSString(u)), nil
	case eval.ValDuration:
		u := string(v.TimeUnit)
		if u == "" {
			u = "ms"
		}
		return fmt.Sprintf(`{ kind: "duration", value: %dn, unit: %s }`, v.IntVal, quoteJSString(u)), nil
	case eval.ValString:
		return quoteJSString(v.StrVal), nil
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("%d", by)
		}
		return "new Uint8Array([" + strings.Join(parts, ", ") + "])", nil
	case eval.ValSeq, eval.ValTuple:
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil {
				if rt.Kind == ir.TypeSeq {
					et = rt.Elem
				} else if rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
					et = rt.Elems[i]
				}
			}
			enc, err := encodeJSExpr(prog, et, el)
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
			ke, err := encodeJSExpr(prog, kt, ent.Key)
			if err != nil {
				return "", err
			}
			ve, err := encodeJSExpr(prog, vt, ent.Value)
			if err != nil {
				return "", err
			}
			pairs[i] = fmt.Sprintf("[%s, %s]", ke, ve)
		}
		return fmt.Sprintf(`{ kind: "map", max: %d, entries: [%s] }`, capN, strings.Join(pairs, ", ")), nil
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
			enc, err := encodeJSExpr(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return fmt.Sprintf(`{ kind: "set", max: %d, items: [%s] }`, capN, strings.Join(elems, ", ")), nil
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
			enc, err := encodeJSExpr(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return fmt.Sprintf(`{ kind: "queue", max: %d, items: [%s] }`, capN, strings.Join(elems, ", ")), nil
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
			ee, err := encodeJSExpr(prog, et, it.Elem)
			if err != nil {
				return "", err
			}
			pe := "null"
			if hasPrio || it.HasPriority {
				pe, err = encodeJSExpr(prog, pt, it.Priority)
				if err != nil {
					return "", err
				}
			}
			seq := it.Seq
			if seq >= nextSeq {
				nextSeq = seq + 1
			}
			items[i] = fmt.Sprintf(`{ elem: %s, prio: %s, seq: %d }`, ee, pe, seq)
		}
		return fmt.Sprintf(`{ kind: "pqueue", max: %d, order: %s, nextSeq: %d, items: [%s] }`, capN, quoteJSString(string(ord)), nextSeq, strings.Join(items, ", ")), nil
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return `{ tag: "none" }`, nil
		}
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		enc, err := encodeJSExpr(prog, et, *v.Inner)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf(`{ tag: "some", value: %s }`, enc), nil
	case eval.ValResult:
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			enc, err := encodeJSExpr(prog, okT, *v.Inner)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf(`{ ok: true, value: %s }`, enc), nil
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		enc, err := encodeJSExpr(prog, errT, errV)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf(`{ ok: false, error: %s }`, enc), nil
	case eval.ValRecord:
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			enc, err := encodeJSExpr(prog, lookupFieldType(rt, f.Name), f.Value)
			if err != nil {
				return "", err
			}
			parts[i] = fmt.Sprintf("%s: %s", f.Name, enc)
		}
		return "{" + strings.Join(parts, ", ") + "}", nil
	case eval.ValChoice:
		hasTagField := false
		for _, f := range v.Fields {
			if f.Name == "tag" {
				hasTagField = true
				break
			}
		}
		tagNum := v.Tag
		if rt != nil && rt.Kind == ir.TypeChoice {
			for idx, vr := range rt.Variants {
				if vr.Name == v.Variant {
					if vr.Tag != 0 {
						tagNum = vr.Tag
					} else if tagNum == 0 {
						tagNum = uint32(idx + 1)
					}
					for _, vf := range vr.Fields {
						if vf.Name == "tag" {
							hasTagField = true
						}
					}
					break
				}
			}
		}
		if hasTagField {
			return "", &errUnsupportedEncoding{
				Target: TargetJS,
				Detail: fmt.Sprintf("choice variant %q has a payload field named %q and cannot be branded externally for emitjs", v.Variant, "tag"),
			}
		}
		var parts []string
		parts = append(parts, fmt.Sprintf("tag: %s", quoteJSString(v.Variant)))
		if tagNum != 0 {
			parts = append(parts, fmt.Sprintf("__tag: %d", tagNum))
		}
		for _, f := range v.Fields {
			enc, err := encodeJSExpr(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value)
			if err != nil {
				return "", err
			}
			parts = append(parts, fmt.Sprintf("%s: %s", f.Name, enc))
		}
		return "{" + strings.Join(parts, ", ") + "}", nil
	default:
		return "", &errUnsupportedEncoding{Target: TargetJS, Detail: fmt.Sprintf("unsupported argument kind %q", v.Kind)}
	}
}

// --- Erlang/OTP term encoding ---

func encodeErlTerm(prog *ir.Program, t *ir.Type, v eval.Value) (string, error) {
	rt := resolveAliasProg(prog, t)
	switch v.Kind {
	case eval.ValUnit:
		return "ok", nil
	case eval.ValBool:
		if v.BoolVal {
			return "true", nil
		}
		return "false", nil
	case eval.ValInt:
		return strconv.FormatInt(v.IntVal, 10), nil
	case eval.ValUInt:
		return strconv.FormatUint(v.UintVal, 10), nil
	case eval.ValFloat64:
		return "", &errUnsupportedEncoding{Target: TargetOTP, Detail: "Float64 is unsupported on erlang_otp"}
	case eval.ValFixed:
		return fmt.Sprintf("{fixed, %d, %d}", v.IntVal, v.Scale), nil
	case eval.ValTimestamp, eval.ValDuration:
		return strconv.FormatInt(v.IntVal, 10), nil
	case eval.ValString:
		return quoteErlBinary(v.StrVal), nil
	case eval.ValBytes:
		parts := make([]string, len(v.BytesVal))
		for i, by := range v.BytesVal {
			parts[i] = fmt.Sprintf("%d", by)
		}
		return "<<" + strings.Join(parts, ",") + ">>", nil
	case eval.ValSeq:
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			enc, err := encodeErlTerm(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return "[" + strings.Join(elems, ", ") + "]", nil
	case eval.ValMap:
		var kt, vt *ir.Type
		if rt != nil && rt.Kind == ir.TypeMap {
			kt, vt = rt.Key, rt.Elem
		}
		sortedEnts := sortedMapEntries(v.Entries)
		parts := make([]string, len(sortedEnts))
		for i, ent := range sortedEnts {
			ke, err := encodeErlTerm(prog, kt, ent.Key)
			if err != nil {
				return "", err
			}
			ve, err := encodeErlTerm(prog, vt, ent.Value)
			if err != nil {
				return "", err
			}
			parts[i] = fmt.Sprintf("%s => %s", ke, ve)
		}
		return "#{" + strings.Join(parts, ", ") + "}", nil
	case eval.ValSet:
		var et *ir.Type
		if rt != nil && rt.Kind == ir.TypeSet {
			et = rt.Elem
		}
		sortedEls := sortedSetElems(v.Elems)
		elems := make([]string, len(sortedEls))
		for i, el := range sortedEls {
			enc, err := encodeErlTerm(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return "ordsets:from_list([" + strings.Join(elems, ", ") + "])", nil
	case eval.ValQueue:
		var et *ir.Type
		if rt != nil && rt.Kind == ir.TypeQueue {
			et = rt.Elem
		}
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			enc, err := encodeErlTerm(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return "[" + strings.Join(elems, ", ") + "]", nil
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
		sortedItems := sortedPQueueItems(v.PQItems, ord, hasPrio)
		items := make([]string, len(sortedItems))
		nextSeq := v.PQNextID
		for i, it := range sortedItems {
			ee, err := encodeErlTerm(prog, et, it.Elem)
			if err != nil {
				return "", err
			}
			seq := it.Seq
			if seq >= nextSeq {
				nextSeq = seq + 1
			}
			if hasPrio || it.HasPriority {
				pe, err := encodeErlTerm(prog, pt, it.Priority)
				if err != nil {
					return "", err
				}
				items[i] = fmt.Sprintf("{%s, %d, %s, %s}", pe, seq, ee, pe)
			} else {
				items[i] = fmt.Sprintf("{%s, %d, %s, undefined}", ee, seq, ee)
			}
		}
		ordAtom := "asc"
		if ord == ir.OrderDesc {
			ordAtom = "desc"
		}
		return fmt.Sprintf("#{items => [%s], order => %s, has_prio => %t, next_seq => %d}", strings.Join(items, ", "), ordAtom, hasPrio, nextSeq), nil
	case eval.ValTuple:
		elems := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			var et *ir.Type
			if rt != nil && i < len(rt.Elems) {
				et = rt.Elems[i]
			}
			enc, err := encodeErlTerm(prog, et, el)
			if err != nil {
				return "", err
			}
			elems[i] = enc
		}
		return "{" + strings.Join(elems, ", ") + "}", nil
	case eval.ValOption:
		if !v.IsSome || v.Inner == nil {
			return "none", nil
		}
		var et *ir.Type
		if rt != nil {
			et = rt.Elem
		}
		enc, err := encodeErlTerm(prog, et, *v.Inner)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("{some, %s}", enc), nil
	case eval.ValResult:
		if v.IsOk && v.Inner != nil {
			var okT *ir.Type
			if rt != nil {
				okT = rt.Elem
			}
			enc, err := encodeErlTerm(prog, okT, *v.Inner)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("{ok, %s}", enc), nil
		}
		var errV eval.Value
		if v.Inner != nil {
			errV = *v.Inner
		}
		var errT *ir.Type
		if rt != nil {
			errT = rt.Err
		}
		enc, err := encodeErlTerm(prog, errT, errV)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("{err, %s}", enc), nil
	case eval.ValRecord:
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			enc, err := encodeErlTerm(prog, lookupFieldType(rt, f.Name), f.Value)
			if err != nil {
				return "", err
			}
			parts[i] = fmt.Sprintf("'%s' => %s", f.Name, enc)
		}
		return "#{" + strings.Join(parts, ", ") + "}", nil
	case eval.ValChoice:
		if len(v.Fields) == 0 {
			return "'" + v.Variant + "'", nil
		}
		parts := []string{"'" + v.Variant + "'"}
		if rt != nil && rt.Kind == ir.TypeChoice {
			for _, vr := range rt.Variants {
				if vr.Name == v.Variant {
					for _, vf := range vr.Fields {
						val := lookupNamedFieldVal(v.Fields, vf.Name)
						enc, err := encodeErlTerm(prog, vf.Type, val)
						if err != nil {
							return "", err
						}
						parts = append(parts, enc)
					}
					break
				}
			}
		}
		if len(parts) == 1 {
			for _, f := range v.Fields {
				enc, err := encodeErlTerm(prog, lookupVariantFieldType(rt, v.Variant, f.Name), f.Value)
				if err != nil {
					return "", err
				}
				parts = append(parts, enc)
			}
		}
		return "{" + strings.Join(parts, ", ") + "}", nil
	default:
		return "", &errUnsupportedEncoding{Target: TargetOTP, Detail: fmt.Sprintf("unsupported argument kind %q", v.Kind)}
	}
}
