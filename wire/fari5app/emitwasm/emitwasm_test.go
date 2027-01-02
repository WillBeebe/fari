package emitwasm_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitwasm"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func sp(file string, line, col int) ir.Span {
	return ir.Span{
		File:  file,
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 8, Line: line, Col: col + 8},
	}
}

func runWasmJS(t *testing.T, wasmBytes []byte, driverJS string) string {
	t.Helper()
	gjsPath, gjsErr := exec.LookPath("/usr/bin/gjs")
	if gjsErr != nil {
		gjsPath, gjsErr = exec.LookPath("gjs")
	}
	nodePath, nodeErr := exec.LookPath("node")
	if gjsErr != nil && nodeErr != nil {
		t.Skip("neither gjs nor node found on host")
	}
	dir := t.TempDir()
	wasmPath := filepath.Join(dir, "mod.wasm")
	drvPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(wasmPath, wasmBytes, 0o644); err != nil {
		t.Fatalf("write mod.wasm: %v", err)
	}
	pLit, _ := json.Marshal(wasmPath)
	var cmd *exec.Cmd
	var script string
	if gjsErr == nil {
		script = `const GLib = imports.gi.GLib;
const [ok, bytes] = GLib.file_get_contents(` + string(pLit) + `);
if (!ok) throw new Error("failed to read wasm file");
const decodeUTF8 = (buf) => {
  const u8 = new Uint8Array(buf);
  let s = "";
  for (let i = 0; i < u8.length; i++) s += String.fromCharCode(u8[i]);
  return s;
};
const mod = new WebAssembly.Module(bytes);
const inst = new WebAssembly.Instance(mod, {});
const E = inst.exports;
` + driverJS + "\n"
		if err := os.WriteFile(drvPath, []byte(script), 0o644); err != nil {
			t.Fatalf("write driver.mjs: %v", err)
		}
		cmd = exec.Command(gjsPath, "-m", drvPath)
	} else {
		script = `import fs from 'node:fs';
const print = (...a) => console.log(...a);
const decodeUTF8 = (buf) => new TextDecoder().decode(new Uint8Array(buf));
const bytes = fs.readFileSync(` + string(pLit) + `);
const mod = new WebAssembly.Module(bytes);
const inst = new WebAssembly.Instance(mod, {});
const E = inst.exports;
` + driverJS + "\n"
		if err := os.WriteFile(drvPath, []byte(script), 0o644); err != nil {
			t.Fatalf("write driver.mjs: %v", err)
		}
		cmd = exec.Command(nodePath, drvPath)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wasm runner failed (%v):\n%s\n--- driver ---\n%s", err, string(out), script[:min(len(script), 8000)])
	}
	return strings.TrimSpace(string(out))
}

func assertMetaJS(module, srcD, ifaceD, planD string) string {
	return fmt.Sprintf(`
const secs = WebAssembly.Module.customSections(mod, "fari.meta");
if (secs.length !== 1) throw new Error("expected 1 fari.meta section, got " + secs.length);
const meta = JSON.parse(decodeUTF8(secs[0]));
if (meta.abi !== "fari.wasm.meta/1") throw new Error("meta.abi=" + meta.abi);
if (meta.module !== %q) throw new Error("meta.module=" + meta.module);
if (meta.source_digest !== %q) throw new Error("meta.source_digest mismatch");
if (meta.interface_digest !== %q) throw new Error("meta.interface_digest mismatch");
if (meta.plan_digest !== %q) throw new Error("meta.plan_digest mismatch");
`, module, srcD, ifaceD, planD)
}

