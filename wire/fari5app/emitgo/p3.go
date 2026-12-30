package emitgo

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (e *emitter) emitActorDecl(act *ir.ActorDecl) {
	f5ctx := e.useImport("f5ctx", "context")
	f5fmt := e.useImport("f5fmt", "fmt")
	msgT := act.MessageType
	if msgT == nil {
		msgT = ir.TUnit()
	}
	repT := act.ReplyType
	if repT == nil {
		repT = ir.TUnit()
	}
	stateGo := e.goType(act.StateType)
	msgGo := e.goType(msgT)
	repGo := e.goType(repT)
	spawnFn := "f5Spawn_" + e.actorNames[act.Name]

	var b strings.Builder
	fmt.Fprintf(&b, "func %s(rt *f5Runtime, initState %s, epoch uint64, onExit func(error)) F5ActorRef[%s, %s] {\n",
		spawnFn, stateGo, msgGo, repGo)
	b.WriteString("\tif rt == nil { rt = newF5Runtime(nil) }\n")
	fmt.Fprintf(&b, "\tif rt.shared.maxActors > 0 && rt.shared.actorCount.Load() >= rt.shared.maxActors { panic(F5TrapError{Code: %q, Message: \"max actors exceeded\"}) }\n", string(ir.ErrLimit))
	b.WriteString("\trt.shared.actorCount.Add(1)\n")
	fmt.Fprintf(&b, "\t_, actCancel := %s.WithCancel(rt.ctx)\n", f5ctx)
	fmt.Fprintf(&b, "\th := newF5ActorHandle[%s, %s](%d, %q, %v, epoch, actCancel)\n",
		msgGo, repGo, act.MailboxLimit, string(act.Backpressure), act.RestartEpochPin)
	fmt.Fprintf(&b, "\tref := F5ActorRef[%s, %s]{ID: rt.nextTicketID(), Epoch: epoch, Actor: %q, handle: h}\n", msgGo, repGo, act.Name)
	b.WriteString("\trt.shared.wg.Add(1)\n\tgo func() {\n\t\tdefer rt.shared.wg.Done()\n")
	b.WriteString("\t\tvar exitErr error\n\t\tdefer func() {\n\t\t\tif r := recover(); r != nil {\n")
	fmt.Fprintf(&b, "\t\t\t\texitErr = %s.Errorf(\"actor %s panic: %%v\", r)\n\t\t\t}\n", f5fmt, act.Name)
	b.WriteString("\t\t\th.Close()\n\t\t\trt.shared.actorCount.Add(-1)\n")
	b.WriteString("\t\t\tif onExit != nil { onExit(exitErr) }\n\t\t}()\n")
	fmt.Fprintf(&b, "\t\tstate := initState\n\t\t_ = state\n")
	b.WriteString("\t\tf5rt := rt\n\t\t_ = f5rt\n")
	b.WriteString("\t\tfor {\n\t\t\tit, ok := h.Dequeue()\n\t\t\tif !ok { return }\n")
	b.WriteString("\t\t\tvar repVal " + repGo + "\n\t\t\tvar repErr error\n")
	b.WriteString("\t\t\tfunc() {\n\t\t\t\tdefer func() {\n")
	b.WriteString("\t\t\t\t\tif r := recover(); r != nil {\n")
	fmt.Fprintf(&b, "\t\t\t\t\t\trepErr = %s.Errorf(\"%%v\", r)\n", f5fmt)
	b.WriteString("\t\t\t\t\t\tif it.reply != nil { it.reply <- f5ActorReply[" + repGo + "]{err: repErr} }\n")
	b.WriteString("\t\t\t\t\t\tpanic(r)\n\t\t\t\t\t}\n\t\t\t\t}()\n")
	b.WriteString("\t\t\t\t_msg := it.msg\n\t\t\t\t_ = _msg\n")
	e.emitActorHandlerDispatch(&b, act, stateGo, repT)
	b.WriteString("\t\t\t}()\n")
	b.WriteString("\t\t\tif it.reply != nil { it.reply <- f5ActorReply[" + repGo + "]{val: repVal, err: repErr} }\n")
	b.WriteString("\t\t\tselect { case h.readyNotify <- repVal: default: }\n")
	b.WriteString("\t\t}\n\t}()\n\treturn ref\n}\n\n")

	if act.Export {
		expSpawn := e.allocTopName("Spawn"+e.actorNames[act.Name], true)
		fmt.Fprintf(&b, "func %s(initState %s) F5ActorRef[%s, %s] { return %s(nil, initState, 1, nil) }\n\n",
			expSpawn, stateGo, msgGo, repGo, spawnFn)
	}

	e.p2p3Buf.WriteString(b.String())
}

