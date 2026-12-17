package compiler

import (
	"fmt"
	"math/bits"
	"strings"
	"time"
)

type actorLadder struct {
	line
	name    string
	pools   []string
	maxArms uint64
}

type hedgeMatchCell struct {
	wild bool
	op   string // "<", "<=", ">", ">=", "==", "!="
	val  uint64
}

type hedgeMatchRow struct {
	line
	cells  [4]hedgeMatchCell
	ruling string // "grant_top", "defer_top", "defer_leaders", "escalate", "deny"
}

type actorHedge struct {
	line
	name         string
	param        string
	keep         uint64
	depth        uint64
	beamRounds   uint64
	bodyWork     uint64
	recourseWork uint64
	conductor    string
	ladder       actorLadder
	ticket       string
	tallyBind    string
	within       time.Duration
	marksBind    string
	judgeActor   string
	floor        uint64
	cols         [4]string // each in {"survivors", "nobody", "done", "lead"}
	rows         []hedgeMatchRow
	hasRecourse  bool
	recourseErr  string
	recourseOps  []actorOp
	usesRuling   bool
	called       bool
}

type actorHedgeCall struct {
	hedge     *actorHedge
	arg       *expr
	baseRound int
}

type actorRuling struct {
	kind   string // "grant", "deny", "defer", "escalate"
	val    *expr
	reason *expr
	unless *cond
}

func (st *actorState) parseLadder(inBranch bool, l line, rest string) error {
	if st.inRecourse {
		return l.err("ladder is not allowed inside hedge recourse")
	}
	if inBranch || len(st.p.ops) != 0 {
		return l.err("declare ladders before sending")
	}
	toks, err := lexLine(l, rest)
	if err != nil {
		return err
	}
	if len(toks) < 2 || toks[0].kind != tokWord || !identifier.MatchString(toks[0].text) {
		return l.err("expected ladder NAME POOL1[, POOL2, ...]")
	}
	name := toks[0].text
	if st.c.actorReserved(name) {
		return l.err("reserved ladder name %q", name)
	}
	if st.actors[name].name != "" || st.supervisors[name] || st.threadPools[name] > 0 || st.ladders[name].name != "" || st.hedges[name] != nil {
		return l.err("duplicate or conflicting ladder name %q", name)
	}
	if !st.checkFreshName(l, name) {
		return l.err("duplicate or reserved ladder name %q", name)
	}

	var pools []string
	var maxArms uint64
	seen := make(map[string]bool)
	for pos := 1; pos < len(toks); {
		if toks[pos].kind != tokWord || !identifier.MatchString(toks[pos].text) {
			return l.err("expected pool name in ladder %q", name)
		}
		pn := toks[pos].text
		sp, ok := st.actors[pn]
		if !ok || sp.name == "" {
			return l.err("unknown pool %q in ladder %q", pn, name)
		}
		if sp.poolSize <= 0 {
			return l.err("ladder %q rung %q must be a declared actor pool", name, pn)
		}
		if seen[pn] {
			return l.err("duplicate pool %q in ladder %q", pn, name)
		}
		seen[pn] = true
		pools = append(pools, pn)
		if uint64(sp.poolSize) > maxArms {
			maxArms = uint64(sp.poolSize)
		}
		pos++
		if pos == len(toks) {
			break
		}
		if toks[pos].kind != tokOp || toks[pos].text != "," {
			return l.err("expected ',' between pools in ladder %q", name)
		}
		pos++
		if pos >= len(toks) {
			return l.err("expected pool name after ',' in ladder %q", name)
		}
	}
	if len(pools) == 0 {
		return l.err("ladder %q requires at least one pool", name)
	}
	lad := actorLadder{line: l, name: name, pools: pools, maxArms: maxArms}
	if st.ladders == nil {
		st.ladders = make(map[string]actorLadder)
	}
	st.ladders[name] = lad
	st.p.ladders = append(st.p.ladders, lad)
	return nil
}

