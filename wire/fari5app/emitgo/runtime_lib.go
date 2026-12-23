package emitgo

import (
	"fmt"
	"sort"
	"strings"
)

func (e *emitter) buildRuntimeSection() string {
	var b strings.Builder

	// P2/P3 runtime may pull in p2p3types, option, result, time, etc., so emit P2/P3 runtime base first
	// when needed so its useHelper/useImport flags take effect before core helpers below.
	var p2p3RT string
	if e.needsP2P3Runtime || e.helpers["p2p3types"] {
		p2p3RT = e.buildP2P3RuntimeSection()
	}

	// These groups return Option values, so they need its type even when the program does not.
	for _, group := range []string{"str", "map", "queue", "pqueue", "arena"} {
		if e.helpers[group] {
			e.useHelper("option")
		}
	}
	if e.helpers["million8"] {
		e.useHelper("option")
		e.useHelper("result")
		e.useHelper("unit")
		e.useHelper("trap")
	}

	if e.helpers["trap"] || e.helpers["math"] || e.helpers["cast"] || e.helpers["fixed"] || e.helpers["time"] || len(e.prog.Functions) > 0 {
		f5fmt := e.useImport("f5fmt", "fmt")
		b.WriteString("type F5TrapError struct {\n\tCode    string\n\tMessage string\n}\n\n")
		fmt.Fprintf(&b, "func (e F5TrapError) Error() string { return %s.Sprintf(\"%%s: %%s\", e.Code, e.Message) }\n\n", f5fmt)
	}

	if e.helpers["unit"] {
		b.WriteString("type F5Unit struct{}\n\n")
	}

	if e.helpers["depth"] {
		f5fmt := e.useImport("f5fmt", "fmt")
		e.useHelper("trap")
		maxDepth := e.prog.Profile.MaxCallDepth
		if maxDepth == 0 {
			maxDepth = 64
		}
		fmt.Fprintf(&b, "const f5MaxCallDepth = %d\n\n", maxDepth)
		fmt.Fprintf(&b, "func f5AssertDepth(depth int) int {\n")
		fmt.Fprintf(&b, "\tnext := depth + 1\n")
		fmt.Fprintf(&b, "\tif next > f5MaxCallDepth {\n")
		fmt.Fprintf(&b, "\t\tpanic(F5TrapError{Code: \"F5-BOUND\", Message: %s.Sprintf(\"call depth %%d exceeds MaxCallDepth %%d\", next, f5MaxCallDepth)})\n", f5fmt)
		fmt.Fprintf(&b, "\t}\n\treturn next\n}\n\n")
	}

	if e.helpers["option"] {
		f5json := e.useImport("f5json", "encoding/json")
		b.WriteString("type F5Option[T any] struct {\n\tSome bool\n\tVal  T\n}\n\n")
		b.WriteString("func (o F5Option[T]) IsSome() bool { return o.Some }\n")
		b.WriteString("func (o F5Option[T]) UnwrapOr(def T) T { if o.Some { return o.Val }; return def }\n")
		fmt.Fprintf(&b, "func (o F5Option[T]) MarshalJSON() ([]byte, error) {\n")
		fmt.Fprintf(&b, "\tif !o.Some { return []byte(`{\"some\":false}`), nil }\n")
		fmt.Fprintf(&b, "\treturn %s.Marshal(struct{ Some bool `json:\"some\"`; Val T `json:\"val\"` }{Some: true, Val: o.Val})\n}\n\n", f5json)
		fmt.Fprintf(&b, "func (o *F5Option[T]) UnmarshalJSON(data []byte) error {\n")
		fmt.Fprintf(&b, "\tvar raw struct{ Some bool `json:\"some\"`; Val T `json:\"val\"` }\n")
		fmt.Fprintf(&b, "\tif err := %s.Unmarshal(data, &raw); err != nil { return err }\n", f5json)
		b.WriteString("\t*o = F5Option[T]{Some: raw.Some, Val: raw.Val}\n\treturn nil\n}\n\n")
	}

	if e.helpers["result"] {
		f5json := e.useImport("f5json", "encoding/json")
		b.WriteString("type F5Result[T any, E any] struct {\n\tOk  bool `json:\"ok\"`\n\tVal T    `json:\"val,omitempty\"`\n\tErr E    `json:\"err,omitempty\"`\n}\n\n")
		fmt.Fprintf(&b, "func (r F5Result[T, E]) MarshalJSON() ([]byte, error) {\n")
		fmt.Fprintf(&b, "\tif r.Ok { return %s.Marshal(struct{ Ok bool `json:\"ok\"`; Val T `json:\"val\"` }{Ok: true, Val: r.Val}) }\n", f5json)
		fmt.Fprintf(&b, "\treturn %s.Marshal(struct{ Ok bool `json:\"ok\"`; Err E `json:\"err\"` }{Ok: false, Err: r.Err})\n}\n\n", f5json)
		fmt.Fprintf(&b, "func (r *F5Result[T, E]) UnmarshalJSON(data []byte) error {\n")
		fmt.Fprintf(&b, "\tvar raw struct{ Ok bool `json:\"ok\"`; Val T `json:\"val\"`; Err E `json:\"err\"` }\n")
		fmt.Fprintf(&b, "\tif err := %s.Unmarshal(data, &raw); err != nil { return err }\n", f5json)
		b.WriteString("\t*r = F5Result[T, E]{Ok: raw.Ok, Val: raw.Val, Err: raw.Err}\n\treturn nil\n}\n\n")
	}

	if e.helpers["seq"] || e.helpers["map"] || e.helpers["queue"] || e.helpers["pqueue"] {
		e.tupleArities[2] = true
	}
	if len(e.tupleArities) > 0 {
		arities := make([]int, 0, len(e.tupleArities))
		for n := range e.tupleArities {
			arities = append(arities, n)
		}
		sort.Ints(arities)
		f5json := e.useImport("f5json", "encoding/json")
		f5fmt := e.useImport("f5fmt", "fmt")
		for _, n := range arities {
			var tp, fields, arrElems []string
			for i := 0; i < n; i++ {
				tp = append(tp, fmt.Sprintf("T%d", i))
				fields = append(fields, fmt.Sprintf("\tF%d T%d\n", i, i))
				arrElems = append(arrElems, fmt.Sprintf("t.F%d", i))
			}
			tpDecl := "[" + strings.Join(tp, ", ") + " any]"
			tpUse := "[" + strings.Join(tp, ", ") + "]"
			fmt.Fprintf(&b, "type F5Tuple%d%s struct {\n%s}\n\n", n, tpDecl, strings.Join(fields, ""))
			fmt.Fprintf(&b, "func (t F5Tuple%d%s) MarshalJSON() ([]byte, error) {\n", n, tpUse)
			fmt.Fprintf(&b, "\treturn %s.Marshal([]any{%s})\n}\n\n", f5json, strings.Join(arrElems, ", "))
			fmt.Fprintf(&b, "func (t *F5Tuple%d%s) UnmarshalJSON(data []byte) error {\n", n, tpUse)
			fmt.Fprintf(&b, "\tvar raw []%s.RawMessage\n\tif err := %s.Unmarshal(data, &raw); err != nil { return err }\n", f5json, f5json)
			fmt.Fprintf(&b, "\tif len(raw) != %d { return %s.Errorf(\"expected %d-tuple array, got %%d\", len(raw)) }\n", n, f5fmt, n)
			for i := 0; i < n; i++ {
				fmt.Fprintf(&b, "\tif err := %s.Unmarshal(raw[%d], &t.F%d); err != nil { return err }\n", f5json, i, i)
			}
			b.WriteString("\treturn nil\n}\n\n")
		}
	}

	if e.helpers["math"] || e.helpers["fixed"] || e.helpers["time"] || e.helpers["cast"] {
		f5math := e.useImport("f5math", "math")
		f5bits := e.useImport("f5bits", "math/bits")
		f5fmt := e.useImport("f5fmt", "fmt")

		b.WriteString(`func f5CheckFloat64(v float64, nanPol, infPol string) float64 {
	if ` + f5math + `.IsNaN(v) {
		switch nanPol {
		case "canonical":
			return ` + f5math + `.Float64frombits(0x7ff8000000000000)
		case "allow":
			return v
		default:
			panic(F5TrapError{Code: "F5-FLOAT", Message: "NaN rejected by Float64Policy"})
		}
	}
	if ` + f5math + `.IsInf(v, 0) && infPol != "allow" {
		panic(F5TrapError{Code: "F5-FLOAT", Message: "Inf rejected by Float64Policy"})
	}
	return v
}

func f5SignedRange[T ~int8 | ~int16 | ~int32 | ~int64]() (int64, int64) {
	switch any(T(0)).(type) {
	case int8:
		return ` + f5math + `.MinInt8, ` + f5math + `.MaxInt8
	case int16:
		return ` + f5math + `.MinInt16, ` + f5math + `.MaxInt16
	case int32:
		return ` + f5math + `.MinInt32, ` + f5math + `.MaxInt32
	default:
		return ` + f5math + `.MinInt64, ` + f5math + `.MaxInt64
	}
}

func f5UIntMax[T ~uint8 | ~uint16 | ~uint32 | ~uint64]() uint64 {
	switch any(T(0)).(type) {
	case uint8:
		return ` + f5math + `.MaxUint8
	case uint16:
		return ` + f5math + `.MaxUint16
	case uint32:
		return ` + f5math + `.MaxUint32
	default:
		return ` + f5math + `.MaxUint64
	}
}

func f5SignedNeg[T ~int8 | ~int16 | ~int32 | ~int64](v T, pol string) T {
	minV, maxV := f5SignedRange[T]()
	if int64(v) == minV {
		if pol == "saturating" {
			return T(maxV)
		}
		panic(F5TrapError{Code: "F5-BOUND", Message: "signed negation overflow"})
	}
	return -v
}

func f5SignedAbs[T ~int8 | ~int16 | ~int32 | ~int64](v T, pol string) T {
	if v < 0 {
		return f5SignedNeg(v, pol)
	}
	return v
}

func f5ShiftOp[T ~int8 | ~int16 | ~int32 | ~int64 | ~uint8 | ~uint16 | ~uint32 | ~uint64](v T, sh int64, bw int, op string) T {
	if sh < 0 || sh >= int64(bw) {
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("shift %d out of range [0, %d)", sh, bw)})
	}
	if op == "shl" {
		return v << uint(sh)
	}
	return v >> uint(sh)
}

func f5SignedBinOp[T ~int8 | ~int16 | ~int32 | ~int64](op string, a, b T, pol string) T {
	minV, maxV := f5SignedRange[T]()
	ai, bi := int64(a), int64(b)
	var res int64
	overflow := false
	switch op {
	case "add":
		if (bi > 0 && ai > maxV-bi) || (bi < 0 && ai < minV-bi) {
			overflow = true
			if ai > 0 { res = maxV } else { res = minV }
		} else {
			res = ai + bi
		}
	case "sub":
		if (bi < 0 && ai > maxV+bi) || (bi > 0 && ai < minV+bi) {
			overflow = true
			if ai >= 0 { res = maxV } else { res = minV }
		} else {
			res = ai - bi
		}
	case "mul":
		if ai != 0 && bi != 0 {
			if ai == minV && bi == -1 || bi == minV && ai == -1 {
				overflow = true
				res = maxV
			} else {
				hi, lo := ` + f5bits + `.Mul64(uint64(absInt64(ai)), uint64(absInt64(bi)))
				neg := (ai < 0) != (bi < 0)
				if hi != 0 || (!neg && lo > uint64(maxV)) || (neg && lo > uint64(maxV)+1) {
					overflow = true
					if neg { res = minV } else { res = maxV }
				} else if neg {
					res = -int64(lo)
				} else {
					res = int64(lo)
				}
			}
		}
	case "div":
		if bi == 0 {
			panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
		}
		if ai == minV && bi == -1 {
			overflow = true
			res = maxV
		} else {
			res = ai / bi
		}
	case "mod":
		if bi == 0 {
			panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
		}
		if ai == minV && bi == -1 {
			overflow = true
			res = 0
		} else {
			res = ai % bi
		}
	}
	if overflow {
		if pol == "saturating" {
			return T(res)
		}
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("signed integer %s overflow", op)})
	}
	return T(res)
}

func absInt64(x int64) uint64 {
	if x < 0 {
		return uint64(-(x + 1)) + 1
	}
	return uint64(x)
}

func f5UIntBinOp[T ~uint8 | ~uint16 | ~uint32 | ~uint64](op string, a, b T, pol string) T {
	maxV := f5UIntMax[T]()
	au, bu := uint64(a), uint64(b)
	var res uint64
	overflow := false
	switch op {
	case "add":
		sum, c := ` + f5bits + `.Add64(au, bu, 0)
		if c != 0 || sum > maxV {
			overflow = true
			res = maxV
		} else {
			res = sum
		}
	case "sub":
		diff, br := ` + f5bits + `.Sub64(au, bu, 0)
		if br != 0 {
			overflow = true
			res = 0
		} else {
			res = diff
		}
	case "mul":
		hi, lo := ` + f5bits + `.Mul64(au, bu)
		if hi != 0 || lo > maxV {
			overflow = true
			res = maxV
		} else {
			res = lo
		}
	case "div":
		if bu == 0 {
			panic(F5TrapError{Code: "F5-BOUND", Message: "division by zero"})
		}
		res = au / bu
	case "mod":
		if bu == 0 {
			panic(F5TrapError{Code: "F5-BOUND", Message: "modulo by zero"})
		}
		res = au % bu
	}
	if overflow {
		if pol == "saturating" {
			return T(res)
		}
		panic(F5TrapError{Code: "F5-BOUND", Message: ` + f5fmt + `.Sprintf("unsigned integer %s overflow", op)})
	}
	return T(res)
}

`)
	}

	if e.helpers["cast"] {
		f5math := e.useImport("f5math", "math")
		f5fmt := e.useImport("f5fmt", "fmt")
		b.WriteString(`func f5RoundFloat(v float64, rnd string) float64 {
	switch rnd {
	case "half_even":
		return ` + f5math + `.RoundToEven(v)
	case "half_up":
		return ` + f5math + `.Round(v)
	case "floor":
		return ` + f5math + `.Floor(v)
	case "ceil":
		return ` + f5math + `.Ceil(v)
	default:
		return ` + f5math + `.Trunc(v)
	}
}

func f5CastSigned[From ~int8 | ~int16 | ~int32 | ~int64, To ~int8 | ~int16 | ~int32 | ~int64](v From, minV, maxV int64) (To, error) {
	if int64(v) < minV || int64(v) > maxV {
		return 0, ` + f5fmt + `.Errorf("signed cast overflow: %d not in [%d, %d]", v, minV, maxV)
	}
	return To(v), nil
}

func f5CastSignedToUInt[From ~int8 | ~int16 | ~int32 | ~int64, To ~uint8 | ~uint16 | ~uint32 | ~uint64](v From, maxV uint64) (To, error) {
	if v < 0 || uint64(v) > maxV {
		return 0, ` + f5fmt + `.Errorf("signed-to-unsigned cast overflow: %d", v)
	}
	return To(v), nil
}

func f5CastUIntToSigned[From ~uint8 | ~uint16 | ~uint32 | ~uint64, To ~int8 | ~int16 | ~int32 | ~int64](v From, minV, maxV int64) (To, error) {
	_ = minV
	if uint64(v) > uint64(maxV) {
		return 0, ` + f5fmt + `.Errorf("unsigned-to-signed cast overflow: %d > %d", v, maxV)
	}
	return To(v), nil
}

func f5CastUInt[From ~uint8 | ~uint16 | ~uint32 | ~uint64, To ~uint8 | ~uint16 | ~uint32 | ~uint64](v From, maxV uint64) (To, error) {
	if uint64(v) > maxV {
		return 0, ` + f5fmt + `.Errorf("unsigned cast overflow: %d > %d", v, maxV)
	}
	return To(v), nil
}

func f5FloatToInt64(v float64, minV, maxV int64, rnd string) (int64, error) {
	if ` + f5math + `.IsNaN(v) || ` + f5math + `.IsInf(v, 0) {
		return 0, ` + f5fmt + `.Errorf("cannot cast non-finite float %v to int", v)
	}
	r := f5RoundFloat(v, rnd)
	if r < float64(minV) || r >= 9223372036854775808.0 {
		return 0, ` + f5fmt + `.Errorf("float cast out of signed range: %v", v)
	}
	iv := int64(r)
	if iv < minV || iv > maxV {
		return 0, ` + f5fmt + `.Errorf("float cast out of bounds [%d, %d]: %v", minV, maxV, v)
	}
	return iv, nil
}

func f5FloatToUInt64(v float64, maxV uint64, rnd string) (uint64, error) {
	if ` + f5math + `.IsNaN(v) || ` + f5math + `.IsInf(v, 0) {
		return 0, ` + f5fmt + `.Errorf("cannot cast non-finite float %v to uint", v)
	}
	r := f5RoundFloat(v, rnd)
	if r < 0 || r >= 18446744073709551616.0 {
		return 0, ` + f5fmt + `.Errorf("float cast out of uint range: %v", v)
	}
	uv := uint64(r)
	if uv > maxV {
		return 0, ` + f5fmt + `.Errorf("float cast exceeds uint max %d: %v", maxV, v)
	}
	return uv, nil
}

`)
	}

	if e.helpers["fixed"] {
		f5big := e.useImport("f5big", "math/big")
		f5math := e.useImport("f5math", "math")
		f5fmt := e.useImport("f5fmt", "fmt")
		f5json := e.useImport("f5json", "encoding/json")
		f5str := e.useImport("f5strings", "strings")
		b.WriteString(`type F5Fixed int64

func f5Pow10Big(exp uint8) *` + f5big + `.Int {
	return new(` + f5big + `.Int).Exp(` + f5big + `.NewInt(10), ` + f5big + `.NewInt(int64(exp)), nil)
}

func f5FixedFitsPrecision(v int64, prec uint8) bool {
	if prec == 0 {
		return true
	}
	lim := f5Pow10Big(prec)
	av := new(` + f5big + `.Int).Abs(` + f5big + `.NewInt(v))
	return av.Cmp(lim) < 0
}

func f5FixedBounds(prec uint8) (*` + f5big + `.Int, *` + f5big + `.Int) {
	minB := ` + f5big + `.NewInt(` + f5math + `.MinInt64)
	maxB := ` + f5big + `.NewInt(` + f5math + `.MaxInt64)
	if prec > 0 {
		lim := new(` + f5big + `.Int).Sub(f5Pow10Big(prec), ` + f5big + `.NewInt(1))
		if lim.Cmp(maxB) < 0 { maxB = lim }
		nlim := new(` + f5big + `.Int).Neg(lim)
		if nlim.Cmp(minB) > 0 { minB = nlim }
	}
	return minB, maxB
}

func f5DivRoundBig(num, den *` + f5big + `.Int, rnd string) (*` + f5big + `.Int, error) {
	if den.Sign() == 0 {
		return nil, ` + f5fmt + `.Errorf("fixed division by zero")
	}
	n := new(` + f5big + `.Int).Set(num)
	d := new(` + f5big + `.Int).Set(den)
	if d.Sign() < 0 {
		n.Neg(n)
		d.Neg(d)
	}
	q, r := new(` + f5big + `.Int).QuoRem(n, d, new(` + f5big + `.Int))
	if r.Sign() == 0 {
		return q, nil
	}
	abs2R := new(` + f5big + `.Int).Lsh(new(` + f5big + `.Int).Abs(r), 1)
	cmpHalf := abs2R.Cmp(d)
	switch rnd {
	case "floor":
		if n.Sign() < 0 { q.Sub(q, ` + f5big + `.NewInt(1)) }
	case "ceil":
		if n.Sign() > 0 { q.Add(q, ` + f5big + `.NewInt(1)) }
	case "half_up":
		if cmpHalf >= 0 {
			if n.Sign() < 0 { q.Sub(q, ` + f5big + `.NewInt(1)) } else { q.Add(q, ` + f5big + `.NewInt(1)) }
		}
	case "half_even":
		if cmpHalf > 0 || (cmpHalf == 0 && q.Bit(0) == 1) {
			if n.Sign() < 0 { q.Sub(q, ` + f5big + `.NewInt(1)) } else { q.Add(q, ` + f5big + `.NewInt(1)) }
		}
	}
	return q, nil
}

func f5FixedClampOrTrap(res *` + f5big + `.Int, prec uint8, pol string) int64 {
	minB, maxB := f5FixedBounds(prec)
	if res.Cmp(maxB) > 0 {
		if pol == "saturating" { return maxB.Int64() }
		panic(F5TrapError{Code: "F5-BOUND", Message: "fixed overflow"})
	}
	if res.Cmp(minB) < 0 {
		if pol == "saturating" { return minB.Int64() }
		panic(F5TrapError{Code: "F5-BOUND", Message: "fixed underflow"})
	}
	return res.Int64()
}

func f5FixedBinOp(op string, a, b int64, scale, prec uint8, rnd, pol string) int64 {
	ba, bb := ` + f5big + `.NewInt(a), ` + f5big + `.NewInt(b)
	p10 := f5Pow10Big(scale)
	var out *` + f5big + `.Int
	switch op {
	case "add":
		out = new(` + f5big + `.Int).Add(ba, bb)
	case "sub":
		out = new(` + f5big + `.Int).Sub(ba, bb)
	case "mul":
		prod := new(` + f5big + `.Int).Mul(ba, bb)
		q, err := f5DivRoundBig(prod, p10, rnd)
		if err != nil { panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()}) }
		out = q
	case "div":
		if b == 0 { panic(F5TrapError{Code: "F5-BOUND", Message: "fixed division by zero"}) }
		num := new(` + f5big + `.Int).Mul(ba, p10)
		q, err := f5DivRoundBig(num, bb, rnd)
		if err != nil { panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()}) }
		out = q
	case "mod":
		if b == 0 { panic(F5TrapError{Code: "F5-BOUND", Message: "fixed modulo by zero"}) }
		out = new(` + f5big + `.Int).Rem(ba, bb)
	default:
		out = ` + f5big + `.NewInt(0)
	}
	return f5FixedClampOrTrap(out, prec, pol)
}

func f5FixedToFixed(v int64, fromS, toS, prec uint8, rnd string) (F5Fixed, error) {
	bv := ` + f5big + `.NewInt(v)
	var res *` + f5big + `.Int
	if toS >= fromS {
		res = new(` + f5big + `.Int).Mul(bv, f5Pow10Big(toS-fromS))
	} else {
		var err error
		res, err = f5DivRoundBig(bv, f5Pow10Big(fromS-toS), rnd)
		if err != nil { return 0, err }
	}
	minB, maxB := f5FixedBounds(prec)
	if res.Cmp(minB) < 0 || res.Cmp(maxB) > 0 {
		return 0, ` + f5fmt + `.Errorf("fixed cast overflow")
	}
	return F5Fixed(res.Int64()), nil
}

func f5FixedToInt64(v int64, scale uint8, minV, maxV int64, rnd string) (int64, error) {
	q, err := f5DivRoundBig(` + f5big + `.NewInt(v), f5Pow10Big(scale), rnd)
	if err != nil { return 0, err }
	if !q.IsInt64() { return 0, ` + f5fmt + `.Errorf("fixed to int overflow") }
	iv := q.Int64()
	if iv < minV || iv > maxV { return 0, ` + f5fmt + `.Errorf("fixed to int out of range") }
	return iv, nil
}

func f5FixedToUInt64(v int64, scale uint8, maxV uint64, rnd string) (uint64, error) {
	q, err := f5DivRoundBig(` + f5big + `.NewInt(v), f5Pow10Big(scale), rnd)
	if err != nil { return 0, err }
	if q.Sign() < 0 || !q.IsUint64() { return 0, ` + f5fmt + `.Errorf("fixed to uint out of range") }
	uv := q.Uint64()
	if uv > maxV { return 0, ` + f5fmt + `.Errorf("fixed to uint exceeds max") }
	return uv, nil
}

func f5Int64ToFixed(v int64, scale, prec uint8) (F5Fixed, error) {
	res := new(` + f5big + `.Int).Mul(` + f5big + `.NewInt(v), f5Pow10Big(scale))
	minB, maxB := f5FixedBounds(prec)
	if res.Cmp(minB) < 0 || res.Cmp(maxB) > 0 { return 0, ` + f5fmt + `.Errorf("int to fixed overflow") }
	return F5Fixed(res.Int64()), nil
}

func f5UInt64ToFixed(v uint64, scale, prec uint8) (F5Fixed, error) {
	res := new(` + f5big + `.Int).SetUint64(v)
	res.Mul(res, f5Pow10Big(scale))
	minB, maxB := f5FixedBounds(prec)
	if res.Cmp(minB) < 0 || res.Cmp(maxB) > 0 { return 0, ` + f5fmt + `.Errorf("uint to fixed overflow") }
	return F5Fixed(res.Int64()), nil
}

func f5FixedToFloat64(v int64, scale uint8) float64 {
	return float64(v) / ` + f5math + `.Pow10(int(scale))
}

func f5Float64ToFixed(v float64, scale, prec uint8, rnd string) (F5Fixed, error) {
	if ` + f5math + `.IsNaN(v) || ` + f5math + `.IsInf(v, 0) {
		return 0, ` + f5fmt + `.Errorf("non-finite float to fixed")
	}
	scaled := v * ` + f5math + `.Pow10(int(scale))
	var r float64
	switch rnd {
	case "half_even": r = ` + f5math + `.RoundToEven(scaled)
	case "half_up": r = ` + f5math + `.Round(scaled)
	case "floor": r = ` + f5math + `.Floor(scaled)
	case "ceil": r = ` + f5math + `.Ceil(scaled)
	default: r = ` + f5math + `.Trunc(scaled)
	}
	if r < float64(` + f5math + `.MinInt64) || r >= 9223372036854775808.0 {
		return 0, ` + f5fmt + `.Errorf("float to fixed overflow")
	}
	iv := int64(r)
	if !f5FixedFitsPrecision(iv, prec) {
		return 0, ` + f5fmt + `.Errorf("float to fixed precision exceeded")
	}
	return F5Fixed(iv), nil
}

func f5FormatFixed(v int64, scale uint8) string {
	if scale == 0 { return ` + f5fmt + `.Sprintf("%d", v) }
	neg := v < 0
	av := absInt64(v)
	p := f5Pow10Big(scale).Uint64()
	whole := av / p
	frac := av % p
	s := ` + f5fmt + `.Sprintf("%d.%0*d", whole, int(scale), frac)
	s = ` + f5str + `.TrimRight(s, "0")
	s = ` + f5str + `.TrimRight(s, ".")
	if neg && s != "0" { return "-" + s }
	return s
}

func (f F5Fixed) MarshalJSON() ([]byte, error) { return ` + f5json + `.Marshal(int64(f)) }
func (f *F5Fixed) UnmarshalJSON(data []byte) error {
	var v int64
	if err := ` + f5json + `.Unmarshal(data, &v); err != nil { return err }
	*f = F5Fixed(v)
	return nil
}

`)
	}

	if e.helpers["time"] {
		f5fmt := e.useImport("f5fmt", "fmt")
		f5math := e.useImport("f5math", "math")
		b.WriteString(`type F5Timestamp int64
type F5Duration int64

func f5UnitFactor(unit string) (int64, error) {
	switch unit {
	case "ns": return 1, nil
	case "us": return 1000, nil
	case "ms": return 1000000, nil
	case "s":  return 1000000000, nil
	default:   return 0, ` + f5fmt + `.Errorf("invalid time unit %q", unit)
	}
}

func f5ScaleTimeUnit(v int64, from, to string) (int64, error) {
	ff, err := f5UnitFactor(from)
	if err != nil { return 0, err }
	tf, err := f5UnitFactor(to)
	if err != nil { return 0, err }
	if ff == tf { return v, nil }
	if ff > tf {
		mult := ff / tf
		if v > ` + f5math + `.MaxInt64/mult || v < ` + f5math + `.MinInt64/mult {
			return 0, ` + f5fmt + `.Errorf("time unit scaling overflow")
		}
		return v * mult, nil
	}
	return v / (tf / ff), nil
}

func f5MustScaleTimeUnit(v int64, from, to string) int64 {
	res, err := f5ScaleTimeUnit(v, from, to)
	if err != nil { panic(F5TrapError{Code: "F5-BOUND", Message: err.Error()}) }
	return res
}

func f5ToUnixMillis(v int64, from string) int64 { return f5MustScaleTimeUnit(v, from, "ms") }
func f5FromUnixMillis(v int64, to string) int64 { return f5MustScaleTimeUnit(v, "ms", to) }

`)
	}

	if e.helpers["seq"] {
		f5slices := e.useImport("f5slices", "slices")
		b.WriteString(`// f5SeqSlice clamps past-the-end indices and reports false for an inverted range.
func f5SeqSlice[T any](s []T, start, end uint64) ([]T, bool) {
	if start > end { return nil, false }
	n := uint64(len(s))
	if start > n { start = n }
	if end > n { end = n }
	out := make([]T, end-start)
	copy(out, s[start:end])
	return out, true
}

func f5SeqAppend[T any](s []T, x T) []T {
	out := make([]T, len(s)+1)
	copy(out, s)
	out[len(s)] = x
	return out
}

func f5SeqConcat[T any](a, b []T) []T {
	out := make([]T, len(a)+len(b))
	copy(out, a)
	copy(out[len(a):], b)
	return out
}

func f5SeqReverse[T any](s []T) []T {
	out := ` + f5slices + `.Clone(s)
	if out == nil { out = make([]T, 0) }
	` + f5slices + `.Reverse(out)
	return out
}

func f5SeqDistinct[T any](s []T, eq func(T, T) bool) []T {
	out := make([]T, 0, len(s))
	for _, x := range s {
		seen := false
		for _, y := range out {
			if eq(x, y) { seen = true; break }
		}
		if !seen { out = append(out, x) }
	}
	return out
}

func f5SeqMap[A, B any](s []A, fn func(A) B) []B {
	out := make([]B, len(s))
	for i, x := range s { out[i] = fn(x) }
	return out
}

func f5SeqFilter[T any](s []T, pred func(T) bool) []T {
	out := make([]T, 0)
	for _, x := range s {
		if pred(x) { out = append(out, x) }
	}
	return out
}

func f5SeqPartition[T any](s []T, pred func(T) bool) F5Tuple2[[]T, []T] {
	trues := make([]T, 0)
	falses := make([]T, 0)
	for _, x := range s {
		if pred(x) { trues = append(trues, x) } else { falses = append(falses, x) }
	}
	return F5Tuple2[[]T, []T]{F0: trues, F1: falses}
}

func f5SeqZip[A, B any](a []A, b []B) []F5Tuple2[A, B] {
	n := len(a)
	if len(b) < n { n = len(b) }
	out := make([]F5Tuple2[A, B], n)
	for i := 0; i < n; i++ { out[i] = F5Tuple2[A, B]{F0: a[i], F1: b[i]} }
	return out
}

`)
	}

	if e.helpers["str"] {
		b.WriteString(`func f5StrScalarAt(s string, idx uint64) F5Option[uint32] {
	var i uint64
	for _, r := range s {
		if i == idx { return F5Option[uint32]{Some: true, Val: uint32(r)} }
		i++
	}
	return F5Option[uint32]{Some: false}
}

// The slice helpers clamp past-the-end indices and report false for an inverted range.
func f5StrByteSlice(s string, start, end uint64) (string, bool) {
	if start > end { return "", false }
	n := uint64(len(s))
	if start > n { start = n }
	if end > n { end = n }
	return s[start:end], true
}

func f5StrScalarSlice(s string, start, end uint64) (string, bool) {
	if start >= end { return "", start == end }
	var i uint64
	var outStart = -1
	var outEnd = len(s)
	for pos := range s {
		if i == start { outStart = pos }
		if i == end { outEnd = pos; break }
		i++
	}
	if outStart < 0 { return "", true }
	return s[outStart:outEnd], true
}

`)
	}

	if e.helpers["bytes"] {
		b.WriteString(`// f5BytesSlice clamps past-the-end indices and reports false for an inverted range.
func f5BytesSlice(s []byte, start, end uint64) ([]byte, bool) {
	if start > end { return nil, false }
	n := uint64(len(s))
	if start > n { start = n }
	if end > n { end = n }
	out := make([]byte, end-start)
	copy(out, s[start:end])
	return out, true
}

func f5BytesConcat(a, b []byte) []byte {
	out := make([]byte, len(a)+len(b))
	copy(out, a)
	copy(out[len(a):], b)
	return out
}

`)
	}

	if e.helpers["map"] {
		f5sort := e.useImport("f5sort", "sort")
		f5slices := e.useImport("f5slices", "slices")
		b.WriteString(`type F5MapEntry[K, V any] struct { Key K ` + "`json:\"key\"`" + `; Val V ` + "`json:\"val\"`" + ` }
type F5Map[K, V any] struct { Entries []F5MapEntry[K, V] ` + "`json:\"entries\"`" + ` }

func f5MapHas[K, V any](m F5Map[K, V], k K, cmp func(K, K) int) bool {
	idx := ` + f5sort + `.Search(len(m.Entries), func(i int) bool { return cmp(m.Entries[i].Key, k) >= 0 })
	return idx < len(m.Entries) && cmp(m.Entries[idx].Key, k) == 0
}

func f5MapGet[K, V any](m F5Map[K, V], k K, cmp func(K, K) int) F5Option[V] {
	idx := ` + f5sort + `.Search(len(m.Entries), func(i int) bool { return cmp(m.Entries[i].Key, k) >= 0 })
	if idx < len(m.Entries) && cmp(m.Entries[idx].Key, k) == 0 {
		return F5Option[V]{Some: true, Val: m.Entries[idx].Val}
	}
	return F5Option[V]{Some: false}
}

func f5MapPut[K, V any](m F5Map[K, V], k K, v V, cmp func(K, K) int) F5Map[K, V] {
	idx := ` + f5sort + `.Search(len(m.Entries), func(i int) bool { return cmp(m.Entries[i].Key, k) >= 0 })
	if idx < len(m.Entries) && cmp(m.Entries[idx].Key, k) == 0 {
		out := ` + f5slices + `.Clone(m.Entries)
		out[idx].Val = v
		return F5Map[K, V]{Entries: out}
	}
	out := make([]F5MapEntry[K, V], len(m.Entries)+1)
	copy(out[:idx], m.Entries[:idx])
	out[idx] = F5MapEntry[K, V]{Key: k, Val: v}
	copy(out[idx+1:], m.Entries[idx:])
	return F5Map[K, V]{Entries: out}
}

func f5MapDelete[K, V any](m F5Map[K, V], k K, cmp func(K, K) int) F5Map[K, V] {
	idx := ` + f5sort + `.Search(len(m.Entries), func(i int) bool { return cmp(m.Entries[i].Key, k) >= 0 })
	if idx >= len(m.Entries) || cmp(m.Entries[idx].Key, k) != 0 {
		out := ` + f5slices + `.Clone(m.Entries)
		if out == nil { out = make([]F5MapEntry[K, V], 0) }
		return F5Map[K, V]{Entries: out}
	}
	out := make([]F5MapEntry[K, V], len(m.Entries)-1)
	copy(out[:idx], m.Entries[:idx])
	copy(out[idx:], m.Entries[idx+1:])
	return F5Map[K, V]{Entries: out}
}

func f5MapKeys[K, V any](m F5Map[K, V]) []K {
	out := make([]K, len(m.Entries))
	for i, e := range m.Entries { out[i] = e.Key }
	return out
}

func f5MapEntries[K, V any](m F5Map[K, V]) []F5Tuple2[K, V] {
	out := make([]F5Tuple2[K, V], len(m.Entries))
	for i, e := range m.Entries { out[i] = F5Tuple2[K, V]{F0: e.Key, F1: e.Val} }
	return out
}

`)
	}

	if e.helpers["set"] {
		f5sort := e.useImport("f5sort", "sort")
		f5slices := e.useImport("f5slices", "slices")
		b.WriteString(`type F5Set[T any] struct { Items []T ` + "`json:\"items\"`" + ` }

func f5SetHas[T any](s F5Set[T], x T, cmp func(T, T) int) bool {
	idx := ` + f5sort + `.Search(len(s.Items), func(i int) bool { return cmp(s.Items[i], x) >= 0 })
	return idx < len(s.Items) && cmp(s.Items[idx], x) == 0
}

func f5SetAdd[T any](s F5Set[T], x T, cmp func(T, T) int) F5Set[T] {
	idx := ` + f5sort + `.Search(len(s.Items), func(i int) bool { return cmp(s.Items[i], x) >= 0 })
	if idx < len(s.Items) && cmp(s.Items[idx], x) == 0 {
		out := ` + f5slices + `.Clone(s.Items)
		return F5Set[T]{Items: out}
	}
	out := make([]T, len(s.Items)+1)
	copy(out[:idx], s.Items[:idx])
	out[idx] = x
	copy(out[idx+1:], s.Items[idx:])
	return F5Set[T]{Items: out}
}

func f5SetRemove[T any](s F5Set[T], x T, cmp func(T, T) int) F5Set[T] {
	idx := ` + f5sort + `.Search(len(s.Items), func(i int) bool { return cmp(s.Items[i], x) >= 0 })
	if idx >= len(s.Items) || cmp(s.Items[idx], x) != 0 {
		out := ` + f5slices + `.Clone(s.Items)
		if out == nil { out = make([]T, 0) }
		return F5Set[T]{Items: out}
	}
	out := make([]T, len(s.Items)-1)
	copy(out[:idx], s.Items[:idx])
	copy(out[idx:], s.Items[idx+1:])
	return F5Set[T]{Items: out}
}

func f5SetUnion[T any](a, b F5Set[T], cmp func(T, T) int) F5Set[T] {
	out := make([]T, 0, len(a.Items)+len(b.Items))
	i, j := 0, 0
	for i < len(a.Items) && j < len(b.Items) {
		c := cmp(a.Items[i], b.Items[j])
		if c < 0 { out = append(out, a.Items[i]); i++ } else if c > 0 { out = append(out, b.Items[j]); j++ } else { out = append(out, a.Items[i]); i++; j++ }
	}
	out = append(out, a.Items[i:]...)
	out = append(out, b.Items[j:]...)
	return F5Set[T]{Items: out}
}

func f5SetIntersect[T any](a, b F5Set[T], cmp func(T, T) int) F5Set[T] {
	out := make([]T, 0)
	i, j := 0, 0
	for i < len(a.Items) && j < len(b.Items) {
		c := cmp(a.Items[i], b.Items[j])
		if c < 0 { i++ } else if c > 0 { j++ } else { out = append(out, a.Items[i]); i++; j++ }
	}
	return F5Set[T]{Items: out}
}

func f5SetDiff[T any](a, b F5Set[T], cmp func(T, T) int) F5Set[T] {
	out := make([]T, 0, len(a.Items))
	i, j := 0, 0
	for i < len(a.Items) && j < len(b.Items) {
		c := cmp(a.Items[i], b.Items[j])
		if c < 0 { out = append(out, a.Items[i]); i++ } else if c > 0 { j++ } else { i++; j++ }
	}
	out = append(out, a.Items[i:]...)
	return F5Set[T]{Items: out}
}

func f5SetItems[T any](s F5Set[T]) []T {
	out := ` + f5slices + `.Clone(s.Items)
	if out == nil { return make([]T, 0) }
	return out
}

`)
	}

	if e.helpers["queue"] {
		f5slices := e.useImport("f5slices", "slices")
		b.WriteString(`type F5Queue[T any] struct { Items []T ` + "`json:\"items\"`" + ` }

func f5QueuePush[T any](q F5Queue[T], x T) F5Queue[T] {
	out := make([]T, len(q.Items)+1)
	copy(out, q.Items)
	out[len(q.Items)] = x
	return F5Queue[T]{Items: out}
}

func f5QueuePeek[T any](q F5Queue[T]) F5Option[T] {
	if len(q.Items) == 0 { return F5Option[T]{Some: false} }
	return F5Option[T]{Some: true, Val: q.Items[0]}
}

func f5QueuePop[T any](q F5Queue[T]) F5Tuple2[F5Option[T], F5Queue[T]] {
	if len(q.Items) == 0 {
		out := ` + f5slices + `.Clone(q.Items)
		if out == nil { out = make([]T, 0) }
		return F5Tuple2[F5Option[T], F5Queue[T]]{F0: F5Option[T]{Some: false}, F1: F5Queue[T]{Items: out}}
	}
	rest := ` + f5slices + `.Clone(q.Items[1:])
	if rest == nil { rest = make([]T, 0) }
	return F5Tuple2[F5Option[T], F5Queue[T]]{F0: F5Option[T]{Some: true, Val: q.Items[0]}, F1: F5Queue[T]{Items: rest}}
}

`)
	}

	if e.helpers["pqueue"] {
		f5sort := e.useImport("f5sort", "sort")
		f5slices := e.useImport("f5slices", "slices")
		b.WriteString(`type F5PQueueItem[T, P any] struct { Elem T ` + "`json:\"elem\"`" + `; Prio P ` + "`json:\"prio\"`" + `; Seq uint64 ` + "`json:\"seq\"`" + ` }
type F5PQueue[T, P any] struct { Items []F5PQueueItem[T, P] ` + "`json:\"items\"`" + `; NextSeq uint64 ` + "`json:\"next_seq\"`" + ` }

func f5PQueuePush[T, P any](q F5PQueue[T, P], elem T, prio P) F5PQueue[T, P] {
	seq := q.NextSeq + 1
	out := make([]F5PQueueItem[T, P], len(q.Items)+1)
	copy(out, q.Items)
	out[len(q.Items)] = F5PQueueItem[T, P]{Elem: elem, Prio: prio, Seq: seq}
	return F5PQueue[T, P]{Items: out, NextSeq: seq}
}

func f5PQueueBestIdx[T, P any](q F5PQueue[T, P], cmp func(P, P) int, order string) int {
	if len(q.Items) == 0 { return -1 }
	best := 0
	for i := 1; i < len(q.Items); i++ {
		c := cmp(q.Items[i].Prio, q.Items[best].Prio)
		if order == "desc" { c = -c }
		if c < 0 || (c == 0 && q.Items[i].Seq < q.Items[best].Seq) { best = i }
	}
	return best
}

func f5PQueueOrderedElems[T, P any](q F5PQueue[T, P], cmp func(P, P) int, order string) []T {
	cp := ` + f5slices + `.Clone(q.Items)
	` + f5sort + `.SliceStable(cp, func(i, j int) bool {
		c := cmp(cp[i].Prio, cp[j].Prio)
		if order == "desc" { c = -c }
		if c != 0 { return c < 0 }
		return cp[i].Seq < cp[j].Seq
	})
	out := make([]T, len(cp))
	for i, it := range cp { out[i] = it.Elem }
	return out
}

func f5PQueuePeek[T, P any](q F5PQueue[T, P], cmp func(P, P) int, order string) F5Option[T] {
	idx := f5PQueueBestIdx(q, cmp, order)
	if idx < 0 { return F5Option[T]{Some: false} }
	return F5Option[T]{Some: true, Val: q.Items[idx].Elem}
}

func f5PQueuePeekPair[T, P any](q F5PQueue[T, P], cmp func(P, P) int, order string) F5Option[F5Tuple2[T, P]] {
	idx := f5PQueueBestIdx(q, cmp, order)
	if idx < 0 { return F5Option[F5Tuple2[T, P]]{Some: false} }
	return F5Option[F5Tuple2[T, P]]{Some: true, Val: F5Tuple2[T, P]{F0: q.Items[idx].Elem, F1: q.Items[idx].Prio}}
}

func f5PQueuePop[T, P any](q F5PQueue[T, P], cmp func(P, P) int, order string) F5Tuple2[F5Option[T], F5PQueue[T, P]] {
	idx := f5PQueueBestIdx(q, cmp, order)
	if idx < 0 { return F5Tuple2[F5Option[T], F5PQueue[T, P]]{F0: F5Option[T]{Some: false}, F1: q} }
	val := q.Items[idx].Elem
	out := make([]F5PQueueItem[T, P], len(q.Items)-1)
	copy(out[:idx], q.Items[:idx])
	copy(out[idx:], q.Items[idx+1:])
	return F5Tuple2[F5Option[T], F5PQueue[T, P]]{F0: F5Option[T]{Some: true, Val: val}, F1: F5PQueue[T, P]{Items: out, NextSeq: q.NextSeq}}
}

func f5PQueuePopPair[T, P any](q F5PQueue[T, P], cmp func(P, P) int, order string) F5Tuple2[F5Option[F5Tuple2[T, P]], F5PQueue[T, P]] {
	idx := f5PQueueBestIdx(q, cmp, order)
	if idx < 0 { return F5Tuple2[F5Option[F5Tuple2[T, P]], F5PQueue[T, P]]{F0: F5Option[F5Tuple2[T, P]]{Some: false}, F1: q} }
	pair := F5Tuple2[T, P]{F0: q.Items[idx].Elem, F1: q.Items[idx].Prio}
	out := make([]F5PQueueItem[T, P], len(q.Items)-1)
	copy(out[:idx], q.Items[:idx])
	copy(out[idx:], q.Items[idx+1:])
	return F5Tuple2[F5Option[F5Tuple2[T, P]], F5PQueue[T, P]]{F0: F5Option[F5Tuple2[T, P]]{Some: true, Val: pair}, F1: F5PQueue[T, P]{Items: out, NextSeq: q.NextSeq}}
}

`)
	}

	if e.helpers["arena"] {
		f5sync := e.useImport("f5sync", "sync")
		f5json := e.useImport("f5json", "encoding/json")
		b.WriteString(`type F5Ref[T any] struct { Arena string ` + "`json:\"arena\"`" + `; Index uint64 ` + "`json:\"index\"`" + `; Gen uint64 ` + "`json:\"gen\"`" + ` }
type F5ArenaSlot[T any] struct { Val T ` + "`json:\"val\"`" + `; Gen uint64 ` + "`json:\"gen\"`" + `; Alive bool ` + "`json:\"alive\"`" + ` }
type F5ArenaStore[T any] struct {
	mu    ` + f5sync + `.RWMutex
	Max   uint64 ` + "`json:\"max\"`" + `
	Slots []F5ArenaSlot[T] ` + "`json:\"slots\"`" + `
}
func (s *F5ArenaStore[T]) Len() uint64 { s.mu.RLock(); defer s.mu.RUnlock(); return uint64(len(s.Slots)) }
func (s *F5ArenaStore[T]) MarshalJSON() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return ` + f5json + `.Marshal(struct{ Max uint64 ` + "`json:\"max\"`" + `; Slots []F5ArenaSlot[T] ` + "`json:\"slots\"`" + ` }{Max: s.Max, Slots: s.Slots})
}
type F5Arena[T any] struct { Name string ` + "`json:\"name\"`" + `; Max uint64 ` + "`json:\"max\"`" + `; Store *F5ArenaStore[T] ` + "`json:\"store\"`" + ` }

func f5ArenaLen[T any](a F5Arena[T]) uint64 {
	if a.Store == nil { return 0 }
	return a.Store.Len()
}

func f5ArenaAlloc[T any](a F5Arena[T], v T) (F5Ref[T], bool) {
	if a.Store == nil { return F5Ref[T]{}, false }
	a.Store.mu.Lock()
	defer a.Store.mu.Unlock()
	maxCap := a.Store.Max
	if a.Max > 0 && (maxCap == 0 || a.Max < maxCap) { maxCap = a.Max }
	if maxCap > 0 && uint64(len(a.Store.Slots)) >= maxCap { return F5Ref[T]{}, false }
	idx := uint64(len(a.Store.Slots))
	gen := uint64(1)
	a.Store.Slots = append(a.Store.Slots, F5ArenaSlot[T]{Val: v, Gen: gen, Alive: true})
	return F5Ref[T]{Arena: a.Name, Index: idx, Gen: gen}, true
}

func f5ArenaGet[T any](a F5Arena[T], r F5Ref[T]) F5Option[T] {
	if a.Store == nil || (r.Arena != "" && a.Name != "" && r.Arena != a.Name) { return F5Option[T]{Some: false} }
	a.Store.mu.RLock()
	defer a.Store.mu.RUnlock()
	if r.Index >= uint64(len(a.Store.Slots)) { return F5Option[T]{Some: false} }
	sl := a.Store.Slots[r.Index]
	if !sl.Alive || sl.Gen != r.Gen { return F5Option[T]{Some: false} }
	return F5Option[T]{Some: true, Val: sl.Val}
}

func f5ArenaSet[T any](a F5Arena[T], r F5Ref[T], v T) (F5Arena[T], bool) {
	if a.Store == nil || (r.Arena != "" && a.Name != "" && r.Arena != a.Name) { return a, false }
	a.Store.mu.Lock()
	defer a.Store.mu.Unlock()
	if r.Index >= uint64(len(a.Store.Slots)) { return a, false }
	sl := a.Store.Slots[r.Index]
	if !sl.Alive || sl.Gen != r.Gen { return a, false }
	a.Store.Slots[r.Index].Val = v
	return a, true
}

func (a *F5Arena[T]) UnmarshalJSON(data []byte) error {
	var raw struct { Name string ` + "`json:\"name\"`" + `; Max uint64 ` + "`json:\"max\"`" + `; Store *F5ArenaStore[T] ` + "`json:\"store\"`" + ` }
	if err := ` + f5json + `.Unmarshal(data, &raw); err != nil { return err }
	if raw.Store == nil { raw.Store = &F5ArenaStore[T]{Max: raw.Max} }
	*a = F5Arena[T]{Name: raw.Name, Max: raw.Max, Store: raw.Store}
	return nil
}

`)
	}

	if e.helpers["json"] {
		f5json := e.useImport("f5json", "encoding/json")
		f5bytes := e.useImport("f5bytes", "bytes")
		f5sort := e.useImport("f5sort", "sort")
		f5io := e.useImport("f5io", "io")
		f5fmt := e.useImport("f5fmt", "fmt")
		f5strconv := e.useImport("f5strconv", "strconv")
		b.WriteString(emitJsonRuntimeHelpers(f5json, f5bytes, f5sort, f5io, f5fmt, f5strconv, e.helpers["option"]))
		if e.helpers["app_json"] {
			f5math := e.useImport("f5math", "math")
			f5utf8 := e.useImport("f5utf8", "unicode/utf8")
			b.WriteString(emitAppJsonRuntimeHelpers(f5json, f5bytes, f5sort, f5io, f5fmt, f5math, f5strconv, f5utf8))
			if e.helpers["app_json_presence"] {
				b.WriteString(emitAppJsonPresenceHelper())
			}
			if e.helpers["app_json_option"] {
				b.WriteString(emitAppJsonOptionHelper())
			}
		}
		if e.helpers["app_json_fixed"] {
			f5big := e.useImport("f5big", "math/big")
			f5strings := e.useImport("f5strings", "strings")
			b.WriteString(emitAppJsonFixedHelpers(f5big, f5fmt, f5strconv, f5strings))
		}
	}

	if e.helpers["million8"] {
		b.WriteString(e.buildMillion8RuntimeSection())
	}

	b.WriteString(p2p3RT)
	return b.String()
}

