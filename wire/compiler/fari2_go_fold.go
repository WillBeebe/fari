// Fari 2 compile-time constant folding, purity analysis, and reference runtime evaluators.

package compiler

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/compiler/internal/foldpolicy"
)

func encodeUint64Tokens(n uint64) []uint16 {
	return foldpolicy.EncodeUint64Tokens(n)
}

func encodeASCIITokens(s string) []uint16 {
	if len(s) == 0 {
		return nil
	}
	b := []byte(s)
	out := make([]uint16, 0, 2*len(b))
	for off := 0; off < len(b); off += 65536 {
		end := min(off+65536, len(b))
		chunk, err := foldpolicy.TryEncodeAsciiTokens(b[off:end], false)
		if err != nil {
			panic(err)
		}
		out = append(out, chunk...)
	}
	return out
}

func decodePrintableASCIITokens(tokens []uint16) (string, bool) {
	if len(tokens)%2 != 0 {
		return "", false
	}
	if len(tokens) == 0 {
		return "", true
	}
	out := make([]byte, 0, len(tokens)/2)
	for off := 0; off < len(tokens); off += 131072 {
		end := min(off+131072, len(tokens))
		res, err := foldpolicy.TryDecodePrintableAsciiTokens(tokens[off:end])
		if err != nil || !res.Ok {
			return "", false
		}
		out = append(out, res.Data...)
	}
	return string(out), true
}

func litExprTokens(e *expr) []uint16 {
	if len(e.tokens) > 0 || (!e.isNum && !e.isStr && !e.isBool) {
		return e.tokens
	}
	if e.isNum {
		return encodeUint64Tokens(e.numVal)
	}
	if e.isBool {
		if e.boolVal {
			return []uint16{1}
		}
		return []uint16{0}
	}
	if e.isStr {
		return encodeASCIITokens(e.strVal)
	}
	return nil
}

func litNumExpr(vkind valKind, n uint64) *expr {
	return &expr{kind: exprLit, vkind: vkind, isNum: true, numVal: n}
}
func litStrExpr(s string) *expr { return &expr{kind: exprLit, vkind: kindText, isStr: true, strVal: s} }
func litBoolExpr(b bool) *expr {
	return &expr{kind: exprLit, vkind: kindBool, isBool: true, boolVal: b}
}

func litCondExpr(val bool) *cond {
	rhs := uint64(0)
	if val {
		rhs = 1
	}
	return &cond{kind: condCmp, op: "==", left: litNumExpr(kindPlain, 1), right: litNumExpr(kindPlain, rhs)}
}

func withExprKind(e *expr, vk valKind) *expr {
	if e.vkind == vk {
		return e
	}
	ne := *e
	ne.vkind = vk
	return &ne
}

func runtimeFirstOfStr(s string) (string, error) {
	sp, err := foldpolicy.TryFirstOfSpan(s)
	return s[sp.Start:sp.Stop], err
}

func runtimeAfterStr(s string) (string, error) {
	b, err := foldpolicy.TryAfterStrBytes(s)
	return string(b), err
}

func runtimeCountOfStr(s string) (uint64, error) { return foldpolicy.TryCountOfStr(s) }

func runtimeLowerStr(s string) (string, error) {
	b, err := foldpolicy.TryLowerStrBytes(s)
	return string(b), err
}

func runtimeTrimStr(s string) (string, error) {
	sp, err := foldpolicy.TryTrimSpan(s)
	return s[sp.Start:sp.Stop], err
}

func cmpNibbleUint64Val(a, b uint64) int { return int(foldpolicy.CmpNibbleUint64(a, b)) }

