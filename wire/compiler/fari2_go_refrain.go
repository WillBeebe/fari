// Fari 2 Go refrain monomorphization, return-rep inference, and specialized function emission.

package compiler

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

func extractRefrains(ir []*instruction) []*refrainDecl {
	var out []*refrainDecl
	for _, ins := range ir {
		if ins.op == "refrain" && len(ins.matchRows) > 0 && ins.matchRows[0].refrain != nil {
			out = append(out, ins.matchRows[0].refrain)
		}
	}
	return out
}

// ---------- Typed Refrain Monomorphization ----------

func repTagChar(r goRep) byte {
	switch r {
	case repUint64:
		return 'u'
	case repString:
		return 's'
	case repBool:
		return 'b'
	default:
		return 'w'
	}
}

func refSpecKeyName(name string, argReps []goRep) string {
	var b strings.Builder
	b.Grow(len(name) + 1 + len(argReps))
	b.WriteString(name)
	b.WriteByte(':')
	for _, r := range argReps {
		b.WriteByte(repTagChar(r))
	}
	return b.String()
}

func refSpecKey(d *refrainDecl, argReps []goRep) string {
	return refSpecKeyName(d.name, argReps)
}

func refSpecFnName(prefix string, d *refrainDecl, argReps []goRep) string {
	if len(argReps) == 0 {
		return prefix + "ref_" + d.name
	}
	var b strings.Builder
	b.Grow(len(prefix) + 4 + len(d.name) + 1 + len(argReps))
	b.WriteString(prefix)
	b.WriteString("ref_")
	b.WriteString(d.name)
	b.WriteByte('_')
	for _, r := range argReps {
		b.WriteByte(repTagChar(r))
	}
	return b.String()
}

type refCollector struct {
	g          *tier1Go
	inExec     bool
	refMap     map[string]*refSpec
	refList    []*refSpec
	inferStack []*refSpec
	inferSet   map[string]bool
	hasRetMap  map[string]bool
	hitCycle   map[string]bool
}

func newRefCollector(g *tier1Go, inExec bool) *refCollector {
	return &refCollector{
		g:         g,
		inExec:    inExec,
		refMap:    map[string]*refSpec{},
		inferSet:  map[string]bool{},
		hasRetMap: map[string]bool{},
		hitCycle:  map[string]bool{},
	}
}

func (rc *refCollector) ensureSpec(d *refrainDecl, argReps []goRep) *refSpec {
	key := refSpecKey(d, argReps)
	if sp, ok := rc.refMap[key]; ok {
		return sp
	}
	compStart := len(rc.refList)
	isRoot := len(rc.inferStack) == 0
	sp := &refSpec{
		decl:    d,
		argReps: slices.Clone(argReps),
		key:     key,
		fnName:  refSpecFnName(rc.g.prefix, d, argReps),
		retRep:  repSlice,
	}
	rc.refMap[key] = sp
	rc.inferStack = append(rc.inferStack, sp)
	rc.inferSet[key] = true
	retRep, hasConcrete := rc.inferSpecReturn(sp)
	sp.retRep = retRep
	rc.hasRetMap[key] = hasConcrete
	delete(rc.inferSet, key)
	rc.inferStack = rc.inferStack[:len(rc.inferStack)-1]
	rc.refList = append(rc.refList, sp)
	if isRoot {
		rc.refineComponent(rc.refList[compStart:])
	}
	return sp
}

