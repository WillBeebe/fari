package emitgo_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func compileTrack0cSource(t *testing.T, filename, src string) (*ir.Program, *emitgo.Output) {
	t.Helper()
	res, diags := frontend.Compile(filename, []byte(src))
	if diags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile(%s) failed: %v", filename, diags)
	}
	if _, adiags := caps.Admit(res.Program, caps.TargetGoLib); adiags.HasErrors() {
		t.Fatalf("caps.Admit(%s) failed: %v", filename, adiags)
	}
	out, err := emitgo.Emit(res.Program, emitgo.Options{
		Package: "track0cpkg",
		Target:  caps.TargetGoLib,
	})
	if err != nil {
		t.Fatalf("emitgo.Emit(%s) failed: %v", filename, err)
	}
	assertStdlibOnlyAndGofmt(t, out)
	return res.Program, out
}

func extractImplValidatorName(t *testing.T, code, implFnName string) string {
	t.Helper()
	re := regexp.MustCompile(`func ` + regexp.QuoteMeta(implFnName) + `\([^)]*\)[^{]*\{[\s\S]*?if err := (f5Valid_[0-9]+)\(`)
	m := re.FindStringSubmatch(code)
	if len(m) != 2 {
		t.Fatalf("could not locate validator call inside %s in emitted code:\n%s", implFnName, code)
	}
	return m[1]
}

