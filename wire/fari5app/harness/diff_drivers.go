package harness

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// --- Canonical trap-code normalization across all 5 runtimes ---

// An exhausted evaluator can stop before reaching the operation that traps
// on another target. Keep those failures distinct in live and saved runners.
func evaluatorTrapCode(err error) string {
	ee, ok := err.(*eval.EvalError)
	if !ok || ee == nil || ee.Code == eval.ErrInvalidProgram {
		return ""
	}
	if ee.StepLimitExceeded {
		return "F5-EVAL-STEPS"
	}
	return canonicalEvalTrapCode(ee.Code, ee.Error())
}

func canonicalEvalTrapCode(code eval.ErrCode, msg string) string {
	switch code {
	case eval.ErrDivByZero:
		return "F5-DIV-ZERO"
	case eval.ErrOverflow, eval.ErrShiftOutOfRange:
		return "F5-ARITH-OVERFLOW"
	case eval.ErrFloatPolicy:
		return "F5-FLOAT"
	case eval.ErrBoundsViolation, eval.ErrBudgetExceeded, eval.ErrWorkExceeded,
		eval.ErrCallDepthExceeded, eval.ErrMemoryExceeded, eval.ErrOutputBytesExceeded:
		return "F5-BOUND"
	case eval.ErrInvalidUTF8:
		return "F5-UTF8"
	case eval.ErrJsonInvalid:
		return "F5-JSON"
	case eval.ErrRegexBound:
		return "F5-REGEX"
	case eval.ErrMatchFailed:
		return "F5-COVER"
	case eval.ErrTypeMismatch, eval.ErrInvalidInput, eval.ErrInvalidOutput, eval.ErrScope:
		return "F5-TYPE"
	case eval.ErrLinearViolation:
		return "F5-LINEAR"
	case eval.ErrPinMismatch, eval.ErrCheckpointInvalid, eval.ErrReplayMismatch:
		return "F5-PIN"
	case eval.ErrEffectUnauthorized, eval.ErrEffectLimitExceeded, eval.ErrDuplicateTicket,
		eval.ErrStaleEpoch, eval.ErrCancelledTicket, eval.ErrDeliveryUncertain,
		eval.ErrTicketNotFound, eval.ErrActorNotFound, eval.ErrActorLimitExceeded,
		eval.ErrActorBackpressure, eval.ErrSupervisorExhausted, eval.ErrQuorumFailed,
		eval.ErrRaceFailed, eval.ErrSelectEmpty, eval.ErrDeadlineExceeded,
		eval.ErrRetryExhausted, eval.ErrCancelled:
		return "F5-EFFECT"
	default:
		return canonicalTrapCode(string(code), msg)
	}
}

// canonicalTrapCode normalizes target-specific trap codes and messages (eval E-* codes,
// Go F5TrapError codes/messages, Python/JS FariRuntimeError codes, and Erlang classified
// F5-* codes) into a single canonical F5-* category so cross-target trap parity checks
// the actual trap reason rather than equating unrelated traps.
func canonicalTrapCode(code, msg string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	lm := strings.ToLower(msg)

	// Extract leading "F5-...:" or "E-...:" prefix from message when code was not passed separately.
	if c == "" {
		if idx := strings.IndexByte(msg, ':'); idx > 0 && idx <= 32 {
			cand := strings.ToUpper(strings.TrimSpace(msg[:idx]))
			if sp := strings.IndexByte(cand, ' '); sp > 0 {
				cand = cand[:sp]
			}
			if strings.HasPrefix(cand, "F5-") || strings.HasPrefix(cand, "E-") {
				c = cand
			}
		}
	}

	if strings.HasPrefix(c, "E-") {
		return canonicalEvalTrapCode(eval.ErrCode(c), msg)
	}

	// Go emitgo uses Code="F5-BOUND" for integer/fixed div-by-zero, overflow, shift bounds,
	// and Float64Policy input validation. Refine F5-BOUND into exact canonical codes.
	if c == "F5-BOUND" || c == "" {
		if strings.Contains(lm, "division by zero") || strings.Contains(lm, "modulo by zero") {
			return "F5-DIV-ZERO"
		}
		if strings.Contains(lm, "float64policy") || strings.Contains(lm, "nan rejected") || strings.Contains(lm, "inf rejected") || strings.Contains(lm, "infinity rejected") {
			return "F5-FLOAT"
		}
		if strings.Contains(lm, "overflow") || strings.Contains(lm, "underflow") ||
			(strings.Contains(lm, "shift") && strings.Contains(lm, "out of range")) {
			return "F5-ARITH-OVERFLOW"
		}
		if strings.Contains(lm, "once closure") {
			return "F5-LINEAR"
		}
		if strings.Contains(lm, "non-exhaustive match") {
			return "F5-COVER"
		}
	}

	switch c {
	case "F5-DIV-ZERO":
		return "F5-DIV-ZERO"
	case "F5-ARITH-OVERFLOW":
		return "F5-ARITH-OVERFLOW"
	case "F5-FLOAT":
		return "F5-FLOAT"
	case "F5-BOUND":
		return "F5-BOUND"
	case "F5-UTF8":
		return "F5-UTF8"
	case "F5-JSON":
		return "F5-JSON"
	case "F5-REGEX":
		return "F5-REGEX"
	case "F5-COVER":
		return "F5-COVER"
	case "F5-TYPE":
		return "F5-TYPE"
	case "F5-UNIT":
		return "F5-UNIT"
	case "F5-LINEAR":
		return "F5-LINEAR"
	case "F5-EFFECT":
		return "F5-EFFECT"
	case "F5-PIN":
		return "F5-PIN"
	case "F5-TARGET":
		return "F5-TARGET"
	}
	return c
}

// goGrantingHost is formatted with the granted capabilities.
const goGrantingHost = `
type f5HarnessHost struct{}

func (f5HarnessHost) HasCapability(name string) bool { return %#v[name] }

func (f5HarnessHost) CallEffect(_ context.Context, req F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, fmt.Errorf("no executor for effect %%s", req.Effect)
}

func (f5HarnessHost) ReconcileEffect(_ context.Context, req F5EffectRequest) (F5EffectResponse, error) {
	return F5EffectResponse{}, fmt.Errorf("no executor for effect %%s", req.Effect)
}
`

// --- Go driver safe JSON marshaling (handles Float64 NaN/+Inf/-Inf without failing json.Marshal) ---

