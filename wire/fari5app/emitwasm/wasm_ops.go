package emitwasm

import (
	"encoding/binary"
	"math"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

const canonicalNaNBits uint64 = 0x7ff8000000000000

func wasmUint(b []byte, n int) []byte { return binary.AppendUvarint(b, uint64(n)) }

func wasmBlock(b []byte, id byte, payload []byte) []byte {
	b = append(b, id)
	b = wasmUint(b, len(payload))
	return append(b, payload...)
}

func appendSleb128(b []byte, v int64) []byte {
	for {
		by := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && (by&0x40) == 0) || (v == -1 && (by&0x40) != 0) {
			return append(b, by)
		}
		b = append(b, by|0x80)
	}
}

func appendI32Const(b []byte, v int32) []byte {
	return appendSleb128(append(b, 0x41), int64(v))
}

func appendI64Const(b []byte, v int64) []byte {
	return appendSleb128(append(b, 0x42), v)
}

func appendF64Const(b []byte, v float64) []byte {
	return binary.LittleEndian.AppendUint64(append(b, 0x44), math.Float64bits(v))
}

func (f *w5FnCompiler) emitCanonicalNarrow(ty *ir.Type) {
	if ty == nil {
		return
	}
	switch ty.Kind {
	case ir.TypeInt8:
		f.code = appendI32Const(f.code, 24)
		f.emitOp(0x74)
		f.code = appendI32Const(f.code, 24)
		f.emitOp(0x75)
	case ir.TypeInt16:
		f.code = appendI32Const(f.code, 16)
		f.emitOp(0x74)
		f.code = appendI32Const(f.code, 16)
		f.emitOp(0x75)
	case ir.TypeUInt8:
		f.code = appendI32Const(f.code, 0xff)
		f.emitOp(0x71)
	case ir.TypeUInt16:
		f.code = appendI32Const(f.code, 0xffff)
		f.emitOp(0x71)
	}
}

