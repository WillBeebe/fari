package emitgo

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// isFreshSeqExpr reports whether expr definitely evaluates to a freshly allocated slice
// with no pre-existing external aliases to its backing array.
func isFreshSeqExpr(em *emitter, expr *ir.Expr) bool {
	if expr == nil {
		return false
	}
	switch expr.Kind {
	case ir.ExprSeqLit:
		return true
	case ir.ExprCollectionOp:
		switch expr.CollOp {
		case ir.CollSeqSlice, ir.CollSeqConcat, ir.CollSeqReverse,
			ir.CollSeqDistinct, ir.CollSeqSort, ir.CollSeqMap, ir.CollSeqFilter:
			return true
		}
	case ir.ExprCall:
		if fn := em.prog.LookupFunc(expr.Name); fn != nil && fn.Effects.IsPure() && len(fn.Params) == 0 && fn.Body != nil {
			return isFreshSeqExpr(em, fn.Body)
		}
	}
	return false
}

// isLinearAppendFunc reports whether fn is a pure helper that linearly consumes a single Seq
// parameter via CollSeqAppend (optionally matching Result<Seq, _> with Err(_) -> param)
// and returns the updated Seq. Returns the 0-based parameter index and true if safe.
func (e *emitter) isLinearAppendFunc(fn *ir.FuncDecl) (int, bool) {
	if fn == nil || !fn.Effects.IsPure() || fn.Body == nil || fn.Return == nil {
		return -1, false
	}
	rt := e.resolveAlias(fn.Return)
	if rt == nil || rt.Kind != ir.TypeSeq {
		return -1, false
	}
	if e.linearAppendFuncs == nil {
		e.linearAppendFuncs = make(map[string]int)
	}
	if idx, cached := e.linearAppendFuncs[fn.Name]; cached {
		return idx, idx >= 0
	}
	e.linearAppendFuncs[fn.Name] = -1 // guard recursion

	for i, p := range fn.Params {
		pt := e.resolveAlias(p.Type)
		if pt == nil || pt.Kind != ir.TypeSeq {
			continue
		}
		if _, ok := analyzeLinearSeqUse(e, fn.Body, p.Name, -1); ok {
			e.linearAppendFuncs[fn.Name] = i
			return i, true
		}
	}
	return -1, false
}

func (e *emitter) uniqueImplFuncName(name string) string {
	if e.uniqueImplNames == nil {
		e.uniqueImplNames = make(map[string]string)
	}
	if u, ok := e.uniqueImplNames[name]; ok {
		return u
	}
	u := e.allocTopName("f5ImplUnique_"+toSafeFrag(name), false)
	e.uniqueImplNames[name] = u
	return u
}

type seqTailMode int

const (
	seqTailReturn seqTailMode = iota
	seqTailRepeat
	seqTailIgnore
)

type seqLinearChecker struct {
	em          *emitter
	repeatSlot  int // >= 0 for repeat loop analysis, -1 for fold/func return
	boundCounts map[string]int
	linearBinds map[string]bool
}

// analyzeLinearSeqUse checks whether rootName is used strictly linearly inside body
// (read via seq_len/seq_get, consumed via seq_append or a linear-append helper call,
// and threaded linearly to return/break/continue). If safe, returns the set of IR
// variable names that hold unique ownership along the linear chain.
func analyzeLinearSeqUse(em *emitter, body *ir.Expr, rootName string, repeatSlot int) (map[string]bool, bool) {
	if body == nil || rootName == "" {
		return nil, false
	}
	chk := &seqLinearChecker{
		em:          em,
		repeatSlot:  repeatSlot,
		boundCounts: make(map[string]int),
		linearBinds: map[string]bool{rootName: true},
	}
	countBindsInExpr(body, chk.boundCounts)
	if chk.boundCounts[rootName] > 0 {
		// Shadowing the loop/param root name is rejected conservatively.
		return nil, false
	}
	st := seqState{
		active:   map[string]bool{rootName: true},
		consumed: map[string]bool{},
		pending:  map[string]string{},
	}
	mode := seqTailReturn
	if repeatSlot >= 0 {
		mode = seqTailRepeat
	}
	term, ok := chk.checkExpr(body, &st, mode)
	if !ok {
		return nil, false
	}
	_ = term
	return chk.linearBinds, true
}

