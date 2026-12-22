package ir

import "sort"

func (vs *verifyState) checkEffectRowValid(effs EffectRow, sp Span, owner string) {
	for _, eff := range effs {
		if eff == "" || (!isValidEffectKind(EffectKind(eff)) && vs.prog.LookupEffect(eff) == nil) {
			vs.addDiag(NewDiag(ErrEffect, sp, "%s declares unknown effect %q", owner, eff))
		}
	}
}

func (vs *verifyState) verifyEffects() {
	seen := make(map[string]Span, len(vs.prog.Effects))
	for _, ef := range vs.prog.Effects {
		if ef.Name == "" {
			vs.addDiag(NewDiag(ErrEffect, ef.Span, "effect declaration must have a name"))
			continue
		}
		if prev, dup := seen[ef.Name]; dup {
			vs.addDiag(NewDiag(ErrEffect, ef.Span, "duplicate effect declaration %q", ef.Name).WithRelated(prev, "previously declared here"))
			continue
		}
		seen[ef.Name] = ef.Span
		if ef.Kind != "" && !isValidEffectKind(ef.Kind) {
			vs.addDiag(NewDiag(ErrEffect, ef.Span, "effect %q has invalid EffectKind %q", ef.Name, ef.Kind))
		}
		if ef.RequiredCapability == "" {
			vs.addDiag(NewDiag(ErrAuth, ef.Span, "effect %q requires non-empty RequiredCapability", ef.Name))
		}
		if ef.MaxCalls == 0 || ef.MaxRequestBytes == 0 || ef.MaxResultBytes == 0 || ef.DeadlineMS == 0 {
			vs.addDiag(NewDiag(ErrBound, ef.Span, "effect %q requires positive MaxCalls, MaxRequestBytes, MaxResultBytes, and DeadlineMS", ef.Name))
		}
		if !isValidDelivery(ef.Delivery) {
			vs.addDiag(NewDiag(ErrEffect, ef.Span, "effect %q requires valid DeliverySemantics, got %q", ef.Name, ef.Delivery))
		}
		if !isValidBackoff(ef.Retry.Backoff) {
			vs.addDiag(NewDiag(ErrRetry, ef.Span, "effect %q has invalid retry backoff %q", ef.Name, ef.Retry.Backoff))
		}
		if ef.Retry.MaxBackoffMS > 0 && ef.Retry.InitialBackoffMS > ef.Retry.MaxBackoffMS {
			vs.addDiag(NewDiag(ErrBound, ef.Span, "effect %q retry InitialBackoffMS (%d) exceeds MaxBackoffMS (%d)", ef.Name, ef.Retry.InitialBackoffMS, ef.Retry.MaxBackoffMS))
		}
		if ef.Retry.MaxAttempts > 1 && ef.Delivery == DeliveryAtMostOnce && !ef.Idempotent && !ef.Retry.IdempotentOnly {
			vs.addDiag(NewDiag(ErrRetry, ef.Span, "effect %q cannot retry at_most_once delivery without Idempotent or IdempotentOnly proof", ef.Name))
		}
		vs.checkType(ef.RequestType, ef.Span, "effect."+ef.Name+".request", map[string]bool{})
		vs.checkType(ef.ResultType, ef.Span, "effect."+ef.Name+".result", map[string]bool{})
		if ok, reason := IsSerializable(vs.prog, ef.RequestType); !ok {
			vs.addDiag(NewDiag(ErrSerializable, ef.Span, "effect %q request type not serializable: %s", ef.Name, reason))
		}
		if ok, reason := IsSerializable(vs.prog, ef.ResultType); !ok {
			vs.addDiag(NewDiag(ErrSerializable, ef.Span, "effect %q result type not serializable: %s", ef.Name, reason))
		}
	}
	for _, ef := range vs.prog.Effects {
		if ef.CompensatingEffect != "" && vs.prog.LookupEffect(ef.CompensatingEffect) == nil {
			vs.addDiag(NewDiag(ErrEffect, ef.Span, "effect %q references undeclared compensating_effect %q", ef.Name, ef.CompensatingEffect))
		}
	}
}

func (vs *verifyState) checkPerformExpr(ctx *checkCtx, e *Expr) *Type {
	if e.Effect == "" {
		vs.addDiag(NewDiag(ErrEffect, e.Span, "perform requires non-empty effect name"))
		return nil
	}
	vs.requireEffect(ctx, e.Effect, e.Span, "perform effect")
	if (e.Value != nil && len(e.Args) > 0) || len(e.Args) > 1 {
		for _, extra := range e.Args {
			vs.checkExpr(ctx.clone(), extra)
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "perform %q expects at most 1 request argument", e.Effect))
	}
	reqExpr := e.Value
	if reqExpr == nil && len(e.Args) > 0 {
		reqExpr = e.Args[0]
	}
	ef := vs.prog.LookupEffect(e.Effect)
	if ef == nil {
		vs.addDiag(NewDiag(ErrEffect, e.Span, "perform references undeclared effect %q", e.Effect))
		vs.checkExpr(ctx, reqExpr)
		return nil
	}
	if reqExpr == nil {
		if ef.RequestType != nil && vs.resolveType(ef.RequestType).Kind != TypeUnit {
			vs.addDiag(NewDiag(ErrType, e.Span, "effect %q requires non-nil request of type %s", e.Effect, ef.RequestType))
		}
	} else {
		reqT := vs.checkExpr(ctx, reqExpr)
		if reqT != nil && ef.RequestType != nil && !vs.exprFitsType(reqExpr, reqT, ef.RequestType) {
			vs.addDiag(NewDiag(ErrType, e.Span, "effect %q request type mismatch", e.Effect).WithExpectedInferred(ef.RequestType.String(), reqT.String()))
		}
	}
	if e.TimeoutMS > ef.DeadlineMS {
		vs.addDiag(NewDiag(ErrBound, e.Span, "perform timeout (%d ms) exceeds effect %q deadline (%d ms)", e.TimeoutMS, e.Effect, ef.DeadlineMS))
	}
	if e.Type != nil {
		rt := vs.resolveType(e.Type)
		if rt != nil && rt.Kind == TypeTicket && (rt.EffectName == "" || rt.EffectName == ef.Name) && vs.typesMatch(rt.Elem, ef.ResultType) {
			return e.Type
		}
	}
	return ef.ResultType
}

type preOwnershipState struct {
	binding  *varBinding
	consumed bool
}

func snapshotOwnershipState(ctx *checkCtx) map[string]preOwnershipState {
	out := make(map[string]preOwnershipState)
	if ctx == nil {
		return out
	}
	for name, b := range ctx.vars {
		if b.use == UseLinear || b.use == UseAffine {
			out[name] = preOwnershipState{binding: b, consumed: b.consumed}
		}
	}
	return out
}

func sortedOwnershipNames(m map[string]preOwnershipState) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (vs *verifyState) checkConcurrentBranchLinear(ctx, brCtx *checkCtx, preState map[string]preOwnershipState, multiBranch bool, opName string, sp Span) {
	vs.checkUnconsumedLocalLinear(ctx, brCtx)
	if multiBranch {
		for _, name := range sortedOwnershipNames(preState) {
			st := preState[name]
			orig := st.binding
			brConsumed := brCtx.isBindingConsumed(name, orig)
			if orig.use == UseLinear && !orig.consumed && brConsumed {
				vs.addDiag(NewDiag(ErrUse, sp,
					"cannot consume outer linear value %q inside multi-branch %s when competing branches may cancel it",
					name, opName).WithRelated(orig.span, "bound here"))
			}
			// Across competing branches, consumption is monotonic: propagate false->true
			// (catching cross-branch double-use) and never clear true->false (UseLinear & UseAffine).
			if brConsumed {
				orig.consumed = true
			}
		}
		return
	}
	ctx.propagateConsumptionFrom(brCtx)
	if brCtx.diverged && opName == "quorum" {
		for _, st := range preState {
			if st.binding.use == UseLinear && !st.consumed && st.binding.loopDepth >= ctx.loopDepth {
				st.binding.consumed = true
			}
		}
	}
}

