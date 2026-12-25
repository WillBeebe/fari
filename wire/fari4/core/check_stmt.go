package core

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// checkBodies runs Pass 3 on all input defaults, refrains/decisions, actors,
// and top-level stream/script statements.
func (c *checker) checkBodies() {
	// 1. Check input defaults at the entire declared interval (Chapter 02).
	for _, d := range c.file.Decls {
		in, ok := d.(*spec.InputDecl)
		if !ok || in == nil {
			continue
		}
		ty := c.inputTypes[in.Name]
		var defIR spec.ExprIR
		if in.Default != nil {
			k := newStaticEnv(c.protocolDefs)
			ctx := newCheckCtx(k, ty, spec.PureEffects(), "")
			defIR = c.checkExpr(in.Default, ty, ctx)
			defIR = c.finalizeIR(defIR, k)
		}
		c.mod.Inputs = append(c.mod.Inputs, spec.InputDefIR{
			Name:    in.Name,
			Type:    ty,
			Default: defIR,
			Span:    in.Span,
		})
	}

	// 2a. Pre-compute declaration-order-independent refrain ControlSummaries to fixpoint
	// so forward calls inside refrains or closures see latent sinks, previous reads, and sends.
	c.preseedRefrainControls()

	// 2b. Check all refrains and decisions under rigid parameters.
	for _, d := range c.file.Decls {
		rd, ok := d.(*spec.RefrainDecl)
		if !ok || rd == nil {
			continue
		}
		c.checkRefrainDecl(rd)
	}

	// 2c. Propagate final ControlSummaries and callee Costs to fixpoint across the call graph.
	c.propagateRefrainControls()
	c.propagateRefrainCosts()

	// 3. Check actor handlers and mesh admission.
	c.checkActorDecls()

	// 4. Check top-level stream / script statements if present.
	if len(c.file.Stmts) > 0 {
		circuit := c.freshScope("circuit")
		k := newStaticEnv(c.protocolDefs)
		putMap(&k.scopes, circuit, true)
		// Top-level streams permit send/fail/play/publish/record/await/read/propose/commit/release/clock/present/supervise
		// when checking legacy-style top-level scripts (checked against target in Recheck).
		topEff := spec.NewEffectRow([]spec.Effect{
			{Kind: spec.EffSend}, {Kind: spec.EffFail}, {Kind: spec.EffAwait},
			{Kind: spec.EffRead}, {Kind: spec.EffPropose}, {Kind: spec.EffCommit},
			{Kind: spec.EffPlay}, {Kind: spec.EffRecord}, {Kind: spec.EffPublish},
			{Kind: spec.EffRelease}, {Kind: spec.EffClock}, {Kind: spec.EffPresent},
			{Kind: spec.EffSupervise},
		}, "")
		ctx := newCheckCtx(k, nil, topEff, circuit)
		for _, in := range c.mod.Inputs {
			c.bindVar(ctx, in.Name, in.Type, "", in.Span)
		}
		bodyIR, _ := c.checkStmtBlock(c.file.Stmts, ctx, nil)
		// Check all linear resources (including open <part> tails -> T05-18!) are discharged.
		if !ctx.unreachable {
			dropped, diags := c.checkDischarged(ctx.delta, nil, c.file.Header)
			c.addDiags(diags)
			for _, o := range dropped {
				c.recordOwnership(c.file.Header, "drop", o, "", "affine right expired at script end")
			}
		}
		for _, ek := range ctx.exits.SortedKeys() {
			es := ctx.exits[ek]
			_, diags := c.checkDischarged(es.Live, nil, c.file.Header)
			c.addDiags(diags)
		}
		bodyIR = c.finalizeIR(bodyIR, k)
		if seq, ok := bodyIR.(*spec.IRSeq); ok {
			c.mod.TopLevel = seq.Steps
		} else if bodyIR != nil {
			c.mod.TopLevel = []spec.ExprIR{bodyIR}
		}
	}
}

func (c *checker) checkRefrainDecl(d *spec.RefrainDecl) {
	sig := c.refrainSigs[d.Name]
	if sig == nil {
		return
	}

	c.currentFn = d.Name
	c.currentFnSig = sig
	defer func() {
		c.currentFn = ""
		c.currentFnSig = nil
	}()

	k := newStaticEnv(c.protocolDefs)
	for _, b := range sig.Params {
		k.addBinder(b)
	}
	var initFacts []spec.Constraint
	for _, w := range sig.Where {
		if w.Constraint != nil {
			initFacts = append(initFacts, *w.Constraint)
		} else if w.Kind == spec.PredLacks {
			k.addLacks(w.RowVar, w.Field)
		} else if tv, ok := w.TypeArg.(*spec.TVar); ok {
			k.addPred(tv.Name, w.Kind)
		}
	}

	ctx := newCheckCtx(k, sig.Ret, sig.Effects, "")
	ctx.facts = initFacts
	ctx.isDecision = d.IsDecision
	for _, a := range sig.Args {
		bnd := c.bindVar(ctx, a.Name, a.Type, "", a.Span)
		bnd.FromParam = true
	}

	bodyIR, bodyTy := c.checkStmtBlock(d.Body, ctx, sig.Ret)

	// If normal exit is still reachable, verify return value & discharge all linear resources!
	if !ctx.unreachable {
		retIn, retLbl := spec.UnwrapLabel(c.resolveType(sig.Ret, k))
		isUnitRet := false
		if retPrim, okP := retIn.(*spec.TPrim); okP && retPrim.Kind == spec.PrimUnit {
			isUnitRet = true
		}
		// If return type is non-Unit and block did not explicitly return, check final expression type & IFC flow (G1).
		if !isUnitRet {
			if bodyTy != nil {
				if retPrim, isNever := retIn.(*spec.TPrim); !isNever || retPrim.Kind != spec.PrimNever {
					_, bodyLbl := spec.UnwrapLabel(c.resolveType(bodyTy, k))
					if d := c.checkFlow(bodyLbl, ctx.pc, retLbl, d.Span, "return"); d != nil {
						c.addDiag(d)
					}
				}
				coerced, pids, diag := c.isSubtype(bodyTy, sig.Ret, k, ctx.facts, d.Span)
				if diag != nil {
					c.addDiag(diag)
				} else if coerced {
					bodyIR = c.wrapCoerce(bodyIR, bodyTy, sig.Ret, pids, ctx, d.Span)
				}
			}
		}
		dropped, diags := c.checkDischarged(ctx.delta, nil, d.Span)
		c.addDiags(diags)
		for _, o := range dropped {
			c.recordOwnership(d.Span, "drop", o, "", "affine drop at refrain exit")
		}
		// G4: Preserve non-Unit return value across trailing affine drops using IRLet("$ret") so the
		// result value (including linear returns) is always the final step of IRSeq.
		if len(dropped) > 0 {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			if isUnitRet {
				steps := []spec.ExprIR{bodyIR}
				for _, o := range dropped {
					name := ""
					if e, ok := ctx.delta[o]; ok {
						name = e.Binding
					}
					steps = append(steps, &spec.IRDrop{Name: name, Origin: o, Type: u, Span: d.Span})
				}
				bodyIR = &spec.IRSeq{Steps: steps, Type: sig.Ret, Span: d.Span}
			} else {
				retName := "$ret"
				retOrig := c.freshOrigin("ret")
				var retUse spec.ExprIR
				if c.typeDiscipline(sig.Ret) == spec.UseReusable {
					retUse = &spec.IRVar{Name: retName, Type: sig.Ret, Span: d.Span}
				} else {
					retUse = &spec.IRMove{Name: retName, Origin: retOrig, Type: sig.Ret, Span: d.Span}
				}
				steps := make([]spec.ExprIR, 0, len(dropped)+1)
				for _, o := range dropped {
					name := ""
					if e, ok := ctx.delta[o]; ok {
						name = e.Binding
					}
					steps = append(steps, &spec.IRDrop{Name: name, Origin: o, Type: u, Span: d.Span})
				}
				steps = append(steps, retUse)
				bodyIR = &spec.IRLet{
					Name:   retName,
					Origin: retOrig,
					BindTy: sig.Ret,
					Value:  bodyIR,
					Body:   &spec.IRSeq{Steps: steps, Type: sig.Ret, Span: d.Span},
					Type:   sig.Ret,
					Span:   d.Span,
				}
			}
		}
		if ctx.exits == nil {
			ctx.exits = make(spec.ExitMap, 1)
		}
		ctx.exits[spec.NormalExit()] = ctx.snapshotExitState(spec.PublicLabel())
	}

	// Verify EVERY non-normal exit (Return, Fail, Break, Abort) discharges all linear obligations!
	for _, ek := range ctx.exits.SortedKeys() {
		if ek.Tag == spec.ExitNormal {
			continue
		}
		es := ctx.exits[ek]
		_, diags := c.checkDischarged(es.Live, nil, d.Span)
		c.addDiags(diags)
	}

	// Verify final observed effects fit declared sig.Effects.
	if diag := c.subEffectRow(ctx.observedEff, sig.Effects, d.Span); diag != nil {
		c.addDiag(diag)
	}

	// Finalize ANF IR (resolve all solved metas and assert zero unsolved TMeta remain).
	bodyIR = c.finalizeIR(bodyIR, k)

	// Extract local work and self-recursion branching count.
	localSteps := uint64(0)
	if s := ctx.cost.Cumulative["steps"]; s != nil && s.IsUint64() {
		localSteps = s.Uint64()
	}
	if localSteps == 0 {
		localSteps = 1
	}
	branching := uint64(len(c.selfCalls[d.Name]))
	isRec := branching > 0
	if isRec {
		branching = c.countSelfCallBranching(d.Body, d.Name, k)
	}

	c.explainEffects[d.Name] = ctx.observedEff.String()
	c.explainCosts[d.Name] = fmt.Sprintf("steps<=%d, depth<=%d", localSteps, ctx.cost.Depth)

	ir := spec.RefrainIR{
		Export:      sig.Export,
		IsDecision:  sig.IsDecision,
		Name:        sig.Name,
		Params:      sig.Params,
		Where:       sig.Where,
		Args:        sig.Args,
		Ret:         sig.Ret,
		Effects:     sig.Effects,
		Depth:       sig.Depth,
		Body:        bodyIR,
		Exits:       ctx.exits,
		Cost:        ctx.cost,
		Control:     ctx.control,
		IsRecursive: isRec,
		LocalCost:   localSteps,
		Branching:   branching,
		Fallback:    1,
		Span:        d.Span,
	}
	replaced := false
	for i := range c.mod.Refrains {
		if c.mod.Refrains[i].Name == sig.Name {
			c.mod.Refrains[i] = ir
			replaced = true
			break
		}
	}
	if !replaced {
		c.mod.Refrains = append(c.mod.Refrains, ir)
	}
}

