// Fari 2 statement parsers: frames, bindings, rulings, expect, serve, match, and return.

package compiler

import (
	"maps"
	"strings"

	"github.com/WillBeebe/fari/wire/grammar"
)

func (c *compiler) parseCondLine(l line, toks []tok) (*cond, error) {
	if len(toks) == 0 {
		return nil, l.err("expected condition")
	}
	p := exprParser{c: c, line: l, toks: toks}
	cd, err := p.parseCond()
	if err != nil {
		return nil, err
	}
	if p.pos != len(toks) {
		return nil, l.err("unexpected %q in condition", toks[p.pos].text)
	}
	return cd, nil
}

func (c *compiler) parseExprLine(l line, toks []tok) (*expr, error) {
	if len(toks) == 0 {
		return nil, l.err("expected value expression")
	}
	p := exprParser{c: c, line: l, toks: toks}
	e, err := p.parseValueExpr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(toks) {
		return nil, l.err("unexpected %q in expression", toks[p.pos].text)
	}
	return e, nil
}

func newServeInstr(l line, path, copyName string, v value, unless *cond) *instruction {
	ins := &instruction{line: l, op: "serve", name: path, copyName: copyName, cond: unless}
	if v.vkind == kindBool {
		ins.expr = boolExprMarker
	}
	return ins
}

func scanFrameHeader(s string) (name, who, kind string, pos int, ok bool) {
	name, pos, ok = scanLowerIdent(s, 0)
	if !ok {
		return "", "", "", 0, false
	}
	pos, _ = skipRegexSpaces(s, pos)
	if pos >= len(s) || s[pos] != '=' {
		return "", "", "", 0, false
	}
	pos, _ = skipRegexSpaces(s, pos+1)
	if pos >= len(s) || (s[pos] != 'a' && s[pos] != 'b') {
		return "", "", "", 0, false
	}
	who = s[pos : pos+1]
	var hasSpace bool
	pos, hasSpace = skipRegexSpaces(s, pos+1)
	if !hasSpace || pos >= len(s) || s[pos] != '<' {
		return "", "", "", 0, false
	}
	pos++
	kindStart := pos
	for pos < len(s) && s[pos] >= 'a' && s[pos] <= 'z' {
		pos++
	}
	if pos == kindStart || pos >= len(s) || s[pos] != '>' {
		return "", "", "", 0, false
	}
	return name, who, s[kindStart:pos], pos + 1, true
}

func hasFramePrefix(s string) bool {
	_, _, _, _, ok := scanFrameHeader(s)
	return ok
}

func scanOptionalAtReply(s string, pos int) (string, bool) {
	if pos == len(s) {
		return "", true
	}
	if !isRegexSpace(s[pos]) {
		return "", false
	}
	atPos, _ := skipRegexSpaces(s, pos)
	if atPos >= len(s) || s[atPos] != '@' {
		return "", false
	}
	reply, endPos, ok := scanLowerIdent(s, atPos+1)
	return reply, ok && endPos == len(s)
}

func parseFari2FrameLine(s string) (pf parsedFrame, isBoolLit, boolVal, ok bool) {
	var pos int
	pf.name, pf.who, pf.kind, pos, ok = scanFrameHeader(s)
	if !ok {
		return pf, false, false, false
	}
	if pos == len(s) {
		return pf, false, false, true
	}
	if isRegexSpace(s[pos]) {
		afterSpace, _ := skipRegexSpaces(s, pos)
		if afterSpace < len(s) && s[afterSpace] == '"' {
			qStart := afterSpace + 1
			if qEndRel := strings.IndexByte(s[qStart:], '"'); qEndRel >= 0 {
				qEnd := qStart + qEndRel
				if reply, rok := scanOptionalAtReply(s, qEnd+1); rok {
					pf.isQuoted = true
					pf.litText = s[qStart:qEnd]
					pf.reply = reply
					return pf, false, false, true
				}
			}
		}
		wordLen := 0
		bv := false
		if strings.HasPrefix(s[afterSpace:], "true") {
			wordLen, bv = 4, true
		} else if strings.HasPrefix(s[afterSpace:], "false") {
			wordLen, bv = 5, false
		}
		if wordLen > 0 {
			if reply, rok := scanOptionalAtReply(s, afterSpace+wordLen); rok {
				pf.reply = reply
				return pf, true, bv, true
			}
		}
	}

	gStart := pos
	for pos < len(s) && !isRegexSpace(s[pos]) {
		pos++
	}
	pf.glyphs = s[gStart:pos]
	if pos < len(s) {
		var hasSpace bool
		pos, hasSpace = skipRegexSpaces(s, pos)
		if !hasSpace || pos >= len(s) {
			return pf, false, false, false
		}
		if s[pos] == '$' {
			pf.copyName, pos, ok = scanLowerIdent(s, pos+1)
			if !ok {
				return pf, false, false, false
			}
			if pos < len(s) {
				pos, hasSpace = skipRegexSpaces(s, pos)
				if !hasSpace || pos >= len(s) {
					return pf, false, false, false
				}
			}
		}
		if pos < len(s) {
			if s[pos] != '@' {
				return pf, false, false, false
			}
			pf.reply, pos, ok = scanLowerIdent(s, pos+1)
			if !ok {
				return pf, false, false, false
			}
		}
		if pos != len(s) {
			return pf, false, false, false
		}
	}
	return pf, false, false, true
}

