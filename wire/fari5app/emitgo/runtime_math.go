package emitgo

import (
	"fmt"
	"strings"
)

type signedWidthSpec struct {
	key  string // "i8", "i16", "i32", "i64"
	suf  string // "I8", "I16", "I32", "I64"
	goT  string // "int8", "int16", "int32", "int64"
	minE string
	maxE string
}

var smallSignedSpecs = []signedWidthSpec{
	{key: "i8", suf: "I8", goT: "int8", minE: "-128", maxE: "127"},
	{key: "i16", suf: "I16", goT: "int16", minE: "-32768", maxE: "32767"},
	{key: "i32", suf: "I32", goT: "int32", minE: "-2147483648", maxE: "2147483647"},
}

type uintWidthSpec struct {
	key  string // "u8", "u16", "u32"
	suf  string // "U8", "U16", "U32"
	goT  string // "uint8", "uint16", "uint32"
	maxE string
}

var smallUIntSpecs = []uintWidthSpec{
	{key: "u8", suf: "U8", goT: "uint8", maxE: "255"},
	{key: "u16", suf: "U16", goT: "uint16", maxE: "65535"},
	{key: "u32", suf: "U32", goT: "uint32", maxE: "4294967295"},
}

func (e *emitter) appendSpecializedMathHelpers(b *strings.Builder) {
	// Shifts (no string op dispatch).
	if e.helpers["math_shl"] {
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(b, `func f5Shl[T ~int8 | ~int16 | ~int32 | ~int64 | ~uint8 | ~uint16 | ~uint32 | ~uint64](v T, sh int64, bw int) T {
	if sh < 0 || sh >= int64(bw) {
		panic(F5TrapError{Code: "F5-BOUND", Message: %s.Sprintf("shift %%d out of range [0, %%d)", sh, bw)})
	}
	return v << uint(sh)
}

`, f5fmt)
	}
	if e.helpers["math_shr"] {
		f5fmt := e.useImport("f5fmt", "fmt")
		fmt.Fprintf(b, `func f5Shr[T ~int8 | ~int16 | ~int32 | ~int64 | ~uint8 | ~uint16 | ~uint32 | ~uint64](v T, sh int64, bw int) T {
	if sh < 0 || sh >= int64(bw) {
		panic(F5TrapError{Code: "F5-BOUND", Message: %s.Sprintf("shift %%d out of range [0, %%d)", sh, bw)})
	}
	return v >> uint(sh)
}

`, f5fmt)
	}

	// 64-bit signed checked & saturating helpers.
	if e.helpers["math_add_i64"] {
		b.WriteString(`func f5AddI64(a, b int64) int64 {
	s := a + b
	if ((s ^ a) & (s ^ b)) < 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer add overflow"})
	}
	return s
}

`)
	}
	if e.helpers["math_add_i64_sat"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5AddI64Sat(a, b int64) int64 {
	s := a + b
	if ((s ^ a) & (s ^ b)) < 0 {
		if a > 0 {
			return %s.MaxInt64
		}
		return %s.MinInt64
	}
	return s
}

`, f5math, f5math)
	}
	if e.helpers["math_sub_i64"] {
		b.WriteString(`func f5SubI64(a, b int64) int64 {
	s := a - b
	if ((a ^ b) & (a ^ s)) < 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer sub overflow"})
	}
	return s
}

`)
	}
	if e.helpers["math_sub_i64_sat"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5SubI64Sat(a, b int64) int64 {
	s := a - b
	if ((a ^ b) & (a ^ s)) < 0 {
		if a >= 0 {
			return %s.MaxInt64
		}
		return %s.MinInt64
	}
	return s
}

`, f5math, f5math)
	}
	if e.helpers["math_mul_i64"] {
		e.appendMulI64(b, false)
	}
	if e.helpers["math_mul_i64_sat"] {
		e.appendMulI64(b, true)
	}
	if e.helpers["math_div_i64"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5DivI64(a, b int64) int64 {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
	}
	if a == %s.MinInt64 && b == -1 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer div overflow"})
	}
	return a / b
}

`, f5math)
	}
	if e.helpers["math_div_i64_sat"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5DivI64Sat(a, b int64) int64 {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
	}
	if a == %s.MinInt64 && b == -1 {
		return %s.MaxInt64
	}
	return a / b
}

`, f5math, f5math)
	}
	if e.helpers["math_mod_i64"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5ModI64(a, b int64) int64 {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
	}
	if a == %s.MinInt64 && b == -1 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer mod overflow"})
	}
	return a %% b
}

`, f5math)
	}
	if e.helpers["math_mod_i64_sat"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5ModI64Sat(a, b int64) int64 {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
	}
	if a == %s.MinInt64 && b == -1 {
		return 0
	}
	return a %% b
}

`, f5math)
	}
	if e.helpers["math_neg_i64"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5NegI64(v int64) int64 {
	if v == %s.MinInt64 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed negation overflow"})
	}
	return -v
}

