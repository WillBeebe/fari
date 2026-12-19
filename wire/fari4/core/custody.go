package core

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// isGoCustodyBannedBuiltin lists legacy or side-effecting builtins that are
// categorically forbidden inside TargetGoCustody (in addition to their absence
// from GoCustodyPrimitiveWorkTable).
func isGoCustodyBannedBuiltin(name string) bool {
	switch name {
	case "play", "play_cue", "publish",
		"open_writer", "append_writer", "finish_writer",
		"submit", "await", "all", "any",
		"say", "teach", "refer", "echo", "which", "clarify", "part", "end", "cancel",
		"encode", "decode", "decode_preserved", "reemit", "derive_packed1",
		"payload_pcm", "source_pcm",
		"release", "inspect",
		"propose", "commit", "remember", "recalled", "preview",
		"same_tokens", "same_receipt", "same_source", "verify_receipt",
		"tally", "count", "quorum", "majority", "unanimity", "veto",
		"plan_hedge", "compose_patch", "alloc", "free", "mount",
		"windowed_search", "line", "parse_line", "parse":
		return true
	}
	return false
}

// isGoCustodyForbiddenBuiltinType lists non-custody capability/stream/audio/codec
// built-in types that cannot appear in go_custody modules.
func isGoCustodyForbiddenBuiltinType(name string) bool {
	switch name {
	case "SendPermit", "Writer", "Owner", "Start", "Proposal", "Head", "Reservation",
		"Ref", "Answer", "Tail", "Endpoint", "Actor", "Ticket", "Round", "Reply", "Tally",
		"Snapshot", "Patch", "Event",
		"SourceScore", "Performance", "PayloadScore", "Mix", "PCM",
		"Codec", "Preserved", "DecodedEvent", "SimulatedReceipt":
		return true
	}
	return false
}

func custodyModulusConstraints(bits spec.NatExpr) []spec.Constraint {
	return []spec.Constraint{
		spec.CMod(bits, 2, 0),
		spec.CLeq(spec.NatConst(spec.CustodyMinModulusBits), bits),
		spec.CLeq(bits, spec.NatConst(spec.CustodyMaxModulusBits)),
	}
}

func custodyThresholdConstraints(bits, thresh, total spec.NatExpr) []spec.Constraint {
	out := custodyModulusConstraints(bits)
	out = append(out,
		spec.CLeq(spec.NatConst(spec.CustodyMinAuthorities), thresh),
		spec.CLeq(thresh, total),
		spec.CLeq(total, spec.NatConst(spec.CustodyMaxAuthorities)),
	)
	return out
}

func custodyNominalOrUnit(name string, scope spec.ScopeID) spec.Type {
	if nom, ok := spec.CustodyNominalType(name, scope); ok {
		return nom
	}
	return &spec.TPrim{Kind: spec.PrimUnit}
}

