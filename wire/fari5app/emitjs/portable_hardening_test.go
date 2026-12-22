package emitjs_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func lookGJS(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("gjs"); err == nil {
		return p
	}
	if p, err := exec.LookPath("/usr/bin/gjs"); err == nil {
		return p
	}
	t.Fatal("gjs binary not found in PATH or /usr/bin/gjs")
	return ""
}

func runGJSPortable(t *testing.T, modBytes []byte, driverJS string) string {
	t.Helper()
	bin := lookGJS(t)
	dir := t.TempDir()
	modPath := filepath.Join(dir, "mod.mjs")
	drvPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(modPath, modBytes, 0o644); err != nil {
		t.Fatalf("write mod.mjs: %v", err)
	}
	fullDriver := "import * as M from './mod.mjs';\n" + driverJS + "\n"
	if err := os.WriteFile(drvPath, []byte(fullDriver), 0o644); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	cmd := exec.Command(bin, "-m", drvPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gjs -m failed (%v):\n%s\n--- driver ---\n%s", err, string(out), fullDriver)
	}
	return strings.TrimSpace(string(out))
}

func TestEmitJSFailClosedNoPlaceholdersExactSpans(t *testing.T) {
	spanBad := sp("fail_js.fari", 77, 13)
	cases := []struct {
		name string
		fn   ir.FuncDecl
		prog func(*ir.Program)
	}{
		{
			name: "float64_mod",
			fn: ir.FuncDecl{
				Name: "bad_fmod", Export: true, Return: ir.TFloat64(ir.DefaultFloat64Policy()),
				Body: ir.EBinary(ir.OpMod,
					&ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 5.5, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: spanBad},
					&ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 2.0, Type: ir.TFloat64(ir.DefaultFloat64Policy()), Span: spanBad},
					ir.TFloat64(ir.DefaultFloat64Policy()), spanBad),
				Span: sp("fail_js.fari", 1, 1),
			},
			prog: func(p *ir.Program) { p.Profile.AllowFloat64 = true },
		},
		{
			name: "unsupported_cast_bool_to_int64",
			fn: ir.FuncDecl{
				Name: "bad_cast", Export: true, Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprCast, Value: ir.EBool(true, spanBad), Type: ir.TInt64(), Span: spanBad,
				},
				Span: sp("fail_js.fari", 1, 1),
			},
		},
		{
			name: "fold_non_collection",
			fn: ir.FuncDecl{
				Name: "bad_fold", Export: true, Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprFold, Target: ir.EInt(1, ir.TInt64(), spanBad),
					Init: ir.EInt(0, ir.TInt64(), spanBad), ElemVar: "x", AccVar: "a",
					Step: ir.EVar("a", ir.TInt64(), spanBad), MaxSteps: 4, Type: ir.TInt64(), Span: spanBad,
				},
				Span: sp("fail_js.fari", 1, 1),
			},
		},
		{
			name: "unknown_string_op",
			fn: ir.FuncDecl{
				Name: "bad_strop", Export: true, Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprStringOp, StringOp: ir.StringOp("nonexistent_str"),
					Target: ir.EStr("hi", 8, spanBad), Type: ir.TInt64(), Span: spanBad,
				},
				Span: sp("fail_js.fari", 1, 1),
			},
		},
		{
			name: "unsupported_effect_perform",
			fn: ir.FuncDecl{
				Name: "bad_perf", Export: true, Return: ir.TInt64(), Effects: ir.NewEffectRow("external"),
				Body: &ir.Expr{Kind: ir.ExprPerform, Effect: "net", Args: []*ir.Expr{ir.EInt(1, ir.TInt64(), spanBad)}, Type: ir.TInt64(), Span: spanBad},
				Span: sp("fail_js.fari", 1, 1),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("neg_" + tc.name)
			if tc.prog != nil {
				tc.prog(p)
			}
			p.Functions = []ir.FuncDecl{tc.fn}
			out, err := emitjs.EmitDefault(p)
			if err == nil || len(out.JS) > 0 {
				t.Fatalf("expected EmitDefault to fail closed with no emitted JS for %s, err=%v len=%d", tc.name, err, len(out.JS))
			}
			rep, admDiags := caps.Admit(p, caps.TargetJSESM)
			if rep.Admitted || !admDiags.HasErrors() {
				t.Fatalf("expected caps.Admit to reject %s, got %v", tc.name, admDiags)
			}
			hasSpan := false
			for _, d := range out.Diagnostics {
				if d.Span == spanBad {
					hasSpan = true
					break
				}
			}
			if !hasSpan {
				t.Fatalf("expected diagnostic at exact span %s for %s, got %v", spanBad, tc.name, out.Diagnostics)
			}
		})
	}
}

