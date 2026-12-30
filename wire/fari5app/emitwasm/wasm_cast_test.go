package emitwasm_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitwasm"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// jsNumber writes v as the argument or result that the module's JavaScript
// interface uses for it.
func jsNumber(v eval.Value) string {
	switch v.Kind {
	case eval.ValUInt:
		if v.Width == ir.TypeUInt64 {
			return fmt.Sprintf("%dn", v.UintVal)
		}
		return strconv.FormatUint(v.UintVal, 10)
	case eval.ValInt:
		if v.Width != ir.TypeInt64 {
			return strconv.FormatInt(v.IntVal, 10)
		}
	case eval.ValFloat64:
		if v.FloatVal == 0 && math.Signbit(v.FloatVal) {
			return "-0"
		}
		return strconv.FormatFloat(v.FloatVal, 'g', -1, 64)
	}
	return fmt.Sprintf("%dn", v.IntVal)
}

// castInputs are the edges of every type, the halves between whole numbers and
// some random values, as far as they fit t.
func castInputs(t *ir.Type, r *rand.Rand) []eval.Value {
	if t.Kind == ir.TypeFloat64 {
		var out []eval.Value
		for _, x := range []float64{0, 0.1, 0.2, 0.5, 1, 1.5, 1.9, 2.5, 127.5, 128, 255.5, 256, 32767.5, 65535.5, 2147483647.5, 4294967295.5,
			999999999.5, 4503599627370497.5, 9007199254740992, 1e12, 9223372036854774784, 9223372036854775808, 18446744073709549568, 18446744073709551616,
			1e-18, 5e-19, 1.5e-18, 5e-324, 1e-300, 1e300, 9.223372036854775, 9.223372036854776, 0.000001, 0.0000005, 0.0000015} {
			out = append(out, eval.Float64Val(x, *t.Float), eval.Float64Val(-x, *t.Float))
		}
		for i := 0; i < 20; i++ {
			out = append(out, eval.Float64Val((r.Float64()-0.5)*math.Pow(10, float64(r.Intn(40)-20)), *t.Float))
		}
		return out
	}
	raw := []int64{0, 1, 2, 3, 4, 5, 9, 10, 15, 25, 49, 50, 51, 100, 127, 128, 149, 150, 151, 190, 250, 255, 256, 350, 32767, 32768, 65535, 65536,
		500000, 1500000, 2147483647, 2147483648, 4294967295, 4294967296, 999999999, 123456789012345678, 999999999999999999,
		500000000000000000, 1500000000000000000, 2500000000000000000, 9007199254740993, math.MaxInt64}
	for i := 0; i < 20; i++ {
		raw = append(raw, r.Int63()>>r.Intn(63))
	}
	var out []eval.Value
	for _, n := range raw {
		switch {
		case ir.IsUInt(t):
			out = append(out, eval.UIntValWithKind(uint64(n), t.Kind), eval.UIntValWithKind(math.MaxUint64-uint64(n), t.Kind))
		case t.Kind == ir.TypeFixed:
			out = append(out, eval.FixedVal(n, t.Scale, t.Precision, t.Rounding), eval.FixedVal(-n-1, t.Scale, t.Precision, t.Rounding))
		default:
			out = append(out, eval.IntValWithKind(n, t.Kind), eval.IntValWithKind(-n-1, t.Kind))
		}
	}
	return out
}