func (e *emitter) emitActorHandlerDispatch(b *strings.Builder, act *ir.ActorDecl, stateGo string, repT *ir.Type) {
	if len(act.Handlers) == 0 {
		return
	}
	rMsg := e.resolveAlias(act.MessageType)
	var cMeta map[string]choiceVariantMeta
	if rMsg != nil && rMsg.Kind == ir.TypeChoice {
		cMeta = e.choiceMeta[e.canonicalTypeKey(rMsg)]
	}
	emitOne := func(h ir.ActorHandler, tag string) {
		hScope := newLexScope(nil)
		b.WriteString("\t\t\t\t\tf5Depth := 0\n\t\t\t\t\t_ = f5Depth\n")
		sb := hScope.declare(e, "state", act.StateType, true)
		fmt.Fprintf(b, "\t\t\t\t\tvar %s %s = state\n\t\t\t\t\t_ = %s\n", sb.goVar, stateGo, sb.goVar)
		if h.ParamName != "" && h.ParamName != "state" {
			pb := hScope.declare(e, h.ParamName, h.ParamType, false)
			pGo := e.goType(h.ParamType)
			rPT := e.resolveAlias(h.ParamType)
			switch {
			case rPT == nil || rPT.Kind == ir.TypeUnit:
				e.useHelper("unit")
				fmt.Fprintf(b, "\t\t\t\t\tvar %s %s = F5Unit{}\n", pb.goVar, pGo)
			case rMsg != nil && rMsg.Kind == ir.TypeChoice && e.canonicalTypeKey(h.ParamType) != e.canonicalTypeKey(act.MessageType):
				vm, ok := cMeta[tag]
				fmt.Fprintf(b, "\t\t\t\t\tvar %s %s\n", pb.goVar, pGo)
				if ok && vm.PayloadStruct != "" {
					switch {
					case len(vm.Fields) == 1 && e.canonicalTypeKey(h.ParamType) == e.canonicalTypeKey(vm.Fields[0].Type):
						fGo := vm.FieldGo[vm.Fields[0].Name]
						fmt.Fprintf(b, "\t\t\t\t\tif _msg.%s != nil { %s = _msg.%s.%s }\n", vm.GoField, pb.goVar, vm.GoField, fGo)
					case rPT.Kind == ir.TypeTuple && len(rPT.Elems) == len(vm.Fields):
						e.tupleArities[len(vm.Fields)] = true
						var fInits []string
						for idx, vf := range vm.Fields {
							fInits = append(fInits, fmt.Sprintf("F%d: _msg.%s.%s", idx, vm.GoField, vm.FieldGo[vf.Name]))
						}
						fmt.Fprintf(b, "\t\t\t\t\tif _msg.%s != nil { %s = %s{%s} }\n", vm.GoField, pb.goVar, pGo, strings.Join(fInits, ", "))
					case rPT.Kind == ir.TypeRecord:
						rfMap := e.recordFields[e.canonicalTypeKey(rPT)]
						var fInits []string
						for _, vf := range vm.Fields {
							if dstF, has := rfMap[vf.Name]; has {
								fInits = append(fInits, fmt.Sprintf("%s: _msg.%s.%s", dstF, vm.GoField, vm.FieldGo[vf.Name]))
							}
						}
						fmt.Fprintf(b, "\t\t\t\t\tif _msg.%s != nil { %s = %s{%s} }\n", vm.GoField, pb.goVar, pGo, strings.Join(fInits, ", "))
					default:
						fmt.Fprintf(b, "\t\t\t\t\t_ = _msg.%s\n", vm.GoField)
					}
				}
			default:
				fmt.Fprintf(b, "\t\t\t\t\tvar %s %s = _msg\n", pb.goVar, pGo)
			}
			fmt.Fprintf(b, "\t\t\t\t\t_ = %s\n", pb.goVar)
		}
		if h.Body != nil {
			ec := &exprCompiler{em: e, fn: &ir.FuncDecl{Name: act.Name + "." + h.Name, Effects: act.Effects, Return: repT}, retType: repT, hasRT: true, out: b}
			bt := ec.exprType(hScope, h.Body)
			resV := fmt.Sprintf("_hRes_%d", e.allocID())
			fmt.Fprintf(b, "\t\t\t\t\tvar %s %s\n", resV, e.goType(bt))
			_ = ec.emitExprTo(hScope, resV, h.Body, bt)
			rbt := e.resolveAlias(bt)
			valExpr := resV
			valT := rbt
			if rbt != nil && rbt.Kind == ir.TypeResult {
				e.useHelper("trap")
				fmt.Fprintf(b, "\t\t\t\t\tif !%s.Ok { panic(F5TrapError{Code: %q, Message: %q}) }\n",
					resV, string(ir.ErrProtocol), fmt.Sprintf("actor %s handler %s returned Err", act.Name, h.Name))
				valExpr = resV + ".Val"
				valT = e.resolveAlias(rbt.Elem)
			}
			if valT != nil && valT.Kind == ir.TypeTuple && len(valT.Elems) == 2 && e.canonicalTypeKey(valT.Elems[0]) == e.canonicalTypeKey(act.StateType) {
				fmt.Fprintf(b, "\t\t\t\t\t%s = %s.F0\n\t\t\t\t\trepVal = %s.F1\n", sb.goVar, valExpr, valExpr)
			} else if valT != nil && e.canonicalTypeKey(valT) == e.canonicalTypeKey(act.StateType) && e.canonicalTypeKey(valT) == e.canonicalTypeKey(repT) {
				fmt.Fprintf(b, "\t\t\t\t\t%s = %s\n\t\t\t\t\trepVal = %s\n", sb.goVar, valExpr, valExpr)
			} else if valT != nil && e.canonicalTypeKey(valT) == e.canonicalTypeKey(repT) {
				fmt.Fprintf(b, "\t\t\t\t\trepVal = %s\n", valExpr)
			} else if valT != nil && e.canonicalTypeKey(valT) == e.canonicalTypeKey(act.StateType) {
				fmt.Fprintf(b, "\t\t\t\t\t%s = %s\n", sb.goVar, valExpr)
			} else if valT != nil && valT.Kind != ir.TypeUnit && valT.Kind != ir.TypeNever {
				e.diags.Add(ir.NewDiag(ir.ErrTarget, h.Span, "actor %s handler %s has unsupported return type %s", act.Name, h.Name, valT.Kind))
			}
		}
		fmt.Fprintf(b, "\t\t\t\t\tstate = %s\n", sb.goVar)
	}

	if len(act.Handlers) > 1 && rMsg != nil && rMsg.Kind == ir.TypeChoice {
		b.WriteString("\t\t\t\tswitch _msg.Tag {\n")
		for _, h := range act.Handlers {
			tag := h.MessageName
			if tag == "" {
				tag = h.Name
			}
			fmt.Fprintf(b, "\t\t\t\tcase %q:\n", tag)
			emitOne(h, tag)
		}
		b.WriteString("\t\t\t\t}\n")
		return
	}
	tag0 := act.Handlers[0].MessageName
	if tag0 == "" {
		tag0 = act.Handlers[0].Name
	}
	emitOne(act.Handlers[0], tag0)
}