func (st *actorState) parseHedge(inBranch bool, l line, rest string) error {
	if st.inRecourse {
		return l.err("hedge is not allowed inside hedge recourse")
	}
	if inBranch || len(st.p.ops) != 0 {
		return l.err("declare hedges before sending")
	}
	toks, err := lexLine(l, rest)
	if err != nil {
		return err
	}
	const usage = "expected hedge NAME(PARAM) [keep K] depth D"
	if len(toks) < 6 || toks[0].kind != tokWord || !identifier.MatchString(toks[0].text) ||
		toks[1].kind != tokOp || toks[1].text != "(" ||
		toks[2].kind != tokWord || !identifier.MatchString(toks[2].text) ||
		toks[3].kind != tokOp || toks[3].text != ")" {
		return l.err(usage)
	}
	name, param := toks[0].text, toks[2].text
	if st.c.actorReserved(name) {
		return l.err("reserved hedge name %q", name)
	}
	if st.actors[name].name != "" || st.supervisors[name] || st.threadPools[name] > 0 || st.ladders[name].name != "" || st.hedges[name] != nil || !st.checkFreshName(l, name) {
		return l.err("duplicate or conflicting hedge name %q", name)
	}
	if st.c.actorReserved(param) {
		return l.err("reserved hedge parameter %q", param)
	}

	pos := 4
	keep := uint64(1)
	if pos < len(toks) && toks[pos].kind == tokWord && toks[pos].text == "keep" {
		if pos+1 >= len(toks) || toks[pos+1].kind != tokNum {
			return l.err("expected positive integer after keep")
		}
		k, _, err := parseDecimal(l, toks[pos+1].text)
		if err != nil {
			return err
		}
		if k == 0 {
			return l.err("hedge keep must be at least 1")
		}
		keep = k
		pos += 2
	}
	if pos+1 >= len(toks) || toks[pos].kind != tokWord || toks[pos].text != "depth" || toks[pos+1].kind != tokNum {
		return l.err(usage)
	}
	depth, _, err := parseDecimal(l, toks[pos+1].text)
	if err != nil {
		return err
	}
	if depth == 0 {
		return l.err("hedge depth must be at least 1")
	}
	pos += 2
	if pos != len(toks) {
		return l.err("unexpected %q in hedge header", toks[pos].text)
	}

	nextLine := func(what string) (line, error) {
		if len(st.c.lines) == 0 {
			return line{}, l.err("missing %s in hedge %q", what, name)
		}
		ln := st.c.lines[0]
		st.c.lines = st.c.lines[1:]
		return ln, nil
	}

	// 1. round = send CONDUCTOR to LADDER <say> $PARAM
	sl, err := nextLine("send")
	if err != nil {
		return err
	}
	sm := actorSendV2.FindStringSubmatch(sl.text)
	if sm == nil {
		return sl.err("expected ROUND = send CONDUCTOR to LADDER <say> $%s", param)
	}
	ticket, fromRef, toRef, kind, payloadRaw := sm[1], sm[2], sm[3], sm[4], sm[5]
	if !identifier.MatchString(ticket) || st.c.actorReserved(ticket) || ticket == param {
		return sl.err("invalid or reserved hedge ticket %q", ticket)
	}
	if kind != "say" {
		return sl.err("hedge send requires <say>")
	}
	if strings.TrimSpace(payloadRaw) != "$"+param {
		return sl.err("hedge send payload must be $%s", param)
	}
	fromName, fromBase, _, fromPool, err := st.resolveRef(sl, fromRef)
	if err != nil {
		return err
	}
	if fromPool || fromName != fromBase {
		return sl.err("hedge conductor %q must be a singleton actor", fromRef)
	}
	lad, ok := st.ladders[toRef]
	if !ok {
		return sl.err("hedge send target %q must be a declared ladder", toRef)
	}
	for existing := range st.submitted {
		if strings.HasPrefix(existing, ticket+"__h") {
			return sl.err("hedge ticket prefix %q collides with ticket %q", ticket, existing)
		}
	}

	// 2. takes = tally round [within DUR]
	tl, err := nextLine("tally")
	if err != nil {
		return err
	}
	tToks, err := lexLine(tl, tl.text)
	if err != nil {
		return err
	}
	if len(tToks) < 4 || tToks[0].kind != tokWord || !identifier.MatchString(tToks[0].text) ||
		tToks[1].kind != tokOp || tToks[1].text != "=" ||
		tToks[2].kind != tokWord || tToks[2].text != "tally" ||
		tToks[3].kind != tokWord || tToks[3].text != ticket {
		return tl.err("expected TAKES = tally %s [within DURATION]", ticket)
	}
	tallyBind := tToks[0].text
	if st.c.actorReserved(tallyBind) || tallyBind == param || tallyBind == ticket {
		return tl.err("invalid or reserved tally name %q", tallyBind)
	}
	within, tPos, err := parseOptionalWithin(tl, tToks, 4, "tally")
	if err != nil {
		return err
	}
	if tPos != len(tToks) {
		return tl.err("unexpected %q after tally", tToks[tPos].text)
	}

	// 3. marks = judge [by ACTOR] takes [floor PCT]
	jl, err := nextLine("judge")
	if err != nil {
		return err
	}
	jToks, err := lexLine(jl, jl.text)
	if err != nil {
		return err
	}
	if len(jToks) < 4 || jToks[0].kind != tokWord || !identifier.MatchString(jToks[0].text) ||
		jToks[1].kind != tokOp || jToks[1].text != "=" ||
		jToks[2].kind != tokWord || jToks[2].text != "judge" {
		return jl.err("expected MARKS = judge [by ACTOR] %s [floor PCT]", tallyBind)
	}
	marksBind := jToks[0].text
	if st.c.actorReserved(marksBind) || marksBind == param || marksBind == ticket || marksBind == tallyBind {
		return jl.err("invalid or reserved marks name %q", marksBind)
	}
	jPos := 3
	judgeActor := "judge"
	if jPos < len(jToks) && jToks[jPos].kind == tokWord && jToks[jPos].text == "by" {
		if jPos+1 >= len(jToks) || jToks[jPos+1].kind != tokWord || !identifier.MatchString(jToks[jPos+1].text) {
			return jl.err("expected judge actor name after 'by'")
		}
		judgeActor = jToks[jPos+1].text
		jPos += 2
	}
	jsp, ok := st.actors[judgeActor]
	if !ok || jsp.name == "" {
		return jl.err("unknown judge actor %q", judgeActor)
	}
	if jsp.poolSize > 0 {
		return jl.err("judge actor %q must be a singleton actor", judgeActor)
	}
	if judgeActor == fromName {
		return jl.err("judge actor %q must be distinct from conductor %q", judgeActor, fromName)
	}
	if jPos >= len(jToks) || jToks[jPos].kind != tokWord || jToks[jPos].text != tallyBind {
		return jl.err("expected %q after judge", tallyBind)
	}
	jPos++
	var floor uint64
	if jPos < len(jToks) {
		if jPos+2 != len(jToks) || jToks[jPos].kind != tokWord || jToks[jPos].text != "floor" || jToks[jPos+1].kind != tokNum {
			return jl.err("expected optional 'floor PCT'")
		}
		vk, n, _, err := parseNumberOrUnit(jl, jToks[jPos+1].text)
		if err != nil {
			return err
		}
		if vk != kindPercent {
			return jl.err("hedge floor requires a percent literal (0%%..100%%)")
		}
		if n > 100 {
			return jl.err("hedge floor exceeds 100%%")
		}
		floor = n
	}

	// 4. match survivors MARKS | nobody MARKS | done MARKS | lead MARKS ... end
	ml, err := nextLine("match")
	if err != nil {
		return err
	}
	cols, rows, err := st.parseHedgeMatch(ml, marksBind)
	if err != nil {
		return err
	}
	bodyWork := uint64(4 + len(rows))

	// 5. optional recourse [as ERR] ... end, followed by closing end
	cl, err := nextLine("end")
	if err != nil {
		return err
	}
	var hasRecourse, usesRuling bool
	var recourseErr string
	var recourseOps []actorOp
	var recourseWork uint64
	if isWordHead(cl.text, "recourse") {
		rToks, err := lexLine(cl, cl.text)
		if err != nil {
			return err
		}
		errVar, err := parseRecourseHeader(cl, rToks)
		if err != nil {
			return err
		}
		if errVar != "" {
			if !identifier.MatchString(errVar) || st.c.actorReserved(errVar) || errVar == param {
				return cl.err("invalid or reserved recourse error name %q", errVar)
			}
		}
		savedOps := st.p.ops
		savedBindings := st.bindings
		savedTallies := st.tallies
		savedPending := st.pending
		savedAwaited := st.awaitedGroup
		savedQueued := st.queued
		savedPoolQueued := st.poolQueued
		savedInRecourse := st.inRecourse
		savedRecRuling := st.recourseRuling

		st.p.ops = nil
		st.bindings = map[string]actorBinding{param: {vkind: kindText}}
		if errVar != "" {
			st.bindings[errVar] = actorBinding{vkind: kindText}
		}
		st.tallies = nil
		st.pending = nil
		st.awaitedGroup = nil
		st.queued = nil
		st.poolQueued = nil
		st.inRecourse = true
		st.recourseRuling = false

		stop, perr := st.parseBlock(true)
		recOps := st.p.ops
		recRuling := st.recourseRuling

		st.p.ops = savedOps
		st.bindings = savedBindings
		st.tallies = savedTallies
		st.pending = savedPending
		st.awaitedGroup = savedAwaited
		st.queued = savedQueued
		st.poolQueued = savedPoolQueued
		st.inRecourse = savedInRecourse
		st.recourseRuling = savedRecRuling

		if perr != nil {
			return perr
		}
		if stop != "end" {
			if stop == "else" {
				return cl.err("unexpected else in hedge recourse")
			}
			return l.err("missing end for hedge %q", name)
		}
		if len(recOps) == 0 {
			return cl.err("empty recourse block; use rest")
		}
		hasRecourse = true
		recourseErr = errVar
		recourseOps = recOps
		usesRuling = recRuling
		recourseWork = uint64(len(recOps))
	} else if cl.text != "end" {
		return cl.err("expected 'recourse' or 'end' to close hedge %q", name)
	}

	// Overflow-checked static declaration bounds.
	hiProd, prod := bits.Mul64(keep, depth-1)
	beamRounds, cryRounds := bits.Add64(1, prod, 0)
	if hiProd != 0 || cryRounds != 0 {
		return l.err("hedge %q round count overflows", name)
	}
	perRoundTickets, cryPer := bits.Add64(lad.maxArms, 1, 0)
	hiTkt, callTickets := bits.Mul64(beamRounds, perRoundTickets)
	if cryPer != 0 || hiTkt != 0 || callTickets > uint64(st.lim.Tickets) {
		return l.err("total actor tickets exceed %d", st.lim.Tickets)
	}
	if err := checkHedgeTicketNames(sl, ticket, beamRounds-1, lad.maxArms); err != nil {
		return err
	}
	if keep > uint64(st.lim.MailboxDepth) {
		return l.err("await a reply before exceeding %d outstanding messages to %s", st.lim.MailboxDepth, lad.pools[0])
	}
	hiWork, callWork := bits.Mul64(beamRounds, bodyWork)
	totalWork, cryWork := bits.Add64(callWork, recourseWork, 0)
	if hiWork != 0 || cryWork != 0 || totalWork > uint64(st.lim.ExpandedWork) {
		return l.err("expanded work exceeds %d instructions", st.lim.ExpandedWork)
	}

	h := &actorHedge{
		line:         l,
		name:         name,
		param:        param,
		keep:         keep,
		depth:        depth,
		beamRounds:   beamRounds,
		bodyWork:     bodyWork,
		recourseWork: recourseWork,
		conductor:    fromName,
		ladder:       lad,
		ticket:       ticket,
		tallyBind:    tallyBind,
		within:       within,
		marksBind:    marksBind,
		judgeActor:   judgeActor,
		floor:        floor,
		cols:         cols,
		rows:         rows,
		hasRecourse:  hasRecourse,
		recourseErr:  recourseErr,
		recourseOps:  recourseOps,
		usesRuling:   usesRuling,
	}
	if st.hedges == nil {
		st.hedges = make(map[string]*actorHedge)
	}
	st.hedges[name] = h
	st.p.hedges = append(st.p.hedges, h)
	return nil
}