func TestEmitWasmRetryBudgetDifferentialGJS(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "examples", "retry_budget.fari"))
	if err != nil {
		t.Fatalf("read retry_budget.fari: %v", err)
	}
	cr, diags := frontend.Compile("retry_budget.fari", src)
	if diags.HasErrors() || cr.Program == nil {
		t.Fatalf("frontend.Compile failed: %v", diags.Error())
	}

	// Unstripped retry_budget.fari carries generator/property/scenario specs and must
	// fail closed under caps.TargetGoLib (FeatScenarios: false).
	if _, err := emitwasm.Emit(cr.Program, emitwasm.Options{Verified: cr.Verify}); err == nil {
		t.Fatal("expected caps.TargetGoLib rejection for unstripped scenarios/properties")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Fatalf("expected ErrTarget for scenarios, got %v", err)
	}

	// Strip P7 harness specs (matching harness execution against TargetGoLib).
	libProg := *cr.Program
	libProg.Scenarios = nil
	libProg.Properties = nil
	libProg.Generators = nil
	vr, vdiags := ir.Verify(&libProg)
	if vdiags.HasErrors() || !vr.Valid {
		t.Fatalf("verify stripped retry_budget: %v", vdiags.Error())
	}

	out, err := emitwasm.Emit(&libProg, emitwasm.Options{})
	if err != nil {
		t.Fatalf("emitwasm.Emit failed: %v", err)
	}
	if len(out.Wasm) < 8 || !bytes.Equal(out.Wasm[:4], []byte{0x00, 0x61, 0x73, 0x6d}) {
		t.Fatalf("invalid wasm header")
	}
	if out.SourceDigest != vr.SourceDigest ||
		out.InterfaceDigest != vr.InterfaceDigest ||
		out.PlanDigest != vr.PlanDigest {
		t.Fatalf("digest mismatch: got (%s,%s,%s), want (%s,%s,%s)",
			out.SourceDigest, out.InterfaceDigest, out.PlanDigest,
			vr.SourceDigest, vr.InterfaceDigest, vr.PlanDigest)
	}

	out2, err := emitwasm.Emit(&libProg, emitwasm.Options{Verified: vr})
	if err != nil {
		t.Fatalf("emitwasm.Emit(Verified) failed: %v", err)
	}
	if !bytes.Equal(out.Wasm, out2.Wasm) || !bytes.Equal(out.WIT, out2.WIT) {
		t.Fatal("emitwasm output was non-deterministic")
	}

	witStr := string(out.WIT)
	for _, want := range []string{
		"package fari:retry-budget;",
		"interface retry-budget {",
		"remaining: func(attempt: s64) -> s64;",
		"valid-budget: func(attempt: s64) -> bool;",
		"export retry-budget;",
	} {
		if !strings.Contains(witStr, want) {
			t.Fatalf("WIT missing %q:\n%s", want, witStr)
		}
	}

	var jsLines []string
	jsLines = append(jsLines, assertMetaJS("retry_budget", out.SourceDigest, out.InterfaceDigest, out.PlanDigest))
	for _, att := range []int64{-5, -1, 0, 1, 2, 3, 4, 10} {
		r1, err := eval.EvalFunc(&libProg, "remaining", []eval.Value{eval.Int64Val(att)}, nil)
		if err != nil {
			t.Fatalf("eval remaining(%d): %v", att, err)
		}
		r2, err := eval.EvalFunc(&libProg, "valid_budget", []eval.Value{eval.Int64Val(att)}, nil)
		if err != nil {
			t.Fatalf("eval valid_budget(%d): %v", att, err)
		}
		vb := 0
		if r2.Value.BoolVal {
			vb = 1
		}
		jsLines = append(jsLines,
			fmt.Sprintf("if (E.remaining(%dn) !== %dn) throw new Error('remaining(%d) mismatch');", att, r1.Value.IntVal, att),
			fmt.Sprintf("if (E.valid_budget(%dn) !== %d) throw new Error('valid_budget(%d) mismatch');", att, vb, att),
		)
	}
	jsLines = append(jsLines, `if (E.fari_last_error.value !== 0) throw new Error("last_error=" + E.fari_last_error.value); print("ok");`)
	if got := runWasmJS(t, out.Wasm, strings.Join(jsLines, "\n")); got != "ok" {
		t.Fatalf("gjs retry_budget = %q, want ok", got)
	}
}

