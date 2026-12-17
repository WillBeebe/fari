package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/format"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// tier1Go emits Go statements for Fari 2 Tier 1 expressions, conditions, sets,
// matches, and failures. It is shared by both CompileGoLibrary and emitFari2,
// parameterized by helper prefix (to prevent symbol collisions when multiple
// generated library functions live in one package) and error-return syntax.
type tier1Go struct {
	bytes.Buffer
	tracePkg string // empty for normal code and all library builds
	version  int    // Source language version, independent of the wire protocol.
	prefix   string // e.g. "fari_Decide_" or "fari_"
	zero     string // e.g. "DecideResult{}" or "" (when returning only error)
	sets     map[string]wordSet
	setOrd   []string
	tmp      int

	needErrors      bool
	needSlices      bool
	needStrings     bool
	needMathBits    bool
	needEncUint     bool
	needDecUint     bool
	needEncText     bool
	needDecText     bool
	needParseGlyphs bool
	needFmt         bool
	needOS          bool
	needStrconv     bool
	needRawASCII    bool
	needFirstOf     bool
	needAfter       bool
	needCountOf     bool
	needLower       bool
	needTrim        bool
	needDecBool     bool
	rulingBool      bool
	catchMode       bool
	catchBreakVar   string
	inRefrain       bool
	catchRetVar     string
	catchRetFlag    string
	rulingVar       string
	rulingValVar    string
	rulingReasonVar string
	recourseVar     string
	setPrefix       map[string]string
	usedSetMap      map[string]bool
	usedSetSlice    map[string]bool
}

func newTier1Go(prefix, zero string, sets map[string]wordSet, setOrd []string) *tier1Go {
	return &tier1Go{
		prefix:       prefix,
		zero:         zero,
		sets:         sets,
		setOrd:       setOrd,
		usedSetMap:   map[string]bool{},
		usedSetSlice: map[string]bool{},
	}
}

func (c *compiler) newGoEmitter(prefix string) *tier1Go {
	g := newTier1Go(prefix, "", c.sets, c.setOrder)
	g.version = c.version
	if c.trace {
		g.tracePkg = "stage"
	}
	return g
}

func (g *tier1Go) traceStep(line int) {
	if g.tracePkg != "" && line > 0 {
		g.linef("%s.TraceStep(%d)", g.tracePkg, line)
	}
}

func (g *tier1Go) traceTest(line int, test string) string {
	if g.tracePkg != "" {
		return fmt.Sprintf("%s.TraceTest(%d, %s)", g.tracePkg, line, test)
	}
	return test
}

// Only raw glyphs use the expanded alphabet. Numeric and text values keep
// their canonical nibble encodings and their checked decoders below.
func (g *tier1Go) maxGlyph() int {
	if g.version == 3 {
		return notation.MaxSymbol64
	}
	return notation.MaxSymbol
}

func (g *tier1Go) fresh(base string) string {
	g.tmp++
	return fmt.Sprintf("%s_%d", base, g.tmp)
}

func (g *tier1Go) linef(f string, a ...any) {
	fmt.Fprintf(&g.Buffer, f+"\n", a...)
}

func (g *tier1Go) retFatal(errExpr string) string {
	if g.catchMode {
		return `return "", false, ` + errExpr
	}
	if g.zero == "" {
		return "return " + errExpr
	}
	return "return " + g.zero + ", " + errExpr
}

func (g *tier1Go) failFatal(msg string) string {
	g.needErrors = true
	return g.retFatal("errors.New(" + strconv.Quote(msg) + ")")
}

func (g *tier1Go) retErr(errExpr string) string {
	if g.catchMode {
		return "return (" + errExpr + ").Error(), true, nil"
	}
	if g.zero == "" {
		return "return " + errExpr
	}
	return "return " + g.zero + ", " + errExpr
}

func (g *tier1Go) fail(msg string) string {
	if g.catchMode {
		return "return " + strconv.Quote(msg) + ", true, nil"
	}
	g.needErrors = true
	return g.retErr("errors.New(" + strconv.Quote(msg) + ")")
}

func (g *tier1Go) breakStmt() string {
	if g.catchBreakVar != "" {
		return g.catchBreakVar + ` = true; return "", false, nil`
	}
	return "break"
}

func (g *tier1Go) returnStmt(valExpr string) string {
	if g.catchRetFlag != "" {
		return g.catchRetVar + " = " + valExpr + "; " + g.catchRetFlag + ` = true; return "", false, nil`
	}
	return "return " + valExpr + ", nil"
}

func (g *tier1Go) h(name string) string {
	return g.prefix + name
}

func (g *tier1Go) setVar(kind, name string) string {
	if p := g.setPrefix[name]; p != "" {
		return p + kind + name
	}
	return g.h(kind + name)
}

func (g *tier1Go) mergeFrom(other *tier1Go, sharedSets map[string]bool) {
	g.needErrors = g.needErrors || other.needErrors
	g.needSlices = g.needSlices || other.needSlices
	g.needStrings = g.needStrings || other.needStrings
	g.needMathBits = g.needMathBits || other.needMathBits
	g.needEncUint = g.needEncUint || other.needEncUint
	g.needDecUint = g.needDecUint || other.needDecUint
	g.needEncText = g.needEncText || other.needEncText
	g.needDecText = g.needDecText || other.needDecText
	g.needParseGlyphs = g.needParseGlyphs || other.needParseGlyphs
	g.needFmt = g.needFmt || other.needFmt
	g.needOS = g.needOS || other.needOS
	g.needStrconv = g.needStrconv || other.needStrconv
	g.needRawASCII = g.needRawASCII || other.needRawASCII
	g.needFirstOf = g.needFirstOf || other.needFirstOf
	g.needAfter = g.needAfter || other.needAfter
	g.needCountOf = g.needCountOf || other.needCountOf
	g.needLower = g.needLower || other.needLower
	g.needTrim = g.needTrim || other.needTrim
	g.needDecBool = g.needDecBool || other.needDecBool
	for k, v := range other.usedSetMap {
		if v && sharedSets[k] {
			g.usedSetMap[k] = true
		}
	}
	for k, v := range other.usedSetSlice {
		if v && sharedSets[k] {
			g.usedSetSlice[k] = true
		}
	}
}

func (g *tier1Go) exprCode(e *expr, lookup func(string) string) string {
	if e.kind == exprIdent {
		return lookup(e.name)
	}
	if len(e.tokens) == 0 {
		return "[]uint16{}"
	}
	return "[]uint16{" + numbers(e.tokens) + "}"
}

// emitExprUint64 emits code for a numeric expression and returns a uint64 Go expression or variable name.
func (g *tier1Go) emitExprUint64(e *expr, lookup func(string) string) string {
	switch e.kind {
	case exprLit:
		if e.isNum {
			return fmt.Sprintf("uint64(%d)", e.numVal)
		}
		return g.decodeToUint64(g.exprCode(e, lookup))
	case exprIdent:
		return g.decodeToUint64(lookup(e.name))
	case exprBin:
		lv := g.emitExprUint64(e.left, lookup)
		rv := g.emitExprUint64(e.right, lookup)
		res := g.fresh("n")
		switch e.op {
		case "plus":
			g.needMathBits = true
			cry := g.fresh("cry")
			g.linef("%s, %s := bits.Add64(%s, %s, 0)", res, cry, lv, rv)
			g.linef("if %s != 0 { %s }", cry, g.fail("integer overflow"))
		case "minus":
			g.needMathBits = true
			brw := g.fresh("brw")
			g.linef("%s, %s := bits.Sub64(%s, %s, 0)", res, brw, lv, rv)
			g.linef("if %s != 0 { %s }", brw, g.fail("integer underflow"))
		case "times":
			g.needMathBits = true
			hi := g.fresh("hi")
			g.linef("%s, %s := bits.Mul64(%s, %s)", hi, res, lv, rv)
			g.linef("if %s != 0 { %s }", hi, g.fail("integer overflow"))
		case "divided by":
			// Even unreachable Go code cannot divide by a constant zero.
			// Keep the error in Fari control flow so recourse can catch it.
			if e.right.kind == exprLit && e.right.isNum && e.right.numVal == 0 {
				divisor := g.fresh("divisor")
				g.linef("%s := %s", divisor, rv)
				rv = divisor
			}
			g.linef("if %s == 0 { %s }", rv, g.fail("division by zero"))
			g.linef("%s := %s / %s", res, lv, rv)
		case "percent of":
			g.needMathBits = true
			hi, lo, rem := g.fresh("phi"), g.fresh("plo"), g.fresh("prem")
			g.linef("%s, %s := bits.Mul64(%s, %s)", hi, lo, lv, rv)
			g.linef("if %s >= 100 { %s }", hi, g.fail("integer overflow"))
			g.linef("%s, %s := bits.Div64(%s, %s, 100)", res, rem, hi, lo)
			g.linef("_ = %s", rem)
		}
		return res
	case exprMinMax:
		res := g.fresh("mm")
		first := g.emitExprUint64(e.args[0], lookup)
		g.linef("%s := %s", res, first)
		cmpOp := "<"
		if e.op == "max" {
			cmpOp = ">"
		}
		for _, arg := range e.args[1:] {
			av := g.emitExprUint64(arg, lookup)
			g.linef("if %s %s %s { %s = %s }", av, cmpOp, res, res, av)
		}
		return res
	case exprCountOf:
		wv := g.emitExpr(e.left, lookup)
		g.needCountOf = true
		res, ev := g.fresh("cnt"), g.fresh("ce")
		g.linef("%s, %s := %s(%s)", res, ev, g.h("countOf"), wv)
		g.linef("if %s != nil { %s }", ev, g.retErr(ev))
		return res
	case exprCountTally:
		tv := lookup("@tally:" + e.name)
		if e.left == nil {
			return tv + ".Cast()"
		}
		wv := g.emitExpr(e.left, lookup)
		return fmt.Sprintf("%s.CountWord(%s)", tv, wv)
	case exprPrefer, exprBestOf, exprCall:
		return g.decodeToUint64(g.emitExpr(e, lookup))
	}
	return "uint64(0)"
}

func (g *tier1Go) decodeToUint64(wordCode string) string {
	g.needDecUint = true
	nv := g.fresh("nu")
	ev := g.fresh("ne")
	g.linef("%s, %s := %s(%s)", nv, ev, g.h("decodeUint64"), wordCode)
	g.linef("if %s != nil { %s }", ev, g.retErr(ev))
	return nv
}

