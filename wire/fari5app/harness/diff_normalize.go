package harness

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// --- Go output normalization & batch response parsing ---

func normalizeGoOutputJSON(prog *ir.Program, t *ir.Type, rawJSON []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode Go output JSON: %w", err)
	}
	return normalizeParsedTargetValue(prog, t, parsed)
}

func normalizeParsedTargetValue(prog *ir.Program, t *ir.Type, raw any) (any, error) {
	rt := resolveAliasProg(prog, t)
	if rt == nil || rt.Kind == ir.TypeUnit {
		return map[string]any{"kind": "unit"}, nil
	}
	switch rt.Kind {
	case ir.TypeBool:
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("expected bool JSON value, got %T (%v)", raw, raw)
		}
		return map[string]any{"kind": "bool", "v": b}, nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64, ir.TypeTimestamp, ir.TypeDuration:
		switch x := raw.(type) {
		case json.Number:
			s := strings.TrimSpace(x.String())
			if _, ok := new(big.Int).SetString(s, 10); !ok {
				return nil, fmt.Errorf("expected integer JSON number for %s, got %q", rt.Kind, s)
			}
			return map[string]any{"kind": "int", "v": s}, nil
		case int64:
			return map[string]any{"kind": "int", "v": strconv.FormatInt(x, 10)}, nil
		case uint64:
			return map[string]any{"kind": "int", "v": strconv.FormatUint(x, 10)}, nil
		default:
			return nil, fmt.Errorf("expected integer JSON number for %s, got %T (%v)", rt.Kind, raw, raw)
		}
	case ir.TypeFloat64:
		if raw == nil {
			return nil, fmt.Errorf("expected float64 JSON value, got null")
		}
		if s, ok := raw.(string); ok {
			switch s {
			case "NaN", "+Inf", "-Inf":
				return map[string]any{"kind": "float", "v": s}, nil
			case "-0":
				return map[string]any{"kind": "float", "v": "-0"}, nil
			case "0":
				return map[string]any{"kind": "float", "v": "0"}, nil
			default:
				return nil, fmt.Errorf("expected float64 JSON number or special marker, got string %q", s)
			}
		}
		var fv float64
		switch x := raw.(type) {
		case json.Number:
			var err error
			fv, err = x.Float64()
			if err != nil {
				return nil, fmt.Errorf("invalid float64 JSON number %q: %w", x.String(), err)
			}
		case float64:
			fv = x
		default:
			return nil, fmt.Errorf("expected float64 JSON value, got %T (%v)", raw, raw)
		}
		return map[string]any{"kind": "float", "v": formatCanonFloat64(fv)}, nil
	case ir.TypeFixed:
		switch x := raw.(type) {
		case json.Number:
			s := strings.TrimSpace(x.String())
			if _, ok := new(big.Int).SetString(s, 10); !ok {
				return nil, fmt.Errorf("expected integer JSON number for Fixed, got %q", s)
			}
			return map[string]any{"kind": "fixed", "v": s, "scale": int(rt.Scale)}, nil
		case int64:
			return map[string]any{"kind": "fixed", "v": strconv.FormatInt(x, 10), "scale": int(rt.Scale)}, nil
		default:
			return nil, fmt.Errorf("expected Fixed JSON number, got %T (%v)", raw, raw)
		}
	case ir.TypeUtf8:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("expected string JSON value for Utf8, got %T (%v)", raw, raw)
		}
		return map[string]any{"kind": "str", "v": s}, nil
	case ir.TypeBytes:
		// Go json.Marshal encodes nil []byte as null, non-nil []byte as base64 string;
		// f5HarnessSanitizeValue encodes []byte as []int.
		if raw == nil {
			return map[string]any{"kind": "bytes", "v": []int{}}, nil
		}
		if b64, ok := raw.(string); ok {
			var out []byte
			encB64, mErr := json.Marshal(b64)
			if mErr != nil {
				return nil, fmt.Errorf("marshal base64 bytes string: %w", mErr)
			}
			if uErr := json.Unmarshal(encB64, &out); uErr != nil {
				return nil, fmt.Errorf("invalid base64 JSON value for Bytes: %w", uErr)
			}
			arr := make([]int, len(out))
			for i, by := range out {
				arr[i] = int(by)
			}
			return map[string]any{"kind": "bytes", "v": arr}, nil
		}
		if arr, ok := raw.([]any); ok {
			out := make([]int, len(arr))
			for i, el := range arr {
				num, ok := el.(json.Number)
				if !ok {
					return nil, fmt.Errorf("expected byte integer at Bytes[%d], got %T (%v)", i, el, el)
				}
				iv, err := num.Int64()
				if err != nil || iv < 0 || iv > 255 {
					return nil, fmt.Errorf("invalid byte value at Bytes[%d]: %q", i, num.String())
				}
				out[i] = int(iv)
			}
			return map[string]any{"kind": "bytes", "v": out}, nil
		}
		return nil, fmt.Errorf("expected Bytes JSON base64 string, byte array, or null, got %T (%v)", raw, raw)
	case ir.TypeSeq:
		if raw == nil {
			return map[string]any{"kind": "seq", "v": []any{}}, nil
		}
		arr, ok := jsonItems(prog, rt.Elem, raw)
		if !ok {
			return nil, fmt.Errorf("expected JSON array for Seq, got %T (%v)", raw, raw)
		}
		out := make([]any, len(arr))
		for i, el := range arr {
			nv, err := normalizeParsedTargetValue(prog, rt.Elem, el)
			if err != nil {
				return nil, fmt.Errorf("seq[%d]: %w", i, err)
			}
			out[i] = nv
		}
		return map[string]any{"kind": "seq", "v": out}, nil
	case ir.TypeMap:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for Map, got %T (%v)", raw, raw)
		}
		rawEntriesVal, exists := m["entries"]
		if !exists {
			return nil, fmt.Errorf("missing required field \"entries\" on Map JSON object")
		}
		var rawEntries []any
		if rawEntriesVal != nil {
			rawEntries, ok = rawEntriesVal.([]any)
			if !ok {
				return nil, fmt.Errorf("expected JSON array for Map.entries, got %T", rawEntriesVal)
			}
		}
		entries := make([][]any, 0, len(rawEntries))
		for i, item := range rawEntries {
			em, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("expected JSON object for Map.entries[%d], got %T", i, item)
			}
			kRaw, kOk := em["key"]
			if !kOk {
				return nil, fmt.Errorf("missing \"key\" in Map.entries[%d]", i)
			}
			vRaw, vOk := em["val"]
			if !vOk {
				return nil, fmt.Errorf("missing \"val\" in Map.entries[%d]", i)
			}
			kv, err := normalizeParsedTargetValue(prog, rt.Key, kRaw)
			if err != nil {
				return nil, fmt.Errorf("map[%d].key: %w", i, err)
			}
			vv, err := normalizeParsedTargetValue(prog, rt.Elem, vRaw)
			if err != nil {
				return nil, fmt.Errorf("map[%d].val: %w", i, err)
			}
			entries = append(entries, []any{kv, vv})
		}
		out := make([]any, len(entries))
		for i, e := range entries {
			out[i] = e
		}
		return map[string]any{"kind": "map", "entries": out}, nil
	case ir.TypeSet:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for Set, got %T (%v)", raw, raw)
		}
		rawItemsVal, exists := m["items"]
		if !exists {
			return nil, fmt.Errorf("missing required field \"items\" on Set JSON object")
		}
		var rawItems []any
		if rawItemsVal != nil {
			rawItems, ok = jsonItems(prog, rt.Elem, rawItemsVal)
			if !ok {
				return nil, fmt.Errorf("expected JSON array for Set.items, got %T", rawItemsVal)
			}
		}
		items := make([]any, 0, len(rawItems))
		for i, el := range rawItems {
			nv, err := normalizeParsedTargetValue(prog, rt.Elem, el)
			if err != nil {
				return nil, fmt.Errorf("set[%d]: %w", i, err)
			}
			items = append(items, nv)
		}
		return map[string]any{"kind": "set", "items": items}, nil
	case ir.TypeQueue:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for Queue, got %T (%v)", raw, raw)
		}
		rawItemsVal, exists := m["items"]
		if !exists {
			return nil, fmt.Errorf("missing required field \"items\" on Queue JSON object")
		}
		var rawItems []any
		if rawItemsVal != nil {
			rawItems, ok = jsonItems(prog, rt.Elem, rawItemsVal)
			if !ok {
				return nil, fmt.Errorf("expected JSON array for Queue.items, got %T", rawItemsVal)
			}
		}
		items := make([]any, 0, len(rawItems))
		for i, el := range rawItems {
			nv, err := normalizeParsedTargetValue(prog, rt.Elem, el)
			if err != nil {
				return nil, fmt.Errorf("queue[%d]: %w", i, err)
			}
			items = append(items, nv)
		}
		return map[string]any{"kind": "queue", "items": items}, nil
	case ir.TypePQueue:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for PQueue, got %T (%v)", raw, raw)
		}
		rawItemsVal, exists := m["items"]
		if !exists {
			return nil, fmt.Errorf("missing required field \"items\" on PQueue JSON object")
		}
		var rawItems []any
		if rawItemsVal != nil {
			rawItems, ok = rawItemsVal.([]any)
			if !ok {
				return nil, fmt.Errorf("expected JSON array for PQueue.items, got %T", rawItemsVal)
			}
		}
		ord := rt.Order
		if ord == "" {
			ord = ir.OrderAsc
		}
		hasPrio := rt.Priority != nil
		prioT := rt.Priority
		if prioT == nil {
			prioT = rt.Elem
		}
		type pqNorm struct {
			elem any
			prio any
			seq  uint64
		}
		parsedItems := make([]pqNorm, 0, len(rawItems))
		for i, item := range rawItems {
			im, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("expected JSON object for PQueue.items[%d], got %T", i, item)
			}
			eRaw, eOk := im["elem"]
			if !eOk {
				return nil, fmt.Errorf("missing \"elem\" in PQueue.items[%d]", i)
			}
			ev, err := normalizeParsedTargetValue(prog, rt.Elem, eRaw)
			if err != nil {
				return nil, fmt.Errorf("pqueue[%d].elem: %w", i, err)
			}
			pv := ev
			if hasPrio {
				pRaw, pOk := im["prio"]
				if !pOk {
					return nil, fmt.Errorf("missing \"prio\" in PQueue.items[%d]", i)
				}
				pv, err = normalizeParsedTargetValue(prog, prioT, pRaw)
				if err != nil {
					return nil, fmt.Errorf("pqueue[%d].prio: %w", i, err)
				}
			}
			seq := uint64(i)
			if sNum, ok := im["seq"].(json.Number); ok {
				if u, uErr := strconv.ParseUint(sNum.String(), 10, 64); uErr == nil {
					seq = u
				}
			}
			parsedItems = append(parsedItems, pqNorm{elem: ev, prio: pv, seq: seq})
		}
		sort.SliceStable(parsedItems, func(i, j int) bool {
			c := compareCanonValues(parsedItems[i].prio, parsedItems[j].prio)
			if ord == ir.OrderDesc {
				c = -c
			}
			if c != 0 {
				return c < 0
			}
			return parsedItems[i].seq < parsedItems[j].seq
		})
		out := make([]any, len(parsedItems))
		for i, it := range parsedItems {
			obj := map[string]any{"elem": it.elem}
			if hasPrio {
				obj["prio"] = it.prio
			}
			out[i] = obj
		}
		return map[string]any{"kind": "pqueue", "order": string(ord), "items": out}, nil
	case ir.TypeTuple:
		if len(rt.Elems) == 0 {
			if m, ok := raw.(map[string]any); ok && len(m) == 0 {
				return map[string]any{"kind": "seq", "v": []any{}}, nil
			}
			if arr, ok := raw.([]any); ok && len(arr) == 0 {
				return map[string]any{"kind": "seq", "v": []any{}}, nil
			}
			return nil, fmt.Errorf("expected empty unit object or empty array for 0-tuple, got %T (%v)", raw, raw)
		}
		if len(rt.Elems) == 1 {
			nv, err := normalizeParsedTargetValue(prog, rt.Elems[0], raw)
			if err != nil {
				return nil, fmt.Errorf("tuple[0]: %w", err)
			}
			return map[string]any{"kind": "seq", "v": []any{nv}}, nil
		}
		arr, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON array for Tuple, got %T (%v)", raw, raw)
		}
		if len(arr) != len(rt.Elems) {
			return nil, fmt.Errorf("tuple length mismatch: got %d, want %d", len(arr), len(rt.Elems))
		}
		out := make([]any, len(arr))
		for i, el := range arr {
			nv, err := normalizeParsedTargetValue(prog, rt.Elems[i], el)
			if err != nil {
				return nil, fmt.Errorf("tuple[%d]: %w", i, err)
			}
			out[i] = nv
		}
		return map[string]any{"kind": "seq", "v": out}, nil
	case ir.TypeOption:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for Option, got %T (%v)", raw, raw)
		}
		some, ok := m["some"].(bool)
		if !ok {
			return nil, fmt.Errorf("missing or non-bool \"some\" field on Option JSON object")
		}
		if !some {
			return map[string]any{"kind": "option", "some": false}, nil
		}
		valRaw, exists := m["val"]
		if !exists {
			return nil, fmt.Errorf("missing \"val\" field on Option(some=true) JSON object")
		}
		nv, err := normalizeParsedTargetValue(prog, rt.Elem, valRaw)
		if err != nil {
			return nil, fmt.Errorf("option.val: %w", err)
		}
		return map[string]any{"kind": "option", "some": true, "v": nv}, nil
	case ir.TypeResult:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for Result, got %T (%v)", raw, raw)
		}
		okFlag, ok := m["ok"].(bool)
		if !ok {
			return nil, fmt.Errorf("missing or non-bool \"ok\" field on Result JSON object")
		}
		if okFlag {
			valRaw, exists := m["val"]
			if !exists {
				return nil, fmt.Errorf("missing \"val\" field on Result(ok=true) JSON object")
			}
			nv, err := normalizeParsedTargetValue(prog, rt.Elem, valRaw)
			if err != nil {
				return nil, fmt.Errorf("result.val: %w", err)
			}
			return map[string]any{"kind": "result", "ok": true, "v": nv}, nil
		}
		errRaw, exists := m["err"]
		if !exists {
			return nil, fmt.Errorf("missing \"err\" field on Result(ok=false) JSON object")
		}
		nv, err := normalizeParsedTargetValue(prog, rt.Err, errRaw)
		if err != nil {
			return nil, fmt.Errorf("result.err: %w", err)
		}
		return map[string]any{"kind": "result", "ok": false, "v": nv}, nil
	case ir.TypeRecord:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for Record, got %T (%v)", raw, raw)
		}
		fields := make(map[string]any, len(rt.Fields))
		for _, f := range rt.Fields {
			jName := f.JsonName
			if jName == "" {
				jName = f.Name
			}
			fv, exists := m[jName]
			if !exists {
				fv, exists = m[f.Name]
			}
			if !exists {
				if ft := resolveAliasProg(prog, f.Type); f.OmitIfMissing && ft != nil && ft.Kind == ir.TypeOption {
					fields[f.Name] = map[string]any{"kind": "option", "some": false}
					continue
				}
				return nil, fmt.Errorf("missing required record field %q (json %q)", f.Name, jName)
			}
			nv, err := normalizeParsedTargetValue(prog, f.Type, fv)
			if err != nil {
				return nil, fmt.Errorf("record.%s: %w", f.Name, err)
			}
			fields[f.Name] = nv
		}
		return map[string]any{"kind": "record", "fields": fields}, nil
	case ir.TypeChoice:
		m, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object for Choice, got %T (%v)", raw, raw)
		}
		tag, ok := m["tag"].(string)
		if !ok || tag == "" {
			return nil, fmt.Errorf("missing or non-string \"tag\" field on Choice JSON object")
		}
		var matchedVar *ir.VariantDecl
		for i := range rt.Variants {
			if rt.Variants[i].Name == tag {
				matchedVar = &rt.Variants[i]
				break
			}
		}
		if matchedVar == nil {
			return nil, fmt.Errorf("unknown choice variant %q", tag)
		}
		fields := make(map[string]any, len(matchedVar.Fields))
		if len(matchedVar.Fields) > 0 {
			fRaw, ok := m["fields"].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("missing or non-object \"fields\" for choice variant %q", tag)
			}
			for _, f := range matchedVar.Fields {
				jName := f.JsonName
				if jName == "" {
					jName = f.Name
				}
				fv, exists := fRaw[jName]
				if !exists {
					fv, exists = fRaw[f.Name]
				}
				if !exists {
					return nil, fmt.Errorf("missing required field %q (json %q) on choice variant %q", f.Name, jName, tag)
				}
				nv, err := normalizeParsedTargetValue(prog, f.Type, fv)
				if err != nil {
					return nil, fmt.Errorf("choice.%s.%s: %w", tag, f.Name, err)
				}
				fields[f.Name] = nv
			}
		}
		return map[string]any{"kind": "choice", "tag": tag, "fields": fields}, nil
	case ir.TypeTicket:
		return map[string]any{"kind": "ticket"}, nil
	default:
		return map[string]any{"kind": "other", "v": fmt.Sprint(raw)}, nil
	}
}

