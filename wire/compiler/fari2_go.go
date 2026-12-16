package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/format"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

// tier1Go emits Go statements for Fari 2 Tier 1 expressions, conditions, sets,
// matches, and failures. It is shared by both CompileGoLibrary and emitFari2,
// parameterized by helper prefix (to prevent symbol collisions when multiple
// generated library functions live in one package) and error-return syntax.
type tier1Go struct {
	bytes.Buffer
	prefix string // e.g. "fari_Decide_" or "fari_"
	zero   string // e.g. "DecideResult{}" or "" (when returning only error)
	sets   map[string]wordSet
	setOrd []string
	tmp    int

	needErrors      bool
	needSlices      bool
	needStrings     bool
	needMathBits    bool
	needEncUint     bool
	needDecUint     bool
	needEncText     bool
	needDecText     bool
	needParseGlyphs bool
	needFmt         bool
	needOS          bool
	needStrconv     bool
	usedSetMap      map[string]bool
	usedSetSlice    map[string]bool
}

func newTier1Go(prefix, zero string, sets map[string]wordSet, setOrd []string) *tier1Go {
	return &tier1Go{
		prefix:       prefix,
		zero:         zero,
		sets:         sets,
		setOrd:       setOrd,
		usedSetMap:   map[string]bool{},
		usedSetSlice: map[string]bool{},
	}
}

func (g *tier1Go) fresh(base string) string {
	g.tmp++
	return fmt.Sprintf("%s_%d", base, g.tmp)
}

func (g *tier1Go) linef(f string, a ...any) {
	fmt.Fprintf(&g.Buffer, f+"\n", a...)
}

func (g *tier1Go) retErr(errExpr string) string {
	if g.zero == "" {
		return "return " + errExpr
	}
	return "return " + g.zero + ", " + errExpr
}

func (g *tier1Go) fail(msg string) string {
	g.needErrors = true
	return g.retErr("errors.New(" + strconv.Quote(msg) + ")")
}

func (g *tier1Go) h(name string) string {
	return g.prefix + name
}

func (g *tier1Go) exprCode(e *expr, lookup func(string) string) string {
	if e.kind == exprIdent {
		return lookup(e.name)
	}
	if len(e.tokens) == 0 {
		return "[]uint16{}"
	}
	return "[]uint16{" + numbers(e.tokens) + "}"
}

// emitExprUint64 emits code for a numeric expression and returns a uint64 Go expression or variable name.
func (g *tier1Go) emitExprUint64(e *expr, lookup func(string) string) string {
	switch e.kind {
	case exprLit:
		if e.isNum {
			return fmt.Sprintf("uint64(%d)", e.numVal)
		}
		return g.decodeToUint64(g.exprCode(e, lookup))
	case exprIdent:
		return g.decodeToUint64(lookup(e.name))
	case exprBin:
		lv := g.emitExprUint64(e.left, lookup)
		rv := g.emitExprUint64(e.right, lookup)
		res := g.fresh("n")
		switch e.op {
		case "plus":
			g.needMathBits = true
			cry := g.fresh("cry")
			g.linef("%s, %s := bits.Add64(%s, %s, 0)", res, cry, lv, rv)
			g.linef("if %s != 0 { %s }", cry, g.fail("integer overflow"))
		case "minus":
			g.needMathBits = true
			brw := g.fresh("brw")
			g.linef("%s, %s := bits.Sub64(%s, %s, 0)", res, brw, lv, rv)
			g.linef("if %s != 0 { %s }", brw, g.fail("integer underflow"))
		case "times":
			g.needMathBits = true
			hi := g.fresh("hi")
			g.linef("%s, %s := bits.Mul64(%s, %s)", hi, res, lv, rv)
			g.linef("if %s != 0 { %s }", hi, g.fail("integer overflow"))
		case "divided by":
			g.linef("if %s == 0 { %s }", rv, g.fail("division by zero"))
			g.linef("%s := %s / %s", res, lv, rv)
		case "percent of":
			g.needMathBits = true
			hi, lo, rem := g.fresh("phi"), g.fresh("plo"), g.fresh("prem")
			g.linef("%s, %s := bits.Mul64(%s, %s)", hi, lo, lv, rv)
			g.linef("if %s >= 100 { %s }", hi, g.fail("integer overflow"))
			g.linef("%s, %s := bits.Div64(%s, %s, 100)", res, rem, hi, lo)
			g.linef("_ = %s", rem)
		}
		return res
	case exprMinMax:
		res := g.fresh("mm")
		first := g.emitExprUint64(e.args[0], lookup)
		g.linef("%s := %s", res, first)
		cmpOp := "<"
		if e.op == "max" {
			cmpOp = ">"
		}
		for _, arg := range e.args[1:] {
			av := g.emitExprUint64(arg, lookup)
			g.linef("if %s %s %s { %s = %s }", av, cmpOp, res, res, av)
		}
		return res
	}
	return "uint64(0)"
}

func (g *tier1Go) decodeToUint64(wordCode string) string {
	g.needDecUint = true
	nv := g.fresh("nu")
	ev := g.fresh("ne")
	g.linef("%s, %s := %s(%s)", nv, ev, g.h("decodeUint64"), wordCode)
	g.linef("if %s != nil { %s }", ev, g.retErr(ev))
	return nv
}