func emitJsonRuntimeHelpers(f5json, f5bytes, f5sort, f5io, f5fmt, f5strconv string, withOption bool) string {
	optFn := ""
	if withOption {
		optFn = `func f5JsonOptionField[T any](v F5JsonValue, field string) F5Option[T] {
	fv, ok := f5JsonLookup(v, field)
	if !ok || fv.Kind == F5JsonKindNull { return F5Option[T]{Some: false} }
	var out T
	if err := f5DecodeFromJsonValue(fv, &out); err != nil {
		return F5Option[T]{Some: false}
	}
	return F5Option[T]{Some: true, Val: out}
}

`
	}
	return `type F5JsonKind string

const (
	F5JsonKindMissing F5JsonKind = "missing"
	F5JsonKindNull    F5JsonKind = "null"
	F5JsonKindBool    F5JsonKind = "bool"
	F5JsonKindNumber  F5JsonKind = "number"
	F5JsonKindString  F5JsonKind = "string"
	F5JsonKindArray   F5JsonKind = "array"
	F5JsonKindObject  F5JsonKind = "object"
	F5JsonPresentMissing F5JsonKind = "missing"
	F5JsonPresentNull    F5JsonKind = "null"
	F5JsonPresentValue   F5JsonKind = "value"
)

type F5JsonKV struct { Key string; Val F5JsonValue }
type F5JsonValue struct {
	Kind   F5JsonKind
	Bool   bool
	NumRaw string
	Num    float64
	Str    string
	Array  []F5JsonValue
	Fields []F5JsonKV
}

type F5JsonPresence[T any] struct {
	State F5JsonKind ` + "`json:\"state\"`" + `
	Val   T          ` + "`json:\"val,omitempty\"`" + `
}

func f5MakeJsonObject(kvs []F5JsonKV) F5JsonValue {
	` + f5sort + `.SliceStable(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })
	dedup := make([]F5JsonKV, 0, len(kvs))
	for _, kv := range kvs {
		if len(dedup) > 0 && dedup[len(dedup)-1].Key == kv.Key {
			dedup[len(dedup)-1].Val = kv.Val
		} else {
			dedup = append(dedup, kv)
		}
	}
	return F5JsonValue{Kind: F5JsonKindObject, Fields: dedup}
}

func (v F5JsonValue) ValidateBounds(maxDepth, maxNodes uint64) error {
	var nodes uint64
	var walk func(cur F5JsonValue, depth uint64) error
	walk = func(cur F5JsonValue, depth uint64) error {
		if maxDepth > 0 && depth > maxDepth {
			return ` + f5fmt + `.Errorf("json depth %d exceeds max %d", depth, maxDepth)
		}
		nodes++
		if maxNodes > 0 && nodes > maxNodes {
			return ` + f5fmt + `.Errorf("json nodes %d exceed max %d", nodes, maxNodes)
		}
		for _, el := range cur.Array {
			if err := walk(el, depth+1); err != nil { return err }
		}
		for _, kv := range cur.Fields {
			if err := walk(kv.Val, depth+1); err != nil { return err }
		}
		return nil
	}
	return walk(v, 1)
}

func (v F5JsonValue) MarshalJSON() ([]byte, error) {
	switch v.Kind {
	case "", F5JsonKindNull, F5JsonKindMissing:
		return []byte("null"), nil
	case F5JsonKindBool:
		if v.Bool { return []byte("true"), nil }
		return []byte("false"), nil
	case F5JsonKindNumber:
		if v.NumRaw != "" { return []byte(v.NumRaw), nil }
		return []byte(` + f5strconv + `.FormatFloat(v.Num, 'g', -1, 64)), nil
	case F5JsonKindString:
		return ` + f5json + `.Marshal(v.Str)
	case F5JsonKindArray:
		var buf ` + f5bytes + `.Buffer
		buf.WriteByte('[')
		for i, el := range v.Array {
			if i > 0 { buf.WriteByte(',') }
			b, err := el.MarshalJSON()
			if err != nil { return nil, err }
			buf.Write(b)
		}
		buf.WriteByte(']')
		return buf.Bytes(), nil
	case F5JsonKindObject:
		kvs := append([]F5JsonKV(nil), v.Fields...)
		` + f5sort + `.SliceStable(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })
		var buf ` + f5bytes + `.Buffer
		buf.WriteByte('{')
		first := true
		for _, kv := range kvs {
			if kv.Val.Kind == F5JsonKindMissing { continue }
			if !first { buf.WriteByte(',') }
			first = false
			kb, _ := ` + f5json + `.Marshal(kv.Key)
			vb, err := kv.Val.MarshalJSON()
			if err != nil { return nil, err }
			buf.Write(kb)
			buf.WriteByte(':')
			buf.Write(vb)
		}
		buf.WriteByte('}')
		return buf.Bytes(), nil
	default:
		return nil, ` + f5fmt + `.Errorf("unknown json kind %q", v.Kind)
	}
}

func f5FromRawAnyToJsonValue(raw any) F5JsonValue {
	switch x := raw.(type) {
	case nil:
		return F5JsonValue{Kind: F5JsonKindNull}
	case bool:
		return F5JsonValue{Kind: F5JsonKindBool, Bool: x}
	case ` + f5json + `.Number:
		f, _ := x.Float64()
		return F5JsonValue{Kind: F5JsonKindNumber, NumRaw: x.String(), Num: f}
	case float64:
		return F5JsonValue{Kind: F5JsonKindNumber, NumRaw: ` + f5strconv + `.FormatFloat(x, 'g', -1, 64), Num: x}
	case string:
		return F5JsonValue{Kind: F5JsonKindString, Str: x}
	case []any:
		arr := make([]F5JsonValue, len(x))
		for i, el := range x { arr[i] = f5FromRawAnyToJsonValue(el) }
		return F5JsonValue{Kind: F5JsonKindArray, Array: arr}
	case map[string]any:
		kvs := make([]F5JsonKV, 0, len(x))
		for k, val := range x { kvs = append(kvs, F5JsonKV{Key: k, Val: f5FromRawAnyToJsonValue(val)}) }
		return f5MakeJsonObject(kvs)
	default:
		return F5JsonValue{Kind: F5JsonKindNull}
	}
}

func (v *F5JsonValue) UnmarshalJSON(data []byte) error {
	dec := ` + f5json + `.NewDecoder(` + f5bytes + `.NewReader(data))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil { return err }
	if err := dec.Decode(&struct{}{}); err != ` + f5io + `.EOF {
		return ` + f5fmt + `.Errorf("unexpected trailing JSON token")
	}
	*v = f5FromRawAnyToJsonValue(raw)
	return nil
}

func f5ToJsonValue(v any) F5JsonValue {
	if jv, ok := v.(F5JsonValue); ok { return jv }
	b, err := ` + f5json + `.Marshal(v)
	if err != nil { return F5JsonValue{Kind: F5JsonKindNull} }
	var out F5JsonValue
	_ = out.UnmarshalJSON(b)
	return out
}

func f5StrictJsonDecode(data []byte, dst any) error {
	dec := ` + f5json + `.NewDecoder(` + f5bytes + `.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil { return err }
	if err := dec.Decode(&struct{}{}); err != ` + f5io + `.EOF {
		return ` + f5fmt + `.Errorf("trailing JSON data")
	}
	return nil
}

func f5DecodeFromJsonValue(v F5JsonValue, dst any) error {
	b, err := v.MarshalJSON()
	if err != nil { return err }
	return f5StrictJsonDecode(b, dst)
}

func f5JsonLookup(v F5JsonValue, field string) (F5JsonValue, bool) {
	if v.Kind != F5JsonKindObject { return F5JsonValue{}, false }
	for _, kv := range v.Fields {
		if kv.Key == field && kv.Val.Kind != F5JsonKindMissing { return kv.Val, true }
	}
	return F5JsonValue{}, false
}

func f5JsonPresenceField(v F5JsonValue, field string) F5JsonPresence[F5JsonValue] {
	fv, ok := f5JsonLookup(v, field)
	if !ok { return F5JsonPresence[F5JsonValue]{State: F5JsonPresentMissing} }
	if fv.Kind == F5JsonKindNull { return F5JsonPresence[F5JsonValue]{State: F5JsonPresentNull} }
	return F5JsonPresence[F5JsonValue]{State: F5JsonPresentValue, Val: fv}
}

func f5JsonPresenceTyped[T any](v F5JsonValue, field string) F5JsonPresence[T] {
	fv, ok := f5JsonLookup(v, field)
	if !ok { return F5JsonPresence[T]{State: F5JsonPresentMissing} }
	if fv.Kind == F5JsonKindNull { return F5JsonPresence[T]{State: F5JsonPresentNull} }
	var out T
	if err := f5DecodeFromJsonValue(fv, &out); err != nil {
		return F5JsonPresence[T]{State: F5JsonPresentNull}
	}
	return F5JsonPresence[T]{State: F5JsonPresentValue, Val: out}
}

` + optFn + `func f5JsonGetValue(v F5JsonValue, field string) F5JsonValue {
	fv, ok := f5JsonLookup(v, field)
	if !ok { return F5JsonValue{Kind: F5JsonKindNull} }
	return fv
}

`
}