const goSafeJSONHelper = `var f5HarnessRunnerNormalizePQueue bool

func f5HarnessSafeMarshal(v any) ([]byte, error) {
	if !f5HarnessRunnerNormalizePQueue {
		if raw, err := json.Marshal(v); err == nil {
			return raw, nil
		}
	}
	return json.Marshal(f5HarnessSanitizeValue(reflect.ValueOf(v)))
}

func f5HarnessSanitizeValue(rv reflect.Value) any {
	if !rv.IsValid() {
		return nil
	}
	for rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		if math.IsNaN(f) {
			return "NaN"
		}
		if math.IsInf(f, 1) {
			return "+Inf"
		}
		if math.IsInf(f, -1) {
			return "-Inf"
		}
		if f == 0 && math.Signbit(f) {
			return "-0"
		}
		return f
	case reflect.Slice:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			out := make([]int, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				out[i] = int(rv.Index(i).Uint())
			}
			return out
		}
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = f5HarnessSanitizeValue(rv.Index(i))
		}
		return out
	case reflect.Array:
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = f5HarnessSanitizeValue(rv.Index(i))
		}
		return out
	case reflect.Map:
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			out[fmt.Sprint(iter.Key().Interface())] = f5HarnessSanitizeValue(iter.Value())
		}
		return out
	case reflect.Struct:
		rt := rv.Type()
		tn := rt.Name()
		if tn == "F5JsonValue" {
			return rv.Interface()
		}
		if f5HarnessRunnerNormalizePQueue && strings.HasPrefix(tn, "F5PQueue[") {
			itemsV := rv.FieldByName("Items")
			type pqSanItem struct {
				seq  uint64
				elem any
				prio any
			}
			var items []pqSanItem
			if itemsV.IsValid() && itemsV.Kind() == reflect.Slice {
				items = make([]pqSanItem, itemsV.Len())
				for i := 0; i < itemsV.Len(); i++ {
					it := itemsV.Index(i)
					seqV := it.FieldByName("Seq")
					var seq uint64
					if seqV.IsValid() {
						seq = seqV.Uint()
					}
					items[i] = pqSanItem{
						seq:  seq,
						elem: f5HarnessSanitizeValue(it.FieldByName("Elem")),
						prio: f5HarnessSanitizeValue(it.FieldByName("Prio")),
					}
				}
				for i := 1; i < len(items); i++ {
					cur := items[i]
					j := i - 1
					for j >= 0 && items[j].seq > cur.seq {
						items[j+1] = items[j]
						j--
					}
					items[j+1] = cur
				}
			}
			canon := make([]any, len(items))
			for i, it := range items {
				canon[i] = map[string]any{"elem": it.elem, "prio": it.prio}
			}
			return map[string]any{"items": canon}
		}
		if strings.HasPrefix(tn, "F5Option[") {
			if !rv.FieldByName("Some").Bool() {
				return map[string]any{"some": false}
			}
			return map[string]any{"some": true, "val": f5HarnessSanitizeValue(rv.FieldByName("Val"))}
		}
		if strings.HasPrefix(tn, "F5Result[") {
			if rv.FieldByName("Ok").Bool() {
				return map[string]any{"ok": true, "val": f5HarnessSanitizeValue(rv.FieldByName("Val"))}
			}
			return map[string]any{"ok": false, "err": f5HarnessSanitizeValue(rv.FieldByName("Err"))}
		}
		if strings.HasPrefix(tn, "F5Tuple") {
			out := make([]any, rv.NumField())
			for i := 0; i < rv.NumField(); i++ {
				out[i] = f5HarnessSanitizeValue(rv.Field(i))
			}
			return out
		}
		// Choice struct shape: field 0 is Tag string (json:"tag") and all other exported fields are variant payload pointers.
		if rv.NumField() >= 1 && rt.Field(0).Name == "Tag" && rt.Field(0).Tag.Get("json") == "tag" && rv.Field(0).Kind() == reflect.String {
			allOtherPointers := true
			for i := 1; i < rv.NumField(); i++ {
				ft := rt.Field(i)
				if !ft.IsExported() {
					continue
				}
				if rv.Field(i).Kind() != reflect.Pointer {
					allOtherPointers = false
					break
				}
			}
			if allOtherPointers && rv.NumField() > 1 {
				out := map[string]any{"tag": rv.Field(0).String()}
				for i := 1; i < rv.NumField(); i++ {
					fv := rv.Field(i)
					if fv.Kind() == reflect.Pointer && !fv.IsNil() {
						out["fields"] = f5HarnessSanitizeValue(fv.Elem())
						break
					}
				}
				return out
			}
		}
		out := make(map[string]any, rv.NumField())
		for i := 0; i < rv.NumField(); i++ {
			ft := rt.Field(i)
			if !ft.IsExported() {
				continue
			}
			name := ft.Name
			if tag := ft.Tag.Get("json"); tag != "" {
				if idx := strings.IndexByte(tag, ','); idx >= 0 {
					tag = tag[:idx]
				}
				if tag == "-" {
					continue
				}
				if tag != "" {
					name = tag
				}
			}
			out[name] = f5HarnessSanitizeValue(rv.Field(i))
		}
		return out
	default:
		return rv.Interface()
	}
}
`

// --- Python canonicalizer and batch driver ---