func TestEmitWasmHealthFoldDifferentialGJS(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "examples", "health_fold.fari"))
	if err != nil {
		t.Fatalf("read health_fold.fari: %v", err)
	}
	cr, diags := frontend.Compile("health_fold.fari", src)
	if diags.HasErrors() || cr.Program == nil {
		t.Fatalf("frontend.Compile failed: %v", diags.Error())
	}

	// Full health_fold.fari includes parse_and_fold_json (json_decode) and must fail closed with ErrTarget.
	if _, err := emitwasm.Emit(cr.Program, emitwasm.Options{Verified: cr.Verify}); err == nil {
		t.Fatal("expected ErrTarget for parse_and_fold_json in health_fold.fari")
	} else if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
		t.Fatalf("expected ErrTarget for json_decode, got %v", err)
	}

	// Keep all pure/fail compute functions: empty_summary, max_u32, advance_summary, fold_health, checked_score.
	pureProg := *cr.Program
	pureProg.Functions = nil
	for _, fn := range cr.Program.Functions {
		if fn.Name != "parse_and_fold_json" {
			pureProg.Functions = append(pureProg.Functions, fn)
		}
	}
	out, err := emitwasm.Emit(&pureProg, emitwasm.Options{})
	if err != nil {
		t.Fatalf("emitwasm.Emit(health_fold pure/fail) failed: %v", err)
	}

	witStr := string(out.WIT)
	for _, want := range []string{
		"enum health-sample {", "healthy,", "fault,",
		"record health-summary {", "processed: u32,", "stopped-early: bool,",
		"fold-health: func(samples: list<health-sample>) -> health-summary;",
		"checked-score: func(base: s64, delta: s64) -> s64;",
	} {
		if !strings.Contains(witStr, want) {
			t.Fatalf("health_fold WIT missing %q:\n%s", want, witStr)
		}
	}

	samplesList := [][]bool{
		{},
		{true, true, true, false, true},
		{true, false, true, true, false, true},
		{false, false, false},
		{true, false, true, true, true},
	}
	var jsLines []string
	jsLines = append(jsLines, assertMetaJS("health_fold", out.SourceDigest, out.InterfaceDigest, out.PlanDigest))
	jsLines = append(jsLines, `
function readSummary(ptr) {
  const dv = new DataView(E.memory.buffer, ptr, 24);
  return {
    processed: dv.getUint32(0, true),
    healthy: dv.getUint32(4, true),
    faults: dv.getUint32(8, true),
    streak: dv.getUint32(12, true),
    max_streak: dv.getUint32(16, true),
    stopped_early: dv.getInt32(20, true) !== 0,
  };
}
function allocSeq(tags) {
  const ptr = E.fari_alloc(8 + Math.max(tags.length, 1) * 8);
  const dv = new DataView(E.memory.buffer, ptr);
  dv.setInt32(0, tags.length, true);
  dv.setInt32(4, Math.max(tags.length, 1), true);
  for (let i = 0; i < tags.length; i++) dv.setInt32(8 + i * 8, tags[i], true);
  return ptr;
}
if (E.max_u32(7, 42) !== 42 || E.max_u32(99, 12) !== 99) throw new Error("max_u32 mismatch");
if (E.checked_score(100n, -25n) !== 75n) throw new Error("checked_score mismatch");
`)
	for caseIdx, seq := range samplesList {
		evElems := make([]eval.Value, len(seq))
		tags := make([]int, len(seq))
		for i, ok := range seq {
			if ok {
				evElems[i] = eval.ChoiceVal("HealthSample", "Healthy", 1)
				tags[i] = 1
			} else {
				evElems[i] = eval.ChoiceVal("HealthSample", "Fault", 2)
				tags[i] = 2
			}
		}
		res, err := eval.EvalFunc(&pureProg, "fold_health", []eval.Value{eval.SeqVal(64, evElems...)}, nil)
		if err != nil {
			t.Fatalf("eval fold_health[%d]: %v", caseIdx, err)
		}
		wantMap := map[string]eval.Value{}
		for _, f := range res.Value.Fields {
			wantMap[f.Name] = f.Value
		}
		tagsJSON, _ := json.Marshal(tags)
		jsLines = append(jsLines, fmt.Sprintf(`{
  E.fari_reset();
  const got = readSummary(E.fold_health(allocSeq(%s)));
  if (got.processed !== %d || got.healthy !== %d || got.faults !== %d || got.streak !== %d || got.max_streak !== %d || got.stopped_early !== %v) {
    throw new Error("fold_health[%d] mismatch: " + JSON.stringify(got));
  }
}`,
			string(tagsJSON),
			wantMap["processed"].UintVal, wantMap["healthy"].UintVal, wantMap["faults"].UintVal,
			wantMap["streak"].UintVal, wantMap["max_streak"].UintVal, wantMap["stopped_early"].BoolVal,
			caseIdx,
		))
	}
	jsLines = append(jsLines, `
let trapped = false;
try { E.checked_score(9223372036854775807n, 1n); } catch (e) { trapped = true; }
if (!trapped || E.fari_last_error.value !== 1) throw new Error("expected overflow err=1, got " + E.fari_last_error.value);
if (E.checked_score(1n, 2n) !== 3n || E.fari_last_error.value !== 0) throw new Error("recovery after overflow failed");
print("ok");
`)
	if got := runWasmJS(t, out.Wasm, strings.Join(jsLines, "\n")); got != "ok" {
		t.Fatalf("gjs health_fold = %q, want ok", got)
	}
}

