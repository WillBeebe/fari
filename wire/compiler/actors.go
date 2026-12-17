package compiler

import (
	"errors"
	"maps"
	"math"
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
	boolFalseTokens = []uint16{0}
	boolTrueTokens  = []uint16{1}
)

var durationSuffixes = [...]struct {
	sfx  string
	unit time.Duration
}{
	{"ms", time.Millisecond},
	{"s", time.Second},
	{"m", time.Minute},
	{"h", time.Hour},
	{"d", 24 * time.Hour},
}

func scanIdent64(s string, pos int) (string, int, bool) {
	id, next, ok := scanLowerIdent(s, pos)
	if !ok || len(id) > 64 {
		return "", pos, false
	}
	return id, next, true
}

func scanIdentEq(s string) (name string, rhsPos int, ok bool) {
	name, pos, ok := scanIdent64(s, 0)
	if !ok {
		return "", 0, false
	}
	pos, _ = skipRegexSpaces(s, pos)
	if pos >= len(s) || s[pos] != '=' {
		return "", 0, false
	}
	rhsPos, _ = skipRegexSpaces(s, pos+1)
	return name, rhsPos, true
}

func parseNonNegInt(raw string, max int) (int, bool) {
	if max < 0 || raw == "" || (len(raw) > 1 && raw[0] == '0') {
		return 0, false
	}
	n := 0
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		d := int(c - '0')
		if d > max || n > (max-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

func scanIndexedIdent(raw string) (base, idxStr string, ok bool) {
	var pos int
	base, pos, ok = scanIdent64(raw, 0)
	if !ok || pos+2 >= len(raw) || raw[pos] != '[' || raw[len(raw)-1] != ']' {
		return "", "", false
	}
	idxStr = raw[pos+1 : len(raw)-1]
	if len(idxStr) == 0 || (len(idxStr) > 1 && idxStr[0] == '0') {
		return "", "", false
	}
	for i := 0; i < len(idxStr); i++ {
		if idxStr[i] < '0' || idxStr[i] > '9' {
			return "", "", false
		}
	}
	return base, idxStr, true
}

func decimalDigits(n int) int {
	d := 1
	for n >= 10 {
		n /= 10
		d++
	}
	return d
}

func scanActorEndpoint(s string, pos int, v2 bool) (string, int, bool) {
	if !v2 {
		return scanIdent64(s, pos)
	}
	start := pos
	for pos < len(s) && !isRegexSpace(s[pos]) {
		pos++
	}
	if pos == start {
		return "", pos, false
	}
	return s[start:pos], pos, true
}

func splitFieldsInto(buf *[10]string, first, rest string) []string {
	f := append(buf[:0], first)
	for rem := rest; rem != ""; {
		var tok string
		tok, rem = splitFirstField(rem)
		f = append(f, tok)
	}
	return f
}

func cloneNonEmpty[M ~map[K]V, K comparable, V any](m M) M {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

func parseActorReply(s string) (kind, payload string, ok bool) {
	if !strings.HasPrefix(s, "reply") {
		return "", "", false
	}
	pos, hasSpace := skipRegexSpaces(s, len("reply"))
	if !hasSpace || pos >= len(s) || s[pos] != '<' {
		return "", "", false
	}
	switch {
	case strings.HasPrefix(s[pos:], "<echo>"):
		kind = "echo"
		pos += len("<echo>")
	case strings.HasPrefix(s[pos:], "<which>"):
		kind = "which"
		pos += len("<which>")
	case strings.HasPrefix(s[pos:], "<refer>"):
		kind = "refer"
		pos += len("<refer>")
	default:
		return "", "", false
	}
	pos, _ = skipRegexSpaces(s, pos)
	return kind, s[pos:], true
}

func parseActorThreshold(s string) (string, bool) {
	if !strings.HasPrefix(s, "if") {
		return "", false
	}
	pos, hasSpace := skipRegexSpaces(s, len("if"))
	if !hasSpace || !strings.HasPrefix(s[pos:], "confident") {
		return "", false
	}
	pos, hasSpace = skipRegexSpaces(s, pos+len("confident"))
	if !hasSpace {
		return "", false
	}
	thresh, endPos, ok := scanThreshold(s, pos)
	if !ok || endPos != len(s) {
		return "", false
	}
	return thresh, true
}

func parseActorSend(s string, v2 bool) (ticket, from, to, kind, payload string, ok bool) {
	ticket, pos, ok := scanIdentEq(s)
	if !ok || !strings.HasPrefix(s[pos:], "send") {
		return "", "", "", "", "", false
	}
	var hasSpace bool
	pos, hasSpace = skipRegexSpaces(s, pos+len("send"))
	if !hasSpace {
		return "", "", "", "", "", false
	}
	from, pos, ok = scanActorEndpoint(s, pos, v2)
	if !ok {
		return "", "", "", "", "", false
	}
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace || !strings.HasPrefix(s[pos:], "to") {
		return "", "", "", "", "", false
	}
	pos, hasSpace = skipRegexSpaces(s, pos+len("to"))
	if !hasSpace {
		return "", "", "", "", "", false
	}
	to, pos, ok = scanActorEndpoint(s, pos, v2)
	if !ok {
		return "", "", "", "", "", false
	}
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace {
		return "", "", "", "", "", false
	}
	switch {
	case strings.HasPrefix(s[pos:], "<say>"):
		kind = "say"
		pos += len("<say>")
	case strings.HasPrefix(s[pos:], "<teach>"):
		kind = "teach"
		pos += len("<teach>")
	default:
		return "", "", "", "", "", false
	}
	pos, _ = skipRegexSpaces(s, pos)
	if !v2 && pos >= len(s) {
		return "", "", "", "", "", false
	}
	return ticket, from, to, kind, s[pos:], true
}

func hasIdentEqKeyword(s, kw string) bool {
	if strings.HasPrefix(s, kw) && (len(s) == len(kw) || isRegexSpace(s[len(kw)])) {
		return true
	}
	_, pos, ok := scanIdentEq(s)
	if !ok {
		return false
	}
	return strings.HasPrefix(s[pos:], kw) && (pos+len(kw) == len(s) || isRegexSpace(s[pos+len(kw)]))
}

func parseActorAwaitV1(s string) (bind, ticket string, ok bool) {
	var pos int
	if w, rhsPos, eq := scanIdentEq(s); eq {
		bind = w
		if !strings.HasPrefix(s[rhsPos:], "await") {
			return "", "", false
		}
		pos = rhsPos + len("await")
	} else {
		w, endPos, okIdent := scanIdent64(s, 0)
		if !okIdent || w != "await" {
			return "", "", false
		}
		pos = endPos
	}
	var hasSpace bool
	pos, hasSpace = skipRegexSpaces(s, pos)
	if !hasSpace {
		return "", "", false
	}
	ticket, pos, ok = scanIdent64(s, pos)
	if !ok || pos != len(s) {
		return "", "", false
	}
	return bind, ticket, true
}

func parseActorAssign(s string) (name, rhs string, ok bool) {
	name, pos, ok := scanIdentEq(s)
	if !ok || pos >= len(s) {
		return "", "", false
	}
	return name, s[pos:], true
}

func actorPayload(l line, v string, version int, lim *limits.Limits) (actorValue, error) {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "$") {
		if !isIdent(v[1:]) {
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

func (c *compiler) actorLimits() *limits.Limits {
	if c.lim.SourceBytes == 0 && c.lim == (limits.Limits{}) {
		return &limits.V0
	}
	return &c.lim
}

func parseIndexedRef(raw string) (base string, idx int, isIndexed bool, ok bool) {
	base, pos, ok := scanLowerIdent(raw, 0)
	if ok && pos == len(raw) {
		return raw, 0, false, len(raw) <= 64
	}
	if !ok || len(base) > 64 || len(raw) > 64 || pos+2 >= len(raw) || raw[pos] != '[' || raw[len(raw)-1] != ']' {
		return "", 0, strings.ContainsAny(raw, "[]"), false
	}
	n, idxOK := parseNonNegInt(raw[pos+1:len(raw)-1], math.MaxInt)
	if !idxOK {
		return "", 0, true, false
	}
	return base, n, true, true
}

func memberPool(ref string) string {
	if strings.IndexByte(ref, '[') < 0 {
		return ""
	}
	base, _, isIdx, ok := parseIndexedRef(ref)
	if isIdx && ok {
		return base
	}
	return ""
}

func parseDuration(l line, raw string) (time.Duration, error) {
	for _, s := range durationSuffixes {
		if numStr, ok := strings.CutSuffix(raw, s.sfx); ok {
			if numStr == "" {
				return 0, l.err("expected duration value before %q", s.sfx)
			}
			n, err := parseDecimalUint64(l, numStr)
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
	c            *compiler
	st           *actorState
	handlerParam string
	line         line
	toks         []tok
	pos          int
}

func (p *actorEP) hasStat() bool { return p.st != nil }

func (p *actorEP) resolve(word string) (*expr, error) {
	if p.st != nil {
		return p.st.resolveTopExpr(p.line, word)
	}
	return p.c.resolveHandlerExpr(p.line, p.handlerParam, word)
}

func (p *actorEP) stat(kind, ticket string) (*expr, error) {
	return p.st.resolveGroupStat(p.line, kind, ticket)
}

func (p *actorEP) isTally(name string) bool {
	return p.st != nil && p.st.tallies[name]
}

func (p *actorEP) isTicket(name string) bool {
	if p.st == nil {
		return false
	}
	_, ok := p.st.submitted[name]
	return ok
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
			return p.hasStat()
		case "count":
			return p.c.version >= 2
		case "true", "false":
			return p.c.version >= 2
		}
		return !fari2Reserved[t.text] && isIdent(t.text)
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
		return !fari2Reserved[t.text] && isIdent(t.text)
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
			tok := boolFalseTokens
			if bv {
				tok = boolTrueTokens
			}
			return &expr{kind: exprLit, vkind: kindBool, count: 1, tokens: tok, isBool: true, boolVal: bv}, nil
		}
		if p.c.version >= 2 && t.text == "count" {
			return p.parseCountExpr()
		}
		if (t.text == "replied" || t.text == "members") && p.hasStat() {
			p.pos++
			nt := p.peek()
			if nt.kind != tokWord || !isIdent(nt.text) {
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
	if p.st != nil && p.peek().kind == tokWord && p.isTally(p.peek().text) {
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
	if p.st != nil && p.peek().kind == tokWord && p.isTicket(p.peek().text) {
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
	if p.st == nil {
		return nil, p.line.err("%s is not valid inside a when handler", kw)
	}
	tt := p.peek()
	if tt.kind != tokWord || !isIdent(tt.text) {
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

func (c *compiler) validHandlerWord(param, word string) bool {
	if word == param || word == "previous" || (c.memory != "" && localWord(word)) {
		return true
	}
	return c.version >= 2 && word == "index"
}

func (c *compiler) resolveHandlerExpr(l line, param, word string) (*expr, error) {
	if !c.validHandlerWord(param, word) {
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

func (c *compiler) reaction(param string, depth int, owner line) (*reaction, error) {
	if len(c.lines) == 0 {
		return nil, owner.err("missing reply")
	}
	l := c.lines[0]
	c.lines = c.lines[1:]
	lim := c.actorLimits()
	r := &reaction{line: l}
	switch {
	case c.version >= 2 && l.text == "abstain":
		r.kind, r.abstain = "which", true
		return r, nil
	case c.version >= 2 && (strings.HasPrefix(l.text, "abstain ") || strings.HasPrefix(l.text, "abstain\t") || strings.HasPrefix(l.text, "abstain(")):
		return nil, l.err("abstain takes no arguments")
	default:
		if kind, payload, ok := parseActorReply(l.text); ok {
			v, err := actorPayload(l, payload, c.version, lim)
			if err != nil {
				return nil, err
			}
			if v.ref != "" && !c.validHandlerWord(param, v.ref) {
				return nil, l.err("unknown handler word %q", v.ref)
			}
			r.kind, r.value = kind, v
			return r, nil
		}
		if thresh, ok := parseActorThreshold(l.text); ok {
			if c.memory == "" {
				return nil, l.err("confidence requires actor memory")
			}
			r.threshold = thresh
		} else if c.version >= 2 && (strings.HasPrefix(l.text, "if ") || strings.HasPrefix(l.text, "if(")) {
			rest := strings.TrimSpace(l.text[2:])
			toks, err := lexLine(l, rest)
			if err != nil {
				return nil, err
			}
			ep := actorEP{c: c, handlerParam: param, line: l, toks: toks}
			cd, err := ep.parseCond()
			if err != nil {
				return nil, err
			}
			if ep.peek().kind != tokEOF {
				return nil, l.err("unexpected %q in handler condition", ep.peek().text)
			}
			r.cond = cd
		} else if op, left, test, right, ok := parseCompare(l.text); ok && op == "if" {
			if !c.validHandlerWord(param, left) || !c.validHandlerWord(param, right) {
				return nil, l.err("unknown handler comparison word")
			}
			r.left, r.op, r.right = left, test, right
		} else {
			return nil, l.err("expected a reply or conditional reply")
		}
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
	if (len(f) != 4 && (len(f) != 6 || f[2] != "under" || !isIdent(f[3]))) ||
		!isIdent(f[1]) || f[len(f)-2] != "restarts" {
		return ctl, l.err("expected supervisor NAME [under PARENT] restarts LIMIT")
	}
	if c.version >= 2 && c.actorReserved(f[1]) {
		return ctl, l.err("reserved supervisor name %q", f[1])
	}
	n, ok := parseNonNegInt(f[len(f)-1], lim.Restarts)
	if !ok {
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
		base, idxStr, ok := scanIndexedIdent(target)
		if !ok {
			return a, l.err("%s", errUsage)
		}
		n, ok := parseNonNegInt(idxStr, lim.Actors)
		if !ok || n < 1 {
			return a, l.err("pool size must be between 1 and %d", lim.Actors)
		}
		if len(base)+2+decimalDigits(n-1) > 64 {
			return a, l.err("pool member name %s[%d] exceeds 64 bytes", base, n-1)
		}
		a.name, a.poolSize = base, n
	} else {
		if !isIdent(target) {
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
	lim               *limits.Limits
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

func (st *actorState) newEP(l line, toks []tok) actorEP {
	return actorEP{
		c:    st.c,
		st:   st,
		line: l,
		toks: toks,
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

func (st *actorState) setBinding(name string, b actorBinding) {
	if st.bindings == nil {
		st.bindings = map[string]actorBinding{}
	}
	st.bindings[name] = b
}

func (st *actorState) addQueued(name string, delta int) {
	if st.queued == nil {
		st.queued = map[string]int{}
	}
	st.queued[name] += delta
}

func (st *actorState) addPoolQueued(name string, val int) {
	if st.poolQueued == nil {
		st.poolQueued = map[string]int{}
	}
	st.poolQueued[name] = val
}

func (st *actorState) parseBlock(inBranch bool) (stop string, err error) {
	c := st.c
	var fieldBuf [10]string
	for len(c.lines) > 0 {
		l := c.lines[0]
		if inBranch && (l.text == "else" || l.text == "end") {
			c.lines = c.lines[1:]
			return l.text, nil
		}
		c.lines = c.lines[1:]
		w1, rest := splitFirstField(l.text)
		w2, _ := splitFirstField(rest)
		switch {
		case w1 == "pool" && w2 != "=":
			if st.inRecourse {
				return "", l.err("pool is not allowed inside hedge recourse")
			}
			f := splitFieldsInto(&fieldBuf, w1, rest)
			if err := st.addThreadPool(inBranch, l, f); err != nil {
				return "", err
			}
			continue
		case w1 == "supervisor" && w2 != "=":
			if inBranch || len(st.p.spawns) != 0 {
				return "", l.err("declare supervisors before spawning actors")
			}
			f := splitFieldsInto(&fieldBuf, w1, rest)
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
			if st.supervisors == nil {
				st.supervisors = map[string]bool{}
			}
			st.supervisors[ctl.name] = true
			st.p.supervisors = append(st.p.supervisors, ctl)
			continue
		case w1 == "spawn" && w2 != "" && w2 != "=":
			if inBranch || len(st.p.ops) != 0 {
				return "", l.err("spawn actors before sending or changing actor state")
			}
			f := splitFieldsInto(&fieldBuf, w1, rest)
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
			continue
		case w1 == "when" && w2 != "" && w2 != "=":
			if st.inRecourse {
				return "", l.err("when is not allowed inside hedge recourse")
			}
			if err := st.parseWhen(inBranch, l, splitFieldsInto(&fieldBuf, w1, rest)); err != nil {
				return "", err
			}
			continue
		case w1 == "ladder" && w2 != "" && w2 != "=" && !isAssignHead(l.text):
			if c.version != 2 {
				return "", l.err("ladder requires fari 2")
			}
			if err := st.parseLadder(inBranch, l, rest); err != nil {
				return "", err
			}
			continue
		case w1 == "hedge" && w2 != "" && w2 != "=" && !isAssignHead(l.text):
			if c.version != 2 {
				return "", l.err("hedge requires fari 2")
			}
			if err := st.parseHedge(inBranch, l, rest); err != nil {
				return "", err
			}
			continue
		case (w1 == "pause" || w1 == "resume" || w1 == "migrate") && w2 != "=":
			if st.inRecourse {
				return "", l.err("%s is not allowed inside hedge recourse", w1)
			}
			f := splitFieldsInto(&fieldBuf, w1, rest)
			if err := st.parseControl(l, f); err != nil {
				return "", err
			}
			continue
		}
		if c.version >= 2 {
			if ticket, from, to, kind, payload, ok := parseActorSend(l.text, true); ok {
				if st.inRecourse {
					return "", l.err("send is not allowed inside hedge recourse")
				}
				if err := st.parseSend(l, ticket, from, to, kind, payload); err != nil {
					return "", err
				}
				continue
			}
		} else if c.version == 1 {
			if ticket, from, to, kind, payload, ok := parseActorSend(l.text, false); ok {
				if err := st.parseSend(l, ticket, from, to, kind, payload); err != nil {
					return "", err
				}
				continue
			}
		}
		switch {
		case c.version >= 2 && hasIdentEqKeyword(l.text, "await"):
			if st.inRecourse {
				return "", l.err("await is not allowed inside hedge recourse")
			}
			if err := st.parseAwaitV2(l); err != nil {
				return "", err
			}
		case c.version >= 2 && hasIdentEqKeyword(l.text, "tally"):
			if st.inRecourse {
				return "", l.err("tally is not allowed inside hedge recourse")
			}
			if err := st.parseTally(l); err != nil {
				return "", err
			}
		case c.version >= 2 && (l.text == "abstain" || strings.HasPrefix(l.text, "abstain ") || strings.HasPrefix(l.text, "abstain\t") || strings.HasPrefix(l.text, "abstain(")):
			return "", l.err("abstain is only valid inside a when handler")
		default:
			if bind, ticket, ok := parseActorAwaitV1(l.text); ok {
				if st.inRecourse {
					return "", l.err("await is not allowed inside hedge recourse")
				}
				if err := st.parseAwaitV1(l, bind, ticket); err != nil {
					return "", err
				}
				continue
			}
			switch {
			case c.version >= 2 && (w1 == "expect" || strings.HasPrefix(l.text, "expect(")):
				if err := st.parseExpect(l); err != nil {
					return "", err
				}
			case c.version >= 2 && (w1 == "if" || strings.HasPrefix(l.text, "if(")):
				if err := st.parseIf(l); err != nil {
					return "", err
				}
			case c.version >= 2 && w1 == "fail":
				if err := st.parseFail(l); err != nil {
					return "", err
				}
			case c.version >= 2 && (w1 == "grant" || w1 == "deny" || w1 == "defer" || w1 == "escalate"):
				if err := st.parseActorRuling(l, w1, rest); err != nil {
					return "", err
				}
			case c.version >= 2 && l.text == "rest":
				st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpRest})
			default:
				if c.version >= 2 {
					if name, rhs, ok := parseActorAssign(l.text); ok {
						if isCall, err := st.tryParseHedgeCall(l, name, rhs); isCall {
							if err != nil {
								return "", err
							}
							continue
						}
						if err := st.parseBind(l, name, rhs); err != nil {
							return "", err
						}
						continue
					}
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
	}
	return "", nil
}

func (st *actorState) parseWhen(inBranch bool, l line, f []string) error {
	c := st.c
	if inBranch || len(st.p.ops) != 0 {
		return l.err("define handlers before sending")
	}
	isHost := c.version == 2 && len(f) == 5 && f[4] == "host"
	if c.version == 3 && len(f) == 5 && f[4] == "host" {
		return l.err("host-answered actor roles require fari 2")
	}
	if isHost {
		if !isIdent(f[1]) || f[2] != "receives" || (f[3] != "<say>" && f[3] != "<teach>") {
			return l.err("expected when ROLE receives <say> or <teach> as NAME")
		}
	} else if len(f) != 6 || !isIdent(f[1]) || f[2] != "receives" || (f[3] != "<say>" && f[3] != "<teach>") || f[4] != "as" || !isIdent(f[5]) || c.actorReserved(f[5]) {
		return l.err("expected when ROLE receives <say> or <teach> as NAME")
	}
	if c.version >= 2 && c.actorReserved(f[1]) {
		return l.err("reserved role name %q", f[1])
	}
	role, kind := f[1], strings.Trim(f[3], "<>")
	key := role + "/" + kind
	if st.handlers[key] {
		return l.err("duplicate handler for %s", key)
	}
	st.handlers[key] = true
	if isHost {
		if st.hostHandlers == nil {
			st.hostHandlers = map[string]bool{}
		}
		st.hostHandlers[key] = true
		st.p.hostHandlers = append(st.p.hostHandlers, actorHostHandler{line: l.num, role: role, kind: kind})
		return nil
	}
	param := f[5]
	body, err := c.reaction(param, 0, l)
	if err != nil {
		return err
	}
	if len(c.lines) == 0 || c.lines[0].text != "end" {
		return l.err("missing end for when")
	}
	c.lines = c.lines[1:]
	st.p.handlers = append(st.p.handlers, actorHandler{line: l.num, role: role, kind: kind, param: param, body: body})
	return nil
}

func (st *actorState) parseControl(l line, f []string) error {
	move := f[0] == "migrate"
	if (!move && len(f) != 2) || (move && (len(f) != 4 || f[2] != "to" || !isIdent(f[3]))) {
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
		if st.paused == nil {
			st.paused = map[string]line{}
		}
		st.paused[name] = l
	} else {
		if !stopped {
			return l.err("%s requires a paused actor", ctl.op)
		}
		delete(st.paused, name)
		if move {
			ctl.arg = f[3]
			if st.migrated == nil {
				st.migrated = map[string]bool{}
			}
			st.migrated[name] = true
		}
	}
	st.p.ops = append(st.p.ops, actorOp{line: l, control: ctl})
	return nil
}

func (st *actorState) parseSend(l line, ticket, fromRef, toRef, kind, payloadRaw string) error {
	op := actorOp{line: l, ticket: ticket, kind: kind}
	if !st.checkFreshName(l, op.ticket) || st.conflictsWithHedgeTicket(op.ticket) {
		return l.err("duplicate or reserved ticket %q", op.ticket)
	}
	fromName, fromBase, _, fromPool, err := st.resolveRef(l, fromRef)
	if err != nil {
		if st.c.version == 1 {
			return l.err("send requires distinct spawned actors")
		}
		return err
	}
	toName, toBase, toRole, toPool, err := st.resolveRef(l, toRef)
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
	v, err := actorPayload(l, payloadRaw, st.c.version, st.lim)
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
		if len(op.ticket)+2+decimalDigits(n-1) > 64 {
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
		st.addPoolQueued(toName, nextPool)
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
		st.addQueued(op.to, 1)
		st.totalTickets++
	}
	op.payload = v
	st.p.ops = append(st.p.ops, op)
	st.submitted[op.ticket] = op
	if st.pending == nil {
		st.pending = map[string]bool{}
	}
	st.pending[op.ticket] = true
	return nil
}

func (st *actorState) finishSingletonAwait(l line, bind, ticket string, call actorOp) error {
	if _, ok := st.paused[call.to]; ok {
		return l.err("cannot await a reply from paused actor %q", call.to)
	}
	if bind != "" {
		if !st.checkFreshName(l, bind) {
			return l.err("duplicate or reserved reply name %q", bind)
		}
		st.setBinding(bind, actorBinding{owner: call.from, vkind: kindUntagged})
	}
	st.addQueued(call.to, -1)
	delete(st.pending, ticket)
	st.p.ops = append(st.p.ops, actorOp{line: l, ticket: ticket, bind: bind})
	return nil
}

func (st *actorState) parseAwaitV1(l line, bind, ticket string) error {
	if !st.pending[ticket] {
		return l.err("unknown or consumed ticket %q", ticket)
	}
	return st.finishSingletonAwait(l, bind, ticket, st.submitted[ticket])
}

func (st *actorState) parseAwaitV2(l line) error {
	toks, err := lexLine(l, l.text)
	if err != nil {
		return err
	}
	pos := 0
	var bind string
	if len(toks) >= 2 && toks[1].kind == tokOp && toks[1].text == "=" {
		if toks[0].kind != tokWord || !isIdent(toks[0].text) {
			return l.err("expected reply name before '='")
		}
		bind = toks[0].text
		pos = 2
	}
	if pos >= len(toks) || toks[pos].kind != tokWord || toks[pos].text != "await" {
		return l.err("expected await")
	}
	pos++
	if pos >= len(toks) || toks[pos].kind != tokWord || !isIdent(toks[pos].text) {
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
		return st.finishSingletonAwait(l, bind, ticket, call)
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
		st.setBinding(bind, actorBinding{owner: call.from, vkind: vkind})
	}
	st.addPoolQueued(call.to, st.poolQueued[call.to]-1)
	delete(st.pending, ticket)
	if st.awaitedGroup == nil {
		st.awaitedGroup = map[string]bool{}
	}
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
	if toks[0].kind != tokWord || !isIdent(toks[0].text) {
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
	if pos >= len(toks) || toks[pos].kind != tokWord || !isIdent(toks[pos].text) {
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
	st.addPoolQueued(call.to, st.poolQueued[call.to]-1)
	delete(st.pending, ticket)
	if st.awaitedGroup == nil {
		st.awaitedGroup = map[string]bool{}
	}
	st.awaitedGroup[ticket] = true
	if st.tallies == nil {
		st.tallies = map[string]bool{}
	}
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

func (st *actorState) parseBind(l line, name, rhsRaw string) error {
	rhs := strings.TrimSpace(rhsRaw)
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
	st.setBinding(name, actorBinding{owner: owner, vkind: e.vkind})
	st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpBind, bind: name, bindExpr: e})
	return nil
}

func (st *actorState) checkNoLocalPending(prePending map[string]bool) error {
	first := ""
	for ticket := range st.pending {
		if !prePending[ticket] && (first == "" || ticket < first) {
			first = ticket
		}
	}
	if first != "" {
		return st.submitted[first].err("missing await for %s before leaving branch", first)
	}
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

	prePending := cloneNonEmpty(st.pending)
	preAwaited := cloneNonEmpty(st.awaitedGroup)
	prePaused := cloneNonEmpty(st.paused)
	preMigrated := cloneNonEmpty(st.migrated)
	preQueued := cloneNonEmpty(st.queued)
	prePoolQueued := cloneNonEmpty(st.poolQueued)
	preBindings := cloneNonEmpty(st.bindings)
	preTallies := cloneNonEmpty(st.tallies)

	stop, err := st.parseBlock(true)
	if err != nil {
		return err
	}
	if stop == "" {
		return l.err("missing end for if")
	}
	if err := st.checkNoLocalPending(prePending); err != nil {
		return err
	}

	if stop == "else" {
		thenPending := st.pending
		thenAwaited := st.awaitedGroup
		thenPaused := st.paused
		thenMigrated := st.migrated

		st.p.ops = append(st.p.ops, actorOp{line: l, opKind: actorOpElse})
		st.pending = cloneNonEmpty(prePending)
		st.awaitedGroup = preAwaited
		st.paused = prePaused
		st.migrated = preMigrated
		st.queued = preQueued
		st.poolQueued = prePoolQueued
		st.bindings = cloneNonEmpty(preBindings)
		st.tallies = cloneNonEmpty(preTallies)

		stop2, err := st.parseBlock(true)
		if err != nil {
			return err
		}
		if stop2 != "end" {
			return l.err("missing end for if")
		}
		if err := st.checkNoLocalPending(prePending); err != nil {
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
		if !maps.Equal(st.pending, prePending) {
			return l.err("outer ticket cannot be awaited in only one branch of if")
		}
		if !sameKeys(st.paused, prePaused) || !maps.Equal(st.migrated, preMigrated) {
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

func (c *compiler) checkActors() error {
	_, err := c.checkedActors()
	return err
}

func (c *compiler) actors(digest, source string) (*Sources, error) {
	return c.actorsWithOptions(digest, source, EmitOptions{Go: true, Rust: true, Format: true, Trace: c.trace})
}

func (c *compiler) actorsWithOptions(digest, source string, opt EmitOptions) (*Sources, error) {
	p, err := c.checkedActors()
	if err != nil {
		return nil, err
	}
	return emitActorsWithOptions(digest, source, *p, opt)
}

func (c *compiler) checkedActors() (*actorProgram, error) {
	st := &actorState{
		c:            c,
		lim:          c.actorLimits(),
		p:            actorProgram{version: c.version, memory: c.memory, trace: c.trace},
		actors:       map[string]actorSpawn{},
		handlers:     map[string]bool{},
		hostHandlers: map[string]bool{},
		submitted:    map[string]actorOp{},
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
	if len(st.paused) > 0 {
		first := ""
		for name := range st.paused {
			if first == "" || name < first {
				first = name
			}
		}
		return nil, st.paused[first].err("actor %q still paused at end of program", first)
	}
	if len(st.submitted) == 0 && st.hedgeCalls == 0 {
		return nil, errors.New("actor program requires at least one send")
	}
	for _, op := range st.p.ops {
		if op.ticket != "" && st.pending[op.ticket] {
			return nil, op.err("missing await for %s", op.ticket)
		}
	}
	return &st.p, nil
}
