package emitgo

import (
	"fmt"
	"math"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func isScalarEqDirect(rt *ir.Type) bool {
	if rt == nil {
		return false
	}
	switch rt.Kind {
	case ir.TypeBool, ir.TypeMillion8, ir.TypeRef:
		return true
	default:
		return isScalarOrdDirect(rt)
	}
}

func isScalarOrdDirect(rt *ir.Type) bool {
	if rt == nil {
		return false
	}
	switch rt.Kind {
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration,
		ir.TypeMillionID, ir.TypeBandBin, ir.TypeLevelCode, ir.TypeUtf8:
		return true
	default:
		return false
	}
}

func signedWidthInfo(k ir.TypeKind) (key, suf, prim string) {
	switch k {
	case ir.TypeInt8:
		return "i8", "I8", "int8"
	case ir.TypeInt16:
		return "i16", "I16", "int16"
	case ir.TypeInt32:
		return "i32", "I32", "int32"
	default:
		return "i64", "I64", "int64"
	}
}

func uintWidthInfo(k ir.TypeKind) (key, suf, prim string) {
	switch k {
	case ir.TypeUInt8:
		return "u8", "U8", "uint8"
	case ir.TypeUInt16:
		return "u16", "U16", "uint16"
	case ir.TypeUInt32:
		return "u32", "U32", "uint32"
	default:
		return "u64", "U64", "uint64"
	}
}

func binOpInfo(op ir.BinOp) (key, title string) {
	switch op {
	case ir.OpAdd:
		return "add", "Add"
	case ir.OpSub:
		return "sub", "Sub"
	case ir.OpMul:
		return "mul", "Mul"
	case ir.OpDiv:
		return "div", "Div"
	case ir.OpMod:
		return "mod", "Mod"
	default:
		return "", ""
	}
}

func (c *exprCompiler) emitSignedBinOpTo(target string, lt, rlt *ir.Type, op ir.BinOp, lv, rv string, pol ir.OverflowPolicy) {
	opKey, opTitle := binOpInfo(op)
	if opKey == "" {
		return
	}
	wKey, wSuf, prim := signedWidthInfo(rlt.Kind)
	sat := pol == ir.OverflowSaturating
	helperKey := "math_" + opKey + "_" + wKey
	fnName := "f5" + opTitle + wSuf
	if sat {
		helperKey += "_sat"
		fnName += "Sat"
	}
	if !sat || op == ir.OpDiv || op == ir.OpMod {
		c.em.useHelper("trap")
	}
	c.em.useHelper(helperKey)
	goT := c.em.goType(lt)
	if goT == prim {
		fmt.Fprintf(c.out, "%s = %s(%s, %s)\n", target, fnName, lv, rv)
	} else {
		fmt.Fprintf(c.out, "%s = %s(%s(%s(%s), %s(%s)))\n", target, goT, fnName, prim, lv, prim, rv)
	}
}

func (c *exprCompiler) emitUIntBinOpTo(target string, lt, rlt *ir.Type, op ir.BinOp, lv, rv string, pol ir.OverflowPolicy) {
	opKey, opTitle := binOpInfo(op)
	if opKey == "" {
		return
	}
	wKey, wSuf, prim := uintWidthInfo(rlt.Kind)
	// Unsigned div/mod never overflow; divide/modulo by zero always traps.
	sat := pol == ir.OverflowSaturating && op != ir.OpDiv && op != ir.OpMod
	helperKey := "math_" + opKey + "_" + wKey
	fnName := "f5" + opTitle + wSuf
	if sat {
		helperKey += "_sat"
		fnName += "Sat"
	}
	if !sat {
		c.em.useHelper("trap")
	}
	c.em.useHelper(helperKey)
	goT := c.em.goType(lt)
	if goT == prim {
		fmt.Fprintf(c.out, "%s = %s(%s, %s)\n", target, fnName, lv, rv)
	} else {
		fmt.Fprintf(c.out, "%s = %s(%s(%s(%s), %s(%s)))\n", target, goT, fnName, prim, lv, prim, rv)
	}
}

func (c *exprCompiler) emitSignedUnaryTo(target string, argT, rt *ir.Type, op ir.UnaryOp, av string) {
	c.em.useHelper("trap")
	opKey, opTitle := "neg", "Neg"
	if op == ir.OpAbs {
		opKey, opTitle = "abs", "Abs"
	}
	wKey, wSuf, prim := signedWidthInfo(rt.Kind)
	c.em.useHelper("math_" + opKey + "_" + wKey)
	fnName := "f5" + opTitle + wSuf
	goT := c.em.goType(argT)
	if goT == prim {
		fmt.Fprintf(c.out, "%s = %s(%s)\n", target, fnName, av)
	} else {
		fmt.Fprintf(c.out, "%s = %s(%s(%s(%s)))\n", target, goT, fnName, prim, av)
	}
}

func bitWidthForKind(k ir.TypeKind) int {
	switch k {
	case ir.TypeInt8, ir.TypeUInt8:
		return 8
	case ir.TypeInt16, ir.TypeUInt16:
		return 16
	case ir.TypeInt32, ir.TypeUInt32:
		return 32
	default:
		return 64
	}
}

func (c *exprCompiler) buildNumericCastExpr(from, to *ir.Type, val string) (string, string) {
	fromFixed := from.Kind == ir.TypeFixed
	toFixed := to.Kind == ir.TypeFixed
	fromFloat := from.Kind == ir.TypeFloat64
	toFloat := to.Kind == ir.TypeFloat64
	fromSigned := ir.IsSignedInt(from)
	toSigned := ir.IsSignedInt(to)
	fromUInt := ir.IsUInt(from)
	toUInt := ir.IsUInt(to)
	fr, tr := string(from.Rounding), string(to.Rounding)
	ffr := ""
	if from.Float != nil {
		ffr = string(from.Float.Rounding)
	}
	switch {
	case fromFixed && toFixed:
		c.em.useHelper("fixed")
		rnd := tr
		if rnd == "" {
			rnd = "half_even"
		}
		return fmt.Sprintf("f5FixedToFixed(int64(%s), %d, %d, %d, %q)", val, from.Scale, to.Scale, to.Precision, rnd), "err"
	case fromFixed && toSigned:
		c.em.useHelper("fixed")
		rnd := fr
		if rnd == "" {
			rnd = "trunc"
		}
		minI, maxI := signedRange(to.Kind)
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FixedToInt64(int64(%s), %d, %d, %d, %q); return %s(x), err }()",
			goTo, val, from.Scale, minI, maxI, rnd, goTo), "err"
	case fromFixed && toUInt:
		c.em.useHelper("fixed")
		rnd := fr
		if rnd == "" {
			rnd = "trunc"
		}
		maxU := uintMax(to.Kind)
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FixedToUInt64(int64(%s), %d, %d, %q); return %s(x), err }()",
			goTo, val, from.Scale, maxU, rnd, goTo), "err"
	case fromSigned && toFixed:
		c.em.useHelper("fixed")
		return fmt.Sprintf("f5Int64ToFixed(int64(%s), %d, %d)", val, to.Scale, to.Precision), "err"
	case fromUInt && toFixed:
		c.em.useHelper("fixed")
		return fmt.Sprintf("f5UInt64ToFixed(uint64(%s), %d, %d)", val, to.Scale, to.Precision), "err"
	case fromFloat && toFixed:
		c.em.useHelper("fixed")
		rnd := tr
		if rnd == "" {
			rnd = ffr
		}
		return fmt.Sprintf("f5Float64ToFixed(%s, %d, %d, %q)", val, to.Scale, to.Precision, rnd), "err"
	case fromFixed && toFloat:
		c.em.useHelper("fixed")
		return fmt.Sprintf("%s, error(nil)", c.emitCheckFloat64Expr(to, fmt.Sprintf("f5FixedToFloat64(int64(%s), %d)", val, from.Scale))), "err"
	case fromFloat && toSigned:
		rnd := ffr
		if rnd == "" {
			rnd = "trunc"
		}
		minI, maxI := signedRange(to.Kind)
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FloatToInt64(%s, %d, %d, %q); return %s(x), err }()",
			goTo, val, minI, maxI, rnd, goTo), "err"
	case fromFloat && toUInt:
		rnd := ffr
		if rnd == "" {
			rnd = "trunc"
		}
		maxU := uintMax(to.Kind)
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FloatToUInt64(%s, %d, %q); return %s(x), err }()",
			goTo, val, maxU, rnd, goTo), "err"
	case toFloat:
		return fmt.Sprintf("%s, error(nil)", c.emitCheckFloat64Expr(to, fmt.Sprintf("float64(%s)", val))), "err"
	case fromSigned && toSigned:
		minI, maxI := signedRange(to.Kind)
		return fmt.Sprintf("f5CastSigned[%s, %s](%s, %d, %d)", c.em.goType(from), c.em.goType(to), val, minI, maxI), "err"
	case fromSigned && toUInt:
		maxU := uintMax(to.Kind)
		return fmt.Sprintf("f5CastSignedToUInt[%s, %s](%s, %d)", c.em.goType(from), c.em.goType(to), val, maxU), "err"
	case fromUInt && toSigned:
		minI, maxI := signedRange(to.Kind)
		return fmt.Sprintf("f5CastUIntToSigned[%s, %s](%s, %d, %d)", c.em.goType(from), c.em.goType(to), val, minI, maxI), "err"
	case fromUInt && toUInt:
		maxU := uintMax(to.Kind)
		return fmt.Sprintf("f5CastUInt[%s, %s](%s, %d)", c.em.goType(from), c.em.goType(to), val, maxU), "err"
	default:
		return fmt.Sprintf("%s(%s)", c.em.goType(to), val), ""
	}
}

func signedRange(k ir.TypeKind) (int64, int64) {
	switch k {
	case ir.TypeInt8:
		return math.MinInt8, math.MaxInt8
	case ir.TypeInt16:
		return math.MinInt16, math.MaxInt16
	case ir.TypeInt32:
		return math.MinInt32, math.MaxInt32
	default:
		return math.MinInt64, math.MaxInt64
	}
}

func uintMax(k ir.TypeKind) uint64 {
	switch k {
	case ir.TypeUInt8:
		return math.MaxUint8
	case ir.TypeUInt16:
		return math.MaxUint16
	case ir.TypeUInt32:
		return math.MaxUint32
	default:
		return math.MaxUint64
	}
}