// emitExpr emits code for any expression and returns a []uint16 Go expression or variable name.
func (g *tier1Go) emitExpr(e *expr, lookup func(string) string) string {
	if e.kind == exprBin || e.kind == exprMinMax {
		nv := g.emitExprUint64(e, lookup)
		g.needEncUint = true
		out := g.fresh("ev")
		g.linef("%s := %s(%s)", out, g.h("encodeUint64"), nv)
		return out
	}
	return g.exprCode(e, lookup)
}

// emitFail emits a runtime failure from a Fari 2 fail message expression.
func (g *tier1Go) emitFail(msg *expr, lookup func(string) string) {
	if msg.kind == exprLit && msg.isStr {
		g.linef("%s", g.fail(msg.strVal))
		return
	}
	g.needDecText = true
	tv, ev := g.fresh("fm"), g.fresh("fe")
	g.linef("if %s, %s := %s(%s); %s != nil { %s } else { %s }",
		tv, ev, g.h("decodeText"), g.exprCode(msg, lookup), ev,
		g.fail("invalid failure message"),
		g.retErr("errors.New("+tv+")"))
	g.needErrors = true
}

// emitExpect emits an expect check with optional "because" reason expression.
func (g *tier1Go) emitExpect(l line, cd *cond, legacyLeft, legacyOp, legacyRight string, reason *expr, expectText string, lookup func(string) string) {
	var okVar string
	if cd != nil {
		okVar = g.emitCond(cd, lookup)
	} else {
		okVar = g.fresh("ok")
		g.needSlices = true
		cmp := fmt.Sprintf("slices.Equal(%s, %s)", lookup(legacyLeft), lookup(legacyRight))
		if legacyOp == "!=" {
			cmp = "!" + cmp
		}
		g.linef("%s := %s", okVar, cmp)
	}
	base := fmt.Sprintf("line %d: %s failed", l.num, l.text)
	if expectText != "" {
		base = fmt.Sprintf("line %d: %s failed", l.num, expectText)
	}
	if reason == nil {
		g.linef("if !%s { %s }", okVar, g.fail(base))
		return
	}
	if reason.kind == exprLit && reason.isStr {
		g.linef("if !%s { %s }", okVar, g.fail(base+": "+reason.strVal))
		return
	}
	g.needDecText = true
	g.needErrors = true
	tv, ev := g.fresh("rm"), g.fresh("re")
	g.linef("if !%s {", okVar)
	g.linef("if %s, %s := %s(%s); %s != nil { %s } else { %s }",
		tv, ev, g.h("decodeText"), g.exprCode(reason, lookup), ev,
		g.fail(base+": invalid failure message"),
		g.retErr("errors.New("+strconv.Quote(base+": ")+"+"+tv+")"))
	g.linef("}")
}

func (g *tier1Go) emitCmpExprs(op, lhsCode string, lhsExpr *expr, rhsCode string, rhsExpr *expr, lookup func(string) string) string {
	out := g.fresh("cmp")
	if op == "==" || op == "!=" {
		lc, rc := lhsCode, rhsCode
		if lhsExpr != nil {
			lc = g.emitExpr(lhsExpr, lookup)
		}
		if rhsExpr != nil {
			rc = g.emitExpr(rhsExpr, lookup)
		}
		g.needSlices = true
		e := fmt.Sprintf("slices.Equal(%s, %s)", lc, rc)
		if op == "!=" {
			e = "!" + e
		}
		g.linef("%s := %s", out, e)
		return out
	}
	var lv, rv string
	if lhsExpr != nil {
		lv = g.emitExprUint64(lhsExpr, lookup)
	} else {
		lv = g.decodeToUint64(lhsCode)
	}
	if rhsExpr != nil {
		rv = g.emitExprUint64(rhsExpr, lookup)
	} else {
		rv = g.decodeToUint64(rhsCode)
	}
	g.linef("%s := %s %s %s", out, lv, op, rv)
	return out
}

func (g *tier1Go) emitBetween(lhsCode string, lhsExpr, lo, hi *expr, lookup func(string) string) string {
	var lv string
	if lhsExpr != nil {
		lv = g.emitExprUint64(lhsExpr, lookup)
	} else {
		lv = g.decodeToUint64(lhsCode)
	}
	lov := g.emitExprUint64(lo, lookup)
	hiv := g.emitExprUint64(hi, lookup)
	g.linef("if %s > %s { %s }", lov, hiv, g.fail("invalid between range"))
	out := g.fresh("btw")
	g.linef("%s := %s >= %s && %s <= %s", out, lv, lov, lv, hiv)
	return out
}

func (g *tier1Go) emitSetTest(op, wordCode string, isLitStr bool, litStr string, setName string) string {
	out := g.fresh("st")
	var sv string
	if isLitStr {
		sv = strconv.Quote(litStr)
	} else {
		g.needDecText = true
		sv = g.fresh("sv")
		ev := g.fresh("se")
		g.linef("%s, %s := %s(%s)", sv, ev, g.h("decodeText"), wordCode)
		g.linef("if %s != nil { %s }", ev, g.retErr(ev))
	}
	switch op {
	case "in":
		g.usedSetMap[setName] = true
		g.linef("_, %s := %s[%s]", out, g.h("setm_"+setName), sv)
	case "any_in":
		g.usedSetMap[setName] = true
		g.needStrings = true
		wv := g.fresh("sw")
		g.linef("%s := false", out)
		g.linef("for _, %s := range strings.Fields(%s) { if _, ok := %s[%s]; ok { %s = true; break } }",
			wv, sv, g.h("setm_"+setName), wv, out)
	case "starts":
		g.usedSetSlice[setName] = true
		g.needStrings = true
		mv := g.fresh("sm")
		g.linef("%s := false", out)
		g.linef("for _, %s := range %s { if strings.HasPrefix(%s, %s) { %s = true; break } }",
			mv, g.h("sets_"+setName), sv, mv, out)
	case "contains":
		g.usedSetSlice[setName] = true
		g.needStrings = true
		mv := g.fresh("sm")
		g.linef("%s := false", out)
		g.linef("for _, %s := range %s { if strings.Contains(%s, %s) { %s = true; break } }",
			mv, g.h("sets_"+setName), sv, mv, out)
	}
	return out
}

