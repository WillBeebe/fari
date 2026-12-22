package emitjs_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestGen2FloatDivSignNaNCompareAndConstProfileParityGJS(t *testing.T) {
	s := sp("gen2_float.fari", 1, 1)
	p := ir.NewProgram("gen2_float")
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

	// Cross-check verified program directly against eval.EvalFunc.
	if _, err := eval.EvalFunc(p, "div_nan_allow_inf_reject", []eval.Value{
		eval.Float64Val(0.0, *fAllowInfRej.Float), eval.Float64Val(0.0, *fAllowInfRej.Float),
	}, nil); err == nil {
		t.Fatalf("expected eval div_nan_allow_inf_reject(0,0) to trap")
	}
	if _, err := eval.EvalFunc(p, "div_default_reject", []eval.Value{
		eval.Float64Val(1.0, *fDefRej.Float), eval.Float64Val(0.0, *fDefRej.Float),
	}, nil); err == nil {
		t.Fatalf("expected eval div_default_reject(1,0) to trap")
	}
	evNegInf, err := eval.EvalFunc(p, "div_allow_all", []eval.Value{
		eval.Float64Val(1.0, *fAllowAll.Float), eval.Float64Val(math.Copysign(0, -1), *fAllowAll.Float),
	}, nil)
	if err != nil || !math.IsInf(evNegInf.Value.FloatVal, -1) {
		t.Fatalf("expected eval 1.0/(-0.0) == -Inf, got %+v err=%v", evNegInf, err)
	}
	evConst, err := eval.EvalFunc(p, "const_inherits_profile", nil, nil)
	if err != nil || !math.IsNaN(evConst.Value.Elems[0].FloatVal) || !math.IsInf(evConst.Value.Elems[1].FloatVal, 1) || !math.Signbit(evConst.Value.Elems[2].FloatVal) {
		t.Fatalf("unexpected eval const_inherits_profile: %+v err=%v", evConst, err)
	}
	evCmpCanon, err := eval.EvalFunc(p, "nan_cmp_canonical", []eval.Value{
		eval.Float64Val(math.NaN(), *fCanon.Float), eval.Float64Val(1.0, *fCanon.Float),
	}, nil)
	if err != nil {
		t.Fatalf("eval nan_cmp_canonical: %v", err)
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runGJSPortable(t, out.JS, `
let c00 = "";
try { M.div_nan_allow_inf_reject(0.0, 0.0); } catch (e) { c00 = e.code; }
let c10 = "";
try { M.div_default_reject(1.0, 0.0); } catch (e) { c10 = e.code; }
const negInf = M.div_allow_all(1.0, -0.0);
const posInf = M.div_allow_all(-1.0, -0.0);
const ci = M.const_inherits_profile();
const ciNegInf = M.div_allow_all(1.0, ci[2]);
const cmpCanon = M.nan_cmp_canonical(Number.NaN, 1.0);
print(JSON.stringify({
  c00, c10,
  negInf: negInf === -Infinity,
  posInf: posInf === Infinity,
  ci: [Number.isNaN(ci[0]), ci[1] === Infinity, ciNegInf === -Infinity],
  cmpCanon,
}));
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
		t.Fatalf("JS float div/const parity mismatch: %+v", got)
	}
	for i, el := range evCmpCanon.Value.Elems {
		if got.CmpCanon[i] != el.BoolVal {
			t.Fatalf("nan_cmp_canonical[%d]: JS=%v eval=%v", i, got.CmpCanon[i], el.BoolVal)
		}
	}

	// Verify runtime _fariFloatRel under NaN=allow matches eval/arith.go:309-314 & eval/value.go:897-900.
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
	// Run emitted runtime helper directly in live GJS (stripping ESM export keyword).
	rtMod := append([]byte(nil), out.JS...)
	rtMod = append(rtMod, []byte("\nexport const __test_float_rel = _fariFloatRel;\n")...)
	allowRaw := runGJSPortable(t, rtMod, `
print(JSON.stringify([
  M.__test_float_rel(">", Number.NaN, 1.0, "allow"),
  M.__test_float_rel("<", Number.NaN, 1.0, "allow"),
  M.__test_float_rel(">=", Number.NaN, 1.0, "allow"),
  M.__test_float_rel("<=", Number.NaN, 1.0, "allow"),
  M.__test_float_rel("==", Number.NaN, 1.0, "allow"),
  M.__test_float_rel("!=", Number.NaN, 1.0, "allow"),
  M.__test_float_rel("==", Number.NaN, Number.NaN, "allow"),
  M.__test_float_rel("!=", Number.NaN, Number.NaN, "allow"),
]));
`)
	var gotAllow []bool
	if err := json.Unmarshal([]byte(allowRaw), &gotAllow); err != nil {
		t.Fatalf("unmarshal allow (%s): %v", allowRaw, err)
	}
	for i, want := range wantAllow {
		if gotAllow[i] != want {
			t.Fatalf("_fariFloatRel allow[%d]: JS=%v want=%v", i, gotAllow[i], want)
		}
	}
}

func TestGen2RegexSplitHexAndFailClosedPatternParityGJS(t *testing.T) {
	s := sp("gen2_re_split.fari", 1, 1)
	p := ir.NewProgram("gen2_re_split")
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
	evCapErr, err := eval.EvalFunc(p, "cap_result_bound", []eval.Value{eval.StringVal("aaaa")}, nil)
	if err != nil || evCapErr.Value.IsOk {
		t.Fatalf("expected eval cap_result_bound Err, got %+v err=%v", evCapErr, err)
	}
	evRe, err := eval.EvalFunc(p, "re2_checks", []eval.Value{eval.StringVal("abc\n"), eval.StringVal("\u0663")}, nil)
	if err != nil {
		t.Fatalf("eval re2_checks: %v", err)
	}
	evSpOk, err := eval.EvalFunc(p, "split_prop", []eval.Value{eval.StringVal("a,b")}, nil)
	if err != nil || !evSpOk.Value.IsOk {
		t.Fatalf("eval split_prop ok: %+v err=%v", evSpOk, err)
	}
	evSpMany, err := eval.EvalFunc(p, "split_prop", []eval.Value{eval.StringVal("a,b,c")}, nil)
	if err != nil || evSpMany.Value.IsOk {
		t.Fatalf("eval split_prop many: %+v err=%v", evSpMany, err)
	}
	evHexWS, err := eval.EvalFunc(p, "hex_dec", []eval.Value{eval.StringVal(" 61 ")}, nil)
	if err != nil || evHexWS.Value.IsOk {
		t.Fatalf("eval hex_dec ws: %+v err=%v", evHexWS, err)
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runGJSPortable(t, out.JS, `
const ce = M.cap_email("ab@cd");
const cb = M.cap_result_bound("aaaa");
const reBad = M.re2_checks("abc\n", "\u0663");
const reGood = M.re2_checks("abc", "123");
const spOk = M.split_prop("a,b");
const spMany = M.split_prop("a,b,c");
const spLong = M.split_prop("abcde,f");
const hxWs = M.hex_dec(" 61 ");
const hxOk = M.hex_dec("6162");
print(JSON.stringify({
  ce: ce.value,
  cbOk: cb.ok,
  reBad, reGood,
  spOk: spOk.ok ? spOk.value : null,
  spManyOk: spMany.ok,
  spLongOk: spLong.ok,
  hxWsOk: hxWs.ok,
  hxOk: hxOk.ok ? Array.from(hxOk.value) : null,
}));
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
		HxOk     []int    `json:"hxOk"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if len(got.CE) != len(evCap.Value.Inner.Elems) || got.CE[0] != "ab@cd" || got.CE[1] != "ab" || got.CE[2] != "cd" {
		t.Fatalf("JS cap_email mismatch: JS=%v eval=%v", got.CE, evCap.Value.Inner.Elems)
	}
	if got.CBOk || got.SpManyOk || got.SpLongOk || got.HxWsOk || len(got.SpOk) != 2 || got.SpOk[0] != "a" || got.SpOk[1] != "b" || len(got.HxOk) != 2 || got.HxOk[0] != 0x61 {
		t.Fatalf("JS split/hex/cap_bound mismatch: %+v", got)
	}
	if got.ReBad[0] != evRe.Value.Elems[0].BoolVal || got.ReBad[1] != evRe.Value.Elems[1].BoolVal ||
		got.ReBad[2] != evRe.Value.Elems[2].StrVal || got.ReBad[3] != evRe.Value.Elems[3].StrVal ||
		got.ReGood[0] != true || got.ReGood[1] != true {
		t.Fatalf("JS RE2 mismatch: bad=%v good=%v eval=%+v", got.ReBad, got.ReGood, evRe.Value.Elems)
	}

	// Negative fail-closed regex test: invalid JS group name (?P<1a>x) fails at exact span.
	badSpan := sp("bad_re.fari", 7, 13)
	pBad := ir.NewProgram("bad_re")
	pBad.Functions = []ir.FuncDecl{{
		Name: "bad_grp", Export: true,
		Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 16), Span: s}},
		Return: ir.TBool(),
		Body:   &ir.Expr{Kind: ir.ExprRegexOp, RegexOp: ir.RegexMatch, Pattern: `(?P<1a>x)`, MaxInputBytes: 16, MaxSteps: 32, Args: []*ir.Expr{ir.EVar("s", ir.TUtf8(0, 16), s)}, Type: ir.TBool(), Span: badSpan},
		Span:   s,
	}}
	badOut, badErr := emitjs.EmitDefault(pBad)
	if badErr == nil || len(badOut.JS) > 0 {
		t.Fatalf("expected EmitDefault to reject (?P<1a>x), err=%v len=%d", badErr, len(badOut.JS))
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

func TestGen2JsonNormativeWireNestedBoundsGetFieldAndDynamicPresenceGJS(t *testing.T) {
	s := sp("gen2_json.fari", 1, 1)
	p := ir.NewProgram("gen2_json")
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
	evNestedBad, err := eval.EvalFunc(p, "decode_nested_jv", []eval.Value{eval.StringVal(`{"v":[[[[1]]]]}`)}, nil)
	if err != nil || evNestedBad.Value.IsOk {
		t.Fatalf("expected eval decode_nested_jv to fail depth bound, got %+v err=%v", evNestedBad, err)
	}
	evGFMiss, err := eval.EvalFunc(p, "get_field_and_dyn_pres", []eval.Value{eval.StringVal(`{"x":42}`), eval.StringVal("missing")}, nil)
	if err != nil || !evGFMiss.Value.IsOk || evGFMiss.Value.Inner.Elems[0].Json.Kind != ir.JsonNull || evGFMiss.Value.Inner.Elems[1].IntVal != -1 {
		t.Fatalf("unexpected eval get_field missing: %+v err=%v", evGFMiss, err)
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runGJSPortable(t, out.JS, `
const wireVal = {
  i64: 9007199254740993n,
  i64min: -9223372036854775808n,
  u64max: 18446744073709551615n,
  fx: { kind: "fixed", value: 1234n, scale: 2, precision: 10 },
  ts: { kind: "timestamp", value: 1700000000n, unit: "ms" },
  raw: new Uint8Array([0x61, 0x62]),
  c1: { tag: "Plain", __tag: 1, val: 7n },
  c2: (() => { const o = M.decode_choice('{"n":9007199254740993,"tag":"my-tag","variant":"Tagged"}'); return o.value; })(),
};
const enc = M.encode_wire(wireVal);
const rt = M.decode_wire(enc.value);
const badTagOnly = M.decode_choice('{"tag":"Plain","val":7}');
const badTagAlias = M.decode_choice('{"variant":"Plain","tag":"alias","val":7}');
const badStrInt = M.decode_choice('{"variant":"Plain","val":"7"}');
const resEnc = M.encode_res({ ok: true, value: 9007199254740993n });
const resDecOk = M.decode_res(resEnc.value);
const resDecErr = M.decode_res('{"err":"boom"}');
const resDecBad = M.decode_res('{"ok":1,"err":"x"}');
const nestBadDepth = M.decode_nested_jv('{"v":[[[[1]]]]}');
const nestBadNodes = M.decode_nested_jv('{"v":[1,2,3,4]}');
const nestOk = M.decode_nested_jv('{"v":[1,2]}');
const gfMiss = M.get_field_and_dyn_pres('{"x":42}', 'missing');
const gfNull = M.get_field_and_dyn_pres('{"x":null}', 'x');
const gfHit = M.get_field_and_dyn_pres('{"x":42}', 'x');
const gfNonObj = M.get_field_and_dyn_pres('null', 'x');
const decFromJV = M.decode_from_jv(gfHit.value[0]); // non-choice should Err cleanly
const jvChoice = M.decode_jv('{"variant":"Plain","val":9007199254740993}');
const decFromJVOk = M.decode_from_jv(jvChoice.value);
print(JSON.stringify({
  enc: enc.value,
  rtI64: rt.ok ? rt.value.i64.toString() : "ERR",
  rtC2Tag: rt.ok ? rt.value.c2.tag : "ERR",
  badTagOnlyOk: badTagOnly.ok,
  badTagAliasOk: badTagAlias.ok,
  badStrIntOk: badStrInt.ok,
  resEnc: resEnc.value,
  resDecOkVal: resDecOk.ok && resDecOk.value.ok ? resDecOk.value.value.toString() : "ERR",
  resDecErrVal: resDecErr.ok && !resDecErr.value.ok ? resDecErr.value.error : "ERR",
  resDecBadOk: resDecBad.ok,
  nestBadDepthOk: nestBadDepth.ok,
  nestBadNodesOk: nestBadNodes.ok,
  nestOk: nestOk.ok,
  gfMiss: [gfMiss.value[0].kind, gfMiss.value[1].toString()],
  gfNull: [gfNull.value[0].kind, gfNull.value[1].toString()],
  gfHit: [gfHit.value[0].kind, gfHit.value[1].toString()],
  gfNonObj: [gfNonObj.value[0].kind, gfNonObj.value[1].toString()],
  decFromJVErr: !decFromJV.ok,
  decFromJVOk: decFromJVOk.ok ? decFromJVOk.value.val.toString() : "ERR",
}));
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
		DecFromJVErr   bool     `json:"decFromJVErr"`
		DecFromJVOk    string   `json:"decFromJVOk"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.Enc != evEnc.Value.Inner.StrVal {
		t.Fatalf("JS json_encode != eval:\nJS:   %s\neval: %s", got.Enc, evEnc.Value.Inner.StrVal)
	}
	if got.ResEnc != evResEnc.Value.Inner.StrVal {
		t.Fatalf("JS Result json_encode != eval:\nJS:   %s\neval: %s", got.ResEnc, evResEnc.Value.Inner.StrVal)
	}
	if got.RtI64 != "9007199254740993" || got.RtC2Tag != "my-tag" ||
		got.BadTagOnlyOk || got.BadTagAliasOk || got.BadStrIntOk ||
		got.ResDecOkVal != "9007199254740993" || got.ResDecErrVal != "boom" || got.ResDecBadOk ||
		got.NestBadDepthOk || got.NestBadNodesOk || !got.NestOk ||
		got.GFMiss[0] != "null" || got.GFMiss[1] != "-1" ||
		got.GFNull[0] != "null" || got.GFNull[1] != "0" ||
		got.GFHit[0] != "number" || got.GFHit[1] != "42" ||
		got.GFNonObj[0] != "null" || got.GFNonObj[1] != "-1" ||
		!got.DecFromJVErr || got.DecFromJVOk != "9007199254740993" {
		t.Fatalf("JS JSON hardening mismatch: %+v", got)
	}
}

func TestGen2CastTrapScopingMapFoldClosureAndEvalOrderGJS(t *testing.T) {
	s := sp("gen2_eval_order.fari", 1, 1)
	p := ir.NewProgram("gen2_eval_order")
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

	evShadow, err := eval.EvalFunc(p, "shadow_fn_name", []eval.Value{eval.Int64Val(5)}, nil)
	if err != nil || evShadow.Value.IntVal != 30 {
		t.Fatalf("eval shadow_fn_name: %+v err=%v", evShadow, err)
	}
	evCastProp, err := eval.EvalFunc(p, "cast_op_prop", []eval.Value{eval.ResultErr(eval.StringVal("from_op"))}, nil)
	if err != nil || evCastProp.Value.IsOk || evCastProp.Value.Inner.StrVal != "from_op" {
		t.Fatalf("eval cast_op_prop: %+v err=%v", evCastProp, err)
	}
	if _, err := eval.EvalFunc(p, "cast_op_trap", []eval.Value{eval.Int64Val(0)}, nil); err == nil {
		t.Fatalf("expected eval cast_op_trap(0) to trap")
	}
	evUwo, err := eval.EvalFunc(p, "unwrap_or_eager_prop", []eval.Value{eval.OptionSome(eval.Int64Val(10)), eval.ResultErr(eval.StringVal("fb_err"))}, nil)
	if err != nil || evUwo.Value.IsOk || evUwo.Value.Inner.StrVal != "fb_err" {
		t.Fatalf("eval unwrap_or_eager_prop: %+v err=%v", evUwo, err)
	}
	if _, err := eval.EvalFunc(p, "left_div_before_right_if_prop", []eval.Value{eval.Int64Val(0), eval.ResultErr(eval.StringVal("right_err"))}, nil); err == nil {
		t.Fatalf("expected eval left_div_before_right_if_prop(0, err) to trap on left div-by-zero")
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runGJSPortable(t, out.JS, `
const sh = M.shadow_fn_name(5n);
const cp = M.cast_op_prop({ ok: false, error: "from_op" });
let ct = "";
try { M.cast_op_trap(0n); } catch (e) { ct = e.code; }
const uwo = M.unwrap_or_eager_prop({ tag: "some", value: 10n }, { ok: false, error: "fb_err" });
let ord = "";
try { M.left_div_before_right_if_prop(0n, { ok: false, error: "right_err" }); } catch (e) { ord = e.code; }
const mfc = M.map_fold_closure({ kind: "map", entries: [["a", 12n], ["b", 30n]] });
print(JSON.stringify({
  sh: sh.toString(),
  cpErr: !cp.ok ? cp.error : "OK",
  ct,
  uwoErr: !uwo.ok ? uwo.error : "OK",
  ord,
  mfc: mfc.toString(),
}));
`)
	var got struct {
		Sh     string `json:"sh"`
		CpErr  string `json:"cpErr"`
		CT     string `json:"ct"`
		UwoErr string `json:"uwoErr"`
		Ord    string `json:"ord"`
		Mfc    string `json:"mfc"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.Sh != "30" || got.CpErr != "from_op" || got.CT != "F5-DIV-ZERO" || got.UwoErr != "fb_err" || got.Ord != "F5-DIV-ZERO" || got.Mfc != "42" {
		t.Fatalf("JS cast/scoping/eval-order parity mismatch: %+v", got)
	}
}

func TestGen3PQueueJsonPresenceTrimAndUnaryArgsParityGJS(t *testing.T) {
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

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runGJSPortable(t, out.JS, `
const pe = M.id_opt_i64(M.pq_peek_elem());
const pp = M.id_opt_pair(M.pq_peek_pair());
const pep = M.pq_pop_elem_pair();
M.id_opt_i64(pep[0]);
const ppp = M.pq_pop_prio_pair();
M.id_opt_pair(ppp[0]);
const pope = M.pq_pop_opt_pair_elem();
const popp = M.pq_pop_opt_pair_prio();
const poe = M.id_opt_i64(M.pq_pop_opt_elem());
const pop = M.id_opt_pair(M.pq_pop_opt_prio());
const pte = M.id_opt_tup(M.pq_tup_peek_elem());
const ptp = M.pq_tup_peek_pair();

const pm = M.id_pres_i64(M.jlit_pres_missing());
const pn = M.id_pres_i64(M.jlit_pres_null());
const pv = M.id_pres_i64(M.jlit_pres_num());
const pb = M.id_pres_bool(M.jlit_pres_bool());
const ps = M.id_pres_str(M.jlit_pres_str());
const pm0 = M.jlit_pres_match(0n);
const pm1 = M.jlit_pres_match(1n);
const pm2 = M.jlit_pres_match(2n);
const pum = M.jlit_pres_unannotated_missing();
const pof = M.jlit_pres_obj_field();
const enc = M.jlit_obj_encode();

const t0 = M.do_trim("\x1c\x1d\x1e\x1fhello\x1c\x1d\x1e\x1f");
const t1 = M.do_trim("\ufeffhello\ufeff");
const t2 = M.do_trim("\u0085\u00a0\u1680\u2000\u200a\u2028\u2029\u202f\u205f\u3000 \t\n\v\f\rhi\u0085\u3000");

const uneg = M.unary_args_neg(-7n);
const unot = M.unary_args_not(true);
const ubn = M.unary_args_bitnot(0x0f);
const udur = M.unary_args_abs_dur({ kind: "duration", unit: "ms", value: -500n });

print(JSON.stringify({
  pe: pe.value.toString(),
  pp: [pp.value[0].toString(), pp.value[1].toString()],
  pep: pep[0].value.toString(),
  ppp: [ppp[0].value[0].toString(), ppp[0].value[1].toString()],
  pope: pope.value[0].toString(),
  popp: [popp.value[0][0].toString(), popp.value[0][1].toString()],
  poe: poe.value.toString(),
  pop: [pop.value[0].toString(), pop.value[1].toString()],
  pte: [pte.value[0].toString(), pte.value[1]],
  ptp: [ptp.value[0][0].toString(), ptp.value[0][1], ptp.value[1].toString()],
  presStates: [pm.state, pn.state, pv.state, pv.value.toString(), pb.state, pb.value, ps.state, ps.value],
  presMatch: [pm0.toString(), pm1.toString(), pm2.toString(), pum.toString(), pof.value.toString()],
  enc: enc.ok ? enc.value : "ERR",
  trims: [t0, t1, t2],
  unary: [uneg.toString(), unot, ubn, udur.value.toString()],
}));
`)
	var got struct {
		PE         string   `json:"pe"`
		PP         []string `json:"pp"`
		PEP        string   `json:"pep"`
		PPP        []string `json:"ppp"`
		POPE       string   `json:"pope"`
		POPP       []string `json:"popp"`
		POE        string   `json:"poe"`
		POP        []string `json:"pop"`
		PTE        []string `json:"pte"`
		PTP        []string `json:"ptp"`
		PresStates []any    `json:"presStates"`
		PresMatch  []string `json:"presMatch"`
		Enc        string   `json:"enc"`
		Trims      []string `json:"trims"`
		Unary      []any    `json:"unary"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.PE != "200" || got.PEP != "200" || got.POPE != "200" || got.POE != "200" {
		t.Fatalf("JS PQueue elem shapes mismatch: %+v", got)
	}
	if len(got.PP) != 2 || got.PP[0] != "200" || got.PP[1] != "5" ||
		len(got.PPP) != 2 || got.PPP[0] != "200" || got.PPP[1] != "5" ||
		len(got.POPP) != 2 || got.POPP[0] != "200" || got.POPP[1] != "5" ||
		len(got.POP) != 2 || got.POP[0] != "200" || got.POP[1] != "5" {
		t.Fatalf("JS PQueue (elem,prio) shapes mismatch: %+v", got)
	}
	if len(got.PTE) != 2 || got.PTE[0] != "7" || got.PTE[1] != "job" ||
		len(got.PTP) != 3 || got.PTP[0] != "7" || got.PTP[1] != "job" || got.PTP[2] != "3" {
		t.Fatalf("JS PQueue tuple-elem peek mismatch: %+v", got)
	}
	if len(got.PresMatch) != 5 || got.PresMatch[0] != "-1" || got.PresMatch[1] != "-2" || got.PresMatch[2] != "42" || got.PresMatch[3] != "11" || got.PresMatch[4] != "9" {
		t.Fatalf("JS JsonPresence match mismatch: %+v", got.PresMatch)
	}
	if got.Enc != evObjEnc.Value.Inner.StrVal {
		t.Fatalf("JS JsonObject encode mismatch: got %q want %q", got.Enc, evObjEnc.Value.Inner.StrVal)
	}
	for i := range wantTrims {
		if got.Trims[i] != wantTrims[i] {
			t.Fatalf("JS trim[%d] mismatch: got %q want %q", i, got.Trims[i], wantTrims[i])
		}
	}
	if len(got.Unary) != 4 || got.Unary[0] != "7" || got.Unary[1] != false || got.Unary[2] != float64(0xf0) || got.Unary[3] != "500" {
		t.Fatalf("JS unary Args[0] mismatch: %+v", got.Unary)
	}
}

func TestGen5UntypedInferExprAndJsonMissingParityGJS(t *testing.T) {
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
			Name: "enc_map_missing", Return: resStr, Export: true, Span: s,
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Value: &ir.Expr{
					Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut,
					Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 1, Type: ir.TMap(str16, ir.TJsonPresence(ir.TInt64()), 1), Span: s},
					Args: []*ir.Expr{
						{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: "k", Type: str16, Span: s},
						{Kind: ir.ExprJsonLit, JsonKind: ir.JsonMissing, Type: ir.TJsonPresence(ir.TInt64()), Span: s},
					},
					Type: ir.TMap(str16, ir.TJsonPresence(ir.TInt64()), 2), Span: s,
				},
				Type: resStr, Span: s,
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
		"mapMissing":    checkEval("enc_map_missing"),
		"recOmitted":    checkEval("enc_rec_missing_omitted"),
	}

	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	raw := runGJSPortable(t, out.JS, `
const unwrap = (r) => { if (!r.ok) throw "unexpected err: " + JSON.stringify(r.error); return r.value; };
print(JSON.stringify({
  untypedRec: unwrap(M.enc_untyped_rec()),
  jlitRec: unwrap(M.enc_jlit_untyped_rec()),
  untypedChoice: unwrap(M.enc_untyped_choice()),
  untypedSeq: unwrap(M.enc_untyped_seq_bytes()),
  untypedOk: unwrap(M.enc_untyped_result_ok()),
  untypedErr: unwrap(M.enc_untyped_result_err()),
  untypedJop: unwrap(M.enc_untyped_json_op()),
  ifFalse: unwrap(M.enc_if_diverge_then(false)),
  ifTrue: unwrap(M.enc_if_diverge_then(true)),
  seqMissing: unwrap(M.enc_seq_missing()),
  topMissing: unwrap(M.enc_top_missing()),
  mapMissing: unwrap(M.enc_map_missing()),
  recOmitted: unwrap(M.enc_rec_missing_omitted()),
}));
`)
	var got map[string]string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	for k, want := range wants {
		if got[k] != want {
			t.Fatalf("JS Gen5 mismatch on %s: got %q want %q", k, got[k], want)
		}
	}
}