func (e *emitter) emitSupervisorDecl(sup *ir.SupervisorSpec) {
	f5ctx := e.useImport("f5ctx", "context")
	f5sync := e.useImport("f5sync", "sync")
	f5time := e.useImport("f5time", "time")
	f5fmt := e.useImport("f5fmt", "fmt")

	supGo := e.supNames[sup.Name]
	var b strings.Builder
	fmt.Fprintf(&b, "type %s struct {\n", supGo)
	fmt.Fprintf(&b, "\tmu        %s.Mutex\n", f5sync)
	fmt.Fprintf(&b, "\trt        *f5Runtime\n")
	fmt.Fprintf(&b, "\tctx       %s.Context\n", f5ctx)
	fmt.Fprintf(&b, "\tcancel    %s.CancelFunc\n", f5ctx)
	fmt.Fprintf(&b, "\tEpoch       uint64\n")
	fmt.Fprintf(&b, "\tchildEpochs []uint64\n")
	fmt.Fprintf(&b, "\tchildGen    []uint64\n")
	fmt.Fprintf(&b, "\tRestarts  []%s.Time\n", f5time)
	fmt.Fprintf(&b, "\tExhausted bool\n")
	fmt.Fprintf(&b, "\tErr       error\n")
	for _, ch := range sup.Children {
		act := e.prog.LookupActor(ch.Actor)
		fmt.Fprintf(&b, "\tref_%s F5ActorRef[%s, %s]\n", toSafeFrag(ch.Name), e.goType(act.MessageType), e.goType(act.ReplyType))
	}
	b.WriteString("}\n\n")

	fmt.Fprintf(&b, "func Start%s(ctx %s.Context, host F5EffectHost) *%s {\n", supGo, f5ctx, supGo)
	fmt.Fprintf(&b, "\tsctx, scancel := %s.WithCancel(ctx)\n", f5ctx)
	fmt.Fprintf(&b, "\ts := &%s{rt: newF5Runtime(host), ctx: sctx, cancel: scancel, Epoch: 1, childEpochs: make([]uint64, %d), childGen: make([]uint64, %d)}\n", supGo, len(sup.Children), len(sup.Children))
	b.WriteString("\ts.rt.ctx = sctx\n\ts.mu.Lock()\n")
	for i := range sup.Children {
		fmt.Fprintf(&b, "\ts.startChildLocked(%d)\n", i)
	}
	b.WriteString("\ts.mu.Unlock()\n\treturn s\n}\n\n")

	fmt.Fprintf(&b, "func (s *%s) startChildLocked(idx int) {\n\tepoch := s.Epoch\n\ts.childEpochs[idx] = epoch\n\ts.childGen[idx]++\n\tgen := s.childGen[idx]\n\tswitch idx {\n", supGo)
	for i, ch := range sup.Children {
		act := e.prog.LookupActor(ch.Actor)
		spawnFn := "f5Spawn_" + e.actorNames[act.Name]
		fmt.Fprintf(&b, "\tcase %d:\n", i)
		ec := &exprCompiler{em: e, fn: &ir.FuncDecl{Name: act.Name + ".init", Effects: act.Effects, Return: act.StateType}, hasRT: true, out: &b}
		b.WriteString("\t\tf5rt := s.rt\n\t\t_ = f5rt\n\t\tf5Depth := 0\n\t\t_ = f5Depth\n")
		initV := e.zeroExpr(act.StateType)
		if act.InitExpr != nil {
			iv, _ := ec.emitExpr(newLexScope(nil), act.InitExpr)
			initV = iv
		}
		fmt.Fprintf(&b, "\t\ts.ref_%s = %s(s.rt, %s, epoch, func(exitErr error) { s.onChildExit(%d, epoch, gen, exitErr) })\n",
			toSafeFrag(ch.Name), spawnFn, initV, i)
	}
	b.WriteString("\t}\n}\n\n")

	fmt.Fprintf(&b, "func (s *%s) stopChildLocked(idx int) {\n\ts.childGen[idx]++\n\tswitch idx {\n", supGo)
	for i, ch := range sup.Children {
		fmt.Fprintf(&b, "\tcase %d:\n\t\ts.ref_%s.Cancel()\n", i, toSafeFrag(ch.Name))
	}
	b.WriteString("\t}\n}\n\n")

	fmt.Fprintf(&b, "func (s *%s) onChildExit(idx int, childEpoch uint64, childGen uint64, exitErr error) {\n", supGo)
	b.WriteString("\ts.mu.Lock()\n\tdefer s.mu.Unlock()\n")
	b.WriteString("\tif s.ctx.Err() != nil || s.Exhausted || childEpoch != s.childEpochs[idx] || childGen != s.childGen[idx] { return }\n")
	b.WriteString("\tvar policy string\n\tswitch idx {\n")
	for i, ch := range sup.Children {
		fmt.Fprintf(&b, "\tcase %d: policy = %q\n", i, string(ch.Restart))
	}
	b.WriteString("\t}\n")
	b.WriteString("\tif policy == \"temporary\" || (policy == \"transient\" && exitErr == nil) { return }\n")
	fmt.Fprintf(&b, "\tnow := %s.Now()\n\twin := %s.Duration(%d) * %s.Millisecond\n", f5time, f5time, sup.WindowMS, f5time)
	b.WriteString("\tkept := s.Restarts[:0]\n\tfor _, t := range s.Restarts { if now.Sub(t) <= win { kept = append(kept, t) } }\n\ts.Restarts = append(kept, now)\n")
	fmt.Fprintf(&b, "\tif uint64(len(s.Restarts)) > %d {\n", sup.MaxRestarts)
	b.WriteString("\t\ts.Exhausted = true\n")
	fmt.Fprintf(&b, "\t\ts.Err = %s.Errorf(\"supervisor %s exceeded MaxRestarts %d in %dms (policy: %s)\")\n", f5fmt, sup.Name, sup.MaxRestarts, sup.WindowMS, sup.OnExhausted)
	for i := len(sup.Children) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "\t\ts.stopChildLocked(%d)\n", i)
	}
	if sup.OnExhausted == "escalate" {
		b.WriteString("\t\ts.cancel()\n")
	}
	b.WriteString("\t\treturn\n\t}\n")
	if sup.EpochIncrementOnRestart {
		b.WriteString("\ts.Epoch++\n")
	}
	fmt.Fprintf(&b, "\tswitch %q {\n", string(sup.Strategy))
	fmt.Fprintf(&b, "\tcase %q:\n", string(ir.SuperviseOneForAll))
	for i := len(sup.Children) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "\t\ts.stopChildLocked(%d)\n", i)
	}
	for i, ch := range sup.Children {
		if ch.Restart != ir.RestartTemporary {
			fmt.Fprintf(&b, "\t\ts.startChildLocked(%d)\n", i)
		}
	}
	fmt.Fprintf(&b, "\tcase %q:\n", string(ir.SuperviseRestForOne))
	for j := len(sup.Children) - 1; j >= 0; j-- {
		fmt.Fprintf(&b, "\t\tif %d >= idx { s.stopChildLocked(%d) }\n", j, j)
	}
	for j, ch := range sup.Children {
		if ch.Restart != ir.RestartTemporary {
			fmt.Fprintf(&b, "\t\tif %d >= idx { s.startChildLocked(%d) }\n", j, j)
		}
	}
	b.WriteString("\tdefault:\n\t\ts.stopChildLocked(idx)\n\t\ts.startChildLocked(idx)\n\t}\n}\n\n")

	for _, ch := range sup.Children {
		act := e.prog.LookupActor(ch.Actor)
		fmt.Fprintf(&b, "func (s *%s) Child_%s() F5ActorRef[%s, %s] { s.mu.Lock(); defer s.mu.Unlock(); return s.ref_%s }\n",
			supGo, toExportedIdent(ch.Name), e.goType(act.MessageType), e.goType(act.ReplyType), toSafeFrag(ch.Name))
	}
	fmt.Fprintf(&b, "func (s *%s) CurrentEpoch() uint64 { s.mu.Lock(); defer s.mu.Unlock(); return s.Epoch }\n", supGo)
	fmt.Fprintf(&b, "func (s *%s) RestartCount() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.Restarts) }\n", supGo)
	fmt.Fprintf(&b, "func (s *%s) IsExhausted() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.Exhausted }\n", supGo)
	fmt.Fprintf(&b, "func (s *%s) Stop() { s.cancel(); s.mu.Lock(); for i := %d; i >= 0; i-- { s.stopChildLocked(i) }; s.mu.Unlock(); s.rt.Close() }\n\n",
		supGo, len(sup.Children)-1)

	e.p2p3Buf.WriteString(b.String())
}

