package emitc_test

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitc"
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

func compileAndRunC99(t *testing.T, out *emitc.Output, mainC string) string {
	t.Helper()
	cc, err := exec.LookPath("gcc")
	if err != nil {
		cc, err = exec.LookPath("cc")
		if err != nil {
			t.Skip("gcc/cc not installed")
		}
	}
	dir := t.TempDir()
	// Use an arbitrary basename ("gen_mod.h" / "gen_mod.c") to verify standalone
	// emission does not depend on a hard-coded header filename.
	hdrPath := filepath.Join(dir, "gen_mod.h")
	srcPath := filepath.Join(dir, "gen_mod.c")
	objPath := filepath.Join(dir, "gen_mod.o")
	mainPath := filepath.Join(dir, "main.c")
	binPath := filepath.Join(dir, "runner")
	if err := os.WriteFile(hdrPath, out.Header, 0o600); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if err := os.WriteFile(srcPath, out.Source, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	if err := os.WriteFile(mainPath, []byte(mainC), 0o600); err != nil {
		t.Fatalf("write main: %v", err)
	}
	flags := []string{"-std=c99", "-Wall", "-Wextra", "-Werror", "-pedantic", "-O2"}
	if raw, err := exec.Command(cc, append(append([]string{}, flags...), "-I"+dir, "-c", srcPath, "-o", objPath)...).CombinedOutput(); err != nil {
		t.Fatalf("cc compile failed: %v\n--- cc ---\n%s\n--- header ---\n%s\n--- source ---\n%s",
			err, string(raw), string(out.Header), string(out.Source))
	}
	if nm, err := exec.LookPath("nm"); err == nil {
		if raw, err := exec.Command(nm, "-u", objPath).CombinedOutput(); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				sym := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "U "))
				if sym == "" {
					continue
				}
				switch sym {
				case "memset", "memcmp", "memcpy", "__stack_chk_fail", "__GLOBAL_OFFSET_TABLE_", "_GLOBAL_OFFSET_TABLE_":
				default:
					t.Fatalf("unexpected undefined symbol %q in gen_mod.o", sym)
				}
			}
		}
	}
	// Link separate translation units (no -lm, no Go runtime).
	cmd := exec.Command(cc, append(append([]string{}, flags...), "-I"+dir, objPath, mainPath, "-o", binPath)...)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cc separate build failed: %v\n--- cc ---\n%s\n--- header ---\n%s\n--- source ---\n%s",
			err, string(raw), string(out.Header), string(out.Source))
	}
	// Also verify unity build (#include "gen_mod.h" + #include "gen_mod.c") compiles cleanly.
	unityPath := filepath.Join(dir, "unity.c")
	unityObj := filepath.Join(dir, "unity.o")
	if err := os.WriteFile(unityPath, []byte("#include \"gen_mod.h\"\n#include \"gen_mod.c\"\n"), 0o600); err != nil {
		t.Fatalf("write unity.c: %v", err)
	}
	ucmd := exec.Command(cc, append(append([]string{}, flags...), "-I"+dir, "-c", unityPath, "-o", unityObj)...)
	if raw, err := ucmd.CombinedOutput(); err != nil {
		t.Fatalf("gcc unity build failed: %v\n%s", err, string(raw))
	}
	rcmd := exec.Command(binPath)
	runOut, err := rcmd.CombinedOutput()
	if err != nil {
		t.Fatalf("runner failed: %v\n%s", err, string(runOut))
	}
	return string(runOut)
}

func evalStatusName(err error) string {
	if err == nil {
		return "OK"
	}
	code, ok := eval.ErrCodeOf(err)
	if !ok {
		return "OTHER:" + err.Error()
	}
	switch code {
	case eval.ErrInvalidInput:
		return "ERR_INVALID_INPUT"
	case eval.ErrInvalidOutput:
		return "ERR_INVALID_OUTPUT"
	case eval.ErrBoundsViolation:
		return "ERR_BOUNDS"
	case eval.ErrBudgetExceeded:
		return "ERR_BUDGET"
	case eval.ErrCallDepthExceeded:
		return "ERR_CALL_DEPTH"
	case eval.ErrOverflow:
		return "ERR_OVERFLOW"
	case eval.ErrDivByZero:
		return "ERR_DIV_BY_ZERO"
	case eval.ErrShiftOutOfRange:
		return "ERR_SHIFT_RANGE"
	case eval.ErrFloatPolicy:
		return "ERR_FLOAT_POLICY"
	case eval.ErrInvalidUTF8:
		return "ERR_INVALID_UTF8"
	case eval.ErrMatchFailed:
		return "ERR_MATCH_FAILED"
	default:
		return string(code)
	}
}