// TestTrack0cSharedListValidatorKeyingAndElemBounds verifies that list/set/nested-list
// types with identical outer max length (16) and distinct inner element byte bounds
// (32B vs 256B) NEVER share a validator regardless of declaration order, and that
// generated Go matches eval.EvalFunc boundary validation on every element.
func TestTrack0cSharedListValidatorKeyingAndElemBounds(t *testing.T) {
	srcShortFirst := `fari 5
export application list_validator_short_first

export pure fn check_short(xs: Seq<Utf8<0, 32>, 0, 16>) -> UInt64
  seq_len(xs)
end

export pure fn check_long(xs: Seq<Utf8<0, 256>, 0, 16>) -> UInt64
  seq_len(xs)
end

export pure fn check_set_short(xs: Set<Utf8<0, 32>, 16>) -> UInt64
  set_len(xs)
end

export pure fn check_set_long(xs: Set<Utf8<0, 256>, 16>) -> UInt64
  set_len(xs)
end

export pure fn check_nested_short(xs: Seq<Seq<Utf8<0, 32>, 0, 4>, 0, 8>) -> UInt64
  seq_len(xs)
end

export pure fn check_nested_long(xs: Seq<Seq<Utf8<0, 256>, 0, 4>, 0, 8>) -> UInt64
  seq_len(xs)
end
`

	srcLongFirst := `fari 5
export application list_validator_long_first

export pure fn check_long(xs: Seq<Utf8<0, 256>, 0, 16>) -> UInt64
  seq_len(xs)
end

export pure fn check_short(xs: Seq<Utf8<0, 32>, 0, 16>) -> UInt64
  seq_len(xs)
end

export pure fn check_set_long(xs: Set<Utf8<0, 256>, 16>) -> UInt64
  set_len(xs)
end

export pure fn check_set_short(xs: Set<Utf8<0, 32>, 16>) -> UInt64
  set_len(xs)
end

export pure fn check_nested_long(xs: Seq<Seq<Utf8<0, 256>, 0, 4>, 0, 8>) -> UInt64
  seq_len(xs)
end

export pure fn check_nested_short(xs: Seq<Seq<Utf8<0, 32>, 0, 4>, 0, 8>) -> UInt64
  seq_len(xs)
end
`

	for _, tc := range []struct {
		name string
		src  string
	}{
		{name: "short32_declared_first", src: srcShortFirst},
		{name: "long256_declared_first", src: srcLongFirst},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prog, out := compileTrack0cSource(t, tc.name+".fari", tc.src)
			codeStr := string(out.Code)

			vShort := extractImplValidatorName(t, codeStr, "f5Impl_check_short")
			vLong := extractImplValidatorName(t, codeStr, "f5Impl_check_long")
			if vShort == vLong {
				t.Fatalf("Seq<Utf8<0,32>,0,16> and Seq<Utf8<0,256>,0,16> wrongly shared validator %s", vShort)
			}

			vSetShort := extractImplValidatorName(t, codeStr, "f5Impl_check_set_short")
			vSetLong := extractImplValidatorName(t, codeStr, "f5Impl_check_set_long")
			if vSetShort == vSetLong {
				t.Fatalf("Set<Utf8<0,32>,16> and Set<Utf8<0,256>,16> wrongly shared validator %s", vSetShort)
			}

			vNestedShort := extractImplValidatorName(t, codeStr, "f5Impl_check_nested_short")
			vNestedLong := extractImplValidatorName(t, codeStr, "f5Impl_check_nested_long")
			if vNestedShort == vNestedLong {
				t.Fatalf("nested Seq<Seq<Utf8<0,32>>> and Seq<Seq<Utf8<0,256>>> wrongly shared validator %s", vNestedShort)
			}

			s32 := strings.Repeat("a", 32)
			s33 := strings.Repeat("b", 33)
			s256 := strings.Repeat("c", 256)
			s257 := strings.Repeat("d", 257)
			// 32 UTF-8 bytes (8 * 4-byte emoji) vs 33 UTF-8 bytes (7*4 + 5 = 33 bytes)
			utf32 := strings.Repeat("😀", 8)
			utf33 := strings.Repeat("😀", 8) + "x"

			// Differential eval verification.
			evalExpectOK := func(fn string, arg eval.Value, want uint64) {
				t.Helper()
				er, err := eval.EvalFunc(prog, fn, []eval.Value{arg}, nil)
				if err != nil {
					t.Fatalf("eval.EvalFunc(%s) unexpected error: %v", fn, err)
				}
				if er.Value.Kind != eval.ValUInt || er.Value.UintVal != want {
					t.Fatalf("eval.EvalFunc(%s) = %#v, want %d", fn, er.Value, want)
				}
			}
			evalExpectErr := func(fn string, arg eval.Value) {
				t.Helper()
				if _, err := eval.EvalFunc(prog, fn, []eval.Value{arg}, nil); err == nil {
					t.Fatalf("eval.EvalFunc(%s) expected boundary error, got nil", fn)
				}
			}

			evalExpectOK("check_short", eval.SeqVal(16, eval.StringVal(s32)), 1)
			evalExpectOK("check_short", eval.SeqVal(16, eval.StringVal(utf32)), 1)
			evalExpectErr("check_short", eval.SeqVal(16, eval.StringVal("ok"), eval.StringVal(s33)))
			evalExpectErr("check_short", eval.SeqVal(16, eval.StringVal(utf33)))
			evalExpectOK("check_long", eval.SeqVal(16, eval.StringVal(s256)), 1)
			evalExpectErr("check_long", eval.SeqVal(16, eval.StringVal(s257)))

			evalExpectOK("check_set_short", eval.SetVal(16, eval.StringVal(s32)), 1)
			evalExpectErr("check_set_short", eval.SetVal(16, eval.StringVal(s33)))
			evalExpectOK("check_set_long", eval.SetVal(16, eval.StringVal(s256)), 1)
			evalExpectErr("check_set_long", eval.SetVal(16, eval.StringVal(s257)))

			evalExpectOK("check_nested_short", eval.SeqVal(8, eval.SeqVal(4, eval.StringVal(s32))), 1)
			evalExpectErr("check_nested_short", eval.SeqVal(8, eval.SeqVal(4, eval.StringVal(s33))))
			evalExpectOK("check_nested_long", eval.SeqVal(8, eval.SeqVal(4, eval.StringVal(s256))), 1)
			evalExpectErr("check_nested_long", eval.SeqVal(8, eval.SeqVal(4, eval.StringVal(s257))))

			driver := `package track0cpkg

import (
	"strings"
	"testing"
)

func TestValidatorElemBoundsParity(t *testing.T) {
	s32 := strings.Repeat("a", 32)
	s33 := strings.Repeat("b", 33)
	s256 := strings.Repeat("c", 256)
	s257 := strings.Repeat("d", 257)
	utf32 := strings.Repeat("😀", 8)
	utf33 := strings.Repeat("😀", 8) + "x"

	if n, err := TryCheckShort([]string{s32}); err != nil || n != 1 {
		t.Fatalf("TryCheckShort(32B) = (%d, %v), want (1, nil)", n, err)
	}
	if n, err := TryCheckShort([]string{utf32}); err != nil || n != 1 {
		t.Fatalf("TryCheckShort(utf32) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckShort([]string{"ok", s33}); err == nil {
		t.Fatalf("TryCheckShort([ok, 33B]) unexpectedly succeeded")
	}
	if _, err := TryCheckShort([]string{utf33}); err == nil {
		t.Fatalf("TryCheckShort(utf33) unexpectedly succeeded")
	}
	if _, err := TryCheckShort(make([]string, 17)); err == nil {
		t.Fatalf("TryCheckShort(len 17) unexpectedly succeeded")
	}

	if n, err := TryCheckLong([]string{s256}); err != nil || n != 1 {
		t.Fatalf("TryCheckLong(256B) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckLong([]string{s257}); err == nil {
		t.Fatalf("TryCheckLong(257B) unexpectedly succeeded")
	}

	if n, err := TryCheckSetShort(F5Set[string]{Items: []string{s32}}); err != nil || n != 1 {
		t.Fatalf("TryCheckSetShort(32B) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckSetShort(F5Set[string]{Items: []string{s33}}); err == nil {
		t.Fatalf("TryCheckSetShort(33B) unexpectedly succeeded")
	}
	if n, err := TryCheckSetLong(F5Set[string]{Items: []string{s256}}); err != nil || n != 1 {
		t.Fatalf("TryCheckSetLong(256B) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckSetLong(F5Set[string]{Items: []string{s257}}); err == nil {
		t.Fatalf("TryCheckSetLong(257B) unexpectedly succeeded")
	}

	if n, err := TryCheckNestedShort([][]string{{s32}}); err != nil || n != 1 {
		t.Fatalf("TryCheckNestedShort(32B) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckNestedShort([][]string{{s33}}); err == nil {
		t.Fatalf("TryCheckNestedShort(33B) unexpectedly succeeded")
	}
	if n, err := TryCheckNestedLong([][]string{{s256}}); err != nil || n != 1 {
		t.Fatalf("TryCheckNestedLong(256B) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckNestedLong([][]string{{s257}}); err == nil {
		t.Fatalf("TryCheckNestedLong(257B) unexpectedly succeeded")
	}
}
`
			runGeneratedModuleOffline(t, "track0cpkg", out.Code, driver)
		})
	}
}