func (vs *verifyState) checkOrchestrationExpr(ctx *checkCtx, e *Expr) *Type {
	switch e.Kind {
	case ExprSpawn:
		vs.requireEffect(ctx, string(EffSpawn), e.Span, "spawn actor")
		actor := vs.prog.LookupActor(e.Actor)
		if actor == nil {
			vs.addDiag(NewDiag(ErrScope, e.Span, "spawn references undeclared actor %q", e.Actor))
			vs.checkExpr(ctx, e.Init)
			return nil
		}
		if e.Budget != nil {
			if e.Budget.MaxSteps == 0 || e.Budget.MaxSteps > vs.prog.Profile.MaxLoopSteps {
				vs.addDiag(NewDiag(ErrBudget, e.Budget.Span, "spawn budget MaxSteps must be in 1..%d", vs.prog.Profile.MaxLoopSteps))
			}
			vs.trackSteps(e.Budget.MaxSteps)
		}
		if e.Init != nil {
			initT := vs.checkExpr(ctx, e.Init)
			if initT != nil && actor.StateType != nil && !vs.exprFitsType(e.Init, initT, actor.StateType) {
				vs.addDiag(NewDiag(ErrType, e.Init.Span, "spawn %q init type mismatch", actor.Name).
					WithExpectedInferred(actor.StateType.String(), initT.String()))
			}
		}
		return TActorRef(actor.Name, actor.MessageType, actor.ReplyType)
	case ExprSend:
		vs.requireEffect(ctx, string(EffSend), e.Span, "send message")
		if e.Target == nil || e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "send requires non-nil target and message"))
			return nil
		}
		tt := vs.checkExpr(ctx, e.Target)
		vt := vs.checkExpr(ctx, e.Value)
		rtt := vs.resolveType(tt)
		if rtt == nil {
			return nil
		}
		switch rtt.Kind {
		case TypeActorRef:
			if vt != nil && rtt.Msg != nil && !vs.exprFitsType(e.Value, vt, rtt.Msg) {
				vs.addDiag(NewDiag(ErrType, e.Value.Span, "send message type mismatch for actor %s", rtt.Name).
					WithExpectedInferred(rtt.Msg.String(), vt.String()))
			}
		case TypeChannel:
			if vt != nil && rtt.Elem != nil && !vs.exprFitsType(e.Value, vt, rtt.Elem) {
				vs.addDiag(NewDiag(ErrType, e.Value.Span, "send value type mismatch for channel").
					WithExpectedInferred(rtt.Elem.String(), vt.String()))
			}
		default:
			vs.addDiag(NewDiag(ErrType, e.Span, "send target must be ActorRef or Channel, got %s", tt))
			return nil
		}
		if e.Type != nil {
			res := vs.resolveType(e.Type)
			if res != nil && res.Kind == TypeResult && res.Elem != nil && vs.resolveType(res.Elem).Kind == TypeUnit {
				return e.Type
			}
		}
		return TUnit()
	case ExprAsk:
		vs.requireEffect(ctx, string(EffSend), e.Span, "ask actor")
		vs.requireEffect(ctx, string(EffAwait), e.Span, "ask actor")
		if e.Target == nil || e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "ask requires non-nil target and message"))
			return nil
		}
		tt := vs.checkExpr(ctx, e.Target)
		vt := vs.checkExpr(ctx, e.Value)
		rtt := vs.resolveType(tt)
		if rtt == nil || rtt.Kind != TypeActorRef {
			vs.addDiag(NewDiag(ErrType, e.Span, "ask target must be ActorRef, got %s", tt))
			return nil
		}
		if vt != nil && rtt.Msg != nil && !vs.exprFitsType(e.Value, vt, rtt.Msg) {
			vs.addDiag(NewDiag(ErrType, e.Value.Span, "ask message type mismatch for actor %s", rtt.Name).
				WithExpectedInferred(rtt.Msg.String(), vt.String()))
		}
		if e.Type != nil {
			res := vs.resolveType(e.Type)
			if res != nil && res.Kind == TypeResult && vs.typesMatch(res.Elem, rtt.Reply) {
				return e.Type
			}
		}
		return rtt.Reply
	case ExprSelect:
		vs.requireEffect(ctx, string(EffAwait), e.Span, "select")
		if len(e.SelectArms) == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "select requires at least one arm"))
			return nil
		}
		var retT *Type
		armConsume := newArmConsumeState()
		for i, arm := range e.SelectArms {
			if arm.Source == nil || arm.Body == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "select arm %d requires non-nil Source and Body", i))
				continue
			}
			armCtx := ctx.clone()
			st := vs.checkExpr(armCtx, arm.Source)
			rst := vs.resolveType(st)
			var payloadT *Type
			if rst == nil {
				vs.addDiag(NewDiag(ErrType, arm.Source.Span, "select arm %d source has unknown type", i))
			} else {
				switch rst.Kind {
				case TypeTicket, TypeChannel:
					payloadT = rst.Elem
				case TypeActorRef:
					payloadT = rst.Reply
				default:
					vs.addDiag(NewDiag(ErrType, arm.Source.Span, "select arm %d source must be Ticket, Channel, or ActorRef, got %s", i, st))
				}
			}
			if arm.BindVar != "" {
				if prev, ok := armCtx.vars[arm.BindVar]; ok {
					if prev.use == UseLinear && !prev.consumed {
						vs.addDiag(NewDiag(ErrUse, arm.Span, "select binding %q overwrites unconsumed linear value", arm.BindVar).WithRelated(prev.span, "bound here"))
					} else {
						armCtx.recordShadowedConsumed(prev)
					}
				}
				armCtx.vars[arm.BindVar] = &varBinding{
					id:        vs.allocBindID(),
					typ:       payloadT,
					use:       vs.typeDiscipline(payloadT),
					span:      arm.Span,
					loopDepth: armCtx.loopDepth,
				}
			}
			if arm.Guard != nil {
				guardCtx := armCtx.clone()
				if vs.nextBindID > guardCtx.guardMaxID {
					guardCtx.guardMaxID = vs.nextBindID
				}
				gt := vs.checkExpr(guardCtx, arm.Guard)
				vs.checkUnconsumedLocalLinear(armCtx, guardCtx)
				if rgt := vs.resolveType(gt); gt != nil && (rgt == nil || rgt.Kind != TypeBool) {
					vs.addDiag(NewDiag(ErrType, arm.Guard.Span, "select arm %d guard must be Bool, got %s", i, gt))
				}
				if guardCtx.diverged {
					armCtx.diverged = true
				}
			}
			bt := vs.checkExpr(armCtx, arm.Body)
			vs.checkUnconsumedLocalLinear(ctx, armCtx)
			if retT == nil || vs.resolveType(retT).Kind == TypeNever {
				retT = bt
			} else if bt != nil && !vs.typesMatch(retT, bt) {
				vs.addDiag(NewDiag(ErrType, arm.Span, "select arm %d return type mismatch", i).
					WithExpectedInferred(retT.String(), bt.String()))
			}
			vs.recordArmConsumption(ctx, armConsume, armCtx, arm.Span)
		}
		if e.Else != nil {
			elseCtx := ctx.clone()
			et := vs.checkExpr(elseCtx, e.Else)
			vs.checkUnconsumedLocalLinear(ctx, elseCtx)
			if retT == nil || vs.resolveType(retT).Kind == TypeNever {
				retT = et
			} else if et != nil && !vs.typesMatch(retT, et) {
				vs.addDiag(NewDiag(ErrType, e.Else.Span, "select else branch return type mismatch").
					WithExpectedInferred(retT.String(), et.String()))
			}
			vs.recordArmConsumption(ctx, armConsume, elseCtx, e.Else.Span)
		}
		vs.finishArmConsumption(ctx, armConsume)
		return retT
	case ExprRace:
		vs.requireEffect(ctx, string(EffAwait), e.Span, "race")
		if len(e.Branches) == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "race requires at least one branch"))
			return nil
		}
		var retT *Type
		allDiverged := true
		checkedBranches := 0
		preState := snapshotOwnershipState(ctx)
		multiBranch := len(e.Branches) > 1
		scopeMax := vs.nextBindID
		seen := make(map[string]bool, len(e.Branches))
		for i, br := range e.Branches {
			if br.Name != "" {
				if seen[br.Name] {
					vs.addDiag(NewDiag(ErrKind, br.Span, "duplicate race branch name %q", br.Name))
				}
				seen[br.Name] = true
			}
			if br.Expr == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "race branch %d requires non-nil Expr", i))
				continue
			}
			brCtx := ctx.clone()
			if multiBranch {
				brCtx.inConcurrent = true
				if scopeMax > brCtx.concurrentScopeMaxID {
					brCtx.concurrentScopeMaxID = scopeMax
				}
				if scopeMax > brCtx.concurrentAssignMaxID {
					brCtx.concurrentAssignMaxID = scopeMax
				}
				brCtx.concurrentOp = "race"
			}
			bt := vs.checkExpr(brCtx, br.Expr)
			vs.checkConcurrentBranchLinear(ctx, brCtx, preState, multiBranch, "race", br.Span)
			checkedBranches++
			if !brCtx.diverged {
				allDiverged = false
			}
			if retT == nil || vs.resolveType(retT).Kind == TypeNever {
				retT = bt
			} else if bt != nil && !vs.typesMatch(retT, bt) {
				vs.addDiag(NewDiag(ErrType, br.Span, "race branch %d type mismatch", i).
					WithExpectedInferred(retT.String(), bt.String()))
			}
		}
		if multiBranch {
			for _, st := range preState {
				if st.binding.use == UseLinear {
					st.binding.consumed = st.consumed
				}
			}
		}
		if checkedBranches > 0 && allDiverged {
			ctx.diverged = true
		}
		return retT
	case ExprJoin:
		vs.requireEffect(ctx, string(EffAwait), e.Span, "join")
		if len(e.Branches) == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "join requires at least one branch"))
			return nil
		}
		branchTypes := make([]*Type, len(e.Branches))
		allOK := true
		seen := make(map[string]bool, len(e.Branches))
		for i, br := range e.Branches {
			if br.Name != "" {
				if seen[br.Name] {
					vs.addDiag(NewDiag(ErrKind, br.Span, "duplicate join branch name %q", br.Name))
				}
				seen[br.Name] = true
			}
			if br.Expr == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "join branch %d requires non-nil Expr", i))
				allOK = false
				continue
			}
			bt := vs.checkExpr(ctx, br.Expr)
			if bt == nil {
				allOK = false
			}
			branchTypes[i] = bt
		}
		if !allOK {
			return nil
		}
		if e.Type != nil {
			res := vs.resolveType(e.Type)
			if res != nil && res.Kind == TypeSeq {
				uniform := uint64(len(branchTypes)) >= res.Min && uint64(len(branchTypes)) <= res.Max
				for _, bt := range branchTypes {
					if !vs.typesMatch(bt, res.Elem) {
						uniform = false
						break
					}
				}
				if uniform {
					return e.Type
				}
			}
		}
		return TTuple(branchTypes...)
	case ExprQuorum:
		vs.requireEffect(ctx, string(EffAwait), e.Span, "quorum")
		if len(e.Branches) == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "quorum requires at least one branch"))
			return nil
		}
		if e.Quorum == 0 || int(e.Quorum) > len(e.Branches) {
			vs.addDiag(NewDiag(ErrBound, e.Span, "quorum K=%d must be in 1..%d", e.Quorum, len(e.Branches)))
		}
		var elemT *Type
		allOK := true
		preState := snapshotOwnershipState(ctx)
		multiBranch := len(e.Branches) > 1
		scopeMax := vs.nextBindID
		seen := make(map[string]bool, len(e.Branches))
		for i, br := range e.Branches {
			if br.Name != "" {
				if seen[br.Name] {
					vs.addDiag(NewDiag(ErrKind, br.Span, "duplicate quorum branch name %q", br.Name))
				}
				seen[br.Name] = true
			}
			if br.Expr == nil {
				vs.addDiag(NewDiag(ErrType, e.Span, "quorum branch %d requires non-nil Expr", i))
				allOK = false
				continue
			}
			brCtx := ctx.clone()
			brCtx.inConcurrent = true
			if scopeMax > brCtx.concurrentScopeMaxID {
				brCtx.concurrentScopeMaxID = scopeMax
			}
			if multiBranch {
				if scopeMax > brCtx.concurrentAssignMaxID {
					brCtx.concurrentAssignMaxID = scopeMax
				}
				brCtx.concurrentOp = "quorum"
			}
			bt := vs.checkExpr(brCtx, br.Expr)
			vs.checkConcurrentBranchLinear(ctx, brCtx, preState, multiBranch, "quorum", br.Span)
			if bt == nil {
				allOK = false
				continue
			}
			if elemT == nil || vs.resolveType(elemT).Kind == TypeNever {
				elemT = bt
			} else if !vs.typesMatch(elemT, bt) {
				vs.addDiag(NewDiag(ErrType, br.Span, "quorum branch %d type mismatch", i).
					WithExpectedInferred(elemT.String(), bt.String()))
				allOK = false
			}
		}
		if multiBranch {
			for _, st := range preState {
				if st.binding.use == UseLinear {
					st.binding.consumed = st.consumed
				}
			}
		}
		if !allOK || elemT == nil {
			return nil
		}
		def := TSeq(elemT, e.Quorum, uint64(len(e.Branches)))
		if e.Type == nil {
			return def
		}
		res := vs.resolveType(e.Type)
		if res != nil {
			if res.Kind == TypeSeq && vs.typesMatch(res.Elem, elemT) {
				if res.Min <= e.Quorum && res.Max >= uint64(len(e.Branches)) {
					return e.Type
				}
				vs.addDiag(NewDiag(ErrBound, e.Span, "quorum plain Seq bounds %d..%d cannot hold worst-case %d..%d responses; widen or wrap in Result",
					res.Min, res.Max, e.Quorum, len(e.Branches)))
				return nil
			}
			if res.Kind == TypeResult {
				okSeq := vs.resolveType(res.Elem)
				if okSeq != nil && okSeq.Kind == TypeSeq && vs.typesMatch(okSeq.Elem, elemT) && okSeq.Min <= e.Quorum && okSeq.Max >= e.Quorum {
					return e.Type
				}
			}
		}
		vs.addDiag(NewDiag(ErrType, e.Span, "quorum return type mismatch").
			WithExpectedInferred(def.String(), e.Type.String()))
		return nil
	case ExprDeadline:
		vs.requireEffect(ctx, string(EffClock), e.Span, "deadline")
		if e.Value == nil || e.Body == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "deadline requires non-nil duration and body"))
			return nil
		}
		dt := vs.checkExpr(ctx, e.Value)
		rdt := vs.resolveType(dt)
		if rdt == nil || (rdt.Kind != TypeDuration && rdt.Kind != TypeTimestamp) {
			vs.addDiag(NewDiag(ErrType, e.Value.Span, "deadline value must be Duration or Timestamp, got %s", dt))
		}
		bodyCtx := ctx.clone()
		bt := vs.checkExpr(bodyCtx, e.Body)
		vs.checkUnconsumedLocalLinear(ctx, bodyCtx)
		if e.Else != nil {
			elseCtx := ctx.clone()
			et := vs.checkExpr(elseCtx, e.Else)
			vs.checkUnconsumedLocalLinear(ctx, elseCtx)
			if bt != nil && et != nil && !vs.typesMatch(bt, et) {
				vs.addDiag(NewDiag(ErrType, e.Else.Span, "deadline timeout else branch type mismatch").
					WithExpectedInferred(bt.String(), et.String()))
			}
			vs.mergeBranchConsumption(ctx, bodyCtx, elseCtx, e.Span)
			if bt == nil || vs.resolveType(bt).Kind == TypeNever {
				return et
			}
			return bt
		}
		ctx.propagateConsumptionFrom(bodyCtx)
		if e.Type != nil && bt != nil {
			res := vs.resolveType(e.Type)
			if res != nil && ((res.Kind == TypeOption && vs.typesMatch(res.Elem, bt)) || (res.Kind == TypeResult && vs.typesMatch(res.Elem, bt))) {
				return e.Type
			}
		}
		if bodyCtx.diverged {
			ctx.diverged = true
		}
		return bt
	case ExprRetry:
		if e.RetryPolicy == nil || e.RetryPolicy.MaxAttempts == 0 {
			vs.addDiag(NewDiag(ErrBound, e.Span, "retry requires RetryPolicy with positive MaxAttempts"))
		} else {
			if e.RetryPolicy.MaxAttempts > 1 && !e.RetryPolicy.IdempotentOnly {
				vs.addDiag(NewDiag(ErrRetry, e.Span, "retry with MaxAttempts=%d requires IdempotentOnly=true", e.RetryPolicy.MaxAttempts))
			}
			if !isValidBackoff(e.RetryPolicy.Backoff) {
				vs.addDiag(NewDiag(ErrRetry, e.Span, "retry has invalid backoff %q", e.RetryPolicy.Backoff))
			}
			if e.RetryPolicy.MaxBackoffMS > 0 && e.RetryPolicy.InitialBackoffMS > e.RetryPolicy.MaxBackoffMS {
				vs.addDiag(NewDiag(ErrBound, e.Span, "retry InitialBackoffMS (%d) exceeds MaxBackoffMS (%d)", e.RetryPolicy.InitialBackoffMS, e.RetryPolicy.MaxBackoffMS))
			}
		}
		if e.Body == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "retry requires non-nil Body"))
			return nil
		}
		retryCtx := ctx.clone()
		isMultiAttempt := e.RetryPolicy != nil && e.RetryPolicy.MaxAttempts > 1
		if isMultiAttempt {
			retryCtx.loopDepth++
		}
		bt := vs.checkExpr(retryCtx, e.Body)
		vs.checkUnconsumedLocalLinear(ctx, retryCtx)
		if !isMultiAttempt {
			ctx.propagateConsumptionFrom(retryCtx)
		}
		if retryCtx.diverged {
			ctx.diverged = true
		}
		return bt
	case ExprCompensate:
		vs.requireEffect(ctx, string(EffCompensate), e.Span, "compensate")
		vs.checkCompensatorTarget(ctx, e.Compensator, e.CompArg, e.Span, "compensate")
		if e.Value == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "compensate requires non-nil action expression"))
			return nil
		}
		return vs.checkExpr(ctx, e.Value)
	case ExprCancel:
		vs.requireEffect(ctx, string(EffAwait), e.Span, "cancel ticket")
		if e.Target == nil {
			vs.addDiag(NewDiag(ErrType, e.Span, "cancel requires non-nil ticket target"))
			return nil
		}
		tt := vs.checkExpr(ctx, e.Target)
		rtt := vs.resolveType(tt)
		if rtt == nil || (rtt.Kind != TypeTicket && rtt.Kind != TypeActorRef && rtt.Kind != TypeContinuation) {
			vs.addDiag(NewDiag(ErrType, e.Span, "cancel target must be Ticket, ActorRef, or Continuation, got %s", tt))
			return nil
		}
		return TUnit()
	}
	return nil
}

