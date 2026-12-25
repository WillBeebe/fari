package core

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"math/big"
)

func (c *checker) elabIfExpr(x *spec.IfExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	c.checkOpenTailsClosed(ctx, "conditional expression", x.Span)
	condIR, condTy := c.synthExpr(x.Cond, ctx)
	condIn, condLbl := spec.UnwrapLabel(c.resolveType(condTy, ctx.k))
	if d := c.unify(condIn, &spec.TPrim{Kind: spec.PrimBool}, ctx.k, ctx.facts, x.Cond.ExprSpan()); d != nil {
		c.addDiag(d)
	}

	tFacts, fFacts := c.extractCondFacts(x.Cond, ctx)
	branchPC := ctx.pc.Meet(condLbl)

	thenCtx := ctx.clone()
	thenCtx.pc = branchPC
	thenCtx.facts = append(thenCtx.facts, tFacts...)

	elseCtx := ctx.clone()
	elseCtx.pc = branchPC
	elseCtx.facts = append(elseCtx.facts, fFacts...)

	var thenIR, elseIR spec.ExprIR
	var thenTy, elseTy spec.Type
	if expected != nil {
		thenIR = c.checkExpr(x.Then, expected, thenCtx)
		thenTy = expected
		if x.Else != nil {
			elseIR = c.checkExpr(x.Else, expected, elseCtx)
			elseTy = expected
		} else {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			elseIR = &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}
			elseTy = u
		}
	} else {
		thenIR, thenTy = c.synthExpr(x.Then, thenCtx)
		if x.Else != nil {
			elseIR, elseTy = c.synthExpr(x.Else, elseCtx)
		} else {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			elseIR = &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}
			elseTy = u
		}
	}

	resTy := expected
	if resTy == nil {
		var d *spec.Diag
		resTy, d = c.joinTypes(thenTy, elseTy, ctx.k, ctx.facts, x.Span)
		if d != nil {
			c.addDiag(d)
			resTy = thenTy
		}
	}
	resTy = spec.WrapLabel(resTy, condLbl.Meet(ctx.pc))

	// Join normal exit states & non-normal exits.
	c.mergeBranches(ctx, thenCtx, elseCtx, x.Span)
	return &spec.IRIf{Cond: condIR, Then: thenIR, Else: elseIR, Type: resTy, Span: x.Span}, resTy
}

func (c *checker) mergeBranches(dst, a, b *checkCtx, span spec.Span) {
	if u, ok := a.observedEff.Union(b.observedEff); ok {
		if u2, ok2 := dst.observedEff.Union(u); ok2 {
			dst.observedEff = u2
		}
	}
	dst.control = mergeControlSummaries(dst.control, mergeControlSummaries(a.control, b.control))
	dst.cost = c.costBranch(a.cost, b.cost)

	// Merge non-normal exit maps.
	mergedExits, diags := c.joinExitMaps(a.exits, b.exits, span)
	c.addDiags(diags)
	dst.exits = mergedExits

	switch {
	case a.unreachable && b.unreachable:
		dst.unreachable = true
	case a.unreachable:
		dst.delta = b.delta
		dst.consumed = b.consumed
		dst.addUnshadowedFactsFrom(b)
		dst.pc = b.pc
		dst.senderTail = b.senderTail
	case b.unreachable:
		dst.delta = a.delta
		dst.consumed = a.consumed
		dst.addUnshadowedFactsFrom(a)
		dst.pc = a.pc
		dst.senderTail = a.senderTail
	default:
		sa := a.snapshotExitState(spec.PublicLabel())
		sb := b.snapshotExitState(spec.PublicLabel())
		joined, diag := c.joinExitStates(sa, sb, span)
		c.addDiag(diag)
		dst.delta = joined.Live
		for _, f := range joined.Facts {
			if !factMentionsBound(f, a.boundHere) && !factMentionsBound(f, b.boundHere) {
				dst.addFact(f)
			}
		}
		for _, dropped := range joined.Dropped {
			c.recordOwnership(span, "drop", dropped, "", "affine right forfeited at join")
		}
		// Note: outer dst.pc is restored on postdominating join when both arms reach it!
	}
}