func satAddUint64(a, b uint64) uint64 {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return math.MaxUint64
	}
	return sum
}

func satMulUint64(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	if hi != 0 {
		return math.MaxUint64
	}
	return lo
}

// countSelfCallBranching distinguishes sequential self-calls (additive) from
// exclusive branches (max) and multiplies repeat/encore bodies by iteration count.
func (c *checker) countSelfCallBranching(stmts []spec.Stmt, fnName string, k *staticEnv) uint64 {
	var total uint64
	for _, st := range stmts {
		total = satAddUint64(total, c.countSelfCallsStmt(st, fnName, k))
	}
	return total
}

func (c *checker) countSelfCallsStmt(st spec.Stmt, fnName string, k *staticEnv) uint64 {
	switch s := st.(type) {
	case *spec.IfStmt:
		t := c.countSelfCallBranching(s.Then, fnName, k)
		e := c.countSelfCallBranching(s.Else, fnName, k)
		if e > t {
			t = e
		}
		return satAddUint64(c.countSelfCallsExpr(s.Cond, fnName, k), t)
	case *spec.BindStmt:
		return c.countSelfCallsExpr(s.Value, fnName, k)
	case *spec.ReturnStmt:
		return c.countSelfCallsExpr(s.Value, fnName, k)
	case *spec.ExprStmt:
		return c.countSelfCallsExpr(s.Expr, fnName, k)
	case *spec.RepeatStmt:
		body := c.countSelfCallBranching(s.Body, fnName, k)
		if body == 0 {
			return 0
		}
		var count uint64
		if s.Count != nil && k != nil {
			if ne, ok := c.resolveNatAST(s.Count, k); ok {
				if v, isConst := ne.IsConst(); isConst && v.Sign() >= 0 && v.IsUint64() {
					count = v.Uint64()
				}
			}
		}
		return satMulUint64(body, count)
	case *spec.EncoreStmt:
		body := c.countSelfCallBranching(s.Body, fnName, k)
		handler := c.countSelfCallBranching(s.Handler, fnName, k)
		return satAddUint64(satMulUint64(body, satAddUint64(s.Retries, 1)), handler)
	case *spec.RecourseHandlerStmt:
		return c.countSelfCallBranching(s.Handler, fnName, k)
	case *spec.ScopeStmt:
		return satAddUint64(c.countSelfCallsExpr(s.Issuer, fnName, k), c.countSelfCallBranching(s.Body, fnName, k))
	case *spec.UsingStmt:
		return satAddUint64(c.countSelfCallsExpr(s.Value, fnName, k), c.countSelfCallBranching(s.Body, fnName, k))
	case *spec.OpenStmt:
		return satAddUint64(c.countSelfCallsExpr(s.Target, fnName, k), c.countSelfCallBranching(s.Body, fnName, k))
	case *spec.ExpectStmt:
		return c.countSelfCallsExpr(s.Cond, fnName, k)
	case *spec.ServeStmt:
		return c.countSelfCallsExpr(s.Value, fnName, k)
	case *spec.FailStmt:
		return c.countSelfCallsExpr(s.Message, fnName, k)
	case *spec.FrameStmt:
		return c.countSelfCallsExpr(s.Payload, fnName, k)
	}
	return 0
}

func (c *checker) countSelfCallsExpr(e spec.Expr, fnName string, k *staticEnv) uint64 {
	if e == nil {
		return 0
	}
	switch x := e.(type) {
	case *spec.CallExpr:
		n := uint64(0)
		if id, ok := x.Callee.(*spec.IdentExpr); ok && id.Name == fnName {
			n = 1
		}
		for _, a := range x.Args {
			n = satAddUint64(n, c.countSelfCallsExpr(a, fnName, k))
		}
		return n
	case *spec.IfExpr:
		t := c.countSelfCallsExpr(x.Then, fnName, k)
		el := c.countSelfCallsExpr(x.Else, fnName, k)
		if el > t {
			t = el
		}
		return satAddUint64(c.countSelfCallsExpr(x.Cond, fnName, k), t)
	case *spec.MatchExpr:
		n := uint64(0)
		for _, sc := range x.Scrutinees {
			n = satAddUint64(n, c.countSelfCallsExpr(sc, fnName, k))
		}
		var maxArm uint64
		for _, arm := range x.Arms {
			n = satAddUint64(n, c.countSelfCallsExpr(arm.Guard, fnName, k))
			a := satAddUint64(c.countSelfCallsExpr(arm.Body, fnName, k), c.countSelfCallBranching(arm.Stmts, fnName, k))
			if a > maxArm {
				maxArm = a
			}
		}
		return satAddUint64(n, maxArm)
	case *spec.BinaryExpr:
		return satAddUint64(c.countSelfCallsExpr(x.Left, fnName, k), c.countSelfCallsExpr(x.Right, fnName, k))
	case *spec.UnaryExpr:
		return c.countSelfCallsExpr(x.Expr, fnName, k)
	case *spec.TupleExpr:
		var n uint64
		for _, el := range x.Elems {
			n = satAddUint64(n, c.countSelfCallsExpr(el, fnName, k))
		}
		return n
	case *spec.ListExpr:
		var n uint64
		for _, el := range x.Elems {
			n = satAddUint64(n, c.countSelfCallsExpr(el, fnName, k))
		}
		return n
	case *spec.RecordExpr:
		n := c.countSelfCallsExpr(x.Spread, fnName, k)
		for _, f := range x.Fields {
			n = satAddUint64(n, c.countSelfCallsExpr(f.Value, fnName, k))
		}
		return n
	case *spec.FieldAccessExpr:
		return c.countSelfCallsExpr(x.Target, fnName, k)
	case *spec.AscribeExpr:
		return c.countSelfCallsExpr(x.Expr, fnName, k)
	case *spec.PackExpr:
		return c.countSelfCallsExpr(x.Value, fnName, k)
	case *spec.OpenExpr:
		return satAddUint64(c.countSelfCallsExpr(x.Target, fnName, k), c.countSelfCallsExpr(x.Body, fnName, k))
	}
	return 0
}

