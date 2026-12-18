package core

import (
	"fmt"
	"math/big"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// rechecker implements the independent, inference-free kernel Recheck()
// (Chapter 02 & Chapter 09). It NEVER creates or solves TMeta variables and
// NEVER trusts IR type or effect annotations without independently verifying
// them against Γ, Δ, Φ, K, declarations, and primitive contracts.
type rechecker struct {
	mod       *spec.ModuleIR
	deps      spec.CheckerDeps
	prof      spec.Profile
	diags     spec.DiagList
	proofByID map[string]spec.ProofCert
	proofsOK  bool
	typeNodes int

	typesByName    map[string]spec.TypeDefIR
	recordsByName  map[string]spec.RecordDefIR
	choicesByName  map[string]spec.ChoiceDefIR
	refrainByName  map[string]spec.RefrainIR
	inputByName    map[string]spec.InputDefIR
	expectedCodecs map[string]spec.CodecDescriptor
}

type recheckEnv struct {
	gamma       map[string]spec.Type
	origins     map[string]spec.OriginID
	originAlias map[spec.OriginID]spec.OriginID // maps IR origin -> synthetic param origin once matched
	delta       map[spec.OriginID]spec.ResourceEntry
	facts       []spec.Constraint
	factSet     map[string]bool
	boundHere   map[string]bool         // names bound inside this branch clone (must not leak out as outer facts)
	typeEqs     map[string]spec.Type    // local GADT arm type equalities (forgotten post-arm)
	natEqs      map[string]spec.NatExpr // local GADT arm nat equalities
	skolems     map[string]spec.Kind
	scopes      map[spec.ScopeID]bool
	pc          spec.Label
	allowedEff  spec.EffectRow
	observedEff spec.EffectRow
	retType     spec.Type
	exits       spec.ExitMap
	unreachable bool
	usingSlots  []spec.OriginID
}

func newRecheckEnv(allowedEff spec.EffectRow, retType spec.Type) *recheckEnv {
	return &recheckEnv{
		gamma:       map[string]spec.Type{},
		origins:     map[string]spec.OriginID{},
		originAlias: map[spec.OriginID]spec.OriginID{},
		delta:       map[spec.OriginID]spec.ResourceEntry{},
		factSet:     map[string]bool{},
		typeEqs:     map[string]spec.Type{},
		natEqs:      map[string]spec.NatExpr{},
		skolems:     map[string]spec.Kind{},
		scopes:      map[spec.ScopeID]bool{},
		pc:          spec.PublicLabel(),
		allowedEff:  allowedEff,
		observedEff: spec.PureEffects(),
		retType:     retType,
		exits:       spec.ExitMap{},
	}
}

func (e *recheckEnv) clone() *recheckEnv {
	out := &recheckEnv{
		gamma:       make(map[string]spec.Type, len(e.gamma)),
		origins:     make(map[string]spec.OriginID, len(e.origins)),
		originAlias: make(map[spec.OriginID]spec.OriginID, len(e.originAlias)),
		delta:       make(map[spec.OriginID]spec.ResourceEntry, len(e.delta)),
		facts:       append([]spec.Constraint(nil), e.facts...),
		factSet:     make(map[string]bool, len(e.factSet)),
		boundHere:   map[string]bool{},
		typeEqs:     make(map[string]spec.Type, len(e.typeEqs)),
		natEqs:      make(map[string]spec.NatExpr, len(e.natEqs)),
		skolems:     make(map[string]spec.Kind, len(e.skolems)),
		scopes:      make(map[spec.ScopeID]bool, len(e.scopes)),
		pc:          e.pc,
		allowedEff:  e.allowedEff,
		observedEff: e.observedEff,
		retType:     e.retType,
		exits:       e.exits.Clone(),
		unreachable: e.unreachable,
		usingSlots:  append([]spec.OriginID(nil), e.usingSlots...),
	}
	for k, v := range e.gamma {
		out.gamma[k] = v
	}
	for k, v := range e.origins {
		out.origins[k] = v
	}
	for k, v := range e.originAlias {
		out.originAlias[k] = v
	}
	for k, v := range e.delta {
		out.delta[k] = v
	}
	for k, v := range e.factSet {
		out.factSet[k] = v
	}
	for k, v := range e.typeEqs {
		out.typeEqs[k] = v
	}
	for k, v := range e.natEqs {
		out.natEqs[k] = v
	}
	for k, v := range e.skolems {
		out.skolems[k] = v
	}
	for k, v := range e.scopes {
		out.scopes[k] = v
	}
	return out
}

func (e *recheckEnv) addFact(con spec.Constraint) {
	s := con.String()
	if !e.factSet[s] {
		e.factSet[s] = true
		e.facts = append(e.facts, con)
	}
}

func (e *recheckEnv) addUnshadowedFactsFrom(src *recheckEnv) {
	if src == nil {
		return
	}
	for _, f := range src.facts {
		if !factMentionsBound(f, src.boundHere) {
			e.addFact(f)
		}
	}
}

func factMentionsBound(con spec.Constraint, bound map[string]bool) bool {
	if len(bound) == 0 {
		return false
	}
	for name := range bound {
		if constraintMentionsVar(con, "val#"+name) || constraintMentionsVar(con, "len#"+name) {
			return true
		}
	}
	return false
}

func (e *recheckEnv) recordEff(eff spec.EffectRow) {
	if eff.IsPure() {
		return
	}
	if u, ok := e.observedEff.Union(eff); ok {
		e.observedEff = u
	}
}

func (e *recheckEnv) snapshotExitState() spec.ExitState {
	live := make(map[spec.OriginID]spec.ResourceEntry, len(e.delta))
	for o, entry := range e.delta {
		if !entry.Consumed {
			live[o] = entry
		}
	}
	return spec.ExitState{
		Live:        live,
		ResultLabel: spec.PublicLabel(),
		PC:          e.pc,
		Facts:       append([]spec.Constraint(nil), e.facts...),
		Cost:        spec.ZeroCost(),
	}
}

func newRechecker(mod *spec.ModuleIR, deps spec.CheckerDeps, prof spec.Profile) *rechecker {
	return &rechecker{
		mod:            mod,
		deps:           deps,
		prof:           effectiveProfile(prof),
		proofByID:      map[string]spec.ProofCert{},
		proofsOK:       true,
		typesByName:    map[string]spec.TypeDefIR{},
		recordsByName:  map[string]spec.RecordDefIR{},
		choicesByName:  map[string]spec.ChoiceDefIR{},
		refrainByName:  map[string]spec.RefrainIR{},
		inputByName:    map[string]spec.InputDefIR{},
		expectedCodecs: map[string]spec.CodecDescriptor{},
	}
}

func (r *rechecker) addDiag(d *spec.Diag) {
	if d != nil {
		r.diags.Add(d)
	}
}

func (r *rechecker) addDiags(ds []*spec.Diag) {
	for _, d := range ds {
		r.addDiag(d)
	}
}

func (r *rechecker) recheckModule() {
	// 1. Index declarations and check binder/nesting/node limits + reject any TMeta.
	for _, td := range r.mod.Types {
		r.typesByName[td.ID.Name] = td
		r.checkBinders(td.Params, td.Span)
		r.checkExplicitType(td.Body, td.Span)
	}
	for _, rd := range r.mod.Records {
		r.recordsByName[rd.ID.Name] = rd
		r.checkBinders(rd.Params, rd.Span)
		for _, f := range rd.Fields {
			r.checkExplicitType(f.Type, f.Span)
		}
	}
	for _, cd := range r.mod.Choices {
		r.choicesByName[cd.ID.Name] = cd
		r.checkBinders(cd.Params, cd.Span)
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				r.checkExplicitType(f.Type, f.Span)
			}
			for _, ra := range v.RetArgs {
				r.checkExplicitStaticVal(ra, v.Span)
			}
		}
	}
	for _, in := range r.mod.Inputs {
		r.inputByName[in.Name] = in
		r.checkExplicitType(in.Type, in.Span)
	}
	for _, rf := range r.mod.Refrains {
		r.refrainByName[rf.Name] = rf
		r.checkBinders(rf.Params, rf.Span)
		for _, a := range rf.Args {
			r.checkExplicitType(a.Type, a.Span)
		}
		r.checkExplicitType(rf.Ret, rf.Span)
	}

	// Register module-local nominal records/choices with the codec registry before
	// independently deriving protocol/expression/descriptor Packed1 codecs.
	registerModuleCodecs(r.deps.Codecs, r.mod)

	// 2. Verify ALL embedded ProofCerts independently (F4-PROOF T09-02).
	r.verifyAllProofs()
	r.verifyProtocolCodecs()

	// 3. Re-verify every input default, refrain body, and top-level expression WITHOUT inference.
	for _, in := range r.mod.Inputs {
		if in.Default != nil {
			env := newRecheckEnv(spec.PureEffects(), in.Type)
			got := r.recheckExpr(in.Default, env)
			if got != nil && in.Type != nil && !r.equalTypeInEnv(got, in.Type, env) {
				r.addDiag(spec.NewDiag(spec.ErrType, in.Span, "Recheck: input %q default type %s != declared %s", in.Name, got, in.Type))
			}
		}
	}

	for _, rf := range r.mod.Refrains {
		r.recheckRefrain(rf)
	}

	if len(r.mod.TopLevel) > 0 {
		topEff := spec.NewEffectRow([]spec.Effect{
			{Kind: spec.EffSend}, {Kind: spec.EffFail}, {Kind: spec.EffAwait},
			{Kind: spec.EffRead}, {Kind: spec.EffPropose}, {Kind: spec.EffCommit},
			{Kind: spec.EffPlay}, {Kind: spec.EffRecord}, {Kind: spec.EffPublish},
			{Kind: spec.EffRelease}, {Kind: spec.EffClock}, {Kind: spec.EffPresent},
			{Kind: spec.EffSupervise},
		}, "")
		env := newRecheckEnv(topEff, nil)
		for _, in := range r.mod.Inputs {
			r.bindRecheckVar(env, in.Name, in.Type, "", in.Span)
		}
		for _, expr := range r.mod.TopLevel {
			got := r.recheckExpr(expr, env)
			if !env.unreachable && got != nil && r.typeDiscipline(got) == spec.UseLinear {
				r.addDiag(spec.NewDiag(spec.ErrUse, expr.IRSpan(), "Recheck: top-level linear expression of type %s discarded", got))
			}
		}
		if !env.unreachable {
			_, diags := r.checkDischarged(env.delta, nil, spec.Span{})
			r.addDiags(diags)
		}
		for _, ek := range env.exits.SortedKeys() {
			_, diags := r.checkDischarged(env.exits[ek].Live, nil, spec.Span{})
			r.addDiags(diags)
		}
	}

	// 4. Verify target admission, refrain cost bounds, codec descriptors, and cost admission.
	r.addDiags(checkTargetAdmission(r.mod, r.prof))
	for _, rf := range r.mod.Refrains {
		r.verifyRefrainCost(rf)
		if r.deps.Cost != nil {
			if d := r.deps.Cost.CheckAdmission(rf.Cost, r.prof, rf.Span); d != nil {
				r.addDiag(d)
			}
		}
	}
	r.verifyCodecDescs()

	// 5. Populate Interface, ExplainReport, and AdmissionReport.
	buildInterfaceAndExplain(r.mod, r.deps, r.prof, nil, nil, nil, nil, nil)
	r.mod.Admission.ProfileName = r.prof.Name
	r.mod.Admission.Target = r.prof.Target
	r.mod.Admission.ProofsCount = len(r.mod.Proofs)
	r.mod.Admission.ProofsOK = r.proofsOK
	r.mod.Admission.Rechecked = !r.diags.HasErrors()
	r.mod.Admission.Admitted = !r.diags.HasErrors()
	if r.typeNodes > r.mod.Admission.TypeNodes {
		r.mod.Admission.TypeNodes = r.typeNodes
	}
}

