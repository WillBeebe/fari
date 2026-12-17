// Fari 2 refrain parsing, purity, termination, self-call work bounds, and polymorphic kind checking.

package compiler

import (
	"maps"
	"math/bits"
	"strings"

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
	if term, _ := mustTerminateIR(body); !term {
		return l.err("refrain %q may exit without returning a value", name)
	}
	if sc.recRow != nil {
		if rterm, _ := mustTerminateIR(sc.recRow.body); !rterm {
			return sc.recRow.line.err("refrain %q recourse block may exit without returning a value", name)
		}
	}

	k, kOver := maxSelfCallsIR(body)
	if sc.recRow != nil {
		rk, rkOver := maxSelfCallsIR(sc.recRow.body)
		var cry uint64
		k, cry = bits.Add64(k, rk, 0)
		kOver = kOver || rkOver || cry != 0
	}
	hasSelf := kOver || k > 0
	if hasSelf && !hasDepth {
		return l.err("recursive refrain %q requires depth N", name)
	}
	if !hasSelf && hasDepth {
		return l.err("depth is only valid on a recursive refrain")
	}
	if hasSelf {
		if base, _, _ := hasBaseCaseIR(body); !base {
			return l.err("recursive refrain %q has no base-case path", name)
		}
	}
	d.recursive = hasSelf
	d.body = body
	d.recourse = sc.recRow

	extra, eOver := extraSelfCallsIR(body)
	if sc.recRow != nil {
		re, reOver := extraSelfCallsIR(sc.recRow.body)
		var cry uint64
		extra, cry = bits.Add64(extra, re, 0)
		eOver = eOver || reOver || cry != 0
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
	if len(l.text) == 0 {
		return nil
	}
	switch l.text[0] {
	case 'm':
		if isWordHead(l.text, "memory") {
			return l.err("memory declarations are not allowed inside a refrain")
		}
		if isWordHead(l.text, "migrate") {
			return l.err("actor operation %q is not allowed inside a refrain", "migrate")
		}
	case 's':
		if isWordHead(l.text, "serve") {
			return l.err("serve is not allowed inside a refrain")
		}
		for _, aw := range [3]string{"spawn", "supervisor", "send"} {
			if isWordHead(l.text, aw) {
				return l.err("actor operation %q is not allowed inside a refrain", aw)
			}
		}
	case 'r':
		if isWordHead(l.text, "remember") {
			return l.err("remember is not allowed inside a refrain")
		}
		for _, aw := range [2]string{"reply", "resume"} {
			if isWordHead(l.text, aw) {
				return l.err("actor operation %q is not allowed inside a refrain", aw)
			}
		}
	case 'i':
		if strings.HasPrefix(l.text, "if recalled") && (len(l.text) == len("if recalled") || l.text[len("if recalled")] == ' ' || l.text[len("if recalled")] == '\t') {
			return l.err("if recalled is not allowed inside a refrain")
		}
	case 'w':
		if isWordHead(l.text, "when") {
			return l.err("actor operation %q is not allowed inside a refrain", "when")
		}
	case 'a':
		for _, aw := range [2]string{"await", "abstain"} {
			if isWordHead(l.text, aw) {
				return l.err("actor operation %q is not allowed inside a refrain", aw)
			}
		}
	case 't':
		if isWordHead(l.text, "tally") {
			return l.err("actor operation %q is not allowed inside a refrain", "tally")
		}
	case 'p':
		if isWordHead(l.text, "pause") {
			return l.err("actor operation %q is not allowed inside a refrain", "pause")
		}
	}
	return nil
}

func checkRefrainPureInstr(ins *instruction) error {
	switch ins.op {
	case "rest", "bind", "match_bind", "match_stmt", "else", "end", "repeat", "break", "expect", "fail", "encore", "return":
	case "if":
		if ins.threshold != "" {
			return ins.err("if recalled is not allowed inside a refrain")
		}
	case "send":
		return ins.err("frame sends are not allowed inside a refrain")
	case "serve":
		return ins.err("serve is not allowed inside a refrain")
	case "memory":
		return ins.err("memory declarations are not allowed inside a refrain")
	case "remember":
		return ins.err("remember is not allowed inside a refrain")
	case "recent":
		return ins.err("for ... in last is not allowed inside a refrain")
	case "ruling":
		return ins.err("rulings are not allowed inside a refrain")
	case "recourse_ladder":
		return ins.err("recourse ladders are not allowed inside a refrain")
	case "decision":
		return ins.err("decision blocks are not allowed inside a refrain")
	case "refrain":
		return ins.err("nested refrain declarations are not allowed")
	default:
		return ins.err("operation %q is not allowed inside a refrain", ins.op)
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

func checkNoStrayBreak(ir []*instruction) error {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "break":
			return ins.err("break requires a loop")
		case "repeat", "recent":
			_, endIdx := findBlockBounds(ir, k)
			k = endIdx
		case "match_stmt", "encore":
			for idx := range ins.matchRows {
				row := &ins.matchRows[idx]
				if row.stmt != nil && row.stmt.op == "break" {
					return row.stmt.err("break requires a loop")
				}
				if len(row.body) > 0 {
					if err := checkNoStrayBreak(row.body); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func stmtTerminates(ins *instruction) (terminates, mayBreak bool) {
	switch ins.op {
	case "return":
		return true, false
	case "fail":
		if ins.cond == nil {
			return true, false
		}
	case "break":
		return false, true
	}
	return false, false
}

func mustTerminateIR(ir []*instruction) (terminates, mayBreak bool) {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "return":
			return true, mayBreak
		case "fail":
			if ins.cond == nil {
				return true, mayBreak
			}
		case "break":
			return false, true
		case "if":
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				_, tb := mustTerminateIR(ir[k+1 : endIdx])
				mayBreak = mayBreak || tb
			} else {
				tt, tb := mustTerminateIR(ir[k+1 : elseIdx])
				et, eb := mustTerminateIR(ir[elseIdx+1 : endIdx])
				mayBreak = mayBreak || tb || eb
				if tt && et {
					return true, mayBreak
				}
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			bt, bb := mustTerminateIR(ir[k+1 : endIdx])
			if bt && !bb {
				return true, mayBreak
			}
			k = endIdx
		case "match_stmt":
			rows, rec := splitMatchRecourse(ins.matchRows)
			allTerm := true
			for idx := range rows {
				rt, rb := stmtTerminates(rows[idx].stmt)
				allTerm = allTerm && rt
				mayBreak = mayBreak || rb
			}
			if rec != nil {
				rct, rcb := mustTerminateIR(rec.body)
				mayBreak = mayBreak || rcb
				if allTerm && rct {
					return true, mayBreak
				}
			} else if allTerm {
				return true, mayBreak
			}
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			bt, bb := mustTerminateIR(rows[0].body)
			mayBreak = mayBreak || bb
			if rec != nil {
				rct, rcb := mustTerminateIR(rec.body)
				mayBreak = mayBreak || rcb
				if bt && rct {
					return true, mayBreak
				}
			} else if bt {
				return true, mayBreak
			}
		}
	}
	return false, mayBreak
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
	n += condSelfCalls(e.preferCond)
	return n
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

func addU64(a, b uint64, ov bool) (uint64, bool) {
	if ov {
		return 0, true
	}
	s, c := bits.Add64(a, b, 0)
	return s, c != 0
}

func mulU64(a, b uint64, ov bool) (uint64, bool) {
	if ov {
		return 0, true
	}
	hi, lo := bits.Mul64(a, b)
	return lo, hi != 0
}

func maxSelfCallsIR(ir []*instruction) (uint64, bool) {
	var total uint64
	var ov bool
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "if":
			total, ov = addU64(total, condSelfCalls(ins.cond), ov)
			elseIdx, endIdx := findBlockBounds(ir, k)
			var branch uint64
			if elseIdx < 0 {
				tb, tov := maxSelfCallsIR(ir[k+1 : endIdx])
				branch, ov = tb, ov || tov
			} else {
				tb, tov := maxSelfCallsIR(ir[k+1 : elseIdx])
				eb, eov := maxSelfCallsIR(ir[elseIdx+1 : endIdx])
				ov = ov || tov || eov
				branch = max(tb, eb)
			}
			total, ov = addU64(total, branch, ov)
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			bc, bov := maxSelfCallsIR(ir[k+1 : endIdx])
			sc, sov := mulU64(bc, uint64(ins.count), bov)
			total, ov = addU64(total, sc, ov || sov)
			k = endIdx
		case "match_stmt", "match_bind":
			for _, col := range ins.matchCols {
				total, ov = addU64(total, exprSelfCalls(col), ov)
			}
			rows, rec := splitMatchRecourse(ins.matchRows)
			var prefix, best uint64
			for _, row := range rows {
				prefix, ov = addU64(prefix, rowCellsSelfCalls(row), ov)
				var rc uint64
				if row.stmt != nil {
					rc = exprSelfCalls(row.stmt.expr) + exprSelfCalls(row.stmt.reason) + condSelfCalls(row.stmt.cond)
				} else {
					rc = exprSelfCalls(row.valExpr) + exprSelfCalls(row.failExpr)
				}
				cand, cov := addU64(prefix, rc, ov)
				ov = ov || cov
				if cand > best {
					best = cand
				}
			}
			total, ov = addU64(total, best, ov)
			if rec != nil {
				if len(rec.body) > 0 {
					rc, rov := maxSelfCallsIR(rec.body)
					total, ov = addU64(total, rc, ov || rov)
				} else {
					total, ov = addU64(total, exprSelfCalls(rec.valExpr)+exprSelfCalls(rec.failExpr), ov)
				}
			}
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			bc, bov := maxSelfCallsIR(rows[0].body)
			sc, sov := mulU64(bc, uint64(ins.count+1), bov)
			total, ov = addU64(total, sc, ov || sov)
			if rec != nil {
				rc, rov := maxSelfCallsIR(rec.body)
				total, ov = addU64(total, rc, ov || rov)
			}
		default:
			own := exprSelfCalls(ins.expr) + exprSelfCalls(ins.reason) + condSelfCalls(ins.cond)
			total, ov = addU64(total, own, ov)
		}
	}
	return total, ov
}

// extraSelfCallsIR adds (count - 1) for statements that perform multiple self-calls
// on a single line, while leaving single-self-call statements at their baseline cost of 1.
func extraSelfCallsIR(ir []*instruction) (uint64, bool) {
	var total uint64
	var ov bool
	addExtra := func(n uint64) {
		if n > 1 {
			total, ov = addU64(total, n-1, ov)
		}
	}
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "if":
			addExtra(condSelfCalls(ins.cond))
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				e, eov := extraSelfCallsIR(ir[k+1 : endIdx])
				total, ov = addU64(total, e, ov || eov)
			} else {
				e1, ov1 := extraSelfCallsIR(ir[k+1 : elseIdx])
				e2, ov2 := extraSelfCallsIR(ir[elseIdx+1 : endIdx])
				total, ov = addU64(total, e1, ov || ov1 || ov2)
				total, ov = addU64(total, e2, ov)
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			e, eov := extraSelfCallsIR(ir[k+1 : endIdx])
			sc, sov := mulU64(e, uint64(ins.count), eov)
			total, ov = addU64(total, sc, ov || sov)
			k = endIdx
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			e, eov := extraSelfCallsIR(rows[0].body)
			sc, sov := mulU64(e, uint64(ins.count+1), eov)
			total, ov = addU64(total, sc, ov || sov)
			if rec != nil {
				re, rov := extraSelfCallsIR(rec.body)
				total, ov = addU64(total, re, ov || rov)
			}
		case "match_stmt", "match_bind":
			var cols uint64
			for _, col := range ins.matchCols {
				cols += exprSelfCalls(col)
			}
			addExtra(cols)
			for _, row := range ins.matchRows {
				if row.isRecourse && len(row.body) > 0 {
					re, rov := extraSelfCallsIR(row.body)
					total, ov = addU64(total, re, ov || rov)
					continue
				}
				rc := rowCellsSelfCalls(row)
				if row.stmt != nil {
					rc += exprSelfCalls(row.stmt.expr) + exprSelfCalls(row.stmt.reason) + condSelfCalls(row.stmt.cond)
				} else {
					rc += exprSelfCalls(row.valExpr) + exprSelfCalls(row.failExpr)
				}
				addExtra(rc)
			}
		default:
			addExtra(exprSelfCalls(ins.expr) + exprSelfCalls(ins.reason) + condSelfCalls(ins.cond))
		}
	}
	return total, ov
}

func computeRefrainTotalWork(bodyWork, k, depth uint64) (uint64, bool) {
	if k == 0 {
		return bodyWork, true
	}
	if k == 1 {
		hi, prod := bits.Mul64(depth, bodyWork)
		return prod, hi == 0
	}
	var calls, term uint64 = 1, 1
	for i := uint64(1); i < depth; i++ {
		hi, next := bits.Mul64(term, k)
		if hi != 0 {
			return 0, false
		}
		var cry uint64
		calls, cry = bits.Add64(calls, next, 0)
		if cry != 0 {
			return 0, false
		}
		term = next
	}
	hi, prod := bits.Mul64(calls, bodyWork)
	return prod, hi == 0
}

func hasBaseCaseIR(ir []*instruction) (baseCase, mayFall, mayBreak bool) {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "return":
			return exprSelfCalls(ins.expr) == 0, false, mayBreak
		case "fail":
			if condSelfCalls(ins.cond) > 0 {
				return false, false, mayBreak
			}
			if exprSelfCalls(ins.expr) == 0 {
				return true, ins.cond != nil, mayBreak
			}
			if ins.cond == nil {
				return false, false, mayBreak
			}
		case "break":
			return false, false, true
		case "if":
			if condSelfCalls(ins.cond) > 0 {
				return false, false, mayBreak
			}
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				tb, _, tbrk := hasBaseCaseIR(ir[k+1 : endIdx])
				if tb {
					return true, false, false
				}
				mayBreak = mayBreak || tbrk
			} else {
				tb, tf, tbrk := hasBaseCaseIR(ir[k+1 : elseIdx])
				if tb {
					return true, false, false
				}
				eb, ef, ebrk := hasBaseCaseIR(ir[elseIdx+1 : endIdx])
				if eb {
					return true, false, false
				}
				mayBreak = mayBreak || tbrk || ebrk
				if !tf && !ef {
					return false, false, mayBreak
				}
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			bb, bf, bbrk := hasBaseCaseIR(ir[k+1 : endIdx])
			if bb {
				return true, false, false
			}
			if !bf && !bbrk {
				return false, false, mayBreak
			}
			k = endIdx
		case "match_stmt":
			for _, col := range ins.matchCols {
				if exprSelfCalls(col) > 0 {
					return false, false, mayBreak
				}
			}
			rows, _ := splitMatchRecourse(ins.matchRows)
			anyFall := false
			for _, row := range rows {
				if rowCellsSelfCalls(row) > 0 {
					break
				}
				rb, rf, rbrk := stmtHasBaseCase(row.stmt)
				if rb {
					return true, false, false
				}
				anyFall = anyFall || rf
				mayBreak = mayBreak || rbrk
			}
			if !anyFall {
				return false, false, mayBreak
			}
		case "match_bind":
			for _, col := range ins.matchCols {
				if exprSelfCalls(col) > 0 {
					return false, false, mayBreak
				}
			}
			rows, _ := splitMatchRecourse(ins.matchRows)
			anyClean := false
			for _, row := range rows {
				if rowCellsSelfCalls(row) > 0 {
					break
				}
				if row.failExpr != nil {
					if exprSelfCalls(row.failExpr) == 0 {
						return true, false, false
					}
					continue
				}
				if exprSelfCalls(row.valExpr) == 0 {
					anyClean = true
				}
			}
			if !anyClean {
				return false, false, mayBreak
			}
		case "encore":
			rows, _ := splitMatchRecourse(ins.matchRows)
			bb, bf, bbrk := hasBaseCaseIR(rows[0].body)
			if bb {
				return true, false, false
			}
			mayBreak = mayBreak || bbrk
			if !bf {
				return false, false, mayBreak
			}
		default:
			if exprSelfCalls(ins.expr) > 0 || exprSelfCalls(ins.reason) > 0 || condSelfCalls(ins.cond) > 0 {
				return false, false, mayBreak
			}
		}
	}
	return false, true, mayBreak
}

