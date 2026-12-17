// Fari 2 Go expression lowering, unboxed/slice conversions, prefer, best of, and refrain calls.

package compiler

import (
	"strconv"
	"strings"
)

func (g *tier1Go) exprSliceLiteral(e *expr, lookup func(string) string) string {
	if e.kind == exprIdent {
		return lookup(e.name)
	}
	toks := litExprTokens(e)
	if len(toks) == 0 {
		return "[]uint16{}"
	}
	return "[]uint16{" + formatNumbers(toks) + "}"
}

func (g *tier1Go) boxVal(v goVal) string {
	switch v.rep {
	case repSlice:
		return v.code
	case repUint64:
		g.needEncUint = true
		return g.h("encodeUint64") + "(" + v.code + ")"
	case repString:
		if v.code == `""` {
			return "[]uint16{}"
		}
		g.needRawASCII = true
		return g.h("encodeASCII") + "(" + v.code + ")"
	case repBool:
		if v.code == "true" {
			return "[]uint16{1}"
		}
		if v.code == "false" {
			return "[]uint16{0}"
		}
		g.needEncBool = true
		return g.h("encodeBool") + "(" + v.code + ")"
	}
	return v.code
}

func (g *tier1Go) emitValAs(e *expr, want goRep, lookup func(string) string) string {
	switch want {
	case repUint64:
		return g.emitExprUint64(e, lookup)
	case repString:
		return g.emitExprString(e, lookup)
	case repBool:
		return g.emitExprBool(e, lookup)
	default:
		v := g.emitVal(e, lookup)
		if e.kind == exprLit {
			return g.exprSliceLiteral(e, lookup)
		}
		return g.boxVal(v)
	}
}

func (g *tier1Go) emitVal(e *expr, lookup func(string) string) goVal {
	rep := g.inferExprRep(e, lookup, nil)
	switch rep {
	case repUint64:
		return goVal{code: g.emitExprUint64(e, lookup), rep: repUint64}
	case repString:
		return goVal{code: g.emitExprString(e, lookup), rep: repString}
	case repBool:
		return goVal{code: g.emitExprBool(e, lookup), rep: repBool}
	}
	return goVal{code: g.emitExprSlice(e, lookup), rep: repSlice}
}

func (g *tier1Go) emitExprSlice(e *expr, lookup func(string) string) string {
	switch e.kind {
	case exprPrefer:
		return g.emitPrefer(e, repSlice, lookup)
	case exprBestOf:
		return g.emitBestOf(e, repSlice, lookup)
	case exprCall:
		return g.boxVal(g.emitCall(e, lookup))
	default:
		return g.exprSliceLiteral(e, lookup)
	}
}

func (g *tier1Go) emitExpr(e *expr, lookup func(string) string) string {
	e = g.foldExpr(e, nil)
	if e.kind == exprLit {
		return g.exprSliceLiteral(e, lookup)
	}
	return g.boxVal(g.emitVal(e, lookup))
}

