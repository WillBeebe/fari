package emitc

import (
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (c *fnCompiler) emitUnary(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	argE := e.Value
	if argE == nil && len(e.Args) > 0 {
		argE = e.Args[0]
	}
	av, exited := c.emitExpr(scope, argE, resT, indent)
	if exited {
		return "", true
	}
	at := c.em.resolveAlias(c.inferType(scope, argE, resT))
	pol := overflowCode(e.Overflow)
	switch e.UnaryOp {
	case ir.OpNot:
		return fmt.Sprintf("(!(%s))", av), false
	case ir.OpFloatIsNaN:
		c.em.needFloat = true
		return fmt.Sprintf("f5_f64_isnan(%s)", av), false
	case ir.OpFloatIsInf:
		c.em.needFloat = true
		return fmt.Sprintf("f5_f64_isinf(%s)", av), false
	case ir.OpBitNot:
		if ir.IsSignedInt(at) {
			ct := c.em.cType(at)
			return fmt.Sprintf("((%s)(~(uint64_t)(%s)))", ct, av), false
		}
		ct := c.em.cType(at)
		return fmt.Sprintf("((%s)(~(%s)(%s)))", ct, ct, av), false
	case ir.OpNeg, ir.OpAbs:
		fnName := "f5_neg_s"
		if e.UnaryOp == ir.OpAbs {
			fnName = "f5_abs_s"
		}
		if at != nil && at.Kind == ir.TypeFloat64 {
			c.em.needFloat = true
			np, ip := c.em.floatPolicyOf(at)
			outV := c.tmp(at, indent)
			opExpr := fmt.Sprintf("(-(%s))", av)
			if e.UnaryOp == ir.OpAbs {
				opExpr = fmt.Sprintf("f5_f64_abs(%s)", av)
			}
			c.checkSt(fmt.Sprintf("f5_f64_check(%s, %d, %d, &%s)", opExpr, np, ip, outV), indent)
			return outV, false
		}
		c.em.needSigned = true
		var lo, hi int64
		if at != nil && at.Kind == ir.TypeFixed {
			lo, hi = fixedBounds(at.Precision)
		} else if at != nil && at.Kind == ir.TypeDuration {
			lo, hi = math.MinInt64, math.MaxInt64
		} else if at != nil {
			lo, hi, _ = signedBounds(at.Kind)
		}
		tmp := fmt.Sprintf("ti_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
		c.checkSt(fmt.Sprintf("%s((int64_t)(%s), %s, %s, %d, &%s)", fnName, av, cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
		return fmt.Sprintf("((%s)%s)", c.em.cType(at), tmp), false
	default:
		c.em.reject(e.Span, "target c99 does not support unary op %q", e.UnaryOp)
		return "0", false
	}
}

func (c *fnCompiler) emitBinary(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	if e.BinOp == ir.OpAnd || e.BinOp == ir.OpOr {
		lv, exited := c.emitExpr(scope, e.Left, ir.TBool(), indent)
		if exited {
			return "", true
		}
		outV := c.tmp(ir.TBool(), indent)
		fmt.Fprintf(&c.body, "%s%s = %s;\n", indent, outV, lv)
		if e.BinOp == ir.OpAnd {
			fmt.Fprintf(&c.body, "%sif (%s) {\n", indent, outV)
		} else {
			fmt.Fprintf(&c.body, "%sif (!%s) {\n", indent, outV)
		}
		rv, rExit := c.emitExpr(scope, e.Right, ir.TBool(), indent+"    ")
		if !rExit {
			fmt.Fprintf(&c.body, "%s    %s = %s;\n", indent, outV, rv)
		}
		fmt.Fprintf(&c.body, "%s}\n", indent)
		return outV, false
	}

	var opHint *ir.Type
	switch e.BinOp {
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod, ir.OpBitAnd, ir.OpBitOr, ir.OpBitXor, ir.OpShl, ir.OpShr:
		opHint = resT
	}
	lv, lExit := c.emitExpr(scope, e.Left, opHint, indent)
	if lExit {
		return "", true
	}
	lt := c.inferType(scope, e.Left, opHint)
	rHint := lt
	if e.BinOp == ir.OpShl || e.BinOp == ir.OpShr {
		rHint = nil
	}
	rv, rExit := c.emitExpr(scope, e.Right, rHint, indent)
	if rExit {
		return "", true
	}
	rt := c.inferType(scope, e.Right, rHint)
	lrt := c.em.resolveAlias(lt)
	rrt := c.em.resolveAlias(rt)
	if lrt == nil {
		c.em.reject(e.Span, "binary op %q missing resolved left operand type", e.BinOp)
		return "0", false
	}

	switch e.BinOp {
	case ir.OpEq:
		return c.emitEqExpr(lv, lt, rv, rt, indent), false
	case ir.OpNe:
		return fmt.Sprintf("(!(%s))", c.emitEqExpr(lv, lt, rv, rt, indent)), false
	case ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe:
		return c.emitOrdExpr(e.BinOp, lv, lt, rv, rt, indent), false
	case ir.OpBitAnd, ir.OpBitOr, ir.OpBitXor:
		sym := "&"
		if e.BinOp == ir.OpBitOr {
			sym = "|"
		} else if e.BinOp == ir.OpBitXor {
			sym = "^"
		}
		ct := c.em.cType(lrt)
		return fmt.Sprintf("((%s)((uint64_t)(%s) %s (uint64_t)(%s)))", ct, lv, sym, rv), false
	case ir.OpShl, ir.OpShr:
		c.em.needShift = true
		sv := fmt.Sprintf("sh_%d", c.em.allocID())
		if ir.IsSignedInt(rrt) {
			fmt.Fprintf(&c.body, "%sif ((int64_t)(%s) < 0) { ", indent, rv)
			c.fail(c.em.statusConst("ERR_SHIFT_RANGE"), "")
			fmt.Fprintf(&c.body, "%s}\n", indent)
			fmt.Fprintf(&c.body, "%suint64_t %s = (uint64_t)(int64_t)(%s);\n", indent, sv, rv)
		} else {
			fmt.Fprintf(&c.body, "%suint64_t %s = (uint64_t)(%s);\n", indent, sv, rv)
		}
		if ir.IsSignedInt(lrt) {
			_, _, bw := signedBounds(lrt.Kind)
			tmp := fmt.Sprintf("ti_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
			fn := "f5_shl_s"
			if e.BinOp == ir.OpShr {
				fn = "f5_shr_s"
			}
			c.checkSt(fmt.Sprintf("%s((int64_t)(%s), %s, %du, &%s)", fn, lv, sv, bw, tmp), indent)
			return fmt.Sprintf("((%s)%s)", c.em.cType(lrt), tmp), false
		}
		maxV, bw := unsignedBounds(lrt.Kind)
		tmp := fmt.Sprintf("tu_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%suint64_t %s = 0;\n", indent, tmp)
		if e.BinOp == ir.OpShl {
			c.checkSt(fmt.Sprintf("f5_shl_u((uint64_t)(%s), %s, %du, %s, &%s)", lv, sv, bw, cUint64Lit(maxV), tmp), indent)
		} else {
			c.checkSt(fmt.Sprintf("f5_shr_u((uint64_t)(%s), %s, %du, &%s)", lv, sv, bw, tmp), indent)
		}
		return fmt.Sprintf("((%s)%s)", c.em.cType(lrt), tmp), false
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod:
		pol := overflowCode(e.Overflow)
		if ir.IsSignedInt(lrt) {
			c.em.needSigned = true
			lo, hi, _ := signedBounds(lrt.Kind)
			tmp := fmt.Sprintf("ti_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
			fn := map[ir.BinOp]string{ir.OpAdd: "f5_add_s", ir.OpSub: "f5_sub_s", ir.OpMul: "f5_mul_s", ir.OpDiv: "f5_div_s", ir.OpMod: "f5_mod_s"}[e.BinOp]
			c.checkSt(fmt.Sprintf("%s((int64_t)(%s), (int64_t)(%s), %s, %s, %d, &%s)", fn, lv, rv, cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
			return fmt.Sprintf("((%s)%s)", c.em.cType(lrt), tmp), false
		}
		if ir.IsUInt(lrt) {
			c.em.needUnsign = true
			maxV, _ := unsignedBounds(lrt.Kind)
			tmp := fmt.Sprintf("tu_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%suint64_t %s = 0;\n", indent, tmp)
			fn := map[ir.BinOp]string{ir.OpAdd: "f5_add_u", ir.OpSub: "f5_sub_u", ir.OpMul: "f5_mul_u", ir.OpDiv: "f5_div_u", ir.OpMod: "f5_mod_u"}[e.BinOp]
			c.checkSt(fmt.Sprintf("%s((uint64_t)(%s), (uint64_t)(%s), %s, %d, &%s)", fn, lv, rv, cUint64Lit(maxV), pol, tmp), indent)
			return fmt.Sprintf("((%s)%s)", c.em.cType(lrt), tmp), false
		}
		if lrt != nil && lrt.Kind == ir.TypeFixed {
			c.em.needFixed = true
			prec := lrt.Precision
			if rrt != nil && rrt.Kind == ir.TypeFixed && rrt.Precision > 0 && (prec == 0 || rrt.Precision < prec) {
				prec = rrt.Precision
			}
			lo, hi := fixedBounds(prec)
			rm := e.Rounding
			if rm == "" {
				rm = lrt.Rounding
			}
			tmp := fmt.Sprintf("tf_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
			switch e.BinOp {
			case ir.OpAdd:
				c.checkSt(fmt.Sprintf("f5_add_s(%s, %s, %s, %s, %d, &%s)", lv, rv, cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
			case ir.OpSub:
				c.checkSt(fmt.Sprintf("f5_sub_s(%s, %s, %s, %s, %d, &%s)", lv, rv, cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
			case ir.OpMul:
				c.checkSt(fmt.Sprintf("f5_fixed_mul(%s, %s, %du, %d, %s, %s, %d, &%s)", lv, rv, lrt.Scale, roundingCode(rm), cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
			case ir.OpDiv:
				c.checkSt(fmt.Sprintf("f5_fixed_div(%s, %s, %du, %d, %s, %s, %d, &%s)", lv, rv, lrt.Scale, roundingCode(rm), cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
			case ir.OpMod:
				c.checkSt(fmt.Sprintf("f5_mod_s(%s, %s, %s, %s, %d, &%s)", lv, rv, cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
			}
			return tmp, false
		}
		if lrt != nil && lrt.Kind == ir.TypeFloat64 {
			c.em.needFloat = true
			np, ip := c.em.floatPolicyOf(lrt)
			outV := c.tmp(lrt, indent)
			switch e.BinOp {
			case ir.OpAdd:
				c.checkSt(fmt.Sprintf("f5_f64_check((%s) + (%s), %d, %d, &%s)", lv, rv, np, ip, outV), indent)
			case ir.OpSub:
				c.checkSt(fmt.Sprintf("f5_f64_check((%s) - (%s), %d, %d, &%s)", lv, rv, np, ip, outV), indent)
			case ir.OpMul:
				c.checkSt(fmt.Sprintf("f5_f64_check((%s) * (%s), %d, %d, &%s)", lv, rv, np, ip, outV), indent)
			case ir.OpDiv:
				c.checkSt(fmt.Sprintf("f5_f64_div(%s, %s, %d, %d, &%s)", lv, rv, np, ip, outV), indent)
			default:
				c.em.reject(e.Span, "target c99 does not support modulo on Float64")
				return "0.0", false
			}
			return outV, false
		}
	}
	c.em.reject(e.Span, "target c99 does not support binary op %q on %s", e.BinOp, lrt.Kind)
	return "0", false
}

func timeUnitFactor(u ir.TimeUnit) int64 {
	switch u {
	case ir.TimeNS:
		return 1
	case ir.TimeUS:
		return 1000
	case ir.TimeMS:
		return 1000000
	case ir.TimeS:
		return 1000000000
	default:
		return 1000000
	}
}

func (c *fnCompiler) emitTimeConvert(val string, fromU, toU ir.TimeUnit, indent string) string {
	ff := timeUnitFactor(fromU)
	tf := timeUnitFactor(toU)
	if ff == tf {
		return val
	}
	c.em.needSigned = true
	tmp := fmt.Sprintf("tt_%d", c.em.allocID())
	fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
	if ff > tf {
		c.checkSt(fmt.Sprintf("f5_mul_s(%s, %s, INT64_MIN, INT64_MAX, 0, &%s)", val, cInt64Lit(ff/tf), tmp), indent)
	} else {
		c.checkSt(fmt.Sprintf("f5_div_s(%s, %s, INT64_MIN, INT64_MAX, 0, &%s)", val, cInt64Lit(tf/ff), tmp), indent)
	}
	return tmp
}

func (c *fnCompiler) emitCast(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	vv, exited := c.emitExpr(scope, e.Value, nil, indent)
	if exited {
		return "", true
	}
	ft := c.em.resolveAlias(c.inferType(scope, e.Value, nil))
	tt := c.em.resolveAlias(resT)
	if tt == nil || ft == nil {
		c.em.reject(e.Span, "cast missing resolved source or target type")
		return "0", false
	}
	pol := overflowCode(e.Overflow)
	if (tt.Kind == ir.TypeUtf8 && ft != nil && ft.Kind == ir.TypeUtf8) || (tt.Kind == ir.TypeBytes && ft != nil && ft.Kind == ir.TypeBytes) {
		ov := c.tmp(tt, indent)
		fmt.Fprintf(&c.body, "%s%s = %s;\n", indent, ov, vv)
		if vf := c.em.ensureValidate(tt); vf != "" {
			c.checkSt(fmt.Sprintf("%s(&%s)", vf, ov), indent)
		}
		return ov, false
	}
	if (tt.Kind == ir.TypeTimestamp && ft != nil && ft.Kind == ir.TypeTimestamp) || (tt.Kind == ir.TypeDuration && ft != nil && ft.Kind == ir.TypeDuration) {
		return c.emitTimeConvert(vv, ft.Unit, tt.Unit, indent), false
	}
	if ir.IsSignedInt(ft) && ir.IsSignedInt(tt) {
		c.em.needSigned = true
		lo, hi, _ := signedBounds(tt.Kind)
		tmp := fmt.Sprintf("ti_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
		c.checkSt(fmt.Sprintf("f5_clamp_i64((int64_t)(%s), %s, %s, %d, &%s)", vv, cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
		return fmt.Sprintf("((%s)%s)", c.em.cType(tt), tmp), false
	}
	if ir.IsUInt(ft) && ir.IsUInt(tt) {
		c.em.needUnsign = true
		maxV, _ := unsignedBounds(tt.Kind)
		tmp := fmt.Sprintf("tu_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%suint64_t %s = 0;\n", indent, tmp)
		c.checkSt(fmt.Sprintf("f5_clamp_u64((uint64_t)(%s), %s, %d, &%s)", vv, cUint64Lit(maxV), pol, tmp), indent)
		return fmt.Sprintf("((%s)%s)", c.em.cType(tt), tmp), false
	}
	if ir.IsSignedInt(ft) && ir.IsUInt(tt) {
		c.em.needUnsign = true
		maxV, _ := unsignedBounds(tt.Kind)
		tmp := fmt.Sprintf("tu_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%suint64_t %s = 0;\n", indent, tmp)
		fmt.Fprintf(&c.body, "%sif ((int64_t)(%s) < 0) {\n", indent, vv)
		if pol == 1 {
			fmt.Fprintf(&c.body, "%s    %s = 0;\n", indent, tmp)
		} else {
			c.fail(c.em.statusConst("ERR_OVERFLOW"), indent+"    ")
		}
		fmt.Fprintf(&c.body, "%s} else {\n", indent)
		c.checkSt(fmt.Sprintf("f5_clamp_u64((uint64_t)(int64_t)(%s), %s, %d, &%s)", vv, cUint64Lit(maxV), pol, tmp), indent+"    ")
		fmt.Fprintf(&c.body, "%s}\n", indent)
		return fmt.Sprintf("((%s)%s)", c.em.cType(tt), tmp), false
	}
	if ir.IsUInt(ft) && ir.IsSignedInt(tt) {
		c.em.needSigned = true
		lo, hi, _ := signedBounds(tt.Kind)
		tmp := fmt.Sprintf("ti_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
		c.checkSt(fmt.Sprintf("f5_fit_signed_u64(false, (uint64_t)(%s), %s, %s, %d, &%s)", vv, cInt64Lit(lo), cInt64Lit(hi), pol, tmp), indent)
		return fmt.Sprintf("((%s)%s)", c.em.cType(tt), tmp), false
	}
	if tt.Kind == ir.TypeFloat64 && ft != nil {
		if ft.Kind == ir.TypeFloat64 || ir.IsSignedInt(ft) || ir.IsUInt(ft) {
			c.em.needFloat = true
			np, ip := c.em.floatPolicyOf(tt)
			ov := c.tmp(tt, indent)
			c.checkSt(fmt.Sprintf("f5_f64_check((double)(%s), %d, %d, &%s)", vv, np, ip, ov), indent)
			return ov, false
		}
	}
	if ft != nil && tt.Kind == ft.Kind && c.em.canonicalTypeKey(ft) == c.em.canonicalTypeKey(tt) {
		ov := c.tmp(tt, indent)
		fmt.Fprintf(&c.body, "%s%s = %s;\n", indent, ov, vv)
		if vf := c.em.ensureValidate(tt); vf != "" {
			c.checkSt(fmt.Sprintf("%s(&%s)", vf, ov), indent)
		}
		return ov, false
	}
	c.em.reject(e.Span, "target c99 does not support cast from %s to %s", ft.Kind, tt.Kind)
	return "0", false
}

func (c *fnCompiler) emitWrapErr(isResult bool, outRT *ir.Type, resVar, errCode, msg, statusConst, indent string, sp ir.Span) {
	if !isResult {
		c.fail(statusConst, indent)
		return
	}
	fmt.Fprintf(&c.body, "%s%s.is_ok = false;\n", indent, resVar)
	ert := c.em.resolveAlias(outRT.Err)
	if ert != nil && ert.Kind == ir.TypeUtf8 {
		text := errCode + ": " + msg
		fmt.Fprintf(&c.body, "%s%s.data.err.data = %s;\n%s%s.data.err.len = (size_t)%d;\n",
			indent, resVar, cStringLit(text), indent, resVar, len(text))
	} else if c.em.isUnitType(ert) {
		c.em.cZeroInit(resVar+".data.err", outRT.Err, indent, &c.body)
	} else {
		c.em.reject(sp, "target c99 cannot construct synthetic Result error value of type %s", outRT.Err)
	}
}

func (c *fnCompiler) emitStringOp(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	c.em.needStr = true
	c.em.needStrOps = true
	var opExprs []*ir.Expr
	if e.Target != nil {
		opExprs = append(opExprs, e.Target)
	}
	if e.Value != nil {
		opExprs = append(opExprs, e.Value)
	}
	opExprs = append(opExprs, e.Args...)
	ops := make([]string, len(opExprs))
	for i, oe := range opExprs {
		ov, exited := c.emitExpr(scope, oe, nil, indent)
		if exited {
			return "", true
		}
		ops[i] = ov
	}
	outRT := c.em.resolveAlias(resT)
	isRes := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isRes {
		okRT = c.em.resolveAlias(outRT.Elem)
	}
	switch e.StringOp {
	case ir.StrByteLen:
		return fmt.Sprintf("((uint64_t)%s.len)", ops[0]), false
	case ir.StrScalarLen:
		return fmt.Sprintf("f5_utf8_scalar_len(%s.data, %s.len)", ops[0], ops[0]), false
	case ir.StrContains:
		return fmt.Sprintf("f5_mem_contains(%s.data, %s.len, %s.data, %s.len)", ops[0], ops[0], ops[1], ops[1]), false
	case ir.StrStartsWith:
		return fmt.Sprintf("f5_mem_starts_with(%s.data, %s.len, %s.data, %s.len)", ops[0], ops[0], ops[1], ops[1]), false
	case ir.StrEndsWith:
		return fmt.Sprintf("f5_mem_ends_with(%s.data, %s.len, %s.data, %s.len)", ops[0], ops[0], ops[1], ops[1]), false
	case ir.StrEq:
		return fmt.Sprintf("f5_mem_eq(%s.data, %s.len, %s.data, %s.len)", ops[0], ops[0], ops[1], ops[1]), false
	case ir.StrToBytes:
		c.em.needBytes = true
		bv := c.tmp(ir.TBytes(0, 0), indent)
		fmt.Fprintf(&c.body, "%s%s.data = (const uint8_t *)%s.data;\n%s%s.len = %s.len;\n", indent, bv, ops[0], indent, bv, ops[0])
		return bv, false
	case ir.StrByteAt:
		ov := c.tmp(ir.TOption(ir.TUInt8()), indent)
		fmt.Fprintf(&c.body, "%sif ((uint64_t)(%s) < (uint64_t)%s.len) { %s.is_some = true; %s.value = (uint8_t)%s.data[(size_t)(%s)]; }\n",
			indent, ops[1], ops[0], ov, ov, ops[0], ops[1])
		return ov, false
	case ir.StrScalarAt:
		ov := c.tmp(ir.TOption(ir.TUInt32()), indent)
		fmt.Fprintf(&c.body, "%s{ uint32_t cp = 0; if (f5_utf8_scalar_at(%s.data, %s.len, (uint64_t)(%s), &cp)) { %s.is_some = true; %s.value = cp; } }\n",
			indent, ops[0], ops[0], ops[1], ov, ov)
		return ov, false
	case ir.StrTrim:
		c.em.needStrTrim = true
		sub := fmt.Sprintf("tr_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%s%s %s = f5_str_trim(%s);\n", indent, c.em.strTypeName(), sub, ops[0])
		return c.emitCheckedStrReturn(sub, isRes, outRT, okRT, e.Capacity, indent, e.Span), false
	case ir.StrByteSlice:
		sv := fmt.Sprintf("bs_%d", c.em.allocID())
		stV := fmt.Sprintf("st_%d", c.em.allocID())
		enV := fmt.Sprintf("en_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%suint64_t %s = (uint64_t)(%s); uint64_t %s = (uint64_t)(%s);\n", indent, stV, ops[1], enV, ops[2])
		outV := c.tmp(outRT, indent)
		fmt.Fprintf(&c.body, "%sif (%s > %s) {\n", indent, stV, enV)
		c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "byte_slice inverted range", c.em.statusConst("ERR_BOUNDS"), indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s} else {\n", indent)
		fmt.Fprintf(&c.body, "%s    uint64_t n = (uint64_t)%s.len;\n", indent, ops[0])
		fmt.Fprintf(&c.body, "%s    if (%s > n) { %s = n; }\n%s    if (%s > n) { %s = n; }\n", indent, stV, stV, indent, enV, enV)
		fmt.Fprintf(&c.body, "%s    %s %s;\n%s    %s.data = (%s > %s) ? (%s.data + (size_t)%s) : \"\";\n%s    %s.len = (size_t)(%s - %s);\n",
			indent, c.em.strTypeName(), sv, indent, sv, enV, stV, ops[0], stV, indent, sv, enV, stV)
		inner := c.emitCheckedStrReturn(sv, isRes, outRT, okRT, e.Capacity, indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s    %s = %s;\n%s}\n", indent, outV, inner, indent)
		return outV, false
	case ir.StrFromBytes:
		sv := fmt.Sprintf("fb_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%s%s %s;\n%s%s.data = (const char *)%s.data;\n%s%s.len = %s.len;\n",
			indent, c.em.strTypeName(), sv, indent, sv, ops[0], indent, sv, ops[0])
		return c.emitCheckedStrReturn(sv, isRes, outRT, okRT, e.Capacity, indent, e.Span), false
	default:
		c.em.reject(e.Span, "target c99 does not support string op %q", e.StringOp)
		return "0", false
	}
}

func (c *fnCompiler) emitCheckedStrReturn(sub string, isRes bool, outRT, okRT *ir.Type, capLim uint64, indent string, sp ir.Span) string {
	c.em.needUTF8 = true
	var minL, maxL uint64
	if okRT != nil && okRT.Kind == ir.TypeUtf8 {
		minL, maxL = okRT.Min, okRT.Max
	}
	if capLim > 0 && (maxL == 0 || capLim < maxL) {
		maxL = capLim
	}
	outV := c.tmp(outRT, indent)
	fmt.Fprintf(&c.body, "%sif (!f5_utf8_valid((const unsigned char *)%s.data, %s.len)) {\n", indent, sub, sub)
	c.emitWrapErr(isRes, outRT, outV, "E-INVALID-UTF8", "invalid UTF-8", c.em.statusConst("ERR_INVALID_UTF8"), indent+"    ", sp)
	if minL > 0 || maxL > 0 {
		var conds []string
		if minL > 0 {
			conds = append(conds, fmt.Sprintf("%s.len < (size_t)%s", sub, cUint64Lit(minL)))
		}
		if maxL > 0 {
			conds = append(conds, fmt.Sprintf("%s.len > (size_t)%s", sub, cUint64Lit(maxL)))
		}
		fmt.Fprintf(&c.body, "%s} else if (%s) {\n", indent, strings.Join(conds, " || "))
		c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "length out of bounds", c.em.statusConst("ERR_BOUNDS"), indent+"    ", sp)
	}
	fmt.Fprintf(&c.body, "%s} else {\n", indent)
	if isRes {
		fmt.Fprintf(&c.body, "%s    %s.is_ok = true;\n%s    %s.data.ok = %s;\n", indent, outV, indent, outV, sub)
	} else {
		fmt.Fprintf(&c.body, "%s    %s = %s;\n", indent, outV, sub)
	}
	fmt.Fprintf(&c.body, "%s}\n", indent)
	return outV
}

func (c *fnCompiler) emitBytesOp(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	c.em.needBytes = true
	var opExprs []*ir.Expr
	if e.Target != nil {
		opExprs = append(opExprs, e.Target)
	}
	if e.Value != nil {
		opExprs = append(opExprs, e.Value)
	}
	opExprs = append(opExprs, e.Args...)
	ops := make([]string, len(opExprs))
	for i, oe := range opExprs {
		ov, exited := c.emitExpr(scope, oe, nil, indent)
		if exited {
			return "", true
		}
		ops[i] = ov
	}
	outRT := c.em.resolveAlias(resT)
	isRes := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isRes {
		okRT = c.em.resolveAlias(outRT.Elem)
	}
	switch e.BytesOp {
	case ir.BytesLen:
		return fmt.Sprintf("((uint64_t)%s.len)", ops[0]), false
	case ir.BytesEq:
		return fmt.Sprintf("f5_mem_eq(%s.data, %s.len, %s.data, %s.len)", ops[0], ops[0], ops[1], ops[1]), false
	case ir.BytesAt:
		ov := c.tmp(ir.TOption(ir.TUInt8()), indent)
		fmt.Fprintf(&c.body, "%sif ((uint64_t)(%s) < (uint64_t)%s.len) { %s.is_some = true; %s.value = %s.data[(size_t)(%s)]; }\n",
			indent, ops[1], ops[0], ov, ov, ops[0], ops[1])
		return ov, false
	case ir.BytesSlice:
		stV := fmt.Sprintf("st_%d", c.em.allocID())
		enV := fmt.Sprintf("en_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%suint64_t %s = (uint64_t)(%s); uint64_t %s = (uint64_t)(%s);\n", indent, stV, ops[1], enV, ops[2])
		outV := c.tmp(outRT, indent)
		fmt.Fprintf(&c.body, "%sif (%s > %s) {\n", indent, stV, enV)
		c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "bytes_slice inverted range", c.em.statusConst("ERR_BOUNDS"), indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s} else {\n", indent)
		fmt.Fprintf(&c.body, "%s    uint64_t n = (uint64_t)%s.len;\n", indent, ops[0])
		fmt.Fprintf(&c.body, "%s    if (%s > n) { %s = n; }\n%s    if (%s > n) { %s = n; }\n", indent, stV, stV, indent, enV, enV)
		fmt.Fprintf(&c.body, "%s    size_t slen = (size_t)(%s - %s);\n", indent, enV, stV)
		var minL, maxL uint64
		if okRT != nil && okRT.Kind == ir.TypeBytes {
			minL, maxL = okRT.Min, okRT.Max
		}
		if e.Capacity > 0 && (maxL == 0 || e.Capacity < maxL) {
			maxL = e.Capacity
		}
		if minL > 0 || maxL > 0 {
			var conds []string
			if minL > 0 {
				conds = append(conds, fmt.Sprintf("slen < (size_t)%s", cUint64Lit(minL)))
			}
			if maxL > 0 {
				conds = append(conds, fmt.Sprintf("slen > (size_t)%s", cUint64Lit(maxL)))
			}
			fmt.Fprintf(&c.body, "%s    if (%s) {\n", indent, strings.Join(conds, " || "))
			c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "length out of bounds", c.em.statusConst("ERR_BOUNDS"), indent+"        ", e.Span)
			fmt.Fprintf(&c.body, "%s    } else {\n", indent)
		}
		if isRes {
			fmt.Fprintf(&c.body, "%s        %s.is_ok = true;\n%s        %s.data.ok.data = (slen > 0) ? (%s.data + (size_t)%s) : NULL;\n%s        %s.data.ok.len = slen;\n",
				indent, outV, indent, outV, ops[0], stV, indent, outV)
		} else {
			fmt.Fprintf(&c.body, "%s        %s.data = (slen > 0) ? (%s.data + (size_t)%s) : NULL;\n%s        %s.len = slen;\n",
				indent, outV, ops[0], stV, indent, outV)
		}
		if minL > 0 || maxL > 0 {
			fmt.Fprintf(&c.body, "%s    }\n", indent)
		}
		fmt.Fprintf(&c.body, "%s}\n", indent)
		return outV, false
	default:
		c.em.reject(e.Span, "target c99 does not support bytes op %q", e.BytesOp)
		return "0", false
	}
}

func (c *fnCompiler) emitCollOp(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	tv, exited := c.emitExpr(scope, e.Target, nil, indent)
	if exited {
		return "", true
	}
	tt := c.em.resolveAlias(c.inferType(scope, e.Target, nil))
	if tt == nil || tt.Kind != ir.TypeSeq {
		c.em.reject(e.Span, "target c99 does not support collection op %q on non-Seq target", e.CollOp)
		return "0", false
	}
	args := make([]string, len(e.Args))
	for i, a := range e.Args {
		av, aExit := c.emitExpr(scope, a, nil, indent)
		if aExit {
			return "", true
		}
		args[i] = av
	}
	outRT := c.em.resolveAlias(resT)
	isRes := outRT != nil && outRT.Kind == ir.TypeResult
	okRT := outRT
	if isRes {
		okRT = c.em.resolveAlias(outRT.Elem)
	}
	switch e.CollOp {
	case ir.CollSeqLen:
		return fmt.Sprintf("((uint64_t)%s.len)", tv), false
	case ir.CollSeqGet:
		ov := c.tmp(ir.TOption(tt.Elem), indent)
		fmt.Fprintf(&c.body, "%sif ((uint64_t)(%s) < (uint64_t)%s.len) { %s.is_some = true; %s.value = %s.data[(size_t)(%s)]; }\n",
			indent, args[0], tv, ov, ov, tv, args[0])
		return ov, false
	case ir.CollSeqReverse:
		ov := c.tmp(tt, indent)
		fmt.Fprintf(&c.body, "%s%s.len = %s.len;\n", indent, ov, tv)
		idx := fmt.Sprintf("i_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%s{ size_t %s; for (%s = 0; %s < %s.len; %s++) { %s.data[%s] = %s.data[%s.len - 1 - %s]; } }\n",
			indent, idx, idx, idx, tv, idx, ov, idx, tv, tv, idx)
		return ov, false
	case ir.CollSeqAppend:
		if okRT == nil || okRT.Kind != ir.TypeSeq {
			c.em.reject(e.Span, "seq_append missing target Seq type")
			return "0", false
		}
		capLim := okRT.Max
		if e.Capacity > 0 && e.Capacity < capLim {
			capLim = e.Capacity
		}
		outV := c.tmp(outRT, indent)
		if okRT.Min > 0 {
			fmt.Fprintf(&c.body, "%sif ((uint64_t)%s.len + 1 > %s || (uint64_t)%s.len + 1 < %s) {\n", indent, tv, cUint64Lit(capLim), tv, cUint64Lit(okRT.Min))
		} else {
			fmt.Fprintf(&c.body, "%sif ((uint64_t)%s.len + 1 > %s) {\n", indent, tv, cUint64Lit(capLim))
		}
		c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "seq_append capacity exceeded", c.em.statusConst("ERR_BOUNDS"), indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s} else {\n", indent)
		dst := outV
		if isRes {
			fmt.Fprintf(&c.body, "%s    %s.is_ok = true;\n", indent, outV)
			dst = outV + ".data.ok"
		}
		idx := fmt.Sprintf("i_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%s    { size_t %s; for (%s = 0; %s < %s.len; %s++) { %s.data[%s] = %s.data[%s]; } }\n",
			indent, idx, idx, idx, tv, idx, dst, idx, tv, idx)
		c.assignValue(fmt.Sprintf("%s.data[%s.len]", dst, tv), okRT.Elem, args[0], c.inferType(scope, e.Args[0], okRT.Elem), indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s    %s.len = %s.len + 1;\n%s}\n", indent, dst, tv, indent)
		return outV, false
	case ir.CollSeqConcat:
		if okRT == nil || okRT.Kind != ir.TypeSeq {
			c.em.reject(e.Span, "seq_concat missing target Seq type")
			return "0", false
		}
		capLim := okRT.Max
		if e.Capacity > 0 && e.Capacity < capLim {
			capLim = e.Capacity
		}
		outV := c.tmp(outRT, indent)
		if okRT.Min > 0 {
			fmt.Fprintf(&c.body, "%sif ((uint64_t)%s.len + (uint64_t)%s.len > %s || (uint64_t)%s.len + (uint64_t)%s.len < %s) {\n", indent, tv, args[0], cUint64Lit(capLim), tv, args[0], cUint64Lit(okRT.Min))
		} else {
			fmt.Fprintf(&c.body, "%sif ((uint64_t)%s.len + (uint64_t)%s.len > %s) {\n", indent, tv, args[0], cUint64Lit(capLim))
		}
		c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "seq_concat capacity exceeded", c.em.statusConst("ERR_BOUNDS"), indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s} else {\n", indent)
		dst := outV
		if isRes {
			fmt.Fprintf(&c.body, "%s    %s.is_ok = true;\n", indent, outV)
			dst = outV + ".data.ok"
		}
		idx := fmt.Sprintf("i_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%s    { size_t %s; for (%s = 0; %s < %s.len; %s++) { %s.data[%s] = %s.data[%s]; } }\n",
			indent, idx, idx, idx, tv, idx, dst, idx, tv, idx)
		fmt.Fprintf(&c.body, "%s    { size_t %s; for (%s = 0; %s < %s.len; %s++) { %s.data[%s.len + %s] = %s.data[%s]; } }\n",
			indent, idx, idx, idx, args[0], idx, dst, tv, idx, args[0], idx)
		fmt.Fprintf(&c.body, "%s    %s.len = %s.len + %s.len;\n%s}\n", indent, dst, tv, args[0], indent)
		return outV, false
	case ir.CollSeqSlice:
		if okRT == nil || okRT.Kind != ir.TypeSeq {
			c.em.reject(e.Span, "seq_slice missing target Seq type")
			return "0", false
		}
		capLim := okRT.Max
		if e.Capacity > 0 && e.Capacity < capLim {
			capLim = e.Capacity
		}
		stV := fmt.Sprintf("st_%d", c.em.allocID())
		enV := fmt.Sprintf("en_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%suint64_t %s = (uint64_t)(%s); uint64_t %s = (uint64_t)(%s);\n", indent, stV, args[0], enV, args[1])
		outV := c.tmp(outRT, indent)
		fmt.Fprintf(&c.body, "%sif (%s > %s) {\n", indent, stV, enV)
		c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "seq_slice inverted range", c.em.statusConst("ERR_BOUNDS"), indent+"    ", e.Span)
		fmt.Fprintf(&c.body, "%s} else {\n", indent)
		fmt.Fprintf(&c.body, "%s    uint64_t n = (uint64_t)%s.len;\n%s    if (%s > n) { %s = n; }\n%s    if (%s > n) { %s = n; }\n",
			indent, tv, indent, stV, stV, indent, enV, enV)
		fmt.Fprintf(&c.body, "%s    uint64_t slen = %s - %s;\n", indent, enV, stV)
		fmt.Fprintf(&c.body, "%s    if (slen > %s || slen < %s) {\n", indent, cUint64Lit(capLim), cUint64Lit(okRT.Min))
		c.emitWrapErr(isRes, outRT, outV, "E-BOUNDS", "seq_slice out of bounds", c.em.statusConst("ERR_BOUNDS"), indent+"        ", e.Span)
		fmt.Fprintf(&c.body, "%s    } else {\n", indent)
		dst := outV
		if isRes {
			fmt.Fprintf(&c.body, "%s        %s.is_ok = true;\n", indent, outV)
			dst = outV + ".data.ok"
		}
		idx := fmt.Sprintf("i_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%s        { size_t %s; for (%s = 0; %s < (size_t)slen; %s++) { %s.data[%s] = %s.data[(size_t)%s + %s]; } }\n",
			indent, idx, idx, idx, idx, dst, idx, tv, stV, idx)
		fmt.Fprintf(&c.body, "%s        %s.len = (size_t)slen;\n%s    }\n%s}\n", indent, dst, indent, indent)
		return outV, false
	default:
		c.em.reject(e.Span, "target c99 does not support collection op %q", e.CollOp)
		return "0", false
	}
}

func (c *fnCompiler) emitTimeOp(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	c.em.needTime = true
	c.em.needSigned = true
	var opExprs []*ir.Expr
	if e.Target != nil {
		opExprs = append(opExprs, e.Target)
	}
	if e.Value != nil {
		opExprs = append(opExprs, e.Value)
	}
	opExprs = append(opExprs, e.Args...)
	ops := make([]string, len(opExprs))
	opTypes := make([]*ir.Type, len(opExprs))
	for i, oe := range opExprs {
		ov, exited := c.emitExpr(scope, oe, nil, indent)
		if exited {
			return "", true
		}
		ops[i] = ov
		opTypes[i] = c.em.resolveAlias(c.inferType(scope, oe, nil))
	}
	outRT := c.em.resolveAlias(resT)
	switch e.TimeOp {
	case ir.TimeUnixMillis:
		return c.emitTimeConvert(ops[0], opTypes[0].Unit, ir.TimeMS, indent), false
	case ir.TimeFromUnixMS:
		ms := ops[0]
		if ir.IsUInt(opTypes[0]) {
			tmp := fmt.Sprintf("tm_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
			c.checkSt(fmt.Sprintf("f5_fit_signed_u64(false, (uint64_t)(%s), INT64_MIN, INT64_MAX, 0, &%s)", ops[0], tmp), indent)
			ms = tmp
		} else {
			ms = fmt.Sprintf("((int64_t)(%s))", ops[0])
		}
		u := e.TimeUnit
		if u == "" && outRT != nil && outRT.Kind == ir.TypeTimestamp {
			u = outRT.Unit
		}
		if u == "" {
			u = ir.TimeMS
		}
		return c.emitTimeConvert(ms, ir.TimeMS, u, indent), false
	case ir.TimeAdd, ir.DurationAdd:
		tmp := fmt.Sprintf("tm_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
		c.checkSt(fmt.Sprintf("f5_add_s(%s, %s, INT64_MIN, INT64_MAX, 0, &%s)", ops[0], ops[1], tmp), indent)
		return tmp, false
	case ir.TimeSub, ir.TimeDiff, ir.DurationSub:
		tmp := fmt.Sprintf("tm_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
		c.checkSt(fmt.Sprintf("f5_sub_s(%s, %s, INT64_MIN, INT64_MAX, 0, &%s)", ops[0], ops[1], tmp), indent)
		return tmp, false
	case ir.TimeCompare:
		return fmt.Sprintf("((int8_t)((%s < %s) ? -1 : ((%s > %s) ? 1 : 0)))", ops[0], ops[1], ops[0], ops[1]), false
	case ir.DurationMul:
		tmp := fmt.Sprintf("tm_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
		rhs := fmt.Sprintf("((int64_t)(%s))", ops[1])
		if ir.IsUInt(opTypes[1]) {
			rtmp := fmt.Sprintf("tr_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, rtmp)
			fmt.Fprintf(&c.body, "%sif (%s == 0) { %s = 0; } else {\n", indent, ops[0], tmp)
			c.checkSt(fmt.Sprintf("f5_fit_signed_u64(false, (uint64_t)(%s), INT64_MIN, INT64_MAX, 0, &%s)", ops[1], rtmp), indent+"    ")
			c.checkSt(fmt.Sprintf("f5_mul_s(%s, %s, INT64_MIN, INT64_MAX, 0, &%s)", ops[0], rtmp, tmp), indent+"    ")
			fmt.Fprintf(&c.body, "%s}\n", indent)
			return tmp, false
		}
		c.checkSt(fmt.Sprintf("f5_mul_s(%s, %s, INT64_MIN, INT64_MAX, 0, &%s)", ops[0], rhs, tmp), indent)
		return tmp, false
	case ir.DurationDiv:
		tmp := fmt.Sprintf("tm_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
		if ir.IsUInt(opTypes[1]) {
			fmt.Fprintf(&c.body, "%sif ((uint64_t)(%s) == 0) { ", indent, ops[1])
			c.fail(c.em.statusConst("ERR_DIV_BY_ZERO"), "")
			fmt.Fprintf(&c.body, "%s} else if ((uint64_t)(%s) > (uint64_t)INT64_MAX) {\n", indent, ops[1])
			fmt.Fprintf(&c.body, "%s    %s = (%s == INT64_MIN && (uint64_t)(%s) == (uint64_t)INT64_MAX + 1) ? -1 : 0;\n", indent, tmp, ops[0], ops[1])
			fmt.Fprintf(&c.body, "%s} else {\n", indent)
			c.checkSt(fmt.Sprintf("f5_div_s(%s, (int64_t)(uint64_t)(%s), INT64_MIN, INT64_MAX, 0, &%s)", ops[0], ops[1], tmp), indent+"    ")
			fmt.Fprintf(&c.body, "%s}\n", indent)
			return tmp, false
		}
		c.checkSt(fmt.Sprintf("f5_div_s(%s, (int64_t)(%s), INT64_MIN, INT64_MAX, 0, &%s)", ops[0], ops[1], tmp), indent)
		return tmp, false
	case ir.DurationToUnit:
		u := e.TimeUnit
		if u == "" && outRT != nil && outRT.Kind == ir.TypeDuration {
			u = outRT.Unit
		}
		if u == "" {
			u = opTypes[0].Unit
		}
		return c.emitTimeConvert(ops[0], opTypes[0].Unit, u, indent), false
	case ir.DurationFromUnit:
		if ir.IsUInt(opTypes[0]) {
			tmp := fmt.Sprintf("tm_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%sint64_t %s = 0;\n", indent, tmp)
			c.checkSt(fmt.Sprintf("f5_fit_signed_u64(false, (uint64_t)(%s), INT64_MIN, INT64_MAX, 0, &%s)", ops[0], tmp), indent)
			return tmp, false
		}
		return fmt.Sprintf("((int64_t)(%s))", ops[0]), false
	default:
		c.em.reject(e.Span, "target c99 does not support time op %q", e.TimeOp)
		return "0", false
	}
}

func (c *fnCompiler) emitFold(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	collE := e.Target
	if collE == nil && len(e.Args) > 0 {
		collE = e.Args[0]
	}
	cv, cExit := c.emitExpr(scope, collE, nil, indent)
	if cExit {
		return "", true
	}
	ct := c.em.resolveAlias(c.inferType(scope, collE, nil))
	if ct == nil || ct.Kind != ir.TypeSeq {
		c.em.reject(e.Span, "target c99 fold requires Seq target")
		return "0", false
	}
	iv, iExit := c.emitExpr(scope, e.Init, resT, indent)
	if iExit {
		return "", true
	}
	accT := resT
	accVar := c.tmp(accT, indent)
	c.assignValue(accVar, accT, iv, c.inferType(scope, e.Init, accT), indent, e.Span)
	id := c.em.allocID()
	idx := fmt.Sprintf("fi_%d", id)
	lf := &cLoopFrame{
		kind:       "fold",
		breakLabel: fmt.Sprintf("f5_fbrk_%d", id),
		contLabel:  fmt.Sprintf("f5_fcnt_%d", id),
		accVar:     accVar,
		accType:    accT,
	}
	fmt.Fprintf(&c.body, "%s{ size_t %s;\n", indent, idx)
	fmt.Fprintf(&c.body, "%sfor (%s = 0; %s < %s.len; %s++) {\n", indent, idx, idx, cv, idx)
	inner := indent + "    "
	if e.MaxSteps > 0 {
		fmt.Fprintf(&c.body, "%sif ((uint64_t)%s >= %s) { ", inner, idx, cUint64Lit(e.MaxSteps))
		c.fail(c.em.statusConst("ERR_BUDGET"), "")
		fmt.Fprintf(&c.body, "%s}\n", inner)
	}
	c.checkSt("f5_tick(ctx)", inner)
	stepScope := newCScope(scope)
	stepScope.loop = lf
	if e.ElemVar != "" && e.ElemVar != "_" {
		ev := fmt.Sprintf("v_%s_%d", sanitizeFrag(e.ElemVar), c.em.allocID())
		fmt.Fprintf(&c.body, "%s%s %s = %s.data[%s];\n%s(void)%s;\n", inner, c.em.cType(ct.Elem), ev, cv, idx, inner, ev)
		stepScope.vars[e.ElemVar] = &cBinding{cVar: ev, typ: ct.Elem}
	}
	if e.AccVar != "" && e.AccVar != "_" {
		av := fmt.Sprintf("v_%s_%d", sanitizeFrag(e.AccVar), c.em.allocID())
		fmt.Fprintf(&c.body, "%s%s %s = %s;\n%s(void)%s;\n", inner, c.em.cType(accT), av, accVar, inner, av)
		stepScope.vars[e.AccVar] = &cBinding{cVar: av, typ: accT}
	}
	if e.IndexVar != "" && e.IndexVar != "_" {
		ixv := fmt.Sprintf("v_%s_%d", sanitizeFrag(e.IndexVar), c.em.allocID())
		fmt.Fprintf(&c.body, "%suint64_t %s = (uint64_t)%s;\n%s(void)%s;\n", inner, ixv, idx, inner, ixv)
		stepScope.vars[e.IndexVar] = &cBinding{cVar: ixv, typ: ir.TUInt64()}
	}
	nv, sExit := c.emitExpr(stepScope, e.Step, accT, inner)
	if !sExit {
		c.assignValue(accVar, accT, nv, c.inferType(stepScope, e.Step, accT), inner, e.Span)
	}
	if lf.usedCont {
		fmt.Fprintf(&c.body, "%s%s: (void)0;\n", indent, lf.contLabel)
	}
	fmt.Fprintf(&c.body, "%s}\n", indent)
	if lf.usedBreak {
		fmt.Fprintf(&c.body, "%s%s: (void)0;\n", indent, lf.breakLabel)
	}
	fmt.Fprintf(&c.body, "%s}\n", indent)
	return accVar, false
}

func (c *fnCompiler) emitRepeatExpr(scope *cScope, e *ir.Expr, resT *ir.Type, indent string) (string, bool) {
	loopScope := newCScope(scope)
	inits := make([]*cBinding, len(e.Inits))
	for i, in := range e.Inits {
		vv, exited := c.emitExpr(loopScope, in.Value, in.Type, indent)
		if exited {
			return "", true
		}
		vt := in.Type
		if vt == nil {
			vt = c.inferType(loopScope, in.Value, nil)
		}
		c.em.registerType(vt, in.Span)
		cv := fmt.Sprintf("v_%s_%d", sanitizeFrag(in.Name), c.em.allocID())
		fmt.Fprintf(&c.body, "%s%s %s;\n", indent, c.em.cType(vt), cv)
		c.assignValue(cv, vt, vv, c.inferType(loopScope, in.Value, vt), indent, in.Span)
		fmt.Fprintf(&c.body, "%s(void)%s;\n", indent, cv)
		b := &cBinding{cVar: cv, typ: vt}
		loopScope.vars[in.Name] = b
		inits[i] = b
	}
	isUnit := c.em.isUnitType(resT)
	var outVar string
	if !isUnit {
		outVar = c.tmp(resT, indent)
	}
	id := c.em.allocID()
	iv := fmt.Sprintf("ri_%d", id)
	lf := &cLoopFrame{
		kind:       "repeat",
		irLabel:    e.Label,
		breakLabel: fmt.Sprintf("f5_rbrk_%d", id),
		contLabel:  fmt.Sprintf("f5_rcnt_%d", id),
		resVar:     outVar,
		resType:    resT,
		inits:      inits,
	}
	loopScope.loop = lf
	fmt.Fprintf(&c.body, "%s{ uint64_t %s;\n", indent, iv)
	fmt.Fprintf(&c.body, "%sfor (%s = 0; %s < %s; %s++) {\n", indent, iv, iv, cUint64Lit(e.MaxIters), iv)
	inner := indent + "    "
	c.checkSt("f5_tick(ctx)", inner)
	bv, bExit := c.emitExpr(newCScope(loopScope), e.Body, resT, inner)
	if !bExit && !isUnit {
		c.assignValue(outVar, resT, bv, c.inferType(loopScope, e.Body, resT), inner, e.Span)
	}
	if lf.usedCont {
		fmt.Fprintf(&c.body, "%s%s: (void)0;\n", indent, lf.contLabel)
	}
	fmt.Fprintf(&c.body, "%s}\n", indent)
	if lf.usedBreak {
		fmt.Fprintf(&c.body, "%s%s: (void)0;\n", indent, lf.breakLabel)
	}
	fmt.Fprintf(&c.body, "%s}\n", indent)
	if isUnit {
		return "0", false
	}
	return outVar, false
}