func (st *actorState) parseHedgeMatch(ml line, marksBind string) ([4]string, []hedgeMatchRow, error) {
	var cols [4]string
	if !isWordHead(ml.text, "match") {
		return cols, nil, ml.err("expected match survivors %s | nobody %s | done %s | lead %s", marksBind, marksBind, marksBind, marksBind)
	}
	hdrToks, err := lexLine(ml, strings.TrimSpace(ml.text[len("match"):]))
	if err != nil {
		return cols, nil, err
	}
	parts, err := splitTopLevel(ml, hdrToks, "|")
	if err != nil {
		return cols, nil, err
	}
	if len(parts) != 4 {
		return cols, nil, ml.err("hedge match requires 4 columns (survivors, nobody, done, lead)")
	}
	seenCol := make(map[string]bool, 4)
	for i, cp := range parts {
		if len(cp) != 2 || cp[0].kind != tokWord || cp[1].kind != tokWord || cp[1].text != marksBind {
			return cols, nil, ml.err("expected 'METRIC %s' in hedge match column %d", marksBind, i+1)
		}
		metric := cp[0].text
		switch metric {
		case "survivors", "nobody", "done", "lead":
		default:
			return cols, nil, ml.err("unknown hedge match metric %q", metric)
		}
		if seenCol[metric] {
			return cols, nil, ml.err("duplicate hedge match metric %q", metric)
		}
		seenCol[metric] = true
		cols[i] = metric
	}

	var rows []hedgeMatchRow
	sawAllWild := false
	for len(st.c.lines) > 0 {
		rl := st.c.lines[0]
		st.c.lines = st.c.lines[1:]
		if rl.text == "end" {
			if len(rows) == 0 {
				return cols, nil, ml.err("match requires at least one row")
			}
			if !sawAllWild {
				return cols, nil, ml.err("last match row must be all wildcards (_)")
			}
			return cols, rows, nil
		}
		if isWordHead(rl.text, "recourse") {
			return cols, nil, rl.err("missing end for match before recourse")
		}
		if sawAllWild {
			return cols, nil, rl.err("unreachable match row after wildcard row")
		}
		lhsText, rhsText, err := splitMatchArrow(rl)
		if err != nil {
			return cols, nil, err
		}
		lhsToks, err := lexLine(rl, lhsText)
		if err != nil {
			return cols, nil, err
		}
		cellParts, err := splitTopLevel(rl, lhsToks, "|")
		if err != nil {
			return cols, nil, err
		}
		if len(cellParts) != 4 {
			return cols, nil, rl.err("match row has %d cells, expected 4", len(cellParts))
		}
		var cells [4]hedgeMatchCell
		allWild := true
		for i, cp := range cellParts {
			cell, err := parseHedgeCell(rl, cols[i], cp)
			if err != nil {
				return cols, nil, err
			}
			if !cell.wild {
				allWild = false
			}
			cells[i] = cell
		}
		if allWild {
			sawAllWild = true
		}
		ruling, err := parseHedgeRulingRHS(rl, rhsText, marksBind)
		if err != nil {
			return cols, nil, err
		}
		rows = append(rows, hedgeMatchRow{line: rl, cells: cells, ruling: ruling})
	}
	return cols, nil, ml.err("missing end for match")
}

