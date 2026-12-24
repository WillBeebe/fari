// Fari 2 Go match cell folding, guard planning, and match binding/statement emission.

package compiler

import (
	"maps"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/foldpolicy"
)

func matchCellKindCode(k cellKind) uint8 {
	switch k {
	case cellEmpty:
		return 1
	case cellCmp:
		return 2
	case cellBetween:
		return 3
	case cellSet:
		return 4
	default:
		return 0
	}
}

func (g *tier1Go) foldCell(col *expr, colRep goRep, cell matchCell, lookup func(string) string, constVals map[string]*expr) (folded matchCell, alwaysTrue, alwaysFalse bool) {
	folded = cell
	if cell.kind == cellWild {
		return cell, true, false
	}
	colHasLit, colLitEmpty := false, false
	if cell.kind == cellEmpty && col != nil {
		colHasLit, colLitEmpty = isLitEmpty(col)
	}
	litCmpKnown, litCmpVal, rhsNumLit, rhsNum := false, false, false, uint64(0)
	if cell.kind == cellCmp {
		fr := g.foldExpr(cell.right, constVals)
		if fr != cell.right {
			folded.right = fr
		}
		if col != nil {
			litCmpKnown, litCmpVal = evalLitCmp(cell.op, col, fr)
		}
		rhsNumLit = fr.kind == exprLit && fr.isNum
		rhsNum = fr.numVal
	}
	betKnown, betVal := false, false
	if cell.kind == cellBetween {
		flo, fhi := g.foldExpr(cell.lo, constVals), g.foldExpr(cell.hi, constVals)
		if flo != cell.lo || fhi != cell.hi {
			folded.lo, folded.hi = flo, fhi
		}
		if col != nil && col.kind == exprLit && col.isNum && flo.kind == exprLit && flo.isNum && fhi.kind == exprLit && fhi.isNum && flo.numVal <= fhi.numVal {
			betKnown, betVal = true, col.numVal >= flo.numVal && col.numVal <= fhi.numVal
		}
	}
	setKnown, setVal := false, false
	if cell.kind == cellSet && col != nil && col.kind == exprLit && col.isStr {
		if sv, err := evalSetStr(cell.op, col.strVal, g.sets[cell.setName].members); err == nil {
			setKnown, setVal = true, sv
		}
	}
	colPure := col == nil || g.isPureExpr(col, lookup, constVals)
	res := foldpolicy.EvalMatchCell(matchCellKindCode(cell.kind), cell.neg, cmpOpPolicy(cell.op), repToPolicy(colRep), colPure, colHasLit, colLitEmpty, litCmpKnown, litCmpVal, rhsNumLit, rhsNum, betKnown, betVal, setKnown, setVal)
	return folded, res.F0, res.F1
}

func (g *tier1Go) cellIsFallible(colRep goRep, cell matchCell, lookup func(string) string, constVals map[string]*expr) bool {
	rhsPure := cell.right == nil || g.isPureExpr(cell.right, lookup, constVals)
	loLit := cell.lo != nil && cell.lo.kind == exprLit && cell.lo.isNum
	hiLit := cell.hi != nil && cell.hi.kind == exprLit && cell.hi.isNum
	var loNum, hiNum uint64
	if loLit {
		loNum = cell.lo.numVal
	}
	if hiLit {
		hiNum = cell.hi.numVal
	}
	return foldpolicy.MatchCellFallible(matchCellKindCode(cell.kind), repToPolicy(colRep), cmpOpPolicy(cell.op), rhsPure, loLit, loNum, hiLit, hiNum)
}