func countBindsInExpr(e *ir.Expr, counts map[string]int) {
	if e == nil {
		return
	}
	switch e.Kind {
	case ir.ExprLet:
		if e.Name != "" {
			counts[e.Name]++
		}
		countBindsInExpr(e.Value, counts)
		countBindsInExpr(e.Body, counts)
	case ir.ExprBlock:
		for _, st := range e.Stmts {
			if st == nil {
				continue
			}
			switch st.Kind {
			case ir.StmtLet:
				if st.Name != "" {
					counts[st.Name]++
				}
				countBindsInExpr(st.Value, counts)
			case ir.StmtAssign:
				countBindsInExpr(st.Value, counts)
			case ir.StmtExpr, ir.StmtReturn:
				countBindsInExpr(st.Expr, counts)
				countBindsInExpr(st.Value, counts)
			case ir.StmtIf:
				countBindsInExpr(st.Cond, counts)
				for _, ts := range st.Then {
					countBindsInStmt(ts, counts)
				}
				for _, es := range st.Else {
					countBindsInStmt(es, counts)
				}
			case ir.StmtMatch:
				countBindsInExpr(st.Expr, counts)
				countBindsInExpr(st.Value, counts)
				for _, arm := range st.Arms {
					countBindsInPattern(arm.Pattern, counts)
					countBindsInExpr(arm.Guard, counts)
					countBindsInExpr(arm.Body, counts)
				}
			case ir.StmtRepeat:
				for _, bs := range st.Body {
					countBindsInStmt(bs, counts)
				}
			}
		}
		countBindsInExpr(e.Body, counts)
		countBindsInExpr(e.Value, counts)
	case ir.ExprIf:
		countBindsInExpr(e.Cond, counts)
		countBindsInExpr(e.Then, counts)
		countBindsInExpr(e.Else, counts)
	case ir.ExprMatch:
		countBindsInExpr(e.Target, counts)
		countBindsInExpr(e.Value, counts)
		for _, arm := range e.Arms {
			countBindsInPattern(arm.Pattern, counts)
			countBindsInExpr(arm.Guard, counts)
			countBindsInExpr(arm.Body, counts)
		}
	case ir.ExprUnary, ir.ExprCast, ir.ExprOptionSome, ir.ExprResultOk, ir.ExprResultErr,
		ir.ExprPropagate, ir.ExprReturn, ir.ExprBreak, ir.ExprFoldContinue, ir.ExprFoldBreak:
		countBindsInExpr(e.Value, counts)
		for _, a := range e.Args {
			countBindsInExpr(a, counts)
		}
	case ir.ExprBinary:
		countBindsInExpr(e.Left, counts)
		countBindsInExpr(e.Right, counts)
	case ir.ExprField, ir.ExprTupleIndex, ir.ExprOptionIsSome:
		countBindsInExpr(e.Target, counts)
	case ir.ExprOptionUnwrapOr:
		countBindsInExpr(e.Target, counts)
		countBindsInExpr(e.Value, counts)
	case ir.ExprTuple, ir.ExprSeqLit, ir.ExprCall:
		for _, a := range e.Args {
			countBindsInExpr(a, counts)
		}
	case ir.ExprRecord, ir.ExprRecordUpdate, ir.ExprChoice:
		countBindsInExpr(e.Target, counts)
		for _, f := range e.Fields {
			countBindsInExpr(f.Value, counts)
		}
		for _, a := range e.Args {
			countBindsInExpr(a, counts)
		}
	case ir.ExprCollectionOp, ir.ExprStringOp, ir.ExprBytesOp, ir.ExprRegexOp, ir.ExprJsonOp, ir.ExprTimeOp, ir.ExprMillion8Op:
		countBindsInExpr(e.Target, counts)
		countBindsInExpr(e.Value, counts)
		for _, a := range e.Args {
			countBindsInExpr(a, counts)
		}
	case ir.ExprContinue:
		for _, a := range e.Args {
			countBindsInExpr(a, counts)
		}
	case ir.ExprRepeat:
		for _, in := range e.Inits {
			if in.Name != "" {
				counts[in.Name]++
			}
			countBindsInExpr(in.Value, counts)
		}
		countBindsInExpr(e.Body, counts)
	case ir.ExprFold:
		if e.ElemVar != "" {
			counts[e.ElemVar]++
		}
		if e.AccVar != "" {
			counts[e.AccVar]++
		}
		if e.IndexVar != "" {
			counts[e.IndexVar]++
		}
		countBindsInExpr(e.Target, counts)
		countBindsInExpr(e.Init, counts)
		countBindsInExpr(e.Step, counts)
	}
}

