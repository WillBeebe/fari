package eval

import (
	"math"
	"math/big"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func signedBounds(k ir.TypeKind) (int64, int64, uint64, bool) {
	switch k {
	case ir.TypeInt8:
		return math.MinInt8, math.MaxInt8, 8, true
	case ir.TypeInt16:
		return math.MinInt16, math.MaxInt16, 16, true
	case ir.TypeInt32:
		return math.MinInt32, math.MaxInt32, 32, true
	case ir.TypeInt64:
		return math.MinInt64, math.MaxInt64, 64, true
	default:
		return 0, 0, 0, false
	}
}

func unsignedBounds(k ir.TypeKind) (uint64, uint64, bool) {
	switch k {
	case ir.TypeUInt8:
		return math.MaxUint8, 8, true
	case ir.TypeUInt16:
		return math.MaxUint16, 16, true
	case ir.TypeUInt32:
		return math.MaxUint32, 32, true
	case ir.TypeUInt64:
		return math.MaxUint64, 64, true
	default:
		return 0, 0, false
	}
}

func bigPow10(exp uint8) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)
}

func fitSignedBig(v *big.Int, k ir.TypeKind, policy ir.OverflowPolicy, sp ir.Span, op string) (Value, error) {
	minV, maxV, _, ok := signedBounds(k)
	if !ok {
		return Value{}, newErr(ErrTypeMismatch, sp, "invalid signed int kind %s", k)
	}
	bMin := big.NewInt(minV)
	bMax := big.NewInt(maxV)
	if v.Cmp(bMin) < 0 {
		if policy == ir.OverflowSaturating {
			return IntValWithKind(minV, k), nil
		}
		return Value{}, newErr(ErrOverflow, sp, "%s underflow for %s: %s < %d", op, k, v.String(), minV)
	}
	if v.Cmp(bMax) > 0 {
		if policy == ir.OverflowSaturating {
			return IntValWithKind(maxV, k), nil
		}
		return Value{}, newErr(ErrOverflow, sp, "%s overflow for %s: %s > %d", op, k, v.String(), maxV)
	}
	return IntValWithKind(v.Int64(), k), nil
}

func fitUnsignedBig(v *big.Int, k ir.TypeKind, policy ir.OverflowPolicy, sp ir.Span, op string) (Value, error) {
	maxV, _, ok := unsignedBounds(k)
	if !ok {
		return Value{}, newErr(ErrTypeMismatch, sp, "invalid unsigned int kind %s", k)
	}
	bMax := new(big.Int).SetUint64(maxV)
	if v.Sign() < 0 {
		if policy == ir.OverflowSaturating {
			return UIntValWithKind(0, k), nil
		}
		return Value{}, newErr(ErrOverflow, sp, "%s underflow for %s: %s < 0", op, k, v.String())
	}
	if v.Cmp(bMax) > 0 {
		if policy == ir.OverflowSaturating {
			return UIntValWithKind(maxV, k), nil
		}
		return Value{}, newErr(ErrOverflow, sp, "%s overflow for %s: %s > %d", op, k, v.String(), maxV)
	}
	return UIntValWithKind(v.Uint64(), k), nil
}

func fitFixedBig(v *big.Int, scale, precision uint8, rounding ir.RoundingMode, policy ir.OverflowPolicy, sp ir.Span, op string) (Value, error) {
	minV := big.NewInt(math.MinInt64)
	maxV := big.NewInt(math.MaxInt64)
	if precision > 0 && precision < 19 {
		lim := new(big.Int).Sub(bigPow10(precision), big.NewInt(1))
		negLim := new(big.Int).Neg(lim)
		if negLim.Cmp(minV) > 0 {
			minV = negLim
		}
		if lim.Cmp(maxV) < 0 {
			maxV = lim
		}
	}
	if v.Cmp(minV) < 0 {
		if policy == ir.OverflowSaturating {
			return FixedVal(minV.Int64(), scale, precision, rounding), nil
		}
		return Value{}, newErr(ErrOverflow, sp, "%s Fixed<%d,%d> underflow: %s", op, scale, precision, v.String())
	}
	if v.Cmp(maxV) > 0 {
		if policy == ir.OverflowSaturating {
			return FixedVal(maxV.Int64(), scale, precision, rounding), nil
		}
		return Value{}, newErr(ErrOverflow, sp, "%s Fixed<%d,%d> overflow: %s", op, scale, precision, v.String())
	}
	return FixedVal(v.Int64(), scale, precision, rounding), nil
}