func (g *tier1Go) prepareMatch(cols []*expr, rows []matchRow, lookup func(string) string, constVals map[string]*expr) ([]goVal, []matchRow, bool) {
	foldedCols := make([]*expr, len(cols))
	colReps := make([]goRep, len(cols))
	for i, col := range cols {
		fc := g.foldExpr(col, constVals)
		foldedCols[i] = fc
		colReps[i] = g.inferExprRep(fc, lookup, constVals)
	}
	usedCol := make([]bool, len(cols))
	liveRows := make([]matchRow, 0, len(rows))
	needsDone := false
	for _, row := range rows {
		newCells := make([]matchCell, len(row.cells))
		allWild := true
		rowDead := false
		sawFallible := false
		for i, cell := range row.cells {
			if g.tracePkg != "" {
				if cell.kind == cellWild {
					newCells[i] = cell
					continue
				}
				newCells[i] = cell
				allWild = false
				usedCol[i] = true
				if g.cellIsFallible(colReps[i], cell, lookup, constVals) {
					sawFallible = true
					needsDone = true
				}
				continue
			}
			fc, aTrue, aFalse := g.foldCell(foldedCols[i], colReps[i], cell, lookup, constVals)
			if aFalse && !sawFallible {
				rowDead = true
				break
			}
			if aTrue {
				newCells[i] = matchCell{kind: cellWild}
				continue
			}
			newCells[i] = fc
			allWild = false
			usedCol[i] = true
			if g.cellIsFallible(colReps[i], fc, lookup, constVals) {
				sawFallible = true
				needsDone = true
			}
		}
		if rowDead {
			continue
		}
		nr := row
		nr.cells = newCells
		liveRows = append(liveRows, nr)
		if allWild {
			break
		}
	}
	colVals := make([]goVal, len(cols))
	for i, fc := range foldedCols {
		if !usedCol[i] {
			if !g.isPureExpr(fc, lookup, constVals) {
				if ev := g.emitVal(fc, lookup); ev.code != "" {
					g.ln("_ = ", ev.code)
				}
			}
			continue
		}
		if fc.kind == exprLit || (fc.kind == exprIdent && isSimpleGoAtom(lookup(fc.name))) {
			colVals[i] = g.emitVal(fc, lookup)
		} else {
			ev := g.emitVal(fc, lookup)
			cv := g.fresh("mc")
			g.ln(cv, " := ", ev.code)
			g.ln("_ = ", cv)
			g.varReps[cv] = ev.rep
			colVals[i] = goVal{code: cv, rep: ev.rep}
		}
	}
	return colVals, liveRows, needsDone
}

func (g *tier1Go) emitCellExpr(col goVal, cell matchCell, lookup func(string) string) string {
	var res string
	switch cell.kind {
	case cellEmpty:
		if col.rep == repUint64 || col.rep == repBool {
			res = "false"
		} else {
			res = "len(" + col.code + ") == 0"
		}
	case cellCmp:
		res = g.emitCmpVal(cell.op, &col, nil, "", cell.right, lookup)
	case cellBetween:
		res = g.emitBetweenVal(&col, nil, cell.lo, cell.hi, lookup)
	case cellSet:
		res = g.emitSetTestExpr(cell.op, col, cell.setName)
	}
	if cell.neg {
		return negateBoolExpr(res)
	}
	return res
}

func (g *tier1Go) emitRowGuardInline(colVals []goVal, cells []matchCell, lookup func(string) string) (string, bool) {
	var parts []string
	for i, cell := range cells {
		if cell.kind == cellWild {
			continue
		}
		parts = append(parts, g.emitCellExpr(colVals[i], cell, lookup))
	}
	if len(parts) == 0 {
		return "", true
	}
	return strings.Join(parts, " && "), false
}

func (g *tier1Go) emitRowGuardDone(colVals []goVal, cells []matchCell, lookup func(string) string) (string, bool) {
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
	g.ln(okVar, " := true")
	for i, cell := range cells {
		if cell.kind == cellWild {
			continue
		}
		g.open("if ", okVar)
		res := g.emitCellExpr(colVals[i], cell, lookup)
		g.ln(okVar, " = ", res)
		g.close()
	}
	return okVar, false
}

func (g *tier1Go) matchBindRep(rows []matchRow, rec *matchRow, constVals map[string]*expr, lookup func(string) string) goRep {
	var rep goRep
	set := false
	check := func(e *expr) {
		if e == nil {
			return
		}
		fe := g.foldExpr(e, constVals)
		r := g.inferExprRep(fe, lookup, constVals)
		if !set {
			rep = r
			set = true
		} else if rep != r {
			rep = repSlice
		}
	}
	for _, row := range rows {
		if row.failExpr == nil {
			check(row.valExpr)
		}
	}
	if rec != nil && rec.failExpr == nil {
		recConst := maps.Clone(constVals)
		if rec.errVar != "" && recConst != nil {
			delete(recConst, rec.errVar)
		}
		fe := g.foldExpr(rec.valExpr, recConst)
		r := repSlice
		if rec.errVar != "" && fe.kind == exprIdent && fe.name == rec.errVar {
			r = repString
		} else {
			r = g.inferExprRep(fe, lookup, recConst)
		}
		if !set {
			rep = r
			set = true
		} else if rep != r {
			rep = repSlice
		}
	}
	if !set {
		return repSlice
	}
	return rep
}

func (g *tier1Go) emitMatchBindRowBody(row matchRow, res string, resRep goRep, constVals map[string]*expr, lookup func(string) string) {
	if row.failExpr != nil {
		g.emitFail(g.foldExpr(row.failExpr, constVals), lookup)
		return
	}
	fv := g.foldExpr(row.valExpr, constVals)
	g.ln(res, " = ", g.emitValAs(fv, resRep, lookup))
}

