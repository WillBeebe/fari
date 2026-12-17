package compiler

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// Actor programs have a checked setup phase, a sequence of nonblocking
// submissions and joins, and pure, total per-message reply handlers.
type actorProgram struct {
	trace          bool
	version        int
	memory         string
	memoryLine     int
	retain         int
	threadPools    []threadPool
	supervisors    []actorControl
	spawns         []actorSpawn
	handlers       []actorHandler
	hostHandlers   []actorHostHandler
	ladders        []actorLadder
	hedges         []*actorHedge
	hasActorRuling bool
	ops            []actorOp
}

type actorHostHandler struct {
	line       int
	role, kind string
}

type actorControl struct {
	line          int
	op, name, arg string
	limit         int
}

type actorSpawn struct {
	line                               int
	name, role, threadPool, supervisor string
	threads                            int
	poolSize                           int // 0 for singleton, >= 1 for pool spawn NAME[N]
}

type actorHandler struct {
	line              int
	role, kind, param string
	body              *reaction
}

type actorOpKind uint8

const (
	actorOpLegacy actorOpKind = iota // control, send, or singleton await
	actorOpGroupSend
	actorOpGroupAwait
	actorOpGroupTally
	actorOpBind
	actorOpExpect
	actorOpFail
	actorOpRest
	actorOpIf
	actorOpElse
	actorOpEnd
	actorOpHedgeCall
	actorOpRuling
)

type actorOp struct {
	line
	opKind                       actorOpKind
	control                      actorControl
	ticket, from, to, kind, bind string
	payload                      actorValue
	// Fari 2 pool and control-flow fields.
	awaitMode  string // "all", "any", "count"
	countExpr  *expr
	within     time.Duration
	bindExpr   *expr
	cond       *cond
	reason     *expr
	expectText string
	hedgeCall  *actorHedgeCall
	ruling     *actorRuling
}

type actorValue struct {
	ref    string
	tokens []uint16
}

type reaction struct {
	line
	kind                       string
	abstain                    bool
	value                      actorValue
	left, op, right, threshold string
	cond                       *cond // Fari 2 handler condition (nil for fari 1)
	yes, no                    *reaction
}

type actorBinding struct {
	owner string // non-empty for await bindings (only sender may reuse in $send)
	vkind valKind
}

var (
	actorSend      = regexp.MustCompile(`^([a-z][a-z0-9_]{0,63})\s*=\s*send\s+([a-z][a-z0-9_]{0,63})\s+to\s+([a-z][a-z0-9_]{0,63})\s+<(say|teach)>\s*(.+)$`)
	actorSendV2    = regexp.MustCompile(`^([a-z][a-z0-9_]{0,63})\s*=\s*send\s+(\S+)\s+to\s+(\S+)\s+<(say|teach)>\s*(.*)$`)
	actorReply     = regexp.MustCompile(`^reply\s+<(echo|which|refer)>\s*(.*)$`)
	actorAwait     = regexp.MustCompile(`^(?:([a-z][a-z0-9_]{0,63})\s*=\s*)?await\s+([a-z][a-z0-9_]{0,63})$`)
	actorAwaitV2   = regexp.MustCompile(`^(?:[a-z][a-z0-9_]{0,63}\s*=\s*)?await(?:\s|$)`)
	actorTallyV2   = regexp.MustCompile(`^(?:[a-z][a-z0-9_]{0,63}\s*=\s*)?tally(?:\s|$)`)
	actorThreshold = regexp.MustCompile(`^if\s+confident\s+(0(?:\.[0-9]{1,17})?|1(?:\.0{1,17})?)$`)
	indexedIdent   = regexp.MustCompile(`^([a-z][a-z0-9_]*)\[(0|[1-9][0-9]*)\]$`)
	actorAssign    = regexp.MustCompile(`^([a-z][a-z0-9_]{0,63})\s*=\s*(.+)$`)
)

func actorPayload(l line, v string, version int, lim limits.Limits) (actorValue, error) {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "$") {
		if !identifier.MatchString(v[1:]) {
			return actorValue{}, l.err("expected a message name after $")
		}
		return actorValue{ref: v[1:]}, nil
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		tokens, err := textSymbolsLimit(l, v[1:len(v)-1], lim.LiteralBytes)
		return actorValue{tokens: tokens}, err
	}
	if version >= 2 && len(v) > 0 && v[0] >= '0' && v[0] <= '9' {
		_, tokens, err := parseDecimal(l, v)
		return actorValue{tokens: tokens}, err
	}
	if version >= 2 {
		digits, err := parseGlyphsVersion(v, lim.FrameSymbols, version)
		if err != nil {
			return actorValue{}, l.err("%v", err)
		}
		return actorValue{tokens: digits}, nil
	}
	digits, err := notation.Parse(v)
	if err != nil {
		return actorValue{}, l.err("%v", err)
	}
	return actorValue{tokens: digits}, nil
}

func localWord(s string) bool    { return s == "observation" || s == "decision" }
func reservedWord(s string) bool { return localWord(s) || s == "previous" }

func (c *compiler) actorReserved(s string) bool {
	if c.version >= 2 {
		return fari2Reserved[s] || reservedWord(s) || (c.memory != "" && s == c.memory)
	}
	return reservedWord(s)
}

func (c *compiler) actorLimits() limits.Limits {
	if c.lim == (limits.Limits{}) {
		return limits.V0
	}
	return c.lim
}