func (c *exprCompiler) emitPushCompensator(scope *lexScope, name string, argExpr *ir.Expr) {
	if c.compVar == "" {
		return
	}
	argCode := ""
	if argExpr != nil {
		av, term := c.emitExpr(scope, argExpr)
		if term {
			return
		}
		argCode = av
	}
	if ef := c.em.prog.LookupEffect(name); ef != nil {
		if argCode == "" {
			argCode = "F5Unit{}"
		}
		c.em.needsP2P3Runtime = true
		fmt.Fprintf(c.out, "%s = append(%s, func() { _, _ = f5rt.performEffect(f5rt.ctx, f5EffectSpecs[%q], %s, nil, 0, \"\") })\n",
			c.compVar, c.compVar, ef.Name, argCode)
		return
	}
	if fn := c.em.prog.LookupFunc(name); fn != nil {
		callee := c.em.implFuncName(fn.Name)
		var args []string
		if !fn.Effects.IsPure() && c.hasRT {
			args = append(args, "f5rt")
		} else if !fn.Effects.IsPure() {
			c.em.needsP2P3Runtime = true
			args = append(args, "newF5Runtime(nil)")
		}
		args = append(args, "0")
		if argCode != "" {
			args = append(args, argCode)
		}
		fmt.Fprintf(c.out, "%s = append(%s, func() { _ = %s(%s) })\n", c.compVar, c.compVar, callee, strings.Join(args, ", "))
	}
}