// checkStmtBlock elaborates a sequence of statements left-to-right into ANF IR.
func (c *checker) checkStmtBlock(stmts []spec.Stmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	u := &spec.TPrim{Kind: spec.PrimUnit}
	if len(stmts) == 0 {
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u}, u
	}

	var steps []spec.ExprIR
	var lastTy spec.Type = u

	for i, st := range stmts {
		if st == nil {
			continue
		}
		isLast := i == len(stmts)-1

		// Check if the NEXT statement is a standalone `recourse as err` handling preceding fails.
		if rh, ok := st.(*spec.RecourseHandlerStmt); ok && len(rh.Body) == 0 {
			prevBody := wrapSeq(steps, lastTy, rh.Span)
			handledIR, hTy := c.checkRecourseOnExits(prevBody, lastTy, rh, ctx)
			steps = []spec.ExprIR{handledIR}
			lastTy = hTy
			continue
		}

		// Handle BindStmt via IRLet nesting over the remainder of the block.
		if bs, ok := st.(*spec.BindStmt); ok {
			valIR, valTy, orig := c.evalBindStmt(bs, ctx)
			name := "_"
			if vp, okV := bs.Pattern.(*spec.VarPat); okV {
				name = vp.Name
			}
			// Recursively check remaining statements in the block under the new binding.
			restIR, restTy := c.checkStmtBlock(stmts[i+1:], ctx, expected)
			letNode := &spec.IRLet{
				Name:   name,
				Origin: orig,
				BindTy: valTy,
				Value:  valIR,
				Body:   restIR,
				Type:   restTy,
				Span:   bs.Span,
			}
			steps = append(steps, letNode)
			return wrapSeq(steps, restTy, bs.Span), restTy
		}

		var stepExp spec.Type
		if isLast {
			stepExp = expected
		}
		ir, ty := c.checkStmt(st, ctx, stepExp)
		if ir != nil {
			steps = append(steps, ir)
			lastTy = ty
		}
	}

	var span spec.Span
	if len(steps) > 0 {
		span = steps[0].IRSpan().Merge(steps[len(steps)-1].IRSpan())
	}
	return wrapSeq(steps, lastTy, span), lastTy
}

func wrapSeq(steps []spec.ExprIR, ty spec.Type, span spec.Span) spec.ExprIR {
	if len(steps) == 0 {
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: span}
	}
	if len(steps) == 1 {
		return steps[0]
	}
	return &spec.IRSeq{Steps: steps, Type: ty, Span: span}
}

func (c *checker) evalBindStmt(bs *spec.BindStmt, ctx *checkCtx) (spec.ExprIR, spec.Type, spec.OriginID) {
	var valIR spec.ExprIR
	var valTy spec.Type
	if bs.Type != nil {
		annTy := c.resolveTypeExpr(bs.Type, ctx.k, 0)
		valIR = c.checkExpr(bs.Value, annTy, ctx)
		valTy = annTy
	} else {
		valIR, valTy = c.synthExpr(bs.Value, ctx)
	}
	valTy = c.resolveType(valTy, ctx.k)

	// Preserve moved OriginID and receipt metadata across variable aliases (T02-03, T05-09)!
	var reuseOrig spec.OriginID
	if mv, ok := valIR.(*spec.IRMove); ok && mv.Origin != "" {
		reuseOrig = mv.Origin
	}

	var orig spec.OriginID
	switch pat := bs.Pattern.(type) {
	case *spec.VarPat:
		bnd := c.bindVar(ctx, pat.Name, valTy, reuseOrig, bs.Span)
		orig = bnd.Origin
		// If aliasing a receipt (e.g. `q2 = q` -> T05-09!), copy RefID/RefTyp/IsPart/IsCancel/TailOrig!
		if id, okID := bs.Value.(*spec.IdentExpr); okID && id.Prefix == 0 {
			if srcBnd, okSrc := ctx.gamma[id.Name]; okSrc && srcBnd.RefTyp != nil {
				bnd.RefID = srcBnd.RefID
				bnd.RefTyp = srcBnd.RefTyp
				bnd.IsPart = srcBnd.IsPart
				bnd.IsCancel = srcBnd.IsCancel
				bnd.TailOrig = srcBnd.TailOrig
			}
		}
	case *spec.WildPat:
		if c.typeDiscipline(valTy) == spec.UseLinear {
			c.addDiag(spec.NewDiag(spec.ErrUse, bs.Span, "cannot discard linear value of type %s with '_'", valTy))
		}
	default:
		bnds, _ := c.bindPattern(bs.Pattern, valTy, ctx)
		if len(bnds) > 0 {
			orig = bnds[0].Origin
		}
	}
	return valIR, valTy, orig
}

func (c *checker) checkStmt(st spec.Stmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	u := &spec.TPrim{Kind: spec.PrimUnit}
	never := &spec.TPrim{Kind: spec.PrimNever}

	switch s := st.(type) {
	case *spec.ExprStmt:
		if expected != nil {
			if ep, isUnit := unwrapNoLabel(expected).(*spec.TPrim); !isUnit || ep.Kind != spec.PrimUnit {
				ir := c.checkExpr(s.Expr, expected, ctx)
				return ir, expected
			}
		}
		ir, ty := c.synthExpr(s.Expr, ctx)
		// If discarding a linear expression statement, flag F4-USE!
		if c.typeDiscipline(ty) == spec.UseLinear {
			c.addDiag(spec.NewDiag(spec.ErrUse, s.Span, "unused linear expression of type %s must be consumed or bound", ty))
		}
		return ir, ty

	case *spec.ReturnStmt:
		var valIR spec.ExprIR
		var valTy spec.Type = u
		if s.Value != nil {
			if ctx.retType != nil {
				valIR = c.checkExpr(s.Value, ctx.retType, ctx)
				valTy = ctx.retType
			} else {
				valIR, valTy = c.synthExpr(s.Value, ctx)
			}
		} else {
			valIR = &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: s.Span}
			if ctx.retType != nil {
				if _, _, d := c.isSubtype(u, ctx.retType, ctx.k, ctx.facts, s.Span); d != nil {
					c.addDiag(d)
				}
			}
		}
		// G1: Implicit-flow check — ctx.pc (and return value label) must flow to enclosing return type label.
		if ctx.retType != nil {
			retIn, retLbl := spec.UnwrapLabel(c.resolveType(ctx.retType, ctx.k))
			if rp, isUnitOrNever := retIn.(*spec.TPrim); !isUnitOrNever || (rp.Kind != spec.PrimUnit && rp.Kind != spec.PrimNever) {
				_, vLbl := spec.UnwrapLabel(c.resolveType(valTy, ctx.k))
				if d := c.checkFlow(vLbl, ctx.pc, retLbl, s.Span, "return"); d != nil {
					c.addDiag(d)
				}
			}
		}
		// Run lexical `using` cleanup slots in reverse order before Return exit!
		cleanupSt := ctx.snapshotExitState(ctx.pc)
		c.applyUsingCleanups(&cleanupSt, ctx.usingSlots, s.Span)
		c.addExit(ctx, spec.ReturnExit(), cleanupSt, s.Span)
		ctx.unreachable = true
		return &spec.IRReturn{Value: valIR, Type: valTy, Span: s.Span}, never

	case *spec.BreakStmt:
		if ctx.loopLabel == "" && s.Label == "" {
			c.addDiag(spec.NewDiag(spec.ErrType, s.Span, "break outside of a repeat loop"))
		}
		cleanupSt := ctx.snapshotExitState(ctx.pc)
		c.applyUsingCleanups(&cleanupSt, ctx.usingSlots, s.Span)
		c.addExit(ctx, spec.BreakExit(s.Label), cleanupSt, s.Span)
		ctx.unreachable = true
		return &spec.IRBreak{Label: s.Label, Type: never, Span: s.Span}, never

	case *spec.RestStmt:
		// Chapter 02/08: `rest` continues with the same live obligations.
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: s.Span}, u

	case *spec.IfStmt:
		return c.checkIfStmt(s, ctx, expected)

	case *spec.RepeatStmt:
		return c.checkRepeatStmt(s, ctx)

	case *spec.EncoreStmt:
		return c.checkEncoreStmt(s, ctx, expected)

	case *spec.RecourseHandlerStmt:
		bodyIR, bodyTy := c.checkStmtBlock(s.Body, ctx, expected)
		return c.checkRecourseOnExits(bodyIR, bodyTy, s, ctx)

	case *spec.RecourseNoteStmt:
		return c.checkRecourseNoteStmt(s, ctx)

	case *spec.UsingStmt:
		return c.checkUsingStmt(s, ctx, expected)

	case *spec.ScopeStmt:
		return c.checkScopeStmt(s, ctx, expected)

	case *spec.OpenStmt:
		return c.checkOpenStmt(s, ctx, expected)

	case *spec.ExpectStmt:
		condIR, condTy := c.synthExpr(s.Cond, ctx)
		condIn, condLbl := spec.UnwrapLabel(c.resolveType(condTy, ctx.k))
		if d := c.unify(condIn, &spec.TPrim{Kind: spec.PrimBool}, ctx.k, ctx.facts, s.Span); d != nil {
			c.addDiag(d)
		}
		code := s.Code
		if code == "" {
			code = "ExpectFailed"
		}
		c.recordEffect(ctx, spec.Effect{Kind: spec.EffFail, Index: code}, s.Span)
		failState := ctx.snapshotExitState(condLbl)
		failState.PC = ctx.pc.Meet(condLbl)
		c.applyUsingCleanups(&failState, ctx.usingSlots, s.Span)
		c.addExit(ctx, spec.FailExit(code), failState, s.Span)
		// Surviving normal path learns true condition facts and carries restricted label!
		if c.prof.Target == spec.TargetGoCustody {
			if d := c.checkFlow(condLbl, ctx.pc, spec.PublicLabel(), s.Span, "custody expect condition"); d != nil {
				c.addDiag(d)
			}
		}
		tf, _ := c.extractCondFacts(s.Cond, ctx)
		ctx.facts = append(ctx.facts, tf...)
		ctx.pc = ctx.pc.Meet(condLbl)
		return &spec.IRPrim{
			Op:      "expect",
			Args:    []spec.ExprIR{condIR},
			Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: code}}, ""),
			Type:    u,
			Span:    s.Span,
		}, u

	case *spec.ServeStmt:
		valIR, valTy := c.synthExpr(s.Value, ctx)
		_, lbl := spec.UnwrapLabel(valTy)
		if d := c.checkFlow(lbl, ctx.pc, spec.PublicLabel(), s.Span, "serve "+s.Route); d != nil {
			c.addDiag(d)
		}
		ctx.control.HasLatentSink = true
		ctx.control.RequiredSink = spec.PublicLabel()
		return &spec.IRServe{Route: s.Route, Value: valIR, Type: u, Span: s.Span}, u

	case *spec.RulingStmt:
		return c.checkRulingStmt(s, ctx, expected)

	case *spec.FailStmt:
		var msgIR spec.ExprIR
		msgLbl := spec.PublicLabel()
		if s.Message != nil {
			var msgTy spec.Type
			msgIR, msgTy = c.synthExpr(s.Message, ctx)
			resolvedMsgTy := c.resolveType(msgTy, ctx.k)
			_, msgLbl = spec.UnwrapLabel(resolvedMsgTy)
			if c.containsCredential(resolvedMsgTy) {
				c.addDiag(spec.NewDiag(spec.ErrFlow, s.Span, "failure detail cannot include Credential or custody secret (%s)", resolvedMsgTy))
			}
		}
		// T04-09: public failure message cannot include private value or private length!
		if d := c.checkFlow(msgLbl, ctx.pc, spec.PublicLabel(), s.Span, "public failure message"); d != nil {
			c.addDiag(d)
		}
		ctx.control.HasLatentSink = true
		ctx.control.RequiredSink = spec.PublicLabel()
		code := s.Code
		if code == "" {
			code = "Fail"
		}
		c.recordEffect(ctx, spec.Effect{Kind: spec.EffFail, Index: code}, s.Span)
		failState := ctx.snapshotExitState(msgLbl)
		failState.PC = ctx.pc.Meet(msgLbl)
		c.applyUsingCleanups(&failState, ctx.usingSlots, s.Span)
		c.addExit(ctx, spec.FailExit(code), failState, s.Span)
		ctx.unreachable = true
		return &spec.IRFail{Code: code, Message: msgIR, Type: never, Span: s.Span}, never

	case *spec.FrameStmt:
		ir := c.checkFrameStmt(s, ctx)
		return ir, ir.IRType()
	}

	return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: st.StmtSpan()}, u
}