func (c *compiler) parseFari2Frame(l line, badMsg string) (*instruction, error) {
	pf, isBoolLit, boolVal, ok := parseFari2FrameLine(l.text)
	if !ok {
		return nil, l.err("%s", badMsg)
	}
	var ins *instruction
	var err error
	switch {
	case pf.isQuoted:
		var tokens []uint16
		tokens, err = textSymbolsLimit(l, pf.litText, c.lim.LiteralBytes)
		if err != nil {
			return nil, err
		}
		ins, err = c.buildFrameTokens(l, pf.name, pf.who, pf.kind, tokens, "", pf.reply)
	case isBoolLit:
		ins, err = c.buildFrameTokens(l, pf.name, pf.who, pf.kind, boolTokenSlice(boolVal), "", pf.reply)
	case pf.glyphs == "":
		ins, err = c.buildFrameTokens(l, pf.name, pf.who, pf.kind, emptyTokens, pf.copyName, pf.reply)
	default:
		if err = c.checkBindName(l, pf.name); err != nil {
			return nil, err
		}
		var tokens []uint16
		tokens, err = c.parseGlyphs(pf.glyphs, c.lim.FrameSymbols)
		if err != nil {
			return nil, l.err("%v", err)
		}
		ins, err = c.buildFrameChecked(l, pf.name, pf.who, pf.kind, tokens, pf.copyName, pf.reply)
	}
	if err != nil {
		return nil, err
	}
	copyBool := pf.copyName != "" && c.names[pf.copyName].vkind == kindBool
	if (isBoolLit || copyBool) && ins.kind != "part" && ins.kind != "end" && ins.kind != "cancel" {
		v := c.names[ins.name]
		v.vkind = kindBool
		c.names[ins.name] = v
	}
	return ins, nil
}

func (c *compiler) parseFari2Simple(l line) (*instruction, error) {
	if c.currentRefrain() != nil {
		if err := rejectRefrainImpureHead(l); err != nil {
			return nil, err
		}
	}
	if strings.HasPrefix(l.text, "remember") {
		if op, left, right, threshold, ok := parseMemoryOp(l.text); ok && op == "remember" {
			for _, name := range [2]string{left, right} {
				v, err := c.payload(l, name)
				if err != nil {
					return nil, err
				}
				if v.id == "" || v.count == 0 {
					return nil, l.err("memory needs nonempty verified receipts")
				}
			}
			return &instruction{line: l, op: "remember", left: left, right: right, threshold: threshold}, nil
		}
	}
	if isWordHead(l.text, "serve") {
		if ins, matched, err := c.parseServeWithUnless(l); matched {
			return ins, err
		}
		if path, copyName, ok := parseServe(l.text); ok {
			return c.buildServeInstr(l, path, copyName)
		}
	}
	if hasFramePrefix(l.text) {
		return c.parseFari2Frame(l, "invalid frame send")
	}
	toks, err := lexLine(l, l.text)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, l.err("expected statement")
	}
	if toks[0].kind == tokWord {
		switch toks[0].text {
		case "rest":
			if len(toks) != 1 {
				return nil, l.err("rest takes no arguments")
			}
			return &instruction{line: l, op: "rest"}, nil
		case "break":
			if len(toks) != 1 {
				return nil, l.err("break takes no arguments")
			}
			if c.outside == nil || !c.inActualLoop() {
				return nil, l.err("break requires a loop")
			}
			if err := c.finish(); err != nil {
				return nil, l.err("finish streams before break: %v", err)
			}
			return &instruction{line: l, op: "break"}, nil
		case "return":
			return c.parseReturnStmt(l, toks[1:])
		case "fail":
			return c.parseFailStmt(l, toks[1:])
		case "grant", "deny", "defer", "escalate":
			return c.parseRulingStmt(l, toks[0].text, toks[1:])
		case "recourse":
			return c.parseRecourseLadder(l, toks[1:])
		case "expect":
			return c.parseExpect(l, toks[1:])
		}
	}
	if len(toks) >= 2 && toks[0].kind == tokWord && toks[1].kind == tokOp && toks[1].text == "=" {
		return c.parseBindStmt(l, toks[0].text, toks[2:])
	}
	return nil, l.err("expected a simple statement in match row")
}