func intBitWidth(ty *ir.Type) uint64 {
	if ty == nil {
		return 64
	}
	switch ty.Kind {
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

func (f *w5FnCompiler) emitFloatGuard(ty *ir.Type) {
	pol := f.c.effectiveFloatPolicy(ty)
	xLoc := f.allocLocal(wasmTypeF64)
	f.emitLocalTee(xLoc)
	f.emitLocalGet(xLoc)
	f.emitOp(0x62, 0x04, 0x40) // f64.ne (NaN != NaN); if
	switch pol.NaN {
	case ir.NaNCanonical:
		f.code = appendF64Const(f.code, math.Float64frombits(canonicalNaNBits))
		f.emitLocalSet(xLoc)
	case ir.NaNAllow:
	default: // NaNReject
		f.emitTrap(errFloatPolicy)
	}
	f.emitOp(0x0b)
	if pol.Inf != ir.InfAllow {
		f.emitLocalGet(xLoc)
		f.emitOp(0x99) // f64.abs
		f.code = appendF64Const(f.code, math.Inf(1))
		f.emitOp(0x61, 0x04, 0x40) // == +Inf; if
		f.emitTrap(errFloatPolicy)
		f.emitOp(0x0b)
	}
	f.emitLocalGet(xLoc)
}

// emitFloatDivGuard traps on a zero divisor when the policy refuses what the
// division would give. It leaves both operands on the stack.
func (f *w5FnCompiler) emitFloatDivGuard(ty *ir.Type) {
	pol := f.c.effectiveFloatPolicy(ty)
	if pol.Inf == ir.InfAllow && pol.NaN != ir.NaNReject {
		return
	}
	a, b := f.allocLocal(wasmTypeF64), f.allocLocal(wasmTypeF64)
	isZero := func(loc int) {
		f.emitLocalGet(loc)
		f.code = appendF64Const(f.code, 0)
		f.emitOp(0x61)
	}
	f.emitLocalSet(b)
	f.emitLocalSet(a)
	isZero(b)
	if pol.Inf == ir.InfAllow { // only 0/0 is refused
		isZero(a)
		f.emitOp(0x71)
	}
	f.emitOp(0x04, 0x40)
	f.emitTrap(errDivByZero)
	f.emitOp(0x0b)
	f.emitLocalGet(a)
	f.emitLocalGet(b)
}

// emitFixedPrecision holds the Fixed on the stack to its declared digits.
func (f *w5FnCompiler) emitFixedPrecision(ty *ir.Type, policy ir.OverflowPolicy) {
	most := int64(limitsOf(ty).pos)
	loc := f.allocLocal(wasmTypeI64)
	f.emitLocalSet(loc)
	for _, side := range []struct {
		limit   int64
		outside byte
	}{{most, 0x55}, {-most, 0x53}} { // i64.gt_s, i64.lt_s
		f.emitLocalGet(loc)
		f.code = appendI64Const(f.code, side.limit)
		f.emitOp(side.outside, 0x04, 0x40)
		if policy == ir.OverflowSaturating {
			f.code = appendI64Const(f.code, side.limit)
			f.emitLocalSet(loc)
		} else {
			f.emitTrap(errOverflow)
		}
		f.emitOp(0x0b)
	}
	f.emitLocalGet(loc)
}

func (f *w5FnCompiler) emitConst(e *ir.Expr) error {
	ty := f.c.resolveType(f.inferType(e))
	switch e.ConstKind {
	case ir.ConstUnit:
		return nil
	case ir.ConstBool:
		if e.BoolVal {
			f.code = appendI32Const(f.code, 1)
		} else {
			f.code = appendI32Const(f.code, 0)
		}
	case ir.ConstInt:
		wt, err := f.c.valType(ty, e.Span)
		if err != nil {
			return err
		}
		if wt == wasmTypeI32 {
			f.code = appendI32Const(f.code, int32(e.IntVal))
			f.emitCanonicalNarrow(ty)
		} else {
			f.code = appendI64Const(f.code, e.IntVal)
		}
	case ir.ConstUInt:
		wt, err := f.c.valType(ty, e.Span)
		if err != nil {
			return err
		}
		if wt == wasmTypeI32 {
			f.code = appendI32Const(f.code, int32(e.UintVal))
			f.emitCanonicalNarrow(ty)
		} else {
			f.code = appendI64Const(f.code, int64(e.UintVal))
		}
	case ir.ConstFixed, ir.ConstTimestamp, ir.ConstDuration:
		f.code = appendI64Const(f.code, e.IntVal)
	case ir.ConstFloat64:
		f.code = appendF64Const(f.code, e.FloatVal)
		f.emitFloatGuard(ty)
	case ir.ConstString:
		f.code = appendI32Const(f.code, f.c.internBytes([]byte(e.StrVal)))
	case ir.ConstBytes:
		f.code = appendI32Const(f.code, f.c.internBytes(e.BytesVal))
	default:
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support constant kind %q", e.ConstKind).WithTarget(targetName)
	}
	return nil
}

func (f *w5FnCompiler) emitUnary(e *ir.Expr) error {
	val := e.Value
	if val == nil && len(e.Args) > 0 {
		val = e.Args[0]
	}
	ty := f.c.resolveType(f.inferType(val))
	wt, err := f.c.valType(ty, e.Span)
	if err != nil {
		return err
	}
	if err := f.emitExpr(val, wt); err != nil {
		return err
	}
	sat := e.Overflow == ir.OverflowSaturating
	switch e.UnaryOp {
	case ir.OpNot:
		f.emitOp(0x45)
	case ir.OpBitNot:
		if wt == wasmTypeI32 {
			f.code = appendI32Const(f.code, -1)
			f.emitOp(0x73)
			f.emitCanonicalNarrow(ty)
		} else {
			f.code = appendI64Const(f.code, -1)
			f.emitOp(0x85)
		}
	case ir.OpNeg:
		if wt == wasmTypeF64 {
			f.emitOp(0x9a)
			f.emitFloatGuard(ty)
			return nil
		}
		f.emitSignedMinCheckNegAbs(ty, wt, sat, true)
	case ir.OpAbs:
		if wt == wasmTypeF64 {
			f.emitOp(0x99)
			f.emitFloatGuard(ty)
			return nil
		}
		f.emitSignedMinCheckNegAbs(ty, wt, sat, false)
	case ir.OpFloatIsNaN:
		loc := f.allocLocal(wasmTypeF64)
		f.emitLocalTee(loc)
		f.emitLocalGet(loc)
		f.emitOp(0x62)
	case ir.OpFloatIsInf:
		f.emitOp(0x99)
		f.code = appendF64Const(f.code, math.Inf(1))
		f.emitOp(0x61)
	default:
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support unary op %q", e.UnaryOp).WithTarget(targetName)
	}
	return nil
}

func (f *w5FnCompiler) emitSignedMinCheckNegAbs(ty *ir.Type, wt wasmValType, sat, isNeg bool) {
	if wt == wasmTypeI32 {
		lo, hi := signedRangeBounds(ty)
		loc := f.allocLocal(wasmTypeI32)
		f.emitLocalTee(loc)
		f.code = appendI32Const(f.code, int32(lo))
		f.emitOp(0x46, 0x04, byte(wasmTypeI32)) // loc == min
		if sat {
			f.code = appendI32Const(f.code, int32(hi))
		} else {
			f.emitTrap(errOverflow)
		}
		f.emitOp(0x05)
		if isNeg {
			f.code = appendI32Const(f.code, 0)
			f.emitLocalGet(loc)
			f.emitOp(0x6b)
		} else {
			f.emitLocalGet(loc)
			f.code = appendI32Const(f.code, 0)
			f.emitOp(0x48, 0x04, byte(wasmTypeI32))
			f.code = appendI32Const(f.code, 0)
			f.emitLocalGet(loc)
			f.emitOp(0x6b, 0x05)
			f.emitLocalGet(loc)
			f.emitOp(0x0b)
		}
		f.emitOp(0x0b)
		return
	}
	loc := f.allocLocal(wasmTypeI64)
	f.emitLocalTee(loc)
	f.code = appendI64Const(f.code, math.MinInt64)
	f.emitOp(0x51, 0x04, byte(wasmTypeI64))
	if sat {
		f.code = appendI64Const(f.code, math.MaxInt64)
	} else {
		f.emitTrap(errOverflow)
	}
	f.emitOp(0x05)
	if isNeg {
		f.code = appendI64Const(f.code, 0)
		f.emitLocalGet(loc)
		f.emitOp(0x7d)
	} else {
		f.emitLocalGet(loc)
		f.code = appendI64Const(f.code, 0)
		f.emitOp(0x53, 0x04, byte(wasmTypeI64))
		f.code = appendI64Const(f.code, 0)
		f.emitLocalGet(loc)
		f.emitOp(0x7d, 0x05)
		f.emitLocalGet(loc)
		f.emitOp(0x0b)
	}
	f.emitOp(0x0b)
}

func (f *w5FnCompiler) emitBinary(e *ir.Expr) error {
	switch e.BinOp {
	case ir.OpAnd:
		if err := f.emitExpr(e.Left, wasmTypeI32); err != nil {
			return err
		}
		f.emitOp(0x04, byte(wasmTypeI32))
		f.labels++
		if err := f.emitExpr(e.Right, wasmTypeI32); err != nil {
			return err
		}
		f.emitOp(0x05)
		f.code = appendI32Const(f.code, 0)
		f.labels--
		f.emitOp(0x0b)
		return nil
	case ir.OpOr:
		if err := f.emitExpr(e.Left, wasmTypeI32); err != nil {
			return err
		}
		f.emitOp(0x04, byte(wasmTypeI32))
		f.labels++
		f.code = appendI32Const(f.code, 1)
		f.emitOp(0x05)
		if err := f.emitExpr(e.Right, wasmTypeI32); err != nil {
			return err
		}
		f.labels--
		f.emitOp(0x0b)
		return nil
	case ir.OpShl, ir.OpShr:
		return f.emitShift(e)
	}

	lt := f.c.resolveType(f.inferType(e.Left))
	wt, err := f.c.valType(lt, e.Span)
	if err != nil {
		return err
	}
	if wt == wasmTypeVoid { // equal, once both sides have run
		if err := f.emitExpr(e.Left, wt); err != nil {
			return err
		}
		if err := f.emitExpr(e.Right, wt); err != nil {
			return err
		}
		if e.BinOp == ir.OpEq || e.BinOp == ir.OpLe || e.BinOp == ir.OpGe {
			f.code = appendI32Const(f.code, 1)
		} else {
			f.code = appendI32Const(f.code, 0)
		}
		return nil
	}

	// Equality on memory-backed types must be structural/bytewise, never raw pointer equality.
	if (e.BinOp == ir.OpEq || e.BinOp == ir.OpNe) && (lt.Kind == ir.TypeUtf8 || lt.Kind == ir.TypeBytes) {
		if err := f.emitExpr(e.Left, wasmTypeI32); err != nil {
			return err
		}
		if err := f.emitExpr(e.Right, wasmTypeI32); err != nil {
			return err
		}
		f.code = wasmUint(append(f.code, 0x10), f.c.eqFunc)
		if e.BinOp == ir.OpNe {
			f.emitOp(0x45)
		}
		return nil
	}
	if isHeapComposite(lt, f.c) {
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support binary op %q on %s", e.BinOp, lt.Kind).WithTarget(targetName)
	}

	if err := f.emitExpr(e.Left, wt); err != nil {
		return err
	}
	if err := f.emitExpr(e.Right, wt); err != nil {
		return err
	}

	if wt == wasmTypeF64 {
		switch e.BinOp {
		case ir.OpAdd:
			f.emitOp(0xa0)
			f.emitFloatGuard(lt)
		case ir.OpSub:
			f.emitOp(0xa1)
			f.emitFloatGuard(lt)
		case ir.OpMul:
			f.emitOp(0xa2)
			f.emitFloatGuard(lt)
		case ir.OpDiv:
			f.emitFloatDivGuard(lt)
			f.emitOp(0xa3)
			f.emitFloatGuard(lt)
		case ir.OpEq:
			f.emitOp(0x61)
		case ir.OpNe:
			f.emitOp(0x62)
		case ir.OpLt:
			f.emitOp(0x63)
		case ir.OpGt:
			f.emitOp(0x64)
		case ir.OpLe:
			f.emitOp(0x65)
		case ir.OpGe:
			f.emitOp(0x66)
		default:
			return ir.NewDiag(ir.ErrTarget, e.Span, "unsupported Float64 op %q", e.BinOp).WithTarget(targetName)
		}
		return nil
	}

	unsigned := ir.IsUInt(lt) || lt.Kind == ir.TypeBool || lt.Kind == ir.TypeChoice
	policy := e.Overflow
	if policy == "" {
		policy = ir.OverflowChecked
	}

	switch e.BinOp {
	case ir.OpEq:
		f.emitOp(pickWT(wt, 0x46, 0x51))
	case ir.OpNe:
		f.emitOp(pickWT(wt, 0x47, 0x52))
	case ir.OpLt:
		f.emitOp(pickCmpOp(wt, unsigned, 0x48, 0x49, 0x53, 0x54))
	case ir.OpLe:
		f.emitOp(pickCmpOp(wt, unsigned, 0x4c, 0x4d, 0x57, 0x58))
	case ir.OpGt:
		f.emitOp(pickCmpOp(wt, unsigned, 0x4a, 0x4b, 0x55, 0x56))
	case ir.OpGe:
		f.emitOp(pickCmpOp(wt, unsigned, 0x4e, 0x4f, 0x59, 0x5a))
	case ir.OpBitAnd:
		f.emitOp(pickWT(wt, 0x71, 0x83))
	case ir.OpBitOr:
		f.emitOp(pickWT(wt, 0x72, 0x84))
	case ir.OpBitXor:
		f.emitOp(pickWT(wt, 0x73, 0x85))
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod:
		if lt.Kind == ir.TypeFixed && (e.BinOp == ir.OpMul || e.BinOp == ir.OpDiv || e.BinOp == ir.OpMod) {
			return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support Fixed %q", e.BinOp).WithTarget(targetName)
		}
		if err := f.emitIntArith(e.BinOp, wt, unsigned, policy, lt); err != nil {
			return err
		}
		if lt.Kind == ir.TypeFixed && lt.Precision > 0 && lt.Precision < 19 {
			f.emitFixedPrecision(lt, policy)
		}
		return nil
	default:
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support binary op %q", e.BinOp).WithTarget(targetName)
	}
	return nil
}

func isHeapComposite(t *ir.Type, c *w5Compiler) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case ir.TypeRecord, ir.TypeTuple, ir.TypeOption, ir.TypeResult, ir.TypeSeq, ir.TypeUtf8, ir.TypeBytes:
		return true
	case ir.TypeChoice:
		return !c.isFieldlessChoice(t)
	}
	return false
}

