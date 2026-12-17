// Fari 2 Go comparison, between, set/phrase test, and boolean condition lowering.

package compiler

import (
	"strconv"
	"strings"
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
	if len(toks) == 0 {
		if op == "!=" {
			return "len(" + sliceCode + ") != 0"
		}
		return "len(" + sliceCode + ") == 0"
	}
	if len(toks) == 1 {
		s := strconv.FormatUint(uint64(toks[0]), 10)
		if op == "!=" {
			return "(len(" + sliceCode + ") != 1 || " + sliceCode + "[0] != " + s + ")"
		}
		return "(len(" + sliceCode + ") == 1 && " + sliceCode + "[0] == " + s + ")"
	}
	g.needSlices = true
	arr := g.hoistArray(toks)
	if op == "!=" {
		return "!slices.Equal(" + sliceCode + ", " + arr + "[:])"
	}
	return "slices.Equal(" + sliceCode + ", " + arr + "[:])"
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

func (g *tier1Go) selectSetNeed(op string, needFlags [3]*bool, names [3]string) string {
	idx := 0
	switch op {
	case "all_in":
		idx = 1
	case "none_in":
		idx = 2
	}
	*needFlags[idx] = true
	return names[idx]
}

func (g *tier1Go) emitSetTestExpr(op string, lv goVal, setName string) string {
	var sv string
	if lv.rep == repString {
		sv = lv.code
	} else {
		sv = g.decodeToText(g.boxVal(lv), 0, "")
	}
	members := g.uniqueSetMembers(setName)
	switch op {
	case "in":
		if len(members) == 0 {
			return "false"
		}
		if len(members) == 1 {
			return sv + " == " + strconv.Quote(members[0])
		}
		if len(members) > 16 {
			g.usedSetMap[setName] = true
		}
		g.usedSetFn[setName] = true
		return g.setVar("has_", setName) + "(" + sv + ")"
	case "any_in", "all_in", "none_in":
		if len(members) == 0 {
			if op == "none_in" {
				return "true"
			}
			return "false"
		}
		if len(members) == 1 {
			fn := g.selectSetNeed(op,
				[3]*bool{&g.needAnyInEq, &g.needAllInEq, &g.needNoneInEq},
				[3]string{"anyInEq", "allInEq", "noneInEq"})
			return g.h(fn) + "(" + sv + ", " + strconv.Quote(members[0]) + ")"
		}
		if len(members) <= 16 {
			g.usedSetFn[setName] = true
			fn := g.selectSetNeed(op,
				[3]*bool{&g.needAnyInFn, &g.needAllInFn, &g.needNoneInFn},
				[3]string{"anyInFn", "allInFn", "noneInFn"})
			return g.h(fn) + "(" + sv + ", " + g.setVar("has_", setName) + ")"
		}
		g.usedSetMap[setName] = true
		fn := g.selectSetNeed(op,
			[3]*bool{&g.needAnyInMap, &g.needAllInMap, &g.needNoneInMap},
			[3]string{"anyInMap", "allInMap", "noneInMap"})
		return g.h(fn) + "(" + sv + ", " + g.setVar("setm_", setName) + ")"
	case "starts", "ends", "contains":
		if len(members) == 0 {
			return "false"
		}
		if op == "contains" && len(members) >= 4 {
			if g.getACDFA(setName, members) != nil {
				if g.usedSetAC == nil {
					g.usedSetAC = map[string]bool{}
				}
				g.usedSetAC[setName] = true
				return g.setVar("hasc_", setName) + "(" + sv + ")"
			}
		}
		g.needStrings = true
		if len(members) <= 3 {
			fn := "strings.HasPrefix"
			switch op {
			case "ends":
				fn = "strings.HasSuffix"
			case "contains":
				fn = "strings.Contains"
			}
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
				sb.WriteString(fn)
				sb.WriteByte('(')
				sb.WriteString(sv)
				sb.WriteString(", ")
				sb.WriteString(strconv.Quote(m))
				sb.WriteByte(')')
			}
			if len(members) > 1 {
				sb.WriteByte(')')
			}
			return sb.String()
		}
		g.usedSetSlice[setName] = true
		fn := "hasPrefix"
		switch op {
		case "starts":
			g.needHasPrefix = true
		case "ends":
			g.needHasSuffix = true
			fn = "hasSuffix"
		case "contains":
			g.needHasContains = true
			fn = "hasContains"
		}
		return g.h(fn) + "(" + sv + ", " + g.setVar("sets_", setName) + ")"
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
		switch cd.op {
		case "quorum":
			nv := g.emitExprUint64(cd.right, lookup)
			if cd.left == nil {
				g.ln(out, " := ", tv, ".Quorum(", nv, ")")
			} else {
				wv := g.emitExpr(cd.left, lookup)
				g.ln(out, " := ", tv, ".QuorumWord(", wv, ", ", nv, ")")
			}
		case "majority", "unanimous":
			wv := g.emitExpr(cd.left, lookup)
			nv := g.emitExprUint64(cd.right, lookup)
			ev := g.fresh("ve")
			fn := "Majority"
			if cd.op == "unanimous" {
				fn = "Unanimous"
			}
			g.ln(out, ", ", ev, " := ", tv, ".", fn, "(", wv, ", ", nv, ")")
			g.open("if ", ev, " != nil")
			g.emitRetErr(ev)
			g.close()
		case "veto":
			wv := g.emitExpr(cd.left, lookup)
			g.ln(out, " := ", tv, ".Veto(", wv, ")")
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
		if g.condIsSimple(cd.a, lookup) && g.condIsSimple(cd.b, lookup) {
			la := g.emitCondExpr(cd.a, lookup)
			rb := g.emitCondExpr(cd.b, lookup)
			return "(" + la + " && " + rb + ")"
		}
		out := g.fresh("and")
		g.ln(out, " := false")
		lv := g.emitCondExpr(cd.a, lookup)
		g.openIf(lv)
		rv := g.emitCondExpr(cd.b, lookup)
		g.ln(out, " = ", rv)
		g.close()
		return out
	case condOr:
		if g.condIsSimple(cd.a, lookup) && g.condIsSimple(cd.b, lookup) {
			la := g.emitCondExpr(cd.a, lookup)
			rb := g.emitCondExpr(cd.b, lookup)
			return "(" + la + " || " + rb + ")"
		}
		out := g.fresh("or")
		g.ln(out, " := false")
		lv := g.emitCondExpr(cd.a, lookup)
		g.openIf(lv)
		g.ln(out, " = true")
		g.elseOpen()
		rv := g.emitCondExpr(cd.b, lookup)
		g.ln(out, " = ", rv)
		g.close()
		return out
	}
	return "false"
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