func isRulingWord(w string) bool {
	return w == "grant" || w == "deny" || w == "defer" || w == "escalate"
}

func (c *compiler) splitUnless(l line, rest []tok) ([]tok, *cond, error) {
	uIdx, err := findTopLevelTokWord(l, rest, "unless")
	if err != nil {
		return nil, nil, err
	}
	if uIdx < 0 {
		return rest, nil, nil
	}
	if uIdx+1 >= len(rest) {
		return nil, nil, l.err("expected condition after 'unless'")
	}
	cd, err := c.parseCondLine(l, rest[uIdx+1:])
	if err != nil {
		return nil, nil, err
	}
	return rest[:uIdx], cd, nil
}

func (c *compiler) parseFailStmt(l line, rest []tok) (*instruction, error) {
	body, unless, err := c.splitUnless(l, rest)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, l.err("fail requires a message expression")
	}
	msg, err := c.parseExprLine(l, body)
	if err != nil {
		return nil, err
	}
	if msg.vkind == kindBool {
		return nil, l.err("fail requires text, not bool")
	}
	return &instruction{line: l, op: "fail", expr: msg, cond: unless}, nil
}

func (c *compiler) parseServeWithUnless(l line) (*instruction, bool, error) {
	if !isWordHead(l.text, "serve") {
		return nil, false, nil
	}
	idx := findTopLevelWord(l.text, "unless")
	if idx < 0 {
		return nil, false, nil
	}
	head := strings.TrimSpace(l.text[:idx])
	tail := strings.TrimSpace(l.text[idx+len("unless"):])
	if c.outside != nil {
		if c.inEncore() {
			return nil, true, l.err("serve is not allowed inside encore")
		}
		return nil, true, l.err("serve must be outside a loop")
	}
	path, copyName, ok := parseServe(head)
	if !ok {
		return nil, true, l.err("expected serve /path $name before 'unless'")
	}
	v, err := c.payload(l, copyName)
	if err != nil {
		return nil, true, err
	}
	if v.id == "" || v.count == 0 {
		return nil, true, l.err("serve needs a nonempty verified receipt")
	}
	tailToks, err := lexLine(l, tail)
	if err != nil {
		return nil, true, err
	}
	if dup, err := findTopLevelTokWord(l, tailToks, "unless"); err != nil || dup >= 0 {
		return nil, true, l.err("duplicate \"unless\"")
	}
	if len(tailToks) == 0 {
		return nil, true, l.err("expected condition after 'unless'")
	}
	cd, err := c.parseCondLine(l, tailToks)
	if err != nil {
		return nil, true, err
	}
	return newServeInstr(l, path, copyName, v, cd), true, nil
}

