package core

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"sort"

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
	bodyEnv.exits = nil
	if bodyEnv.skolems == nil {
		bodyEnv.skolems = make(map[string]spec.Kind, 1)
	}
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
	if ex.Binder.Kind.Tag == spec.KindScope {
		r.recheckScopeSmuggle(e.Body, spec.ScopeID(e.Skolem))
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
		if env.exits == nil {
			env.exits = make(spec.ExitMap, len(bodyEnv.exits))
		}
		env.exits[ek] = es
	}
	for o := range env.delta {
		if _, live := bodyEnv.delta[o]; !live {
			delete(env.delta, o)
		}
	}
	env.recordEff(bodyEnv.observedEff)
	env.control = mergeControlSummaries(env.control, bodyEnv.control)
	if bodyEnv.unreachable {
		env.unreachable = true
	} else {
		env.pc = bodyEnv.pc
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
	bodyEnv.exits = nil
	if bodyEnv.scopes == nil {
		bodyEnv.scopes = make(map[spec.ScopeID]bool, 1)
	}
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
		if env.exits == nil {
			env.exits = make(spec.ExitMap, len(bodyEnv.exits))
		}
		env.exits[ek] = es
	}
	for o := range env.delta {
		if _, live := bodyEnv.delta[o]; !live {
			delete(env.delta, o)
		}
	}
	env.recordEff(bodyEnv.observedEff)
	env.control = mergeControlSummaries(env.control, bodyEnv.control)
	if bodyEnv.unreachable {
		env.unreachable = true
	} else {
		env.pc = bodyEnv.pc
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
	if r.deps.Bounds != nil && len(scrutTys) > 0 {
		cols := make([]spec.CoverageColumn, len(scrutTys))
		for i, st := range scrutTys {
			cols[i] = r.buildRecheckCoverageColumn(st, env, map[string]bool{})
		}
		rows := make([]spec.CoverageRow, len(e.Arms))
		for i, arm := range e.Arms {
			rows[i] = spec.CoverageRow{
				Index:    i,
				Patterns: arm.Patterns,
				Guarded:  arm.Guard != nil,
				Span:     arm.Span,
			}
		}
		_, covDiags := r.deps.Bounds.CheckCoverage(cols, rows, r.prof, e.Span)
		r.addDiags(covDiags)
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
		existLinearBind := map[string]bool{}
		for i := 0; i < len(arm.Patterns) && i < len(scrutTys); i++ {
			r.installGADTArmEqs(arm.Patterns[i], scrutTys[i], aEnv)
			r.collectPatternBindingTypes(arm.Patterns[i], scrutTys[i], spec.PublicLabel(), expectedPatBind, existLinearBind)
		}
		for i := len(arm.Patterns); i < len(scrutTys); i++ {
			if r.typeDiscipline(scrutTys[i]) == spec.UseLinear {
				r.addDiag(spec.NewDiag(spec.ErrUse, arm.Span, "Recheck: IRCase arm omits pattern for linear scrutinee %d (%s)", i, scrutTys[i]))
			}
		}
		boundNames := make(map[string]bool, len(arm.Bindings))
		for _, b := range arm.Bindings {
			boundNames[b.Name] = true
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
		if len(expectedPatBind) > 0 {
			names := make([]string, 0, len(expectedPatBind))
			for nm := range expectedPatBind {
				names = append(names, nm)
			}
			sort.Strings(names)
			for _, nm := range names {
				if boundNames[nm] {
					continue
				}
				if expTy := expectedPatBind[nm]; (expTy != nil && r.typeDiscipline(expTy) == spec.UseLinear) || existLinearBind[nm] {
					r.addDiag(spec.NewDiag(spec.ErrUse, arm.Span, "Recheck: IRCase arm omits binding for linear pattern variable %q (%s)", nm, expTy))
				}
			}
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
		env.pc = acc.pc
		env.addUnshadowedFactsFrom(acc)
		env.recordEff(acc.observedEff)
		env.control = mergeControlSummaries(env.control, acc.control)
	}
	// B1(a): Result label must cover scrutinee/guard/PC label.
	r.requireLabelCovers(scLbl, e.Type, "IRCase", e.Span)
	return e.Type
}

// collectPatternBindingTypes computes expected types of pattern-bound variables directly
// from scrutinee types (without inference) so forged CaseArm.Bindings are rejected.
func (r *rechecker) collectPatternBindingTypes(pat spec.Pattern, scrutTy spec.Type, lbl spec.Label, out map[string]spec.Type, existLinear map[string]bool) {
	if pat == nil || scrutTy == nil {
		return
	}
	in, sLbl := spec.UnwrapLabel(scrutTy)
	effLbl := lbl.Meet(sLbl)
	switch p := pat.(type) {
	case *spec.WildPat:
		if r.typeDiscipline(in) == spec.UseLinear {
			r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: wildcard pattern '_' cannot discard linear value of type %s", in))
		}
	case *spec.VarPat:
		if p.Name == "" || p.Name == "_" {
			if r.typeDiscipline(in) == spec.UseLinear {
				r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: wildcard pattern '_' cannot discard linear value of type %s", in))
			}
		} else {
			out[p.Name] = spec.WrapLabel(in, effLbl)
		}
	case *spec.TuplePat:
		if tt, ok := in.(*spec.TTuple); ok {
			for i := 0; i < len(tt.Elems); i++ {
				if i < len(p.Elems) {
					r.collectPatternBindingTypes(p.Elems[i], tt.Elems[i], effLbl, out, existLinear)
				} else if r.typeDiscipline(tt.Elems[i]) == spec.UseLinear {
					r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: tuple pattern omits linear element %d of type %s", i, tt.Elems[i]))
				}
			}
		}
	case *spec.CtorPat:
		switch x := in.(type) {
		case *spec.TOption:
			if p.Name == "Some" {
				if len(p.Args) == 1 {
					r.collectPatternBindingTypes(p.Args[0], x.Elem, effLbl, out, existLinear)
				} else if r.typeDiscipline(x.Elem) == spec.UseLinear {
					r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: Option.Some pattern omits linear payload %s", x.Elem))
				}
			}
		case *spec.TResult:
			if p.Name == "Ok" {
				if len(p.Args) == 1 {
					r.collectPatternBindingTypes(p.Args[0], x.Ok, effLbl, out, existLinear)
				} else if r.typeDiscipline(x.Ok) == spec.UseLinear {
					r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: Result.Ok pattern omits linear payload %s", x.Ok))
				}
			} else if p.Name == "Err" {
				if len(p.Args) == 1 {
					r.collectPatternBindingTypes(p.Args[0], x.Err, effLbl, out, existLinear)
				} else if r.typeDiscipline(x.Err) == spec.UseLinear {
					r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: Result.Err pattern omits linear payload %s", x.Err))
				}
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
					// Record label coverage for any VarPat and reject WildPat/omitted linear existential fields.
					for j := 0; j < len(v.Fields); j++ {
						if j >= len(p.Args) {
							if r.typeDiscipline(v.Fields[j].Type) == spec.UseLinear {
								r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: constructor pattern %s omits linear existential field %d (%s)", p.Name, j, v.Fields[j].Type))
							}
							continue
						}
						switch ap := p.Args[j].(type) {
						case *spec.WildPat:
							if r.typeDiscipline(v.Fields[j].Type) == spec.UseLinear {
								r.addDiag(spec.NewDiag(spec.ErrUse, ap.Span, "Recheck: wildcard pattern '_' cannot discard linear existential field of type %s", v.Fields[j].Type))
							}
						case *spec.VarPat:
							if ap.Name == "" || ap.Name == "_" {
								if r.typeDiscipline(v.Fields[j].Type) == spec.UseLinear {
									r.addDiag(spec.NewDiag(spec.ErrUse, ap.Span, "Recheck: wildcard pattern '_' cannot discard linear existential field of type %s", v.Fields[j].Type))
								}
							} else {
								out[ap.Name] = &spec.TLabeled{Inner: nil, Label: effLbl}
								if existLinear != nil && r.typeDiscipline(v.Fields[j].Type) == spec.UseLinear {
									existLinear[ap.Name] = true
								}
							}
						}
					}
					return
				}
				for j := 0; j < len(v.Fields); j++ {
					ft := sub.applyType(v.Fields[j].Type)
					if j < len(p.Args) {
						r.collectPatternBindingTypes(p.Args[j], ft, effLbl, out, existLinear)
					} else if r.typeDiscipline(ft) == spec.UseLinear {
						r.addDiag(spec.NewDiag(spec.ErrUse, p.Span, "Recheck: constructor pattern %s omits linear field %d (%s)", p.Name, j, ft))
					}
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
					if aEnv.typeEqs == nil {
						aEnv.typeEqs = make(map[string]spec.Type, 1)
					}
					aEnv.typeEqs[tv.Name] = ra.Type
				}
			case spec.KindNat:
				if len(sa.Nat.Terms) == 1 && sa.Nat.Terms[0].Coeff.Cmp(big.NewInt(1)) == 0 &&
					(sa.Nat.Const == nil || sa.Nat.Const.Sign() == 0) {
					if aEnv.natEqs == nil {
						aEnv.natEqs = make(map[string]spec.NatExpr, 1)
					}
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
			consumedInBody := false
			if _, stillLive := bodyEnv.delta[o]; !stillLive {
				consumedInBody = true
			}
			for _, ek := range bodyEnv.exits.SortedKeys() {
				if ek.Tag == spec.ExitFail {
					if _, liveOnFail := bodyEnv.exits[ek].Live[o]; !liveOnFail {
						consumedInBody = true
					}
				}
			}
			if consumedInBody {
				r.addDiag(spec.NewDiag(spec.ErrRetry, e.Span, "Recheck: IREncore %d consumes entry %s resource %q", e.Retries, entry.Discipline, entry.Binding))
			}
		}
	}
	if e.Handler != nil {
		var failStates []spec.ExitState
		for _, ek := range bodyEnv.exits.SortedKeys() {
			if ek.Tag == spec.ExitFail {
				failStates = append(failStates, bodyEnv.exits[ek])
				delete(bodyEnv.exits, ek)
			} else {
				_, diags := r.checkDischarged(bodyEnv.exits[ek].Live, allowedOuter, e.Span)
				r.addDiags(diags)
			}
		}
		hEnv := env.clone()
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
			hEnv.facts = acc.Facts
		}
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
		for _, ek := range bodyEnv.exits.SortedKeys() {
			_, diags := r.checkDischarged(bodyEnv.exits[ek].Live, allowedOuter, e.Span)
			r.addDiags(diags)
		}
		env.delta = bodyEnv.delta
		env.exits = bodyEnv.exits
		env.unreachable = bodyEnv.unreachable
		env.recordEff(bodyEnv.observedEff)
		env.control = mergeControlSummaries(env.control, bodyEnv.control)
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
	bEnv.exits = spec.ExitMap{}
	bodyTy := r.recheckExpr(e.Body, bEnv)
	if !bEnv.unreachable && bodyTy != nil && r.typeDiscipline(bodyTy) == spec.UseLinear {
		r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRRepeat body discards linear value %s", bodyTy))
	}

	if !bEnv.unreachable {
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
		_, diags := r.checkDischarged(bEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}

	hasBreak := false
	var breakState spec.ExitState
	for _, ek := range bEnv.exits.SortedKeys() {
		es := bEnv.exits[ek]
		if ek.Tag == spec.ExitBreak && (ek.Label == "" || ek.Label == e.Label) {
			_, diags := r.checkDischarged(es.Live, allowedOuter, e.Span)
			r.addDiags(diags)
			if e.Count != 1 {
				for o, entry := range entryDelta {
					if _, stillLive := es.Live[o]; !stillLive {
						r.addDiag(spec.NewDiag(
							spec.ErrUse,
							e.Span,
							"Recheck: IRRepeat (count %d) break consumes outer %s resource %q (%s)",
							e.Count, entry.Discipline, entry.Binding, o,
						).WithOrigin(string(o)))
					}
				}
			}
			if !hasBreak {
				breakState = es
				hasBreak = true
			} else {
				var j spec.ExitState
				var d *spec.Diag
				if r.deps.Uses != nil {
					j, d = r.deps.Uses.JoinExits(breakState, es, e.Span)
				} else {
					j, d = fallbackJoinExits(breakState, es, e.Span)
				}
				r.addDiag(d)
				breakState = j
			}
			continue
		}
		if existing, has := env.exits[ek]; has {
			var j spec.ExitState
			var d *spec.Diag
			if r.deps.Uses != nil {
				j, d = r.deps.Uses.JoinExits(existing, es, e.Span)
			} else {
				j, d = fallbackJoinExits(existing, es, e.Span)
			}
			r.addDiag(d)
			env.exits[ek] = j
		} else {
			if env.exits == nil {
				env.exits = make(spec.ExitMap, len(bEnv.exits))
			}
			env.exits[ek] = es
		}
	}

	if e.Count > 0 {
		switch {
		case !bEnv.unreachable && hasBreak:
			normState := bEnv.snapshotExitState()
			var j spec.ExitState
			var d *spec.Diag
			if r.deps.Uses != nil {
				j, d = r.deps.Uses.JoinExits(normState, breakState, e.Span)
			} else {
				j, d = fallbackJoinExits(normState, breakState, e.Span)
			}
			r.addDiag(d)
			env.delta = j.Live
			env.pc = j.PC
		case !bEnv.unreachable && !hasBreak:
			env.pc = bEnv.pc
		case bEnv.unreachable && hasBreak:
			env.delta = breakState.Live
			env.pc = breakState.PC
		case bEnv.unreachable && !hasBreak:
			for o := range entryDelta {
				delete(env.delta, o)
			}
			env.unreachable = true
		}
	}
	env.recordEff(bEnv.observedEff)
	env.control = mergeControlSummaries(env.control, bEnv.control)
	return &spec.TPrim{Kind: spec.PrimUnit}
}

// D5: IRUsing closes its own cleanup slot and discharges all other origins bound inside.
func (r *rechecker) recheckUsing(e *spec.IRUsing, env *recheckEnv) spec.Type {
	vTy := r.recheckExpr(e.Value, env)
	forbidUsing := false
	if r.containsCustodySecret(vTy) {
		forbidUsing = true
		r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: using cannot implicitly close private custody secret %q (%s); call explicit cleanup op", e.Name, vTy))
	} else if r.prof.Target == spec.TargetGoCustody {
		forbidUsing = true
		r.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "Recheck: using statement is forbidden in go_custody"))
	}
	allowedOuter := map[spec.OriginID]bool{}
	for o := range env.delta {
		allowedOuter[o] = true
	}
	bEnv := env.clone()
	bEnv.exits = spec.ExitMap{}
	r.bindRecheckVar(bEnv, e.Name, vTy, e.Origin, e.Span)
	if !forbidUsing && e.Origin != "" {
		bEnv.usingSlots = append(bEnv.usingSlots, e.Origin)
	}
	resTy := r.recheckExpr(e.Body, bEnv)
	r.checkBlockResult("IRUsing", resTy, e.Type, bEnv, e.Span, false)
	if !forbidUsing && e.Origin != "" {
		delete(bEnv.delta, e.Origin)
	}
	if !bEnv.unreachable {
		_, diags := r.checkDischarged(bEnv.delta, allowedOuter, e.Span)
		r.addDiags(diags)
	}
	for _, ek := range bEnv.exits.SortedKeys() {
		es := bEnv.exits[ek]
		if !forbidUsing && e.Origin != "" {
			delete(es.Live, e.Origin)
		}
		_, diags := r.checkDischarged(es.Live, allowedOuter, e.Span)
		r.addDiags(diags)
		if env.exits == nil {
			env.exits = make(spec.ExitMap, len(bEnv.exits))
		}
		env.exits[ek] = es
	}
	for o := range env.delta {
		if _, live := bEnv.delta[o]; !live {
			delete(env.delta, o)
		}
	}
	env.recordEff(bEnv.observedEff)
	env.control = mergeControlSummaries(env.control, bEnv.control)
	if bEnv.unreachable {
		env.unreachable = true
	}
	return e.Type
}

func (r *rechecker) recheckFrameSend(e *spec.IRFrameSend, env *recheckEnv) spec.Type {
	frameCap := uint64(r.prof.Wire.FrameSymbols)
	streamCap := uint64(r.prof.Wire.StreamSymbols)

	eff := spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend, Index: string(e.Circuit)}}, "")
	if !eff.SubrowOf(env.allowedEff) {
		r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: IRFrameSend requires send<%s> effect", e.Circuit))
	}
	env.recordEff(eff)

	var minLen, maxLen uint64
	bounded := true
	payloadLbl := spec.PublicLabel()
	if len(e.Glyphs) > 0 {
		minLen = uint64(len(e.Glyphs))
		maxLen = uint64(len(e.Glyphs))
		for _, g := range e.Glyphs {
			if g >= 64 {
				r.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "Recheck: IRFrameSend glyph %d exceeds 64-symbol alphabet", g))
				break
			}
		}
		if e.Payload != nil {
			pTy := r.recheckExpr(e.Payload, env)
			_, payloadLbl = spec.UnwrapLabel(pTy)
		}
	} else if e.Payload != nil {
		pTy := r.recheckExpr(e.Payload, env)
		var pIn spec.Type
		pIn, payloadLbl = spec.UnwrapLabel(pTy)
		minLen, maxLen, bounded = r.recheckPayloadSymbolBounds(pIn, env, frameCap, e.Span)
	}

	// IFC flow: frame emission and payload are visible to Public circuit.
	if r.deps.Uses != nil {
		if d := r.deps.Uses.CheckFlow(payloadLbl, env.pc, spec.PublicLabel(), e.Span, fmt.Sprintf("Recheck frame <%s>", e.Kind)); d != nil {
			r.addDiag(d)
		}
	} else if !payloadLbl.Meet(env.pc).FlowsTo(spec.PublicLabel()) {
		r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: frame <%s> leaks %s to Public", e.Kind, payloadLbl.Meet(env.pc)))
	}
	env.control.HasLatentSink = true
	env.control.RequiredSink = spec.PublicLabel()
	env.control.SendsMessage = true

	// Single-frame ceiling (0 <= len <= F).
	if bounded && frameCap > 0 && maxLen > frameCap {
		r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: frame <%s> payload may require %d symbols, exceeding frame maximum %d", e.Kind, maxLen, frameCap))
	}

	// Resolve optional @ref citation.
	var refInfo *recheckFrameInfo
	if e.Ref != "" {
		if info, ok := env.frameRefs[e.Ref]; ok {
			cp := info
			refInfo = &cp
		} else if bTy, okG := env.gamma[e.Ref]; okG {
			in := unwrapNoLabel(bTy)
			switch x := in.(type) {
			case *spec.TRef:
				refInfo = &recheckFrameInfo{
					Circuit:  x.Circuit,
					Sender:   x.Sender,
					Kind:     x.Kind,
					FrameID:  x.FrameID,
					MinLen:   maxConstUint64(x.Low),
					MaxLen:   maxConstUint64(x.High),
					IsPart:   x.Kind == "part",
					IsCancel: x.Kind == "cancel",
				}
			case *spec.TDecodedEvent:
				r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: decoded recorded event @%s is not a live receipt", e.Ref))
			case *spec.TSimulatedReceipt:
				r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: simulated receipt @%s is not a live receipt", e.Ref))
			default:
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: frame reference @%s is not a live receipt (got %s)", e.Ref, bTy))
			}
		} else {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: unknown frame reference @%s", e.Ref))
		}
		if refInfo != nil && refInfo.Circuit != "" && e.Circuit != "" && refInfo.Circuit != e.Circuit {
			r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: cannot cite receipt @%s from circuit %s inside circuit %s", e.Ref, refInfo.Circuit, e.Circuit))
		}
	}

	checkNormalCitation := func(required bool) bool {
		if refInfo == nil {
			if required {
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <%s> requires a normal earlier citation", e.Kind))
			}
			return false
		}
		if refInfo.IsPart || refInfo.IsCancel {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <%s> cannot cite <%s> receipt @%s as a normal citation", e.Kind, refInfo.Kind, e.Ref))
			return false
		}
		return true
	}

	isPart := false
	isCancel := false
	resLow := minLen
	resHigh := maxLen
	spentAnsHandled := false
	spentTilHandled := false
	newAnsHandled := false
	newTilHandled := false

	switch e.Kind {
	case "say", "teach":
		if minLen == 0 {
			r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: <%s> requires a nonempty payload", e.Kind))
		}
		if e.Ref != "" {
			checkNormalCitation(false)
		}

	case "refer", "echo":
		checkNormalCitation(true)

	case "which":
		if checkNormalCitation(true) {
			if refInfo.Sender != "" && e.Sender != "" && refInfo.Sender == e.Sender {
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <which> by %q cannot cite own frame @%s", e.Sender, e.Ref))
			}
			if refInfo.Kind == "which" {
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <which> cannot cite another <which> frame @%s", e.Ref))
			}
		}
		if e.NewAns != "" {
			ansPeer := ""
			if refInfo != nil {
				ansPeer = refInfo.Sender
			}
			if env.delta == nil {
				env.delta = make(map[spec.OriginID]spec.ResourceEntry, 1)
			}
			env.delta[e.NewAns] = spec.ResourceEntry{
				Origin:     e.NewAns,
				Binding:    "answer@" + e.FrameID,
				Type:       &spec.TAnswer{Circuit: e.Circuit, FrameID: e.FrameID, Peer: ansPeer},
				Discipline: spec.UseAffine,
				Scope:      e.Circuit,
				Span:       e.Span,
			}
			if e.FrameID != "" {
				if env.questionAns == nil {
					env.questionAns = make(map[string]spec.OriginID, 1)
				}
				env.questionAns[e.FrameID] = e.NewAns
			}
			newAnsHandled = true
		}

	case "clarify":
		if minLen == 0 {
			r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: <clarify> requires a nonempty payload"))
		}
		if checkNormalCitation(true) {
			if refInfo.Kind != "which" {
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <clarify> must cite a peer's <which> frame, got <%s>", refInfo.Kind))
			} else if refInfo.Sender != "" && e.Sender != "" && refInfo.Sender == e.Sender {
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <clarify> by %q cannot cite own <which>", e.Sender))
			}
			if e.SpentAns == "" {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: <clarify> must spend an Answer right"))
			} else {
				if refInfo.FrameID != "" {
					if wantAns, hasQ := env.questionAns[refInfo.FrameID]; hasQ && wantAns != e.SpentAns {
						r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: <clarify> spent Answer %s does not match question @%s (%s)", e.SpentAns, e.Ref, wantAns))
					}
				}
				if _, live := env.delta[e.SpentAns]; !live {
					r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRFrameSend spends unavailable Answer origin %s", e.SpentAns))
				} else {
					delete(env.delta, e.SpentAns)
				}
				spentAnsHandled = true
			}
		}

	case "part":
		isPart = true
		if minLen == 0 {
			r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: <part> requires a nonempty payload"))
		}
		var prevAcc uint64
		if curTail, hasOpen := env.senderTail[e.Sender]; hasOpen {
			if refInfo == nil || !refInfo.IsPart {
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: sender %q already has an open <part> chain and must cite its latest tail", e.Sender))
			} else if refInfo.TailOrigin != "" && refInfo.TailOrigin != curTail {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: stale stream tail @%s for sender %q", e.Ref, e.Sender))
			} else if e.SpentTil != curTail {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: <part> continuation must spend latest tail %s (got %s)", curTail, e.SpentTil))
			} else if entry, live := env.delta[curTail]; !live {
				r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: stream tail %s already consumed", curTail))
			} else {
				if tl, ok := entry.Type.(*spec.TTail); ok {
					prevAcc = maxConstUint64(tl.AccLen)
				}
				delete(env.delta, curTail)
				spentTilHandled = true
			}
		} else if e.Ref != "" {
			checkNormalCitation(false)
		}
		accMax, carryAcc := bits.Add64(prevAcc, maxLen, 0)
		if carryAcc != 0 || (streamCap > 0 && accMax > streamCap) {
			r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: assembled stream length exceeds maximum %d symbols", streamCap))
			if carryAcc != 0 {
				accMax = math.MaxUint64
			}
		}
		if e.NewTil == "" {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: <part> must bind a linear Tail origin"))
		} else {
			if env.delta == nil {
				env.delta = make(map[spec.OriginID]spec.ResourceEntry, 1)
			}
			env.delta[e.NewTil] = spec.ResourceEntry{
				Origin:     e.NewTil,
				Binding:    e.Target,
				Type:       &spec.TTail{Circuit: e.Circuit, Sender: e.Sender, FrameID: e.FrameID, AccLen: spec.NatConst(accMax)},
				Discipline: spec.UseLinear,
				Scope:      e.Circuit,
				Span:       e.Span,
			}
			if env.senderTail == nil {
				env.senderTail = make(map[string]spec.OriginID, 1)
			}
			env.senderTail[e.Sender] = e.NewTil
			newTilHandled = true
		}
		resLow = satAddUint64(prevAcc, minLen)
		resHigh = accMax

	case "end":
		var prevAcc uint64
		curTail, hasOpen := env.senderTail[e.Sender]
		if !hasOpen {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <end> requires an open <part> tail for sender %q", e.Sender))
		} else if refInfo == nil || !refInfo.IsPart {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <end> must cite the latest open <part> tail for sender %q", e.Sender))
		} else if refInfo.TailOrigin != "" && refInfo.TailOrigin != curTail {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: stale stream tail @%s on <end>", e.Ref))
		} else if e.SpentTil != curTail {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: <end> must spend latest tail %s (got %s)", curTail, e.SpentTil))
		} else if entry, live := env.delta[curTail]; !live {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: stream tail %s already consumed", curTail))
		} else {
			if tl, ok := entry.Type.(*spec.TTail); ok {
				prevAcc = maxConstUint64(tl.AccLen)
			}
			delete(env.delta, curTail)
			delete(env.senderTail, e.Sender)
			spentTilHandled = true
		}
		totalMax, carryTot := bits.Add64(prevAcc, maxLen, 0)
		if carryTot != 0 || (streamCap > 0 && totalMax > streamCap) {
			r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: assembled stream length exceeds stream limit %d symbols", streamCap))
			if carryTot != 0 {
				totalMax = math.MaxUint64
			}
		}
		resLow = satAddUint64(prevAcc, minLen)
		resHigh = totalMax

	case "cancel":
		isCancel = true
		if maxLen > 0 {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <cancel> payload must be empty (got %d symbols)", maxLen))
		}
		curTail, hasOpen := env.senderTail[e.Sender]
		if !hasOpen {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <cancel> requires an open <part> tail for sender %q", e.Sender))
		} else if refInfo == nil || !refInfo.IsPart {
			r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: <cancel> must cite the latest open <part> tail for sender %q", e.Sender))
		} else if refInfo.TailOrigin != "" && refInfo.TailOrigin != curTail {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: stale stream tail @%s on <cancel>", e.Ref))
		} else if e.SpentTil != curTail {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: <cancel> must spend latest tail %s (got %s)", curTail, e.SpentTil))
		} else if _, live := env.delta[curTail]; !live {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: stream tail %s already consumed", curTail))
		} else {
			delete(env.delta, curTail)
			delete(env.senderTail, e.Sender)
			spentTilHandled = true
		}
		resLow = 0
		resHigh = 0

	default:
		r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: unknown base frame act <%s>", e.Kind))
	}

	if e.SpentAns != "" && !spentAnsHandled {
		if _, live := env.delta[e.SpentAns]; !live {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRFrameSend spends unavailable Answer origin %s", e.SpentAns))
		} else {
			delete(env.delta, e.SpentAns)
		}
	}
	if e.SpentTil != "" && !spentTilHandled {
		if _, live := env.delta[e.SpentTil]; !live {
			r.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "Recheck: IRFrameSend spends unavailable Tail origin %s", e.SpentTil))
		} else {
			delete(env.delta, e.SpentTil)
		}
	}
	if e.NewAns != "" && !newAnsHandled {
		if env.delta == nil {
			env.delta = make(map[spec.OriginID]spec.ResourceEntry, 1)
		}
		env.delta[e.NewAns] = spec.ResourceEntry{
			Origin:     e.NewAns,
			Binding:    "answer@" + e.FrameID,
			Type:       &spec.TAnswer{Circuit: e.Circuit, FrameID: e.FrameID},
			Discipline: spec.UseAffine,
			Scope:      e.Circuit,
			Span:       e.Span,
		}
	}
	if e.NewTil != "" && !newTilHandled {
		if env.delta == nil {
			env.delta = make(map[spec.OriginID]spec.ResourceEntry, 1)
		}
		env.delta[e.NewTil] = spec.ResourceEntry{
			Origin:     e.NewTil,
			Binding:    e.Target,
			Type:       &spec.TTail{Circuit: e.Circuit, Sender: e.Sender, FrameID: e.FrameID},
			Discipline: spec.UseLinear,
			Scope:      e.Circuit,
			Span:       e.Span,
		}
	}

	if e.Type != nil {
		in := unwrapNoLabel(e.Type)
		if ref, ok := in.(*spec.TRef); ok {
			if e.Circuit != "" && ref.Circuit != "" && ref.Circuit != e.Circuit {
				r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: IRFrameSend receipt circuit %s != %s", ref.Circuit, e.Circuit))
			}
			if ref.Kind != "" && e.Kind != "" && ref.Kind != e.Kind {
				r.addDiag(spec.NewDiag(spec.ErrProtocol, e.Span, "Recheck: IRFrameSend receipt kind %q != %q", ref.Kind, e.Kind))
			}
			if bounded && !r.recheckBoundLeq(spec.NatConst(resHigh), ref.High, env, e.Span) {
				r.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "Recheck: IRFrameSend receipt upper bound %s understates payload max %d", ref.High, resHigh))
			}
		} else if p, okU := in.(*spec.TPrim); !okU || p.Kind != spec.PrimUnit {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: IRFrameSend must have Ref or Unit type, got %s", e.Type))
		}
	}

	// Bind target receipt in Γ and frameRefs so subsequent $target and @target resolve in Recheck.
	if e.Target != "" {
		if e.Type != nil {
			if env.gamma == nil {
				env.gamma = make(map[string]spec.Type, 1)
			}
			env.gamma[e.Target] = e.Type
		}
		if env.frameRefs == nil {
			env.frameRefs = make(map[string]recheckFrameInfo, 1)
		}
		env.frameRefs[e.Target] = recheckFrameInfo{
			Circuit:    e.Circuit,
			Sender:     e.Sender,
			Kind:       e.Kind,
			FrameID:    e.FrameID,
			MinLen:     resLow,
			MaxLen:     resHigh,
			IsPart:     isPart,
			IsCancel:   isCancel,
			TailOrigin: e.NewTil,
		}
	}
	return e.Type
}

