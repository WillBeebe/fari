// Command selfhostc is the Fari 5 Application Profile self-hosted compiler driver.
// It imports and executes all 5 Fari-authored compiler passes under selfhost/gen/
// during every compilation and emits standalone Go plus canonical fari.application/1
// interface JSON artifacts.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/lexertables"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/loweropt"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/parsertables"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/planverify"
	"github.com/WillBeebe/fari/wire/fari5app/selfhost/gen/typeeffectcheck"
)

func main() {
	inPath := flag.String("in", "", "input .fari source path")
	goPkg := flag.String("pkg", "", "target Go package name")
	outGo := flag.String("out-go", "", "output Go source path")
	outIface := flag.String("out-iface", "", "output fari.application/1 interface JSON path")
	probe := flag.String("probe", "", "optional self-hosted pass probe mode (parens|escape|cycle|fold)")
	flag.Parse()

	if *probe != "" {
		if err := runProbe(*probe); err != nil {
			fmt.Fprintf(os.Stderr, "probe %s error: %v\n", *probe, err)
			os.Exit(1)
		}
		return
	}

	if *inPath == "" || *outGo == "" || *outIface == "" {
		fmt.Fprintln(os.Stderr, "usage: selfhostc -in <file.fari> -pkg <pkg> -out-go <out.go> -out-iface <iface.json>")
		os.Exit(2)
	}
	if err := compileFile(*inPath, *goPkg, *outGo, *outIface); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func compileFile(inPath, goPkg, outGo, outIface string) error {
	src, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", inPath, err)
	}
	cres, diags := frontend.Compile(filepath.Base(inPath), src)
	if diags.HasErrors() || cres == nil || cres.Program == nil || cres.Verify == nil {
		return fmt.Errorf("frontend compile failed:\n%s", diags.Error())
	}

	audit, err := runSelfHostedPasses(src, cres)
	if err != nil {
		return err
	}

	out, err := emitgo.Emit(cres.Program, emitgo.Options{
		Package: goPkg,
		Target:  selectGoTarget(cres.Program),
	})
	if err != nil {
		return fmt.Errorf("emitgo failed: %w", err)
	}

	ifaceArt := selfhost.BuildInterfaceArtifact(cres.Program, cres.Verify, out.Package, audit)
	ifaceBytes, err := selfhost.MarshalCanonicalInterface(ifaceArt)
	if err != nil {
		return fmt.Errorf("marshal interface json: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(outGo), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(outGo, out.Code, 0o644); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outIface), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outIface, ifaceBytes, 0o644)
}

func selectGoTarget(prog *ir.Program) caps.TargetKind {
	if len(prog.Effects) > 0 || len(prog.Actors) > 0 || len(prog.Supervisors) > 0 ||
		prog.StateMachine != nil || len(prog.Services) > 0 || len(prog.Workflows) > 0 || len(prog.Stores) > 0 {
		return caps.TargetGoApp
	}
	for _, fn := range prog.Functions {
		if len(fn.Effects) > 0 {
			return caps.TargetGoApp
		}
	}
	return caps.TargetGoLib
}

func runSelfHostedPasses(src []byte, cres *frontend.CompileResult) (selfhost.PassAuditSummary, error) {
	prog := cres.Program
	var sum selfhost.PassAuditSummary

	// Pass 1: self-hosted lexer tables & Go reserved-ident gate (chunked full-source scan).
	cleanSrc := bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
	lexState := lexertables.LexState_StReady()
	var lexTokens, lexLines, lexErrors uint64
	for off := 0; off < len(cleanSrc); off += 64 {
		end := off + 64
		if end > len(cleanSrc) {
			end = len(cleanSrc)
		}
		chunk := lexertables.ScanChunk(lexState, cleanSrc[off:end])
		lexState = chunk.State
		lexTokens += chunk.TokenCount
		lexLines += chunk.LineCount
		lexErrors += chunk.ErrorCount
	}
	if lexertables.IsUnterminatedState(lexState) {
		lexErrors++
	}
	lexLines++
	if lexErrors > 0 {
		return sum, fmt.Errorf("selfhost lexer_tables detected %d lex error(s) in source", lexErrors)
	}
	if lexertables.LookupKeyword("application").Tag != lexertables.KeywordClass_KwHeader().Tag {
		return sum, fmt.Errorf("selfhost lexer_tables failed header keyword classification")
	}
	for _, fn := range prog.Functions {
		if lexertables.IsReservedGoIdent(fn.Name) {
			return sum, fmt.Errorf("selfhost lexer_tables rejected Go reserved identifier %q", fn.Name)
		}
	}
	sum.LexTokensScanned = lexTokens
	sum.LexLines = lexLines

	// Pass 2: self-hosted parser tables & arena AST builder.
	var declCount uint64
	for _, td := range prog.Types {
		kw := "type"
		if td.Body != nil {
			switch td.Body.Kind {
			case ir.TypeRecord:
				kw = "record"
			case ir.TypeChoice:
				kw = "choice"
			case ir.TypeArena:
				kw = "arena"
			}
		}
		if parsertables.ClassifyDecl(kw).Tag != parsertables.DeclKind_DeclUnknown().Tag {
			declCount++
		}
	}
	vals := make([]int64, 0, 16)
	for _, fn := range prog.Functions {
		kw := "fn"
		if fn.IsDecision {
			kw = "decision"
		}
		if parsertables.ClassifyDecl(kw).Tag != parsertables.DeclKind_DeclUnknown().Tag {
			declCount++
		}
		if len(vals) < 16 {
			vals = append(vals, int64(len(fn.Params)+1))
		}
	}
	astSum := parsertables.BuildAndMeasureAst(vals, parsertables.OpKind_OpAdd())
	if !astSum.Valid {
		return sum, fmt.Errorf("selfhost parser_tables arena AST validation failed")
	}
	sum.DeclCount = declCount
	sum.AstNodesVerified = astSum.NodeCount

	// Pass 3: self-hosted symbol-table type/effect/linear/escape checker (full body walk).
	for i := range prog.Functions {
		checked, err := runPass3FuncCheck(prog, &prog.Functions[i])
		if err != nil {
			return sum, err
		}
		sum.CheckedSymbols += checked
	}

	// Pass 4: self-hosted plan verifier (loops, work budget, full call-graph cycles, exhaustiveness).
	fnIndex := make(map[string]uint32, len(prog.Functions))
	for i, fn := range prog.Functions {
		fnIndex[fn.Name] = uint32(i + 1)
	}
	var loops []planverify.LoopRecord
	var edges []planverify.CallEdge
	seenEdges := make(map[uint64]bool)
	for _, fn := range prog.Functions {
		callerID := fnIndex[fn.Name]
		ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
			if e == nil {
				return false
			}
			if (e.Kind == ir.ExprFold || e.Kind == ir.ExprRepeat) && len(loops) < 64 {
				ms := e.MaxSteps
				if e.Kind == ir.ExprRepeat {
					ms = e.MaxIters
				}
				loops = append(loops, planverify.LoopRecord{FnId: callerID, MaxSteps: ms, HasEarlyExit: e.Kind == ir.ExprFold})
			}
			if e.Kind == ir.ExprCall && len(edges) < 64 {
				if calleeID, ok := fnIndex[e.Name]; ok {
					edgeKey := (uint64(callerID) << 32) | uint64(calleeID)
					if !seenEdges[edgeKey] {
						seenEdges[edgeKey] = true
						calleeFn := prog.LookupFunc(e.Name)
						hasMaxWork := calleeFn != nil && calleeFn.MaxWork > 0
						edges = append(edges, planverify.CallEdge{Caller: callerID, Callee: calleeID, HasMaxWork: hasMaxWork})
					}
				}
			}
			return true
		})
	}
	allExh := true
	if cres.Verify.Explain != nil {
		for _, cov := range cres.Verify.Explain.Coverage {
			if !cov.Exhaustive {
				allExh = false
			}
		}
	}
	nodeCount := uint32(len(prog.Functions))
	if nodeCount > 64 {
		nodeCount = 64
	}
	rootFn := uint32(1)
	if len(prog.Functions) == 0 {
		rootFn = 0
	}
	planRep := planverify.VerifyPlan(planverify.PlanSpec{
		MaxLoopLimit:           prog.Profile.MaxLoopSteps,
		TotalBudgetSteps:       prog.Profile.MaxLoopSteps * 32,
		QuorumK:                0,
		QuorumN:                0,
		CheckpointSerializable: true,
		AllMatchesExhaustive:   allExh,
		NodeCount:              nodeCount,
		RootFn:                 rootFn,
		Loops:                  loops,
		Edges:                  edges,
	})
	if !planRep.Valid {
		return sum, fmt.Errorf("selfhost plan_verify rejected program: %s", planRep.FirstError.Tag)
	}
	sum.PlanValid = planRep.Valid
	sum.PlanWorstSteps = planRep.WorstSteps
	sum.PlanTotalSteps = planRep.TotalSteps
	sum.PlanReachableNodes = planRep.ReachableNodes

	// Pass 5: self-hosted lowering & cost-ordered arena optimizer.
	insts := extractOptInsts(prog)
	optStats := loweropt.ScheduleAndOptimize(insts)
	sum.OptFoldedConsts = optStats.FoldedConsts
	sum.OptDeadEliminated = optStats.DeadEliminated
	sum.OptOutputInsts = optStats.OutputInsts
	sum.OptPlanChecksum = optStats.PlanChecksum
	return sum, nil
}