const pyCanonHelper = `def _canon(v, sch=None):
    if v is None:
        return {"kind": "unit"}
    if isinstance(v, bool):
        return {"kind": "bool", "v": v}
    if isinstance(v, int):
        return {"kind": "int", "v": str(v)}
    if isinstance(v, float):
        if math.isnan(v):
            return {"kind": "float", "v": "NaN"}
        if math.isinf(v):
            return {"kind": "float", "v": "+Inf" if v > 0 else "-Inf"}
        if v == 0.0:
            return {"kind": "float", "v": "-0" if math.copysign(1.0, v) < 0 else "0"}
        return {"kind": "float", "v": repr(v)}
    if isinstance(v, str):
        return {"kind": "str", "v": v}
    if isinstance(v, (bytes, bytearray)):
        return {"kind": "bytes", "v": list(v)}
    if isinstance(v, (list, tuple)):
        elem_sch = sch.get("elem") if isinstance(sch, dict) and sch.get("kind") == "seq" else None
        elems_sch = sch.get("elems") if isinstance(sch, dict) and sch.get("kind") == "tuple" else None
        return {"kind": "seq", "v": [_canon(x, elems_sch[i] if elems_sch and i < len(elems_sch) else elem_sch) for i, x in enumerate(v)]}
    if hasattr(M, "FariFixed") and isinstance(v, M.FariFixed):
        return {"kind": "fixed", "scale": v.scale, "v": str(v.value)}
    if hasattr(M, "FariTimestamp") and isinstance(v, M.FariTimestamp):
        return {"kind": "int", "v": str(v.value)}
    if hasattr(M, "FariDuration") and isinstance(v, M.FariDuration):
        return {"kind": "int", "v": str(v.value)}
    if hasattr(M, "FariMap") and isinstance(v, M.FariMap):
        k_sch = sch.get("key") if isinstance(sch, dict) and sch.get("kind") == "map" else None
        e_sch = sch.get("elem") if isinstance(sch, dict) and sch.get("kind") == "map" else None
        return {"entries": [[_canon(k, k_sch), _canon(val, e_sch)] for k, val in v.entries], "kind": "map"}
    if hasattr(M, "FariSet") and isinstance(v, M.FariSet):
        e_sch = sch.get("elem") if isinstance(sch, dict) and sch.get("kind") == "set" else None
        return {"items": [_canon(x, e_sch) for x in v.items], "kind": "set"}
    if hasattr(M, "FariQueue") and isinstance(v, M.FariQueue):
        e_sch = sch.get("elem") if isinstance(sch, dict) and sch.get("kind") == "queue" else None
        return {"items": [_canon(x, e_sch) for x in v.items], "kind": "queue"}
    if hasattr(M, "FariPQueue") and isinstance(v, M.FariPQueue):
        e_sch = sch.get("elem") if isinstance(sch, dict) and sch.get("kind") == "pqueue" else None
        p_sch = sch.get("priority") if isinstance(sch, dict) and sch.get("kind") == "pqueue" else None
        has_prio = bool(sch.get("has_prio")) if isinstance(sch, dict) and sch.get("kind") == "pqueue" else any(it[1] is not None for it in v.items)
        items = []
        for it in v.items:
            obj = {"elem": _canon(it[0], e_sch)}
            if has_prio:
                obj["prio"] = _canon(it[1], p_sch)
            items.append(obj)
        return {"items": items, "kind": "pqueue", "order": v.order or "asc"}
    if isinstance(v, M.FariSome):
        e_sch = sch.get("elem") if isinstance(sch, dict) else None
        return {"kind": "option", "some": True, "v": _canon(v.value, e_sch)}
    if isinstance(v, M.FariNone):
        return {"kind": "option", "some": False}
    if isinstance(v, M.FariOk):
        e_sch = sch.get("elem") if isinstance(sch, dict) else None
        return {"kind": "result", "ok": True, "v": _canon(v.value, e_sch)}
    if isinstance(v, M.FariErr):
        e_sch = sch.get("err") if isinstance(sch, dict) else None
        return {"kind": "result", "ok": False, "v": _canon(v.error, e_sch)}
    if hasattr(v, "__fari_variant__"):
        tag = getattr(v, "__fari_variant__")
        v_fields = sch.get("variants", {}).get(tag, {}) if isinstance(sch, dict) and sch.get("kind") == "choice" else {}
        fdict = {k: _canon(getattr(v, k), v_fields.get(k)) for k in sorted(vars(v).keys()) if not k.startswith("__fari_")}
        return {"fields": fdict, "kind": "choice", "tag": tag}
    if hasattr(v, "__dataclass_fields__"):
        r_fields = sch.get("fields", {}) if isinstance(sch, dict) and sch.get("kind") == "record" else {}
        return {"fields": {k: _canon(getattr(v, k), r_fields.get(k)) for k in sorted(vars(v).keys()) if not k.startswith("_")}, "kind": "record"}
    return {"kind": "other", "v": str(v)}
`

func buildBatchPyCallScript(prog *ir.Program, cases []BatchCallCase) (string, error) {
	var b strings.Builder
	b.WriteString("import json, math\nimport fari_mod as M\n\n")
	b.WriteString(pyCanonHelper)
	b.WriteString("\nout = []\n")
	for _, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		pyArgs := make([]string, len(tc.Args))
		for i, a := range tc.Args {
			var pt *ir.Type
			if fn != nil && i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			enc, err := encodePyExpr(prog, pt, a)
			if err != nil {
				return "", err
			}
			pyArgs[i] = enc
		}
		var retT *ir.Type
		if fn != nil {
			retT = fn.Return
		}
		retSch := jsTypeSchemaJSON(prog, retT, map[string]bool{})
		fmt.Fprintf(&b, "if not hasattr(M, %s):\n", quotePyString(tc.FnName))
		fmt.Fprintf(&b, "    out.append({\"ok\": False, \"infra\": True, \"err\": %s})\n", quotePyString("missing Python function "+tc.FnName))
		b.WriteString("else:\n    try:\n")
		fmt.Fprintf(&b, "        _res = M.%s(%s)\n", tc.FnName, strings.Join(pyArgs, ", "))
		fmt.Fprintf(&b, "        out.append({\"ok\": True, \"canon\": _canon(_res, json.loads(%s))})\n", quotePyString(retSch))
		b.WriteString("    except M.FariRuntimeError as _e:\n")
		b.WriteString("        out.append({\"ok\": False, \"trap\": True, \"code\": getattr(_e, \"code\", \"\"), \"err\": str(_e)})\n")
		b.WriteString("    except Exception as _e:\n")
		b.WriteString("        out.append({\"ok\": False, \"infra\": True, \"err\": f\"{type(_e).__name__}: {_e}\"})\n")
	}
	b.WriteString("print(json.dumps({\"cases\": out}, separators=(\",\", \":\"), sort_keys=True))\n")
	return b.String(), nil
}

// --- JS canonicalizer and batch driver ---

