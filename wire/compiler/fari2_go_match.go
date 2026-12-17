// Fari 2 Go match cell folding, guard planning, and match binding/statement emission.

package compiler

import (
	"maps"
	"strings"
)

func (g *tier1Go) foldCell(col *expr, colRep goRep, cell matchCell, lookup func(string) string, constVals map[string]*expr) (folded matchCell, alwaysTrue, alwaysFalse bool) {
	folded = cell
	switch cell.kind {
	case cellWild:
		return cell, true, false
	case cellEmpty:
		if col != nil {
			if k, emp := isLitEmpty(col); k {
				res := emp != cell.neg
				return cell, res, !res
			}
		}
		if (colRep == repUint64 || colRep == repBool) && (col == nil || g.isPureExpr(col, lookup, constVals)) {
			res := false != cell.neg
			return cell, res, !res
		}
		return cell, false, false
	case cellCmp:
		fr := g.foldExpr(cell.right, constVals)
		if fr != cell.right {
			folded.right = fr
		}
		if col != nil {
			if k, v := evalLitCmp(cell.op, col, fr); k {
				res := v != cell.neg
				return folded, res, !res
			}
		}
		if colRep == repUint64 && fr.kind == exprLit && fr.isNum && (col == nil || g.isPureExpr(col, lookup, constVals)) {
			if fr.numVal == 0 {
				if cell.op == ">=" {
					res := true != cell.neg
					return folded, res, !res
				}
				if cell.op == "<" {
					res := false != cell.neg
					return folded, res, !res
				}
			}
			if fr.numVal == ^uint64(0) {
				if cell.op == "<=" {
					res := true != cell.neg
					return folded, res, !res
				}
				if cell.op == ">" {
					res := false != cell.neg
					return folded, res, !res
				}
			}
		}
		return folded, false, false
	case cellBetween:
		flo := g.foldExpr(cell.lo, constVals)
		fhi := g.foldExpr(cell.hi, constVals)
		if flo != cell.lo || fhi != cell.hi {
			folded.lo, folded.hi = flo, fhi
		}
		if col != nil && col.kind == exprLit && col.isNum && flo.kind == exprLit && flo.isNum && fhi.kind == exprLit && fhi.isNum && flo.numVal <= fhi.numVal {
			v := col.numVal >= flo.numVal && col.numVal <= fhi.numVal
			res := v != cell.neg
			return folded, res, !res
		}
		return folded, false, false
	case cellSet:
		if col != nil && col.kind == exprLit && col.isStr {
			v := evalSetStr(cell.op, col.strVal, g.sets[cell.setName].members)
			res := v != cell.neg
			return folded, res, !res
		}
		return folded, false, false
	}
	return folded, false, false
}

