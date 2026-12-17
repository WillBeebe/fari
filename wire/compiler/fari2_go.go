package compiler

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/notation"
)

type goRep uint8

const (
	repSlice goRep = iota
	repUint64
	repString
	repBool
)

type goVal struct {
	code string
	rep  goRep
}

type catchFrame struct {
	errVar    string
	caughtVar string
	label     string
	used      bool
}

type hoistedSlice struct {
	name   string
	isArr  bool
	tokens []uint16
}

type hoistedPool struct {
	byKey map[string]string
	list  []hoistedSlice
}

type setMemoPool struct {
	unique map[string][]string
	ac     map[string]*acDFA // nil value means ineligible or exceeds acMaxTableEntries
}

type refSpec struct {
	decl    *refrainDecl
	argReps []goRep
	key     string
	fnName  string
	retRep  goRep
}

type sharedLocalSet struct {
	prefix string
	name   string
}

// tier1Go emits Go statements for Fari 2 Tier 1/2 expressions, conditions, sets,
// matches, refrains, recourse, and failures. It is shared by CompileGoLibrary,
// emitFari2, and actor_emit.go's emitActorsV2.
type tier1Go struct {
	bytes.Buffer
	tracePkg string // empty for normal code and all library builds
	version  int    // Source language version, independent of the wire protocol.
	prefix   string // e.g. "fari_Decide_" or "fari_"
	zero     string // e.g. "DecideResult{}" or "" (when returning only error)
	sets     map[string]wordSet
	setOrd   []string
	tmp      int
	indent   int

	needErrors       bool
	needSlices       bool
	needStrings      bool
	needMathBits     bool
	needEncUint      bool
	needDecUint      bool
	needEncText      bool
	needDecText      bool
	needParseGlyphs  bool
	needFmt          bool
	needOS           bool
	needStrconv      bool
	needRawASCII     bool
	needEncBool      bool
	needFirstOf      bool
	needAfter        bool
	needCountOf      bool
	needLower        bool
	needTrim         bool
	needFirstOfStr   bool
	needAfterStr     bool
	needCountOfStr   bool
	needLowerStr     bool
	needTrimStr      bool
	needValidateText bool
	needNibbleCmp    bool
	needAnyInFn      bool
	needAllInFn      bool
	needNoneInFn     bool
	needAnyInMap     bool
	needAllInMap     bool
	needNoneInMap    bool
	needAnyInEq      bool
	needAllInEq      bool
	needNoneInEq     bool
	needHasPrefix    bool
	needHasSuffix    bool
	needHasContains  bool
	needDecBool      bool
	rulingBool       bool
	catchMode        bool
	catchBreakVar    string
	catchBreakUsed   bool
	inRefrain        bool
	catchRetVar      string
	catchRetFlag     string
	rulingVar        string
	rulingValVar     string
	rulingReasonVar  string
	recourseVar      string
	setPrefix        map[string]string
	setAlias         map[string]string
	usedSetMap       map[string]bool
	usedSetFn        map[string]bool
	usedSetSlice     map[string]bool
	usedSetAC        map[string]bool
	varReps          map[string]goRep
	catchStack       []*catchFrame
	hoist            *hoistedPool
	setMemo          *setMemoPool
	refMap           map[string]*refSpec
	refList          []*refSpec
	refQueue         []*refSpec
}

func newTier1Go(prefix, zero string, sets map[string]wordSet, setOrd []string) *tier1Go {
	return &tier1Go{
		prefix:       prefix,
		zero:         zero,
		sets:         sets,
		setOrd:       setOrd,
		usedSetMap:   map[string]bool{},
		usedSetFn:    map[string]bool{},
		usedSetSlice: map[string]bool{},
		varReps:      map[string]goRep{},
		hoist:        &hoistedPool{byKey: map[string]string{}},
	}
}

func (c *compiler) newGoEmitter(prefix string) *tier1Go {
	g := newTier1Go(prefix, "", c.sets, c.setOrder)
	g.version = c.version
	if c.trace {
		g.tracePkg = "stage"
	}
	return g
}