`, f5math)
	}
	if e.helpers["math_abs_i64"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5AbsI64(v int64) int64 {
	if v < 0 {
		if v == %s.MinInt64 {
			panic(F5TrapError{Code: "F5-BOUND", Message: "signed negation overflow"})
		}
		return -v
	}
	return v
}

`, f5math)
	}

	// Sub-64-bit signed checked & saturating helpers (concrete typed per width).
	for _, w := range smallSignedSpecs {
		for _, op := range []struct {
			name, sym, title string
		}{
			{"add", "+", "Add"},
			{"sub", "-", "Sub"},
			{"mul", "*", "Mul"},
		} {
			if e.helpers["math_"+op.name+"_"+w.key] {
				fmt.Fprintf(b, `func f5%s%s(a, b %s) %s {
	r := int64(a) %s int64(b)
	if r < %s || r > %s {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer %s overflow"})
	}
	return %s(r)
}

`, op.title, w.suf, w.goT, w.goT, op.sym, w.minE, w.maxE, op.name, w.goT)
			}
			if e.helpers["math_"+op.name+"_"+w.key+"_sat"] {
				fmt.Fprintf(b, `func f5%s%sSat(a, b %s) %s {
	r := int64(a) %s int64(b)
	if r > %s {
		return %s
	}
	if r < %s {
		return %s
	}
	return %s(r)
}

`, op.title, w.suf, w.goT, w.goT, op.sym, w.maxE, w.maxE, w.minE, w.minE, w.goT)
			}
		}
		if e.helpers["math_div_"+w.key] {
			fmt.Fprintf(b, `func f5Div%s(a, b %s) %s {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
	}
	if int64(a) == %s && b == -1 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer div overflow"})
	}
	return a / b
}

`, w.suf, w.goT, w.goT, w.minE)
		}
		if e.helpers["math_div_"+w.key+"_sat"] {
			fmt.Fprintf(b, `func f5Div%sSat(a, b %s) %s {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
	}
	if int64(a) == %s && b == -1 {
		return %s
	}
	return a / b
}

`, w.suf, w.goT, w.goT, w.minE, w.maxE)
		}
		if e.helpers["math_mod_"+w.key] {
			fmt.Fprintf(b, `func f5Mod%s(a, b %s) %s {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
	}
	if int64(a) == %s && b == -1 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer mod overflow"})
	}
	return a %% b
}

`, w.suf, w.goT, w.goT, w.minE)
		}
		if e.helpers["math_mod_"+w.key+"_sat"] {
			fmt.Fprintf(b, `func f5Mod%sSat(a, b %s) %s {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
	}
	if int64(a) == %s && b == -1 {
		return 0
	}
	return a %% b
}

`, w.suf, w.goT, w.goT, w.minE)
		}
		if e.helpers["math_neg_"+w.key] {
			fmt.Fprintf(b, `func f5Neg%s(v %s) %s {
	if int64(v) == %s {
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed negation overflow"})
	}
	return -v
}

`, w.suf, w.goT, w.goT, w.minE)
		}
		if e.helpers["math_abs_"+w.key] {
			fmt.Fprintf(b, `func f5Abs%s(v %s) %s {
	if v < 0 {
		if int64(v) == %s {
			panic(F5TrapError{Code: "F5-BOUND", Message: "signed negation overflow"})
		}
		return -v
	}
	return v
}

`, w.suf, w.goT, w.goT, w.minE)
		}
	}

	// 64-bit unsigned checked & saturating helpers.
	if e.helpers["math_add_u64"] {
		b.WriteString(`func f5AddU64(a, b uint64) uint64 {
	s := a + b
	if s < a {
		panic(F5TrapError{Code: "F5-BOUND", Message: "unsigned integer add overflow"})
	}
	return s
}

`)
	}
	if e.helpers["math_add_u64_sat"] {
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5AddU64Sat(a, b uint64) uint64 {
	s := a + b
	if s < a {
		return %s.MaxUint64
	}
	return s
}

`, f5math)
	}
	if e.helpers["math_sub_u64"] {
		b.WriteString(`func f5SubU64(a, b uint64) uint64 {
	if a < b {
		panic(F5TrapError{Code: "F5-BOUND", Message: "unsigned integer sub overflow"})
	}
	return a - b
}

`)
	}
	if e.helpers["math_sub_u64_sat"] {
		b.WriteString(`func f5SubU64Sat(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

`)
	}
	if e.helpers["math_mul_u64"] {
		f5bits := e.useImport("f5bits", "math/bits")
		fmt.Fprintf(b, `func f5MulU64(a, b uint64) uint64 {
	hi, lo := %s.Mul64(a, b)
	if hi != 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "unsigned integer mul overflow"})
	}
	return lo
}

