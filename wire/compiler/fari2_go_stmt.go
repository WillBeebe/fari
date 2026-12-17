// Fari 2 Go statement lowering, stmtCtx scoping, goto recourse frames, encore, rulings, and expect.

package compiler

import (
	"bytes"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/limits"
)

func (g *tier1Go) emitRuling(i *instruction, lookup func(string) string, constVals map[string]*expr) {
	if i.cond != nil {
		fc, known, val := g.foldCond(i.cond, constVals, lookup)
		if known {
			if val {
				return
			}
			i = &instruction{line: i.line, op: i.op, kind: i.kind, expr: i.expr, reason: i.reason}
		} else {
			uc := g.traceTest(i.num, g.emitCondExpr(fc, lookup))
			g.openIf(negateBoolExpr(uc))
			defer g.close()
		}
	}
	g.open("if ", g.rulingVar, ` != ""`)
	g.emitFailMsg("duplicate ruling")
	g.close()
	var vv string
	if i.expr != nil && i.expr.vkind == kindBool {
		fe := g.foldExpr(i.expr, constVals)
		if fe.kind == exprLit && fe.isBool {
			if g.rulingBool {
				vv = strconv.FormatBool(fe.boolVal)
			} else {
				vv = strconv.Quote(strconv.FormatBool(fe.boolVal))
			}
		} else {
			bv := g.emitExprBool(fe, lookup)
			if g.rulingBool {
				vv = bv
			} else {
				tv := g.fresh("rt")
				g.ln(tv, ` := "false"`)
				g.open("if ", bv)
				g.ln(tv, ` = "true"`)
				g.close()
				vv = tv
			}
		}
	} else if i.expr == nil && g.rulingBool {
		vv = "false"
	} else {
		fe := g.foldExpr(i.expr, constVals)
		vv = g.emitDecodeTextExpr(fe, limits.V1.StreamSymbols, "ruling value", lookup)
	}
	rv := g.emitDecodeTextExpr(g.foldExpr(i.reason, constVals), 0, "ruling reason", lookup)
	g.ln(g.rulingVar, ", ", g.rulingValVar, ", ", g.rulingReasonVar, " = ", strconv.Quote(i.kind), ", ", vv, ", ", rv)
}

func (g *tier1Go) emitRecourseLadder(i *instruction, lookup func(string) string, constVals map[string]*expr, preCap int) {
	if i.cond != nil {
		fc, known, val := g.foldCond(i.cond, constVals, lookup)
		if known {
			if val {
				return
			}
		} else {
			uc := g.traceTest(i.num, g.emitCondExpr(fc, lookup))
			g.openIf(negateBoolExpr(uc))
			defer g.close()
		}
	}
	vals := make([]string, len(i.matchCols))
	for k, item := range i.matchCols {
		fi := g.foldExpr(item, constVals)
		if fi.kind == exprLit && fi.isStr {
			if fi.strVal == "" {
				g.emitFailMsg("empty item in recourse ladder")
				return
			}
			vals[k] = strconv.Quote(fi.strVal)
			continue
		}
		tv := g.emitDecodeTextExpr(fi, 0, "recourse item", lookup)
		g.open("if ", tv, ` == ""`)
		g.emitFailMsg("empty item in recourse ladder")
		g.close()
		vals[k] = tv
	}
	if preCap > len(vals) {
		g.open("if ", g.recourseVar, " == nil")
		g.ln(g.recourseVar, " = make([]string, 0, ", strconv.Itoa(preCap), ")")
		g.close()
	}
	g.ln(g.recourseVar, " = append(", g.recourseVar, ", ", strings.Join(vals, ", "), ")")
}

