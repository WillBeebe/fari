package frontend

import (
	"math"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Parse tokenizes and parses a Fari 5 application module into a span-annotated AST.
func Parse(name string, src []byte) (*File, ir.DiagList) {
	toks, sf, diags := Tokenize(name, src)
	if diags.HasErrors() {
		return nil, diags.Sort()
	}
	p := &parser{
		sf:   sf,
		toks: toks,
	}
	f := p.parseFile()
	if p.diags.HasErrors() {
		return f, p.diags.Sort()
	}
	return f, nil
}

const maxParseDepth = 256

type tokUndo struct {
	idx int
	tok Token
}

type parser struct {
	sf        *ir.SourceFile
	toks      []Token
	pos       int
	diags     ir.DiagList
	depth     int
	depthHit  bool
	specDepth int
	tokUndo   []tokUndo
}

func (p *parser) enterDepth(sp ir.Span, what string) bool {
	if p.depthHit || p.depth >= maxParseDepth {
		if !p.depthHit {
			p.diags.Add(ir.NewDiag(ir.ErrLimit, sp, "%s nesting depth exceeds limit %d", what, maxParseDepth))
			p.depthHit = true
		}
		if len(p.toks) > 0 {
			p.pos = len(p.toks) - 1
		}
		return false
	}
	p.depth++
	return true
}

func (p *parser) leaveDepth() {
	if p.depth > 0 {
		p.depth--
	}
}

func (p *parser) peek() Token {
	if p.pos >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.pos]
}

func (p *parser) peekAt(delta int) Token {
	idx := p.pos + delta
	if idx < 0 {
		return p.toks[0]
	}
	if idx >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[idx]
}

func (p *parser) next() Token {
	t := p.peek()
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *parser) skipNewlines() {
	for p.peek().Kind == TokNewline || p.peek().Kind == TokSemi {
		p.next()
	}
}

func (p *parser) errorAt(sp ir.Span, format string, args ...any) {
	p.diags.Add(ir.NewDiag(ir.ErrSyntax, sp, format, args...))
}

func (p *parser) expect(kind TokenKind, what string) (Token, bool) {
	t := p.peek()
	if t.Kind != kind {
		p.errorAt(t.Span, "expected %s, got %s", what, t)
		return t, false
	}
	return p.next(), true
}

func (p *parser) isWord(word string) bool {
	t := p.peek()
	return (t.Kind == TokIdent || t.Kind >= KwFari) && t.Lexeme == word
}

func (p *parser) eatWord(word string) bool {
	if p.isWord(word) {
		p.next()
		return true
	}
	return false
}

func (p *parser) expectIdent(what string) (Token, bool) {
	t := p.peek()
	if t.Kind == TokIdent {
		return p.next(), true
	}
	p.errorAt(t.Span, "expected %s identifier, got %s", what, t)
	return t, false
}

// expectFieldIdent accepts TokIdent or contextual non-block-closing keywords as a field/property name.
func (p *parser) expectFieldIdent(what string) (Token, bool) {
	t := p.peek()
	if t.Kind == TokIdent || (t.Kind >= KwFari && t.Kind != KwEnd && t.Kind != KwThen && t.Kind != KwElse && t.Kind != KwDo && t.Kind != KwWhen) {
		return p.next(), true
	}
	p.errorAt(t.Span, "expected %s, got %s", what, t)
	return t, false
}

func (p *parser) parseUint64(what string) (uint64, ir.Span, bool) {
	t := p.peek()
	if t.Kind != TokInt {
		p.errorAt(t.Span, "expected unsigned integer for %s, got %s", what, t)
		return 0, t.Span, false
	}
	p.next()
	clean := strings.ReplaceAll(t.Lexeme, "_", "")
	v, err := strconv.ParseUint(clean, 0, 64)
	if err != nil {
		p.errorAt(t.Span, "invalid unsigned integer %q for %s: %v", t.Lexeme, what, err)
		return 0, t.Span, false
	}
	return v, t.Span, true
}

func (p *parser) parseUint32(what string) (uint32, ir.Span, bool) {
	v, sp, ok := p.parseUint64(what)
	if !ok {
		return 0, sp, false
	}
	if v > math.MaxUint32 {
		p.errorAt(sp, "%s value %d exceeds uint32 maximum (%d)", what, v, uint32(math.MaxUint32))
		return 0, sp, false
	}
	return uint32(v), sp, true
}

func (p *parser) parseBoundedInt(what string) (int, ir.Span, bool) {
	v, sp, ok := p.parseUint64(what)
	if !ok {
		return 0, sp, false
	}
	if v > uint64(math.MaxInt) {
		p.errorAt(sp, "%s value %d exceeds platform int maximum", what, v)
		return 0, sp, false
	}
	return int(v), sp, true
}