func parseHedgeCell(l line, metric string, cp []tok) (hedgeMatchCell, error) {
	if len(cp) == 0 {
		return hedgeMatchCell{}, l.err("empty cell in match row")
	}
	if len(cp) == 1 && cp[0].kind == tokWord && cp[0].text == "_" {
		return hedgeMatchCell{wild: true}, nil
	}
	op := "=="
	pos := 0
	if cp[0].kind == tokOp {
		switch cp[0].text {
		case "<", "<=", ">", ">=", "==", "!=":
			op = cp[0].text
			pos = 1
		default:
			return hedgeMatchCell{}, l.err("unexpected operator %q in hedge match cell", cp[0].text)
		}
	}
	if pos+1 != len(cp) || cp[pos].kind != tokNum {
		return hedgeMatchCell{}, l.err("expected numeric literal in %s match cell", metric)
	}
	vk, n, _, err := parseNumberOrUnit(l, cp[pos].text)
	if err != nil {
		return hedgeMatchCell{}, err
	}
	if metric == "survivors" {
		if vk != kindPlain {
			return hedgeMatchCell{}, l.err("survivors match cell requires plain number, got %s", vk)
		}
		return hedgeMatchCell{op: op, val: n}, nil
	}
	if vk != kindPercent {
		return hedgeMatchCell{}, l.err("%s match cell requires percent, got %s", metric, vk)
	}
	if n > 100 {
		return hedgeMatchCell{}, l.err("%s match cell %d%% exceeds 100%%", metric, n)
	}
	return hedgeMatchCell{op: op, val: n}, nil
}