func (f *w5FnCompiler) emitShift(e *ir.Expr) error {
	lt := f.c.resolveType(f.inferType(e.Left))
	rt := f.c.resolveType(f.inferType(e.Right))
	lwt, err := f.c.valType(lt, e.Span)
	if err != nil {
		return err
	}
	rwt, err := f.c.valType(rt, e.Span)
	if err != nil {
		return err
	}
	if err := f.emitExpr(e.Left, lwt); err != nil {
		return err
	}
	lLoc := f.allocLocal(lwt)
	f.emitLocalSet(lLoc)
	if err := f.emitExpr(e.Right, rwt); err != nil {
		return err
	}
	rLoc := f.allocLocal(rwt)
	f.emitLocalSet(rLoc)

	bw := intBitWidth(lt)
	// Unsigned >= comparison catches both negative signed counts and counts >= bitwidth.
	f.emitLocalGet(rLoc)
	if rwt == wasmTypeI32 {
		f.code = appendI32Const(f.code, int32(bw))
		f.emitOp(0x4f) // i32.ge_u
	} else {
		f.code = appendI64Const(f.code, int64(bw))
		f.emitOp(0x5a) // i64.ge_u
	}
	f.emitOp(0x04, 0x40)
	f.emitTrap(errShiftRange)
	f.emitOp(0x0b)

	f.emitLocalGet(lLoc)
	f.emitLocalGet(rLoc)
	if rwt == wasmTypeI32 && lwt == wasmTypeI64 {
		f.emitOp(0xad) // i64.extend_i32_u (already verified in [0, bw))
	} else if rwt == wasmTypeI64 && lwt == wasmTypeI32 {
		f.emitOp(0xa7) // i32.wrap_i64
	}
	if e.BinOp == ir.OpShl {
		f.emitOp(pickWT(lwt, 0x74, 0x86))
		if lwt == wasmTypeI32 {
			f.emitCanonicalNarrow(lt)
		}
	} else if ir.IsUInt(lt) {
		f.emitOp(pickWT(lwt, 0x76, 0x88))
	} else {
		f.emitOp(pickWT(lwt, 0x75, 0x87))
	}
	return nil
}