func evalSetStr(op, s string, members []string) (bool, error) {
	sop, ok := map[string]foldpolicy.SetTestOp{
		"in": foldpolicy.SetTestOp_SetIn(), "any_in": foldpolicy.SetTestOp_SetAnyIn(),
		"all_in": foldpolicy.SetTestOp_SetAllIn(), "none_in": foldpolicy.SetTestOp_SetNoneIn(),
		"starts": foldpolicy.SetTestOp_SetStarts(), "ends": foldpolicy.SetTestOp_SetEnds(),
		"contains": foldpolicy.SetTestOp_SetContains(),
	}[op]
	if !ok {
		return false, fmt.Errorf("unknown set op %q", op)
	}
	if len(members) <= 512 {
		return foldpolicy.TryEvalSetStr(sop, s, members)
	}
	anyChunk := func(qop foldpolicy.SetTestOp, target string) (bool, error) {
		for off := 0; off < len(members); off += 512 {
			hit, err := foldpolicy.TryEvalSetStr(qop, target, members[off:min(off+512, len(members))])
			if err != nil || hit {
				return hit, err
			}
		}
		return false, nil
	}
	switch op {
	case "all_in":
		if !utf8.ValidString(s) {
			return false, fmt.Errorf("invalid utf8 in set test")
		}
		found := false
		for tok := range strings.SplitSeq(s, " ") {
			if tok == "" {
				continue
			}
			found = true
			if hit, err := anyChunk(foldpolicy.SetTestOp_SetIn(), tok); err != nil || !hit {
				return false, err
			}
		}
		return found, nil
	case "none_in":
		hit, err := anyChunk(foldpolicy.SetTestOp_SetAnyIn(), s)
		return !hit, err
	default:
		return anyChunk(sop, s)
	}
}

func cmpOpPolicy(op string) foldpolicy.CmpOpKind {
	if v, ok := map[string]foldpolicy.CmpOpKind{
		"==": foldpolicy.CmpOpKind_CmpEq(), "!=": foldpolicy.CmpOpKind_CmpNe(),
		"<": foldpolicy.CmpOpKind_CmpLt(), "<=": foldpolicy.CmpOpKind_CmpLe(),
		">": foldpolicy.CmpOpKind_CmpGt(), ">=": foldpolicy.CmpOpKind_CmpGe(),
	}[op]; ok {
		return v
	}
	return foldpolicy.CmpOpKind_CmpEq()
}

func binArithPolicy(op string) foldpolicy.BinArithOp {
	if v, ok := map[string]foldpolicy.BinArithOp{
		"plus": foldpolicy.BinArithOp_ArithPlus(), "minus": foldpolicy.BinArithOp_ArithMinus(),
		"times": foldpolicy.BinArithOp_ArithTimes(), "divided by": foldpolicy.BinArithOp_ArithDiv(),
		"percent of": foldpolicy.BinArithOp_ArithPercent(),
	}[op]; ok {
		return v
	}
	return foldpolicy.BinArithOp_ArithPlus()
}

func repToPolicy(r goRep) foldpolicy.GoRepKind {
	switch r {
	case repUint64:
		return foldpolicy.GoRepKind_RepUint64()
	case repString:
		return foldpolicy.GoRepKind_RepString()
	case repBool:
		return foldpolicy.GoRepKind_RepBool()
	default:
		return foldpolicy.GoRepKind_RepSlice()
	}
}

func toFlatLit(e *expr) foldpolicy.FlatLit {
	if e == nil || e.kind != exprLit {
		return foldpolicy.FlatLit{}
	}
	var sb []byte
	isStr := e.isStr && len(e.strVal) <= 8192
	if isStr {
		sb = []byte(e.strVal)
	}
	return foldpolicy.FlatLit{
		IsLit: true, IsNum: e.isNum, NumVal: e.numVal, IsStr: isStr, StrBytes: sb,
		IsBool: e.isBool, BoolVal: e.boolVal, Vkind: uint8(e.vkind),
		RawEmpty: !e.isNum && !e.isBool && !e.isStr && len(e.tokens) == 0,
	}
}

func fromFlatLit(fl foldpolicy.FlatLit) *expr {
	if fl.IsNum {
		return litNumExpr(valKind(fl.Vkind), fl.NumVal)
	}
	if fl.IsStr {
		return litStrExpr(string(fl.StrBytes))
	}
	if fl.IsBool {
		return litBoolExpr(fl.BoolVal)
	}
	return &expr{kind: exprLit, vkind: valKind(fl.Vkind)}
}

func defaultFoldItem() foldpolicy.FlatFoldItem {
	return foldpolicy.FlatFoldItem{
		Kind: foldpolicy.FoldItemKind_ItemLit(), ArithOp: foldpolicy.BinArithOp_ArithPlus(),
		CmpOp: foldpolicy.CmpOpKind_CmpEq(), Tiebreak: foldpolicy.TiebreakKind_TieFirst(),
		IdentVarRep: foldpolicy.GoRepKind_RepSlice(), CallDefRep: foldpolicy.GoRepKind_RepSlice(),
		PreferCond: -1, Left: -1, Right: -1, Lo: -1, Hi: -1, A: -1, B: -1,
	}
}