func parseIndexedRef(raw string) (base string, idx int, isIndexed bool, ok bool) {
	if !strings.ContainsAny(raw, "[]") {
		return raw, 0, false, identifier.MatchString(raw)
	}
	m := indexedIdent.FindStringSubmatch(raw)
	if m == nil || len(raw) > 64 || !identifier.MatchString(m[1]) {
		return "", 0, true, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n < 0 {
		return "", 0, true, false
	}
	return m[1], n, true, true
}

func memberPool(ref string) string {
	base, _, isIdx, ok := parseIndexedRef(ref)
	if isIdx && ok {
		return base
	}
	return ""
}

func parseDuration(l line, raw string) (time.Duration, error) {
	suffixes := []struct {
		sfx  string
		unit time.Duration
	}{
		{"ms", time.Millisecond},
		{"s", time.Second},
		{"m", time.Minute},
		{"h", time.Hour},
		{"d", 24 * time.Hour},
	}
	for _, s := range suffixes {
		if numStr, ok := strings.CutSuffix(raw, s.sfx); ok {
			if numStr == "" {
				return 0, l.err("expected duration value before %q", s.sfx)
			}
			n, _, err := parseDecimal(l, numStr)
			if err != nil {
				return 0, l.err("invalid duration %q: %v", raw, err)
			}
			if n == 0 {
				return 0, l.err("within duration must be positive")
			}
			if n > uint64(math.MaxInt64)/uint64(s.unit) {
				return 0, l.err("within duration %q overflows", raw)
			}
			return time.Duration(n) * s.unit, nil
		}
	}
	return 0, l.err("expected duration with unit ms, s, m, h or d, got %q", raw)
}

func checkActorCmpKinds(l line, op string, lk, rk valKind) error {
	if op == "==" || op == "!=" {
		if lk != kindUntagged && rk != kindUntagged && lk != rk {
			return l.err("cannot compare %s with %s", lk, rk)
		}
		return nil
	}
	if lk == kindText || rk == kindText || lk == kindBool || rk == kindBool {
		return l.err("ordered comparison %s requires numeric operands", op)
	}
	if lk != kindUntagged && rk != kindUntagged && lk != rk {
		return l.err("cannot compare %s with %s", lk, rk)
	}
	return nil
}

type actorEP struct {
	c        *compiler
	line     line
	toks     []tok
	pos      int
	resolve  func(name string) (*expr, error)
	stat     func(kind, ticket string) (*expr, error)
	isTally  func(name string) bool
	isTicket func(name string) bool
}

func (p *actorEP) peek() tok {
	if p.pos >= len(p.toks) {
		return tok{kind: tokEOF}
	}
	return p.toks[p.pos]
}

func (p *actorEP) startsValueExpr(t tok) bool {
	switch t.kind {
	case tokGlyph, tokString, tokNum:
		return true
	case tokOp:
		return t.text == "(" || t.text == "-" || t.text == "+"
	case tokWord:
		switch t.text {
		case "replied", "members":
			return p.stat != nil
		case "count":
			return p.c.version >= 2
		case "true", "false":
			return p.c.version >= 2
		}
		return !fari2Reserved[t.text] && identifier.MatchString(t.text)
	}
	return false
}

func (p *actorEP) canBeAtom(t tok) bool {
	switch t.kind {
	case tokGlyph, tokString, tokNum:
		return true
	case tokWord:
		if p.c.version >= 2 && (t.text == "true" || t.text == "false") {
			return true
		}
		return !fari2Reserved[t.text] && identifier.MatchString(t.text)
	}
	return false
}

func (p *actorEP) parseAtom(ctxWord string) (*expr, error) {
	if !p.canBeAtom(p.peek()) {
		return nil, p.line.err("%s word must be a literal or name", ctxWord)
	}
	return p.parsePrimaryExpr()
}

func isLiteralZeroExpr(e *expr) bool {
	return e.kind == exprLit && !e.isStr && !e.isBool && len(e.tokens) == 1 && e.tokens[0] == 0
}

func (p *actorEP) parseValueExpr() (*expr, error) {
	return p.parseAddExpr()
}

func (p *actorEP) parseAddExpr() (*expr, error) {
	left, err := p.parseMulExpr()
	if err != nil {
		return nil, err
	}
	ep := exprParser{c: p.c, line: p.line}
	for p.c.version >= 2 && p.peek().kind == tokWord && (p.peek().text == "plus" || p.peek().text == "minus") {
		op := p.peek().text
		p.pos++
		right, err := p.parseMulExpr()
		if err != nil {
			return nil, err
		}
		vk, err := ep.checkBinKind(op, left.vkind, right.vkind)
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBin, op: op, vkind: vk, count: 16, left: left, right: right}
	}
	return left, nil
}

func (p *actorEP) parseMulExpr() (*expr, error) {
	left, err := p.parsePrimaryExpr()
	if err != nil {
		return nil, err
	}
	ep := exprParser{c: p.c, line: p.line}
	for p.c.version >= 2 && p.peek().kind == tokWord {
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
		vk, err := ep.checkBinKind(op, left.vkind, right.vkind)
		if err != nil {
			return nil, err
		}
		left = &expr{kind: exprBin, op: op, vkind: vk, count: 16, left: left, right: right}
	}
	return left, nil
}