func (g *tier1Go) emitExprUint64(e *expr, lookup func(string) string) string {
	switch e.kind {
	case exprLit:
		if e.isNum {
			return "uint64(" + strconv.FormatUint(e.numVal, 10) + ")"
		}
		return g.decodeToUint64(g.exprSliceLiteral(e, lookup))
	case exprIdent:
		code := lookup(e.name)
		if g.varRep(code) == repUint64 {
			return code
		}
		return g.decodeToUint64(code)
	case exprBin:
		lv := g.emitExprUint64(e.left, lookup)
		rv := g.emitExprUint64(e.right, lookup)
		res := g.fresh("n")
		switch e.op {
		case "plus":
			g.needMathBits = true
			cry := g.fresh("cry")
			g.ln(res, ", ", cry, " := bits.Add64(", lv, ", ", rv, ", 0)")
			g.open("if ", cry, " != 0")
			g.emitFailMsg("integer overflow")
			g.close()
		case "minus":
			g.needMathBits = true
			brw := g.fresh("brw")
			g.ln(res, ", ", brw, " := bits.Sub64(", lv, ", ", rv, ", 0)")
			g.open("if ", brw, " != 0")
			g.emitFailMsg("integer underflow")
			g.close()
		case "times":
			g.needMathBits = true
			hi := g.fresh("hi")
			g.ln(hi, ", ", res, " := bits.Mul64(", lv, ", ", rv, ")")
			g.open("if ", hi, " != 0")
			g.emitFailMsg("integer overflow")
			g.close()
		case "divided by":
			// Even unreachable Go code cannot divide by a constant zero.
			// Keep the error in Fari control flow so recourse can catch it.
			if e.right.kind == exprLit && e.right.isNum && e.right.numVal == 0 {
				divisor := g.fresh("divisor")
				g.ln(divisor, " := ", rv)
				rv = divisor
			}
			g.open("if ", rv, " == 0")
			g.emitFailMsg("division by zero")
			g.close()
			g.ln(res, " := ", lv, " / ", rv)
		case "percent of":
			g.needMathBits = true
			hi, lo, rem := g.fresh("phi"), g.fresh("plo"), g.fresh("prem")
			g.ln(hi, ", ", lo, " := bits.Mul64(", lv, ", ", rv, ")")
			g.open("if ", hi, " >= 100")
			g.emitFailMsg("integer overflow")
			g.close()
			g.ln(res, ", ", rem, " := bits.Div64(", hi, ", ", lo, ", 100)")
			g.ln("_ = ", rem)
		}
		return res
	case exprMinMax:
		res := g.fresh("mm")
		first := g.emitExprUint64(e.args[0], lookup)
		g.ln(res, " := ", first)
		cmpOp := " < "
		if e.op == "max" {
			cmpOp = " > "
		}
		for _, arg := range e.args[1:] {
			av := g.emitExprUint64(arg, lookup)
			g.open("if ", av, cmpOp, res)
			g.ln(res, " = ", av)
			g.close()
		}
		return res
	case exprCountOf:
		lv := g.emitVal(e.left, lookup)
		if lv.rep == repString {
			g.needCountOfStr = true
			return g.h("countOfStr") + "(" + lv.code + ")"
		}
		sv := g.decodeToText(g.boxVal(lv), 0, "")
		g.needCountOfStr = true
		return g.h("countOfStr") + "(" + sv + ")"
	case exprCountTally:
		tv := lookup("@tally:" + e.name)
		if e.left == nil {
			return tv + ".Cast()"
		}
		wv := g.emitExpr(e.left, lookup)
		return tv + ".CountWord(" + wv + ")"
	case exprPrefer:
		if g.inferExprRep(e, lookup, nil) == repUint64 {
			return g.emitPrefer(e, repUint64, lookup)
		}
		return g.decodeToUint64(g.emitPrefer(e, repSlice, lookup))
	case exprBestOf:
		if g.inferExprRep(e, lookup, nil) == repUint64 {
			return g.emitBestOf(e, repUint64, lookup)
		}
		return g.decodeToUint64(g.emitBestOf(e, repSlice, lookup))
	case exprCall:
		v := g.emitCall(e, lookup)
		if v.rep == repUint64 {
			return v.code
		}
		return g.decodeToUint64(g.boxVal(v))
	}
	return "uint64(0)"
}

func (g *tier1Go) emitExprString(e *expr, lookup func(string) string) string {
	switch e.kind {
	case exprLit:
		if e.isStr {
			return strconv.Quote(e.strVal)
		}
		return g.decodeToText(g.exprSliceLiteral(e, lookup), 0, "")
	case exprIdent:
		code := lookup(e.name)
		if g.varRep(code) == repString {
			return code
		}
		return g.decodeToText(code, 0, "")
	case exprFirstOf, exprAfter, exprLower, exprTrim:
		lv := g.emitVal(e.left, lookup)
		var sv string
		if lv.rep == repString {
			sv = lv.code
		} else {
			sv = g.decodeToText(g.boxVal(lv), 0, "")
		}
		switch e.kind {
		case exprFirstOf:
			g.needFirstOfStr = true
			return g.h("firstOfStr") + "(" + sv + ")"
		case exprAfter:
			g.needAfterStr = true
			return g.h("afterStr") + "(" + sv + ")"
		case exprLower:
			g.needLowerStr = true
			return g.h("lowerStr") + "(" + sv + ")"
		case exprTrim:
			g.needTrimStr = true
			return g.h("trimStr") + "(" + sv + ")"
		}
	case exprPrefer:
		if g.inferExprRep(e, lookup, nil) == repString {
			return g.emitPrefer(e, repString, lookup)
		}
		return g.decodeToText(g.emitPrefer(e, repSlice, lookup), 0, "")
	case exprBestOf:
		if g.inferExprRep(e, lookup, nil) == repString {
			return g.emitBestOf(e, repString, lookup)
		}
		return g.decodeToText(g.emitBestOf(e, repSlice, lookup), 0, "")
	case exprCall:
		v := g.emitCall(e, lookup)
		if v.rep == repString {
			return v.code
		}
		return g.decodeToText(g.boxVal(v), 0, "")
	}
	return `""`
}