func parseHedgeRulingRHS(l line, rhsText, marksBind string) (string, error) {
	toks, err := lexLine(l, rhsText)
	if err != nil {
		return "", err
	}
	if len(toks) == 1 && toks[0].kind == tokWord {
		switch toks[0].text {
		case "escalate":
			return "escalate", nil
		case "deny":
			return "deny", nil
		}
	}
	if len(toks) == 3 && toks[0].kind == tokWord && toks[1].kind == tokWord && toks[2].kind == tokWord && toks[2].text == marksBind {
		switch {
		case toks[0].text == "grant" && toks[1].text == "top":
			return "grant_top", nil
		case toks[0].text == "defer" && toks[1].text == "top":
			return "defer_top", nil
		case toks[0].text == "defer" && toks[1].text == "leaders":
			return "defer_leaders", nil
		}
	}
	return "", l.err("expected grant top %s, defer top %s, defer leaders %s, escalate, or deny", marksBind, marksBind, marksBind)
}

func (st *actorState) parseActorRuling(l line, kind, restStr string) error {
	toks, err := lexLine(l, strings.TrimSpace(restStr))
	if err != nil {
		return err
	}
	uIdx, err := findTopLevelTokWord(l, toks, "unless")
	if err != nil {
		return err
	}
	beforeUnless := toks
	var unlessCond *cond
	if uIdx >= 0 {
		beforeUnless = toks[:uIdx]
		if uIdx+1 >= len(toks) {
			return l.err("expected condition after 'unless'")
		}
		ep := st.newEP(l, toks[uIdx+1:])
		unlessCond, err = ep.parseCond()
		if err != nil {
			return err
		}
		if ep.peek().kind != tokEOF {
			return l.err("unexpected %q in unless condition", ep.peek().text)
		}
	}
	bIdx, err := findTopLevelTokWord(l, beforeUnless, "because")
	if err != nil {
		return err
	}
	valToks := beforeUnless
	var reason *expr
	if bIdx >= 0 {
		valToks = beforeUnless[:bIdx]
		if bIdx+1 >= len(beforeUnless) {
			return l.err("expected message expression after 'because'")
		}
		rep := st.newEP(l, beforeUnless[bIdx+1:])
		reason, err = rep.parseValueExpr()
		if err != nil {
			return err
		}
		if rep.peek().kind != tokEOF {
			return l.err("unexpected %q after ruling reason", rep.peek().text)
		}
		if reason.vkind == kindBool {
			return l.err("because requires text, not bool")
		}
	}
	var val *expr
	if len(valToks) > 0 {
		vep := st.newEP(l, valToks)
		val, err = vep.parseValueExpr()
		if err != nil {
			return err
		}
		if vep.peek().kind != tokEOF {
			return l.err("unexpected %q in ruling value", vep.peek().text)
		}
	}
	st.p.hasActorRuling = true
	if st.inRecourse {
		st.recourseRuling = true
	}
	st.p.ops = append(st.p.ops, actorOp{
		line:   l,
		opKind: actorOpRuling,
		ruling: &actorRuling{kind: kind, val: val, reason: reason, unless: unlessCond},
	})
	return nil
}