func (p *actorEP) parsePrimaryExpr() (*expr, error) {
	t := p.peek()
	lim := p.c.actorLimits()
	switch t.kind {
	case tokOp:
		if t.text == "(" {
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
		if t.text == "-" || t.text == "+" {
			return nil, p.line.err("signed decimal literals are not supported")
		}
		return nil, p.line.err("unexpected %q in expression", t.text)
	case tokGlyph:
		p.pos++
		tokens, err := p.c.parseGlyphs(t.text, lim.FrameSymbols)
		if err != nil {
			return nil, p.line.err("%v", err)
		}
		return &expr{kind: exprLit, vkind: kindUntagged, count: len(tokens), tokens: tokens}, nil
	case tokString:
		p.pos++
		tokens, err := textSymbolsLimit(p.line, t.text, lim.LiteralBytes)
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
		if p.c.version >= 2 && (t.text == "true" || t.text == "false") {
			p.pos++
			bv := t.text == "true"
			tok := []uint16{0}
			if bv {
				tok = []uint16{1}
			}
			return &expr{kind: exprLit, vkind: kindBool, count: 1, tokens: tok, isBool: true, boolVal: bv}, nil
		}
		if p.c.version >= 2 && t.text == "count" {
			return p.parseCountExpr()
		}
		if (t.text == "replied" || t.text == "members") && p.stat != nil {
			p.pos++
			nt := p.peek()
			if nt.kind != tokWord || !identifier.MatchString(nt.text) {
				return nil, p.line.err("expected group ticket name after %s", t.text)
			}
			p.pos++
			return p.stat(t.text, nt.text)
		}
		e, err := p.resolve(t.text)
		if err != nil {
			return nil, err
		}
		p.pos++
		return e, nil
	default:
		return nil, p.line.err("expected value expression")
	}
}

func (p *actorEP) parseCountExpr() (*expr, error) {
	p.pos++ // consume "count"
	if p.peek().kind != tokWord || p.peek().text != "of" {
		return nil, p.line.err("expected 'of' after \"count\"")
	}
	p.pos++
	if p.isTally != nil && p.peek().kind == tokWord && p.isTally(p.peek().text) {
		tName := p.peek().text
		p.pos++
		var wordExpr *expr
		if p.startsValueExpr(p.peek()) {
			var err error
			wordExpr, err = p.parsePrimaryExpr()
			if err != nil {
				return nil, err
			}
		}
		return &expr{kind: exprCountTally, vkind: kindPlain, count: 16, name: tName, left: wordExpr}, nil
	}
	if p.isTicket != nil && p.peek().kind == tokWord && p.isTicket(p.peek().text) {
		return nil, p.line.err("count of requires a tally or word binding, not ticket %q", p.peek().text)
	}
	arg, err := p.parsePrimaryExpr()
	if err != nil {
		return nil, err
	}
	if arg.vkind.isNumeric() || arg.vkind == kindBool {
		return nil, p.line.err("count of cannot inspect %s", arg.vkind)
	}
	return &expr{kind: exprCountOf, vkind: kindPlain, count: 16, left: arg}, nil
}

func (p *actorEP) parseCond() (*cond, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokWord && p.peek().text == "or" {
		p.pos++
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &cond{kind: condOr, a: left, b: right}
	}
	return left, nil
}

func (p *actorEP) parseAnd() (*cond, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokWord && p.peek().text == "and" {
		p.pos++
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = &cond{kind: condAnd, a: left, b: right}
	}
	return left, nil
}

func (p *actorEP) parseNot() (*cond, error) {
	if p.peek().kind == tokWord && p.peek().text == "not" {
		p.pos++
		sub, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &cond{kind: condNot, a: sub}, nil
	}
	return p.parsePrimary()
}

func (p *actorEP) parsePrimary() (*cond, error) {
	t := p.peek()
	if t.kind == tokOp && t.text == "(" {
		saved := p.pos
		p.pos++
		if inner, err := p.parseCond(); err == nil && p.peek().kind == tokOp && p.peek().text == ")" {
			p.pos++
			if !isBinaryPredOp(p.peek()) {
				return inner, nil
			}
		}
		p.pos = saved
	}
	if t.kind == tokWord && t.text == "empty" {
		p.pos++
		v, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		return &cond{kind: condEmpty, left: v}, nil
	}
	if p.c.version >= 2 && t.kind == tokWord && (t.text == "quorum" || t.text == "majority" || t.text == "unanimous" || t.text == "veto") {
		p.pos++
		return p.parseVoteCond(t.text)
	}
	lhs, err := p.parseValueExpr()
	if err != nil {
		return nil, err
	}
	op := p.peek()
	if !isBinaryPredOp(op) {
		return nil, p.line.err("expected comparison operator")
	}
	p.pos++
	rhs, err := p.parseValueExpr()
	if err != nil {
		return nil, err
	}
	if err := checkActorCmpKinds(p.line, op.text, lhs.vkind, rhs.vkind); err != nil {
		return nil, err
	}
	return &cond{kind: condCmp, op: op.text, left: lhs, right: rhs}, nil
}

func (p *actorEP) parseVoteCond(kw string) (*cond, error) {
	if p.isTally == nil {
		return nil, p.line.err("%s is not valid inside a when handler", kw)
	}
	tt := p.peek()
	if tt.kind != tokWord || !identifier.MatchString(tt.text) {
		return nil, p.line.err("expected tally name after %s", kw)
	}
	if !p.isTally(tt.text) {
		return nil, p.line.err("%s requires a tally binding, got %q", kw, tt.text)
	}
	p.pos++
	switch kw {
	case "quorum":
		if p.peek().kind == tokEOF {
			return nil, p.line.err("quorum requires a threshold")
		}
		var wordExpr, thresh *expr
		var err error
		if p.canBeAtom(p.peek()) {
			saved := p.pos
			atom, aerr := p.parseAtom(kw)
			if aerr != nil {
				return nil, aerr
			}
			if p.startsValueExpr(p.peek()) {
				wordExpr = atom
				thresh, err = p.parseValueExpr()
			} else {
				p.pos = saved
				thresh, err = p.parseValueExpr()
			}
		} else {
			thresh, err = p.parseValueExpr()
		}
		if err != nil {
			return nil, err
		}
		if thresh.vkind != kindPlain && thresh.vkind != kindUntagged {
			return nil, p.line.err("quorum threshold requires plain number, got %s", thresh.vkind)
		}
		return &cond{kind: condVote, op: "quorum", setName: tt.text, left: wordExpr, right: thresh}, nil
	case "majority", "unanimous":
		wordExpr, err := p.parseAtom(kw)
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokWord || p.peek().text != "quorum" {
			return nil, p.line.err("%s requires a quorum clause", kw)
		}
		p.pos++
		thresh, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if thresh.vkind != kindPlain && thresh.vkind != kindUntagged {
			return nil, p.line.err("%s quorum threshold requires plain number, got %s", kw, thresh.vkind)
		}
		if isLiteralZeroExpr(thresh) {
			return nil, p.line.err("%s quorum must be at least 1", kw)
		}
		return &cond{kind: condVote, op: kw, setName: tt.text, left: wordExpr, right: thresh}, nil
	case "veto":
		wordExpr, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		return &cond{kind: condVote, op: "veto", setName: tt.text, left: wordExpr}, nil
	}
	return nil, p.line.err("unknown voting predicate %q", kw)
}

func (c *compiler) reaction(param string, depth int, owner line) (*reaction, error) {
	if len(c.lines) == 0 {
		return nil, owner.err("missing reply")
	}
	l := c.lines[0]
	c.lines = c.lines[1:]
	lim := c.actorLimits()
	r := &reaction{line: l}
	valid := func(word string) bool {
		if word == param || word == "previous" || (c.memory != "" && localWord(word)) {
			return true
		}
		return c.version >= 2 && word == "index"
	}
	resolveHandler := func(word string) (*expr, error) {
		if !valid(word) {
			if c.version >= 2 && fari2Reserved[word] {
				return nil, l.err("unexpected keyword %q in handler expression", word)
			}
			return nil, l.err("unknown handler word %q", word)
		}
		vk := kindUntagged
		if word == "index" {
			vk = kindPlain
		}
		return &expr{kind: exprIdent, vkind: vk, name: word}, nil
	}
	switch {
	case c.version >= 2 && l.text == "abstain":
		r.kind, r.abstain = "which", true
		return r, nil
	case c.version >= 2 && (strings.HasPrefix(l.text, "abstain ") || strings.HasPrefix(l.text, "abstain\t") || strings.HasPrefix(l.text, "abstain(")):
		return nil, l.err("abstain takes no arguments")
	case actorReply.MatchString(l.text):
		m := actorReply.FindStringSubmatch(l.text)
		v, err := actorPayload(l, m[2], c.version, lim)
		if err != nil {
			return nil, err
		}
		if v.ref != "" && !valid(v.ref) {
			return nil, l.err("unknown handler word %q", v.ref)
		}
		r.kind, r.value = m[1], v
		return r, nil
	case actorThreshold.MatchString(l.text):
		if c.memory == "" {
			return nil, l.err("confidence requires actor memory")
		}
		r.threshold = actorThreshold.FindStringSubmatch(l.text)[1]
	case c.version >= 2 && (strings.HasPrefix(l.text, "if ") || strings.HasPrefix(l.text, "if(")):
		rest := strings.TrimSpace(l.text[2:])
		toks, err := lexLine(l, rest)
		if err != nil {
			return nil, err
		}
		ep := &actorEP{c: c, line: l, toks: toks, resolve: resolveHandler}
		cd, err := ep.parseCond()
		if err != nil {
			return nil, err
		}
		if ep.peek().kind != tokEOF {
			return nil, l.err("unexpected %q in handler condition", ep.peek().text)
		}
		r.cond = cd
	case compare.MatchString(l.text) && strings.HasPrefix(l.text, "if"):
		m := compare.FindStringSubmatch(l.text)
		if !valid(m[2]) || !valid(m[4]) {
			return nil, l.err("unknown handler comparison word")
		}
		r.left, r.op, r.right = m[2], m[3], m[4]
	default:
		return nil, l.err("expected a reply or conditional reply")
	}
	if depth >= lim.HandlerDepth {
		if c.version == 1 {
			return nil, l.err("at most six nested conditions in a handler")
		}
		return nil, l.err("at most %d nested conditions in a handler", lim.HandlerDepth)
	}
	var err error
	r.yes, err = c.reaction(param, depth+1, l)
	if err != nil {
		return nil, err
	}
	if len(c.lines) == 0 || c.lines[0].text != "else" {
		return nil, l.err("every handler branch must reply, expected else")
	}
	c.lines = c.lines[1:]
	r.no, err = c.reaction(param, depth+1, l)
	if err != nil {
		return nil, err
	}
	if len(c.lines) == 0 || c.lines[0].text != "end" {
		return nil, l.err("missing end for conditional reply")
	}
	c.lines = c.lines[1:]
	return r, nil
}

func (c *compiler) parseSupervisor(l line, f []string) (actorControl, error) {
	lim := c.actorLimits()
	var ctl actorControl
	if (len(f) != 4 && (len(f) != 6 || f[2] != "under" || !identifier.MatchString(f[3]))) ||
		!identifier.MatchString(f[1]) || f[len(f)-2] != "restarts" {
		return ctl, l.err("expected supervisor NAME [under PARENT] restarts LIMIT")
	}
	if c.version >= 2 && c.actorReserved(f[1]) {
		return ctl, l.err("reserved supervisor name %q", f[1])
	}
	raw := f[len(f)-1]
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > lim.Restarts || strconv.Itoa(n) != raw {
		return ctl, l.err("expected a restart limit from 0 to %d", lim.Restarts)
	}
	ctl = actorControl{line: l.num, op: "supervisor", name: f[1], limit: n}
	if len(f) == 6 {
		ctl.arg = f[3]
	}
	return ctl, nil
}

func (c *compiler) parseSpawn(l line, f []string) (actorSpawn, error) {
	const usage = "expected spawn NAME [as ROLE] [threads N] [in POOL] [under SUPERVISOR]"
	lim := c.actorLimits()
	if len(f) < 2 {
		return actorSpawn{}, l.err(usage)
	}
	a := actorSpawn{line: l.num, threads: 1}
	errUsage := usage
	target := f[1]
	if strings.ContainsAny(target, "[]") {
		if c.version < 2 {
			return a, l.err("actor pools require fari 2")
		}
		errUsage = "expected spawn NAME[COUNT] [as ROLE] [threads N] [in POOL] [under SUPERVISOR]"
		m := indexedIdent.FindStringSubmatch(target)
		if m == nil || !identifier.MatchString(m[1]) {
			return a, l.err("%s", errUsage)
		}
		n, err := strconv.Atoi(m[2])
		if err != nil || n < 1 || n > lim.Actors {
			return a, l.err("pool size must be between 1 and %d", lim.Actors)
		}
		if len(fmt.Sprintf("%s[%d]", m[1], n-1)) > 64 {
			return a, l.err("pool member name %s[%d] exceeds 64 bytes", m[1], n-1)
		}
		a.name, a.poolSize = m[1], n
	} else {
		if !identifier.MatchString(target) {
			return a, l.err(usage)
		}
		a.name = target
	}
	a.role = a.name
	if err := c.parseSpawnOptions(l, f[2:], errUsage, lim, &a); err != nil {
		return actorSpawn{}, err
	}
	if c.version >= 2 && (c.actorReserved(a.name) || c.actorReserved(a.role)) {
		return a, l.err("reserved actor or role name")
	}
	return a, nil
}

type actorState struct {
	c                 *compiler
	lim               limits.Limits
	p                 actorProgram
	threadPools       map[string]int
	threadedRole      map[string]string
	totalThreads      int
	supervisors       map[string]bool
	actors            map[string]actorSpawn
	totalActors       int
	totalTickets      int
	paused            map[string]line
	migrated          map[string]bool
	handlers          map[string]bool
	hostHandlers      map[string]bool
	submitted         map[string]actorOp
	pending           map[string]bool
	awaitedGroup      map[string]bool
	bindings          map[string]actorBinding
	tallies           map[string]bool
	queued            map[string]int
	poolQueued        map[string]int
	ladders           map[string]actorLadder
	hedges            map[string]*actorHedge
	hedgeTicketOffset map[string]int
	hedgeCalls        int
	totalWork         uint64
	inRecourse        bool
	recourseRuling    bool
}

func (st *actorState) isGroupTicket(ticket string) bool {
	return st.submitted[ticket].opKind == actorOpGroupSend
}

func (st *actorState) resolveTopExpr(l line, word string) (*expr, error) {
	if word == "index" {
		return nil, l.err("index is only valid inside a when handler")
	}
	if st.tallies[word] {
		return nil, l.err("vote tally %q can only be used with quorum, majority, unanimous, veto, or count of", word)
	}
	if b, ok := st.bindings[word]; ok {
		return &expr{kind: exprIdent, vkind: b.vkind, name: word}, nil
	}
	if fari2Reserved[word] {
		return nil, l.err("unexpected keyword %q in expression", word)
	}
	return nil, l.err("unknown name %q", word)
}

func (st *actorState) resolveGroupStat(l line, kind, ticket string) (*expr, error) {
	call, ok := st.submitted[ticket]
	if !ok {
		return nil, l.err("unknown ticket %q in %s", ticket, kind)
	}
	if call.opKind != actorOpGroupSend {
		return nil, l.err("%s requires a group ticket, got singleton %q", kind, ticket)
	}
	if !st.awaitedGroup[ticket] {
		return nil, l.err("group ticket %q must be awaited before %s", ticket, kind)
	}
	return &expr{kind: exprIdent, vkind: kindPlain, count: 16, name: "@" + kind + ":" + ticket}, nil
}

func (st *actorState) newEP(l line, toks []tok) *actorEP {
	return &actorEP{
		c:    st.c,
		line: l,
		toks: toks,
		resolve: func(word string) (*expr, error) {
			return st.resolveTopExpr(l, word)
		},
		stat: func(kind, ticket string) (*expr, error) {
			return st.resolveGroupStat(l, kind, ticket)
		},
		isTally: func(name string) bool {
			return st.tallies[name]
		},
		isTicket: func(name string) bool {
			_, ok := st.submitted[name]
			return ok
		},
	}
}

func (st *actorState) resolveRef(l line, raw string) (name, base, role string, isPool bool, err error) {
	b, idx, isIdx, ok := parseIndexedRef(raw)
	if !ok {
		if st.c.version < 2 {
			return "", "", "", false, l.err("send requires distinct spawned actors")
		}
		return "", "", "", false, l.err("invalid actor reference %q", raw)
	}
	if isIdx {
		if st.c.version < 2 {
			return "", "", "", false, l.err("indexed pool members require fari 2")
		}
		sp, exists := st.actors[b]
		if !exists || sp.name == "" {
			return "", "", "", false, l.err("unknown pool %q", b)
		}
		if sp.poolSize == 0 {
			return "", "", "", false, l.err("cannot index singleton actor %q", b)
		}
		if idx < 0 || idx >= sp.poolSize {
			return "", "", "", false, l.err("pool index %d out of range for %s[%d]", idx, b, sp.poolSize)
		}
		return raw, b, sp.role, false, nil
	}
	sp, exists := st.actors[b]
	if !exists || sp.name == "" {
		return "", "", "", false, l.err("unknown actor %q", b)
	}
	return b, b, sp.role, sp.poolSize > 0, nil
}

func (st *actorState) hasPausedMember(pool string) (string, bool) {
	for m := range st.paused {
		if memberPool(m) == pool {
			return m, true
		}
	}
	return "", false
}

func (st *actorState) hasMigratedMember(pool string) (string, bool) {
	for m := range st.migrated {
		if memberPool(m) == pool {
			return m, true
		}
	}
	return "", false
}

func (st *actorState) checkFreshName(l line, name string) bool {
	if _, ok := st.submitted[name]; ok {
		return false
	}
	if _, ok := st.bindings[name]; ok {
		return false
	}
	if st.tallies[name] {
		return false
	}
	return !st.c.actorReserved(name)
}

func (st *actorState) parseBlock(inBranch bool) (stop string, err error) {
	c := st.c
	for len(c.lines) > 0 {
		l := c.lines[0]
		if inBranch && (l.text == "else" || l.text == "end") {
			c.lines = c.lines[1:]
			return l.text, nil
		}
		c.lines = c.lines[1:]
		f := strings.Fields(l.text)
		switch {
		case f[0] == "pool" && (len(f) < 2 || f[1] != "="):
			if st.inRecourse {
				return "", l.err("pool is not allowed inside hedge recourse")
			}
			if err := st.addThreadPool(inBranch, l, f); err != nil {
				return "", err
			}
		case f[0] == "supervisor" && (len(f) < 2 || f[1] != "="):
			if inBranch || len(st.p.spawns) != 0 {
				return "", l.err("declare supervisors before spawning actors")
			}
			ctl, err := c.parseSupervisor(l, f)
			if err != nil {
				return "", err
			}
			if st.supervisors[ctl.name] {
				return "", l.err("duplicate supervisor %q", ctl.name)
			}
			if st.threadPools[ctl.name] > 0 {
				return "", l.err("supervisor %q conflicts with thread pool", ctl.name)
			}
			if ctl.arg != "" && !st.supervisors[ctl.arg] {
				return "", l.err("unknown supervisor parent %q", ctl.arg)
			}
			st.supervisors[ctl.name] = true
			st.p.supervisors = append(st.p.supervisors, ctl)
		case len(f) > 1 && f[0] == "spawn" && f[1] != "=":
			if inBranch || len(st.p.ops) != 0 {
				return "", l.err("spawn actors before sending or changing actor state")
			}
			a, err := c.parseSpawn(l, f)
			if err != nil {
				return "", err
			}
			if st.actors[a.name].name != "" {
				return "", l.err("duplicate actor %q", a.name)
			}
			if st.supervisors[a.name] {
				return "", l.err("actor %q conflicts with supervisor", a.name)
			}
			if st.threadPools[a.name] > 0 {
				return "", l.err("actor %q conflicts with thread pool", a.name)
			}
			if st.ladders[a.name].name != "" || st.hedges[a.name] != nil {
				return "", l.err("actor %q conflicts with ladder or hedge", a.name)
			}
			if a.supervisor != "" && !st.supervisors[a.supervisor] {
				return "", l.err("unknown supervisor %q", a.supervisor)
			}
			if a.threads > 1 && a.supervisor != "" {
				return "", l.err("multithreaded actor %q cannot be supervised", a.name)
			}
			add := 1
			if a.poolSize > 0 {
				add = a.poolSize
			}
			if st.totalActors+add > st.lim.Actors {
				return "", l.err("at most %d actors", st.lim.Actors)
			}
			if err := st.checkSpawnThreads(l, a); err != nil {
				return "", err
			}
			st.totalActors += add
			st.actors[a.name] = a
			st.p.spawns = append(st.p.spawns, a)
		case len(f) > 1 && f[0] == "when" && f[1] != "=":
			if st.inRecourse {
				return "", l.err("when is not allowed inside hedge recourse")
			}
			if inBranch || len(st.p.ops) != 0 {
				return "", l.err("define handlers before sending")
			}
			isHost := c.version == 2 && len(f) == 5 && f[4] == "host"
			if c.version == 3 && len(f) == 5 && f[4] == "host" {
				return "", l.err("host-answered actor roles require fari 2")
			}
			if isHost {
				if !identifier.MatchString(f[1]) || f[2] != "receives" || (f[3] != "<say>" && f[3] != "<teach>") {
					return "", l.err("expected when ROLE receives <say> or <teach> as NAME")
				}
			} else if len(f) != 6 || !identifier.MatchString(f[1]) || f[2] != "receives" || (f[3] != "<say>" && f[3] != "<teach>") || f[4] != "as" || !identifier.MatchString(f[5]) || c.actorReserved(f[5]) {
				return "", l.err("expected when ROLE receives <say> or <teach> as NAME")
			}
			if c.version >= 2 && c.actorReserved(f[1]) {
				return "", l.err("reserved role name %q", f[1])
			}
			role, kind := f[1], strings.Trim(f[3], "<>")
			key := role + "/" + kind
			if st.handlers[key] {
				return "", l.err("duplicate handler for %s", key)
			}
			st.handlers[key] = true
			if isHost {
				st.hostHandlers[key] = true
				st.p.hostHandlers = append(st.p.hostHandlers, actorHostHandler{line: l.num, role: role, kind: kind})
				continue
			}
			param := f[5]
			body, err := c.reaction(param, 0, l)
			if err != nil {
				return "", err
			}
			if len(c.lines) == 0 || c.lines[0].text != "end" {
				return "", l.err("missing end for when")
			}
			c.lines = c.lines[1:]
			st.p.handlers = append(st.p.handlers, actorHandler{line: l.num, role: role, kind: kind, param: param, body: body})
		case len(f) > 1 && f[0] == "ladder" && !strings.HasPrefix(f[1], "="):
			if c.version != 2 {
				return "", l.err("ladder requires fari 2")
			}
			if err := st.parseLadder(inBranch, l, strings.TrimSpace(l.text[len("ladder"):])); err != nil {
				return "", err
			}
		case len(f) > 1 && f[0] == "hedge" && !strings.HasPrefix(f[1], "="):
			if c.version != 2 {
				return "", l.err("hedge requires fari 2")
			}
			if err := st.parseHedge(inBranch, l, strings.TrimSpace(l.text[len("hedge"):])); err != nil {
				return "", err
			}
		case (f[0] == "pause" || f[0] == "resume" || f[0] == "migrate") && (len(f) < 2 || f[1] != "="):
			if st.inRecourse {
				return "", l.err("%s is not allowed inside hedge recourse", f[0])
			}
			if err := st.parseControl(l, f); err != nil {
				return "", err
			}
		case c.version >= 2 && actorSendV2.MatchString(l.text):
			if st.inRecourse {
				return "", l.err("send is not allowed inside hedge recourse")
			}
			if err := st.parseSend(l, actorSendV2.FindStringSubmatch(l.text)); err != nil {
				return "", err
			}
		case c.version == 1 && actorSend.MatchString(l.text):
			if err := st.parseSend(l, actorSend.FindStringSubmatch(l.text)); err != nil {
				return "", err
			}
		case c.version >= 2 && actorAwaitV2.MatchString(l.text):
			if st.inRecourse {
				return "", l.err("await is not allowed inside hedge recourse")
			}
			if err := st.parseAwaitV2(l); err != nil {
				return "", err
			}
		case c.version >= 2 && actorTallyV2.MatchString(l.text):
			if st.inRecourse {
				return "", l.err("tally is not allowed inside hedge recourse")
			}
			if err := st.parseTally(l); err != nil {
				return "", err
			}
		case c.version >= 2 && (l.text == "abstain" || strings.HasPrefix(l.text, "abstain ") || strings.HasPrefix(l.text, "abstain\t") || strings.HasPrefix(l.text, "abstain(")):
			return "", l.err("abstain is only valid inside a when handler")
		case actorAwait.MatchString(l.text):
			if st.inRecourse {
				return "", l.err("await is not allowed inside hedge recourse")
			}
			if err := st.parseAwaitV1(l, actorAwait.FindStringSubmatch(l.text)); err != nil {
				return "", err
			}
		case c.version >= 2 && (f[0] == "expect" || strings.HasPrefix(l.text, "expect(")):
			if err := st.parseExpect(l); err != nil {
				return "", err
			}
		case c.version >= 2 && (f[0] == "if" || strings.HasPrefix(l.text, "if(")):
			if err := st.parseIf(l); err != nil {
				return "", err
			}
		case c.version >= 2 && f[0] == "fail":
			if err := st.parseFail(l); err != nil {
				return "", err
			}
		case c.version >= 2 && (f[0] == "grant" || f[0] == "deny" || f[0] == "defer" || f[0] == "escalate"):
			if err := st.parseActorRuling(l, f[0], l.text[len(f[0]):]); err != nil {
				return "", err
			}
		case c.version >= 2 && l.text == "rest":
			st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpRest})
		case c.version >= 2 && actorAssign.MatchString(l.text):
			m := actorAssign.FindStringSubmatch(l.text)
			if isCall, err := st.tryParseHedgeCall(l, m[1], m[2]); isCall {
				if err != nil {
					return "", err
				}
				continue
			}
			if err := st.parseBind(l, m); err != nil {
				return "", err
			}
		default:
			if c.version >= 2 {
				if isCall, err := st.tryParseHedgeCall(l, "", l.text); isCall {
					if err != nil {
						return "", err
					}
					continue
				}
			}
			return "", l.err("expected spawn, pool, supervisor, when, pause, resume, migrate, a named send or await")
		}
	}
	return "", nil
}