// checkCustodyBuiltinCall type-checks and elaborates a reserved go_custody
// primitive operation with strict nominal role separation, scope equality,
// permit checks, IFC propagation, and compile-time parity/bound proofs.
func (c *checker) checkCustodyBuiltinCall(name string, e *spec.CallExpr, ctx *checkCtx, _ spec.Type) (spec.ExprIR, spec.Type) {
	opSpec, ok := spec.LookupCustodyOp(name)
	if !ok {
		c.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "unknown custody operation %q", name))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{Op: name, Type: u, Span: e.Span}, u
	}

	// Charge bounded orchestration cost from the closed go_custody work table;
	// record provider quota bucket separately (never claims constant keygen runtime).
	c.chargePrimCost(ctx, name, 0, e.Span)
	if opSpec.ProviderQuota != "" && opSpec.ProviderQuota != "none" {
		key := "custody_provider_quota:" + name
		c.explainCosts[key] = opSpec.ProviderQuota
	}

	// Evaluate arguments left-to-right (holding temporary linear origins across args).
	argIRs, argTys := c.evalCallArgs(e.Args, ctx)
	combinedLbl := ctx.pc
	for _, at := range argTys {
		_, l := spec.UnwrapLabel(at)
		combinedLbl = combinedLbl.Meet(l)
	}

	checkArity := func(want int) bool {
		if len(argIRs) != want {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "custody op %s expects %d argument(s), got %d", name, want, len(argIRs)))
			return false
		}
		return true
	}

	expectCustody := func(idx int, wantName string) (spec.ScopeID, bool) {
		if idx >= len(argTys) {
			return "", false
		}
		ty := c.resolveType(argTys[idx], ctx.k)
		cs, sc, okC := spec.LookupCustodyNominal(ty)
		if !okC || cs.Name != wantName {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Args[idx].ExprSpan(), "custody op %s arg %d requires %s, got %s", name, idx, wantName, ty))
			return "", false
		}
		return sc, true
	}

	expectPermit := func(idx int, wantKind string) (*spec.TPermit, spec.Label, bool) {
		if idx >= len(argTys) {
			return nil, spec.PublicLabel(), false
		}
		ty := c.resolveType(argTys[idx], ctx.k)
		in, lbl := spec.UnwrapLabel(ty)
		pm, okP := in.(*spec.TPermit)
		if !okP || pm.Kind != wantKind {
			c.addDiag(spec.NewDiag(spec.ErrAuth, e.Args[idx].ExprSpan(), "custody op %s requires %s, got %s", name, wantKind, ty))
			return nil, lbl, false
		}
		if pm.Scope == "" {
			c.addDiag(spec.NewDiag(spec.ErrScope, e.Args[idx].ExprSpan(), "custody op %s requires scoped %s<S>", name, wantKind))
			return nil, lbl, false
		}
		return pm, lbl, true
	}

	matchScope := func(want, got spec.ScopeID, role string, sp spec.Span) spec.ScopeID {
		if want == "" {
			return got
		}
		if got == "" {
			return want
		}
		if d := c.unifyScope(want, got, sp); d != nil {
			c.addDiag(spec.NewDiag(spec.ErrScope, sp, "custody op %s %s scope %s does not match %s", name, role, got, want))
		}
		return want
	}

	expectUInt := func(idx int, role string) {
		if idx >= len(argTys) {
			return
		}
		in := unwrapNoLabel(c.resolveType(argTys[idx], ctx.k))
		q, okQ := in.(*spec.TQuantity)
		if !okQ || !q.Dim.IsOne() {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Args[idx].ExprSpan(), "custody op %s %s requires dimensionless UInt/Range, got %s", name, role, argTys[idx]))
		}
	}

	failTy := custodyNominalOrUnit("CleanFailure", "")
	receiptTy := custodyNominalOrUnit("CleanReceipt", "")
	paramsTy := custodyNominalOrUnit("CustodyParams", "")

	switch name {
	case "checkStaticParams":
		checkArity(0)
		var targs []spec.StaticVal
		var pids []string
		if len(e.TypeArgs) != 3 {
			c.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "checkStaticParams requires 3 static Nat arguments ::<Bits, T, N>, got %d", len(e.TypeArgs)))
		} else {
			bVal, okB := c.resolveStaticArg(e.TypeArgs[0], spec.Kind{Tag: spec.KindNat}, ctx.k, 0)
			tVal, okT := c.resolveStaticArg(e.TypeArgs[1], spec.Kind{Tag: spec.KindNat}, ctx.k, 0)
			nVal, okN := c.resolveStaticArg(e.TypeArgs[2], spec.Kind{Tag: spec.KindNat}, ctx.k, 0)
			targs = []spec.StaticVal{bVal, tVal, nVal}
			if okB && okT && okN {
				for _, goal := range custodyThresholdConstraints(bVal.Nat, tVal.Nat, nVal.Nat) {
					pid, okP, diag := c.proveConstraint(ctx.facts, goal, e.Span)
					if !okP {
						c.addDiag(diag)
					} else {
						pids = append(pids, pid)
					}
				}
			}
		}
		resTy := spec.WrapLabel(paramsTy, combinedLbl)
		return &spec.IRPrim{Op: name, TypeArgs: targs, Args: argIRs, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "checkStaticModulus":
		checkArity(0)
		var targs []spec.StaticVal
		var pids []string
		if len(e.TypeArgs) != 1 {
			c.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "checkStaticModulus requires 1 static Nat argument ::<Bits>, got %d", len(e.TypeArgs)))
		} else {
			bVal, okB := c.resolveStaticArg(e.TypeArgs[0], spec.Kind{Tag: spec.KindNat}, ctx.k, 0)
			targs = []spec.StaticVal{bVal}
			if okB {
				for _, goal := range custodyModulusConstraints(bVal.Nat) {
					pid, okP, diag := c.proveConstraint(ctx.facts, goal, e.Span)
					if !okP {
						c.addDiag(diag)
					} else {
						pids = append(pids, pid)
					}
				}
			}
		}
		resTy := spec.WrapLabel(paramsTy, combinedLbl)
		return &spec.IRPrim{Op: name, TypeArgs: targs, Args: argIRs, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "refineParams":
		if checkArity(3) {
			expectUInt(0, "modulus bits")
			expectUInt(1, "threshold t")
			expectUInt(2, "total authorities n")
		}
		resTy := spec.WrapLabel(&spec.TResult{Ok: paramsTy, Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "refineModulus":
		if checkArity(1) {
			expectUInt(0, "modulus bits")
		}
		resTy := spec.WrapLabel(&spec.TResult{Ok: paramsTy, Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "beginSetup":
		var sc spec.ScopeID
		if checkArity(2) {
			expectCustody(0, "CustodyParams")
			if pm, _, okP := expectPermit(1, "CommitPermit"); okP {
				sc = pm.Scope
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("DealerSecret", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "finishSetup":
		var sc spec.ScopeID
		if checkArity(2) {
			if dsc, okD := expectCustody(0, "DealerSecret"); okD {
				sc = dsc
			}
			if pm, _, okP := expectPermit(1, "CommitPermit"); okP {
				sc = matchScope(sc, pm.Scope, "CommitPermit", e.Span)
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("PublicBundle", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "abortSetup":
		var sc spec.ScopeID
		if checkArity(1) {
			if dsc, okD := expectCustody(0, "DealerSecret"); okD {
				sc = dsc
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(receiptTy, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "contribute":
		var sc spec.ScopeID
		if checkArity(3) {
			if lsc, okL := expectCustody(0, "ShareLease"); okL {
				sc = lsc
			}
			if ssc, okS := expectCustody(1, "CustodySnapshot"); okS {
				sc = matchScope(sc, ssc, "CustodySnapshot", e.Span)
			}
			if pm, _, okP := expectPermit(2, "CommitPermit"); okP {
				sc = matchScope(sc, pm.Scope, "CommitPermit", e.Span)
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(custodyNominalOrUnit("NextLeaseOrClosed", sc), combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "closeLease":
		var sc spec.ScopeID
		if checkArity(1) {
			if lsc, okL := expectCustody(0, "ShareLease"); okL {
				sc = lsc
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(receiptTy, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "closeNextLease":
		var sc spec.ScopeID
		if checkArity(1) {
			if nsc, okN := expectCustody(0, "NextLeaseOrClosed"); okN {
				sc = nsc
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(receiptTy, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "verifyCiphertext":
		var sc spec.ScopeID
		if checkArity(2) {
			if csc, okC := expectCustody(0, "Ciphertext"); okC {
				sc = csc
			}
			if bsc, okB := expectCustody(1, "PublicBundle"); okB {
				sc = matchScope(sc, bsc, "PublicBundle", e.Span)
			}
		}
		eff := spec.Effect{Kind: spec.EffRead, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("Ciphertext", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "verifyShareProof":
		var sc spec.ScopeID
		if checkArity(3) {
			if psc, okP := expectCustody(0, "ShareProof"); okP {
				sc = psc
			}
			if ssc, okS := expectCustody(1, "CustodySnapshot"); okS {
				sc = matchScope(sc, ssc, "CustodySnapshot", e.Span)
			}
			if bsc, okB := expectCustody(2, "PublicBundle"); okB {
				sc = matchScope(sc, bsc, "PublicBundle", e.Span)
			}
		}
		eff := spec.Effect{Kind: spec.EffRead, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("ShareProof", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "combineTally":
		var sc spec.ScopeID
		if checkArity(3) {
			if ssc, okS := expectCustody(0, "CustodySnapshot"); okS {
				sc = ssc
			}
			if bsc, okB := expectCustody(1, "PublicBundle"); okB {
				sc = matchScope(sc, bsc, "PublicBundle", e.Span)
			}
			if pm, _, okP := expectPermit(2, "CommitPermit"); okP {
				sc = matchScope(sc, pm.Scope, "CommitPermit", e.Span)
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("PlaintextTally", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "beginTallyKey":
		var sc spec.ScopeID
		if checkArity(2) {
			expectCustody(0, "CustodyParams")
			if pm, _, okP := expectPermit(1, "CommitPermit"); okP {
				sc = pm.Scope
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("TallyKeyLease", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "decryptTally":
		var sc spec.ScopeID
		if checkArity(3) {
			if ksc, okK := expectCustody(0, "TallyKeyLease"); okK {
				sc = ksc
			}
			if ssc, okS := expectCustody(1, "CustodySnapshot"); okS {
				sc = matchScope(sc, ssc, "CustodySnapshot", e.Span)
			}
			if pm, _, okP := expectPermit(2, "CommitPermit"); okP {
				sc = matchScope(sc, pm.Scope, "CommitPermit", e.Span)
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("PlaintextTally", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "abortTallyKey":
		var sc spec.ScopeID
		if checkArity(1) {
			if ksc, okK := expectCustody(0, "TallyKeyLease"); okK {
				sc = ksc
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(receiptTy, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "verifyTally":
		var sc spec.ScopeID
		if checkArity(2) {
			if psc, okP := expectCustody(0, "PlaintextTally"); okP {
				sc = psc
			}
			if bsc, okB := expectCustody(1, "PublicBundle"); okB {
				sc = matchScope(sc, bsc, "PublicBundle", e.Span)
			}
		}
		eff := spec.Effect{Kind: spec.EffRead, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: custodyNominalOrUnit("VerifiedTally", sc), Err: failTy}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "releaseTally":
		// Designated verified public projection ONLY: requires VerifiedTally<S> and
		// matching ReleasePermit<S[, Audience]>. Enforces PC, permit, AND VerifiedTally
		// IFC flow to pm.Audience and records a latent sink on ctx.control.
		var sc spec.ScopeID
		sinkAud := spec.PublicLabel()
		if checkArity(2) {
			_, vtLbl := spec.UnwrapLabel(argTys[0])
			if vsc, okV := expectCustody(0, "VerifiedTally"); okV {
				sc = vsc
			}
			if pm, pmLbl, okP := expectPermit(1, "ReleasePermit"); okP {
				sc = matchScope(sc, pm.Scope, "ReleasePermit", e.Span)
				sinkAud = pm.Audience
				if d := c.checkFlow(vtLbl.Meet(pmLbl), ctx.pc, pm.Audience, e.Span, "releaseTally"); d != nil {
					c.addDiag(d)
				}
			}
		}
		if ctx.control.HasLatentSink {
			ctx.control.RequiredSink = unionSinkLabels(ctx.control.RequiredSink, sinkAud)
		} else {
			ctx.control.HasLatentSink = true
			ctx.control.RequiredSink = sinkAud
		}
		eff := spec.Effect{Kind: spec.EffRelease, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(custodyNominalOrUnit("PublishedTally", sc), sinkAud)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy
	}

	c.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "unhandled custody operation %q", name))
	u := &spec.TPrim{Kind: spec.PrimUnit}
	return &spec.IRPrim{Op: name, Args: argIRs, Type: u, Span: e.Span}, u
}

// containsCustodySecretWith reports whether t is or contains a private custody secret,
// expanding nominal records, choices, and opaque/alias definitions.
func containsCustodySecretWith(t spec.Type, expand func(*spec.TNominal) []spec.Type) bool {
	return containsCustodySecretVisited(t, expand, map[string]bool{})
}

func containsCustodySecretVisited(t spec.Type, expand func(*spec.TNominal) []spec.Type, visited map[string]bool) bool {
	t = spec.Deref(t)
	if t == nil {
		return false
	}
	if spec.IsCustodySecretType(t) {
		return true
	}
	switch x := t.(type) {
	case *spec.TLabeled:
		return containsCustodySecretVisited(x.Inner, expand, visited)
	case *spec.TSeq:
		return containsCustodySecretVisited(x.Elem, expand, visited)
	case *spec.TTuple:
		for _, e := range x.Elems {
			if containsCustodySecretVisited(e, expand, visited) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		for _, f := range x.Fields {
			if containsCustodySecretVisited(f.Type, expand, visited) {
				return true
			}
		}
		return false
	case *spec.TOption:
		return containsCustodySecretVisited(x.Elem, expand, visited)
	case *spec.TResult:
		return containsCustodySecretVisited(x.Ok, expand, visited) || containsCustodySecretVisited(x.Err, expand, visited)
	case *spec.TNominal:
		for _, a := range x.Args {
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				if containsCustodySecretVisited(a.Type, expand, visited) {
					return true
				}
			case spec.KindRow:
				if a.Row != nil && containsCustodySecretVisited(a.Row, expand, visited) {
					return true
				}
			}
		}
		if expand != nil {
			visitKey := x.ID.String() + "|" + x.String()
			if visited[visitKey] {
				return false
			}
			visited[visitKey] = true
			defer delete(visited, visitKey)
			for _, subTy := range expand(x) {
				if containsCustodySecretVisited(subTy, expand, visited) {
					return true
				}
			}
		}
		return false
	case *spec.TFn:
		for _, p := range x.Params {
			if containsCustodySecretVisited(p, expand, visited) {
				return true
			}
		}
		return containsCustodySecretVisited(x.Ret, expand, visited)
	case *spec.TExists:
		for _, w := range x.Where {
			if containsCustodySecretVisited(w.TypeArg, expand, visited) {
				return true
			}
		}
		return containsCustodySecretVisited(x.Body, expand, visited)
	case *spec.TIndex:
		return containsCustodySecretVisited(x.Key, expand, visited) || containsCustodySecretVisited(x.Value, expand, visited)
	case *spec.TSet:
		return containsCustodySecretVisited(x.Key, expand, visited)
	case *spec.TTree:
		return containsCustodySecretVisited(x.Elem, expand, visited)
	case *spec.TTicket:
		return containsCustodySecretVisited(x.Payload, expand, visited)
	case *spec.TRound:
		return containsCustodySecretVisited(x.Payload, expand, visited)
	case *spec.TReply:
		return containsCustodySecretVisited(x.Payload, expand, visited)
	case *spec.TSnapshot:
		return containsCustodySecretVisited(x.Elem, expand, visited)
	case *spec.TPatch:
		return containsCustodySecretVisited(x.Elem, expand, visited)
	case *spec.TEvent:
		return containsCustodySecretVisited(x.Elem, expand, visited)
	case *spec.TCodec:
		return containsCustodySecretVisited(x.Elem, expand, visited) || containsCustodySecretVisited(x.Alphabet, expand, visited)
	case *spec.TPreserved:
		return containsCustodySecretVisited(x.Elem, expand, visited)
	default:
		return false
	}
}

// containsCustodySecret reports whether t is or contains a private custody secret,
// expanding nominal records, choices, and opaque/alias definitions.
func (c *checker) containsCustodySecret(t spec.Type) bool {
	return containsCustodySecretWith(t, func(x *spec.TNominal) []spec.Type {
		var out []spec.Type
		if def, ok := c.recordDefs[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, f := range def.Fields {
				out = append(out, sub.applyType(f.Type))
			}
		}
		if def, ok := c.choiceDefs[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, v := range def.Variants {
				for _, f := range v.Fields {
					out = append(out, sub.applyType(f.Type))
				}
			}
		}
		if def, ok := c.typeDefs[x.ID.Name]; ok && def.ID == x.ID && def.Body != nil {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			out = append(out, sub.applyType(def.Body))
		}
		return out
	})
}

// recheckCustodyPrim independently re-derives every go_custody primitive contract
// from trusted definitions in spec/custody.go without trusting IR annotations.
func (r *rechecker) recheckCustodyPrim(e *spec.IRPrim, argTys []spec.Type, env *recheckEnv) {
	if r.prof.Target != spec.TargetGoCustody {
		r.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "Recheck: custody primitive %q requires go_custody target (got %s)", e.Op, r.prof.Target))
		return
	}
	opSpec, ok := spec.LookupCustodyOp(e.Op)
	if !ok {
		r.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "Recheck: unknown custody primitive %q", e.Op))
		return
	}
	if len(argTys) != opSpec.ArgCount {
		r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: custody op %q expects %d arg(s), got %d", e.Op, opSpec.ArgCount, len(argTys)))
		return
	}
	if len(e.TypeArgs) != opSpec.StaticArity {
		r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: custody op %q expects %d static arg(s), got %d", e.Op, opSpec.StaticArity, len(e.TypeArgs)))
		return
	}

	outIn := unwrapNoLabel(e.Type)

	needCustodyArg := func(idx int, wantName string) (spec.ScopeID, bool) {
		cs, sc, okC := spec.LookupCustodyNominal(argTys[idx])
		if !okC || cs.Name != wantName {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: custody op %q arg %d requires %s, got %s", e.Op, idx, wantName, argTys[idx]))
			return "", false
		}
		return sc, true
	}

	needPermitArg := func(idx int, wantKind string) (*spec.TPermit, spec.Label, bool) {
		in, lbl := spec.UnwrapLabel(argTys[idx])
		pm, okP := in.(*spec.TPermit)
		if !okP || pm.Kind != wantKind {
			r.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "Recheck: custody op %q arg %d requires %s, got %s", e.Op, idx, wantKind, argTys[idx]))
			return nil, lbl, false
		}
		if pm.Scope == "" {
			r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: custody op %q requires scoped %s<S>", e.Op, wantKind))
			return nil, lbl, false
		}
		return pm, lbl, true
	}

	needSameScope := func(a, b spec.ScopeID, role string) spec.ScopeID {
		if a == "" {
			return b
		}
		if b == "" {
			return a
		}
		if a != b {
			r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: custody op %q %s scope mismatch: %s vs %s", e.Op, role, b, a))
		}
		return a
	}

	needScopedEff := func(k spec.EffectKind, sc spec.ScopeID) {
		if sc == "" {
			r.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Recheck: custody op %q missing scope for effect %s", e.Op, k))
			return
		}
		want := spec.Effect{Kind: k, Index: string(sc)}
		if !e.Effects.Contains(want) {
			r.addDiag(spec.NewDiag(spec.ErrEffect, e.Span, "Recheck: custody op %q must declare effect %s", e.Op, want))
		}
	}

	needUIntArg := func(idx int) {
		q, okQ := unwrapNoLabel(argTys[idx]).(*spec.TQuantity)
		if !okQ || !q.Dim.IsOne() {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: custody op %q arg %d must be dimensionless Quantity, got %s", e.Op, idx, argTys[idx]))
		}
	}

	needOutType := func(want spec.Type) {
		if !r.equalTypeInEnv(outIn, want, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: custody op %q output %s != expected %s", e.Op, outIn, want))
		}
	}

	failTy := custodyNominalOrUnit("CleanFailure", "")
	receiptTy := custodyNominalOrUnit("CleanReceipt", "")
	paramsTy := custodyNominalOrUnit("CustodyParams", "")

	switch e.Op {
	case "checkStaticParams":
		for i := 0; i < 3; i++ {
			if e.TypeArgs[i].Kind.Tag != spec.KindNat {
				r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: checkStaticParams static arg %d must have kind Nat, got %s", i, e.TypeArgs[i].Kind))
				return
			}
		}
		for _, goal := range custodyThresholdConstraints(e.TypeArgs[0].Nat, e.TypeArgs[1].Nat, e.TypeArgs[2].Nat) {
			r.requireVerifiedProofForGoal(e.ProofIDs, goal, env, e.Span)
		}
		needOutType(paramsTy)

	case "checkStaticModulus":
		if e.TypeArgs[0].Kind.Tag != spec.KindNat {
			r.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "Recheck: checkStaticModulus static arg 0 must have kind Nat, got %s", e.TypeArgs[0].Kind))
			return
		}
		for _, goal := range custodyModulusConstraints(e.TypeArgs[0].Nat) {
			r.requireVerifiedProofForGoal(e.ProofIDs, goal, env, e.Span)
		}
		needOutType(paramsTy)

	case "refineParams":
		needUIntArg(0)
		needUIntArg(1)
		needUIntArg(2)
		needOutType(&spec.TResult{Ok: paramsTy, Err: failTy})

	case "refineModulus":
		needUIntArg(0)
		needOutType(&spec.TResult{Ok: paramsTy, Err: failTy})

	case "beginSetup":
		needCustodyArg(0, "CustodyParams")
		pm, _, okP := needPermitArg(1, "CommitPermit")
		if !okP {
			return
		}
		needScopedEff(spec.EffCommit, pm.Scope)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("DealerSecret", pm.Scope), Err: failTy})

	case "finishSetup":
		sc, okD := needCustodyArg(0, "DealerSecret")
		pm, _, okP := needPermitArg(1, "CommitPermit")
		if !okD || !okP {
			return
		}
		sc = needSameScope(sc, pm.Scope, "CommitPermit")
		needScopedEff(spec.EffCommit, sc)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("PublicBundle", sc), Err: failTy})

	case "abortSetup":
		sc, okD := needCustodyArg(0, "DealerSecret")
		if !okD {
			return
		}
		needScopedEff(spec.EffCommit, sc)
		needOutType(receiptTy)

	case "contribute":
		sc, okL := needCustodyArg(0, "ShareLease")
		ssc, okS := needCustodyArg(1, "CustodySnapshot")
		pm, _, okP := needPermitArg(2, "CommitPermit")
		if !okL || !okS || !okP {
			return
		}
		sc = needSameScope(sc, ssc, "CustodySnapshot")
		sc = needSameScope(sc, pm.Scope, "CommitPermit")
		needScopedEff(spec.EffCommit, sc)
		needOutType(custodyNominalOrUnit("NextLeaseOrClosed", sc))

	case "closeLease":
		sc, okL := needCustodyArg(0, "ShareLease")
		if !okL {
			return
		}
		needScopedEff(spec.EffCommit, sc)
		needOutType(receiptTy)

	case "closeNextLease":
		sc, okN := needCustodyArg(0, "NextLeaseOrClosed")
		if !okN {
			return
		}
		needScopedEff(spec.EffCommit, sc)
		needOutType(receiptTy)

	case "verifyCiphertext":
		sc, okC := needCustodyArg(0, "Ciphertext")
		bsc, okB := needCustodyArg(1, "PublicBundle")
		if !okC || !okB {
			return
		}
		sc = needSameScope(sc, bsc, "PublicBundle")
		needScopedEff(spec.EffRead, sc)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("Ciphertext", sc), Err: failTy})

	case "verifyShareProof":
		sc, okP := needCustodyArg(0, "ShareProof")
		ssc, okS := needCustodyArg(1, "CustodySnapshot")
		bsc, okB := needCustodyArg(2, "PublicBundle")
		if !okP || !okS || !okB {
			return
		}
		sc = needSameScope(sc, ssc, "CustodySnapshot")
		sc = needSameScope(sc, bsc, "PublicBundle")
		needScopedEff(spec.EffRead, sc)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("ShareProof", sc), Err: failTy})

	case "combineTally":
		sc, okS := needCustodyArg(0, "CustodySnapshot")
		bsc, okB := needCustodyArg(1, "PublicBundle")
		pm, _, okP := needPermitArg(2, "CommitPermit")
		if !okS || !okB || !okP {
			return
		}
		sc = needSameScope(sc, bsc, "PublicBundle")
		sc = needSameScope(sc, pm.Scope, "CommitPermit")
		needScopedEff(spec.EffCommit, sc)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("PlaintextTally", sc), Err: failTy})

	case "beginTallyKey":
		needCustodyArg(0, "CustodyParams")
		pm, _, okP := needPermitArg(1, "CommitPermit")
		if !okP {
			return
		}
		needScopedEff(spec.EffCommit, pm.Scope)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("TallyKeyLease", pm.Scope), Err: failTy})

	case "decryptTally":
		sc, okK := needCustodyArg(0, "TallyKeyLease")
		ssc, okS := needCustodyArg(1, "CustodySnapshot")
		pm, _, okP := needPermitArg(2, "CommitPermit")
		if !okK || !okS || !okP {
			return
		}
		sc = needSameScope(sc, ssc, "CustodySnapshot")
		sc = needSameScope(sc, pm.Scope, "CommitPermit")
		needScopedEff(spec.EffCommit, sc)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("PlaintextTally", sc), Err: failTy})

	case "abortTallyKey":
		sc, okK := needCustodyArg(0, "TallyKeyLease")
		if !okK {
			return
		}
		needScopedEff(spec.EffCommit, sc)
		needOutType(receiptTy)

	case "verifyTally":
		sc, okP := needCustodyArg(0, "PlaintextTally")
		bsc, okB := needCustodyArg(1, "PublicBundle")
		if !okP || !okB {
			return
		}
		sc = needSameScope(sc, bsc, "PublicBundle")
		needScopedEff(spec.EffRead, sc)
		needOutType(&spec.TResult{Ok: custodyNominalOrUnit("VerifiedTally", sc), Err: failTy})

	case "releaseTally":
		sc, okV := needCustodyArg(0, "VerifiedTally")
		pm, pmLbl, okP := needPermitArg(1, "ReleasePermit")
		if !okV || !okP {
			return
		}
		_, vtLbl := spec.UnwrapLabel(argTys[0])
		inLbl := vtLbl.Meet(pmLbl)
		sc = needSameScope(sc, pm.Scope, "ReleasePermit")
		if r.deps.Uses != nil {
			if d := r.deps.Uses.CheckFlow(inLbl, env.pc, pm.Audience, e.Span, "Recheck releaseTally"); d != nil {
				r.addDiag(d)
			}
		} else if !inLbl.Meet(env.pc).FlowsTo(pm.Audience) {
			r.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "Recheck: releaseTally leaks %s to %s", inLbl.Meet(env.pc), pm.Audience))
		}
		if env.control.HasLatentSink {
			env.control.RequiredSink = unionSinkLabels(env.control.RequiredSink, pm.Audience)
		} else {
			env.control.HasLatentSink = true
			env.control.RequiredSink = pm.Audience
		}
		needScopedEff(spec.EffRelease, sc)
		want := spec.WrapLabel(custodyNominalOrUnit("PublishedTally", sc), pm.Audience)
		if !r.equalTypeInEnv(e.Type, want, env) {
			r.addDiag(spec.NewDiag(spec.ErrType, e.Span, "Recheck: releaseTally output %s != expected %s", e.Type, want))
		}
	}
}

func (r *rechecker) containsCustodySecret(t spec.Type) bool {
	return containsCustodySecretWith(t, func(x *spec.TNominal) []spec.Type {
		var out []spec.Type
		if def, ok := r.recordsByName[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, f := range def.Fields {
				out = append(out, sub.applyType(f.Type))
			}
		}
		if def, ok := r.choicesByName[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, v := range def.Variants {
				for _, f := range v.Fields {
					out = append(out, sub.applyType(f.Type))
				}
			}
		}
		if def, ok := r.typesByName[x.ID.Name]; ok && def.ID == x.ID && def.Body != nil {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			out = append(out, sub.applyType(def.Body))
		}
		return out
	})
}

func containsCustodyHandleOrPermitWith(t spec.Type, expand func(*spec.TNominal) []spec.Type) bool {
	return containsCustodyHandleOrPermitVisited(t, expand, map[string]bool{})
}

func containsCustodyHandleOrPermitVisited(t spec.Type, expand func(*spec.TNominal) []spec.Type, visited map[string]bool) bool {
	t = spec.Deref(t)
	if t == nil {
		return false
	}
	if spec.IsCustodyHandleType(t) {
		return true
	}
	switch x := t.(type) {
	case *spec.TPermit:
		return true
	case *spec.TLabeled:
		return containsCustodyHandleOrPermitVisited(x.Inner, expand, visited)
	case *spec.TSeq:
		return containsCustodyHandleOrPermitVisited(x.Elem, expand, visited)
	case *spec.TTuple:
		for _, el := range x.Elems {
			if containsCustodyHandleOrPermitVisited(el, expand, visited) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		for _, f := range x.Fields {
			if containsCustodyHandleOrPermitVisited(f.Type, expand, visited) {
				return true
			}
		}
		return false
	case *spec.TOption:
		return containsCustodyHandleOrPermitVisited(x.Elem, expand, visited)
	case *spec.TResult:
		return containsCustodyHandleOrPermitVisited(x.Ok, expand, visited) || containsCustodyHandleOrPermitVisited(x.Err, expand, visited)
	case *spec.TNominal:
		for _, a := range x.Args {
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				if containsCustodyHandleOrPermitVisited(a.Type, expand, visited) {
					return true
				}
			case spec.KindRow:
				if a.Row != nil && containsCustodyHandleOrPermitVisited(a.Row, expand, visited) {
					return true
				}
			}
		}
		if expand != nil {
			visitKey := x.ID.String() + "|" + x.String()
			if visited[visitKey] {
				return false
			}
			visited[visitKey] = true
			defer delete(visited, visitKey)
			for _, subTy := range expand(x) {
				if containsCustodyHandleOrPermitVisited(subTy, expand, visited) {
					return true
				}
			}
		}
		return false
	case *spec.TFn:
		for _, p := range x.Params {
			if containsCustodyHandleOrPermitVisited(p, expand, visited) {
				return true
			}
		}
		return containsCustodyHandleOrPermitVisited(x.Ret, expand, visited)
	case *spec.TExists:
		return containsCustodyHandleOrPermitVisited(x.Body, expand, visited)
	case *spec.TIndex:
		return containsCustodyHandleOrPermitVisited(x.Key, expand, visited) || containsCustodyHandleOrPermitVisited(x.Value, expand, visited)
	case *spec.TSet:
		return containsCustodyHandleOrPermitVisited(x.Key, expand, visited)
	case *spec.TTree:
		return containsCustodyHandleOrPermitVisited(x.Elem, expand, visited)
	default:
		return false
	}
}

func (c *checker) containsCustodyHandleOrPermit(t spec.Type) bool {
	return containsCustodyHandleOrPermitWith(t, func(x *spec.TNominal) []spec.Type {
		var out []spec.Type
		if def, ok := c.recordDefs[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, f := range def.Fields {
				out = append(out, sub.applyType(f.Type))
			}
		}
		if def, ok := c.choiceDefs[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, v := range def.Variants {
				for _, f := range v.Fields {
					out = append(out, sub.applyType(f.Type))
				}
			}
		}
		if def, ok := c.typeDefs[x.ID.Name]; ok && def.ID == x.ID && def.Body != nil {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			out = append(out, sub.applyType(def.Body))
		}
		return out
	})
}

func (r *rechecker) containsCustodyHandleOrPermit(t spec.Type) bool {
	return containsCustodyHandleOrPermitWith(t, func(x *spec.TNominal) []spec.Type {
		var out []spec.Type
		if def, ok := r.recordsByName[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, f := range def.Fields {
				out = append(out, sub.applyType(f.Type))
			}
		}
		if def, ok := r.choicesByName[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, v := range def.Variants {
				for _, f := range v.Fields {
					out = append(out, sub.applyType(f.Type))
				}
			}
		}
		if def, ok := r.typesByName[x.ID.Name]; ok && def.ID == x.ID && def.Body != nil {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			out = append(out, sub.applyType(def.Body))
		}
		return out
	})
}

// validateCustodyTypesInType checks that any issuer-owned custody nominal inside t
// matches the trusted CustodyTypeSpec (rejecting tampered/forged nominals in IR)
// and enforces target admission (forbidding custody types outside TargetGoCustody
// and forbidding forbidden stream/audio/recording types inside TargetGoCustody).
func (r *rechecker) validateCustodyTypesInType(t spec.Type, span spec.Span) {
	if t == nil {
		return
	}
	t = spec.Deref(t)
	switch x := t.(type) {
	case *spec.TNominal:
		if x.ID.Module == spec.CustodyIssuerModule {
			if r.prof.Target != spec.TargetGoCustody {
				r.addDiag(spec.NewDiag(spec.ErrTarget, span, "Recheck: custody type %s requires go_custody target (got %s)", x.ID.Name, r.prof.Target))
				return
			}
			if _, _, errMsg := spec.ValidateCustodyNominal(x); errMsg != "" {
				r.addDiag(spec.NewDiag(spec.ErrAuth, span, "Recheck: malformed custody type %s: %s", x, errMsg))
			}
		}
		for _, a := range x.Args {
			if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
				r.validateCustodyTypesInType(a.Type, span)
			}
			if a.Kind.Tag == spec.KindRow && a.Row != nil {
				r.validateCustodyTypesInType(a.Row, span)
			}
		}
	case *spec.TPermit:
		if r.prof.Target == spec.TargetGoCustody {
			if x.Kind == "SendPermit" {
				r.addDiag(spec.NewDiag(spec.ErrTarget, span, "Recheck: SendPermit is forbidden in go_custody"))
			}
			if x.Scope == "" {
				r.addDiag(spec.NewDiag(spec.ErrScope, span, "Recheck: %s requires explicit Scope in go_custody", x.Kind))
			}
		}
	case *spec.TWriter, *spec.TOwner, *spec.TStart, *spec.TProposal, *spec.THead, *spec.TReservation,
		*spec.TRef, *spec.TAnswer, *spec.TTail, *spec.TEndpoint, *spec.TActor, *spec.TTicket, *spec.TRound, *spec.TReply, *spec.TTally,
		*spec.TSnapshot, *spec.TPatch, *spec.TEvent, *spec.TAudio, *spec.TCodec, *spec.TPreserved, *spec.TDecodedEvent, *spec.TSimulatedReceipt:
		if r.prof.Target == spec.TargetGoCustody {
			r.addDiag(spec.NewDiag(spec.ErrTarget, span, "Recheck: type %s is forbidden in go_custody", x))
		}
	case *spec.TLabeled:
		r.validateCustodyTypesInType(x.Inner, span)
	case *spec.TSeq:
		r.validateCustodyTypesInType(x.Elem, span)
	case *spec.TTuple:
		for _, e := range x.Elems {
			r.validateCustodyTypesInType(e, span)
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			r.validateCustodyTypesInType(f.Type, span)
		}
	case *spec.TOption:
		r.validateCustodyTypesInType(x.Elem, span)
	case *spec.TResult:
		r.validateCustodyTypesInType(x.Ok, span)
		r.validateCustodyTypesInType(x.Err, span)
	case *spec.TFn:
		for _, p := range x.Params {
			r.validateCustodyTypesInType(p, span)
		}
		r.validateCustodyTypesInType(x.Ret, span)
	case *spec.TExists:
		r.validateCustodyTypesInType(x.Body, span)
	case *spec.TIndex:
		r.validateCustodyTypesInType(x.Key, span)
		r.validateCustodyTypesInType(x.Value, span)
	case *spec.TSet:
		r.validateCustodyTypesInType(x.Key, span)
	case *spec.TTree:
		r.validateCustodyTypesInType(x.Elem, span)
	}
}

func checkCustodyModuleAdmission(mod *spec.ModuleIR, prof spec.Profile) []*spec.Diag {
	var diags []*spec.Diag
	if mod == nil {
		return nil
	}
	if prof.Target == spec.TargetGoCustody {
		if prof.Name != spec.CustodyProfileName {
			diags = append(diags, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody admission requires profile %q, got %q", spec.CustodyProfileName, prof.Name))
		}
		if mod.Profile.Target != "" && mod.Profile.Target != spec.TargetGoCustody {
			diags = append(diags, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody admission rejects module built for target %q", mod.Profile.Target))
		}
		if mod.Profile.Name != "" && mod.Profile.Name != spec.CustodyProfileName {
			diags = append(diags, spec.NewDiag(spec.ErrTarget, spec.Span{}, "go_custody admission requires profile %q, got %q", spec.CustodyProfileName, mod.Profile.Name))
		}
		if len(mod.TopLevel) > 0 {
			diags = append(diags, spec.NewDiag(spec.ErrTarget, mod.TopLevel[0].IRSpan(), "go_custody target forbids top-level statements"))
		}
		if len(mod.Protocols) > 0 {
			diags = append(diags, spec.NewDiag(spec.ErrTarget, mod.Protocols[0].Span, "go_custody target forbids session protocols"))
		}
		for _, r := range mod.Refrains {
			walkExprIRNodes(r.Body, func(ir spec.ExprIR) {
				switch e := ir.(type) {
				case *spec.IRFrameSend:
					diags = append(diags, spec.NewDiag(spec.ErrTarget, e.Span, "go_custody target forbids stream frame sends in %s", r.Name))
				case *spec.IRServe:
					diags = append(diags, spec.NewDiag(spec.ErrTarget, e.Span, "go_custody target forbids serve statements in %s", r.Name))
				case *spec.IRAbort:
					diags = append(diags, spec.NewDiag(spec.ErrTarget, e.Span, "go_custody target forbids IRAbort in %s", r.Name))
				case *spec.IRUsing:
					diags = append(diags, spec.NewDiag(spec.ErrTarget, e.Span, "go_custody target forbids using statements in %s", r.Name))
				case *spec.IRPrim:
					if isGoCustodyBannedBuiltin(e.Op) {
						diags = append(diags, spec.NewDiag(spec.ErrTarget, e.Span, "go_custody target forbids primitive %q in %s", e.Op, r.Name))
					}
				}
			})
		}
		return diags
	}

	// Non-custody targets must never admit custody types or custody operations.
	checkType := func(t spec.Type, sp spec.Span, owner string) {
		if spec.ContainsCustodyType(t) {
			diags = append(diags, spec.NewDiag(spec.ErrTarget, sp, "target %s forbids custody type %s in %s", prof.Target, t, owner))
		}
	}
	for _, td := range mod.Types {
		checkType(td.Body, td.Span, fmt.Sprintf("type %s", td.ID.Name))
	}
	for _, rd := range mod.Records {
		for _, f := range rd.Fields {
			checkType(f.Type, f.Span, fmt.Sprintf("record %s.%s", rd.ID.Name, f.Name))
		}
	}
	for _, cd := range mod.Choices {
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				checkType(f.Type, f.Span, fmt.Sprintf("choice %s.%s", cd.ID.Name, v.Name))
			}
		}
	}
	for _, in := range mod.Inputs {
		checkType(in.Type, in.Span, fmt.Sprintf("input %s", in.Name))
	}
	for _, rf := range mod.Refrains {
		for _, a := range rf.Args {
			checkType(a.Type, a.Span, rf.Name)
		}
		checkType(rf.Ret, rf.Span, rf.Name)
		walkExprIRNodes(rf.Body, func(ir spec.ExprIR) {
			checkType(ir.IRType(), ir.IRSpan(), rf.Name)
			if p, ok := ir.(*spec.IRPrim); ok && spec.IsReservedCustodyOp(p.Op) {
				diags = append(diags, spec.NewDiag(spec.ErrTarget, p.Span, "target %s forbids custody operation %q in %s", prof.Target, p.Op, rf.Name))
			}
		})
	}
	for _, tl := range mod.TopLevel {
		walkExprIRNodes(tl, func(ir spec.ExprIR) {
			checkType(ir.IRType(), ir.IRSpan(), "<top-level>")
			if p, ok := ir.(*spec.IRPrim); ok && spec.IsReservedCustodyOp(p.Op) {
				diags = append(diags, spec.NewDiag(spec.ErrTarget, p.Span, "target %s forbids custody operation %q", prof.Target, p.Op))
			}
		})
	}
	return diags
}

func walkExprIRNodes(ir spec.ExprIR, fn func(spec.ExprIR)) {
	if ir == nil {
		return
	}
	fn(ir)
	switch e := ir.(type) {
	case *spec.IRLet:
		walkExprIRNodes(e.Value, fn)
		walkExprIRNodes(e.Body, fn)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			walkExprIRNodes(s, fn)
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			walkExprIRNodes(el, fn)
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			walkExprIRNodes(el, fn)
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			walkExprIRNodes(f.Value, fn)
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			walkExprIRNodes(a, fn)
		}
	case *spec.IRField:
		walkExprIRNodes(e.Target, fn)
	case *spec.IRCase:
		for _, sc := range e.Scrutinees {
			walkExprIRNodes(sc, fn)
		}
		for _, arm := range e.Arms {
			walkExprIRNodes(arm.Guard, fn)
			walkExprIRNodes(arm.Body, fn)
		}
	case *spec.IRIf:
		walkExprIRNodes(e.Cond, fn)
		walkExprIRNodes(e.Then, fn)
		walkExprIRNodes(e.Else, fn)
	case *spec.IRApply:
		walkExprIRNodes(e.Callee, fn)
		for _, a := range e.Args {
			walkExprIRNodes(a, fn)
		}
	case *spec.IRPrim:
		for _, a := range e.Args {
			walkExprIRNodes(a, fn)
		}
	case *spec.IRClosure:
		walkExprIRNodes(e.Body, fn)
	case *spec.IRPack:
		walkExprIRNodes(e.Value, fn)
	case *spec.IROpen:
		walkExprIRNodes(e.Target, fn)
		walkExprIRNodes(e.Body, fn)
	case *spec.IRHandle:
		walkExprIRNodes(e.Body, fn)
		walkExprIRNodes(e.Handler, fn)
	case *spec.IREncore:
		walkExprIRNodes(e.Body, fn)
		walkExprIRNodes(e.Handler, fn)
	case *spec.IRRepeat:
		walkExprIRNodes(e.Body, fn)
	case *spec.IRUsing:
		walkExprIRNodes(e.Value, fn)
		walkExprIRNodes(e.Body, fn)
	case *spec.IRScope:
		walkExprIRNodes(e.Issuer, fn)
		walkExprIRNodes(e.Body, fn)
	case *spec.IRReturn:
		walkExprIRNodes(e.Value, fn)
	case *spec.IRFail:
		walkExprIRNodes(e.Message, fn)
		walkExprIRNodes(e.Payload, fn)
	case *spec.IRCoerce:
		walkExprIRNodes(e.Value, fn)
	case *spec.IRFrameSend:
		walkExprIRNodes(e.Payload, fn)
	case *spec.IRServe:
		walkExprIRNodes(e.Value, fn)
	}
}
