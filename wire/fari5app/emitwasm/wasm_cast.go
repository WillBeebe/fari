package emitwasm

import (
	"math"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (f *w5FnCompiler) emitCast(e *ir.Expr) error {
	srcTy := f.c.resolveType(f.inferType(e.Value))
	dstTy := f.c.resolveType(e.Type)
	srcWT, err := f.c.valType(srcTy, e.Span)
	if err != nil {
		return err
	}
	dstWT, err := f.c.valType(dstTy, e.Span)
	if err != nil {
		return err
	}
	unsupported := ir.NewDiag(ir.ErrTarget, e.Span, "unsupported wasm cast %s -> %s", srcTy.Kind, dstTy.Kind).WithTarget(targetName)
	if dstTy.Kind == ir.TypeResult && !ir.EqualType(srcTy, dstTy) {
		return unsupported
	}
	if err := f.emitExpr(e.Value, srcWT); err != nil {
		return err
	}

	rounding := e.Rounding
	if rounding == "" {
		rounding = ir.CastRounding(srcTy, dstTy, f.c.effectiveFloatPolicy(srcTy))
	}
	switch {
	case ir.EqualType(srcTy, dstTy):
		return nil
	case srcTy.Kind == ir.TypeTimestamp && dstTy.Kind == ir.TypeTimestamp, srcTy.Kind == ir.TypeDuration && dstTy.Kind == ir.TypeDuration:
		from, to := timeUnitNanos(srcTy.Unit), timeUnitNanos(dstTy.Unit)
		if from == 0 || to == 0 {
			return unsupported
		}
		n := f.newCastNumber()
		n.fromInt(srcWT, true)
		n.scale(max(from/to, 1), max(to/from, 1))
		n.store(castLimits{neg: 1 << 63, pos: math.MaxInt64}, ir.RoundTrunc, ir.OverflowChecked, dstWT)
		return nil
	case ir.IsNumeric(srcTy) && dstTy.Kind == ir.TypeFloat64:
		switch {
		case srcTy.Kind == ir.TypeFixed:
			f.emitFixedToFloat(srcTy.Scale)
		case srcWT == wasmTypeI64 && ir.IsUInt(srcTy):
			f.emitOp(0xba) // f64.convert_i64_u
		case srcWT == wasmTypeI64:
			f.emitOp(0xb9) // f64.convert_i64_s
		case srcWT == wasmTypeI32 && ir.IsUInt(srcTy):
			f.emitOp(0xb8) // f64.convert_i32_u
		case srcWT == wasmTypeI32:
			f.emitOp(0xb7) // f64.convert_i32_s
		}
		f.emitFloatGuard(dstTy)
		return nil
	case ir.IsNumeric(srcTy) && ir.IsNumeric(dstTy):
		n := f.newCastNumber()
		switch srcTy.Kind {
		case ir.TypeFloat64:
			n.fromFloat(pow10(dstTy.Scale))
		case ir.TypeFixed:
			n.fromInt(srcWT, true)
			n.scale(pow10(max(dstTy.Scale, srcTy.Scale)-srcTy.Scale), pow10(max(dstTy.Scale, srcTy.Scale)-dstTy.Scale))
		default:
			n.fromInt(srcWT, !ir.IsUInt(srcTy))
			n.scale(pow10(dstTy.Scale), 1)
		}
		n.store(limitsOf(dstTy), rounding, e.Overflow, dstWT)
		return nil
	case srcTy.Kind == dstTy.Kind:
		// The verifier only lets a plain cast widen the bounds of a collection.
		return nil
	}
	return unsupported
}

func timeUnitNanos(u ir.TimeUnit) uint64 {
	switch u {
	case ir.TimeNS:
		return 1
	case ir.TimeUS:
		return 1_000
	case ir.TimeMS:
		return 1_000_000
	case ir.TimeS:
		return 1_000_000_000
	}
	return 0
}

// pow10 is 10 to the n. The verifier keeps a Fixed scale at 18 or less.
func pow10(n uint8) uint64 {
	p := uint64(1)
	for ; n > 0; n-- {
		p *= 10
	}
	return p
}

// castLimits is the largest magnitude a type holds on each side of zero.
type castLimits struct{ neg, pos uint64 }

func limitsOf(t *ir.Type) castLimits {
	switch {
	case t.Kind == ir.TypeFixed && t.Precision > 0 && t.Precision < 19:
		return castLimits{neg: pow10(t.Precision) - 1, pos: pow10(t.Precision) - 1}
	case t.Kind == ir.TypeFixed:
		return castLimits{neg: 1 << 63, pos: math.MaxInt64}
	case ir.IsUInt(t):
		return castLimits{pos: unsignedMaxBound(t)}
	}
	_, hi := signedRangeBounds(t)
	return castLimits{neg: uint64(hi) + 1, pos: uint64(hi)}
}

// castNumber holds a number between reading it from one type and writing it to
// another: a sign, the whole part as a magnitude, and what lies below it.
type castNumber struct {
	*w5FnCompiler
	neg    int // i32
	mag    int // i64, unsigned
	half   int // i32: the part below mag is at least one half
	rest   int // i32: the part below mag is not exactly zero or one half
	tooBig int // i32: the number does not fit mag
}

func (f *w5FnCompiler) newCastNumber() *castNumber {
	n := &castNumber{
		w5FnCompiler: f,
		neg:          f.allocLocal(wasmTypeI32),
		mag:          f.allocLocal(wasmTypeI64),
		half:         f.allocLocal(wasmTypeI32),
		rest:         f.allocLocal(wasmTypeI32),
		tooBig:       f.allocLocal(wasmTypeI32),
	}
	// Locals keep their values when a cast runs again in a loop.
	for _, loc := range []int{n.neg, n.half, n.rest, n.tooBig} {
		f.code = appendI32Const(f.code, 0)
		f.emitLocalSet(loc)
	}
	return n
}

func (f *w5FnCompiler) emitI64(v uint64) { f.code = appendI64Const(f.code, int64(v)) }

// fromInt reads the integer on the stack.
func (n *castNumber) fromInt(wt wasmValType, signed bool) {
	if wt == wasmTypeI32 {
		if signed {
			n.emitOp(0xac) // i64.extend_i32_s
		} else {
			n.emitOp(0xad) // i64.extend_i32_u
		}
	}
	n.emitLocalSet(n.mag)
	if !signed {
		return
	}
	n.emitLocalGet(n.mag)
	n.emitI64(0)
	n.emitOp(0x53) // i64.lt_s
	n.emitLocalTee(n.neg)
	n.emitOp(0x04, 0x40) // if
	n.emitI64(0)
	n.emitLocalGet(n.mag)
	n.emitOp(0x7d) // i64.sub
	n.emitLocalSet(n.mag)
	n.emitOp(0x0b)
}

// scale multiplies the number by mul or divides it by div. One of them is 1.
func (n *castNumber) scale(mul, div uint64) {
	if mul > 1 {
		n.emitLocalGet(n.mag)
		n.emitI64(math.MaxUint64 / mul)
		n.emitOp(0x56) // i64.gt_u
		n.emitLocalSet(n.tooBig)
		n.emitLocalGet(n.mag)
		n.emitI64(mul)
		n.emitOp(0x7e) // i64.mul
		n.emitLocalSet(n.mag)
	}
	if div > 1 {
		twice := n.allocLocal(wasmTypeI64) // twice the remainder
		n.emitLocalGet(n.mag)
		n.emitI64(div)
		n.emitOp(0x82) // i64.rem_u
		n.emitI64(1)
		n.emitOp(0x86) // i64.shl
		n.emitLocalTee(twice)
		n.emitI64(div)
		n.emitOp(0x5a) // i64.ge_u
		n.emitLocalSet(n.half)
		n.emitLocalGet(twice)
		n.emitI64(0)
		n.emitOp(0x52) // i64.ne
		n.emitLocalGet(twice)
		n.emitI64(div)
		n.emitOp(0x52, 0x71) // i64.ne; i32.and
		n.emitLocalSet(n.rest)
		n.emitLocalGet(n.mag)
		n.emitI64(div)
		n.emitOp(0x80) // i64.div_u
		n.emitLocalSet(n.mag)
	}
}

// fromFloat reads the f64 on the stack, times mul. The product can need 113
// bits, so it is held in two halves and then shifted to the binary point.
func (n *castNumber) fromFloat(mul uint64) {
	bits, hi := n.allocLocal(wasmTypeI64), n.allocLocal(wasmTypeI64)
	shift := n.allocLocal(wasmTypeI64) // how many bits lie below the point
	n.emitOp(0xbd)                     // i64.reinterpret_f64
	n.emitLocalTee(bits)
	n.emitI64(0)
	n.emitOp(0x53) // i64.lt_s
	n.emitLocalSet(n.neg)

	// The exponent is in shift until the point is known.
	n.emitLocalGet(bits)
	n.emitI64(52)
	n.emitOp(0x88) // i64.shr_u
	n.emitI64(0x7ff)
	n.emitOp(0x83) // i64.and
	n.emitLocalTee(shift)
	n.emitI64(0x7ff)
	n.emitOp(0x51, 0x04, 0x40) // i64.eq; if: NaN or infinite
	n.emitTrap(errFloatPolicy)
	n.emitOp(0x0b)
	n.emitLocalGet(bits)
	n.emitI64(1<<52 - 1)
	n.emitOp(0x83) // i64.and
	n.emitLocalSet(n.mag)
	n.emitLocalGet(shift)
	n.emitOp(0x50, 0x04, 0x40) // i64.eqz; if: zero or subnormal
	n.emitI64(1)
	n.emitLocalSet(shift)
	n.emitOp(0x05)
	n.emitLocalGet(n.mag)
	n.emitI64(1 << 52)
	n.emitOp(0x84) // i64.or
	n.emitLocalSet(n.mag)
	n.emitOp(0x0b)
	n.emitI64(1075)
	n.emitLocalGet(shift)
	n.emitOp(0x7d) // i64.sub
	n.emitLocalSet(shift)
	n.emitI64(0)
	n.emitLocalSet(hi)

	if mul > 1 {
		low, middle := n.allocLocal(wasmTypeI64), n.allocLocal(wasmTypeI64)
		half := func(upper bool) { // one half of the 53 bits in mag
			n.emitLocalGet(n.mag)
			if upper {
				n.emitI64(32)
				n.emitOp(0x88) // i64.shr_u
			} else {
				n.emitI64(math.MaxUint32)
				n.emitOp(0x83) // i64.and
			}
		}
		times := func(v uint64) {
			n.emitI64(v)
			n.emitOp(0x7e) // i64.mul
		}
		half(false)
		times(mul & math.MaxUint32)
		n.emitLocalSet(low)
		half(false)
		times(mul >> 32)
		half(true)
		times(mul & math.MaxUint32)
		n.emitOp(0x7c) // i64.add
		n.emitLocalSet(middle)
		half(true)
		times(mul >> 32)
		n.emitLocalGet(middle)
		n.emitI64(32)
		n.emitOp(0x88, 0x7c) // i64.shr_u; i64.add
		n.emitLocalSet(hi)
		n.emitLocalGet(middle)
		n.emitI64(32)
		n.emitOp(0x86) // i64.shl
		n.emitLocalGet(low)
		n.emitOp(0x7c) // i64.add
		n.emitLocalTee(n.mag)
		n.emitLocalGet(low)
		n.emitOp(0x54, 0xad) // i64.lt_u: carry; i64.extend_i32_u
		n.emitLocalGet(hi)
		n.emitOp(0x7c) // i64.add
		n.emitLocalSet(hi)
	}

	// Past 128 places nothing is left to shift.
	n.emitLocalGet(shift)
	n.emitI64(128)
	n.emitOp(0x55, 0x04, 0x40) // i64.gt_s; if
	n.emitI64(128)
	n.emitLocalSet(shift)
	n.emitOp(0x0b)
	n.emitOp(0x02, 0x40, 0x03, 0x40) // block; loop: shift right
	n.emitLocalGet(shift)
	n.emitI64(0)
	n.emitOp(0x57, 0x0d, 1) // i64.le_s; br_if out
	n.emitLocalGet(n.rest)
	n.emitLocalGet(n.half)
	n.emitOp(0x72) // i32.or
	n.emitLocalSet(n.rest)
	n.emitLocalGet(n.mag)
	n.emitI64(1)
	n.emitOp(0x83, 0xa7) // i64.and; i32.wrap_i64
	n.emitLocalSet(n.half)
	n.emitLocalGet(n.mag)
	n.emitI64(1)
	n.emitOp(0x88) // i64.shr_u
	n.emitLocalGet(hi)
	n.emitI64(63)
	n.emitOp(0x86, 0x84) // i64.shl; i64.or
	n.emitLocalSet(n.mag)
	n.emitLocalGet(hi)
	n.emitI64(1)
	n.emitOp(0x88) // i64.shr_u
	n.emitLocalSet(hi)
	n.emitLocalGet(shift)
	n.emitI64(1)
	n.emitOp(0x7d) // i64.sub
	n.emitLocalSet(shift)
	n.emitOp(0x0c, 0, 0x0b, 0x0b) // br loop; end; end

	n.emitOp(0x02, 0x40, 0x03, 0x40) // block; loop: shift left
	n.emitLocalGet(shift)
	n.emitOp(0x50) // i64.eqz
	n.emitLocalGet(hi)
	n.emitI64(0)
	n.emitOp(0x52, 0x72, 0x0d, 1) // i64.ne; i32.or; br_if out
	n.emitLocalGet(n.mag)
	n.emitI64(63)
	n.emitOp(0x88) // i64.shr_u: the bit that leaves mag
	n.emitLocalSet(hi)
	n.emitLocalGet(n.mag)
	n.emitI64(1)
	n.emitOp(0x86) // i64.shl
	n.emitLocalSet(n.mag)
	n.emitLocalGet(shift)
	n.emitI64(1)
	n.emitOp(0x7c) // i64.add
	n.emitLocalSet(shift)
	n.emitOp(0x0c, 0, 0x0b, 0x0b) // br loop; end; end
	n.emitLocalGet(hi)
	n.emitI64(0)
	n.emitOp(0x52) // i64.ne
	n.emitLocalSet(n.tooBig)
}

// store rounds the number, checks it against the limits and leaves it on the
// stack.
func (n *castNumber) store(lim castLimits, mode ir.RoundingMode, policy ir.OverflowPolicy, wt wasmValType) {
	inexact := func() {
		n.emitLocalGet(n.half)
		n.emitLocalGet(n.rest)
		n.emitOp(0x72) // i32.or
	}
	if policy == ir.OverflowExact {
		inexact()
		n.emitOp(0x04, 0x40) // if
		n.emitTrap(errOverflow)
		n.emitOp(0x0b)
	}
	if mode != ir.RoundTrunc {
		switch mode {
		case ir.RoundHalfUp:
			n.emitLocalGet(n.half)
		case ir.RoundFloor:
			inexact()
			n.emitLocalGet(n.neg)
			n.emitOp(0x71) // i32.and
		case ir.RoundCeil:
			inexact()
			n.emitLocalGet(n.neg)
			n.emitOp(0x45, 0x71) // i32.eqz; i32.and
		default: // half_even
			n.emitLocalGet(n.mag)
			n.emitI64(1)
			n.emitOp(0x83, 0xa7) // i64.and; i32.wrap_i64
			n.emitLocalGet(n.rest)
			n.emitOp(0x72) // i32.or
			n.emitLocalGet(n.half)
			n.emitOp(0x71) // i32.and
		}
		n.emitOp(0xad) // i64.extend_i32_u
		n.emitLocalGet(n.mag)
		n.emitOp(0x7c) // i64.add
		n.emitLocalSet(n.mag)
	}

	limit := n.allocLocal(wasmTypeI64)
	n.emitI64(lim.neg)
	n.emitI64(lim.pos)
	n.emitLocalGet(n.neg)
	n.emitOp(0x1b) // select
	n.emitLocalSet(limit)
	n.emitLocalGet(n.mag)
	n.emitLocalGet(limit)
	n.emitOp(0x56) // i64.gt_u
	n.emitLocalGet(n.tooBig)
	n.emitOp(0x72, 0x04, 0x40) // i32.or; if
	if policy == ir.OverflowSaturating {
		n.emitLocalGet(limit)
		n.emitLocalSet(n.mag)
	} else {
		n.emitTrap(errOverflow)
	}
	n.emitOp(0x0b)
	n.emitI64(0)
	n.emitLocalGet(n.mag)
	n.emitOp(0x7d) // i64.sub
	n.emitLocalGet(n.mag)
	n.emitLocalGet(n.neg)
	n.emitOp(0x1b) // select
	if wt == wasmTypeI32 {
		n.emitOp(0xa7) // i32.wrap_i64
	}
}

// emitFixedToFloat replaces the Fixed on the stack with the nearest f64. It
// divides in binary until 55 bits are known, so that the conversion rounds once.
func (f *w5FnCompiler) emitFixedToFloat(scale uint8) {
	if scale == 0 {
		f.emitOp(0xb9) // f64.convert_i64_s
		return
	}
	n := f.newCastNumber()
	n.fromInt(wasmTypeI64, true)
	den := pow10(scale)
	rem, exp := f.allocLocal(wasmTypeI64), f.allocLocal(wasmTypeI64)
	f.emitLocalGet(n.mag)
	f.emitOp(0x50, 0x04, byte(wasmTypeF64)) // i64.eqz; if
	f.code = appendF64Const(f.code, 0)
	f.emitOp(0x05)
	f.emitLocalGet(n.mag)
	f.emitI64(den)
	f.emitOp(0x82) // i64.rem_u
	f.emitLocalSet(rem)
	f.emitLocalGet(n.mag)
	f.emitI64(den)
	f.emitOp(0x80) // i64.div_u
	f.emitLocalSet(n.mag)
	f.emitI64(1023)
	f.emitLocalSet(exp)
	f.emitOp(0x02, 0x40, 0x03, 0x40) // block; loop
	f.emitLocalGet(n.mag)
	f.emitI64(1 << 54)
	f.emitOp(0x5a, 0x0d, 1) // i64.ge_u; br_if out
	f.emitLocalGet(rem)
	f.emitI64(1)
	f.emitOp(0x86) // i64.shl
	f.emitLocalTee(rem)
	f.emitI64(den)
	f.emitOp(0x5a) // i64.ge_u
	f.emitLocalSet(n.half)
	f.emitLocalGet(n.mag)
	f.emitI64(1)
	f.emitOp(0x86) // i64.shl
	f.emitLocalGet(n.half)
	f.emitOp(0xad, 0x84) // i64.extend_i32_u; i64.or
	f.emitLocalSet(n.mag)
	f.emitLocalGet(rem)
	f.emitI64(den)
	f.emitI64(0)
	f.emitLocalGet(n.half)
	f.emitOp(0x1b, 0x7d) // select; i64.sub
	f.emitLocalSet(rem)
	f.emitLocalGet(exp)
	f.emitI64(1)
	f.emitOp(0x7d) // i64.sub
	f.emitLocalSet(exp)
	f.emitOp(0x0c, 0, 0x0b, 0x0b) // br loop; end; end
	f.emitLocalGet(n.mag)
	f.emitLocalGet(rem)
	f.emitI64(0)
	f.emitOp(0x52, 0xad, 0x84, 0xb9) // i64.ne; i64.extend_i32_u; i64.or; f64.convert_i64_s
	f.emitLocalGet(exp)
	f.emitI64(52)
	f.emitOp(0x86, 0xbf, 0xa2) // i64.shl; f64.reinterpret_i64; f64.mul
	f.emitOp(0x0b)
	mag := f.allocLocal(wasmTypeF64)
	f.emitLocalTee(mag)
	f.emitOp(0x9a) // f64.neg
	f.emitLocalGet(mag)
	f.emitLocalGet(n.neg)
	f.emitOp(0x1b) // select
}