func (st *actorState) parseControl(l line, f []string) error {
	move := f[0] == "migrate"
	if (!move && len(f) != 2) || (move && (len(f) != 4 || f[2] != "to" || !identifier.MatchString(f[3]))) {
		return l.err("expected pause NAME, resume NAME or migrate NAME to DESTINATION")
	}
	if move && st.c.version >= 2 && st.c.actorReserved(f[3]) {
		return l.err("reserved destination name %q", f[3])
	}
	ctl := actorControl{op: f[0], name: f[1]}
	name, base, _, isPool, err := st.resolveRef(l, f[1])
	if err != nil {
		if st.c.version == 1 {
			return l.err("%s requires a spawned, supervised actor", ctl.op)
		}
		return err
	}
	if isPool {
		return l.err("cannot %s whole pool %q; address an individual member", ctl.op, name)
	}
	if st.actors[base].supervisor == "" {
		return l.err("%s requires a spawned, supervised actor", ctl.op)
	}
	if st.migrated[name] {
		return l.err("actor %q already migrated", name)
	}
	_, stopped := st.paused[name]
	if ctl.op == "pause" {
		if stopped {
			return l.err("actor %q already paused", name)
		}
		for ticket := range st.pending {
			call := st.submitted[ticket]
			if call.from == name || call.to == name || (call.opKind == actorOpGroupSend && call.to == base) {
				return l.err("cannot pause %s with outstanding tickets", name)
			}
		}
		st.paused[name] = l
	} else {
		if !stopped {
			return l.err("%s requires a paused actor", ctl.op)
		}
		delete(st.paused, name)
		if move {
			ctl.arg = f[3]
			st.migrated[name] = true
		}
	}
	st.p.ops = append(st.p.ops, actorOp{line: l, control: ctl})
	return nil
}

