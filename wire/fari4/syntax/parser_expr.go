package syntax

import (
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (p *parser) parseExpr() spec.Expr {
	if !p.enter() {
		return nil
	}
	defer p.leave()
	return p.parseOrExpr()
}

func (p *parser) parseOrExpr() spec.Expr {
	left := p.parseAndExpr()
	for p.cur().Kind == spec.TokOr && !p.limitHit {
		op := p.advance().Raw
		right := p.parseAndExpr()
		left = &spec.BinaryExpr{Op: op, Left: left, Right: right, Span: mergeExprSpan(left, right)}
	}
	return left
}

func (p *parser) parseAndExpr() spec.Expr {
	left := p.parsePreferExpr()
	for p.cur().Kind == spec.TokAnd && !p.limitHit {
		op := p.advance().Raw
		right := p.parsePreferExpr()
		left = &spec.BinaryExpr{Op: op, Left: left, Right: right, Span: mergeExprSpan(left, right)}
	}
	return left
}

func (p *parser) parsePreferExpr() spec.Expr {
	left := p.parseCompareExpr()
	for p.cur().Kind == spec.TokPrefer && !p.limitHit {
		op := p.advance().Raw
		right := p.parseCompareExpr()
		left = &spec.BinaryExpr{Op: op, Left: left, Right: right, Span: mergeExprSpan(left, right)}
	}
	return left
}

func (p *parser) parseCompareExpr() spec.Expr {
	left := p.parseAddExpr()
	for !p.limitHit {
		switch p.cur().Kind {
		case spec.TokEqEq, spec.TokNeq, spec.TokLAngle, spec.TokLtEq, spec.TokRAngle, spec.TokGtEq, spec.TokContains:
			op := p.advance().Raw
			right := p.parseAddExpr()
			left = &spec.BinaryExpr{Op: op, Left: left, Right: right, Span: mergeExprSpan(left, right)}
		default:
			return left
		}
	}
	return left
}

func (p *parser) parseAddExpr() spec.Expr {
	left := p.parseMulExpr()
	for (p.cur().Kind == spec.TokPlus || p.cur().Kind == spec.TokMinus) && !p.limitHit {
		op := p.advance().Raw
		right := p.parseMulExpr()
		left = &spec.BinaryExpr{Op: op, Left: left, Right: right, Span: mergeExprSpan(left, right)}
	}
	return left
}

func (p *parser) parseMulExpr() spec.Expr {
	left := p.parseUnaryExpr()
	for !p.limitHit {
		switch p.cur().Kind {
		case spec.TokStar, spec.TokSlash, spec.TokMod:
			op := p.advance().Raw
			right := p.parseUnaryExpr()
			left = &spec.BinaryExpr{Op: op, Left: left, Right: right, Span: mergeExprSpan(left, right)}
		case spec.TokOf:
			// `10% of x` -> BinaryExpr{Op: "percent_of"}
			p.advance()
			right := p.parseUnaryExpr()
			left = &spec.BinaryExpr{Op: "percent_of", Left: left, Right: right, Span: mergeExprSpan(left, right)}
		case spec.TokIdentLower:
			// `p percent of x` (Chapter 03) -> BinaryExpr{Op: "percent_of"}
			if p.cur().Raw == "percent" && p.peek(1).Kind == spec.TokOf {
				p.advance() // percent
				p.advance() // of
				right := p.parseUnaryExpr()
				left = &spec.BinaryExpr{Op: "percent_of", Left: left, Right: right, Span: mergeExprSpan(left, right)}
				continue
			}
			return left
		default:
			return left
		}
	}
	return left
}

func (p *parser) parseUnaryExpr() spec.Expr {
	switch p.cur().Kind {
	case spec.TokNot, spec.TokMinus, spec.TokTry, spec.TokMove:
		if !p.enter() {
			return nil
		}
		defer p.leave()
		tok := p.advance()
		sub := p.parseUnaryExpr()
		sp := tok.Span
		if sub != nil {
			sp = sp.Merge(sub.ExprSpan())
		}
		return &spec.UnaryExpr{Op: tok.Raw, Expr: sub, Span: sp}
	}
	return p.parsePostfixExpr()
}

func (p *parser) parsePostfixExpr() spec.Expr {
	expr := p.parsePrimaryExpr()
	if expr == nil {
		return nil
	}
	for !p.limitHit {
		switch p.cur().Kind {
		case spec.TokDot:
			p.advance()
			fieldTok := p.advance()
			expr = &spec.FieldAccessExpr{
				Target: expr,
				Field:  fieldTok.Raw,
				Span:   expr.ExprSpan().Merge(fieldTok.Span),
			}
		case spec.TokTurbofish:
			p.advance() // ::<
			p.skipNewlines()
			var targs []spec.StaticArgAST
			for p.cur().Kind != spec.TokRAngle && p.cur().Kind != spec.TokEOF && !p.limitHit {
				targs = append(targs, p.parseStaticArg())
				p.skipNewlines()
				if p.cur().Kind == spec.TokComma {
					p.advance()
					p.skipNewlines()
				} else {
					break
				}
			}
			ra, _ := p.expect(spec.TokRAngle, "'>'")
			if p.cur().Kind == spec.TokLParen {
				expr = p.parseCallArgs(expr, targs)
			} else {
				expr = &spec.CallExpr{Callee: expr, TypeArgs: targs, Span: expr.ExprSpan().Merge(ra.Span)}
			}
		case spec.TokLParen:
			expr = p.parseCallArgs(expr, nil)
		default:
			return expr
		}
	}
	return expr
}

func (p *parser) parseCallArgs(callee spec.Expr, targs []spec.StaticArgAST) *spec.CallExpr {
	p.advance() // (
	p.skipNewlines()
	var args []spec.Expr
	var named []spec.RecordFieldInit
	for p.cur().Kind != spec.TokRParen && p.cur().Kind != spec.TokEOF && !p.limitHit {
		if isLowerOrKeyword(p.cur().Kind) && p.peek(1).Kind == spec.TokColon {
			nameTok := p.advance()
			p.advance() // :
			val := p.parseExpr()
			sp := nameTok.Span
			if val != nil {
				sp = sp.Merge(val.ExprSpan())
			}
			named = append(named, spec.RecordFieldInit{Name: nameTok.Raw, Value: val, Span: sp})
		} else {
			args = append(args, p.parseExpr())
		}
		p.skipNewlines()
		if p.cur().Kind == spec.TokComma {
			p.advance()
			p.skipNewlines()
		} else {
			break
		}
	}
	rp, _ := p.expect(spec.TokRParen, "')'")
	return &spec.CallExpr{
		Callee:    callee,
		TypeArgs:  targs,
		Args:      args,
		NamedArgs: named,
		Span:      callee.ExprSpan().Merge(rp.Span),
	}
}

func (p *parser) parsePrimaryExpr() spec.Expr {
	switch p.cur().Kind {
	case spec.TokInt:
		tok := p.advance()
		raw := tok.Raw
		if tok.Suffix != "" && len(raw) > len(tok.Suffix) {
			raw = raw[:len(raw)-len(tok.Suffix)]
		}
		return &spec.IntLitExpr{Raw: raw, Suffix: tok.Suffix, Span: tok.Span}

	case spec.TokTrue:
		tok := p.advance()
		return &spec.BoolLitExpr{Value: true, Span: tok.Span}

	case spec.TokFalse:
		tok := p.advance()
		return &spec.BoolLitExpr{Value: false, Span: tok.Span}

	case spec.TokString:
		tok := p.advance()
		return &spec.StringLitExpr{Value: unquote(tok.Raw), Span: tok.Span}

	case spec.TokGlyph:
		start := p.cur().Span
		var glyphs []uint16
		end := start
		for p.cur().Kind == spec.TokGlyph {
			g := p.advance()
			glyphs = append(glyphs, g.GlyphVal)
			end = g.Span
		}
		return &spec.GlyphWordExpr{Glyphs: glyphs, Span: start.Merge(end)}

	case spec.TokDollar:
		d := p.advance()
		id := p.advance()
		return &spec.IdentExpr{Name: id.Raw, Prefix: '$', Span: d.Span.Merge(id.Span)}

	case spec.TokAt:
		a := p.advance()
		id := p.advance()
		return &spec.IdentExpr{Name: id.Raw, Prefix: '@', Span: a.Span.Merge(id.Span)}

	case spec.TokLParen:
		start := p.advance().Span
		p.skipNewlines()
		if p.cur().Kind == spec.TokRParen {
			rp := p.advance()
			return &spec.UnitLitExpr{Span: start.Merge(rp.Span)}
		}
		first := p.parseExpr()
		if p.limitHit {
			return nil
		}
		p.skipNewlines()
		if p.cur().Kind == spec.TokColon {
			p.advance()
			ty := p.parseTypeExpr()
			p.skipNewlines()
			rp, _ := p.expect(spec.TokRParen, "')'")
			return &spec.AscribeExpr{Expr: first, Type: ty, Span: start.Merge(rp.Span)}
		}
		if p.cur().Kind == spec.TokRParen {
			p.advance()
			return first
		}
		elems := []spec.Expr{first}
		for p.cur().Kind == spec.TokComma && !p.limitHit {
			p.advance()
			p.skipNewlines()
			if p.cur().Kind == spec.TokRParen {
				break
			}
			elems = append(elems, p.parseExpr())
			p.skipNewlines()
		}
		rp, _ := p.expect(spec.TokRParen, "')'")
		return &spec.TupleExpr{Elems: elems, Span: start.Merge(rp.Span)}

	case spec.TokLBracket:
		start := p.advance().Span
		p.skipNewlines()
		var elems []spec.Expr
		for p.cur().Kind != spec.TokRBracket && p.cur().Kind != spec.TokEOF && !p.limitHit {
			elems = append(elems, p.parseExpr())
			p.skipNewlines()
			if p.cur().Kind == spec.TokComma {
				p.advance()
				p.skipNewlines()
			} else {
				break
			}
		}
		rb, _ := p.expect(spec.TokRBracket, "']'")
		return &spec.ListExpr{Elems: elems, Span: start.Merge(rb.Span)}

	case spec.TokLBrace:
		return p.parseRecordExpr("", p.cur().Span)

	case spec.TokIf:
		return p.parseIfExpr()

	case spec.TokMatch:
		return p.parseMatchExpr()

	case spec.TokFn, spec.TokOnce:
		return p.parseClosureExpr()

	case spec.TokPack:
		start := p.advance().Span
		p.expect(spec.TokLParen, "'('")
		w := p.parseStaticArg()
		p.expect(spec.TokComma, "','")
		v := p.parseExpr()
		rp, _ := p.expect(spec.TokRParen, "')'")
		return &spec.PackExpr{Witness: w, Value: v, Span: start.Merge(rp.Span)}

	case spec.TokOpen:
		start := p.advance().Span
		target := p.parseExpr()
		p.expect(spec.TokAs, "'as'")
		p.expect(spec.TokLParen, "'('")
		staticTok := p.advance()
		p.expect(spec.TokComma, "','")
		bindTok := p.advance()
		p.expect(spec.TokRParen, "')'")
		p.expect(spec.TokIn, "'in'")
		body := p.parseExpr()
		sp := start
		if body != nil {
			sp = start.Merge(body.ExprSpan())
		}
		return &spec.OpenExpr{Target: target, Static: staticTok.Raw, Binding: bindTok.Raw, Body: body, Span: sp}

	case spec.TokPrevious:
		tok := p.advance()
		sender := ""
		sp := tok.Span
		if p.cur().Kind == spec.TokIdentLower {
			s := p.advance()
			sender = s.Raw
			sp = sp.Merge(s.Span)
		}
		return &spec.PreviousExpr{Sender: sender, Span: sp}

	case spec.TokIdentUpper:
		tok := p.advance()
		// Named record literal: `Task { id: x, status: y }`
		if p.cur().Kind == spec.TokLBrace {
			return p.parseRecordExpr(tok.Raw, tok.Span)
		}
		// Qualified constructor: `Status.Ready`
		if p.cur().Kind == spec.TokDot && p.peek(1).Kind == spec.TokIdentUpper {
			p.advance()
			nt := p.advance()
			return &spec.QualIdentExpr{Qualifier: tok.Raw, Name: nt.Raw, Span: tok.Span.Merge(nt.Span)}
		}
		return &spec.IdentExpr{Name: tok.Raw, Span: tok.Span}

	case spec.TokIdentLower:
		if p.peek(1).Kind == spec.TokFrameKind {
			return p.parseFrameExpr()
		}
		tok := p.advance()
		return &spec.IdentExpr{Name: tok.Raw, Span: tok.Span}

	default:
		// Allow contextual keywords as identifiers in expression position (e.g. count, all, any, tally, etc.)
		if isLowerOrKeyword(p.cur().Kind) &&
			p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokElse && p.cur().Kind != spec.TokThen {
			tok := p.advance()
			return &spec.IdentExpr{Name: tok.Raw, Span: tok.Span}
		}
		tok := p.cur()
		p.errorf(tok.Span, "expected expression, got %q", tok.Raw)
		return nil
	}
}

func (p *parser) parseFrameExpr() *spec.FrameExpr {
	sender, kind, glyphs, payload, _, ref, span := p.parseFrameParts(p.cur().Span)
	return &spec.FrameExpr{
		Sender:  sender,
		Kind:    kind,
		Glyphs:  glyphs,
		Payload: payload,
		Ref:     ref,
		Span:    span,
	}
}

func (p *parser) parseRecordExpr(typeName string, start spec.Span) *spec.RecordExpr {
	p.advance() // {
	p.skipNewlines()
	var fields []spec.RecordFieldInit
	var spread spec.Expr
	for p.cur().Kind != spec.TokRBrace && p.cur().Kind != spec.TokEOF && !p.limitHit {
		if p.cur().Kind == spec.TokDotDot {
			p.advance()
			spread = p.parseExpr()
			p.skipNewlines()
			break
		}
		nameTok := p.advance()
		p.expect(spec.TokColon, "':'")
		val := p.parseExpr()
		sp := nameTok.Span
		if val != nil {
			sp = sp.Merge(val.ExprSpan())
		}
		fields = append(fields, spec.RecordFieldInit{Name: nameTok.Raw, Value: val, Span: sp})
		p.skipNewlines()
		if p.cur().Kind == spec.TokComma {
			p.advance()
			p.skipNewlines()
		} else {
			break
		}
	}
	rb, _ := p.expect(spec.TokRBrace, "'}'")
	return &spec.RecordExpr{TypeName: typeName, Fields: fields, Spread: spread, Span: start.Merge(rb.Span)}
}

func (p *parser) parseIfExpr() *spec.IfExpr {
	start := p.advance().Span // if
	cond := p.parseExpr()
	if p.cur().Kind == spec.TokThen {
		p.advance()
		thenE := p.parseExpr()
		p.expect(spec.TokElse, "'else'")
		elseE := p.parseExpr()
		sp := start
		if elseE != nil {
			sp = start.Merge(elseE.ExprSpan())
		} else if thenE != nil {
			sp = start.Merge(thenE.ExprSpan())
		}
		return &spec.IfExpr{Cond: cond, Then: thenE, Else: elseE, Span: sp}
	}
	// Multi-line `if cond\n expr\n else\n expr\n end` in expression position.
	p.skipNewlines()
	p.pushBlock(spec.TokIf)
	thenE := p.parseExpr()
	p.skipNewlines()
	var elseE spec.Expr
	if p.cur().Kind == spec.TokElse {
		p.advance()
		p.skipNewlines()
		elseE = p.parseExpr()
		p.skipNewlines()
	} else {
		p.errorf(p.cur().Span, "expected 'else' in if expression")
	}
	p.popBlock()
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.IfExpr{Cond: cond, Then: thenE, Else: elseE, Span: start.Merge(endTok.Span)}
}

func (p *parser) parseMatchExpr() *spec.MatchExpr {
	start := p.advance().Span // match
	var scrutinees []spec.Expr
	scrutinees = append(scrutinees, p.parseExpr())
	for p.cur().Kind == spec.TokPipe && !p.limitHit {
		p.advance()
		scrutinees = append(scrutinees, p.parseExpr())
	}
	p.skipNewlines()
	p.pushBlock(spec.TokMatch)
	var arms []spec.MatchArm
	for p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokEOF && !p.limitHit {
		armStart := p.cur().Span
		var pats []spec.Pattern
		pats = append(pats, p.parsePattern())
		for p.cur().Kind == spec.TokPipe && !p.limitHit {
			p.advance()
			pats = append(pats, p.parsePattern())
		}
		var guard spec.Expr
		if p.cur().Kind == spec.TokIf {
			p.advance()
			guard = p.parseExpr()
		}
		p.expect(spec.TokArrow, "'->'")
		arm := spec.MatchArm{Patterns: pats, Guard: guard, Span: armStart}
		switch p.cur().Kind {
		case spec.TokRest, spec.TokGrant, spec.TokDeny, spec.TokDefer, spec.TokEscalate, spec.TokReturn, spec.TokFail:
			st := p.parseStmt()
			if st != nil {
				arm.Stmts = []spec.Stmt{st}
				arm.Span = armStart.Merge(st.StmtSpan())
			}
		default:
			body := p.parseExpr()
			arm.Body = body
			if body != nil {
				arm.Span = armStart.Merge(body.ExprSpan())
			}
		}
		arms = append(arms, arm)
		p.skipNewlines()
	}
	p.popBlock()
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.MatchExpr{Scrutinees: scrutinees, Arms: arms, Span: start.Merge(endTok.Span)}
}

func (p *parser) parseClosureExpr() *spec.ClosureExpr {
	kind := p.cur().Kind
	once := kind == spec.TokOnce
	start := p.advance().Span
	params := p.parseClosureParams()
	var ret spec.TypeExpr
	var eff *spec.EffectRowAST

	if p.cur().Kind == spec.TokArrow {
		p.advance() // ->
		// Speculatively parse `Ret [! Eff]` when not immediately followed by newline.
		if p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
			st := p.save()
			candRet := p.parseTypeExpr()
			var candEff *spec.EffectRowAST
			if !p.limitHit && len(*p.diags) == st.diagLen && candRet != nil && p.cur().Kind == spec.TokBang {
				candEff = p.parseOptionalEffects()
			}
			if p.limitHit {
				return nil
			}
			if len(*p.diags) == st.diagLen && candRet != nil {
				switch p.cur().Kind {
				case spec.TokArrow:
					// `fn(args) -> Ret [! Eff] -> expr`
					p.advance()
					body := p.parseExpr()
					sp := start
					if body != nil {
						sp = start.Merge(body.ExprSpan())
					}
					return &spec.ClosureExpr{Once: once, Params: params, Ret: candRet, Effects: candEff, Body: body, Span: sp}
				case spec.TokNewline, spec.TokSemi, spec.TokEnd:
					// `fn(args) -> Ret [! Eff]\n body\n end` vs shorthand `fn(args) -> None\n`
					if candEff != nil || p.cur().Kind == spec.TokEnd || !isExprLikeType(candRet) || p.hasSurplusEnd() {
						ret = candRet
						eff = candEff
						goto parseBlock
					}
				}
			}
			p.restore(st)
		}
		// Shorthand `fn(args) -> expr`
		body := p.parseExpr()
		sp := start
		if body != nil {
			sp = start.Merge(body.ExprSpan())
		}
		return &spec.ClosureExpr{Once: once, Params: params, Body: body, Span: sp}
	}

	if p.cur().Kind == spec.TokBang {
		eff = p.parseOptionalEffects()
		if p.cur().Kind == spec.TokArrow {
			p.advance()
			body := p.parseExpr()
			sp := start
			if body != nil {
				sp = start.Merge(body.ExprSpan())
			}
			return &spec.ClosureExpr{Once: once, Params: params, Effects: eff, Body: body, Span: sp}
		}
	}

parseBlock:
	p.skipNewlines()
	p.pushBlock(kind)
	stmts := p.parseBlockUntil(spec.TokEnd)
	p.popBlock()
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.ClosureExpr{Once: once, Params: params, Ret: ret, Effects: eff, Stmts: stmts, Span: start.Merge(endTok.Span)}
}