func (g *tier1Go) traceStep(line int) {
	if g.tracePkg != "" && line > 0 {
		g.ln(g.tracePkg, ".TraceStep(", strconv.Itoa(line), ")")
	}
}

func (g *tier1Go) traceTest(line int, test string) string {
	if g.tracePkg != "" {
		return g.tracePkg + ".TraceTest(" + strconv.Itoa(line) + ", " + stripOuterParens(test) + ")"
	}
	return test
}

// Only raw glyphs use the expanded alphabet. Numeric and text values keep
// their canonical nibble encodings and their checked decoders below.
func (g *tier1Go) maxGlyph() int {
	if g.version == 3 {
		return notation.MaxSymbol64
	}
	return notation.MaxSymbol
}

func (g *tier1Go) ensureSetMemo() *setMemoPool {
	if g.setMemo == nil {
		g.setMemo = &setMemoPool{}
	}
	return g.setMemo
}

func (g *tier1Go) shareHoist(other *tier1Go) {
	if other != nil {
		if other.hoist != nil {
			g.hoist = other.hoist
		}
		g.setMemo = other.ensureSetMemo()
	}
}

func (g *tier1Go) fresh(base string) string {
	g.tmp++
	var stack [64]byte
	if len(base)+1+20 <= len(stack) {
		n := copy(stack[:], base)
		stack[n] = '_'
		return string(strconv.AppendInt(stack[:n+1], int64(g.tmp), 10))
	}
	buf := make([]byte, 0, len(base)+22)
	buf = append(buf, base...)
	buf = append(buf, '_')
	return string(strconv.AppendInt(buf, int64(g.tmp), 10))
}

func (g *tier1Go) linef(f string, a ...any) {
	if g.indent > 0 {
		writeGoIndent(&g.Buffer, g.indent)
	}
	fmt.Fprintf(&g.Buffer, f+"\n", a...)
}

func (g *tier1Go) ln(parts ...string) {
	writeGoIndent(&g.Buffer, g.indent)
	for _, p := range parts {
		g.WriteString(p)
	}
	g.WriteByte('\n')
}

func (g *tier1Go) open(parts ...string) {
	writeGoIndent(&g.Buffer, g.indent)
	if len(parts) > 0 {
		for _, p := range parts {
			g.WriteString(p)
		}
		g.WriteString(" {\n")
	} else {
		g.WriteString("{\n")
	}
	g.indent++
}

func (g *tier1Go) openNoSpace(parts ...string) {
	writeGoIndent(&g.Buffer, g.indent)
	for _, p := range parts {
		g.WriteString(p)
	}
	g.WriteString("{\n")
	g.indent++
}

func (g *tier1Go) openIf(cond string) {
	g.open("if ", stripOuterParens(cond))
}

func (g *tier1Go) close() {
	g.indent--
	writeGoIndent(&g.Buffer, g.indent)
	g.WriteString("}\n")
}

func (g *tier1Go) elseOpen() {
	g.indent--
	writeGoIndent(&g.Buffer, g.indent)
	g.WriteString("} else {\n")
	g.indent++
}

func (g *tier1Go) elseIfOpen(cond string) {
	g.indent--
	writeGoIndent(&g.Buffer, g.indent)
	g.WriteString("} else if ")
	g.WriteString(stripOuterParens(cond))
	g.WriteString(" {\n")
	g.indent++
}

func inspectGoExpr(s, chars string) (balancedOuter, hasUnquoted bool) {
	depth := 0
	inQuote := false
	esc := false
	outerClosedEarly := len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')'
	for i := 0; i < len(s); i++ {
		b := s[i]
		if inQuote {
			if esc {
				esc = false
			} else if b == '\\' {
				esc = true
			} else if b == '"' {
				inQuote = false
			}
			continue
		}
		if b == '"' {
			inQuote = true
			continue
		}
		if chars != "" && strings.IndexByte(chars, b) >= 0 {
			hasUnquoted = true
		}
		if b == '(' {
			depth++
		} else if b == ')' {
			depth--
			if depth == 0 && i < len(s)-1 {
				outerClosedEarly = true
			}
		}
	}
	return !outerClosedEarly && depth == 0, hasUnquoted
}