func (c *checker) elabMatchExpr(x *spec.MatchExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	c.checkOpenTailsClosed(ctx, "match expression", x.Span)

	scrutIRs := make([]spec.ExprIR, len(x.Scrutinees))
	scrutTys := make([]spec.Type, len(x.Scrutinees))
	scrutLbl := ctx.pc
	hasGADT := false

	for i, sc := range x.Scrutinees {
		scrutIRs[i], scrutTys[i] = c.synthExpr(sc, ctx)
		in, l := spec.UnwrapLabel(c.resolveType(scrutTys[i], ctx.k))
		scrutLbl = scrutLbl.Meet(l)
		if nm, ok := in.(*spec.TNominal); ok {
			if ch, okC := c.choiceDefs[nm.ID.Name]; okC && ch.ID == nm.ID && ch.IsGADT {
				hasGADT = true
			}
		}
	}

	// Chapter 01: Indexed elimination (GADT) requires an expected result type.
	if hasGADT && expected == nil {
		c.addDiag(spec.NewDiag(
			spec.ErrInfer,
			x.Span,
			"match on indexed choice (GADT) requires an expected result type",
		))
	}

	// Build coverage columns & rows and verify coverage via deps.Bounds.CheckCoverage.
	cols := make([]spec.CoverageColumn, len(scrutTys))
	for i, st := range scrutTys {
		cols[i] = c.buildCoverageColumn(st, ctx.k, ctx.facts)
	}
	rows := make([]spec.CoverageRow, len(x.Arms))
	for i, arm := range x.Arms {
		rows[i] = spec.CoverageRow{
			Index:    i,
			Patterns: arm.Patterns,
			Guarded:  arm.Guard != nil,
			Span:     arm.Span,
		}
	}
	if c.deps.Bounds != nil {
		covRes, covDiags := c.deps.Bounds.CheckCoverage(cols, rows, c.prof, x.Span)
		c.addDiags(covDiags)
		c.coverageSums = append(c.coverageSums, spec.CoverageSummary{
			Span:        x.Span,
			TotalTuples: covRes.TotalTuples,
			Covered:     covRes.Covered,
			Exhaustive:  covRes.Exhaustive,
		})
	}

	irArms := make([]spec.IRCaseArm, 0, len(x.Arms))
	armCtxs := make([]*checkCtx, 0, len(x.Arms))
	var resTy spec.Type = expected

	for _, arm := range x.Arms {
		armCtx := ctx.clone()
		armCtx.pc = scrutLbl
		savedDepth := c.skolemDepth

		if len(arm.Patterns) != len(scrutTys) {
			c.addDiag(spec.NewDiag(
				spec.ErrType,
				arm.Span,
				"match arm has %d pattern(s), expected %d",
				len(arm.Patterns), len(scrutTys),
			))
		}

		var bindings []spec.IRPatBind
		var armSkolems []string
		for i := 0; i < len(arm.Patterns) && i < len(scrutTys); i++ {
			bnds, sks := c.bindPattern(arm.Patterns[i], scrutTys[i], armCtx)
			bindings = append(bindings, bnds...)
			armSkolems = append(armSkolems, sks...)
		}
		if len(armSkolems) > 0 {
			c.skolemDepth++
			for _, sk := range armSkolems {
				c.registerSkolem(sk, c.skolemDepth)
			}
		}

		// Check guard (must be pure, total, and cannot move linear/affine values).
		var guardIR spec.ExprIR
		if arm.Guard != nil {
			guardCtx := armCtx.clone()
			guardCtx.inGuard = true
			guardCtx.allowedEff = spec.PureEffects()
			var gTy spec.Type
			guardIR, gTy = c.synthExpr(arm.Guard, guardCtx)
			gIn, gLbl := spec.UnwrapLabel(c.resolveType(gTy, guardCtx.k))
			if d := c.unify(gIn, &spec.TPrim{Kind: spec.PrimBool}, guardCtx.k, guardCtx.facts, arm.Guard.ExprSpan()); d != nil {
				c.addDiag(d)
			}
			armCtx.pc = armCtx.pc.Meet(gLbl)
			tf, _ := c.extractCondFacts(arm.Guard, armCtx)
			armCtx.facts = append(armCtx.facts, tf...)
		}

		// Local expected type resolved under armCtx.k (applies GADT equalities like T=Bool ONLY in this arm!).
		var armExpected spec.Type
		if expected != nil {
			armExpected = c.resolveType(expected, armCtx.k)
		}

		var bodyIR spec.ExprIR
		var armTy spec.Type
		isRest := false
		if len(arm.Stmts) > 0 {
			if len(arm.Stmts) == 1 {
				if _, okR := arm.Stmts[0].(*spec.RestStmt); okR {
					isRest = true
				}
			}
			bodyIR, armTy = c.checkStmtBlock(arm.Stmts, armCtx, armExpected)
		} else if arm.Body != nil {
			if armExpected != nil {
				bodyIR = c.checkExpr(arm.Body, armExpected, armCtx)
				armTy = armExpected
			} else {
				bodyIR, armTy = c.synthExpr(arm.Body, armCtx)
			}
		} else {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			bodyIR = &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: arm.Span}
			armTy = u
		}

		// Check hidden existential skolems from GADT constructor do not escape!
		for _, sk := range armSkolems {
			if containsStaticName(armTy, sk) || effMentions(armCtx.observedEff, sk) {
				c.addDiag(spec.NewDiag(spec.ErrEscape, arm.Span, "hidden constructor witness %q escapes match arm", sk))
			}
		}

		// Check every pattern-bound linear obligation is discharged on normal exit of this arm.
		patAllowed := map[spec.OriginID]bool{}
		for o := range ctx.delta {
			patAllowed[o] = true
		}
		var dropped []spec.OriginID
		if !armCtx.unreachable {
			var diags []*spec.Diag
			dropped, diags = c.checkDischarged(armCtx.delta, patAllowed, arm.Span)
			c.addDiags(diags)
			for _, o := range dropped {
				delete(armCtx.delta, o)
			}
		}

		if expected == nil && !isRest && !armCtx.unreachable {
			if resTy == nil {
				resTy = armTy
			} else {
				var d *spec.Diag
				resTy, d = c.joinTypes(resTy, armTy, ctx.k, ctx.facts, arm.Span)
				if d != nil {
					c.addDiag(d)
				}
			}
		}

		irArms = append(irArms, spec.IRCaseArm{
			Patterns: arm.Patterns,
			Guard:    guardIR,
			Bindings: bindings,
			Body:     bodyIR,
			Dropped:  dropped,
			IsRest:   isRest,
			Span:     arm.Span,
		})
		c.skolemDepth = savedDepth
		armCtxs = append(armCtxs, armCtx)
	}

	// Join all arm exit states back into ctx.
	if len(armCtxs) > 0 {
		acc := armCtxs[0]
		for i := 1; i < len(armCtxs); i++ {
			next := ctx.clone()
			c.mergeBranches(next, acc, armCtxs[i], x.Span)
			acc = next
		}
		ctx.observedEff = acc.observedEff
		ctx.control = mergeControlSummaries(ctx.control, acc.control)
		ctx.cost = acc.cost
		ctx.exits = acc.exits
		ctx.delta = acc.delta
		ctx.consumed = acc.consumed
		ctx.senderTail = acc.senderTail
		ctx.pc = acc.pc
		ctx.addUnshadowedFactsFrom(acc)
		ctx.unreachable = acc.unreachable
	}

	if resTy == nil {
		resTy = &spec.TPrim{Kind: spec.PrimUnit}
	}
	resTy = spec.WrapLabel(resTy, scrutLbl)
	return &spec.IRCase{Scrutinees: scrutIRs, Arms: irArms, Type: resTy, Span: x.Span}, resTy
}