func compareCanonValues(a, b any) int {
	ma, oka := a.(map[string]any)
	mb, okb := b.(map[string]any)
	if !oka || !okb {
		sa, sb := fmt.Sprint(a), fmt.Sprint(b)
		return strings.Compare(sa, sb)
	}
	ka, _ := ma["kind"].(string)
	kb, _ := mb["kind"].(string)
	if ka != kb {
		return strings.Compare(ka, kb)
	}
	switch ka {
	case "int", "fixed":
		sa, _ := ma["v"].(string)
		sb, _ := mb["v"].(string)
		ba, oka := new(big.Int).SetString(sa, 10)
		bb, okb := new(big.Int).SetString(sb, 10)
		if oka && okb {
			return ba.Cmp(bb)
		}
		return strings.Compare(sa, sb)
	case "float":
		sa, _ := ma["v"].(string)
		sb, _ := mb["v"].(string)
		if sa == sb {
			return 0
		}
		if sa == "NaN" {
			return 1
		}
		if sb == "NaN" {
			return -1
		}
		fa, erra := strconv.ParseFloat(sa, 64)
		fb, errb := strconv.ParseFloat(sb, 64)
		if erra == nil && errb == nil {
			if fa < fb {
				return -1
			}
			if fa > fb {
				return 1
			}
			if fa == 0 && fb == 0 {
				saNeg := math.Signbit(fa)
				sbNeg := math.Signbit(fb)
				if saNeg != sbNeg {
					if saNeg {
						return -1
					}
					return 1
				}
			}
			return 0
		}
		return strings.Compare(sa, sb)
	case "bool":
		ba, _ := ma["v"].(bool)
		bb, _ := mb["v"].(bool)
		if ba == bb {
			return 0
		}
		if !ba {
			return -1
		}
		return 1
	case "str":
		sa, _ := ma["v"].(string)
		sb, _ := mb["v"].(string)
		return strings.Compare(sa, sb)
	default:
		ra, _ := json.Marshal(ma)
		rb, _ := json.Marshal(mb)
		return bytes.Compare(ra, rb)
	}
}