func (st *actorState) parseSend(l line, m []string) error {
	op := actorOp{line: l, ticket: m[1], kind: m[4]}
	if !st.checkFreshName(l, op.ticket) || st.conflictsWithHedgeTicket(op.ticket) {
		return l.err("duplicate or reserved ticket %q", op.ticket)
	}
	fromName, fromBase, _, fromPool, err := st.resolveRef(l, m[2])
	if err != nil {
		if st.c.version == 1 {
			return l.err("send requires distinct spawned actors")
		}
		return err
	}
	toName, toBase, toRole, toPool, err := st.resolveRef(l, m[3])
	if err != nil {
		if st.c.version == 1 {
			return l.err("send requires distinct spawned actors")
		}
		return err
	}
	if fromPool {
		return l.err("cannot send from pool %q; address an individual member", fromName)
	}
	if fromName == toName || (toPool && fromBase == toBase) {
		return l.err("send requires distinct spawned actors")
	}
	op.from, op.to = fromName, toName
	if _, ok := st.paused[op.from]; ok || st.migrated[op.from] {
		return l.err("cannot send from paused or migrated actor %q", op.from)
	}
	if toPool {
		if m, ok := st.hasPausedMember(toName); ok {
			return l.err("cannot send to pool %q while member %s is paused", toName, m)
		}
		if m, ok := st.hasMigratedMember(toName); ok {
			return l.err("cannot send to pool %q while member %s is migrated", toName, m)
		}
	}
	if !st.handlers[toRole+"/"+op.kind] {
		return l.err("no %s handler for %s", op.kind, op.to)
	}
	v, err := actorPayload(l, m[5], st.c.version, st.lim)
	if err != nil {
		return err
	}
	switch {
	case v.ref == "" && len(v.tokens) == 0:
		return l.err("empty request")
	case v.ref == "index" && st.c.version >= 2:
		return l.err("index is only valid inside a when handler")
	case localWord(v.ref):
		if st.p.memory == "" {
			return l.err("declare actor memory before sending a sensory word")
		}
	case v.ref != "":
		if st.tallies[v.ref] {
			return l.err("cannot pass vote tally %q as a wire word", v.ref)
		}
		b, ok := st.bindings[v.ref]
		if !ok || (b.owner != "" && b.owner != op.from) {
			return l.err("reply %q must have been awaited by %s", v.ref, op.from)
		}
	}
	if toPool {
		n := st.actors[toName].poolSize
		if len(fmt.Sprintf("%s[%d]", op.ticket, n-1)) > 64 {
			return l.err("group ticket name %s[%d] exceeds 64 bytes", op.ticket, n-1)
		}
		if st.totalTickets+n > st.lim.Tickets {
			return l.err("total actor tickets exceed %d", st.lim.Tickets)
		}
		nextPool := st.poolQueued[toName] + 1
		if nextPool > st.lim.MailboxDepth {
			return l.err("await a reply before exceeding %d outstanding messages to %s", st.lim.MailboxDepth, toName)
		}
		for mem, q := range st.queued {
			if q > 0 && memberPool(mem) == toName && nextPool+q > st.lim.MailboxDepth {
				return l.err("await a reply before exceeding %d outstanding messages to %s", st.lim.MailboxDepth, mem)
			}
		}
		st.poolQueued[toName] = nextPool
		st.totalTickets += n
		op.opKind = actorOpGroupSend
	} else {
		if st.c.version >= 2 && st.totalTickets+1 > st.lim.Tickets {
			return l.err("total actor tickets exceed %d", st.lim.Tickets)
		}
		baseQ := 0
		if p := memberPool(op.to); p != "" {
			baseQ = st.poolQueued[p]
		}
		if baseQ+st.queued[op.to]+1 > st.lim.MailboxDepth {
			return l.err("await a reply before exceeding %d outstanding messages to %s", st.lim.MailboxDepth, op.to)
		}
		st.queued[op.to]++
		st.totalTickets++
	}
	op.payload = v
	st.p.ops = append(st.p.ops, op)
	st.submitted[op.ticket] = op
	st.pending[op.ticket] = true
	return nil
}

