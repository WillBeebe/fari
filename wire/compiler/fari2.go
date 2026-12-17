package compiler

import (
	"maps"
	"math/bits"
	"regexp"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/notation"
)

// valKind tracks the inferred compile-time kind of a Fari 2 value (docs/fari2.md §6.3).
// Values still erase to canonical symbol slices on the wire with no tag bits.
type valKind uint8

const (
	kindUntagged valKind = iota // glyph literal, wire receipt, memory loop binding
	kindPlain                   // unsigned decimal integer literal (uint64)
	kindPercent                 // whole percent points (%)
	kindDuration                // milliseconds (ms, s, m, h, d)
	kindCount                   // decimal counts (k, M, G)
	kindSize                    // binary sizes (KiB, MiB, GiB)
	kindText                    // string literal (including "")
	kindBool                    // boolean literal or result (<00> false, <01> true)
)

func (k valKind) String() string {
	switch k {
	case kindPlain:
		return "plain number"
	case kindPercent:
		return "percent"
	case kindDuration:
		return "duration"
	case kindCount:
		return "count"
	case kindSize:
		return "size"
	case kindText:
		return "text"
	case kindBool:
		return "bool"
	default:
		return "untagged word"
	}
}

func (k valKind) isNumeric() bool {
	return k >= kindPlain && k <= kindSize
}

type unitSpec struct {
	kind valKind
	mult uint64
}

var unitSpecs = map[string]unitSpec{
	"%":   {kindPercent, 1},
	"ms":  {kindDuration, 1},
	"s":   {kindDuration, 1_000},
	"m":   {kindDuration, 60_000},
	"h":   {kindDuration, 3_600_000},
	"d":   {kindDuration, 86_400_000},
	"k":   {kindCount, 1_000},
	"M":   {kindCount, 1_000_000},
	"G":   {kindCount, 1_000_000_000},
	"KiB": {kindSize, 1024},
	"MiB": {kindSize, 1048576},
	"GiB": {kindSize, 1073741824},
}

type inputForm uint8

const (
	inputGlyph inputForm = iota
	inputNum
	inputString
	inputBool
)

type namedInput struct {
	line        line
	name        string
	field       string
	form        inputForm
	vkind       valKind
	tokens      []uint16 // glyph or encoded string/num/bool default
	numDefault  uint64
	strDefault  string
	boolDefault bool
}

type wordSet struct {
	line      line
	name      string
	isPhrases bool
	members   []string
}

type exprKind uint8

const (
	exprLit exprKind = iota
	exprIdent
	exprBin        // left op right: plus, minus, times, divided by, percent of
	exprMinMax     // min(args...) / max(args...)
	exprFirstOf    // first of left
	exprAfter      // after left
	exprCountOf    // count of left
	exprCountTally // count of tally [word]
	exprLower      // lower left
	exprTrim       // trim left
	exprPrefer     // prefer args[0] over args[1] ... [if|unless preferCond]
	exprBestOf     // best of args[i] : scores[i], ... by op (highest|lowest) [tiebreak]
	exprCall       // refrain call: name(args...)
)

type expr struct {
	kind         exprKind
	vkind        valKind
	count        int
	name         string
	tokens       []uint16
	isStr        bool
	strVal       string
	isNum        bool
	numVal       uint64
	isBool       bool
	boolVal      bool
	isSelfCall   bool
	isRecCall    bool
	callTarget   *refrainDecl
	op           string
	tiebreak     string
	left         *expr
	right        *expr
	args         []*expr
	scores       []*expr
	preferCond   *cond
	preferUnless bool
}

type condKind uint8

const (
	condCmp     condKind = iota // left op right (== != < <= > >=)
	condBetween                 // left between lo and hi
	condSet                     // left op setName (in, any_in, all_in, none_in, starts, ends, contains)
	condEmpty                   // empty left
	condVote                    // quorum / majority / unanimous / veto over tally
	condNot                     // not a
	condAnd                     // a and b
	condOr                      // a or b
)

type cond struct {
	kind    condKind
	op      string
	left    *expr
	right   *expr
	lo, hi  *expr
	setName string
	a, b    *cond
}

type cellKind uint8

const (
	cellWild cellKind = iota
	cellCmp
	cellBetween
	cellSet
	cellEmpty
)

type matchCell struct {
	kind    cellKind
	neg     bool
	op      string
	right   *expr
	lo, hi  *expr
	setName string
}

type decisionDecl struct {
	line          line
	inputLine     int
	name          string
	defaults      []uint16
	namedInputs   []namedInput
	localSets     map[string]wordSet
	localSetOrder []string
	body          []*instruction
}

type refrainDecl struct {
	line      line
	name      string
	params    []string
	depth     int
	recursive bool
	totalWork int
	body      []*instruction
	recourse  *matchRow
	kindCache map[string]valKind
}

type blockScope struct {
	refrains    []*refrainDecl
	current     *refrainDecl
	inLoop      bool
	inEncore    bool
	hdrLine     line
	entryNames  map[string]value
	entryPaths  []grammar.Checker
	prevOutside map[string]value
	recRow      *matchRow
	bodyPaths   []grammar.Checker
	recPaths    []grammar.Checker
	recWork     int
}

type matchRow struct {
	line       line
	cells      []matchCell
	valExpr    *expr          // match_bind value RHS (also match_bind recourse fallback)
	failExpr   *expr          // match_bind fail RHS (also match_bind recourse fail)
	stmt       *instruction   // match_stmt single simple statement RHS
	isRecourse bool           // trailing recourse clause on match_bind/match_stmt or recourse_tail
	errVar     string         // optional `as IDENT` error binding on recourse handler
	body       []*instruction // statement body for match_stmt recourse or recourse_tail
	decision   *decisionDecl  // payload for op == "decision"
	refrain    *refrainDecl   // payload for op == "refrain"
	scope      *blockScope    // payload on sentinel ir[0] (_recourse/_decision/_refrain/_encore_guard)
}

// fari2Reserved holds the 98 reserved keywords under "fari 2" (docs/fari2.md §5.1).
var fari2Reserved = map[string]bool{
	"fari": true, "input": true, "memory": true, "codec": true, "gorilla": true,
	"retain": true, "page": true, "persist": true, "set": true, "phrases": true,
	"refrain": true, "depth": true, "return": true, "encore": true, "repeat": true,
	"for": true, "in": true, "last": true, "break": true, "if": true, "else": true,
	"end": true, "expect": true, "match": true, "fail": true, "serve": true,
	"remember": true, "recalled": true, "supervisor": true, "under": true,
	"restarts": true, "spawn": true, "as": true, "when": true, "receives": true,
	"reply": true, "confident": true, "pause": true, "resume": true, "migrate": true,
	"to": true, "send": true, "await": true, "all": true, "any": true, "none": true,
	"count": true, "of": true, "within": true, "replied": true, "members": true,
	"index": true, "previous": true, "observation": true, "decision": true,
	"starts": true, "ends": true, "contains": true, "empty": true, "after": true,
	"and": true, "or": true, "not": true, "plus": true, "minus": true, "times": true,
	"divided": true, "percent": true, "min": true, "max": true, "between": true,
	"grant": true, "deny": true, "defer": true, "escalate": true, "unless": true,
	"because": true, "recourse": true, "prefer": true, "over": true, "best": true,
	"by": true, "highest": true, "lowest": true, "tiebreak": true, "first": true,
	"lexical": true, "rest": true, "quorum": true, "majority": true,
	"unanimous": true, "veto": true, "abstain": true, "tally": true,
	"true": true, "false": true, "lower": true, "trim": true,
}

var (
	singleSegRoute = regexp.MustCompile(`^/([a-z][a-z0-9_]*)$`)
	framePrefix    = regexp.MustCompile(`^[a-z][a-z0-9_]*\s*=\s*[ab]\s+<[a-z]+>`)
	boolFrame      = regexp.MustCompile(`^([a-z][a-z0-9_]*\s*=\s*[ab]\s+<[a-z]+>)\s+(true|false)(\s+@[a-z][a-z0-9_]*)?$`)
	boolExprMarker = &expr{vkind: kindBool}
)

func (c *compiler) isReserved(name string) bool {
	if c.version >= 2 {
		return fari2Reserved[name]
	}
	return name == "input"
}

func (c *compiler) checkBindName(l line, name string) error {
	if !identifier.MatchString(name) {
		return l.err("invalid name %q", name)
	}
	if c.isReserved(name) {
		return l.err("duplicate or reserved name %q", name)
	}
	if _, ok := c.names[name]; ok {
		return l.err("duplicate or reserved name %q", name)
	}
	if _, ok := c.sets[name]; ok {
		return l.err("duplicate or reserved name %q", name)
	}
	if c.memory != "" && c.memory == name {
		return l.err("duplicate or reserved name %q", name)
	}
	if c.lookupRefrain(name) != nil {
		return l.err("duplicate or reserved name %q", name)
	}
	return nil
}

func snakeToPascal(s string) string {
	var b strings.Builder
	for part := range strings.SplitSeq(s, "_") {
		if part == "" {
			continue
		}
		if part[0] >= 'a' && part[0] <= 'z' {
			b.WriteByte(part[0] - 'a' + 'A')
			b.WriteString(part[1:])
		} else {
			b.WriteString(part)
		}
	}
	return b.String()
}

// encodeUint64 returns the canonical big-endian base-16 nibble encoding of n:
// 0 -> [0], and n > 0 -> shortest 1..16-symbol slice with leading nibble 1..15.
func encodeUint64(n uint64) []uint16 {
	if n == 0 {
		return []uint16{0}
	}
	var buf [16]uint16
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = uint16(n & 15)
		n >>= 4
	}
	return append([]uint16(nil), buf[i:]...)
}

func parseNumberOrUnit(l line, raw string) (valKind, uint64, []uint16, error) {
	i := 0
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
		i++
	}
	digits, suffix := raw[:i], raw[i:]
	if suffix == "" {
		n, toks, err := parseDecimal(l, digits)
		return kindPlain, n, toks, err
	}
	if strings.ContainsAny(raw, "._") {
		return kindUntagged, 0, nil, l.err("invalid decimal integer %q", raw)
	}
	n, _, err := parseDecimal(l, digits)
	if err != nil {
		return kindUntagged, 0, nil, err
	}
	us, ok := unitSpecs[suffix]
	if !ok {
		return kindUntagged, 0, nil, l.err("unknown unit suffix %q in %q", suffix, raw)
	}
	hi, scaled := bits.Mul64(n, us.mult)
	if hi != 0 {
		return kindUntagged, 0, nil, l.err("unit literal %q exceeds uint64 range", raw)
	}
	return us.kind, scaled, encodeUint64(scaled), nil
}

func parseDecimal(l line, raw string) (uint64, []uint16, error) {
	if raw == "" {
		return 0, nil, l.err("expected unsigned decimal integer")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, nil, l.err("invalid decimal integer %q", raw)
		}
	}
	if len(raw) > 1 && raw[0] == '0' {
		return 0, nil, l.err("leading zeros are not allowed in decimal integer %q", raw)
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, nil, l.err("decimal integer %q exceeds uint64 range", raw)
	}
	return n, encodeUint64(n), nil
}

type tokKind uint8

const (
	tokWord tokKind = iota
	tokNum
	tokString
	tokGlyph
	tokOp
	tokEOF
)

type tok struct {
	kind tokKind
	text string
}

func isWordStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isWordCont(b byte) bool {
	return isWordStart(b) || (b >= '0' && b <= '9')
}

func isGlyphGroup(s string, i int) bool {
	return i+3 < len(s) && s[i] == '<' && s[i+1] >= '0' && s[i+1] <= '9' && s[i+2] >= '0' && s[i+2] <= '9' && s[i+3] == '>'
}

