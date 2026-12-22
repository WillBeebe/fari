package main

import (
	"fmt"
	"maps"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/loweropt"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/typeeffectcheck"
)

func runPass3TypeEffect(prog *ir.Program, sum *selfhost.PassAuditSummary) (bool, error) {
	for i := range prog.Functions {
		checked, binOps, skipped, err := runPass3FuncCheck(prog, &prog.Functions[i])
		if err != nil {
			return false, err
		}
		sum.CheckedSymbols += checked
		sum.CheckedBinaryOps += binOps
		sum.SkippedReusableScopeOps += skipped
	}
	return checkProgramCheckpointSerializability(prog)
}

func checkProgramCheckpointSerializability(prog *ir.Program) (bool, error) {
	checkType := func(t *ir.Type) (bool, error) {
		return isTypeTreeSerializable(prog, t, map[string]bool{})
	}
	if prog.StateMachine != nil {
		sm := prog.StateMachine
		for _, t := range []*ir.Type{sm.StateType, sm.Checkpoint.StateType, sm.Checkpoint.EventType} {
			if t == nil {
				continue
			}
			ok, err := checkType(t)
			if err != nil || !ok {
				return false, err
			}
		}
	}
	for _, a := range prog.Actors {
		if a.StateType == nil {
			continue
		}
		ok, err := checkType(a.StateType)
		if err != nil || !ok {
			return false, err
		}
	}
	for _, wf := range prog.Workflows {
		if wf.Checkpoint.StateType == nil {
			continue
		}
		ok, err := checkType(wf.Checkpoint.StateType)
		if err != nil || !ok {
			return false, err
		}
	}
	for _, st := range prog.Stores {
		for _, ent := range st.Entities {
			if ent.ValueType == nil {
				continue
			}
			ok, err := checkType(ent.ValueType)
			if err != nil || !ok {
				return false, err
			}
		}
	}
	return true, nil
}

func isTypeTreeSerializable(prog *ir.Program, t *ir.Type, seen map[string]bool) (bool, error) {
	if t == nil {
		return true, nil
	}
	if t.Kind == ir.TypeNamed {
		if seen[t.Name] {
			return true, nil
		}
		seen[t.Name] = true
		if td := prog.LookupType(t.Name); td != nil && td.Body != nil {
			return isTypeTreeSerializable(prog, td.Body, seen)
		}
		return true, nil
	}
	if t.Kind == ir.TypeChannel {
		return false, nil
	}
	tag, _ := mapTypeTag(prog, t)
	ok, err := typeeffectcheck.TryIsSerializableTag(tag)
	if err != nil {
		return false, fmt.Errorf("selfhost type_effect_check IsSerializableTag(%s) trapped: %w", tag.Tag, err)
	}
	if !ok {
		return false, nil
	}
	for _, sub := range []*ir.Type{t.Elem, t.Key, t.Err, t.Priority} {
		if sub != nil {
			subOK, err := isTypeTreeSerializable(prog, sub, seen)
			if err != nil || !subOK {
				return false, err
			}
		}
	}
	for _, el := range t.Elems {
		subOK, err := isTypeTreeSerializable(prog, el, seen)
		if err != nil || !subOK {
			return false, err
		}
	}
	for _, f := range t.Fields {
		subOK, err := isTypeTreeSerializable(prog, f.Type, seen)
		if err != nil || !subOK {
			return false, err
		}
	}
	for _, v := range t.Variants {
		for _, f := range v.Fields {
			subOK, err := isTypeTreeSerializable(prog, f.Type, seen)
			if err != nil || !subOK {
				return false, err
			}
		}
	}
	return true, nil
}

