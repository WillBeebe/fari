package compiler

import (
	"strconv"

	"github.com/WillBeebe/fari/wire/compiler/internal/hedgepolicy"
)

func emitHedgeFunctions(g *tier1Go, hedges []*actorHedge, needTime *bool) error {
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
		if err := emitOneHedge(g, h, needTime); err != nil {
			return err
		}
	}
	return nil
}

func writeHedgeParts(g *tier1Go, h *actorHedge, parts []hedgepolicy.HedgeEmitPart) {
	for _, p := range parts {
		switch p.Kind {
		case hedgepolicy.HPartKind_HPText():
			g.WriteString(p.Text)
		case hedgepolicy.HPartKind_HPUint():
			var buf [24]byte
			g.Write(strconv.AppendUint(buf[:0], p.Num, 10))
		case hedgepolicy.HPartKind_HPQuote():
			quoteBuf(&g.Buffer, p.Text)
		case hedgepolicy.HPartKind_HPRecourseSlot():
			emitHedgeRecourseOps(g, h)
		}
	}
}

func emitOneHedge(g *tier1Go, h *actorHedge, needTime *bool) error {
	g.needSlices = true
	g.needStrconv = true
	req := hedgepolicy.HedgeEmitReq{
		Name:             h.name,
		Param:            h.param,
		Keep:             h.keep,
		Depth:            h.depth,
		WithinNs:         uint64(h.within),
		Conductor:        h.conductor,
		Ticket:           h.ticket,
		JudgeActor:       h.judgeActor,
		Floor:            h.floor,
		HasRecourse:      h.hasRecourse,
		UsesRuling:       h.usesRuling,
		RecourseErr:      h.recourseErr,
		RecourseEndsFail: len(h.recourseOps) > 0 && h.recourseOps[len(h.recourseOps)-1].opKind == actorOpFail,
	}
	s0, err := hedgepolicy.TryEmitHedgeSection(0, req)
	if err != nil {
		return h.line.err("emit hedge %q: %v", h.name, err)
	}
	if s0.NeedTime {
		*needTime = true
	}
	if s0.NeedErrors {
		g.needErrors = true
	}
	g.zero = "nil"
	writeHedgeParts(g, h, s0.Parts)
	for i, pool := range h.ladder.pools {
		pp, err := hedgepolicy.TryEmitHedgePool(uint64(i), pool)
		if err != nil {
			return h.line.err("emit hedge %q pool: %v", h.name, err)
		}
		writeHedgeParts(g, h, pp)
	}
	s1, err := hedgepolicy.TryEmitHedgeSection(1, req)
	if err != nil {
		return h.line.err("emit hedge %q: %v", h.name, err)
	}
	writeHedgeParts(g, h, s1.Parts)
	cols := h.cols[:]
	for i, row := range h.rows {
		cells := make([]hedgepolicy.HedgeMatchCellSpec, len(row.cells))
		for cIdx, cell := range row.cells {
			cells[cIdx] = hedgepolicy.HedgeMatchCellSpec{Wild: cell.wild, Op: cell.op, Val: cell.val}
		}
		rp, err := hedgepolicy.TryEmitHedgeMatchRow(cols, hedgepolicy.HedgeMatchRowSpec{Cells: cells, Ruling: row.ruling}, uint64(i), uint64(len(h.rows)))
		if err != nil {
			return h.line.err("emit hedge %q row %d: %v", h.name, i, err)
		}
		writeHedgeParts(g, h, rp)
	}
	s2, err := hedgepolicy.TryEmitHedgeSection(2, req)
	if err != nil {
		return h.line.err("emit hedge %q: %v", h.name, err)
	}
	writeHedgeParts(g, h, s2.Parts)
	return nil
}

func emitHedgeRecourseOps(g *tier1Go, h *actorHedge) {
	g.indent = 1
	prevReps := map[string]goRep{}
	prevHad := map[string]bool{}
	if h.recourseErr != "" {
		ev := "v_" + h.recourseErr
		prevReps[ev], prevHad[ev] = g.varReps[ev]
		g.varReps[ev] = repString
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
	g.indent = 0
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