func (st *actorState) parseAwaitV1(l line, m []string) error {
	bind, ticket := m[1], m[2]
	if !st.pending[ticket] {
		return l.err("unknown or consumed ticket %q", ticket)
	}
	call := st.submitted[ticket]
	if _, ok := st.paused[call.to]; ok {
		return l.err("cannot await a reply from paused actor %q", call.to)
	}
	if bind != "" {
		if !st.checkFreshName(l, bind) {
			return l.err("duplicate or reserved reply name %q", bind)
		}
		st.bindings[bind] = actorBinding{owner: call.from, vkind: kindUntagged}
	}
	st.queued[call.to]--
	delete(st.pending, ticket)
	st.p.ops = append(st.p.ops, actorOp{line: l, ticket: ticket, bind: bind})
	return nil
}

func (st *actorState) parseAwaitV2(l line) error {
	toks, err := lexLine(l, l.text)
	if err != nil {
		return err
	}
	pos := 0
	var bind string
	if len(toks) >= 2 && toks[1].kind == tokOp && toks[1].text == "=" {
		if toks[0].kind != tokWord || !identifier.MatchString(toks[0].text) {
			return l.err("expected reply name before '='")
		}
		bind = toks[0].text
		pos = 2
	}
	if pos >= len(toks) || toks[pos].kind != tokWord || toks[pos].text != "await" {
		return l.err("expected await")
	}
	pos++
	if pos >= len(toks) || toks[pos].kind != tokWord || !identifier.MatchString(toks[pos].text) {
		return l.err("expected ticket name after await")
	}
	ticket := toks[pos].text
	pos++
	if !st.pending[ticket] {
		return l.err("unknown or consumed ticket %q", ticket)
	}
	call := st.submitted[ticket]
	isGroup := call.opKind == actorOpGroupSend
	if !isGroup {
		if pos < len(toks) {
			return l.err("singleton ticket %q does not accept group await mode or within", ticket)
		}
		if _, ok := st.paused[call.to]; ok {
			return l.err("cannot await a reply from paused actor %q", call.to)
		}
		if bind != "" {
			if !st.checkFreshName(l, bind) {
				return l.err("duplicate or reserved reply name %q", bind)
			}
			st.bindings[bind] = actorBinding{owner: call.from, vkind: kindUntagged}
		}
		st.queued[call.to]--
		delete(st.pending, ticket)
		st.p.ops = append(st.p.ops, actorOp{line: l, ticket: ticket, bind: bind})
		return nil
	}
	if pos >= len(toks) || toks[pos].kind != tokWord {
		return l.err("group ticket %q requires await mode: all, any or count", ticket)
	}
	mode := toks[pos].text
	pos++
	var countExpr *expr
	vkind := kindUntagged
	switch mode {
	case "all", "any":
	case "count":
		ep := st.newEP(l, toks[pos:])
		ce, err := ep.parseValueExpr()
		if err != nil {
			return err
		}
		countExpr = ce
		pos += ep.pos
		vkind = kindPlain
	default:
		return l.err("group ticket %q requires await mode all, any or count, got %q", ticket, mode)
	}
	dur, pos, err := parseOptionalWithin(l, toks, pos, "group await")
	if err != nil {
		return err
	}
	within := dur
	if pos != len(toks) {
		return l.err("unexpected %q after group await", toks[pos].text)
	}
	if m, ok := st.hasPausedMember(call.to); ok {
		return l.err("cannot await group %q while member %s is paused", ticket, m)
	}
	if bind != "" {
		if !st.checkFreshName(l, bind) {
			return l.err("duplicate or reserved reply name %q", bind)
		}
		st.bindings[bind] = actorBinding{owner: call.from, vkind: vkind}
	}
	st.poolQueued[call.to]--
	delete(st.pending, ticket)
	st.awaitedGroup[ticket] = true
	st.p.ops = append(st.p.ops, actorOp{
		line:      l,
		opKind:    actorOpGroupAwait,
		ticket:    ticket,
		bind:      bind,
		awaitMode: mode,
		countExpr: countExpr,
		within:    within,
	})
	return nil
}

