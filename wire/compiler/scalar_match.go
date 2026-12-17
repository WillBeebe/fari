package compiler

import (
	"fmt"
	"strconv"
	"strings"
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
	// Match evaluates even wildcard columns. Never elide a computed expression
	// that could fail or trigger recourse.
	for _, col := range match.matchCols {
		if col.kind != exprIdent || fields[col.name] == "" {
			return false
		}
	}
	indent := strings.Repeat("\t", g.indent)
	var body strings.Builder
	body.WriteString(indent + "switch {\n")
	for _, row := range match.matchRows {
		if row.isRecourse || row.valExpr == nil || row.valExpr.kind != exprLit || !row.valExpr.isBool {
			return false
		}
		var tests []string
		for i, cell := range row.cells {
			if cell.kind == cellWild {
				continue
			}
			test := scalarComparison(match.matchCols[i], cell, fields)
			if test == "" {
				return false
			}
			tests = append(tests, test)
		}
		if len(tests) == 0 { // the frontend requires a final wildcard row
			body.WriteString(indent + "default:\n")
		} else {
			fmt.Fprintf(&body, "%scase %s:\n", indent, strings.Join(tests, " && "))
		}
		fmt.Fprintf(&body, "%s\treturn %t, nil\n", indent, row.valExpr.boolVal)
	}
	body.WriteString(indent + "}\n")
	g.WriteString(body.String())
	return true
}

// scalarComparison returns an empty string for any cell that still needs
// symbol semantics, runtime checks or a computed operand.
func scalarComparison(col *expr, cell matchCell, fields map[string]string) string {
	if cell.kind != cellCmp || cell.right.vkind != col.vkind {
		return ""
	}
	left, rhs := fields[col.name], cell.right
	var right string
	switch {
	case rhs.kind == exprIdent:
		right = fields[rhs.name]
		if right == "" {
			return ""
		}
	case rhs.kind == exprLit && rhs.isNum:
		right = strconv.FormatUint(rhs.numVal, 10)
	case rhs.kind == exprLit && rhs.isBool:
		want := rhs.boolVal
		if (cell.op == "!=") != cell.neg {
			want = !want
		}
		if !want {
			return "!" + left
		}
		return left
	default:
		return ""
	}
	test := left + " " + cell.op + " " + right
	if cell.neg {
		return "!(" + test + ")"
	}
	return test
}
