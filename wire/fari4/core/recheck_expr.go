package core

import (
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// recheckExpr independently verifies every ANF ExprIR node against Γ, Δ, Φ, K,
// declarations, and primitive signatures with inference completely disabled.
func (r *rechecker) recheckExpr(ir spec.ExprIR, env *recheckEnv) spec.Type {
	if ir == nil {
		return &spec.TPrim{Kind: spec.PrimUnit}
	}
	r.checkExplicitType(ir.IRType(), ir.IRSpan())

	switch e := ir.(type) {
	case *spec.IRConst:
		return r.recheckConst(e)

	case *spec.IRVar:
		return r.recheckVar(e, env)

	case *spec.IRCopy:
		return r.recheckCopy(e, env)

	case *spec.IRMove:
		return r.recheckMove(e, env)

	case *spec.IRDrop:
		return r.recheckDrop(e, env)

	case *spec.IRLet:
		r.checkExplicitType(e.BindTy, e.Span)
		vTy := r.recheckExpr(e.Value, env)
		if vTy != nil && e.BindTy != nil && !r.equalTypeInEnv(vTy, e.BindTy, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRLet %q value type %s != BindTy %s", e.Name, vTy, e.BindTy))
		}
		r.bindRecheckVar(env, e.Name, e.BindTy, e.Origin, e.Span)
		bTy := r.recheckExpr(e.Body, env)
		return bTy

	case *spec.IRSeq:
		var result spec.Type = &spec.TPrim{Kind: spec.PrimUnit}
		for i, s := range e.Steps {
			stTy := r.recheckExpr(s, env)
			if i == len(e.Steps)-1 {
				result = stTy
			} else if !env.unreachable && stTy != nil && r.typeDiscipline(stTy) == spec.UseLinear {
				// D5 & G4: non-final step in IRSeq must not discard a linear value!
				r.addDiag(spec.NewDiag(spec.ErrUse, s.IRSpan(), "Recheck: IRSeq discards linear value of type %s", stTy))
			}
		}
		r.checkBlockResult("IRSeq", result, e.Type, env, e.Span, false)
		return result

	case *spec.IRTuple:
		return r.recheckTuple(e, env)

	case *spec.IRList:
		return r.recheckList(e, env)

	case *spec.IRRecord:
		return r.recheckRecord(e, env)

	case *spec.IRCtor:
		return r.recheckCtor(e, env)

	case *spec.IRField:
		return r.recheckField(e, env)

	case *spec.IRCoerce:
		if e.From == nil || e.To == nil {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRCoerce missing From/To type"))
			return e.To
		}
		r.checkExplicitType(e.From, e.Span)
		r.checkExplicitType(e.To, e.Span)
		got := r.recheckExpr(e.Value, env)
		if got != nil && !r.equalTypeInEnv(got, e.From, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRCoerce input type %s != From %s", got, e.From))
		}
		if d := r.recheckSafeSubtype(e.From, e.To, env, e.Span); d != nil {
			r.addDiag(d)
		}
		return e.To

	case *spec.IRApply:
		return r.recheckApply(e, env)

	case *spec.IRPrim:
		return r.recheckPrim(e, env)

	case *spec.IRClosure:
		return r.recheckClosure(e, env)

	case *spec.IRPack:
		return r.recheckPack(e, env)

	case *spec.IROpen:
		return r.recheckOpen(e, env)

	case *spec.IRScope:
		return r.recheckScope(e, env)

	case *spec.IRIf:
		condTy := r.recheckExpr(e.Cond, env)
		condIn, condLbl := spec.UnwrapLabel(condTy)
		if bp, ok := condIn.(*spec.TPrim); !ok || bp.Kind != spec.PrimBool {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRIf condition must be Bool, got %s", condTy))
		}
		allowedOuter := map[spec.OriginID]bool{}
		for o := range env.delta {
			allowedOuter[o] = true
		}
		tFacts, fFacts := extractIRCondFacts(e.Cond)
		tEnv := env.clone()
		tEnv.pc = env.pc.Meet(condLbl)
		for _, f := range tFacts {
			tEnv.addFact(f)
		}
		eEnv := env.clone()
		eEnv.pc = env.pc.Meet(condLbl)
		for _, f := range fFacts {
			eEnv.addFact(f)
		}
		thenTy := r.recheckExpr(e.Then, tEnv)
		r.checkBlockResult("IRIf then", thenTy, e.Type, tEnv, e.Span, true)
		if !tEnv.unreachable {
			_, diags := r.checkDischarged(tEnv.delta, allowedOuter, e.Span)
			r.addDiags(diags)
		}
		elseTy := r.recheckExpr(e.Else, eEnv)
		r.checkBlockResult("IRIf else", elseTy, e.Type, eEnv, e.Span, true)
		if !eEnv.unreachable {
			_, diags := r.checkDischarged(eEnv.delta, allowedOuter, e.Span)
			r.addDiags(diags)
		}
		if tEnv.unreachable && !eEnv.unreachable {
			for _, f := range fFacts {
				env.addFact(f)
			}
		} else if eEnv.unreachable && !tEnv.unreachable {
			for _, f := range tFacts {
				env.addFact(f)
			}
		}
		r.mergeRecheckBranches(env, tEnv, eEnv, e.Span)
		// B1(a): Result label must cover condition label joined with PC.
		r.requireLabelCovers(env.pc.Meet(condLbl), e.Type, "IRIf", e.Span)
		return e.Type

	case *spec.IRCase:
		return r.recheckCase(e, env)

	case *spec.IRHandle:
		return r.recheckHandle(e, env)

	case *spec.IREncore:
		return r.recheckEncore(e, env)

	case *spec.IRRepeat:
		return r.recheckRepeat(e, env)

	case *spec.IRUsing:
		return r.recheckUsing(e, env)

	case *spec.IRReturn:
		var valTy spec.Type = &spec.TPrim{Kind: spec.PrimUnit}
		if e.Value != nil {
			valTy = r.recheckExpr(e.Value, env)
		}
		if env.retType != nil {
			// G1: Implicit-flow check — env.pc must flow to enclosing return type label.
			r.requireLabelCovers(env.pc, env.retType, "IRReturn", e.Span)
		}
		if env.retType != nil && valTy != nil && !r.equalTypeInEnv(valTy, env.retType, env) {
			if gp, isNever := unwrapNoLabel(valTy).(*spec.TPrim); !isNever || gp.Kind != spec.PrimNever {
				r.addDiag(spec.NewDiag(
					spec.ErrType,
					e.Span,
					"Recheck: IRReturn value type %s does not match enclosing return type %s",
					valTy, env.retType,
				))
			}
		}
		st := env.snapshotExitState()
		for _, sl := range env.usingSlots {
			delete(st.Live, sl)
		}
		if existing, ok := env.exits[spec.ReturnExit()]; ok {
			j, d := fallbackJoinExits(existing, st, e.Span)
			r.addDiag(d)
			env.exits[spec.ReturnExit()] = j
		} else {
			if env.exits == nil {
				env.exits = make(spec.ExitMap, 1)
			}
			env.exits[spec.ReturnExit()] = st
		}
		env.unreachable = true
		return &spec.TPrim{Kind: spec.PrimNever}

	case *spec.IRBreak:
		st := env.snapshotExitState()
		for _, sl := range env.usingSlots {
			delete(st.Live, sl)
		}
		ek := spec.BreakExit(e.Label)
		if existing, has := env.exits[ek]; has {
			var j spec.ExitState
			var d *spec.Diag
			if r.deps.Uses != nil {
				j, d = r.deps.Uses.JoinExits(existing, st, e.Span)
			} else {
				j, d = fallbackJoinExits(existing, st, e.Span)
			}
			r.addDiag(d)
			env.exits[ek] = j
		} else {
			if env.exits == nil {
				env.exits = make(spec.ExitMap, 1)
			}
			env.exits[ek] = st
		}
		env.unreachable = true
		return &spec.TPrim{Kind: spec.PrimNever}

	case *spec.IRFail:
		msgLbl := spec.PublicLabel()
		if e.Message != nil {
			msgTy := r.recheckExpr(e.Message, env)
			if r.containsCredential(msgTy) || r.containsCustodySecret(msgTy) {
				r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: fail message cannot include Credential or custody secret (%s)", msgTy))
			}
			_, msgLbl = spec.UnwrapLabel(msgTy)
		}
		if r.deps.Uses != nil {
			if d := r.deps.Uses.CheckFlow(msgLbl, env.pc, spec.PublicLabel(), e.Span, "Recheck fail message"); d != nil {
				r.addDiag(d)
			}
		} else if !msgLbl.Meet(env.pc).FlowsTo(spec.PublicLabel()) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: fail message leaks %s to Public", msgLbl.Meet(env.pc)))
		}
		env.control.HasLatentSink = true
		env.control.RequiredSink = spec.PublicLabel()
		if e.Payload != nil {
			payTy := r.recheckExpr(e.Payload, env)
			if r.containsCredential(payTy) || r.containsCustodySecret(payTy) {
				r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: fail payload cannot include Credential or custody secret (%s)", payTy))
			}
			_, payLbl := spec.UnwrapLabel(payTy)
			if r.deps.Uses != nil {
				if d := r.deps.Uses.CheckFlow(payLbl, env.pc, spec.PublicLabel(), e.Span, "Recheck fail payload"); d != nil {
					r.addDiag(d)
				}
			} else if !payLbl.Meet(env.pc).FlowsTo(spec.PublicLabel()) {
				r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: fail payload leaks %s to Public", payLbl.Meet(env.pc)))
			}
		}
		eff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: e.Code}}, "")
		env.recordEff(eff)
		if !eff.SubrowOf(env.allowedEff) {
			r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRFail requires fail<%s> effect", e.Code))
		}
		st := env.snapshotExitState()
		for _, sl := range env.usingSlots {
			delete(st.Live, sl)
		}
		if env.exits == nil {
			env.exits = make(spec.ExitMap, 1)
		}
		env.exits[spec.FailExit(e.Code)] = st
		env.unreachable = true
		return &spec.TPrim{Kind: spec.PrimNever}

	case *spec.IRAbort:
		if r.prof.Target == spec.TargetGoCustody {
			r.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "Recheck: IRAbort is forbidden in go_custody"))
		}
		st := env.snapshotExitState()
		for _, sl := range env.usingSlots {
			delete(st.Live, sl)
		}
		_, diags := r.checkDischarged(st.Live, nil, e.Span)
		r.addDiags(diags)
		env.unreachable = true
		return &spec.TPrim{Kind: spec.PrimNever}

	case *spec.IRFrameSend:
		return r.recheckFrameSend(e, env)

	case *spec.IRServe:
		vTy := r.recheckExpr(e.Value, env)
		_, lbl := spec.UnwrapLabel(vTy)
		if r.deps.Uses != nil {
			if d := r.deps.Uses.CheckFlow(lbl, env.pc, spec.PublicLabel(), e.Span, "Recheck serve"); d != nil {
				r.addDiag(d)
			}
		} else if !lbl.Meet(env.pc).FlowsTo(spec.PublicLabel()) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: serve leaks %s to Public", lbl.Meet(env.pc)))
		}
		env.control.HasLatentSink = true
		env.control.RequiredSink = spec.PublicLabel()
		return &spec.TPrim{Kind: spec.PrimUnit}
	}
	return ir.IRType()
}