func TestEmitCAdmissionAndDeterminism(t *testing.T) {
	s := sp("admit.fari", 1, 1)

	t.Run("nil_program", func(t *testing.T) {
		if _, err := emitc.Emit(nil, emitc.Options{}); err == nil {
			t.Fatal("expected error for nil program")
		}
	})

	t.Run("invalid_prefix", func(t *testing.T) {
		p := ir.NewProgram("pure")
		p.Functions = []ir.FuncDecl{{Name: "ok", Export: true, Return: ir.TInt64(), Body: ir.EInt(1, ir.TInt64(), s), Span: s}}
		for _, bad := range []string{"_lead", "1num", "a__b", "a-b", "___"} {
			if _, err := emitc.Emit(p, emitc.Options{Prefix: bad}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
				t.Fatalf("prefix %q: expected F5-TARGET, got %v", bad, err)
			}
		}
	})

	t.Run("rejects_effectful_and_million8_and_map", func(t *testing.T) {
		pEff := ir.NewProgram("eff")
		pEff.Effects = []ir.EffectDecl{{
			Name: "net", Kind: ir.EffExternal,
			RequestType: ir.TInt64(), ResultType: ir.TInt64(),
			RequiredCapability: "net.call",
			MaxCalls:           1, MaxRequestBytes: 64, MaxResultBytes: 64, DeadlineMS: 1000,
			Delivery: ir.DeliveryAtMostOnce,
			Span:     s,
		}}
		if _, err := emitc.Emit(pEff, emitc.Options{}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
			t.Fatalf("expected F5-TARGET for effect decl, got %v", err)
		}

		pM8 := ir.NewProgram("m8")
		pM8.ABI = ir.ABI2
		pM8.Functions = []ir.FuncDecl{{
			Name: "f", Export: true,
			Return: &ir.Type{Kind: ir.TypeMillionID, Span: s},
			Body:   &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8MillionID, Args: []*ir.Expr{ir.EUInt(1, ir.TUInt32(), s)}, Type: &ir.Type{Kind: ir.TypeMillionID, Span: s}, Span: s},
			Span:   s,
		}}
		if _, err := emitc.Emit(pM8, emitc.Options{}); err == nil {
			t.Fatalf("expected rejection for Million8")
		}

		pMap := ir.NewProgram("m")
		pMap.Functions = []ir.FuncDecl{{
			Name: "f", Export: true,
			Return: ir.TMap(ir.TInt64(), ir.TInt64(), 4),
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 4, Type: ir.TMap(ir.TInt64(), ir.TInt64(), 4), Span: s},
			Span:   s,
		}}
		if _, err := emitc.Emit(pMap, emitc.Options{}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
			t.Fatalf("expected F5-TARGET for Map, got %v", err)
		}
	})

	t.Run("determinism_and_preverified", func(t *testing.T) {
		p := ir.NewProgram("det")
		p.Functions = []ir.FuncDecl{{
			Name: "inc", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: s}},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("x", ir.TInt64(), s), ir.EInt(1, ir.TInt64(), s), ir.TInt64(), s),
			Span:   s,
		}}
		o1, err := emitc.Emit(p, emitc.Options{Prefix: "demo_"})
		if err != nil {
			t.Fatalf("Emit #1: %v", err)
		}
		vr, diags := ir.Verify(p)
		if diags.HasErrors() || !vr.Valid {
			t.Fatalf("Verify: %v", diags)
		}
		o2, err := emitc.Emit(p, emitc.Options{Prefix: "demo", Verified: vr})
		if err != nil {
			t.Fatalf("Emit #2: %v", err)
		}
		if !bytes.Equal(o1.Header, o2.Header) || !bytes.Equal(o1.Source, o2.Source) {
			t.Fatal("Emit output is not deterministic")
		}
		if o1.SourceDigest != vr.SourceDigest || o1.InterfaceDigest != vr.InterfaceDigest || o1.PlanDigest != vr.PlanDigest {
			t.Fatalf("digest mismatch: got (%s,%s,%s) want (%s,%s,%s)",
				o1.SourceDigest, o1.InterfaceDigest, o1.PlanDigest, vr.SourceDigest, vr.InterfaceDigest, vr.PlanDigest)
		}
	})
}