func (st *actorState) parseTally(l line) error {
	toks, err := lexLine(l, l.text)
	if err != nil {
		return err
	}
	if len(toks) < 2 || toks[1].kind != tokOp || toks[1].text != "=" {
		return l.err("tally must bind a name: IDENT = tally TICKET [within DURATION]")
	}
	if toks[0].kind != tokWord || !identifier.MatchString(toks[0].text) {
		return l.err("expected tally name before '='")
	}
	bind := toks[0].text
	if !st.checkFreshName(l, bind) {
		return l.err("duplicate or reserved tally name %q", bind)
	}
	pos := 2
	if pos >= len(toks) || toks[pos].kind != tokWord || toks[pos].text != "tally" {
		return l.err("expected tally")
	}
	pos++
	if pos >= len(toks) || toks[pos].kind != tokWord || !identifier.MatchString(toks[pos].text) {
		return l.err("expected ticket name after tally")
	}
	ticket := toks[pos].text
	pos++
	if !st.pending[ticket] {
		return l.err("unknown or consumed ticket %q", ticket)
	}
	call := st.submitted[ticket]
	if call.opKind != actorOpGroupSend {
		return l.err("tally requires a group ticket, got singleton %q", ticket)
	}
	within, pos, err := parseOptionalWithin(l, toks, pos, "tally")
	if err != nil {
		return err
	}
	if pos != len(toks) {
		return l.err("unexpected %q after tally", toks[pos].text)
	}
	if m, ok := st.hasPausedMember(call.to); ok {
		return l.err("cannot await group %q while member %s is paused", ticket, m)
	}
	st.poolQueued[call.to]--
	delete(st.pending, ticket)
	st.awaitedGroup[ticket] = true
	st.tallies[bind] = true
	st.p.ops = append(st.p.ops, actorOp{
		line:   l,
		opKind: actorOpGroupTally,
		ticket: ticket,
		bind:   bind,
		within: within,
	})
	return nil
}

func parseOptionalWithin(l line, toks []tok, pos int, what string) (time.Duration, int, error) {
	if pos >= len(toks) {
		return 0, pos, nil
	}
	if toks[pos].kind != tokWord || toks[pos].text != "within" || pos+1 >= len(toks) {
		return 0, pos, l.err("expected optional 'within DURATION' after %s", what)
	}
	if toks[pos+1].kind != tokNum {
		return 0, pos, l.err("expected duration after within")
	}
	dur, err := parseDuration(l, toks[pos+1].text)
	if err != nil {
		return 0, pos, err
	}
	return dur, pos + 2, nil
}

func (st *actorState) parseExpect(l line) error {
	restStr := strings.TrimSpace(l.text[len("expect"):])
	rest, err := lexLine(l, restStr)
	if err != nil {
		return err
	}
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
				return l.err("duplicate 'because' in expect")
			}
			becauseIdx = i
		}
	}
	condToks := rest
	var reason *expr
	expectText := l.text
	if becauseIdx >= 0 {
		condToks = rest[:becauseIdx]
		if becauseIdx+1 >= len(rest) {
			return l.err("expected message expression after 'because'")
		}
		rep := st.newEP(l, rest[becauseIdx+1:])
		reason, err = rep.parseValueExpr()
		if err != nil {
			return err
		}
		if rep.peek().kind != tokEOF {
			return l.err("unexpected %q after expect reason", rep.peek().text)
		}
		if idx := findTopLevelBecause(l.text); idx > 0 {
			expectText = strings.TrimSpace(l.text[:idx])
		}
	}
	ep := st.newEP(l, condToks)
	cd, err := ep.parseCond()
	if err != nil {
		return err
	}
	if ep.peek().kind != tokEOF {
		return l.err("unexpected %q in expect condition", ep.peek().text)
	}
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpExpect, cond: cd, reason: reason, expectText: expectText})
	return nil
}