// D2: Independently verify IRConst Kind against its declared Type and require Data.
func (r *rechecker) recheckConst(e *spec.IRConst) spec.Type {
	if e.Type == nil {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRConst missing Type"))
		return &spec.TPrim{Kind: spec.PrimUnit}
	}
	if !r.isDataType(e.Type) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRConst cannot forge non-Data type %s", e.Type))
		return e.Type
	}
	in := unwrapNoLabel(e.Type)
	switch e.Kind {
	case spec.ConstUnit:
		if p, ok := in.(*spec.TPrim); !ok || p.Kind != spec.PrimUnit {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstUnit cannot have type %s", e.Type))
		}
	case spec.ConstBool:
		if p, ok := in.(*spec.TPrim); !ok || p.Kind != spec.PrimBool {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstBool cannot have type %s", e.Type))
		}
	case spec.ConstInt:
		qt, ok := in.(*spec.TQuantity)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstInt must have Quantity type, got %s", e.Type))
		} else {
			if !qt.Dim.Equal(e.Dim) {
				r.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "Recheck: ConstInt dimension %s != type dimension %s", e.Dim, qt.Dim))
			}
			if !natConstInRange(e.Uint, qt.Low, qt.High) {
				r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: ConstInt value %d outside interval [%s, %s]", e.Uint, qt.Low, qt.High))
			}
		}
	case spec.ConstString:
		bt, ok := in.(*spec.TBytes)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstString must have Bytes/Ascii/Utf8 type, got %s", e.Type))
		} else {
			if !natConstInRange(uint64(len(e.Str)), bt.Low, bt.High) {
				r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: ConstString length %d outside [%s, %s]", len(e.Str), bt.Low, bt.High))
			}
			if bt.Kind == spec.BytesAscii {
				for i := 0; i < len(e.Str); i++ {
					if e.Str[i] < 32 || e.Str[i] > 126 {
						r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstString contains non-ASCII byte for Ascii type"))
						break
					}
				}
			} else if bt.Kind == spec.BytesUtf8 && !utf8.ValidString(e.Str) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstString contains invalid UTF-8"))
			}
		}
	case spec.ConstBytes:
		bt, ok := in.(*spec.TBytes)
		if !ok || bt.Kind != spec.BytesRaw {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstBytes must have Bytes type, got %s", e.Type))
		} else if !natConstInRange(uint64(len(e.Bytes)), bt.Low, bt.High) {
			r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: ConstBytes length %d outside [%s, %s]", len(e.Bytes), bt.Low, bt.High))
		}
	case spec.ConstGlyphWord:
		sq, ok := in.(*spec.TSeq)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstGlyphWord must have Word/Seq type, got %s", e.Type))
		} else {
			gp, okG := unwrapNoLabel(sq.Elem).(*spec.TPrim)
			if !okG || gp.Kind != spec.PrimGlyph {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: ConstGlyphWord element must be Glyph, got %s", sq.Elem))
			} else {
				for _, g := range e.Glyphs {
					if int(g) >= gp.Alphabet {
						r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: glyph %d exceeds alphabet %d", g, gp.Alphabet))
						break
					}
				}
			}
			if !natConstInRange(uint64(len(e.Glyphs)), sq.Low, sq.High) {
				r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: ConstGlyphWord length %d outside [%s, %s]", len(e.Glyphs), sq.Low, sq.High))
			}
		}
	default:
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unknown IRConst kind %d", e.Kind))
	}
	return e.Type
}