func runPass5LowerOpt(prog *ir.Program, sum *selfhost.PassAuditSummary) (uint64, error) {
	insts := extractOptInsts(prog)

	const fnvOffset uint64 = 14695981039346656037
	const fnvPrime uint64 = 1099511628211
	combinedChecksum := fnvOffset
	var totalIn, totalFolded, totalDead, totalOut uint64

	if len(insts) == 0 {
		optStats, err := loweropt.TryScheduleAndOptimize(nil)
		if err != nil {
			return 0, fmt.Errorf("selfhost lower_opt ScheduleAndOptimize trapped: %w", err)
		}
		combinedChecksum = optStats.PlanChecksum
	} else {
		for off := 0; off < len(insts); off += 32 {
			end := off + 32
			if end > len(insts) {
				end = len(insts)
			}
			optStats, err := loweropt.TryScheduleAndOptimize(insts[off:end])
			if err != nil {
				return 0, fmt.Errorf("selfhost lower_opt ScheduleAndOptimize trapped: %w", err)
			}
			totalIn += optStats.InputInsts
			totalFolded += optStats.FoldedConsts
			totalDead += optStats.DeadEliminated
			totalOut += optStats.OutputInsts
			combinedChecksum ^= optStats.PlanChecksum
			combinedChecksum *= fnvPrime
		}
	}

	var foldedNodes uint64
	for i := range prog.Functions {
		n, err := foldExprTreeWithLowerOpt(prog.Functions[i].Body)
		if err != nil {
			return 0, err
		}
		foldedNodes += n
	}

	sum.OptInputInsts = totalIn
	sum.OptFoldedConsts = totalFolded
	sum.OptDeadEliminated = totalDead
	sum.OptOutputInsts = totalOut
	sum.OptPlanChecksum = combinedChecksum
	return foldedNodes, nil
}

func foldExprTreeWithLowerOpt(e *ir.Expr) (uint64, error) {
	if e == nil {
		return 0, nil
	}
	var folded uint64
	for _, sub := range []*ir.Expr{e.Target, e.Cond, e.Then, e.Else, e.Value, e.Left, e.Right, e.Body, e.Init, e.Step, e.Closure, e.KeyFn, e.CompArg} {
		n, err := foldExprTreeWithLowerOpt(sub)
		if err != nil {
			return 0, err
		}
		folded += n
	}
	for _, a := range e.Args {
		n, err := foldExprTreeWithLowerOpt(a)
		if err != nil {
			return 0, err
		}
		folded += n
	}
	for _, f := range e.Fields {
		n, err := foldExprTreeWithLowerOpt(f.Value)
		if err != nil {
			return 0, err
		}
		folded += n
	}
	for _, in := range e.Inits {
		n, err := foldExprTreeWithLowerOpt(in.Value)
		if err != nil {
			return 0, err
		}
		folded += n
	}
	for _, arm := range e.Arms {
		n1, err := foldExprTreeWithLowerOpt(arm.Guard)
		if err != nil {
			return 0, err
		}
		n2, err := foldExprTreeWithLowerOpt(arm.Body)
		if err != nil {
			return 0, err
		}
		folded += n1 + n2
	}
	for _, sa := range e.SelectArms {
		for _, sub := range []*ir.Expr{sa.Source, sa.Guard, sa.Body} {
			n, err := foldExprTreeWithLowerOpt(sub)
			if err != nil {
				return 0, err
			}
			folded += n
		}
	}
	for _, br := range e.Branches {
		n, err := foldExprTreeWithLowerOpt(br.Expr)
		if err != nil {
			return 0, err
		}
		folded += n
	}
	for _, st := range e.Stmts {
		n, err := foldStmtTreeWithLowerOpt(st)
		if err != nil {
			return 0, err
		}
		folded += n
	}

	if e.Kind == ir.ExprBinary && e.Type != nil && e.Type.Kind == ir.TypeInt64 &&
		e.Left != nil && e.Right != nil &&
		e.Left.Kind == ir.ExprConst && e.Right.Kind == ir.ExprConst &&
		e.Left.ConstKind == ir.ConstInt && e.Right.ConstKind == ir.ConstInt &&
		(e.Left.Type == nil || e.Left.Type.Kind == ir.TypeInt64) &&
		(e.Right.Type == nil || e.Right.Type.Kind == ir.TypeInt64) {
		var op loweropt.IrOpKind
		foldable := false
		switch e.BinOp {
		case ir.OpAdd:
			op = loweropt.IrOpKind_IrAdd()
			foldable = true
		case ir.OpSub:
			op = loweropt.IrOpKind_IrSub()
			foldable = true
		case ir.OpMul:
			op = loweropt.IrOpKind_IrMul()
			foldable = true
		}
		if foldable {
			res, err := loweropt.TryFoldConstInst(loweropt.IrInst{
				Id:   1,
				Op:   op,
				Lhs:  e.Left.IntVal,
				Rhs:  e.Right.IntVal,
				Live: true,
				Cost: 3,
			})
			if err != nil {
				return 0, fmt.Errorf("selfhost lower_opt FoldConstInst trapped: %w", err)
			}
			if res.Op.Tag == loweropt.IrOpKind_IrConst().Tag {
				e.Kind = ir.ExprConst
				e.ConstKind = ir.ConstInt
				e.IntVal = res.Lhs
				e.BinOp = ""
				e.Left = nil
				e.Right = nil
				e.Overflow = ""
				folded++
			}
		}
	}
	return folded, nil
}

