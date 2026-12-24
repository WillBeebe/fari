// Fari 2 Go comparison, between, set/phrase test, and boolean condition lowering.

package compiler

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/goemitpolicy"
)

func (g *tier1Go) emitLegacyCmp(op, lc, rc string) string {
	lRep, rRep := g.varRep(lc), g.varRep(rc)
	if lRep == rRep && lRep != repSlice {
		return lc + " " + op + " " + rc
	}
	g.needSlices = true
	e := "slices.Equal(" + g.boxVal(goVal{lc, lRep}) + ", " + g.boxVal(goVal{rc, rRep}) + ")"
	if op == "!=" {
		return "!" + e
	}
	return e
}

func (g *tier1Go) emitSliceLitCmp(op, sliceCode string, toks []uint16) string {
	var arr string
	var tok0 uint16
	if len(toks) == 1 {
		tok0 = toks[0]
	} else if len(toks) >= 2 {
		arr = g.hoistArray(toks)
	}
	sl, err := goemitpolicy.TryEmitSliceLitCmp(op, uint64(len(toks)), tok0)
	if err != nil {
		return "false"
	}
	if sl.F0 {
		g.needSlices = true
	}
	var b bytes.Buffer
	writeGoParts(&b, sl.F1, "", sliceCode, arr)
	return b.String()
}

func (g *tier1Go) emitCmpExprs(op, lhsCode string, lhsExpr *expr, rhsCode string, rhsExpr *expr, lookup func(string) string) string {
	var lhs *goVal
	if lhsExpr == nil {
		v := goVal{lhsCode, g.varRep(lhsCode)}
		lhs = &v
	}
	return g.emitCmpVal(op, lhs, lhsExpr, rhsCode, rhsExpr, lookup)
}

func (g *tier1Go) emitCmpVal(op string, lhs *goVal, lhsExpr *expr, rhsCode string, rhsExpr *expr, lookup func(string) string) string {
	if op == "==" || op == "!=" {
		var lv, rv goVal
		if lhsExpr != nil {
			lv = g.emitVal(lhsExpr, lookup)
		} else {
			lv = *lhs
		}
		if rhsExpr != nil {
			rv = g.emitVal(rhsExpr, lookup)
		} else {
			rv = goVal{rhsCode, g.varRep(rhsCode)}
		}
		if lv.rep == rv.rep && lv.rep != repSlice {
			return lv.code + " " + op + " " + rv.code
		}
		if lv.rep == repSlice && rhsExpr != nil && rhsExpr.kind == exprLit {
			return g.emitSliceLitCmp(op, lv.code, litExprTokens(rhsExpr))
		}
		if rv.rep == repSlice && lhsExpr != nil && lhsExpr.kind == exprLit {
			return g.emitSliceLitCmp(op, rv.code, litExprTokens(lhsExpr))
		}
		g.needSlices = true
		e := "slices.Equal(" + g.boxVal(lv) + ", " + g.boxVal(rv) + ")"
		if op == "!=" {
			return "!" + e
		}
		return e
	}
	var lv, rv string
	if lhsExpr != nil {
		lv = g.emitExprUint64(lhsExpr, lookup)
	} else if lhs.rep == repUint64 {
		lv = lhs.code
	} else {
		lv = g.decodeToUint64(lhs.code)
	}
	if rhsExpr != nil {
		rv = g.emitExprUint64(rhsExpr, lookup)
	} else if g.varRep(rhsCode) == repUint64 {
		rv = rhsCode
	} else {
		rv = g.decodeToUint64(rhsCode)
	}
	return lv + " " + op + " " + rv
}

func (g *tier1Go) emitBetweenExpr(lhsCode string, lhsExpr, lo, hi *expr, lookup func(string) string) string {
	var lhs *goVal
	if lhsExpr == nil {
		v := goVal{lhsCode, g.varRep(lhsCode)}
		lhs = &v
	}
	return g.emitBetweenVal(lhs, lhsExpr, lo, hi, lookup)
}