func TestEmitCArithmeticShiftFixedFloatParity(t *testing.T) {
	s := sp("arith.fari", 1, 1)
	p := ir.NewProgram("arith")
	p.Profile.AllowFloat64 = true
	p.Profile.Float64 = ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}

	i64 := ir.TInt64()
	i8 := ir.TInt8()
	u64 := ir.TUInt64()
	fx := ir.TFixed(2, 10, ir.RoundHalfEven)
	fCanon := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven})
	fInfRej := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNAllow, Inf: ir.InfReject, Rounding: ir.RoundHalfEven})

	binFn := func(name string, typ *ir.Type, op ir.BinOp, pol ir.OverflowPolicy) ir.FuncDecl {
		return ir.FuncDecl{
			Name: name, Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: typ, Span: s}, {Name: "b", Type: typ, Span: s}},
			Return: typ,
			Body:   &ir.Expr{Kind: ir.ExprBinary, BinOp: op, Overflow: pol, Left: ir.EVar("a", typ, s), Right: ir.EVar("b", typ, s), Type: typ, Span: s},
			Span:   s,
		}
	}

	p.Functions = []ir.FuncDecl{
		binFn("add_i64", i64, ir.OpAdd, ir.OverflowChecked),
		binFn("sub_i64", i64, ir.OpSub, ir.OverflowChecked),
		binFn("mul_i64", i64, ir.OpMul, ir.OverflowChecked),
		binFn("div_i64", i64, ir.OpDiv, ir.OverflowChecked),
		binFn("div_i64_exact", i64, ir.OpDiv, ir.OverflowExact),
		binFn("mod_i64", i64, ir.OpMod, ir.OverflowChecked),
		binFn("add_i8_sat", i8, ir.OpAdd, ir.OverflowSaturating),
		binFn("div_i8_sat", i8, ir.OpDiv, ir.OverflowSaturating),
		binFn("add_u64", u64, ir.OpAdd, ir.OverflowChecked),
		binFn("sub_u64_sat", u64, ir.OpSub, ir.OverflowSaturating),
		binFn("mul_u64", u64, ir.OpMul, ir.OverflowChecked),
		binFn("shl_i64", i64, ir.OpShl, ir.OverflowChecked),
		binFn("shr_i64", i64, ir.OpShr, ir.OverflowChecked),
		binFn("mul_fx", fx, ir.OpMul, ir.OverflowChecked),
		binFn("div_fx", fx, ir.OpDiv, ir.OverflowChecked),
		binFn("div_f_infrej", fInfRej, ir.OpDiv, ir.OverflowChecked),
		{
			Name: "f_canon_gt", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fCanon, Span: s}, {Name: "b", Type: fCanon, Span: s}},
			Return: ir.TBool(),
			Body:   ir.EBinary(ir.OpGt, ir.EVar("a", fCanon, s), ir.EVar("b", fCanon, s), ir.TBool(), s),
			Span:   s,
		},
		{
			Name: "f_canon_eq", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fCanon, Span: s}, {Name: "b", Type: fCanon, Span: s}},
			Return: ir.TBool(),
			Body:   ir.EBinary(ir.OpEq, ir.EVar("a", fCanon, s), ir.EVar("b", fCanon, s), ir.TBool(), s),
			Span:   s,
		},
		{
			Name: "neg_i64", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: i64, Span: s}},
			Return: i64,
			Body:   &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNeg, Overflow: ir.OverflowChecked, Value: ir.EVar("a", i64, s), Type: i64, Span: s},
			Span:   s,
		},
	}

	out, err := emitc.Emit(p, emitc.Options{Prefix: "ar"})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}

	type i64Case struct {
		fn   string
		a, b int64
	}
	i64Cases := []i64Case{
		{"add_i64", 10, 20},
		{"add_i64", math.MaxInt64, 1},
		{"add_i64", math.MinInt64, -1},
		{"add_i64", math.MaxInt64, math.MinInt64},
		{"sub_i64", math.MinInt64, 1},
		{"sub_i64", math.MaxInt64, -1},
		{"sub_i64", -1, math.MinInt64},
		{"mul_i64", math.MaxInt64, 2},
		{"mul_i64", math.MinInt64, -1},
		{"mul_i64", -7, 6},
		{"div_i64", -7, 2},
		{"div_i64", 7, 0},
		{"div_i64", math.MinInt64, -1},
		{"div_i64_exact", 10, 2},
		{"div_i64_exact", 10, 3},
		{"mod_i64", -7, 2},
		{"mod_i64", math.MinInt64, -1},
		{"mod_i64", 5, 0},
		{"shl_i64", 1, 63},
		{"shl_i64", 1, 64},
		{"shl_i64", 1, -1},
		{"shr_i64", -8, 1},
		{"shr_i64", math.MinInt64, 63},
		{"shr_i64", 1, 64},
	}

	var driver strings.Builder
	driver.WriteString(`#include <stdio.h>
#include <string.h>
#include <stdint.h>
#include "gen_mod.h"
static const char *st_name(ar_status s) {
    switch (s) {
    case AR_OK: return "OK";
    case AR_ERR_INVALID_INPUT: return "ERR_INVALID_INPUT";
    case AR_ERR_INVALID_OUTPUT: return "ERR_INVALID_OUTPUT";
    case AR_ERR_BOUNDS: return "ERR_BOUNDS";
    case AR_ERR_BUDGET: return "ERR_BUDGET";
    case AR_ERR_CALL_DEPTH: return "ERR_CALL_DEPTH";
    case AR_ERR_OVERFLOW: return "ERR_OVERFLOW";
    case AR_ERR_DIV_BY_ZERO: return "ERR_DIV_BY_ZERO";
    case AR_ERR_SHIFT_RANGE: return "ERR_SHIFT_RANGE";
    case AR_ERR_FLOAT_POLICY: return "ERR_FLOAT_POLICY";
    case AR_ERR_INVALID_UTF8: return "ERR_INVALID_UTF8";
    case AR_ERR_MATCH_FAILED: return "ERR_MATCH_FAILED";
    }
    return "UNKNOWN";
}
static double d_from_bits(uint64_t u) { double d; memcpy(&d, &u, 8); return d; }
int main(void) {
`)
	var want strings.Builder
	cI64 := func(v int64) string {
		if v == math.MinInt64 {
			return "INT64_MIN"
		}
		return fmt.Sprintf("INT64_C(%d)", v)
	}
	for i, tc := range i64Cases {
		res, eerr := eval.EvalFunc(p, tc.fn, []eval.Value{eval.Int64Val(tc.a), eval.Int64Val(tc.b)}, nil)
		st := evalStatusName(eerr)
		if eerr == nil {
			fmt.Fprintf(&want, "i64_%d:%s:%d\n", i, st, res.Value.IntVal)
		} else {
			fmt.Fprintf(&want, "i64_%d:%s:sentinel\n", i, st)
		}
		fmt.Fprintf(&driver, "  { int64_t out = INT64_C(1234567); ar_status s = ar_%s(%s, %s, &out); if (s == AR_OK) printf(\"i64_%d:%%s:%%lld\\n\", st_name(s), (long long)out); else if (out != INT64_C(1234567)) printf(\"i64_%d:CLOBBERED\\n\"); else printf(\"i64_%d:%%s:sentinel\\n\", st_name(s)); }\n",
			tc.fn, cI64(tc.a), cI64(tc.b), i, i, i)
	}

	// Fixed<2,10,half_even> banker's rounding: 1.25 * 0.50 = 0.625 -> 0.62, 1.35 * 0.50 = 0.675 -> 0.68.
	fxCases := [][2]int64{{125, 50}, {135, 50}, {-125, 50}, {1000, 300}}
	for i, fc := range fxCases {
		rm, em := eval.EvalFunc(p, "mul_fx", []eval.Value{eval.FixedVal(fc[0], 2, 10, ir.RoundHalfEven), eval.FixedVal(fc[1], 2, 10, ir.RoundHalfEven)}, nil)
		fmt.Fprintf(&want, "fxm_%d:%s:%d\n", i, evalStatusName(em), rm.Value.IntVal)
		fmt.Fprintf(&driver, "  { int64_t out = 0; ar_status s = ar_mul_fx(INT64_C(%d), INT64_C(%d), &out); printf(\"fxm_%d:%%s:%%lld\\n\", st_name(s), (long long)out); }\n",
			fc[0], fc[1], i)
		rd, ed := eval.EvalFunc(p, "div_fx", []eval.Value{eval.FixedVal(fc[0], 2, 10, ir.RoundHalfEven), eval.FixedVal(fc[1], 2, 10, ir.RoundHalfEven)}, nil)
		fmt.Fprintf(&want, "fxd_%d:%s:%d\n", i, evalStatusName(ed), rd.Value.IntVal)
		fmt.Fprintf(&driver, "  { int64_t out = 0; ar_status s = ar_div_fx(INT64_C(%d), INT64_C(%d), &out); printf(\"fxd_%d:%%s:%%lld\\n\", st_name(s), (long long)out); }\n",
			fc[0], fc[1], i)
	}

	// Int8 saturating, UInt64 overflow/saturating, neg INT64_MIN, NULL out pointer, Float64 NaN/Inf.
	_, errDiv00 := eval.EvalFunc(p, "div_f_infrej", []eval.Value{eval.Float64Val(0, *fInfRej.Float), eval.Float64Val(0, *fInfRej.Float)}, nil)
	rGt, _ := eval.EvalFunc(p, "f_canon_gt", []eval.Value{eval.Float64Val(math.NaN(), *fCanon.Float), eval.Float64Val(1.0, *fCanon.Float)}, nil)
	rEq, _ := eval.EvalFunc(p, "f_canon_eq", []eval.Value{eval.Float64Val(math.NaN(), *fCanon.Float), eval.Float64Val(math.NaN(), *fCanon.Float)}, nil)
	fmt.Fprintf(&want, "i8sat:127:127\nu64ovf:ERR_OVERFLOW:0:ERR_OVERFLOW\nnegmin:ERR_OVERFLOW\nnullout:ERR_INVALID_INPUT\nf00:%s\nfcanon:%t:%t\n",
		evalStatusName(errDiv00), rGt.Value.BoolVal, rEq.Value.BoolVal)

	driver.WriteString(`  { int8_t a = 0, b = 0; ar_add_i8_sat(100, 50, &a); ar_div_i8_sat(-128, -1, &b); printf("i8sat:%d:%d\n", (int)a, (int)b); }
  { uint64_t u = 0, v = 0; ar_status s1 = ar_add_u64(UINT64_MAX, 1, &u); ar_sub_u64_sat(3, 9, &v); ar_status s2 = ar_mul_u64(UINT64_MAX, 2, &u); printf("u64ovf:%s:%llu:%s\n", st_name(s1), (unsigned long long)v, st_name(s2)); }
  { int64_t o = 0; printf("negmin:%s\n", st_name(ar_neg_i64(INT64_MIN, &o))); }
  printf("nullout:%s\n", st_name(ar_add_i64(1, 2, NULL)));
  { double d = 0.0; printf("f00:%s\n", st_name(ar_div_f_infrej(0.0, 0.0, &d))); }
  { bool g = false, e = false; double qn = d_from_bits(UINT64_C(0x7ff8000000000000)); ar_f_canon_gt(qn, 1.0, &g); ar_f_canon_eq(qn, qn, &e); printf("fcanon:%s:%s\n", g ? "true" : "false", e ? "true" : "false"); }
  return 0;
}
`)
	got := compileAndRunC99(t, out, driver.String())
	if got != want.String() {
		t.Fatalf("parity mismatch:\n--- want ---\n%s--- got ---\n%s", want.String(), got)
	}
}

