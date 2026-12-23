package frontend

import (
	"strconv"
	"unicode"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (p *parser) parseBlockUntil(stops ...TokenKind) *BlockExpr {
	if !p.enterDepth(p.peek().Span, "block") {
		return &BlockExpr{Span: p.peek().Span}
	}
	defer p.leaveDepth()
	isStop := func(k TokenKind) bool {
		if k == TokEOF {
			return true
		}
		for _, s := range stops {
			if k == s {
				return true
			}
		}
		return false
	}

	p.skipNewlines()
	start := p.peek().Span
	var stmts []*Stmt
	for !isStop(p.peek().Kind) {
		before := p.pos
		st := p.parseStmt()
		if st != nil {
			stmts = append(stmts, st)
		}
		if p.pos == before {
			p.errorAt(p.peek().Span, "unexpected token %s in block", p.peek())
			p.next()
		} else if !isStop(p.peek().Kind) && p.peek().Kind != TokNewline && p.peek().Kind != TokSemi {
			p.errorAt(p.peek().Span, "expected newline or ';' after statement, got %s", p.peek())
			for !isStop(p.peek().Kind) && p.peek().Kind != TokNewline && p.peek().Kind != TokSemi {
				p.next()
			}
		}
		p.skipNewlines()
	}

	blk := &BlockExpr{Stmts: stmts, Span: start}
	// Promote final bare expression statement to block tail value.
	if len(stmts) > 0 && stmts[len(stmts)-1].Kind == StmtExpr {
		last := stmts[len(stmts)-1]
		blk.Tail = last.Value
		blk.Stmts = stmts[:len(stmts)-1]
	}
	if len(stmts) > 0 {
		blk.Span = spanJoin(start, stmts[len(stmts)-1].Span)
	}
	return blk
}

func (p *parser) parseStmt() *Stmt {
	t := p.peek()
	switch t.Kind {
	case KwLet:
		start := p.next().Span
		mut := false
		if p.peek().Kind == KwMut {
			mut = true
			p.next()
		}
		nameTok, _ := p.expectFieldIdent("variable name")
		var typ *TypeExpr
		if p.peek().Kind == TokColon {
			p.next()
			typ = p.parseType()
		}
		p.expect(TokAssign, "'='")
		val := p.parseExpr()
		sp := spanJoin(start, val.ExprSpan())
		return &Stmt{Kind: StmtLet, Name: nameTok.Lexeme, Mutable: mut, Type: typ, Value: val, Span: sp}
	case KwReturn:
		start := p.next().Span
		if p.peek().Kind == TokNewline || p.peek().Kind == KwEnd || p.peek().Kind == KwElse || p.peek().Kind == TokEOF {
			return &Stmt{Kind: StmtReturn, Span: start}
		}
		val := p.parseExpr()
		return &Stmt{Kind: StmtReturn, Value: val, Span: spanJoin(start, val.ExprSpan())}
	case KwDefer:
		start := p.next().Span
		p.expect(KwCompensate, "'compensate' after 'defer'")
		cTok, _ := p.expectIdent("compensator name")
		var arg Expr
		endSp := cTok.Span
		if p.peek().Kind == TokLParen {
			p.next()
			if p.peek().Kind != TokRParen {
				arg = p.parseExpr()
			}
			rp, _ := p.expect(TokRParen, "')'")
			endSp = rp.Span
		}
		return &Stmt{Kind: StmtDeferCompensate, Compensator: cTok.Lexeme, Value: arg, Span: spanJoin(start, endSp)}
	case TokIdent:
		// Mutable assignment: `x = expr`
		if p.peekAt(1).Kind == TokAssign {
			nameTok := p.next()
			p.next() // =
			val := p.parseExpr()
			return &Stmt{Kind: StmtAssign, Name: nameTok.Lexeme, Value: val, Span: spanJoin(nameTok.Span, val.ExprSpan())}
		}
	}
	e := p.parseExpr()
	return &Stmt{Kind: StmtExpr, Value: e, Span: e.ExprSpan()}
}

func (p *parser) parseExpr() Expr {
	if !p.enterDepth(p.peek().Span, "expression") {
		return &UnitLitExpr{exprBase: exprBase{p.peek().Span}}
	}
	defer p.leaveDepth()
	return p.parseOr()
}

func (p *parser) parseOr() Expr {
	left := p.parseAnd()
	for p.peek().Kind == TokOrOr || p.peek().Kind == KwOr {
		op := p.next()
		right := p.parseAnd()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: "||", Left: left, Right: right}
		_ = op
	}
	return left
}

func (p *parser) parseAnd() Expr {
	left := p.parseBitOr()
	for p.peek().Kind == TokAndAnd || p.peek().Kind == KwAnd {
		p.next()
		right := p.parseBitOr()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: "&&", Left: left, Right: right}
	}
	return left
}

func (p *parser) parseBitOr() Expr {
	left := p.parseBitXor()
	for p.peek().Kind == TokPipe {
		p.next()
		right := p.parseBitXor()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: "|", Left: left, Right: right}
	}
	return left
}

func (p *parser) parseBitXor() Expr {
	left := p.parseBitAnd()
	for p.peek().Kind == TokCaret {
		p.next()
		right := p.parseBitAnd()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: "^", Left: left, Right: right}
	}
	return left
}

func (p *parser) parseBitAnd() Expr {
	left := p.parseCmp()
	for p.peek().Kind == TokAmp {
		p.next()
		right := p.parseCmp()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: "&", Left: left, Right: right}
	}
	return left
}