// D1: Lookup variable in Γ (or refrain/payload projection) and verify exact type & discipline.
func (r *rechecker) lookupBoundType(name string, env *recheckEnv) (spec.Type, bool) {
	if ty, ok := env.gamma[name]; ok {
		return ty, true
	}
	// Payload projection `$receipt` from an in-scope TRef binding.
	if strings.HasPrefix(name, "$") && len(name) > 1 {
		base := name[1:]
		if bTy, ok := env.gamma[base]; ok {
			if ref, okR := unwrapNoLabel(bTy).(*spec.TRef); okR {
				return &spec.TSeq{
					Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64},
					Low:  ref.Low,
					High: ref.High,
				}, true
			}
		}
	}
	// First-class top-level monomorphic refrain value.
	if rf, ok := r.refrainByName[name]; ok && len(rf.Params) == 0 {
		ps := make([]spec.Type, len(rf.Args))
		for i, a := range rf.Args {
			ps[i] = a.Type
		}
		return &spec.TFn{
			Params:  ps,
			Ret:     rf.Ret,
			Effects: rf.Effects,
			Control: rf.Control,
		}, true
	}
	return nil, false
}

func (r *rechecker) recheckVar(e *spec.IRVar, env *recheckEnv) spec.Type {
	if strings.HasPrefix(e.Name, "$") && len(e.Name) > 1 {
		base := e.Name[1:]
		if info, ok := env.frameRefs[base]; ok && (info.IsPart || info.IsCancel) {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: cannot project payload $%s from <%s> receipt", base, info.Kind))
		}
	}
	boundTy, ok := r.lookupBoundType(e.Name, env)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unbound variable %q in IRVar", e.Name))
		return e.Type
	}
	if e.Type != nil && !r.equalTypeInEnv(e.Type, boundTy, env) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRVar %q type %s does not match Γ type %s", e.Name, e.Type, boundTy))
	}
	if r.typeDiscipline(boundTy) != spec.UseReusable {
		r.addDiag(spec.NewDiag(
			spec.ErrUse,
			e.Span,
			"Recheck: non-reusable binding %q (%s) must be accessed via IRMove, not IRVar",
			e.Name, boundTy,
		))
	}
	return boundTy
}

func (r *rechecker) recheckCopy(e *spec.IRCopy, env *recheckEnv) spec.Type {
	boundTy, ok := r.lookupBoundType(e.Name, env)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unbound variable %q in IRCopy", e.Name))
		return e.Type
	}
	if e.Type != nil && !r.equalTypeInEnv(e.Type, boundTy, env) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRCopy %q type %s does not match Γ type %s", e.Name, e.Type, boundTy))
	}
	if !r.typeDiscipline(boundTy).CanCopy() {
		r.addDiag(spec.NewDiag(
			spec.ErrUse,
			e.Span,
			"Recheck: IRCopy on non-Copy binding %q of type %s",
			e.Name, boundTy,
		))
	}
	return boundTy
}

func (r *rechecker) recheckMove(e *spec.IRMove, env *recheckEnv) spec.Type {
	boundTy, ok := env.gamma[e.Name]
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unbound variable %q in IRMove", e.Name))
		return e.Type
	}
	if e.Type != nil && !r.equalTypeInEnv(e.Type, boundTy, env) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRMove %q type %s does not match Γ type %s", e.Name, e.Type, boundTy))
	}
	if r.typeDiscipline(boundTy) == spec.UseReusable {
		return boundTy
	}
	expectedOrig := env.origins[e.Name]
	orig := e.Origin
	if orig == "" {
		orig = expectedOrig
	}
	// Verify e.Origin actually belongs to e.Name (directly or via single-use param alias).
	resolved := orig
	if expectedOrig == "" {
		r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRMove of %q has no tracked origin", e.Name))
		return boundTy
	}
	if orig != expectedOrig {
		ownedByOther := false
		for nm, o := range env.origins {
			if nm != e.Name && o == orig {
				ownedByOther = true
				break
			}
		}
		_, origInDelta := env.delta[orig]
		if strings.HasPrefix(string(expectedOrig), "param#") &&
			strings.HasPrefix(string(orig), e.Name+"#") &&
			!ownedByOther && !origInDelta {
			if _, pLive := env.delta[expectedOrig]; pLive {
				if _, alreadyAliased := env.originAlias[orig]; !alreadyAliased {
					if env.originAlias == nil {
						env.originAlias = make(map[spec.OriginID]spec.OriginID, 1)
					}
					env.originAlias[orig] = expectedOrig
					resolved = expectedOrig
				}
			}
		} else {
			r.addDiag(spec.NewDiag(
				spec.ErrUse,
				e.Span,
				"Recheck: IRMove origin %s does not belong to binding %q (expected %s)",
				orig, e.Name, expectedOrig,
			).WithOrigin(string(orig)))
			return boundTy
		}
	}
	entry, live := env.delta[resolved]
	if !live || entry.Consumed {
		r.addDiag(spec.NewDiag(
			spec.ErrUse,
			e.Span,
			"Recheck: IRMove of already-consumed origin %q (%s)",
			e.Name, orig,
		).WithOrigin(string(orig)))
	} else {
		delete(env.delta, resolved)
	}
	return boundTy
}

func (r *rechecker) recheckDrop(e *spec.IRDrop, env *recheckEnv) spec.Type {
	u := &spec.TPrim{Kind: spec.PrimUnit}
	if e.Name != "" {
		boundTy, ok := env.gamma[e.Name]
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unbound variable %q in IRDrop", e.Name))
			return u
		}
		if !r.typeDiscipline(boundTy).CanDrop() {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRDrop cannot discard linear binding %q of type %s", e.Name, boundTy))
		}
		expectedOrig := env.origins[e.Name]
		resolved := e.Origin
		if resolved == "" {
			resolved = expectedOrig
		}
		if resolved != expectedOrig {
			if strings.HasPrefix(string(expectedOrig), "param#") && strings.HasPrefix(string(resolved), e.Name+"#") {
				resolved = expectedOrig
			} else {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRDrop origin %s does not belong to binding %q", resolved, e.Name))
				return u
			}
		}
		if entry, live := env.delta[resolved]; live {
			if !entry.Discipline.CanDrop() {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRDrop cannot discard linear origin %q (%s)", entry.Binding, resolved))
			} else {
				delete(env.delta, resolved)
			}
		}
		return u
	}
	if e.Origin != "" {
		entry, live := env.delta[e.Origin]
		if !live {
			// Check if origin matches a synthetic param origin for a single-param affine drop.
			return u
		}
		if !entry.Discipline.CanDrop() {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRDrop cannot discard linear origin %q (%s)", entry.Binding, e.Origin))
		} else {
			delete(env.delta, e.Origin)
		}
	}
	return u
}

// D3: Composite value nodes checked against element/field/variant declarations.
func (r *rechecker) recheckTuple(e *spec.IRTuple, env *recheckEnv) spec.Type {
	got := make([]spec.Type, len(e.Elems))
	for i, el := range e.Elems {
		got[i] = r.recheckExpr(el, env)
	}
	tt, ok := unwrapNoLabel(e.Type).(*spec.TTuple)
	if !ok || len(tt.Elems) != len(got) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRTuple type %s mismatches %d element(s)", e.Type, len(got)))
		return e.Type
	}
	for i := range got {
		if !r.equalTypeInEnv(got[i], tt.Elems[i], env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRTuple element %d type %s != declared %s", i, got[i], tt.Elems[i]))
		}
	}
	return e.Type
}

