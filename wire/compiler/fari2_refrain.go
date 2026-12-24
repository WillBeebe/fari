// Fari 2 refrain parsing, purity, termination, self-call work bounds, and polymorphic kind checking.

package compiler

import (
	"maps"
	"math/bits"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/refrainpolicy"
	"github.com/WillBeebe/fari/wire/compiler/internal/syntaxpolicy"
	"github.com/WillBeebe/fari/wire/grammar"
)

const maxRefrainParams = 16

func (c *compiler) parseRefrain(l line, toks []tok) error {
	if len(toks) < 4 || toks[1].kind != tokWord || toks[2].kind != tokOp || toks[2].text != "(" {
		return l.err("expected refrain NAME(params) [depth N]")
	}
	name := toks[1].text
	if err := c.checkBindName(l, name); err != nil {
		return err
	}
	idx := 3
	var params []string
	if !(idx < len(toks) && toks[idx].kind == tokOp && toks[idx].text == ")") {
		for {
			if idx >= len(toks) || toks[idx].kind != tokWord {
				return l.err("expected parameter name in refrain %q", name)
			}
			params = append(params, toks[idx].text)
			if len(params) > maxRefrainParams {
				return l.err("refrain %q may declare at most %d parameters", name, maxRefrainParams)
			}
			idx++
			if idx < len(toks) && toks[idx].kind == tokOp && toks[idx].text == "," {
				idx++
				continue
			}
			if idx < len(toks) && toks[idx].kind == tokOp && toks[idx].text == ")" {
				break
			}
			return l.err("expected ',' or ')' in refrain %q parameter list", name)
		}
	}
	idx++ // consume ')'
	depth, hasDepth := 1, false
	if idx < len(toks) {
		if idx+2 != len(toks) || toks[idx].kind != tokWord || toks[idx].text != "depth" || toks[idx+1].kind != tokNum {
			return l.err("expected 'depth N' (1 to %d) in refrain %q", c.lim.LoopCount, name)
		}
		n, err := bound(l, toks[idx+1].text, c.lim.LoopCount)
		if err != nil {
			return err
		}
		depth, hasDepth = n, true
	}

	priorRefrains := c.visibleRefrains()
	d := &refrainDecl{
		line:      l,
		name:      name,
		params:    params,
		depth:     depth,
		kindCache: make(map[uint64]valKind),
	}

	savedNames, savedIR, savedPaths := c.names, c.ir, c.paths
	savedBranches, savedSends, savedParts := c.branches, c.sends, c.parts
	savedWork, savedOutside := c.work, c.outside
	savedHasDecision, savedBlockDepth, savedLoopDepth := c.hasDecision, c.blockDepth, c.loopDepth
	defer func() {
		c.names, c.ir, c.paths = savedNames, savedIR, savedPaths
		c.branches, c.sends, c.parts = savedBranches, savedSends, savedParts
		c.work, c.outside = savedWork, savedOutside
		c.hasDecision, c.blockDepth, c.loopDepth = savedHasDecision, savedBlockDepth, savedLoopDepth
	}()

	sc := &blockScope{refrains: priorRefrains, current: d, hdrLine: l}
	c.names = make(map[string]value, max(4, len(params)))
	c.ir = []*instruction{newScopeGuard("_refrain_guard", sc)}
	for _, pn := range params {
		if err := c.checkBindName(l, pn); err != nil {
			return err
		}
		c.names[pn] = value{count: c.lim.InputSymbols, vkind: kindUntagged}
	}
	if len(c.names) > 0 {
		sc.entryNames = maps.Clone(c.names)
	}
	c.paths = make([]grammar.Checker, 1, 2)
	c.paths[0] = grammar.NewCheckerV1()
	c.branches, c.sends, c.work = 0, 0, 0
	c.parts = nil
	c.outside = nil
	c.hasDecision, c.blockDepth, c.loopDepth = false, 0, 0

	if err := c.block(); err != nil {
		return err
	}
	if len(c.lines) == 0 {
		return l.err("missing end for refrain %q", name)
	}
	if c.lines[0].text != "end" {
		return c.lines[0].err("unexpected %q in refrain %q", c.lines[0].text, name)
	}
	c.lines = c.lines[1:]
	body := append([]*instruction(nil), c.ir[1:]...)
	if len(body) == 0 {
		return l.err("empty refrain %q", name)
	}
	if err := checkRefrainPure(body); err != nil {
		return err
	}
	if sc.recRow != nil {
		if err := checkRefrainPure(sc.recRow.body); err != nil {
			return err
		}
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams inside refrain %q: %v", name, err)
	}
	sum, err := analyzeRefrainIR(body, uint64(depth), 0)
	if err != nil {
		return l.err("%v", err)
	}
	if !sum.Terminates {
		return l.err("refrain %q may exit without returning a value", name)
	}
	var recSum refrainpolicy.RefIrSummary
	if sc.recRow != nil {
		recSum, err = analyzeRefrainIR(sc.recRow.body, uint64(depth), 0)
		if err != nil {
			return sc.recRow.line.err("%v", err)
		}
		if !recSum.Terminates {
			return sc.recRow.line.err("refrain %q recourse block may exit without returning a value", name)
		}
	}

	k, kOver := sum.MaxCalls, sum.MaxOverflow
	if sc.recRow != nil {
		var cry uint64
		k, cry = bits.Add64(k, recSum.MaxCalls, 0)
		kOver = kOver || recSum.MaxOverflow || cry != 0
	}
	hasSelf := kOver || k > 0
	if hasSelf && !hasDepth {
		return l.err("recursive refrain %q requires depth N", name)
	}
	if !hasSelf && hasDepth {
		return l.err("depth is only valid on a recursive refrain")
	}
	if hasSelf && !sum.BaseCase {
		return l.err("recursive refrain %q has no base-case path", name)
	}
	d.recursive = hasSelf
	d.body = body
	d.recourse = sc.recRow

	extra, eOver := sum.ExtraCalls, sum.ExtraOverflow
	if sc.recRow != nil {
		var cry uint64
		extra, cry = bits.Add64(extra, recSum.ExtraCalls, 0)
		eOver = eOver || recSum.ExtraOverflow || cry != 0
	}
	bodyWork, bCry := bits.Add64(uint64(c.work), extra, 0)
	if kOver || eOver || bCry != 0 {
		return l.err("refrain %q expanded work exceeds %d instructions", name, c.lim.ExpandedWork)
	}
	totalWork, ok := computeRefrainTotalWork(bodyWork, k, uint64(depth))
	if !ok || totalWork > uint64(c.lim.ExpandedWork) {
		return l.err("refrain %q expanded work exceeds %d instructions", name, c.lim.ExpandedWork)
	}
	d.totalWork = int(totalWork)

	var initKindsBuf [maxRefrainParams]valKind
	if _, err := c.checkRefrainKinds(l, d, initKindsBuf[:len(params)]); err != nil {
		return err
	}
	savedIR = append(savedIR, &instruction{
		line:      l,
		op:        "refrain",
		name:      name,
		matchRows: []matchRow{{refrain: d}},
	})
	return nil
}