type runnerCaseEnvelope struct {
	OK    bool   `json:"ok"`
	Trap  bool   `json:"trap"`
	Infra bool   `json:"infra"`
	Code  string `json:"code"`
	Canon any    `json:"canon"`
	Err   string `json:"err"`
}

func parseBatchCanonOutput(tg TargetKind, raw string, expectedCount int) []TargetOutcome {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	var env struct {
		Cases []runnerCaseEnvelope `json:"cases"`
	}
	dec := json.NewDecoder(strings.NewReader(last))
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil {
		return repeatOutcome(infraErrorOutcome(tg, 1, fmt.Sprintf("unmarshal %s output (%v): %s", tg, err, raw)), expectedCount)
	}
	if len(env.Cases) == 1 && env.Cases[0].Infra && expectedCount > 1 {
		return repeatOutcome(infraErrorOutcome(tg, 1, env.Cases[0].Err), expectedCount)
	}
	if len(env.Cases) != expectedCount {
		return repeatOutcome(infraErrorOutcome(tg, 1, fmt.Sprintf("%s returned %d case outcomes, expected %d: %s", tg, len(env.Cases), expectedCount, raw)), expectedCount)
	}
	out := make([]TargetOutcome, expectedCount)
	for i, ce := range env.Cases {
		out[i] = outcomeFromEnvelope(tg, ce)
	}
	return out
}