func (c *checker) buildCoverageColumn(t spec.Type, k *staticEnv, facts []spec.Constraint) spec.CoverageColumn {
	in := unwrapNoLabel(c.resolveType(t, k))
	switch x := in.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return spec.CoverageColumn{Name: "Bool", IsBool: true}
		}
		return spec.CoverageColumn{Name: x.String(), IsOpen: true}
	case *spec.TTuple:
		subCols := make([]spec.CoverageColumn, len(x.Elems))
		for i, el := range x.Elems {
			subCols[i] = c.buildCoverageColumn(el, k, facts)
		}
		return spec.CoverageColumn{
			Name: x.String(),
			Variants: []spec.CoverageVariant{
				{Name: "", Arity: len(x.Elems), SubColumns: subCols},
			},
		}
	case *spec.TOption:
		return spec.CoverageColumn{
			Name: "Option",
			Variants: []spec.CoverageVariant{
				{Name: "None", Arity: 0},
				{Name: "Some", Arity: 1, SubColumns: []spec.CoverageColumn{c.buildCoverageColumn(x.Elem, k, facts)}},
			},
		}
	case *spec.TResult:
		return spec.CoverageColumn{
			Name: "Result",
			Variants: []spec.CoverageVariant{
				{Name: "Ok", Arity: 1, SubColumns: []spec.CoverageColumn{c.buildCoverageColumn(x.Ok, k, facts)}},
				{Name: "Err", Arity: 1, SubColumns: []spec.CoverageColumn{c.buildCoverageColumn(x.Err, k, facts)}},
			},
		}
	case *spec.TNominal:
		if ch, ok := c.choiceDefs[x.ID.Name]; ok && ch.ID == x.ID {
			sub := newSubstMap()
			for i, p := range ch.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			vars := make([]spec.CoverageVariant, len(ch.Variants))
			for i, v := range ch.Variants {
				impossible := false
				if len(v.RetArgs) == len(x.Args) {
					if !c.gadtIndicesCompatible(v.RetArgs, x.Args, k, facts) {
						impossible = true
					}
				}
				subCols := make([]spec.CoverageColumn, len(v.Fields))
				for j, f := range v.Fields {
					subCols[j] = c.buildCoverageColumn(sub.applyType(f.Type), k, facts)
				}
				vars[i] = spec.CoverageVariant{
					Name:       v.Name,
					Arity:      len(v.Fields),
					SubColumns: subCols,
					Impossible: impossible,
				}
			}
			return spec.CoverageColumn{Name: ch.ID.Name, Variants: vars}
		}
	case *spec.TQuantity:
		lo, lok := x.Low.IsConst()
		hi, hok := x.High.IsConst()
		if lok && hok {
			return spec.CoverageColumn{Name: x.String(), HasRange: true, RangeLow: lo, RangeHigh: hi}
		}
	case *spec.TFin:
		if nv, ok := x.N.IsConst(); ok && nv.Sign() >= 0 {
			return spec.CoverageColumn{
				Name:      x.String(),
				HasRange:  true,
				RangeLow:  big.NewInt(0),
				RangeHigh: new(big.Int).Sub(nv, big.NewInt(1)),
			}
		}
	}
	return spec.CoverageColumn{Name: in.String(), IsOpen: true}
}

