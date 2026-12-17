// Fari 2 expression, condition, predicate, and match-cell recursive-descent parser.

package compiler

type exprParser struct {
	c    *compiler
	line line
	toks []tok
	pos  int
}

func (p *exprParser) peek() tok {
	if p.pos >= len(p.toks) {
		return tok{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *exprParser) next() tok {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *exprParser) parseLiteral() (*expr, error) {
	t := p.peek()
	switch t.kind {
	case tokGlyph:
		p.pos++
		tokens, err := p.c.parseGlyphs(t.text, p.c.lim.FrameSymbols)
		if err != nil {
			return nil, p.line.err("%v", err)
		}
		return &expr{kind: exprLit, vkind: kindUntagged, count: len(tokens), tokens: tokens}, nil
	case tokString:
		p.pos++
		tokens, err := textSymbolsLimit(p.line, t.text, p.c.lim.LiteralBytes)
		if err != nil {
			return nil, err
		}
		return &expr{kind: exprLit, vkind: kindText, count: len(tokens), tokens: tokens, isStr: true, strVal: t.text}, nil
	case tokNum:
		p.pos++
		vk, n, tokens, err := parseNumberOrUnit(p.line, t.text)
		if err != nil {
			return nil, err
		}
		return &expr{kind: exprLit, vkind: vk, count: len(tokens), tokens: tokens, isNum: true, numVal: n}, nil
	case tokWord:
		if t.text == "true" {
			p.pos++
			return &expr{kind: exprLit, vkind: kindBool, count: 1, tokens: boolTokenSlice(true), isBool: true, boolVal: true}, nil
		}
		if t.text == "false" {
			p.pos++
			return &expr{kind: exprLit, vkind: kindBool, count: 1, tokens: boolTokenSlice(false), isBool: true, boolVal: false}, nil
		}
		return nil, p.line.err("expected literal")
	case tokOp:
		if t.text == "-" || t.text == "+" {
			return nil, p.line.err("signed decimal literals are not supported")
		}
		return nil, p.line.err("expected literal, got %q", t.text)
	default:
		return nil, p.line.err("expected literal")
	}
}

func (p *exprParser) unifyAnyKind(op string, kinds ...valKind) (valKind, error) {
	unified := kindUntagged
	for _, k := range kinds {
		if k == kindUntagged {
			continue
		}
		if unified != kindUntagged && unified != k {
			return kindUntagged, p.line.err("operator %s cannot combine %s and %s", op, unified, k)
		}
		unified = k
	}
	return unified, nil
}

func (p *exprParser) unifyNumericKind(op string, kinds ...valKind) (valKind, error) {
	unified := kindUntagged
	for _, k := range kinds {
		if k == kindText || k == kindBool {
			return kindUntagged, p.line.err("operator %s cannot use %s", op, k)
		}
		if k == kindUntagged {
			continue
		}
		if unified != kindUntagged && unified != k {
			return kindUntagged, p.line.err("operator %s cannot combine %s and %s", op, unified, k)
		}
		unified = k
	}
	return unified, nil
}

func (p *exprParser) checkBinKind(op string, lk, rk valKind) (valKind, error) {
	if lk == kindText || lk == kindBool {
		return kindUntagged, p.line.err("operator %s cannot use %s", op, lk)
	}
	if rk == kindText || rk == kindBool {
		return kindUntagged, p.line.err("operator %s cannot use %s", op, rk)
	}
	switch op {
	case "plus", "minus":
		return p.unifyNumericKind(op, lk, rk)
	case "times":
		if lk == kindPlain {
			return rk, nil
		}
		if rk == kindPlain {
			return lk, nil
		}
		if lk == kindUntagged {
			return rk, nil
		}
		if rk == kindUntagged {
			return lk, nil
		}
		return kindUntagged, p.line.err("operator times cannot multiply %s and %s", lk, rk)
	case "divided by":
		if rk == kindPlain {
			return lk, nil
		}
		if lk == kindUntagged || rk == kindUntagged {
			return kindUntagged, nil
		}
		if lk == rk {
			return kindPlain, nil
		}
		return kindUntagged, p.line.err("operator divided by cannot divide %s by %s", lk, rk)
	case "percent of":
		if lk != kindPercent && lk != kindPlain && lk != kindUntagged {
			return kindUntagged, p.line.err("operator percent of requires percent or plain left operand, got %s", lk)
		}
		return rk, nil
	}
	return kindUntagged, nil
}

func (p *exprParser) parseValueExpr() (*expr, error) {
	if p.peek().kind == tokWord && p.peek().text == "prefer" {
		return p.parsePreferExpr()
	}
	return p.parseAddExpr()
}

func (p *exprParser) parsePreferExpr() (*expr, error) {
	p.pos++ // consume "prefer"
	first, err := p.parseAddExpr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokWord || p.peek().text != "over" {
		return nil, p.line.err("prefer requires 'over'")
	}
	args := []*expr{first}
	var kindsBuf [8]valKind
	kinds := append(kindsBuf[:0], first.vkind)
	maxCount := first.count
	for p.peek().kind == tokWord && p.peek().text == "over" {
		p.pos++
		arg, err := p.parseAddExpr()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		kinds = append(kinds, arg.vkind)
		if arg.count > maxCount {
			maxCount = arg.count
		}
	}
	var guard *cond
	var unless bool
	if p.peek().kind == tokWord && (p.peek().text == "if" || p.peek().text == "unless") {
		if len(args) != 2 {
			return nil, p.line.err("prefer with if/unless requires exactly two operands")
		}
		unless = p.next().text == "unless"
		guard, err = p.parseCond()
		if err != nil {
			return nil, err
		}
	}
	vk, err := p.unifyAnyKind("prefer", kinds...)
	if err != nil {
		return nil, err
	}
	return &expr{kind: exprPrefer, vkind: vk, count: maxCount, args: args, preferCond: guard, preferUnless: unless}, nil
}

func (p *exprParser) parseBestOfExpr() (*expr, error) {
	p.pos++ // consume "best"
	if p.peek().kind != tokWord || p.peek().text != "of" {
		return nil, p.line.err("expected 'of' after 'best'")
	}
	p.pos++
	if p.peek().kind == tokEOF || (p.peek().kind == tokWord && p.peek().text == "by") {
		return nil, p.line.err("best of requires at least one candidate")
	}
	var cands, scores []*expr
	var candKindsBuf, scoreKindsBuf [8]valKind
	candKinds := candKindsBuf[:0]
	scoreKinds := scoreKindsBuf[:0]
	maxCount := 0
	for {
		cand, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokOp || p.peek().text != ":" {
			return nil, p.line.err("expected ':' after candidate in best of")
		}
		p.pos++
		score, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		cands = append(cands, cand)
		scores = append(scores, score)
		candKinds = append(candKinds, cand.vkind)
		scoreKinds = append(scoreKinds, score.vkind)
		if cand.count > maxCount {
			maxCount = cand.count
		}
		if p.peek().kind == tokOp && p.peek().text == "," {
			p.pos++
			if p.peek().kind == tokEOF || (p.peek().kind == tokWord && p.peek().text == "by") {
				return nil, p.line.err("empty candidate in best of")
			}
			continue
		}
		break
	}
	if p.peek().kind != tokWord || p.peek().text != "by" {
		return nil, p.line.err("expected 'by' after candidates in best of")
	}
	p.pos++
	ord := p.next()
	if ord.kind != tokWord || (ord.text != "highest" && ord.text != "lowest") {
		return nil, p.line.err("expected 'highest' or 'lowest' after 'by'")
	}
	tb := "first"
	if p.peek().kind == tokWord && p.peek().text == "tiebreak" {
		p.pos++
		mode := p.next()
		if mode.kind != tokWord || (mode.text != "first" && mode.text != "last" && mode.text != "lexical" && mode.text != "fail") {
			return nil, p.line.err("expected 'first', 'last', 'lexical' or 'fail' after 'tiebreak'")
		}
		tb = mode.text
	}
	if _, err := p.unifyNumericKind("best of", scoreKinds...); err != nil {
		return nil, err
	}
	vk, err := p.unifyAnyKind("best of", candKinds...)
	if err != nil {
		return nil, err
	}
	return &expr{kind: exprBestOf, op: ord.text, tiebreak: tb, vkind: vk, count: maxCount, args: cands, scores: scores}, nil
}

func (p *exprParser) parseAddExpr() (*expr, error) {
	left, err := p.parseMulExpr()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokWord && (p.peek().text == "plus" || p.peek().text == "minus") {
		op := p.next().text
		right, err := p.parseMulExpr()
		if err != nil {
			return nil, err
		}
		vk, err := p.checkBinKind(op, left.vkind, right.vkind)
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBin, op: op, vkind: vk, count: 16, left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parseMulExpr() (*expr, error) {
	left, err := p.parsePrimaryExpr()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokWord {
		op := ""
		switch p.peek().text {
		case "times":
			p.pos++
			op = "times"
		case "divided":
			p.pos++
			if p.peek().kind != tokWord || p.peek().text != "by" {
				return nil, p.line.err("expected 'by' after 'divided'")
			}
			p.pos++
			op = "divided by"
		case "percent":
			p.pos++
			if p.peek().kind != tokWord || p.peek().text != "of" {
				return nil, p.line.err("expected 'of' after 'percent'")
			}
			p.pos++
			op = "percent of"
		default:
			return left, nil
		}
		right, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		vk, err := p.checkBinKind(op, left.vkind, right.vkind)
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBin, op: op, vkind: vk, count: 16, left: left, right: right}
	}
	return left, nil
}

func (p *exprParser) parsePrimaryExpr() (*expr, error) {
	t := p.peek()
	if t.kind == tokOp && t.text == "(" {
		p.pos++
		inner, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokOp || p.peek().text != ")" {
			return nil, p.line.err("missing closing ')' in expression")
		}
		p.pos++
		return inner, nil
	}
	if t.kind == tokWord && t.text == "best" {
		return p.parseBestOfExpr()
	}
	if t.kind == tokWord && (t.text == "first" || t.text == "count") {
		kw := p.next().text
		if p.peek().kind != tokWord || p.peek().text != "of" {
			return nil, p.line.err("expected 'of' after %q", kw)
		}
		p.pos++
		arg, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		if arg.vkind.isNumeric() || arg.vkind == kindBool {
			return nil, p.line.err("%s of cannot inspect %s", kw, arg.vkind)
		}
		if kw == "first" {
			return &expr{kind: exprFirstOf, vkind: kindText, count: arg.count, left: arg}, nil
		}
		return &expr{kind: exprCountOf, vkind: kindPlain, count: 16, left: arg}, nil
	}
	if t.kind == tokWord && t.text == "after" {
		p.pos++
		arg, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		if arg.vkind.isNumeric() || arg.vkind == kindBool {
			return nil, p.line.err("after cannot inspect %s", arg.vkind)
		}
		return &expr{kind: exprAfter, vkind: kindText, count: arg.count, left: arg}, nil
	}
	if t.kind == tokWord && (t.text == "lower" || t.text == "trim") {
		kw := p.next().text
		arg, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		if arg.vkind.isNumeric() || arg.vkind == kindBool {
			return nil, p.line.err("%s cannot inspect %s", kw, arg.vkind)
		}
		ek := exprLower
		if kw == "trim" {
			ek = exprTrim
		}
		return &expr{kind: ek, vkind: kindText, count: arg.count, left: arg}, nil
	}
	if t.kind == tokWord && (t.text == "min" || t.text == "max") {
		fn := p.next().text
		if p.peek().kind != tokOp || p.peek().text != "(" {
			return nil, p.line.err("expected '(' after %s", fn)
		}
		p.pos++
		var args []*expr
		var kindsBuf [8]valKind
		kinds := kindsBuf[:0]
		for {
			arg, err := p.parseValueExpr()
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			kinds = append(kinds, arg.vkind)
			if p.peek().kind == tokOp && p.peek().text == "," {
				p.pos++
				continue
			}
			if p.peek().kind == tokOp && p.peek().text == ")" {
				p.pos++
				break
			}
			return nil, p.line.err("expected ',' or ')' in %s(...)", fn)
		}
		if len(args) < 2 {
			return nil, p.line.err("%s requires at least 2 arguments", fn)
		}
		vk, err := p.unifyNumericKind(fn, kinds...)
		if err != nil {
			return nil, err
		}
		return &expr{kind: exprMinMax, op: fn, vkind: vk, count: 16, args: args}, nil
	}
	if t.kind == tokGlyph || t.kind == tokString || t.kind == tokNum || (t.kind == tokWord && (t.text == "true" || t.text == "false")) || (t.kind == tokOp && (t.text == "-" || t.text == "+")) {
		return p.parseLiteral()
	}
	if t.kind == tokWord {
		if p.c.isReserved(t.text) {
			return nil, p.line.err("unexpected keyword %q in expression", t.text)
		}
		if !isIdent(t.text) {
			return nil, p.line.err("invalid name %q", t.text)
		}
		if p.pos+1 < len(p.toks) && p.toks[p.pos+1].kind == tokOp && p.toks[p.pos+1].text == "(" {
			return p.parseCallExpr(t.text)
		}
		v, err := p.c.payload(p.line, t.text)
		if err != nil {
			return nil, err
		}
		p.pos++
		return &expr{kind: exprIdent, vkind: v.vkind, count: v.count, name: t.text}, nil
	}
	if t.kind == tokEOF {
		return nil, p.line.err("expected value expression")
	}
	return nil, p.line.err("unexpected %q in expression", t.text)
}

func isBinaryPredOp(t tok) bool {
	if t.kind == tokOp {
		switch t.text {
		case "==", "!=", "<", "<=", ">", ">=":
			return true
		}
	}
	if t.kind == tokWord {
		switch t.text {
		case "in", "starts", "ends", "contains", "between":
			return true
		}
	}
	return false
}

func (p *exprParser) checkCmpKinds(op string, lk, rk valKind) error {
	ordered := op == "<" || op == "<=" || op == ">" || op == ">="
	if ordered {
		if lk == kindText || rk == kindText {
			return p.line.err("operator %s cannot compare text", op)
		}
		if lk == kindBool || rk == kindBool {
			return p.line.err("operator %s cannot compare bool", op)
		}
	}
	if lk != kindUntagged && rk != kindUntagged && lk != rk {
		return p.line.err("operator %s cannot compare %s and %s", op, lk, rk)
	}
	return nil
}

func (p *exprParser) lookupSet(op string, xk valKind, name string, requireWordSet bool) error {
	if xk.isNumeric() || xk == kindBool {
		return p.line.err("set test %s cannot inspect %s", op, xk)
	}
	ws, ok := p.c.sets[name]
	if !ok {
		return p.line.err("unknown set or phrases %q", name)
	}
	if requireWordSet && ws.isPhrases {
		return p.line.err("%s requires a set, not phrases %q", op, name)
	}
	return nil
}

func (p *exprParser) parseCond() (*cond, error) {
	left, err := p.parseAndCond()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokWord && p.peek().text == "or" {
		p.pos++
		right, err := p.parseAndCond()
		if err != nil {
			return nil, err
		}
		left = &cond{kind: condOr, a: left, b: right}
	}
	return left, nil
}

func (p *exprParser) parseAndCond() (*cond, error) {
	left, err := p.parseNotCond()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokWord && p.peek().text == "and" {
		p.pos++
		right, err := p.parseNotCond()
		if err != nil {
			return nil, err
		}
		left = &cond{kind: condAnd, a: left, b: right}
	}
	return left, nil
}

func (p *exprParser) parseNotCond() (*cond, error) {
	if p.peek().kind == tokWord && p.peek().text == "not" {
		p.pos++
		sub, err := p.parseNotCond()
		if err != nil {
			return nil, err
		}
		return &cond{kind: condNot, a: sub}, nil
	}
	return p.parsePrimaryCond()
}

func (p *exprParser) parsePrimaryCond() (*cond, error) {
	t := p.peek()
	if t.kind == tokOp && t.text == "(" {
		saved := p.pos
		savedWork := p.c.work
		if lhs, err := p.parseValueExpr(); err == nil && isBinaryPredOp(p.peek()) {
			return p.parseBinaryPredRHS(lhs)
		}
		p.pos = saved + 1
		p.c.work = savedWork
		sub, err := p.parseCond()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokOp || p.peek().text != ")" {
			return nil, p.line.err("missing closing ')' in condition")
		}
		p.pos++
		return sub, nil
	}
	if t.kind == tokWord && t.text == "empty" {
		p.pos++
		val, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		return &cond{kind: condEmpty, left: val}, nil
	}
	if t.kind == tokWord && (t.text == "any" || t.text == "all" || t.text == "none") {
		q := p.next().text
		val, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokWord || p.peek().text != "in" {
			return nil, p.line.err("expected 'in' after %q expression", q)
		}
		p.pos++
		nameTok := p.next()
		if nameTok.kind != tokWord || !isIdent(nameTok.text) {
			return nil, p.line.err("expected set name after 'in'")
		}
		if err := p.lookupSet(q+" ... in", val.vkind, nameTok.text, true); err != nil {
			return nil, err
		}
		return &cond{kind: condSet, op: q + "_in", left: val, setName: nameTok.text}, nil
	}
	lhs, err := p.parseValueExpr()
	if err != nil {
		return nil, err
	}
	return p.parseBinaryPredRHS(lhs)
}

func (p *exprParser) parseBinaryPredRHS(lhs *expr) (*cond, error) {
	op := p.next()
	if op.kind == tokOp && (op.text == "==" || op.text == "!=" || op.text == "<" || op.text == "<=" || op.text == ">" || op.text == ">=") {
		rhs, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if err := p.checkCmpKinds(op.text, lhs.vkind, rhs.vkind); err != nil {
			return nil, err
		}
		return &cond{kind: condCmp, op: op.text, left: lhs, right: rhs}, nil
	}
	if op.kind == tokWord && op.text == "between" {
		lo, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokWord || p.peek().text != "and" {
			return nil, p.line.err("expected 'and' in between predicate")
		}
		p.pos++
		hi, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if _, err := p.unifyNumericKind("between", lhs.vkind, lo.vkind, hi.vkind); err != nil {
			return nil, err
		}
		return &cond{kind: condBetween, left: lhs, lo: lo, hi: hi}, nil
	}
	if op.kind == tokWord && (op.text == "in" || op.text == "starts" || op.text == "ends" || op.text == "contains") {
		nameTok := p.next()
		if nameTok.kind != tokWord || !isIdent(nameTok.text) {
			return nil, p.line.err("expected set or phrases name after %q", op.text)
		}
		if err := p.lookupSet(op.text, lhs.vkind, nameTok.text, false); err != nil {
			return nil, err
		}
		return &cond{kind: condSet, op: op.text, left: lhs, setName: nameTok.text}, nil
	}
	if op.kind == tokEOF {
		return nil, p.line.err("expected comparison or set predicate")
	}
	return nil, p.line.err("unexpected %q in condition", op.text)
}

func (p *exprParser) parseCell(colKind valKind) (matchCell, error) {
	t := p.peek()
	if t.kind == tokWord && t.text == "_" {
		p.pos++
		return matchCell{kind: cellWild}, nil
	}
	if t.kind == tokWord && (t.text == "any" || t.text == "all" || t.text == "none") {
		q := p.next().text
		if p.peek().kind != tokWord || p.peek().text != "in" {
			return matchCell{}, p.line.err("expected 'in' after %q in match cell", q)
		}
		p.pos++
		nameTok := p.next()
		if nameTok.kind != tokWord || !isIdent(nameTok.text) {
			return matchCell{}, p.line.err("expected set name after '%s in'", q)
		}
		if err := p.lookupSet(q+" ... in", colKind, nameTok.text, true); err != nil {
			return matchCell{}, err
		}
		return matchCell{kind: cellSet, op: q + "_in", setName: nameTok.text}, nil
	}
	neg := false
	if t.kind == tokWord && t.text == "not" {
		neg = true
		p.pos++
		t = p.peek()
	}
	if t.kind == tokWord && t.text == "empty" {
		p.pos++
		return matchCell{kind: cellEmpty, neg: neg}, nil
	}
	if t.kind == tokOp && (t.text == "==" || t.text == "!=" || t.text == "<" || t.text == "<=" || t.text == ">" || t.text == ">=") {
		p.pos++
		rhs, err := p.parseValueExpr()
		if err != nil {
			return matchCell{}, err
		}
		if err := p.checkCmpKinds(t.text, colKind, rhs.vkind); err != nil {
			return matchCell{}, err
		}
		return matchCell{kind: cellCmp, neg: neg, op: t.text, right: rhs}, nil
	}
	if t.kind == tokWord && t.text == "between" {
		p.pos++
		lo, err := p.parseValueExpr()
		if err != nil {
			return matchCell{}, err
		}
		if p.peek().kind != tokWord || p.peek().text != "and" {
			return matchCell{}, p.line.err("expected 'and' in between match cell")
		}
		p.pos++
		hi, err := p.parseValueExpr()
		if err != nil {
			return matchCell{}, err
		}
		if _, err := p.unifyNumericKind("between", colKind, lo.vkind, hi.vkind); err != nil {
			return matchCell{}, err
		}
		return matchCell{kind: cellBetween, neg: neg, lo: lo, hi: hi}, nil
	}
	if t.kind == tokWord && (t.text == "in" || t.text == "starts" || t.text == "ends" || t.text == "contains") {
		p.pos++
		nameTok := p.next()
		if nameTok.kind != tokWord || !isIdent(nameTok.text) {
			return matchCell{}, p.line.err("expected set or phrases name after %q", t.text)
		}
		if err := p.lookupSet(t.text, colKind, nameTok.text, false); err != nil {
			return matchCell{}, err
		}
		return matchCell{kind: cellSet, neg: neg, op: t.text, setName: nameTok.text}, nil
	}
	if neg {
		return matchCell{}, p.line.err("unexpected %q after 'not' in match cell", t.text)
	}
	lit, err := p.parseLiteral()
	if err != nil {
		return matchCell{}, err
	}
	if err := p.checkCmpKinds("==", colKind, lit.vkind); err != nil {
		return matchCell{}, err
	}
	return matchCell{kind: cellCmp, op: "==", right: lit}, nil
}

func (p *exprParser) parseCallExpr(name string) (*expr, error) {
	p.pos += 2 // consume IDENT and '('
	var args []*expr
	if !(p.peek().kind == tokOp && p.peek().text == ")") {
		for {
			arg, err := p.parseValueExpr()
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			if p.peek().kind == tokOp && p.peek().text == "," {
				p.pos++
				continue
			}
			if p.peek().kind == tokOp && p.peek().text == ")" {
				break
			}
			return nil, p.line.err("expected ',' or ')' in %s(...)", name)
		}
	}
	p.pos++ // consume ')'

	cur := p.c.currentRefrain()
	if cur != nil && cur.name == name {
		if len(args) != len(cur.params) {
			return nil, p.line.err("refrain %q expects %d argument(s), got %d", name, len(cur.params), len(args))
		}
		return &expr{
			kind:       exprCall,
			vkind:      kindUntagged,
			count:      p.c.lim.InputSymbols,
			name:       name,
			args:       args,
			isSelfCall: true,
			isRecCall:  true,
		}, nil
	}
	var target *refrainDecl
	for _, r := range p.c.visibleRefrains() {
		if r.name == name {
			target = r
			break
		}
	}
	if target == nil {
		if p.c.hasLaterRefrain(name) {
			return nil, p.line.err("refrain %q cannot be called before it is declared (mutual recursion is not allowed)", name)
		}
		return nil, p.line.err("unknown refrain %q", name)
	}
	if len(args) != len(target.params) {
		return nil, p.line.err("refrain %q expects %d argument(s), got %d", name, len(target.params), len(args))
	}
	var argKindsBuf [maxRefrainParams]valKind
	argKinds := argKindsBuf[:len(args)]
	for i, a := range args {
		argKinds[i] = a.vkind
	}
	retKind, err := p.c.checkRefrainKinds(p.line, target, argKinds)
	if err != nil {
		return nil, err
	}
	if err := p.c.addWork(p.line, uint64(target.totalWork)); err != nil {
		return nil, err
	}
	return &expr{
		kind:       exprCall,
		vkind:      retKind,
		count:      p.c.valueCountForKind(retKind),
		name:       name,
		args:       args,
		isRecCall:  target.recursive,
		callTarget: target,
	}, nil
}
