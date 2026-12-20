package syntax

import (
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax/internal/parsepolicy"
)

// Parse lexes and parses a Fari 4 source file under prof, enforcing UTF-8/no-NUL,
// byte, token, nesting, and declaration caps before/during recursive descent.
func Parse(src []byte, name string, prof spec.Profile) (*spec.File, spec.DiagList) {
	sf := spec.NewSourceFile(name, src)
	tokens, diags := Lex(sf, prof)
	file := &spec.File{
		Source: sf,
		Module: name,
		Tokens: tokens,
	}
	if len(tokens) > 0 {
		last := tokens[len(tokens)-1]
		if last.Kind == spec.TokEOF {
			file.Trailing = last.Leading
		}
	}
	if diags.HasErrors() {
		return file, diags
	}

	maxNesting := prof.MaxParseNesting
	if maxNesting <= 0 {
		maxNesting = spec.DefaultMaxParseNesting
	}
	maxDecls := prof.MaxDecls
	if maxDecls <= 0 {
		maxDecls = spec.DefaultMaxDecls
	}

	p := &parser{
		sf:         sf,
		tokens:     tokens,
		diags:      &diags,
		maxNesting: maxNesting,
		maxDecls:   maxDecls,
	}

	p.skipNewlines()
	// Expect exact `fari 4` header on the first non-empty line.
	if p.cur().Kind == spec.TokFari {
		startTok := p.advance()
		if p.cur().Kind == spec.TokInt && p.cur().Raw == "4" && p.cur().Suffix == "" {
			endTok := p.advance()
			file.Header = startTok.Span.Merge(endTok.Span)
			if p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
				p.errorf(p.cur().Span, "unexpected trailing token %q on 'fari 4' header line", p.cur().Raw)
				p.syncLine()
			}
		} else {
			p.errorf(p.cur().Span, "expected edition number '4' after 'fari', got %q", p.cur().Raw)
			p.syncLine()
		}
	} else {
		p.errorf(p.cur().Span, "expected 'fari 4' header")
	}

	p.skipNewlines()
	for p.cur().Kind != spec.TokEOF {
		if p.limitHit {
			break
		}
		if p.isDeclStart() {
			if len(file.Decls) >= p.maxDecls {
				p.limitf(p.cur().Span, "declaration count exceeds limit %d", p.maxDecls)
				break
			}
			if d := p.parseDecl(); d != nil {
				file.Decls = append(file.Decls, d)
			}
		} else {
			if st := p.parseStmt(); st != nil {
				file.Stmts = append(file.Stmts, st)
			}
		}
		p.skipNewlines()
	}

	return file, diags
}

type parser struct {
	sf         *spec.SourceFile
	tokens     []spec.Token
	pos        int
	diags      *spec.DiagList
	depth      int
	maxNesting int
	maxDecls   int
	limitHit   bool
	openBlocks []spec.TokenKind // currently open `end`-delimited blocks
}

type parserState struct {
	pos      int
	diagLen  int
	depth    int
	blockLen int
}

func (p *parser) save() parserState {
	return parserState{
		pos:      p.pos,
		diagLen:  len(*p.diags),
		depth:    p.depth,
		blockLen: len(p.openBlocks),
	}
}

func (p *parser) restore(st parserState) {
	p.pos = st.pos
	*p.diags = (*p.diags)[:st.diagLen]
	p.depth = st.depth
	p.openBlocks = p.openBlocks[:st.blockLen]
}

func (p *parser) pushBlock(kind spec.TokenKind) {
	p.openBlocks = append(p.openBlocks, kind)
}

func (p *parser) popBlock() {
	if len(p.openBlocks) > 0 {
		p.openBlocks = p.openBlocks[:len(p.openBlocks)-1]
	}
}

func (p *parser) cur() spec.Token {
	if p.pos >= len(p.tokens) {
		return spec.Token{Kind: spec.TokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) peek(offset int) spec.Token {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.tokens) {
		return spec.Token{Kind: spec.TokEOF}
	}
	return p.tokens[idx]
}

func (p *parser) advance() spec.Token {
	tok := p.cur()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *parser) expect(kind spec.TokenKind, what string) (spec.Token, bool) {
	if p.cur().Kind == kind {
		return p.advance(), true
	}
	p.errorf(p.cur().Span, "expected %s, got %q", what, p.cur().Raw)
	return p.cur(), false
}

func (p *parser) skipNewlines() {
	for p.cur().Kind == spec.TokNewline || p.cur().Kind == spec.TokSemi {
		p.advance()
	}
}

func (p *parser) enter() bool {
	if p.limitHit {
		return false
	}
	p.depth++
	if p.depth > p.maxNesting {
		p.limitf(p.cur().Span, "parse nesting depth exceeds limit %d", p.maxNesting)
		return false
	}
	return true
}

func (p *parser) leave() {
	if p.depth > 0 {
		p.depth--
	}
}

func (p *parser) errorf(span spec.Span, format string, args ...any) {
	if p.limitHit {
		return
	}
	p.diags.Add(spec.NewDiag(spec.ErrSyntax, span, format, args...))
}

func (p *parser) limitf(span spec.Span, format string, args ...any) {
	if p.limitHit {
		return
	}
	p.limitHit = true
	p.diags.Add(spec.NewDiag(spec.ErrLimit, span, format, args...))
}

func (p *parser) syncLine() {
	for p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
		p.advance()
	}
}

