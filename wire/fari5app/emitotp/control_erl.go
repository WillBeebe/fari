package emitotp

import (
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func wrapPrelude(pre []string, res string) string {
	if len(pre) == 0 {
		return res
	}
	parts := make([]string, 0, len(pre)+1)
	parts = append(parts, pre...)
	parts = append(parts, res)
	return "begin\n        " + strings.Join(parts, ",\n        ") + "\n    end"
}

type savedBinding struct {
	prevVar  string
	hadVar   bool
	prevType *ir.Type
	hadType  bool
}

type localScope struct {
	restores map[string]savedBinding
	loopPops []func()
}

type loopShadowEntry struct {
	frameIdx int
	name     string
}

func newLocalScope(capHint int) *localScope {
	return &localScope{restores: make(map[string]savedBinding, capHint)}
}

func (e *emitter) pushLoopShadows(names ...string) func() {
	if len(e.loopStack) == 0 || len(names) == 0 {
		return nil
	}
	var added []loopShadowEntry
	for _, name := range names {
		if name == "" {
			continue
		}
		cur, hasCur := e.vars[name]
		if !hasCur {
			continue
		}
		for i := range e.loopStack {
			fr := &e.loopStack[i]
			if fr.shadowed != nil {
				if _, exists := fr.shadowed[name]; exists {
					continue
				}
			}
			if fr.shadowed == nil {
				fr.shadowed = make(map[string]string, 4)
			}
			fr.shadowed[name] = cur
			added = append(added, loopShadowEntry{frameIdx: i, name: name})
		}
	}
	if len(added) == 0 {
		return nil
	}
	return func() {
		for _, ent := range added {
			if ent.frameIdx < len(e.loopStack) {
				delete(e.loopStack[ent.frameIdx].shadowed, ent.name)
			}
		}
	}
}

func (e *emitter) pushLoopShadowsMap(names map[string]bool) func() {
	if len(e.loopStack) == 0 || len(names) == 0 {
		return nil
	}
	list := make([]string, 0, len(names))
	for name, ok := range names {
		if ok && name != "" {
			list = append(list, name)
		}
	}
	return e.pushLoopShadows(list...)
}

func (e *emitter) saveLocalShadow(sc *localScope, name string) {
	if sc == nil {
		return
	}
	if _, exists := sc.restores[name]; !exists {
		pv, hv := e.vars[name]
		pt, ht := e.varTypes[name]
		sc.restores[name] = savedBinding{prevVar: pv, hadVar: hv, prevType: pt, hadType: ht}
	}
	if pop := e.pushLoopShadows(name); pop != nil {
		sc.loopPops = append(sc.loopPops, pop)
	}
}

func (e *emitter) restoreLocalShadows(sc *localScope) {
	if sc == nil {
		return
	}
	for i := len(sc.loopPops) - 1; i >= 0; i-- {
		if sc.loopPops[i] != nil {
			sc.loopPops[i]()
		}
	}
	for name, sb := range sc.restores {
		if sb.hadVar {
			e.vars[name] = sb.prevVar
		} else {
			delete(e.vars, name)
		}
		if sb.hadType {
			e.varTypes[name] = sb.prevType
		} else {
			delete(e.varTypes, name)
		}
	}
}

// --- Static outer-variable assignment analysis ---

func patternBoundVars(p *ir.Pattern, dst map[string]bool) {
	if p == nil {
		return
	}
	switch p.Kind {
	case ir.PatVar:
		if p.Name != "" {
			dst[p.Name] = true
		}
	case ir.PatTuple, ir.PatSome, ir.PatOk, ir.PatErr, ir.PatJsonPresence:
		for _, s := range p.Sub {
			patternBoundVars(s, dst)
		}
	case ir.PatRecord:
		for _, f := range p.Fields {
			patternBoundVars(f.Pattern, dst)
		}
	case ir.PatChoice:
		for _, s := range p.Sub {
			patternBoundVars(s, dst)
		}
		for _, f := range p.Fields {
			patternBoundVars(f.Pattern, dst)
		}
	}
}

func cloneShadowMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		if v {
			out[k] = true
		}
	}
	return out
}

func collectAssignedStmts(stmts []*ir.Stmt, shadowed map[string]bool, out map[string]bool) map[string]bool {
	sh := cloneShadowMap(shadowed)
	for _, st := range stmts {
		if st == nil {
			continue
		}
		switch st.Kind {
		case ir.StmtLet:
			collectAssignedExpr(st.Value, sh, out)
			if st.Name != "" {
				sh[st.Name] = true
			}
		case ir.StmtAssign:
			collectAssignedExpr(st.Value, sh, out)
			if st.Name != "" && !sh[st.Name] {
				out[st.Name] = true
			}
		case ir.StmtExpr:
			collectAssignedExpr(st.Expr, sh, out)
		case ir.StmtReturn:
			collectAssignedExpr(st.Value, sh, out)
		case ir.StmtIf:
			collectAssignedExpr(st.Cond, sh, out)
			collectAssignedStmts(st.Then, sh, out)
			collectAssignedStmts(st.Else, sh, out)
		case ir.StmtMatch:
			scrut := st.Expr
			if scrut == nil {
				scrut = st.Value
			}
			collectAssignedExpr(scrut, sh, out)
			collectAssignedArms(st.Arms, sh, out)
		case ir.StmtRepeat:
			collectAssignedStmts(st.Body, sh, out)
		case ir.StmtDeferCompensate:
			collectAssignedExpr(st.Value, sh, out)
		}
	}
	return sh
}

func collectAssignedArms(arms []ir.MatchArm, shadowed map[string]bool, out map[string]bool) {
	for _, arm := range arms {
		armSh := cloneShadowMap(shadowed)
		patternBoundVars(arm.Pattern, armSh)
		collectAssignedExpr(arm.Guard, armSh, out)
		collectAssignedExpr(arm.Body, armSh, out)
	}
}