func (r *rechecker) checkBinders(bs []spec.Binder, span spec.Span) {
	if len(bs) > r.prof.MaxStaticBinders {
		r.addDiag(spec.NewDiag(
			spec.ErrLimit,
			span,
			"Recheck: declaration has %d static binders, exceeding cap %d",
			len(bs), r.prof.MaxStaticBinders,
		))
	}
}

func (r *rechecker) checkExplicitType(t spec.Type, span spec.Span) {
	if t == nil {
		return
	}
	// Reject ANY TMeta (even solved ones or unsolved ones) -> F4-INFER.
	if hasRawTMeta(t) || containsUnsolvedMeta(t) {
		r.addDiag(spec.NewDiag(
			spec.ErrInfer,
			span,
			"Recheck: inference unknown TMeta is forbidden in explicit ModuleIR (%s)",
			t,
		))
	}
	if d := typeNesting(t); d > r.prof.MaxTypeNesting {
		r.addDiag(spec.NewDiag(
			spec.ErrLimit,
			span,
			"Recheck: type nesting depth %d exceeds cap %d",
			d, r.prof.MaxTypeNesting,
		))
	}
	r.typeNodes += countTypeNodes(t)
	if r.typeNodes > r.prof.MaxTypeNodes {
		if !r.diags.HasCode(spec.ErrLimit) {
			r.addDiag(spec.NewDiag(
				spec.ErrLimit,
				span,
				"Recheck: normalized type nodes (%d) exceed cap %d",
				r.typeNodes, r.prof.MaxTypeNodes,
			))
		}
	}
}