func stripOuterParens(s string) string {
	for {
		bal, _ := inspectGoExpr(s, "")
		if !bal {
			return s
		}
		s = s[1 : len(s)-1]
	}
}

func (g *tier1Go) writeQuote(s string) {
	var stack [128]byte
	if len(s)*2+2 <= len(stack) {
		g.Write(strconv.AppendQuote(stack[:0], s))
		return
	}
	g.WriteString(strconv.Quote(s))
}

func quoteBuf(b *bytes.Buffer, s string) {
	var stack [128]byte
	if len(s)*2+2 <= len(stack) {
		b.Write(strconv.AppendQuote(stack[:0], s))
		return
	}
	b.WriteString(strconv.Quote(s))
}

func (g *tier1Go) varRep(code string) goRep {
	if r, ok := g.varReps[code]; ok {
		return r
	}
	return repSlice
}

func (g *tier1Go) emitRetZero() {
	if g.zero != "" {
		g.WriteString(g.zero)
		g.WriteString(", ")
	}
}

func (g *tier1Go) emitRetFatal(errExpr string) {
	writeGoIndent(&g.Buffer, g.indent)
	g.WriteString("return ")
	g.emitRetZero()
	g.WriteString(errExpr)
	g.WriteByte('\n')
}

func (g *tier1Go) emitFailFatal(msg string) {
	g.needErrors = true
	writeGoIndent(&g.Buffer, g.indent)
	g.WriteString("return ")
	g.emitRetZero()
	g.WriteString("errors.New(")
	g.writeQuote(msg)
	g.WriteString(")\n")
}

func (g *tier1Go) emitRetErr(errExpr string) {
	if len(g.catchStack) > 0 {
		cf := g.catchStack[len(g.catchStack)-1]
		cf.used = true
		inner := stripOuterParens(errExpr)
		_, needParen := inspectGoExpr(inner, " &|+-*/^%!<=>")
		if needParen {
			g.ln(cf.errVar, " = (", inner, ").Error()")
		} else {
			g.ln(cf.errVar, " = ", inner, ".Error()")
		}
		g.ln(cf.caughtVar, " = true")
		g.ln("goto ", cf.label)
		return
	}
	g.emitRetFatal(errExpr)
}

func (g *tier1Go) emitFailMsg(msg string) {
	if len(g.catchStack) > 0 {
		cf := g.catchStack[len(g.catchStack)-1]
		cf.used = true
		writeGoIndent(&g.Buffer, g.indent)
		g.WriteString(cf.errVar)
		g.WriteString(" = ")
		g.writeQuote(msg)
		g.WriteByte('\n')
		g.ln(cf.caughtVar, " = true")
		g.ln("goto ", cf.label)
		return
	}
	g.emitFailFatal(msg)
}

func (g *tier1Go) emitFailStrExpr(strExpr string) {
	if len(g.catchStack) > 0 {
		cf := g.catchStack[len(g.catchStack)-1]
		cf.used = true
		g.ln(cf.errVar, " = ", strExpr)
		g.ln(cf.caughtVar, " = true")
		g.ln("goto ", cf.label)
		return
	}
	g.needErrors = true
	g.emitRetFatal("errors.New(" + strExpr + ")")
}

func (g *tier1Go) emitBreak() {
	if g.catchBreakVar != "" {
		g.catchBreakUsed = true
		g.ln(g.catchBreakVar, " = true")
		g.ln("break")
		return
	}
	g.ln("break")
}

func (g *tier1Go) emitReturn(valExpr string) {
	g.ln("return ", valExpr, ", nil")
}

func (g *tier1Go) h(name string) string {
	return g.prefix + name
}

func (g *tier1Go) setKey(name string) (prefix, canonical string) {
	prefix = g.prefix
	if p := g.setPrefix[name]; p != "" {
		prefix = p
	}
	canonical = name
	if a := g.setAlias[name]; a != "" {
		canonical = a
	}
	return prefix, canonical
}

func (g *tier1Go) setVar(kind, name string) string {
	p, c := g.setKey(name)
	return p + kind + c
}

