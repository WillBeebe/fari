package compiler

import (
	"fmt"
	"strconv"
	"strings"
)

func emitHedgeFunctions(g *tier1Go, hedges []*actorHedge, needTime *bool) {
	savedZero := g.zero
	defer func() {
		g.zero = savedZero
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
	g.WriteByte('\n')
	if h.usesRuling {
		g.linef("func fari_hedge_%s(s *actor.Script, initArg []uint16, baseRound int, ruling *string, rulingErr *string) ([]uint16, error) {", h.name)
	} else {
		g.linef("func fari_hedge_%s(s *actor.Script, initArg []uint16, baseRound int) ([]uint16, error) {", h.name)
	}

	quotedPools := make([]string, len(h.ladder.pools))
	for i, p := range h.ladder.pools {
		quotedPools[i] = strconv.Quote(p)
	}
	g.linef("ladder := [...]string{%s}", strings.Join(quotedPools, ", "))
	g.linef("frontier := []actor.HedgeNode{{Tier: 0, Payload: slices.Clone(initArg)}}")
	g.linef("nextRound := baseRound")
	g.linef(`lastReason := ""`)

	g.linef("for d := 1; d <= %s && len(frontier) > 0; d++ {", strconv.FormatUint(h.depth, 10))
	g.linef("rc := len(frontier)")
	g.linef("rids := make([]int, rc)")
	g.linef("for i, node := range frontier {")
	g.linef("rid := nextRound")
	g.linef("nextRound++")
	g.linef("rids[i] = rid")
	g.linef("tkt := %q + strconv.Itoa(rid)", h.ticket+"__h")
	g.linef("if err := s.SendGroupWithParent(%q, ladder[node.Tier], tkt, \"say\", \"\", node.Payload, node.Parent); err != nil { return nil, err }", h.conductor)
	g.linef("}")

	g.linef("takesList := make([][]actor.Result, rc)")
	g.linef("for i := range rc {")
	g.linef("tkt := %q + strconv.Itoa(rids[i])", h.ticket+"__h")
	g.linef("tl, err := s.TallyGroup(tkt, %s)", dur)
	g.linef("if err != nil { return nil, err }")
	g.linef("takesList[i] = tl.Takes()")
	g.linef("}")

	g.linef("judgeCalled := make([]bool, rc)")
	g.linef("judgeErrs := make([]string, rc)")
	g.linef("for i := range rc {")
	g.linef("if len(takesList[i]) == 0 { continue }")
	g.linef("jIn := actor.BuildHedgeJudgeInput(takesList[i], %d)", h.floor)
	g.linef("jToks, err := actor.EncodeHedgeJudgeRequest(jIn)")
	g.linef("if err != nil {")
	g.linef("judgeErrs[i] = err.Error()")
	g.linef("continue")
	g.linef("}")
	g.linef("jParent := actor.HedgeJudgeParentDigest(frontier[i].Parent, rids[i], takesList[i])")
	g.linef("jTkt := %q + strconv.Itoa(rids[i])", h.ticket+"__hj")
	g.linef("if err := s.SendWithParent(%q, %q, jTkt, \"say\", \"\", jToks, jParent); err != nil { return nil, err }", h.conductor, h.judgeActor)
	g.linef("judgeCalled[i] = true")
	g.linef("}")

	g.linef("outcomes := make([]actor.HedgeOutcome, rc)")
	g.linef("for i := range rc {")
	g.linef("var marks actor.HedgeMarks")
	g.linef("var jRecID, jRecRoot, roundRuling, reason string")
	g.linef("if len(takesList[i]) == 0 {")
	g.linef("marks = actor.ZeroHedgeMarks()")
	g.linef(`} else if judgeErrs[i] != "" {`)
	g.linef(`roundRuling = "escalate_caller"`)
	g.linef("reason = judgeErrs[i]")
	g.linef("} else if judgeCalled[i] {")
	g.linef("jTkt := %q + strconv.Itoa(rids[i])", h.ticket+"__hj")
	g.linef("jRes, err := s.AwaitResult(jTkt)")
	g.linef("if err != nil {")
	g.linef("if s.Context().Err() != nil || !actor.IsHandlerError(err) { return nil, err }")
	g.linef(`roundRuling = "escalate_caller"`)
	g.linef("reason = err.Error()")
	g.linef("} else {")
	g.linef("jRecID = jRes.Response.ID")
	g.linef("jRecRoot = jRes.Response.Root")
	g.linef("m, merr := actor.EvalHedgeMarks(takesList[i], %d, jRes.Response.Tokens)", h.floor)
	g.linef("if merr != nil {")
	g.linef(`roundRuling = "escalate_caller"`)
	g.linef("reason = merr.Error()")
	g.linef("} else {")
	g.linef("marks = m")
	g.linef("}")
	g.linef("}")
	g.linef("}")

	g.linef(`if roundRuling == "" {`)
	emitHedgeMatch(g, h.cols, h.rows)
	g.linef("}")

	g.linef("outcomes[i] = actor.HedgeOutcome{")
	g.linef("Ruling: roundRuling,")
	g.linef("Marks: marks,")
	g.linef("RoundID: rids[i],")
	g.linef("Tier: frontier[i].Tier,")
	g.linef("JudgeReceiptID: jRecID,")
	g.linef("JudgeReceiptRoot: jRecRoot,")
	g.linef("Parent: frontier[i].Parent,")
	g.linef("Payload: frontier[i].Payload,")
	g.linef("Reason: reason,")
	g.linef("}")
	g.linef("}")

	g.linef("win, next, fallback, reason := actor.ResolveHedgeLevel(outcomes, %d, d, %d, len(ladder))", h.keep, h.depth)
	g.linef("if win != nil { return slices.Clone(win.Tokens), nil }")
	g.linef("if fallback != nil { return slices.Clone(fallback.Tokens), nil }")
	g.linef("lastReason = reason")
	g.linef("frontier = next")
	g.linef("}")

	if !h.hasRecourse {
		g.linef("return nil, errors.New(lastReason)")
		g.linef("}")
		return
	}

	g.linef("v_%s := initArg", h.param)
	g.linef("_ = v_%s", h.param)
	if h.recourseErr != "" {
		g.needRawASCII = true
		ev := "v_" + h.recourseErr
		g.linef("%s := %s(lastReason)", ev, g.h("encodeASCII"))
		g.linef("_ = %s", ev)
	} else {
		g.linef("_ = lastReason")
	}
	if h.usesRuling {
		g.linef("var recVal []uint16")
		g.linef("recHasVal := false")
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
			g.linef("if %s {", g.traceTest(op.num, okVar))
		case actorOpElse:
			g.linef("} else {")
		case actorOpEnd:
			g.linef("}")
		case actorOpRuling:
			emitActorRuling(g, op.num, op.ruling, "*ruling", "*rulingErr", true, lookup)
		}
	}
	if h.usesRuling {
		g.linef(`if *rulingErr != "" { return nil, errors.New(*rulingErr) }`)
		g.linef("if recHasVal { return recVal, nil }")
	}
	if len(h.recourseOps) == 0 || h.recourseOps[len(h.recourseOps)-1].opKind != actorOpFail {
		g.linef("return []uint16{}, nil")
	}
	g.linef("}")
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
			g.linef("} else {")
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
				g.linef("if %s {", expr)
			} else {
				g.linef("} else if %s {", expr)
			}
		}
		g.linef("roundRuling = %q", row.ruling)
	}
	g.linef("}")
}