func (rc *refCollector) refineComponent(comp []*refSpec) {
	if len(comp) == 0 {
		return
	}
	needRefine := len(comp) > 1 || rc.hitCycle[comp[0].key] || comp[0].decl.recursive
	if !needRefine {
		if !rc.hasRetMap[comp[0].key] {
			comp[0].retRep = repSlice
		}
		return
	}
	maxIters := len(comp)*2 + 2
	for range maxIters {
		changed := false
		for _, cand := range comp {
			nextRep, hasRet := rc.inferSpecPass(cand, false)
			if !hasRet {
				continue
			}
			if !rc.hasRetMap[cand.key] {
				cand.retRep = nextRep
				rc.hasRetMap[cand.key] = true
				changed = true
			} else if cand.retRep != repSlice && nextRep != cand.retRep {
				cand.retRep = repSlice
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, cand := range comp {
		if !rc.hasRetMap[cand.key] {
			cand.retRep = repSlice
		}
	}
}

func (rc *refCollector) inferSpecPass(sp *refSpec, selfUnknown bool) (goRep, bool) {
	env := make(map[string]goRep, len(sp.decl.params))
	consts := map[string]*expr{}
	for i, pn := range sp.decl.params {
		if i < len(sp.argReps) {
			env[pn] = sp.argReps[i]
		}
	}
	hasRet := false
	var unified goRep
	recordRet := func(r goRep, unknownSelf bool) {
		if unknownSelf {
			return
		}
		if !hasRet {
			unified = r
			hasRet = true
		} else if unified != r {
			unified = repSlice
		}
	}
	rc.walkSpecSeq(sp, sp.decl.body, env, consts, selfUnknown, recordRet)
	if sp.decl.recourse != nil {
		recEnv := maps.Clone(env)
		recConsts := maps.Clone(consts)
		if sp.decl.recourse.errVar != "" {
			recEnv[sp.decl.recourse.errVar] = repString
			delete(recConsts, sp.decl.recourse.errVar)
		}
		rc.walkSpecSeq(sp, sp.decl.recourse.body, recEnv, recConsts, selfUnknown, recordRet)
	}
	if !hasRet {
		return repSlice, false
	}
	return unified, true
}

func (rc *refCollector) inferSpecReturn(sp *refSpec) (goRep, bool) {
	return rc.inferSpecPass(sp, true)
}

func (rc *refCollector) inferExpr(sp *refSpec, e *expr, env map[string]goRep, consts map[string]*expr, selfUnknown bool) (goRep, bool) {
	if e == nil {
		return repSlice, false
	}
	fe := rc.g.foldExpr(e, consts)
	switch fe.kind {
	case exprLit:
		if fe.isNum {
			return repUint64, false
		}
		if fe.isStr {
			return repString, false
		}
		if fe.isBool {
			return repBool, false
		}
		return repSlice, false
	case exprIdent:
		if r, ok := env[fe.name]; ok {
			return r, false
		}
		return repSlice, false
	case exprBin:
		_, _ = rc.inferExpr(sp, fe.left, env, consts, selfUnknown)
		_, _ = rc.inferExpr(sp, fe.right, env, consts, selfUnknown)
		return repUint64, false
	case exprMinMax:
		for _, a := range fe.args {
			_, _ = rc.inferExpr(sp, a, env, consts, selfUnknown)
		}
		return repUint64, false
	case exprFirstOf, exprAfter, exprLower, exprTrim:
		_, _ = rc.inferExpr(sp, fe.left, env, consts, selfUnknown)
		return repString, false
	case exprCountOf, exprCountTally:
		_, _ = rc.inferExpr(sp, fe.left, env, consts, selfUnknown)
		return repUint64, false
	case exprPrefer:
		if fe.preferCond != nil {
			rc.walkCond(sp, fe.preferCond, env, consts, selfUnknown)
		}
		var rep goRep
		set := false
		unk := false
		for _, a := range fe.args {
			r, u := rc.inferExpr(sp, a, env, consts, selfUnknown)
			if u {
				unk = true
				continue
			}
			if !set {
				rep = r
				set = true
			} else if rep != r {
				rep = repSlice
			}
		}
		if !set {
			return repSlice, unk
		}
		return rep, unk
	case exprBestOf:
		for _, s := range fe.scores {
			_, _ = rc.inferExpr(sp, s, env, consts, selfUnknown)
		}
		var rep goRep
		set := false
		unk := false
		for _, a := range fe.args {
			r, u := rc.inferExpr(sp, a, env, consts, selfUnknown)
			if u {
				unk = true
				continue
			}
			if !set {
				rep = r
				set = true
			} else if rep != r {
				rep = repSlice
			}
		}
		if !set {
			return repSlice, unk
		}
		return rep, unk
	case exprCall:
		argReps := make([]goRep, len(fe.args))
		for i, a := range fe.args {
			r, _ := rc.inferExpr(sp, a, env, consts, selfUnknown)
			argReps[i] = r
		}
		target := fe.callTarget
		if target == nil && fe.isSelfCall && sp != nil {
			target = sp.decl
		}
		if target != nil {
			key := refSpecKey(target, argReps)
			if sp != nil && key == sp.key {
				if selfUnknown {
					return repSlice, true
				}
				return sp.retRep, false
			}
			if rc.inferSet[key] {
				if sp != nil {
					rc.hitCycle[sp.key] = true
				}
				rc.hitCycle[key] = true
				if selfUnknown {
					return repSlice, true
				}
				return rc.refMap[key].retRep, false
			}
			spec := rc.ensureSpec(target, argReps)
			if selfUnknown && !rc.hasRetMap[key] {
				return repSlice, true
			}
			return spec.retRep, false
		}
		return repSlice, false
	}
	return repSlice, false
}

func (rc *refCollector) walkCond(sp *refSpec, cd *cond, env map[string]goRep, consts map[string]*expr, selfUnknown bool) {
	if cd == nil {
		return
	}
	switch cd.kind {
	case condEmpty, condSet:
		_, _ = rc.inferExpr(sp, cd.left, env, consts, selfUnknown)
	case condCmp:
		_, _ = rc.inferExpr(sp, cd.left, env, consts, selfUnknown)
		_, _ = rc.inferExpr(sp, cd.right, env, consts, selfUnknown)
	case condBetween:
		_, _ = rc.inferExpr(sp, cd.left, env, consts, selfUnknown)
		_, _ = rc.inferExpr(sp, cd.lo, env, consts, selfUnknown)
		_, _ = rc.inferExpr(sp, cd.hi, env, consts, selfUnknown)
	case condVote:
		_, _ = rc.inferExpr(sp, cd.left, env, consts, selfUnknown)
		_, _ = rc.inferExpr(sp, cd.right, env, consts, selfUnknown)
	case condNot:
		rc.walkCond(sp, cd.a, env, consts, selfUnknown)
	case condAnd, condOr:
		rc.walkCond(sp, cd.a, env, consts, selfUnknown)
		rc.walkCond(sp, cd.b, env, consts, selfUnknown)
	}
}

func (rc *refCollector) walkSpecSeq(sp *refSpec, ir []*instruction, env map[string]goRep, consts map[string]*expr, selfUnknown bool, onRet func(goRep, bool)) {
	var envStack []map[string]goRep
	var constStack []map[string]*expr
	for _, ins := range ir {
		switch ins.op {
		case "if":
			if ins.cond != nil {
				rc.walkCond(sp, ins.cond, env, consts, selfUnknown)
			}
			envStack = append(envStack, maps.Clone(env))
			constStack = append(constStack, maps.Clone(consts))
		case "repeat", "recent":
			envStack = append(envStack, maps.Clone(env))
			constStack = append(constStack, maps.Clone(consts))
			if ins.op == "recent" {
				env[ins.left] = repSlice
				env[ins.right] = repSlice
				delete(consts, ins.left)
				delete(consts, ins.right)
			}
		case "else":
			env = maps.Clone(envStack[len(envStack)-1])
			consts = maps.Clone(constStack[len(constStack)-1])
		case "end":
			env = envStack[len(envStack)-1]
			consts = constStack[len(constStack)-1]
			envStack = envStack[:len(envStack)-1]
			constStack = constStack[:len(constStack)-1]
		case "bind":
			r, _ := rc.inferExpr(sp, ins.expr, env, consts, selfUnknown)
			if ins.reason != nil {
				r2, _ := rc.inferExpr(sp, ins.reason, env, consts, selfUnknown)
				if r != r2 {
					r = repSlice
				}
			}
			env[ins.name] = r
			fe := rc.g.foldExpr(ins.expr, consts)
			if ins.reason == nil && fe.kind == exprLit {
				consts[ins.name] = fe
			} else {
				delete(consts, ins.name)
			}
		case "return":
			r, unk := rc.inferExpr(sp, ins.expr, env, consts, selfUnknown)
			if onRet != nil {
				onRet(r, unk)
			}
		case "expect", "fail", "ruling":
			if ins.cond != nil {
				rc.walkCond(sp, ins.cond, env, consts, selfUnknown)
			}
			_, _ = rc.inferExpr(sp, ins.expr, env, consts, selfUnknown)
			_, _ = rc.inferExpr(sp, ins.reason, env, consts, selfUnknown)
		case "recourse_ladder":
			if ins.cond != nil {
				rc.walkCond(sp, ins.cond, env, consts, selfUnknown)
			}
			for _, mc := range ins.matchCols {
				_, _ = rc.inferExpr(sp, mc, env, consts, selfUnknown)
			}
		case "serve":
			if ins.cond != nil {
				rc.walkCond(sp, ins.cond, env, consts, selfUnknown)
			}
		case "send":
			if ins.used && ins.kind != "part" && ins.kind != "cancel" {
				if !rc.inExec && ins.copyName != "" && ins.kind != "end" {
					if r, ok := env[ins.copyName]; ok {
						env[ins.name] = r
					} else {
						env[ins.name] = repSlice
					}
				} else {
					env[ins.name] = repSlice
				}
				delete(consts, ins.name)
			}
		case "match_bind":
			for _, c := range ins.matchCols {
				_, _ = rc.inferExpr(sp, c, env, consts, selfUnknown)
			}
			rows, rec := splitMatchRecourse(ins.matchRows)
			var bRep goRep
			set := false
			for _, row := range rows {
				for _, cell := range row.cells {
					_, _ = rc.inferExpr(sp, cell.right, env, consts, selfUnknown)
					_, _ = rc.inferExpr(sp, cell.lo, env, consts, selfUnknown)
					_, _ = rc.inferExpr(sp, cell.hi, env, consts, selfUnknown)
				}
				if row.failExpr != nil {
					_, _ = rc.inferExpr(sp, row.failExpr, env, consts, selfUnknown)
					continue
				}
				r, _ := rc.inferExpr(sp, row.valExpr, env, consts, selfUnknown)
				if !set {
					bRep = r
					set = true
				} else if bRep != r {
					bRep = repSlice
				}
			}
			if rec != nil {
				recEnv := maps.Clone(env)
				recConsts := maps.Clone(consts)
				if rec.errVar != "" {
					recEnv[rec.errVar] = repString
					delete(recConsts, rec.errVar)
				}
				if rec.failExpr != nil {
					_, _ = rc.inferExpr(sp, rec.failExpr, recEnv, recConsts, selfUnknown)
				} else {
					r, _ := rc.inferExpr(sp, rec.valExpr, recEnv, recConsts, selfUnknown)
					if !set {
						bRep = r
						set = true
					} else if bRep != r {
						bRep = repSlice
					}
				}
			}
			if !set {
				bRep = repSlice
			}
			env[ins.name] = bRep
			delete(consts, ins.name)
		case "match_stmt":
			for _, c := range ins.matchCols {
				_, _ = rc.inferExpr(sp, c, env, consts, selfUnknown)
			}
			for _, row := range ins.matchRows {
				for _, cell := range row.cells {
					_, _ = rc.inferExpr(sp, cell.right, env, consts, selfUnknown)
					_, _ = rc.inferExpr(sp, cell.lo, env, consts, selfUnknown)
					_, _ = rc.inferExpr(sp, cell.hi, env, consts, selfUnknown)
				}
				rEnv := maps.Clone(env)
				rConsts := maps.Clone(consts)
				if !row.isRecourse && row.stmt != nil {
					rc.walkSpecSeq(sp, []*instruction{row.stmt}, rEnv, rConsts, selfUnknown, onRet)
				} else if row.isRecourse {
					if row.errVar != "" {
						rEnv[row.errVar] = repString
						delete(rConsts, row.errVar)
					}
					rc.walkSpecSeq(sp, row.body, rEnv, rConsts, selfUnknown, onRet)
				}
			}
		case "recourse_tail":
			rc.walkSpecSeq(sp, ins.matchRows[0].body, maps.Clone(env), maps.Clone(consts), selfUnknown, onRet)
			rEnv := maps.Clone(env)
			rConsts := maps.Clone(consts)
			if ins.matchRows[1].errVar != "" {
				rEnv[ins.matchRows[1].errVar] = repString
				delete(rConsts, ins.matchRows[1].errVar)
			}
			rc.walkSpecSeq(sp, ins.matchRows[1].body, rEnv, rConsts, selfUnknown, onRet)
		case "encore":
			rows, rec := splitMatchRecourse(ins.matchRows)
			rc.walkSpecSeq(sp, rows[0].body, maps.Clone(env), maps.Clone(consts), selfUnknown, onRet)
			if rec != nil {
				rEnv := maps.Clone(env)
				rConsts := maps.Clone(consts)
				if rec.errVar != "" {
					rEnv[rec.errVar] = repString
					delete(rConsts, rec.errVar)
				}
				rc.walkSpecSeq(sp, rec.body, rEnv, rConsts, selfUnknown, onRet)
			}
		}
	}
}

func collectSpecsForUnit(rc *refCollector, namedInputs []namedInput, ir []*instruction) {
	env := make(map[string]goRep, len(namedInputs)+1)
	if len(namedInputs) > 0 {
		for _, ni := range namedInputs {
			env[ni.name] = inputFormRep(ni.form)
		}
	} else {
		env["input"] = repSlice
	}
	rc.walkSpecSeq(nil, ir, env, map[string]*expr{}, false, nil)
}

// ---------- Refrain Emission ----------

func emitRefrains(sharedG *tier1Go, out *bytes.Buffer, specs []*refSpec) error {
	if len(specs) == 0 {
		return nil
	}
	sharedSets := make(map[string]bool, len(sharedG.sets))
	for k := range sharedG.sets {
		sharedSets[k] = true
	}
	refMap := make(map[string]*refSpec, len(specs))
	for _, sp := range specs {
		refMap[sp.key] = sp
	}
	for _, sp := range specs {
		d := sp.decl
		rg := newTier1Go(sharedG.prefix, zeroLiteral(sp.retRep), sharedG.sets, nil)
		rg.tracePkg = sharedG.tracePkg
		rg.version = sharedG.version
		rg.shareHoist(sharedG)
		rg.inRefrain = true
		rg.refMap = refMap
		rg.tmp = sharedG.tmp
		params := make([]string, 0, len(d.params)+1)
		if d.recursive {
			params = append(params, "depth int")
		}
		varVars := make(map[string]string, len(d.params))
		for idx, pn := range d.params {
			gv := "p_" + pn
			rep := repSlice
			if idx < len(sp.argReps) {
				rep = sp.argReps[idx]
			}
			rg.varReps[gv] = rep
			params = append(params, gv+" "+goTypeStr(rep))
			varVars[pn] = gv
		}
		out.WriteByte('\n')
		rg.open("func ", sp.fnName, "(", strings.Join(params, ", "), ") (", goTypeStr(sp.retRep), ", error)")
		rg.traceStep(d.line.num)
		if d.recursive {
			rg.needErrors = true
			rg.open("if depth > ", strconv.Itoa(d.depth))
			rg.ln("return ", zeroLiteral(sp.retRep), ", errors.New(", strconv.Quote(fmt.Sprintf("refrain %s exceeded depth %d", d.name, d.depth)), ")")
			rg.close()
		}
		sc := &stmtCtx{
			g:         rg,
			varVars:   varVars,
			constVals: map[string]*expr{},
		}
		sc.emitExtra = func(ins *instruction, ir []*instruction, idx int) (bool, error) {
			if ins.op == "return" {
				fe := rg.foldExpr(ins.expr, sc.constVals)
				rg.emitReturn(rg.emitValAs(fe, sp.retRep, sc.lookup))
				return true, nil
			}
			if ins.op != "rest" && ins.op != "refrain" && ins.op != "if" && ins.op != "expect" && ins.op != "fail" &&
				ins.op != "bind" && ins.op != "match_bind" && ins.op != "match_stmt" && ins.op != "encore" &&
				ins.op != "repeat" && ins.op != "break" && ins.op != "else" && ins.op != "end" {
				return false, ins.err("unsupported operation %q inside refrain %q", ins.op, d.name)
			}
			return false, nil
		}
		noRetErr := fmt.Sprintf("refrain %s did not return", d.name)
		if d.recourse != nil {
			entryVars := maps.Clone(sc.varVars)
			entryConst := maps.Clone(sc.constVals)
			cm, ok, _, used, err := rg.emitCatchGoto(func() error {
				return sc.emitSeq(d.body)
			})
			if err != nil {
				return err
			}
			if used {
				rg.needErrors = true
				rg.open("if !", ok)
				rg.ln("return ", zeroLiteral(sp.retRep), ", errors.New(", strconv.Quote(noRetErr), ")")
				rg.close()
				sc.varVars = maps.Clone(entryVars)
				clear(sc.constVals)
				maps.Copy(sc.constVals, entryConst)
				rg.emitBindErrVar(d.recourse.errVar, cm, sc.varVars)
				if d.recourse.errVar != "" {
					delete(sc.constVals, d.recourse.errVar)
				}
				if err := sc.emitSeq(d.recourse.body); err != nil {
					return err
				}
				if !goTerminatesConst(d.recourse.body, false, rg, sc.constVals) {
					rg.needErrors = true
					rg.ln("return ", zeroLiteral(sp.retRep), ", errors.New(", strconv.Quote(noRetErr), ")")
				}
			} else if !goTerminatesConst(d.body, false, rg, sc.constVals) {
				rg.needErrors = true
				rg.ln("return ", zeroLiteral(sp.retRep), ", errors.New(", strconv.Quote(noRetErr), ")")
			}
		} else {
			if err := sc.emitSeq(d.body); err != nil {
				return err
			}
			if !goTerminatesConst(d.body, false, rg, sc.constVals) {
				rg.needErrors = true
				rg.ln("return ", zeroLiteral(sp.retRep), ", errors.New(", strconv.Quote(noRetErr), ")")
			}
		}
		rg.close()
		out.Write(rg.Bytes())
		sharedG.tmp = rg.tmp
		sharedG.mergeFrom(rg, sharedSets)
	}
	return nil
}