func (c *exprCompiler) emitP3ExprTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	c.em.needsP2P3Runtime = true
	c.em.useHelper("p2p3types")
	rtOut := c.em.resolveAlias(targetType)

	switch e.Kind {
	case ir.ExprSpawn:
		act := c.em.prog.LookupActor(e.Actor)
		initV := c.em.zeroExpr(act.StateType)
		if e.Init != nil {
			v, term := c.emitExpr(scope, e.Init)
			if term {
				return true
			}
			initV = v
		} else if act.InitExpr != nil {
			v, term := c.emitExpr(scope, act.InitExpr)
			if term {
				return true
			}
			initV = v
		}
		fmt.Fprintf(c.out, "%s = f5Spawn_%s(f5rt, %s, 1, nil)\n", target, c.em.actorNames[act.Name], initV)
		return false

	case ir.ExprSend:
		tv, term1 := c.emitExpr(scope, e.Target)
		if term1 {
			return true
		}
		vv, term2 := c.emitExpr(scope, e.Value)
		if term2 {
			return true
		}
		srcT := c.em.resolveAlias(c.exprType(scope, e.Target))
		if srcT.Kind == ir.TypeChannel {
			okV := fmt.Sprintf("_sok_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s := %s.Send(f5rt.ctx, %s)\n", okV, tv, vv)
			if rtOut.Kind == ir.TypeResult {
				fmt.Fprintf(c.out, "if !%s { %s = F5Result[F5Unit, %s]{Ok: false, Err: %s} } else { %s = F5Result[F5Unit, %s]{Ok: true, Val: F5Unit{}} }\n",
					okV, target, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "channel send failed"), target, c.em.goType(rtOut.Err))
			} else {
				fmt.Fprintf(c.out, "_ = %s\n%s = F5Unit{}\n", okV, target)
			}
			return false
		}
		errV := fmt.Sprintf("_serr_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s.Send(f5rt.ctx, %s)\n", errV, tv, vv)
		if rtOut.Kind == ir.TypeResult {
			fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[F5Unit, %s]{Ok: false, Err: %s} } else { %s = F5Result[F5Unit, %s]{Ok: true, Val: F5Unit{}} }\n",
				errV, target, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "send failed"), target, c.em.goType(rtOut.Err))
		} else {
			fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = F5Unit{}\n",
				errV, string(ir.ErrEffect), errV, target)
		}
		return false

	case ir.ExprAsk:
		tv, term1 := c.emitExpr(scope, e.Target)
		if term1 {
			return true
		}
		vv, term2 := c.emitExpr(scope, e.Value)
		if term2 {
			return true
		}
		resGo := c.em.goType(rtOut)
		if rtOut.Kind == ir.TypeResult {
			resGo = c.em.goType(rtOut.Elem)
		}
		ansV := fmt.Sprintf("_askV_%d", c.em.allocID())
		errV := fmt.Sprintf("_askE_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := %s.Ask(f5rt.ctx, %s)\n", ansV, errV, tv, vv)
		if rtOut.Kind == ir.TypeResult {
			fmt.Fprintf(c.out, "if %s != nil { %s = F5Result[%s, %s]{Ok: false, Err: %s} } else { %s = F5Result[%s, %s]{Ok: true, Val: %s} }\n",
				errV, target, resGo, c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "ask failed"), target, resGo, c.em.goType(rtOut.Err), ansV)
		} else {
			fmt.Fprintf(c.out, "if %s != nil { panic(F5TrapError{Code: %q, Message: %s.Error()}) }\n%s = %s\n",
				errV, string(ir.ErrEffect), errV, target, ansV)
		}
		return false

	case ir.ExprCancel:
		tv, term := c.emitExpr(scope, e.Target)
		if term {
			return true
		}
		srcT := c.em.resolveAlias(c.exprType(scope, e.Target))
		if srcT != nil && srcT.Kind == ir.TypeTicket && e.Reason != "" {
			fmt.Fprintf(c.out, "%s.cancelWithReason(%q)\n%s = F5Unit{}\n", tv, e.Reason, target)
		} else {
			fmt.Fprintf(c.out, "%s.Cancel()\n%s = F5Unit{}\n", tv, target)
		}
		return false

	case ir.ExprDeadline:
		f5ctx := c.em.useImport("f5ctx", "context")
		f5time := c.em.useImport("f5time", "time")
		dv, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		dt := c.em.resolveAlias(c.exprType(scope, e.Value))
		durNSVar := fmt.Sprintf("_dlDur_%d", c.em.allocID())
		c.em.useHelper("time")
		fmt.Fprintf(c.out, "%s := %s.Duration(f5MustScaleTimeUnit(int64(%s), %q, \"ns\"))\n", durNSVar, f5time, dv, string(dt.Unit))
		fmt.Fprintf(c.out, "{\n\tdctx, dcancel := %s.WithTimeout(f5rt.ctx, %s)\n", f5ctx, durNSVar)
		fmt.Fprintf(c.out, "\tdefer dcancel()\n\tsavedRT := f5rt\n\tf5rt := savedRT.CloneContext(dctx)\n\t_ = f5rt\n")
		bodyT := c.exprType(scope, e.Body)
		rBodyT := c.em.resolveAlias(bodyT)
		bodyOut := fmt.Sprintf("_dlOut_%d", c.em.allocID())
		errOut := fmt.Sprintf("_dlErr_%d", c.em.allocID())
		isDLTrap := fmt.Sprintf("_dlIsTO_%d", c.em.allocID())
		c.em.useHelper("trap")
		fmt.Fprintf(c.out, "\tvar %s %s\n\tvar %s error\n", bodyOut, c.em.goType(bodyT), errOut)
		fmt.Fprintf(c.out, "\tfunc() {\n\t\tdefer func() { if r := recover(); r != nil { if te, ok := r.(F5TrapError); ok { %s = te; return }; panic(r) } }()\n", errOut)
		_ = c.emitExprTo(newLexScope(scope), bodyOut, e.Body, bodyT)
		c.out.WriteString("\t}()\n")
		fmt.Fprintf(c.out, "\t%s := false\n\tif %s != nil {\n\t\tif te, ok := %s.(F5TrapError); ok && te.Code == %q && te.Message == \"deadline exceeded\" { %s = true }\n\t}\n",
			isDLTrap, errOut, errOut, string(ir.ErrBudget), isDLTrap)
		fmt.Fprintf(c.out, "\tif %s != nil && dctx.Err() != %s.DeadlineExceeded && !%s {\n\t\tpanic(%s)\n\t}\n", errOut, f5ctx, isDLTrap, errOut)
		fmt.Fprintf(c.out, "\tif dctx.Err() == %s.DeadlineExceeded || %s {\n\t\tf5rt = savedRT\n", f5ctx, isDLTrap)
		if e.Else != nil {
			_ = c.emitExprTo(newLexScope(scope), target, e.Else, targetType)
		} else if rtOut.Kind == ir.TypeOption {
			fmt.Fprintf(c.out, "\t\t%s = F5Option[%s]{Some: false}\n", target, c.em.goType(rtOut.Elem))
		} else if rtOut.Kind == ir.TypeResult {
			fmt.Fprintf(c.out, "\t\t%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "deadline exceeded"))
		} else {
			fmt.Fprintf(c.out, "\t\tpanic(F5TrapError{Code: %q, Message: \"deadline exceeded\"})\n", string(ir.ErrBudget))
		}
		c.out.WriteString("\t} else {\n")
		if e.Else != nil || (rtOut.Kind != ir.TypeOption && rtOut.Kind != ir.TypeResult) ||
			(rtOut.Kind == ir.TypeOption && rBodyT != nil && rBodyT.Kind == ir.TypeOption) ||
			(rtOut.Kind == ir.TypeResult && rBodyT != nil && rBodyT.Kind == ir.TypeResult) {
			fmt.Fprintf(c.out, "\t\t%s = %s\n", target, bodyOut)
		} else if rtOut.Kind == ir.TypeOption {
			fmt.Fprintf(c.out, "\t\t%s = F5Option[%s]{Some: true, Val: %s}\n", target, c.em.goType(rtOut.Elem), bodyOut)
		} else {
			fmt.Fprintf(c.out, "\t\t%s = F5Result[%s, %s]{Ok: true, Val: %s}\n", target, c.em.goType(rtOut.Elem), c.em.goType(rtOut.Err), bodyOut)
		}
		c.out.WriteString("\t}\n}\n")
		return false

	case ir.ExprRetry:
		f5time := c.em.useImport("f5time", "time")
		rp := e.RetryPolicy
		attVar := fmt.Sprintf("_rAtt_%d", c.em.allocID())
		rErrVar := fmt.Sprintf("_rErr_%d", c.em.allocID())
		fmt.Fprintf(c.out, "for %s := uint64(0); %s < uint64(%d); %s++ {\n", attVar, attVar, rp.MaxAttempts, attVar)
		fmt.Fprintf(c.out, "\tif %s > 0 {\n\t\tdly := f5ComputeBackoff(%d, %d, %q, %s)\n\t\tif dly > 0 {\n\t\t\ttm := %s.NewTimer(dly)\n\t\t\tselect { case <-tm.C: case <-f5rt.ctx.Done(): tm.Stop(); panic(F5TrapError{Code: %q, Message: \"cancelled\"}) }\n\t\t}\n\t}\n",
			attVar, rp.InitialBackoffMS, rp.MaxBackoffMS, string(rp.Backoff), attVar, f5time, string(ir.ErrRetry))
		fmt.Fprintf(c.out, "\t%s := func() (retErr error) {\n", rErrVar)
		errTrap := fmt.Sprintf("_rTrap_%d", c.em.allocID())
		fmt.Fprintf(c.out, "\t\tvar %s error\n\t\tfunc() {\n\t\t\tdefer func() { if r := recover(); r != nil { if te, ok := r.(F5TrapError); ok { %s = te; return }; panic(r) } }()\n", errTrap, errTrap)
		_ = c.emitExprTo(newLexScope(scope), target, e.Body, targetType)
		c.out.WriteString("\t\t}()\n\t\treturn " + errTrap + "\n\t}()\n")
		isRes := rtOut != nil && rtOut.Kind == ir.TypeResult
		if isRes {
			fmt.Fprintf(c.out, "\tif %s == nil && %s.Ok { break }\n", rErrVar, target)
			fmt.Fprintf(c.out, "\tif %s == uint64(%d)-1 && %s != nil { panic(%s.(F5TrapError)) }\n", attVar, rp.MaxAttempts, rErrVar, rErrVar)
		} else {
			fmt.Fprintf(c.out, "\tif %s == nil { break }\n", rErrVar)
			fmt.Fprintf(c.out, "\tif %s == uint64(%d)-1 { panic(%s.(F5TrapError)) }\n", attVar, rp.MaxAttempts, rErrVar)
		}
		c.out.WriteString("}\n")
		return false

	case ir.ExprCompensate:
		c.emitPushCompensator(scope, e.Compensator, e.CompArg)
		return c.emitExprTo(scope, target, e.Value, targetType)

	case ir.ExprJoin:
		return c.emitJoinTo(scope, target, e, targetType)
	case ir.ExprRace:
		return c.emitRaceTo(scope, target, e, targetType)
	case ir.ExprQuorum:
		return c.emitQuorumTo(scope, target, e, targetType)
	case ir.ExprSelect:
		return c.emitSelectTo(scope, target, e, targetType)
	}
	return false
}