func TestEmitJSNumericBoundsRoundingCastsAndTimeParityGJS(t *testing.T) {
	s := sp("num_parity.fari", 1, 1)
	p := ir.NewProgram("num_parity")
	p.Profile.AllowFloat64 = true
	fltAllow := ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}
	fltReject := ir.DefaultFloat64Policy()
	fltAllowT := ir.TFloat64(fltAllow)
	fltRejectT := ir.TFloat64(fltReject)
	fixP0T := ir.TFixed(2, 0, ir.RoundHalfEven)
	fixP2T := ir.TFixed(2, 4, ir.RoundHalfUp)
	errT := ir.TUtf8(0, 64)

	p.Functions = []ir.FuncDecl{
		{
			Name: "exact_div", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: s}, {Name: "b", Type: ir.TInt64(), Span: s}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBinary, BinOp: ir.OpDiv, Overflow: ir.OverflowExact,
				Left: ir.EVar("a", ir.TInt64(), s), Right: ir.EVar("b", ir.TInt64(), s), Type: ir.TInt64(), Span: s,
			},
			Span: s,
		},
		{
			Name: "fixed_exact_mul", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fixP0T, Span: s}, {Name: "b", Type: fixP0T, Span: s}},
			Return: fixP0T,
			Body: &ir.Expr{
				Kind: ir.ExprBinary, BinOp: ir.OpMul, Overflow: ir.OverflowExact, Rounding: ir.RoundHalfEven,
				Left: ir.EVar("a", fixP0T, s), Right: ir.EVar("b", fixP0T, s), Type: fixP0T, Span: s,
			},
			Span: s,
		},
		{
			Name: "cast_float_rounds", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: fltRejectT, Span: s}},
			Return: ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64(), ir.TInt64(), ir.TResult(ir.TInt8(), errT), fixP2T),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprCast, Value: ir.EVar("x", fltRejectT, s), Rounding: ir.RoundHalfEven, Type: ir.TInt64(), Span: s},
					{Kind: ir.ExprCast, Value: ir.EVar("x", fltRejectT, s), Rounding: ir.RoundHalfUp, Type: ir.TInt64(), Span: s},
					{Kind: ir.ExprCast, Value: ir.EVar("x", fltRejectT, s), Rounding: ir.RoundFloor, Type: ir.TInt64(), Span: s},
					{Kind: ir.ExprCast, Value: ir.EVar("x", fltRejectT, s), Rounding: ir.RoundCeil, Type: ir.TInt64(), Span: s},
					{Kind: ir.ExprCast, Value: ir.EVar("x", fltRejectT, s), Overflow: ir.OverflowExact, Type: ir.TResult(ir.TInt8(), errT), Span: s},
					{Kind: ir.ExprCast, Value: ir.EVar("x", fltRejectT, s), Rounding: ir.RoundHalfUp, Overflow: ir.OverflowSaturating, Type: fixP2T, Span: s},
				},
				Type: ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64(), ir.TInt64(), ir.TResult(ir.TInt8(), errT), fixP2T), Span: s,
			},
			Span: s,
		},
		{
			Name: "float_div_allow", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fltAllowT, Span: s}, {Name: "b", Type: fltAllowT, Span: s}},
			Return: fltAllowT,
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", fltAllowT, s), ir.EVar("b", fltAllowT, s), fltAllowT, s),
			Span:   s,
		},
		{
			Name: "time_math", Export: true,
			Params: []ir.ParamDecl{
				{Name: "t1", Type: ir.TTimestamp(ir.TimeMS), Span: s},
				{Name: "t2", Type: ir.TTimestamp(ir.TimeMS), Span: s},
				{Name: "d", Type: ir.TDuration(ir.TimeS), Span: s},
			},
			Return: ir.TTuple(ir.TDuration(ir.TimeMS), ir.TInt64(), ir.TInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprTimeOp, TimeOp: ir.TimeSub, Target: ir.EVar("t1", ir.TTimestamp(ir.TimeMS), s), Args: []*ir.Expr{ir.EVar("t2", ir.TTimestamp(ir.TimeMS), s)}, Type: ir.TDuration(ir.TimeMS), Span: s},
					{Kind: ir.ExprTimeOp, TimeOp: ir.TimeOp(ir.DurationDiv), Target: ir.EVar("d", ir.TDuration(ir.TimeS), s), Args: []*ir.Expr{{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 3, TimeUnit: ir.TimeS, Type: ir.TDuration(ir.TimeS), Span: s}}, Type: ir.TInt64(), Span: s},
					{Kind: ir.ExprTimeOp, TimeOp: ir.DurationToUnit, TimeUnit: ir.TimeMS, Target: ir.EVar("d", ir.TDuration(ir.TimeS), s), Type: ir.TInt64(), Span: s},
				},
				Type: ir.TTuple(ir.TDuration(ir.TimeMS), ir.TInt64(), ir.TInt64()), Span: s,
			},
			Span: s,
		},
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}

	// Cross-check cast_float_rounds and time_math directly against eval.EvalFunc.
	evalRes, err := eval.EvalFunc(p, "cast_float_rounds", []eval.Value{eval.Float64Val(-2.5, fltReject)}, nil)
	if err != nil {
		t.Fatalf("eval cast_float_rounds failed: %v", err)
	}
	evalTime, err := eval.EvalFunc(p, "time_math", []eval.Value{
		eval.TimestampVal(5000, ir.TimeMS),
		eval.TimestampVal(1500, ir.TimeMS),
		eval.DurationVal(10, ir.TimeS),
	}, nil)
	if err != nil {
		t.Fatalf("eval time_math failed: %v", err)
	}

	driver := `
const exOk = M.exact_div(10n, 2n);
let exErr = false;
try { M.exact_div(7n, 2n); } catch (e) { exErr = (e.code === "F5-ARITH-OVERFLOW"); }

const fxOk = M.fixed_exact_mul({ kind: "fixed", value: 150n, scale: 2, precision: 0 }, { kind: "fixed", value: 200n, scale: 2, precision: 0 });
let fxErr = false;
try { M.fixed_exact_mul({ kind: "fixed", value: 101n, scale: 2, precision: 0 }, { kind: "fixed", value: 5n, scale: 2, precision: 0 }); } catch (e) { fxErr = (e.code === "F5-ARITH-OVERFLOW"); }

const pos25 = M.cast_float_rounds(2.5);
const neg25 = M.cast_float_rounds(-2.5);
const bigF = M.cast_float_rounds(999.0);
const infPos = M.float_div_allow(1.0, 0.0);
const nanVal = M.float_div_allow(0.0, 0.0);
const tm = M.time_math({ kind: "timestamp", value: 5000n, unit: "ms" }, { kind: "timestamp", value: 1500n, unit: "ms" }, { kind: "duration", value: 10n, unit: "s" });

print(JSON.stringify({
  exOk: exOk.toString(),
  exErr,
  fxOk: fxOk.value.toString(),
  fxErr,
  pos25: [pos25[0].toString(), pos25[1].toString(), pos25[2].toString(), pos25[3].toString(), pos25[4].ok, pos25[5].value.toString()],
  neg25: [neg25[0].toString(), neg25[1].toString(), neg25[2].toString(), neg25[3].toString(), neg25[4].ok, neg25[5].value.toString()],
  bigSat: bigF[5].value.toString(),
  bigErr: bigF[4].ok,
  infPos: infPos === Infinity,
  nanVal: Number.isNaN(nanVal),
  tm: [tm[0].value.toString(), tm[1].toString(), tm[2].toString()],
}));
`
	raw := runGJSPortable(t, out.JS, driver)
	var got struct {
		ExOk   string   `json:"exOk"`
		ExErr  bool     `json:"exErr"`
		FxOk   string   `json:"fxOk"`
		FxErr  bool     `json:"fxErr"`
		Pos25  []any    `json:"pos25"`
		Neg25  []any    `json:"neg25"`
		BigSat string   `json:"bigSat"`
		BigErr bool     `json:"bigErr"`
		InfPos bool     `json:"infPos"`
		NanVal bool     `json:"nanVal"`
		Tm     []string `json:"tm"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.ExOk != "5" || !got.ExErr || got.FxOk != "300" || !got.FxErr || !got.InfPos || !got.NanVal {
		t.Fatalf("unexpected exact/float results: %+v", got)
	}
	// Check eval -2.5 parity
	if evalRes.Value.Elems[0].IntVal != -2 || evalRes.Value.Elems[1].IntVal != -3 ||
		evalRes.Value.Elems[2].IntVal != -3 || evalRes.Value.Elems[3].IntVal != -2 {
		t.Fatalf("unexpected eval rounding: %+v", evalRes.Value.Elems)
	}
	if got.Pos25[0] != "2" || got.Pos25[1] != "3" || got.Pos25[2] != "2" || got.Pos25[3] != "3" || got.Pos25[4] != false || got.Pos25[5] != "250" {
		t.Fatalf("unexpected 2.5 cast rounding: %+v", got.Pos25)
	}
	if got.Neg25[0] != "-2" || got.Neg25[1] != "-3" || got.Neg25[2] != "-3" || got.Neg25[3] != "-2" || got.Neg25[4] != false || got.Neg25[5] != "-250" {
		t.Fatalf("unexpected -2.5 cast rounding: %+v", got.Neg25)
	}
	if got.BigSat != "9999" || got.BigErr {
		t.Fatalf("unexpected saturating/overflow cast: sat=%s ok=%v", got.BigSat, got.BigErr)
	}
	if evalTime.Value.Elems[0].IntVal != 3500 || evalTime.Value.Elems[1].IntVal != 3 || evalTime.Value.Elems[2].IntVal != 10000 {
		t.Fatalf("unexpected eval time_math: %+v", evalTime.Value.Elems)
	}
	if got.Tm[0] != "3500" || got.Tm[1] != "3" || got.Tm[2] != "10000" {
		t.Fatalf("unexpected JS time_math: %+v", got.Tm)
	}
}

func TestEmitJSLarge64BitJsonStrictMalformedSuffixFoldAndUnicodeGJS(t *testing.T) {
	s := sp("json_suffix_unicode.fari", 1, 1)
	p := ir.NewProgram("json_suffix_unicode")
	errT := ir.TUtf8(0, 64)
	recT := ir.TRecord("",
		ir.FieldDecl{Name: "id64", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "u64", Type: ir.TUInt64(), Span: s},
		ir.FieldDecl{Name: "label", Type: ir.TUtf8(0, 32), Span: s},
	)
	sampleT := ir.TRecord("",
		ir.FieldDecl{Name: "stop", Type: ir.TBool(), Span: s},
		ir.FieldDecl{Name: "code", Type: ir.TInt8(), Span: s},
		ir.FieldDecl{Name: "note", Type: ir.TUtf8(0, 16), Span: s},
	)
	p.Types = []ir.TypeDecl{
		{Name: "BigIDs", Export: true, Body: recT, Span: s},
		{Name: "SuffixItem", Export: true, Body: sampleT, Span: s},
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "decode_big_ids", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 512), Span: s}},
			Return: ir.TResult(ir.TNamed("BigIDs"), errT),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Value: ir.EVar("raw", ir.TUtf8(0, 512), s),
				Type:  ir.TResult(ir.TNamed("BigIDs"), errT), Span: s,
			},
			Span: s,
		},
		{
			Name: "json_num_lit_and_presence", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 512), Span: s}, {Name: "x", Type: ir.TInt64(), Span: s}},
			Return: ir.TResult(ir.TTuple(ir.TUtf8(0, 256), ir.TInt64()), errT),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "jv", Type: ir.TJsonValue(4, 16),
						Value: &ir.Expr{
							Kind:  ir.ExprPropagate,
							Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("raw", ir.TUtf8(0, 512), s), Type: ir.TResult(ir.TJsonValue(4, 16), errT), Span: s},
							Type:  ir.TJsonValue(4, 16), Span: s,
						}, Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "lit", Type: ir.TJsonValue(4, 16),
						Value: &ir.Expr{
							Kind: ir.ExprJsonLit, JsonKind: ir.JsonObject,
							Fields: []ir.FieldInit{
								{Name: "from_arg", Value: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNumber, Value: ir.EVar("x", ir.TInt64(), s), Type: ir.TJsonValue(2, 4), Span: s}, Span: s},
								{Name: "parsed", Value: ir.EVar("jv", ir.TJsonValue(4, 16), s), Span: s},
							}, Type: ir.TJsonValue(4, 16), Span: s,
						}, Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "enc", Type: ir.TUtf8(0, 256),
						Value: &ir.Expr{
							Kind:  ir.ExprPropagate,
							Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: ir.EVar("lit", ir.TJsonValue(4, 16), s), Type: ir.TResult(ir.TUtf8(0, 256), errT), Span: s},
							Type:  ir.TUtf8(0, 256), Span: s,
						}, Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "pr", Type: ir.TJsonPresence(ir.TInt64()),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("jv", ir.TJsonValue(4, 16), s), Field: "id", Type: ir.TJsonPresence(ir.TInt64()), Span: s}, Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprResultOk,
					Value: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{
							ir.EVar("enc", ir.TUtf8(0, 256), s),
							{
								Kind: ir.ExprMatch, Target: ir.EVar("pr", ir.TJsonPresence(ir.TInt64()), s),
								Arms: []ir.MatchArm{
									{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, Name: "value", JsonState: ir.JsonNumber, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v", Span: s}}, Span: s}, Body: ir.EVar("v", ir.TInt64(), s), Span: s},
									{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: ir.EInt(0, ir.TInt64(), s), Span: s},
								}, Type: ir.TInt64(), Span: s,
							},
						}, Type: ir.TTuple(ir.TUtf8(0, 256), ir.TInt64()), Span: s,
					}, Type: ir.TResult(ir.TTuple(ir.TUtf8(0, 256), ir.TInt64()), errT), Span: s,
				}, Span: s,
			}, Span: s,
		},
		{
			Name: "early_exit_fold", Export: true,
			Params: []ir.ParamDecl{{Name: "items", Type: ir.TSeq(ir.TNamed("SuffixItem"), 0, 8), Span: s}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprFold, ElemVar: "it", AccVar: "acc", MaxSteps: 8,
				Target: ir.EVar("items", ir.TSeq(ir.TNamed("SuffixItem"), 0, 8), s),
				Init:   ir.EInt(0, ir.TInt64(), s),
				Step: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("it", ir.TNamed("SuffixItem"), s), Field: "stop", Type: ir.TBool(), Span: s},
					Then: &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EVar("acc", ir.TInt64(), s), Type: ir.TNever(), Span: s},
					Else: ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TInt64(), s), ir.EInt(1, ir.TInt64(), s), ir.TInt64(), s),
					Type: ir.TInt64(), Span: s,
				}, Type: ir.TInt64(), Span: s,
			}, Span: s,
		},
		{
			Name: "fold_map_set_pq", Export: true,
			Params: []ir.ParamDecl{
				{Name: "m", Type: ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 4), Span: s},
				{Name: "st", Type: ir.TSet(ir.TInt64(), 4), Span: s},
				{Name: "pq", Type: ir.TPQueue(ir.TInt64(), ir.TUInt32(), ir.OrderDesc, 4), Span: s},
			},
			Return: ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{
						Kind: ir.ExprFold, ElemVar: "kv", AccVar: "acc", MaxSteps: 4,
						Target: ir.EVar("m", ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 4), s),
						Init:   ir.EInt(0, ir.TInt64(), s),
						Step:   ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TInt64(), s), &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("kv", ir.TTuple(ir.TUtf8(0, 16), ir.TInt64()), s), Index: 1, Type: ir.TInt64(), Span: s}, ir.TInt64(), s),
						Type:   ir.TInt64(), Span: s,
					},
					{
						Kind: ir.ExprFold, ElemVar: "x", AccVar: "acc", MaxSteps: 4,
						Target: ir.EVar("st", ir.TSet(ir.TInt64(), 4), s),
						Init:   ir.EInt(0, ir.TInt64(), s),
						Step:   ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TInt64(), s), ir.EVar("x", ir.TInt64(), s), ir.TInt64(), s),
						Type:   ir.TInt64(), Span: s,
					},
					{
						Kind: ir.ExprFold, ElemVar: "x", AccVar: "acc", MaxSteps: 4,
						Target: ir.EVar("pq", ir.TPQueue(ir.TInt64(), ir.TUInt32(), ir.OrderDesc, 4), s),
						Init:   ir.EInt(0, ir.TInt64(), s),
						Step:   ir.EBinary(ir.OpAdd, ir.EBinary(ir.OpMul, ir.EVar("acc", ir.TInt64(), s), ir.EInt(10, ir.TInt64(), s), ir.TInt64(), s), ir.EVar("x", ir.TInt64(), s), ir.TInt64(), s),
						Type:   ir.TInt64(), Span: s,
					},
				},
				Type: ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64()), Span: s,
			},
			Span: s,
		},
		{
			Name: "unicode_slices_and_regex", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 64), Span: s}},
			Return: ir.TTuple(ir.TUtf8(0, 64), ir.TUtf8(0, 64), ir.TUtf8(0, 4224)),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprStringOp, StringOp: ir.StrByteSlice, Target: ir.EVar("s", ir.TUtf8(0, 64), s), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), s), ir.EUInt(999, ir.TUInt64(), s)}, Type: ir.TUtf8(0, 64), Span: s},
					{Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice, Target: ir.EVar("s", ir.TUtf8(0, 64), s), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), s), ir.EUInt(999, ir.TUInt64(), s)}, Type: ir.TUtf8(0, 64), Span: s},
					{Kind: ir.ExprRegexOp, RegexOp: ir.RegexReplace, Pattern: `([a-z]+)-([0-9]+)`, MaxInputBytes: 64, MaxSteps: 128, Args: []*ir.Expr{ir.EStr("job-42", 64, s), ir.EStr("[$0|$1|$$]", 64, s)}, Type: ir.TUtf8(0, 4224), Span: s},
				},
				Type: ir.TTuple(ir.TUtf8(0, 64), ir.TUtf8(0, 64), ir.TUtf8(0, 4224)), Span: s,
			},
			Span: s,
		},
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}

	// Verify eval agrees on clamped unicode slice + regex $0/$1/$$ + PQueue desc fold order.
	evalUni, err := eval.EvalFunc(p, "unicode_slices_and_regex", []eval.Value{eval.StringVal("a🚀b")}, nil)
	if err != nil {
		t.Fatalf("eval unicode_slices_and_regex: %v", err)
	}

	driver := `
const bigOk = M.decode_big_ids('{"id64": 9007199254740993, "u64": 18446744073709551615, "label": "ok"}');
const bigMin = M.decode_big_ids('{"id64": -9223372036854775808, "u64": 0, "label": "min"}');
const badDup = M.decode_big_ids('{"id64": 1, "id64": 2, "u64": 1, "label": "dup"}');
const badTrail = M.decode_big_ids('{"id64": 1, "u64": 1, "label": "a"} trailing');
const badFloatForInt = M.decode_big_ids('{"id64": 1.0, "u64": 1, "label": "f"}');
const badDepth = M.json_num_lit_and_presence('[[[[[1]]]]]', 1n);

const jnum = M.json_num_lit_and_presence('{"id": 9223372036854775807}', 9007199254740993n);

let badSuffixErr = "";
try {
  M.early_exit_fold([
    { stop: true, code: 1, note: "early" },
    { stop: false, code: 200, note: "bad_int8_suffix" }
  ]);
} catch (e) { badSuffixErr = e.code; }

let badSurrErr = "";
try {
  M.early_exit_fold([
    { stop: true, code: 1, note: "ok" },
    { stop: false, code: 2, note: "bad" + String.fromCharCode(0xd800) }
  ]);
} catch (e) { badSurrErr = e.code; }

const fms = M.fold_map_set_pq(
  { kind: "map", entries: [["a", 10n], ["b", 25n]] },
  { kind: "set", items: [3n, 7n] },
  { kind: "pqueue", order: "desc", nextSeq: 2, items: [{ elem: 2n, prio: 9, seq: 1 }, { elem: 5n, prio: 1, seq: 0 }] }
);

const uni = M.unicode_slices_and_regex("a🚀b");

print(JSON.stringify({
  bigOkId: bigOk.ok ? bigOk.value.id64.toString() : "ERR",
  bigOkU64: bigOk.ok ? bigOk.value.u64.toString() : "ERR",
  bigMinId: bigMin.ok ? bigMin.value.id64.toString() : "ERR",
  badDupOk: badDup.ok,
  badTrailOk: badTrail.ok,
  badFloatForIntOk: badFloatForInt.ok,
  badDepthOk: badDepth.ok,
  jnumEnc: jnum.ok ? jnum.value[0] : "",
  jnumPres: jnum.ok ? jnum.value[1].toString() : "",
  badSuffixErr,
  badSurrErr,
  fms: [fms[0].toString(), fms[1].toString(), fms[2].toString()],
  uni,
}));
`
	raw := runGJSPortable(t, out.JS, driver)
	var got struct {
		BigOkId          string   `json:"bigOkId"`
		BigOkU64         string   `json:"bigOkU64"`
		BigMinId         string   `json:"bigMinId"`
		BadDupOk         bool     `json:"badDupOk"`
		BadTrailOk       bool     `json:"badTrailOk"`
		BadFloatForIntOk bool     `json:"badFloatForIntOk"`
		BadDepthOk       bool     `json:"badDepthOk"`
		JnumEnc          string   `json:"jnumEnc"`
		JnumPres         string   `json:"jnumPres"`
		BadSuffixErr     string   `json:"badSuffixErr"`
		BadSurrErr       string   `json:"badSurrErr"`
		Fms              []string `json:"fms"`
		Uni              []string `json:"uni"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.BigOkId != "9007199254740993" || got.BigOkU64 != "18446744073709551615" || got.BigMinId != "-9223372036854775808" {
		t.Fatalf("64-bit JSON precision lost: %+v", got)
	}
	if got.BadDupOk || got.BadTrailOk || got.BadFloatForIntOk || got.BadDepthOk {
		t.Fatalf("strict JSON parser failed to reject invalid JSON: %+v", got)
	}
	if got.JnumEnc != `{"from_arg":9007199254740993,"parsed":{"id":9223372036854775807}}` || got.JnumPres != "9223372036854775807" {
		t.Fatalf("64-bit JsonValue literal/presence mismatch: enc=%s pres=%s", got.JnumEnc, got.JnumPres)
	}
	if got.BadSuffixErr != "F5-ARITH-OVERFLOW" || got.BadSurrErr != "F5-UTF8" {
		t.Fatalf("expected early-exit suffix pre-validation errors, got suffix=%q surr=%q", got.BadSuffixErr, got.BadSurrErr)
	}
	if got.Fms[0] != "35" || got.Fms[1] != "10" || got.Fms[2] != "25" {
		t.Fatalf("unexpected non-Seq fold results: %+v", got.Fms)
	}
	if got.Uni[0] != evalUni.Value.Elems[0].StrVal || got.Uni[1] != evalUni.Value.Elems[1].StrVal || got.Uni[2] != evalUni.Value.Elems[2].StrVal {
		t.Fatalf("JS vs eval unicode/regex mismatch:\nJS:   %v\neval: %v", got.Uni, []string{evalUni.Value.Elems[0].StrVal, evalUni.Value.Elems[1].StrVal, evalUni.Value.Elems[2].StrVal})
	}
}