const jsCanonHelper = `function _stableValue(v) {
  if (v === null || typeof v !== "object") return v;
  if (Array.isArray(v)) return v.map(_stableValue);
  const out = {};
  for (const k of Object.keys(v).sort()) {
    out[k] = _stableValue(v[k]);
  }
  return out;
}

function _stableJSON(v) {
  return JSON.stringify(_stableValue(v));
}

function _canon(v, sch) {
  const kind = (sch && typeof sch === "object" && typeof sch.kind === "string") ? sch.kind : "";
  switch (kind) {
    case "unit":
      if (v !== null && v !== undefined) throw new Error("expected unit, got " + typeof v);
      return { kind: "unit" };
    case "bool":
      if (typeof v !== "boolean") throw new Error("expected bool, got " + typeof v);
      return { kind: "bool", v };
    case "int":
      if (typeof v === "bigint") return { kind: "int", v: v.toString() };
      if (typeof v === "number" && Number.isInteger(v)) return { kind: "int", v: String(v) };
      throw new Error("expected int, got " + typeof v);
    case "timestamp":
    case "duration":
      if (v && typeof v === "object" && v.kind === kind && (typeof v.value === "bigint" || typeof v.value === "number")) {
        return { kind: "int", v: String(v.value) };
      }
      if (typeof v === "bigint") return { kind: "int", v: v.toString() };
      if (typeof v === "number" && Number.isInteger(v)) return { kind: "int", v: String(v) };
      throw new Error("expected " + kind + ", got " + typeof v);
    case "float":
      if (typeof v !== "number") throw new Error("expected float number, got " + typeof v);
      if (Number.isNaN(v)) return { kind: "float", v: "NaN" };
      if (!Number.isFinite(v)) return { kind: "float", v: v > 0 ? "+Inf" : "-Inf" };
      if (v === 0) return { kind: "float", v: Object.is(v, -0) ? "-0" : "0" };
      return { kind: "float", v: String(v) };
    case "fixed":
      if (!v || typeof v !== "object" || v.kind !== "fixed" || (typeof v.value !== "bigint" && typeof v.value !== "number")) {
        throw new Error("expected fixed object");
      }
      return { kind: "fixed", scale: Number(v.scale), v: String(v.value) };
    case "str":
      if (typeof v !== "string") throw new Error("expected string, got " + typeof v);
      return { kind: "str", v };
    case "bytes":
      if (!(v instanceof Uint8Array)) throw new Error("expected Uint8Array for bytes");
      return { kind: "bytes", v: Array.from(v) };
    case "seq":
      if (!Array.isArray(v)) throw new Error("expected Array for seq");
      return { kind: "seq", v: v.map((x) => _canon(x, sch.elem)) };
    case "tuple":
      if (!Array.isArray(v)) throw new Error("expected Array for tuple");
      return { kind: "seq", v: v.map((x, idx) => _canon(x, sch.elems ? sch.elems[idx] : null)) };
    case "map":
      if (!v || typeof v !== "object" || v.kind !== "map" || !Array.isArray(v.entries)) {
        throw new Error("expected Map object");
      }
      return { entries: v.entries.map((e) => [_canon(e[0], sch.key), _canon(e[1], sch.elem)]), kind: "map" };
    case "set":
      if (!v || typeof v !== "object" || v.kind !== "set" || !Array.isArray(v.items)) {
        throw new Error("expected Set object");
      }
      return { items: v.items.map((x) => _canon(x, sch.elem)), kind: "set" };
    case "queue":
      if (!v || typeof v !== "object" || v.kind !== "queue" || !Array.isArray(v.items)) {
        throw new Error("expected Queue object");
      }
      return { items: v.items.map((x) => _canon(x, sch.elem)), kind: "queue" };
    case "pqueue": {
      if (!v || typeof v !== "object" || v.kind !== "pqueue" || !Array.isArray(v.items)) {
        throw new Error("expected PQueue object");
      }
      const hasPrio = Boolean(sch.has_prio);
      return {
        items: v.items.map((it) => {
          const obj = { elem: _canon(it.elem, sch.elem) };
          if (hasPrio) obj.prio = _canon(it.prio, sch.priority);
          return obj;
        }),
        kind: "pqueue",
        order: v.order || sch.order || "asc",
      };
    }
    case "option":
      if (!v || typeof v !== "object") throw new Error("expected Option object");
      if (v.tag === "some" && Object.prototype.hasOwnProperty.call(v, "value")) {
        return { kind: "option", some: true, v: _canon(v.value, sch.elem) };
      }
      if (v.tag === "none") {
        return { kind: "option", some: false };
      }
      throw new Error("invalid Option tag: " + String(v.tag));
    case "result":
      if (!v || typeof v !== "object" || typeof v.ok !== "boolean") {
        throw new Error("expected Result object");
      }
      if (v.ok) {
        if (!Object.prototype.hasOwnProperty.call(v, "value")) throw new Error("missing Result.value");
        return { kind: "result", ok: true, v: _canon(v.value, sch.elem) };
      }
      if (!Object.prototype.hasOwnProperty.call(v, "error")) throw new Error("missing Result.error");
      return { kind: "result", ok: false, v: _canon(v.error, sch.err) };
    case "record": {
      if (!v || typeof v !== "object" || Array.isArray(v)) {
        throw new Error("expected Record object");
      }
      const rFields = sch.fields || {};
      const fields = {};
      for (const k of Object.keys(rFields).sort()) {
        if (!Object.prototype.hasOwnProperty.call(v, k)) {
          throw new Error("missing record field: " + k);
        }
        fields[k] = _canon(v[k], rFields[k]);
      }
      return { fields, kind: "record" };
    }
    case "choice": {
      if (!v || typeof v !== "object" || Array.isArray(v)) {
        throw new Error("expected Choice object");
      }
      let vname = undefined;
      for (const sym of Object.getOwnPropertySymbols(v)) {
        if (sym.description === "fari.variant" && typeof v[sym] === "string") {
          vname = v[sym];
          break;
        }
      }
      if (vname === undefined && typeof v.__tag === "number" && sch.tag_names && Object.prototype.hasOwnProperty.call(sch.tag_names, String(v.__tag))) {
        vname = sch.tag_names[String(v.__tag)];
      }
      if (vname === undefined && typeof v.tag === "string" && sch.variants && Object.prototype.hasOwnProperty.call(sch.variants, v.tag)) {
        vname = v.tag;
      }
      if (typeof vname !== "string") {
        throw new Error("cannot determine choice variant name");
      }
      const vFields = (sch.variants && Object.prototype.hasOwnProperty.call(sch.variants, vname)) ? sch.variants[vname] : null;
      if (!vFields) {
        throw new Error("unknown choice variant: " + vname);
      }
      const fdict = {};
      for (const k of Object.keys(vFields).sort()) {
        if (!Object.prototype.hasOwnProperty.call(v, k)) {
          throw new Error("missing choice field " + vname + "." + k);
        }
        fdict[k] = _canon(v[k], vFields[k]);
      }
      return { fields: fdict, kind: "choice", tag: vname };
    }
    default:
      if (v === null || v === undefined) return { kind: "unit" };
      if (typeof v === "boolean") return { kind: "bool", v };
      if (typeof v === "bigint") return { kind: "int", v: v.toString() };
      if (typeof v === "number") return { kind: "int", v: String(v) };
      if (typeof v === "string") return { kind: "str", v };
      if (v instanceof Uint8Array) return { kind: "bytes", v: Array.from(v) };
      return { kind: "other", v: String(v) };
  }
}
`

func jsTypeSchemaJSON(prog *ir.Program, t *ir.Type, seen map[string]bool) string {
	node := buildJSSchemaNode(prog, t, seen)
	raw, _ := json.Marshal(node)
	return string(raw)
}

