// Fari 2 Go expression lowering, unboxed/slice conversions, prefer, best of, and refrain calls.

package compiler

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/goemitpolicy"
)

func writeGoPartsBuf(out *bytes.Buffer, indent int, parts []goemitpolicy.GoPart, args ...string) {
	var scratch [24]byte
	for _, p := range parts {
		switch p.Kind {
		case goemitpolicy.GoPartKind_GoText():
			out.WriteString(p.Text)
		case goemitpolicy.GoPartKind_GoQuote():
			out.WriteString(strconv.Quote(p.Text))
		case goemitpolicy.GoPartKind_GoUint():
			out.Write(strconv.AppendUint(scratch[:0], p.Num, 10))
		case goemitpolicy.GoPartKind_GoInt64():
			out.Write(strconv.AppendInt(scratch[:0], p.Snum, 10))
		case goemitpolicy.GoPartKind_GoIndent():
			writeGoIndent(out, indent+int(p.Num))
		case goemitpolicy.GoPartKind_GoRelIndent():
			if d := indent + int(p.Snum); d > 0 {
				writeGoIndent(out, d)
			}
		case goemitpolicy.GoPartKind_GoArg():
			out.WriteString(args[p.Num])
		case goemitpolicy.GoPartKind_GoQuoteArg():
			out.WriteString(strconv.Quote(args[p.Num]))
		}
	}
}

func (g *tier1Go) writeParts(parts []goemitpolicy.GoPart, args ...string) {
	writeGoPartsBuf(&g.Buffer, g.indent, parts, args...)
}

func (g *tier1Go) catchTarget() (inCatch bool, cerr, cok, clbl string) {
	if len(g.catchStack) == 0 {
		return false, "", "", ""
	}
	cf := g.catchStack[len(g.catchStack)-1]
	cf.used = true
	return true, cf.errVar, cf.caughtVar, cf.label
}

func (g *tier1Go) emitCatchParts(mayFail bool, mk func(hasZero, inCatch bool) ([]goemitpolicy.GoPart, error), args ...string) {
	inCatch, cerr, cok, clbl := false, "", "", ""
	if mayFail {
		inCatch, cerr, cok, clbl = g.catchTarget()
		if !inCatch {
			g.needErrors = true
		}
	}
	parts, err := mk(g.zero != "", inCatch)
	if err != nil {
		panic(err)
	}
	g.writeParts(parts, append([]string{g.zero, cerr, cok, clbl}, args...)...)
}

func (g *tier1Go) emitCtrl(kind uint8, errSimple, hasBreak bool, val string) {
	inCatch, cerr, cok, clbl := false, "", "", ""
	if kind >= 2 && kind <= 4 {
		inCatch, cerr, cok, clbl = g.catchTarget()
	}
	parts, err := goemitpolicy.TryEmitGoCtrl(kind, g.zero != "", errSimple, inCatch, hasBreak, 0)
	if err != nil {
		panic(err)
	}
	g.writeParts(parts, g.zero, cerr, cok, clbl, val)
}

func (g *tier1Go) emitStmtBlock(kind uint8, flag0, mayFail bool, args ...string) {
	g.emitCatchParts(mayFail, func(hz, ic bool) ([]goemitpolicy.GoPart, error) {
		return goemitpolicy.TryEmitGoStmtBlock(kind, hz, ic, flag0)
	}, args...)
}

func (g *tier1Go) emitLibServe(kind uint8, direct, mayFail bool, args ...string) {
	g.emitCatchParts(mayFail, func(hz, ic bool) ([]goemitpolicy.GoPart, error) {
		return goemitpolicy.TryEmitGoLibServe(kind, direct, hz, ic)
	}, args...)
}