func isLitEmpty(e *expr) (bool, bool) {
	if e == nil || e.kind != exprLit {
		return false, false
	}
	n0 := defaultFoldItem()
	n0.Lit = toFlatLit(e)
	n1 := defaultFoldItem()
	n1.Kind = foldpolicy.FoldItemKind_ItemCondEmpty()
	n1.Left = 0
	outs, err := foldpolicy.TryFoldAll([]foldpolicy.FlatFoldItem{n0, n1})
	if err != nil || len(outs) < 2 {
		return false, false
	}
	return true, outs[1].CondVal
}

func evalLitCmp(op string, l, r *expr) (known bool, val bool) {
	if l == nil || r == nil || l.kind != exprLit || r.kind != exprLit {
		return false, false
	}
	if op != "==" && op != "!=" && !(l.isNum && r.isNum) {
		return false, false
	}
	rawEq := false
	if (op == "==" || op == "!=") && !(l.isNum && r.isNum) && !(l.isBool && r.isBool) && !(l.isStr && r.isStr) {
		rawEq = slices.Equal(litExprTokens(l), litExprTokens(r))
	} else if l.isStr && r.isStr && (len(l.strVal) > 8192 || len(r.strVal) > 8192) {
		return true, (l.strVal == r.strVal) == (op == "==")
	}
	res, err := foldpolicy.TryEvalLitCmp(cmpOpPolicy(op), toFlatLit(l), toFlatLit(r), rawEq)
	if err != nil {
		return false, false
	}
	return res.Known, res.Val
}

type flatFoldEntry struct {
	origExpr *expr
	origCond *cond
	item     foldpolicy.FlatFoldItem
}

type flatFoldBuilder struct {
	g         *tier1Go
	constVals map[string]*expr
	lookup    func(string) string
	entries   []flatFoldEntry
}

func (b *flatFoldBuilder) addEntry(ent flatFoldEntry) int32 {
	idx := int32(len(b.entries))
	b.entries = append(b.entries, ent)
	return idx
}

func (b *flatFoldBuilder) identSafeUint64(e *expr) bool {
	if b.lookup != nil {
		return b.g.varRep(b.lookup(e.name)) == repUint64
	}
	if !e.vkind.isNumeric() {
		return false
	}
	if rep, ok := b.g.varReps["p_"+e.name]; ok && rep == repSlice {
		return false
	}
	prefix := "l_" + e.name + "_"
	for k, rep := range b.g.varReps {
		if strings.HasPrefix(k, prefix) && rep == repSlice {
			return false
		}
	}
	return true
}

