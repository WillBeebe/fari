package emitpy_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestGen2FloatDivSignNaNCompareAndConstProfileParityPython(t *testing.T) {
	s := sp("gen2_py_float.fari", 1, 1)
	p := ir.NewProgram("gen2_py_float")
	p.Profile.AllowFloat64 = true
	p.Profile.Float64 = ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}

	fAllowInfRej := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfReject, Rounding: ir.RoundHalfEven})
	fDefRej := ir.TFloat64(ir.DefaultFloat64Policy())
	fAllowAll := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven})
	fCanon := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven})

	p.Functions = []ir.FuncDecl{
		{
			Name: "div_nan_allow_inf_reject", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fAllowInfRej, Span: s}, {Name: "b", Type: fAllowInfRej, Span: s}},
			Return: fAllowInfRej,
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", fAllowInfRej, s), ir.EVar("b", fAllowInfRej, s), fAllowInfRej, s),
			Span:   s,
		},
		{
			Name: "div_default_reject", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fDefRej, Span: s}, {Name: "b", Type: fDefRej, Span: s}},
			Return: fDefRej,
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", fDefRej, s), ir.EVar("b", fDefRej, s), fDefRej, s),
			Span:   s,
		},
		{
			Name: "div_allow_all", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fAllowAll, Span: s}, {Name: "b", Type: fAllowAll, Span: s}},
			Return: fAllowAll,
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", fAllowAll, s), ir.EVar("b", fAllowAll, s), fAllowAll, s),
			Span:   s,
		},
		{
			Name: "const_inherits_profile", Export: true,
			Return: ir.TTuple(fAllowAll, fAllowAll, fAllowAll),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: math.NaN(), Span: s},
					{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: math.Inf(1), Span: s},
					{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: math.Copysign(0, -1), Span: s},
				},
				Type: ir.TTuple(fAllowAll, fAllowAll, fAllowAll), Span: s,
			},
			Span: s,
		},
		{
			Name: "nan_cmp_canonical", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: fCanon, Span: s}, {Name: "y", Type: fCanon, Span: s}},
			Return: ir.TTuple(ir.TBool(), ir.TBool(), ir.TBool(), ir.TBool()),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					ir.EBinary(ir.OpGt, ir.EVar("x", fCanon, s), ir.EVar("y", fCanon, s), ir.TBool(), s),
					ir.EBinary(ir.OpLt, ir.EVar("x", fCanon, s), ir.EVar("y", fCanon, s), ir.TBool(), s),
					ir.EBinary(ir.OpEq, ir.EVar("x", fCanon, s), ir.EVar("y", fCanon, s), ir.TBool(), s),
					ir.EBinary(ir.OpEq, ir.EVar("x", fCanon, s), ir.EVar("x", fCanon, s), ir.TBool(), s),
				},
				Type: ir.TTuple(ir.TBool(), ir.TBool(), ir.TBool(), ir.TBool()), Span: s,
			},
			Span: s,
		},
	}

	evNegInf, err := eval.EvalFunc(p, "div_allow_all", []eval.Value{
		eval.Float64Val(1.0, *fAllowAll.Float), eval.Float64Val(math.Copysign(0, -1), *fAllowAll.Float),
	}, nil)
	if err != nil || !math.IsInf(evNegInf.Value.FloatVal, -1) {
		t.Fatalf("expected eval 1.0/(-0.0) == -Inf, got %+v err=%v", evNegInf, err)
	}
	evCmpCanon, err := eval.EvalFunc(p, "nan_cmp_canonical", []eval.Value{
		eval.Float64Val(math.NaN(), *fCanon.Float), eval.Float64Val(1.0, *fCanon.Float),
	}, nil)
	if err != nil {
		t.Fatalf("eval nan_cmp_canonical: %v", err)
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runPyPortable(t, out.Py, `
c00 = ""
try:
    M.div_nan_allow_inf_reject(0.0, 0.0)
except M.FariRuntimeError as e:
    c00 = e.code
c10 = ""
try:
    M.div_default_reject(1.0, 0.0)
except M.FariRuntimeError as e:
    c10 = e.code
neg_inf = M.div_allow_all(1.0, float("-0.0"))
pos_inf = M.div_allow_all(-1.0, float("-0.0"))
ci = M.const_inherits_profile()
ci_neg_inf = M.div_allow_all(1.0, ci[2])
cmp_canon = list(M.nan_cmp_canonical(float("nan"), 1.0))
print(json.dumps({
    "c00": c00, "c10": c10,
    "negInf": math.isinf(neg_inf) and neg_inf < 0,
    "posInf": math.isinf(pos_inf) and pos_inf > 0,
    "ci": [math.isnan(ci[0]), math.isinf(ci[1]) and ci[1] > 0, math.isinf(ci_neg_inf) and ci_neg_inf < 0],
    "cmpCanon": cmp_canon,
}))
`)
	var got struct {
		C00      string `json:"c00"`
		C10      string `json:"c10"`
		NegInf   bool   `json:"negInf"`
		PosInf   bool   `json:"posInf"`
		CI       []bool `json:"ci"`
		CmpCanon []bool `json:"cmpCanon"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.C00 != "F5-DIV-ZERO" || got.C10 != "F5-DIV-ZERO" || !got.NegInf || !got.PosInf || !got.CI[0] || !got.CI[1] || !got.CI[2] {
		t.Fatalf("Python float div/const parity mismatch: %+v", got)
	}
	for i, el := range evCmpCanon.Value.Elems {
		if got.CmpCanon[i] != el.BoolVal {
			t.Fatalf("nan_cmp_canonical[%d]: Py=%v eval=%v", i, got.CmpCanon[i], el.BoolVal)
		}
	}

	// Verify runtime _fari_float_rel under NaN=allow matches eval/arith.go:309-314 & eval/value.go:897-900.
	nanV := eval.Float64Val(math.NaN(), *fAllowAll.Float)
	oneV := eval.Float64Val(1.0, *fAllowAll.Float)
	eqNanOne, err := eval.EqualValue(nanV, oneV)
	if err != nil || eqNanOne {
		t.Fatalf("expected eval.EqualValue(NaN, 1.0) == false, got %v err=%v", eqNanOne, err)
	}
	eqNanNan, err := eval.EqualValue(nanV, nanV)
	if err != nil || eqNanNan {
		t.Fatalf("expected eval.EqualValue(NaN, NaN) == false, got %v err=%v", eqNanNan, err)
	}
	wantAllow := []bool{false, false, false, false, eqNanOne, !eqNanOne, eqNanNan, !eqNanNan}
	allowRaw := runPyPortable(t, out.Py, `
print(json.dumps([
    M._fari_float_rel(">", float("nan"), 1.0, "allow"),
    M._fari_float_rel("<", float("nan"), 1.0, "allow"),
    M._fari_float_rel(">=", float("nan"), 1.0, "allow"),
    M._fari_float_rel("<=", float("nan"), 1.0, "allow"),
    M._fari_float_rel("==", float("nan"), 1.0, "allow"),
    M._fari_float_rel("!=", float("nan"), 1.0, "allow"),
    M._fari_float_rel("==", float("nan"), float("nan"), "allow"),
    M._fari_float_rel("!=", float("nan"), float("nan"), "allow"),
]))
`)
	var gotAllow []bool
	if err := json.Unmarshal([]byte(allowRaw), &gotAllow); err != nil {
		t.Fatalf("unmarshal allow (%s): %v", allowRaw, err)
	}
	for i, want := range wantAllow {
		if gotAllow[i] != want {
			t.Fatalf("_fari_float_rel allow[%d]: Py=%v want=%v", i, gotAllow[i], want)
		}
	}
}

func TestGen2RegexSplitHexAndFailClosedPatternParityPython(t *testing.T) {
	s := sp("gen2_py_re_split.fari", 1, 1)
	p := ir.NewProgram("gen2_py_re_split")
	errT := ir.TUtf8(0, 64)
	capSeqT := ir.TSeq(ir.TUtf8(0, 64), 0, 4)
	smallCapResT := ir.TResult(ir.TSeq(ir.TUtf8(0, 3), 0, 4), errT)
	splitResT := ir.TResult(ir.TSeq(ir.TUtf8(0, 4), 0, 2), errT)

	p.Functions = []ir.FuncDecl{
		{
			Name: "cap_email", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 64), Span: s}},
			Return: ir.TOption(capSeqT),
			Body: &ir.Expr{
				Kind: ir.ExprRegexOp, RegexOp: ir.RegexCapture, Pattern: `^(\w+)@(\w+)$`,
				MaxInputBytes: 64, MaxSteps: 128, Args: []*ir.Expr{ir.EVar("s", ir.TUtf8(0, 64), s)},
				Type: ir.TOption(capSeqT), Span: s,
			}, Span: s,
		},
		{
			Name: "cap_result_bound", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 64), Span: s}},
			Return: smallCapResT,
			Body: &ir.Expr{
				Kind: ir.ExprRegexOp, RegexOp: ir.RegexCapture, Pattern: `(a+)`,
				MaxInputBytes: 64, MaxSteps: 128, Args: []*ir.Expr{ir.EVar("s", ir.TUtf8(0, 64), s)},
				Type: smallCapResT, Span: s,
			}, Span: s,
		},
		{
			Name: "re2_checks", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TUtf8(0, 32), Span: s}, {Name: "b", Type: ir.TUtf8(0, 32), Span: s}},
			Return: ir.TTuple(ir.TBool(), ir.TBool(), ir.TUtf8(0, 4096), ir.TUtf8(0, 4096)),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `^[a-z]+$`, MaxInputBytes: 32, MaxSteps: 64, Args: []*ir.Expr{ir.EVar("a", ir.TUtf8(0, 32), s)}, Type: ir.TBool(), Span: s},
					{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `^\d+$`, MaxInputBytes: 32, MaxSteps: 64, Args: []*ir.Expr{ir.EVar("b", ir.TUtf8(0, 32), s)}, Type: ir.TBool(), Span: s},
					{Kind: ir.ExprRegexOp, RegexOp: ir.RegexReplace, Pattern: `(a)`, MaxInputBytes: 32, MaxSteps: 64, Args: []*ir.Expr{ir.EStr("a", 16, s), ir.EStr("$1x", 16, s)}, Type: ir.TUtf8(0, 4096), Span: s},
					{Kind: ir.ExprRegexOp, RegexOp: ir.RegexReplace, Pattern: `(a)`, MaxInputBytes: 32, MaxSteps: 64, Args: []*ir.Expr{ir.EStr("a", 16, s), ir.EStr("${1}x", 16, s)}, Type: ir.TUtf8(0, 4096), Span: s},
				},
				Type: ir.TTuple(ir.TBool(), ir.TBool(), ir.TUtf8(0, 4096), ir.TUtf8(0, 4096)), Span: s,
			}, Span: s,
		},
		{
			Name: "split_prop", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 64), Span: s}},
			Return: splitResT,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "parts", Type: ir.TSeq(ir.TUtf8(0, 4), 0, 2),
						Value: &ir.Expr{
							Kind: ir.ExprPropagate,
							Value: &ir.Expr{
								Kind: ir.ExprStringOp, StringOp: ir.StrSplit,
								Target: ir.EVar("s", ir.TUtf8(0, 64), s), Args: []*ir.Expr{ir.EStr(",", 4, s)},
								Type: splitResT, Span: s,
							}, Type: ir.TSeq(ir.TUtf8(0, 4), 0, 2), Span: s,
						}, Span: s,
					},
				},
				Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("parts", ir.TSeq(ir.TUtf8(0, 4), 0, 2), s), Type: splitResT, Span: s},
				Type: splitResT, Span: s,
			}, Span: s,
		},
		{
			Name: "hex_dec", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 32), Span: s}},
			Return: ir.TResult(ir.TBytes(0, 16), errT),
			Body: &ir.Expr{
				Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexDecode,
				Args: []*ir.Expr{ir.EVar("s", ir.TUtf8(0, 32), s)},
				Type: ir.TResult(ir.TBytes(0, 16), errT), Span: s,
			}, Span: s,
		},
	}

	evCap, err := eval.EvalFunc(p, "cap_email", []eval.Value{eval.StringVal("ab@cd")}, nil)
	if err != nil {
		t.Fatalf("eval cap_email: %v", err)
	}
	evRe, err := eval.EvalFunc(p, "re2_checks", []eval.Value{eval.StringVal("abc\n"), eval.StringVal("\u0663")}, nil)
	if err != nil {
		t.Fatalf("eval re2_checks: %v", err)
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runPyPortable(t, out.Py, `
ce = M.cap_email("ab@cd")
cb = M.cap_result_bound("aaaa")
re_bad = list(M.re2_checks("abc\n", "\u0663"))
re_good = list(M.re2_checks("abc", "123"))
sp_ok = M.split_prop("a,b")
sp_many = M.split_prop("a,b,c")
sp_long = M.split_prop("abcde,f")
hx_ws = M.hex_dec(" 61 ")
hx_nl = M.hex_dec("61\n")
hx_ok = M.hex_dec("6162")
print(json.dumps({
    "ce": ce.value,
    "cbOk": cb.ok,
    "reBad": re_bad,
    "reGood": re_good,
    "spOk": sp_ok.value if sp_ok.ok else None,
    "spManyOk": sp_many.ok,
    "spLongOk": sp_long.ok,
    "hxWsOk": hx_ws.ok,
    "hxNlOk": hx_nl.ok,
    "hxOk": list(hx_ok.value) if hx_ok.ok else None,
}))
`)
	var got struct {
		CE       []string `json:"ce"`
		CBOk     bool     `json:"cbOk"`
		ReBad    []any    `json:"reBad"`
		ReGood   []any    `json:"reGood"`
		SpOk     []string `json:"spOk"`
		SpManyOk bool     `json:"spManyOk"`
		SpLongOk bool     `json:"spLongOk"`
		HxWsOk   bool     `json:"hxWsOk"`
		HxNlOk   bool     `json:"hxNlOk"`
		HxOk     []int    `json:"hxOk"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if len(got.CE) != len(evCap.Value.Inner.Elems) || got.CE[0] != "ab@cd" || got.CE[1] != "ab" || got.CE[2] != "cd" {
		t.Fatalf("Python cap_email mismatch: Py=%v eval=%v", got.CE, evCap.Value.Inner.Elems)
	}
	if got.CBOk || got.SpManyOk || got.SpLongOk || got.HxWsOk || got.HxNlOk || len(got.SpOk) != 2 || len(got.HxOk) != 2 || got.HxOk[0] != 0x61 {
		t.Fatalf("Python split/hex/cap_bound mismatch: %+v", got)
	}
	if got.ReBad[0] != evRe.Value.Elems[0].BoolVal || got.ReBad[1] != evRe.Value.Elems[1].BoolVal ||
		got.ReBad[2] != evRe.Value.Elems[2].StrVal || got.ReBad[3] != evRe.Value.Elems[3].StrVal ||
		got.ReGood[0] != true || got.ReGood[1] != true {
		t.Fatalf("Python RE2 mismatch: bad=%v good=%v eval=%+v", got.ReBad, got.ReGood, evRe.Value.Elems)
	}

	// Negative fail-closed regex test: invalid Python group name (?P<1a>x) fails at exact span.
	badSpan := sp("bad_py_re.fari", 9, 15)
	pBad := ir.NewProgram("bad_py_re")
	pBad.Functions = []ir.FuncDecl{{
		Name: "bad_grp", Export: true,
		Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 16), Span: s}},
		Return: ir.TBool(),
		Body:   &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `(?P<1a>x)`, MaxInputBytes: 16, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("s", ir.TUtf8(0, 16), s)}, Type: ir.TBool(), Span: badSpan},
		Span:   s,
	}}
	badOut, badErr := emitpy.EmitDefault(pBad)
	if badErr == nil || len(badOut.Py) > 0 {
		t.Fatalf("expected EmitDefault to reject (?P<1a>x), err=%v len=%d", badErr, len(badOut.Py))
	}
	foundSpan := false
	for _, d := range badOut.Diagnostics {
		if d.Span == badSpan {
			foundSpan = true
		}
	}
	if !foundSpan {
		t.Fatalf("expected diagnostic at %s, got %v", badSpan, badOut.Diagnostics)
	}
}