func lexLine(l line, s string) ([]tok, error) {
	var out []tok
	i := 0
	for i < len(s) {
		ch := s[i]
		if ch == ' ' || ch == '\t' || ch == '\r' {
			i++
			continue
		}
		if ch == '"' {
			j := i + 1
			for j < len(s) && s[j] != '"' {
				j++
			}
			if j >= len(s) {
				return nil, l.err("unterminated string literal")
			}
			out = append(out, tok{kind: tokString, text: s[i+1 : j]})
			i = j + 1
			continue
		}
		if ch == '<' {
			if i+1 < len(s) && s[i+1] == '=' {
				out = append(out, tok{kind: tokOp, text: "<="})
				i += 2
				continue
			}
			if i+1 < len(s) && s[i+1] == '>' {
				out = append(out, tok{kind: tokGlyph, text: "<>"})
				i += 2
				continue
			}
			if isGlyphGroup(s, i) {
				j := i
				for isGlyphGroup(s, j) {
					j += 4
				}
				if j < len(s) && s[j] == '<' {
					return nil, l.err("malformed glyph literal near %q", s[j:])
				}
				out = append(out, tok{kind: tokGlyph, text: s[i:j]})
				i = j
				continue
			}
			out = append(out, tok{kind: tokOp, text: "<"})
			i++
			continue
		}
		if i+1 < len(s) {
			two := s[i : i+2]
			if two == "==" || two == "!=" || two == ">=" || two == "->" {
				out = append(out, tok{kind: tokOp, text: two})
				i += 2
				continue
			}
		}
		if ch == '>' || ch == '=' || ch == '|' || ch == '(' || ch == ')' || ch == ',' || ch == ':' || ch == '$' || ch == '@' || ch == '-' || ch == '+' {
			out = append(out, tok{kind: tokOp, text: string(ch)})
			i++
			continue
		}
		if ch >= '0' && ch <= '9' {
			j := i + 1
			for j < len(s) && (isWordCont(s[j]) || s[j] == '.' || s[j] == '%') {
				j++
			}
			out = append(out, tok{kind: tokNum, text: s[i:j]})
			i = j
			continue
		}
		if isWordStart(ch) {
			j := i + 1
			for j < len(s) && isWordCont(s[j]) {
				j++
			}
			out = append(out, tok{kind: tokWord, text: s[i:j]})
			i = j
			continue
		}
		return nil, l.err("unexpected character %q", ch)
	}
	return out, nil
}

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
			return &expr{kind: exprLit, vkind: kindBool, count: 1, tokens: []uint16{1}, isBool: true, boolVal: true}, nil
		}
		if t.text == "false" {
			p.pos++
			return &expr{kind: exprLit, vkind: kindBool, count: 1, tokens: []uint16{0}, isBool: true, boolVal: false}, nil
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
	kinds := []valKind{first.vkind}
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
	var candKinds, scoreKinds []valKind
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
		var kinds []valKind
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
		if !identifier.MatchString(t.text) {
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
		if nameTok.kind != tokWord || !identifier.MatchString(nameTok.text) {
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
		if nameTok.kind != tokWord || !identifier.MatchString(nameTok.text) {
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
		if nameTok.kind != tokWord || !identifier.MatchString(nameTok.text) {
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
		if nameTok.kind != tokWord || !identifier.MatchString(nameTok.text) {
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

func splitTopLevel(l line, toks []tok, sep string) ([][]tok, error) {
	var parts [][]tok
	depth, start := 0, 0
	for i, t := range toks {
		if t.kind == tokOp {
			switch t.text {
			case "(":
				depth++
			case ")":
				depth--
				if depth < 0 {
					return nil, l.err("unexpected ')'")
				}
			case sep:
				if depth == 0 {
					parts = append(parts, toks[start:i])
					start = i + 1
				}
			}
		}
	}
	if depth != 0 {
		return nil, l.err("unclosed '('")
	}
	parts = append(parts, toks[start:])
	return parts, nil
}

func (c *compiler) parseInputs() error {
	seenFields := make(map[string]string, len(c.namedInputs))
	for _, prev := range c.namedInputs {
		seenFields[prev.field] = prev.name
	}
	for len(c.lines) > 0 {
		l := c.lines[0]
		if l.text != "input" && !strings.HasPrefix(l.text, "input ") && !strings.HasPrefix(l.text, "input\t") {
			break
		}
		toks, err := lexLine(l, l.text)
		if err != nil {
			return err
		}
		if len(toks) == 1 {
			return l.err("expected input followed by default symbols")
		}
		if c.version == 1 {
			if len(toks) != 2 || toks[1].kind != tokGlyph {
				return l.err("expected input followed by default symbols")
			}
			tokens, err := c.parseGlyphs(toks[1].text, c.lim.InputSymbols)
			if err != nil {
				return l.err("%v", err)
			}
			c.names["input"] = value{count: c.lim.InputSymbols}
			c.defaults = tokens
			c.inputLine = l.num
			c.lines = c.lines[1:]
			break
		}
		// fari 2: either at most one legacy "input <glyphs>" or one or more named "input NAME DEFAULT".
		if toks[1].kind == tokGlyph {
			if len(c.namedInputs) > 0 {
				return l.err("cannot mix named input declarations with unnamed input")
			}
			if c.defaults != nil {
				return l.err("duplicate unnamed input declaration")
			}
			if len(toks) != 2 {
				return l.err("expected input followed by default symbols")
			}
			tokens, err := c.parseGlyphs(toks[1].text, c.lim.InputSymbols)
			if err != nil {
				return l.err("%v", err)
			}
			c.names["input"] = value{count: c.lim.InputSymbols}
			c.defaults = tokens
			c.inputLine = l.num
			c.lines = c.lines[1:]
			continue
		}
		if toks[1].kind != tokWord {
			return l.err("expected input NAME DEFAULT or input <glyphs>")
		}
		if c.defaults != nil {
			return l.err("cannot mix named input declarations with unnamed input")
		}
		name := toks[1].text
		if err := c.checkBindName(l, name); err != nil {
			return err
		}
		if len(toks) < 3 {
			return l.err("input %q requires a default literal", name)
		}
		if len(toks) > 3 {
			return l.err("unexpected trailing token %q in input %q", toks[3].text, name)
		}
		field := snakeToPascal(name)
		if prev, ok := seenFields[field]; ok {
			return l.err("input %q collides with %q on Go field %q", name, prev, field)
		}
		seenFields[field] = name
		ni := namedInput{line: l, name: name, field: field}
		switch def := toks[2]; def.kind {
		case tokGlyph:
			tokens, err := c.parseGlyphs(def.text, c.lim.InputSymbols)
			if err != nil {
				return l.err("%v", err)
			}
			ni.form, ni.vkind, ni.tokens = inputGlyph, kindUntagged, tokens
			c.names[name] = value{count: c.lim.InputSymbols, vkind: kindUntagged}
		case tokString:
			tokens, err := textSymbolsLimit(l, def.text, c.lim.LiteralBytes)
			if err != nil {
				return err
			}
			ni.form, ni.vkind, ni.tokens, ni.strDefault = inputString, kindText, tokens, def.text
			c.names[name] = value{count: c.lim.InputSymbols, vkind: kindText}
		case tokNum:
			vk, n, tokens, err := parseNumberOrUnit(l, def.text)
			if err != nil {
				return err
			}
			ni.form, ni.vkind, ni.tokens, ni.numDefault = inputNum, vk, tokens, n
			c.names[name] = value{count: 16, vkind: vk}
		case tokWord:
			if def.text != "true" && def.text != "false" {
				return l.err("input %q default must be a glyph, string, bool, or unsigned decimal literal", name)
			}
			bv := def.text == "true"
			tokens := []uint16{0}
			if bv {
				tokens = []uint16{1}
			}
			ni.form, ni.vkind, ni.tokens, ni.boolDefault = inputBool, kindBool, tokens, bv
			c.names[name] = value{count: 1, vkind: kindBool}
		default:
			return l.err("input %q default must be a glyph, string, bool, or unsigned decimal literal", name)
		}
		c.namedInputs = append(c.namedInputs, ni)
		c.lines = c.lines[1:]
	}
	return nil
}

func (c *compiler) parseSets() error {
	allowRefrain := !inDecisionGuard(c.ir)
	for len(c.lines) > 0 {
		l := c.lines[0]
		isSet := isWordHead(l.text, "set")
		isPhrases := isWordHead(l.text, "phrases")
		isRefrain := allowRefrain && isWordHead(l.text, "refrain")
		if !isSet && !isPhrases && !isRefrain {
			break
		}
		if isRefrain {
			c.lines = c.lines[1:]
			toks, err := lexLine(l, l.text)
			if err != nil {
				return err
			}
			if err := c.parseRefrain(l, toks); err != nil {
				return err
			}
			continue
		}
		toks, err := lexLine(l, l.text)
		if err != nil {
			return err
		}
		if len(toks) != 3 || toks[1].kind != tokWord || toks[2].kind != tokString {
			return l.err("expected %s NAME \"...\"", toks[0].text)
		}
		name := toks[1].text
		if err := c.checkBindName(l, name); err != nil {
			return err
		}
		raw := toks[2].text
		if _, err := textSymbolsLimit(l, raw, c.lim.LiteralBytes); err != nil {
			return err
		}
		var members []string
		seen := map[string]bool{}
		if isSet {
			fields := strings.Fields(raw)
			if len(fields) == 0 {
				return l.err("set %q must contain at least one word", name)
			}
			for _, w := range fields {
				if !seen[w] {
					seen[w] = true
					members = append(members, w)
				}
			}
		} else {
			if raw == "" {
				return l.err("phrases %q must contain at least one phrase", name)
			}
			for item := range strings.SplitSeq(raw, ",") {
				trimmed := strings.Trim(item, " ")
				if trimmed == "" {
					return l.err("phrases %q contains an empty entry", name)
				}
				if !seen[trimmed] {
					seen[trimmed] = true
					members = append(members, trimmed)
				}
			}
		}
		c.sets[name] = wordSet{line: l, name: name, isPhrases: isPhrases, members: members}
		c.setOrder = append(c.setOrder, name)
		c.lines = c.lines[1:]
	}
	if allowRefrain && hasRefrainInIR(c.ir) && len(c.lines) > 0 {
		first := strings.Fields(c.lines[0].text)
		if (first[0] == "when" || first[0] == "spawn" || first[0] == "supervisor" || first[0] == "pool") && (len(first) < 2 || first[1] != "=") {
			return c.lines[0].err("refrain declarations are not yet supported in actor programs")
		}
	}
	return nil
}

func (c *compiler) mergePaths(candidates []grammar.Checker, outer map[string]value, l line) error {
	if c.exactPaths {
		c.paths = candidates
		return nil
	}
	liveIDs := make(map[string]bool, len(outer))
	for _, v := range outer {
		if v.id != "" {
			liveIDs[v.id] = true
		}
	}
	for i := range candidates {
		candidates[i].Retain(liveIDs)
	}
	for i := 1; i < len(candidates); i++ {
		if err := candidates[0].Join(candidates[i]); err != nil {
			return l.err("%v", err)
		}
	}
	c.paths = candidates[:1]
	return nil
}

func (c *compiler) parseCondLine(l line, toks []tok) (*cond, error) {
	if len(toks) == 0 {
		return nil, l.err("expected condition")
	}
	p := exprParser{c: c, line: l, toks: toks}
	cd, err := p.parseCond()
	if err != nil {
		return nil, err
	}
	if p.pos != len(toks) {
		return nil, l.err("unexpected %q in condition", toks[p.pos].text)
	}
	return cd, nil
}

func (c *compiler) parseExprLine(l line, toks []tok) (*expr, error) {
	if len(toks) == 0 {
		return nil, l.err("expected value expression")
	}
	p := exprParser{c: c, line: l, toks: toks}
	e, err := p.parseValueExpr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(toks) {
		return nil, l.err("unexpected %q in expression", toks[p.pos].text)
	}
	return e, nil
}

func newServeInstr(l line, path, copyName string, v value, unless *cond) *instruction {
	ins := &instruction{line: l, op: "serve", name: path, copyName: copyName, cond: unless}
	if v.vkind == kindBool {
		ins.expr = boolExprMarker
	}
	return ins
}

func (c *compiler) parseFari2Frame(l line, badMsg string) (*instruction, error) {
	fl := l
	boolLit := false
	if q := quoted.FindStringSubmatch(fl.text); q != nil {
		tokens, err := textSymbolsLimit(fl, q[2], c.lim.LiteralBytes)
		if err != nil {
			return nil, err
		}
		fl.text = q[1] + notation.Spell(tokens) + q[3]
	} else if bf := boolFrame.FindStringSubmatch(fl.text); bf != nil {
		glyph := "<00>"
		if bf[2] == "true" {
			glyph = "<01>"
		}
		fl.text = bf[1] + glyph + bf[3]
		boolLit = true
	}
	m := send.FindStringSubmatch(fl.text)
	if m == nil {
		return nil, l.err("%s", badMsg)
	}
	copyBool := m[5] != "" && c.names[m[5]].vkind == kindBool
	ins, err := c.buildFrame(fl, m)
	if err != nil {
		return nil, err
	}
	if (boolLit || copyBool) && ins.kind != "part" && ins.kind != "end" && ins.kind != "cancel" {
		v := c.names[ins.name]
		v.vkind = kindBool
		c.names[ins.name] = v
	}
	return ins, nil
}

func (c *compiler) parseFari2Simple(l line) (*instruction, error) {
	if c.currentRefrain() != nil {
		if err := rejectRefrainImpureHead(l); err != nil {
			return nil, err
		}
	}
	if m := memoryOp.FindStringSubmatch(l.text); m != nil && m[1] == "remember" {
		for _, name := range m[2:4] {
			v, err := c.payload(l, name)
			if err != nil {
				return nil, err
			}
			if v.id == "" || v.count == 0 {
				return nil, l.err("memory needs nonempty verified receipts")
			}
		}
		return &instruction{line: l, op: "remember", left: m[2], right: m[3], threshold: m[4]}, nil
	}
	if ins, matched, err := c.parseServeWithUnless(l); matched {
		return ins, err
	}
	if m := serve.FindStringSubmatch(l.text); m != nil {
		if c.outside != nil {
			if c.inEncore() {
				return nil, l.err("serve is not allowed inside encore")
			}
			return nil, l.err("serve must be outside a loop")
		}
		v, err := c.payload(l, m[2])
		if err != nil {
			return nil, err
		}
		if v.id == "" || v.count == 0 {
			return nil, l.err("serve needs a nonempty verified receipt")
		}
		return newServeInstr(l, m[1], m[2], v, nil), nil
	}
	if framePrefix.MatchString(l.text) {
		return c.parseFari2Frame(l, "invalid frame send")
	}
	toks, err := lexLine(l, l.text)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, l.err("expected statement")
	}
	if toks[0].kind == tokWord && toks[0].text == "rest" {
		if len(toks) != 1 {
			return nil, l.err("rest takes no arguments")
		}
		return &instruction{line: l, op: "rest"}, nil
	}
	if toks[0].kind == tokWord && toks[0].text == "break" {
		if len(toks) != 1 {
			return nil, l.err("break takes no arguments")
		}
		if c.outside == nil || !c.inActualLoop() {
			return nil, l.err("break requires a loop")
		}
		if err := c.finish(); err != nil {
			return nil, l.err("finish streams before break: %v", err)
		}
		return &instruction{line: l, op: "break"}, nil
	}
	if toks[0].kind == tokWord && toks[0].text == "return" {
		return c.parseReturnStmt(l, toks[1:])
	}
	if toks[0].kind == tokWord && toks[0].text == "fail" {
		return c.parseFailStmt(l, toks[1:])
	}
	if toks[0].kind == tokWord && isRulingWord(toks[0].text) {
		return c.parseRulingStmt(l, toks[0].text, toks[1:])
	}
	if toks[0].kind == tokWord && toks[0].text == "recourse" {
		return c.parseRecourseLadder(l, toks[1:])
	}
	if toks[0].kind == tokWord && toks[0].text == "expect" {
		return c.parseExpect(l, toks[1:])
	}
	if len(toks) >= 2 && toks[0].kind == tokWord && toks[1].kind == tokOp && toks[1].text == "=" {
		return c.parseBindStmt(l, toks[0].text, toks[2:])
	}
	return nil, l.err("expected a simple statement in match row")
}

func isWordHead(s, w string) bool {
	return s == w || strings.HasPrefix(s, w+" ") || strings.HasPrefix(s, w+"\t")
}

func isRulingWord(w string) bool {
	return w == "grant" || w == "deny" || w == "defer" || w == "escalate"
}

func findTopLevelTokWord(l line, toks []tok, word string) (int, error) {
	depth, idx := 0, -1
	for i, t := range toks {
		if t.kind == tokOp {
			if t.text == "(" {
				depth++
			} else if t.text == ")" {
				depth--
			}
		} else if depth == 0 && t.kind == tokWord && t.text == word {
			if idx >= 0 {
				return -1, l.err("duplicate %q", word)
			}
			idx = i
		}
	}
	return idx, nil
}

func (c *compiler) splitUnless(l line, rest []tok) ([]tok, *cond, error) {
	uIdx, err := findTopLevelTokWord(l, rest, "unless")
	if err != nil {
		return nil, nil, err
	}
	if uIdx < 0 {
		return rest, nil, nil
	}
	if uIdx+1 >= len(rest) {
		return nil, nil, l.err("expected condition after 'unless'")
	}
	cd, err := c.parseCondLine(l, rest[uIdx+1:])
	if err != nil {
		return nil, nil, err
	}
	return rest[:uIdx], cd, nil
}

func (c *compiler) parseFailStmt(l line, rest []tok) (*instruction, error) {
	body, unless, err := c.splitUnless(l, rest)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, l.err("fail requires a message expression")
	}
	msg, err := c.parseExprLine(l, body)
	if err != nil {
		return nil, err
	}
	if msg.vkind == kindBool {
		return nil, l.err("fail requires text, not bool")
	}
	return &instruction{line: l, op: "fail", expr: msg, cond: unless}, nil
}

func (c *compiler) parseServeWithUnless(l line) (*instruction, bool, error) {
	if !isWordHead(l.text, "serve") {
		return nil, false, nil
	}
	idx := findTopLevelWord(l.text, "unless")
	if idx < 0 {
		return nil, false, nil
	}
	head := strings.TrimSpace(l.text[:idx])
	tail := strings.TrimSpace(l.text[idx+len("unless"):])
	if c.outside != nil {
		if c.inEncore() {
			return nil, true, l.err("serve is not allowed inside encore")
		}
		return nil, true, l.err("serve must be outside a loop")
	}
	m := serve.FindStringSubmatch(head)
	if m == nil {
		return nil, true, l.err("expected serve /path $name before 'unless'")
	}
	v, err := c.payload(l, m[2])
	if err != nil {
		return nil, true, err
	}
	if v.id == "" || v.count == 0 {
		return nil, true, l.err("serve needs a nonempty verified receipt")
	}
	tailToks, err := lexLine(l, tail)
	if err != nil {
		return nil, true, err
	}
	if dup, err := findTopLevelTokWord(l, tailToks, "unless"); err != nil || dup >= 0 {
		return nil, true, l.err("duplicate \"unless\"")
	}
	if len(tailToks) == 0 {
		return nil, true, l.err("expected condition after 'unless'")
	}
	cd, err := c.parseCondLine(l, tailToks)
	if err != nil {
		return nil, true, err
	}
	return newServeInstr(l, m[1], m[2], v, cd), true, nil
}

func (c *compiler) parseRulingStmt(l line, kind string, rest []tok) (*instruction, error) {
	beforeUnless, unless, err := c.splitUnless(l, rest)
	if err != nil {
		return nil, err
	}
	bIdx, err := findTopLevelTokWord(l, beforeUnless, "because")
	if err != nil {
		return nil, err
	}
	valToks := beforeUnless
	var reason *expr
	if bIdx >= 0 {
		valToks = beforeUnless[:bIdx]
		if bIdx+1 >= len(beforeUnless) {
			return nil, l.err("expected message expression after 'because'")
		}
		reason, err = c.parseExprLine(l, beforeUnless[bIdx+1:])
		if err != nil {
			return nil, err
		}
		if reason.vkind == kindBool {
			return nil, l.err("because requires text, not bool")
		}
	}
	var val *expr
	if len(valToks) > 0 {
		val, err = c.parseExprLine(l, valToks)
		if err != nil {
			return nil, err
		}
	}
	c.sends++
	return &instruction{line: l, op: "ruling", kind: kind, expr: val, reason: reason, cond: unless}, nil
}

func (c *compiler) parseRecourseLadder(l line, rest []tok) (*instruction, error) {
	if len(rest) == 0 {
		return nil, l.err("recourse ladder requires at least one expression")
	}
	if rest[0].kind == tokWord && rest[0].text == "as" {
		return nil, l.err("recourse ladder cannot start with reserved word 'as'")
	}
	beforeUnless, unless, err := c.splitUnless(l, rest)
	if err != nil {
		return nil, err
	}
	if len(beforeUnless) == 0 {
		return nil, l.err("recourse ladder requires at least one expression")
	}
	p := exprParser{c: c, line: l, toks: beforeUnless}
	var items []*expr
	for {
		if p.peek().kind == tokEOF || (p.peek().kind == tokOp && p.peek().text == ",") {
			return nil, l.err("empty item in recourse ladder")
		}
		e, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		if e.vkind == kindBool {
			return nil, l.err("recourse ladder cannot contain bool")
		}
		items = append(items, e)
		if p.peek().kind == tokOp && p.peek().text == "," {
			p.pos++
			continue
		}
		break
	}
	if p.pos != len(beforeUnless) {
		return nil, l.err("unexpected %q in recourse ladder", beforeUnless[p.pos].text)
	}
	c.sends++
	return &instruction{line: l, op: "recourse_ladder", matchCols: items, cond: unless}, nil
}

func (c *compiler) parseBindStmt(l line, name string, rest []tok) (*instruction, error) {
	if err := c.checkBindName(l, name); err != nil {
		return nil, err
	}
	if len(rest) == 0 {
		return nil, l.err("expected expression after '='")
	}
	rIdx, err := findTopLevelTokWord(l, rest, "recourse")
	if err != nil {
		return nil, err
	}
	rhsToks := rest
	var fb *expr
	if rIdx >= 0 {
		rhsToks = rest[:rIdx]
		if len(rhsToks) == 0 {
			return nil, l.err("expected expression before 'recourse'")
		}
		if rIdx+1 >= len(rest) {
			return nil, l.err("expected fallback expression after 'recourse'")
		}
		fb, err = c.parseExprLine(l, rest[rIdx+1:])
		if err != nil {
			return nil, err
		}
	}
	rhs, err := c.parseExprLine(l, rhsToks)
	if err != nil {
		return nil, err
	}
	vk, cnt := rhs.vkind, rhs.count
	if fb != nil {
		ep := exprParser{c: c, line: l}
		vk, err = ep.unifyAnyKind("recourse", rhs.vkind, fb.vkind)
		if err != nil {
			return nil, err
		}
		if fb.count > cnt {
			cnt = fb.count
		}
	}
	ins := &instruction{line: l, op: "bind", name: name, expr: rhs, reason: fb}
	c.names[name] = value{count: cnt, vkind: vk, definition: ins}
	return ins, nil
}

func parseRecourseHeader(l line, toks []tok) (string, error) {
	if len(toks) == 1 && toks[0].kind == tokWord && toks[0].text == "recourse" {
		return "", nil
	}
	if len(toks) == 3 && toks[0].kind == tokWord && toks[0].text == "recourse" &&
		toks[1].kind == tokWord && toks[1].text == "as" && toks[2].kind == tokWord {
		return toks[2].text, nil
	}
	return "", l.err("expected 'recourse' or 'recourse as NAME'")
}

func inRecourseGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_recourse_guard"
}

func inDecisionGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_decision_guard"
}

func inRefrainGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_refrain_guard"
}

func inEncoreGuard(ir []*instruction) bool {
	return len(ir) > 0 && ir[0].op == "_encore_guard"
}

func newScopeGuard(op string, sc *blockScope) *instruction {
	return &instruction{op: op, matchRows: []matchRow{{scope: sc}}}
}

func (c *compiler) currentScope() *blockScope {
	if len(c.ir) > 0 && len(c.ir[0].matchRows) > 0 {
		return c.ir[0].matchRows[0].scope
	}
	return nil
}

func (c *compiler) visibleRefrains() []*refrainDecl {
	if sc := c.currentScope(); sc != nil {
		return sc.refrains
	}
	var out []*refrainDecl
	for _, ins := range c.ir {
		if ins.op == "refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].refrain != nil {
			out = append(out, ins.matchRows[0].refrain)
		}
	}
	return out
}

