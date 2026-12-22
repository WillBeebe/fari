package eval

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (ev *evalSession) evalBlock(env *envFrame, e *ir.Expr) (Value, error) {
	blkEnv := newEnvFrame(env)
	last := UnitVal()
	for _, st := range e.Stmts {
		v, err := ev.evalStmt(blkEnv, st)
		if err != nil {
			return Value{}, err
		}
		last = v
	}
	var tail *ir.Expr
	if e.Body != nil {
		tail = e.Body
	} else if e.Value != nil {
		tail = e.Value
	}
	if tail != nil {
		v, err := ev.evalExpr(blkEnv, tail)
		if err != nil {
			return Value{}, err
		}
		last = v
	}
	return last, nil
}

func (ev *evalSession) evalStmt(env *envFrame, st *ir.Stmt) (Value, error) {
	if st == nil {
		return UnitVal(), nil
	}
	if err := ev.checkDeadline(st.Span); err != nil {
		return Value{}, err
	}
	if err := ev.budget.chargeSteps("stmt_"+string(st.Kind), 1, st.Span); err != nil {
		return Value{}, err
	}

	switch st.Kind {
	case ir.StmtLet:
		v, err := ev.evalExpr(env, st.Value)
		if err != nil {
			return Value{}, err
		}
		env.define(st.Name, v, st.Type, st.Mutable, st.Span)
		return UnitVal(), nil
	case ir.StmtAssign:
		b, ok := env.lookup(st.Name)
		if !ok {
			return Value{}, newErr(ErrScope, st.Span, "assign to undefined variable %q", st.Name)
		}
		if !b.mutable {
			return Value{}, newErr(ErrLinearViolation, st.Span, "cannot assign to immutable variable %q", st.Name)
		}
		v, err := ev.evalExpr(env, st.Value)
		if err != nil {
			return Value{}, err
		}
		b.val = v
		b.consumed = false
		return UnitVal(), nil
	case ir.StmtExpr:
		return ev.evalExpr(env, st.Expr)
	case ir.StmtReturn:
		v := UnitVal()
		if st.Value != nil {
			var err error
			v, err = ev.evalExpr(env, st.Value)
			if err != nil {
				return Value{}, err
			}
		}
		return Value{}, &ctrlSignal{kind: ctrlReturn, val: v}
	case ir.StmtIf:
		cond, err := ev.evalExpr(env, st.Cond)
		if err != nil {
			return Value{}, err
		}
		branch := st.Else
		if cond.BoolVal {
			branch = st.Then
		}
		child := newEnvFrame(env)
		for _, s := range branch {
			if _, err := ev.evalStmt(child, s); err != nil {
				return Value{}, err
			}
		}
		return UnitVal(), nil
	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		_, err := ev.evalMatch(env, scrut, st.Arms, st.Span)
		return UnitVal(), err
	case ir.StmtRepeat:
		for iter := uint64(0); iter < st.MaxIters; iter++ {
			if err := ev.budget.chargeLoopIter(st.Span); err != nil {
				return Value{}, err
			}
			iterEnv := newEnvFrame(env)
			broke := false
			for _, s := range st.Body {
				_, err := ev.evalStmt(iterEnv, s)
				if err != nil {
					if sig, ok := err.(*ctrlSignal); ok {
						if sig.kind == ctrlBreak && (sig.label == "" || sig.label == st.Label) {
							broke = true
							break
						}
						if sig.kind == ctrlContinue && (sig.label == "" || sig.label == st.Label) {
							break
						}
					}
					return Value{}, err
				}
			}
			if broke {
				break
			}
		}
		return UnitVal(), nil
	case ir.StmtBreak:
		return Value{}, &ctrlSignal{kind: ctrlBreak, label: st.Label, val: UnitVal()}
	case ir.StmtContinue:
		return Value{}, &ctrlSignal{kind: ctrlContinue, label: st.Label}
	case ir.StmtDeferCompensate:
		var arg Value
		hasArg := false
		if st.Value != nil {
			v, err := ev.evalExpr(env, st.Value)
			if err != nil {
				return Value{}, err
			}
			arg = v
			hasArg = true
		}
		ev.registerDefer(deferredComp{
			compensator: st.Compensator,
			arg:         arg,
			hasArg:      hasArg,
			span:        st.Span,
		})
		return UnitVal(), nil
	default:
		return Value{}, newErr(ErrTypeMismatch, st.Span, "unknown statement kind %q", st.Kind)
	}
}