func (g *tier1Go) hoistTokens(tag byte, prefix string, isArr bool, tokens []uint16) string {
	if g.hoist == nil {
		g.hoist = &hoistedPool{byKey: map[string]string{}}
	}
	var keyBuf [128]byte
	b := keyBuf[:0]
	b = append(b, tag)
	b = appendNumbers(b, tokens)
	key := string(b)
	if name, ok := g.hoist.byKey[key]; ok {
		return name
	}
	name := g.h(prefix + strconv.Itoa(len(g.hoist.list)))
	g.hoist.byKey[key] = name
	g.hoist.list = append(g.hoist.list, hoistedSlice{name: name, isArr: isArr, tokens: tokens})
	return name
}

func (g *tier1Go) hoistArray(tokens []uint16) string {
	return g.hoistTokens('A', "lit_", true, tokens)
}

func (g *tier1Go) hoistDefaultSlice(tokens []uint16) string {
	return g.hoistTokens('D', "def_", false, tokens)
}

func (g *tier1Go) mergeFrom(other *tier1Go, sharedSets map[string]bool) {
	g.needErrors = g.needErrors || other.needErrors
	g.needSlices = g.needSlices || other.needSlices
	g.needStrings = g.needStrings || other.needStrings
	g.needMathBits = g.needMathBits || other.needMathBits
	g.needEncUint = g.needEncUint || other.needEncUint
	g.needDecUint = g.needDecUint || other.needDecUint
	g.needEncText = g.needEncText || other.needEncText
	g.needDecText = g.needDecText || other.needDecText
	g.needParseGlyphs = g.needParseGlyphs || other.needParseGlyphs
	g.needFmt = g.needFmt || other.needFmt
	g.needOS = g.needOS || other.needOS
	g.needStrconv = g.needStrconv || other.needStrconv
	g.needRawASCII = g.needRawASCII || other.needRawASCII
	g.needEncBool = g.needEncBool || other.needEncBool
	g.needFirstOf = g.needFirstOf || other.needFirstOf
	g.needAfter = g.needAfter || other.needAfter
	g.needCountOf = g.needCountOf || other.needCountOf
	g.needLower = g.needLower || other.needLower
	g.needTrim = g.needTrim || other.needTrim
	g.needFirstOfStr = g.needFirstOfStr || other.needFirstOfStr
	g.needAfterStr = g.needAfterStr || other.needAfterStr
	g.needCountOfStr = g.needCountOfStr || other.needCountOfStr
	g.needLowerStr = g.needLowerStr || other.needLowerStr
	g.needTrimStr = g.needTrimStr || other.needTrimStr
	g.needValidateText = g.needValidateText || other.needValidateText
	g.needNibbleCmp = g.needNibbleCmp || other.needNibbleCmp
	g.needAnyInFn = g.needAnyInFn || other.needAnyInFn
	g.needAllInFn = g.needAllInFn || other.needAllInFn
	g.needNoneInFn = g.needNoneInFn || other.needNoneInFn
	g.needAnyInMap = g.needAnyInMap || other.needAnyInMap
	g.needAllInMap = g.needAllInMap || other.needAllInMap
	g.needNoneInMap = g.needNoneInMap || other.needNoneInMap
	g.needAnyInEq = g.needAnyInEq || other.needAnyInEq
	g.needAllInEq = g.needAllInEq || other.needAllInEq
	g.needNoneInEq = g.needNoneInEq || other.needNoneInEq
	g.needHasPrefix = g.needHasPrefix || other.needHasPrefix
	g.needHasSuffix = g.needHasSuffix || other.needHasSuffix
	g.needHasContains = g.needHasContains || other.needHasContains
	g.needDecBool = g.needDecBool || other.needDecBool
	for k, v := range other.usedSetMap {
		if v && (sharedSets == nil || sharedSets[k]) {
			g.usedSetMap[k] = true
		}
	}
	for k, v := range other.usedSetFn {
		if v && (sharedSets == nil || sharedSets[k]) {
			g.usedSetFn[k] = true
		}
	}
	for k, v := range other.usedSetSlice {
		if v && (sharedSets == nil || sharedSets[k]) {
			g.usedSetSlice[k] = true
		}
	}
	for k, v := range other.usedSetAC {
		if v && (sharedSets == nil || (sharedSets[k] && other.setPrefix[k] == "")) {
			if g.usedSetAC == nil {
				g.usedSetAC = map[string]bool{}
			}
			g.usedSetAC[k] = true
		}
	}
	if other.hoist != nil && g.hoist != other.hoist {
		if g.hoist == nil {
			g.hoist = &hoistedPool{byKey: map[string]string{}}
		}
		for _, hs := range other.hoist.list {
			var key string
			if hs.isArr {
				key = "A" + formatNumbers(hs.tokens)
			} else {
				key = "D" + formatNumbers(hs.tokens)
			}
			if _, ok := g.hoist.byKey[key]; !ok {
				g.hoist.byKey[key] = hs.name
				g.hoist.list = append(g.hoist.list, hs)
			}
		}
	}
}