func (c *compiler) currentRefrain() *refrainDecl {
	if sc := c.currentScope(); sc != nil {
		return sc.current
	}
	return nil
}

func (c *compiler) inEncore() bool {
	if sc := c.currentScope(); sc != nil {
		return sc.inEncore
	}
	return false
}

func (c *compiler) lookupRefrain(name string) *refrainDecl {
	if cur := c.currentRefrain(); cur != nil && cur.name == name {
		return cur
	}
	for _, r := range c.visibleRefrains() {
		if r.name == name {
			return r
		}
	}
	return nil
}

func (c *compiler) hasLaterRefrain(name string) bool {
	for _, l := range c.lines {
		if !isWordHead(l.text, "refrain") {
			continue
		}
		toks, err := lexLine(l, l.text)
		if err == nil && len(toks) >= 2 && toks[1].kind == tokWord && toks[1].text == name {
			return true
		}
	}
	return false
}

func hasRefrainInIR(ir []*instruction) bool {
	for _, ins := range ir {
		if ins.op == "refrain" {
			return true
		}
	}
	return false
}

func hasUnclosedLoop(ir []*instruction) bool {
	var stack []bool
	for _, ins := range ir {
		switch ins.op {
		case "repeat", "recent":
			stack = append(stack, true)
		case "if":
			stack = append(stack, false)
		case "end":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	for _, isLoop := range stack {
		if isLoop {
			return true
		}
	}
	return false
}

func (c *compiler) inActualLoop() bool {
	if sc := c.currentScope(); sc != nil && sc.inLoop {
		return true
	}
	return hasUnclosedLoop(c.ir)
}

func hasDecisionInIR(ir []*instruction) bool {
	for _, ins := range ir {
		if ins.op == "decision" {
			return true
		}
	}
	return false
}

func unclosedBlockDepth(ir []*instruction) int {
	d := 0
	for _, ins := range ir {
		switch ins.op {
		case "if", "repeat", "recent":
			d++
		case "end":
			d--
		}
	}
	return d
}

func clonePaths(paths []grammar.Checker) []grammar.Checker {
	out := make([]grammar.Checker, len(paths))
	for i := range paths {
		out[i] = paths[i].Clone()
	}
	return out
}

func (c *compiler) parseRecourseBlock(l line, errVar string, outer map[string]value, paths []grammar.Checker, endLine line, endCtx, label string) ([]*instruction, []grammar.Checker, error) {
	childScope := &blockScope{
		refrains: c.visibleRefrains(),
		current:  c.currentRefrain(),
		inLoop:   c.inActualLoop(),
	}
	savedIR, savedNames := c.ir, c.names
	defer func() {
		c.ir, c.names = savedIR, savedNames
	}()
	c.names = maps.Clone(outer)
	c.paths = paths
	c.ir = []*instruction{newScopeGuard("_recourse_guard", childScope)}
	if errVar != "" {
		if err := c.checkBindName(l, errVar); err != nil {
			return nil, nil, err
		}
		c.names[errVar] = value{count: c.lim.InputSymbols, vkind: kindText}
	}
	if err := c.block(); err != nil {
		return nil, nil, err
	}
	if len(c.lines) == 0 {
		return nil, nil, endLine.err("missing end for %s", endCtx)
	}
	if c.lines[0].text != "end" {
		return nil, nil, c.lines[0].err("unexpected %q in %s", c.lines[0].text, label)
	}
	body := c.ir[1:]
	if len(body) == 0 {
		return nil, nil, l.err("empty recourse block; use rest")
	}
	if childScope.current != nil {
		if err := checkRefrainPure(body); err != nil {
			return nil, nil, err
		}
	}
	if err := c.finish(); err != nil {
		return nil, nil, l.err("finish streams inside %s: %v", endCtx, err)
	}
	return body, c.paths, nil
}

func (c *compiler) parseMatchBindRHS(rl line, rhsText string, isRecourse bool, boundKind *valKind, maxCount *int) (*expr, *expr, error) {
	rhsToks, err := lexLine(rl, rhsText)
	if err != nil {
		return nil, nil, err
	}
	if len(rhsToks) == 0 {
		if isRecourse {
			return nil, nil, rl.err("expected result after '->' in recourse")
		}
		return nil, nil, rl.err("expected result after '->' in match row")
	}
	if rhsToks[0].kind == tokWord && rhsToks[0].text == "rest" {
		return nil, nil, rl.err("rest is not allowed on the right-hand side of a match binding")
	}
	if rhsToks[0].kind == tokWord && rhsToks[0].text == "fail" {
		if len(rhsToks) < 2 {
			return nil, nil, rl.err("fail requires a message expression")
		}
		fe, err := c.parseExprLine(rl, rhsToks[1:])
		if err != nil {
			return nil, nil, err
		}
		if fe.vkind == kindBool {
			return nil, nil, rl.err("fail requires text, not bool")
		}
		return nil, fe, nil
	}
	ve, err := c.parseExprLine(rl, rhsToks)
	if err != nil {
		return nil, nil, err
	}
	if ve.count > *maxCount {
		*maxCount = ve.count
	}
	if ve.vkind != kindUntagged {
		if *boundKind != kindUntagged && *boundKind != ve.vkind {
			if isRecourse {
				return nil, nil, rl.err("match recourse returns incompatible kind %s (expected %s)", ve.vkind, *boundKind)
			}
			return nil, nil, rl.err("match rows return incompatible kinds %s and %s", *boundKind, ve.vkind)
		}
		*boundKind = ve.vkind
	}
	return ve, nil, nil
}

func (c *compiler) parseTailRecourse(l line, toks []tok) error {
	if inRecourseGuard(c.ir) {
		return l.err("duplicate recourse block")
	}
	if c.outside != nil || unclosedBlockDepth(c.ir) != 0 {
		return l.err("recourse handler block is only allowed on match or once at program tail")
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams before recourse: %v", err)
	}
	errVar, err := parseRecourseHeader(l, toks)
	if err != nil {
		return err
	}
	// Handler sees only program inputs (id == "" && definition == nil) and sets,
	// because bindings created inside the guarded body may not have executed.
	entryNames := make(map[string]value)
	for k, v := range c.names {
		if v.id == "" && v.definition == nil {
			entryNames[k] = v
		}
	}
	inDec := inDecisionGuard(c.ir)
	split := 0
	for split < len(c.ir) && (c.ir[split].op == "memory" || c.ir[split].op == "refrain" || c.ir[split].op == "_decision_guard") {
		split++
	}
	memIR := append([]*instruction(nil), c.ir[:split]...)
	guardedBody := append([]*instruction(nil), c.ir[split:]...)
	savedPaths := c.paths

	handlerBody, handlerPaths, err := c.parseRecourseBlock(l, errVar, entryNames, []grammar.Checker{grammar.NewCheckerV1()}, l, "recourse", "recourse block")
	if err != nil {
		return err
	}
	if !inDec {
		c.lines = c.lines[1:]
		if len(c.lines) > 0 {
			if isWordHead(c.lines[0].text, "recourse") {
				return c.lines[0].err("duplicate program-level recourse block")
			}
			return c.lines[0].err("program-level recourse must be the final block in the program")
		}
	}
	if err := c.mergePaths(append(savedPaths, handlerPaths...), entryNames, l); err != nil {
		return err
	}
	c.names = entryNames
	c.ir = append(memIR, &instruction{
		line: l,
		op:   "recourse_tail",
		matchRows: []matchRow{
			{body: guardedBody},
			{line: l, isRecourse: true, errVar: errVar, body: handlerBody},
		},
	})
	return nil
}

func (c *compiler) parseDecision(l line, toks []tok) error {
	if inDecisionGuard(c.ir) {
		return l.err("nested decision blocks are not allowed")
	}
	if inRecourseGuard(c.ir) || inRefrainGuard(c.ir) || inEncoreGuard(c.ir) || c.outside != nil || unclosedBlockDepth(c.ir) != 0 {
		return l.err("decision blocks are only allowed at top level")
	}
	if c.memory != "" {
		return l.err("memory declarations are not allowed with decision blocks")
	}
	for _, ins := range c.ir {
		if ins.op != "decision" && ins.op != "refrain" {
			return l.err("cannot mix decision blocks with top-level statements")
		}
	}
	if len(toks) != 2 || toks[1].kind != tokWord {
		return l.err("expected decision NAME")
	}
	name := toks[1].text
	if err := c.checkBindName(l, name); err != nil {
		return err
	}
	pascal := snakeToPascal(name)
	for _, ins := range c.ir {
		if ins.op == "decision" && (ins.name == name || snakeToPascal(ins.name) == pascal) {
			return l.err("decision %q collides with %q", name, ins.name)
		}
	}

	savedNames, savedSets, savedSetOrder := c.names, c.sets, c.setOrder
	savedNamedInputs, savedDefaults := c.namedInputs, c.defaults
	savedInputLine := c.inputLine
	savedIR, savedPaths := c.ir, c.paths
	savedBranches, savedSends, savedParts := c.branches, c.sends, c.parts
	restore := func() {
		c.names, c.sets, c.setOrder = savedNames, savedSets, savedSetOrder
		c.namedInputs, c.defaults = savedNamedInputs, savedDefaults
		c.inputLine = savedInputLine
		c.ir, c.paths = savedIR, savedPaths
		c.branches, c.sends, c.parts = savedBranches, savedSends, savedParts
	}
	defer restore()

	decRefrains := c.visibleRefrains()
	c.names = maps.Clone(savedNames)
	c.sets = maps.Clone(savedSets)
	c.setOrder = append([]string(nil), savedSetOrder...)
	c.namedInputs = append([]namedInput(nil), savedNamedInputs...)
	c.defaults = savedDefaults
	c.ir = []*instruction{newScopeGuard("_decision_guard", &blockScope{refrains: decRefrains})}
	c.paths = []grammar.Checker{grammar.NewCheckerV1()}
	c.branches, c.sends = 0, 0
	c.parts = map[string]int{}

	if err := c.parseInputs(); err != nil {
		return err
	}
	sharedSetCount := len(savedSetOrder)
	if err := c.parseSets(); err != nil {
		return err
	}
	var localSets map[string]wordSet
	var localSetOrder []string
	if len(c.setOrder) > sharedSetCount {
		localSetOrder = append([]string(nil), c.setOrder[sharedSetCount:]...)
		localSets = make(map[string]wordSet, len(localSetOrder))
		for _, sn := range localSetOrder {
			localSets[sn] = c.sets[sn]
		}
	}
	if err := c.block(); err != nil {
		return err
	}
	if len(c.lines) == 0 {
		return l.err("missing end for decision %q", name)
	}
	if c.lines[0].text != "end" {
		return c.lines[0].err("unexpected %q in decision %q", c.lines[0].text, name)
	}
	c.lines = c.lines[1:]
	body := append([]*instruction(nil), c.ir[1:]...)
	if len(body) == 0 {
		return l.err("empty decision %q", name)
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams inside decision %q: %v", name, err)
	}
	if c.sends == 0 {
		return l.err("decision %q requires at least one frame or ruling", name)
	}
	decl := &decisionDecl{
		line:          l,
		inputLine:     c.inputLine,
		name:          name,
		defaults:      c.defaults,
		namedInputs:   append([]namedInput(nil), c.namedInputs...),
		localSets:     localSets,
		localSetOrder: localSetOrder,
		body:          body,
	}
	savedIR = append(savedIR, &instruction{
		line:      l,
		op:        "decision",
		name:      name,
		matchRows: []matchRow{{decision: decl}},
	})
	savedSends++
	return nil
}

func (c *compiler) parseExpect(l line, rest []tok) (*instruction, error) {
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
				return nil, l.err("duplicate 'because' in expect")
			}
			becauseIdx = i
		}
	}
	var condToks []tok
	var reason *expr
	expectText := l.text
	if becauseIdx >= 0 {
		condToks = rest[:becauseIdx]
		if becauseIdx+1 >= len(rest) {
			return nil, l.err("expected message expression after 'because'")
		}
		var err error
		reason, err = c.parseExprLine(l, rest[becauseIdx+1:])
		if err != nil {
			return nil, err
		}
		if reason.vkind == kindBool {
			return nil, l.err("because requires text, not bool")
		}
		if idx := findTopLevelBecause(l.text); idx > 0 {
			expectText = strings.TrimSpace(l.text[:idx])
		}
	} else {
		condToks = rest
	}
	cd, err := c.parseCondLine(l, condToks)
	if err != nil {
		return nil, err
	}
	return &instruction{line: l, op: "expect", cond: cd, reason: reason, expectText: expectText}, nil
}

