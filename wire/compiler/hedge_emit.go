package compiler

import (
	"fmt"
	"strconv"
	"strings"
)

func emitHedgeFunctions(g *tier1Go, hedges []*actorHedge, needTime *bool) {
	savedZero := g.zero
	savedIndent := g.indent
	defer func() {
		g.zero = savedZero
		g.indent = savedIndent
	}()
	for _, h := range hedges {
		if !h.called {
			continue
		}
		emitOneHedge(g, h, needTime)
	}
}

func emitOneHedge(g *tier1Go, h *actorHedge, needTime *bool) {
	g.needSlices = true
	g.needStrconv = true
	if !h.hasRecourse || h.usesRuling {
		g.needErrors = true
	}
	dur := "0"
	if h.within > 0 {
		*needTime = true
		dur = fmt.Sprintf("time.Duration(%d)", int64(h.within))
	}

	g.zero = "nil"
	g.indent = 0
	g.WriteByte('\n')
	if h.usesRuling {
		g.open("func fari_hedge_", h.name, "(s *actor.Script, initArg []uint16, baseRound int, ruling *string, rulingErr *string) ([]uint16, error)")
	} else {
		g.open("func fari_hedge_", h.name, "(s *actor.Script, initArg []uint16, baseRound int) ([]uint16, error)")
	}

	quotedPools := make([]string, len(h.ladder.pools))
	for i, p := range h.ladder.pools {
		quotedPools[i] = strconv.Quote(p)
	}
	g.linef("ladder := [...]string{%s}", strings.Join(quotedPools, ", "))
	g.ln("frontier := []actor.HedgeNode{{Tier: 0, Payload: slices.Clone(initArg)}}")
	g.ln("nextRound := baseRound")
	g.ln(`lastReason := ""`)

	g.open("for d := 1; d <= ", strconv.FormatUint(h.depth, 10), " && len(frontier) > 0; d++")
	g.ln("rc := len(frontier)")
	g.ln("rids := make([]int, rc)")
	if h.within > 0 {
		g.linef("levelDeadline := time.Now().Add(%s)", dur)
	}
	g.open("for i, node := range frontier")
	g.ln("rid := nextRound")
	g.ln("nextRound++")
	g.ln("rids[i] = rid")
	g.linef("tkt := %q + strconv.Itoa(rid)", h.ticket+"__h")
	g.open("if err := s.SendGroupWithParent(", strconv.Quote(h.conductor), `, ladder[node.Tier], tkt, "say", "", node.Payload, node.Parent); err != nil`)
	g.ln("return nil, err")
	g.close()
	g.close()

	g.ln("takesList := make([][]actor.Result, rc)")
	g.open("for i := range rc")
	g.linef("tkt := %q + strconv.Itoa(rids[i])", h.ticket+"__h")
	if h.within > 0 {
		g.ln("rem := time.Until(levelDeadline)")
		g.open("if rem <= 0")
		g.ln("rem = time.Millisecond")
		g.close()
		g.ln("tl, err := s.TallyGroup(tkt, rem)")
	} else {
		g.ln("tl, err := s.TallyGroup(tkt, 0)")
	}
	g.open("if err != nil")
	g.ln("return nil, err")
	g.close()
	g.ln("takesList[i] = tl.Takes()")
	g.close()

	g.ln("judgeCalled := make([]bool, rc)")
	g.ln("judgeErrs := make([]string, rc)")
	g.open("for i := range rc")
	g.open("if len(takesList[i]) == 0")
	g.ln("continue")
	g.close()
	g.linef("jIn := actor.BuildHedgeJudgeInput(takesList[i], %d)", h.floor)
	g.ln("jToks, err := actor.EncodeHedgeJudgeRequest(jIn)")
	g.open("if err != nil")
	g.ln("judgeErrs[i] = err.Error()")
	g.ln("continue")
	g.close()
	g.ln("jParent := actor.HedgeJudgeParentDigest(frontier[i].Parent, rids[i], takesList[i])")
	g.linef("jTkt := %q + strconv.Itoa(rids[i])", h.ticket+"__hj")
	g.open("if err := s.SendWithParent(", strconv.Quote(h.conductor), ", ", strconv.Quote(h.judgeActor), `, jTkt, "say", "", jToks, jParent); err != nil`)
	g.ln("return nil, err")
	g.close()
	g.ln("judgeCalled[i] = true")
	g.close()

	g.ln("outcomes := make([]actor.HedgeOutcome, rc)")
	g.open("for i := range rc")
	g.ln("var marks actor.HedgeMarks")
	g.ln("var jRecID, jRecRoot, roundRuling, reason string")
	g.open("if len(takesList[i]) == 0")
	g.ln("marks = actor.ZeroHedgeMarks()")
	g.elseIfOpen(`judgeErrs[i] != ""`)
	g.ln(`roundRuling = "escalate_caller"`)
	g.ln("reason = judgeErrs[i]")
	g.elseIfOpen("judgeCalled[i]")
	g.linef("jTkt := %q + strconv.Itoa(rids[i])", h.ticket+"__hj")
	g.ln("jRes, err := s.AwaitResult(jTkt)")
	g.open("if err != nil")
	g.open("if s.Context().Err() != nil || !actor.IsHandlerError(err)")
	g.ln("return nil, err")
	g.close()
	g.ln(`roundRuling = "escalate_caller"`)
	g.ln("reason = err.Error()")
	g.elseOpen()
	g.ln("jRecID = jRes.Response.ID")
	g.ln("jRecRoot = jRes.Response.Root")
	g.linef("m, merr := actor.EvalHedgeMarks(takesList[i], %d, jRes.Response.Tokens)", h.floor)
	g.open("if merr != nil")
	g.ln(`roundRuling = "escalate_caller"`)
	g.ln("reason = merr.Error()")
	g.elseOpen()
	g.ln("marks = m")
	g.close()
	g.close()
	g.close()

	g.open(`if roundRuling == ""`)
	emitHedgeMatch(g, h.cols, h.rows)
	g.close()

	g.openNoSpace("outcomes[i] = actor.HedgeOutcome")
	g.ln("Ruling:           roundRuling,")
	g.ln("Marks:            marks,")
	g.ln("RoundID:          rids[i],")
	g.ln("Tier:             frontier[i].Tier,")
	g.ln("JudgeReceiptID:   jRecID,")
	g.ln("JudgeReceiptRoot: jRecRoot,")
	g.ln("Parent:           frontier[i].Parent,")
	g.ln("Payload:          frontier[i].Payload,")
	g.ln("Reason:           reason,")
	g.close()
	g.close()

	g.linef("win, next, fallback, reason := actor.ResolveHedgeLevel(outcomes, %d, d, %d, len(ladder))", h.keep, h.depth)
	g.open("if win != nil")
	g.ln("return slices.Clone(win.Tokens), nil")
	g.close()
	g.open("if fallback != nil")
	g.ln("return slices.Clone(fallback.Tokens), nil")
	g.close()
	g.ln("lastReason = reason")
	g.ln("frontier = next")
	g.close()

	if !h.hasRecourse {
		g.ln("return nil, errors.New(lastReason)")
		g.close()
		return
	}

	g.linef("v_%s := initArg", h.param)
	g.linef("_ = v_%s", h.param)
	prevReps := map[string]goRep{}
	prevHad := map[string]bool{}
	setRep := func(name string, rep goRep) {
		prevReps[name], prevHad[name] = g.varReps[name]
		g.varReps[name] = rep
	}
	if h.recourseErr != "" {
		ev := "v_" + h.recourseErr
		g.linef("%s := lastReason", ev)
		g.linef("_ = %s", ev)
		setRep(ev, repString)
	} else {
		g.ln("_ = lastReason")
	}
	if h.usesRuling {
		g.ln("var recVal []uint16")
		g.ln("recHasVal := false")
	}
	lookup := func(name string) string { return "v_" + name }
	for _, op := range h.recourseOps {
		switch op.opKind {
		case actorOpBind:
			g.linef("v_%s := %s", op.bind, g.emitExpr(op.bindExpr, lookup))
			g.linef("_ = v_%s", op.bind)
		case actorOpExpect:
			g.emitExpect(op.line, op.cond, "", "", "", op.reason, op.expectText, lookup)
		case actorOpFail:
			g.emitFail(op.reason, lookup)
		case actorOpRest:
		case actorOpIf:
			okVar := g.emitCond(op.cond, lookup)
			g.openIf(g.traceTest(op.num, okVar))
		case actorOpElse:
			g.elseOpen()
		case actorOpEnd:
			g.close()
		case actorOpRuling:
			emitActorRuling(g, op.num, op.ruling, "*ruling", "*rulingErr", true, lookup)
		}
	}
	for k := range prevReps {
		if prevHad[k] {
			g.varReps[k] = prevReps[k]
		} else {
			delete(g.varReps, k)
		}
	}
	if h.usesRuling {
		g.open(`if *rulingErr != ""`)
		g.ln("return nil, errors.New(*rulingErr)")
		g.close()
		g.open("if recHasVal")
		g.ln("return recVal, nil")
		g.close()
	}
	if len(h.recourseOps) == 0 || h.recourseOps[len(h.recourseOps)-1].opKind != actorOpFail {
		g.ln("return []uint16{}, nil")
	}
	g.close()
}