// isExprLikeType reports whether t could also have been written as a bare
// expression (e.g. a 0-ary constructor `None` or unit `()`).
func isExprLikeType(t spec.TypeExpr) bool {
	switch t := t.(type) {
	case *spec.NamedTypeExpr:
		return len(t.Args) == 0 && (t.Module == "" || isUpper(t.Module[0]))
	case *spec.TupleTypeExpr:
		return len(t.Elems) == 0
	}
	return false
}

// hasSurplusEnd scans forward from p.pos to determine whether there is an
// unmatched `end` token before the end of the enclosing declaration/file,
// distinguishing `fn(x: Int) -> Int\n return x\nend` from `fn(x: Int) -> None\n`.
func (p *parser) hasSurplusEnd() bool {
	stack := make([]spec.TokenKind, len(p.openBlocks))
	copy(stack, p.openBlocks)
	pDepth, bDepth, kDepth := 0, 0, 0
	n := len(p.tokens)
	for i := p.pos; i < n; i++ {
		tok := p.tokens[i]
		k := tok.Kind
		if k == spec.TokEOF {
			break
		}
		if k == spec.TokNewline && pDepth == 0 && bDepth == 0 && kDepth == 0 {
			if i+1 < n && isDeclStarter(p.tokens[i+1].Kind) {
				break
			}
			continue
		}
		switch k {
		case spec.TokLParen:
			pDepth++
		case spec.TokRParen:
			if pDepth > 0 {
				pDepth--
			}
		case spec.TokLBrace:
			bDepth++
		case spec.TokRBrace:
			if bDepth > 0 {
				bDepth--
			}
		case spec.TokLBracket:
			kDepth++
		case spec.TokRBracket:
			if kDepth > 0 {
				kDepth--
			}
		case spec.TokEnd:
			if len(stack) == 0 {
				return true
			}
			stack = stack[:len(stack)-1]
		case spec.TokMatch, spec.TokRepeat, spec.TokEncore, spec.TokUsing, spec.TokScope, spec.TokWhen:
			stack = append(stack, k)
		case spec.TokRecord, spec.TokChoice, spec.TokProtocol, spec.TokRefrain, spec.TokDecision, spec.TokActor, spec.TokPhrases:
			if pDepth == 0 && bDepth == 0 && kDepth == 0 {
				stack = append(stack, k)
			}
		case spec.TokRecourse:
			if i+1 < n && p.tokens[i+1].Kind == spec.TokAs {
				if len(stack) > 0 && stack[len(stack)-1] == spec.TokEncore {
					stack[len(stack)-1] = spec.TokRecourse
				} else {
					stack = append(stack, spec.TokRecourse)
				}
			}
		case spec.TokIf:
			if !p.ifIsInline(i + 1) {
				stack = append(stack, spec.TokIf)
			}
		case spec.TokOpen:
			if p.openIsBlock(i + 1) {
				stack = append(stack, spec.TokOpen)
			}
		case spec.TokFn, spec.TokOnce:
			if p.closureLooksBlock(i) {
				stack = append(stack, k)
			}
		}
	}
	return false
}