func (c *exprCompiler) emitJoinTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	f5ctx := c.em.useImport("f5ctx", "context")
	f5sync := c.em.useImport("f5sync", "sync")
	isSeq := c.em.resolveAlias(targetType).Kind == ir.TypeSeq
	n := len(e.Branches)
	wgV := fmt.Sprintf("_jwg_%d", c.em.allocID())
	errCh := fmt.Sprintf("_jErr_%d", c.em.allocID())
	fmt.Fprintf(c.out, "{\n\tjctx, jcancel := %s.WithCancel(f5rt.ctx)\n\tdefer jcancel()\n\tvar %s %s.WaitGroup\n\t%s := make(chan error, %d)\n",
		f5ctx, wgV, f5sync, errCh, n)
	resVars := make([]string, n)
	for i, br := range e.Branches {
		bt := c.exprType(scope, br.Expr)
		rv := fmt.Sprintf("_jr_%d", c.em.allocID())
		resVars[i] = rv
		fmt.Fprintf(c.out, "\tvar %s %s\n", rv, c.em.goType(bt))
		fmt.Fprintf(c.out, "\t%s.Add(1)\n\tgo func() {\n\t\tdefer %s.Done()\n\t\tdefer func() { if r := recover(); r != nil { if te, ok := r.(F5TrapError); ok { %s <- te; return }; %s <- F5TrapError{Code: %q, Message: \"panic\"}; return } }()\n",
			wgV, wgV, errCh, errCh, string(ir.ErrEffect))
		fmt.Fprintf(c.out, "\t\tf5rt := f5rt.CloneContext(jctx)\n\t\t_ = f5rt\n")
		_ = c.emitExprTo(newLexScope(scope), rv, br.Expr, bt)
		c.out.WriteString("\t}()\n")
	}
	fmt.Fprintf(c.out, "\t%s.Wait()\n\tclose(%s)\n\tfor err := range %s { if err != nil { panic(err.(F5TrapError)) } }\n", wgV, errCh, errCh)
	if isSeq {
		fmt.Fprintf(c.out, "\t%s = %s{%s}\n}\n", target, c.em.goType(targetType), strings.Join(resVars, ", "))
	} else if n == 1 {
		fmt.Fprintf(c.out, "\t%s = %s\n}\n", target, resVars[0])
	} else {
		c.em.tupleArities[n] = true
		inits := make([]string, n)
		for i, rv := range resVars {
			inits[i] = fmt.Sprintf("F%d: %s", i, rv)
		}
		fmt.Fprintf(c.out, "\t%s = %s{%s}\n}\n", target, c.em.goType(targetType), strings.Join(inits, ", "))
	}
	return false
}

// emitBranchChans declares name as the channels to receive branch results from,
// one receive per branch, in the order ir.ReadyBranches gives. Branches that may
// wait share the last channel and are received as they arrive. It returns the
// channel each branch sends to.
func (c *exprCompiler) emitBranchChans(name, msgType string, e *ir.Expr) []string {
	ready := ir.ReadyBranches(c.em.prog, e)
	sendTo := make([]string, len(e.Branches))
	fmt.Fprintf(c.out, "\t%s := make([]chan %s, %d)\n", name, msgType, len(e.Branches))
	for pos, i := range ready {
		sendTo[i] = fmt.Sprintf("%s[%d]", name, pos)
		fmt.Fprintf(c.out, "\t%s = make(chan %s, 1)\n", sendTo[i], msgType)
	}
	if rest := len(e.Branches) - len(ready); rest > 0 {
		shared := fmt.Sprintf("%s[%d]", name, len(ready))
		fmt.Fprintf(c.out, "\t%s = make(chan %s, %d)\n\tfor i := %d; i < %d; i++ { %s[i] = %s }\n",
			shared, msgType, rest, len(ready)+1, len(e.Branches), name, shared)
		for i := range sendTo {
			if sendTo[i] == "" {
				sendTo[i] = shared
			}
		}
	}
	return sendTo
}