func rejectRefrainImpureHead(l line) error {
	head := l.text
	if i := strings.IndexAny(head, " \t"); i >= 0 {
		head = head[:i]
	}
	return checkRefrainOp(l, head, false, isWordHead(l.text, "if recalled"))
}

func checkRefrainOp(l line, op string, parsed, recalled bool) error {
	verdict, err := syntaxpolicy.CheckPurity(op, parsed, recalled)
	if err != nil && !parsed {
		// Identifiers and malformed source outside the keyword alphabet
		// still need the ordinary parser's diagnostics.
		return nil
	}
	switch verdict {
	case syntaxpolicy.PurityAllowed:
		return nil
	case syntaxpolicy.PurityActorOperation:
		return l.err("actor operation %q is not allowed inside a refrain", op)
	case syntaxpolicy.PurityRecall:
		return l.err("if recalled is not allowed inside a refrain")
	case syntaxpolicy.PurityFrameSend:
		return l.err("frame sends are not allowed inside a refrain")
	case syntaxpolicy.PurityServe:
		return l.err("serve is not allowed inside a refrain")
	case syntaxpolicy.PurityMemoryDeclaration:
		return l.err("memory declarations are not allowed inside a refrain")
	case syntaxpolicy.PurityRemember:
		return l.err("remember is not allowed inside a refrain")
	case syntaxpolicy.PurityRecent:
		return l.err("for ... in last is not allowed inside a refrain")
	case syntaxpolicy.PurityRuling:
		return l.err("rulings are not allowed inside a refrain")
	case syntaxpolicy.PurityLadder:
		return l.err("recourse ladders are not allowed inside a refrain")
	case syntaxpolicy.PurityDecisionBlock:
		return l.err("decision blocks are not allowed inside a refrain")
	case syntaxpolicy.PurityNestedRefrain:
		return l.err("nested refrain declarations are not allowed")
	default:
		return l.err("operation %q is not allowed inside a refrain", op)
	}
}