func TestGen2JsonNormativeWireNestedBoundsGetFieldAndDynamicPresencePython(t *testing.T) {
	s := sp("gen2_py_json.fari", 1, 1)
	p := ir.NewProgram("gen2_py_json")
	errT := ir.TUtf8(0, 64)

	chT := ir.TChoice("",
		ir.VariantDecl{Name: "Plain", Tag: 1, Fields: []ir.FieldDecl{{Name: "val", Type: ir.TInt64(), Span: s}}, Span: s},
		ir.VariantDecl{Name: "Tagged", Tag: 2, Fields: []ir.FieldDecl{
			{Name: "tag", Type: ir.TUtf8(0, 32), Span: s},
			{Name: "n", Type: ir.TInt64(), Span: s},
		}, Span: s},
	)
	wireRecT := ir.TRecord("",
		ir.FieldDecl{Name: "i64", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "i64min", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "u64max", Type: ir.TUInt64(), Span: s},
		ir.FieldDecl{Name: "fx", Type: ir.TFixed(2, 10, ir.RoundHalfEven), Span: s},
		ir.FieldDecl{Name: "ts", Type: ir.TTimestamp(ir.TimeMS), Span: s},
		ir.FieldDecl{Name: "raw", Type: ir.TBytes(0, 8), Span: s},
		ir.FieldDecl{Name: "c1", Type: ir.TNamed("MyChoice"), Span: s},
		ir.FieldDecl{Name: "c2", Type: ir.TNamed("MyChoice"), Span: s},
	)
	nestedJVRecT := ir.TRecord("", ir.FieldDecl{Name: "v", Type: ir.TJsonValue(2, 4), Span: s})
	resNestedT := ir.TResult(ir.TInt64(), errT)

	p.Types = []ir.TypeDecl{
		{Name: "MyChoice", Export: true, Body: chT, Span: s},
		{Name: "WireRec", Export: true, Body: wireRecT, Span: s},
		{Name: "NestedJV", Export: true, Body: nestedJVRecT, Span: s},
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "encode_wire", Export: true,
			Params: []ir.ParamDecl{{Name: "r", Type: ir.TNamed("WireRec"), Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 512), errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: ir.EVar("r", ir.TNamed("WireRec"), s), Type: ir.TResult(ir.TUtf8(0, 512), errT), Span: s},
			Span:   s,
		},
		{
			Name: "decode_wire", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 512), Span: s}},
			Return: ir.TResult(ir.TNamed("WireRec"), errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("raw", ir.TUtf8(0, 512), s), Type: ir.TResult(ir.TNamed("WireRec"), errT), Span: s},
			Span:   s,
		},
		{
			Name: "decode_choice", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(ir.TNamed("MyChoice"), errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("raw", ir.TUtf8(0, 256), s), Type: ir.TResult(ir.TNamed("MyChoice"), errT), Span: s},
			Span:   s,
		},
		{
			Name: "encode_res", Export: true,
			Params: []ir.ParamDecl{{Name: "r", Type: resNestedT, Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 256), errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: ir.EVar("r", resNestedT, s), Type: ir.TResult(ir.TUtf8(0, 256), errT), Span: s},
			Span:   s,
		},
		{
			Name: "decode_res", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(resNestedT, errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("raw", ir.TUtf8(0, 256), s), Type: ir.TResult(resNestedT, errT), Span: s},
			Span:   s,
		},
		{
			Name: "decode_nested_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(ir.TNamed("NestedJV"), errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("raw", ir.TUtf8(0, 256), s), Type: ir.TResult(ir.TNamed("NestedJV"), errT), Span: s},
			Span:   s,
		},
		{
			Name: "decode_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(ir.TJsonValue(4, 16), errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("raw", ir.TUtf8(0, 256), s), Type: ir.TResult(ir.TJsonValue(4, 16), errT), Span: s},
			Span:   s,
		},
		{
			Name: "decode_from_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "jv", Type: ir.TJsonValue(4, 16), Span: s}},
			Return: ir.TResult(ir.TNamed("MyChoice"), errT),
			Body:   &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("jv", ir.TJsonValue(4, 16), s), Type: ir.TResult(ir.TNamed("MyChoice"), errT), Span: s},
			Span:   s,
		},
		{
			Name: "get_field_and_dyn_pres", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}, {Name: "k", Type: ir.TUtf8(0, 32), Span: s}},
			Return: ir.TResult(ir.TTuple(ir.TJsonValue(4, 16), ir.TInt64()), errT),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "jv", Type: ir.TJsonValue(4, 16),
						Value: &ir.Expr{
							Kind:  ir.ExprPropagate,
							Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Value: ir.EVar("raw", ir.TUtf8(0, 256), s), Type: ir.TResult(ir.TJsonValue(4, 16), errT), Span: s},
							Type:  ir.TJsonValue(4, 16), Span: s,
						}, Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "got_v", Type: ir.TJsonValue(4, 16),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonGetField, Target: ir.EVar("jv", ir.TJsonValue(4, 16), s), Args: []*ir.Expr{ir.EVar("k", ir.TUtf8(0, 32), s)}, Type: ir.TJsonValue(4, 16), Span: s},
						Span:  s,
					},
					{
						Kind: ir.StmtLet, Name: "pr", Type: ir.TJsonPresence(ir.TInt64()),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("jv", ir.TJsonValue(4, 16), s), Args: []*ir.Expr{ir.EVar("k", ir.TUtf8(0, 32), s)}, Type: ir.TJsonPresence(ir.TInt64()), Span: s},
						Span:  s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprResultOk,
					Value: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{
							ir.EVar("got_v", ir.TJsonValue(4, 16), s),
							&ir.Expr{
								Kind: ir.ExprMatch, Target: ir.EVar("pr", ir.TJsonPresence(ir.TInt64()), s),
								Arms: []ir.MatchArm{
									{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing, Span: s}, Body: ir.EInt(-1, ir.TInt64(), s), Span: s},
									{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull, Span: s}, Body: ir.EInt(0, ir.TInt64(), s), Span: s},
									{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNumber, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n", Span: s}}, Span: s}, Body: ir.EVar("n", ir.TInt64(), s), Span: s},
									{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: ir.EInt(-9, ir.TInt64(), s), Span: s},
								}, Type: ir.TInt64(), Span: s,
							},
						}, Type: ir.TTuple(ir.TJsonValue(4, 16), ir.TInt64()), Span: s,
					}, Type: ir.TResult(ir.TTuple(ir.TJsonValue(4, 16), ir.TInt64()), errT), Span: s,
				}, Type: ir.TResult(ir.TTuple(ir.TJsonValue(4, 16), ir.TInt64()), errT), Span: s,
			}, Span: s,
		},
	}

	evWireArg := eval.RecordVal("WireRec",
		eval.NamedValue{Name: "i64", Value: eval.Int64Val(9007199254740993)},
		eval.NamedValue{Name: "i64min", Value: eval.Int64Val(math.MinInt64)},
		eval.NamedValue{Name: "u64max", Value: eval.UInt64Val(math.MaxUint64)},
		eval.NamedValue{Name: "fx", Value: eval.FixedVal(1234, 2, 10, ir.RoundHalfEven)},
		eval.NamedValue{Name: "ts", Value: eval.TimestampVal(1700000000, ir.TimeMS)},
		eval.NamedValue{Name: "raw", Value: eval.BytesVal([]byte("ab"))},
		eval.NamedValue{Name: "c1", Value: eval.ChoiceVal("MyChoice", "Plain", 1, eval.NamedValue{Name: "val", Value: eval.Int64Val(7)})},
		eval.NamedValue{Name: "c2", Value: eval.ChoiceVal("MyChoice", "Tagged", 2, eval.NamedValue{Name: "tag", Value: eval.StringVal("my-tag")}, eval.NamedValue{Name: "n", Value: eval.Int64Val(9007199254740993)})},
	)
	evEnc, err := eval.EvalFunc(p, "encode_wire", []eval.Value{evWireArg}, nil)
	if err != nil || !evEnc.Value.IsOk {
		t.Fatalf("eval encode_wire: %+v err=%v", evEnc, err)
	}
	evResEnc, err := eval.EvalFunc(p, "encode_res", []eval.Value{eval.ResultOk(eval.Int64Val(9007199254740993))}, nil)
	if err != nil || !evResEnc.Value.IsOk {
		t.Fatalf("eval encode_res: %+v err=%v", evResEnc, err)
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runPyPortable(t, out.Py, `
wire_val = M.WireRec(
    i64=9007199254740993,
    i64min=-9223372036854775808,
    u64max=18446744073709551615,
    fx=M.FariFixed(1234, 2, 10),
    ts=M.FariTimestamp(1700000000, "ms"),
    raw=b"ab",
    c1=M.MyChoice_Plain(val=7),
    c2=M.MyChoice_Tagged(tag="my-tag", n=9007199254740993),
)
enc = M.encode_wire(wire_val)
rt = M.decode_wire(enc.value)
bad_tag_only = M.decode_choice('{"tag":"Plain","val":7}')
bad_tag_alias = M.decode_choice('{"variant":"Plain","tag":"alias","val":7}')
bad_str_int = M.decode_choice('{"variant":"Plain","val":"7"}')
res_enc = M.encode_res(M.FariOk(9007199254740993))
res_dec_ok = M.decode_res(res_enc.value)
res_dec_err = M.decode_res('{"err":"boom"}')
res_dec_bad = M.decode_res('{"ok":1,"err":"x"}')
nest_bad_depth = M.decode_nested_jv('{"v":[[[[1]]]]}')
nest_bad_nodes = M.decode_nested_jv('{"v":[1,2,3,4]}')
nest_ok = M.decode_nested_jv('{"v":[1,2]}')
gf_miss = M.get_field_and_dyn_pres('{"x":42}', 'missing')
gf_null = M.get_field_and_dyn_pres('{"x":null}', 'x')
gf_hit = M.get_field_and_dyn_pres('{"x":42}', 'x')
gf_nonobj = M.get_field_and_dyn_pres('null', 'x')
jv_choice = M.decode_jv('{"variant":"Plain","val":9007199254740993}')
dec_from_jv = M.decode_from_jv(jv_choice.value)
print(json.dumps({
    "enc": enc.value,
    "rtI64": str(rt.value.i64) if rt.ok else "ERR",
    "rtC2Tag": rt.value.c2.tag if rt.ok else "ERR",
    "badTagOnlyOk": bad_tag_only.ok,
    "badTagAliasOk": bad_tag_alias.ok,
    "badStrIntOk": bad_str_int.ok,
    "resEnc": res_enc.value,
    "resDecOkVal": str(res_dec_ok.value.value) if (res_dec_ok.ok and res_dec_ok.value.ok) else "ERR",
    "resDecErrVal": res_dec_err.value.error if (res_dec_err.ok and not res_dec_err.value.ok) else "ERR",
    "resDecBadOk": res_dec_bad.ok,
    "nestBadDepthOk": nest_bad_depth.ok,
    "nestBadNodesOk": nest_bad_nodes.ok,
    "nestOk": nest_ok.ok,
    "gfMiss": [gf_miss.value[0].kind, str(gf_miss.value[1])],
    "gfNull": [gf_null.value[0].kind, str(gf_null.value[1])],
    "gfHit": [gf_hit.value[0].kind, str(gf_hit.value[1])],
    "gfNonObj": [gf_nonobj.value[0].kind, str(gf_nonobj.value[1])],
    "decFromJVOk": str(dec_from_jv.value.val) if dec_from_jv.ok else "ERR",
}))
`)
	var got struct {
		Enc            string   `json:"enc"`
		RtI64          string   `json:"rtI64"`
		RtC2Tag        string   `json:"rtC2Tag"`
		BadTagOnlyOk   bool     `json:"badTagOnlyOk"`
		BadTagAliasOk  bool     `json:"badTagAliasOk"`
		BadStrIntOk    bool     `json:"badStrIntOk"`
		ResEnc         string   `json:"resEnc"`
		ResDecOkVal    string   `json:"resDecOkVal"`
		ResDecErrVal   string   `json:"resDecErrVal"`
		ResDecBadOk    bool     `json:"resDecBadOk"`
		NestBadDepthOk bool     `json:"nestBadDepthOk"`
		NestBadNodesOk bool     `json:"nestBadNodesOk"`
		NestOk         bool     `json:"nestOk"`
		GFMiss         []string `json:"gfMiss"`
		GFNull         []string `json:"gfNull"`
		GFHit          []string `json:"gfHit"`
		GFNonObj       []string `json:"gfNonObj"`
		DecFromJVOk    string   `json:"decFromJVOk"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.Enc != evEnc.Value.Inner.StrVal {
		t.Fatalf("Python json_encode != eval:\nPy:   %s\neval: %s", got.Enc, evEnc.Value.Inner.StrVal)
	}
	if got.ResEnc != evResEnc.Value.Inner.StrVal {
		t.Fatalf("Python Result json_encode != eval:\nPy:   %s\neval: %s", got.ResEnc, evResEnc.Value.Inner.StrVal)
	}
	if got.RtI64 != "9007199254740993" || got.RtC2Tag != "my-tag" ||
		got.BadTagOnlyOk || got.BadTagAliasOk || got.BadStrIntOk ||
		got.ResDecOkVal != "9007199254740993" || got.ResDecErrVal != "boom" || got.ResDecBadOk ||
		got.NestBadDepthOk || got.NestBadNodesOk || !got.NestOk ||
		got.GFMiss[0] != "null" || got.GFMiss[1] != "-1" ||
		got.GFNull[0] != "null" || got.GFNull[1] != "0" ||
		got.GFHit[0] != "number" || got.GFHit[1] != "42" ||
		got.GFNonObj[0] != "null" || got.GFNonObj[1] != "-1" ||
		got.DecFromJVOk != "9007199254740993" {
		t.Fatalf("Python JSON hardening mismatch: %+v", got)
	}
}

func TestGen2CastTrapScopingKeywordsMapFoldClosureAndEvalOrderPython(t *testing.T) {
	s := sp("gen2_py_eval_order.fari", 1, 1)
	p := ir.NewProgram("gen2_py_eval_order")
	errT := ir.TUtf8(0, 64)
	resI8 := ir.TResult(ir.TInt8(), errT)
	resI64 := ir.TResult(ir.TInt64(), errT)
	mapT := ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 4)
	kvT := ir.TTuple(ir.TUtf8(0, 16), ir.TInt64())

	p.Functions = []ir.FuncDecl{
		{
			Name: "score", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: s}},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("x", ir.TInt64(), s), ir.EInt(10, ir.TInt64(), s), ir.TInt64(), s),
			Span:   s,
		},
		{
			Name: "shadow_fn_name", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: s}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "score", Type: ir.TInt64(), Value: ir.ECall("score", ir.TInt64(), s, ir.EVar("x", ir.TInt64(), s)), Span: s},
				},
				Body: ir.EBinary(ir.OpMul, ir.EVar("score", ir.TInt64(), s), ir.EInt(2, ir.TInt64(), s), ir.TInt64(), s),
				Type: ir.TInt64(), Span: s,
			}, Span: s,
		},
		{
			Name: "param_shadow_builtins", Export: true,
			Params: []ir.ParamDecl{
				{Name: "json", Type: ir.TUtf8(0, 32), Span: s},
				{Name: "len", Type: ir.TSeq(ir.TInt64(), 0, 4), Span: s},
				{Name: "range", Type: ir.TUInt64(), Span: s},
			},
			Return: ir.TUInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "acc", Mutable: true, Type: ir.TUInt64(), Value: ir.EVar("range", ir.TUInt64(), s), Span: s},
					{
						Kind: ir.StmtRepeat, MaxIters: 2,
						Body: []*ir.Stmt{
							{Kind: ir.StmtAssign, Name: "acc", Value: ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt64(), s),
								&ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: ir.EVar("len", ir.TSeq(ir.TInt64(), 0, 4), s), Type: ir.TUInt64(), Span: s},
								ir.TUInt64(), s), Span: s},
						}, Span: s,
					},
				},
				Body: ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt64(), s),
					&ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Target: ir.EVar("json", ir.TUtf8(0, 32), s), Type: ir.TUInt64(), Span: s},
					ir.TUInt64(), s),
				Type: ir.TUInt64(), Span: s,
			}, Span: s,
		},
		{
			Name: "cast_op_prop", Export: true,
			Params: []ir.ParamDecl{{Name: "r", Type: resI64, Span: s}},
			Return: resI8,
			Body: &ir.Expr{
				Kind:  ir.ExprCast,
				Value: &ir.Expr{Kind: ir.ExprPropagate, Value: ir.EVar("r", resI64, s), Type: ir.TInt64(), Span: s},
				Type:  resI8, Span: s,
			}, Span: s,
		},
		{
			Name: "cast_op_trap", Export: true,
			Params: []ir.ParamDecl{{Name: "d", Type: ir.TInt64(), Span: s}},
			Return: resI8,
			Body: &ir.Expr{
				Kind:  ir.ExprCast,
				Value: ir.EBinary(ir.OpDiv, ir.EInt(10, ir.TInt64(), s), ir.EVar("d", ir.TInt64(), s), ir.TInt64(), s),
				Type:  resI8, Span: s,
			}, Span: s,
		},
		{
			Name: "unwrap_or_eager_prop", Export: true,
			Params: []ir.ParamDecl{{Name: "opt", Type: ir.TOption(ir.TInt64()), Span: s}, {Name: "fb", Type: resI64, Span: s}},
			Return: resI64,
			Body: &ir.Expr{
				Kind: ir.ExprResultOk,
				Value: &ir.Expr{
					Kind: ir.ExprOptionUnwrapOr, Target: ir.EVar("opt", ir.TOption(ir.TInt64()), s),
					Value: &ir.Expr{Kind: ir.ExprPropagate, Value: ir.EVar("fb", resI64, s), Type: ir.TInt64(), Span: s},
					Type:  ir.TInt64(), Span: s,
				}, Type: resI64, Span: s,
			}, Span: s,
		},
		{
			Name: "left_div_before_right_if_prop", Export: true,
			Params: []ir.ParamDecl{{Name: "d", Type: ir.TInt64(), Span: s}, {Name: "r", Type: resI64, Span: s}},
			Return: resI64,
			Body: &ir.Expr{
				Kind: ir.ExprResultOk,
				Value: ir.EBinary(ir.OpAdd,
					ir.EBinary(ir.OpDiv, ir.EInt(1, ir.TInt64(), s), ir.EVar("d", ir.TInt64(), s), ir.TInt64(), s),
					&ir.Expr{
						Kind: ir.ExprIf, Cond: ir.EBool(true, s),
						Then: &ir.Expr{Kind: ir.ExprPropagate, Value: ir.EVar("r", resI64, s), Type: ir.TInt64(), Span: s},
						Else: ir.EInt(1, ir.TInt64(), s), Type: ir.TInt64(), Span: s,
					}, ir.TInt64(), s),
				Type: resI64, Span: s,
			}, Span: s,
		},
		{
			Name: "map_fold_closure", Export: true,
			Params: []ir.ParamDecl{{Name: "m", Type: mapT, Span: s}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprFold, ElemVar: "kv", AccVar: "acc", MaxSteps: 4,
				Target: ir.EVar("m", mapT, s), Init: ir.EInt(0, ir.TInt64(), s),
				Step: &ir.Expr{
					Kind: ir.ExprCallClosure,
					Target: &ir.Expr{
						Kind: ir.ExprMakeClosure, ClosureTag: "add_kv",
						Captures: []ir.CaptureBinding{
							{Name: "kv", Value: ir.EVar("kv", kvT, s), Type: kvT, Span: s},
						},
						Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: s}},
						Body: ir.EBinary(ir.OpAdd, ir.EVar("a", ir.TInt64(), s),
							&ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("kv", kvT, s), Index: 1, Type: ir.TInt64(), Span: s},
							ir.TInt64(), s),
						Type: ir.TClosure("add_kv", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 64, false, ir.ClosureVariant{Tag: "add_kv", EnvFields: []ir.FieldDecl{{Name: "kv", Type: kvT}}}), Span: s,
					},
					Args: []*ir.Expr{ir.EVar("acc", ir.TInt64(), s)},
					Type: ir.TInt64(), Span: s,
				}, Type: ir.TInt64(), Span: s,
			}, Span: s,
		},
	}

	evBuiltins, err := eval.EvalFunc(p, "param_shadow_builtins", []eval.Value{
		eval.StringVal("hi"), eval.SeqVal(4, eval.Int64Val(1), eval.Int64Val(2), eval.Int64Val(3)), eval.UInt64Val(5),
	}, nil)
	if err != nil || evBuiltins.Value.UintVal != 13 {
		t.Fatalf("eval param_shadow_builtins: %+v err=%v", evBuiltins, err)
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runPyPortable(t, out.Py, `
sh = M.shadow_fn_name(5)
pb = M.param_shadow_builtins("hi", [1, 2, 3], 5)
cp = M.cast_op_prop(M.FariErr("from_op"))
ct = ""
try:
    M.cast_op_trap(0)
except M.FariRuntimeError as e:
    ct = e.code
uwo = M.unwrap_or_eager_prop(M.FariSome(10), M.FariErr("fb_err"))
ord_err = ""
try:
    M.left_div_before_right_if_prop(0, M.FariErr("right_err"))
except M.FariRuntimeError as e:
    ord_err = e.code
mp = M._fari_map_put(M._fari_map_put(M._fari_map_new(4), "a", 12, 4, "plain", None), "b", 30, 4, "plain", None)
mfc = M.map_fold_closure(mp)
print(json.dumps({
    "sh": sh,
    "pb": pb,
    "cpErr": cp.error if not cp.ok else "OK",
    "ct": ct,
    "uwoErr": uwo.error if not uwo.ok else "OK",
    "ord": ord_err,
    "mfc": mfc,
}))
`)
	var got struct {
		Sh     int64  `json:"sh"`
		PB     int64  `json:"pb"`
		CpErr  string `json:"cpErr"`
		CT     string `json:"ct"`
		UwoErr string `json:"uwoErr"`
		Ord    string `json:"ord"`
		Mfc    int64  `json:"mfc"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.Sh != 30 || got.PB != 13 || got.CpErr != "from_op" || got.CT != "F5-DIV-ZERO" || got.UwoErr != "fb_err" || got.Ord != "F5-DIV-ZERO" || got.Mfc != 42 {
		t.Fatalf("Python cast/scoping/builtins/eval-order parity mismatch: %+v", got)
	}
}

func TestGen3PQueueJsonPresenceTrimAndUnaryArgsParityPython(t *testing.T) {
	s := ir.Span{File: "gen3_parity.fari", Start: ir.Pos{Line: 1, Col: 1}}
	i64 := func(v int64) *ir.Expr { return ir.EInt(v, ir.TInt64(), s) }
	strE := func(v string) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: v, Span: s}
	}
	pqT := ir.TPQueue(ir.TInt64(), ir.TInt64(), ir.OrderAsc, 4)
	pairEP := ir.TTuple(ir.TInt64(), ir.TInt64())
	str16 := ir.TUtf8(0, 16)
	str64 := ir.TUtf8(0, 64)
	jvT := ir.TJsonValue(8, 64)
	tupElemT := ir.TTuple(ir.TInt64(), ir.TUtf8(0, 8))
	pqTupT := ir.TPQueue(tupElemT, ir.TInt64(), ir.OrderAsc, 4)

	buildPQ := func() *ir.Expr {
		p0 := &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 2, Type: ir.TPQueue(ir.TInt64(), ir.TInt64(), ir.OrderAsc, 2), Span: s}
		p1 := &ir.Expr{
			Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: p0,
			Args: []*ir.Expr{i64(100), i64(20)}, Type: ir.TPQueue(ir.TInt64(), ir.TInt64(), ir.OrderAsc, 3), Span: s,
		}
		return &ir.Expr{
			Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: p1,
			Args: []*ir.Expr{i64(200), i64(5)}, Type: pqT, Span: s,
		}
	}

	buildTupPQ := func() *ir.Expr {
		p0 := &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 3, Type: ir.TPQueue(tupElemT, ir.TInt64(), ir.OrderAsc, 3), Span: s}
		return &ir.Expr{
			Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: p0,
			Args: []*ir.Expr{
				{Kind: ir.ExprTuple, Args: []*ir.Expr{i64(7), {Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: "job", Type: ir.TUtf8(0, 8), Span: s}}, Type: tupElemT, Span: s},
				i64(3),
			},
			Type: pqTupT, Span: s,
		}
	}

	matchPresenceI64 := func(scrut *ir.Expr) *ir.Expr {
		return &ir.Expr{
			Kind:   ir.ExprMatch,
			Target: scrut,
			Arms: []ir.MatchArm{
				{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing, Span: s}, Body: i64(-1), Span: s},
				{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull, Span: s}, Body: i64(-2), Span: s},
				{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNumber, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v", Span: s}}, Span: s}, Body: ir.EVar("v", ir.TInt64(), s), Span: s},
				{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: i64(-99), Span: s},
			},
			Type: ir.TInt64(), Span: s,
		}
	}

	p := ir.NewProgram("gen3_parity")
	p.Functions = []ir.FuncDecl{
		// 1. PQueue peek & pop shapes (Priority != nil)
		{
			Name: "pq_peek_elem", Return: ir.TOption(ir.TInt64()), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePeek, Target: buildPQ(), Type: ir.TOption(ir.TInt64()), Span: s},
		},
		{
			Name: "pq_peek_pair", Return: ir.TOption(pairEP), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePeek, Target: buildPQ(), Type: ir.TOption(pairEP), Span: s},
		},
		{
			Name: "pq_pop_elem_pair", Return: ir.TTuple(ir.TOption(ir.TInt64()), pqT), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: buildPQ(), Type: ir.TTuple(ir.TOption(ir.TInt64()), pqT), Span: s},
		},
		{
			Name: "pq_pop_prio_pair", Return: ir.TTuple(ir.TOption(pairEP), pqT), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: buildPQ(), Type: ir.TTuple(ir.TOption(pairEP), pqT), Span: s},
		},
		{
			Name: "pq_pop_opt_pair_elem", Return: ir.TOption(ir.TTuple(ir.TInt64(), pqT)), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: buildPQ(), Type: ir.TOption(ir.TTuple(ir.TInt64(), pqT)), Span: s},
		},
		{
			Name: "pq_pop_opt_pair_prio", Return: ir.TOption(ir.TTuple(pairEP, pqT)), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: buildPQ(), Type: ir.TOption(ir.TTuple(pairEP, pqT)), Span: s},
		},
		{
			Name: "pq_pop_opt_elem", Return: ir.TOption(ir.TInt64()), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: buildPQ(), Type: ir.TOption(ir.TInt64()), Span: s},
		},
		{
			Name: "pq_pop_opt_prio", Return: ir.TOption(pairEP), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: buildPQ(), Type: ir.TOption(pairEP), Span: s},
		},
		{
			Name: "pq_tup_peek_elem", Return: ir.TOption(tupElemT), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePeek, Target: buildTupPQ(), Type: ir.TOption(tupElemT), Span: s},
		},
		{
			Name: "pq_tup_peek_pair", Return: ir.TOption(ir.TTuple(tupElemT, ir.TInt64())), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePeek, Target: buildTupPQ(), Type: ir.TOption(ir.TTuple(tupElemT, ir.TInt64())), Span: s},
		},
		{
			Name: "id_opt_i64", Params: []ir.ParamDecl{{Name: "x", Type: ir.TOption(ir.TInt64()), Span: s}}, Return: ir.TOption(ir.TInt64()), Export: true, Span: s,
			Body: ir.EVar("x", ir.TOption(ir.TInt64()), s),
		},
		{
			Name: "id_opt_pair", Params: []ir.ParamDecl{{Name: "x", Type: ir.TOption(pairEP), Span: s}}, Return: ir.TOption(pairEP), Export: true, Span: s,
			Body: ir.EVar("x", ir.TOption(pairEP), s),
		},
		{
			Name: "id_opt_tup", Params: []ir.ParamDecl{{Name: "x", Type: ir.TOption(tupElemT), Span: s}}, Return: ir.TOption(tupElemT), Export: true, Span: s,
			Body: ir.EVar("x", ir.TOption(tupElemT), s),
		},
		// 2. ExprJsonLit typed JsonPresence<T> & JsonArray/JsonObject mixed elements
		{
			Name: "jlit_pres_missing", Return: ir.TJsonPresence(ir.TInt64()), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonMissing, Type: ir.TJsonPresence(ir.TInt64()), Span: s},
		},
		{
			Name: "jlit_pres_null", Return: ir.TJsonPresence(ir.TInt64()), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNull, Type: ir.TJsonPresence(ir.TInt64()), Span: s},
		},
		{
			Name: "jlit_pres_num", Return: ir.TJsonPresence(ir.TInt64()), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNumber, Value: i64(42), Type: ir.TJsonPresence(ir.TInt64()), Span: s},
		},
		{
			Name: "jlit_pres_bool", Return: ir.TJsonPresence(ir.TBool()), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonBool, BoolVal: true, Type: ir.TJsonPresence(ir.TBool()), Span: s},
		},
		{
			Name: "jlit_pres_str", Return: ir.TJsonPresence(str16), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonString, StrVal: "hi", Type: ir.TJsonPresence(str16), Span: s},
		},
		{
			Name: "jlit_pres_match", Params: []ir.ParamDecl{{Name: "which", Type: ir.TInt64(), Span: s}}, Return: ir.TInt64(), Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: ir.EBinary(ir.OpEq, ir.EVar("which", ir.TInt64(), s), i64(0), ir.TBool(), s),
				Then: matchPresenceI64(&ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonMissing, Type: ir.TJsonPresence(ir.TInt64()), Span: s}),
				Else: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBinary(ir.OpEq, ir.EVar("which", ir.TInt64(), s), i64(1), ir.TBool(), s),
					Then: matchPresenceI64(&ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNull, Type: ir.TJsonPresence(ir.TInt64()), Span: s}),
					Else: matchPresenceI64(&ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNumber, Value: i64(42), Type: ir.TJsonPresence(ir.TInt64()), Span: s}),
				},
				Type: ir.TInt64(), Span: s,
			},
		},
		{
			Name: "jlit_pres_unannotated_missing", Return: ir.TInt64(), Export: true, Span: s,
			Body: &ir.Expr{
				Kind:   ir.ExprMatch,
				Target: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonMissing, Span: s},
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing, Span: s}, Body: i64(11), Span: s},
					{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull, Span: s}, Body: i64(22), Span: s},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: i64(33), Span: s},
				},
				Type: ir.TInt64(), Span: s,
			},
		},
		{
			Name: "jlit_pres_obj_field", Return: ir.TOption(ir.TInt64()), Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprMatch,
				Target: &ir.Expr{
					Kind:     ir.ExprJsonLit,
					JsonKind: ir.JsonObject,
					Fields:   []ir.FieldInit{{Name: "k", Value: i64(9), Span: s}},
					Type:     ir.TJsonPresence(jvT),
					Span:     s,
				},
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonObject, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "jv", Span: s}}, Span: s},
						Body:    &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonGetField, Target: ir.EVar("jv", jvT, s), Field: "k", Type: ir.TOption(ir.TInt64()), Span: s},
						Span:    s,
					},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: s}, Span: s},
				},
				Type: ir.TOption(ir.TInt64()), Span: s,
			},
		},
		{
			Name: "jlit_obj_encode", Return: ir.TResult(str64, str64), Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{
					Kind:     ir.ExprJsonLit,
					JsonKind: ir.JsonObject,
					Fields: []ir.FieldInit{
						{Name: "n", Value: i64(9007199254740993), Span: s},
						{Name: "a", Value: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonArray, Args: []*ir.Expr{i64(1), strE("x")}, Type: jvT, Span: s}, Span: s},
					},
					Type: jvT,
					Span: s,
				},
				Type: ir.TResult(str64, str64), Span: s,
			},
		},
		{
			Name: "id_pres_i64", Params: []ir.ParamDecl{{Name: "x", Type: ir.TJsonPresence(ir.TInt64()), Span: s}}, Return: ir.TJsonPresence(ir.TInt64()), Export: true, Span: s,
			Body: ir.EVar("x", ir.TJsonPresence(ir.TInt64()), s),
		},
		{
			Name: "id_pres_bool", Params: []ir.ParamDecl{{Name: "x", Type: ir.TJsonPresence(ir.TBool()), Span: s}}, Return: ir.TJsonPresence(ir.TBool()), Export: true, Span: s,
			Body: ir.EVar("x", ir.TJsonPresence(ir.TBool()), s),
		},
		{
			Name: "id_pres_str", Params: []ir.ParamDecl{{Name: "x", Type: ir.TJsonPresence(str16), Span: s}}, Return: ir.TJsonPresence(str16), Export: true, Span: s,
			Body: ir.EVar("x", ir.TJsonPresence(str16), s),
		},
		// 3. StrTrim whitespace parity (Unicode White_Space only)
		{
			Name: "do_trim", Params: []ir.ParamDecl{{Name: "s", Type: str64, Span: s}}, Return: str64, Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrTrim, Target: ir.EVar("s", str64, s), Type: str64, Span: s},
		},
		// 4. ExprUnary with Args[0] operand fallback (and Duration abs)
		{
			Name: "unary_args_neg", Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: s}}, Return: ir.TInt64(), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNeg, Args: []*ir.Expr{ir.EVar("x", ir.TInt64(), s)}, Type: ir.TInt64(), Span: s},
		},
		{
			Name: "unary_args_not", Params: []ir.ParamDecl{{Name: "b", Type: ir.TBool(), Span: s}}, Return: ir.TBool(), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNot, Args: []*ir.Expr{ir.EVar("b", ir.TBool(), s)}, Type: ir.TBool(), Span: s},
		},
		{
			Name: "unary_args_bitnot", Params: []ir.ParamDecl{{Name: "x", Type: ir.TUInt8(), Span: s}}, Return: ir.TUInt8(), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpBitNot, Args: []*ir.Expr{ir.EVar("x", ir.TUInt8(), s)}, Span: s},
		},
		{
			Name: "unary_args_abs_dur", Params: []ir.ParamDecl{{Name: "d", Type: ir.TDuration(ir.TimeMS), Span: s}}, Return: ir.TDuration(ir.TimeMS), Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpAbs, Args: []*ir.Expr{ir.EVar("d", ir.TDuration(ir.TimeMS), s)}, Span: s},
		},
	}

	if _, diags := ir.Verify(p); diags.HasErrors() {
		t.Fatalf("gen3 program failed verify: %v", diags)
	}

	// Reference eval checks
	evPeekElem, err := eval.EvalFunc(p, "pq_peek_elem", nil, nil)
	if err != nil || !evPeekElem.Value.IsSome || evPeekElem.Value.Inner.Kind != eval.ValInt || evPeekElem.Value.Inner.IntVal != 200 {
		t.Fatalf("eval pq_peek_elem: %+v err=%v", evPeekElem, err)
	}
	evPeekPair, err := eval.EvalFunc(p, "pq_peek_pair", nil, nil)
	if err != nil || !evPeekPair.Value.IsSome || evPeekPair.Value.Inner.Kind != eval.ValTuple || evPeekPair.Value.Inner.Elems[0].IntVal != 200 || evPeekPair.Value.Inner.Elems[1].IntVal != 5 {
		t.Fatalf("eval pq_peek_pair: %+v err=%v", evPeekPair, err)
	}
	evPopElemPair, err := eval.EvalFunc(p, "pq_pop_elem_pair", nil, nil)
	if err != nil || evPopElemPair.Value.Elems[0].Inner.IntVal != 200 {
		t.Fatalf("eval pq_pop_elem_pair: %+v err=%v", evPopElemPair, err)
	}
	evPopPrioPair, err := eval.EvalFunc(p, "pq_pop_prio_pair", nil, nil)
	if err != nil || evPopPrioPair.Value.Elems[0].Inner.Elems[0].IntVal != 200 || evPopPrioPair.Value.Elems[0].Inner.Elems[1].IntVal != 5 {
		t.Fatalf("eval pq_pop_prio_pair: %+v err=%v", evPopPrioPair, err)
	}
	evPopOptPairElem, err := eval.EvalFunc(p, "pq_pop_opt_pair_elem", nil, nil)
	if err != nil || !evPopOptPairElem.Value.IsSome || evPopOptPairElem.Value.Inner.Elems[0].IntVal != 200 {
		t.Fatalf("eval pq_pop_opt_pair_elem: %+v err=%v", evPopOptPairElem, err)
	}
	evPopOptPairPrio, err := eval.EvalFunc(p, "pq_pop_opt_pair_prio", nil, nil)
	if err != nil || !evPopOptPairPrio.Value.IsSome || evPopOptPairPrio.Value.Inner.Elems[0].Elems[0].IntVal != 200 || evPopOptPairPrio.Value.Inner.Elems[0].Elems[1].IntVal != 5 {
		t.Fatalf("eval pq_pop_opt_pair_prio: %+v err=%v", evPopOptPairPrio, err)
	}
	evPopOptElem, err := eval.EvalFunc(p, "pq_pop_opt_elem", nil, nil)
	if err != nil || !evPopOptElem.Value.IsSome || evPopOptElem.Value.Inner.IntVal != 200 {
		t.Fatalf("eval pq_pop_opt_elem: %+v err=%v", evPopOptElem, err)
	}
	evPopOptPrio, err := eval.EvalFunc(p, "pq_pop_opt_prio", nil, nil)
	if err != nil || !evPopOptPrio.Value.IsSome || evPopOptPrio.Value.Inner.Elems[0].IntVal != 200 || evPopOptPrio.Value.Inner.Elems[1].IntVal != 5 {
		t.Fatalf("eval pq_pop_opt_prio: %+v err=%v", evPopOptPrio, err)
	}

	for _, tc := range []struct {
		w    int64
		want int64
	}{{0, -1}, {1, -2}, {2, 42}} {
		r, err := eval.EvalFunc(p, "jlit_pres_match", []eval.Value{eval.Int64Val(tc.w)}, nil)
		if err != nil || r.Value.IntVal != tc.want {
			t.Fatalf("eval jlit_pres_match(%d): %+v err=%v", tc.w, r, err)
		}
	}
	if r, err := eval.EvalFunc(p, "jlit_pres_unannotated_missing", nil, nil); err != nil || r.Value.IntVal != 11 {
		t.Fatalf("eval jlit_pres_unannotated_missing: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(p, "jlit_pres_obj_field", nil, nil); err != nil || !r.Value.IsSome || r.Value.Inner.IntVal != 9 {
		t.Fatalf("eval jlit_pres_obj_field: %+v err=%v", r, err)
	}
	evObjEnc, err := eval.EvalFunc(p, "jlit_obj_encode", nil, nil)
	if err != nil || !evObjEnc.Value.IsOk {
		t.Fatalf("eval jlit_obj_encode: %+v err=%v", evObjEnc, err)
	}

	trimInputs := []string{
		"\x1c\x1d\x1e\x1fhello\x1c\x1d\x1e\x1f",
		"\ufeffhello\ufeff",
		"\u0085\u00a0\u1680\u2000\u200a\u2028\u2029\u202f\u205f\u3000 \t\n\v\f\rhi\u0085\u3000",
	}
	wantTrims := make([]string, len(trimInputs))
	for i, in := range trimInputs {
		r, err := eval.EvalFunc(p, "do_trim", []eval.Value{eval.StringVal(in)}, nil)
		if err != nil {
			t.Fatalf("eval do_trim[%d]: %v", i, err)
		}
		wantTrims[i] = r.Value.StrVal
	}

	if r, err := eval.EvalFunc(p, "unary_args_neg", []eval.Value{eval.Int64Val(-7)}, nil); err != nil || r.Value.IntVal != 7 {
		t.Fatalf("eval unary_args_neg: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(p, "unary_args_not", []eval.Value{eval.BoolVal(true)}, nil); err != nil || r.Value.BoolVal {
		t.Fatalf("eval unary_args_not: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(p, "unary_args_bitnot", []eval.Value{eval.UInt8Val(0x0f)}, nil); err != nil || r.Value.UintVal != 0xf0 {
		t.Fatalf("eval unary_args_bitnot: %+v err=%v", r, err)
	}
	if r, err := eval.EvalFunc(p, "unary_args_abs_dur", []eval.Value{eval.DurationVal(-500, ir.TimeMS)}, nil); err != nil || r.Value.IntVal != 500 {
		t.Fatalf("eval unary_args_abs_dur: %+v err=%v", r, err)
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runPyPortable(t, out.Py, `
pe = M.id_opt_i64(M.pq_peek_elem())
pp = M.id_opt_pair(M.pq_peek_pair())
pep = M.pq_pop_elem_pair()
M.id_opt_i64(pep[0])
ppp = M.pq_pop_prio_pair()
M.id_opt_pair(ppp[0])
pope = M.pq_pop_opt_pair_elem()
popp = M.pq_pop_opt_pair_prio()
poe = M.id_opt_i64(M.pq_pop_opt_elem())
pop = M.id_opt_pair(M.pq_pop_opt_prio())
pte = M.id_opt_tup(M.pq_tup_peek_elem())
ptp = M.pq_tup_peek_pair()

pm = M.id_pres_i64(M.jlit_pres_missing())
pn = M.id_pres_i64(M.jlit_pres_null())
pv = M.id_pres_i64(M.jlit_pres_num())
pb = M.id_pres_bool(M.jlit_pres_bool())
ps = M.id_pres_str(M.jlit_pres_str())
pm0 = M.jlit_pres_match(0)
pm1 = M.jlit_pres_match(1)
pm2 = M.jlit_pres_match(2)
pum = M.jlit_pres_unannotated_missing()
pof = M.jlit_pres_obj_field()
enc = M.jlit_obj_encode()

t0 = M.do_trim("\x1c\x1d\x1e\x1fhello\x1c\x1d\x1e\x1f")
t1 = M.do_trim("\ufeffhello\ufeff")
t2 = M.do_trim("\u0085\u00a0\u1680\u2000\u200a\u2028\u2029\u202f\u205f\u3000 \t\n\v\f\rhi\u0085\u3000")

uneg = M.unary_args_neg(-7)
unot = M.unary_args_not(True)
ubn = M.unary_args_bitnot(0x0f)
udur = M.unary_args_abs_dur(M.FariDuration(value=-500, unit="ms"))

print(json.dumps({
    "pe": pe.value,
    "pp": [pp.value[0], pp.value[1]],
    "pep": pep[0].value,
    "ppp": [ppp[0].value[0], ppp[0].value[1]],
    "pope": pope.value[0],
    "popp": [popp.value[0][0], popp.value[0][1]],
    "poe": poe.value,
    "pop": [pop.value[0], pop.value[1]],
    "pte": [pte.value[0], pte.value[1]],
    "ptp": [ptp.value[0][0], ptp.value[0][1], ptp.value[1]],
    "presStates": [pm.state, pn.state, pv.state, pv.value, pb.state, pb.value, ps.state, ps.value],
    "presMatch": [pm0, pm1, pm2, pum, pof.value],
    "enc": enc.value if enc.ok else "ERR",
    "trims": [t0, t1, t2],
    "unary": [uneg, unot, ubn, udur.value],
}))
`)
	var got struct {
		PE         int64    `json:"pe"`
		PP         []int64  `json:"pp"`
		PEP        int64    `json:"pep"`
		PPP        []int64  `json:"ppp"`
		POPE       int64    `json:"pope"`
		POPP       []int64  `json:"popp"`
		POE        int64    `json:"poe"`
		POP        []int64  `json:"pop"`
		PTE        []any    `json:"pte"`
		PTP        []any    `json:"ptp"`
		PresStates []any    `json:"presStates"`
		PresMatch  []int64  `json:"presMatch"`
		Enc        string   `json:"enc"`
		Trims      []string `json:"trims"`
		Unary      []any    `json:"unary"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.PE != 200 || got.PEP != 200 || got.POPE != 200 || got.POE != 200 {
		t.Fatalf("Python PQueue elem shapes mismatch: %+v", got)
	}
	if len(got.PP) != 2 || got.PP[0] != 200 || got.PP[1] != 5 ||
		len(got.PPP) != 2 || got.PPP[0] != 200 || got.PPP[1] != 5 ||
		len(got.POPP) != 2 || got.POPP[0] != 200 || got.POPP[1] != 5 ||
		len(got.POP) != 2 || got.POP[0] != 200 || got.POP[1] != 5 {
		t.Fatalf("Python PQueue (elem,prio) shapes mismatch: %+v", got)
	}
	if len(got.PTE) != 2 || got.PTE[0] != float64(7) || got.PTE[1] != "job" ||
		len(got.PTP) != 3 || got.PTP[0] != float64(7) || got.PTP[1] != "job" || got.PTP[2] != float64(3) {
		t.Fatalf("Python PQueue tuple-elem peek mismatch: %+v", got)
	}
	if len(got.PresMatch) != 5 || got.PresMatch[0] != -1 || got.PresMatch[1] != -2 || got.PresMatch[2] != 42 || got.PresMatch[3] != 11 || got.PresMatch[4] != 9 {
		t.Fatalf("Python JsonPresence match mismatch: %+v", got.PresMatch)
	}
	if got.Enc != evObjEnc.Value.Inner.StrVal {
		t.Fatalf("Python JsonObject encode mismatch: got %q want %q", got.Enc, evObjEnc.Value.Inner.StrVal)
	}
	for i := range wantTrims {
		if got.Trims[i] != wantTrims[i] {
			t.Fatalf("Python trim[%d] mismatch: got %q want %q", i, got.Trims[i], wantTrims[i])
		}
	}
	if len(got.Unary) != 4 || got.Unary[0] != float64(7) || got.Unary[1] != false || got.Unary[2] != float64(0xf0) || got.Unary[3] != float64(500) {
		t.Fatalf("Python unary Args[0] mismatch: %+v", got.Unary)
	}
}

func TestGen5UntypedInferExprAndJsonMissingParityPython(t *testing.T) {
	s := ir.Span{File: "gen5_parity.fari", Start: ir.Pos{Line: 1, Col: 1}}
	str16 := ir.TUtf8(0, 16)
	str64 := ir.TUtf8(0, 64)
	str256 := ir.TUtf8(0, 256)
	i64 := func(v int64) *ir.Expr { return ir.EInt(v, ir.TInt64(), s) }
	untypedRec := func() *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprRecord, TypeName: "Rec",
			Fields: []ir.FieldInit{
				{Name: "id", Value: i64(9007199254740993), Span: s},
				{Name: "opt", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(str16), Span: s}, Span: s},
			},
			Span: s, // Type intentionally nil
		}
	}
	untypedChoice := func() *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprChoice, TypeName: "Event", Variant: "Tick",
			Args: []*ir.Expr{i64(9007199254740993)},
			Span: s, // Type intentionally nil
		}
	}
	untypedSeqBytes := func() *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprSeqLit, Capacity: 1,
			Args: []*ir.Expr{{Kind: ir.ExprConst, ConstKind: ir.ConstBytes, BytesVal: []byte{0x0a, 0x0b}, Type: ir.TBytes(0, 4), Span: s}},
			Span: s, // Type intentionally nil
		}
	}

	p := ir.NewProgram("gen5_parity")
	p.Types = []ir.TypeDecl{
		{
			Name: "Rec", Span: s,
			Body: &ir.Type{
				Kind: ir.TypeRecord,
				Fields: []ir.FieldDecl{
					{Name: "id", JsonName: "item_id", Type: ir.TInt64(), Span: s},
					{Name: "opt", OmitIfMissing: true, Type: ir.TOption(str16), Span: s},
				},
			},
		},
		{
			Name: "Event", Span: s,
			Body: &ir.Type{
				Kind: ir.TypeChoice,
				Variants: []ir.VariantDecl{
					{Name: "Tick", Tag: 1, Fields: []ir.FieldDecl{{Name: "n", Type: ir.TInt64(), Span: s}}, Span: s},
				},
			},
		},
		{
			Name: "PresRec", Span: s,
			Body: &ir.Type{
				Kind: ir.TypeRecord,
				Fields: []ir.FieldDecl{
					{Name: "present", Type: ir.TInt64(), Span: s},
					{Name: "miss", Type: ir.TJsonPresence(ir.TInt64()), Span: s},
				},
			},
		},
	}
	resStr := ir.TResult(str256, str64)
	jvT := ir.TJsonValue(8, 128)
	p.Functions = []ir.FuncDecl{
		{
			Name: "enc_untyped_rec", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: untypedRec(), Type: resStr, Span: s},
		},
		{
			Name: "enc_jlit_untyped_rec", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{
					Kind: ir.ExprJsonLit, JsonKind: ir.JsonObject,
					Fields: []ir.FieldInit{{Name: "rec", Value: untypedRec(), Span: s}},
					Type:   jvT, Span: s,
				},
				Type: resStr, Span: s,
			},
		},
		{
			Name: "enc_untyped_choice", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: untypedChoice(), Type: resStr, Span: s},
		},
		{
			Name: "enc_untyped_seq_bytes", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: untypedSeqBytes(), Type: resStr, Span: s},
		},
		{
			Name: "enc_untyped_result_ok", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{Kind: ir.ExprResultOk, Value: i64(9007199254740993), Span: s},
				Type:  resStr, Span: s,
			},
		},
		{
			Name: "enc_untyped_result_err", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{Kind: ir.ExprResultErr, Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: "boom", Type: str16, Span: s}, Span: s},
				Type:  resStr, Span: s,
			},
		},
		{
			Name: "enc_untyped_json_op", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: i64(7), Span: s},
				Type:  resStr, Span: s,
			},
		},
		{
			Name: "enc_if_diverge_then", Params: []ir.ParamDecl{{Name: "flag", Type: ir.TBool(), Span: s}}, Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EVar("flag", ir.TBool(), s),
					Then: &ir.Expr{
						Kind:  ir.ExprReturn,
						Value: &ir.Expr{Kind: ir.ExprResultOk, Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: "{\"early\":1}", Type: str256, Span: s}, Type: resStr, Span: s},
						Span:  s,
					},
					Else: untypedRec(),
					Span: s, // Type intentionally nil
				},
				Type: resStr, Span: s,
			},
		},
		{
			Name: "enc_seq_missing", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{
					Kind: ir.ExprSeqLit, Capacity: 3,
					Args: []*ir.Expr{
						{Kind: ir.ExprJsonLit, JsonKind: ir.JsonMissing, Type: ir.TJsonPresence(ir.TInt64()), Span: s},
						{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNull, Type: ir.TJsonPresence(ir.TInt64()), Span: s},
						{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNumber, Value: i64(42), Type: ir.TJsonPresence(ir.TInt64()), Span: s},
					},
					Type: ir.TSeq(ir.TJsonPresence(ir.TInt64()), 0, 3), Span: s,
				},
				Type: resStr, Span: s,
			},
		},
		{
			Name: "enc_top_missing", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonMissing, Type: ir.TJsonPresence(ir.TInt64()), Span: s},
				Type:  resStr, Span: s,
			},
		},
		{
			Name: "enc_map_missing", Params: []ir.ParamDecl{{Name: "m", Type: ir.TMap(str16, ir.TJsonPresence(ir.TInt64()), 2), Span: s}}, Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: ir.EVar("m", ir.TMap(str16, ir.TJsonPresence(ir.TInt64()), 2), s),
				Type:  resStr, Span: s,
			},
		},
		{
			Name: "enc_rec_missing_omitted", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{
					Kind: ir.ExprRecord, TypeName: "PresRec",
					Fields: []ir.FieldInit{
						{Name: "present", Value: i64(7), Span: s},
						{Name: "miss", Value: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonMissing, Type: ir.TJsonPresence(ir.TInt64()), Span: s}, Span: s},
					},
					Span: s,
				},
				Type: resStr, Span: s,
			},
		},
	}

	if _, diags := ir.Verify(p); diags.HasErrors() {
		t.Fatalf("gen5 program failed verify: %v", diags)
	}

	checkEval := func(fn string, args ...eval.Value) string {
		r, err := eval.EvalFunc(p, fn, args, nil)
		if err != nil || !r.Value.IsOk {
			t.Fatalf("eval %s: %+v err=%v", fn, r, err)
		}
		return r.Value.Inner.StrVal
	}
	mapVal := eval.Value{
		Kind: eval.ValMap, Cap: 2,
		Entries: []eval.MapEntry{{Key: eval.StringVal("k"), Value: eval.JsonPresenceMissing()}},
	}
	wants := map[string]string{
		"untypedRec":    checkEval("enc_untyped_rec"),
		"jlitRec":       checkEval("enc_jlit_untyped_rec"),
		"untypedChoice": checkEval("enc_untyped_choice"),
		"untypedSeq":    checkEval("enc_untyped_seq_bytes"),
		"untypedOk":     checkEval("enc_untyped_result_ok"),
		"untypedErr":    checkEval("enc_untyped_result_err"),
		"untypedJop":    checkEval("enc_untyped_json_op"),
		"ifFalse":       checkEval("enc_if_diverge_then", eval.BoolVal(false)),
		"ifTrue":        checkEval("enc_if_diverge_then", eval.BoolVal(true)),
		"seqMissing":    checkEval("enc_seq_missing"),
		"topMissing":    checkEval("enc_top_missing"),
		"mapMissing":    checkEval("enc_map_missing", mapVal),
		"recOmitted":    checkEval("enc_rec_missing_omitted"),
	}

	out, err := emitpy.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runPyPortable(t, out.Py, `
m = M._fari_map_put(M._fari_map_new(2), "k", M.FariJsonPresence(state="missing"), 2, "plain", None)
def unwrap(r):
    assert r.ok, f"unexpected err: {r}"
    return r.value
print(json.dumps({
    "untypedRec": unwrap(M.enc_untyped_rec()),
    "jlitRec": unwrap(M.enc_jlit_untyped_rec()),
    "untypedChoice": unwrap(M.enc_untyped_choice()),
    "untypedSeq": unwrap(M.enc_untyped_seq_bytes()),
    "untypedOk": unwrap(M.enc_untyped_result_ok()),
    "untypedErr": unwrap(M.enc_untyped_result_err()),
    "untypedJop": unwrap(M.enc_untyped_json_op()),
    "ifFalse": unwrap(M.enc_if_diverge_then(False)),
    "ifTrue": unwrap(M.enc_if_diverge_then(True)),
    "seqMissing": unwrap(M.enc_seq_missing()),
    "topMissing": unwrap(M.enc_top_missing()),
    "mapMissing": unwrap(M.enc_map_missing(m)),
    "recOmitted": unwrap(M.enc_rec_missing_omitted()),
}))
`)
	var got map[string]string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	for k, want := range wants {
		if got[k] != want {
			t.Fatalf("Python Gen5 mismatch on %s: got %q want %q", k, got[k], want)
		}
	}
}