func (p *parser) ifIsInline(start int) bool {
	d := 0
	for i := start; i < len(p.tokens); i++ {
		switch p.tokens[i].Kind {
		case spec.TokLParen, spec.TokLBrace, spec.TokLBracket:
			d++
		case spec.TokRParen, spec.TokRBrace, spec.TokRBracket:
			if d > 0 {
				d--
			}
		case spec.TokThen, spec.TokArrow:
			if d == 0 {
				return true
			}
		case spec.TokNewline, spec.TokEOF:
			if d == 0 {
				return false
			}
		}
	}
	return false
}

func (p *parser) openIsBlock(start int) bool {
	for i := start; i < len(p.tokens); i++ {
		switch p.tokens[i].Kind {
		case spec.TokIn:
			return i+1 >= len(p.tokens) || p.tokens[i+1].Kind == spec.TokNewline
		case spec.TokNewline, spec.TokEOF:
			return true
		}
	}
	return true
}

func (p *parser) closureLooksBlock(fnIdx int) bool {
	n := len(p.tokens)
	i := fnIdx + 1
	if i >= n || p.tokens[i].Kind != spec.TokLParen {
		return false
	}
	d := 0
	for i < n {
		switch p.tokens[i].Kind {
		case spec.TokLParen:
			d++
		case spec.TokRParen:
			d--
			if d == 0 {
				i++
				goto afterParams
			}
		case spec.TokEOF:
			return false
		}
		i++
	}
	return false
afterParams:
	if i >= n {
		return false
	}
	switch p.tokens[i].Kind {
	case spec.TokNewline, spec.TokSemi, spec.TokEnd:
		return true
	case spec.TokBang:
		for j := i + 1; j < n; j++ {
			k := p.tokens[j].Kind
			if k == spec.TokArrow {
				return false
			}
			if k == spec.TokNewline || k == spec.TokSemi || k == spec.TokEnd || k == spec.TokEOF {
				return true
			}
		}
		return false
	case spec.TokArrow:
		dd := 0
		sawBang := false
		sawComplexType := false
		retStart := i + 1
		for j := retStart; j < n; j++ {
			k := p.tokens[j].Kind
			switch k {
			case spec.TokLParen, spec.TokLBrace, spec.TokLBracket:
				if dd == 0 {
					if !(k == spec.TokLParen && j+1 < n && p.tokens[j+1].Kind == spec.TokRParen && j == retStart) {
						sawComplexType = true
					}
				}
				dd++
			case spec.TokRParen, spec.TokRBrace, spec.TokRBracket:
				if dd == 0 {
					return false
				}
				dd--
			case spec.TokLAngle:
				if dd == 0 && p.tokens[j].InType {
					sawComplexType = true
				}
			case spec.TokBang:
				if dd == 0 {
					sawBang = true
				}
			case spec.TokArrow:
				if dd == 0 {
					return false
				}
			case spec.TokNewline, spec.TokSemi, spec.TokEOF:
				if dd == 0 {
					if sawBang {
						return true
					}
					if sawComplexType && retStart < n && (p.tokens[retStart].Kind == spec.TokIdentUpper || p.tokens[retStart].Kind == spec.TokExists || p.tokens[retStart].Kind == spec.TokLBrace) {
						// Exclude call expressions like `Some(x)` where `(` follows uppercase without being Fn/Once.
						if p.tokens[retStart].Kind == spec.TokIdentUpper && retStart+1 < n && p.tokens[retStart+1].Kind == spec.TokLParen &&
							p.tokens[retStart].Raw != "Fn" && p.tokens[retStart].Raw != "Once" {
							return false
						}
						return true
					}
					// Bare uppercase return type vs 0-ary constructor: use indentation of next line.
					if j == retStart+1 && p.tokens[retStart].Kind == spec.TokIdentUpper {
						return p.nextNonEmptyCol(j) > p.lineStartCol(fnIdx)
					}
					return false
				}
			}
		}
	}
	return false
}