// Every numeric cast must give what the evaluator gives, or trap where it does.
func TestEmitWasmNumericCastsMatchEvaluator(t *testing.T) {
	modes := []ir.RoundingMode{ir.RoundHalfEven, ir.RoundHalfUp, ir.RoundTrunc, ir.RoundFloor, ir.RoundCeil}
	policies := []ir.OverflowPolicy{ir.OverflowChecked, ir.OverflowSaturating, ir.OverflowExact}
	types := func(mode ir.RoundingMode) []*ir.Type {
		pol := ir.DefaultFloat64Policy()
		pol.Rounding = mode
		return []*ir.Type{
			ir.TInt8(), ir.TInt16(), ir.TInt32(), ir.TInt64(), ir.TUInt8(), ir.TUInt16(), ir.TUInt32(), ir.TUInt64(), ir.TFloat64(pol),
			ir.TFixed(0, 9, mode), ir.TFixed(2, 9, mode), ir.TFixed(2, 0, mode), ir.TFixed(6, 18, mode), ir.TFixed(18, 0, mode),
		}
	}
	s := sp("casts.fari", 1, 1)
	p := ir.NewProgram("casts")
	p.Profile.AllowFloat64 = true
	seen := map[string]bool{}
	for i, mode := range modes {
		for _, src := range types(mode) {
			for _, dst := range types(modes[(i+2)%len(modes)]) {
				for _, pol := range policies {
					if key := src.String() + dst.String() + string(pol); seen[key] {
						continue
					} else {
						seen[key] = true
					}
					p.Functions = append(p.Functions, ir.FuncDecl{
						Name: fmt.Sprintf("f%d", len(p.Functions)), Export: true, Span: s,
						Params: []ir.ParamDecl{{Name: "a", Type: src, Span: s}}, Return: dst,
						Body: &ir.Expr{Kind: ir.ExprCast, Type: dst, Overflow: pol, Span: s, Value: ir.EVar("a", src, s)},
					})
				}
			}
		}
	}
	out, err := emitwasm.Emit(p, emitwasm.Options{})
	if err != nil {
		t.Fatal(err)
	}

	r := rand.New(rand.NewSource(1))
	var js strings.Builder
	js.WriteString("const cases = [\n")
	calls := 0
	for _, fn := range p.Functions {
		// The evaluator sets up the whole program for each call, so give it one function.
		one := ir.NewProgram("one")
		one.Profile = p.Profile
		one.Functions = []ir.FuncDecl{fn}
		vr, diags := ir.Verify(one)
		if diags.HasErrors() {
			t.Fatal(diags.Error())
		}
		for _, in := range castInputs(fn.Params[0].Type, r) {
			want := ""
			res, err := eval.EvalFunc(one, fn.Name, []eval.Value{in}, &eval.EvalOptions{Verified: vr})
			var ee *eval.EvalError
			switch {
			case err == nil:
				want = jsNumber(res.Value)
			case errors.As(err, &ee) && ee.Code == eval.ErrOverflow:
				want = `"trap 1"`
			case errors.As(err, &ee) && ee.Code == eval.ErrInvalidInput || ee != nil && ee.Code == eval.ErrBoundsViolation:
				continue // the input does not fit its own type
			default:
				t.Fatalf("%s(%s): %v", fn.Name, jsNumber(in), err)
			}
			calls++
			fmt.Fprintf(&js, "[%q,%s,%s,%q],\n", fn.Name, jsNumber(in), want, fmt.Sprintf("%s as %s, %s", fn.Params[0].Type, fn.Return, fn.Body.Overflow))
		}
	}
	if calls < 50000 {
		t.Fatalf("only %d casts to compare", calls)
	}
	js.WriteString(`];
// Node takes milliseconds per trap when the catch is in the loop itself.
const cast = (fn, x) => {
  try {
    return E[fn](x);
  } catch (_) {
    return "trap " + E.fari_last_error.value;
  }
};
let bad = 0;
for (const [fn, x, want, what] of cases) {
  let got = cast(fn, x);
  // The interface returns unsigned results as signed ones.
  if (typeof got === "bigint" && want > 0x7fffffffffffffffn) got = BigInt.asUintN(64, got);
  if (typeof got === "number" && what.includes("as UInt32")) got = got >>> 0;
  if (!Object.is(got, want) && bad++ < 20) print(fn + "(" + String(x) + ") " + what + ": got " + String(got) + ", want " + String(want));
}
print(bad + " wrong");
`)
	if got := runWasmJS(t, out.Wasm, js.String()); got != "0 wrong" {
		t.Fatalf("of %d casts:\n%s", calls, got)
	}
}

func TestEmitWasmCastsFromSource(t *testing.T) {
	res, diags := frontend.Compile("casts.fari", []byte(`fari 5
export application casts

profile name "casts" max_loop_steps 1000 max_alloc_bytes 1048576 max_call_depth 24 allow_float64 true

export pure fn price(a: Fixed<2, 9, floor>) -> Int64
  a as Int64
end
export pure fn whole(a: Float64) -> Int64
  a as Int64
end
export pure fn millis(a: Duration<s>) -> Duration<ms>
  a as Duration<ms>
end
export pure fn seconds(a: Timestamp<ms>) -> Timestamp<s>
  a as Timestamp<s>
end
export pure fn looped() -> Int64
  repeat max_iters 5 with i: Int64 = 0, x: Float64 = 2.5, sum: Int64 = 0 do
    if i >= 4 then
      break sum
    end
    continue(i + 1, 0.0 - x / 2.0, sum * 10 + (x as Int64))
  end
end
`))
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	out, err := emitwasm.Emit(res.Program, emitwasm.Options{})
	if err != nil {
		t.Fatal(err)
	}
	loop, err := eval.EvalFunc(res.Program, "looped", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := runWasmJS(t, out.Wasm, `
const trap = (f) => { try { return f(); } catch (_) { return "trap" + E.fari_last_error.value; } };
print([E.price(190n), E.price(-10n), E.whole(1.9), E.whole(2.5), trap(() => E.whole(NaN)), trap(() => E.whole(1e300)),
  E.millis(-2n), trap(() => E.millis(9223372036854775807n)), E.seconds(-1999n), E.looped()].join(" "));
`)
	if want := fmt.Sprintf("1 -1 2 2 trap4 trap1 -2000 trap1 -1 %d", loop.Value.IntVal); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// A cast to Result would have to build the error. Until it can, refuse it.
func TestEmitWasmRefusesResultCasts(t *testing.T) {
	res, diags := frontend.Compile("casts.fari", []byte(`fari 5
export application casts

export pure fn f(a: Int64) -> Result<Int8, Unit>
  a as Result<Int8, Unit>
end
`))
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	if _, err := emitwasm.Emit(res.Program, emitwasm.Options{}); err == nil || !strings.Contains(err.Error(), "unsupported wasm cast") {
		t.Fatalf("got %v, want an unsupported cast", err)
	}
}