func emitHedgeMatch(g *tier1Go, cols [4]string, rows []hedgeMatchRow) {
	if len(rows) == 1 {
		g.linef("roundRuling = %q", rows[0].ruling)
		return
	}
	metricCall := func(m string) string {
		switch m {
		case "survivors":
			return "marks.Survivors()"
		case "nobody":
			return "marks.Nobody()"
		case "done":
			return "marks.Done()"
		default:
			return "marks.Lead()"
		}
	}
	for i, row := range rows {
		if i == len(rows)-1 {
			g.elseOpen()
		} else {
			var conds []string
			for cIdx, cell := range row.cells {
				if cell.wild {
					continue
				}
				conds = append(conds, fmt.Sprintf("%s %s %d", metricCall(cols[cIdx]), cell.op, cell.val))
			}
			expr := strings.Join(conds, " && ")
			if i == 0 {
				g.open("if ", expr)
			} else {
				g.elseIfOpen(expr)
			}
		}
		g.linef("roundRuling = %q", row.ruling)
	}
	g.close()
}

func emitActorRuling(g *tier1Go, lineNum int, r *actorRuling, rulingVar, rulingErrVar string, inRecourse bool, lookup func(string) string) {
	g.needErrors = true
	if r.unless != nil {
		uc := g.traceTest(lineNum, g.emitCond(r.unless, lookup))
		g.openIf(negateBoolExpr(uc))
		defer g.close()
	}
	g.open("if ", rulingVar, ` != ""`)
	g.emitFailMsg("duplicate ruling")
	g.close()
	g.ln(rulingVar, " = ", strconv.Quote(r.kind))
	switch r.kind {
	case "grant", "defer":
		if inRecourse {
			if r.val != nil {
				g.ln("recVal = ", g.emitExpr(r.val, lookup))
				g.ln("recHasVal = true")
			} else if r.kind == "defer" {
				msg := emitRulingMsg(g, r.kind, r.val, r.reason, lookup)
				g.ln(rulingErrVar, " = ", msg)
			} else {
				g.ln("recVal = []uint16{}")
				g.ln("recHasVal = true")
			}
		}
	case "deny", "escalate":
		msg := emitRulingMsg(g, r.kind, r.val, r.reason, lookup)
		g.ln(rulingErrVar, " = ", msg)
	}
}

func emitRulingMsg(g *tier1Go, kind string, val, reason *expr, lookup func(string) string) string {
	switch {
	case val == nil && reason == nil:
		return strconv.Quote(kind)
	case val != nil && reason == nil:
		vs := g.emitDecodeTextExpr(val, 0, "ruling value", lookup)
		mv := g.fresh("rm")
		g.ln(mv, " := ", strconv.Quote(kind+" "), " + ", vs)
		return mv
	case val == nil && reason != nil:
		rs := g.emitDecodeTextExpr(reason, 0, "ruling reason", lookup)
		mv := g.fresh("rm")
		g.ln(mv, " := ", strconv.Quote(kind+": "), " + ", rs)
		return mv
	default:
		vs := g.emitDecodeTextExpr(val, 0, "ruling value", lookup)
		rs := g.emitDecodeTextExpr(reason, 0, "ruling reason", lookup)
		mv := g.fresh("rm")
		g.ln(mv, " := ", strconv.Quote(kind+" "), " + ", vs, ` + ": " + `, rs)
		return mv
	}
}
