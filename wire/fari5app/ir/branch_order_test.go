package ir_test

import (
	"slices"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestReadyBranches(t *testing.T) {
	call := func(name string) *ir.Expr { return &ir.Expr{Kind: ir.ExprCall, Name: name} }
	block := func(st ...*ir.Stmt) *ir.Expr { return &ir.Expr{Kind: ir.ExprBlock, Stmts: st} }
	perform := &ir.Expr{Kind: ir.ExprPerform, Effect: "rpc", Type: ir.TInt64()}
	one := ir.EInt(1, ir.TInt64(), ir.Span{})
	p := ir.NewProgram("branches")
	p.Types = []ir.TypeDecl{{Name: "Pending", Body: &ir.Type{Kind: ir.TypeTicket, Name: "rpc", Elem: ir.TInt64()}}}
	p.Functions = []ir.FuncDecl{
		{Name: "pure", Body: one},
		{Name: "remote", Body: block(&ir.Stmt{Kind: ir.StmtLet, Name: "x", Value: perform})},
		{Name: "indirect", Body: call("remote")},
		// even and odd call each other and only odd waits, so both may wait.
		{Name: "even", Body: call("odd")},
		{Name: "odd", Body: &ir.Expr{Kind: ir.ExprIf, Cond: ir.EBool(true, ir.Span{}), Then: call("even"), Else: perform}},
		{Name: "loop", Body: call("loop")},
	}
	group := func(kind ir.ExprKind, exprs ...*ir.Expr) *ir.Expr {
		e := &ir.Expr{Kind: kind}
		for i, x := range exprs {
			e.Branches = append(e.Branches, ir.ConcurrentBranch{Name: string(rune('z' - i)), Expr: x})
		}
		return e
	}
	for name, tc := range map[string]struct {
		branch *ir.Expr
		waits  bool
	}{
		"constant":           {one, false},
		"pure call":          {call("pure"), false},
		"self call":          {call("loop"), false},
		"effect":             {perform, true},
		"effect for ticket":  {&ir.Expr{Kind: ir.ExprPerform, Effect: "rpc", Type: ir.TNamed("Pending")}, false},
		"call with effect":   {call("indirect"), true},
		"mutual recursion":   {call("even"), true},
		"unknown function":   {call("missing"), true},
		"select":             {&ir.Expr{Kind: ir.ExprSelect}, true},
		"ask":                {&ir.Expr{Kind: ir.ExprAsk}, true},
		"retry":              {&ir.Expr{Kind: ir.ExprRetry, Body: one, RetryPolicy: &ir.RetryPolicy{MaxAttempts: 2}}, false},
		"retry with backoff": {&ir.Expr{Kind: ir.ExprRetry, Body: one, RetryPolicy: &ir.RetryPolicy{MaxAttempts: 2, InitialBackoffMS: 5}}, true},
		"nested pure race":   {group(ir.ExprRace, one, call("pure")), false},
		"nested remote race": {group(ir.ExprRace, one, perform), true},
		"deferred effect":    {block(&ir.Stmt{Kind: ir.StmtDeferCompensate, Compensator: "remote"}), true},
		"deferred pure":      {block(&ir.Stmt{Kind: ir.StmtDeferCompensate, Compensator: "pure"}), false},
	} {
		if got := len(ir.ReadyBranches(p, group(ir.ExprRace, tc.branch))) == 0; got != tc.waits {
			t.Errorf("%s: waits = %v, want %v", name, got, tc.waits)
		}
	}
	// Each branch is judged by itself, even when an earlier one reached the same functions.
	mixed := group(ir.ExprQuorum, call("odd"), one, call("even"), call("pure"))
	if got := ir.ReadyBranches(p, mixed); !slices.Equal(got, []int{1, 3}) {
		t.Errorf("declared order: got %v", got)
	}
	mixed.TieBreak = "name"
	if got := ir.ReadyBranches(p, mixed); !slices.Equal(got, []int{3, 1}) {
		t.Errorf("name order: got %v", got)
	}
}