func TestEmitWasmSaturatingShiftsAndFloatPolicyGJS(t *testing.T) {
	s := sp("num.fari", 1, 1)
	p := ir.NewProgram("num_guards")
	p.Profile.AllowFloat64 = true
	p.Profile.Float64 = ir.Float64Policy{NaN: ir.NaNReject, Inf: ir.InfReject, Rounding: ir.RoundHalfEven}

	mkBin := func(name string, ty *ir.Type, op ir.BinOp, pol ir.OverflowPolicy) ir.FuncDecl {
		return ir.FuncDecl{
			Name: name, Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ty, Span: s}, {Name: "b", Type: ty, Span: s}},
			Return: ty, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprBinary, BinOp: op, Overflow: pol, Type: ty, Span: s,
				Left: ir.EVar("a", ty, s), Right: ir.EVar("b", ty, s),
			},
		}
	}
	mkUnary := func(name string, ty *ir.Type, op ir.UnaryOp, pol ir.OverflowPolicy) ir.FuncDecl {
		return ir.FuncDecl{
			Name: name, Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ty, Span: s}},
			Return: ty, Span: s,
			Body: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: op, Overflow: pol, Type: ty, Span: s, Value: ir.EVar("a", ty, s)},
		}
	}

	fCanon := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven})
	fRej := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNReject, Inf: ir.InfReject, Rounding: ir.RoundHalfEven})

	p.Functions = []ir.FuncDecl{
		mkBin("sat_add_i8", ir.TInt8(), ir.OpAdd, ir.OverflowSaturating),
		mkBin("sat_sub_u8", ir.TUInt8(), ir.OpSub, ir.OverflowSaturating),
		mkBin("sat_mul_u32", ir.TUInt32(), ir.OpMul, ir.OverflowSaturating),
		mkBin("sat_div_i32", ir.TInt32(), ir.OpDiv, ir.OverflowSaturating),
		mkBin("sat_add_i64", ir.TInt64(), ir.OpAdd, ir.OverflowSaturating),
		mkBin("sat_sub_i64", ir.TInt64(), ir.OpSub, ir.OverflowSaturating),
		mkBin("sat_mul_i64", ir.TInt64(), ir.OpMul, ir.OverflowSaturating),
		mkBin("sat_div_i64", ir.TInt64(), ir.OpDiv, ir.OverflowSaturating),
		mkBin("sat_add_u64", ir.TUInt64(), ir.OpAdd, ir.OverflowSaturating),
		mkBin("sat_sub_u64", ir.TUInt64(), ir.OpSub, ir.OverflowSaturating),
		mkBin("sat_mul_u64", ir.TUInt64(), ir.OpMul, ir.OverflowSaturating),
		mkUnary("sat_neg_i8", ir.TInt8(), ir.OpNeg, ir.OverflowSaturating),
		mkUnary("sat_abs_i64", ir.TInt64(), ir.OpAbs, ir.OverflowSaturating),
		mkUnary("chk_neg_i64", ir.TInt64(), ir.OpNeg, ir.OverflowChecked),
		mkBin("exact_div_i64", ir.TInt64(), ir.OpDiv, ir.OverflowExact),
		{
			Name: "shl_i8", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt8(), Span: s}, {Name: "b", Type: ir.TInt8(), Span: s}},
			Return: ir.TInt8(), Span: s,
			Body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpShl, Type: ir.TInt8(), Span: s, Left: ir.EVar("a", ir.TInt8(), s), Right: ir.EVar("b", ir.TInt8(), s)},
		},
		{
			Name: "shr_u64", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TUInt64(), Span: s}, {Name: "b", Type: ir.TUInt64(), Span: s}},
			Return: ir.TUInt64(), Span: s,
			Body: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpShr, Type: ir.TUInt64(), Span: s, Left: ir.EVar("a", ir.TUInt64(), s), Right: ir.EVar("b", ir.TUInt64(), s)},
		},
		mkBin("fdiv_rej", fRej, ir.OpDiv, ""),
		mkBin("fdiv_canon", fCanon, ir.OpDiv, ""),
	}

	out, err := emitwasm.Emit(p, emitwasm.Options{})
	if err != nil {
		t.Fatalf("emitwasm.Emit(num_guards) failed: %v", err)
	}

	var js strings.Builder
	js.WriteString(`
function expectTrap(code, fn, label) {
  let hit = false;
  try { fn(); } catch (e) { hit = true; }
  if (!hit || E.fari_last_error.value !== code) {
    throw new Error(label + ": expected trap err=" + code + ", hit=" + hit + " err=" + E.fari_last_error.value);
  }
}
`)
	// Differential checks against eval.EvalFunc for saturating ops.
	checkI := func(fn string, a, b eval.Value, jsCall string) {
		r, err := eval.EvalFunc(p, fn, []eval.Value{a, b}, nil)
		if err != nil {
			t.Fatalf("eval %s: %v", fn, err)
		}
		if r.Value.Kind == eval.ValInt {
			if r.Value.Width == ir.TypeInt64 {
				fmt.Fprintf(&js, "if (%s !== %dn) throw new Error(%q + ' got ' + %s);\n", jsCall, r.Value.IntVal, fn, jsCall)
			} else {
				fmt.Fprintf(&js, "if (%s !== %d) throw new Error(%q + ' got ' + %s);\n", jsCall, r.Value.IntVal, fn, jsCall)
			}
		} else {
			if r.Value.Width == ir.TypeUInt64 {
				fmt.Fprintf(&js, "if (BigInt.asUintN(64, %s) !== %dn) throw new Error(%q + ' got ' + %s);\n", jsCall, r.Value.UintVal, fn, jsCall)
			} else {
				fmt.Fprintf(&js, "if ((%s >>> 0) !== %d) throw new Error(%q + ' got ' + (%s >>> 0));\n", jsCall, r.Value.UintVal, fn, jsCall)
			}
		}
	}
	checkI("sat_add_i8", eval.Int8Val(100), eval.Int8Val(50), "E.sat_add_i8(100, 50)")
	checkI("sat_add_i8", eval.Int8Val(-100), eval.Int8Val(-50), "E.sat_add_i8(-100, -50)")
	checkI("sat_sub_u8", eval.UInt8Val(5), eval.UInt8Val(10), "E.sat_sub_u8(5, 10)")
	checkI("sat_mul_u32", eval.UInt32Val(math.MaxUint32), eval.UInt32Val(math.MaxUint32), "E.sat_mul_u32(0xffffffff, 0xffffffff)")
	checkI("sat_div_i32", eval.Int32Val(math.MinInt32), eval.Int32Val(-1), "E.sat_div_i32(-2147483648, -1)")
	checkI("sat_add_i64", eval.Int64Val(math.MaxInt64), eval.Int64Val(10), "E.sat_add_i64(9223372036854775807n, 10n)")
	checkI("sat_sub_i64", eval.Int64Val(math.MinInt64), eval.Int64Val(10), "E.sat_sub_i64(-9223372036854775808n, 10n)")
	checkI("sat_mul_i64", eval.Int64Val(math.MinInt64), eval.Int64Val(-1), "E.sat_mul_i64(-9223372036854775808n, -1n)")
	checkI("sat_mul_i64", eval.Int64Val(math.MaxInt64), eval.Int64Val(-2), "E.sat_mul_i64(9223372036854775807n, -2n)")
	checkI("sat_div_i64", eval.Int64Val(math.MinInt64), eval.Int64Val(-1), "E.sat_div_i64(-9223372036854775808n, -1n)")
	checkI("sat_add_u64", eval.UInt64Val(math.MaxUint64), eval.UInt64Val(1), "E.sat_add_u64(18446744073709551615n, 1n)")
	checkI("sat_sub_u64", eval.UInt64Val(0), eval.UInt64Val(1), "E.sat_sub_u64(0n, 1n)")
	checkI("sat_mul_u64", eval.UInt64Val(math.MaxUint64), eval.UInt64Val(2), "E.sat_mul_u64(18446744073709551615n, 2n)")
	checkI("shl_i8", eval.Int8Val(1), eval.Int8Val(7), "E.shl_i8(1, 7)")
	checkI("shr_u64", eval.UInt64Val(16), eval.UInt64Val(2), "E.shr_u64(16n, 2n)")

	js.WriteString(`
if (E.sat_neg_i8(-128) !== 127) throw new Error("sat_neg_i8");
if (E.sat_abs_i64(-9223372036854775808n) !== 9223372036854775807n) throw new Error("sat_abs_i64");
expectTrap(1, () => E.chk_neg_i64(-9223372036854775808n), "chk_neg_i64");
expectTrap(1, () => E.exact_div_i64(7n, 2n), "exact_div_i64");
if (E.exact_div_i64(6n, 2n) !== 3n) throw new Error("exact_div_i64 6/2");
expectTrap(2, () => E.sat_div_i64(10n, 0n), "sat_div_i64 div0");
expectTrap(2, () => E.sat_div_i32(10, 0), "sat_div_i32 div0");
expectTrap(3, () => E.shl_i8(1, 8), "shl_i8 8");
expectTrap(3, () => E.shl_i8(1, -1), "shl_i8 -1");
expectTrap(3, () => E.shr_u64(1n, 64n), "shr_u64 64");
expectTrap(2, () => E.fdiv_rej(0.0, 0.0), "fdiv_rej 0/0");
expectTrap(2, () => E.fdiv_rej(1.0, 0.0), "fdiv_rej 1/0");
expectTrap(4, () => E.fdiv_rej(1e300, 1e-300), "fdiv_rej Inf");
if (E.fdiv_canon(1.0, 0.0) !== Infinity) throw new Error("fdiv_canon InfAllow");
const fbuf = new ArrayBuffer(8);
new Float64Array(fbuf)[0] = E.fdiv_canon(0.0, 0.0);
const bits = new BigUint64Array(fbuf)[0];
if (bits !== 0x7ff8000000000000n) throw new Error("canonical NaN bits=" + bits.toString(16));
print("ok");
`)
	if got := runWasmJS(t, out.Wasm, js.String()); got != "ok" {
		t.Fatalf("gjs num_guards = %q, want ok", got)
	}
}