func (c *checker) checkIfStmt(s *spec.IfStmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	c.checkOpenTailsClosed(ctx, "if statement", s.Span)
	condIR, condTy := c.synthExpr(s.Cond, ctx)
	condIn, condLbl := spec.UnwrapLabel(c.resolveType(condTy, ctx.k))
	if d := c.unify(condIn, &spec.TPrim{Kind: spec.PrimBool}, ctx.k, ctx.facts, s.Cond.ExprSpan()); d != nil {
		c.addDiag(d)
	}

	tFacts, fFacts := c.extractCondFacts(s.Cond, ctx)
	branchPC := ctx.pc.Meet(condLbl)

	thenCtx := ctx.clone()
	thenCtx.recourseList = append([]spec.ExprIR(nil), ctx.recourseList...)
	thenCtx.pc = branchPC
	thenCtx.facts = append(thenCtx.facts, tFacts...)

	elseCtx := ctx.clone()
	elseCtx.recourseList = append([]spec.ExprIR(nil), ctx.recourseList...)
	elseCtx.pc = branchPC
	elseCtx.facts = append(elseCtx.facts, fFacts...)

	thenIR, thenTy := c.checkStmtBlock(s.Then, thenCtx, expected)
	var elseIR spec.ExprIR
	var elseTy spec.Type
	if len(s.Else) > 0 {
		elseIR, elseTy = c.checkStmtBlock(s.Else, elseCtx, expected)
	} else {
		u := &spec.TPrim{Kind: spec.PrimUnit}
		elseIR = &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: s.Span}
		elseTy = u
	}

	// Chapter 04: After a secret-dependent early exit (one arm unreachable), the
	// surviving control path remains restricted by branchPC!
	c.mergeBranches(ctx, thenCtx, elseCtx, s.Span)
	if !thenCtx.unreachable && elseCtx.unreachable {
		ctx.recourseList = thenCtx.recourseList
	} else if thenCtx.unreachable && !elseCtx.unreachable {
		ctx.recourseList = elseCtx.recourseList
	} else if !thenCtx.unreachable && !elseCtx.unreachable && len(thenCtx.recourseList) == len(elseCtx.recourseList) {
		ctx.recourseList = thenCtx.recourseList
	}

	resTy := &spec.TPrim{Kind: spec.PrimUnit}
	if !thenCtx.unreachable && !elseCtx.unreachable && expected != nil {
		resTy = &spec.TPrim{Kind: spec.PrimUnit}
		_ = thenTy
		_ = elseTy
	}
	return &spec.IRIf{Cond: condIR, Then: thenIR, Else: elseIR, Type: resTy, Span: s.Span}, resTy
}

func (c *checker) checkRepeatStmt(s *spec.RepeatStmt, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	c.checkOpenTailsClosed(ctx, "repeat loop", s.Span)
	u := &spec.TPrim{Kind: spec.PrimUnit}

	var count uint64
	if s.Count != nil {
		ne, ok := c.resolveNatAST(s.Count, ctx.k)
		if ok {
			if v, isConst := ne.IsConst(); isConst && v.Sign() >= 0 && v.IsUint64() {
				count = v.Uint64()
			} else {
				c.addDiag(spec.NewDiag(spec.ErrBound, s.Count.Span, "repeat count must be a nonnegative constant"))
			}
		}
	}
	if c.prof.Wire.LoopCount > 0 && count > uint64(c.prof.Wire.LoopCount) {
		c.addDiag(spec.NewDiag(spec.ErrBudget, s.Span, "repeat count %d exceeds limit %d", count, c.prof.Wire.LoopCount))
	}

	// Snapshot entry live resources to verify loop resource invariance!
	entryDelta := make(map[spec.OriginID]spec.ResourceEntry, len(ctx.delta))
	for o, e := range ctx.delta {
		entryDelta[o] = e
	}

	bodyCtx := ctx.clone()
	bodyCtx.exits = spec.ExitMap{}
	bodyCtx.loopLabel = s.Label
	if bodyCtx.loopLabel == "" {
		bodyCtx.loopLabel = "_loop"
	}
	bodyCtx.cost = spec.CostSummary{}
	bodyIR, _ := c.checkStmtBlock(s.Body, bodyCtx, nil)

	// Verify loop body preserves entry linear/affine invariants if count != 1, and propagate when count == 1.
	if !bodyCtx.unreachable {
		for o, e := range entryDelta {
			if _, stillLive := bodyCtx.delta[o]; !stillLive {
				if count != 1 {
					c.addDiag(spec.NewDiag(
						spec.ErrUse,
						s.Span,
						"repeat loop body consumes outer %s resource %q across %d iterations",
						e.Discipline, e.Binding, count,
					).WithOrigin(string(o)))
				}
				delete(ctx.delta, o)
			}
		}
	}
	for o, ce := range bodyCtx.consumed {
		putMap(&ctx.consumed, o, ce)
	}
	// Discharge any loop-local linear bindings.
	allowed := map[spec.OriginID]bool{}
	for o := range entryDelta {
		allowed[o] = true
	}
	if !bodyCtx.unreachable {
		_, diags := c.checkDischarged(bodyCtx.delta, allowed, s.Span)
		c.addDiags(diags)
	}

	// Absorb matching Break exits (joining their Live states and PC) and propagate remaining exits.
	hasBreak := false
	var breakState spec.ExitState
	for _, ek := range bodyCtx.exits.SortedKeys() {
		if ek.Tag == spec.ExitBreak && (ek.Label == "" || ek.Label == s.Label) {
			es := bodyCtx.exits[ek]
			_, diags := c.checkDischarged(es.Live, allowed, s.Span)
			c.addDiags(diags)
			if count != 1 {
				for o, e := range entryDelta {
					if _, stillLive := es.Live[o]; !stillLive {
						c.addDiag(spec.NewDiag(
							spec.ErrUse,
							s.Span,
							"repeat loop break consumes outer %s resource %q across %d iterations",
							e.Discipline, e.Binding, count,
						).WithOrigin(string(o)))
					}
				}
			}
			if !hasBreak {
				breakState = es
				hasBreak = true
			} else {
				joined, d := c.joinExitStates(breakState, es, s.Span)
				c.addDiag(d)
				breakState = joined
			}
			continue
		}
		c.addExit(ctx, ek, bodyCtx.exits[ek], s.Span)
	}
	if count > 0 {
		switch {
		case !bodyCtx.unreachable && hasBreak:
			normState := bodyCtx.snapshotExitState(bodyCtx.pc)
			joined, d := c.joinExitStates(normState, breakState, s.Span)
			c.addDiag(d)
			ctx.delta = joined.Live
			ctx.pc = joined.PC
		case !bodyCtx.unreachable && !hasBreak:
			ctx.pc = bodyCtx.pc
		case bodyCtx.unreachable && hasBreak:
			ctx.delta = breakState.Live
			ctx.pc = breakState.PC
		case bodyCtx.unreachable && !hasBreak:
			for o := range entryDelta {
				delete(ctx.delta, o)
			}
			ctx.unreachable = true
		}
	}
	if uEff, ok := ctx.observedEff.Union(bodyCtx.observedEff); ok {
		ctx.observedEff = uEff
	}
	ctx.control = mergeControlSummaries(ctx.control, bodyCtx.control)
	ctx.cost = c.costSeq(ctx.cost, c.costLoop(bodyCtx.cost, count))
	return &spec.IRRepeat{Label: s.Label, Count: count, Body: bodyIR, Type: u, Span: s.Span}, u
}