func foldStmtTreeWithLowerOpt(st *ir.Stmt) (uint64, error) {
	if st == nil {
		return 0, nil
	}
	var folded uint64
	for _, sub := range []*ir.Expr{st.Value, st.Expr, st.Cond} {
		n, err := foldExprTreeWithLowerOpt(sub)
		if err != nil {
			return 0, err
		}
		folded += n
	}
	for _, list := range [][]*ir.Stmt{st.Then, st.Else, st.Body} {
		for _, s := range list {
			n, err := foldStmtTreeWithLowerOpt(s)
			if err != nil {
				return 0, err
			}
			folded += n
		}
	}
	for _, arm := range st.Arms {
		n1, err := foldExprTreeWithLowerOpt(arm.Guard)
		if err != nil {
			return 0, err
		}
		n2, err := foldExprTreeWithLowerOpt(arm.Body)
		if err != nil {
			return 0, err
		}
		folded += n1 + n2
	}
	return folded, nil
}

const (
	maxScopeOps     = 128
	reusableSoftCap = 100
)

type symMeta struct {
	symName string
	tag     typeeffectcheck.TypeTag
	bound   uint64
	tracked bool
	skipped bool
}

func isTrackedTag(tag typeeffectcheck.TypeTag) bool {
	return tag.Tag == "TyTicket" || tag.Tag == "TyOnceClosure" || tag.Tag == "TyHostHandle"
}

func inferBindTag(prog *ir.Program, declT *ir.Type, val *ir.Expr) (typeeffectcheck.TypeTag, uint64) {
	if declT != nil {
		return mapTypeTag(prog, declT)
	}
	if val != nil && val.Type != nil {
		return mapTypeTag(prog, val.Type)
	}
	if val != nil && val.Kind == ir.ExprMakeClosure {
		if val.Once {
			return typeeffectcheck.TypeTag_TyOnceClosure(), 0
		}
		return typeeffectcheck.TypeTag_TyClosure(), 0
	}
	return typeeffectcheck.TypeTag_TyUnit(), 0
}

type scopeEmitter struct {
	prog               *ir.Program
	ops                []typeeffectcheck.BindingOp
	syms               map[string]symMeta
	reusableUsed       map[string]bool
	nextSymID          uint64
	skippedReusableOps uint64
	hasTracked         bool
	branchDepth        int
	unframedDepth      int
	closures           [][]typeeffectcheck.BindingOp
	reqEffs            []typeeffectcheck.EffKind
	reqEffSeen         map[string]bool
	binOpsChecked      uint64
	err                error
}

func (w *scopeEmitter) setErr(err error) {
	if w.err == nil && err != nil {
		w.err = err
	}
}

func (w *scopeEmitter) allocSymName(name string) string {
	w.nextSymID++
	suffix := fmt.Sprintf("#%d", w.nextSymID)
	if len(name)+len(suffix) <= 64 {
		return name + suffix
	}
	prefixLen := 64 - 16 - len(suffix)
	if prefixLen < 1 {
		prefixLen = 1
	}
	return name[:prefixLen] + "_" + selfhost.SHA256Hex([]byte(name))[:15] + suffix
}

func (w *scopeEmitter) emit(op typeeffectcheck.BindingOp, critical bool) bool {
	limit := reusableSoftCap
	if critical {
		limit = maxScopeOps
	}
	if len(w.ops) >= limit {
		if critical {
			w.setErr(fmt.Errorf("selfhost type_effect_check scope capacity exceeded (%d ops) while emitting %s", maxScopeOps, op.Tag))
		} else {
			w.skippedReusableOps++
		}
		return false
	}
	w.ops = append(w.ops, op)
	return true
}

func (w *scopeEmitter) recordReqEffect(ef typeeffectcheck.EffKind) {
	if ef.Tag == typeeffectcheck.EffKind_EffPure().Tag {
		return
	}
	if w.reqEffSeen == nil {
		w.reqEffSeen = make(map[string]bool)
	}
	if w.reqEffSeen[ef.Tag] {
		return
	}
	if len(w.reqEffs) >= 16 {
		w.setErr(fmt.Errorf("selfhost type_effect_check effect-set capacity exceeded (>16 distinct effects)"))
		return
	}
	w.reqEffSeen[ef.Tag] = true
	w.reqEffs = append(w.reqEffs, ef)
}