func TestEmitWasmCallDepthAllocResetBytesSeqRepeatGJS(t *testing.T) {
	s := sp("abi.fari", 1, 1)
	p := ir.NewProgram("abi_ops")
	p.Profile.MaxCallDepth = 2
	p.Profile.MaxAllocBytes = 1024

	seqI64 := ir.TSeq(ir.TInt64(), 0, 8)
	seqI64Small := ir.TSeq(ir.TInt64(), 0, 2)
	strT := ir.TUtf8(0, 32)
	p.Functions = []ir.FuncDecl{
		{
			Name: "f3", Export: false, Return: ir.TInt64(), Span: s,
			Body: ir.EInt(99, ir.TInt64(), s),
		},
		{
			Name: "f2", Export: true, Return: ir.TInt64(), Span: s,
			Body: &ir.Expr{Kind: ir.ExprCall, Name: "f3", Type: ir.TInt64(), Span: s},
		},
		{
			Name: "f1", Export: true, Return: ir.TInt64(), Span: s,
			Body: &ir.Expr{Kind: ir.ExprCall, Name: "f2", Type: ir.TInt64(), Span: s},
		},
		{
			Name: "str_ops", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: strT, Span: s}, {Name: "b", Type: strT, Span: s}},
			Return: ir.TUInt64(), Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprIf, Type: ir.TUInt64(), Span: s,
				Cond: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrEq, Target: ir.EVar("a", strT, s), Args: []*ir.Expr{ir.EVar("b", strT, s)}, Type: ir.TBool(), Span: s},
				Then: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Target: ir.EVar("a", strT, s), Type: ir.TUInt64(), Span: s},
				Else: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUInt, UintVal: 0, Type: ir.TUInt64(), Span: s},
			},
		},
		{
			Name: "str_at", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: strT, Span: s}, {Name: "i", Type: ir.TUInt64(), Span: s}},
			Return: ir.TUInt8(), Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprOptionUnwrapOr, Type: ir.TUInt8(), Span: s,
				Target: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteAt, Target: ir.EVar("a", strT, s), Args: []*ir.Expr{ir.EVar("i", ir.TUInt64(), s)}, Type: ir.TOption(ir.TUInt8()), Span: s},
				Value:  &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUInt, UintVal: 255, Type: ir.TUInt8(), Span: s},
			},
		},
		{
			Name: "seq_push_len", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: seqI64Small, Span: s}, {Name: "v", Type: ir.TInt64(), Span: s}},
			Return: ir.TUInt64(), Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Type: ir.TUInt64(), Span: s,
				Target: &ir.Expr{
					Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Type: seqI64, Span: s,
					Target: ir.EVar("xs", seqI64Small, s),
					Args:   []*ir.Expr{ir.EVar("v", ir.TInt64(), s)},
				},
			},
		},
		{
			Name: "repeat_sum", Export: true, Return: ir.TInt64(), Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprRepeat, MaxIters: 10, Type: ir.TInt64(), Span: s,
				Inits: []ir.LetBinding{
					{Name: "i", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), s), Mutable: true, Span: s},
					{Name: "acc", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), s), Mutable: true, Span: s},
				},
				Body: &ir.Expr{
					Kind: ir.ExprIf, Type: ir.TInt64(), Span: s,
					Cond: &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpGe, Left: ir.EVar("i", ir.TInt64(), s), Right: ir.EInt(5, ir.TInt64(), s), Type: ir.TBool(), Span: s},
					Then: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("acc", ir.TInt64(), s), Type: ir.TInt64(), Span: s},
					Else: &ir.Expr{
						Kind: ir.ExprContinue, Type: ir.TInt64(), Span: s,
						Args: []*ir.Expr{
							{Kind: ir.ExprBinary, BinOp: ir.OpAdd, Left: ir.EVar("i", ir.TInt64(), s), Right: ir.EInt(1, ir.TInt64(), s), Type: ir.TInt64(), Span: s},
							{Kind: ir.ExprBinary, BinOp: ir.OpAdd, Left: ir.EVar("acc", ir.TInt64(), s), Right: ir.EVar("i", ir.TInt64(), s), Type: ir.TInt64(), Span: s},
						},
					},
				},
			},
		},
	}

	out, err := emitwasm.Emit(p, emitwasm.Options{})
	if err != nil {
		t.Fatalf("emitwasm.Emit(abi_ops) failed: %v", err)
	}
	resRep, err := eval.EvalFunc(p, "repeat_sum", nil, nil)
	if err != nil {
		t.Fatalf("eval repeat_sum: %v", err)
	}

	driver := fmt.Sprintf(`
function expectTrap(code, fn, label) {
  let hit = false;
  try { fn(); } catch (e) { hit = true; }
  if (!hit || E.fari_last_error.value !== code) {
    throw new Error(label + ": expected err=" + code + ", hit=" + hit + " err=" + E.fari_last_error.value);
  }
}
if (E.f2() !== 99n || E.fari_last_error.value !== 0) throw new Error("f2 failed");
expectTrap(5, () => E.f1(), "call depth f1");
// Recover immediately via next exported call without manual reset:
if (E.f2() !== 99n || E.fari_last_error.value !== 0) throw new Error("f2 recovery failed");

// Alloc / OOM / Reset:
const p1 = E.fari_alloc(512);
const p2 = E.fari_alloc(512);
if (p2 <= p1) throw new Error("bump alloc failed");
expectTrap(6, () => E.fari_alloc(16), "oom");
E.fari_reset();
if (E.fari_last_error.value !== 0) throw new Error("reset did not clear last_error");
const p3 = E.fari_alloc(512);
if (p3 !== p1) throw new Error("reset did not rewind heap_ptr");

// String ops on distinct memory buffers:
E.fari_reset();
function allocStr(s) {
  const ptr = E.fari_alloc(4 + s.length);
  const dv = new DataView(E.memory.buffer, ptr);
  dv.setInt32(0, s.length, true);
  for (let i = 0; i < s.length; i++) dv.setUint8(4 + i, s.charCodeAt(i));
  return ptr;
}
const s1 = allocStr("hi!");
const s2 = allocStr("hi!");
const s3 = allocStr("bye");
if (E.str_ops(s1, s2) !== 3n) throw new Error("str_eq true failed");
if (E.str_ops(s1, s3) !== 0n) throw new Error("str_eq false failed");
if (E.str_at(s1, 1n) !== 105) throw new Error("str_at 1 failed");
if (E.str_at(s1, 9n) !== 255) throw new Error("str_at oob failed");

// Seq append:
const sq = E.fari_alloc(8 + 2 * 8);
const dv = new DataView(E.memory.buffer, sq);
dv.setInt32(0, 2, true); dv.setInt32(4, 2, true);
dv.setBigInt64(8, 10n, true); dv.setBigInt64(16, 20n, true);
if (E.seq_push_len(sq, 30n) !== 3n) throw new Error("seq_push_len failed");
if (dv.getInt32(0, true) !== 2) throw new Error("seq_append mutated original seq");

// Repeat:
if (E.repeat_sum() !== %dn) throw new Error("repeat_sum mismatch");
print("ok");
`, resRep.Value.IntVal)

	if got := runWasmJS(t, out.Wasm, driver); got != "ok" {
		t.Fatalf("gjs abi_ops = %q, want ok", got)
	}
}

