package syntax

import (
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (p *parser) parseBlockUntil(stops ...spec.TokenKind) []spec.Stmt {
	var stmts []spec.Stmt
	p.skipNewlines()
	for p.cur().Kind != spec.TokEOF && !p.limitHit {
		for _, s := range stops {
			if p.cur().Kind == s {
				return stmts
			}
		}
		if st := p.parseStmt(); st != nil {
			stmts = append(stmts, st)
		}
		p.skipNewlines()
	}
	return stmts
}

func (p *parser) parseStmt() spec.Stmt {
	if !p.enter() {
		return nil
	}
	defer p.leave()

	switch p.cur().Kind {
	case spec.TokReturn:
		start := p.advance().Span
		var val spec.Expr
		sp := start
		if p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF && p.cur().Kind != spec.TokEnd {
			val = p.parseExpr()
			if val != nil {
				sp = start.Merge(val.ExprSpan())
			}
		}
		return &spec.ReturnStmt{Value: val, Span: sp}

	case spec.TokBreak:
		start := p.advance().Span
		lbl := ""
		sp := start
		if p.cur().Kind == spec.TokIdentLower || p.cur().Kind == spec.TokIdentUpper {
			t := p.advance()
			lbl = t.Raw
			sp = start.Merge(t.Span)
		}
		return &spec.BreakStmt{Label: lbl, Span: sp}

	case spec.TokRest:
		tok := p.advance()
		return &spec.RestStmt{Span: tok.Span}

	case spec.TokExpect:
		start := p.advance().Span
		cond := p.parseExpr()
		code := ""
		sp := start
		if cond != nil {
			sp = start.Merge(cond.ExprSpan())
		}
		if p.cur().Kind == spec.TokIdentLower || p.cur().Kind == spec.TokIdentUpper || p.cur().Kind == spec.TokString {
			t := p.advance()
			code = unquote(t.Raw)
			sp = sp.Merge(t.Span)
		}
		return &spec.ExpectStmt{Cond: cond, Code: code, Span: sp}

	case spec.TokServe:
		start := p.advance().Span
		routeTok := p.advance()
		val := p.parseExpr()
		sp := start.Merge(routeTok.Span)
		if val != nil {
			sp = sp.Merge(val.ExprSpan())
		}
		return &spec.ServeStmt{Route: unquote(routeTok.Raw), Value: val, Span: sp}

	case spec.TokGrant, spec.TokDeny, spec.TokDefer, spec.TokEscalate:
		kindTok := p.advance()
		st := &spec.RulingStmt{Kind: kindTok.Raw, Span: kindTok.Span}
		if p.cur().Kind != spec.TokBecause && p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF && p.cur().Kind != spec.TokEnd {
			st.Payload = p.parseExpr()
			if st.Payload != nil {
				st.Span = st.Span.Merge(st.Payload.ExprSpan())
			}
		}
		if p.cur().Kind == spec.TokBecause {
			p.advance()
			st.Reason = p.parseExpr()
			if st.Reason != nil {
				st.Span = st.Span.Merge(st.Reason.ExprSpan())
			}
		}
		return st

	case spec.TokFail:
		start := p.advance().Span
		codeTok := p.advance()
		var msg spec.Expr
		sp := start.Merge(codeTok.Span)
		if p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF && p.cur().Kind != spec.TokEnd {
			msg = p.parseExpr()
			if msg != nil {
				sp = sp.Merge(msg.ExprSpan())
			}
		}
		return &spec.FailStmt{Code: unquote(codeTok.Raw), Message: msg, Span: sp}

	case spec.TokRepeat:
		start := p.advance().Span
		lbl := ""
		if p.cur().Kind == spec.TokIdentLower && p.peek(1).Kind != spec.TokNewline {
			lbl = p.advance().Raw
		}
		cnt := p.parseNatExpr()
		p.skipNewlines()
		p.pushBlock(spec.TokRepeat)
		body := p.parseBlockUntil(spec.TokEnd)
		p.popBlock()
		endTok, _ := p.expect(spec.TokEnd, "'end'")
		return &spec.RepeatStmt{Label: lbl, Count: cnt, Body: body, Span: start.Merge(endTok.Span)}

	case spec.TokEncore:
		start := p.advance().Span
		numTok, _ := p.expect(spec.TokInt, "retry count")
		retries, _ := strconv.ParseUint(numTok.Raw, 10, 64)
		p.skipNewlines()
		p.pushBlock(spec.TokEncore)
		body := p.parseBlockUntil(spec.TokRecourse, spec.TokEnd)
		errVar := ""
		var handler []spec.Stmt
		if p.cur().Kind == spec.TokRecourse {
			p.advance()
			if p.cur().Kind == spec.TokAs {
				p.advance()
				errVar = p.advance().Raw
			}
			// Replace TokEncore with TokRecourse so inner `recourse as` doesn't merge into it.
			if len(p.openBlocks) > 0 && p.openBlocks[len(p.openBlocks)-1] == spec.TokEncore {
				p.openBlocks[len(p.openBlocks)-1] = spec.TokRecourse
			}
			p.skipNewlines()
			handler = p.parseBlockUntil(spec.TokEnd)
		}
		p.popBlock()
		endTok, _ := p.expect(spec.TokEnd, "'end'")
		return &spec.EncoreStmt{Retries: retries, Body: body, ErrVar: errVar, Handler: handler, Span: start.Merge(endTok.Span)}

	case spec.TokRecourse:
		start := p.advance().Span
		if p.cur().Kind == spec.TokAs {
			p.advance()
			errVar := p.advance().Raw
			var codes []string
			for p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
				codes = append(codes, unquote(p.advance().Raw))
			}
			p.skipNewlines()
			p.pushBlock(spec.TokRecourse)
			handler := p.parseBlockUntil(spec.TokEnd)
			p.popBlock()
			endTok, _ := p.expect(spec.TokEnd, "'end'")
			return &spec.RecourseHandlerStmt{ErrVar: errVar, Codes: codes, Handler: handler, Span: start.Merge(endTok.Span)}
		}
		val := p.parseExpr()
		sp := start
		if val != nil {
			sp = start.Merge(val.ExprSpan())
		}
		return &spec.RecourseNoteStmt{Value: val, Span: sp}

	case spec.TokUsing:
		start := p.advance().Span
		nameTok := p.advance()
		p.expect(spec.TokEq, "'='")
		val := p.parseExpr()
		p.skipNewlines()
		p.pushBlock(spec.TokUsing)
		body := p.parseBlockUntil(spec.TokEnd)
		p.popBlock()
		endTok, _ := p.expect(spec.TokEnd, "'end'")
		return &spec.UsingStmt{Name: nameTok.Raw, Value: val, Body: body, Span: start.Merge(endTok.Span)}

	case spec.TokScope:
		start := p.advance().Span
		svTok := p.advance()
		var issuer spec.Expr
		if p.cur().Kind == spec.TokBy {
			p.advance()
			issuer = p.parseExpr()
		}
		if p.cur().Kind == spec.TokIn {
			p.advance()
		}
		p.skipNewlines()
		p.pushBlock(spec.TokScope)
		body := p.parseBlockUntil(spec.TokEnd)
		p.popBlock()
		endTok, _ := p.expect(spec.TokEnd, "'end'")
		return &spec.ScopeStmt{ScopeVar: svTok.Raw, Issuer: issuer, Body: body, Span: start.Merge(endTok.Span)}

	case spec.TokOpen:
		start := p.advance().Span
		target := p.parseExpr()
		p.expect(spec.TokAs, "'as'")
		p.expect(spec.TokLParen, "'('")
		staticTok := p.advance()
		p.expect(spec.TokComma, "','")
		bindTok := p.advance()
		p.expect(spec.TokRParen, "')'")
		if p.cur().Kind == spec.TokIn {
			p.advance()
			if p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
				body := p.parseExpr()
				sp := start
				if body != nil {
					sp = start.Merge(body.ExprSpan())
				}
				return &spec.ExprStmt{
					Expr: &spec.OpenExpr{Target: target, Static: staticTok.Raw, Binding: bindTok.Raw, Body: body, Span: sp},
					Span: sp,
				}
			}
		}
		p.skipNewlines()
		p.pushBlock(spec.TokOpen)
		body := p.parseBlockUntil(spec.TokEnd)
		p.popBlock()
		endTok, _ := p.expect(spec.TokEnd, "'end'")
		return &spec.OpenStmt{Target: target, Static: staticTok.Raw, Binding: bindTok.Raw, Body: body, Span: start.Merge(endTok.Span)}

	case spec.TokIf:
		return p.parseIfStmt()

	case spec.TokLet:
		start := p.advance().Span
		pat := p.parsePattern()
		var ty spec.TypeExpr
		if p.cur().Kind == spec.TokColon {
			p.advance()
			ty = p.parseTypeExpr()
		}
		if _, ok := p.expect(spec.TokEq, "'='"); !ok {
			p.syncLine()
			return nil
		}
		val := p.parseExpr()
		sp := start
		if val != nil {
			sp = start.Merge(val.ExprSpan())
		}
		return &spec.BindStmt{Pattern: pat, Type: ty, Value: val, Span: sp}
	}

	// Frame send with target binding: `target = sender <kind> ...`
	if p.cur().Kind == spec.TokIdentLower && p.peek(1).Kind == spec.TokEq &&
		p.peek(2).Kind == spec.TokIdentLower && p.peek(3).Kind == spec.TokFrameKind {
		targetTok := p.advance()
		p.advance() // =
		return p.parseFrameStmt(targetTok.Raw, targetTok.Span)
	}
	// Bare frame send: `sender <kind> ...`
	if p.cur().Kind == spec.TokIdentLower && p.peek(1).Kind == spec.TokFrameKind {
		return p.parseFrameStmt("", p.cur().Span)
	}

	// Wildcard binding without `let`: `_ [: ty] = expr`
	if p.cur().Kind == spec.TokUnderscore && (p.peek(1).Kind == spec.TokEq || p.peek(1).Kind == spec.TokColon) {
		uTok := p.advance()
		return p.finishBindStmt(&spec.WildPat{Span: uTok.Span}, uTok.Span)
	}

	// Tuple destructuring binding without `let`: `(a, b) [: ty] = expr`
	if p.cur().Kind == spec.TokLParen && p.isTupleBindStart() {
		start := p.cur().Span
		pat := p.parsePattern()
		return p.finishBindStmt(pat, start)
	}

	// Binding: `name [: ty] = expr`
	if p.cur().Kind == spec.TokIdentLower && (p.peek(1).Kind == spec.TokEq || p.peek(1).Kind == spec.TokColon) {
		nameTok := p.advance()
		return p.finishBindStmt(&spec.VarPat{Name: nameTok.Raw, Span: nameTok.Span}, nameTok.Span)
	}

	// Expression statement.
	e := p.parseExpr()
	if e == nil {
		p.syncLine()
		return nil
	}
	return &spec.ExprStmt{Expr: e, Span: e.ExprSpan()}
}