func emitActorRuling(g *tier1Go, lineNum int, r *actorRuling, rulingVar, rulingErrVar string, inRecourse bool, lookup func(string) string) {
	g.needErrors = true
	if r.unless != nil {
		uc := g.traceTest(lineNum, g.emitCond(r.unless, lookup))
		g.linef("if !%s {", uc)
		defer g.linef("}")
	}
	g.linef(`if %s != "" { %s }`, rulingVar, g.fail("duplicate ruling"))
	g.linef("%s = %q", rulingVar, r.kind)
	switch r.kind {
	case "grant", "defer":
		if inRecourse {
			if r.val != nil {
				g.linef("recVal = %s", g.emitExpr(r.val, lookup))
				g.linef("recHasVal = true")
			} else if r.kind == "defer" {
				msg := emitRulingMsg(g, r.kind, r.val, r.reason, lookup)
				g.linef("%s = %s", rulingErrVar, msg)
			} else {
				g.linef("recVal = []uint16{}")
				g.linef("recHasVal = true")
			}
		}
	case "deny", "escalate":
		msg := emitRulingMsg(g, r.kind, r.val, r.reason, lookup)
		g.linef("%s = %s", rulingErrVar, msg)
	}
}

func emitRulingMsg(g *tier1Go, kind string, val, reason *expr, lookup func(string) string) string {
	switch {
	case val == nil && reason == nil:
		return strconv.Quote(kind)
	case val != nil && reason == nil:
		vs := g.emitDecodeTextExpr(val, 0, "ruling value", lookup)
		mv := g.fresh("rm")
		g.linef("%s := %q + %s", mv, kind+" ", vs)
		return mv
	case val == nil && reason != nil:
		rs := g.emitDecodeTextExpr(reason, 0, "ruling reason", lookup)
		mv := g.fresh("rm")
		g.linef("%s := %q + %s", mv, kind+": ", rs)
		return mv
	default:
		vs := g.emitDecodeTextExpr(val, 0, "ruling value", lookup)
		rs := g.emitDecodeTextExpr(reason, 0, "ruling reason", lookup)
		mv := g.fresh("rm")
		g.linef(`%s := %q + %s + ": " + %s`, mv, kind+" ", vs, rs)
		return mv
	}
}