func (st *actorState) tryParseHedgeCall(l line, bind, raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	openIdx := strings.IndexByte(raw, '(')
	if openIdx <= 0 {
		return false, nil
	}
	fn := strings.TrimSpace(raw[:openIdx])
	if !identifier.MatchString(fn) {
		return false, nil
	}
	h := st.hedges[fn]
	if h == nil {
		return false, nil
	}
	if st.inRecourse {
		return true, l.err("hedge call is not allowed inside hedge recourse")
	}
	toks, err := lexLine(l, raw)
	if err != nil {
		return true, err
	}
	if len(toks) < 4 || toks[1].kind != tokOp || toks[1].text != "(" || toks[len(toks)-1].kind != tokOp || toks[len(toks)-1].text != ")" {
		return true, l.err("expected %s(ARG)", fn)
	}
	// Verify the opening '(' closes at the very last token.
	depth := 0
	for i := 1; i < len(toks); i++ {
		if toks[i].kind == tokOp {
			if toks[i].text == "(" {
				depth++
			} else if toks[i].text == ")" {
				depth--
				if depth == 0 && i != len(toks)-1 {
					return true, l.err("unexpected %q after hedge call", toks[i+1].text)
				}
			}
		}
	}
	if depth != 0 {
		return true, l.err("unclosed '(' in hedge call")
	}
	argToks := toks[2 : len(toks)-1]
	if len(argToks) == 0 {
		return true, l.err("hedge %q requires 1 argument", fn)
	}
	ep := st.newEP(l, argToks)
	argExpr, err := ep.parseValueExpr()
	if err != nil {
		return true, err
	}
	if ep.peek().kind != tokEOF {
		return true, l.err("unexpected %q in hedge argument", ep.peek().text)
	}
	if argExpr.kind == exprLit && argExpr.isStr && argExpr.strVal == "" {
		return true, l.err("hedge argument cannot be empty")
	}
	if bind != "" && !st.checkFreshName(l, bind) {
		return true, l.err("duplicate or reserved name %q", bind)
	}
	if _, paused := st.paused[h.conductor]; paused || st.migrated[h.conductor] {
		return true, l.err("cannot call hedge from paused or migrated conductor %q", h.conductor)
	}
	if _, paused := st.paused[h.judgeActor]; paused || st.migrated[h.judgeActor] {
		return true, l.err("cannot call hedge with paused or migrated judge %q", h.judgeActor)
	}
	for _, pool := range h.ladder.pools {
		if m, ok := st.hasPausedMember(pool); ok {
			return true, l.err("cannot call hedge while pool member %s is paused", m)
		}
		if m, ok := st.hasMigratedMember(pool); ok {
			return true, l.err("cannot call hedge while pool member %s is migrated", m)
		}
	}

	baseRound, err := st.chargeHedgeCall(l, h, 1)
	if err != nil {
		return true, err
	}
	h.called = true
	if bind != "" {
		st.bindings[bind] = actorBinding{owner: h.conductor, vkind: kindUntagged}
	}
	st.p.ops = append(st.p.ops, actorOp{
		line:      l,
		opKind:    actorOpHedgeCall,
		bind:      bind,
		hedgeCall: &actorHedgeCall{hedge: h, arg: argExpr, baseRound: baseRound},
	})
	st.hedgeCalls++
	return true, nil
}