func (c *compiler) parseRulingStmt(l line, kind string, rest []tok) (*instruction, error) {
	beforeUnless, unless, err := c.splitUnless(l, rest)
	if err != nil {
		return nil, err
	}
	bIdx, err := findTopLevelTokWord(l, beforeUnless, "because")
	if err != nil {
		return nil, err
	}
	valToks := beforeUnless
	var reason *expr
	if bIdx >= 0 {
		valToks = beforeUnless[:bIdx]
		if bIdx+1 >= len(beforeUnless) {
			return nil, l.err("expected message expression after 'because'")
		}
		reason, err = c.parseExprLine(l, beforeUnless[bIdx+1:])
		if err != nil {
			return nil, err
		}
		if reason.vkind == kindBool {
			return nil, l.err("because requires text, not bool")
		}
	}
	var val *expr
	if len(valToks) > 0 {
		val, err = c.parseExprLine(l, valToks)
		if err != nil {
			return nil, err
		}
	}
	c.sends++
	return &instruction{line: l, op: "ruling", kind: kind, expr: val, reason: reason, cond: unless}, nil
}

func (c *compiler) parseRecourseLadder(l line, rest []tok) (*instruction, error) {
	if len(rest) == 0 {
		return nil, l.err("recourse ladder requires at least one expression")
	}
	if rest[0].kind == tokWord && rest[0].text == "as" {
		return nil, l.err("recourse ladder cannot start with reserved word 'as'")
	}
	beforeUnless, unless, err := c.splitUnless(l, rest)
	if err != nil {
		return nil, err
	}
	if len(beforeUnless) == 0 {
		return nil, l.err("recourse ladder requires at least one expression")
	}
	p := exprParser{c: c, line: l, toks: beforeUnless}
	var items []*expr
	for {
		if p.peek().kind == tokEOF || (p.peek().kind == tokOp && p.peek().text == ",") {
			return nil, l.err("empty item in recourse ladder")
		}
		e, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if e.vkind == kindBool {
			return nil, l.err("recourse ladder cannot contain bool")
		}
		items = append(items, e)
		if p.peek().kind == tokOp && p.peek().text == "," {
			p.pos++
			continue
		}
		break
	}
	if p.pos != len(beforeUnless) {
		return nil, l.err("unexpected %q in recourse ladder", beforeUnless[p.pos].text)
	}
	c.sends++
	return &instruction{line: l, op: "recourse_ladder", matchCols: items, cond: unless}, nil
}

func (c *compiler) parseBindStmt(l line, name string, rest []tok) (*instruction, error) {
	if err := c.checkBindName(l, name); err != nil {
		return nil, err
	}
	if len(rest) == 0 {
		return nil, l.err("expected expression after '='")
	}
	rIdx, err := findTopLevelTokWord(l, rest, "recourse")
	if err != nil {
		return nil, err
	}
	rhsToks := rest
	var fb *expr
	if rIdx >= 0 {
		rhsToks = rest[:rIdx]
		if len(rhsToks) == 0 {
			return nil, l.err("expected expression before 'recourse'")
		}
		if rIdx+1 >= len(rest) {
			return nil, l.err("expected fallback expression after 'recourse'")
		}
		fb, err = c.parseExprLine(l, rest[rIdx+1:])
		if err != nil {
			return nil, err
		}
	}
	rhs, err := c.parseExprLine(l, rhsToks)
	if err != nil {
		return nil, err
	}
	vk, cnt := rhs.vkind, rhs.count
	if fb != nil {
		ep := exprParser{c: c, line: l}
		vk, err = ep.unifyAnyKind("recourse", rhs.vkind, fb.vkind)
		if err != nil {
			return nil, err
		}
		if fb.count > cnt {
			cnt = fb.count
		}
	}
	ins := &instruction{line: l, op: "bind", name: name, expr: rhs, reason: fb}
	c.names[name] = value{count: cnt, vkind: vk, definition: ins}
	return ins, nil
}