func (r *rechecker) recheckList(e *spec.IRList, env *recheckEnv) spec.Type {
	got := make([]spec.Type, len(e.Elems))
	for i, el := range e.Elems {
		got[i] = r.recheckExpr(el, env)
	}
	sqIn, listLbl := spec.UnwrapLabel(e.Type)
	sq, ok := sqIn.(*spec.TSeq)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRList must have Seq type, got %s", e.Type))
		return e.Type
	}
	if !r.isDataType(sq.Elem) {
		r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: IRList element type %s fails Data", sq.Elem))
	}
	if !natConstInRange(uint64(len(got)), sq.Low, sq.High) {
		r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: IRList length %d outside [%s, %s]", len(got), sq.Low, sq.High))
	}
	elemDeclIn, elemDeclLbl := spec.UnwrapLabel(sq.Elem)
	effectiveElemLbl := listLbl.Meet(elemDeclLbl)
	for i, g := range got {
		gIn, gLbl := spec.UnwrapLabel(g)
		if !r.equalTypeInEnv(gIn, elemDeclIn, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRList element %d type %s != %s", i, g, sq.Elem))
		}
		// B1(c): Element label must flow to the list/element declared label (no silent declassification).
		if !gLbl.FlowsTo(effectiveElemLbl) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: IRList element %d widens label from %s to %s", i, gLbl, effectiveElemLbl))
		}
	}
	return e.Type
}

func (r *rechecker) recheckRecord(e *spec.IRRecord, env *recheckEnv) spec.Type {
	gotFields := make(map[string]spec.Type, len(e.Fields))
	for _, f := range e.Fields {
		if _, dup := gotFields[f.Name]; dup {
			r.addDiag(spec.NewDiag(spec.ErrRow, e.Span, "Recheck: duplicate field %q in IRRecord", f.Name))
		}
		gotFields[f.Name] = r.recheckExpr(f.Value, env)
	}
	if e.Nominal != nil {
		def, ok := r.recordsByName[e.Nominal.Name]
		if !ok || def.ID != *e.Nominal {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unknown nominal record %s", *e.Nominal))
			return e.Type
		}
		nom, okN := unwrapNoLabel(e.Type).(*spec.TNominal)
		if !okN || nom.ID != def.ID || len(nom.Args) != len(def.Params) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRRecord type %s does not match nominal %s", e.Type, def.ID))
			return e.Type
		}
		sub := newSubstMap()
		for i, p := range def.Params {
			sub.bind(p.Name, nom.Args[i])
		}
		if len(gotFields) != len(def.Fields) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRRecord %s has %d fields, expected %d", def.ID.Name, len(gotFields), len(def.Fields)))
		}
		for _, df := range def.Fields {
			gt, okF := gotFields[df.Name]
			if !okF {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRRecord %s missing field %q", def.ID.Name, df.Name))
				continue
			}
			want := sub.applyType(df.Type)
			if !r.equalTypeInEnv(gt, want, env) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRRecord %s.%s type %s != %s", def.ID.Name, df.Name, gt, want))
			}
		}
		return e.Type
	}
	rec, ok := unwrapNoLabel(e.Type).(*spec.TRecord)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: anonymous IRRecord must have TRecord type, got %s", e.Type))
		return e.Type
	}
	recMap := make(map[string]spec.Type, len(rec.Fields))
	for _, rf := range rec.Fields {
		recMap[rf.Name] = rf.Type
	}
	for name, gt := range gotFields {
		if !r.isDataType(gt) {
			r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: structural IRRecord field %q must be Data, got %s", name, gt))
		}
		want, okF := recMap[name]
		if !okF {
			r.addDiag(spec.NewDiag(spec.ErrRow, e.Span, "Recheck: IRRecord field %q missing from type %s", name, rec))
			continue
		}
		if !r.equalTypeInEnv(gt, want, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRRecord field %q type %s != %s", name, gt, want))
		}
	}
	// B3(b): Closed structural TRecord must contain every declared field (no missing fields).
	if rec.Tail == "" && rec.TailID == 0 {
		for _, rf := range rec.Fields {
			if _, present := gotFields[rf.Name]; !present {
				r.addDiag(spec.NewDiag(spec.ErrRow, e.Span, "Recheck: closed IRRecord missing declared field %q of %s", rf.Name, rec))
			}
		}
	}
	return e.Type
}

func (r *rechecker) recheckCtor(e *spec.IRCtor, env *recheckEnv) spec.Type {
	got := make([]spec.Type, len(e.Args))
	for i, a := range e.Args {
		got[i] = r.recheckExpr(a, env)
	}
	in := unwrapNoLabel(e.Type)
	if e.Choice.Module == "prelude" && e.Choice.Name == "Option" {
		opt, ok := in.(*spec.TOption)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: Option ctor %s must have Option type, got %s", e.Variant, e.Type))
			return e.Type
		}
		if e.Variant == "None" && len(got) != 0 {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: None takes 0 args, got %d", len(got)))
		} else if e.Variant == "Some" {
			if len(got) != 1 || !r.equalTypeInEnv(got[0], opt.Elem, env) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: Some arg mismatches Option element %s", opt.Elem))
			}
		}
		return e.Type
	}
	if e.Choice.Module == "prelude" && e.Choice.Name == "Result" {
		rt, ok := in.(*spec.TResult)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: Result ctor %s must have Result type, got %s", e.Variant, e.Type))
			return e.Type
		}
		if e.Variant == "Ok" {
			if len(got) != 1 || !r.equalTypeInEnv(got[0], rt.Ok, env) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: Ok arg mismatches Result Ok %s", rt.Ok))
			}
		} else if e.Variant == "Err" {
			if len(got) != 1 || !r.equalTypeInEnv(got[0], rt.Err, env) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: Err arg mismatches Result Err %s", rt.Err))
			}
		}
		return e.Type
	}
	ch, ok := r.choicesByName[e.Choice.Name]
	if !ok || ch.ID != e.Choice {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unknown choice %s in IRCtor", e.Choice))
		return e.Type
	}
	var v *spec.VariantIR
	for i := range ch.Variants {
		if ch.Variants[i].Name == e.Variant && ch.Variants[i].Tag == e.Tag {
			v = &ch.Variants[i]
			break
		}
	}
	if v == nil {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unknown variant %s (tag %d) on choice %s", e.Variant, e.Tag, ch.ID.Name))
		return e.Type
	}
	nom, okN := in.(*spec.TNominal)
	if !okN || nom.ID != ch.ID || len(nom.Args) != len(ch.Params) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRCtor %s.%s type %s mismatch", ch.ID.Name, v.Name, e.Type))
		return e.Type
	}
	if len(got) != len(v.Fields) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRCtor %s.%s expects %d arg(s), got %d", ch.ID.Name, v.Name, len(v.Fields), len(got)))
		return e.Type
	}
	sub := newSubstMap()
	for i, p := range ch.Params {
		sub.bind(p.Name, nom.Args[i])
	}
	// B3(a): For existential GADT constructors (len(v.Exist) > 0), deterministically
	// extract concrete witnesses from explicit nom.Args / got args and check all
	// kinds, RetArgs, and payload fields — never skip verification!
	if len(v.Exist) > 0 {
		r.bindAndCheckExistCtor(v, ch, nom, e.Type, got, sub, e.Span)
	}
	if len(v.RetArgs) == len(ch.Params) {
		for i, ra := range v.RetArgs {
			wantArg := sub.applyStaticVal(ra)
			if !wantArg.Equal(nom.Args[i]) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: GADT IRCtor %s.%s index %d mismatch: %s vs %s", ch.ID.Name, v.Name, i, nom.Args[i], wantArg))
			}
		}
	}
	for i, vf := range v.Fields {
		want := sub.applyType(vf.Type)
		if !r.equalTypeInEnv(got[i], want, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRCtor %s.%s arg %d type %s != %s", ch.ID.Name, v.Name, i, got[i], want))
		}
	}
	return e.Type
}