// hasRawTMeta detects ANY *spec.TMeta node in the type AST (even if Solution != nil),
// ensuring explicit ModuleIR never leaks inference nodes into the kernel.
func hasRawTMeta(t spec.Type) bool {
	if t == nil {
		return false
	}
	switch x := t.(type) {
	case *spec.TMeta:
		return true
	case *spec.TSeq:
		return hasRawTMeta(x.Elem)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if hasRawTMeta(e) {
				return true
			}
		}
	case *spec.TRecord:
		if x.TailID > 0 {
			return true
		}
		for _, f := range x.Fields {
			if hasRawTMeta(f.Type) {
				return true
			}
		}
	case *spec.TOption:
		return hasRawTMeta(x.Elem)
	case *spec.TResult:
		return hasRawTMeta(x.Ok) || hasRawTMeta(x.Err)
	case *spec.TNominal:
		for _, a := range x.Args {
			if (a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData) && hasRawTMeta(a.Type) {
				return true
			}
			if a.Kind.Tag == spec.KindRow && hasRawTMeta(a.Row) {
				return true
			}
		}
	case *spec.TFn:
		for _, p := range x.Params {
			if hasRawTMeta(p) {
				return true
			}
		}
		return hasRawTMeta(x.Ret)
	case *spec.TExists:
		return hasRawTMeta(x.Body)
	case *spec.TLabeled:
		return hasRawTMeta(x.Inner)
	case *spec.TIndex:
		return hasRawTMeta(x.Key) || hasRawTMeta(x.Value)
	case *spec.TSet:
		return hasRawTMeta(x.Key)
	case *spec.TTree:
		return hasRawTMeta(x.Elem)
	case *spec.TTicket:
		return hasRawTMeta(x.Payload)
	case *spec.TRound:
		return hasRawTMeta(x.Payload)
	case *spec.TReply:
		return hasRawTMeta(x.Payload)
	case *spec.TSnapshot:
		return hasRawTMeta(x.Elem)
	case *spec.TPatch:
		return hasRawTMeta(x.Elem)
	case *spec.TEvent:
		return hasRawTMeta(x.Elem)
	case *spec.TCodec:
		return hasRawTMeta(x.Elem) || hasRawTMeta(x.Alphabet)
	case *spec.TPreserved:
		return hasRawTMeta(x.Elem)
	}
	return false
}

func (r *rechecker) checkExplicitStaticVal(sv spec.StaticVal, span spec.Span) {
	if staticValHasMeta(sv) {
		r.addDiag(spec.NewDiag(spec.ErrInfer, span, "Recheck: unsolved static argument meta in %s", sv))
	}
	if sv.Kind.Tag == spec.KindType || sv.Kind.Tag == spec.KindData {
		r.checkExplicitType(sv.Type, span)
	}
	if sv.Kind.Tag == spec.KindRow && sv.Row != nil {
		r.checkExplicitType(sv.Row, span)
	}
}

func (r *rechecker) verifyAllProofs() {
	for _, cert := range r.mod.Proofs {
		if cert.ID == "" {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "Recheck: embedded ProofCert has empty ID"))
			continue
		}
		if _, dup := r.proofByID[cert.ID]; dup {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "Recheck: duplicate ProofCert ID %q", cert.ID))
			continue
		}
		wantDigest, err := spec.ComputePremiseDigest(cert.Premises, cert.Goal)
		if err != nil || cert.PremiseDigest == "" || cert.PremiseDigest != wantDigest {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				spec.Span{},
				"Recheck: ProofCert %q PremiseDigest mismatch (tampered or stale proof)",
				cert.ID,
			))
			continue
		}
		if r.deps.Bounds == nil {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "Recheck: cannot verify ProofCert %q without BoundProver", cert.ID))
			continue
		}
		if d := r.deps.Bounds.VerifyProof(cert, r.prof); d != nil {
			r.proofsOK = false
			r.addDiag(d)
			continue
		}
		r.proofByID[cert.ID] = cert
	}
}