func (c *compiler) parseMatchBindRHS(rl line, rhsText string, isRecourse bool, boundKind *valKind, maxCount *int) (*expr, *expr, error) {
	rhsToks, err := lexLine(rl, rhsText)
	if err != nil {
		return nil, nil, err
	}
	if len(rhsToks) == 0 {
		if isRecourse {
			return nil, nil, rl.err("expected result after '->' in recourse")
		}
		return nil, nil, rl.err("expected result after '->' in match row")
	}
	if rhsToks[0].kind == tokWord && rhsToks[0].text == "rest" {
		return nil, nil, rl.err("rest is not allowed on the right-hand side of a match binding")
	}
	if rhsToks[0].kind == tokWord && rhsToks[0].text == "fail" {
		if len(rhsToks) < 2 {
			return nil, nil, rl.err("fail requires a message expression")
		}
		fe, err := c.parseExprLine(rl, rhsToks[1:])
		if err != nil {
			return nil, nil, err
		}
		if fe.vkind == kindBool {
			return nil, nil, rl.err("fail requires text, not bool")
		}
		return nil, fe, nil
	}
	ve, err := c.parseExprLine(rl, rhsToks)
	if err != nil {
		return nil, nil, err
	}
	if ve.count > *maxCount {
		*maxCount = ve.count
	}
	if ve.vkind != kindUntagged {
		if *boundKind != kindUntagged && *boundKind != ve.vkind {
			if isRecourse {
				return nil, nil, rl.err("match recourse returns incompatible kind %s (expected %s)", ve.vkind, *boundKind)
			}
			return nil, nil, rl.err("match rows return incompatible kinds %s and %s", *boundKind, ve.vkind)
		}
		*boundKind = ve.vkind
	}
	return ve, nil, nil
}

func (c *compiler) parseExpect(l line, rest []tok) (*instruction, error) {
	depth, becauseIdx := 0, -1
	for i, t := range rest {
		if t.kind == tokOp {
			if t.text == "(" {
				depth++
			} else if t.text == ")" {
				depth--
			}
		} else if depth == 0 && t.kind == tokWord && t.text == "because" {
			if becauseIdx >= 0 {
				return nil, l.err("duplicate 'because' in expect")
			}
			becauseIdx = i
		}
	}
	var condToks []tok
	var reason *expr
	expectText := l.text
	if becauseIdx >= 0 {
		condToks = rest[:becauseIdx]
		if becauseIdx+1 >= len(rest) {
			return nil, l.err("expected message expression after 'because'")
		}
		var err error
		reason, err = c.parseExprLine(l, rest[becauseIdx+1:])
		if err != nil {
			return nil, err
		}
		if reason.vkind == kindBool {
			return nil, l.err("because requires text, not bool")
		}
		idx := int(rest[becauseIdx].off)
		if idx == 0 {
			idx = findTopLevelBecause(l.text)
		}
		if idx > 0 {
			expectText = strings.TrimSpace(l.text[:idx])
		}
	} else {
		condToks = rest
	}
	cd, err := c.parseCondLine(l, condToks)
	if err != nil {
		return nil, err
	}
	return &instruction{line: l, op: "expect", cond: cd, reason: reason, expectText: expectText}, nil
}

func (c *compiler) legacyCompareInstr(l line) (*instruction, bool, error) {
	op, left, test, right, ok := parseCompare(l.text)
	if !ok || c.isReserved(left) || c.isReserved(right) {
		return nil, false, nil
	}
	lv, err := c.payload(l, left)
	if err != nil {
		return nil, true, err
	}
	rv, err := c.payload(l, right)
	if err != nil {
		return nil, true, err
	}
	if lv.vkind != kindUntagged && rv.vkind != kindUntagged && lv.vkind != rv.vkind {
		return nil, true, l.err("operator %s cannot compare %s and %s", test, lv.vkind, rv.vkind)
	}
	return &instruction{line: l, op: op, left: left, test: test, right: right}, true, nil
}

func (c *compiler) buildServeInstr(l line, path, copyName string) (*instruction, error) {
	if c.outside != nil {
		if c.inEncore() {
			return nil, l.err("serve is not allowed inside encore")
		}
		return nil, l.err("serve must be outside a loop")
	}
	v, err := c.payload(l, copyName)
	if err != nil {
		return nil, err
	}
	if v.id == "" || v.count == 0 {
		return nil, l.err("serve needs a nonempty verified receipt")
	}
	return newServeInstr(l, path, copyName, v, nil), nil
}

func (c *compiler) appendRulingLine(l line, kind string) error {
	toks, err := lexLine(l, l.text)
	if err != nil {
		return err
	}
	ins, err := c.parseRulingStmt(l, kind, toks[1:])
	if err != nil {
		return err
	}
	c.ir = append(c.ir, ins)
	return nil
}