func isDeclStarter(tok spec.Token) bool {
	// Long identifiers are valid here but outside the keyword alphabet.
	if tok.Kind < spec.TokFari || tok.Kind > spec.TokMove {
		return false
	}
	starts, err := parsepolicy.StartsDeclaration(tok.Raw)
	return err == nil && starts
}

func (p *parser) isDeclStart() bool {
	return isDeclStarter(p.cur())
}

func (p *parser) parseDecl() spec.Decl {
	if !p.enter() {
		return nil
	}
	defer p.leave()

	start := p.cur().Span
	export := false
	if p.cur().Kind == spec.TokExport {
		export = true
		p.advance()
	}

	switch p.cur().Kind {
	case spec.TokImport:
		return p.parseImportDecl()
	case spec.TokType, spec.TokOpaque:
		return p.parseTypeDecl(start, export)
	case spec.TokRecord:
		return p.parseRecordDecl(start, export)
	case spec.TokChoice:
		return p.parseChoiceDecl(start, export)
	case spec.TokProtocol:
		return p.parseProtocolDecl(start, export)
	case spec.TokRefrain, spec.TokDecision:
		return p.parseRefrainDecl(start, export)
	case spec.TokInput:
		return p.parseInputDecl()
	case spec.TokPool:
		return p.parsePoolDecl()
	case spec.TokActor:
		return p.parseActorDecl()
	case spec.TokPhrases:
		return p.parsePhrasesDecl()
	default:
		p.errorf(p.cur().Span, "unexpected token %q in declaration", p.cur().Raw)
		p.syncLine()
		return nil
	}
}

func (p *parser) parseImportDecl() *spec.ImportDecl {
	start := p.advance().Span // import
	pathTok, ok := p.expect(spec.TokString, "import path string")
	if !ok {
		p.syncLine()
		return nil
	}
	d := &spec.ImportDecl{
		Path: unquote(pathTok.Raw),
		Span: start.Merge(pathTok.Span),
	}
	if p.cur().Kind == spec.TokAs {
		p.advance()
		aliasTok := p.advance()
		d.Alias = aliasTok.Raw
		d.Span = d.Span.Merge(aliasTok.Span)
	}
	if p.cur().Kind == spec.TokString {
		hTok := p.advance()
		d.Hash = unquote(hTok.Raw)
		d.Span = d.Span.Merge(hTok.Span)
	}
	return d
}

func (p *parser) parseTypeDecl(start spec.Span, export bool) *spec.TypeDecl {
	opaque := p.cur().Kind == spec.TokOpaque
	p.advance()
	nameTok, ok := p.expect(spec.TokIdentUpper, "uppercase type name")
	if !ok {
		p.syncLine()
		return nil
	}
	params := p.parseOptionalParams()
	if _, ok := p.expect(spec.TokEq, "'='"); !ok {
		p.syncLine()
		return nil
	}
	body := p.parseTypeExpr()
	derives := p.parseOptionalDerives()
	endSpan := nameTok.Span
	if body != nil {
		endSpan = body.TypeSpan()
	}
	return &spec.TypeDecl{
		Export:  export,
		Opaque:  opaque,
		Name:    nameTok.Raw,
		Params:  params,
		Body:    body,
		Derives: derives,
		Span:    start.Merge(endSpan),
	}
}