func (c *checker) checkEncoreStmt(s *spec.EncoreStmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	// Snapshot entry affine/linear permissions to enforce T04-12 (F4-RETRY)!
	entryDelta := make(map[spec.OriginID]spec.ResourceEntry, len(ctx.delta))
	for o, e := range ctx.delta {
		entryDelta[o] = e
	}

	bodyCtx := ctx.clone()
	bodyCtx.exits = spec.ExitMap{}
	bodyCtx.cost = spec.CostSummary{}
	blockExp := expected
	if blockExp != nil {
		if ep, isUnit := unwrapNoLabel(blockExp).(*spec.TPrim); isUnit && ep.Kind == spec.PrimUnit {
			blockExp = nil
		}
	}
	bodyIR, bodyTy := c.checkStmtBlock(s.Body, bodyCtx, blockExp)

	// Chapter 04 line 59 / T04-12: If Retries > 0 and an entry affine/linear permission
	// or resource was consumed in the body (so it is NOT restored for retry), emit F4-RETRY!
	if s.Retries > 0 {
		for o, e := range entryDelta {
			consumedInBody := false
			if _, stillLive := bodyCtx.delta[o]; !stillLive {
				consumedInBody = true
			}
			for _, ek := range bodyCtx.exits.SortedKeys() {
				if ek.Tag == spec.ExitFail {
					if _, liveOnFail := bodyCtx.exits[ek].Live[o]; !liveOnFail {
						consumedInBody = true
					}
				}
			}
			if consumedInBody {
				c.addDiag(spec.NewDiag(
					spec.ErrRetry,
					s.Span,
					"encore %d cannot retry: entry %s resource/permission %q is consumed and not restored",
					s.Retries, e.Discipline, e.Binding,
				).WithOrigin(string(o)))
			}
		}
	}

	// G3(a): Discharge body-local linear origins, propagate delta/exits/unreachable, and merge handler.
	allowedOuter := map[spec.OriginID]bool{}
	for o := range entryDelta {
		allowedOuter[o] = true
	}
	if !bodyCtx.unreachable {
		_, diags := c.checkDischarged(bodyCtx.delta, allowedOuter, s.Span)
		c.addDiags(diags)
	}
	origCost := ctx.cost

	// Join failed exits for the optional final recourse handler.
	var handlerIR spec.ExprIR
	if len(s.Handler) > 0 {
		var failStates []spec.ExitState
		for _, ek := range bodyCtx.exits.SortedKeys() {
			if ek.Tag == spec.ExitFail {
				failStates = append(failStates, bodyCtx.exits[ek])
				delete(bodyCtx.exits, ek)
			} else {
				_, diags := c.checkDischarged(bodyCtx.exits[ek].Live, allowedOuter, s.Span)
				c.addDiags(diags)
			}
		}
		hCtx := ctx.clone()
		hCtx.unreachable = false
		hCtx.exits = spec.ExitMap{}
		hCtx.cost = spec.CostSummary{}
		if len(failStates) > 0 {
			acc := failStates[0]
			for i := 1; i < len(failStates); i++ {
				var d *spec.Diag
				acc, d = c.joinExitStates(acc, failStates[i], s.Span)
				c.addDiag(d)
			}
			hCtx.delta = acc.Live
			hCtx.pc = acc.PC
			hCtx.facts = acc.Facts
		}
		if s.ErrVar != "" {
			c.bindVar(hCtx, s.ErrVar, builtinNominalType("Refusal"), "", s.Span)
		}
		handlerIR, _ = c.checkStmtBlock(s.Handler, hCtx, expected)
		if !hCtx.unreachable {
			_, diags := c.checkDischarged(hCtx.delta, allowedOuter, s.Span)
			c.addDiags(diags)
		}
		for _, ek := range hCtx.exits.SortedKeys() {
			_, diags := c.checkDischarged(hCtx.exits[ek].Live, allowedOuter, s.Span)
			c.addDiags(diags)
		}
		c.mergeBranches(ctx, bodyCtx, hCtx, s.Span)
		ctx.cost = c.costSeq(origCost, c.costSeq(c.costLoop(bodyCtx.cost, s.Retries+1), hCtx.cost))
	} else {
		for _, ek := range bodyCtx.exits.SortedKeys() {
			es := bodyCtx.exits[ek]
			_, diags := c.checkDischarged(es.Live, allowedOuter, s.Span)
			c.addDiags(diags)
			c.addExit(ctx, ek, es, s.Span)
		}
		for o := range ctx.delta {
			if _, stillLive := bodyCtx.delta[o]; !stillLive {
				delete(ctx.delta, o)
			}
		}
		for o, ce := range bodyCtx.consumed {
			putMap(&ctx.consumed, o, ce)
		}
		if bodyCtx.unreachable {
			ctx.unreachable = true
		} else {
			ctx.pc = bodyCtx.pc
		}
		if uEff, ok := ctx.observedEff.Union(bodyCtx.observedEff); ok {
			ctx.observedEff = uEff
		}
		ctx.control = mergeControlSummaries(ctx.control, bodyCtx.control)
		ctx.cost = c.costSeq(origCost, c.costLoop(bodyCtx.cost, s.Retries+1))
	}
	return &spec.IREncore{
		Retries: s.Retries,
		Body:    bodyIR,
		ErrVar:  s.ErrVar,
		Handler: handlerIR,
		Type:    bodyTy,
		Span:    s.Span,
	}, bodyTy
}

func (c *checker) checkRecourseOnExits(bodyIR spec.ExprIR, bodyTy spec.Type, s *spec.RecourseHandlerStmt, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	handledCodes := map[string]bool{}
	for _, code := range s.Codes {
		handledCodes[code] = true
	}

	var matched []spec.ExitState
	var matchedKeys []spec.ExitKind
	for _, ek := range ctx.exits.SortedKeys() {
		if ek.Tag == spec.ExitFail {
			if len(handledCodes) == 0 || handledCodes[ek.Label] {
				matched = append(matched, ctx.exits[ek])
				matchedKeys = append(matchedKeys, ek)
			}
		}
	}
	for _, mk := range matchedKeys {
		delete(ctx.exits, mk)
		ctx.observedEff = ctx.observedEff.WithoutFail(mk.Label)
	}

	hCtx := ctx.clone()
	hCtx.unreachable = false
	hCtx.exits = spec.ExitMap{}
	if len(matched) > 0 {
		acc := matched[0]
		for i := 1; i < len(matched); i++ {
			var d *spec.Diag
			acc, d = c.joinExitStates(acc, matched[i], s.Span)
			c.addDiag(d)
		}
		hCtx.delta = acc.Live
		hCtx.pc = acc.PC
		hCtx.facts = acc.Facts
	}

	var errOrig spec.OriginID
	if s.ErrVar != "" {
		// If a linear try_err origin was present on the fail exit, transfer it to ErrVar!
		var errTy spec.Type = builtinNominalType("Refusal")
		var transferOrig spec.OriginID
		for o, e := range hCtx.delta {
			if e.Binding == "try_err" {
				errTy = e.Type
				transferOrig = o
				delete(hCtx.delta, o)
				break
			}
		}
		bnd := c.bindVar(hCtx, s.ErrVar, errTy, transferOrig, s.Span)
		errOrig = bnd.Origin
	}

	handlerIR, hTy := c.checkStmtBlock(s.Handler, hCtx, ctx.retType)
	// Merge handler exits & normal exit back with ctx.
	c.mergeBranches(ctx, ctx.clone(), hCtx, s.Span)
	resTy := bodyTy
	if resTy == nil {
		resTy = hTy
	}
	return &spec.IRHandle{
		Body:    bodyIR,
		ErrVar:  s.ErrVar,
		ErrOrig: errOrig,
		Codes:   append([]string(nil), s.Codes...),
		Handler: handlerIR,
		Type:    resTy,
		Span:    s.Span,
	}, resTy
}