func (w *scopeEmitter) bind(name string, tag typeeffectcheck.TypeTag, bound uint64) {
	if name == "" || name == "_" {
		return
	}
	tracked := isTrackedTag(tag)
	if tracked {
		if w.unframedDepth > 0 {
			w.setErr(fmt.Errorf("selfhost type_effect_check cannot bind tracked variable %q inside unframed branch", name))
			return
		}
		w.hasTracked = true
	}
	norm := w.allocSymName(name)
	critical := tracked || ((tag.Tag == "TySeq" || tag.Tag == "TyMap") && bound == 0)
	if w.emit(typeeffectcheck.BindingOp_BindSym(norm, tag, bound), critical) {
		w.syms[name] = symMeta{symName: norm, tag: tag, bound: bound, tracked: tracked}
	} else if !critical {
		// Shadow any outer binding with a capacity-skipped sentinel so later uses cannot alias outer tracked vars.
		w.syms[name] = symMeta{tag: tag, bound: bound, skipped: true}
	}
}

func (w *scopeEmitter) use(name string) {
	meta, ok := w.syms[name]
	if !ok {
		return
	}
	if meta.skipped {
		w.skippedReusableOps++
		return
	}
	if meta.tracked {
		w.emit(typeeffectcheck.BindingOp_UseSym(meta.symName), true)
		return
	}
	if w.reusableUsed == nil {
		w.reusableUsed = make(map[string]bool)
	}
	if !w.reusableUsed[meta.symName] {
		if w.emit(typeeffectcheck.BindingOp_UseSym(meta.symName), false) {
			w.reusableUsed[meta.symName] = true
		}
	}
}

func unbindPatternNames(pat *ir.Pattern, syms map[string]symMeta) {
	if pat == nil {
		return
	}
	if pat.Kind == ir.PatVar && pat.Name != "" && pat.Name != "_" {
		delete(syms, pat.Name)
	}
	for _, s := range pat.Sub {
		unbindPatternNames(s, syms)
	}
	for _, f := range pat.Fields {
		unbindPatternNames(f.Pattern, syms)
	}
}

func (w *scopeEmitter) emitBranches(runArms []func()) {
	if len(runArms) == 0 || w.err != nil {
		return
	}
	useFrame := w.branchDepth < 4 && len(w.ops)+len(runArms)+1 < maxScopeOps && (w.hasTracked || len(w.ops) < 88)
	if !useFrame && w.hasTracked {
		w.setErr(fmt.Errorf("selfhost type_effect_check cannot unframe branch with tracked linear/affine bindings (depth=%d ops=%d)", w.branchDepth, len(w.ops)))
		return
	}
	saved := maps.Clone(w.syms)
	if useFrame {
		w.branchDepth++
		w.emit(typeeffectcheck.BindingOp_BranchBegin(), true)
	} else {
		w.unframedDepth++
	}
	for i, arm := range runArms {
		if i > 0 && useFrame {
			w.emit(typeeffectcheck.BindingOp_BranchNext(), true)
		}
		w.syms = maps.Clone(saved)
		arm()
		if w.err != nil {
			break
		}
	}
	w.syms = saved
	if useFrame {
		if w.err == nil {
			w.emit(typeeffectcheck.BindingOp_BranchEnd(), true)
		}
		w.branchDepth--
	} else {
		w.unframedDepth--
	}
}

func (w *scopeEmitter) walkStmts(stmts []*ir.Stmt) {
	for _, st := range stmts {
		if st == nil || w.err != nil {
			continue
		}
		switch st.Kind {
		case ir.StmtLet:
			w.walkExpr(st.Value)
			tag, bound := inferBindTag(w.prog, st.Type, st.Value)
			w.bind(st.Name, tag, bound)
		case ir.StmtAssign:
			w.walkExpr(st.Value)
			if meta, ok := w.syms[st.Name]; ok && meta.tracked {
				// Re-bind the existing unique slot to mark the reassigned mutable linear/affine
				// variable unconsumed again while keeping outer-scope and branch-frame alignment.
				w.emit(typeeffectcheck.BindingOp_BindSym(meta.symName, meta.tag, meta.bound), true)
			}
		case ir.StmtExpr:
			w.walkExpr(st.Expr)
		case ir.StmtReturn:
			w.walkExpr(st.Value)
			if w.unframedDepth == 0 {
				w.emit(typeeffectcheck.BindingOp_ReturnScope(), true)
			}
		case ir.StmtIf:
			w.walkExpr(st.Cond)
			w.emitBranches([]func(){func() { w.walkStmts(st.Then) }, func() { w.walkStmts(st.Else) }})
		case ir.StmtMatch:
			w.walkExpr(st.Expr)
			w.walkExpr(st.Value)
			w.walkMatchArms(st.Arms)
		case ir.StmtRepeat:
			saved := maps.Clone(w.syms)
			w.walkStmts(st.Body)
			w.syms = saved
		case ir.StmtDeferCompensate:
			ef := typeeffectcheck.EffKind_EffCompensate()
			w.recordReqEffect(ef)
			w.emit(typeeffectcheck.BindingOp_PerformEff(ef), true)
			w.walkExpr(st.Value)
		}
	}
}