func countBindsInStmt(st *ir.Stmt, counts map[string]int) {
	if st == nil {
		return
	}
	if st.Kind == ir.StmtLet && st.Name != "" {
		counts[st.Name]++
	}
	countBindsInExpr(st.Value, counts)
	countBindsInExpr(st.Expr, counts)
	countBindsInExpr(st.Cond, counts)
	for _, s := range st.Then {
		countBindsInStmt(s, counts)
	}
	for _, s := range st.Else {
		countBindsInStmt(s, counts)
	}
	for _, s := range st.Body {
		countBindsInStmt(s, counts)
	}
}

func countBindsInPattern(p *ir.Pattern, counts map[string]int) {
	if p == nil {
		return
	}
	if p.Kind == ir.PatVar && p.Name != "" {
		counts[p.Name]++
	}
	for _, sp := range p.Sub {
		countBindsInPattern(sp, counts)
	}
	for _, fp := range p.Fields {
		countBindsInPattern(fp.Pattern, counts)
	}
}

func cloneStrMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

type seqState struct {
	active   map[string]bool
	consumed map[string]bool
	pending  map[string]string
}

func (s *seqState) clone() *seqState {
	return &seqState{
		active:   cloneBoolMap(s.active),
		consumed: cloneBoolMap(s.consumed),
		pending:  cloneStrMap(s.pending),
	}
}

func (s *seqState) hasPendingFor(v string) bool {
	for _, orig := range s.pending {
		if orig == v {
			return true
		}
	}
	return false
}

func (s *seqState) canConsume(v string) bool {
	return s.active[v] && !s.hasPendingFor(v)
}

func (s *seqState) consume(v string) {
	delete(s.active, v)
	s.consumed[v] = true
}

func (s *seqState) mentionsConsumed(e *ir.Expr) bool {
	if e == nil || len(s.consumed) == 0 {
		return false
	}
	for v := range s.consumed {
		if irExprUsesVar(v, e) {
			return true
		}
	}
	return false
}

func (s *seqState) mentionsAny(e *ir.Expr) bool {
	if e == nil || (len(s.active) == 0 && len(s.consumed) == 0 && len(s.pending) == 0) {
		return false
	}
	for v := range s.active {
		if irExprUsesVar(v, e) {
			return true
		}
	}
	for v := range s.consumed {
		if irExprUsesVar(v, e) {
			return true
		}
	}
	for p := range s.pending {
		if irExprUsesVar(p, e) {
			return true
		}
	}
	return false
}

// checkReadOnlyExpr verifies e only inspects active vars via CollSeqLen / CollSeqGet
// (no use of consumed vars, no escaping, no mutation, no pending Result usage).
func (chk *seqLinearChecker) checkReadOnlyExpr(e *ir.Expr, st *seqState) bool {
	if e == nil {
		return true
	}
	if st.mentionsConsumed(e) {
		return false
	}
	if !st.mentionsAny(e) {
		return true
	}
	switch e.Kind {
	case ir.ExprCollectionOp:
		if e.CollOp == ir.CollSeqLen || e.CollOp == ir.CollSeqGet {
			if e.Target != nil && (e.Target.Kind == ir.ExprVar || e.Target.Kind == ir.ExprMove) {
				if st.active[e.Target.Name] && !st.hasPendingFor(e.Target.Name) {
					return chk.checkReadOnlyArgs(e.Args, st)
				}
			}
			return chk.checkReadOnlyExpr(e.Target, st) && chk.checkReadOnlyArgs(e.Args, st)
		}
		return false
	case ir.ExprUnary, ir.ExprCast, ir.ExprOptionIsSome:
		return chk.checkReadOnlyExpr(e.Value, st) && chk.checkReadOnlyExpr(e.Target, st) && chk.checkReadOnlyArgs(e.Args, st)
	case ir.ExprBinary:
		return chk.checkReadOnlyExpr(e.Left, st) && chk.checkReadOnlyExpr(e.Right, st)
	case ir.ExprTupleIndex, ir.ExprField:
		return chk.checkReadOnlyExpr(e.Target, st)
	case ir.ExprOptionUnwrapOr:
		return chk.checkReadOnlyExpr(e.Target, st) && chk.checkReadOnlyExpr(e.Value, st)
	default:
		return false
	}
}