func TestEmitWasmFailClosed(t *testing.T) {
	if _, err := emitwasm.Emit(nil, emitwasm.Options{}); err == nil {
		t.Fatal("expected error for nil program")
	}

	s := sp("bad.fari", 5, 1)
	cases := []struct {
		name string
		mk   func() *ir.Program
	}{
		{"effect_decl", func() *ir.Program {
			p := ir.NewProgram("bad_eff")
			p.Effects = []ir.EffectDecl{{
				Name: "net", Kind: ir.EffAwait, RequestType: ir.TInt64(), ResultType: ir.TInt64(),
				RequiredCapability: "net", MaxCalls: 1, MaxRequestBytes: 8, MaxResultBytes: 8, DeadlineMS: 100,
				Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: s,
			}}
			return p
		}},
		{"map_type", func() *ir.Program {
			p := ir.NewProgram("bad_map")
			p.Functions = []ir.FuncDecl{{
				Name: "f", Export: true,
				Params: []ir.ParamDecl{{Name: "m", Type: ir.TMap(ir.TUtf8(0, 8), ir.TInt64(), 4), Span: s}},
				Return: ir.TInt64(), Body: ir.EInt(0, ir.TInt64(), s), Span: s,
			}}
			return p
		}},
		{"set_type", func() *ir.Program {
			p := ir.NewProgram("bad_set")
			p.Functions = []ir.FuncDecl{{
				Name: "f", Export: true,
				Params: []ir.ParamDecl{{Name: "st", Type: ir.TSet(ir.TInt64(), 4), Span: s}},
				Return: ir.TInt64(), Body: ir.EInt(0, ir.TInt64(), s), Span: s,
			}}
			return p
		}},
		{"json_type", func() *ir.Program {
			p := ir.NewProgram("bad_json")
			p.Functions = []ir.FuncDecl{{
				Name: "f", Export: true,
				Params: []ir.ParamDecl{{Name: "j", Type: ir.TJsonValue(4, 16), Span: s}},
				Return: ir.TInt64(), Body: ir.EInt(0, ir.TInt64(), s), Span: s,
			}}
			return p
		}},
		{"reserved_export", func() *ir.Program {
			p := ir.NewProgram("bad_res")
			p.Functions = []ir.FuncDecl{{
				Name: "fari_alloc", Export: true, Return: ir.TInt64(), Body: ir.EInt(0, ir.TInt64(), s), Span: s,
			}}
			return p
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := emitwasm.Emit(tc.mk(), emitwasm.Options{})
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
				t.Fatalf("expected ErrTarget for %s, got %v", tc.name, err)
			}
		})
	}
}