func (p *parser) parseCmp() Expr {
	left := p.parseShift()
	for {
		var op string
		switch p.peek().Kind {
		case TokEq:
			op = "=="
		case TokNe:
			op = "!="
		case TokLt:
			op = "<"
		case TokLe:
			op = "<="
		case TokGt:
			op = ">"
		case TokGe:
			op = ">="
		default:
			return left
		}
		p.next()
		right := p.parseShift()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: op, Left: left, Right: right}
	}
}

func (p *parser) parseShift() Expr {
	left := p.parseAdd()
	for p.peek().Kind == TokShl || p.peek().Kind == TokShr {
		op := p.next().Lexeme
		right := p.parseAdd()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: op, Left: left, Right: right}
	}
	return left
}

func (p *parser) parseAdd() Expr {
	left := p.parseMul()
	for p.peek().Kind == TokPlus || p.peek().Kind == TokMinus {
		op := p.next().Lexeme
		right := p.parseMul()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: op, Left: left, Right: right}
	}
	return left
}

func (p *parser) parseMul() Expr {
	left := p.parseCast()
	for p.peek().Kind == TokStar || p.peek().Kind == TokSlash || p.peek().Kind == TokPercent {
		op := p.next().Lexeme
		right := p.parseCast()
		left = &BinaryExpr{exprBase: exprBase{spanJoin(left.ExprSpan(), right.ExprSpan())}, Op: op, Left: left, Right: right}
	}
	return left
}

func (p *parser) parseCast() Expr {
	e := p.parseUnary()
	for p.peek().Kind == KwAs {
		p.next()
		t := p.parseType()
		e = &CastExpr{exprBase: exprBase{spanJoin(e.ExprSpan(), t.Span)}, Value: e, Type: t}
	}
	return e
}

