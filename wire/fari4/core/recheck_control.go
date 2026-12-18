package core

import (
	"math/big"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// checkBlockResult verifies a reachable block body's computed type against its declared IR type.
// When the declared type is Unit, a moved linear value must not vanish silently (D5).
func (r *rechecker) checkBlockResult(label string, gotTy, wantTy spec.Type, env *recheckEnv, span spec.Span, allowSafeSub bool) {
	if env.unreachable || wantTy == nil || gotTy == nil {
		return
	}
	if gp, isNever := unwrapNoLabel(gotTy).(*spec.TPrim); isNever && gp.Kind == spec.PrimNever {
		return
	}
	if wp, isUnit := unwrapNoLabel(wantTy).(*spec.TPrim); isUnit && wp.Kind == spec.PrimUnit {
		if r.typeDiscipline(gotTy) == spec.UseLinear {
			r.addDiag(spec.NewDiag(spec.ErrUse, span, "Recheck: %s discards linear value of type %s", label, gotTy))
		}
		return
	}
	if r.equalTypeInEnv(gotTy, wantTy, env) {
		return
	}
	if allowSafeSub && r.recheckSafeSubtype(gotTy, wantTy, env, span) == nil {
		return
	}
	r.addDiag(spec.NewDiag(spec.ErrType, span, "Recheck: %s result type %s != declared %s", label, gotTy, wantTy))
}

// D5: Run checkDischarged on origins introduced inside IROpen (including e.Binding).
func (r *rechecker) recheckOpen(e *spec.IROpen, env *recheckEnv) spec.Type {
	tTy := r.recheckExpr(e.Target, env)
	exIn, tLbl := spec.UnwrapLabel(tTy)
	ex, ok := exIn.(*spec.TExists)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IROpen target must be TExists, got %s", tTy))
		return e.Type
	}
	allowedOuter := map[spec.OriginID]bool{}
	for o := range env.delta {
		allowedOuter[o] = true
	}
	bodyEnv := env.clone()
	bodyEnv.pc = env.pc.Meet(tLbl)
	bodyEnv.exits = spec.ExitMap{}
	bodyEnv.skolems[e.Skolem] = ex.Binder.Kind
	sub := newSubstMap()
	sub.bind(ex.Binder.Name, makeRigidStaticVal(e.Skolem, ex.Binder.Kind))
	for _, w := range ex.Where {
		sw := sub.applyPredicate(w)
		if sw.Constraint != nil {
			bodyEnv.addFact(*sw.Constraint)
		}
	}
	r.bindRecheckVar(bodyEnv, e.Binding, spec.WrapLabel(sub.applyType(ex.Body), tLbl), e.Origin, e.Span)
	resTy := r.recheckExpr(e.Body, bodyEnv)
	r.checkBlockResult("IROpen", resTy, e.Type, bodyEnv, e.Span, false)

	if containsStaticName(resTy, e.Skolem) || containsStaticName(e.Type, e.Skolem) || effMentions(bodyEnv.observedEff, e.Skolem) {
		code := spec.ErrEscape
		if ex.Binder.Kind.Tag == spec.KindScope {
			code = spec.ErrScope
		}
		r.addDiag(spec.NewDiag(code, e.Span, "Recheck: existential skolem %q escapes IROpen in %s", e.Skolem, e.Type))
	}
	// D5: Discharge ALL origins introduced inside IROpen (including e.Origin)!
	if !bodyEnv.unreachable {
		_, diags := r.checkDischarged(bodyEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}
	for _, ek := range bodyEnv.exits.SortedKeys() {
		es := bodyEnv.exits[ek]
		_, diags := r.checkDischarged(es.Live, allowedOuter, e.Span)
		r.addDiags(diags)
		env.exits[ek] = es
	}
	for o := range env.delta {
		if _, live := bodyEnv.delta[o]; !live {
			delete(env.delta, o)
		}
	}
	env.recordEff(bodyEnv.observedEff)
	if bodyEnv.unreachable {
		env.unreachable = true
	}
	return e.Type
}

// D5: Discharge all origins introduced inside IRScope and check scope escape.
func (r *rechecker) recheckScope(e *spec.IRScope, env *recheckEnv) spec.Type {
	if e.Issuer != nil {
		r.recheckExpr(e.Issuer, env)
	}
	allowedOuter := map[spec.OriginID]bool{}
	for o := range env.delta {
		allowedOuter[o] = true
	}
	bodyEnv := env.clone()
	bodyEnv.exits = spec.ExitMap{}
	bodyEnv.scopes[e.Scope] = true
	resTy := r.recheckExpr(e.Body, bodyEnv)
	r.checkBlockResult("IRScope", resTy, e.Type, bodyEnv, e.Span, false)
	if r.deps.Uses != nil {
		if d := r.deps.Uses.CheckScopeEscape(e.Scope, e.Type, bodyEnv.observedEff, e.Span); d != nil {
			r.addDiag(d)
		}
	} else if containsStaticName(e.Type, string(e.Scope)) {
		r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: scope %s escapes IRScope in %s", e.Scope, e.Type))
	}
	r.recheckScopeSmuggle(e.Body, e.Scope)
	if !bodyEnv.unreachable {
		_, diags := r.checkDischarged(bodyEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
		for _, entry := range bodyEnv.delta {
			if entry.Scope == e.Scope {
				r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: scoped resource %q cannot escape scope %s", entry.Binding, e.Scope))
			}
		}
	}
	for _, ek := range bodyEnv.exits.SortedKeys() {
		es := bodyEnv.exits[ek]
		_, diags := r.checkDischarged(es.Live, allowedOuter, e.Span)
		r.addDiags(diags)
		for _, entry := range es.Live {
			if entry.Scope == e.Scope {
				r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: scoped resource %q escapes scope %s on exit", entry.Binding, e.Scope))
			}
		}
		env.exits[ek] = es
	}
	for o := range env.delta {
		if _, live := bodyEnv.delta[o]; !live {
			delete(env.delta, o)
		}
	}
	env.recordEff(bodyEnv.observedEff)
	if bodyEnv.unreachable {
		env.unreachable = true
	}
	return e.Type
}

// D5: IRCase enforces CanDrop on arm.Dropped, verifies pattern bindings against scrutinees,
// installs local GADT equalities, and discharges pattern-bound linear origins per arm.
func (r *rechecker) recheckCase(e *spec.IRCase, env *recheckEnv) spec.Type {
	scLbl := env.pc
	scrutTys := make([]spec.Type, len(e.Scrutinees))
	for i, sc := range e.Scrutinees {
		scrutTys[i] = r.recheckExpr(sc, env)
		_, l := spec.UnwrapLabel(scrutTys[i])
		scLbl = scLbl.Meet(l)
	}
	allowedOuter := map[spec.OriginID]bool{}
	for o := range env.delta {
		allowedOuter[o] = true
	}

	var armEnvs []*recheckEnv
	for _, arm := range e.Arms {
		aEnv := env.clone()
		aEnv.pc = scLbl
		// Install local GADT equalities from constructor patterns (forgotten post-arm!).
		expectedPatBind := map[string]spec.Type{}
		for i := 0; i < len(arm.Patterns) && i < len(scrutTys); i++ {
			r.installGADTArmEqs(arm.Patterns[i], scrutTys[i], aEnv)
			r.collectPatternBindingTypes(arm.Patterns[i], scrutTys[i], spec.PublicLabel(), expectedPatBind)
		}
		for _, b := range arm.Bindings {
			r.checkExplicitType(b.Type, arm.Span)
			if expTy, okExp := expectedPatBind[b.Name]; okExp && expTy != nil {
				if expIn, expLbl := spec.UnwrapLabel(expTy); expIn != nil {
					if !r.equalTypeInEnv(unwrapNoLabel(b.Type), expIn, aEnv) {
						r.addDiag(spec.NewDiag(spec.ErrType, arm.Span, "Recheck: IRCase binding %q type %s != pattern type %s", b.Name, b.Type, expTy))
					}
					// B1(d): Pattern binding label must cover expected scrutinee/field label.
					r.requireLabelCovers(expLbl, b.Type, "IRCase binding "+b.Name, arm.Span)
				} else {
					// Existential pattern arg: still enforce scrutinee confidentiality label!
					_, expLbl := spec.UnwrapLabel(expTy)
					r.requireLabelCovers(expLbl, b.Type, "IRCase binding "+b.Name, arm.Span)
				}
			}
			r.bindRecheckVar(aEnv, b.Name, b.Type, b.Origin, arm.Span)
		}
		if arm.Guard != nil {
			gTy := r.recheckExpr(arm.Guard, aEnv)
			_, gLbl := spec.UnwrapLabel(gTy)
			aEnv.pc = aEnv.pc.Meet(gLbl)
			scLbl = scLbl.Meet(gLbl)
			tf, _ := extractIRCondFacts(arm.Guard)
			for _, f := range tf {
				aEnv.addFact(f)
			}
		}
		gotArm := r.recheckExpr(arm.Body, aEnv)
		if !arm.IsRest {
			r.checkBlockResult("IRCase arm", gotArm, e.Type, aEnv, arm.Span, true)
		}
		// D5: arm.Dropped MUST satisfy CanDrop — never silently discard linear origins!
		for _, dOrig := range arm.Dropped {
			if entry, live := aEnv.delta[dOrig]; live {
				if !entry.Discipline.CanDrop() {
					r.addDiag(spec.NewDiag(
						spec.ErrUse,
						arm.Span,
						"Recheck: IRCase arm.Dropped cannot discard linear origin %q (%s)",
						entry.Binding, dOrig,
					).WithOrigin(string(dOrig)))
				} else {
					delete(aEnv.delta, dOrig)
				}
			}
		}
		if !aEnv.unreachable {
			_, diags := r.checkDischarged(aEnv.delta, allowedOuter, arm.Span)
			r.addDiags(diags)
		}
		armEnvs = append(armEnvs, aEnv)
	}
	if len(armEnvs) > 0 {
		acc := armEnvs[0]
		for i := 1; i < len(armEnvs); i++ {
			next := env.clone()
			r.mergeRecheckBranches(next, acc, armEnvs[i], e.Span)
			acc = next
		}
		env.delta = acc.delta
		env.exits = acc.exits
		env.unreachable = acc.unreachable
		env.recordEff(acc.observedEff)
	}
	// B1(a): Result label must cover scrutinee/guard/PC label.
	r.requireLabelCovers(scLbl, e.Type, "IRCase", e.Span)
	return e.Type
}

// collectPatternBindingTypes computes expected types of pattern-bound variables directly
// from scrutinee types (without inference) so forged CaseArm.Bindings are rejected.
func (r *rechecker) collectPatternBindingTypes(pat spec.Pattern, scrutTy spec.Type, lbl spec.Label, out map[string]spec.Type) {
	if pat == nil || scrutTy == nil {
		return
	}
	in, sLbl := spec.UnwrapLabel(scrutTy)
	effLbl := lbl.Meet(sLbl)
	switch p := pat.(type) {
	case *spec.VarPat:
		if p.Name != "" && p.Name != "_" {
			out[p.Name] = spec.WrapLabel(in, effLbl)
		}
	case *spec.TuplePat:
		if tt, ok := in.(*spec.TTuple); ok {
			for i := 0; i < len(p.Elems) && i < len(tt.Elems); i++ {
				r.collectPatternBindingTypes(p.Elems[i], tt.Elems[i], effLbl, out)
			}
		}
	case *spec.CtorPat:
		switch x := in.(type) {
		case *spec.TOption:
			if p.Name == "Some" && len(p.Args) == 1 {
				r.collectPatternBindingTypes(p.Args[0], x.Elem, effLbl, out)
			}
		case *spec.TResult:
			if p.Name == "Ok" && len(p.Args) == 1 {
				r.collectPatternBindingTypes(p.Args[0], x.Ok, effLbl, out)
			} else if p.Name == "Err" && len(p.Args) == 1 {
				r.collectPatternBindingTypes(p.Args[0], x.Err, effLbl, out)
			}
		case *spec.TNominal:
			ch, ok := r.choicesByName[x.ID.Name]
			if !ok || ch.ID != x.ID {
				return
			}
			sub := newSubstMap()
			for i, b := range ch.Params {
				if i < len(x.Args) {
					sub.bind(b.Name, x.Args[i])
				}
			}
			for i := range ch.Variants {
				v := &ch.Variants[i]
				if v.Name != p.Name {
					continue
				}
				if len(v.Exist) > 0 {
					// Record label coverage for any VarPat even when existential field types use fresh skolems.
					for j := 0; j < len(p.Args); j++ {
						if vp, okV := p.Args[j].(*spec.VarPat); okV && vp.Name != "" && vp.Name != "_" {
							out[vp.Name] = &spec.TLabeled{Inner: nil, Label: effLbl}
						}
					}
					return
				}
				for j := 0; j < len(p.Args) && j < len(v.Fields); j++ {
					r.collectPatternBindingTypes(p.Args[j], sub.applyType(v.Fields[j].Type), effLbl, out)
				}
				return
			}
		}
	}
}

func (r *rechecker) installGADTArmEqs(pat spec.Pattern, scrutTy spec.Type, aEnv *recheckEnv) {
	cp, ok := pat.(*spec.CtorPat)
	if !ok {
		return
	}
	nom, okN := unwrapNoLabel(scrutTy).(*spec.TNominal)
	if !okN {
		return
	}
	ch, okC := r.choicesByName[nom.ID.Name]
	if !okC || ch.ID != nom.ID || !ch.IsGADT {
		return
	}
	for i := range ch.Variants {
		v := &ch.Variants[i]
		if v.Name != cp.Name || len(v.RetArgs) != len(nom.Args) {
			continue
		}
		for j, ra := range v.RetArgs {
			sa := nom.Args[j]
			switch ra.Kind.Tag {
			case spec.KindType, spec.KindData:
				if tv, okT := spec.Deref(sa.Type).(*spec.TVar); okT {
					aEnv.typeEqs[tv.Name] = ra.Type
				}
			case spec.KindNat:
				if len(sa.Nat.Terms) == 1 && sa.Nat.Terms[0].Coeff.Cmp(big.NewInt(1)) == 0 &&
					(sa.Nat.Const == nil || sa.Nat.Const.Sign() == 0) {
					aEnv.natEqs[sa.Nat.Terms[0].Var] = ra.Nat
				}
				aEnv.addFact(spec.CEq(sa.Nat, ra.Nat))
			}
		}
		break
	}
}

// D5: IRHandle checks body, initializes handler from fail exits, discharges body & handler-local
// origins, and merges handler environment with mergeRecheckBranches.
func (r *rechecker) recheckHandle(e *spec.IRHandle, env *recheckEnv) spec.Type {
	allowedOuter := map[spec.OriginID]bool{}
	for o := range env.delta {
		allowedOuter[o] = true
	}
	bodyEnv := env.clone()
	bodyEnv.exits = spec.ExitMap{}
	bodyTy := r.recheckExpr(e.Body, bodyEnv)
	r.checkBlockResult("IRHandle body", bodyTy, e.Type, bodyEnv, e.Span, true)
	if !bodyEnv.unreachable {
		_, diags := r.checkDischarged(bodyEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}

	handled := map[string]bool{}
	for _, c := range e.Codes {
		handled[c] = true
	}
	var failStates []spec.ExitState
	for _, ek := range bodyEnv.exits.SortedKeys() {
		if ek.Tag == spec.ExitFail && (len(handled) == 0 || handled[ek.Label]) {
			failStates = append(failStates, bodyEnv.exits[ek])
			delete(bodyEnv.exits, ek)
		}
	}

	hEnv := env.clone()
	hEnv.unreachable = false
	hEnv.exits = spec.ExitMap{}
	if len(failStates) > 0 {
		acc := failStates[0]
		for i := 1; i < len(failStates); i++ {
			var d *spec.Diag
			if r.deps.Uses != nil {
				acc, d = r.deps.Uses.JoinExits(acc, failStates[i], e.Span)
			} else {
				acc, d = fallbackJoinExits(acc, failStates[i], e.Span)
			}
			r.addDiag(d)
		}
		hEnv.delta = acc.Live
		hEnv.pc = acc.PC
	}
	if e.ErrVar != "" {
		r.bindRecheckVar(hEnv, e.ErrVar, builtinNominalType("Refusal"), e.ErrOrig, e.Span)
	}
	hTy := r.recheckExpr(e.Handler, hEnv)
	r.checkBlockResult("IRHandle handler", hTy, e.Type, hEnv, e.Span, true)
	if !hEnv.unreachable {
		_, diags := r.checkDischarged(hEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}
	r.mergeRecheckBranches(env, bodyEnv, hEnv, e.Span)
	return e.Type
}

// D5: IREncore checks retry resource invariance and merges handler environment.
func (r *rechecker) recheckEncore(e *spec.IREncore, env *recheckEnv) spec.Type {
	entryDelta := make(map[spec.OriginID]spec.ResourceEntry, len(env.delta))
	allowedOuter := make(map[spec.OriginID]bool, len(env.delta))
	for o, entry := range env.delta {
		entryDelta[o] = entry
		allowedOuter[o] = true
	}
	bodyEnv := env.clone()
	bodyEnv.exits = spec.ExitMap{}
	bodyTy := r.recheckExpr(e.Body, bodyEnv)
	r.checkBlockResult("IREncore body", bodyTy, e.Type, bodyEnv, e.Span, true)
	if !bodyEnv.unreachable {
		_, diags := r.checkDischarged(bodyEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}

	if e.Retries > 0 {
		for o, entry := range entryDelta {
			if _, stillLive := bodyEnv.delta[o]; !stillLive {
				r.addDiag(spec.NewDiag(spec.ErrRetry, e.Span, "Recheck: IREncore %d consumes entry %s resource %q", e.Retries, entry.Discipline, entry.Binding))
			}
		}
	}
	if e.Handler != nil {
		hEnv := env.clone()
		hEnv.exits = spec.ExitMap{}
		if e.ErrVar != "" {
			r.bindRecheckVar(hEnv, e.ErrVar, builtinNominalType("Refusal"), "", e.Span)
		}
		hTy := r.recheckExpr(e.Handler, hEnv)
		r.checkBlockResult("IREncore handler", hTy, e.Type, hEnv, e.Span, true)
		if !hEnv.unreachable {
			_, diags := r.checkDischarged(hEnv.delta, allowedOuter, e.Span)
			r.addDiags(diags)
		}
		r.mergeRecheckBranches(env, bodyEnv, hEnv, e.Span)
	} else {
		env.delta = bodyEnv.delta
		env.exits = bodyEnv.exits
		env.unreachable = bodyEnv.unreachable
		env.recordEff(bodyEnv.observedEff)
	}
	return e.Type
}

// D5: IRRepeat rejects consuming outer non-reusable origins and discharges loop-local origins.
func (r *rechecker) recheckRepeat(e *spec.IRRepeat, env *recheckEnv) spec.Type {
	if e.Type != nil {
		if p, ok := unwrapNoLabel(e.Type).(*spec.TPrim); !ok || p.Kind != spec.PrimUnit {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRRepeat must have Unit type, got %s", e.Type))
		}
	}
	entryDelta := make(map[spec.OriginID]spec.ResourceEntry, len(env.delta))
	allowedOuter := make(map[spec.OriginID]bool, len(env.delta))
	for o, entry := range env.delta {
		entryDelta[o] = entry
		allowedOuter[o] = true
	}
	bEnv := env.clone()
	bodyTy := r.recheckExpr(e.Body, bEnv)
	if !bEnv.unreachable && bodyTy != nil && r.typeDiscipline(bodyTy) == spec.UseLinear {
		r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRRepeat body discards linear value %s", bodyTy))
	}

	for o, entry := range entryDelta {
		if _, stillLive := bEnv.delta[o]; !stillLive {
			if e.Count != 1 {
				r.addDiag(spec.NewDiag(
					spec.ErrUse,
					e.Span,
					"Recheck: IRRepeat (count %d) consumes outer %s resource %q (%s)",
					e.Count, entry.Discipline, entry.Binding, o,
				).WithOrigin(string(o)))
			}
			delete(env.delta, o)
		}
	}
	if !bEnv.unreachable {
		_, diags := r.checkDischarged(bEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}
	env.recordEff(bEnv.observedEff)
	return &spec.TPrim{Kind: spec.PrimUnit}
}

// D5: IRUsing closes its own cleanup slot and discharges all other origins bound inside.
func (r *rechecker) recheckUsing(e *spec.IRUsing, env *recheckEnv) spec.Type {
	vTy := r.recheckExpr(e.Value, env)
	allowedOuter := map[spec.OriginID]bool{}
	for o := range env.delta {
		allowedOuter[o] = true
	}
	bEnv := env.clone()
	bEnv.exits = spec.ExitMap{}
	r.bindRecheckVar(bEnv, e.Name, vTy, e.Origin, e.Span)
	if e.Origin != "" {
		bEnv.usingSlots = append(bEnv.usingSlots, e.Origin)
	}
	resTy := r.recheckExpr(e.Body, bEnv)
	r.checkBlockResult("IRUsing", resTy, e.Type, bEnv, e.Span, false)
	if e.Origin != "" {
		delete(bEnv.delta, e.Origin)
	}
	if !bEnv.unreachable {
		_, diags := r.checkDischarged(bEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}
	for _, ek := range bEnv.exits.SortedKeys() {
		es := bEnv.exits[ek]
		if e.Origin != "" {
			delete(es.Live, e.Origin)
		}
		_, diags := r.checkDischarged(es.Live, allowedOuter, e.Span)
		r.addDiags(diags)
		env.exits[ek] = es
	}
	for o := range env.delta {
		if _, live := bEnv.delta[o]; !live {
			delete(env.delta, o)
		}
	}
	env.recordEff(bEnv.observedEff)
	if bEnv.unreachable {
		env.unreachable = true
	}
	return e.Type
}

func (r *rechecker) recheckFrameSend(e *spec.IRFrameSend, env *recheckEnv) spec.Type {
	eff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend, Index: string(e.Circuit)}}, "")
	if !eff.SubrowOf(env.allowedEff) {
		r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRFrameSend requires send<%s> effect", e.Circuit))
	}
	env.recordEff(eff)
	if e.Type != nil {
		in := unwrapNoLabel(e.Type)
		if ref, ok := in.(*spec.TRef); ok {
			if e.Circuit != "" && ref.Circuit != "" && ref.Circuit != e.Circuit {
				r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: IRFrameSend receipt circuit %s != %s", ref.Circuit, e.Circuit))
			}
		} else if p, okU := in.(*spec.TPrim); !okU || p.Kind != spec.PrimUnit {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRFrameSend must have Ref or Unit type, got %s", e.Type))
		}
	}
	if e.Payload != nil {
		r.recheckExpr(e.Payload, env)
	}
	if e.SpentAns != "" {
		if _, live := env.delta[e.SpentAns]; !live {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRFrameSend spends unavailable Answer origin %s", e.SpentAns))
		} else {
			delete(env.delta, e.SpentAns)
		}
	}
	if e.SpentTil != "" {
		if _, live := env.delta[e.SpentTil]; !live {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRFrameSend spends unavailable Tail origin %s", e.SpentTil))
		} else {
			delete(env.delta, e.SpentTil)
		}
	}
	if e.NewAns != "" {
		env.delta[e.NewAns] = spec.ResourceEntry{
			Origin:     e.NewAns,
			Binding:    "answer@" + e.FrameID,
			Type:       &spec.TAnswer{Circuit: e.Circuit, FrameID: e.FrameID},
			Discipline: spec.UseAffine,
			Scope:      e.Circuit,
			Span:       e.Span,
		}
	}
	if e.NewTil != "" {
		env.delta[e.NewTil] = spec.ResourceEntry{
			Origin:     e.NewTil,
			Binding:    e.Target,
			Type:       &spec.TTail{Circuit: e.Circuit, Sender: e.Sender, FrameID: e.FrameID},
			Discipline: spec.UseLinear,
			Scope:      e.Circuit,
			Span:       e.Span,
		}
	}
	// Bind target receipt in Γ so subsequent $target and receipt refs resolve in Recheck.
	if e.Target != "" && e.Type != nil {
		env.gamma[e.Target] = e.Type
	}
	return e.Type
}