func (chk *seqLinearChecker) checkReadOnlyArgs(args []*ir.Expr, st *seqState) bool {
	for _, a := range args {
		if !chk.checkReadOnlyExpr(a, st) {
			return false
		}
	}
	return true
}

func (chk *seqLinearChecker) checkExpr(e *ir.Expr, st *seqState, mode seqTailMode) (terminated bool, ok bool) {
	if e == nil {
		return false, true
	}
	if st.mentionsConsumed(e) {
		return false, false
	}
	switch e.Kind {
	case ir.ExprBreak, ir.ExprReturn:
		// Exiting loop/function immediately transfers any live owned vars cleanly,
		// provided no already-consumed var is also referenced (checked above).
		if e.Value != nil {
			for p := range st.pending {
				if irExprUsesVar(p, e.Value) {
					return false, false
				}
			}
		}
		return true, true

	case ir.ExprContinue:
		if chk.repeatSlot < 0 || chk.repeatSlot >= len(e.Args) {
			return false, false
		}
		for i, a := range e.Args {
			if i == chk.repeatSlot {
				if a != nil && (a.Kind == ir.ExprVar || a.Kind == ir.ExprMove) && st.canConsume(a.Name) {
					continue
				}
				if isFreshSeqExpr(chk.em, a) && !st.mentionsAny(a) {
					continue
				}
				return false, false
			}
			if !chk.checkReadOnlyExpr(a, st) {
				return false, false
			}
		}
		return true, true

	case ir.ExprVar, ir.ExprMove:
		if st.consumed[e.Name] {
			return false, false
		}
		if st.active[e.Name] {
			if mode == seqTailReturn && !st.hasPendingFor(e.Name) {
				st.consume(e.Name)
				return false, true
			}
			return false, false
		}
		if _, isPend := st.pending[e.Name]; isPend {
			return false, false
		}
		return false, true

	case ir.ExprIf:
		if !chk.checkReadOnlyExpr(e.Cond, st) {
			return false, false
		}
		tSt := st.clone()
		tTerm, tOK := chk.checkExpr(e.Then, tSt, mode)
		if !tOK {
			return false, false
		}
		if e.Else == nil {
			if !tTerm && st.mentionsAny(e.Then) {
				// Non-terminating one-armed if must not consume or retain active vars.
				return false, false
			}
			return false, true
		}
		eSt := st.clone()
		eTerm, eOK := chk.checkExpr(e.Else, eSt, mode)
		if !eOK {
			return false, false
		}
		return tTerm && eTerm, true

	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		// Special case: matching a pending Result<Seq, Err> from acc.append(x).
		if scrut != nil && (scrut.Kind == ir.ExprVar || scrut.Kind == ir.ExprMove) {
			if origAcc, isPend := st.pending[scrut.Name]; isPend {
				delete(st.pending, scrut.Name)
				st.consumed[scrut.Name] = true
				allTerm := true
				for _, arm := range e.Arms {
					if arm.Guard != nil && !chk.checkReadOnlyExpr(arm.Guard, st) {
						return false, false
					}
					aSt := st.clone()
					switch arm.Pattern.Kind {
					case ir.PatOk:
						aSt.consume(origAcc)
						if len(arm.Pattern.Sub) == 1 && arm.Pattern.Sub[0] != nil && arm.Pattern.Sub[0].Kind == ir.PatVar {
							okVar := arm.Pattern.Sub[0].Name
							if chk.boundCounts[okVar] > 1 {
								return false, false
							}
							aSt.active[okVar] = true
							chk.linearBinds[okVar] = true
						}
					case ir.PatErr, ir.PatWildcard:
						// origAcc remains untouched because capacity check happens before append.
					default:
						return false, false
					}
					armTerm, armOK := chk.checkExpr(arm.Body, aSt, mode)
					if !armOK {
						return false, false
					}
					if !armTerm {
						allTerm = false
					}
				}
				return allTerm && len(e.Arms) > 0, true
			}
		}
		if !chk.checkReadOnlyExpr(scrut, st) {
			return false, false
		}
		allTerm := true
		for _, arm := range e.Arms {
			if arm.Guard != nil && !chk.checkReadOnlyExpr(arm.Guard, st) {
				return false, false
			}
			aSt := st.clone()
			armTerm, armOK := chk.checkExpr(arm.Body, aSt, mode)
			if !armOK {
				return false, false
			}
			if !armTerm {
				allTerm = false
			}
		}
		return allTerm && len(e.Arms) > 0, true

	case ir.ExprLet:
		if st.active[e.Name] || st.consumed[e.Name] || st.pending[e.Name] != "" {
			return false, false
		}
		nextVar, isRes, okBind := chk.checkLinearBindRHS(e.Value, st)
		if !okBind {
			return false, false
		}
		if chk.boundCounts[e.Name] <= 1 {
			if isRes {
				st.pending[e.Name] = nextVar
			} else if nextVar != "" {
				st.active[e.Name] = true
				chk.linearBinds[e.Name] = true
			}
		} else if nextVar != "" || isRes {
			return false, false
		}
		if e.Body == nil {
			return false, mode == seqTailIgnore
		}
		return chk.checkExpr(e.Body, st, mode)

	case ir.ExprBlock:
		for i, stmt := range e.Stmts {
			if stmt == nil {
				continue
			}
			hasTail := e.Body != nil || e.Value != nil
			isLast := i == len(e.Stmts)-1 && !hasTail
			stMode := seqTailIgnore
			if isLast {
				stMode = mode
			}
			switch stmt.Kind {
			case ir.StmtLet:
				if st.active[stmt.Name] || st.consumed[stmt.Name] || st.pending[stmt.Name] != "" {
					return false, false
				}
				nextVar, isRes, okBind := chk.checkLinearBindRHS(stmt.Value, st)
				if !okBind {
					return false, false
				}
				if chk.boundCounts[stmt.Name] <= 1 {
					if isRes {
						st.pending[stmt.Name] = nextVar
					} else if nextVar != "" {
						st.active[stmt.Name] = true
						chk.linearBinds[stmt.Name] = true
					}
				} else if nextVar != "" || isRes {
					return false, false
				}
			case ir.StmtExpr:
				term, ok := chk.checkExpr(stmt.Expr, st, stMode)
				if !ok {
					return false, false
				}
				if term {
					return true, true
				}
			case ir.StmtReturn:
				if st.mentionsConsumed(stmt.Value) {
					return false, false
				}
				for p := range st.pending {
					if irExprUsesVar(p, stmt.Value) {
						return false, false
					}
				}
				return true, true
			case ir.StmtIf:
				if !chk.checkReadOnlyExpr(stmt.Cond, st) {
					return false, false
				}
				if !chk.checkStmtSliceReadOrTerm(stmt.Then, st) || !chk.checkStmtSliceReadOrTerm(stmt.Else, st) {
					return false, false
				}
			default:
				if !chk.checkReadOnlyExpr(stmt.Value, st) || !chk.checkReadOnlyExpr(stmt.Expr, st) || !chk.checkReadOnlyExpr(stmt.Cond, st) {
					return false, false
				}
			}
		}
		tail := e.Body
		if tail == nil {
			tail = e.Value
		}
		if tail != nil {
			return chk.checkExpr(tail, st, mode)
		}
		return false, true

	case ir.ExprCollectionOp:
		if mode == seqTailReturn && e.CollOp == ir.CollSeqAppend && e.Target != nil && (e.Target.Kind == ir.ExprVar || e.Target.Kind == ir.ExprMove) && st.canConsume(e.Target.Name) {
			for _, a := range e.Args {
				if st.mentionsAny(a) {
					return false, false
				}
			}
			st.consume(e.Target.Name)
			return false, true
		}
		if chk.checkReadOnlyExpr(e, st) {
			return false, true
		}
		return false, false

	case ir.ExprCall:
		if mode == seqTailReturn {
			if fn := chk.em.prog.LookupFunc(e.Name); fn != nil {
				if pIdx, okFn := chk.em.isLinearAppendFunc(fn); okFn && pIdx >= 0 && pIdx < len(e.Args) {
					arg := e.Args[pIdx]
					if arg != nil && (arg.Kind == ir.ExprVar || arg.Kind == ir.ExprMove) && st.canConsume(arg.Name) {
						for j, oa := range e.Args {
							if j != pIdx && st.mentionsAny(oa) {
								return false, false
							}
						}
						st.consume(arg.Name)
						return false, true
					}
				}
			}
		}
		return false, !st.mentionsAny(e)

	default:
		if chk.checkReadOnlyExpr(e, st) {
			return false, true
		}
		return false, false
	}
}