func (r *rechecker) recheckRefrain(rf spec.RefrainIR) {
	env := newRecheckEnv(rf.Effects, rf.Ret)
	for _, w := range rf.Where {
		if w.Constraint != nil {
			env.addFact(*w.Constraint)
		}
	}
	for _, a := range rf.Args {
		r.bindRecheckVar(env, a.Name, a.Type, spec.OriginID("param#"+a.Name), a.Span)
	}
	gotTy := r.recheckExpr(rf.Body, env)
	if !env.unreachable {
		// G1: Implicit-flow check on normal fallthrough return.
		r.requireLabelCovers(env.pc, rf.Ret, "refrain "+rf.Name+" return", rf.Span)
		retPrim, isUnit := unwrapNoLabel(rf.Ret).(*spec.TPrim)
		if isUnit && retPrim.Kind == spec.PrimUnit {
			// D5 fix: even when refrain returns Unit, a moved linear value must not vanish!
			if gotTy != nil && r.typeDiscipline(gotTy) == spec.UseLinear {
				r.addDiag(spec.NewDiag(
					spec.ErrUse,
					rf.Span,
					"Recheck: Unit-returning refrain %q discards linear result of type %s",
					rf.Name, gotTy,
				))
			}
		} else if gotTy != nil && !r.equalTypeInEnv(gotTy, rf.Ret, env) {
			if gp, isNever := unwrapNoLabel(gotTy).(*spec.TPrim); !isNever || gp.Kind != spec.PrimNever {
				r.addDiag(spec.NewDiag(
					spec.ErrType,
					rf.Span,
					"Recheck: refrain %q body type %s does not match declared return %s (missing explicit IRCoerce?)",
					rf.Name, gotTy, rf.Ret,
				))
			}
		}
		_, diags := r.checkDischarged(env.delta, nil, rf.Span)
		r.addDiags(diags)
	}
	for _, ek := range env.exits.SortedKeys() {
		_, diags := r.checkDischarged(env.exits[ek].Live, nil, rf.Span)
		r.addDiags(diags)
	}
	if !env.observedEff.SubrowOf(rf.Effects) {
		r.addDiag(spec.NewDiag(
			spec.ErrEffect,
			rf.Span,
			"Recheck: refrain %q observed effects %s exceed declared %s",
			rf.Name, env.observedEff, rf.Effects,
		))
	}
}

func (r *rechecker) bindRecheckVar(env *recheckEnv, name string, ty spec.Type, orig spec.OriginID, span spec.Span) {
	if ty == nil {
		return
	}
	disc := r.typeDiscipline(ty)
	if disc != spec.UseReusable {
		if orig == "" {
			orig = spec.OriginID(fmt.Sprintf("recheck#%s#%d", name, len(env.delta)+1))
		}
		sc, _ := typeScopeID(ty)
		env.delta[orig] = spec.ResourceEntry{
			Origin:     orig,
			Binding:    name,
			Type:       ty,
			Discipline: disc,
			Scope:      sc,
			Span:       span,
		}
		if name != "" && name != "_" {
			env.origins[name] = orig
		}
	}
	if name != "" && name != "_" {
		env.gamma[name] = ty
		if env.boundHere != nil {
			env.boundHere[name] = true
		}
		// Record sequence/bytes length and quantity/fin value facts for proof-premise verification (T09-02).
		inner := unwrapNoLabel(ty)
		switch x := inner.(type) {
		case *spec.TSeq:
			nv := spec.NatVar("len#" + name)
			if x.Low.Equal(x.High) {
				env.addFact(spec.CEq(nv, x.Low))
			} else {
				env.addFact(spec.CLeq(x.Low, nv))
				env.addFact(spec.CLeq(nv, x.High))
			}
		case *spec.TBytes:
			nv := spec.NatVar("len#" + name)
			if x.Low.Equal(x.High) {
				env.addFact(spec.CEq(nv, x.Low))
			} else {
				env.addFact(spec.CLeq(x.Low, nv))
				env.addFact(spec.CLeq(nv, x.High))
			}
		case *spec.TQuantity:
			nv := spec.NatVar("val#" + name)
			if x.Low.Equal(x.High) {
				env.addFact(spec.CEq(nv, x.Low))
			} else {
				env.addFact(spec.CLeq(x.Low, nv))
				env.addFact(spec.CLeq(nv, x.High))
			}
		case *spec.TFin:
			nv := spec.NatVar("val#" + name)
			env.addFact(spec.CLeq(spec.NatConst(0), nv))
			env.addFact(spec.CLt(nv, x.N))
		}
	}
}

// typeDiscipline computes use discipline consulting module nominal declarations.
func (r *rechecker) typeDiscipline(t spec.Type) spec.UseDiscipline {
	if t == nil {
		return spec.UseReusable
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	switch x := t.(type) {
	case *spec.TNominal:
		if def, ok := r.recordsByName[x.ID.Name]; ok && def.ID == x.ID {
			if len(x.Args) > 0 && len(def.Params) == len(x.Args) {
				sub := newSubstMap()
				for i, p := range def.Params {
					sub.bind(p.Name, x.Args[i])
				}
				u := spec.UseReusable
				for _, f := range def.Fields {
					u = u.Combine(r.typeDiscipline(sub.applyType(f.Type)))
				}
				return u
			}
			return def.Use
		}
		if def, ok := r.choicesByName[x.ID.Name]; ok && def.ID == x.ID {
			if len(x.Args) > 0 && len(def.Params) == len(x.Args) {
				sub := newSubstMap()
				for i, p := range def.Params {
					sub.bind(p.Name, x.Args[i])
				}
				u := spec.UseReusable
				for _, v := range def.Variants {
					for _, f := range v.Fields {
						u = u.Combine(r.typeDiscipline(sub.applyType(f.Type)))
					}
				}
				return u
			}
			return def.Use
		}
		if def, ok := r.typesByName[x.ID.Name]; ok && def.Opaque && def.ID == x.ID {
			return opaqueUseFromDerives(def.Derives)
		}
		return x.Discipline()
	case *spec.TTuple:
		u := spec.UseReusable
		for _, e := range x.Elems {
			u = u.Combine(r.typeDiscipline(e))
		}
		return u
	case *spec.TOption:
		return r.typeDiscipline(x.Elem)
	case *spec.TResult:
		return r.typeDiscipline(x.Ok).Combine(r.typeDiscipline(x.Err))
	case *spec.TExists:
		return r.typeDiscipline(x.Body)
	default:
		return t.Discipline()
	}
}

func (r *rechecker) isDataType(t spec.Type) bool {
	if t == nil {
		return false
	}
	in, _ := spec.UnwrapLabel(spec.Deref(t))
	if isCapabilityOrCredential(in) {
		return false
	}
	switch x := in.(type) {
	case *spec.TNominal:
		if def, ok := r.typesByName[x.ID.Name]; ok && def.Opaque && def.ID == x.ID {
			return def.Derives[spec.PredData]
		}
		if def, ok := r.recordsByName[x.ID.Name]; ok && def.ID == x.ID {
			return def.Derives[spec.PredData]
		}
		if def, ok := r.choicesByName[x.ID.Name]; ok && def.ID == x.ID {
			return def.Derives[spec.PredData]
		}
		return x.Derives[spec.PredData]
	case *spec.TSeq:
		return r.isDataType(x.Elem)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if !r.isDataType(e) {
				return false
			}
		}
		return true
	case *spec.TOption:
		return r.isDataType(x.Elem)
	case *spec.TResult:
		return r.isDataType(x.Ok) && r.isDataType(x.Err)
	case *spec.TExists:
		return x.Binder.Kind.Tag != spec.KindScope && r.isDataType(x.Body)
	default:
		return spec.IsData(in)
	}
}