`, f5bits)
	}
	if e.helpers["math_mul_u64_sat"] {
		f5bits := e.useImport("f5bits", "math/bits")
		f5math := e.useImport("f5math", "math")
		fmt.Fprintf(b, `func f5MulU64Sat(a, b uint64) uint64 {
	hi, lo := %s.Mul64(a, b)
	if hi != 0 {
		return %s.MaxUint64
	}
	return lo
}

`, f5bits, f5math)
	}
	if e.helpers["math_div_u64"] {
		b.WriteString(`func f5DivU64(a, b uint64) uint64 {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
	}
	return a / b
}

`)
	}
	if e.helpers["math_mod_u64"] {
		b.WriteString(`func f5ModU64(a, b uint64) uint64 {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
	}
	return a % b
}

`)
	}

	// Sub-64-bit unsigned checked & saturating helpers (concrete typed per width).
	for _, w := range smallUIntSpecs {
		if e.helpers["math_add_"+w.key] {
			fmt.Fprintf(b, `func f5Add%s(a, b %s) %s {
	r := uint64(a) + uint64(b)
	if r > %s {
		panic(F5TrapError{Code: "F5-BOUND", Message: "unsigned integer add overflow"})
	}
	return %s(r)
}

`, w.suf, w.goT, w.goT, w.maxE, w.goT)
		}
		if e.helpers["math_add_"+w.key+"_sat"] {
			fmt.Fprintf(b, `func f5Add%sSat(a, b %s) %s {
	r := uint64(a) + uint64(b)
	if r > %s {
		return %s
	}
	return %s(r)
}

`, w.suf, w.goT, w.goT, w.maxE, w.maxE, w.goT)
		}
		if e.helpers["math_sub_"+w.key] {
			fmt.Fprintf(b, `func f5Sub%s(a, b %s) %s {
	if a < b {
		panic(F5TrapError{Code: "F5-BOUND", Message: "unsigned integer sub overflow"})
	}
	return a - b
}

`, w.suf, w.goT, w.goT)
		}
		if e.helpers["math_sub_"+w.key+"_sat"] {
			fmt.Fprintf(b, `func f5Sub%sSat(a, b %s) %s {
	if a < b {
		return 0
	}
	return a - b
}

`, w.suf, w.goT, w.goT)
		}
		if e.helpers["math_mul_"+w.key] {
			fmt.Fprintf(b, `func f5Mul%s(a, b %s) %s {
	r := uint64(a) * uint64(b)
	if r > %s {
		panic(F5TrapError{Code: "F5-BOUND", Message: "unsigned integer mul overflow"})
	}
	return %s(r)
}

`, w.suf, w.goT, w.goT, w.maxE, w.goT)
		}
		if e.helpers["math_mul_"+w.key+"_sat"] {
			fmt.Fprintf(b, `func f5Mul%sSat(a, b %s) %s {
	r := uint64(a) * uint64(b)
	if r > %s {
		return %s
	}
	return %s(r)
}

`, w.suf, w.goT, w.goT, w.maxE, w.maxE, w.goT)
		}
		if e.helpers["math_div_"+w.key] {
			fmt.Fprintf(b, `func f5Div%s(a, b %s) %s {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
	}
	return a / b
}

`, w.suf, w.goT, w.goT)
		}
		if e.helpers["math_mod_"+w.key] {
			fmt.Fprintf(b, `func f5Mod%s(a, b %s) %s {
	if b == 0 {
		panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
	}
	return a %% b
}

`, w.suf, w.goT, w.goT)
		}
	}
}

func (e *emitter) appendMulI64(b *strings.Builder, sat bool) {
	f5math := e.useImport("f5math", "math")
	f5bits := e.useImport("f5bits", "math/bits")
	name := "f5MulI64"
	minNegOverflow := `panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer mul overflow"})`
	genOverflow := `panic(F5TrapError{Code: "F5-BOUND", Message: "signed integer mul overflow"})`
	if sat {
		name = "f5MulI64Sat"
		minNegOverflow = "return " + f5math + ".MaxInt64"
		genOverflow = "if neg {\n\t\t\treturn " + f5math + ".MinInt64\n\t\t}\n\t\treturn " + f5math + ".MaxInt64"
	}
	fmt.Fprintf(b, `func %s(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if (a == %s.MinInt64 && b == -1) || (b == %s.MinInt64 && a == -1) {
		%s
	}
	au := uint64(a)
	if a < 0 {
		au = uint64(-(a + 1)) + 1
	}
	bu := uint64(b)
	if b < 0 {
		bu = uint64(-(b + 1)) + 1
	}
	hi, lo := %s.Mul64(au, bu)
	neg := (a < 0) != (b < 0)
	if hi != 0 || (!neg && lo > uint64(%s.MaxInt64)) || (neg && lo > uint64(%s.MaxInt64)+1) {
		%s
	}
	if neg {
		return -int64(lo)
	}
	return int64(lo)
}

`, name, f5math, f5math, minNegOverflow, f5bits, f5math, f5math, genOverflow)
}
