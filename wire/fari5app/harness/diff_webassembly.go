package harness

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/emitwasm"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// --- WebAssembly batch execution, on gjs ---

func runWasmBatch(prog *ir.Program, cases []BatchCallCase, gjsBin string, timeout time.Duration) []TargetOutcome {
	fail := func(o TargetOutcome) []TargetOutcome { return repeatOutcome(o, len(cases)) }
	emitProg := stripP7Specs(prog)
	out, err := emitwasm.Emit(emitProg, emitwasm.Options{})
	if err != nil {
		return fail(classifyEmitError(TargetWasm, err))
	}
	driver, err := buildBatchWasmScript(emitProg, out.Wasm, cases)
	if err != nil {
		if isUnsupportedEncodingErr(err) {
			return fail(unsupportedTargetOutcome(TargetWasm, err.Error()))
		}
		return fail(infraErrorOutcome(TargetWasm, 1, err.Error()))
	}
	binPath, err := findTool(gjsBin, "gjs")
	if err != nil {
		return fail(infraErrorOutcome(TargetWasm, 127, err.Error()))
	}
	dir, err := os.MkdirTemp("", "fari-harness-wasm-*")
	if err != nil {
		return fail(infraErrorOutcome(TargetWasm, 1, err.Error()))
	}
	defer os.RemoveAll(dir)
	drvPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(drvPath, []byte(driver), 0o600); err != nil {
		return fail(infraErrorOutcome(TargetWasm, 1, err.Error()))
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "-m", drvPath)
	cmd.Dir = dir
	rawOut, runErr := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(rawOut))
	if runErr != nil {
		return fail(infraErrorOutcome(TargetWasm, 1, fmt.Sprintf("gjs error (%v): %s", runErr, clipMiddle(outStr, 4000))))
	}
	return parseBatchCanonOutput(TargetWasm, outStr, len(cases))
}

// clipMiddle keeps both ends of s: engines quote the offending line first,
// which here can be the whole module, and name the error last.
func clipMiddle(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit/2] + "\n...\n" + s[len(s)-limit/2:]
}

func buildBatchWasmScript(prog *ir.Program, wasm []byte, cases []BatchCallCase) (string, error) {
	type call struct {
		Fn     string `json:"fn"`
		Params []any  `json:"params"`
		Ret    any    `json:"ret"`
		Args   []any  `json:"args"`
	}
	calls := make([]call, len(cases))
	for i, tc := range cases {
		fn := prog.LookupFunc(tc.FnName)
		if fn == nil || len(fn.Params) != len(tc.Args) {
			return "", fmt.Errorf("case %d (%s): no function %q with %d parameters", i, tc.Name, tc.FnName, len(tc.Args))
		}
		c := call{Fn: tc.FnName, Params: []any{}, Args: []any{}}
		var err error
		if c.Ret, err = wasmSchema(prog, fn.Return, nil); err != nil {
			return "", err
		}
		for j, p := range fn.Params {
			sch, err := wasmSchema(prog, p.Type, nil)
			if err != nil {
				return "", err
			}
			arg, err := wasmArg(prog, p.Type, tc.Args[j])
			if err != nil {
				return "", err
			}
			c.Params, c.Args = append(c.Params, sch), append(c.Args, arg)
		}
		calls[i] = c
	}
	raw, err := json.Marshal(calls)
	if err != nil {
		return "", err
	}
	return "const wasmHex = \"" + hex.EncodeToString(wasm) + "\";\nconst calls = " + string(raw) + ";\n" + wasmDriver, nil
}

type wasmField struct {
	Name string `json:"name"`
	Type any    `json:"type"`
}

type wasmVariant struct {
	Tag    uint32      `json:"tag"`
	Name   string      `json:"name"`
	Fields []wasmField `json:"fields"`
}