func (r *rechecker) recheckPayloadSymbolBounds(t spec.Type, env *recheckEnv, frameCap uint64, span spec.Span) (uint64, uint64, bool) {
	boundPair := func(loExpr, hiExpr spec.NatExpr, mult uint64) (uint64, uint64, bool) {
		var lo uint64
		if lv, ok := loExpr.IsConst(); ok {
			if lv.Sign() < 0 || !lv.IsUint64() {
				r.addDiag(spec.NewDiag(spec.ErrSize, span, "Recheck: frame payload lower bound %s overflows uint64", loExpr))
				return 0, frameCap, false
			}
			hiCarry, scaled := bits.Mul64(lv.Uint64(), mult)
			if hiCarry != 0 {
				r.addDiag(spec.NewDiag(spec.ErrSize, span, "Recheck: frame payload lower bound %s*%d overflows uint64", loExpr, mult))
				return math.MaxUint64, math.MaxUint64, false
			}
			lo = scaled
		} else if r.recheckBoundLeq(spec.NatConst(1), loExpr, env, span) {
			lo = mult
		}

		if hv, ok := hiExpr.IsConst(); ok {
			if hv.Sign() < 0 || !hv.IsUint64() {
				r.addDiag(spec.NewDiag(spec.ErrSize, span, "Recheck: frame payload upper bound %s overflows uint64", hiExpr))
				return lo, frameCap, false
			}
			hiCarry, scaled := bits.Mul64(hv.Uint64(), mult)
			if hiCarry != 0 {
				r.addDiag(spec.NewDiag(spec.ErrSize, span, "Recheck: frame payload upper bound %s*%d overflows uint64", hiExpr, mult))
				return lo, frameCap, false
			}
			return lo, scaled, true
		}

		scaledHi := hiExpr
		if mult > 1 {
			scaledHi = hiExpr.Scale(big.NewInt(int64(mult)))
		}
		if frameCap > 0 && r.recheckBoundLeq(scaledHi, spec.NatConst(frameCap), env, span) {
			return lo, frameCap, true
		}
		r.addDiag(spec.NewDiag(spec.ErrSize, span, "Recheck: frame payload upper bound %s is not statically bounded by frame limit %d", scaledHi, frameCap))
		return lo, frameCap, false
	}

	switch x := t.(type) {
	case *spec.TSeq:
		return boundPair(x.Low, x.High, 1)
	case *spec.TRef:
		return boundPair(x.Low, x.High, 1)
	case *spec.TBytes:
		return boundPair(x.Low, x.High, 2)
	case *spec.TPrim:
		if x.Kind == spec.PrimBool || x.Kind == spec.PrimGlyph || x.Kind == spec.PrimToken {
			return 1, 1, true
		}
	case *spec.TQuantity:
		return 1, 16, true
	}
	return 1, 1, true
}