func (p *parser) finishBindStmt(pat spec.Pattern, start spec.Span) spec.Stmt {
	var ty spec.TypeExpr
	if p.cur().Kind == spec.TokColon {
		p.advance()
		ty = p.parseTypeExpr()
	}
	if _, ok := p.expect(spec.TokEq, "'='"); !ok {
		p.syncLine()
		return nil
	}
	val := p.parseExpr()
	sp := start
	if val != nil {
		sp = sp.Merge(val.ExprSpan())
	}
	return &spec.BindStmt{
		Pattern: pat,
		Type:    ty,
		Value:   val,
		Span:    sp,
	}
}

func (p *parser) isTupleBindStart() bool {
	i := p.pos
	depth := 0
	for i < len(p.tokens) {
		switch p.tokens[i].Kind {
		case spec.TokLParen:
			depth++
		case spec.TokRParen:
			depth--
			if depth == 0 {
				if i+1 < len(p.tokens) {
					nk := p.tokens[i+1].Kind
					return nk == spec.TokEq || nk == spec.TokColon
				}
				return false
			}
		case spec.TokEOF:
			return false
		}
		i++
	}
	return false
}

func (p *parser) parseIfStmt() spec.Stmt {
	start := p.advance().Span // if
	cond := p.parseExpr()
	// Single-line `if cond then expr else expr` -> ExprStmt(IfExpr)
	if p.cur().Kind == spec.TokThen {
		p.advance()
		thenE := p.parseExpr()
		var elseE spec.Expr
		sp := start
		if thenE != nil {
			sp = start.Merge(thenE.ExprSpan())
		}
		if p.cur().Kind == spec.TokElse {
			p.advance()
			elseE = p.parseExpr()
			if elseE != nil {
				sp = start.Merge(elseE.ExprSpan())
			}
		}
		return &spec.ExprStmt{Expr: &spec.IfExpr{Cond: cond, Then: thenE, Else: elseE, Span: sp}, Span: sp}
	}
	p.skipNewlines()
	p.pushBlock(spec.TokIf)
	thenStmts := p.parseBlockUntil(spec.TokElse, spec.TokEnd)
	var elseStmts []spec.Stmt
	if p.cur().Kind == spec.TokElse {
		p.advance()
		p.skipNewlines()
		elseStmts = p.parseBlockUntil(spec.TokEnd)
	}
	p.popBlock()
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.IfStmt{Cond: cond, Then: thenStmts, Else: elseStmts, Span: start.Merge(endTok.Span)}
}