func (vs *verifyState) verifyStateMachine() {
	sm := vs.prog.StateMachine
	if sm == nil {
		return
	}
	initFn := vs.prog.LookupFunc(sm.InitFn)
	if sm.InitFn == "" || initFn == nil {
		vs.addDiag(NewDiag(ErrScope, sm.Span, "state_machine references missing InitFn %q", sm.InitFn))
	}
	if sm.StepFn == "" || vs.prog.LookupFunc(sm.StepFn) == nil {
		vs.addDiag(NewDiag(ErrScope, sm.Span, "state_machine references missing StepFn %q", sm.StepFn))
	}
	if sm.Budget.MaxSteps == 0 || sm.Budget.MaxSteps > vs.prog.Profile.MaxLoopSteps {
		vs.addDiag(NewDiag(ErrBudget, sm.Budget.Span, "state_machine budget MaxSteps must be in 1..%d", vs.prog.Profile.MaxLoopSteps))
	}
	vs.trackSteps(sm.Budget.MaxSteps)
	if sm.InputType != nil {
		vs.checkType(sm.InputType, sm.Span, "state_machine.input", map[string]bool{})
	}
	vs.checkType(sm.StateType, sm.Span, "state_machine.state", map[string]bool{})
	if sm.EventType != nil {
		vs.checkType(sm.EventType, sm.Span, "state_machine.event", map[string]bool{})
	}
	if sm.ReplyType != nil {
		vs.checkType(sm.ReplyType, sm.Span, "state_machine.reply", map[string]bool{})
	}
	if initFn != nil && initFn.Return != nil && sm.StateType != nil {
		irRet := vs.resolveType(initFn.Return)
		fits := vs.typesMatch(initFn.Return, sm.StateType)
		if !fits && irRet != nil && irRet.Kind == TypeResult {
			fits = vs.typesMatch(irRet.Elem, sm.StateType)
		}
		if !fits {
			vs.addDiag(NewDiag(ErrType, sm.Span, "state_machine InitFn %q return type mismatches StateType", sm.InitFn).
				WithExpectedInferred(sm.StateType.String(), initFn.Return.String()))
		}
	}
	if sm.Checkpoint.StateType != nil {
		vs.checkType(sm.Checkpoint.StateType, sm.Checkpoint.Span, "checkpoint.state", map[string]bool{})
		ok, reason := IsSerializable(vs.prog, sm.Checkpoint.StateType)
		vs.checkpoints = append(vs.checkpoints, CheckpointExplain{
			Name: "state_machine", Serializable: ok, Reason: reason, Span: sm.Checkpoint.Span,
		})
		if !ok && vs.prog.Profile.RequireSerializableCheckpoints {
			vs.addDiag(NewDiag(ErrSerializable, sm.Checkpoint.Span, "checkpoint state must be serializable: %s", reason))
		}
	}
	if sm.Checkpoint.EventType != nil {
		vs.checkType(sm.Checkpoint.EventType, sm.Checkpoint.Span, "checkpoint.event", map[string]bool{})
		if ok, reason := IsSerializable(vs.prog, sm.Checkpoint.EventType); !ok && vs.prog.Profile.RequireSerializableCheckpoints {
			vs.addDiag(NewDiag(ErrSerializable, sm.Checkpoint.Span, "checkpoint event type must be serializable: %s", reason))
		}
	}
	for _, ctr := range sm.Checkpoint.Counters {
		vs.checkType(ctr.Type, ctr.Span, "checkpoint.counter."+ctr.Name, map[string]bool{})
		if ok, reason := IsSerializable(vs.prog, ctr.Type); !ok && vs.prog.Profile.RequireSerializableCheckpoints {
			vs.addDiag(NewDiag(ErrSerializable, ctr.Span, "checkpoint counter %q must be serializable: %s", ctr.Name, reason))
		}
	}
	if vs.prog.Profile.MaxPendingTickets > 0 && sm.Checkpoint.PendingTicketsBound > uint64(vs.prog.Profile.MaxPendingTickets) {
		vs.addDiag(NewDiag(ErrLimit, sm.Checkpoint.Span, "checkpoint PendingTicketsBound (%d) exceeds profile limit (%d)", sm.Checkpoint.PendingTicketsBound, vs.prog.Profile.MaxPendingTickets))
	}
	if len(sm.Continuations) > 0 && sm.Checkpoint.PendingTicketsBound == 0 {
		vs.addDiag(NewDiag(ErrBound, sm.Checkpoint.Span, "state_machine with continuations requires positive PendingTicketsBound"))
	}
	seenCont := make(map[string]bool, len(sm.Continuations))
	for _, c := range sm.Continuations {
		if c.ID == "" || seenCont[c.ID] {
			vs.addDiag(NewDiag(ErrKind, c.Span, "invalid or duplicate continuation ID %q", c.ID))
			continue
		}
		seenCont[c.ID] = true
		var pendingEf *EffectDecl
		if c.PendingEffect != "" {
			pendingEf = vs.prog.LookupEffect(c.PendingEffect)
			if pendingEf == nil {
				vs.addDiag(NewDiag(ErrEffect, c.Span, "continuation %q references undeclared effect %q", c.ID, c.PendingEffect))
			}
		}
		if c.ResumeType != nil {
			vs.checkType(c.ResumeType, c.Span, "continuation."+c.ID+".resume", map[string]bool{})
			if pendingEf != nil && pendingEf.ResultType != nil {
				rt := vs.resolveType(c.ResumeType)
				fits := vs.typesMatch(c.ResumeType, pendingEf.ResultType) || (rt != nil && rt.Kind == TypeResult && vs.typesMatch(rt.Elem, pendingEf.ResultType))
				if !fits {
					vs.addDiag(NewDiag(ErrType, c.Span, "continuation %q resume type mismatches effect %q result type", c.ID, pendingEf.Name).
						WithExpectedInferred(pendingEf.ResultType.String(), c.ResumeType.String()))
				}
			}
		}
		fields := make([]string, 0, len(c.LiveCaptures))
		contOK := true
		var failReason string
		for _, f := range c.LiveCaptures {
			fields = append(fields, f.Name)
			vs.checkType(f.Type, f.Span, "continuation."+c.ID+"."+f.Name, map[string]bool{})
			if ok, reason := IsSerializable(vs.prog, f.Type); !ok {
				contOK = false
				failReason = reason
				if vs.prog.Profile.RequireSerializableCheckpoints {
					vs.addDiag(NewDiag(ErrSerializable, f.Span, "continuation %q live capture %q is not serializable: %s", c.ID, f.Name, reason))
				}
			}
		}
		if c.Body != nil {
			cCtx := &checkCtx{
				fn:          &FuncDecl{Name: "continuation:" + c.ID},
				vars:        make(map[string]*varBinding, len(c.LiveCaptures)+1),
				labels:      make(map[string]bool),
				labelFrames: make(map[string]*repeatFrame),
			}
			for _, f := range c.LiveCaptures {
				cCtx.vars[f.Name] = &varBinding{id: vs.allocBindID(), typ: f.Type, use: vs.typeDiscipline(f.Type), span: f.Span}
			}
			if c.ResumeParam != "" {
				cCtx.vars[c.ResumeParam] = &varBinding{id: vs.allocBindID(), typ: c.ResumeType, use: vs.typeDiscipline(c.ResumeType), span: c.Span}
			}
			vs.checkExpr(cCtx, c.Body)
			vs.checkUnconsumedLocalLinear(nil, cCtx)
		}
		vs.checkpoints = append(vs.checkpoints, CheckpointExplain{
			Name: c.ID, Serializable: contOK, Fields: fields, Reason: failReason, Span: c.Span,
		})
	}
}