func (w *scopeEmitter) walkMatchArms(arms []ir.MatchArm) {
	fns := make([]func(), len(arms))
	for i, a := range arms {
		arm := a
		fns[i] = func() {
			unbindPatternNames(arm.Pattern, w.syms)
			w.walkExpr(arm.Guard)
			w.walkExpr(arm.Body)
		}
	}
	w.emitBranches(fns)
}

func (w *scopeEmitter) emitNodeEffects(e *ir.Expr) {
	perform := func(ef typeeffectcheck.EffKind) {
		w.recordReqEffect(ef)
		w.emit(typeeffectcheck.BindingOp_PerformEff(ef), true)
	}
	switch e.Kind {
	case ir.ExprPerform:
		perform(mapProgEffect(w.prog, e.Effect))
	case ir.ExprCancel, ir.ExprReconcile, ir.ExprSelect, ir.ExprRace, ir.ExprJoin, ir.ExprQuorum:
		perform(typeeffectcheck.EffKind_EffAwait())
	case ir.ExprCheckpoint, ir.ExprRestore:
		perform(typeeffectcheck.EffKind_EffCheckpoint())
	case ir.ExprSpawn:
		perform(typeeffectcheck.EffKind_EffSpawn())
	case ir.ExprSend:
		perform(typeeffectcheck.EffKind_EffSend())
	case ir.ExprAsk:
		perform(typeeffectcheck.EffKind_EffSend())
		perform(typeeffectcheck.EffKind_EffAwait())
	case ir.ExprDeadline:
		perform(typeeffectcheck.EffKind_EffClock())
	case ir.ExprCompensate:
		perform(typeeffectcheck.EffKind_EffCompensate())
	case ir.ExprCall:
		if callee := w.prog.LookupFunc(e.Name); callee != nil {
			for _, ef := range callee.Effects {
				perform(mapProgEffect(w.prog, ef))
			}
		}
	}
}

func (w *scopeEmitter) checkBinaryExpr(e *ir.Expr) {
	if e == nil || e.Left == nil || e.Right == nil || e.Left.Type == nil || e.Right.Type == nil {
		return
	}
	lt, _ := mapTypeTag(w.prog, e.Left.Type)
	rt, _ := mapTypeTag(w.prog, e.Right.Type)
	var group uint8
	applicable := false
	switch e.BinOp {
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod, ir.OpBitAnd, ir.OpBitOr, ir.OpBitXor:
		if lt.Tag == "TyInt" || lt.Tag == "TyUInt" || rt.Tag == "TyInt" || rt.Tag == "TyUInt" {
			group = 0
			applicable = true
		}
	case ir.OpShl, ir.OpShr:
		// Fari 5 IR allows unsigned shift counts on signed integers (ir/verify_expr.go:1402).
		if rt.Tag == "TyUInt" && (lt.Tag == "TyInt" || lt.Tag == "TyUInt") {
			rt = lt
		}
		group = 0
		applicable = true
	case ir.OpAnd, ir.OpOr:
		group = 1
		applicable = true
	case ir.OpEq, ir.OpNe, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe:
		group = 2
		applicable = true
	}
	if !applicable {
		return
	}
	verdict, err := typeeffectcheck.TryCheckBinaryTypes(group, lt, rt)
	if err != nil {
		w.setErr(fmt.Errorf("selfhost type_effect_check CheckBinaryTypes trapped: %w", err))
		return
	}
	w.binOpsChecked++
	if verdict.Tag != typeeffectcheck.CheckVerdict_CheckOk().Tag {
		w.setErr(fmt.Errorf("selfhost type_effect_check rejected binary op %s (%s, %s) with %s", e.BinOp, lt.Tag, rt.Tag, verdict.Tag))
	}
}