func findTopLevelBecause(s string) int {
	return findTopLevelWord(s, "because")
}

func findTopLevelWord(s, word string) int {
	inStr := false
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if s[i] == '(' {
			depth++
		} else if s[i] == ')' && depth > 0 {
			depth--
		} else if depth == 0 && strings.HasPrefix(s[i:], word) {
			beforeOK := i == 0 || !isWordCont(s[i-1])
			afterOK := i+len(word) == len(s) || !isWordCont(s[i+len(word)])
			if beforeOK && afterOK {
				return i
			}
		}
	}
	return -1
}

func (c *compiler) legacyCompareInstr(l line) (*instruction, bool, error) {
	m := compare.FindStringSubmatch(l.text)
	if m == nil || c.isReserved(m[2]) || c.isReserved(m[4]) {
		return nil, false, nil
	}
	lv, err := c.payload(l, m[2])
	if err != nil {
		return nil, true, err
	}
	rv, err := c.payload(l, m[4])
	if err != nil {
		return nil, true, err
	}
	if lv.vkind != kindUntagged && rv.vkind != kindUntagged && lv.vkind != rv.vkind {
		return nil, true, l.err("operator %s cannot compare %s and %s", m[3], lv.vkind, rv.vkind)
	}
	return &instruction{line: l, op: m[1], left: m[2], test: m[3], right: m[4]}, true, nil
}

