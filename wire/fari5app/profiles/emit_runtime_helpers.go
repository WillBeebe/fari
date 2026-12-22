package profiles

import "strings"

// emitFariRuntimeHelpers appends pure-stdlib runtime helpers into types.go so
// compiled P4 functions enforce exact Fari arithmetic overflow/rounding/Fixed
// scaling, checked numeric/time casts, shift bounds, and deep value equality
// matching fari5app/eval.
func emitFariRuntimeHelpers(b *strings.Builder) {
	b.WriteString(`const fariCanonicalNaNBits uint64 = 0x7ff8000000000000

func fariDeepEqual(a, b any) bool {
	return fariDeepEqualVal(reflect.ValueOf(a), reflect.ValueOf(b))
}

func fariIsNilReflect(v reflect.Value) bool {
	if !v.IsValid() {
		return true
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		return v.IsNil()
	default:
		return false
	}
}

func fariDeepEqualVal(va, vb reflect.Value) bool {
	for va.IsValid() && va.Kind() == reflect.Interface && !va.IsNil() {
		va = va.Elem()
	}
	for vb.IsValid() && vb.Kind() == reflect.Interface && !vb.IsNil() {
		vb = vb.Elem()
	}
	vaNil := fariIsNilReflect(va)
	vbNil := fariIsNilReflect(vb)
	if vaNil && vbNil {
		return true
	}
	if vaNil || vbNil {
		return false
	}
	if va.Kind() != vb.Kind() {
		return false
	}
	switch va.Kind() {
	case reflect.Bool:
		return va.Bool() == vb.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return va.Int() == vb.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return va.Uint() == vb.Uint()
	case reflect.Float32, reflect.Float64:
		return va.Float() == vb.Float()
	case reflect.String:
		return va.String() == vb.String()
	case reflect.Pointer:
		if va.IsNil() && vb.IsNil() {
			return true
		}
		if va.IsNil() || vb.IsNil() {
			return false
		}
		return fariDeepEqualVal(va.Elem(), vb.Elem())
	case reflect.Slice, reflect.Array:
		if va.Len() != vb.Len() {
			return false
		}
		for i := 0; i < va.Len(); i++ {
			if !fariDeepEqualVal(va.Index(i), vb.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Map:
		if va.Len() != vb.Len() {
			return false
		}
		iter := va.MapRange()
		for iter.Next() {
			bv := vb.MapIndex(iter.Key())
			if !bv.IsValid() || !fariDeepEqualVal(iter.Value(), bv) {
				return false
			}
		}
		return true
	case reflect.Struct:
		if va.Type() != vb.Type() {
			return false
		}
		for i := 0; i < va.NumField(); i++ {
			if !fariDeepEqualVal(va.Field(i), vb.Field(i)) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(va.Interface(), vb.Interface())
	}
}

func fariBigPow10(exp uint8) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)
}

func fariDivRoundBig(num, den *big.Int, mode string) (*big.Int, bool) {
	if mode == "" {
		mode = "half_even"
	}
	n := new(big.Int).Set(num)
	d := new(big.Int).Set(den)
	if d.Sign() < 0 {
		n.Neg(n)
		d.Neg(d)
	}
	q, r := new(big.Int).QuoRem(n, d, new(big.Int))
	if r.Sign() == 0 {
		return q, true
	}
	neg := n.Sign() < 0
	absR := new(big.Int).Abs(r)
	twiceR := new(big.Int).Lsh(absR, 1)
	cmpHalf := twiceR.Cmp(d)
	inc := false
	switch mode {
	case "trunc":
		inc = false
	case "floor":
		if neg {
			q.Sub(q, big.NewInt(1))
		}
		return q, false
	case "ceil":
		if !neg {
			q.Add(q, big.NewInt(1))
		}
		return q, false
	case "half_up":
		inc = cmpHalf >= 0
	case "half_even":
		if cmpHalf > 0 {
			inc = true
		} else if cmpHalf == 0 {
			inc = q.Bit(0) == 1
		}
	}
	if inc {
		if neg {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	return q, false
}

func fariSignedBounds(bits int) (int64, int64) {
	switch bits {
	case 8:
		return math.MinInt8, math.MaxInt8
	case 16:
		return math.MinInt16, math.MaxInt16
	case 32:
		return math.MinInt32, math.MaxInt32
	default:
		return math.MinInt64, math.MaxInt64
	}
}

func fariUnsignedMax(bits int) uint64 {
	switch bits {
	case 8:
		return math.MaxUint8
	case 16:
		return math.MaxUint16
	case 32:
		return math.MaxUint32
	default:
		return math.MaxUint64
	}
}

func fariFitSigned(v *big.Int, bits int, policy, op string) (int64, error) {
	if policy == "" {
		policy = "checked"
	}
	minV, maxV := fariSignedBounds(bits)
	if v.Cmp(big.NewInt(minV)) < 0 {
		if policy == "saturating" {
			return minV, nil
		}
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s underflow for Int%d: %s < %d", op, bits, v.String(), minV)
	}
	if v.Cmp(big.NewInt(maxV)) > 0 {
		if policy == "saturating" {
			return maxV, nil
		}
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s overflow for Int%d: %s > %d", op, bits, v.String(), maxV)
	}
	return v.Int64(), nil
}

func fariFitUnsigned(v *big.Int, bits int, policy, op string) (uint64, error) {
	if policy == "" {
		policy = "checked"
	}
	maxV := fariUnsignedMax(bits)
	if v.Sign() < 0 {
		if policy == "saturating" {
			return 0, nil
		}
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s underflow for UInt%d: %s < 0", op, bits, v.String())
	}
	if v.Cmp(new(big.Int).SetUint64(maxV)) > 0 {
		if policy == "saturating" {
			return maxV, nil
		}
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s overflow for UInt%d: %s > %d", op, bits, v.String(), maxV)
	}
	return v.Uint64(), nil
}

func fariFitFixed(v *big.Int, scale, prec uint8, policy, op string) (int64, error) {
	if policy == "" {
		policy = "checked"
	}
	minV := big.NewInt(math.MinInt64)
	maxV := big.NewInt(math.MaxInt64)
	if prec > 0 && prec < 19 {
		lim := new(big.Int).Sub(fariBigPow10(prec), big.NewInt(1))
		negLim := new(big.Int).Neg(lim)
		if negLim.Cmp(minV) > 0 {
			minV = negLim
		}
		if lim.Cmp(maxV) < 0 {
			maxV = lim
		}
	}
	if v.Cmp(minV) < 0 {
		if policy == "saturating" {
			return minV.Int64(), nil
		}
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s Fixed<%d,%d> underflow: %s", op, scale, prec, v.String())
	}
	if v.Cmp(maxV) > 0 {
		if policy == "saturating" {
			return maxV.Int64(), nil
		}
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s Fixed<%d,%d> overflow: %s", op, scale, prec, v.String())
	}
	return v.Int64(), nil
}

func fariCheckFloat(f float64, allowFloat bool, nanPolicy, infPolicy, op string) (float64, error) {
	if !allowFloat {
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s: Float64 disabled in profile", op)
	}
	if math.IsNaN(f) {
		switch nanPolicy {
		case "canonical":
			return math.Float64frombits(fariCanonicalNaNBits), nil
		case "allow":
			return f, nil
		default:
			return 0, NewAppError(ErrCodeValidation, 400, false, "%s produced NaN under NaN=%q policy", op, nanPolicy)
		}
	}
	if math.IsInf(f, 0) {
		if infPolicy == "allow" {
			return f, nil
		}
		return 0, NewAppError(ErrCodeValidation, 400, false, "%s produced Inf under Inf=%q policy", op, infPolicy)
	}
	return f, nil
}

func fariArithSigned(op string, bits int, policy string, a, b int64) (int64, error) {
	if policy == "" {
		policy = "checked"
	}
	ba, bb := big.NewInt(a), big.NewInt(b)
	var res *big.Int
	switch op {
	case "add":
		res = new(big.Int).Add(ba, bb)
	case "sub":
		res = new(big.Int).Sub(ba, bb)
	case "mul":
		res = new(big.Int).Mul(ba, bb)
	case "div":
		if b == 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "integer division by zero")
		}
		q, rem := new(big.Int).QuoRem(ba, bb, new(big.Int))
		if policy == "exact" && rem.Sign() != 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "inexact integer division %d / %d under exact policy", a, b)
		}
		res = q
	case "mod":
		if b == 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "integer modulo by zero")
		}
		_, rem := new(big.Int).QuoRem(ba, bb, new(big.Int))
		res = rem
	default:
		return 0, NewAppError(ErrCodeInternal, 500, false, "unsupported signed arithmetic op %q", op)
	}
	return fariFitSigned(res, bits, policy, op)
}

func fariArithUnsigned(op string, bits int, policy string, a, b uint64) (uint64, error) {
	if policy == "" {
		policy = "checked"
	}
	ba, bb := new(big.Int).SetUint64(a), new(big.Int).SetUint64(b)
	var res *big.Int
	switch op {
	case "add":
		res = new(big.Int).Add(ba, bb)
	case "sub":
		res = new(big.Int).Sub(ba, bb)
	case "mul":
		res = new(big.Int).Mul(ba, bb)
	case "div":
		if b == 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "unsigned integer division by zero")
		}
		q, rem := new(big.Int).QuoRem(ba, bb, new(big.Int))
		if policy == "exact" && rem.Sign() != 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "inexact unsigned division %d / %d under exact policy", a, b)
		}
		res = q
	case "mod":
		if b == 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "unsigned integer modulo by zero")
		}
		_, rem := new(big.Int).QuoRem(ba, bb, new(big.Int))
		res = rem
	default:
		return 0, NewAppError(ErrCodeInternal, 500, false, "unsupported unsigned arithmetic op %q", op)
	}
	return fariFitUnsigned(res, bits, policy, op)
}

func fariArithFixed(op string, scale, prec uint8, policy, rounding string, a, b int64) (int64, error) {
	if policy == "" {
		policy = "checked"
	}
	if rounding == "" {
		rounding = "half_even"
	}
	ba, bb := big.NewInt(a), big.NewInt(b)
	sf := fariBigPow10(scale)
	var res *big.Int
	switch op {
	case "add":
		res = new(big.Int).Add(ba, bb)
	case "sub":
		res = new(big.Int).Sub(ba, bb)
	case "mul":
		q, exact := fariDivRoundBig(new(big.Int).Mul(ba, bb), sf, rounding)
		if policy == "exact" && !exact {
			return 0, NewAppError(ErrCodeValidation, 400, false, "inexact Fixed multiplication under exact policy")
		}
		res = q
	case "div":
		if b == 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "Fixed division by zero")
		}
		q, exact := fariDivRoundBig(new(big.Int).Mul(ba, sf), bb, rounding)
		if policy == "exact" && !exact {
			return 0, NewAppError(ErrCodeValidation, 400, false, "inexact Fixed division under exact policy")
		}
		res = q
	case "mod":
		if b == 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "Fixed modulo by zero")
		}
		_, rem := new(big.Int).QuoRem(ba, bb, new(big.Int))
		res = rem
	default:
		return 0, NewAppError(ErrCodeInternal, 500, false, "unsupported Fixed op %q", op)
	}
	return fariFitFixed(res, scale, prec, policy, op)
}

func fariArithFloat(op string, allowFloat bool, nanPolicy, infPolicy string, a, b float64) (float64, error) {
	var res float64
	switch op {
	case "add":
		res = a + b
	case "sub":
		res = a - b
	case "mul":
		res = a * b
	case "div":
		if b == 0 && (infPolicy == "reject" || infPolicy == "" || (a == 0 && (nanPolicy == "reject" || nanPolicy == ""))) {
			return 0, NewAppError(ErrCodeValidation, 400, false, "Float64 division by zero rejected under policy")
		}
		res = a / b
	default:
		return 0, NewAppError(ErrCodeValidation, 400, false, "arithmetic %s unsupported on Float64", op)
	}
	return fariCheckFloat(res, allowFloat, nanPolicy, infPolicy, op)
}

func fariUnarySigned(op string, bits int, policy string, a int64) (int64, error) {
	ba := big.NewInt(a)
	var res *big.Int
	switch op {
	case "neg":
		res = new(big.Int).Neg(ba)
	case "abs":
		res = new(big.Int).Abs(ba)
	default:
		return 0, NewAppError(ErrCodeInternal, 500, false, "unsupported unary signed op %q", op)
	}
	return fariFitSigned(res, bits, policy, op)
}

func fariUnaryFixed(op string, scale, prec uint8, policy string, a int64) (int64, error) {
	ba := big.NewInt(a)
	var res *big.Int
	switch op {
	case "neg":
		res = new(big.Int).Neg(ba)
	case "abs":
		res = new(big.Int).Abs(ba)
	default:
		return 0, NewAppError(ErrCodeInternal, 500, false, "unsupported unary Fixed op %q", op)
	}
	return fariFitFixed(res, scale, prec, policy, op)
}

func fariUnaryFloat(op string, allowFloat bool, nanPolicy, infPolicy string, a float64) (float64, error) {
	switch op {
	case "neg":
		return fariCheckFloat(-a, allowFloat, nanPolicy, infPolicy, "neg")
	case "abs":
		return fariCheckFloat(math.Abs(a), allowFloat, nanPolicy, infPolicy, "abs")
	default:
		return 0, NewAppError(ErrCodeInternal, 500, false, "unsupported unary float op %q", op)
	}
}

func fariShiftSigned(op string, bits int, a int64, shiftS int64, shiftUnsigned bool, shiftU uint64) (int64, error) {
	var sh uint64
	if shiftUnsigned {
		sh = shiftU
	} else {
		if shiftS < 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "negative shift count %d", shiftS)
		}
		sh = uint64(shiftS)
	}
	if sh >= uint64(bits) {
		return 0, NewAppError(ErrCodeValidation, 400, false, "shift count %d >= bit width %d", sh, bits)
	}
	if op == "shl" {
		switch bits {
		case 8:
			return int64(int8(uint8(a) << sh)), nil
		case 16:
			return int64(int16(uint16(a) << sh)), nil
		case 32:
			return int64(int32(uint32(a) << sh)), nil
		default:
			return int64(uint64(a) << sh), nil
		}
	}
	switch bits {
	case 8:
		return int64(int8(a) >> sh), nil
	case 16:
		return int64(int16(a) >> sh), nil
	case 32:
		return int64(int32(a) >> sh), nil
	default:
		return a >> sh, nil
	}
}

func fariShiftUnsigned(op string, bits int, a uint64, shiftS int64, shiftUnsigned bool, shiftU uint64) (uint64, error) {
	var sh uint64
	if shiftUnsigned {
		sh = shiftU
	} else {
		if shiftS < 0 {
			return 0, NewAppError(ErrCodeValidation, 400, false, "negative shift count %d", shiftS)
		}
		sh = uint64(shiftS)
	}
	if sh >= uint64(bits) {
		return 0, NewAppError(ErrCodeValidation, 400, false, "shift count %d >= bit width %d", sh, bits)
	}
	if op == "shl" {
		switch bits {
		case 8:
			return uint64(uint8(a) << sh), nil
		case 16:
			return uint64(uint16(a) << sh), nil
		case 32:
			return uint64(uint32(a) << sh), nil
		default:
			return a << sh, nil
		}
	}
	switch bits {
	case 8:
		return uint64(uint8(a) >> sh), nil
	case 16:
		return uint64(uint16(a) >> sh), nil
	case 32:
		return uint64(uint32(a) >> sh), nil
	default:
		return a >> sh, nil
	}
}

func fariCastNumeric(srcKind string, srcScale uint8, srcI int64, srcU uint64, srcF float64, dstKind string, dstBits int, dstScale, dstPrec uint8, policy, rounding, dstNan, dstInf string, allowFloat bool) (int64, uint64, float64, error) {
	if policy == "" {
		policy = "checked"
	}
	if rounding == "" {
		rounding = "half_even"
	}
	var rat *big.Rat
	switch srcKind {
	case "float64":
		if dstKind == "float64" {
			f, err := fariCheckFloat(srcF, allowFloat, dstNan, dstInf, "cast")
			return 0, 0, f, err
		}
		if math.IsNaN(srcF) || math.IsInf(srcF, 0) {
			return 0, 0, 0, NewAppError(ErrCodeValidation, 400, false, "cannot cast non-finite Float64 (%v) to %s", srcF, dstKind)
		}
		rat = new(big.Rat).SetFloat64(srcF)
		if rat == nil {
			return 0, 0, 0, NewAppError(ErrCodeValidation, 400, false, "cannot represent Float64 %v as exact rational", srcF)
		}
	case "int":
		rat = new(big.Rat).SetInt(big.NewInt(srcI))
	case "uint":
		rat = new(big.Rat).SetInt(new(big.Int).SetUint64(srcU))
	case "fixed":
		rat = new(big.Rat).SetFrac(big.NewInt(srcI), fariBigPow10(srcScale))
	default:
		return 0, 0, 0, NewAppError(ErrCodeValidation, 400, false, "cannot cast %s to %s", srcKind, dstKind)
	}
	switch dstKind {
	case "int":
		q, exact := fariDivRoundBig(rat.Num(), rat.Denom(), rounding)
		if policy == "exact" && !exact {
			return 0, 0, 0, NewAppError(ErrCodeValidation, 400, false, "inexact numeric cast to Int%d under exact policy", dstBits)
		}
		v, err := fariFitSigned(q, dstBits, policy, "cast")
		return v, 0, 0, err
	case "uint":
		q, exact := fariDivRoundBig(rat.Num(), rat.Denom(), rounding)
		if policy == "exact" && !exact {
			return 0, 0, 0, NewAppError(ErrCodeValidation, 400, false, "inexact numeric cast to UInt%d under exact policy", dstBits)
		}
		v, err := fariFitUnsigned(q, dstBits, policy, "cast")
		return 0, v, 0, err
	case "fixed":
		scaledNum := new(big.Int).Mul(rat.Num(), fariBigPow10(dstScale))
		q, exact := fariDivRoundBig(scaledNum, rat.Denom(), rounding)
		if policy == "exact" && !exact {
			return 0, 0, 0, NewAppError(ErrCodeValidation, 400, false, "inexact numeric cast to Fixed<%d> under exact policy", dstScale)
		}
		v, err := fariFitFixed(q, dstScale, dstPrec, policy, "cast")
		return v, 0, 0, err
	case "float64":
		f, _ := rat.Float64()
		cf, err := fariCheckFloat(f, allowFloat, dstNan, dstInf, "cast")
		return 0, 0, cf, err
	default:
		return 0, 0, 0, NewAppError(ErrCodeValidation, 400, false, "unsupported numeric cast target %q", dstKind)
	}
}

func fariTimeUnitNS(unit string) (int64, bool) {
	switch unit {
	case "ns":
		return 1, true
	case "us":
		return 1_000, true
	case "ms":
		return 1_000_000, true
	case "s":
		return 1_000_000_000, true
	default:
		return 0, false
	}
}

func fariConvertTimeUnit(val int64, fromUnit, toUnit string) (int64, error) {
	if fromUnit == toUnit {
		return val, nil
	}
	fn, ok1 := fariTimeUnitNS(fromUnit)
	tn, ok2 := fariTimeUnitNS(toUnit)
	if !ok1 || !ok2 {
		return 0, NewAppError(ErrCodeValidation, 400, false, "unsupported time unit conversion %q -> %q", fromUnit, toUnit)
	}
	ns := new(big.Int).Mul(big.NewInt(val), big.NewInt(fn))
	res := new(big.Int).Quo(ns, big.NewInt(tn))
	return fariFitSigned(res, 64, "checked", "time_cast")
}

`)
}