func (ev *evalSession) evalRecordLit(env *envFrame, e *ir.Expr) (Value, error) {
	vals := make(map[string]Value, len(e.Fields))
	for _, f := range e.Fields {
		v, err := ev.evalExpr(env, f.Value)
		if err != nil {
			return Value{}, err
		}
		vals[f.Name] = v
	}
	targetT := e.Type
	if targetT == nil && e.TypeName != "" {
		targetT = ir.TNamed(e.TypeName)
	}
	rt := resolveNamed(ev.prog, targetT)
	var fields []NamedValue
	typeName := e.TypeName
	if rt != nil && rt.Kind == ir.TypeRecord {
		if rt.Name != "" {
			typeName = rt.Name
		}
		fields = make([]NamedValue, len(rt.Fields))
		for i, df := range rt.Fields {
			fields[i] = NamedValue{Name: df.Name, Value: vals[df.Name]}
		}
	} else {
		fields = make([]NamedValue, len(e.Fields))
		for i, f := range e.Fields {
			fields[i] = NamedValue{Name: f.Name, Value: vals[f.Name]}
		}
	}
	res := RecordVal(typeName, fields...)
	if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
		return Value{}, err
	}
	return res, nil
}

func (ev *evalSession) evalRecordUpdate(env *envFrame, e *ir.Expr) (Value, error) {
	base, err := ev.evalExpr(env, e.Target)
	if err != nil {
		return Value{}, err
	}
	if base.Kind != ValRecord {
		return Value{}, newErr(ErrTypeMismatch, e.Span, "record_update requires Record, got %s", base.Kind)
	}
	updates := make(map[string]Value, len(e.Fields))
	for _, f := range e.Fields {
		v, err := ev.evalExpr(env, f.Value)
		if err != nil {
			return Value{}, err
		}
		updates[f.Name] = v
	}
	out := base.Clone()
	for i := range out.Fields {
		if nv, ok := updates[out.Fields[i].Name]; ok {
			out.Fields[i].Value = nv
		}
	}
	if err := ev.budget.chargeAlloc(out.ApproxBytes(), e.Span); err != nil {
		return Value{}, err
	}
	return out, nil
}

func (ev *evalSession) evalChoiceLit(env *envFrame, e *ir.Expr) (Value, error) {
	targetT := e.Type
	if targetT == nil && e.TypeName != "" {
		targetT = ir.TNamed(e.TypeName)
	}
	rt := resolveNamed(ev.prog, targetT)
	var matched *ir.VariantDecl
	typeName := e.TypeName
	var tag uint32
	if rt != nil && rt.Kind == ir.TypeChoice {
		if rt.Name != "" {
			typeName = rt.Name
		}
		for i := range rt.Variants {
			if rt.Variants[i].Name == e.Variant {
				matched = &rt.Variants[i]
				tag = matched.Tag
				break
			}
		}
	}
	var fields []NamedValue
	if len(e.Fields) > 0 {
		byName := make(map[string]Value, len(e.Fields))
		for _, f := range e.Fields {
			v, err := ev.evalExpr(env, f.Value)
			if err != nil {
				return Value{}, err
			}
			byName[f.Name] = v
		}
		if matched != nil {
			fields = make([]NamedValue, len(matched.Fields))
			for i, df := range matched.Fields {
				fields[i] = NamedValue{Name: df.Name, Value: byName[df.Name]}
			}
		} else {
			fields = make([]NamedValue, len(e.Fields))
			for i, f := range e.Fields {
				fields[i] = NamedValue{Name: f.Name, Value: byName[f.Name]}
			}
		}
	} else if len(e.Args) > 0 {
		fields = make([]NamedValue, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.evalExpr(env, a)
			if err != nil {
				return Value{}, err
			}
			fname := fmt.Sprintf("_%d", i)
			if matched != nil && i < len(matched.Fields) {
				fname = matched.Fields[i].Name
			}
			fields[i] = NamedValue{Name: fname, Value: v}
		}
	}
	res := ChoiceVal(typeName, e.Variant, tag, fields...)
	if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
		return Value{}, err
	}
	return res, nil
}

func (ev *evalSession) evalSeqLit(env *envFrame, e *ir.Expr) (Value, error) {
	capLim := e.Capacity
	var minLim uint64
	if rt := resolveNamed(ev.prog, e.Type); rt != nil && rt.Kind == ir.TypeSeq {
		minLim = rt.Min
		if rt.Max > 0 && (capLim == 0 || rt.Max < capLim) {
			capLim = rt.Max
		}
	}
	n := uint64(len(e.Args))
	if (capLim > 0 && n > capLim) || n < minLim {
		return Value{}, newErr(ErrBoundsViolation, e.Span, "seq literal length %d outside [%d, %d]", n, minLim, capLim)
	}
	elems := make([]Value, len(e.Args))
	for i, a := range e.Args {
		v, err := ev.evalExpr(env, a)
		if err != nil {
			return Value{}, err
		}
		elems[i] = v
	}
	res := Value{Kind: ValSeq, Cap: capLim, Elems: elems}
	if err := ev.budget.chargeAlloc(res.ApproxBytes(), e.Span); err != nil {
		return Value{}, err
	}
	return res, nil
}