func (chk *seqLinearChecker) checkStmtSliceReadOrTerm(stmts []*ir.Stmt, st *seqState) bool {
	sCopy := st.clone()
	for _, stmt := range stmts {
		if stmt == nil {
			continue
		}
		if stmt.Kind == ir.StmtExpr {
			term, ok := chk.checkExpr(stmt.Expr, sCopy, seqTailIgnore)
			if !ok {
				return false
			}
			if term {
				return true
			}
			continue
		}
		if stmt.Kind == ir.StmtReturn {
			return !sCopy.mentionsConsumed(stmt.Value)
		}
		if !chk.checkReadOnlyExpr(stmt.Value, sCopy) || !chk.checkReadOnlyExpr(stmt.Expr, sCopy) || !chk.checkReadOnlyExpr(stmt.Cond, sCopy) {
			return false
		}
	}
	return len(sCopy.active) == len(st.active) && len(sCopy.consumed) == len(st.consumed)
}

// checkLinearBindRHS checks the RHS of `let lhs = rhs`.
// Returns (transferredSeqOrigin, isPendingResult, ok).
func (chk *seqLinearChecker) checkLinearBindRHS(rhs *ir.Expr, st *seqState) (string, bool, bool) {
	if rhs == nil {
		return "", false, true
	}
	if st.mentionsConsumed(rhs) {
		return "", false, false
	}
	if !st.mentionsAny(rhs) {
		return "", false, true
	}
	switch rhs.Kind {
	case ir.ExprCollectionOp:
		if rhs.CollOp == ir.CollSeqAppend && rhs.Target != nil && (rhs.Target.Kind == ir.ExprVar || rhs.Target.Kind == ir.ExprMove) && st.canConsume(rhs.Target.Name) {
			for _, a := range rhs.Args {
				if st.mentionsAny(a) {
					return "", false, false
				}
			}
			orig := rhs.Target.Name
			if rhs.Type != nil && chk.em.resolveAlias(rhs.Type).Kind == ir.TypeResult {
				return orig, true, true
			}
			st.consume(orig)
			return orig, false, true
		}
	case ir.ExprCall:
		if fn := chk.em.prog.LookupFunc(rhs.Name); fn != nil {
			if pIdx, okFn := chk.em.isLinearAppendFunc(fn); okFn && pIdx >= 0 && pIdx < len(rhs.Args) {
				arg := rhs.Args[pIdx]
				if arg != nil && (arg.Kind == ir.ExprVar || arg.Kind == ir.ExprMove) && st.canConsume(arg.Name) {
					for j, oa := range rhs.Args {
						if j != pIdx && st.mentionsAny(oa) {
							return "", false, false
						}
					}
					st.consume(arg.Name)
					return arg.Name, false, true
				}
			}
		}
	case ir.ExprMatch:
		scrut := rhs.Target
		if scrut == nil {
			scrut = rhs.Value
		}
		if scrut != nil && (scrut.Kind == ir.ExprVar || scrut.Kind == ir.ExprMove) {
			if origAcc, isPend := st.pending[scrut.Name]; isPend {
				delete(st.pending, scrut.Name)
				st.consumed[scrut.Name] = true
				for _, arm := range rhs.Arms {
					if arm.Guard != nil && !chk.checkReadOnlyExpr(arm.Guard, st) {
						return "", false, false
					}
					aSt := st.clone()
					var armTarget string
					switch arm.Pattern.Kind {
					case ir.PatOk:
						aSt.consume(origAcc)
						if len(arm.Pattern.Sub) == 1 && arm.Pattern.Sub[0] != nil && arm.Pattern.Sub[0].Kind == ir.PatVar {
							okVar := arm.Pattern.Sub[0].Name
							if chk.boundCounts[okVar] > 1 {
								return "", false, false
							}
							aSt.active[okVar] = true
							chk.linearBinds[okVar] = true
							armTarget = okVar
						}
					case ir.PatErr, ir.PatWildcard:
						armTarget = origAcc
					default:
						return "", false, false
					}
					armTerm, armOK := chk.checkExpr(arm.Body, aSt, seqTailReturn)
					if !armOK {
						return "", false, false
					}
					armOwned := armTerm || (armTarget != "" && !aSt.active[armTarget]) || isFreshSeqExpr(chk.em, arm.Body)
					if !armOwned {
						return "", false, false
					}
				}
				st.consume(origAcc)
				return origAcc, false, true
			}
		}
	case ir.ExprIf:
		if rhs.Else == nil || !chk.checkReadOnlyExpr(rhs.Cond, st) {
			return "", false, false
		}
		origLen := len(st.active)
		tSt := st.clone()
		tTerm, tOK := chk.checkExpr(rhs.Then, tSt, seqTailReturn)
		if !tOK {
			return "", false, false
		}
		eSt := st.clone()
		eTerm, eOK := chk.checkExpr(rhs.Else, eSt, seqTailReturn)
		if !eOK {
			return "", false, false
		}
		consumedAny := false
		for k := range cloneBoolMap(st.active) {
			if !tSt.active[k] || !eSt.active[k] {
				st.consume(k)
				consumedAny = true
			}
		}
		if !consumedAny {
			return "", false, true
		}
		tOwned := tTerm || len(tSt.active) < origLen || isFreshSeqExpr(chk.em, rhs.Then)
		eOwned := eTerm || len(eSt.active) < origLen || isFreshSeqExpr(chk.em, rhs.Else)
		if !tOwned || !eOwned {
			return "", false, false
		}
		return "if_seq", false, true
	}
	if chk.checkReadOnlyExpr(rhs, st) {
		return "", false, true
	}
	return "", false, false
}