func (p *parser) parseUnary() Expr {
	if !p.enterDepth(p.peek().Span, "expression") {
		return &UnitLitExpr{exprBase: exprBase{p.peek().Span}}
	}
	defer p.leaveDepth()
	switch p.peek().Kind {
	case TokBang, KwNot:
		op := p.next()
		sub := p.parseUnary()
		return &UnaryExpr{exprBase: exprBase{spanJoin(op.Span, sub.ExprSpan())}, Op: "!", Operand: sub}
	case TokMinus:
		op := p.next()
		sub := p.parseUnary()
		return &UnaryExpr{exprBase: exprBase{spanJoin(op.Span, sub.ExprSpan())}, Op: "-", Operand: sub}
	case TokTilde:
		op := p.next()
		sub := p.parseUnary()
		return &UnaryExpr{exprBase: exprBase{spanJoin(op.Span, sub.ExprSpan())}, Op: "~", Operand: sub}
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() Expr {
	e := p.parsePrimary()
	for {
		switch p.peek().Kind {
		case TokQuestion:
			q := p.next()
			e = &PropagateExpr{exprBase: exprBase{spanJoin(e.ExprSpan(), q.Span)}, Value: e}
		case TokDot:
			p.next()
			if p.peek().Kind == TokInt {
				idxTok := p.next()
				idx, err := strconv.Atoi(idxTok.Lexeme)
				if err != nil {
					p.errorAt(idxTok.Span, "invalid tuple index %q", idxTok.Lexeme)
				}
				e = &TupleIndexExpr{exprBase: exprBase{spanJoin(e.ExprSpan(), idxTok.Span)}, Target: e, Index: idx}
				continue
			}
			fTok, _ := p.expectFieldIdent("field or method name")
			e = &FieldExpr{exprBase: exprBase{spanJoin(e.ExprSpan(), fTok.Span)}, Target: e, Field: fTok.Lexeme}
			// Optional generic type arguments on method call: x.method<T>(...)
			if p.peek().Kind == TokLt {
				if targs, ok := p.tryParseCallTypeArgs(true); ok {
					args, named, rp := p.parseCallArgs()
					e = &CallExpr{exprBase: exprBase{spanJoin(e.ExprSpan(), rp.Span)}, Callee: e, TypeArgs: targs, Args: args, NamedArgs: named}
				}
			}
		case TokLParen:
			args, named, rp := p.parseCallArgs()
			e = &CallExpr{exprBase: exprBase{spanJoin(e.ExprSpan(), rp.Span)}, Callee: e, Args: args, NamedArgs: named}
		case TokLt:
			// Speculative generic call: `fn<T1, T2>(args...)` or `None<T>`.
			requireLParen := true
			if id, ok := e.(*IdentExpr); ok && id.Name == "None" {
				requireLParen = false
			}
			if targs, ok := p.tryParseCallTypeArgs(requireLParen); ok {
				if p.peek().Kind == TokLParen {
					args, named, rp := p.parseCallArgs()
					e = &CallExpr{exprBase: exprBase{spanJoin(e.ExprSpan(), rp.Span)}, Callee: e, TypeArgs: targs, Args: args, NamedArgs: named}
				} else {
					endSp := e.ExprSpan()
					if len(targs) > 0 {
						endSp = spanJoin(endSp, targs[len(targs)-1].Span)
					}
					e = &CallExpr{exprBase: exprBase{endSp}, Callee: e, TypeArgs: targs}
				}
				continue
			}
			return e
		default:
			return e
		}
	}
}

func (p *parser) tryParseCallTypeArgs(requireLParen bool) ([]*TypeExpr, bool) {
	savePos := p.pos
	saveDiags := len(p.diags)
	saveUndo := len(p.tokUndo)
	p.specDepth++

	finish := func() {
		p.specDepth--
		if p.specDepth == 0 {
			p.tokUndo = p.tokUndo[:0]
		}
	}

	rollback := func() {
		if p.depthHit {
			finish()
			return
		}
		for i := len(p.tokUndo) - 1; i >= saveUndo; i-- {
			u := p.tokUndo[i]
			p.toks[u.idx] = u.tok
		}
		p.tokUndo = p.tokUndo[:saveUndo]
		p.pos = savePos
		p.diags = p.diags[:saveDiags]
		finish()
	}

	p.next() // <
	var args []*TypeExpr
	for p.peek().Kind != TokGt && p.peek().Kind != TokShr && p.peek().Kind != TokEOF {
		if p.peek().Kind == TokInt {
			// Numeric bound arg in `map_new<K, V, 8>()`
			n, sp, ok := p.parseUint64("capacity")
			if !ok || p.depthHit {
				rollback()
				return nil, false
			}
			args = append(args, &TypeExpr{Name: "#num", Nums: []uint64{n}, Span: sp})
		} else if p.isWord("asc") || p.isWord("desc") {
			w := p.next()
			args = append(args, &TypeExpr{Name: "#label", Labels: []string{w.Lexeme}, Span: w.Span})
		} else {
			args = append(args, p.parseType())
		}
		if p.depthHit || len(p.diags) > saveDiags {
			rollback()
			return nil, false
		}
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	p.expectGt()
	if p.depthHit || len(p.diags) > saveDiags || len(args) == 0 {
		rollback()
		return nil, false
	}
	if requireLParen && p.peek().Kind != TokLParen {
		rollback()
		return nil, false
	}
	finish()
	return args, true
}

func (p *parser) parseCallArgs() ([]Expr, []NamedArgExpr, Token) {
	p.expect(TokLParen, "'('")
	var args []Expr
	var named []NamedArgExpr
	for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == TokRParen {
			break
		}
		if (p.peek().Kind == TokIdent || p.peek().Kind >= KwFari) && p.peekAt(1).Kind == TokColon {
			kTok := p.next()
			p.next() // :
			v := p.parseExpr()
			named = append(named, NamedArgExpr{Name: kTok.Lexeme, Value: v, Span: spanJoin(kTok.Span, v.ExprSpan())})
		} else {
			args = append(args, p.parseExpr())
		}
		p.skipNewlines()
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	rp, _ := p.expect(TokRParen, "')'")
	return args, named, rp
}

func startsUpper(s string) bool {
	for _, r := range s {
		return unicode.IsUpper(r)
	}
	return false
}

func (p *parser) parsePrimary() Expr {
	t := p.peek()
	switch t.Kind {
	case KwTrue:
		p.next()
		return &BoolLitExpr{exprBase: exprBase{t.Span}, Value: true}
	case KwFalse:
		p.next()
		return &BoolLitExpr{exprBase: exprBase{t.Span}, Value: false}
	case TokInt:
		p.next()
		return &IntLitExpr{exprBase: exprBase{t.Span}, Raw: t.Lexeme, Suffix: t.Suffix}
	case TokFloat:
		p.next()
		return &FloatLitExpr{exprBase: exprBase{t.Span}, Raw: t.Lexeme}
	case TokString:
		p.next()
		return &StringLitExpr{exprBase: exprBase{t.Span}, Value: t.StrVal}
	case TokBytes:
		p.next()
		return &BytesLitExpr{exprBase: exprBase{t.Span}, Value: t.Bytes}
	case TokLParen:
		start := p.next().Span
		if p.peek().Kind == TokRParen {
			rp := p.next()
			return &UnitLitExpr{exprBase: exprBase{spanJoin(start, rp.Span)}}
		}
		first := p.parseExpr()
		if p.peek().Kind == TokComma {
			elems := []Expr{first}
			for p.peek().Kind == TokComma {
				p.next()
				if p.peek().Kind == TokRParen {
					break
				}
				elems = append(elems, p.parseExpr())
			}
			rp, _ := p.expect(TokRParen, "')'")
			return &TupleLitExpr{exprBase: exprBase{spanJoin(start, rp.Span)}, Elems: elems}
		}
		p.expect(TokRParen, "')'")
		return first
	case TokLBracket:
		return p.parseSeqLit()
	case KwIf:
		return p.parseIfExpr()
	case KwMatch:
		return p.parseMatchExpr()
	case KwFold:
		return p.parseFoldExpr()
	case KwRepeat:
		return p.parseRepeatExpr()
	case KwBreak:
		return p.parseBreakExpr()
	case KwContinue:
		return p.parseContinueExpr()
	case KwFn, KwOnce:
		return p.parseClosureExpr()
	case KwDo:
		start := p.next().Span
		blk := p.parseBlockUntil(KwEnd)
		endTok, _ := p.expect(KwEnd, "'end' closing do block")
		return &BlockValueExpr{exprBase: exprBase{spanJoin(start, endTok.Span)}, Block: blk}
	case KwAwait, KwPerform, KwRequest:
		return p.parsePerformExpr()
	case KwCheckpoint:
		start := p.next().Span
		p.expect(TokLParen, "'('")
		v := p.parseExpr()
		rp, _ := p.expect(TokRParen, "')'")
		return &CheckpointExpr{exprBase: exprBase{spanJoin(start, rp.Span)}, Value: v}
	case KwRestore:
		start := p.next().Span
		p.expect(TokLt, "'<'")
		tt := p.parseType()
		p.expectGt()
		p.expect(TokLParen, "'('")
		v := p.parseExpr()
		rp, _ := p.expect(TokRParen, "')'")
		return &RestoreExpr{exprBase: exprBase{spanJoin(start, rp.Span)}, TargetType: tt, Value: v}
	case KwReconcile:
		start := p.next().Span
		p.expect(TokLParen, "'('")
		tk := p.parseExpr()
		p.expect(TokComma, "','")
		op := p.parseExpr()
		rp, _ := p.expect(TokRParen, "')'")
		return &ReconcileExpr{exprBase: exprBase{spanJoin(start, rp.Span)}, Ticket: tk, OpID: op}
	case KwSpawn:
		return p.parseSpawnExpr()
	case KwSelect:
		return p.parseSelectExpr()
	case KwRace, KwJoin, KwQuorum:
		return p.parseConcurrentExpr()
	case KwDeadline:
		return p.parseDeadlineExpr()
	case KwRetry:
		return p.parseRetryExpr()
	case KwCompensate:
		return p.parseCompensateExpr()
	case KwCancel:
		start := p.next().Span
		p.expect(TokLParen, "'('")
		tgt := p.parseExpr()
		rp, _ := p.expect(TokRParen, "')'")
		return &CancelExpr{exprBase: exprBase{spanJoin(start, rp.Span)}, Target: tgt}
	case TokIdent:
		// JSON literal shorthands.
		switch t.Lexeme {
		case "json_missing":
			p.next()
			return &JsonLitExpr{exprBase: exprBase{t.Span}, Kind: ir.JsonMissing}
		case "json_null":
			p.next()
			return &JsonLitExpr{exprBase: exprBase{t.Span}, Kind: ir.JsonNull}
		case "json_bool", "json_number", "json_string":
			if p.peekAt(1).Kind == TokLParen {
				p.next()
				p.next() // (
				v := p.parseExpr()
				rp, _ := p.expect(TokRParen, "')'")
				jk := ir.JsonBool
				if t.Lexeme == "json_number" {
					jk = ir.JsonNumber
				} else if t.Lexeme == "json_string" {
					jk = ir.JsonString
				}
				return &JsonLitExpr{exprBase: exprBase{spanJoin(t.Span, rp.Span)}, Kind: jk, Value: v}
			}
		case "json_array":
			if p.peekAt(1).Kind == TokLBracket {
				p.next()
				p.next() // [
				var elems []Expr
				for p.peek().Kind != TokRBracket && p.peek().Kind != TokEOF {
					elems = append(elems, p.parseExpr())
					if p.peek().Kind == TokComma {
						p.next()
						continue
					}
					break
				}
				rb, _ := p.expect(TokRBracket, "']'")
				return &JsonLitExpr{exprBase: exprBase{spanJoin(t.Span, rb.Span)}, Kind: ir.JsonArray, Elems: elems}
			}
		case "json_object":
			if p.peekAt(1).Kind == TokLBrace {
				p.next()
				p.next() // {
				var fields []FieldInitExpr
				for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
					p.skipNewlines()
					if p.peek().Kind == TokRBrace {
						break
					}
					var kName string
					var kSp ir.Span
					if p.peek().Kind == TokString {
						kName, kSp, _ = p.parseString("json field")
					} else {
						kt, _ := p.expectFieldIdent("json field")
						kName, kSp = kt.Lexeme, kt.Span
					}
					p.expect(TokColon, "':'")
					v := p.parseExpr()
					fields = append(fields, FieldInitExpr{Name: kName, Value: v, Span: spanJoin(kSp, v.ExprSpan())})
					p.skipNewlines()
					if p.peek().Kind == TokComma {
						p.next()
						continue
					}
					break
				}
				rb, _ := p.expect(TokRBrace, "'}'")
				return &JsonLitExpr{exprBase: exprBase{spanJoin(t.Span, rb.Span)}, Kind: ir.JsonObject, Fields: fields}
			}
		}
		p.next()
		// Record literal or record update: `TypeName { f: v, ... }` / `TypeName<T> { f: v, ... }`
		if startsUpper(t.Lexeme) && p.peek().Kind == TokLBrace {
			return p.parseRecordLit(t.Lexeme, nil, t.Span)
		}
		if startsUpper(t.Lexeme) && p.peek().Kind == TokLt {
			if targs, ok := p.tryParseTypeArgsBefore(TokLBrace); ok {
				return p.parseRecordLit(t.Lexeme, targs, t.Span)
			}
		}
		return &IdentExpr{exprBase: exprBase{t.Span}, Name: t.Lexeme}
	default:
		p.errorAt(t.Span, "expected expression, got %s", t)
		p.next()
		return &UnitLitExpr{exprBase: exprBase{t.Span}}
	}
}

func (p *parser) parseSeqLit() Expr {
	start := p.next().Span // [
	var elems []Expr
	var capVal uint64
	for p.peek().Kind != TokRBracket && p.peek().Kind != TokSemi && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == TokRBracket || p.peek().Kind == TokSemi {
			break
		}
		elems = append(elems, p.parseExpr())
		p.skipNewlines()
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	if p.peek().Kind == TokSemi {
		p.next()
		p.eatWord("cap")
		capVal, _, _ = p.parseUint64("sequence literal capacity")
	}
	rb, _ := p.expect(TokRBracket, "']'")
	return &SeqLitExpr{exprBase: exprBase{spanJoin(start, rb.Span)}, Elems: elems, Capacity: capVal}
}

func (p *parser) tryParseTypeArgsBefore(nextKind TokenKind) ([]*TypeExpr, bool) {
	savePos := p.pos
	saveDiags := len(p.diags)
	saveUndo := len(p.tokUndo)
	p.specDepth++

	finish := func() {
		p.specDepth--
		if p.specDepth == 0 {
			p.tokUndo = p.tokUndo[:0]
		}
	}

	rollback := func() {
		if p.depthHit {
			finish()
			return
		}
		for i := len(p.tokUndo) - 1; i >= saveUndo; i-- {
			u := p.tokUndo[i]
			p.toks[u.idx] = u.tok
		}
		p.tokUndo = p.tokUndo[:saveUndo]
		p.pos = savePos
		p.diags = p.diags[:saveDiags]
		finish()
	}

	p.next() // <
	var args []*TypeExpr
	for p.peek().Kind != TokGt && p.peek().Kind != TokShr && p.peek().Kind != TokEOF {
		args = append(args, p.parseType())
		if p.depthHit || len(p.diags) > saveDiags {
			rollback()
			return nil, false
		}
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	p.expectGt()
	if p.depthHit || len(p.diags) > saveDiags || len(args) == 0 || p.peek().Kind != nextKind {
		rollback()
		return nil, false
	}
	finish()
	return args, true
}

func (p *parser) parseRecordLit(typeName string, typeArgs []*TypeExpr, start ir.Span) Expr {
	p.expect(TokLBrace, "'{'")
	var base Expr
	var fields []FieldInitExpr
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == TokRBrace {
			break
		}
		if p.peek().Kind == TokDotDot {
			p.next()
			base = p.parseExpr()
		} else {
			fn, _ := p.expectFieldIdent("field name")
			p.expect(TokColon, "':'")
			v := p.parseExpr()
			fields = append(fields, FieldInitExpr{Name: fn.Lexeme, Value: v, Span: spanJoin(fn.Span, v.ExprSpan())})
		}
		p.skipNewlines()
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	rb, _ := p.expect(TokRBrace, "'}'")
	return &RecordLitExpr{
		exprBase: exprBase{spanJoin(start, rb.Span)},
		TypeName: typeName,
		TypeArgs: typeArgs,
		Base:     base,
		Fields:   fields,
	}
}

func (p *parser) parseIfExpr() Expr {
	start := p.next().Span // KwIf
	cond := p.parseExpr()
	p.expect(KwThen, "'then'")
	if p.peek().Kind != TokNewline {
		// Inline single-expression form: `if cond then expr else expr [end]`
		thenE := p.parseExpr()
		thenBlk := &BlockExpr{Tail: thenE, Span: thenE.ExprSpan()}
		var elseBlk *BlockExpr
		endSp := thenE.ExprSpan()
		if p.peek().Kind == KwElse {
			p.next()
			elseE := p.parseExpr()
			elseBlk = &BlockExpr{Tail: elseE, Span: elseE.ExprSpan()}
			endSp = elseE.ExprSpan()
		}
		if p.peek().Kind == KwEnd {
			endSp = p.next().Span
		}
		return &IfExpr{exprBase: exprBase{spanJoin(start, endSp)}, Cond: cond, Then: thenBlk, Else: elseBlk}
	}
	p.skipNewlines()
	thenBlk := p.parseBlockUntil(KwElse, KwEnd)
	var elseBlk *BlockExpr
	if p.peek().Kind == KwElse {
		p.next()
		p.skipNewlines()
		elseBlk = p.parseBlockUntil(KwEnd)
	}
	endTok, _ := p.expect(KwEnd, "'end' closing if")
	return &IfExpr{exprBase: exprBase{spanJoin(start, endTok.Span)}, Cond: cond, Then: thenBlk, Else: elseBlk}
}

func (p *parser) parseMatchExpr() Expr {
	start := p.next().Span // KwMatch
	scrut := p.parseExpr()
	p.skipNewlines()
	var arms []MatchArm
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		pat := p.parsePattern()
		var guard Expr
		if p.peek().Kind == KwWhen {
			p.next()
			guard = p.parseExpr()
		}
		p.expect(TokArrow, "'->'")
		var body Expr
		if p.peek().Kind == TokNewline {
			p.skipNewlines()
			blk := p.parseBlockUntil(KwEnd)
			endB, _ := p.expect(KwEnd, "'end' closing match arm block")
			body = &BlockValueExpr{exprBase: exprBase{spanJoin(blk.Span, endB.Span)}, Block: blk}
		} else {
			body = p.parseExpr()
		}
		arms = append(arms, MatchArm{Pattern: pat, Guard: guard, Body: body, Span: spanJoin(pat.Span, body.ExprSpan())})
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing match")
	return &MatchExpr{exprBase: exprBase{spanJoin(start, endTok.Span)}, Scrutinee: scrut, Arms: arms}
}

func (p *parser) parsePattern() *Pattern {
	if !p.enterDepth(p.peek().Span, "pattern") {
		return &Pattern{Kind: ir.PatWildcard, Span: p.peek().Span}
	}
	defer p.leaveDepth()
	t := p.peek()
	switch t.Kind {
	case KwTrue:
		p.next()
		return &Pattern{Kind: ir.PatConst, Const: &BoolLitExpr{exprBase: exprBase{t.Span}, Value: true}, Span: t.Span}
	case KwFalse:
		p.next()
		return &Pattern{Kind: ir.PatConst, Const: &BoolLitExpr{exprBase: exprBase{t.Span}, Value: false}, Span: t.Span}
	case TokInt, TokMinus:
		low := p.parseSignedIntPatExpr()
		if p.peek().Kind == TokDotDot {
			p.next()
			high := p.parseSignedIntPatExpr()
			return &Pattern{Kind: ir.PatRange, Low: low, High: high, Span: spanJoin(low.ExprSpan(), high.ExprSpan())}
		}
		return &Pattern{Kind: ir.PatConst, Const: low, Span: low.ExprSpan()}
	case TokString:
		p.next()
		return &Pattern{Kind: ir.PatConst, Const: &StringLitExpr{exprBase: exprBase{t.Span}, Value: t.StrVal}, Span: t.Span}
	case TokLParen:
		start := p.next().Span
		if p.peek().Kind == TokRParen {
			rp := p.next()
			return &Pattern{Kind: ir.PatConst, Const: &UnitLitExpr{exprBase: exprBase{spanJoin(start, rp.Span)}}, Span: spanJoin(start, rp.Span)}
		}
		var sub []*Pattern
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			sub = append(sub, p.parsePattern())
			if p.peek().Kind == TokComma {
				p.next()
				continue
			}
			break
		}
		rp, _ := p.expect(TokRParen, "')'")
		return &Pattern{Kind: ir.PatTuple, Sub: sub, Span: spanJoin(start, rp.Span)}
	case TokIdent:
		p.next()
		if t.Lexeme == "_" {
			return &Pattern{Kind: ir.PatWildcard, Span: t.Span}
		}
		switch t.Lexeme {
		case "Some":
			p.expect(TokLParen, "'('")
			inner := p.parsePattern()
			rp, _ := p.expect(TokRParen, "')'")
			return &Pattern{Kind: ir.PatSome, Sub: []*Pattern{inner}, Span: spanJoin(t.Span, rp.Span)}
		case "None":
			return &Pattern{Kind: ir.PatNone, Span: t.Span}
		case "Ok":
			p.expect(TokLParen, "'('")
			inner := p.parsePattern()
			rp, _ := p.expect(TokRParen, "')'")
			return &Pattern{Kind: ir.PatOk, Sub: []*Pattern{inner}, Span: spanJoin(t.Span, rp.Span)}
		case "Err":
			p.expect(TokLParen, "'('")
			inner := p.parsePattern()
			rp, _ := p.expect(TokRParen, "')'")
			return &Pattern{Kind: ir.PatErr, Sub: []*Pattern{inner}, Span: spanJoin(t.Span, rp.Span)}
		case "Missing", "json_missing":
			return &Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing, Span: t.Span}
		case "Null", "json_null":
			return &Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull, Span: t.Span}
		case "Present", "JsonValue":
			pat := &Pattern{Kind: ir.PatJsonPresence, Name: "value", Span: t.Span}
			if p.peek().Kind == TokLParen {
				p.next()
				inner := p.parsePattern()
				rp, _ := p.expect(TokRParen, "')'")
				pat.Sub = []*Pattern{inner}
				pat.Span = spanJoin(t.Span, rp.Span)
			}
			return pat
		case "million8":
			if p.peek().Kind == TokLParen {
				args, named, rp := p.parseCallArgs()
				call := &CallExpr{
					exprBase:  exprBase{spanJoin(t.Span, rp.Span)},
					Callee:    &IdentExpr{exprBase: exprBase{t.Span}, Name: t.Lexeme},
					Args:      args,
					NamedArgs: named,
				}
				return &Pattern{Kind: ir.PatConst, Const: call, Span: spanJoin(t.Span, rp.Span)}
			}
		}
		// Qualified choice pattern: ChoiceName.VariantName(...)
		if startsUpper(t.Lexeme) && p.peek().Kind == TokDot {
			p.next()
			vTok, _ := p.expectIdent("variant name")
			return p.parseVariantOrRecordPat(t.Lexeme, vTok.Lexeme, spanJoin(t.Span, vTok.Span), true)
		}
		if startsUpper(t.Lexeme) {
			return p.parseVariantOrRecordPat("", t.Lexeme, t.Span, false)
		}
		return &Pattern{Kind: ir.PatVar, Name: t.Lexeme, Span: t.Span}
	default:
		p.errorAt(t.Span, "expected pattern, got %s", t)
		p.next()
		return &Pattern{Kind: ir.PatWildcard, Span: t.Span}
	}
}

