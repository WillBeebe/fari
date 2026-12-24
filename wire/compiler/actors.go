package compiler

import (
	"errors"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/compiler/internal/actorpolicy"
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

func clipActorHead(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}

func scanIdent64(s string, pos int) (string, int, bool) {
	if pos < 0 || pos >= len(s) {
		return "", pos, false
	}
	r, err := actorpolicy.TryScanIdent64(clipActorHead(s[pos:], 128), 0)
	if err != nil || !r.Ok {
		return "", pos, false
	}
	return s[pos+int(r.Start) : pos+int(r.Stop)], pos + int(r.Stop), true
}

func scanIdentEq(s string) (name string, rhsPos int, ok bool) {
	r, err := actorpolicy.TryScanIdentEq(clipActorHead(s, 4096))
	if err != nil || !r.Ok {
		return "", 0, false
	}
	return s[r.NameStart:r.NameStop], int(r.RhsPos), true
}

func parseNonNegInt(raw string, max int) (int, bool) {
	r, err := actorpolicy.TryParseNonNegInt(raw, int64(max))
	if err != nil {
		return 0, false
	}
	return int(r.Val), r.Ok
}

func scanIndexedIdent(raw string) (base, idxStr string, ok bool) {
	r, err := actorpolicy.TryScanIndexedIdent(raw)
	if err != nil || !r.Ok {
		return "", "", false
	}
	return raw[r.BaseStart:r.BaseStop], raw[r.IdxStart:r.IdxStop], true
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
	if pos < 0 || pos >= len(s) {
		return "", pos, false
	}
	r, err := actorpolicy.TryScanActorEndpoint(clipActorHead(s[pos:], 4096), 0, v2)
	if err != nil || !r.Ok {
		return "", pos, false
	}
	return s[pos+int(r.Start) : pos+int(r.Stop)], pos + int(r.Stop), true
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
	r, err := actorpolicy.TryParseActorReply(clipActorHead(s, 4096))
	if err != nil || !r.Ok {
		return "", "", false
	}
	return r.Tag, s[r.RestPos:], true
}

func parseActorThreshold(s string) (string, bool) {
	r, err := actorpolicy.TryParseActorThreshold(s)
	if err != nil || !r.Ok {
		return "", false
	}
	return s[r.Start:r.Stop], true
}

func parseActorSend(s string, v2 bool) (ticket, from, to, kind, payload string, ok bool) {
	r, err := actorpolicy.TryParseActorSend(clipActorHead(s, 4096), v2)
	if err != nil || !r.Ok {
		return "", "", "", "", "", false
	}
	return s[r.TicketStart:r.TicketStop], s[r.FromStart:r.FromStop], s[r.ToStart:r.ToStop], r.Kind, s[r.PayloadPos:], true
}

func hasIdentEqKeyword(s, kw string) bool {
	ok, err := actorpolicy.TryHasIdentEqKeyword(clipActorHead(s, 4096), kw)
	return err == nil && ok
}

func parseActorAwaitV1(s string) (bind, ticket string, ok bool) {
	r, err := actorpolicy.TryParseActorAwaitV1(s)
	if err != nil || !r.Ok {
		return "", "", false
	}
	return s[r.FirstStart:r.FirstStop], s[r.SecondStart:r.SecondStop], true
}

func parseActorAssign(s string) (name, rhs string, ok bool) {
	r, err := actorpolicy.TryParseActorAssign(clipActorHead(s, 4096))
	if err != nil || !r.Ok {
		return "", "", false
	}
	return s[r.Start:r.Stop], s[r.RestPos:], true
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
	r, err := actorpolicy.TryParseIndexedRef(raw, math.MaxInt)
	if err != nil {
		return "", 0, strings.ContainsAny(raw, "[]"), false
	}
	if !r.Ok {
		return "", 0, r.IsIndexed, false
	}
	return raw[r.BaseStart:r.BaseStop], int(r.Idx), r.IsIndexed, true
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
	res, err := actorpolicy.TryParseDurationNs(raw)
	if err != nil {
		return 0, l.err("invalid duration %q: %v", raw, err)
	}
	if !res.Ok {
		return 0, actErrFromParts(l, res.ErrParts, raw)
	}
	return time.Duration(res.Val), nil
}

func (p *exprParser) resolveActorWord(word string) (*expr, error) {
	if p.actor.st != nil {
		return p.actor.st.resolveTopExpr(p.line, word)
	}
	return p.c.resolveHandlerExpr(p.line, p.actor.handlerParam, word)
}

func (p *exprParser) isActorTally(name string) bool {
	return p.actor.st != nil && p.actor.st.tallies[name]
}

func (p *exprParser) isActorTicket(name string) bool {
	if p.actor.st == nil {
		return false
	}
	_, ok := p.actor.st.submitted[name]
	return ok
}

func (p *exprParser) startsActorValueExpr(t tok) bool {
	switch t.kind {
	case tokGlyph, tokString, tokNum:
		return true
	case tokOp:
		return t.text == "(" || t.text == "-" || t.text == "+"
	case tokWord:
		switch t.text {
		case "replied", "members":
			return p.actor.st != nil
		case "count", "true", "false":
			return p.c.version >= 2
		}
		return !fari2Reserved[t.text] && isIdent(t.text)
	}
	return false
}

func (p *exprParser) canBeActorAtom(t tok) bool {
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

func (p *exprParser) parseActorAtom(ctxWord string) (*expr, error) {
	if !p.canBeActorAtom(p.peek()) {
		return nil, p.line.err("%s word must be a literal or name", ctxWord)
	}
	return p.parsePrimaryExpr()
}

func isLiteralZeroExpr(e *expr) bool {
	return e.kind == exprLit && !e.isStr && !e.isBool && len(e.tokens) == 1 && e.tokens[0] == 0
}

func (p *exprParser) parseActorPrimaryExpr() (*expr, error) {
	t := p.peek()
	switch t.kind {
	case tokGlyph, tokString, tokNum:
		return p.parseLiteral()
	case tokOp:
		if t.text == "-" || t.text == "+" {
			return p.parseLiteral()
		}
		return nil, p.line.err("unexpected %q in expression", t.text)
	case tokWord:
		if p.c.version >= 2 && (t.text == "true" || t.text == "false") {
			return p.parseLiteral()
		}
		if p.c.version >= 2 && t.text == "count" {
			return p.parseActorCountExpr()
		}
		if (t.text == "replied" || t.text == "members") && p.actor.st != nil {
			p.pos++
			nt := p.peek()
			if nt.kind != tokWord || !isIdent(nt.text) {
				return nil, p.line.err("expected group ticket name after %s", t.text)
			}
			p.pos++
			return p.actor.st.resolveGroupStat(p.line, t.text, nt.text)
		}
		e, err := p.resolveActorWord(t.text)
		if err != nil {
			return nil, err
		}
		p.pos++
		return e, nil
	default:
		return nil, p.line.err("expected value expression")
	}
}

func (p *exprParser) parseActorCountExpr() (*expr, error) {
	p.pos++ // consume "count"
	if p.peek().kind != tokWord || p.peek().text != "of" {
		return nil, p.line.err("expected 'of' after \"count\"")
	}
	p.pos++
	if p.actor.st != nil && p.peek().kind == tokWord && p.isActorTally(p.peek().text) {
		tName := p.peek().text
		p.pos++
		var wordExpr *expr
		if p.startsActorValueExpr(p.peek()) {
			var err error
			wordExpr, err = p.parsePrimaryExpr()
			if err != nil {
				return nil, err
			}
		}
		return &expr{kind: exprCountTally, vkind: kindPlain, count: 16, name: tName, left: wordExpr}, nil
	}
	if p.actor.st != nil && p.peek().kind == tokWord && p.isActorTicket(p.peek().text) {
		return nil, p.line.err("count of requires a tally or word binding, not ticket %q", p.peek().text)
	}
	arg, err := p.parsePrimaryExpr()
	if err != nil {
		return nil, err
	}
	if !arg.vkind.canInspectText() {
		return nil, p.line.err("count of cannot inspect %s", arg.vkind)
	}
	return &expr{kind: exprCountOf, vkind: kindPlain, count: 16, left: arg}, nil
}

func (c *compiler) parseSupervisor(l line, f []string) (actorControl, error) {
	lim := c.actorLimits()
	var f1, f2, f3, fLast string
	if len(f) > 1 {
		f1 = f[1]
	}
	if len(f) > 2 {
		f2 = f[2]
	}
	if len(f) > 3 {
		f3 = f[3]
	}
	if len(f) > 0 {
		fLast = f[len(f)-1]
	}
	res, err := actorpolicy.TryCheckSupervisorSyntax(uint64(len(f)), isIdent(f1), f2 == "under", isIdent(f3), len(f) >= 2 && f[len(f)-2] == "restarts", c.version >= 2, c.actorReserved(f1), fLast, int64(lim.Restarts))
	if err != nil {
		return actorControl{}, l.err("expected supervisor NAME [under PARENT] restarts LIMIT")
	}
	if !res.Ok {
		return actorControl{}, actErrFromParts(l, res.ErrParts, f1)
	}
	ctl := actorControl{line: l.num, op: "supervisor", name: f1, limit: int(res.Val)}
	if len(f) == 6 {
		ctl.arg = f3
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

func (st *actorState) newEP(l line, toks []tok) exprParser {
	return exprParser{
		c:     st.c,
		line:  l,
		toks:  toks,
		actor: &actorExprCtx{st: st},
	}
}

func actErrFromParts(l line, parts []actorpolicy.ActPart, args ...string) error {
	var b strings.Builder
	for _, p := range parts {
		switch p.Kind {
		case actorpolicy.ActPartKind_ActText():
			b.WriteString(p.Text)
		case actorpolicy.ActPartKind_ActQuote():
			b.WriteString(strconv.Quote(p.Text))
		case actorpolicy.ActPartKind_ActUint():
			b.WriteString(strconv.FormatUint(p.Num, 10))
		case actorpolicy.ActPartKind_ActInt64():
			b.WriteString(strconv.FormatInt(p.Snum, 10))
		case actorpolicy.ActPartKind_ActArg():
			b.WriteString(args[p.Num])
		case actorpolicy.ActPartKind_ActQuoteArg():
			b.WriteString(strconv.Quote(args[p.Num]))
		}
	}
	return l.err("%s", b.String())
}

func (st *actorState) resolveRef(l line, raw string) (name, base, role string, isPool bool, err error) {
	b, idx, isIdx, ok := parseIndexedRef(raw)
	sp, exists := st.actors[b]
	res, err := actorpolicy.TryCheckResolveRef(int64(st.c.version), ok, isIdx, exists && sp.name != "", int64(sp.poolSize), int64(idx))
	if err != nil {
		return "", "", "", false, l.err("%v", err)
	}
	if !res.Ok {
		return "", "", "", false, actErrFromParts(l, res.ErrParts, raw, b)
	}
	if isIdx {
		return raw, b, sp.role, false, nil
	}
	return b, b, sp.role, res.Val > 0, nil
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
			if res, err := actorpolicy.TryCheckSupervisorDecl(inBranch, len(st.p.spawns) != 0, false, false, false, true); err != nil {
				return "", l.err("%v", err)
			} else if !res.Ok {
				return "", actErrFromParts(l, res.ErrParts, "", "")
			}
			f := splitFieldsInto(&fieldBuf, w1, rest)
			ctl, err := c.parseSupervisor(l, f)
			if err != nil {
				return "", err
			}
			if res, err := actorpolicy.TryCheckSupervisorDecl(false, false, st.supervisors[ctl.name], st.threadPools[ctl.name] > 0, ctl.arg != "", st.supervisors[ctl.arg]); err != nil {
				return "", l.err("%v", err)
			} else if !res.Ok {
				return "", actErrFromParts(l, res.ErrParts, ctl.name, ctl.arg)
			}
			if st.supervisors == nil {
				st.supervisors = map[string]bool{}
			}
			st.supervisors[ctl.name] = true
			st.p.supervisors = append(st.p.supervisors, ctl)
			continue
		case w1 == "spawn" && w2 != "" && w2 != "=":
			if res, err := actorpolicy.TryCheckSpawnDecl(inBranch, len(st.p.ops) != 0, false, false, false, false, false, true, 1, 0, 0, int64(st.lim.Actors)); err != nil {
				return "", l.err("%v", err)
			} else if !res.Ok {
				return "", actErrFromParts(l, res.ErrParts, "", "")
			}
			f := splitFieldsInto(&fieldBuf, w1, rest)
			a, err := c.parseSpawn(l, f)
			if err != nil {
				return "", err
			}
			res, err := actorpolicy.TryCheckSpawnDecl(false, false, st.actors[a.name].name != "", st.supervisors[a.name], st.threadPools[a.name] > 0, st.ladders[a.name].name != "" || st.hedges[a.name] != nil, a.supervisor != "", st.supervisors[a.supervisor], int64(a.threads), int64(a.poolSize), int64(st.totalActors), int64(st.lim.Actors))
			if err != nil {
				return "", l.err("%v", err)
			}
			if !res.Ok {
				return "", actErrFromParts(l, res.ErrParts, a.name, a.supervisor)
			}
			if err := st.checkSpawnThreads(l, a); err != nil {
				return "", err
			}
			st.totalActors += int(res.Val)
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
	at := func(idx int) string {
		if idx < len(f) {
			return f[idx]
		}
		return ""
	}
	f1, f2, f3, f4, f5 := at(1), at(2), at(3), at(4), at(5)
	role, kind := f1, strings.Trim(f3, "<>")
	key := role + "/" + kind
	res, err := actorpolicy.TryCheckWhenDecl(int64(c.version), inBranch, len(st.p.ops) != 0, uint64(len(f)), len(f) == 5 && f4 == "host", isIdent(f1), f2 == "receives", f3 == "<say>" || f3 == "<teach>", f4 == "as", len(f) == 6 && isIdent(f5), len(f) == 6 && c.actorReserved(f5), c.actorReserved(f1), st.handlers[key])
	if err != nil {
		return l.err("%v", err)
	}
	if !res.Ok {
		return actErrFromParts(l, res.ErrParts, f1, key)
	}
	st.handlers[key] = true
	if res.Val == 1 {
		if st.hostHandlers == nil {
			st.hostHandlers = map[string]bool{}
		}
		st.hostHandlers[key] = true
		st.p.hostHandlers = append(st.p.hostHandlers, actorHostHandler{line: l.num, role: role, kind: kind})
		return nil
	}
	body, err := c.reaction(f5, 0, l)
	if err != nil {
		return err
	}
	if len(c.lines) == 0 || c.lines[0].text != "end" {
		return l.err("missing end for when")
	}
	c.lines = c.lines[1:]
	st.p.handlers = append(st.p.handlers, actorHandler{line: l.num, role: role, kind: kind, param: f5, body: body})
	return nil
}

func (st *actorState) parseControl(l line, f []string) error {
	move := f[0] == "migrate"
	f2, f3 := "", ""
	if len(f) > 2 {
		f2 = f[2]
	}
	if len(f) > 3 {
		f3 = f[3]
	}
	if res, err := actorpolicy.TryCheckControlDecl(0, int64(st.c.version), move, f[0] == "pause", uint64(len(f)), f2 == "to", isIdent(f3), st.c.actorReserved(f3), true, false, true, false, false, false); err != nil {
		return l.err("%v", err)
	} else if !res.Ok {
		return actErrFromParts(l, res.ErrParts, f[0], "", f3)
	}
	ctl := actorControl{op: f[0], name: f[1]}
	name, base, _, isPool, err := st.resolveRef(l, f[1])
	if err != nil {
		if st.c.version == 1 {
			return l.err("%s requires a spawned, supervised actor", ctl.op)
		}
		return err
	}
	_, stopped := st.paused[name]
	hasPending := false
	if ctl.op == "pause" && !stopped {
		for ticket := range st.pending {
			call := st.submitted[ticket]
			if call.from == name || call.to == name || (call.opKind == actorOpGroupSend && call.to == base) {
				hasPending = true
				break
			}
		}
	}
	if res, err := actorpolicy.TryCheckControlDecl(1, int64(st.c.version), move, ctl.op == "pause", uint64(len(f)), true, true, false, true, isPool, st.actors[base].supervisor != "", st.migrated[name], stopped, hasPending); err != nil {
		return l.err("%v", err)
	} else if !res.Ok {
		return actErrFromParts(l, res.ErrParts, ctl.op, name, f3)
	}
	if ctl.op == "pause" {
		if st.paused == nil {
			st.paused = map[string]line{}
		}
		st.paused[name] = l
	} else {
		delete(st.paused, name)
		if move {
			ctl.arg = f3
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
	dupT := !st.checkFreshName(l, op.ticket) || st.conflictsWithHedgeTicket(op.ticket)
	if res, err := actorpolicy.TryCheckSendDecl(0, int64(st.c.version), dupT, true, true, false, true, false, false, false, true, false, false, false, true, false, false, true, false, false, 0, 0, 0, 0, 0, 0, 0); err != nil {
		return l.err("%v", err)
	} else if !res.Ok {
		return actErrFromParts(l, res.ErrParts, op.ticket, "", "", "", "", "")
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
	op.from, op.to = fromName, toName
	_, fromPaused := st.paused[op.from]
	fromBlocked := fromPaused || st.migrated[op.from]
	pausedMem, hasPausedMem := "", false
	migMem, hasMigMem := "", false
	if toPool {
		pausedMem, hasPausedMem = st.hasPausedMember(toName)
		migMem, hasMigMem = st.hasMigratedMember(toName)
	}
	badMem := pausedMem
	if !hasPausedMem {
		badMem = migMem
	}
	if res, err := actorpolicy.TryCheckSendDecl(1, int64(st.c.version), false, true, true, fromPool, !(fromName == toName || (toPool && fromBase == toBase)), fromBlocked, hasPausedMem, hasMigMem, st.handlers[toRole+"/"+op.kind], false, false, false, true, false, false, true, toPool, false, 0, 0, 0, 0, 0, 0, 0); err != nil {
		return l.err("%v", err)
	} else if !res.Ok {
		return actErrFromParts(l, res.ErrParts, op.ticket, op.from, op.to, badMem, op.kind, "")
	}
	v, err := actorPayload(l, payloadRaw, st.c.version, st.lim)
	if err != nil {
		return err
	}
	b, hasBind := st.bindings[v.ref]
	bindOk := hasBind && (b.owner == "" || b.owner == op.from)
	nPool, grpTooLong, poolQ, maxPoolQ, exceedMem := 0, false, 0, 0, ""
	singleQ := 0
	if toPool {
		nPool = st.actors[toName].poolSize
		grpTooLong = len(op.ticket)+2+decimalDigits(nPool-1) > 64
		poolQ = st.poolQueued[toName]
		for mem, q := range st.queued {
			if q > 0 && memberPool(mem) == toName && poolQ+1+q > st.lim.MailboxDepth {
				maxPoolQ, exceedMem = poolQ+1+q, mem
				break
			}
		}
	} else {
		baseQ := 0
		if p := memberPool(op.to); p != "" {
			baseQ = st.poolQueued[p]
		}
		singleQ = baseQ + st.queued[op.to]
	}
	res, err := actorpolicy.TryCheckSendDecl(2, int64(st.c.version), false, true, true, false, true, false, false, false, true, v.ref == "" && len(v.tokens) == 0, v.ref == "index", localWord(v.ref), st.p.memory != "", st.tallies[v.ref], v.ref != "", bindOk, toPool, grpTooLong, int64(nPool), int64(poolQ), int64(maxPoolQ), int64(singleQ), int64(st.lim.MailboxDepth), int64(st.totalTickets), int64(st.lim.Tickets))
	if err != nil {
		return l.err("%v", err)
	}
	if !res.Ok {
		return actErrFromParts(l, res.ErrParts, op.ticket, op.from, op.to, exceedMem, op.kind, v.ref)
	}
	st.totalTickets += int(res.Val)
	if toPool {
		st.addPoolQueued(toName, poolQ+1)
		op.opKind = actorOpGroupSend
	} else {
		st.addQueued(op.to, 1)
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

func (st *actorState) finishGroupOp(l line, ticket string, call actorOp, op actorOp) error {
	if m, ok := st.hasPausedMember(call.to); ok {
		return l.err("cannot await group %q while member %s is paused", ticket, m)
	}
	st.addPoolQueued(call.to, st.poolQueued[call.to]-1)
	delete(st.pending, ticket)
	if st.awaitedGroup == nil {
		st.awaitedGroup = map[string]bool{}
	}
	st.awaitedGroup[ticket] = true
	st.p.ops = append(st.p.ops, op)
	return nil
}

func (st *actorState) parseTicketDecl(l line, kw string, isTally bool) ([]tok, int, string, string, actorOp, error) {
	toks, err := lexLine(l, l.text)
	if err != nil {
		return nil, 0, "", "", actorOp{}, err
	}
	var bind string
	pos := 0
	hasEq := len(toks) >= 2 && toks[1].kind == tokOp && toks[1].text == "="
	tok0Ident := len(toks) >= 1 && toks[0].kind == tokWord && isIdent(toks[0].text)
	if hasEq {
		bind = toks[0].text
		pos = 2
	}
	hasKw := pos < len(toks) && toks[pos].kind == tokWord && toks[pos].text == kw
	if hasKw {
		pos++
	}
	var ticket string
	ticketIdent := pos < len(toks) && toks[pos].kind == tokWord && isIdent(toks[pos].text)
	if ticketIdent {
		ticket = toks[pos].text
		pos++
	}
	freshOk := bind == "" || st.checkFreshName(l, bind)
	if res, err := actorpolicy.TryCheckAwaitTallyDecl(isTally, 0, uint64(len(toks)), hasEq, tok0Ident, freshOk, hasKw, ticketIdent, st.pending[ticket], false, false, false, false, ""); err != nil {
		return nil, 0, "", "", actorOp{}, l.err("%v", err)
	} else if !res.Ok {
		return nil, 0, "", "", actorOp{}, actErrFromParts(l, res.ErrParts, kw, bind, ticket, "")
	}
	call := st.submitted[ticket]
	if isTally {
		if res, err := actorpolicy.TryCheckAwaitTallyDecl(true, 1, uint64(len(toks)), hasEq, tok0Ident, freshOk, hasKw, ticketIdent, true, call.opKind == actorOpGroupSend, false, false, false, ""); err != nil {
			return nil, 0, "", "", actorOp{}, l.err("%v", err)
		} else if !res.Ok {
			return nil, 0, "", "", actorOp{}, actErrFromParts(l, res.ErrParts, kw, bind, ticket, "")
		}
	}
	return toks, pos, bind, ticket, call, nil
}

func (st *actorState) parseAwaitV2(l line) error {
	toks, pos, bind, ticket, call, err := st.parseTicketDecl(l, "await", false)
	if err != nil {
		return err
	}
	isGroup := call.opKind == actorOpGroupSend
	hasMode := pos < len(toks)
	var modeTokWord bool
	var mode string
	if hasMode {
		modeTokWord = toks[pos].kind == tokWord
		mode = toks[pos].text
	}
	checkMode := mode
	if len(checkMode) > 128 {
		checkMode = "<invalid>"
	}
	if res, err := actorpolicy.TryCheckAwaitTallyDecl(false, 1, uint64(len(toks)), bind != "", true, true, true, true, true, isGroup, pos < len(toks), hasMode, modeTokWord, checkMode); err != nil {
		return l.err("%v", err)
	} else if !res.Ok {
		return actErrFromParts(l, res.ErrParts, "await", bind, ticket, mode)
	}
	if !isGroup {
		return st.finishSingletonAwait(l, bind, ticket, call)
	}
	pos++
	var countExpr *expr
	vkind := kindUntagged
	if mode == "count" {
		ep := st.newEP(l, toks[pos:])
		ce, err := ep.parseValueExpr()
		if err != nil {
			return err
		}
		countExpr = ce
		pos += ep.pos
		vkind = kindPlain
	}
	dur, pos, err := parseOptionalWithin(l, toks, pos, "group await")
	if err != nil {
		return err
	}
	if pos != len(toks) {
		return l.err("unexpected %q after group await", toks[pos].text)
	}
	if bind != "" {
		if !st.checkFreshName(l, bind) {
			return l.err("duplicate or reserved reply name %q", bind)
		}
		st.setBinding(bind, actorBinding{owner: call.from, vkind: vkind})
	}
	return st.finishGroupOp(l, ticket, call, actorOp{
		line:      l,
		opKind:    actorOpGroupAwait,
		ticket:    ticket,
		bind:      bind,
		awaitMode: mode,
		countExpr: countExpr,
		within:    dur,
	})
}

func (st *actorState) parseTally(l line) error {
	toks, pos, bind, ticket, call, err := st.parseTicketDecl(l, "tally", true)
	if err != nil {
		return err
	}
	within, pos, err := parseOptionalWithin(l, toks, pos, "tally")
	if err != nil {
		return err
	}
	if pos != len(toks) {
		return l.err("unexpected %q after tally", toks[pos].text)
	}
	if st.tallies == nil {
		st.tallies = map[string]bool{}
	}
	st.tallies[bind] = true
	return st.finishGroupOp(l, ticket, call, actorOp{
		line:   l,
		opKind: actorOpGroupTally,
		ticket: ticket,
		bind:   bind,
		within: within,
	})
}

func parseOptionalWithin(l line, toks []tok, pos int, what string) (time.Duration, int, error) {
	isWithin := pos < len(toks) && toks[pos].kind == tokWord && toks[pos].text == "within"
	nextIsNum := pos+1 < len(toks) && toks[pos+1].kind == tokNum
	res, err := actorpolicy.TryCheckWithinTokens(uint64(pos), uint64(len(toks)), isWithin, nextIsNum)
	if err != nil {
		return 0, pos, l.err("%v", err)
	}
	if !res.Ok {
		return 0, pos, actErrFromParts(l, res.ErrParts, what)
	}
	if res.Val == 0 {
		return 0, pos, nil
	}
	dur, err := parseDuration(l, toks[pos+1].text)
	if err != nil {
		return 0, pos, err
	}
	return dur, pos + 2, nil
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