func pickWT(wt wasmValType, i32Op, i64Op byte) byte {
	if wt == wasmTypeI32 {
		return i32Op
	}
	return i64Op
}

func pickCmpOp(wt wasmValType, unsigned bool, s32, u32, s64, u64 byte) byte {
	if wt == wasmTypeI32 {
		if unsigned {
			return u32
		}
		return s32
	}
	if unsigned {
		return u64
	}
	return s64
}

func signedRangeBounds(ty *ir.Type) (int64, int64) {
	switch ty.Kind {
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

func unsignedMaxBound(ty *ir.Type) uint64 {
	switch ty.Kind {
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

func (f *w5FnCompiler) emitIntArith(op ir.BinOp, wt wasmValType, unsigned bool, policy ir.OverflowPolicy, ty *ir.Type) error {
	aLoc := f.allocLocal(wt)
	bLoc := f.allocLocal(wt)
	f.emitLocalSet(bLoc)
	f.emitLocalSet(aLoc)
	sat := policy == ir.OverflowSaturating
	exact := policy == ir.OverflowExact

	if op == ir.OpDiv || op == ir.OpMod {
		f.emitLocalGet(bLoc)
		f.emitOp(pickWT(wt, 0x45, 0x50), 0x04, 0x40) // eqz
		f.emitTrap(errDivByZero)
		f.emitOp(0x0b)
	}

	if wt == wasmTypeI32 {
		return f.emitNarrowIntArith(op, aLoc, bLoc, unsigned, sat, exact, ty)
	}

	// 64-bit integer arithmetic.
	switch op {
	case ir.OpAdd:
		res := f.allocLocal(wasmTypeI64)
		f.emitLocalGet(aLoc)
		f.emitLocalGet(bLoc)
		f.emitOp(0x7c)
		f.emitLocalSet(res)
		if unsigned {
			f.emitLocalGet(res)
			f.emitLocalGet(aLoc)
			f.emitOp(0x54, 0x04, byte(wasmTypeI64))
			if sat {
				f.code = appendI64Const(f.code, -1) // MaxUint64
			} else {
				f.emitTrap(errOverflow)
			}
			f.emitOp(0x05)
			f.emitLocalGet(res)
			f.emitOp(0x0b)
		} else {
			f.emitLocalGet(res)
			f.emitLocalGet(aLoc)
			f.emitOp(0x85)
			f.emitLocalGet(res)
			f.emitLocalGet(bLoc)
			f.emitOp(0x85, 0x83)
			f.code = appendI64Const(f.code, 0)
			f.emitOp(0x53, 0x04, byte(wasmTypeI64))
			if sat {
				f.emitLocalGet(aLoc)
				f.code = appendI64Const(f.code, 0)
				f.emitOp(0x53, 0x04, byte(wasmTypeI64))
				f.code = appendI64Const(f.code, math.MinInt64)
				f.emitOp(0x05)
				f.code = appendI64Const(f.code, math.MaxInt64)
				f.emitOp(0x0b)
			} else {
				f.emitTrap(errOverflow)
			}
			f.emitOp(0x05)
			f.emitLocalGet(res)
			f.emitOp(0x0b)
		}

	case ir.OpSub:
		res := f.allocLocal(wasmTypeI64)
		f.emitLocalGet(aLoc)
		f.emitLocalGet(bLoc)
		f.emitOp(0x7d)
		f.emitLocalSet(res)
		if unsigned {
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x54, 0x04, byte(wasmTypeI64))
			if sat {
				f.code = appendI64Const(f.code, 0)
			} else {
				f.emitTrap(errOverflow)
			}
			f.emitOp(0x05)
			f.emitLocalGet(res)
			f.emitOp(0x0b)
		} else {
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x85)
			f.emitLocalGet(aLoc)
			f.emitLocalGet(res)
			f.emitOp(0x85, 0x83)
			f.code = appendI64Const(f.code, 0)
			f.emitOp(0x53, 0x04, byte(wasmTypeI64))
			if sat {
				f.emitLocalGet(aLoc)
				f.code = appendI64Const(f.code, 0)
				f.emitOp(0x53, 0x04, byte(wasmTypeI64))
				f.code = appendI64Const(f.code, math.MinInt64)
				f.emitOp(0x05)
				f.code = appendI64Const(f.code, math.MaxInt64)
				f.emitOp(0x0b)
			} else {
				f.emitTrap(errOverflow)
			}
			f.emitOp(0x05)
			f.emitLocalGet(res)
			f.emitOp(0x0b)
		}

	case ir.OpMul:
		res := f.allocLocal(wasmTypeI64)
		f.emitLocalGet(aLoc)
		f.emitLocalGet(bLoc)
		f.emitOp(0x7e)
		f.emitLocalSet(res)
		f.emitLocalGet(aLoc)
		f.code = appendI64Const(f.code, 0)
		f.emitOp(0x52, 0x04, byte(wasmTypeI64)) // a != 0
		if unsigned {
			f.emitLocalGet(res)
			f.emitLocalGet(aLoc)
			f.emitOp(0x80)
			f.emitLocalGet(bLoc)
			f.emitOp(0x52, 0x04, byte(wasmTypeI64))
			if sat {
				f.code = appendI64Const(f.code, -1)
			} else {
				f.emitTrap(errOverflow)
			}
			f.emitOp(0x05)
			f.emitLocalGet(res)
			f.emitOp(0x0b)
		} else {
			// Check (a == -1 && b == MinInt64) || (a == MinInt64 && b == -1) || (a != -1 && res /s a != b)
			ovf := f.allocLocal(wasmTypeI32)
			f.code = appendI32Const(f.code, 0)
			f.emitLocalSet(ovf)
			f.emitLocalGet(aLoc)
			f.code = appendI64Const(f.code, -1)
			f.emitOp(0x51, 0x04, 0x40)
			f.emitLocalGet(bLoc)
			f.code = appendI64Const(f.code, math.MinInt64)
			f.emitOp(0x51, 0x04, 0x40)
			f.code = appendI32Const(f.code, 1)
			f.emitLocalSet(ovf)
			f.emitOp(0x0b, 0x05)
			f.emitLocalGet(res)
			f.emitLocalGet(aLoc)
			f.emitOp(0x7f)
			f.emitLocalGet(bLoc)
			f.emitOp(0x52, 0x04, 0x40)
			f.code = appendI32Const(f.code, 1)
			f.emitLocalSet(ovf)
			f.emitOp(0x0b, 0x0b)
			f.emitLocalGet(ovf)
			f.emitOp(0x04, byte(wasmTypeI64))
			if sat {
				f.emitLocalGet(aLoc)
				f.emitLocalGet(bLoc)
				f.emitOp(0x85)
				f.code = appendI64Const(f.code, 0)
				f.emitOp(0x53, 0x04, byte(wasmTypeI64))
				f.code = appendI64Const(f.code, math.MinInt64)
				f.emitOp(0x05)
				f.code = appendI64Const(f.code, math.MaxInt64)
				f.emitOp(0x0b)
			} else {
				f.emitTrap(errOverflow)
			}
			f.emitOp(0x05)
			f.emitLocalGet(res)
			f.emitOp(0x0b)
		}
		f.emitOp(0x05)
		f.code = appendI64Const(f.code, 0)
		f.emitOp(0x0b)

	case ir.OpDiv:
		if !unsigned {
			f.emitLocalGet(aLoc)
			f.code = appendI64Const(f.code, math.MinInt64)
			f.emitOp(0x51)
			f.emitLocalGet(bLoc)
			f.code = appendI64Const(f.code, -1)
			f.emitOp(0x51, 0x71, 0x04, byte(wasmTypeI64))
			if sat {
				f.code = appendI64Const(f.code, math.MaxInt64)
			} else {
				f.emitTrap(errOverflow)
			}
			f.emitOp(0x05)
			if exact {
				f.emitLocalGet(aLoc)
				f.emitLocalGet(bLoc)
				f.emitOp(0x81)
				f.code = appendI64Const(f.code, 0)
				f.emitOp(0x52, 0x04, 0x40)
				f.emitTrap(errOverflow)
				f.emitOp(0x0b)
			}
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x7f, 0x0b)
		} else {
			if exact {
				f.emitLocalGet(aLoc)
				f.emitLocalGet(bLoc)
				f.emitOp(0x82)
				f.code = appendI64Const(f.code, 0)
				f.emitOp(0x52, 0x04, 0x40)
				f.emitTrap(errOverflow)
				f.emitOp(0x0b)
			}
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x80)
		}

	case ir.OpMod:
		f.emitLocalGet(aLoc)
		f.emitLocalGet(bLoc)
		if unsigned {
			f.emitOp(0x82)
		} else {
			f.emitOp(0x81)
		}
	}
	return nil
}