func (c *checker) checkUsingStmt(s *spec.UsingStmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	valIR, valTy := c.synthExpr(s.Value, ctx)
	forbidUsing := false
	if c.containsCustodySecret(valTy) {
		forbidUsing = true
		c.addDiag(spec.NewDiag(spec.ErrUse, s.Span, "using cannot implicitly close private custody secret %q (%s); call explicit abortSetup/closeLease/abortTallyKey", s.Name, valTy))
	} else if c.prof.Target == spec.TargetGoCustody {
		forbidUsing = true
		c.addDiag(spec.NewDiag(spec.ErrTarget, s.Span, "using statement is forbidden in go_custody; discharge linear custody handles explicitly"))
	}
	var reuseOrig spec.OriginID
	if mv, ok := valIR.(*spec.IRMove); ok && mv.Origin != "" {
		reuseOrig = mv.Origin
	}
	slotID := len(ctx.usingSlots) + 1
	allowedOuter := map[spec.OriginID]bool{}
	for o := range ctx.delta {
		allowedOuter[o] = true
	}
	bodyCtx := ctx.clone()
	bodyCtx.exits = spec.ExitMap{}
	bnd := c.bindVar(bodyCtx, s.Name, valTy, reuseOrig, s.Span)
	if !forbidUsing {
		if bnd.Origin != "" {
			if e, ok := bodyCtx.delta[bnd.Origin]; ok {
				e.UsingSlot = slotID
				bodyCtx.delta[bnd.Origin] = e
			}
		}
		slot := usingSlot{Name: s.Name, Origin: bnd.Origin, SlotID: slotID, Type: valTy, Span: s.Span}
		bodyCtx.usingSlots = append(bodyCtx.usingSlots, slot)
	}

	blockExp := expected
	if blockExp != nil {
		if ep, isUnit := unwrapNoLabel(blockExp).(*spec.TPrim); isUnit && ep.Kind == spec.PrimUnit {
			blockExp = nil
		}
	}
	bodyIR, bodyTy := c.checkStmtBlock(s.Body, bodyCtx, blockExp)

	// G3(b): Close this using slot and discharge all other local linear bindings on normal & non-normal exits.
	if !bodyCtx.unreachable {
		if !forbidUsing && bnd.Origin != "" {
			if e, ok := bodyCtx.delta[bnd.Origin]; ok && !e.Consumed {
				delete(bodyCtx.delta, bnd.Origin)
				c.recordOwnership(s.Span, "cleanup", bnd.Origin, s.Name, "using slot closed on exit")
			}
		}
		_, diags := c.checkDischarged(bodyCtx.delta, allowedOuter, s.Span)
		c.addDiags(diags)
	}
	for _, ek := range bodyCtx.exits.SortedKeys() {
		es := bodyCtx.exits[ek]
		if !forbidUsing && bnd.Origin != "" {
			delete(es.Live, bnd.Origin)
		}
		_, diags := c.checkDischarged(es.Live, allowedOuter, s.Span)
		c.addDiags(diags)
		c.addExit(ctx, ek, es, s.Span)
	}
	// Propagate outer delta consumption, unreachable state, and effects/cost.
	for o := range ctx.delta {
		if _, stillLive := bodyCtx.delta[o]; !stillLive {
			delete(ctx.delta, o)
		}
	}
	for o, ce := range bodyCtx.consumed {
		putMap(&ctx.consumed, o, ce)
	}
	if bodyCtx.unreachable {
		ctx.unreachable = true
	} else {
		ctx.pc = bodyCtx.pc
	}
	if uEff, ok := ctx.observedEff.Union(bodyCtx.observedEff); ok {
		ctx.observedEff = uEff
	}
	ctx.control = mergeControlSummaries(ctx.control, bodyCtx.control)
	ctx.cost = bodyCtx.cost

	return &spec.IRUsing{
		Name:   s.Name,
		Origin: bnd.Origin,
		Slot:   slotID,
		Value:  valIR,
		Body:   bodyIR,
		Type:   bodyTy,
		Span:   s.Span,
	}, bodyTy
}

func (c *checker) applyUsingCleanups(es *spec.ExitState, slots []usingSlot, span spec.Span) {
	// Close remaining slots in reverse registration order.
	for i := len(slots) - 1; i >= 0; i-- {
		sl := slots[i]
		if sl.Origin != "" {
			if _, live := es.Live[sl.Origin]; live {
				delete(es.Live, sl.Origin)
				c.recordOwnership(span, "cleanup", sl.Origin, sl.Name, "using reverse cleanup")
			}
		}
	}
}

func (c *checker) checkScopeStmt(s *spec.ScopeStmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	var issuerIR spec.ExprIR
	if s.Issuer != nil {
		issuerIR, _ = c.synthExpr(s.Issuer, ctx)
	}
	scopeID := spec.ScopeID(s.ScopeVar)
	if scopeID == "" {
		scopeID = c.freshScope("scope")
	}

	bodyCtx := ctx.clone()
	putMap(&bodyCtx.k.scopes, scopeID, true)
	bodyCtx.k.addBinder(spec.Binder{Name: string(scopeID), Kind: spec.Kind{Tag: spec.KindScope}, Span: s.Span})
	bodyCtx.circuit = scopeID
	bodyCtx.exits = spec.ExitMap{}

	blockExp := expected
	if blockExp != nil {
		if ep, isUnit := unwrapNoLabel(blockExp).(*spec.TPrim); isUnit && ep.Kind == spec.PrimUnit {
			blockExp = nil
		}
	}
	bodyIR, bodyTy := c.checkStmtBlock(s.Body, bodyCtx, blockExp)

	// Check scope escape on normal result, return/fail exits, AND existential/closure smuggling (T02-11 -> F4-SCOPE)!
	if d := c.checkScopeEscape(scopeID, bodyTy, bodyCtx.observedEff, s.Span); d != nil {
		c.addDiag(d)
	}
	c.checkScopeSmuggleIR(bodyIR, scopeID)
	if bodyCtx.retType != nil {
		if _, hasRet := bodyCtx.exits[spec.ReturnExit()]; hasRet {
			if d := c.checkScopeEscape(scopeID, bodyCtx.retType, bodyCtx.observedEff, s.Span); d != nil {
				c.addDiag(d)
			}
		}
	}
	// Check every remaining resource scoped to scopeID was drained before leaving scope!
	allowed := map[spec.OriginID]bool{}
	for o := range ctx.delta {
		allowed[o] = true
	}
	if !bodyCtx.unreachable {
		_, diags := c.checkDischarged(bodyCtx.delta, allowed, s.Span)
		c.addDiags(diags)
	}
	for _, ek := range bodyCtx.exits.SortedKeys() {
		es := bodyCtx.exits[ek]
		_, diags := c.checkDischarged(es.Live, allowed, s.Span)
		c.addDiags(diags)
		// Check no surviving binding in es.Live belongs to scopeID.
		for _, e := range es.Live {
			if e.Scope == scopeID {
				c.addDiag(spec.NewDiag(spec.ErrScope, s.Span, "scoped resource %q cannot escape scope %s", e.Binding, scopeID))
			}
		}
		c.addExit(ctx, ek, es, s.Span)
	}
	// Propagate outer delta consumption, consumed records, effects, pc, and reachability.
	for o := range ctx.delta {
		if _, stillLive := bodyCtx.delta[o]; !stillLive {
			delete(ctx.delta, o)
		}
	}
	for o, ce := range bodyCtx.consumed {
		putMap(&ctx.consumed, o, ce)
	}
	if uEff, ok := ctx.observedEff.Union(bodyCtx.observedEff); ok {
		ctx.observedEff = uEff
	}
	ctx.control = mergeControlSummaries(ctx.control, bodyCtx.control)
	ctx.cost = bodyCtx.cost
	if bodyCtx.unreachable {
		ctx.unreachable = true
	} else {
		ctx.pc = bodyCtx.pc
	}

	return &spec.IRScope{
		Scope:  scopeID,
		Issuer: issuerIR,
		Body:   bodyIR,
		Type:   bodyTy,
		Span:   s.Span,
	}, bodyTy
}