func (g *tier1Go) emitCatchGoto(guarded func() error) (cm, caught, label string, used bool, err error) {
	cf := &catchFrame{
		errVar:    g.fresh("rcm"),
		caughtVar: g.fresh("rcok"),
		label:     g.fresh("catch"),
	}
	savedBuf := g.Buffer
	g.Buffer = bytes.Buffer{}
	g.indent++
	g.catchStack = append(g.catchStack, cf)
	err = guarded()
	g.catchStack = g.catchStack[:len(g.catchStack)-1]
	g.indent--
	body := g.Bytes()
	g.Buffer = savedBuf
	if err != nil {
		return "", "", "", false, err
	}
	if !cf.used {
		// Unindent body by 1 tab since no { ... } wrapper will be emitted unless needed.
		g.writeShifted(body, -1)
		return "", "", "", false, nil
	}
	g.ln("var ", cf.errVar, " string")
	g.ln(cf.caughtVar, " := false")
	g.open()
	g.Write(body)
	g.close()
	writeGoIndent(&g.Buffer, max(0, g.indent-1))
	g.WriteString(cf.label)
	g.WriteString(":\n")
	return cf.errVar, cf.caughtVar, cf.label, true, nil
}

func (g *tier1Go) writeShifted(body []byte, delta int) {
	rem := body
	for len(rem) > 0 {
		nl := bytes.IndexByte(rem, '\n')
		var lineBytes []byte
		if nl >= 0 {
			lineBytes = rem[:nl+1]
			rem = rem[nl+1:]
		} else {
			lineBytes = rem
			rem = nil
		}
		if delta < 0 && len(lineBytes) > 0 && lineBytes[0] == '\t' {
			g.Write(lineBytes[1:])
		} else if delta > 0 && len(lineBytes) > 0 && lineBytes[0] != '\n' {
			g.WriteByte('\t')
			g.Write(lineBytes)
		} else {
			g.Write(lineBytes)
		}
	}
}

func (g *tier1Go) emitBindErrVar(errVar, cm string, varVars map[string]string) {
	if errVar == "" {
		g.ln("_ = ", cm)
		return
	}
	ev := g.fresh("l_" + errVar)
	g.ln(ev, " := ", cm)
	g.ln("_ = ", ev)
	g.varReps[ev] = repString
	varVars[errVar] = ev
}

// emitFail emits a runtime failure from a Fari 2 fail message expression.
func (g *tier1Go) emitFail(msg *expr, lookup func(string) string) {
	if msg.kind == exprLit && msg.isStr {
		g.emitFailMsg(msg.strVal)
		return
	}
	v := g.emitVal(msg, lookup)
	if v.rep == repString {
		g.emitFailStrExpr(v.code)
		return
	}
	g.needDecText = true
	tv, ev := g.fresh("fm"), g.fresh("fe")
	g.open("if ", tv, ", ", ev, " := ", g.h("decodeText"), "(", g.boxVal(v), "); ", ev, " != nil")
	g.emitFailMsg("invalid failure message")
	g.elseOpen()
	g.emitFailStrExpr(tv)
	g.close()
}

// emitExpect emits an expect check with optional "because" reason expression.
func (g *tier1Go) emitExpect(l line, cd *cond, legacyLeft, legacyOp, legacyRight string, reason *expr, expectText string, lookup func(string) string) {
	g.emitExpectConst(l, cd, legacyLeft, legacyOp, legacyRight, reason, expectText, nil, lookup)
}