func (b *flatFoldBuilder) addExpr(e *expr) int32 {
	if e == nil {
		return -1
	}
	item := defaultFoldItem()
	item.Vkind = uint8(e.vkind)
	switch e.kind {
	case exprLit:
		item.Kind = foldpolicy.FoldItemKind_ItemLit()
		item.Lit = toFlatLit(e)
	case exprIdent:
		item.Kind = foldpolicy.FoldItemKind_ItemIdent()
		if b.constVals != nil {
			if cv := b.constVals[e.name]; cv != nil {
				if cv.kind == exprLit {
					item.IdentHasConst = true
					item.IdentConst = toFlatLit(cv)
				} else {
					r := b.g.inferExprRep(cv, b.lookup, nil)
					item.IdentVarRep = repToPolicy(r)
					item.IdentSafeU64 = r == repUint64
				}
				return b.addEntry(flatFoldEntry{origExpr: e, item: item})
			}
		}
		if b.lookup != nil {
			item.IdentVarRep = repToPolicy(b.g.varRep(b.lookup(e.name)))
		}
		item.IdentSafeU64 = b.identSafeUint64(e)
	case exprBin:
		item.Kind, item.ArithOp, item.Left, item.Right = foldpolicy.FoldItemKind_ItemBin(), binArithPolicy(e.op), b.addExpr(e.left), b.addExpr(e.right)
	case exprMinMax:
		item.Kind, item.IsMax, item.Args = foldpolicy.FoldItemKind_ItemMinMax(), e.op == "max", b.addExprSlice(e.args)
	case exprFirstOf, exprAfter, exprCountOf, exprLower, exprTrim:
		item.Kind = map[exprKind]foldpolicy.FoldItemKind{
			exprFirstOf: foldpolicy.FoldItemKind_ItemFirstOf(), exprAfter: foldpolicy.FoldItemKind_ItemAfter(),
			exprCountOf: foldpolicy.FoldItemKind_ItemCountOf(), exprLower: foldpolicy.FoldItemKind_ItemLower(),
			exprTrim: foldpolicy.FoldItemKind_ItemTrim(),
		}[e.kind]
		item.Left = b.addExpr(e.left)
	case exprCountTally:
		item.Kind = foldpolicy.FoldItemKind_ItemCountTally()
	case exprPrefer:
		item.Kind, item.PreferUnless, item.Args = foldpolicy.FoldItemKind_ItemPrefer(), e.preferUnless, b.addExprSlice(e.args)
		if e.preferCond != nil {
			item.PreferHasCond, item.PreferCond = true, b.addCond(e.preferCond)
		}
	case exprBestOf:
		item.Kind, item.IsLowest, item.Args, item.Scores = foldpolicy.FoldItemKind_ItemBestOf(), e.op == "lowest", b.addExprSlice(e.args), b.addExprSlice(e.scores)
		if tb, ok := map[string]foldpolicy.TiebreakKind{
			"last": foldpolicy.TiebreakKind_TieLast(), "lexical": foldpolicy.TiebreakKind_TieLexical(), "fail": foldpolicy.TiebreakKind_TieFail(),
		}[e.tiebreak]; ok {
			item.Tiebreak = tb
		}
	case exprCall:
		item.Kind = foldpolicy.FoldItemKind_ItemCall()
		item.Args = b.addExprSlice(e.args)
		var matched []*refSpec
		for _, sp := range b.g.refMap {
			if sp.decl != nil && sp.decl.name == e.name && len(sp.argReps) == len(e.args) {
				matched = append(matched, sp)
			}
		}
		slices.SortFunc(matched, func(a, c *refSpec) int { return strings.Compare(a.fnName, c.fnName) })
		argReps := make([]goRep, len(e.args))
		for k, a := range e.args {
			argReps[k] = b.g.inferExprRep(a, b.lookup, b.constVals)
		}
		exact := b.g.refMap[refSpecKeyName(e.name, argReps)]
		pushOv := func(sp *refSpec) {
			reps := make([]foldpolicy.GoRepKind, len(sp.argReps))
			for k, r := range sp.argReps {
				reps[k] = repToPolicy(r)
			}
			item.CallOverloads = append(item.CallOverloads, foldpolicy.CallOverload{Reps: reps, RetRep: repToPolicy(sp.retRep)})
		}
		if exact != nil {
			pushOv(exact)
		}
		for _, sp := range matched {
			if sp == exact || len(item.CallOverloads) == 16 {
				continue
			}
			pushOv(sp)
		}
	}
	return b.addEntry(flatFoldEntry{origExpr: e, item: item})
}

func (b *flatFoldBuilder) addExprSlice(xs []*expr) []int32 {
	out := make([]int32, len(xs))
	for i, x := range xs {
		out[i] = b.addExpr(x)
	}
	return out
}

func (b *flatFoldBuilder) addCond(cd *cond) int32 {
	if cd == nil {
		return -1
	}
	item := defaultFoldItem()
	switch cd.kind {
	case condEmpty:
		item.Kind, item.Left = foldpolicy.FoldItemKind_ItemCondEmpty(), b.addExpr(cd.left)
	case condCmp:
		item.Kind, item.CmpOp, item.Left, item.Right = foldpolicy.FoldItemKind_ItemCondCmp(), cmpOpPolicy(cd.op), b.addExpr(cd.left), b.addExpr(cd.right)
	case condBetween:
		item.Kind, item.Left, item.Lo, item.Hi = foldpolicy.FoldItemKind_ItemCondBetween(), b.addExpr(cd.left), b.addExpr(cd.lo), b.addExpr(cd.hi)
	case condSet:
		item.Kind, item.Left = foldpolicy.FoldItemKind_ItemCondSet(), b.addExpr(cd.left)
	case condVote:
		item.Kind = foldpolicy.FoldItemKind_ItemCondVote()
	case condNot:
		item.Kind, item.A = foldpolicy.FoldItemKind_ItemCondNot(), b.addCond(cd.a)
	case condAnd:
		item.Kind, item.A, item.B = foldpolicy.FoldItemKind_ItemCondAnd(), b.addCond(cd.a), b.addCond(cd.b)
	case condOr:
		item.Kind, item.A, item.B = foldpolicy.FoldItemKind_ItemCondOr(), b.addCond(cd.a), b.addCond(cd.b)
	}
	return b.addEntry(flatFoldEntry{origCond: cd, item: item})
}

