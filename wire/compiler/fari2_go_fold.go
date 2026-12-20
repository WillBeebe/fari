// Fari 2 compile-time constant folding, purity analysis, and reference runtime evaluators.

package compiler

import (
	"math/bits"
	"slices"
	"strings"
)

func encodeUint64Tokens(n uint64) []uint16 {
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
	out := make([]uint16, 16-i)
	copy(out, buf[i:])
	return out
}

func encodeASCIITokens(s string) []uint16 {
	if len(s) == 0 {
		return nil
	}
	out := make([]uint16, 2*len(s))
	for i := 0; i < len(s); i++ {
		ch := uint16(s[i])
		out[2*i] = ch >> 4
		out[2*i+1] = ch & 15
	}
	return out
}

func decodePrintableASCIITokens(tokens []uint16) (string, bool) {
	if len(tokens)%2 != 0 {
		return "", false
	}
	b := make([]byte, len(tokens)/2)
	for i := range b {
		hi, lo := tokens[2*i], tokens[2*i+1]
		if hi > 15 || lo > 15 {
			return "", false
		}
		ch := hi<<4 | lo
		if ch < 32 || ch > 126 {
			return "", false
		}
		b[i] = byte(ch)
	}
	return string(b), true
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

func litStrExpr(s string) *expr {
	return &expr{kind: exprLit, vkind: kindText, isStr: true, strVal: s}
}

func litBoolExpr(b bool) *expr {
	return &expr{kind: exprLit, vkind: kindBool, isBool: true, boolVal: b}
}

func runtimeFirstOfStr(s string) string {
	i, n := 0, len(s)
	for i < n && s[i] == ' ' {
		i++
	}
	if i == n {
		return ""
	}
	j := i + 1
	for j < n && s[j] != ' ' {
		j++
	}
	return s[i:j]
}

func runtimeAfterStr(s string) string {
	i, n := 0, len(s)
	for i < n && s[i] == ' ' {
		i++
	}
	for i < n && s[i] != ' ' {
		i++
	}
	for i < n && s[i] == ' ' {
		i++
	}
	if i == n {
		return ""
	}
	rest := s[i:]
	prevSpace := false
	clean := true
	for k := 0; k < len(rest); k++ {
		if rest[k] == ' ' {
			if prevSpace || k == len(rest)-1 {
				clean = false
				break
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
	}
	if clean {
		return rest
	}
	var b strings.Builder
	b.Grow(len(rest))
	for k := 0; k < len(rest); {
		for k < len(rest) && rest[k] == ' ' {
			k++
		}
		if k == len(rest) {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		start := k
		for k < len(rest) && rest[k] != ' ' {
			k++
		}
		b.WriteString(rest[start:k])
	}
	return b.String()
}

func runtimeCountOfStr(s string) uint64 {
	var count uint64
	i, n := 0, len(s)
	for i < n {
		for i < n && s[i] == ' ' {
			i++
		}
		if i == n {
			break
		}
		count++
		for i < n && s[i] != ' ' {
			i++
		}
	}
	return count
}

func runtimeLowerStr(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	b := []byte(s)
	for i := 0; i < len(b); i++ {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

func runtimeTrimStr(s string) string {
	i, j := 0, len(s)
	for i < j && s[i] == ' ' {
		i++
	}
	for j > i && s[j-1] == ' ' {
		j--
	}
	return s[i:j]
}

func cmpNibbleUint64Val(a, b uint64) int {
	if a == b {
		return 0
	}
	if a == 0 {
		return -1
	}
	if b == 0 {
		return 1
	}
	la := bits.LeadingZeros64(a) &^ 3
	lb := bits.LeadingZeros64(b) &^ 3
	ta, tb := a<<la, b<<lb
	if ta < tb {
		return -1
	}
	if ta > tb {
		return 1
	}
	if la > lb {
		return -1
	}
	return 1
}

func evalSetStr(op, s string, members []string) bool {
	switch op {
	case "in":
		return slices.Contains(members, s)
	case "any_in":
		i, n := 0, len(s)
		for i < n {
			for i < n && s[i] == ' ' {
				i++
			}
			if i == n {
				break
			}
			j := i + 1
			for j < n && s[j] != ' ' {
				j++
			}
			if slices.Contains(members, s[i:j]) {
				return true
			}
			i = j + 1
		}
		return false
	case "all_in":
		found := false
		i, n := 0, len(s)
		for i < n {
			for i < n && s[i] == ' ' {
				i++
			}
			if i == n {
				break
			}
			found = true
			j := i + 1
			for j < n && s[j] != ' ' {
				j++
			}
			if !slices.Contains(members, s[i:j]) {
				return false
			}
			i = j + 1
		}
		return found
	case "none_in":
		return !evalSetStr("any_in", s, members)
	case "starts":
		for _, m := range members {
			if strings.HasPrefix(s, m) {
				return true
			}
		}
		return false
	case "ends":
		for _, m := range members {
			if strings.HasSuffix(s, m) {
				return true
			}
		}
		return false
	case "contains":
		for _, m := range members {
			if strings.Contains(s, m) {
				return true
			}
		}
		return false
	}
	return false
}

func isLitEmpty(e *expr) (known bool, empty bool) {
	if e == nil || e.kind != exprLit {
		return false, false
	}
	if e.isNum || e.isBool {
		return true, false
	}
	if e.isStr {
		return true, e.strVal == ""
	}
	return true, len(e.tokens) == 0
}

func (g *tier1Go) isPureExpr(e *expr, lookup func(string) string, constVals map[string]*expr) bool {
	if e == nil {
		return true
	}
	switch e.kind {
	case exprLit:
		return true
	case exprIdent:
		return true
	case exprMinMax:
		for _, a := range e.args {
			if !g.isSafeUint64Expr(a, lookup, constVals) || !g.isPureExpr(a, lookup, constVals) {
				return false
			}
		}
		return true
	case exprFirstOf, exprAfter, exprCountOf, exprLower, exprTrim:
		return g.inferExprRep(e.left, lookup, constVals) == repString && g.isPureExpr(e.left, lookup, constVals)
	case exprPrefer:
		if e.preferCond != nil && !g.isPureCond(e.preferCond, lookup, constVals) {
			return false
		}
		for _, a := range e.args {
			if !g.isPureExpr(a, lookup, constVals) {
				return false
			}
		}
		return true
	}
	return false
}

func (g *tier1Go) isPureCond(cd *cond, lookup func(string) string, constVals map[string]*expr) bool {
	if cd == nil {
		return true
	}
	switch cd.kind {
	case condEmpty:
		return g.isPureExpr(cd.left, lookup, constVals)
	case condCmp:
		if !g.isPureExpr(cd.left, lookup, constVals) || !g.isPureExpr(cd.right, lookup, constVals) {
			return false
		}
		if cd.op == "==" || cd.op == "!=" {
			return true
		}
		return g.inferExprRep(cd.left, lookup, constVals) == repUint64 && g.inferExprRep(cd.right, lookup, constVals) == repUint64
	case condSet:
		return g.inferExprRep(cd.left, lookup, constVals) == repString && g.isPureExpr(cd.left, lookup, constVals)
	case condNot:
		return g.isPureCond(cd.a, lookup, constVals)
	case condAnd, condOr:
		return g.isPureCond(cd.a, lookup, constVals) && g.isPureCond(cd.b, lookup, constVals)
	}
	return false
}

func (g *tier1Go) isSafeUint64Expr(e *expr, lookup func(string) string, constVals map[string]*expr) bool {
	if e == nil {
		return false
	}
	if lookup != nil || e.kind != exprIdent {
		return g.inferExprRep(e, lookup, constVals) == repUint64
	}
	if !e.vkind.isNumeric() {
		return false
	}
	if rep, ok := g.varReps["p_"+e.name]; ok && rep == repSlice {
		return false
	}
	prefix := "l_" + e.name + "_"
	for k, rep := range g.varReps {
		if strings.HasPrefix(k, prefix) && rep == repSlice {
			return false
		}
	}
	return true
}

func withExprKind(e *expr, vk valKind) *expr {
	if e.vkind == vk {
		return e
	}
	ne := *e
	ne.vkind = vk
	return &ne
}

func (g *tier1Go) foldExpr(e *expr, constVals map[string]*expr) *expr {
	return g.foldExprWithLookup(e, constVals, nil)
}

func (g *tier1Go) foldExprWithLookup(e *expr, constVals map[string]*expr, lookup func(string) string) *expr {
	if e == nil {
		return e
	}
	switch e.kind {
	case exprLit:
		return e
	case exprIdent:
		if cv := constVals[e.name]; cv != nil {
			return cv
		}
		return e
	case exprBin:
		l := g.foldExprWithLookup(e.left, constVals, lookup)
		r := g.foldExprWithLookup(e.right, constVals, lookup)
		if l.kind == exprLit && l.isNum && r.kind == exprLit && r.isNum {
			a, b := l.numVal, r.numVal
			switch e.op {
			case "plus":
				if res, cry := bits.Add64(a, b, 0); cry == 0 {
					return litNumExpr(e.vkind, res)
				}
			case "minus":
				if res, brw := bits.Sub64(a, b, 0); brw == 0 {
					return litNumExpr(e.vkind, res)
				}
			case "times":
				if hi, res := bits.Mul64(a, b); hi == 0 {
					return litNumExpr(e.vkind, res)
				}
			case "divided by":
				if b != 0 {
					return litNumExpr(e.vkind, a/b)
				}
			case "percent of":
				hi, lo := bits.Mul64(a, b)
				if hi < 100 {
					res, _ := bits.Div64(hi, lo, 100)
					return litNumExpr(e.vkind, res)
				}
			}
		}
		switch e.op {
		case "plus":
			if r.kind == exprLit && r.isNum && r.numVal == 0 && g.isSafeUint64Expr(l, lookup, constVals) {
				return withExprKind(l, e.vkind)
			}
			if l.kind == exprLit && l.isNum && l.numVal == 0 && g.isSafeUint64Expr(r, lookup, constVals) {
				return withExprKind(r, e.vkind)
			}
		case "minus":
			if r.kind == exprLit && r.isNum && r.numVal == 0 && g.isSafeUint64Expr(l, lookup, constVals) {
				return withExprKind(l, e.vkind)
			}
		case "times":
			if r.kind == exprLit && r.isNum && g.isSafeUint64Expr(l, lookup, constVals) {
				if r.numVal == 1 {
					return withExprKind(l, e.vkind)
				}
				if r.numVal == 0 && g.isPureExpr(l, lookup, constVals) {
					return litNumExpr(e.vkind, 0)
				}
			}
			if l.kind == exprLit && l.isNum && g.isSafeUint64Expr(r, lookup, constVals) {
				if l.numVal == 1 {
					return withExprKind(r, e.vkind)
				}
				if l.numVal == 0 && g.isPureExpr(r, lookup, constVals) {
					return litNumExpr(e.vkind, 0)
				}
			}
		case "divided by":
			if r.kind == exprLit && r.isNum && r.numVal == 1 && g.isSafeUint64Expr(l, lookup, constVals) {
				return withExprKind(l, e.vkind)
			}
		case "percent of":
			if r.kind == exprLit && r.isNum && g.isSafeUint64Expr(l, lookup, constVals) && g.isPureExpr(l, lookup, constVals) && r.numVal == 0 {
				return litNumExpr(e.vkind, 0)
			}
			if l.kind == exprLit && l.isNum && g.isSafeUint64Expr(r, lookup, constVals) {
				if l.numVal == 100 {
					return withExprKind(r, e.vkind)
				}
				if l.numVal == 0 && g.isPureExpr(r, lookup, constVals) {
					return litNumExpr(e.vkind, 0)
				}
			}
		}
		if l != e.left || r != e.right {
			ne := *e
			ne.left, ne.right = l, r
			return &ne
		}
		return e
	case exprMinMax:
		args := make([]*expr, len(e.args))
		allNum := true
		changed := false
		for i, a := range e.args {
			fa := g.foldExprWithLookup(a, constVals, lookup)
			args[i] = fa
			if fa != a {
				changed = true
			}
			if fa.kind != exprLit || !fa.isNum {
				allNum = false
			}
		}
		if allNum && len(args) > 0 {
			best := args[0].numVal
			for _, a := range args[1:] {
				if (e.op == "min" && a.numVal < best) || (e.op == "max" && a.numVal > best) {
					best = a.numVal
				}
			}
			return litNumExpr(e.vkind, best)
		}
		if changed {
			ne := *e
			ne.args = args
			return &ne
		}
		return e
	case exprFirstOf, exprAfter, exprCountOf, exprLower, exprTrim:
		l := g.foldExprWithLookup(e.left, constVals, lookup)
		if l.kind == exprLit && l.isStr {
			switch e.kind {
			case exprFirstOf:
				return litStrExpr(runtimeFirstOfStr(l.strVal))
			case exprAfter:
				return litStrExpr(runtimeAfterStr(l.strVal))
			case exprCountOf:
				return litNumExpr(kindPlain, runtimeCountOfStr(l.strVal))
			case exprLower:
				return litStrExpr(runtimeLowerStr(l.strVal))
			case exprTrim:
				return litStrExpr(runtimeTrimStr(l.strVal))
			}
		}
		if l != e.left {
			ne := *e
			ne.left = l
			return &ne
		}
		return e
	case exprPrefer:
		if e.preferCond != nil {
			fc, known, val := g.foldCondInternal(e.preferCond, constVals, lookup, true)
			a0 := g.foldExprWithLookup(e.args[0], constVals, lookup)
			a1 := g.foldExprWithLookup(e.args[1], constVals, lookup)
			if known {
				takeFirst := val != e.preferUnless
				if !takeFirst {
					return a1
				}
				if k, empty := isLitEmpty(a0); k {
					if empty {
						return a1
					}
					return a0
				}
				return &expr{kind: exprPrefer, vkind: e.vkind, args: []*expr{a0, a1}}
			}
			if fc != e.preferCond || a0 != e.args[0] || a1 != e.args[1] {
				ne := *e
				ne.preferCond = fc
				ne.args = []*expr{a0, a1}
				return &ne
			}
			return e
		}
		kept := make([]*expr, 0, len(e.args))
		changed := false
		for _, a := range e.args {
			fa := g.foldExprWithLookup(a, constVals, lookup)
			if fa != a {
				changed = true
			}
			if k, empty := isLitEmpty(fa); k {
				if empty {
					changed = true
					continue
				}
				kept = append(kept, fa)
				if len(kept) < len(e.args) {
					changed = true
				}
				break
			}
			kept = append(kept, fa)
		}
		if len(kept) == 0 {
			if e.vkind == kindText {
				return litStrExpr("")
			}
			return &expr{kind: exprLit, vkind: e.vkind}
		}
		if len(kept) == 1 {
			return kept[0]
		}
		if changed || len(kept) != len(e.args) {
			ne := *e
			ne.args = kept
			return &ne
		}
		return e
	case exprBestOf:
		args := make([]*expr, len(e.args))
		scores := make([]*expr, len(e.scores))
		allLitCand, allLitScore := true, true
		changed := false
		for i := range e.args {
			args[i] = g.foldExprWithLookup(e.args[i], constVals, lookup)
			scores[i] = g.foldExprWithLookup(e.scores[i], constVals, lookup)
			if args[i] != e.args[i] || scores[i] != e.scores[i] {
				changed = true
			}
			if args[i].kind != exprLit {
				allLitCand = false
			}
			if scores[i].kind != exprLit || !scores[i].isNum {
				allLitScore = false
			}
		}
		if allLitCand && allLitScore && len(args) > 0 {
			bestC, bestS := args[0], scores[0].numVal
			tied := false
			canLexFold := e.tiebreak != "lexical" || ((bestC.isStr || bestC.isNum || bestC.isBool) && bestC.vkind != kindUntagged)
			for k := 1; k < len(args) && canLexFold; k++ {
				sk := scores[k].numVal
				ck := args[k]
				better := (e.op == "lowest" && sk < bestS) || (e.op != "lowest" && sk > bestS)
				if better {
					bestC, bestS = ck, sk
					tied = false
				} else if sk == bestS {
					switch e.tiebreak {
					case "last":
						bestC = ck
					case "fail":
						tied = true
					case "lexical":
						if ck.isStr && bestC.isStr {
							if ck.strVal < bestC.strVal {
								bestC = ck
							}
						} else if ck.isNum && bestC.isNum {
							if cmpNibbleUint64Val(ck.numVal, bestC.numVal) < 0 {
								bestC = ck
							}
						} else if ck.isBool && bestC.isBool {
							if !ck.boolVal && bestC.boolVal {
								bestC = ck
							}
						} else {
							canLexFold = false
						}
					}
				}
			}
			if canLexFold && !tied {
				return bestC
			}
		}
		if changed {
			ne := *e
			ne.args = args
			ne.scores = scores
			return &ne
		}
		return e
	case exprCall:
		args := make([]*expr, len(e.args))
		changed := false
		for i, a := range e.args {
			args[i] = g.foldExprWithLookup(a, constVals, lookup)
			if args[i] != a {
				changed = true
			}
		}
		if changed {
			ne := *e
			ne.args = args
			return &ne
		}
		return e
	}
	return e
}

func evalLitCmp(op string, l, r *expr) (known bool, val bool) {
	if l.kind != exprLit || r.kind != exprLit {
		return false, false
	}
	if l.isNum && r.isNum {
		switch op {
		case "==":
			return true, l.numVal == r.numVal
		case "!=":
			return true, l.numVal != r.numVal
		case "<":
			return true, l.numVal < r.numVal
		case "<=":
			return true, l.numVal <= r.numVal
		case ">":
			return true, l.numVal > r.numVal
		case ">=":
			return true, l.numVal >= r.numVal
		}
		return false, false
	}
	if op == "==" || op == "!=" {
		if l.isBool && r.isBool {
			return true, (l.boolVal == r.boolVal) == (op == "==")
		}
		if l.isStr && r.isStr {
			return true, (l.strVal == r.strVal) == (op == "==")
		}
		lt, rt := litExprTokens(l), litExprTokens(r)
		return true, slices.Equal(lt, rt) == (op == "==")
	}
	return false, false
}

func litCondExpr(val bool) *cond {
	if val {
		return &cond{kind: condCmp, op: "==", left: litNumExpr(kindPlain, 1), right: litNumExpr(kindPlain, 1)}
	}
	return &cond{kind: condCmp, op: "==", left: litNumExpr(kindPlain, 1), right: litNumExpr(kindPlain, 0)}
}

func (g *tier1Go) foldCond(cd *cond, constVals map[string]*expr, lookup func(string) string) (*cond, bool, bool) {
	return g.foldCondInternal(cd, constVals, lookup, g.tracePkg == "")
}

func (g *tier1Go) foldCondInternal(cd *cond, constVals map[string]*expr, lookup func(string) string, allowKnown bool) (*cond, bool, bool) {
	if cd == nil {
		return cd, false, false
	}
	retConst := func(orig *cond, val bool) (*cond, bool, bool) {
		if allowKnown {
			return orig, true, val
		}
		return litCondExpr(val), false, false
	}
	switch cd.kind {
	case condEmpty:
		fl := g.foldExprWithLookup(cd.left, constVals, lookup)
		if k, emp := isLitEmpty(fl); k {
			return retConst(cd, emp)
		}
		rep := g.inferExprRep(fl, lookup, constVals)
		if (rep == repUint64 || rep == repBool) && g.isPureExpr(fl, lookup, constVals) {
			return retConst(cd, false)
		}
		if fl != cd.left {
			nc := *cd
			nc.left = fl
			return &nc, false, false
		}
		return cd, false, false
	case condCmp:
		fl := g.foldExprWithLookup(cd.left, constVals, lookup)
		fr := g.foldExprWithLookup(cd.right, constVals, lookup)
		if k, v := evalLitCmp(cd.op, fl, fr); k {
			return retConst(cd, v)
		}
		lRep := g.inferExprRep(fl, lookup, constVals)
		rRep := g.inferExprRep(fr, lookup, constVals)
		if lRep == repUint64 && fr.kind == exprLit && fr.isNum && g.isPureExpr(fl, lookup, constVals) {
			if fr.numVal == 0 {
				if cd.op == ">=" {
					return retConst(cd, true)
				}
				if cd.op == "<" {
					return retConst(cd, false)
				}
			}
			if fr.numVal == ^uint64(0) {
				if cd.op == "<=" {
					return retConst(cd, true)
				}
				if cd.op == ">" {
					return retConst(cd, false)
				}
			}
		}
		if rRep == repUint64 && fl.kind == exprLit && fl.isNum && g.isPureExpr(fr, lookup, constVals) {
			if fl.numVal == 0 {
				if cd.op == "<=" {
					return retConst(cd, true)
				}
				if cd.op == ">" {
					return retConst(cd, false)
				}
			}
			if fl.numVal == ^uint64(0) {
				if cd.op == ">=" {
					return retConst(cd, true)
				}
				if cd.op == "<" {
					return retConst(cd, false)
				}
			}
		}
		if fl != cd.left || fr != cd.right {
			nc := *cd
			nc.left, nc.right = fl, fr
			return &nc, false, false
		}
		return cd, false, false
	case condBetween:
		fl := g.foldExprWithLookup(cd.left, constVals, lookup)
		flo := g.foldExprWithLookup(cd.lo, constVals, lookup)
		fhi := g.foldExprWithLookup(cd.hi, constVals, lookup)
		if fl.kind == exprLit && fl.isNum && flo.kind == exprLit && flo.isNum && fhi.kind == exprLit && fhi.isNum && flo.numVal <= fhi.numVal {
			return retConst(cd, fl.numVal >= flo.numVal && fl.numVal <= fhi.numVal)
		}
		if fl != cd.left || flo != cd.lo || fhi != cd.hi {
			nc := *cd
			nc.left, nc.lo, nc.hi = fl, flo, fhi
			return &nc, false, false
		}
		return cd, false, false
	case condSet:
		fl := g.foldExprWithLookup(cd.left, constVals, lookup)
		if fl.kind == exprLit && fl.isStr {
			return retConst(cd, evalSetStr(cd.op, fl.strVal, g.sets[cd.setName].members))
		}
		if fl != cd.left {
			nc := *cd
			nc.left = fl
			return &nc, false, false
		}
		return cd, false, false
	case condNot:
		fa, k, v := g.foldCondInternal(cd.a, constVals, lookup, true)
		if k {
			return retConst(cd, !v)
		}
		if fa != cd.a {
			nc := *cd
			nc.a = fa
			return &nc, false, false
		}
		return cd, false, false
	case condAnd:
		fa, ka, va := g.foldCondInternal(cd.a, constVals, lookup, true)
		if ka {
			if !va {
				return retConst(cd, false)
			}
			return g.foldCondInternal(cd.b, constVals, lookup, allowKnown)
		}
		fb, kb, vb := g.foldCondInternal(cd.b, constVals, lookup, true)
		if kb {
			if vb {
				return fa, false, false
			}
			if g.isPureCond(fa, lookup, constVals) {
				return retConst(cd, false)
			}
		}
		if fa != cd.a || fb != cd.b {
			nc := *cd
			nc.a, nc.b = fa, fb
			return &nc, false, false
		}
		return cd, false, false
	case condOr:
		fa, ka, va := g.foldCondInternal(cd.a, constVals, lookup, true)
		if ka {
			if va {
				return retConst(cd, true)
			}
			return g.foldCondInternal(cd.b, constVals, lookup, allowKnown)
		}
		fb, kb, vb := g.foldCondInternal(cd.b, constVals, lookup, true)
		if kb {
			if !vb {
				return fa, false, false
			}
			if g.isPureCond(fa, lookup, constVals) {
				return retConst(cd, true)
			}
		}
		if fa != cd.a || fb != cd.b {
			nc := *cd
			nc.a, nc.b = fa, fb
			return &nc, false, false
		}
		return cd, false, false
	}
	return cd, false, false
}

func (g *tier1Go) inferExprRep(e *expr, lookup func(string) string, constVals map[string]*expr) goRep {
	if e == nil {
		return repSlice
	}
	switch e.kind {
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
	case exprBin, exprMinMax, exprCountOf, exprCountTally:
		return repUint64
	case exprFirstOf, exprAfter, exprLower, exprTrim:
		return repString
	case exprPrefer:
		if len(e.args) == 0 {
			return repSlice
		}
		first := g.inferExprRep(e.args[0], lookup, constVals)
		if first == repSlice {
			return repSlice
		}
		for _, a := range e.args[1:] {
			if g.inferExprRep(a, lookup, constVals) != first {
				return repSlice
			}
		}
		return first
	case exprBestOf:
		if len(e.args) == 0 {
			return repSlice
		}
		first := g.inferExprRep(e.args[0], lookup, constVals)
		if first == repSlice {
			return repSlice
		}
		for _, a := range e.args[1:] {
			if g.inferExprRep(a, lookup, constVals) != first {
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
			key := refSpecKeyName(e.name, argReps)
			if sp := g.refMap[key]; sp != nil {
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
	lastStart := -1
	for k := 0; k < len(ir); k++ {
		lastStart = k
		if ir[k].op == "if" || ir[k].op == "repeat" || ir[k].op == "recent" {
			_, k = findBlockBounds(ir, k)
		}
	}
	if lastStart < 0 {
		return false
	}
	ins := ir[lastStart]
	switch ins.op {
	case "return":
		return true
	case "fail":
		if ins.cond == nil {
			return true
		}
		if g != nil {
			if _, k, v := g.foldCond(ins.cond, constVals, nil); k && !v {
				return true
			}
		}
		return false
	case "break":
		return inCatch
	case "match_stmt":
		rows, rec := splitMatchRecourse(ins.matchRows)
		if rec != nil {
			return false
		}
		for _, row := range rows {
			if row.stmt == nil || !goTerminatesConst([]*instruction{row.stmt}, inCatch, g, constVals) {
				return false
			}
		}
		return true
	case "recourse_tail":
		return goTerminatesConst(ins.matchRows[0].body, true, g, constVals) &&
			goTerminatesConst(ins.matchRows[1].body, inCatch, g, constVals)
	case "if":
		elseIdx, endIdx := findBlockBounds(ir, lastStart)
		if g != nil && ins.threshold == "" && ins.cond != nil {
			if _, k, v := g.foldCond(ins.cond, constVals, nil); k {
				if v {
					if elseIdx < 0 {
						return goTerminatesConst(ir[lastStart+1:endIdx], inCatch, g, constVals)
					}
					return goTerminatesConst(ir[lastStart+1:elseIdx], inCatch, g, constVals)
				}
				if elseIdx < 0 {
					return false
				}
				return goTerminatesConst(ir[elseIdx+1:endIdx], inCatch, g, constVals)
			}
		}
		if elseIdx < 0 {
			return false
		}
		return goTerminatesConst(ir[lastStart+1:elseIdx], inCatch, g, constVals) &&
			goTerminatesConst(ir[elseIdx+1:endIdx], inCatch, g, constVals)
	}
	return false
}