func outcomeFromEnvelope(tg TargetKind, env runnerCaseEnvelope) TargetOutcome {
	switch w5ClassifyRunnerEnvelope(env.OK, env.Trap, env.Infra) {
	case OutcomeTrap:
		return trapOutcome(tg, canonicalTrapCode(env.Code, env.Err), env.Err)
	case OutcomeInfraError:
		return infraErrorOutcome(tg, 1, env.Err)
	}
	norm := normalizeCanonFloatObj(env.Canon)
	canonBytes, _ := json.Marshal(norm)
	return TargetOutcome{
		Target:          tg,
		Status:          OutcomeOK,
		Passed:          true,
		ValueJSON:       string(canonBytes),
		CanonicalDigest: CanonicalDigest(norm),
		ExitCode:        0,
	}
}

func normalizeCanonFloatObj(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeCanonFloatObj(val)
		}
		if kind, _ := out["kind"].(string); kind == "float" {
			if sv, ok := out["v"].(string); ok {
				if sv != "NaN" && sv != "+Inf" && sv != "-Inf" {
					if f, err := strconv.ParseFloat(sv, 64); err == nil {
						out["v"] = formatCanonFloat64(f)
					}
				}
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, el := range x {
			out[i] = normalizeCanonFloatObj(el)
		}
		return out
	default:
		return v
	}
}

func extractPrefixedLine(s, prefix string) (string, bool) {
	for _, line := range strings.Split(s, "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, prefix) {
			return strings.TrimPrefix(tr, prefix), true
		}
	}
	return "", false
}

// jsonItems reads a JSON array. Go writes a slice of UInt8 as base64 text.
func jsonItems(prog *ir.Program, elem *ir.Type, raw any) ([]any, bool) {
	text, isText := raw.(string)
	if et := resolveAliasProg(prog, elem); !isText || et == nil || et.Kind != ir.TypeUInt8 {
		arr, ok := raw.([]any)
		return arr, ok
	}
	b, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, false
	}
	out := make([]any, len(b))
	for i, c := range b {
		out[i] = json.Number(strconv.Itoa(int(c)))
	}
	return out, true
}