func (b *flatFoldBuilder) run() ([]foldpolicy.FlatFoldOut, bool) {
	if len(b.entries) > 512 {
		return nil, false
	}
	items := make([]foldpolicy.FlatFoldItem, len(b.entries))
	for i := range b.entries {
		items[i] = b.entries[i].item
	}
	outs, err := foldpolicy.TryFoldAll(items)
	if err != nil {
		return nil, false
	}
	rerun := false
	for i := range b.entries {
		switch items[i].Kind {
		case foldpolicy.FoldItemKind_ItemCondSet():
			lo := outs[items[i].Left]
			if !items[i].SetKnown && lo.IsLit && lo.Lit.IsStr {
				cd := b.entries[i].origCond
				if sv, err := evalSetStr(cd.op, string(lo.Lit.StrBytes), b.g.sets[cd.setName].members); err == nil {
					items[i].SetKnown = true
					items[i].SetVal = sv
					rerun = true
				}
			}
		case foldpolicy.FoldItemKind_ItemCondCmp():
			lo, ro := outs[items[i].Left], outs[items[i].Right]
			if lo.IsLit && ro.IsLit && !(lo.Lit.IsNum && ro.Lit.IsNum) && !(lo.Lit.IsStr && ro.Lit.IsStr) && !(lo.Lit.IsBool && ro.Lit.IsBool) {
				le, _ := b.reconstructExpr(items[i].Left, outs)
				re, _ := b.reconstructExpr(items[i].Right, outs)
				rawEq := slices.Equal(litExprTokens(le), litExprTokens(re))
				if rawEq != items[i].CmpRawEq {
					items[i].CmpRawEq = rawEq
					rerun = true
				}
			}
		}
	}
	if rerun {
		outs, err = foldpolicy.TryFoldAll(items)
		if err != nil {
			return nil, false
		}
	}
	return outs, true
}

func (b *flatFoldBuilder) reconstructExpr(idx int32, outs []foldpolicy.FlatFoldOut) (*expr, bool) {
	if idx < 0 {
		return nil, false
	}
	e := b.entries[idx].origExpr
	out := outs[idx]
	if out.ReplaceWith >= 0 {
		child, _ := b.reconstructExpr(out.ReplaceWith, outs)
		if out.ReplaceKeepVkind {
			return child, true
		}
		return withExprKind(child, valKind(out.ReplaceVkind)), true
	}
	if e.kind == exprIdent && b.constVals != nil {
		if cv := b.constVals[e.name]; cv != nil {
			return cv, cv != e
		}
	}
	if out.IsLit && e.kind != exprLit {
		return fromFlatLit(out.Lit), true
	}
	if out.PreferDropCond {
		a0, _ := b.reconstructExpr(out.KeptArgs[0], outs)
		a1, _ := b.reconstructExpr(out.KeptArgs[1], outs)
		return &expr{kind: exprPrefer, vkind: e.vkind, args: []*expr{a0, a1}}, true
	}
	item := b.entries[idx].item
	switch e.kind {
	case exprBin:
		if l, lc := b.reconstructExpr(item.Left, outs); lc {
			r, _ := b.reconstructExpr(item.Right, outs)
			ne := *e
			ne.left, ne.right = l, r
			return &ne, true
		} else if r, rc := b.reconstructExpr(item.Right, outs); rc {
			ne := *e
			ne.left, ne.right = l, r
			return &ne, true
		}
	case exprMinMax, exprCall:
		if args, changed := b.reconstructExprSlice(item.Args, e.args, outs); changed {
			ne := *e
			ne.args = args
			return &ne, true
		}
	case exprFirstOf, exprAfter, exprCountOf, exprLower, exprTrim:
		if l, lc := b.reconstructExpr(item.Left, outs); lc {
			ne := *e
			ne.left = l
			return &ne, true
		}
	case exprPrefer:
		if e.preferCond != nil {
			fc, _, _ := b.reconstructCond(item.PreferCond, outs, true)
			a0, _ := b.reconstructExpr(item.Args[0], outs)
			a1, _ := b.reconstructExpr(item.Args[1], outs)
			if fc != e.preferCond || a0 != e.args[0] || a1 != e.args[1] {
				ne := *e
				ne.preferCond, ne.args = fc, []*expr{a0, a1}
				return &ne, true
			}
			return e, false
		}
		if args, changed := b.reconstructExprSlice(out.KeptArgs, e.args, outs); changed {
			ne := *e
			ne.args = args
			return &ne, true
		}
	case exprBestOf:
		args, ac := b.reconstructExprSlice(item.Args, e.args, outs)
		scores, sc := b.reconstructExprSlice(item.Scores, e.scores, outs)
		if ac || sc {
			ne := *e
			ne.args, ne.scores = args, scores
			return &ne, true
		}
	}
	return e, false
}