func stmtHasBaseCase(ins *instruction) (baseCase, mayFall, mayBreak bool) {
	switch ins.op {
	case "return":
		return exprSelfCalls(ins.expr) == 0, false, false
	case "fail":
		if condSelfCalls(ins.cond) > 0 {
			return false, false, false
		}
		if exprSelfCalls(ins.expr) == 0 {
			return true, ins.cond != nil, false
		}
		return false, ins.cond != nil, false
	case "break":
		return false, false, true
	default:
		if exprSelfCalls(ins.expr) > 0 || exprSelfCalls(ins.reason) > 0 || condSelfCalls(ins.cond) > 0 {
			return false, false, false
		}
		return false, true, false
	}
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
		if rk2 != kindUntagged && rk2 != rk1 {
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
		if k.isNumeric() || k == kindBool {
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
					if ak != kindUntagged && ak != want {
						return kindUntagged, l.err("recursive call to refrain %q argument %d has kind %s, expected %s", st.d.name, i+1, ak, want)
					}
				} else if ak != kindUntagged {
					if prev := st.inferredSelfArgs[i]; prev != kindUntagged && prev != ak {
						return kindUntagged, l.err("recursive call to refrain %q argument %d mixes kinds %s and %s", st.d.name, i+1, prev, ak)
					}
					st.inferredSelfArgs[i] = ak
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
		if xk.isNumeric() || xk == kindBool {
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
			if ck.isNumeric() || ck == kindBool {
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
		if vk != kindUntagged {
			if st.retKind != kindUntagged && st.retKind != vk {
				return ins.line.err("refrain %q returns incompatible kinds %s and %s", st.d.name, st.retKind, vk)
			}
			st.retKind = vk
		}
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
		if mk == kindBool {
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
			if rk == kindBool {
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
				if fk == kindBool {
					return row.line.err("fail requires text, not bool")
				}
				continue
			}
			vk, err := c.checkRefrainExpr(st, row.line, rowEnv, row.valExpr)
			if err != nil {
				return err
			}
			if vk != kindUntagged {
				if boundKind != kindUntagged && boundKind != vk {
					if row.isRecourse {
						return row.line.err("match recourse returns incompatible kind %s (expected %s)", vk, boundKind)
					}
					return row.line.err("match rows return incompatible kinds %s and %s", boundKind, vk)
				}
				boundKind = vk
			}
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