// divRoundBig computes num / den (den != 0) rounded according to mode, returning (quotient, exact).
func divRoundBig(num, den *big.Int, mode ir.RoundingMode) (*big.Int, bool) {
	if mode == "" {
		mode = ir.RoundHalfEven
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
	case ir.RoundTrunc:
		inc = false
	case ir.RoundFloor:
		if neg {
			q.Sub(q, big.NewInt(1))
		}
		return q, false
	case ir.RoundCeil:
		if !neg {
			q.Add(q, big.NewInt(1))
		}
		return q, false
	case ir.RoundHalfUp:
		inc = cmpHalf >= 0
	case ir.RoundHalfEven:
		if cmpHalf > 0 {
			inc = true
		} else if cmpHalf == 0 {
			// Tie: round to even.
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

func checkFloatResult(prog *ir.Program, f float64, policy ir.Float64Policy, sp ir.Span, op string) (Value, error) {
	if prog != nil && !prog.Profile.AllowFloat64 {
		return Value{}, newErr(ErrFloatPolicy, sp, "%s: Float64 disabled in profile", op)
	}
	if math.IsNaN(f) {
		switch policy.NaN {
		case ir.NaNReject:
			return Value{}, newErr(ErrFloatPolicy, sp, "%s produced NaN under NaN=reject policy", op)
		case ir.NaNCanonical:
			return Float64Val(math.Float64frombits(CanonicalNaNBits), policy), nil
		case ir.NaNAllow:
			return Float64Val(f, policy), nil
		default:
			return Value{}, newErr(ErrFloatPolicy, sp, "%s produced NaN under unspecified NaN policy", op)
		}
	}
	if math.IsInf(f, 0) {
		if policy.Inf == ir.InfReject || policy.Inf == "" {
			return Value{}, newErr(ErrFloatPolicy, sp, "%s produced Inf under Inf=reject policy", op)
		}
		return Float64Val(f, policy), nil
	}
	return Float64Val(f, policy), nil
}

func evalUnary(prog *ir.Program, op ir.UnaryOp, policy ir.OverflowPolicy, val Value, sp ir.Span) (Value, error) {
	if policy == "" {
		policy = ir.OverflowChecked
	}
	switch op {
	case ir.OpNot:
		if val.Kind != ValBool {
			return Value{}, newErr(ErrTypeMismatch, sp, "not expects Bool, got %s", val.Kind)
		}
		return BoolVal(!val.BoolVal), nil
	case ir.OpNeg:
		switch val.Kind {
		case ValInt:
			res := new(big.Int).Neg(big.NewInt(val.IntVal))
			return fitSignedBig(res, val.Width, policy, sp, "neg")
		case ValFixed:
			res := new(big.Int).Neg(big.NewInt(val.IntVal))
			return fitFixedBig(res, val.Scale, val.Precision, val.Rounding, policy, sp, "neg")
		case ValFloat64:
			return checkFloatResult(prog, -val.FloatVal, val.FloatPolicy, sp, "neg")
		case ValDuration:
			if val.IntVal == math.MinInt64 {
				if policy == ir.OverflowSaturating {
					return DurationVal(math.MaxInt64, val.TimeUnit), nil
				}
				return Value{}, newErr(ErrOverflow, sp, "duration negation overflow on MinInt64")
			}
			return DurationVal(-val.IntVal, val.TimeUnit), nil
		default:
			return Value{}, newErr(ErrTypeMismatch, sp, "neg unsupported on %s", val.Kind)
		}
	case ir.OpAbs:
		switch val.Kind {
		case ValInt:
			res := new(big.Int).Abs(big.NewInt(val.IntVal))
			return fitSignedBig(res, val.Width, policy, sp, "abs")
		case ValFixed:
			res := new(big.Int).Abs(big.NewInt(val.IntVal))
			return fitFixedBig(res, val.Scale, val.Precision, val.Rounding, policy, sp, "abs")
		case ValFloat64:
			return checkFloatResult(prog, math.Abs(val.FloatVal), val.FloatPolicy, sp, "abs")
		case ValDuration:
			if val.IntVal == math.MinInt64 {
				if policy == ir.OverflowSaturating {
					return DurationVal(math.MaxInt64, val.TimeUnit), nil
				}
				return Value{}, newErr(ErrOverflow, sp, "duration abs overflow on MinInt64")
			}
			if val.IntVal < 0 {
				return DurationVal(-val.IntVal, val.TimeUnit), nil
			}
			return val, nil
		default:
			return Value{}, newErr(ErrTypeMismatch, sp, "abs unsupported on %s", val.Kind)
		}
	case ir.OpBitNot:
		switch val.Kind {
		case ValInt:
			switch val.Width {
			case ir.TypeInt8:
				return Int8Val(^int8(val.IntVal)), nil
			case ir.TypeInt16:
				return Int16Val(^int16(val.IntVal)), nil
			case ir.TypeInt32:
				return Int32Val(^int32(val.IntVal)), nil
			default:
				return Int64Val(^val.IntVal), nil
			}
		case ValUInt:
			switch val.Width {
			case ir.TypeUInt8:
				return UInt8Val(^uint8(val.UintVal)), nil
			case ir.TypeUInt16:
				return UInt16Val(^uint16(val.UintVal)), nil
			case ir.TypeUInt32:
				return UInt32Val(^uint32(val.UintVal)), nil
			default:
				return UInt64Val(^val.UintVal), nil
			}
		default:
			return Value{}, newErr(ErrTypeMismatch, sp, "bit_not unsupported on %s", val.Kind)
		}
	case ir.OpFloatIsNaN:
		if val.Kind != ValFloat64 {
			return Value{}, newErr(ErrTypeMismatch, sp, "float_isnan expects Float64, got %s", val.Kind)
		}
		return BoolVal(math.IsNaN(val.FloatVal)), nil
	case ir.OpFloatIsInf:
		if val.Kind != ValFloat64 {
			return Value{}, newErr(ErrTypeMismatch, sp, "float_isinf expects Float64, got %s", val.Kind)
		}
		return BoolVal(math.IsInf(val.FloatVal, 0)), nil
	default:
		return Value{}, newErr(ErrTypeMismatch, sp, "unknown unary op %q", op)
	}
}

func evalBinaryValues(prog *ir.Program, op ir.BinOp, policy ir.OverflowPolicy, rounding ir.RoundingMode, left, right Value, sp ir.Span) (Value, error) {
	if policy == "" {
		policy = ir.OverflowChecked
	}
	switch op {
	case ir.OpEq:
		eq, err := EqualValue(left, right)
		if err != nil {
			return Value{}, err
		}
		return BoolVal(eq), nil
	case ir.OpNe:
		eq, err := EqualValue(left, right)
		if err != nil {
			return Value{}, err
		}
		return BoolVal(!eq), nil
	case ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe:
		if left.Kind == ValFloat64 && right.Kind == ValFloat64 {
			if (math.IsNaN(left.FloatVal) || math.IsNaN(right.FloatVal)) &&
				(left.FloatPolicy.NaN == ir.NaNAllow || right.FloatPolicy.NaN == ir.NaNAllow) {
				return BoolVal(false), nil
			}
		}
		c, err := CompareValue(left, right)
		if err != nil {
			return Value{}, err
		}
		switch op {
		case ir.OpLt:
			return BoolVal(c < 0), nil
		case ir.OpLe:
			return BoolVal(c <= 0), nil
		case ir.OpGt:
			return BoolVal(c > 0), nil
		case ir.OpGe:
			return BoolVal(c >= 0), nil
		}
	case ir.OpBitAnd, ir.OpBitOr, ir.OpBitXor:
		return evalBitwiseBin(op, left, right, sp)
	case ir.OpShl, ir.OpShr:
		return evalShiftBin(op, left, right, sp)
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod:
		return evalArithBin(prog, op, policy, rounding, left, right, sp)
	}
	return Value{}, newErr(ErrTypeMismatch, sp, "unsupported binary op %q", op)
}

func evalBitwiseBin(op ir.BinOp, left, right Value, sp ir.Span) (Value, error) {
	if left.Kind != right.Kind || left.Width != right.Width {
		return Value{}, newErr(ErrTypeMismatch, sp, "bitwise %s operand mismatch (%s/%s vs %s/%s)", op, left.Kind, left.Width, right.Kind, right.Width)
	}
	switch left.Kind {
	case ValInt:
		var r int64
		switch op {
		case ir.OpBitAnd:
			r = left.IntVal & right.IntVal
		case ir.OpBitOr:
			r = left.IntVal | right.IntVal
		case ir.OpBitXor:
			r = left.IntVal ^ right.IntVal
		}
		switch left.Width {
		case ir.TypeInt8:
			return Int8Val(int8(r)), nil
		case ir.TypeInt16:
			return Int16Val(int16(r)), nil
		case ir.TypeInt32:
			return Int32Val(int32(r)), nil
		default:
			return Int64Val(r), nil
		}
	case ValUInt:
		var r uint64
		switch op {
		case ir.OpBitAnd:
			r = left.UintVal & right.UintVal
		case ir.OpBitOr:
			r = left.UintVal | right.UintVal
		case ir.OpBitXor:
			r = left.UintVal ^ right.UintVal
		}
		switch left.Width {
		case ir.TypeUInt8:
			return UInt8Val(uint8(r)), nil
		case ir.TypeUInt16:
			return UInt16Val(uint16(r)), nil
		case ir.TypeUInt32:
			return UInt32Val(uint32(r)), nil
		default:
			return UInt64Val(r), nil
		}
	default:
		return Value{}, newErr(ErrTypeMismatch, sp, "bitwise %s requires integer operands", op)
	}
}

func evalShiftBin(op ir.BinOp, left, right Value, sp ir.Span) (Value, error) {
	var shift uint64
	switch right.Kind {
	case ValUInt:
		shift = right.UintVal
	case ValInt:
		if right.IntVal < 0 {
			return Value{}, newErr(ErrShiftOutOfRange, sp, "negative shift count %d", right.IntVal)
		}
		shift = uint64(right.IntVal)
	default:
		return Value{}, newErr(ErrTypeMismatch, sp, "shift count must be integer, got %s", right.Kind)
	}

	switch left.Kind {
	case ValInt:
		_, _, bw, ok := signedBounds(left.Width)
		if !ok {
			return Value{}, newErr(ErrTypeMismatch, sp, "invalid int width %s", left.Width)
		}
		if shift >= bw {
			return Value{}, newErr(ErrShiftOutOfRange, sp, "shift count %d >= bit width %d", shift, bw)
		}
		if op == ir.OpShl {
			switch left.Width {
			case ir.TypeInt8:
				return Int8Val(int8(uint8(left.IntVal) << shift)), nil
			case ir.TypeInt16:
				return Int16Val(int16(uint16(left.IntVal) << shift)), nil
			case ir.TypeInt32:
				return Int32Val(int32(uint32(left.IntVal) << shift)), nil
			default:
				return Int64Val(int64(uint64(left.IntVal) << shift)), nil
			}
		}
		switch left.Width {
		case ir.TypeInt8:
			return Int8Val(int8(left.IntVal) >> shift), nil
		case ir.TypeInt16:
			return Int16Val(int16(left.IntVal) >> shift), nil
		case ir.TypeInt32:
			return Int32Val(int32(left.IntVal) >> shift), nil
		default:
			return Int64Val(left.IntVal >> shift), nil
		}
	case ValUInt:
		_, bw, ok := unsignedBounds(left.Width)
		if !ok {
			return Value{}, newErr(ErrTypeMismatch, sp, "invalid uint width %s", left.Width)
		}
		if shift >= bw {
			return Value{}, newErr(ErrShiftOutOfRange, sp, "shift count %d >= bit width %d", shift, bw)
		}
		if op == ir.OpShl {
			switch left.Width {
			case ir.TypeUInt8:
				return UInt8Val(uint8(left.UintVal) << shift), nil
			case ir.TypeUInt16:
				return UInt16Val(uint16(left.UintVal) << shift), nil
			case ir.TypeUInt32:
				return UInt32Val(uint32(left.UintVal) << shift), nil
			default:
				return UInt64Val(left.UintVal << shift), nil
			}
		}
		switch left.Width {
		case ir.TypeUInt8:
			return UInt8Val(uint8(left.UintVal) >> shift), nil
		case ir.TypeUInt16:
			return UInt16Val(uint16(left.UintVal) >> shift), nil
		case ir.TypeUInt32:
			return UInt32Val(uint32(left.UintVal) >> shift), nil
		default:
			return UInt64Val(left.UintVal >> shift), nil
		}
	default:
		return Value{}, newErr(ErrTypeMismatch, sp, "shift requires integer LHS, got %s", left.Kind)
	}
}

func evalArithBin(prog *ir.Program, op ir.BinOp, policy ir.OverflowPolicy, rounding ir.RoundingMode, left, right Value, sp ir.Span) (Value, error) {
	if left.Kind != right.Kind {
		return Value{}, newErr(ErrTypeMismatch, sp, "arithmetic %s operand mismatch %s vs %s", op, left.Kind, right.Kind)
	}
	switch left.Kind {
	case ValInt:
		if left.Width != right.Width {
			return Value{}, newErr(ErrTypeMismatch, sp, "signed int width mismatch %s vs %s", left.Width, right.Width)
		}
		a := big.NewInt(left.IntVal)
		b := big.NewInt(right.IntVal)
		var res *big.Int
		switch op {
		case ir.OpAdd:
			res = new(big.Int).Add(a, b)
		case ir.OpSub:
			res = new(big.Int).Sub(a, b)
		case ir.OpMul:
			res = new(big.Int).Mul(a, b)
		case ir.OpDiv:
			if right.IntVal == 0 {
				return Value{}, newErr(ErrDivByZero, sp, "integer division by zero")
			}
			q, rem := new(big.Int).QuoRem(a, b, new(big.Int))
			if policy == ir.OverflowExact && rem.Sign() != 0 {
				return Value{}, newErr(ErrOverflow, sp, "inexact integer division %d / %d under exact policy", left.IntVal, right.IntVal)
			}
			res = q
		case ir.OpMod:
			if right.IntVal == 0 {
				return Value{}, newErr(ErrDivByZero, sp, "integer modulo by zero")
			}
			_, rem := new(big.Int).QuoRem(a, b, new(big.Int))
			res = rem
		}
		return fitSignedBig(res, left.Width, policy, sp, string(op))

	case ValUInt:
		if left.Width != right.Width {
			return Value{}, newErr(ErrTypeMismatch, sp, "unsigned int width mismatch %s vs %s", left.Width, right.Width)
		}
		a := new(big.Int).SetUint64(left.UintVal)
		b := new(big.Int).SetUint64(right.UintVal)
		var res *big.Int
		switch op {
		case ir.OpAdd:
			res = new(big.Int).Add(a, b)
		case ir.OpSub:
			res = new(big.Int).Sub(a, b)
		case ir.OpMul:
			res = new(big.Int).Mul(a, b)
		case ir.OpDiv:
			if right.UintVal == 0 {
				return Value{}, newErr(ErrDivByZero, sp, "unsigned integer division by zero")
			}
			q, rem := new(big.Int).QuoRem(a, b, new(big.Int))
			if policy == ir.OverflowExact && rem.Sign() != 0 {
				return Value{}, newErr(ErrOverflow, sp, "inexact unsigned division %d / %d under exact policy", left.UintVal, right.UintVal)
			}
			res = q
		case ir.OpMod:
			if right.UintVal == 0 {
				return Value{}, newErr(ErrDivByZero, sp, "unsigned integer modulo by zero")
			}
			_, rem := new(big.Int).QuoRem(a, b, new(big.Int))
			res = rem
		}
		return fitUnsignedBig(res, left.Width, policy, sp, string(op))

	case ValFixed:
		if left.Scale != right.Scale {
			return Value{}, newErr(ErrTypeMismatch, sp, "Fixed scale mismatch %d vs %d", left.Scale, right.Scale)
		}
		rm := rounding
		if rm == "" {
			rm = left.Rounding
		}
		if rm == "" {
			rm = ir.RoundHalfEven
		}
		prec := left.Precision
		if right.Precision > 0 && (prec == 0 || right.Precision < prec) {
			prec = right.Precision
		}
		a := big.NewInt(left.IntVal)
		b := big.NewInt(right.IntVal)
		scaleFactor := bigPow10(left.Scale)
		var res *big.Int
		switch op {
		case ir.OpAdd:
			res = new(big.Int).Add(a, b)
		case ir.OpSub:
			res = new(big.Int).Sub(a, b)
		case ir.OpMul:
			prod := new(big.Int).Mul(a, b)
			q, exact := divRoundBig(prod, scaleFactor, rm)
			if policy == ir.OverflowExact && !exact {
				return Value{}, newErr(ErrOverflow, sp, "inexact Fixed multiplication under exact policy")
			}
			res = q
		case ir.OpDiv:
			if right.IntVal == 0 {
				return Value{}, newErr(ErrDivByZero, sp, "Fixed division by zero")
			}
			num := new(big.Int).Mul(a, scaleFactor)
			q, exact := divRoundBig(num, b, rm)
			if policy == ir.OverflowExact && !exact {
				return Value{}, newErr(ErrOverflow, sp, "inexact Fixed division under exact policy")
			}
			res = q
		case ir.OpMod:
			if right.IntVal == 0 {
				return Value{}, newErr(ErrDivByZero, sp, "Fixed modulo by zero")
			}
			_, rem := new(big.Int).QuoRem(a, b, new(big.Int))
			res = rem
		}
		return fitFixedBig(res, left.Scale, prec, rm, policy, sp, string(op))

	case ValFloat64:
		fp := left.FloatPolicy
		var res float64
		switch op {
		case ir.OpAdd:
			res = left.FloatVal + right.FloatVal
		case ir.OpSub:
			res = left.FloatVal - right.FloatVal
		case ir.OpMul:
			res = left.FloatVal * right.FloatVal
		case ir.OpDiv:
			if right.FloatVal == 0 {
				if fp.Inf == ir.InfReject || (left.FloatVal == 0 && fp.NaN == ir.NaNReject) {
					return Value{}, newErr(ErrDivByZero, sp, "Float64 division by zero rejected under policy")
				}
			}
			res = left.FloatVal / right.FloatVal
		case ir.OpMod:
			return Value{}, newErr(ErrTypeMismatch, sp, "modulo unsupported on Float64")
		}
		return checkFloatResult(prog, res, fp, sp, string(op))

	default:
		return Value{}, newErr(ErrTypeMismatch, sp, "arithmetic %s unsupported on %s", op, left.Kind)
	}
}

func evalCastValue(prog *ir.Program, val Value, targetType *ir.Type, policy ir.OverflowPolicy, rounding ir.RoundingMode, sp ir.Span) (Value, error) {
	rt := resolveNamed(prog, targetType)
	if rt == nil {
		return Value{}, newErr(ErrTypeMismatch, sp, "cast requires resolved target type")
	}
	if rt.Kind == ir.TypeResult {
		okVal, err := castPlain(prog, val, rt.Elem, policy, rounding, sp)
		if err != nil {
			code, _ := ErrCodeOf(err)
			if code == "" {
				code = ErrBoundsViolation
			}
			return ResultErr(makeErrorValue(prog, rt.Err, code, err.Error())), nil
		}
		return ResultOk(okVal), nil
	}
	return castPlain(prog, val, rt, policy, rounding, sp)
}

func castPlain(prog *ir.Program, val Value, targetType *ir.Type, policy ir.OverflowPolicy, rounding ir.RoundingMode, sp ir.Span) (Value, error) {
	rt := resolveNamed(prog, targetType)
	if rt == nil {
		return Value{}, newErr(ErrTypeMismatch, sp, "cast target type unresolved")
	}
	if policy == "" {
		policy = ir.OverflowChecked
	}

	// Same-kind bounded container / string / bytes cast.
	switch rt.Kind {
	case ir.TypeUtf8, ir.TypeBytes, ir.TypeSeq, ir.TypeMap, ir.TypeSet, ir.TypeQueue, ir.TypePQueue:
		return ValidateValue(prog, rt, val, "cast", sp)
	case ir.TypeTimestamp:
		if val.Kind != ValTimestamp {
			return Value{}, newErr(ErrTypeMismatch, sp, "cannot cast %s to Timestamp", val.Kind)
		}
		v, err := convertTimeUnit(val.IntVal, val.TimeUnit, rt.Unit, sp)
		if err != nil {
			return Value{}, err
		}
		return TimestampVal(v, rt.Unit), nil
	case ir.TypeDuration:
		if val.Kind != ValDuration {
			return Value{}, newErr(ErrTypeMismatch, sp, "cannot cast %s to Duration", val.Kind)
		}
		v, err := convertTimeUnit(val.IntVal, val.TimeUnit, rt.Unit, sp)
		if err != nil {
			return Value{}, err
		}
		return DurationVal(v, rt.Unit), nil
	}

	// Numeric-to-numeric casts.
	if ir.IsNumeric(rt) {
		return castNumeric(prog, val, rt, policy, rounding, sp)
	}
	// Identity cast for other types.
	return ValidateValue(prog, rt, val, "cast", sp)
}

func castNumeric(prog *ir.Program, val Value, rt *ir.Type, policy ir.OverflowPolicy, rounding ir.RoundingMode, sp ir.Span) (Value, error) {
	// A Fixed target names the rounding; otherwise the type being cast does.
	rm := rounding
	if rm == "" {
		switch {
		case rt.Kind == ir.TypeFixed:
			rm = rt.Rounding
		case val.Kind == ValFixed:
			rm = val.Rounding
		case val.Kind == ValFloat64:
			rm = val.FloatPolicy.Rounding
		}
	}
	if rm == "" {
		rm = ir.RoundHalfEven
	}

	// Extract rational representation (num / den) for Int/UInt/Fixed, or handle Float64 explicitly.
	if val.Kind == ValFloat64 {
		if rt.Kind == ir.TypeFloat64 {
			fp := ir.DefaultFloat64Policy()
			if rt.Float != nil {
				fp = *rt.Float
			}
			return checkFloatResult(prog, val.FloatVal, fp, sp, "cast")
		}
		if math.IsNaN(val.FloatVal) || math.IsInf(val.FloatVal, 0) {
			return Value{}, newErr(ErrFloatPolicy, sp, "cannot cast non-finite Float64 (%v) to %s", val.FloatVal, rt.Kind)
		}
		rat := new(big.Rat).SetFloat64(val.FloatVal)
		if rat == nil {
			return Value{}, newErr(ErrFloatPolicy, sp, "cannot represent Float64 %v as exact rational", val.FloatVal)
		}
		return rationalToNumeric(prog, rat, rt, policy, rm, sp)
	}

	var rat *big.Rat
	switch val.Kind {
	case ValInt:
		rat = new(big.Rat).SetInt(big.NewInt(val.IntVal))
	case ValUInt:
		rat = new(big.Rat).SetInt(new(big.Int).SetUint64(val.UintVal))
	case ValFixed:
		rat = new(big.Rat).SetFrac(big.NewInt(val.IntVal), bigPow10(val.Scale))
	default:
		return Value{}, newErr(ErrTypeMismatch, sp, "cannot cast %s to numeric %s", val.Kind, rt.Kind)
	}
	return rationalToNumeric(prog, rat, rt, policy, rm, sp)
}

func rationalToNumeric(prog *ir.Program, rat *big.Rat, rt *ir.Type, policy ir.OverflowPolicy, rm ir.RoundingMode, sp ir.Span) (Value, error) {
	switch {
	case ir.IsSignedInt(rt):
		q, exact := divRoundBig(rat.Num(), rat.Denom(), rm)
		if policy == ir.OverflowExact && !exact {
			return Value{}, newErr(ErrOverflow, sp, "inexact numeric cast to %s under exact policy", rt.Kind)
		}
		return fitSignedBig(q, rt.Kind, policy, sp, "cast")
	case ir.IsUInt(rt):
		q, exact := divRoundBig(rat.Num(), rat.Denom(), rm)
		if policy == ir.OverflowExact && !exact {
			return Value{}, newErr(ErrOverflow, sp, "inexact numeric cast to %s under exact policy", rt.Kind)
		}
		return fitUnsignedBig(q, rt.Kind, policy, sp, "cast")
	case rt.Kind == ir.TypeFixed:
		scaledNum := new(big.Int).Mul(rat.Num(), bigPow10(rt.Scale))
		q, exact := divRoundBig(scaledNum, rat.Denom(), rm)
		if policy == ir.OverflowExact && !exact {
			return Value{}, newErr(ErrOverflow, sp, "inexact numeric cast to Fixed<%d> under exact policy", rt.Scale)
		}
		return fitFixedBig(q, rt.Scale, rt.Precision, rm, policy, sp, "cast")
	case rt.Kind == ir.TypeFloat64:
		fp := ir.DefaultFloat64Policy()
		if rt.Float != nil {
			fp = *rt.Float
		}
		f, _ := rat.Float64()
		return checkFloatResult(prog, f, fp, sp, "cast")
	default:
		return Value{}, newErr(ErrTypeMismatch, sp, "unsupported numeric target %s", rt.Kind)
	}
}