func (c *checker) checkOpenStmt(s *spec.OpenStmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	targetIR, targetTy := c.synthExpr(s.Target, ctx)
	in, lbl := spec.UnwrapLabel(c.resolveType(targetTy, ctx.k))
	ex, ok := in.(*spec.TExists)
	if !ok {
		c.addDiag(spec.NewDiag(spec.ErrType, s.Span, "open requires an existential value, got %s", targetTy))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: s.Span}, u
	}

	bodyCtx := ctx.clone()
	bodyCtx.pc = ctx.pc.Meet(lbl)
	bodyCtx.exits = spec.ExitMap{}
	skName := c.freshSkolem(s.Static)
	c.skolemDepth++
	defer func() { c.skolemDepth-- }()
	c.registerSkolem(skName, c.skolemDepth)
	putMap(&bodyCtx.k.skolems, skName, ex.Binder.Kind)
	bodyCtx.k.addBinder(spec.Binder{Name: skName, Kind: ex.Binder.Kind, Span: s.Span})
	if s.Static != "" && s.Static != skName {
		putMap(&bodyCtx.k.skAliases, s.Static, skName)
		bodyCtx.k.addBinder(spec.Binder{Name: s.Static, Kind: ex.Binder.Kind, Span: s.Span})
		switch ex.Binder.Kind.Tag {
		case spec.KindType, spec.KindData:
			putMap(&bodyCtx.k.typeEqs, s.Static, spec.Type(&spec.TVar{Name: skName, Kind: ex.Binder.Kind, Skolem: true}))
		case spec.KindNat:
			putMap(&bodyCtx.k.natEqs, s.Static, spec.NatVar(skName))
		}
	}

	sub := newSubstMap()
	sub.bind(ex.Binder.Name, makeRigidStaticVal(skName, ex.Binder.Kind))
	for _, w := range ex.Where {
		sw := sub.applyPredicate(w)
		if sw.Constraint != nil {
			bodyCtx.facts = append(bodyCtx.facts, *sw.Constraint)
		} else if sw.Kind == spec.PredLacks {
			bodyCtx.k.addLacks(sw.RowVar, sw.Field)
		} else if tv, okT := sw.TypeArg.(*spec.TVar); okT {
			bodyCtx.k.addPred(tv.Name, sw.Kind)
		}
	}

	unpackedTy := spec.WrapLabel(sub.applyType(ex.Body), lbl)
	bnd := c.bindVar(bodyCtx, s.Binding, unpackedTy, "", s.Span)

	blockExp := expected
	if blockExp != nil {
		if ep, isUnit := unwrapNoLabel(blockExp).(*spec.TPrim); isUnit && ep.Kind == spec.PrimUnit {
			blockExp = nil
		}
	}
	bodyIR, bodyTy := c.checkStmtBlock(s.Body, bodyCtx, blockExp)
	bodyTy = c.resolveType(bodyTy, bodyCtx.k)

	// Check skolem does not escape result type, return type, or effects (T02-07 F4-ESCAPE / T02-11 F4-SCOPE)!
	checkEscape := func(t spec.Type) {
		if containsStaticName(t, skName) || effMentions(bodyCtx.observedEff, skName) {
			code := spec.ErrEscape
			if ex.Binder.Kind.Tag == spec.KindScope {
				code = spec.ErrScope
			}
			c.addDiag(spec.NewDiag(
				code,
				s.Span,
				"existential witness %q escapes open block in %s",
				skName, t,
			))
		}
	}
	checkEscape(bodyTy)
	if _, hasRet := bodyCtx.exits[spec.ReturnExit()]; hasRet && ctx.retType != nil {
		checkEscape(ctx.retType)
	}

	// Check return statements inside `open` body did not return a value whose concrete type mentions skName!
	c.checkReturnSkolemEscape(bodyIR, skName, ex.Binder.Kind.Tag == spec.KindScope)
	if ex.Binder.Kind.Tag == spec.KindScope {
		c.checkScopeSmuggleIR(bodyIR, spec.ScopeID(skName))
	}

	// Discharge unpacked linear binding on all exits.
	allowed := map[spec.OriginID]bool{}
	for o := range ctx.delta {
		allowed[o] = true
	}
	if !bodyCtx.unreachable {
		_, diags := c.checkDischarged(bodyCtx.delta, allowed, s.Span)
		c.addDiags(diags)
	}
	for _, ek := range bodyCtx.exits.SortedKeys() {
		es := bodyCtx.exits[ek]
		_, diags := c.checkDischarged(es.Live, allowed, s.Span)
		c.addDiags(diags)
		c.addExit(ctx, ek, es, s.Span)
	}
	for o := range ctx.delta {
		if _, stillLive := bodyCtx.delta[o]; !stillLive {
			delete(ctx.delta, o)
		}
	}
	for o, ce := range bodyCtx.consumed {
		putMap(&ctx.consumed, o, ce)
	}
	if uEff, ok := ctx.observedEff.Union(bodyCtx.observedEff); ok {
		ctx.observedEff = uEff
	}
	ctx.control = mergeControlSummaries(ctx.control, bodyCtx.control)
	ctx.cost = bodyCtx.cost
	if bodyCtx.unreachable {
		ctx.unreachable = true
	} else {
		ctx.pc = bodyCtx.pc
	}

	return &spec.IROpen{
		Target:  targetIR,
		Skolem:  skName,
		Binding: s.Binding,
		Origin:  bnd.Origin,
		Body:    bodyIR,
		Type:    bodyTy,
		Span:    s.Span,
	}, bodyTy
}

type rulingShape struct {
	verdictChoice *spec.ChoiceDefIR
	verdictArgs   []spec.StaticVal
	hasReason     bool
	reasonTy      spec.Type
	recourseSeq   *spec.TSeq
	retLbl        spec.Label
}

func rulingVariantName(kind string) string {
	switch kind {
	case "grant":
		return "Grant"
	case "deny":
		return "Deny"
	case "defer":
		return "Defer"
	case "escalate":
		return "Escalate"
	default:
		return kind
	}
}

func isVerdictChoice(ch *spec.ChoiceDefIR) bool {
	if ch == nil {
		return false
	}
	for _, v := range ch.Variants {
		switch v.Name {
		case "Grant", "Deny", "Defer", "Escalate":
			return true
		}
	}
	return false
}

func (c *checker) lookupChoiceByNominal(nm *spec.TNominal) *spec.ChoiceDefIR {
	if nm == nil {
		return nil
	}
	if def, ok := c.choiceDefs[nm.ID.Name]; ok && def.ID == nm.ID {
		return def
	}
	for _, def := range c.choiceDefs {
		if def.ID == nm.ID {
			return def
		}
	}
	return nil
}

func (c *checker) resolveRulingShape(retTy spec.Type, ctx *checkCtx) *rulingShape {
	if retTy == nil {
		return nil
	}
	resolved := c.resolveType(retTy, ctx.k)
	in, retLbl := spec.UnwrapLabel(resolved)
	if opt, ok := in.(*spec.TOption); ok && opt.Elem != nil {
		in, _ = spec.UnwrapLabel(c.resolveType(opt.Elem, ctx.k))
	}
	inspectFields := func(fields []spec.RowField) *rulingShape {
		var rs rulingShape
		rs.retLbl = retLbl
		for _, f := range fields {
			ft := c.resolveType(f.Type, ctx.k)
			fIn, _ := spec.UnwrapLabel(ft)
			switch f.Name {
			case "verdict":
				if vNom, okV := fIn.(*spec.TNominal); okV {
					if ch := c.lookupChoiceByNominal(vNom); isVerdictChoice(ch) {
						rs.verdictChoice = ch
						rs.verdictArgs = vNom.Args
					}
				}
			case "reason":
				rs.hasReason = true
				rs.reasonTy = ft
			case "recourse":
				if sq, okS := fIn.(*spec.TSeq); okS {
					rs.recourseSeq = sq
				}
			}
		}
		if rs.verdictChoice != nil {
			return &rs
		}
		return nil
	}

	switch t := in.(type) {
	case *spec.TNominal:
		if flds, ok := c.instantiateRecordFields(t); ok {
			rfs := make([]spec.RowField, len(flds))
			for i, f := range flds {
				rfs[i] = spec.RowField{Name: f.Name, Type: f.Type}
			}
			return inspectFields(rfs)
		}
		if ch := c.lookupChoiceByNominal(t); isVerdictChoice(ch) {
			return &rulingShape{
				verdictChoice: ch,
				verdictArgs:   t.Args,
				retLbl:        retLbl,
			}
		}
	case *spec.TRecord:
		rec := c.resolveRecord(t, ctx.k)
		return inspectFields(rec.Fields)
	}
	return nil
}