// parseFari2Stmt handles fari 2 statements that go beyond fari 1 grammar.
// It returns handled=false when the line should fall through to fari 1 send/memory/serve handling.
func (c *compiler) parseFari2Stmt(l line) (bool, error) {
	if isWordHead(l.text, "refrain") {
		if c.currentRefrain() != nil {
			return true, l.err("nested refrain declarations are not allowed")
		}
		return true, l.err("refrain declarations must appear at top level before body statements")
	}
	if isWordHead(l.text, "decision") {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		return true, c.parseDecision(l, toks)
	}
	if c.hasDecision {
		return true, l.err("cannot mix decision blocks with top-level statements")
	}
	if c.currentRefrain() != nil {
		if err := rejectRefrainImpureHead(l); err != nil {
			return true, err
		}
	}
	if inDecisionGuard(c.ir) && isWordHead(l.text, "memory") {
		return true, l.err("memory declarations are not allowed inside decision blocks")
	}
	switch l.text[0] {
	case 'r':
		if isWordHead(l.text, "return") {
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			ins, err := c.parseReturnStmt(l, toks[1:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
		if isWordHead(l.text, "rest") {
			if l.text != "rest" {
				return true, l.err("rest takes no arguments")
			}
			c.ir = append(c.ir, &instruction{line: l, op: "rest"})
			return true, nil
		}
		if isWordHead(l.text, "recourse") {
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			if len(toks) == 1 || (len(toks) >= 2 && toks[1].kind == tokWord && toks[1].text == "as") {
				if (inRefrainGuard(c.ir) || inEncoreGuard(c.ir)) && c.blockDepth == 0 {
					return true, c.parseBlockRecourse(l, toks)
				}
				return true, c.parseTailRecourse(l, toks)
			}
			ins, err := c.parseRecourseLadder(l, toks[1:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
	case 'e':
		if isWordHead(l.text, "encore") {
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			return true, c.parseEncore(l, toks)
		}
		if isWordHead(l.text, "escalate") {
			return true, c.appendRulingLine(l, "escalate")
		}
		if isWordHead(l.text, "expect") {
			if l.text == "expect" {
				return true, l.err("expected condition after 'expect'")
			}
			if ins, matched, err := c.legacyCompareInstr(l); matched {
				if err != nil {
					return true, err
				}
				c.ir = append(c.ir, ins)
				return true, nil
			}
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			ins, err := c.parseExpect(l, toks[1:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
	case 'i':
		if isWordHead(l.text, "input") {
			if inDecisionGuard(c.ir) {
				return true, l.err("input declarations must appear at the start of the decision")
			}
			return true, l.err("input declarations must appear immediately after 'fari %d'", c.version)
		}
		if isWordHead(l.text, "if") {
			if l.text == "if" {
				return true, l.err("expected condition after 'if'")
			}
			if strings.HasPrefix(l.text, "if recalled") {
				return false, nil
			}
			if ins, matched, err := c.legacyCompareInstr(l); matched {
				if err != nil {
					return true, err
				}
				c.ir = append(c.ir, ins)
				return true, c.branch(l)
			}
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			cd, err := c.parseCondLine(l, toks[1:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, &instruction{line: l, op: "if", cond: cd})
			return true, c.branch(l)
		}
	case 's':
		if isWordHead(l.text, "set") {
			return true, l.err("set and phrases declarations must appear before body statements")
		}
		if isWordHead(l.text, "serve") {
			if ins, matched, err := c.parseServeWithUnless(l); matched {
				if err != nil {
					return true, err
				}
				c.ir = append(c.ir, ins)
				return true, nil
			}
			if path, copyName, ok := parseServe(l.text); ok {
				ins, err := c.buildServeInstr(l, path, copyName)
				if err != nil {
					return true, err
				}
				c.ir = append(c.ir, ins)
				return true, nil
			}
		}
	case 'p':
		if isWordHead(l.text, "phrases") {
			return true, l.err("set and phrases declarations must appear before body statements")
		}
	case 'f':
		if isWordHead(l.text, "fail") {
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			ins, err := c.parseFailStmt(l, toks[1:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
	case 'g':
		if isWordHead(l.text, "grant") {
			return true, c.appendRulingLine(l, "grant")
		}
	case 'd':
		for _, rw := range [2]string{"deny", "defer"} {
			if isWordHead(l.text, rw) {
				return true, c.appendRulingLine(l, rw)
			}
		}
	case 'b':
		if isWordHead(l.text, "because") {
			return true, l.err("standalone 'because' is not allowed")
		}
	case 'u':
		if isWordHead(l.text, "unless") {
			return true, l.err("standalone 'unless' is not allowed")
		}
	case 'm':
		if isWordHead(l.text, "match") {
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			return true, c.parseMatch(l, "", toks[1:])
		}
	}
	if hasFramePrefix(l.text) {
		ins, err := c.parseFari2Frame(l, "expected name = a|b <kind> with optional symbols and @reply, if, expect, remember or serve")
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, ins)
		return true, nil
	}
	// Check for assignment: IDENT = match ... or IDENT = value_expr.
	if eq := strings.IndexByte(l.text, '='); eq > 0 && (eq+1 >= len(l.text) || l.text[eq+1] != '=') {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		if len(toks) >= 2 && toks[0].kind == tokWord && toks[1].kind == tokOp && toks[1].text == "=" {
			name := toks[0].text
			if len(toks) >= 3 && toks[2].kind == tokWord && toks[2].text == "match" {
				if err := c.checkBindName(l, name); err != nil {
					return true, err
				}
				return true, c.parseMatch(l, name, toks[3:])
			}
			ins, err := c.parseBindStmt(l, name, toks[2:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
	}
	return false, nil
}

func (c *compiler) parseMatch(l line, target string, colToks []tok) error {
	c.branches++
	if c.branches > c.lim.StreamIfs {
		return l.err("at most %d if statements per program", c.lim.StreamIfs)
	}
	if len(colToks) == 0 {
		return l.err("match requires at least one column expression")
	}
	colParts, err := splitTopLevel(l, colToks, "|")
	if err != nil {
		return err
	}
	cols := make([]*expr, len(colParts))
	for i, cp := range colParts {
		if len(cp) == 0 {
			return l.err("empty column expression in match")
		}
		e, err := c.parseExprLine(l, cp)
		if err != nil {
			return err
		}
		cols[i] = e
	}

	isStmt := target == ""
	var basePaths []grammar.Checker
	var exitPaths []grammar.Checker
	sawPureRow := false
	outer := c.names
	if isStmt {
		if err := c.finish(); err != nil {
			return l.err("finish streams before match: %v", err)
		}
		basePaths = c.paths
	}

	var rows []matchRow
	sawAllWild := false
	sawRecourse := false
	boundKind := kindUntagged
	maxCount := 0
	for len(c.lines) > 0 {
		rl := c.lines[0]
		if rl.text == "end" {
			c.lines = c.lines[1:]
			if len(rows) == 0 {
				return l.err("match requires at least one row")
			}
			if !sawAllWild {
				return l.err("last match row must be all wildcards (_)")
			}
			if isStmt {
				if len(exitPaths) == 0 {
					c.paths = basePaths
				} else {
					if sawPureRow {
						exitPaths = append(exitPaths, basePaths...)
					}
					if err := c.mergePaths(exitPaths, outer, l); err != nil {
						return err
					}
				}
				c.names = outer
				c.ir = append(c.ir, &instruction{line: l, op: "match_stmt", matchCols: cols, matchRows: rows})
			} else {
				ins := &instruction{line: l, op: "match_bind", name: target, matchCols: cols, matchRows: rows}
				c.ir = append(c.ir, ins)
				c.names[target] = value{count: maxCount, vkind: boundKind, definition: ins}
			}
			return nil
		}
		c.lines = c.lines[1:]
		c.work++
		if c.work > c.lim.ExpandedWork {
			return rl.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
		}
		if isWordHead(rl.text, "recourse") {
			if sawRecourse {
				return rl.err("duplicate recourse block in match")
			}
			if len(rows) == 0 || !sawAllWild {
				return rl.err("recourse in match must follow the final wildcard row")
			}
			sawRecourse = true
			if !isStmt {
				lhsText, rhsText, err := splitMatchArrow(rl)
				if err != nil {
					return err
				}
				lhsToks, err := lexLine(rl, lhsText)
				if err != nil {
					return err
				}
				errVar, err := parseRecourseHeader(rl, lhsToks)
				if err != nil {
					return err
				}
				if errVar != "" {
					if errVar == target {
						return rl.err("duplicate or reserved name %q", errVar)
					}
					if err := c.checkBindName(rl, errVar); err != nil {
						return err
					}
					if len(outer) > 0 {
						c.names = maps.Clone(outer)
					} else {
						c.names = map[string]value{}
					}
					c.names[errVar] = value{count: c.lim.InputSymbols, vkind: kindText}
				}
				ve, fe, err := c.parseMatchBindRHS(rl, rhsText, true, &boundKind, &maxCount)
				c.names = outer
				if err != nil {
					return err
				}
				rows = append(rows, matchRow{line: rl, isRecourse: true, errVar: errVar, valExpr: ve, failExpr: fe})
				continue
			}
			hdrToks, err := lexLine(rl, rl.text)
			if err != nil {
				return err
			}
			errVar, err := parseRecourseHeader(rl, hdrToks)
			if err != nil {
				return err
			}
			body, recPaths, err := c.parseRecourseBlock(rl, errVar, outer, clonePaths(basePaths), l, "match recourse", "match recourse")
			if err != nil {
				return err
			}
			exitPaths = append(exitPaths, recPaths...)
			rows = append(rows, matchRow{line: rl, isRecourse: true, errVar: errVar, body: body})
			continue
		}
		if sawRecourse {
			return rl.err("unreachable match row after recourse")
		}
		if sawAllWild {
			return rl.err("unreachable match row after wildcard row")
		}
		lhsText, rhsText, err := splitMatchArrow(rl)
		if err != nil {
			return err
		}
		lhsToks, err := lexLine(rl, lhsText)
		if err != nil {
			return err
		}
		cellParts, err := splitTopLevel(rl, lhsToks, "|")
		if err != nil {
			return err
		}
		if len(cellParts) != len(cols) {
			return rl.err("match row has %d cells, expected %d", len(cellParts), len(cols))
		}
		cells := make([]matchCell, len(cols))
		allWild := true
		for i, cp := range cellParts {
			if len(cp) == 0 {
				return rl.err("empty cell in match row")
			}
			p := exprParser{c: c, line: rl, toks: cp}
			cell, err := p.parseCell(cols[i].vkind)
			if err != nil {
				return err
			}
			if p.pos != len(cp) {
				return rl.err("unexpected %q in match cell", cp[p.pos].text)
			}
			if cell.kind != cellWild {
				allWild = false
			}
			cells[i] = cell
		}
		if allWild {
			sawAllWild = true
		}
		if rhsText == "" {
			return rl.err("expected result after '->' in match row")
		}
		row := matchRow{line: rl, cells: cells}
		if isStmt {
			isFrame := hasFramePrefix(rhsText)
			isAssign := isFrame || isAssignHead(rhsText)
			if isAssign {
				if len(outer) > 0 {
					c.names = maps.Clone(outer)
				} else {
					c.names = map[string]value{}
				}
			} else {
				c.names = outer
			}
			if isFrame {
				c.paths = clonePaths(basePaths)
			} else {
				c.paths = basePaths
			}
			stmt, err := c.parseFari2Simple(line{num: rl.num, text: rhsText})
			if err != nil {
				c.names = outer
				c.paths = basePaths
				return err
			}
			if isFrame {
				if err := c.finish(); err != nil {
					c.names = outer
					c.paths = basePaths
					return rl.err("finish streams inside match row: %v", err)
				}
				exitPaths = append(exitPaths, c.paths...)
			} else {
				sawPureRow = true
			}
			c.names = outer
			c.paths = basePaths
			row.stmt = stmt
		} else {
			ve, fe, err := c.parseMatchBindRHS(rl, rhsText, false, &boundKind, &maxCount)
			if err != nil {
				return err
			}
			row.valExpr, row.failExpr = ve, fe
		}
		rows = append(rows, row)
	}
	return l.err("missing end for match")
}

func (c *compiler) parseReturnStmt(l line, rest []tok) (*instruction, error) {
	if c.currentRefrain() == nil {
		return nil, l.err("return is only allowed inside a refrain")
	}
	if len(rest) == 0 {
		return nil, l.err("return requires a value expression")
	}
	val, err := c.parseExprLine(l, rest)
	if err != nil {
		return nil, err
	}
	return &instruction{line: l, op: "return", expr: val}, nil
}