// parseFari2Stmt handles fari 2 statements that go beyond fari 1 grammar.
// It returns handled=false when the line should fall through to fari 1 send/memory/serve handling.
func (c *compiler) parseFari2Stmt(l line) (bool, error) {
	if isWordHead(l.text, "refrain") {
		if c.currentRefrain() != nil {
			return true, l.err("nested refrain declarations are not allowed")
		}
		return true, l.err("refrain declarations must appear at top level before body statements")
	}
	if isWordHead(l.text, "decision") {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		return true, c.parseDecision(l, toks)
	}
	if hasDecisionInIR(c.ir) {
		return true, l.err("cannot mix decision blocks with top-level statements")
	}
	if c.currentRefrain() != nil {
		if err := rejectRefrainImpureHead(l); err != nil {
			return true, err
		}
	}
	if inDecisionGuard(c.ir) && isWordHead(l.text, "memory") {
		return true, l.err("memory declarations are not allowed inside decision blocks")
	}
	if isWordHead(l.text, "return") {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		ins, err := c.parseReturnStmt(l, toks[1:])
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, ins)
		return true, nil
	}
	if isWordHead(l.text, "encore") {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		return true, c.parseEncore(l, toks)
	}
	if l.text == "input" || strings.HasPrefix(l.text, "input ") || strings.HasPrefix(l.text, "input\t") {
		if inDecisionGuard(c.ir) {
			return true, l.err("input declarations must appear at the start of the decision")
		}
		return true, l.err("input declarations must appear immediately after 'fari %d'", c.version)
	}
	if l.text == "set" || strings.HasPrefix(l.text, "set ") || strings.HasPrefix(l.text, "set\t") ||
		l.text == "phrases" || strings.HasPrefix(l.text, "phrases ") || strings.HasPrefix(l.text, "phrases\t") {
		return true, l.err("set and phrases declarations must appear before body statements")
	}
	if l.text == "rest" || strings.HasPrefix(l.text, "rest ") || strings.HasPrefix(l.text, "rest\t") {
		if l.text != "rest" {
			return true, l.err("rest takes no arguments")
		}
		c.ir = append(c.ir, &instruction{line: l, op: "rest"})
		return true, nil
	}
	if isWordHead(l.text, "fail") {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		ins, err := c.parseFailStmt(l, toks[1:])
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, ins)
		return true, nil
	}
	for _, rw := range [4]string{"grant", "deny", "defer", "escalate"} {
		if isWordHead(l.text, rw) {
			toks, err := lexLine(l, l.text)
			if err != nil {
				return true, err
			}
			ins, err := c.parseRulingStmt(l, rw, toks[1:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
	}
	if isWordHead(l.text, "recourse") {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		if len(toks) == 1 || (len(toks) >= 2 && toks[1].kind == tokWord && toks[1].text == "as") {
			if (inRefrainGuard(c.ir) || inEncoreGuard(c.ir)) && unclosedBlockDepth(c.ir) == 0 {
				return true, c.parseBlockRecourse(l, toks)
			}
			return true, c.parseTailRecourse(l, toks)
		}
		ins, err := c.parseRecourseLadder(l, toks[1:])
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, ins)
		return true, nil
	}
	if isWordHead(l.text, "because") {
		return true, l.err("standalone 'because' is not allowed")
	}
	if isWordHead(l.text, "unless") {
		return true, l.err("standalone 'unless' is not allowed")
	}
	if ins, matched, err := c.parseServeWithUnless(l); matched {
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, ins)
		return true, nil
	}
	if m := serve.FindStringSubmatch(l.text); m != nil {
		if c.outside != nil {
			if c.inEncore() {
				return true, l.err("serve is not allowed inside encore")
			}
			return true, l.err("serve must be outside a loop")
		}
		v, err := c.payload(l, m[2])
		if err != nil {
			return true, err
		}
		if v.id == "" || v.count == 0 {
			return true, l.err("serve needs a nonempty verified receipt")
		}
		c.ir = append(c.ir, newServeInstr(l, m[1], m[2], v, nil))
		return true, nil
	}
	if strings.HasPrefix(l.text, "if ") || strings.HasPrefix(l.text, "if\t") {
		if strings.HasPrefix(l.text, "if recalled") {
			return false, nil
		}
		if ins, matched, err := c.legacyCompareInstr(l); matched {
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, c.branch(l)
		}
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		cd, err := c.parseCondLine(l, toks[1:])
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, &instruction{line: l, op: "if", cond: cd})
		return true, c.branch(l)
	}
	if l.text == "if" {
		return true, l.err("expected condition after 'if'")
	}
	if strings.HasPrefix(l.text, "expect ") || strings.HasPrefix(l.text, "expect\t") {
		if ins, matched, err := c.legacyCompareInstr(l); matched {
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		ins, err := c.parseExpect(l, toks[1:])
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, ins)
		return true, nil
	}
	if l.text == "expect" {
		return true, l.err("expected condition after 'expect'")
	}
	if l.text == "match" || strings.HasPrefix(l.text, "match ") || strings.HasPrefix(l.text, "match\t") {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		return true, c.parseMatch(l, "", toks[1:])
	}
	if framePrefix.MatchString(l.text) {
		ins, err := c.parseFari2Frame(l, "expected name = a|b <kind> with optional symbols and @reply, if, expect, remember or serve")
		if err != nil {
			return true, err
		}
		c.ir = append(c.ir, ins)
		return true, nil
	}
	// Check for assignment: IDENT = match ... or IDENT = value_expr.
	if eq := strings.IndexByte(l.text, '='); eq > 0 && (eq+1 >= len(l.text) || l.text[eq+1] != '=') {
		toks, err := lexLine(l, l.text)
		if err != nil {
			return true, err
		}
		if len(toks) >= 2 && toks[0].kind == tokWord && toks[1].kind == tokOp && toks[1].text == "=" {
			name := toks[0].text
			if len(toks) >= 3 && toks[2].kind == tokWord && toks[2].text == "match" {
				if err := c.checkBindName(l, name); err != nil {
					return true, err
				}
				return true, c.parseMatch(l, name, toks[3:])
			}
			ins, err := c.parseBindStmt(l, name, toks[2:])
			if err != nil {
				return true, err
			}
			c.ir = append(c.ir, ins)
			return true, nil
		}
	}
	return false, nil
}

func (c *compiler) parseMatch(l line, target string, colToks []tok) error {
	c.branches++
	if c.branches > c.lim.StreamIfs {
		return l.err("at most %d if statements per program", c.lim.StreamIfs)
	}
	if len(colToks) == 0 {
		return l.err("match requires at least one column expression")
	}
	colParts, err := splitTopLevel(l, colToks, "|")
	if err != nil {
		return err
	}
	cols := make([]*expr, len(colParts))
	for i, cp := range colParts {
		if len(cp) == 0 {
			return l.err("empty column expression in match")
		}
		e, err := c.parseExprLine(l, cp)
		if err != nil {
			return err
		}
		cols[i] = e
	}

	isStmt := target == ""
	var entryPaths []grammar.Checker
	var exitPaths []grammar.Checker
	outer := c.names
	if isStmt {
		if err := c.finish(); err != nil {
			return l.err("finish streams before match: %v", err)
		}
		entryPaths = clonePaths(c.paths)
	}

	var rows []matchRow
	sawAllWild := false
	sawRecourse := false
	boundKind := kindUntagged
	maxCount := 0
	for len(c.lines) > 0 {
		rl := c.lines[0]
		if rl.text == "end" {
			c.lines = c.lines[1:]
			if len(rows) == 0 {
				return l.err("match requires at least one row")
			}
			if !sawAllWild {
				return l.err("last match row must be all wildcards (_)")
			}
			if isStmt {
				if err := c.mergePaths(exitPaths, outer, l); err != nil {
					return err
				}
				c.names = outer
				c.ir = append(c.ir, &instruction{line: l, op: "match_stmt", matchCols: cols, matchRows: rows})
			} else {
				ins := &instruction{line: l, op: "match_bind", name: target, matchCols: cols, matchRows: rows}
				c.ir = append(c.ir, ins)
				c.names[target] = value{count: maxCount, vkind: boundKind, definition: ins}
			}
			return nil
		}
		c.lines = c.lines[1:]
		c.work++
		if c.work > c.lim.ExpandedWork {
			return rl.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
		}
		if isWordHead(rl.text, "recourse") {
			if sawRecourse {
				return rl.err("duplicate recourse block in match")
			}
			if len(rows) == 0 || !sawAllWild {
				return rl.err("recourse in match must follow the final wildcard row")
			}
			sawRecourse = true
			if !isStmt {
				lhsText, rhsText, err := splitMatchArrow(rl)
				if err != nil {
					return err
				}
				lhsToks, err := lexLine(rl, lhsText)
				if err != nil {
					return err
				}
				errVar, err := parseRecourseHeader(rl, lhsToks)
				if err != nil {
					return err
				}
				if errVar != "" {
					if errVar == target {
						return rl.err("duplicate or reserved name %q", errVar)
					}
					if err := c.checkBindName(rl, errVar); err != nil {
						return err
					}
					c.names = maps.Clone(outer)
					c.names[errVar] = value{count: c.lim.InputSymbols, vkind: kindText}
				}
				ve, fe, err := c.parseMatchBindRHS(rl, rhsText, true, &boundKind, &maxCount)
				c.names = outer
				if err != nil {
					return err
				}
				rows = append(rows, matchRow{line: rl, isRecourse: true, errVar: errVar, valExpr: ve, failExpr: fe})
				continue
			}
			hdrToks, err := lexLine(rl, rl.text)
			if err != nil {
				return err
			}
			errVar, err := parseRecourseHeader(rl, hdrToks)
			if err != nil {
				return err
			}
			body, recPaths, err := c.parseRecourseBlock(rl, errVar, outer, clonePaths(entryPaths), l, "match recourse", "match recourse")
			if err != nil {
				return err
			}
			exitPaths = append(exitPaths, recPaths...)
			rows = append(rows, matchRow{line: rl, isRecourse: true, errVar: errVar, body: body})
			continue
		}
		if sawRecourse {
			return rl.err("unreachable match row after recourse")
		}
		if sawAllWild {
			return rl.err("unreachable match row after wildcard row")
		}
		lhsText, rhsText, err := splitMatchArrow(rl)
		if err != nil {
			return err
		}
		lhsToks, err := lexLine(rl, lhsText)
		if err != nil {
			return err
		}
		cellParts, err := splitTopLevel(rl, lhsToks, "|")
		if err != nil {
			return err
		}
		if len(cellParts) != len(cols) {
			return rl.err("match row has %d cells, expected %d", len(cellParts), len(cols))
		}
		cells := make([]matchCell, len(cols))
		allWild := true
		for i, cp := range cellParts {
			if len(cp) == 0 {
				return rl.err("empty cell in match row")
			}
			p := exprParser{c: c, line: rl, toks: cp}
			cell, err := p.parseCell(cols[i].vkind)
			if err != nil {
				return err
			}
			if p.pos != len(cp) {
				return rl.err("unexpected %q in match cell", cp[p.pos].text)
			}
			if cell.kind != cellWild {
				allWild = false
			}
			cells[i] = cell
		}
		if allWild {
			sawAllWild = true
		}
		if rhsText == "" {
			return rl.err("expected result after '->' in match row")
		}
		row := matchRow{line: rl, cells: cells}
		if isStmt {
			c.names = maps.Clone(outer)
			c.paths = clonePaths(entryPaths)
			stmt, err := c.parseFari2Simple(line{num: rl.num, text: rhsText})
			if err != nil {
				c.names = outer
				return err
			}
			if err := c.finish(); err != nil {
				c.names = outer
				return rl.err("finish streams inside match row: %v", err)
			}
			exitPaths = append(exitPaths, c.paths...)
			c.names = outer
			row.stmt = stmt
		} else {
			ve, fe, err := c.parseMatchBindRHS(rl, rhsText, false, &boundKind, &maxCount)
			if err != nil {
				return err
			}
			row.valExpr, row.failExpr = ve, fe
		}
		rows = append(rows, row)
	}
	return l.err("missing end for match")
}

func splitMatchArrow(l line) (string, string, error) {
	s := l.text
	inStr := false
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if s[i] == '(' {
			depth++
		} else if s[i] == ')' {
			depth--
			if depth < 0 {
				return "", "", l.err("unexpected ')'")
			}
		} else if depth == 0 && i+1 < len(s) && s[i] == '-' && s[i+1] == '>' {
			return s[:i], strings.TrimSpace(s[i+2:]), nil
		}
	}
	if inStr {
		return "", "", l.err("unterminated string literal")
	}
	return "", "", l.err("expected '->' in match row")
}

func collectExprRefs(e *expr, out *[]string) {
	if e == nil {
		return
	}
	if e.kind == exprIdent {
		*out = append(*out, e.name)
	}
	collectExprRefs(e.left, out)
	collectExprRefs(e.right, out)
	for _, arg := range e.args {
		collectExprRefs(arg, out)
	}
	for _, sc := range e.scores {
		collectExprRefs(sc, out)
	}
	collectCondRefs(e.preferCond, out)
}

func collectCondRefs(cd *cond, out *[]string) {
	if cd == nil {
		return
	}
	collectExprRefs(cd.left, out)
	collectExprRefs(cd.right, out)
	collectExprRefs(cd.lo, out)
	collectExprRefs(cd.hi, out)
	collectCondRefs(cd.a, out)
	collectCondRefs(cd.b, out)
}

func (i *instruction) refs() []string {
	var out []string
	for _, name := range [4]string{i.left, i.right, i.copyName, i.reply} {
		if name != "" {
			out = append(out, name)
		}
	}
	collectExprRefs(i.expr, &out)
	collectExprRefs(i.reason, &out)
	collectCondRefs(i.cond, &out)
	for _, col := range i.matchCols {
		collectExprRefs(col, &out)
	}
	for _, row := range i.matchRows {
		for _, cell := range row.cells {
			collectExprRefs(cell.right, &out)
			collectExprRefs(cell.lo, &out)
			collectExprRefs(cell.hi, &out)
		}
		collectExprRefs(row.valExpr, &out)
		collectExprRefs(row.failExpr, &out)
		if row.stmt != nil {
			out = append(out, row.stmt.refs()...)
		}
		for _, s := range row.body {
			out = append(out, s.refs()...)
		}
	}
	return out
}

func (c *compiler) usesTier1() bool {
	if len(c.namedInputs) > 0 || len(c.sets) > 0 {
		return true
	}
	for _, ins := range c.ir {
		switch ins.op {
		case "bind", "match_bind", "match_stmt", "fail", "rest", "ruling", "recourse_ladder", "recourse_tail", "decision", "refrain", "encore", "return":
			return true
		}
		if ins.cond != nil || ins.reason != nil || ins.expr != nil {
			return true
		}
	}
	return false
}

const maxRefrainParams = 16

func (c *compiler) addWork(l line, delta uint64) error {
	total, cry := bits.Add64(uint64(c.work), delta, 0)
	if cry != 0 || total > uint64(c.lim.ExpandedWork) {
		return l.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
	}
	c.work = int(total)
	return nil
}