func (p *parser) parseRecordDecl(start spec.Span, export bool) *spec.RecordDecl {
	p.advance() // record
	nameTok, ok := p.expect(spec.TokIdentUpper, "uppercase record name")
	if !ok {
		p.syncLine()
		return nil
	}
	params := p.parseOptionalParams()
	derives := p.parseOptionalDerives()
	p.skipNewlines()
	p.pushBlock(spec.TokRecord)
	defer p.popBlock()
	var fields []spec.FieldAST
	for p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokEOF && !p.limitHit {
		f, ok := p.parseField()
		if !ok {
			p.syncLine()
		} else {
			fields = append(fields, f)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.RecordDecl{
		Export:  export,
		Name:    nameTok.Raw,
		Params:  params,
		Derives: derives,
		Fields:  fields,
		Span:    start.Merge(endTok.Span),
	}
}

func (p *parser) parseChoiceDecl(start spec.Span, export bool) *spec.ChoiceDecl {
	p.advance() // choice
	nameTok, ok := p.expect(spec.TokIdentUpper, "uppercase choice name")
	if !ok {
		p.syncLine()
		return nil
	}
	params := p.parseOptionalParams()
	derives := p.parseOptionalDerives()
	p.skipNewlines()
	p.pushBlock(spec.TokChoice)
	defer p.popBlock()
	var variants []spec.VariantAST
	for p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokEOF && !p.limitHit {
		v, ok := p.parseVariant()
		if !ok {
			p.syncLine()
		} else {
			variants = append(variants, v)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.ChoiceDecl{
		Export:   export,
		Name:     nameTok.Raw,
		Params:   params,
		Derives:  derives,
		Variants: variants,
		Span:     start.Merge(endTok.Span),
	}
}

func (p *parser) parseVariant() (spec.VariantAST, bool) {
	nameTok, ok := p.expect(spec.TokIdentUpper, "uppercase variant name")
	if !ok {
		return spec.VariantAST{}, false
	}
	v := spec.VariantAST{Name: nameTok.Raw, Span: nameTok.Span}
	if p.cur().Kind == spec.TokLParen {
		p.advance()
		p.skipNewlines()
		for p.cur().Kind != spec.TokRParen && p.cur().Kind != spec.TokEOF && !p.limitHit {
			pay := p.parsePayload()
			v.Payload = append(v.Payload, pay)
			p.skipNewlines()
			if p.cur().Kind == spec.TokComma {
				p.advance()
				p.skipNewlines()
			} else {
				break
			}
		}
		rp, _ := p.expect(spec.TokRParen, "')'")
		v.Span = v.Span.Merge(rp.Span)
	}
	if p.cur().Kind == spec.TokReturns {
		p.advance()
		v.Returns = p.parseTypeExpr()
		if v.Returns != nil {
			v.Span = v.Span.Merge(v.Returns.TypeSpan())
		}
	}
	return v, true
}

func (p *parser) parsePayload() spec.PayloadAST {
	// Optional `l : ty`
	if isLowerOrKeyword(p.cur().Kind) && p.peek(1).Kind == spec.TokColon {
		nameTok := p.advance()
		p.advance() // :
		ty := p.parseTypeExpr()
		sp := nameTok.Span
		if ty != nil {
			sp = sp.Merge(ty.TypeSpan())
		}
		return spec.PayloadAST{Name: nameTok.Raw, Type: ty, Span: sp}
	}
	ty := p.parseTypeExpr()
	var sp spec.Span
	if ty != nil {
		sp = ty.TypeSpan()
	}
	return spec.PayloadAST{Type: ty, Span: sp}
}

func (p *parser) parseProtocolDecl(start spec.Span, export bool) *spec.ProtocolDecl {
	p.advance() // protocol
	nameTok, ok := p.expect(spec.TokIdentUpper, "uppercase protocol name")
	if !ok {
		p.syncLine()
		return nil
	}
	params := p.parseOptionalParams()
	var roles []string
	if p.cur().Kind == spec.TokRoles {
		p.advance()
		for p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
			if isLowerOrKeyword(p.cur().Kind) || p.cur().Kind == spec.TokIdentUpper {
				roles = append(roles, p.advance().Raw)
			} else {
				break
			}
		}
	}
	p.skipNewlines()
	p.pushBlock(spec.TokProtocol)
	defer p.popBlock()
	var transitions []spec.ProtocolTransitionAST
	var terminals []string
	for p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokEOF && !p.limitHit {
		if p.cur().Kind == spec.TokTerminal {
			p.advance()
			for p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
				terminals = append(terminals, p.advance().Raw)
			}
			p.skipNewlines()
			continue
		}
		fromTok, ok := p.expect(spec.TokIdentUpper, "protocol state name")
		if !ok {
			p.syncLine()
			p.skipNewlines()
			continue
		}
		tr := spec.ProtocolTransitionAST{From: fromTok.Raw, Span: fromTok.Span}
		if p.cur().Kind == spec.TokDeadline {
			p.advance()
			tr.Deadline = true
			if toTok, ok := p.expect(spec.TokIdentUpper, "target state"); ok {
				tr.To = toTok.Raw
				tr.Span = tr.Span.Merge(toTok.Span)
			} else {
				p.syncLine()
			}
		} else {
			senderTok := p.advance()
			tr.Sender = senderTok.Raw
			if _, ok := p.expect(spec.TokArrow, "'->'"); !ok {
				p.syncLine()
				p.skipNewlines()
				continue
			}
			recvTok := p.advance()
			tr.Receiver = recvTok.Raw
			actTok := p.advance()
			tr.Act = actTok.Raw

			// Parse optional payload, optional `@ref`, and required target state `To`.
			if p.cur().Kind == spec.TokAt {
				p.advance() // @
				refTok := p.advance()
				tr.RefName = refTok.Raw
				tr.Span = tr.Span.Merge(refTok.Span)
				if toTok, ok := p.expect(spec.TokIdentUpper, "target state"); ok {
					tr.To = toTok.Raw
					tr.Span = tr.Span.Merge(toTok.Span)
				} else {
					p.syncLine()
				}
			} else if p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
				ty := p.parseTypeExpr()
				if p.cur().Kind == spec.TokAt {
					tr.Payload = ty
					p.advance() // @
					refTok := p.advance()
					tr.RefName = refTok.Raw
					tr.Span = tr.Span.Merge(refTok.Span)
					if toTok, ok := p.expect(spec.TokIdentUpper, "target state"); ok {
						tr.To = toTok.Raw
						tr.Span = tr.Span.Merge(toTok.Span)
					} else {
						p.syncLine()
					}
				} else if p.cur().Kind == spec.TokIdentUpper {
					tr.Payload = ty
					toTok := p.advance()
					tr.To = toTok.Raw
					tr.Span = tr.Span.Merge(toTok.Span)
				} else if nt, ok := ty.(*spec.NamedTypeExpr); ok && nt.Module == "" && len(nt.Args) == 0 {
					// No payload; ty was actually the target state.
					tr.To = nt.Name
					tr.Span = tr.Span.Merge(nt.Span)
				} else {
					p.errorf(p.cur().Span, "expected target state in protocol transition, got %q", p.cur().Raw)
					p.syncLine()
				}
			} else {
				p.errorf(p.cur().Span, "expected target state in protocol transition, got %q", p.cur().Raw)
			}
		}
		transitions = append(transitions, tr)
		p.skipNewlines()
	}
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.ProtocolDecl{
		Export:      export,
		Name:        nameTok.Raw,
		Params:      params,
		Roles:       roles,
		Transitions: transitions,
		Terminals:   terminals,
		Span:        start.Merge(endTok.Span),
	}
}

func (p *parser) parseRefrainDecl(start spec.Span, export bool) *spec.RefrainDecl {
	kind := p.cur().Kind
	isDecision := kind == spec.TokDecision
	p.advance()
	nameTok := p.advance()
	if nameTok.Kind != spec.TokIdentLower && !isLowerOrKeyword(nameTok.Kind) {
		p.errorf(nameTok.Span, "expected lowercase refrain/decision name, got %q", nameTok.Raw)
	}
	var params []spec.BinderAST
	if !isDecision {
		params = p.parseOptionalParams()
	}
	args := p.parseArgList()
	p.expect(spec.TokArrow, "'->'")
	ret := p.parseTypeExpr()
	eff := p.parseOptionalEffects()
	where := p.parseOptionalWhere()
	var depth *spec.NatAST
	if p.cur().Kind == spec.TokDepth {
		p.advance()
		depth = p.parseNatExpr()
	}
	p.skipNewlines()
	p.pushBlock(kind)
	body := p.parseBlockUntil(spec.TokEnd)
	p.popBlock()
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.RefrainDecl{
		Export:     export,
		IsDecision: isDecision,
		Name:       nameTok.Raw,
		Params:     params,
		Args:       args,
		Ret:        ret,
		Effects:    eff,
		Where:      where,
		Depth:      depth,
		Body:       body,
		Span:       start.Merge(endTok.Span),
	}
}

func (p *parser) parseInputDecl() *spec.InputDecl {
	start := p.advance().Span // input
	nameTok := p.advance()
	p.expect(spec.TokColon, "':'")
	ty := p.parseTypeExpr()
	var def spec.Expr
	endSpan := nameTok.Span
	if ty != nil {
		endSpan = ty.TypeSpan()
	}
	if p.cur().Kind == spec.TokEq {
		p.advance()
		def = p.parseExpr()
		if def != nil {
			endSpan = def.ExprSpan()
		}
	}
	return &spec.InputDecl{
		Name:    nameTok.Raw,
		Type:    ty,
		Default: def,
		Span:    start.Merge(endSpan),
	}
}

func (p *parser) parsePoolDecl() *spec.PoolDecl {
	start := p.advance().Span // pool
	nameTok := p.advance()
	p.expect(spec.TokThreads, "'threads'")
	numTok, _ := p.expect(spec.TokInt, "thread count")
	n, _ := strconv.ParseUint(strings.TrimSuffix(numTok.Raw, numTok.Suffix), 10, 64)
	return &spec.PoolDecl{
		Name:    nameTok.Raw,
		Threads: n,
		Span:    start.Merge(numTok.Span),
	}
}

func (p *parser) parseActorDecl() *spec.ActorDecl {
	start := p.advance().Span // actor
	roleTok := p.advance()
	d := &spec.ActorDecl{Role: roleTok.Raw, Span: start}
	for p.cur().Kind != spec.TokNewline && p.cur().Kind != spec.TokEOF {
		switch p.cur().Raw {
		case "serial", "threaded":
			d.Mode = p.advance().Raw
			if p.cur().Kind == spec.TokInt {
				t := p.advance()
				d.Threads, _ = strconv.ParseUint(t.Raw, 10, 64)
			}
		case "pool":
			p.advance()
			d.Pool = p.advance().Raw
		case "count":
			p.advance()
			t := p.advance()
			d.Count, _ = strconv.ParseUint(t.Raw, 10, 64)
		case "threads":
			p.advance()
			t := p.advance()
			d.Threads, _ = strconv.ParseUint(t.Raw, 10, 64)
		default:
			p.advance()
		}
	}
	p.skipNewlines()
	p.pushBlock(spec.TokActor)
	defer p.popBlock()
	for p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokEOF && !p.limitHit {
		if p.cur().Kind == spec.TokWhen {
			hStart := p.advance().Span
			actTok := p.advance()
			h := spec.HandlerAST{Act: actTok.Raw, Span: hStart}
			if p.cur().Kind == spec.TokIdentLower {
				h.Arg = p.advance().Raw
			}
			if p.cur().Kind == spec.TokHost {
				p.advance()
				h.Host = true
			}
			p.skipNewlines()
			p.pushBlock(spec.TokWhen)
			h.Body = p.parseBlockUntil(spec.TokEnd)
			p.popBlock()
			endH, _ := p.expect(spec.TokEnd, "'end'")
			h.Span = hStart.Merge(endH.Span)
			d.Handlers = append(d.Handlers, h)
		} else {
			p.errorf(p.cur().Span, "expected 'when' handler in actor, got %q", p.cur().Raw)
			p.syncLine()
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	d.Span = start.Merge(endTok.Span)
	return d
}

func (p *parser) parsePhrasesDecl() *spec.PhrasesDecl {
	start := p.advance().Span // phrases
	nameTok := p.advance()
	p.skipNewlines()
	p.pushBlock(spec.TokPhrases)
	defer p.popBlock()
	var items []string
	for p.cur().Kind != spec.TokEnd && p.cur().Kind != spec.TokEOF && !p.limitHit {
		if p.cur().Kind == spec.TokString {
			items = append(items, unquote(p.advance().Raw))
		} else {
			p.errorf(p.cur().Span, "expected string literal in phrases, got %q", p.cur().Raw)
			p.syncLine()
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(spec.TokEnd, "'end'")
	return &spec.PhrasesDecl{
		Name:  nameTok.Raw,
		Items: items,
		Span:  start.Merge(endTok.Span),
	}
}

func (p *parser) parseOptionalParams() []spec.BinderAST {
	if p.cur().Kind != spec.TokLAngle {
		return nil
	}
	p.advance() // <
	p.skipNewlines()
	var out []spec.BinderAST
	for p.cur().Kind != spec.TokRAngle && p.cur().Kind != spec.TokEOF && !p.limitHit {
		b := p.parseBinder()
		out = append(out, b)
		p.skipNewlines()
		if p.cur().Kind == spec.TokComma {
			p.advance()
			p.skipNewlines()
		} else {
			break
		}
	}
	p.expect(spec.TokRAngle, "'>'")
	return out
}

func (p *parser) parseBinder() spec.BinderAST {
	nameTok, _ := p.expect(spec.TokIdentUpper, "uppercase static binder name")
	p.expect(spec.TokColon, "':'")
	kindTok, _ := p.expect(spec.TokIdentUpper, "kind name")
	k := spec.KindAST{Name: kindTok.Raw, Span: kindTok.Span}
	if kindTok.Raw == "State" && p.cur().Kind == spec.TokLAngle {
		p.advance()
		protoTok, _ := p.expect(spec.TokIdentUpper, "protocol name")
		k.Protocol = protoTok.Raw
		ra, _ := p.expect(spec.TokRAngle, "'>'")
		k.Span = k.Span.Merge(ra.Span)
	}
	return spec.BinderAST{Name: nameTok.Raw, Kind: k, Span: nameTok.Span.Merge(k.Span)}
}

func (p *parser) parseOptionalDerives() []string {
	if p.cur().Kind != spec.TokDerives {
		return nil
	}
	p.advance()
	var out []string
	for !p.limitHit {
		tok, ok := p.expect(spec.TokIdentUpper, "derivable predicate name")
		if !ok {
			break
		}
		out = append(out, tok.Raw)
		if p.cur().Kind == spec.TokComma {
			p.advance()
		} else {
			break
		}
	}
	return out
}

func (p *parser) parseArgList() []spec.FieldAST {
	return p.parseParamList(true)
}

func (p *parser) parseClosureParams() []spec.FieldAST {
	return p.parseParamList(false)
}

func (p *parser) parseParamList(requireType bool) []spec.FieldAST {
	if _, ok := p.expect(spec.TokLParen, "'('"); !ok {
		return nil
	}
	p.skipNewlines()
	var args []spec.FieldAST
	for p.cur().Kind != spec.TokRParen && p.cur().Kind != spec.TokEOF && !p.limitHit {
		if !requireType && isLowerOrKeyword(p.cur().Kind) && p.peek(1).Kind != spec.TokColon {
			nameTok := p.advance()
			args = append(args, spec.FieldAST{Name: nameTok.Raw, Span: nameTok.Span})
		} else {
			f, ok := p.parseField()
			if !ok {
				break
			}
			args = append(args, f)
		}
		p.skipNewlines()
		if p.cur().Kind == spec.TokComma {
			p.advance()
			p.skipNewlines()
		} else {
			break
		}
	}
	p.expect(spec.TokRParen, "')'")
	return args
}

func (p *parser) parseField() (spec.FieldAST, bool) {
	if !isLowerOrKeyword(p.cur().Kind) {
		p.errorf(p.cur().Span, "expected field name, got %q", p.cur().Raw)
		return spec.FieldAST{}, false
	}
	nameTok := p.advance()
	if _, ok := p.expect(spec.TokColon, "':'"); !ok {
		return spec.FieldAST{}, false
	}
	ty := p.parseTypeExpr()
	sp := nameTok.Span
	if ty != nil {
		sp = sp.Merge(ty.TypeSpan())
	}
	return spec.FieldAST{Name: nameTok.Raw, Type: ty, Span: sp}, true
}

func (p *parser) parseOptionalEffects() *spec.EffectRowAST {
	if p.cur().Kind != spec.TokBang {
		return nil
	}
	start := p.advance().Span // !
	return p.parseEffectRowBody(start)
}

func (p *parser) parseEffectRowBody(start spec.Span) *spec.EffectRowAST {
	if p.cur().Kind == spec.TokLBrace {
		p.advance() // {
		row := &spec.EffectRowAST{Span: start}
		p.skipNewlines()
		for p.cur().Kind != spec.TokRBrace && p.cur().Kind != spec.TokEOF && !p.limitHit {
			if p.cur().Kind == spec.TokDotDot {
				p.advance()
				tailTok, _ := p.expect(spec.TokIdentUpper, "effect row tail")
				row.Tail = tailTok.Raw
				break
			}
			effTok := p.advance()
			eff := spec.EffectAST{Kind: effTok.Raw, Span: effTok.Span}
			if p.cur().Kind == spec.TokLAngle {
				p.advance()
				idxTok := p.advance()
				eff.Index = idxTok.Raw
				ra, _ := p.expect(spec.TokRAngle, "'>'")
				eff.Span = eff.Span.Merge(ra.Span)
			}
			row.Items = append(row.Items, eff)
			p.skipNewlines()
			if p.cur().Kind == spec.TokComma {
				p.advance()
				p.skipNewlines()
			} else {
				break
			}
		}
		rb, _ := p.expect(spec.TokRBrace, "'}'")
		row.Span = start.Merge(rb.Span)
		return row
	}
	varTok, _ := p.expect(spec.TokIdentUpper, "effect row variable")
	return &spec.EffectRowAST{Var: varTok.Raw, Span: start.Merge(varTok.Span)}
}

func (p *parser) parseOptionalWhere() []spec.PredicateAST {
	if p.cur().Kind != spec.TokWhere {
		return nil
	}
	p.advance()
	var out []spec.PredicateAST
	for !p.limitHit {
		pred := p.parsePredicate()
		out = append(out, pred)
		if p.cur().Kind == spec.TokComma {
			p.advance()
		} else {
			break
		}
	}
	return out
}

func (p *parser) parsePredicate() spec.PredicateAST {
	// Named predicate: Copy(T), Data(T), lacks(R, id)
	if (p.cur().Kind == spec.TokIdentUpper || p.cur().Raw == "lacks") && p.peek(1).Kind == spec.TokLParen {
		nameTok := p.advance()
		p.advance() // (
		var args []spec.StaticArgAST
		for p.cur().Kind != spec.TokRParen && p.cur().Kind != spec.TokEOF && !p.limitHit {
			args = append(args, p.parseStaticArg())
			if p.cur().Kind == spec.TokComma {
				p.advance()
			} else {
				break
			}
		}
		rp, _ := p.expect(spec.TokRParen, "')'")
		return spec.PredicateAST{Name: nameTok.Raw, Args: args, Span: nameTok.Span.Merge(rp.Span)}
	}
	// Arithmetic predicate: nat op nat
	left := p.parseNatExpr()
	if p.limitHit {
		return spec.PredicateAST{}
	}
	opTok := p.advance()
	right := p.parseNatExpr()
	sp := opTok.Span
	if left != nil {
		sp = left.Span.Merge(sp)
	}
	if right != nil {
		sp = sp.Merge(right.Span)
	}
	return spec.PredicateAST{Op: opTok.Raw, Left: left, Right: right, Span: sp}
}

func (p *parser) parseNatExpr() *spec.NatAST {
	if !p.enter() {
		return nil
	}
	defer p.leave()
	left := p.parseNatTerm()
	if left == nil {
		return nil
	}
	for (p.cur().Kind == spec.TokPlus || p.cur().Kind == spec.TokMinus) && !p.limitHit {
		op := p.advance().Raw
		right := p.parseNatTerm()
		sp := left.Span
		if right != nil {
			sp = sp.Merge(right.Span)
		}
		left = &spec.NatAST{Op: op, Left: left, Right: right, Span: sp}
	}
	return left
}

func (p *parser) parseNatTerm() *spec.NatAST {
	left := p.parseNatAtom()
	if left == nil {
		return nil
	}
	for p.cur().Kind == spec.TokStar && !p.limitHit {
		op := p.advance().Raw
		right := p.parseNatAtom()
		sp := left.Span
		if right != nil {
			sp = sp.Merge(right.Span)
		}
		left = &spec.NatAST{Op: op, Left: left, Right: right, Span: sp}
	}
	return left
}

func (p *parser) parseNatAtom() *spec.NatAST {
	switch p.cur().Kind {
	case spec.TokInt:
		tok := p.advance()
		return &spec.NatAST{Op: "const", Value: tok.Raw, Span: tok.Span}
	case spec.TokIdentUpper, spec.TokIdentLower:
		tok := p.advance()
		if tok.Raw == "len" && p.cur().Kind == spec.TokLParen {
			p.advance()
			arg := p.advance()
			rp, _ := p.expect(spec.TokRParen, "')'")
			return &spec.NatAST{Op: "len", Value: arg.Raw, Span: tok.Span.Merge(rp.Span)}
		}
		return &spec.NatAST{Op: "var", Value: tok.Raw, Span: tok.Span}
	case spec.TokLParen:
		p.advance()
		inner := p.parseNatExpr()
		if p.limitHit {
			return nil
		}
		p.expect(spec.TokRParen, "')'")
		return inner
	default:
		tok := p.cur()
		p.errorf(tok.Span, "expected natural number expression, got %q", tok.Raw)
		return &spec.NatAST{Op: "const", Value: "0", Span: tok.Span}
	}
}

func (p *parser) parseTypeExpr() spec.TypeExpr {
	if !p.enter() {
		return nil
	}
	defer p.leave()

	atom := p.parseTypeAtom()
	if atom == nil || p.limitHit {
		return atom
	}
	if p.cur().Kind == spec.TokAt {
		p.advance()
		lbl := p.parseLabelAST()
		return &spec.LabeledTypeExpr{
			Inner: atom,
			Label: lbl,
			Span:  atom.TypeSpan().Merge(lbl.Span),
		}
	}
	return atom
}

func (p *parser) parseLabelAST() spec.LabelAST {
	if p.cur().Kind == spec.TokLBrace {
		start := p.advance().Span
		var readers []string
		for p.cur().Kind != spec.TokRBrace && p.cur().Kind != spec.TokEOF && !p.limitHit {
			readers = append(readers, p.advance().Raw)
			if p.cur().Kind == spec.TokComma {
				p.advance()
			} else {
				break
			}
		}
		rb, _ := p.expect(spec.TokRBrace, "'}'")
		return spec.LabelAST{Readers: readers, Span: start.Merge(rb.Span)}
	}
	tok := p.advance()
	return spec.LabelAST{Readers: []string{tok.Raw}, Span: tok.Span}
}

func (p *parser) parseOptionalTypeArgs(sp spec.Span) ([]spec.StaticArgAST, spec.Span) {
	if p.cur().Kind != spec.TokLAngle {
		return nil, sp
	}
	p.advance()
	p.skipNewlines()
	var args []spec.StaticArgAST
	for p.cur().Kind != spec.TokRAngle && p.cur().Kind != spec.TokEOF && !p.limitHit {
		args = append(args, p.parseStaticArg())
		p.skipNewlines()
		if p.cur().Kind == spec.TokComma {
			p.advance()
			p.skipNewlines()
		} else {
			break
		}
	}
	ra, _ := p.expect(spec.TokRAngle, "'>'")
	return args, sp.Merge(ra.Span)
}

func (p *parser) parseTypeAtom() spec.TypeExpr {
	switch p.cur().Kind {
	case spec.TokExists:
		start := p.advance().Span
		b := p.parseBinder()
		where := p.parseOptionalWhere()
		p.expect(spec.TokDot, "'.'")
		body := p.parseTypeExpr()
		sp := start
		if body != nil {
			sp = start.Merge(body.TypeSpan())
		}
		return &spec.ExistsTypeExpr{Binder: b, Where: where, Body: body, Span: sp}

	case spec.TokLParen:
		start := p.advance().Span
		p.skipNewlines()
		if p.cur().Kind == spec.TokRParen {
			rp := p.advance()
			return &spec.TupleTypeExpr{Span: start.Merge(rp.Span)}
		}
		first := p.parseTypeExpr()
		if p.limitHit {
			return nil
		}
		p.skipNewlines()
		if p.cur().Kind == spec.TokRParen {
			p.advance()
			return first // grouping
		}
		elems := []spec.TypeExpr{first}
		for p.cur().Kind == spec.TokComma && !p.limitHit {
			p.advance()
			p.skipNewlines()
			if p.cur().Kind == spec.TokRParen {
				break
			}
			elems = append(elems, p.parseTypeExpr())
			p.skipNewlines()
		}
		rp, _ := p.expect(spec.TokRParen, "')'")
		return &spec.TupleTypeExpr{Elems: elems, Span: start.Merge(rp.Span)}

	case spec.TokLBrace:
		start := p.advance().Span
		p.skipNewlines()
		var fields []spec.FieldAST
		tail := ""
		for p.cur().Kind != spec.TokRBrace && p.cur().Kind != spec.TokEOF && !p.limitHit {
			if p.cur().Kind == spec.TokDotDot {
				p.advance()
				tailTok, _ := p.expect(spec.TokIdentUpper, "row tail variable")
				tail = tailTok.Raw
				p.skipNewlines()
				break
			}
			f, ok := p.parseField()
			if !ok {
				break
			}
			fields = append(fields, f)
			p.skipNewlines()
			if p.cur().Kind == spec.TokComma {
				p.advance()
				p.skipNewlines()
			} else {
				break
			}
		}
		rb, _ := p.expect(spec.TokRBrace, "'}'")
		return &spec.RecordTypeExpr{Fields: fields, Tail: tail, Span: start.Merge(rb.Span)}

	case spec.TokIdentLower:
		// Lowercase module alias prefix on qualified types, e.g. `core.TaskId`.
		if p.peek(1).Kind == spec.TokDot && p.peek(2).Kind == spec.TokIdentUpper {
			modTok := p.advance()
			p.advance() // .
			nt := p.advance()
			args, sp := p.parseOptionalTypeArgs(modTok.Span.Merge(nt.Span))
			return &spec.NamedTypeExpr{Module: modTok.Raw, Name: nt.Raw, Args: args, Span: sp}
		}
		tok := p.cur()
		p.errorf(tok.Span, "expected type expression, got %q", tok.Raw)
		return nil

	case spec.TokIdentUpper:
		tok := p.advance()
		// Fn(...) -> ty ! eff  |  Once(...) -> ty ! eff
		if (tok.Raw == "Fn" || tok.Raw == "Once") && p.cur().Kind == spec.TokLParen {
			p.advance() // (
			p.skipNewlines()
			var params []spec.TypeExpr
			for p.cur().Kind != spec.TokRParen && p.cur().Kind != spec.TokEOF && !p.limitHit {
				params = append(params, p.parseTypeExpr())
				p.skipNewlines()
				if p.cur().Kind == spec.TokComma {
					p.advance()
					p.skipNewlines()
				} else {
					break
				}
			}
			p.expect(spec.TokRParen, "')'")
			p.expect(spec.TokArrow, "'->'")
			ret := p.parseTypeExpr()
			eff := p.parseOptionalEffects()
			sp := tok.Span
			if eff != nil {
				sp = sp.Merge(eff.Span)
			} else if ret != nil {
				sp = sp.Merge(ret.TypeSpan())
			}
			return &spec.FnTypeExpr{
				Once:    tok.Raw == "Once",
				Params:  params,
				Ret:     ret,
				Effects: eff,
				Span:    sp,
			}
		}

		// Optional module qualifier: Mod.Type
		mod := ""
		name := tok.Raw
		sp := tok.Span
		if p.cur().Kind == spec.TokDot && p.peek(1).Kind == spec.TokIdentUpper {
			p.advance()
			nt := p.advance()
			mod = name
			name = nt.Raw
			sp = sp.Merge(nt.Span)
		}
		args, sp := p.parseOptionalTypeArgs(sp)
		return &spec.NamedTypeExpr{Module: mod, Name: name, Args: args, Span: sp}

	default:
		tok := p.cur()
		p.errorf(tok.Span, "expected type expression, got %q", tok.Raw)
		return nil
	}
}

func (p *parser) parseStaticArg() spec.StaticArgAST {
	if !p.enter() {
		return spec.StaticArgAST{}
	}
	defer p.leave()

	// Effect set `{...}` or record type `{f: T, ..R}`
	if p.cur().Kind == spec.TokLBrace {
		// Empty `{}` or `{eff, ...}` without `:` -> effect row
		if p.peek(1).Kind == spec.TokRBrace ||
			(p.peek(1).Kind != spec.TokDotDot && p.peek(2).Kind != spec.TokColon) {
			eff := p.parseEffectRowBody(p.cur().Span)
			if eff == nil {
				return spec.StaticArgAST{}
			}
			return spec.StaticArgAST{Effects: eff, Span: eff.Span}
		}
		ty := p.parseTypeExpr()
		if ty == nil {
			return spec.StaticArgAST{}
		}
		return spec.StaticArgAST{Type: ty, Span: ty.TypeSpan()}
	}
	// Parenthesized nat expression (e.g. `Vec<Int, (N + 1) * 2>` or `Vec<Int, (((1))) + 1>`)
	// when the parenthesized group is a nat expression or followed by `+`/`-`/`*`.
	if p.cur().Kind == spec.TokLParen && p.looksLikeNatParen() {
		nat := p.parseNatExpr()
		if nat == nil {
			return spec.StaticArgAST{}
		}
		return spec.StaticArgAST{Nat: nat, Raw: nat.Value, Span: nat.Span}
	}
	// Integer literal or arithmetic nat expression
	if p.cur().Kind == spec.TokInt {
		nat := p.parseNatExpr()
		if nat == nil {
			return spec.StaticArgAST{}
		}
		return spec.StaticArgAST{Nat: nat, Raw: nat.Value, Span: nat.Span}
	}
	// Nat expression starting with uppercase var like `N + 1`, `N * 2`, `N - 1`
	if p.cur().Kind == spec.TokIdentUpper &&
		(p.peek(1).Kind == spec.TokPlus || p.peek(1).Kind == spec.TokMinus || p.peek(1).Kind == spec.TokStar) {
		nat := p.parseNatExpr()
		if nat == nil {
			return spec.StaticArgAST{}
		}
		return spec.StaticArgAST{Nat: nat, Span: nat.Span}
	}
	// Lowercase module-qualified type (e.g. `core.TaskId`)
	if p.cur().Kind == spec.TokIdentLower && p.peek(1).Kind == spec.TokDot && p.peek(2).Kind == spec.TokIdentUpper {
		ty := p.parseTypeExpr()
		if ty == nil {
			return spec.StaticArgAST{}
		}
		return spec.StaticArgAST{Type: ty, Span: ty.TypeSpan()}
	}
	// Lowercase identifier (e.g. field name in lacks(R, id))
	if isLowerOrKeyword(p.cur().Kind) && p.cur().Kind != spec.TokExists {
		tok := p.advance()
		return spec.StaticArgAST{Raw: tok.Raw, Span: tok.Span}
	}
	ty := p.parseTypeExpr()
	var sp spec.Span
	if ty != nil {
		sp = ty.TypeSpan()
	}
	return spec.StaticArgAST{Type: ty, Span: sp}
}

func (p *parser) looksLikeNatParen() bool {
	i := p.pos
	depth := 0
	for i < len(p.tokens) {
		k := p.tokens[i].Kind
		switch k {
		case spec.TokLParen:
			depth++
		case spec.TokRParen:
			depth--
			if depth == 0 {
				if i+1 < len(p.tokens) {
					nk := p.tokens[i+1].Kind
					if nk == spec.TokPlus || nk == spec.TokMinus || nk == spec.TokStar {
						return true
					}
				}
				return false
			}
		case spec.TokComma, spec.TokColon, spec.TokArrow, spec.TokEOF:
			return false
		case spec.TokLAngle:
			if p.tokens[i].InType {
				return false
			}
		case spec.TokInt, spec.TokPlus, spec.TokMinus, spec.TokStar:
			return true
		}
		i++
	}
	return false
}

func unquote(raw string) string {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if s, err := strconv.Unquote(raw); err == nil {
			return s
		}
		return raw[1 : len(raw)-1]
	}
	return raw
}