func isUnitType(t spec.Type) bool {
	if t == nil {
		return false
	}
	p, ok := unwrapNoLabel(t).(*spec.TPrim)
	return ok && p.Kind == spec.PrimUnit
}

func (c *checker) checkRecourseNoteStmt(s *spec.RecourseNoteStmt, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	u := &spec.TPrim{Kind: spec.PrimUnit}
	shape := c.resolveRulingShape(ctx.retType, ctx)
	if shape == nil || shape.recourseSeq == nil {
		valIR, _ := c.synthExpr(s.Value, ctx)
		c.addDiag(spec.NewDiag(
			spec.ErrType,
			s.Span,
			"recourse note requires a ruling return type with a recourse sequence field, got %s",
			ctx.retType,
		))
		ctx.recourseList = append(ctx.recourseList, valIR)
		return valIR, u
	}

	elemTy := c.resolveType(shape.recourseSeq.Elem, ctx.k)
	if !c.typeSatisfiesPredicate(elemTy, spec.PredData) {
		c.addDiag(spec.NewDiag(spec.ErrKind, s.Span, "recourse element type %s fails Data", elemTy))
	}
	valIR := c.checkExpr(s.Value, elemTy, ctx)
	_, valLbl := spec.UnwrapLabel(c.resolveType(valIR.IRType(), ctx.k))
	if d := c.checkFlow(valLbl, ctx.pc, shape.retLbl, s.Span, "recourse note"); d != nil {
		c.addDiag(d)
	}
	ctx.recourseList = append(ctx.recourseList, valIR)
	return valIR, valIR.IRType()
}

func (c *checker) checkRulingStmt(s *spec.RulingStmt, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	u := &spec.TPrim{Kind: spec.PrimUnit}
	never := &spec.TPrim{Kind: spec.PrimNever}

	resTy := ctx.retType
	if resTy == nil {
		resTy = expected
	}
	if resTy == nil {
		resTy = u
	}
	shape := c.resolveRulingShape(resTy, ctx)
	var payIR, reasonIR spec.ExprIR
	var pids []string

	if shape == nil {
		c.addDiag(spec.NewDiag(
			spec.ErrType,
			s.Span,
			"ruling %q requires a declared ruling record or Verdict choice return type, got %s",
			s.Kind, resTy,
		))
		if s.Payload != nil {
			payIR, _ = c.synthExpr(s.Payload, ctx)
		}
		if s.Reason != nil {
			reasonIR, _ = c.synthExpr(s.Reason, ctx)
		}
	} else {
		// 1. Validate payload against the matching Verdict variant.
		wantVar := rulingVariantName(s.Kind)
		var matched *spec.VariantIR
		for i := range shape.verdictChoice.Variants {
			if shape.verdictChoice.Variants[i].Name == wantVar {
				matched = &shape.verdictChoice.Variants[i]
				break
			}
		}
		if matched == nil {
			c.addDiag(spec.NewDiag(
				spec.ErrType,
				s.Span,
				"verdict choice %s has no %q variant for ruling %q",
				shape.verdictChoice.ID.Name, wantVar, s.Kind,
			))
			if s.Payload != nil {
				payIR, _ = c.synthExpr(s.Payload, ctx)
			}
		} else {
			sub := newSubstMap()
			for i, p := range shape.verdictChoice.Params {
				if i < len(shape.verdictArgs) {
					sub.bind(p.Name, shape.verdictArgs[i])
				}
			}
			switch len(matched.Fields) {
			case 0:
				if s.Payload != nil {
					var pTy spec.Type
					payIR, pTy = c.synthExpr(s.Payload, ctx)
					if !isUnitType(c.resolveType(pTy, ctx.k)) {
						c.addDiag(spec.NewDiag(
							spec.ErrType,
							s.Payload.ExprSpan(),
							"ruling %q takes no payload (variant %s is nullary), got %s",
							s.Kind, wantVar, pTy,
						))
					}
				}
			case 1:
				wantPay := c.resolveType(sub.applyType(matched.Fields[0].Type), ctx.k)
				if s.Payload == nil {
					if !isUnitType(wantPay) {
						c.addDiag(spec.NewDiag(
							spec.ErrType,
							s.Span,
							"ruling %q requires a payload of type %s",
							s.Kind, wantPay,
						))
					}
				} else {
					payIR = c.checkExpr(s.Payload, wantPay, ctx)
					_, pLbl := spec.UnwrapLabel(c.resolveType(payIR.IRType(), ctx.k))
					if d := c.checkFlow(pLbl, ctx.pc, shape.retLbl, s.Payload.ExprSpan(), "ruling payload"); d != nil {
						c.addDiag(d)
					}
				}
			default:
				elems := make([]spec.Type, len(matched.Fields))
				for i, f := range matched.Fields {
					elems[i] = c.resolveType(sub.applyType(f.Type), ctx.k)
				}
				tupTy := &spec.TTuple{Elems: elems}
				if s.Payload == nil {
					c.addDiag(spec.NewDiag(
						spec.ErrType,
						s.Span,
						"ruling %q requires a %d-tuple payload of type %s",
						s.Kind, len(elems), tupTy,
					))
				} else {
					payIR = c.checkExpr(s.Payload, tupTy, ctx)
					_, pLbl := spec.UnwrapLabel(c.resolveType(payIR.IRType(), ctx.k))
					if d := c.checkFlow(pLbl, ctx.pc, shape.retLbl, s.Payload.ExprSpan(), "ruling payload"); d != nil {
						c.addDiag(d)
					}
				}
			}
		}

		// 2. Validate optional/required `because` reason clause.
		if shape.hasReason {
			wantReason := c.resolveType(shape.reasonTy, ctx.k)
			if s.Reason != nil {
				reasonIR = c.checkExpr(s.Reason, wantReason, ctx)
				_, rLbl := spec.UnwrapLabel(c.resolveType(reasonIR.IRType(), ctx.k))
				if d := c.checkFlow(rLbl, ctx.pc, shape.retLbl, s.Reason.ExprSpan(), "ruling reason"); d != nil {
					c.addDiag(d)
				}
			} else {
				_, isOpt := unwrapNoLabel(wantReason).(*spec.TOption)
				if !isUnitType(wantReason) && !isOpt {
					c.addDiag(spec.NewDiag(
						spec.ErrType,
						s.Span,
						"ruling %q requires a 'because' reason of type %s",
						s.Kind, wantReason,
					))
				}
			}
		} else if s.Reason != nil {
			reasonIR, _ = c.synthExpr(s.Reason, ctx)
			c.addDiag(spec.NewDiag(
				spec.ErrType,
				s.Reason.ExprSpan(),
				"ruling %q provides a 'because' reason, but return type %s has no reason field",
				s.Kind, resTy,
			))
		}

		// 3. Validate accumulated recourse ladder count bounds [Low, High].
		recCount := uint64(len(ctx.recourseList))
		if shape.recourseSeq != nil {
			cntNat := spec.NatConst(recCount)
			if pid, okP, diag := c.proveConstraint(ctx.facts, spec.CLeq(shape.recourseSeq.Low, cntNat), s.Span); !okP {
				c.addDiag(diag)
			} else if pid != "" {
				pids = append(pids, pid)
			}
			if pid, okP, diag := c.proveConstraint(ctx.facts, spec.CLeq(cntNat, shape.recourseSeq.High), s.Span); !okP {
				c.addDiag(diag)
			} else if pid != "" {
				pids = append(pids, pid)
			}
		} else if recCount > 0 {
			c.addDiag(spec.NewDiag(
				spec.ErrType,
				s.Span,
				"ruling %q accumulated %d recourse note(s), but return type %s has no recourse sequence field",
				s.Kind, recCount, resTy,
			))
		}

		// 4. Implicit-flow check: pc must flow to ruling return audience.
		if d := c.checkFlow(spec.PublicLabel(), ctx.pc, shape.retLbl, s.Span, "ruling "+s.Kind); d != nil {
			c.addDiag(d)
		}
	}

	var args []spec.ExprIR
	if payIR != nil {
		args = append(args, payIR)
	}
	if reasonIR != nil {
		args = append(args, reasonIR)
	}
	cleanupSt := ctx.snapshotExitState(ctx.pc)
	c.applyUsingCleanups(&cleanupSt, ctx.usingSlots, s.Span)
	c.addExit(ctx, spec.ReturnExit(), cleanupSt, s.Span)
	ctx.unreachable = true
	primIR := &spec.IRPrim{Op: "ruling_" + s.Kind, Args: args, ProofIDs: pids, Type: resTy, Span: s.Span}
	return &spec.IRReturn{Value: primIR, Type: resTy, Span: s.Span}, never
}

var _ = big.NewInt // ensure math/big stays cleanly available if needed
