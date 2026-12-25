package emitgo_test

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func runCompiledGoPackage(t *testing.T, modName, pkgName string, generated []byte, driver string) {
	t.Helper()
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, pkgName)
	if err := os.Mkdir(pkgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modName+"\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "gen.go"), generated, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "gen_test.go"), []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-v", "./"+pkgName)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if cmdOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compiled Go test failed: %v\n%s", err, cmdOut)
	}
}

func TestEmitGoOptionsSkipFormatAndVerified(t *testing.T) {
	src := `fari 5
export application opts_test

export pure fn add_u64(a: UInt64, b: UInt64) -> UInt64
    a + b
end
`
	compiled, diags := frontend.Compile("opts.fari", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile: %s", diags.Error())
	}
	realVR, vDiags := ir.Verify(compiled.Program)
	if vDiags.HasErrors() || !realVR.Valid {
		t.Fatalf("ir.Verify failed: %v", vDiags)
	}

	outDefault, err := emitgo.Emit(compiled.Program, emitgo.Options{Package: "optspkg"})
	if err != nil {
		t.Fatalf("Emit(default): %v", err)
	}
	if outDefault.SourceDigest != realVR.SourceDigest || outDefault.InterfaceDigest != realVR.InterfaceDigest || outDefault.PlanDigest != realVR.PlanDigest {
		t.Fatalf("default digests mismatch ir.Verify: got (%s,%s,%s) want (%s,%s,%s)",
			outDefault.SourceDigest, outDefault.InterfaceDigest, outDefault.PlanDigest,
			realVR.SourceDigest, realVR.InterfaceDigest, realVR.PlanDigest)
	}

	customVR := &ir.VerifyResult{
		Valid:           true,
		SourceDigest:    "custom-src-digest",
		InterfaceDigest: "custom-iface-digest",
		PlanDigest:      "custom-plan-digest",
	}
	out, err := emitgo.Emit(compiled.Program, emitgo.Options{
		Package:    "optspkg",
		SkipFormat: true,
		Verified:   customVR,
	})
	if err != nil {
		t.Fatalf("Emit(SkipFormat, Verified): %v", err)
	}
	if out.SourceDigest != "custom-src-digest" || out.InterfaceDigest != "custom-iface-digest" || out.PlanDigest != "custom-plan-digest" {
		t.Fatalf("Verified digests not reused: %+v", out)
	}
	code := string(out.Code)
	if !strings.Contains(code, `FariSourceDigest = "custom-src-digest"`) {
		t.Fatalf("emitted code missing custom source digest")
	}
	// On-demand check: only f5AddU64 should be emitted, no unused math helpers or generic dispatchers.
	for _, forbidden := range []string{"f5UIntBinOp", "f5SignedBinOp", "f5SubU64", "f5AddU64Sat", "f5AddI64", "f5CheckFloat64", "f5SignedRange", "f5UIntMax", "any("} {
		if strings.Contains(code, forbidden) {
			t.Fatalf("unexpected %q in add_u64-only output:\n%s", forbidden, code)
		}
	}
	if !strings.Contains(code, "func f5AddU64(") {
		t.Fatalf("expected func f5AddU64 in emitted code:\n%s", code)
	}
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, "opts.go", out.Code, parser.AllErrors); err != nil {
		t.Fatalf("SkipFormat emitted invalid Go: %v\n%s", err, code)
	}

	// Fail-closed: invalid preverified VerifyResult must be rejected via caps.AdmitPreverified.
	if _, err := emitgo.Emit(compiled.Program, emitgo.Options{
		Package:  "optspkg",
		Verified: &ir.VerifyResult{Valid: false},
	}); err == nil {
		t.Fatal("expected error when Verified.Valid is false")
	}
}