func (c *exprCompiler) markIfUniqueBind(b *lexBinding) {
	if b != nil && c.uniqueBindNames != nil && c.uniqueBindNames[b.irName] {
		if c.uniqueSeqVars == nil {
			c.uniqueSeqVars = make(map[string]bool)
		}
		c.uniqueSeqVars[b.goVar] = true
	}
}

func (c *exprCompiler) emitUniqueSeqAppendTo(target string, outT *ir.Type, maxBound uint64, recV, argV string) {
	rt := c.em.resolveAlias(outT)
	isRes := rt != nil && rt.Kind == ir.TypeResult
	var okMin, okMax uint64
	if isRes {
		okT := c.em.resolveAlias(rt.Elem)
		okMin, okMax = okT.Min, okT.Max
	} else if rt != nil {
		okMin, okMax = rt.Min, rt.Max
	}
	mode, helper, checkMin, minVal, limit := planBoundedAssign(isRes, okMin, okMax, maxBound, true)
	if helper != "" {
		c.em.useHelper(helper)
	}
	switch mode {
	case "result":
		if limit == 0 {
			fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n",
				target, c.em.goType(rt.Elem), c.em.goType(rt.Err), c.em.defaultErrExpr(rt.Err, "seq_append capacity exceeded"))
			return
		}
		cond := fmt.Sprintf("uint64(len(%s)) >= uint64(%d)", recV, limit)
		if checkMin && minVal > 0 {
			cond = fmt.Sprintf("uint64(len(%s)) < uint64(%d) || %s", recV, minVal-1, cond)
		}
		fmt.Fprintf(c.out, "if %s {\n", cond)
		fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n",
			target, c.em.goType(rt.Elem), c.em.goType(rt.Err), c.em.defaultErrExpr(rt.Err, "seq_append capacity exceeded"))
		c.out.WriteString("} else {\n")
		fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: f5SeqAppendUnique(%s, %s)}\n",
			target, c.em.goType(rt.Elem), c.em.goType(rt.Err), recV, argV)
		c.out.WriteString("}\n")
	case "trap":
		cond := fmt.Sprintf("uint64(len(%s)) >= uint64(%d)", recV, limit)
		if checkMin && minVal > 0 {
			cond = fmt.Sprintf("uint64(len(%s)) < uint64(%d) || %s", recV, minVal-1, cond)
		}
		fmt.Fprintf(c.out, "if %s { panic(F5TrapError{Code: %q, Message: \"seq_append capacity exceeded\"}) }\n",
			cond, string(ir.ErrBound))
		fmt.Fprintf(c.out, "%s = f5SeqAppendUnique(%s, %s)\n", target, recV, argV)
	default:
		fmt.Fprintf(c.out, "%s = f5SeqAppendUnique(%s, %s)\n", target, recV, argV)
	}
}