func (p *parser) parseInt64(what string) (int64, ir.Span, bool) {
	neg := false
	start := p.peek().Span
	if p.peek().Kind == TokMinus {
		neg = true
		p.next()
	}
	t := p.peek()
	if t.Kind != TokInt {
		p.errorAt(t.Span, "expected integer for %s, got %s", what, t)
		return 0, t.Span, false
	}
	p.next()
	clean := strings.ReplaceAll(t.Lexeme, "_", "")
	if neg {
		clean = "-" + clean
	}
	v, err := strconv.ParseInt(clean, 0, 64)
	if err != nil {
		p.errorAt(spanJoin(start, t.Span), "invalid integer %q for %s: %v", clean, what, err)
		return 0, spanJoin(start, t.Span), false
	}
	return v, spanJoin(start, t.Span), true
}

func (p *parser) parseBool(what string) (bool, ir.Span, bool) {
	t := p.peek()
	switch t.Kind {
	case KwTrue:
		p.next()
		return true, t.Span, true
	case KwFalse:
		p.next()
		return false, t.Span, true
	default:
		p.errorAt(t.Span, "expected boolean (true|false) for %s, got %s", what, t)
		return false, t.Span, false
	}
}

func (p *parser) parseString(what string) (string, ir.Span, bool) {
	t := p.peek()
	if t.Kind != TokString {
		p.errorAt(t.Span, "expected string literal for %s, got %s", what, t)
		return "", t.Span, false
	}
	p.next()
	return t.StrVal, t.Span, true
}

func (p *parser) parseDurationMS(what string) (uint64, ir.Span, bool) {
	v, sp, ok := p.parseUint64(what)
	if !ok {
		return 0, sp, false
	}
	if p.eatWord("ms") {
		return v, spanJoin(sp, p.peekAt(-1).Span), true
	}
	if p.eatWord("s") {
		spJoin := spanJoin(sp, p.peekAt(-1).Span)
		if v > math.MaxUint64/1000 {
			p.errorAt(spJoin, "%s duration %ds overflows uint64 milliseconds", what, v)
			return 0, spJoin, false
		}
		return v * 1000, spJoin, true
	}
	return v, sp, true
}

func spanJoin(a, b ir.Span) ir.Span {
	if a.IsZero() {
		return b
	}
	if b.IsZero() {
		return a
	}
	out := a
	if b.End.Offset > out.End.Offset {
		out.End = b.End
	}
	if b.Start.Offset < out.Start.Offset {
		out.Start = b.Start
	}
	return out
}

func (p *parser) syncToNextDecl() {
	for p.peek().Kind != TokEOF {
		k := p.peek().Kind
		if k == TokNewline {
			p.next()
			nk := p.peek().Kind
			switch nk {
			case KwExport, KwOpaque, KwPure, KwType, KwRecord, KwChoice, KwArena,
				KwFn, KwDecision, KwEffect, KwStateMachine, KwActor, KwSupervisor,
				KwService, KwWorkflow, KwStore, KwProtocol, KwCLI, KwClient, KwUI,
				KwGenerator, KwProperty, KwScenario, KwProfile, KwImport:
				return
			}
			continue
		}
		if k == KwEnd {
			p.next()
			return
		}
		p.next()
	}
}

func (p *parser) parseFile() *File {
	f := &File{Source: p.sf}
	p.skipNewlines()

	// Exact Fari 5 edition header: `fari 5`.
	fariTok, ok := p.expect(KwFari, "'fari 5' header")
	if !ok {
		return f
	}
	edTok := p.peek()
	if edTok.Kind != TokInt || edTok.Lexeme != "5" {
		p.errorAt(edTok.Span, "expected exact 'fari 5' header, got 'fari %s'", edTok.Lexeme)
		return f
	}
	p.next()
	if p.peek().Kind != TokNewline && p.peek().Kind != TokEOF {
		p.errorAt(p.peek().Span, "unexpected trailing token %s after 'fari 5' header", p.peek())
	}
	p.skipNewlines()

	// Application declaration: `export application <name>`.
	expTok, ok := p.expect(KwExport, "'export application <name>'")
	if !ok {
		return f
	}
	if p.peek().Kind != KwApplication {
		p.errorAt(p.peek().Span, "expected 'application' after 'export' (conversations belong to the conversation profile), got %s", p.peek())
		return f
	}
	p.next()
	modTok, ok := p.expectIdent("application module name")
	if !ok {
		return f
	}
	f.Module = modTok.Lexeme
	f.HeaderSpan = spanJoin(fariTok.Span, modTok.Span)
	_ = expTok
	p.skipNewlines()

	for p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == TokEOF {
			break
		}
		before := p.pos
		p.parseTopDecl(f)
		if p.pos == before {
			p.errorAt(p.peek().Span, "unexpected token %s at top level", p.peek())
			p.syncToNextDecl()
		}
		p.skipNewlines()
	}
	return f
}