// TestTrack0cCastNarrowingAndBytesElemBounds verifies that narrowing casts
// (Utf8<0,256> -> Result<Utf8<0,32>, Unit> and Seq<Utf8<0,32>, 0, 16> -> Result<Seq<Utf8<0,32>, 0, 8>, Unit>)
// and Seq<Bytes<0,32>, 0, 16> vs Seq<Bytes<0,256>, 0, 16> enforce declared element
// and outer bounds identically in eval and emitted Go.
func TestTrack0cCastNarrowingAndBytesElemBounds(t *testing.T) {
	sp := testSpan("cast_narrow.fari", 1, 1)
	u32 := ir.TUtf8(0, 32)
	u256 := ir.TUtf8(0, 256)
	resU32 := ir.TResult(u32, ir.TUnit())
	seq32 := ir.TSeq(u32, 0, 16)
	seq32Short := ir.TSeq(u32, 0, 8)
	resSeq32Short := ir.TResult(seq32Short, ir.TUnit())
	bytes32 := ir.TSeq(ir.TBytes(0, 32), 0, 16)
	bytes256 := ir.TSeq(ir.TBytes(0, 256), 0, 16)

	prog := ir.NewProgram("cast_narrow")
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "narrow_elem",
			Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: u256, Span: sp}},
			Return: resU32,
			Body: &ir.Expr{
				Kind:  ir.ExprCast,
				Value: ir.EVar("s", u256, sp),
				Type:  resU32,
				Span:  sp,
			},
			Span: sp,
		},
		{
			Name:   "narrow_seq",
			Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: seq32, Span: sp}},
			Return: resSeq32Short,
			Body: &ir.Expr{
				Kind:  ir.ExprCast,
				Value: ir.EVar("xs", seq32, sp),
				Type:  resSeq32Short,
				Span:  sp,
			},
			Span: sp,
		},
		{
			Name:   "check_bytes_short",
			Export: true,
			Params: []ir.ParamDecl{{Name: "bs", Type: bytes32, Span: sp}},
			Return: ir.TUInt64(),
			Body: &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollSeqLen,
				Target: ir.EVar("bs", bytes32, sp),
				Type:   ir.TUInt64(),
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name:   "check_bytes_long",
			Export: true,
			Params: []ir.ParamDecl{{Name: "bs", Type: bytes256, Span: sp}},
			Return: ir.TUInt64(),
			Body: &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollSeqLen,
				Target: ir.EVar("bs", bytes256, sp),
				Type:   ir.TUInt64(),
				Span:   sp,
			},
			Span: sp,
		},
	}

	if vr, diags := ir.Verify(prog); !vr.Valid || diags.HasErrors() {
		t.Fatalf("ir.Verify failed: %v", diags)
	}
	if _, adiags := caps.Admit(prog, caps.TargetGoLib); adiags.HasErrors() {
		t.Fatalf("caps.Admit failed: %v", adiags)
	}
	out, err := emitgo.Emit(prog, emitgo.Options{Package: "castpkg", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	codeStr := string(out.Code)
	vBytesShort := extractImplValidatorName(t, codeStr, "f5Impl_check_bytes_short")
	vBytesLong := extractImplValidatorName(t, codeStr, "f5Impl_check_bytes_long")
	if vBytesShort == vBytesLong {
		t.Fatalf("Seq<Bytes<0,32>,0,16> and Seq<Bytes<0,256>,0,16> wrongly shared validator %s", vBytesShort)
	}

	s32 := strings.Repeat("k", 32)
	s33 := strings.Repeat("m", 33)

	erOK, err := eval.EvalFunc(prog, "narrow_elem", []eval.Value{eval.StringVal(s32)}, nil)
	if err != nil || erOK.Value.Kind != eval.ValResult || !erOK.Value.IsOk {
		t.Fatalf("eval.EvalFunc(narrow_elem, 32B) = (%#v, %v), want Ok", erOK.Value, err)
	}
	erErr, err := eval.EvalFunc(prog, "narrow_elem", []eval.Value{eval.StringVal(s33)}, nil)
	if err != nil || erErr.Value.Kind != eval.ValResult || erErr.Value.IsOk {
		t.Fatalf("eval.EvalFunc(narrow_elem, 33B) = (%#v, %v), want Err", erErr.Value, err)
	}
	erSeqOK, err := eval.EvalFunc(prog, "narrow_seq", []eval.Value{eval.SeqVal(16, eval.StringVal(s32))}, nil)
	if err != nil || erSeqOK.Value.Kind != eval.ValResult || !erSeqOK.Value.IsOk {
		t.Fatalf("eval.EvalFunc(narrow_seq, len 1) = (%#v, %v), want Ok", erSeqOK.Value, err)
	}
	nine := make([]eval.Value, 9)
	for i := range nine {
		nine[i] = eval.StringVal("x")
	}
	erSeqErr, err := eval.EvalFunc(prog, "narrow_seq", []eval.Value{eval.SeqVal(16, nine...)}, nil)
	if err != nil || erSeqErr.Value.Kind != eval.ValResult || erSeqErr.Value.IsOk {
		t.Fatalf("eval.EvalFunc(narrow_seq, len 9) = (%#v, %v), want Err", erSeqErr.Value, err)
	}
	if er, err := eval.EvalFunc(prog, "check_bytes_short", []eval.Value{eval.SeqVal(16, eval.BytesVal(make([]byte, 32)))}, nil); err != nil || er.Value.UintVal != 1 {
		t.Fatalf("eval check_bytes_short(32B) = (%#v, %v), want 1", er.Value, err)
	}
	if _, err := eval.EvalFunc(prog, "check_bytes_short", []eval.Value{eval.SeqVal(16, eval.BytesVal(make([]byte, 33)))}, nil); err == nil {
		t.Fatalf("eval check_bytes_short(33B) unexpectedly succeeded")
	}
	if er, err := eval.EvalFunc(prog, "check_bytes_long", []eval.Value{eval.SeqVal(16, eval.BytesVal(make([]byte, 256)))}, nil); err != nil || er.Value.UintVal != 1 {
		t.Fatalf("eval check_bytes_long(256B) = (%#v, %v), want 1", er.Value, err)
	}
	if _, err := eval.EvalFunc(prog, "check_bytes_long", []eval.Value{eval.SeqVal(16, eval.BytesVal(make([]byte, 257)))}, nil); err == nil {
		t.Fatalf("eval check_bytes_long(257B) unexpectedly succeeded")
	}

	driver := `package castpkg

import (
	"strings"
	"testing"
)

func TestCastNarrowingAndBytesParity(t *testing.T) {
	s32 := strings.Repeat("k", 32)
	s33 := strings.Repeat("m", 33)

	rOK, err := TryNarrowElem(s32)
	if err != nil || !rOK.Ok || rOK.Val != s32 {
		t.Fatalf("TryNarrowElem(32B) = (%+v, %v), want Ok", rOK, err)
	}
	rErr, err := TryNarrowElem(s33)
	if err != nil || rErr.Ok {
		t.Fatalf("TryNarrowElem(33B) = (%+v, %v), want Err", rErr, err)
	}

	rsOK, err := TryNarrowSeq([]string{s32})
	if err != nil || !rsOK.Ok || len(rsOK.Val) != 1 || rsOK.Val[0] != s32 {
		t.Fatalf("TryNarrowSeq(len 1) = (%+v, %v), want Ok", rsOK, err)
	}
	nine := []string{"x", "x", "x", "x", "x", "x", "x", "x", "x"}
	rsErr, err := TryNarrowSeq(nine)
	if err != nil || rsErr.Ok {
		t.Fatalf("TryNarrowSeq(len 9) = (%+v, %v), want Err", rsErr, err)
	}

	if n, err := TryCheckBytesShort([][]byte{make([]byte, 32)}); err != nil || n != 1 {
		t.Fatalf("TryCheckBytesShort(32B) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckBytesShort([][]byte{make([]byte, 33)}); err == nil {
		t.Fatalf("TryCheckBytesShort(33B) unexpectedly succeeded")
	}
	if n, err := TryCheckBytesLong([][]byte{make([]byte, 256)}); err != nil || n != 1 {
		t.Fatalf("TryCheckBytesLong(256B) = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := TryCheckBytesLong([][]byte{make([]byte, 257)}); err == nil {
		t.Fatalf("TryCheckBytesLong(257B) unexpectedly succeeded")
	}
}
`
	runGeneratedModuleOffline(t, "castpkg", out.Code, driver)
}

// TestTrack0cRepeatContinueVarAliasingDifferential verifies repeat continue(...)
// bare-variable swap, 3-way rotation, arithmetic aliasing, and Seq swap parity
// between eval.EvalFunc and generated Go.
func TestTrack0cRepeatContinueVarAliasingDifferential(t *testing.T) {
	src := `fari 5
export application repeat_continue_aliasing

export pure fn swap2(n: UInt64, a0: Int64, b0: Int64) -> Int64
  repeat max_iters 16 with i: UInt64 = 0u64, a: Int64 = a0, b: Int64 = b0
    if i >= n then
      break a * 100i64 + b
    end
    continue(i + 1u64, b, a)
  end
end

export pure fn shift3_left(n: UInt64, a0: Int64, b0: Int64, c0: Int64) -> Int64
  repeat max_iters 16 with i: UInt64 = 0u64, a: Int64 = a0, b: Int64 = b0, c: Int64 = c0
    if i >= n then
      break a * 10000i64 + b * 100i64 + c
    end
    continue(i + 1u64, b, c, a)
  end
end

export pure fn shift3_right(n: UInt64, a0: Int64, b0: Int64, c0: Int64) -> Int64
  repeat max_iters 16 with i: UInt64 = 0u64, a: Int64 = a0, b: Int64 = b0, c: Int64 = c0
    if i >= n then
      break a * 10000i64 + b * 100i64 + c
    end
    continue(i + 1u64, c, a, b)
  end
end

export pure fn arith_alias(n: UInt64, a0: Int64, b0: Int64) -> Int64
  repeat max_iters 16 with i: UInt64 = 0u64, a: Int64 = a0, b: Int64 = b0
    if i >= n then
      break a * 1000i64 + b
    end
    continue(i + 1u64, a + b, a - b)
  end
end

export pure fn seq_swap(n: UInt64, x0: Seq<Utf8<0, 16>, 0, 4>, y0: Seq<Utf8<0, 16>, 0, 4>) -> Utf8<0, 32>
  repeat max_iters 16 with i: UInt64 = 0u64, x: Seq<Utf8<0, 16>, 0, 4> = x0, y: Seq<Utf8<0, 16>, 0, 4> = y0
    if i >= n then
      break seq_get(x, 0u64).unwrap_or("?")
    end
    continue(i + 1u64, y, x)
  end
end
`
	prog, out := compileTrack0cSource(t, "repeat_continue.fari", src)

	var goChecks strings.Builder
	for n := uint64(0); n <= 5; n++ {
		erSwap, err := eval.EvalFunc(prog, "swap2", []eval.Value{eval.UInt64Val(n), eval.Int64Val(11), eval.Int64Val(29)}, nil)
		if err != nil {
			t.Fatalf("eval swap2(%d) failed: %v", n, err)
		}
		fmt.Fprintf(&goChecks, "\tif got, err := TrySwap2(%d, 11, 29); err != nil || got != %d { t.Fatalf(\"TrySwap2(%d) = (%%d, %%v), want %d\", got, err) }\n", n, erSwap.Value.IntVal, n, erSwap.Value.IntVal)

		erLeft, err := eval.EvalFunc(prog, "shift3_left", []eval.Value{eval.UInt64Val(n), eval.Int64Val(1), eval.Int64Val(2), eval.Int64Val(3)}, nil)
		if err != nil {
			t.Fatalf("eval shift3_left(%d) failed: %v", n, err)
		}
		fmt.Fprintf(&goChecks, "\tif got, err := TryShift3Left(%d, 1, 2, 3); err != nil || got != %d { t.Fatalf(\"TryShift3Left(%d) = (%%d, %%v), want %d\", got, err) }\n", n, erLeft.Value.IntVal, n, erLeft.Value.IntVal)

		erRight, err := eval.EvalFunc(prog, "shift3_right", []eval.Value{eval.UInt64Val(n), eval.Int64Val(1), eval.Int64Val(2), eval.Int64Val(3)}, nil)
		if err != nil {
			t.Fatalf("eval shift3_right(%d) failed: %v", n, err)
		}
		fmt.Fprintf(&goChecks, "\tif got, err := TryShift3Right(%d, 1, 2, 3); err != nil || got != %d { t.Fatalf(\"TryShift3Right(%d) = (%%d, %%v), want %d\", got, err) }\n", n, erRight.Value.IntVal, n, erRight.Value.IntVal)

		erArith, err := eval.EvalFunc(prog, "arith_alias", []eval.Value{eval.UInt64Val(n), eval.Int64Val(7), eval.Int64Val(3)}, nil)
		if err != nil {
			t.Fatalf("eval arith_alias(%d) failed: %v", n, err)
		}
		fmt.Fprintf(&goChecks, "\tif got, err := TryArithAlias(%d, 7, 3); err != nil || got != %d { t.Fatalf(\"TryArithAlias(%d) = (%%d, %%v), want %d\", got, err) }\n", n, erArith.Value.IntVal, n, erArith.Value.IntVal)

		erSeq, err := eval.EvalFunc(prog, "seq_swap", []eval.Value{
			eval.UInt64Val(n),
			eval.SeqVal(4, eval.StringVal("alpha")),
			eval.SeqVal(4, eval.StringVal("beta")),
		}, nil)
		if err != nil {
			t.Fatalf("eval seq_swap(%d) failed: %v", n, err)
		}
		fmt.Fprintf(&goChecks, "\tif got, err := TrySeqSwap(%d, []string{\"alpha\"}, []string{\"beta\"}); err != nil || got != %q { t.Fatalf(\"TrySeqSwap(%d) = (%%q, %%v), want %s\", got, err) }\n", n, erSeq.Value.StrVal, n, erSeq.Value.StrVal)
	}

	driver := fmt.Sprintf(`package track0cpkg

import "testing"

func TestRepeatContinueDifferential(t *testing.T) {
%s
}
`, goChecks.String())

	runGeneratedModuleOffline(t, "track0cpkg", out.Code, driver)
}
