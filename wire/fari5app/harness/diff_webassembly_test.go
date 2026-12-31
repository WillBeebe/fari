package harness

import (
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// The driver and the module each know the memory layout. Every function here
// takes a value apart or builds one, so that neither can hide a mistake by
// passing an address straight back.
func TestWasmTargetReadsAndWritesEveryType(t *testing.T) {
	u8 := func(n uint64) eval.Value { return eval.UIntValWithKind(n, ir.TypeUInt8) }
	u32 := func(n uint64) eval.Value { return eval.UIntValWithKind(n, ir.TypeUInt32) }
	i8 := func(n int64) eval.Value { return eval.IntValWithKind(n, ir.TypeInt8) }
	named := func(name string, v eval.Value) eval.NamedValue { return eval.NamedValue{Name: name, Value: v} }
	rec := func(a uint64, b int64, c string, d int64) eval.Value {
		return eval.RecordVal("R", named("a", u8(a)), named("b", eval.Int64Val(b)), named("c", eval.StringVal(c)), named("d", i8(d)))
	}
	shape := func(variant string, tag uint32, fs ...eval.NamedValue) eval.Value {
		return eval.ChoiceVal("Shape", variant, tag, fs...)
	}
	checkAgreement(t, `
export record R
  a: UInt8
  b: Int64
  c: Utf8<0, 16>
  d: Int8
end
export choice Color
  Red
  Green
end
export choice Shape
  Dot
  Line(from: UInt8, to: Int64)
  Named(name: Utf8<0, 16>, color: Color)
end
export pure fn bump(r: R) -> R
  R { a: r.a + 1u8, b: r.b - 1i64, c: r.c, d: r.d }
end
export pure fn swap(p: (UInt8, Float64)) -> (Float64, UInt8, UInt32)
  (p.1 + p.1, p.0, 4294967295u32)
end
export pure fn color(c: Color) -> Color
  match c
    Color.Red -> Color.Green
    Color.Green -> Color.Red
  end
end
export pure fn shape(s: Shape) -> Shape
  match s
    Shape.Dot -> Shape.Named("none", Color.Green)
    Shape.Line(from, to) -> Shape.Line(from + 1u8, to)
    Shape.Named(name, color) -> if color == Color.Red then Shape.Dot else Shape.Named(name, Color.Red) end
  end
end
export pure fn nth(xs: Seq<Option<UInt64>, 0, 3>, i: UInt64) -> Result<UInt64, Utf8<0, 8>>
  match xs.get(i)
    Some(x) -> match x
      Some(n) -> Ok(n)
      None -> Err("nothing")
    end
    None -> Err("outside")
  end
end
export pure fn pair(a: Bytes<0, 4>, b: Fixed<2, 9, floor>) -> Seq<(Bytes<0, 4>, Fixed<2, 9, floor>), 0, 2>
  [(a, b), (b"\xff\x00", b + b)]
end
export pure fn add(a: UInt32, b: UInt32) -> UInt32
  a + b
end
export pure fn div(a: Int8, b: Int8) -> Int8
  a / b
end
export pure fn shift(a: Int8, b: UInt32) -> Int8
  a << b
end
export pure fn finite(a: Float64) -> Float64
  a * a
end
`, []TargetKind{TargetEval, TargetWasm}, []agreementCase{
		{"bump", []eval.Value{rec(254, math.MinInt64+1, "é😀\x00", -128)}, `"c":{"kind":"str","v":"é😀`},
		{"bump", []eval.Value{rec(255, 0, "", 0)}, "F5-ARITH-OVERFLOW"},
		{"swap", []eval.Value{eval.TupleVal(u8(200), eval.Float64Val(math.Copysign(0, -1), ir.Float64Policy{}))}, `"-0"`},
		{"swap", []eval.Value{eval.TupleVal(u8(1), eval.Float64Val(0.1, ir.Float64Policy{}))}, `"0.2"`},
		{"color", []eval.Value{eval.ChoiceVal("Color", "Green", 2)}, `"Red"`},
		{"shape", []eval.Value{shape("Dot", 1)}, `"none"`},
		{"shape", []eval.Value{shape("Line", 2, named("from", u8(7)), named("to", eval.Int64Val(math.MinInt64)))}, `-9223372036854775808`},
		{"shape", []eval.Value{shape("Named", 3, named("name", eval.StringVal("x")), named("color", eval.ChoiceVal("Color", "Green", 2)))}, `"x"`},
		{"nth", []eval.Value{eval.SeqVal(3, eval.OptionNone(), eval.OptionSome(eval.UInt64Val(math.MaxUint64))), eval.UInt64Val(1)}, "18446744073709551615"},
		{"nth", []eval.Value{eval.SeqVal(3, eval.OptionNone()), eval.UInt64Val(0)}, "nothing"},
		{"nth", []eval.Value{eval.SeqVal(3), eval.UInt64Val(0)}, "outside"},
		{"pair", []eval.Value{eval.BytesVal([]byte{0, 128, 255}), eval.FixedVal(-190, 2, 9, ir.RoundFloor)}, "-380"},
		{"add", []eval.Value{u32(math.MaxUint32), u32(0)}, "4294967295"},
		{"add", []eval.Value{u32(math.MaxUint32), u32(1)}, "F5-ARITH-OVERFLOW"},
		{"div", []eval.Value{i8(1), i8(0)}, "F5-DIV-ZERO"},
		{"div", []eval.Value{i8(-128), i8(-1)}, "F5-ARITH-OVERFLOW"},
		{"shift", []eval.Value{i8(1), u32(8)}, "F5-ARITH-OVERFLOW"},
		{"finite", []eval.Value{eval.Float64Val(1e300, ir.Float64Policy{})}, "F5-FLOAT"},
	})
}

func TestWasmTargetDeclinesWhatItCannotCompile(t *testing.T) {
	prog := compileFor(t, "declined.fari", "fari 5\nexport application declined\n\nexport pure fn f(a: Map<UInt8, UInt8, 2>) -> UInt64\n  a.len()\nend\n")
	res, err := RunDifferentialCall(prog, "f", []eval.Value{eval.MapVal(2)}, &RunOptions{Targets: []TargetKind{TargetWasm}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Outcomes[1]; got.Status != OutcomeUnsupported || !strings.Contains(got.Error, "does not support type") {
		t.Errorf("got %+v", got)
	}
}

var withWasm = []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetOTP, TargetWasm}

func TestWasmEvaluatesTheFallbackFirst(t *testing.T) {
	n := func(n uint64) eval.Value { return eval.UIntValWithKind(n, ir.TypeUInt8) }
	checkAgreement(t, `
export pure fn trap(o: Option<UInt8>, a: UInt8) -> UInt8
  unwrap_or(o, 1u8 / a)
end
export pure fn both(a: UInt8) -> UInt8
  unwrap_or(Some(200u8 + a), 1u8 / a)
end
export pure fn leave(o: Option<UInt8>, a: UInt8) -> UInt8
  let v: UInt8 = unwrap_or(o, do
    if a > 5u8 then
      return a
    end
    2u8
  end)
  v + 100u8
end
export pure fn nested(o: Option<Utf8<0, 8>>, p: Option<Utf8<0, 8>>) -> Utf8<0, 8>
  unwrap_or(o, unwrap_or(p, "none"))
end
`, withWasm, []agreementCase{
		{"trap", []eval.Value{eval.OptionSome(n(7)), n(0)}, "F5-DIV-ZERO"},
		{"trap", []eval.Value{eval.OptionSome(n(7)), n(1)}, `"7"`},
		{"trap", []eval.Value{eval.OptionNone(), n(1)}, `"1"`},
		{"both", []eval.Value{n(0)}, "F5-DIV-ZERO"},
		{"both", []eval.Value{n(100)}, "F5-ARITH-OVERFLOW"},
		{"leave", []eval.Value{eval.OptionSome(n(1)), n(9)}, `"9"`},
		{"leave", []eval.Value{eval.OptionSome(n(1)), n(0)}, `"101"`},
		{"leave", []eval.Value{eval.OptionNone(), n(0)}, `"102"`},
		{"nested", []eval.Value{eval.OptionNone(), eval.OptionSome(eval.StringVal("p"))}, `"p"`},
		{"nested", []eval.Value{eval.OptionNone(), eval.OptionNone()}, `"none"`},
	})
}

func TestWasmChecksFixedPrecision(t *testing.T) {
	var cases []agreementCase
	fixed := func(fn string, scale, precision uint8, mode ir.RoundingMode, a, b int64, want string) {
		cases = append(cases, agreementCase{fn, []eval.Value{eval.FixedVal(a, scale, precision, mode), eval.FixedVal(b, scale, precision, mode)}, want})
	}
	const max18 = 999999999999999999
	fixed("add4", 0, 4, ir.RoundTrunc, 9998, 1, `"9999"`)
	fixed("add4", 0, 4, ir.RoundTrunc, 9999, 1, "F5-ARITH-OVERFLOW")
	fixed("add4", 0, 4, ir.RoundTrunc, -9999, -1, "F5-ARITH-OVERFLOW")
	fixed("sub4", 0, 4, ir.RoundTrunc, -9998, 1, `"-9999"`)
	fixed("sub4", 0, 4, ir.RoundTrunc, -9999, 1, "F5-ARITH-OVERFLOW")
	fixed("sub4", 0, 4, ir.RoundTrunc, 9999, -1, "F5-ARITH-OVERFLOW")
	fixed("add18", 3, 18, ir.RoundFloor, max18-1, 1, `"999999999999999999"`)
	fixed("add18", 3, 18, ir.RoundFloor, max18, 1, "F5-ARITH-OVERFLOW")
	fixed("add18", 3, 18, ir.RoundFloor, -max18, -max18, "F5-ARITH-OVERFLOW")
	checkAgreement(t, `
export pure fn add4(a: Fixed<0, 4, trunc>, b: Fixed<0, 4, trunc>) -> Fixed<0, 4, trunc>
  a + b
end
export pure fn sub4(a: Fixed<0, 4, trunc>, b: Fixed<0, 4, trunc>) -> Fixed<0, 4, trunc>
  a - b
end
export pure fn add18(a: Fixed<3, 18, floor>, b: Fixed<3, 18, floor>) -> Fixed<3, 18, floor>
  a + b
end
`, withWasm, cases)
}

func TestWasmReportsFloatDivisionByZero(t *testing.T) {
	var cases []agreementCase
	for _, a := range []float64{1, -1, 0} {
		for _, b := range []float64{0, math.Copysign(0, -1)} {
			cases = append(cases, agreementCase{"div", []eval.Value{eval.Float64Val(a, ir.Float64Policy{}), eval.Float64Val(b, ir.Float64Policy{})}, "F5-DIV-ZERO"})
		}
	}
	cases = append(cases,
		agreementCase{"div", []eval.Value{eval.Float64Val(1, ir.Float64Policy{}), eval.Float64Val(-4, ir.Float64Policy{})}, "-0.25"},
		agreementCase{"div", []eval.Value{eval.Float64Val(1e300, ir.Float64Policy{}), eval.Float64Val(1e-300, ir.Float64Policy{})}, "F5-FLOAT"})
	checkAgreement(t, `
export pure fn div(a: Float64, b: Float64) -> Float64
  a / b
end
`, []TargetKind{TargetEval, TargetGo, TargetPython, TargetJS, TargetWasm}, cases)
}

// A Unit value takes no space, but working it out can still trap.
func TestWasmEvaluatesUnitValues(t *testing.T) {
	const functions = `
export record R
  n: UInt8
  u: Unit
end
export pure fn check(a: UInt8) -> Unit
  let b: UInt8 = 1u8 / a
  ()
end
export pure fn bind(a: UInt8) -> Unit
  let u: Unit = check(a)
  u
end
export pure fn assign(a: UInt8) -> Bool
  let mut u: Unit = ()
  u = check(a)
  u == ()
end
export pure fn equal(a: UInt8) -> Bool
  check(1u8) == check(a)
end
export pure fn differ(a: UInt8) -> Bool
  check(a) != ()
end
export pure fn fold_acc(a: UInt8) -> Unit
  let xs: Seq<UInt8, 0, 2> = [1u8, a]
  fold xs init () max_steps 2 |acc, x, i|
    if x == 0u8 then check(x) else acc end
  end
end
export pure fn fold_item(a: UInt8) -> UInt8
  let xs: Seq<Unit, 0, 2> = [(), check(a)]
  fold xs init 0u8 max_steps 2 |acc, x, i|
    let y: Unit = x
    if y == x then acc + 1u8 else acc end
  end
end
export pure fn fold_break_unit(a: UInt8) -> Unit
  let xs: Seq<UInt8, 0, 2> = [1u8]
  fold xs init () max_steps 2 |acc, x, i|
    fold_break(check(a))
  end
end
export pure fn fold_continue_unit(a: UInt8) -> Unit
  let xs: Seq<UInt8, 0, 2> = [1u8]
  fold xs init () max_steps 2 |acc, x, i|
    if x == 1u8 then fold_continue(check(a)) else fold_break(()) end
  end
end
export pure fn repeat_break(a: UInt8) -> Unit
  repeat max_iters 3 with i: UInt8 = 0u8 do
    if i >= 1u8 then
      break check(a)
    end
    continue(i + 1u8)
  end
end
export pure fn repeat_continue(a: UInt8) -> UInt8
  repeat max_iters 3 with i: UInt8 = 0u8, u: Unit = () do
    if i >= 1u8 then
      break i
    end
    continue(i + 1u8, check(a))
  end
end
export pure fn update(a: UInt8) -> R
  let r: R = R { n: 4u8, u: () }
  R { ..r, u: check(a) }
end
export pure fn push(a: UInt8) -> UInt64
  let xs: Seq<Unit, 0, 2> = [()]
  let r: Result<Seq<Unit, 0, 2>, Unit> = xs.append(check(a))
  match r
    Ok(ys) -> ys.len()
    Err(_) -> 0u64
  end
end
export pure fn fallback(a: UInt8) -> Unit
  let o: Option<Unit> = Some(())
  unwrap_or(o, check(a))
end
export pure fn pattern(a: UInt8) -> UInt8
  let o: Option<Unit> = if a == 7u8 then None else Some(check(a)) end
  match o
    Some(()) -> 1u8
    _ -> 2u8
  end
end
`
	zero, one := eval.UIntValWithKind(0, ir.TypeUInt8), eval.UIntValWithKind(1, ir.TypeUInt8)
	var cases []agreementCase
	want := map[string]string{
		"bind": `"unit"`, "assign": "true", "equal": "true", "differ": "false", "fold_acc": `"unit"`, "fold_item": `"2"`, "fold_break_unit": `"unit"`,
		"fold_continue_unit": `"unit"`, "repeat_break": `"unit"`, "repeat_continue": `"1"`, "update": `"4"`, "push": `"2"`, "fallback": `"unit"`, "pattern": `"1"`,
	}
	for _, fn := range slices.Sorted(maps.Keys(want)) {
		cases = append(cases, agreementCase{fn, []eval.Value{one}, want[fn]}, agreementCase{fn, []eval.Value{zero}, "F5-DIV-ZERO"})
	}
	checkAgreement(t, functions, withWasm, cases)
}

// Fields run in the order they are written, not the order they are declared.
func TestWasmRunsRecordFieldsInWrittenOrder(t *testing.T) {
	n := func(n uint64) eval.Value { return eval.UIntValWithKind(n, ir.TypeUInt8) }
	checkAgreement(t, `
export record R
  a: UInt8
  u: Unit
  b: UInt8
end
export pure fn check(a: UInt8) -> Unit
  let b: UInt8 = 1u8 / a
  ()
end
export pure fn written(a: UInt8) -> R
  R { b: 1u8 / a, u: (), a: a - 1u8 }
end
export pure fn declared(a: UInt8) -> R
  R { a: a - 1u8, u: (), b: 1u8 / a }
end
export pure fn unit_first(a: UInt8) -> R
  R { u: check(a), b: 7u8, a: a - 1u8 }
end
export pure fn unit_last(a: UInt8) -> R
  R { b: 7u8, a: a - 1u8, u: check(a) }
end
export pure fn update(a: UInt8) -> R
  let r: R = R { a: 8u8, u: (), b: 9u8 }
  R { ..r, b: 1u8 / a, a: a - 1u8 }
end
export pure fn update_unit(a: UInt8) -> R
  let r: R = R { a: 8u8, u: (), b: 9u8 }
  R { ..r, u: check(a), a: a - 1u8 }
end
export pure fn update_base(a: UInt8) -> R
  R { ..written(a), a: a - 1u8 }
end
export pure fn leave(a: UInt8) -> UInt8
  let r: R = R { b: do
    if a == 0u8 then
      return 42u8
    end
    a
  end, u: (), a: a - 1u8 }
  r.a * 10u8 + r.b
end
`, withWasm, []agreementCase{
		{"written", []eval.Value{n(0)}, "F5-DIV-ZERO"},
		{"written", []eval.Value{n(1)}, `"1"`},
		{"declared", []eval.Value{n(0)}, "F5-ARITH-OVERFLOW"},
		{"unit_first", []eval.Value{n(0)}, "F5-DIV-ZERO"},
		{"unit_first", []eval.Value{n(3)}, `"2"`},
		{"unit_last", []eval.Value{n(0)}, "F5-ARITH-OVERFLOW"},
		{"update", []eval.Value{n(0)}, "F5-DIV-ZERO"},
		{"update", []eval.Value{n(1)}, `"1"`},
		{"update_unit", []eval.Value{n(0)}, "F5-DIV-ZERO"},
		{"update_unit", []eval.Value{n(3)}, `"9"`},
		{"update_base", []eval.Value{n(0)}, "F5-DIV-ZERO"},
		{"leave", []eval.Value{n(0)}, `"42"`},
		{"leave", []eval.Value{n(3)}, `"23"`},
	})
}