func (p *parser) parseSignedIntPatExpr() Expr {
	if p.peek().Kind == TokMinus {
		m := p.next()
		t, _ := p.expect(TokInt, "integer literal")
		return &UnaryExpr{
			exprBase: exprBase{spanJoin(m.Span, t.Span)},
			Op:       "-",
			Operand:  &IntLitExpr{exprBase: exprBase{t.Span}, Raw: t.Lexeme, Suffix: t.Suffix},
		}
	}
	t, _ := p.expect(TokInt, "integer literal")
	return &IntLitExpr{exprBase: exprBase{t.Span}, Raw: t.Lexeme, Suffix: t.Suffix}
}

func (p *parser) parseVariantOrRecordPat(typeName, name string, start ir.Span, isQualifiedChoice bool) *Pattern {
	if p.peek().Kind == TokLParen {
		p.next()
		var sub []*Pattern
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			sub = append(sub, p.parsePattern())
			if p.peek().Kind == TokComma {
				p.next()
				continue
			}
			break
		}
		rp, _ := p.expect(TokRParen, "')'")
		return &Pattern{Kind: ir.PatChoice, TypeName: typeName, Name: name, Sub: sub, Span: spanJoin(start, rp.Span)}
	}
	if p.peek().Kind == TokLBrace {
		p.next()
		var fields []FieldPat
		for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
			fn, _ := p.expectFieldIdent("field pattern name")
			var fp *Pattern
			if p.peek().Kind == TokColon {
				p.next()
				fp = p.parsePattern()
			} else {
				fp = &Pattern{Kind: ir.PatVar, Name: fn.Lexeme, Span: fn.Span}
			}
			fields = append(fields, FieldPat{Name: fn.Lexeme, Pattern: fp, Span: spanJoin(fn.Span, fp.Span)})
			if p.peek().Kind == TokComma {
				p.next()
				continue
			}
			break
		}
		rb, _ := p.expect(TokRBrace, "'}'")
		if isQualifiedChoice {
			return &Pattern{Kind: ir.PatChoice, TypeName: typeName, Name: name, Fields: fields, Span: spanJoin(start, rb.Span)}
		}
		return &Pattern{Kind: ir.PatRecord, TypeName: name, Fields: fields, Span: spanJoin(start, rb.Span)}
	}
	return &Pattern{Kind: ir.PatChoice, TypeName: typeName, Name: name, Span: start}
}