// B3(a): Deterministic one-way witness binding for existential choice constructors.
func (r *rechecker) bindAndCheckExistCtor(v *spec.VariantIR, ch spec.ChoiceDefIR, nom *spec.TNominal, outTy spec.Type, got []spec.Type, sub *substMap, span spec.Span) {
	existKinds := make(map[string]spec.Kind, len(v.Exist))
	for _, ex := range v.Exist {
		existKinds[ex.Name] = ex.Kind
	}
	existBound := make(map[string]spec.StaticVal, len(v.Exist))
	bindEx := func(name string, sv spec.StaticVal) {
		k, ok := existKinds[name]
		if !ok {
			return
		}
		if prev, exists := existBound[name]; exists {
			if !prev.Equal(sv) {
				r.addDiag(spec.NewDiag(spec.ErrType, span, "Recheck: IRCtor %s.%s conflicting existential witness for %q: %s vs %s", ch.ID.Name, v.Name, name, prev, sv))
			}
			return
		}
		if k.Tag == spec.KindData && (sv.Type == nil || !r.isDataType(sv.Type)) {
			r.addDiag(spec.NewDiag(spec.ErrKind, span, "Recheck: IRCtor %s.%s existential %q witness %s fails Data", ch.ID.Name, v.Name, name, sv))
		}
		if sv.Type != nil {
			_, svLbl := spec.UnwrapLabel(sv.Type)
			r.requireLabelCovers(svLbl, outTy, "IRCtor "+ch.ID.Name+"."+v.Name, span)
		}
		sv.Kind = k
		existBound[name] = sv
		sub.bind(name, sv)
	}
	if len(v.RetArgs) == len(nom.Args) {
		for i, ra := range v.RetArgs {
			matchExistStaticVal(ra, nom.Args[i], existKinds, bindEx)
		}
	}
	for i := 0; i < len(v.Fields) && i < len(got); i++ {
		matchExistType(v.Fields[i].Type, got[i], existKinds, bindEx)
	}
	for _, ex := range v.Exist {
		if _, ok := existBound[ex.Name]; !ok {
			r.addDiag(spec.NewDiag(spec.ErrInfer, span, "Recheck: IRCtor %s.%s existential witness %q unconstrained by arguments", ch.ID.Name, v.Name, ex.Name))
		}
	}
}

func matchExistStaticVal(pat, got spec.StaticVal, existKinds map[string]spec.Kind, bindEx func(string, spec.StaticVal)) {
	switch pat.Kind.Tag {
	case spec.KindType, spec.KindData:
		matchExistType(pat.Type, got.Type, existKinds, bindEx)
	case spec.KindNat:
		matchExistNat(pat.Nat, got.Nat, existKinds, bindEx)
	case spec.KindDim:
		if pat.Dim.Var != "" {
			if _, ok := existKinds[pat.Dim.Var]; ok {
				bindEx(pat.Dim.Var, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindDim}, Dim: got.Dim})
			}
		}
	case spec.KindScope:
		if _, ok := existKinds[string(pat.Scope)]; ok {
			bindEx(string(pat.Scope), spec.StaticVal{Kind: spec.Kind{Tag: spec.KindScope}, Scope: got.Scope})
		}
	case spec.KindLabel:
		if pat.Label.Kind == spec.LabelVar {
			if _, ok := existKinds[pat.Label.Var]; ok {
				bindEx(pat.Label.Var, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindLabel}, Label: got.Label})
			}
		}
	case spec.KindEffects:
		if pat.Effects.Tail != "" {
			if _, ok := existKinds[pat.Effects.Tail]; ok {
				bindEx(pat.Effects.Tail, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindEffects}, Effects: got.Effects})
			}
		}
	case spec.KindRow:
		if pat.Row != nil && got.Row != nil {
			matchExistType(pat.Row, got.Row, existKinds, bindEx)
		}
	case spec.KindState:
		if _, ok := existKinds[pat.State]; ok {
			bindEx(pat.State, spec.StaticVal{Kind: pat.Kind, State: got.State})
		}
	}
}

func matchExistNat(pat, got spec.NatExpr, existKinds map[string]spec.Kind, bindEx func(string, spec.StaticVal)) {
	if len(pat.Terms) != 1 {
		return
	}
	t := pat.Terms[0]
	if _, ok := existKinds[t.Var]; !ok || t.Coeff == nil || t.Coeff.Sign() <= 0 {
		return
	}
	k := big.NewInt(0)
	if pat.Const != nil {
		k = new(big.Int).Set(pat.Const)
	}
	diff := got.Sub(spec.NatBig(k))
	if t.Coeff.Cmp(big.NewInt(1)) == 0 {
		bindEx(t.Var, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindNat}, Nat: diff})
		return
	}
	// Constant division c*V + k == got when all coefficients and constant divide cleanly by c.
	c := t.Coeff
	rem := new(big.Int)
	cVal := big.NewInt(0)
	if diff.Const != nil {
		cVal = new(big.Int).Set(diff.Const)
	}
	qConst, rem := new(big.Int).QuoRem(cVal, c, rem)
	if rem.Sign() != 0 {
		return
	}
	qTerms := make([]spec.NatTerm, len(diff.Terms))
	for i, dt := range diff.Terms {
		q, r2 := new(big.Int).QuoRem(dt.Coeff, c, new(big.Int))
		if r2.Sign() != 0 {
			return
		}
		qTerms[i] = spec.NatTerm{Var: dt.Var, Coeff: q}
	}
	bindEx(t.Var, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NormalizeNat(qConst, qTerms)})
}