func (p *parser) parseTopDecl(f *File) {
	start := p.peek().Span
	export := false
	opaque := false
	pure := false

	if p.peek().Kind == KwExport {
		export = true
		p.next()
	}
	if p.peek().Kind == KwOpaque {
		opaque = true
		p.next()
	}
	if p.peek().Kind == KwPure {
		pure = true
		p.next()
	}

	switch p.peek().Kind {
	case KwProfile:
		if export || opaque || pure {
			p.errorAt(start, "profile directive does not accept export/opaque/pure modifiers")
		}
		pr := p.parseProfileDecl()
		if f.Profile != nil {
			p.errorAt(pr.Span, "duplicate profile directive")
		} else {
			f.Profile = pr
		}
	case KwImport:
		if export || opaque || pure {
			p.errorAt(start, "import directive does not accept export/opaque/pure modifiers")
		}
		f.Imports = append(f.Imports, p.parseImportDecl())
	case KwType:
		if pure {
			p.errorAt(start, "type declaration does not accept 'pure' modifier")
		}
		f.Types = append(f.Types, p.parseTypeAliasDecl(start, export, opaque))
	case KwRecord:
		if pure {
			p.errorAt(start, "record declaration does not accept 'pure' modifier")
		}
		f.Types = append(f.Types, p.parseRecordDecl(start, export, opaque))
	case KwChoice:
		if pure {
			p.errorAt(start, "choice declaration does not accept 'pure' modifier")
		}
		f.Types = append(f.Types, p.parseChoiceDecl(start, export, opaque))
	case KwArena:
		if pure {
			p.errorAt(start, "arena declaration does not accept 'pure' modifier")
		}
		f.Types = append(f.Types, p.parseArenaDecl(start, export, opaque))
	case KwFn, KwDecision:
		if opaque {
			p.errorAt(start, "function declaration does not accept 'opaque' modifier")
		}
		f.Functions = append(f.Functions, p.parseFuncDecl(start, export, pure))
	case KwEffect:
		if pure || opaque {
			p.errorAt(start, "effect declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Effects = append(f.Effects, p.parseEffectDecl(start))
	case KwStateMachine:
		if pure || opaque {
			p.errorAt(start, "state_machine declaration does not accept 'pure'/'opaque' modifiers")
		}
		sm := p.parseStateMachineDecl(start)
		if f.StateMachine != nil {
			p.errorAt(sm.Span, "duplicate state_machine declaration")
		} else {
			f.StateMachine = &sm
		}
	case KwActor:
		if pure || opaque {
			p.errorAt(start, "actor declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Actors = append(f.Actors, p.parseActorDecl(start, export))
	case KwSupervisor:
		if pure || opaque {
			p.errorAt(start, "supervisor declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Supervisors = append(f.Supervisors, p.parseSupervisorDecl(start, export))
	case KwService:
		if pure || opaque {
			p.errorAt(start, "service declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Services = append(f.Services, p.parseServiceDecl(start))
	case KwWorkflow:
		if pure || opaque {
			p.errorAt(start, "workflow declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Workflows = append(f.Workflows, p.parseWorkflowDecl(start))
	case KwStore:
		if pure || opaque {
			p.errorAt(start, "store declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Stores = append(f.Stores, p.parseStoreDecl(start))
	case KwProtocol:
		if pure || opaque {
			p.errorAt(start, "protocol declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Protocols = append(f.Protocols, p.parseProtocolDecl(start))
	case KwCLI:
		if pure || opaque {
			p.errorAt(start, "cli declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.CLIs = append(f.CLIs, p.parseCLIDecl(start))
	case KwClient:
		if pure || opaque {
			p.errorAt(start, "client declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Clients = append(f.Clients, p.parseClientDecl(start))
	case KwUI:
		if pure || opaque {
			p.errorAt(start, "ui declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.UIs = append(f.UIs, p.parseUIDecl(start))
	case KwGenerator:
		if pure || opaque {
			p.errorAt(start, "generator declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Generators = append(f.Generators, p.parseGeneratorDecl(start))
	case KwProperty:
		if pure || opaque {
			p.errorAt(start, "property declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Properties = append(f.Properties, p.parsePropertyDecl(start))
	case KwScenario:
		if pure || opaque {
			p.errorAt(start, "scenario declaration does not accept 'pure'/'opaque' modifiers")
		}
		f.Scenarios = append(f.Scenarios, p.parseScenarioDecl(start))
	default:
		p.errorAt(p.peek().Span, "unexpected top-level token %s", p.peek())
		p.syncToNextDecl()
	}
}

func (p *parser) parseProfileDecl() *ProfileDecl {
	start := p.next().Span // KwProfile
	pr := &ProfileDecl{Span: start}
	blockMode := false
	if p.peek().Kind == TokNewline {
		blockMode = true
		p.skipNewlines()
	}
	for p.peek().Kind != TokEOF {
		if blockMode {
			p.skipNewlines()
			if p.peek().Kind == KwEnd {
				endTok := p.next()
				pr.Span = spanJoin(start, endTok.Span)
				return pr
			}
		} else if p.peek().Kind == TokNewline {
			pr.Span = spanJoin(start, p.peekAt(-1).Span)
			return pr
		}
		k := p.peek()
		if k.Kind != TokIdent && k.Kind < KwFari {
			p.errorAt(k.Span, "unexpected token %s in profile directive", k)
			p.next()
			continue
		}
		p.next()
		switch k.Lexeme {
		case "name":
			if s, _, ok := p.parseString("profile name"); ok {
				pr.Name = s
			}
		case "max_loop_steps":
			if v, _, ok := p.parseUint64("max_loop_steps"); ok {
				pr.MaxLoopSteps = &v
			}
		case "max_alloc_bytes":
			if v, _, ok := p.parseUint64("max_alloc_bytes"); ok {
				pr.MaxAllocBytes = &v
			}
		case "max_call_depth":
			if iv, _, ok := p.parseBoundedInt("max_call_depth"); ok {
				pr.MaxCallDepth = &iv
			}
		case "max_type_nodes":
			if iv, _, ok := p.parseBoundedInt("max_type_nodes"); ok {
				pr.MaxTypeNodes = &iv
			}
		case "max_actors":
			if iv, _, ok := p.parseBoundedInt("max_actors"); ok {
				pr.MaxActors = &iv
			}
		case "max_pending_tickets":
			if iv, _, ok := p.parseBoundedInt("max_pending_tickets"); ok {
				pr.MaxPendingTickets = &iv
			}
		case "allow_float64":
			if b, _, ok := p.parseBool("allow_float64"); ok {
				pr.AllowFloat64 = &b
			}
		case "float_nan":
			if w, ok := p.expectFieldIdent("float_nan policy"); ok {
				pr.FloatNaN = ir.NaNPolicy(w.Lexeme)
			}
		case "float_inf":
			if w, ok := p.expectFieldIdent("float_inf policy"); ok {
				pr.FloatInf = ir.InfPolicy(w.Lexeme)
			}
		case "float_rounding":
			if w, ok := p.expectFieldIdent("float_rounding policy"); ok {
				pr.FloatRounding = ir.RoundingMode(w.Lexeme)
			}
		case "require_serializable_checkpoints":
			if b, _, ok := p.parseBool("require_serializable_checkpoints"); ok {
				pr.RequireSerializableCheckpoints = &b
			}
		default:
			p.errorAt(k.Span, "unknown profile setting %q", k.Lexeme)
		}
	}
	if blockMode {
		p.errorAt(p.peek().Span, "unterminated profile block (expected 'end')")
	}
	return pr
}

func (p *parser) parseImportDecl() ImportDecl {
	start := p.next().Span // KwImport
	mod, _, _ := p.parseString("import module")
	imp := ImportDecl{Module: mod, Span: start}
	for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF {
		if p.eatWord("interface") {
			if s, sp, ok := p.parseString("interface digest"); ok {
				imp.InterfaceDigest = s
				imp.Span = spanJoin(start, sp)
			}
		} else if p.eatWord("source") {
			if s, sp, ok := p.parseString("source digest"); ok {
				imp.SourceDigest = s
				imp.Span = spanJoin(start, sp)
			}
		} else {
			p.errorAt(p.peek().Span, "unexpected token %s in import directive", p.peek())
			p.next()
		}
	}
	return imp
}

func (p *parser) parseTypeParams() []string {
	if p.peek().Kind != TokLt {
		return nil
	}
	p.next() // <
	var params []string
	for p.peek().Kind != TokGt && p.peek().Kind != TokEOF {
		id, ok := p.expectIdent("type parameter")
		if !ok {
			break
		}
		params = append(params, id.Lexeme)
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	p.expectGt()
	return params
}

func (p *parser) parseTypeAliasDecl(start ir.Span, export, opaque bool) TypeDecl {
	p.next() // KwType
	nameTok, _ := p.expectIdent("type name")
	params := p.parseTypeParams()
	p.expect(TokAssign, "'='")
	body := p.parseType()
	endSp := nameTok.Span
	if body != nil {
		endSp = body.Span
	}
	return TypeDecl{
		Kind:   DeclAlias,
		Name:   nameTok.Lexeme,
		Export: export,
		Opaque: opaque,
		Params: params,
		Body:   body,
		Span:   spanJoin(start, endSp),
	}
}

// parseJSONForm reads the optional json "form" after the name of a record or
// choice. A field or variant can also be called json, but no string follows one.
func (p *parser) parseJSONForm(name, want string) string {
	if p.peekAt(1).Kind != TokString || !p.eatWord("json") {
		return ""
	}
	form, sp, ok := p.parseString("json form")
	if ok && form != want {
		p.errorAt(sp, "unknown json form %q for %s (only %q)", form, name, want)
	}
	return form
}

func (p *parser) parseRecordDecl(start ir.Span, export, opaque bool) TypeDecl {
	p.next() // KwRecord
	nameTok, _ := p.expectIdent("record name")
	params := p.parseTypeParams()
	form := p.parseJSONForm(nameTok.Lexeme, "closed")
	p.skipNewlines()
	var fields []FieldSpec
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		fName, ok := p.expectFieldIdent("record field name")
		if !ok {
			p.next()
			continue
		}
		p.expect(TokColon, "':'")
		fType := p.parseType()
		fs := FieldSpec{Name: fName.Lexeme, Type: fType, Span: fName.Span}
		if fType != nil {
			fs.Span = spanJoin(fName.Span, fType.Span)
		}
		for p.peek().Kind != TokNewline && p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
			if p.eatWord("json") {
				if jn, sp, ok := p.parseString("json field name"); ok {
					fs.JsonName = jn
					fs.Span = spanJoin(fs.Span, sp)
				}
			} else if p.eatWord("omit_if_missing") {
				fs.OmitIfMissing = true
				fs.Span = spanJoin(fs.Span, p.peekAt(-1).Span)
			} else {
				break
			}
		}
		fields = append(fields, fs)
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing record "+nameTok.Lexeme)
	return TypeDecl{
		Kind:     DeclRecord,
		Name:     nameTok.Lexeme,
		Export:   export,
		Opaque:   opaque,
		Params:   params,
		Fields:   fields,
		JSONForm: form,
		Span:     spanJoin(start, endTok.Span),
	}
}

func (p *parser) parseChoiceDecl(start ir.Span, export, opaque bool) TypeDecl {
	p.next() // KwChoice
	nameTok, _ := p.expectIdent("choice name")
	params := p.parseTypeParams()
	form := p.parseJSONForm(nameTok.Lexeme, "string")
	p.skipNewlines()
	var variants []VariantSpec
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		vStart := p.peek().Span
		var tag uint32
		if p.peek().Kind == TokAt {
			p.next()
			if p.eatWord("tag") {
				if tv, _, ok := p.parseUint32("variant tag"); ok {
					tag = tv
				}
			}
		}
		vName, ok := p.expectIdent("variant name")
		if !ok {
			p.next()
			continue
		}
		vs := VariantSpec{Name: vName.Lexeme, Tag: tag, Span: spanJoin(vStart, vName.Span)}
		if p.peek().Kind == TokLParen {
			p.next()
			for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
				fName, ok := p.expectFieldIdent("variant field name")
				if !ok {
					break
				}
				p.expect(TokColon, "':'")
				fType := p.parseType()
				fsp := fName.Span
				if fType != nil {
					fsp = spanJoin(fName.Span, fType.Span)
				}
				vs.Fields = append(vs.Fields, FieldSpec{Name: fName.Lexeme, Type: fType, Span: fsp})
				if p.peek().Kind == TokComma {
					p.next()
					continue
				}
				break
			}
			rp, _ := p.expect(TokRParen, "')'")
			vs.Span = spanJoin(vs.Span, rp.Span)
		}
		variants = append(variants, vs)
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing choice "+nameTok.Lexeme)
	return TypeDecl{
		Kind:     DeclChoice,
		Name:     nameTok.Lexeme,
		Export:   export,
		Opaque:   opaque,
		Params:   params,
		Variants: variants,
		JSONForm: form,
		Span:     spanJoin(start, endTok.Span),
	}
}

func (p *parser) parseArenaDecl(start ir.Span, export, opaque bool) TypeDecl {
	p.next() // KwArena
	nameTok, _ := p.expectIdent("arena name")
	p.expect(TokLt, "'<'")
	elem := p.parseType()
	p.expect(TokComma, "','")
	capVal, _, _ := p.parseUint64("arena capacity")
	gt := p.expectGt()
	return TypeDecl{
		Kind:      DeclArena,
		Name:      nameTok.Lexeme,
		Export:    export,
		Opaque:    opaque,
		ArenaElem: elem,
		ArenaMax:  capVal,
		Span:      spanJoin(start, gt.Span),
	}
}

func (p *parser) parseParams() []ParamSpec {
	p.expect(TokLParen, "'('")
	var params []ParamSpec
	for p.peek().Kind != TokRParen && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == TokRParen {
			break
		}
		pName, ok := p.expectFieldIdent("parameter name")
		if !ok {
			break
		}
		p.expect(TokColon, "':'")
		pt := p.parseType()
		psp := pName.Span
		if pt != nil {
			psp = spanJoin(pName.Span, pt.Span)
		}
		params = append(params, ParamSpec{Name: pName.Lexeme, Type: pt, Span: psp})
		p.skipNewlines()
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	p.skipNewlines()
	p.expect(TokRParen, "')'")
	return params
}

func (p *parser) parseEffectRowOpt() ([]string, bool) {
	if p.peek().Kind != KwRequires && p.peek().Kind != TokBang {
		return nil, false
	}
	p.next()
	p.expect(TokLBrace, "'{'")
	var effs []string
	for p.peek().Kind != TokRBrace && p.peek().Kind != TokEOF {
		tok, ok := p.expectFieldIdent("effect name")
		if !ok {
			break
		}
		effs = append(effs, tok.Lexeme)
		if p.peek().Kind == TokComma {
			p.next()
			continue
		}
		break
	}
	p.expect(TokRBrace, "'}'")
	return effs, true
}

func (p *parser) parseFuncDecl(start ir.Span, export, pure bool) FuncDecl {
	kw := p.next() // KwFn or KwDecision
	isDecision := kw.Kind == KwDecision
	nameTok, _ := p.expectIdent("function name")
	var params []ParamSpec
	if p.peek().Kind == TokLParen {
		params = p.parseParams()
	}
	var ret *TypeExpr
	if p.peek().Kind == TokArrow {
		p.next()
		ret = p.parseType()
	} else {
		ret = &TypeExpr{Name: "Unit", Span: nameTok.Span}
	}
	var effects []string
	var maxWork uint64
	for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF {
		if effs, ok := p.parseEffectRowOpt(); ok {
			if pure && len(effs) > 0 {
				p.errorAt(p.peekAt(-1).Span, "pure function %q cannot declare effects", nameTok.Lexeme)
			}
			effects = append(effects, effs...)
		} else if p.eatWord("max_work") {
			if v, _, ok := p.parseUint64("max_work"); ok {
				maxWork = v
			}
		} else if p.eatWord("budget") {
			bs := p.parseBudgetInline()
			if bs.MaxSteps > 0 {
				maxWork = bs.MaxSteps
			}
		} else {
			break
		}
	}
	p.skipNewlines()
	body := p.parseBlockUntil(KwEnd)
	endTok, _ := p.expect(KwEnd, "'end' closing function "+nameTok.Lexeme)
	return FuncDecl{
		Name:       nameTok.Lexeme,
		Export:     export,
		Pure:       pure || isDecision,
		IsDecision: isDecision,
		Params:     params,
		Return:     ret,
		Effects:    effects,
		MaxWork:    maxWork,
		Body:       body,
		Span:       spanJoin(start, endTok.Span),
	}
}

func (p *parser) parseBudgetInline() ir.BudgetSpec {
	bs := ir.BudgetSpec{Span: p.peek().Span}
	for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
		if p.eatWord("max_steps") {
			bs.MaxSteps, _, _ = p.parseUint64("max_steps")
		} else if p.eatWord("max_alloc_bytes") {
			bs.MaxAllocBytes, _, _ = p.parseUint64("max_alloc_bytes")
		} else if p.eatWord("max_calls") {
			bs.MaxCalls, _, _ = p.parseUint64("max_calls")
		} else if p.eatWord("max_output_bytes") {
			bs.MaxOutputBytes, _, _ = p.parseUint64("max_output_bytes")
		} else if p.eatWord("max_wall_time") {
			bs.MaxWallTimeMS, _, _ = p.parseDurationMS("max_wall_time")
		} else if p.eatWord("max_pending_tickets") {
			bs.MaxPendingTickets, _, _ = p.parseUint64("max_pending_tickets")
		} else {
			break
		}
	}
	return bs
}

func (p *parser) parseRetryInline() ir.RetryPolicy {
	rp := ir.RetryPolicy{Span: p.peek().Span}
	for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwDo && p.peek().Kind != KwEnd {
		if p.eatWord("max_attempts") {
			rp.MaxAttempts, _, _ = p.parseUint64("max_attempts")
		} else if p.eatWord("initial_backoff") {
			rp.InitialBackoffMS, _, _ = p.parseDurationMS("initial_backoff")
		} else if p.eatWord("max_backoff") {
			rp.MaxBackoffMS, _, _ = p.parseDurationMS("max_backoff")
		} else if p.eatWord("backoff") {
			if w, ok := p.expectFieldIdent("backoff kind"); ok {
				rp.Backoff = ir.BackoffKind(w.Lexeme)
			}
		} else if p.eatWord("idempotent_only") {
			rp.IdempotentOnly, _, _ = p.parseBool("idempotent_only")
		} else {
			break
		}
	}
	return rp
}

func (p *parser) parseEffectDecl(start ir.Span) EffectDecl {
	p.next() // KwEffect
	nameTok, _ := p.expectIdent("effect name")
	ed := EffectDecl{Name: nameTok.Lexeme, Kind: ir.EffAwait, Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "kind":
			if w, ok := p.expectFieldIdent("effect kind"); ok {
				ed.Kind = ir.EffectKind(w.Lexeme)
			}
		case "request":
			ed.RequestType = p.parseType()
		case "result":
			ed.ResultType = p.parseType()
		case "capability":
			ed.RequiredCapability, _, _ = p.parseString("capability")
		case "max_calls":
			ed.MaxCalls, _, _ = p.parseUint64("max_calls")
		case "max_request_bytes":
			ed.MaxRequestBytes, _, _ = p.parseUint64("max_request_bytes")
		case "max_result_bytes":
			ed.MaxResultBytes, _, _ = p.parseUint64("max_result_bytes")
		case "deadline":
			ed.DeadlineMS, _, _ = p.parseDurationMS("deadline")
		case "delivery":
			if w, ok := p.expectFieldIdent("delivery semantics"); ok {
				ed.Delivery = ir.DeliverySemantics(w.Lexeme)
			}
		case "idempotent":
			ed.Idempotent, _, _ = p.parseBool("idempotent")
		case "compensator", "compensating_effect":
			if w, ok := p.expectFieldIdent("compensating effect"); ok {
				ed.CompensatingEffect = w.Lexeme
			}
		case "retry":
			ed.Retry = p.parseRetryInline()
		default:
			p.errorAt(tok.Span, "unknown effect clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing effect "+ed.Name)
	ed.Span = spanJoin(start, endTok.Span)
	return ed
}

func (p *parser) parseCheckpointClause(start ir.Span) CheckpointDecl {
	ck := CheckpointDecl{Span: start, RequireExactPins: true}
	for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
		if p.eatWord("state") {
			ck.StateType = p.parseType()
		} else if p.eatWord("event") {
			ck.EventType = p.parseType()
		} else if p.eatWord("pending_tickets") {
			ck.PendingTicketsBound, _, _ = p.parseUint64("pending_tickets")
		} else if p.eatWord("require_exact_pins") {
			ck.RequireExactPins, _, _ = p.parseBool("require_exact_pins")
		} else {
			break
		}
	}
	// Optional indented sub-clauses (`counter ...`, `allow_migration ...`) terminated by `end` if `do` or `counter` block follows.
	if p.eatWord("do") {
		p.skipNewlines()
		for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
			p.skipNewlines()
			if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
				break
			}
			if p.eatWord("counter") {
				cn, _ := p.expectFieldIdent("counter name")
				p.expect(TokColon, "':'")
				ct := p.parseType()
				ck.Counters = append(ck.Counters, FieldSpec{Name: cn.Lexeme, Type: ct, Span: cn.Span})
			} else if p.eatWord("allow_migration") {
				if s, _, ok := p.parseString("migration ID"); ok {
					ck.AllowedMigrations = append(ck.AllowedMigrations, s)
				}
			} else {
				p.errorAt(p.peek().Span, "unexpected token %s in checkpoint block", p.peek())
				p.next()
			}
			p.skipNewlines()
		}
		endTok, _ := p.expect(KwEnd, "'end' closing checkpoint")
		ck.Span = spanJoin(start, endTok.Span)
	}
	return ck
}

func (p *parser) parseStateMachineDecl(start ir.Span) StateMachineDecl {
	p.next() // KwStateMachine
	sm := StateMachineDecl{Span: start}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "init":
			if w, ok := p.expectFieldIdent("init function"); ok {
				sm.InitFn = w.Lexeme
			}
		case "step":
			if w, ok := p.expectFieldIdent("step function"); ok {
				sm.StepFn = w.Lexeme
			}
		case "input":
			sm.InputType = p.parseType()
		case "state":
			sm.StateType = p.parseType()
		case "event":
			sm.EventType = p.parseType()
		case "reply":
			sm.ReplyType = p.parseType()
		case "budget":
			sm.Budget = p.parseBudgetInline()
		case "checkpoint":
			sm.Checkpoint = p.parseCheckpointClause(tok.Span)
		case "continuation":
			sm.Continuations = append(sm.Continuations, p.parseContinuationDecl(tok.Span))
		default:
			p.errorAt(tok.Span, "unknown state_machine clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing state_machine")
	sm.Span = spanJoin(start, endTok.Span)
	return sm
}

func (p *parser) parseContinuationDecl(start ir.Span) ContinuationDecl {
	idTok, _ := p.expectIdent("continuation ID")
	cd := ContinuationDecl{ID: idTok.Lexeme, Span: start}
	if p.eatWord("on") {
		if ef, ok := p.expectIdent("pending effect name"); ok {
			cd.PendingEffect = ef.Lexeme
		}
	}
	if p.peek().Kind == TokLParen {
		p.next()
		if p.peek().Kind != TokRParen {
			rn, _ := p.expectFieldIdent("resume parameter")
			cd.ResumeParam = rn.Lexeme
			p.expect(TokColon, "':'")
			cd.ResumeType = p.parseType()
		}
		p.expect(TokRParen, "')'")
	}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		if p.eatWord("capture") {
			cn, _ := p.expectFieldIdent("capture name")
			p.expect(TokColon, "':'")
			ct := p.parseType()
			cd.LiveCaptures = append(cd.LiveCaptures, FieldSpec{Name: cn.Lexeme, Type: ct, Span: cn.Span})
		} else if p.eatWord("body") {
			if p.peek().Kind == TokNewline {
				p.skipNewlines()
				cd.Body = p.parseBlockUntil(KwEnd)
				break
			}
			e := p.parseExpr()
			cd.Body = &BlockExpr{Tail: e, Span: e.ExprSpan()}
		} else {
			p.errorAt(p.peek().Span, "unexpected token %s in continuation %q", p.peek(), cd.ID)
			p.next()
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing continuation "+cd.ID)
	cd.Span = spanJoin(start, endTok.Span)
	return cd
}

func (p *parser) parseActorDecl(start ir.Span, export bool) ActorDecl {
	p.next() // KwActor
	nameTok, _ := p.expectIdent("actor name")
	ad := ActorDecl{
		Name:           nameTok.Lexeme,
		Export:         export,
		Backpressure:   ir.BackpressureReject,
		PerSenderOrder: true,
		Span:           start,
	}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		if effs, ok := p.parseEffectRowOpt(); ok {
			ad.Effects = append(ad.Effects, effs...)
			p.skipNewlines()
			continue
		}
		tok := p.next()
		switch tok.Lexeme {
		case "state":
			ad.StateType = p.parseType()
		case "init":
			ad.InitExpr = p.parseExpr()
		case "message":
			ad.MessageType = p.parseType()
		case "reply":
			ad.ReplyType = p.parseType()
		case "mailbox_limit":
			ad.MailboxLimit, _, _ = p.parseUint64("mailbox_limit")
		case "backpressure":
			if w, ok := p.expectFieldIdent("backpressure policy"); ok {
				ad.Backpressure = ir.BackpressurePolicy(w.Lexeme)
			}
		case "per_sender_order":
			ad.PerSenderOrder, _, _ = p.parseBool("per_sender_order")
		case "restart_epoch_pin":
			ad.RestartEpochPin, _, _ = p.parseBool("restart_epoch_pin")
		case "budget":
			ad.Budget = p.parseBudgetInline()
		case "on":
			hName, _ := p.expectFieldIdent("handler name")
			hd := ActorHandlerDecl{Name: hName.Lexeme, MessageName: hName.Lexeme, Span: tok.Span}
			if p.peek().Kind == TokLParen {
				p.next()
				if p.peek().Kind != TokRParen {
					pn, _ := p.expectFieldIdent("handler param")
					hd.ParamName = pn.Lexeme
					p.expect(TokColon, "':'")
					hd.ParamType = p.parseType()
				}
				p.expect(TokRParen, "')'")
			}
			if effs, ok := p.parseEffectRowOpt(); ok {
				hd.Effects = effs
			}
			p.skipNewlines()
			hd.Body = p.parseBlockUntil(KwEnd)
			hend, _ := p.expect(KwEnd, "'end' closing actor handler "+hd.Name)
			hd.Span = spanJoin(tok.Span, hend.Span)
			ad.Handlers = append(ad.Handlers, hd)
		default:
			p.errorAt(tok.Span, "unknown actor clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing actor "+ad.Name)
	ad.Span = spanJoin(start, endTok.Span)
	return ad
}

func (p *parser) parseSupervisorDecl(start ir.Span, export bool) SupervisorDecl {
	p.next() // KwSupervisor
	nameTok, _ := p.expectIdent("supervisor name")
	sd := SupervisorDecl{
		Name:                    nameTok.Lexeme,
		Export:                  export,
		Strategy:                ir.SuperviseOneForOne,
		EpochIncrementOnRestart: true,
		OnExhausted:             "escalate",
		Span:                    start,
	}
	p.skipNewlines()
	for p.peek().Kind != KwEnd && p.peek().Kind != TokEOF {
		p.skipNewlines()
		if p.peek().Kind == KwEnd || p.peek().Kind == TokEOF {
			break
		}
		tok := p.next()
		switch tok.Lexeme {
		case "strategy":
			if w, ok := p.expectFieldIdent("supervision strategy"); ok {
				sd.Strategy = ir.SupervisionStrategy(w.Lexeme)
			}
		case "max_restarts":
			sd.MaxRestarts, _, _ = p.parseUint64("max_restarts")
		case "window":
			sd.WindowMS, _, _ = p.parseDurationMS("window")
		case "epoch_increment", "epoch_increment_on_restart":
			sd.EpochIncrementOnRestart, _, _ = p.parseBool("epoch_increment")
		case "on_exhausted":
			if w, ok := p.expectFieldIdent("on_exhausted policy"); ok {
				sd.OnExhausted = w.Lexeme
			}
		case "child":
			cName, _ := p.expectFieldIdent("child name")
			ch := SupervisedChildDecl{Name: cName.Lexeme, Restart: ir.RestartTransient, Span: tok.Span}
			for p.peek().Kind != TokNewline && p.peek().Kind != TokEOF && p.peek().Kind != KwEnd {
				if p.eatWord("actor") {
					if a, ok := p.expectIdent("child actor"); ok {
						ch.Actor = a.Lexeme
					}
				} else if p.eatWord("restart") {
					if r, ok := p.expectFieldIdent("restart policy"); ok {
						ch.Restart = ir.RestartPolicy(r.Lexeme)
					}
				} else if p.eatWord("shutdown") {
					ch.ShutdownDeadlineMS, _, _ = p.parseDurationMS("shutdown")
				} else if p.eatWord("budget") {
					ch.BudgetShare = p.parseBudgetInline()
				} else {
					break
				}
			}
			ch.Span = spanJoin(tok.Span, p.peekAt(-1).Span)
			sd.Children = append(sd.Children, ch)
		default:
			p.errorAt(tok.Span, "unknown supervisor clause %q", tok.Lexeme)
		}
		p.skipNewlines()
	}
	endTok, _ := p.expect(KwEnd, "'end' closing supervisor "+sd.Name)
	sd.Span = spanJoin(start, endTok.Span)
	return sd
}
