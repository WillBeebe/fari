package ir

import (
	"fmt"
	"slices"
	"strings"
)

// ReadyBranches returns the indices of the race or quorum branches that never
// wait for anything outside the program, in the order they count as finished.
//
// Such branches all finish at the same moment, so a race or quorum takes them
// first, in declared order (or by name when TieBreak is "name"). Every other
// branch depends on a host, a timer or another actor and counts when it arrives.
// Backends must follow this order so that a result does not depend on scheduling.
func ReadyBranches(p *Program, e *Expr) []int {
	ready := []int{}
	for i, br := range e.Branches {
		if w := (waitAnalysis{prog: p, visited: map[string]bool{}}); !w.expr(br.Expr) {
			ready = append(ready, i)
		}
	}
	if e.TieBreak == "name" {
		slices.SortStableFunc(ready, func(a, b int) int {
			return strings.Compare(e.Branches[a].Name, e.Branches[b].Name)
		})
	}
	return ready
}

// QuorumFailure is the message of the error a failed quorum returns.
func QuorumFailure(e *Expr) string {
	return fmt.Sprintf("quorum K=%d/%d failed", e.Quorum, len(e.Branches))
}

// waitAnalysis looks for an operation that may wait in everything one branch can
// reach. It errs towards finding one.
type waitAnalysis struct {
	prog    *Program
	visited map[string]bool // functions already searched for this branch
}

func (w waitAnalysis) expr(e *Expr) bool {
	waits := false
	WalkExpr(e, func(x *Expr) bool {
		waits = waits || w.node(x)
		return !waits
	})
	return waits
}

func (w waitAnalysis) node(e *Expr) bool {
	switch e.Kind {
	case ExprPerform:
		// Performing an effect for a ticket only records the request.
		t := w.resolve(e.Type)
		return t == nil || t.Kind != TypeTicket
	case ExprReconcile, ExprSend, ExprAsk, ExprSelect:
		return true
	case ExprRetry:
		return e.RetryPolicy != nil && e.RetryPolicy.InitialBackoffMS > 0
	case ExprCall:
		return w.fn(e.Name)
	case ExprCallClosure:
		if e.Target == nil {
			return true
		}
		t := w.resolve(e.Target.Type)
		return t == nil || slices.ContainsFunc(t.Effects, func(name string) bool {
			return name != string(EffFail) && name != string(EffClock) && name != string(EffRand)
		})
	case ExprCompensate:
		return w.fn(e.Compensator)
	case ExprBlock:
		return w.stmts(e.Stmts)
	}
	return false
}

// stmts finds deferred compensators, which WalkExpr does not visit.
func (w waitAnalysis) stmts(list []*Stmt) bool {
	return slices.ContainsFunc(list, func(st *Stmt) bool {
		return st != nil && (st.Kind == StmtDeferCompensate && w.fn(st.Compensator) ||
			w.stmts(st.Then) || w.stmts(st.Else) || w.stmts(st.Body))
	})
}

func (w waitAnalysis) fn(name string) bool {
	if w.visited[name] {
		return false
	}
	w.visited[name] = true
	f := w.prog.LookupFunc(name)
	return f == nil || w.expr(f.Body)
}

func (w waitAnalysis) resolve(t *Type) *Type {
	for range maxWalkDepth {
		if t == nil || t.Kind != TypeNamed {
			return t
		}
		d := w.prog.LookupType(t.Name)
		if d == nil {
			return nil
		}
		t = d.Body
	}
	return nil
}