func matchExistType(pat, got spec.Type, existKinds map[string]spec.Kind, bindEx func(string, spec.StaticVal)) {
	if pat == nil || got == nil {
		return
	}
	pat, got = spec.Deref(pat), spec.Deref(got)
	if pl, ok := pat.(*spec.TLabeled); ok {
		gIn, gLbl := spec.UnwrapLabel(got)
		if pl.Label.Kind == spec.LabelVar {
			if _, okE := existKinds[pl.Label.Var]; okE {
				bindEx(pl.Label.Var, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindLabel}, Label: gLbl})
			}
		}
		matchExistType(pl.Inner, gIn, existKinds, bindEx)
		return
	}
	if tv, ok := pat.(*spec.TVar); ok {
		if k, isEx := existKinds[tv.Name]; isEx {
			bindEx(tv.Name, spec.StaticVal{Kind: k, Type: got})
			return
		}
	}
	gotIn := unwrapNoLabel(got)
	switch p := pat.(type) {
	case *spec.TSeq:
		if g, ok := gotIn.(*spec.TSeq); ok {
			matchExistType(p.Elem, g.Elem, existKinds, bindEx)
			matchExistNat(p.Low, g.Low, existKinds, bindEx)
			matchExistNat(p.High, g.High, existKinds, bindEx)
		}
	case *spec.TBytes:
		if g, ok := gotIn.(*spec.TBytes); ok && p.Kind == g.Kind {
			matchExistNat(p.Low, g.Low, existKinds, bindEx)
			matchExistNat(p.High, g.High, existKinds, bindEx)
		}
	case *spec.TQuantity:
		if g, ok := gotIn.(*spec.TQuantity); ok {
			if p.Dim.Var != "" {
				if _, okE := existKinds[p.Dim.Var]; okE {
					bindEx(p.Dim.Var, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindDim}, Dim: g.Dim})
				}
			}
			matchExistNat(p.Low, g.Low, existKinds, bindEx)
			matchExistNat(p.High, g.High, existKinds, bindEx)
		}
	case *spec.TFin:
		if g, ok := gotIn.(*spec.TFin); ok {
			matchExistNat(p.N, g.N, existKinds, bindEx)
		}
	case *spec.TTuple:
		if g, ok := gotIn.(*spec.TTuple); ok && len(p.Elems) == len(g.Elems) {
			for i := range p.Elems {
				matchExistType(p.Elems[i], g.Elems[i], existKinds, bindEx)
			}
		}
	case *spec.TOption:
		if g, ok := gotIn.(*spec.TOption); ok {
			matchExistType(p.Elem, g.Elem, existKinds, bindEx)
		}
	case *spec.TResult:
		if g, ok := gotIn.(*spec.TResult); ok {
			matchExistType(p.Ok, g.Ok, existKinds, bindEx)
			matchExistType(p.Err, g.Err, existKinds, bindEx)
		}
	case *spec.TFn:
		if g, ok := gotIn.(*spec.TFn); ok && len(p.Params) == len(g.Params) {
			for i := range p.Params {
				matchExistType(p.Params[i], g.Params[i], existKinds, bindEx)
			}
			matchExistType(p.Ret, g.Ret, existKinds, bindEx)
			if p.Effects.Tail != "" {
				if _, okE := existKinds[p.Effects.Tail]; okE {
					bindEx(p.Effects.Tail, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindEffects}, Effects: g.Effects})
				}
			}
		}
	case *spec.TNominal:
		if g, ok := gotIn.(*spec.TNominal); ok && p.ID == g.ID && len(p.Args) == len(g.Args) {
			for i := range p.Args {
				matchExistStaticVal(p.Args[i], g.Args[i], existKinds, bindEx)
			}
		}
	case *spec.TRecord:
		if g, ok := gotIn.(*spec.TRecord); ok {
			gMap := make(map[string]spec.Type, len(g.Fields))
			for _, f := range g.Fields {
				gMap[f.Name] = f.Type
			}
			for _, pf := range p.Fields {
				if gf, okF := gMap[pf.Name]; okF {
					matchExistType(pf.Type, gf, existKinds, bindEx)
				}
			}
		}
	case *spec.TTicket:
		if g, ok := gotIn.(*spec.TTicket); ok {
			if _, okE := existKinds[string(p.Mesh)]; okE {
				bindEx(string(p.Mesh), spec.StaticVal{Kind: spec.Kind{Tag: spec.KindScope}, Scope: g.Mesh})
			}
			matchExistType(p.Payload, g.Payload, existKinds, bindEx)
		}
	case *spec.TReservation:
		if g, ok := gotIn.(*spec.TReservation); ok {
			if _, okE := existKinds[string(p.PlanID)]; okE {
				bindEx(string(p.PlanID), spec.StaticVal{Kind: spec.Kind{Tag: spec.KindScope}, Scope: g.PlanID})
			}
		}
	}
}

func (r *rechecker) recheckField(e *spec.IRField, env *recheckEnv) spec.Type {
	tTy := r.recheckExpr(e.Target, env)
	tIn, tLbl := spec.UnwrapLabel(tTy)
	var fieldTy spec.Type
	switch x := tIn.(type) {
	case *spec.TRecord:
		for _, f := range x.Fields {
			if f.Name == e.Field {
				fieldTy = f.Type
				break
			}
		}
		if fieldTy == nil {
			r.addDiag(spec.NewDiag(spec.ErrRow, e.Span, "Recheck: IRField %q absent from structural record %s", e.Field, x))
			return e.Type
		}
		if !r.typeDiscipline(x).CanCopy() {
			for _, of := range x.Fields {
				if of.Name != e.Field && r.typeDiscipline(of.Type) == spec.UseLinear {
					r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: partial move of field %q out of structural record with sibling linear field %q is forbidden", e.Field, of.Name))
					break
				}
			}
		}
	case *spec.TNominal:
		if x.Opaque {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: cannot project field %q from opaque %s", e.Field, x.ID))
			return e.Type
		}
		def, ok := r.recordsByName[x.ID.Name]
		if !ok || def.ID != x.ID {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRField target %s is not a record", x.ID))
			return e.Type
		}
		sub := newSubstMap()
		for i, p := range def.Params {
			if i < len(x.Args) {
				sub.bind(p.Name, x.Args[i])
			}
		}
		for _, f := range def.Fields {
			if f.Name == e.Field {
				fieldTy = sub.applyType(f.Type)
				break
			}
		}
		if fieldTy == nil {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: record %s has no field %q", x.ID.Name, e.Field))
			return e.Type
		}
		if !r.typeDiscipline(x).CanCopy() {
			for _, of := range def.Fields {
				if of.Name != e.Field && r.typeDiscipline(sub.applyType(of.Type)) == spec.UseLinear {
					r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: partial move of field %q out of record %s with sibling linear field %q is forbidden", e.Field, x.ID.Name, of.Name))
					break
				}
			}
		}
	default:
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRField target must be a record, got %s", tTy))
		return e.Type
	}
	wantTy := spec.WrapLabel(fieldTy, tLbl.Meet(env.pc))
	if e.Type != nil && !r.equalTypeInEnv(unwrapNoLabel(e.Type), unwrapNoLabel(wantTy), env) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRField %q type %s != %s", e.Field, e.Type, wantTy))
	}
	_, gotLbl := spec.UnwrapLabel(e.Type)
	_, wantLbl := spec.UnwrapLabel(wantTy)
	if !wantLbl.FlowsTo(gotLbl) {
		r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: IRField %q widens label from %s to %s", e.Field, wantLbl, gotLbl))
	}
	return e.Type
}