func collectAssignedExpr(ex *ir.Expr, shadowed map[string]bool, out map[string]bool) {
	if ex == nil {
		return
	}
	switch ex.Kind {
	case ir.ExprBlock:
		sh := collectAssignedStmts(ex.Stmts, shadowed, out)
		collectAssignedExpr(ex.Body, sh, out)
		collectAssignedExpr(ex.Value, sh, out)
	case ir.ExprLet:
		collectAssignedExpr(ex.Value, shadowed, out)
		sh := cloneShadowMap(shadowed)
		if ex.Name != "" {
			sh[ex.Name] = true
		}
		collectAssignedExpr(ex.Body, sh, out)
	case ir.ExprIf:
		collectAssignedExpr(ex.Cond, shadowed, out)
		collectAssignedExpr(ex.Then, shadowed, out)
		collectAssignedExpr(ex.Else, shadowed, out)
	case ir.ExprMatch:
		scrut := ex.Target
		if scrut == nil {
			scrut = ex.Value
		}
		collectAssignedExpr(scrut, shadowed, out)
		collectAssignedArms(ex.Arms, shadowed, out)
	case ir.ExprFold:
		collectAssignedExpr(ex.Target, shadowed, out)
		for _, a := range ex.Args {
			collectAssignedExpr(a, shadowed, out)
		}
		collectAssignedExpr(ex.Init, shadowed, out)
		sh := cloneShadowMap(shadowed)
		if ex.ElemVar != "" {
			sh[ex.ElemVar] = true
		}
		if ex.AccVar != "" {
			sh[ex.AccVar] = true
		}
		if ex.IndexVar != "" {
			sh[ex.IndexVar] = true
		}
		collectAssignedExpr(ex.Step, sh, out)
	case ir.ExprRepeat:
		sh := cloneShadowMap(shadowed)
		for _, in := range ex.Inits {
			collectAssignedExpr(in.Value, sh, out)
			if in.Name != "" {
				sh[in.Name] = true
			}
		}
		collectAssignedExpr(ex.Body, sh, out)
	case ir.ExprMakeClosure:
		for _, c := range ex.Captures {
			collectAssignedExpr(c.Value, shadowed, out)
		}
		// Closures capture by value; assignments inside closure bodies target closure-local bindings only.
	case ir.ExprSelect:
		for _, arm := range ex.SelectArms {
			collectAssignedExpr(arm.Source, shadowed, out)
			armSh := cloneShadowMap(shadowed)
			if arm.BindVar != "" {
				armSh[arm.BindVar] = true
			}
			collectAssignedExpr(arm.Guard, armSh, out)
			collectAssignedExpr(arm.Body, armSh, out)
		}
		collectAssignedExpr(ex.Else, shadowed, out)
	default:
		collectAssignedExpr(ex.Target, shadowed, out)
		collectAssignedExpr(ex.Value, shadowed, out)
		collectAssignedExpr(ex.Left, shadowed, out)
		collectAssignedExpr(ex.Right, shadowed, out)
		collectAssignedExpr(ex.Cond, shadowed, out)
		collectAssignedExpr(ex.Then, shadowed, out)
		collectAssignedExpr(ex.Else, shadowed, out)
		collectAssignedExpr(ex.Body, shadowed, out)
		collectAssignedExpr(ex.Init, shadowed, out)
		collectAssignedExpr(ex.Step, shadowed, out)
		collectAssignedExpr(ex.CompArg, shadowed, out)
		collectAssignedExpr(ex.Closure, shadowed, out)
		collectAssignedExpr(ex.KeyFn, shadowed, out)
		for _, a := range ex.Args {
			collectAssignedExpr(a, shadowed, out)
		}
		for _, f := range ex.Fields {
			collectAssignedExpr(f.Value, shadowed, out)
		}
		for _, br := range ex.Branches {
			collectAssignedExpr(br.Expr, shadowed, out)
		}
	}
}

func firstOuterAssignInStmts(stmts []*ir.Stmt, shadowed map[string]bool) (string, ir.Span, bool, map[string]bool) {
	sh := cloneShadowMap(shadowed)
	for _, st := range stmts {
		if st == nil {
			continue
		}
		switch st.Kind {
		case ir.StmtLet:
			if name, sp, ok := firstOuterAssignInExpr(st.Value, sh); ok {
				return name, sp, true, sh
			}
			if st.Name != "" {
				sh[st.Name] = true
			}
		case ir.StmtAssign:
			if name, sp, ok := firstOuterAssignInExpr(st.Value, sh); ok {
				return name, sp, true, sh
			}
			if st.Name != "" && !sh[st.Name] {
				return st.Name, st.Span, true, sh
			}
		case ir.StmtExpr:
			if name, sp, ok := firstOuterAssignInExpr(st.Expr, sh); ok {
				return name, sp, true, sh
			}
		case ir.StmtReturn, ir.StmtDeferCompensate:
			if name, sp, ok := firstOuterAssignInExpr(st.Value, sh); ok {
				return name, sp, true, sh
			}
		case ir.StmtIf:
			if name, sp, ok := firstOuterAssignInExpr(st.Cond, sh); ok {
				return name, sp, true, sh
			}
			if name, sp, ok, _ := firstOuterAssignInStmts(st.Then, sh); ok {
				return name, sp, true, sh
			}
			if name, sp, ok, _ := firstOuterAssignInStmts(st.Else, sh); ok {
				return name, sp, true, sh
			}
		case ir.StmtMatch:
			scrut := st.Expr
			if scrut == nil {
				scrut = st.Value
			}
			if name, sp, ok := firstOuterAssignInExpr(scrut, sh); ok {
				return name, sp, true, sh
			}
			for _, arm := range st.Arms {
				armSh := cloneShadowMap(sh)
				patternBoundVars(arm.Pattern, armSh)
				if name, sp, ok := firstOuterAssignInExpr(arm.Guard, armSh); ok {
					return name, sp, true, sh
				}
				if name, sp, ok := firstOuterAssignInExpr(arm.Body, armSh); ok {
					return name, sp, true, sh
				}
			}
		case ir.StmtRepeat:
			if name, sp, ok, _ := firstOuterAssignInStmts(st.Body, sh); ok {
				return name, sp, true, sh
			}
		}
	}
	return "", ir.Span{}, false, sh
}