func goRepCode(r goRep) uint8 {
	switch r {
	case repUint64:
		return 1
	case repString:
		return 2
	case repBool:
		return 3
	default:
		return 0
	}
}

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
	case exprLit, exprIdent:
		return g.exprSliceLiteral(e, lookup)
	default:
		panic(fmt.Sprintf("internal error: unexpected expression kind %d in emitExprSlice", e.kind))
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
		var aux0, aux1, aux2 string
		zeroLit := e.right.kind == exprLit && e.right.isNum && e.right.numVal == 0
		switch e.op {
		case "plus":
			g.needMathBits = true
			aux0 = g.fresh("cry")
		case "minus":
			g.needMathBits = true
			aux0 = g.fresh("brw")
		case "times":
			g.needMathBits = true
			aux0 = g.fresh("hi")
		case "divided by":
			if zeroLit {
				aux0 = g.fresh("divisor")
			}
		case "percent of":
			g.needMathBits = true
			aux0, aux1, aux2 = g.fresh("phi"), g.fresh("plo"), g.fresh("prem")
		}
		inCatch, cerr, cok, clbl := g.catchTarget()
		if !inCatch {
			g.needErrors = true
		}
		parts, err := goemitpolicy.TryEmitGoArith(e.op, zeroLit, g.zero != "", inCatch)
		if err != nil {
			panic(err)
		}
		g.writeParts(parts, g.zero, cerr, cok, clbl, lv, rv, res, aux0, aux1, aux2)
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
		guard := g.emitCondExpr(e.preferCond, lookup)
		if e.preferUnless {
			guard = negateBoolExpr(guard)
		}
		out := g.fresh("pf")
		if rep == repUint64 || rep == repBool {
			v0, v1 := g.emitValAs(e.args[0], rep, lookup), g.emitValAs(e.args[1], rep, lookup)
			g.writeParts(goemitpolicy.EmitGoPrefer(0, false, 0), out, goTypeStr(rep), stripOuterParens(guard), v0, v1)
			return out
		}
		used := g.fresh("pfu")
		g.writeParts(goemitpolicy.EmitGoPrefer(1, false, 0), out, goTypeStr(rep), used, stripOuterParens(guard))
		g.indent += 2
		v0 := g.emitValAs(e.args[0], rep, lookup)
		g.indent -= 2
		g.indent++
		v1 := g.emitValAs(e.args[1], rep, lookup)
		g.indent--
		g.writeParts(goemitpolicy.EmitGoPrefer(2, rep == repSlice, 0), out, goTypeStr(rep), used, v0, v1)
		return out
	}

	if rep == repUint64 || rep == repBool {
		return g.emitValAs(e.args[0], rep, lookup)
	}
	out := g.fresh("pf")
	g.ln("var ", out, " ", goTypeStr(rep))
	for idx, arg := range e.args {
		if idx > 0 {
			g.indent++
		}
		val := g.emitValAs(arg, rep, lookup)
		if idx > 0 {
			g.indent--
		}
		g.writeParts(goemitpolicy.EmitGoPrefer(3, false, uint64(idx)), out, val)
	}
	g.writeParts(goemitpolicy.EmitGoPrefer(4, rep == repSlice, 0), out)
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
	repB := goRepCode(rep)
	nibbleFn := g.h("cmpNibbleUint64")
	for k := 1; k < len(e.args); k++ {
		ck := g.emitValAs(e.args[k], rep, lookup)
		sk := g.emitExprUint64(e.scores[k], lookup)
		arm, err := goemitpolicy.TryEmitGoBestArm(e.op == "lowest", e.tiebreak, repB)
		if err != nil {
			panic(err)
		}
		if arm.F0&1 != 0 {
			g.needNibbleCmp = true
			g.needMathBits = true
		}
		if arm.F0&2 != 0 {
			g.needSlices = true
		}
		g.writeParts(arm.F1, ck, sk, bc, bs, tied, nibbleFn)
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

func (g *tier1Go) decodeVal(kind uint8, wordCode string, maxSymbols int, checkStrOnly bool, label, ovPrefix, evPrefix, hName string) string {
	outVar := ""
	if !checkStrOnly {
		outVar = g.fresh(ovPrefix)
	}
	var ev string
	if !checkStrOnly {
		ev = g.fresh(evPrefix)
	}
	inCatch, cerr, cok, clbl := g.catchTarget()
	if !inCatch && maxSymbols > 0 && kind == 1 {
		g.needErrors = true
	}
	parts, err := goemitpolicy.TryEmitGoDecode(kind, int64(maxSymbols), checkStrOnly, label, g.zero != "", inCatch)
	if err != nil {
		panic(err)
	}
	g.writeParts(parts, g.zero, cerr, cok, clbl, wordCode, outVar, ev, g.h(hName))
	return outVar
}

func (g *tier1Go) decodeToUint64(wordCode string) string {
	g.needDecUint = true
	return g.decodeVal(0, wordCode, 0, false, "", "nu", "ne", "decodeUint64")
}

func (g *tier1Go) decodeToText(wordCode string, maxSymbols int, label string) string {
	g.needDecText = true
	return g.decodeVal(1, wordCode, maxSymbols, false, label, "dt", "de", "decodeText")
}

func (g *tier1Go) decodeToBool(wordCode string) string {
	g.needDecBool = true
	return g.decodeVal(2, wordCode, 0, false, "", "db", "de", "decodeBool")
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
			g.decodeVal(1, v.code, maxSymbols, true, label, "", "", "")
		}
		return v.code
	}
	return g.decodeToText(g.boxVal(v), maxSymbols, label)
}