// D3 + D4: Resolve callee through refrainByName or TFn, substitute ONLY explicit TypeArgs,
// verify argument/return EqualType, where predicates, and callee.Effects ⊆ e.Effects ⊆ allowed.
func (r *rechecker) recheckApply(e *spec.IRApply, env *recheckEnv) spec.Type {
	for _, ta := range e.TypeArgs {
		r.checkExplicitStaticVal(ta, e.Span)
	}
	if !e.Effects.SubrowOf(env.allowedEff) {
		r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRApply effects %s exceed allowed %s", e.Effects, env.allowedEff))
	}
	env.recordEff(e.Effects)
	for _, pid := range e.ProofIDs {
		r.requireVerifiedProofInCtx(pid, env, "", e.Span)
	}

	if e.Callee != nil {
		calleeTy := r.recheckExpr(e.Callee, env)
		calleeIn, calleeLbl := spec.UnwrapLabel(calleeTy)
		fn, ok := calleeIn.(*spec.TFn)
		if !ok {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRApply callee must be Fn/Once, got %s", calleeTy))
			return e.Type
		}
		gotArgs := make([]spec.Type, len(e.Args))
		callLbl := env.pc.Meet(calleeLbl).Meet(fn.Control.CaptureLabel)
		for i, a := range e.Args {
			gotArgs[i] = r.recheckExpr(a, env)
			_, al := spec.UnwrapLabel(gotArgs[i])
			callLbl = callLbl.Meet(al)
		}
		if len(gotArgs) != len(fn.Params) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRApply expects %d arg(s), got %d", len(fn.Params), len(gotArgs)))
		}
		for i := 0; i < len(gotArgs) && i < len(fn.Params); i++ {
			if !r.equalTypeInEnv(gotArgs[i], fn.Params[i], env) {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRApply arg %d type %s != param %s", i, gotArgs[i], fn.Params[i]))
			}
		}
		if !fn.Effects.SubrowOf(e.Effects) {
			r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRApply understates callee effects: %s not in %s", fn.Effects, e.Effects))
		}
		if !fn.Effects.SubrowOf(env.allowedEff) {
			r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: callee effects %s exceed allowed %s", fn.Effects, env.allowedEff))
		}
		if e.Type != nil && !r.equalTypeInEnv(unwrapNoLabel(e.Type), unwrapNoLabel(fn.Ret), env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRApply return type %s != %s", e.Type, fn.Ret))
		}
		// B1(e): Return label must cover fn.Ret label combined with callLbl and calleeLbl.
		_, wantRetLbl := spec.UnwrapLabel(fn.Ret)
		r.requireLabelCovers(wantRetLbl.Meet(callLbl), e.Type, "IRApply closure", e.Span)
		if fn.Control.HasLatentSink {
			effPC := env.pc.Meet(calleeLbl).Meet(fn.Control.CaptureLabel)
			if r.deps.Uses != nil {
				if d := r.deps.Uses.CheckFlow(effPC, effPC, fn.Control.RequiredSink, e.Span, "Recheck closure sink"); d != nil {
					r.addDiag(d)
				}
			} else if !effPC.FlowsTo(fn.Control.RequiredSink) {
				r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: closure call leaks %s to latent sink %s", effPC, fn.Control.RequiredSink))
			}
			env.control = mergeControlSummaries(env.control, fn.Control)
		}
		return e.Type
	}

	// Named top-level refrain call via refrainByName.
	rf, ok := r.refrainByName[e.FnName]
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: unknown refrain %q in IRApply", e.FnName))
		for _, a := range e.Args {
			r.recheckExpr(a, env)
		}
		return e.Type
	}
	if len(e.TypeArgs) != len(rf.Params) {
		r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: refrain %q expects %d TypeArgs, got %d", rf.Name, len(rf.Params), len(e.TypeArgs)))
	}
	sub := newSubstMap()
	for i, p := range rf.Params {
		if i < len(e.TypeArgs) {
			ta := e.TypeArgs[i]
			if !ta.Kind.Equal(p.Kind) && !(p.Kind.Tag == spec.KindType && ta.Kind.Tag == spec.KindData) && !(p.Kind.Tag == spec.KindData && ta.Kind.Tag == spec.KindType) {
				r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: refrain %q TypeArg %d kind %s != %s", rf.Name, i, ta.Kind, p.Kind))
			}
			if p.Kind.Tag == spec.KindData && ta.Type != nil && !r.isDataType(ta.Type) {
				r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: refrain %q TypeArg %s fails Data", rf.Name, ta.Type))
			}
			sub.bind(p.Name, ta)
		}
	}

	gotArgs := make([]spec.Type, len(e.Args))
	callLbl := env.pc
	for i, a := range e.Args {
		gotArgs[i] = r.recheckExpr(a, env)
		_, l := spec.UnwrapLabel(gotArgs[i])
		callLbl = callLbl.Meet(l)
	}
	if len(gotArgs) != len(rf.Args) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: refrain %q expects %d arg(s), got %d", rf.Name, len(rf.Args), len(gotArgs)))
	}
	for i := 0; i < len(gotArgs) && i < len(rf.Args); i++ {
		wantParam := sub.applyType(rf.Args[i].Type)
		if !r.equalTypeInEnv(gotArgs[i], wantParam, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: call to %q arg %d type %s != expected %s", rf.Name, i, gotArgs[i], wantParam))
		}
	}

	// B2: Verify where predicates strictly — each constraint must be matched by a verified
	// in-context ProofCert whose Goal equals the substituted constraint (or constant tautology).
	for _, w := range rf.Where {
		sw := sub.applyPredicate(w)
		if sw.Constraint != nil {
			r.requireVerifiedProofForGoal(e.ProofIDs, *sw.Constraint, env, e.Span)
		} else if sw.Kind == spec.PredLacks {
			if rv := sub.Rows[sw.RowVar]; rv != nil {
				for _, f := range rv.Fields {
					if f.Name == sw.Field {
						r.addDiag(spec.NewDiag(spec.ErrRow, e.Span, "Recheck: call to %q violates lacks(%s, %s)", rf.Name, sw.RowVar, sw.Field))
					}
				}
			}
		} else if sw.TypeArg != nil && !r.typeSatisfiesPred(sw.TypeArg, sw.Kind) {
			code := spec.ErrKind
			if sw.Kind == spec.PredCopy || sw.Kind == spec.PredDrop {
				code = spec.ErrUse
			}
			r.addDiag(spec.NewDiag(code, e.Span, "Recheck: call to %q violates %s(%s)", rf.Name, sw.Kind, sw.TypeArg))
		}
	}

	// D4: Verify callee.Effects ⊆ e.Effects ⊆ env.allowedEff!
	calleeEff := sub.applyEffects(rf.Effects)
	if !calleeEff.SubrowOf(e.Effects) {
		r.addDiag(spec.NewDiag(
			spec.ErrEffect,
			e.Span,
			"Recheck: IRApply to %q understates effects (callee requires %s, IR declares %s)",
			rf.Name, calleeEff, e.Effects,
		))
	}
	if !calleeEff.SubrowOf(env.allowedEff) {
		r.addDiag(spec.NewDiag(
			spec.ErrEffect,
			e.Span,
			"Recheck: call to %q requires effects %s not in allowed %s",
			rf.Name, calleeEff, env.allowedEff,
		))
	}
	env.recordEff(calleeEff)

	// Enforce latent sink IFC on named refrain calls (order-independent via r.refrainControl).
	ctrl := mergeControlSummaries(rf.Control, r.refrainControl[rf.Name])
	if ctrl.HasLatentSink {
		reqSink := sub.applyLabel(ctrl.RequiredSink)
		effPC := env.pc.Meet(ctrl.CaptureLabel)
		if r.deps.Uses != nil {
			if d := r.deps.Uses.CheckFlow(effPC, effPC, reqSink, e.Span, "Recheck refrain "+rf.Name+" sink"); d != nil {
				r.addDiag(d)
			}
		} else if !effPC.FlowsTo(reqSink) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: call to %q leaks %s to latent sink %s", rf.Name, effPC, reqSink))
		}
		ctrl.RequiredSink = reqSink
		env.control = mergeControlSummaries(env.control, ctrl)
	}

	// Verify return type matches substituted rf.Ret (and label does not widen).
	wantRet := sub.applyType(rf.Ret)
	if e.Type != nil && !r.equalTypeInEnv(unwrapNoLabel(e.Type), unwrapNoLabel(wantRet), env) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRApply to %q return type %s != expected %s", rf.Name, e.Type, wantRet))
	}
	_, gotRetLbl := spec.UnwrapLabel(e.Type)
	_, wantRetLbl := spec.UnwrapLabel(wantRet)
	if !wantRetLbl.Meet(callLbl).FlowsTo(gotRetLbl) {
		r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: IRApply to %q widens return label from %s to %s", rf.Name, wantRetLbl.Meet(callLbl), gotRetLbl))
	}
	return e.Type
}