func firstOuterAssignInExpr(ex *ir.Expr, shadowed map[string]bool) (string, ir.Span, bool) {
	if ex == nil {
		return "", ir.Span{}, false
	}
	switch ex.Kind {
	case ir.ExprBlock:
		name, sp, ok, sh := firstOuterAssignInStmts(ex.Stmts, shadowed)
		if ok {
			return name, sp, true
		}
		if name, sp, ok := firstOuterAssignInExpr(ex.Body, sh); ok {
			return name, sp, true
		}
		return firstOuterAssignInExpr(ex.Value, sh)
	case ir.ExprLet:
		if name, sp, ok := firstOuterAssignInExpr(ex.Value, shadowed); ok {
			return name, sp, true
		}
		sh := cloneShadowMap(shadowed)
		if ex.Name != "" {
			sh[ex.Name] = true
		}
		return firstOuterAssignInExpr(ex.Body, sh)
	case ir.ExprMatch:
		scrut := ex.Target
		if scrut == nil {
			scrut = ex.Value
		}
		if name, sp, ok := firstOuterAssignInExpr(scrut, shadowed); ok {
			return name, sp, true
		}
		for _, arm := range ex.Arms {
			armSh := cloneShadowMap(shadowed)
			patternBoundVars(arm.Pattern, armSh)
			if name, sp, ok := firstOuterAssignInExpr(arm.Guard, armSh); ok {
				return name, sp, true
			}
			if name, sp, ok := firstOuterAssignInExpr(arm.Body, armSh); ok {
				return name, sp, true
			}
		}
		return "", ir.Span{}, false
	case ir.ExprFold:
		if name, sp, ok := firstOuterAssignInExpr(ex.Target, shadowed); ok {
			return name, sp, true
		}
		for _, a := range ex.Args {
			if name, sp, ok := firstOuterAssignInExpr(a, shadowed); ok {
				return name, sp, true
			}
		}
		if name, sp, ok := firstOuterAssignInExpr(ex.Init, shadowed); ok {
			return name, sp, true
		}
		sh := cloneShadowMap(shadowed)
		if ex.ElemVar != "" {
			sh[ex.ElemVar] = true
		}
		if ex.AccVar != "" {
			sh[ex.AccVar] = true
		}
		if ex.IndexVar != "" {
			sh[ex.IndexVar] = true
		}
		return firstOuterAssignInExpr(ex.Step, sh)
	case ir.ExprRepeat:
		sh := cloneShadowMap(shadowed)
		for _, in := range ex.Inits {
			if name, sp, ok := firstOuterAssignInExpr(in.Value, sh); ok {
				return name, sp, true
			}
			if in.Name != "" {
				sh[in.Name] = true
			}
		}
		return firstOuterAssignInExpr(ex.Body, sh)
	case ir.ExprMakeClosure:
		for _, c := range ex.Captures {
			if name, sp, ok := firstOuterAssignInExpr(c.Value, shadowed); ok {
				return name, sp, true
			}
		}
		return "", ir.Span{}, false
	case ir.ExprSelect:
		for _, arm := range ex.SelectArms {
			if name, sp, ok := firstOuterAssignInExpr(arm.Source, shadowed); ok {
				return name, sp, true
			}
			armSh := cloneShadowMap(shadowed)
			if arm.BindVar != "" {
				armSh[arm.BindVar] = true
			}
			if name, sp, ok := firstOuterAssignInExpr(arm.Guard, armSh); ok {
				return name, sp, true
			}
			if name, sp, ok := firstOuterAssignInExpr(arm.Body, armSh); ok {
				return name, sp, true
			}
		}
		return firstOuterAssignInExpr(ex.Else, shadowed)
	default:
		for _, sub := range []*ir.Expr{ex.Target, ex.Value, ex.Left, ex.Right, ex.Cond, ex.Then, ex.Else, ex.Body, ex.Init, ex.Step, ex.CompArg, ex.Closure, ex.KeyFn} {
			if name, sp, ok := firstOuterAssignInExpr(sub, shadowed); ok {
				return name, sp, true
			}
		}
		for _, a := range ex.Args {
			if name, sp, ok := firstOuterAssignInExpr(a, shadowed); ok {
				return name, sp, true
			}
		}
		for _, f := range ex.Fields {
			if name, sp, ok := firstOuterAssignInExpr(f.Value, shadowed); ok {
				return name, sp, true
			}
		}
		for _, br := range ex.Branches {
			if name, sp, ok := firstOuterAssignInExpr(br.Expr, shadowed); ok {
				return name, sp, true
			}
		}
		return "", ir.Span{}, false
	}
}