func (g *tier1Go) emitExpectConst(l line, cd *cond, legacyLeft, legacyOp, legacyRight string, reason *expr, expectText string, constVals map[string]*expr, lookup func(string) string) {
	var condExpr string
	if cd != nil {
		var known, val bool
		cd, known, val = g.foldCond(cd, constVals, lookup)
		if known {
			if val {
				return
			}
			condExpr = "false"
		} else {
			condExpr = g.emitCondExpr(cd, lookup)
		}
	} else {
		var cvL, cvR *expr
		if constVals != nil {
			cvL, cvR = constVals[legacyLeft], constVals[legacyRight]
		}
		if g.tracePkg == "" && cvL != nil && cvR != nil {
			if k, v := evalLitCmp(legacyOp, cvL, cvR); k {
				if v {
					return
				}
				condExpr = "false"
			}
		}
		if condExpr == "" {
			condExpr = g.emitCmpExprs(legacyOp, lookup(legacyLeft), cvL, lookup(legacyRight), cvR, lookup)
		}
	}
	base := "line " + strconv.Itoa(l.num) + ": "
	if expectText != "" {
		base += expectText + " failed"
	} else {
		base += l.text + " failed"
	}
	emitFailure := func() {
		fr := g.foldExpr(reason, constVals)
		if fr == nil {
			g.emitFailMsg(base)
			return
		}
		if fr.kind == exprLit && fr.isStr {
			g.emitFailMsg(base + ": " + fr.strVal)
			return
		}
		v := g.emitVal(fr, lookup)
		if v.rep == repString {
			g.emitFailStrExpr(strconv.Quote(base+": ") + " + " + v.code)
			return
		}
		g.needDecText = true
		tv, ev := g.fresh("rm"), g.fresh("re")
		g.open("if ", tv, ", ", ev, " := ", g.h("decodeText"), "(", g.boxVal(v), "); ", ev, " != nil")
		g.emitFailMsg(base + ": invalid failure message")
		g.elseOpen()
		g.emitFailStrExpr(strconv.Quote(base+": ") + " + " + tv)
		g.close()
	}
	condExpr = g.traceTest(l.num, condExpr)
	if condExpr == "false" {
		emitFailure()
		return
	}
	g.openIf(negateBoolExpr(condExpr))
	emitFailure()
	g.close()
}

func (g *tier1Go) emitTier2ResultVars(hasRuling, hasRecourse bool) {
	if hasRuling {
		g.rulingVar, g.rulingValVar, g.rulingReasonVar = "fariRuling", "fariRulingVal", "fariRulingReason"
		if g.rulingBool {
			g.ln("var fariRuling, fariRulingReason string")
			g.ln("var fariRulingVal bool")
		} else {
			g.ln("var fariRuling, fariRulingVal, fariRulingReason string")
		}
	}
	if hasRecourse {
		g.recourseVar = "fariRecourse"
		g.ln("var fariRecourse []string")
	}
}

func (g *tier1Go) emitFailStmt(i *instruction, lookup func(string) string, constVals map[string]*expr) {
	if i.cond != nil {
		fc, known, val := g.foldCond(i.cond, constVals, lookup)
		if known {
			if val {
				return
			}
			g.emitFail(g.foldExpr(i.expr, constVals), lookup)
			return
		}
		uc := g.traceTest(i.num, g.emitCondExpr(fc, lookup))
		g.openIf(negateBoolExpr(uc))
		g.emitFail(g.foldExpr(i.expr, constVals), lookup)
		g.close()
		return
	}
	g.emitFail(g.foldExpr(i.expr, constVals), lookup)
}

func (g *tier1Go) emitBind(i *instruction, varVars map[string]string, constVals map[string]*expr, lookup func(string) string) {
	fe := g.foldExpr(i.expr, constVals)
	if i.reason != nil {
		fr := g.foldExpr(i.reason, constVals)
		eRep := g.inferExprRep(fe, lookup, constVals)
		rRep := g.inferExprRep(fr, lookup, constVals)
		rep := repSlice
		if eRep == rRep && eRep != repSlice {
			rep = eRep
		}
		vn := g.fresh("l_" + i.name)
		delete(constVals, i.name)
		g.varReps[vn] = rep
		varVars[i.name] = vn
		g.ln("var ", vn, " ", goTypeStr(rep))
		cm, ok, _, used, _ := g.emitCatchGoto(func() error {
			ev := g.emitValAs(fe, rep, lookup)
			g.ln(vn, " = ", ev)
			return nil
		})
		if used {
			if cm != "" {
				g.ln("_ = ", cm)
			}
			g.open("if ", ok)
			fv := g.emitValAs(fr, rep, lookup)
			g.ln(vn, " = ", fv)
			g.close()
		}
		g.ln("_ = ", vn)
		return
	}
	if fe.kind == exprLit {
		constVals[i.name] = fe
		return
	}
	delete(constVals, i.name)
	ev := g.emitVal(fe, lookup)
	vn := g.fresh("l_" + i.name)
	g.varReps[vn] = ev.rep
	varVars[i.name] = vn
	g.ln(vn, " := ", ev.code)
	g.ln("_ = ", vn)
}