func (p *parser) parseFoldExpr() Expr {
	start := p.next().Span // KwFold
	target := p.parseExpr()
	var initExpr Expr
	var maxSteps uint64
	for p.peek().Kind != TokPipe && p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
		if p.eatWord("init") {
			initExpr = p.parseExpr()
		} else if p.eatWord("max_steps") {
			maxSteps, _, _ = p.parseUint64("fold max_steps")
		} else {
			break
		}
	}
	var accVar, elemVar, idxVar string
	if p.peek().Kind == TokPipe {
		p.next()
		a, _ := p.expectFieldIdent("fold accumulator binder")
		accVar = a.Lexeme
		p.expect(TokComma, "','")
		e, _ := p.expectFieldIdent("fold element binder")
		elemVar = e.Lexeme
		if p.peek().Kind == TokComma {
			p.next()
			ix, _ := p.expectFieldIdent("fold index binder")
			idxVar = ix.Lexeme
		}
		p.expect(TokPipe, "'|'")
	}
	p.skipNewlines()
	step := p.parseBlockUntil(KwEnd)
	endTok, _ := p.expect(KwEnd, "'end' closing fold")
	return &FoldExpr{
		exprBase: exprBase{spanJoin(start, endTok.Span)},
		Target:   target,
		Init:     initExpr,
		MaxSteps: maxSteps,
		AccVar:   accVar,
		ElemVar:  elemVar,
		IndexVar: idxVar,
		Step:     step,
	}
}