// D4 + D5: Verify IRClosure body type, effects, captures, and linear discharge against its TFn type.
func (r *rechecker) recheckClosure(e *spec.IRClosure, env *recheckEnv) spec.Type {
	fn, ok := unwrapNoLabel(e.Type).(*spec.TFn)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRClosure must have TFn type, got %s", e.Type))
		return e.Type
	}
	if fn.Once != e.Once {
		r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRClosure Once=%v disagrees with TFn Once=%v", e.Once, fn.Once))
	}
	if len(fn.Params) != len(e.Params) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRClosure param count %d != TFn %d", len(e.Params), len(fn.Params)))
	}
	for i, p := range e.Params {
		r.checkExplicitType(p.Type, p.Span)
		if i < len(fn.Params) && !r.equalTypeInEnv(p.Type, fn.Params[i], env) {
			r.addDiag(spec.NewDiag(spec.ErrType, p.Span, "Recheck: IRClosure param %d type %s != TFn %s", i, p.Type, fn.Params[i]))
		}
	}
	if !e.Effects.SubrowOf(fn.Effects) {
		r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRClosure effects %s exceed TFn effects %s", e.Effects, fn.Effects))
	}

	var capEntries []spec.ResourceEntry
	for _, capItem := range e.Captures {
		r.checkExplicitType(capItem.Type, e.Span)
		boundTy, okB := env.gamma[capItem.Name]
		if !okB {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRClosure captures unbound %q", capItem.Name))
			continue
		}
		if !r.equalTypeInEnv(capItem.Type, boundTy, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRClosure capture %q type %s != Γ %s", capItem.Name, capItem.Type, boundTy))
		}
		disc := r.typeDiscipline(boundTy)
		if capItem.Move && capItem.Origin != "" {
			resolved := capItem.Origin
			if _, live := env.delta[resolved]; !live {
				if pOrig := env.origins[capItem.Name]; strings.HasPrefix(string(pOrig), "param#") {
					if _, pLive := env.delta[pOrig]; pLive {
						resolved = pOrig
					}
				}
			}
			if entry, live := env.delta[resolved]; !live || entry.Consumed {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: closure captures already-consumed %q", capItem.Name).
					WithOrigin(string(capItem.Origin)))
			} else {
				entry.Origin = capItem.Origin
				capEntries = append(capEntries, entry)
				delete(env.delta, resolved)
			}
		} else {
			capEntries = append(capEntries, spec.ResourceEntry{
				Origin:     capItem.Origin,
				Binding:    capItem.Name,
				Type:       boundTy,
				Discipline: disc,
				Span:       e.Span,
			})
		}
	}
	if r.deps.Uses != nil {
		if d := r.deps.Uses.CheckClosureCapture(e.Once, capEntries, e.Span); d != nil {
			r.addDiag(d)
		}
	} else if !e.Once {
		for _, ce := range capEntries {
			if ce.Discipline != spec.UseReusable {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: Fn closure captures %s %q", ce.Discipline, ce.Binding))
			}
		}
	}
	for _, ce := range capEntries {
		if r.containsCustodySecret(ce.Type) {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: closure cannot capture private custody secret %q (%s)", ce.Binding, ce.Type))
		}
	}

	bodyEnv := newRecheckEnv(e.Effects, fn.Ret)
	for _, p := range e.Params {
		r.bindRecheckVar(bodyEnv, p.Name, p.Type, spec.OriginID("param#"+p.Name), p.Span)
	}
	for _, ce := range capEntries {
		r.bindRecheckVar(bodyEnv, ce.Binding, ce.Type, ce.Origin, e.Span)
	}
	gotBodyTy := r.recheckExpr(e.Body, bodyEnv)
	if !bodyEnv.observedEff.SubrowOf(fn.Effects) {
		r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRClosure body effects %s exceed TFn effects %s", bodyEnv.observedEff, fn.Effects))
	}
	if bodyEnv.control.HasLatentSink {
		if !fn.Control.HasLatentSink || !fn.Control.RequiredSink.FlowsTo(bodyEnv.control.RequiredSink) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: IRClosure TFn.Control understates latent sink %s (declared HasLatentSink=%v RequiredSink=%s)",
				bodyEnv.control.RequiredSink, fn.Control.HasLatentSink, fn.Control.RequiredSink))
		}
	}
	if !bodyEnv.unreachable {
		// G1: Implicit-flow check on closure fallthrough return.
		r.requireLabelCovers(bodyEnv.pc, fn.Ret, "IRClosure return", e.Span)
		retPrim, isUnit := unwrapNoLabel(fn.Ret).(*spec.TPrim)
		if isUnit && retPrim.Kind == spec.PrimUnit {
			if gotBodyTy != nil && r.typeDiscipline(gotBodyTy) == spec.UseLinear {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: Unit closure discards linear value %s", gotBodyTy))
			}
		} else if gotBodyTy != nil && !r.equalTypeInEnv(gotBodyTy, fn.Ret, bodyEnv) {
			if gp, isNever := unwrapNoLabel(gotBodyTy).(*spec.TPrim); !isNever || gp.Kind != spec.PrimNever {
				r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRClosure body type %s != TFn return %s", gotBodyTy, fn.Ret))
			}
		}
		_, diags := r.checkDischarged(bodyEnv.delta, nil, e.Span)
		r.addDiags(diags)
	}
	for _, ek := range bodyEnv.exits.SortedKeys() {
		_, diags := r.checkDischarged(bodyEnv.exits[ek].Live, nil, e.Span)
		r.addDiags(diags)
	}
	return e.Type
}

// D3: Check IRPack.Value against ex.Body[witness] and verify proof when constrained.
func (r *rechecker) recheckPack(e *spec.IRPack, env *recheckEnv) spec.Type {
	r.checkExplicitStaticVal(e.Witness, e.Span)
	valTy := r.recheckExpr(e.Value, env)
	exIn, exLbl := spec.UnwrapLabel(e.Type)
	ex, ok := exIn.(*spec.TExists)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRPack must have TExists type, got %s", e.Type))
		return e.Type
	}
	if !e.Witness.Kind.Equal(ex.Binder.Kind) {
		r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: IRPack witness kind %s != binder kind %s", e.Witness.Kind, ex.Binder.Kind))
	}
	sub := newSubstMap()
	sub.bind(ex.Binder.Name, e.Witness)
	wantValTy := spec.WrapLabel(sub.applyType(ex.Body), exLbl)
	if valTy != nil && !r.equalTypeInEnv(valTy, wantValTy, env) {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRPack value type %s != existential body %s", valTy, wantValTy))
	}
	if e.ProofID != "" {
		r.requireVerifiedProofInCtx(e.ProofID, env, "", e.Span)
	}
	var packPIDs []string
	if e.ProofID != "" {
		packPIDs = []string{e.ProofID}
	}
	// B2: Verify every substituted ex.Where predicate (constraint goal match, lacks, and class predicates).
	for _, w := range ex.Where {
		sw := sub.applyPredicate(w)
		if sw.Constraint != nil {
			r.requireVerifiedProofForGoal(packPIDs, *sw.Constraint, env, e.Span)
		} else if sw.Kind == spec.PredLacks {
			if rv := sub.Rows[sw.RowVar]; rv != nil {
				for _, f := range rv.Fields {
					if f.Name == sw.Field {
						r.addDiag(spec.NewDiag(spec.ErrRow, e.Span, "Recheck: IRPack violates lacks(%s, %s)", sw.RowVar, sw.Field))
					}
				}
			}
		} else if sw.TypeArg != nil && !r.typeSatisfiesPred(sw.TypeArg, sw.Kind) {
			code := spec.ErrKind
			if sw.Kind == spec.PredCopy || sw.Kind == spec.PredDrop {
				code = spec.ErrUse
			}
			r.addDiag(spec.NewDiag(code, e.Span, "Recheck: IRPack violates %s(%s)", sw.Kind, sw.TypeArg))
		}
	}
	return e.Type
}