func (vs *verifyState) verifyActorsAndSupervisors() {
	if vs.prog.Profile.MaxActors > 0 && len(vs.prog.Actors) > vs.prog.Profile.MaxActors {
		vs.addDiag(NewDiag(ErrLimit, Span{}, "actor count %d exceeds profile limit %d", len(vs.prog.Actors), vs.prog.Profile.MaxActors))
	}
	seenActors := make(map[string]Span, len(vs.prog.Actors))
	for _, a := range vs.prog.Actors {
		if a.Name == "" {
			vs.addDiag(NewDiag(ErrKind, a.Span, "actor must have a name"))
			continue
		}
		if prev, dup := seenActors[a.Name]; dup {
			vs.addDiag(NewDiag(ErrKind, a.Span, "duplicate actor %q", a.Name).WithRelated(prev, "previously declared here"))
			continue
		}
		seenActors[a.Name] = a.Span
		vs.checkEffectRowValid(a.Effects, a.Span, "actor "+a.Name)
		if a.MailboxLimit == 0 {
			vs.addDiag(NewDiag(ErrBound, a.Span, "actor %q requires positive MailboxLimit", a.Name))
		}
		if !isValidBackpressure(a.Backpressure) {
			vs.addDiag(NewDiag(ErrKind, a.Span, "actor %q has invalid BackpressurePolicy %q", a.Name, a.Backpressure))
		}
		if a.Budget.MaxSteps > vs.prog.Profile.MaxLoopSteps {
			vs.addDiag(NewDiag(ErrBudget, a.Budget.Span, "actor %q budget MaxSteps (%d) exceeds profile ceiling (%d)", a.Name, a.Budget.MaxSteps, vs.prog.Profile.MaxLoopSteps))
		}
		vs.checkType(a.StateType, a.Span, "actor."+a.Name+".state", map[string]bool{})
		if a.MessageType != nil {
			vs.checkType(a.MessageType, a.Span, "actor."+a.Name+".message", map[string]bool{})
		}
		if a.ReplyType != nil {
			vs.checkType(a.ReplyType, a.Span, "actor."+a.Name+".reply", map[string]bool{})
		}
		if ok, reason := IsSerializable(vs.prog, a.StateType); !ok && vs.prog.Profile.RequireSerializableCheckpoints {
			vs.addDiag(NewDiag(ErrSerializable, a.Span, "actor %q state must be serializable: %s", a.Name, reason))
		}
		if a.InitExpr != nil {
			initCtx := &checkCtx{
				fn:          &FuncDecl{Name: a.Name + ".init", Effects: a.Effects, Return: a.StateType},
				vars:        make(map[string]*varBinding),
				labels:      make(map[string]bool),
				labelFrames: make(map[string]*repeatFrame),
			}
			it := vs.checkExpr(initCtx, a.InitExpr)
			if it != nil && a.StateType != nil && !vs.exprFitsType(a.InitExpr, it, a.StateType) {
				vs.addDiag(NewDiag(ErrType, a.InitExpr.Span, "actor %q init_expr type mismatch", a.Name).
					WithExpectedInferred(a.StateType.String(), it.String()))
			}
		}
		seenHandlers := make(map[string]bool, len(a.Handlers))
		for _, h := range a.Handlers {
			if h.Name != "" {
				if seenHandlers[h.Name] {
					vs.addDiag(NewDiag(ErrKind, h.Span, "duplicate handler %q on actor %q", h.Name, a.Name))
				}
				seenHandlers[h.Name] = true
			}
			vs.checkEffectRowValid(h.Effects, h.Span, "actor "+a.Name+" handler "+h.Name)
			if !h.Effects.SubsetOf(a.Effects) {
				vs.addDiag(NewDiag(ErrEffect, h.Span, "actor %q handler %q effects %s exceed actor effects %s", a.Name, h.Name, h.Effects.String(), a.Effects.String()))
			}
			if h.ParamType != nil {
				vs.checkType(h.ParamType, h.Span, "actor."+a.Name+"."+h.Name+".param", map[string]bool{})
			}
			if h.Body != nil {
				hCtx := &checkCtx{
					fn:          &FuncDecl{Name: a.Name + "." + h.Name, Effects: h.Effects},
					vars:        make(map[string]*varBinding),
					labels:      make(map[string]bool),
					labelFrames: make(map[string]*repeatFrame),
				}
				if a.StateType != nil && h.ParamName != "state" {
					hCtx.vars["state"] = &varBinding{id: vs.allocBindID(), typ: a.StateType, use: UseReusable, span: a.Span}
				}
				if h.ParamName != "" {
					hCtx.vars[h.ParamName] = &varBinding{id: vs.allocBindID(), typ: h.ParamType, use: vs.typeDiscipline(h.ParamType), span: h.Span}
				}
				vs.checkExpr(hCtx, h.Body)
				vs.checkUnconsumedLocalLinear(nil, hCtx)
			}
		}
	}
	seenSups := make(map[string]Span, len(vs.prog.Supervisors))
	for _, sp := range vs.prog.Supervisors {
		if sp.Name == "" {
			vs.addDiag(NewDiag(ErrKind, sp.Span, "supervisor must have a name"))
		} else if prev, dup := seenSups[sp.Name]; dup {
			vs.addDiag(NewDiag(ErrKind, sp.Span, "duplicate supervisor %q", sp.Name).WithRelated(prev, "previously declared here"))
		} else {
			seenSups[sp.Name] = sp.Span
		}
		if !isValidSupervisionStrategy(sp.Strategy) {
			vs.addDiag(NewDiag(ErrKind, sp.Span, "supervisor %q has invalid Strategy %q", sp.Name, sp.Strategy))
		}
		if sp.OnExhausted != "" && sp.OnExhausted != "fail" && sp.OnExhausted != "escalate" && sp.OnExhausted != "abstain" {
			vs.addDiag(NewDiag(ErrKind, sp.Span, "supervisor %q has invalid OnExhausted policy %q", sp.Name, sp.OnExhausted))
		}
		if sp.MaxRestarts == 0 || sp.WindowMS == 0 {
			vs.addDiag(NewDiag(ErrBound, sp.Span, "supervisor %q requires positive MaxRestarts and WindowMS", sp.Name))
		}
		for _, ch := range sp.Children {
			if vs.prog.LookupActor(ch.Actor) == nil {
				vs.addDiag(NewDiag(ErrScope, ch.Span, "supervisor %q child %q references undeclared actor %q", sp.Name, ch.Name, ch.Actor))
			}
			if !isValidRestartPolicy(ch.Restart) {
				vs.addDiag(NewDiag(ErrKind, ch.Span, "supervisor %q child %q has invalid RestartPolicy %q", sp.Name, ch.Name, ch.Restart))
			}
			if ch.ShutdownDeadlineMS == 0 {
				vs.addDiag(NewDiag(ErrBound, ch.Span, "supervisor %q child %q requires positive ShutdownDeadlineMS", sp.Name, ch.Name))
			}
			if ch.BudgetShare.MaxSteps > vs.prog.Profile.MaxLoopSteps {
				vs.addDiag(NewDiag(ErrBudget, ch.Span, "supervisor %q child %q BudgetShare.MaxSteps exceeds profile ceiling", sp.Name, ch.Name))
			}
		}
	}
}

