package frontend

import "github.com/WillBeebe/fari/wire/fari5app/ir"

// expectGt consumes '>' or splits a '>>' (TokShr) token in-place for nested generic types.
func (p *parser) expectGt() Token {
	t := p.peek()
	if t.Kind == TokGt {
		return p.next()
	}
	if t.Kind == TokShr {
		first := Token{
			Kind:   TokGt,
			Lexeme: ">",
			Span:   p.sf.SpanOf(t.Span.Start.Offset, t.Span.Start.Offset+1),
		}
		second := Token{
			Kind:   TokGt,
			Lexeme: ">",
			Span:   p.sf.SpanOf(t.Span.Start.Offset+1, t.Span.End.Offset),
		}
		if p.specDepth > 0 {
			p.tokUndo = append(p.tokUndo, tokUndo{idx: p.pos, tok: t})
		}
		p.toks[p.pos] = second
		return first
	}
	p.errorAt(t.Span, "expected '>', got %s", t)
	return t
}

func (p *parser) parseType() *TypeExpr {
	if !p.enterDepth(p.peek().Span, "type") {
		return &TypeExpr{Name: "Unit", Span: p.peek().Span}
	}
	defer p.leaveDepth()
	start := p.peek().Span
	var use ir.UseDiscipline
	if p.eatWord("linear") {
		use = ir.UseLinear
	} else if p.eatWord("affine") {
		use = ir.UseAffine
	}

	// Tuple type: (T1, T2, ...) or Unit `()`
	if p.peek().Kind == TokLParen {
		p.next()
		if p.peek().Kind == TokRParen {
			rp := p.next()
			return &TypeExpr{Name: "Unit", Use: use, Span: spanJoin(start, rp.Span)}
		}
		var elems []*TypeExpr
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			elems = append(elems, p.parseType())
			if p.peek().Kind == TokComma {
				p.next()
				continue
			}
			break
		}
		rp, _ := p.expect(TokRParen, "')'")
		if len(elems) == 1 {
			elems[0].Span = spanJoin(start, rp.Span)
			if use != "" {
				elems[0].Use = use
			}
			return elems[0]
		}
		return &TypeExpr{IsTuple: true, TupleElems: elems, Use: use, Span: spanJoin(start, rp.Span)}
	}

	// Closure type: Fn(T1, T2) -> Ret [! {eff1}] or Once(T1) -> Ret [! {eff1}]
	if (p.isWord("Fn") || p.isWord("Once")) && p.peekAt(1).Kind == TokLParen {
		kw := p.next()
		once := kw.Lexeme == "Once"
		p.next() // (
		var params []*TypeExpr
		for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
			params = append(params, p.parseType())
			if p.peek().Kind == TokComma {
				p.next()
				continue
			}
			break
		}
		p.expect(TokRParen, "')'")
		p.expect(TokArrow, "'->'")
		ret := p.parseType()
		effs, _ := p.parseEffectRowOpt()
		endSp := kw.Span
		if ret != nil {
			endSp = ret.Span
		}
		return &TypeExpr{
			Name:      kw.Lexeme,
			IsClosure: true,
			Once:      once,
			Params:    params,
			Return:    ret,
			Effects:   effs,
			Use:       use,
			Span:      spanJoin(start, endSp),
		}
	}

	nameTok, ok := p.expectIdent("type name")
	if !ok {
		return &TypeExpr{Name: "Unit", Span: start}
	}
	te := &TypeExpr{Name: nameTok.Lexeme, Use: use, Span: spanJoin(start, nameTok.Span)}
	if p.peek().Kind != TokLt {
		return te
	}
	p.next() // <

	switch te.Name {
	case "Utf8", "Bytes":
		n1, _, _ := p.parseUint64(te.Name + " bound")
		te.Nums = append(te.Nums, n1)
		if p.peek().Kind == TokComma {
			p.next()
			n2, _, _ := p.parseUint64(te.Name + " max bound")
			te.Nums = append(te.Nums, n2)
		}
	case "Fixed":
		sc, _, _ := p.parseUint64("Fixed scale")
		te.Nums = append(te.Nums, sc)
		if p.peek().Kind == TokComma {
			p.next()
			pr, _, _ := p.parseUint64("Fixed precision")
			te.Nums = append(te.Nums, pr)
			if p.peek().Kind == TokComma {
				p.next()
				rm, _ := p.expectFieldIdent("Fixed rounding mode")
				te.Labels = append(te.Labels, rm.Lexeme)
			}
		}
	case "Float64":
		nanTok, _ := p.expectFieldIdent("Float64 NaN policy")
		te.Labels = append(te.Labels, nanTok.Lexeme)
		if p.peek().Kind == TokComma {
			p.next()
			infTok, _ := p.expectFieldIdent("Float64 Inf policy")
			te.Labels = append(te.Labels, infTok.Lexeme)
			if p.peek().Kind == TokComma {
				p.next()
				rmTok, _ := p.expectFieldIdent("Float64 rounding mode")
				te.Labels = append(te.Labels, rmTok.Lexeme)
			}
		}
	case "Timestamp", "Duration", "HostHandle", "Million8":
		lbl, _ := p.expectFieldIdent(te.Name + " parameter")
		te.Labels = append(te.Labels, lbl.Lexeme)
	case "Seq":
		te.Args = append(te.Args, p.parseType())
		p.expect(TokComma, "','")
		n1, _, _ := p.parseUint64("Seq bound")
		te.Nums = append(te.Nums, n1)
		if p.peek().Kind == TokComma {
			p.next()
			n2, _, _ := p.parseUint64("Seq max bound")
			te.Nums = append(te.Nums, n2)
		}
	case "Map":
		te.Args = append(te.Args, p.parseType())
		p.expect(TokComma, "','")
		te.Args = append(te.Args, p.parseType())
		p.expect(TokComma, "','")
		mx, _, _ := p.parseUint64("Map max capacity")
		te.Nums = append(te.Nums, mx)
	case "Set", "Queue", "Channel":
		te.Args = append(te.Args, p.parseType())
		p.expect(TokComma, "','")
		mx, _, _ := p.parseUint64(te.Name + " max capacity")
		te.Nums = append(te.Nums, mx)
	case "PQueue":
		// PQueue<Elem, Prio, asc|desc, Max> or PQueue<Elem, asc|desc, Max>
		te.Args = append(te.Args, p.parseType())
		p.expect(TokComma, "','")
		if p.isWord("asc") || p.isWord("desc") {
			ord := p.next()
			te.Labels = append(te.Labels, ord.Lexeme)
			p.expect(TokComma, "','")
			mx, _, _ := p.parseUint64("PQueue max capacity")
			te.Nums = append(te.Nums, mx)
		} else {
			te.Args = append(te.Args, p.parseType())
			p.expect(TokComma, "','")
			if p.isWord("asc") || p.isWord("desc") {
				ord := p.next()
				te.Labels = append(te.Labels, ord.Lexeme)
				p.expect(TokComma, "','")
			}
			mx, _, _ := p.parseUint64("PQueue max capacity")
			te.Nums = append(te.Nums, mx)
		}
	case "Arena":
		// Arena<name, Elem, Max> or Arena<Elem, Max>
		first := p.parseType()
		p.expect(TokComma, "','")
		if p.peek().Kind == TokInt {
			mx, _, _ := p.parseUint64("Arena max capacity")
			te.Args = append(te.Args, first)
			te.Nums = append(te.Nums, mx)
		} else {
			te.Labels = append(te.Labels, first.Name)
			te.Args = append(te.Args, p.parseType())
			p.expect(TokComma, "','")
			mx, _, _ := p.parseUint64("Arena max capacity")
			te.Nums = append(te.Nums, mx)
		}
	case "Ref":
		// Ref<arenaName, Elem> or Ref<arenaName>
		first, _ := p.expectIdent("Ref arena or element name")
		te.Labels = append(te.Labels, first.Lexeme)
		if p.peek().Kind == TokComma {
			p.next()
			te.Args = append(te.Args, p.parseType())
		}
	case "JsonValue":
		d, _, _ := p.parseUint64("JsonValue max depth")
		p.expect(TokComma, "','")
		n, _, _ := p.parseUint64("JsonValue max nodes")
		te.Nums = append(te.Nums, d, n)
	case "Ticket", "Continuation":
		lbl, _ := p.expectFieldIdent(te.Name + " name")
		te.Labels = append(te.Labels, lbl.Lexeme)
		p.expect(TokComma, "','")
		te.Args = append(te.Args, p.parseType())
	case "ActorRef":
		// ActorRef<actorName, Msg, Reply> or ActorRef<Msg, Reply>
		t1 := p.parseType()
		p.expect(TokComma, "','")
		t2 := p.parseType()
		if p.peek().Kind == TokComma {
			p.next()
			t3 := p.parseType()
			te.Labels = append(te.Labels, t1.Name)
			te.Args = append(te.Args, t2, t3)
		} else {
			te.Args = append(te.Args, t1, t2)
		}
	default:
		// Option<T>, Result<T, E>, JsonPresence<T>, or generic Named<T1, T2>
		for p.peek().Kind != TokGt && p.peek().Kind != TokShr && p.peek().Kind != TokEOF {
			te.Args = append(te.Args, p.parseType())
			if p.peek().Kind == TokComma {
				p.next()
				continue
			}
			break
		}
	}
	gt := p.expectGt()
	te.Span = spanJoin(start, gt.Span)
	return te
}