func (c *exprCompiler) emitRaceTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	f5ctx := c.em.useImport("f5ctx", "context")
	f5sync := c.em.useImport("f5sync", "sync")
	goT := c.em.goType(targetType)
	id := c.em.allocID()
	fmt.Fprintf(c.out, "{\n\trctx, rcancel := %s.WithCancel(f5rt.ctx)\n\tdefer rcancel()\n\ttype _rMsg_%d struct { val %s; err error }\n\tvar rwg %s.WaitGroup\n",
		f5ctx, id, goT, f5sync)
	sendTo := c.emitBranchChans("rCh", fmt.Sprintf("_rMsg_%d", id), e)
	for i, br := range e.Branches {
		fmt.Fprintf(c.out, "\trwg.Add(1)\n\tgo func() {\n\t\tdefer rwg.Done()\n\t\tdefer func() { if r := recover(); r != nil { if te, ok := r.(F5TrapError); ok { %s <- _rMsg_%d{err: te}; return }; %s <- _rMsg_%d{err: F5TrapError{Code: %q, Message: \"race panic\"}} } }()\n",
			sendTo[i], id, sendTo[i], id, string(ir.ErrEffect))
		fmt.Fprintf(c.out, "\t\tf5rt := f5rt.CloneContext(rctx)\n\t\t_ = f5rt\n\t\tvar out %s\n", goT)
		_ = c.emitExprTo(newLexScope(scope), "out", br.Expr, targetType)
		fmt.Fprintf(c.out, "\t\t%s <- _rMsg_%d{val: out}\n\t}()\n", sendTo[i], id)
	}
	fmt.Fprintf(c.out, "\twon := false\n\tvar lastErr error\n\tfor _, ch := range rCh {\n\t\tm := <-ch\n\t\tif m.err == nil { %s = m.val; won = true; rcancel(); break }\n\t\tlastErr = m.err\n\t}\n",
		target)
	c.out.WriteString("\trcancel()\n\trwg.Wait()\n\tif !won { if te, ok := lastErr.(F5TrapError); ok { panic(te) }; panic(F5TrapError{Code: \"F5-EFFECT\", Message: \"all race branches failed\"}) }\n}\n")
	return false
}

func (c *exprCompiler) emitQuorumTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	f5ctx := c.em.useImport("f5ctx", "context")
	f5sync := c.em.useImport("f5sync", "sync")
	rtOut := c.em.resolveAlias(targetType)
	isRes := rtOut.Kind == ir.TypeResult
	seqT := rtOut
	if isRes {
		seqT = c.em.resolveAlias(rtOut.Elem)
	}
	elemT := seqT.Elem
	elemGo := c.em.goType(elemT)
	id := c.em.allocID()
	fmt.Fprintf(c.out, "{\n\tqctx, qcancel := %s.WithCancel(f5rt.ctx)\n\tdefer qcancel()\n\ttype _qMsg_%d struct { idx int; val %s; err error }\n\tvar qwg %s.WaitGroup\n",
		f5ctx, id, elemGo, f5sync)
	sendTo := c.emitBranchChans("qCh", fmt.Sprintf("_qMsg_%d", id), e)
	for i, br := range e.Branches {
		fmt.Fprintf(c.out, "\tqwg.Add(1)\n\tgo func() {\n\t\tdefer qwg.Done()\n\t\tdefer func() { if r := recover(); r != nil { if te, ok := r.(F5TrapError); ok { %s <- _qMsg_%d{idx: %d, err: te}; return }; %s <- _qMsg_%d{idx: %d, err: F5TrapError{Code: %q, Message: \"quorum panic\"}} } }()\n",
			sendTo[i], id, i, sendTo[i], id, i, string(ir.ErrEffect))
		fmt.Fprintf(c.out, "\t\tf5rt := f5rt.CloneContext(qctx)\n\t\t_ = f5rt\n\t\tvar out %s\n", elemGo)
		_ = c.emitExprTo(newLexScope(scope), "out", br.Expr, elemT)
		fmt.Fprintf(c.out, "\t\t%s <- _qMsg_%d{idx: %d, val: out}\n\t}()\n", sendTo[i], id, i)
	}
	fmt.Fprintf(c.out, "\tcollected := make([]_qMsg_%d, 0, %d)\n\tfor _, ch := range qCh {\n\t\tm := <-ch\n\t\tif m.err == nil {\n\t\t\tcollected = append(collected, m)\n\t\t\tif uint64(len(collected)) >= %d { qcancel(); break }\n\t\t}\n\t}\n\tqcancel()\n\tqwg.Wait()\n",
		id, len(e.Branches), e.Quorum)
	if e.TieBreak == "branch_order" {
		f5sort := c.em.useImport("f5sort", "sort")
		fmt.Fprintf(c.out, "\t%s.SliceStable(collected, func(i, j int) bool { return collected[i].idx < collected[j].idx })\n", f5sort)
	}
	fmt.Fprintf(c.out, "\tans := make([]%s, len(collected))\n\tfor i, cm := range collected { ans[i] = cm.val }\n", elemGo)
	fmt.Fprintf(c.out, "\tif uint64(len(ans)) < %d {\n", e.Quorum)
	failure := ir.QuorumFailure(e)
	if isRes {
		fmt.Fprintf(c.out, "\t\t%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(seqT), c.em.goType(rtOut.Err), c.em.defaultErrExpr(rtOut.Err, "E-QUORUM-FAILED: "+failure))
		c.out.WriteString("\t} else {\n")
		fmt.Fprintf(c.out, "\t\t%s = F5Result[%s, %s]{Ok: true, Val: ans}\n\t}\n}\n", target, c.em.goType(seqT), c.em.goType(rtOut.Err))
	} else {
		fmt.Fprintf(c.out, "\t\tpanic(F5TrapError{Code: %q, Message: %q})\n\t}\n\t%s = ans\n}\n", string(ir.ErrEffect), "E-QUORUM-FAILED: "+failure, target)
	}
	return false
}