func lookupSetCache[V any](g *tier1Go, m map[string]V, setName string) (V, bool) {
	var zero V
	if m == nil {
		return zero, false
	}
	var kb [128]byte
	p, c := g.setKey(setName)
	if len(p)+2+len(c) <= len(kb) {
		n := copy(kb[:], p)
		n += copy(kb[n:], "u_")
		n += copy(kb[n:], c)
		v, ok := m[string(kb[:n])]
		return v, ok
	}
	v, ok := m[p+"u_"+c]
	return v, ok
}

func (g *tier1Go) uniqueSetMembers(setName string) []string {
	memo := g.ensureSetMemo()
	if m, ok := lookupSetCache(g, memo.unique, setName); ok {
		return m
	}
	members := uniqueMembers(g.sets[setName].members)
	if memo.unique == nil {
		memo.unique = map[string][]string{}
	}
	memo.unique[g.setVar("u_", setName)] = members
	return members
}

func (g *tier1Go) getACDFA(setName string, members []string) *acDFA {
	memo := g.ensureSetMemo()
	if dfa, ok := lookupSetCache(g, memo.ac, setName); ok {
		return dfa
	}
	if memo.ac == nil {
		memo.ac = map[string]*acDFA{}
	}
	dfa := buildACDFA(members)
	memo.ac[g.setVar("u_", setName)] = dfa
	return dfa
}

func uniqueMembers(members []string) []string {
	if len(members) <= 1 {
		return members
	}
	seen := make(map[string]struct{}, len(members))
	out := make([]string, 0, len(members))
	for _, m := range members {
		if _, ok := seen[m]; !ok {
			seen[m] = struct{}{}
			out = append(out, m)
		}
	}
	return out
}

func isSimpleGoAtom(s string) bool {
	if len(s) == 0 {
		return false
	}
	if s[0] == '"' {
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

func goTypeStr(rep goRep) string {
	switch rep {
	case repUint64:
		return "uint64"
	case repString:
		return "string"
	case repBool:
		return "bool"
	default:
		return "[]uint16"
	}
}

func inputFormRep(form inputForm) goRep {
	switch form {
	case inputNum:
		return repUint64
	case inputString:
		return repString
	case inputBool:
		return repBool
	default:
		return repSlice
	}
}

func zeroLiteral(rep goRep) string {
	switch rep {
	case repUint64:
		return "0"
	case repString:
		return `""`
	case repBool:
		return "false"
	default:
		return "nil"
	}
}

func (g *tier1Go) imports(extra ...string) []string {
	var list []string
	if g.needErrors {
		list = append(list, "errors")
	}
	if g.needFmt {
		list = append(list, "fmt")
	}
	if g.needMathBits {
		list = append(list, "math/bits")
	}
	if g.needOS {
		list = append(list, "os")
	}
	if g.needSlices {
		list = append(list, "slices")
	}
	if g.needStrconv {
		list = append(list, "strconv")
	}
	if g.needStrings {
		list = append(list, "strings")
	}
	list = append(list, extra...)
	slices.Sort(list)
	return slices.Compact(list)
}
