package emitwasm_test

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitwasm"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Fixed sums and Float64 quotients must match the evaluator under every
// policy, including those that no Fari source asks for.
func TestEmitWasmArithmeticFollowsPolicies(t *testing.T) {
	s := sp("arith.fari", 1, 1)
	p := ir.NewProgram("arith")
	p.Profile.AllowFloat64 = true
	var js strings.Builder
	js.WriteString("const cases = [\n")
	inputs := map[string][]eval.Value{}
	add := func(op ir.BinOp, ty *ir.Type, pol ir.OverflowPolicy, in []eval.Value) {
		name := fmt.Sprintf("f%d", len(p.Functions))
		inputs[name] = in
		p.Functions = append(p.Functions, ir.FuncDecl{
			Name: name, Export: true, Span: s, Return: ty,
			Params: []ir.ParamDecl{{Name: "a", Type: ty, Span: s}, {Name: "b", Type: ty, Span: s}},
			Body:   &ir.Expr{Kind: ir.ExprBinary, BinOp: op, Type: ty, Overflow: pol, Span: s, Left: ir.EVar("a", ty, s), Right: ir.EVar("b", ty, s)},
		})
	}
	for _, precision := range []uint8{0, 1, 4, 9, 18} {
		ty := ir.TFixed(min(precision, 2), precision, ir.RoundFloor)
		most := int64(math.MaxInt64)
		if precision > 0 {
			most = int64(math.Pow10(int(precision))) - 1
		}
		var in []eval.Value
		for _, n := range []int64{0, 1, -1, most / 2, most/2 + 1, most - 1, 1 - most, most, -most} {
			in = append(in, eval.FixedVal(n, ty.Scale, ty.Precision, ty.Rounding))
		}
		for _, pol := range []ir.OverflowPolicy{"", ir.OverflowChecked, ir.OverflowSaturating, ir.OverflowExact} {
			add(ir.OpAdd, ty, pol, in)
			add(ir.OpSub, ty, pol, in)
		}
	}
	for _, nan := range []ir.NaNPolicy{ir.NaNReject, ir.NaNCanonical, ir.NaNAllow} {
		for _, inf := range []ir.InfPolicy{ir.InfReject, ir.InfAllow} {
			pol := ir.Float64Policy{NaN: nan, Inf: inf, Rounding: ir.RoundHalfEven}
			var in []eval.Value
			for _, x := range []float64{0, math.Copysign(0, -1), 1, -3, 1e300, 1e-300, math.Inf(1), math.Inf(-1), math.NaN()} {
				if math.IsNaN(x) && nan == ir.NaNReject || math.IsInf(x, 0) && inf == ir.InfReject {
					continue
				}
				in = append(in, eval.Float64Val(x, pol))
			}
			add(ir.OpDiv, ir.TFloat64(pol), "", in)
		}
	}
	js64 := func(v eval.Value) string { return strings.Replace(jsNumber(v), "Inf", "Infinity", 1) }
	traps := map[eval.ErrCode]int{eval.ErrOverflow: 1, eval.ErrDivByZero: 2, eval.ErrFloatPolicy: 4}
	hit := map[int]int{}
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
		for _, a := range inputs[fn.Name] {
			for _, b := range inputs[fn.Name] {
				res, err := eval.EvalFunc(one, fn.Name, []eval.Value{a, b}, &eval.EvalOptions{Verified: vr})
				want := ""
				var ee *eval.EvalError
				if err == nil {
					want = js64(res.Value)
				} else if errors.As(err, &ee) && traps[ee.Code] > 0 {
					want = fmt.Sprintf(`"trap %d"`, traps[ee.Code])
					hit[traps[ee.Code]]++
				} else {
					t.Fatalf("%s(%s, %s): %v", fn.Name, js64(a), js64(b), err)
				}
				calls++
				fmt.Fprintf(&js, "[%q,%s,%s,%s,%q],\n", fn.Name, js64(a), js64(b), want, fmt.Sprintf("%s %s %s %+v", fn.Body.BinOp, fn.Return, fn.Body.Overflow, fn.Return.Float))
			}
		}
	}
	if calls < 3000 || len(hit) != 3 {
		t.Fatalf("%d calls, traps %v", calls, hit)
	}
	js.WriteString(`];
const run = (fn, a, b) => {
  try {
    return E[fn](a, b);
  } catch (_) {
    return "trap " + E.fari_last_error.value;
  }
};
let bad = 0;
for (const [fn, a, b, want, what] of cases) {
  const got = run(fn, a, b);
  if (!Object.is(got, want) && bad++ < 20) print(what + " (" + String(a) + ", " + String(b) + "): got " + String(got) + ", want " + String(want));
}
print(bad + " wrong");
`)
	out, err := emitwasm.Emit(p, emitwasm.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := runWasmJS(t, out.Wasm, js.String()); got != "0 wrong" {
		t.Fatalf("of %d calls:\n%s", calls, got)
	}
}