func (r *rechecker) typeSatisfiesPred(t spec.Type, pred spec.PredicateKind) bool {
	switch pred {
	case spec.PredCopy:
		return r.typeDiscipline(t).CanCopy()
	case spec.PredDrop:
		return r.typeDiscipline(t).CanDrop()
	case spec.PredData:
		return r.isDataType(t)
	case spec.PredEq, spec.PredOrd:
		in := unwrapNoLabel(t)
		if isCapabilityOrCredential(in) {
			return false
		}
		switch x := in.(type) {
		case *spec.TPrim, *spec.TQuantity, *spec.TFin, *spec.TBytes:
			return true
		case *spec.TVar:
			if pred == spec.PredOrd {
				return x.Predicates[spec.PredOrd]
			}
			return x.Predicates[spec.PredEq] || x.Predicates[spec.PredOrd]
		case *spec.TNominal:
			der := x.Derives
			if def, ok := r.typesByName[x.ID.Name]; ok && def.Opaque && def.ID == x.ID {
				der = def.Derives
			} else if def, ok := r.recordsByName[x.ID.Name]; ok && def.ID == x.ID {
				der = def.Derives
			} else if def, ok := r.choicesByName[x.ID.Name]; ok && def.ID == x.ID {
				der = def.Derives
			}
			if pred == spec.PredOrd {
				return der[spec.PredOrd]
			}
			return der[spec.PredEq] || der[spec.PredOrd]
		case *spec.TSeq:
			return r.typeSatisfiesPred(x.Elem, pred)
		case *spec.TTuple:
			for _, e := range x.Elems {
				if !r.typeSatisfiesPred(e, pred) {
					return false
				}
			}
			return true
		case *spec.TOption:
			return r.typeSatisfiesPred(x.Elem, pred)
		case *spec.TResult:
			return r.typeSatisfiesPred(x.Ok, pred) && r.typeSatisfiesPred(x.Err, pred)
		}
	}
	return false
}

// equalTypeInEnv checks definitional type equality under local GADT arm equalities
// (env.typeEqs / env.natEqs) with alpha-equivalence on TExists. No unification!
func (r *rechecker) equalTypeInEnv(a, b spec.Type, env *recheckEnv) bool {
	if env != nil && (len(env.typeEqs) > 0 || len(env.natEqs) > 0) {
		sub := &substMap{Types: env.typeEqs, Nats: env.natEqs}
		a = sub.applyType(a)
		b = sub.applyType(b)
	}
	return alphaEqualType(a, b)
}

func alphaEqualType(a, b spec.Type) bool {
	a, b = spec.Deref(a), spec.Deref(b)
	if a == nil || b == nil {
		return a == b
	}
	if spec.EqualType(a, b) {
		return true
	}
	if x, ok := a.(*spec.TLabeled); ok && x.Label.Kind == spec.LabelPublic {
		return alphaEqualType(x.Inner, b)
	}
	if y, ok := b.(*spec.TLabeled); ok && y.Label.Kind == spec.LabelPublic {
		return alphaEqualType(a, y.Inner)
	}
	// Handle alpha-equivalent TExists (e.g. different binder names), labeled wrappers,
	// and empty surface identity fields (TCodec/TPreserved DescID, TTicket ID/From/To).
	switch x := a.(type) {
	case *spec.TExists:
		y, ok := b.(*spec.TExists)
		if !ok || !x.Binder.Kind.Equal(y.Binder.Kind) {
			return false
		}
		sub := newSubstMap()
		sub.bind(y.Binder.Name, makeRigidStaticVal(x.Binder.Name, x.Binder.Kind))
		return alphaEqualType(x.Body, sub.applyType(y.Body))
	case *spec.TLabeled:
		if x.Label.Kind == spec.LabelPublic {
			return alphaEqualType(x.Inner, b)
		}
		if y, ok := b.(*spec.TLabeled); ok {
			return x.Label.Equal(y.Label) && alphaEqualType(x.Inner, y.Inner)
		}
		return false
	case *spec.TOption:
		y, ok := b.(*spec.TOption)
		return ok && alphaEqualType(x.Elem, y.Elem)
	case *spec.TResult:
		y, ok := b.(*spec.TResult)
		return ok && alphaEqualType(x.Ok, y.Ok) && alphaEqualType(x.Err, y.Err)
	case *spec.TTuple:
		y, ok := b.(*spec.TTuple)
		if !ok || len(x.Elems) != len(y.Elems) {
			return false
		}
		for i := range x.Elems {
			if !alphaEqualType(x.Elems[i], y.Elems[i]) {
				return false
			}
		}
		return true
	case *spec.TSeq:
		y, ok := b.(*spec.TSeq)
		return ok && alphaEqualType(x.Elem, y.Elem) && x.Low.Equal(y.Low) && x.High.Equal(y.High)
	case *spec.TCodec:
		y, ok := b.(*spec.TCodec)
		return ok && optStrMatch(x.DescID, y.DescID) &&
			alphaEqualType(x.Elem, y.Elem) &&
			alphaEqualType(x.Alphabet, y.Alphabet) &&
			x.Low.Equal(y.Low) && x.High.Equal(y.High)
	case *spec.TPreserved:
		y, ok := b.(*spec.TPreserved)
		return ok && optStrMatch(x.DescID, y.DescID) && alphaEqualType(x.Elem, y.Elem)
	case *spec.TTicket:
		y, ok := b.(*spec.TTicket)
		return ok && x.Mesh == y.Mesh &&
			optStrMatch(x.ID, y.ID) &&
			optStrMatch(x.From, y.From) &&
			optStrMatch(x.To, y.To) &&
			alphaEqualType(x.Payload, y.Payload)
	}
	return false
}

func optStrMatch(a, b string) bool {
	return a == "" || b == "" || a == b
}