func (g *tier1Go) emitMatchRows(cols []*expr, rows []matchRow, constVals map[string]*expr, lookup func(string) string, skipRestWild bool, traceWild bool, bodyFn func(matchRow) error) error {
	colVals, liveRows, needsDone := g.prepareMatch(cols, rows, lookup, constVals)
	if !needsDone {
		opened := false
		for idx, row := range liveRows {
			guard, allWild := g.emitRowGuardInline(colVals, row.cells, lookup)
			if skipRestWild && allWild && row.stmt != nil && row.stmt.op == "rest" {
				if opened {
					g.close()
				}
				break
			}
			if allWild {
				if opened {
					g.elseOpen()
				}
				if traceWild {
					g.traceStep(row.line.num)
				}
			} else if !opened {
				g.openIf(g.traceTest(row.line.num, guard))
				opened = true
			} else {
				g.elseIfOpen(g.traceTest(row.line.num, guard))
			}
			if err := bodyFn(row); err != nil {
				return err
			}
			if allWild || idx == len(liveRows)-1 {
				if opened {
					g.close()
				}
				break
			}
		}
		return nil
	}
	done := g.fresh("md")
	g.ln(done, " := false")
	for _, row := range liveRows {
		g.open("if !", done)
		okVar, allWild := g.emitRowGuardDone(colVals, row.cells, lookup)
		if !allWild {
			g.open("if ", g.traceTest(row.line.num, okVar))
		} else if traceWild {
			g.traceStep(row.line.num)
		}
		g.ln(done, " = true")
		if err := bodyFn(row); err != nil {
			return err
		}
		if !allWild {
			g.close()
		}
		g.close()
	}
	g.ln("_ = ", done)
	return nil
}

func (g *tier1Go) emitMatchBind(i *instruction, varVars *map[string]string, constVals map[string]*expr, lookup func(string) string) {
	rows, rec := splitMatchRecourse(i.matchRows)
	resRep := g.matchBindRep(rows, rec, constVals, lookup)
	res := g.fresh("l_" + i.name)
	delete(constVals, i.name)
	g.varReps[res] = resRep
	g.ln("var ", res, " ", goTypeStr(resRep))

	emitBody := func() error {
		return g.emitMatchRows(i.matchCols, rows, constVals, lookup, false, true, func(row matchRow) error {
			g.emitMatchBindRowBody(row, res, resRep, constVals, lookup)
			return nil
		})
	}
	if rec == nil {
		_ = emitBody()
		g.ln("_ = ", res)
		(*varVars)[i.name] = res
		return
	}
	cm, ok, _, used, _ := g.emitCatchGoto(emitBody)
	if used {
		g.open("if ", ok)
		saved, savedConst := maps.Clone(*varVars), maps.Clone(constVals)
		g.traceStep(rec.line.num)
		g.emitBindErrVar(rec.errVar, cm, *varVars)
		if rec.errVar != "" {
			delete(constVals, rec.errVar)
		}
		g.emitMatchBindRowBody(*rec, res, resRep, constVals, lookup)
		*varVars = saved
		clear(constVals)
		maps.Copy(constVals, savedConst)
		g.close()
	}
	g.ln("_ = ", res)
	(*varVars)[i.name] = res
}

func (g *tier1Go) emitMatchStmt(i *instruction, varVars *map[string]string, constVals map[string]*expr, lookup func(string) string, emitOne func(*instruction) error, emitSeq func([]*instruction) error) error {
	rows, rec := splitMatchRecourse(i.matchRows)
	emitBody := func() error {
		return g.emitMatchRows(i.matchCols, rows, constVals, lookup, true, false, func(row matchRow) error {
			saved, savedConst := maps.Clone(*varVars), maps.Clone(constVals)
			err := emitOne(row.stmt)
			*varVars = saved
			clear(constVals)
			maps.Copy(constVals, savedConst)
			return err
		})
	}
	if rec == nil {
		return emitBody()
	}
	cm, ok, _, used, err := g.emitCatchGoto(emitBody)
	if err != nil {
		return err
	}
	if used {
		g.open("if ", ok)
		saved, savedConst := maps.Clone(*varVars), maps.Clone(constVals)
		g.emitBindErrVar(rec.errVar, cm, *varVars)
		if rec.errVar != "" {
			delete(constVals, rec.errVar)
		}
		if err := emitSeq(rec.body); err != nil {
			return err
		}
		*varVars = saved
		clear(constVals)
		maps.Copy(constVals, savedConst)
		g.close()
	}
	return nil
}

func splitMatchRecourse(rows []matchRow) ([]matchRow, *matchRow) {
	if len(rows) > 0 && rows[len(rows)-1].isRecourse {
		return rows[:len(rows)-1], &rows[len(rows)-1]
	}
	return rows, nil
}