func (st *actorState) chargeHedgeCall(l line, h *actorHedge, mult uint64) (int, error) {
	hiR, totalRounds := bits.Mul64(h.beamRounds, mult)
	if hiR != 0 {
		return 0, l.err("hedge round count overflows")
	}
	perRoundTickets, cryP := bits.Add64(h.ladder.maxArms, 1, 0)
	hiT, callTickets := bits.Mul64(totalRounds, perRoundTickets)
	nextTickets, cryT := bits.Add64(uint64(st.totalTickets), callTickets, 0)
	if cryP != 0 || hiT != 0 || cryT != 0 || nextTickets > uint64(st.lim.Tickets) {
		return 0, l.err("total actor tickets exceed %d", st.lim.Tickets)
	}

	baseRound := st.hedgeTicketOffset[h.ticket]
	maxRound, cryM := bits.Add64(uint64(baseRound), totalRounds-1, 0)
	if cryM != 0 {
		return 0, l.err("hedge round count overflows")
	}
	if err := checkHedgeTicketNames(l, h.ticket, maxRound, h.ladder.maxArms); err != nil {
		return 0, err
	}

	for _, pool := range h.ladder.pools {
		nextPool, cryQ := bits.Add64(uint64(st.poolQueued[pool]), h.keep, 0)
		if cryQ != 0 || nextPool > uint64(st.lim.MailboxDepth) {
			return 0, l.err("await a reply before exceeding %d outstanding messages to %s", st.lim.MailboxDepth, pool)
		}
		for mem, q := range st.queued {
			if q > 0 && memberPool(mem) == pool {
				tot, cryMQ := bits.Add64(nextPool, uint64(q), 0)
				if cryMQ != 0 || tot > uint64(st.lim.MailboxDepth) {
					return 0, l.err("await a reply before exceeding %d outstanding messages to %s", st.lim.MailboxDepth, mem)
				}
			}
		}
	}
	jQueued, cryJQ := bits.Add64(uint64(st.queued[h.judgeActor]), h.keep, 0)
	if cryJQ != 0 || jQueued > uint64(st.lim.MailboxDepth) {
		return 0, l.err("await a reply before exceeding %d outstanding messages to %s", st.lim.MailboxDepth, h.judgeActor)
	}

	hiW, callWork := bits.Mul64(totalRounds, h.bodyWork)
	withRec, cryW1 := bits.Add64(callWork, h.recourseWork, 0)
	nextWork, cryW2 := bits.Add64(st.totalWork, withRec, 0)
	if hiW != 0 || cryW1 != 0 || cryW2 != 0 || nextWork > uint64(st.lim.ExpandedWork) {
		return 0, l.err("expanded work exceeds %d instructions", st.lim.ExpandedWork)
	}

	st.totalTickets = int(nextTickets)
	st.totalWork = nextWork
	if st.hedgeTicketOffset == nil {
		st.hedgeTicketOffset = make(map[string]int)
	}
	st.hedgeTicketOffset[h.ticket] = baseRound + int(totalRounds)
	return baseRound, nil
}

