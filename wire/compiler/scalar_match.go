package compiler

import (
	"bytes"

	"github.com/WillBeebe/fari/wire/compiler/internal/codepolicy"
)

// emitScalarBoolMatch lowers a direct boolean route with one match -> say ->
// serve chain. Canonical bool and uint64 inputs compare exactly like their
// symbol encodings. Other inputs require validation even when unused. Build
// the whole switch before emitting anything so fallback stays byte-identical.
func (g *tier1Go) emitScalarBoolMatch(inputs []namedInput, ir []*instruction) bool {
	if len(ir) != 3 {
		return false
	}
	match, say, serve := ir[0], ir[1], ir[2]
	if match.op != "match_bind" || say.op != "send" || say.kind != "say" ||
		say.copyName != match.name || serve.op != "serve" || serve.copyName != say.name {
		return false
	}
	fields := make(map[string]string, len(inputs))
	for _, in := range inputs {
		if in.form != inputBool && in.form != inputNum {
			return false
		}
		fields[in.name] = "in." + in.field
	}
	for _, col := range match.matchCols {
		if col.kind != exprIdent || fields[col.name] == "" {
			return false
		}
	}
	if len(match.matchRows) > 1024 || len(match.matchCols) > 64 {
		return false
	}
	rows := make([]codepolicy.ScalarRow, len(match.matchRows))
	for rIdx, row := range match.matchRows {
		if row.isRecourse || row.valExpr == nil || row.valExpr.kind != exprLit || !row.valExpr.isBool {
			return false
		}
		cells := make([]codepolicy.ScalarCell, len(row.cells))
		for cIdx, cell := range row.cells {
			sc := codepolicy.ScalarCell{
				Kind:      codepolicy.ScalarCellKind_SCellWild(),
				Op:        cell.op,
				Neg:       cell.neg,
				LeftField: fields[match.matchCols[cIdx].name],
			}
			if cell.kind != cellWild {
				if cell.kind != cellCmp || cell.right.vkind != match.matchCols[cIdx].vkind {
					return false
				}
				rhs := cell.right
				switch {
				case rhs.kind == exprIdent && fields[rhs.name] != "":
					sc.Kind = codepolicy.ScalarCellKind_SCellIdent()
					sc.RightField = fields[rhs.name]
				case rhs.kind == exprLit && rhs.isNum:
					sc.Kind = codepolicy.ScalarCellKind_SCellNumLit()
					sc.RightNum = rhs.numVal
				case rhs.kind == exprLit && rhs.isBool:
					sc.Kind = codepolicy.ScalarCellKind_SCellBoolLit()
					sc.RightBool = rhs.boolVal
				default:
					return false
				}
			}
			cells[cIdx] = sc
		}
		rows[rIdx] = codepolicy.ScalarRow{Cells: cells, RetBool: row.valExpr.boolVal}
	}
	var tmp bytes.Buffer
	openParts, err := codepolicy.TryEmitScalarBoolMatchFrame(uint32(g.indent), false)
	if err != nil {
		return false
	}
	if err := g.writeEmitParts(&tmp, openParts); err != nil {
		return false
	}
	for _, row := range rows {
		rParts, err := codepolicy.TryEmitScalarBoolMatchRow(uint32(g.indent), row)
		if err != nil {
			return false
		}
		if err := g.writeEmitParts(&tmp, rParts); err != nil {
			return false
		}
	}
	closeParts, err := codepolicy.TryEmitScalarBoolMatchFrame(uint32(g.indent), true)
	if err != nil {
		return false
	}
	if err := g.writeEmitParts(&tmp, closeParts); err != nil {
		return false
	}
	g.Write(tmp.Bytes())
	return true
}