func (g *tier1Go) emitCond(cd *cond, lookup func(string) string) string {
	switch cd.kind {
	case condEmpty:
		out := g.fresh("emp")
		g.linef("%s := len(%s) == 0", out, g.exprCode(cd.left, lookup))
		return out
	case condCmp:
		return g.emitCmpExprs(cd.op, "", cd.left, "", cd.right, lookup)
	case condBetween:
		return g.emitBetween("", cd.left, cd.lo, cd.hi, lookup)
	case condSet:
		return g.emitSetTest(cd.op, g.exprCode(cd.left, lookup), cd.left.kind == exprLit && cd.left.isStr, cd.left.strVal, cd.setName)
	case condNot:
		sub := g.emitCond(cd.a, lookup)
		out := g.fresh("not")
		g.linef("%s := !%s", out, sub)
		return out
	case condAnd:
		out := g.fresh("and")
		g.linef("%s := false", out)
		g.linef("{")
		lv := g.emitCond(cd.a, lookup)
		g.linef("if %s {", lv)
		rv := g.emitCond(cd.b, lookup)
		g.linef("%s = %s", out, rv)
		g.linef("}")
		g.linef("}")
		return out
	case condOr:
		out := g.fresh("or")
		g.linef("%s := false", out)
		g.linef("{")
		lv := g.emitCond(cd.a, lookup)
		g.linef("if %s { %s = true } else {", lv, out)
		rv := g.emitCond(cd.b, lookup)
		g.linef("%s = %s", out, rv)
		g.linef("}")
		g.linef("}")
		return out
	}
	return "false"
}

func (g *tier1Go) emitMatchCols(cols []*expr, lookup func(string) string) []string {
	vars := make([]string, len(cols))
	for i, col := range cols {
		ev := g.emitExpr(col, lookup)
		cv := g.fresh("mc")
		g.linef("%s := %s", cv, ev)
		g.linef("_ = %s", cv)
		vars[i] = cv
	}
	return vars
}

func (g *tier1Go) emitRowGuard(colVars []string, cells []matchCell, lookup func(string) string) (string, bool) {
	allWild := true
	for _, cell := range cells {
		if cell.kind != cellWild {
			allWild = false
			break
		}
	}
	if allWild {
		return "", true
	}
	okVar := g.fresh("rm")
	g.linef("%s := true", okVar)
	for i, cell := range cells {
		if cell.kind == cellWild {
			continue
		}
		cv := colVars[i]
		g.linef("if %s {", okVar)
		var res string
		switch cell.kind {
		case cellEmpty:
			res = g.fresh("ce")
			g.linef("%s := len(%s) == 0", res, cv)
		case cellCmp:
			res = g.emitCmpExprs(cell.op, cv, nil, "", cell.right, lookup)
		case cellBetween:
			res = g.emitBetween(cv, nil, cell.lo, cell.hi, lookup)
		case cellSet:
			res = g.emitSetTest(cell.op, cv, false, "", cell.setName)
		}
		if cell.neg {
			g.linef("%s = !%s", okVar, res)
		} else {
			g.linef("%s = %s", okVar, res)
		}
		g.linef("}")
	}
	return okVar, false
}