func (g *tier1Go) emitRecourseTail(i *instruction, varVars *map[string]string, constVals map[string]*expr, emitSeq func([]*instruction) error) error {
	entryVars := maps.Clone(*varVars)
	entryConst := maps.Clone(constVals)
	cm, ok, _, used, err := g.emitCatchGoto(func() error {
		return emitSeq(i.matchRows[0].body)
	})
	if err != nil {
		return err
	}
	if used {
		rec := i.matchRows[1]
		g.open("if ", ok)
		*varVars = maps.Clone(entryVars)
		clear(constVals)
		maps.Copy(constVals, entryConst)
		g.emitBindErrVar(rec.errVar, cm, *varVars)
		if rec.errVar != "" {
			delete(constVals, rec.errVar)
		}
		if err := emitSeq(rec.body); err != nil {
			return err
		}
		g.close()
	}
	*varVars = entryVars
	clear(constVals)
	maps.Copy(constVals, entryConst)
	return nil
}

func (g *tier1Go) emitEncore(i *instruction, varVars *map[string]string, constVals map[string]*expr, loopStack []bool, emitSeq func([]*instruction) error) error {
	rows, rec := splitMatchRecourse(i.matchRows)
	attemptBody := rows[0].body
	canBreak := hasActiveLoop(loopStack) || g.catchBreakVar != ""
	bodyTerm := goTerminatesConst(attemptBody, true, g, constVals)
	saved := maps.Clone(*varVars)
	savedConst := maps.Clone(constVals)

	var encoreBroke string
	prevBreak, prevBreakUsed := g.catchBreakVar, g.catchBreakUsed
	if canBreak {
		encoreBroke = g.fresh("eb")
		g.catchBreakVar = encoreBroke
		g.catchBreakUsed = false
	}

	cf := &catchFrame{
		errVar:    g.fresh("rcm"),
		caughtVar: g.fresh("rcok"),
		label:     g.fresh("catch"),
	}
	savedBuf := g.Buffer
	g.Buffer = bytes.Buffer{}
	g.indent++
	g.catchStack = append(g.catchStack, cf)
	*varVars = maps.Clone(saved)
	clear(constVals)
	maps.Copy(constVals, savedConst)
	err := emitSeq(attemptBody)
	g.catchStack = g.catchStack[:len(g.catchStack)-1]
	g.indent--
	body := g.Bytes()
	g.Buffer = savedBuf
	brokeUsed := canBreak && g.catchBreakUsed
	g.catchBreakVar = prevBreak
	g.catchBreakUsed = prevBreakUsed
	*varVars = saved
	clear(constVals)
	maps.Copy(constVals, savedConst)
	if err != nil {
		return err
	}

	if brokeUsed {
		g.ln(encoreBroke, " := false")
	}
	if !cf.used {
		if g.tracePkg != "" {
			g.ln(g.tracePkg, ".TraceLoop(", strconv.Itoa(i.num), ", 1)")
		}
		if brokeUsed {
			g.open("for range 1")
			g.Write(body)
			g.close()
			g.open("if ", encoreBroke)
			g.emitBreak()
			g.close()
		} else {
			g.writeShifted(body, -1)
		}
		return nil
	}

	lastErr := g.fresh("el")
	failed := g.fresh("ef")
	attempt := g.fresh("ea")
	needLastErr := rec == nil || rec.errVar != ""
	if needLastErr {
		g.ln("var ", lastErr, " string")
	}
	g.ln(failed, " := false")
	g.open("for ", attempt, " := 0; ", attempt, " < ", strconv.Itoa(i.count+1), "; ", attempt, "++")
	if g.tracePkg != "" {
		g.ln(g.tracePkg, ".TraceLoop(", strconv.Itoa(i.num), ", ", attempt, "+1)")
	}
	g.ln("var ", cf.errVar, " string")
	g.ln(cf.caughtVar, " := false")
	g.open()
	g.writeShifted(body, 1)
	g.close()
	writeGoIndent(&g.Buffer, max(0, g.indent-1))
	g.WriteString(cf.label)
	g.WriteString(":\n")
	g.open("if !", cf.caughtVar)
	g.ln(failed, " = false")
	g.ln("break")
	g.close()
	if needLastErr {
		g.ln(lastErr, " = ", cf.errVar)
	} else {
		g.ln("_ = ", cf.errVar)
	}
	g.ln(failed, " = true")
	if bodyTerm {
		// bodyTerm ensures normal fallthrough inside the attempt block cannot reach past catch;
		// the catch_N label above keeps the post-label retry assignment reachable for go vet.
		_ = bodyTerm
	}
	g.close()
	if brokeUsed {
		g.open("if ", encoreBroke)
		g.emitBreak()
		g.close()
	}
	g.open("if ", failed)
	if rec != nil {
		*varVars = maps.Clone(saved)
		clear(constVals)
		maps.Copy(constVals, savedConst)
		if rec.errVar != "" {
			g.emitBindErrVar(rec.errVar, lastErr, *varVars)
			delete(constVals, rec.errVar)
		}
		if err := emitSeq(rec.body); err != nil {
			return err
		}
		*varVars = saved
		clear(constVals)
		maps.Copy(constVals, savedConst)
	} else {
		if !needLastErr {
			lastErr = `""`
		}
		g.emitFailStrExpr(lastErr)
	}
	g.close()
	return nil
}