func buildJSSchemaNode(prog *ir.Program, t *ir.Type, seen map[string]bool) any {
	if t == nil {
		return map[string]any{"kind": "unit"}
	}
	if t.Kind == ir.TypeNamed {
		if seen[t.Name] {
			return map[string]any{"kind": "other"}
		}
		nextSeen := copySeenMap(seen)
		nextSeen[t.Name] = true
		return buildJSSchemaNode(prog, resolveAliasProg(prog, t), nextSeen)
	}
	switch t.Kind {
	case ir.TypeUnit:
		return map[string]any{"kind": "unit"}
	case ir.TypeBool:
		return map[string]any{"kind": "bool"}
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return map[string]any{"kind": "int"}
	case ir.TypeTimestamp:
		return map[string]any{"kind": "timestamp"}
	case ir.TypeDuration:
		return map[string]any{"kind": "duration"}
	case ir.TypeFloat64:
		return map[string]any{"kind": "float"}
	case ir.TypeFixed:
		return map[string]any{"kind": "fixed", "scale": int(t.Scale)}
	case ir.TypeUtf8:
		return map[string]any{"kind": "str"}
	case ir.TypeBytes:
		return map[string]any{"kind": "bytes"}
	case ir.TypeSeq:
		return map[string]any{"kind": "seq", "elem": buildJSSchemaNode(prog, t.Elem, seen)}
	case ir.TypeMap:
		return map[string]any{
			"kind": "map",
			"key":  buildJSSchemaNode(prog, t.Key, seen),
			"elem": buildJSSchemaNode(prog, t.Elem, seen),
		}
	case ir.TypeSet:
		return map[string]any{"kind": "set", "elem": buildJSSchemaNode(prog, t.Elem, seen)}
	case ir.TypeQueue:
		return map[string]any{"kind": "queue", "elem": buildJSSchemaNode(prog, t.Elem, seen)}
	case ir.TypePQueue:
		ord := string(t.Order)
		if ord == "" {
			ord = string(ir.OrderAsc)
		}
		m := map[string]any{
			"kind":     "pqueue",
			"order":    ord,
			"has_prio": t.Priority != nil,
			"elem":     buildJSSchemaNode(prog, t.Elem, seen),
		}
		if t.Priority != nil {
			m["priority"] = buildJSSchemaNode(prog, t.Priority, seen)
		}
		return m
	case ir.TypeTuple:
		elems := make([]any, len(t.Elems))
		for i, el := range t.Elems {
			elems[i] = buildJSSchemaNode(prog, el, seen)
		}
		return map[string]any{"kind": "tuple", "elems": elems}
	case ir.TypeOption:
		return map[string]any{"kind": "option", "elem": buildJSSchemaNode(prog, t.Elem, seen)}
	case ir.TypeResult:
		return map[string]any{"kind": "result", "elem": buildJSSchemaNode(prog, t.Elem, seen), "err": buildJSSchemaNode(prog, t.Err, seen)}
	case ir.TypeRecord:
		fs := make(map[string]any, len(t.Fields))
		for _, f := range t.Fields {
			fs[f.Name] = buildJSSchemaNode(prog, f.Type, seen)
		}
		return map[string]any{"kind": "record", "fields": fs}
	case ir.TypeChoice:
		vs := make(map[string]any, len(t.Variants))
		tagNames := make(map[string]string, len(t.Variants))
		for idx, vr := range t.Variants {
			fs := make(map[string]any, len(vr.Fields))
			for _, f := range vr.Fields {
				fs[f.Name] = buildJSSchemaNode(prog, f.Type, seen)
			}
			vs[vr.Name] = fs
			tagNum := vr.Tag
			if tagNum == 0 {
				tagNum = uint32(idx + 1)
			}
			tagNames[strconv.FormatUint(uint64(tagNum), 10)] = vr.Name
		}
		return map[string]any{"kind": "choice", "variants": vs, "tag_names": tagNames}
	default:
		return map[string]any{"kind": "other"}
	}
}

func buildBatchJSCallScript(prog *ir.Program, cases []BatchCallCase) (string, error) {
	var b strings.Builder
	b.WriteString("import * as M from './mod.mjs';\n\n")
	b.WriteString(jsCanonHelper)
	b.WriteString("\nconst out = [];\n")
	for _, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		jsArgs := make([]string, len(tc.Args))
		for i, a := range tc.Args {
			var pt *ir.Type
			if fn != nil && i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			enc, err := encodeJSExpr(prog, pt, a)
			if err != nil {
				return "", err
			}
			jsArgs[i] = enc
		}
		var retT *ir.Type
		if fn != nil {
			retT = fn.Return
		}
		retSch := jsTypeSchemaJSON(prog, retT, map[string]bool{})
		fmt.Fprintf(&b, "if (typeof M[%s] !== \"function\") {\n", quoteJSString(tc.FnName))
		fmt.Fprintf(&b, "  out.push({ ok: false, infra: true, err: %s });\n", quoteJSString("missing JS function "+tc.FnName))
		b.WriteString("} else {\n  try {\n")
		fmt.Fprintf(&b, "    const _res = M.%s(%s);\n", tc.FnName, strings.Join(jsArgs, ", "))
		fmt.Fprintf(&b, "    out.push({ ok: true, canon: _canon(_res, %s) });\n", retSch)
		b.WriteString("  } catch (_e) {\n")
		b.WriteString("    if (typeof M.FariRuntimeError === \"function\" && _e instanceof M.FariRuntimeError) {\n")
		b.WriteString("      out.push({ ok: false, trap: true, code: String(_e.code || \"\"), err: String(_e.message || _e) });\n")
		b.WriteString("    } else {\n")
		b.WriteString("      out.push({ ok: false, infra: true, err: String(_e && _e.message ? _e.message : _e) });\n")
		b.WriteString("    }\n  }\n}\n")
	}
	b.WriteString("print(_stableJSON({ cases: out }));\n")
	return b.String(), nil
}

// --- Erlang/OTP trap classifier, canonicalizer, and batch driver ---