func (g *tier1Go) emitExprBool(e *expr, lookup func(string) string) string {
	switch e.kind {
	case exprLit:
		if e.isBool {
			return strconv.FormatBool(e.boolVal)
		}
		return g.decodeToBool(g.exprSliceLiteral(e, lookup))
	case exprIdent:
		code := lookup(e.name)
		if g.varRep(code) == repBool {
			return code
		}
		return g.decodeToBool(code)
	case exprPrefer:
		if g.inferExprRep(e, lookup, nil) == repBool {
			return g.emitPrefer(e, repBool, lookup)
		}
		return g.decodeToBool(g.emitPrefer(e, repSlice, lookup))
	case exprBestOf:
		if g.inferExprRep(e, lookup, nil) == repBool {
			return g.emitBestOf(e, repBool, lookup)
		}
		return g.decodeToBool(g.emitBestOf(e, repSlice, lookup))
	case exprCall:
		v := g.emitCall(e, lookup)
		if v.rep == repBool {
			return v.code
		}
		return g.decodeToBool(g.boxVal(v))
	}
	return "false"
}

func (g *tier1Go) emitPrefer(e *expr, rep goRep, lookup func(string) string) string {
	if e.preferCond != nil {
		if rep == repUint64 || rep == repBool {
			cv := g.emitCondExpr(e.preferCond, lookup)
			guard := cv
			if e.preferUnless {
				guard = negateBoolExpr(cv)
			}
			out := g.fresh("pf")
			g.ln("var ", out, " ", goTypeStr(rep))
			g.openIf(guard)
			g.ln(out, " = ", g.emitValAs(e.args[0], rep, lookup))
			g.elseOpen()
			g.ln(out, " = ", g.emitValAs(e.args[1], rep, lookup))
			g.close()
			return out
		}
		out := g.fresh("pf")
		used := g.fresh("pfu")
		g.ln("var ", out, " ", goTypeStr(rep))
		g.ln(used, " := false")
		cv := g.emitCondExpr(e.preferCond, lookup)
		guard := cv
		if e.preferUnless {
			guard = negateBoolExpr(cv)
		}
		g.openIf(guard)
		v0 := g.emitValAs(e.args[0], rep, lookup)
		g.open("if len(", v0, ") > 0")
		g.ln(out, " = ", v0)
		g.ln(used, " = true")
		g.close()
		g.close()
		g.open("if !", used)
		v1 := g.emitValAs(e.args[1], rep, lookup)
		g.ln(out, " = ", v1)
		g.close()
		if rep == repSlice {
			g.open("if ", out, " == nil")
			g.ln(out, " = []uint16{}")
			g.close()
		}
		return out
	}

	if rep == repUint64 || rep == repBool {
		return g.emitValAs(e.args[0], rep, lookup)
	}
	out := g.fresh("pf")
	g.ln("var ", out, " ", goTypeStr(rep))
	for idx, arg := range e.args {
		if idx == 0 {
			g.ln(out, " = ", g.emitValAs(arg, rep, lookup))
		} else {
			g.open("if len(", out, ") == 0")
			g.ln(out, " = ", g.emitValAs(arg, rep, lookup))
			g.close()
		}
	}
	if rep == repSlice {
		g.open("if ", out, " == nil")
		g.ln(out, " = []uint16{}")
		g.close()
	}
	return out
}