// wasmSchema describes how a type crosses the module's boundary: numbers as
// themselves, everything else as the address of a block in its memory.
func wasmSchema(prog *ir.Program, t *ir.Type, inside []string) (any, error) {
	if t != nil && t.Kind == ir.TypeNamed {
		for _, name := range inside {
			if name == t.Name {
				return nil, &errUnsupportedEncoding{Target: TargetWasm, Detail: "recursive type " + t.Name}
			}
		}
		inside = append(inside[:len(inside):len(inside)], t.Name)
	}
	rt := resolveAliasProg(prog, t)
	if rt == nil {
		return map[string]any{"kind": "unit"}, nil
	}
	fields := func(decls []ir.FieldDecl) ([]wasmField, error) {
		out := []wasmField{}
		for _, d := range decls {
			sch, err := wasmSchema(prog, d.Type, inside)
			if err != nil {
				return nil, err
			}
			out = append(out, wasmField{d.Name, sch})
		}
		return out, nil
	}
	tagged := func(kind string, vs ...ir.VariantDecl) (any, error) {
		out := []wasmVariant{}
		enum := true
		for _, v := range vs {
			fs, err := fields(v.Fields)
			if err != nil {
				return nil, err
			}
			enum = enum && len(fs) == 0
			out = append(out, wasmVariant{v.Tag, v.Name, fs})
		}
		return map[string]any{"kind": kind, "enum": enum, "variants": out}, nil
	}
	one := func(t *ir.Type) []ir.FieldDecl { return []ir.FieldDecl{{Name: "0", Type: t}} }
	switch rt.Kind {
	case ir.TypeUnit:
		return map[string]any{"kind": "unit"}, nil
	case ir.TypeBool:
		return map[string]any{"kind": "bool"}, nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32:
		return map[string]any{"kind": "i32"}, nil
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32:
		return map[string]any{"kind": "u32"}, nil
	case ir.TypeInt64, ir.TypeTimestamp, ir.TypeDuration:
		return map[string]any{"kind": "i64"}, nil
	case ir.TypeUInt64:
		return map[string]any{"kind": "u64"}, nil
	case ir.TypeFixed:
		return map[string]any{"kind": "fixed", "scale": int(rt.Scale)}, nil
	case ir.TypeFloat64:
		return map[string]any{"kind": "f64"}, nil
	case ir.TypeUtf8:
		return map[string]any{"kind": "str"}, nil
	case ir.TypeBytes:
		return map[string]any{"kind": "bytes"}, nil
	case ir.TypeSeq:
		elem, err := wasmSchema(prog, rt.Elem, inside)
		return map[string]any{"kind": "seq", "elem": elem}, err
	case ir.TypeTuple:
		decls := make([]ir.FieldDecl, len(rt.Elems))
		for i, e := range rt.Elems {
			decls[i] = ir.FieldDecl{Name: strconv.Itoa(i), Type: e}
		}
		fs, err := fields(decls)
		return map[string]any{"kind": "tuple", "fields": fs}, err
	case ir.TypeRecord:
		fs, err := fields(rt.Fields)
		return map[string]any{"kind": "record", "fields": fs}, err
	case ir.TypeOption:
		return tagged("option", ir.VariantDecl{Tag: 0, Name: "None"}, ir.VariantDecl{Tag: 1, Name: "Some", Fields: one(rt.Elem)})
	case ir.TypeResult:
		return tagged("result", ir.VariantDecl{Tag: 0, Name: "Ok", Fields: one(rt.Elem)}, ir.VariantDecl{Tag: 1, Name: "Err", Fields: one(rt.Err)})
	case ir.TypeChoice:
		return tagged("choice", rt.Variants...)
	}
	return nil, &errUnsupportedEncoding{Target: TargetWasm, Detail: "type " + string(rt.Kind)}
}