const erlTrapClassifier = `classify_fari_trap(error, badarith) -> {trap, <<"F5-DIV-ZERO">>};
classify_fari_trap(error, {fari_overflow, _, _, _}) -> {trap, <<"F5-ARITH-OVERFLOW">>};
classify_fari_trap(error, {fari_shift_bounds, _, _}) -> {trap, <<"F5-ARITH-OVERFLOW">>};
classify_fari_trap(error, {fari_cast_overflow, _, _, _}) -> {trap, <<"F5-ARITH-OVERFLOW">>};
classify_fari_trap(error, bounds) -> {trap, <<"F5-BOUND">>};
classify_fari_trap(error, {fari_bound, _}) -> {trap, <<"F5-BOUND">>};
classify_fari_trap(error, {fari_bounds, _}) -> {trap, <<"F5-BOUND">>};
classify_fari_trap(error, {fari_bounds, _, _, _, _}) -> {trap, <<"F5-BOUND">>};
classify_fari_trap(error, {fari_cast_bounds, _}) -> {trap, <<"F5-BOUND">>};
classify_fari_trap(error, {fari_type_mismatch, _, _}) -> {trap, <<"F5-TYPE">>};
classify_fari_trap(error, float_unsupported) -> {trap, <<"F5-FLOAT">>};
classify_fari_trap(error, {fari_json_error, float_unsupported}) -> {trap, <<"F5-FLOAT">>};
classify_fari_trap(error, invalid_utf8) -> {trap, <<"F5-UTF8">>};
classify_fari_trap(error, {fari_invalid_utf8, _}) -> {trap, <<"F5-UTF8">>};
classify_fari_trap(error, {fari_cast_utf8, _}) -> {trap, <<"F5-UTF8">>};
classify_fari_trap(error, json_type_mismatch) -> {trap, <<"F5-JSON">>};
classify_fari_trap(error, {missing_field, _}) -> {trap, <<"F5-JSON">>};
classify_fari_trap(error, {fari_json_error, _}) -> {trap, <<"F5-JSON">>};
classify_fari_trap(error, {fari_invalid_time_unit, _}) -> {trap, <<"F5-UNIT">>};
classify_fari_trap(error, {fari_restore_error, _}) -> {trap, <<"F5-PIN">>};
classify_fari_trap(error, {fari_sm_init_failed, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_effect_error, _, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_cancel_error, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_reconcile_failed, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_spawn_failed, _, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_invalid_actor_ref, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_send_failed, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_ask_rejected, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_ask_failed, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_select_error, _, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_select_error, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_deadline_body_failed, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, {fari_delivery_uncertain, _}) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, deadline_exceeded) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, all_failed) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, join_failed) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, quorum_failed) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(error, timeout) -> {trap, <<"F5-EFFECT">>};
classify_fari_trap(_, _) -> infra.
`

