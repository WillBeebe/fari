package harness

import (
	"math"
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