func (e *emitter) filterOuterMuts(raw map[string]bool) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	for name := range raw {
		if _, ok := e.vars[name]; ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func (e *emitter) assignedOuterVarsExpr(ex *ir.Expr, shadowed map[string]bool) []string {
	raw := make(map[string]bool)
	collectAssignedExpr(ex, shadowed, raw)
	return e.filterOuterMuts(raw)
}

func (e *emitter) assignedOuterVarsStmts(stmts []*ir.Stmt) []string {
	raw := make(map[string]bool)
	collectAssignedStmts(stmts, nil, raw)
	return e.filterOuterMuts(raw)
}

func (e *emitter) assignedOuterVarsArms(arms []ir.MatchArm) []string {
	raw := make(map[string]bool)
	collectAssignedArms(arms, nil, raw)
	return e.filterOuterMuts(raw)
}

func (e *emitter) mutVarExprs(muts []string) []string {
	out := make([]string, len(muts))
	for i, name := range muts {
		out[i] = e.vars[name]
	}
	return out
}

func (e *emitter) mutVarExprsShadowed(muts []string, outerVars map[string]string, shadowed map[string]bool) []string {
	out := make([]string, len(muts))
	for i, name := range muts {
		if shadowed[name] {
			out[i] = outerVars[name]
		} else {
			out[i] = e.vars[name]
		}
	}
	return out
}

// --- Blocks, Statements, Branches, Loops, Pattern Matching ---

func (e *emitter) blockExpr(ex *ir.Expr, tail bool, pre *[]string) string {
	sc := newLocalScope(len(ex.Stmts))
	for _, st := range ex.Stmts {
		e.emitStmt(st, pre, sc)
	}
	res := "ok"
	if ex.Body != nil {
		res = e.emitExpr(ex.Body, tail, pre)
	} else if ex.Value != nil {
		res = e.emitExpr(ex.Value, tail, pre)
	}
	e.restoreLocalShadows(sc)
	return res
}

func (e *emitter) emitStmtList(stmts []*ir.Stmt, pre *[]string) {
	sc := newLocalScope(len(stmts))
	for _, st := range stmts {
		e.emitStmt(st, pre, sc)
	}
	e.restoreLocalShadows(sc)
}

func (e *emitter) emitStmt(st *ir.Stmt, pre *[]string, sc *localScope) {
	if st == nil {
		return
	}
	switch st.Kind {
	case ir.StmtLet:
		rhs := e.emitExpr(st.Value, false, pre)
		e.saveLocalShadow(sc, st.Name)
		v := e.bind(st.Name)
		if st.Type != nil {
			e.varTypes[st.Name] = st.Type
		} else if vt := e.exprTypeOf(st.Value); vt != nil {
			e.varTypes[st.Name] = vt
		}
		*pre = append(*pre, fmt.Sprintf("%s = %s", v, rhs))
	case ir.StmtAssign:
		rhs := e.emitExpr(st.Value, false, pre)
		v := e.bind(st.Name)
		*pre = append(*pre, fmt.Sprintf("%s = %s", v, rhs))
	case ir.StmtExpr:
		res := e.emitExpr(st.Expr, false, pre)
		if res != "" && res != "ok" {
			*pre = append(*pre, res)
		}
	case ir.StmtReturn:
		e.earlyRet = true
		v := "ok"
		if st.Value != nil {
			v = e.emitExpr(st.Value, false, pre)
		}
		*pre = append(*pre, fmt.Sprintf("throw({fari_return, %s})", v))
	case ir.StmtIf:
		e.stmtIf(st, pre)
	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		_ = e.matchExpr(scrut, st.Arms, true, false, pre)
	case ir.StmtRepeat:
		e.stmtRepeat(st, pre)
	case ir.StmtBreak:
		*pre = append(*pre, e.emitBreak(st.Label, "ok"))
	case ir.StmtContinue:
		*pre = append(*pre, e.emitContinue(st.Label, nil, pre))
	case ir.StmtDeferCompensate:
		compCall := e.compensatorCall(st.Compensator, st.Value, st.Span, pre)
		*pre = append(*pre, fmt.Sprintf("fari_push_comp(fun() -> %s end)", compCall))
	default:
		*pre = append(*pre, e.fail(st.Span, "unsupported statement kind %q", st.Kind))
	}
}

func (e *emitter) stmtIf(st *ir.Stmt, pre *[]string) {
	cond := e.emitExpr(st.Cond, false, pre)
	raw := make(map[string]bool)
	collectAssignedStmts(st.Then, nil, raw)
	collectAssignedStmts(st.Else, nil, raw)
	muts := e.filterOuterMuts(raw)

	preVars := maps.Clone(e.vars)
	preTypes := maps.Clone(e.varTypes)

	var thenPre []string
	e.emitStmtList(st.Then, &thenPre)
	thenMuts := e.mutVarExprs(muts)

	e.vars = maps.Clone(preVars)
	e.varTypes = maps.Clone(preTypes)
	var elsePre []string
	e.emitStmtList(st.Else, &elsePre)
	elseMuts := e.mutVarExprs(muts)

	e.vars = preVars
	e.varTypes = preTypes

	if len(muts) == 0 {
		*pre = append(*pre, fmt.Sprintf("case %s of true -> %s; false -> %s end",
			cond, wrapPrelude(thenPre, "ok"), wrapPrelude(elsePre, "ok")))
		return
	}
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	thenRet := "{" + strings.Join(thenMuts, ", ") + "}"
	elseRet := "{" + strings.Join(elseMuts, ", ") + "}"
	*pre = append(*pre, fmt.Sprintf("{%s} = case %s of true -> %s; false -> %s end",
		strings.Join(outMuts, ", "), cond, wrapPrelude(thenPre, thenRet), wrapPrelude(elsePre, elseRet)))
}

func (e *emitter) ifExpr(condExpr, thenExpr, elseExpr *ir.Expr, tail bool, pre *[]string) string {
	cond := e.emitExpr(condExpr, false, pre)
	raw := make(map[string]bool)
	collectAssignedExpr(thenExpr, nil, raw)
	collectAssignedExpr(elseExpr, nil, raw)
	muts := e.filterOuterMuts(raw)

	preVars := maps.Clone(e.vars)
	preTypes := maps.Clone(e.varTypes)
	branchTail := tail && len(muts) == 0

	var thenPre []string
	thenRes := e.emitExpr(thenExpr, branchTail, &thenPre)
	thenMuts := e.mutVarExprs(muts)

	e.vars = maps.Clone(preVars)
	e.varTypes = maps.Clone(preTypes)
	var elsePre []string
	elseRes := "ok"
	if elseExpr != nil {
		elseRes = e.emitExpr(elseExpr, branchTail, &elsePre)
	}
	elseMuts := e.mutVarExprs(muts)

	e.vars = preVars
	e.varTypes = preTypes

	if len(muts) == 0 {
		return fmt.Sprintf("case %s of true -> %s; false -> %s end",
			cond, wrapPrelude(thenPre, thenRes), wrapPrelude(elsePre, elseRes))
	}
	resVar := e.freshVar("IfR")
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	thenRet := fmt.Sprintf("{%s, %s}", thenRes, strings.Join(thenMuts, ", "))
	elseRet := fmt.Sprintf("{%s, %s}", elseRes, strings.Join(elseMuts, ", "))
	*pre = append(*pre, fmt.Sprintf("{%s, %s} = case %s of true -> %s; false -> %s end",
		resVar, strings.Join(outMuts, ", "), cond, wrapPrelude(thenPre, thenRet), wrapPrelude(elsePre, elseRet)))
	return resVar
}

func isIrrefutablePattern(p *ir.Pattern, rangeGuards []string) bool {
	if len(rangeGuards) > 0 {
		return false
	}
	if p == nil {
		return true
	}
	return p.Kind == ir.PatWildcard || p.Kind == ir.PatVar
}

func (e *emitter) matchExpr(scrut *ir.Expr, arms []ir.MatchArm, isStmt bool, tail bool, pre *[]string) string {
	sv := e.emitExpr(scrut, false, pre)
	scrutVar := e.freshVar("Scrut")
	*pre = append(*pre, fmt.Sprintf("%s = %s", scrutVar, sv))
	scrutType := e.resolveType(e.exprTypeOf(scrut))

	muts := e.assignedOuterVarsArms(arms)
	preVars := maps.Clone(e.vars)
	preTypes := maps.Clone(e.varTypes)
	allowTail := !isStmt && tail && len(muts) == 0

	caseCode := e.emitMatchArms(scrutVar, scrutType, arms, 0, isStmt, allowTail, muts, preVars, preTypes)
	e.vars = preVars
	e.varTypes = preTypes

	if len(muts) == 0 {
		if isStmt {
			*pre = append(*pre, fmt.Sprintf("_ = %s", caseCode))
			return "ok"
		}
		return caseCode
	}
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	if isStmt {
		*pre = append(*pre, fmt.Sprintf("{%s} = %s", strings.Join(outMuts, ", "), caseCode))
		return "ok"
	}
	resVar := e.freshVar("MatchR")
	*pre = append(*pre, fmt.Sprintf("{%s, %s} = %s", resVar, strings.Join(outMuts, ", "), caseCode))
	return resVar
}

func (e *emitter) emitMatchArms(scrutVar string, scrutType *ir.Type, arms []ir.MatchArm, idx int, isStmt bool, allowTail bool, muts []string, curVars map[string]string, curTypes map[string]*ir.Type) string {
	if idx >= len(arms) {
		return fmt.Sprintf("erlang:error({case_clause, %s})", scrutVar)
	}
	arm := arms[idx]
	if arm.Guard != nil {
		e.vars = maps.Clone(curVars)
		e.varTypes = maps.Clone(curTypes)
		patBound := make(map[string]bool)
		patternBoundVars(arm.Pattern, patBound)
		popLoop := e.pushLoopShadowsMap(patBound)
		var rangeGuards []string
		pat := e.pattern(arm.Pattern, scrutType, &rangeGuards)
		rangeWhen := ""
		if len(rangeGuards) > 0 {
			rangeWhen = " when " + strings.Join(rangeGuards, ", ")
		}

		var guardPre []string
		guardVal := e.emitExpr(arm.Guard, false, &guardPre)
		afterGuardMuts := e.mutVarExprsShadowed(muts, curVars, patBound)

		var bodyPre []string
		bodyRes := e.emitExpr(arm.Body, allowTail, &bodyPre)
		bodyMuts := e.mutVarExprsShadowed(muts, curVars, patBound)
		armOut := e.formatMatchArmOut(bodyPre, bodyRes, isStmt, muts, bodyMuts)
		if popLoop != nil {
			popLoop()
		}

		// Build continuation fun for subsequent arms, threading muts in case guard mutated an outer var.
		nextVars := maps.Clone(curVars)
		nextParams := make([]string, len(muts))
		for i, name := range muts {
			pv := e.freshVar(name)
			nextParams[i] = pv
			nextVars[name] = pv
		}
		restCode := e.emitMatchArms(scrutVar, scrutType, arms, idx+1, isStmt, allowTail, muts, nextVars, curTypes)
		nextFnVar := e.freshVar("NextArm")
		preGuardArgs := make([]string, len(muts))
		for i, name := range muts {
			preGuardArgs[i] = curVars[name]
		}

		guardCase := fmt.Sprintf("case %s of true -> %s; false -> %s(%s) end",
			guardVal, armOut, nextFnVar, strings.Join(afterGuardMuts, ", "))
		matchedClause := fmt.Sprintf("%s%s -> %s", pat, rangeWhen, wrapPrelude(guardPre, guardCase))
		clauses := []string{matchedClause}
		if !isIrrefutablePattern(arm.Pattern, rangeGuards) {
			clauses = append(clauses, fmt.Sprintf("_ -> %s(%s)", nextFnVar, strings.Join(preGuardArgs, ", ")))
		}
		return fmt.Sprintf("begin\n        %s = fun(%s) -> %s end,\n        case %s of\n            %s\n        end\n    end",
			nextFnVar, strings.Join(nextParams, ", "), restCode, scrutVar, strings.Join(clauses, ";\n            "))
	}

	// Collect contiguous run of unguarded arms into one standard Erlang case.
	var clauses []string
	nextIdx := idx
	hitIrrefutable := false
	for nextIdx < len(arms) && arms[nextIdx].Guard == nil {
		curArm := arms[nextIdx]
		e.vars = maps.Clone(curVars)
		e.varTypes = maps.Clone(curTypes)
		patBound := make(map[string]bool)
		patternBoundVars(curArm.Pattern, patBound)
		popLoop := e.pushLoopShadowsMap(patBound)
		var rangeGuards []string
		pat := e.pattern(curArm.Pattern, scrutType, &rangeGuards)
		rangeWhen := ""
		if len(rangeGuards) > 0 {
			rangeWhen = " when " + strings.Join(rangeGuards, ", ")
		}
		var bodyPre []string
		bodyRes := e.emitExpr(curArm.Body, allowTail, &bodyPre)
		bodyMuts := e.mutVarExprsShadowed(muts, curVars, patBound)
		armOut := e.formatMatchArmOut(bodyPre, bodyRes, isStmt, muts, bodyMuts)
		if popLoop != nil {
			popLoop()
		}
		clauses = append(clauses, fmt.Sprintf("%s%s -> %s", pat, rangeWhen, armOut))
		nextIdx++
		if isIrrefutablePattern(curArm.Pattern, rangeGuards) {
			hitIrrefutable = true
			break
		}
	}
	if !hitIrrefutable && nextIdx < len(arms) {
		restCode := e.emitMatchArms(scrutVar, scrutType, arms, nextIdx, isStmt, allowTail, muts, curVars, curTypes)
		clauses = append(clauses, fmt.Sprintf("_ -> %s", restCode))
	}
	return fmt.Sprintf("case %s of\n        %s\n    end", scrutVar, strings.Join(clauses, ";\n        "))
}

func (e *emitter) formatMatchArmOut(bodyPre []string, bodyRes string, isStmt bool, muts []string, bodyMuts []string) string {
	if len(muts) == 0 {
		if isStmt {
			if bodyRes != "" && bodyRes != "ok" {
				bodyPre = append(bodyPre, bodyRes)
			}
			return wrapPrelude(bodyPre, "ok")
		}
		return wrapPrelude(bodyPre, bodyRes)
	}
	if isStmt {
		if bodyRes != "" && bodyRes != "ok" {
			bodyPre = append(bodyPre, bodyRes)
		}
		return wrapPrelude(bodyPre, "{"+strings.Join(bodyMuts, ", ")+"}")
	}
	return wrapPrelude(bodyPre, fmt.Sprintf("{%s, %s}", bodyRes, strings.Join(bodyMuts, ", ")))
}

func (e *emitter) pattern(p *ir.Pattern, expectedType *ir.Type, guards *[]string) string {
	if p == nil {
		return "_"
	}
	expT := e.resolveType(expectedType)
	switch p.Kind {
	case ir.PatWildcard:
		return "_"
	case ir.PatVar:
		if expectedType != nil {
			e.varTypes[p.Name] = expectedType
		} else {
			delete(e.varTypes, p.Name)
		}
		return e.bind(p.Name)
	case ir.PatConst:
		return e.constExpr(p.Const)
	case ir.PatRange:
		v := e.freshVar("Rng")
		*guards = append(*guards, fmt.Sprintf("%s >= %s", v, e.constExpr(p.Low)), fmt.Sprintf("%s =< %s", v, e.constExpr(p.High)))
		return v
	case ir.PatTuple:
		ps := make([]string, len(p.Sub))
		for i, s := range p.Sub {
			var elemT *ir.Type
			if expT != nil && expT.Kind == ir.TypeTuple && i < len(expT.Elems) {
				elemT = expT.Elems[i]
			}
			ps[i] = e.pattern(s, elemT, guards)
		}
		return "{" + strings.Join(ps, ", ") + "}"
	case ir.PatRecord:
		recT := expT
		if (recT == nil || recT.Kind != ir.TypeRecord) && p.TypeName != "" {
			if r := e.resolveType(e.types[p.TypeName]); r != nil && r.Kind == ir.TypeRecord {
				recT = r
			}
		}
		fieldTypes := make(map[string]*ir.Type)
		if recT != nil && recT.Kind == ir.TypeRecord {
			for _, df := range recT.Fields {
				fieldTypes[df.Name] = df.Type
			}
		}
		fs := make([]string, len(p.Fields))
		for i, f := range p.Fields {
			fs[i] = fmt.Sprintf("%s := %s", otpAtom(f.Name), e.pattern(f.Pattern, fieldTypes[f.Name], guards))
		}
		return "#{" + strings.Join(fs, ", ") + "}"
	case ir.PatSome:
		var innerT *ir.Type
		if expT != nil && expT.Kind == ir.TypeOption {
			innerT = expT.Elem
		}
		sub := "_"
		if len(p.Sub) > 0 {
			sub = e.pattern(p.Sub[0], innerT, guards)
		}
		return fmt.Sprintf("{some, %s}", sub)
	case ir.PatNone:
		return "none"
	case ir.PatOk:
		var innerT *ir.Type
		if expT != nil && expT.Kind == ir.TypeResult {
			innerT = expT.Elem
		}
		sub := "_"
		if len(p.Sub) > 0 {
			sub = e.pattern(p.Sub[0], innerT, guards)
		}
		return fmt.Sprintf("{ok, %s}", sub)
	case ir.PatErr:
		var errT *ir.Type
		if expT != nil && expT.Kind == ir.TypeResult {
			errT = expT.Err
		}
		sub := "_"
		if len(p.Sub) > 0 {
			sub = e.pattern(p.Sub[0], errT, guards)
		}
		return fmt.Sprintf("{err, %s}", sub)
	case ir.PatJsonPresence:
		switch p.JsonState {
		case ir.JsonMissing:
			return "missing"
		case ir.JsonNull:
			return "null"
		default:
			var innerT *ir.Type
			if expT != nil && expT.Kind == ir.TypeJsonPresence {
				innerT = expT.Elem
			}
			sub := "_"
			if len(p.Sub) > 0 {
				sub = e.pattern(p.Sub[0], innerT, guards)
			}
			return fmt.Sprintf("{value, %s}", sub)
		}
	case ir.PatChoice:
		ordered, foundVariant := e.choiceVariantFields(p.TypeName, expT, p.Name)
		if len(p.Sub) == 0 && len(p.Fields) == 0 {
			if foundVariant && len(ordered) > 0 {
				parts := make([]string, len(ordered)+1)
				parts[0] = otpAtom(p.Name)
				for i := range ordered {
					parts[i+1] = "_"
				}
				return "{" + strings.Join(parts, ", ") + "}"
			}
			return otpAtom(p.Name)
		}
		if len(p.Sub) > 0 {
			parts := make([]string, 0, len(p.Sub)+1)
			parts = append(parts, otpAtom(p.Name))
			for i, s := range p.Sub {
				var ft *ir.Type
				if i < len(ordered) {
					ft = ordered[i].Type
				}
				parts = append(parts, e.pattern(s, ft, guards))
			}
			return "{" + strings.Join(parts, ", ") + "}"
		}
		// Named choice fields: map strictly by declared variant field order, filling omitted fields with '_'.
		if !foundVariant {
			return e.fail(p.Span, "choice pattern %q with named fields could not resolve variant field layout", p.Name)
		}
		fPatByName := make(map[string]*ir.Pattern, len(p.Fields))
		for _, f := range p.Fields {
			fPatByName[f.Name] = f.Pattern
		}
		parts := make([]string, 0, len(ordered)+1)
		parts = append(parts, otpAtom(p.Name))
		for _, decl := range ordered {
			if subP, ok := fPatByName[decl.Name]; ok {
				parts = append(parts, e.pattern(subP, decl.Type, guards))
			} else {
				parts = append(parts, "_")
			}
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return e.fail(p.Span, "unsupported pattern kind %q", p.Kind)
	}
}

func (e *emitter) stmtRepeat(st *ir.Stmt, pre *[]string) {
	muts := e.assignedOuterVarsStmts(st.Body)
	preMutVals := e.mutVarExprs(muts)
	preVars := maps.Clone(e.vars)
	preTypes := maps.Clone(e.varTypes)

	e.loopStack = append(e.loopStack, loopFrame{
		label:    st.Label,
		mutNames: muts,
	})
	defer func() {
		e.loopStack = e.loopStack[:len(e.loopStack)-1]
	}()

	mutParamVars := make([]string, len(muts))
	for i, name := range muts {
		mutParamVars[i] = e.bind(name)
	}
	var bodyPre []string
	e.emitStmtList(st.Body, &bodyPre)
	endMuts := e.mutVarExprs(muts)
	bodyOut := wrapPrelude(bodyPre, fmt.Sprintf("{fari_iter, ok, [], [%s]}", strings.Join(endMuts, ", ")))

	e.vars = preVars
	e.varTypes = preTypes

	call := fmt.Sprintf("fari_repeat_state([], [%s], fun([], [%s]) -> %s end, %d, %s, true)",
		strings.Join(preMutVals, ", "), strings.Join(mutParamVars, ", "), bodyOut, st.MaxIters, otpAtom(st.Label))
	if len(muts) == 0 {
		*pre = append(*pre, fmt.Sprintf("_ = %s", call))
		return
	}
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	*pre = append(*pre, fmt.Sprintf("{_, [%s]} = %s", strings.Join(outMuts, ", "), call))
}

func (e *emitter) repeatExpr(ex *ir.Expr, pre *[]string) string {
	initShadow := make(map[string]bool, len(ex.Inits))
	initNames := make([]string, len(ex.Inits))
	initVals := make([]string, len(ex.Inits))
	initScope := newLocalScope(len(ex.Inits))
	for i, in := range ex.Inits {
		valExpr := e.emitExpr(in.Value, false, pre)
		initNames[i] = in.Name
		initShadow[in.Name] = true
		e.saveLocalShadow(initScope, in.Name)
		iv := e.bind(in.Name)
		if in.Type != nil {
			e.varTypes[in.Name] = in.Type
		} else if vt := e.exprTypeOf(in.Value); vt != nil {
			e.varTypes[in.Name] = vt
		}
		*pre = append(*pre, fmt.Sprintf("%s = %s", iv, valExpr))
		initVals[i] = iv
	}
	e.restoreLocalShadows(initScope)

	muts := e.assignedOuterVarsExpr(ex.Body, initShadow)
	preMutVals := e.mutVarExprs(muts)
	preVars := maps.Clone(e.vars)
	preTypes := maps.Clone(e.varTypes)

	popInitLoop := e.pushLoopShadows(initNames...)
	e.loopStack = append(e.loopStack, loopFrame{
		label:     ex.Label,
		initNames: initNames,
		mutNames:  muts,
	})
	defer func() {
		if popInitLoop != nil {
			popInitLoop()
		}
		e.loopStack = e.loopStack[:len(e.loopStack)-1]
	}()

	initParamVars := make([]string, len(ex.Inits))
	for i, in := range ex.Inits {
		initParamVars[i] = e.bind(in.Name)
		if in.Type != nil {
			e.varTypes[in.Name] = in.Type
		} else if vt := e.exprTypeOf(in.Value); vt != nil {
			e.varTypes[in.Name] = vt
		}
	}
	mutParamVars := make([]string, len(muts))
	for i, name := range muts {
		mutParamVars[i] = e.bind(name)
	}

	var bodyPre []string
	bodyRes := e.emitExpr(ex.Body, false, &bodyPre)
	endInits := make([]string, len(initNames))
	for i, name := range initNames {
		endInits[i] = e.vars[name]
	}
	endMuts := e.mutVarExprs(muts)
	bodyOut := wrapPrelude(bodyPre, fmt.Sprintf("{fari_iter, %s, [%s], [%s]}",
		bodyRes, strings.Join(endInits, ", "), strings.Join(endMuts, ", ")))

	e.vars = preVars
	e.varTypes = preTypes

	isUnit := true
	if rt := e.resolveType(ex.Type); rt != nil && rt.Kind != ir.TypeUnit {
		isUnit = false
	}
	call := fmt.Sprintf("fari_repeat_state([%s], [%s], fun([%s], [%s]) -> %s end, %d, %s, %t)",
		strings.Join(initVals, ", "), strings.Join(preMutVals, ", "),
		strings.Join(initParamVars, ", "), strings.Join(mutParamVars, ", "),
		bodyOut, ex.MaxIters, otpAtom(ex.Label), isUnit)
	resVar := e.freshVar("RepR")
	if len(muts) == 0 {
		*pre = append(*pre, fmt.Sprintf("{%s, _} = %s", resVar, call))
		return resVar
	}
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	*pre = append(*pre, fmt.Sprintf("{%s, [%s]} = %s", resVar, strings.Join(outMuts, ", "), call))
	return resVar
}

func (e *emitter) findLoopFrame(label string) (*loopFrame, bool) {
	for i := len(e.loopStack) - 1; i >= 0; i-- {
		if label == "" || e.loopStack[i].label == label {
			return &e.loopStack[i], true
		}
	}
	return nil, false
}

func (e *emitter) loopVarExpr(frame *loopFrame, name string) string {
	if frame != nil && frame.shadowed != nil {
		if v, ok := frame.shadowed[name]; ok {
			return v
		}
	}
	return e.vars[name]
}

func (e *emitter) emitBreak(label, valExpr string) string {
	frame, ok := e.findLoopFrame(label)
	if !ok {
		return fmt.Sprintf("throw({fari_loop_break, %s, %s, []})", otpAtom(label), valExpr)
	}
	curMuts := make([]string, len(frame.mutNames))
	for i, name := range frame.mutNames {
		curMuts[i] = e.loopVarExpr(frame, name)
	}
	return fmt.Sprintf("throw({fari_loop_break, %s, %s, [%s]})", otpAtom(label), valExpr, strings.Join(curMuts, ", "))
}

func (e *emitter) emitContinue(label string, argExprs []*ir.Expr, pre *[]string) string {
	explicitArgs := make([]string, len(argExprs))
	for i, a := range argExprs {
		explicitArgs[i] = e.emitExpr(a, false, pre)
	}
	frame, ok := e.findLoopFrame(label)
	if !ok {
		return fmt.Sprintf("throw({fari_loop_continue, %s, [%s], []})", otpAtom(label), strings.Join(explicitArgs, ", "))
	}
	nextInits := make([]string, len(frame.initNames))
	for i, name := range frame.initNames {
		if i < len(explicitArgs) {
			nextInits[i] = explicitArgs[i]
		} else {
			nextInits[i] = e.loopVarExpr(frame, name)
		}
	}
	curMuts := make([]string, len(frame.mutNames))
	for i, name := range frame.mutNames {
		curMuts[i] = e.loopVarExpr(frame, name)
	}
	return fmt.Sprintf("throw({fari_loop_continue, %s, [%s], [%s]})",
		otpAtom(label), strings.Join(nextInits, ", "), strings.Join(curMuts, ", "))
}

func (e *emitter) foldExpr(ex *ir.Expr, pre *[]string) string {
	collExpr := ex.Target
	if collExpr == nil && len(ex.Args) > 0 {
		collExpr = ex.Args[0]
	}
	collV := e.emitExpr(collExpr, false, pre)
	initV := e.emitExpr(ex.Init, false, pre)

	elName := ex.ElemVar
	if elName == "" {
		elName = "_el"
	}
	accName := ex.AccVar
	if accName == "" {
		accName = "_acc"
	}
	stepShadow := map[string]bool{elName: true, accName: true}
	if ex.IndexVar != "" {
		stepShadow[ex.IndexVar] = true
	}
	muts := e.assignedOuterVarsExpr(ex.Step, stepShadow)
	preMutVals := e.mutVarExprs(muts)

	outer := maps.Clone(e.vars)
	outerT := maps.Clone(e.varTypes)
	popLoop := e.pushLoopShadows(elName, accName, ex.IndexVar)
	elVar := e.bind(elName)
	accVar := e.bind(accName)
	if ct := e.resolveType(e.exprTypeOf(collExpr)); ct != nil && ct.Elem != nil {
		e.varTypes[elName] = ct.Elem
	} else {
		delete(e.varTypes, elName)
	}
	if it := e.exprTypeOf(ex.Init); it != nil {
		e.varTypes[accName] = it
	} else {
		delete(e.varTypes, accName)
	}
	idxVar := "_"
	if ex.IndexVar != "" {
		idxVar = e.bind(ex.IndexVar)
		e.varTypes[ex.IndexVar] = ir.TUInt64()
	}

	if len(muts) == 0 {
		var stepPre []string
		stepRes := e.emitExpr(ex.Step, false, &stepPre)
		if popLoop != nil {
			popLoop()
		}
		e.vars = outer
		e.varTypes = outerT
		nextV := e.freshVar("NextAcc")
		finalV := e.freshVar("FinalAcc")
		plainV := e.freshVar("PlainAcc")
		stepBody := wrapPrelude(stepPre, fmt.Sprintf("case %s of {continue, %s} -> {continue, %s}; {break, %s} -> {break, %s}; %s -> {continue, %s} end",
			stepRes, nextV, nextV, finalV, finalV, plainV, plainV))
		stepFn := fmt.Sprintf("fun(%s, %s, %s) -> %s end", elVar, accVar, idxVar, stepBody)
		return fmt.Sprintf("fari_fold(%s, %s, %s, %d)", collV, initV, stepFn, ex.MaxSteps)
	}

	mutParamVars := make([]string, len(muts))
	for i, name := range muts {
		mutParamVars[i] = e.bind(name)
	}
	var stepPre []string
	stepRes := e.emitExpr(ex.Step, false, &stepPre)
	endMuts := e.mutVarExprs(muts)
	if popLoop != nil {
		popLoop()
	}
	e.vars = outer
	e.varTypes = outerT

	nextV := e.freshVar("NextAcc")
	finalV := e.freshVar("FinalAcc")
	plainV := e.freshVar("PlainAcc")
	endMutTuple := strings.Join(endMuts, ", ")
	stepBody := wrapPrelude(stepPre, fmt.Sprintf("case %s of {continue, %s} -> {continue, {%s, %s}}; {break, %s} -> {break, {%s, %s}}; %s -> {continue, {%s, %s}} end",
		stepRes, nextV, nextV, endMutTuple, finalV, finalV, endMutTuple, plainV, plainV, endMutTuple))
	stepFn := fmt.Sprintf("fun(%s, {%s, %s}, %s) -> %s end",
		elVar, accVar, strings.Join(mutParamVars, ", "), idxVar, stepBody)
	initPack := fmt.Sprintf("{%s, %s}", initV, strings.Join(preMutVals, ", "))
	resVar := e.freshVar("FoldR")
	outMuts := make([]string, len(muts))
	for i, name := range muts {
		outMuts[i] = e.bind(name)
	}
	*pre = append(*pre, fmt.Sprintf("{%s, %s} = fari_fold(%s, %s, %s, %d)",
		resVar, strings.Join(outMuts, ", "), collV, initPack, stepFn, ex.MaxSteps))
	return resVar
}