func (g *tier1Go) cellIsFallible(colRep goRep, cell matchCell, lookup func(string) string, constVals map[string]*expr) bool {
	switch cell.kind {
	case cellWild, cellEmpty:
		return false
	case cellCmp:
		if cell.op == "==" || cell.op == "!=" {
			return cell.right != nil && !g.isPureExpr(cell.right, lookup, constVals)
		}
		return colRep != repUint64 || (cell.right != nil && !g.isPureExpr(cell.right, lookup, constVals))
	case cellBetween:
		if colRep != repUint64 {
			return true
		}
		loLit := cell.lo != nil && cell.lo.kind == exprLit && cell.lo.isNum
		hiLit := cell.hi != nil && cell.hi.kind == exprLit && cell.hi.isNum
		if loLit && hiLit && cell.lo.numVal <= cell.hi.numVal {
			return false
		}
		return true
	case cellSet:
		return colRep != repString
	}
	return false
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

func (g *tier1Go) emitMatchBind(i *instruction, varVars *map[string]string, constVals map[string]*expr, lookup func(string) string) {
	rows, rec := splitMatchRecourse(i.matchRows)
	resRep := g.matchBindRep(rows, rec, constVals, lookup)
	res := g.fresh("l_" + i.name)
	delete(constVals, i.name)
	g.varReps[res] = resRep
	g.ln("var ", res, " ", goTypeStr(resRep))

	emitBody := func() {
		colVals, liveRows, needsDone := g.prepareMatch(i.matchCols, rows, lookup, constVals)
		if !needsDone {
			opened := false
			for idx, row := range liveRows {
				guard, allWild := g.emitRowGuardInline(colVals, row.cells, lookup)
				if allWild {
					if opened {
						g.elseOpen()
					}
					g.traceStep(row.line.num)
				} else if !opened {
					g.openIf(g.traceTest(row.line.num, guard))
					opened = true
				} else {
					g.elseIfOpen(g.traceTest(row.line.num, guard))
				}
				if row.failExpr != nil {
					g.emitFail(g.foldExpr(row.failExpr, constVals), lookup)
				} else {
					fv := g.foldExpr(row.valExpr, constVals)
					g.ln(res, " = ", g.emitValAs(fv, resRep, lookup))
				}
				if allWild || idx == len(liveRows)-1 {
					if opened {
						g.close()
					}
					break
				}
			}
			return
		}
		done := g.fresh("md")
		g.ln(done, " := false")
		for _, row := range liveRows {
			g.open("if !", done)
			okVar, allWild := g.emitRowGuardDone(colVals, row.cells, lookup)
			if !allWild {
				g.open("if ", g.traceTest(row.line.num, okVar))
			} else {
				g.traceStep(row.line.num)
			}
			g.ln(done, " = true")
			if row.failExpr != nil {
				g.emitFail(g.foldExpr(row.failExpr, constVals), lookup)
			} else {
				fv := g.foldExpr(row.valExpr, constVals)
				g.ln(res, " = ", g.emitValAs(fv, resRep, lookup))
			}
			if !allWild {
				g.close()
			}
			g.close()
		}
		g.ln("_ = ", done)
	}

	if rec == nil {
		emitBody()
		g.ln("_ = ", res)
		(*varVars)[i.name] = res
		return
	}
	cm, ok, _, used, _ := g.emitCatchGoto(func() error {
		emitBody()
		return nil
	})
	if used {
		g.open("if ", ok)
		saved := maps.Clone(*varVars)
		savedConst := maps.Clone(constVals)
		g.traceStep(rec.line.num)
		g.emitBindErrVar(rec.errVar, cm, *varVars)
		if rec.errVar != "" {
			delete(constVals, rec.errVar)
		}
		if rec.failExpr != nil {
			g.emitFail(g.foldExpr(rec.failExpr, constVals), lookup)
		} else {
			fv := g.foldExpr(rec.valExpr, constVals)
			g.ln(res, " = ", g.emitValAs(fv, resRep, lookup))
		}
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
		colVals, liveRows, needsDone := g.prepareMatch(i.matchCols, rows, lookup, constVals)
		if !needsDone {
			opened := false
			for idx, row := range liveRows {
				guard, allWild := g.emitRowGuardInline(colVals, row.cells, lookup)
				if allWild && row.stmt != nil && row.stmt.op == "rest" {
					if opened {
						g.close()
					}
					break
				}
				if allWild {
					if opened {
						g.elseOpen()
					}
				} else if !opened {
					g.openIf(g.traceTest(row.line.num, guard))
					opened = true
				} else {
					g.elseIfOpen(g.traceTest(row.line.num, guard))
				}
				saved := maps.Clone(*varVars)
				savedConst := maps.Clone(constVals)
				if err := emitOne(row.stmt); err != nil {
					return err
				}
				*varVars = saved
				clear(constVals)
				maps.Copy(constVals, savedConst)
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
			}
			g.ln(done, " = true")
			saved := maps.Clone(*varVars)
			savedConst := maps.Clone(constVals)
			if err := emitOne(row.stmt); err != nil {
				return err
			}
			*varVars = saved
			clear(constVals)
			maps.Copy(constVals, savedConst)
			if !allWild {
				g.close()
			}
			g.close()
		}
		g.ln("_ = ", done)
		return nil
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
		saved := maps.Clone(*varVars)
		savedConst := maps.Clone(constVals)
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