func (vs *verifyState) verifyAppSpecs() {
	seenServices := make(map[string]Span, len(vs.prog.Services))
	for _, svc := range vs.prog.Services {
		if svc.Name == "" {
			vs.addDiag(NewDiag(ErrKind, svc.Span, "service declaration must have a name"))
		} else if prev, dup := seenServices[svc.Name]; dup {
			vs.addDiag(NewDiag(ErrKind, svc.Span, "duplicate service declaration %q", svc.Name).WithRelated(prev, "previously declared here"))
		} else {
			seenServices[svc.Name] = svc.Span
		}
		if svc.StoreRef != "" && vs.prog.LookupStore(svc.StoreRef) == nil {
			vs.addDiag(NewDiag(ErrScope, svc.Span, "service %q references undeclared store %q", svc.Name, svc.StoreRef))
		}
		if svc.Limits.MaxSteps > vs.prog.Profile.MaxLoopSteps {
			vs.addDiag(NewDiag(ErrBudget, svc.Limits.Span, "service %q limits MaxSteps exceeds profile ceiling", svc.Name))
		}
		seenRoutes := make(map[string]bool, len(svc.Routes))
		for _, r := range svc.Routes {
			vs.checkEffectRowValid(r.Effects, r.Span, "route "+r.Name)
			switch r.Method {
			case "GET", "POST", "PUT", "DELETE", "PATCH", "RPC":
			default:
				vs.addDiag(NewDiag(ErrProtocol, r.Span, "route %q has invalid HTTP/RPC method %q", r.Name, r.Method))
			}
			k := r.Method + " " + r.Path
			if seenRoutes[k] {
				vs.addDiag(NewDiag(ErrProtocol, r.Span, "duplicate route %q in service %q", k, svc.Name))
			}
			seenRoutes[k] = true
			if r.HandlerFn != "" && vs.prog.LookupFunc(r.HandlerFn) == nil {
				vs.addDiag(NewDiag(ErrScope, r.Span, "route %q references missing handler %q", r.Name, r.HandlerFn))
			}
			if r.InputType != nil {
				vs.checkType(r.InputType, r.Span, "route."+r.Name+".input", map[string]bool{})
			}
			if r.OutputType != nil {
				vs.checkType(r.OutputType, r.Span, "route."+r.Name+".output", map[string]bool{})
			}
			if r.ErrorType != nil {
				vs.checkType(r.ErrorType, r.Span, "route."+r.Name+".error", map[string]bool{})
			}
		}
	}
	for _, wf := range vs.prog.Workflows {
		if wf.InputType != nil {
			vs.checkType(wf.InputType, wf.Span, "workflow."+wf.Name+".input", map[string]bool{})
		}
		if wf.StateType != nil {
			vs.checkType(wf.StateType, wf.Span, "workflow."+wf.Name+".state", map[string]bool{})
		}
		if wf.OutputType != nil {
			vs.checkType(wf.OutputType, wf.Span, "workflow."+wf.Name+".output", map[string]bool{})
		}
		if wf.Checkpoint.StateType != nil {
			vs.checkType(wf.Checkpoint.StateType, wf.Checkpoint.Span, "workflow."+wf.Name+".checkpoint", map[string]bool{})
			if ok, reason := IsSerializable(vs.prog, wf.Checkpoint.StateType); !ok {
				vs.addDiag(NewDiag(ErrSerializable, wf.Checkpoint.Span, "workflow %q checkpoint state not serializable: %s", wf.Name, reason))
			}
		}
		for _, st := range wf.Steps {
			if st.Fn != "" && vs.prog.LookupFunc(st.Fn) == nil {
				vs.addDiag(NewDiag(ErrScope, st.Span, "workflow %q step %q references missing fn %q", wf.Name, st.Name, st.Fn))
			}
			if st.Compensator != "" && vs.prog.LookupEffect(st.Compensator) == nil && vs.prog.LookupFunc(st.Compensator) == nil {
				vs.addDiag(NewDiag(ErrScope, st.Span, "workflow %q step %q references missing compensator %q", wf.Name, st.Name, st.Compensator))
			}
			if st.Retry.MaxAttempts > 1 && !st.Retry.IdempotentOnly {
				vs.addDiag(NewDiag(ErrRetry, st.Span, "workflow %q step %q retries require IdempotentOnly=true", wf.Name, st.Name))
			}
		}
	}
	for _, store := range vs.prog.Stores {
		if !isValidStoreKind(store.Kind) {
			vs.addDiag(NewDiag(ErrKind, store.Span, "store %q has invalid StoreKind %q", store.Name, store.Kind))
		}
		entityNames := make(map[string]bool, len(store.Entities))
		for _, ent := range store.Entities {
			entityNames[ent.Name] = true
			if ent.MaxRecords == 0 {
				vs.addDiag(NewDiag(ErrBound, ent.Span, "store entity %s.%s requires positive MaxRecords", store.Name, ent.Name))
			}
			vs.checkType(ent.KeyType, ent.Span, "store."+store.Name+"."+ent.Name+".key", map[string]bool{})
			vs.checkType(ent.ValueType, ent.Span, "store."+store.Name+"."+ent.Name+".value", map[string]bool{})
			if !IsOrderedKey(vs.prog, ent.KeyType) {
				vs.addDiag(NewDiag(ErrType, ent.Span, "store entity %s.%s key must support deterministic ordering", store.Name, ent.Name))
			}
			if ok, reason := IsSerializable(vs.prog, ent.ValueType); !ok {
				vs.addDiag(NewDiag(ErrSerializable, ent.Span, "store entity %s.%s value not serializable: %s", store.Name, ent.Name, reason))
			}
		}
		for _, tx := range store.Transactions {
			if tx.MaxOps == 0 {
				vs.addDiag(NewDiag(ErrBound, tx.Span, "store transaction %s.%s requires positive MaxOps", store.Name, tx.Name))
			}
			for _, r := range tx.Reads {
				if !entityNames[r] {
					vs.addDiag(NewDiag(ErrScope, tx.Span, "store transaction %s.%s reads unknown entity %q", store.Name, tx.Name, r))
				}
			}
			for _, w := range tx.Writes {
				if !entityNames[w] {
					vs.addDiag(NewDiag(ErrScope, tx.Span, "store transaction %s.%s writes unknown entity %q", store.Name, tx.Name, w))
				}
			}
		}
		for _, mig := range store.Migrations {
			if !mig.RequiresHostApproval {
				vs.addDiag(NewDiag(ErrAuth, mig.Span, "store migration %s.%s must require explicit host approval", store.Name, mig.ID))
			}
		}
	}
	for _, pr := range vs.prog.Protocols {
		if len(pr.Roles) < 2 {
			vs.addDiag(NewDiag(ErrProtocol, pr.Span, "protocol %q requires at least 2 roles", pr.Name))
		}
		if pr.InitialState == "" || len(pr.Terminals) == 0 {
			vs.addDiag(NewDiag(ErrProtocol, pr.Span, "protocol %q requires InitialState and at least one Terminal", pr.Name))
		}
		roles := make(map[string]bool, len(pr.Roles))
		for _, r := range pr.Roles {
			roles[r] = true
		}
		for _, tr := range pr.Transitions {
			if !roles[tr.Sender] || !roles[tr.Receiver] {
				vs.addDiag(NewDiag(ErrProtocol, tr.Span, "protocol %q transition %s->%s uses undeclared role", pr.Name, tr.Sender, tr.Receiver))
			}
			if tr.PayloadType != nil {
				vs.checkType(tr.PayloadType, tr.Span, "protocol."+pr.Name+"."+tr.MessageName, map[string]bool{})
			}
		}
	}
	for _, cli := range vs.prog.CLIs {
		for _, cmd := range cli.Commands {
			if cmd.HandlerFn != "" && vs.prog.LookupFunc(cmd.HandlerFn) == nil {
				vs.addDiag(NewDiag(ErrScope, cmd.Span, "CLI %q command %q references missing handler %q", cli.Name, cmd.Name, cmd.HandlerFn))
			}
			for _, arg := range cmd.Args {
				if arg.Type != nil {
					vs.checkType(arg.Type, arg.Span, "cli."+cli.Name+"."+cmd.Name+"."+arg.Name, map[string]bool{})
				}
			}
			for _, fl := range cmd.Flags {
				if fl.Type != nil {
					vs.checkType(fl.Type, fl.Span, "cli."+cli.Name+"."+cmd.Name+"."+fl.Name, map[string]bool{})
				}
			}
		}
	}
	for _, cl := range vs.prog.Clients {
		if cl.TargetService != "" && vs.prog.LookupService(cl.TargetService) == nil {
			vs.addDiag(NewDiag(ErrScope, cl.Span, "client %q references undeclared service %q", cl.Name, cl.TargetService))
		}
		for _, ep := range cl.Endpoints {
			if ep.InputType != nil {
				vs.checkType(ep.InputType, ep.Span, "client."+cl.Name+"."+ep.Name+".input", map[string]bool{})
			}
			if ep.OutputType != nil {
				vs.checkType(ep.OutputType, ep.Span, "client."+cl.Name+"."+ep.Name+".output", map[string]bool{})
			}
			if ep.ErrorType != nil {
				vs.checkType(ep.ErrorType, ep.Span, "client."+cl.Name+"."+ep.Name+".error", map[string]bool{})
			}
			if ep.Retry.MaxAttempts > 1 && !ep.Retry.IdempotentOnly {
				vs.addDiag(NewDiag(ErrRetry, ep.Span, "client %q endpoint %q retries require IdempotentOnly=true", cl.Name, ep.Name))
			}
		}
	}
	for _, ui := range vs.prog.UIs {
		comps := make(map[string]bool, len(ui.Components))
		for _, c := range ui.Components {
			if c.Name != "" {
				if comps[c.Name] {
					vs.addDiag(NewDiag(ErrKind, c.Span, "duplicate UI component %q in %q", c.Name, ui.Name))
				}
				comps[c.Name] = true
			}
		}
		compEdges := make(map[string][]string, len(ui.Components))
		for _, c := range ui.Components {
			if c.StateType != nil {
				vs.checkType(c.StateType, c.Span, "ui."+ui.Name+"."+c.Name+".state", map[string]bool{})
			}
			if c.EventType != nil {
				vs.checkType(c.EventType, c.Span, "ui."+ui.Name+"."+c.Name+".event", map[string]bool{})
			}
			for _, prop := range c.Props {
				vs.checkType(prop.Type, prop.Span, "ui."+ui.Name+"."+c.Name+".prop."+prop.Name, map[string]bool{})
			}
			if c.InitExpr != nil {
				uCtx := &checkCtx{fn: &FuncDecl{Name: ui.Name + "." + c.Name + ".init"}, vars: make(map[string]*varBinding), labels: make(map[string]bool), labelFrames: make(map[string]*repeatFrame)}
				it := vs.checkExpr(uCtx, c.InitExpr)
				if it != nil && c.StateType != nil && !vs.exprFitsType(c.InitExpr, it, c.StateType) {
					vs.addDiag(NewDiag(ErrType, c.InitExpr.Span, "UI component %q init_expr type mismatch", c.Name).
						WithExpectedInferred(c.StateType.String(), it.String()))
				}
			}
			for _, d := range c.Derived {
				if d.ResultType != nil {
					vs.checkType(d.ResultType, d.Span, "ui."+ui.Name+"."+c.Name+".derived."+d.Name, map[string]bool{})
				}
				if d.Expr != nil {
					dCtx := &checkCtx{fn: &FuncDecl{Name: ui.Name + "." + c.Name + ".derived." + d.Name}, vars: make(map[string]*varBinding), labels: make(map[string]bool), labelFrames: make(map[string]*repeatFrame)}
					if c.StateType != nil {
						dCtx.vars["state"] = &varBinding{id: vs.allocBindID(), typ: c.StateType, use: UseReusable, span: c.Span}
					}
					dt := vs.checkExpr(dCtx, d.Expr)
					if dt != nil && d.ResultType != nil && !vs.exprFitsType(d.Expr, dt, d.ResultType) {
						vs.addDiag(NewDiag(ErrType, d.Expr.Span, "UI derived %q type mismatch", d.Name).
							WithExpectedInferred(d.ResultType.String(), dt.String()))
					}
				}
			}
			if !ui.Interactive && len(c.Handlers) > 0 {
				vs.addDiag(NewDiag(ErrEffect, c.Span, "static SSR UI %q cannot declare interactive event handlers on component %q", ui.Name, c.Name))
			}
			for _, h := range c.Handlers {
				vs.checkEffectRowValid(h.Effects, h.Span, "UI handler "+c.Name+"."+h.EventName)
				if h.ParamType != nil {
					vs.checkType(h.ParamType, h.Span, "ui."+ui.Name+"."+c.Name+".handler."+h.EventName, map[string]bool{})
				}
				if h.Body != nil {
					hCtx := &checkCtx{fn: &FuncDecl{Name: ui.Name + "." + c.Name + "." + h.EventName, Effects: h.Effects}, vars: make(map[string]*varBinding), labels: make(map[string]bool), labelFrames: make(map[string]*repeatFrame)}
					if c.StateType != nil && h.ParamName != "state" {
						hCtx.vars["state"] = &varBinding{id: vs.allocBindID(), typ: c.StateType, use: UseReusable, span: c.Span}
					}
					if h.ParamName != "" {
						hCtx.vars[h.ParamName] = &varBinding{id: vs.allocBindID(), typ: h.ParamType, use: vs.typeDiscipline(h.ParamType), span: h.Span}
					}
					vs.checkExpr(hCtx, h.Body)
					vs.checkUnconsumedLocalLinear(nil, hCtx)
				}
			}
			var refComps []string
			vs.verifyVNode(ui.Name, ui.Interactive, c.StateType, comps, c.View, nil, &refComps)
			if c.Name != "" && len(refComps) > 0 {
				compEdges[c.Name] = refComps
			}
		}
		vs.verifyUICompCycles(ui, compEdges)
		for _, rt := range ui.Routes {
			if rt.Component != "" && !comps[rt.Component] {
				vs.addDiag(NewDiag(ErrScope, rt.Span, "UI %q route %q references missing component %q", ui.Name, rt.Path, rt.Component))
			}
		}
		if ui.RootComponent != "" && !comps[ui.RootComponent] {
			vs.addDiag(NewDiag(ErrScope, ui.Span, "UI %q missing root component %q", ui.Name, ui.RootComponent))
		}
		if !ui.Interactive && len(ui.Streams) > 0 {
			vs.addDiag(NewDiag(ErrEffect, ui.Streams[0].Span, "static SSR UI %q forbids stream subscriptions without Interactive=true", ui.Name))
		}
		for _, st := range ui.Streams {
			if st.QueueLimit == 0 {
				vs.addDiag(NewDiag(ErrBound, st.Span, "UI stream %q requires positive QueueLimit", st.Name))
			}
			if st.Transport != StreamSSE && st.Transport != StreamWS {
				vs.addDiag(NewDiag(ErrProtocol, st.Span, "UI stream %q invalid transport %q", st.Name, st.Transport))
			}
			if st.EventType != nil {
				vs.checkType(st.EventType, st.Span, "ui."+ui.Name+".stream."+st.Name, map[string]bool{})
			}
		}
	}
	gens := make(map[string]bool, len(vs.prog.Generators))
	for _, g := range vs.prog.Generators {
		gens[g.Name] = true
		if g.MaxLen < g.MinLen || g.MaxInt < g.MinInt {
			vs.addDiag(NewDiag(ErrBound, g.Span, "generator %q has inverted min/max bounds", g.Name))
		}
		if g.OutputType != nil {
			vs.checkType(g.OutputType, g.Span, "generator."+g.Name, map[string]bool{})
		}
	}
	for _, prop := range vs.prog.Properties {
		if prop.MaxCases <= 0 {
			vs.addDiag(NewDiag(ErrBound, prop.Span, "property %q requires positive MaxCases", prop.Name))
		}
		pCtx := &checkCtx{fn: &FuncDecl{Name: "property:" + prop.Name}, vars: make(map[string]*varBinding), labels: make(map[string]bool), labelFrames: make(map[string]*repeatFrame)}
		for _, q := range prop.Quantifiers {
			if q.Generator != "" && !gens[q.Generator] {
				vs.addDiag(NewDiag(ErrScope, q.Span, "property %q quantifier %q references undeclared generator %q", prop.Name, q.Name, q.Generator))
			}
			if q.Type != nil {
				vs.checkType(q.Type, q.Span, "property."+prop.Name+"."+q.Name, map[string]bool{})
			}
			if q.Name != "" {
				pCtx.vars[q.Name] = &varBinding{id: vs.allocBindID(), typ: q.Type, use: UseReusable, span: q.Span}
			}
		}
		if prop.Precondition != nil {
			pt := vs.checkExpr(pCtx, prop.Precondition)
			if pt != nil && vs.resolveType(pt).Kind != TypeBool {
				vs.addDiag(NewDiag(ErrType, prop.Precondition.Span, "property %q precondition must be Bool, got %s", prop.Name, pt))
			}
		}
		if prop.Invariant == nil {
			vs.addDiag(NewDiag(ErrType, prop.Span, "property %q requires non-nil Invariant expression", prop.Name))
		} else {
			it := vs.checkExpr(pCtx, prop.Invariant)
			if it != nil && vs.resolveType(it).Kind != TypeBool {
				vs.addDiag(NewDiag(ErrType, prop.Invariant.Span, "property %q invariant must be Bool, got %s", prop.Name, it))
			}
		}
	}
	for _, sc := range vs.prog.Scenarios {
		if sc.EntryFn != "" && vs.prog.LookupFunc(sc.EntryFn) == nil && vs.prog.StateMachine == nil {
			vs.addDiag(NewDiag(ErrScope, sc.Span, "scenario %q references missing EntryFn %q", sc.Name, sc.EntryFn))
		}
		sCtx := &checkCtx{fn: &FuncDecl{Name: "scenario:" + sc.Name}, vars: make(map[string]*varBinding), labels: make(map[string]bool), labelFrames: make(map[string]*repeatFrame)}
		for _, ev := range sc.Events {
			if ev.Payload != nil {
				vs.checkExpr(sCtx, ev.Payload)
			}
		}
		for _, as := range sc.Assertions {
			if as.Expr == nil {
				vs.addDiag(NewDiag(ErrType, as.Span, "scenario %q assertion %q requires non-nil Expr", sc.Name, as.Name))
				continue
			}
			at := vs.checkExpr(sCtx, as.Expr)
			if at != nil && vs.resolveType(at).Kind != TypeBool {
				vs.addDiag(NewDiag(ErrType, as.Expr.Span, "scenario %q assertion %q must be Bool, got %s", sc.Name, as.Name, at))
			}
		}
	}
}