func (r *rechecker) requireVerifiedProofInCtx(pid string, env *recheckEnv, witnessHint string, span spec.Span) {
	cert, ok := r.proofByID[pid]
	if !ok {
		r.proofsOK = false
		r.addDiag(spec.NewDiag(
			spec.ErrProof,
			span,
			"Recheck: referenced proof certificate %q is missing or failed verification",
			pid,
		))
		return
	}
	for _, prem := range cert.Premises {
		if prem.Tag == spec.ConTrue || evalConstConstraint(prem) {
			continue
		}
		if !env.factSet[prem.String()] {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				span,
				"Recheck: ProofCert %q relies on premise %q absent from current path context",
				pid, prem.String(),
			))
			return
		}
	}
	if witnessHint != "" && !constraintMentionsVar(cert.Goal, witnessHint) {
		if constraintHasAnyVar(cert.Goal) {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				span,
				"Recheck: ProofCert %q proves %q, which does not match target witness %q",
				pid, cert.Goal.String(), witnessHint,
			))
		}
	}
}

// B1: Verify that required confidentiality label `need` flows to `out`'s label (F4-FLOW).
// Unit and Never values carry no value-level payload; sinks enforce PC flow directly.
func (r *rechecker) requireLabelCovers(need spec.Label, out spec.Type, ctx string, span spec.Span) {
	if out == nil {
		return
	}
	outIn, outLbl := spec.UnwrapLabel(out)
	if p, ok := outIn.(*spec.TPrim); ok && (p.Kind == spec.PrimUnit || p.Kind == spec.PrimNever) {
		return
	}
	if !need.FlowsTo(outLbl) {
		r.addDiag(spec.NewDiag(
			spec.ErrFlow,
			span,
			"Recheck: %s widens label from %s to %s",
			ctx, need, outLbl,
		))
	}
}

// B2: Verify that `goal` is either a constant tautology or proven by a verified,
// in-context ProofCert in `pids` whose cert.Goal matches `goal` exactly.
func (r *rechecker) requireVerifiedProofForGoal(pids []string, goal spec.Constraint, env *recheckEnv, span spec.Span) {
	if goal.Tag == spec.ConTrue || evalConstConstraint(goal) {
		return
	}
	wantStr := goal.String()
	for _, pid := range pids {
		if pid == "" {
			continue
		}
		cert, ok := r.proofByID[pid]
		if !ok {
			continue
		}
		if !r.proofPremisesInCtx(cert, env) {
			continue
		}
		if constraintMatchesGoal(cert.Goal, wantStr) {
			return
		}
	}
	r.proofsOK = false
	r.addDiag(spec.NewDiag(
		spec.ErrProof,
		span,
		"Recheck: no verified ProofCert matches required constraint %q",
		wantStr,
	))
}

func (r *rechecker) proofPremisesInCtx(cert spec.ProofCert, env *recheckEnv) bool {
	for _, prem := range cert.Premises {
		if prem.Tag == spec.ConTrue || evalConstConstraint(prem) {
			continue
		}
		if !env.factSet[prem.String()] {
			return false
		}
	}
	return true
}

func constraintMatchesGoal(certGoal spec.Constraint, wantStr string) bool {
	if certGoal.String() == wantStr {
		return true
	}
	if certGoal.Tag == spec.ConAnd {
		for _, ch := range certGoal.Children {
			if constraintMatchesGoal(ch, wantStr) {
				return true
			}
		}
	}
	return false
}

func (r *rechecker) mergeRecheckBranches(dst, a, b *recheckEnv, span spec.Span) {
	dst.recordEff(a.observedEff)
	dst.recordEff(b.observedEff)
	if r.deps.Uses != nil {
		joinedExits, diags := r.deps.Uses.JoinExitMaps(a.exits, b.exits, span)
		r.addDiags(diags)
		dst.exits = joinedExits
	} else {
		dst.exits = a.exits.Clone()
		for k, bs := range b.exits {
			if as, ok := dst.exits[k]; ok {
				j, d := fallbackJoinExits(as, bs, span)
				r.addDiag(d)
				dst.exits[k] = j
			} else {
				dst.exits[k] = bs.Clone()
			}
		}
	}
	switch {
	case a.unreachable && b.unreachable:
		dst.unreachable = true
	case a.unreachable:
		dst.delta = b.delta
		dst.pc = b.pc
		dst.addUnshadowedFactsFrom(b)
	case b.unreachable:
		dst.delta = a.delta
		dst.pc = a.pc
		dst.addUnshadowedFactsFrom(a)
	default:
		sa := a.snapshotExitState()
		sb := b.snapshotExitState()
		var joined spec.ExitState
		var diag *spec.Diag
		if r.deps.Uses != nil {
			joined, diag = r.deps.Uses.JoinExits(sa, sb, span)
		} else {
			joined, diag = fallbackJoinExits(sa, sb, span)
		}
		r.addDiag(diag)
		dst.delta = joined.Live
		for _, f := range joined.Facts {
			if !factMentionsBound(f, a.boundHere) && !factMentionsBound(f, b.boundHere) {
				dst.addFact(f)
			}
		}
	}
}