func (ev *evalSession) evalFold(env *envFrame, e *ir.Expr) (Value, error) {
	collExpr := e.Target
	if collExpr == nil && len(e.Args) > 0 {
		collExpr = e.Args[0]
	}
	coll, err := ev.evalExpr(env, collExpr)
	if err != nil {
		return Value{}, err
	}
	acc, err := ev.evalExpr(env, e.Init)
	if err != nil {
		return Value{}, err
	}

	// Materialize deterministic iteration order.
	var items []Value
	switch coll.Kind {
	case ValSeq, ValSet, ValQueue:
		items = coll.Elems
	case ValMap:
		items = make([]Value, len(coll.Entries))
		for i, ent := range coll.Entries {
			items[i] = TupleVal(ent.Key, ent.Value)
		}
	case ValPQueue:
		tmp := coll.Clone()
		items = make([]Value, 0, len(tmp.PQItems))
		for len(tmp.PQItems) > 0 {
			bestIdx, err := pqueueBestIndex(tmp)
			if err != nil {
				return Value{}, err
			}
			items = append(items, tmp.PQItems[bestIdx].Elem)
			tmp.PQItems = append(tmp.PQItems[:bestIdx], tmp.PQItems[bestIdx+1:]...)
		}
	default:
		return Value{}, newErr(ErrTypeMismatch, e.Span, "fold requires collection target, got %s", coll.Kind)
	}

	for i, item := range items {
		if e.MaxSteps > 0 && uint64(i) >= e.MaxSteps {
			return Value{}, newErr(ErrBudgetExceeded, e.Span, "fold exceeded MaxSteps %d at element %d", e.MaxSteps, i)
		}
		if err := ev.budget.chargeLoopIter(e.Span); err != nil {
			return Value{}, err
		}
		stepEnv := newEnvFrame(env)
		if e.ElemVar != "" {
			stepEnv.define(e.ElemVar, item.Clone(), nil, false, e.Span)
		}
		if e.AccVar != "" {
			stepEnv.define(e.AccVar, acc.Clone(), nil, false, e.Span)
		}
		if e.IndexVar != "" {
			stepEnv.define(e.IndexVar, UInt64Val(uint64(i)), ir.TUInt64(), false, e.Span)
		}
		nextAcc, err := ev.evalExpr(stepEnv, e.Step)
		if err != nil {
			if sig, ok := err.(*ctrlSignal); ok {
				switch sig.kind {
				case ctrlFoldBreak:
					return sig.val, nil
				case ctrlFoldContinue:
					acc = sig.val
					continue
				}
			}
			return Value{}, err
		}
		acc = nextAcc
	}
	return acc, nil
}

func (ev *evalSession) evalRepeatExpr(env *envFrame, e *ir.Expr) (Value, error) {
	loopEnv := newEnvFrame(env)
	for _, in := range e.Inits {
		v, err := ev.evalExpr(loopEnv, in.Value)
		if err != nil {
			return Value{}, err
		}
		loopEnv.define(in.Name, v, in.Type, in.Mutable, in.Span)
	}
	last := UnitVal()
	for iter := uint64(0); iter < e.MaxIters; iter++ {
		if err := ev.budget.chargeLoopIter(e.Span); err != nil {
			return Value{}, err
		}
		v, err := ev.evalExpr(newEnvFrame(loopEnv), e.Body)
		if err != nil {
			if sig, ok := err.(*ctrlSignal); ok {
				if sig.kind == ctrlBreak && (sig.label == "" || sig.label == e.Label) {
					return sig.val, nil
				}
				if sig.kind == ctrlContinue && (sig.label == "" || sig.label == e.Label) {
					if len(sig.args) > 0 {
						for i, in := range e.Inits {
							if i < len(sig.args) {
								if b, ok := loopEnv.vars[in.Name]; ok {
									b.val = sig.args[i]
									b.consumed = false
								}
							}
						}
					}
					continue
				}
			}
			return Value{}, err
		}
		last = v
	}
	return last, nil
}