func TestEmitGoSpecializedMathAndSaturatingSemantics(t *testing.T) {
	sp := ir.Span{File: "math.fari"}
	fAllow := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven})
	prog := ir.NewProgram("math_spec")
	prog.Profile.AllowFloat64 = true
	prog.Profile.Float64 = ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}
	addBin := func(name string, typ *ir.Type, op ir.BinOp, pol ir.OverflowPolicy) {
		prog.Functions = append(prog.Functions, ir.FuncDecl{
			Name:   name,
			Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: typ, Span: sp}, {Name: "b", Type: typ, Span: sp}},
			Return: typ,
			Body: &ir.Expr{
				Kind: ir.ExprBinary, BinOp: op, Overflow: pol,
				Left: ir.EVar("a", typ, sp), Right: ir.EVar("b", typ, sp),
				Type: typ, Span: sp,
			},
			Span: sp,
		})
	}
	addUnary := func(name string, typ *ir.Type, op ir.UnaryOp) {
		prog.Functions = append(prog.Functions, ir.FuncDecl{
			Name:   name,
			Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: typ, Span: sp}},
			Return: typ,
			Body:   &ir.Expr{Kind: ir.ExprUnary, UnaryOp: op, Value: ir.EVar("v", typ, sp), Type: typ, Span: sp},
			Span:   sp,
		})
	}

	// Representative widths & all ops for checked and saturating.
	for _, op := range []ir.BinOp{ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod} {
		addBin("i8_"+string(op)+"_chk", ir.TInt8(), op, ir.OverflowChecked)
		addBin("i8_"+string(op)+"_sat", ir.TInt8(), op, ir.OverflowSaturating)
		addBin("i64_"+string(op)+"_chk", ir.TInt64(), op, ir.OverflowChecked)
		addBin("i64_"+string(op)+"_sat", ir.TInt64(), op, ir.OverflowSaturating)
		addBin("u8_"+string(op)+"_chk", ir.TUInt8(), op, ir.OverflowChecked)
		addBin("u8_"+string(op)+"_sat", ir.TUInt8(), op, ir.OverflowSaturating)
		addBin("u64_"+string(op)+"_chk", ir.TUInt64(), op, ir.OverflowChecked)
		addBin("u64_"+string(op)+"_sat", ir.TUInt64(), op, ir.OverflowSaturating)
	}
	addBin("i16_add_sat", ir.TInt16(), ir.OpAdd, ir.OverflowSaturating)
	addBin("i32_sub_sat", ir.TInt32(), ir.OpSub, ir.OverflowSaturating)
	addBin("u16_mul_sat", ir.TUInt16(), ir.OpMul, ir.OverflowSaturating)
	addBin("u32_sub_sat", ir.TUInt32(), ir.OpSub, ir.OverflowSaturating)
	addBin("u64_shl", ir.TUInt64(), ir.OpShl, ir.OverflowChecked)
	addBin("u64_shr", ir.TUInt64(), ir.OpShr, ir.OverflowChecked)
	addUnary("i8_neg", ir.TInt8(), ir.OpNeg)
	addUnary("i8_abs", ir.TInt8(), ir.OpAbs)
	addUnary("i64_neg", ir.TInt64(), ir.OpNeg)
	addUnary("i64_abs", ir.TInt64(), ir.OpAbs)
	// Float64 NaN total-order equality and Bool direct equality.
	prog.Functions = append(prog.Functions,
		ir.FuncDecl{
			Name:   "f64_eq",
			Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: fAllow, Span: sp}, {Name: "b", Type: fAllow, Span: sp}},
			Return: ir.TBool(),
			Body:   ir.EBinary(ir.OpEq, ir.EVar("a", fAllow, sp), ir.EVar("b", fAllow, sp), ir.TBool(), sp),
			Span:   sp,
		},
		ir.FuncDecl{
			Name:   "bool_eq",
			Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TBool(), Span: sp}, {Name: "b", Type: ir.TBool(), Span: sp}},
			Return: ir.TBool(),
			Body:   ir.EBinary(ir.OpEq, ir.EVar("a", ir.TBool(), sp), ir.EVar("b", ir.TBool(), sp), ir.TBool(), sp),
			Span:   sp,
		},
		ir.FuncDecl{
			Name:   "time_add_ms",
			Export: true,
			Params: []ir.ParamDecl{{Name: "t", Type: ir.TTimestamp(ir.TimeMS), Span: sp}, {Name: "d", Type: ir.TDuration(ir.TimeMS), Span: sp}},
			Return: ir.TTimestamp(ir.TimeMS),
			Body: &ir.Expr{
				Kind: ir.ExprTimeOp, TimeOp: ir.TimeAdd,
				Args: []*ir.Expr{ir.EVar("t", ir.TTimestamp(ir.TimeMS), sp), ir.EVar("d", ir.TDuration(ir.TimeMS), sp)},
				Type: ir.TTimestamp(ir.TimeMS), Span: sp,
			},
			Span: sp,
		},
	)

	out, err := emitgo.Emit(prog, emitgo.Options{Package: "mathpkg", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
	code := string(out.Code)
	for _, forbidden := range []string{"f5SignedBinOp", "f5UIntBinOp", "f5SignedNeg", "f5SignedAbs", "f5SignedRange", "f5UIntMax", "f5ShiftOp", "any(", "f5MulI16Sat"} {
		if strings.Contains(code, forbidden) {
			t.Fatalf("unexpected %q in emitted code", forbidden)
		}
	}
	for _, required := range []string{"func f5AddI8Sat(", "func f5AddI64Sat(", "func f5MulI64Sat(", "func f5DivI64Sat(", "func f5ModI64Sat(", "func f5AddU8Sat(", "func f5SubU64Sat(", "func f5MulU64Sat(", "func f5NegI8(", "func f5AbsI64(", "func f5Shl[", "func f5Shr["} {
		if !strings.Contains(code, required) {
			t.Fatalf("missing expected specialized helper %q", required)
		}
	}

	driver := `package mathpkg

import (
	"math"
	"strings"
	"testing"
)

func assertTrap(t *testing.T, name string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "F5-BOUND") {
		t.Fatalf("%s: expected F5-BOUND trap, got %v", name, err)
	}
}

func TestMathSemantics(t *testing.T) {
	// Checked traps
	assertTrap(t, "i8_add_ov", must2(TryI8AddChk(120, 20)))
	assertTrap(t, "i8_sub_ov", must2(TryI8SubChk(-120, 20)))
	assertTrap(t, "i8_mul_ov", must2(TryI8MulChk(16, 16)))
	assertTrap(t, "i8_div_min", must2(TryI8DivChk(-128, -1)))
	assertTrap(t, "i8_mod_min", must2(TryI8ModChk(-128, -1)))
	assertTrap(t, "i8_div_zero", must2(TryI8DivChk(1, 0)))
	assertTrap(t, "i64_add_ov", must2(TryI64AddChk(math.MaxInt64, 1)))
	assertTrap(t, "i64_sub_ov", must2(TryI64SubChk(0, math.MinInt64)))
	assertTrap(t, "i64_mul_ov", must2(TryI64MulChk(math.MinInt64, -1)))
	assertTrap(t, "i64_div_min", must2(TryI64DivChk(math.MinInt64, -1)))
	assertTrap(t, "i64_mod_min", must2(TryI64ModChk(math.MinInt64, -1)))
	assertTrap(t, "i64_div_zero", must2(TryI64DivChk(1, 0)))
	assertTrap(t, "u8_add_ov", must2(TryU8AddChk(250, 10)))
	assertTrap(t, "u8_sub_uf", must2(TryU8SubChk(1, 2)))
	assertTrap(t, "u8_mul_ov", must2(TryU8MulChk(16, 16)))
	assertTrap(t, "u64_add_ov", must2(TryU64AddChk(math.MaxUint64, 1)))
	assertTrap(t, "u64_sub_uf", must2(TryU64SubChk(0, 1)))
	assertTrap(t, "u64_mul_ov", must2(TryU64MulChk(math.MaxUint64, 2)))
	assertTrap(t, "u64_div_zero", must2(TryU64DivChk(5, 0)))
	assertTrap(t, "u64_mod_zero", must2(TryU64ModChk(5, 0)))
	assertTrap(t, "i8_neg_min", must2(TryI8Neg(-128)))
	assertTrap(t, "i8_abs_min", must2(TryI8Abs(-128)))
	assertTrap(t, "i64_neg_min", must2(TryI64Neg(math.MinInt64)))
	assertTrap(t, "i64_abs_min", must2(TryI64Abs(math.MinInt64)))
	assertTrap(t, "shl_oob", must2(TryU64Shl(1, 64)))
	assertTrap(t, "time_add_ov", must2(TryTimeAddMs(F5Timestamp(math.MaxInt64), F5Duration(1))))

	// Saturating boundaries (div/mod by zero still trap!)
	if got := I8AddSat(120, 20); got != 127 { t.Fatalf("i8 add sat: %d", got) }
	if got := I8AddSat(-120, -20); got != -128 { t.Fatalf("i8 add sat neg: %d", got) }
	if got := I8SubSat(-120, 20); got != -128 { t.Fatalf("i8 sub sat: %d", got) }
	if got := I8MulSat(-20, 20); got != -128 { t.Fatalf("i8 mul sat: %d", got) }
	if got := I8DivSat(-128, -1); got != 127 { t.Fatalf("i8 div sat: %d", got) }
	if got := I8ModSat(-128, -1); got != 0 { t.Fatalf("i8 mod sat: %d", got) }
	assertTrap(t, "i8_div_sat_zero", must2(TryI8DivSat(1, 0)))

	if got := I64AddSat(math.MaxInt64, 1); got != math.MaxInt64 { t.Fatalf("i64 add sat: %d", got) }
	if got := I64AddSat(math.MinInt64, -1); got != math.MinInt64 { t.Fatalf("i64 add sat min: %d", got) }
	if got := I64SubSat(0, math.MinInt64); got != math.MaxInt64 { t.Fatalf("i64 sub sat 0-min: %d", got) }
	if got := I64SubSat(math.MinInt64, 1); got != math.MinInt64 { t.Fatalf("i64 sub sat min: %d", got) }
	if got := I64MulSat(math.MinInt64, -1); got != math.MaxInt64 { t.Fatalf("i64 mul sat min*-1: %d", got) }
	if got := I64MulSat(math.MinInt64, 2); got != math.MinInt64 { t.Fatalf("i64 mul sat min*2: %d", got) }
	if got := I64DivSat(math.MinInt64, -1); got != math.MaxInt64 { t.Fatalf("i64 div sat: %d", got) }
	if got := I64ModSat(math.MinInt64, -1); got != 0 { t.Fatalf("i64 mod sat: %d", got) }
	assertTrap(t, "i64_mod_sat_zero", must2(TryI64ModSat(1, 0)))

	if got := U8AddSat(250, 10); got != 255 { t.Fatalf("u8 add sat: %d", got) }
	if got := U8SubSat(1, 5); got != 0 { t.Fatalf("u8 sub sat: %d", got) }
	if got := U8MulSat(20, 20); got != 255 { t.Fatalf("u8 mul sat: %d", got) }
	if got := U64AddSat(math.MaxUint64, 5); got != math.MaxUint64 { t.Fatalf("u64 add sat: %d", got) }
	if got := U64SubSat(0, 1); got != 0 { t.Fatalf("u64 sub sat: %d", got) }
	if got := U64MulSat(math.MaxUint64, 2); got != math.MaxUint64 { t.Fatalf("u64 mul sat: %d", got) }
	assertTrap(t, "u64_div_sat_zero", must2(TryU64DivSat(1, 0)))

	if got := I16AddSat(32000, 1000); got != math.MaxInt16 { t.Fatalf("i16 add sat: %d", got) }
	if got := I32SubSat(math.MinInt32, 10); got != math.MinInt32 { t.Fatalf("i32 sub sat: %d", got) }
	if got := U16MulSat(1000, 100); got != math.MaxUint16 { t.Fatalf("u16 mul sat: %d", got) }
	if got := U32SubSat(3, 10); got != 0 { t.Fatalf("u32 sub sat: %d", got) }

	// Shifts, neg/abs normal values, float64 NaN total order, bool eq.
	if got := U64Shl(1, 10); got != 1024 { t.Fatalf("shl: %d", got) }
	if got := U64Shr(1024, 3); got != 128 { t.Fatalf("shr: %d", got) }
	if got := I8Neg(-5); got != 5 { t.Fatalf("i8 neg: %d", got) }
	if got := I8Abs(-5); got != 5 { t.Fatalf("i8 abs: %d", got) }
	if got := I64Abs(-42); got != 42 { t.Fatalf("i64 abs: %d", got) }
	if got := TimeAddMs(F5Timestamp(10), F5Duration(25)); got != F5Timestamp(35) { t.Fatalf("time add: %d", got) }
	if !F64Eq(math.NaN(), math.NaN()) { t.Fatal("expected Float64 NaN == NaN total-order true") }
	if !BoolEq(true, true) || BoolEq(true, false) { t.Fatal("bool eq failed") }
}

func must2[T any](_ T, err error) error { return err }
`
	runCompiledGoPackage(t, "example.org/mathspec", "mathpkg", out.Code, driver)
}

func TestEmitGoSpecializedArithEqAndUniqueSeqAppend(t *testing.T) {
	src := `fari 5
export application perf_test

pure fn push_u64(xs: Seq<UInt64, 0, 10000>, v: UInt64) -> Seq<UInt64, 0, 10000>
    let r: Result<Seq<UInt64, 0, 10000>, Unit> = xs.append(v)
    match r
        Ok(next) -> next
        Err(_) -> xs
    end
end

export pure fn arith_i64(a: Int64, b: Int64) -> Int64
    ((a + b) - (a * 2i64)) / b + (a % b)
end

export pure fn arith_u8(a: UInt8, b: UInt8) -> UInt8
    ((a + b) - 1u8) * 2u8 / b + (a % b)
end

export pure fn cmp_scalars(a: Int64, b: Int64, s1: Utf8<0, 32>, s2: Utf8<0, 32>, bs1: Bytes<0, 32>, bs2: Bytes<0, 32>) -> Bool
    (a == b) || (a < b && s1 < s2) || (bs1 == bs2)
end

export pure fn repeat_helper_append(n: UInt64) -> Seq<UInt64, 0, 10000>
    let init_s: Seq<UInt64, 0, 10000> = [; cap 10000]
    repeat max_iters 10001 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 10000> = init_s
        if i >= n then
            break acc
        end
        let next_acc: Seq<UInt64, 0, 10000> = push_u64(acc, i * 2u64)
        continue(i + 1u64, next_acc)
    end
end

export pure fn repeat_inline_append_large(n: UInt64) -> Seq<UInt64, 0, 10000>
    let init_s: Seq<UInt64, 0, 10000> = [; cap 10000]
    repeat max_iters 10001 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 10000> = init_s
        if i >= n then
            break acc
        end
        let r: Result<Seq<UInt64, 0, 10000>, Unit> = acc.append(i)
        let next_acc: Seq<UInt64, 0, 10000> = match r
            Ok(v) -> v
            Err(_) -> acc
        end
        continue(i + 1u64, next_acc)
    end
end

export pure fn repeat_cond_append(n: UInt64) -> Seq<UInt64, 0, 10000>
    let init_s: Seq<UInt64, 0, 10000> = [; cap 10000]
    repeat max_iters 10001 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 10000> = init_s
        if i >= n then
            break acc
        end
        let next_acc: Seq<UInt64, 0, 10000> = if (i % 2u64) == 0u64 then push_u64(acc, i) else acc end
        continue(i + 1u64, next_acc)
    end
end

export pure fn repeat_from_param(base: Seq<UInt64, 0, 10000>, n: UInt64) -> Seq<UInt64, 0, 10000>
    repeat max_iters 10001 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 10000> = base
        if i >= n then
            break acc
        end
        let next_acc: Seq<UInt64, 0, 10000> = push_u64(acc, i + 90u64)
        continue(i + 1u64, next_acc)
    end
end

export pure fn repeat_aliased_append(n: UInt64) -> (Seq<UInt64, 0, 10000>, Seq<UInt64, 0, 10000>)
    let init_s: Seq<UInt64, 0, 10000> = [; cap 10000]
    repeat max_iters 1001 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 10000> = init_s, prev: Seq<UInt64, 0, 10000> = init_s
        if i >= n then
            break (prev, acc)
        end
        let next_acc: Seq<UInt64, 0, 10000> = push_u64(acc, i)
        continue(i + 1u64, next_acc, acc)
    end
end

export pure fn repeat_double_append_alias(n: UInt64) -> (Seq<UInt64, 0, 10000>, Seq<UInt64, 0, 10000>)
    let init_s: Seq<UInt64, 0, 10000> = [; cap 10000]
    repeat max_iters 1001 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 10000> = init_s
        if i >= n then
            let b: Seq<UInt64, 0, 10000> = push_u64(acc, 111u64)
            let c: Seq<UInt64, 0, 10000> = push_u64(acc, 222u64)
            break (b, c)
        end
        let next_acc: Seq<UInt64, 0, 10000> = push_u64(acc, i)
        continue(i + 1u64, next_acc)
    end
end

export pure fn repeat_inline_append_bounded(n: UInt64) -> Seq<UInt64, 0, 3>
    let init_s: Seq<UInt64, 0, 3> = [; cap 3]
    repeat max_iters 10 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 3> = init_s
        if i >= n then
            break acc
        end
        let r: Result<Seq<UInt64, 0, 3>, Unit> = acc.append(i + 10u64)
        let next_acc: Seq<UInt64, 0, 3> = match r
            Ok(v) -> v
            Err(_) -> acc
        end
        continue(i + 1u64, next_acc)
    end
end

export pure fn shared_append_with_param(base: Seq<UInt64, 0, 8>) -> (Seq<UInt64, 0, 8>, Seq<UInt64, 0, 8>, Seq<UInt64, 0, 8>)
    let rb: Result<Seq<UInt64, 0, 8>, Unit> = base.append(3u64)
    let b: Seq<UInt64, 0, 8> = match rb
        Ok(v) -> v
        Err(_) -> base
    end
    let rc: Result<Seq<UInt64, 0, 8>, Unit> = base.append(4u64)
    let c: Seq<UInt64, 0, 8> = match rc
        Ok(v) -> v
        Err(_) -> base
    end
    let looped: Seq<UInt64, 0, 8> = repeat max_iters 5 with i: UInt64 = 0u64, acc: Seq<UInt64, 0, 8> = base
        if i >= 2u64 then
            break acc
        end
        let rl: Result<Seq<UInt64, 0, 8>, Unit> = acc.append(i + 90u64)
        let next_acc: Seq<UInt64, 0, 8> = match rl
            Ok(v) -> v
            Err(_) -> acc
        end
        continue(i + 1u64, next_acc)
    end
    (b, c, looped)
end
`
	compiled, diags := frontend.Compile("perf.fari", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile: %s", diags.Error())
	}
	out, err := emitgo.Emit(compiled.Program, emitgo.Options{Package: "perfpkg"})
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
	code := string(out.Code)
	if !strings.Contains(code, "f5SeqAppendUnique(") {
		t.Fatalf("expected f5SeqAppendUnique in emitted code")
	}
	if !strings.Contains(code, "f5SeqAppend(") {
		t.Fatalf("expected fallback f5SeqAppend for shared base in emitted code")
	}
	if strings.Contains(code, "f5SignedBinOp(") || strings.Contains(code, "f5UIntBinOp(") {
		t.Fatalf("unexpected generic f5SignedBinOp/f5UIntBinOp for checked ops")
	}
	if strings.Contains(code, "f5Eq_") || strings.Contains(code, "f5Cmp_") {
		t.Fatalf("unexpected f5Eq_/f5Cmp_ for scalar/bytes comparisons")
	}

	driver := `package perfpkg

import (
	"math"
	"slices"
	"testing"
)

func TestPerfBehaviorAndBoundaries(t *testing.T) {
	if got, err := TryArithI64(10, 3); err != nil || got != (13-20)/3+(10%3) {
		t.Fatalf("TryArithI64(10,3) = (%d, %v)", got, err)
	}
	if _, err := TryArithI64(math.MaxInt64, 1); err == nil {
		t.Fatal("expected overflow trap on MaxInt64 + 1")
	}
	if _, err := TryArithI64(10, 0); err == nil {
		t.Fatal("expected div-by-zero trap")
	}
	if got, err := TryArithU8(5, 2); err != nil || got != ((5+2)-1)*2/2+(5%2) {
		t.Fatalf("TryArithU8(5,2) = (%d, %v)", got, err)
	}
	if _, err := TryArithU8(255, 1); err == nil {
		t.Fatal("expected overflow trap on uint8 255+1")
	}
	if !CmpScalars(1, 2, "a", "b", []byte{1}, []byte{2}) {
		t.Fatal("CmpScalars expected true")
	}
	if CmpScalars(3, 2, "b", "a", []byte{1}, []byte{2}) {
		t.Fatal("CmpScalars expected false")
	}

	seq5k := RepeatHelperAppend(5000)
	if len(seq5k) != 5000 || seq5k[0] != 0 || seq5k[4999] != 9998 {
		t.Fatalf("RepeatHelperAppend(5000) bad len=%d", len(seq5k))
	}
	bounded := RepeatInlineAppendBounded(6)
	if !slices.Equal(bounded, []uint64{10, 11, 12}) {
		t.Fatalf("RepeatInlineAppendBounded(6) = %v, want [10 11 12]", bounded)
	}

	// Prove no mutation of caller-owned backing array spare capacity when aliased.
	const sentinel = 0xdeadbeefcafebabe
	base := make([]uint64, 2, 16)
	base[0], base[1] = 1, 2
	full := base[:16]
	for i := 2; i < len(full); i++ {
		full[i] = sentinel
	}
	tup := SharedAppendWithParam(base)
	if !slices.Equal(tup.F0, []uint64{1, 2, 3}) {
		t.Fatalf("shared base clobbered in b: %v", tup.F0)
	}
	if !slices.Equal(tup.F1, []uint64{1, 2, 4}) {
		t.Fatalf("shared base clobbered in c: %v", tup.F1)
	}
	if !slices.Equal(tup.F2, []uint64{1, 2, 90, 91}) {
		t.Fatalf("looped seq unexpected: %v", tup.F2)
	}
	for i := 2; i < len(full); i++ {
		if full[i] != sentinel {
			t.Fatalf("caller spare capacity mutated at index %d: got %x want %x", i, full[i], uint64(sentinel))
		}
	}

	// Prove O(1)-amortized non-aliasing reuse via testing.AllocsPerRun (O(log N) << N)
	// and verify aliased accumulator stays copy-safe (O(N) allocs).
	var sink []uint64
	allocHelper5k := testing.AllocsPerRun(5, func() { sink = RepeatHelperAppend(5000) })
	allocHelper10k := testing.AllocsPerRun(5, func() { sink = RepeatHelperAppend(10000) })
	allocInline5k := testing.AllocsPerRun(5, func() { sink = RepeatInlineAppendLarge(5000) })
	allocCond5k := testing.AllocsPerRun(5, func() { sink = RepeatCondAppend(5000) })
	allocParam5k := testing.AllocsPerRun(5, func() { sink = RepeatFromParam(base, 5000) })
	allocAliased500 := testing.AllocsPerRun(3, func() {
		r := RepeatAliasedAppend(500)
		sink = r.F1
	})
	_ = sink

	if allocHelper5k > 64 {
		t.Fatalf("RepeatHelperAppend(5000) allocated %.0f times (expected <= 64, O(1)-amortized)", allocHelper5k)
	}
	if allocHelper10k-allocHelper5k > 5 {
		t.Fatalf("RepeatHelperAppend alloc growth 5k->10k too large: %.0f -> %.0f", allocHelper5k, allocHelper10k)
	}
	if allocInline5k > 64 {
		t.Fatalf("RepeatInlineAppendLarge(5000) allocated %.0f times (expected <= 64)", allocInline5k)
	}
	if allocCond5k > 64 {
		t.Fatalf("RepeatCondAppend(5000) allocated %.0f times (expected <= 64)", allocCond5k)
	}
	if allocParam5k > 64 {
		t.Fatalf("RepeatFromParam(base, 5000) allocated %.0f times (expected <= 64)", allocParam5k)
	}
	if full[2] != sentinel {
		t.Fatalf("RepeatFromParam mutated caller spare capacity: got %x", full[2])
	}
	if allocAliased500 < 400 {
		t.Fatalf("RepeatAliasedAppend(500) allocated only %.0f times; aliased seq must copy", allocAliased500)
	}
	da := RepeatDoubleAppendAlias(50)
	if len(da.F0) != 51 || len(da.F1) != 51 || da.F0[50] != 111 || da.F1[50] != 222 {
		t.Fatalf("RepeatDoubleAppendAlias(50) clobbered: b[50]=%d c[50]=%d", da.F0[50], da.F1[50])
	}
}
`
	runCompiledGoPackage(t, "example.org/perf", "perfpkg", out.Code, driver)
}