func (g *tier1Go) emitBetweenVal(lhs *goVal, lhsExpr, lo, hi *expr, lookup func(string) string) string {
	var lv string
	if lhsExpr != nil {
		lv = g.emitExprUint64(lhsExpr, lookup)
	} else if lhs.rep == repUint64 {
		lv = lhs.code
	} else {
		lv = g.decodeToUint64(lhs.code)
	}
	loLit := lo != nil && lo.kind == exprLit && lo.isNum
	hiLit := hi != nil && hi.kind == exprLit && hi.isNum
	var lov, hiv string
	if loLit {
		lov = "uint64(" + strconv.FormatUint(lo.numVal, 10) + ")"
	} else {
		lov = g.emitExprUint64(lo, lookup)
	}
	if hiLit {
		hiv = "uint64(" + strconv.FormatUint(hi.numVal, 10) + ")"
	} else {
		hiv = g.emitExprUint64(hi, lookup)
	}
	if loLit && hiLit {
		if lo.numVal > hi.numVal {
			g.emitFailMsg("invalid between range")
			return "false"
		}
	} else {
		g.open("if ", lov, " > ", hiv)
		g.emitFailMsg("invalid between range")
		g.close()
	}
	needLo := !(loLit && lo.numVal == 0)
	needHi := !(hiLit && hi.numVal == ^uint64(0))
	switch {
	case !needLo && !needHi:
		return "true"
	case !needLo:
		return lv + " <= " + hiv
	case !needHi:
		return lv + " >= " + lov
	default:
		if !isSimpleGoAtom(lv) {
			tmp := g.fresh("bv")
			g.ln(tmp, " := ", lv)
			lv = tmp
		}
		return "(" + lv + " >= " + lov + " && " + lv + " <= " + hiv + ")"
	}
}

func (g *tier1Go) emitSetTestExpr(op string, lv goVal, setName string) string {
	var sv string
	if lv.rep == repString {
		sv = lv.code
	} else {
		sv = g.decodeToText(g.boxVal(lv), 0, "")
	}
	members := g.uniqueSetMembers(setName)
	hasAC := op == "contains" && len(members) >= 4 && g.getACDFA(setName, members) != nil
	plan, err := goemitpolicy.TryPlanSetTest(op, uint64(len(members)), hasAC)
	if err != nil {
		return "false"
	}
	if plan.UsedSetMap {
		g.usedSetMap[setName] = true
	}
	if plan.UsedSetFn {
		g.usedSetFn[setName] = true
	}
	if plan.UsedSetSlice {
		g.usedSetSlice[setName] = true
	}
	if plan.UsedSetAc {
		if g.usedSetAC == nil {
			g.usedSetAC = map[string]bool{}
		}
		g.usedSetAC[setName] = true
	}
	if plan.NeedStrings {
		g.needStrings = true
	}
	switch plan.Mode {
	case 0:
		return strconv.FormatBool(plan.ConstBool)
	case 1:
		return sv + " == " + strconv.Quote(members[0])
	case 2:
		return g.setVar("has_", setName) + "(" + sv + ")"
	case 3:
		*[3]*bool{&g.needAnyInEq, &g.needAllInEq, &g.needNoneInEq}[plan.NeedFlag] = true
		return g.h(plan.Helper) + "(" + sv + ", " + strconv.Quote(members[0]) + ")"
	case 4:
		*[3]*bool{&g.needAnyInFn, &g.needAllInFn, &g.needNoneInFn}[plan.NeedFlag] = true
		return g.h(plan.Helper) + "(" + sv + ", " + g.setVar("has_", setName) + ")"
	case 5:
		*[3]*bool{&g.needAnyInMap, &g.needAllInMap, &g.needNoneInMap}[plan.NeedFlag] = true
		return g.h(plan.Helper) + "(" + sv + ", " + g.setVar("setm_", setName) + ")"
	case 6:
		return g.setVar("hasc_", setName) + "(" + sv + ")"
	case 7:
		if len(members) > 1 && !isSimpleGoAtom(sv) {
			tmp := g.fresh("sv")
			g.ln(tmp, " := ", sv)
			sv = tmp
		}
		var sb strings.Builder
		if len(members) > 1 {
			sb.WriteByte('(')
		}
		for k, m := range members {
			if k > 0 {
				sb.WriteString(" || ")
			}
			sb.WriteString(plan.StdFn + "(" + sv + ", " + strconv.Quote(m) + ")")
		}
		if len(members) > 1 {
			sb.WriteByte(')')
		}
		return sb.String()
	case 8:
		*[3]*bool{&g.needHasPrefix, &g.needHasSuffix, &g.needHasContains}[plan.NeedFlag] = true
		return g.h(plan.Helper) + "(" + sv + ", " + g.setVar("sets_", setName) + ")"
	}
	return "false"
}