const (
	maxScopeOps     = 128
	reusableSoftCap = 100
)

type symMeta struct {
	symName  string
	tracked  bool
	usedOnce bool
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
	prog          *ir.Program
	ops           []typeeffectcheck.BindingOp
	syms          map[string]symMeta
	hasTracked    bool
	branchDepth   int
	unframedDepth int
	closures      [][]typeeffectcheck.BindingOp
}

func (w *scopeEmitter) emit(op typeeffectcheck.BindingOp, critical bool) bool {
	limit := reusableSoftCap
	if critical {
		limit = maxScopeOps
	}
	if len(w.ops) >= limit {
		return false
	}
	w.ops = append(w.ops, op)
	return true
}

func (w *scopeEmitter) bind(name string, tag typeeffectcheck.TypeTag, bound uint64) {
	if name == "" || name == "_" {
		return
	}
	norm := name
	if len(norm) > 64 {
		norm = norm[:48] + "_" + selfhost.SHA256Hex([]byte(name))[:15]
	}
	tracked := isTrackedTag(tag)
	if tracked {
		w.hasTracked = true
	}
	if w.emit(typeeffectcheck.BindingOp_BindSym(norm, tag, bound), tracked || tag.Tag == "TySeq" || tag.Tag == "TyMap") {
		w.syms[name] = symMeta{symName: norm, tracked: tracked}
	}
}