// emitExpr emits code for any expression and returns a []uint16 Go expression or variable name.
func (g *tier1Go) emitExpr(e *expr, lookup func(string) string) string {
	switch e.kind {
	case exprBin, exprMinMax, exprCountOf, exprCountTally:
		nv := g.emitExprUint64(e, lookup)
		g.needEncUint = true
		out := g.fresh("ev")
		g.linef("%s := %s(%s)", out, g.h("encodeUint64"), nv)
		return out
	case exprFirstOf, exprAfter, exprLower, exprTrim:
		wv := g.emitExpr(e.left, lookup)
		fn := "firstOf"
		switch e.kind {
		case exprFirstOf:
			g.needFirstOf = true
		case exprAfter:
			g.needAfter = true
			fn = "after"
		case exprLower:
			g.needLower = true
			fn = "lower"
		case exprTrim:
			g.needTrim = true
			fn = "trim"
		}
		out, ev := g.fresh("lw"), g.fresh("le")
		g.linef("%s, %s := %s(%s)", out, ev, g.h(fn), wv)
		g.linef("if %s != nil { %s }", ev, g.retErr(ev))
		return out
	case exprPrefer:
		out := g.fresh("pf")
		g.linef("var %s []uint16", out)
		if e.preferCond != nil {
			used := g.fresh("pfu")
			g.linef("%s := false", used)
			cv := g.emitCond(e.preferCond, lookup)
			guard := cv
			if e.preferUnless {
				guard = "!" + cv
			}
			g.linef("if %s {", guard)
			v0 := g.emitExpr(e.args[0], lookup)
			g.linef("if len(%s) > 0 { %s = %s; %s = true }", v0, out, v0, used)
			g.linef("}")
			g.linef("if !%s {", used)
			v1 := g.emitExpr(e.args[1], lookup)
			g.linef("%s = %s", out, v1)
			g.linef("}")
		} else {
			for idx, arg := range e.args {
				if idx == 0 {
					v := g.emitExpr(arg, lookup)
					g.linef("%s = %s", out, v)
				} else {
					g.linef("if len(%s) == 0 {", out)
					v := g.emitExpr(arg, lookup)
					g.linef("%s = %s", out, v)
					g.linef("}")
				}
			}
		}
		g.linef("if %s == nil { %s = []uint16{} }", out, out)
		return out
	case exprBestOf:
		c0 := g.emitExpr(e.args[0], lookup)
		s0 := g.emitExprUint64(e.scores[0], lookup)
		bc, bs := g.fresh("bc"), g.fresh("bs")
		g.linef("%s, %s := %s, %s", bc, bs, c0, s0)
		var tied string
		if e.tiebreak == "fail" {
			tied = g.fresh("bt")
			g.linef("%s := false", tied)
		}
		cmp := ">"
		if e.op == "lowest" {
			cmp = "<"
		}
		for k := 1; k < len(e.args); k++ {
			ck := g.emitExpr(e.args[k], lookup)
			sk := g.emitExprUint64(e.scores[k], lookup)
			g.linef("if %s %s %s {", sk, cmp, bs)
			g.linef("%s, %s = %s, %s", bc, bs, ck, sk)
			if tied != "" {
				g.linef("%s = false", tied)
			}
			g.linef("} else if %s == %s {", sk, bs)
			switch e.tiebreak {
			case "last":
				g.linef("%s = %s", bc, ck)
			case "lexical":
				g.needSlices = true
				g.linef("if slices.Compare(%s, %s) < 0 { %s = %s }", ck, bc, bc, ck)
			case "fail":
				g.linef("%s = true", tied)
			}
			g.linef("}")
		}
		if tied != "" {
			g.linef("if %s { %s }", tied, g.fail("tie in best of"))
		}
		g.linef("_ = %s", bs)
		return bc
	case exprCall:
		callArgs := make([]string, 0, len(e.args)+1)
		if e.isRecCall {
			if e.isSelfCall {
				callArgs = append(callArgs, "depth+1")
			} else {
				callArgs = append(callArgs, "1")
			}
		}
		for _, arg := range e.args {
			callArgs = append(callArgs, g.emitExpr(arg, lookup))
		}
		out, ev := g.fresh("rv"), g.fresh("re")
		g.linef("%s, %s := %s(%s)", out, ev, g.h("ref_"+e.name), strings.Join(callArgs, ", "))
		g.linef("if %s != nil { %s }", ev, g.retErr(ev))
		return out
	}
	return g.exprCode(e, lookup)
}

func (g *tier1Go) emitDecodeTextExpr(e *expr, maxSymbols int, label string, lookup func(string) string) string {
	if e == nil {
		return `""`
	}
	if e.kind == exprLit && e.isStr {
		return strconv.Quote(e.strVal)
	}
	wv := g.emitExpr(e, lookup)
	if maxSymbols > 0 {
		g.linef("if len(%s) > %d { %s }", wv, maxSymbols, g.fail(fmt.Sprintf("%s exceeds %d symbols", label, maxSymbols)))
	}
	g.needDecText = true
	tv, ev := g.fresh("dt"), g.fresh("de")
	g.linef("%s, %s := %s(%s)", tv, ev, g.h("decodeText"), wv)
	g.linef("if %s != nil { %s }", ev, g.retErr(ev))
	return tv
}

func (g *tier1Go) emitRuling(i *instruction, lookup func(string) string) {
	if i.cond != nil {
		uc := g.traceTest(i.num, g.emitCond(i.cond, lookup))
		g.linef("if !%s {", uc)
	}
	g.linef("if %s != \"\" { %s }", g.rulingVar, g.fail("duplicate ruling"))
	var vv string
	if i.expr != nil && i.expr.vkind == kindBool {
		if i.expr.kind == exprLit && i.expr.isBool {
			if g.rulingBool {
				vv = strconv.FormatBool(i.expr.boolVal)
			} else {
				vv = strconv.Quote(strconv.FormatBool(i.expr.boolVal))
			}
		} else {
			wv := g.emitExpr(i.expr, lookup)
			g.needDecBool = true
			bv, ev := g.fresh("rb"), g.fresh("re")
			g.linef("%s, %s := %s(%s)", bv, ev, g.h("decodeBool"), wv)
			g.linef("if %s != nil { %s }", ev, g.retErr(ev))
			if g.rulingBool {
				vv = bv
			} else {
				tv := g.fresh("rt")
				g.linef("%s := \"false\"; if %s { %s = \"true\" }", tv, bv, tv)
				vv = tv
			}
		}
	} else if i.expr == nil && g.rulingBool {
		vv = "false"
	} else {
		vv = g.emitDecodeTextExpr(i.expr, limits.V1.StreamSymbols, "ruling value", lookup)
	}
	rv := g.emitDecodeTextExpr(i.reason, 0, "ruling reason", lookup)
	g.linef("%s, %s, %s = %q, %s, %s", g.rulingVar, g.rulingValVar, g.rulingReasonVar, i.kind, vv, rv)
	if i.cond != nil {
		g.linef("}")
	}
}

func (g *tier1Go) emitRecourseLadder(i *instruction, lookup func(string) string) {
	if i.cond != nil {
		uc := g.traceTest(i.num, g.emitCond(i.cond, lookup))
		g.linef("if !%s {", uc)
	}
	vals := make([]string, len(i.matchCols))
	for k, item := range i.matchCols {
		tv := g.emitDecodeTextExpr(item, 0, "recourse item", lookup)
		g.linef("if %s == \"\" { %s }", tv, g.fail("empty item in recourse ladder"))
		vals[k] = tv
	}
	g.linef("%s = append(%s, %s)", g.recourseVar, g.recourseVar, strings.Join(vals, ", "))
	if i.cond != nil {
		g.linef("}")
	}
}

func (g *tier1Go) emitCatch(canBreak bool, guarded func() error) (cm, ok, broke string, err error) {
	cm, ok, broke, _, _, err = g.emitCatchEx(canBreak, false, false, guarded)
	return cm, ok, broke, err
}

func (g *tier1Go) emitCatchEx(canBreak, canRet, bodyTerm bool, guarded func() error) (cm, ok, broke, retVal, retFlag string, err error) {
	if canBreak {
		broke = g.fresh("rk")
		g.linef("%s := false", broke)
	}
	if canRet {
		retVal, retFlag = g.fresh("rrv"), g.fresh("rrf")
		g.linef("var %s []uint16", retVal)
		g.linef("%s := false", retFlag)
	}
	cm, ok, fe := g.fresh("rcm"), g.fresh("rcok"), g.fresh("rcfe")
	g.linef("%s, %s, %s := func() (string, bool, error) {", cm, ok, fe)
	prevCatch, prevBreak := g.catchMode, g.catchBreakVar
	prevRetVar, prevRetFlag := g.catchRetVar, g.catchRetFlag
	g.catchMode, g.catchBreakVar = true, broke
	if canRet {
		g.catchRetVar, g.catchRetFlag = retVal, retFlag
	}
	err = guarded()
	g.catchMode, g.catchBreakVar = prevCatch, prevBreak
	g.catchRetVar, g.catchRetFlag = prevRetVar, prevRetFlag
	if err != nil {
		return "", "", "", "", "", err
	}
	if !bodyTerm {
		g.linef(`return "", false, nil`)
	}
	g.linef("}()")
	g.linef("if %s != nil { %s }", fe, g.retFatal(fe))
	return cm, ok, broke, retVal, retFlag, nil
}

func (g *tier1Go) emitBindErrVar(errVar, cm string, varVars map[string]string) {
	if errVar == "" {
		g.linef("_ = %s", cm)
		return
	}
	g.needRawASCII = true
	ev := g.fresh("l_" + errVar)
	g.linef("%s := %s(%s)", ev, g.h("encodeASCII"), cm)
	g.linef("_ = %s", ev)
	varVars[errVar] = ev
}

// emitFail emits a runtime failure from a Fari 2 fail message expression.
func (g *tier1Go) emitFail(msg *expr, lookup func(string) string) {
	if msg.kind == exprLit && msg.isStr {
		g.linef("%s", g.fail(msg.strVal))
		return
	}
	g.needDecText = true
	tv, ev := g.fresh("fm"), g.fresh("fe")
	g.linef("if %s, %s := %s(%s); %s != nil { %s } else { %s }",
		tv, ev, g.h("decodeText"), g.emitExpr(msg, lookup), ev,
		g.fail("invalid failure message"),
		g.retErr("errors.New("+tv+")"))
	g.needErrors = true
}

// emitExpect emits an expect check with optional "because" reason expression.
func (g *tier1Go) emitExpect(l line, cd *cond, legacyLeft, legacyOp, legacyRight string, reason *expr, expectText string, lookup func(string) string) {
	var okVar string
	if cd != nil {
		okVar = g.emitCond(cd, lookup)
	} else {
		okVar = g.fresh("ok")
		g.needSlices = true
		cmp := fmt.Sprintf("slices.Equal(%s, %s)", lookup(legacyLeft), lookup(legacyRight))
		if legacyOp == "!=" {
			cmp = "!" + cmp
		}
		g.linef("%s := %s", okVar, cmp)
	}
	okVar = g.traceTest(l.num, okVar)
	base := fmt.Sprintf("line %d: %s failed", l.num, l.text)
	if expectText != "" {
		base = fmt.Sprintf("line %d: %s failed", l.num, expectText)
	}
	if reason == nil {
		g.linef("if !%s { %s }", okVar, g.fail(base))
		return
	}
	if reason.kind == exprLit && reason.isStr {
		g.linef("if !%s { %s }", okVar, g.fail(base+": "+reason.strVal))
		return
	}
	g.needDecText = true
	g.needErrors = true
	tv, ev := g.fresh("rm"), g.fresh("re")
	g.linef("if !%s {", okVar)
	g.linef("if %s, %s := %s(%s); %s != nil { %s } else { %s }",
		tv, ev, g.h("decodeText"), g.emitExpr(reason, lookup), ev,
		g.fail(base+": invalid failure message"),
		g.retErr("errors.New("+strconv.Quote(base+": ")+"+"+tv+")"))
	g.linef("}")
}

func (g *tier1Go) emitCmpExprs(op, lhsCode string, lhsExpr *expr, rhsCode string, rhsExpr *expr, lookup func(string) string) string {
	out := g.fresh("cmp")
	if op == "==" || op == "!=" {
		lc, rc := lhsCode, rhsCode
		if lhsExpr != nil {
			lc = g.emitExpr(lhsExpr, lookup)
		}
		if rhsExpr != nil {
			rc = g.emitExpr(rhsExpr, lookup)
		}
		g.needSlices = true
		e := fmt.Sprintf("slices.Equal(%s, %s)", lc, rc)
		if op == "!=" {
			e = "!" + e
		}
		g.linef("%s := %s", out, e)
		return out
	}
	var lv, rv string
	if lhsExpr != nil {
		lv = g.emitExprUint64(lhsExpr, lookup)
	} else {
		lv = g.decodeToUint64(lhsCode)
	}
	if rhsExpr != nil {
		rv = g.emitExprUint64(rhsExpr, lookup)
	} else {
		rv = g.decodeToUint64(rhsCode)
	}
	g.linef("%s := %s %s %s", out, lv, op, rv)
	return out
}

func (g *tier1Go) emitBetween(lhsCode string, lhsExpr, lo, hi *expr, lookup func(string) string) string {
	var lv string
	if lhsExpr != nil {
		lv = g.emitExprUint64(lhsExpr, lookup)
	} else {
		lv = g.decodeToUint64(lhsCode)
	}
	lov := g.emitExprUint64(lo, lookup)
	hiv := g.emitExprUint64(hi, lookup)
	g.linef("if %s > %s { %s }", lov, hiv, g.fail("invalid between range"))
	out := g.fresh("btw")
	g.linef("%s := %s >= %s && %s <= %s", out, lv, lov, lv, hiv)
	return out
}