func (c *checker) gadtIndicesCompatible(retArgs, scrutArgs []spec.StaticVal, k *staticEnv, facts []spec.Constraint) bool {
	for i := range retArgs {
		ra := retArgs[i]
		sa := scrutArgs[i]
		switch ra.Kind.Tag {
		case spec.KindType, spec.KindData:
			rt := c.resolveType(ra.Type, k)
			st := c.resolveType(sa.Type, k)
			if _, ok := rt.(*spec.TVar); ok {
				continue
			}
			if _, ok := st.(*spec.TVar); ok {
				continue
			}
			if !spec.EqualType(rt, st) {
				// Distinct concrete head constructors (e.g. Status vs Bool) -> impossible!
				return false
			}
		case spec.KindNat:
			rn := c.resolveNat(ra.Nat, k)
			sn := c.resolveNat(sa.Nat, k)
			if rConst, ok1 := rn.IsConst(); ok1 {
				if sConst, ok2 := sn.IsConst(); ok2 && rConst.Cmp(sConst) != 0 {
					return false
				}
			}
		}
	}
	return true
}

func (c *checker) bindPattern(pat spec.Pattern, scrutTy spec.Type, ctx *checkCtx) ([]spec.IRPatBind, []string) {
	if pat == nil {
		return nil, nil
	}
	scrutTy = c.resolveType(scrutTy, ctx.k)
	in, lbl := spec.UnwrapLabel(scrutTy)

	switch p := pat.(type) {
	case *spec.WildPat:
		// Chapter 04: Discarding a linear value with `_` is an error (F4-USE)!
		if c.typeDiscipline(scrutTy) == spec.UseLinear {
			c.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "cannot discard linear value of type %s with wildcard '_'", scrutTy))
		}
		return nil, nil

	case *spec.VarPat:
		b := c.bindVar(ctx, p.Name, scrutTy, "", p.Span)
		return []spec.IRPatBind{{Name: p.Name, Origin: b.Origin, Type: scrutTy}}, nil

	case *spec.TuplePat:
		tt, ok := in.(*spec.TTuple)
		if !ok || len(tt.Elems) != len(p.Elems) {
			c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "tuple pattern arity mismatch against %s", scrutTy))
			return nil, nil
		}
		var bnds []spec.IRPatBind
		var sks []string
		for i, sub := range p.Elems {
			b, s := c.bindPattern(sub, spec.WrapLabel(tt.Elems[i], lbl), ctx)
			bnds = append(bnds, b...)
			sks = append(sks, s...)
		}
		return bnds, sks

	case *spec.CtorPat:
		// Built-in Option / Result constructors.
		if opt, ok := in.(*spec.TOption); ok {
			if p.Name == "None" {
				if len(p.Args) != 0 {
					c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "None pattern takes 0 arguments"))
				}
				return nil, nil
			}
			if p.Name == "Some" {
				if len(p.Args) != 1 {
					c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "Some pattern takes 1 argument"))
					return nil, nil
				}
				return c.bindPattern(p.Args[0], spec.WrapLabel(opt.Elem, lbl), ctx)
			}
		}
		if rt, ok := in.(*spec.TResult); ok {
			if p.Name == "Ok" && len(p.Args) == 1 {
				return c.bindPattern(p.Args[0], spec.WrapLabel(rt.Ok, lbl), ctx)
			}
			if p.Name == "Err" && len(p.Args) == 1 {
				return c.bindPattern(p.Args[0], spec.WrapLabel(rt.Err, lbl), ctx)
			}
		}

		// User nominal choice (including GADT index equalities and hidden existentials!).
		nm, ok := in.(*spec.TNominal)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "constructor pattern %s cannot match type %s", p.Name, scrutTy))
			return nil, nil
		}
		ch, okC := c.choiceDefs[nm.ID.Name]
		if !okC || ch.ID != nm.ID {
			c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "type %s is not a choice", nm.ID))
			return nil, nil
		}
		if p.Qualifier != "" && p.Qualifier != ch.ID.Name {
			c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "constructor %s.%s does not belong to choice %s", p.Qualifier, p.Name, ch.ID.Name))
			return nil, nil
		}
		var variant *spec.VariantIR
		for i := range ch.Variants {
			if ch.Variants[i].Name == p.Name {
				variant = &ch.Variants[i]
				break
			}
		}
		if variant == nil {
			c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "choice %s has no variant %q", ch.ID.Name, p.Name))
			return nil, nil
		}
		if len(p.Args) != len(variant.Fields) {
			c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "variant %s.%s expects %d pattern arg(s), got %d", ch.ID.Name, variant.Name, len(variant.Fields), len(p.Args)))
		}

		// Open hidden constructor existentials as fresh rigid skolems.
		sub := newSubstMap()
		var sks []string
		for _, ex := range variant.Exist {
			sk := c.freshSkolem(ex.Name)
			sks = append(sks, sk)
			putMap(&ctx.k.skolems, sk, ex.Kind)
			ctx.k.addBinder(spec.Binder{Name: sk, Kind: ex.Kind, Span: p.Span})
			sub.bind(ex.Name, makeRigidStaticVal(sk, ex.Kind))
		}
		for i, param := range ch.Params {
			if i < len(nm.Args) {
				sub.bind(param.Name, nm.Args[i])
			}
		}

		// Learn local GADT index equalities (e.g., T = Bool in Request<T> -> T01-10, T01-11)!
		if len(variant.RetArgs) == len(nm.Args) {
			for i := range variant.RetArgs {
				ra := sub.applyStaticVal(variant.RetArgs[i])
				sa := nm.Args[i]
				switch ra.Kind.Tag {
				case spec.KindType, spec.KindData:
					if sv, okV := c.resolveType(sa.Type, ctx.k).(*spec.TVar); okV {
						putMap(&ctx.k.typeEqs, sv.Name, ra.Type)
					}
				case spec.KindNat:
					if len(sa.Nat.Terms) == 1 && sa.Nat.Terms[0].Coeff.Cmp(big.NewInt(1)) == 0 &&
						(sa.Nat.Const == nil || sa.Nat.Const.Sign() == 0) {
						putMap(&ctx.k.natEqs, sa.Nat.Terms[0].Var, ra.Nat)
					}
					ctx.facts = append(ctx.facts, spec.CEq(sa.Nat, ra.Nat))
				}
			}
		}

		var bnds []spec.IRPatBind
		for i := 0; i < len(p.Args) && i < len(variant.Fields); i++ {
			ft := spec.WrapLabel(sub.applyType(variant.Fields[i].Type), lbl)
			b, s := c.bindPattern(p.Args[i], ft, ctx)
			bnds = append(bnds, b...)
			sks = append(sks, s...)
		}
		return bnds, sks

	case *spec.LitPat:
		if p.Expr != nil {
			// A printable string can spell a UTF-8 literal in a typed
			// pattern, just as it can in a typed binding. Keep its exact
			// byte length for the subtype check. Raw bytes stay distinct.
			var expected spec.Type
			if _, str := p.Expr.(*spec.StringLitExpr); str {
				if tb, ok := in.(*spec.TBytes); ok && tb.Kind == spec.BytesUtf8 {
					expected = tb
				}
			}
			_, lt := c.elaborateExpr(p.Expr, ctx, expected)
			// Check literal compatibility against scrutinee type.
			lIn := unwrapNoLabel(c.resolveType(lt, ctx.k))
			if q1, ok1 := lIn.(*spec.TQuantity); ok1 {
				if q2, ok2 := in.(*spec.TQuantity); ok2 {
					if d := c.unifyDim(q1.Dim, q2.Dim, p.Span); d != nil {
						c.addDiag(d)
					}
					return nil, nil
				}
			}
			if _, _, d := c.isSubtype(lIn, in, ctx.k, ctx.facts, p.Span); d != nil {
				c.addDiag(d)
			}
		}
		return nil, nil

	case *spec.RangePat:
		if p.Low != nil {
			c.synthExpr(p.Low, ctx)
		}
		if p.High != nil {
			c.synthExpr(p.High, ctx)
		}
		return nil, nil

	case *spec.ContainsPat:
		if _, ok := c.phrases[p.SetName]; !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, p.Span, "unknown phrase set %q", p.SetName))
		}
		return nil, nil
	}
	return nil, nil
}