// ---------- Shared Statement Walker ----------

type ifFoldKind uint8

const (
	ifLive ifFoldKind = iota
	ifTakeThen
	ifTakeElse
	ifTakeElseActive
)

type stmtCtx struct {
	g          *tier1Go
	varVars    map[string]string
	constVals  map[string]*expr
	scopeStack []map[string]string
	constStack []map[string]*expr
	loopStack  []bool
	breakStack []string
	foldStack  []ifFoldKind
	wrapStack  []bool
	skipDepth  int
	inExec     bool
	emitExtra  func(i *instruction, ir []*instruction, idx int) (handled bool, err error)
	emitSeqFn  func([]*instruction) error
}

func (sc *stmtCtx) pushScope(inLoop bool, fk ifFoldKind, wrapped bool) {
	sc.scopeStack = append(sc.scopeStack, maps.Clone(sc.varVars))
	sc.constStack = append(sc.constStack, maps.Clone(sc.constVals))
	sc.loopStack = append(sc.loopStack, inLoop)
	sc.breakStack = append(sc.breakStack, sc.g.catchBreakVar)
	sc.foldStack = append(sc.foldStack, fk)
	sc.wrapStack = append(sc.wrapStack, wrapped)
}

func (sc *stmtCtx) popScope() (ifFoldKind, bool) {
	n := len(sc.foldStack) - 1
	fk := sc.foldStack[n]
	wrapped := sc.wrapStack[n]
	sc.foldStack = sc.foldStack[:n]
	sc.wrapStack = sc.wrapStack[:n]
	sc.varVars = sc.scopeStack[n]
	sc.scopeStack = sc.scopeStack[:n]
	clear(sc.constVals)
	maps.Copy(sc.constVals, sc.constStack[n])
	sc.constStack = sc.constStack[:n]
	sc.loopStack = sc.loopStack[:n]
	sc.g.catchBreakVar = sc.breakStack[n]
	sc.breakStack = sc.breakStack[:n]
	return fk, wrapped
}

func branchContainsSend(ir []*instruction) bool {
	depth := 1
	for _, ins := range ir {
		switch ins.op {
		case "if", "repeat", "recent":
			depth++
		case "else":
			if depth == 1 {
				return false
			}
		case "end":
			depth--
			if depth == 0 {
				return false
			}
		case "send":
			if ins.used {
				return true
			}
		}
	}
	return false
}