func (g *tier1Go) emitSetTest(op, wordCode string, isLitStr bool, litStr string, setName string) string {
	out := g.fresh("st")
	var sv string
	if isLitStr {
		sv = strconv.Quote(litStr)
	} else {
		g.needDecText = true
		sv = g.fresh("sv")
		ev := g.fresh("se")
		g.linef("%s, %s := %s(%s)", sv, ev, g.h("decodeText"), wordCode)
		g.linef("if %s != nil { %s }", ev, g.retErr(ev))
	}
	switch op {
	case "in":
		g.usedSetMap[setName] = true
		g.linef("_, %s := %s[%s]", out, g.setVar("setm_", setName), sv)
	case "any_in":
		g.usedSetMap[setName] = true
		g.needStrings = true
		wv := g.fresh("sw")
		g.linef("%s := false", out)
		g.linef("for _, %s := range strings.Fields(%s) { if _, ok := %s[%s]; ok { %s = true; break } }",
			wv, sv, g.setVar("setm_", setName), wv, out)
	case "all_in":
		g.usedSetMap[setName] = true
		g.needStrings = true
		fs, wv := g.fresh("sf"), g.fresh("sw")
		g.linef("%s := false", out)
		g.linef("if %s := strings.Fields(%s); len(%s) > 0 { %s = true; for _, %s := range %s { if _, ok := %s[%s]; !ok { %s = false; break } } }",
			fs, sv, fs, out, wv, fs, g.setVar("setm_", setName), wv, out)
	case "none_in":
		g.usedSetMap[setName] = true
		g.needStrings = true
		wv := g.fresh("sw")
		g.linef("%s := true", out)
		g.linef("for _, %s := range strings.Fields(%s) { if _, ok := %s[%s]; ok { %s = false; break } }",
			wv, sv, g.setVar("setm_", setName), wv, out)
	case "starts":
		g.usedSetSlice[setName] = true
		g.needStrings = true
		mv := g.fresh("sm")
		g.linef("%s := false", out)
		g.linef("for _, %s := range %s { if strings.HasPrefix(%s, %s) { %s = true; break } }",
			mv, g.setVar("sets_", setName), sv, mv, out)
	case "ends":
		g.usedSetSlice[setName] = true
		g.needStrings = true
		mv := g.fresh("sm")
		g.linef("%s := false", out)
		g.linef("for _, %s := range %s { if strings.HasSuffix(%s, %s) { %s = true; break } }",
			mv, g.setVar("sets_", setName), sv, mv, out)
	case "contains":
		g.usedSetSlice[setName] = true
		g.needStrings = true
		mv := g.fresh("sm")
		g.linef("%s := false", out)
		g.linef("for _, %s := range %s { if strings.Contains(%s, %s) { %s = true; break } }",
			mv, g.setVar("sets_", setName), sv, mv, out)
	}
	return out
}

func (g *tier1Go) emitCond(cd *cond, lookup func(string) string) string {
	switch cd.kind {
	case condEmpty:
		out := g.fresh("emp")
		g.linef("%s := len(%s) == 0", out, g.emitExpr(cd.left, lookup))
		return out
	case condVote:
		tv := lookup("@tally:" + cd.setName)
		out := g.fresh("vt")
		switch cd.op {
		case "quorum":
			nv := g.emitExprUint64(cd.right, lookup)
			if cd.left == nil {
				g.linef("%s := %s.Quorum(%s)", out, tv, nv)
			} else {
				wv := g.emitExpr(cd.left, lookup)
				g.linef("%s := %s.QuorumWord(%s, %s)", out, tv, wv, nv)
			}
		case "majority", "unanimous":
			wv := g.emitExpr(cd.left, lookup)
			nv := g.emitExprUint64(cd.right, lookup)
			ev := g.fresh("ve")
			fn := "Majority"
			if cd.op == "unanimous" {
				fn = "Unanimous"
			}
			g.linef("%s, %s := %s.%s(%s, %s)", out, ev, tv, fn, wv, nv)
			g.linef("if %s != nil { %s }", ev, g.retErr(ev))
		case "veto":
			wv := g.emitExpr(cd.left, lookup)
			g.linef("%s := %s.Veto(%s)", out, tv, wv)
		}
		return out
	case condCmp:
		return g.emitCmpExprs(cd.op, "", cd.left, "", cd.right, lookup)
	case condBetween:
		return g.emitBetween("", cd.left, cd.lo, cd.hi, lookup)
	case condSet:
		return g.emitSetTest(cd.op, g.emitExpr(cd.left, lookup), cd.left.kind == exprLit && cd.left.isStr, cd.left.strVal, cd.setName)
	case condNot:
		sub := g.emitCond(cd.a, lookup)
		out := g.fresh("not")
		g.linef("%s := !%s", out, sub)
		return out
	case condAnd:
		out := g.fresh("and")
		g.linef("%s := false", out)
		g.linef("{")
		lv := g.emitCond(cd.a, lookup)
		g.linef("if %s {", lv)
		rv := g.emitCond(cd.b, lookup)
		g.linef("%s = %s", out, rv)
		g.linef("}")
		g.linef("}")
		return out
	case condOr:
		out := g.fresh("or")
		g.linef("%s := false", out)
		g.linef("{")
		lv := g.emitCond(cd.a, lookup)
		g.linef("if %s { %s = true } else {", lv, out)
		rv := g.emitCond(cd.b, lookup)
		g.linef("%s = %s", out, rv)
		g.linef("}")
		g.linef("}")
		return out
	}
	return "false"
}

func (g *tier1Go) emitMatchCols(cols []*expr, lookup func(string) string) []string {
	vars := make([]string, len(cols))
	for i, col := range cols {
		ev := g.emitExpr(col, lookup)
		cv := g.fresh("mc")
		g.linef("%s := %s", cv, ev)
		g.linef("_ = %s", cv)
		vars[i] = cv
	}
	return vars
}

func (g *tier1Go) emitRowGuard(colVars []string, cells []matchCell, lookup func(string) string) (string, bool) {
	allWild := true
	for _, cell := range cells {
		if cell.kind != cellWild {
			allWild = false
			break
		}
	}
	if allWild {
		return "", true
	}
	okVar := g.fresh("rm")
	g.linef("%s := true", okVar)
	for i, cell := range cells {
		if cell.kind == cellWild {
			continue
		}
		cv := colVars[i]
		g.linef("if %s {", okVar)
		var res string
		switch cell.kind {
		case cellEmpty:
			res = g.fresh("ce")
			g.linef("%s := len(%s) == 0", res, cv)
		case cellCmp:
			res = g.emitCmpExprs(cell.op, cv, nil, "", cell.right, lookup)
		case cellBetween:
			res = g.emitBetween(cv, nil, cell.lo, cell.hi, lookup)
		case cellSet:
			res = g.emitSetTest(cell.op, cv, false, "", cell.setName)
		}
		if cell.neg {
			g.linef("%s = !%s", okVar, res)
		} else {
			g.linef("%s = %s", okVar, res)
		}
		g.linef("}")
	}
	return okVar, false
}

func (g *tier1Go) writeSetVars(out *bytes.Buffer, names []string) {
	for _, name := range names {
		ws := g.sets[name]
		if g.usedSetMap[name] {
			fmt.Fprintf(out, "\nvar %s = map[string]struct{}{", g.setVar("setm_", name))
			for _, m := range ws.members {
				fmt.Fprintf(out, "%s: {}, ", strconv.Quote(m))
			}
			out.WriteString("}\n")
		}
		if g.usedSetSlice[name] {
			fmt.Fprintf(out, "\nvar %s = []string{", g.setVar("sets_", name))
			for _, m := range ws.members {
				fmt.Fprintf(out, "%s, ", strconv.Quote(m))
			}
			out.WriteString("}\n")
		}
	}
}