func (w *scopeEmitter) walkExpr(e *ir.Expr) {
	if e == nil || w.err != nil {
		return
	}
	w.emitNodeEffects(e)
	if e.Kind == ir.ExprBinary {
		w.checkBinaryExpr(e)
	}
	switch e.Kind {
	case ir.ExprConst, ir.ExprOptionNone:
		return
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy, ir.ExprDrop:
		w.use(e.Name)
	case ir.ExprLet:
		w.walkExpr(e.Value)
		var declT *ir.Type
		if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
			declT = e.TypeArgs[0]
		} else if e.Body == nil {
			declT = e.Type
		}
		tag, bound := inferBindTag(w.prog, declT, e.Value)
		if e.Body != nil {
			saved := maps.Clone(w.syms)
			w.bind(e.Name, tag, bound)
			w.walkExpr(e.Body)
			w.syms = saved
		} else {
			w.bind(e.Name, tag, bound)
		}
	case ir.ExprBlock:
		saved := maps.Clone(w.syms)
		w.walkStmts(e.Stmts)
		w.walkExpr(e.Body)
		w.walkExpr(e.Value)
		w.syms = saved
	case ir.ExprReturn:
		w.walkExpr(e.Value)
		if w.unframedDepth == 0 {
			w.emit(typeeffectcheck.BindingOp_ReturnScope(), true)
		}
	case ir.ExprIf:
		w.walkExpr(e.Cond)
		w.emitBranches([]func(){func() { w.walkExpr(e.Then) }, func() { w.walkExpr(e.Else) }})
	case ir.ExprMatch:
		w.walkExpr(e.Target)
		w.walkExpr(e.Value)
		w.walkMatchArms(e.Arms)
	case ir.ExprSelect:
		fns := make([]func(), 0, len(e.SelectArms)+1)
		for _, s := range e.SelectArms {
			sa := s
			fns = append(fns, func() {
				w.walkExpr(sa.Source)
				delete(w.syms, sa.BindVar)
				w.walkExpr(sa.Guard)
				w.walkExpr(sa.Body)
			})
		}
		if e.Else != nil {
			fns = append(fns, func() { w.walkExpr(e.Else) })
		}
		w.emitBranches(fns)
	case ir.ExprDeadline:
		w.walkExpr(e.Value)
		if e.Else == nil {
			saved := maps.Clone(w.syms)
			w.walkExpr(e.Body)
			w.syms = saved
		} else {
			w.emitBranches([]func(){func() { w.walkExpr(e.Body) }, func() { w.walkExpr(e.Else) }})
		}
	case ir.ExprMakeClosure:
		for _, c := range e.Captures {
			if meta, ok := w.syms[c.Name]; ok && !meta.skipped {
				w.emit(typeeffectcheck.BindingOp_CaptureInClosure(meta.symName, e.Once), true)
			}
		}
		child := &scopeEmitter{prog: w.prog, syms: make(map[string]symMeta, len(e.Captures)+len(e.Params))}
		for _, c := range e.Captures {
			tag, bound := mapTypeTag(w.prog, c.Type)
			child.bind(c.Name, tag, bound)
		}
		for _, p := range e.Params {
			tag, bound := mapTypeTag(w.prog, p.Type)
			child.bind(p.Name, tag, bound)
		}
		child.walkExpr(e.Body)
		if child.err != nil {
			w.setErr(child.err)
			return
		}
		w.binOpsChecked += child.binOpsChecked
		w.skippedReusableOps += child.skippedReusableOps
		for _, ef := range child.reqEffs {
			w.recordReqEffect(ef)
		}
		w.closures = append(w.closures, child.ops)
		w.closures = append(w.closures, child.closures...)
	case ir.ExprFold:
		w.walkExpr(e.Target)
		w.walkExpr(e.Init)
		saved := maps.Clone(w.syms)
		tagA, bA := inferBindTag(w.prog, nil, e.Init)
		w.bind(e.AccVar, tagA, bA)
		if e.Target != nil && e.Target.Type != nil {
			tagE, bE := mapTypeTag(w.prog, e.Target.Type.Elem)
			w.bind(e.ElemVar, tagE, bE)
		}
		w.walkExpr(e.Step)
		w.syms = saved
	case ir.ExprRepeat:
		for _, init := range e.Inits {
			w.walkExpr(init.Value)
		}
		saved := maps.Clone(w.syms)
		for _, init := range e.Inits {
			tag, bound := inferBindTag(w.prog, init.Type, init.Value)
			w.bind(init.Name, tag, bound)
		}
		w.walkExpr(e.Body)
		w.syms = saved
	default:
		for _, sub := range []*ir.Expr{e.Target, e.Cond, e.Then, e.Else, e.Value, e.Left, e.Right, e.Body, e.Init, e.Step, e.Closure, e.KeyFn, e.CompArg} {
			w.walkExpr(sub)
		}
		for _, a := range e.Args {
			w.walkExpr(a)
		}
		for _, f := range e.Fields {
			w.walkExpr(f.Value)
		}
		for _, br := range e.Branches {
			w.walkExpr(br.Expr)
		}
	}
}