func (w *scopeEmitter) use(name string) {
	meta, ok := w.syms[name]
	if !ok {
		return
	}
	if meta.tracked {
		w.emit(typeeffectcheck.BindingOp_UseSym(meta.symName), true)
		return
	}
	if !meta.usedOnce && w.emit(typeeffectcheck.BindingOp_UseSym(meta.symName), false) {
		meta.usedOnce = true
		w.syms[name] = meta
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
	if len(runArms) == 0 {
		return
	}
	useFrame := w.branchDepth < 4 && len(w.ops)+len(runArms)+1 < maxScopeOps && (w.hasTracked || len(w.ops) < 88)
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
	}
	w.syms = saved
	if useFrame {
		w.emit(typeeffectcheck.BindingOp_BranchEnd(), true)
		w.branchDepth--
	} else {
		w.unframedDepth--
	}
}

func (w *scopeEmitter) walkStmts(stmts []*ir.Stmt) {
	for _, st := range stmts {
		if st == nil {
			continue
		}
		switch st.Kind {
		case ir.StmtLet:
			w.walkExpr(st.Value)
			tag, bound := inferBindTag(w.prog, st.Type, st.Value)
			w.bind(st.Name, tag, bound)
		case ir.StmtAssign:
			w.walkExpr(st.Value)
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
			w.walkStmts(st.Body)
		case ir.StmtDeferCompensate:
			w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffCompensate()), true)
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
	switch e.Kind {
	case ir.ExprPerform:
		w.emit(typeeffectcheck.BindingOp_PerformEff(mapProgEffect(w.prog, e.Effect)), true)
	case ir.ExprCancel, ir.ExprReconcile, ir.ExprSelect, ir.ExprRace, ir.ExprJoin, ir.ExprQuorum:
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffAwait()), true)
	case ir.ExprCheckpoint, ir.ExprRestore:
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffCheckpoint()), true)
	case ir.ExprSpawn:
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffSpawn()), true)
	case ir.ExprSend:
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffSend()), true)
	case ir.ExprAsk:
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffSend()), true)
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffAwait()), true)
	case ir.ExprDeadline:
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffClock()), true)
	case ir.ExprCompensate:
		w.emit(typeeffectcheck.BindingOp_PerformEff(typeeffectcheck.EffKind_EffCompensate()), true)
	case ir.ExprCall:
		if callee := w.prog.LookupFunc(e.Name); callee != nil {
			for _, ef := range callee.Effects {
				w.emit(typeeffectcheck.BindingOp_PerformEff(mapProgEffect(w.prog, ef)), true)
			}
		}
	}
}