func checkHedgeTicketNames(l line, ticket string, maxRound, maxArms uint64) error {
	voiceTicket := fmt.Sprintf("%s__h%d[%d]", ticket, maxRound, maxArms-1)
	if len(voiceTicket) > 64 {
		return l.err("hedge ticket name %s exceeds 64 bytes", voiceTicket)
	}
	judgeTicket := fmt.Sprintf("%s__hj%d", ticket, maxRound)
	if len(judgeTicket) > 64 {
		return l.err("hedge judge ticket name %s exceeds 64 bytes", judgeTicket)
	}
	return nil
}

func (st *actorState) conflictsWithHedgeTicket(ticket string) bool {
	for _, h := range st.p.hedges {
		if strings.HasPrefix(ticket, h.ticket+"__h") {
			return true
		}
	}
	return false
}

func (st *actorState) validateHedges() error {
	for _, h := range st.p.hedges {
		for _, pool := range h.ladder.pools {
			role := st.actors[pool].role
			if !st.handlers[role+"/say"] {
				return h.line.err("no say handler for %s", pool)
			}
		}
		jRole := st.actors[h.judgeActor].role
		if !st.handlers[jRole+"/say"] {
			return h.line.err("no say handler for %s", h.judgeActor)
		}
	}
	return nil
}
