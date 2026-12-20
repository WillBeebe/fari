package syntax

import (
	"fmt"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// Exercise the real lexer, parser and formatter. The grouping oracle stays
// independent of the generated policy, including equal-precedence ties.
func TestInfixPolicy(t *testing.T) {
	levels := [][]string{
		{"or"}, {"and"}, {"prefer"},
		{"==", "!=", "<", "<=", ">", ">=", "contains"},
		{"+", "-"}, {"*", "/", "mod", "percent of"},
	}
	prof := spec.DefaultProfile()
	parse := func(text string) spec.Expr {
		t.Helper()
		file, diags := Parse([]byte("fari 4\nx = "+text+"\n"), "expr.fari", prof)
		if diags.HasErrors() || len(file.Stmts) != 1 {
			t.Fatalf("parse %q: %v", text, diags)
		}
		return file.Stmts[0].(*spec.BindStmt).Value
	}
	var tree func(spec.Expr) string
	tree = func(expr spec.Expr) string {
		switch e := expr.(type) {
		case *spec.BinaryExpr:
			return fmt.Sprintf("(%s %s %s)", tree(e.Left), e.Op, tree(e.Right))
		case *spec.IdentExpr:
			return e.Name
		case *spec.IntLitExpr:
			return e.Raw + e.Suffix
		default:
			t.Fatalf("unexpected node %T", expr)
			return ""
		}
	}
	check := func(text, want string) {
		t.Helper()
		expr := parse(text)
		if got := tree(expr); got != want {
			t.Fatalf("%q parsed as %s, want %s", text, got, want)
		}
		var out strings.Builder
		formatExpr(&out, expr, 0)
		if got := tree(parse(out.String())); got != want {
			t.Fatalf("%q printed as %q and reparsed as %s, want %s", text, out.String(), got, want)
		}
	}
	for i, left := range levels {
		for j, right := range levels {
			for _, a := range left {
				for _, b := range right {
					op1, op2 := strings.ReplaceAll(a, " ", "_"), strings.ReplaceAll(b, " ", "_")
					l := fmt.Sprintf("((a %s b) %s c)", op1, op2)
					r := fmt.Sprintf("(a %s (b %s c))", op1, op2)
					want := l
					if i < j {
						want = r
					}
					check("a "+a+" b "+b+" c", want)
					check("(a "+a+" b) "+b+" c", l)
					check("a "+a+" (b "+b+" c)", r)
				}
			}
		}
	}
	check("10% of x + y", "((10% percent_of x) + y)")
	check("percent_of + percent", "(percent_of + percent)")
}

func TestDeclarationAndFramePolicy(t *testing.T) {
	for word, kind := range keywords {
		var want bool
		switch kind {
		case spec.TokImport, spec.TokExport, spec.TokType, spec.TokOpaque, spec.TokRecord,
			spec.TokChoice, spec.TokProtocol, spec.TokRefrain, spec.TokDecision, spec.TokInput,
			spec.TokPool, spec.TokActor, spec.TokPhrases:
			want = true
		}
		if isDeclStarter(spec.Token{Raw: word, Kind: kind}) != want {
			t.Errorf("declaration starter %q, want %v", word, want)
		}
	}
	for _, word := range []string{"say", "part", "end", "cancel", "which", "clarify", "echo", "refer", "teach"} {
		frame := "<" + word + ">"
		if matchFrameKind([]byte(frame), 0) != len(frame) || matchFrameKind([]byte("<"+word+"x>"), 0) != -1 {
			t.Errorf("frame recognition for %s", frame)
		}
	}
}