func (g *tier1Go) writeHelpers(out *bytes.Buffer) {
	g.writeSetVars(out, g.setOrd)
	if g.needEncUint {
		fmt.Fprintf(out, `
func %s(n uint64) []uint16 {
	if n == 0 {
		return []uint16{0}
	}
	var buf [16]uint16
	i := 16
	for n > 0 {
		i--
		buf[i] = uint16(n & 15)
		n >>= 4
	}
	return append([]uint16(nil), buf[i:]...)
}
`, g.h("encodeUint64"))
	}
	if g.needDecUint {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (uint64, error) {
	if len(w) == 0 || len(w) > 16 || (len(w) > 1 && w[0] == 0) {
		return 0, errors.New("expected canonical unsigned integer")
	}
	var n uint64
	for _, s := range w {
		if s > 15 {
			return 0, errors.New("expected canonical unsigned integer")
		}
		n = n<<4 | uint64(s)
	}
	return n, nil
}
`, g.h("decodeUint64"))
	}
	if g.needEncText {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(s string) ([]uint16, error) {
	if len(s) > %d {
		return nil, errors.New("string input exceeds %d ASCII bytes")
	}
	out := make([]uint16, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 32 || ch > 126 {
			return nil, errors.New("expected printable ASCII in string input")
		}
		out = append(out, uint16(ch>>4), uint16(ch&15))
	}
	return out, nil
}
`, g.h("encodeText"), limits.V1.InputTextBytes, limits.V1.InputTextBytes)
	}
	if g.needFirstOf || g.needAfter || g.needLower || g.needTrim {
		g.needDecText = true
		g.needStrings = true
		g.needRawASCII = true
	}
	if g.needCountOf {
		g.needDecText = true
		g.needStrings = true
	}
	if g.needDecText {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (string, error) {
	if len(w)%%2 != 0 {
		return "", errors.New("expected printable ASCII")
	}
	b := make([]byte, len(w)/2)
	for i := range b {
		hi, lo := w[2*i], w[2*i+1]
		if hi > 15 || lo > 15 {
			return "", errors.New("expected printable ASCII")
		}
		ch := hi<<4 | lo
		if ch < 32 || ch > 126 {
			return "", errors.New("expected printable ASCII")
		}
		b[i] = byte(ch)
	}
	return string(b), nil
}
`, g.h("decodeText"))
	}
	if g.needRawASCII {
		fmt.Fprintf(out, `
func %s(s string) []uint16 {
	if len(s) == 0 {
		return []uint16{}
	}
	out := make([]uint16, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 32 || ch > 126 {
			ch = '?'
		}
		out = append(out, uint16(ch>>4), uint16(ch&15))
	}
	return out
}
`, g.h("encodeASCII"))
	}
	if g.needFirstOf {
		fmt.Fprintf(out, `
func %s(w []uint16) ([]uint16, error) {
	s, err := %s(w)
	if err != nil {
		return nil, err
	}
	fs := strings.Fields(s)
	if len(fs) == 0 {
		return []uint16{}, nil
	}
	return %s(fs[0]), nil
}
`, g.h("firstOf"), g.h("decodeText"), g.h("encodeASCII"))
	}
	if g.needAfter {
		fmt.Fprintf(out, `
func %s(w []uint16) ([]uint16, error) {
	s, err := %s(w)
	if err != nil {
		return nil, err
	}
	fs := strings.Fields(s)
	if len(fs) <= 1 {
		return []uint16{}, nil
	}
	return %s(strings.Join(fs[1:], " ")), nil
}
`, g.h("after"), g.h("decodeText"), g.h("encodeASCII"))
	}
	if g.needCountOf {
		fmt.Fprintf(out, `
func %s(w []uint16) (uint64, error) {
	s, err := %s(w)
	if err != nil {
		return 0, err
	}
	return uint64(len(strings.Fields(s))), nil
}
`, g.h("countOf"), g.h("decodeText"))
	}
	if g.needLower {
		fmt.Fprintf(out, `
func %s(w []uint16) ([]uint16, error) {
	s, err := %s(w)
	if err != nil {
		return nil, err
	}
	return %s(strings.ToLower(s)), nil
}
`, g.h("lower"), g.h("decodeText"), g.h("encodeASCII"))
	}
	if g.needTrim {
		fmt.Fprintf(out, `
func %s(w []uint16) ([]uint16, error) {
	s, err := %s(w)
	if err != nil {
		return nil, err
	}
	return %s(strings.TrimSpace(s)), nil
}
`, g.h("trim"), g.h("decodeText"), g.h("encodeASCII"))
	}
	if g.needDecBool {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (bool, error) {
	if len(w) != 1 || w[0] > 1 {
		return false, errors.New("expected boolean")
	}
	return w[0] == 1, nil
}
`, g.h("decodeBool"))
	}
	if g.needParseGlyphs && g.version != 3 {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(s string) ([]uint16, error) {
	if len(s) > %d {
		return nil, errors.New("input exceeds %d symbols")
	}
	out := make([]uint16, 0, len(s)/4)
	for len(s) > 0 {
		if len(s) < 4 || s[0] != '<' || s[3] != '>' || s[1] < '0' || s[1] > '1' || s[2] < '0' || s[2] > '9' || s[1:3] > "15" {
			return nil, errors.New("expected <00> through <15> in glyph input")
		}
		out = append(out, uint16(10*(s[1]-'0')+s[2]-'0'))
		s = s[4:]
	}
	return out, nil
}
`, g.h("parseGlyphs"), 4*limits.V1.InputSymbols, limits.V1.InputSymbols)
	}
}

func (g *tier1Go) imports(extra ...string) []string {
	var list []string
	if g.needErrors {
		list = append(list, "errors")
	}
	if g.needFmt {
		list = append(list, "fmt")
	}
	if g.needMathBits {
		list = append(list, "math/bits")
	}
	if g.needOS {
		list = append(list, "os")
	}
	if g.needSlices {
		list = append(list, "slices")
	}
	if g.needStrconv {
		list = append(list, "strconv")
	}
	if g.needStrings {
		list = append(list, "strings")
	}
	list = append(list, extra...)
	slices.Sort(list)
	return list
}

func scanTier2Features(ir []*instruction) (hasRuling, hasRecourse, hasTier2Ctrl bool) {
	for _, i := range ir {
		switch i.op {
		case "ruling":
			hasRuling, hasTier2Ctrl = true, true
		case "recourse_ladder":
			hasRecourse, hasTier2Ctrl = true, true
		case "recourse_tail", "encore", "refrain":
			hasTier2Ctrl = true
		case "serve":
			if i.cond != nil {
				hasTier2Ctrl = true
			}
		case "bind":
			if i.reason != nil {
				hasTier2Ctrl = true
			}
		}
		for _, row := range i.matchRows {
			if row.isRecourse {
				hasTier2Ctrl = true
			}
			if row.stmt != nil {
				r, rc, tc := scanTier2Features([]*instruction{row.stmt})
				hasRuling = hasRuling || r
				hasRecourse = hasRecourse || rc
				hasTier2Ctrl = hasTier2Ctrl || tc
			}
			if len(row.body) > 0 {
				r, rc, tc := scanTier2Features(row.body)
				hasRuling = hasRuling || r
				hasRecourse = hasRecourse || rc
				hasTier2Ctrl = hasTier2Ctrl || tc
			}
		}
	}
	return
}

func splitMatchRecourse(rows []matchRow) ([]matchRow, *matchRow) {
	if len(rows) > 0 && rows[len(rows)-1].isRecourse {
		return rows[:len(rows)-1], &rows[len(rows)-1]
	}
	return rows, nil
}

func hasActiveLoop(loopStack []bool) bool {
	for _, b := range loopStack {
		if b {
			return true
		}
	}
	return false
}

func (g *tier1Go) emitTier2ResultVars(hasRuling, hasRecourse bool) {
	if hasRuling {
		g.rulingVar, g.rulingValVar, g.rulingReasonVar = "fariRuling", "fariRulingVal", "fariRulingReason"
		if g.rulingBool {
			g.linef("var fariRuling, fariRulingReason string")
			g.linef("var fariRulingVal bool")
		} else {
			g.linef("var fariRuling, fariRulingVal, fariRulingReason string")
		}
	}
	if hasRecourse {
		g.recourseVar = "fariRecourse"
		g.linef("var fariRecourse []string")
	}
}

func (g *tier1Go) emitFailStmt(i *instruction, lookup func(string) string) {
	if i.cond != nil {
		uc := g.traceTest(i.num, g.emitCond(i.cond, lookup))
		g.linef("if !%s {", uc)
		g.emitFail(i.expr, lookup)
		g.linef("}")
		return
	}
	g.emitFail(i.expr, lookup)
}

func (g *tier1Go) emitBind(i *instruction, varVars map[string]string, lookup func(string) string) {
	if i.reason != nil {
		vn := g.fresh("l_" + i.name)
		g.linef("var %s []uint16", vn)
		cm, ok, _, _ := g.emitCatch(false, func() error {
			ev := g.emitExpr(i.expr, lookup)
			g.linef("%s = %s", vn, ev)
			return nil
		})
		g.linef("_ = %s", cm)
		g.linef("if %s {", ok)
		fv := g.emitExpr(i.reason, lookup)
		g.linef("%s = %s", vn, fv)
		g.linef("}")
		g.linef("_ = %s", vn)
		varVars[i.name] = vn
		return
	}
	ev := g.emitExpr(i.expr, lookup)
	vn := g.fresh("l_" + i.name)
	varVars[i.name] = vn
	g.linef("%s := %s", vn, ev)
	g.linef("_ = %s", vn)
}

func (g *tier1Go) emitMatchBind(i *instruction, varVars *map[string]string, lookup func(string) string) {
	rows, rec := splitMatchRecourse(i.matchRows)
	emitRows := func(colVars []string, done, res string) {
		for _, row := range rows {
			g.linef("if !%s {", done)
			okVar, allWild := g.emitRowGuard(colVars, row.cells, lookup)
			if !allWild {
				g.linef("if %s {", g.traceTest(row.line.num, okVar))
			} else {
				g.traceStep(row.line.num)
			}
			g.linef("%s = true", done)
			if row.failExpr != nil {
				g.emitFail(row.failExpr, lookup)
			} else {
				ev := g.emitExpr(row.valExpr, lookup)
				g.linef("%s = %s", res, ev)
			}
			if !allWild {
				g.linef("}")
			}
			g.linef("}")
		}
		g.linef("_ = %s", done)
	}
	if rec == nil {
		// Preserve colVars -> md -> l_<name> fresh() order for existing Tier 1/2a output (#314).
		colVars := g.emitMatchCols(i.matchCols, lookup)
		done := g.fresh("md")
		res := g.fresh("l_" + i.name)
		g.linef("%s := false", done)
		g.linef("var %s []uint16", res)
		emitRows(colVars, done, res)
		g.linef("_ = %s", res)
		(*varVars)[i.name] = res
		return
	}
	res := g.fresh("l_" + i.name)
	g.linef("var %s []uint16", res)
	cm, ok, _, _ := g.emitCatch(false, func() error {
		colVars := g.emitMatchCols(i.matchCols, lookup)
		done := g.fresh("md")
		g.linef("%s := false", done)
		emitRows(colVars, done, res)
		return nil
	})
	g.linef("if %s {", ok)
	saved := maps.Clone(*varVars)
	g.traceStep(rec.line.num)
	g.emitBindErrVar(rec.errVar, cm, *varVars)
	if rec.failExpr != nil {
		g.emitFail(rec.failExpr, lookup)
	} else {
		fv := g.emitExpr(rec.valExpr, lookup)
		g.linef("%s = %s", res, fv)
	}
	*varVars = saved
	g.linef("}")
	g.linef("_ = %s", res)
	(*varVars)[i.name] = res
}

func (g *tier1Go) emitMatchStmt(i *instruction, varVars *map[string]string, lookup func(string) string, loopStack []bool, emitOne func(*instruction) error, emitSeq func([]*instruction) error) error {
	rows, rec := splitMatchRecourse(i.matchRows)
	emitBody := func() error {
		colVars := g.emitMatchCols(i.matchCols, lookup)
		done := g.fresh("md")
		g.linef("%s := false", done)
		for _, row := range rows {
			g.linef("if !%s {", done)
			okVar, allWild := g.emitRowGuard(colVars, row.cells, lookup)
			if !allWild {
				g.linef("if %s {", g.traceTest(row.line.num, okVar))
			}
			g.linef("%s = true", done)
			saved := maps.Clone(*varVars)
			if err := emitOne(row.stmt); err != nil {
				return err
			}
			*varVars = saved
			if !allWild {
				g.linef("}")
			}
			g.linef("}")
		}
		g.linef("_ = %s", done)
		return nil
	}
	if rec == nil {
		return emitBody()
	}
	canBreak := hasActiveLoop(loopStack) || g.catchBreakVar != ""
	canRet := g.inRefrain || g.catchRetFlag != ""
	cm, ok, broke, rv, rf, err := g.emitCatchEx(canBreak, canRet, false, emitBody)
	if err != nil {
		return err
	}
	g.linef("if %s {", ok)
	saved := maps.Clone(*varVars)
	g.emitBindErrVar(rec.errVar, cm, *varVars)
	if err := emitSeq(rec.body); err != nil {
		return err
	}
	*varVars = saved
	g.linef("}")
	if rf != "" {
		g.linef("if %s { %s }", rf, g.returnStmt(rv))
	}
	if broke != "" {
		g.linef("if %s { %s }", broke, g.breakStmt())
	}
	return nil
}

func (g *tier1Go) emitRecourseTail(i *instruction, varVars *map[string]string, emitSeq func([]*instruction) error) error {
	entryVars := maps.Clone(*varVars)
	cm, ok, _, err := g.emitCatch(false, func() error {
		return emitSeq(i.matchRows[0].body)
	})
	if err != nil {
		return err
	}
	rec := i.matchRows[1]
	g.linef("if %s {", ok)
	*varVars = maps.Clone(entryVars)
	g.emitBindErrVar(rec.errVar, cm, *varVars)
	if err := emitSeq(rec.body); err != nil {
		return err
	}
	g.linef("}")
	*varVars = entryVars
	return nil
}

func extractDecisions(ir []*instruction) ([]*decisionDecl, error) {
	hasDec := false
	for _, ins := range ir {
		if ins.op == "decision" {
			hasDec = true
			break
		}
	}
	if !hasDec {
		return nil, nil
	}
	out := make([]*decisionDecl, 0, len(ir))
	for _, ins := range ir {
		if ins.op == "refrain" {
			continue
		}
		if ins.op != "decision" {
			return nil, ins.err("cannot mix decision blocks with top-level statements")
		}
		out = append(out, ins.matchRows[0].decision)
	}
	return out, nil
}

func extractRefrains(ir []*instruction) []*refrainDecl {
	var out []*refrainDecl
	for _, ins := range ir {
		if ins.op == "refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].refrain != nil {
			out = append(out, ins.matchRows[0].refrain)
		}
	}
	return out
}

func goTerminates(ir []*instruction, inCatch bool) bool {
	lastStart := -1
	for k := 0; k < len(ir); k++ {
		lastStart = k
		if ir[k].op == "if" || ir[k].op == "repeat" || ir[k].op == "recent" {
			_, k = findBlockBounds(ir, k)
		}
	}
	if lastStart < 0 {
		return false
	}
	ins := ir[lastStart]
	switch ins.op {
	case "return":
		return true
	case "fail":
		return ins.cond == nil
	case "break":
		return inCatch
	case "if":
		elseIdx, endIdx := findBlockBounds(ir, lastStart)
		if elseIdx < 0 {
			return false
		}
		return goTerminates(ir[lastStart+1:elseIdx], inCatch) && goTerminates(ir[elseIdx+1:endIdx], inCatch)
	}
	return false
}

func (g *tier1Go) emitEncore(i *instruction, varVars *map[string]string, loopStack []bool, emitSeq func([]*instruction) error) error {
	rows, rec := splitMatchRecourse(i.matchRows)
	attemptBody := rows[0].body
	canBreak := hasActiveLoop(loopStack) || g.catchBreakVar != ""
	canRet := g.inRefrain || g.catchRetFlag != ""
	lastErr, failed, attempt := g.fresh("el"), g.fresh("ef"), g.fresh("ea")
	g.linef("var %s string", lastErr)
	g.linef("%s := false", failed)
	var encoreBroke string
	if canBreak {
		encoreBroke = g.fresh("eb")
		g.linef("%s := false", encoreBroke)
	}
	g.linef("for %s := 0; %s < %d; %s++ {", attempt, attempt, i.count+1, attempt)
	if g.tracePkg != "" {
		g.linef("stage.TraceLoop(%d, %s+1)", i.num, attempt)
	}
	saved := maps.Clone(*varVars)
	cm, ok, broke, rv, rf, err := g.emitCatchEx(canBreak, canRet, goTerminates(attemptBody, true), func() error {
		*varVars = maps.Clone(saved)
		return emitSeq(attemptBody)
	})
	*varVars = saved
	if err != nil {
		return err
	}
	if rf != "" {
		g.linef("if %s { %s }", rf, g.returnStmt(rv))
	}
	if broke != "" {
		g.linef("if %s { %s = false; %s = true; break }", broke, failed, encoreBroke)
	}
	g.linef("if !%s { %s = false; break }", ok, failed)
	g.linef("%s = %s", lastErr, cm)
	g.linef("%s = true", failed)
	g.linef("}")
	if encoreBroke != "" {
		g.linef("if %s { %s }", encoreBroke, g.breakStmt())
	}
	g.linef("if %s {", failed)
	if rec != nil {
		*varVars = maps.Clone(saved)
		g.emitBindErrVar(rec.errVar, lastErr, *varVars)
		if err := emitSeq(rec.body); err != nil {
			return err
		}
		*varVars = saved
	} else if g.catchMode {
		g.linef("return %s, true, nil", lastErr)
	} else {
		g.needErrors = true
		g.linef("%s", g.retErr("errors.New("+lastErr+")"))
	}
	g.linef("}")
	return nil
}

func emitRefrains(sharedG *tier1Go, out *bytes.Buffer, refrains []*refrainDecl) error {
	if len(refrains) == 0 {
		return nil
	}
	sharedSets := make(map[string]bool, len(sharedG.sets))
	for k := range sharedG.sets {
		sharedSets[k] = true
	}
	for _, d := range refrains {
		rg := newTier1Go(sharedG.prefix, "nil", sharedG.sets, nil)
		rg.tracePkg = sharedG.tracePkg
		rg.version = sharedG.version
		rg.inRefrain = true
		params := make([]string, 0, len(d.params)+1)
		if d.recursive {
			params = append(params, "depth int")
		}
		varVars := make(map[string]string, len(d.params))
		for _, pn := range d.params {
			gv := "p_" + pn
			params = append(params, gv+" []uint16")
			varVars[pn] = gv
		}
		rg.linef("\nfunc %s(%s) ([]uint16, error) {", rg.h("ref_"+d.name), strings.Join(params, ", "))
		rg.traceStep(d.line.num)
		if d.recursive {
			rg.needErrors = true
			rg.linef("if depth > %d { return nil, errors.New(%q) }", d.depth, fmt.Sprintf("refrain %s exceeded depth %d", d.name, d.depth))
		}
		var scopeStack []map[string]string
		var loopStack []bool
		var breakStack []string
		lookup := func(name string) string { return varVars[name] }
		var emitOne func(*instruction) error
		emitSeq := func(ir []*instruction) error {
			for _, i := range ir {
				if err := emitOne(i); err != nil {
					return err
				}
			}
			return nil
		}
		emitOne = func(i *instruction) error {
			if plainStep(i) {
				rg.traceStep(i.num)
			}
			switch i.op {
			case "rest":
			case "return":
				rg.linef("%s", rg.returnStmt(rg.emitExpr(i.expr, lookup)))
			case "if":
				var okVar string
				if i.cond != nil {
					okVar = rg.emitCond(i.cond, lookup)
				} else {
					okVar = rg.fresh("ok")
					rg.needSlices = true
					cmp := fmt.Sprintf("slices.Equal(%s, %s)", lookup(i.left), lookup(i.right))
					if i.test == "!=" {
						cmp = "!" + cmp
					}
					rg.linef("%s := %s", okVar, cmp)
				}
				scopeStack = append(scopeStack, maps.Clone(varVars))
				loopStack = append(loopStack, false)
				breakStack = append(breakStack, rg.catchBreakVar)
				rg.linef("if %s {", rg.traceTest(i.num, okVar))
			case "expect":
				rg.emitExpect(i.line, i.cond, i.left, i.test, i.right, i.reason, i.expectText, lookup)
			case "fail":
				rg.emitFailStmt(i, lookup)
			case "bind":
				rg.emitBind(i, varVars, lookup)
			case "match_bind":
				rg.emitMatchBind(i, &varVars, lookup)
			case "match_stmt":
				return rg.emitMatchStmt(i, &varVars, lookup, loopStack, emitOne, emitSeq)
			case "encore":
				return rg.emitEncore(i, &varVars, loopStack, emitSeq)
			case "repeat":
				scopeStack = append(scopeStack, maps.Clone(varVars))
				loopStack = append(loopStack, true)
				breakStack = append(breakStack, rg.catchBreakVar)
				rg.catchBreakVar = ""
				emitRepeat(&rg.Buffer, i, rg.tracePkg != "")
			case "break":
				rg.linef("%s", rg.breakStmt())
			case "else":
				varVars = maps.Clone(scopeStack[len(scopeStack)-1])
				rg.linef("} else {")
			case "end":
				varVars = scopeStack[len(scopeStack)-1]
				scopeStack = scopeStack[:len(scopeStack)-1]
				loopStack = loopStack[:len(loopStack)-1]
				rg.catchBreakVar = breakStack[len(breakStack)-1]
				breakStack = breakStack[:len(breakStack)-1]
				rg.linef("}")
			default:
				return i.err("unsupported operation %q inside refrain %q", i.op, d.name)
			}
			return nil
		}
		if d.recourse != nil {
			entryVars := maps.Clone(varVars)
			cm, ok, _, rv, rf, err := rg.emitCatchEx(false, true, goTerminates(d.body, true), func() error {
				return emitSeq(d.body)
			})
			if err != nil {
				return err
			}
			rg.linef("if %s {", ok)
			varVars = maps.Clone(entryVars)
			rg.emitBindErrVar(d.recourse.errVar, cm, varVars)
			if err := emitSeq(d.recourse.body); err != nil {
				return err
			}
			if !goTerminates(d.recourse.body, false) {
				rg.needErrors = true
				rg.linef("return nil, errors.New(%q)", fmt.Sprintf("refrain %s did not return", d.name))
			}
			rg.linef("} else {")
			rg.needErrors = true
			rg.linef("if !%s { return nil, errors.New(%q) }", rf, fmt.Sprintf("refrain %s did not return", d.name))
			rg.linef("return %s, nil", rv)
			rg.linef("}")
		} else {
			if err := emitSeq(d.body); err != nil {
				return err
			}
			if !goTerminates(d.body, false) {
				rg.needErrors = true
				rg.linef("return nil, errors.New(%q)", fmt.Sprintf("refrain %s did not return", d.name))
			}
		}
		rg.linef("}")
		out.Write(rg.Bytes())
		sharedG.mergeFrom(rg, sharedSets)
	}
	return nil
}

func scanRulingBool(ir []*instruction) (hasBool, hasNonBool bool) {
	for _, i := range ir {
		if i.op == "ruling" && i.expr != nil {
			if i.expr.vkind == kindBool {
				hasBool = true
			} else {
				hasNonBool = true
			}
		}
		for _, row := range i.matchRows {
			if row.stmt != nil {
				hb, hn := scanRulingBool([]*instruction{row.stmt})
				hasBool = hasBool || hb
				hasNonBool = hasNonBool || hn
			}
			if len(row.body) > 0 {
				hb, hn := scanRulingBool(row.body)
				hasBool = hasBool || hb
				hasNonBool = hasNonBool || hn
			}
		}
	}
	return
}

func checkRulingBool(ir []*instruction) (bool, error) {
	hb, hn := scanRulingBool(ir)
	if hb && hn {
		return false, fmt.Errorf("ruling mixes boolean and non-boolean values")
	}
	return hb, nil
}

// emitFari2 emits Go executables for Fari 2 and Fari 3 decisions.
// These programs do not yet have a Rust lowering.
func emitFari2(c *compiler, digest, source string) (*Sources, error) {
	decisions, err := extractDecisions(c.ir)
	if err != nil {
		return nil, err
	}
	if len(decisions) > 0 {
		return emitFari2Decisions(c, decisions, digest, source)
	}
	if _, err := checkRulingBool(c.ir); err != nil {
		return nil, err
	}
	if _, _, _, err := collectAndCheckRoutes(c.ir); err != nil {
		return nil, err
	}
	g := c.newGoEmitter("fari_")
	g.linef("func main() {")
	if err := emitFari2ExecBody(g, digest, c.defaults, c.inputLine, c.namedInputs, c.ir, ""); err != nil {
		return nil, err
	}
	return finalizeFari2Exec(g, extractRefrains(c.ir), source)
}

func resolveDecisionGoNames(decisions []*decisionDecl, fnOpt string) ([]string, error) {
	goNames := make([]string, len(decisions))
	usedSyms := make(map[string]string)
	claim := func(sym, dec string) error {
		if prev, ok := usedSyms[sym]; ok {
			return fmt.Errorf("decision %q collides with %q on Go identifier %q", dec, prev, sym)
		}
		usedSyms[sym] = dec
		return nil
	}
	for i, d := range decisions {
		goName := snakeToPascal(d.name)
		if fnOpt != "Run" {
			goName = fnOpt + goName
		}
		goNames[i] = goName
		for _, sym := range []string{goName, goName + "Result"} {
			if err := claim(sym, d.name); err != nil {
				return nil, err
			}
		}
		if len(d.namedInputs) > 0 {
			for _, sym := range []string{goName + "Input", "Default" + goName + "Input"} {
				if err := claim(sym, d.name); err != nil {
					return nil, err
				}
			}
		}
	}
	return goNames, nil
}

func (g *tier1Go) newDecisionEmitter(idx int, d *decisionDecl) *tier1Go {
	mergedSets := maps.Clone(g.sets)
	if mergedSets == nil {
		mergedSets = map[string]wordSet{}
	}
	setPrefix := map[string]string{}
	for _, sn := range d.localSetOrder {
		mergedSets[sn] = d.localSets[sn]
		setPrefix[sn] = fmt.Sprintf("%sd%d_", g.prefix, idx)
	}
	dg := newTier1Go(g.prefix, "", mergedSets, nil)
	dg.version = g.version
	dg.tracePkg = g.tracePkg
	dg.setPrefix = setPrefix
	return dg
}

func emitFari2Decisions(c *compiler, decisions []*decisionDecl, digest, source string) (*Sources, error) {
	if _, err := resolveDecisionGoNames(decisions, "Run"); err != nil {
		return nil, err
	}
	sharedG := c.newGoEmitter("fari_")
	sharedSets := make(map[string]bool, len(c.sets))
	for k := range c.sets {
		sharedSets[k] = true
	}
	sharedG.needOS = true
	sharedG.needStrings = true
	sharedG.needFmt = true
	sharedG.needErrors = true

	names := make([]string, len(decisions))
	for i, d := range decisions {
		names[i] = d.name
		if _, err := checkRulingBool(d.body); err != nil {
			return nil, fmt.Errorf("decision %s: %w", d.name, err)
		}
		if _, _, _, err := collectAndCheckRoutes(d.body); err != nil {
			return nil, fmt.Errorf("decision %s: %w", d.name, err)
		}
	}

	sharedG.linef("func main() {")
	sharedG.linef("var decName string")
	sharedG.linef("var pass []string")
	sharedG.linef("rawArgs := os.Args[1:]")
	sharedG.linef("for idx := 0; idx < len(rawArgs); idx++ {")
	sharedG.linef("arg := rawArgs[idx]")
	sharedG.linef("if arg == \"-decision\" || arg == \"--decision\" {")
	sharedG.linef("if idx+1 >= len(rawArgs) { os.Exit(stage.ExitCode(os.Stderr, errors.New(\"missing argument for -decision\"))) }")
	sharedG.linef("idx++; decName = rawArgs[idx]")
	sharedG.linef("} else if strings.HasPrefix(arg, \"-decision=\") { decName = arg[10:] } else if strings.HasPrefix(arg, \"--decision=\") { decName = arg[11:] } else { pass = append(pass, arg) }")
	sharedG.linef("}")
	if len(decisions) == 1 {
		sharedG.linef("if decName == \"\" { decName = %q }", decisions[0].name)
	} else {
		sharedG.linef("if decName == \"\" { os.Exit(stage.ExitCode(os.Stderr, errors.New(%q))) }", "select a decision with -decision NAME (available: "+strings.Join(names, ", ")+")")
	}
	sharedG.linef("switch decName {")
	for _, d := range decisions {
		sharedG.linef("case %q: fari_dec_%s(pass)", d.name, d.name)
	}
	sharedG.linef("default: os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"unknown decision %%q\", decName)))")
	sharedG.linef("}")
	sharedG.linef("}")

	var localHelpers bytes.Buffer
	for idx, d := range decisions {
		dg := sharedG.newDecisionEmitter(idx, d)
		dg.linef("\nfunc fari_dec_%s(inArgs []string) {", d.name)
		dg.traceStep(d.line.num)
		if err := emitFari2ExecBody(dg, digest, d.defaults, d.inputLine, d.namedInputs, d.body, d.name); err != nil {
			return nil, err
		}
		sharedG.Write(dg.Bytes())
		sharedG.mergeFrom(dg, sharedSets)
		dg.writeSetVars(&localHelpers, d.localSetOrder)
	}

	var helpers bytes.Buffer
	helpers.Write(localHelpers.Bytes())
	if err := emitRefrains(sharedG, &helpers, extractRefrains(c.ir)); err != nil {
		return nil, err
	}
	sharedG.writeHelpers(&helpers)
	return formatFari2Exec(sharedG, helpers.Bytes(), source)
}

func finalizeFari2Exec(g *tier1Go, refrains []*refrainDecl, source string) (*Sources, error) {
	var helpers bytes.Buffer
	if err := emitRefrains(g, &helpers, refrains); err != nil {
		return nil, err
	}
	g.writeHelpers(&helpers)
	return formatFari2Exec(g, helpers.Bytes(), source)
}

func formatFari2Exec(g *tier1Go, helpers []byte, source string) (*Sources, error) {
	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated by faric from Fari source %d. DO NOT EDIT.\npackage main\n\n", g.version)
	extra := []string{"github.com/WillBeebe/fari/wire/stage"}
	if g.version == 3 && g.needParseGlyphs {
		extra = append(extra, "github.com/WillBeebe/fari/wire/notation")
	}
	imps := g.imports(extra...)
	out.WriteString("import (\n")
	for _, imp := range imps {
		fmt.Fprintf(&out, "\t%q\n", imp)
	}
	out.WriteString(")\n\n")
	fmt.Fprintf(&out, "const fariSource = %s\n\n", sourceLiteral(source))
	out.Write(g.Bytes())
	out.Write(helpers)

	formatted, err := format.Source(out.Bytes())
	if err != nil {
		return nil, fmt.Errorf("internal: format generated Go: %w", err)
	}
	rust := fmt.Appendf(nil, "// Code generated by faric from Fari source %d. DO NOT EDIT.\ncompile_error!(\"fari %d Tier 1 Rust codegen is not yet implemented\");\n", g.version, g.version)
	return &Sources{Go: formatted, Rust: rust, SourceVersion: g.version, RustUnsupported: fmt.Sprintf("Fari %d decision programs", g.version)}, nil
}

func emitFari2ExecBody(g *tier1Go, digest string, defaults []uint16, inputLine int, namedInputs []namedInput, ir []*instruction, decision string) error {
	hasRuling, hasRecourse, _ := scanTier2Features(ir)
	runMain, execute, decisionDigest := "MainV1", "ExecuteV1", "DecisionDigest"
	if g.version == 3 {
		runMain, execute, decisionDigest = "Main64", "Execute64", "DecisionDigest64"
	}
	varVars := map[string]string{"input": "s.Input"}
	var scopeStack []map[string]string
	var loopStack []bool
	var breakStack []string
	lookup := func(name string) string { return varVars[name] }

	goDefaults := "nil"
	if defaults != nil {
		goDefaults = "[]uint16{" + numbers(defaults) + "}"
	}

	if len(namedInputs) > 0 {
		g.needOS = true
		g.needStrings = true
		g.needFmt = true
		g.needErrors = true
		for _, ni := range namedInputs {
			vn := g.fresh("in_" + ni.name)
			varVars[ni.name] = vn
			g.linef("%s := []uint16{%s}", vn, numbers(ni.tokens))
		}
		g.linef("var rest []string")
		if decision != "" {
			g.linef("args := inArgs")
		} else {
			g.linef("args := os.Args[1:]")
		}
		g.linef("for idx := 0; idx < len(args); idx++ {")
		g.linef("arg := args[idx]")
		g.linef("var kv string")
		g.linef("if arg == \"-set\" || arg == \"--set\" {")
		g.linef("if idx+1 >= len(args) { os.Exit(stage.ExitCode(os.Stderr, errors.New(\"missing argument for -set\"))) }")
		g.linef("idx++; kv = args[idx]")
		g.linef("} else if strings.HasPrefix(arg, \"-set=\") { kv = arg[5:] } else if strings.HasPrefix(arg, \"--set=\") { kv = arg[6:] } else { rest = append(rest, arg); continue }")
		g.linef("k, v, ok := strings.Cut(kv, \"=\")")
		g.linef("if !ok { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"expected -set name=value, got %%q\", kv))) }")
		g.linef("switch k {")
		for _, ni := range namedInputs {
			vn := varVars[ni.name]
			g.linef("case %q:", ni.name)
			switch ni.form {
			case inputGlyph:
				g.needParseGlyphs = true
				if g.version == 3 {
					g.linef("toks, err := notation.Parse64(v, %d)", limits.V1.InputSymbols)
				} else {
					g.linef("toks, err := %s(v)", g.h("parseGlyphs"))
				}
				g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
				g.linef("%s = toks", vn)
			case inputNum:
				g.needStrconv = true
				g.needEncUint = true
				if ni.vkind == kindPlain {
					g.linef("if len(v) == 0 || (len(v) > 1 && v[0] == '0') { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: invalid unsigned decimal %%q\", v))) }", ni.name)
					g.linef("n, err := strconv.ParseUint(v, 10, 64)")
					g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
					g.linef("%s = %s(n)", vn, g.h("encodeUint64"))
				} else {
					var suffixes []string
					for suf, sp := range unitSpecs {
						if sp.kind == ni.vkind {
							suffixes = append(suffixes, suf)
						}
					}
					// Sort longest suffix first so "ms" matches before "s".
					for i := 0; i < len(suffixes); i++ {
						for j := i + 1; j < len(suffixes); j++ {
							if len(suffixes[j]) > len(suffixes[i]) || (len(suffixes[j]) == len(suffixes[i]) && suffixes[j] < suffixes[i]) {
								suffixes[i], suffixes[j] = suffixes[j], suffixes[i]
							}
						}
					}
					g.linef("raw, mult := v, uint64(1)")
					g.linef("switch {")
					needMul := false
					for _, suf := range suffixes {
						sp := unitSpecs[suf]
						if sp.mult > 1 {
							needMul = true
							g.needMathBits = true
						}
						g.linef("case strings.HasSuffix(v, %q): raw = v[:len(v)-%d]; mult = %d", suf, len(suf), sp.mult)
					}
					g.linef("}")
					g.linef("if len(raw) == 0 || (len(raw) > 1 && raw[0] == '0') { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: invalid %s %%q\", v))) }", ni.name, ni.vkind)
					g.linef("base, err := strconv.ParseUint(raw, 10, 64)")
					g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
					if needMul {
						g.linef("var n uint64")
						g.linef("if mult == 1 { n = base } else { hi, lo := bits.Mul64(base, mult); if hi != 0 { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: integer overflow %%q\", v))) }; n = lo }")
						g.linef("%s = %s(n)", vn, g.h("encodeUint64"))
					} else {
						g.linef("_ = mult")
						g.linef("%s = %s(base)", vn, g.h("encodeUint64"))
					}
				}
			case inputString:
				g.needEncText = true
				g.linef("toks, err := %s(v)", g.h("encodeText"))
				g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
				g.linef("%s = toks", vn)
			case inputBool:
				g.linef("switch v {")
				g.linef("case \"true\": %s = []uint16{1}", vn)
				g.linef("case \"false\": %s = []uint16{0}", vn)
				g.linef("default: os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: expected true or false, got %%q\", v)))", ni.name)
				g.linef("}")
			}
		}
		g.linef("default:")
		g.linef("os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"unknown input %%q\", k)))")
		g.linef("}")
		g.linef("}")
		words := make([]string, len(namedInputs))
		for i, ni := range namedInputs {
			words[i] = varVars[ni.name]
		}
		g.linef("digest := stage.%s(%q, %q, %s)", decisionDigest, digest, decision, strings.Join(words, ", "))
		g.linef("err := stage.%s(rest, os.Stdout, os.Stderr, digest, nil, stage.WithSource(fariSource, func(s *stage.Session) error {", execute)
	} else if decision != "" {
		g.needOS = true
		g.linef("digest := stage.%s(%q, %q)", decisionDigest, digest, decision)
		g.linef("err := stage.%s(inArgs, os.Stdout, os.Stderr, digest, %s, stage.WithSource(fariSource, func(s *stage.Session) error {", execute, goDefaults)
	} else {
		g.linef("stage.%s(%q, %s, stage.WithSource(fariSource, func(s *stage.Session) error {", runMain, digest, goDefaults)
	}
	if decision != "" {
		g.linef("s.Decision(%q)", decision)
	}
	g.traceStep(inputLine)
	for _, ni := range namedInputs {
		g.traceStep(ni.line.num)
		g.linef("s.NamedInput(%q, %s)", ni.name, varVars[ni.name])
	}
	g.emitTier2ResultVars(hasRuling, hasRecourse)

	var emitOne func(i *instruction) error
	var emitSeq func(ir []*instruction) error
	emitSeq = func(ir []*instruction) error {
		releases := lastUses(ir)
		for index, i := range ir {
			if err := emitOne(i); err != nil {
				return err
			}
			for _, name := range releases[index] {
				g.linef("stage.Release(&v_%s)", name)
			}
		}
		return nil
	}
	emitOne = func(i *instruction) error {
		if plainStep(i) {
			g.traceStep(i.num)
		}
		switch i.op {
		case "rest", "refrain":
		case "memory":
			g.linef("if err := s.Gorilla(%q, %d, %d); err != nil { %s }", i.name, i.count, i.page, g.retFatal("err"))
		case "repeat":
			scopeStack = append(scopeStack, maps.Clone(varVars))
			loopStack = append(loopStack, true)
			breakStack = append(breakStack, g.catchBreakVar)
			g.catchBreakVar = ""
			emitRepeat(&g.Buffer, i, g.tracePkg != "")
		case "break":
			g.linef("%s", g.breakStmt())
		case "recent":
			scopeStack = append(scopeStack, maps.Clone(varVars))
			loopStack = append(loopStack, true)
			breakStack = append(breakStack, g.catchBreakVar)
			g.catchBreakVar = ""
			g.linef("for step := range %d {", i.count)
			g.linef("lesson, ok, err := s.Recent(%d, step)", i.count)
			g.linef("if err != nil { %s }", g.retFatal("err"))
			g.linef("if !ok { break }")
			if g.tracePkg != "" {
				g.linef("stage.TraceLoop(%d, step+1)", i.num)
			}
			lv, rv := g.fresh("l_"+i.left), g.fresh("l_"+i.right)
			varVars[i.left], varVars[i.right] = lv, rv
			g.linef("%s, %s := lesson.Observation.Tokens, lesson.Decision.Tokens", lv, rv)
			g.linef("_, _ = %s, %s", lv, rv)
		case "remember":
			g.linef("if err := s.Remember(%d, %s, %s, %s); err != nil { %s }", i.num, lookup(i.left), lookup(i.right), i.threshold, g.retFatal("err"))
		case "if":
			if i.threshold != "" {
				scopeStack = append(scopeStack, maps.Clone(varVars))
				loopStack = append(loopStack, false)
				breakStack = append(breakStack, g.catchBreakVar)
				g.linef("if ok, err := s.Recalls(%d, %s, %s, %s); err != nil { %s } else if %s {", i.num, lookup(i.left), lookup(i.right), i.threshold, g.retFatal("err"), g.traceTest(i.num, "ok"))
				return nil
			}
			var okVar string
			if i.cond != nil {
				okVar = g.emitCond(i.cond, lookup)
			} else {
				okVar = g.fresh("ok")
				e := fmt.Sprintf("stage.Equal(%s, %s)", lookup(i.left), lookup(i.right))
				if i.test == "!=" {
					e = "!" + e
				}
				g.linef("%s := %s", okVar, e)
			}
			scopeStack = append(scopeStack, maps.Clone(varVars))
			loopStack = append(loopStack, false)
			breakStack = append(breakStack, g.catchBreakVar)
			g.linef("if %s {", g.traceTest(i.num, okVar))
		case "expect":
			g.emitExpect(i.line, i.cond, i.left, i.test, i.right, i.reason, i.expectText, lookup)
		case "fail":
			g.emitFailStmt(i, lookup)
		case "ruling":
			g.emitRuling(i, lookup)
		case "recourse_ladder":
			g.emitRecourseLadder(i, lookup)
		case "recourse_tail":
			return g.emitRecourseTail(i, &varVars, emitSeq)
		case "bind":
			g.emitBind(i, varVars, lookup)
		case "match_bind":
			g.emitMatchBind(i, &varVars, lookup)
		case "match_stmt":
			return g.emitMatchStmt(i, &varVars, lookup, loopStack, emitOne, emitSeq)
		case "encore":
			return g.emitEncore(i, &varVars, loopStack, emitSeq)
		case "else":
			varVars = maps.Clone(scopeStack[len(scopeStack)-1])
			g.linef("} else {")
		case "end":
			varVars = scopeStack[len(scopeStack)-1]
			scopeStack = scopeStack[:len(scopeStack)-1]
			loopStack = loopStack[:len(loopStack)-1]
			g.catchBreakVar = breakStack[len(breakStack)-1]
			breakStack = breakStack[:len(breakStack)-1]
			g.linef("}")
		case "serve":
			if i.cond != nil {
				uc := g.traceTest(i.num, g.emitCond(i.cond, lookup))
				g.linef("if !%s {", uc)
			}
			if i.expr != nil && i.expr.vkind == kindBool {
				g.needDecBool = true
				g.needRawASCII = true
				bv, ev := g.fresh("rb"), g.fresh("re")
				g.linef("%s, %s := %s(%s)", bv, ev, g.h("decodeBool"), lookup(i.copyName))
				g.linef("if %s != nil { %s }", ev, g.retFatal(ev))
				tv := g.fresh("rt")
				g.linef("%s := \"false\"; if %s { %s = \"true\" }", tv, bv, tv)
				g.linef("if err := s.Serve(%d, %q, %s(%s)); err != nil { %s }", i.num, i.name, g.h("encodeASCII"), tv, g.retFatal("err"))
			} else {
				g.linef("if err := s.Serve(%d, %q, %s); err != nil { %s }", i.num, i.name, lookup(i.copyName), g.retFatal("err"))
			}
			if i.cond != nil {
				g.linef("}")
			}
		case "send":
			prefix := fmt.Sprintf("%d, %q, %q, %q", i.num, i.name, i.who, i.kind)
			gp := "[]uint16{" + numbers(i.tokens) + "}"
			if i.copyName != "" {
				gp = lookup(i.copyName)
			}
			gr := `""`
			if i.reply != "" {
				gr = "v_" + i.reply + ".ID"
			}
			gc := fmt.Sprintf("s.Send(%s, %s, %s)", prefix, gp, gr)
			if i.used {
				g.linef("v_%s, err := %s", i.name, gc)
				g.linef("if err != nil { %s }", g.retFatal("err"))
				varVars[i.name] = "v_" + i.name + ".Tokens"
			} else {
				g.linef("if _, err := %s; err != nil { %s }", gc, g.retFatal("err"))
			}
		}
		return nil
	}

	if err := emitSeq(ir); err != nil {
		return err
	}
	if hasRuling {
		g.needFmt = true
		g.linef("if fariRuling != \"\" { fmt.Printf(\"ruling: %%s value=%%q reason=%%q\\n\", fariRuling, fariRulingVal, fariRulingReason) }")
	}
	if hasRecourse {
		g.needFmt = true
		g.linef("if len(fariRecourse) > 0 { fmt.Printf(\"recourse: %%q\\n\", fariRecourse) }")
	}
	if hasRuling {
		ladder := "nil"
		if hasRecourse {
			ladder = "fariRecourse"
		}
		g.linef("s.Ruling(fariRuling, fariRulingVal, fariRulingReason, %s)", ladder)
	} else if hasRecourse {
		g.linef("s.Ruling(\"\", nil, \"\", fariRecourse)")
	}
	g.linef("return nil")
	g.linef("}))")
	if len(namedInputs) > 0 || decision != "" {
		g.linef("if code := stage.ExitCode(os.Stderr, err); code != 0 { os.Exit(code) }")
	}
	g.linef("}")
	return nil
}

type routeField struct {
	path, varName, field string
	isBool               bool
}

var reservedResultFields = map[string]bool{
	"Last": true, "Routes": true, "Ruling": true,
	"Value": true, "Reason": true, "Recourse": true, "SourceSHA256": true,
}

func collectRoutesFari2(ir []*instruction, routes map[string]string, paths *[]string, boolRoutes, nonBoolRoutes map[string]bool) {
	for _, i := range ir {
		if i.op == "serve" {
			if routes[i.name] == "" {
				routes[i.name] = fmt.Sprintf("route%d", len(*paths))
				*paths = append(*paths, i.name)
			}
			if i.expr != nil && i.expr.vkind == kindBool {
				boolRoutes[i.name] = true
			} else {
				nonBoolRoutes[i.name] = true
			}
		}
		for _, row := range i.matchRows {
			if row.stmt != nil {
				collectRoutesFari2([]*instruction{row.stmt}, routes, paths, boolRoutes, nonBoolRoutes)
			}
			if len(row.body) > 0 {
				collectRoutesFari2(row.body, routes, paths, boolRoutes, nonBoolRoutes)
			}
		}
	}
}

func collectAndCheckRoutes(ir []*instruction) (routes map[string]string, paths []string, boolRoutes map[string]bool, err error) {
	routes = make(map[string]string)
	boolRoutes = make(map[string]bool)
	nonBoolRoutes := make(map[string]bool)
	collectRoutesFari2(ir, routes, &paths, boolRoutes, nonBoolRoutes)
	for _, path := range paths {
		if boolRoutes[path] && nonBoolRoutes[path] {
			return nil, nil, nil, fmt.Errorf("route %q mixes boolean and non-boolean values", path)
		}
	}
	return routes, paths, boolRoutes, nil
}

func compileGoLibraryFari2(src []byte, c *compiler, opt GoLibraryOptions) ([]byte, error) {
	decisions, err := extractDecisions(c.ir)
	if err != nil {
		return nil, err
	}
	if len(decisions) > 0 {
		return compileGoLibraryDecisions(src, c, decisions, opt)
	}
	g := c.newGoEmitter("fari_" + opt.Function + "_")
	if err := emitGoLibraryUnit(g, opt.Function, opt.Route, c.defaults, c.namedInputs, c.ir); err != nil {
		return nil, err
	}
	var helpers bytes.Buffer
	if err := emitRefrains(g, &helpers, extractRefrains(c.ir)); err != nil {
		return nil, err
	}
	g.writeHelpers(&helpers)
	return formatGoLibraryFari2(src, c.version, opt.Package, g.imports(), g.Bytes(), helpers.Bytes())
}

func compileGoLibraryDecisions(src []byte, c *compiler, decisions []*decisionDecl, opt GoLibraryOptions) ([]byte, error) {
	if opt.Route != "" {
		return nil, fmt.Errorf("-route cannot be used with a file containing decision blocks")
	}
	goNames, err := resolveDecisionGoNames(decisions, opt.Function)
	if err != nil {
		return nil, err
	}

	sharedPrefix := "fari_" + goNames[0] + "_"
	sharedG := c.newGoEmitter(sharedPrefix)
	sharedSets := make(map[string]bool, len(c.sets))
	for k := range c.sets {
		sharedSets[k] = true
	}

	var bodies, localHelpers bytes.Buffer
	sourceSHA := sha256.Sum256(src)
	for idx, d := range decisions {
		dg := sharedG.newDecisionEmitter(idx, d)
		if err := emitGoLibraryUnit(dg, goNames[idx], "", d.defaults, d.namedInputs, d.body); err != nil {
			return nil, fmt.Errorf("decision %s: %w", d.name, err)
		}
		if idx > 0 {
			bodies.WriteByte('\n')
		}
		bodies.Write(dg.Bytes())
		// Bind replay metadata to the source used for code generation, even
		// when the .fari file is absent or has since changed on disk.
		fmt.Fprintf(&bodies, "\n// SourceSHA256 identifies the Fari source compiled into this decision.\nfunc (%sResult) SourceSHA256() string { return \"%x\" }\n", goNames[idx], sourceSHA)
		sharedG.mergeFrom(dg, sharedSets)
		dg.writeSetVars(&localHelpers, d.localSetOrder)
	}

	var helpers bytes.Buffer
	helpers.Write(localHelpers.Bytes())
	if err := emitRefrains(sharedG, &helpers, extractRefrains(c.ir)); err != nil {
		return nil, err
	}
	sharedG.writeHelpers(&helpers)
	return formatGoLibraryFari2(src, c.version, opt.Package, sharedG.imports(), bodies.Bytes(), helpers.Bytes())
}

func formatGoLibraryFari2(src []byte, version int, pkg string, imps []string, body, helpers []byte) ([]byte, error) {
	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated by faric from Fari source %d. DO NOT EDIT.\n// Source SHA256: %x\n\npackage %s\n\n", version, sha256.Sum256(src), pkg)
	if len(imps) == 1 {
		fmt.Fprintf(&out, "import %q\n\n", imps[0])
	} else if len(imps) > 1 {
		out.WriteString("import (\n")
		for _, imp := range imps {
			fmt.Fprintf(&out, "\t%q\n", imp)
		}
		out.WriteString(")\n\n")
	}
	out.Write(body)
	out.Write(helpers)
	return format.Source(out.Bytes())
}

func emitGoLibraryUnit(g *tier1Go, fnName, route string, defaults []uint16, namedInputs []namedInput, ir []*instruction) error {
	routes, paths, boolRoutes, err := collectAndCheckRoutes(ir)
	if err != nil {
		return err
	}
	if route != "" && routes[route] == "" {
		return fmt.Errorf("no serve instruction for route %q", route)
	}
	rulingBool, err := checkRulingBool(ir)
	if err != nil {
		return err
	}
	var fields []routeField
	seenFields := make(map[string]string)
	fieldByPath := make(map[string]string)
	for _, path := range paths {
		m := singleSegRoute.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		field := snakeToPascal(m[1])
		if reservedResultFields[field] {
			return fmt.Errorf("route %q collides with reserved result field %q", path, field)
		}
		if prev, ok := seenFields[field]; ok {
			return fmt.Errorf("route %q collides with %q on result field %q", path, prev, field)
		}
		seenFields[field] = path
		fieldByPath[path] = field
		fields = append(fields, routeField{path: path, varName: routes[path], field: field, isBool: boolRoutes[path]})
	}
	hasRuling, hasRecourse, hasTier2Ctrl := scanTier2Features(ir)
	direct := route != "" && returnsRoute(ir, route) && !hasTier2Ctrl

	resultType := "string"
	zero := `""`
	if route == "" {
		resultType = fnName + "Result"
		zero = resultType + "{}"
	} else if boolRoutes[route] {
		resultType = "bool"
		zero = "false"
	}
	g.zero = zero
	g.rulingBool = rulingBool

	if len(namedInputs) > 0 {
		g.linef("type %sInput struct {", fnName)
		for _, ni := range namedInputs {
			switch ni.form {
			case inputGlyph:
				g.linef("\t%s []uint16", ni.field)
			case inputNum:
				g.linef("\t%s uint64", ni.field)
			case inputString:
				g.linef("\t%s string", ni.field)
			case inputBool:
				g.linef("\t%s bool", ni.field)
			}
		}
		g.linef("}\n")
		g.linef("func Default%sInput() %sInput {", fnName, fnName)
		g.linef("\treturn %sInput{", fnName)
		for _, ni := range namedInputs {
			switch ni.form {
			case inputGlyph:
				g.linef("\t\t%s: []uint16{%s},", ni.field, numbers(ni.tokens))
			case inputNum:
				g.linef("\t\t%s: %d,", ni.field, ni.numDefault)
			case inputString:
				g.linef("\t\t%s: %s,", ni.field, strconv.Quote(ni.strDefault))
			case inputBool:
				g.linef("\t\t%s: %t,", ni.field, ni.boolDefault)
			}
		}
		g.linef("\t}")
		g.linef("}\n")
	}

	if route == "" {
		g.linef("type %s struct {", resultType)
		for _, rf := range fields {
			if rf.isBool {
				g.linef("\t%s bool", rf.field)
			} else {
				g.linef("\t%s string", rf.field)
			}
		}
		g.linef("\tLast []uint16")
		g.linef("\tRoutes map[string]string")
		g.linef("\tRuling string")
		if rulingBool {
			g.linef("\tValue bool")
		} else {
			g.linef("\tValue string")
		}
		g.linef("\tReason string")
		g.linef("\tRecourse []string")
		g.linef("}\n")
	}

	varVars := map[string]string{}
	if len(namedInputs) > 0 {
		g.linef("// %s evaluates a Fari %d program locally.", fnName, g.version)
		g.linef("func %s(in %sInput) (%s, error) {", fnName, fnName, resultType)
		if direct && boolRoutes[route] && g.emitScalarBoolMatch(namedInputs, ir) {
			g.linef("}")
			return nil
		}
		for _, ni := range namedInputs {
			vn := g.fresh("in_" + ni.name)
			varVars[ni.name] = vn
			switch ni.form {
			case inputGlyph:
				g.linef("%s := in.%s", vn, ni.field)
				g.linef("if %s == nil { %s = []uint16{%s} }", vn, vn, numbers(ni.tokens))
				g.linef("if len(%s) > %d { %s }", vn, limits.V1.InputSymbols, g.fail(fmt.Sprintf("input %s exceeds %d symbols", ni.name, limits.V1.InputSymbols)))
				sv := g.fresh("sym")
				g.linef("for _, %s := range %s { if %s > %d { %s } }", sv, vn, sv, g.maxGlyph(), g.fail(fmt.Sprintf("input %s symbol outside 00-%d", ni.name, g.maxGlyph())))
			case inputNum:
				g.needEncUint = true
				g.linef("%s := %s(in.%s)", vn, g.h("encodeUint64"), ni.field)
			case inputString:
				g.needEncText = true
				g.needErrors = true
				ev := g.fresh("ie")
				g.linef("%s, %s := %s(in.%s)", vn, ev, g.h("encodeText"), ni.field)
				g.linef("if %s != nil { %s }", ev, g.retErr("errors.New("+strconv.Quote("input "+ni.name+": ")+"+"+ev+".Error())"))
			case inputBool:
				g.linef("%s := []uint16{0}", vn)
				g.linef("if in.%s { %s = []uint16{1} }", ni.field, vn)
			}
			g.linef("_ = %s", vn)
		}
	} else {
		varVars["input"] = "input"
		g.linef("// %s evaluates a Fari %d program locally. A nil input uses the source default.", fnName, g.version)
		g.linef("func %s(input []uint16) (%s, error) {", fnName, resultType)
		if defaults == nil {
			g.linef("if input != nil { %s }", g.fail("program does not declare input"))
		} else {
			g.linef("if input == nil { input = []uint16{%s} }", numbers(defaults))
			g.linef("if len(input) == 0 || len(input) > %d { %s }", limits.V1.InputSymbols, g.fail(fmt.Sprintf("expected 1 to %d input symbols", limits.V1.InputSymbols)))
			g.linef("for _, symbol := range input { if symbol > %d { %s } }", g.maxGlyph(), g.fail(fmt.Sprintf("input symbol outside 00-%d", g.maxGlyph())))
		}
	}

	if !direct {
		for _, path := range paths {
			g.linef("var %s string", routes[path])
		}
	}
	if route == "" {
		g.linef("var last []uint16")
	}
	g.emitTier2ResultVars(hasRuling, hasRecourse)

	var scopeStack []map[string]string
	var loopStack []bool
	var breakStack []string
	streams := make(map[string][]string)
	lookup := func(name string) string { return varVars[name] }

	var emitOne func(i *instruction) error
	emitSeq := func(ir []*instruction) error {
		for _, i := range ir {
			if err := emitOne(i); err != nil {
				return err
			}
		}
		return nil
	}
	emitOne = func(i *instruction) error {
		switch i.op {
		case "rest", "refrain":
			return nil
		case "send":
			var exprStr string
			if i.copyName != "" {
				exprStr = lookup(i.copyName)
			} else if len(i.tokens) == 0 {
				exprStr = "[]uint16{}"
			} else {
				exprStr = "[]uint16{" + numbers(i.tokens) + "}"
			}
			wv := g.fresh("w_" + i.name)
			g.linef("%s := %s", wv, exprStr)
			g.linef("_ = %s", wv)
			if i.copyName != "" && (i.kind == "say" || i.kind == "teach" || i.kind == "part" || i.kind == "clarify") {
				g.linef("if len(%s) == 0 { %s }", wv, g.failFatal(fmt.Sprintf("line %d: %s: empty utterance", i.num, i.name)))
			}
			switch i.kind {
			case "part":
				streams[i.who] = append(streams[i.who], wv)
				return nil
			case "cancel":
				delete(streams, i.who)
				return nil
			case "end":
				parts := append(streams[i.who], wv)
				delete(streams, i.who)
				g.needSlices = true
				av := g.fresh("asm_" + i.name)
				g.linef("%s := slices.Concat(%s)", av, strings.Join(parts, ", "))
				g.linef("_ = %s", av)
				wv = av
			}
			varVars[i.name] = wv
			if route == "" {
				g.linef("last = %s", wv)
			}
		case "if":
			if i.threshold != "" {
				return i.err("Go libraries cannot read persistent memory")
			}
			var okVar string
			if i.cond != nil {
				okVar = g.emitCond(i.cond, lookup)
			} else {
				okVar = g.fresh("ok")
				g.needSlices = true
				cmp := fmt.Sprintf("slices.Equal(%s, %s)", lookup(i.left), lookup(i.right))
				if i.test == "!=" {
					cmp = "!" + cmp
				}
				g.linef("%s := %s", okVar, cmp)
			}
			scopeStack = append(scopeStack, maps.Clone(varVars))
			loopStack = append(loopStack, false)
			breakStack = append(breakStack, g.catchBreakVar)
			g.linef("if %s {", okVar)
		case "expect":
			g.emitExpect(i.line, i.cond, i.left, i.test, i.right, i.reason, i.expectText, lookup)
		case "fail":
			g.emitFailStmt(i, lookup)
		case "ruling":
			g.emitRuling(i, lookup)
		case "recourse_ladder":
			g.emitRecourseLadder(i, lookup)
		case "recourse_tail":
			return g.emitRecourseTail(i, &varVars, emitSeq)
		case "bind":
			g.emitBind(i, varVars, lookup)
		case "match_bind":
			g.emitMatchBind(i, &varVars, lookup)
		case "match_stmt":
			return g.emitMatchStmt(i, &varVars, lookup, loopStack, emitOne, emitSeq)
		case "encore":
			return g.emitEncore(i, &varVars, loopStack, emitSeq)
		case "repeat":
			scopeStack = append(scopeStack, maps.Clone(varVars))
			loopStack = append(loopStack, true)
			breakStack = append(breakStack, g.catchBreakVar)
			g.catchBreakVar = ""
			g.linef("for range %d {", i.count)
		case "break":
			g.linef("%s", g.breakStmt())
		case "else":
			varVars = maps.Clone(scopeStack[len(scopeStack)-1])
			g.linef("} else {")
		case "end":
			varVars = scopeStack[len(scopeStack)-1]
			scopeStack = scopeStack[:len(scopeStack)-1]
			loopStack = loopStack[:len(loopStack)-1]
			g.catchBreakVar = breakStack[len(breakStack)-1]
			breakStack = breakStack[:len(breakStack)-1]
			g.linef("}")
		case "serve":
			if i.cond != nil {
				uc := g.traceTest(i.num, g.emitCond(i.cond, lookup))
				g.linef("if !%s {", uc)
			}
			rvar := routes[i.name]
			if !direct {
				g.linef("if %s != \"\" { %s }", rvar, g.fail(fmt.Sprintf("line %d: duplicate route %s", i.num, i.name)))
			}
			wv := lookup(i.copyName)
			if i.expr != nil && i.expr.vkind == kindBool {
				g.needDecBool = true
				bv, ev := g.fresh("rb"), g.fresh("re")
				g.linef("%s, %s := %s(%s)", bv, ev, g.h("decodeBool"), wv)
				g.linef("if %s != nil { %s }", ev, g.fail(fmt.Sprintf("line %d: expected boolean at %s", i.num, i.name)))
				if direct {
					g.linef("return %s, nil", bv)
				} else {
					g.linef("if %s { %s = \"true\" } else { %s = \"false\" }", bv, rvar, rvar)
				}
			} else {
				g.needDecText = true
				g.linef("if len(%s) == 0 { %s }", wv, g.fail(fmt.Sprintf("line %d: serve requires nonempty payload at %s", i.num, i.name)))
				tv, ev := g.fresh("rt"), g.fresh("re")
				g.linef("%s, %s := %s(%s)", tv, ev, g.h("decodeText"), wv)
				g.linef("if %s != nil { %s }", ev, g.fail(fmt.Sprintf("line %d: expected printable ASCII at %s", i.num, i.name)))
				if direct {
					g.linef("return %s, nil", tv)
				} else {
					g.linef("%s = %s", rvar, tv)
				}
			}
			if i.cond != nil {
				g.linef("}")
			}
		default:
			return i.err("Go libraries require stateless streams, unsupported operation %q", i.op)
		}
		return nil
	}

	if err := emitSeq(ir); err != nil {
		return err
	}

	if route == "" {
		g.needSlices = true
		g.linef("result := %s{Last: slices.Clone(last), Routes: make(map[string]string)}", resultType)
		if hasRuling {
			g.linef("result.Ruling, result.Value, result.Reason = fariRuling, fariRulingVal, fariRulingReason")
		}
		if hasRecourse {
			g.linef("result.Recourse = fariRecourse")
		}
		for _, path := range paths {
			rvar := routes[path]
			if field, ok := fieldByPath[path]; ok {
				if boolRoutes[path] {
					g.linef("if %s != \"\" { result.Routes[%q] = %s; result.%s = %s == \"true\" }", rvar, path, rvar, field, rvar)
				} else {
					g.linef("if %s != \"\" { result.Routes[%q] = %s; result.%s = %s }", rvar, path, rvar, field, rvar)
				}
			} else {
				g.linef("if %s != \"\" { result.Routes[%q] = %s }", rvar, path, rvar)
			}
		}
		g.linef("return result, nil")
	} else if !direct {
		rvar := routes[route]
		g.linef("if %s == \"\" { %s }", rvar, g.fail("missing route "+route))
		if boolRoutes[route] {
			g.linef("return %s == \"true\", nil", rvar)
		} else {
			g.linef("return %s, nil", rvar)
		}
	}
	g.linef("}")
	return nil
}