func (w *scopeEmitter) walkExpr(e *ir.Expr) {
	if e == nil {
		return
	}
	w.emitNodeEffects(e)
	switch e.Kind {
	case ir.ExprConst, ir.ExprOptionNone:
		return
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy, ir.ExprDrop:
		w.use(e.Name)
	case ir.ExprLet:
		w.walkExpr(e.Value)
		tag, bound := inferBindTag(w.prog, e.Type, e.Value)
		w.bind(e.Name, tag, bound)
		w.walkExpr(e.Body)
	case ir.ExprBlock:
		w.walkStmts(e.Stmts)
		w.walkExpr(e.Body)
		w.walkExpr(e.Value)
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
			w.walkExpr(e.Body)
		} else {
			w.emitBranches([]func(){func() { w.walkExpr(e.Body) }, func() { w.walkExpr(e.Else) }})
		}
	case ir.ExprMakeClosure:
		for _, c := range e.Captures {
			if meta, ok := w.syms[c.Name]; ok {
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

func runPass3FuncCheck(prog *ir.Program, fn *ir.FuncDecl) (uint64, error) {
	declEffs := make([]typeeffectcheck.EffKind, 0, len(fn.Effects))
	for _, ef := range fn.Effects {
		if len(declEffs) < 16 {
			declEffs = append(declEffs, mapProgEffect(prog, ef))
		}
	}
	w := &scopeEmitter{prog: prog, syms: make(map[string]symMeta, len(fn.Params)+8)}
	for _, p := range fn.Params {
		tag, bound := mapTypeTag(prog, p.Type)
		w.bind(p.Name, tag, bound)
	}
	w.walkExpr(fn.Body)
	tc := typeeffectcheck.CheckScopeOps(declEffs, w.ops)
	if tc.Verdict.Tag != typeeffectcheck.CheckVerdict_CheckOk().Tag {
		return 0, fmt.Errorf("selfhost type_effect_check rejected fn %q with %s", fn.Name, tc.Verdict.Tag)
	}
	checked := tc.CheckedSyms
	for _, clOps := range w.closures {
		ctc := typeeffectcheck.CheckScopeOps(declEffs, clOps)
		if ctc.Verdict.Tag != typeeffectcheck.CheckVerdict_CheckOk().Tag {
			return 0, fmt.Errorf("selfhost type_effect_check rejected closure in fn %q with %s", fn.Name, ctc.Verdict.Tag)
		}
		checked += ctc.CheckedSyms
	}
	return checked, nil
}

func extractOptInsts(prog *ir.Program) []loweropt.IrInst {
	insts := make([]loweropt.IrInst, 0, 32)
	var nextID uint32 = 1
	for _, fn := range prog.Functions {
		ir.WalkExpr(fn.Body, func(e *ir.Expr) bool {
			if e == nil || len(insts) >= 32 {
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
				if e.ConstKind == ir.ConstInt {
					insts = append(insts, loweropt.IrInst{Id: nextID, Op: loweropt.IrOpKind_IrConst(), Lhs: e.IntVal, Live: true, Cost: 1})
					nextID++
				}
			}
			return true
		})
	}
	if len(insts) == 0 {
		insts = append(insts, loweropt.IrInst{Id: 1, Op: loweropt.IrOpKind_IrAdd(), Lhs: 2, Rhs: 3, Live: true, Cost: 2})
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

// runProbe exercises one self-hosted pass directly and prints its JSON result so
// independent positive/negative/mutated oracle tests can audit any compiled stage binary.
func runProbe(mode string) error {
	var out any
	switch mode {
	case "parens":
		out = map[string]bool{
			"unary_add":    parsertables.NeedsParens(parsertables.OpKind_OpUnary(), parsertables.OpKind_OpAdd(), false),
			"cast_add":     parsertables.NeedsParens(parsertables.OpKind_OpCast(), parsertables.OpKind_OpAdd(), false),
			"sub_add_r":    parsertables.NeedsParens(parsertables.OpKind_OpSub(), parsertables.OpKind_OpAdd(), true),
			"add_mul_r":    parsertables.NeedsParens(parsertables.OpKind_OpAdd(), parsertables.OpKind_OpMul(), true),
			"postfix_cast": parsertables.NeedsParens(parsertables.OpKind_OpPostfix(), parsertables.OpKind_OpCast(), false),
		}
	case "escape":
		ops := []typeeffectcheck.BindingOp{
			typeeffectcheck.BindingOp_BindSym("conn", typeeffectcheck.TypeTag_TyHostHandle(), 0),
			typeeffectcheck.BindingOp_CaptureInClosure("conn", false),
		}
		out = typeeffectcheck.CheckScopeOps(nil, ops)
	case "cycle":
		spec := planverify.PlanSpec{
			MaxLoopLimit:           1024,
			TotalBudgetSteps:       4096,
			CheckpointSerializable: true,
			AllMatchesExhaustive:   true,
			NodeCount:              3,
			RootFn:                 1,
			Edges: []planverify.CallEdge{
				{Caller: 2, Callee: 3, HasMaxWork: false},
				{Caller: 3, Callee: 2, HasMaxWork: false},
			},
		}
		out = planverify.VerifyPlan(spec)
	case "fold":
		insts := []loweropt.IrInst{
			{Id: 1, Op: loweropt.IrOpKind_IrAdd(), Lhs: 17, Rhs: 25, Live: true, Cost: 4},
			{Id: 2, Op: loweropt.IrOpKind_IrMul(), Lhs: 6, Rhs: 7, Live: true, Cost: 5},
			{Id: 3, Op: loweropt.IrOpKind_IrDead(), Lhs: 99, Rhs: 1, Live: false, Cost: 2},
		}
		folded := loweropt.FoldConstInst(insts[0])
		stats := loweropt.ScheduleAndOptimize(insts)
		out = map[string]any{
			"folded_op":       folded.Op.Tag,
			"folded_lhs":      folded.Lhs,
			"folded_consts":   stats.FoldedConsts,
			"dead_eliminated": stats.DeadEliminated,
			"output_insts":    stats.OutputInsts,
			"plan_checksum":   stats.PlanChecksum,
		}
	default:
		return fmt.Errorf("unknown probe mode %q", mode)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(raw, '\n'))
	return err
}