func (b *flatFoldBuilder) reconstructExprSlice(indices []int32, orig []*expr, outs []foldpolicy.FlatFoldOut) ([]*expr, bool) {
	res := make([]*expr, len(indices))
	changed := len(indices) != len(orig)
	for i, ci := range indices {
		fe, c := b.reconstructExpr(ci, outs)
		res[i] = fe
		if c || (!changed && fe != orig[i]) {
			changed = true
		}
	}
	if !changed {
		return orig, false
	}
	return res, true
}

func (b *flatFoldBuilder) reconstructCond(idx int32, outs []foldpolicy.FlatFoldOut, allowKnown bool) (*cond, bool, bool) {
	if idx < 0 {
		return nil, false, false
	}
	cd := b.entries[idx].origCond
	out := outs[idx]
	item := b.entries[idx].item
	if out.CondKnown {
		if allowKnown {
			return cd, true, out.CondVal
		}
		return litCondExpr(out.CondVal), false, false
	}
	if out.CondSimplifyTo >= 0 {
		if out.CondSimplifyTo == item.B {
			return b.reconstructCond(item.B, outs, allowKnown)
		}
		return b.reconstructCond(out.CondSimplifyTo, outs, true)
	}
	switch cd.kind {
	case condEmpty, condSet:
		fl, c := b.reconstructExpr(item.Left, outs)
		if c {
			nc := *cd
			nc.left = fl
			return &nc, false, false
		}
	case condCmp:
		fl, lc := b.reconstructExpr(item.Left, outs)
		fr, rc := b.reconstructExpr(item.Right, outs)
		if lc || rc {
			nc := *cd
			nc.left, nc.right = fl, fr
			return &nc, false, false
		}
	case condBetween:
		fl, lc := b.reconstructExpr(item.Left, outs)
		flo, loc := b.reconstructExpr(item.Lo, outs)
		fhi, hic := b.reconstructExpr(item.Hi, outs)
		if lc || loc || hic {
			nc := *cd
			nc.left, nc.lo, nc.hi = fl, flo, fhi
			return &nc, false, false
		}
	case condNot:
		fa, _, _ := b.reconstructCond(item.A, outs, true)
		if fa != cd.a {
			nc := *cd
			nc.a = fa
			return &nc, false, false
		}
	case condAnd, condOr:
		fa, _, _ := b.reconstructCond(item.A, outs, true)
		fb, _, _ := b.reconstructCond(item.B, outs, true)
		if fa != cd.a || fb != cd.b {
			nc := *cd
			nc.a, nc.b = fa, fb
			return &nc, false, false
		}
	}
	return cd, false, false
}

func (g *tier1Go) runExprFold(e *expr, lookup func(string) string, constVals map[string]*expr) (foldpolicy.FlatFoldOut, bool) {
	b := flatFoldBuilder{g: g, constVals: constVals, lookup: lookup}
	idx := b.addExpr(e)
	outs, ok := b.run()
	if !ok {
		return foldpolicy.FlatFoldOut{}, false
	}
	return outs[idx], true
}