func (sc *stmtCtx) lookup(name string) string {
	return sc.varVars[name]
}

func (sc *stmtCtx) emitSeq(ir []*instruction) error {
	if sc.emitSeqFn != nil {
		return sc.emitSeqFn(ir)
	}
	for idx := 0; idx < len(ir); idx++ {
		if err := sc.emitOne(ir[idx], ir, idx); err != nil {
			return err
		}
	}
	return nil
}

func (sc *stmtCtx) emitOne(i *instruction, ir []*instruction, idx int) error {
	if sc.skipDepth > 0 {
		switch i.op {
		case "if", "repeat", "recent":
			sc.skipDepth++
		case "else":
			if sc.skipDepth == 1 && len(sc.foldStack) > 0 && sc.foldStack[len(sc.foldStack)-1] == ifTakeElse {
				top := len(sc.foldStack) - 1
				sc.skipDepth = 0
				sc.foldStack[top] = ifTakeElseActive
				sc.varVars = maps.Clone(sc.scopeStack[top])
				clear(sc.constVals)
				maps.Copy(sc.constVals, sc.constStack[top])
				needWrap := sc.inExec && ir != nil && branchContainsSend(ir[idx+1:])
				sc.wrapStack[top] = needWrap
				if needWrap {
					sc.g.open()
				}
			}
		case "end":
			if sc.skipDepth > 1 {
				sc.skipDepth--
				return nil
			}
			sc.skipDepth = 0
			fk, wrapped := sc.popScope()
			if (fk == ifTakeThen || fk == ifTakeElseActive) && wrapped {
				sc.g.close()
			}
		}
		return nil
	}

	if plainStep(i) {
		sc.g.traceStep(i.num)
	}
	if sc.emitExtra != nil {
		handled, err := sc.emitExtra(i, ir, idx)
		if err != nil {
			return err
		}
		if handled {
			return nil
		}
	}

	switch i.op {
	case "rest", "refrain":
		return nil
	case "return":
		return sc.emitExtraReturn(i)
	case "if":
		if i.threshold == "" && i.cond != nil {
			fc, known, val := sc.g.foldCond(i.cond, sc.constVals, sc.lookup)
			if known {
				if val {
					needWrap := sc.inExec && ir != nil && branchContainsSend(ir[idx+1:])
					sc.pushScope(false, ifTakeThen, needWrap)
					if needWrap {
						sc.g.open()
					}
				} else {
					sc.pushScope(false, ifTakeElse, false)
					sc.skipDepth = 1
				}
				return nil
			}
			okExpr := sc.g.emitCondExpr(fc, sc.lookup)
			sc.pushScope(false, ifLive, false)
			sc.g.openIf(sc.g.traceTest(i.num, okExpr))
			return nil
		}
		if i.threshold == "" {
			var cmpExpr string
			lc, rc := sc.lookup(i.left), sc.lookup(i.right)
			if sc.g.tracePkg == "" {
				if cvL := sc.constVals[i.left]; cvL != nil {
					if cvR := sc.constVals[i.right]; cvR != nil {
						if k, v := evalLitCmp(i.test, cvL, cvR); k {
							if v {
								needWrap := sc.inExec && ir != nil && branchContainsSend(ir[idx+1:])
								sc.pushScope(false, ifTakeThen, needWrap)
								if needWrap {
									sc.g.open()
								}
							} else {
								sc.pushScope(false, ifTakeElse, false)
								sc.skipDepth = 1
							}
							return nil
						}
					}
				}
			}
			if sc.inExec {
				lv := sc.g.boxVal(goVal{lc, sc.g.varRep(lc)})
				rv := sc.g.boxVal(goVal{rc, sc.g.varRep(rc)})
				if cvL := sc.constVals[i.left]; cvL != nil {
					lv = sc.g.exprSliceLiteral(cvL, sc.lookup)
				}
				if cvR := sc.constVals[i.right]; cvR != nil {
					rv = sc.g.exprSliceLiteral(cvR, sc.lookup)
				}
				cmpExpr = "stage.Equal(" + lv + ", " + rv + ")"
				if i.test == "!=" {
					cmpExpr = "!" + cmpExpr
				}
			} else {
				cmpExpr = sc.g.emitLegacyCmp(i.test, lc, rc)
			}
			sc.pushScope(false, ifLive, false)
			sc.g.openIf(sc.g.traceTest(i.num, cmpExpr))
			return nil
		}
		// Exec-mode Recalls handled in emitExtra.
		return nil
	case "expect":
		sc.g.emitExpectConst(i.line, i.cond, i.left, i.test, i.right, i.reason, i.expectText, sc.constVals, sc.lookup)
	case "fail":
		sc.g.emitFailStmt(i, sc.lookup, sc.constVals)
	case "ruling":
		sc.g.emitRuling(i, sc.lookup, sc.constVals)
	case "recourse_ladder":
		sc.g.emitRecourseLadder(i, sc.lookup, sc.constVals, sc.recourseRunCap(ir, idx))
	case "recourse_tail":
		return sc.g.emitRecourseTail(i, &sc.varVars, sc.constVals, sc.emitSeq)
	case "bind":
		sc.g.emitBind(i, sc.varVars, sc.constVals, sc.lookup)
	case "match_bind":
		sc.g.emitMatchBind(i, &sc.varVars, sc.constVals, sc.lookup)
	case "match_stmt":
		return sc.g.emitMatchStmt(i, &sc.varVars, sc.constVals, sc.lookup, func(sub *instruction) error {
			return sc.emitOne(sub, nil, 0)
		}, sc.emitSeq)
	case "encore":
		return sc.g.emitEncore(i, &sc.varVars, sc.constVals, sc.loopStack, sc.emitSeq)
	case "repeat":
		sc.pushScope(true, ifLive, false)
		sc.g.catchBreakVar = ""
		emitRepeat(&sc.g.Buffer, sc.g.indent, i, sc.g.tracePkg != "")
		sc.g.indent++
	case "break":
		sc.g.emitBreak()
	case "else":
		top := len(sc.foldStack) - 1
		fk := sc.foldStack[top]
		if fk == ifTakeThen {
			if sc.wrapStack[top] {
				sc.g.close()
				sc.wrapStack[top] = false
			}
			sc.skipDepth = 1
			return nil
		}
		sc.varVars = maps.Clone(sc.scopeStack[top])
		clear(sc.constVals)
		maps.Copy(sc.constVals, sc.constStack[top])
		sc.g.elseOpen()
	case "end":
		fk, wrapped := sc.popScope()
		if fk == ifLive || ((fk == ifTakeThen || fk == ifTakeElseActive) && wrapped) {
			sc.g.close()
		}
	default:
		return i.err("unsupported operation %q", i.op)
	}
	return nil
}

func (sc *stmtCtx) recourseRunCap(ir []*instruction, idx int) int {
	if idx < 0 || idx >= len(ir) {
		return 0
	}
	for k := idx - 1; k >= 0 && ir[k].op == "recourse_ladder"; k-- {
		prev := ir[k]
		if len(prev.matchCols) == 0 {
			continue
		}
		if prev.cond == nil {
			return 0
		}
		if _, known, val := sc.g.foldCond(prev.cond, sc.constVals, sc.lookup); known && !val {
			return 0
		}
	}
	total := 0
	for k := idx; k < len(ir) && ir[k].op == "recourse_ladder"; k++ {
		cur := ir[k]
		if cur.cond != nil {
			if _, known, val := sc.g.foldCond(cur.cond, sc.constVals, sc.lookup); known && val {
				continue
			}
		}
		total += len(cur.matchCols)
	}
	return total
}

func (sc *stmtCtx) emitExtraReturn(i *instruction) error {
	return i.err("return outside refrain")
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

func hasActiveLoop(loopStack []bool) bool {
	for _, b := range loopStack {
		if b {
			return true
		}
	}
	return false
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
