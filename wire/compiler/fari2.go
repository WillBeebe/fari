package compiler

import (
	"math/bits"
	"regexp"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/syntaxpolicy"
	"github.com/WillBeebe/fari/wire/grammar"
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
	kindCache map[uint64]valKind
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
var fari2Reserved = func() map[string]bool {
	words, err := syntaxpolicy.ReservedWords()
	if err != nil {
		panic(err) // invalid compiled-in constants
	}
	reserved := make(map[string]bool, len(words))
	for _, w := range words {
		reserved[w] = true
	}
	return reserved
}()

var (
	singleSegRoute = regexp.MustCompile(`^/([a-z][a-z0-9_]*)$`)
	boolExprMarker = &expr{vkind: kindBool}
)

var nibbleTokens = [16]uint16{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

func boolTokenSlice(v bool) []uint16 {
	if v {
		return nibbleTokens[1:2:2]
	}
	return nibbleTokens[0:1:1]
}

func (c *compiler) isReserved(name string) bool {
	if c.version >= 2 {
		return fari2Reserved[name]
	}
	return name == "input"
}

func (c *compiler) checkBindName(l line, name string) error {
	if !isIdent(name) {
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

func (c *compiler) mergePaths(candidates []grammar.Checker, outer map[string]value, l line) error {
	if c.exactPaths {
		c.paths = candidates
		return nil
	}
	if len(candidates) <= 1 {
		if len(candidates) == 1 && len(outer) == 0 {
			candidates[0].Retain(nil)
		}
		c.paths = candidates
		return nil
	}
	var liveIDs map[string]bool
	if len(outer) > 0 {
		for _, v := range outer {
			if v.id != "" {
				if liveIDs == nil {
					liveIDs = make(map[string]bool, len(outer))
				}
				liveIDs[v.id] = true
			}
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

func clonePaths(paths []grammar.Checker) []grammar.Checker {
	out := make([]grammar.Checker, len(paths))
	for i := range paths {
		out[i] = paths[i].Clone()
	}
	return out
}

func visitExprRefs(e *expr, fn func(string)) {
	if e == nil {
		return
	}
	if e.kind == exprIdent {
		fn(e.name)
	}
	visitExprRefs(e.left, fn)
	visitExprRefs(e.right, fn)
	for _, arg := range e.args {
		visitExprRefs(arg, fn)
	}
	for _, sc := range e.scores {
		visitExprRefs(sc, fn)
	}
	visitCondRefs(e.preferCond, fn)
}

func visitCondRefs(cd *cond, fn func(string)) {
	if cd == nil {
		return
	}
	visitExprRefs(cd.left, fn)
	visitExprRefs(cd.right, fn)
	visitExprRefs(cd.lo, fn)
	visitExprRefs(cd.hi, fn)
	visitCondRefs(cd.a, fn)
	visitCondRefs(cd.b, fn)
}

func collectExprRefs(e *expr, out *[]string) {
	visitExprRefs(e, func(name string) { *out = append(*out, name) })
}

func collectCondRefs(cd *cond, out *[]string) {
	visitCondRefs(cd, func(name string) { *out = append(*out, name) })
}

func (i *instruction) visitRefs(fn func(string)) {
	if i.left != "" {
		fn(i.left)
	}
	if i.right != "" {
		fn(i.right)
	}
	if i.copyName != "" {
		fn(i.copyName)
	}
	if i.reply != "" {
		fn(i.reply)
	}
	visitExprRefs(i.expr, fn)
	visitExprRefs(i.reason, fn)
	visitCondRefs(i.cond, fn)
	for _, col := range i.matchCols {
		visitExprRefs(col, fn)
	}
	for idx := range i.matchRows {
		row := &i.matchRows[idx]
		for cidx := range row.cells {
			cell := &row.cells[cidx]
			visitExprRefs(cell.right, fn)
			visitExprRefs(cell.lo, fn)
			visitExprRefs(cell.hi, fn)
		}
		visitExprRefs(row.valExpr, fn)
		visitExprRefs(row.failExpr, fn)
		if row.stmt != nil {
			row.stmt.visitRefs(fn)
		}
		for _, s := range row.body {
			s.visitRefs(fn)
		}
	}
}

func (i *instruction) refs() []string {
	var out []string
	i.visitRefs(func(name string) { out = append(out, name) })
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

func (c *compiler) addWork(l line, delta uint64) error {
	total, cry := bits.Add64(uint64(c.work), delta, 0)
	if cry != 0 || total > uint64(c.lim.ExpandedWork) {
		return l.err("expanded work exceeds %d instructions", c.lim.ExpandedWork)
	}
	c.work = int(total)
	return nil
}