func (st *actorState) parseFail(l line) error {
	restStr := strings.TrimSpace(l.text[len("fail"):])
	toks, err := lexLine(l, restStr)
	if err != nil {
		return err
	}
	ep := st.newEP(l, toks)
	msg, err := ep.parseValueExpr()
	if err != nil {
		return err
	}
	if ep.peek().kind != tokEOF {
		return l.err("unexpected %q in fail message", ep.peek().text)
	}
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpFail, reason: msg})
	return nil
}

func (st *actorState) parseBind(l line, m []string) error {
	name, rhs := m[1], strings.TrimSpace(m[2])
	if strings.HasPrefix(rhs, "send ") || rhs == "send" || strings.HasPrefix(rhs, "await ") || rhs == "await" {
		return l.err("invalid send or await statement")
	}
	if !st.checkFreshName(l, name) {
		return l.err("duplicate or reserved name %q", name)
	}
	toks, err := lexLine(l, rhs)
	if err != nil {
		return err
	}
	ep := st.newEP(l, toks)
	e, err := ep.parseValueExpr()
	if err != nil {
		return err
	}
	if ep.peek().kind != tokEOF {
		return l.err("unexpected %q in binding", ep.peek().text)
	}
	owner := ""
	if e.kind == exprIdent {
		if b, ok := st.bindings[e.name]; ok {
			owner = b.owner
		}
	}
	st.bindings[name] = actorBinding{owner: owner, vkind: e.vkind}
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpBind, bind: name, bindExpr: e})
	return nil
}

func (st *actorState) parseIf(l line) error {
	restStr := strings.TrimSpace(l.text[2:])
	toks, err := lexLine(l, restStr)
	if err != nil {
		return err
	}
	ep := st.newEP(l, toks)
	cd, err := ep.parseCond()
	if err != nil {
		return err
	}
	if ep.peek().kind != tokEOF {
		return l.err("unexpected %q in if condition", ep.peek().text)
	}
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpIf, cond: cd})

	prePending := maps.Clone(st.pending)
	preAwaited := maps.Clone(st.awaitedGroup)
	prePaused := maps.Clone(st.paused)
	preMigrated := maps.Clone(st.migrated)
	preQueued := maps.Clone(st.queued)
	prePoolQueued := maps.Clone(st.poolQueued)
	preBindings := maps.Clone(st.bindings)
	preTallies := maps.Clone(st.tallies)

	checkNoLocalPending := func() error {
		for _, ticket := range slices.Sorted(maps.Keys(st.pending)) {
			if !prePending[ticket] {
				return st.submitted[ticket].err("missing await for %s before leaving branch", ticket)
			}
		}
		return nil
	}

	stop, err := st.parseBlock(true)
	if err != nil {
		return err
	}
	if stop == "" {
		return l.err("missing end for if")
	}
	if err := checkNoLocalPending(); err != nil {
		return err
	}
	thenPending := maps.Clone(st.pending)
	thenAwaited := maps.Clone(st.awaitedGroup)
	thenPaused := maps.Clone(st.paused)
	thenMigrated := maps.Clone(st.migrated)

	if stop == "else" {
		st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpElse})
		st.pending = maps.Clone(prePending)
		st.awaitedGroup = maps.Clone(preAwaited)
		st.paused = maps.Clone(prePaused)
		st.migrated = maps.Clone(preMigrated)
		st.queued = maps.Clone(preQueued)
		st.poolQueued = maps.Clone(prePoolQueued)
		st.bindings = maps.Clone(preBindings)
		st.tallies = maps.Clone(preTallies)

		stop2, err := st.parseBlock(true)
		if err != nil {
			return err
		}
		if stop2 != "end" {
			return l.err("missing end for if")
		}
		if err := checkNoLocalPending(); err != nil {
			return err
		}
		if !maps.Equal(thenPending, st.pending) {
			return l.err("if and else branches must await the same outer tickets")
		}
		if !sameKeys(thenPaused, st.paused) || !maps.Equal(thenMigrated, st.migrated) {
			return l.err("if and else branches must leave the same actors paused and migrated")
		}
		for t := range st.awaitedGroup {
			if !thenAwaited[t] {
				delete(st.awaitedGroup, t)
			}
		}
	} else {
		if !maps.Equal(thenPending, prePending) {
			return l.err("outer ticket cannot be awaited in only one branch of if")
		}
		if !sameKeys(thenPaused, prePaused) || !maps.Equal(thenMigrated, preMigrated) {
			return l.err("actor pause/migrate state cannot change in only one branch of if")
		}
		st.awaitedGroup = preAwaited
	}
	st.bindings = preBindings
	st.tallies = preTallies
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpEnd})
	return nil
}

func sameKeys[K comparable, V any](a, b map[K]V) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func (c *compiler) actors(digest, source string) (*Sources, error) {
	p, err := c.checkedActors()
	if err != nil {
		return nil, err
	}
	return emitActors(digest, source, *p)
}

func (c *compiler) checkedActors() (*actorProgram, error) {
	st := &actorState{
		c:            c,
		lim:          c.actorLimits(),
		p:            actorProgram{version: c.version, memory: c.memory, trace: c.trace},
		threadPools:  map[string]int{},
		threadedRole: map[string]string{},
		supervisors:  map[string]bool{},
		actors:       map[string]actorSpawn{},
		paused:       map[string]line{},
		migrated:     map[string]bool{},
		handlers:     map[string]bool{},
		hostHandlers: map[string]bool{},
		submitted:    map[string]actorOp{},
		pending:      map[string]bool{},
		awaitedGroup: map[string]bool{},
		bindings:     map[string]actorBinding{},
		tallies:      map[string]bool{},
		queued:       map[string]int{},
		poolQueued:   map[string]int{},
	}
	if st.p.memory != "" {
		st.p.memoryLine = c.ir[0].num
		st.p.retain = c.ir[0].count
	}
	if _, err := st.parseBlock(false); err != nil {
		return nil, err
	}
	if err := st.validateHedges(); err != nil {
		return nil, err
	}
	for _, h := range st.p.handlers {
		if owner := st.threadedRole[h.role]; owner != "" && usesPrevious(h.body) {
			return nil, h.body.err("handler for %s cannot read previous when used by multithreaded actor %q", h.role, owner)
		}
	}
	for _, a := range st.p.spawns {
		if l, ok := st.paused[a.name]; ok {
			return nil, l.err("actor %q still paused at end of program", a.name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(st.paused)) {
		return nil, st.paused[name].err("actor %q still paused at end of program", name)
	}
	if len(st.submitted) == 0 && st.hedgeCalls == 0 {
		return nil, fmt.Errorf("actor program requires at least one send")
	}
	for _, op := range st.p.ops {
		if op.ticket != "" && st.pending[op.ticket] {
			return nil, op.err("missing await for %s", op.ticket)
		}
	}
	return &st.p, nil
}