func (p *parser) parseFrameParts(start spec.Span) (sender, kind string, glyphs []uint16, payload spec.Expr, refScope, ref string, span spec.Span) {
	senderTok := p.advance()
	kindTok := p.advance()
	sender = senderTok.Raw
	kind = strings.TrimSuffix(strings.TrimPrefix(kindTok.Raw, "<"), ">")
	span = start.Merge(kindTok.Span)
	// Optional glyph sequence `<00><16>...`
	for p.cur().Kind == spec.TokGlyph {
		g := p.advance()
		glyphs = append(glyphs, g.GlyphVal)
		span = span.Merge(g.Span)
	}
	// Optional payload ($var, string, call, field access, etc.) if not @ref or terminator.
	if len(glyphs) == 0 && p.cur().Kind != spec.TokAt &&
		p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF &&
		p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokRParen &&
		p.cur().Kind != spec.TokComma && p.cur().Kind != spec.TokSemi {
		payload = p.parsePostfixExpr()
		if payload != nil {
			span = span.Merge(payload.ExprSpan())
		}
	}
	// Optional `@ref` or `@scope.ref`
	if p.cur().Kind == spec.TokAt {
		p.advance()
		refTok := p.advance()
		ref = refTok.Raw
		span = span.Merge(refTok.Span)
		if p.cur().Kind == spec.TokDot && (p.peek(1).Kind == spec.TokIdentLower || p.peek(1).Kind == spec.TokIdentUpper) {
			p.advance()
			r2 := p.advance()
			refScope = ref
			ref = r2.Raw
			span = span.Merge(r2.Span)
		}
	}
	return
}

func (p *parser) parseFrameStmt(target string, start spec.Span) *spec.FrameStmt {
	sender, kind, glyphs, payload, refScope, ref, span := p.parseFrameParts(start)
	return &spec.FrameStmt{
		Target:   target,
		Sender:   sender,
		Kind:     kind,
		Glyphs:   glyphs,
		Payload:  payload,
		Ref:      ref,
		RefScope: refScope,
		Span:     span,
	}
}