// wasmArg writes a value for the driver's put. 64-bit numbers are text, since
// JSON would round them, and floats are their bits.
func wasmArg(prog *ir.Program, t *ir.Type, v eval.Value) (any, error) {
	rt := resolveAliasProg(prog, t)
	list := func(n int, typeOf func(int) *ir.Type, at func(int) eval.Value) (any, error) {
		out := make([]any, n)
		for i := range out {
			var err error
			if out[i], err = wasmArg(prog, typeOf(i), at(i)); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	tagged := func(tag uint32, fields any, err error) (any, error) {
		return map[string]any{"tag": tag, "fields": fields}, err
	}
	inner := func(t *ir.Type) (any, error) {
		return list(1, func(int) *ir.Type { return t }, func(int) eval.Value {
			if v.Inner == nil {
				return eval.Value{Kind: eval.ValUnit}
			}
			return *v.Inner
		})
	}
	octets := func(s []byte) any {
		out := make([]int, len(s))
		for i, c := range s {
			out[i] = int(c)
		}
		return out
	}
	switch v.Kind {
	case eval.ValUnit:
		return nil, nil
	case eval.ValBool:
		return v.BoolVal, nil
	case eval.ValInt, eval.ValFixed, eval.ValTimestamp, eval.ValDuration:
		return strconv.FormatInt(v.IntVal, 10), nil
	case eval.ValUInt:
		return strconv.FormatUint(v.UintVal, 10), nil
	case eval.ValFloat64:
		return strconv.FormatUint(math.Float64bits(v.FloatVal), 10), nil
	case eval.ValString:
		return octets([]byte(v.StrVal)), nil
	case eval.ValBytes:
		return octets(v.BytesVal), nil
	case eval.ValSeq:
		return list(len(v.Elems), func(int) *ir.Type { return rt.Elem }, func(i int) eval.Value { return v.Elems[i] })
	case eval.ValTuple:
		return list(len(v.Elems), func(i int) *ir.Type { return rt.Elems[i] }, func(i int) eval.Value { return v.Elems[i] })
	case eval.ValRecord:
		return list(len(rt.Fields), func(i int) *ir.Type { return rt.Fields[i].Type }, func(i int) eval.Value { return lookupNamedFieldVal(v.Fields, rt.Fields[i].Name) })
	case eval.ValOption:
		if !v.IsSome {
			return tagged(0, []any{}, nil)
		}
		fs, err := inner(rt.Elem)
		return tagged(1, fs, err)
	case eval.ValResult:
		if v.IsOk {
			fs, err := inner(rt.Elem)
			return tagged(0, fs, err)
		}
		fs, err := inner(rt.Err)
		return tagged(1, fs, err)
	case eval.ValChoice:
		for _, vr := range rt.Variants {
			if vr.Name == v.Variant {
				fs, err := list(len(vr.Fields), func(i int) *ir.Type { return vr.Fields[i].Type }, func(i int) eval.Value { return lookupNamedFieldVal(v.Fields, vr.Fields[i].Name) })
				return tagged(vr.Tag, fs, err)
			}
		}
	}
	return nil, &errUnsupportedEncoding{Target: TargetWasm, Detail: fmt.Sprintf("argument kind %q", v.Kind)}
}

// wasmDriver follows the module's memory layout. Text and bytes are a length
// and the bytes. A Seq is a length, a capacity and 8 bytes per element. Records
// and tuples are their fields in order, each aligned to its size. Option, Result
// and choices are a tag, then the fields from offset 8, except that a choice
// without any fields is just its tag.
const wasmDriver = `
const wasmBytes = new Uint8Array(wasmHex.length / 2);
for (let i = 0; i < wasmBytes.length; i++) wasmBytes[i] = parseInt(wasmHex.substr(2 * i, 2), 16);
const E = new WebAssembly.Instance(new WebAssembly.Module(wasmBytes), {}).exports;
const mem = () => new DataView(E.memory.buffer); // growing the memory detaches old views
const bits = new DataView(new ArrayBuffer(8));

function width(s) {
  if (s.kind === "unit") return 0;
  return ["i64", "u64", "fixed", "f64"].includes(s.kind) ? 8 : 4;
}

function layout(fields, at) {
  const offsets = [];
  for (const f of fields) {
    const w = width(f.type);
    if (w > 0) at = Math.ceil(at / w) * w;
    offsets.push(at);
    at += w;
  }
  return { offsets, size: at };
}

function store(s, at, x) {
  if (s.kind === "f64") mem().setFloat64(at, x, true);
  else if (width(s) === 8) mem().setBigInt64(at, x, true);
  else if (width(s) === 4) mem().setInt32(at, x, true);
}

function load(s, at) {
  if (s.kind === "f64") return mem().getFloat64(at, true);
  if (width(s) === 8) return mem().getBigInt64(at, true);
  if (width(s) === 4) return mem().getInt32(at, true);
}

function putFields(fields, vs, start, tag) {
  const xs = fields.map((f, i) => put(f.type, vs[i]));
  const { offsets, size } = layout(fields, start);
  const p = E.fari_alloc(size);
  if (start > 0) mem().setInt32(p, tag, true);
  fields.forEach((f, i) => store(f.type, p + offsets[i], xs[i]));
  return p;
}

function put(s, v) {
  switch (s.kind) {
    case "unit": return undefined;
    case "bool": return v ? 1 : 0;
    case "i32": case "u32": return Number(v) | 0;
    case "i64": case "u64": case "fixed": return BigInt.asIntN(64, BigInt(v));
    case "f64": bits.setBigUint64(0, BigInt(v)); return bits.getFloat64(0);
    case "str": case "bytes": {
      const p = E.fari_alloc(4 + v.length);
      mem().setInt32(p, v.length, true);
      new Uint8Array(E.memory.buffer).set(v, p + 4);
      return p;
    }
    case "seq": {
      const xs = v.map((e) => put(s.elem, e));
      const p = E.fari_alloc(8 + 8 * v.length);
      mem().setInt32(p, v.length, true);
      mem().setInt32(p + 4, v.length, true);
      xs.forEach((x, i) => store(s.elem, p + 8 + 8 * i, x));
      return p;
    }
    case "record": case "tuple": return putFields(s.fields, v, 0, 0);
    default:
      if (s.enum) return v.tag;
      return putFields(s.variants.find((r) => r.tag === v.tag).fields, v.fields, 8, v.tag);
  }
}

function utf8(b) {
  let hex = "";
  for (const c of b) hex += "%" + (c + 256).toString(16).slice(1);
  try {
    return decodeURIComponent(hex);
  } catch (_) {
    throw new Error("text is not UTF-8");
  }
}

function getFields(fields, p, start) {
  const { offsets } = layout(fields, start);
  return fields.map((f, i) => get(f.type, load(f.type, p + offsets[i])));
}

const named = (fields, vs) => Object.fromEntries(fields.map((f, i) => [f.name, vs[i]]));

function get(s, x) {
  switch (s.kind) {
    case "unit": return { kind: "unit" };
    case "bool":
      if (x !== 0 && x !== 1) throw new Error("Bool is neither 0 nor 1");
      return { kind: "bool", v: x === 1 };
    case "i32": return { kind: "int", v: String(x) };
    case "u32": return { kind: "int", v: String(x >>> 0) };
    case "i64": return { kind: "int", v: String(x) };
    case "u64": return { kind: "int", v: String(BigInt.asUintN(64, x)) };
    case "fixed": return { kind: "fixed", scale: s.scale, v: String(x) };
    case "f64":
      if (Number.isNaN(x)) return { kind: "float", v: "NaN" };
      if (!Number.isFinite(x)) return { kind: "float", v: x > 0 ? "+Inf" : "-Inf" };
      return { kind: "float", v: Object.is(x, -0) ? "-0" : String(x) };
    case "str": case "bytes": {
      const b = Array.from(new Uint8Array(E.memory.buffer, x + 4, mem().getInt32(x, true)));
      return s.kind === "str" ? { kind: "str", v: utf8(b) } : { kind: "bytes", v: b };
    }
    case "seq": {
      const vs = [];
      for (let i = 0; i < mem().getInt32(x, true); i++) vs.push(get(s.elem, load(s.elem, x + 8 + 8 * i)));
      return { kind: "seq", v: vs };
    }
    case "tuple": return { kind: "seq", v: getFields(s.fields, x, 0) };
    case "record": return { kind: "record", fields: named(s.fields, getFields(s.fields, x, 0)) };
  }
  const tag = s.enum ? x : mem().getInt32(x, true);
  const r = s.variants.find((r) => r.tag === tag);
  if (!r) throw new Error("unknown " + s.kind + " tag");
  const vs = getFields(r.fields, x, 8);
  if (s.kind === "option") return tag === 1 ? { kind: "option", some: true, v: vs[0] } : { kind: "option", some: false };
  if (s.kind === "result") return { kind: "result", ok: tag === 0, v: vs[0] };
  return { kind: "choice", tag: r.name, fields: named(r.fields, vs) };
}

const traps = {
  1: ["F5-ARITH-OVERFLOW", "overflow"], 2: ["F5-DIV-ZERO", "division by zero"], 3: ["F5-ARITH-OVERFLOW", "shift out of range"],
  4: ["F5-FLOAT", "float policy"], 5: ["F5-BOUND", "call depth"], 6: ["F5-BOUND", "out of memory"],
  7: ["F5-BOUND", "loop bound"], 8: ["F5-BOUND", "bounds"],
};

const out = calls.map((c) => {
  let x;
  E.fari_reset();
  const args = c.args.map((a, i) => put(c.params[i], a));
  try {
    x = E[c.fn](...args);
  } catch (e) {
    const trap = traps[E.fari_last_error.value];
    if (trap) return { ok: false, trap: true, code: trap[0], err: trap[1] };
    return { ok: false, infra: true, err: "stopped without an error code: " + (e && e.message ? e.message : e) };
  }
  try {
    return { ok: true, canon: get(c.ret, x) };
  } catch (e) {
    return { ok: false, infra: true, err: "unreadable result: " + (e && e.message ? e.message : e) };
  }
});
print(JSON.stringify({ cases: out }));
`