// --- P4 Application Profile Blocks ---

func (p *parser) parseServiceDecl(start ir.Span) ServiceDecl {
	p.next() // KwService
	nameTok, _ := p.expectIdent("service name")
	sd := ServiceDecl{Name: nameTok.Lexeme, Version: "v1", Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "version":
			sd.Version, _, _ = p.parseString("service version")
		case "store":
			if w, ok := p.expectIdent("store ref"); ok {
				sd.StoreRef = w.Lexeme
			}
		case "limits", "budget":
			sd.Limits = p.parseBudgetInline()
		case "route":
			rName, _ := p.expectFieldIdent("route name")
			method, _ := p.expectFieldIdent("HTTP/RPC method")
			path, _, _ := p.parseString("route path")
			rd := RouteDecl{Name: rName.Lexeme, Method: method.Lexeme, Path: path, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if effs, ok := p.parseEffectRowOpt(); ok {
					rd.Effects = append(rd.Effects, effs...)
				} else if p.eatWord("input") {
					rd.InputType = p.parseType()
				} else if p.eatWord("output") {
					rd.OutputType = p.parseType()
				} else if p.eatWord("error") {
					rd.ErrorType = p.parseType()
				} else if p.eatWord("handler") {
					if fn, ok := p.expectIdent("handler function"); ok {
						rd.HandlerFn = fn.Lexeme
					}
				} else if p.eatWord("auth") {
					rd.AuthRequirement, _, _ = p.parseString("auth requirement")
				} else if p.eatWord("idempotency_key") {
					rd.IdempotencyKeyExpr, _, _ = p.parseString("idempotency key")
				} else {
					break
				}
			}
			rd.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			sd.Routes = append(sd.Routes, rd)
		default:
			p.errorAt(tok.Span, "unknown service clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing service "+sd.Name)
	sd.Span = spanJoin(start, endTok.Span)
	return sd
}

func (p *parser) parseWorkflowDecl(start ir.Span) WorkflowDecl {
	p.next() // KwWorkflow
	nameTok, _ := p.expectIdent("workflow name")
	wf := WorkflowDecl{Name: nameTok.Lexeme, CompensationOrder: "reverse_sequential", Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "input":
			wf.InputType = p.parseType()
		case "state":
			wf.StateType = p.parseType()
		case "output":
			wf.OutputType = p.parseType()
		case "checkpoint":
			wf.Checkpoint = p.parseCheckpointClause(tok.Span)
		case "compensation_order":
			if w, ok := p.expectFieldIdent("compensation_order"); ok {
				wf.CompensationOrder = w.Lexeme
			}
		case "step":
			sName, _ := p.expectFieldIdent("workflow step name")
			st := WorkflowStepDecl{Name: sName.Lexeme, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("fn") {
					if fn, ok := p.expectIdent("step function"); ok {
						st.Fn = fn.Lexeme
					}
				} else if p.eatWord("compensator") {
					if c, ok := p.expectIdent("compensator"); ok {
						st.Compensator = c.Lexeme
					}
				} else if p.eatWord("retry") {
					st.Retry = p.parseRetryInline()
				} else if p.eatWord("timeout") {
					st.TimeoutMS, _, _ = p.parseDurationMS("timeout")
				} else {
					break
				}
			}
			st.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			wf.Steps = append(wf.Steps, st)
		default:
			p.errorAt(tok.Span, "unknown workflow clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing workflow "+wf.Name)
	wf.Span = spanJoin(start, endTok.Span)
	return wf
}

func (p *parser) parseIdentList() []string {
	var out []string
	for {
		w, ok := p.expectFieldIdent("identifier")
		if !ok {
			break
		}
		out = append(out, w.Lexeme)
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	return out
}

func (p *parser) parseStoreDecl(start ir.Span) StoreDecl {
	p.next() // KwStore
	nameTok, _ := p.expectIdent("store name")
	st := StoreDecl{Name: nameTok.Lexeme, Kind: ir.StoreKV, Version: "v1", Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "kind":
			if w, ok := p.expectFieldIdent("store kind"); ok {
				st.Kind = ir.StoreKind(w.Lexeme)
			}
		case "version":
			st.Version, _, _ = p.parseString("store version")
		case "entity":
			eName, _ := p.expectFieldIdent("entity name")
			ent := EntityDecl{Name: eName.Lexeme, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("key") {
					ent.KeyType = p.parseType()
				} else if p.eatWord("value") {
					ent.ValueType = p.parseType()
				} else if p.eatWord("max_records") {
					ent.MaxRecords, _, _ = p.parseUint64("max_records")
				} else if p.eatWord("index") {
					if idx, ok := p.expectFieldIdent("index name"); ok {
						ent.Indexes = append(ent.Indexes, idx.Lexeme)
					}
				} else if p.eatWord("unique") {
					if u, ok := p.expectFieldIdent("unique constraint"); ok {
						ent.UniqueConstraints = append(ent.UniqueConstraints, u.Lexeme)
					}
				} else {
					break
				}
			}
			ent.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			st.Entities = append(st.Entities, ent)
		case "transaction":
			tName, _ := p.expectFieldIdent("transaction name")
			tx := ir.TxPlanSpec{Name: tName.Lexeme, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("reads") {
					tx.Reads = append(tx.Reads, p.parseIdentList()...)
				} else if p.eatWord("writes") {
					tx.Writes = append(tx.Writes, p.parseIdentList()...)
				} else if p.eatWord("conflict_key") {
					tx.ConflictKey, _, _ = p.parseString("conflict_key")
				} else if p.eatWord("max_ops") {
					tx.MaxOps, _, _ = p.parseUint64("max_ops")
				} else {
					break
				}
			}
			tx.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			st.Transactions = append(st.Transactions, tx)
		case "migration":
			mID, _ := p.expectFieldIdent("migration ID")
			mig := ir.MigrationSpec{ID: mID.Lexeme, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("from") {
					mig.FromVersion, _, _ = p.parseString("from version")
				} else if p.eatWord("to") {
					mig.ToVersion, _, _ = p.parseString("to version")
				} else if p.eatWord("host_approval") {
					mig.RequiresHostApproval, _, _ = p.parseBool("host_approval")
				} else if p.eatWord("reversible") {
					mig.Reversible, _, _ = p.parseBool("reversible")
				} else if p.eatWord("step") {
					if s, _, ok := p.parseString("migration step"); ok {
						mig.Steps = append(mig.Steps, s)
					}
				} else {
					break
				}
			}
			mig.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			st.Migrations = append(st.Migrations, mig)
		default:
			p.errorAt(tok.Span, "unknown store clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing store "+st.Name)
	st.Span = spanJoin(start, endTok.Span)
	return st
}

func (p *parser) parseProtocolDecl(start ir.Span) ProtocolDecl {
	p.next() // KwProtocol
	nameTok, _ := p.expectIdent("protocol name")
	pr := ProtocolDecl{Name: nameTok.Lexeme, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "roles":
			pr.Roles = p.parseIdentList()
		case "initial":
			if w, ok := p.expectFieldIdent("initial state"); ok {
				pr.InitialState = w.Lexeme
			}
		case "terminals":
			pr.Terminals = p.parseIdentList()
		case "transition":
			from, _ := p.expectFieldIdent("from state")
			p.expect(TokArrow, "'->'")
			to, _ := p.expectFieldIdent("to state")
			sender, _ := p.expectFieldIdent("sender role")
			p.eatWord("to")
			recv, _ := p.expectFieldIdent("receiver role")
			msg, _ := p.expectFieldIdent("message name")
			tr := ProtocolTransitionDecl{
				From: from.Lexeme, To: to.Lexeme, Sender: sender.Lexeme,
				Receiver: recv.Lexeme, MessageName: msg.Lexeme, Span: tok.Span,
			}
			if p.peek().Kind == TokColon {
				p.next()
				tr.PayloadType = p.parseType()
			}
			if p.eatWord("deadline") {
				tr.DeadlineMS, _, _ = p.parseDurationMS("transition deadline")
			}
			tr.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			pr.Transitions = append(pr.Transitions, tr)
		default:
			p.errorAt(tok.Span, "unknown protocol clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing protocol "+pr.Name)
	pr.Span = spanJoin(start, endTok.Span)
	return pr
}

func (p *parser) parseCLIDecl(start ir.Span) CLIDecl {
	p.next() // KwCLI
	nameTok, _ := p.expectIdent("cli name")
	cl := CLIDecl{Name: nameTok.Lexeme, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "summary":
			cl.Summary, _, _ = p.parseString("cli summary")
		case "command":
			cName, _ := p.expectFieldIdent("command name")
			cmd := CLICommandDecl{Name: cName.Lexeme, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("description") {
					cmd.Description, _, _ = p.parseString("command description")
				} else if p.eatWord("handler") {
					if fn, ok := p.expectIdent("handler fn"); ok {
						cmd.HandlerFn = fn.Lexeme
					}
				} else if p.eatWord("route") {
					if r, ok := p.expectFieldIdent("route ref"); ok {
						cmd.RouteRef = r.Lexeme
					}
				} else if p.eatWord("arg") {
					an, _ := p.expectFieldIdent("arg name")
					p.expect(TokColon, "':'")
					at := p.parseType()
					arg := CLIArgDecl{Name: an.Lexeme, Type: at, Span: an.Span}
					if p.eatWord("required") {
						arg.Required = true
					}
					cmd.Args = append(cmd.Args, arg)
				} else if p.eatWord("flag") {
					fn, _ := p.expectFieldIdent("flag name")
					p.expect(TokColon, "':'")
					ft := p.parseType()
					fl := CLIFlagDecl{Name: fn.Lexeme, Type: ft, Span: fn.Span}
					if p.eatWord("short") {
						fl.Short, _, _ = p.parseString("flag short")
					}
					if p.eatWord("default") {
						fl.Default, _, _ = p.parseString("flag default")
					}
					cmd.Flags = append(cmd.Flags, fl)
				} else {
					break
				}
			}
			cmd.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			cl.Commands = append(cl.Commands, cmd)
		default:
			p.errorAt(tok.Span, "unknown cli clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing cli "+cl.Name)
	cl.Span = spanJoin(start, endTok.Span)
	return cl
}

func (p *parser) parseClientDecl(start ir.Span) ClientDecl {
	p.next() // KwClient
	nameTok, _ := p.expectIdent("client name")
	cl := ClientDecl{Name: nameTok.Lexeme, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "service":
			if s, ok := p.expectIdent("target service"); ok {
				cl.TargetService = s.Lexeme
			}
		case "auth":
			cl.AuthScheme, _, _ = p.parseString("auth scheme")
		case "endpoint":
			eName, _ := p.expectFieldIdent("endpoint name")
			ep := ClientEndpointDecl{Name: eName.Lexeme, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("route") {
					if r, ok := p.expectFieldIdent("route ref"); ok {
						ep.RouteRef = r.Lexeme
					}
				} else if p.eatWord("input") {
					ep.InputType = p.parseType()
				} else if p.eatWord("output") {
					ep.OutputType = p.parseType()
				} else if p.eatWord("error") {
					ep.ErrorType = p.parseType()
				} else if p.eatWord("retry") {
					ep.Retry = p.parseRetryInline()
				} else if p.eatWord("timeout") {
					ep.TimeoutMS, _, _ = p.parseDurationMS("timeout")
				} else {
					break
				}
			}
			ep.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			cl.Endpoints = append(cl.Endpoints, ep)
		default:
			p.errorAt(tok.Span, "unknown client clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing client "+cl.Name)
	cl.Span = spanJoin(start, endTok.Span)
	return cl
}

// --- P5 UI Blocks ---

func (p *parser) parseUIDecl(start ir.Span) UIDecl {
	p.next() // KwUI
	nameTok, _ := p.expectIdent("ui name")
	u := UIDecl{
		Name:          nameTok.Lexeme,
		EscapeHTML:    true,
		KeyboardNav:   true,
		ReducedMotion: true,
		Span:          start,
	}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "interactive":
			u.Interactive, _, _ = p.parseBool("interactive")
		case "root":
			if w, ok := p.expectIdent("root component"); ok {
				u.RootComponent = w.Lexeme
			}
		case "escape_html":
			u.EscapeHTML, _, _ = p.parseBool("escape_html")
		case "keyboard_nav":
			u.KeyboardNav, _, _ = p.parseBool("keyboard_nav")
		case "reduced_motion":
			u.ReducedMotion, _, _ = p.parseBool("reduced_motion")
		case "route":
			path, _, _ := p.parseString("ui route path")
			p.eatWord("component")
			comp, _ := p.expectIdent("route component")
			r := ir.UIRouteSpec{Path: path, Component: comp.Lexeme, Span: tok.Span}
			if p.eatWord("title") {
				r.Title, _, _ = p.parseString("route title")
			}
			u.Routes = append(u.Routes, r)
		case "stream":
			sName, _ := p.expectFieldIdent("stream name")
			tr, _ := p.expectFieldIdent("stream transport")
			ch, _, _ := p.parseString("stream channel")
			st := UIStreamDecl{Name: sName.Lexeme, Transport: ir.StreamTransport(tr.Lexeme), Channel: ch, SequenceOrdered: true, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("event") {
					st.EventType = p.parseType()
				} else if p.eatWord("queue_limit") {
					st.QueueLimit, _, _ = p.parseUint64("queue_limit")
				} else if p.eatWord("ordered") {
					st.SequenceOrdered, _, _ = p.parseBool("ordered")
				} else if p.eatWord("reconnect") {
					st.ReconnectMS, _, _ = p.parseDurationMS("reconnect")
				} else {
					break
				}
			}
			st.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			u.Streams = append(u.Streams, st)
		case "style":
			u.Styles = append(u.Styles, p.parseStyleSheetDecl(tok.Span))
		case "component":
			u.Components = append(u.Components, p.parseUIComponentDecl(tok.Span))
		default:
			p.errorAt(tok.Span, "unknown ui clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing ui "+u.Name)
	u.Span = spanJoin(start, endTok.Span)
	return u
}

func (p *parser) parseStyleSheetDecl(start ir.Span) ir.StyleSheetSpec {
	nameTok, _ := p.expectFieldIdent("stylesheet name")
	ss := ir.StyleSheetSpec{Name: nameTok.Lexeme, Scope: nameTok.Lexeme, ReducedMotionSupport: true, Span: start}
	for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
		if p.eatWord("scope") {
			ss.Scope, _, _ = p.parseString("style scope")
		} else if p.eatWord("reduced_motion") {
			ss.ReducedMotionSupport, _, _ = p.parseBool("reduced_motion")
		} else {
			break
		}
	}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "token":
			k, _, _ := p.parseString("token name")
			v, _, _ := p.parseString("token value")
			if ss.Tokens == nil {
				ss.Tokens = map[string]string{}
			}
			ss.Tokens[k] = v
		case "rule":
			sel, _, _ := p.parseString("css selector")
			r := ir.StyleRuleSpec{Selector: sel, Properties: map[string]string{}, Span: tok.Span}
			if p.eatWord("media") {
				r.MediaQuery, _, _ = p.parseString("media query")
			}
			p.expect(TokLBrace, "'{'")
			for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
				p.skipNewlines()
				if p.peek().Kind == TokRBrace {
					break
				}
				pk, _, _ := p.parseString("css property")
				p.expect(TokColon, "':'")
				pv, _, _ := p.parseString("css value")
				r.Properties[pk] = pv
				if p.peek().Kind == TokComma || p.peek().Kind == TokSemi {
					p.next()
				}
			}
			rb, _ := p.expect(TokRBrace, "'}'")
			r.Span = spanJoin(tok.Span, rb.Span)
			ss.Rules = append(ss.Rules, r)
		default:
			p.errorAt(tok.Span, "unknown style clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing style "+ss.Name)
	ss.Span = spanJoin(start, endTok.Span)
	return ss
}

func (p *parser) parseUIComponentDecl(start ir.Span) UIComponentDecl {
	nameTok, _ := p.expectIdent("component name")
	c := UIComponentDecl{Name: nameTok.Lexeme, KeyedPatching: true, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "state":
			c.StateType = p.parseType()
		case "init":
			c.InitExpr = p.parseExpr()
		case "event":
			c.EventType = p.parseType()
		case "keyed_patching":
			c.KeyedPatching, _, _ = p.parseBool("keyed_patching")
		case "prop":
			pn, _ := p.expectFieldIdent("prop name")
			p.expect(TokColon, "':'")
			pt := p.parseType()
			c.Props = append(c.Props, FieldSpec{Name: pn.Lexeme, Type: pt, Span: pn.Span})
		case "derived":
			dn, _ := p.expectFieldIdent("derived name")
			p.expect(TokColon, "':'")
			dt := p.parseType()
			p.expect(TokAssign, "'='")
			de := p.parseExpr()
			c.Derived = append(c.Derived, DerivedDecl{Name: dn.Lexeme, ResultType: dt, Expr: de, Span: tok.Span})
		case "on":
			evName, _ := p.expectFieldIdent("ui event name")
			h := UIHandlerDecl{EventName: evName.Lexeme, Span: tok.Span}
			if p.peek().Kind == TokLParen {
				p.next()
				if p.peek().Kind != TokRParen {
					pn, _ := p.expectFieldIdent("handler param")
					h.ParamName = pn.Lexeme
					p.expect(TokColon, "':'")
					h.ParamType = p.parseType()
				}
				p.expect(TokRParen, "')'")
			}
			if effs, ok := p.parseEffectRowOpt(); ok {
				h.Effects = effs
			}
			p.skipNewlines()
			h.Body = p.parseBlockUntil(KwEnd)
			hend, _ := p.expect(KwEnd, "'end' closing ui handler "+h.EventName)
			h.Span = spanJoin(tok.Span, hend.Span)
			c.Handlers = append(c.Handlers, h)
		case "view":
			p.skipNewlines()
			c.View = p.parseVNode()
		default:
			p.errorAt(tok.Span, "unknown ui component clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing component "+c.Name)
	c.Span = spanJoin(start, endTok.Span)
	return c
}

func (p *parser) parseVNode() *VNodeDecl {
	if !p.enterDepth(p.peek().Span, "UI node") {
		return &VNodeDecl{Kind: ir.VNodeText, Span: p.peek().Span}
	}
	defer p.leaveDepth()
	tok := p.next()
	vn := &VNodeDecl{Span: tok.Span}
	switch tok.Lexeme {
	case "text":
		vn.Kind = ir.VNodeText
		vn.Text, _, _ = p.parseString("text content")
	case "bound_text":
		vn.Kind = ir.VNodeBoundText
		vn.Expr = p.parseExpr()
	case "element":
		vn.Kind = ir.VNodeElement
		vn.Tag, _, _ = p.parseString("element tag")
		for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
			if p.eatWord("class") {
				if s, _, ok := p.parseString("class"); ok {
					vn.Classes = append(vn.Classes, s)
				}
			} else if p.eatWord("on") {
				ev, _ := p.expectFieldIdent("event")
				p.expect(TokArrow, "'->'")
				h, _ := p.expectFieldIdent("handler")
				if vn.Events == nil {
					vn.Events = map[string]string{}
				}
				vn.Events[ev.Lexeme] = h.Lexeme
			} else if p.eatWord("aria") {
				ak, _, _ := p.parseString("aria key")
				av, _, _ := p.parseString("aria val")
				if vn.AriaAttrs == nil {
					vn.AriaAttrs = map[string]string{}
				}
				vn.AriaAttrs[ak] = av
			} else {
				break
			}
		}
		if p.eatWord("do") {
			p.skipNewlines()
			for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
				p.skipNewlines()
				if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
					break
				}
				vn.Children = append(vn.Children, p.parseVNode())
				p.skipNewlines()
			}
			endTok, _ := p.expect(KwEnd, "'end' closing element")
			vn.Span = spanJoin(tok.Span, endTok.Span)
		}
	case "if":
		vn.Kind = ir.VNodeIf
		vn.Cond = p.parseExpr()
		p.expect(KwThen, "'then'")
		p.skipNewlines()
		for p.peek().Kind != KwElse && p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
			p.skipNewlines()
			if p.peek().Kind == KwElse || p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
				break
			}
			vn.Children = append(vn.Children, p.parseVNode())
			p.skipNewlines()
		}
		if p.peek().Kind == KwElse {
			p.next()
			p.skipNewlines()
			for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
				p.skipNewlines()
				if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
					break
				}
				vn.Else = append(vn.Else, p.parseVNode())
				p.skipNewlines()
			}
		}
		endTok, _ := p.expect(KwEnd, "'end' closing ui if")
		vn.Span = spanJoin(tok.Span, endTok.Span)
	case "virtual_list":
		vn.Kind = ir.VNodeVirtualList
		vl := &VirtualListDecl{Span: tok.Span}
		for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
			if p.eatWord("item") {
				if iv, ok := p.expectFieldIdent("item_var"); ok {
					vl.ItemVar = iv.Lexeme
				}
			} else if p.eatWord("item_height") {
				if h, _, ok := p.parseUint32("item_height"); ok {
					vl.ItemHeightPX = h
				}
			} else if p.eatWord("viewport") {
				if v, _, ok := p.parseUint32("viewport"); ok {
					vl.ViewportItems = v
				}
			} else if p.eatWord("overscan") {
				if o, _, ok := p.parseUint32("overscan"); ok {
					vl.Overscan = o
				}
			} else if p.eatWord("max_items") {
				vl.MaxItems, _, _ = p.parseUint64("max_items")
			} else {
				break
			}
		}
		p.skipNewlines()
		if p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
			vl.Template = p.parseVNode()
		}
		p.skipNewlines()
		endTok, _ := p.expect(KwEnd, "'end' closing virtual_list")
		vl.Span = spanJoin(tok.Span, endTok.Span)
		vn.VirtualList = vl
		vn.Span = vl.Span
	case "table":
		vn.Kind = ir.VNodeTable
		tb := &TableDecl{Span: tok.Span}
		for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
			if p.eatWord("caption") {
				tb.Caption, _, _ = p.parseString("caption")
			} else if p.eatWord("max_rows") {
				tb.MaxRows, _, _ = p.parseUint64("max_rows")
			} else {
				break
			}
		}
		p.skipNewlines()
		for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
			p.skipNewlines()
			if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
				break
			}
			if p.eatWord("column") {
				k, _ := p.expectFieldIdent("column key")
				h, _, _ := p.parseString("column header")
				tb.Columns = append(tb.Columns, TableColumnDecl{Key: k.Lexeme, Header: h, Scope: "col", Span: k.Span})
			} else {
				break
			}
			p.skipNewlines()
		}
		endTok, _ := p.expect(KwEnd, "'end' closing table")
		tb.Span = spanJoin(tok.Span, endTok.Span)
		vn.Table = tb
		vn.Span = tb.Span
	case "dialog":
		vn.Kind = ir.VNodeDialog
		dg := &DialogDecl{Modal: true, FocusTrap: true, Span: tok.Span}
		for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
			if p.eatWord("title") {
				dg.Title, _, _ = p.parseString("dialog title")
			} else if p.eatWord("open") {
				dg.OpenExpr = p.parseExpr()
			} else if p.eatWord("on_close") {
				if ev, ok := p.expectFieldIdent("on_close event"); ok {
					dg.OnCloseEvent = ev.Lexeme
				}
			} else {
				break
			}
		}
		p.skipNewlines()
		for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
			p.skipNewlines()
			if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
				break
			}
			dg.Children = append(dg.Children, p.parseVNode())
			p.skipNewlines()
		}
		endTok, _ := p.expect(KwEnd, "'end' closing dialog")
		dg.Span = spanJoin(tok.Span, endTok.Span)
		vn.Dialog = dg
		vn.Span = dg.Span
	case "form":
		vn.Kind = ir.VNodeForm
		fm := &FormDecl{Span: tok.Span}
		if p.eatWord("on_submit") {
			if ev, ok := p.expectFieldIdent("on_submit"); ok {
				fm.OnSubmitEvent = ev.Lexeme
			}
		}
		p.skipNewlines()
		for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
			p.skipNewlines()
			if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
				break
			}
			if p.eatWord("field") {
				fn, _ := p.expectFieldIdent("form field name")
				p.expect(TokColon, "':'")
				ft := p.parseType()
				ff := FormFieldDecl{Name: fn.Lexeme, Label: fn.Lexeme, InputType: "text", ValueType: ft, Span: fn.Span}
				if p.eatWord("required") {
					ff.Required = true
				}
				fm.Fields = append(fm.Fields, ff)
			} else {
				break
			}
			p.skipNewlines()
		}
		endTok, _ := p.expect(KwEnd, "'end' closing form")
		fm.Span = spanJoin(tok.Span, endTok.Span)
		vn.Form = fm
		vn.Span = fm.Span
	case "svg":
		vn.Kind = ir.VNodeSVG
		sg := &SVGDecl{Span: tok.Span}
		for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
			if p.eatWord("width") {
				if w, _, ok := p.parseUint32("svg width"); ok {
					sg.Width = w
				}
			} else if p.eatWord("height") {
				if h, _, ok := p.parseUint32("svg height"); ok {
					sg.Height = h
				}
			} else if p.eatWord("max_elements") {
				sg.MaxElements, _, _ = p.parseUint64("max_elements")
			} else if p.eatWord("view_box") {
				sg.ViewBox, _, _ = p.parseString("view_box")
			} else {
				break
			}
		}
		vn.SVG = sg
	case "canvas":
		vn.Kind = ir.VNodeCanvas
		cv := &CanvasDecl{Span: tok.Span}
		for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
			if p.eatWord("width") {
				if w, _, ok := p.parseUint32("canvas width"); ok {
					cv.Width = w
				}
			} else if p.eatWord("height") {
				if h, _, ok := p.parseUint32("canvas height"); ok {
					cv.Height = h
				}
			} else if p.eatWord("max_ops") {
				cv.MaxOps, _, _ = p.parseUint64("max_ops")
			} else {
				break
			}
		}
		vn.Canvas = cv
	case "component":
		vn.Kind = ir.VNodeComponent
		if c, ok := p.expectIdent("component ref"); ok {
			vn.Component = c.Lexeme
		}
	default:
		p.errorAt(tok.Span, "unknown ui view node %q", tok.Lexeme)
		vn.Kind = ir.VNodeText
	}
	return vn
}