func (ev *evalSession) evalMatch(env *envFrame, scrutExpr *ir.Expr, arms []ir.MatchArm, sp ir.Span) (Value, error) {
	scrut, err := ev.evalExpr(env, scrutExpr)
	if err != nil {
		return Value{}, err
	}
	for _, arm := range arms {
		armEnv := newEnvFrame(env)
		matched, err := ev.matchPattern(armEnv, arm.Pattern, scrut)
		if err != nil {
			return Value{}, err
		}
		if !matched {
			continue
		}
		if arm.Guard != nil {
			gv, err := ev.evalExpr(armEnv, arm.Guard)
			if err != nil {
				return Value{}, err
			}
			if gv.Kind != ValBool || !gv.BoolVal {
				continue
			}
		}
		return ev.evalExpr(armEnv, arm.Body)
	}
	return Value{}, newErr(ErrMatchFailed, sp, "no match arm matched value %s", scrut.String())
}

func (ev *evalSession) matchPattern(env *envFrame, p *ir.Pattern, val Value) (bool, error) {
	if p == nil {
		return false, nil
	}
	switch p.Kind {
	case ir.PatWildcard:
		return true, nil
	case ir.PatVar:
		env.define(p.Name, val.Clone(), nil, false, p.Span)
		return true, nil
	case ir.PatConst:
		cv, err := ev.evalConst(p.Const)
		if err != nil {
			return false, err
		}
		return EqualValue(val, cv)
	case ir.PatRange:
		lv, err := ev.evalConst(p.Low)
		if err != nil {
			return false, err
		}
		hv, err := ev.evalConst(p.High)
		if err != nil {
			return false, err
		}
		cLow, err := CompareValue(val, lv)
		if err != nil {
			return false, err
		}
		cHigh, err := CompareValue(val, hv)
		if err != nil {
			return false, err
		}
		return cLow >= 0 && cHigh <= 0, nil
	case ir.PatTuple:
		if val.Kind != ValTuple || len(val.Elems) != len(p.Sub) {
			return false, nil
		}
		for i, sub := range p.Sub {
			ok, err := ev.matchPattern(env, sub, val.Elems[i])
			if err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	case ir.PatRecord:
		if val.Kind != ValRecord {
			return false, nil
		}
		if p.TypeName != "" && val.TypeName != "" && p.TypeName != val.TypeName {
			return false, nil
		}
		for _, fp := range p.Fields {
			fv, exists := val.Field(fp.Name)
			if !exists {
				return false, nil
			}
			ok, err := ev.matchPattern(env, fp.Pattern, fv)
			if err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	case ir.PatChoice:
		if val.Kind != ValChoice || val.Variant != p.Name {
			return false, nil
		}
		if p.TypeName != "" && val.TypeName != "" && p.TypeName != val.TypeName {
			return false, nil
		}
		if len(p.Sub) > 0 {
			if len(p.Sub) != len(val.Fields) {
				return false, nil
			}
			for i, sub := range p.Sub {
				ok, err := ev.matchPattern(env, sub, val.Fields[i].Value)
				if err != nil || !ok {
					return false, err
				}
			}
		} else if len(p.Fields) > 0 {
			for _, fp := range p.Fields {
				fv, exists := val.Field(fp.Name)
				if !exists {
					return false, nil
				}
				ok, err := ev.matchPattern(env, fp.Pattern, fv)
				if err != nil || !ok {
					return false, err
				}
			}
		}
		return true, nil
	case ir.PatSome:
		if val.Kind != ValOption || !val.IsSome || val.Inner == nil {
			return false, nil
		}
		return ev.matchPattern(env, p.Sub[0], *val.Inner)
	case ir.PatNone:
		return val.Kind == ValOption && !val.IsSome, nil
	case ir.PatOk:
		if val.Kind != ValResult || !val.IsOk || val.Inner == nil {
			return false, nil
		}
		return ev.matchPattern(env, p.Sub[0], *val.Inner)
	case ir.PatErr:
		if val.Kind != ValResult || val.IsOk || val.Inner == nil {
			return false, nil
		}
		return ev.matchPattern(env, p.Sub[0], *val.Inner)
	case ir.PatJsonPresence:
		if val.Kind != ValJsonPresence {
			return false, nil
		}
		switch {
		case p.JsonState == ir.JsonMissing:
			return val.Presence == ir.JsonMissing, nil
		case p.JsonState == ir.JsonNull:
			return val.Presence == ir.JsonNull, nil
		case p.Name == "value":
			if val.Presence == ir.JsonMissing || val.Presence == ir.JsonNull || val.Inner == nil {
				return false, nil
			}
			if len(p.Sub) == 1 {
				return ev.matchPattern(env, p.Sub[0], *val.Inner)
			}
			return true, nil
		default:
			if val.Presence != p.JsonState || val.Inner == nil {
				return false, nil
			}
			if len(p.Sub) == 1 {
				return ev.matchPattern(env, p.Sub[0], *val.Inner)
			}
			return true, nil
		}
	default:
		return false, newErr(ErrMatchFailed, p.Span, "unknown pattern kind %q", p.Kind)
	}
}