func (p *parser) parseRepeatExpr() Expr {
	start := p.next().Span // KwRepeat
	var label string
	if p.peek().Kind == TokIdent && !p.isWord("max_iters") && !p.isWord("with") {
		label = p.next().Lexeme
	}
	var maxIters uint64
	if p.eatWord("max_iters") {
		maxIters, _, _ = p.parseUint64("repeat max_iters")
	}
	var inits []LetInit
	if p.eatWord("with") {
		for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
			mut := false
			if p.peek().Kind == KwMut {
				mut = true
				p.next()
			}
			inName, _ := p.expectFieldIdent("repeat init name")
			var inType *TypeExpr
			if p.peek().Kind == TokColon {
				p.next()
				inType = p.parseType()
			}
			p.expect(TokAssign, "'='")
			inVal := p.parseExpr()
			inits = append(inits, LetInit{Name: inName.Lexeme, Mutable: mut, Type: inType, Value: inVal, Span: spanJoin(inName.Span, inVal.ExprSpan())})
			if p.peek().Kind == TokComma {
				p.next()
				continue
			}
			break
		}
	}
	if p.peek().Kind == KwDo {
		p.next()
	}
	p.skipNewlines()
	body := p.parseBlockUntil(KwEnd)
	endTok, _ := p.expect(KwEnd, "'end' closing repeat")
	return &RepeatExpr{
		exprBase: exprBase{spanJoin(start, endTok.Span)},
		Label:    label,
		MaxIters: maxIters,
		Inits:    inits,
		Body:     body,
	}
}