func (g *tier1Go) emitBestOf(e *expr, rep goRep, lookup func(string) string) string {
	c0 := g.emitValAs(e.args[0], rep, lookup)
	s0 := g.emitExprUint64(e.scores[0], lookup)
	bc, bs := g.fresh("bc"), g.fresh("bs")
	g.ln(bc, ", ", bs, " := ", c0, ", ", s0)
	var tied string
	if e.tiebreak == "fail" {
		tied = g.fresh("bt")
		g.ln(tied, " := false")
	}
	cmp := " > "
	if e.op == "lowest" {
		cmp = " < "
	}
	for k := 1; k < len(e.args); k++ {
		ck := g.emitValAs(e.args[k], rep, lookup)
		sk := g.emitExprUint64(e.scores[k], lookup)
		g.open("if ", sk, cmp, bs)
		g.ln(bc, ", ", bs, " = ", ck, ", ", sk)
		if tied != "" {
			g.ln(tied, " = false")
		}
		g.elseIfOpen(sk + " == " + bs)
		switch e.tiebreak {
		case "last":
			g.ln(bc, " = ", ck)
		case "lexical":
			switch rep {
			case repString:
				g.open("if ", ck, " < ", bc)
				g.ln(bc, " = ", ck)
				g.close()
			case repUint64:
				g.needNibbleCmp = true
				g.needMathBits = true
				g.open("if ", g.h("cmpNibbleUint64"), "(", ck, ", ", bc, ") < 0")
				g.ln(bc, " = ", ck)
				g.close()
			case repBool:
				g.open("if !", ck, " && ", bc)
				g.ln(bc, " = false")
				g.close()
			default:
				g.needSlices = true
				g.open("if slices.Compare(", ck, ", ", bc, ") < 0")
				g.ln(bc, " = ", ck)
				g.close()
			}
		case "fail":
			g.ln(tied, " = true")
		}
		g.close()
	}
	if tied != "" {
		g.open("if ", tied)
		g.emitFailMsg("tie in best of")
		g.close()
	}
	g.ln("_ = ", bs)
	return bc
}

func (g *tier1Go) emitCall(e *expr, lookup func(string) string) goVal {
	argReps := make([]goRep, len(e.args))
	for i, arg := range e.args {
		argReps[i] = g.inferExprRep(arg, lookup, nil)
	}
	var sp *refSpec
	if g.refMap != nil {
		sp = g.refMap[refSpecKeyName(e.name, argReps)]
	}
	fnName := g.h("ref_" + e.name)
	retRep := repSlice
	if sp != nil {
		fnName = sp.fnName
		retRep = sp.retRep
	}
	callArgs := make([]string, 0, len(e.args)+1)
	if e.isRecCall {
		if e.isSelfCall {
			callArgs = append(callArgs, "depth+1")
		} else {
			callArgs = append(callArgs, "1")
		}
	}
	for i, arg := range e.args {
		callArgs = append(callArgs, g.emitValAs(arg, argReps[i], lookup))
	}
	out, ev := g.fresh("rv"), g.fresh("re")
	g.ln(out, ", ", ev, " := ", fnName, "(", strings.Join(callArgs, ", "), ")")
	g.open("if ", ev, " != nil")
	g.emitRetErr(ev)
	g.close()
	return goVal{code: out, rep: retRep}
}

func (g *tier1Go) decodeToUint64(wordCode string) string {
	g.needDecUint = true
	nv := g.fresh("nu")
	ev := g.fresh("ne")
	g.ln(nv, ", ", ev, " := ", g.h("decodeUint64"), "(", wordCode, ")")
	g.open("if ", ev, " != nil")
	g.emitRetErr(ev)
	g.close()
	return nv
}

func (g *tier1Go) decodeToText(wordCode string, maxSymbols int, label string) string {
	if maxSymbols > 0 {
		g.open("if len(", wordCode, ") > ", strconv.Itoa(maxSymbols))
		g.emitFailMsg(label + " exceeds " + strconv.Itoa(maxSymbols) + " symbols")
		g.close()
	}
	g.needDecText = true
	tv, ev := g.fresh("dt"), g.fresh("de")
	g.ln(tv, ", ", ev, " := ", g.h("decodeText"), "(", wordCode, ")")
	g.open("if ", ev, " != nil")
	g.emitRetErr(ev)
	g.close()
	return tv
}

func (g *tier1Go) decodeToBool(wordCode string) string {
	g.needDecBool = true
	bv, ev := g.fresh("db"), g.fresh("de")
	g.ln(bv, ", ", ev, " := ", g.h("decodeBool"), "(", wordCode, ")")
	g.open("if ", ev, " != nil")
	g.emitRetErr(ev)
	g.close()
	return bv
}

func (g *tier1Go) emitDecodeTextExpr(e *expr, maxSymbols int, label string, lookup func(string) string) string {
	if e == nil {
		return `""`
	}
	if e.kind == exprLit && e.isStr {
		return strconv.Quote(e.strVal)
	}
	v := g.emitVal(e, lookup)
	if v.rep == repString {
		if maxSymbols > 0 {
			maxBytes := maxSymbols / 2
			g.open("if len(", v.code, ") > ", strconv.Itoa(maxBytes))
			g.emitFailMsg(label + " exceeds " + strconv.Itoa(maxSymbols) + " symbols")
			g.close()
		}
		return v.code
	}
	return g.decodeToText(g.boxVal(v), maxSymbols, label)
}