func TestGen6DivergingBlockInferExprParityGJS(t *testing.T) {
	s := sp("gen6_divblock.fari", 1, 1)
	p := ir.NewProgram("gen6_divblock")

	recDef := &ir.Type{
		Kind: ir.TypeRecord,
		Fields: []ir.FieldDecl{
			{Name: "id", JsonName: "item_id", Type: ir.TInt64(), Span: s},
			{Name: "opt", OmitIfMissing: true, Type: ir.TOption(ir.TUtf8(0, 32)), Span: s},
		},
	}
	p.Types = []ir.TypeDecl{{Name: "Gen6Rec", Body: recDef, Span: s}}

	resStr := ir.TResult(ir.TUtf8(0, 256), ir.TUnit())
	okEarly := &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EStr(`{"early":1}`, 256, s), Type: resStr, Span: s}
	okEarly2 := &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EStr(`{"early":2}`, 256, s), Type: resStr, Span: s}
	untypedRec := func() *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprRecord, TypeName: "Gen6Rec",
			Fields: []ir.FieldInit{
				{Name: "id", Value: ir.EInt(9007199254740993, ir.TInt64(), s)},
				{Name: "opt", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TUtf8(0, 32)), Span: s}},
			},
			Span: s,
		}
	}
	untypedBytes := func() *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBytes, BytesVal: []byte{0x0a, 0x0b}, Span: s}
	}
	divReturnBlock := &ir.Expr{
		Kind: ir.ExprBlock,
		Stmts: []*ir.Stmt{
			{Kind: ir.StmtReturn, Value: okEarly, Span: s},
		},
		Span: s,
	}
	divStmtIfBlock := &ir.Expr{
		Kind: ir.ExprBlock,
		Stmts: []*ir.Stmt{
			{
				Kind: ir.StmtIf,
				Cond: ir.EVar("c2", ir.TBool(), s),
				Then: []*ir.Stmt{{Kind: ir.StmtReturn, Value: okEarly, Span: s}},
				Else: []*ir.Stmt{{Kind: ir.StmtReturn, Value: okEarly2, Span: s}},
				Span: s,
			},
		},
		Span: s,
	}
	divStmtExprBlock := &ir.Expr{
		Kind: ir.ExprBlock,
		Stmts: []*ir.Stmt{
			{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprReturn, Value: okEarly, Span: s}, Span: s},
		},
		Span: s,
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "gen6_if_div_block", Export: true,
			Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: s}},
			Return: resStr,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EVar("flag", ir.TBool(), s),
					Then: divReturnBlock,
					Else: untypedRec(),
					Span: s,
				},
				Type: resStr, Span: s,
			},
			Span: s,
		},
		{
			Name: "gen6_if_div_stmt_if", Export: true,
			Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: s}, {Name: "c2", Type: ir.TBool(), Span: s}},
			Return: resStr,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EVar("flag", ir.TBool(), s),
					Then: divStmtIfBlock,
					Else: untypedRec(),
					Span: s,
				},
				Type: resStr, Span: s,
			},
			Span: s,
		},
		{
			Name: "gen6_match_div_block", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: s}},
			Return: resStr,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: &ir.Expr{
					Kind: ir.ExprMatch, Target: ir.EVar("n", ir.TInt64(), s),
					Arms: []ir.MatchArm{
						{Pattern: &ir.Pattern{Kind: ir.PatConst, Const: ir.EInt(0, ir.TInt64(), s), Span: s}, Body: divStmtExprBlock, Span: s},
						{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: untypedRec(), Span: s},
					},
					Span: s,
				},
				Type: resStr, Span: s,
			},
			Span: s,
		},
		{
			Name: "gen6_seq_div_block", Export: true,
			Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: s}},
			Return: resStr,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EVar("flag", ir.TBool(), s),
					Then: &ir.Expr{
						Kind: ir.ExprSeqLit, Capacity: 2,
						Args: []*ir.Expr{divReturnBlock, untypedBytes()},
						Span: s,
					},
					Else: &ir.Expr{
						Kind: ir.ExprSeqLit, Capacity: 2,
						Args: []*ir.Expr{untypedBytes()},
						Span: s,
					},
					Span: s,
				},
				Type: resStr, Span: s,
			},
			Span: s,
		},
	}

	if _, diags := ir.Verify(p); diags.HasErrors() {
		t.Fatalf("gen6 program failed verify: %v", diags)
	}

	checkEval := func(fn string, args ...eval.Value) string {
		r, err := eval.EvalFunc(p, fn, args, nil)
		if err != nil || !r.Value.IsOk {
			t.Fatalf("eval %s: %+v err=%v", fn, r, err)
		}
		return r.Value.Inner.StrVal
	}
	wants := map[string]string{
		"ifBlockFalse": checkEval("gen6_if_div_block", eval.BoolVal(false)),
		"ifBlockTrue":  checkEval("gen6_if_div_block", eval.BoolVal(true)),
		"stmtIfFalse":  checkEval("gen6_if_div_stmt_if", eval.BoolVal(false), eval.BoolVal(false)),
		"stmtIfT1":     checkEval("gen6_if_div_stmt_if", eval.BoolVal(true), eval.BoolVal(true)),
		"stmtIfT2":     checkEval("gen6_if_div_stmt_if", eval.BoolVal(true), eval.BoolVal(false)),
		"match0":       checkEval("gen6_match_div_block", eval.Int64Val(0)),
		"match1":       checkEval("gen6_match_div_block", eval.Int64Val(1)),
		"seqFalse":     checkEval("gen6_seq_div_block", eval.BoolVal(false)),
		"seqTrue":      checkEval("gen6_seq_div_block", eval.BoolVal(true)),
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runGJSPortable(t, out.JS, `
const unwrap = (r) => { if (!r.ok) throw "unexpected err: " + JSON.stringify(r.error); return r.value; };
print(JSON.stringify({
  ifBlockFalse: unwrap(M.gen6_if_div_block(false)),
  ifBlockTrue: unwrap(M.gen6_if_div_block(true)),
  stmtIfFalse: unwrap(M.gen6_if_div_stmt_if(false, false)),
  stmtIfT1: unwrap(M.gen6_if_div_stmt_if(true, true)),
  stmtIfT2: unwrap(M.gen6_if_div_stmt_if(true, false)),
  match0: unwrap(M.gen6_match_div_block(0n)),
  match1: unwrap(M.gen6_match_div_block(1n)),
  seqFalse: unwrap(M.gen6_seq_div_block(false)),
  seqTrue: unwrap(M.gen6_seq_div_block(true)),
}));
`)
	var got map[string]string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	for k, want := range wants {
		if got[k] != want {
			t.Fatalf("JS Gen6 mismatch on %s: got %q want %q", k, got[k], want)
		}
	}
}