func (p *parser) parseBreakExpr() Expr {
	start := p.next().Span // KwBreak
	var label string
	var val Expr
	if p.peek().Kind == TokAt {
		p.next()
		lt, _ := p.expectIdent("loop label")
		label = lt.Lexeme
	}
	if p.peek().Kind != TokNewline && p.peek().Kind != KwEnd && p.peek().Kind != KwElse && p.peek().Kind != TokEOF {
		val = p.parseExpr()
	}
	endSp := start
	if val != nil {
		endSp = val.ExprSpan()
	}
	return &BreakExpr{exprBase: exprBase{spanJoin(start, endSp)}, Label: label, Value: val}
}

func (p *parser) parseContinueExpr() Expr {
	start := p.next().Span // KwContinue
	var label string
	var args []Expr
	endSp := start
	if p.peek().Kind == TokAt {
		p.next()
		lt, _ := p.expectIdent("loop label")
		label = lt.Lexeme
		endSp = lt.Span
	}
	if p.peek().Kind == TokLParen {
		a, _, rp := p.parseCallArgs()
		args = a
		endSp = rp.Span
	}
	return &ContinueExpr{exprBase: exprBase{spanJoin(start, endSp)}, Label: label, Args: args}
}

func (p *parser) parseClosureExpr() Expr {
	start := p.peek().Span
	once := false
	if p.peek().Kind == KwOnce {
		once = true
		p.next()
	}
	p.expect(KwFn, "'fn'")
	params := p.parseParams()
	var ret *TypeExpr
	if p.peek().Kind == TokArrow {
		p.next()
		ret = p.parseType()
	}
	effs, _ := p.parseEffectRowOpt()
	if p.peek().Kind == TokFatArrow {
		p.next()
		e := p.parseExpr()
		return &ClosureExpr{
			exprBase: exprBase{spanJoin(start, e.ExprSpan())},
			Once:     once,
			Params:   params,
			Return:   ret,
			Effects:  effs,
			Body:     &BlockExpr{Tail: e, Span: e.ExprSpan()},
		}
	}
	if p.peek().Kind == KwDo {
		p.next()
	}
	p.skipNewlines()
	body := p.parseBlockUntil(KwEnd)
	endTok, _ := p.expect(KwEnd, "'end' closing closure")
	return &ClosureExpr{
		exprBase: exprBase{spanJoin(start, endTok.Span)},
		Once:     once,
		Params:   params,
		Return:   ret,
		Effects:  effs,
		Body:     body,
	}
}