func (vs *verifyState) verifyUICompCycles(ui UISpec, edges map[string][]string) {
	state := make(map[string]int, len(ui.Components))
	var dfs func(name string)
	dfs = func(name string) {
		state[name] = 1
		deps := append([]string(nil), edges[name]...)
		sort.Strings(deps)
		for _, dep := range deps {
			if state[dep] == 1 {
				vs.addDiag(NewDiag(ErrRecur, ui.Span, "UI %q has cyclic component render reference involving %q", ui.Name, dep))
			} else if state[dep] == 0 {
				dfs(dep)
			}
		}
		state[name] = 2
	}
	names := make([]string, 0, len(ui.Components))
	for _, c := range ui.Components {
		if c.Name != "" {
			names = append(names, c.Name)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		if state[n] == 0 {
			dfs(n)
		}
	}
}

func (vs *verifyState) verifyVNode(uiName string, interactive bool, stateT *Type, comps map[string]bool, n *VNodeSpec, extraVars map[string]*Type, refComps *[]string) {
	if n == nil {
		return
	}
	if vs.vnodeDepth >= maxVerifyDepth {
		vs.addDiag(NewDiag(ErrLimit, n.Span, "UI VNode nesting depth exceeds limit %d", maxVerifyDepth))
		return
	}
	if vs.activeVNodes[n] {
		vs.addDiag(NewDiag(ErrRecur, n.Span, "cyclic UI VNode pointer reference"))
		return
	}
	vs.activeVNodes[n] = true
	vs.vnodeDepth++
	defer func() {
		vs.vnodeDepth--
		delete(vs.activeVNodes, n)
	}()

	if !isValidVNodeKind(n.Kind) {
		vs.addDiag(NewDiag(ErrKind, n.Span, "invalid UI VNode kind %q", n.Kind))
	}
	if n.Kind == VNodeComponent && n.Component != "" {
		if !comps[n.Component] {
			vs.addDiag(NewDiag(ErrScope, n.Span, "UI %q references unknown component %q", uiName, n.Component))
		}
		if refComps != nil {
			*refComps = append(*refComps, n.Component)
		}
	}
	if !interactive && len(n.Events) > 0 {
		vs.addDiag(NewDiag(ErrEffect, n.Span, "static SSR node %q cannot bind interactive events", n.Kind))
	}
	vCtx := &checkCtx{fn: &FuncDecl{Name: "ui:view"}, vars: make(map[string]*varBinding), labels: make(map[string]bool), labelFrames: make(map[string]*repeatFrame)}
	if stateT != nil {
		vCtx.vars["state"] = &varBinding{id: vs.allocBindID(), typ: stateT, use: UseReusable, span: n.Span}
	}
	for k, vt := range extraVars {
		vCtx.vars[k] = &varBinding{id: vs.allocBindID(), typ: vt, use: UseReusable, span: n.Span}
	}
	if n.Cond != nil {
		ct := vs.checkExpr(vCtx, n.Cond)
		if rct := vs.resolveType(ct); ct != nil && (rct == nil || rct.Kind != TypeBool) {
			vs.addDiag(NewDiag(ErrType, n.Cond.Span, "UI node condition must be Bool, got %s", ct))
		}
	}
	if n.Expr != nil {
		vs.checkExpr(vCtx, n.Expr)
	}
	if len(n.Attrs) > 0 {
		keys := make([]string, 0, len(n.Attrs))
		for k := range n.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if n.Attrs[k] != nil {
				vs.checkExpr(vCtx, n.Attrs[k])
			}
		}
	}
	childVars := extraVars
	hasChildItemVar := false
	if n.ItemsExpr != nil {
		itemsT := vs.checkExpr(vCtx, n.ItemsExpr)
		if rItems := vs.resolveType(itemsT); itemsT != nil && (rItems == nil || rItems.Kind != TypeSeq) {
			vs.addDiag(NewDiag(ErrType, n.ItemsExpr.Span, "UI items_expr must return Seq, got %s", itemsT))
		} else if rItems != nil && n.ItemVar != "" {
			nextVars := make(map[string]*Type, len(extraVars)+1)
			for k, v := range extraVars {
				nextVars[k] = v
			}
			nextVars[n.ItemVar] = rItems.Elem
			childVars = nextVars
			hasChildItemVar = true
		}
	}
	if n.KeyExpr != nil {
		keyCtx := vCtx
		if hasChildItemVar {
			keyCtx = vCtx.clone()
			for k, vt := range childVars {
				keyCtx.vars[k] = &varBinding{id: vs.allocBindID(), typ: vt, use: UseReusable, span: n.Span}
			}
		}
		vs.checkExpr(keyCtx, n.KeyExpr)
	}
	var vlVars map[string]*Type
	if n.VirtualList != nil {
		if n.VirtualList.MaxItems == 0 || n.VirtualList.ItemHeightPX == 0 {
			vs.addDiag(NewDiag(ErrBound, n.VirtualList.Span, "virtual_list requires positive MaxItems and ItemHeightPX"))
		}
		vlVars = extraVars
		if n.VirtualList.ItemsExpr != nil {
			itemsT := vs.checkExpr(vCtx, n.VirtualList.ItemsExpr)
			if rItems := vs.resolveType(itemsT); itemsT != nil && (rItems == nil || rItems.Kind != TypeSeq) {
				vs.addDiag(NewDiag(ErrType, n.VirtualList.ItemsExpr.Span, "virtual_list items_expr must return Seq, got %s", itemsT))
			} else if rItems != nil && n.VirtualList.ItemVar != "" {
				nextVars := make(map[string]*Type, len(extraVars)+1)
				for k, v := range extraVars {
					nextVars[k] = v
				}
				nextVars[n.VirtualList.ItemVar] = rItems.Elem
				vlVars = nextVars
			}
		}
		if n.VirtualList.KeyExpr != nil {
			keyCtx := vCtx.clone()
			for k, vt := range vlVars {
				keyCtx.vars[k] = &varBinding{id: vs.allocBindID(), typ: vt, use: UseReusable, span: n.VirtualList.Span}
			}
			vs.checkExpr(keyCtx, n.VirtualList.KeyExpr)
		}
	}
	if n.Table != nil {
		if n.Table.MaxRows == 0 {
			vs.addDiag(NewDiag(ErrBound, n.Table.Span, "table requires positive MaxRows"))
		}
		if n.Table.RowsExpr != nil {
			rt := vs.checkExpr(vCtx, n.Table.RowsExpr)
			if rr := vs.resolveType(rt); rt != nil && (rr == nil || rr.Kind != TypeSeq) {
				vs.addDiag(NewDiag(ErrType, n.Table.RowsExpr.Span, "table rows_expr must return Seq, got %s", rt))
			}
		}
	}
	if n.Dialog != nil && n.Dialog.OpenExpr != nil {
		ot := vs.checkExpr(vCtx, n.Dialog.OpenExpr)
		if rot := vs.resolveType(ot); ot != nil && (rot == nil || rot.Kind != TypeBool) {
			vs.addDiag(NewDiag(ErrType, n.Dialog.OpenExpr.Span, "dialog open_expr must be Bool, got %s", ot))
		}
	}
	if n.Form != nil {
		for _, f := range n.Form.Fields {
			if f.ValueType != nil {
				vs.checkType(f.ValueType, f.Span, "form.field."+f.Name, map[string]bool{})
			}
		}
	}
	if n.SVG != nil && n.SVG.MaxElements == 0 {
		vs.addDiag(NewDiag(ErrBound, n.SVG.Span, "svg requires positive MaxElements"))
	}
	if n.Canvas != nil {
		if n.Canvas.MaxOps == 0 {
			vs.addDiag(NewDiag(ErrBound, n.Canvas.Span, "canvas requires positive MaxOps"))
		}
		if n.Canvas.DrawExpr != nil {
			vs.checkExpr(vCtx, n.Canvas.DrawExpr)
		}
	}
	for _, ch := range n.Children {
		vs.verifyVNode(uiName, interactive, stateT, comps, ch, childVars, refComps)
	}
	for _, ch := range n.Else {
		vs.verifyVNode(uiName, interactive, stateT, comps, ch, extraVars, refComps)
	}
	if n.Dialog != nil {
		for _, ch := range n.Dialog.Children {
			vs.verifyVNode(uiName, interactive, stateT, comps, ch, extraVars, refComps)
		}
	}
	if n.SVG != nil {
		for _, ch := range n.SVG.Elements {
			vs.verifyVNode(uiName, interactive, stateT, comps, ch, extraVars, refComps)
		}
	}
	if n.VirtualList != nil && n.VirtualList.Template != nil {
		vs.verifyVNode(uiName, interactive, stateT, comps, n.VirtualList.Template, vlVars, refComps)
	}
}