func (c *compiler) valueCountForKind(vk valKind) int {
	if vk == kindBool {
		return 1
	}
	if vk.isNumeric() {
		return 16
	}
	return c.lim.InputSymbols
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
	argKinds := make([]valKind, len(args))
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

func (c *compiler) parseReturnStmt(l line, rest []tok) (*instruction, error) {
	if c.currentRefrain() == nil {
		return nil, l.err("return is only allowed inside a refrain")
	}
	if len(rest) == 0 {
		return nil, l.err("return requires a value expression")
	}
	val, err := c.parseExprLine(l, rest)
	if err != nil {
		return nil, err
	}
	return &instruction{line: l, op: "return", expr: val}, nil
}

func (c *compiler) parseBlockRecourse(l line, toks []tok) error {
	sc := c.currentScope()
	if sc.recRow != nil {
		return l.err("duplicate recourse block")
	}
	isEncore := inEncoreGuard(c.ir)
	if len(c.ir) <= 1 {
		if isEncore {
			return sc.hdrLine.err("empty encore block")
		}
		return sc.hdrLine.err("empty refrain %q", sc.current.name)
	}
	errVar, err := parseRecourseHeader(l, toks)
	if err != nil {
		return err
	}
	beforeRec := c.work - 1
	var recPathsIn []grammar.Checker
	ctx, label := "refrain", "refrain recourse"
	if isEncore {
		ctx, label = "encore", "encore recourse"
		if err := c.finish(); err != nil {
			return l.err("finish streams inside encore: %v", err)
		}
		sc.bodyPaths = c.paths
		recPathsIn = clonePaths(sc.entryPaths)
	} else {
		recPathsIn = []grammar.Checker{grammar.NewCheckerV1()}
	}
	savedOutside, savedInEncore := c.outside, sc.inEncore
	if isEncore {
		c.outside, sc.inEncore = sc.prevOutside, false
	}
	body, recPaths, err := c.parseRecourseBlock(l, errVar, sc.entryNames, recPathsIn, sc.hdrLine, ctx, label)
	c.outside, sc.inEncore = savedOutside, savedInEncore
	if err != nil {
		return err
	}
	sc.recRow = &matchRow{line: l, isRecourse: true, errVar: errVar, body: body}
	sc.recPaths = recPaths
	sc.recWork = c.work - beforeRec
	return nil
}

func (c *compiler) parseRefrain(l line, toks []tok) error {
	if len(toks) < 4 || toks[1].kind != tokWord || toks[2].kind != tokOp || toks[2].text != "(" {
		return l.err("expected refrain NAME(params) [depth N]")
	}
	name := toks[1].text
	if err := c.checkBindName(l, name); err != nil {
		return err
	}
	idx := 3
	var params []string
	if !(idx < len(toks) && toks[idx].kind == tokOp && toks[idx].text == ")") {
		for {
			if idx >= len(toks) || toks[idx].kind != tokWord {
				return l.err("expected parameter name in refrain %q", name)
			}
			params = append(params, toks[idx].text)
			if len(params) > maxRefrainParams {
				return l.err("refrain %q may declare at most %d parameters", name, maxRefrainParams)
			}
			idx++
			if idx < len(toks) && toks[idx].kind == tokOp && toks[idx].text == "," {
				idx++
				continue
			}
			if idx < len(toks) && toks[idx].kind == tokOp && toks[idx].text == ")" {
				break
			}
			return l.err("expected ',' or ')' in refrain %q parameter list", name)
		}
	}
	idx++ // consume ')'
	depth, hasDepth := 1, false
	if idx < len(toks) {
		if idx+2 != len(toks) || toks[idx].kind != tokWord || toks[idx].text != "depth" || toks[idx+1].kind != tokNum {
			return l.err("expected 'depth N' (1 to %d) in refrain %q", c.lim.LoopCount, name)
		}
		n, err := bound(l, toks[idx+1].text, c.lim.LoopCount)
		if err != nil {
			return err
		}
		depth, hasDepth = n, true
	}

	priorRefrains := c.visibleRefrains()
	d := &refrainDecl{
		line:      l,
		name:      name,
		params:    params,
		depth:     depth,
		kindCache: make(map[string]valKind),
	}

	savedNames, savedIR, savedPaths := c.names, c.ir, c.paths
	savedBranches, savedSends, savedParts := c.branches, c.sends, c.parts
	savedWork, savedOutside := c.work, c.outside
	defer func() {
		c.names, c.ir, c.paths = savedNames, savedIR, savedPaths
		c.branches, c.sends, c.parts = savedBranches, savedSends, savedParts
		c.work, c.outside = savedWork, savedOutside
	}()

	sc := &blockScope{refrains: priorRefrains, current: d, hdrLine: l}
	c.names = make(map[string]value, len(params))
	c.ir = []*instruction{newScopeGuard("_refrain_guard", sc)}
	for _, pn := range params {
		if err := c.checkBindName(l, pn); err != nil {
			return err
		}
		c.names[pn] = value{count: c.lim.InputSymbols, vkind: kindUntagged}
	}
	sc.entryNames = maps.Clone(c.names)
	c.paths = []grammar.Checker{grammar.NewCheckerV1()}
	c.branches, c.sends, c.work = 0, 0, 0
	c.parts = map[string]int{}
	c.outside = nil

	if err := c.block(); err != nil {
		return err
	}
	if len(c.lines) == 0 {
		return l.err("missing end for refrain %q", name)
	}
	if c.lines[0].text != "end" {
		return c.lines[0].err("unexpected %q in refrain %q", c.lines[0].text, name)
	}
	c.lines = c.lines[1:]
	body := append([]*instruction(nil), c.ir[1:]...)
	if len(body) == 0 {
		return l.err("empty refrain %q", name)
	}
	if err := checkRefrainPure(body); err != nil {
		return err
	}
	if sc.recRow != nil {
		if err := checkRefrainPure(sc.recRow.body); err != nil {
			return err
		}
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams inside refrain %q: %v", name, err)
	}
	if term, _ := mustTerminateIR(body); !term {
		return l.err("refrain %q may exit without returning a value", name)
	}
	if sc.recRow != nil {
		if rterm, _ := mustTerminateIR(sc.recRow.body); !rterm {
			return sc.recRow.line.err("refrain %q recourse block may exit without returning a value", name)
		}
	}

	k, kOver := maxSelfCallsIR(body)
	if sc.recRow != nil {
		rk, rkOver := maxSelfCallsIR(sc.recRow.body)
		var cry uint64
		k, cry = bits.Add64(k, rk, 0)
		kOver = kOver || rkOver || cry != 0
	}
	hasSelf := kOver || k > 0
	if hasSelf && !hasDepth {
		return l.err("recursive refrain %q requires depth N", name)
	}
	if !hasSelf && hasDepth {
		return l.err("depth is only valid on a recursive refrain")
	}
	if hasSelf {
		if base, _, _ := hasBaseCaseIR(body); !base {
			return l.err("recursive refrain %q has no base-case path", name)
		}
	}
	d.recursive = hasSelf
	d.body = body
	d.recourse = sc.recRow

	extra, eOver := extraSelfCallsIR(body)
	if sc.recRow != nil {
		re, reOver := extraSelfCallsIR(sc.recRow.body)
		var cry uint64
		extra, cry = bits.Add64(extra, re, 0)
		eOver = eOver || reOver || cry != 0
	}
	bodyWork, bCry := bits.Add64(uint64(c.work), extra, 0)
	if kOver || eOver || bCry != 0 {
		return l.err("refrain %q expanded work exceeds %d instructions", name, c.lim.ExpandedWork)
	}
	totalWork, ok := computeRefrainTotalWork(bodyWork, k, uint64(depth))
	if !ok || totalWork > uint64(c.lim.ExpandedWork) {
		return l.err("refrain %q expanded work exceeds %d instructions", name, c.lim.ExpandedWork)
	}
	d.totalWork = int(totalWork)

	if _, err := c.checkRefrainKinds(l, d, make([]valKind, len(params))); err != nil {
		return err
	}
	savedIR = append(savedIR, &instruction{
		line:      l,
		op:        "refrain",
		name:      name,
		matchRows: []matchRow{{refrain: d}},
	})
	return nil
}

func (c *compiler) parseEncore(l line, toks []tok) error {
	if len(toks) != 2 || toks[1].kind != tokNum {
		return l.err("expected encore N (1 to %d)", c.lim.Restarts)
	}
	n, err := bound(l, toks[1].text, c.lim.Restarts)
	if err != nil {
		return err
	}
	if err := c.finish(); err != nil {
		return l.err("finish streams before encore: %v", err)
	}
	outer, prevOutside, savedIR := c.names, c.outside, c.ir
	parentInLoop := c.inActualLoop()
	entryPaths := clonePaths(c.paths)
	startWork := c.work
	sc := &blockScope{
		refrains:    c.visibleRefrains(),
		current:     c.currentRefrain(),
		inLoop:      parentInLoop,
		inEncore:    true,
		hdrLine:     l,
		entryNames:  outer,
		entryPaths:  entryPaths,
		prevOutside: prevOutside,
	}
	c.names = maps.Clone(outer)
	c.outside = outer
	c.ir = []*instruction{newScopeGuard("_encore_guard", sc)}
	defer func() {
		c.names, c.outside, c.ir = outer, prevOutside, savedIR
	}()

	if err := c.block(); err != nil {
		return err
	}
	if len(c.lines) == 0 {
		return l.err("missing end for encore")
	}
	if c.lines[0].text != "end" {
		return c.lines[0].err("unexpected %q in encore", c.lines[0].text)
	}
	c.lines = c.lines[1:]
	body := append([]*instruction(nil), c.ir[1:]...)
	if len(body) == 0 {
		return l.err("empty encore block")
	}
	if !parentInLoop {
		if err := checkNoStrayBreak(body); err != nil {
			return err
		}
		if sc.recRow != nil {
			if err := checkNoStrayBreak(sc.recRow.body); err != nil {
				return err
			}
		}
	}
	if sc.recRow != nil {
		if err := c.mergePaths(append(sc.bodyPaths, sc.recPaths...), outer, l); err != nil {
			return err
		}
	} else {
		if err := c.finish(); err != nil {
			return l.err("finish streams inside encore: %v", err)
		}
		if err := c.mergePaths(c.paths, outer, l); err != nil {
			return err
		}
	}
	bodyWork := c.work - startWork - sc.recWork
	hi, scaled := bits.Mul64(uint64(bodyWork), uint64(n+1))
	total, cry1 := bits.Add64(uint64(startWork), scaled, 0)
	total, cry2 := bits.Add64(total, uint64(sc.recWork), 0)
	if hi != 0 || cry1 != 0 || cry2 != 0 || total > uint64(c.lim.ExpandedWork) {
		return l.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
	}
	c.work = int(total)

	rows := []matchRow{{body: body}}
	if sc.recRow != nil {
		rows = append(rows, *sc.recRow)
	}
	savedIR = append(savedIR, &instruction{
		line:      l,
		op:        "encore",
		count:     n,
		matchRows: rows,
	})
	return nil
}

func findBlockBounds(ir []*instruction, start int) (elseIdx, endIdx int) {
	depth, elseIdx := 0, -1
	for k := start + 1; k < len(ir); k++ {
		switch ir[k].op {
		case "if", "repeat", "recent":
			depth++
		case "else":
			if depth == 0 {
				elseIdx = k
			}
		case "end":
			if depth == 0 {
				return elseIdx, k
			}
			depth--
		}
	}
	return elseIdx, len(ir) - 1
}

func rejectRefrainImpureHead(l line) error {
	switch {
	case isWordHead(l.text, "memory"):
		return l.err("memory declarations are not allowed inside a refrain")
	case isWordHead(l.text, "serve"):
		return l.err("serve is not allowed inside a refrain")
	case isWordHead(l.text, "remember"):
		return l.err("remember is not allowed inside a refrain")
	case strings.HasPrefix(l.text, "if recalled") && (len(l.text) == len("if recalled") || l.text[len("if recalled")] == ' ' || l.text[len("if recalled")] == '\t'):
		return l.err("if recalled is not allowed inside a refrain")
	}
	for _, aw := range []string{"when", "spawn", "supervisor", "send", "await", "reply", "abstain", "tally", "pause", "resume", "migrate"} {
		if isWordHead(l.text, aw) {
			return l.err("actor operation %q is not allowed inside a refrain", aw)
		}
	}
	return nil
}

func checkRefrainPure(ir []*instruction) error {
	for _, ins := range ir {
		switch ins.op {
		case "rest", "bind", "match_bind", "match_stmt", "else", "end", "repeat", "break", "expect", "fail", "encore", "return":
		case "if":
			if ins.threshold != "" {
				return ins.err("if recalled is not allowed inside a refrain")
			}
		case "send":
			return ins.err("frame sends are not allowed inside a refrain")
		case "serve":
			return ins.err("serve is not allowed inside a refrain")
		case "memory":
			return ins.err("memory declarations are not allowed inside a refrain")
		case "remember":
			return ins.err("remember is not allowed inside a refrain")
		case "recent":
			return ins.err("for ... in last is not allowed inside a refrain")
		case "ruling":
			return ins.err("rulings are not allowed inside a refrain")
		case "recourse_ladder":
			return ins.err("recourse ladders are not allowed inside a refrain")
		case "decision":
			return ins.err("decision blocks are not allowed inside a refrain")
		case "refrain":
			return ins.err("nested refrain declarations are not allowed")
		default:
			return ins.err("operation %q is not allowed inside a refrain", ins.op)
		}
		for _, row := range ins.matchRows {
			if row.stmt != nil {
				if err := checkRefrainPure([]*instruction{row.stmt}); err != nil {
					return err
				}
			}
			if len(row.body) > 0 {
				if err := checkRefrainPure(row.body); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkNoStrayBreak(ir []*instruction) error {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "break":
			return ins.err("break requires a loop")
		case "repeat", "recent":
			_, endIdx := findBlockBounds(ir, k)
			k = endIdx
		case "match_stmt", "encore":
			for _, row := range ins.matchRows {
				if row.stmt != nil {
					if err := checkNoStrayBreak([]*instruction{row.stmt}); err != nil {
						return err
					}
				}
				if len(row.body) > 0 {
					if err := checkNoStrayBreak(row.body); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func mustTerminateIR(ir []*instruction) (terminates, mayBreak bool) {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "return":
			return true, mayBreak
		case "fail":
			if ins.cond == nil {
				return true, mayBreak
			}
		case "break":
			return false, true
		case "if":
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				_, tb := mustTerminateIR(ir[k+1 : endIdx])
				mayBreak = mayBreak || tb
			} else {
				tt, tb := mustTerminateIR(ir[k+1 : elseIdx])
				et, eb := mustTerminateIR(ir[elseIdx+1 : endIdx])
				mayBreak = mayBreak || tb || eb
				if tt && et {
					return true, mayBreak
				}
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			bt, bb := mustTerminateIR(ir[k+1 : endIdx])
			if bt && !bb {
				return true, mayBreak
			}
			k = endIdx
		case "match_stmt":
			rows, rec := splitMatchRecourse(ins.matchRows)
			allTerm := true
			for _, row := range rows {
				rt, rb := mustTerminateIR([]*instruction{row.stmt})
				allTerm = allTerm && rt
				mayBreak = mayBreak || rb
			}
			if rec != nil {
				rct, rcb := mustTerminateIR(rec.body)
				mayBreak = mayBreak || rcb
				if allTerm && rct {
					return true, mayBreak
				}
			} else if allTerm {
				return true, mayBreak
			}
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			bt, bb := mustTerminateIR(rows[0].body)
			mayBreak = mayBreak || bb
			if rec != nil {
				rct, rcb := mustTerminateIR(rec.body)
				mayBreak = mayBreak || rcb
				if bt && rct {
					return true, mayBreak
				}
			} else if bt {
				return true, mayBreak
			}
		}
	}
	return false, mayBreak
}

func exprSelfCalls(e *expr) uint64 {
	if e == nil {
		return 0
	}
	var n uint64
	if e.kind == exprCall && e.isSelfCall {
		n = 1
	}
	n += exprSelfCalls(e.left) + exprSelfCalls(e.right)
	for _, a := range e.args {
		n += exprSelfCalls(a)
	}
	for _, s := range e.scores {
		n += exprSelfCalls(s)
	}
	n += condSelfCalls(e.preferCond)
	return n
}

func condSelfCalls(cd *cond) uint64 {
	if cd == nil {
		return 0
	}
	return exprSelfCalls(cd.left) + exprSelfCalls(cd.right) +
		exprSelfCalls(cd.lo) + exprSelfCalls(cd.hi) +
		condSelfCalls(cd.a) + condSelfCalls(cd.b)
}

func rowCellsSelfCalls(row matchRow) uint64 {
	var n uint64
	for _, cell := range row.cells {
		n += exprSelfCalls(cell.right) + exprSelfCalls(cell.lo) + exprSelfCalls(cell.hi)
	}
	return n
}

func addU64(a, b uint64, ov bool) (uint64, bool) {
	if ov {
		return 0, true
	}
	s, c := bits.Add64(a, b, 0)
	return s, c != 0
}

func mulU64(a, b uint64, ov bool) (uint64, bool) {
	if ov {
		return 0, true
	}
	hi, lo := bits.Mul64(a, b)
	return lo, hi != 0
}

func maxSelfCallsIR(ir []*instruction) (uint64, bool) {
	var total uint64
	var ov bool
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "if":
			total, ov = addU64(total, condSelfCalls(ins.cond), ov)
			elseIdx, endIdx := findBlockBounds(ir, k)
			var branch uint64
			if elseIdx < 0 {
				tb, tov := maxSelfCallsIR(ir[k+1 : endIdx])
				branch, ov = tb, ov || tov
			} else {
				tb, tov := maxSelfCallsIR(ir[k+1 : elseIdx])
				eb, eov := maxSelfCallsIR(ir[elseIdx+1 : endIdx])
				ov = ov || tov || eov
				branch = max(tb, eb)
			}
			total, ov = addU64(total, branch, ov)
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			bc, bov := maxSelfCallsIR(ir[k+1 : endIdx])
			sc, sov := mulU64(bc, uint64(ins.count), bov)
			total, ov = addU64(total, sc, ov || sov)
			k = endIdx
		case "match_stmt", "match_bind":
			for _, col := range ins.matchCols {
				total, ov = addU64(total, exprSelfCalls(col), ov)
			}
			rows, rec := splitMatchRecourse(ins.matchRows)
			var prefix, best uint64
			for _, row := range rows {
				prefix, ov = addU64(prefix, rowCellsSelfCalls(row), ov)
				var rc uint64
				if row.stmt != nil {
					var rov bool
					rc, rov = maxSelfCallsIR([]*instruction{row.stmt})
					ov = ov || rov
				} else {
					rc = exprSelfCalls(row.valExpr) + exprSelfCalls(row.failExpr)
				}
				cand, cov := addU64(prefix, rc, ov)
				ov = ov || cov
				if cand > best {
					best = cand
				}
			}
			total, ov = addU64(total, best, ov)
			if rec != nil {
				if len(rec.body) > 0 {
					rc, rov := maxSelfCallsIR(rec.body)
					total, ov = addU64(total, rc, ov || rov)
				} else {
					total, ov = addU64(total, exprSelfCalls(rec.valExpr)+exprSelfCalls(rec.failExpr), ov)
				}
			}
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			bc, bov := maxSelfCallsIR(rows[0].body)
			sc, sov := mulU64(bc, uint64(ins.count+1), bov)
			total, ov = addU64(total, sc, ov || sov)
			if rec != nil {
				rc, rov := maxSelfCallsIR(rec.body)
				total, ov = addU64(total, rc, ov || rov)
			}
		default:
			own := exprSelfCalls(ins.expr) + exprSelfCalls(ins.reason) + condSelfCalls(ins.cond)
			total, ov = addU64(total, own, ov)
		}
	}
	return total, ov
}

// extraSelfCallsIR adds (count - 1) for statements that perform multiple self-calls
// on a single line, while leaving single-self-call statements at their baseline cost of 1.
func extraSelfCallsIR(ir []*instruction) (uint64, bool) {
	var total uint64
	var ov bool
	addExtra := func(n uint64) {
		if n > 1 {
			total, ov = addU64(total, n-1, ov)
		}
	}
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "if":
			addExtra(condSelfCalls(ins.cond))
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				e, eov := extraSelfCallsIR(ir[k+1 : endIdx])
				total, ov = addU64(total, e, ov || eov)
			} else {
				e1, ov1 := extraSelfCallsIR(ir[k+1 : elseIdx])
				e2, ov2 := extraSelfCallsIR(ir[elseIdx+1 : endIdx])
				total, ov = addU64(total, e1, ov || ov1 || ov2)
				total, ov = addU64(total, e2, ov)
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			e, eov := extraSelfCallsIR(ir[k+1 : endIdx])
			sc, sov := mulU64(e, uint64(ins.count), eov)
			total, ov = addU64(total, sc, ov || sov)
			k = endIdx
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			e, eov := extraSelfCallsIR(rows[0].body)
			sc, sov := mulU64(e, uint64(ins.count+1), eov)
			total, ov = addU64(total, sc, ov || sov)
			if rec != nil {
				re, rov := extraSelfCallsIR(rec.body)
				total, ov = addU64(total, re, ov || rov)
			}
		case "match_stmt", "match_bind":
			var cols uint64
			for _, col := range ins.matchCols {
				cols += exprSelfCalls(col)
			}
			addExtra(cols)
			for _, row := range ins.matchRows {
				if row.isRecourse && len(row.body) > 0 {
					re, rov := extraSelfCallsIR(row.body)
					total, ov = addU64(total, re, ov || rov)
					continue
				}
				rc := rowCellsSelfCalls(row)
				if row.stmt != nil {
					rc += exprSelfCalls(row.stmt.expr) + exprSelfCalls(row.stmt.reason) + condSelfCalls(row.stmt.cond)
				} else {
					rc += exprSelfCalls(row.valExpr) + exprSelfCalls(row.failExpr)
				}
				addExtra(rc)
			}
		default:
			addExtra(exprSelfCalls(ins.expr) + exprSelfCalls(ins.reason) + condSelfCalls(ins.cond))
		}
	}
	return total, ov
}

func computeRefrainTotalWork(bodyWork, k, depth uint64) (uint64, bool) {
	if k == 0 {
		return bodyWork, true
	}
	if k == 1 {
		hi, prod := bits.Mul64(depth, bodyWork)
		return prod, hi == 0
	}
	var calls, term uint64 = 1, 1
	for i := uint64(1); i < depth; i++ {
		hi, next := bits.Mul64(term, k)
		if hi != 0 {
			return 0, false
		}
		var cry uint64
		calls, cry = bits.Add64(calls, next, 0)
		if cry != 0 {
			return 0, false
		}
		term = next
	}
	hi, prod := bits.Mul64(calls, bodyWork)
	return prod, hi == 0
}

func hasBaseCaseIR(ir []*instruction) (baseCase, mayFall, mayBreak bool) {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		switch ins.op {
		case "return":
			return exprSelfCalls(ins.expr) == 0, false, mayBreak
		case "fail":
			if condSelfCalls(ins.cond) > 0 {
				return false, false, mayBreak
			}
			if exprSelfCalls(ins.expr) == 0 {
				return true, ins.cond != nil, mayBreak
			}
			if ins.cond == nil {
				return false, false, mayBreak
			}
		case "break":
			return false, false, true
		case "if":
			if condSelfCalls(ins.cond) > 0 {
				return false, false, mayBreak
			}
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				tb, _, tbrk := hasBaseCaseIR(ir[k+1 : endIdx])
				if tb {
					return true, false, false
				}
				mayBreak = mayBreak || tbrk
			} else {
				tb, tf, tbrk := hasBaseCaseIR(ir[k+1 : elseIdx])
				if tb {
					return true, false, false
				}
				eb, ef, ebrk := hasBaseCaseIR(ir[elseIdx+1 : endIdx])
				if eb {
					return true, false, false
				}
				mayBreak = mayBreak || tbrk || ebrk
				if !tf && !ef {
					return false, false, mayBreak
				}
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			bb, bf, bbrk := hasBaseCaseIR(ir[k+1 : endIdx])
			if bb {
				return true, false, false
			}
			if !bf && !bbrk {
				return false, false, mayBreak
			}
			k = endIdx
		case "match_stmt":
			for _, col := range ins.matchCols {
				if exprSelfCalls(col) > 0 {
					return false, false, mayBreak
				}
			}
			rows, _ := splitMatchRecourse(ins.matchRows)
			anyFall := false
			for _, row := range rows {
				if rowCellsSelfCalls(row) > 0 {
					break
				}
				rb, rf, rbrk := hasBaseCaseIR([]*instruction{row.stmt})
				if rb {
					return true, false, false
				}
				anyFall = anyFall || rf
				mayBreak = mayBreak || rbrk
			}
			if !anyFall {
				return false, false, mayBreak
			}
		case "match_bind":
			for _, col := range ins.matchCols {
				if exprSelfCalls(col) > 0 {
					return false, false, mayBreak
				}
			}
			rows, _ := splitMatchRecourse(ins.matchRows)
			anyClean := false
			for _, row := range rows {
				if rowCellsSelfCalls(row) > 0 {
					break
				}
				if row.failExpr != nil {
					if exprSelfCalls(row.failExpr) == 0 {
						return true, false, false
					}
					continue
				}
				if exprSelfCalls(row.valExpr) == 0 {
					anyClean = true
				}
			}
			if !anyClean {
				return false, false, mayBreak
			}
		case "encore":
			rows, _ := splitMatchRecourse(ins.matchRows)
			bb, bf, bbrk := hasBaseCaseIR(rows[0].body)
			if bb {
				return true, false, false
			}
			mayBreak = mayBreak || bbrk
			if !bf {
				return false, false, mayBreak
			}
		default:
			if exprSelfCalls(ins.expr) > 0 || exprSelfCalls(ins.reason) > 0 || condSelfCalls(ins.cond) > 0 {
				return false, false, mayBreak
			}
		}
	}
	return false, true, mayBreak
}

type refrainCheckState struct {
	d                *refrainDecl
	argKinds         []valKind
	inferredSelfArgs []valKind
	selfRet          valKind
	retKind          valKind
}

func kindTupleKey(ks []valKind) string {
	b := make([]byte, len(ks))
	for i, k := range ks {
		b[i] = byte(k)
	}
	return string(b)
}

func (c *compiler) checkRefrainKinds(callLine line, d *refrainDecl, argKinds []valKind) (valKind, error) {
	key := kindTupleKey(argKinds)
	if rk, ok := d.kindCache[key]; ok {
		return rk, nil
	}
	wrap := func(err error) error {
		if callLine == d.line {
			return err
		}
		return callLine.err("in call to refrain %q: %v", d.name, err)
	}
	rk1, err := c.checkRefrainPass(d, argKinds, kindUntagged)
	if err != nil {
		return kindUntagged, wrap(err)
	}
	if d.recursive && rk1 != kindUntagged {
		rk2, err := c.checkRefrainPass(d, argKinds, rk1)
		if err != nil {
			return kindUntagged, wrap(err)
		}
		if rk2 != kindUntagged && rk2 != rk1 {
			return kindUntagged, wrap(d.line.err("refrain %q returns incompatible kinds %s and %s", d.name, rk1, rk2))
		}
	}
	d.kindCache[key] = rk1
	return rk1, nil
}

func (c *compiler) checkRefrainPass(d *refrainDecl, argKinds []valKind, selfRet valKind) (valKind, error) {
	st := &refrainCheckState{
		d:                d,
		argKinds:         argKinds,
		inferredSelfArgs: make([]valKind, len(argKinds)),
		selfRet:          selfRet,
	}
	env := make(map[string]valKind, len(d.params))
	for i, pn := range d.params {
		env[pn] = argKinds[i]
	}
	if err := c.checkRefrainStmts(st, env, d.body); err != nil {
		return kindUntagged, err
	}
	if d.recourse != nil {
		recEnv := make(map[string]valKind, len(d.params)+1)
		for i, pn := range d.params {
			recEnv[pn] = argKinds[i]
		}
		if d.recourse.errVar != "" {
			recEnv[d.recourse.errVar] = kindText
		}
		if err := c.checkRefrainStmts(st, recEnv, d.recourse.body); err != nil {
			return kindUntagged, err
		}
	}
	return st.retKind, nil
}

func (c *compiler) checkRefrainExprs(st *refrainCheckState, l line, env map[string]valKind, exprs []*expr) ([]valKind, error) {
	ks := make([]valKind, len(exprs))
	for i, e := range exprs {
		k, err := c.checkRefrainExpr(st, l, env, e)
		if err != nil {
			return nil, err
		}
		ks[i] = k
	}
	return ks, nil
}

func (c *compiler) checkRefrainGuard(st *refrainCheckState, ins *instruction, env map[string]valKind) error {
	if ins.cond != nil {
		return c.checkRefrainCond(st, ins.line, env, ins.cond)
	}
	ep := exprParser{c: c, line: ins.line}
	return ep.checkCmpKinds(ins.test, env[ins.left], env[ins.right])
}

func (c *compiler) checkRefrainExpr(st *refrainCheckState, l line, env map[string]valKind, e *expr) (valKind, error) {
	ep := exprParser{c: c, line: l}
	switch e.kind {
	case exprLit:
		return e.vkind, nil
	case exprIdent:
		return env[e.name], nil
	case exprBin:
		lk, err := c.checkRefrainExpr(st, l, env, e.left)
		if err != nil {
			return kindUntagged, err
		}
		rk, err := c.checkRefrainExpr(st, l, env, e.right)
		if err != nil {
			return kindUntagged, err
		}
		return ep.checkBinKind(e.op, lk, rk)
	case exprMinMax:
		ks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		return ep.unifyNumericKind(e.op, ks...)
	case exprFirstOf, exprAfter, exprLower, exprTrim, exprCountOf:
		k, err := c.checkRefrainExpr(st, l, env, e.left)
		if err != nil {
			return kindUntagged, err
		}
		if k.isNumeric() || k == kindBool {
			return kindUntagged, l.err("text operator cannot inspect %s", k)
		}
		if e.kind == exprCountOf {
			return kindPlain, nil
		}
		return kindText, nil
	case exprPrefer:
		ks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		if e.preferCond != nil {
			if err := c.checkRefrainCond(st, l, env, e.preferCond); err != nil {
				return kindUntagged, err
			}
		}
		return ep.unifyAnyKind("prefer", ks...)
	case exprBestOf:
		cks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		sks, err := c.checkRefrainExprs(st, l, env, e.scores)
		if err != nil {
			return kindUntagged, err
		}
		if _, err := ep.unifyNumericKind("best of", sks...); err != nil {
			return kindUntagged, err
		}
		return ep.unifyAnyKind("best of", cks...)
	case exprCall:
		aks, err := c.checkRefrainExprs(st, l, env, e.args)
		if err != nil {
			return kindUntagged, err
		}
		if e.isSelfCall {
			for i, ak := range aks {
				want := st.argKinds[i]
				if want != kindUntagged {
					if ak != kindUntagged && ak != want {
						return kindUntagged, l.err("recursive call to refrain %q argument %d has kind %s, expected %s", st.d.name, i+1, ak, want)
					}
				} else if ak != kindUntagged {
					if prev := st.inferredSelfArgs[i]; prev != kindUntagged && prev != ak {
						return kindUntagged, l.err("recursive call to refrain %q argument %d mixes kinds %s and %s", st.d.name, i+1, prev, ak)
					}
					st.inferredSelfArgs[i] = ak
				}
			}
			return st.selfRet, nil
		}
		return c.checkRefrainKinds(l, e.callTarget, aks)
	}
	return kindUntagged, nil
}

func (c *compiler) checkRefrainCond(st *refrainCheckState, l line, env map[string]valKind, cd *cond) error {
	ep := exprParser{c: c, line: l}
	switch cd.kind {
	case condEmpty:
		_, err := c.checkRefrainExpr(st, l, env, cd.left)
		return err
	case condCmp:
		lk, err := c.checkRefrainExpr(st, l, env, cd.left)
		if err != nil {
			return err
		}
		rk, err := c.checkRefrainExpr(st, l, env, cd.right)
		if err != nil {
			return err
		}
		return ep.checkCmpKinds(cd.op, lk, rk)
	case condBetween:
		lk, err := c.checkRefrainExpr(st, l, env, cd.left)
		if err != nil {
			return err
		}
		lok, err := c.checkRefrainExpr(st, l, env, cd.lo)
		if err != nil {
			return err
		}
		hik, err := c.checkRefrainExpr(st, l, env, cd.hi)
		if err != nil {
			return err
		}
		_, err = ep.unifyNumericKind("between", lk, lok, hik)
		return err
	case condSet:
		xk, err := c.checkRefrainExpr(st, l, env, cd.left)
		if err != nil {
			return err
		}
		if xk.isNumeric() || xk == kindBool {
			return l.err("set test %s cannot inspect %s", cd.op, xk)
		}
		return nil
	case condNot:
		return c.checkRefrainCond(st, l, env, cd.a)
	case condAnd, condOr:
		if err := c.checkRefrainCond(st, l, env, cd.a); err != nil {
			return err
		}
		return c.checkRefrainCond(st, l, env, cd.b)
	}
	return nil
}

func (c *compiler) checkRefrainCells(st *refrainCheckState, l line, env map[string]valKind, colKinds []valKind, cells []matchCell) error {
	ep := exprParser{c: c, line: l}
	for i, cell := range cells {
		ck := colKinds[i]
		switch cell.kind {
		case cellCmp:
			rk, err := c.checkRefrainExpr(st, l, env, cell.right)
			if err != nil {
				return err
			}
			if err := ep.checkCmpKinds(cell.op, ck, rk); err != nil {
				return err
			}
		case cellBetween:
			lok, err := c.checkRefrainExpr(st, l, env, cell.lo)
			if err != nil {
				return err
			}
			hik, err := c.checkRefrainExpr(st, l, env, cell.hi)
			if err != nil {
				return err
			}
			if _, err := ep.unifyNumericKind("between", ck, lok, hik); err != nil {
				return err
			}
		case cellSet:
			if ck.isNumeric() || ck == kindBool {
				return l.err("set test %s cannot inspect %s", cell.op, ck)
			}
		}
	}
	return nil
}

func (c *compiler) checkRefrainStmts(st *refrainCheckState, env map[string]valKind, ir []*instruction) error {
	for k := 0; k < len(ir); k++ {
		ins := ir[k]
		ep := exprParser{c: c, line: ins.line}
		switch ins.op {
		case "rest", "break":
		case "bind":
			vk, err := c.checkRefrainExpr(st, ins.line, env, ins.expr)
			if err != nil {
				return err
			}
			if ins.reason != nil {
				fk, err := c.checkRefrainExpr(st, ins.line, env, ins.reason)
				if err != nil {
					return err
				}
				vk, err = ep.unifyAnyKind("recourse", vk, fk)
				if err != nil {
					return err
				}
			}
			env[ins.name] = vk
		case "return":
			vk, err := c.checkRefrainExpr(st, ins.line, env, ins.expr)
			if err != nil {
				return err
			}
			if vk != kindUntagged {
				if st.retKind != kindUntagged && st.retKind != vk {
					return ins.line.err("refrain %q returns incompatible kinds %s and %s", st.d.name, st.retKind, vk)
				}
				st.retKind = vk
			}
		case "fail":
			if ins.cond != nil {
				if err := c.checkRefrainCond(st, ins.line, env, ins.cond); err != nil {
					return err
				}
			}
			mk, err := c.checkRefrainExpr(st, ins.line, env, ins.expr)
			if err != nil {
				return err
			}
			if mk == kindBool {
				return ins.line.err("fail requires text, not bool")
			}
		case "expect":
			if err := c.checkRefrainGuard(st, ins, env); err != nil {
				return err
			}
			if ins.reason != nil {
				rk, err := c.checkRefrainExpr(st, ins.line, env, ins.reason)
				if err != nil {
					return err
				}
				if rk == kindBool {
					return ins.line.err("because requires text, not bool")
				}
			}
		case "if":
			if err := c.checkRefrainGuard(st, ins, env); err != nil {
				return err
			}
			elseIdx, endIdx := findBlockBounds(ir, k)
			if elseIdx < 0 {
				if err := c.checkRefrainStmts(st, maps.Clone(env), ir[k+1:endIdx]); err != nil {
					return err
				}
			} else {
				if err := c.checkRefrainStmts(st, maps.Clone(env), ir[k+1:elseIdx]); err != nil {
					return err
				}
				if err := c.checkRefrainStmts(st, maps.Clone(env), ir[elseIdx+1:endIdx]); err != nil {
					return err
				}
			}
			k = endIdx
		case "repeat":
			_, endIdx := findBlockBounds(ir, k)
			if err := c.checkRefrainStmts(st, maps.Clone(env), ir[k+1:endIdx]); err != nil {
				return err
			}
			k = endIdx
		case "match_bind":
			colKinds, err := c.checkRefrainExprs(st, ins.line, env, ins.matchCols)
			if err != nil {
				return err
			}
			boundKind := kindUntagged
			for _, row := range ins.matchRows {
				rowEnv := env
				if row.isRecourse && row.errVar != "" {
					rowEnv = maps.Clone(env)
					rowEnv[row.errVar] = kindText
				}
				if !row.isRecourse {
					if err := c.checkRefrainCells(st, row.line, env, colKinds, row.cells); err != nil {
						return err
					}
				}
				if row.failExpr != nil {
					fk, err := c.checkRefrainExpr(st, row.line, rowEnv, row.failExpr)
					if err != nil {
						return err
					}
					if fk == kindBool {
						return row.line.err("fail requires text, not bool")
					}
					continue
				}
				vk, err := c.checkRefrainExpr(st, row.line, rowEnv, row.valExpr)
				if err != nil {
					return err
				}
				if vk != kindUntagged {
					if boundKind != kindUntagged && boundKind != vk {
						if row.isRecourse {
							return row.line.err("match recourse returns incompatible kind %s (expected %s)", vk, boundKind)
						}
						return row.line.err("match rows return incompatible kinds %s and %s", boundKind, vk)
					}
					boundKind = vk
				}
			}
			env[ins.name] = boundKind
		case "match_stmt":
			colKinds, err := c.checkRefrainExprs(st, ins.line, env, ins.matchCols)
			if err != nil {
				return err
			}
			for _, row := range ins.matchRows {
				rowEnv := maps.Clone(env)
				if !row.isRecourse {
					if err := c.checkRefrainCells(st, row.line, env, colKinds, row.cells); err != nil {
						return err
					}
					if err := c.checkRefrainStmts(st, rowEnv, []*instruction{row.stmt}); err != nil {
						return err
					}
				} else {
					if row.errVar != "" {
						rowEnv[row.errVar] = kindText
					}
					if err := c.checkRefrainStmts(st, rowEnv, row.body); err != nil {
						return err
					}
				}
			}
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			if err := c.checkRefrainStmts(st, maps.Clone(env), rows[0].body); err != nil {
				return err
			}
			if rec != nil {
				recEnv := maps.Clone(env)
				if rec.errVar != "" {
					recEnv[rec.errVar] = kindText
				}
				if err := c.checkRefrainStmts(st, recEnv, rec.body); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