func runPass3FuncCheck(prog *ir.Program, fn *ir.FuncDecl) (uint64, uint64, uint64, error) {
	if len(fn.Effects) > 16 {
		return 0, 0, 0, fmt.Errorf("selfhost type_effect_check capacity exceeded: fn %q declares %d effects (>16)", fn.Name, len(fn.Effects))
	}
	declEffs := make([]typeeffectcheck.EffKind, 0, len(fn.Effects))
	for _, ef := range fn.Effects {
		declEffs = append(declEffs, mapProgEffect(prog, ef))
	}
	w := &scopeEmitter{prog: prog, syms: make(map[string]symMeta, len(fn.Params)+8)}
	for _, p := range fn.Params {
		tag, bound := mapTypeTag(prog, p.Type)
		w.bind(p.Name, tag, bound)
	}
	w.walkExpr(fn.Body)
	if w.err != nil {
		return 0, 0, 0, fmt.Errorf("fn %q: %w", fn.Name, w.err)
	}
	effVerdict, err := typeeffectcheck.TryCheckEffectSubset(declEffs, w.reqEffs)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("selfhost type_effect_check CheckEffectSubset trapped on fn %q: %w", fn.Name, err)
	}
	if effVerdict.Tag != typeeffectcheck.CheckVerdict_CheckOk().Tag {
		return 0, 0, 0, fmt.Errorf("selfhost type_effect_check effect subset rejected fn %q with %s", fn.Name, effVerdict.Tag)
	}
	tc, err := typeeffectcheck.TryCheckScopeOps(declEffs, w.ops)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("selfhost type_effect_check CheckScopeOps trapped on fn %q: %w", fn.Name, err)
	}
	if tc.Verdict.Tag != typeeffectcheck.CheckVerdict_CheckOk().Tag {
		return 0, 0, 0, fmt.Errorf("selfhost type_effect_check rejected fn %q with %s", fn.Name, tc.Verdict.Tag)
	}
	checked := tc.CheckedSyms
	for _, clOps := range w.closures {
		ctc, err := typeeffectcheck.TryCheckScopeOps(declEffs, clOps)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("selfhost type_effect_check CheckScopeOps trapped on closure in fn %q: %w", fn.Name, err)
		}
		if ctc.Verdict.Tag != typeeffectcheck.CheckVerdict_CheckOk().Tag {
			return 0, 0, 0, fmt.Errorf("selfhost type_effect_check rejected closure in fn %q with %s", fn.Name, ctc.Verdict.Tag)
		}
		checked += ctc.CheckedSyms
	}
	return checked, w.binOpsChecked, w.skippedReusableOps, nil
}

func extractOptInsts(prog *ir.Program) []loweropt.IrInst {
	insts := make([]loweropt.IrInst, 0, 32)
	var nextID uint32 = 1
	for _, fn := range prog.Functions {
		ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
			if e == nil {
				return false
			}
			switch e.Kind {
			case ir.ExprBinary:
				if e.Left != nil && e.Right != nil && e.Left.Kind == ir.ExprConst && e.Right.Kind == ir.ExprConst &&
					e.Left.ConstKind == ir.ConstInt && e.Right.ConstKind == ir.ConstInt {
					op := loweropt.IrOpKind_IrCopy()
					switch e.BinOp {
					case ir.OpAdd:
						op = loweropt.IrOpKind_IrAdd()
					case ir.OpSub:
						op = loweropt.IrOpKind_IrSub()
					case ir.OpMul:
						op = loweropt.IrOpKind_IrMul()
					}
					insts = append(insts, loweropt.IrInst{Id: nextID, Op: op, Lhs: e.Left.IntVal, Rhs: e.Right.IntVal, Live: true, Cost: 3})
					nextID++
				}
			case ir.ExprConst:
				switch e.ConstKind {
				case ir.ConstInt:
					insts = append(insts, loweropt.IrInst{Id: nextID, Op: loweropt.IrOpKind_IrConst(), Lhs: e.IntVal, Live: true, Cost: 1})
					nextID++
				case ir.ConstUInt:
					insts = append(insts, loweropt.IrInst{Id: nextID, Op: loweropt.IrOpKind_IrConst(), Lhs: int64(e.UintVal), Live: true, Cost: 1})
					nextID++
				case ir.ConstBool:
					var bv int64
					if e.BoolVal {
						bv = 1
					}
					insts = append(insts, loweropt.IrInst{Id: nextID, Op: loweropt.IrOpKind_IrConst(), Lhs: bv, Live: true, Cost: 1})
					nextID++
				}
			}
			return true
		})
		insts = append(insts, loweropt.IrInst{
			Id:   nextID,
			Op:   loweropt.IrOpKind_IrRet(),
			Lhs:  int64(len(fn.Params)),
			Live: true,
			Cost: 2,
		})
		nextID++
	}
	return insts
}