func (g *tier1Go) writeHelpers(out *bytes.Buffer) {
	for _, name := range g.setOrd {
		ws := g.sets[name]
		if g.usedSetMap[name] {
			fmt.Fprintf(out, "\nvar %s = map[string]struct{}{", g.h("setm_"+name))
			for _, m := range ws.members {
				fmt.Fprintf(out, "%s: {}, ", strconv.Quote(m))
			}
			out.WriteString("}\n")
		}
		if g.usedSetSlice[name] {
			fmt.Fprintf(out, "\nvar %s = []string{", g.h("sets_"+name))
			for _, m := range ws.members {
				fmt.Fprintf(out, "%s, ", strconv.Quote(m))
			}
			out.WriteString("}\n")
		}
	}
	if g.needEncUint {
		fmt.Fprintf(out, `
func %s(n uint64) []uint16 {
	if n == 0 {
		return []uint16{0}
	}
	var buf [16]uint16
	i := 16
	for n > 0 {
		i--
		buf[i] = uint16(n & 15)
		n >>= 4
	}
	return append([]uint16(nil), buf[i:]...)
}
`, g.h("encodeUint64"))
	}
	if g.needDecUint {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (uint64, error) {
	if len(w) == 0 || len(w) > 16 || (len(w) > 1 && w[0] == 0) {
		return 0, errors.New("expected canonical unsigned integer")
	}
	var n uint64
	for _, s := range w {
		if s > 15 {
			return 0, errors.New("expected canonical unsigned integer")
		}
		n = n<<4 | uint64(s)
	}
	return n, nil
}
`, g.h("decodeUint64"))
	}
	if g.needEncText {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(s string) ([]uint16, error) {
	if len(s) > %d {
		return nil, errors.New("string input exceeds %d ASCII bytes")
	}
	out := make([]uint16, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 32 || ch > 126 {
			return nil, errors.New("expected printable ASCII in string input")
		}
		out = append(out, uint16(ch>>4), uint16(ch&15))
	}
	return out, nil
}
`, g.h("encodeText"), limits.V1.LiteralBytes, limits.V1.LiteralBytes)
	}
	if g.needDecText {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(w []uint16) (string, error) {
	if len(w)%%2 != 0 {
		return "", errors.New("expected printable ASCII")
	}
	b := make([]byte, len(w)/2)
	for i := range b {
		hi, lo := w[2*i], w[2*i+1]
		if hi > 15 || lo > 15 {
			return "", errors.New("expected printable ASCII")
		}
		ch := hi<<4 | lo
		if ch < 32 || ch > 126 {
			return "", errors.New("expected printable ASCII")
		}
		b[i] = byte(ch)
	}
	return string(b), nil
}
`, g.h("decodeText"))
	}
	if g.needParseGlyphs {
		g.needErrors = true
		fmt.Fprintf(out, `
func %s(s string) ([]uint16, error) {
	if len(s) > %d {
		return nil, errors.New("input exceeds %d symbols")
	}
	out := make([]uint16, 0, len(s)/4)
	for len(s) > 0 {
		if len(s) < 4 || s[0] != '<' || s[3] != '>' || s[1] < '0' || s[1] > '1' || s[2] < '0' || s[2] > '9' || s[1:3] > "15" {
			return nil, errors.New("expected <00> through <15> in glyph input")
		}
		out = append(out, uint16(10*(s[1]-'0')+s[2]-'0'))
		s = s[4:]
	}
	return out, nil
}
`, g.h("parseGlyphs"), 4*limits.V1.InputSymbols, limits.V1.InputSymbols)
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
	return list
}

// emitFari2 emits an executable Go program (and a placeholder Rust compile_error
// since Rust runtime/template files are untouched in Tier 1) for a fari 2 program
// that uses Tier 1 forms.
func emitFari2(c *compiler, digest string) (*Sources, error) {
	g := newTier1Go("fari_", "", c.sets, c.setOrder)
	varVars := map[string]string{"input": "s.Input"}
	var scopeStack []map[string]string
	lookup := func(name string) string { return varVars[name] }

	goDefaults := "nil"
	if c.defaults != nil {
		goDefaults = "[]uint16{" + numbers(c.defaults) + "}"
	}

	g.linef("func main() {")
	if len(c.namedInputs) > 0 {
		g.needOS = true
		g.needStrings = true
		g.needFmt = true
		g.needErrors = true
		for _, ni := range c.namedInputs {
			vn := g.fresh("in_" + ni.name)
			varVars[ni.name] = vn
			g.linef("%s := []uint16{%s}", vn, numbers(ni.tokens))
		}
		g.linef("var rest []string")
		g.linef("args := os.Args[1:]")
		g.linef("for idx := 0; idx < len(args); idx++ {")
		g.linef("arg := args[idx]")
		g.linef("var kv string")
		g.linef("if arg == \"-set\" || arg == \"--set\" {")
		g.linef("if idx+1 >= len(args) { os.Exit(stage.ExitCode(os.Stderr, errors.New(\"missing argument for -set\"))) }")
		g.linef("idx++; kv = args[idx]")
		g.linef("} else if strings.HasPrefix(arg, \"-set=\") { kv = arg[5:] } else if strings.HasPrefix(arg, \"--set=\") { kv = arg[6:] } else { rest = append(rest, arg); continue }")
		g.linef("k, v, ok := strings.Cut(kv, \"=\")")
		g.linef("if !ok { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"expected -set name=value, got %%q\", kv))) }")
		g.linef("switch k {")
		for _, ni := range c.namedInputs {
			vn := varVars[ni.name]
			g.linef("case %q:", ni.name)
			switch ni.form {
			case inputGlyph:
				g.needParseGlyphs = true
				g.linef("toks, err := %s(v)", g.h("parseGlyphs"))
				g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
				g.linef("%s = toks", vn)
			case inputNum:
				g.needStrconv = true
				g.needEncUint = true
				if ni.vkind == kindPlain {
					g.linef("if len(v) == 0 || (len(v) > 1 && v[0] == '0') { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: invalid unsigned decimal %%q\", v))) }", ni.name)
					g.linef("n, err := strconv.ParseUint(v, 10, 64)")
					g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
					g.linef("%s = %s(n)", vn, g.h("encodeUint64"))
				} else {
					var suffixes []string
					for suf, sp := range unitSpecs {
						if sp.kind == ni.vkind {
							suffixes = append(suffixes, suf)
						}
					}
					// Sort longest suffix first so "ms" matches before "s".
					for i := 0; i < len(suffixes); i++ {
						for j := i + 1; j < len(suffixes); j++ {
							if len(suffixes[j]) > len(suffixes[i]) || (len(suffixes[j]) == len(suffixes[i]) && suffixes[j] < suffixes[i]) {
								suffixes[i], suffixes[j] = suffixes[j], suffixes[i]
							}
						}
					}
					g.linef("raw, mult := v, uint64(1)")
					g.linef("switch {")
					needMul := false
					for _, suf := range suffixes {
						sp := unitSpecs[suf]
						if sp.mult > 1 {
							needMul = true
							g.needMathBits = true
						}
						g.linef("case strings.HasSuffix(v, %q): raw = v[:len(v)-%d]; mult = %d", suf, len(suf), sp.mult)
					}
					g.linef("}")
					g.linef("if len(raw) == 0 || (len(raw) > 1 && raw[0] == '0') { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: invalid %s %%q\", v))) }", ni.name, ni.vkind)
					g.linef("base, err := strconv.ParseUint(raw, 10, 64)")
					g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
					if needMul {
						g.linef("var n uint64")
						g.linef("if mult == 1 { n = base } else { hi, lo := bits.Mul64(base, mult); if hi != 0 { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: integer overflow %%q\", v))) }; n = lo }")
						g.linef("%s = %s(n)", vn, g.h("encodeUint64"))
					} else {
						g.linef("_ = mult")
						g.linef("%s = %s(base)", vn, g.h("encodeUint64"))
					}
				}
			case inputString:
				g.needEncText = true
				g.linef("toks, err := %s(v)", g.h("encodeText"))
				g.linef("if err != nil { os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"input %s: %%w\", err))) }", ni.name)
				g.linef("%s = toks", vn)
			}
		}
		g.linef("default:")
		g.linef("os.Exit(stage.ExitCode(os.Stderr, fmt.Errorf(\"unknown input %%q\", k)))")
		g.linef("}")
		g.linef("}")
		for _, ni := range c.namedInputs {
			g.linef("_ = %s", varVars[ni.name])
		}
		g.linef("err := stage.Execute(rest, os.Stdout, os.Stderr, %q, nil, func(s *stage.Session) error {", digest)
	} else {
		g.linef("stage.Main(%q, %s, func(s *stage.Session) error {", digest, goDefaults)
	}

	var emitOne func(i *instruction)
	emitOne = func(i *instruction) {
		switch i.op {
		case "rest":
		case "memory":
			g.linef("if err := s.Gorilla(%q, %d, %d); err != nil { return err }", i.name, i.count, i.page)
		case "repeat":
			scopeStack = append(scopeStack, maps.Clone(varVars))
			g.linef("for range %d {", i.count)
		case "break":
			g.linef("break")
		case "recent":
			scopeStack = append(scopeStack, maps.Clone(varVars))
			g.linef("for step := range %d {", i.count)
			g.linef("lesson, ok, err := s.Recent(%d, step)", i.count)
			g.linef("if err != nil { return err }")
			g.linef("if !ok { break }")
			lv, rv := g.fresh("l_"+i.left), g.fresh("l_"+i.right)
			varVars[i.left], varVars[i.right] = lv, rv
			g.linef("%s, %s := lesson.Observation.Tokens, lesson.Decision.Tokens", lv, rv)
			g.linef("_, _ = %s, %s", lv, rv)
		case "remember":
			g.linef("if err := s.Remember(%d, %s, %s, %s); err != nil { return err }", i.num, lookup(i.left), lookup(i.right), i.threshold)
		case "if":
			if i.threshold != "" {
				scopeStack = append(scopeStack, maps.Clone(varVars))
				g.linef("if ok, err := s.Recalls(%d, %s, %s, %s); err != nil { return err } else if ok {", i.num, lookup(i.left), lookup(i.right), i.threshold)
				return
			}
			var okVar string
			if i.cond != nil {
				okVar = g.emitCond(i.cond, lookup)
			} else {
				okVar = g.fresh("ok")
				e := fmt.Sprintf("stage.Equal(%s, %s)", lookup(i.left), lookup(i.right))
				if i.test == "!=" {
					e = "!" + e
				}
				g.linef("%s := %s", okVar, e)
			}
			scopeStack = append(scopeStack, maps.Clone(varVars))
			g.linef("if %s {", okVar)
		case "expect":
			g.emitExpect(i.line, i.cond, i.left, i.test, i.right, i.reason, i.expectText, lookup)
		case "fail":
			g.emitFail(i.expr, lookup)
		case "bind":
			ev := g.emitExpr(i.expr, lookup)
			vn := g.fresh("l_" + i.name)
			varVars[i.name] = vn
			g.linef("%s := %s", vn, ev)
			g.linef("_ = %s", vn)
		case "match_bind":
			colVars := g.emitMatchCols(i.matchCols, lookup)
			done := g.fresh("md")
			res := g.fresh("l_" + i.name)
			g.linef("%s := false", done)
			g.linef("var %s []uint16", res)
			for _, row := range i.matchRows {
				g.linef("if !%s {", done)
				okVar, allWild := g.emitRowGuard(colVars, row.cells, lookup)
				if !allWild {
					g.linef("if %s {", okVar)
				}
				g.linef("%s = true", done)
				if row.failExpr != nil {
					g.emitFail(row.failExpr, lookup)
				} else {
					ev := g.emitExpr(row.valExpr, lookup)
					g.linef("%s = %s", res, ev)
				}
				if !allWild {
					g.linef("}")
				}
				g.linef("}")
			}
			g.linef("_ = %s", done)
			g.linef("_ = %s", res)
			varVars[i.name] = res
		case "match_stmt":
			colVars := g.emitMatchCols(i.matchCols, lookup)
			done := g.fresh("md")
			g.linef("%s := false", done)
			for _, row := range i.matchRows {
				g.linef("if !%s {", done)
				okVar, allWild := g.emitRowGuard(colVars, row.cells, lookup)
				if !allWild {
					g.linef("if %s {", okVar)
				}
				g.linef("%s = true", done)
				saved := maps.Clone(varVars)
				emitOne(row.stmt)
				varVars = saved
				if !allWild {
					g.linef("}")
				}
				g.linef("}")
			}
			g.linef("_ = %s", done)
		case "else":
			varVars = maps.Clone(scopeStack[len(scopeStack)-1])
			g.linef("} else {")
		case "end":
			varVars = scopeStack[len(scopeStack)-1]
			scopeStack = scopeStack[:len(scopeStack)-1]
			g.linef("}")
		case "serve":
			g.linef("if err := s.Serve(%d, %q, %s); err != nil { return err }", i.num, i.name, lookup(i.copyName))
		case "send":
			prefix := fmt.Sprintf("%d, %q, %q, %q", i.num, i.name, i.who, i.kind)
			gp := "[]uint16{" + numbers(i.tokens) + "}"
			if i.copyName != "" {
				gp = lookup(i.copyName)
			}
			gr := `""`
			if i.reply != "" {
				gr = "v_" + i.reply + ".ID"
			}
			gc := fmt.Sprintf("s.Send(%s, %s, %s)", prefix, gp, gr)
			if i.used {
				g.linef("v_%s, err := %s", i.name, gc)
				g.linef("if err != nil { return err }")
				varVars[i.name] = "v_" + i.name + ".Tokens"
			} else {
				g.linef("if _, err := %s; err != nil { return err }", gc)
			}
		}
	}

	releases := lastUses(c.ir)
	for index, i := range c.ir {
		emitOne(i)
		for _, name := range releases[index] {
			g.linef("stage.Release(&v_%s)", name)
		}
	}
	if len(c.namedInputs) > 0 {
		g.linef("return nil")
		g.linef("})")
		g.linef("if code := stage.ExitCode(os.Stderr, err); code != 0 { os.Exit(code) }")
		g.linef("}")
	} else {
		g.linef("return nil")
		g.linef("})")
		g.linef("}")
	}

	var helpers bytes.Buffer
	g.writeHelpers(&helpers)

	var out bytes.Buffer
	out.WriteString("// Code generated by faric from Fari source 2. DO NOT EDIT.\npackage main\n\n")
	imps := g.imports("github.com/WillBeebe/comlink/experiments/fari/wire/stage")
	out.WriteString("import (\n")
	for _, imp := range imps {
		fmt.Fprintf(&out, "\t%q\n", imp)
	}
	out.WriteString(")\n\n")
	out.Write(g.Bytes())
	out.Write(helpers.Bytes())

	formatted, err := format.Source(out.Bytes())
	if err != nil {
		return nil, fmt.Errorf("internal: format generated Go: %w", err)
	}
	rust := []byte("// Code generated by faric from Fari source 2. DO NOT EDIT.\ncompile_error!(\"fari 2 Tier 1 Rust codegen is not yet implemented\");\n")
	return &Sources{Go: formatted, Rust: rust}, nil
}

type routeField struct {
	path, varName, field string
}

var reservedResultFields = map[string]bool{
	"Last": true, "Routes": true, "Ruling": true,
	"Value": true, "Reason": true, "Recourse": true,
}

func collectRoutesFari2(ir []*instruction, routes map[string]string, paths *[]string) {
	for _, i := range ir {
		if i.op == "serve" && routes[i.name] == "" {
			routes[i.name] = fmt.Sprintf("route%d", len(*paths))
			*paths = append(*paths, i.name)
		}
		if i.op == "match_stmt" {
			for _, row := range i.matchRows {
				if row.stmt != nil && row.stmt.op == "serve" && routes[row.stmt.name] == "" {
					routes[row.stmt.name] = fmt.Sprintf("route%d", len(*paths))
					*paths = append(*paths, row.stmt.name)
				}
			}
		}
	}
}

func compileGoLibraryFari2(src []byte, c *compiler, opt GoLibraryOptions) ([]byte, error) {
	routes := make(map[string]string)
	var paths []string
	collectRoutesFari2(c.ir, routes, &paths)
	if opt.Route != "" && routes[opt.Route] == "" {
		return nil, fmt.Errorf("no serve instruction for route %q", opt.Route)
	}
	var fields []routeField
	seenFields := make(map[string]string)
	fieldByPath := make(map[string]string)
	for _, path := range paths {
		m := singleSegRoute.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		field := snakeToPascal(m[1])
		if reservedResultFields[field] {
			return nil, fmt.Errorf("route %q collides with reserved result field %q", path, field)
		}
		if prev, ok := seenFields[field]; ok {
			return nil, fmt.Errorf("route %q collides with %q on result field %q", path, prev, field)
		}
		seenFields[field] = path
		fieldByPath[path] = field
		fields = append(fields, routeField{path: path, varName: routes[path], field: field})
	}
	direct := opt.Route != "" && returnsRoute(c.ir, opt.Route)

	resultType := "string"
	zero := `""`
	if opt.Route == "" {
		resultType = opt.Function + "Result"
		zero = resultType + "{}"
	}
	g := newTier1Go("fari_"+opt.Function+"_", zero, c.sets, c.setOrder)

	if len(c.namedInputs) > 0 {
		g.linef("type %sInput struct {", opt.Function)
		for _, ni := range c.namedInputs {
			switch ni.form {
			case inputGlyph:
				g.linef("\t%s []uint16", ni.field)
			case inputNum:
				g.linef("\t%s uint64", ni.field)
			case inputString:
				g.linef("\t%s string", ni.field)
			}
		}
		g.linef("}\n")
		g.linef("func Default%sInput() %sInput {", opt.Function, opt.Function)
		g.linef("\treturn %sInput{", opt.Function)
		for _, ni := range c.namedInputs {
			switch ni.form {
			case inputGlyph:
				g.linef("\t\t%s: []uint16{%s},", ni.field, numbers(ni.tokens))
			case inputNum:
				g.linef("\t\t%s: %d,", ni.field, ni.numDefault)
			case inputString:
				g.linef("\t\t%s: %s,", ni.field, strconv.Quote(ni.strDefault))
			}
		}
		g.linef("\t}")
		g.linef("}\n")
	}

	if opt.Route == "" {
		g.linef("type %s struct {", resultType)
		for _, rf := range fields {
			g.linef("\t%s string", rf.field)
		}
		g.linef("\tLast []uint16")
		g.linef("\tRoutes map[string]string")
		g.linef("\tRuling string")
		g.linef("\tValue string")
		g.linef("\tReason string")
		g.linef("\tRecourse []string")
		g.linef("}\n")
	}

	varVars := map[string]string{}
	if len(c.namedInputs) > 0 {
		g.linef("// %s evaluates a Fari 2 program locally.", opt.Function)
		g.linef("func %s(in %sInput) (%s, error) {", opt.Function, opt.Function, resultType)
		for _, ni := range c.namedInputs {
			vn := g.fresh("in_" + ni.name)
			varVars[ni.name] = vn
			switch ni.form {
			case inputGlyph:
				g.linef("%s := in.%s", vn, ni.field)
				g.linef("if %s == nil { %s = []uint16{%s} }", vn, vn, numbers(ni.tokens))
				g.linef("if len(%s) > %d { %s }", vn, limits.V1.InputSymbols, g.fail(fmt.Sprintf("input %s exceeds %d symbols", ni.name, limits.V1.InputSymbols)))
				sv := g.fresh("sym")
				g.linef("for _, %s := range %s { if %s > 15 { %s } }", sv, vn, sv, g.fail(fmt.Sprintf("input %s symbol outside 00-15", ni.name)))
			case inputNum:
				g.needEncUint = true
				g.linef("%s := %s(in.%s)", vn, g.h("encodeUint64"), ni.field)
			case inputString:
				g.needEncText = true
				g.needErrors = true
				ev := g.fresh("ie")
				g.linef("%s, %s := %s(in.%s)", vn, ev, g.h("encodeText"), ni.field)
				g.linef("if %s != nil { %s }", ev, g.retErr("errors.New("+strconv.Quote("input "+ni.name+": ")+"+"+ev+".Error())"))
			}
			g.linef("_ = %s", vn)
		}
	} else {
		varVars["input"] = "input"
		g.linef("// %s evaluates a Fari 2 program locally. A nil input uses the source default.", opt.Function)
		g.linef("func %s(input []uint16) (%s, error) {", opt.Function, resultType)
		if c.defaults == nil {
			g.linef("if input != nil { %s }", g.fail("program does not declare input"))
		} else {
			g.linef("if input == nil { input = []uint16{%s} }", numbers(c.defaults))
			g.linef("if len(input) == 0 || len(input) > %d { %s }", limits.V1.InputSymbols, g.fail(fmt.Sprintf("expected 1 to %d input symbols", limits.V1.InputSymbols)))
			g.linef("for _, symbol := range input { if symbol > 15 { %s } }", g.fail("input symbol outside 00-15"))
		}
	}

	if !direct {
		for _, path := range paths {
			g.linef("var %s string", routes[path])
		}
	}
	if opt.Route == "" {
		g.linef("var last []uint16")
	}

	var scopeStack []map[string]string
	streams := make(map[string][]string)
	lookup := func(name string) string { return varVars[name] }

	var emitOne func(i *instruction) error
	emitOne = func(i *instruction) error {
		switch i.op {
		case "rest":
			return nil
		case "send":
			var exprStr string
			if i.copyName != "" {
				exprStr = lookup(i.copyName)
			} else if len(i.tokens) == 0 {
				exprStr = "[]uint16{}"
			} else {
				exprStr = "[]uint16{" + numbers(i.tokens) + "}"
			}
			wv := g.fresh("w_" + i.name)
			g.linef("%s := %s", wv, exprStr)
			g.linef("_ = %s", wv)
			if i.copyName != "" && (i.kind == "say" || i.kind == "teach" || i.kind == "part" || i.kind == "clarify") {
				g.linef("if len(%s) == 0 { %s }", wv, g.fail(fmt.Sprintf("line %d: %s: empty utterance", i.num, i.name)))
			}
			switch i.kind {
			case "part":
				streams[i.who] = append(streams[i.who], wv)
				return nil
			case "cancel":
				delete(streams, i.who)
				return nil
			case "end":
				parts := append(streams[i.who], wv)
				delete(streams, i.who)
				g.needSlices = true
				av := g.fresh("asm_" + i.name)
				g.linef("%s := slices.Concat(%s)", av, strings.Join(parts, ", "))
				g.linef("_ = %s", av)
				wv = av
			}
			varVars[i.name] = wv
			if opt.Route == "" {
				g.linef("last = %s", wv)
			}
		case "if":
			if i.threshold != "" {
				return i.err("Go libraries cannot read persistent memory")
			}
			var okVar string
			if i.cond != nil {
				okVar = g.emitCond(i.cond, lookup)
			} else {
				okVar = g.fresh("ok")
				g.needSlices = true
				cmp := fmt.Sprintf("slices.Equal(%s, %s)", lookup(i.left), lookup(i.right))
				if i.test == "!=" {
					cmp = "!" + cmp
				}
				g.linef("%s := %s", okVar, cmp)
			}
			scopeStack = append(scopeStack, maps.Clone(varVars))
			g.linef("if %s {", okVar)
		case "expect":
			g.emitExpect(i.line, i.cond, i.left, i.test, i.right, i.reason, i.expectText, lookup)
		case "fail":
			g.emitFail(i.expr, lookup)
		case "bind":
			ev := g.emitExpr(i.expr, lookup)
			vn := g.fresh("l_" + i.name)
			varVars[i.name] = vn
			g.linef("%s := %s", vn, ev)
			g.linef("_ = %s", vn)
		case "match_bind":
			colVars := g.emitMatchCols(i.matchCols, lookup)
			done := g.fresh("md")
			res := g.fresh("l_" + i.name)
			g.linef("%s := false", done)
			g.linef("var %s []uint16", res)
			for _, row := range i.matchRows {
				g.linef("if !%s {", done)
				okVar, allWild := g.emitRowGuard(colVars, row.cells, lookup)
				if !allWild {
					g.linef("if %s {", okVar)
				}
				g.linef("%s = true", done)
				if row.failExpr != nil {
					g.emitFail(row.failExpr, lookup)
				} else {
					ev := g.emitExpr(row.valExpr, lookup)
					g.linef("%s = %s", res, ev)
				}
				if !allWild {
					g.linef("}")
				}
				g.linef("}")
			}
			g.linef("_ = %s", done)
			g.linef("_ = %s", res)
			varVars[i.name] = res
		case "match_stmt":
			colVars := g.emitMatchCols(i.matchCols, lookup)
			done := g.fresh("md")
			g.linef("%s := false", done)
			for _, row := range i.matchRows {
				g.linef("if !%s {", done)
				okVar, allWild := g.emitRowGuard(colVars, row.cells, lookup)
				if !allWild {
					g.linef("if %s {", okVar)
				}
				g.linef("%s = true", done)
				saved := maps.Clone(varVars)
				if err := emitOne(row.stmt); err != nil {
					return err
				}
				varVars = saved
				if !allWild {
					g.linef("}")
				}
				g.linef("}")
			}
			g.linef("_ = %s", done)
		case "repeat":
			scopeStack = append(scopeStack, maps.Clone(varVars))
			g.linef("for range %d {", i.count)
		case "break":
			g.linef("break")
		case "else":
			varVars = maps.Clone(scopeStack[len(scopeStack)-1])
			g.linef("} else {")
		case "end":
			varVars = scopeStack[len(scopeStack)-1]
			scopeStack = scopeStack[:len(scopeStack)-1]
			g.linef("}")
		case "serve":
			rvar := routes[i.name]
			if !direct {
				g.linef("if %s != \"\" { %s }", rvar, g.fail(fmt.Sprintf("line %d: duplicate route %s", i.num, i.name)))
			}
			g.needDecText = true
			wv := lookup(i.copyName)
			g.linef("if len(%s) == 0 { %s }", wv, g.fail(fmt.Sprintf("line %d: serve requires nonempty payload at %s", i.num, i.name)))
			tv, ev := g.fresh("rt"), g.fresh("re")
			g.linef("%s, %s := %s(%s)", tv, ev, g.h("decodeText"), wv)
			g.linef("if %s != nil { %s }", ev, g.fail(fmt.Sprintf("line %d: expected printable ASCII at %s", i.num, i.name)))
			if direct {
				g.linef("return %s, nil", tv)
			} else {
				g.linef("%s = %s", rvar, tv)
			}
		default:
			return i.err("Go libraries require stateless streams, unsupported operation %q", i.op)
		}
		return nil
	}

	for _, i := range c.ir {
		if err := emitOne(i); err != nil {
			return nil, err
		}
	}

	if opt.Route == "" {
		g.needSlices = true
		g.linef("result := %s{Last: slices.Clone(last), Routes: make(map[string]string)}", resultType)
		for _, path := range paths {
			rvar := routes[path]
			if field, ok := fieldByPath[path]; ok {
				g.linef("if %s != \"\" { result.Routes[%q] = %s; result.%s = %s }", rvar, path, rvar, field, rvar)
			} else {
				g.linef("if %s != \"\" { result.Routes[%q] = %s }", rvar, path, rvar)
			}
		}
		g.linef("return result, nil")
	} else if !direct {
		rvar := routes[opt.Route]
		g.linef("if %s == \"\" { %s }", rvar, g.fail("missing route "+opt.Route))
		g.linef("return %s, nil", rvar)
	}
	g.linef("}")

	var helpers bytes.Buffer
	g.writeHelpers(&helpers)

	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated by faric from Fari source 2. DO NOT EDIT.\n// Source SHA256: %x\n\npackage %s\n\n", sha256.Sum256(src), opt.Package)
	imps := g.imports()
	if len(imps) == 1 {
		fmt.Fprintf(&out, "import %q\n\n", imps[0])
	} else if len(imps) > 1 {
		out.WriteString("import (\n")
		for _, imp := range imps {
			fmt.Fprintf(&out, "\t%q\n", imp)
		}
		out.WriteString(")\n\n")
	}
	out.Write(g.Bytes())
	out.Write(helpers.Bytes())
	return format.Source(out.Bytes())
}