func (r *rechecker) checkDischarged(live map[spec.OriginID]spec.ResourceEntry, allowed map[spec.OriginID]bool, span spec.Span) ([]spec.OriginID, []*spec.Diag) {
	if r.deps.Uses != nil {
		return r.deps.Uses.CheckDischarged(live, allowed, span)
	}
	keys := make([]spec.OriginID, 0, len(live))
	for k := range live {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var dropped []spec.OriginID
	var diags []*spec.Diag
	for _, o := range keys {
		e := live[o]
		if e.Consumed || allowed[o] {
			continue
		}
		if e.Discipline == spec.UseLinear {
			diags = append(diags, spec.NewDiag(spec.ErrUse, span, "Recheck: undischarged linear origin %q (%s)", e.Binding, o))
		} else if e.Discipline == spec.UseAffine {
			dropped = append(dropped, o)
		}
	}
	return dropped, diags
}

// recheckBoundLeq verifies a <= b strictly without inference via syntactic equality,
// constant/non-negative NatExpr identity, or deps.Bounds.Prove against env.facts (G2).
func (r *rechecker) recheckBoundLeq(a, b spec.NatExpr, env *recheckEnv, span spec.Span) bool {
	if a.Equal(b) {
		return true
	}
	if evalConstConstraint(spec.CLeq(a, b)) {
		return true
	}
	diff := b.Sub(a)
	if (diff.Const == nil || diff.Const.Sign() >= 0) && allNatTermsNonNeg(diff) {
		return true
	}
	if env != nil && r.deps.Bounds != nil {
		if _, ok, _ := r.deps.Bounds.Prove(env.facts, spec.CLeq(a, b), r.prof, span); ok {
			return true
		}
	}
	return false
}

func allNatTermsNonNeg(n spec.NatExpr) bool {
	for _, t := range n.Terms {
		if t.Coeff == nil || t.Coeff.Sign() < 0 {
			return false
		}
	}
	return true
}

// recheckSafeSubtype checks From <= To strictly without inference or unification (G2).
func (r *rechecker) recheckSafeSubtype(from, to spec.Type, env *recheckEnv, span spec.Span) *spec.Diag {
	if from == nil || to == nil {
		return nil
	}
	fIn, fLbl := spec.UnwrapLabel(from)
	tIn, tLbl := spec.UnwrapLabel(to)
	if !fLbl.FlowsTo(tLbl) {
		return spec.NewDiag(spec.ErrFlow, span, "Recheck: illegal IRCoerce widens label from %s to %s", fLbl, tLbl)
	}
	if alphaEqualType(fIn, tIn) {
		return nil
	}
	if fp, ok := fIn.(*spec.TPrim); ok && fp.Kind == spec.PrimNever {
		return nil
	}
	if fp, ok := fIn.(*spec.TPrim); ok {
		if tp, ok2 := tIn.(*spec.TPrim); ok2 {
			if fp.Kind == spec.PrimGlyph && tp.Kind == spec.PrimGlyph && fp.Alphabet <= tp.Alphabet {
				return nil
			}
			if fp.Kind == spec.PrimGlyph && tp.Kind == spec.PrimToken {
				return nil
			}
		}
	}
	if fq, ok := fIn.(*spec.TQuantity); ok {
		if fin, okF := tIn.(*spec.TFin); okF {
			if !fq.Dim.IsOne() {
				return spec.NewDiag(spec.ErrUnit, span, "Recheck: illegal coercion from %s to %s", from, to)
			}
			if !r.recheckBoundLeq(fq.High.Add(spec.NatConst(1)), fin.N, env, span) {
				return spec.NewDiag(spec.ErrBound, span, "Recheck: Fin bound violation in IRCoerce %s -> %s", from, to)
			}
			return nil
		}
		if tq, ok2 := tIn.(*spec.TQuantity); ok2 {
			if !fq.Dim.Equal(tq.Dim) {
				return spec.NewDiag(spec.ErrUnit, span, "Recheck: dimension mismatch in IRCoerce %s -> %s", from, to)
			}
			if !r.recheckBoundLeq(tq.Low, fq.Low, env, span) {
				return spec.NewDiag(spec.ErrBound, span, "Recheck: lower bound narrowed in IRCoerce %s -> %s", from, to)
			}
			if !r.recheckBoundLeq(fq.High, tq.High, env, span) {
				return spec.NewDiag(spec.ErrBound, span, "Recheck: upper bound narrowed in IRCoerce %s -> %s", from, to)
			}
			return nil
		}
	}
	if fs, ok := fIn.(*spec.TSeq); ok {
		if ts, ok2 := tIn.(*spec.TSeq); ok2 {
			if d := r.recheckSafeSubtype(fs.Elem, ts.Elem, env, span); d != nil {
				return d
			}
			if !r.recheckBoundLeq(ts.Low, fs.Low, env, span) {
				return spec.NewDiag(spec.ErrBound, span, "Recheck: Seq lower bound narrowed in IRCoerce %s -> %s", from, to)
			}
			if !r.recheckBoundLeq(fs.High, ts.High, env, span) {
				return spec.NewDiag(spec.ErrBound, span, "Recheck: Seq upper bound narrowed in IRCoerce %s -> %s", from, to)
			}
			return nil
		}
	}
	if fb, ok := fIn.(*spec.TBytes); ok {
		if tb, ok2 := tIn.(*spec.TBytes); ok2 && fb.Kind == tb.Kind {
			if !r.recheckBoundLeq(tb.Low, fb.Low, env, span) {
				return spec.NewDiag(spec.ErrBound, span, "Recheck: Bytes lower bound narrowed in IRCoerce %s -> %s", from, to)
			}
			if !r.recheckBoundLeq(fb.High, tb.High, env, span) {
				return spec.NewDiag(spec.ErrBound, span, "Recheck: Bytes upper bound narrowed in IRCoerce %s -> %s", from, to)
			}
			return nil
		}
	}
	if ft, ok := fIn.(*spec.TTuple); ok {
		if tt, ok2 := tIn.(*spec.TTuple); ok2 && len(ft.Elems) == len(tt.Elems) {
			for i := range ft.Elems {
				if d := r.recheckSafeSubtype(ft.Elems[i], tt.Elems[i], env, span); d != nil {
					return d
				}
			}
			return nil
		}
	}
	if fo, ok := fIn.(*spec.TOption); ok {
		if to2, ok2 := tIn.(*spec.TOption); ok2 {
			return r.recheckSafeSubtype(fo.Elem, to2.Elem, env, span)
		}
	}
	if fr, ok := fIn.(*spec.TResult); ok {
		if tr, ok2 := tIn.(*spec.TResult); ok2 {
			if d := r.recheckSafeSubtype(fr.Ok, tr.Ok, env, span); d != nil {
				return d
			}
			return r.recheckSafeSubtype(fr.Err, tr.Err, env, span)
		}
	}
	return spec.NewDiag(spec.ErrType, span, "Recheck: illegal IRCoerce from %s to %s", from, to)
}

func (r *rechecker) recheckScopeSmuggle(ir spec.ExprIR, scopeID spec.ScopeID) {
	if ir == nil || scopeID == "" {
		return
	}
	checkVal := func(v spec.ExprIR) {
		if pk, ok := v.(*spec.IRPack); ok {
			if pk.Witness.Kind.Tag == spec.KindScope && pk.Witness.Scope == scopeID {
				r.addDiag(spec.NewDiag(spec.ErrScope, pk.Span, "Recheck: IRPack smuggles live scope %s", scopeID))
			}
		}
		if cl, ok := v.(*spec.IRClosure); ok {
			for _, cp := range cl.Captures {
				if sc, has := typeScopeID(cp.Type); has && sc == scopeID {
					r.addDiag(spec.NewDiag(spec.ErrScope, cl.Span, "Recheck: closure captures %s resource %q escaping scope %s", cp.Type, cp.Name, scopeID))
				}
			}
		}
	}
	checkVal(ir)
	switch e := ir.(type) {
	case *spec.IRReturn:
		checkVal(e.Value)
		r.recheckScopeSmuggle(e.Value, scopeID)
	case *spec.IRLet:
		r.recheckScopeSmuggle(e.Body, scopeID)
	case *spec.IRSeq:
		if len(e.Steps) > 0 {
			for _, st := range e.Steps {
				if ret, ok := st.(*spec.IRReturn); ok {
					checkVal(ret.Value)
				}
			}
			r.recheckScopeSmuggle(e.Steps[len(e.Steps)-1], scopeID)
		}
	}
}

// canonicalPrimTableOp maps IRPrim.Op to its required entry in prof.Primitives,
// or "" for core control/operator primitives that are not table entries.
func canonicalPrimTableOp(op string) string {
	switch op {
	case "+", "-", "*", "/", "mod", "percent_of", "==", "!=", "<", "<=", ">", ">=",
		"and", "or", "not", "prefer", "try", "neg", "expect", "previous",
		"ruling_grant", "ruling_deny", "ruling_defer", "ruling_escalate", "neq_tokens":
		return ""
	case "play":
		return "play_cue"
	case "checked_percent_of":
		return "checked_percent"
	case "derive_packed1":
		return "encode"
	case "payload_pcm", "source_pcm", "windowed_search", "verify_receipt":
		return "inspect"
	default:
		return op
	}
}

func irVarName(ir spec.ExprIR) string {
	switch e := ir.(type) {
	case *spec.IRVar:
		return e.Name
	case *spec.IRCopy:
		return e.Name
	case *spec.IRMove:
		return e.Name
	}
	return ""
}

func constraintMentionsVar(con spec.Constraint, name string) bool {
	if natMentions(con.Left, name) || natMentions(con.Right, name) {
		return true
	}
	for _, ch := range con.Children {
		if constraintMentionsVar(ch, name) {
			return true
		}
	}
	return false
}

func constraintHasAnyVar(con spec.Constraint) bool {
	if len(con.Left.Terms) > 0 || len(con.Right.Terms) > 0 {
		return true
	}
	for _, ch := range con.Children {
		if constraintHasAnyVar(ch) {
			return true
		}
	}
	return false
}

func extractIRCondFacts(cond spec.ExprIR) (tFacts, fFacts []spec.Constraint) {
	p, ok := cond.(*spec.IRPrim)
	if !ok {
		return nil, nil
	}
	if p.Op == "not" && len(p.Args) == 1 {
		t, f := extractIRCondFacts(p.Args[0])
		return f, t
	}
	if p.Op == "and" && len(p.Args) == 2 {
		lt, _ := extractIRCondFacts(p.Args[0])
		rt, _ := extractIRCondFacts(p.Args[1])
		return append(lt, rt...), nil
	}
	if p.Op == "or" && len(p.Args) == 2 {
		_, lf := extractIRCondFacts(p.Args[0])
		_, rf := extractIRCondFacts(p.Args[1])
		return nil, append(lf, rf...)
	}
	if len(p.Args) != 2 {
		return nil, nil
	}
	ln, lok := irToNat(p.Args[0])
	rn, rok := irToNat(p.Args[1])
	if !lok || !rok {
		return nil, nil
	}
	switch p.Op {
	case "==":
		return []spec.Constraint{spec.CEq(ln, rn)}, []spec.Constraint{spec.CNeq(ln, rn)}
	case "!=":
		return []spec.Constraint{spec.CNeq(ln, rn)}, []spec.Constraint{spec.CEq(ln, rn)}
	case "<":
		return []spec.Constraint{spec.CLt(ln, rn)}, []spec.Constraint{spec.CGeq(ln, rn)}
	case "<=":
		return []spec.Constraint{spec.CLeq(ln, rn)}, []spec.Constraint{spec.CLt(rn, ln)}
	case ">":
		return []spec.Constraint{spec.CLt(rn, ln)}, []spec.Constraint{spec.CLeq(ln, rn)}
	case ">=":
		return []spec.Constraint{spec.CGeq(ln, rn)}, []spec.Constraint{spec.CLt(ln, rn)}
	}
	return nil, nil
}

func irToNat(ir spec.ExprIR) (spec.NatExpr, bool) {
	switch e := ir.(type) {
	case *spec.IRConst:
		if e.Kind == spec.ConstInt {
			return spec.NatConst(e.Uint), true
		}
	case *spec.IRVar:
		return spec.NatVar("val#" + e.Name), true
	case *spec.IRCopy:
		return spec.NatVar("val#" + e.Name), true
	case *spec.IRPrim:
		if e.Op == "len" && len(e.Args) == 1 {
			if nm := irVarName(e.Args[0]); nm != "" {
				return spec.NatVar("len#" + nm), true
			}
		}
		if len(e.Args) == 2 && (e.Op == "+" || e.Op == "-" || e.Op == "*") {
			l, lok := irToNat(e.Args[0])
			r, rok := irToNat(e.Args[1])
			if lok && rok {
				switch e.Op {
				case "+":
					return l.Add(r), true
				case "-":
					return l.Sub(r), true
				case "*":
					return l.MulAffine(r)
				}
			}
		}
	}
	return spec.NatConst(0), false
}

func natConstInRange(v uint64, lo, hi spec.NatExpr) bool {
	vb := new(big.Int).SetUint64(v)
	if l, ok := lo.IsConst(); ok && vb.Cmp(l) < 0 {
		return false
	}
	if h, ok := hi.IsConst(); ok && vb.Cmp(h) > 0 {
		return false
	}
	return true
}