func TestEmitCDataTypesLoopsStringsAndMatchParity(t *testing.T) {
	s := sp("data.fari", 1, 1)
	p := ir.NewProgram("data")
	i64 := ir.TInt64()
	u64 := ir.TUInt64()
	str16 := ir.TUtf8(0, 16)
	seq8 := ir.TSeq(i64, 0, 8)
	resI64 := ir.TResult(i64, ir.TInt32())

	p.Types = []ir.TypeDecl{
		{
			Name: "Point", Export: true,
			Body: ir.TRecord("Point",
				ir.FieldDecl{Name: "x", Type: i64, Span: s},
				ir.FieldDecl{Name: "y", Type: i64, Span: s},
			),
			Span: s,
		},
		{
			Name: "Shape", Export: true,
			Body: ir.TChoice("Shape",
				ir.VariantDecl{Name: "Empty", Tag: 1, Span: s},
				ir.VariantDecl{Name: "Dot", Tag: 2, Fields: []ir.FieldDecl{{Name: "p", Type: ir.TNamed("Point"), Span: s}}, Span: s},
				ir.VariantDecl{Name: "Rect", Tag: 3, Fields: []ir.FieldDecl{{Name: "w", Type: i64, Span: s}, {Name: "h", Type: i64, Span: s}}, Span: s},
			),
			Span: s,
		},
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "score_shape", Export: true,
			Params: []ir.ParamDecl{{Name: "sh", Type: ir.TNamed("Shape"), Span: s}},
			Return: i64,
			Body: &ir.Expr{
				Kind:   ir.ExprMatch,
				Target: ir.EVar("sh", ir.TNamed("Shape"), s),
				Type:   i64,
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Empty", TypeName: "Shape", Span: s}, Body: ir.EInt(0, i64, s), Span: s},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Dot", TypeName: "Shape", Sub: []*ir.Pattern{{
							Kind: ir.PatRecord, TypeName: "Point",
							Fields: []ir.FieldPattern{{Name: "x", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "px", Span: s}}, {Name: "y", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "py", Span: s}}},
						}}, Span: s},
						Body: ir.EBinary(ir.OpAdd, ir.EVar("px", i64, s), ir.EVar("py", i64, s), i64, s),
						Span: s,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Rect", TypeName: "Shape", Sub: []*ir.Pattern{
							{Kind: ir.PatVar, Name: "w", Span: s}, {Kind: ir.PatVar, Name: "h", Span: s},
						}, Span: s},
						Body: ir.EBinary(ir.OpMul, ir.EVar("w", i64, s), ir.EVar("h", i64, s), i64, s),
						Span: s,
					},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: ir.EInt(-1, i64, s), Span: s},
				},
				Span: s,
			},
			Span: s,
		},
		{
			Name: "sum_seq", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: seq8, Span: s}},
			Return: i64,
			Body: &ir.Expr{
				Kind: ir.ExprFold, Target: ir.EVar("xs", seq8, s),
				Init: ir.EInt(0, i64, s), ElemVar: "el", AccVar: "acc", MaxSteps: 8,
				Step: ir.EBinary(ir.OpAdd, ir.EVar("acc", i64, s), ir.EVar("el", i64, s), i64, s),
				Type: i64, Span: s,
			},
			Span: s,
		},
		{
			Name: "str_trim_len", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: str16, Span: s}},
			Return: u64,
			Body: &ir.Expr{
				Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Type: u64,
				Target: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrTrim, Target: ir.EVar("s", str16, s), Type: str16, Span: s},
				Span:   s,
			},
			Span: s,
		},
		{
			Name: "prop_double", Export: true,
			Params: []ir.ParamDecl{{Name: "r", Type: resI64, Span: s}},
			Return: resI64,
			Body: &ir.Expr{
				Kind: ir.ExprResultOk, Type: resI64,
				Value: ir.EBinary(ir.OpMul, &ir.Expr{Kind: ir.ExprPropagate, Value: ir.EVar("r", resI64, s), Type: i64, Span: s}, ir.EInt(2, i64, s), i64, s),
				Span:  s,
			},
			Span: s,
		},
		{
			Name: "repeat_sum", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: i64, Span: s}},
			Return: i64,
			Body: &ir.Expr{
				Kind: ir.ExprBlock, Type: i64, Span: s,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "acc", Type: i64, Mutable: true, Value: ir.EInt(0, i64, s), Span: s},
					{Kind: ir.StmtLet, Name: "i", Type: i64, Mutable: true, Value: ir.EInt(1, i64, s), Span: s},
					{
						Kind: ir.StmtRepeat, MaxIters: 100, Span: s,
						Body: []*ir.Stmt{
							{
								Kind: ir.StmtIf, Span: s,
								Cond: ir.EBinary(ir.OpGt, ir.EVar("i", i64, s), ir.EVar("n", i64, s), ir.TBool(), s),
								Then: []*ir.Stmt{{Kind: ir.StmtBreak, Span: s}},
							},
							{Kind: ir.StmtAssign, Name: "acc", Value: ir.EBinary(ir.OpAdd, ir.EVar("acc", i64, s), ir.EVar("i", i64, s), i64, s), Span: s},
							{Kind: ir.StmtAssign, Name: "i", Value: ir.EBinary(ir.OpAdd, ir.EVar("i", i64, s), ir.EInt(1, i64, s), i64, s), Span: s},
						},
					},
				},
				Body: ir.EVar("acc", i64, s),
			},
			Span: s,
		},
	}

	out, err := emitc.Emit(p, emitc.Options{Prefix: "dt"})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}

	shDot := eval.ChoiceVal("Shape", "Dot", 2, eval.NamedValue{Name: "p", Value: eval.RecordVal("Point", eval.NamedValue{Name: "x", Value: eval.Int64Val(3)}, eval.NamedValue{Name: "y", Value: eval.Int64Val(4)})})
	shRect := eval.ChoiceVal("Shape", "Rect", 3, eval.NamedValue{Name: "w", Value: eval.Int64Val(6)}, eval.NamedValue{Name: "h", Value: eval.Int64Val(7)})
	r1, err := eval.EvalFunc(p, "score_shape", []eval.Value{eval.ChoiceVal("Shape", "Empty", 1)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := eval.EvalFunc(p, "score_shape", []eval.Value{shDot}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r3, err := eval.EvalFunc(p, "score_shape", []eval.Value{shRect}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := eval.EvalFunc(p, "sum_seq", []eval.Value{eval.SeqVal(8, eval.Int64Val(10), eval.Int64Val(20), eval.Int64Val(12))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := eval.EvalFunc(p, "str_trim_len", []eval.Value{eval.StringVal("  hi\xc2\xa0")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rr, err := eval.EvalFunc(p, "repeat_sum", []eval.Value{eval.Int64Val(10)}, nil)
	if err != nil {
		t.Fatal(err)
	}

	mainC := `#include <stdio.h>
#include <string.h>
#include "gen_mod.h"
int main(void) {
    dt_Shape s0, s1, s2, bad;
    int64_t o0 = 0, o1 = 0, o2 = 0;
    dt_seq_3 xs;
    uint64_t tl = 0;
    dt_res_4 r_in, r_out;
    int64_t rsum = 0;
    memset(&s0, 0, sizeof(s0)); s0.tag = dt_Shape_Empty;
    memset(&s1, 0, sizeof(s1)); s1.tag = dt_Shape_Dot; s1.data.Dot.p.x = 3; s1.data.Dot.p.y = 4;
    memset(&s2, 0, sizeof(s2)); s2.tag = dt_Shape_Rect; s2.data.Rect.w = 6; s2.data.Rect.h = 7;
    memset(&bad, 0, sizeof(bad));
    dt_score_shape(s0, &o0);
    dt_score_shape(s1, &o1);
    dt_score_shape(s2, &o2);
    printf("shapes:%lld:%lld:%lld:bad=%d\n", (long long)o0, (long long)o1, (long long)o2, (int)dt_score_shape(bad, &o0));
    memset(&xs, 0, sizeof(xs)); xs.len = 3; xs.data[0] = 10; xs.data[1] = 20; xs.data[2] = 12;
    dt_sum_seq(xs, &o0);
    xs.len = 9;
    printf("seq:%lld:oob=%d\n", (long long)o0, (int)dt_sum_seq(xs, &o0));
    { dt_str st = {"  hi\302\240", 6}; dt_str_trim_len(st, &tl); }
    { dt_str badu = {"\377\376", 2}; printf("str:%llu:badu=%d\n", (unsigned long long)tl, (int)dt_str_trim_len(badu, &tl)); }
    memset(&r_in, 0, sizeof(r_in)); r_in.is_ok = true; r_in.data.ok = 21;
    dt_prop_double(r_in, &r_out);
    printf("prop_ok:%d:%lld\n", r_out.is_ok ? 1 : 0, (long long)r_out.data.ok);
    memset(&r_in, 0, sizeof(r_in)); r_in.is_ok = false; r_in.data.err = -7;
    dt_prop_double(r_in, &r_out);
    printf("prop_err:%d:%d\n", r_out.is_ok ? 1 : 0, (int)r_out.data.err);
    dt_repeat_sum(10, &rsum);
    printf("rep:%lld\n", (long long)rsum);
    return 0;
}
`
	want := fmt.Sprintf("shapes:%d:%d:%d:bad=1\nseq:%d:oob=3\nstr:%d:badu=10\nprop_ok:1:42\nprop_err:0:-7\nrep:%d\n",
		r1.Value.IntVal, r2.Value.IntVal, r3.Value.IntVal, rs.Value.IntVal, rt.Value.UintVal, rr.Value.IntVal)
	got := compileAndRunC99(t, out, mainC)
	if got != want {
		t.Fatalf("data parity mismatch:\n--- want ---\n%s--- got ---\n%s", want, got)
	}
}

func TestEmitCCastTimeSeqAndRepeatInitsParity(t *testing.T) {
	s := sp("ext.fari", 1, 1)
	p := ir.NewProgram("ext")
	i64 := ir.TInt64()
	u8 := ir.TUInt8()
	u64 := ir.TUInt64()
	durS := ir.TDuration(ir.TimeS)
	durMS := ir.TDuration(ir.TimeMS)
	seq4 := ir.TSeq(i64, 0, 4)
	seq8 := ir.TSeq(i64, 0, 8)
	resSeq4 := ir.TResult(seq4, ir.TUtf8(0, 64))
	optI64 := ir.TOption(i64)
	bytes8 := ir.TBytes(0, 8)

	p.Functions = []ir.FuncDecl{
		{
			Name: "cast_u8_chk", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: i64, Span: s}},
			Return: u8,
			Body:   &ir.Expr{Kind: ir.ExprCast, Overflow: ir.OverflowChecked, Value: ir.EVar("x", i64, s), Type: u8, Span: s},
			Span:   s,
		},
		{
			Name: "cast_u8_sat", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: i64, Span: s}},
			Return: u8,
			Body:   &ir.Expr{Kind: ir.ExprCast, Overflow: ir.OverflowSaturating, Value: ir.EVar("x", i64, s), Type: u8, Span: s},
			Span:   s,
		},
		{
			Name: "dur_s_to_ms", Export: true,
			Params: []ir.ParamDecl{{Name: "d", Type: durS, Span: s}},
			Return: durMS,
			Body:   &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.DurationToUnit, TimeUnit: ir.TimeMS, Target: ir.EVar("d", durS, s), Type: durMS, Span: s},
			Span:   s,
		},
		{
			Name: "fib_iter", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: i64, Span: s}},
			Return: i64,
			Body: &ir.Expr{
				Kind: ir.ExprRepeat, MaxIters: 50, Type: i64, Span: s,
				Inits: []ir.LetBinding{
					{Name: "k", Type: i64, Value: ir.EInt(0, i64, s), Mutable: true, Span: s},
					{Name: "a", Type: i64, Value: ir.EInt(0, i64, s), Mutable: true, Span: s},
					{Name: "b", Type: i64, Value: ir.EInt(1, i64, s), Mutable: true, Span: s},
				},
				Body: &ir.Expr{
					Kind: ir.ExprIf, Type: i64, Span: s,
					Cond: ir.EBinary(ir.OpGe, ir.EVar("k", i64, s), ir.EVar("n", i64, s), ir.TBool(), s),
					Then: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("a", i64, s), Type: ir.TNever(), Span: s},
					Else: &ir.Expr{
						Kind: ir.ExprContinue, Type: ir.TNever(), Span: s,
						Args: []*ir.Expr{
							ir.EBinary(ir.OpAdd, ir.EVar("k", i64, s), ir.EInt(1, i64, s), i64, s),
							ir.EVar("b", i64, s),
							ir.EBinary(ir.OpAdd, ir.EVar("a", i64, s), ir.EVar("b", i64, s), i64, s),
						},
					},
				},
			},
			Span: s,
		},
		{
			Name: "append_widen", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: seq4, Span: s}, {Name: "v", Type: i64, Span: s}},
			Return: seq8,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: ir.EVar("xs", seq4, s), Args: []*ir.Expr{ir.EVar("v", i64, s)}, Type: seq8, Span: s},
			Span:   s,
		},
		{
			Name: "append_res", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: seq4, Span: s}, {Name: "v", Type: i64, Span: s}},
			Return: resSeq4,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqAppend, Target: ir.EVar("xs", seq4, s), Args: []*ir.Expr{ir.EVar("v", i64, s)}, Type: resSeq4, Span: s},
			Span:   s,
		},
		{
			Name: "opt_or", Export: true,
			Params: []ir.ParamDecl{{Name: "o", Type: optI64, Span: s}, {Name: "fb", Type: i64, Span: s}},
			Return: i64,
			Body:   &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: ir.EVar("o", optI64, s), Value: ir.EVar("fb", i64, s), Type: i64, Span: s},
			Span:   s,
		},
		{
			Name: "bytes_eq_len", Export: true,
			Params: []ir.ParamDecl{{Name: "b", Type: bytes8, Span: s}},
			Return: u64,
			Body:   &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesLen, Target: ir.EVar("b", bytes8, s), Type: u64, Span: s},
			Span:   s,
		},
		{
			Name: "range_bucket", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: i64, Span: s}},
			Return: i64,
			Body: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("x", i64, s), Type: i64, Span: s,
				Arms: []ir.MatchArm{
					{Pattern: &ir.Pattern{Kind: ir.PatRange, Low: ir.EInt(0, i64, s), High: ir.EInt(9, i64, s), Span: s}, Body: ir.EInt(1, i64, s), Span: s},
					{Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "v", Span: s}, Guard: ir.EBinary(ir.OpGt, ir.EVar("v", i64, s), ir.EInt(100, i64, s), ir.TBool(), s), Body: ir.EInt(3, i64, s), Span: s},
					{Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: s}, Body: ir.EInt(2, i64, s), Span: s},
				},
			},
			Span: s,
		},
	}

	out, err := emitc.Emit(p, emitc.Options{Prefix: "ex"})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}

	rf, err := eval.EvalFunc(p, "fib_iter", []eval.Value{eval.Int64Val(10)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rd, err := eval.EvalFunc(p, "dur_s_to_ms", []eval.Value{eval.DurationVal(5, ir.TimeS)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, errCastNeg := eval.EvalFunc(p, "cast_u8_chk", []eval.Value{eval.Int64Val(-1)}, nil)
	rSat, _ := eval.EvalFunc(p, "cast_u8_sat", []eval.Value{eval.Int64Val(500)}, nil)

	mainC := `#include <stdio.h>
#include <string.h>
#include "gen_mod.h"
int main(void) {
    uint8_t u = 0, us = 0;
    int64_t d = 0, fib = 0, ov = 0, b0 = 0, b1 = 0, b2 = 0;
    ex_seq_1 s4; ex_seq_2 s8; ex_res_3 rs;
    ex_opt_4 o;
    const uint8_t raw[3] = {1, 0, 2};
    ex_bytes bs = {raw, 3};
    uint64_t bl = 0;
    ex_status sc = ex_cast_u8_chk(-1, &u);
    ex_cast_u8_sat(500, &us);
    ex_dur_s_to_ms(5, &d);
    ex_fib_iter(10, &fib);
    memset(&s4, 0, sizeof(s4)); s4.len = 4; s4.data[0] = 1; s4.data[1] = 2; s4.data[2] = 3; s4.data[3] = 4;
    ex_append_widen(s4, 5, &s8);
    ex_append_res(s4, 5, &rs);
    memset(&o, 0, sizeof(o)); ex_opt_or(o, 77, &ov);
    ex_bytes_eq_len(bs, &bl);
    ex_range_bucket(5, &b0); ex_range_bucket(50, &b1); ex_range_bucket(150, &b2);
    printf("cast:%d:%u dur:%lld fib:%lld wlen:%u:%lld res:%d opt:%lld bl:%llu rb:%lld:%lld:%lld\n",
        (int)sc, (unsigned)us, (long long)d, (long long)fib, (unsigned)s8.len, (long long)s8.data[4],
        rs.is_ok ? 1 : 0, (long long)ov, (unsigned long long)bl, (long long)b0, (long long)b1, (long long)b2);
    return 0;
}
`
	want := fmt.Sprintf("cast:6:%d dur:%d fib:%d wlen:5:5 res:0 opt:77 bl:3 rb:1:2:3\n",
		rSat.Value.UintVal, rd.Value.IntVal, rf.Value.IntVal)
	if evalStatusName(errCastNeg) != "ERR_OVERFLOW" {
		t.Fatalf("unexpected cast_u8_chk(-1) eval err: %v", errCastNeg)
	}
	got := compileAndRunC99(t, out, mainC)
	if got != want {
		t.Fatalf("ext parity mismatch:\n--- want ---\n%s--- got ---\n%s", want, got)
	}
}

func TestEmitCOversizedStaticBufferAndCapsAdmission(t *testing.T) {
	s := sp("caps_buf.fari", 1, 1)

	oversized := []struct {
		name string
		typ  *ir.Type
	}{
		{"nested_seq_u64_8mib", ir.TSeq(ir.TSeq(ir.TUInt64(), 0, 1024), 0, 1024)},
		{"nested_seq_u8_1mib_plus", ir.TSeq(ir.TSeq(ir.TUInt8(), 0, 1024), 0, 1024)},
		{"flat_seq_u64_over_1mib", ir.TSeq(ir.TUInt64(), 0, 131072)},
		{"flat_seq_unit_over_1mib", ir.TSeq(ir.TUnit(), 0, (1<<20)+1)},
		{"tuple_over_1mib", ir.TTuple(ir.TSeq(ir.TUInt8(), 0, 600000), ir.TSeq(ir.TUInt8(), 0, 600000))},
	}
	for _, tc := range oversized {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			p := ir.NewProgram("big")
			p.Functions = []ir.FuncDecl{{
				Name: "sink", Export: true,
				Params: []ir.ParamDecl{{Name: "x", Type: tc.typ, Span: s}},
				Return: ir.TUnit(),
				Body:   &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: ir.TUnit(), Span: s},
				Span:   s,
			}}
			_, err := emitc.Emit(p, emitc.Options{Prefix: "bg"})
			if err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
				t.Fatalf("%s: expected F5-TARGET, got %v", tc.name, err)
			}
		})
	}

	t.Run("reject_record_over_1mib", func(t *testing.T) {
		fields := make([]ir.FieldDecl, 140)
		for i := range fields {
			fields[i] = ir.FieldDecl{Name: fmt.Sprintf("f%d", i), Type: ir.TSeq(ir.TUInt64(), 0, 1024), Span: s}
		}
		p := ir.NewProgram("bigrec")
		p.Types = []ir.TypeDecl{{Name: "Huge", Export: true, Body: ir.TRecord("Huge", fields...), Span: s}}
		_, err := emitc.Emit(p, emitc.Options{Prefix: "br"})
		if err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
			t.Fatalf("expected F5-TARGET for oversized record, got %v", err)
		}
	})

	t.Run("allow_seq_u8_4kib", func(t *testing.T) {
		p := ir.NewProgram("ok4k")
		sq := ir.TSeq(ir.TUInt8(), 0, 4096)
		p.Functions = []ir.FuncDecl{{
			Name: "n", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: sq, Span: s}},
			Return: ir.TUInt64(),
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqLen, Target: ir.EVar("x", sq, s), Type: ir.TUInt64(), Span: s},
			Span:   s,
		}}
		out, err := emitc.Emit(p, emitc.Options{Prefix: "ok"})
		if err != nil {
			t.Fatalf("expected 4 KiB Seq to be admitted, got %v", err)
		}
		got := compileAndRunC99(t, out, "#include <stdio.h>\n#include <string.h>\n#include \"gen_mod.h\"\nint main(void){ ok_seq_1 x; uint64_t r=0; memset(&x,0,sizeof(x)); x.len=3; ok_n(x,&r); printf(\"%llu\\n\",(unsigned long long)r); return 0; }\n")
		if got != "3\n" {
			t.Fatalf("got %q, want 3", got)
		}
	})

	t.Run("caps_targetgolib_rejects_go_reserved_ident_and_invalid_preverified", func(t *testing.T) {
		p := ir.NewProgram("resv")
		p.Functions = []ir.FuncDecl{{
			Name: "func", Export: true,
			Return: ir.TInt64(), Body: ir.EInt(1, ir.TInt64(), s), Span: s,
		}}
		_, err := emitc.Emit(p, emitc.Options{})
		if err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
			t.Fatalf("expected F5-TARGET from caps.TargetGoLib for Go-reserved function name, got %v", err)
		}
		p2 := ir.NewProgram("ok")
		p2.Functions = []ir.FuncDecl{{Name: "one", Export: true, Return: ir.TInt64(), Body: ir.EInt(1, ir.TInt64(), s), Span: s}}
		if _, err := emitc.Emit(p2, emitc.Options{Verified: &ir.VerifyResult{Valid: false}}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
			t.Fatalf("expected F5-TARGET for invalid preverified VerifyResult, got %v", err)
		}
	})
}

func TestEmitCRetryBudgetExampleParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "retry_budget.fari"))
	if err != nil {
		t.Fatalf("read retry_budget.fari: %v", err)
	}
	cr, diags := frontend.Compile("retry_budget.fari", raw)
	if diags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile(retry_budget.fari): %s", diags.Error())
	}

	// Unmodified retry_budget.fari carries generator/property/scenario specs, which
	// caps.TargetGoLib rejects fail-closed with F5-TARGET (missing p7_scenarios).
	if _, err := emitc.Emit(cr.Program, emitc.Options{Prefix: "rb", Verified: cr.Verify}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) || !strings.Contains(err.Error(), "p7_scenarios") {
		t.Fatalf("expected F5-TARGET (p7_scenarios) for unmodified retry_budget.fari, got %v", err)
	}

	// Emit the pure library subset (without P7 test-runner specs) and verify parity.
	lib := *cr.Program
	lib.Scenarios = nil
	lib.Properties = nil
	lib.Generators = nil
	vr, vdiags := ir.Verify(&lib)
	if vdiags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify(retry_budget lib): %s", vdiags.Error())
	}
	o1, err := emitc.Emit(&lib, emitc.Options{Prefix: "rb"})
	if err != nil {
		t.Fatalf("emitc.Emit(retry_budget lib): %v", err)
	}
	o2, err := emitc.Emit(&lib, emitc.Options{Prefix: "rb", Verified: vr})
	if err != nil {
		t.Fatalf("emitc.Emit(retry_budget lib, Verified): %v", err)
	}
	if !bytes.Equal(o1.Header, o2.Header) || !bytes.Equal(o1.Source, o2.Source) {
		t.Fatal("retry_budget C99 output is not deterministic")
	}
	if o1.SourceDigest != vr.SourceDigest || o1.InterfaceDigest != vr.InterfaceDigest || o1.PlanDigest != vr.PlanDigest {
		t.Fatal("retry_budget digest mismatch")
	}

	var want strings.Builder
	var driver strings.Builder
	driver.WriteString("#include <stdio.h>\n#include <stdint.h>\n#include \"gen_mod.h\"\nint main(void) {\n")
	for _, att := range []int64{-5, -1, 0, 1, 2, 3, 4, 10, math.MinInt64} {
		r1, e1 := eval.EvalFunc(&lib, "remaining", []eval.Value{eval.Int64Val(att)}, nil)
		r2, e2 := eval.EvalFunc(&lib, "valid_budget", []eval.Value{eval.Int64Val(att)}, nil)
		lit := fmt.Sprintf("INT64_C(%d)", att)
		if att == math.MinInt64 {
			lit = "INT64_MIN"
		}
		if e1 == nil {
			fmt.Fprintf(&want, "rem:%d:OK:%d\n", att, r1.Value.IntVal)
		} else {
			fmt.Fprintf(&want, "rem:%d:%s:sentinel\n", att, evalStatusName(e1))
		}
		if e2 == nil {
			fmt.Fprintf(&want, "val:%d:OK:%t\n", att, r2.Value.BoolVal)
		} else {
			fmt.Fprintf(&want, "val:%d:%s\n", att, evalStatusName(e2))
		}
		fmt.Fprintf(&driver, "  { int64_t o = 99; rb_status s = rb_remaining(%s, &o); if (s == RB_OK) printf(\"rem:%d:OK:%%lld\\n\", (long long)o); else if (s == RB_ERR_OVERFLOW && o == 99) printf(\"rem:%d:ERR_OVERFLOW:sentinel\\n\"); else printf(\"rem:%d:BAD:%%d\\n\", (int)s); }\n", lit, att, att, att)
		fmt.Fprintf(&driver, "  { bool b = false; rb_status s = rb_valid_budget(%s, &b); if (s == RB_OK) printf(\"val:%d:OK:%%s\\n\", b ? \"true\" : \"false\"); else if (s == RB_ERR_OVERFLOW) printf(\"val:%d:ERR_OVERFLOW\\n\"); else printf(\"val:%d:BAD:%%d\\n\", (int)s); }\n", lit, att, att, att)
	}
	driver.WriteString("  return 0;\n}\n")
	got := compileAndRunC99(t, o1, driver.String())
	if got != want.String() {
		t.Fatalf("retry_budget.fari parity mismatch:\n--- want ---\n%s--- got ---\n%s", want.String(), got)
	}
}

func TestEmitCHealthFoldExampleParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "health_fold.fari"))
	if err != nil {
		t.Fatalf("read health_fold.fari: %v", err)
	}
	cr, diags := frontend.Compile("health_fold.fari", raw)
	if diags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile(health_fold.fari): %s", diags.Error())
	}

	// Unmodified health_fold.fari contains parse_and_fold_json (json_decode / ExprJsonOp),
	// which emitc rejects fail-closed with F5-TARGET.
	if _, err := emitc.Emit(cr.Program, emitc.Options{Prefix: "hf", Verified: cr.Verify}); err == nil || !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("expected F5-TARGET for unmodified health_fold.fari (json_op), got %v", err)
	}

	// Emit all non-JSON functions from health_fold.fari (including fold_health and checked_score ! {fail}).
	lib := *cr.Program
	lib.Functions = nil
	for _, fn := range cr.Program.Functions {
		if fn.Name == "parse_and_fold_json" {
			continue
		}
		lib.Functions = append(lib.Functions, fn)
	}
	vr, vdiags := ir.Verify(&lib)
	if vdiags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify(health_fold lib): %s", vdiags.Error())
	}
	out, err := emitc.Emit(&lib, emitc.Options{Prefix: "hf", Verified: vr})
	if err != nil {
		t.Fatalf("emitc.Emit(health_fold lib): %v", err)
	}

	samplesCases := [][]bool{
		{},
		{false, false},
		{true, true, false, true, true},
		{true, true, true, false, false},
		{false, true, true, true, false},
	}
	var want strings.Builder
	var driver strings.Builder
	driver.WriteString("#include <stdio.h>\n#include <string.h>\n#include <stdint.h>\n#include \"gen_mod.h\"\nint main(void) {\n")
	for i, sc := range samplesCases {
		elems := make([]eval.Value, len(sc))
		for j, ok := range sc {
			if ok {
				elems[j] = eval.ChoiceVal("HealthSample", "Healthy", 1)
			} else {
				elems[j] = eval.ChoiceVal("HealthSample", "Fault", 2)
			}
		}
		res, err := eval.EvalFunc(&lib, "fold_health", []eval.Value{eval.SeqVal(64, elems...)}, nil)
		if err != nil {
			t.Fatalf("eval fold_health case %d: %v", i, err)
		}
		fld := func(nm string) eval.Value { v, _ := res.Value.Field(nm); return v }
		fmt.Fprintf(&want, "c%d:%d:%d:%d:%d:%d:%t\n", i,
			fld("processed").UintVal, fld("healthy").UintVal, fld("faults").UintVal,
			fld("streak").UintVal, fld("max_streak").UintVal, fld("stopped_early").BoolVal)

		fmt.Fprintf(&driver, "  { hf_seq_4 s; hf_HealthSummary o; memset(&s, 0, sizeof(s)); s.len = %d;\n", len(sc))
		for j, ok := range sc {
			if ok {
				fmt.Fprintf(&driver, "    s.data[%d] = hf_HealthSample_Healthy;\n", j)
			} else {
				fmt.Fprintf(&driver, "    s.data[%d] = hf_HealthSample_Fault;\n", j)
			}
		}
		fmt.Fprintf(&driver, "    if (hf_fold_health(s, &o) != HF_OK) return %d;\n", 10+i)
		fmt.Fprintf(&driver, "    printf(\"c%d:%%u:%%u:%%u:%%u:%%u:%%s\\n\", (unsigned)o.processed, (unsigned)o.healthy, (unsigned)o.faults, (unsigned)o.streak, (unsigned)o.max_streak, o.stopped_early ? \"true\" : \"false\"); }\n", i)
	}
	rScore, err := eval.EvalFunc(&lib, "checked_score", []eval.Value{eval.Int64Val(10), eval.Int64Val(-3)}, nil)
	if err != nil {
		t.Fatalf("eval checked_score: %v", err)
	}
	fmt.Fprintf(&want, "score:%d:ovf=6:badtag=1\n", rScore.Value.IntVal)
	driver.WriteString(`  { int64_t sc = 0, sent = 42; hf_checked_score(10, -3, &sc); hf_status so = hf_checked_score(INT64_MAX, 1, &sent); hf_seq_4 bad; hf_HealthSummary o; memset(&bad, 0, sizeof(bad)); bad.len = 1; bad.data[0] = hf_HealthSample_INVALID; hf_status sb = hf_fold_health(bad, &o); printf("score:%lld:ovf=%d:badtag=%d\n", (long long)sc, (int)so, (int)sb); }
  return 0;
}
`)
	got := compileAndRunC99(t, out, driver.String())
	if got != want.String() {
		t.Fatalf("health_fold.fari parity mismatch:\n--- want ---\n%s--- got ---\n%s", want.String(), got)
	}
}