func (g *tier1Go) isPureExpr(e *expr, lookup func(string) string, constVals map[string]*expr) bool {
	if e == nil {
		return true
	}
	out, ok := g.runExprFold(e, lookup, constVals)
	return ok && out.IsPure
}

func (g *tier1Go) isPureCond(cd *cond, lookup func(string) string, constVals map[string]*expr) bool {
	if cd == nil {
		return true
	}
	b := flatFoldBuilder{g: g, constVals: constVals, lookup: lookup}
	idx := b.addCond(cd)
	outs, ok := b.run()
	return ok && outs[idx].IsPure
}

func (g *tier1Go) isSafeUint64Expr(e *expr, lookup func(string) string, constVals map[string]*expr) bool {
	if e == nil {
		return false
	}
	out, ok := g.runExprFold(e, lookup, constVals)
	return ok && out.IsSafeU64
}

func (g *tier1Go) foldExpr(e *expr, constVals map[string]*expr) *expr {
	return g.foldExprWithLookup(e, constVals, nil)
}

func (g *tier1Go) foldExprWithLookup(e *expr, constVals map[string]*expr, lookup func(string) string) *expr {
	if e == nil {
		return nil
	}
	b := flatFoldBuilder{g: g, constVals: constVals, lookup: lookup}
	idx := b.addExpr(e)
	outs, ok := b.run()
	if !ok {
		return e
	}
	fe, _ := b.reconstructExpr(idx, outs)
	return fe
}

func (g *tier1Go) foldCond(cd *cond, constVals map[string]*expr, lookup func(string) string) (*cond, bool, bool) {
	return g.foldCondInternal(cd, constVals, lookup, g.tracePkg == "")
}

func (g *tier1Go) foldCondInternal(cd *cond, constVals map[string]*expr, lookup func(string) string, allowKnown bool) (*cond, bool, bool) {
	if cd == nil {
		return nil, false, false
	}
	b := flatFoldBuilder{g: g, constVals: constVals, lookup: lookup}
	idx := b.addCond(cd)
	outs, ok := b.run()
	if !ok {
		return cd, false, false
	}
	return b.reconstructCond(idx, outs, allowKnown)
}

func (g *tier1Go) inferExprRep(e *expr, lookup func(string) string, constVals map[string]*expr) goRep {
	if e == nil {
		return repSlice
	}
	switch e.kind {
	case exprBin, exprMinMax, exprCountOf, exprCountTally:
		return repUint64
	case exprFirstOf, exprAfter, exprLower, exprTrim:
		return repString
	case exprLit:
		if e.isNum {
			return repUint64
		}
		if e.isStr {
			return repString
		}
		if e.isBool {
			return repBool
		}
		return repSlice
	case exprIdent:
		if constVals != nil {
			if cv := constVals[e.name]; cv != nil {
				return g.inferExprRep(cv, lookup, nil)
			}
		}
		if lookup != nil {
			return g.varRep(lookup(e.name))
		}
		return repSlice
	case exprPrefer, exprBestOf:
		if len(e.args) == 0 {
			return repSlice
		}
		first := g.inferExprRep(e.args[0], lookup, constVals)
		for _, a := range e.args[1:] {
			if first == repSlice || g.inferExprRep(a, lookup, constVals) != first {
				return repSlice
			}
		}
		return first
	case exprCall:
		if g.refMap != nil {
			argReps := make([]goRep, len(e.args))
			for i, a := range e.args {
				argReps[i] = g.inferExprRep(a, lookup, constVals)
			}
			if sp := g.refMap[refSpecKeyName(e.name, argReps)]; sp != nil {
				return sp.retRep
			}
		}
		return repSlice
	}
	return repSlice
}

func goTerminates(ir []*instruction, inCatch bool) bool {
	return goTerminatesConst(ir, inCatch, nil, nil)
}

func goTerminatesConst(ir []*instruction, inCatch bool, g *tier1Go, constVals map[string]*expr) bool {
	sum, _, err := analyzeRefrainIRWith(ir, 1, 0, g, constVals)
	if err != nil {
		return false
	}
	if inCatch {
		return sum.GoTermInCatch
	}
	return sum.GoTermNoCatch
}