// --- P7 Generator, Property & Scenario Blocks ---

func (p *parser) parseGeneratorDecl(start ir.Span) GeneratorDecl {
	p.next() // KwGenerator
	nameTok, _ := p.expectIdent("generator name")
	g := GeneratorDecl{Name: nameTok.Lexeme, Kind: ir.GenIntRange, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "kind":
			if w, ok := p.expectFieldIdent("generator kind"); ok {
				g.Kind = ir.GeneratorKind(w.Lexeme)
			}
		case "output":
			g.OutputType = p.parseType()
		case "min_int":
			g.MinInt, _, _ = p.parseInt64("min_int")
		case "max_int":
			g.MaxInt, _, _ = p.parseInt64("max_int")
		case "min_len":
			g.MinLen, _, _ = p.parseUint64("min_len")
		case "max_len":
			g.MaxLen, _, _ = p.parseUint64("max_len")
		case "elem_gen":
			if w, ok := p.expectIdent("elem_gen"); ok {
				g.ElemGen = w.Lexeme
			}
		case "custom_fn":
			if w, ok := p.expectIdent("custom_fn"); ok {
				g.CustomFn = w.Lexeme
			}
		default:
			p.errorAt(tok.Span, "unknown generator clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing generator "+g.Name)
	g.Span = spanJoin(start, endTok.Span)
	return g
}

func (p *parser) parsePropertyDecl(start ir.Span) PropertyDecl {
	p.next() // KwProperty
	nameTok, _ := p.expectIdent("property name")
	pr := PropertyDecl{Name: nameTok.Lexeme, MaxCases: 100, ShrinkMaxSteps: 50, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "forall":
			qn, _ := p.expectFieldIdent("quantifier name")
			p.expect(TokColon, "':'")
			qt := p.parseType()
			var gen string
			if p.eatWord("from") {
				if g, ok := p.expectIdent("generator name"); ok {
					gen = g.Lexeme
				}
			}
			pr.Quantifiers = append(pr.Quantifiers, QuantifierDecl{Name: qn.Lexeme, Type: qt, Generator: gen, Span: tok.Span})
		case "precondition":
			pr.Precondition = p.parseExpr()
		case "invariant":
			pr.Invariant = p.parseExpr()
		case "max_cases":
			if iv, _, ok := p.parseBoundedInt("max_cases"); ok {
				pr.MaxCases = iv
			}
		case "shrink_max_steps":
			if iv, _, ok := p.parseBoundedInt("shrink_max_steps"); ok {
				pr.ShrinkMaxSteps = iv
			}
		case "virtual_clock":
			pr.VirtualClock, _, _ = p.parseBool("virtual_clock")
		case "differential":
			pr.Differential, _, _ = p.parseBool("differential")
		default:
			p.errorAt(tok.Span, "unknown property clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing property "+pr.Name)
	pr.Span = spanJoin(start, endTok.Span)
	return pr
}

func (p *parser) parseScenarioDecl(start ir.Span) ScenarioDecl {
	p.next() // KwScenario
	nameTok, _ := p.expectIdent("scenario name")
	sc := ScenarioDecl{Name: nameTok.Lexeme, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "entry":
			if w, ok := p.expectIdent("entry function"); ok {
				sc.EntryFn = w.Lexeme
			}
		case "seed":
			sc.Seed, _, _ = p.parseUint64("seed")
		case "virtual_clock_init":
			sc.VirtualClockInit, _, _ = p.parseInt64("virtual_clock_init")
		case "differential":
			sc.Differential, _, _ = p.parseBool("differential")
		case "event":
			p.eatWord("at")
			atMS, _, _ := p.parseDurationMS("event time")
			kTok, _ := p.expectFieldIdent("event kind")
			var payload Expr
			if p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				payload = p.parseExpr()
			}
			sc.Events = append(sc.Events, ScenarioEventDecl{AtMS: atMS, Kind: kTok.Lexeme, Payload: payload, Span: tok.Span})
		case "fault":
			p.eatWord("at")
			step, _, _ := p.parseBoundedInt("fault step")
			fk, _ := p.expectFieldIdent("fault kind")
			fi := ir.FaultInjectionSpec{AtStep: step, Kind: ir.FaultKind(fk.Lexeme), Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("ticket") {
					fi.TargetTicket, _, _ = p.parseString("target ticket")
				} else if p.eatWord("delay") {
					fi.DelayMS, _, _ = p.parseDurationMS("fault delay")
				} else {
					break
				}
			}
			sc.Faults = append(sc.Faults, fi)
		case "assert":
			an, _ := p.expectFieldIdent("assertion name")
			ae := p.parseExpr()
			var msg string
			if p.peek().Kind == TokString {
				msg, _, _ = p.parseString("assertion message")
			}
			sc.Assertions = append(sc.Assertions, ScenarioAssertDecl{Name: an.Lexeme, Expr: ae, Message: msg, Span: tok.Span})
		default:
			p.errorAt(tok.Span, "unknown scenario clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing scenario "+sc.Name)
	sc.Span = spanJoin(start, endTok.Span)
	return sc
}