func mapProgEffect(prog *ir.Program, name string) typeeffectcheck.EffKind {
	if prog != nil {
		if ef := prog.LookupEffect(name); ef != nil && ef.Kind != "" {
			return mapEffKind(ef.Kind)
		}
	}
	return mapEffKind(ir.EffectKind(name))
}

var effKindMap = map[ir.EffectKind]func() typeeffectcheck.EffKind{
	ir.EffPure:       typeeffectcheck.EffKind_EffPure,
	ir.EffFail:       typeeffectcheck.EffKind_EffFail,
	ir.EffAwait:      typeeffectcheck.EffKind_EffAwait,
	ir.EffClock:      typeeffectcheck.EffKind_EffClock,
	ir.EffRand:       typeeffectcheck.EffKind_EffRand,
	ir.EffStore:      typeeffectcheck.EffKind_EffStore,
	ir.EffSpawn:      typeeffectcheck.EffKind_EffSpawn,
	ir.EffSend:       typeeffectcheck.EffKind_EffSend,
	ir.EffSupervise:  typeeffectcheck.EffKind_EffSupervise,
	ir.EffCompensate: typeeffectcheck.EffKind_EffCompensate,
	ir.EffCheckpoint: typeeffectcheck.EffKind_EffCheckpoint,
	ir.EffPresent:    typeeffectcheck.EffKind_EffPresent,
	ir.EffStream:     typeeffectcheck.EffKind_EffStream,
}

func mapEffKind(ef ir.EffectKind) typeeffectcheck.EffKind {
	if fn, ok := effKindMap[ef]; ok {
		return fn()
	}
	return typeeffectcheck.EffKind_EffExternal()
}

func mapTypeTag(prog *ir.Program, t *ir.Type) (typeeffectcheck.TypeTag, uint64) {
	return mapTypeTagDepth(prog, t, 0)
}

func mapTypeTagDepth(prog *ir.Program, t *ir.Type, depth int) (typeeffectcheck.TypeTag, uint64) {
	if t == nil || depth > 8 {
		return typeeffectcheck.TypeTag_TyUnit(), 0
	}
	if t.Kind == ir.TypeNamed && prog != nil {
		if td := prog.LookupType(t.Name); td != nil && td.Body != nil {
			return mapTypeTagDepth(prog, td.Body, depth+1)
		}
	}
	switch t.Kind {
	case ir.TypeUnit:
		return typeeffectcheck.TypeTag_TyUnit(), 0
	case ir.TypeBool:
		return typeeffectcheck.TypeTag_TyBool(), 0
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return typeeffectcheck.TypeTag_TyInt(), 0
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return typeeffectcheck.TypeTag_TyUInt(), 0
	case ir.TypeUtf8:
		return typeeffectcheck.TypeTag_TyUtf8(), t.Max
	case ir.TypeBytes:
		return typeeffectcheck.TypeTag_TyBytes(), t.Max
	case ir.TypeSeq:
		return typeeffectcheck.TypeTag_TySeq(), t.Max
	case ir.TypeMap:
		return typeeffectcheck.TypeTag_TyMap(), t.Max
	case ir.TypeHostHandle:
		return typeeffectcheck.TypeTag_TyHostHandle(), 0
	case ir.TypeTicket:
		return typeeffectcheck.TypeTag_TyTicket(), 0
	case ir.TypeClosure:
		if t.Once {
			return typeeffectcheck.TypeTag_TyOnceClosure(), 0
		}
		return typeeffectcheck.TypeTag_TyClosure(), 0
	case ir.TypeChoice:
		return typeeffectcheck.TypeTag_TyChoice(), 0
	default:
		return typeeffectcheck.TypeTag_TyRecord(), 0
	}
}
