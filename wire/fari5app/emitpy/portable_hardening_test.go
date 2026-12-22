package emitpy_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func lookPy(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("python3"); err == nil {
		return p
	}
	if p, err := exec.LookPath("/usr/bin/python3"); err == nil {
		return p
	}
	t.Fatal("python3 binary not found in PATH or /usr/bin/python3")
	return ""
}

func runPyPortable(t *testing.T, pyBytes []byte, driverPy string) string {
	t.Helper()
	bin := lookPy(t)
	dir := t.TempDir()
	modPath := filepath.Join(dir, "fari_mod.py")
	drvPath := filepath.Join(dir, "driver.py")
	if err := os.WriteFile(modPath, pyBytes, 0o644); err != nil {
		t.Fatalf("write fari_mod.py: %v", err)
	}
	fullDriver := "import json, math\nimport fari_mod as M\n" + driverPy + "\n"
	if err := os.WriteFile(drvPath, []byte(fullDriver), 0o644); err != nil {
		t.Fatalf("write driver.py: %v", err)
	}
	cmd := exec.Command(bin, drvPath)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 failed (%v):\n%s\n--- driver ---\n%s", err, string(out), fullDriver)
	}
	return strings.TrimSpace(string(out))
}

func TestEmitPyFailClosedNoPlaceholdersExactSpans(t *testing.T) {
	spanBad := sp("fail_py.fari", 88, 9)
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
				Span: sp("fail_py.fari", 1, 1),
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
				Span: sp("fail_py.fari", 1, 1),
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
				Span: sp("fail_py.fari", 1, 1),
			},
		},
		{
			name: "unknown_time_op",
			fn: ir.FuncDecl{
				Name: "bad_time", Export: true, Return: ir.TInt64(),
				Body: &ir.Expr{
					Kind: ir.ExprTimeOp, TimeOp: ir.TimeOp("bogus_time"),
					Target: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstDuration, IntVal: 1, TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: spanBad},
					Type:   ir.TInt64(), Span: spanBad,
				},
				Span: sp("fail_py.fari", 1, 1),
			},
		},
		{
			name: "unsupported_spawn_expr",
			fn: ir.FuncDecl{
				Name: "bad_spawn", Export: true, Return: ir.TInt64(),
				Body: &ir.Expr{Kind: ir.ExprSpawn, Actor: "worker", Init: ir.EInt(1, ir.TInt64(), spanBad), Type: ir.TInt64(), Span: spanBad},
				Span: sp("fail_py.fari", 1, 1),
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
			out, err := emitpy.EmitDefault(p)
			if err == nil || len(out.Py) > 0 {
				t.Fatalf("expected EmitDefault to fail closed with no emitted Py for %s, err=%v len=%d", tc.name, err, len(out.Py))
			}
			rep, admDiags := caps.Admit(p, caps.TargetPython)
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

func TestEmitPyBoolIntGuardsNumericRoundingAndFloatDivZeroPython(t *testing.T) {
	s := sp("py_num.fari", 1, 1)
	p := ir.NewProgram("py_num")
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
			Name: "inc_i8", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt8(), Span: s}},
			Return: ir.TInt8(),
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("x", ir.TInt8(), s), ir.EInt(1, ir.TInt8(), s), ir.TInt8(), s),
			Span:   s,
		},
		{
			Name: "exact_div", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: s}, {Name: "b", Type: ir.TInt64(), Span: s}},
			Return: ir.TInt64(),
			Body:   &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpDiv, Overflow: ir.OverflowExact, Left: ir.EVar("a", ir.TInt64(), s), Right: ir.EVar("b", ir.TInt64(), s), Type: ir.TInt64(), Span: s},
			Span:   s,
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
			}, Span: s,
		},
		{
			Name: "float_div_allow", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fltAllowT, Span: s}, {Name: "b", Type: fltAllowT, Span: s}},
			Return: fltAllowT,
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", fltAllowT, s), ir.EVar("b", fltAllowT, s), fltAllowT, s),
			Span:   s,
		},
		{
			Name: "float_div_reject", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fltRejectT, Span: s}, {Name: "b", Type: fltRejectT, Span: s}},
			Return: fltRejectT,
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", fltRejectT, s), ir.EVar("b", fltRejectT, s), fltRejectT, s),
			Span:   s,
		},
		{
			Name: "fixed_exact_mul", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fixP0T, Span: s}, {Name: "b", Type: fixP0T, Span: s}},
			Return: fixP0T,
			Body:   &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpMul, Overflow: ir.OverflowExact, Rounding: ir.RoundHalfEven, Left: ir.EVar("a", fixP0T, s), Right: ir.EVar("b", fixP0T, s), Type: fixP0T, Span: s},
			Span:   s,
		},
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	evalRes, err := eval.EvalFunc(p, "cast_float_rounds", []eval.Value{eval.Float64Val(2.5, fltReject)}, nil)
	if err != nil {
		t.Fatalf("eval cast_float_rounds failed: %v", err)
	}

	driver := `
bool_rejected = False
try:
    M.inc_i8(True)
except M.FariRuntimeError as e:
    bool_rejected = (e.code == "F5-TYPE")

ex_ok = M.exact_div(10, 2)
ex_err = False
try:
    M.exact_div(7, 2)
except M.FariRuntimeError as e:
    ex_err = (e.code == "F5-ARITH-OVERFLOW")

fx_ok = M.fixed_exact_mul(M.FariFixed(150, 2, 0), M.FariFixed(200, 2, 0)).value
fx_err = False
try:
    M.fixed_exact_mul(M.FariFixed(101, 2, 0), M.FariFixed(5, 2, 0))
except M.FariRuntimeError as e:
    fx_err = (e.code == "F5-ARITH-OVERFLOW")

pos25 = M.cast_float_rounds(2.5)
neg25 = M.cast_float_rounds(-2.5)
bigf = M.cast_float_rounds(999.0)
inf_pos = math.isinf(M.float_div_allow(1.0, 0.0))
nan_val = math.isnan(M.float_div_allow(0.0, 0.0))
div_zero_code = ""
try:
    M.float_div_reject(1.0, 0.0)
except M.FariRuntimeError as e:
    div_zero_code = e.code

print(json.dumps({
    "boolRejected": bool_rejected,
    "exOk": ex_ok,
    "exErr": ex_err,
    "fxOk": fx_ok,
    "fxErr": fx_err,
    "pos25": [pos25[0], pos25[1], pos25[2], pos25[3], pos25[4].ok, pos25[5].value],
    "neg25": [neg25[0], neg25[1], neg25[2], neg25[3], neg25[4].ok, neg25[5].value],
    "bigSat": bigf[5].value,
    "bigOk": bigf[4].ok,
    "infPos": inf_pos,
    "nanVal": nan_val,
    "divZeroCode": div_zero_code,
}))
`
	raw := runPyPortable(t, out.Py, driver)
	var got struct {
		BoolRejected bool   `json:"boolRejected"`
		ExOk         int64  `json:"exOk"`
		ExErr        bool   `json:"exErr"`
		FxOk         int64  `json:"fxOk"`
		FxErr        bool   `json:"fxErr"`
		Pos25        []any  `json:"pos25"`
		Neg25        []any  `json:"neg25"`
		BigSat       int64  `json:"bigSat"`
		BigOk        bool   `json:"bigOk"`
		InfPos       bool   `json:"infPos"`
		NanVal       bool   `json:"nanVal"`
		DivZeroCode  string `json:"divZeroCode"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if !got.BoolRejected || got.ExOk != 5 || !got.ExErr || got.FxOk != 300 || !got.FxErr || !got.InfPos || !got.NanVal || got.DivZeroCode != "F5-DIV-ZERO" {
		t.Fatalf("unexpected Python guard/arith results: %+v", got)
	}
	if int(got.Pos25[0].(float64)) != int(evalRes.Value.Elems[0].IntVal) ||
		int(got.Pos25[1].(float64)) != int(evalRes.Value.Elems[1].IntVal) ||
		int(got.Pos25[2].(float64)) != int(evalRes.Value.Elems[2].IntVal) ||
		int(got.Pos25[3].(float64)) != int(evalRes.Value.Elems[3].IntVal) ||
		got.Pos25[4] != false || int(got.Pos25[5].(float64)) != 250 {
		t.Fatalf("unexpected Python 2.5 cast vs eval: py=%+v eval=%+v", got.Pos25, evalRes.Value.Elems)
	}
	if int(got.Neg25[0].(float64)) != -2 || int(got.Neg25[1].(float64)) != -3 || int(got.Neg25[2].(float64)) != -3 || int(got.Neg25[3].(float64)) != -2 || got.Neg25[4] != false || int(got.Neg25[5].(float64)) != -250 {
		t.Fatalf("unexpected Python -2.5 cast: %+v", got.Neg25)
	}
	if got.BigSat != 9999 || got.BigOk {
		t.Fatalf("unexpected saturating/overflow cast: sat=%d ok=%v", got.BigSat, got.BigOk)
	}
}

func TestEmitPyStrictJsonSuffixFoldAndUnicodePython(t *testing.T) {
	s := sp("py_json_unicode.fari", 1, 1)
	p := ir.NewProgram("py_json_unicode")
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
				}, Type: ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64()), Span: s,
			}, Span: s,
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
				}, Type: ir.TTuple(ir.TUtf8(0, 64), ir.TUtf8(0, 64), ir.TUtf8(0, 4224)), Span: s,
			}, Span: s,
		},
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	evalUni, err := eval.EvalFunc(p, "unicode_slices_and_regex", []eval.Value{eval.StringVal("a🚀b")}, nil)
	if err != nil {
		t.Fatalf("eval unicode_slices_and_regex: %v", err)
	}

	driver := `
big_ok = M.decode_big_ids('{"id64": 9007199254740993, "u64": 18446744073709551615, "label": "ok"}')
bad_dup = M.decode_big_ids('{"id64": 1, "id64": 2, "u64": 1, "label": "dup"}')
bad_nan = M.decode_big_ids('{"id64": NaN, "u64": 1, "label": "n"}')
bad_float = M.decode_big_ids('{"id64": 1.0, "u64": 1, "label": "f"}')

suffix_err = ""
try:
    M.early_exit_fold([
        M.SuffixItem(stop=True, code=1, note="early"),
        M.SuffixItem(stop=False, code=True, note="bool_in_int8")
    ])
except M.FariRuntimeError as e:
    suffix_err = e.code

surr_err = ""
try:
    M.early_exit_fold([
        M.SuffixItem(stop=True, code=1, note="early"),
        M.SuffixItem(stop=False, code=2, note="bad\ud800")
    ])
except M.FariRuntimeError as e:
    surr_err = e.code

mp = M._fari_map_put(M._fari_map_new(4), "a", 10, 4, "plain", None)
mp = M._fari_map_put(mp, "b", 25, 4, "plain", None)
st = M._fari_set_add(M._fari_set_add(M._fari_set_new(4), 3, 4, "plain", None), 7, 4, "plain", None)
pq = M._fari_pqueue_push(M._fari_pqueue_push(M._fari_pqueue_new(4, "desc"), 5, 1, True, 4, "plain", None), 2, 9, True, 4, "plain", None)
fms = M.fold_map_set_pq(mp, st, pq)
uni = M.unicode_slices_and_regex("a🚀b")

print(json.dumps({
    "bigOkId": str(big_ok.value.id64) if big_ok.ok else "ERR",
    "bigOkU64": str(big_ok.value.u64) if big_ok.ok else "ERR",
    "badDupOk": bad_dup.ok,
    "badNanOk": bad_nan.ok,
    "badFloatOk": bad_float.ok,
    "suffixErr": suffix_err,
    "surrErr": surr_err,
    "fms": [fms[0], fms[1], fms[2]],
    "uni": list(uni),
}))
`
	raw := runPyPortable(t, out.Py, driver)
	var got struct {
		BigOkId    string   `json:"bigOkId"`
		BigOkU64   string   `json:"bigOkU64"`
		BadDupOk   bool     `json:"badDupOk"`
		BadNanOk   bool     `json:"badNanOk"`
		BadFloatOk bool     `json:"badFloatOk"`
		SuffixErr  string   `json:"suffixErr"`
		SurrErr    string   `json:"surrErr"`
		Fms        []int64  `json:"fms"`
		Uni        []string `json:"uni"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.BigOkId != "9007199254740993" || got.BigOkU64 != "18446744073709551615" || got.BadDupOk || got.BadNanOk || got.BadFloatOk {
		t.Fatalf("unexpected strict 64-bit JSON results: %+v", got)
	}
	if got.SuffixErr != "F5-TYPE" || got.SurrErr != "F5-UTF8" {
		t.Fatalf("expected pre-eval suffix/surrogate errors, got suffix=%q surr=%q", got.SuffixErr, got.SurrErr)
	}
	if got.Fms[0] != 35 || got.Fms[1] != 10 || got.Fms[2] != 25 {
		t.Fatalf("unexpected non-Seq fold results: %+v", got.Fms)
	}
	if got.Uni[0] != evalUni.Value.Elems[0].StrVal || got.Uni[1] != evalUni.Value.Elems[1].StrVal || got.Uni[2] != evalUni.Value.Elems[2].StrVal {
		t.Fatalf("Python vs eval unicode/regex mismatch:\nPy:   %v\neval: %v", got.Uni, []string{evalUni.Value.Elems[0].StrVal, evalUni.Value.Elems[1].StrVal, evalUni.Value.Elems[2].StrVal})
	}
}

func TestGen6DivergingBlockInferExprParityPython(t *testing.T) {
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

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runPyPortable(t, out.Py, `
def unwrap(r):
    if not r.ok:
        raise RuntimeError(f"unexpected err: {r}")
    return r.value
print(json.dumps({
    "ifBlockFalse": unwrap(M.gen6_if_div_block(False)),
    "ifBlockTrue": unwrap(M.gen6_if_div_block(True)),
    "stmtIfFalse": unwrap(M.gen6_if_div_stmt_if(False, False)),
    "stmtIfT1": unwrap(M.gen6_if_div_stmt_if(True, True)),
    "stmtIfT2": unwrap(M.gen6_if_div_stmt_if(True, False)),
    "match0": unwrap(M.gen6_match_div_block(0)),
    "match1": unwrap(M.gen6_match_div_block(1)),
    "seqFalse": unwrap(M.gen6_seq_div_block(False)),
    "seqTrue": unwrap(M.gen6_seq_div_block(True)),
}))
`)
	var got map[string]string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	for k, want := range wants {
		if got[k] != want {
			t.Fatalf("Python Gen6 mismatch on %s: got %q want %q", k, got[k], want)
		}
	}
}