func checkRefrainPureInstr(ins *instruction) error {
	if err := checkRefrainOp(ins.line, ins.op, true, ins.threshold != ""); err != nil {
		return err
	}
	for idx := range ins.matchRows {
		row := &ins.matchRows[idx]
		if row.stmt != nil {
			if err := checkRefrainPureInstr(row.stmt); err != nil {
				return err
			}
		}
		if len(row.body) > 0 {
			if err := checkRefrainPure(row.body); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkRefrainPure(ir []*instruction) error {
	for _, ins := range ir {
		if err := checkRefrainPureInstr(ins); err != nil {
			return err
		}
	}
	return nil
}

func exprSelfCalls(e *expr) uint64 {
	if e == nil {
		return 0
	}
	var n uint64
	if e.kind == exprCall && e.isSelfCall {
		n = 1
	}
	n += exprSelfCalls(e.left) + exprSelfCalls(e.right)
	for _, a := range e.args {
		n += exprSelfCalls(a)
	}
	for _, s := range e.scores {
		n += exprSelfCalls(s)
	}
	return n + condSelfCalls(e.preferCond)
}

func condSelfCalls(cd *cond) uint64 {
	if cd == nil {
		return 0
	}
	return exprSelfCalls(cd.left) + exprSelfCalls(cd.right) +
		exprSelfCalls(cd.lo) + exprSelfCalls(cd.hi) +
		condSelfCalls(cd.a) + condSelfCalls(cd.b)
}

func rowCellsSelfCalls(row matchRow) uint64 {
	var n uint64
	for _, cell := range row.cells {
		n += exprSelfCalls(cell.right) + exprSelfCalls(cell.lo) + exprSelfCalls(cell.hi)
	}
	return n
}

type refIrEval struct {
	insts     []*instruction
	g         *tier1Go
	constVals map[string]*expr
	err       error
}

func (e *refIrEval) recordInst(ins *instruction) int32 {
	idx := int32(len(e.insts))
	e.insts = append(e.insts, ins)
	return idx
}

func (e *refIrEval) check(st refrainpolicy.RefNodeState, err error) refrainpolicy.RefNodeState {
	if e.err == nil && err != nil {
		e.err = err
	}
	return st
}

func (e *refIrEval) evalSimple(ins *instruction) refrainpolicy.RefNodeState {
	if e.err != nil {
		return refrainpolicy.RefNodeState{}
	}
	opCode := uint8(4)
	switch ins.op {
	case "return":
		opCode = 0
	case "fail":
		opCode = 1
	case "break":
		opCode = 2
	case "recent":
		opCode = 3
	}
	fk, fv := false, false
	if ins.op == "fail" && e.g != nil && ins.cond != nil {
		_, fk, fv = e.g.foldCond(ins.cond, e.constVals, nil)
	}
	return e.check(refrainpolicy.TryEvalRefSimple(e.recordInst(ins), refrainpolicy.RefIrNode{
		OpCode: opCode, HasCond: ins.cond != nil, CondFoldedKnown: fk, CondFoldedVal: fv,
		IsRuling:         ins.op == "ruling",
		RulingIsBool:     ins.op == "ruling" && ins.expr != nil && ins.expr.vkind == kindBool,
		RulingIsNonBool:  ins.op == "ruling" && ins.expr != nil && ins.expr.vkind != kindBool,
		IsRecourseTier2:  ins.op == "recourse_ladder",
		IsTier2Ctrl:      ins.op == "ruling" || ins.op == "recourse_ladder" || ins.op == "refrain" || (ins.op == "serve" && ins.cond != nil) || (ins.op == "bind" && ins.reason != nil),
		HasCompletedSend: ins.op == "send" && ins.kind != "part" && ins.kind != "cancel",
		CondCalls:        condSelfCalls(ins.cond), ValCalls: exprSelfCalls(ins.expr), ReasonCalls: exprSelfCalls(ins.reason),
	}))
}

func (e *refIrEval) evalMatch(ins *instruction, isStmt bool) refrainpolicy.RefNodeState {
	if e.err != nil {
		return refrainpolicy.RefNodeState{}
	}
	var colsCalls uint64
	for _, col := range ins.matchCols {
		colsCalls += exprSelfCalls(col)
	}
	rows, rec := splitMatchRecourse(ins.matchRows)
	acc, err := refrainpolicy.TryNewRefMatchAcc(rec != nil)
	if err != nil {
		e.err = err
		return refrainpolicy.RefNodeState{}
	}
	for idx := range rows {
		r := &rows[idx]
		var stState refrainpolicy.RefNodeState
		var ownCalls uint64
		if r.stmt != nil {
			stState = e.evalSimple(r.stmt)
			ownCalls = exprSelfCalls(r.stmt.expr) + exprSelfCalls(r.stmt.reason) + condSelfCalls(r.stmt.cond)
		}
		rn := refrainpolicy.RefIrNode{
			HasStmt: r.stmt != nil, HasFailExpr: r.failExpr != nil, OwnCalls: ownCalls,
			CellsCalls: rowCellsSelfCalls(*r), ValCalls: exprSelfCalls(r.valExpr), FailCalls: exprSelfCalls(r.failExpr),
		}
		rowState := e.check(refrainpolicy.TryEvalRefBranch(5, rn, stState, false, refrainpolicy.RefNodeState{}))
		if e.err != nil {
			return refrainpolicy.RefNodeState{}
		}
		if acc, err = refrainpolicy.TryStepRefMatch(acc, isStmt, rn, rowState); err != nil {
			e.err = err
			return refrainpolicy.RefNodeState{}
		}
	}
	var recNode refrainpolicy.RefIrNode
	var recState refrainpolicy.RefNodeState
	if rec != nil {
		var bodyState refrainpolicy.RefNodeState
		if len(rec.body) > 0 {
			bodyState = e.evalSeq(rec.body)
		}
		recNode = refrainpolicy.RefIrNode{
			IsRecourse: true, IsTier2Ctrl: rec.isRecourse, HasBody: len(rec.body) > 0,
			CellsCalls: rowCellsSelfCalls(*rec), ValCalls: exprSelfCalls(rec.valExpr), FailCalls: exprSelfCalls(rec.failExpr),
		}
		recState = e.check(refrainpolicy.TryEvalRefBranch(5, recNode, refrainpolicy.RefNodeState{}, len(rec.body) > 0, bodyState))
	}
	if e.err != nil {
		return refrainpolicy.RefNodeState{}
	}
	return e.check(refrainpolicy.TryFinishRefMatch(refrainpolicy.RefIrNode{ColsCalls: colsCalls}, isStmt, acc, rec != nil, recNode, recState))
}

func (e *refIrEval) evalSeq(ir []*instruction) refrainpolicy.RefNodeState {
	if e.err != nil {
		return refrainpolicy.RefNodeState{}
	}
	acc, err := refrainpolicy.TryNewRefSeqAcc()
	if err != nil {
		e.err = err
		return refrainpolicy.RefNodeState{}
	}
	for k := 0; k < len(ir) && e.err == nil; k++ {
		ins := ir[k]
		var st refrainpolicy.RefNodeState
		switch ins.op {
		case "if":
			elseIdx, endIdx := findBlockBounds(ir, k)
			fk, fv := false, false
			if e.g != nil && ins.threshold == "" && ins.cond != nil {
				_, fk, fv = e.g.foldCond(ins.cond, e.constVals, nil)
			}
			var thenSt, elseSt refrainpolicy.RefNodeState
			if elseIdx < 0 {
				thenSt = e.evalSeq(ir[k+1 : endIdx])
			} else {
				thenSt, elseSt = e.evalSeq(ir[k+1:elseIdx]), e.evalSeq(ir[elseIdx+1:endIdx])
			}
			st = e.check(refrainpolicy.TryEvalRefBranch(1, refrainpolicy.RefIrNode{
				HasThreshold: ins.threshold != "", CondFoldedKnown: fk, CondFoldedVal: fv, CondCalls: condSelfCalls(ins.cond),
			}, thenSt, elseIdx >= 0, elseSt))
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			st = e.check(refrainpolicy.TryEvalRefBranch(2, refrainpolicy.RefIrNode{Count: uint64(ins.count)}, e.evalSeq(ir[k+1:endIdx]), false, refrainpolicy.RefNodeState{}))
			k = endIdx
		case "recent":
			_, endIdx := findBlockBounds(ir, k)
			st = e.evalSimple(ins)
			k = endIdx
		case "match_stmt", "match_bind":
			st = e.evalMatch(ins, ins.op == "match_stmt")
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			bSt := e.evalSeq(rows[0].body)
			var rSt refrainpolicy.RefNodeState
			if rec != nil {
				rSt = e.evalSeq(rec.body)
			}
			st = e.check(refrainpolicy.TryEvalRefBranch(6, refrainpolicy.RefIrNode{Count: uint64(ins.count + 1)}, bSt, rec != nil, rSt))
		case "recourse_tail":
			st = e.check(refrainpolicy.TryEvalRefBranch(7, refrainpolicy.RefIrNode{}, e.evalSeq(ins.matchRows[0].body), true, e.evalSeq(ins.matchRows[1].body)))
		default:
			st = e.evalSimple(ins)
		}
		if e.err != nil {
			return refrainpolicy.RefNodeState{}
		}
		if acc, err = refrainpolicy.TryStepRefSeq(acc, st); err != nil {
			e.err = err
			return refrainpolicy.RefNodeState{}
		}
	}
	return e.check(refrainpolicy.TryFinishRefSeq(acc))
}

func analyzeRefrainIRWith(ir []*instruction, depth, bodyWork uint64, g *tier1Go, constVals map[string]*expr) (refrainpolicy.RefIrSummary, []*instruction, error) {
	ev := refIrEval{g: g, constVals: constVals}
	root := ev.evalSeq(ir)
	if ev.err != nil {
		return refrainpolicy.RefIrSummary{}, ev.insts, ev.err
	}
	sum, err := refrainpolicy.TryFinalizeRefSummary(root, depth, bodyWork)
	return sum, ev.insts, err
}

func analyzeRefrainIR(ir []*instruction, depth, bodyWork uint64) (refrainpolicy.RefIrSummary, error) {
	sum, _, err := analyzeRefrainIRWith(ir, depth, bodyWork, nil, nil)
	return sum, err
}

func checkNoStrayBreak(ir []*instruction) error {
	sum, insts, err := analyzeRefrainIRWith(ir, 1, 0, nil, nil)
	if err != nil {
		if len(ir) > 0 {
			return ir[0].err("block exceeds refrain analyzer limit: %v", err)
		}
		return err
	}
	if sum.StrayBreak && int(sum.StrayBreakIdx) >= 0 && int(sum.StrayBreakIdx) < len(insts) && insts[sum.StrayBreakIdx] != nil {
		return insts[sum.StrayBreakIdx].err("break requires a loop")
	}
	return nil
}

func mustTerminateIR(ir []*instruction) (terminates, mayBreak bool) {
	sum, err := analyzeRefrainIR(ir, 1, 0)
	if err != nil {
		return false, false
	}
	return sum.Terminates, sum.MayBreak
}

func computeRefrainTotalWork(bodyWork, k, depth uint64) (uint64, bool) {
	res, err := refrainpolicy.TryComputeRefrainTotalWork(bodyWork, k, depth)
	if err != nil {
		return 0, false
	}
	return res.F0, res.F1
}

func hasBaseCaseIR(ir []*instruction) (baseCase, mayFall, mayBreak bool) {
	sum, err := analyzeRefrainIR(ir, 1, 0)
	if err != nil {
		return false, false, false
	}
	return sum.BaseCase, sum.MayFall, sum.BaseMayBreak
}

type refrainCheckState struct {
	d                *refrainDecl
	argKinds         []valKind
	inferredSelfArgs []valKind
	selfRet          valKind
	retKind          valKind
}

func kindTupleKey(ks []valKind) uint64 {
	var key uint64
	for i, k := range ks {
		key |= uint64(k&0xF) << (uint(i) * 4)
	}
	return key
}

func (c *compiler) checkRefrainKinds(callLine line, d *refrainDecl, argKinds []valKind) (valKind, error) {
	key := kindTupleKey(argKinds)
	if rk, ok := d.kindCache[key]; ok {
		return rk, nil
	}
	wrap := func(err error) error {
		if callLine == d.line {
			return err
		}
		return callLine.err("in call to refrain %q: %v", d.name, err)
	}
	rk1, err := c.checkRefrainPass(d, argKinds, kindUntagged)
	if err != nil {
		return kindUntagged, wrap(err)
	}
	if d.recursive && rk1 != kindUntagged {
		rk2, err := c.checkRefrainPass(d, argKinds, rk1)
		if err != nil {
			return kindUntagged, wrap(err)
		}
		if _, ok := mergeKinds(rk1, rk2); !ok {
			return kindUntagged, wrap(d.line.err("refrain %q returns incompatible kinds %s and %s", d.name, rk1, rk2))
		}
	}
	d.kindCache[key] = rk1
	return rk1, nil
}

func (c *compiler) checkRefrainPass(d *refrainDecl, argKinds []valKind, selfRet valKind) (valKind, error) {
	st := &refrainCheckState{
		d:                d,
		argKinds:         argKinds,
		inferredSelfArgs: make([]valKind, len(argKinds)),
		selfRet:          selfRet,
	}
	env := make(map[string]valKind, len(d.params))
	for i, pn := range d.params {
		env[pn] = argKinds[i]
	}
	if err := c.checkRefrainStmts(st, env, d.body); err != nil {
		return kindUntagged, err
	}
	if d.recourse != nil {
		recEnv := make(map[string]valKind, len(d.params)+1)
		for i, pn := range d.params {
			recEnv[pn] = argKinds[i]
		}
		if d.recourse.errVar != "" {
			recEnv[d.recourse.errVar] = kindText
		}
		if err := c.checkRefrainStmts(st, recEnv, d.recourse.body); err != nil {
			return kindUntagged, err
		}
	}
	return st.retKind, nil
}

func (c *compiler) checkRefrainExprs(st *refrainCheckState, l line, env map[string]valKind, exprs []*expr) ([]valKind, error) {
	ks := make([]valKind, len(exprs))
	for i, e := range exprs {
		k, err := c.checkRefrainExpr(st, l, env, e)
		if err != nil {
			return nil, err
		}
		ks[i] = k
	}
	return ks, nil
}

func (c *compiler) checkRefrainGuard(st *refrainCheckState, ins *instruction, env map[string]valKind) error {
	if ins.cond != nil {
		return c.checkRefrainCond(st, ins.line, env, ins.cond)
	}
	ep := exprParser{c: c, line: ins.line}
	return ep.checkCmpKinds(ins.test, env[ins.left], env[ins.right])
}

func (c *compiler) checkRefrainExpr(st *refrainCheckState, l line, env map[string]valKind, e *expr) (valKind, error) {
	ep := exprParser{c: c, line: l}
	switch e.kind {
	case exprLit:
		return e.vkind, nil
	case exprIdent:
		return env[e.name], nil
	case exprBin:
		lk, err := c.checkRefrainExpr(st, l, env, e.left)
		if err != nil {
			return kindUntagged, err
		}
		rk, err := c.checkRefrainExpr(st, l, env, e.right)
		if err != nil {
			return kindUntagged, err
		}
		return ep.checkBinKind(e.op, lk, rk)
	case exprMinMax:
		ks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		return ep.unifyNumericKind(e.op, ks...)
	case exprFirstOf, exprAfter, exprLower, exprTrim, exprCountOf:
		k, err := c.checkRefrainExpr(st, l, env, e.left)
		if err != nil {
			return kindUntagged, err
		}
		if !k.canInspectText() {
			return kindUntagged, l.err("text operator cannot inspect %s", k)
		}
		if e.kind == exprCountOf {
			return kindPlain, nil
		}
		return kindText, nil
	case exprPrefer:
		ks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		if e.preferCond != nil {
			if err := c.checkRefrainCond(st, l, env, e.preferCond); err != nil {
				return kindUntagged, err
			}
		}
		return ep.unifyAnyKind("prefer", ks...)
	case exprBestOf:
		cks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		sks, err := c.checkRefrainExprs(st, l, env, e.scores)
		if err != nil {
			return kindUntagged, err
		}
		if _, err := ep.unifyNumericKind("best of", sks...); err != nil {
			return kindUntagged, err
		}
		return ep.unifyAnyKind("best of", cks...)
	case exprCall:
		aks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		if e.isSelfCall {
			for i, ak := range aks {
				want := st.argKinds[i]
				if want != kindUntagged {
					if _, ok := mergeKinds(want, ak); !ok {
						return kindUntagged, l.err("recursive call to refrain %q argument %d has kind %s, expected %s", st.d.name, i+1, ak, want)
					}
				} else {
					prev := st.inferredSelfArgs[i]
					merged, ok := mergeKinds(prev, ak)
					if !ok {
						return kindUntagged, l.err("recursive call to refrain %q argument %d mixes kinds %s and %s", st.d.name, i+1, prev, ak)
					}
					st.inferredSelfArgs[i] = merged
				}
			}
			return st.selfRet, nil
		}
		return c.checkRefrainKinds(l, e.callTarget, aks)
	}
	return kindUntagged, nil
}

func (c *compiler) checkRefrainCond(st *refrainCheckState, l line, env map[string]valKind, cd *cond) error {
	ep := exprParser{c: c, line: l}
	switch cd.kind {
	case condEmpty:
		_, err := c.checkRefrainExpr(st, l, env, cd.left)
		return err
	case condCmp:
		lk, err := c.checkRefrainExpr(st, l, env, cd.left)
		if err != nil {
			return err
		}
		rk, err := c.checkRefrainExpr(st, l, env, cd.right)
		if err != nil {
			return err
		}
		return ep.checkCmpKinds(cd.op, lk, rk)
	case condBetween:
		lk, err := c.checkRefrainExpr(st, l, env, cd.left)
		if err != nil {
			return err
		}
		lok, err := c.checkRefrainExpr(st, l, env, cd.lo)
		if err != nil {
			return err
		}
		hik, err := c.checkRefrainExpr(st, l, env, cd.hi)
		if err != nil {
			return err
		}
		_, err = ep.unifyNumericKind("between", lk, lok, hik)
		return err
	case condSet:
		xk, err := c.checkRefrainExpr(st, l, env, cd.left)
		if err != nil {
			return err
		}
		if !xk.canInspectText() {
			return l.err("set test %s cannot inspect %s", cd.op, xk)
		}
		return nil
	case condNot:
		return c.checkRefrainCond(st, l, env, cd.a)
	case condAnd, condOr:
		if err := c.checkRefrainCond(st, l, env, cd.a); err != nil {
			return err
		}
		return c.checkRefrainCond(st, l, env, cd.b)
	}
	return nil
}

func (c *compiler) checkRefrainCells(st *refrainCheckState, l line, env map[string]valKind, colKinds []valKind, cells []matchCell) error {
	ep := exprParser{c: c, line: l}
	for i, cell := range cells {
		ck := colKinds[i]
		switch cell.kind {
		case cellCmp:
			rk, err := c.checkRefrainExpr(st, l, env, cell.right)
			if err != nil {
				return err
			}
			if err := ep.checkCmpKinds(cell.op, ck, rk); err != nil {
				return err
			}
		case cellBetween:
			lok, err := c.checkRefrainExpr(st, l, env, cell.lo)
			if err != nil {
				return err
			}
			hik, err := c.checkRefrainExpr(st, l, env, cell.hi)
			if err != nil {
				return err
			}
			if _, err := ep.unifyNumericKind("between", ck, lok, hik); err != nil {
				return err
			}
		case cellSet:
			if !ck.canInspectText() {
				return l.err("set test %s cannot inspect %s", cell.op, ck)
			}
		}
	}
	return nil
}

func (c *compiler) checkRefrainStmt(st *refrainCheckState, env map[string]valKind, ins *instruction) error {
	ep := exprParser{c: c, line: ins.line}
	switch ins.op {
	case "rest", "break":
	case "bind":
		vk, err := c.checkRefrainExpr(st, ins.line, env, ins.expr)
		if err != nil {
			return err
		}
		if ins.reason != nil {
			fk, err := c.checkRefrainExpr(st, ins.line, env, ins.reason)
			if err != nil {
				return err
			}
			vk, err = ep.unifyAnyKind("recourse", vk, fk)
			if err != nil {
				return err
			}
		}
		env[ins.name] = vk
	case "return":
		vk, err := c.checkRefrainExpr(st, ins.line, env, ins.expr)
		if err != nil {
			return err
		}
		merged, ok := mergeKinds(st.retKind, vk)
		if !ok {
			return ins.line.err("refrain %q returns incompatible kinds %s and %s", st.d.name, st.retKind, vk)
		}
		st.retKind = merged
	case "fail":
		if ins.cond != nil {
			if err := c.checkRefrainCond(st, ins.line, env, ins.cond); err != nil {
				return err
			}
		}
		mk, err := c.checkRefrainExpr(st, ins.line, env, ins.expr)
		if err != nil {
			return err
		}
		if !mk.canBeMessage() {
			return ins.line.err("fail requires text, not bool")
		}
	case "expect":
		if err := c.checkRefrainGuard(st, ins, env); err != nil {
			return err
		}
		if ins.reason != nil {
			rk, err := c.checkRefrainExpr(st, ins.line, env, ins.reason)
			if err != nil {
				return err
			}
			if !rk.canBeMessage() {
				return ins.line.err("because requires text, not bool")
			}
		}
	case "match_bind":
		colKinds, err := c.checkRefrainExprs(st, ins.line, env, ins.matchCols)
		if err != nil {
			return err
		}
		boundKind := kindUntagged
		for idx := range ins.matchRows {
			row := &ins.matchRows[idx]
			rowEnv := env
			if row.isRecourse && row.errVar != "" {
				rowEnv = maps.Clone(env)
				rowEnv[row.errVar] = kindText
			}
			if !row.isRecourse {
				if err := c.checkRefrainCells(st, row.line, env, colKinds, row.cells); err != nil {
					return err
				}
			}
			if row.failExpr != nil {
				fk, err := c.checkRefrainExpr(st, row.line, rowEnv, row.failExpr)
				if err != nil {
					return err
				}
				if !fk.canBeMessage() {
					return row.line.err("fail requires text, not bool")
				}
				continue
			}
			vk, err := c.checkRefrainExpr(st, row.line, rowEnv, row.valExpr)
			if err != nil {
				return err
			}
			merged, ok := mergeKinds(boundKind, vk)
			if !ok {
				if row.isRecourse {
					return row.line.err("match recourse returns incompatible kind %s (expected %s)", vk, boundKind)
				}
				return row.line.err("match rows return incompatible kinds %s and %s", boundKind, vk)
			}
			boundKind = merged
		}
		env[ins.name] = boundKind
	case "match_stmt":
		colKinds, err := c.checkRefrainExprs(st, ins.line, env, ins.matchCols)
		if err != nil {
			return err
		}
		for idx := range ins.matchRows {
			row := &ins.matchRows[idx]
			if !row.isRecourse {
				if err := c.checkRefrainCells(st, row.line, env, colKinds, row.cells); err != nil {
					return err
				}
				rowEnv := env
				if row.stmt.op == "bind" || row.stmt.op == "match_bind" {
					rowEnv = maps.Clone(env)
				}
				if err := c.checkRefrainStmt(st, rowEnv, row.stmt); err != nil {
					return err
				}
			} else {
				rowEnv := maps.Clone(env)
				if row.errVar != "" {
					if rowEnv == nil {
						rowEnv = map[string]valKind{}
					}
					rowEnv[row.errVar] = kindText
				}
				if err := c.checkRefrainStmts(st, rowEnv, row.body); err != nil {
					return err
				}
			}
		}
	case "encore":
		rows, rec := splitMatchRecourse(ins.matchRows)
		if err := c.checkRefrainStmts(st, maps.Clone(env), rows[0].body); err != nil {
			return err
		}
		if rec != nil {
			recEnv := maps.Clone(env)
			if rec.errVar != "" {
				if recEnv == nil {
					recEnv = map[string]valKind{}
				}
				recEnv[rec.errVar] = kindText
			}
			if err := c.checkRefrainStmts(st, recEnv, rec.body); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *compiler) checkRefrainStmts(st *refrainCheckState, env map[string]valKind, ir []*instruction) error {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "if":
			if err := c.checkRefrainGuard(st, ins, env); err != nil {
				return err
			}
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				if err := c.checkRefrainStmts(st, maps.Clone(env), ir[k+1:endIdx]); err != nil {
					return err
				}
			} else {
				if err := c.checkRefrainStmts(st, maps.Clone(env), ir[k+1:elseIdx]); err != nil {
					return err
				}
				if err := c.checkRefrainStmts(st, maps.Clone(env), ir[elseIdx+1:endIdx]); err != nil {
					return err
				}
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			if err := c.checkRefrainStmts(st, maps.Clone(env), ir[k+1:endIdx]); err != nil {
				return err
			}
			k = endIdx
		default:
			if err := c.checkRefrainStmt(st, env, ins); err != nil {
				return err
			}
		}
	}
	return nil
}