const erlCanonHelper = `encode_canon({fari_ticket, _, _, _, _}, #{kind := ticket}) -> <<"{\"kind\":\"ticket\"}">>;
encode_canon(ok, #{kind := unit}) -> <<"{\"kind\":\"unit\"}">>;
encode_canon(B, #{kind := bool}) when is_boolean(B) ->
    iolist_to_binary([<<"{\"kind\":\"bool\",\"v\":">>, atom_to_binary(B, utf8), <<"}">>]);
encode_canon(I, #{kind := int}) when is_integer(I) ->
    iolist_to_binary([<<"{\"kind\":\"int\",\"v\":\"">>, integer_to_binary(I), <<"\"}">>]);
encode_canon(F, #{kind := float}) when is_float(F) ->
    Bin = case <<F/float>> of
        <<1:1, 0:63>> -> <<"-0">>;
        <<0:1, 0:63>> -> <<"0">>;
        _ -> float_to_binary(F, [short])
    end,
    iolist_to_binary([<<"{\"kind\":\"float\",\"v\":\"">>, Bin, <<"\"}">>]);
encode_canon({fixed, V, Scale}, #{kind := fixed}) when is_integer(V), is_integer(Scale) ->
    iolist_to_binary([<<"{\"kind\":\"fixed\",\"scale\":">>, integer_to_binary(Scale), <<",\"v\":\"">>, integer_to_binary(V), <<"\"}">>]);
encode_canon(S, #{kind := str}) when is_binary(S) ->
    iolist_to_binary([<<"{\"kind\":\"str\",\"v\":\"">>, escape_json(S), <<"\"}">>]);
encode_canon(B, #{kind := bytes}) when is_binary(B) ->
    Parts = [integer_to_binary(X) || <<X>> <= B],
    iolist_to_binary([<<"{\"kind\":\"bytes\",\"v\":[">>, lists:join(<<",">>, Parts), <<"]}">>]);
encode_canon(L, #{kind := seq, elem := ES}) when is_list(L) ->
    Parts = [encode_canon(X, ES) || X <- L],
    iolist_to_binary([<<"{\"kind\":\"seq\",\"v\":[">>, lists:join(<<",">>, Parts), <<"]}">>]);
encode_canon(M, #{kind := map, key := KS, elem := ES}) when is_map(M) ->
    Sorted = lists:sort(maps:to_list(M)),
    Parts = [iolist_to_binary([<<"[">>, encode_canon(K, KS), <<",">>, encode_canon(V, ES), <<"]">>]) || {K, V} <- Sorted],
    iolist_to_binary([<<"{\"entries\":[">>, lists:join(<<",">>, Parts), <<"],\"kind\":\"map\"}">>]);
encode_canon(L, #{kind := set, elem := ES}) when is_list(L) ->
    Parts = [encode_canon(X, ES) || X <- ordsets:from_list(L)],
    iolist_to_binary([<<"{\"items\":[">>, lists:join(<<",">>, Parts), <<"],\"kind\":\"set\"}">>]);
encode_canon(L, #{kind := queue, elem := ES}) when is_list(L) ->
    Parts = [encode_canon(X, ES) || X <- L],
    iolist_to_binary([<<"{\"items\":[">>, lists:join(<<",">>, Parts), <<"],\"kind\":\"queue\"}">>]);
encode_canon(#{items := Items} = PQ, #{kind := pqueue, elem := ES, has_prio := HasPrio} = Sch) ->
    OrdAtom = maps:get(order, PQ, maps:get(order, Sch, asc)),
    OrdBin = atom_to_binary(OrdAtom, utf8),
    PS = maps:get(priority, Sch, ES),
    Parts = [encode_pq_item(It, HasPrio, ES, PS) || It <- Items],
    iolist_to_binary([<<"{\"items\":[">>, lists:join(<<",">>, Parts), <<"],\"kind\":\"pqueue\",\"order\":\"">>, OrdBin, <<"\"}">>]);
encode_canon(T, #{kind := tuple, elems := ES}) when is_tuple(T) ->
    Parts = [encode_canon(element(I, T), lists:nth(I, ES)) || I <- lists:seq(1, length(ES))],
    iolist_to_binary([<<"{\"kind\":\"seq\",\"v\":[">>, lists:join(<<",">>, Parts), <<"]}">>]);
encode_canon(none, #{kind := option}) -> <<"{\"kind\":\"option\",\"some\":false}">>;
encode_canon({some, V}, #{kind := option, elem := ES}) ->
    iolist_to_binary([<<"{\"kind\":\"option\",\"some\":true,\"v\":">>, encode_canon(V, ES), <<"}">>]);
encode_canon({ok, V}, #{kind := result, elem := ES}) ->
    iolist_to_binary([<<"{\"kind\":\"result\",\"ok\":true,\"v\":">>, encode_canon(V, ES), <<"}">>]);
encode_canon({err, E}, #{kind := result, err := EE}) ->
    iolist_to_binary([<<"{\"kind\":\"result\",\"ok\":false,\"v\":">>, encode_canon(E, EE), <<"}">>]);
encode_canon(M, #{kind := record, fields := FSpecs}) when is_map(M) ->
    Sorted = lists:sort(fun({K1,_},{K2,_}) -> K1 =< K2 end, FSpecs),
    Parts = [iolist_to_binary([<<"\"">>, K, <<"\":">>, encode_canon(maps:get(binary_to_atom(K, utf8), M), FS)]) || {K, FS} <- Sorted],
    iolist_to_binary([<<"{\"fields\":{">>, lists:join(<<",">>, Parts), <<"},\"kind\":\"record\"}">>]);
encode_canon(V, #{kind := choice, variants := VMap}) ->
    {TagBin, FieldVals} = case is_atom(V) of
        true -> {atom_to_binary(V, utf8), []};
        false when is_tuple(V) ->
            [TagAtom | Rest] = tuple_to_list(V),
            {atom_to_binary(TagAtom, utf8), Rest}
    end,
    FSpecs = maps:get(TagBin, VMap, []),
    Paired = lists:zip(FSpecs, FieldVals),
    Sorted = lists:sort(fun({{K1,_},_},{{K2,_},_}) -> K1 =< K2 end, Paired),
    Parts = [iolist_to_binary([<<"\"">>, K, <<"\":">>, encode_canon(FV, FS)]) || {{K, FS}, FV} <- Sorted],
    iolist_to_binary([<<"{\"fields\":{">>, lists:join(<<",">>, Parts), <<"},\"kind\":\"choice\",\"tag\":\"">>, TagBin, <<"\"}">>]);
encode_canon(Other, _) ->
    Msg = iolist_to_binary(io_lib:format("~p", [Other])),
    iolist_to_binary([<<"{\"kind\":\"other\",\"v\":\"">>, escape_json(Msg), <<"\"}">>]).

encode_pq_item({_K, _Seq, E, P}, true, ES, PS) ->
    iolist_to_binary([<<"{\"elem\":">>, encode_canon(E, ES), <<",\"prio\":">>, encode_canon(P, PS), <<"}">>]);
encode_pq_item({P, E}, true, ES, PS) ->
    iolist_to_binary([<<"{\"elem\":">>, encode_canon(E, ES), <<",\"prio\":">>, encode_canon(P, PS), <<"}">>]);
encode_pq_item({_K, _Seq, E, _P}, false, ES, _PS) ->
    iolist_to_binary([<<"{\"elem\":">>, encode_canon(E, ES), <<"}">>]);
encode_pq_item(E, false, ES, _PS) ->
    iolist_to_binary([<<"{\"elem\":">>, encode_canon(E, ES), <<"}">>]).

escape_json(Bin) ->
    escape_chars(unicode:characters_to_list(Bin, utf8), <<>>).

escape_chars([], Acc) -> Acc;
escape_chars([$" | Rest], Acc) -> escape_chars(Rest, <<Acc/binary, $\\, $">>);
escape_chars([$\\ | Rest], Acc) -> escape_chars(Rest, <<Acc/binary, $\\, $\\>>);
escape_chars([$\n | Rest], Acc) -> escape_chars(Rest, <<Acc/binary, $\\, $n>>);
escape_chars([$\r | Rest], Acc) -> escape_chars(Rest, <<Acc/binary, $\\, $r>>);
escape_chars([$\t | Rest], Acc) -> escape_chars(Rest, <<Acc/binary, $\\, $t>>);
escape_chars([$\b | Rest], Acc) -> escape_chars(Rest, <<Acc/binary, $\\, $b>>);
escape_chars([$\f | Rest], Acc) -> escape_chars(Rest, <<Acc/binary, $\\, $f>>);
escape_chars([C | Rest], Acc) when C < 32; C >= 127, C =< 16#FFFF ->
    Hex = iolist_to_binary(io_lib:format("\\u~4.16.0b", [C])),
    escape_chars(Rest, <<Acc/binary, Hex/binary>>);
escape_chars([C | Rest], Acc) when C > 16#FFFF ->
    Cp = C - 16#10000,
    Hi = 16#D800 + (Cp bsr 10),
    Lo = 16#DC00 + (Cp band 16#3FF),
    Hex = iolist_to_binary(io_lib:format("\\u~4.16.0b\\u~4.16.0b", [Hi, Lo])),
    escape_chars(Rest, <<Acc/binary, Hex/binary>>);
escape_chars([C | Rest], Acc) ->
    escape_chars(Rest, <<Acc/binary, C>>).
`