func (g *tier1Go) condIsSimple(cd *cond, lookup func(string) string) bool {
	return g.isPureCond(cd, lookup, nil)
}

func negateBoolExpr(s string) string {
	inner := stripOuterParens(s)
	_, needParen := inspectGoExpr(inner, " &|!=<>+-*/^%")
	if !needParen {
		return "!" + inner
	}
	return "!(" + inner + ")"
}

func (g *tier1Go) emitCondExpr(cd *cond, lookup func(string) string) string {
	switch cd.kind {
	case condEmpty:
		v := g.emitVal(cd.left, lookup)
		if v.rep == repUint64 || v.rep == repBool {
			return "false"
		}
		return "len(" + v.code + ") == 0"
	case condVote:
		tv := lookup("@tally:" + cd.setName)
		out := g.fresh("vt")
		var wv, nv, ev string
		if cd.left != nil {
			wv = g.emitExpr(cd.left, lookup)
		}
		if cd.right != nil {
			nv = g.emitExprUint64(cd.right, lookup)
		}
		if cd.op == "majority" || cd.op == "unanimous" {
			ev = g.fresh("ve")
		}
		parts, err := goemitpolicy.TryEmitGoVoteCond(cd.op, cd.left != nil)
		if err != nil {
			panic(err)
		}
		g.writeParts(parts, out, tv, nv, wv, ev)
		if ev != "" {
			g.open("if ", ev, " != nil")
			g.emitRetErr(ev)
			g.close()
		}
		return out
	case condCmp:
		return g.emitCmpExprs(cd.op, "", cd.left, "", cd.right, lookup)
	case condBetween:
		return g.emitBetweenExpr("", cd.left, cd.lo, cd.hi, lookup)
	case condSet:
		return g.emitSetTestExpr(cd.op, g.emitVal(cd.left, lookup), cd.setName)
	case condNot:
		return negateBoolExpr(g.emitCondExpr(cd.a, lookup))
	case condAnd:
		return g.emitShortCircuitCond(true, cd.a, cd.b, lookup)
	case condOr:
		return g.emitShortCircuitCond(false, cd.a, cd.b, lookup)
	}
	return "false"
}

func (g *tier1Go) emitShortCircuitCond(isAnd bool, a, b *cond, lookup func(string) string) string {
	if g.condIsSimple(a, lookup) && g.condIsSimple(b, lookup) {
		op := " || "
		if isAnd {
			op = " && "
		}
		return "(" + g.emitCondExpr(a, lookup) + op + g.emitCondExpr(b, lookup) + ")"
	}
	prefix := "or"
	if isAnd {
		prefix = "and"
	}
	out := g.fresh(prefix)
	g.ln(out, " := false")
	g.openIf(g.emitCondExpr(a, lookup))
	if !isAnd {
		g.ln(out, " = true")
		g.elseOpen()
	}
	g.ln(out, " = ", g.emitCondExpr(b, lookup))
	g.close()
	return out
}

func (g *tier1Go) emitCond(cd *cond, lookup func(string) string) string {
	exprStr := g.emitCondExpr(cd, lookup)
	if isSimpleGoAtom(exprStr) {
		return exprStr
	}
	out := g.fresh("cond")
	g.ln(out, " := ", exprStr)
	return out
}