func (r *rechecker) buildRecheckCoverageColumn(t spec.Type, env *recheckEnv, visited map[string]bool) spec.CoverageColumn {
	in := unwrapNoLabel(t)
	if in == nil {
		return spec.CoverageColumn{Name: "unknown", IsOpen: true}
	}
	switch x := in.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return spec.CoverageColumn{Name: "Bool", IsBool: true}
		}
		return spec.CoverageColumn{Name: x.String(), IsOpen: true}
	case *spec.TTuple:
		subCols := make([]spec.CoverageColumn, len(x.Elems))
		for i, el := range x.Elems {
			subCols[i] = r.buildRecheckCoverageColumn(el, env, visited)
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
				{Name: "Some", Arity: 1, SubColumns: []spec.CoverageColumn{r.buildRecheckCoverageColumn(x.Elem, env, visited)}},
			},
		}
	case *spec.TResult:
		return spec.CoverageColumn{
			Name: "Result",
			Variants: []spec.CoverageVariant{
				{Name: "Ok", Arity: 1, SubColumns: []spec.CoverageColumn{r.buildRecheckCoverageColumn(x.Ok, env, visited)}},
				{Name: "Err", Arity: 1, SubColumns: []spec.CoverageColumn{r.buildRecheckCoverageColumn(x.Err, env, visited)}},
			},
		}
	case *spec.TNominal:
		if ch, ok := r.choicesByName[x.ID.Name]; ok && ch.ID == x.ID {
			vKey := x.ID.String() + "|" + x.String()
			if visited[vKey] {
				return spec.CoverageColumn{Name: ch.ID.Name, IsOpen: true}
			}
			visited[vKey] = true
			defer delete(visited, vKey)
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
					if !r.recheckGADTIndicesCompatible(v.RetArgs, x.Args) {
						impossible = true
					}
				}
				subCols := make([]spec.CoverageColumn, len(v.Fields))
				for j, f := range v.Fields {
					subCols[j] = r.buildRecheckCoverageColumn(sub.applyType(f.Type), env, visited)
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

func (r *rechecker) recheckGADTIndicesCompatible(retArgs, scrutArgs []spec.StaticVal) bool {
	for i := range retArgs {
		ra := retArgs[i]
		sa := scrutArgs[i]
		switch ra.Kind.Tag {
		case spec.KindType, spec.KindData:
			if !typeIndicesCompatible(ra.Type, sa.Type) {
				return false
			}
		case spec.KindNat:
			if rConst, ok1 := ra.Nat.IsConst(); ok1 {
				if sConst, ok2 := sa.Nat.IsConst(); ok2 && rConst.Cmp(sConst) != 0 {
					return false
				}
			}
		}
	}
	return true
}

func typeIndicesCompatible(a, b spec.Type) bool {
	a, b = spec.Deref(a), spec.Deref(b)
	if a == nil || b == nil {
		return true
	}
	if _, ok := a.(*spec.TVar); ok {
		return true
	}
	if _, ok := b.(*spec.TVar); ok {
		return true
	}
	switch x := a.(type) {
	case *spec.TOption:
		y, ok := b.(*spec.TOption)
		return ok && typeIndicesCompatible(x.Elem, y.Elem)
	case *spec.TResult:
		y, ok := b.(*spec.TResult)
		return ok && typeIndicesCompatible(x.Ok, y.Ok) && typeIndicesCompatible(x.Err, y.Err)
	case *spec.TTuple:
		y, ok := b.(*spec.TTuple)
		if !ok || len(x.Elems) != len(y.Elems) {
			return false
		}
		for i := range x.Elems {
			if !typeIndicesCompatible(x.Elems[i], y.Elems[i]) {
				return false
			}
		}
		return true
	case *spec.TSeq:
		y, ok := b.(*spec.TSeq)
		return ok && typeIndicesCompatible(x.Elem, y.Elem)
	case *spec.TNominal:
		y, ok := b.(*spec.TNominal)
		if !ok || x.ID != y.ID || len(x.Args) != len(y.Args) {
			return false
		}
		for i := range x.Args {
			if (x.Args[i].Kind.Tag == spec.KindType || x.Args[i].Kind.Tag == spec.KindData) &&
				!typeIndicesCompatible(x.Args[i].Type, y.Args[i].Type) {
				return false
			}
		}
		return true
	}
	return alphaEqualType(a, b)
}