func (p *parser) parsePerformExpr() Expr {
	kw := p.next() // KwAwait, KwPerform, KwRequest
	efTok, _ := p.expectIdent("effect name")
	var arg Expr
	endSp := efTok.Span
	if p.peek().Kind == TokLParen {
		p.next()
		if p.peek().Kind != TokRParen {
			arg = p.parseExpr()
		}
		rp, _ := p.expect(TokRParen, "')'")
		endSp = rp.Span
	}
	var timeoutMS uint64
	if p.eatWord("timeout") {
		var sp ir.Span
		timeoutMS, sp, _ = p.parseDurationMS("timeout")
		endSp = sp
	}
	return &PerformExpr{
		exprBase:  exprBase{spanJoin(kw.Span, endSp)},
		Form:      kw.Lexeme,
		Effect:    efTok.Lexeme,
		Arg:       arg,
		TimeoutMS: timeoutMS,
	}
}

func (p *parser) parseSpawnExpr() Expr {
	start := p.next().Span // KwSpawn
	actorTok, _ := p.expectIdent("actor name")
	var initExpr Expr
	endSp := actorTok.Span
	if p.peek().Kind == TokLParen {
		p.next()
		if p.peek().Kind != TokRParen {
			initExpr = p.parseExpr()
		}
		rp, _ := p.expect(TokRParen, "')'")
		endSp = rp.Span
	}
	var budget *ir.BudgetSpec
	if p.eatWord("budget") {
		bs := p.parseBudgetInline()
		budget = &bs
		endSp = spanJoin(endSp, p.peekAt(-1).Span)
	}
	return &SpawnExpr{
		exprBase: exprBase{spanJoin(start, endSp)},
		Actor:    actorTok.Lexeme,
		Init:     initExpr,
		Budget:   budget,
	}
}

func (p *parser) parseSelectExpr() Expr {
	start := p.next().Span // KwSelect
	p.skipNewlines()
	var arms []SelectArmExpr
	var elseExpr Expr
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		if p.peek().Kind == KwElse {
			p.next()
			p.expect(TokArrow, "'->'")
			elseExpr = p.parseExpr()
			p.skipNewlines()
			continue
		}
		aStart := p.peek().Span
		p.eatWord("arm")
		aName, _ := p.expectFieldIdent("select arm name")
		p.eatWord("from")
		src := p.parseUnary()
		var bindVar string
		if p.peek().Kind == KwAs {
			p.next()
			bv, _ := p.expectFieldIdent("select bind variable")
			bindVar = bv.Lexeme
		}
		var guard Expr
		if p.peek().Kind == KwWhen {
			p.next()
			guard = p.parseExpr()
		}
		p.expect(TokArrow, "'->'")
		body := p.parseExpr()
		arms = append(arms, SelectArmExpr{
			Name: aName.Lexeme, Source: src, BindVar: bindVar, Guard: guard, Body: body,
			Span: spanJoin(aStart, body.ExprSpan()),
		})
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing select")
	return &SelectExpr{exprBase: exprBase{spanJoin(start, endTok.Span)}, Arms: arms, Else: elseExpr}
}

func (p *parser) parseConcurrentExpr() Expr {
	kw := p.next() // KwRace, KwJoin, KwQuorum
	kind := ir.ExprRace
	var quorum uint64
	switch kw.Kind {
	case KwJoin:
		kind = ir.ExprJoin
	case KwQuorum:
		kind = ir.ExprQuorum
		quorum, _, _ = p.parseUint64("quorum K")
	}
	p.skipNewlines()
	var branches []BranchExpr
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		bStart := p.peek().Span
		p.eatWord("branch")
		bName, _ := p.expectFieldIdent("branch name")
		p.expect(TokArrow, "'->'")
		e := p.parseExpr()
		branches = append(branches, BranchExpr{Name: bName.Lexeme, Expr: e, Span: spanJoin(bStart, e.ExprSpan())})
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing "+kw.Lexeme)
	return &ConcurrentExpr{
		exprBase: exprBase{spanJoin(kw.Span, endTok.Span)},
		Kind:     kind,
		Quorum:   quorum,
		Branches: branches,
	}
}

func (p *parser) parseDeadlineExpr() Expr {
	start := p.next().Span // KwDeadline
	dur := p.parseExpr()
	p.expect(KwDo, "'do'")
	p.skipNewlines()
	body := p.parseBlockUntil(KwElse, KwEnd)
	var elseBlk *BlockExpr
	if p.peek().Kind == KwElse {
		p.next()
		p.skipNewlines()
		elseBlk = p.parseBlockUntil(KwEnd)
	}
	endTok, _ := p.expect(KwEnd, "'end' closing deadline")
	return &DeadlineExpr{exprBase: exprBase{spanJoin(start, endTok.Span)}, Duration: dur, Body: body, Else: elseBlk}
}

func (p *parser) parseRetryExpr() Expr {
	start := p.next().Span // KwRetry
	pol := p.parseRetryInline()
	p.expect(KwDo, "'do'")
	p.skipNewlines()
	body := p.parseBlockUntil(KwEnd)
	endTok, _ := p.expect(KwEnd, "'end' closing retry")
	return &RetryExpr{exprBase: exprBase{spanJoin(start, endTok.Span)}, Policy: pol, Body: body}
}

func (p *parser) parseCompensateExpr() Expr {
	start := p.next().Span // KwCompensate
	cTok, _ := p.expectIdent("compensator name")
	var cArg Expr
	if p.peek().Kind == TokLParen {
		p.next()
		if p.peek().Kind != TokRParen {
			cArg = p.parseExpr()
		}
		p.expect(TokRParen, "')'")
	}
	p.expect(KwDo, "'do'")
	p.skipNewlines()
	body := p.parseBlockUntil(KwEnd)
	endTok, _ := p.expect(KwEnd, "'end' closing compensate")
	return &CompensateExpr{
		exprBase:    exprBase{spanJoin(start, endTok.Span)},
		Compensator: cTok.Lexeme,
		CompArg:     cArg,
		Body:        body,
	}
}