func buildBatchErlCallScript(mod, drvMod string, prog *ir.Program, cases []BatchCallCase, granted map[string]bool) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "-module('%s').\n-export([run/0]).\n\n", drvMod)
	b.WriteString("run() ->\n")
	fmt.Fprintf(&b, "    Mod = '%s',\n", mod)
	b.WriteString("    case code:ensure_loaded(Mod) of\n")
	b.WriteString("        {module, Mod} ->\n")
	if len(granted) > 0 {
		names := []string{}
		for name, ok := range granted {
			if ok {
				names = append(names, fmt.Sprintf("<<%q>>", name))
			}
		}
		slices.Sort(names)
		fmt.Fprintf(&b, "            put(fari_capabilities, [%s]),\n", strings.Join(names, ", "))
	}
	b.WriteString("            Items = [\n")
	for idx, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		erlArgs := make([]string, len(tc.Args))
		for i, a := range tc.Args {
			var pt *ir.Type
			if fn != nil && i < len(fn.Params) {
				pt = fn.Params[i].Type
			}
			enc, err := encodeErlTerm(prog, pt, a)
			if err != nil {
				return "", err
			}
			erlArgs[i] = enc
		}
		var retT *ir.Type
		if fn != nil {
			retT = fn.Return
		}
		retSch := goSchemaToErlLiteral(prog, retT, map[string]bool{})
		sep := ","
		if idx == len(cases)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "                run_case(Mod, 'f_%s', [%s], %s)%s\n", tc.FnName, strings.Join(erlArgs, ", "), retSch, sep)
	}
	b.WriteString("            ],\n")
	b.WriteString("            io:format(\"{\\\"cases\\\":[~s]}~n\", [iolist_to_binary(lists:join(<<\",\">>, Items))]),\n")
	b.WriteString("            halt(0);\n")
	b.WriteString("        LoadErr ->\n")
	b.WriteString("            Msg = iolist_to_binary(io_lib:format(\"load_failed:~p\", [LoadErr])),\n")
	b.WriteString("            io:format(\"{\\\"cases\\\":[{\\\"ok\\\":false,\\\"infra\\\":true,\\\"err\\\":\\\"~s\\\"}]}~n\", [escape_json(Msg)]),\n")
	b.WriteString("            halt(0)\n")
	b.WriteString("    end.\n\n")

	b.WriteString(`run_case(Mod, FnAtom, Args, Schema) ->
    Arity = length(Args),
    case erlang:function_exported(Mod, FnAtom, Arity) of
        false ->
            Msg = iolist_to_binary(io_lib:format("missing exported function ~p:~p/~p", [Mod, FnAtom, Arity])),
            iolist_to_binary([<<"{\"ok\":false,\"infra\":true,\"err\":\"">>, escape_json(Msg), <<"\"}">>]);
        true ->
            try apply(Mod, FnAtom, Args) of
                Val ->
                    try encode_canon(Val, Schema) of
                        Json -> iolist_to_binary([<<"{\"ok\":true,\"canon\":">>, Json, <<"}">>])
                    catch
                        EClass:EReason ->
                            EMsg = iolist_to_binary(io_lib:format("encode_canon ~p:~p", [EClass, EReason])),
                            iolist_to_binary([<<"{\"ok\":false,\"infra\":true,\"err\":\"">>, escape_json(EMsg), <<"\"}">>])
                    end
            catch
                Class:Reason ->
                    Msg = iolist_to_binary(io_lib:format("~p:~p", [Class, Reason])),
                    case classify_fari_trap(Class, Reason) of
                        {trap, CodeBin} ->
                            iolist_to_binary([<<"{\"ok\":false,\"trap\":true,\"code\":\"">>, CodeBin, <<"\",\"err\":\"">>, escape_json(Msg), <<"\"}">>]);
                        infra ->
                            iolist_to_binary([<<"{\"ok\":false,\"infra\":true,\"err\":\"">>, escape_json(Msg), <<"\"}">>])
                    end
            end
    end.

`)
	b.WriteString(erlTrapClassifier)
	b.WriteByte('\n')
	b.WriteString(erlCanonHelper)
	return b.String(), nil
}

func copySeenMap(in map[string]bool) map[string]bool {
	cp := make(map[string]bool, len(in)+1)
	for k, v := range in {
		cp[k] = v
	}
	return cp
}

func goSchemaToErlLiteral(prog *ir.Program, t *ir.Type, seen map[string]bool) string {
	if t == nil {
		return "#{kind => unit}"
	}
	if t.Kind == ir.TypeNamed {
		if seen[t.Name] {
			return "#{kind => other}"
		}
		nextSeen := copySeenMap(seen)
		nextSeen[t.Name] = true
		return goSchemaToErlLiteral(prog, resolveAliasProg(prog, t), nextSeen)
	}
	rt := t
	switch rt.Kind {
	case ir.TypeUnit:
		return "#{kind => unit}"
	case ir.TypeBool:
		return "#{kind => bool}"
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64, ir.TypeTimestamp, ir.TypeDuration:
		return "#{kind => int}"
	case ir.TypeFloat64:
		return "#{kind => float}"
	case ir.TypeFixed:
		return "#{kind => fixed}"
	case ir.TypeUtf8:
		return "#{kind => str}"
	case ir.TypeBytes:
		return "#{kind => bytes}"
	case ir.TypeSeq:
		return fmt.Sprintf("#{kind => seq, elem => %s}", goSchemaToErlLiteral(prog, rt.Elem, seen))
	case ir.TypeMap:
		return fmt.Sprintf("#{kind => map, key => %s, elem => %s}",
			goSchemaToErlLiteral(prog, rt.Key, seen),
			goSchemaToErlLiteral(prog, rt.Elem, seen))
	case ir.TypeSet:
		return fmt.Sprintf("#{kind => set, elem => %s}", goSchemaToErlLiteral(prog, rt.Elem, seen))
	case ir.TypeQueue:
		return fmt.Sprintf("#{kind => queue, elem => %s}", goSchemaToErlLiteral(prog, rt.Elem, seen))
	case ir.TypePQueue:
		ordAtom := "asc"
		if rt.Order == ir.OrderDesc {
			ordAtom = "desc"
		}
		hasPrio := rt.Priority != nil
		prioLit := goSchemaToErlLiteral(prog, rt.Elem, seen)
		if hasPrio {
			prioLit = goSchemaToErlLiteral(prog, rt.Priority, seen)
		}
		return fmt.Sprintf("#{kind => pqueue, order => %s, has_prio => %t, elem => %s, priority => %s}",
			ordAtom, hasPrio, goSchemaToErlLiteral(prog, rt.Elem, seen), prioLit)
	case ir.TypeTuple:
		elems := make([]string, len(rt.Elems))
		for i, el := range rt.Elems {
			elems[i] = goSchemaToErlLiteral(prog, el, seen)
		}
		return fmt.Sprintf("#{kind => tuple, elems => [%s]}", strings.Join(elems, ", "))
	case ir.TypeOption:
		return fmt.Sprintf("#{kind => option, elem => %s}", goSchemaToErlLiteral(prog, rt.Elem, seen))
	case ir.TypeResult:
		return fmt.Sprintf("#{kind => result, elem => %s, err => %s}",
			goSchemaToErlLiteral(prog, rt.Elem, seen),
			goSchemaToErlLiteral(prog, rt.Err, seen))
	case ir.TypeRecord:
		fs := make([]string, len(rt.Fields))
		for i, f := range rt.Fields {
			fs[i] = fmt.Sprintf("{%s, %s}", quoteErlBinary(f.Name), goSchemaToErlLiteral(prog, f.Type, seen))
		}
		return fmt.Sprintf("#{kind => record, fields => [%s]}", strings.Join(fs, ", "))
	case ir.TypeChoice:
		vs := make([]string, len(rt.Variants))
		for i, vr := range rt.Variants {
			fs := make([]string, len(vr.Fields))
			for j, f := range vr.Fields {
				fs[j] = fmt.Sprintf("{%s, %s}", quoteErlBinary(f.Name), goSchemaToErlLiteral(prog, f.Type, seen))
			}
			vs[i] = fmt.Sprintf("%s => [%s]", quoteErlBinary(vr.Name), strings.Join(fs, ", "))
		}
		return fmt.Sprintf("#{kind => choice, variants => #{%s}}", strings.Join(vs, ", "))
	case ir.TypeTicket:
		return "#{kind => ticket}"
	default:
		return "#{kind => other}"
	}
}