func (c *exprCompiler) emitSelectTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	f5ref := c.em.useImport("f5reflect", "reflect")
	n := len(e.SelectArms)
	srcVars := make([]string, n)
	srcKinds := make([]ir.TypeKind, n)
	payloadTypes := make([]*ir.Type, n)
	for i, arm := range e.SelectArms {
		sv, term := c.emitExpr(scope, arm.Source)
		if term {
			return true
		}
		srcVars[i] = sv
		st := c.em.resolveAlias(c.exprType(scope, arm.Source))
		srcKinds[i] = st.Kind
		if st.Kind == ir.TypeActorRef {
			payloadTypes[i] = st.Reply
		} else {
			payloadTypes[i] = st.Elem
		}
	}
	c.out.WriteString("{\n\tselDone := false\n")
	fmt.Fprintf(c.out, "\tclosedMask := make([]bool, %d)\n", n)
	c.out.WriteString("\tfor !selDone {\n")
	fmt.Fprintf(c.out, "\t\tcases := make([]%s.SelectCase, 0, %d)\n", f5ref, n+2)
	fmt.Fprintf(c.out, "\t\tarmIdx := make([]int, 0, %d)\n", n+2)
	c.out.WriteString("\t\twaitable := 0\n")
	for i := range e.SelectArms {
		var chExpr string
		switch srcKinds[i] {
		case ir.TypeChannel:
			chExpr = srcVars[i] + ".Ch()"
		case ir.TypeTicket:
			chExpr = srcVars[i] + ".DoneCh()"
		case ir.TypeActorRef:
			chExpr = srcVars[i] + ".handle.readyNotify"
		}
		if srcKinds[i] == ir.TypeTicket {
			fmt.Fprintf(c.out, "\t\tif !closedMask[%d] && (%s.IsStaged() || %s.IsCancelled()) { closedMask[%d] = true }\n", i, srcVars[i], srcVars[i], i)
		}
		fmt.Fprintf(c.out, "\t\tif !closedMask[%d] && %s != nil {\n\t\t\tcases = append(cases, %s.SelectCase{Dir: %s.SelectRecv, Chan: %s.ValueOf(%s)})\n\t\t\tarmIdx = append(armIdx, %d)\n\t\t\twaitable++\n\t\t}\n",
			i, chExpr, f5ref, f5ref, f5ref, chExpr, i)
	}
	if e.Else != nil {
		c.out.WriteString("\t\tif waitable == 0 {\n")
		_ = c.emitExprTo(newLexScope(scope), target, e.Else, targetType)
		c.out.WriteString("\t\t\tselDone = true\n\t\t\tcontinue\n\t\t}\n")
		fmt.Fprintf(c.out, "\t\tcases = append(cases, %s.SelectCase{Dir: %s.SelectDefault})\n\t\tarmIdx = append(armIdx, -1)\n", f5ref, f5ref)
	} else {
		c.out.WriteString("\t\tif waitable == 0 {\n\t\t\tpanic(F5TrapError{Code: \"F5-SELECT\", Message: \"select has no ready arm and no else branch\"})\n\t\t}\n")
		fmt.Fprintf(c.out, "\t\tcases = append(cases, %s.SelectCase{Dir: %s.SelectRecv, Chan: %s.ValueOf(f5rt.ctx.Done())})\n\t\tarmIdx = append(armIdx, -2)\n", f5ref, f5ref, f5ref)
	}
	fmt.Fprintf(c.out, "\t\tchosen, recvVal, recvOk := %s.Select(cases)\n\t\t_, _ = recvVal, recvOk\n", f5ref)
	c.out.WriteString("\t\tidx := armIdx[chosen]\n\t\tswitch idx {\n")
	for i, arm := range e.SelectArms {
		fmt.Fprintf(c.out, "\t\tcase %d:\n", i)
		if srcKinds[i] != ir.TypeTicket {
			fmt.Fprintf(c.out, "\t\t\tif !recvOk { closedMask[%d] = true; continue }\n", i)
		} else {
			c.out.WriteString("\t\t\t_ = recvOk\n\t\t\tclosedMask[" + fmt.Sprintf("%d", i) + "] = true\n")
		}
		armScope := newLexScope(scope)
		pt := payloadTypes[i]
		var bindValExpr string
		switch srcKinds[i] {
		case ir.TypeChannel, ir.TypeActorRef:
			bindValExpr = fmt.Sprintf("recvVal.Interface().(%s)", c.em.goType(pt))
		case ir.TypeTicket:
			bindValExpr = fmt.Sprintf("func() %s { v, err := %s.Await(); if err != nil { panic(F5TrapError{Code: \"F5-EFFECT\", Message: err.Error()}) }; return v }()", c.em.goType(pt), srcVars[i])
		}
		if arm.BindVar != "" {
			b := armScope.declare(c.em, arm.BindVar, pt, false)
			fmt.Fprintf(c.out, "\t\t\tvar %s %s = %s\n\t\t\t_ = %s\n", b.goVar, c.em.goType(pt), bindValExpr, b.goVar)
		} else if srcKinds[i] == ir.TypeTicket {
			fmt.Fprintf(c.out, "\t\t\t_ = %s\n", bindValExpr)
		}
		if arm.Guard != nil {
			gv, gTerm := c.emitExpr(armScope, arm.Guard)
			if !gTerm {
				fmt.Fprintf(c.out, "\t\t\tif %s {\n", gv)
				_ = c.emitExprTo(armScope, target, arm.Body, targetType)
				c.out.WriteString("\t\t\t\tselDone = true\n\t\t\t}\n")
			}
		} else {
			_ = c.emitExprTo(armScope, target, arm.Body, targetType)
			c.out.WriteString("\t\t\tselDone = true\n")
		}
	}
	if e.Else != nil {
		c.out.WriteString("\t\tcase -1:\n")
		_ = c.emitExprTo(newLexScope(scope), target, e.Else, targetType)
		c.out.WriteString("\t\t\tselDone = true\n")
	} else {
		c.out.WriteString("\t\tcase -2:\n\t\t\tpanic(F5TrapError{Code: \"F5-EFFECT\", Message: \"select cancelled\"})\n")
	}
	c.out.WriteString("\t\t}\n\t}\n}\n")
	return false
}