func (p *parser) lineStartCol(idx int) int {
	for i := idx - 1; i >= 0; i-- {
		if p.tokens[i].Kind == spec.TokNewline {
			return p.tokens[i+1].Span.Start.Col
		}
	}
	if len(p.tokens) > 0 {
		return p.tokens[0].Span.Start.Col
	}
	return 1
}

func (p *parser) nextNonEmptyCol(idx int) int {
	for i := idx; i < len(p.tokens); i++ {
		if p.tokens[i].Kind != spec.TokNewline && p.tokens[i].Kind != spec.TokSemi {
			if p.tokens[i].Kind == spec.TokEOF {
				return 0
			}
			return p.tokens[i].Span.Start.Col
		}
	}
	return 0
}

func (p *parser) parsePattern() spec.Pattern {
	if !p.enter() {
		return &spec.WildPat{Span: p.cur().Span}
	}
	defer p.leave()

	switch p.cur().Kind {
	case spec.TokUnderscore:
		tok := p.advance()
		return &spec.WildPat{Span: tok.Span}

	case spec.TokContains:
		start := p.advance().Span
		setTok := p.advance()
		return &spec.ContainsPat{SetName: setTok.Raw, Span: start.Merge(setTok.Span)}

	case spec.TokLParen:
		start := p.advance().Span
		var elems []spec.Pattern
		for p.cur().Kind != spec.TokRParen && p.cur().Kind != spec.TokEOF && !p.limitHit {
			elems = append(elems, p.parsePattern())
			if p.cur().Kind == spec.TokComma {
				p.advance()
			} else {
				break
			}
		}
		rp, _ := p.expect(spec.TokRParen, "')'")
		return &spec.TuplePat{Elems: elems, Span: start.Merge(rp.Span)}

	case spec.TokIdentUpper:
		tok := p.advance()
		qual := ""
		name := tok.Raw
		sp := tok.Span
		if p.cur().Kind == spec.TokDot && p.peek(1).Kind == spec.TokIdentUpper {
			p.advance()
			nt := p.advance()
			qual = name
			name = nt.Raw
			sp = sp.Merge(nt.Span)
		}
		var args []spec.Pattern
		if p.cur().Kind == spec.TokLParen {
			p.advance()
			for p.cur().Kind != spec.TokRParen && p.cur().Kind != spec.TokEOF && !p.limitHit {
				args = append(args, p.parsePattern())
				if p.cur().Kind == spec.TokComma {
					p.advance()
				} else {
					break
				}
			}
			rp, _ := p.expect(spec.TokRParen, "')'")
			sp = sp.Merge(rp.Span)
		}
		return &spec.CtorPat{Qualifier: qual, Name: name, Args: args, Span: sp}

	case spec.TokInt, spec.TokString, spec.TokTrue, spec.TokFalse, spec.TokGlyph:
		lit := p.parsePrimaryExpr()
		if lit == nil {
			return &spec.WildPat{Span: p.cur().Span}
		}
		if p.cur().Kind == spec.TokDotDot {
			p.advance()
			high := p.parsePrimaryExpr()
			return &spec.RangePat{Low: lit, High: high, Span: mergeExprSpan(lit, high)}
		}
		return &spec.LitPat{Expr: lit, Span: lit.ExprSpan()}

	case spec.TokIdentLower:
		tok := p.advance()
		return &spec.VarPat{Name: tok.Raw, Span: tok.Span}

	default:
		tok := p.cur()
		p.errorf(tok.Span, "expected pattern, got %q", tok.Raw)
		p.advance()
		return &spec.WildPat{Span: tok.Span}
	}
}

func mergeExprSpan(a, b spec.Expr) spec.Span {
	if a == nil && b == nil {
		return spec.Span{}
	}
	if a == nil {
		return b.ExprSpan()
	}
	if b == nil {
		return a.ExprSpan()
	}
	return a.ExprSpan().Merge(b.ExprSpan())
}