func (f *w5FnCompiler) emitNarrowIntArith(op ir.BinOp, aLoc, bLoc int, unsigned, sat, exact bool, ty *ir.Type) error {
	a64 := f.allocLocal(wasmTypeI64)
	b64 := f.allocLocal(wasmTypeI64)
	extOp := byte(0xac) // i64.extend_i32_s
	if unsigned {
		extOp = 0xad // i64.extend_i32_u
	}
	f.emitLocalGet(aLoc)
	f.emitOp(extOp)
	f.emitLocalSet(a64)
	f.emitLocalGet(bLoc)
	f.emitOp(extOp)
	f.emitLocalSet(b64)

	if unsigned && op == ir.OpSub {
		// Handle unsigned underflow cleanly before subtracting in i64.
		f.emitLocalGet(a64)
		f.emitLocalGet(b64)
		f.emitOp(0x54, 0x04, byte(wasmTypeI32))
		if sat {
			f.code = appendI32Const(f.code, 0)
		} else {
			f.emitTrap(errOverflow)
		}
		f.emitOp(0x05)
		f.emitLocalGet(a64)
		f.emitLocalGet(b64)
		f.emitOp(0x7d, 0xa7, 0x0b)
		return nil
	}

	if exact && op == ir.OpDiv {
		f.emitLocalGet(a64)
		f.emitLocalGet(b64)
		if unsigned {
			f.emitOp(0x82)
		} else {
			f.emitOp(0x81)
		}
		f.code = appendI64Const(f.code, 0)
		f.emitOp(0x52, 0x04, 0x40)
		f.emitTrap(errOverflow)
		f.emitOp(0x0b)
	}

	f.emitLocalGet(a64)
	f.emitLocalGet(b64)
	switch op {
	case ir.OpAdd:
		f.emitOp(0x7c)
	case ir.OpSub:
		f.emitOp(0x7d)
	case ir.OpMul:
		f.emitOp(0x7e)
	case ir.OpDiv:
		if unsigned {
			f.emitOp(0x80)
		} else {
			f.emitOp(0x7f)
		}
	case ir.OpMod:
		if unsigned {
			f.emitOp(0x82)
		} else {
			f.emitOp(0x81)
		}
	}
	res64 := f.allocLocal(wasmTypeI64)
	f.emitLocalSet(res64)

	if unsigned {
		hi := unsignedMaxBound(ty)
		f.emitLocalGet(res64)
		f.code = appendI64Const(f.code, int64(hi))
		f.emitOp(0x56, 0x04, 0x40) // i64.gt_u (safe even for MaxUint32*MaxUint32)
		if sat {
			f.code = appendI64Const(f.code, int64(hi))
			f.emitLocalSet(res64)
		} else {
			f.emitTrap(errOverflow)
		}
		f.emitOp(0x0b)
	} else {
		lo, hi := signedRangeBounds(ty)
		f.emitLocalGet(res64)
		f.code = appendI64Const(f.code, lo)
		f.emitOp(0x53, 0x04, 0x40)
		if sat {
			f.code = appendI64Const(f.code, lo)
			f.emitLocalSet(res64)
		} else {
			f.emitTrap(errOverflow)
		}
		f.emitOp(0x0b)
		f.emitLocalGet(res64)
		f.code = appendI64Const(f.code, hi)
		f.emitOp(0x55, 0x04, 0x40)
		if sat {
			f.code = appendI64Const(f.code, hi)
			f.emitLocalSet(res64)
		} else {
			f.emitTrap(errOverflow)
		}
		f.emitOp(0x0b)
	}
	f.emitLocalGet(res64)
	f.emitOp(0xa7)
	return nil
}
